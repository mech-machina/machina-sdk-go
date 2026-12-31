package permissionproto_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func readProto(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("permission.proto")
	if err != nil {
		t.Fatalf("read permission.proto: %v", err)
	}
	return string(b)
}

// messageBody returns the text between the braces of "message <name> {" up to the first closing brace at line start.
func messageBody(t *testing.T, src, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)message ` + name + ` \{(.*?)\n\}`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("permission.proto lacks message %s", name)
	}
	return m[1]
}

// TestPermissionProtoPackageAndGoPackage pins the proto package and the go_package option the generated code depends on.
func TestPermissionProtoPackageAndGoPackage(t *testing.T) {
	src := readProto(t)
	for _, want := range []string{
		`syntax = "proto3";`,
		"package conduit.permission.v1;",
		`option go_package = "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/permission/v1;permissionv1";`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("permission.proto lacks %q", want)
		}
	}
}

// TestPermissionProtoServiceRPCs pins the service name and its unary RPCs, each with its own request and response message.
func TestPermissionProtoServiceRPCs(t *testing.T) {
	src := readProto(t)
	if !strings.Contains(src, "service PermissionService {") {
		t.Fatal("permission.proto lacks service PermissionService")
	}
	for _, rpc := range []string{"GrantTools", "RevokeGrant", "ListGrants", "ListDecisions", "GetDecision", "GetToolUsage"} {
		want := "rpc " + rpc + "(" + rpc + "Request) returns (" + rpc + "Response)"
		if !strings.Contains(src, want) {
			t.Errorf("permission.proto lacks %q", want)
		}
	}
	if strings.Contains(src, "(stream ") || strings.Contains(src, "returns (stream ") {
		t.Error("permission.proto declares a streaming RPC; the contract is unary only")
	}
}

// TestPermissionProtoEnumNumbers pins the enum value names and numbers, which are wire-permanent.
func TestPermissionProtoEnumNumbers(t *testing.T) {
	src := readProto(t)
	for name, num := range map[string]string{
		"SUBJECT_KIND_UNSPECIFIED":           "0",
		"SUBJECT_KIND_RUN":                   "1",
		"SUBJECT_KIND_AGENT":                 "2",
		"DECISION_OUTCOME_UNSPECIFIED":       "0",
		"DECISION_OUTCOME_ALLOWED":           "1",
		"DECISION_OUTCOME_REFUSED":           "2",
		"DECISION_REASON_UNSPECIFIED":        "0",
		"DECISION_REASON_GRANTED_TO_RUN":     "1",
		"DECISION_REASON_GRANTED_TO_AGENT":   "2",
		"DECISION_REASON_NOT_GRANTED":        "3",
		"DECISION_REASON_RESERVED_NAMESPACE": "4",
		"DECISION_REASON_CHECK_FAILED":       "5",
	} {
		re := regexp.MustCompile(`(?m)^\s*` + name + `\s*=\s*` + num + `;`)
		if !re.MatchString(src) {
			t.Errorf("permission.proto lacks enum value %s = %s", name, num)
		}
	}
}

// TestPermissionProtoFieldNumbers pins the field numbers of the messages clients send and read.
func TestPermissionProtoFieldNumbers(t *testing.T) {
	src := readProto(t)
	for _, want := range []string{
		"SubjectKind kind = 1;",
		"string id = 2;",
		"string namespace = 1;",
		"string name = 2;",
		"Subject subject = 1;",
		"repeated ToolRef tools = 2;",
		"Grant grant = 1;",
		"uint32 page_size = 1;",
		"string page_token = 2;",
		"repeated Grant grants = 1;",
		"string next_page_token = 2;",
		"string run_id = 3;",
		"string agent_id = 2;",
		"ToolRef tool = 3;",
		"DecisionOutcome outcome = 4;",
		"DecisionReason reason = 5;",
		"google.protobuf.Timestamp decide_time = 6;",
		"repeated Decision decisions = 1;",
		"string call_id = 7;",
		"string arguments_sha256 = 8;",
		"string result_sha256 = 9;",
		"Usage usage = 10;",
		"int64 units = 1;",
		"int64 cost = 2;",
		"string call_id = 1;",
		"Decision decision = 1;",
		"string run_id = 1;",
		"ToolRef tool = 1;",
		"int64 calls = 2;",
		"int64 units = 3;",
		"int64 cost = 4;",
		"repeated ToolUsage usage = 1;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("permission.proto lacks field %q", want)
		}
	}
}

// TestPermissionProtoRequestsCarryNoIdentity pins that no request message has an owner field: the owner comes only from the token.
func TestPermissionProtoRequestsCarryNoIdentity(t *testing.T) {
	src := readProto(t)
	for _, msg := range []string{"GrantToolsRequest", "RevokeGrantRequest", "ListGrantsRequest", "ListDecisionsRequest", "GetDecisionRequest", "GetToolUsageRequest"} {
		body := messageBody(t, src, msg)
		if regexp.MustCompile(`(?mi)^\s*[A-Za-z.]+\s+\w*owner\w*\s*=`).MatchString(body) {
			t.Errorf("%s has an owner field; the owner must come from the token only", msg)
		}
	}
}
