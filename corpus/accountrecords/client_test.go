package accountrecords_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mech-machina/machina-sdk-go/corpus/accountrecords"
	accountrecordsv1 "github.com/mech-machina/machina-sdk-go/corpus/accountrecords/gen/corpus/accountrecords/v1"
)

type fakeService struct {
	accountrecordsv1.UnimplementedRecordsServiceHandler
	calls    atomic.Int32
	auth     atomic.Value // string
	multi    atomic.Value // []string
	pageReqs []string     // page tokens seen by List
	failList bool
	last     proto.Message // request seen by the run, lease and collection methods
	err      error         // returned by those methods, and by Put and List, when set
	version  uint64        // version reported by Put and List
	orders   []accountrecordsv1.ListOrder
}

func answer[Req, Res any](f *fakeService, req *connect.Request[Req], res *Res) (*connect.Response[Res], error) {
	f.calls.Add(1)
	f.last, _ = any(req.Msg).(proto.Message)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(res), nil
}

func (f *fakeService) DeleteCollection(_ context.Context, req *connect.Request[accountrecordsv1.DeleteCollectionRequest]) (*connect.Response[accountrecordsv1.DeleteCollectionResponse], error) {
	return answer(f, req, &accountrecordsv1.DeleteCollectionResponse{Height: 21})
}

func (f *fakeService) ClaimRun(_ context.Context, req *connect.Request[accountrecordsv1.ClaimRunRequest]) (*connect.Response[accountrecordsv1.ClaimRunResponse], error) {
	return answer(f, req, &accountrecordsv1.ClaimRunResponse{Epoch: 2, Step: 4, Height: 22})
}

func (f *fakeService) CheckpointRun(_ context.Context, req *connect.Request[accountrecordsv1.CheckpointRunRequest]) (*connect.Response[accountrecordsv1.CheckpointRunResponse], error) {
	return answer(f, req, &accountrecordsv1.CheckpointRunResponse{Height: 23})
}

func (f *fakeService) CloseRun(_ context.Context, req *connect.Request[accountrecordsv1.CloseRunRequest]) (*connect.Response[accountrecordsv1.CloseRunResponse], error) {
	return answer(f, req, &accountrecordsv1.CloseRunResponse{Height: 24})
}

func (f *fakeService) GetRun(_ context.Context, req *connect.Request[accountrecordsv1.GetRunRequest]) (*connect.Response[accountrecordsv1.GetRunResponse], error) {
	return answer(f, req, &accountrecordsv1.GetRunResponse{Epoch: 2, Step: 4, Closed: true, PayloadSha256: []byte{1}, Payload: []byte("p")})
}

func (f *fakeService) AcquireLease(_ context.Context, req *connect.Request[accountrecordsv1.AcquireLeaseRequest]) (*connect.Response[accountrecordsv1.AcquireLeaseResponse], error) {
	return answer(f, req, &accountrecordsv1.AcquireLeaseResponse{ExpiresAt: &timestamppb.Timestamp{Seconds: 5}, Height: 25})
}

func (f *fakeService) RenewLease(_ context.Context, req *connect.Request[accountrecordsv1.RenewLeaseRequest]) (*connect.Response[accountrecordsv1.RenewLeaseResponse], error) {
	return answer(f, req, &accountrecordsv1.RenewLeaseResponse{ExpiresAt: &timestamppb.Timestamp{Seconds: 6}, Height: 26})
}

func (f *fakeService) ReleaseLease(_ context.Context, req *connect.Request[accountrecordsv1.ReleaseLeaseRequest]) (*connect.Response[accountrecordsv1.ReleaseLeaseResponse], error) {
	return answer(f, req, &accountrecordsv1.ReleaseLeaseResponse{Height: 27})
}

func (f *fakeService) GetLease(_ context.Context, req *connect.Request[accountrecordsv1.GetLeaseRequest]) (*connect.Response[accountrecordsv1.GetLeaseResponse], error) {
	return answer(f, req, &accountrecordsv1.GetLeaseResponse{Holder: "h", Held: true, ChainTime: &timestamppb.Timestamp{Seconds: 7}})
}

func (f *fakeService) Put(_ context.Context, req *connect.Request[accountrecordsv1.PutRequest]) (*connect.Response[accountrecordsv1.PutResponse], error) {
	f.calls.Add(1)
	f.auth.Store(req.Header().Get("Authorization"))
	f.multi.Store(req.Header().Values("X-Multi"))
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&accountrecordsv1.PutResponse{Height: 3, Replayed: req.Msg.GetIdempotencyKey() == "again", Version: f.version}), nil
}

