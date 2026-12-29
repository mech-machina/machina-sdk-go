package docfilter_test

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/docfilter"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/docmeta"
)

func mustEncode(t *testing.T, f docfilter.Filter) []byte {
	t.Helper()
	b, err := f.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return b
}

// TestTrustedOnly pins the one encoding every client signs for a trusted-only query: the reserved
// key compared with bool true, and it parses back.
func TestTrustedOnly(t *testing.T) {
	got := mustEncode(t, docfilter.TrustedOnly())
	want := mustEncode(t, docfilter.Compare(docfilter.OpEq, "trusted", docmeta.OfBool(true)))
	if !bytes.Equal(got, want) {
		t.Errorf("TrustedOnly bytes = %x, want %x", got, want)
	}
	if docmeta.KeyTrusted != "trusted" {
		t.Errorf("KeyTrusted = %q, want %q", docmeta.KeyTrusted, "trusted")
	}
	parsed, err := docfilter.Parse(got)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !bytes.Equal(mustEncode(t, parsed), got) {
		t.Errorf("TrustedOnly does not round-trip")
	}
}

func be64(n byte) []byte { return []byte{0, 0, 0, 0, 0, 0, 0, n} }

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

var existsA = []byte{0x28, 0x01, 'a'}
var existsB = []byte{0x28, 0x01, 'b'}
var existsC = []byte{0x28, 0x01, 'c'}

// goldenCases are the signed wire bytes of C3, shared by the encode and parse tests.
var goldenCases = []struct {
	name     string
	f        docfilter.Filter
	expected []byte
}{
	{"eq string", docfilter.Compare(docfilter.OpEq, "k", docmeta.OfString("v")), []byte{0x01, 0x20, 0x01, 'k', 0x01, 0x01, 'v'}},
	{"ne int", docfilter.Compare(docfilter.OpNe, "n", docmeta.OfInt64(7)), cat([]byte{0x01, 0x21, 0x01, 'n', 0x02}, be64(7))},
	{"lt negative int", docfilter.Compare(docfilter.OpLt, "n", docmeta.OfInt64(-1)), cat([]byte{0x01, 0x22, 0x01, 'n', 0x02}, bytes.Repeat([]byte{0xff}, 8))},
	{"lte string", docfilter.Compare(docfilter.OpLte, "k", docmeta.OfString("m")), []byte{0x01, 0x23, 0x01, 'k', 0x01, 0x01, 'm'}},
	{"gt int", docfilter.Compare(docfilter.OpGt, "n", docmeta.OfInt64(5)), cat([]byte{0x01, 0x24, 0x01, 'n', 0x02}, be64(5))},
	{"gte string", docfilter.Compare(docfilter.OpGte, "k", docmeta.OfString("a")), []byte{0x01, 0x25, 0x01, 'k', 0x01, 0x01, 'a'}},
	{"eq bool", docfilter.Compare(docfilter.OpEq, "b", docmeta.OfBool(true)), []byte{0x01, 0x20, 0x01, 'b', 0x03, 0x01}},
	{"in sorted", docfilter.In("k", docmeta.OfInt64(2), docmeta.OfInt64(1)), cat([]byte{0x01, 0x26, 0x01, 'k', 0x02, 0x02}, be64(1), []byte{0x02}, be64(2))},
	{"contains", docfilter.Contains("t", "x"), []byte{0x01, 0x27, 0x01, 't', 0x01, 'x'}},
	{"exists", docfilter.Exists("a"), cat([]byte{0x01}, existsA)},
	{"not", docfilter.Not(docfilter.Exists("a")), cat([]byte{0x01, 0x12}, existsA)},
	{"and sorted", docfilter.And(docfilter.Exists("b"), docfilter.Exists("a")), cat([]byte{0x01, 0x10, 0x02}, existsA, existsB)},
	{"or sorted", docfilter.Or(docfilter.Exists("b"), docfilter.Exists("a")), cat([]byte{0x01, 0x11, 0x02}, existsA, existsB)},
	{"and flattened", docfilter.And(docfilter.And(docfilter.Exists("b"), docfilter.Exists("a")), docfilter.Exists("c")), cat([]byte{0x01, 0x10, 0x03}, existsA, existsB, existsC)},
	{"and drops duplicates", docfilter.And(docfilter.Exists("b"), docfilter.Exists("a"), docfilter.Exists("a")), cat([]byte{0x01, 0x10, 0x02}, existsA, existsB)},
	{"in drops duplicates", docfilter.In("k", docmeta.OfInt64(1), docmeta.OfInt64(1)), cat([]byte{0x01, 0x26, 0x01, 'k', 0x01, 0x02}, be64(1))},
	{"not not collapses", docfilter.Not(docfilter.Not(docfilter.Exists("a"))), cat([]byte{0x01}, existsA)},
	{"single child and collapses", docfilter.And(docfilter.Exists("a")), cat([]byte{0x01}, existsA)},
	{"duplicate or collapses to leaf", docfilter.Or(docfilter.Exists("a"), docfilter.Exists("a")), cat([]byte{0x01}, existsA)},
	{"one child and under not collapses", docfilter.Not(docfilter.And(docfilter.Exists("a"))), cat([]byte{0x01, 0x12}, existsA)},
	{"fixed point", docfilter.And(docfilter.Not(docfilter.Not(docfilter.And(docfilter.Exists("a"), docfilter.Exists("b")))), docfilter.Exists("c")), cat([]byte{0x01, 0x10, 0x03}, existsA, existsB, existsC)},
}

