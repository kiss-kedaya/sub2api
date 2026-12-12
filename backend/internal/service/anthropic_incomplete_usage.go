package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// Billing policy for an Anthropic Messages request that ends without a usage
// report (the client left, the upstream was cut or stalled). The protocol neutral
// rules and the input estimate live in incomplete_request_usage.go; this file maps
// them onto ClaudeUsage, where InputTokens is the fresh input only and the cache
// read is counted separately.
//
// Anthropic reports input and cache usage on message_start together with a
// provisional output count, and the cumulative output on message_delta. So:
//   - input that message_start reported is kept, never re-estimated;
//   - output is estimated from the content the upstream produced, unless a
//     message_delta reported a cumulative count;
//   - a request that never got a message_start usage is estimated from the request
//     body, 95% of it as cache read and the rest as normal input.

// anthropicOutputMeter counts streamed characters without keeping the text and
// estimates tokens by the rule of estimateTokensForText: about four characters
// per token for mostly ASCII text, one token per character otherwise.
type anthropicOutputMeter struct {
	meter apicompat.TextTokenMeter
}

func (m *anthropicOutputMeter) add(text string) {
	if m == nil {
		return
	}
	m.meter.AddString(text)
}

func (m *anthropicOutputMeter) addJSONRaw(raw []byte) int {
	if m == nil {
		return 0
	}
	return m.meter.AddJSONStringRaw(raw)
}

func (m *anthropicOutputMeter) tokens() int {
	if m == nil {
		return 0
	}
	return m.meter.Tokens()
}

// bpeApproxTokens returns a smooth, cliff-free BPE token approximation (~4 ASCII
// chars per token, ~1 token per non-ASCII rune) used exclusively for runaway-stream
// abort detection so mixed ASCII/CJK output near 80% ASCII never hits a 4x jump.
func (m *anthropicOutputMeter) bpeApproxTokens() int {
	if m == nil {
		return 0
	}
	return m.meter.BPEApproxTokens()
}

// anthropicStreamProgress is what a stream handler learned about the upstream
// answer: how much it produced, and whether a message_delta ever reported the
// cumulative output (message_start only carries a provisional count).
type anthropicStreamProgress struct {
	text                   anthropicOutputMeter
	thinking               anthropicOutputMeter
	tool                   anthropicOutputMeter
	redactedThinkingTokens int
	outputReported         bool
}

// producedTokens is a lower bound of the output the upstream produced.
func (p *anthropicStreamProgress) producedTokens() int {
	if p == nil {
		return 0
	}
	return p.text.tokens() + p.thinking.tokens() + p.tool.tokens() + p.redactedThinkingTokens
}

func (p *anthropicStreamProgress) bpeApproxTokens() int {
	if p == nil {
		return 0
	}
	return p.text.bpeApproxTokens() + p.thinking.bpeApproxTokens() + p.tool.bpeApproxTokens() + p.redactedThinkingTokens
}

// observeData reads one SSE data payload (native, passthrough and Bedrock) in a
// single zero-allocation pass and returns the billable output byte count added.
func (p *anthropicStreamProgress) observeData(data string) int {
	if p == nil || data == "" || data == "[DONE]" {
		return 0
	}
	obs := apicompat.ObserveAnthropicSSEPayload(unsafe.Slice(unsafe.StringData(data), len(data)))
	if obs.SawFinalOutput {
		p.outputReported = true
	}
	switch obs.Kind {
	case apicompat.AnthropicOutputText:
		return p.text.meter.AddAnthropicObservation(obs)
	case apicompat.AnthropicOutputThinking:
		return p.thinking.meter.AddAnthropicObservation(obs)
	case apicompat.AnthropicOutputTool:
		return p.tool.meter.AddAnthropicObservation(obs)
	case apicompat.AnthropicOutputEncrypted:
		if toks := obs.EncryptedTokens(); toks > 0 {
			p.redactedThinkingTokens += toks
			return toks * 4
		}
	}
	return 0
}

