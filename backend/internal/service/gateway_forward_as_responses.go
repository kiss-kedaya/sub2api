package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// ForwardAsResponses accepts an OpenAI Responses API request body, converts it
// to Anthropic Messages format, forwards to the Anthropic upstream, and converts
// the response back to Responses format. This enables OpenAI Responses API
// clients to access Anthropic models through Anthropic platform groups.
//
// The method follows the same pattern as OpenAIGatewayService.ForwardAsAnthropic
// but in reverse direction: Responses → Anthropic upstream → Responses.
func (s *GatewayService) ForwardAsResponses(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	parsed *ParsedRequest,
) (*ForwardResult, error) {
	startTime := time.Now()

	// 分组级跨协议转换开关：Anthropic 平台分组收到 /v1/responses（OpenAI 协议族），
	// 必须经 Responses→Anthropic 转换链。与 ForwardAsChatCompletions 同口径：
	// 关闭时返回携带 path/group_platform/hint 的 400 PROTOCOL_MISMATCH，不静默转换，
	// 也不再落到「无可用账号」的 503。
	if !CrossProtocolConversionAllowed(getAPIKeyFromContext(c)) {
		path, platform := inboundProtocolMismatchCoordinates(c, "/v1/responses")
		WriteProtocolMismatchError(c, path, platform)
		return nil, CrossProtocolConversionError{}
	}

	// Legacy messages need the final upstream model to decide whether to strip visible history reasoning.
	ingressModel := resolveAnthropicBridgeMappedModel(account, gjson.GetBytes(body, "model").String())
	normalizedBody, normalized, err := normalizeOpenAIResponsesLegacyIngressForUpstream(c, body, ingressModel)
	if err != nil {
		return nil, err
	}
	if normalized {
		body = normalizedBody
	}

	// 1. Lower Codex client-side tools to function tools understood by Anthropic.
	adaptedBody, clientToolMapping, err := adaptResponsesClientToolsForAnthropic(body)
	if err != nil {
		return nil, fmt.Errorf("adapt responses client tools: %w", err)
	}

	// 2. Parse Responses request
	var responsesReq apicompat.ResponsesRequest
	if err := json.Unmarshal(adaptedBody, &responsesReq); err != nil {
		return nil, fmt.Errorf("parse responses request: %w", err)
	}
	if responsesReq.MaxOutputTokens == nil {
		responsesReq.MaxOutputTokens = fallbackResponsesMaxOutputTokens(adaptedBody)
	}
	originalModel := responsesReq.Model
	clientStream := responsesReq.Stream

	// 3. Model mapping（提前解析，使 Responses→Anthropic 默认 max_tokens 对映射后的 Kimi/MiniMax 模型也生效）
	mappedModel := resolveAnthropicBridgeMappedModel(account, originalModel)

	// 4. Convert Responses → Anthropic，并收集要原样并入请求体的顶层字段。
	transparent := account.IsAnthropicAPIKeyPassthroughEnabled()
	if err := prevalidateKimiResponsesMediaBeforeConversion(account, mappedModel, adaptedBody); err != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointResponses, err)
		return nil, err
	}
	anthropicReq, passthroughFields, err := apicompat.ResponsesToAnthropicRequestWithPassthrough(&responsesReq, adaptedBody, &apicompat.ResponsesToAnthropicOptions{
		PassthroughReasoning:      transparent,
		PassthroughUnmappedFields: transparent,
		TargetModel:               mappedModel,
	})
	if err != nil {
		return nil, fmt.Errorf("convert responses to anthropic: %w", err)
	}

	// Force upstream streaming (Anthropic works best with streaming)
	anthropicReq.Stream = true

	reasoningEffort := extractAnthropicForwardedReasoningEffort(anthropicReq, body, mappedModel, originalModel)
	// 国产模型默认 effort 补充：需要 mappedModel 判定，推迟到 mapping 完成之后。
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, mappedModel)
	anthropicReq.Model = mappedModel

	logger.L().Debug("gateway forward_as_responses: model mapping applied",
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("mapped_model", mappedModel),
		zap.Bool("client_stream", clientStream),
	)

	// 5. Marshal Anthropic request body
	anthropicBody, err := json.Marshal(anthropicReq)
	if err != nil {
		return nil, fmt.Errorf("marshal anthropic request: %w", err)
	}
	// 5b. 未映射的 Responses 顶层字段原样透传（转换结果优先，不覆盖 messages 等）。
	anthropicBody = mergeResponsesPassthroughFieldsBestEffort(anthropicBody, passthroughFields)

	return s.forwardAnthropicBridgeRequest(ctx, c, account, anthropicBridgeForwardSpec{
		startTime:                   startTime,
		originalModel:               originalModel,
		mappedModel:                 mappedModel,
		clientStream:                clientStream,
		reasoningEffort:             reasoningEffort,
		anthropicSystem:             anthropicReq.System,
		anthropicBody:               anthropicBody,
		kimiMediaValidationEndpoint: kimiMediaEndpointResponses,
		mergeInboundQuery:           true,
		writeNonFailoverError: func(c *gin.Context, statusCode int, respBody []byte, _ string) {
			writeConvertedUpstreamError(c, statusCode, respBody)
		},
		releaseCallerBuffers: func() {
			body = nil
			adaptedBody = nil
			anthropicBody = nil
		},
		handleStreaming: func(resp *http.Response, estimate anthropicEstimateSource) (*ForwardResult, error) {
			return s.handleResponsesStreamingResponse(resp, c, originalModel, mappedModel, reasoningEffort, startTime, clientToolMapping, estimate)
		},
		handleBuffered: func(resp *http.Response, estimate anthropicEstimateSource) (*ForwardResult, error) {
			return s.handleResponsesBufferedStreamingResponse(resp, c, originalModel, mappedModel, reasoningEffort, startTime, clientToolMapping, estimate)
		},
	})
}

