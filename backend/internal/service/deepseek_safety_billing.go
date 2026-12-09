package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// ErrDeepSeekContentExistsRisk marks a DeepSeek Safety API HTTP 400
// "Content Exists Risk" input moderation rejection. Per DeepSeek's safety
// billing specification (guides/safety/#计费), blocked inputs are billed at the
// cache-hit (cache_read) input rate and must never trigger failover, account
// cooldown/disable, health-score degradation, or sticky-session eviction.
var ErrDeepSeekContentExistsRisk = errors.New("deepseek content exists risk")

// IsDeepSeekContentExistsRiskError reports whether err is a DeepSeek Safety
// HTTP 400 Content Exists Risk rejection.
func IsDeepSeekContentExistsRiskError(err error) bool {
	return errors.Is(err, ErrDeepSeekContentExistsRisk)
}

const (
	deepSeekContentExistsRiskCanonicalMessage = "Content Exists Risk"
	deepSeekSafetyRequestMetaContextKey       = "_deepseek_safety_request_meta"
	deepSeekSafetySentBodyContextKey          = "_deepseek_safety_sent_body"
)

func setDeepSeekSafetySentBody(c *gin.Context, body []byte) {
	if c == nil || len(body) == 0 {
		return
	}
	c.Set(deepSeekSafetySentBodyContextKey, body)
}

func clearDeepSeekSafetySentBody(c *gin.Context) {
	if c == nil {
		return
	}
	c.Set(deepSeekSafetySentBodyContextKey, nil)
}

func takeDeepSeekSafetySentBody(c *gin.Context) []byte {
	if c == nil {
		return nil
	}
	raw, exists := c.Get(deepSeekSafetySentBodyContextKey)
	if !exists {
		return nil
	}
	c.Set(deepSeekSafetySentBodyContextKey, nil)
	body, _ := raw.([]byte)
	return body
}

func firstNonEmptyBytes(candidates ...[]byte) []byte {
	for _, b := range candidates {
		if len(b) > 0 {
			return b
		}
	}
	return nil
}

type deepSeekSafetyRequestMeta struct {
	RequestBody          []byte
	OriginalModel        string
	BillingModel         string
	UpstreamModel        string
	UpstreamEndpoint     string
	Stream               bool
	HasStream            bool
	EstimatedInputTokens int
	StartTime            time.Time
	ReasoningEffort      *string
	ServiceTier          *string
	Passthrough          bool
}

func stashDeepSeekSafetyRequestMeta(c *gin.Context, meta deepSeekSafetyRequestMeta) {
	if c == nil {
		return
	}
	meta.HasStream = true
	c.Set(deepSeekSafetyRequestMetaContextKey, meta)
}

func loadDeepSeekSafetyRequestMeta(c *gin.Context) (deepSeekSafetyRequestMeta, bool) {
	if c == nil {
		return deepSeekSafetyRequestMeta{}, false
	}
	raw, exists := c.Get(deepSeekSafetyRequestMetaContextKey)
	if !exists {
		return deepSeekSafetyRequestMeta{}, false
	}
	meta, ok := raw.(deepSeekSafetyRequestMeta)
	return meta, ok
}

// isDeepSeekModelID reports whether a raw, mapped, or prefixed model identifier
// refers to a DeepSeek model (for example "deepseek-v4.1-flash",
// "deepseek/deepseek-v4-pro", or "[量]deepseek-chat").
func isDeepSeekModelID(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	for strings.HasPrefix(m, "[") {
		end := strings.IndexByte(m, ']')
		if end <= 0 {
			break
		}
		m = strings.TrimSpace(m[end+1:])
	}
	if slash := strings.LastIndexByte(m, '/'); slash >= 0 {
		m = strings.TrimSpace(m[slash+1:])
	}
	return m == "deepseek" || strings.HasPrefix(m, "deepseek-")
}

