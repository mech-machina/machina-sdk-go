// Package digest — reserved subpackage of contract (Option A) for the digest and
// commitment rules of the contract: QueryHash and ResultHash preimages, the round-8
// signed-anchor computations (ChunkManifestHash Merkle root, EmbeddingCommitment SHA-256
// over canonical little-endian float32 bytes, GraphPayloadHash over carried element
// bytes), and signature preimages such as ServerSignature. No code yet: as of the T5
// decision (2026-09-09) these rules live as prose on the primitives/msg fields they
// anchor; they move here as pure functions when first implemented, so committer and
// verifier provably share one preimage definition per digest.
package digest
