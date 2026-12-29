package record

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/client"
)

const (
	maxValueSize = 1 << 20
	chunkSize    = 64 << 10
	// listPageSize bounds one page's values to 20 MiB.
	listPageSize = 20
	// staleVersion is the chain's refusal of a commit not above the recorded version.
	staleVersion = "stale document version"
)

var _ Store = (*Client)(nil)

// Client is the Store over a corpus relay, in the signer's own org. It is safe for concurrent
// use. A relay failure is a *client.Error of pkg/relay/client.
type Client struct {
	reader *client.Reader
	writer *client.Writer
}

// NewClient returns a Client of the relay Connect listener at baseURL that signs with the org
// key. It makes no network call.
func NewClient(baseURL string, signer client.Signer, opts ...client.Option) (*Client, error) {
	reader, err := client.NewReader(baseURL, signer, opts...)
	if err != nil {
		return nil, fmt.Errorf("record: new client: %w", err)
	}
	writer, err := client.NewWriter(baseURL, signer, opts...)
	if err != nil {
		return nil, fmt.Errorf("record: new client: %w", err)
	}
	return &Client{reader: reader, writer: writer}, nil
}

// Put writes version expected+1, which the chain refuses once the record has reached it. It
// returns after the write is committed and applied.
func (c *Client) Put(ctx context.Context, collection, key string, value []byte, expected uint32) (uint32, error) {
	if err := checkName(collection, key); err != nil {
		return 0, err
	}
	switch {
	case len(value) == 0:
		return 0, errors.New("record: put: value is empty")
	case len(value) > maxValueSize:
		return 0, fmt.Errorf("%w: %d bytes, limit %d", ErrTooLarge, len(value), maxValueSize)
	}
	id := documentID(collection, key)
	version := expected + 1
	if expected == 0 {
		var err error
		if version, err = c.firstVersion(ctx, collection, id); err != nil {
			return 0, err
		}
	}
	req := client.UnembeddedRequest{Collection: collection, ID: id, Version: version}
	for part := range slices.Chunk(value, chunkSize) {
		req.Chunks = append(req.Chunks, chaintx.Chunk{Text: part, ExternalID: key})
	}
	if _, err := c.writer.PutUnembedded(ctx, req); err != nil {
		return 0, fmt.Errorf("record: put: %w", writeError(err))
	}
	return version, nil
}

// firstVersion is the version of a record written at expected 0: 1, or one past a deleted
// record's last, which the chain keeps.
func (c *Client) firstVersion(ctx context.Context, collection string, id chaintx.DocumentID) (uint32, error) {
	doc, err := c.lookup(ctx, collection, id)
	switch {
	case errors.Is(err, ErrNotFound):
		return 1, nil
	case err != nil:
		return 0, fmt.Errorf("record: put: %w", err)
	case !doc.Deleted:
		return 0, fmt.Errorf("%w: the record is at version %d", ErrVersionConflict, doc.Version)
	}
	return uint32(doc.Version) + 1, nil //nolint:gosec // the chain's version is a uint32
}

// lookup returns the live or deleted document, or ErrNotFound for one never written.
func (c *Client) lookup(ctx context.Context, collection string, id chaintx.DocumentID) (*client.Document, error) {
	doc, err := c.reader.GetDocument(ctx, client.GetRequest{Collection: collection, ID: id})
	var refused *client.Error
	if errors.As(err, &refused) && refused.Reason == client.ReasonNotFound {
		return nil, ErrNotFound
	}
	return doc, err
}

// writeError marks a write refusal with the Store error it stands for.
func writeError(err error) error {
	var refused *client.Error
	if !errors.As(err, &refused) {
		return err
	}
	if refused.Reason == client.ReasonTxTooLarge || refused.Reason == client.ReasonWriteTooLarge {
		return fmt.Errorf("%w: %w", ErrTooLarge, err)
	}
	for _, tx := range refused.Txs {
		if tx.State == client.TxRejected && strings.Contains(tx.RejectReason, staleVersion) {
			return fmt.Errorf("%w: %w", ErrVersionConflict, err)
		}
	}
	return err
}

// Get reads the record's chunks and joins them by position.
func (c *Client) Get(ctx context.Context, collection, key string) (Record, error) {
	if err := checkName(collection, key); err != nil {
		return Record{}, err
	}
	doc, err := c.lookup(ctx, collection, documentID(collection, key))
	switch {
	case err != nil:
		return Record{}, fmt.Errorf("record: get: %w", err)
	case doc.Deleted:
		return Record{}, fmt.Errorf("record: get: %w", ErrNotFound)
	}
	return recordOf(doc.ListedDocument), nil
}

// List returns up to 20 records a page.
func (c *Client) List(ctx context.Context, collection, pageToken string) (Page, error) {
	if err := checkCollection(collection); err != nil {
		return Page{}, err
	}
	listed, err := c.reader.ListDocuments(ctx, client.ListRequest{Collection: collection, PageSize: listPageSize, PageToken: pageToken})
	if err != nil {
		return Page{}, fmt.Errorf("record: list: %w", err)
	}
	page := Page{Records: make([]Record, len(listed.Documents)), NextPageToken: listed.NextPageToken}
	for i, doc := range listed.Documents {
		page.Records[i] = recordOf(doc)
	}
	return page, nil
}

// Delete reads the record first, so that an absent one is no error and writes nothing.
func (c *Client) Delete(ctx context.Context, collection, key string) error {
	if err := checkName(collection, key); err != nil {
		return err
	}
	id := documentID(collection, key)
	doc, err := c.lookup(ctx, collection, id)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("record: delete: %w", err)
	case doc.Deleted:
		return nil
	}
	if _, err := c.writer.Delete(ctx, client.DeleteRequest{IDs: []chaintx.DocumentID{id}}); err != nil {
		return fmt.Errorf("record: delete: %w", err)
	}
	return nil
}

// recordOf joins a document's chunks, which the relay lists in position order; each carries the
// key as its external id.
func recordOf(doc client.ListedDocument) Record {
	r := Record{Version: uint32(doc.Version)} //nolint:gosec // the chain's version is a uint32
	for _, chunk := range doc.Chunks {
		r.Key = chunk.ExternalID
		r.Value = append(r.Value, chunk.Text...)
	}
	return r
}

// documentID is sha256(collection || 0x00 || key); a collection holds no NUL, so no two names
// share one.
func documentID(collection, key string) chaintx.DocumentID {
	return sha256.Sum256([]byte(collection + "\x00" + key))
}

func checkCollection(collection string) error {
	if collection == "" || strings.ContainsRune(collection, 0) {
		return errors.New("record: a collection must be non-empty and hold no NUL byte")
	}
	return nil
}

func checkName(collection, key string) error {
	if key == "" {
		return errors.New("record: key is empty")
	}
	return checkCollection(collection)
}
