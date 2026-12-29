package client

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
)

const (
	wsCommitted = relayv1.TxState_TX_STATE_COMMITTED
	wsPending   = relayv1.TxState_TX_STATE_PENDING
	wsRejected  = relayv1.TxState_TX_STATE_REJECTED
	wsUnknown   = relayv1.TxState_TX_STATE_UNKNOWN
)

// wrSequence answers the nth status poll with polls[n], one state per hash, repeating the last.
func wrSequence(polls ...[]relayv1.TxState) *wrFake {
	var n atomic.Int32
	return &wrFake{status: func(r *relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error) {
		states := polls[min(int(n.Add(1))-1, len(polls)-1)]
		resp := wrAnswer(r, wsPending, 0)
		for i, st := range states {
			resp.Results[i].State = st
			if st == wsRejected {
				resp.Results[i].RejectCode, resp.Results[i].RejectReason = 5, "bad"
			}
		}
		return resp, nil
	}}
}

// TestWaitCommittedRejected pins the service's rule on the caller's side: PARTIALLY_COMMITTED
// once a tx is rejected and another committed, CHAIN_REJECTED only when all are rejected, and
// more polling until one of those is known.
func TestWaitCommittedRejected(t *testing.T) {
	type states = []relayv1.TxState
	tests := []struct {
		name  string
		polls []states
		want  Reason
	}{
		{"rejected beside committed", []states{{wsRejected, wsCommitted}}, ReasonPartiallyCommitted},
		{"every tx rejected", []states{{wsRejected, wsRejected}}, ReasonChainRejected},
		{"pending sibling commits", []states{{wsRejected, wsPending}, {wsRejected, wsCommitted}}, ReasonPartiallyCommitted},
		{"pending sibling is rejected", []states{{wsRejected, wsPending}, {wsRejected, wsRejected}}, ReasonChainRejected},
		{"unknown sibling commits", []states{{wsRejected, wsUnknown}, {wsRejected, wsCommitted}}, ReasonPartiallyCommitted},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := wrSequence(tc.polls...)
			got, err := wrWriter(t, f).WaitCommitted(context.Background(), wrHashes(2))
			ce := wrAsError(t, err)
			if got != nil || ce.Reason != tc.want || ce.Retryable() {
				t.Fatalf("WaitCommitted = %+v, %v, want %s", got, err, tc.want)
			}
			if len(ce.Txs) != 2 || ce.Txs[0].State != TxRejected || ce.Txs[0].RejectCode != 5 || ce.Txs[0].RejectReason != "bad" {
				t.Fatalf("txs = %+v", ce.Txs)
			}
			if c := f.count("status"); c != len(tc.polls) {
				t.Fatalf("status polled %d times, want %d", c, len(tc.polls))
			}
		})
	}
}

// TestWaitCommittedRejectedUndecided pins that with nothing committed and a sibling still
// pending, only the context ends the wait: CHAIN_REJECTED would not be known to be true.
func TestWaitCommittedRejectedUndecided(t *testing.T) {
	f := wrSequence([]relayv1.TxState{wsRejected, wsPending})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := wrWriter(t, f).WaitCommitted(ctx, wrHashes(2))
	var ce *Error
	if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ce) {
		t.Fatalf("err = %v, want the context's error", err)
	}
}

// TestWaitCommittedRejectedAcrossBatches pins that the rule reads every batch before deciding.
func TestWaitCommittedRejectedAcrossBatches(t *testing.T) {
	hashes := wrHashes(maxStatusHashes + 1)
	f := &wrFake{status: func(r *relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error) {
		resp := wrAnswer(r, wsCommitted, 9)
		first := slices.IndexFunc(r.TxHashes, func(h []byte) bool { return bytes.Equal(h, hashes[0][:]) })
		if first >= 0 {
			for _, res := range resp.Results {
				res.State, res.CommittedHeight = wsRejected, 0
			}
		}
		return resp, nil
	}}
	_, err := wrWriter(t, f).WaitCommitted(context.Background(), hashes)
	ce := wrAsError(t, err)
	if ce.Reason != ReasonPartiallyCommitted || len(ce.Txs) != len(hashes) {
		t.Fatalf("WaitCommitted: %v with %d txs", err, len(ce.Txs))
	}
}
