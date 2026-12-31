package credentialv1_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	credentialv1 "github.com/mech-machina/machina-sdk-go/conduit/gen/conduit/credential/v1"
)

// TestMessages_WireRoundTrip pins binary round-tripping and the lowerCamelCase JSON names (PB-6).
func TestMessages_WireRoundTrip(t *testing.T) {
	t.Run("binary", func(t *testing.T) {
		in := &credentialv1.PutCredentialRequest{
			Namespace: "srv", Origin: "https://example.test", HeaderName: "Authorization",
			ValuePrefix: "Bearer ", Secret: "0123456789abcdef",
		}
		b, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		out := &credentialv1.PutCredentialRequest{}
		if err := proto.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(in, out) {
			t.Fatalf("round trip changed the message: %v != %v", in, out)
		}
	})
	t.Run("json names", func(t *testing.T) {
		req := &credentialv1.PutCredentialRequest{Namespace: "n", Origin: "o", HeaderName: "h", ValuePrefix: "p", Secret: "s"}
		resp := &credentialv1.PutCredentialResponse{Namespace: "n", Origin: "o", HeaderName: "h"}
		cases := []struct {
			name string
			msg  proto.Message
			want []string
		}{
			{"put request", req, []string{`"namespace"`, `"origin"`, `"headerName"`, `"valuePrefix"`, `"secret"`}},
			{"put response", resp, []string{`"namespace"`, `"origin"`, `"headerName"`}},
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
	credentialv1.UnimplementedCredentialServiceHandler
}

func (fakeService) PutCredential(_ context.Context, req *connect.Request[credentialv1.PutCredentialRequest]) (*connect.Response[credentialv1.PutCredentialResponse], error) {
	return connect.NewResponse(&credentialv1.PutCredentialResponse{
		Namespace: req.Msg.GetNamespace(), Origin: req.Msg.GetOrigin(), HeaderName: req.Msg.GetHeaderName(),
	}), nil
}

// TestCredentialService_ConnectRoundTrip pins the mount path, the two procedure names, the client and handler pairing, and that an unset RPC answers Unimplemented.
func TestCredentialService_ConnectRoundTrip(t *testing.T) {
	path, h := credentialv1.NewCredentialServiceHandler(fakeService{})
	if path != "/conduit.credential.v1.CredentialService/" {
		t.Fatalf("mount path = %q", path)
	}
	if credentialv1.CredentialServicePutCredentialProcedure != "/conduit.credential.v1.CredentialService/PutCredential" {
		t.Fatalf("put procedure = %q", credentialv1.CredentialServicePutCredentialProcedure)
	}
	if credentialv1.CredentialServiceRemoveCredentialProcedure != "/conduit.credential.v1.CredentialService/RemoveCredential" {
		t.Fatalf("remove procedure = %q", credentialv1.CredentialServiceRemoveCredentialProcedure)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	client := credentialv1.NewCredentialServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()

	resp, err := client.PutCredential(ctx, connect.NewRequest(&credentialv1.PutCredentialRequest{
		Namespace: "srv", Origin: "https://example.test", HeaderName: "X-Api-Key", Secret: "0123456789abcdef",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Msg.GetNamespace() != "srv" || resp.Msg.GetHeaderName() != "X-Api-Key" {
		t.Fatalf("unexpected response %v", resp.Msg)
	}
	if _, err := client.RemoveCredential(ctx, connect.NewRequest(&credentialv1.RemoveCredentialRequest{Namespace: "srv"})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("RemoveCredential code = %v", connect.CodeOf(err))
	}
}

// TestPutCredentialRequest_StringHidesTheSecret pins debug_redact on the secret field: no text form of a
// request carries it.
func TestPutCredentialRequest_StringHidesTheSecret(t *testing.T) {
	const secret = "s3cr3t-value-0123456789"
	req := &credentialv1.PutCredentialRequest{
		Namespace: "srv", Origin: "https://example.test", HeaderName: "Authorization",
		ValuePrefix: "Bearer ", Secret: secret,
	}
	for name, got := range map[string]string{
		"String": req.String(),
		"%v":     fmt.Sprintf("%v", req),
		"%+v":    fmt.Sprintf("%+v", req),
		"Sprint": fmt.Sprint(req),
	} {
		if strings.Contains(got, secret) {
			t.Errorf("%s of a PutCredentialRequest contains the secret: %q", name, got)
		}
	}
}
