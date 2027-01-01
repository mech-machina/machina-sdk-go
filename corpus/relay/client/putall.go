package client

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	relayv1 "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1"
)

// Limits of one PutAll, mirroring the service.
const (
	maxPutAllDocuments = 50
	maxPutAllTxs       = 1001
)

// PutAllRequest writes several documents as one submission.
type PutAllRequest struct {
	// Documents are 1..50 writes, each valid as a PutRequest, with distinct IDs.
	Documents []PutRequest
	// ReturnOnAdmission is as PutRequest.ReturnOnAdmission, for the whole submission; the
	// field of the same name on each document is ignored.
	ReturnOnAdmission bool
}

// PutAll builds and signs every document as Put does, submits all their txs as one PutDocuments
// call and returns once every tx is committed in a block the node has applied. The txs are sent,
// and listed in WriteResult.Txs, document by document in request order: its commit first, then
// the embeddings sent with it. A chunk text that several documents share (same model) is embedded
// once, with the last document that lists it, so the embedding is sent after every commit that
// needs it; a document may therefore have only its commit in its place. Different vectors for a
// shared text are rejected. An empty slice, more than 50 documents, a repeated ID and more than
// 1001 txs in all are rejected before sending.
//
// The chain has no multi-document transaction: a rejected document does not roll back the
// others. A failure with a rejected tx is a *PutAllError naming each rejected document, whatever
// its reason: PARTIALLY_COMMITTED, CHAIN_REJECTED, or NOT_FINAL when nothing was applied yet and
// a tx was still pending. Other failures are *Error. NOT_FINAL carries every tx in Error.Txs for
// WaitCommitted, as for Put.
func (w *Writer) PutAll(ctx context.Context, req PutAllRequest) (*WriteResult, error) {
	docs := req.Documents
	if len(docs) == 0 || len(docs) > maxPutAllDocuments {
		return nil, invalidRequest(fmt.Sprintf("put all takes 1..%d documents, got %d", maxPutAllDocuments, len(docs)))
	}
	msgs, needs, err := putAllMessages(docs)
	if err != nil {
		return nil, err
	}
	p, err := w.params(ctx)
	if err != nil {
		return nil, err
	}
	txs, _ := w.signTxs(p, msgs)
	resp, err := w.ingest.PutDocuments(ctx, connect.NewRequest(&relayv1.PutDocumentsRequest{Txs: txs,
		ReturnOnAdmission: req.ReturnOnAdmission}))
	if err != nil {
		return nil, attributeRejections(fromConnect(err), docs, needs)
	}
	return batchResult("PutDocuments", len(txs), resp.Msg.GetResults(), resp.Msg.GetCommittedHeight())
}

// putAllMessages returns the messages of docs in the order they are sent and, per document, the
// indexes in that list of the txs it depends on: its commit, then the embedding of each distinct
// chunk text in the order of its chunks. A shared embedding is in the list once, behind the
// commit of the last document that depends on it.
func putAllMessages(docs []PutRequest) ([]chaintx.Message, [][]int, error) {
	built, last, err := buildAll(docs)
	if err != nil {
		return nil, nil, err
	}
	// A shared embedding is sent once, with the vector of its first occurrence: a later document may
	// carry a different vector for the same text, which the embedder's batch shape can produce.
	firstMsg := make(map[embedKey]chaintx.Message, len(last))
	for _, doc := range built {
		for _, e := range doc.embeds {
			if _, ok := firstMsg[e.key]; !ok {
				firstMsg[e.key] = e.msg
			}
		}
	}
	var msgs []chaintx.Message
	commitAt := make([]int, len(docs))
	embedAt := make(map[embedKey]int, len(last))
	for i, doc := range built {
		commitAt[i] = len(msgs)
		msgs = append(msgs, doc.commit)
		for _, e := range doc.embeds {
			if last[e.key] == i {
				embedAt[e.key] = len(msgs)
				msgs = append(msgs, firstMsg[e.key])
			}
		}
	}
	if len(msgs) > maxPutAllTxs {
		return nil, nil, invalidRequest(fmt.Sprintf("put all takes at most %d txs, got %d", maxPutAllTxs, len(msgs)))
	}
	needs := make([][]int, len(docs))
	for i, doc := range built {
		needs[i] = append(make([]int, 0, 1+len(doc.embeds)), commitAt[i])
		for _, e := range doc.embeds {
			needs[i] = append(needs[i], embedAt[e.key])
		}
	}
	return msgs, needs, nil
}

// buildAll builds each document's messages and returns them with, per embedding, the index of
// the last document that lists its chunk. A repeated document ID is rejected. A text repeated with
// a different vector is not: the embedding is sent once, with its first vector (see putAllMessages).
func buildAll(docs []PutRequest) ([]putTxs, map[embedKey]int, error) {
	seen := make(map[chaintx.DocumentID]struct{}, len(docs))
	last := make(map[embedKey]int)
	built := make([]putTxs, len(docs))
	for i, d := range docs {
		if _, dup := seen[d.ID]; dup {
			return nil, nil, invalidRequest(fmt.Sprintf("document %d repeats the id of an earlier document", i))
		}
		seen[d.ID] = struct{}{}
		doc, err := putDocument(d)
		if err != nil {
			var e *Error
			if errors.As(err, &e) {
				return nil, nil, invalidRequest(fmt.Sprintf("document %d: %s", i, e.Message))
			}
			return nil, nil, err
		}
		for _, e := range doc.embeds {
			last[e.key] = i
		}
		built[i] = doc
	}
	return built, last, nil
}

// DocumentFailure names a document and the first tx it depends on that the chain rejected: its
// commit, or else the embedding of one of its chunks, which may be shared and sent with a later
// document. A rejected shared embedding is therefore reported for every document that lists the
// chunk.
type DocumentFailure struct {
	// Index is the document's position in PutAllRequest.Documents.
	Index int
	ID    chaintx.DocumentID
	// Tx is the rejected tx: State is TxRejected, with RejectCode and RejectReason.
	Tx TxStatus
}

// PutAllError is a PutAll in which the chain rejected at least one document. The documents
// not listed in Failures either committed or were still pending when the write ended: read
// Err.Txs, which holds every tx's state in request order. Write only the listed documents again,
// under a higher version. It unwraps to Err, so errors.As(err, new(*Error)) and Reason matching
// work as for any write failure.
type PutAllError struct {
	// Failures has one entry per rejected document, in request order. It is never empty.
	Failures []DocumentFailure
	// Err is the service's answer for the whole write.
	Err *Error
}

// Error names the first rejected document and the service's answer.
func (e *PutAllError) Error() string {
	first := e.Failures[0]
	return fmt.Sprintf("relay: put all: %d document(s) rejected, first %x (code %d: %s): %v",
		len(e.Failures), first.ID[:], first.Tx.RejectCode, first.Tx.RejectReason, e.Err)
}

// Unwrap returns the service's answer.
func (e *PutAllError) Unwrap() error { return e.Err }

// attributeRejections turns a service failure into a *PutAllError when it carries a rejected
// tx; any other error is returned as it came. needs holds, per document, the indexes in e.Txs of
// the txs it depends on (see putAllMessages).
func attributeRejections(err error, docs []PutRequest, needs [][]int) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	var failures []DocumentFailure
	for i := range docs {
		for _, at := range needs[i] {
			if at < len(e.Txs) && e.Txs[at].State == TxRejected {
				failures = append(failures, DocumentFailure{Index: i, ID: docs[i].ID, Tx: e.Txs[at]})
				break
			}
		}
	}
	if len(failures) == 0 {
		return err
	}
	return &PutAllError{Failures: failures, Err: e}
}
