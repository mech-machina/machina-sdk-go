// Package msg — the corpus transaction-message schema, extracted from the
// rag-chain skeleton's internal/chain/msg staging area (T5/T6, 2026-09-09; Option A: one
// contract module, subpackages). The Message* structs are the shared vocabulary a
// foreign repo needs to verify or submit rag-chain txs — structs and enums only, no
// behavior. Submission interfaces, DeliverTx/CheckTx handlers, and lane-rejection
// sentinels stay chain-side in the skeleton's internal/chain/consensus (they are handler
// surface and outcomes, not schema). Traces to api-contracts.md "### Consensus module"
// and transactions.html.
//
// Status: design-target schema, not imported by any build. canopy-core carries its own
// trimmed MVP copy (canopy-core/machina/contract/msg — no per-message signatures, no
// versioning/expiry/access restriction) and that copy, plus the fsm protos, is what the
// running chain actually enforces. Changes here do not reach the chain.
package msg
