package callproto_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func readProto(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("call.proto")
	if err != nil {
		t.Fatalf("read call.proto: %v", err)
	}
	return string(b)
}

// declarations returns the schema without its comment lines.
func declarations(t *testing.T) string {
	t.Helper()
	return regexp.MustCompile(`(?m)^\s*/{2}.*\n`).ReplaceAllString(readProto(t), "")
}

// TestCallProtoPackageAndGoPackage pins the proto package and the go_package option the generated code depends on.
func TestCallProtoPackageAndGoPackage(t *testing.T) {
	src := declarations(t)
	for _, want := range []string{
		`syntax = "proto3";`,
		"package conduit.call.v1;",
		`option go_package = "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/call/v1;callv1";`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("call.proto lacks %q", want)
		}
	}
	if regexp.MustCompile(`(?m)^import `).MatchString(src) {
		t.Error("call.proto imports another schema; the contract imports nothing")
	}
}

// TestCallProtoServiceRPC pins CallService and its one unary RPC, CallTool.
func TestCallProtoServiceRPC(t *testing.T) {
	src := declarations(t)
	if !strings.Contains(src, "service CallService {") {
		t.Fatal("call.proto lacks service CallService")
	}
	got := regexp.MustCompile(`(?m)^\s*rpc .*$`).FindAllString(src, -1)
	want := "rpc CallTool(CallToolRequest) returns (CallToolResponse) {}"
	if len(got) != 1 || strings.TrimSpace(got[0]) != want {
		t.Errorf("rpcs = %q, want only %q", got, want)
	}
}

// TestCallProtoMessageFields pins every message's field names, types and numbers, so no request can carry an owner, run or agent.
func TestCallProtoMessageFields(t *testing.T) {
	src := declarations(t)
	messages := regexp.MustCompile(`(?s)message (\w+) \{(.*?)\n\}`).FindAllStringSubmatch(src, -1)
	want := map[string][]string{
		"ToolRef":          {"string namespace = 1;", "string name = 2;"},
		"CallToolRequest":  {"ToolRef tool = 1;", "string arguments = 2;", "string idempotency_key = 3;"},
		"CallToolResponse": {"string text = 1;", "bool is_error = 2;", "string call_id = 3;", "string structured = 4;"},
	}
	if len(messages) != len(want) {
		t.Errorf("call.proto declares %d messages, want %d", len(messages), len(want))
	}
	for _, m := range messages {
		name := m[1]
		var fields []string
		for line := range strings.Lines(m[2]) {
			if line = strings.TrimSpace(line); line != "" {
				fields = append(fields, line)
			}
		}
		if !slices.Equal(fields, want[name]) {
			t.Errorf("message %s fields = %q, want %q", name, fields, want[name])
		}
	}
}
