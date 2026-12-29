package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1/relayv1connect"
)

// paFake is a wrFake that also serves PutDocuments.
type paFake struct {
	wrFake
	putAll func(*relayv1.PutDocumentsRequest) (*relayv1.PutDocumentsResponse, error)
}

func (f *paFake) PutDocuments(_ context.Context, req *connect.Request[relayv1.PutDocumentsRequest]) (*connect.Response[relayv1.PutDocumentsResponse], error) {
	f.hit("putall")
	resp, err := f.putAll(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func paWriter(t *testing.T, f *paFake) *Writer {
	t.Helper()
	path, handler := relayv1connect.NewIngestServiceHandler(f)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	w, err := NewWriter(srv.URL, newWRSigner(), WithClock(func() time.Time { return wrNow }))
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	w.poll = time.Millisecond
	return w
}

// paDocs returns two documents that share the chunk text "beta": the first holds alpha and
// beta, the second beta and gamma.
func paDocs() []PutRequest {
	first := wrValidPut()
	first.ID = chaintx.DocumentID{1}
	second := wrValidPut()
	second.ID = chaintx.DocumentID{2}
	second.Chunks = []Chunk{
		{ExternalID: "b", Text: []byte("beta"), Vector: []float32{3, 4}},
		{ExternalID: "c", Text: []byte("gamma"), Vector: []float32{5, 6}},
	}
	return []PutRequest{first, second}
}

func paOK(t *testing.T, sent *[][]byte) *paFake {
	return &paFake{putAll: func(r *relayv1.PutDocumentsRequest) (*relayv1.PutDocumentsResponse, error) {
		*sent = r.Txs
		return &relayv1.PutDocumentsResponse{Results: wrCommitted(r.Txs, 9), CommittedHeight: 9}, nil
	}}
}

// TestPutAllSubmitsOnceInOrder pins one call, results in the order sent, and that a chunk text
// two documents share is embedded once.
func TestPutAllSubmitsOnceInOrder(t *testing.T) {
	var sent [][]byte
	f := paOK(t, &sent)
	res, err := paWriter(t, f).PutAll(context.Background(), PutAllRequest{Documents: paDocs()})
	if err != nil {
		t.Fatalf("PutAll: %v", err)
	}
	if f.count("putall") != 1 || f.count("put") != 0 {
		t.Fatalf("calls: putall %d, put %d", f.count("putall"), f.count("put"))
	}
	// document 1: commit, alpha; document 2: commit, beta (shared, embedded once), gamma
	if len(sent) != 5 || len(res.Txs) != 5 || res.Height != 9 {
		t.Fatalf("sent %d txs, result %d txs at height %d", len(sent), len(res.Txs), res.Height)
	}
	for i, raw := range sent {
		if res.Txs[i].Hash != wrHash(raw) || res.Txs[i].State != TxCommitted {
			t.Fatalf("tx %d = %+v", i, res.Txs[i])
		}
	}
}

// TestPutAllSharesFirstVector pins that a text repeated across documents with different vectors is sent
// once, with the vector of its first occurrence, behind the last document that lists it, and is not rejected.
func TestPutAllSharesFirstVector(t *testing.T) {
	docs := paDocs()
	want, _, err := putAllMessages(docs)
	if err != nil {
		t.Fatalf("putAllMessages: %v", err)
	}
	docs[1].Chunks[0].Vector = []float32{9, 9}
	msgs, needs, err := putAllMessages(docs)
	if err != nil {
		t.Fatalf("putAllMessages with a repeated text under another vector: %v", err)
	}
	if len(msgs) != len(want) {
		t.Fatalf("sent %d txs, want %d: the shared text must still be one embedding", len(msgs), len(want))
	}
	first, err := putDocument(docs[0])
	if err != nil {
		t.Fatalf("putDocument: %v", err)
	}
	// The shared text is "beta": its first occurrence is the first document's embedding of "beta".
	beta := chaintx.ChunkHashOf([]byte("beta"))
	var firstBeta *putEmbedding
	for i := range first.embeds {
		if first.embeds[i].key.chunk == beta {
			firstBeta = &first.embeds[i]
		}
	}
	if firstBeta == nil {
		t.Fatal("first document has no embedding of beta")
	}
	if shared := needs[1][1]; !reflect.DeepEqual(msgs[shared], firstBeta.msg) {
		t.Fatal("shared embedding is not the first document's vector")
	}
}

func TestPutAllRejectsBadInput(t *testing.T) {
	over := make([]PutRequest, maxPutAllDocuments+1)
	for i := range over {
		over[i] = wrValidPut()
		over[i].ID = chaintx.DocumentID{byte(i + 1)}
	}
	repeated := paDocs()
	repeated[1].ID = repeated[0].ID
	invalid := paDocs()
	invalid[1].ModelID = ""
	cases := []struct {
		name string
		docs []PutRequest
	}{
		{"no documents", nil},
		{"51 documents", over},
		{"repeated id", repeated},
		{"invalid document", invalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &paFake{}
			_, err := paWriter(t, f).PutAll(context.Background(), PutAllRequest{Documents: tc.docs})
			if e := wrAsError(t, err); e.Reason != ReasonMalformedRequest {
				t.Fatalf("reason = %s", e.Reason)
			}
			if f.count("putall") != 0 || f.count("info") != 0 {
				t.Fatal("a rejected request must not reach the network")
			}
		})
	}
}

// TestPutAllNamesTheRejectedDocument pins that a chain rejection of one document's commit is
// attributed to that document, and that its sibling's txs stay committed in Err.Txs.
func TestPutAllNamesTheRejectedDocument(t *testing.T) {
	f := &paFake{putAll: func(r *relayv1.PutDocumentsRequest) (*relayv1.PutDocumentsResponse, error) {
		res := wrCommitted(r.Txs, 7)
		res[2].State, res[2].CommittedHeight = relayv1.TxState_TX_STATE_REJECTED, 0 // document 2's commit
		res[2].RejectCode, res[2].RejectReason = 1116, "stale document version"
		return nil, wrFailure(t, connect.CodeFailedPrecondition, "PARTIALLY_COMMITTED", res)
	}}
	_, err := paWriter(t, f).PutAll(context.Background(), PutAllRequest{Documents: paDocs()})
	var pe *PutAllError
	if !errors.As(err, &pe) {
		t.Fatalf("error %v is not *PutAllError", err)
	}
	if len(pe.Failures) != 1 || pe.Failures[0].Index != 1 || pe.Failures[0].ID != (chaintx.DocumentID{2}) ||
		pe.Failures[0].Tx.RejectCode != 1116 {
		t.Fatalf("failures = %+v", pe.Failures)
	}
	if e := wrAsError(t, err); e.Reason != ReasonPartiallyCommitted || e.Retryable() {
		t.Fatalf("unwrapped error = %v", e)
	}
	if pe.Err.Txs[0].State != TxCommitted || pe.Err.Txs[1].State != TxCommitted {
		t.Fatalf("document 1 txs = %+v", pe.Err.Txs[:2])
	}
}

// paDoc is document n of a PutAll, one chunk per text; equal texts carry equal vectors.
func paDoc(n byte, texts ...string) PutRequest {
	d := wrValidPut()
	d.ID = chaintx.DocumentID{n}
	d.Chunks = make([]Chunk, len(texts))
	for i, s := range texts {
		d.Chunks[i] = Chunk{ExternalID: s, Text: []byte(s), Vector: []float32{float32(len(s)), 1}}
	}
	return d
}

// paLabel names the embedding of text under model: the text, with the model after it unless it
// is wrValidPut's.
func paLabel(model, text string) string {
	if model == wrValidPut().ModelID {
		return text
	}
	return text + "/" + model
}

// paSigned maps a label to the signed tx a PutAll of docs sends for it: "doc N" is the commit of
// docs[N-1], any other label an embedding (paLabel).
func paSigned(t *testing.T, docs []PutRequest) map[string][]byte {
	t.Helper()
	signed := make(map[string][]byte)
	for i, d := range docs {
		manifest := make([]chaintx.Chunk, len(d.Chunks))
		for j, c := range d.Chunks {
			manifest[j] = chaintx.Chunk{Text: c.Text, ExternalID: c.ExternalID}
			embed, err := chaintx.EmbeddingCommit(chaintx.EmbeddingSpec{ModelID: d.ModelID, Chunk: chaintx.ChunkHashOf(c.Text), Vector: c.Vector})
			if err != nil {
				t.Fatalf("embedding commit: %v", err)
			}
			signed[paLabel(d.ModelID, string(c.Text))] = wrSign(embed).Bytes()
		}
		commit, err := chaintx.DocumentCommit(chaintx.DocumentSpec{ID: d.ID, Version: d.Version, Collection: d.Collection, Chunks: manifest, Metadata: d.Metadata})
		if err != nil {
			t.Fatalf("document commit: %v", err)
		}
		signed[fmt.Sprintf("doc %d", i+1)] = wrSign(commit).Bytes()
	}
	return signed
}

// paSentLabels names each sent tx by its label.
func paSentLabels(t *testing.T, sent [][]byte, signed map[string][]byte) []string {
	t.Helper()
	byHash := make(map[chaintx.TxHash]string, len(signed))
	for label, raw := range signed {
		byHash[wrHash(raw)] = label
	}
	labels := make([]string, len(sent))
	for i, raw := range sent {
		label, ok := byHash[wrHash(raw)]
		if !ok {
			t.Fatalf("sent tx %d is none of the expected txs", i)
		}
		labels[i] = label
	}
	return labels
}

// paCheckEmbeddedBehind fails unless every commit of docs is followed, somewhere later in the
// sent order, by the embedding of each of its chunks.
func paCheckEmbeddedBehind(t *testing.T, docs []PutRequest, sent []string) {
	t.Helper()
	at := make(map[string]int, len(sent))
	for i, label := range sent {
		at[label] = i
	}
	for i, d := range docs {
		commit := at[fmt.Sprintf("doc %d", i+1)]
		for _, c := range d.Chunks {
			label := paLabel(d.ModelID, string(c.Text))
			if embed, ok := at[label]; !ok || embed < commit {
				t.Errorf("document %d is sent at %d, the embedding of its chunk %q at %d (sent: %t)", i+1, commit, c.Text, embed, ok)
			}
		}
	}
}

// TestPutAllSendsEachEmbeddingBehindEveryCommitThatListsIt pins the send order: documents in
// request order, and an embedding two of them share with the last one, so that no commit is sent
// after the only embedding of one of its chunks.
func TestPutAllSendsEachEmbeddingBehindEveryCommitThatListsIt(t *testing.T) {
	otherModel := paDoc(2, "s")
	otherModel.ModelID = "other"
	tests := []struct {
		name string
		docs []PutRequest
		want []string
	}{
		{"shared by two documents", []PutRequest{paDoc(1, "alpha", "beta"), paDoc(2, "beta", "gamma")},
			[]string{"doc 1", "alpha", "doc 2", "beta", "gamma"}},
		{"shared by the first and the third", []PutRequest{paDoc(1, "s", "x"), paDoc(2, "y"), paDoc(3, "s")},
			[]string{"doc 1", "x", "doc 2", "y", "doc 3", "s"}},
		{"shared by all three", []PutRequest{paDoc(1, "s"), paDoc(2, "s", "y"), paDoc(3, "z", "s")},
			[]string{"doc 1", "doc 2", "y", "doc 3", "z", "s"}},
		{"one text under two models is embedded under each", []PutRequest{paDoc(1, "s"), otherModel},
			[]string{"doc 1", "s", "doc 2", "s/other"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sent [][]byte
			if _, err := paWriter(t, paOK(t, &sent)).PutAll(context.Background(), PutAllRequest{Documents: tt.docs}); err != nil {
				t.Fatalf("PutAll: %v", err)
			}
			got := paSentLabels(t, sent, paSigned(t, tt.docs))
			if !slices.Equal(got, tt.want) {
				t.Errorf("sent %q, want %q", got, tt.want)
			}
			paCheckEmbeddedBehind(t, tt.docs, got)
		})
	}
}

// TestPutAllAttributesARejectedTxToEveryDocumentThatNeedsIt pins that a document is named for its
// own rejected txs and for the rejected embedding of a chunk it shares, whichever document that
// embedding is sent with.
func TestPutAllAttributesARejectedTxToEveryDocumentThatNeedsIt(t *testing.T) {
	two := []PutRequest{paDoc(1, "alpha", "beta"), paDoc(2, "beta", "gamma")}
	three := []PutRequest{paDoc(1, "s", "x"), paDoc(2, "y"), paDoc(3, "s")}
	tests := []struct {
		name     string
		docs     []PutRequest
		rejected []string
		want     []string // per failure, in order: "document index: rejected tx it names"
	}{
		{"the first document's commit", two, []string{"doc 1"}, []string{"0: doc 1"}},
		{"the commit of the document the shared embedding is sent with", two, []string{"doc 2"}, []string{"1: doc 2"}},
		{"the shared embedding", two, []string{"beta"}, []string{"0: beta", "1: beta"}},
		{"an embedding of the first document alone", two, []string{"alpha"}, []string{"0: alpha"}},
		{"an embedding of the second document alone", two, []string{"gamma"}, []string{"1: gamma"}},
		{"the first commit and the shared embedding", two, []string{"doc 1", "beta"}, []string{"0: doc 1", "1: beta"}},
		{"the second commit and the shared embedding", two, []string{"doc 2", "beta"}, []string{"0: beta", "1: doc 2"}},
		{"shared across an unrelated document", three, []string{"s"}, []string{"0: s", "2: s"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			signed := paSigned(t, tt.docs)
			f := &paFake{putAll: func(r *relayv1.PutDocumentsRequest) (*relayv1.PutDocumentsResponse, error) {
				res := wrCommitted(r.Txs, 7)
				for i, raw := range r.Txs {
					for _, label := range tt.rejected {
						if bytes.Equal(raw, signed[label]) {
							res[i].State, res[i].CommittedHeight = relayv1.TxState_TX_STATE_REJECTED, 0
							res[i].RejectCode = 1116
						}
					}
				}
				return nil, wrFailure(t, connect.CodeFailedPrecondition, "PARTIALLY_COMMITTED", res)
			}}
			_, err := paWriter(t, f).PutAll(context.Background(), PutAllRequest{Documents: tt.docs})
			var pe *PutAllError
			if !errors.As(err, &pe) {
				t.Fatalf("error %v is not *PutAllError", err)
			}
			byHash := make(map[chaintx.TxHash]string, len(signed))
			for label, raw := range signed {
				byHash[wrHash(raw)] = label
			}
			got := make([]string, len(pe.Failures))
			for i, failure := range pe.Failures {
				if failure.ID != tt.docs[failure.Index].ID || failure.Tx.State != TxRejected {
					t.Errorf("failure %d = %+v", i, failure)
				}
				got[i] = fmt.Sprintf("%d: %s", failure.Index, byHash[failure.Tx.Hash])
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("failures %q, want %q", got, tt.want)
			}
		})
	}
}

// TestPutAllBoundsTheTxsItSends pins the 1001 tx limit against what is sent: a shared embedding
// counts once, however many documents hold its chunk.
func TestPutAllBoundsTheTxsItSends(t *testing.T) {
	texts := func(from, to int) []string {
		out := make([]string, 0, to-from)
		for i := from; i < to; i++ {
			out = append(out, fmt.Sprintf("chunk %d", i))
		}
		return out
	}
	// two commits and the distinct texts of both documents, 300 of them shared
	docsOf := func(distinct int) []PutRequest {
		return []PutRequest{paDoc(1, texts(0, 600)...), paDoc(2, texts(300, distinct)...)}
	}

	t.Run("exactly the limit is sent", func(t *testing.T) {
		docs := docsOf(maxPutAllTxs - 2)
		var sent [][]byte
		res, err := paWriter(t, paOK(t, &sent)).PutAll(context.Background(), PutAllRequest{Documents: docs})
		if err != nil {
			t.Fatalf("PutAll: %v", err)
		}
		if len(sent) != maxPutAllTxs || len(res.Txs) != maxPutAllTxs {
			t.Fatalf("sent %d txs, result %d, want %d", len(sent), len(res.Txs), maxPutAllTxs)
		}
		paCheckEmbeddedBehind(t, docs, paSentLabels(t, sent, paSigned(t, docs)))
	})

	t.Run("one more is refused before sending", func(t *testing.T) {
		f := &paFake{}
		_, err := paWriter(t, f).PutAll(context.Background(), PutAllRequest{Documents: docsOf(maxPutAllTxs - 1)})
		if e := wrAsError(t, err); e.Reason != ReasonMalformedRequest {
			t.Fatalf("reason = %s", e.Reason)
		}
		if f.count("putall") != 0 || f.count("info") != 0 {
			t.Fatal("a rejected request must not reach the network")
		}
	})
}

// TestPutAllNotFinalIsPlain pins that NOT_FINAL, which rejects nothing, is a plain *Error
// carrying every hash for WaitCommitted.
func TestPutAllNotFinalIsPlain(t *testing.T) {
	f := &paFake{putAll: func(r *relayv1.PutDocumentsRequest) (*relayv1.PutDocumentsResponse, error) {
		res := wrCommitted(r.Txs, 0)
		for _, x := range res {
			x.State, x.CommittedHeight = relayv1.TxState_TX_STATE_PENDING, 0
		}
		return nil, wrFailure(t, connect.CodeDeadlineExceeded, "NOT_FINAL", res)
	}}
	_, err := paWriter(t, f).PutAll(context.Background(), PutAllRequest{Documents: paDocs()})
	var pe *PutAllError
	if errors.As(err, &pe) {
		t.Fatalf("NOT_FINAL must not be a PutAllError: %v", err)
	}
	if e := wrAsError(t, err); e.Reason != ReasonNotFinal || !e.Retryable() || len(e.Txs) != 5 {
		t.Fatalf("error = %v, txs %d", e, len(e.Txs))
	}
}

func TestPutAllResultMismatch(t *testing.T) {
	f := &paFake{putAll: func(r *relayv1.PutDocumentsRequest) (*relayv1.PutDocumentsResponse, error) {
		return &relayv1.PutDocumentsResponse{Results: wrCommitted(r.Txs[:1], 9), CommittedHeight: 9}, nil
	}}
	res, err := paWriter(t, f).PutAll(context.Background(), PutAllRequest{Documents: paDocs()})
	if err == nil || res != nil {
		t.Fatalf("got %v, %v; want an error and no result", res, err)
	}
}
