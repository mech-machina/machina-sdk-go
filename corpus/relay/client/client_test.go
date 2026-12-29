package client

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/docfilter"
	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1/relayv1connect"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/preimage"
)

var fixedNow = time.Unix(1_700_000_000, 0)

// testSigner is an ed25519 Signer over a deterministic key.
type testSigner struct{ priv ed25519.PrivateKey }

func newTestSigner(seed byte) testSigner {
	s := make([]byte, ed25519.SeedSize)
	for i := range s {
		s[i] = seed
	}
	return testSigner{priv: ed25519.NewKeyFromSeed(s)}
}

func (s testSigner) Public() ed25519.PublicKey { return s.priv.Public().(ed25519.PublicKey) }
func (s testSigner) Sign(msg []byte) []byte    { return ed25519.Sign(s.priv, msg) }

// serve starts an httptest server with the handlers mount adds and returns its URL.
func serve(t *testing.T, mount func(mux *http.ServeMux)) string {
	t.Helper()
	mux := http.NewServeMux()
	mount(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// fakeQuery records the last QueryRequest and answers with resp or err.
type fakeQuery struct {
	relayv1connect.UnimplementedRelayQueryServiceHandler
	mu   sync.Mutex
	got  *relayv1.QueryRequest
	resp *relayv1.QueryResponse
	err  error
}

func (f *fakeQuery) Query(_ context.Context, req *connect.Request[relayv1.QueryRequest]) (*connect.Response[relayv1.QueryResponse], error) {
	f.mu.Lock()
	f.got = req.Msg
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.resp), nil
}

func (f *fakeQuery) last() *relayv1.QueryRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.got
}

func mountQuery(f *fakeQuery) func(*http.ServeMux) {
	return func(mux *http.ServeMux) {
		path, h := relayv1connect.NewRelayQueryServiceHandler(f)
		mux.Handle(path, h)
	}
}

// refCanonicalQuery is the relay's QueryRequest preimage, written independently of the client.
func refCanonicalQuery(org [32]byte, collection, query string, topK uint16, nonce []byte, expiry int64) []byte {
	b := append([]byte{}, org[:]...)
	b = binary.AppendUvarint(b, uint64(len(collection)))
	b = append(b, collection...)
	b = binary.AppendUvarint(b, uint64(len(query)))
	b = append(b, query...)
	b = binary.BigEndian.AppendUint16(b, topK)
	b = append(b, nonce...)
	b = binary.BigEndian.AppendUint64(b, uint64(expiry))
	return b
}

func ownOrg(s testSigner) [32]byte { return sha256.Sum256(s.Public()) }

// TestRelayProtoWireFields pins the corpus.relay.v1 additions by number: QueryRequest
// metadata_filter 9, RankedChunk commit_tx_hash 9 and ListedDocument commit_tx_hash 6.
func TestRelayProtoWireFields(t *testing.T) {
	q := (&relayv1.QueryRequest{}).ProtoReflect().Descriptor().Fields().ByName("metadata_filter")
	if q == nil || q.Number() != 9 {
		t.Errorf("QueryRequest.metadata_filter = %v, want field 9", q)
	}
	c := (&relayv1.RankedChunk{}).ProtoReflect().Descriptor().Fields().ByName("commit_tx_hash")
	if c == nil || c.Number() != 9 {
		t.Errorf("RankedChunk.commit_tx_hash = %v, want field 9", c)
	}
	d := (&relayv1.ListedDocument{}).ProtoReflect().Descriptor().Fields().ByName("commit_tx_hash")
	if d == nil || d.Number() != 6 {
		t.Errorf("ListedDocument.commit_tx_hash = %v, want field 6", d)
	}
}

