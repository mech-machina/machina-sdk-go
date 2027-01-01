package client

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1/relayv1connect"
)

// Limits the client enforces before sending, mirroring the service and the chain.
const (
	defaultPoll         = 500 * time.Millisecond
	maxStatusHashes     = 200
	maxPutChunks        = 1000
	maxDeleteIDs        = 200
	maxGrantCollections = 64
	maxCollectionLen    = 128
	maxLabelLen         = 64
	listPageSize        = 100
)

// TxState is a transaction's progress. The zero value is unknown.
type TxState uint8

const (
	// TxUnknown is the zero state: not in the mempool and not committed on the answering node,
	// or a wire state this client does not recognise.
	TxUnknown TxState = iota
	// TxPending is in the mempool, or committed but not yet applied on the answering node.
	TxPending
	// TxCommitted is in a committed block and applied on the answering node.
	TxCommitted
	// TxRejected was refused by the chain at admission, dropped later, or committed but rejected
	// by the answering node, which then did not apply it.
	TxRejected
	// TxNotSubmitted was never sent because another tx of its request failed first.
	TxNotSubmitted
)

// TxStatus is one transaction's outcome.
type TxStatus struct {
	// Hash is sha256 of the signed tx, as the client computed it before sending.
	Hash chaintx.TxHash
	// Height is the committing block; set only when State is TxCommitted.
	Height uint64
	// RejectCode is the chain error code; set only when State is TxRejected.
	RejectCode uint32
	// RejectReason is the chain's or the node's reason text; set only when State is TxRejected.
	RejectReason string
	State        TxState
}

// WriteResult reports a write that is final and applied, or one sent with ReturnOnAdmission,
// whose Height is then 0 and whose Txs may be TxPending: pass their hashes to WaitCommitted or
// Status, where an admitted tx reported unknown must be sent again.
type WriteResult struct {
	// Height is the committed height of the write; for a batched call the highest of its batches.
	Height uint64
	// Txs is one status per submitted tx, in submission order, every state TxCommitted.
	Txs []TxStatus
}

// ChainInfo is what a client needs to stamp a transaction.
type ChainInfo struct {
	AppliedHeight uint64
	ChainID       uint64
	NetworkID     uint64
}

// Writer signs and submits one org's writes. Callers track each document's version: an upsert
// is a Put with a higher Version. It is safe for concurrent use.
type Writer struct {
	cfg    config
	signer Signer
	ingest relayv1connect.IngestServiceClient
	// poll is the WaitCommitted polling interval; the default is 500 ms (a block is about 2 s).
	poll time.Duration
}

// NewWriter returns a Writer that calls the relay Connect listener at baseURL and signs with
// signer. It validates through newConfig and makes no network call. A WithSignatureTTL option
// is accepted and unused: writes carry no signature expiry.
func NewWriter(baseURL string, signer Signer, opts ...Option) (*Writer, error) {
	cfg, err := newConfig(baseURL, signer, opts)
	if err != nil {
		return nil, err
	}
	return &Writer{
		cfg:    cfg,
		signer: signer,
		ingest: relayv1connect.NewIngestServiceClient(cfg.httpClient, baseURL),
		poll:   defaultPoll,
	}, nil
}

// ChainInfo returns the applied height, network id and chain id of the node.
func (w *Writer) ChainInfo(ctx context.Context) (ChainInfo, error) {
	resp, err := w.ingest.GetChainInfo(ctx, connect.NewRequest(&relayv1.GetChainInfoRequest{}))
	if err != nil {
		return ChainInfo{}, fromConnect(err)
	}
	return ChainInfo{
		AppliedHeight: resp.Msg.GetAppliedHeight(),
		ChainID:       resp.Msg.GetChainId(),
		NetworkID:     resp.Msg.GetNetworkId(),
	}, nil
}

