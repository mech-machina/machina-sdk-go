package registryproto_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func readProto(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("registry.proto")
	if err != nil {
		t.Fatalf("read registry.proto: %v", err)
	}
	return string(b)
}

// TestRegistryProtoPackageAndGoPackage pins the proto package and the go_package option the generated code depends on.
func TestRegistryProtoPackageAndGoPackage(t *testing.T) {
	src := readProto(t)
	for _, want := range []string{
		`syntax = "proto3";`,
		"package conduit.registry.v1;",
		`option go_package = "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/registry/v1;registryv1";`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("registry.proto lacks %q", want)
		}
	}
}

// TestRegistryProtoServiceRPCs pins the service name and its three unary RPCs, each with its own request and response message.
func TestRegistryProtoServiceRPCs(t *testing.T) {
	src := readProto(t)
	if !strings.Contains(src, "service RegistryService {") {
		t.Fatal("registry.proto lacks service RegistryService")
	}
	for _, rpc := range []string{"RegisterTool", "DiscoverServer", "SetToolClass", "ListTools"} {
		want := "rpc " + rpc + "(" + rpc + "Request) returns (" + rpc + "Response)"
		if !strings.Contains(src, want) {
			t.Errorf("registry.proto lacks %q", want)
		}
	}
}

// TestRegistryProtoToolClassNumbers pins the ToolClass enum names and numbers, which are wire-permanent.
func TestRegistryProtoToolClassNumbers(t *testing.T) {
	src := readProto(t)
	for name, num := range map[string]string{
		"TOOL_CLASS_UNSPECIFIED": "0",
		"TOOL_CLASS_IDEMPOTENT":  "1",
		"TOOL_CLASS_KEYED":       "2",
		"TOOL_CLASS_UNSAFE":      "3",
	} {
		re := regexp.MustCompile(`(?m)^\s*` + name + `\s*=\s*` + num + `;`)
		if !re.MatchString(src) {
			t.Errorf("registry.proto lacks enum value %s = %s", name, num)
		}
	}
}

// TestRegistryProtoFieldNumbers pins the field numbers of the messages clients send and read.
func TestRegistryProtoFieldNumbers(t *testing.T) {
	src := readProto(t)
	for _, want := range []string{
		"string namespace = 1;",
		"string name = 2;",
		"string input_schema = 4;",
		"ToolClass class = 5;",
		"string output_schema = 6;",
		"string output_schema = 5;",
		"string server_name = 1;",
		"string address = 2;",
		"map<string, ToolClass> declared_classes = 3;",
		"uint32 removed_count = 2;",
		"string tool_name = 2;",
		"ToolClass class = 3;",
		"uint32 page_size = 1;",
		"string page_token = 2;",
		"string next_page_token = 2;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("registry.proto lacks field %q", want)
		}
	}
}

// TestRegistryProtoConnectFields pins the numbers of the Connect registration fields, the skipped methods and the ServerProtocol enum, which are wire-permanent.
func TestRegistryProtoConnectFields(t *testing.T) {
	src := readProto(t)
	for _, want := range []string{
		"ServerProtocol protocol = 4;",
		"bytes descriptor_set = 5;",
		"repeated string services = 6;",
		"string audience = 7;",
		"repeated string skipped_methods = 3;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("registry.proto lacks field %q", want)
		}
	}
	for name, num := range map[string]string{
		"SERVER_PROTOCOL_UNSPECIFIED": "0",
		"SERVER_PROTOCOL_MCP":         "1",
		"SERVER_PROTOCOL_CONNECT":     "2",
	} {
		re := regexp.MustCompile(`(?m)^\s*` + name + `\s*=\s*` + num + `;`)
		if !re.MatchString(src) {
			t.Errorf("registry.proto lacks enum value %s = %s", name, num)
		}
	}
}
