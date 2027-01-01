// Package accountrecords is a Go client for the records Connect-RPC API. It sends and
// returns the generated message types, adds a per-call header hook for the
// delegation, and never retries or makes idempotency keys.
//
// Stays together: the client and the error helpers share the generated wire types.
package accountrecords

import (
	"context"
	"iter"
	"net/http"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	accountrecordsv1 "github.com/mech-machina/machina-sdk-go/corpus/accountrecords/gen/corpus/accountrecords/v1"
)

type config struct {
	httpClient connect.HTTPClient
	headers    func(ctx context.Context) (http.Header, error)
}

// Option configures New.
type Option func(*config)

// WithHTTPClient sets the HTTP client used for every call. The default is
// http.DefaultClient.
func WithHTTPClient(h connect.HTTPClient) Option {
	return func(c *config) { c.httpClient = h }
}

// WithHeaders sets a func called before every call; the headers it returns
// are added to the request (the delegation goes here). When it returns an
// error the call fails with that error and nothing is sent.
func WithHeaders(fn func(ctx context.Context) (http.Header, error)) Option {
	return func(c *config) { c.headers = fn }
}

// Client calls one records node. It is safe for concurrent use.
type Client struct {
	rpc accountrecordsv1.RecordsServiceClient
}

// New returns a client for the node at baseURL.
func New(baseURL string, opts ...Option) *Client {
	cfg := config{httpClient: http.DefaultClient}
	for _, o := range opts {
		o(&cfg)
	}
	var copts []connect.ClientOption
	if cfg.headers != nil {
		copts = append(copts, connect.WithInterceptors(headerInterceptor(cfg.headers)))
	}
	return &Client{rpc: accountrecordsv1.NewRecordsServiceClient(cfg.httpClient, baseURL, copts...)}
}

func headerInterceptor(fn func(ctx context.Context) (http.Header, error)) connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			h, err := fn(ctx)
			if err != nil {
				return nil, err
			}
			for k, vs := range h {
				if len(vs) == 0 {
					continue
				}
				req.Header().Set(k, vs[0])
				for _, v := range vs[1:] {
					req.Header().Add(k, v)
				}
			}
			return next(ctx, req)
		}
	}
}

// Put stores a record. The caller supplies the idempotency key in req and
// owns retries; see Retryable. It returns ErrNoVersion when req sets
// expected_version and the node does not report versions.
func (c *Client) Put(ctx context.Context, req *accountrecordsv1.PutRequest) (*accountrecordsv1.PutResponse, error) {
	res, err := unwrap(c.rpc.Put(ctx, connect.NewRequest(req)))
	if err != nil {
		return nil, err
	}
	if req.ExpectedVersion != nil && res.GetVersion() == 0 {
		return nil, ErrNoVersion
	}
	return res, nil
}