// observeEvent is observeData for an already decoded event.
func (p *anthropicStreamProgress) observeEvent(event *apicompat.AnthropicStreamEvent) {
	if p == nil || event == nil {
		return
	}
	switch event.Type {
	case "content_block_start":
		if block := event.ContentBlock; block != nil {
			switch block.Type {
			case "text":
				p.text.add(block.Text)
			case "thinking":
				p.thinking.add(block.Thinking)
			case "tool_use", "server_tool_use", "mcp_tool_use":
				p.tool.add(block.Name)
			case "compaction":
				if trimmed := bytes.TrimSpace(block.Content); len(trimmed) >= 2 && trimmed[0] == '"' {
					p.text.addJSONRaw(trimmed)
				}
			case "redacted_thinking":
				if block.Data != "" {
					p.redactedThinkingTokens += apicompat.EstimateEncryptedBlobTokens(len(block.Data))
				}
			}
		}
	case "content_block_delta":
		if delta := event.Delta; delta != nil {
			switch delta.Type {
			case "text_delta":
				p.text.add(delta.Text)
			case "thinking_delta":
				p.thinking.add(delta.Thinking)
			case "input_json_delta":
				p.tool.add(delta.PartialJSON)
			case "compaction_delta":
				p.text.add(delta.Content)
			}
		}
	case "message_delta":
		if event.Usage != nil && event.Usage.HasOutputTokens() && event.Usage.OutputTokens > 0 {
			p.outputReported = true
		}
	}
}

const (
	anthropicRunawayStreamErrorMessage = "Upstream stream exceeded maximum output limit"
	anthropicRunawayStreamErrorPayload = `{"type":"error","error":{"type":"upstream_error","message":"Upstream stream exceeded maximum output limit"}}`
)

// fillIncompleteAnthropicUsageWithCap applies the estimates field by field and
// returns what it filled in (0 when untouched). Output is raised to the produced content
// only when no message_delta reported the cumulative output, bounded by outputCap
// (falling back to the request's max_tokens or defaultIncompleteOutputTokensCap), and
// never lowered. Input is estimated from the request (or a precomputed token estimate)
// only when the upstream reported no input side at all; InputTokens then holds the
// normal-priced share and CacheReadInputTokens the cache-priced share.
func fillIncompleteAnthropicUsageWithCap(usage *ClaudeUsage, progress *anthropicStreamProgress, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int) (filledOutput, rawOutput, effectiveCap, filledInput int) {
	if usage == nil {
		return 0, 0, 0, 0
	}
	if progress != nil && !progress.outputReported && usage.ImageOutputTokens == 0 {
		rawOutput = progress.producedTokens()
		if rawOutput > 0 {
			effectiveCap = outputCap
			if effectiveCap <= 0 {
				modelMax := resolveModelMaxOutputTokens(nil, nil, extractJSONModelFromBody(requestBody))
				effectiveCap = resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(requestBody, incompleteProtocolAnthropic), modelMax)
			}
			clamped, _ := clampIncompleteOutputTokens(rawOutput, effectiveCap)
			if clamped > usage.OutputTokens {
				usage.OutputTokens = clamped
				filledOutput = clamped
			}
		}
	}
	if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 && usage.CacheCreationInputTokens == 0 {
		total := precomputedInputTokens
		if !hasPrecomputed {
			total = estimateRequestInputTokensForProtocol(requestBody, incompleteProtocolAnthropic)
		}
		if total > 0 {
			split := splitAnthropicIncompleteInput(total)
			usage.InputTokens = split.Fresh
			usage.CacheReadInputTokens = split.CacheRead
			usage.CacheReadEstimated = true
			filledInput = split.Total
		}
	}
	return filledOutput, rawOutput, effectiveCap, filledInput
}

// estimateIncompleteAnthropicUsageWithCap gates fillIncompleteAnthropicUsageWithCap:
// input is billed once the request was dispatched and the client then left, or whenever
// output was produced. An upstream break that produced nothing stays free.
func estimateIncompleteAnthropicUsageWithCap(usage *ClaudeUsage, progress *anthropicStreamProgress, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, clientDisconnect bool) (outputTokens, rawOutput, effectiveCap, inputTokens int) {
	if usage == nil {
		return 0, 0, 0, 0
	}
	if !clientDisconnect && progress.producedTokens() <= 0 {
		return 0, 0, 0, 0
	}
	return fillIncompleteAnthropicUsageWithCap(usage, progress, requestBody, precomputedInputTokens, hasPrecomputed, outputCap)
}