// Status reports each hash's state, in order, one TxStatus per hash. It accepts 1..200
// hashes and rejects any other count before sending.
func (w *Writer) Status(ctx context.Context, hashes []chaintx.TxHash) ([]TxStatus, error) {
	if len(hashes) == 0 || len(hashes) > maxStatusHashes {
		return nil, invalidRequest(fmt.Sprintf("status takes 1..%d hashes, got %d", maxStatusHashes, len(hashes)))
	}
	raw := make([][]byte, len(hashes))
	for i := range hashes {
		raw[i] = slices.Clone(hashes[i][:])
	}
	resp, err := w.ingest.GetIngestStatus(ctx, connect.NewRequest(&relayv1.GetIngestStatusRequest{TxHashes: raw}))
	if err != nil {
		return nil, fromConnect(err)
	}
	results := resp.Msg.GetResults()
	if len(results) != len(hashes) {
		return nil, fmt.Errorf("relay: GetIngestStatus returned %d results for %d hashes", len(results), len(hashes))
	}
	return statusesOf(results), nil
}

func statusesOf(results []*relayv1.TxResult) []TxStatus {
	out := make([]TxStatus, len(results))
	for i, r := range results {
		out[i] = txStatusOf(r)
	}
	return out
}

// signTxs signs every message with the same Params and returns the encoded txs with their
// hashes, in order.
func (w *Writer) signTxs(p chaintx.Params, msgs []chaintx.Message) ([][]byte, []chaintx.TxHash) {
	pub := w.signer.Public()
	raws := make([][]byte, len(msgs))
	hashes := make([]chaintx.TxHash, len(msgs))
	for i, m := range msgs {
		tx := m.Encode(p, pub, w.signer.Sign(m.SignBytes(p)))
		raws[i] = tx.Bytes()
		hashes[i] = tx.Hash()
	}
	return raws, hashes
}

// params reads GetChainInfo and returns the Params every tx of one call is signed with.
func (w *Writer) params(ctx context.Context) (chaintx.Params, error) {
	info, err := w.ChainInfo(ctx)
	if err != nil {
		return chaintx.Params{}, err
	}
	return chaintx.Params{
		CreatedHeight: info.AppliedHeight,
		NetworkID:     info.NetworkID,
		ChainID:       info.ChainID,
		Time:          w.cfg.now(),
	}, nil
}

// batchResult maps a write response to a WriteResult, requiring one result per sent tx.
func batchResult(rpc string, sent int, results []*relayv1.TxResult, height uint64) (*WriteResult, error) {
	if len(results) != sent {
		return nil, fmt.Errorf("relay: %s returned %d results for %d txs", rpc, len(results), sent)
	}
	return &WriteResult{Height: height, Txs: statusesOf(results)}, nil
}

// singleResult maps a one-tx write response to a WriteResult.
func singleResult(rpc string, r *relayv1.TxResult) (*WriteResult, error) {
	if r == nil {
		return nil, fmt.Errorf("relay: %s returned no result", rpc)
	}
	return &WriteResult{Height: r.GetCommittedHeight(), Txs: []TxStatus{txStatusOf(r)}}, nil
}

// Chunk is one chunk and the embedding the caller computed for it.
type Chunk struct {
	ExternalID string
	Text       []byte
	Vector     []float32
}

// PutRequest writes one document version with its embeddings.
type PutRequest struct {
	// Chunks are the document's chunks in position order, 1..1000.
	Chunks []Chunk
	// Collection is the non-empty collection id.
	Collection string
	ID         chaintx.DocumentID
	// Metadata is the document's canonical metadata bytes; empty for none.
	Metadata []byte
	// ModelID names the embedding model of every Vector; non-empty.
	ModelID string
	// ReturnOnAdmission returns once the mempool has admitted every tx instead of once every
	// tx is committed and applied.
	ReturnOnAdmission bool
	// Version must be above the document's committed version.
	Version uint32
}

