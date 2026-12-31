package registryv1_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	registryv1 "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/registry/v1"
)

// TestToolClass_Values pins the enum numbers and names the contract fixes (TYPE-4, PB-4).
func TestToolClass_Values(t *testing.T) {
	cases := []struct {
		name     string
		class    registryv1.ToolClass
		expected int32
	}{
		{"unspecified", registryv1.ToolClass_TOOL_CLASS_UNSPECIFIED, 0},
		{"idempotent", registryv1.ToolClass_TOOL_CLASS_IDEMPOTENT, 1},
		{"keyed", registryv1.ToolClass_TOOL_CLASS_KEYED, 2},
		{"unsafe", registryv1.ToolClass_TOOL_CLASS_UNSAFE, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if int32(tc.class) != tc.expected {
				t.Fatalf("number = %d, expected %d", int32(tc.class), tc.expected)
			}
		})
	}
	if got := registryv1.ToolClass_TOOL_CLASS_UNSAFE.String(); got != "TOOL_CLASS_UNSAFE" {
		t.Fatalf("String() = %q", got)
	}
}

// TestMessages_WireRoundTrip pins binary round-tripping and the lowerCamelCase JSON names (PB-6).
func TestMessages_WireRoundTrip(t *testing.T) {
	t.Run("binary", func(t *testing.T) {
		in := &registryv1.DiscoverServerResponse{
			Tools: []*registryv1.Tool{{
				Namespace: "srv", Name: "a/b", Description: "d",
				InputSchema: `{"type":"object"}`, Class: registryv1.ToolClass_TOOL_CLASS_KEYED,
			}},
			RemovedCount: 2,
		}
		b, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		out := &registryv1.DiscoverServerResponse{}
		if err := proto.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(in, out) {
			t.Fatalf("round trip changed the message: %v != %v", in, out)
		}
	})
	t.Run("json names", func(t *testing.T) {
		in := &registryv1.DiscoverServerRequest{
			ServerName:      "srv",
			Address:         "http://127.0.0.1:1/mcp",
			DeclaredClasses: map[string]registryv1.ToolClass{"t": registryv1.ToolClass_TOOL_CLASS_IDEMPOTENT},
		}
		b, err := protojson.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"serverName"`, `"declaredClasses"`, `"TOOL_CLASS_IDEMPOTENT"`} {
			if !strings.Contains(string(b), want) {
				t.Fatalf("json %s lacks %s", b, want)
			}
		}
		page := &registryv1.ListToolsResponse{NextPageToken: "x"}
		b, err = protojson.Marshal(page)
		if err != nil || !strings.Contains(string(b), `"nextPageToken"`) {
			t.Fatalf("json %s err %v", b, err)
		}
		req := &registryv1.ListToolsRequest{PageSize: 5, PageToken: "p"}
		b, err = protojson.Marshal(req)
		if err != nil || !strings.Contains(string(b), `"pageSize"`) || !strings.Contains(string(b), `"pageToken"`) {
			t.Fatalf("json %s err %v", b, err)
		}
	})
}

type fakeService struct {
	registryv1.UnimplementedRegistryServiceHandler
}

func (fakeService) RegisterTool(_ context.Context, req *connect.Request[registryv1.RegisterToolRequest]) (*connect.Response[registryv1.RegisterToolResponse], error) {
	return connect.NewResponse(&registryv1.RegisterToolResponse{Tool: &registryv1.Tool{
		Namespace: "_registered", Name: req.Msg.GetName(), Class: registryv1.ToolClass_TOOL_CLASS_UNSAFE,
	}}), nil
}

// TestDiscoverServerRequest_ConnectFieldsRoundTrip pins the enum numbers and the binary and protojson round trip of the Connect registration fields and the skipped methods.
func TestDiscoverServerRequest_ConnectFieldsRoundTrip(t *testing.T) {
	if registryv1.ServerProtocol_SERVER_PROTOCOL_UNSPECIFIED != 0 || registryv1.ServerProtocol_SERVER_PROTOCOL_MCP != 1 ||
		registryv1.ServerProtocol_SERVER_PROTOCOL_CONNECT != 2 {
		t.Fatal("ServerProtocol numbers changed")
	}
	in := &registryv1.DiscoverServerRequest{
		ServerName: "echo", Address: "http://records.example/rpc",
		Protocol:      registryv1.ServerProtocol_SERVER_PROTOCOL_CONNECT,
		DescriptorSet: []byte{1, 2, 3}, Services: []string{"echo.v1.Echo"}, Audience: "records",
	}
	b, err := proto.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out := &registryv1.DiscoverServerRequest{}
	if err := proto.Unmarshal(b, out); err != nil || !proto.Equal(in, out) {
		t.Fatalf("round trip = %v, %v; want %v", out, err, in)
	}
	js, err := protojson.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"protocol":"SERVER_PROTOCOL_CONNECT"`, `"descriptorSet"`, `"services"`, `"audience"`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("json %s lacks %s", js, want)
		}
	}
	resp := &registryv1.DiscoverServerResponse{SkippedMethods: []string{"echo.v1.Echo.Watch"}}
	rb, err := proto.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	back := &registryv1.DiscoverServerResponse{}
	if err := proto.Unmarshal(rb, back); err != nil || !proto.Equal(resp, back) {
		t.Fatalf("response round trip = %v, %v", back, err)
	}
}

// TestRegistryService_ConnectRoundTrip pins the mount path, the client/handler pairing and that unset RPCs answer Unimplemented.
func TestRegistryService_ConnectRoundTrip(t *testing.T) {
	path, h := registryv1.NewRegistryServiceHandler(fakeService{})
	if path != "/conduit.registry.v1.RegistryService/" {
		t.Fatalf("mount path = %q", path)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	client := registryv1.NewRegistryServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()

	resp, err := client.RegisterTool(ctx, connect.NewRequest(&registryv1.RegisterToolRequest{Name: "n"}))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Msg.GetTool().GetName() != "n" || resp.Msg.GetTool().GetNamespace() != "_registered" {
		t.Fatalf("unexpected tool %v", resp.Msg.GetTool())
	}
	if _, err := client.DiscoverServer(ctx, connect.NewRequest(&registryv1.DiscoverServerRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("DiscoverServer code = %v", connect.CodeOf(err))
	}
	if _, err := client.ListTools(ctx, connect.NewRequest(&registryv1.ListToolsRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("ListTools code = %v", connect.CodeOf(err))
	}
}
