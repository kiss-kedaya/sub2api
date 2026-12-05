package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// balancePreauthorizationGuardForRequest resolves the active preauthorization
// guard from ctx first, then falls back to the Gin request context. Returning
// the context that carried the guard ensures downstream ObserveStreamingOutput
// calls inherit the right cancellation/value lineage.
func balancePreauthorizationGuardForRequest(ctx context.Context, c *gin.Context) (context.Context, *BalancePreauthorizationGuard) {
	if guard, ok := BalancePreauthorizationGuardFromContext(ctx); ok {
		return nonNilContext(ctx), guard
	}
	if c != nil && c.Request != nil {
		reqCtx := c.Request.Context()
		if guard, ok := BalancePreauthorizationGuardFromContext(reqCtx); ok {
			return reqCtx, guard
		}
	}
	return nonNilContext(ctx), nil
}

// IsBalanceHoldTopUpError reports whether err came from a mid-stream balance
// preauthorization hold top-up failure (insufficient balance, wallet outage, or
// stale guard ownership). Callers must preserve partial billable usage and must
// NOT fail over, penalize upstream account affinity/health, or refund delivered output.
func IsBalanceHoldTopUpError(err error) bool {
	return isBalanceHoldTopUpError(err)
}

// isBalanceHoldTopUpError reports whether err came from a mid-stream balance
// preauthorization hold top-up failure (insufficient balance, wallet outage, or
// stale guard ownership). Callers must preserve partial billable usage and must
// NOT fail over or refund 100% of already-delivered output.
func isBalanceHoldTopUpError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrBalanceWithholdingFailed) ||
		errors.Is(err, ErrBillingServiceUnavailable) ||
		errors.Is(err, ErrBalancePreauthorizationOwnershipTransferred)
}

// balanceHoldAbortClientError maps a hold top-up abort to the HTTP status,
// error type, and client-safe message used when no response has been written yet.
// Aligns with handler billingErrorDetails (429 insufficient_quota / 503 billing_service_error).
func balanceHoldAbortClientError(err error) (status int, errType string, message string) {
	if errors.Is(err, ErrBalanceWithholdingFailed) {
		return http.StatusTooManyRequests, "insufficient_quota", ErrBalanceWithholdingFailed.Message
	}
	return http.StatusServiceUnavailable, "billing_service_error", ErrBillingServiceUnavailable.Message
}

// anthropicEventOutputBytes returns the billable output byte delta carried by
// a decoded Anthropic stream event (text, thinking, tool name / partial JSON).
func anthropicEventOutputBytes(event *apicompat.AnthropicStreamEvent) int {
	if event == nil {
		return 0
	}
	switch event.Type {
	case "content_block_start":
		if block := event.ContentBlock; block != nil {
			switch block.Type {
			case "text":
				return len(block.Text)
			case "thinking":
				return len(block.Thinking)
			case "tool_use", "server_tool_use":
				return len(block.Name)
			}
		}
	case "content_block_delta":
		if delta := event.Delta; delta != nil {
			switch delta.Type {
			case "text_delta":
				return len(delta.Text)
			case "thinking_delta":
				return len(delta.Thinking)
			case "input_json_delta":
				return len(delta.PartialJSON)
			}
		}
	}
	return 0
}

// responsesEventOutputBytes returns the billable output byte delta carried by
// a decoded OpenAI Responses stream event.
func responsesEventOutputBytes(event *apicompat.ResponsesStreamEvent) int {
	if event == nil {
		return 0
	}
	switch strings.TrimSpace(event.Type) {
	case "response.output_text.delta",
		"response.refusal.delta",
		"response.function_call_arguments.delta",
		"response.custom_tool_call_input.delta",
		"response.reasoning_summary_text.delta",
		"response.reasoning_text.delta",
		"response.code_interpreter_call_code.delta",
		"response.mcp_call_arguments.delta":
		return len(event.Delta)
	case "response.content_part.added":
		if event.Part != nil {
			return len(event.Part.Text) + len(event.Part.Refusal)
		}
	case "response.output_item.added":
		if event.Item != nil {
			total := len(event.Item.Name) + len(event.Item.Arguments)
			for _, part := range event.Item.Content {
				total += len(part.Text) + len(part.Refusal)
			}
			for _, summary := range event.Item.Summary {
				total += len(summary.Text)
			}
			return total
		}
	}
	return 0
}