// Put builds and signs one document commit and one embedding commit per distinct chunk text,
// submits them as a single PutDocument call and returns once every tx is committed in a block
// the node has applied. WriteResult.Txs is the commit first, then the embeddings in the order
// of each text's first chunk. Two chunks with identical text share one embedding; if their
// vectors differ the request is rejected. A failure the service reported is *Error (NOT_FINAL
// carries every tx in Error.Txs: pass the hashes that are not TxRejected to WaitCommitted
// instead of calling Put again; with a TxRejected one the write has already failed). See
// ReasonPartiallyCommitted for what to do when only some txs were applied.
func (w *Writer) Put(ctx context.Context, req PutRequest) (*WriteResult, error) {
	msgs, err := putMessages(req)
	if err != nil {
		return nil, err
	}
	p, err := w.params(ctx)
	if err != nil {
		return nil, err
	}
	txs, _ := w.signTxs(p, msgs)
	resp, err := w.ingest.PutDocument(ctx, connect.NewRequest(&relayv1.PutDocumentRequest{Txs: txs,
		ReturnOnAdmission: req.ReturnOnAdmission}))
	if err != nil {
		return nil, fromConnect(err)
	}
	return batchResult("PutDocument", len(txs), resp.Msg.GetResults(), resp.Msg.GetCommittedHeight())
}

// UnembeddedRequest writes one document version that no search can hit.
type UnembeddedRequest struct {
	// Chunks are the document's chunks in position order, 1..1000, each 1 byte to 64 KiB.
	Chunks []chaintx.Chunk
	// Collection is the non-empty collection id.
	Collection string
	ID         chaintx.DocumentID
	// ReturnOnAdmission is as PutRequest.ReturnOnAdmission.
	ReturnOnAdmission bool
	// Version must be above the document's committed version.
	Version uint32
}

// PutUnembedded signs one document commit and submits it with no embedding. It returns once the
// tx is committed in a block the node has applied, and fails as [Writer.Put] does.
func (w *Writer) PutUnembedded(ctx context.Context, req UnembeddedRequest) (*WriteResult, error) {
	commit, err := chaintx.DocumentCommit(chaintx.DocumentSpec{
		ID: req.ID, Version: req.Version, Collection: req.Collection, Chunks: req.Chunks,
	})
	if err != nil {
		return nil, invalidRequest(err.Error())
	}
	p, err := w.params(ctx)
	if err != nil {
		return nil, err
	}
	txs, _ := w.signTxs(p, []chaintx.Message{commit})
	resp, err := w.ingest.PutDocument(ctx, connect.NewRequest(&relayv1.PutDocumentRequest{Txs: txs, NoEmbeddings: true,
		ReturnOnAdmission: req.ReturnOnAdmission}))
	if err != nil {
		return nil, fromConnect(err)
	}
	return batchResult("PutDocument", len(txs), resp.Msg.GetResults(), resp.Msg.GetCommittedHeight())
}

// putMessages validates req and builds the commit followed by one embedding per distinct text.
func putMessages(req PutRequest) ([]chaintx.Message, error) {
	doc, err := putDocument(req)
	if err != nil {
		return nil, err
	}
	msgs := make([]chaintx.Message, 1, 1+len(doc.embeds))
	msgs[0] = doc.commit
	for _, e := range doc.embeds {
		msgs = append(msgs, e.msg)
	}
	return msgs, nil
}

// embedKey names one embedding tx: the model and the chunk text it embeds.
type embedKey struct {
	model string
	chunk chaintx.ChunkHash
}

// putEmbedding is one embedding tx with what names it, so a PutAll can share it between documents.
type putEmbedding struct {
	key    embedKey
	vector []float32
	msg    chaintx.Message
}

// putTxs is the messages of one document: its commit, and one embedding per distinct chunk text
// in the order of each text's first chunk.
type putTxs struct {
	commit chaintx.Message
	embeds []putEmbedding
}

