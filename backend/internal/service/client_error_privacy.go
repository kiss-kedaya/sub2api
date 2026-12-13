package service

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// ForceRedactUpstreamErrorsGinKey overrides ContextShouldRedactUpstreamErrors to
// force client-privacy redaction on the gin context (for example when rendering
// a retained failover error captured from a stricter originating group).
const ForceRedactUpstreamErrorsGinKey = "gateway.force_redact_upstream_errors"

type forceRedactUpstreamErrorsContextKey struct{}

// WithForceRedactUpstreamErrors returns a child context that enforces
// client-privacy redaction on upstream errors regardless of the currently bound
// group's RedactUpstreamErrors setting.
func WithForceRedactUpstreamErrors(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, forceRedactUpstreamErrorsContextKey{}, true)
}

// ContextGroupRedactUpstreamErrors reports the active group's redaction policy
// from a standard context.Context when an explicit override or ctxkey.Group is
// bound.
func ContextGroupRedactUpstreamErrors(ctx context.Context) (redact bool, bound bool) {
	if ctx == nil {
		return false, false
	}
	if forced, ok := ctx.Value(forceRedactUpstreamErrorsContextKey{}).(bool); ok && forced {
		return true, true
	}
	if group, ok := ctx.Value(ctxkey.Group).(*Group); ok && group != nil {
		return group.RedactUpstreamErrors, true
	}
	return false, false
}

// ContextShouldRedactUpstreamErrors reports whether upstream errors returned to
// clients should be scrubbed by clientprivacy for the active request group.
// When no group is bound on the request context, it fails closed (true).
func ContextShouldRedactUpstreamErrors(c *gin.Context) bool {
	if c == nil {
		return true
	}
	if forced, ok := c.Get(ForceRedactUpstreamErrorsGinKey); ok {
		if b, ok := forced.(bool); ok && b {
			return true
		}
	}
	if c.Request != nil {
		if redact, bound := ContextGroupRedactUpstreamErrors(c.Request.Context()); bound {
			return redact
		}
	}
	if value, ok := c.Get("api_key"); ok {
		if key, ok := value.(*APIKey); ok && key != nil && key.Group != nil {
			return key.Group.RedactUpstreamErrors
		}
	}
	return true
}

// SanitizeClientUpstreamErrorBodyForContext applies group-scoped upstream error
// body redaction at client response write boundaries.
func SanitizeClientUpstreamErrorBodyForContext(c *gin.Context, status int, body []byte) []byte {
	return sanitizeClientUpstreamErrorBodyForContext(c, status, body)
}

func sanitizeClientUpstreamErrorBodyForContext(c *gin.Context, status int, body []byte) []byte {
	if stripped, changed := stripOpenAISafetyReviewMisalignmentDetails(body); changed {
		body = stripped
	}
	if !ContextShouldRedactUpstreamErrors(c) {
		if clientprivacy.HasVendorPromoBytes(body) {
			return sanitizeClientUpstreamErrorBody(status, body)
		}
		return body
	}
	return sanitizeClientUpstreamErrorBody(status, body)
}

func sanitizeClientUpstreamErrorMessageForContext(c *gin.Context, message string) string {
	if message == "" {
		return message
	}
	if !ContextShouldRedactUpstreamErrors(c) {
		if clientprivacy.HasVendorPromo(message) {
			return clientprivacy.Text(message)
		}
		return message
	}
	return clientprivacy.Text(message)
}

// ClientUpstreamErrorMessageForContext removes relay correlation suffixes only
// when upstream error redaction is enabled for the active group, and still
// masks third-party vendor promo / social contact leaks unconditionally.
func ClientUpstreamErrorMessageForContext(c *gin.Context, message string) string {
	if !ContextShouldRedactUpstreamErrors(c) {
		if clientprivacy.HasVendorPromo(message) {
			return ClientUpstreamErrorMessage(clientprivacy.Text(message))
		}
		return message
	}
	return ClientUpstreamErrorMessage(message)
}

func sanitizeClientUpstreamErrorTypeAndMessageForContext(c *gin.Context, status int, errType, errMsg string) (string, string) {
	if ContextShouldRedactUpstreamErrors(c) {
		return clientprivacy.ErrorType(status, clientprivacy.Text(errType)), ClientUpstreamErrorMessage(clientprivacy.Text(errMsg))
	}
	if clientprivacy.HasVendorPromo(errType) {
		errType = clientprivacy.ErrorType(status, clientprivacy.Text(errType))
	}
	if clientprivacy.HasVendorPromo(errMsg) {
		errMsg = ClientUpstreamErrorMessage(clientprivacy.Text(errMsg))
	}
	return errType, errMsg
}

// sanitizeClientUpstreamErrorBody is an egress-only boundary. Classifiers,
// retry decisions and billing must continue to receive the original bytes.
// Successful model text, tool results and search source URLs are untouched.
func sanitizeClientUpstreamErrorBody(status int, body []byte) []byte {
	isError := status < http.StatusOK || status >= http.StatusMultipleChoices
	if !isError && gjson.ValidBytes(body) {
		isError = clientPrivacyErrorValue(gjson.GetBytes(body, "error")) ||
			clientPrivacyErrorValue(gjson.GetBytes(body, "response.error")) ||
			gjson.GetBytes(body, "type").String() == "error" ||
			gjson.GetBytes(body, "type").String() == "response.failed"
	}
	if !isError {
		if bodyHasSSEFraming(body) {
			return []byte(clientprivacy.SSE(string(body)))
		}
		return body
	}
	if bodyHasSSEFraming(body) {
		return []byte(clientprivacy.ErrorSSEWithStatus(string(body), status))
	}
	return clientprivacy.JSONWithStatus(body, status)
}

// ClientUpstreamErrorMessage removes relay correlation suffixes only at client
// write boundaries. Internal diagnostics and rule matching keep their original.
func ClientUpstreamErrorMessage(message string) string {
	return clientprivacy.ErrorMessage(message)
}

func clientPrivacyErrorValue(value gjson.Result) bool {
	switch value.Type {
	case gjson.Null, gjson.False:
		return false
	case gjson.String:
		return value.Str != ""
	case gjson.Number:
		return value.Num != 0
	default:
		return true
	}
}
