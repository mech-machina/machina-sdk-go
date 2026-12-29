package chaintx_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/docmeta"
)

// devSeedHex is the shared non-production signing key the repo uses for golden vectors.
const devSeedHex = "f6d8b31df6d10f360a38b9f8f85341cd2f69f4bf687196e8cc07f919f772723a"

const goldenDocID = "139d544b821b13ebea14f1b0fe18577222e415c2966e3a3511c4196055232202"

var params = chaintx.Params{NetworkID: 1, ChainID: 1, CreatedHeight: 7, Time: time.UnixMicro(1700000000123456)}

func devKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	seed, err := hex.DecodeString(devSeedHex)
	if err != nil {
		t.Fatal(err)
	}
	return ed25519.NewKeyFromSeed(seed)
}

func docID(t *testing.T) chaintx.DocumentID {
	t.Helper()
	b, err := hex.DecodeString(goldenDocID)
	if err != nil || len(b) != 32 {
		t.Fatalf("bad doc id")
	}
	var id chaintx.DocumentID
	copy(id[:], b)
	return id
}

// checkGolden signs m's SignBytes with the dev key and compares the hex signature with the one
// the reference Python encoder produced for the same message and params.
func checkGolden(t *testing.T, m chaintx.Message, wantSig string) {
	t.Helper()
	sig := ed25519.Sign(devKey(t), m.SignBytes(params))
	if got := hex.EncodeToString(sig); got != wantSig {
		t.Fatalf("signature over SignBytes\n got %s\nwant %s", got, wantSig)
	}
}

// stripSignature removes top-level field 3 (the signature) from an encoded transaction.
func stripSignature(t *testing.T, raw []byte) []byte {
	t.Helper()
	var out []byte
	for b := raw; len(b) > 0; {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			t.Fatalf("bad tag: %v", protowire.ParseError(n))
		}
		l := protowire.ConsumeFieldValue(num, typ, b[n:])
		if l < 0 {
			t.Fatalf("bad field: %v", protowire.ParseError(l))
		}
		if num != 3 {
			out = append(out, b[:n+l]...)
		}
		b = b[n+l:]
	}
	return out
}

// TestDocumentDeleteGolden pins DocumentDelete's sign bytes to the reference encoder.
func TestDocumentDeleteGolden(t *testing.T) {
	m := chaintx.DocumentDelete(docID(t))
	checkGolden(t, m, "defe21b451be31e71c182dbb487b1fb57bc83fef91a59993908c2cfa9c699c0aa5e1f38461a5cf450624e03047f73d886b35b188fbfd67266dd502ba425fe10b")
}

// TestEncodeWrapsSignBytes pins that Encode is SignBytes plus the signature message.
func TestEncodeWrapsSignBytes(t *testing.T) {
	key := devKey(t)
	pub := key.Public().(ed25519.PublicKey)
	m := chaintx.DocumentDelete(docID(t))
	sig := ed25519.Sign(key, m.SignBytes(params))
	tx := m.Encode(params, pub, sig)
	if got := stripSignature(t, tx.Bytes()); !bytes.Equal(got, m.SignBytes(params)) {
		t.Fatalf("encoding without signature != SignBytes\n got %x\nwant %x", got, m.SignBytes(params))
	}
	if !bytes.Contains(tx.Bytes(), pub) || !bytes.Contains(tx.Bytes(), sig) {
		t.Fatal("encoded tx must carry the public key and signature")
	}
}

// TestTxBytesIsCopy pins that mutating Bytes() never alters the Tx.
func TestTxBytesIsCopy(t *testing.T) {
	key := devKey(t)
	m := chaintx.DocumentDelete(docID(t))
	tx := m.Encode(params, key.Public().(ed25519.PublicKey), make([]byte, 64))
	first := tx.Bytes()
	first[0] ^= 0xff
	if bytes.Equal(first, tx.Bytes()) {
		t.Fatal("Bytes must return a copy")
	}
}

// TestTxHash pins that Hash is sha256 of the whole signed encoding.
func TestTxHash(t *testing.T) {
	key := devKey(t)
	m := chaintx.DocumentDelete(docID(t))
	tx := m.Encode(params, key.Public().(ed25519.PublicKey), make([]byte, 64))
	want := sha256.Sum256(tx.Bytes())
	if got := tx.Hash(); got != chaintx.TxHash(want) {
		t.Fatalf("hash %x want %x", got, want)
	}
}

// TestOrgOfAndChunkHashOf pins both identifiers to plain sha256.
func TestOrgOfAndChunkHashOf(t *testing.T) {
	pub := devKey(t).Public().(ed25519.PublicKey)
	if got, want := chaintx.OrgOf(pub), sha256.Sum256(pub); got != chaintx.OrgID(want) {
		t.Fatalf("org %x want %x", got, want)
	}
	want, _ := hex.DecodeString("b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9")
	if got := chaintx.ChunkHashOf([]byte("hello world")); !bytes.Equal(got[:], want) {
		t.Fatalf("chunk hash %x want %x", got, want)
	}
}

func goldenChunks() []chaintx.Chunk {
	return []chaintx.Chunk{{Text: []byte("hello world")}, {Text: []byte("héllo")}}
}

// TestDocumentCommitGolden pins DocumentCommit's sign bytes to the reference encoder.
func TestDocumentCommitGolden(t *testing.T) {
	m, err := chaintx.DocumentCommit(chaintx.DocumentSpec{
		ID: docID(t), Version: 1, Collection: "default", Chunks: goldenChunks(),
	})
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, m, "b099a5c8dba754b8c938d7c042b32a110d6fe901a2ab7d44d558b912d73d98824fa6681719be3cdf05f68971bb2379bcc7394a8419b63bca0b23488b2b11b201")
}