func adaptResponsesClientToolsForAnthropic(body []byte) ([]byte, apicompat.ResponsesClientToolMapping, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var requestBody map[string]any
	if err := decoder.Decode(&requestBody); err != nil {
		return body, apicompat.ResponsesClientToolMapping{}, err
	}
	additionalToolsChanged, err := liftResponsesAdditionalTools(requestBody)
	if err != nil {
		return body, apicompat.ResponsesClientToolMapping{}, err
	}

	mapping, changed, err := apicompat.AdaptResponsesClientTools(requestBody)
	if err != nil {
		return body, apicompat.ResponsesClientToolMapping{}, err
	}
	changed = changed || additionalToolsChanged
	if !changed {
		return body, mapping, nil
	}
	rebuilt, err := json.Marshal(requestBody)
	if err != nil {
		return body, apicompat.ResponsesClientToolMapping{}, err
	}
	return rebuilt, mapping, nil
}

func liftResponsesAdditionalTools(requestBody map[string]any) (bool, error) {
	input, ok := requestBody["input"].([]any)
	if !ok {
		return false, nil
	}

	tools, _ := requestBody["tools"].([]any)
	kept := make([]any, 0, len(input))
	changed := false
	for _, raw := range input {
		item, ok := raw.(map[string]any)
		if !ok || strings.TrimSpace(fmt.Sprint(item["type"])) != "additional_tools" {
			kept = append(kept, raw)
			continue
		}
		additional, ok := item["tools"].([]any)
		if !ok {
			return false, fmt.Errorf("additional_tools.tools must be an array")
		}
		tools = append(tools, additional...)
		changed = true
	}
	if !changed {
		return false, nil
	}
	requestBody["tools"] = tools
	requestBody["input"] = kept
	return true, nil
}

// extractAnthropicForwardedReasoningEffort derives the actually forwarded
// reasoning effort from the converted Anthropic request (output_config.effort)
// before falling back to top-level Responses effort fields, ignoring Responses
// input[].configuration_update items that the Anthropic converter does not carry.
func extractAnthropicForwardedReasoningEffort(anthropicReq *apicompat.AnthropicRequest, body []byte, modelCandidates ...string) *string {
	model := firstNonEmpty(modelCandidates...)
	if model == "" {
		model = strings.TrimSpace(gjson.GetBytes(body, "model").String())
	}
	if anthropicReq != nil {
		if anthropicReq.OutputConfig != nil {
			if raw := strings.TrimSpace(anthropicReq.OutputConfig.Effort); raw != "" {
				if normalized := normalizeOpenAIUsageReasoningEffort(raw, model); normalized != "" {
					return &normalized
				}
			}
		}
		if anthropicReq.Thinking != nil && strings.EqualFold(strings.TrimSpace(anthropicReq.Thinking.Type), "disabled") {
			return nil
		}
	}
	return ExtractResponsesReasoningEffortFromBody(body, modelCandidates...)
}

