package service

// 国产供应商 Anthropic 协议账号的 Responses 入站反向路径。
//
// 客户端说 OpenAI Responses（/v1/responses，Codex 等）、上游是供应商原生
// Anthropic 端点（api_protocol=anthropic）时的交叉组合：请求 Responses→Anthropic
// 单次转换，响应 Anthropic 事件→Responses 事件转换。转换链与 Anthropic 平台的
// gateway_forward_as_responses.go 完全一致（复用同一组 apicompat 状态机），仅上游
// 发送/错误处理对齐 OpenAI 网关语义（模型映射、failover、transport error）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// forwardResponsesViaNativeAnthropic serves OpenAI /v1/responses clients through
// a CN provider's native Anthropic endpoint.
//
// Conversion chain:
//
//	Request:  Responses → Anthropic (single conversion)
//	Response: Anthropic events → Responses events (stream state machine)
func (s *OpenAIGatewayService) forwardResponsesViaNativeAnthropic(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	defaultMappedModel string,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()

	// 1. Lower Codex client-side tools to function tools understood by Anthropic.
	adaptedBody, clientToolMapping, err := adaptResponsesClientToolsForAnthropic(body)
	if err != nil {
		writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", "Failed to adapt request tools")
		return nil, fmt.Errorf("adapt responses client tools: %w", err)
	}

	// 2. Parse Responses request
	var responsesReq apicompat.ResponsesRequest
	if err := json.Unmarshal(adaptedBody, &responsesReq); err != nil {
		writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return nil, fmt.Errorf("parse responses request: %w", err)
	}
	if responsesReq.MaxOutputTokens == nil {
		responsesReq.MaxOutputTokens = fallbackResponsesMaxOutputTokens(adaptedBody)
	}
	originalModel := responsesReq.Model
	if strings.TrimSpace(originalModel) == "" {
		writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return nil, fmt.Errorf("missing model in request")
	}
	clientStream := responsesReq.Stream

	// 3. Model mapping（OpenAI 网关统一入口的映射语义，提前解析以便默认 max_tokens 按目标模型生效）
	billingModel := resolveOpenAIForwardModel(account, originalModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if err := prevalidateKimiResponsesMediaBeforeConversion(account, upstreamModel, adaptedBody); err != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointResponses, err)
		return nil, err
	}

	// 4. Convert Responses → Anthropic。国产 Anthropic 协议端点保持 2.3.153 转换口径。
	anthropicReq, passthroughFields, err := apicompat.ResponsesToAnthropicRequestWithPassthrough(&responsesReq, adaptedBody, &apicompat.ResponsesToAnthropicOptions{
		PreserveReasoningText:      account.Platform == PlatformDeepseek,
		PreserveSafetyCheck:        account.Platform == PlatformDeepseek,
		PreservePromptCacheOptions: account.Platform == PlatformKimi,
		TargetModel:                upstreamModel,
	})
	if err != nil {
		writeResponsesError(c, http.StatusBadRequest, "invalid_request_error", "Failed to convert request")
		return nil, fmt.Errorf("convert responses to anthropic: %w", err)
	}
	anthropicReq.Model = upstreamModel

	reasoningEffort := extractAnthropicForwardedReasoningEffort(anthropicReq, body, upstreamModel, billingModel, originalModel)
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, billingModel)

	// 5. Force upstream streaming（客户端原始终决定响应格式；
	// 上游恒为流式，非流式由缓冲路径组装）。
	anthropicReq.Stream = true

	logger.L().Debug("openai responses: forwarding via native anthropic endpoint",
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("billing_model", billingModel),
		zap.String("upstream_model", upstreamModel),
		zap.Bool("client_stream", clientStream),
	)

	anthropicBody, err := json.Marshal(anthropicReq)
	if err != nil {
		return nil, fmt.Errorf("marshal anthropic request: %w", err)
	}
	anthropicBody = mergeResponsesPassthroughFieldsBestEffort(anthropicBody, passthroughFields)

	return s.forwardViaNativeAnthropicCommon(ctx, c, account, openAINativeAnthropicForwardSpec{
		startTime:                   startTime,
		originalModel:               originalModel,
		billingModel:                billingModel,
		upstreamModel:               upstreamModel,
		clientStream:                clientStream,
		reasoningEffort:             reasoningEffort,
		anthropicBody:               anthropicBody,
		kimiMediaValidationEndpoint: kimiMediaEndpointResponses,
		writeError:                  writeResponsesError,
		releaseCallerBuffers: func() {
			body = nil
			adaptedBody = nil
			anthropicBody = nil
		},
		handleStreaming: func(resp *http.Response) (*OpenAIForwardResult, error) {
			return s.handleResponsesStreamingFromNativeAnthropicForAccount(resp, c, account, originalModel, billingModel, upstreamModel, reasoningEffort, startTime, clientToolMapping)
		},
		handleBuffered: func(resp *http.Response) (*OpenAIForwardResult, error) {
			return s.handleResponsesBufferedFromNativeAnthropicForAccount(resp, c, account, originalModel, billingModel, upstreamModel, reasoningEffort, startTime, clientToolMapping)
		},
	})
}

