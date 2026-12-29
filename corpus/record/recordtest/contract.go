package recordtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/mech-machina/machina-sdk-go/corpus/record"
)

const maxValueSize = 1 << 20

// Run checks s against the record.Store contract. Each subtest writes its own collections, all
// named "contract-...", which s must not already hold.
func Run(t *testing.T, s record.Store) {
	t.Helper()
	t.Run("versions", func(t *testing.T) { versions(t, s) })
	t.Run("delete and re-create", func(t *testing.T) { recreate(t, s) })
	t.Run("list pages in first-commit order", func(t *testing.T) { list(t, s) })
	t.Run("value sizes", func(t *testing.T) { sizes(t, s) })
	t.Run("bad names", func(t *testing.T) { badNames(t, s) })
}

func put(t *testing.T, s record.Store, collection, key, value string, expected, want uint32) {
	t.Helper()
	got, err := s.Put(context.Background(), collection, key, []byte(value), expected)
	if err != nil || got != want {
		t.Fatalf("Put(%q, %q, expected %d) = %d, %v; want %d", collection, key, expected, got, err, want)
	}
}

func holds(t *testing.T, s record.Store, collection, key, value string, version uint32) {
	t.Helper()
	got, err := s.Get(context.Background(), collection, key)
	if err != nil {
		t.Fatalf("Get(%q, %q): %v", collection, key, err)
	}
	if got.Key != key || string(got.Value) != value || got.Version != version {
		t.Fatalf("Get(%q, %q) = {%q, %q, %d}, want {%q, %q, %d}",
			collection, key, got.Key, got.Value, got.Version, key, value, version)
	}
}

func absent(t *testing.T, s record.Store, collection, key string) {
	t.Helper()
	if _, err := s.Get(context.Background(), collection, key); !errors.Is(err, record.ErrNotFound) {
		t.Fatalf("Get(%q, %q) error = %v, want ErrNotFound", collection, key, err)
	}
}

func conflicts(t *testing.T, s record.Store, collection, key string, expected uint32) {
	t.Helper()
	_, err := s.Put(context.Background(), collection, key, []byte("loser"), expected)
	if !errors.Is(err, record.ErrVersionConflict) {
		t.Fatalf("Put(%q, %q, expected %d) error = %v, want ErrVersionConflict", collection, key, expected, err)
	}
}

func remove(t *testing.T, s record.Store, collection, key string) {
	t.Helper()
	if err := s.Delete(context.Background(), collection, key); err != nil {
		t.Fatalf("Delete(%q, %q): %v", collection, key, err)
	}
}

func versions(t *testing.T, s record.Store) {
	const c = "contract-versions"
	absent(t, s, c, "k")
	put(t, s, c, "k", "one", 0, 1)
	holds(t, s, c, "k", "one", 1)
	conflicts(t, s, c, "k", 0)
	put(t, s, c, "k", "two", 1, 2)
	conflicts(t, s, c, "k", 1)
	holds(t, s, c, "k", "two", 2)

	put(t, s, c+"-other", "k", "apart", 0, 1)
	holds(t, s, c, "k", "two", 2)
}

func recreate(t *testing.T, s record.Store) {
	const c = "contract-recreate"
	remove(t, s, c, "never")
	put(t, s, c, "k", "one", 0, 1)
	put(t, s, c, "k", "two", 1, 2)
	remove(t, s, c, "k")
	absent(t, s, c, "k")
	remove(t, s, c, "k")
	if page := listPage(t, s, c, ""); len(page.Records) != 0 || page.NextPageToken != "" {
		t.Fatalf("List after delete = %+v, want empty", page)
	}
	put(t, s, c, "k", "again", 0, 3)
	holds(t, s, c, "k", "again", 3)
}

func listPage(t *testing.T, s record.Store, collection, token string) record.Page {
	t.Helper()
	page, err := s.List(context.Background(), collection, token)
	if err != nil {
		t.Fatalf("List(%q, %q): %v", collection, token, err)
	}
	return page
}

