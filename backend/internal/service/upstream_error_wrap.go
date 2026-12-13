package service

import (
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// WrapUpstreamErrorForClient keeps the upstream HTTP status and message.
// The gateway only wraps them into the inbound error envelope; it does not
// rewrite 503 overloaded into a generic 502 "Upstream request failed".
func WrapUpstreamErrorForClient(statusCode int, body []byte) (status int, errType, errCode, message string) {
	return wrapUpstreamErrorForClient(statusCode, body, true)
}

// WrapUpstreamErrorForClientWithContext applies group-scoped upstream error redaction.
func WrapUpstreamErrorForClientWithContext(c *gin.Context, statusCode int, body []byte) (status int, errType, errCode, message string) {
	return wrapUpstreamErrorForClient(statusCode, body, ContextShouldRedactUpstreamErrors(c))
}

func wrapUpstreamErrorForClient(statusCode int, body []byte, redact bool) (status int, errType, errCode, message string) {

	if IsUpstreamFinancialError(statusCode, body) {
		return http.StatusBadGateway, "upstream_error", "upstream_error", UpstreamUnavailableMessage
	}
	// Preserve the upstream 503 semantics for the supplier instance's
	// request-body memory budget rejection, but never relay the internal
	// buffering wording to clients.
	if IsUpstreamRequestBodyBudgetExhausted(body) {
		return http.StatusServiceUnavailable, "overloaded_error", "", UpstreamRequestBodyBudgetClientMessage
	}
	status = statusCode
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}

	rawMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	if redact || clientprivacy.HasVendorPromo(rawMsg) {
		message = strings.TrimSpace(sanitizeUpstreamErrorMessage(rawMsg))
	} else {
		message = rawMsg
	}
	if message == "" {
		plain := strings.TrimSpace(string(body))
		if plain != "" && !strings.HasPrefix(plain, "{") && !strings.HasPrefix(plain, "<") {
			if redact || clientprivacy.HasVendorPromo(plain) {
				message = strings.TrimSpace(sanitizeUpstreamErrorMessage(plain))
			} else {
				message = plain
			}
		}
	}
	if message == "" {
		if text := http.StatusText(status); text != "" {
			message = text
		} else {
			message = "upstream error"
		}
	}

	errType = strings.TrimSpace(gjson.GetBytes(body, "error.type").String())
	if errType == "" {
		errType = strings.TrimSpace(gjson.GetBytes(body, "error.status").String())
	}
	if mappedStatus := openAIDeterministicClientHTTPStatus(message, body); mappedStatus > 0 {
		if status < 400 || status >= 500 {
			status = mappedStatus
		}
		if errType == "" || errType == "api_error" || errType == "upstream_error" {
			errType = openAIDeterministicClientErrorType(status)
		}
	}
	if errType == "" {
		switch status {
		case http.StatusTooManyRequests:
			errType = "rate_limit_error"
		case 529:
			errType = "overloaded_error"
		case http.StatusBadRequest:
			errType = "invalid_request_error"
		case http.StatusNotFound:
			errType = "not_found_error"
		default:
			errType = "api_error"
		}
	}
	if redact {
		errType = clientprivacy.ErrorType(status, errType)
		message = ClientUpstreamErrorMessage(message)
	}
	errCode = extractUpstreamErrorCode(body)
	return
}