func (f *fakeService) Get(_ context.Context, req *connect.Request[accountrecordsv1.GetRequest]) (*connect.Response[accountrecordsv1.GetResponse], error) {
	f.calls.Add(1)
	return connect.NewResponse(&accountrecordsv1.GetResponse{Value: []byte(req.Msg.GetKey()), Height: 9}), nil
}

func (f *fakeService) DeleteAccount(context.Context, *connect.Request[accountrecordsv1.DeleteAccountRequest]) (*connect.Response[accountrecordsv1.DeleteAccountResponse], error) {
	f.calls.Add(1)
	return connect.NewResponse(&accountrecordsv1.DeleteAccountResponse{Height: 11}), nil
}

func (f *fakeService) List(_ context.Context, req *connect.Request[accountrecordsv1.ListRequest]) (*connect.Response[accountrecordsv1.ListResponse], error) {
	f.calls.Add(1)
	f.pageReqs = append(f.pageReqs, req.Msg.GetPageToken())
	f.orders = append(f.orders, req.Msg.GetOrder())
	if f.failList {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("down"))
	}
	if f.err != nil {
		return nil, f.err
	}
	switch req.Msg.GetPageToken() {
	case "":
		return connect.NewResponse(&accountrecordsv1.ListResponse{
			Records:       []*accountrecordsv1.Record{{Key: "a", Version: f.version}, {Key: "b", Version: f.version}},
			NextPageToken: "t1",
		}), nil
	default:
		return connect.NewResponse(&accountrecordsv1.ListResponse{Records: []*accountrecordsv1.Record{{Key: "c", Version: f.version}}}), nil
	}
}

func newClient(t *testing.T, svc *fakeService, opts ...accountrecords.Option) *accountrecords.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(accountrecordsv1.NewRecordsServiceHandler(svc))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return accountrecords.New(srv.URL, opts...)
}

// TestClientUnaryCalls pins that Put, Get and DeleteAccount return the response message unwrapped.
func TestClientUnaryCalls(t *testing.T) {
	c := newClient(t, &fakeService{})
	ctx := context.Background()
	put, err := c.Put(ctx, &accountrecordsv1.PutRequest{Collection: "c", Key: "k", Value: []byte("v"), IdempotencyKey: "again"})
	if err != nil || put.GetHeight() != 3 || !put.GetReplayed() {
		t.Fatalf("put = %v, %v", put, err)
	}
	get, err := c.Get(ctx, &accountrecordsv1.GetRequest{Collection: "c", Key: "k"})
	if err != nil || string(get.GetValue()) != "k" || get.GetHeight() != 9 {
		t.Fatalf("get = %v, %v", get, err)
	}
	del, err := c.DeleteAccount(ctx)
	if err != nil || del.GetHeight() != 11 {
		t.Fatalf("delete = %v, %v", del, err)
	}
}