// chatChunkOutputBytes returns the billable output byte delta carried by a
// Chat Completions streaming chunk (content, refusal, reasoning, tool calls).
func chatChunkOutputBytes(chunk *apicompat.ChatCompletionsChunk) int {
	if chunk == nil {
		return 0
	}
	total := 0
	for _, choice := range chunk.Choices {
		delta := choice.Delta
		if delta.Content != nil {
			total += len(*delta.Content)
		}
		if delta.Refusal != nil {
			total += len(*delta.Refusal)
		}
		switch {
		case delta.ReasoningContent != nil:
			total += len(*delta.ReasoningContent)
		case delta.Reasoning != nil:
			total += len(*delta.Reasoning)
		}
		for _, tc := range delta.ToolCalls {
			total += len(tc.Function.Name) + len(tc.Function.Arguments)
		}
	}
	return total
}

// responsesSSEDataOutputBytes returns the billable output byte delta carried by
// a raw OpenAI Responses or Chat Completions SSE data payload in a single
// zero-allocation pass. Non-delta Responses events (.done, content_part.done,
// output_item.done, response.completed, response.done, etc.) and [DONE] return 0.
func responsesSSEDataOutputBytes(eventType string, data []byte) int {
	return apicompat.ResponsesSSEDataOutputBytesFast(eventType, data)
}

var (
	openAISSEUsageNeedle             = []byte("usage")
	openAISSEBackslashUNeedle        = []byte(`\u`)
	openAISSEFinishReasonNeedle      = []byte("finish_reason")
	openAISSEResponseCompletedNeedle = []byte("response.completed")
	openAISSEResponseDoneNeedle      = []byte("response.done")
	openAISSEResponseIncompNeedle    = []byte("response.incomplete")
	openAISSEResponseFailedNeedle    = []byte("response.failed")
	openAISSEResponseCancelledNeedle = []byte("response.cancelled")
	openAISSEResponseCanceledNeedle  = []byte("response.canceled")
)

func isOpenAIPartialAuthoritativeTerminalEvent(eventType string, dataBytes []byte) bool {
	et := strings.TrimSpace(eventType)
	if (et == "" || et == "message") && (bytes.Contains(dataBytes, openAISSEResponseCompletedNeedle) ||
		bytes.Contains(dataBytes, openAISSEResponseDoneNeedle) ||
		bytes.Contains(dataBytes, openAISSEResponseIncompNeedle) ||
		bytes.Contains(dataBytes, openAISSEResponseFailedNeedle) ||
		bytes.Contains(dataBytes, openAISSEResponseCancelledNeedle) ||
		bytes.Contains(dataBytes, openAISSEResponseCanceledNeedle) ||
		bytes.Contains(dataBytes, openAISSEBackslashUNeedle)) {
		et = strings.TrimSpace(parseRawJSONView(dataBytes).Get("type").String())
	}
	switch et {
	case "response.completed",
		"response.done",
		"response.incomplete",
		"response.failed",
		"response.cancelled",
		"response.canceled":
		return true
	default:
		return false
	}
}

func openAIPartialChatChunkHasFinishReason(dataBytes []byte) bool {
	if !bytes.Contains(dataBytes, openAISSEFinishReasonNeedle) && !bytes.Contains(dataBytes, openAISSEBackslashUNeedle) {
		return false
	}
	choices := parseRawJSONView(dataBytes).Get("choices")
	if !choices.IsArray() {
		return false
	}
	found := false
	choices.ForEach(func(_, choice gjson.Result) bool {
		fr := choice.Get("finish_reason")
		if fr.Type == gjson.String && strings.TrimSpace(fr.String()) != "" {
			found = true
			return false
		}
		return true
	})
	return found
}

