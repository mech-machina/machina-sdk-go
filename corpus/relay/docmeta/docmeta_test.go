package docmeta

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// goldenHex is the C1 encoding of goldenMeta, written out byte by byte: format 01, 4 keys,
// then a "x" string, a true bool, an int64 -2 and the list ["a","b"], keys ascending.
var goldenHex = "0104" +
	"0161010178" +
	"01620301" +
	"016e02" + strings.Repeat("ff", 7) + "fe" +
	"0174040201610162"

func goldenMeta(t *testing.T) Metadata {
	t.Helper()
	m, err := New(map[string]Value{
		"t": OfStringList("b", "a"),
		"n": OfInt64(-2),
		"b": OfBool(true),
		"a": OfString("x"),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return m
}

// TestNewEncodeGolden pins the exact canonical bytes of a four-type metadata value.
func TestNewEncodeGolden(t *testing.T) {
	want, err := hex.DecodeString(goldenHex)
	if err != nil {
		t.Fatal(err)
	}
	if got := goldenMeta(t).Encode(); string(got) != string(want) {
		t.Fatalf("Encode = %x, want %x", got, want)
	}
}

// TestNewRejectsInvalid pins every limit New enforces, each as an ErrMalformed.
func TestNewRejectsInvalid(t *testing.T) {
	manyKeys := map[string]Value{}
	for i := 0; i < MaxKeys+1; i++ {
		manyKeys[fmt.Sprintf("k%02d", i)] = OfBool(true)
	}
	bigList := map[string]Value{}
	for i := 0; i < MaxKeys; i++ {
		items := make([]string, MaxListItems)
		for j := range items {
			items[j] = fmt.Sprintf("%03d", j) + strings.Repeat("x", MaxListItemBytes-3)
		}
		bigList[fmt.Sprintf("k%02d", i)] = OfStringList(items...)
	}
	tooManyItems := make([]string, MaxListItems+1)
	for i := range tooManyItems {
		tooManyItems[i] = fmt.Sprintf("i%02d", i)
	}
	tests := []struct {
		name    string
		entries map[string]Value
	}{
		{"nil map", nil},
		{"empty map", map[string]Value{}},
		{"empty key", map[string]Value{"": OfBool(true)}},
		{"uppercase key", map[string]Value{"A": OfBool(true)}},
		{"space in key", map[string]Value{"a b": OfBool(true)}},
		{"key too long", map[string]Value{strings.Repeat("a", MaxKeyBytes+1): OfBool(true)}},
		{"too many keys", manyKeys},
		{"zero value", map[string]Value{"a": {}}},
		{"string too long", map[string]Value{"a": OfString(strings.Repeat("x", MaxStringBytes+1))}},
		{"invalid utf8 string", map[string]Value{"a": OfString("\xff")}},
		{"too many list items", map[string]Value{"a": OfStringList(tooManyItems...)}},
		{"list item too long", map[string]Value{"a": OfStringList(strings.Repeat("x", MaxListItemBytes+1))}},
		{"duplicate list items", map[string]Value{"a": OfStringList("x", "x")}},
		{"invalid utf8 list item", map[string]Value{"a": OfStringList("\xff")}},
		{"over total size", bigList},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, err := New(tc.entries)
			if !errors.Is(err, ErrMalformed) {
				t.Fatalf("err = %v, want ErrMalformed", err)
			}
			if m.Len() != 0 || m.Encode() != nil {
				t.Fatalf("failed New returned a non-zero Metadata")
			}
		})
	}
}

// TestNewAcceptsLimits pins that values exactly at each limit are valid.
func TestNewAcceptsLimits(t *testing.T) {
	items := make([]string, MaxListItems)
	for i := range items {
		items[i] = fmt.Sprintf("%03d", i) + strings.Repeat("y", MaxListItemBytes-3)
	}
	_, err := New(map[string]Value{
		strings.Repeat("a", MaxKeyBytes): OfString(strings.Repeat("x", MaxStringBytes)),
		"l":                              OfStringList(items...),
		"e":                              OfString(""),
		"m":                              OfStringList(),
		"z.z-z_9":                        OfInt64(-1 << 63),
	})
	if err != nil {
		t.Fatalf("New at limits: %v", err)
	}
}

