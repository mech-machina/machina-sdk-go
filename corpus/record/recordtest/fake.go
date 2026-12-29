// Package recordtest is the in-process fake of record.Store and the contract test it shares with
// record.Client.
package recordtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/mech-machina/machina-sdk-go/corpus/record"
)

const pageSize = 20

var _ record.Store = (*Store)(nil)

type name struct{ collection, key string }

// entry is one record; a deleted one is kept for its version, as the chain keeps it.
type entry struct {
	value   []byte
	version uint32
	deleted bool
}

// Store is a record.Store in memory, with the chain's version rule. It is safe for concurrent
// use.
type Store struct {
	mu      sync.Mutex
	records map[name]*entry
	// order holds every name ever written, in first-write order
	order []name
}

// NewStore returns an empty Store.
func NewStore() *Store { return &Store{records: map[name]*entry{}} }

// Put implements record.Store.
func (s *Store) Put(_ context.Context, collection, key string, value []byte, expected uint32) (uint32, error) {
	if err := checkName(collection, key); err != nil {
		return 0, err
	}
	switch {
	case len(value) == 0:
		return 0, errors.New("record: put: value is empty")
	case len(value) > maxValueSize:
		return 0, fmt.Errorf("%w: %d bytes, limit %d", record.ErrTooLarge, len(value), maxValueSize)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := name{collection, key}
	old, ok := s.records[n]
	version := expected + 1
	if ok {
		if expected == 0 {
			if !old.deleted {
				return 0, record.ErrVersionConflict
			}
			version = old.version + 1
		}
		if version <= old.version {
			return 0, record.ErrVersionConflict
		}
	} else {
		s.order = append(s.order, n)
	}
	s.records[n] = &entry{value: bytes.Clone(value), version: version}
	return version, nil
}

// Get implements record.Store.
func (s *Store) Get(_ context.Context, collection, key string) (record.Record, error) {
	if err := checkName(collection, key); err != nil {
		return record.Record{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.records[name{collection, key}]
	if !ok || e.deleted {
		return record.Record{}, record.ErrNotFound
	}
	return record.Record{Key: key, Value: bytes.Clone(e.value), Version: e.version}, nil
}

// List implements record.Store; its page token is the offset into the live records.
func (s *Store) List(_ context.Context, collection, pageToken string) (record.Page, error) {
	if err := checkCollection(collection); err != nil {
		return record.Page{}, err
	}
	from := 0
	if pageToken != "" {
		n, err := strconv.Atoi(pageToken)
		if err != nil || n < 0 {
			return record.Page{}, fmt.Errorf("record: list: bad page token %q", pageToken)
		}
		from = n
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	live := slices.DeleteFunc(slices.Clone(s.order), func(n name) bool {
		return n.collection != collection || s.records[n].deleted
	})
	from = min(from, len(live))
	to := min(from+pageSize, len(live))
	var page record.Page
	for _, n := range live[from:to] {
		e := s.records[n]
		page.Records = append(page.Records, record.Record{Key: n.key, Value: bytes.Clone(e.value), Version: e.version})
	}
	if to < len(live) {
		page.NextPageToken = strconv.Itoa(to)
	}
	return page, nil
}

// Delete implements record.Store.
func (s *Store) Delete(_ context.Context, collection, key string) error {
	if err := checkName(collection, key); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.records[name{collection, key}]; ok {
		e.deleted, e.value = true, nil
	}
	return nil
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
