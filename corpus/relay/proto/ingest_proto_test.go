package proto_test

import (
	"os"
	"regexp"
	"testing"
)

// TestIngestProto_ServiceShape pins the ten RPC names, the shared go_package and the absence of
// imports in ingest.proto.
func TestIngestProto_ServiceShape(t *testing.T) {
	b, err := os.ReadFile("corpus/relay/v1/ingest.proto")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	for _, rpc := range []string{
		"PutDocument", "PutDocuments", "DeleteDocuments", "GrantReadKey", "RevokeReadKey",
		"GetIngestStatus", "GetChainInfo", "ListDocuments", "CountDocuments",
		"GetDocument",
	} {
		re := regexp.MustCompile(`rpc ` + rpc + `\(` + rpc + `Request\) returns \(` + rpc + `Response\)`)
		if !re.MatchString(src) {
			t.Errorf("missing rpc %s with %sRequest/%sResponse", rpc, rpc, rpc)
		}
	}
	if n := len(regexp.MustCompile(`(?m)^\s*rpc `).FindAllString(src, -1)); n != 10 {
		t.Errorf("rpc count = %d, want 10", n)
	}
	if !regexp.MustCompile(`go_package = "github.com/mech-machina/machina-sdk-go/corpus/relay/gen/corpus/relay/v1;relayv1"`).MatchString(src) {
		t.Error("go_package differs from relay.proto's")
	}
	if regexp.MustCompile(`(?m)^import `).MatchString(src) {
		t.Error("ingest.proto must not import (PB-2: shares no message with relay.proto)")
	}
}
