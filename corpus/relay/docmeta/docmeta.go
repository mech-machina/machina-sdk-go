// Package docmeta is the shared document-metadata model: typed values, their one canonical
// byte encoding, the SHA-256 hash that consensus records on chain, and the stateless check of
// a (bytes, hash) pair. It does no I/O and imports nothing outside the standard library.
// Consensus, the node and every client use it so none can disagree on a valid encoding.
//
// Build a [Metadata] with [New] from typed [Value]s, read its canonical bytes with
// [Metadata.Encode], and parse bytes back with [Decode]. [HashOf] and [Check] bind the bytes
// to the hash a commit carries.
package docmeta

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"iter"
	"slices"
	"strings"
	"unicode/utf8"
)

// FormatV1 is the first byte of every encoding. Other values are reserved and rejected.
const FormatV1 byte = 0x01

// HashSize is the length of the metadata hash (SHA-256).
const HashSize = 32

// Limits of the canonical encoding. They are signed and hashed in consensus and never change in place.
const (
	MaxKeys          = 32
	MaxKeyBytes      = 64
	MaxStringBytes   = 256
	MaxListItems     = 16
	MaxListItemBytes = 128
	MaxMetadataBytes = 16 << 10
)

// KeyTrusted is the reserved metadata key of a trusted document: the org owner, the only trust
// authority in Corpus, sets it to bool true in the document's committed metadata. It is advisory:
// a querier opts in with docfilter.TrustedOnly; neither node nor relay enforces it.
const KeyTrusted = "trusted"

// Kind is the type of a Value. The numbers are the tags of the canonical encoding and are
// permanent wire tags: a value is never renumbered or reused.
type Kind uint8

const (
	// KindInvalid is the zero Kind; a Value of this kind is not encodable.
	KindInvalid Kind = 0
	// KindString is a UTF-8 string of 0..MaxStringBytes bytes.
	KindString Kind = 1
	// KindInt64 is a signed 64-bit integer.
	KindInt64 Kind = 2
	// KindBool is a boolean.
	KindBool Kind = 3
	// KindStringList is 0..MaxListItems UTF-8 items of 0..MaxListItemBytes bytes each.
	KindStringList Kind = 4
)

// ErrMalformed is the one error of the package: any metadata that breaks a shape, limit
// or canonical rule, or a hash that does not bind its bytes. Match it with errors.Is.
var ErrMalformed = &sentinelError{"docmeta: malformed metadata"}

type sentinelError struct{ msg string }

func (e *sentinelError) Error() string { return e.msg }

func malformedf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMalformed, fmt.Sprintf(format, args...))
}

// Value is one typed metadata value. The zero Value has KindInvalid and is not encodable.
type Value struct {
	kind  Kind
	text  string
	num   int64
	items []string
}

// OfString returns a string value. Length and UTF-8 are checked by New, not here.
func OfString(s string) Value { return Value{kind: KindString, text: s} }

// OfInt64 returns an int64 value.
func OfInt64(n int64) Value { return Value{kind: KindInt64, num: n} }

// OfBool returns a bool value.
func OfBool(b bool) Value {
	v := Value{kind: KindBool}
	if b {
		v.num = 1
	}
	return v
}

// OfStringList returns a string-list value over a sorted (bytewise) copy of items; the caller's
// slice is not retained or reordered. Duplicates are kept here and rejected by New, because a
// list is a set and the encoding requires strictly ascending items.
func OfStringList(items ...string) Value {
	cp := slices.Clone(items)
	slices.Sort(cp)
	return Value{kind: KindStringList, items: cp}
}

// Kind reports the value's type.
func (v Value) Kind() Kind { return v.kind }

// Text returns the string of a KindString value, and "" for any other kind.
func (v Value) Text() string { return v.text }

// Int64 returns the integer of a KindInt64 value, and 0 for any other kind.
func (v Value) Int64() int64 {
	if v.kind != KindInt64 {
		return 0
	}
	return v.num
}

// Bool returns the boolean of a KindBool value, and false for any other kind.
func (v Value) Bool() bool { return v.kind == KindBool && v.num == 1 }

// Items returns a copy of a KindStringList value's items in ascending order, and nil for any other kind.
func (v Value) Items() []string {
	if v.kind != KindStringList {
		return nil
	}
	return slices.Clone(v.items)
}

type entry struct {
	key string
	val Value
}

// Metadata is one document's metadata: 1..MaxKeys keys, each with a typed value. The zero
// Metadata means the document has none; a zero-key map is not encodable.
type Metadata struct{ entries []entry }

