package callv1_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	callv1 "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/call/v1"
)

// TestMessages_WireRoundTrip pins binary round-tripping and the JSON field names (PB-6).
func TestMessages_WireRoundTrip(t *testing.T) {
	req := &callv1.CallToolRequest{
		Tool:      &callv1.ToolRef{Namespace: "srv", Name: "a/b"},
		Arguments: `{"n":9007199254740993}`,
	}
	resp := &callv1.CallToolResponse{Text: "boom", IsError: true}
	cases := []struct {
		name  string
		in    proto.Message
		out   proto.Message
		names []string
	}{
		{"request", req, &callv1.CallToolRequest{}, []string{`"tool"`, `"namespace"`, `"name"`, `"arguments"`, `9007199254740993`}},
		{"response", resp, &callv1.CallToolResponse{}, []string{`"text"`, `"isError"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := proto.Marshal(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if err := proto.Unmarshal(b, tc.out); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(tc.in, tc.out) {
				t.Fatalf("round trip changed the message: %v != %v", tc.in, tc.out)
			}
			j, err := protojson.Marshal(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.names {
				if !strings.Contains(string(j), want) {
					t.Fatalf("json %s lacks %s", j, want)
				}
			}
		})
	}
}

// TestCallToolResponse_CallID pins call_id as response field 3 with the JSON name callId.
func TestCallToolResponse_CallID(t *testing.T) {
	in := &callv1.CallToolResponse{}
	if err := protojson.Unmarshal([]byte(`{"text":"ok","callId":"CALL1"}`), in); err != nil {
		t.Fatalf("callId is not a response field: %v", err)
	}
	field := in.ProtoReflect().Descriptor().Fields().ByName("call_id")
	if field == nil || field.Number() != 3 {
		t.Fatalf("call_id = %v, want field 3", field)
	}
	b, err := proto.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out := &callv1.CallToolResponse{}
	if err := proto.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	if got := out.ProtoReflect().Get(field).String(); got != "CALL1" {
		t.Fatalf("call_id after a round trip = %q", got)
	}
}

type echoService struct{}

func (echoService) CallTool(_ context.Context, req *connect.Request[callv1.CallToolRequest]) (*connect.Response[callv1.CallToolResponse], error) {
	text := req.Msg.GetTool().GetNamespace() + " " + req.Msg.GetTool().GetName() + " " + req.Msg.GetArguments()
	return connect.NewResponse(&callv1.CallToolResponse{Text: text, IsError: true}), nil
}

// TestCallService_ConnectRoundTrip pins the mount path, the procedure name, the client/handler pairing, discarded unknown JSON fields and the unimplemented handler.
func TestCallService_ConnectRoundTrip(t *testing.T) {
	path, h := callv1.NewCallServiceHandler(echoService{})
	if path != "/conduit.call.v1.CallService/" {
		t.Fatalf("mount path = %q", path)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	t.Run("client", func(t *testing.T) {
		client := callv1.NewCallServiceClient(srv.Client(), srv.URL)
		resp, err := client.CallTool(context.Background(), connect.NewRequest(&callv1.CallToolRequest{
			Tool: &callv1.ToolRef{Namespace: "srv", Name: "t"}, Arguments: "{}",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Msg.GetText() != "srv t {}" || !resp.Msg.GetIsError() {
			t.Fatalf("unexpected response %v", resp.Msg)
		}
	})

	t.Run("unknown json fields", func(t *testing.T) {
		body := `{"tool":{"namespace":"srv","name":"t"},"arguments":"{}","owner":"o","run":"r","agent":"a","runId":"r"}`
		res, err := srv.Client().Post(srv.URL+path+"CallTool", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		got, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || !strings.Contains(string(got), "srv t {}") {
			t.Fatalf("status %d body %s", res.StatusCode, got)
		}
	})

	t.Run("unimplemented", func(t *testing.T) {
		_, uh := callv1.NewCallServiceHandler(callv1.UnimplementedCallServiceHandler{})
		usrv := httptest.NewServer(uh)
		defer usrv.Close()
		client := callv1.NewCallServiceClient(usrv.Client(), usrv.URL)
		_, err := client.CallTool(context.Background(), connect.NewRequest(&callv1.CallToolRequest{}))
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Fatalf("code = %v", connect.CodeOf(err))
		}
	})
}
