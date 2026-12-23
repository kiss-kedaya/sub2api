package service

import (
	"context"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// OpenAI Responses streams report usage only on the terminal frame. A stream that
// ends without one (the client left, the upstream was cut or stalled) leaves the
// parsed usage at zero and the handler would record nothing. The billing policy for
// that case, and the protocol neutral input estimate, live in
// incomplete_request_usage.go; this file maps them onto OpenAIUsage.
//
// A usage figure the upstream really reported is never overwritten, and a stream
// that reached a terminal frame (response.completed / failed / error) is never
// estimated.

// estimateIncompleteStreamOutputTokens estimates the output tokens of the content
// accumulated from stream deltas (visible text, refusal, reasoning summary,
// function-call name and arguments). Hidden reasoning tokens are not streamed and
// custom tool input deltas are not accumulated, so this is a lower bound.
// It returns 0 when nothing was produced.
func estimateIncompleteStreamOutputTokens(acc *apicompat.BufferedResponseAccumulator) int {
	if acc == nil || !acc.HasContent() {
		return 0
	}
	total := 0
	for _, item := range acc.BuildOutput() {
		for _, summary := range item.Summary {
			total += apicompat.EstimateTokensForTextFast(summary.Text)
		}
		for _, part := range item.Content {
			total += apicompat.EstimateTokensForTextFast(part.Text)
			total += apicompat.EstimateTokensForTextFast(part.Refusal)
		}
		total += apicompat.EstimateTokensForTextFast(item.Name)
		total += apicompat.EstimateTokensForTextFast(item.Arguments)
	}
	return total
}

// fillIncompleteStreamUsage applies the estimates field by field for a stream that
// ended without authoritative final usage and returns what it filled in (0 when
// untouched). Output is raised to the observed estimate when the incomplete stream
// delivered more output than any provisional count reported so far (larger reported
// counts are preserved). Input is filled from the request only when the upstream
// reported no input side at all; InputTokens stays the total (as OpenAI reports it)
// and CacheReadInputTokens carries the cache-priced share of it.
func fillIncompleteStreamUsage(usage *OpenAIUsage, outputEstimate int, requestBody []byte) (filledOutput, filledInput int) {
	return fillIncompleteStreamUsageWithFinal(usage, outputEstimate, requestBody, false)
}

// fillIncompleteStreamUsageWithFinal behaves like fillIncompleteStreamUsage except
// that when hasFinalOutput is true, a positive reported OutputTokens figure is
// treated as authoritative final usage and preserved verbatim.
func fillIncompleteStreamUsageWithFinal(usage *OpenAIUsage, outputEstimate int, requestBody []byte, hasFinalOutput bool) (filledOutput, filledInput int) {
	filledOutput, _, _, filledInput = fillIncompleteStreamUsageWithCap(usage, outputEstimate, requestBody, 0, false, 0, hasFinalOutput)
	return filledOutput, filledInput
}

func fillIncompleteStreamUsageWithCap(usage *OpenAIUsage, outputEstimate int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, hasFinalOutput bool) (filledOutput, rawOutput, effectiveCap, filledInput int) {
	return fillIncompleteStreamUsageWithCapForProtocol(usage, outputEstimate, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, hasFinalOutput, incompleteProtocolOpenAIResponses)
}

func fillIncompleteStreamUsageWithCapForProtocol(usage *OpenAIUsage, outputEstimate int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, hasFinalOutput bool, protocol incompleteRequestProtocol, models ...string) (filledOutput, rawOutput, effectiveCap, filledInput int) {
	return fillIncompleteStreamUsageWithCapForContext(context.Background(), usage, outputEstimate, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, hasFinalOutput, protocol, models...)
}

func fillIncompleteStreamUsageWithCapForContext(ctx context.Context, usage *OpenAIUsage, outputEstimate int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, hasFinalOutput bool, protocol incompleteRequestProtocol, models ...string) (filledOutput, rawOutput, effectiveCap, filledInput int) {
	if usage == nil {
		return 0, 0, 0, 0
	}
	if outputEstimate > 0 && usage.ImageOutputTokens == 0 {
		rawOutput = outputEstimate
		effectiveCap = outputCap
		if effectiveCap <= 0 {
			modelMax := resolveModelMaxOutputTokens(nil, nil, models...)
			if modelMax <= 0 && len(requestBody) > 0 {
				modelMax = resolveModelMaxOutputTokens(nil, nil, extractJSONModelFromBody(requestBody))
			}
			effectiveCap = resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(requestBody, protocol), modelMax)
		}
		clamped, _ := clampIncompleteOutputTokens(outputEstimate, effectiveCap)
		if usage.OutputTokens == 0 || (!hasFinalOutput && clamped > usage.OutputTokens) {
			usage.OutputTokens = clamped
			filledOutput = clamped
		}
	}
	if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 &&
		usage.CacheCreationInputTokens == 0 && usage.ImageInputTokens == 0 {
		inputTokens := precomputedInputTokens
		if !hasPrecomputed {
			if protocol == incompleteProtocolOpenAIResponses {
				var err error
				inputTokens, err = estimateIncompleteResponsesInputForContext(ctx, requestBody, models...)
				if err != nil {
					inputTokens = applyMediaInputTokenFloorForModels(ctx, 0, requestBody, models...)
				}
			} else {
				inputTokens = estimateRequestInputTokensForProtocolWithContext(ctx, requestBody, protocol, models...)
			}
		} else if floor := MediaInputTokenFloorFromContext(ctx); floor > 0 && inputTokens < floor {
			inputTokens = applyMediaInputTokenFloorForModels(ctx, 0, requestBody, models...)
		}
		if inputTokens > 0 {
			split := splitOpenAIIncompleteInput(inputTokens)
			usage.InputTokens = split.Total
			usage.CacheReadInputTokens = split.CacheRead
			usage.CacheReadEstimated = true
			filledInput = split.Total
		}
	}
	return filledOutput, rawOutput, effectiveCap, filledInput
}

