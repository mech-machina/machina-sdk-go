package client

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
)

const testDomain = "corpus.relay.v1"

// connectErr builds a Connect error carrying the given details.
func connectErr(t *testing.T, code connect.Code, msg string, details ...proto.Message) *connect.Error {
	t.Helper()
	e := connect.NewError(code, errors.New(msg))
	for _, d := range details[:] {
		ed, err := connect.NewErrorDetail(d)
		if err != nil {
			t.Fatalf("NewErrorDetail: %v", err)
		}
		e.AddDetail(ed)
	}
	return e
}

func info(reason string, md map[string]string) *errdetails.ErrorInfo {
	return &errdetails.ErrorInfo{Domain: testDomain, Reason: reason, Metadata: md}
}

// TestFromConnectReasons pins every service reason to its Reason value and Retryable result.
func TestFromConnectReasons(t *testing.T) {
	cases := []struct {
		reason    Reason
		code      connect.Code
		retryable bool
	}{
		{ReasonMalformedRequest, connect.CodeInvalidArgument, false},
		{ReasonMalformedTx, connect.CodeInvalidArgument, false},
		{ReasonNonCanonicalTx, connect.CodeInvalidArgument, false},
		{ReasonDisallowedMessage, connect.CodeInvalidArgument, false},
		{ReasonMultipleSigners, connect.CodeInvalidArgument, false},
		{ReasonOrgFieldSet, connect.CodeInvalidArgument, false},
		{ReasonShapeMismatch, connect.CodeInvalidArgument, false},
		{ReasonTooManyTxs, connect.CodeInvalidArgument, false},
		{ReasonTxTooLarge, connect.CodeInvalidArgument, false},
		{ReasonWriteTooLarge, connect.CodeInvalidArgument, false},
		{ReasonInvalidPageToken, connect.CodeInvalidArgument, false},
		{ReasonTxSignatureInvalid, connect.CodeUnauthenticated, false},
		{ReasonSignatureInvalid, connect.CodeUnauthenticated, false},
		{ReasonRequestExpired, connect.CodeUnauthenticated, false},
		{ReasonNotAuthorized, connect.CodePermissionDenied, false},
		{ReasonQuotaExceeded, connect.CodeResourceExhausted, true},
		{ReasonChainRejected, connect.CodeFailedPrecondition, false},
		{ReasonPartiallyCommitted, connect.CodeFailedPrecondition, false},
		{ReasonNotFinal, connect.CodeDeadlineExceeded, true},
		{ReasonMempoolFull, connect.CodeUnavailable, true},
		{ReasonNodeNotReady, connect.CodeUnavailable, true},
		{ReasonChainUnavailable, connect.CodeUnavailable, true},
		{ReasonInternal, connect.CodeInternal, false},
	}
	for _, tc := range cases {
		t.Run(strings.ToLower(string(tc.reason)), func(t *testing.T) {
			err := fromConnect(connectErr(t, tc.code, "boom", info(string(tc.reason), nil)))
			var ce *Error
			if !errors.As(err, &ce) {
				t.Fatalf("got %T, want *Error", err)
			}
			if ce.Reason != tc.reason {
				t.Errorf("Reason = %q, want %q", ce.Reason, tc.reason)
			}
			if got := ce.Retryable(); got != tc.retryable {
				t.Errorf("Retryable = %v, want %v", got, tc.retryable)
			}
		})
	}
}

// TestFromConnectDetails pins Message, RetryAfter, Txs and the request id taken from details.
func TestFromConnectDetails(t *testing.T) {
	hash := make([]byte, 32)
	hash[0] = 0xAA
	wf := &relayv1.WriteFailure{Results: []*relayv1.TxResult{
		{TxHash: hash, State: relayv1.TxState_TX_STATE_REJECTED, RejectCode: 7, RejectReason: "bad version"},
		{TxHash: hash, State: relayv1.TxState_TX_STATE_NOT_SUBMITTED},
	}}
	err := fromConnect(connectErr(t, connect.CodeResourceExhausted, "over quota",
		info("QUOTA_EXCEEDED", map[string]string{"request_id": "req-9"}),
		&errdetails.RetryInfo{RetryDelay: durationpb.New(1500 * time.Millisecond)},
		wf))
	var ce *Error
	if !errors.As(err, &ce) {
		t.Fatalf("got %T, want *Error", err)
	}
	if ce.Message != "over quota" {
		t.Errorf("Message = %q", ce.Message)
	}
	if ce.RetryAfter != 1500*time.Millisecond {
		t.Errorf("RetryAfter = %v", ce.RetryAfter)
	}
	if len(ce.Txs) != 2 || ce.Txs[0].State != TxRejected || ce.Txs[0].RejectCode != 7 ||
		ce.Txs[0].RejectReason != "bad version" || ce.Txs[1].State != TxNotSubmitted {
		t.Errorf("Txs = %+v", ce.Txs)
	}
	for _, want := range []string{"QUOTA_EXCEEDED", "over quota", "req-9"} {
		if !strings.Contains(ce.Error(), want) {
			t.Errorf("Error() = %q, missing %q", ce.Error(), want)
		}
	}
}

