// Package relay is the shared wire contract for corpus's trusted-relay-pool external,
// client-facing query interface (corpus.relay.v1) — the small, generated-only module a client
// depends on to call a relay, rather than importing canopy-core (the whole node) for it.
//
// This module holds only the wire contract (gen/corpus/relay/v1, generated via buf from
// proto/corpus/relay/v1/relay.proto). It is the sibling of github.com/mech-machina/corpus/pkg/query, which
// carries the internal node-facing corpus.query.v1 contract; both hops speak Connect-RPC, so
// there is exactly one transport pattern in the system.
//
// The generated relayv1connect.NewRelayQueryServiceHandler serves the Connect protocol, gRPC
// and gRPC-Web off a single mount with no additional code. The server side lives in canopy-core
// (machina/relay/api + machina/node), which adapts these wire types to the frozen Go
// api.Querier contract.
package relay
