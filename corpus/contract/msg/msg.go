package msg

import (
	"time"

	"github.com/mech-machina/machina-sdk-go/corpus/contract/primitives"
)

// Round 8: transaction envelope — signed message + payload attachments (transactions.html
// "Transaction envelope", basis: Celestia MsgPayForBlobs). Every payload-carrying tx is an
// envelope of two parts that travel together but are verified differently:
//
//   - Signed message: the small fields (IDs, addresses, flags, hash anchors) — the only
//     part signed, hashed into the tx ID, and entering merkleized consensus state.
//   - Payload attachments: the raw payload bytes (chunk-manifest entries with chunk text,
//     embedding vector, graph element records) riding beside the signed message, OUTSIDE
//     the signature. They never enter consensus state; every validating node extracts them
//     into its own DA-layer Pebble instance at DeliverTx.
//
// In these Go structs, attachment-borne payloads appear as fields on the same struct for
// convenience, each marked "payload attachment" — on the wire they sit outside the signed
// message, bound to it by their signed anchor.
//
// Binding rule (CheckTx, structural): every anchor field names exactly one attachment, and
// admission requires EXACT hash equality — recompute the anchor from the attached bytes,
// compare byte-for-byte. A tx with a missing, extra, or non-matching attachment is rejected
// before the mempool, as malformed rather than invalid. Because the anchors sit under the
// signature, the attachments are transitively authenticated. Per-attachment and
// per-envelope byte caps are consensus parameters (governance-set); fee-per-byte is
// assessed over the full envelope including attachments.

// MessageDocumentCommit — consensus.IngestionCommitter.CommitDocument.
type DocumentCommit struct {
	DocumentID         primitives.DocumentID
	DocumentVersion    primitives.DocumentVersion
	Collection         primitives.Collection
	SupersedesCommitID *primitives.CommitID // nil on v1; explicit, never inferred
	ExpiresAt          *time.Time           // nil = no expiration
	SourceHash         primitives.ChunkHash // DA-layer anchor for the source document
	// ChunkManifest is a payload attachment (round 8) — outside the signed message, bound
	// by ChunkManifestHash and checked byte-for-byte at CheckTx. The ordered entries (chunk
	// text included) are the real DA-layer payload every validating node extracts at
	// DeliverTx.
	ChunkManifest []ChunkManifestEntry
	// ChunkManifestHash is the signed anchor for ChunkManifest — Merkle root over the
	// ordered ChunkHash list; the small value merkleized consensus state actually commits.
	ChunkManifestHash    [32]byte
	SubmitterAddress     primitives.Address
	SubmitterSignature   primitives.Signature
	AccessRestricted     bool // governs source doc AND derived chunk text under one policy
	IngestingNodeAddress primitives.Address
	Timestamp            time.Time
}

// Chunk-manifest entry — data structure, not a transaction. Round 8: entries travel inside
// MessageDocumentCommit's chunk_manifest payload attachment, outside the signed message.
type ChunkManifestEntry struct {
	// ChunkHash = hash(ChunkText bytes) — the per-entry anchor. ChunkManifestHash (signed)
	// is the Merkle root over the ordered ChunkHash list, so ChunkText is transitively
	// authenticated: ChunkHash -> ChunkManifestHash -> signed message.
	ChunkHash primitives.ChunkHash
	// ChunkText is attachment-borne (round 8) — the actual chunk text (ciphertext or
	// plaintext per the parent commit's AccessRestricted), outside the signature; the real
	// DA-layer payload ChunkHash anchors. Checked byte-for-byte at CheckTx.
	ChunkText         []byte
	ExternalID        string // optional, submitter-provided; stable across re-ingestion
	DocumentID        primitives.DocumentID
	DocumentVersion   primitives.DocumentVersion
	Collection        primitives.Collection // inherited from the parent DocumentCommit
	Position          uint32                // ordinal; the ordering ChunkManifestHash commits to
	ChainID           primitives.ChainID
	Language          string
	EnrichmentApplied bool
	DedupOf           *primitives.ChunkHash // set if canonicalization found an equivalent chunk
}