// ExtractResponsesReasoningEffortFromBody reads top-level Responses API reasoning
// effort fields and normalizes them for usage logging on bridged Anthropic/compat
// paths (which do not forward OpenAI input[].configuration_update items).
func ExtractResponsesReasoningEffortFromBody(body []byte, modelCandidates ...string) *string {
	model := firstNonEmpty(modelCandidates...)
	if model == "" {
		model = strings.TrimSpace(gjson.GetBytes(body, "model").String())
	}
	if hasGPT63ModelCandidate(model) && hasResponsesExperimentalPersistent(body) {
		value := ReasoningEffortPersistent
		return &value
	}
	raw := strings.TrimSpace(gjson.GetBytes(body, "reasoning.effort").String())
	if raw == "" {
		raw = strings.TrimSpace(gjson.GetBytes(body, "reasoning_effort").String())
	}
	if raw == "" {
		return nil
	}
	normalized := normalizeOpenAIUsageReasoningEffort(raw, model)
	if normalized == "" {
		return nil
	}
	return &normalized
}

func mergeAnthropicUsage(dst *ClaudeUsage, src apicompat.AnthropicUsage) {
	if dst == nil {
		return
	}

	// Some Anthropic-compatible providers retain OpenAI-style prompt/cache
	// fields. Prefer those authoritative totals or hit/miss buckets over the
	// overloaded input_tokens field. This covers Kimi's changing stream
	// semantics as well as GLM/DeepSeek cache aliases.
	if src.PromptTokens > 0 || src.PromptCacheHitTokens != nil || src.PromptCacheMissTokens != nil {
		cacheReadTokens := src.CacheReadInputTokens
		if cacheReadTokens == 0 && src.CachedTokens > 0 {
			cacheReadTokens = src.CachedTokens
		}
		if cacheReadTokens == 0 && src.PromptTokensDetails != nil && src.PromptTokensDetails.CachedTokens > 0 {
			cacheReadTokens = src.PromptTokensDetails.CachedTokens
		}
		if cacheReadTokens == 0 && src.PromptCacheHitTokens != nil {
			cacheReadTokens = max(*src.PromptCacheHitTokens, 0)
		}

		if src.PromptCacheMissTokens != nil {
			dst.InputTokens = max(*src.PromptCacheMissTokens, 0)
		} else {
			dst.InputTokens = max(src.PromptTokens-cacheReadTokens-src.CacheCreationInputTokens, 0)
		}
		dst.CacheReadInputTokens = cacheReadTokens
		dst.CacheCreationInputTokens = src.CacheCreationInputTokens
	} else {
		// An explicit input_tokens=0 (or cache_*=0) is only authoritative when
		// the same event carries at least one positive prompt/cache bucket; a
		// bare placeholder-zero struct from a re-serializing relay must keep the
		// message_start buckets instead of zeroing them out.
		hasPositiveInput := src.InputTokens > 0 || src.HasPositiveCacheTokens()
		if src.HasInputTokens() && (src.InputTokens != 0 || src.HasPositiveCacheTokens()) {
			dst.InputTokens = src.InputTokens
		}
		if src.HasCacheReadInputTokens() && (src.CacheReadInputTokens != 0 || hasPositiveInput) {
			dst.CacheReadInputTokens = src.CacheReadInputTokens
		}
		if src.CacheReadInputTokens == 0 && src.CachedTokens > 0 {
			dst.CacheReadInputTokens = src.CachedTokens
		}
		if src.HasCacheCreationInputTokens() && (src.CacheCreationInputTokens != 0 || hasPositiveInput) {
			dst.CacheCreationInputTokens = src.CacheCreationInputTokens
		}
	}
	if src.CacheCreation != nil {
		hasPositiveInput := src.PromptTokens > 0 || src.InputTokens > 0 || src.HasPositiveCacheTokens()
		placeholderZeroTTL := !hasPositiveInput &&
			(src.HasInputTokens() || src.HasCacheCreationInputTokens() || src.HasCacheReadInputTokens())
		updatedDetail := false
		if value := src.CacheCreation.Ephemeral5mInputTokens; value != nil && (*value > 0 || !placeholderZeroTTL) {
			dst.CacheCreation5mTokens = max(*value, 0)
			updatedDetail = true
		}
		if value := src.CacheCreation.Ephemeral1hInputTokens; value != nil && (*value > 0 || !placeholderZeroTTL) {
			dst.CacheCreation1hTokens = max(*value, 0)
			updatedDetail = true
		}
		if !src.HasCacheCreationInputTokens() && updatedDetail {
			dst.CacheCreationInputTokens = dst.CacheCreation5mTokens + dst.CacheCreation1hTokens
		}
	} else if src.HasCacheCreationInputTokens() && src.CacheCreationInputTokens == 0 {
		dst.CacheCreation5mTokens = 0
		dst.CacheCreation1hTokens = 0
	}
	if src.HasOutputTokens() {
		dst.OutputTokens = src.OutputTokens
	}
	// 内置检索工具按次计费的来源；累计值取最大，避免流式重复事件被累加。
	if n := src.WebSearchRequests(); n > dst.WebSearchRequests {
		dst.WebSearchRequests = n
	}
}