// TestEncodeGolden pins the canonical bytes of every operator and of each normalization step.
func TestEncodeGolden(t *testing.T) {
	for _, c := range goldenCases {
		t.Run(c.name, func(t *testing.T) {
			if got := mustEncode(t, c.f); !bytes.Equal(got, c.expected) {
				t.Fatalf("Encode = %x, expected %x", got, c.expected)
			}
		})
	}
}

// TestEncodeRejects pins that every builder fault is reported by Encode as ErrMalformed.
func TestEncodeRejects(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	cases := []struct {
		name string
		f    docfilter.Filter
	}{
		{"uppercase key", docfilter.Exists("Bad")},
		{"empty key", docfilter.Exists("")},
		{"key over 64 bytes", docfilter.Exists(long(65))},
		{"unknown op for compare", docfilter.Compare(docfilter.OpAnd, "k", docmeta.OfInt64(1))},
		{"invalid op for compare", docfilter.Compare(docfilter.OpInvalid, "k", docmeta.OfInt64(1))},
		{"in op for compare", docfilter.Compare(docfilter.OpIn, "k", docmeta.OfInt64(1))},
		{"list operand", docfilter.Compare(docfilter.OpEq, "k", docmeta.OfStringList("a"))},
		{"invalid operand", docfilter.Compare(docfilter.OpEq, "k", docmeta.Value{})},
		{"string operand over 256 bytes", docfilter.Compare(docfilter.OpEq, "k", docmeta.OfString(long(257)))},
		{"non utf8 operand", docfilter.Compare(docfilter.OpEq, "k", docmeta.OfString("\xff"))},
		{"in without operands", docfilter.In("k")},
		{"in with list operand", docfilter.In("k", docmeta.OfStringList("a"))},
		{"contains item over 128 bytes", docfilter.Contains("t", long(129))},
		{"contains non utf8 item", docfilter.Contains("t", "\xff")},
		{"and without children", docfilter.And()},
		{"or without children", docfilter.Or()},
		{"and with zero child", docfilter.And(docfilter.Exists("a"), docfilter.Filter{})},
		{"not of zero", docfilter.Not(docfilter.Filter{})},
		{"or with invalid child", docfilter.Or(docfilter.Exists("a"), docfilter.Exists("Bad"))},
		{"invalid child survives not", docfilter.Not(docfilter.Not(docfilter.Exists("Bad")))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := c.f.Encode()
			if !errors.Is(err, docfilter.ErrMalformed) {
				t.Fatalf("Encode err = %v, expected ErrMalformed", err)
			}
			if b != nil {
				t.Fatalf("Encode bytes = %x, expected nil on error", b)
			}
		})
	}
}

func chain(depth int) docfilter.Filter {
	f := docfilter.Exists("k0")
	for i := 1; i <= depth; i++ {
		leaf := docfilter.Exists("k" + strconv.Itoa(i))
		if i%2 == 1 {
			f = docfilter.And(f, leaf)
		} else {
			f = docfilter.Or(f, leaf)
		}
	}
	return f
}

