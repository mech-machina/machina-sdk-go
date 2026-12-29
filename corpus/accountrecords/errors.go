package accountrecords

import (
	"errors"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
)

const errorDomain = "records.machina"

// Reason is the stable machine-readable error reason of the API (WERR-2),
// one of the api-contracts reason strings such as "NOT_FOUND" or
// "INVALID_KEY". Callers branch on it, never on the message.
type Reason string

// ErrNoVersion is returned by Put when the request set expected_version, and by List when it
// asked for commit order, and the reply carries version 0: the node is older than the field and
// ignored it. A Put has then already written.
var ErrNoVersion = errors.New("accountrecords: node does not report versions")

// MetadataOf returns the metadata of err's records-domain google.rpc.ErrorInfo detail, keyed by
// the Metadata constants, or nil when ReasonOf(err) is "" or there is none.
func MetadataOf(err error) map[string]string {
	info := errorInfo(err)
	if info.GetReason() == "" {
		return nil
	}
	return info.GetMetadata()
}

// ReasonOf returns the reason carried in err's google.rpc.ErrorInfo detail
// of the records domain. It returns "" when err is nil, is not a Connect
// error, has no such detail, or the detail's domain is another one.
func ReasonOf(err error) Reason {
	return Reason(errorInfo(err).GetReason())
}

// errorInfo returns err's records-domain ErrorInfo detail, or nil.
func errorInfo(err error) *errdetails.ErrorInfo {
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		return nil
	}
	for _, d := range cerr.Details() {
		msg, verr := d.Value()
		if verr != nil {
			continue
		}
		info, ok := msg.(*errdetails.ErrorInfo)
		if !ok || info.GetDomain() != errorDomain {
			continue
		}
		return info
	}
	return nil
}

// Retryable reports whether repeating the same call can help: true for
// CodeUnavailable and CodeDeadlineExceeded, false for every other code and
// for nil or a non-Connect error. Repeating Put with the same idempotency
// key, or DeleteAccount, is safe after a deadline (IDEM-1); after ClaimRun or
// CloseRun read the run with GetRun first.
func Retryable(err error) bool {
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		return false
	}
	code := cerr.Code()
	return code == connect.CodeUnavailable || code == connect.CodeDeadlineExceeded
}