// Get returns one record of the caller's account.
func (c *Client) Get(ctx context.Context, req *accountrecordsv1.GetRequest) (*accountrecordsv1.GetResponse, error) {
	res, err := c.rpc.Get(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// List returns one page of records. It returns ErrNoVersion when req asks for
// commit order and the node does not report versions.
func (c *Client) List(ctx context.Context, req *accountrecordsv1.ListRequest) (*accountrecordsv1.ListResponse, error) {
	res, err := unwrap(c.rpc.List(ctx, connect.NewRequest(req)))
	if err != nil {
		return nil, err
	}
	if req.GetOrder() == accountrecordsv1.ListOrder_LIST_ORDER_COMMIT && slices.ContainsFunc(res.GetRecords(), unversioned) {
		return nil, ErrNoVersion
	}
	return res, nil
}

func unversioned(r *accountrecordsv1.Record) bool { return r.GetVersion() == 0 && !r.GetPending() }

// DeleteAccount erases the caller's account on every call.
func (c *Client) DeleteAccount(ctx context.Context) (*accountrecordsv1.DeleteAccountResponse, error) {
	return c.DeleteAccountKeyed(ctx, "")
}

// DeleteAccountKeyed erases the caller's account. With a non-empty idempotencyKey a repeat with the
// same key returns the first delete's height and erases nothing.
func (c *Client) DeleteAccountKeyed(ctx context.Context, idempotencyKey string) (*accountrecordsv1.DeleteAccountResponse, error) {
	res, err := c.rpc.DeleteAccount(ctx, connect.NewRequest(&accountrecordsv1.DeleteAccountRequest{IdempotencyKey: idempotencyKey}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// DeleteCollection removes every record of one collection.
func (c *Client) DeleteCollection(ctx context.Context, req *accountrecordsv1.DeleteCollectionRequest) (*accountrecordsv1.DeleteCollectionResponse, error) {
	return unwrap(c.rpc.DeleteCollection(ctx, connect.NewRequest(req)))
}

// ClaimRun takes a run over and returns its new epoch.
func (c *Client) ClaimRun(ctx context.Context, req *accountrecordsv1.ClaimRunRequest) (*accountrecordsv1.ClaimRunResponse, error) {
	return unwrap(c.rpc.ClaimRun(ctx, connect.NewRequest(req)))
}

// CheckpointRun records a run's next step and payload.
func (c *Client) CheckpointRun(ctx context.Context, req *accountrecordsv1.CheckpointRunRequest) (*accountrecordsv1.CheckpointRunResponse, error) {
	return unwrap(c.rpc.CheckpointRun(ctx, connect.NewRequest(req)))
}

// CloseRun ends a run at its recorded epoch.
func (c *Client) CloseRun(ctx context.Context, req *accountrecordsv1.CloseRunRequest) (*accountrecordsv1.CloseRunResponse, error) {
	return unwrap(c.rpc.CloseRun(ctx, connect.NewRequest(req)))
}

// GetRun returns a run's state and, on request, its latest payload.
func (c *Client) GetRun(ctx context.Context, req *accountrecordsv1.GetRunRequest) (*accountrecordsv1.GetRunResponse, error) {
	return unwrap(c.rpc.GetRun(ctx, connect.NewRequest(req)))
}

// AcquireLease takes a free or expired lease, or extends the holder's own.
func (c *Client) AcquireLease(ctx context.Context, req *accountrecordsv1.AcquireLeaseRequest) (*accountrecordsv1.AcquireLeaseResponse, error) {
	return unwrap(c.rpc.AcquireLease(ctx, connect.NewRequest(req)))
}

// RenewLease extends a lease of its recorded holder.
func (c *Client) RenewLease(ctx context.Context, req *accountrecordsv1.RenewLeaseRequest) (*accountrecordsv1.RenewLeaseResponse, error) {
	return unwrap(c.rpc.RenewLease(ctx, connect.NewRequest(req)))
}

// ReleaseLease gives a lease up.
func (c *Client) ReleaseLease(ctx context.Context, req *accountrecordsv1.ReleaseLeaseRequest) (*accountrecordsv1.ReleaseLeaseResponse, error) {
	return unwrap(c.rpc.ReleaseLease(ctx, connect.NewRequest(req)))
}

// GetLease returns a lease and whether it is held as of the chain's time.
func (c *Client) GetLease(ctx context.Context, req *accountrecordsv1.GetLeaseRequest) (*accountrecordsv1.GetLeaseResponse, error) {
	return unwrap(c.rpc.GetLease(ctx, connect.NewRequest(req)))
}

func unwrap[T any](res *connect.Response[T], err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// All iterates every record matching req (Collection, KeyPrefix, PageSize, Order,
// and PageToken as the starting cursor), in req's order, fetching pages until
// next_page_token is empty. req is cloned per page and never modified. On a
// call error it yields (nil, err) once and stops. Breaking out of the loop
// stops fetching.
func (c *Client) All(ctx context.Context, req *accountrecordsv1.ListRequest) iter.Seq2[*accountrecordsv1.Record, error] {
	return func(yield func(*accountrecordsv1.Record, error) bool) {
		page := proto.Clone(req).(*accountrecordsv1.ListRequest)
		for {
			res, err := c.List(ctx, page)
			if err != nil {
				yield(nil, err)
				return
			}
			for _, r := range res.GetRecords() {
				if !yield(r, nil) {
					return
				}
			}
			if res.GetNextPageToken() == "" {
				return
			}
			page = proto.Clone(page).(*accountrecordsv1.ListRequest)
			page.PageToken = res.GetNextPageToken()
		}
	}
}