// anthropicEstimateSkippedForError lists the failures that keep their own
// accounting: a replayable failover (the retry is billed on its own) and an
// upstream error event already forwarded to the client. A mid-stream balance
// withholding abort MUST NOT be skipped: output was already delivered to the
// client and must be estimated and billed rather than refunded.
func anthropicEstimateSkippedForError(err error) bool {
	if err == nil {
		return false
	}
	var failoverErr *UpstreamFailoverError
	var streamErr *AnthropicPassthroughStreamError
	return errors.As(err, &failoverErr) || errors.As(err, &streamErr)
}

func logAnthropicIncompleteEstimate(accountID int64, requestID, model string, clientDisconnect bool, outputTokens, rawOutput, outputCap, inputTokens int, cause error) {
	if outputTokens == 0 && inputTokens == 0 {
		return
	}
	fields := []zap.Field{
		zap.String("component", "service.gateway"),
		zap.Int64("account_id", accountID),
		zap.String("model", strings.TrimSpace(model)),
		zap.String("request_id", requestID),
		zap.Bool("client_disconnect", clientDisconnect),
		zap.Int("estimated_output_tokens", outputTokens),
		zap.Int("estimated_input_tokens", inputTokens),
		zap.Int("estimated_cache_read_tokens", anthropicIncompleteCacheReadTokens(inputTokens)),
		zap.Error(cause),
	}
	if outputTokens > 0 && rawOutput > outputTokens && outputCap > 0 {
		fields = append(fields,
			zap.Int("estimated_output_tokens_raw", rawOutput),
			zap.Int("estimated_output_tokens_cap", outputCap),
		)
	}
	logger.L().With(fields...).Warn("anthropic_usage.incomplete_stream_estimated")
}

// applyIncompleteAnthropicStreamUsageWithCap fills the stream result's usage from
// the estimates when the stream ended without a terminal frame, bounding output by
// outputCap (falling back to the request's max_tokens or defaultIncompleteOutputTokensCap).
// requestBody is the body that was sent to the upstream (optional when a precomputed
// estimate is passed).
func applyIncompleteAnthropicStreamUsageWithCap(account *Account, result *streamingResult, requestBody []byte, precomputedInputTokens int, hasPrecomputed bool, outputCap int, model, requestID string, streamErr error) (outputTokens, inputTokens int) {
	if result == nil || result.usage == nil || !result.incompleteStream || anthropicEstimateSkippedForError(streamErr) {
		return 0, 0
	}
	var rawOutput, effectiveCap int
	outputTokens, rawOutput, effectiveCap, inputTokens = estimateIncompleteAnthropicUsageWithCap(result.usage, result.progress, requestBody, precomputedInputTokens, hasPrecomputed, outputCap, result.clientDisconnect)
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	logAnthropicIncompleteEstimate(accountID, requestID, model, result.clientDisconnect, outputTokens, rawOutput, effectiveCap, inputTokens, streamErr)
	return outputTokens, inputTokens
}

// anthropicEstimateSource is what the converted handlers (Chat Completions and
// Responses served by an Anthropic upstream) need to estimate usage.
type anthropicEstimateSource struct {
	account *Account
	// body is the Anthropic request body that was sent to the upstream.
	body                 []byte
	precomputedInputToks int
	hasPrecomputed       bool
	outputCap            int
	// model is the model name used for the log line.
	model string
}

// fill estimates the usage of a converted answer that ended without a terminal
// frame, in place, and logs what it filled in.
func (e anthropicEstimateSource) fill(usage *ClaudeUsage, progress *anthropicStreamProgress, requestID string, clientDisconnect bool, cause error) {
	outputCap := e.outputCap
	if outputCap <= 0 {
		outputCap = resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(e.body, incompleteProtocolAnthropic), resolveModelMaxOutputTokens(nil, e.account, e.model))
	}
	outputTokens, rawOutput, effectiveCap, inputTokens := estimateIncompleteAnthropicUsageWithCap(usage, progress, e.body, e.precomputedInputToks, e.hasPrecomputed, outputCap, clientDisconnect)
	accountID := int64(0)
	if e.account != nil {
		accountID = e.account.ID
	}
	logAnthropicIncompleteEstimate(accountID, requestID, e.model, clientDisconnect, outputTokens, rawOutput, effectiveCap, inputTokens, cause)
}