// isDeepSeekContentExistsRiskBody reports whether an upstream error payload
// explicitly signals DeepSeek's "Content Exists Risk" moderation block.
// Structured JSON error fields are authoritative so echoed user prompts in
// non-error JSON fields can never false-match.
func isDeepSeekContentExistsRiskBody(respBody []byte) bool {
	if len(respBody) == 0 {
		return false
	}
	if gjson.ValidBytes(respBody) {
		for _, path := range []string{
			"error.message",
			"response.error.message",
			"message",
			"error.code",
			"response.error.code",
			"code",
		} {
			if value := strings.TrimSpace(gjson.GetBytes(respBody, path).String()); value != "" {
				if strings.Contains(strings.ToLower(value), "content exists risk") {
					return true
				}
			}
		}
		return false
	}
	return strings.Contains(strings.ToLower(string(respBody)), "content exists risk")
}

// isDeepSeekSafetyInputBlocked400 matches strictly HTTP 400 "Content Exists Risk"
// responses scoped to DeepSeek accounts or DeepSeek models. Non-400 responses,
// non-risk 400s (such as invalid safety_check.level), and other providers
// (Grok/OpenAI/Anthropic) never match.
func isDeepSeekSafetyInputBlocked400(account *Account, billingModel, upstreamModel string, statusCode int, respBody []byte) bool {
	if statusCode != http.StatusBadRequest || !isDeepSeekContentExistsRiskBody(respBody) {
		return false
	}
	if account != nil && strings.EqualFold(strings.TrimSpace(account.Platform), PlatformDeepseek) {
		return true
	}
	return isDeepSeekModelID(billingModel) || isDeepSeekModelID(upstreamModel)
}

// extractDeepSeekSafety400UsageInputTokens extracts total input tokens from a
// 400 JSON error body's usage object when present, handling both:
//   - Anthropic-style exclusive usage (input_tokens excludes cache_read /
//     cache_creation, so total = input_tokens + cache_read + cache_creation), and
//   - OpenAI/Responses/DeepSeek-style inclusive usage (prompt_tokens / input_tokens
//     already include cached tokens; or prompt_cache_hit + prompt_cache_miss).
func extractDeepSeekSafety400UsageInputTokens(respBody []byte) (int, bool) {
	if len(respBody) == 0 || !gjson.ValidBytes(respBody) {
		return 0, false
	}
	usageNode := gjson.GetBytes(respBody, "usage")
	if !usageNode.Exists() || !usageNode.IsObject() {
		usageNode = gjson.GetBytes(respBody, "response.usage")
	}
	if !usageNode.Exists() || !usageNode.IsObject() {
		return 0, false
	}
	promptTokens := int(usageNode.Get("prompt_tokens").Int())
	inputTokens := int(usageNode.Get("input_tokens").Int())
	cacheRead := int(usageNode.Get("cache_read_input_tokens").Int())
	cacheCreate := int(usageNode.Get("cache_creation_input_tokens").Int())
	hit := int(usageNode.Get("prompt_cache_hit_tokens").Int())
	miss := int(usageNode.Get("prompt_cache_miss_tokens").Int())
	hasOpenAICachedDetails := usageNode.Get("input_tokens_details.cached_tokens").Exists() ||
		usageNode.Get("prompt_tokens_details.cached_tokens").Exists()

	if promptTokens > 0 {
		return promptTokens, true
	}
	if hit > 0 || miss > 0 {
		if total := max(hit, 0) + max(miss, 0); total > 0 {
			return total, true
		}
	}
	// Anthropic-style exclusive usage: input_tokens does NOT include
	// cache_read_input_tokens or cache_creation_input_tokens.
	if (cacheRead > 0 || cacheCreate > 0) && !hasOpenAICachedDetails {
		total := max(inputTokens, 0) + max(cacheRead, 0) + max(cacheCreate, 0)
		if total > 0 {
			return total, true
		}
	}
	if inputTokens > 0 {
		if totalCache := max(cacheRead, 0) + max(cacheCreate, 0); inputTokens < totalCache {
			return inputTokens + totalCache, true
		}
		return inputTokens, true
	}
	if usage, ok := extractOpenAIUsageFromJSONBytes(respBody); ok {
		n := usage.InputTokens
		if n <= 0 {
			n = usage.CacheReadInputTokens
		}
		if n > 0 {
			return n, true
		}
	}
	return 0, false
}

