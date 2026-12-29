// Package wire — reserved subpackage of contract (Option A) for protocol-version
// negotiation. Empty: the wire schemas were implemented outside this module instead —
// corpus.query.v1 (node-facing) in github.com/mech-machina/corpus/pkg/query (pkg/query) and corpus.relay.v1
// (client-facing) in github.com/mech-machina/corpus/pkg/relay (pkg/relay), each with its own .proto and
// generated types. Consumers take the schemas from those modules, not from here.
//
// Scope boundary vs. packages/go/rpc (round 10): this package is SCHEMA ONLY — message
// definitions and version negotiation. The transport that carries them (Connect-RPC framing,
// correlation, timeouts, caller auth via rpc/authn) is the platform-generic packages/go/rpc
// package, which knows no schema; corpus binds the two with thin adapters (relay Forwarder,
// node inbound handler) around the generated Connect-RPC service.
package wire
