// Package chaintx builds, signs and hashes the chain transactions a corpus client submits
// through corpus.relay.v1.IngestService. It is pure: no network, no keys. A caller signs
// SignBytes with its own ed25519 key and assembles the result with Encode.
//
// Bytes are pinned by golden vectors shared with canopy-core (lib.Transaction) and the Python
// encoder, so a preimage or encoding drift fails a test before it breaks a write.
package chaintx

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/docmeta"
)

// Distinct fixed-size identifiers, so a chunk hash can never be passed as a document id.
type (
	OrgID      [32]byte // sha256 of the signer's public key
	DocumentID [32]byte
	ChunkHash  [32]byte // sha256 of the chunk text
	TxHash     [32]byte // sha256 of the signed transaction's deterministic encoding
)

// ErrManifestTooLarge reports a document with more chunks than one commit may carry.
var ErrManifestTooLarge = errors.New("chaintx: chunk manifest too large")

// Chain limits a document commit mirrors client-side.
const (
	maxChunks    = 1000
	maxChunkSize = 64 << 10
)

// Message kinds and type URLs, as registered in canopy-core's lib.RegisteredMessages.
const (
	urlPrefix = "type.googleapis.com/types."

	kindDocumentCommit  = "documentCommit"
	kindEmbeddingCommit = "embeddingCommit"
	kindDocumentDelete  = "documentDelete"
	kindReadKeyGrant    = "readKeyGrant"
	kindReadKeyRevoke   = "readKeyRevoke"
)

// Params are the envelope fields every transaction carries. CreatedHeight, NetworkID and
// ChainID come from IngestService.GetChainInfo. A zero Time means time.Now, resolved
// independently by SignBytes and Encode, so callers must set Time before signing.
type Params struct {
	CreatedHeight uint64
	NetworkID     uint64
	ChainID       uint64
	Fee           uint64
	Memo          string
	Time          time.Time
}

// Chunk is one manifest entry of a document commit, in position order.
type Chunk struct {
	Text       []byte
	ExternalID string
}

// DocumentSpec describes one document commit.
type DocumentSpec struct {
	ID         DocumentID
	Version    uint32
	Collection string
	Chunks     []Chunk
	Metadata   []byte // canonical metadata encoding (metadata-filtering); empty when none
}

// EmbeddingSpec describes one embedding commit for a chunk of a committed manifest.
type EmbeddingSpec struct {
	ModelID string
	Chunk   ChunkHash
	Vector  []float32
}

// GrantSpec describes a read-key grant by the org owner.
type GrantSpec struct {
	Reader      ed25519.PublicKey
	Collections []string
	ExpiryUnix  int64
	Label       string
}

// Message is one unsigned chain message. Its zero value is invalid; build it with the
// constructors below.
type Message struct {
	typ     string
	typeURL string
	proto   []byte
}

// Tx is one signed, encoded transaction.
type Tx struct {
	raw  []byte
	hash TxHash
}

func appendBytes(b []byte, num protowire.Number, v []byte) []byte {
	if len(v) == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, v)
}

func appendString(b []byte, num protowire.Number, v string) []byte {
	return appendBytes(b, num, []byte(v))
}