func extractDeepSeekSafety400InputTokens(respBody, requestBody []byte, c *gin.Context, account *Account, fallbackEstimatedTokens int) (tokens int, upstreamReported bool) {
	return extractDeepSeekSafety400InputTokensForProtocol(respBody, requestBody, c, account, fallbackEstimatedTokens, incompleteProtocolAuto)
}

func extractDeepSeekSafety400InputTokensForProtocol(respBody, requestBody []byte, c *gin.Context, account *Account, fallbackEstimatedTokens int, protocol incompleteRequestProtocol, models ...string) (tokens int, upstreamReported bool) {
	if n, ok := extractDeepSeekSafety400UsageInputTokens(respBody); ok && n > 0 {
		return n, true
	}
	if len(requestBody) > 0 {
		if est := estimateRequestInputTokensForProtocol(requestBody, protocol, models...); est > 0 {
			return est, false
		}
	}
	if fallbackEstimatedTokens > 0 {
		return fallbackEstimatedTokens, false
	}
	if stash := compatUpstreamStashFor(c, account); stash.estimatedInputTokens > 0 {
		return stash.estimatedInputTokens, false
	}
	return 0, false
}

func buildDeepSeekSafety400BillingResult(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	requestBody []byte,
	respBody []byte,
	meta deepSeekSafetyRequestMeta,
) *OpenAIForwardResult {
	reqBody := meta.RequestBody
	if len(reqBody) == 0 {
		reqBody = requestBody
	}
	bodyModel := extractJSONModelFromBody(reqBody)
	originalModel := firstNonEmpty(strings.TrimSpace(meta.OriginalModel), bodyModel, strings.TrimSpace(meta.BillingModel), strings.TrimSpace(meta.UpstreamModel))
	billingModel := firstNonEmpty(strings.TrimSpace(meta.BillingModel), originalModel, strings.TrimSpace(meta.UpstreamModel))
	upstreamModel := firstNonEmpty(strings.TrimSpace(meta.UpstreamModel), billingModel, originalModel)

	upstreamEndpoint := strings.TrimSpace(meta.UpstreamEndpoint)
	if upstreamEndpoint == "" {
		upstreamEndpoint = GetActualOpenAIUpstreamEndpoint(c)
	}
	protocol := incompleteProtocolForEndpoint(upstreamEndpoint)
	if protocol == incompleteProtocolAuto && c != nil && c.Request != nil && c.Request.URL != nil {
		protocol = incompleteProtocolForEndpoint(c.Request.URL.Path)
	}
	inputTokens, _ := extractDeepSeekSafety400InputTokensForProtocol(respBody, reqBody, c, account, meta.EstimatedInputTokens, protocol, billingModel, upstreamModel, originalModel)
	stream := meta.Stream
	if !meta.HasStream && len(reqBody) > 0 && gjson.ValidBytes(reqBody) {
		stream = gjson.GetBytes(reqBody, "stream").Bool()
	}

	var duration time.Duration
	if !meta.StartTime.IsZero() {
		duration = time.Since(meta.StartTime)
	}

	requestID := ""
	var headers http.Header
	if resp != nil {
		requestID = resp.Header.Get("x-request-id")
		headers = resp.Header
	}

	return &OpenAIForwardResult{
		RequestID:        requestID,
		UpstreamHeaders:  headers,
		Model:            originalModel,
		BillingModel:     billingModel,
		UpstreamModel:    upstreamModel,
		UpstreamEndpoint: upstreamEndpoint,
		ReasoningEffort:  meta.ReasoningEffort,
		ServiceTier:      meta.ServiceTier,
		Stream:           stream,
		Duration:         duration,
		Usage: OpenAIUsage{
			// OpenAI convention: InputTokens is total input (fresh + cache_read).
			// Setting InputTokens == CacheReadInputTokens yields actualInputTokens == 0
			// in RecordUsage so 100% of input tokens bill at the cache-read rate.
			// Marking CacheReadEstimated=true whenever inputTokens > 0 guarantees
			// channels missing cache_read_price (<=0) safely fall back to inputPrice
			// instead of billing $0 silently, while configured cache_read_price > 0
			// is applied verbatim.
			InputTokens:          inputTokens,
			CacheReadInputTokens: inputTokens,
			OutputTokens:         0,
			CacheReadEstimated:   inputTokens > 0,
		},
		NonBillableUpstreamError: false,
	}
}

