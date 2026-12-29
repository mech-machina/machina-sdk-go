// Package docfilter is the shared document-filter model: the filter tree, its one canonical
// byte encoding with a fixed normalization set, a parser that rejects anything non-canonical,
// and evaluation against one document's metadata. It does no I/O. The encoding, the opcodes,
// the limits and the normalization set are signed wire and are frozen: an exported Op value
// is never renumbered or reused.
//
// Clients build a [Filter] with [And], [Or], [Not], [Compare], [In], [Contains] and [Exists]
// and call [Filter.Encode]. Receivers call [Parse], which accepts only canonical bytes, and
// [Filter.Match] to evaluate against a [docmeta.Metadata].
package docfilter

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/docmeta"
)

// FormatV1 is the first byte of every encoding. Other values are rejected.
const FormatV1 byte = 0x01

// Limits of the canonical encoding (LIM-1). They are signed wire and never change in place.
const (
	MaxDepth       = 4
	MaxLeaves      = 32
	MaxInValues    = 64
	MaxFilterBytes = 4096
)

// Op is a filter operator. The zero value is OpInvalid. Values are the wire opcodes.
type Op uint8

// The wire opcodes of C3. They are permanent.
const (
	OpInvalid  Op = 0
	OpAnd      Op = 0x10
	OpOr       Op = 0x11
	OpNot      Op = 0x12
	OpEq       Op = 0x20
	OpNe       Op = 0x21
	OpLt       Op = 0x22
	OpLte      Op = 0x23
	OpGt       Op = 0x24
	OpGte      Op = 0x25
	OpIn       Op = 0x26
	OpContains Op = 0x27
	OpExists   Op = 0x28
)

// maxContainsBytes is the C1 list-item limit, which bounds a contains item.
const maxContainsBytes = docmeta.MaxListItemBytes

// ErrMalformed is the one error of the package: a filter that breaks a shape, limit or
// canonical rule, whether built, encoded or parsed. Match it with errors.Is.
var ErrMalformed = &sentinelError{"docfilter: malformed filter"}

type sentinelError struct{ msg string }

func (e *sentinelError) Error() string { return e.msg }

func malformedf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMalformed, fmt.Sprintf(format, args...))
}

// node is one tree node: a boolean operator over children, or a leaf over a key.
type node struct {
	op       Op
	key      string
	operands []docmeta.Value
	item     string
	children []*node
}

// Filter is a filter expression. The zero Filter is "no filter": it matches every document and
// encodes to nil. A Filter is immutable and safe for concurrent use. A Filter built from bad
// input remembers the error; Encode reports it and Match is false.
type Filter struct {
	root *node
	err  error
}

// IsZero reports whether f is the zero Filter (no filter). An invalid Filter is not zero.
func (f Filter) IsZero() bool { return f.root == nil && f.err == nil }

func invalid(err error) Filter { return Filter{err: err} }

func leaf(n *node) Filter { return Filter{root: n} }

// And is true when every child is true. A zero or invalid child, or no children, makes the result invalid.
func And(children ...Filter) Filter { return group(OpAnd, children) }

// Or is true when any child is true. A zero or invalid child, or no children, makes the result invalid.
func Or(children ...Filter) Filter { return group(OpOr, children) }

func group(op Op, children []Filter) Filter {
	if len(children) == 0 {
		return invalid(malformedf("%s without children", opName(op)))
	}
	kids := make([]*node, 0, len(children))
	for _, c := range children {
		if err := childErr(c, op); err != nil {
			return invalid(err)
		}
		kids = append(kids, c.root)
	}
	return leaf(&node{op: op, children: kids})
}

// Not negates child. A zero or invalid child makes the result invalid.
func Not(child Filter) Filter {
	if err := childErr(child, OpNot); err != nil {
		return invalid(err)
	}
	return leaf(&node{op: OpNot, children: []*node{child.root}})
}

func childErr(c Filter, parent Op) error {
	if c.err != nil {
		return c.err
	}
	if c.root == nil {
		return malformedf("%s has a zero child", opName(parent))
	}
	return nil
}

func opName(op Op) string {
	switch op {
	case OpAnd:
		return "and"
	case OpOr:
		return "or"
	case OpNot:
		return "not"
	default:
		return fmt.Sprintf("op 0x%02x", uint8(op))
	}
}

