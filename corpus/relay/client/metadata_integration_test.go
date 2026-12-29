//go:build integration

package client_test

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/mech-machina/machina-sdk-go/corpus/relay/chaintx"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/client"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/docfilter"
	"github.com/mech-machina/machina-sdk-go/corpus/relay/docmeta"
)

// TestMetadataAndDeleteLocalnet commits a document with metadata, finds it with a
// metadata_filter query, deletes it with a signed document delete and checks it is gone.
//
//	CORPUS_RELAY_URL=http://localhost:42091 CORPUS_SEED_HEX=$(openssl rand -hex 32) \
//	  go test -count=1 -tags integration -run TestMetadataAndDeleteLocalnet ./client/
func TestMetadataAndDeleteLocalnet(t *testing.T) {
	url, seedHex := os.Getenv("CORPUS_RELAY_URL"), os.Getenv("CORPUS_SEED_HEX")
	if url == "" || seedHex == "" {
		t.Skip("set CORPUS_RELAY_URL and CORPUS_SEED_HEX to run against a corpus localnet")
	}
	seed, err := hex.DecodeString(seedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatalf("CORPUS_SEED_HEX must be %d hex-encoded bytes", ed25519.SeedSize)
	}
	signer := seedSigner{ed25519.NewKeyFromSeed(seed)}
	w, err := client.NewWriter(url, signer)
	if err != nil {
		t.Fatal(err)
	}
	r, err := client.NewReader(url, signer)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	col := fmt.Sprintf("meta_%d", time.Now().UnixNano())
	md, err := docmeta.New(map[string]docmeta.Value{"lang": docmeta.OfString("go"), "year": docmeta.OfInt64(2026)})
	if err != nil {
		t.Fatal(err)
	}
	doc := localnetDoc(col, 0)
	doc.Metadata = md.Encode()
	if _, err := w.Put(ctx, doc); err != nil {
		t.Fatalf("Put with metadata: %v", err)
	}
	t.Cleanup(func() {
		_, _ = w.Delete(context.WithoutCancel(ctx), client.DeleteRequest{IDs: []chaintx.DocumentID{doc.ID}})
	})

	query := func(f docfilter.Filter) []client.Hit {
		t.Helper()
		res, err := r.Query(ctx, client.QueryRequest{Collection: col, Text: string(doc.Chunks[0].Text), TopK: 5, Filter: f})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		return res.Hits
	}
	hits := query(docfilter.Compare(docfilter.OpEq, "lang", docmeta.OfString("go")))
	if len(hits) != 1 || hits[0].DocumentID != doc.ID {
		t.Fatalf("matching filter hits = %+v, want the committed document", hits)
	}
	if got := hits[0].Metadata; string(got) != string(doc.Metadata) {
		t.Errorf("hit metadata = %x, want %x", got, doc.Metadata)
	}
	if hits := query(docfilter.Compare(docfilter.OpEq, "lang", docmeta.OfString("rust"))); len(hits) != 0 {
		t.Errorf("non-matching filter returned %d hits, want 0", len(hits))
	}

	if _, err := w.Delete(ctx, client.DeleteRequest{IDs: []chaintx.DocumentID{doc.ID}}); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if hits := query(docfilter.Filter{}); len(hits) != 0 {
		t.Errorf("after delete query returned %d hits, want 0", len(hits))
	}
	n, err := r.CountDocuments(ctx, client.CountRequest{Collection: col})
	if err != nil || n != 0 {
		t.Errorf("after delete count = %d, %v; want 0", n, err)
	}
}