// TestClientRunLeaseAndCollectionCalls pins that each method sends its request unchanged, returns
// the response message unwrapped, and returns a nil response with the server's refusal.
func TestClientRunLeaseAndCollectionCalls(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		req  proto.Message
		want proto.Message
		call func(*accountrecords.Client) (proto.Message, error)
	}{
		method("delete collection", &accountrecordsv1.DeleteCollectionRequest{Collection: "c"},
			&accountrecordsv1.DeleteCollectionResponse{Height: 21},
			func(c *accountrecords.Client, r *accountrecordsv1.DeleteCollectionRequest) (*accountrecordsv1.DeleteCollectionResponse, error) {
				return c.DeleteCollection(ctx, r)
			}),
		method("claim run", &accountrecordsv1.ClaimRunRequest{RunId: "r", ExpectedEpoch: 1},
			&accountrecordsv1.ClaimRunResponse{Epoch: 2, Step: 4, Height: 22},
			func(c *accountrecords.Client, r *accountrecordsv1.ClaimRunRequest) (*accountrecordsv1.ClaimRunResponse, error) {
				return c.ClaimRun(ctx, r)
			}),
		method("checkpoint run", &accountrecordsv1.CheckpointRunRequest{RunId: "r", Epoch: 2, Step: 5, Payload: []byte("p")},
			&accountrecordsv1.CheckpointRunResponse{Height: 23},
			func(c *accountrecords.Client, r *accountrecordsv1.CheckpointRunRequest) (*accountrecordsv1.CheckpointRunResponse, error) {
				return c.CheckpointRun(ctx, r)
			}),
		method("close run", &accountrecordsv1.CloseRunRequest{RunId: "r", Epoch: 2},
			&accountrecordsv1.CloseRunResponse{Height: 24},
			func(c *accountrecords.Client, r *accountrecordsv1.CloseRunRequest) (*accountrecordsv1.CloseRunResponse, error) {
				return c.CloseRun(ctx, r)
			}),
		method("get run", &accountrecordsv1.GetRunRequest{RunId: "r", IncludePayload: true},
			&accountrecordsv1.GetRunResponse{Epoch: 2, Step: 4, Closed: true, PayloadSha256: []byte{1}, Payload: []byte("p")},
			func(c *accountrecords.Client, r *accountrecordsv1.GetRunRequest) (*accountrecordsv1.GetRunResponse, error) {
				return c.GetRun(ctx, r)
			}),
		method("acquire lease", &accountrecordsv1.AcquireLeaseRequest{Name: "n", Holder: "h", TtlMs: 1000},
			&accountrecordsv1.AcquireLeaseResponse{ExpiresAt: &timestamppb.Timestamp{Seconds: 5}, Height: 25},
			func(c *accountrecords.Client, r *accountrecordsv1.AcquireLeaseRequest) (*accountrecordsv1.AcquireLeaseResponse, error) {
				return c.AcquireLease(ctx, r)
			}),
		method("renew lease", &accountrecordsv1.RenewLeaseRequest{Name: "n", Holder: "h", TtlMs: 2000},
			&accountrecordsv1.RenewLeaseResponse{ExpiresAt: &timestamppb.Timestamp{Seconds: 6}, Height: 26},
			func(c *accountrecords.Client, r *accountrecordsv1.RenewLeaseRequest) (*accountrecordsv1.RenewLeaseResponse, error) {
				return c.RenewLease(ctx, r)
			}),
		method("release lease", &accountrecordsv1.ReleaseLeaseRequest{Name: "n", Holder: "h"},
			&accountrecordsv1.ReleaseLeaseResponse{Height: 27},
			func(c *accountrecords.Client, r *accountrecordsv1.ReleaseLeaseRequest) (*accountrecordsv1.ReleaseLeaseResponse, error) {
				return c.ReleaseLease(ctx, r)
			}),
		method("get lease", &accountrecordsv1.GetLeaseRequest{Name: "n"},
			&accountrecordsv1.GetLeaseResponse{Holder: "h", Held: true, ChainTime: &timestamppb.Timestamp{Seconds: 7}},
			func(c *accountrecords.Client, r *accountrecordsv1.GetLeaseRequest) (*accountrecordsv1.GetLeaseResponse, error) {
				return c.GetLease(ctx, r)
			}),
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeService{}
			c := newClient(t, svc)
			got, err := tc.call(c)
			if err != nil || !proto.Equal(got, tc.want) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
			if !proto.Equal(svc.last, tc.req) {
				t.Fatalf("server saw %v, want %v", svc.last, tc.req)
			}
			svc.err = connect.NewError(connect.CodeAborted, errors.New("refused"))
			got, err = tc.call(c)
			if connect.CodeOf(err) != connect.CodeAborted || got.ProtoReflect().IsValid() {
				t.Fatalf("got %v, %v; want a nil response and aborted", got, err)
			}
		})
	}
}

type methodCase = struct {
	name string
	req  proto.Message
	want proto.Message
	call func(*accountrecords.Client) (proto.Message, error)
}

func method[Req, Res proto.Message](name string, req Req, want Res, call func(*accountrecords.Client, Req) (Res, error)) methodCase {
	return methodCase{name, req, want, func(c *accountrecords.Client) (proto.Message, error) { return call(c, req) }}
}