// TestEncodeLimits pins LIM-1: depth 4, 32 leaves, 64 in-values and 4096 bytes, each inclusive.
func TestEncodeLimits(t *testing.T) {
	leaves := func(n int) docfilter.Filter {
		fs := make([]docfilter.Filter, n)
		for i := range fs {
			fs[i] = docfilter.Exists("k" + strconv.Itoa(i))
		}
		return docfilter.Or(fs...)
	}
	ints := func(n int) docfilter.Filter {
		vs := make([]docmeta.Value, n)
		for i := range vs {
			vs[i] = docmeta.OfInt64(int64(i))
		}
		return docfilter.In("k", vs...)
	}
	big := func() docfilter.Filter {
		vs := make([]docmeta.Value, 64)
		for i := range vs {
			vs[i] = docmeta.OfString(strconv.Itoa(i) + strings.Repeat("x", 100))
		}
		return docfilter.In("k", vs...)
	}
	cases := []struct {
		name string
		f    docfilter.Filter
		ok   bool
	}{
		{"depth 4", chain(4), true},
		{"depth 5", chain(5), false},
		{"depth 4 with not at the top", docfilter.Not(chain(3)), true},
		{"depth 5 with not at the top", docfilter.Not(chain(4)), false},
		{"32 leaves", leaves(32), true},
		{"33 leaves", leaves(33), false},
		{"64 in values", ints(64), true},
		{"65 in values", ints(65), false},
		{"over 4096 bytes", big(), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := c.f.Encode()
			if c.ok {
				if err != nil || len(b) == 0 || len(b) > docfilter.MaxFilterBytes {
					t.Fatalf("Encode = %d bytes, %v; expected success within limit", len(b), err)
				}
				return
			}
			if !errors.Is(err, docfilter.ErrMalformed) {
				t.Fatalf("Encode err = %v, expected ErrMalformed", err)
			}
		})
	}
}

// TestZeroAndInvalidFilter pins that the zero Filter is "no filter" and an invalid one is not.
func TestZeroAndInvalidFilter(t *testing.T) {
	var zero docfilter.Filter
	if !zero.IsZero() {
		t.Fatal("zero Filter: IsZero = false")
	}
	if b, err := zero.Encode(); b != nil || err != nil {
		t.Fatalf("zero Encode = %x, %v; expected nil, nil", b, err)
	}
	bad := docfilter.And()
	if bad.IsZero() {
		t.Fatal("invalid Filter: IsZero = true; fail closed requires false")
	}
	if docfilter.Exists("a").IsZero() {
		t.Fatal("valid Filter: IsZero = true")
	}
}

// TestBuildersDoNotRetainInput pins that changing a caller's slice after the call leaves the Filter unchanged.
func TestBuildersDoNotRetainInput(t *testing.T) {
	children := []docfilter.Filter{docfilter.Exists("a"), docfilter.Exists("b")}
	operands := []docmeta.Value{docmeta.OfInt64(1), docmeta.OfInt64(2)}
	and := docfilter.And(children...)
	in := docfilter.In("k", operands...)
	beforeAnd, beforeIn := mustEncode(t, and), mustEncode(t, in)
	children[0] = docfilter.Exists("z")
	operands[0] = docmeta.OfInt64(9)
	if !bytes.Equal(mustEncode(t, and), beforeAnd) || !bytes.Equal(mustEncode(t, in), beforeIn) {
		t.Fatal("a Filter changed after the caller reused its slice")
	}
}

// TestParseRoundTripsGolden pins that Parse accepts every golden encoding and Encode returns the same bytes.
func TestParseRoundTripsGolden(t *testing.T) {
	for _, c := range goldenCases {
		t.Run(c.name, func(t *testing.T) {
			f, err := docfilter.Parse(c.expected)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := mustEncode(t, f); !bytes.Equal(got, c.expected) {
				t.Fatalf("Encode(Parse(b)) = %x, expected %x", got, c.expected)
			}
		})
	}
}

func leafByte(c byte) []byte { return []byte{0x28, 0x01, c} }

// nest builds canonical bytes of alternating and/or nodes, d levels deep, with every node canonical.
func nest(d int) []byte {
	if d == 0 {
		return leafByte('a')
	}
	op := byte(0x11)
	if d%2 == 1 {
		op = 0x10
	}
	return cat([]byte{op, 0x02}, nest(d-1), leafByte(byte('a'+d)))
}

func twoDigits(i int) string { return string([]byte{'0' + byte(i/10), '0' + byte(i%10)}) }

func orOfLeaves(n int) []byte {
	b := []byte{0x01, 0x11, byte(n)}
	for i := 0; i < n; i++ {
		b = append(b, 0x28, 0x03, 'k', '0'+byte(i/10), '0'+byte(i%10))
	}
	return b
}

