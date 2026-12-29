// Package preimage holds the canonical signed byte layouts of the NEW client-facing requests
// (collection list and count, document get).The relay verifies against these functions and clients sign with
// them, so the two sides cannot drift. Each layout is domain-separated (a method tag) and
// injective (fixed fields raw, variable fields uvarint length-prefixed, integers big-endian).
// Golden vectors pin the bytes. The existing QueryRequest preimage is not here: it stays owned
// by the relay (machina/relay/api canonicalQuery), where its sibling tasks change it. Write
// signing is the chain transaction's own sign bytes (pkg/relay/chaintx), not a preimage here.
package preimage

import "encoding/binary"

// ListParams are the fields IngestService.ListDocuments signs. PageSize is the value as sent,
// before the server clamps it.
type ListParams struct {
	OrgID      [32]byte
	Collection string
	PageSize   uint32
	PageToken  string
	Nonce      [32]byte
	Expiry     int64
}

// CountParams are the fields IngestService.CountDocuments signs.
type CountParams struct {
	OrgID      [32]byte
	Collection string
	Nonce      [32]byte
	Expiry     int64
}

// GetParams are the fields IngestService.GetDocument signs.
type GetParams struct {
	OrgID      [32]byte
	Collection string
	DocumentID [32]byte
	Nonce      [32]byte
	Expiry     int64
}

const servicePrefix = "corpus.relay.v1.IngestService/"

// GetDocument returns the bytes a GetDocument signature covers.
func GetDocument(p GetParams) []byte {
	b := appendTag(make([]byte, 0, 192+len(p.Collection)), "GetDocument")
	b = append(b, p.OrgID[:]...)
	b = appendString(b, p.Collection)
	b = append(b, p.DocumentID[:]...)
	b = append(b, p.Nonce[:]...)
	return binary.BigEndian.AppendUint64(b, uint64(p.Expiry)) //nolint:gosec // callers check Expiry is positive
}

// ListDocuments returns the bytes a ListDocuments signature covers: the method tag, then the
// fields with variable-length ones uvarint length-prefixed and integers big-endian.
func ListDocuments(p ListParams) []byte {
	b := appendTag(make([]byte, 0, 160+len(p.Collection)+len(p.PageToken)), "ListDocuments")
	b = append(b, p.OrgID[:]...)
	b = appendString(b, p.Collection)
	b = binary.BigEndian.AppendUint32(b, p.PageSize)
	b = appendString(b, p.PageToken)
	b = append(b, p.Nonce[:]...)
	return binary.BigEndian.AppendUint64(b, uint64(p.Expiry)) //nolint:gosec // callers check Expiry is positive
}

// CountDocuments returns the bytes a CountDocuments signature covers.
func CountDocuments(p CountParams) []byte {
	b := appendTag(make([]byte, 0, 160+len(p.Collection)), "CountDocuments")
	b = append(b, p.OrgID[:]...)
	b = appendString(b, p.Collection)
	b = append(b, p.Nonce[:]...)
	return binary.BigEndian.AppendUint64(b, uint64(p.Expiry)) //nolint:gosec // callers check Expiry is positive
}

func appendTag(b []byte, method string) []byte {
	b = binary.AppendUvarint(b, uint64(len(servicePrefix)+len(method)))
	b = append(b, servicePrefix...)
	return append(b, method...)
}

func appendString(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}