// TestClientNoVersion pins that a node that ignores expected_version or order is reported as
// ErrNoVersion, and that calls using neither field accept version 0.
func TestClientNoVersion(t *testing.T) {
	ctx := context.Background()
	puts := []struct {
		name     string
		expected *uint64
		version  uint64
		wantErr  error
	}{
		{"no condition, old node", nil, 0, nil},
		{"expect absent, old node", new(uint64), 0, accountrecords.ErrNoVersion},
		{"expect version, old node", proto.Uint64(3), 0, accountrecords.ErrNoVersion},
		{"expect version, new node", proto.Uint64(3), 4, nil},
	}
	for _, tc := range puts {
		t.Run("put "+tc.name, func(t *testing.T) {
			c := newClient(t, &fakeService{version: tc.version})
			res, err := c.Put(ctx, &accountrecordsv1.PutRequest{ExpectedVersion: tc.expected})
			if !errors.Is(err, tc.wantErr) || (res == nil) != (tc.wantErr != nil) {
				t.Fatalf("put = %v, %v; want error %v", res, err, tc.wantErr)
			}
		})
	}
	lists := []struct {
		name    string
		order   accountrecordsv1.ListOrder
		version uint64
		wantErr error
	}{
		{"unspecified order, old node", accountrecordsv1.ListOrder_LIST_ORDER_UNSPECIFIED, 0, nil},
		{"key order, old node", accountrecordsv1.ListOrder_LIST_ORDER_KEY, 0, nil},
		{"commit order, old node", accountrecordsv1.ListOrder_LIST_ORDER_COMMIT, 0, accountrecords.ErrNoVersion},
		{"commit order, new node", accountrecordsv1.ListOrder_LIST_ORDER_COMMIT, 1, nil},
	}
	for _, tc := range lists {
		t.Run("list "+tc.name, func(t *testing.T) {
			c := newClient(t, &fakeService{version: tc.version})
			res, err := c.List(ctx, &accountrecordsv1.ListRequest{Order: tc.order})
			if !errors.Is(err, tc.wantErr) || (res == nil) != (tc.wantErr != nil) {
				t.Fatalf("list = %v, %v; want error %v", res, err, tc.wantErr)
			}
		})
	}
}

// TestClientAllCommitOrder pins that All sends the request's order with every page.
func TestClientAllCommitOrder(t *testing.T) {
	svc := &fakeService{version: 1}
	c := newClient(t, svc)
	n := 0
	for _, err := range c.All(context.Background(), &accountrecordsv1.ListRequest{Order: accountrecordsv1.ListOrder_LIST_ORDER_COMMIT}) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	want := []accountrecordsv1.ListOrder{accountrecordsv1.ListOrder_LIST_ORDER_COMMIT, accountrecordsv1.ListOrder_LIST_ORDER_COMMIT}
	if n != 3 || !slices.Equal(svc.orders, want) {
		t.Fatalf("records = %d, orders = %v", n, svc.orders)
	}
}

// TestClientRefusalReasons pins that every refusal reaches the caller with its reason and metadata.
func TestClientRefusalReasons(t *testing.T) {
	cases := []struct {
		code     connect.Code
		reason   accountrecords.Reason
		wire     string
		metadata map[string]string
	}{
		{connect.CodeUnavailable, accountrecords.ReasonStoreHalted, "STORE_HALTED", nil},
		{connect.CodeInvalidArgument, accountrecords.ReasonInvalidOrder, "INVALID_ORDER", nil},
		{connect.CodeInvalidArgument, accountrecords.ReasonInvalidRun, "INVALID_RUN", nil},
		{connect.CodeInvalidArgument, accountrecords.ReasonInvalidLease, "INVALID_LEASE", nil},
		{connect.CodeFailedPrecondition, accountrecords.ReasonChainSizeLimit, "CHAIN_SIZE_LIMIT", nil},
		{connect.CodeFailedPrecondition, accountrecords.ReasonFeatureNotActive, "FEATURE_NOT_ACTIVE", nil},
		{connect.CodeAborted, accountrecords.ReasonVersionMismatch, "VERSION_MISMATCH",
			map[string]string{accountrecords.MetadataCurrentVersion: "0"}},
		{connect.CodeAborted, accountrecords.ReasonAccountDeleted, "ACCOUNT_DELETED", nil},
		{connect.CodeAborted, accountrecords.ReasonRunClaimStale, "RUN_CLAIM_STALE", nil},
		{connect.CodeFailedPrecondition, accountrecords.ReasonRunFenced, "RUN_FENCED", nil},
		{connect.CodeAlreadyExists, accountrecords.ReasonRunStepCommitted, "RUN_STEP_COMMITTED",
			map[string]string{accountrecords.MetadataRecordedStep: "4", accountrecords.MetadataRecordedPayloadSHA256: "ab01"}},
		{connect.CodeFailedPrecondition, accountrecords.ReasonRunStepGap, "RUN_STEP_GAP",
			map[string]string{accountrecords.MetadataRecordedStep: "4"}},
		{connect.CodeFailedPrecondition, accountrecords.ReasonLeaseHeld, "LEASE_HELD",
			map[string]string{accountrecords.MetadataExpiresAt: "2026-12-24T00:00:00Z"}},
		{connect.CodeFailedPrecondition, accountrecords.ReasonLeaseNotHeld, "LEASE_NOT_HELD", nil},
	}
	for _, tc := range cases {
		t.Run(tc.wire, func(t *testing.T) {
			refusal := connect.NewError(tc.code, errors.New("refused"))
			d, err := connect.NewErrorDetail(&errdetails.ErrorInfo{Domain: "records.machina", Reason: tc.wire, Metadata: tc.metadata})
			if err != nil {
				t.Fatal(err)
			}
			refusal.AddDetail(d)
			c := newClient(t, &fakeService{err: refusal})
			_, err = c.CheckpointRun(context.Background(), &accountrecordsv1.CheckpointRunRequest{})
			if got := accountrecords.ReasonOf(err); got != tc.reason {
				t.Fatalf("reason = %q, want %q", got, tc.reason)
			}
			if got := accountrecords.MetadataOf(err); !maps.Equal(got, tc.metadata) {
				t.Fatalf("metadata = %v, want %v", got, tc.metadata)
			}
		})
	}
}

