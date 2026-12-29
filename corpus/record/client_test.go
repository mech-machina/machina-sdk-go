package record_test

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1/relayv1connect"

	"github.com/mech-machina/machina-sdk-go/corpus/record"
	"github.com/mech-machina/machina-sdk-go/corpus/record/recordtest"
)

type testSigner struct{ key ed25519.PrivateKey }

func (s testSigner) Public() ed25519.PublicKey { return s.key.Public().(ed25519.PublicKey) }
func (s testSigner) Sign(msg []byte) []byte    { return ed25519.Sign(s.key, msg) }

type fakeDoc struct {
	version    uint64
	deleted    bool
	collection string
	chunks     []*relayv1.ListedChunk
}

// fakeRelay keeps the documents of one org by the chain's version rule.
type fakeRelay struct {
	relayv1connect.UnimplementedIngestServiceHandler
	mu    sync.Mutex
	docs  map[string]*fakeDoc
	order []string
	// refuse, when set, fails every write with its reason
	refuse string
}

// fields splits one protobuf message into its length-delimited fields and its varints.
func fields(b []byte) (map[protowire.Number][][]byte, map[protowire.Number]uint64) {
	ld, vi := map[protowire.Number][][]byte{}, map[protowire.Number]uint64{}
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		b = b[n:]
		switch typ {
		case protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			ld[num], b = append(ld[num], v), b[m:]
		case protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			vi[num], b = v, b[m:]
		default:
			b = b[protowire.ConsumeFieldValue(num, typ, b):]
		}
	}
	return ld, vi
}

// message returns the body of the Any a signed transaction carries.
func message(tx []byte) []byte {
	outer, _ := fields(tx)
	inner, _ := fields(outer[2][0])
	return inner[2][0]
}

func refusal(code connect.Code, reason string, details ...proto.Message) error {
	err := connect.NewError(code, errors.New(reason))
	for _, m := range append(details, &errdetails.ErrorInfo{Domain: "corpus.relay.v1", Reason: reason}) {
		if d, derr := connect.NewErrorDetail(m); derr == nil {
			err.AddDetail(d)
		}
	}
	return err
}

func (f *fakeRelay) GetChainInfo(context.Context, *connect.Request[relayv1.GetChainInfoRequest]) (*connect.Response[relayv1.GetChainInfoResponse], error) {
	return connect.NewResponse(&relayv1.GetChainInfoResponse{AppliedHeight: 1, ChainId: 1, NetworkId: 1}), nil
}

func (f *fakeRelay) PutDocument(_ context.Context, req *connect.Request[relayv1.PutDocumentRequest]) (*connect.Response[relayv1.PutDocumentResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != "" {
		return nil, refusal(connect.CodeInvalidArgument, f.refuse)
	}
	if !req.Msg.GetNoEmbeddings() || len(req.Msg.GetTxs()) != 1 {
		return nil, errors.New("want one commit with no_embeddings")
	}
	ld, vi := fields(message(req.Msg.GetTxs()[0]))
	id, collection, version := string(ld[1][0]), string(ld[4][0]), vi[2]
	old := f.docs[id]
	if old != nil && old.version >= version {
		return nil, refusal(connect.CodeFailedPrecondition, "CHAIN_REJECTED", &relayv1.WriteFailure{Results: []*relayv1.TxResult{{
			State: relayv1.TxState_TX_STATE_REJECTED, RejectReason: "consensus: document: stale document version",
		}}})
	}
	doc := &fakeDoc{version: version, collection: collection}
	for _, raw := range ld[5] {
		entry, pos := fields(raw)
		doc.chunks = append(doc.chunks, &relayv1.ListedChunk{
			Text: entry[2][0], ExternalId: string(entry[3][0]), Position: uint32(pos[4]),
		})
	}
	if old == nil {
		f.order = append(f.order, id)
	}
	f.docs[id] = doc
	return connect.NewResponse(&relayv1.PutDocumentResponse{Results: []*relayv1.TxResult{{State: relayv1.TxState_TX_STATE_COMMITTED}}}), nil
}

func (f *fakeRelay) DeleteDocuments(_ context.Context, req *connect.Request[relayv1.DeleteDocumentsRequest]) (*connect.Response[relayv1.DeleteDocumentsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ld, _ := fields(message(req.Msg.GetTxs()[0]))
	f.docs[string(ld[1][0])].deleted = true
	return connect.NewResponse(&relayv1.DeleteDocumentsResponse{Results: []*relayv1.TxResult{{State: relayv1.TxState_TX_STATE_COMMITTED}}}), nil
}

func listed(id string, d *fakeDoc) *relayv1.ListedDocument {
	out := &relayv1.ListedDocument{DocumentId: []byte(id), DocumentVersion: d.version}
	if !d.deleted {
		out.Chunks = d.chunks
	}
	return out
}

func (f *fakeRelay) GetDocument(_ context.Context, req *connect.Request[relayv1.GetDocumentRequest]) (*connect.Response[relayv1.GetDocumentResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := string(req.Msg.GetDocumentId())
	d := f.docs[id]
	if d == nil || d.collection != req.Msg.GetCollectionId() {
		return nil, refusal(connect.CodeNotFound, "NOT_FOUND")
	}
	return connect.NewResponse(&relayv1.GetDocumentResponse{Document: listed(id, d), Deleted: d.deleted}), nil
}

func (f *fakeRelay) ListDocuments(_ context.Context, req *connect.Request[relayv1.ListDocumentsRequest]) (*connect.Response[relayv1.ListDocumentsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var live []*relayv1.ListedDocument
	for _, id := range f.order {
		if d := f.docs[id]; !d.deleted && d.collection == req.Msg.GetCollectionId() {
			live = append(live, listed(id, d))
		}
	}
	from, _ := strconv.Atoi(req.Msg.GetPageToken())
	to := min(from+int(req.Msg.GetPageSize()), len(live))
	resp := &relayv1.ListDocumentsResponse{Documents: slices.Clone(live[from:to])}
	if to < len(live) {
		resp.NextPageToken = strconv.Itoa(to)
	}
	return connect.NewResponse(resp), nil
}

func newClient(t *testing.T, relay *fakeRelay) *record.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(relayv1connect.NewIngestServiceHandler(relay))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	c, err := record.NewClient(srv.URL, testSigner{key})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestClientContract(t *testing.T) {
	recordtest.Run(t, newClient(t, &fakeRelay{docs: map[string]*fakeDoc{}}))
}

func TestClientPutMapsSizeRefusals(t *testing.T) {
	for _, reason := range []string{"TX_TOO_LARGE", "WRITE_TOO_LARGE"} {
		c := newClient(t, &fakeRelay{docs: map[string]*fakeDoc{}, refuse: reason})
		if _, err := c.Put(context.Background(), "c", "k", []byte("v"), 0); !errors.Is(err, record.ErrTooLarge) {
			t.Errorf("%s: error = %v, want ErrTooLarge", reason, err)
		}
	}
}

func TestClientPutLeavesOtherRefusals(t *testing.T) {
	c := newClient(t, &fakeRelay{docs: map[string]*fakeDoc{}, refuse: "MEMPOOL_FULL"})
	_, err := c.Put(context.Background(), "c", "k", []byte("v"), 0)
	if err == nil || errors.Is(err, record.ErrTooLarge) || errors.Is(err, record.ErrVersionConflict) {
		t.Errorf("error = %v, want the relay's own", err)
	}
}

func TestNewClientRejectsBadURL(t *testing.T) {
	if _, err := record.NewClient("not-a-url", testSigner{}); err == nil {
		t.Error("NewClient: no error")
	}
}