const (
	anthropicGoneStream  = "stream usage incomplete after disconnect"
	anthropicGoneRequest = "request abandoned by the client"
)

// anthropicClientGoneError marks a failure that is the departed client's doing.
// It matches context.Canceled, so the handler neither fails over nor evicts the
// account or its sticky session for it.
type anthropicClientGoneError struct {
	prefix string
	cause  error
}

func newAnthropicClientGoneError(prefix string, cause error) error {
	if cause == nil {
		cause = context.Canceled
	}
	return &anthropicClientGoneError{prefix: prefix, cause: cause}
}

func (e *anthropicClientGoneError) Error() string { return e.prefix + ": " + e.cause.Error() }

func (e *anthropicClientGoneError) Unwrap() error { return e.cause }

func (e *anthropicClientGoneError) Is(target error) bool { return target == context.Canceled }

// anthropicClientContexts returns the contexts whose end means the client is
// gone: the execution context and, when it is a different one, the request's.
func anthropicClientContexts(ctx context.Context, c *gin.Context) []context.Context {
	var out []context.Context
	if ctx != nil && ctx.Done() != nil {
		out = append(out, ctx)
	}
	if c != nil && c.Request != nil {
		if reqCtx := c.Request.Context(); reqCtx != nil && reqCtx.Done() != nil &&
			(len(out) == 0 || out[0].Done() != reqCtx.Done()) {
			out = append(out, reqCtx)
		}
	}
	return out
}

// anthropicClientWatch closes the upstream body the moment the client is gone,
// whether its context ended or a write to it failed. Frames the scanner already
// read are still processed, so a terminal frame that had arrived keeps its real
// usage.
type anthropicClientWatch struct {
	gone     atomic.Bool
	closer   io.Closer
	contexts []context.Context
	stops    []func() bool
}

func newAnthropicClientWatch(ctx context.Context, c *gin.Context, closer io.Closer) *anthropicClientWatch {
	if drain := nonStreamDisconnectDrainFromContexts(ctx, c); drain != nil {
		watchParent := ctx
		if c != nil && c.Request != nil && c.Request.Context() != nil {
			watchParent = c.Request.Context()
		}
		drainCtx, _ := drain.detachUpstreamContext(watchParent)
		w := &anthropicClientWatch{closer: closer, contexts: []context.Context{drainCtx}}
		w.stops = append(w.stops, context.AfterFunc(drainCtx, w.markGone))
		if drainCtx.Err() != nil {
			w.markGone()
		}
		return w
	}
	w := &anthropicClientWatch{closer: closer, contexts: anthropicClientContexts(ctx, c)}
	for _, clientCtx := range w.contexts {
		w.stops = append(w.stops, context.AfterFunc(clientCtx, w.markGone))
		if clientCtx.Err() != nil {
			w.markGone()
		}
	}
	return w
}

func (w *anthropicClientWatch) markGone() {
	if w == nil || w.gone.Swap(true) {
		return
	}
	if w.closer != nil {
		_ = w.closer.Close()
	}
}

// isGoneFast checks the atomic flag populated by context.AfterFunc and
// markGone, avoiding per-SSE-frame interface dispatch onto context.Err().
// Terminal/EOF/error paths continue to call isGone() so any AfterFunc
// scheduling lag is closed before classifying the stream outcome.
func (w *anthropicClientWatch) isGoneFast() bool {
	return w != nil && w.gone.Load()
}

func (w *anthropicClientWatch) isGone() bool {
	if w == nil {
		return false
	}
	if w.gone.Load() {
		return true
	}
	for _, clientCtx := range w.contexts {
		if clientCtx.Err() != nil {
			w.markGone()
			return true
		}
	}
	return false
}

func (w *anthropicClientWatch) stop() {
	if w == nil {
		return
	}
	for _, stop := range w.stops {
		stop()
	}
}

// anthropicAttempt is one try of an upstream call. written is set once the whole
// request was handed to the upstream connection; answered once the upstream began
// to answer (any status), after which the try is no longer "waiting for usage".
type anthropicAttempt struct {
	written  atomic.Bool
	answered atomic.Bool
}