// scanPartialOpenAISSEBytes scans partially buffered SSE bytes (for example
// from a non-streaming OAuth/Codex Responses turn canceled mid-flight by a 499
// client disconnect) with zero heap allocations on the metering path, returning
// any upstream-reported partial usage, the estimated output token count, and
// whether an authoritative terminal event reported positive output tokens.
func scanPartialOpenAISSEBytes(body []byte) (*OpenAIUsage, int, bool) {
	if len(body) == 0 {
		return nil, 0, false
	}
	var meter apicompat.ResponsesOutputMeter
	var usage OpenAIUsage
	pendingEventType := ""
	sawChatFinishReason := false
	hasTerminalOutput := false
	rem := body
	for len(rem) > 0 {
		var lineBytes []byte
		if nl := bytes.IndexByte(rem, '\n'); nl >= 0 {
			lineBytes = rem[:nl]
			rem = rem[nl+1:]
		} else {
			lineBytes = rem
			rem = nil
		}
		if len(lineBytes) > 0 && lineBytes[len(lineBytes)-1] == '\r' {
			lineBytes = lineBytes[:len(lineBytes)-1]
		}
		lineView := unsafe.String(unsafe.SliceData(lineBytes), len(lineBytes))
		if eventType, ok := extractOpenAISSEEventLine(lineView); ok {
			pendingEventType = eventType
		} else if len(lineBytes) == 0 {
			pendingEventType = ""
		} else if payload, ok := extractOpenAISSEDataLine(lineView); ok {
			trimmedPayload := strings.TrimSpace(payload)
			if trimmedPayload == "" {
				continue
			}
			if trimmedPayload == "[DONE]" {
				if usage.OutputTokens > 0 {
					hasTerminalOutput = true
				}
				continue
			}
			dataBytes := unsafe.Slice(unsafe.StringData(trimmedPayload), len(trimmedPayload))
			meter.ObserveEvent(pendingEventType, dataBytes)
			isTerminal := isOpenAIPartialAuthoritativeTerminalEvent(pendingEventType, dataBytes)
			if !sawChatFinishReason && openAIPartialChatChunkHasFinishReason(dataBytes) {
				sawChatFinishReason = true
			}
			if bytes.Contains(dataBytes, openAISSEUsageNeedle) || bytes.Contains(dataBytes, openAISSEBackslashUNeedle) {
				if parsedUsage, parsed := extractOpenAIUsageFromJSONBytes(dataBytes); parsed {
					mergeOpenAIUsageNonZero(&usage, parsedUsage)
					if parsedUsage.OutputTokens > 0 && (isTerminal || sawChatFinishReason) {
						hasTerminalOutput = true
					}
				}
			}
		}
	}
	var partialUsage *OpenAIUsage
	if openAIUsageHasTokens(&usage) {
		u := usage
		partialUsage = &u
	}
	return partialUsage, meter.Tokens(), hasTerminalOutput
}

func readUpstreamResponseBodyRetainingPartial(reader io.Reader, cfg *config.Config, c *gin.Context, onTooLarge TooLargeWriter) ([]byte, error) {
	maxBytes := resolveUpstreamResponseReadLimit(cfg)
	body, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return body, err
	}
	if int64(len(body)) > maxBytes {
		setOpsUpstreamError(c, http.StatusBadGateway, "upstream response too large", "")
		if onTooLarge != nil {
			onTooLarge(c)
		}
		return nil, fmt.Errorf("%w: limit=%d", ErrUpstreamResponseBodyTooLarge, maxBytes)
	}
	return body, nil
}