// TestOfStringListSortsAndCopies pins that the constructor sorts bytewise and does not alias its input.
func TestOfStringListSortsAndCopies(t *testing.T) {
	in := []string{"b", "a"}
	v := OfStringList(in...)
	in[0] = "zzz"
	got := v.Items()
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Items = %v, want [a b]", got)
	}
	got[0] = "mutated"
	if v.Items()[0] != "a" {
		t.Fatal("Items returned the internal slice")
	}
}

// TestValueAccessors pins each accessor's value for its own kind and the zero value for others.
func TestValueAccessors(t *testing.T) {
	var zero Value
	if zero.Kind() != KindInvalid {
		t.Fatalf("zero kind = %v", zero.Kind())
	}
	s, n, b, l := OfString("hi"), OfInt64(7), OfBool(true), OfStringList("q")
	if s.Kind() != KindString || s.Text() != "hi" {
		t.Fatalf("string value: %v %q", s.Kind(), s.Text())
	}
	if n.Kind() != KindInt64 || n.Int64() != 7 {
		t.Fatalf("int value: %v %d", n.Kind(), n.Int64())
	}
	if b.Kind() != KindBool || !b.Bool() || OfBool(false).Bool() {
		t.Fatal("bool value")
	}
	if l.Kind() != KindStringList || len(l.Items()) != 1 {
		t.Fatal("list value")
	}
	if s.Int64() != 0 || s.Bool() || s.Items() != nil || n.Text() != "" {
		t.Fatal("accessor of another kind must return the zero value")
	}
}

// TestMetadataAllGetLen pins ascending iteration, lookup and the zero Metadata.
func TestMetadataAllGetLen(t *testing.T) {
	m := goldenMeta(t)
	if m.Len() != 4 {
		t.Fatalf("Len = %d", m.Len())
	}
	var keys []string
	for k := range m.All() {
		keys = append(keys, k)
	}
	if strings.Join(keys, ",") != "a,b,n,t" {
		t.Fatalf("All order = %v", keys)
	}
	for k := range m.All() {
		if k == "a" {
			break
		}
	}
	if v, ok := m.Get("n"); !ok || v.Int64() != -2 {
		t.Fatalf("Get(n) = %v %v", v, ok)
	}
	if _, ok := m.Get("missing"); ok {
		t.Fatal("Get(missing) found a value")
	}
	var zero Metadata
	if zero.Len() != 0 || zero.Encode() != nil {
		t.Fatal("zero Metadata must be empty and encode to nil bytes")
	}
	if _, ok := zero.Get("a"); ok {
		t.Fatal("zero Metadata Get found a value")
	}
}

// TestNewCopiesInput pins that mutating the input map after New does not change the Metadata.
func TestNewCopiesInput(t *testing.T) {
	in := map[string]Value{"a": OfString("x")}
	m, err := New(in)
	if err != nil {
		t.Fatal(err)
	}
	in["a"] = OfString("changed")
	in["b"] = OfBool(true)
	if m.Len() != 1 {
		t.Fatalf("Len = %d", m.Len())
	}
	if v, _ := m.Get("a"); v.Text() != "x" {
		t.Fatalf("Get(a) = %q", v.Text())
	}
}

func mustHex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestDecodeRoundTrip pins that Decode inverts Encode for the golden value and for an empty list.
func TestDecodeRoundTrip(t *testing.T) {
	enc := mustHex(t, goldenHex)
	m, err := Decode(enc)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got := m.Encode(); !bytes.Equal(got, enc) {
		t.Fatalf("Encode = %x, want %x", got, enc)
	}
	if v, ok := m.Get("n"); !ok || v.Int64() != -2 {
		t.Fatalf("Get(n) = %v %v", v, ok)
	}
	if v, ok := m.Get("t"); !ok || len(v.Items()) != 2 {
		t.Fatalf("Get(t) = %v %v", v, ok)
	}
	empty := mustHex(t, "0101"+"01"+"6d"+"04"+"00")
	m2, err := Decode(empty)
	if err != nil || !bytes.Equal(m2.Encode(), empty) {
		t.Fatalf("empty list round trip: %v %x", err, m2.Encode())
	}
	enc[0] = 0xff
	if m.Encode()[0] != 0x01 {
		t.Fatal("Decode result shares memory with its input")
	}
}

// TestDecodeEmpty pins that empty input is "no metadata", not an error.
func TestDecodeEmpty(t *testing.T) {
	for _, in := range [][]byte{nil, {}} {
		m, err := Decode(in)
		if err != nil || m.Len() != 0 {
			t.Fatalf("Decode(%v) = %v, %v", in, m, err)
		}
	}
}