// anthropicUpstreamCall ties the upstream requests of one forward to its client.
// A stream's upstream context is detached from the request (the API key slot
// lease owns its lifetime); this call context ends with either that lease or the
// client, so a departed client closes the upstream at once, also while the
// response headers are still awaited.
type anthropicUpstreamCall struct {
	ctx         context.Context
	cancel      context.CancelFunc
	release     context.CancelFunc
	clients     []context.Context
	stops       []func() bool
	current     atomic.Pointer[anthropicAttempt]
	clientCause atomic.Pointer[error]
	drain       *NonStreamDisconnectDrain
}

func newAnthropicUpstreamCall(ctx context.Context, c *gin.Context, stream bool) *anthropicUpstreamCall {
	if drain := nonStreamDisconnectDrainFromContexts(ctx, c); drain != nil {
		base, release := drain.detachUpstreamContext(ctx)
		callCtx, cancel := context.WithCancel(base)
		return &anthropicUpstreamCall{
			ctx:     callCtx,
			cancel:  cancel,
			release: release,
			clients: anthropicClientContexts(ctx, c),
			drain:   drain,
		}
	}
	base, release := detachStreamUpstreamContext(ctx, stream)
	callCtx, cancel := context.WithCancel(base)
	call := &anthropicUpstreamCall{ctx: callCtx, cancel: cancel, release: release, clients: anthropicClientContexts(ctx, c)}
	for _, clientCtx := range call.clients {
		clientCtx := clientCtx
		if cause := clientCtx.Err(); cause != nil {
			call.clientCause.CompareAndSwap(nil, &cause)
			cancel()
			continue
		}
		call.stops = append(call.stops, context.AfterFunc(clientCtx, func() {
			if cause := clientCtx.Err(); cause != nil {
				call.clientCause.CompareAndSwap(nil, &cause)
			}
			cancel()
		}))
	}
	return call
}

// attempt starts a new try and returns the context to build its request with. The
// request-written mark is per try, so a try the upstream rejected can never make
// a later try that was cut off look dispatched.
func (u *anthropicUpstreamCall) attempt() context.Context {
	current := &anthropicAttempt{}
	u.current.Store(current)
	return httptrace.WithClientTrace(u.ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				current.written.Store(true)
			}
		},
		GotFirstResponseByte: func() { current.answered.Store(true) },
	})
}

// markAnswered records that the current try got an answer from the upstream.
func (u *anthropicUpstreamCall) markAnswered() {
	if current := u.current.Load(); current != nil {
		current.answered.Store(true)
	}
}

// dispatched reports whether the current try was fully written to the upstream and
// is still waiting for its answer. A try the upstream already answered (for
// example with a retryable status) was judged by that answer, not by the client.
func (u *anthropicUpstreamCall) dispatched() bool {
	current := u.current.Load()
	return current != nil && current.written.Load() && !current.answered.Load()
}

func (u *anthropicUpstreamCall) clientGone() bool {
	for _, clientCtx := range u.clients {
		if clientCtx.Err() != nil {
			return true
		}
	}
	return false
}

// departedClient reports whether err is the departed client's doing: its context
// ended and the upstream call failed with that cancellation, not with a fault.
// When non-stream disconnect drain is active, client cancellation does not abort
// the upstream call directly; if the drain window later expires, return false so
// the caller records an unbilled drain_timeout instead of estimating input usage.
func (u *anthropicUpstreamCall) departedClient(err error) bool {
	if u != nil && u.drain != nil {
		return false
	}
	if err == nil || !u.clientGone() {
		return false
	}
	var failoverErr *UpstreamFailoverError
	if errors.As(err, &failoverErr) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		if cause := u.clientCause.Load(); cause != nil && (errors.Is(*cause, context.Canceled) || errors.Is(*cause, context.DeadlineExceeded)) {
			return true
		}
		for _, clientCtx := range u.clients {
			if errors.Is(clientCtx.Err(), context.Canceled) {
				return true
			}
		}
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if cause := u.clientCause.Load(); cause != nil && errors.Is(*cause, context.DeadlineExceeded) {
			return true
		}
		for _, clientCtx := range u.clients {
			if errors.Is(clientCtx.Err(), context.DeadlineExceeded) {
				return true
			}
		}
	}
	return false
}

