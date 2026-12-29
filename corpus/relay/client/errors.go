// Package client is the importable, context-first client of the corpus relay: a Reader that
// queries, lists and counts collections and a Writer that signs and submits document writes.
// Both sign through an injected [Signer] and never read a key file. It does not log; failures
// are returned as *[Error], whose [Reason] is the stable cause to branch on.
package client

import (
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
)

// Reason is a stable machine-readable cause, equal to the service's ErrorInfo reason (the
// upper-snake name in api-contracts "Error model"). Branch on it, never on Message.
type Reason string

// The stable reasons a relay answer can carry.
//
// For a write, ReasonChainRejected means no tx of it was applied. ReasonPartiallyCommitted means
// at least one was applied and at least one rejected; the applied ones stand. It does not mean
// that a document was written: a rejected document's embeddings can still apply, so read the
// TxRejected entries of Error.Txs. Do not send the whole write again: for each document with a
// TxRejected tx, fix the cause and write that document again under a higher version (send a
// rejected delete again). Error.Txs may still hold TxPending ones, so read their Status before
// writing those documents again.
const (
	ReasonChainRejected      Reason = "CHAIN_REJECTED"
	ReasonChainUnavailable   Reason = "CHAIN_UNAVAILABLE"
	ReasonDisallowedMessage  Reason = "DISALLOWED_MESSAGE"
	ReasonInternal           Reason = "INTERNAL"
	ReasonInvalidPageToken   Reason = "INVALID_PAGE_TOKEN"
	ReasonMalformedRequest   Reason = "MALFORMED_REQUEST"
	ReasonMalformedTx        Reason = "MALFORMED_TX"
	ReasonMempoolFull        Reason = "MEMPOOL_FULL"
	ReasonMultipleSigners    Reason = "MULTIPLE_SIGNERS"
	ReasonNodeNotReady       Reason = "NODE_NOT_READY"
	ReasonNonCanonicalTx     Reason = "NON_CANONICAL_TX"
	ReasonNotAuthorized      Reason = "NOT_AUTHORIZED"
	ReasonNotFinal           Reason = "NOT_FINAL"
	ReasonNotFound           Reason = "NOT_FOUND"
	ReasonOrgFieldSet        Reason = "ORG_FIELD_SET"
	ReasonPartiallyCommitted Reason = "PARTIALLY_COMMITTED"
	ReasonQuotaExceeded      Reason = "QUOTA_EXCEEDED"
	ReasonRequestExpired     Reason = "REQUEST_EXPIRED"
	ReasonShapeMismatch      Reason = "SHAPE_MISMATCH"
	ReasonSignatureInvalid   Reason = "SIGNATURE_INVALID"
	ReasonTooManyTxs         Reason = "TOO_MANY_TXS"
	ReasonTxSignatureInvalid Reason = "TX_SIGNATURE_INVALID"
	ReasonTxTooLarge         Reason = "TX_TOO_LARGE"
	ReasonWriteTooLarge      Reason = "WRITE_TOO_LARGE"
)

const errorDomain = "corpus.relay.v1"

// Error is a failed call the service answered. Match it with errors.As; branch on Reason.
// Message is the service's human text and is never parsed.
type Error struct {
	// Message is the service's text for the failure.
	Message string
	// Reason is the stable cause; empty when the answer carried no corpus.relay.v1 ErrorInfo
	// (for example a proxy or Connect transport refusal).
	Reason Reason
	// RetryAfter is the service's RetryInfo delay; zero when none was given.
	RetryAfter time.Duration
	// Txs is the per-tx state of a write failure, in request order; nil for any other error.
	Txs []TxStatus

	cause     error
	requestID string
}

// Error returns "relay: <REASON>: <message>", or "relay: <message>" when Reason is empty, with
// " (request id <id>)" appended when the service echoed one.
func (e *Error) Error() string {
	s := "relay: " + e.Message
	if e.Reason != "" {
		s = fmt.Sprintf("relay: %s: %s", e.Reason, e.Message)
	}
	if e.requestID != "" {
		s += " (request id " + e.requestID + ")"
	}
	return s
}

// Unwrap returns the underlying *connect.Error (nil for a client-side rejection), so
// errors.As(err, &connectErr) reaches the Connect code.
func (e *Error) Unwrap() error { return e.cause }