// MessageEmbeddingCommit — consensus.IngestionCommitter.CommitEmbedding. Order-independent
// by design (round-4 doc change): no longer requires a pre-existing ChunkManifestEntry for
// ChunkHash — a chain may receive this before or after its document's
// MessageDocumentCommit, and every node's local handling (the DA-layer ChunkStore's
// PutEmbedding/PutChunk) is symmetric to both orderings. Collection is deliberately absent
// — derivable via ChunkHash's manifest entry once it exists; adding it here would create a
// second source of truth for tenancy.
type EmbeddingCommit struct {
	ChunkHash        primitives.ChunkHash
	EmbeddingModelID string // registered model + version
	// EmbeddingVector is a payload attachment (round 8) — outside the signed message,
	// bound by EmbeddingCommitment. The actual raw vector every validating node extracts
	// into its DA-layer Pebble at DeliverTx, where it is tolerance-checked (cosine/L2
	// epsilon) against a locally recomputed embedding.
	EmbeddingVector []float32
	// EmbeddingCommitment is the signed anchor for EmbeddingVector — an EXACT SHA-256 over
	// the vector's canonical bytes (little-endian float32 array, no header — the DA layer's
	// EmbeddingPayload encoding), checked byte-for-byte at CheckTx; round-8 redefinition,
	// never epsilon-compared. Tolerance applies to the attached vector at DeliverTx, not to
	// this digest.
	EmbeddingCommitment [32]byte
	CommitterAddress    primitives.Address
	CommitterSignature  primitives.Signature
}

// MessageEntityEmbeddingCommit — consensus.EntityEmbeddingCommitter.CommitEntityEmbedding;
// proto field numbers in comments. Mirrors the frozen EmbeddingCommit field for field, with
// the chunk hash replaced by the entity key. Collection is present here although the chunk
// lane deliberately omits it: EntityID is derived within a collection scope and is not
// independently addressable, so there is no manifest entry to derive tenancy from.
type EntityEmbeddingCommit struct {
	Collection        primitives.Collection // org_id = 1 [32], collection_id = 2
	EntityID          primitives.EntityID   // = 3, uint64
	EntityContentHash [32]byte              // = 4, SHA-256 over utf8(title) || 0x0A || utf8(description)
	EmbeddingModelID  string                // = 5, registered model + version
	// EmbeddingVector — repeated float = 6. Payload attachment (round 8): outside the
	// signed message, bound by EmbeddingCommitment; extracted at DeliverTx, where it is
	// tolerance-checked against a locally recomputed embedding.
	EmbeddingVector []float32
	// EmbeddingCommitment — = 7. Signed anchor for EmbeddingVector: EXACT SHA-256 over the
	// vector's canonical bytes (little-endian float32, no header), checked byte-for-byte at
	// CheckTx per the round-8 binding rule; never epsilon-compared. Same redefinition as
	// the chunk lane's EmbeddingCommit.
	EmbeddingCommitment [32]byte
	CommitterAddress    primitives.Address   // = 8 [20]
	CommitterSignature  primitives.Signature // = 9 [64]
}

// MessageGraphCommit — consensus.GraphCommitter.CommitGraph; proto field numbers in
// comments. Entities and Relationships are opaque serialized elements, one record per
// element, so this package imports no protobuf record type at all — decoding is the
// chain-side DA layer's job (blob.DecodeGraphPayload in the rag-chain skeleton).
type GraphCommit struct {
	Collection       primitives.Collection      // org_id = 1 [32], collection_id = 2; never split
	DocumentID       primitives.DocumentID      // = 3 [32]
	DocumentVersion  primitives.DocumentVersion // = 4, uint32
	DocumentCommitID primitives.CommitID        // = 5 [32], the MessageDocumentCommit this derives from
	// Entities/Relationships — repeated bytes = 6 / = 7, one serialized Entity/Relationship
	// record each. Payload attachment (round 8): outside the signed message, bound by
	// GraphPayloadHash; extracted into each validating node's DA-layer Pebble at DeliverTx.
	Entities      [][]byte
	Relationships [][]byte
	// GraphPayloadHash — = 8. Signed anchor for the attachment above: SHA-256 over the
	// CARRIED element bytes (never a re-serialization — protobuf has no canonical form),
	// checked byte-for-byte at CheckTx per the round-8 binding rule; the small value
	// merkleized consensus state commits. Already exact pre-round-8; round 8 only names the
	// signed-anchor/attachment split.
	GraphPayloadHash   [32]byte
	SubmitterAddress   primitives.Address   // = 9 [20]
	SubmitterSignature primitives.Signature // = 10 [64], ed25519 over all other fields
	Timestamp          time.Time            // = 11, int64 unix nanos on the wire
}

// MessageNodeRegister — consensus.NodeRegistrar.RegisterNode.
type NodeRegister struct {
	NodeAddress           primitives.Address
	ChainID               primitives.ChainID
	Tier                  primitives.HardwareTier // declared, trust-on-word
	RPCEndpoint           string                  // where the relay pool forwards a selected query
	AttestationQuote      []byte                  // optional TDX/SEV-SNP quote; nil if not in a confidential VM
	RegistrationSignature primitives.Signature
}
