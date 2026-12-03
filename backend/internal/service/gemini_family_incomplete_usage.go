package service

import (
	"context"
	"fmt"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// Gemini family (native Gemini, the Claude compatible Gemini bridge and the
// Antigravity paths) billing for a request that ends without a usage report because
// the client left. The policy itself lives in incomplete_request_usage.go; this file
// maps it onto ClaudeUsage, where InputTokens is the fresh input only and the cache
// share is carried separately in CacheReadInputTokens. Gemini reports promptTokenCount
// including cachedContentTokenCount, extractGeminiUsage already subtracts the cached
// part, so a reported figure and an estimate use the same convention.
//
// A figure the upstream really reported is never overwritten or re-split.

// errGeminiClientGone is returned when the client left and nothing billable was
// observed (for example the upstream only produced an error envelope).
var errGeminiClientGone = fmt.Errorf("gemini client disconnected: %w", context.Canceled)

// geminiClientGone reports whether the client of this request has left. The upstream
// request is bound to the client request context, so a disconnect also surfaces as a
// failed upstream read, but the context is the reliable signal.
func geminiClientGone(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

// geminiClientGoneCtx is geminiClientGone for call sites that also hold the
// forwarding context.
func geminiClientGoneCtx(ctx context.Context, c *gin.Context) bool {
	return (ctx != nil && ctx.Err() != nil) || geminiClientGone(c)
}

// geminiOutputMeter accumulates the content a Gemini upstream really produced
// (visible text, thought summaries, function call name and arguments, code and code
// results) so the output can be estimated when no usage figure arrives. It counts
// characters and rounds once at the end, the same way estimateTokensForText does for
// a whole string, instead of rounding every chunk up. Hidden thinking tokens are not
// streamed, so the result is a lower bound.
type geminiOutputMeter struct {
	runes int
	ascii int
}

func (m *geminiOutputMeter) addText(s string) {
	if m == nil {
		return
	}
	for _, r := range s {
		m.runes++
		if r <= 0x7f {
			m.ascii++
		}
	}
}

// observe adds the content of one raw Gemini response chunk (already unwrapped from
// the Code Assist envelope) and returns the number of billable output bytes added.
// Use it only for upstreams that stream deltas; a path that has to cope with
// cumulative text feeds addText with its computed delta instead.
func (m *geminiOutputMeter) observe(chunk []byte) int {
	if m == nil || len(chunk) == 0 {
		return 0
	}
	added := 0
	gjson.GetBytes(chunk, "candidates").ForEach(func(_, candidate gjson.Result) bool {
		candidate.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
			if s := part.Get("text").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
			if thought := part.Get("thought"); thought.Type == gjson.String && thought.String() != "" {
				s := thought.String()
				m.addText(s)
				added += len(s)
			}
			if call := part.Get("functionCall"); call.Exists() {
				if s := call.Get("name").String(); s != "" {
					m.addText(s)
					added += len(s)
				}
				if args := call.Get("args"); args.Exists() && args.Raw != "" {
					m.addText(args.Raw)
					added += len(args.Raw)
				}
			}
			if s := part.Get("executableCode.code").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
			if s := part.Get("codeExecutionResult.output").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
			return true
		})
		return true
	})
	return added
}

// observeSSELine adds the content of one raw upstream SSE line ("data: {...}"), reading
// through the Code Assist {"response": ...} envelope when there is one, and returns the
// number of billable output bytes added.
func (m *geminiOutputMeter) observeSSELine(line string) int {
	payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return 0
	}
	payload = strings.TrimSpace(payload)
	if inner := gjson.Get(payload, "response"); inner.Type == gjson.JSON {
		payload = inner.Raw
	}
	return m.observe([]byte(payload))
}

// observeAnthropicSSELine adds the content of one raw Anthropic SSE line (the Antigravity
// upstream passthrough relays an Anthropic compatible /v1/messages stream): text and
// thinking deltas, tool input deltas and the tool name, returning billable output bytes added.
func (m *geminiOutputMeter) observeAnthropicSSELine(line string) int {
	payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return 0
	}
	event := gjson.Parse(strings.TrimSpace(payload))
	added := 0
	switch event.Get("type").String() {
	case "content_block_start":
		block := event.Get("content_block")
		switch block.Get("type").String() {
		case "text":
			if s := block.Get("text").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
		case "thinking":
			if s := block.Get("thinking").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
		case "tool_use", "server_tool_use":
			if s := block.Get("name").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
		}
	case "content_block_delta":
		if s := event.Get("delta.text").String(); s != "" {
			m.addText(s)
			added += len(s)
		}
		if s := event.Get("delta.thinking").String(); s != "" {
			m.addText(s)
			added += len(s)
		}
		if s := event.Get("delta.partial_json").String(); s != "" {
			m.addText(s)
			added += len(s)
		}
	}
	return added
}