// TestFromConnectForeignDomain pins that an ErrorInfo of another domain yields no Reason and
// that retryability then falls back to the Connect code.
func TestFromConnectForeignDomain(t *testing.T) {
	foreign := &errdetails.ErrorInfo{Domain: "example.com", Reason: "NOT_FINAL"}
	cases := []struct {
		name      string
		code      connect.Code
		retryable bool
	}{
		{"unavailable", connect.CodeUnavailable, true},
		{"deadline exceeded", connect.CodeDeadlineExceeded, true},
		{"invalid argument", connect.CodeInvalidArgument, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ce *Error
			if !errors.As(fromConnect(connectErr(t, tc.code, "x", foreign)), &ce) {
				t.Fatal("want *Error")
			}
			if ce.Reason != "" {
				t.Errorf("Reason = %q, want empty", ce.Reason)
			}
			if got := ce.Retryable(); got != tc.retryable {
				t.Errorf("Retryable = %v, want %v", got, tc.retryable)
			}
		})
	}
}

// TestFromConnectNonConnect pins that a non-Connect error is wrapped, not converted.
func TestFromConnectNonConnect(t *testing.T) {
	if fromConnect(nil) != nil {
		t.Fatal("nil must stay nil")
	}
	err := fromConnect(context.Canceled)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("errors.Is(err, context.Canceled) = false for %v", err)
	}
	var ce *Error
	if errors.As(err, &ce) {
		t.Errorf("a non-Connect error must not become *Error")
	}
}

// TestErrorUnwrap pins that Unwrap reaches the underlying Connect error and its code.
func TestErrorUnwrap(t *testing.T) {
	err := fromConnect(connectErr(t, connect.CodeUnavailable, "down", info("NODE_NOT_READY", nil)))
	var cc *connect.Error
	if !errors.As(err, &cc) {
		t.Fatal("errors.As to *connect.Error failed")
	}
	if cc.Code() != connect.CodeUnavailable {
		t.Errorf("code = %v", cc.Code())
	}
}

// TestTxStatusErr pins that only a TxRejected status is an error, a CHAIN_REJECTED *Error that
// holds the status.
func TestTxStatusErr(t *testing.T) {
	for _, st := range []TxState{TxUnknown, TxPending, TxCommitted, TxNotSubmitted} {
		if err := (TxStatus{State: st, RejectCode: 124}).Err(); err != nil {
			t.Errorf("state %d: Err = %v, want nil", st, err)
		}
	}
	st := TxStatus{State: TxRejected, RejectCode: 14, RejectReason: "refused"}
	err := st.Err()
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonChainRejected || len(e.Txs) != 1 || e.Txs[0] != st {
		t.Fatalf("Err = %#v, want CHAIN_REJECTED *Error holding the status", err)
	}
	if !strings.Contains(err.Error(), "refused") {
		t.Errorf("Error() = %q lacks the reject reason", err.Error())
	}
}

// TestChainError pins ChainError's text.
func TestChainError(t *testing.T) {
	e := &ChainError{Status: 400, Code: 124, Module: "fsm", Message: "refused"}
	if got, want := e.Error(), "relay: node 400: fsm 124: refused"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// TestInvalidRequest pins the client-side rejection: malformed, no cause, never retryable.
func TestInvalidRequest(t *testing.T) {
	e := invalidRequest("collection is empty")
	if e.Reason != ReasonMalformedRequest || e.Message != "collection is empty" {
		t.Errorf("got %+v", e)
	}
	if e.Unwrap() != nil {
		t.Errorf("Unwrap = %v, want nil", e.Unwrap())
	}
	if e.Retryable() {
		t.Error("Retryable = true")
	}
}

// TestTxStatusOf pins the wire TxResult to TxStatus conversion, including a short hash and an
// unspecified state.
func TestTxStatusOf(t *testing.T) {
	full := make([]byte, 32)
	for i := range full {
		full[i] = byte(i)
	}
	states := []struct {
		wire relayv1.TxState
		want TxState
	}{
		{relayv1.TxState_TX_STATE_COMMITTED, TxCommitted},
		{relayv1.TxState_TX_STATE_PENDING, TxPending},
		{relayv1.TxState_TX_STATE_REJECTED, TxRejected},
		{relayv1.TxState_TX_STATE_NOT_SUBMITTED, TxNotSubmitted},
		{relayv1.TxState_TX_STATE_UNKNOWN, TxUnknown},
		{relayv1.TxState_TX_STATE_UNSPECIFIED, TxUnknown},
		{relayv1.TxState(99), TxUnknown},
	}
	for _, tc := range states {
		t.Run(tc.wire.String(), func(t *testing.T) {
			got := txStatusOf(&relayv1.TxResult{TxHash: full, State: tc.wire, CommittedHeight: 12})
			if got.State != tc.want || got.Height != 12 {
				t.Errorf("got %+v, want state %v height 12", got, tc.want)
			}
			if got.Hash[31] != 31 || got.Hash[0] != 0 {
				t.Errorf("hash not copied: %x", got.Hash)
			}
		})
	}
	short := txStatusOf(&relayv1.TxResult{TxHash: []byte{1, 2}})
	if short.Hash[0] != 1 || short.Hash[1] != 2 || short.Hash[2] != 0 {
		t.Errorf("short hash = %x", short.Hash)
	}
}
