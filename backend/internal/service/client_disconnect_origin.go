package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// ErrUpstreamContextCanceled marks a context.Canceled error that surfaced from
// an upstream transport or body read while the downstream client connection was
// still alive. Wrapping with this sentinel (instead of forwarding raw
// context.Canceled) prevents downstream gateway handlers, failover loops, and
// incomplete-usage estimators from misclassifying an upstream cancellation as a
// client disconnect (HTTP 499 / zero-output estimated input charge).
var ErrUpstreamContextCanceled = errors.New("upstream context canceled")

// ErrClientStreamDisconnected marks a stream error caused by the downstream
// client leaving: the gateway closed the upstream connection (or the body was
// already closed) and the resulting read/termination error is not evidence of
// an upstream account failure. Association cleanup and route health must ignore
// it while partial usage is still settled by the handler.
var ErrClientStreamDisconnected = errors.New("client stream disconnected")

// clientStreamDisconnectedError preserves the original error message so logs
// and tests keep their wording while errors.Is/errors.As can detect both
// ErrClientStreamDisconnected and the underlying cause.
type clientStreamDisconnectedError struct {
	err error
}

func (e *clientStreamDisconnectedError) Error() string {
	if e == nil || e.err == nil {
		return ErrClientStreamDisconnected.Error()
	}
	return e.err.Error()
}

func (e *clientStreamDisconnectedError) Unwrap() []error {
	if e == nil || e.err == nil {
		return []error{ErrClientStreamDisconnected}
	}
	return []error{ErrClientStreamDisconnected, e.err}
}

func markClientStreamDisconnectedError(err error) error {
	if err == nil {
		return nil
	}
	return &clientStreamDisconnectedError{err: err}
}

// IsClientStreamDisconnectError reports whether err was produced because the
// downstream client left and the upstream stream was closed with it.
func IsClientStreamDisconnectError(err error) bool {
	return errors.Is(err, ErrClientStreamDisconnected)
}

// isClientCloseInducedReadError reports whether a stream read error is the
// expected consequence of the gateway closing the upstream body because the
// client left (pipe/net/http/HTTP2 closed-body errors). Other read errors, such
// as connection resets, remain independent upstream failure evidence even when
// the client context also ended.
func isClientCloseInducedReadError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, http.ErrBodyReadAfterClose) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "response body closed") ||
		strings.Contains(msg, "use of closed network connection") ||
		strings.Contains(msg, "read on closed body")
}

// isClientContextEnded reports whether either the caller execution context or
// the Gin HTTP request context has terminated.
func isClientContextEnded(ctx context.Context, c *gin.Context) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	if c != nil && c.Request != nil && c.Request.Context() != nil && c.Request.Context().Err() != nil {
		return true
	}
	return false
}

// isClientContextCanceled reports whether the client's execution or HTTP
// request context ended specifically with context.Canceled.
func isClientContextCanceled(ctx context.Context, c *gin.Context) bool {
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		return true
	}
	if c != nil && c.Request != nil && c.Request.Context() != nil && errors.Is(c.Request.Context().Err(), context.Canceled) {
		return true
	}
	return false
}

// isClientContextDeadlineExceeded reports whether the client's execution or
// HTTP request context ended specifically with context.DeadlineExceeded.
func isClientContextDeadlineExceeded(ctx context.Context, c *gin.Context) bool {
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return true
	}
	if c != nil && c.Request != nil && c.Request.Context() != nil && errors.Is(c.Request.Context().Err(), context.DeadlineExceeded) {
		return true
	}
	return false
}

// isClientContextErrorMatch reports whether err matches a confirmed client
// context termination (never trusting bare context.Canceled or
// context.DeadlineExceeded surfaced by an upstream transport while the client
// is still attached, and never cross-matching a client deadline against an
// upstream cancellation or vice versa).
func isClientContextErrorMatch(ctx context.Context, c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return isClientContextCanceled(ctx, c)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return isClientContextDeadlineExceeded(ctx, c)
	}
	return false
}