// applyIncompleteOpenAIStreamUsageWithCap fills the stream result's usage from
// the estimates when the stream ended without a terminal frame, bounding output by
// outputCap (falling back to request/default output caps).
//
// Input is billed once the upstream accepted the request, even when no output was
// produced: an abnormal end does not refund the prompt (new-api bills the merged
// prompt at the plain input price), so treating it as free would leave the operator
// absorbing the cost. Output is billed only for what was really produced.
// Replayable failover errors are skipped, except the ones marked
// StreamEndedWithoutTerminal: there the upstream accepted the request and then
// closed the stream without a terminal frame, so it may already have billed it, and
// the handler bills the estimate only if no retry succeeds (issue #456).
func applyIncompleteOpenAIStreamUsageWithCap(account *Account, result *openaiStreamingResult, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, model string, streamErr error) {
	applyIncompleteOpenAIStreamUsageWithCapForContext(context.Background(), account, result, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, model, streamErr)
}

func applyIncompleteOpenAIStreamUsageWithCapForContext(ctx context.Context, account *Account, result *openaiStreamingResult, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, model string, streamErr error) {
	if streamErr == nil || result == nil || result.usage == nil || !result.incompleteStream {
		return
	}
	var failoverErr *UpstreamFailoverError
	isFailover := errors.As(streamErr, &failoverErr)
	streamEndedWithoutTerminal := isFailover && failoverErr.StreamEndedWithoutTerminal
	if isFailover && !streamEndedWithoutTerminal {
		return
	}
	// Non-client upstream context cancellation with zero output (including streams
	// that only emitted keepalive/ping frames) must stay free instead of charging
	// estimated input tokens; genuine client disconnects keep input estimation.
	if !result.clientDisconnect &&
		errors.Is(streamErr, ErrUpstreamContextCanceled) &&
		result.incompleteOutputTokens <= 0 &&
		result.usage.OutputTokens == 0 &&
		result.usage.ImageOutputTokens == 0 {
		return
	}
	// Every other call here ended without a usage report after the upstream accepted
	// the request. The input that was sent is billed from the request shape even when
	// no output was produced: an abnormal upstream end does not refund the prompt
	// (new-api bills the merged prompt at the plain input price), so treating it as
	// free would leave the operator absorbing the cost (issue #456). Output is billed
	// only for what was really produced, bounded by request/model output ceilings.
	outputTokens, rawOutput, effectiveCap, inputTokens := fillIncompleteStreamUsageWithCapForContext(ctx, result.usage, result.incompleteOutputTokens, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, result.hasFinalOutput, incompleteProtocolOpenAIResponses, model)
	if outputTokens == 0 && inputTokens == 0 {
		return
	}
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	fields := []zap.Field{
		zap.String("component", "service.openai_gateway"),
		zap.Int64("account_id", accountID),
		zap.String("model", strings.TrimSpace(model)),
		zap.String("response_id", result.responseID),
		zap.Bool("client_disconnect", result.clientDisconnect),
		zap.Bool("stream_ended_without_terminal", streamEndedWithoutTerminal),
		zap.Int("estimated_output_tokens", outputTokens),
		zap.Int("estimated_input_tokens", inputTokens),
		zap.Int("estimated_cache_read_tokens", openAIIncompleteCacheReadTokens(inputTokens)),
		zap.Error(streamErr),
	}
	if outputTokens > 0 && rawOutput > outputTokens && effectiveCap > 0 {
		fields = append(fields,
			zap.Int("estimated_output_tokens_raw", rawOutput),
			zap.Int("estimated_output_tokens_cap", effectiveCap),
		)
	}
	logger.L().With(fields...).Warn("openai_usage.incomplete_stream_estimated")
}