// drainEnded reports whether non-stream disconnect drain was active and the
// upstream call context itself was canceled (e.g., drain.Timeout expired or
// API key slot lease was lost). Callers return (nil, err) directly without
// recording a synthetic ops upstream transport fault or triggering failover.
func (u *anthropicUpstreamCall) drainEnded() bool {
	return u != nil && u.drain != nil && u.ctx != nil && u.ctx.Err() != nil
}

func (u *anthropicUpstreamCall) close() {
	for _, stop := range u.stops {
		stop()
	}
	u.cancel()
	u.release()
}

// anthropicClientGoneResult is the billing result of a request the client left
// before any usage was reported: the request was sent, so its input is billed,
// estimated from the body that went upstream (95% as cache read). Nothing is
// billed when the body cannot be estimated. resp is the upstream response when
// its headers already arrived.
func anthropicClientGoneResult(account *Account, requestBody []byte, model, upstreamModel string, stream bool, startTime time.Time, resp *http.Response) *ForwardResult {
	total := estimateRequestInputTokensForProtocol(requestBody, incompleteProtocolAnthropic, upstreamModel, model)
	if total <= 0 {
		return nil
	}
	split := splitAnthropicIncompleteInput(total)
	result := &ForwardResult{
		Usage:            ClaudeUsage{InputTokens: split.Fresh, CacheReadInputTokens: split.CacheRead, CacheReadEstimated: true},
		Model:            model,
		UpstreamModel:    upstreamModel,
		Stream:           stream,
		Duration:         time.Since(startTime),
		ClientDisconnect: true,
	}
	if resp != nil {
		result.RequestID = resp.Header.Get("x-request-id")
		result.UpstreamHeaders = resp.Header
	}
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	logAnthropicIncompleteEstimate(accountID, result.RequestID, model, true, 0, 0, 0, split.Total, nil)
	return result
}

// anthropicFastDeltaStartsTTFT reports whether a fast-path Anthropic
// content_block_delta frame carries non-empty text, thinking, tool input JSON,
// or compaction content suitable for stamping firstTokenMs.
func anthropicFastDeltaStartsTTFT(deltaType, payloadRaw string) bool {
	if payloadRaw == "" || payloadRaw == "null" || payloadRaw == `""` {
		return false
	}
	switch deltaType {
	case "text_delta", "thinking_delta", "input_json_delta", "compaction_delta":
		return true
	default:
		return false
	}
}

// anthropicSlowFrameStartsTTFT reports whether a slow-path Anthropic SSE data
// JSON frame is a content_block_delta carrying non-empty output content.
func anthropicSlowFrameStartsTTFT(trimmed string) bool {
	if trimmed == "" || trimmed == "[DONE]" || !strings.HasPrefix(trimmed, "{") {
		return false
	}
	parsed := gjson.Parse(trimmed)
	if parsed.Get("type").String() != "content_block_delta" {
		return false
	}
	delta := parsed.Get("delta")
	if !delta.Exists() || !delta.IsObject() {
		return false
	}
	switch delta.Get("type").String() {
	case "text_delta":
		return delta.Get("text").String() != ""
	case "thinking_delta":
		return delta.Get("thinking").String() != ""
	case "input_json_delta":
		return delta.Get("partial_json").String() != ""
	case "compaction_delta":
		return delta.Get("content").String() != ""
	default:
		return false
	}
}

