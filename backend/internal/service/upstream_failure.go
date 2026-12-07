package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/util/httputil"
	"github.com/tidwall/gjson"
)

// UpstreamFailureKind is the single taxonomy used by failover, cooldown,
// account punishment, and the ops error chip. Values are stable wire labels.
type UpstreamFailureKind string

const (
	UpstreamFailureNone         UpstreamFailureKind = ""
	UpstreamFailureClient       UpstreamFailureKind = "client"
	UpstreamFailureModelMissing UpstreamFailureKind = "model_not_found"
	UpstreamFailureCompat       UpstreamFailureKind = "compat-400"
	UpstreamFailureAuth         UpstreamFailureKind = "credential-forbidden"
	UpstreamFailureWAF          UpstreamFailureKind = "cloudflare-waf"
	UpstreamFailureCapacity     UpstreamFailureKind = "capacity-cooling"
	UpstreamFailureBodyBudget   UpstreamFailureKind = "request-body-budget"
	UpstreamFailureRateLimit    UpstreamFailureKind = "rate-limit"
	UpstreamFailureServer       UpstreamFailureKind = "server"
	UpstreamFailureNetwork      UpstreamFailureKind = "network"
	UpstreamFailureCanceled     UpstreamFailureKind = "canceled"
)

// UpstreamFailureClass is the action table for one upstream outcome.
type UpstreamFailureClass struct {
	Kind             UpstreamFailureKind
	Failover         bool
	SameAccountRetry bool
	PunishAccount    bool
}

// ClassifyUpstreamFailure maps status/headers/body/error onto one kind.
// WAF/Cloudflare 1010 is never capacity cooling and never a credential error.
func ClassifyUpstreamFailure(statusCode int, headers http.Header, body []byte, err error) UpstreamFailureClass {
	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return UpstreamFailureClass{Kind: UpstreamFailureCanceled}
	}
	if httputil.IsCloudflareChallengeResponse(statusCode, headers, body) || IsUpstreamWAFBody(body) {
		return UpstreamFailureClass{Kind: UpstreamFailureWAF, Failover: true}
	}
	// A sub2api supplier instance rejects new request bodies once its in-memory
	// buffering budget is exhausted. This is per-instance capacity, not a
	// credential/request error: replaying it on the same account can only make
	// the deficit worse, so never same-account retry it, but do rotate.
	if IsUpstreamRequestBodyBudgetExhausted(body) {
		return UpstreamFailureClass{Kind: UpstreamFailureBodyBudget, Failover: true}
	}
	if IsUpstreamCapacityCoolingBody(body) {
		return UpstreamFailureClass{
			Kind:             UpstreamFailureCapacity,
			Failover:         true,
			SameAccountRetry: true,
		}
	}
	if isOpenAIDeterministicClientErrorMessage("", body) {
		return UpstreamFailureClass{Kind: UpstreamFailureClient}
	}
	if err != nil && statusCode == 0 {
		if isOpenAIDeterministicClientErrorMessage(err.Error(), nil) {
			return UpstreamFailureClass{Kind: UpstreamFailureClient}
		}
		return UpstreamFailureClass{Kind: UpstreamFailureNetwork, Failover: true, SameAccountRetry: true}
	}

	switch statusCode {
	case http.StatusUnauthorized:
		return UpstreamFailureClass{Kind: UpstreamFailureAuth, Failover: true, PunishAccount: true}
	case http.StatusPaymentRequired, http.StatusMethodNotAllowed:
		return UpstreamFailureClass{Kind: UpstreamFailureAuth, Failover: true, PunishAccount: true}
	case http.StatusForbidden:
		return UpstreamFailureClass{Kind: UpstreamFailureAuth, Failover: true, PunishAccount: true}
	case http.StatusRequestTimeout:
		return UpstreamFailureClass{Kind: UpstreamFailureServer, Failover: true}
	case http.StatusTooManyRequests, 529:
		return UpstreamFailureClass{Kind: UpstreamFailureRateLimit, Failover: true, SameAccountRetry: true}
	case http.StatusBadRequest:
		if isOpenAICompatibleModelNotFound400(body) {
			return UpstreamFailureClass{Kind: UpstreamFailureModelMissing, Failover: true}
		}
		if isUpstreamBillingAccountFrozen(body) || isUpstreamUsageLimitExhausted(body) {
			return UpstreamFailureClass{Kind: UpstreamFailureAuth, Failover: true, PunishAccount: true}
		}
		if isUpstreamCorruptedGzipRequestBody400(statusCode, body) {
			return UpstreamFailureClass{Kind: UpstreamFailureServer, Failover: true}
		}
		if isGoogleProjectConfigError(strings.ToLower(extractUpstreamErrorMessage(body))) {
			return UpstreamFailureClass{Kind: UpstreamFailureCompat, Failover: true, SameAccountRetry: true}
		}
		if isCompat400Body(body) {
			return UpstreamFailureClass{Kind: UpstreamFailureCompat, Failover: true}
		}
		return UpstreamFailureClass{Kind: UpstreamFailureClient}
	case http.StatusNotFound, http.StatusUnprocessableEntity:
		if isOpenAICompatibleModelNotFound400(body) {
			return UpstreamFailureClass{Kind: UpstreamFailureModelMissing, Failover: true}
		}
		// A standard proxy 404 page indicates an unavailable upstream route.
		// Rotate accounts without replaying the same unavailable endpoint.
		if isUpstreamRouteNotFound(statusCode, body) {
			return UpstreamFailureClass{Kind: UpstreamFailureServer, Failover: true}
		}
		return UpstreamFailureClass{Kind: UpstreamFailureClient}
	default:
		if statusCode >= 500 {
			return UpstreamFailureClass{Kind: UpstreamFailureServer, Failover: true, SameAccountRetry: true}
		}
		if statusCode >= 400 {
			return UpstreamFailureClass{Kind: UpstreamFailureClient}
		}
		return UpstreamFailureClass{Kind: UpstreamFailureNone}
	}
}