func ginRequestContext(c *gin.Context) context.Context {
	if c != nil && c.Request != nil && c.Request.Context() != nil {
		return c.Request.Context()
	}
	return context.Background()
}

// isGinClientContextErrorMatch is the Gin-only sibling of
// isClientContextErrorMatch for call sites that do not carry a separate ctx.
func isGinClientContextErrorMatch(c *gin.Context, err error) bool {
	return isClientContextErrorMatch(ginRequestContext(c), c, err)
}

// isClientStreamDisconnect is the single shared predicate for classifying
// whether an incomplete stream ended because the downstream client departed
// (downstream write failure, client-watch firing, or ended client context).
// It deliberately ignores bare upstream context.Canceled and
// context.DeadlineExceeded errors when the client connection is still alive.
func isClientStreamDisconnect(ctx context.Context, c *gin.Context, clientDisconnected, watchGone bool) bool {
	return clientDisconnected || watchGone || isClientContextEnded(ctx, c)
}

// isGinClientStreamDisconnect is the Gin-only sibling of
// isClientStreamDisconnect for call sites that do not carry a separate ctx.
func isGinClientStreamDisconnect(c *gin.Context, clientDisconnected, watchGone bool) bool {
	return isClientStreamDisconnect(ginRequestContext(c), c, clientDisconnected, watchGone)
}

// IsClientContextEnded reports whether either the caller execution context or
// the Gin HTTP request context has terminated.
func IsClientContextEnded(ctx context.Context, c *gin.Context) bool {
	return isClientContextEnded(ctx, c)
}

// IsGinClientContextEnded is the Gin-only sibling of IsClientContextEnded for
// call sites that do not carry a separate context.Context.
func IsGinClientContextEnded(c *gin.Context) bool {
	return isClientContextEnded(ginRequestContext(c), c)
}

// IsClientContextErrorMatch reports whether err matches a confirmed client
// context termination (never trusting bare context.Canceled or
// context.DeadlineExceeded surfaced by an upstream transport while the client
// is still attached, and never cross-matching a client deadline against an
// upstream cancellation or vice versa).
func IsClientContextErrorMatch(ctx context.Context, c *gin.Context, err error) bool {
	return isClientContextErrorMatch(ctx, c, err)
}

// IsGinClientContextErrorMatch is the Gin-only sibling of
// IsClientContextErrorMatch for call sites that do not carry a separate ctx.
func IsGinClientContextErrorMatch(c *gin.Context, err error) bool {
	return isGinClientContextErrorMatch(c, err)
}

// IsClientStreamDisconnect reports whether an incomplete stream ended because
// the downstream client departed.
func IsClientStreamDisconnect(ctx context.Context, c *gin.Context, clientDisconnected, watchGone bool) bool {
	return isClientStreamDisconnect(ctx, c, clientDisconnected, watchGone)
}

// IsGinClientStreamDisconnect is the Gin-only sibling of
// IsClientStreamDisconnect for call sites that do not carry a separate ctx.
func IsGinClientStreamDisconnect(c *gin.Context, clientDisconnected, watchGone bool) bool {
	return isGinClientStreamDisconnect(c, clientDisconnected, watchGone)
}

// NormalizeNonClientCancelError strips the context.Canceled error chain from a
// non-client upstream cancellation error and replaces it with
// ErrUpstreamContextCanceled.
func NormalizeNonClientCancelError(err error) error {
	return normalizeNonClientCancelError(err)
}

// normalizeNonClientCancelError strips the context.Canceled error chain from a
// non-client upstream cancellation error and replaces it with
// ErrUpstreamContextCanceled so downstream handlers and failover logic never
// mistake an upstream cancellation for a departed client. Non-Canceled errors
// (including context.DeadlineExceeded and network/transport errors) are
// returned unchanged.
func normalizeNonClientCancelError(err error) error {
	if err == nil || !errors.Is(err, context.Canceled) {
		return err
	}
	if msg := sanitizeStreamError(err); msg != "" && msg != "canceled" {
		return fmt.Errorf("%w: %s", ErrUpstreamContextCanceled, msg)
	}
	return ErrUpstreamContextCanceled
}
