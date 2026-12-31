#!/bin/sh
# Regenerate gen/ from proto/: buf generate, then keep the String of each request carrying a secret or a token
# from printing it. protobuf-go ignores the debug_redact option, so String is pointed at redacted() in the
# redact.go beside the generated file. credentialv1's and tokenv1's String tests fail if a patch is missing.
# Needs buf, protoc-gen-go and protoc-gen-connect-go on PATH.
set -eu
cd "$(dirname "$0")"
buf generate

# redact <generated file> <message>
redact() {
	old="func (x *$2) String() string {
	return protoimpl.X.MessageStringOf(x)
}"
	new="func (x *$2) String() string {
	return protoimpl.X.MessageStringOf(x.redacted())
}"
	perl -0pi -e '
		BEGIN { $old = shift; $new = shift; $name = shift }
		$n = s/\Q$old\E/$new/ or die "String method of $name not found\n";
	' "$old" "$new" "$2" "$1"
}

redact ../gen/conduit/credential/v1/credential.pb.go PutCredentialRequest
redact ../gen/conduit/token/v1/token.pb.go RevokeTokenRequest