func claudeUsageToAnthropicUsage(usage ClaudeUsage) apicompat.AnthropicUsage {
	out := apicompat.AnthropicUsage{
		InputTokens:              usage.InputTokens,
		OutputTokens:             usage.OutputTokens,
		CacheCreationInputTokens: usage.CacheCreationInputTokens,
		CacheReadInputTokens:     usage.CacheReadInputTokens,
	}
	if usage.CacheCreation5mTokens > 0 || usage.CacheCreation1hTokens > 0 {
		out.CacheCreation = &apicompat.AnthropicCacheCreation{
			Ephemeral5mInputTokens: &usage.CacheCreation5mTokens,
			Ephemeral1hInputTokens: &usage.CacheCreation1hTokens,
		}
	}
	if usage.WebSearchRequests > 0 {
		n := usage.WebSearchRequests
		out.ServerToolUse = &apicompat.AnthropicServerToolUse{WebSearchRequests: &n}
	}
	return out
}

// parseAnthropicSSEField parses an SSE field line in the form "field:value" or "field: value".
// According to the SSE spec (https://html.spec.whatwg.org/multipage/server-sent-events.html#event-stream-interpretation),
// the space after the colon is optional. This function handles both formats.
func parseAnthropicSSEField(line, field string) (string, bool) {
	prefix := field + ":"
	if !strings.HasPrefix(line, prefix) {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(line, prefix)), true
}

// handleResponsesBufferedStreamingResponse reads all Anthropic SSE events from
// the upstream streaming response, assembles them into a complete Anthropic
// response, converts to Responses API JSON format, and writes it to the client.
func (s *GatewayService) handleResponsesBufferedStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	clientToolMapping apicompat.ResponsesClientToolMapping,
	estimate anthropicEstimateSource,
) (*ForwardResult, error) {
	return s.handleAnthropicBridgeBufferedResponse(resp, c, anthropicBridgeBufferedSpec{
		logPrefix:       "forward_as_responses",
		logParseError:   true,
		originalModel:   originalModel,
		mappedModel:     mappedModel,
		reasoningEffort: reasoningEffort,
		startTime:       startTime,
		estimate:        estimate,
		writeError:      writeResponsesError,
		convertResponse: func(finalResp *apicompat.AnthropicResponse) any {
			responsesResp := apicompat.AnthropicToResponsesResponse(finalResp)
			responsesResp.Model = originalModel
			return responsesResp
		},
		transformBytes: func(respBytes []byte) ([]byte, error) {
			restored, _, err := apicompat.RestoreResponsesClientToolPayload(respBytes, clientToolMapping)
			if err != nil {
				return nil, fmt.Errorf("restore responses client tools: %w", err)
			}
			return restored, nil
		},
	})
}

