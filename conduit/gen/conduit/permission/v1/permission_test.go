package permissionv1_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	permissionv1 "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/permission/v1"
)

// TestDecision_CallRecordFields pins Decision fields 7 to 10, the Usage message and that usage can be absent.
func TestDecision_CallRecordFields(t *testing.T) {
	in := &permissionv1.Decision{}
	body := `{"callId":"CALL1","argumentsSha256":"aa","resultSha256":"bb","usage":{"units":"1","cost":"2"}}`
	if err := protojson.Unmarshal([]byte(body), in); err != nil {
		t.Fatalf("the record fields are not on Decision: %v", err)
	}
	fields := in.ProtoReflect().Descriptor().Fields()
	for name, number := range map[protoreflect.Name]protoreflect.FieldNumber{
		"call_id": 7, "arguments_sha256": 8, "result_sha256": 9, "usage": 10,
	} {
		if f := fields.ByName(name); f == nil || f.Number() != number {
			t.Fatalf("%s = %v, want field %d", name, f, number)
		}
	}
	usage := fields.ByName("usage")
	for name, number := range map[protoreflect.Name]protoreflect.FieldNumber{"units": 1, "cost": 2} {
		f := usage.Message().Fields().ByName(name)
		if f == nil || f.Number() != number || f.Kind() != protoreflect.Int64Kind {
			t.Fatalf("Usage.%s = %v, want int64 field %d", name, f, number)
		}
	}
	b, err := proto.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out := &permissionv1.Decision{}
	if err := proto.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(in, out) {
		t.Fatalf("round trip changed the message: %v != %v", in, out)
	}
	if (&permissionv1.Decision{}).ProtoReflect().Has(usage) {
		t.Fatal("an unset usage reads as present")
	}
}

// TestEnums_Values pins the enum numbers and names the contract fixes (TYPE-4, PB-4).
func TestEnums_Values(t *testing.T) {
	cases := []struct {
		name     string
		got      int32
		expected int32
		str      string
		gotStr   string
	}{
		{"kind unspecified", int32(permissionv1.SubjectKind_SUBJECT_KIND_UNSPECIFIED), 0, "SUBJECT_KIND_UNSPECIFIED", permissionv1.SubjectKind_SUBJECT_KIND_UNSPECIFIED.String()},
		{"kind run", int32(permissionv1.SubjectKind_SUBJECT_KIND_RUN), 1, "SUBJECT_KIND_RUN", permissionv1.SubjectKind_SUBJECT_KIND_RUN.String()},
		{"kind agent", int32(permissionv1.SubjectKind_SUBJECT_KIND_AGENT), 2, "SUBJECT_KIND_AGENT", permissionv1.SubjectKind_SUBJECT_KIND_AGENT.String()},
		{"outcome unspecified", int32(permissionv1.DecisionOutcome_DECISION_OUTCOME_UNSPECIFIED), 0, "DECISION_OUTCOME_UNSPECIFIED", permissionv1.DecisionOutcome_DECISION_OUTCOME_UNSPECIFIED.String()},
		{"outcome allowed", int32(permissionv1.DecisionOutcome_DECISION_OUTCOME_ALLOWED), 1, "DECISION_OUTCOME_ALLOWED", permissionv1.DecisionOutcome_DECISION_OUTCOME_ALLOWED.String()},
		{"outcome refused", int32(permissionv1.DecisionOutcome_DECISION_OUTCOME_REFUSED), 2, "DECISION_OUTCOME_REFUSED", permissionv1.DecisionOutcome_DECISION_OUTCOME_REFUSED.String()},
		{"reason unspecified", int32(permissionv1.DecisionReason_DECISION_REASON_UNSPECIFIED), 0, "DECISION_REASON_UNSPECIFIED", permissionv1.DecisionReason_DECISION_REASON_UNSPECIFIED.String()},
		{"reason granted to run", int32(permissionv1.DecisionReason_DECISION_REASON_GRANTED_TO_RUN), 1, "DECISION_REASON_GRANTED_TO_RUN", permissionv1.DecisionReason_DECISION_REASON_GRANTED_TO_RUN.String()},
		{"reason granted to agent", int32(permissionv1.DecisionReason_DECISION_REASON_GRANTED_TO_AGENT), 2, "DECISION_REASON_GRANTED_TO_AGENT", permissionv1.DecisionReason_DECISION_REASON_GRANTED_TO_AGENT.String()},
		{"reason not granted", int32(permissionv1.DecisionReason_DECISION_REASON_NOT_GRANTED), 3, "DECISION_REASON_NOT_GRANTED", permissionv1.DecisionReason_DECISION_REASON_NOT_GRANTED.String()},
		{"reason reserved namespace", int32(permissionv1.DecisionReason_DECISION_REASON_RESERVED_NAMESPACE), 4, "DECISION_REASON_RESERVED_NAMESPACE", permissionv1.DecisionReason_DECISION_REASON_RESERVED_NAMESPACE.String()},
		{"reason check failed", int32(permissionv1.DecisionReason_DECISION_REASON_CHECK_FAILED), 5, "DECISION_REASON_CHECK_FAILED", permissionv1.DecisionReason_DECISION_REASON_CHECK_FAILED.String()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.expected {
				t.Fatalf("number = %d, expected %d", tc.got, tc.expected)
			}
			if tc.gotStr != tc.str {
				t.Fatalf("String() = %q, expected %q", tc.gotStr, tc.str)
			}
		})
	}
}

