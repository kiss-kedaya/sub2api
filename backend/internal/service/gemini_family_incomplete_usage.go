package service

import (
	"context"
	"fmt"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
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

func extractSSEDataPayloadView(line string) ([]byte, bool) {
	if len(line) > 7 && line[0] == 'd' && line[5] == ' ' && line[6] == '{' && line[len(line)-1] == '}' && line[:6] == "data: " {
		payload := line[6:]
		return unsafe.Slice(unsafe.StringData(payload), len(payload)), true
	}
	payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return nil, false
	}
	payload = strings.TrimSpace(payload)
	if payload == "" || payload == "[DONE]" {
		return nil, false
	}
	return unsafe.Slice(unsafe.StringData(payload), len(payload)), true
}

// geminiOutputMeter accumulates the content a Gemini upstream really produced
// (visible text, thought summaries, function call name and arguments, code and code
// results, or opaque thought signatures when no visible content accompanied them)
// in O(1) memory via the shared single-pass SWAR extractor in apicompat.
type geminiOutputMeter struct {
	meter           apicompat.TextTokenMeter
	encryptedTokens int
}

func (m *geminiOutputMeter) addText(s string) {
	if m == nil {
		return
	}
	m.meter.AddString(s)
}

// observe adds the content of one raw Gemini response chunk (already unwrapped from
// the Code Assist envelope) and returns the number of billable output bytes added.
func (m *geminiOutputMeter) observe(chunk []byte) int {
	if m == nil || len(chunk) == 0 {
		return 0
	}
	return apicompat.ObserveGeminiChunk(&m.meter, &m.encryptedTokens, chunk, false, antigravity.DummyThoughtSignature)
}

// observeSSELine adds the content of one raw upstream SSE line ("data: {...}"), reading
// through the Code Assist {"response": ...} envelope when there is one, and returns the
// number of billable output bytes added.
func (m *geminiOutputMeter) observeSSELine(line string) int {
	if m == nil {
		return 0
	}
	payload, ok := extractSSEDataPayloadView(line)
	if !ok {
		return 0
	}
	return apicompat.ObserveGeminiChunk(&m.meter, &m.encryptedTokens, payload, true, antigravity.DummyThoughtSignature)
}

// observeAnthropicSSELine adds the content of one raw Anthropic SSE line (the Antigravity
// upstream passthrough relays an Anthropic compatible /v1/messages stream): text and
// thinking deltas, tool input deltas, tool name, compaction, and redacted_thinking,
// returning billable output bytes added.
func (m *geminiOutputMeter) observeAnthropicSSELine(line string) int {
	if m == nil {
		return 0
	}
	payload, ok := extractSSEDataPayloadView(line)
	if !ok {
		return 0
	}
	obs := apicompat.ObserveAnthropicSSEPayload(payload)
	switch obs.Kind {
	case apicompat.AnthropicOutputText, apicompat.AnthropicOutputThinking, apicompat.AnthropicOutputTool:
		return m.meter.AddAnthropicObservation(obs)
	case apicompat.AnthropicOutputEncrypted:
		if toks := obs.EncryptedTokens(); toks > 0 {
			m.encryptedTokens += toks
			return toks * 4
		}
	}
	return 0
}

func (m *geminiOutputMeter) tokens() int {
	if m == nil {
		return 0
	}
	return m.meter.Tokens() + m.encryptedTokens
}

// geminiChunkHasFinishReason reports whether a raw (unwrapped) Gemini chunk
// carries a non-empty finishReason, indicating that accompanying or subsequent
// usageMetadata is authoritative final usage rather than a provisional count.
func geminiChunkHasFinishReason(chunk []byte) bool {
	return apicompat.GeminiChunkHasFinishReason(chunk, false)
}

// geminiSSELineHasFinishReason reports whether one raw Gemini SSE data line
// (with or without a Code Assist {"response":...} envelope) carries a non-empty
// finishReason.
func geminiSSELineHasFinishReason(line string) bool {
	if !strings.Contains(line, "finishReason") && !strings.Contains(line, `\u`) {
		return false
	}
	payload, ok := extractSSEDataPayloadView(line)
	if !ok {
		return false
	}
	return apicompat.GeminiChunkHasFinishReason(payload, true)
}

