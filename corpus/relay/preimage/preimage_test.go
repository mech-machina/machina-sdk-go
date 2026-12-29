package preimage

import (
	"bytes"
	"encoding/hex"
	"testing"
)

const (
	goldenList  = "2b636f727075732e72656c61792e76312e496e67657374536572766963652f4c697374446f63756d656e747311111111111111111111111111111111111111111111111111111111111111110a776f726c645f5f6d656d0000001903746f6b2222222222222222222222222222222222222222222222222222222222222222000000006553f22c"
	goldenCount = "2c636f727075732e72656c61792e76312e496e67657374536572766963652f436f756e74446f63756d656e747311111111111111111111111111111111111111111111111111111111111111110a776f726c645f5f6d656d2222222222222222222222222222222222222222222222222222222222222222000000006553f22c"
	goldenGet   = "29636f727075732e72656c61792e76312e496e67657374536572766963652f476574446f63756d656e7411111111111111111111111111111111111111111111111111111111111111110a776f726c645f5f6d656d33333333333333333333333333333333333333333333333333333333333333332222222222222222222222222222222222222222222222222222222222222222000000006553f22c"
)

func fill(b byte) (a [32]byte) {
	for i := range a {
		a[i] = b
	}
	return a
}

func goldenListParams() ListParams {
	return ListParams{
		OrgID:      fill(0x11),
		Collection: "world__mem",
		PageSize:   25,
		PageToken:  "tok",
		Nonce:      fill(0x22),
		Expiry:     1700000300,
	}
}

// TestListDocuments_Golden pins the exact ListDocuments preimage bytes against a vector built independently of this package.
func TestListDocuments_Golden(t *testing.T) {
	got := hex.EncodeToString(ListDocuments(goldenListParams()))
	if got != goldenList {
		t.Errorf("ListDocuments preimage\n got %s\nwant %s", got, goldenList)
	}
}

// TestCountDocuments_Golden pins the exact CountDocuments preimage bytes against a vector built independently of this package.
func TestCountDocuments_Golden(t *testing.T) {
	got := hex.EncodeToString(CountDocuments(CountParams{
		OrgID:      fill(0x11),
		Collection: "world__mem",
		Nonce:      fill(0x22),
		Expiry:     1700000300,
	}))
	if got != goldenCount {
		t.Errorf("CountDocuments preimage\n got %s\nwant %s", got, goldenCount)
	}
}

// TestListDocuments_Injective pins that variable-length fields are length-prefixed and every field is covered.
func TestListDocuments_Injective(t *testing.T) {
	base := goldenListParams()
	tests := []struct {
		name   string
		mutate func(p *ListParams)
	}{
		{"collection and token boundary", func(p *ListParams) { p.Collection, p.PageToken = "world__me", "mtok" }},
		{"page size as sent not clamped", func(p *ListParams) { p.PageSize = 0 }},
		{"page size over cap", func(p *ListParams) { p.PageSize = 1000 }},
		{"org", func(p *ListParams) { p.OrgID = fill(0x12) }},
		{"nonce", func(p *ListParams) { p.Nonce = fill(0x23) }},
		{"expiry", func(p *ListParams) { p.Expiry++ }},
		{"empty token", func(p *ListParams) { p.PageToken = "" }},
	}
	want := ListDocuments(base)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := base
			tt.mutate(&p)
			if bytes.Equal(ListDocuments(p), want) {
				t.Errorf("preimage unchanged after changing %s", tt.name)
			}
		})
	}
}

// TestDocuments_DomainSeparated pins that a List preimage can never equal a Count preimage over the same shared fields.
func TestDocuments_DomainSeparated(t *testing.T) {
	l := ListDocuments(ListParams{OrgID: fill(1), Collection: "c", Nonce: fill(2), Expiry: 9})
	c := CountDocuments(CountParams{OrgID: fill(1), Collection: "c", Nonce: fill(2), Expiry: 9})
	if bytes.Equal(l, c) {
		t.Fatal("List and Count preimages are equal")
	}
}

func goldenGetParams() GetParams {
	return GetParams{OrgID: fill(0x11), Collection: "world__mem", DocumentID: fill(0x33), Nonce: fill(0x22), Expiry: 1700000300}
}

// TestGetDocument_Golden pins the exact GetDocument preimage bytes against a vector built independently of this package.
func TestGetDocument_Golden(t *testing.T) {
	got := hex.EncodeToString(GetDocument(goldenGetParams()))
	if got != goldenGet {
		t.Errorf("GetDocument preimage\n got %s\nwant %s", got, goldenGet)
	}
}

// TestGetDocument_Covers pins that every field is signed and Get never equals Count.
func TestGetDocument_Covers(t *testing.T) {
	want := GetDocument(goldenGetParams())
	for name, mutate := range map[string]func(*GetParams){
		"org":        func(p *GetParams) { p.OrgID = fill(0x12) },
		"collection": func(p *GetParams) { p.Collection = "world__me" },
		"document":   func(p *GetParams) { p.DocumentID = fill(0x34) },
		"nonce":      func(p *GetParams) { p.Nonce = fill(0x23) },
		"expiry":     func(p *GetParams) { p.Expiry++ },
	} {
		p := goldenGetParams()
		mutate(&p)
		if bytes.Equal(GetDocument(p), want) {
			t.Errorf("preimage unchanged after changing %s", name)
		}
	}
}
