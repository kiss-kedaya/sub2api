package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// ForwardAsChatCompletions accepts an OpenAI Chat Completions API request body,
// converts it to Anthropic Messages format (chained via Responses format),
// forwards to the Anthropic upstream, and converts the response back to Chat
// Completions format. This enables Chat Completions clients to access Anthropic
// models through Anthropic platform groups.
func (s *GatewayService) ForwardAsChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	parsed *ParsedRequest,
) (*ForwardResult, error) {
	startTime := time.Now()

	// 分组级跨协议转换开关：Anthropic 平台分组收到 OpenAI 协议族请求（CC 入站），
	// 必须经 CC→Responses→Anthropic 转换链。关闭时返回携带 path/group_platform/
	// hint 的 400 PROTOCOL_MISMATCH，与 /v1/responses 同一份对外语义。
	if !CrossProtocolConversionAllowed(getAPIKeyFromContext(c)) {
		path, platform := inboundProtocolMismatchCoordinates(c, "/v1/chat/completions")
		WriteProtocolMismatchError(c, path, platform)
		return nil, CrossProtocolConversionError{}
	}

	// 1. Parse Chat Completions request
	var ccReq apicompat.ChatCompletionsRequest
	if err := json.Unmarshal(body, &ccReq); err != nil {
		return nil, fmt.Errorf("parse chat completions request: %w", err)
	}
	originalModel := ccReq.Model
	clientStream := ccReq.Stream
	includeUsage := ccReq.StreamOptions != nil && ccReq.StreamOptions.IncludeUsage

	// 2. Model mapping（提前解析，使 CC→Responses→Anthropic 默认 max_tokens 对映射后的 Kimi/MiniMax 模型也生效）
	mappedModel := resolveAnthropicBridgeMappedModel(account, originalModel)

	// Claude refuses (reasoning_extraction) when earlier turns show reasoning as
	// visible text, so strip history reasoning before chaining to Anthropic.
	if rejectsVisibleHistoryReasoning(mappedModel) {
		dropChatHistoryReasoning(ccReq.Messages)
	}

	// 3. Convert CC → Responses → Anthropic (chained conversion)
	anthropicReq, err := apicompat.ChatCompletionsToAnthropicRequestWithOptions(&ccReq, &apicompat.ChatCompletionsToResponsesOptions{
		ReplayAnthropicThinking: chatReplaysAnthropicThinking(mappedModel),
		TargetModel:             mappedModel,
	})
	if err != nil {
		return nil, fmt.Errorf("convert chat completions to anthropic: %w", err)
	}

	// 4. Force upstream streaming
	anthropicReq.Stream = true
	anthropicReq.Model = mappedModel

	logger.L().Debug("gateway forward_as_chat_completions: model mapping applied",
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
	if !account.IsOAuth() && !account.IsAnthropicAPIKeyPassthroughEnabled() {
		// OAuth accounts get their id from mimicry; anthropic_passthrough keeps zero mutation.
		anthropicBody = withChatCompletionsMetadataUserID(body, anthropicBody)
		if account.Platform == PlatformAnthropic && account.Type == AccountTypeAPIKey && isClaudeModel(mappedModel) {
			anthropicBody = withClaudeChatSessionFallback(c, anthropicBody)
		}
	}

	// Extract reasoning effort from CC request body. It is a pure function of the
	// request, computed before the upstream call because the result of a request the
	// client abandoned in flight carries it too.
	reasoningEffort := extractCCReasoningEffortFromBody(body, mappedModel, originalModel)
	// 国产模型默认 effort 补充：本路径是客户端 CC 请求 → Anthropic 上游，
	// 如果上游是 passback-required 国产模型 (Kimi-anthropic / GLM-anthropic / MiniMax)
	// 且客户端在 body 里传了 thinking.type=enabled，补中默认 effort。
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, mappedModel)

	return s.forwardAnthropicBridgeRequest(ctx, c, account, anthropicBridgeForwardSpec{
		startTime:                   startTime,
		originalModel:               originalModel,
		mappedModel:                 mappedModel,
		clientStream:                clientStream,
		reasoningEffort:             reasoningEffort,
		anthropicSystem:             anthropicReq.System,
		anthropicBody:               anthropicBody,
		kimiMediaValidationEndpoint: kimiMediaEndpointChatCompletions,
		retrySignatureStrip:         true,
		writeNonFailoverError: func(c *gin.Context, statusCode int, _ []byte, upstreamMsg string) {
			writeGatewayCCError(c, mapUpstreamStatusCode(statusCode), "server_error", upstreamMsg)
		},
		releaseCallerBuffers: func() {
			body = nil
			anthropicBody = nil
		},
		handleStreaming: func(resp *http.Response, estimate anthropicEstimateSource) (*ForwardResult, error) {
			return s.handleCCStreamingFromAnthropic(resp, c, originalModel, mappedModel, reasoningEffort, startTime, includeUsage, estimate)
		},
		handleBuffered: func(resp *http.Response, estimate anthropicEstimateSource) (*ForwardResult, error) {
			return s.handleCCBufferedFromAnthropic(resp, c, originalModel, mappedModel, reasoningEffort, startTime, estimate)
		},
	})
}