// Compare compares the key's value with a scalar operand. op must be OpEq, OpNe, OpLt,
// OpLte, OpGt or OpGte; any other op, an invalid key, or a list or invalid operand makes the result invalid.
func Compare(op Op, key string, operand docmeta.Value) Filter {
	if op < OpEq || op > OpGte {
		return invalid(malformedf("compare with %s", opName(op)))
	}
	if err := checkKey(key); err != nil {
		return invalid(err)
	}
	if err := checkScalar(operand); err != nil {
		return invalid(err)
	}
	return leaf(&node{op: op, key: key, operands: []docmeta.Value{operand}})
}

// TrustedOnly keeps only documents whose metadata has docmeta.KeyTrusted set to true. Every client
// builds the same bytes through it. It is a client-chosen filter on committed metadata, not a
// policy, and proves nothing about omitted matches.
func TrustedOnly() Filter {
	return Compare(OpEq, docmeta.KeyTrusted, docmeta.OfBool(true))
}

// In is true when the key's value equals any operand of the same type. Operands are scalars; an
// empty list, a list or invalid operand, or more than MaxInValues distinct operands makes the result invalid.
func In(key string, operands ...docmeta.Value) Filter {
	if err := checkKey(key); err != nil {
		return invalid(err)
	}
	if len(operands) == 0 {
		return invalid(malformedf("in with no operands"))
	}
	for _, v := range operands {
		if err := checkScalar(v); err != nil {
			return invalid(err)
		}
	}
	return leaf(&node{op: OpIn, key: key, operands: slices.Clone(operands)})
}

// Contains is true when the key's value is a string list holding item (at most 128 bytes, valid UTF-8).
func Contains(key, item string) Filter {
	if err := checkKey(key); err != nil {
		return invalid(err)
	}
	if err := checkText("contains item", item, maxContainsBytes); err != nil {
		return invalid(err)
	}
	return leaf(&node{op: OpContains, key: key, item: item})
}

// Exists is true when the key is present with any type.
func Exists(key string) Filter {
	if err := checkKey(key); err != nil {
		return invalid(err)
	}
	return leaf(&node{op: OpExists, key: key})
}