// isOpenAIPolicyRefusalFinishReason reports whether a Chat Completions
// finish_reason represents an upstream safety/policy refusal (e.g. Zhipu
// "sensitive", MiniMax/OpenAI "content_filter").
func isOpenAIPolicyRefusalFinishReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "sensitive", "content_filter":
		return true
	default:
		return false
	}
}

// openAIChatRootHasPolicyRefusal checks whether a parsed Chat Completions JSON
// object or stream chunk carries a policy-refusal finish_reason.
func openAIChatRootHasPolicyRefusal(root gjson.Result) bool {
	if !root.Exists() || !root.IsObject() {
		return false
	}
	if isResponsesContentFilterIncompleteJSON(root) || isResponsesContentFilterIncompleteJSON(root.Get("response")) {
		return true
	}
	choices := root.Get("choices")
	if !choices.Exists() {
		return false
	}
	if choices.IsArray() {
		found := false
		choices.ForEach(func(_, choice gjson.Result) bool {
			if isOpenAIPolicyRefusalFinishReason(choice.Get("finish_reason").String()) {
				found = true
				return false
			}
			return true
		})
		return found
	}
	return isOpenAIPolicyRefusalFinishReason(choices.Get("finish_reason").String())
}

// openAIChatBodyHasPolicyRefusal reports whether a Chat Completions JSON body
// carries a policy-refusal finish_reason.
func openAIChatBodyHasPolicyRefusal(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	return openAIChatRootHasPolicyRefusal(gjson.ParseBytes(body))
}

// estimateOpenAIResponsesNonStreamOutputTokens estimates output tokens from
// delivered output items in a non-streaming OpenAI Responses JSON body when
// upstream reports output_tokens=0.
func estimateOpenAIResponsesNonStreamOutputTokens(body []byte) int {
	if len(body) == 0 {
		return 0
	}
	root := gjson.ParseBytes(body)
	output := root.Get("output")
	if !output.Exists() || !output.IsArray() {
		output = root.Get("response.output")
	}
	if !output.Exists() || !output.IsArray() {
		return 0
	}
	total := 0
	output.ForEach(func(_, item gjson.Result) bool {
		if !item.IsObject() {
			return true
		}
		for _, field := range []string{"summary", "content"} {
			arr := item.Get(field)
			if !arr.IsArray() {
				continue
			}
			arr.ForEach(func(_, part gjson.Result) bool {
				if part.Type == gjson.String {
					total += apicompat.EstimateTokensForTextFast(part.Str)
					return true
				}
				if !part.IsObject() {
					return true
				}
				total += apicompat.EstimateTokensForTextFast(part.Get("text").String())
				total += apicompat.EstimateTokensForTextFast(part.Get("refusal").String())
				total += apicompat.EstimateTokensForTextFast(part.Get("transcript").String())
				return true
			})
		}
		total += apicompat.EstimateTokensForTextFast(item.Get("name").String())
		total += apicompat.EstimateTokensForTextFast(item.Get("arguments").String())
		total += apicompat.EstimateTokensForTextFast(item.Get("input").String())
		if enc := strings.TrimSpace(item.Get("encrypted_content").String()); enc != "" && item.Get("type").String() == "compaction" {
			total += apicompat.EstimateEncryptedBlobTokens(len(enc))
		}
		return true
	})
	return total
}

