package service

import (
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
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
				inputTokens, err = estimateIncompleteResponsesInput(requestBody, models...)
				if err != nil {
					inputTokens = 0
				}
			} else {
				inputTokens = estimateRequestInputTokensForProtocol(requestBody, protocol, models...)
			}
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
	outputTokens, rawOutput, effectiveCap, inputTokens := fillIncompleteStreamUsageWithCapForProtocol(result.usage, result.incompleteOutputTokens, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, result.hasFinalOutput, incompleteProtocolOpenAIResponses, model)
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
