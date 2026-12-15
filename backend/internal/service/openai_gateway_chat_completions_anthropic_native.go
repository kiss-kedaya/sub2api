package service

// 国产供应商 Anthropic 协议账号的 CC 入站反向路径。
//
// 客户端说 OpenAI Chat Completions、上游是供应商原生 Anthropic 端点
// （api_protocol=anthropic）时的交叉组合：请求 CC→Responses→Anthropic 转换，
// 响应 Anthropic→Responses→CC 转换。转换链与 Anthropic 平台的
// gateway_forward_as_chat_completions.go 完全一致（复用同一组 apicompat
// 状态机），仅上游发送/错误处理对齐 OpenAI 网关语义。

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
	"go.uber.org/zap"
)

// forwardChatCompletionsViaNativeAnthropic serves OpenAI /v1/chat/completions
// clients through a CN provider's native Anthropic endpoint.
//
// Conversion chain:
//
//	Request:  Chat Completions → Responses → Anthropic (chained)
//	Response: Anthropic events → Responses events → CC chunks (chained state machines)
func (s *OpenAIGatewayService) forwardChatCompletionsViaNativeAnthropic(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	defaultMappedModel string,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()

	// 1. Parse Chat Completions request
	var ccReq apicompat.ChatCompletionsRequest
	if err := json.Unmarshal(body, &ccReq); err != nil {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return nil, fmt.Errorf("parse chat completions request: %w", err)
	}
	originalModel := ccReq.Model
	if strings.TrimSpace(originalModel) == "" {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return nil, fmt.Errorf("missing model in request")
	}
	clientStream := ccReq.Stream
	includeUsage := ccReq.StreamOptions != nil && ccReq.StreamOptions.IncludeUsage

	// 2. Model mapping（OpenAI 网关统一入口的映射语义，提前解析以便默认 max_tokens 按目标模型生效）
	billingModel := resolveOpenAIForwardModel(account, originalModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)

	// 3. Convert CC → Responses → Anthropic (chained conversion)
	anthropicReq, err := apicompat.ChatCompletionsToAnthropicRequestWithOptions(&ccReq, &apicompat.ChatCompletionsToResponsesOptions{
		PreserveReasoningContent: account.Platform == PlatformDeepseek,
		PreserveSafetyCheck:      account.Platform == PlatformDeepseek,
		TargetModel:              upstreamModel,
	})
	if err != nil {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "Failed to convert request")
		return nil, fmt.Errorf("convert chat completions to anthropic: %w", err)
	}
	anthropicReq.Model = upstreamModel

	// 4. Force upstream streaming（客户端原始终决定响应格式；
	// 上游恒为流式，非流式由缓冲路径组装）。
	anthropicReq.Stream = true

	logger.L().Debug("openai chat_completions: forwarding via native anthropic endpoint",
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

	reasoningEffort := extractCCReasoningEffortFromBody(body, upstreamModel, billingModel, originalModel)
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, billingModel)

	return s.forwardViaNativeAnthropicCommon(ctx, c, account, openAINativeAnthropicForwardSpec{
		startTime:                   startTime,
		originalModel:               originalModel,
		billingModel:                billingModel,
		upstreamModel:               upstreamModel,
		clientStream:                clientStream,
		reasoningEffort:             reasoningEffort,
		anthropicBody:               anthropicBody,
		kimiMediaValidationEndpoint: kimiMediaEndpointChatCompletions,
		writeError:                  writeChatCompletionsError,
		releaseCallerBuffers: func() {
			body = nil
			anthropicBody = nil
		},
		handleStreaming: func(resp *http.Response) (*OpenAIForwardResult, error) {
			return s.handleCCStreamingFromNativeAnthropicForAccount(resp, c, account, originalModel, billingModel, upstreamModel, reasoningEffort, startTime, includeUsage, account.Platform == PlatformDeepseek)
		},
		handleBuffered: func(resp *http.Response) (*OpenAIForwardResult, error) {
			return s.handleCCBufferedFromNativeAnthropicForAccount(resp, c, account, originalModel, billingModel, upstreamModel, reasoningEffort, startTime, account.Platform == PlatformDeepseek)
		},
	})
}

// handleCCBufferedFromNativeAnthropic reads Anthropic SSE events, assembles the
// full response, then converts Anthropic → Responses → Chat Completions.
func (s *OpenAIGatewayService) handleCCBufferedFromNativeAnthropic(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	requireReasoningContent ...bool,
) (*OpenAIForwardResult, error) {
	return s.handleCCBufferedFromNativeAnthropicForAccount(resp, c, nil, originalModel, billingModel, upstreamModel, reasoningEffort, startTime, requireReasoningContent...)
}