// sanitizeDeepSeekSafety400Message returns the canonical DeepSeek Safety 400
// client error message so upstream hostnames, secrets, or proxy noise can never
// leak to clients regardless of redact_upstream_errors configuration.
func sanitizeDeepSeekSafety400Message(_ *gin.Context, _ string) string {
	return deepSeekContentExistsRiskCanonicalMessage
}

func writeOpenAIPassthroughErrorEnvelopeWithType(
	c *gin.Context,
	downstreamStatus int,
	upstreamHeaders http.Header,
	errType string,
	message string,
) {
	if c == nil {
		return
	}
	if strings.TrimSpace(errType) == "" {
		errType = "upstream_error"
	}
	body, _ := json.Marshal(gin.H{
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessageForContext(c, message),
		},
	})
	if writeOpenAICompactSSEBridge(c, downstreamStatus, body) {
		return
	}
	writeOpenAIPassthroughErrorHeaders(c.Writer.Header(), upstreamHeaders)
	c.Data(downstreamStatus, "application/json; charset=utf-8", body)
}

func (s *OpenAIGatewayService) handleDeepSeekSafetyInputBlocked400(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	requestBody []byte,
	respBody []byte,
	meta deepSeekSafetyRequestMeta,
	writeClientError func(c *gin.Context, clientMsg string),
) (*OpenAIForwardResult, error) {
	rawUpstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
	upstreamMsg := sanitizeUpstreamErrorMessage(rawUpstreamMsg)
	if upstreamMsg == "" {
		upstreamMsg = deepSeekContentExistsRiskCanonicalMessage
	}
	upstreamDetail := ""
	if s != nil && s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(respBody), maxBytes)
	}
	setOpsUpstreamError(c, http.StatusBadRequest, upstreamMsg, upstreamDetail)
	reqID := ""
	if resp != nil {
		reqID = resp.Header.Get("x-request-id")
	}
	var accountID int64
	accountName := ""
	platform := ""
	if account != nil {
		accountID = account.ID
		accountName = account.Name
		platform = account.Platform
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:              opsUpstreamProxyID(account),
		ProxyName:            opsUpstreamProxyName(account),
		Platform:             platform,
		AccountID:            accountID,
		AccountName:          accountName,
		UpstreamStatusCode:   http.StatusBadRequest,
		UpstreamRequestID:    reqID,
		Passthrough:          meta.Passthrough,
		Kind:                 "http_error",
		Message:              upstreamMsg,
		Detail:               upstreamDetail,
		UpstreamResponseBody: upstreamDetail,
	})
	// Zero account penalty: deliberately skip handleOpenAIAccountUpstreamError.
	MarkResponseCommitted(c)
	clientMsg := sanitizeDeepSeekSafety400Message(c, rawUpstreamMsg)
	if writeClientError != nil {
		writeClientError(c, clientMsg)
	}
	result := buildDeepSeekSafety400BillingResult(c, resp, account, requestBody, respBody, meta)
	return result, fmt.Errorf("%w: %s", ErrDeepSeekContentExistsRisk, upstreamMsg)
}