func checkKey(k string) error {
	if len(k) == 0 || len(k) > docmeta.MaxKeyBytes {
		return malformedf("key length %d, want 1..%d", len(k), docmeta.MaxKeyBytes)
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

func checkText(what, s string, limit int) error {
	if len(s) > limit {
		return malformedf("%s is %d bytes, over %d", what, len(s), limit)
	}
	if !utf8.ValidString(s) {
		return malformedf("%s is not valid UTF-8", what)
	}
	return nil
}

func checkScalar(v docmeta.Value) error {
	switch v.Kind() {
	case docmeta.KindInt64, docmeta.KindBool:
		return nil
	case docmeta.KindString:
		return checkText("string operand", v.Text(), docmeta.MaxStringBytes)
	default:
		return malformedf("operand kind %d is not a string, int64 or bool", v.Kind())
	}
}

// norm is a normalized subtree with its canonical bytes (without the format byte).
type norm struct {
	op            Op
	kids          []*norm
	enc           []byte
	depth, leaves int
}

// Encode normalizes f, checks the limits and returns the canonical bytes. The zero Filter
// returns nil, nil. A remembered builder error or a limit breach returns nil and an error
// satisfying errors.Is(err, ErrMalformed). The result is a fresh slice.
func (f Filter) Encode() ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.root == nil {
		return nil, nil
	}
	n, err := normalize(f.root)
	if err != nil {
		return nil, err
	}
	if n.depth > MaxDepth {
		return nil, malformedf("depth %d, over %d", n.depth, MaxDepth)
	}
	if n.leaves > MaxLeaves {
		return nil, malformedf("%d leaves, over %d", n.leaves, MaxLeaves)
	}
	out := make([]byte, 0, 1+len(n.enc))
	out = append(out, FormatV1)
	out = append(out, n.enc...)
	if len(out) > MaxFilterBytes {
		return nil, malformedf("%d bytes, over %d", len(out), MaxFilterBytes)
	}
	return out, nil
}

// normalize applies the C3 normalization set bottom-up; one pass reaches the fixed point
// because every child is already normalized when its parent is combined.
func normalize(n *node) (*norm, error) {
	switch n.op {
	case OpAnd, OpOr:
		return normalizeGroup(n)
	case OpNot:
		return normalizeNot(n)
	case OpIn:
		return normalizeIn(n)
	default:
		return &norm{op: n.op, enc: appendLeaf(nil, n), leaves: 1}, nil
	}
}

func normalizeGroup(n *node) (*norm, error) {
	var kids []*norm
	for _, c := range n.children {
		cn, err := normalize(c)
		if err != nil {
			return nil, err
		}
		if cn.op == n.op {
			kids = append(kids, cn.kids...)
		} else {
			kids = append(kids, cn)
		}
	}
	slices.SortFunc(kids, func(a, b *norm) int { return bytes.Compare(a.enc, b.enc) })
	kids = slices.CompactFunc(kids, func(a, b *norm) bool { return bytes.Equal(a.enc, b.enc) })
	if len(kids) == 1 {
		return kids[0], nil
	}
	enc := binary.AppendUvarint([]byte{byte(n.op)}, uint64(len(kids)))
	out := &norm{op: n.op, kids: kids}
	for _, k := range kids {
		enc = append(enc, k.enc...)
		out.depth = max(out.depth, k.depth)
		out.leaves += k.leaves
	}
	out.enc = enc
	out.depth++
	return out, nil
}

func normalizeNot(n *node) (*norm, error) {
	c, err := normalize(n.children[0])
	if err != nil {
		return nil, err
	}
	if c.op == OpNot {
		return c.kids[0], nil
	}
	enc := append([]byte{byte(OpNot)}, c.enc...)
	return &norm{op: OpNot, kids: []*norm{c}, enc: enc, depth: c.depth + 1, leaves: c.leaves}, nil
}

func normalizeIn(n *node) (*norm, error) {
	encs := make([][]byte, len(n.operands))
	for i, v := range n.operands {
		encs[i] = appendScalar(nil, v)
	}
	slices.SortFunc(encs, bytes.Compare)
	encs = slices.CompactFunc(encs, bytes.Equal)
	if len(encs) > MaxInValues {
		return nil, malformedf("in has %d values, over %d", len(encs), MaxInValues)
	}
	enc := appendKey([]byte{byte(OpIn)}, n.key)
	enc = binary.AppendUvarint(enc, uint64(len(encs)))
	for _, e := range encs {
		enc = append(enc, e...)
	}
	return &norm{op: OpIn, enc: enc, leaves: 1}, nil
}

func appendLeaf(buf []byte, n *node) []byte {
	buf = appendKey(append(buf, byte(n.op)), n.key)
	switch n.op {
	case OpContains:
		return appendText(buf, n.item)
	case OpExists:
		return buf
	default:
		return appendScalar(buf, n.operands[0])
	}
}

func appendKey(buf []byte, k string) []byte { return appendText(buf, k) }

func appendText(buf []byte, s string) []byte {
	buf = binary.AppendUvarint(buf, uint64(len(s)))
	return append(buf, s...)
}

func appendScalar(buf []byte, v docmeta.Value) []byte {
	buf = append(buf, byte(v.Kind()))
	switch v.Kind() {
	case docmeta.KindString:
		return appendText(buf, v.Text())
	case docmeta.KindInt64:
		return binary.BigEndian.AppendUint64(buf, uint64(v.Int64()))
	default:
		if v.Bool() {
			return append(buf, 1)
		}
		return append(buf, 0)
	}
}

// parser reads canonical bytes with a sticky error, so a failed step makes every later step a no-op.
type parser struct {
	b      []byte
	pos    int
	leaves int
	err    error
}

// Parse decodes canonical filter bytes. It returns an error satisfying errors.Is(err,
// ErrMalformed) for: empty input; a format byte other than FormatV1; an unknown opcode;
// trailing bytes; truncated input; a non-minimal uvarint; an invalid key or a scalar
// that is not string, int64 or bool, or is over its size limit or not valid UTF-8; an
// and/or with fewer than two children; children or in-values not strictly ascending by
// encoded bytes (which includes duplicates); and directly under and, or directly under or, or not
// directly under not; an in with 0 or more than MaxInValues values; and any breach of
// MaxDepth, MaxLeaves or MaxFilterBytes. It never normalizes: accepted bytes b satisfy
// Encode(Parse(b)) == b. The input is not retained. On error the returned Filter is the zero Filter.
func Parse(encoded []byte) (Filter, error) {
	if len(encoded) == 0 {
		return Filter{}, malformedf("empty input")
	}
	if len(encoded) > MaxFilterBytes {
		return Filter{}, malformedf("%d bytes, over %d", len(encoded), MaxFilterBytes)
	}
	p := &parser{b: encoded}
	if v := p.byte(); p.err == nil && v != FormatV1 {
		p.fail("format byte 0x%02x", v)
	}
	n := p.node(0)
	if p.err == nil && p.pos != len(p.b) {
		p.fail("%d trailing bytes", len(p.b)-p.pos)
	}
	if p.err != nil {
		return Filter{}, p.err
	}
	return Filter{root: n}, nil
}

func (p *parser) fail(format string, args ...any) {
	if p.err == nil {
		p.err = malformedf("at byte %d: %s", p.pos, fmt.Sprintf(format, args...))
	}
}

func (p *parser) byte() byte {
	if p.err != nil {
		return 0
	}
	if p.pos >= len(p.b) {
		p.fail("truncated")
		return 0
	}
	v := p.b[p.pos]
	p.pos++
	return v
}

func (p *parser) take(n uint64) []byte {
	if p.err != nil {
		return nil
	}
	if n > uint64(len(p.b)-p.pos) {
		p.fail("truncated: need %d bytes", n)
		return nil
	}
	s := p.b[p.pos : p.pos+int(n)]
	p.pos += int(n)
	return s
}

func (p *parser) uvarint() uint64 {
	if p.err != nil {
		return 0
	}
	v, n := binary.Uvarint(p.b[p.pos:])
	if n <= 0 {
		p.fail("bad uvarint")
		return 0
	}
	if n != len(binary.AppendUvarint(nil, v)) {
		p.fail("non-minimal uvarint")
		return 0
	}
	p.pos += n
	return v
}

func (p *parser) text(what string, limit int) string {
	n := p.uvarint()
	if p.err == nil && n > uint64(limit) {
		p.fail("%s is %d bytes, over %d", what, n, limit)
	}
	s := p.take(n)
	if p.err == nil && !utf8.Valid(s) {
		p.fail("%s is not valid UTF-8", what)
	}
	return string(s)
}

func (p *parser) key() string {
	k := p.text("key", docmeta.MaxKeyBytes)
	if p.err != nil {
		return ""
	}
	if err := checkKey(k); err != nil {
		p.err = err
	}
	return k
}

// scalar reads one string, int64 or bool and returns it with its encoded bytes.
func (p *parser) scalar() (docmeta.Value, []byte) {
	start := p.pos
	var v docmeta.Value
	switch tag := docmeta.Kind(p.byte()); {
	case p.err != nil:
	case tag == docmeta.KindString:
		v = docmeta.OfString(p.text("string", docmeta.MaxStringBytes))
	case tag == docmeta.KindInt64:
		if raw := p.take(8); p.err == nil {
			v = docmeta.OfInt64(int64(binary.BigEndian.Uint64(raw)))
		}
	case tag == docmeta.KindBool:
		switch b := p.byte(); {
		case p.err != nil:
		case b > 1:
			p.fail("bool byte 0x%02x", b)
		default:
			v = docmeta.OfBool(b == 1)
		}
	default:
		p.fail("scalar tag 0x%02x", uint8(tag))
	}
	return v, p.b[start:p.pos]
}

// node reads one node at boolean nesting depth (the count of and/or/not above it).
func (p *parser) node(depth int) *node {
	op := Op(p.byte())
	if p.err != nil {
		return nil
	}
	switch op {
	case OpAnd, OpOr:
		return p.group(op, depth+1)
	case OpNot:
		return p.not(depth + 1)
	default:
		return p.leaf(op)
	}
}

func (p *parser) group(op Op, depth int) *node {
	if depth > MaxDepth {
		p.fail("depth over %d", MaxDepth)
		return nil
	}
	n := p.uvarint()
	if p.err == nil && (n < 2 || n > uint64(len(p.b)-p.pos)) {
		p.fail("%s with %d children", opName(op), n)
	}
	if p.err != nil {
		return nil
	}
	out := &node{op: op, children: make([]*node, 0, n)}
	var prev []byte
	for range n {
		start := p.pos
		c := p.node(depth)
		if p.err != nil {
			return nil
		}
		if c.op == op {
			p.fail("%s directly under %s", opName(op), opName(op))
			return nil
		}
		enc := p.b[start:p.pos]
		if prev != nil && bytes.Compare(prev, enc) >= 0 {
			p.fail("children not strictly ascending")
			return nil
		}
		prev = enc
		out.children = append(out.children, c)
	}
	return out
}

func (p *parser) not(depth int) *node {
	if depth > MaxDepth {
		p.fail("depth over %d", MaxDepth)
		return nil
	}
	c := p.node(depth)
	if p.err != nil {
		return nil
	}
	if c.op == OpNot {
		p.fail("not directly under not")
		return nil
	}
	return &node{op: OpNot, children: []*node{c}}
}

func (p *parser) leaf(op Op) *node {
	if op < OpEq || op > OpExists {
		p.fail("unknown opcode 0x%02x", uint8(op))
		return nil
	}
	if p.leaves++; p.leaves > MaxLeaves {
		p.fail("more than %d leaves", MaxLeaves)
		return nil
	}
	n := &node{op: op, key: p.key()}
	switch {
	case p.err != nil:
		return nil
	case op == OpIn:
		n.operands = p.inValues()
	case op == OpContains:
		n.item = p.text("contains item", maxContainsBytes)
	case op != OpExists:
		v, _ := p.scalar()
		n.operands = []docmeta.Value{v}
	}
	if p.err != nil {
		return nil
	}
	return n
}

func (p *parser) inValues() []docmeta.Value {
	n := p.uvarint()
	if p.err == nil && (n < 1 || n > MaxInValues) {
		p.fail("in with %d values", n)
	}
	var values []docmeta.Value
	var prev []byte
	for range n {
		v, enc := p.scalar()
		if p.err != nil {
			return nil
		}
		if prev != nil && bytes.Compare(prev, enc) >= 0 {
			p.fail("in values not strictly ascending")
			return nil
		}
		prev = enc
		values = append(values, v)
	}
	return values
}

// Match reports whether m satisfies the filter, by the C3 evaluation rules. The zero Filter
// matches everything, including the zero Metadata; an invalid Filter matches nothing. eq, ne,
// lt, lte, gt, gte and in are false unless the key is present with a scalar of the operand's
// type (a mismatch is false, not an error); int64 orders numerically, strings bytewise, and lt, lte, gt
// and gte on bool are false. ne is "present, same type, different value", so a missing key
// fails both eq and ne while not(eq) matches it. contains is true when the value is a string list holding
// the item; exists is true for any present key. A document with no metadata matches only filters true on an empty map.
func (f Filter) Match(m docmeta.Metadata) bool {
	if f.err != nil {
		return false
	}
	if f.root == nil {
		return true
	}
	return f.root.eval(m)
}

func (n *node) eval(m docmeta.Metadata) bool {
	switch n.op {
	case OpAnd:
		return slices.IndexFunc(n.children, func(c *node) bool { return !c.eval(m) }) < 0
	case OpOr:
		return slices.IndexFunc(n.children, func(c *node) bool { return c.eval(m) }) >= 0
	case OpNot:
		return !n.children[0].eval(m)
	}
	have, ok := m.Get(n.key)
	if !ok {
		return false
	}
	switch n.op {
	case OpExists:
		return true
	case OpContains:
		return have.Kind() == docmeta.KindStringList && slices.Contains(have.Items(), n.item)
	case OpIn:
		return slices.ContainsFunc(n.operands, func(want docmeta.Value) bool { return holds(OpEq, have, want) })
	default:
		return holds(n.op, have, n.operands[0])
	}
}

// holds applies a comparison operator to a present value and a scalar operand.
func holds(op Op, have, want docmeta.Value) bool {
	if have.Kind() != want.Kind() {
		return false
	}
	c, ordered := order(have, want)
	switch op {
	case OpEq:
		return c == 0
	case OpNe:
		return c != 0
	}
	if !ordered {
		return false
	}
	switch op {
	case OpLt:
		return c < 0
	case OpLte:
		return c <= 0
	case OpGt:
		return c > 0
	default:
		return c >= 0
	}
}

// order compares two scalars of one kind; ordered is false for bool, which only has equality.
func order(a, b docmeta.Value) (c int, ordered bool) {
	switch a.Kind() {
	case docmeta.KindString:
		return strings.Compare(a.Text(), b.Text()), true
	case docmeta.KindInt64:
		return cmp.Compare(a.Int64(), b.Int64()), true
	default:
		if a.Bool() == b.Bool() {
			return 0, false
		}
		return 1, false
	}
}
