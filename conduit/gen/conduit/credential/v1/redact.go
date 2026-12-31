package credentialv1

import "google.golang.org/protobuf/proto"

// redactedSecret replaces the secret in the text form of a PutCredentialRequest.
const redactedSecret = "[REDACTED]"

// redacted returns a copy of x whose secret is replaced, for String. protobuf-go does not act on the
// debug_redact option, so proto/generate.sh points the generated String at this copy. A nil x stays nil.
func (x *PutCredentialRequest) redacted() *PutCredentialRequest {
	if x == nil || x.Secret == "" {
		return x
	}
	c := proto.Clone(x).(*PutCredentialRequest)
	c.Secret = redactedSecret
	return c
}