func (m *geminiOutputMeter) tokens() int {
	if m == nil || m.runes == 0 {
		return 0
	}
	if float64(m.ascii)/float64(m.runes) >= 0.8 {
		return (m.runes + 3) / 4
	}
	return m.runes
}

// geminiChunkHasFinishReason reports whether a raw (unwrapped) Gemini chunk
// carries a non-empty finishReason, indicating that accompanying or subsequent
// usageMetadata is authoritative final usage rather than a provisional count.
func geminiChunkHasFinishReason(chunk []byte) bool {
	if len(chunk) == 0 {
		return false
	}
	found := false
	gjson.GetBytes(chunk, "candidates").ForEach(func(_, candidate gjson.Result) bool {
		if fr := strings.TrimSpace(candidate.Get("finishReason").String()); fr != "" {
			found = true
			return false
		}
		return true
	})
	return found
}

// geminiSSELineHasFinishReason reports whether one raw Gemini SSE data line
// (with or without a Code Assist {"response":...} envelope) carries a non-empty
// finishReason.
func geminiSSELineHasFinishReason(line string) bool {
	payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return false
	}
	payload = strings.TrimSpace(payload)
	if payload == "" || payload == "[DONE]" {
		return false
	}
	if inner := gjson.Get(payload, "response"); inner.Type == gjson.JSON {
		payload = inner.Raw
	}
	return geminiChunkHasFinishReason([]byte(payload))
}

// anthropicSSELineHasFinalOutput reports whether an Anthropic SSE data line is
// a message_delta event carrying a numeric usage.output_tokens count (as opposed
// to message_start's provisional placeholder).
func anthropicSSELineHasFinalOutput(line string) bool {
	payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return false
	}
	event := gjson.Parse(strings.TrimSpace(payload))
	if event.Get("type").String() != "message_delta" {
		return false
	}
	out := event.Get("usage.output_tokens")
	return out.Exists() && out.Type == gjson.Number && out.Int() > 0
}

// geminiUsageReported reports whether the upstream gave any usage figure at all.
func geminiUsageReported(usage *ClaudeUsage) bool {
	return usage != nil && (usage.InputTokens > 0 || usage.OutputTokens > 0 ||
		usage.CacheReadInputTokens > 0 || usage.CacheCreationInputTokens > 0 || usage.ImageOutputTokens > 0)
}

// fillIncompleteGeminiUsageWithCap applies the estimates field by field and returns what it
// filled in (0 when untouched). When hasFinalOutput is true, a positive upstream
// OutputTokens is authoritative and preserved verbatim (even if the client leaves
// afterward); when hasFinalOutput is false (no output reported yet, or only
// provisional counts like message_start output_tokens=1 or interim
// candidatesTokenCount before finishReason), OutputTokens is raised to outputTokens
// (bounded by outputCap or request/default limits) whenever larger. Input is filled
// from the request only when the upstream reported no input side at all: InputTokens
// takes the normal share and CacheReadInputTokens the cache share, flagged as an
// estimate so a model without a cache price bills it at the input price.
func fillIncompleteGeminiUsageWithCap(usage *ClaudeUsage, outputTokens int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, hasFinalOutput bool) (filledOutput, rawOutput, effectiveCap, filledInput int) {
	if usage == nil {
		return 0, 0, 0, 0
	}
	if usage.ImageOutputTokens == 0 && (outputTokens > 0 || (!hasFinalOutput && usage.OutputTokens > 0)) {
		effectiveCap = outputCap
		if effectiveCap <= 0 {
			effectiveCap = resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokens(requestBody), 0)
		}
		if !hasFinalOutput && usage.OutputTokens > effectiveCap {
			rawOutput = usage.OutputTokens
			usage.OutputTokens = effectiveCap
			filledOutput = effectiveCap
		}
		if outputTokens > 0 {
			if outputTokens > rawOutput {
				rawOutput = outputTokens
			}
			clamped, _ := clampIncompleteOutputTokens(outputTokens, effectiveCap)
			if usage.OutputTokens == 0 || (!hasFinalOutput && clamped > usage.OutputTokens) {
				usage.OutputTokens = clamped
				filledOutput = clamped
			}
		}
	}
	if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 && usage.CacheCreationInputTokens == 0 {
		total := precomputedInputTokens
		if !hasPrecomputed {
			total = estimateRequestInputTokens(requestBody)
		}
		if total > 0 {
			split := splitGeminiIncompleteInput(total)
			usage.InputTokens = split.Fresh
			usage.CacheReadInputTokens = split.CacheRead
			usage.CacheReadEstimated = true
			filledInput = split.Total
		}
	}
	return filledOutput, rawOutput, effectiveCap, filledInput
}

