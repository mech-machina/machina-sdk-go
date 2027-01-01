package client

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"connectrpc.com/connect"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/docfilter"
	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1/relayv1connect"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/preimage"
)

const (
	defaultSignatureTTL = 60 * time.Second
	maxSignatureTTL     = 300 * time.Second
)

// Signer is the org's ed25519 identity, injected so the package never touches a key file.
// It is satisfied by corpusctl's keys.Key. Sign returns a 64-byte ed25519 signature of msg.
type Signer interface {
	Public() ed25519.PublicKey
	Sign(msg []byte) []byte
}

// Option configures a Reader or a Writer. Options are applied in order, later wins.
type Option func(*config)

// WithClock replaces time.Now for signature expiry (tests). A nil func is ignored.
func WithClock(now func() time.Time) Option {
	return func(c *config) {
		if now != nil {
			c.now = now
		}
	}
}

// WithHTTPClient replaces the default http.Client (no client-level timeout). A nil client is
// ignored.
func WithHTTPClient(c *http.Client) Option {
	return func(cfg *config) {
		if c != nil {
			cfg.httpClient = c
		}
	}
}

// WithSignatureTTL sets how long a signed read request stays valid; the default is 60 s. A
// non-positive duration is ignored; the constructors reject one above 300 s.
func WithSignatureTTL(d time.Duration) Option {
	return func(c *config) {
		if d > 0 {
			c.ttl = d
		}
	}
}

// config is the resolved option set shared by Reader and Writer.
type config struct {
	httpClient *http.Client
	now        func() time.Time
	ttl        time.Duration
}

// newConfig applies opts over the defaults and validates the constructor arguments.
func newConfig(baseURL string, signer Signer, opts []Option) (config, error) {
	// The context governs every call's deadline, so the default client sets no Timeout.
	cfg := config{httpClient: &http.Client{}, now: time.Now, ttl: defaultSignatureTTL} //nolint:exhaustruct
	for _, o := range opts {
		o(&cfg)
	}
	u, err := url.Parse(baseURL)
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		return config{}, invalidRequest("base url must be an http or https url with a host")
	case signer == nil:
		return config{}, invalidRequest("signer is required")
	case cfg.ttl > maxSignatureTTL:
		return config{}, invalidRequest("signature ttl exceeds the service's 300 s window")
	}
	return cfg, nil
}

// QueryRequest is one retrieval pass over one collection.
type QueryRequest struct {
	// Collection is the non-empty collection id.
	Collection string
	// Org is the org to query; nil means the signer's own org. Set it to read another org's
	// collection with a read key that org granted.
	Org *chaintx.OrgID
	// Text is the query text.
	Text string
	// TopK is the number of hits wanted, 1..65535.
	TopK uint16
	// Filter narrows the query by document metadata; the zero Filter is unfiltered. Query encodes
	// it once with Filter.Encode, signs those bytes and sends them as metadata_filter. An encoding
	// fault (docfilter.ErrMalformed) is returned as a ReasonMalformedRequest *Error before any
	// request is sent.
	Filter docfilter.Filter
	// Rerank is reserved for a rerank pass and currently without effect: the node returns the same
	// hits, order and scores as without it. Leave it false. When true it is sent as rerank and a
	// single 0x01 byte is signed after the filter suffix.
	Rerank bool
}

// Hit is one ranked chunk. Fixed-size ids are copied from the wire; a shorter wire value
// leaves the rest zero.
type Hit struct {
	ChunkHash       chaintx.ChunkHash
	DocumentID      chaintx.DocumentID
	DocumentVersion uint64
	ExternalID      string
	Metadata        []byte
	Payload         []byte
	Score           float32
	// CommitTxHash is the chain transaction hash of the commit of (DocumentID, DocumentVersion),
	// the key to fetch the commit from a chain RPC and check Metadata against its metadata hash.
	// It is the zero value exactly when the relay reported no catalog record of that version; then
	// Metadata is empty too.
	CommitTxHash chaintx.TxHash
	// Provisional marks a chunk of an admitted write that is not yet committed and applied.
	Provisional bool
}

