// Package record stores keyed records in corpus with no embedding. A record is one document of
// the org's collection: [Client] writes it through the relay, and recordtest.Store is the
// in-process fake of the same [Store] contract.
//
// A value is 1 byte to 1 MiB, opaque, and stored in clear on a public chain: a caller that needs
// secrecy encrypts first. Delete hides a record; its bytes stay in chain history.
//
// Put at an expected version refuses a writer that read an older one with [ErrVersionConflict].
// Delete is unconditional and does not raise the version, so a writer that read version N before
// a delete can still write N+1 and revive the record; a caller that must prevent this Puts a
// tombstone value instead. An append-only log uses a unique key and expected 0.
package record

import (
	"context"
	"errors"
)

// Record is one stored value and the version it was written at.
type Record struct {
	Key     string
	Value   []byte
	Version uint32
}

// Page is one page of a collection's live records.
type Page struct {
	Records       []Record
	NextPageToken string // empty on the last page
}

// Store keeps records by collection and key. A collection is non-empty and holds no NUL byte; a
// key is non-empty.
type Store interface {
	// Put writes value if the record is at expected (0: absent or deleted) and returns the new
	// version. A Put that ends with an error other than the ones below has an unknown outcome:
	// read the record again before retrying.
	Put(ctx context.Context, collection, key string, value []byte, expected uint32) (uint32, error)
	// Get returns the live record, or ErrNotFound.
	Get(ctx context.Context, collection, key string) (Record, error)
	// List pages the collection's live records in first-commit order; an empty pageToken is the
	// first page.
	List(ctx context.Context, collection, pageToken string) (Page, error)
	// Delete removes the record; deleting an absent one is no error.
	Delete(ctx context.Context, collection, key string) error
}

var (
	// ErrNotFound reports a Get of a record that is absent or deleted.
	ErrNotFound = errors.New("record: not found")
	// ErrVersionConflict reports a Put whose expected version the record is no longer at.
	ErrVersionConflict = errors.New("record: version conflict")
	// ErrTooLarge reports a value above 1 MiB, or one the chain refused for transaction size.
	ErrTooLarge = errors.New("record: value too large")
)