// mergeAnthropicUsageIterations parses Anthropic Compaction API usage.iterations[]
// and raises usage counters to max(current, sum(iterations)) so compaction turns
// whose top-level output_tokens is 0 retain full billing accuracy.
func mergeAnthropicUsageIterations(usageNode gjson.Result, usage *ClaudeUsage) {
	if usage == nil || !usageNode.Exists() || !usageNode.IsObject() {
		return
	}
	iterations := usageNode.Get("iterations")
	if !iterations.Exists() || !iterations.IsArray() {
		return
	}
	var sumIn, sumOut, sumCC, sumCR, sumCC5m, sumCC1h int
	count := 0
	iterations.ForEach(func(_, it gjson.Result) bool {
		if !it.IsObject() {
			return true
		}
		count++
		sumIn += clampNonNegativeInt(int(it.Get("input_tokens").Int()))
		sumOut += clampNonNegativeInt(int(it.Get("output_tokens").Int()))
		itCC := clampNonNegativeInt(int(it.Get("cache_creation_input_tokens").Int()))
		itCC5m := clampNonNegativeInt(int(it.Get("cache_creation.ephemeral_5m_input_tokens").Int()))
		itCC1h := clampNonNegativeInt(int(it.Get("cache_creation.ephemeral_1h_input_tokens").Int()))
		if itCC == 0 && (itCC5m > 0 || itCC1h > 0) {
			itCC = itCC5m + itCC1h
		}
		sumCC += itCC
		sumCC5m += itCC5m
		sumCC1h += itCC1h
		itCR := clampNonNegativeInt(int(it.Get("cache_read_input_tokens").Int()))
		if itCR == 0 {
			itCR = clampNonNegativeInt(int(it.Get("cached_tokens").Int()))
		}
		sumCR += itCR
		return true
	})
	if count == 0 {
		return
	}
	if sumIn > usage.InputTokens {
		usage.InputTokens = sumIn
	}
	if sumOut > usage.OutputTokens {
		usage.OutputTokens = sumOut
	}
	if sumCC > usage.CacheCreationInputTokens {
		usage.CacheCreationInputTokens = sumCC
		usage.CacheCreationRecoveredFromIterations = true
	} else if sumCC > 0 && sumCC == usage.CacheCreationInputTokens && sumCC5m+sumCC1h < sumCC {
		usage.CacheCreationRecoveredFromIterations = true
	}
	if sumCR > usage.CacheReadInputTokens {
		usage.CacheReadInputTokens = sumCR
	}
	if sumCC5m > usage.CacheCreation5mTokens {
		usage.CacheCreation5mTokens = sumCC5m
	}
	if sumCC1h > usage.CacheCreation1hTokens {
		usage.CacheCreation1hTokens = sumCC1h
	}
}

// mergeAnthropicUsageIterationsFromMap mirrors mergeAnthropicUsageIterations for
// map-decoded Anthropic SSE usage objects.
func mergeAnthropicUsageIterationsFromMap(usageObj map[string]any, patch *sseUsagePatch) {
	if len(usageObj) == 0 || patch == nil {
		return
	}
	rawIters, ok := usageObj["iterations"].([]any)
	if !ok || len(rawIters) == 0 {
		return
	}
	var sumIn, sumOut, sumCC, sumCR, sumCC5m, sumCC1h int
	count := 0
	for _, raw := range rawIters {
		it, ok := raw.(map[string]any)
		if !ok || len(it) == 0 {
			continue
		}
		count++
		if v, ok := parseSSEUsageInt(it["input_tokens"]); ok {
			sumIn += clampNonNegativeInt(v)
		}
		if v, ok := parseSSEUsageInt(it["output_tokens"]); ok {
			sumOut += clampNonNegativeInt(v)
		}
		itCC := 0
		if v, ok := parseSSEUsageInt(it["cache_creation_input_tokens"]); ok {
			itCC = clampNonNegativeInt(v)
		}
		var itCC5m, itCC1h int
		if cc, ok := it["cache_creation"].(map[string]any); ok {
			if v, ok := parseSSEUsageInt(cc["ephemeral_5m_input_tokens"]); ok {
				itCC5m = clampNonNegativeInt(v)
			}
			if v, ok := parseSSEUsageInt(cc["ephemeral_1h_input_tokens"]); ok {
				itCC1h = clampNonNegativeInt(v)
			}
		}
		if itCC == 0 && (itCC5m > 0 || itCC1h > 0) {
			itCC = itCC5m + itCC1h
		}
		sumCC += itCC
		sumCC5m += itCC5m
		sumCC1h += itCC1h
		itCR := 0
		if v, ok := parseSSEUsageInt(it["cache_read_input_tokens"]); ok {
			itCR = clampNonNegativeInt(v)
		}
		if itCR == 0 {
			if v, ok := parseSSEUsageInt(it["cached_tokens"]); ok {
				itCR = clampNonNegativeInt(v)
			}
		}
		sumCR += itCR
	}
	if count == 0 {
		return
	}
	if sumIn > patch.inputTokens {
		patch.inputTokens = sumIn
		patch.hasInputTokens = true
	}
	if sumOut > patch.outputTokens {
		patch.outputTokens = sumOut
		patch.hasOutputTokens = true
	}
	if sumCC > patch.cacheCreationInputTokens {
		patch.cacheCreationInputTokens = sumCC
		patch.hasCacheCreationInput = true
		patch.cacheCreationRecoveredFromIterations = true
	} else if sumCC > 0 && sumCC == patch.cacheCreationInputTokens && sumCC5m+sumCC1h < sumCC {
		patch.cacheCreationRecoveredFromIterations = true
	}
	if sumCR > patch.cacheReadInputTokens {
		patch.cacheReadInputTokens = sumCR
		patch.hasCacheReadInput = true
	}
	if sumCC5m > patch.cacheCreation5mTokens {
		patch.cacheCreation5mTokens = sumCC5m
		patch.hasCacheCreation5m = true
	}
	if sumCC1h > patch.cacheCreation1hTokens {
		patch.cacheCreation1hTokens = sumCC1h
		patch.hasCacheCreation1h = true
	}
}