// TestDocumentCommitMetadata checks that metadata rides in fields 7 and 8 with its hash, and that a
// commit without metadata keeps its sign bytes.
func TestDocumentCommitMetadata(t *testing.T) {
	md, err := docmeta.New(map[string]docmeta.Value{
		"region": docmeta.OfString("thorngate"), "domain_turn": docmeta.OfInt64(7),
	})
	if err != nil {
		t.Fatal(err)
	}
	enc := md.Encode()
	hash := docmeta.HashOf(enc)
	base := chaintx.DocumentSpec{ID: docID(t), Version: 1, Collection: "default", Chunks: goldenChunks()}
	plain, err := chaintx.DocumentCommit(base)
	if err != nil {
		t.Fatal(err)
	}
	base.Metadata = enc
	with, err := chaintx.DocumentCommit(base)
	if err != nil {
		t.Fatal(err)
	}
	ps, ws := plain.SignBytes(params), with.SignBytes(params)
	if bytes.Equal(ps, ws) {
		t.Fatal("metadata did not change the sign bytes")
	}
	if !bytes.Contains(ws, enc) || !bytes.Contains(ws, hash[:]) {
		t.Fatal("sign bytes lack the metadata or its hash")
	}
	if bytes.Contains(ps, hash[:]) {
		t.Fatal("a commit without metadata carries a metadata hash")
	}
}

// TestEmbeddingCommitGolden pins EmbeddingCommit's sign bytes to the reference encoder.
func TestEmbeddingCommitGolden(t *testing.T) {
	m, err := chaintx.EmbeddingCommit(chaintx.EmbeddingSpec{
		Chunk: chaintx.ChunkHashOf([]byte("hello world")), ModelID: "snowflake/arctic-embed-s@v1",
		Vector: []float32{0.5, -1.25, 3.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, m, "076382719fa6d10cb888db89f446d5435fc405e10eda8d3d87ca3ac457d5c58c6728f44aa0c8f34168223168290bd906c0b22020cf4739540eff8fdfa3cc7802")
}

// TestDocumentCommitRejects pins each refused document commit input.
func TestDocumentCommitRejects(t *testing.T) {
	many := make([]chaintx.Chunk, 1001)
	for i := range many {
		many[i] = chaintx.Chunk{Text: []byte{byte(i), byte(i >> 8)}}
	}
	cases := []struct {
		name string
		spec chaintx.DocumentSpec
	}{
		{"empty collection", chaintx.DocumentSpec{Chunks: goldenChunks()}},
		{"no chunks", chaintx.DocumentSpec{Collection: "c"}},
		{"too many chunks", chaintx.DocumentSpec{Collection: "c", Chunks: many}},
		{"empty chunk", chaintx.DocumentSpec{Collection: "c", Chunks: []chaintx.Chunk{{}}}},
		{"oversize chunk", chaintx.DocumentSpec{Collection: "c", Chunks: []chaintx.Chunk{{Text: make([]byte, 65537)}}}},
		{"malformed metadata", chaintx.DocumentSpec{Collection: "c", Chunks: goldenChunks(), Metadata: []byte("{}")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := chaintx.DocumentCommit(c.spec); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

// TestEmbeddingCommitRejects pins each refused embedding commit input.
func TestEmbeddingCommitRejects(t *testing.T) {
	ok := chaintx.EmbeddingSpec{ModelID: "m@v1", Vector: []float32{1}}
	cases := map[string]chaintx.EmbeddingSpec{
		"empty model":  {Vector: []float32{1}},
		"empty vector": {ModelID: "m@v1"},
		"nan":          {ModelID: ok.ModelID, Vector: []float32{float32(math.NaN())}},
		"inf":          {ModelID: ok.ModelID, Vector: []float32{float32(math.Inf(1))}},
	}
	for name, spec := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := chaintx.EmbeddingCommit(spec); err == nil {
				t.Fatal("want an error")
			}
		})
	}
	if _, err := chaintx.EmbeddingCommit(ok); err != nil {
		t.Fatalf("valid spec refused: %v", err)
	}
}

func goldenReader() ed25519.PublicKey {
	r := make(ed25519.PublicKey, 32)
	for i := range r {
		r[i] = byte(i)
	}
	return r
}

// TestReadKeyGolden pins grant (scoped and whole-org) and revoke sign bytes to the reference encoder.
func TestReadKeyGolden(t *testing.T) {
	t.Run("scoped grant", func(t *testing.T) {
		checkGolden(t, chaintx.ReadKeyGrant(chaintx.GrantSpec{
			Reader: goldenReader(), Collections: []string{"docs", "notes"}, ExpiryUnix: 1900000000, Label: "ci reader",
		}), "91c78bb3d8c6336516c537a7d117a243dca2f4b382e00692c17e19b31ddee3d88fba32fa49124c094d3ab5c082f6dfe7ab1215ed6dd6bed5a9f88bba4c5c6a04")
	})
	t.Run("whole grant", func(t *testing.T) {
		checkGolden(t, chaintx.ReadKeyGrant(chaintx.GrantSpec{Reader: goldenReader()}),
			"8ba3b3e888c37061a612effedddeeae97aa236591e50dfcf764d9fa6cd9be842d8780a73dc7a4f37ff94e3a1b38c68642cbc4e16861f408e29b6ecbba07dc403")
	})
	t.Run("revoke", func(t *testing.T) {
		checkGolden(t, chaintx.ReadKeyRevoke(goldenReader()),
			"2f63f27f5d9ff0296b8a43cdb6de4f26ee55cef10e690573180c8941716a71ec5de1cdd10039229828e1777fe95606a819193bb058899fa4bcded0aa1a275c0e")
	})
}