func inOfStrings(n, size int) []byte {
	b := []byte{0x01, 0x26, 0x01, 'k', byte(n)}
	for i := 0; i < n; i++ {
		s := twoDigits(i) + strings.Repeat("x", size)
		b = append(b, 0x01, byte(len(s)))
		b = append(b, s...)
	}
	return b
}

// TestParseRejects pins every non-canonical or out-of-limit input as ErrMalformed, never normalized.
func TestParseRejects(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
	}{
		{"empty", nil},
		{"format byte 2", []byte{0x02, 0x28, 0x01, 'a'}},
		{"format byte only", []byte{0x01}},
		{"trailing byte", cat([]byte{0x01}, existsA, []byte{0x00})},
		{"unknown opcode 0x13", []byte{0x01, 0x13, 0x28, 0x01, 'a'}},
		{"unknown opcode 0x29", []byte{0x01, 0x29, 0x01, 'a'}},
		{"unknown opcode 0x00", []byte{0x01, 0x00}},
		{"and with one child", cat([]byte{0x01, 0x10, 0x01}, existsA)},
		{"or with zero children", []byte{0x01, 0x11, 0x00}},
		{"children not ascending", cat([]byte{0x01, 0x10, 0x02}, existsB, existsA)},
		{"duplicate children", cat([]byte{0x01, 0x10, 0x02}, existsA, existsA)},
		{"and directly under and", cat([]byte{0x01, 0x10, 0x02, 0x10, 0x02}, existsA, existsB, existsC)},
		{"or directly under or", cat([]byte{0x01, 0x11, 0x02, 0x11, 0x02}, existsA, existsB, existsC)},
		{"not directly under not", cat([]byte{0x01, 0x12, 0x12}, existsA)},
		{"truncated and", cat([]byte{0x01, 0x10, 0x02}, existsA)},
		{"non minimal key length", []byte{0x01, 0x28, 0x81, 0x00, 'a'}},
		{"non minimal child count", cat([]byte{0x01, 0x10, 0x82, 0x00}, existsA, existsB)},
		{"empty key", []byte{0x01, 0x28, 0x00}},
		{"uppercase key", []byte{0x01, 0x28, 0x01, 'A'}},
		{"key over 64 bytes", cat([]byte{0x01, 0x28, 65}, bytes.Repeat([]byte{'a'}, 65))},
		{"key longer than input", []byte{0x01, 0x28, 0x05, 'a'}},
		{"in with zero values", []byte{0x01, 0x26, 0x01, 'k', 0x00}},
		{"in values descending", cat([]byte{0x01, 0x26, 0x01, 'k', 0x02, 0x02}, be64(2), []byte{0x02}, be64(1))},
		{"in duplicate values", cat([]byte{0x01, 0x26, 0x01, 'k', 0x02, 0x02}, be64(1), []byte{0x02}, be64(1))},
		{"in with 65 values", func() []byte {
			b := []byte{0x01, 0x26, 0x01, 'k', 65}
			for i := 0; i < 65; i++ {
				b = append(b, 0x03, byte(i%2))
			}
			return b
		}()},
		{"list scalar tag", []byte{0x01, 0x20, 0x01, 'k', 0x04, 0x00}},
		{"unknown scalar tag", []byte{0x01, 0x20, 0x01, 'k', 0x09, 0x00}},
		{"bool byte 2", []byte{0x01, 0x20, 0x01, 'b', 0x03, 0x02}},
		{"truncated int", []byte{0x01, 0x24, 0x01, 'n', 0x02, 0x00, 0x00}},
		{"string longer than input", []byte{0x01, 0x20, 0x01, 'k', 0x01, 0x05, 'v'}},
		{"non utf8 string", []byte{0x01, 0x20, 0x01, 'k', 0x01, 0x01, 0xff}},
		{"string over 256 bytes", cat([]byte{0x01, 0x20, 0x01, 'k', 0x01, 0x81, 0x02}, bytes.Repeat([]byte{'x'}, 257))},
		{"contains item over 128 bytes", cat([]byte{0x01, 0x27, 0x01, 't', 0x81, 0x01}, bytes.Repeat([]byte{'x'}, 129))},
		{"contains non utf8 item", []byte{0x01, 0x27, 0x01, 't', 0x01, 0xff}},
		{"depth 5", cat([]byte{0x01}, nest(5))},
		{"33 leaves", orOfLeaves(33)},
		{"over 4096 bytes", inOfStrings(64, 100)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := docfilter.Parse(c.in)
			if !errors.Is(err, docfilter.ErrMalformed) {
				t.Fatalf("Parse err = %v, expected ErrMalformed", err)
			}
			if !f.IsZero() {
				t.Fatal("Parse returned a non-zero Filter with an error")
			}
		})
	}
}