// QueryResult is the relay's answer.
type QueryResult struct {
	Hits      []Hit
	QueryHash []byte
	ServedAt  int64
	ServedBy  []byte
}

// Reader queries, lists and counts one org's collections as the signer. It is safe for
// concurrent use.
type Reader struct {
	cfg    config
	signer Signer
	query  relayv1connect.RelayQueryServiceClient
	ingest relayv1connect.IngestServiceClient
}

// NewReader returns a Reader that calls the relay Connect listener at baseURL (for example
// http://localhost:8091) and signs with signer. It validates through newConfig and makes no
// network call.
func NewReader(baseURL string, signer Signer, opts ...Option) (*Reader, error) {
	cfg, err := newConfig(baseURL, signer, opts)
	if err != nil {
		return nil, err
	}
	return &Reader{
		cfg:    cfg,
		signer: signer,
		query:  relayv1connect.NewRelayQueryServiceClient(cfg.httpClient, baseURL),
		ingest: relayv1connect.NewIngestServiceClient(cfg.httpClient, baseURL),
	}, nil
}

// envelope is the per-call replay protection and org scope of one signed read.
type envelope struct {
	org    chaintx.OrgID
	nonce  [32]byte
	expiry int64
}

func (r *Reader) newEnvelope(org *chaintx.OrgID) (envelope, error) {
	e := envelope{org: chaintx.OrgOf(r.signer.Public())}
	if org != nil {
		e.org = *org
	}
	if _, err := rand.Read(e.nonce[:]); err != nil {
		return envelope{}, fmt.Errorf("relay: generate nonce: %w", err)
	}
	e.expiry = r.cfg.now().Add(r.cfg.ttl).Unix()
	return e, nil
}