// estimateOpenAIChatNonStreamOutputTokens estimates output tokens from
// delivered choices in a non-streaming Chat Completions JSON body when upstream
// reports completion_tokens/output_tokens=0.
func estimateOpenAIChatNonStreamOutputTokens(body []byte) int {
	if len(body) == 0 {
		return 0
	}
	choices := gjson.GetBytes(body, "choices")
	if !choices.Exists() || !choices.IsArray() {
		return 0
	}
	total := 0
	choices.ForEach(func(_, choice gjson.Result) bool {
		if !choice.IsObject() {
			return true
		}
		msg := choice.Get("message")
		if msg.IsObject() {
			content := msg.Get("content")
			if content.Type == gjson.String {
				total += apicompat.EstimateTokensForTextFast(content.Str)
			} else if content.IsArray() {
				content.ForEach(func(_, part gjson.Result) bool {
					if part.Type == gjson.String {
						total += apicompat.EstimateTokensForTextFast(part.Str)
					} else if part.IsObject() {
						total += apicompat.EstimateTokensForTextFast(part.Get("text").String())
					}
					return true
				})
			}
			// Equivalent reasoning aliases (e.g. Ollama Cloud copies reasoning into
			// reasoning_content without removing reasoning) must only be counted once.
			reasoningCounted := false
			for _, field := range []string{"reasoning_content", "reasoning", "reasoning_summary", "thinking"} {
				if val := strings.TrimSpace(msg.Get(field).String()); val != "" {
					total += apicompat.EstimateTokensForTextFast(val)
					reasoningCounted = true
					break
				}
			}
			if !reasoningCounted {
				if rd := msg.Get("reasoning_details"); rd.Exists() {
					if rd.Type == gjson.String {
						total += apicompat.EstimateTokensForTextFast(rd.Str)
					} else if rd.IsArray() {
						rd.ForEach(func(_, part gjson.Result) bool {
							if part.Type == gjson.String {
								total += apicompat.EstimateTokensForTextFast(part.Str)
							} else if part.IsObject() {
								for _, f := range []string{"text", "thinking", "summary"} {
									if v := strings.TrimSpace(part.Get(f).String()); v != "" {
										total += apicompat.EstimateTokensForTextFast(v)
										break
									}
								}
							}
							return true
						})
					}
				}
			}
			total += apicompat.EstimateTokensForTextFast(msg.Get("refusal").String())
			if tc := msg.Get("tool_calls"); tc.IsArray() {
				tc.ForEach(func(_, call gjson.Result) bool {
					total += apicompat.EstimateTokensForTextFast(call.Get("function.name").String())
					total += apicompat.EstimateTokensForTextFast(call.Get("function.arguments").String())
					return true
				})
			}
			if fc := msg.Get("function_call"); fc.IsObject() {
				total += apicompat.EstimateTokensForTextFast(fc.Get("name").String())
				total += apicompat.EstimateTokensForTextFast(fc.Get("arguments").String())
			}
		}
		total += apicompat.EstimateTokensForTextFast(choice.Get("text").String())
		return true
	})
	return total
}

// fillDeliveredOpenAIOutputAndZeroInputUsage guards completed/incomplete OpenAI
// Responses and Chat Completions turns against upstream reporting bugs:
//  1. Upstream delivered non-whitespace text/reasoning/tool content (e.g.
//     response.incomplete with hundreds of KB) yet reported output_tokens=0.
//  2. Upstream reported input_tokens=0 & cache=0 even though output_tokens>0
//     or a policy refusal occurred.
func fillDeliveredOpenAIOutputAndZeroInputUsage(
	usage *OpenAIUsage,
	deliveredOutputTokens int,
	requestBody []byte,
	precomputedInputTokens int,
	hasPrecomputed bool,
	outputCap int,
	protocol incompleteRequestProtocol,
	models ...string,
) (filledOutput, filledInput int) {
	return fillDeliveredOpenAIOutputAndZeroInputUsageForContext(
		context.Background(),
		usage,
		deliveredOutputTokens,
		requestBody,
		precomputedInputTokens,
		hasPrecomputed,
		outputCap,
		protocol,
		models...,
	)
}

