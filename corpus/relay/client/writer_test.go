package client

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1/relayv1connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
)

var wrNow = time.Unix(1700000000, 0)

// wrSigner is a deterministic ed25519 identity.
type wrSigner struct{ key ed25519.PrivateKey }

func newWRSigner() wrSigner {
	return wrSigner{key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))}
}

func (s wrSigner) Public() ed25519.PublicKey { return s.key.Public().(ed25519.PublicKey) }
func (s wrSigner) Sign(msg []byte) []byte    { return ed25519.Sign(s.key, msg) }

// wrParams are the envelope fields the default fake chain info produces.
func wrParams() chaintx.Params {
	return chaintx.Params{ChainID: 2, NetworkID: 1, CreatedHeight: 7, Time: wrNow}
}

// wrSign signs msg exactly as the Writer must.
func wrSign(msg chaintx.Message) chaintx.Tx {
	s := newWRSigner()
	p := wrParams()
	return msg.Encode(p, s.Public(), s.Sign(msg.SignBytes(p)))
}

// wrFake is an in-process IngestService; a nil func answers unimplemented.
type wrFake struct {
	relayv1connect.UnimplementedIngestServiceHandler
	mu     sync.Mutex
	calls  map[string]int
	info   func() (*relayv1.GetChainInfoResponse, error)
	status func(*relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error)
	put    func(*relayv1.PutDocumentRequest) (*relayv1.PutDocumentResponse, error)
	del    func(*relayv1.DeleteDocumentsRequest) (*relayv1.DeleteDocumentsResponse, error)
	grant  func(*relayv1.GrantReadKeyRequest) (*relayv1.GrantReadKeyResponse, error)
	revoke func(*relayv1.RevokeReadKeyRequest) (*relayv1.RevokeReadKeyResponse, error)
}

func (f *wrFake) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[name]
}

func (f *wrFake) hit(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[name]++
}