// New validates entries and returns them as Metadata, copying the map. It returns an
// ErrMalformed error for: no entries; a key outside [a-z0-9_.-] or of length 0 or over
// MaxKeyBytes; more than MaxKeys keys; a KindInvalid value; a string or list item that is not
// valid UTF-8 or is over its byte limit; more than MaxListItems items; duplicate list items;
// and an encoding longer than MaxMetadataBytes. On error the returned Metadata is the zero value.
func New(entries map[string]Value) (Metadata, error) {
	if len(entries) == 0 || len(entries) > MaxKeys {
		return Metadata{}, malformedf("%d keys, want 1..%d", len(entries), MaxKeys)
	}
	list := make([]entry, 0, len(entries))
	for k, v := range entries {
		if err := checkKey(k); err != nil {
			return Metadata{}, err
		}
		if err := checkValue(k, v); err != nil {
			return Metadata{}, err
		}
		v.items = slices.Clone(v.items)
		list = append(list, entry{key: k, val: v})
	}
	slices.SortFunc(list, func(a, b entry) int { return strings.Compare(a.key, b.key) })
	m := Metadata{entries: list}
	if n := len(m.Encode()); n > MaxMetadataBytes {
		return Metadata{}, malformedf("encoding is %d bytes, over %d", n, MaxMetadataBytes)
	}
	return m, nil
}

func checkKey(k string) error {
	if len(k) == 0 || len(k) > MaxKeyBytes {
		return malformedf("key length %d, want 1..%d", len(k), MaxKeyBytes)
	}
	for i := range len(k) {
		c := k[i]
		ok := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
		if !ok {
			return malformedf("key %q has a byte outside [a-z0-9_.-]", k)
		}
	}
	return nil
}

func checkValue(key string, v Value) error {
	switch v.kind {
	case KindInt64, KindBool:
		return nil
	case KindString:
		return checkText(key, v.text, MaxStringBytes)
	case KindStringList:
		return checkList(key, v.items)
	default:
		return malformedf("key %q has an invalid value kind", key)
	}
}

func checkText(key, s string, limit int) error {
	if len(s) > limit {
		return malformedf("key %q text is %d bytes, over %d", key, len(s), limit)
	}
	if !utf8.ValidString(s) {
		return malformedf("key %q text is not valid UTF-8", key)
	}
	return nil
}

func checkList(key string, items []string) error {
	if len(items) > MaxListItems {
		return malformedf("key %q list has %d items, over %d", key, len(items), MaxListItems)
	}
	for i, it := range items {
		if err := checkText(key, it, MaxListItemBytes); err != nil {
			return err
		}
		if i > 0 && items[i-1] >= it {
			return malformedf("key %q list items are not strictly ascending", key)
		}
	}
	return nil
}

// Len returns the number of keys; 0 for the zero Metadata.
func (m Metadata) Len() int { return len(m.entries) }

// Get returns the value stored under key.
func (m Metadata) Get(key string) (Value, bool) {
	i, found := slices.BinarySearchFunc(m.entries, key, func(e entry, k string) int {
		return strings.Compare(e.key, k)
	})
	if !found {
		return Value{}, false
	}
	return m.entries[i].val, true
}

// All yields every key and value in ascending key order (bytewise).
func (m Metadata) All() iter.Seq2[string, Value] {
	return func(yield func(string, Value) bool) {
		for _, e := range m.entries {
			if !yield(e.key, e.val) {
				return
			}
		}
	}
}

// Encode returns the canonical bytes, or nil for the zero Metadata (a document with no
// metadata has empty bytes). The result is a fresh slice the caller may keep.
func (m Metadata) Encode() []byte {
	if len(m.entries) == 0 {
		return nil
	}
	buf := []byte{FormatV1}
	buf = binary.AppendUvarint(buf, uint64(len(m.entries)))
	for _, e := range m.entries {
		buf = appendString(buf, e.key)
		buf = append(buf, byte(e.val.kind))
		buf = appendValue(buf, e.val)
	}
	return buf
}

func appendString(buf []byte, s string) []byte {
	buf = binary.AppendUvarint(buf, uint64(len(s)))
	return append(buf, s...)
}

func appendValue(buf []byte, v Value) []byte {
	switch v.kind {
	case KindString:
		return appendString(buf, v.text)
	case KindInt64:
		return binary.BigEndian.AppendUint64(buf, uint64(v.num))
	case KindBool:
		return append(buf, byte(v.num))
	case KindStringList:
		buf = binary.AppendUvarint(buf, uint64(len(v.items)))
		for _, it := range v.items {
			buf = appendString(buf, it)
		}
	}
	return buf
}