// TestMessages_WireRoundTrip pins binary round-tripping and the lowerCamelCase JSON names (PB-6).
func TestMessages_WireRoundTrip(t *testing.T) {
	t.Run("binary", func(t *testing.T) {
		in := &permissionv1.ListDecisionsResponse{
			Decisions: []*permissionv1.Decision{{
				RunId:      "run-1",
				AgentId:    "agent-1",
				Tool:       &permissionv1.ToolRef{Namespace: "srv", Name: "a/b"},
				Outcome:    permissionv1.DecisionOutcome_DECISION_OUTCOME_REFUSED,
				Reason:     permissionv1.DecisionReason_DECISION_REASON_NOT_GRANTED,
				DecideTime: timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)),
			}},
			NextPageToken: "next",
		}
		b, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		out := &permissionv1.ListDecisionsResponse{}
		if err := proto.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(in, out) {
			t.Fatalf("round trip changed the message: %v != %v", in, out)
		}
	})
	t.Run("json names", func(t *testing.T) {
		grant := &permissionv1.GrantToolsRequest{
			Subject: &permissionv1.Subject{Kind: permissionv1.SubjectKind_SUBJECT_KIND_AGENT, Id: "x"},
			Tools:   []*permissionv1.ToolRef{{Namespace: "srv", Name: "t"}},
		}
		dec := &permissionv1.Decision{
			RunId: "r", AgentId: "a", DecideTime: timestamppb.New(time.Unix(0, 0).UTC()),
			Outcome: permissionv1.DecisionOutcome_DECISION_OUTCOME_ALLOWED,
			Reason:  permissionv1.DecisionReason_DECISION_REASON_GRANTED_TO_RUN,
		}
		list := &permissionv1.ListDecisionsRequest{PageSize: 5, PageToken: "p", RunId: "r"}
		page := &permissionv1.ListGrantsResponse{
			Grants:        []*permissionv1.Grant{{Subject: grant.GetSubject(), Tools: grant.GetTools()}},
			NextPageToken: "x",
		}
		cases := []struct {
			name string
			msg  proto.Message
			want []string
		}{
			{"grant request", grant, []string{`"subject"`, `"SUBJECT_KIND_AGENT"`, `"tools"`, `"namespace"`}},
			{"decision", dec, []string{`"runId"`, `"agentId"`, `"decideTime"`, `"DECISION_OUTCOME_ALLOWED"`, `"DECISION_REASON_GRANTED_TO_RUN"`}},
			{"list decisions request", list, []string{`"pageSize"`, `"pageToken"`, `"runId"`}},
			{"list grants response", page, []string{`"grants"`, `"nextPageToken"`}},
		}
		for _, tc := range cases {
			b, err := protojson.Marshal(tc.msg)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(b), want) {
					t.Fatalf("%s: json %s lacks %s", tc.name, b, want)
				}
			}
		}
	})
}

type fakeService struct {
	permissionv1.UnimplementedPermissionServiceHandler
}

func (fakeService) GrantTools(_ context.Context, req *connect.Request[permissionv1.GrantToolsRequest]) (*connect.Response[permissionv1.GrantToolsResponse], error) {
	return connect.NewResponse(&permissionv1.GrantToolsResponse{Grant: &permissionv1.Grant{
		Subject: req.Msg.GetSubject(), Tools: req.Msg.GetTools(),
	}}), nil
}

// TestPermissionService_ConnectRoundTrip pins the mount path, the four procedure names, the client/handler pairing and that unset RPCs answer Unimplemented.
func TestPermissionService_ConnectRoundTrip(t *testing.T) {
	path, h := permissionv1.NewPermissionServiceHandler(fakeService{})
	if path != "/conduit.permission.v1.PermissionService/" {
		t.Fatalf("mount path = %q", path)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	client := permissionv1.NewPermissionServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()

	resp, err := client.GrantTools(ctx, connect.NewRequest(&permissionv1.GrantToolsRequest{
		Subject: &permissionv1.Subject{Kind: permissionv1.SubjectKind_SUBJECT_KIND_RUN, Id: "r1"},
		Tools:   []*permissionv1.ToolRef{{Namespace: "srv", Name: "t"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Msg.GetGrant().GetSubject().GetId() != "r1" || len(resp.Msg.GetGrant().GetTools()) != 1 {
		t.Fatalf("unexpected grant %v", resp.Msg.GetGrant())
	}
	if _, err := client.RevokeGrant(ctx, connect.NewRequest(&permissionv1.RevokeGrantRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("RevokeGrant code = %v", connect.CodeOf(err))
	}
	if _, err := client.ListGrants(ctx, connect.NewRequest(&permissionv1.ListGrantsRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("ListGrants code = %v", connect.CodeOf(err))
	}
	if _, err := client.ListDecisions(ctx, connect.NewRequest(&permissionv1.ListDecisionsRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("ListDecisions code = %v", connect.CodeOf(err))
	}
}