// TestParseAcceptsLimits pins that inputs exactly at the depth and leaf limits parse and round-trip.
func TestParseAcceptsLimits(t *testing.T) {
	for name, in := range map[string][]byte{
		"depth 4":   cat([]byte{0x01}, nest(4)),
		"32 leaves": orOfLeaves(32),
	} {
		t.Run(name, func(t *testing.T) {
			f, err := docfilter.Parse(in)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := mustEncode(t, f); !bytes.Equal(got, in) {
				t.Fatalf("Encode(Parse(b)) = %x, expected %x", got, in)
			}
		})
	}
}

// FuzzParseCanonical pins the freeze rule: every input Parse accepts re-encodes to the same bytes.
func FuzzParseCanonical(f *testing.F) {
	for _, c := range goldenCases {
		f.Add(c.expected)
	}
	f.Add(cat([]byte{0x01}, nest(4)))
	f.Add(orOfLeaves(32))
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := docfilter.Parse(b)
		if err != nil {
			if !errors.Is(err, docfilter.ErrMalformed) {
				t.Fatalf("Parse err = %v, expected ErrMalformed", err)
			}
			return
		}
		enc, err := got.Encode()
		if err != nil || !bytes.Equal(enc, b) {
			t.Fatalf("Encode(Parse(%x)) = %x, %v; expected the same bytes", b, enc, err)
		}
	})
}

func mustMeta(t *testing.T, entries map[string]docmeta.Value) docmeta.Metadata {
	t.Helper()
	m, err := docmeta.New(entries)
	if err != nil {
		t.Fatalf("docmeta.New: %v", err)
	}
	return m
}