// applyIncompleteGeminiUsage fills the missing usage of a request whose client left
// or whose balance hold aborted after the upstream accepted it, and logs the estimate.
// event names the log line.
func applyIncompleteGeminiUsage(event string, account *Account, model string, usage *ClaudeUsage, outputTokens int, requestBody []byte, hasFinalOutput bool, fallbackModels ...string) {
	models := append([]string{model}, fallbackModels...)
	outputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokens(requestBody), resolveModelMaxOutputTokens(nil, account, models...))
	filledOutput, rawOutput, effectiveCap, filledInput := fillIncompleteGeminiUsageWithCap(usage, outputTokens, requestBody, 0, false, outputCap, hasFinalOutput)
	logIncompleteGeminiUsage(event, account, model, filledOutput, rawOutput, effectiveCap, filledInput)
}

// applyIncompleteGeminiUsageWithCap fills the missing usage of a request whose
// client left or whose balance hold aborted after the upstream accepted it (using a
// precomputed input token estimate and requested output limit when requestBody was
// released mid-stream), and logs the estimate. event names the log line.
func applyIncompleteGeminiUsageWithCap(event string, account *Account, model string, usage *ClaudeUsage, outputTokens int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, requestedMaxOutputTokens int, hasFinalOutput bool, fallbackModels ...string) {
	if requestedMaxOutputTokens <= 0 && len(requestBody) > 0 {
		requestedMaxOutputTokens = extractRequestedMaxOutputTokens(requestBody)
	}
	models := append([]string{model}, fallbackModels...)
	outputCap := resolveIncompleteOutputTokenCap(requestedMaxOutputTokens, resolveModelMaxOutputTokens(nil, account, models...))
	filledOutput, rawOutput, effectiveCap, filledInput := fillIncompleteGeminiUsageWithCap(usage, outputTokens, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, hasFinalOutput)
	logIncompleteGeminiUsage(event, account, model, filledOutput, rawOutput, effectiveCap, filledInput)
}

func logIncompleteGeminiUsage(event string, account *Account, model string, filledOutput, rawOutput, outputCap, filledInput int) {
	if filledOutput == 0 && filledInput == 0 {
		return
	}
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	fields := []zap.Field{
		zap.String("component", "service.gemini_family"),
		zap.Int64("account_id", accountID),
		zap.String("model", strings.TrimSpace(model)),
		zap.Bool("client_disconnect", true),
		zap.Int("estimated_output_tokens", filledOutput),
		zap.Int("estimated_input_tokens", filledInput),
		zap.Int("estimated_cache_read_tokens", geminiIncompleteCacheReadTokens(filledInput)),
	}
	if filledOutput > 0 && rawOutput > filledOutput && outputCap > 0 {
		fields = append(fields,
			zap.Int("estimated_output_tokens_raw", rawOutput),
			zap.Int("estimated_output_tokens_cap", outputCap),
		)
	}
	logger.L().With(fields...).Warn(event)
}

// geminiUpstreamAttempt tracks whether a single Gemini/Antigravity upstream try
// was actually written onto the wire before the client disconnected.
type geminiUpstreamAttempt struct {
	sawTransport atomic.Bool
	written      atomic.Bool
}

func trackGeminiAttempt(ctx context.Context) (context.Context, *geminiUpstreamAttempt) {
	attempt := &geminiUpstreamAttempt{}
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) {
			attempt.sawTransport.Store(true)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				attempt.written.Store(true)
			}
		},
	})
	return traced, attempt
}

// dispatched reports whether this attempt was sent to the upstream and is still
// awaiting a response. When a real net/http.Transport ran (GetConn fired), only
// requests that completed WroteRequest count as dispatched; custom test doubles
// that bypass net/http.Transport count as dispatched once invoked.
func (a *geminiUpstreamAttempt) dispatched() bool {
	if a == nil {
		return false
	}
	if a.sawTransport.Load() {
		return a.written.Load()
	}
	return true
}

// geminiClientErr resolves a non-nil cancellation error when geminiClientGoneCtx
// reported the client is gone (handling cases where ctx is detached/alive while
// c.Request.Context() was canceled).
func geminiClientErr(ctx context.Context, c *gin.Context, fallback error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return c.Request.Context().Err()
	}
	if fallback != nil {
		return fallback
	}
	return context.Canceled
}

// geminiClientGoneForwardResult builds a billable ForwardResult for a Gemini/Antigravity
// request whose client disconnected after the request was dispatched to the upstream.
// Returns nil when the request body cannot be estimated so nothing is invented.
func geminiClientGoneForwardResult(
	event string,
	account *Account,
	requestBody []byte,
	originalModel, upstreamModel string,
	stream bool,
	startTime time.Time,
) *ForwardResult {
	var usage ClaudeUsage
	applyIncompleteGeminiUsage(event, account, upstreamModel, &usage, 0, requestBody, false, originalModel)
	if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 {
		return nil
	}
	return &ForwardResult{
		Usage:            usage,
		Model:            originalModel,
		UpstreamModel:    upstreamModel,
		Stream:           stream,
		Duration:         time.Since(startTime),
		ClientDisconnect: true,
	}
}