// extractCCReasoningEffortFromBody reads reasoning effort from a Chat Completions
// request body. It checks both nested (reasoning.effort) and flat (reasoning_effort)
// formats used by OpenAI-compatible clients.
func extractCCReasoningEffortFromBody(body []byte, modelCandidates ...string) *string {
	raw := strings.TrimSpace(gjson.GetBytes(body, "reasoning.effort").String())
	if raw == "" {
		raw = strings.TrimSpace(gjson.GetBytes(body, "reasoning_effort").String())
	}
	if raw == "" {
		return nil
	}
	model := firstNonEmpty(modelCandidates...)
	if model == "" {
		model = strings.TrimSpace(gjson.GetBytes(body, "model").String())
	}
	normalized := normalizeOpenAIUsageReasoningEffort(raw, model)
	if normalized == "" {
		return nil
	}
	return &normalized
}

// chatReplaysAnthropicThinking reports whether Chat carries signed thinking blocks for the
// upstream model: one that signs them, under a name /v1/messages also treats as Claude.
// A prefixed spelling such as anthropic/claude-opus-5-5 passes the first test only.
func chatReplaysAnthropicThinking(mappedModel string) bool {
	return claude.RequiresAdaptiveThinking(mappedModel) && ShouldPreFilterThinkingBlocks(mappedModel)
}

type thinkingBlockSpan struct {
	start int
	end   int
}

// thinkingBlockDeletions returns the edits that delete the thinking and redacted_thinking
// blocks of an Anthropic request, and any message left empty, each with one adjacent comma.
// It only reads body. Applying the edits leaves every other byte as first sent.
func thinkingBlockDeletions(body []byte) []thinkingBlockSpan {
	view := openAIWSPayloadStringView(body)
	var edits []thinkingBlockSpan
	deleteItems := func(items []gjson.Result, drop func(gjson.Result) bool) {
		kept := false
		for i, item := range items {
			if !drop(item) {
				kept = true
				continue
			}
			start, end := item.Index, item.Index+len(item.Raw)
			if kept {
				start = items[i-1].Index + len(items[i-1].Raw)
			} else if i+1 < len(items) {
				end = items[i+1].Index
			}
			edits = append(edits, thinkingBlockSpan{start: start, end: end})
		}
	}
	isThinking := func(block gjson.Result) bool {
		t := block.Get("type").String()
		return t == "thinking" || t == "redacted_thinking"
	}
	deleteItems(gjson.Get(view, "messages").Array(), func(msg gjson.Result) bool {
		content := msg.Get("content")
		if !content.IsArray() {
			return false
		}
		blocks := content.Array()
		if len(blocks) > 0 && !slices.ContainsFunc(blocks, func(b gjson.Result) bool { return !isThinking(b) }) {
			return true
		}
		deleteItems(blocks, isThinking)
		return false
	})
	return edits
}

func applyThinkingBlockDeletions(body []byte, deletions []thinkingBlockSpan) ([]byte, bool) {
	if len(deletions) == 0 {
		return nil, false
	}
	removed := 0
	pos := 0
	for _, d := range deletions {
		if d.start < pos || d.end < d.start || d.end > len(body) {
			return nil, false
		}
		removed += d.end - d.start
		pos = d.end
	}
	out := make([]byte, 0, len(body)-removed)
	pos = 0
	for _, d := range deletions {
		out = append(out, body[pos:d.start]...)
		pos = d.end
	}
	out = append(out, body[pos:]...)
	return out, true
}

// handleCCBufferedFromAnthropic reads Anthropic SSE events, assembles the full
// response, then converts Anthropic → Responses → Chat Completions.
func (s *GatewayService) handleCCBufferedFromAnthropic(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	estimate anthropicEstimateSource,
) (*ForwardResult, error) {
	return s.handleAnthropicBridgeBufferedResponse(resp, c, anthropicBridgeBufferedSpec{
		logPrefix:       "forward_as_cc",
		originalModel:   originalModel,
		mappedModel:     mappedModel,
		reasoningEffort: reasoningEffort,
		startTime:       startTime,
		estimate:        estimate,
		writeError:      writeGatewayCCError,
		convertResponse: func(finalResp *apicompat.AnthropicResponse) any {
			if chatReplaysAnthropicThinking(mappedModel) {
				finalResp.Model = mappedModel
			}
			responsesResp := apicompat.AnthropicToResponsesResponse(finalResp)
			return apicompat.ResponsesToChatCompletionsWithConfig(responsesResp, originalModel, apicompat.ResponsesToChatCompletionsOptions{
				AnthropicReasoningDetails: chatReplaysAnthropicThinking(mappedModel),
			})
		},
	})
}

