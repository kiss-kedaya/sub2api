package httpclient

import (
	"context"
	"errors"
	"io"
	"net/http"
)

const (
	serverClosedIdleConnErrMsg = "http: server closed idle connection"
	maxErrorUnwrapDepth        = 16
)

// IsServerClosedIdleError reports whether err wraps Go net/http's unexported
// errServerClosedIdle ("http: server closed idle connection").
//
// In Go's net/http, errServerClosedIdle is only produced when persistConn's
// readLoop observes EOF or an unsolicited 408 on an idle keep-alive connection
// (numExpectedResponses == 0) before the peer accepted the request. Generic
// EOF, connection reset, broken pipe, timeout, and cancellation errors do not
// match and must not trigger blind retries on non-idempotent POST requests.
func IsServerClosedIdleError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return hasExactErrorMessage(err, serverClosedIdleConnErrMsg, 0)
}

func hasExactErrorMessage(err error, want string, depth int) bool {
	if err == nil || depth > maxErrorUnwrapDepth {
		return false
	}
	if err.Error() == want {
		return true
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return hasExactErrorMessage(u.Unwrap(), want, depth+1)
	case interface{ Unwrap() []error }:
		for _, inner := range u.Unwrap() {
			if hasExactErrorMessage(inner, want, depth+1) {
				return true
			}
		}
	}
	return false
}

// CanReplayRequestBody reports whether req can safely be sent a second time
// without risking a truncated or empty request body.
func CanReplayRequestBody(req *http.Request) bool {
	if req == nil {
		return false
	}
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

// CloneRequestForIdleConnRetry clones req with a fresh body from req.GetBody
// (or restores the original empty body) for a single retry after
// errServerClosedIdle. It refuses to clone when ctx is already done or the
// body cannot be safely replayed.
func CloneRequestForIdleConnRetry(req *http.Request, origEmptyBody io.ReadCloser, hadBody bool) (*http.Request, io.ReadCloser, bool) {
	if req == nil || req.Context().Err() != nil {
		return nil, nil, false
	}
	retryReq := req.Clone(req.Context())
	if !hadBody {
		retryReq.Body = origEmptyBody
		return retryReq, nil, true
	}
	if req.GetBody == nil {
		return nil, nil, false
	}
	freshBody, err := req.GetBody()
	if err != nil || freshBody == nil {
		return nil, nil, false
	}
	retryReq.Body = freshBody
	return retryReq, freshBody, true
}
