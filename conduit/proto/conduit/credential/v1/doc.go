// Package credentialproto holds the committed conduit.credential.v1 schema,
// credential.proto, and the tests that pin its wire shape (package name,
// go_package, RPC signatures, field numbers, no secret in a response, no
// identity field on a request).
//
// The package exports no Go symbols. The Go code generated from the schema
// lives in gen/conduit/credential/v1 (package credentialv1).
package credentialproto