func (f *wrFake) GetChainInfo(ctx context.Context, req *connect.Request[relayv1.GetChainInfoRequest]) (*connect.Response[relayv1.GetChainInfoResponse], error) {
	f.hit("info")
	if f.info == nil {
		return connect.NewResponse(&relayv1.GetChainInfoResponse{AppliedHeight: 7, NetworkId: 1, ChainId: 2}), nil
	}
	resp, err := f.info()
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (f *wrFake) GetIngestStatus(ctx context.Context, req *connect.Request[relayv1.GetIngestStatusRequest]) (*connect.Response[relayv1.GetIngestStatusResponse], error) {
	f.hit("status")
	if f.status == nil {
		return f.UnimplementedIngestServiceHandler.GetIngestStatus(ctx, req)
	}
	resp, err := f.status(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (f *wrFake) PutDocument(ctx context.Context, req *connect.Request[relayv1.PutDocumentRequest]) (*connect.Response[relayv1.PutDocumentResponse], error) {
	f.hit("put")
	if f.put == nil {
		return f.UnimplementedIngestServiceHandler.PutDocument(ctx, req)
	}
	resp, err := f.put(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (f *wrFake) DeleteDocuments(ctx context.Context, req *connect.Request[relayv1.DeleteDocumentsRequest]) (*connect.Response[relayv1.DeleteDocumentsResponse], error) {
	f.hit("del")
	if f.del == nil {
		return f.UnimplementedIngestServiceHandler.DeleteDocuments(ctx, req)
	}
	resp, err := f.del(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (f *wrFake) GrantReadKey(ctx context.Context, req *connect.Request[relayv1.GrantReadKeyRequest]) (*connect.Response[relayv1.GrantReadKeyResponse], error) {
	f.hit("grant")
	if f.grant == nil {
		return f.UnimplementedIngestServiceHandler.GrantReadKey(ctx, req)
	}
	resp, err := f.grant(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

func (f *wrFake) RevokeReadKey(ctx context.Context, req *connect.Request[relayv1.RevokeReadKeyRequest]) (*connect.Response[relayv1.RevokeReadKeyResponse], error) {
	f.hit("revoke")
	if f.revoke == nil {
		return f.UnimplementedIngestServiceHandler.RevokeReadKey(ctx, req)
	}
	resp, err := f.revoke(req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// wrWriter serves f over httptest and returns a Writer with a fixed clock and a 1 ms poll.
func wrWriter(t *testing.T, f *wrFake, opts ...Option) *Writer {
	t.Helper()
	path, handler := relayv1connect.NewIngestServiceHandler(f)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	opts = append([]Option{WithClock(func() time.Time { return wrNow })}, opts...)
	w, err := NewWriter(srv.URL, newWRSigner(), opts...)
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	w.poll = time.Millisecond
	return w
}

// wrHash is the tx hash of raw tx bytes.
func wrHash(raw []byte) chaintx.TxHash { return chaintx.TxHash(sha256.Sum256(raw)) }

// wrCommitted answers every raw tx as committed at height h.
func wrCommitted(txs [][]byte, h uint64) []*relayv1.TxResult {
	out := make([]*relayv1.TxResult, len(txs))
	for i, raw := range txs[:] {
		sum := sha256.Sum256(raw)
		out[i] = &relayv1.TxResult{TxHash: sum[:], State: relayv1.TxState_TX_STATE_COMMITTED, CommittedHeight: h}
	}
	return out
}

func wrAsError(t *testing.T, err error) *Error {
	t.Helper()
	var ce *Error
	if !errors.As(err, &ce) {
		t.Fatalf("error %v is not *Error", err)
	}
	return ce
}

// TestNewWriterValidation pins that a nil signer, a bad base URL and an oversize TTL fail with ReasonMalformedRequest.
func TestNewWriterValidation(t *testing.T) {
	tests := []struct {
		name   string
		url    string
		signer Signer
		opts   []Option
	}{
		{name: "nil signer", url: "http://localhost:1"},
		{name: "bad url", url: "not a url", signer: newWRSigner()},
		{name: "ttl too large", url: "http://localhost:1", signer: newWRSigner(), opts: []Option{WithSignatureTTL(301 * time.Second)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, err := NewWriter(tt.url, tt.signer, tt.opts...)
			if err == nil || w != nil {
				t.Fatalf("NewWriter = %v, %v; want nil, error", w, err)
			}
			if got := wrAsError(t, err).Reason; got != ReasonMalformedRequest {
				t.Fatalf("reason = %q, want %q", got, ReasonMalformedRequest)
			}
		})
	}
}

// TestChainInfo pins that ChainInfo copies the three response fields.
func TestChainInfo(t *testing.T) {
	f := &wrFake{info: func() (*relayv1.GetChainInfoResponse, error) {
		return &relayv1.GetChainInfoResponse{AppliedHeight: 40, NetworkId: 3, ChainId: 4}, nil
	}}
	got, err := wrWriter(t, f).ChainInfo(context.Background())
	if err != nil {
		t.Fatalf("ChainInfo: %v", err)
	}
	if want := (ChainInfo{AppliedHeight: 40, NetworkID: 3, ChainID: 4}); got != want {
		t.Fatalf("ChainInfo = %+v, want %+v", got, want)
	}
}

// TestChainInfoServiceError pins that a service failure comes back as a retryable *Error.
func TestChainInfoServiceError(t *testing.T) {
	f := &wrFake{info: func() (*relayv1.GetChainInfoResponse, error) {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("starting"))
	}}
	_, err := wrWriter(t, f).ChainInfo(context.Background())
	if ce := wrAsError(t, err); !ce.Retryable() {
		t.Fatalf("unavailable error not retryable: %v", ce)
	}
}

// TestStatus pins the order, hash and state mapping of Status.
func TestStatus(t *testing.T) {
	var sent [][]byte
	f := &wrFake{status: func(r *relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error) {
		sent = r.TxHashes
		return &relayv1.GetIngestStatusResponse{Results: []*relayv1.TxResult{
			{TxHash: r.TxHashes[0], State: relayv1.TxState_TX_STATE_COMMITTED, CommittedHeight: 5},
			{TxHash: r.TxHashes[1], State: relayv1.TxState_TX_STATE_PENDING},
			{TxHash: r.TxHashes[2], State: relayv1.TxState_TX_STATE_UNKNOWN},
		}}, nil
	}}
	hashes := []chaintx.TxHash{{1}, {2}, {3}}
	got, err := wrWriter(t, f).Status(context.Background(), hashes)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(sent) != 3 || len(sent[0]) != 32 || sent[1][0] != 2 {
		t.Fatalf("sent hashes = %x", sent)
	}
	want := []TxStatus{
		{Hash: hashes[0], State: TxCommitted, Height: 5},
		{Hash: hashes[1], State: TxPending},
		{Hash: hashes[2], State: TxUnknown},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("status[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestStatusResultMismatch pins that a result count different from the hash count is an error, not a partial answer.
func TestStatusResultMismatch(t *testing.T) {
	f := &wrFake{status: func(r *relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error) {
		return &relayv1.GetIngestStatusResponse{Results: []*relayv1.TxResult{{TxHash: r.TxHashes[0]}}}, nil
	}}
	got, err := wrWriter(t, f).Status(context.Background(), []chaintx.TxHash{{1}, {2}})
	if err == nil || got != nil {
		t.Fatalf("Status = %v, %v; want nil, error", got, err)
	}
}

// TestStatusRejectsBadCount pins that 0 or over 200 hashes fail locally with ReasonMalformedRequest and send nothing.
func TestStatusRejectsBadCount(t *testing.T) {
	f := &wrFake{}
	w := wrWriter(t, f)
	for name, n := range map[string]int{"none": 0, "too many": 201} {
		t.Run(name, func(t *testing.T) {
			_, err := w.Status(context.Background(), make([]chaintx.TxHash, n))
			if got := wrAsError(t, err).Reason; got != ReasonMalformedRequest {
				t.Fatalf("reason = %q", got)
			}
		})
	}
	if c := f.count("status"); c != 0 {
		t.Fatalf("status RPC called %d times", c)
	}
}

func wrValidPut() PutRequest {
	return PutRequest{
		Collection: "c",
		ID:         chaintx.DocumentID{9},
		Version:    3,
		ModelID:    "m",
		Chunks: []Chunk{
			{ExternalID: "a", Text: []byte("alpha"), Vector: []float32{1, 2}},
			{ExternalID: "b", Text: []byte("beta"), Vector: []float32{3, 4}},
		},
	}
}

// wrPutTxs builds the txs the Writer must send for wrValidPut: the commit, then one embedding per chunk.
func wrPutTxs(t *testing.T) [][]byte {
	t.Helper()
	req := wrValidPut()
	commit, err := chaintx.DocumentCommit(chaintx.DocumentSpec{
		Chunks:     []chaintx.Chunk{{ExternalID: "a", Text: []byte("alpha")}, {ExternalID: "b", Text: []byte("beta")}},
		Collection: req.Collection, ID: req.ID, Version: req.Version,
	})
	if err != nil {
		t.Fatalf("DocumentCommit: %v", err)
	}
	out := [][]byte{wrSign(commit).Bytes()}
	for _, c := range req.Chunks {
		m, err := chaintx.EmbeddingCommit(chaintx.EmbeddingSpec{Chunk: chaintx.ChunkHashOf(c.Text), ModelID: req.ModelID, Vector: c.Vector})
		if err != nil {
			t.Fatalf("EmbeddingCommit: %v", err)
		}
		out = append(out, wrSign(m).Bytes())
	}
	return out
}

// wrFailure builds a Connect error carrying the service's ErrorInfo and a WriteFailure detail.
func wrFailure(t *testing.T, code connect.Code, reason string, results []*relayv1.TxResult) *connect.Error {
	t.Helper()
	ce := connect.NewError(code, errors.New("failed"))
	info, err := connect.NewErrorDetail(&errdetails.ErrorInfo{Reason: reason, Domain: "corpus.relay.v1"})
	if err != nil {
		t.Fatalf("ErrorInfo detail: %v", err)
	}
	ce.AddDetail(info)
	wf, err := connect.NewErrorDetail(&relayv1.WriteFailure{Results: results})
	if err != nil {
		t.Fatalf("WriteFailure detail: %v", err)
	}
	ce.AddDetail(wf)
	return ce
}

// TestPutSignsAndSubmits pins the tx order, the signed bytes, the chain-info stamping and the result mapping of Put.
func TestPutSignsAndSubmits(t *testing.T) {
	want := wrPutTxs(t)
	var sent [][]byte
	f := &wrFake{put: func(r *relayv1.PutDocumentRequest) (*relayv1.PutDocumentResponse, error) {
		sent = r.Txs
		return &relayv1.PutDocumentResponse{Results: wrCommitted(r.Txs, 9), CommittedHeight: 9}, nil
	}}
	got, err := wrWriter(t, f).Put(context.Background(), wrValidPut())
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if len(sent) != len(want) {
		t.Fatalf("sent %d txs, want %d", len(sent), len(want))
	}
	for i := range want {
		if !bytes.Equal(sent[i], want[i]) {
			t.Fatalf("tx %d differs from the expected signed encoding", i)
		}
	}
	if got.Height != 9 || len(got.Txs) != 3 {
		t.Fatalf("result = %+v", got)
	}
	for i, st := range got.Txs {
		if st.State != TxCommitted || st.Height != 9 || st.Hash != wrHash(want[i]) {
			t.Fatalf("tx status %d = %+v", i, st)
		}
	}
}

// TestPutDeduplicatesEmbeddings pins that repeated chunk text gets one embedding, with the first vector when the repeats differ.
func TestPutDeduplicatesEmbeddings(t *testing.T) {
	t.Run("same vector", func(t *testing.T) {
		var sent [][]byte
		f := &wrFake{put: func(r *relayv1.PutDocumentRequest) (*relayv1.PutDocumentResponse, error) {
			sent = r.Txs
			return &relayv1.PutDocumentResponse{Results: wrCommitted(r.Txs, 9), CommittedHeight: 9}, nil
		}}
		req := wrValidPut()
		req.Chunks = []Chunk{
			{ExternalID: "a", Text: []byte("same"), Vector: []float32{1, 2}},
			{ExternalID: "b", Text: []byte("same"), Vector: []float32{1, 2}},
		}
		if _, err := wrWriter(t, f).Put(context.Background(), req); err != nil {
			t.Fatalf("Put: %v", err)
		}
		if len(sent) != 2 {
			t.Fatalf("sent %d txs, want 1 commit + 1 embedding", len(sent))
		}
	})
	t.Run("different vector keeps the first", func(t *testing.T) {
		req := wrValidPut()
		req.Chunks = []Chunk{
			{Text: []byte("same"), Vector: []float32{1, 2}},
			{Text: []byte("same"), Vector: []float32{9, 9}},
		}
		doc, err := putDocument(req)
		if err != nil {
			t.Fatalf("putDocument: %v", err)
		}
		if len(doc.embeds) != 1 || !slices.Equal(doc.embeds[0].vector, []float32{1, 2}) {
			t.Fatalf("embeds = %+v, want one embedding with the first vector", doc.embeds)
		}
	})
}

// TestPutRejectsBadInput pins that each invalid request fails with ReasonMalformedRequest before any I/O.
func TestPutRejectsBadInput(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*PutRequest)
	}{
		{"empty collection", func(r *PutRequest) { r.Collection = "" }},
		{"no chunks", func(r *PutRequest) { r.Chunks = nil }},
		{"too many chunks", func(r *PutRequest) {
			r.Chunks = make([]Chunk, 1001)
			for i := range r.Chunks {
				r.Chunks[i] = Chunk{Text: []byte{byte(i), byte(i >> 8), 1}, Vector: []float32{1}}
			}
		}},
		{"empty model", func(r *PutRequest) { r.ModelID = "" }},
		{"empty chunk text", func(r *PutRequest) { r.Chunks[0].Text = nil }},
		{"empty vector", func(r *PutRequest) { r.Chunks[0].Vector = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &wrFake{}
			req := wrValidPut()
			tt.mutate(&req)
			got, err := wrWriter(t, f).Put(context.Background(), req)
			if got != nil {
				t.Fatalf("result = %+v, want nil", got)
			}
			if r := wrAsError(t, err).Reason; r != ReasonMalformedRequest {
				t.Fatalf("reason = %q", r)
			}
			if f.count("info")+f.count("put") != 0 {
				t.Fatal("rejected request reached the service")
			}
		})
	}
}

// TestPutServiceError pins that a rejection names the failing tx and that NOT_FINAL carries every hash and is retryable.
func TestPutServiceError(t *testing.T) {
	t.Run("chain rejected", func(t *testing.T) {
		f := &wrFake{put: func(r *relayv1.PutDocumentRequest) (*relayv1.PutDocumentResponse, error) {
			res := wrCommitted(r.Txs, 0)
			res[1].State, res[1].RejectReason, res[1].RejectCode = relayv1.TxState_TX_STATE_REJECTED, "bad vector", 12
			return nil, wrFailure(t, connect.CodeFailedPrecondition, "CHAIN_REJECTED", res)
		}}
		_, err := wrWriter(t, f).Put(context.Background(), wrValidPut())
		ce := wrAsError(t, err)
		if ce.Reason != ReasonChainRejected || ce.Retryable() {
			t.Fatalf("error = %v retryable=%v", ce, ce.Retryable())
		}
		if len(ce.Txs) != 3 || ce.Txs[1].State != TxRejected || ce.Txs[1].RejectCode != 12 || ce.Txs[1].RejectReason != "bad vector" {
			t.Fatalf("txs = %+v", ce.Txs)
		}
	})
	t.Run("not final", func(t *testing.T) {
		want := wrPutTxs(t)
		f := &wrFake{put: func(r *relayv1.PutDocumentRequest) (*relayv1.PutDocumentResponse, error) {
			res := wrCommitted(r.Txs, 0)
			for _, x := range res {
				x.State, x.CommittedHeight = relayv1.TxState_TX_STATE_PENDING, 0
			}
			return nil, wrFailure(t, connect.CodeDeadlineExceeded, "NOT_FINAL", res)
		}}
		_, err := wrWriter(t, f).Put(context.Background(), wrValidPut())
		ce := wrAsError(t, err)
		if ce.Reason != ReasonNotFinal || !ce.Retryable() || len(ce.Txs) != 3 {
			t.Fatalf("error = %v txs=%d", ce, len(ce.Txs))
		}
		for i := range want {
			if ce.Txs[i].Hash != wrHash(want[i]) {
				t.Fatalf("hash %d does not match the sent tx", i)
			}
		}
	})
}

// TestPutResultMismatch pins that a success response with the wrong result count is an error, never a partial result.
func TestPutResultMismatch(t *testing.T) {
	f := &wrFake{put: func(r *relayv1.PutDocumentRequest) (*relayv1.PutDocumentResponse, error) {
		return &relayv1.PutDocumentResponse{Results: wrCommitted(r.Txs[:1], 9), CommittedHeight: 9}, nil
	}}
	got, err := wrWriter(t, f).Put(context.Background(), wrValidPut())
	if err == nil || got != nil {
		t.Fatalf("Put = %v, %v; want nil, error", got, err)
	}
}

// wrIDs returns n distinct document ids starting at 1.
func wrIDs(n int) []chaintx.DocumentID {
	out := make([]chaintx.DocumentID, n)
	for i := range out {
		out[i] = chaintx.DocumentID{byte(i + 1), byte((i + 1) >> 8)}
	}
	return out
}

// wrLister answers ListDocuments from pages keyed by the request's page token.
type wrLister struct {
	pages map[string]*ListPage
	err   error
	reqs  []ListRequest
}

func (l *wrLister) ListDocuments(ctx context.Context, req ListRequest) (*ListPage, error) {
	l.reqs = append(l.reqs, req)
	if l.err != nil {
		return nil, l.err
	}
	return l.pages[req.PageToken], nil
}

func wrPage(ids []chaintx.DocumentID, next string) *ListPage {
	p := &ListPage{NextPageToken: next}
	for _, id := range ids {
		p.Documents = append(p.Documents, ListedDocument{ID: id})
	}
	return p
}

// wrDelFake records each DeleteDocuments batch and commits it at height 10+batch number.
func wrDelFake(batches *[][][]byte) *wrFake {
	return &wrFake{del: func(r *relayv1.DeleteDocumentsRequest) (*relayv1.DeleteDocumentsResponse, error) {
		*batches = append(*batches, r.Txs)
		h := uint64(10 + len(*batches))
		return &relayv1.DeleteDocumentsResponse{Results: wrCommitted(r.Txs, h), CommittedHeight: h}, nil
	}}
}

// TestDeleteSignsEachID pins one signed DocumentDelete per id in request order and the result mapping.
func TestDeleteSignsEachID(t *testing.T) {
	ids := wrIDs(2)
	var batches [][][]byte
	got, err := wrWriter(t, wrDelFake(&batches)).Delete(context.Background(), DeleteRequest{IDs: ids})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(batches) != 1 || len(batches[0]) != 2 {
		t.Fatalf("batches = %d", len(batches))
	}
	for i, id := range ids {
		want := wrSign(chaintx.DocumentDelete(id)).Bytes()
		if !bytes.Equal(batches[0][i], want) {
			t.Fatalf("tx %d differs from the expected signed delete", i)
		}
		if got.Txs[i].Hash != wrHash(want) || got.Txs[i].State != TxCommitted {
			t.Fatalf("status %d = %+v", i, got.Txs[i])
		}
	}
	if got.Height != 11 {
		t.Fatalf("height = %d, want 11", got.Height)
	}
}

// TestDeleteRejectsBadInput pins that no ids, over 200 ids and a repeated id fail locally with ReasonMalformedRequest.
func TestDeleteRejectsBadInput(t *testing.T) {
	dup := wrIDs(2)
	dup[1] = dup[0]
	tests := map[string][]chaintx.DocumentID{"none": nil, "too many": wrIDs(201), "duplicate": dup}
	for name, ids := range tests {
		t.Run(name, func(t *testing.T) {
			f := &wrFake{}
			_, err := wrWriter(t, f).Delete(context.Background(), DeleteRequest{IDs: ids})
			if r := wrAsError(t, err).Reason; r != ReasonMalformedRequest {
				t.Fatalf("reason = %q", r)
			}
			if f.count("info")+f.count("del") != 0 {
				t.Fatal("rejected request reached the service")
			}
		})
	}
}

// TestDeleteCollectionPagesAndBatches pins that every page is listed before deleting, ids are deleted in listing order in batches of 200, and the results are combined.
func TestDeleteCollectionPagesAndBatches(t *testing.T) {
	ids := wrIDs(260)
	lister := &wrLister{pages: map[string]*ListPage{"": wrPage(ids[:250], "t"), "t": wrPage(ids[250:], "")}}
	var batches [][][]byte
	f := wrDelFake(&batches)
	got, err := wrWriter(t, f).DeleteCollection(context.Background(), DeleteCollectionRequest{Collection: "c", Lister: lister})
	if err != nil {
		t.Fatalf("DeleteCollection: %v", err)
	}
	if len(lister.reqs) != 2 || lister.reqs[0] != (ListRequest{Collection: "c", PageSize: 100}) ||
		lister.reqs[1] != (ListRequest{Collection: "c", PageSize: 100, PageToken: "t"}) {
		t.Fatalf("list requests = %+v", lister.reqs)
	}
	if len(batches) != 2 || len(batches[0]) != 200 || len(batches[1]) != 60 {
		t.Fatalf("batch sizes wrong: %d batches", len(batches))
	}
	if !bytes.Equal(batches[1][0], wrSign(chaintx.DocumentDelete(ids[200])).Bytes()) {
		t.Fatal("second batch does not start at the 201st listed document")
	}
	if got.Height != 12 || len(got.Txs) != 260 {
		t.Fatalf("result height=%d txs=%d", got.Height, len(got.Txs))
	}
}

// TestDeleteCollectionEmpty pins that an empty collection yields an empty result, no error and no write call.
func TestDeleteCollectionEmpty(t *testing.T) {
	lister := &wrLister{pages: map[string]*ListPage{"": {}}}
	f := &wrFake{}
	got, err := wrWriter(t, f).DeleteCollection(context.Background(), DeleteCollectionRequest{Collection: "c", Lister: lister})
	if err != nil || got == nil || len(got.Txs) != 0 || got.Height != 0 {
		t.Fatalf("DeleteCollection = %+v, %v", got, err)
	}
	if f.count("del") != 0 {
		t.Fatal("delete called for an empty collection")
	}
}

// TestDeleteCollectionStopsOnError pins that a failing batch or lister returns its error with no result, and a lister *Error stays reachable with errors.As.
func TestDeleteCollectionStopsOnError(t *testing.T) {
	t.Run("batch fails", func(t *testing.T) {
		ids := wrIDs(250)
		lister := &wrLister{pages: map[string]*ListPage{"": wrPage(ids, "")}}
		n := 0
		f := &wrFake{del: func(r *relayv1.DeleteDocumentsRequest) (*relayv1.DeleteDocumentsResponse, error) {
			n++
			if n == 2 {
				return nil, connect.NewError(connect.CodeUnavailable, errors.New("down"))
			}
			return &relayv1.DeleteDocumentsResponse{Results: wrCommitted(r.Txs, 5), CommittedHeight: 5}, nil
		}}
		got, err := wrWriter(t, f).DeleteCollection(context.Background(), DeleteCollectionRequest{Collection: "c", Lister: lister})
		if got != nil || !wrAsError(t, err).Retryable() {
			t.Fatalf("DeleteCollection = %+v, %v", got, err)
		}
	})
	t.Run("lister fails", func(t *testing.T) {
		lister := &wrLister{err: &Error{Reason: ReasonNotAuthorized, Message: "no"}}
		f := &wrFake{}
		got, err := wrWriter(t, f).DeleteCollection(context.Background(), DeleteCollectionRequest{Collection: "c", Lister: lister})
		if got != nil || wrAsError(t, err).Reason != ReasonNotAuthorized {
			t.Fatalf("DeleteCollection = %+v, %v", got, err)
		}
		if f.count("del") != 0 {
			t.Fatal("delete called after a failed listing")
		}
	})
}

// TestDeleteCollectionRepeatedToken pins that a page repeating the token just sent is an error and nothing is deleted.
func TestDeleteCollectionRepeatedToken(t *testing.T) {
	ids := wrIDs(3)
	lister := &wrLister{pages: map[string]*ListPage{"": wrPage(ids[:1], "t"), "t": wrPage(ids[1:], "t")}}
	f := &wrFake{}
	got, err := wrWriter(t, f).DeleteCollection(context.Background(), DeleteCollectionRequest{Collection: "c", Lister: lister})
	if got != nil || err == nil {
		t.Fatalf("DeleteCollection = %+v, %v; want nil, error", got, err)
	}
	if f.count("del") != 0 {
		t.Fatal("delete called after a looping listing")
	}
}

// TestDeleteCollectionRejectsBadInput pins that an empty collection and a nil lister fail locally with ReasonMalformedRequest.
func TestDeleteCollectionRejectsBadInput(t *testing.T) {
	tests := map[string]DeleteCollectionRequest{
		"empty collection": {Lister: &wrLister{}},
		"nil lister":       {Collection: "c"},
	}
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			f := &wrFake{}
			_, err := wrWriter(t, f).DeleteCollection(context.Background(), req)
			if r := wrAsError(t, err).Reason; r != ReasonMalformedRequest {
				t.Fatalf("reason = %q", r)
			}
			if f.count("info")+f.count("del") != 0 {
				t.Fatal("rejected request reached the service")
			}
		})
	}
}

func wrReader() ed25519.PublicKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{8}, 32)).Public().(ed25519.PublicKey)
}

func wrGrantSpec() chaintx.GrantSpec {
	return chaintx.GrantSpec{Reader: wrReader(), Collections: []string{"a", "b"}, ExpiryUnix: 1800000000, Label: "agent"}
}

// TestGrantReadKeySigns pins the signed grant bytes sent in the request's tx field and the single-result mapping.
func TestGrantReadKeySigns(t *testing.T) {
	spec := wrGrantSpec()
	want := wrSign(chaintx.ReadKeyGrant(spec)).Bytes()
	var sent []byte
	f := &wrFake{grant: func(r *relayv1.GrantReadKeyRequest) (*relayv1.GrantReadKeyResponse, error) {
		sent = r.Tx
		return &relayv1.GrantReadKeyResponse{Result: wrCommitted([][]byte{r.Tx}, 13)[0]}, nil
	}}
	got, err := wrWriter(t, f).GrantReadKey(context.Background(), GrantRequest{Spec: spec})
	if err != nil {
		t.Fatalf("GrantReadKey: %v", err)
	}
	if !bytes.Equal(sent, want) {
		t.Fatal("sent tx differs from the expected signed grant")
	}
	if got.Height != 13 || len(got.Txs) != 1 || got.Txs[0].Hash != wrHash(want) || got.Txs[0].State != TxCommitted {
		t.Fatalf("result = %+v", got)
	}
}

// TestGrantReadKeyRejectsBadSpec pins each client-side limit of a grant, rejected with ReasonMalformedRequest before any I/O.
func TestGrantReadKeyRejectsBadSpec(t *testing.T) {
	many := make([]string, 65)
	for i := range many {
		many[i] = fmt.Sprintf("c%d", i)
	}
	tests := []struct {
		name   string
		mutate func(*chaintx.GrantSpec)
	}{
		{"short reader", func(s *chaintx.GrantSpec) { s.Reader = s.Reader[:31] }},
		{"too many collections", func(s *chaintx.GrantSpec) { s.Collections = many }},
		{"empty collection", func(s *chaintx.GrantSpec) { s.Collections = []string{""} }},
		{"long collection", func(s *chaintx.GrantSpec) { s.Collections = []string{strings.Repeat("x", 129)} }},
		{"duplicate collection", func(s *chaintx.GrantSpec) { s.Collections = []string{"a", "a"} }},
		{"negative expiry", func(s *chaintx.GrantSpec) { s.ExpiryUnix = -1 }},
		{"long label", func(s *chaintx.GrantSpec) { s.Label = strings.Repeat("x", 65) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &wrFake{}
			spec := wrGrantSpec()
			tt.mutate(&spec)
			_, err := wrWriter(t, f).GrantReadKey(context.Background(), GrantRequest{Spec: spec})
			if r := wrAsError(t, err).Reason; r != ReasonMalformedRequest {
				t.Fatalf("reason = %q", r)
			}
			if f.count("info")+f.count("grant") != 0 {
				t.Fatal("rejected request reached the service")
			}
		})
	}
}

// TestGrantReadKeyNilResult pins that a success response without a result is an error.
func TestGrantReadKeyNilResult(t *testing.T) {
	f := &wrFake{grant: func(r *relayv1.GrantReadKeyRequest) (*relayv1.GrantReadKeyResponse, error) {
		return &relayv1.GrantReadKeyResponse{}, nil
	}}
	got, err := wrWriter(t, f).GrantReadKey(context.Background(), GrantRequest{Spec: wrGrantSpec()})
	if err == nil || got != nil {
		t.Fatalf("GrantReadKey = %v, %v; want nil, error", got, err)
	}
}

// TestRevokeReadKeySigns pins the signed revoke bytes and the single-result mapping.
func TestRevokeReadKeySigns(t *testing.T) {
	want := wrSign(chaintx.ReadKeyRevoke(wrReader())).Bytes()
	var sent []byte
	f := &wrFake{revoke: func(r *relayv1.RevokeReadKeyRequest) (*relayv1.RevokeReadKeyResponse, error) {
		sent = r.Tx
		return &relayv1.RevokeReadKeyResponse{Result: wrCommitted([][]byte{r.Tx}, 14)[0]}, nil
	}}
	got, err := wrWriter(t, f).RevokeReadKey(context.Background(), wrReader())
	if err != nil {
		t.Fatalf("RevokeReadKey: %v", err)
	}
	if !bytes.Equal(sent, want) || got.Height != 14 || len(got.Txs) != 1 {
		t.Fatalf("sent equal=%v result=%+v", bytes.Equal(sent, want), got)
	}
}

// TestRevokeReadKeyRejectsBadReader pins that a reader key that is not 32 bytes fails locally with ReasonMalformedRequest.
func TestRevokeReadKeyRejectsBadReader(t *testing.T) {
	f := &wrFake{}
	_, err := wrWriter(t, f).RevokeReadKey(context.Background(), wrReader()[:31])
	if r := wrAsError(t, err).Reason; r != ReasonMalformedRequest {
		t.Fatalf("reason = %q", r)
	}
	if f.count("info")+f.count("revoke") != 0 {
		t.Fatal("rejected request reached the service")
	}
}

func wrHashes(n int) []chaintx.TxHash {
	out := make([]chaintx.TxHash, n)
	for i := range out {
		out[i] = chaintx.TxHash{byte(i + 1), byte((i + 1) >> 8)}
	}
	return out
}

// wrAnswer answers a status request with the given state for every hash.
func wrAnswer(r *relayv1.GetIngestStatusRequest, state relayv1.TxState, h uint64) *relayv1.GetIngestStatusResponse {
	resp := &relayv1.GetIngestStatusResponse{}
	for _, hash := range r.TxHashes {
		resp.Results = append(resp.Results, &relayv1.TxResult{TxHash: hash, State: state, CommittedHeight: h})
	}
	return resp
}

// TestWaitCommittedPollsUntilCommitted pins that pending txs are polled again until all commit, and that Height is the highest.
func TestWaitCommittedPollsUntilCommitted(t *testing.T) {
	var mu sync.Mutex
	n := 0
	f := &wrFake{}
	f.status = func(r *relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		resp := wrAnswer(r, relayv1.TxState_TX_STATE_COMMITTED, 11)
		if n < 3 {
			resp.Results[0].State, resp.Results[0].CommittedHeight = relayv1.TxState_TX_STATE_PENDING, 0
		} else {
			resp.Results[0].CommittedHeight = 12
		}
		return resp, nil
	}
	hashes := wrHashes(2)
	got, err := wrWriter(t, f).WaitCommitted(context.Background(), hashes)
	if err != nil {
		t.Fatalf("WaitCommitted: %v", err)
	}
	if c := f.count("status"); c != 3 {
		t.Fatalf("status polled %d times, want 3", c)
	}
	if got.Height != 12 || len(got.Txs) != 2 || got.Txs[0].Hash != hashes[0] || got.Txs[1].Height != 11 {
		t.Fatalf("result = %+v", got)
	}
}

// TestWaitCommittedContext pins that the wait ends with the context's error, wrapped and not an *Error, when ctx is done first.
func TestWaitCommittedContext(t *testing.T) {
	f := &wrFake{status: func(r *relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error) {
		return wrAnswer(r, relayv1.TxState_TX_STATE_PENDING, 0), nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := wrWriter(t, f).WaitCommitted(ctx, wrHashes(1))
	var ce *Error
	if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ce) {
		t.Fatalf("err = %v", err)
	}
}

// TestWaitCommittedServiceError pins that a failing poll ends the wait with that *Error.
func TestWaitCommittedServiceError(t *testing.T) {
	f := &wrFake{status: func(r *relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error) {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("down"))
	}}
	_, err := wrWriter(t, f).WaitCommitted(context.Background(), wrHashes(1))
	if !wrAsError(t, err).Retryable() {
		t.Fatalf("err = %v, want retryable", err)
	}
	if c := f.count("status"); c != 1 {
		t.Fatalf("status polled %d times, want 1", c)
	}
}

// TestWaitCommittedBatches pins that 250 hashes are polled in batches of 200 and the results keep input order.
func TestWaitCommittedBatches(t *testing.T) {
	var mu sync.Mutex
	var sizes []int
	f := &wrFake{status: func(r *relayv1.GetIngestStatusRequest) (*relayv1.GetIngestStatusResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		sizes = append(sizes, len(r.TxHashes))
		return wrAnswer(r, relayv1.TxState_TX_STATE_COMMITTED, 20), nil
	}}
	hashes := wrHashes(250)
	got, err := wrWriter(t, f).WaitCommitted(context.Background(), hashes)
	if err != nil {
		t.Fatalf("WaitCommitted: %v", err)
	}
	if len(sizes) != 2 || sizes[0] != 200 || sizes[1] != 50 {
		t.Fatalf("batch sizes = %v", sizes)
	}
	if got.Height != 20 || len(got.Txs) != 250 || got.Txs[0].Hash != hashes[0] || got.Txs[249].Hash != hashes[249] {
		t.Fatalf("result height=%d txs=%d", got.Height, len(got.Txs))
	}
}

// TestWaitCommittedRejectsBadCount pins that an empty hash list fails locally with ReasonMalformedRequest.
func TestWaitCommittedRejectsBadCount(t *testing.T) {
	f := &wrFake{}
	_, err := wrWriter(t, f).WaitCommitted(context.Background(), nil)
	if r := wrAsError(t, err).Reason; r != ReasonMalformedRequest {
		t.Fatalf("reason = %q", r)
	}
	if c := f.count("status"); c != 0 {
		t.Fatalf("status RPC called %d times", c)
	}
}

// TestPutUnembeddedSendsTheCommitAlone pins one signed commit with no_embeddings set and the
// caller's chunks in order.
func TestPutUnembeddedSendsTheCommitAlone(t *testing.T) {
	req := UnembeddedRequest{
		Chunks:     []chaintx.Chunk{{Text: []byte("aa"), ExternalID: "k"}, {Text: []byte("aa"), ExternalID: "k"}},
		Collection: "app", ID: chaintx.DocumentID{1}, Version: 3,
	}
	commit, err := chaintx.DocumentCommit(chaintx.DocumentSpec{ID: req.ID, Version: 3, Collection: "app", Chunks: req.Chunks})
	if err != nil {
		t.Fatal(err)
	}
	var sent *relayv1.PutDocumentRequest
	f := &wrFake{put: func(r *relayv1.PutDocumentRequest) (*relayv1.PutDocumentResponse, error) {
		sent = r
		return &relayv1.PutDocumentResponse{Results: wrCommitted(r.Txs, 9), CommittedHeight: 9}, nil
	}}
	got, err := wrWriter(t, f).PutUnembedded(context.Background(), req)
	if err != nil {
		t.Fatalf("PutUnembedded: %v", err)
	}
	if !sent.GetNoEmbeddings() || len(sent.GetTxs()) != 1 || !bytes.Equal(sent.GetTxs()[0], wrSign(commit).Bytes()) {
		t.Fatalf("sent no_embeddings=%v txs=%d, want the signed commit alone", sent.GetNoEmbeddings(), len(sent.GetTxs()))
	}
	if got.Height != 9 || len(got.Txs) != 1 || got.Txs[0].State != TxCommitted {
		t.Fatalf("result = %+v", got)
	}
}

func TestPutUnembeddedRejectsBadInput(t *testing.T) {
	chunk := []chaintx.Chunk{{Text: []byte("a")}}
	for name, req := range map[string]UnembeddedRequest{
		"no collection": {Chunks: chunk, Version: 1},
		"no chunks":     {Collection: "c", Version: 1},
		"empty chunk":   {Collection: "c", Version: 1, Chunks: []chaintx.Chunk{{}}},
	} {
		f := &wrFake{}
		_, err := wrWriter(t, f).PutUnembedded(context.Background(), req)
		if got := wrAsError(t, err).Reason; got != ReasonMalformedRequest {
			t.Errorf("%s: reason = %q", name, got)
		}
		if f.count("put") != 0 || f.count("info") != 0 {
			t.Errorf("%s: a call was made", name)
		}
	}
}
