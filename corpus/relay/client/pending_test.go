package client

import (
	"context"
	"crypto/sha256"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1/relayv1connect"
)

// wrPendingFake is a wrFake that also answers PutDocuments.
type wrPendingFake struct {
	wrFake
	putAll func(*relayv1.PutDocumentsRequest) *relayv1.PutDocumentsResponse
}

func (f *wrPendingFake) PutDocuments(_ context.Context, req *connect.Request[relayv1.PutDocumentsRequest]) (*connect.Response[relayv1.PutDocumentsResponse], error) {
	return connect.NewResponse(f.putAll(req.Msg)), nil
}

// wrAdmitted answers every raw tx as pending.
func wrAdmitted(txs [][]byte) []*relayv1.TxResult {
	out := make([]*relayv1.TxResult, len(txs))
	for i, raw := range txs {
		sum := sha256.Sum256(raw)
		out[i] = &relayv1.TxResult{TxHash: sum[:], State: relayv1.TxState_TX_STATE_PENDING}
	}
	return out
}

// TestWriterReturnOnAdmission pins that every write carries return_on_admission as asked and
// answers an admitted write with its pending txs at height 0.
func TestWriterReturnOnAdmission(t *testing.T) {
	ctx := context.Background()
	var sent bool
	f := &wrPendingFake{}
	f.put = func(m *relayv1.PutDocumentRequest) (*relayv1.PutDocumentResponse, error) {
		sent = m.GetReturnOnAdmission()
		return &relayv1.PutDocumentResponse{Results: wrAdmitted(m.GetTxs())}, nil
	}
	f.del = func(m *relayv1.DeleteDocumentsRequest) (*relayv1.DeleteDocumentsResponse, error) {
		sent = m.GetReturnOnAdmission()
		return &relayv1.DeleteDocumentsResponse{Results: wrAdmitted(m.GetTxs())}, nil
	}
	f.putAll = func(m *relayv1.PutDocumentsRequest) *relayv1.PutDocumentsResponse {
		sent = m.GetReturnOnAdmission()
		return &relayv1.PutDocumentsResponse{Results: wrAdmitted(m.GetTxs())}
	}
	url := serve(t, func(mux *http.ServeMux) { mux.Handle(relayv1connect.NewIngestServiceHandler(f)) })
	w, err := NewWriter(url, newWRSigner(), WithClock(func() time.Time { return wrNow }))
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}

	writes := map[string]func(admit bool) (*WriteResult, error){
		"Put": func(admit bool) (*WriteResult, error) {
			req := wrValidPut()
			req.ReturnOnAdmission = admit
			return w.Put(ctx, req)
		},
		"PutUnembedded": func(admit bool) (*WriteResult, error) {
			return w.PutUnembedded(ctx, UnembeddedRequest{Collection: "c", ID: chaintx.DocumentID{9}, Version: 1,
				Chunks: []chaintx.Chunk{{ExternalID: "a", Text: []byte("alpha")}}, ReturnOnAdmission: admit})
		},
		"PutAll": func(admit bool) (*WriteResult, error) {
			return w.PutAll(ctx, PutAllRequest{Documents: []PutRequest{wrValidPut()}, ReturnOnAdmission: admit})
		},
		"Delete": func(admit bool) (*WriteResult, error) {
			return w.Delete(ctx, DeleteRequest{IDs: []chaintx.DocumentID{{9}}, ReturnOnAdmission: admit})
		},
	}
	for name, write := range writes {
		for _, admit := range []bool{true, false} {
			res, err := write(admit)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if sent != admit {
				t.Errorf("%s: sent return_on_admission %t, want %t", name, sent, admit)
			}
			if res.Height != 0 || len(res.Txs) == 0 {
				t.Errorf("%s: result = %+v, want txs at height 0", name, res)
			}
			for _, tx := range res.Txs {
				if tx.State != TxPending {
					t.Errorf("%s: tx state = %v, want pending", name, tx.State)
				}
			}
		}
	}
}

// TestReaderReportsPending pins that GetDocument and ListDocuments map the pending flag.
func TestReaderReportsPending(t *testing.T) {
	ctx := context.Background()
	s := newTestSigner(7)
	id := chaintx.DocumentID{4}
	for _, pending := range []bool{true, false} {
		doc := &relayv1.ListedDocument{DocumentId: id[:], DocumentVersion: 2, Pending: pending}

		got, err := newGetReader(t, &fakeGet{resp: &relayv1.GetDocumentResponse{Document: doc, Pending: pending}}, s).
			GetDocument(ctx, GetRequest{Collection: "app", ID: id})
		if err != nil {
			t.Fatalf("GetDocument: %v", err)
		}
		if got.Pending != pending {
			t.Errorf("GetDocument pending = %t, want %t", got.Pending, pending)
		}

		page, err := newIngestReader(t, &fakeIngest{list: &relayv1.ListDocumentsResponse{
			Documents: []*relayv1.ListedDocument{doc}}}, s).ListDocuments(ctx, ListRequest{Collection: "app"})
		if err != nil {
			t.Fatalf("ListDocuments: %v", err)
		}
		if len(page.Documents) != 1 || page.Documents[0].Pending != pending {
			t.Errorf("ListDocuments = %+v, want one document with pending %t", page.Documents, pending)
		}
	}
}