// Decode parses canonical metadata bytes. Empty (or nil) input is "no metadata" and returns the
// zero Metadata with a nil error. Anything else must satisfy every canonical rule exactly: format
// byte 0x01; minimal uvarints; 1..MaxKeys keys strictly ascending; known tags; bool 0x00 or 0x01;
// valid UTF-8; every length limit; list items strictly ascending; no truncation; no trailing bytes;
// total length at most MaxMetadataBytes. Violations are ErrMalformed errors, never normalized.
// For every accepted input, Decode(b).Encode() equals b. The result shares no memory with encoded.
func Decode(encoded []byte) (Metadata, error) {
	if len(encoded) == 0 {
		return Metadata{}, nil
	}
	if len(encoded) > MaxMetadataBytes {
		return Metadata{}, malformedf("encoding is %d bytes, over %d", len(encoded), MaxMetadataBytes)
	}
	r := &reader{b: encoded}
	if f := r.byte(); f != FormatV1 {
		return Metadata{}, malformedf("unknown format byte 0x%02x", f)
	}
	n := r.uvarint()
	if r.err == nil && (n == 0 || n > MaxKeys) {
		return Metadata{}, malformedf("%d keys, want 1..%d", n, MaxKeys)
	}
	entries := make([]entry, 0, min(n, MaxKeys))
	for i := uint64(0); i < n && r.err == nil; i++ {
		e := r.entry()
		if r.err == nil && i > 0 && entries[i-1].key >= e.key {
			return Metadata{}, malformedf("key %q is not strictly ascending", e.key)
		}
		entries = append(entries, e)
	}
	if r.err != nil {
		return Metadata{}, r.err
	}
	if len(r.b) != 0 {
		return Metadata{}, malformedf("%d trailing bytes", len(r.b))
	}
	return Metadata{entries: entries}, nil
}

// reader consumes bytes and latches the first error, so callers check it once.
type reader struct {
	b   []byte
	err error
}

func (r *reader) fail(format string, args ...any) {
	if r.err == nil {
		r.err = malformedf(format, args...)
	}
}

func (r *reader) byte() byte {
	if r.err != nil || len(r.b) == 0 {
		r.fail("truncated")
		return 0
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c
}

func (r *reader) take(n uint64) []byte {
	if r.err != nil || n > uint64(len(r.b)) {
		r.fail("truncated")
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) uvarint() uint64 {
	if r.err != nil {
		return 0
	}
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.fail("bad uvarint")
		return 0
	}
	if n != len(binary.AppendUvarint(nil, v)) {
		r.fail("non-minimal uvarint")
		return 0
	}
	r.b = r.b[n:]
	return v
}

// text reads a length-prefixed string of at most limit bytes.
func (r *reader) text(limit int) string {
	n := r.uvarint()
	if r.err == nil && n > uint64(limit) {
		r.fail("text is %d bytes, over %d", n, limit)
	}
	b := r.take(n)
	if r.err == nil && !utf8.Valid(b) {
		r.fail("text is not valid UTF-8")
	}
	return string(b)
}

func (r *reader) entry() entry {
	key := r.text(MaxKeyBytes)
	if r.err == nil {
		if err := checkKey(key); err != nil {
			r.err = err
		}
	}
	tag := Kind(r.byte())
	return entry{key: key, val: r.value(tag)}
}

func (r *reader) value(tag Kind) Value {
	if r.err != nil {
		return Value{}
	}
	switch tag {
	case KindString:
		return OfString(r.text(MaxStringBytes))
	case KindInt64:
		b := r.take(8)
		if r.err != nil {
			return Value{}
		}
		return OfInt64(int64(binary.BigEndian.Uint64(b)))
	case KindBool:
		switch c := r.byte(); c {
		case 0, 1:
			return OfBool(c == 1)
		default:
			r.fail("bool byte 0x%02x", c)
		}
	case KindStringList:
		return r.list()
	default:
		r.fail("unknown tag %d", tag)
	}
	return Value{}
}

func (r *reader) list() Value {
	n := r.uvarint()
	if r.err == nil && n > MaxListItems {
		r.fail("list has %d items, over %d", n, MaxListItems)
	}
	var items []string
	for i := uint64(0); i < n && r.err == nil; i++ {
		it := r.text(MaxListItemBytes)
		if r.err == nil && i > 0 && items[i-1] >= it {
			r.fail("list items are not strictly ascending")
		}
		items = append(items, it)
	}
	return Value{kind: KindStringList, items: items}
}

// HashOf returns the metadata hash, SHA-256 of encoded. Callers compute it only for non-empty encodings.
func HashOf(encoded []byte) [HashSize]byte { return sha256.Sum256(encoded) }

// Check is the stateless validity check of a commit's metadata fields. Both empty is valid (no
// metadata). Exactly one empty, a hash whose length is not HashSize, bytes that fail Decode, or
// a hash that is not HashOf(metadata) is an ErrMalformed error. Otherwise it returns nil.
func Check(metadata, metadataHash []byte) error {
	if len(metadata) == 0 && len(metadataHash) == 0 {
		return nil
	}
	if len(metadata) == 0 || len(metadataHash) == 0 {
		return malformedf("metadata and metadata hash must both be set or both be empty")
	}
	if len(metadataHash) != HashSize {
		return malformedf("metadata hash is %d bytes, want %d", len(metadataHash), HashSize)
	}
	if _, err := Decode(metadata); err != nil {
		return err
	}
	if h := HashOf(metadata); !bytes.Equal(h[:], metadataHash) {
		return malformedf("metadata hash does not match the metadata")
	}
	return nil
}