// TestNewReaderValidation pins constructor argument checks: a nil signer, a bad base URL and a
// signature TTL above the service's 300 s window fail with ReasonMalformedRequest.
func TestNewReaderValidation(t *testing.T) {
	s := newTestSigner(1)
	cases := []struct {
		name string
		url  string
		sg   Signer
		opts []Option
		ok   bool
	}{
		{"valid", "http://localhost:8091", s, nil, true},
		{"valid https with ttl at the limit", "https://relay.example", s, []Option{WithSignatureTTL(300 * time.Second)}, true},
		{"non-positive ttl ignored", "http://localhost:8091", s, []Option{WithSignatureTTL(0)}, true},
		{"nil signer", "http://localhost:8091", nil, nil, false},
		{"empty url", "", s, nil, false},
		{"no scheme", "localhost:8091", s, nil, false},
		{"unsupported scheme", "ftp://localhost", s, nil, false},
		{"ttl too long", "http://localhost:8091", s, []Option{WithSignatureTTL(301 * time.Second)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewReader(tc.url, tc.sg, tc.opts...)
			if tc.ok {
				if err != nil || r == nil {
					t.Fatalf("NewReader = %v, %v", r, err)
				}
				return
			}
			var ce *Error
			if !errors.As(err, &ce) || ce.Reason != ReasonMalformedRequest {
				t.Fatalf("err = %v, want MALFORMED_REQUEST *Error", err)
			}
		})
	}
}

// TestQuerySignsCanonicalPreimage pins the signed bytes, org, public key, nonce and expiry of a
// query, with the default and a custom signature TTL.
func TestQuerySignsCanonicalPreimage(t *testing.T) {
	cases := []struct {
		name string
		opts []Option
		ttl  time.Duration
	}{
		{"default ttl", nil, 60 * time.Second},
		{"custom ttl", []Option{WithSignatureTTL(10 * time.Second)}, 10 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeQuery{resp: &relayv1.QueryResponse{}}
			s := newTestSigner(2)
			opts := append([]Option{WithClock(func() time.Time { return fixedNow })}, tc.opts...)
			r, err := NewReader(serve(t, mountQuery(f)), s, opts...)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.Query(context.Background(), QueryRequest{Collection: "world__notes", Text: "who am i", TopK: 5}); err != nil {
				t.Fatal(err)
			}
			got := f.last()
			org := ownOrg(s)
			wantExpiry := fixedNow.Add(tc.ttl).Unix()
			if got.GetExpiry() != wantExpiry {
				t.Errorf("expiry = %d, want %d", got.GetExpiry(), wantExpiry)
			}
			if string(got.GetOrgId()) != string(org[:]) || string(got.GetPublicKey()) != string(s.Public()) {
				t.Errorf("org or public key not the signer's")
			}
			if len(got.GetNonce()) != 32 || got.GetTopK() != 5 || got.GetCollectionId() != "world__notes" || got.GetQuery() != "who am i" {
				t.Errorf("request fields wrong: %+v", got)
			}
			pre := refCanonicalQuery(org, "world__notes", "who am i", 5, got.GetNonce(), wantExpiry)
			if !ed25519.Verify(s.Public(), pre, got.GetSignature()) {
				t.Error("signature does not verify over the canonical query preimage")
			}
		})
	}
}

