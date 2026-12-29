package accountrecords_test

import (
	"errors"
	"fmt"
	"maps"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/mech-machina/machina-sdk-go/corpus/accountrecords"
)

func connectErr(t *testing.T, code connect.Code, domain, reason string) error {
	t.Helper()
	err := connect.NewError(code, errors.New("boom"))
	d, derr := connect.NewErrorDetail(&errdetails.ErrorInfo{Domain: domain, Reason: reason})
	if derr != nil {
		t.Fatal(derr)
	}
	err.AddDetail(d)
	return err
}

// TestReasonOf pins which errors yield a reason: only a Connect error with an ErrorInfo of the records domain.
func TestReasonOf(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want accountrecords.Reason
	}{
		{"records domain", connectErr(t, connect.CodeNotFound, accountrecords.ErrorDomain, "NOT_FOUND"), accountrecords.ReasonNotFound},
		{"wrapped", fmt.Errorf("call: %w", connectErr(t, connect.CodeNotFound, accountrecords.ErrorDomain, "INVALID_KEY")), accountrecords.ReasonInvalidKey},
		{"other domain", connectErr(t, connect.CodeNotFound, "other.example", "NOT_FOUND"), ""},
		{"no detail", connect.NewError(connect.CodeNotFound, errors.New("x")), ""},
		{"plain error", errors.New("x"), ""},
		{"nil", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := accountrecords.ReasonOf(tc.err); got != tc.want {
				t.Fatalf("ReasonOf = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestMetadataOf pins that metadata comes only from a records-domain ErrorInfo that has a reason.
func TestMetadataOf(t *testing.T) {
	withMeta := func(domain, reason string) error {
		err := connect.NewError(connect.CodeAborted, errors.New("boom"))
		d, derr := connect.NewErrorDetail(&errdetails.ErrorInfo{
			Domain: domain, Reason: reason, Metadata: map[string]string{"current_version": "7"},
		})
		if derr != nil {
			t.Fatal(derr)
		}
		err.AddDetail(d)
		return err
	}
	want := map[string]string{accountrecords.MetadataCurrentVersion: "7"}
	cases := []struct {
		name string
		err  error
		want map[string]string
	}{
		{"records domain", withMeta(accountrecords.ErrorDomain, "VERSION_MISMATCH"), want},
		{"wrapped", fmt.Errorf("call: %w", withMeta(accountrecords.ErrorDomain, "VERSION_MISMATCH")), want},
		{"no reason", withMeta(accountrecords.ErrorDomain, ""), nil},
		{"other domain", withMeta("other.example", "VERSION_MISMATCH"), nil},
		{"no metadata", connectErr(t, connect.CodeNotFound, accountrecords.ErrorDomain, "NOT_FOUND"), nil},
		{"no detail", connect.NewError(connect.CodeNotFound, errors.New("x")), nil},
		{"plain error", errors.New("x"), nil},
		{"nil", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := accountrecords.MetadataOf(tc.err)
			if !maps.Equal(got, tc.want) || (got == nil) != (tc.want == nil) {
				t.Fatalf("MetadataOf = %#v, want %#v", got, tc.want)
			}
		})
	}
}

// TestRetryable pins that only unavailable and deadline-exceeded codes are retryable.
func TestRetryable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"unavailable", connect.NewError(connect.CodeUnavailable, errors.New("x")), true},
		{"deadline", connect.NewError(connect.CodeDeadlineExceeded, errors.New("x")), true},
		{"wrapped unavailable", fmt.Errorf("w: %w", connect.NewError(connect.CodeUnavailable, errors.New("x"))), true},
		{"not found", connect.NewError(connect.CodeNotFound, errors.New("x")), false},
		{"already exists", connect.NewError(connect.CodeAlreadyExists, errors.New("x")), false},
		{"plain error", errors.New("x"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := accountrecords.Retryable(tc.err); got != tc.want {
				t.Fatalf("Retryable = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestErrorDomainValue pins the wire error domain, which stays records.machina.
func TestErrorDomainValue(t *testing.T) {
	if accountrecords.ErrorDomain != "records.machina" {
		t.Fatalf("ErrorDomain = %q", accountrecords.ErrorDomain)
	}
}
