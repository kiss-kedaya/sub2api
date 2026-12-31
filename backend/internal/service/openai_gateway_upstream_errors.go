package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

func logOpenAIInstructionsRequiredDebug(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	upstreamStatusCode int,
	upstreamMsg string,
	requestBody []byte,
	upstreamBody []byte,
) {
	msg := strings.TrimSpace(upstreamMsg)
	if !isOpenAIInstructionsRequiredError(upstreamStatusCode, msg, upstreamBody) {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	accountID := int64(0)
	accountName := ""
	if account != nil {
		accountID = account.ID
		accountName = strings.TrimSpace(account.Name)
	}

	userAgent := ""
	originator := ""
	if c != nil {
		userAgent = strings.TrimSpace(c.GetHeader("User-Agent"))
		originator = strings.TrimSpace(c.GetHeader("originator"))
	}

	fields := []zap.Field{
		zap.String("component", "service.openai_gateway"),
		zap.Int64("account_id", accountID),
		zap.String("account_name", accountName),
		zap.Int("upstream_status_code", upstreamStatusCode),
		zap.String("upstream_error_message", msg),
		zap.String("request_user_agent", userAgent),
		zap.Bool("codex_official_client_match", openai.IsCodexOfficialClientByHeaders(userAgent, originator)),
	}
	fields = appendCodexCLIOnlyRejectedRequestFields(fields, c, requestBody)

	logger.FromContext(ctx).With(fields...).Warn("OpenAI 上游返回 Instructions are required，已记录请求详情用于排查")
}

func isOpenAIInstructionsRequiredError(upstreamStatusCode int, upstreamMsg string, upstreamBody []byte) bool {
	if upstreamStatusCode != http.StatusBadRequest {
		return false
	}

	hasInstructionRequired := func(text string) bool {
		lower := strings.ToLower(strings.TrimSpace(text))
		if lower == "" {
			return false
		}
		if strings.Contains(lower, "instructions are required") {
			return true
		}
		if strings.Contains(lower, "required parameter: 'instructions'") {
			return true
		}
		if strings.Contains(lower, "required parameter: instructions") {
			return true
		}
		if strings.Contains(lower, "missing required parameter") && strings.Contains(lower, "instructions") {
			return true
		}
		return strings.Contains(lower, "instruction") && strings.Contains(lower, "required")
	}

	if hasInstructionRequired(upstreamMsg) {
		return true
	}
	if len(upstreamBody) == 0 {
		return false
	}

	errMsg := gjson.GetBytes(upstreamBody, "error.message").String()
	errMsgLower := strings.ToLower(strings.TrimSpace(errMsg))
	errCode := strings.ToLower(strings.TrimSpace(gjson.GetBytes(upstreamBody, "error.code").String()))
	errParam := strings.ToLower(strings.TrimSpace(gjson.GetBytes(upstreamBody, "error.param").String()))
	errType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(upstreamBody, "error.type").String()))

	if errParam == "instructions" {
		return true
	}
	if hasInstructionRequired(errMsg) {
		return true
	}
	if strings.Contains(errCode, "missing_required_parameter") && strings.Contains(errMsgLower, "instructions") {
		return true
	}
	if strings.Contains(errType, "invalid_request") && strings.Contains(errMsgLower, "instructions") && strings.Contains(errMsgLower, "required") {
		return true
	}

	return false
}

func isOpenAITransientProcessingError(upstreamStatusCode int, upstreamMsg string, upstreamBody []byte) bool {
	if upstreamStatusCode < http.StatusBadRequest {
		return false
	}

	hasOpenAIServerOverloadedCode := func(payload []byte) bool {
		code := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.code").String()))
		if code == "" {
			code = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.code").String()))
		}
		return code == "server_is_overloaded" || code == "slow_down" || code == "policy_capacity_unavailable"
	}

	if len(upstreamBody) > 0 && hasOpenAIServerOverloadedCode(upstreamBody) {
		return true
	}
	if isOpenAICapacityShedMessage(upstreamMsg) ||
		isOpenAICapacityShedMessage(gjson.GetBytes(upstreamBody, "error.message").String()) ||
		isOpenAICapacityShedMessage(gjson.GetBytes(upstreamBody, "response.error.message").String()) ||
		(!gjson.ValidBytes(upstreamBody) && isOpenAICapacityShedMessage(string(upstreamBody))) {
		return true
	}

	// Upstream deployments also emit "selected model is at capacity" on non-400
	// capacity statuses (429/500/502/503/529) in addition to 400.
	switch upstreamStatusCode {
	case http.StatusBadRequest,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		529:
		isAtCapacity := func(text string) bool {
			return strings.Contains(strings.ToLower(strings.TrimSpace(text)), "selected model is at capacity")
		}
		if isAtCapacity(upstreamMsg) {
			return true
		}
		if len(upstreamBody) > 0 {
			if isAtCapacity(gjson.GetBytes(upstreamBody, "error.message").String()) ||
				isAtCapacity(gjson.GetBytes(upstreamBody, "response.error.message").String()) ||
				isAtCapacity(gjson.GetBytes(upstreamBody, "message").String()) ||
				(!gjson.ValidBytes(upstreamBody) && isAtCapacity(string(upstreamBody))) {
				return true
			}
		}
	}
	if upstreamStatusCode != http.StatusBadRequest {
		return false
	}

	match := func(text string) bool {
		lower := strings.ToLower(strings.TrimSpace(text))
		if lower == "" {
			return false
		}
		if strings.Contains(lower, "an error occurred while processing your request") {
			return true
		}
		return strings.Contains(lower, "you can retry your request") &&
			strings.Contains(lower, "help.openai.com") &&
			strings.Contains(lower, "request id")
	}

	if match(upstreamMsg) {
		return true
	}
	if len(upstreamBody) == 0 {
		return false
	}
	if match(gjson.GetBytes(upstreamBody, "error.message").String()) {
		return true
	}
	if match(gjson.GetBytes(upstreamBody, "response.error.message").String()) ||
		match(gjson.GetBytes(upstreamBody, "message").String()) {
		return true
	}
	// A valid JSON error may echo arbitrary request content. Only its explicit
	// error fields are authoritative; scan the whole body only for non-JSON
	// providers that return a plain-text error response.
	return !gjson.ValidBytes(upstreamBody) && match(string(upstreamBody))
}

func isOpenAICapacityShedMessage(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	return strings.Contains(lower, "server is overloaded") ||
		strings.Contains(lower, "servers are overloaded") ||
		strings.Contains(lower, "servers are currently overloaded")
}

func isOpenAIRequestScopedCapacityShed(upstreamMsg string, upstreamBody []byte) bool {
	return isOpenAIUpstreamCapacityShedEvent(upstreamBody) ||
		isOpenAICapacityShedMessage(upstreamMsg) ||
		(!gjson.ValidBytes(upstreamBody) && isOpenAICapacityShedMessage(string(upstreamBody)))
}

const openAIRequestScopedRetryMaxDelay = 8 * time.Second

func openAICapacityShedAllowsSameAccountRetry(upstreamRetryAfter time.Duration) bool {
	return upstreamRetryAfter <= 0 || upstreamRetryAfter <= openAIRequestScopedRetryMaxDelay
}

func openAIRetryAfterBodyForStatus(statusCode int, responseBody []byte) []byte {
	// HTTP 429 JSON error bodies can carry account-level rate-limit reset durations
	// rather than request-scoped capacity-shed backoff hints; inspect headers only on 429.
	if statusCode == http.StatusTooManyRequests {
		return nil
	}
	return responseBody
}

func openAIRequestScopedRetryDelay(responseHeaders http.Header, responseBody []byte) time.Duration {
	delay, ok := parseUpstreamRetryAfterDelay(responseHeaders, responseBody)
	if !ok || delay <= 0 {
		return 0
	}
	if delay > openAIRequestScopedRetryMaxDelay {
		return openAIRequestScopedRetryMaxDelay
	}
	return delay
}

func isOpenAIContextWindowError(upstreamMsg string, upstreamBody []byte) bool {
	match := func(text string) bool {
		lower := strings.ToLower(strings.TrimSpace(text))
		if lower == "" {
			return false
		}
		if strings.Contains(lower, "context_too_large") || strings.Contains(lower, "context_length_exceeded") {
			return true
		}
		if strings.Contains(lower, "context window") &&
			(strings.Contains(lower, "is full") || strings.Contains(lower, "full")) {
			return true
		}
		if strings.Contains(lower, "maximum context length") || strings.Contains(lower, "max context length") {
			return true
		}
		hasExceeded := strings.Contains(lower, "exceed") || strings.Contains(lower, "too large") || strings.Contains(lower, "too long")
		if strings.Contains(lower, "context window") && hasExceeded {
			return true
		}
		if strings.Contains(lower, "context length") && hasExceeded {
			return true
		}
		return strings.Contains(lower, "token limit") &&
			strings.Contains(lower, "context") &&
			hasExceeded
	}

	if match(upstreamMsg) {
		return true
	}
	if len(upstreamBody) == 0 {
		return false
	}
	for _, path := range []string{
		"error.message",
		"response.error.message",
		"message",
		"error.code",
		"response.error.code",
		"code",
	} {
		if match(gjson.GetBytes(upstreamBody, path).String()) {
			return true
		}
	}
	// Do not let echoed request content in a structured JSON error change the
	// retry/client-status classification. Plain-text upstream errors remain
	// supported by scanning the whole body only when it is not valid JSON.
	return !gjson.ValidBytes(upstreamBody) && match(string(upstreamBody))
}

// isOpenAIAccountScheduleOverloadFailure reports whether err is a retryable
// upstream overload that should temporarily escape active sticky sessions.
// Only HTTP 503/529 or an explicit server_is_overloaded capacity-shed body
// qualify; request-level failures (400/401/403/429, context window, ...) must
// not poison account stickiness.
func isOpenAIAccountScheduleOverloadFailure(err error) bool {
	if err == nil {
		return false
	}
	var failoverErr *UpstreamFailoverError
	if !errors.As(err, &failoverErr) || failoverErr == nil {
		return false
	}
	switch failoverErr.StatusCode {
	case http.StatusServiceUnavailable, 529:
		return true
	}
	return failoverErr.IsOpenAICapacityShed()
}

// ErrOpenAIInvalidEncryptedContent marks an upstream 400 caused by replayed
// encrypted content that the selected account cannot hydrate (typically items
// minted by another account in a multi-account pool). The rejection describes the
// request payload, not account health, so callers must not record it as an
// account scheduling failure.
var ErrOpenAIInvalidEncryptedContent = errors.New("openai invalid encrypted content")

// IsOpenAIInvalidEncryptedContentError reports whether err is the request-scoped
// invalid_encrypted_content failure returned after same-account recovery was
// exhausted.
func IsOpenAIInvalidEncryptedContentError(err error) bool {
	return errors.Is(err, ErrOpenAIInvalidEncryptedContent)
}