// handleCCStreamingFromAnthropic reads Anthropic SSE events, converts each
// to Responses events, then to Chat Completions chunks, and writes them.
func (s *GatewayService) handleCCStreamingFromAnthropic(
	resp *http.Response,
	c *gin.Context,
	originalModel string,
	mappedModel string,
	reasoningEffort *string,
	startTime time.Time,
	includeUsage bool,
	estimate anthropicEstimateSource,
) (*ForwardResult, error) {
	anthState := apicompat.NewAnthropicEventToResponsesState()
	anthState.Model = originalModel
	anthState.PreserveThinkingSignatures = chatReplaysAnthropicThinking(mappedModel)
	ccState := apicompat.NewResponsesEventToChatState()
	ccState.Model = originalModel
	ccState.IncludeUsage = includeUsage
	ccState.AnthropicReasoningDetails = chatReplaysAnthropicThinking(mappedModel)

	writeChunk := func(c *gin.Context, directOutcome *directStreamOutcome, isDisconnected func() bool, markClientGone func(string), chunk apicompat.ChatCompletionsChunk) bool {
		if isDisconnected() {
			return false
		}
		directOutcome.ObserveChatChunk(chunk)
		sse, err := apicompat.ChatChunkToSSE(chunk)
		if err != nil {
			return false
		}
		// Reverse tool name mapping: fake → real, per-chunk bytes.Replace.
		// c 可能持有请求侧注入的 ToolNameRewrite；无则仅做静态前缀还原。
		out := string(reverseToolNamesIfPresent(c, []byte(sse)))
		if _, err := fmt.Fprint(c.Writer, out); err != nil {
			markClientGone("client write failed")
		}
		return false
	}

	return s.handleAnthropicBridgeStreamingResponse(resp, c, anthropicBridgeStreamSpec{
		logPrefix:       "forward_as_cc",
		originalModel:   originalModel,
		mappedModel:     mappedModel,
		reasoningEffort: reasoningEffort,
		startTime:       startTime,
		estimate:        estimate,
		handlePing: func(c *gin.Context, isDisconnected func() bool, markClientGone func(string)) bool {
			if isDisconnected() {
				return true
			}
			// OpenAI 流客户端不认 event: ping。改写成注释心跳，避免长请求被当断流。
			if _, err := fmt.Fprint(c.Writer, ": ping\n\n"); err != nil {
				markClientGone("client write failed")
				return true
			}
			c.Writer.Flush()
			return true
		},
		emitEvent: func(c *gin.Context, event *apicompat.AnthropicStreamEvent, directOutcome *directStreamOutcome, isDisconnected func() bool, markClientGone func(string)) (bool, bool) {
			responsesEvents := apicompat.AnthropicEventToResponsesEvents(event, anthState)
			for _, resEvt := range responsesEvents {
				ccChunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
				for _, chunk := range ccChunks {
					if writeChunk(c, directOutcome, isDisconnected, markClientGone, chunk) {
						return true, false
					}
				}
			}
			if !isDisconnected() {
				c.Writer.Flush()
			}
			return false, false
		},
		finalize: func(c *gin.Context, directOutcome *directStreamOutcome, isDisconnected func() bool, markClientGone func(string)) {
			finalResEvents := apicompat.FinalizeAnthropicResponsesStream(anthState)
			for _, resEvt := range finalResEvents {
				ccChunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
				for _, chunk := range ccChunks {
					writeChunk(c, directOutcome, isDisconnected, markClientGone, chunk) //nolint:errcheck
				}
			}
			finalCCChunks := apicompat.FinalizeResponsesChatStream(ccState)
			for _, chunk := range finalCCChunks {
				writeChunk(c, directOutcome, isDisconnected, markClientGone, chunk) //nolint:errcheck
			}
			if !isDisconnected() {
				directOutcome.MarkCompleted()
				if _, err := fmt.Fprint(c.Writer, "data: [DONE]\n\n"); err != nil {
					markClientGone("client write failed")
				}
				c.Writer.Flush()
			}
		},
	})
}

// writeGatewayCCError writes an error in OpenAI Chat Completions format for
// the Anthropic-upstream CC forwarding path.
func writeGatewayCCError(c *gin.Context, statusCode int, errType, message string) {
	MarkResponseCommitted(c)
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessage(message),
		},
	})
}
