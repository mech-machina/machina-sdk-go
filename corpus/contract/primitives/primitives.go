// Package primitives — the shared boundary types of the corpus contract
// (contract module, Option A: one module, subpackages). Moved verbatim from the
// rag-chain skeleton's internal/chain package (T5/T6, 2026-09-09): the type set every
// consumer of the chain's tx schema, wire protocol, or digests needs, and nothing more.
// No infra dependencies. Traces to api-contracts.md "## rag-chain § Shared boundary types".
//
// Status: not imported by any build; canopy-core keeps its own copy in
// canopy-core/machina/contract/primitives. See package msg's doc for the same caveat.
package primitives

type (
	OrgID           [32]byte // = hash(creator_pubkey); no registration record exists
	CollectionID    string   // org-scoped name; exists implicitly on first reference
	ChainID         string   // one (embedding model, language) pair
	DocumentID      [32]byte
	ChunkHash       [32]byte // over ciphertext or plaintext per the parent doc's AccessRestricted
	QueryHash       [32]byte
	ResultHash      [32]byte
	CommitID        [32]byte // tx hash of a landed commit message
	EpochID         uint64
	Address         [20]byte
	Signature       [64]byte // ed25519
	Height          uint64
	DocumentVersion uint32

	// ModelID is independently declared here, same shape and "<publisher>/<model>@<version>"
	// convention as root-chain's own root.ModelID (same precedent as OrgID: each component
	// boundary declares its own copy rather than importing across the root/rag-chain split).
	ModelID      string
	HardwareTier uint8  // node's declared serving hardware class; trust-on-word, not attested
	Amount       uint64 // smallest on-chain unit; cost / penalty / bond amounts (round 9: no posted-price usage remains)
)

// Collection is the tenancy unit: one fully separate ANN index per pair. Never split —
// a bare CollectionID without its OrgID is not addressable.
type Collection struct {
	OrgID        OrgID
	CollectionID CollectionID
}

// TxReceipt is what every submission surface returns. Submission is admission, not
// finality: AdmittedAtCheckTx says the tx passed the local mempool gate; inclusion must
// be confirmed via TxStatusReader.
type TxReceipt struct {
	TxHash            CommitID
	AdmittedAtCheckTx bool
	ObservedAtHeight  Height // height of the state CheckTx validated against
}

type TxState uint8

const (
	TxStateUnknown TxState = iota
	TxStatePending         // in mempool, CheckTx-passed, not yet included
	TxStateCommitted
	TxStateRejected
)

type TxStatus struct {
	State  TxState
	Height Height // set when TxStateCommitted
	Reason string // set when TxStateRejected
}

// Content-derived graph ids (moved from the skeleton's internal/storage/blob alongside the
// msg extraction): uint64 to match what the graph layer indexes on; derivation is specified
// in data-models.md. They are contract vocabulary — MessageEntityEmbeddingCommit carries an
// EntityID — while the graph record/store types remain skeleton-internal pending the
// storage/blob graph-half split decision.
type (
	EntityID       uint64
	RelationshipID uint64
)