// openAIEncryptedContentHydrationFailedMessage recognizes upstream 400 text that
// reports unhydratable replayed ciphertext even when the structured code is
// absent ("... encrypted content hydration failed ...").
func openAIEncryptedContentHydrationFailedMessage(message string) bool {
	lower := strings.ToLower(strings.TrimSpace(message))
	if lower == "" || !strings.Contains(lower, "hydration failed") {
		return false
	}
	return strings.Contains(lower, "encrypted content") || strings.Contains(lower, "encrypted_content")
}

func isOpenAIInvalidEncryptedContentError(statusCode int, upstreamMsg string, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusConflict {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(extractUpstreamErrorCode(body)))
	msg := strings.TrimSpace(upstreamMsg)
	if msg == "" {
		msg = strings.TrimSpace(extractUpstreamErrorMessage(body))
	}
	lowerMsg := strings.ToLower(msg)
	// Multi-pool upstream relays can reject cross-account encrypted agent items
	// with HTTP 409 (or 400) when the original encrypted item owner is
	// unavailable or conflicting across accounts.
	if isOpenAIEncryptedAgentOwnerConflictError(code, lowerMsg) {
		return true
	}
	if statusCode != http.StatusBadRequest {
		return false
	}
	if code == "invalid_encrypted_content" {
		return true
	}
	if code == "thinking_signature_invalid" {
		return strings.Contains(lowerMsg, "encrypted content") &&
			(strings.Contains(lowerMsg, "could not be verified") || strings.Contains(lowerMsg, "could not be decrypted"))
	}
	if openAIEncryptedContentHydrationFailedMessage(lowerMsg) {
		return true
	}
	if isOpenAIInvalidEncryptedReasoningMessage(lowerMsg) {
		return true
	}
	return isOpenAIAccountBoundHistoryMessage(lowerMsg)
}

func isOpenAIEncryptedAgentOwnerConflictError(code, lowerMsg string) bool {
	if code == "encrypted_agent_recovery_owner_unavailable" {
		return true
	}
	return strings.Contains(lowerMsg, "encrypted agent owner is currently unavailable") ||
		strings.Contains(lowerMsg, "encrypted agent items have conflicting compatible owners")
}

// isOpenAIAccountBoundHistoryMessage recognizes upstream 400 rejections caused
// by account-bound encrypted history items produced by another account/pool.
// When the payload carries encrypted reasoning/compaction items, single-attempt
// recovery strips them cleanly; when no encrypted items exist (e.g. pure
// file_id reference), recovery is a no-op and the original 400 is preserved.
func isOpenAIAccountBoundHistoryMessage(lowerMsg string) bool {
	return strings.Contains(lowerMsg, "account-bound history")
}

// isOpenAIInvalidEncryptedReasoningMessage 识别部分 OpenAI 兼容上游（如第三方
// Responses 中转）不带 error.code、仅以 message 表达的密文失效错误，例如
// {"error":{"message":"invalid encrypted reasoning"}}。语义与 invalid_encrypted_content 相同。
func isOpenAIInvalidEncryptedReasoningMessage(msg string) bool {
	return strings.Contains(strings.ToLower(msg), "invalid encrypted reasoning")
}

// isOpenAINonBillableRequestError identifies deterministic request failures
// which can arrive as a HTTP-200 response.failed/error event with a usage
// object attached. Those tokens describe a rejected request, not accepted
// model work, so the usage row remains visible but its cost must be zero.
// Policy/cyber failures are deliberately excluded by the caller before this
// helper is used because those may represent provider-side processing.
func isOpenAINonBillableRequestError(upstreamMsg string, upstreamBody []byte) bool {
	if isOpenAIContextWindowError(upstreamMsg, upstreamBody) {
		return true
	}
	texts := []string{upstreamMsg}
	if len(upstreamBody) > 0 {
		if gjson.ValidBytes(upstreamBody) {
			for _, path := range []string{
				"error.message", "response.error.message", "message",
				"error.code", "response.error.code", "code",
			} {
				if value := strings.TrimSpace(gjson.GetBytes(upstreamBody, path).String()); value != "" {
					texts = append(texts, value)
				}
			}
		} else {
			texts = append(texts, string(upstreamBody))
		}
	}
	combined := strings.ToLower(strings.Join(texts, " "))
	if !strings.Contains(combined, "thinking") || !strings.Contains(combined, "budget_tokens") {
		return false
	}
	if isThinkingBudgetConstraintError(combined) {
		return true
	}
	return strings.Contains(combined, "less than max_tokens") ||
		strings.Contains(combined, "less than max tokens") ||
		strings.Contains(combined, "must be less")
}

// openAIExplicitUpstreamError inspects only the provider's envelope, never generated
// client errors or echoed output. Callers on streaming paths reuse their parsed root.
func openAIExplicitUpstreamError(root gjson.Result, eventType string) bool {
	// A failure is announced by an error key or by an "error"/"failed" value
	// (type, status, finish_reason); a delta that holds none of those words
	// cannot be one, which spares nine scans of every chunk of a normal answer.
	if eventType != "error" && eventType != "response.failed" &&
		!jsonMayContainText(root.Raw, "error") && !jsonMayContainText(root.Raw, "failed") {
		return false
	}
	return openAIExplicitUpstreamErrorUnfiltered(root, eventType)
}

func openAIExplicitUpstreamErrorUnfiltered(root gjson.Result, eventType string) bool {
	if strings.EqualFold(root.Get("error.code").String(), "cyber_policy") ||
		strings.EqualFold(root.Get("response.error.code").String(), "cyber_policy") {
		return false
	}
	if openAIUpstreamFailureMarked(root, eventType) {
		return true
	}
	for _, path := range []string{"error", "response.error"} {
		if openAIErrorValuePresent(root.Get(path)) {
			return true
		}
	}
	return false
}

// openAIUpstreamFailureMarked takes precedence over any accompanying output.
func openAIUpstreamFailureMarked(root gjson.Result, eventType string) bool {
	if eventType == "error" || eventType == "response.failed" ||
		root.Get("type").String() == "error" || root.Get("type").String() == "response.failed" ||
		root.Get("status").String() == "failed" || root.Get("response.status").String() == "failed" {
		return true
	}
	for _, choice := range root.Get("choices").Array() {
		if choice.Get("finish_reason").String() == "error" {
			return true
		}
	}
	return false
}

// openAIResponsesSuccessTerminal is the only frame that withdraws an earlier
// provider error: a completed/done terminal that is not itself marked failed.
func openAIResponsesSuccessTerminal(root gjson.Result, eventType string) bool {
	return (eventType == "response.completed" || eventType == "response.done") && !openAIUpstreamFailureMarked(root, eventType)
}

// openAIBufferedUpstreamError ignores relay notes only beside a real JSON answer;
// explicit failure markers still win, and streaming callers must not use this exception.
func openAIBufferedUpstreamError(root gjson.Result, eventType string) bool {
	if !openAIExplicitUpstreamError(root, eventType) {
		return false
	}
	if openAIUpstreamFailureMarked(root, eventType) {
		return true
	}
	response := root.Get("response")
	if !response.IsObject() {
		response = root
	}
	if response.Get("status").String() == "completed" && len(response.Get("output").Array()) > 0 {
		return false
	}
	for _, choice := range root.Get("choices").Array() {
		message := choice.Get("message")
		if strings.TrimSpace(extractTextFromContentRaw(message.Get("content"))) != "" ||
			strings.TrimSpace(message.Get("reasoning_content").String()) != "" ||
			strings.TrimSpace(message.Get("reasoning").String()) != "" {
			return false
		}
		if chatMessageHasImageOutput(message) {
			return false
		}
		for _, call := range message.Get("tool_calls").Array() {
			if strings.TrimSpace(call.Get("function.name").String()) != "" {
				return false
			}
		}
		if strings.TrimSpace(message.Get("function_call.name").String()) != "" {
			return false
		}
	}
	return true
}

// chatMessageHasImageOutput distinguishes a delivered image from an empty placeholder.
func chatMessageHasImageOutput(message gjson.Result) bool {
	for _, field := range []string{"content", "images"} {
		for _, part := range message.Get(field).Array() {
			url := part.Get("image_url.url")
			if url.Type == gjson.String && strings.TrimSpace(url.Str) != "" {
				return true
			}
		}
	}
	return false
}

// openAIErrorValuePresent reports whether an "error" field carries anything: a
// non-blank string, or an object with at least one member. Relays attach
// placeholders such as {}, { } or null to successful answers, and how the empty
// object is spelled must not decide whether the answer is free.
func openAIErrorValuePresent(value gjson.Result) bool {
	if value.Type == gjson.String {
		return strings.TrimSpace(value.String()) != ""
	}
	if !value.IsObject() {
		return false
	}
	present := false
	value.ForEach(func(_, _ gjson.Result) bool {
		present = true
		return false
	})
	return present
}

func (s *OpenAIGatewayService) shouldFailoverUpstreamError(statusCode int) bool {
	return ShouldFailoverUpstream(statusCode, nil, nil, nil)
}

func (s *OpenAIGatewayService) shouldFailoverUpstreamResponse(statusCode int, headers http.Header, body []byte) bool {
	failoverOn400 := s != nil && s.cfg != nil && s.cfg.Gateway.FailoverOn400
	return ShouldFailoverUpstreamResponse(statusCode, headers, body, failoverOn400)
}

func (s *OpenAIGatewayService) shouldFailoverOpenAIUpstreamResponse(account *Account, statusCode int, upstreamMsg string, upstreamBody []byte) bool {
	return s.shouldFailoverOpenAIUpstreamResponseForContext(context.Background(), account, statusCode, upstreamMsg, upstreamBody)
}

func (s *OpenAIGatewayService) shouldFailoverOpenAIUpstreamResponseForContext(ctx context.Context, account *Account, statusCode int, upstreamMsg string, upstreamBody []byte) bool {
	// cyber_policy is request-scoped even when an intermediary wraps the
	// provider response in a retryable 5xx status. Never punish or rotate the
	// selected credential for it.
	if hit, _, _ := detectOpenAICyberPolicy(upstreamBody); hit {
		return false
	}
	if isClaudeSafeguardForAccount(account, statusCode, upstreamBody) {
		return false
	}
	if isOpenAIUpstreamSafetyRefusal(statusCode, upstreamBody) {
		return false
	}
	if isOpenAIContextWindowError(upstreamMsg, upstreamBody) {
		return false
	}
	if isOpenAIInvalidEncryptedContentError(statusCode, upstreamMsg, upstreamBody) {
		return false
	}
	if isOpenAICapabilityMismatchUpstreamErrorForContext(ctx, statusCode, upstreamBody) ||
		isOpenAISIWCSearchIncompleteError(statusCode, upstreamBody) ||
		isOpenAICodexUpstreamRelayRouteError(statusCode, upstreamBody) {
		// Mirror UpstreamFailureModelMissing: bare single-account callers
		// without an account repository keep the direct upstream error, while
		// managed gateway instances rotate to another account without
		// penalizing healthy subscription-sharing or relay accounts.
		return s != nil && s.accountRepo != nil && (account == nil || account.Platform != PlatformGrok)
	}
	if isOpenAIDeterministicClientErrorMessage(upstreamMsg, upstreamBody) {
		return false
	}
	if isOpenAIHTTPUpstreamAccessStateError(statusCode, upstreamMsg, upstreamBody) ||
		isOpenAIStrongSessionRequiredError(upstreamBody) {
		return true
	}
	if isOpenAIRequestBodyTooLargeError(statusCode, upstreamMsg, upstreamBody) {
		return true
	}
	class := ClassifyUpstreamFailure(statusCode, nil, upstreamBody, nil)
	if class.Kind == UpstreamFailureModelMissing {
		// A bare forwarding service has no account-selection owner to consume a
		// failover sentinel. In that mode (used by direct/single-account callers),
		// preserve the deterministic upstream 400 instead of returning an unwritten
		// retry signal. Managed gateway instances always have an account repository;
		// their handler can exclude this account and actually select another one.
		return s != nil && s.accountRepo != nil && account != nil && account.IsOpenAICompatible()
	}
	if class.Kind == UpstreamFailureCompat {
		return s != nil && s.cfg != nil && s.cfg.Gateway.FailoverOn400
	}
	if class.Failover {
		return true
	}
	return isOpenAITransientProcessingError(statusCode, upstreamMsg, upstreamBody)
}