// TestClientWithHeaders pins that the hook's headers reach the server, multi-valued ones in full.
func TestClientWithHeaders(t *testing.T) {
	svc := &fakeService{}
	c := newClient(t, svc, accountrecords.WithHeaders(func(context.Context) (http.Header, error) {
		h := http.Header{}
		h.Set("Authorization", "Bearer tok")
		h.Add("X-Multi", "one")
		h.Add("X-Multi", "two")
		h.Set("X-Empty", "")
		h["X-None"] = nil
		return h, nil
	}))
	if _, err := c.Put(context.Background(), &accountrecordsv1.PutRequest{}); err != nil {
		t.Fatal(err)
	}
	if got := svc.auth.Load(); got != "Bearer tok" {
		t.Fatalf("authorization = %v", got)
	}
	if got := svc.multi.Load().([]string); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("multi = %v", got)
	}
}

// TestClientHeaderHookError pins that a failing hook fails the call and sends nothing.
func TestClientHeaderHookError(t *testing.T) {
	svc := &fakeService{}
	boom := errors.New("no delegation")
	c := newClient(t, svc, accountrecords.WithHeaders(func(context.Context) (http.Header, error) { return nil, boom }))
	_, err := c.Get(context.Background(), &accountrecordsv1.GetRequest{})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want it to wrap the hook error", err)
	}
	if n := svc.calls.Load(); n != 0 {
		t.Fatalf("server saw %d calls, want 0", n)
	}
}

// TestClientWithHTTPClient pins that the supplied HTTP client carries every call.
func TestClientWithHTTPClient(t *testing.T) {
	var used atomic.Int32
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		used.Add(1)
		return http.DefaultTransport.RoundTrip(r)
	})}
	c := newClient(t, &fakeService{}, accountrecords.WithHTTPClient(hc))
	if _, err := c.Get(context.Background(), &accountrecordsv1.GetRequest{}); err != nil {
		t.Fatal(err)
	}
	if used.Load() == 0 {
		t.Fatal("custom HTTP client was not used")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestClientAll pins paging in key order, that the caller's request is not modified, and early stop.
func TestClientAll(t *testing.T) {
	t.Run("all pages", func(t *testing.T) {
		svc := &fakeService{}
		c := newClient(t, svc)
		req := &accountrecordsv1.ListRequest{Collection: "c", PageSize: 2}
		var keys []string
		for r, err := range c.All(context.Background(), req) {
			if err != nil {
				t.Fatal(err)
			}
			keys = append(keys, r.GetKey())
		}
		if got := len(keys); got != 3 || keys[0] != "a" || keys[2] != "c" {
			t.Fatalf("keys = %v", keys)
		}
		if req.GetPageToken() != "" {
			t.Fatalf("request modified: token %q", req.GetPageToken())
		}
		if len(svc.pageReqs) != 2 || svc.pageReqs[1] != "t1" {
			t.Fatalf("page tokens = %v", svc.pageReqs)
		}
	})
	t.Run("break stops fetching", func(t *testing.T) {
		svc := &fakeService{}
		c := newClient(t, svc)
		for range c.All(context.Background(), &accountrecordsv1.ListRequest{Collection: "c"}) {
			break
		}
		if n := svc.calls.Load(); n != 1 {
			t.Fatalf("list calls = %d, want 1", n)
		}
	})
	t.Run("error yields once", func(t *testing.T) {
		svc := &fakeService{failList: true}
		c := newClient(t, svc)
		yields := 0
		var last error
		for r, err := range c.All(context.Background(), &accountrecordsv1.ListRequest{}) {
			yields++
			last = err
			if r != nil {
				t.Fatalf("record %v with error", r)
			}
		}
		if yields != 1 || !accountrecords.Retryable(last) {
			t.Fatalf("yields = %d, err = %v", yields, last)
		}
	})
}