func appendVarint(b []byte, num protowire.Number, v uint64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

// ChunkHashOf returns the hash a manifest entry commits to for text.
func ChunkHashOf(text []byte) ChunkHash { return sha256.Sum256(text) }

// OrgOf returns the org a signer's key belongs to.
func OrgOf(pub ed25519.PublicKey) OrgID { return sha256.Sum256(pub) }

// DocumentCommit builds a document commit. It fails with ErrManifestTooLarge past 1000 chunks,
// and for an empty collection, an empty or oversize chunk, or Metadata that is not a canonical
// [docmeta] encoding. Non-empty Metadata is carried in fields 7 and 8 with its hash.
func DocumentCommit(spec DocumentSpec) (Message, error) {
	switch {
	case spec.Collection == "":
		return Message{}, errors.New("chaintx: empty collection")
	case len(spec.Chunks) == 0:
		return Message{}, errors.New("chaintx: document has no chunks")
	case len(spec.Chunks) > maxChunks:
		return Message{}, fmt.Errorf("%w: %d chunks, limit %d", ErrManifestTooLarge, len(spec.Chunks), maxChunks)
	}
	if len(spec.Metadata) > 0 {
		// Reject what the chain would: bytes that are not a canonical encoding.
		if _, err := docmeta.Decode(spec.Metadata); err != nil {
			return Message{}, fmt.Errorf("chaintx: document metadata: %w", err)
		}
	}
	var manifest []byte
	mh := sha256.New()
	for i, c := range spec.Chunks {
		if len(c.Text) == 0 || len(c.Text) > maxChunkSize {
			return Message{}, fmt.Errorf("chaintx: chunk %d is %d bytes, want 1..%d", i, len(c.Text), maxChunkSize)
		}
		h := ChunkHashOf(c.Text)
		mh.Write(h[:])
		var e []byte
		e = appendBytes(e, 1, h[:])
		e = appendBytes(e, 2, c.Text)
		e = appendString(e, 3, c.ExternalID)
		e = appendVarint(e, 4, uint64(i))
		manifest = appendBytes(manifest, 5, e)
	}
	var p []byte
	p = appendBytes(p, 1, spec.ID[:])
	p = appendVarint(p, 2, uint64(spec.Version))
	p = appendString(p, 4, spec.Collection)
	p = append(p, manifest...)
	p = appendBytes(p, 6, mh.Sum(nil))
	if len(spec.Metadata) > 0 {
		// Fields 7 and 8 are omitted when empty, so a commit without metadata keeps its sign bytes.
		mdh := docmeta.HashOf(spec.Metadata)
		p = appendBytes(p, 7, spec.Metadata)
		p = appendBytes(p, 8, mdh[:])
	}
	return newMessage(kindDocumentCommit, p), nil
}

// EmbeddingCommit builds an embedding commit. The vector length is not checked against the
// model: the chain does.
func EmbeddingCommit(spec EmbeddingSpec) (Message, error) {
	if spec.ModelID == "" {
		return Message{}, errors.New("chaintx: empty embedding model id")
	}
	if len(spec.Vector) == 0 {
		return Message{}, errors.New("chaintx: empty embedding vector")
	}
	packed := make([]byte, 0, 4*len(spec.Vector))
	for i, f := range spec.Vector {
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return Message{}, fmt.Errorf("chaintx: embedding element %d is not finite", i)
		}
		packed = binary.LittleEndian.AppendUint32(packed, math.Float32bits(f))
	}
	cm := sha256.Sum256(packed)
	var p []byte
	p = appendBytes(p, 1, spec.Chunk[:])
	p = appendString(p, 2, spec.ModelID)
	p = appendBytes(p, 3, packed)
	p = appendBytes(p, 4, cm[:])
	return newMessage(kindEmbeddingCommit, p), nil
}

// DocumentDelete builds a delete of every version of one document. The org field is left empty:
// the chain derives it from the signer.
func DocumentDelete(id DocumentID) Message {
	return newMessage(kindDocumentDelete, appendBytes(nil, 1, id[:]))
}

// ReadKeyGrant builds a read-key grant. It does not validate: field limits are enforced by
// IngestService admission and the chain.
func ReadKeyGrant(spec GrantSpec) Message {
	p := appendBytes(nil, 2, spec.Reader)
	for _, c := range spec.Collections {
		p = protowire.AppendTag(p, 3, protowire.BytesType)
		p = protowire.AppendString(p, c)
	}
	if spec.ExpiryUnix > 0 {
		p = appendVarint(p, 4, uint64(spec.ExpiryUnix))
	}
	p = appendString(p, 5, spec.Label)
	return newMessage(kindReadKeyGrant, p)
}

// ReadKeyRevoke builds a revoke of the read key reader.
func ReadKeyRevoke(reader ed25519.PublicKey) Message {
	return newMessage(kindReadKeyRevoke, appendBytes(nil, 2, reader))
}

func newMessage(kind string, proto []byte) Message {
	return Message{typ: kind, typeURL: urlPrefix + "Message" + upperFirst(kind), proto: proto}
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

// SignBytes returns the exact preimage the transaction signature covers.
func (m Message) SignBytes(p Params) []byte {
	return m.envelope(p, nil, nil)
}

// Encode assembles the signed transaction from the signer's public key and the signature
// over SignBytes(p) made with that key. p must be the Params passed to SignBytes. It does not
// verify sig.
func (m Message) Encode(p Params, pub ed25519.PublicKey, sig []byte) Tx {
	raw := m.envelope(p, pub, sig)
	return Tx{raw: raw, hash: sha256.Sum256(raw)}
}

// envelope encodes lib.Transaction; a nil sig omits the signature field.
func (m Message) envelope(p Params, pub, sig []byte) []byte {
	t := p.Time
	if t.IsZero() {
		t = time.Now()
	}
	var anyMsg []byte
	anyMsg = appendString(anyMsg, 1, m.typeURL)
	anyMsg = appendBytes(anyMsg, 2, m.proto)

	var b []byte
	b = appendString(b, 1, m.typ)
	b = appendBytes(b, 2, anyMsg)
	if sig != nil {
		var s []byte
		s = appendBytes(s, 1, pub)
		s = appendBytes(s, 2, sig)
		b = appendBytes(b, 3, s)
	}
	b = appendVarint(b, 4, p.CreatedHeight)
	b = appendVarint(b, 5, uint64(t.UnixMicro()))
	b = appendVarint(b, 6, p.Fee)
	b = appendString(b, 7, p.Memo)
	b = appendVarint(b, 8, p.NetworkID)
	b = appendVarint(b, 9, p.ChainID)
	return b
}

// Bytes returns a copy of the deterministic protobuf encoding the ingest service accepts.
func (t Tx) Bytes() []byte { return append([]byte(nil), t.raw...) }

// Hash returns the transaction hash, known before the transaction is sent.
func (t Tx) Hash() TxHash { return t.hash }
