package service

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// ContextShouldRedactUpstreamErrors reports whether upstream errors returned to
// clients should be scrubbed by clientprivacy for the active request group.
// When no group is bound on the request context, it fails closed (true).
func ContextShouldRedactUpstreamErrors(c *gin.Context) bool {
	if c == nil {
		return true
	}
	if c.Request != nil {
		if group, ok := c.Request.Context().Value(ctxkey.Group).(*Group); ok && group != nil {
			return group.RedactUpstreamErrors
		}
	}
	if value, ok := c.Get("api_key"); ok {
		if key, ok := value.(*APIKey); ok && key != nil && key.Group != nil {
			return key.Group.RedactUpstreamErrors
		}
	}
	return true
}

func sanitizeClientUpstreamErrorBodyForContext(c *gin.Context, status int, body []byte) []byte {
	if !ContextShouldRedactUpstreamErrors(c) {
		return body
	}
	return sanitizeClientUpstreamErrorBody(status, body)
}

func sanitizeClientUpstreamErrorMessageForContext(c *gin.Context, message string) string {
	if message == "" || !ContextShouldRedactUpstreamErrors(c) {
		return message
	}
	return clientprivacy.Text(message)
}

// ClientUpstreamErrorMessageForContext removes relay correlation suffixes only
// when upstream error redaction is enabled for the active group.
func ClientUpstreamErrorMessageForContext(c *gin.Context, message string) string {
	if !ContextShouldRedactUpstreamErrors(c) {
		return message
	}
	return ClientUpstreamErrorMessage(message)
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