// estimateAnthropicNonStreamOutputTokens estimates output tokens from delivered
// content blocks in a non-streaming Anthropic Messages JSON response when the
// upstream erroneously reports output_tokens=0.
func estimateAnthropicNonStreamOutputTokens(body []byte) int {
	if len(body) == 0 {
		return 0
	}
	content := gjson.GetBytes(body, "content")
	if !content.Exists() || !content.IsArray() {
		return 0
	}
	total := 0
	content.ForEach(func(_, block gjson.Result) bool {
		if !block.IsObject() {
			return true
		}
		switch block.Get("type").String() {
		case "text":
			total += apicompat.EstimateTokensForTextFast(block.Get("text").String())
		case "thinking":
			total += apicompat.EstimateTokensForTextFast(block.Get("thinking").String())
		case "compaction":
			total += apicompat.EstimateTokensForTextFast(block.Get("content").String())
		case "redacted_thinking":
			if data := strings.TrimSpace(block.Get("data").String()); data != "" {
				total += apicompat.EstimateEncryptedBlobTokens(len(data))
			}
		case "tool_use", "server_tool_use", "mcp_tool_use":
			total += apicompat.EstimateTokensForTextFast(block.Get("name").String())
			if inp := block.Get("input"); inp.Exists() && inp.Type != gjson.Null {
				raw := strings.TrimSpace(inp.Raw)
				if raw != "" && raw != "{}" && raw != "null" {
					total += apicompat.EstimateTokensForTextFast(raw)
				}
			}
		}
		return true
	})
	return total
}

// fillDeliveredAnthropicOutputAndZeroInputUsage guards completed Anthropic
// responses against two upstream reporting bugs:
//  1. Upstream delivered non-whitespace text/thinking/tool output (e.g. Kimi
//     pause_turn or DeepSeek/Anthropic relays) yet reported output_tokens=0.
//  2. Upstream reported input_tokens=0 & cache=0 even though output_tokens>0
//     or stop_reason=refusal occurred.
func fillDeliveredAnthropicOutputAndZeroInputUsage(
	usage *ClaudeUsage,
	deliveredOutputTokens int,
	requestBody []byte,
	precomputedInputTokens int,
	hasPrecomputed bool,
	outputCap int,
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
			effectiveCap = resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(requestBody, incompleteProtocolAnthropic), modelMax)
		}
		clamped, _ := clampIncompleteOutputTokens(deliveredOutputTokens, effectiveCap)
		if clamped > 0 {
			usage.OutputTokens = clamped
			filledOutput = clamped
		}
	}
	if usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 && usage.CacheCreationInputTokens == 0 &&
		(usage.OutputTokens > 0 || usage.ImageOutputTokens > 0 || usage.Refusal) {
		total := precomputedInputTokens
		if !hasPrecomputed || total <= 0 {
			if len(requestBody) > 0 {
				total = estimateRequestInputTokensForProtocol(requestBody, incompleteProtocolAnthropic, models...)
			}
		}
		if total > 0 {
			split := splitAnthropicIncompleteInput(total)
			usage.InputTokens = split.Fresh
			usage.CacheReadInputTokens = split.CacheRead
			usage.CacheReadEstimated = true
			filledInput = split.Total
		}
	}
	return filledOutput, filledInput
}