// putDocument validates req and builds its messages.
func putDocument(req PutRequest) (putTxs, error) {
	if err := checkPut(req); err != nil {
		return putTxs{}, err
	}
	manifest := make([]chaintx.Chunk, len(req.Chunks))
	var distinct []Chunk
	seen := make(map[string]struct{}, len(req.Chunks))
	for i, c := range req.Chunks {
		manifest[i] = chaintx.Chunk{Text: c.Text, ExternalID: c.ExternalID}
		// A text repeated with another vector keeps its first vector, as in PutAll.
		if _, dup := seen[string(c.Text)]; !dup {
			seen[string(c.Text)] = struct{}{}
			distinct = append(distinct, c)
		}
	}
	commit, err := chaintx.DocumentCommit(chaintx.DocumentSpec{
		ID: req.ID, Version: req.Version, Collection: req.Collection, Chunks: manifest, Metadata: req.Metadata,
	})
	if err != nil {
		return putTxs{}, invalidRequest(err.Error())
	}
	doc := putTxs{commit: commit, embeds: make([]putEmbedding, len(distinct))}
	for i, c := range distinct {
		key := embedKey{model: req.ModelID, chunk: chaintx.ChunkHashOf(c.Text)}
		m, err := chaintx.EmbeddingCommit(chaintx.EmbeddingSpec{
			ModelID: req.ModelID, Chunk: key.chunk, Vector: c.Vector,
		})
		if err != nil {
			return putTxs{}, invalidRequest(err.Error())
		}
		doc.embeds[i] = putEmbedding{key: key, vector: c.Vector, msg: m}
	}
	return doc, nil
}

func checkPut(req PutRequest) error {
	switch {
	case req.Collection == "":
		return invalidRequest("collection is required")
	case req.ModelID == "":
		return invalidRequest("model id is required")
	case len(req.Chunks) == 0 || len(req.Chunks) > maxPutChunks:
		return invalidRequest(fmt.Sprintf("a document takes 1..%d chunks, got %d", maxPutChunks, len(req.Chunks)))
	}
	for i, c := range req.Chunks {
		if len(c.Text) == 0 {
			return invalidRequest(fmt.Sprintf("chunk %d has empty text", i))
		}
		if len(c.Vector) == 0 {
			return invalidRequest(fmt.Sprintf("chunk %d has an empty vector", i))
		}
	}
	return nil
}

// DeleteRequest deletes documents of the signer's org.
type DeleteRequest struct {
	// IDs are 1..200 distinct document ids.
	IDs []chaintx.DocumentID
	// ReturnOnAdmission is as PutRequest.ReturnOnAdmission.
	ReturnOnAdmission bool
}

// DocumentLister is what DeleteCollection needs to find a collection's documents. *Reader
// satisfies it.
type DocumentLister interface {
	ListDocuments(ctx context.Context, req ListRequest) (*ListPage, error)
}

// DeleteCollectionRequest deletes every live document of a collection.
type DeleteCollectionRequest struct {
	// Collection is the non-empty collection id, in the signer's own org.
	Collection string
	// Lister pages the collection; it must list as the same signer's org (a *Reader built with
	// the same Signer and no Org override).
	Lister DocumentLister
	// ReturnOnAdmission is as DeleteRequest.ReturnOnAdmission, for every batch.
	ReturnOnAdmission bool
}

// Delete signs one document delete per id and submits them as a single DeleteDocuments call;
// it returns once all are committed and applied. More than 200 ids, no ids or a repeated id
// are rejected before sending (use DeleteCollection for larger sets).
func (w *Writer) Delete(ctx context.Context, req DeleteRequest) (*WriteResult, error) {
	if len(req.IDs) == 0 || len(req.IDs) > maxDeleteIDs {
		return nil, invalidRequest(fmt.Sprintf("delete takes 1..%d ids, got %d", maxDeleteIDs, len(req.IDs)))
	}
	seen := make(map[chaintx.DocumentID]struct{}, len(req.IDs))
	msgs := make([]chaintx.Message, len(req.IDs))
	for i, id := range req.IDs {
		if _, dup := seen[id]; dup {
			return nil, invalidRequest(fmt.Sprintf("document id %d repeats an earlier id", i))
		}
		seen[id] = struct{}{}
		msgs[i] = chaintx.DocumentDelete(id)
	}
	p, err := w.params(ctx)
	if err != nil {
		return nil, err
	}
	txs, _ := w.signTxs(p, msgs)
	resp, err := w.ingest.DeleteDocuments(ctx, connect.NewRequest(&relayv1.DeleteDocumentsRequest{Txs: txs,
		ReturnOnAdmission: req.ReturnOnAdmission}))
	if err != nil {
		return nil, fromConnect(err)
	}
	return batchResult("DeleteDocuments", len(txs), resp.Msg.GetResults(), resp.Msg.GetCommittedHeight())
}