func isOpenAICompatibleModelNotFound400(respBody []byte) bool {
	return isOpenAICompatibleModelNotFoundBody(respBody)
}

func isOpenAICompatibleModelNotFoundBody(respBody []byte) bool {
	code := strings.TrimSpace(extractUpstreamErrorCode(respBody))
	if code != "" {
		return strings.EqualFold(code, "model_not_found") ||
			strings.EqualFold(code, "model_not_available") ||
			strings.EqualFold(code, "deploymentnotfound") ||
			strings.EqualFold(code, "deployment_not_found")
	}

	msg := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
	if msg == "" && !gjson.ValidBytes(respBody) {
		msg = strings.ToLower(strings.TrimSpace(string(respBody)))
	}
	return isOpenAIModelAvailabilityOrMissingMessage(msg)
}

func isOpenAIModelAvailabilityOrMissingMessage(lower string) bool {
	if lower == "" {
		return false
	}
	for _, phrase := range []string{
		"unknown provider for model",
		"unknown model",
		"model not found",
		"model does not exist",
		"model is unavailable",
		"model is not available",
		"model is unsupported",
		"model is not supported",
		"unsupported model",
		"is not supported by any configured account",
		"no available channel for model",
		"no available channels for model",
		"no available account for model",
		"no available accounts for model",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	if strings.Contains(lower, "无可用渠道") && (strings.Contains(lower, "模型") || strings.Contains(lower, "model")) {
		return true
	}
	if subject, ok := trimLeadingModelSubject(lower); ok {
		if strings.Contains(subject, " does not exist") ||
			strings.Contains(subject, " was not found") ||
			strings.Contains(subject, " not found") ||
			strings.Contains(subject, " is unavailable") ||
			strings.Contains(subject, " is not available") {
			return true
		}
		if (strings.HasPrefix(subject, `"`) || strings.HasPrefix(subject, `'`) || strings.HasPrefix(subject, "`")) &&
			(strings.Contains(subject, " is not supported") || strings.Contains(subject, " is unsupported")) {
			return true
		}
	}
	return false
}

func trimLeadingModelSubject(lower string) (string, bool) {
	switch {
	case strings.HasPrefix(lower, "the requested model "):
		return strings.TrimSpace(strings.TrimPrefix(lower, "the requested model ")), true
	case strings.HasPrefix(lower, "requested model "):
		return strings.TrimSpace(strings.TrimPrefix(lower, "requested model ")), true
	case strings.HasPrefix(lower, "the model "):
		return strings.TrimSpace(strings.TrimPrefix(lower, "the model ")), true
	case strings.HasPrefix(lower, "model "):
		return strings.TrimSpace(strings.TrimPrefix(lower, "model ")), true
	default:
		return "", false
	}
}

// IsOpenAICompatibleModelNotFound400 reports whether an OpenAI-compatible 400
// is an account-specific missing-model response eligible for failover.
func IsOpenAICompatibleModelNotFound400(respBody []byte) bool {
	return isOpenAICompatibleModelNotFound400(respBody)
}

// OpenAIRequestBodyTooLargeClientMessage is the fixed downstream message used
// after all account-specific request body limit failovers are exhausted.
const OpenAIRequestBodyTooLargeClientMessage = "Request payload is too large"

const openAIRequestBodyTooLargeReason = GatewayFailureReason("openai_request_body_too_large")

func openAIStructuredUpstreamErrorCodeMatches(body []byte, expected string) bool {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return false
	}
	for _, path := range []string{"error.code", "response.error.code", "detail.code", "code"} {
		value := gjson.GetBytes(body, path)
		if value.Type == gjson.String && strings.EqualFold(strings.TrimSpace(value.Str), expected) {
			return true
		}
	}
	return false
}

func isOpenAISubscriptionSharingUnsupportedCapabilityError(statusCode int, body []byte) bool {
	if isOpenAIUnsupportedVideoReadToolError(statusCode, body) {
		return true
	}
	if statusCode != http.StatusBadRequest {
		return false
	}
	if openAIStructuredUpstreamErrorCodeMatches(body, "subscription_sharing_unsupported_capability") ||
		openAIStructuredUpstreamErrorCodeMatches(body, "codex_unsupported_capability") {
		return true
	}
	if openAIStructuredUpstreamErrorCodeMatches(body, "unsupported_parameter") {
		msg := strings.ToLower(ExtractOpenAISIWCUpstreamErrorMessage(body))
		if strings.Contains(msg, "codex oauth channel") || strings.Contains(msg, "subscription sharing") {
			return true
		}
	}
	if openAIStructuredUpstreamErrorCodeMatches(body, "bad_request") {
		msg := strings.ToLower(strings.TrimSpace(ExtractOpenAISIWCUpstreamErrorMessage(body)))
		if msg == "invalid configuration_update reasoning.effort" {
			return true
		}
	}
	return false
}

// IsOpenAIUnsupportedVideoReadToolError reports whether an OpenAI upstream HTTP
// 400/422 JSON error explicitly rejects the native Responses video_read tool.
func IsOpenAIUnsupportedVideoReadToolError(statusCode int, body []byte) bool {
	return isOpenAIUnsupportedVideoReadToolError(statusCode, body)
}

// IsOpenAIUnsupportedVideoReadToolErrorForContext mirrors
// IsOpenAIUnsupportedVideoReadToolError and additionally handles context-scoped
// rejections when the request carried video_read:
//   - server-only relays rejecting execution:"client"
//   - structured code:"unsupported_tool_type" with a generic message on a
//     video_read-only request (no other unknown hosted tools in the request).
func IsOpenAIUnsupportedVideoReadToolErrorForContext(ctx context.Context, statusCode int, body []byte) bool {
	return isOpenAIUnsupportedVideoReadToolErrorForContext(ctx, statusCode, body)
}