// anthropicSSELineHasFinalOutput reports whether an Anthropic SSE data line is
// a message_delta event carrying a numeric positive usage.output_tokens count
// (as opposed to message_start's provisional placeholder).
func anthropicSSELineHasFinalOutput(line string) bool {
	if !strings.Contains(line, "message_delta") && !strings.Contains(line, `\u`) {
		return false
	}
	payload, ok := extractSSEDataPayloadView(line)
	if !ok {
		return false
	}
	return apicompat.AnthropicSSEPayloadHasFinalOutput(payload)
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
func fillIncompleteGeminiOutputWithCap(usage *ClaudeUsage, outputTokens int, requestBody []byte, outputCap int, hasFinalOutput bool) (filledOutput, rawOutput, effectiveCap int) {
	return fillIncompleteGeminiOutputWithCapForProtocol(usage, outputTokens, requestBody, outputCap, hasFinalOutput, incompleteProtocolAuto)
}

func fillIncompleteGeminiOutputWithCapForProtocol(usage *ClaudeUsage, outputTokens int, requestBody []byte, outputCap int, hasFinalOutput bool, protocol incompleteRequestProtocol, models ...string) (filledOutput, rawOutput, effectiveCap int) {
	if usage == nil {
		return 0, 0, 0
	}
	if usage.ImageOutputTokens == 0 && (outputTokens > 0 || (!hasFinalOutput && usage.OutputTokens > 0)) {
		effectiveCap = outputCap
		if effectiveCap <= 0 {
			modelMax := resolveModelMaxOutputTokens(nil, nil, models...)
			if modelMax <= 0 && len(requestBody) > 0 {
				modelMax = resolveModelMaxOutputTokens(nil, nil, extractJSONModelFromBody(requestBody))
			}
			effectiveCap = resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(requestBody, protocol), modelMax)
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
	return filledOutput, rawOutput, effectiveCap
}

func fillIncompleteGeminiUsageWithCap(usage *ClaudeUsage, outputTokens int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, hasFinalOutput bool) (filledOutput, rawOutput, effectiveCap, filledInput int) {
	return fillIncompleteGeminiUsageWithCapForProtocol(usage, outputTokens, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, hasFinalOutput, incompleteProtocolAuto)
}

func fillIncompleteGeminiUsageWithCapForProtocol(usage *ClaudeUsage, outputTokens int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, hasFinalOutput bool, protocol incompleteRequestProtocol, models ...string) (filledOutput, rawOutput, effectiveCap, filledInput int) {
	if usage == nil {
		return 0, 0, 0, 0
	}
	filledOutput, rawOutput, effectiveCap = fillIncompleteGeminiOutputWithCapForProtocol(usage, outputTokens, requestBody, outputCap, hasFinalOutput, protocol, models...)
	if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 && usage.CacheCreationInputTokens == 0 {
		total := precomputedInputTokens
		if !hasPrecomputed {
			total = estimateRequestInputTokensForProtocol(requestBody, protocol, models...)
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

// applyIncompleteGeminiOutputOnlyWithCap bills already-delivered metered output
// when a non-client upstream cancellation interrupts a stream mid-response, using
// the same output cap as the disconnect path while omitting any input estimate.
// Zero-output interruptions remain unbilled.
func applyIncompleteGeminiOutputOnlyWithCap(event string, account *Account, model string, usage *ClaudeUsage, outputTokens int, requestBody []byte, requestedMaxOutputTokens int, hasFinalOutput bool, fallbackModels ...string) {
	applyIncompleteGeminiOutputOnlyWithCapForProtocol(event, account, model, usage, outputTokens, requestBody, requestedMaxOutputTokens, hasFinalOutput, incompleteProtocolAuto, fallbackModels...)
}

func applyIncompleteGeminiOutputOnlyWithCapForProtocol(event string, account *Account, model string, usage *ClaudeUsage, outputTokens int, requestBody []byte, requestedMaxOutputTokens int, hasFinalOutput bool, protocol incompleteRequestProtocol, fallbackModels ...string) {
	if usage == nil || outputTokens <= 0 {
		return
	}
	if requestedMaxOutputTokens <= 0 && len(requestBody) > 0 {
		requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(requestBody, protocol)
	}
	models := append([]string{model}, fallbackModels...)
	outputCap := resolveIncompleteOutputTokenCap(requestedMaxOutputTokens, resolveModelMaxOutputTokens(nil, account, models...))
	filledOutput, rawOutput, effectiveCap := fillIncompleteGeminiOutputWithCapForProtocol(usage, outputTokens, requestBody, outputCap, hasFinalOutput, protocol, models...)
	logIncompleteGeminiUsageWithDisconnect(event, account, model, false, filledOutput, rawOutput, effectiveCap, 0)
}

// applyIncompleteGeminiUsage fills the missing usage of a request whose client left
// or whose balance hold aborted after the upstream accepted it, and logs the estimate.
// event names the log line.
func applyIncompleteGeminiUsage(event string, account *Account, model string, usage *ClaudeUsage, outputTokens int, requestBody []byte, hasFinalOutput bool, fallbackModels ...string) {
	applyIncompleteGeminiUsageForProtocol(event, account, model, usage, outputTokens, requestBody, hasFinalOutput, incompleteProtocolAuto, fallbackModels...)
}

func applyIncompleteGeminiUsageForProtocol(event string, account *Account, model string, usage *ClaudeUsage, outputTokens int, requestBody []byte, hasFinalOutput bool, protocol incompleteRequestProtocol, fallbackModels ...string) {
	models := append([]string{model}, fallbackModels...)
	outputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(requestBody, protocol), resolveModelMaxOutputTokens(nil, account, models...))
	filledOutput, rawOutput, effectiveCap, filledInput := fillIncompleteGeminiUsageWithCapForProtocol(usage, outputTokens, requestBody, 0, false, outputCap, hasFinalOutput, protocol, models...)
	logIncompleteGeminiUsage(event, account, model, filledOutput, rawOutput, effectiveCap, filledInput)
}

// applyIncompleteGeminiUsageWithCap fills the missing usage of a request whose
// client left or whose balance hold aborted after the upstream accepted it (using a
// precomputed input token estimate and requested output limit when requestBody was
// released mid-stream), and logs the estimate. event names the log line.
func applyIncompleteGeminiUsageWithCap(event string, account *Account, model string, usage *ClaudeUsage, outputTokens int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, requestedMaxOutputTokens int, hasFinalOutput bool, fallbackModels ...string) {
	applyIncompleteGeminiUsageWithCapForProtocol(event, account, model, usage, outputTokens, requestBody, precomputedInputTokens, hasPrecomputed, requestedMaxOutputTokens, hasFinalOutput, incompleteProtocolAuto, fallbackModels...)
}

func applyIncompleteGeminiUsageWithCapForProtocol(event string, account *Account, model string, usage *ClaudeUsage, outputTokens int, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, requestedMaxOutputTokens int, hasFinalOutput bool, protocol incompleteRequestProtocol, fallbackModels ...string) {
	if requestedMaxOutputTokens <= 0 && len(requestBody) > 0 {
		requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(requestBody, protocol)
	}
	models := append([]string{model}, fallbackModels...)
	outputCap := resolveIncompleteOutputTokenCap(requestedMaxOutputTokens, resolveModelMaxOutputTokens(nil, account, models...))
	filledOutput, rawOutput, effectiveCap, filledInput := fillIncompleteGeminiUsageWithCapForProtocol(usage, outputTokens, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, hasFinalOutput, protocol, models...)
	logIncompleteGeminiUsage(event, account, model, filledOutput, rawOutput, effectiveCap, filledInput)
}

func logIncompleteGeminiUsage(event string, account *Account, model string, filledOutput, rawOutput, outputCap, filledInput int) {
	logIncompleteGeminiUsageWithDisconnect(event, account, model, true, filledOutput, rawOutput, outputCap, filledInput)
}

func logIncompleteGeminiUsageWithDisconnect(event string, account *Account, model string, clientDisconnect bool, filledOutput, rawOutput, outputCap, filledInput int) {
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
		zap.Bool("client_disconnect", clientDisconnect),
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

// geminiClientCancelError reports whether err is a cancellation caused by the
// departed client (as opposed to an upstream timeout or transport fault such as
// ResponseHeaderTimeout, dial/read i/o timeout, EOF, or connection reset that
// raced with client cancellation).
func geminiClientCancelError(ctx context.Context, c *gin.Context, err error) bool {
	if err == nil || !geminiClientGoneCtx(ctx, c) {
		return false
	}
	return isClientContextErrorMatch(ctx, c, err)
}

// geminiClientCancelDispatched reports whether attempt was dispatched to the
// upstream and failed specifically because the client context ended (never for
// an upstream timeout or transport error that raced with client cancellation).
func geminiClientCancelDispatched(ctx context.Context, c *gin.Context, err error, attempt *geminiUpstreamAttempt) bool {
	return geminiClientCancelError(ctx, c, err) && attempt.dispatched()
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
	return geminiClientGoneForwardResultForProtocol(event, account, requestBody, originalModel, upstreamModel, stream, startTime, incompleteProtocolAuto)
}

func geminiClientGoneForwardResultForProtocol(
	event string,
	account *Account,
	requestBody []byte,
	originalModel, upstreamModel string,
	stream bool,
	startTime time.Time,
	protocol incompleteRequestProtocol,
) *ForwardResult {
	var usage ClaudeUsage
	applyIncompleteGeminiUsageForProtocol(event, account, upstreamModel, &usage, 0, requestBody, false, protocol, originalModel)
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