// canonicalQuery is the relay's QueryRequest preimage: org_id || uvarint(len)+collection ||
// uvarint(len)+query || be16(top_k) || nonce || be64(expiry), then uvarint(len)+filter only when
// the encoded filter is non-empty, so an unfiltered request signs the bytes it always did.
func canonicalQuery(e envelope, collection, query string, topK uint16, filter []byte, rerank bool) []byte {
	b := make([]byte, 0, 96+len(collection)+len(query)+len(filter))
	b = append(b, e.org[:]...)
	b = binary.AppendUvarint(b, uint64(len(collection)))
	b = append(b, collection...)
	b = binary.AppendUvarint(b, uint64(len(query)))
	b = append(b, query...)
	b = binary.BigEndian.AppendUint16(b, topK)
	b = append(b, e.nonce[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(e.expiry)) //nolint:gosec // expiry is a positive unix time
	if len(filter) > 0 {
		b = binary.AppendUvarint(b, uint64(len(filter)))
		b = append(b, filter...)
	}
	if rerank {
		b = append(b, 0x01)
	}
	return b
}

// Query signs and sends one retrieval request. It returns *Error for a service failure and
// for a request the client rejects before sending (empty Collection, TopK 0). Hits keep the
// relay's descending-score order; Hit.Provisional marks the ones not yet committed.
func (r *Reader) Query(ctx context.Context, req QueryRequest) (*QueryResult, error) {
	if req.Collection == "" {
		return nil, invalidRequest("collection is required")
	}
	if req.TopK == 0 {
		return nil, invalidRequest("top_k must be at least 1")
	}
	filter, err := queryFilterBytes(req.Filter)
	if err != nil {
		return nil, err
	}
	e, err := r.newEnvelope(req.Org)
	if err != nil {
		return nil, err
	}
	pub := r.signer.Public()
	resp, err := r.query.Query(ctx, connect.NewRequest(&relayv1.QueryRequest{
		OrgId:          e.org[:],
		CollectionId:   req.Collection,
		Query:          req.Text,
		TopK:           uint32(req.TopK),
		Signature:      r.signer.Sign(canonicalQuery(e, req.Collection, req.Text, req.TopK, filter, req.Rerank)),
		Nonce:          e.nonce[:],
		Expiry:         e.expiry,
		PublicKey:      pub,
		MetadataFilter: filter,
		Rerank:         req.Rerank,
	}))
	if err != nil {
		return nil, fromConnect(err)
	}
	msg := resp.Msg
	out := &QueryResult{
		Hits:      make([]Hit, 0, len(msg.GetResults())),
		QueryHash: msg.GetQueryHash(),
		ServedAt:  msg.GetServedAt(),
		ServedBy:  msg.GetServedBy(),
	}
	for _, c := range msg.GetResults() {
		out.Hits = append(out.Hits, hitOf(c))
	}
	return out, nil
}

// queryFilterBytes encodes f once; the bytes are both signed and sent. The zero Filter yields nil.
// An encoding fault is a ReasonMalformedRequest *Error naming the cause.
func queryFilterBytes(f docfilter.Filter) ([]byte, error) {
	b, err := f.Encode()
	if err != nil {
		return nil, invalidRequest(fmt.Sprintf("filter: %v", err))
	}
	return b, nil
}

// hitOf maps one wire chunk to a Hit; a shorter wire id leaves the rest zero.
func hitOf(c *relayv1.RankedChunk) Hit {
	h := Hit{
		DocumentVersion: c.GetDocumentVersion(),
		ExternalID:      c.GetExternalId(),
		Metadata:        c.GetMetadata(),
		Payload:         c.GetPayload(),
		Score:           c.GetScore(),
		Provisional:     c.GetProvisional(),
	}
	copy(h.ChunkHash[:], c.GetChunkHash())
	copy(h.DocumentID[:], c.GetDocumentId())
	copy(h.CommitTxHash[:], c.GetCommitTxHash())
	return h
}

// ListRequest pages a collection's live documents in first-commit order.
type ListRequest struct {
	// Collection is the non-empty collection id.
	Collection string
	// Org is the org whose collection is listed; nil means the signer's own org.
	Org *chaintx.OrgID
	// PageSize is sent and signed as given: 0 asks for the server default of 20, and the
	// server clamps values above 100.
	PageSize uint32
	// PageToken is the opaque NextPageToken of the previous page; empty is the first page.
	PageToken string
}

// ListPage is one page of documents. An empty NextPageToken means no more at the time of
// the call; a page may be shorter than PageSize.
type ListPage struct {
	Documents     []ListedDocument
	NextPageToken string
}

// ListedDocument is one live document with its current version.
type ListedDocument struct {
	Chunks            []ListedChunk
	FirstCommitHeight uint64
	ID                chaintx.DocumentID
	Metadata          []byte
	// Pending marks an admitted version or delete that is not yet committed and applied.
	Pending bool
	Version uint64
}

// ListedChunk is one chunk of a listed document's current version, in position order.
type ListedChunk struct {
	ExternalID string
	Hash       chaintx.ChunkHash
	Position   uint32
	Text       []byte
}

// CountRequest names the collection to count.
type CountRequest struct {
	// Collection is the non-empty collection id.
	Collection string
	// Org is the org whose collection is counted; nil means the signer's own org.
	Org *chaintx.OrgID
}

// ListDocuments signs and sends one page request. An empty or never-written collection is an
// empty page, not an error. A page token minted for another org or collection fails with
// ReasonInvalidPageToken; a caller that is neither owner nor grantee fails with
// ReasonNotAuthorized. An empty Collection is rejected before sending.
func (r *Reader) ListDocuments(ctx context.Context, req ListRequest) (*ListPage, error) {
	if req.Collection == "" {
		return nil, invalidRequest("collection is required")
	}
	e, err := r.newEnvelope(req.Org)
	if err != nil {
		return nil, err
	}
	pre := preimage.ListDocuments(preimage.ListParams{
		OrgID: e.org, Collection: req.Collection, PageSize: req.PageSize,
		PageToken: req.PageToken, Nonce: e.nonce, Expiry: e.expiry,
	})
	resp, err := r.ingest.ListDocuments(ctx, connect.NewRequest(&relayv1.ListDocumentsRequest{
		OrgId:        e.org[:],
		CollectionId: req.Collection,
		PageSize:     req.PageSize,
		PageToken:    req.PageToken,
		Nonce:        e.nonce[:],
		Expiry:       e.expiry,
		PublicKey:    r.signer.Public(),
		Signature:    r.signer.Sign(pre),
	}))
	if err != nil {
		return nil, fromConnect(err)
	}
	page := &ListPage{
		Documents:     make([]ListedDocument, 0, len(resp.Msg.GetDocuments())),
		NextPageToken: resp.Msg.GetNextPageToken(),
	}
	for _, d := range resp.Msg.GetDocuments() {
		page.Documents = append(page.Documents, listedDocumentOf(d))
	}
	return page, nil
}

func listedDocumentOf(d *relayv1.ListedDocument) ListedDocument {
	out := ListedDocument{
		FirstCommitHeight: d.GetFirstCommitHeight(),
		Metadata:          d.GetMetadata(),
		Version:           d.GetDocumentVersion(),
		Pending:           d.GetPending(),
	}
	copy(out.ID[:], d.GetDocumentId())
	if n := len(d.GetChunks()); n > 0 {
		out.Chunks = make([]ListedChunk, 0, n)
	}
	for _, c := range d.GetChunks() {
		lc := ListedChunk{ExternalID: c.GetExternalId(), Position: c.GetPosition(), Text: c.GetText()}
		copy(lc.Hash[:], c.GetChunkHash())
		out.Chunks = append(out.Chunks, lc)
	}
	return out
}

// GetRequest names one document of a collection.
type GetRequest struct {
	// Collection is the non-empty collection id.
	Collection string
	ID         chaintx.DocumentID
	// Org is the org that owns the document; nil means the signer's own org.
	Org *chaintx.OrgID
}

// Document is a live document, or the trace of a deleted one, which has only ID and Version.
type Document struct {
	ListedDocument
	Deleted bool
}

// GetDocument signs and sends one request for a document by id. A never-written document, or
// one of another collection, fails with ReasonNotFound.
func (r *Reader) GetDocument(ctx context.Context, req GetRequest) (*Document, error) {
	if req.Collection == "" {
		return nil, invalidRequest("collection is required")
	}
	e, err := r.newEnvelope(req.Org)
	if err != nil {
		return nil, err
	}
	pre := preimage.GetDocument(preimage.GetParams{
		OrgID: e.org, Collection: req.Collection, DocumentID: req.ID, Nonce: e.nonce, Expiry: e.expiry,
	})
	resp, err := r.ingest.GetDocument(ctx, connect.NewRequest(&relayv1.GetDocumentRequest{
		OrgId:        e.org[:],
		CollectionId: req.Collection,
		DocumentId:   req.ID[:],
		Nonce:        e.nonce[:],
		Expiry:       e.expiry,
		PublicKey:    r.signer.Public(),
		Signature:    r.signer.Sign(pre),
	}))
	if err != nil {
		return nil, fromConnect(err)
	}
	doc := &Document{ListedDocument: listedDocumentOf(resp.Msg.GetDocument()), Deleted: resp.Msg.GetDeleted()}
	doc.Pending = resp.Msg.GetPending()
	return doc, nil
}

// CountDocuments signs and sends one count request and returns the number of live
// documents; an empty or never-written collection returns 0 and no error.
func (r *Reader) CountDocuments(ctx context.Context, req CountRequest) (uint64, error) {
	if req.Collection == "" {
		return 0, invalidRequest("collection is required")
	}
	e, err := r.newEnvelope(req.Org)
	if err != nil {
		return 0, err
	}
	pre := preimage.CountDocuments(preimage.CountParams{
		OrgID: e.org, Collection: req.Collection, Nonce: e.nonce, Expiry: e.expiry,
	})
	resp, err := r.ingest.CountDocuments(ctx, connect.NewRequest(&relayv1.CountDocumentsRequest{
		OrgId:        e.org[:],
		CollectionId: req.Collection,
		Nonce:        e.nonce[:],
		Expiry:       e.expiry,
		PublicKey:    r.signer.Public(),
		Signature:    r.signer.Sign(pre),
	}))
	if err != nil {
		return 0, fromConnect(err)
	}
	return resp.Msg.GetCount(), nil
}