func isOpenAIUnsupportedVideoReadToolErrorForContext(ctx context.Context, statusCode int, body []byte) bool {
	if isOpenAIUnsupportedVideoReadToolError(statusCode, body) {
		return true
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	if reqMask&OpenAISIWCCapabilityVideoReadClient != 0 && IsOpenAIClientVideoReadServerOnlyError(statusCode, body) {
		return true
	}
	if reqMask&(OpenAISIWCCapabilityVideoRead|OpenAISIWCCapabilityVideoReadClient) != 0 &&
		reqMask&OpenAISIWCCapabilityHostedTools == 0 &&
		isOpenAIGenericUnsupportedToolTypeError(statusCode, body) {
		return true
	}
	return false
}

func isOpenAIVideoReadErrorTypeAllowed(errType string) bool {
	switch errType {
	case "",
		"invalid_request_error",
		"bad_request",
		"bad_request_error",
		"invalid_request",
		"upstream_error",
		"api_error",
		"new_api_error",
		"one_api_error",
		"unsupported_tool_type":
		return true
	default:
		return false
	}
}

func isOpenAIIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func openAIStringHasExactToken(s, token string) bool {
	if s == "" || token == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(s[start:], token)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(token)
		leftOK := pos == 0 || !isOpenAIIdentByte(s[pos-1])
		rightOK := end == len(s) || !isOpenAIIdentByte(s[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func stripOpenAIRelayErrorPrefix(lower string) string {
	s := strings.TrimSpace(lower)
	for range 2 {
		if strings.HasPrefix(s, "[") {
			if closeIdx := strings.IndexByte(s, ']'); closeIdx > 1 && closeIdx <= 48 {
				s = strings.TrimSpace(s[closeIdx+1:])
				s = strings.TrimLeft(s, ":- ")
				continue
			}
		}
		trimmed := false
		for _, pfx := range []string{"upstream error:", "bad request:", "invalid request:", "error:"} {
			if strings.HasPrefix(s, pfx) {
				s = strings.TrimSpace(s[len(pfx):])
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	return s
}

func openAIVideoReadAfterPrefix(msg, prefix string) bool {
	if !strings.HasPrefix(msg, prefix) {
		return false
	}
	rest := strings.TrimSpace(msg[len(prefix):])
	rest = strings.TrimLeft(rest, `"'`+"`")
	if !strings.HasPrefix(rest, "video_read") {
		return false
	}
	if len(rest) == len("video_read") {
		return true
	}
	return !isOpenAIIdentByte(rest[len("video_read")])
}

func isOpenAIGenericUnsupportedToolTypeError(statusCode int, body []byte) bool {
	if (statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity) || len(body) == 0 || !gjson.ValidBytes(body) {
		return false
	}
	errType := strings.ToLower(strings.TrimSpace(openAISIWCErrorType(body)))
	if !isOpenAIVideoReadErrorTypeAllowed(errType) {
		return false
	}
	errCode := strings.ToLower(strings.TrimSpace(openAISIWCFirstJSONString(body, "error.code", "response.error.code", "detail.code", "code")))
	if errCode != "unsupported_tool_type" {
		return false
	}
	msg := stripOpenAIRelayErrorPrefix(strings.ToLower(strings.TrimSpace(ExtractOpenAISIWCUpstreamErrorMessage(body))))
	trimmed := strings.TrimRight(msg, ".! :")
	switch trimmed {
	case "",
		"unsupported tool type",
		"unsupported tool",
		"invalid tool type",
		"tool type is not supported",
		"tool type not supported",
		"this tool type is not supported",
		"不支持该工具类型",
		"不支持的工具类型":
		return true
	default:
		return false
	}
}

// isOpenAIUnsupportedVideoReadToolError reports whether an OpenAI upstream HTTP
// 400/422 JSON error explicitly rejects the native Responses video_read tool
// ("Unsupported tool type: video_read", "This route does not support video_read.",
// relay-wrapped unsupported_tool_type / video_read_not_supported, or Responses
// tools enum invalid_value for video_read), allowing managed gateways to record
// the capability gap and fail over to an upstream that supports native video_read.
func isOpenAIUnsupportedVideoReadToolError(statusCode int, body []byte) bool {
	if (statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity) || len(body) == 0 || !gjson.ValidBytes(body) {
		return false
	}
	errType := strings.ToLower(strings.TrimSpace(openAISIWCErrorType(body)))
	if !isOpenAIVideoReadErrorTypeAllowed(errType) {
		return false
	}
	errCode := strings.ToLower(strings.TrimSpace(openAISIWCFirstJSONString(body, "error.code", "response.error.code", "detail.code", "code")))
	if errCode == "video_read_not_supported" {
		return true
	}
	rawMsg := strings.ToLower(strings.TrimSpace(ExtractOpenAISIWCUpstreamErrorMessage(body)))
	if strings.Contains(rawMsg, "expected one server video_read tool") {
		return false
	}
	msg := stripOpenAIRelayErrorPrefix(rawMsg)
	trimmedMsg := strings.TrimRight(msg, ".! ")
	if trimmedMsg == "this route does not support video_read" ||
		trimmedMsg == "this route does not support 'video_read'" ||
		trimmedMsg == `this route does not support "video_read"` ||
		trimmedMsg == "video_read is not supported" ||
		trimmedMsg == "video_read is not supported on this route" ||
		trimmedMsg == "video_read is not supported on this channel" ||
		trimmedMsg == "video_read is not supported by this model" ||
		trimmedMsg == "video_read is not supported for this model" ||
		trimmedMsg == "video_read is not enabled on this channel" ||
		trimmedMsg == "video_read tool is not supported" ||
		trimmedMsg == "video_read tool is not supported on this route" ||
		trimmedMsg == "video_read tool is not supported on this channel" ||
		strings.Contains(trimmedMsg, "video_read requires an openai oauth") {
		return true
	}
	for _, prefix := range []string{
		"unsupported tool type:",
		"unsupported tool type ",
		"unsupported tool:",
		"unsupported tool ",
		"invalid tool type:",
		"invalid tool type ",
		"this route does not support ",
		"this channel does not support ",
		"this model does not support ",
		"the model does not support ",
	} {
		if openAIVideoReadAfterPrefix(msg, prefix) {
			return true
		}
	}
	for _, prefix := range []string{"tool type ", "tool "} {
		if openAIVideoReadAfterPrefix(msg, prefix) &&
			(strings.Contains(msg, "not supported") || strings.Contains(msg, "unsupported") || strings.Contains(msg, "not enabled") || strings.Contains(msg, "disabled")) &&
			!strings.Contains(msg, "compaction") {
			return true
		}
	}
	if strings.HasPrefix(trimmedMsg, "不支持") && openAIStringHasExactToken(trimmedMsg, "video_read") {
		return true
	}
	errParam := strings.ToLower(strings.TrimSpace(openAISIWCFirstJSONString(body, "error.param", "response.error.param", "detail.param", "param")))
	if errCode == "unsupported_tool_type" &&
		(openAIStringHasExactToken(msg, "video_read") || openAIStringHasExactToken(errParam, "video_read")) &&
		!strings.Contains(msg, "prompt echoed") {
		return true
	}
	if errCode == "invalid_value" &&
		(errParam == "tools" || strings.HasPrefix(errParam, "tools[") || strings.HasPrefix(errParam, "tools.")) &&
		openAIInvalidValueRejectedVideoRead(msg) {
		return true
	}
	return false
}

func openAIInvalidValueRejectedVideoRead(msg string) bool {
	rest, ok := strings.CutPrefix(msg, "invalid value")
	if !ok {
		return false
	}
	for _, cutoff := range []string{
		"supported values",
		"allowed values",
		"valid values",
		"available values",
		"must be one of",
		"expected one of",
		"expected:",
	} {
		if idx := strings.Index(rest, cutoff); idx >= 0 {
			rest = rest[:idx]
		}
	}
	checkLeadingVideoRead := func(candidate string) bool {
		candidate = strings.TrimLeft(candidate, ": \t'\"`")
		if !strings.HasPrefix(candidate, "video_read") {
			return false
		}
		after := candidate[len("video_read"):]
		return after == "" || !isOpenAIIdentByte(after[0])
	}
	if checkLeadingVideoRead(rest) {
		return true
	}
	if strings.HasPrefix(strings.TrimLeft(rest, " \t"), "for ") {
		if colon := strings.IndexByte(rest, ':'); colon >= 0 {
			return checkLeadingVideoRead(rest[colon+1:])
		}
	}
	return false
}

// IsOpenAIClientVideoReadServerOnlyError reports whether an OpenAI upstream
// HTTP 400/422 JSON error rejected a client-execution video_read request because
// the upstream only supports the hosted server-side video_read subset (for
// example, an older sub2api relay prior to upstream PR #9761). Callers MUST
// gate this strictly on requests carrying OpenAISIWCCapabilityVideoReadClient
// so invalid server-mode requests (such as stream:true or tool_choice) preserve
// their validation error without changing account capability state.
func IsOpenAIClientVideoReadServerOnlyError(statusCode int, body []byte) bool {
	if (statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity) || len(body) == 0 || !gjson.ValidBytes(body) {
		return false
	}
	errType := strings.ToLower(strings.TrimSpace(openAISIWCErrorType(body)))
	if !isOpenAIVideoReadErrorTypeAllowed(errType) {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(ExtractOpenAISIWCUpstreamErrorMessage(body)))
	return strings.Contains(msg, "expected one server video_read tool")
}

// IsOpenAIUnsupportedAudioInputError reports whether an OpenAI upstream
// 400/422 JSON error explicitly rejects audio inputs as an unsupported model
// or route capability (as opposed to client audio size/format/decode errors).
func IsOpenAIUnsupportedAudioInputError(statusCode int, body []byte) bool {
	return isOpenAIUnsupportedAudioInputError(statusCode, body)
}

func isOpenAIUnsupportedAudioInputError(statusCode int, body []byte) bool {
	if (statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity) || len(body) == 0 || !gjson.ValidBytes(body) {
		return false
	}
	errType := strings.ToLower(strings.TrimSpace(openAISIWCErrorType(body)))
	if errType != "" && errType != "invalid_request_error" && errType != "bad_request" {
		return false
	}
	errCode := strings.ToLower(strings.TrimSpace(openAISIWCFirstJSONString(body, "error.code", "response.error.code", "detail.code", "code")))
	switch errCode {
	case "audio_not_supported",
		"audio_input_not_supported",
		"unsupported_audio_input":
		return true
	case "invalid_audio",
		"invalid_audio_format",
		"invalid_audio_data",
		"audio_too_long",
		"audio_too_large",
		"audio_too_short",
		"missing_audio_sample_rate",
		"content_policy_violation",
		"context_length_exceeded",
		"missing_required_parameter",
		"invalid_value":
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(ExtractOpenAISIWCUpstreamErrorMessage(body)))
	if msg == "" {
		return false
	}
	// Exclude client-side bad audio / duration / size / format / parameter errors.
	for _, clientErr := range []string{
		"too long",
		"too large",
		"too short",
		"audio_too_large",
		"audio_too_short",
		"invalid_audio_data",
		"missing_audio_sample_rate",
		"audio output",
		"audio format",
		"exceeds",
		"corrupt",
		"decode",
		"invalid audio",
		"invalid_audio",
		"unsupported audio format",
		"supported audio formats",
		"mime type",
		"base64",
		"missing required parameter",
		"could not download",
		"failed to download",
		"downloading audio",
	} {
		if strings.Contains(msg, clientErr) {
			return false
		}
	}
	for _, prefix := range []string{
		"audio input is not supported",
		"audio input not supported",
		"audio inputs are not supported",
		"input_audio is not supported",
		"audio content is not supported",
		"this route does not support audio",
		"this route does not support input_audio",
		"this model does not support audio",
		"this model does not support input_audio",
		"the model does not support audio",
		"the model does not support input_audio",
	} {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	if strings.HasPrefix(msg, "model ") &&
		(strings.Contains(msg, "does not support audio") || strings.Contains(msg, "does not support input_audio")) {
		return true
	}
	for _, zhPrefix := range []string{
		"当前模型不支持音频输入",
		"该模型不支持音频输入",
		"此模型不支持音频输入",
		"模型不支持音频输入",
		"当前接口不支持音频输入",
		"当前路由不支持音频输入",
		"当前渠道不支持音频输入",
		"不支持音频输入",
	} {
		if strings.HasPrefix(msg, zhPrefix) {
			return true
		}
	}
	return false
}

// isOpenAICodexUpstreamRelayRouteError reports whether an OpenAI upstream HTTP
// 400 carries a structured Codex relay routing/session/account-eligibility code
// (such as codex_upstream_route_unavailable or codex_root_account_wait_timeout).
// These errors describe upstream relay state rather than an invalid client
// payload, so managed gateways should fail over to another account and never
// leak upstream admin guidance to downstream users.
func isOpenAICodexUpstreamRelayRouteError(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest {
		return false
	}
	for _, code := range []string{
		"codex_upstream_route_unavailable",
		"codex_root_account_wait_timeout",
		"codex_session_continuity_ownership_unavailable",
		"codex_session_identity_unavailable",
		"codex_user_not_eligible",
	} {
		if openAIStructuredUpstreamErrorCodeMatches(body, code) {
			return true
		}
	}
	return false
}

// IsOpenAICodexUpstreamRelayRouteError exposes the structured Codex relay
// route/session error classifier for tests and handlers.
func IsOpenAICodexUpstreamRelayRouteError(statusCode int, body []byte) bool {
	return isOpenAICodexUpstreamRelayRouteError(statusCode, body)
}

// IsOpenAISubscriptionSharingUnsupportedCapabilityError reports whether an
// OpenAI upstream 400 is a structured subscription-sharing (SIWC) / Codex
// capability rejection eligible for account failover.
func IsOpenAISubscriptionSharingUnsupportedCapabilityError(statusCode int, body []byte) bool {
	return isOpenAISubscriptionSharingUnsupportedCapabilityError(statusCode, body)
}

func isOpenAISIWCSearchIncompleteError(statusCode int, body []byte) bool {
	return statusCode == http.StatusFailedDependency &&
		(openAIStructuredUpstreamErrorCodeMatches(body, "siwc_search_incomplete") ||
			openAIStructuredUpstreamErrorCodeMatches(body, "codex_search_incomplete"))
}

func openAISIWCFirstJSONString(body []byte, paths ...string) string {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ""
	}
	for _, path := range paths {
		value := gjson.GetBytes(body, path)
		if value.Type == gjson.String {
			if trimmed := strings.TrimSpace(value.Str); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

// ExtractOpenAISIWCUpstreamErrorMessage extracts an error message from any
// envelope accepted by the SIWC classifier (error, response.error, detail, or
// top-level message).
func ExtractOpenAISIWCUpstreamErrorMessage(body []byte) string {
	if msg := openAISIWCFirstJSONString(body, "error.message", "response.error.message", "detail.message", "message"); msg != "" {
		return msg
	}
	return strings.TrimSpace(extractUpstreamErrorMessage(body))
}

// ExtractOpenAISIWCUpstreamErrorCode extracts the structured error code from
// any envelope accepted by the SIWC classifier, falling back to fallbackCode.
func ExtractOpenAISIWCUpstreamErrorCode(body []byte, fallbackCode string) string {
	if code := openAISIWCFirstJSONString(body, "error.code", "response.error.code", "detail.code", "code"); code != "" {
		return code
	}
	return strings.TrimSpace(fallbackCode)
}

// openAISIWCErrorType extracts the error category from an SIWC/upstream JSON
// error envelope, ignoring SSE event discriminators ("response.failed", "error")
// carried on the top-level "type" field.
func openAISIWCErrorType(body []byte) string {
	errType := openAISIWCFirstJSONString(body, "error.type", "response.error.type", "detail.type", "type")
	if strings.EqualFold(errType, "response.failed") || strings.EqualFold(errType, "error") {
		return ""
	}
	return errType
}

// NormalizeOpenAISIWCClientErrorBody normalizes accepted SIWC envelopes
// (response.error.*, detail.*, top-level code/message) into the standard
// {"error":{...}} shape so WriteOpenAIUpstreamClientError preserves code,
// type, param, and message cleanly while leaving standard error envelopes as-is.
func NormalizeOpenAISIWCClientErrorBody(body []byte, fallbackCode, fallbackType string) []byte {
	if len(body) > 0 && gjson.ValidBytes(body) {
		if codeVal := gjson.GetBytes(body, "error.code"); codeVal.Type == gjson.String && strings.TrimSpace(codeVal.Str) != "" {
			return body
		}
	}
	code := openAISIWCFirstJSONString(body, "error.code", "response.error.code", "detail.code", "code")
	if code == "" {
		code = strings.TrimSpace(fallbackCode)
	}
	errType := openAISIWCErrorType(body)
	if errType == "" {
		errType = strings.TrimSpace(fallbackType)
	}
	message := ExtractOpenAISIWCUpstreamErrorMessage(body)
	param := openAISIWCFirstJSONString(body, "error.param", "response.error.param", "detail.param", "param")

	errObj := map[string]any{}
	if errType != "" {
		errObj["type"] = errType
	}
	if code != "" {
		errObj["code"] = code
	}
	if message != "" {
		errObj["message"] = message
	}
	if param != "" {
		errObj["param"] = param
	}
	normalized, err := json.Marshal(map[string]any{"error": errObj})
	if err != nil {
		return body
	}
	return normalized
}

func isOpenAIRequestBodyTooLargeError(statusCode int, upstreamMsg string, upstreamBody []byte) bool {
	return statusCode == http.StatusRequestEntityTooLarge && !isOpenAIContextWindowError(upstreamMsg, upstreamBody)
}

func isOpenAIAccountScopedRejection(statusCode int, upstreamMessage string, body []byte) bool {
	return isOpenAIStrongSessionRequiredError(body) ||
		isOpenAIHTTPUpstreamAccessStateError(statusCode, upstreamMessage, body) ||
		isUpstreamBillingAccountFrozen(body) ||
		isUpstreamUsageLimitExhausted(body) ||
		openAIStreamCredentialAuthFailure(body)
}

func isOpenAIModelMissingFailure(statusCode int, responseBody []byte) bool {
	if IsUpstreamFinancialError(statusCode, responseBody) ||
		isOpenAIAccountScopedRejection(statusCode, "", responseBody) {
		return false
	}
	if isUpstreamModelNotFoundError(statusCode, responseBody) || isOpenAICodexPlanGatedModelError(statusCode, responseBody) {
		return true
	}
	return ClassifyUpstreamFailure(statusCode, nil, responseBody, nil).Kind == UpstreamFailureModelMissing
}

func newOpenAIUpstreamFailoverError(
	statusCode int,
	responseHeaders http.Header,
	responseBody []byte,
	upstreamMsg string,
	retryableOnSameAccount bool,
) *UpstreamFailoverError {
	return newOpenAIUpstreamFailoverErrorForContext(context.Background(), statusCode, responseHeaders, responseBody, upstreamMsg, retryableOnSameAccount)
}

func newOpenAIUpstreamFailoverErrorForContext(
	ctx context.Context,
	statusCode int,
	responseHeaders http.Header,
	responseBody []byte,
	upstreamMsg string,
	retryableOnSameAccount bool,
) *UpstreamFailoverError {
	requestScopedCapacity := isOpenAIRequestScopedCapacityShed(upstreamMsg, responseBody)
	// A supplier sub2api instance that exhausted its request-body memory budget
	// cannot recover for this request by being retried immediately. Allow account
	// rotation, but never the same-account retry, and never blame the account.
	requestBodyBudget := IsUpstreamRequestBodyBudgetExhausted(responseBody)
	class := ClassifyUpstreamFailure(statusCode, responseHeaders, responseBody, nil)
	if isUpstreamRouteNotFound(statusCode, responseBody) || isUpstreamCorruptedGzipRequestBody400(statusCode, responseBody) {
		retryableOnSameAccount = false
		requestScopedCapacity = false
	}
	if class.Kind == UpstreamFailureWAF {
		retryableOnSameAccount = false
		requestScopedCapacity = false
	}
	if requestBodyBudget {
		retryableOnSameAccount = false
		requestScopedCapacity = false
	}
	var upstreamRetryAfter time.Duration
	retryAfterBody := openAIRetryAfterBodyForStatus(statusCode, responseBody)
	if requestScopedCapacity {
		upstreamRetryAfter, _ = parseUpstreamRetryAfterDelay(responseHeaders, retryAfterBody)
	}
	capacitySameAccountRetry := requestScopedCapacity && openAICapacityShedAllowsSameAccountRetry(upstreamRetryAfter)
	failoverErr := &UpstreamFailoverError{
		StatusCode:             statusCode,
		ResponseBody:           responseBody,
		ResponseHeaders:        responseHeaders.Clone(),
		RetryableOnSameAccount: retryableOnSameAccount || capacitySameAccountRetry,
		RequestScopedTransient: requestScopedCapacity || class.Kind == UpstreamFailureWAF || requestBodyBudget,
		UpstreamRetryAfter:     upstreamRetryAfter,
	}
	if requestScopedCapacity {
		failoverErr.SameAccountRetryDelay = openAIRequestScopedRetryDelay(responseHeaders, retryAfterBody)
	}
	if isOpenAIRequestBodyTooLargeError(statusCode, upstreamMsg, responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Scope = GatewayFailureScopeAccount
		failoverErr.Reason = openAIRequestBodyTooLargeReason
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusRequestEntityTooLarge
		failoverErr.ClientMessage = OpenAIRequestBodyTooLargeClientMessage
	}
	if isUpstreamCorruptedGzipRequestBody400(statusCode, responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Scope = GatewayFailureScopeAccount
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusBadGateway
		failoverErr.ClientMessage = UpstreamCorruptedGzipClientMessage
	} else if requestBodyBudget {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = true
		failoverErr.Scope = GatewayFailureScopeRequest
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusServiceUnavailable
		failoverErr.ClientMessage = UpstreamRequestBodyBudgetClientMessage
	} else if isOpenAIHTTPUpstreamAccessStateError(statusCode, upstreamMsg, responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Stage = GatewayFailureStageAccountAuth
		failoverErr.Scope = GatewayFailureScopeAccount
		failoverErr.Reason = OpenAIUpstreamAccessStateReason
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusBadGateway
		failoverErr.ClientMessage = openAIUpstreamAccessUnavailableClientMessage
	} else if isOpenAIStrongSessionRequiredError(responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Stage = GatewayFailureStageAccountAuth
		failoverErr.Scope = GatewayFailureScopeAccount
		failoverErr.Reason = OpenAIStrongSessionRequiredReason
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusBadGateway
		failoverErr.ClientMessage = openAIUpstreamAccessUnavailableClientMessage
	} else if isOpenAICodexUpstreamRelayRouteError(statusCode, responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Stage = GatewayFailureStageInference
		failoverErr.Scope = GatewayFailureScopeAccount
		failoverErr.Reason = OpenAICodexUpstreamRouteUnavailableReason
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusBadGateway
		failoverErr.ClientMessage = "Upstream service temporarily unavailable"
	} else if !IsUpstreamFinancialError(statusCode, responseBody) &&
		(class.Kind == UpstreamFailureModelMissing ||
			isUpstreamModelNotFoundError(statusCode, responseBody) ||
			isOpenAICodexPlanGatedModelError(statusCode, responseBody)) {
		// A missing model is an account/model compatibility gap, not an account
		// outage. The per-(account, model) cooldown keeps other models routable,
		// while affinity/account-health bookkeeping must stay scoped to this request.
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Stage = GatewayFailureStageRequestCompatibility
		failoverErr.Scope = GatewayFailureScopeRequest
		failoverErr.NextAccountAction = NextAccountRetry
	} else if isOpenAICapabilityMismatchUpstreamErrorForContext(ctx, statusCode, responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Stage = GatewayFailureStageRequestCompatibility
		failoverErr.Scope = GatewayFailureScopeRequest
		failoverErr.Reason = OpenAISubscriptionSharingUnsupportedCapabilityReason
		failoverErr.NextAccountAction = NextAccountRetry
		if statusCode == http.StatusUnprocessableEntity {
			failoverErr.ClientStatusCode = http.StatusUnprocessableEntity
		} else {
			failoverErr.ClientStatusCode = http.StatusBadRequest
		}
		msg := strings.TrimSpace(upstreamMsg)
		if msg == "" {
			msg = ExtractOpenAISIWCUpstreamErrorMessage(responseBody)
		}
		failoverErr.ClientMessage = sanitizeUpstreamErrorMessage(msg)
	} else if isOpenAISIWCSearchIncompleteError(statusCode, responseBody) {
		failoverErr.RetryableOnSameAccount = false
		failoverErr.RequestScopedTransient = false
		failoverErr.Stage = GatewayFailureStageRequestCompatibility
		failoverErr.Scope = GatewayFailureScopeRequest
		failoverErr.Reason = OpenAISIWCSearchIncompleteReason
		failoverErr.NextAccountAction = NextAccountRetry
		failoverErr.ClientStatusCode = http.StatusFailedDependency
		msg := strings.TrimSpace(upstreamMsg)
		if msg == "" {
			msg = ExtractOpenAISIWCUpstreamErrorMessage(responseBody)
		}
		failoverErr.ClientMessage = sanitizeUpstreamErrorMessage(msg)
	} else if requestScopedCapacity {
		// Preserve the provider's actionable overload message and actual HTTP
		// status after gateway retries are exhausted instead of synthesizing a
		// 503 when upstream returned a different status (e.g. 400, 429, 500, 529).
		// Auth statuses (401/403) and out-of-range codes still mask to 502.
		if statusCode >= http.StatusBadRequest && statusCode <= 599 &&
			statusCode != http.StatusUnauthorized && statusCode != http.StatusForbidden {
			failoverErr.ClientStatusCode = statusCode
		} else {
			failoverErr.ClientStatusCode = http.StatusBadGateway
		}
		failoverErr.ClientMessage = openAICapacityShedClientMessage(upstreamMsg, responseBody)
	}
	return failoverErr
}

func (s *OpenAIGatewayService) newOpenAIAccountFailoverError(
	account *Account,
	statusCode int,
	responseHeaders http.Header,
	responseBody []byte,
	upstreamMsg string,
	shouldDisable bool,
	retryableOnSameAccount bool,
) *UpstreamFailoverError {
	return s.newOpenAIAccountFailoverErrorWithClassificationHeadersForContext(context.Background(), account, statusCode, responseHeaders, responseHeaders, responseBody, upstreamMsg, shouldDisable, retryableOnSameAccount)
}

func (s *OpenAIGatewayService) newOpenAIAccountFailoverErrorForContext(
	ctx context.Context,
	account *Account,
	statusCode int,
	responseHeaders http.Header,
	responseBody []byte,
	upstreamMsg string,
	shouldDisable bool,
	retryableOnSameAccount bool,
) *UpstreamFailoverError {
	return s.newOpenAIAccountFailoverErrorWithClassificationHeadersForContext(ctx, account, statusCode, responseHeaders, responseHeaders, responseBody, upstreamMsg, shouldDisable, retryableOnSameAccount)
}

func (s *OpenAIGatewayService) newOpenAIAccountFailoverErrorWithClassificationHeadersForContext(
	ctx context.Context,
	account *Account,
	statusCode int,
	responseHeaders http.Header,
	classificationHeaders http.Header,
	responseBody []byte,
	upstreamMsg string,
	shouldDisable bool,
	retryableOnSameAccount bool,
) *UpstreamFailoverError {
	oauth429Retry := s.shouldRetryOpenAIOAuth429OnSameAccountWithResponse(account, statusCode, shouldDisable, classificationHeaders, responseBody)
	if oauth429Retry && isOpenAIRequestScopedCapacityShed(upstreamMsg, responseBody) {
		if upstreamRetryAfter, ok := parseUpstreamRetryAfterDelay(responseHeaders, openAIRetryAfterBodyForStatus(statusCode, responseBody)); ok && !openAICapacityShedAllowsSameAccountRetry(upstreamRetryAfter) {
			oauth429Retry = false
		}
	}
	failoverErr := newOpenAIUpstreamFailoverErrorForContext(
		ctx,
		statusCode,
		responseHeaders,
		responseBody,
		upstreamMsg,
		retryableOnSameAccount || oauth429Retry,
	)
	if !shouldDisable && statusCode == http.StatusServiceUnavailable && failoverErr.RequestScopedTransient &&
		!openAICapacityShedAllowsSameAccountRetry(failoverErr.UpstreamRetryAfter) &&
		account != nil && account.Platform == PlatformOpenAI && !account.IsPoolMode() &&
		s.cfg != nil && s.cfg.Gateway.OpenAICapacityShedLongRetryAfterPolicy == config.OpenAICapacityShedLongRetryAfterPolicyRetry {
		failoverErr.RetryableOnSameAccount = true
	}
	if shouldDisable && account != nil && account.Platform == PlatformOpenAI && failoverErr.RequestScopedTransient {
		// A configured model cooldown takes precedence over capacity-shed replay.
		failoverErr.RetryableOnSameAccount = false
	}
	if oauth429Retry {
		failoverErr.SameAccountRetryDeadline = s.openAIOAuth429RetryDeadline(account)
		failoverErr.SameAccountRetryDelay = openAIOAuth429SameAccountRetryDelay(responseHeaders, failoverErr.SameAccountRetryDeadline)
	}
	return failoverErr
}

const (
	openAIUpstreamAccessUnavailableClientMessage = "Upstream access is temporarily unavailable, please retry later"
	// OpenAIUpstreamAccessStateReason marks a provider credential whose
	// account, workspace, or organization is unavailable.
	OpenAIUpstreamAccessStateReason = GatewayFailureReason("openai_upstream_access_state")
	// OpenAIHTTPContinuationUnsupportedReason identifies accounts that cannot
	// preserve an official Responses HTTP continuation without dropping state.
	OpenAIHTTPContinuationUnsupportedReason = GatewayFailureReason("openai_http_continuation_unsupported")
	// OpenAIResponsesToolsUnsupportedReason marks a request/account capability
	// mismatch: the requested Sol/Terra model only offers tool calls through the
	// Responses API, but the selected account was downgraded to Chat Completions.
	// A managed gateway can retry on a Responses-capable account; the mismatch is
	// local and must not count against the selected account's health.
	OpenAIResponsesToolsUnsupportedReason = GatewayFailureReason("openai_responses_tools_unsupported")
	// OpenAISubscriptionSharingUnsupportedCapabilityReason marks an OpenAI
	// subscription-sharing (SIWC) upstream account rejecting a request feature
	// (such as agent_message routing or non-text/image/file inputs) that a
	// standard API-key account can serve without penalizing the SIWC account.
	OpenAISubscriptionSharingUnsupportedCapabilityReason = GatewayFailureReason("openai_subscription_sharing_unsupported_capability")
	// OpenAISIWCSearchIncompleteReason marks an OpenAI SIWC upstream returning
	// HTTP 424 siwc_search_incomplete so a managed gateway can fail over to a
	// non-SIWC account without replaying on the same account or cooling it down.
	OpenAISIWCSearchIncompleteReason = GatewayFailureReason("openai_siwc_search_incomplete")
	// OpenAICodexUpstreamRouteUnavailableReason marks an OpenAI Codex relay
	// returning an upstream route/session/eligibility 400 (e.g.
	// codex_upstream_route_unavailable, codex_root_account_wait_timeout) so the
	// gateway rotates to another account and sanitizes exhausted responses as 502.
	OpenAICodexUpstreamRouteUnavailableReason = GatewayFailureReason("openai_codex_upstream_route_unavailable")
)

// openAIResponsesFeatureUnsupportedMessage is the client-visible explanation
// when a Responses-only feature lands on a Chat-Completions-only account.
func openAIResponsesFeatureUnsupportedMessage(upstreamModel, feature string) string {
	feature = strings.TrimSpace(feature)
	if feature == "" {
		feature = "tool calls"
	}
	return fmt.Sprintf("%s requires Responses for %s; this account only supports Chat Completions", normalizeKnownOpenAICodexModel(upstreamModel), feature)
}

// openAIResponsesToolsUnsupportedMessage is the client-visible explanation for
// a Sol/Terra tool request that landed on a Chat-Completions-only account.
func openAIResponsesToolsUnsupportedMessage(upstreamModel string) string {
	return openAIResponsesFeatureUnsupportedMessage(upstreamModel, "tool calls")
}

// newOpenAIResponsesFeatureUnsupportedFailoverError builds the request-scoped
// failover error used instead of a committed 400 when a managed gateway may
// still select a Responses-capable account. No upstream call has happened yet,
// so the error is never attributed to account health.
func newOpenAIResponsesFeatureUnsupportedFailoverError(upstreamModel, feature string) *UpstreamFailoverError {
	return &UpstreamFailoverError{
		StatusCode:               http.StatusBadRequest,
		Stage:                    GatewayFailureStageRequestCompatibility,
		Scope:                    GatewayFailureScopeRequest,
		Reason:                   OpenAIResponsesToolsUnsupportedReason,
		NextAccountAction:        NextAccountRetry,
		ClientStatusCode:         http.StatusBadRequest,
		ClientMessage:            openAIResponsesFeatureUnsupportedMessage(upstreamModel, feature),
		LocalSkipWithoutUpstream: true,
	}
}

// newOpenAIResponsesToolsUnsupportedFailoverError builds the request-scoped
// failover error for Sol/Terra tool calls on Chat-only accounts.
func newOpenAIResponsesToolsUnsupportedFailoverError(upstreamModel string) *UpstreamFailoverError {
	return newOpenAIResponsesFeatureUnsupportedFailoverError(upstreamModel, "tool calls")
}

// isOpenAIUpstreamAccessStateError recognizes provider-side credential state
// failures only from explicit structured codes. Free-form messages may contain
// echoed user input, including inside stream terminal error.message fields.
func isOpenAIUpstreamAccessStateError(_ string, body []byte) bool {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return false
	}
	for _, path := range []string{"error.code", "response.error.code", "detail.code", "code"} {
		if isOpenAIUpstreamAccessStateCode(gjson.GetBytes(body, path).String()) {
			return true
		}
	}
	return false
}

func isOpenAIUpstreamAccessStateCode(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "deactivated_workspace" {
		return true
	}
	for _, subject := range []string{"workspace", "account", "organization", "org"} {
		for _, state := range []string{"deactivated", "disabled", "suspended"} {
			if value == subject+"_"+state || value == state+"_"+subject {
				return true
			}
		}
	}
	return false
}

// OpenAIStrongSessionRequiredReason marks upstream rejections carrying
// daybreak_red_strong_session_required (Codex #67964), indicating the upstream
// OAuth session needs interactive re-authentication. Managed pools rotate away
// and apply 403 cooldown instead of stalling the user.
const OpenAIStrongSessionRequiredReason GatewayFailureReason = "openai_strong_session_required"

func isOpenAIStrongSessionRequiredError(body []byte) bool {
	return openAIStructuredUpstreamErrorCodeMatches(body, "daybreak_red_strong_session_required")
}

// IsOpenAIStrongSessionRequiredError exposes the Codex #67964 strong-session
// rejection classifier for tests and handlers.
func IsOpenAIStrongSessionRequiredError(body []byte) bool {
	return isOpenAIStrongSessionRequiredError(body)
}

// isOpenAIHTTPUpstreamAccessStateError is deliberately status-independent:
// known provider codes are durable evidence, while 401/403 messages without
// such a code must flow through the existing authentication/403 policies.
func isOpenAIHTTPUpstreamAccessStateError(_ int, _ string, body []byte) bool {
	return isOpenAIUpstreamAccessStateError("", body)
}

func openAICapacityShedClientMessage(upstreamMsg string, body []byte) string {
	for _, candidate := range []string{
		upstreamMsg,
		gjson.GetBytes(body, "error.message").String(),
		gjson.GetBytes(body, "response.error.message").String(),
		gjson.GetBytes(body, "message").String(),
	} {
		candidate = sanitizeUpstreamErrorMessage(strings.TrimSpace(candidate))
		if candidate != "" && isOpenAICapacityShedMessage(candidate) {
			return candidate
		}
	}
	return "Upstream service is temporarily overloaded, please retry later"
}

// IsOpenAIRequestBodyTooLarge reports whether another account may accept the
// same request even though the selected account rejected its serialized size.
func (e *UpstreamFailoverError) IsOpenAIRequestBodyTooLarge() bool {
	return e != nil && e.Reason == openAIRequestBodyTooLargeReason
}

// IsOpenAICapacityShed reports whether typed client fields were derived from a
// recognized provider overload rather than supplied by an unrelated failure.
func (e *UpstreamFailoverError) IsOpenAICapacityShed() bool {
	return e != nil && e.RequestScopedTransient && isOpenAIRequestScopedCapacityShed("", e.ResponseBody)
}

func marshalOpenAIUpstreamJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out, nil
}

func openAIUpstreamErrorBodyReadLimitForConfig(cfg *config.Config) int64 {
	limit := openAIUpstreamErrorBodyReadLimit
	if cfg != nil && cfg.Gateway.LogUpstreamErrorBody && cfg.Gateway.LogUpstreamErrorBodyMaxBytes > int(limit) {
		limit = int64(cfg.Gateway.LogUpstreamErrorBodyMaxBytes)
	}
	return limit
}

// Non-OpenAI profiles retain their existing partial-error-body policy.
func (s *OpenAIGatewayService) readUpstreamErrorBody(resp *http.Response) []byte {
	body, _ := s.readUpstreamErrorBodyWithError(resp)
	return body
}

func (s *OpenAIGatewayService) readUpstreamErrorBodyWithError(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	cfg := (*config.Config)(nil)
	if s != nil {
		cfg = s.cfg
	}
	return io.ReadAll(io.LimitReader(resp.Body, openAIUpstreamErrorBodyReadLimitForConfig(cfg)))
}

func (s *OpenAIGatewayService) handleFailoverSideEffects(ctx context.Context, resp *http.Response, account *Account, responseBody []byte, canonicalModel ...string) bool {
	if len(canonicalModel) > 0 {
		return s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, responseBody, canonicalModel[0])
	}
	return s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, responseBody)
}

func (s *OpenAIGatewayService) handleErrorResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestBody []byte,
	requestedModel ...string,
) (*OpenAIForwardResult, error) {
	body, readErr := s.readUpstreamErrorBodyWithError(resp)
	if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
		model := strings.TrimSpace(gjson.GetBytes(requestBody, "model").String())
		return s.openAIStreamSilenceHTTPError(c, resp, body, readErr, model, model, model, gjson.GetBytes(requestBody, "stream").Bool(), time.Now())
	}
	// Opt-in forensic dump. This is the handler the Responses gateway uses, so
	// the passthrough hook alone missed every /v1/responses failure — the exact
	// requests being diagnosed never produced a file.
	if DebugDumpEnabled() {
		WriteUpstreamFailureDump(c, account, requestBody, resp, body)
	}
	defer GuardUpstreamFinancialError(c, resp.StatusCode, body)()
	body = s.redactAgentIdentitySensitiveBody(ctx, account, body)
	if IsGlobalIPBlacklistResponse(body) && (account == nil || account.Platform != PlatformGrok || resp.StatusCode == http.StatusForbidden) {
		setOpsUpstreamError(c, resp.StatusCode, GlobalIPBlacklistSessionBlockedMessage(), "")
		return nil, newGlobalIPBlacklistFailoverError(resp.StatusCode, resp.Header, body)
	}

	// cyber_policy 硬阻断：透传上游原始错误体给客户端（不重包成通用 502），不冷却账号。
	// 当前请求恒透传（需求1）；标记供 handler 事后写风控/邮件。400 cyber 不可 failover
	// （shouldFailoverUpstreamError(400)=false），故走到此处即可安全早返回。
	if hit, code, cyberMsg := detectOpenAICyberPolicy(body); hit {
		MarkOpsCyberPolicy(c, CyberPolicyMark{
			Code:           code,
			Message:        cyberMsg,
			Body:           truncateString(string(body), 4096),
			UpstreamStatus: resp.StatusCode,
		})
		setOpsUpstreamError(c, resp.StatusCode, cyberMsg, truncateString(string(body), 2048))
		if isOpenAISSEStreamCommitted(c) {
			MarkResponseCommitted(c)
			writeOpenAICompactSSEFailureWithCode(c, resp.StatusCode, code, firstNonEmpty(cyberMsg, "Upstream request failed"))
		} else {
			writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
			contentType := resp.Header.Get("Content-Type")
			if contentType == "" {
				contentType = "application/json"
			}
			c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
		}
		if cyberMsg == "" {
			return nil, fmt.Errorf("openai cyber_policy: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("openai cyber_policy: %s", cyberMsg)
	}
	if account != nil && IsGrokModerationRefusalResponse(account.Platform, resp.StatusCode, body) {
		clientMsg := grokContentPolicyClientMessage(body)
		MarkOpsOpenAISafety(c, OpenAISafetyMark{
			UpstreamStatus:    resp.StatusCode,
			ErrorType:         "invalid_request_error",
			Code:              "content_policy_violation",
			Category:          ContentModerationActionOpenAISafety + ":content_policy",
			Message:           clientMsg,
			Body:              truncateString(string(body), 4096),
			UpstreamRequestID: resp.Header.Get("x-request-id"),
		})
		setOpsUpstreamError(c, resp.StatusCode, clientMsg, truncateString(string(body), 2048))
		MarkResponseCommitted(c)
		if isOpenAISSEStreamCommitted(c) {
			writeOpenAICompactSSERequestScopedFailureEvent(c, http.StatusForbidden, "invalid_request_error", "content_policy_violation", clientMsg)
		} else {
			writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
			contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
			if contentType == "" {
				contentType = "application/json"
			}
			c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
		}
		return nil, fmt.Errorf("grok content policy rejection: %s", clientMsg)
	}
	{
		meta, _ := loadDeepSeekSafetyRequestMeta(c)
		billingModel := meta.BillingModel
		if billingModel == "" && len(requestedModel) > 0 {
			billingModel = strings.TrimSpace(requestedModel[0])
		}
		upstreamModel := meta.UpstreamModel
		if upstreamModel == "" && len(requestBody) > 0 {
			upstreamModel = strings.TrimSpace(gjson.GetBytes(requestBody, "model").String())
		}
		if isDeepSeekSafetyInputBlocked400(account, billingModel, upstreamModel, resp.StatusCode, body) {
			meta.BillingModel = firstNonEmpty(meta.BillingModel, billingModel)
			meta.UpstreamModel = firstNonEmpty(meta.UpstreamModel, upstreamModel)
			return s.handleDeepSeekSafetyInputBlocked400(c, resp, account, requestBody, body, meta, func(c *gin.Context, clientMsg string) {
				msg := ClientUpstreamErrorMessageForContext(c, clientMsg)
				if isOpenAISSEStreamCommitted(c) {
					writeOpenAICompactSSERequestScopedFailureEvent(c, http.StatusBadRequest, "invalid_request_error", "invalid_request_error", msg)
					return
				}
				c.JSON(http.StatusBadRequest, gin.H{
					"error": gin.H{
						"type":    "invalid_request_error",
						"message": msg,
					},
				})
			})
		}
	}

	var markModels []string
	markModels = append(markModels, requestedModel...)
	if bodyModel, _, _ := extractOpenAIRequestMetaFromBody(requestBody); strings.TrimSpace(bodyModel) != "" {
		markModels = append(markModels, strings.TrimSpace(bodyModel))
	}
	safeguardHit := MarkClaudeSafeguardErrorForAccount(c, account, resp.StatusCode, body, nil, markModels...)
	openAISafetyHit := false
	if !safeguardHit {
		openAISafetyHit = MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, body, resp.Header.Get("x-request-id"))
	}

	rawUpstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	upstreamMsg := sanitizeUpstreamErrorMessage(rawUpstreamMsg)
	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	logOpenAIInstructionsRequiredDebug(ctx, c, account, resp.StatusCode, upstreamMsg, requestBody, body)

	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		logger.LegacyPrintf("service.openai_gateway",
			"OpenAI upstream error %d (account=%d platform=%s type=%s): %s",
			resp.StatusCode,
			account.ID,
			account.Platform,
			account.Type,
			truncateForLog(body, s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes),
		)
	}
	if isOpenAIModelMissingFailure(resp.StatusCode, body) {
		MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
	}

	if isOpenAIRequestBodyTooLargeError(resp.StatusCode, upstreamMsg, body) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header),
			Kind:               "failover",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})
		s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, requestedModel...)
		return nil, newOpenAIUpstreamFailoverError(
			resp.StatusCode,
			resp.Header,
			body,
			upstreamMsg,
			false,
		)
	}

	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c,
		PlatformOpenAI,
		resp.StatusCode,
		body,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed",
	); matched {
		MarkResponseCommitted(c)
		writeOpenAIJSONOrCommittedSSEError(c, status, errType, errMsg)
		if upstreamMsg == "" {
			upstreamMsg = errMsg
		}
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (passthrough rule matched)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (passthrough rule matched) message=%s", resp.StatusCode, upstreamMsg)
	}
	if resp.StatusCode == http.StatusUnprocessableEntity && account.Type == AccountTypeAPIKey && !isOpenAIDeterministicClientFailure(resp.StatusCode, upstreamMsg, body) {
		if isOpenAISSEStreamCommitted(c) {
			MarkResponseCommitted(c)
			writeOpenAICompactSSEFailureMessage(c, http.StatusBadGateway, "upstream_error", "Upstream request failed")
		} else {
			c.JSON(http.StatusBadGateway, gin.H{"type": "error", "error": gin.H{
				"type": "upstream_error", "message": "Upstream request failed",
			}})
		}
		return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
	}

	invalidEncrypted := isOpenAIInvalidEncryptedContentError(resp.StatusCode, upstreamMsg, body)

	// Check custom error codes (payload-bound invalid encrypted content rejections
	// stay request-scoped and preserve their upstream status/error instead of
	// turning into 500 account-health failures).
	if !invalidEncrypted && !account.ShouldHandleErrorCode(resp.StatusCode) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header),
			Kind:               "http_error",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})
		MarkResponseCommitted(c)
		writeOpenAIJSONOrCommittedSSEError(c, http.StatusInternalServerError, "upstream_error", "Upstream gateway error")
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (not in custom error codes)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (not in custom error codes) message=%s", resp.StatusCode, upstreamMsg)
	}

	// Handle upstream error (mark account status)
	var reqModel string
	if len(requestedModel) > 0 {
		reqModel = strings.TrimSpace(requestedModel[0])
	}
	if reqModel == "" {
		reqModel, _, _ = extractOpenAIRequestMetaFromBody(requestBody)
		reqModel = canonicalOpenAIAccountSchedulingModel(account, reqModel)
	}
	clientFailure := (isOpenAIDeterministicClientFailure(resp.StatusCode, upstreamMsg, body) || invalidEncrypted) && !isOpenAIStrongSessionRequiredError(body)
	shouldDisable := false
	if !clientFailure && !safeguardHit && !openAISafetyHit {
		shouldDisable = s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, reqModel)
	}
	kind := "http_error"
	if shouldDisable {
		kind = "failover"
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header),
		Kind:               kind,
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})
	if shouldDisable {
		failoverErr := &UpstreamFailoverError{
			StatusCode:             resp.StatusCode,
			ResponseBody:           body,
			RetryableOnSameAccount: false,
		}
		if isOpenAIModelMissingFailure(resp.StatusCode, body) {
			failoverErr.Stage = GatewayFailureStageRequestCompatibility
			failoverErr.Scope = GatewayFailureScopeRequest
			failoverErr.NextAccountAction = NextAccountRetry
		}
		return nil, failoverErr
	}

	MarkResponseCommitted(c)

	// 上游 400 是确定性的请求错误：同一份请求体换账号、重试多少次都会失败。归一成
	// 502 upstream_error 会让下游网关把它当成可重试的上游故障反复重放（#5479 实测
	// 30 个失败请求被放大成 60 次上游调用），同时抹掉客户端定位问题所需的 code/param。
	//
	// 走到这里说明 shouldFailoverOpenAIUpstreamResponse 已判定该 400 不可 failover，
	// 即 server_is_overloaded / at capacity 这类可重试的 400 不会到达此处。
	//
	// 兄弟路径早已这么做：handleCompatErrorResponse（ChatCompletions / Anthropic）
	// 回真实状态码 + invalid_request_error + 真实 message；/v1/images 还额外透传
	// code/param。原生 Responses 是唯一漏掉的一条。
	clientUpstreamMsg := upstreamMsg
	if !ContextShouldRedactUpstreamErrors(c) {
		clientUpstreamMsg = rawUpstreamMsg
	}
	if clientFailure {
		if (isOpenAIDeterministicClientError(resp.StatusCode) || invalidEncrypted) && !IsUpstreamFinancialError(resp.StatusCode, body) {
			MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
		}
		// xAI reports an oversized prompt as a flat invalid-argument body that the
		// shared extractor cannot read; keep the explicit reason as the OpenAI code
		// and the context window Grok Build needs to compact and resend.
		if account != nil && account.Platform == PlatformGrok {
			if exceeded, ok := detectGrokContextLengthExceeded(resp.StatusCode, body); ok {
				setOpsUpstreamError(c, resp.StatusCode, exceeded.Message, upstreamDetail)
				if window := grokContextWindowForClient(resp.Header, exceeded.Window); window > 0 {
					c.Header(grokContextWindowHeader, strconv.FormatInt(window, 10))
				}
				writeOpenAIContextLengthExceededError(c, resp.StatusCode, exceeded.Message)
				return nil, fmt.Errorf("upstream error: %d context_length_exceeded message=%s", resp.StatusCode, exceeded.Message)
			}
		}
		writeOpenAIUpstreamClientError(c, resp.StatusCode, body, clientUpstreamMsg)
		// Unhydratable replayed ciphertext is a payload problem, not account
		// health: the client still sees the upstream 400, but callers must not
		// record it as an account scheduling failure (which would raise the
		// account error rate and trigger more sticky escapes).
		if invalidEncrypted {
			return nil, fmt.Errorf("%w: upstream error: %d message=%s", ErrOpenAIInvalidEncryptedContent, resp.StatusCode, upstreamMsg)
		}
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
	}

	if safeguardHit {
		clientStatus := http.StatusBadRequest
		if resp.StatusCode == http.StatusForbidden {
			clientStatus = http.StatusForbidden
		}
		writeOpenAIUpstreamClientError(c, clientStatus, body, clientUpstreamMsg)
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
	}

	// 上游返回什么，就包装成 OpenAI 错误体返回什么。不要把 503 overloaded 改成 502 套话。
	writeOpenAIUpstreamClientError(c, resp.StatusCode, body, clientUpstreamMsg)

	if upstreamMsg == "" {
		return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
	}
	return nil, fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
}