// TestDecodeRejectsNonCanonical pins that every non-canonical or over-limit encoding is ErrMalformed.
func TestDecodeRejectsNonCanonical(t *testing.T) {
	valid := mustHex(t, goldenHex)
	longStr := "01" + "01" + "01" + "61" + "01" + "8102" + strings.Repeat("78", MaxStringBytes+1)
	tests := []struct {
		name string
		in   []byte
	}{
		{"unknown format", mustHex(t, "0201"+"0161010178")},
		{"zero keys", mustHex(t, "0100")},
		{"too many keys", mustHex(t, "0121")},
		{"non-minimal uvarint", mustHex(t, "01"+"8100"+"0161010178")},
		{"trailing byte", append(append([]byte{}, valid...), 0x00)},
		{"truncated", valid[:len(valid)-1]},
		{"truncated header", mustHex(t, "01")},
		{"unknown tag", mustHex(t, "01"+"01"+"0161"+"05")},
		{"bool out of range", mustHex(t, "01"+"01"+"0161"+"0302")},
		{"invalid utf8", mustHex(t, "01"+"01"+"0161"+"01"+"01"+"ff")},
		{"uppercase key", mustHex(t, "01"+"01"+"0141"+"010178")},
		{"empty key", mustHex(t, "01"+"01"+"00"+"010178")},
		{"duplicate keys", mustHex(t, "0102"+"0161010178"+"0161010178")},
		{"descending keys", mustHex(t, "0102"+"0162010178"+"0161010178")},
		{"descending list", mustHex(t, "01"+"01"+"0174"+"04"+"02"+"0162"+"0161")},
		{"duplicate list items", mustHex(t, "01"+"01"+"0174"+"04"+"02"+"0161"+"0161")},
		{"list too long", mustHex(t, "01"+"01"+"0174"+"04"+"11")},
		{"string too long", mustHex(t, longStr)},
		{"over total size", bytes.Repeat([]byte{0x01}, MaxMetadataBytes+1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Decode(tc.in); !errors.Is(err, ErrMalformed) {
				t.Fatalf("Decode(%x) err = %v, want ErrMalformed", tc.in, err)
			}
		})
	}
}

// TestHashOf pins the hash as plain SHA-256 of the bytes.
func TestHashOf(t *testing.T) {
	enc := mustHex(t, goldenHex)
	if got, want := HashOf(enc), sha256.Sum256(enc); got != want {
		t.Fatalf("HashOf = %x, want %x", got, want)
	}
}

// TestCheck pins every outcome of the stateless (bytes, hash) validity check.
func TestCheck(t *testing.T) {
	enc := mustHex(t, goldenHex)
	h := HashOf(enc)
	bad := h
	bad[0] ^= 0xff
	tests := []struct {
		name string
		md   []byte
		hash []byte
		ok   bool
	}{
		{"both empty", nil, nil, true},
		{"both empty non-nil", []byte{}, []byte{}, true},
		{"valid pair", enc, h[:], true},
		{"hash only", nil, h[:], false},
		{"metadata only", enc, nil, false},
		{"short hash", enc, h[:31], false},
		{"long hash", enc, append(h[:], 0), false},
		{"wrong hash", enc, bad[:], false},
		{"non-canonical bytes", append(append([]byte{}, enc...), 0), func() []byte { x := HashOf(append(append([]byte{}, enc...), 0)); return x[:] }(), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Check(tc.md, tc.hash)
			if tc.ok && err != nil {
				t.Fatalf("Check = %v, want nil", err)
			}
			if !tc.ok && !errors.Is(err, ErrMalformed) {
				t.Fatalf("Check = %v, want ErrMalformed", err)
			}
		})
	}
}

// FuzzDecodeRoundTrip pins that anything Decode accepts re-encodes to the same bytes and passes Check.
func FuzzDecodeRoundTrip(f *testing.F) {
	f.Add(mustHex(f, goldenHex))
	f.Add([]byte{})
	f.Add(mustHex(f, "0101016101017"+"8"))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := Decode(b)
		if err != nil {
			return
		}
		if got := m.Encode(); !bytes.Equal(got, b) && !(len(b) == 0 && got == nil) {
			t.Fatalf("Encode = %x, want %x", got, b)
		}
		if len(b) > 0 {
			h := HashOf(b)
			if err := Check(b, h[:]); err != nil {
				t.Fatalf("Check: %v", err)
			}
		}
	})
}
