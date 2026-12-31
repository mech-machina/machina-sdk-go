package tokenv1

import "google.golang.org/protobuf/proto"

// redactedToken replaces the token in the text form of a RevokeTokenRequest.
const redactedToken = "[REDACTED]"

// redacted returns a copy of x whose token is replaced, for String. protobuf-go does not act on the
// debug_redact option, so proto/generate.sh points the generated String at this copy. A nil x stays nil.
func (x *RevokeTokenRequest) redacted() *RevokeTokenRequest {
	if x == nil || x.Token == "" {
		return x
	}
	c := proto.Clone(x).(*RevokeTokenRequest)
	c.Token = redactedToken
	return c
}