// TestQueryOrgOverride pins that a set Org is both sent and signed, for a read-key grantee.
func TestQueryOrgOverride(t *testing.T) {
	f := &fakeQuery{resp: &relayv1.QueryResponse{}}
	s := newTestSigner(3)
	other := chaintx.OrgID{9, 9, 9}
	r, err := NewReader(serve(t, mountQuery(f)), s, WithClock(func() time.Time { return fixedNow }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Query(context.Background(), QueryRequest{Collection: "c", Text: "q", TopK: 1, Org: &other}); err != nil {
		t.Fatal(err)
	}
	got := f.last()
	if string(got.GetOrgId()) != string(other[:]) {
		t.Fatalf("org id = %x, want %x", got.GetOrgId(), other[:])
	}
	pre := refCanonicalQuery(other, "c", "q", 1, got.GetNonce(), got.GetExpiry())
	if !ed25519.Verify(s.Public(), pre, got.GetSignature()) {
		t.Error("signature does not cover the overridden org")
	}
}

// TestQueryMapsHits pins the field-by-field mapping of ranked chunks, including the document
// id, version, external id and metadata, and the query-level fields.
func TestQueryMapsHits(t *testing.T) {
	doc := make([]byte, 32)
	doc[0] = 7
	hash := make([]byte, 32)
	hash[31] = 3
	f := &fakeQuery{resp: &relayv1.QueryResponse{
		QueryHash: []byte{1, 2, 3},
		ServedBy:  []byte{4, 5},
		ServedAt:  1234,
		Results: []*relayv1.RankedChunk{
			{ChunkHash: hash, Score: 0.75, Payload: []byte("text"), DocumentId: doc, ExternalId: "ext-1", Metadata: []byte("meta"), DocumentVersion: 4},
			{ChunkHash: hash, Score: 0.5},
		},
	}}
	r, err := NewReader(serve(t, mountQuery(f)), newTestSigner(4))
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Query(context.Background(), QueryRequest{Collection: "c", Text: "q", TopK: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 2 || res.ServedAt != 1234 || string(res.QueryHash) != "\x01\x02\x03" || string(res.ServedBy) != "\x04\x05" {
		t.Fatalf("result = %+v", res)
	}
	h := res.Hits[0]
	if h.Score != 0.75 || string(h.Payload) != "text" || h.ExternalID != "ext-1" || string(h.Metadata) != "meta" ||
		h.DocumentVersion != 4 || h.DocumentID[0] != 7 || h.ChunkHash[31] != 3 {
		t.Errorf("hit 0 = %+v", h)
	}
	if res.Hits[1].ExternalID != "" || res.Hits[1].DocumentVersion != 0 || res.Hits[1].Metadata != nil {
		t.Errorf("hit 1 = %+v", res.Hits[1])
	}
}

// TestQuerySignsFilterSuffix pins that a filter is appended after the expiry as uvarint(len)
// plus the bytes, that exactly those bytes are sent as metadata_filter, and that the signature
// covers them.
func TestQuerySignsFilterSuffix(t *testing.T) {
	filter := docfilter.And(docfilter.Exists("lang"), docfilter.Not(docfilter.Exists("draft")))
	want, err := filter.Encode()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeQuery{resp: &relayv1.QueryResponse{}}
	s := newTestSigner(6)
	r, err := NewReader(serve(t, mountQuery(f)), s, WithClock(func() time.Time { return fixedNow }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Query(context.Background(), QueryRequest{Collection: "c", Text: "q", TopK: 3, Filter: filter}); err != nil {
		t.Fatal(err)
	}
	got := f.last()
	if string(got.GetMetadataFilter()) != string(want) {
		t.Fatalf("metadata_filter = %x, want %x", got.GetMetadataFilter(), want)
	}
	org := ownOrg(s)
	pre := refCanonicalQuery(org, "c", "q", 3, got.GetNonce(), fixedNow.Add(defaultSignatureTTL).Unix())
	pre = binary.AppendUvarint(pre, uint64(len(want)))
	pre = append(pre, want...)
	if !ed25519.Verify(s.Public(), pre, got.GetSignature()) {
		t.Error("signature does not verify over the unfiltered preimage plus the filter suffix")
	}
}

// TestQueryRejectsBadFilter pins that a filter that cannot be encoded fails with
// ReasonMalformedRequest before any request is sent.
func TestQueryRejectsBadFilter(t *testing.T) {
	f := &fakeQuery{resp: &relayv1.QueryResponse{}}
	r, err := NewReader(serve(t, mountQuery(f)), newTestSigner(7))
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Query(context.Background(), QueryRequest{Collection: "c", Text: "q", TopK: 1, Filter: docfilter.And()})
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonMalformedRequest {
		t.Fatalf("error = %v, want *Error with ReasonMalformedRequest", err)
	}
	if f.last() != nil {
		t.Error("a request was sent for a filter that does not encode")
	}
}

// TestQueryMapsCommitTxHash pins that a hit carries the wire commit_tx_hash, a short value
// leaves the rest zero, and an absent one is the zero hash.
func TestQueryMapsCommitTxHash(t *testing.T) {
	full := make([]byte, 32)
	for i := range full {
		full[i] = byte(i + 1)
	}
	f := &fakeQuery{resp: &relayv1.QueryResponse{Results: []*relayv1.RankedChunk{
		{CommitTxHash: full},
		{CommitTxHash: []byte{9, 8}},
		{},
	}}}
	r, err := NewReader(serve(t, mountQuery(f)), newTestSigner(8))
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Query(context.Background(), QueryRequest{Collection: "c", Text: "q", TopK: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 3 || string(res.Hits[0].CommitTxHash[:]) != string(full) {
		t.Fatalf("hit 0 commit hash = %x, want %x", res.Hits[0].CommitTxHash, full)
	}
	if res.Hits[1].CommitTxHash[0] != 9 || res.Hits[1].CommitTxHash[1] != 8 || res.Hits[1].CommitTxHash[2] != 0 {
		t.Errorf("hit 1 commit hash = %x, want 0908 then zeros", res.Hits[1].CommitTxHash)
	}
	if res.Hits[2].CommitTxHash != (chaintx.TxHash{}) {
		t.Errorf("hit 2 commit hash = %x, want zero", res.Hits[2].CommitTxHash)
	}
	if f.last().GetMetadataFilter() != nil {
		t.Errorf("an unfiltered query sent metadata_filter %x", f.last().GetMetadataFilter())
	}
}

// TestQueryRejectsBadInput pins that TopK 0 and an empty Collection fail before any request.
func TestQueryRejectsBadInput(t *testing.T) {
	f := &fakeQuery{resp: &relayv1.QueryResponse{}}
	r, err := NewReader(serve(t, mountQuery(f)), newTestSigner(5))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		req  QueryRequest
	}{
		{"zero top k", QueryRequest{Collection: "c", Text: "q"}},
		{"empty collection", QueryRequest{Text: "q", TopK: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.Query(context.Background(), tc.req)
			var ce *Error
			if !errors.As(err, &ce) || ce.Reason != ReasonMalformedRequest {
				t.Fatalf("err = %v, want MALFORMED_REQUEST", err)
			}
		})
	}
	if f.last() != nil {
		t.Error("the server was called")
	}
}

// TestQueryServiceError pins that a service failure surfaces as *Error with its Reason.
func TestQueryServiceError(t *testing.T) {
	e := connect.NewError(connect.CodePermissionDenied, errors.New("nope"))
	d, err := connect.NewErrorDetail(&errdetails.ErrorInfo{Domain: "corpus.relay.v1", Reason: "NOT_AUTHORIZED"})
	if err != nil {
		t.Fatal(err)
	}
	e.AddDetail(d)
	f := &fakeQuery{err: e}
	r, err := NewReader(serve(t, mountQuery(f)), newTestSigner(6))
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Query(context.Background(), QueryRequest{Collection: "c", Text: "q", TopK: 1})
	var ce *Error
	if !errors.As(err, &ce) || ce.Reason != ReasonNotAuthorized {
		t.Fatalf("err = %v, want NOT_AUTHORIZED", err)
	}
}

type countingTransport struct {
	mu sync.Mutex
	n  int
}

func (c *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	return http.DefaultTransport.RoundTrip(req)
}

// TestWithHTTPClient pins that the injected http.Client carries the call.
func TestWithHTTPClient(t *testing.T) {
	f := &fakeQuery{resp: &relayv1.QueryResponse{}}
	ct := &countingTransport{}
	r, err := NewReader(serve(t, mountQuery(f)), newTestSigner(7), WithHTTPClient(&http.Client{Transport: ct}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Query(context.Background(), QueryRequest{Collection: "c", Text: "q", TopK: 1}); err != nil {
		t.Fatal(err)
	}
	if ct.n != 1 {
		t.Errorf("transport used %d times, want 1", ct.n)
	}
}

// fakeIngest records the last list and count requests and answers with the canned values.
type fakeIngest struct {
	relayv1connect.UnimplementedIngestServiceHandler
	mu       sync.Mutex
	gotList  *relayv1.ListDocumentsRequest
	gotCount *relayv1.CountDocumentsRequest
	list     *relayv1.ListDocumentsResponse
	count    uint64
	err      error
}

func (f *fakeIngest) ListDocuments(_ context.Context, req *connect.Request[relayv1.ListDocumentsRequest]) (*connect.Response[relayv1.ListDocumentsResponse], error) {
	f.mu.Lock()
	f.gotList = req.Msg
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.list), nil
}

func (f *fakeIngest) CountDocuments(_ context.Context, req *connect.Request[relayv1.CountDocumentsRequest]) (*connect.Response[relayv1.CountDocumentsResponse], error) {
	f.mu.Lock()
	f.gotCount = req.Msg
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&relayv1.CountDocumentsResponse{Count: f.count}), nil
}

func mountIngest(f *fakeIngest) func(*http.ServeMux) {
	return func(mux *http.ServeMux) {
		path, h := relayv1connect.NewIngestServiceHandler(f)
		mux.Handle(path, h)
	}
}

func newIngestReader(t *testing.T, f *fakeIngest, s testSigner) *Reader {
	t.Helper()
	r, err := NewReader(serve(t, mountIngest(f)), s, WithClock(func() time.Time { return fixedNow }))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestListDocumentsSignsPreimage pins the list signature over the C6 preimage, with page size
// and token exactly as sent (0 stays 0, nothing is clamped).
func TestListDocumentsSignsPreimage(t *testing.T) {
	cases := []struct {
		name  string
		size  uint32
		token string
	}{
		{"defaults", 0, ""},
		{"over the server clamp", 500, "tok-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeIngest{list: &relayv1.ListDocumentsResponse{}}
			s := newTestSigner(10)
			r := newIngestReader(t, f, s)
			if _, err := r.ListDocuments(context.Background(), ListRequest{Collection: "col", PageSize: tc.size, PageToken: tc.token}); err != nil {
				t.Fatal(err)
			}
			got := f.gotList
			var nonce [32]byte
			copy(nonce[:], got.GetNonce())
			pre := preimage.ListDocuments(preimage.ListParams{
				OrgID: ownOrg(s), Collection: "col", PageSize: tc.size, PageToken: tc.token,
				Nonce: nonce, Expiry: fixedNow.Add(60 * time.Second).Unix(),
			})
			if got.GetPageSize() != tc.size || got.GetPageToken() != tc.token || len(got.GetNonce()) != 32 ||
				got.GetExpiry() != fixedNow.Add(60*time.Second).Unix() || string(got.GetPublicKey()) != string(s.Public()) {
				t.Errorf("request fields wrong: %+v", got)
			}
			if !ed25519.Verify(s.Public(), pre, got.GetSignature()) {
				t.Error("signature does not verify over the ListDocuments preimage")
			}
		})
	}
}

// TestCountDocumentsSignsPreimage pins the count signature over the C6 preimage and the
// returned count.
func TestCountDocumentsSignsPreimage(t *testing.T) {
	f := &fakeIngest{count: 42}
	s := newTestSigner(11)
	r := newIngestReader(t, f, s)
	n, err := r.CountDocuments(context.Background(), CountRequest{Collection: "col"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 42 {
		t.Errorf("count = %d, want 42", n)
	}
	got := f.gotCount
	var nonce [32]byte
	copy(nonce[:], got.GetNonce())
	pre := preimage.CountDocuments(preimage.CountParams{
		OrgID: ownOrg(s), Collection: "col", Nonce: nonce, Expiry: fixedNow.Add(60 * time.Second).Unix(),
	})
	if !ed25519.Verify(s.Public(), pre, got.GetSignature()) {
		t.Error("signature does not verify over the CountDocuments preimage")
	}
}

// TestReadsOrgOverride pins that a set Org is sent and signed by both list and count.
func TestReadsOrgOverride(t *testing.T) {
	f := &fakeIngest{list: &relayv1.ListDocumentsResponse{}}
	s := newTestSigner(12)
	r := newIngestReader(t, f, s)
	other := chaintx.OrgID{5, 5, 5}
	ctx := context.Background()
	if _, err := r.ListDocuments(ctx, ListRequest{Collection: "col", Org: &other}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CountDocuments(ctx, CountRequest{Collection: "col", Org: &other}); err != nil {
		t.Fatal(err)
	}
	if string(f.gotList.GetOrgId()) != string(other[:]) || string(f.gotCount.GetOrgId()) != string(other[:]) {
		t.Fatal("org id not overridden")
	}
	var ln, cn [32]byte
	copy(ln[:], f.gotList.GetNonce())
	copy(cn[:], f.gotCount.GetNonce())
	exp := fixedNow.Add(60 * time.Second).Unix()
	if !ed25519.Verify(s.Public(), preimage.ListDocuments(preimage.ListParams{OrgID: other, Collection: "col", Nonce: ln, Expiry: exp}), f.gotList.GetSignature()) {
		t.Error("list signature does not cover the overridden org")
	}
	if !ed25519.Verify(s.Public(), preimage.CountDocuments(preimage.CountParams{OrgID: other, Collection: "col", Nonce: cn, Expiry: exp}), f.gotCount.GetSignature()) {
		t.Error("count signature does not cover the overridden org")
	}
}

// TestListDocumentsMapsPage pins the mapping of documents, chunks, metadata and the next
// page token, in the order received.
func TestListDocumentsMapsPage(t *testing.T) {
	id1, id2 := make([]byte, 32), make([]byte, 32)
	id1[0], id2[0] = 1, 2
	h := make([]byte, 32)
	h[31] = 9
	f := &fakeIngest{list: &relayv1.ListDocumentsResponse{
		NextPageToken: "next",
		Documents: []*relayv1.ListedDocument{
			{DocumentId: id1, DocumentVersion: 3, FirstCommitHeight: 10, Metadata: []byte("m"), Chunks: []*relayv1.ListedChunk{
				{ChunkHash: h, Position: 0, Text: []byte("a"), ExternalId: "e0"},
				{ChunkHash: h, Position: 1, Text: []byte("b")},
			}},
			{DocumentId: id2, DocumentVersion: 1, FirstCommitHeight: 11},
		},
	}}
	r := newIngestReader(t, f, newTestSigner(13))
	page, err := r.ListDocuments(context.Background(), ListRequest{Collection: "col"})
	if err != nil {
		t.Fatal(err)
	}
	if page.NextPageToken != "next" || len(page.Documents) != 2 {
		t.Fatalf("page = %+v", page)
	}
	d := page.Documents[0]
	if d.ID[0] != 1 || d.Version != 3 || d.FirstCommitHeight != 10 || string(d.Metadata) != "m" || len(d.Chunks) != 2 {
		t.Fatalf("doc 0 = %+v", d)
	}
	c := d.Chunks[1]
	if c.Hash[31] != 9 || c.Position != 1 || string(c.Text) != "b" || d.Chunks[0].ExternalID != "e0" {
		t.Errorf("chunks = %+v", d.Chunks)
	}
	if page.Documents[1].ID[0] != 2 || page.Documents[1].Chunks != nil {
		t.Errorf("doc 1 = %+v", page.Documents[1])
	}
}

// TestReadsRejectEmptyCollection pins that an empty Collection fails before any request.
func TestReadsRejectEmptyCollection(t *testing.T) {
	f := &fakeIngest{list: &relayv1.ListDocumentsResponse{}}
	r := newIngestReader(t, f, newTestSigner(14))
	_, lerr := r.ListDocuments(context.Background(), ListRequest{})
	_, cerr := r.CountDocuments(context.Background(), CountRequest{})
	for name, err := range map[string]error{"list": lerr, "count": cerr} {
		var ce *Error
		if !errors.As(err, &ce) || ce.Reason != ReasonMalformedRequest {
			t.Errorf("%s: err = %v, want MALFORMED_REQUEST", name, err)
		}
	}
	if f.gotList != nil || f.gotCount != nil {
		t.Error("the server was called")
	}
}

// TestListDocumentsServiceError pins that a service failure surfaces as *Error with its Reason.
func TestListDocumentsServiceError(t *testing.T) {
	e := connect.NewError(connect.CodeInvalidArgument, errors.New("bad token"))
	d, err := connect.NewErrorDetail(&errdetails.ErrorInfo{Domain: "corpus.relay.v1", Reason: "INVALID_PAGE_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	e.AddDetail(d)
	r := newIngestReader(t, &fakeIngest{err: e}, newTestSigner(15))
	_, err = r.ListDocuments(context.Background(), ListRequest{Collection: "col", PageToken: "x"})
	var ce *Error
	if !errors.As(err, &ce) || ce.Reason != ReasonInvalidPageToken {
		t.Fatalf("err = %v, want INVALID_PAGE_TOKEN", err)
	}
}

// TestQuerySignsAndSendsRerank pins that Rerank is sent as the rerank field, that the signature
// covers the preimage plus one 0x01 byte, and that an absent flag leaves both unchanged.
func TestQuerySignsAndSendsRerank(t *testing.T) {
	for _, rerank := range []bool{false, true} {
		f := &fakeQuery{resp: &relayv1.QueryResponse{}}
		s := newTestSigner(8)
		r, err := NewReader(serve(t, mountQuery(f)), s, WithClock(func() time.Time { return fixedNow }))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Query(context.Background(), QueryRequest{Collection: "c", Text: "q", TopK: 3, Rerank: rerank}); err != nil {
			t.Fatal(err)
		}
		got := f.last()
		if got.GetRerank() != rerank {
			t.Fatalf("rerank = %v, want %v", got.GetRerank(), rerank)
		}
		pre := refCanonicalQuery(ownOrg(s), "c", "q", 3, got.GetNonce(), fixedNow.Add(defaultSignatureTTL).Unix())
		if rerank {
			pre = append(pre, 0x01)
		}
		if !ed25519.Verify(s.Public(), pre, got.GetSignature()) {
			t.Errorf("rerank=%v: signature does not verify over the expected preimage", rerank)
		}
	}
}

type fakeGet struct {
	relayv1connect.UnimplementedIngestServiceHandler
	req  *relayv1.GetDocumentRequest
	resp *relayv1.GetDocumentResponse
	err  error
}

func (f *fakeGet) GetDocument(_ context.Context, req *connect.Request[relayv1.GetDocumentRequest]) (*connect.Response[relayv1.GetDocumentResponse], error) {
	f.req = req.Msg
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.resp), nil
}

func newGetReader(t *testing.T, f *fakeGet, s testSigner) *Reader {
	t.Helper()
	url := serve(t, func(mux *http.ServeMux) { mux.Handle(relayv1connect.NewIngestServiceHandler(f)) })
	r, err := NewReader(url, s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestGetDocumentSignsAndMaps pins the signed preimage and the mapping of a live and a deleted answer.
func TestGetDocumentSignsAndMaps(t *testing.T) {
	s := newTestSigner(7)
	id := chaintx.DocumentID{4}
	f := &fakeGet{resp: &relayv1.GetDocumentResponse{Document: &relayv1.ListedDocument{
		DocumentId: id[:], DocumentVersion: 2,
		Chunks: []*relayv1.ListedChunk{{Text: []byte("v"), ExternalId: "k"}},
	}}}
	got, err := newGetReader(t, f, s).GetDocument(context.Background(), GetRequest{Collection: "app", ID: id})
	if err != nil {
		t.Fatalf("GetDocument: %v", err)
	}
	if got.Deleted || got.Version != 2 || got.ID != id || len(got.Chunks) != 1 || got.Chunks[0].ExternalID != "k" {
		t.Fatalf("document = %+v", got)
	}
	pre := preimage.GetDocument(preimage.GetParams{
		OrgID: ownOrg(s), Collection: "app", DocumentID: id,
		Nonce: [32]byte(f.req.GetNonce()), Expiry: f.req.GetExpiry(),
	})
	if !ed25519.Verify(s.Public(), pre, f.req.GetSignature()) {
		t.Fatal("signature does not cover the GetDocument preimage")
	}

	f.resp = &relayv1.GetDocumentResponse{Deleted: true, Document: &relayv1.ListedDocument{DocumentId: id[:], DocumentVersion: 5}}
	got, err = newGetReader(t, f, s).GetDocument(context.Background(), GetRequest{Collection: "app", ID: id})
	if err != nil || !got.Deleted || got.Version != 5 {
		t.Fatalf("deleted document = %+v, %v", got, err)
	}
}

func TestGetDocumentErrors(t *testing.T) {
	s := newTestSigner(7)
	ce := connect.NewError(connect.CodeNotFound, errors.New("no such document"))
	d, err := connect.NewErrorDetail(&errdetails.ErrorInfo{Reason: "NOT_FOUND", Domain: "corpus.relay.v1"})
	if err != nil {
		t.Fatal(err)
	}
	ce.AddDetail(d)
	r := newGetReader(t, &fakeGet{err: ce}, s)
	var re *Error
	if _, err := r.GetDocument(context.Background(), GetRequest{Collection: "app"}); !errors.As(err, &re) || re.Reason != ReasonNotFound {
		t.Fatalf("err = %v, want NOT_FOUND", err)
	}
	if _, err := r.GetDocument(context.Background(), GetRequest{}); !errors.As(err, &re) || re.Reason != ReasonMalformedRequest {
		t.Fatalf("err = %v, want MALFORMED_REQUEST", err)
	}
}