// anthropicCompatOutcome retains provider failures until a successful stop,
// since converters otherwise ignore error events and synthesize successful endings.
type anthropicCompatOutcome struct {
	failed bool
	source []byte
}

func (o *anthropicCompatOutcome) observe(event *apicompat.AnthropicStreamEvent, eventType string, payload []byte) {
	if event.Type == "" {
		event.Type = eventType
	}
	if event.Type == "error" || eventType == "error" {
		o.failed = true
		o.source = append(o.source[:0], payload...)
		return
	}
	if event.Type == "message_stop" {
		o.failed = false
		o.source = nil
	}
}

// handleResponsesBufferedFromNativeAnthropic reads Anthropic SSE events, assembles
// the full response, then converts Anthropic → Responses.
func (s *OpenAIGatewayService) handleResponsesBufferedFromNativeAnthropic(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	clientToolMapping apicompat.ResponsesClientToolMapping,
) (*OpenAIForwardResult, error) {
	return s.handleResponsesBufferedFromNativeAnthropicForAccount(resp, c, nil, originalModel, billingModel, upstreamModel, reasoningEffort, startTime, clientToolMapping)
}

func (s *OpenAIGatewayService) handleResponsesBufferedFromNativeAnthropicForAccount(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	clientToolMapping apicompat.ResponsesClientToolMapping,
) (*OpenAIForwardResult, error) {
	sawSynthCacheBuckets := false
	sawExplicitCacheCreationBuckets := false

	return s.handleNativeAnthropicBufferedCommon(resp, c, openAINativeAnthropicBufferedSpec{
		account:            account,
		logPrefix:          "openai responses via native anthropic buffered",
		incompletePath:     "responses_native_anthropic_buffered",
		originalModel:      originalModel,
		billingModel:       billingModel,
		upstreamModel:      upstreamModel,
		reasoningEffort:    reasoningEffort,
		startTime:          startTime,
		detectRawJSONError: true,
		writeError:         writeResponsesError,
		onEventParsed: func(event *apicompat.AnthropicStreamEvent, payload []byte) {
			if event.Type == "message_start" && event.Message != nil {
				if event.Message.Usage.CacheCreation != nil {
					sawExplicitCacheCreationBuckets = true
				}
				if !sawSynthCacheBuckets {
					if _, _, parsed := parseCacheCreationBucketsFromJSONBytes(payload); parsed {
						sawSynthCacheBuckets = true
					}
				}
			}
			if event.Type == "message_delta" && event.Usage != nil {
				if event.Usage.CacheCreation != nil {
					sawExplicitCacheCreationBuckets = true
				} else if event.Usage.HasCacheCreationInputTokens() && event.Usage.CacheCreationInputTokens == 0 {
					sawExplicitCacheCreationBuckets = false
				}
			}
		},
		beforeFinalize: func(usage *ClaudeUsage) {
			applyMSHCacheWriteBucketsToClaudeUsage(usage, resp.Header, sawExplicitCacheCreationBuckets)
		},
		convertResponse: func(finalResp *apicompat.AnthropicResponse) any {
			responsesResp := apicompat.AnthropicToResponsesResponse(finalResp)
			responsesResp.Model = originalModel
			return responsesResp
		},
		writeExtraHeaders: func(c *gin.Context, resp *http.Response, usage *ClaudeUsage) {
			if account != nil && account.Platform == PlatformKimi && sawSynthCacheBuckets {
				// Use final reconciled usage so an authoritative message_delta zero
				// cannot publish stale provisional message_start counts in buffered headers.
				finalFive, finalOne := usage.CacheCreation5mTokens, usage.CacheCreation1hTokens
				if usage.CacheCreationInputTokens == 0 {
					finalFive, finalOne = 0, 0
				}
				writeSyntheticMSHCacheWriteHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter, finalFive, finalOne)
			}
		},
		transformBytes: func(respBytes []byte, usage *ClaudeUsage) ([]byte, error) {
			restored, _, err := apicompat.RestoreResponsesClientToolPayload(respBytes, clientToolMapping)
			if err != nil {
				return nil, fmt.Errorf("restore responses client tools: %w", err)
			}
			if usage.CacheCreationInputTokens > 0 && (usage.CacheCreation5mTokens > 0 || usage.CacheCreation1hTokens > 0) {
				restored = injectResponsesCacheCreationWithBuckets(restored, usage.CacheCreation5mTokens, usage.CacheCreation1hTokens)
			}
			return restored, nil
		},
	})
}