func list(t *testing.T, s record.Store) {
	const c, n = "contract-list", 25
	if page := listPage(t, s, c, ""); len(page.Records) != 0 || page.NextPageToken != "" {
		t.Fatalf("List of an unwritten collection = %+v, want empty", page)
	}
	want := make([]string, n)
	for i := range want {
		want[i] = fmt.Sprintf("key-%02d=value-%02d@1", n-i, i)
		put(t, s, c, fmt.Sprintf("key-%02d", n-i), fmt.Sprintf("value-%02d", i), 0, 1)
	}
	var got []string
	token, pages := "", 0
	for {
		page := listPage(t, s, c, token)
		for _, r := range page.Records {
			got = append(got, fmt.Sprintf("%s=%s@%d", r.Key, r.Value, r.Version))
		}
		pages++
		if token = page.NextPageToken; token == "" || pages > n {
			break
		}
	}
	if !slices.Equal(got, want) || pages < 2 {
		t.Fatalf("listed %v over %d pages, want %v over at least 2", got, pages, want)
	}
}

// sizes covers the value bounds; a 1 MiB value of one byte repeated has identical chunks.
func sizes(t *testing.T, s record.Store) {
	const c = "contract-sizes"
	ctx := context.Background()
	if _, err := s.Put(ctx, c, "empty", nil, 0); err == nil {
		t.Error("Put of an empty value: no error")
	}
	over := make([]byte, maxValueSize+1)
	if _, err := s.Put(ctx, c, "over", over, 0); !errors.Is(err, record.ErrTooLarge) {
		t.Errorf("Put of %d bytes: error = %v, want ErrTooLarge", len(over), err)
	}
	absent(t, s, c, "over")

	mixed := make([]byte, maxValueSize)
	for i := range mixed {
		mixed[i] = byte(i % 251)
	}
	for _, tc := range []struct {
		key   string
		value []byte
	}{
		{"repeated", bytes.Repeat([]byte{'a'}, maxValueSize)},
		{"mixed", mixed},
		{"odd", mixed[:64<<10+1]},
	} {
		put(t, s, c, tc.key, string(tc.value), 0, 1)
		holdsBytes(t, s, c, tc.key, tc.value, 1)
	}
	next := bytes.Repeat([]byte{'b'}, maxValueSize)
	put(t, s, c, "repeated", string(next), 1, 2)
	holdsBytes(t, s, c, "repeated", next, 2)
	remove(t, s, c, "repeated")
	absent(t, s, c, "repeated")
}

// holdsBytes is holds without printing the values.
func holdsBytes(t *testing.T, s record.Store, collection, key string, value []byte, version uint32) {
	t.Helper()
	got, err := s.Get(context.Background(), collection, key)
	if err != nil {
		t.Fatalf("Get(%q, %q): %v", collection, key, err)
	}
	if !bytes.Equal(got.Value, value) || got.Version != version {
		t.Fatalf("Get(%q, %q) = %d bytes at version %d, want %d at %d",
			collection, key, len(got.Value), got.Version, len(value), version)
	}
}

func badNames(t *testing.T, s record.Store) {
	ctx := context.Background()
	for _, name := range []struct{ collection, key string }{{"", "k"}, {"contract-names", ""}, {"a\x00b", "k"}} {
		if _, err := s.Put(ctx, name.collection, name.key, []byte("v"), 0); err == nil {
			t.Errorf("Put(%q, %q): no error", name.collection, name.key)
		}
		if _, err := s.Get(ctx, name.collection, name.key); err == nil || errors.Is(err, record.ErrNotFound) {
			t.Errorf("Get(%q, %q) error = %v, want a bad-name error", name.collection, name.key, err)
		}
		if err := s.Delete(ctx, name.collection, name.key); err == nil {
			t.Errorf("Delete(%q, %q): no error", name.collection, name.key)
		}
	}
	for _, collection := range []string{"", "a\x00b"} {
		if _, err := s.List(ctx, collection, ""); err == nil {
			t.Errorf("List(%q): no error", collection)
		}
	}
}