// handleResponsesStreamingResponse reads Anthropic SSE events from upstream,
// converts each to Responses SSE events, and writes them to the client.
func (s *GatewayService) handleResponsesStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	clientToolMapping apicompat.ResponsesClientToolMapping,
	estimate anthropicEstimateSource,
) (*ForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")
	state := apicompat.NewAnthropicEventToResponsesState()
	state.Model = originalModel
	clientToolRestorer := apicompat.NewResponsesClientToolStreamRestorer(clientToolMapping)

	return s.handleAnthropicBridgeStreamingResponse(resp, c, anthropicBridgeStreamSpec{
		logPrefix:       "forward_as_responses",
		logParseError:   true,
		originalModel:   originalModel,
		mappedModel:     mappedModel,
		reasoningEffort: reasoningEffort,
		startTime:       startTime,
		estimate:        estimate,
		emitEvent: func(c *gin.Context, event *apicompat.AnthropicStreamEvent, directOutcome *directStreamOutcome, isDisconnected func() bool, markClientGone func(string)) (bool, bool) {
			events := apicompat.AnthropicEventToResponsesEvents(event, state)
			for _, evt := range events {
				payload, err := json.Marshal(evt)
				if err != nil {
					logger.L().Warn("forward_as_responses stream: failed to marshal event",
						zap.Error(err),
						zap.String("request_id", requestID),
					)
					continue
				}
				payload = reverseToolNamesIfPresent(c, payload)
				payloads, _, err := clientToolRestorer.RestoreEvent(payload)
				if err != nil {
					logger.L().Warn("forward_as_responses stream: failed to restore client tools",
						zap.Error(err),
						zap.String("request_id", requestID),
					)
					continue
				}
				for _, restored := range payloads {
					eventType := gjson.GetBytes(restored, "type").String()
					directOutcome.ObserveEvent(eventType)
					if eventType == "response.output_text.delta" && gjson.GetBytes(restored, "delta").String() != "" {
						directOutcome.MarkTextDelta()
					}
					if _, err := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", eventType, restored); err != nil {
						// Close the upstream at once; frames already read are still processed.
						markClientGone("client write failed")
						return false, true
					}
				}
			}
			if len(events) > 0 && !isDisconnected() {
				c.Writer.Flush()
			}
			return false, false
		},
		finalize: func(c *gin.Context, directOutcome *directStreamOutcome, isDisconnected func() bool, markClientGone func(string)) {
			if finalEvents := apicompat.FinalizeAnthropicResponsesStream(state); len(finalEvents) > 0 && !isDisconnected() {
				for _, evt := range finalEvents {
					directOutcome.ObserveResponsesEvent(&evt)
					sse, err := apicompat.ResponsesEventToSSE(evt)
					if err != nil {
						continue
					}
					out := string(reverseToolNamesIfPresent(c, []byte(sse)))
					if _, err := fmt.Fprint(c.Writer, out); err != nil {
						markClientGone("client write failed")
						break
					}
				}
				c.Writer.Flush()
			}
		},
	})
}

// appendRawJSON appends a JSON fragment string to existing raw JSON.
func appendRawJSON(existing json.RawMessage, fragment string) json.RawMessage {
	// Anthropic initializes tool_use.input to {} in content_block_start, then
	// streams the actual input through input_json_delta events. Treat that empty
	// object as a placeholder instead of prefixing it to the streamed JSON.
	var existingObject map[string]json.RawMessage
	isEmptyObject := json.Unmarshal(existing, &existingObject) == nil && existingObject != nil && len(existingObject) == 0
	if len(existing) == 0 || isEmptyObject {
		return json.RawMessage(fragment)
	}
	return json.RawMessage(string(existing) + fragment)
}

// writeResponsesError writes an error response in OpenAI Responses API format.
func writeResponsesError(c *gin.Context, statusCode int, code, message string) {
	MarkResponseCommitted(c)
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"code":    code,
			"message": ClientUpstreamErrorMessage(message),
		},
	})
}

// mapUpstreamStatusCode keeps upstream 4xx/5xx as-is. Only invalid codes become 502.
func mapUpstreamStatusCode(code int) int {
	if code >= 400 && code <= 599 {
		return code
	}
	return http.StatusBadGateway
}

// mergeResponsesPassthroughFieldsBestEffort merges the Responses top-level
// fields the bridge does not map into the converted Anthropic body. Merging is
// additive and conversion results win; a merge failure must never fail the
// request (the worst case is the previous behavior: the field is dropped).
func mergeResponsesPassthroughFieldsBestEffort(body []byte, fields map[string]json.RawMessage) []byte {
	if len(fields) == 0 {
		return body
	}
	merged, err := apicompat.MergeResponsesPassthroughFields(body, fields)
	if err != nil {
		logger.L().Debug("responses passthrough fields merge skipped",
			zap.Int("field_count", len(fields)),
			zap.Error(err),
		)
		return body
	}
	return merged
}

// forwardedInboundQueryKeys is the allow list of inbound query parameters the
// Responses -> Anthropic bridge copies onto the upstream URL. The Messages
// endpoint defines a single query parameter, beta (set by the Anthropic SDK and
// Claude Code). Any other key a client puts on POST /v1/responses either means
// something only to this gateway or steers the upstream (access_token, alt, key
// and the like act as credentials or response-format switches at some
// providers), so it is dropped. Keys match exactly (case-sensitive), as the
// upstream would read them.
var forwardedInboundQueryKeys = map[string]struct{}{"beta": {}}