func writeOpenAIJSONOrCommittedSSEError(c *gin.Context, statusCode int, errType, message string) {
	if isOpenAISSEStreamCommitted(c) {
		writeOpenAICompactSSEFailureMessage(c, statusCode, errType, message)
		return
	}
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}

// compatErrorWriter is the signature for format-specific error writers used by
// the compat paths (Chat Completions and Anthropic Messages).
type compatErrorWriter func(c *gin.Context, statusCode int, errType, message string)

// handleCompatErrorResponse is the shared non-failover error handler for the
// Chat Completions and Anthropic Messages compat paths. It mirrors the logic of
// handleErrorResponse (passthrough rules, ShouldHandleErrorCode, rate-limit
// tracking, secondary failover) but delegates the final error write to the
// format-specific writer function.
func (s *OpenAIGatewayService) handleCompatErrorResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	writeError compatErrorWriter,
	requestedModel ...string,
) (*OpenAIForwardResult, error) {
	body, readErr := s.readUpstreamErrorBodyWithError(resp)
	if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
		model := ""
		if len(requestedModel) > 0 {
			model = requestedModel[0]
		}
		return s.openAIStreamSilenceHTTPError(c, resp, body, readErr, model, model, model, false, time.Now())
	}
	defer GuardUpstreamFinancialError(c, resp.StatusCode, body)()
	body = s.redactAgentIdentitySensitiveBody(context.Background(), account, body)
	if IsGlobalIPBlacklistResponse(body) && (account == nil || account.Platform != PlatformGrok || resp.StatusCode == http.StatusForbidden) {
		setOpsUpstreamError(c, resp.StatusCode, GlobalIPBlacklistSessionBlockedMessage(), "")
		return nil, newGlobalIPBlacklistFailoverError(resp.StatusCode, resp.Header, body)
	}

	// cyber_policy：兼容路径（Chat Completions / Anthropic）以各自格式回写错误，
	// 不原样透传 responses 格式的 cyber body（否则对下游格式不合法）。cyber 是上游网络
	// 安全策略拦截，不冷却账号，故标记后直接以兼容格式回写错误并返回，跳过下方
	// handleOpenAIAccountUpstreamError（避免自定义 temp-unschedulable 规则误冷却）。
	if hit, code, cyberMsg := detectOpenAICyberPolicy(body); hit {
		MarkOpsCyberPolicy(c, CyberPolicyMark{
			Code:           code,
			Message:        cyberMsg,
			Body:           truncateString(string(body), 4096),
			UpstreamStatus: resp.StatusCode,
		})
		setOpsUpstreamError(c, resp.StatusCode, cyberMsg, truncateString(string(body), 2048))
		clientMsg := cyberMsg
		if clientMsg == "" {
			clientMsg = "Request blocked by upstream cyber-security policy"
		}
		writeError(c, resp.StatusCode, "invalid_request_error", clientMsg)
		if cyberMsg == "" {
			return nil, fmt.Errorf("openai cyber_policy: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("openai cyber_policy: %s", cyberMsg)
	}
	if account != nil && IsGrokModerationRefusalResponse(account.Platform, resp.StatusCode, body) {
		clientMsg := grokContentPolicyClientMessage(body)
		MarkOpsOpenAISafety(c, OpenAISafetyMark{
			UpstreamStatus:    resp.StatusCode,
			ErrorType:         "invalid_request_error",
			Code:              "content_policy_violation",
			Category:          ContentModerationActionOpenAISafety + ":content_policy",
			Message:           clientMsg,
			Body:              truncateString(string(body), 4096),
			UpstreamRequestID: resp.Header.Get("x-request-id"),
		})
		setOpsUpstreamError(c, resp.StatusCode, clientMsg, truncateString(string(body), 2048))
		MarkResponseCommitted(c)
		contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if contentType == "" {
			contentType = "application/json"
		}
		c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
		return nil, fmt.Errorf("grok content policy rejection: %s", clientMsg)
	}
	{
		meta, _ := loadDeepSeekSafetyRequestMeta(c)
		billingModel := meta.BillingModel
		if billingModel == "" && len(requestedModel) > 0 {
			billingModel = strings.TrimSpace(requestedModel[0])
		}
		upstreamModel := meta.UpstreamModel
		if isDeepSeekSafetyInputBlocked400(account, billingModel, upstreamModel, resp.StatusCode, body) {
			meta.BillingModel = firstNonEmpty(meta.BillingModel, billingModel)
			meta.UpstreamModel = firstNonEmpty(meta.UpstreamModel, upstreamModel)
			return s.handleDeepSeekSafetyInputBlocked400(c, resp, account, meta.RequestBody, body, meta, func(c *gin.Context, clientMsg string) {
				writeError(c, http.StatusBadRequest, "invalid_request_error", clientMsg)
			})
		}
	}

	safeguardHit := MarkClaudeSafeguardErrorForAccount(c, account, resp.StatusCode, body, nil, requestedModel...)
	openAISafetyHit := false
	if !safeguardHit {
		openAISafetyHit = MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, body, resp.Header.Get("x-request-id"))
	}

	rawUpstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	if rawUpstreamMsg == "" {
		rawUpstreamMsg = fmt.Sprintf("Upstream error: %d", resp.StatusCode)
	}
	upstreamMsg := sanitizeUpstreamErrorMessage(rawUpstreamMsg)

	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	if isOpenAIModelMissingFailure(resp.StatusCode, body) {
		MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
	}

	// Apply error passthrough rules
	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c, account.Platform, resp.StatusCode, body,
		http.StatusBadGateway, "api_error", "Upstream request failed",
	); matched {
		MarkResponseCommitted(c)
		writeError(c, status, errType, errMsg)
		if upstreamMsg == "" {
			upstreamMsg = errMsg
		}
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (passthrough rule matched)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (passthrough rule matched) message=%s", resp.StatusCode, upstreamMsg)
	}

	// Check custom error codes — if the account does not handle this status,
	// return a generic error without exposing upstream details.
	if !account.ShouldHandleErrorCode(resp.StatusCode) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header),
			Kind:               "http_error",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})
		MarkResponseCommitted(c)
		writeError(c, http.StatusInternalServerError, "api_error", "Upstream gateway error")
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (not in custom error codes)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (not in custom error codes) message=%s", resp.StatusCode, upstreamMsg)
	}

	// Track rate limits and decide whether to trigger secondary failover.
	var modelForCooldown string
	if len(requestedModel) > 0 {
		modelForCooldown = requestedModel[0]
	}
	shouldDisable := false
	if !safeguardHit && !openAISafetyHit {
		reqCtx := context.Background()
		if c != nil && c.Request != nil {
			reqCtx = c.Request.Context()
		}
		shouldDisable = s.handleOpenAIAccountUpstreamError(
			reqCtx, account, resp.StatusCode, resp.Header, body, modelForCooldown,
		)
	}
	kind := "http_error"
	if shouldDisable {
		kind = "failover"
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header),
		Kind:               kind,
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})
	if shouldDisable {
		failoverErr := &UpstreamFailoverError{
			StatusCode:             resp.StatusCode,
			ResponseBody:           body,
			RetryableOnSameAccount: false,
		}
		if isOpenAIModelMissingFailure(resp.StatusCode, body) {
			failoverErr.Stage = GatewayFailureStageRequestCompatibility
			failoverErr.Scope = GatewayFailureScopeRequest
			failoverErr.NextAccountAction = NextAccountRetry
		}
		return nil, failoverErr
	}

	MarkResponseCommitted(c)

	// Map status code to error type and write response
	clientStatus := resp.StatusCode
	errType := "api_error"
	if safeguardHit && isBedrockContentFilterError(resp.StatusCode, body) {
		clientStatus = http.StatusBadRequest
		errType = "invalid_request_error"
	} else {
		switch {
		case clientStatus == 400:
			errType = "invalid_request_error"
			if !IsUpstreamFinancialError(resp.StatusCode, body) {
				MarkOpsRequestScopedError(c, errType)
			}
		case clientStatus == http.StatusForbidden && safeguardHit:
			errType = "invalid_request_error"
		case clientStatus == 404:
			errType = "not_found_error"
		case clientStatus == 429:
			errType = "rate_limit_error"
		case clientStatus >= 500:
			errType = "api_error"
		}
	}

	clientUpstreamMsg := upstreamMsg
	if !ContextShouldRedactUpstreamErrors(c) {
		clientUpstreamMsg = sanitizeClientUpstreamErrorMessageForContext(c, rawUpstreamMsg)
	}
	writeError(c, clientStatus, errType, clientUpstreamMsg)
	return nil, fmt.Errorf("upstream error: %d %s", resp.StatusCode, upstreamMsg)
}