// DeleteCollection lists every live document of the collection, then deletes them in batches
// of 200 and returns the combined result (Height the highest batch height, Txs in delete
// order). An empty collection returns an empty WriteResult and no error. It stops at the
// first failing page or batch and returns that error with no result; batches already
// committed stay deleted, so calling DeleteCollection again finishes the job. Documents
// added after the listing finished are not deleted.
func (w *Writer) DeleteCollection(ctx context.Context, req DeleteCollectionRequest) (*WriteResult, error) {
	if req.Collection == "" {
		return nil, invalidRequest("collection is required")
	}
	if req.Lister == nil {
		return nil, invalidRequest("lister is required")
	}
	ids, err := listAll(ctx, req.Lister, req.Collection)
	if err != nil {
		return nil, err
	}
	out := &WriteResult{}
	for batch := range slices.Chunk(ids, maxDeleteIDs) {
		res, err := w.Delete(ctx, DeleteRequest{IDs: batch, ReturnOnAdmission: req.ReturnOnAdmission})
		if err != nil {
			return nil, err
		}
		out.Height = max(out.Height, res.Height)
		out.Txs = append(out.Txs, res.Txs...)
	}
	return out, nil
}

// listAll pages the collection to its end and returns the distinct ids in listing order.
func listAll(ctx context.Context, l DocumentLister, collection string) ([]chaintx.DocumentID, error) {
	var ids []chaintx.DocumentID
	seen := make(map[chaintx.DocumentID]struct{})
	token := ""
	for {
		page, err := l.ListDocuments(ctx, ListRequest{Collection: collection, PageSize: listPageSize, PageToken: token})
		if err != nil {
			return nil, fmt.Errorf("relay: list collection %q: %w", collection, err)
		}
		if page == nil {
			return nil, fmt.Errorf("relay: list collection %q: lister returned no page", collection)
		}
		for _, d := range page.Documents {
			if _, dup := seen[d.ID]; !dup {
				seen[d.ID] = struct{}{}
				ids = append(ids, d.ID)
			}
		}
		switch {
		case page.NextPageToken == "":
			return ids, nil
		case page.NextPageToken == token:
			return nil, fmt.Errorf("relay: list collection %q: page token %q repeated", collection, token)
		}
		token = page.NextPageToken
	}
}

// GrantRequest grants a read key on the signer's org.
type GrantRequest struct {
	Spec chaintx.GrantSpec
}

// GrantReadKey validates req.Spec, signs one read-key grant and submits it as a single
// GrantReadKey call, returning once it is committed and applied. Validation mirrors the
// chain: Reader exactly 32 bytes; at most 64 collections, each non-empty, at most 128 bytes
// and distinct; ExpiryUnix not negative; Label at most 64 bytes. A violation is rejected
// before sending.
func (w *Writer) GrantReadKey(ctx context.Context, req GrantRequest) (*WriteResult, error) {
	if err := checkGrant(req.Spec); err != nil {
		return nil, err
	}
	p, err := w.params(ctx)
	if err != nil {
		return nil, err
	}
	txs, _ := w.signTxs(p, []chaintx.Message{chaintx.ReadKeyGrant(req.Spec)})
	resp, err := w.ingest.GrantReadKey(ctx, connect.NewRequest(&relayv1.GrantReadKeyRequest{Tx: txs[0]}))
	if err != nil {
		return nil, fromConnect(err)
	}
	return singleResult("GrantReadKey", resp.Msg.GetResult())
}

func checkGrant(s chaintx.GrantSpec) error {
	switch {
	case len(s.Reader) != ed25519.PublicKeySize:
		return invalidRequest("reader must be a 32-byte ed25519 public key")
	case len(s.Collections) > maxGrantCollections:
		return invalidRequest(fmt.Sprintf("a grant takes at most %d collections", maxGrantCollections))
	case s.ExpiryUnix < 0:
		return invalidRequest("expiry must not be negative")
	case len(s.Label) > maxLabelLen:
		return invalidRequest(fmt.Sprintf("label must be at most %d bytes", maxLabelLen))
	}
	seen := make(map[string]struct{}, len(s.Collections))
	for _, c := range s.Collections {
		if c == "" || len(c) > maxCollectionLen {
			return invalidRequest(fmt.Sprintf("a collection must be 1..%d bytes", maxCollectionLen))
		}
		if _, dup := seen[c]; dup {
			return invalidRequest(fmt.Sprintf("collection %q is repeated", c))
		}
		seen[c] = struct{}{}
	}
	return nil
}