// deniedInboundQueryKeys is the defence-in-depth deny list: credential-like names
// (compared case-insensitively, ignoring "-" and "_") never reach the upstream,
// even if forwardedInboundQueryKeys is widened later.
var deniedInboundQueryKeys = map[string]struct{}{
	"key": {}, "apikey": {}, "xapikey": {}, "token": {}, "accesstoken": {}, "authtoken": {},
	"idtoken": {}, "refreshtoken": {}, "bearer": {}, "authorization": {}, "auth": {},
	"secret": {}, "clientsecret": {}, "password": {}, "signature": {}, "sig": {},
}

var queryKeyNormalizer = strings.NewReplacer("-", "", "_", "")

const (
	// maxInboundQueryKeys: a normal client sends a couple of query parameters.
	// A request carrying more is not forwarded any of them.
	maxInboundQueryKeys = 16
	// maxForwardedQueryValueLen bounds the bytes of one forwarded value; a longer
	// value is dropped, not truncated.
	maxForwardedQueryValueLen = 64
)

func isCredentialQueryKey(key string) bool {
	_, denied := deniedInboundQueryKeys[queryKeyNormalizer.Replace(strings.ToLower(key))]
	return denied
}

// mergeInboundQueryParams copies the allow-listed inbound query parameters onto
// the converted upstream request. A parameter the upstream URL already carries
// (for example beta=true) is never overridden, the existing query string stays
// byte-for-byte as built, and new parameters are appended in key order.
func mergeInboundQueryParams(upstreamReq *http.Request, c *gin.Context) {
	if upstreamReq == nil || upstreamReq.URL == nil || c == nil || c.Request == nil || c.Request.URL == nil {
		return
	}
	inbound := c.Request.URL.Query()
	if len(inbound) == 0 || len(inbound) > maxInboundQueryKeys {
		return
	}
	current := upstreamReq.URL.Query()
	extra := url.Values{}
	for key, values := range inbound {
		if _, ok := forwardedInboundQueryKeys[key]; !ok || isCredentialQueryKey(key) {
			continue
		}
		if _, exists := current[key]; exists || len(values) == 0 || len(values[0]) > maxForwardedQueryValueLen {
			continue
		}
		extra[key] = values[:1]
	}
	if len(extra) == 0 {
		return
	}
	if upstreamReq.URL.RawQuery != "" {
		upstreamReq.URL.RawQuery += "&"
	}
	upstreamReq.URL.RawQuery += extra.Encode()
}

// convertedUpstreamErrorRawBodyMax caps how much of a non-JSON upstream body
// (for example a relay's HTML error page) may be used as the client-facing
// message when the upstream gave no error.message at all.
const convertedUpstreamErrorRawBodyMax = 512

// writeConvertedUpstreamError forwards a non-failover Anthropic upstream error to
// an OpenAI Responses client while preserving the upstream status code, error
// code/type and error text. It is a transport/envelope adaptation only: the
// message is never replaced with a generic "Upstream request failed" string.
//
// The text is still redacted at this client boundary (clientprivacy.Text): the
// upstream's own wording is kept, but upstream hosts/IPs/URLs, account or proxy
// identifiers, e-mail addresses and echoed credentials ("Incorrect API key
// provided: sk-…") must never reach the end user — that is what hides which
// relay/provider sits behind the gateway.
func writeConvertedUpstreamError(c *gin.Context, statusCode int, respBody []byte) {
	errorType := strings.TrimSpace(gjson.GetBytes(respBody, "error.type").String())
	errorCode := strings.TrimSpace(gjson.GetBytes(respBody, "error.code").String())
	message := strings.TrimSpace(gjson.GetBytes(respBody, "error.message").String())
	if message == "" {
		message = strings.TrimSpace(extractUpstreamErrorMessage(respBody))
	}
	if message == "" {
		message = truncateString(strings.TrimSpace(string(respBody)), convertedUpstreamErrorRawBodyMax)
	}
	if errorCode == "" {
		errorCode = errorType
	}
	if errorCode == "" {
		errorCode = "upstream_error"
	}
	writeResponsesError(c, mapUpstreamStatusCode(statusCode), sanitizeUpstreamErrorMessage(errorCode), sanitizeUpstreamErrorMessage(message))
}