// handleResponsesStreamingFromNativeAnthropic reads Anthropic SSE events, converts
// each to Responses SSE events, and writes them to the client.
func (s *OpenAIGatewayService) handleResponsesStreamingFromNativeAnthropic(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	clientToolMapping apicompat.ResponsesClientToolMapping,
) (*OpenAIForwardResult, error) {
	return s.handleResponsesStreamingFromNativeAnthropicForAccount(resp, c, nil, originalModel, billingModel, upstreamModel, reasoningEffort, startTime, clientToolMapping)
}

func (s *OpenAIGatewayService) handleResponsesStreamingFromNativeAnthropicForAccount(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	clientToolMapping apicompat.ResponsesClientToolMapping,
) (*OpenAIForwardResult, error) {
	headerCacheFiveMinute, headerCacheOneHour, headerCacheBucketsOK := ParseMSHCacheWriteBuckets(resp.Header)
	var synthCacheFiveMinute, synthCacheOneHour int
	sawSynthCacheBuckets := false
	sawExplicitCacheCreationBuckets := false

	state := apicompat.NewAnthropicEventToResponsesState()
	state.Model = originalModel
	clientToolRestorer := apicompat.NewResponsesClientToolStreamRestorer(clientToolMapping)

	emitResponsesBatch := func(env *openAINativeAnthropicStreamEnv, events []apicompat.ResponsesStreamEvent, disconnectOnErr bool) bool {
		wrote := false
		for _, evt := range events {
			payload, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			payload = reverseToolNamesIfPresent(env.c, payload)
			payloads, _, err := clientToolRestorer.RestoreEvent(payload)
			if err != nil {
				continue
			}
			for _, restored := range payloads {
				if env.usage.CacheCreationInputTokens > 0 {
					five, one := env.usage.CacheCreation5mTokens, env.usage.CacheCreation1hTokens
					if five == 0 && one == 0 && headerCacheBucketsOK && !sawExplicitCacheCreationBuckets {
						five, one = headerCacheFiveMinute, headerCacheOneHour
					}
					if five > 0 || one > 0 {
						if injected, ok := InjectResponsesCacheCreationIntoDataBytes(restored, five, one); ok {
							restored = injected
						}
					}
				}
				env.commitHeaders()
				eventType := gjson.GetBytes(restored, "type").String()
				env.directOutcome.ObserveEvent(eventType)
				if eventType == "response.output_text.delta" && gjson.GetBytes(restored, "delta").String() != "" {
					env.directOutcome.MarkTextDelta()
				}
				isTerminal := eventType == "response.completed" || eventType == "response.done" || eventType == "response.incomplete"
				sealingTerminal := isTerminal && !env.watch.TerminalDelivered() && env.watch.BeginTerminalDelivery(env.isDisconnected())
				if _, err := fmt.Fprintf(env.c.Writer, "event: %s\ndata: %s\n\n", eventType, restored); err != nil {
					env.markDisconnected()
					if sealingTerminal {
						env.watch.AbortTerminalDelivery()
					} else if disconnectOnErr {
						env.watch.Disconnect()
					}
					return wrote
				}
				wrote = true
			}
			if env.isDisconnected() {
				break
			}
		}
		return wrote
	}

	return s.handleNativeAnthropicStreamingCommon(resp, c, openAINativeAnthropicStreamSpec{
		account:         account,
		logPrefix:       "openai responses via native anthropic stream",
		incompletePath:  "responses_native_anthropic_stream",
		errorStreamKind: "responses",
		originalModel:   originalModel,
		billingModel:    billingModel,
		upstreamModel:   upstreamModel,
		reasoningEffort: reasoningEffort,
		startTime:       startTime,
		deferHeaders:    account != nil && account.Platform == PlatformKimi,
		writeExtraHeaders: func(c *gin.Context, resp *http.Response) {
			if account != nil && account.Platform == PlatformKimi && sawSynthCacheBuckets {
				writeSyntheticMSHCacheWriteHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter, synthCacheFiveMinute, synthCacheOneHour)
			}
		},
		onRawEvent: func(event *apicompat.AnthropicStreamEvent, payload []byte) {
			if !sawSynthCacheBuckets && event.Type == "message_start" {
				if five, one, parsed := parseCacheCreationBucketsFromJSONBytes(payload); parsed {
					synthCacheFiveMinute, synthCacheOneHour, sawSynthCacheBuckets = five, one, true
				}
			}
		},
		onUsageEvent: func(event *apicompat.AnthropicStreamEvent) {
			if event.Type == "message_delta" && event.Usage != nil {
				if event.Usage.CacheCreation != nil {
					sawExplicitCacheCreationBuckets = true
				} else if event.Usage.HasCacheCreationInputTokens() && event.Usage.CacheCreationInputTokens == 0 {
					sawExplicitCacheCreationBuckets = false
				}
			}
			if event.Type == "message_start" && event.Message != nil && event.Message.Usage.CacheCreation != nil {
				sawExplicitCacheCreationBuckets = true
			}
		},
		beforeBuildUsage: func(usage *ClaudeUsage) {
			applyMSHCacheWriteBucketsToClaudeUsage(usage, resp.Header, sawExplicitCacheCreationBuckets)
		},
		emitEvent: func(env *openAINativeAnthropicStreamEnv, event *apicompat.AnthropicStreamEvent, clientGone bool) {
			events := apicompat.AnthropicEventToResponsesEvents(event, state)
			if clientGone {
				return
			}
			emitResponsesBatch(env, events, true)
			if len(events) > 0 && !env.isDisconnected() {
				env.c.Writer.Flush()
			}
		},
		finalize: func(env *openAINativeAnthropicStreamEnv) {
			if finalEvents := apicompat.FinalizeAnthropicResponsesStream(state); len(finalEvents) > 0 && !env.isDisconnected() {
				if emitResponsesBatch(env, finalEvents, false) {
					env.c.Writer.Flush()
				}
			}
		},
	})
}
