package credentialproto_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func readProto(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("credential.proto")
	if err != nil {
		t.Fatalf("read credential.proto: %v", err)
	}
	return string(b)
}

// messageBody returns the text between the braces of "message <name> {" up to the first closing brace at line start.
func messageBody(t *testing.T, src, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)message ` + name + ` \{(.*?)\n\}`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("credential.proto lacks message %s", name)
	}
	return m[1]
}

// TestCredentialProtoPackageAndGoPackage pins the proto package and the go_package option the generated code depends on.
func TestCredentialProtoPackageAndGoPackage(t *testing.T) {
	src := readProto(t)
	for _, want := range []string{
		`syntax = "proto3";`,
		"package conduit.credential.v1;",
		`option go_package = "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/credential/v1;credentialv1";`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("credential.proto lacks %q", want)
		}
	}
}

// TestCredentialProtoServiceRPCs pins the service name and its two unary RPCs, and that there is no read or list RPC.
func TestCredentialProtoServiceRPCs(t *testing.T) {
	src := readProto(t)
	if !strings.Contains(src, "service CredentialService {") {
		t.Fatal("credential.proto lacks service CredentialService")
	}
	for _, rpc := range []string{"PutCredential", "RemoveCredential"} {
		want := "rpc " + rpc + "(" + rpc + "Request) returns (" + rpc + "Response)"
		if !strings.Contains(src, want) {
			t.Errorf("credential.proto lacks %q", want)
		}
	}
	if got := strings.Count(src, "\n  rpc "); got != 2 {
		t.Errorf("credential.proto declares %d RPCs, expected exactly 2 (no read or list RPC)", got)
	}
	if strings.Contains(src, "stream ") && regexp.MustCompile(`(?m)^\s*rpc .*stream `).MatchString(src) {
		t.Error("credential.proto declares a streaming RPC; the contract is unary only")
	}
}

// TestCredentialProtoFieldNumbers pins the field numbers of the messages clients send and read, which are wire-permanent.
func TestCredentialProtoFieldNumbers(t *testing.T) {
	src := readProto(t)
	for msg, wants := range map[string][]string{
		"PutCredentialRequest": {
			"string namespace = 1;", "string origin = 2;", "string header_name = 3;",
			"string value_prefix = 4;", "string secret = 5 [debug_redact = true];",
		},
		"PutCredentialResponse":   {"string namespace = 1;", "string origin = 2;", "string header_name = 3;"},
		"RemoveCredentialRequest": {"string namespace = 1;"},
	} {
		body := messageBody(t, src, msg)
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("message %s lacks field %q", msg, want)
			}
		}
	}
}

// TestCredentialProtoResponsesCarryNoSecret pins that no response message has a field that could hold a secret, header value, ciphertext or key reference.
func TestCredentialProtoResponsesCarryNoSecret(t *testing.T) {
	src := readProto(t)
	forbidden := regexp.MustCompile(`(?mi)^\s*[A-Za-z.]+\s+\w*(secret|value|cipher|key)\w*\s*=`)
	for _, msg := range []string{"PutCredentialResponse", "RemoveCredentialResponse"} {
		if forbidden.MatchString(messageBody(t, src, msg)) {
			t.Errorf("%s has a field that could carry a secret, header value, ciphertext or key", msg)
		}
	}
}

// TestCredentialProtoRequestsCarryNoIdentity pins that no request message has an owner or token field: the operator identity comes only from the token.
func TestCredentialProtoRequestsCarryNoIdentity(t *testing.T) {
	src := readProto(t)
	for _, msg := range []string{"PutCredentialRequest", "RemoveCredentialRequest"} {
		body := messageBody(t, src, msg)
		if regexp.MustCompile(`(?mi)^\s*[A-Za-z.]+\s+\w*(owner|token|operator)\w*\s*=`).MatchString(body) {
			t.Errorf("%s has an identity field; identity must come from the token only", msg)
		}
	}
}