// Retryable reports whether sending the same request again can succeed: true for
// MEMPOOL_FULL, NODE_NOT_READY, CHAIN_UNAVAILABLE, NOT_FINAL (poll status or resend the same
// txs) and QUOTA_EXCEEDED (after RetryAfter); for an empty Reason, true when the Connect
// code is unavailable or deadline_exceeded; false for everything else, including
// REQUEST_EXPIRED (a new call re-signs on its own) and PARTIALLY_COMMITTED.
func (e *Error) Retryable() bool {
	switch e.Reason {
	case ReasonMempoolFull, ReasonNodeNotReady, ReasonChainUnavailable, ReasonNotFinal, ReasonQuotaExceeded:
		return true
	case "":
		var ce *connect.Error
		if errors.As(e.cause, &ce) {
			return ce.Code() == connect.CodeUnavailable || ce.Code() == connect.CodeDeadlineExceeded
		}
	}
	return false
}

// Err returns nil unless s is TxRejected; then a ReasonChainRejected *Error whose Txs hold s
// alone.
func (s TxStatus) Err() error {
	if s.State != TxRejected {
		return nil
	}
	return &Error{
		Reason:  ReasonChainRejected,
		Message: fmt.Sprintf("transaction %x rejected (code %d): %s", s.Hash[:], s.RejectCode, s.RejectReason),
		Txs:     []TxStatus{s},
	}
}

// ChainError is a canopy node RPC refusal: the node's error body. Branch on Code within Module
// (codes are per module).
type ChainError struct {
	// Status is the HTTP status the node answered.
	Status int
	// Code is the chain error code; 0 when the body carried none.
	Code uint32
	// Module is the chain module of Code, for example "fsm"; empty when the body carried none.
	Module string
	// Message is the node's text, never parsed.
	Message string
}

// Error returns "relay: node <status>: <module> <code>: <message>".
func (e *ChainError) Error() string {
	return fmt.Sprintf("relay: node %d: %s %d: %s", e.Status, e.Module, e.Code, e.Message)
}

// invalidRequest returns the client-side rejection: Reason MALFORMED_REQUEST, no cause.
func invalidRequest(msg string) *Error {
	return &Error{Reason: ReasonMalformedRequest, Message: msg}
}

// fromConnect converts a failed Connect call. A *connect.Error becomes *Error; any other error
// is wrapped with %w and is never an *Error. A nil err returns nil.
func fromConnect(err error) error {
	if err == nil {
		return nil
	}
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return fmt.Errorf("relay: %w", err)
	}
	out := &Error{Message: ce.Message(), cause: ce}
	for _, d := range ce.Details() {
		v, derr := d.Value()
		if derr != nil {
			continue
		}
		switch m := v.(type) {
		case *errdetails.ErrorInfo:
			if m.GetDomain() == errorDomain {
				out.Reason = Reason(m.GetReason())
				out.requestID = m.GetMetadata()["request_id"]
			}
		case *errdetails.RetryInfo:
			out.RetryAfter = m.GetRetryDelay().AsDuration()
		case *relayv1.WriteFailure:
			out.Txs = make([]TxStatus, 0, len(m.GetResults()))
			for _, r := range m.GetResults() {
				out.Txs = append(out.Txs, txStatusOf(r))
			}
		}
	}
	return out
}

// txStatusOf converts one wire TxResult; a shorter hash leaves the rest of TxHash zero and an
// unspecified or unrecognised state maps to TxUnknown.
func txStatusOf(r *relayv1.TxResult) TxStatus {
	st := TxStatus{
		Height:       r.GetCommittedHeight(),
		RejectReason: r.GetRejectReason(),
		RejectCode:   r.GetRejectCode(),
	}
	copy(st.Hash[:], r.GetTxHash())
	switch r.GetState() {
	case relayv1.TxState_TX_STATE_COMMITTED:
		st.State = TxCommitted
	case relayv1.TxState_TX_STATE_PENDING:
		st.State = TxPending
	case relayv1.TxState_TX_STATE_REJECTED:
		st.State = TxRejected
	case relayv1.TxState_TX_STATE_NOT_SUBMITTED:
		st.State = TxNotSubmitted
	default:
		st.State = TxUnknown
	}
	return st
}
