//go:build integration

package client_test

import (
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/client"
)

type seedSigner struct{ key ed25519.PrivateKey }

func (s seedSigner) Public() ed25519.PublicKey { return s.key.Public().(ed25519.PublicKey) }
func (s seedSigner) Sign(msg []byte) []byte    { return ed25519.Sign(s.key, msg) }

const (
	localnetModel = "snowflake/arctic-embed-s@v1"
	localnetDims  = 384
)

// TestPutAllLocalnet writes 10 documents in one PutAll against a corpus localnet and then
// re-commits one at the same version. Run it with a node built from this tree:
//
//	CORPUS_RELAY_URL=http://localhost:42091 CORPUS_SEED_HEX=$(openssl rand -hex 32) \
//	  go test -count=1 -tags integration -run TestPutAllLocalnet ./client/
func TestPutAllLocalnet(t *testing.T) {
	url, seedHex := os.Getenv("CORPUS_RELAY_URL"), os.Getenv("CORPUS_SEED_HEX")
	if url == "" || seedHex == "" {
		t.Skip("set CORPUS_RELAY_URL and CORPUS_SEED_HEX to run against a corpus localnet")
	}
	seed, err := hex.DecodeString(seedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatalf("CORPUS_SEED_HEX must be %d hex-encoded bytes", ed25519.SeedSize)
	}
	w, err := client.NewWriter(url, seedSigner{ed25519.NewKeyFromSeed(seed)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	col := fmt.Sprintf("putall_%d", time.Now().UnixNano())
	docs := make([]client.PutRequest, 10)
	for i := range docs {
		docs[i] = localnetDoc(col, i)
	}
	res, err := w.PutAll(ctx, client.PutAllRequest{Documents: docs})
	if err != nil {
		t.Fatalf("PutAll: %v", err)
	}
	if len(res.Txs) != 20 {
		t.Fatalf("txs = %d, want 20 (commit and embedding per document)", len(res.Txs))
	}
	lo, hi := res.Txs[0].Height, res.Txs[0].Height
	for _, st := range res.Txs {
		lo, hi = min(lo, st.Height), max(hi, st.Height)
	}
	t.Logf("10 documents committed at heights %d..%d", lo, hi)
	if hi-lo > 1 {
		t.Errorf("height spread = %d blocks, want at most 1", hi-lo)
	}

	// Re-commit document 3 at its version, beside a fresh document: only document 3 is rejected.
	again := []client.PutRequest{docs[3], localnetDoc(col, 10)}
	_, err = w.PutAll(ctx, client.PutAllRequest{Documents: again})
	var pe *client.PutAllError
	if !errors.As(err, &pe) {
		t.Fatalf("re-commit error = %v, want *PutAllError", err)
	}
	if len(pe.Failures) != 1 || pe.Failures[0].Index != 0 || pe.Failures[0].Tx.RejectCode != 1116 {
		t.Fatalf("failures = %+v, want document 0 with code 1116", pe.Failures)
	}
	t.Cleanup(func() {
		ids := make([]chaintx.DocumentID, 11)
		for i := range ids {
			ids[i] = localnetID(col, i)
		}
		_, _ = w.Delete(context.WithoutCancel(ctx), client.DeleteRequest{IDs: ids})
	})
}

func localnetID(col string, i int) chaintx.DocumentID {
	var id chaintx.DocumentID
	copy(id[:], col)
	binary.BigEndian.PutUint32(id[len(id)-4:], uint32(i))
	return id
}

func localnetDoc(col string, i int) client.PutRequest {
	vec := make([]float32, localnetDims)
	vec[i%localnetDims] = 1
	return client.PutRequest{
		Collection: col,
		ID:         localnetID(col, i),
		Version:    1,
		ModelID:    localnetModel,
		Chunks:     []client.Chunk{{ExternalID: fmt.Sprint(i), Text: []byte(fmt.Sprintf("%s document %d", col, i)), Vector: vec}},
	}
}