// readUpstreamResponseBodyWithBalanceGuard reads a non-streaming upstream body
// while incrementally observing SSE output deltas against the active balance
// preauthorization guard when inspectSSE is true (e.g. buffered upstream SSE-to-JSON).
// When inspectSSE is true and no guard is active, the happy path reads raw bytes
// with zero per-line parsing overhead; only on a read error (such as a 499 client
// disconnect) are the partially received SSE bytes scanned so delivered output is
// estimated instead of recorded as 0.
func readUpstreamResponseBodyWithBalanceGuard(
	ctx context.Context,
	resp *http.Response,
	cfg *config.Config,
	c *gin.Context,
	onTooLarge TooLargeWriter,
	inspectSSE bool,
) ([]byte, *OpenAIUsage, int, bool, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil, 0, false, errors.New("response body is nil")
	}
	guardCtx, guard := balancePreauthorizationGuardForRequest(ctx, c)
	if !inspectSSE {
		body, err := ReadUpstreamResponseBody(resp.Body, cfg, c, onTooLarge)
		return body, nil, 0, false, err
	}
	if guard == nil {
		body, err := readUpstreamResponseBodyRetainingPartial(resp.Body, cfg, c, onTooLarge)
		if err != nil {
			if errors.Is(err, ErrUpstreamResponseBodyTooLarge) || errors.Is(err, errOpenAIUpstreamWaitLimit) {
				return body, nil, 0, false, err
			}
			partialUsage, est, hasTerminal := scanPartialOpenAISSEBytes(body)
			return body, partialUsage, est, hasTerminal, err
		}
		return body, nil, 0, false, nil
	}

	maxBytes := resolveUpstreamResponseReadLimit(cfg)
	limited := io.LimitReader(resp.Body, maxBytes+1)
	reader := bufio.NewReader(limited)

	var buf bytes.Buffer
	var usage OpenAIUsage
	var meter apicompat.ResponsesOutputMeter
	pendingEventType := ""
	sawChatFinishReason := false
	hasTerminalOutput := false

	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			_, _ = buf.WriteString(line)
			if int64(buf.Len()) > maxBytes {
				setOpsUpstreamError(c, http.StatusBadGateway, "upstream response too large", "")
				if onTooLarge != nil {
					onTooLarge(c)
				}
				return nil, nil, 0, false, fmt.Errorf("%w: limit=%d", ErrUpstreamResponseBodyTooLarge, maxBytes)
			}

			trimmedLine := strings.TrimRight(line, "\r\n")
			if eventType, ok := extractOpenAISSEEventLine(trimmedLine); ok {
				pendingEventType = eventType
			} else if trimmedLine == "" {
				pendingEventType = ""
			} else if payload, ok := extractOpenAISSEDataLine(trimmedLine); ok {
				trimmedPayload := strings.TrimSpace(payload)
				if trimmedPayload == "[DONE]" {
					if usage.OutputTokens > 0 {
						hasTerminalOutput = true
					}
				} else if trimmedPayload != "" {
					dataBytes := unsafe.Slice(unsafe.StringData(trimmedPayload), len(trimmedPayload))
					meter.ObserveEvent(pendingEventType, dataBytes)
					isTerminal := isOpenAIPartialAuthoritativeTerminalEvent(pendingEventType, dataBytes)
					if !sawChatFinishReason && openAIPartialChatChunkHasFinishReason(dataBytes) {
						sawChatFinishReason = true
					}
					if bytes.Contains(dataBytes, openAISSEUsageNeedle) || bytes.Contains(dataBytes, openAISSEBackslashUNeedle) {
						if parsedUsage, parsed := extractOpenAIUsageFromJSONBytes(dataBytes); parsed {
							mergeOpenAIUsageNonZero(&usage, parsedUsage)
							if parsedUsage.OutputTokens > 0 && (isTerminal || sawChatFinishReason) {
								hasTerminalOutput = true
							}
						}
					}
					if n := responsesSSEDataOutputBytes(pendingEventType, dataBytes); n > 0 {
						if topUpErr := guard.ObserveStreamingOutput(guardCtx, n); topUpErr != nil {
							_ = resp.Body.Close()
							return buf.Bytes(), &usage, meter.Tokens(), hasTerminalOutput, wrapStreamOutputHoldTopUpFailure(topUpErr)
						}
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
				return buf.Bytes(), nil, 0, false, readErr
			}
			var partialUsage *OpenAIUsage
			if openAIUsageHasTokens(&usage) {
				u := usage
				partialUsage = &u
			}
			return buf.Bytes(), partialUsage, meter.Tokens(), hasTerminalOutput, readErr
		}
	}

	return buf.Bytes(), nil, 0, false, nil
}