// UpstreamCorruptedGzipClientMessage is the sanitized client error message when
// every eligible upstream returns a corrupted gzip-as-JSON 400 error.
const UpstreamCorruptedGzipClientMessage = "Upstream request failed"

// IsUpstreamCorruptedGzipRequestBody400 reports whether an upstream HTTP 400
// response indicates its JSON parser choked on raw gzip magic bytes (0x1f 0x8b).
func IsUpstreamCorruptedGzipRequestBody400(statusCode int, body []byte) bool {
	return isUpstreamCorruptedGzipRequestBody400(statusCode, body)
}

// isUpstreamCorruptedGzipRequestBody400 reports an upstream HTTP 400 whose JSON
// parser choked on raw gzip magic bytes (0x1f 0x8b). Because sub2api validates
// and serializes plaintext JSON before forwarding (and http_upstream_request_gzip
// transparently replays plaintext if this gateway compressed the request), a 400
// reporting 0x1f/0x8b JSON corruption means an upstream intermediary compressed
// the body without its backend gunzipping it. Never blame the client or disable
// the account; rotate immediately to the next eligible account.
func isUpstreamCorruptedGzipRequestBody400(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest || len(body) == 0 {
		return false
	}
	msg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	if msg == "" && !gjson.ValidBytes(body) {
		msg = strings.TrimSpace(string(body))
	}
	if msg == "" {
		return false
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "invalid character") &&
		(strings.Contains(lower, `\x1f`) || strings.Contains(lower, `\u001f`) || strings.IndexByte(lower, 0x1f) >= 0) {
		return true
	}
	if strings.Contains(lower, "decode byte 0x8b") {
		return true
	}
	if (strings.Contains(lower, "unexpected token") || strings.Contains(lower, "unexpected character")) &&
		(strings.Contains(lower, `\x1f`) || strings.Contains(lower, `\u001f`) || strings.IndexByte(lower, 0x1f) >= 0) {
		return true
	}
	return false
}

// Match the standard proxy error page, not arbitrary HTML resource errors or
// a JSON error whose message happens to contain HTML.
func isUpstreamRouteNotFound(statusCode int, body []byte) bool {
	if statusCode != http.StatusNotFound || !isHTMLResponse(body) {
		return false
	}
	page := strings.ToLower(string(body))
	return strings.Contains(page, "<title>404 not found</title>") &&
		strings.Contains(page, "<h1>404 not found</h1>") &&
		strings.Contains(page, "<center>nginx")
}

// ShouldFailoverUpstream reports whether the outcome should rotate accounts.
func ShouldFailoverUpstream(statusCode int, headers http.Header, body []byte, err error) bool {
	return ClassifyUpstreamFailure(statusCode, headers, body, err).Failover
}

// ShouldFailoverUpstreamResponse reports whether to rotate accounts for an HTTP
// outcome. Compat-400 (thinking / tool_use / anthropic-beta) stays behind
// failoverOn400; model_not_found failovers without that flag.
func ShouldFailoverUpstreamResponse(statusCode int, headers http.Header, body []byte, failoverOn400 bool) bool {
	class := ClassifyUpstreamFailure(statusCode, headers, body, nil)
	if class.Kind == UpstreamFailureCompat {
		return failoverOn400
	}
	return class.Failover
}

// PoolModeSameAccountRetry reports whether pool_mode may retry the same account.
func PoolModeSameAccountRetry(account *Account, statusCode int, headers http.Header, body []byte) bool {
	if account == nil || !account.IsPoolMode() || !account.IsPoolModeRetryableStatus(statusCode) {
		return false
	}
	if isUpstreamBillingAccountFrozen(body) || isUpstreamUsageLimitExhausted(body) {
		return false
	}
	class := ClassifyUpstreamFailure(statusCode, headers, body, nil)
	if class.Kind == UpstreamFailureAuth {
		return !isUpstreamBillingAccountFrozen(body)
	}
	return class.SameAccountRetry
}

func isCompat400Body(body []byte) bool {
	msg := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "anthropic-beta") ||
		strings.Contains(msg, "beta feature") ||
		strings.Contains(msg, "requires beta") {
		return true
	}
	if strings.Contains(msg, "thinking") || strings.Contains(msg, "thought_signature") {
		return true
	}
	if strings.Contains(msg, "tool_use") || strings.Contains(msg, "tool_result") {
		return true
	}
	return false
}