func fillDeliveredOpenAIOutputAndZeroInputUsageForContext(
	ctx context.Context,
	usage *OpenAIUsage,
	deliveredOutputTokens int,
	requestBody []byte,
	precomputedInputTokens int,
	hasPrecomputed bool,
	outputCap int,
	protocol incompleteRequestProtocol,
	models ...string,
) (filledOutput, filledInput int) {
	if usage == nil {
		return 0, 0
	}
	if usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 && deliveredOutputTokens > 0 {
		effectiveCap := outputCap
		if effectiveCap <= 0 {
			modelMax := resolveModelMaxOutputTokens(nil, nil, models...)
			if modelMax <= 0 && len(requestBody) > 0 {
				modelMax = resolveModelMaxOutputTokens(nil, nil, extractJSONModelFromBody(requestBody))
			}
			effectiveCap = resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(requestBody, protocol), modelMax)
		}
		clamped, _ := clampIncompleteOutputTokens(deliveredOutputTokens, effectiveCap)
		if clamped > 0 {
			usage.OutputTokens = clamped
			filledOutput = clamped
		}
	}
	if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 &&
		usage.CacheCreationInputTokens == 0 && usage.ImageInputTokens == 0 &&
		(usage.OutputTokens > 0 || usage.ImageOutputTokens > 0 || usage.Refusal) {
		inputTokens := precomputedInputTokens
		if !hasPrecomputed || inputTokens <= 0 {
			if len(requestBody) > 0 {
				if protocol == incompleteProtocolOpenAIResponses {
					var err error
					inputTokens, err = estimateIncompleteResponsesInputForContext(ctx, requestBody, models...)
					if err != nil {
						inputTokens = applyMediaInputTokenFloorForModels(ctx, 0, requestBody, models...)
					}
				} else {
					inputTokens = estimateRequestInputTokensForProtocolWithContext(ctx, requestBody, protocol, models...)
				}
			} else if floor := MediaInputTokenFloorFromContext(ctx); floor > 0 {
				inputTokens = applyMediaInputTokenFloorForModels(ctx, 0, requestBody, models...)
			}
		} else if floor := MediaInputTokenFloorFromContext(ctx); floor > 0 && inputTokens < floor {
			inputTokens = applyMediaInputTokenFloorForModels(ctx, 0, requestBody, models...)
		}
		if inputTokens > 0 {
			split := splitOpenAIIncompleteInput(inputTokens)
			usage.InputTokens = split.Total
			usage.CacheReadInputTokens = split.CacheRead
			usage.CacheReadEstimated = true
			filledInput = split.Total
		}
	}
	return filledOutput, filledInput
}

// fillCompatDeliveredOutputAndZeroInput applies delivered-output 0-token
// fallback and zero-input fallback on compat/raw gateway paths using the
// request stash captured before streaming began.
func fillCompatDeliveredOutputAndZeroInput(
	c *gin.Context,
	usage *OpenAIUsage,
	deliveredOutputTokens int,
	account *Account,
	models ...string,
) (filledOutput, filledInput int) {
	if usage == nil {
		return 0, 0
	}
	stash := compatUpstreamStashFor(c, account)
	modelList := make([]string, 0, len(models)+1)
	modelList = append(modelList, models...)
	if stash.upstreamModel != "" {
		modelList = append(modelList, stash.upstreamModel)
	}
	effectiveCap := resolveIncompleteOutputTokenCap(
		stash.requestedMaxOutputTokens,
		resolveModelMaxOutputTokens(nil, account, modelList...),
	)
	return fillDeliveredOpenAIOutputAndZeroInputUsageForContext(
		openAIRequestContext(c),
		usage,
		deliveredOutputTokens,
		nil,
		stash.estimatedInputTokens,
		stash.estimatedInputTokens > 0,
		effectiveCap,
		incompleteProtocolOpenAIResponses,
		modelList...,
	)
}