// RevokeReadKey signs one read-key revoke for reader (32 bytes) and submits it. Revoking an
// unknown reader is a no-op on the chain and succeeds.
func (w *Writer) RevokeReadKey(ctx context.Context, reader ed25519.PublicKey) (*WriteResult, error) {
	if len(reader) != ed25519.PublicKeySize {
		return nil, invalidRequest("reader must be a 32-byte ed25519 public key")
	}
	p, err := w.params(ctx)
	if err != nil {
		return nil, err
	}
	txs, _ := w.signTxs(p, []chaintx.Message{chaintx.ReadKeyRevoke(reader)})
	resp, err := w.ingest.RevokeReadKey(ctx, connect.NewRequest(&relayv1.RevokeReadKeyRequest{Tx: txs[0]}))
	if err != nil {
		return nil, fromConnect(err)
	}
	return singleResult("RevokeReadKey", resp.Msg.GetResult())
}

// WaitCommitted polls GetIngestStatus until every hash is committed and applied, and
// returns their statuses in order with Height the highest committed height. It never
// resubmits. It is how a caller finishes a write after NOT_FINAL: pass the hashes in
// Error.Txs that are not TxRejected. Any number of hashes is accepted (polled in batches of
// 200); none is rejected before sending.
//
// Once a hash is rejected the wait ends with an *Error whose Txs hold the statuses seen:
// ReasonPartiallyCommitted when another hash is committed, ReasonChainRejected when every
// hash is rejected. Until one of those is true it keeps polling. The wait ends with the
// context's error (wrapped with %w) when ctx is done first.
//
// A TxRejected hash in Error.Txs already failed, so a write that had one stays failed even
// when the wait on the others succeeds. Do not wait on it: the node keeps no record of a tx
// refused at submission, so such a hash stays TxUnknown and the wait cannot succeed.
func (w *Writer) WaitCommitted(ctx context.Context, hashes []chaintx.TxHash) (*WriteResult, error) {
	if len(hashes) == 0 {
		return nil, invalidRequest("wait takes at least one hash")
	}
	for {
		res, done, err := w.pollAll(ctx, hashes)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("relay: wait committed: %w", ctxErr)
			}
			return nil, err
		}
		if done {
			return res, nil
		}
		timer := time.NewTimer(w.poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("relay: wait committed: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

// pollAll reads every hash's status once, in batches of 200. done is true when all are
// committed; a decided failure returns its *Error with the statuses seen.
func (w *Writer) pollAll(ctx context.Context, hashes []chaintx.TxHash) (*WriteResult, bool, error) {
	out := &WriteResult{Txs: make([]TxStatus, 0, len(hashes))}
	for batch := range slices.Chunk(hashes, maxStatusHashes) {
		sts, err := w.Status(ctx, batch)
		if err != nil {
			return nil, false, err
		}
		out.Txs = append(out.Txs, sts...)
	}
	var committed, rejected, undecided bool
	for _, st := range out.Txs {
		switch st.State {
		case TxRejected:
			rejected = true
		case TxCommitted:
			committed = true
			out.Height = max(out.Height, st.Height)
		case TxUnknown, TxPending, TxNotSubmitted:
			undecided = true
		}
	}
	switch {
	case rejected && committed:
		return nil, false, &Error{Reason: ReasonPartiallyCommitted,
			Message: "some transactions committed and another was rejected", Txs: out.Txs}
	case rejected && !undecided:
		return nil, false, &Error{Reason: ReasonChainRejected,
			Message: "every transaction was rejected", Txs: out.Txs}
	}
	return out, !undecided, nil
}