// TestMatch pins the C3 evaluation rules, and that a parsed filter evaluates like the one it was encoded from.
func TestMatch(t *testing.T) {
	m := mustMeta(t, map[string]docmeta.Value{
		"s": docmeta.OfString("beta"),
		"n": docmeta.OfInt64(5),
		"b": docmeta.OfBool(true),
		"t": docmeta.OfStringList("x", "y"),
	})
	s, n, b := docmeta.OfString, docmeta.OfInt64, docmeta.OfBool
	cases := []struct {
		name     string
		f        docfilter.Filter
		expected bool
	}{
		{"eq string match", docfilter.Compare(docfilter.OpEq, "s", s("beta")), true},
		{"eq string mismatch", docfilter.Compare(docfilter.OpEq, "s", s("alpha")), false},
		{"eq type mismatch", docfilter.Compare(docfilter.OpEq, "s", n(5)), false},
		{"eq missing key", docfilter.Compare(docfilter.OpEq, "zz", s("beta")), false},
		{"eq against list value", docfilter.Compare(docfilter.OpEq, "t", s("x")), false},
		{"eq bool", docfilter.Compare(docfilter.OpEq, "b", b(true)), true},
		{"eq bool other value", docfilter.Compare(docfilter.OpEq, "b", b(false)), false},
		{"ne different value", docfilter.Compare(docfilter.OpNe, "s", s("alpha")), true},
		{"ne equal value", docfilter.Compare(docfilter.OpNe, "s", s("beta")), false},
		{"ne missing key", docfilter.Compare(docfilter.OpNe, "zz", s("beta")), false},
		{"ne type mismatch", docfilter.Compare(docfilter.OpNe, "s", n(1)), false},
		{"not eq matches missing key", docfilter.Not(docfilter.Compare(docfilter.OpEq, "zz", s("beta"))), true},
		{"lt int", docfilter.Compare(docfilter.OpLt, "n", n(6)), true},
		{"lt int equal", docfilter.Compare(docfilter.OpLt, "n", n(5)), false},
		{"lte int equal", docfilter.Compare(docfilter.OpLte, "n", n(5)), true},
		{"gt int", docfilter.Compare(docfilter.OpGt, "n", n(4)), true},
		{"gt negative operand", docfilter.Compare(docfilter.OpGt, "n", n(-1)), true},
		{"gte int equal", docfilter.Compare(docfilter.OpGte, "n", n(5)), true},
		{"gte int above", docfilter.Compare(docfilter.OpGte, "n", n(6)), false},
		{"lt type mismatch", docfilter.Compare(docfilter.OpLt, "n", s("z")), false},
		{"lt string bytewise", docfilter.Compare(docfilter.OpLt, "s", s("gamma")), true},
		{"gt string bytewise", docfilter.Compare(docfilter.OpGt, "s", s("alpha")), true},
		{"lt uppercase sorts first", docfilter.Compare(docfilter.OpLt, "s", s("Z")), false},
		{"lt bool is false", docfilter.Compare(docfilter.OpLt, "b", b(true)), false},
		{"lte bool is false", docfilter.Compare(docfilter.OpLte, "b", b(true)), false},
		{"gt bool is false", docfilter.Compare(docfilter.OpGt, "b", b(false)), false},
		{"gte bool is false", docfilter.Compare(docfilter.OpGte, "b", b(true)), false},
		{"in match", docfilter.In("n", n(1), n(5)), true},
		{"in no match", docfilter.In("n", n(1), n(2)), false},
		{"in mixed types matches by type", docfilter.In("s", n(1), s("beta")), true},
		{"in type mismatch only", docfilter.In("s", n(1), n(2)), false},
		{"in missing key", docfilter.In("zz", n(1)), false},
		{"contains member", docfilter.Contains("t", "x"), true},
		{"contains non member", docfilter.Contains("t", "z"), false},
		{"contains on string key", docfilter.Contains("s", "beta"), false},
		{"contains missing key", docfilter.Contains("zz", "x"), false},
		{"exists present string", docfilter.Exists("s"), true},
		{"exists present list", docfilter.Exists("t"), true},
		{"exists missing", docfilter.Exists("zz"), false},
		{"and all true", docfilter.And(docfilter.Exists("s"), docfilter.Contains("t", "y")), true},
		{"and one false", docfilter.And(docfilter.Exists("s"), docfilter.Exists("zz")), false},
		{"or one true", docfilter.Or(docfilter.Exists("zz"), docfilter.Exists("n")), true},
		{"or none true", docfilter.Or(docfilter.Exists("zz"), docfilter.Exists("yy")), false},
		{"not true", docfilter.Not(docfilter.Exists("s")), false},
		{"nested", docfilter.And(docfilter.Not(docfilter.Exists("zz")), docfilter.Or(docfilter.Compare(docfilter.OpGt, "n", n(9)), docfilter.Contains("t", "x"))), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.f.Match(m); got != c.expected {
				t.Fatalf("Match = %v, expected %v", got, c.expected)
			}
			parsed, err := docfilter.Parse(mustEncode(t, c.f))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := parsed.Match(m); got != c.expected {
				t.Fatalf("parsed Match = %v, expected %v", got, c.expected)
			}
		})
	}
}

// TestMatchZeroAndInvalid pins that no filter matches everything, an invalid one nothing, and an empty map only empty-true filters.
func TestMatchZeroAndInvalid(t *testing.T) {
	m := mustMeta(t, map[string]docmeta.Value{"s": docmeta.OfString("beta")})
	var empty docmeta.Metadata
	if !(docfilter.Filter{}).Match(m) || !(docfilter.Filter{}).Match(empty) {
		t.Fatal("zero Filter must match every document")
	}
	if docfilter.And().Match(m) || docfilter.Exists("Bad").Match(m) {
		t.Fatal("an invalid Filter must match nothing")
	}
	if docfilter.Not(docfilter.Exists("Bad")).Match(m) {
		t.Fatal("Not of an invalid Filter must stay invalid and match nothing")
	}
	cases := []struct {
		name     string
		f        docfilter.Filter
		expected bool
	}{
		{"exists on empty", docfilter.Exists("s"), false},
		{"not exists on empty", docfilter.Not(docfilter.Exists("s")), true},
		{"eq on empty", docfilter.Compare(docfilter.OpEq, "s", docmeta.OfString("beta")), false},
		{"not eq on empty", docfilter.Not(docfilter.Compare(docfilter.OpEq, "s", docmeta.OfString("beta"))), true},
		{"contains on empty", docfilter.Contains("s", "x"), false},
		{"in on empty", docfilter.In("s", docmeta.OfInt64(1)), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.f.Match(empty); got != c.expected {
				t.Fatalf("Match(empty) = %v, expected %v", got, c.expected)
			}
		})
	}
}