func (s *OpenAIGatewayService) handleCCBufferedFromNativeAnthropicForAccount(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	requireReasoningContent ...bool,
) (*OpenAIForwardResult, error) {
	reqReasoning := len(requireReasoningContent) > 0 && requireReasoningContent[0]
	return s.handleNativeAnthropicBufferedCommon(resp, c, openAINativeAnthropicBufferedSpec{
		account:         account,
		logPrefix:       "openai cc via native anthropic buffered",
		incompletePath:  "cc_native_anthropic_buffered",
		originalModel:   originalModel,
		billingModel:    billingModel,
		upstreamModel:   upstreamModel,
		reasoningEffort: reasoningEffort,
		startTime:       startTime,
		writeError:      writeChatCompletionsError,
		convertResponse: func(finalResp *apicompat.AnthropicResponse) any {
			responsesResp := apicompat.AnthropicToResponsesResponse(finalResp)
			return apicompat.ResponsesToChatCompletionsWithOptions(responsesResp, originalModel, reqReasoning)
		},
	})
}

// handleCCStreamingFromNativeAnthropic reads Anthropic SSE events, converts each
// to Responses events, then to Chat Completions chunks, and writes them.
func (s *OpenAIGatewayService) handleCCStreamingFromNativeAnthropic(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	includeUsage bool,
	requireReasoningContent ...bool,
) (*OpenAIForwardResult, error) {
	return s.handleCCStreamingFromNativeAnthropicForAccount(resp, c, nil, originalModel, billingModel, upstreamModel, reasoningEffort, startTime, includeUsage, requireReasoningContent...)
}

func (s *OpenAIGatewayService) handleCCStreamingFromNativeAnthropicForAccount(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	reasoningEffort *string,
	startTime time.Time,
	includeUsage bool,
	requireReasoningContent ...bool,
) (*OpenAIForwardResult, error) {
	anthState := apicompat.NewAnthropicEventToResponsesState()
	anthState.Model = originalModel
	ccState := apicompat.NewResponsesEventToChatState()
	ccState.RequireReasoningContent = len(requireReasoningContent) > 0 && requireReasoningContent[0]
	ccState.Model = originalModel
	ccState.IncludeUsage = includeUsage

	writeChunk := func(env *openAINativeAnthropicStreamEnv, chunk apicompat.ChatCompletionsChunk) {
		if env.isDisconnected() {
			return
		}
		env.directOutcome.ObserveChatChunk(chunk)
		sse, err := apicompat.ChatChunkToSSE(chunk)
		if err != nil {
			return
		}
		out := string(reverseToolNamesIfPresent(env.c, []byte(sse)))
		if _, err := fmt.Fprint(env.c.Writer, out); err != nil {
			env.markDisconnected()
			env.watch.Disconnect()
		}
	}

	return s.handleNativeAnthropicStreamingCommon(resp, c, openAINativeAnthropicStreamSpec{
		account:         account,
		logPrefix:       "openai cc via native anthropic stream",
		incompletePath:  "cc_native_anthropic_stream",
		errorStreamKind: "chat",
		originalModel:   originalModel,
		billingModel:    billingModel,
		upstreamModel:   upstreamModel,
		reasoningEffort: reasoningEffort,
		startTime:       startTime,
		emitEvent: func(env *openAINativeAnthropicStreamEnv, event *apicompat.AnthropicStreamEvent, clientGone bool) {
			if clientGone {
				return
			}
			responsesEvents := apicompat.AnthropicEventToResponsesEvents(event, anthState)
			for _, resEvt := range responsesEvents {
				ccChunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
				for _, chunk := range ccChunks {
					writeChunk(env, chunk)
				}
			}
			if !env.isDisconnected() && len(responsesEvents) > 0 {
				env.c.Writer.Flush()
			}
		},
		finalize: func(env *openAINativeAnthropicStreamEnv) {
			// Finalize both state machines（客户端已断开时仍执行，保证 usage 汇总完整）。
			finalResEvents := apicompat.FinalizeAnthropicResponsesStream(anthState)
			for _, resEvt := range finalResEvents {
				ccChunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
				for _, chunk := range ccChunks {
					writeChunk(env, chunk)
				}
			}
			finalCCChunks := apicompat.FinalizeResponsesChatStream(ccState)
			for _, chunk := range finalCCChunks {
				writeChunk(env, chunk)
			}

			if !env.isDisconnected() {
				env.directOutcome.MarkCompleted()
				sealingDone := !env.watch.TerminalDelivered() && env.watch.BeginTerminalDelivery(env.isDisconnected())
				if _, err := fmt.Fprint(env.c.Writer, "data: [DONE]\n\n"); err != nil {
					env.markDisconnected()
					if sealingDone {
						env.watch.AbortTerminalDelivery()
					}
				} else {
					env.c.Writer.Flush()
				}
			}
		},
	})
}
