package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

// errOpenAISSEPanic is delivered through the existing scan-error path when an
// async OpenAI SSE reader goroutine panics. It is a plain local error (wrapping
// streamengine.ErrStreamPanic): it must not book an upstream account failure or
// fail over to another account.
var errOpenAISSEPanic = fmt.Errorf("openai SSE reader panicked: %w", streamengine.ErrStreamPanic)

func logOpenAISSEReaderPanic(path string, accountID int64, model string, recovered any) {
	logger.LegacyPrintf(
		"service.openai_gateway",
		"OpenAI SSE reader panic: path=%s account=%d model=%s error=%v\n%s",
		path, accountID, model, recovered, debug.Stack(),
	)
}

const (
	// Grace for a canceled client whose upstream answer is ONE buffered body
	// (non-stream success, any error body): the final JSON is the only place usage
	// is reported, so closing early would make the work free. SSE responses do not
	// use it; they close the upstream the moment the client leaves.
	openAIStreamClientDisconnectDrainTimeoutDefault = 180 * time.Second
	// Safety net only. After the upstream body is closed for a departed client the
	// scanner's read fails at once; this bound keeps the loop from waiting on a body
	// whose Close does not unblock Read.
	openAIStreamDisconnectCloseGrace = time.Second

	// Bounded async SSE line queue: restores multi-event batch flushing when
	// upstream delivers multiple lines per Read while keeping unconsumed memory
	// strictly bounded (lines above openAIStreamAsyncAckLineBytes fall back to
	// 1-in-flight ack backpressure, as does the pre-output firstOutputScanGuard).
	openAIStreamEventQueueSize    = streamengine.DefaultQueueSize
	openAIStreamAsyncAckLineBytes = 4 * 1024

	streamOutcomeReporterContextKey = "sub2api.stream_outcome_reporter"
)

func getSSEBufWriter4K(w io.Writer) *bufio.Writer {
	return streamengine.GetBufWriter4K(w)
}

func putSSEBufWriter4K(bw *bufio.Writer) {
	streamengine.PutBufWriter4K(bw)
}

var sseNewlineBytes = streamengine.NewlineBytes

// StreamOutcomeReporter lets streaming handlers that already parse SSE frames
// report text-delta and terminal outcomes directly to the RequestTiming
// middleware, allowing it to bypass per-byte OutcomeObserver re-parsing.
type StreamOutcomeReporter interface {
	EnableDirectStreamOutcome() bool
	DisableDirectStreamOutcome()
	MarkStreamTextDelta()
	ReportStreamTerminal(terminal string)
}

// SetStreamOutcomeReporter attaches a request-scoped StreamOutcomeReporter to c.
func SetStreamOutcomeReporter(c *gin.Context, reporter StreamOutcomeReporter) {
	if c == nil || reporter == nil {
		return
	}
	c.Set(streamOutcomeReporterContextKey, reporter)
}

// ClearStreamOutcomeReporter detaches any StreamOutcomeReporter from c before
// the Gin context returns to the pool.
func ClearStreamOutcomeReporter(c *gin.Context) {
	if c == nil {
		return
	}
	if _, ok := c.Get(streamOutcomeReporterContextKey); ok {
		c.Set(streamOutcomeReporterContextKey, (StreamOutcomeReporter)(nil))
	}
}

func streamOutcomeReporterFromContext(c *gin.Context) StreamOutcomeReporter {
	if c == nil {
		return nil
	}
	v, ok := c.Get(streamOutcomeReporterContextKey)
	if !ok {
		return nil
	}
	reporter, _ := v.(StreamOutcomeReporter)
	return reporter
}

func prependSSEDataPrefix(payload []byte) []byte {
	out := make([]byte, len("data: ")+len(payload))
	copy(out, "data: ")
	copy(out[len("data: "):], payload)
	return out
}

func openAIStreamFrameStatusOrErrorFailed(root gjson.Result) bool {
	if !root.IsObject() {
		return false
	}
	for _, path := range []string{"status", "response.status"} {
		switch root.Get(path).String() {
		case "failed", "incomplete", "cancelled", "canceled":
			return true
		}
	}
	for _, path := range []string{"error", "response.error"} {
		errVal := root.Get(path)
		if !errVal.Exists() || errVal.Type == gjson.Null || errVal.Type == gjson.False {
			continue
		}
		switch errVal.Type {
		case gjson.True:
			return true
		case gjson.String:
			if errVal.Str != "" {
				return true
			}
		case gjson.JSON:
			if errVal.IsObject() {
				hasKey := false
				errVal.ForEach(func(_, _ gjson.Result) bool {
					hasKey = true
					return false
				})
				if hasKey {
					return true
				}
			}
		}
	}
	return false
}

// openaiStreamingResult streaming response result
type openaiStreamingResult struct {
	usage                    *OpenAIUsage
	firstTokenMs             *int
	responseID               string
	imageCount               int
	imageOutputSizes         []string
	searchCount              int
	nonBillableUpstreamError bool
	evictStickySession       bool
	clientDisconnect         bool
	// incompleteStream is true when the stream ended without any terminal frame, so
	// no real usage was reported (unless an early frame carried some).
	incompleteStream bool
	// incompleteOutputTokens is a lower-bound estimate of the output the upstream
	// produced in that case. It is 0 when the stream reached a terminal frame or
	// produced nothing.
	incompleteOutputTokens int
	// hasFinalOutput is true once a terminal frame reported an authoritative
	// OutputTokens figure; incomplete-stream estimation preserves it verbatim.
	hasFinalOutput            bool
	observedVideoReadToolCall bool
}

type openaiNonStreamingResult struct {
	*OpenAIUsage
	usage                     *OpenAIUsage
	responseID                string
	imageCount                int
	imageOutputSizes          []string
	searchCount               int
	fixedToolBilling          bool
	nonBillableUpstreamError  bool
	evictStickySession        bool
	incompleteOutputTokens    int
	hasFinalOutput            bool
	balanceAborted            bool
	observedVideoReadToolCall bool
}

func (s *OpenAIGatewayService) handleStreamingResponse(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, startTime time.Time, originalModel, mappedModel string) (*openaiStreamingResult, error) {
	return s.handleStreamingResponseWithReasoning(ctx, resp, c, account, startTime, originalModel, mappedModel, "")
}

func (s *OpenAIGatewayService) handleStreamingResponseWithReasoning(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, startTime time.Time, originalModel, mappedModel, reasoningEffort string) (*openaiStreamingResult, error) {
	releaseOpenAIResponsesRejectedFieldRetryBodies(c)
	nativeReasoning := s.newDeepSeekNativeReasoningRecorder(c, account)
	// detachUpstreamContext deliberately keeps billing/failover work independent.
	// When the client leaves, the upstream connection is closed at once; whatever
	// was already produced is billed from an estimate (see openai_stream_incomplete_usage.go).
	watchCtx := ctx
	if c != nil && c.Request != nil {
		watchCtx = c.Request.Context()
	}
	if watchCtx == nil {
		watchCtx = context.Background()
	}
	var drainTimer *time.Timer
	var drainCh <-chan time.Time
	clientDisconnected := false
	clientCancelCh := watchCtx.Done()
	streamAccountID := int64(0)
	if account != nil {
		streamAccountID = account.ID
	}
	onClientDisconnect := func() {
		if clientDisconnected {
			return
		}
		clientDisconnected = true
		// Stop paying for output nobody will read: close the upstream now. Frames the
		// scanner already queued are still processed, so a terminal frame that had
		// arrived keeps its real usage; otherwise billing uses the estimate.
		_ = resp.Body.Close()
		drainTimer = time.NewTimer(openAIStreamDisconnectCloseGrace)
		drainCh = drainTimer.C
		logger.LegacyPrintf("service.openai_gateway", "Client disconnected during streaming, upstream connection closed: account=%d model=%s", streamAccountID, originalModel)
	}
	observeClientCancellation := func() {
		if clientDisconnected || clientCancelCh == nil {
			return
		}
		select {
		case <-clientCancelCh:
			clientCancelCh = nil
			onClientDisconnect()
		default:
		}
	}
	defer func() {
		if drainTimer != nil {
			drainTimer.Stop()
		}
		_ = resp.Body.Close()
	}()

	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	persistentStream := strings.EqualFold(strings.TrimSpace(reasoningEffort), "persistent") || isOpenAIPersistentRequestContext(c)
	firstOutputTimeout := time.Duration(0)
	if account != nil && account.Platform == PlatformOpenAI {
		effectiveEffort := reasoningEffort
		if persistentStream && strings.TrimSpace(effectiveEffort) == "" {
			effectiveEffort = "persistent"
		}
		firstOutputTimeout = s.openAIFirstOutputTimeout(effectiveEffort)
	}
	guardFirstOutput := firstOutputTimeout > 0
	stageFirstOutput := account != nil && account.Platform == PlatformOpenAI
	var attemptResponseHeaders http.Header
	if stageFirstOutput {
		if s.responseHeaderFilter != nil {
			attemptResponseHeaders = responseheaders.FilterHeaders(resp.Header, s.responseHeaderFilter)
		} else if requestID := strings.TrimSpace(resp.Header.Get("x-request-id")); requestID != "" {
			attemptResponseHeaders = http.Header{"X-Request-Id": []string{requestID}}
		}
		s.reconcileOpenAIOutboundResponseHeaders(attemptResponseHeaders, c, originalModel, mappedModel)
	} else if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		s.reconcileOpenAIOutboundResponseHeaders(c.Writer.Header(), c, originalModel, mappedModel)
	}
	// x-codex-turn-state 不在通用响应头白名单内，按 Codex 协议显式回传：
	// 客户端会在同回合的后续请求中回带（openai_codex_turn_state.go）。
	// OpenAI 首个语义输出前只暂存，溯源在 applyAttemptResponseHeaders 真正提交时记录。
	if stageFirstOutput {
		stageOpenAICodexTurnState(&attemptResponseHeaders, resp.Header)
	} else {
		s.relayOpenAICodexTurnState(c, account, resp.Header)
	}

	// Set SSE response headers
	streamengine.WriteSSEHeaders(c.Writer.Header())

	// Pass through other headers
	if !stageFirstOutput && resp.Header.Get("x-request-id") != "" {
		v := resp.Header.Get("x-request-id")
		if clientprivacy.Text(v) == v {
			c.Header("x-request-id", v)
		}
	}
	applyAttemptResponseHeaders := func() {
		if !stageFirstOutput || len(attemptResponseHeaders) == 0 || c.Writer.Written() {
			return
		}
		responseheaders.WritePreparedHeaders(c.Writer.Header(), attemptResponseHeaders)
		// 暂存头此刻才真正写给客户端：turn-state 溯源在这里记录（见
		// noteStagedOpenAICodexTurnStateCommitted 的 failover 说明）。
		s.noteStagedOpenAICodexTurnStateCommitted(c, account, attemptResponseHeaders)
		// These headers describe this gateway's SSE stream and are stable across
		// account attempts. Keep them authoritative over upstream values.
		streamengine.WriteSSEHeaders(c.Writer.Header())
	}

	w := c.Writer
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	// Read once: Responses usage arrives on the terminal frame while MSH per-TTL
	// buckets arrive on upstream response headers.
	streamCacheFiveMinute, streamCacheOneHour, streamCacheBucketsOK := ParseMSHCacheWriteBuckets(resp.Header)
	if isPreOutputFailoverDisabled(ctx) && !isCompactFallbackPossible(ctx) {
		TriggerRequestBodyRelease(ctx, c, account)
	}
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil {
		maxLineSize = streamengine.ResolveMaxLineSize(s.cfg.Gateway.MaxLineSize, defaultMaxLineSize)
	}
	ttft := streamengine.NewTTFTTracker(startTime)
	ttftMode := s.openAITTFTMode(ctx)
	firstOutputProgressObserved := false
	bufferedWriter := getSSEBufWriter4K(w)
	defer putSSEBufWriter4K(bufferedWriter)
	var firstOutputStage *openAIFirstOutputStage
	if stageFirstOutput {
		firstOutputStage = newDefaultOpenAIFirstOutputStage()
		defer func() {
			if err := firstOutputStage.Close(); err != nil {
				logger.LegacyPrintf("service.openai_gateway", "OpenAI first-output staging cleanup failed: account=%d model=%s error=%v", streamAccountID, originalModel, err)
			}
		}()
	}
	writePendingString := func(value string) (int, error) {
		if firstOutputStage != nil && !firstOutputStage.closed {
			return firstOutputStage.WriteString(value)
		}
		return bufferedWriter.WriteString(value)
	}
	writePendingBytes := func(value []byte) (int, error) {
		if firstOutputStage != nil && !firstOutputStage.closed {
			return firstOutputStage.Write(value)
		}
		return bufferedWriter.Write(value)
	}
	pendingBytes := func() int64 {
		if firstOutputStage != nil && !firstOutputStage.closed {
			return firstOutputStage.Buffered()
		}
		return int64(bufferedWriter.Buffered())
	}
	commitBuffered := func() error {
		if firstOutputStage != nil && !firstOutputStage.closed {
			return firstOutputStage.CommitTo(w)
		}
		return bufferedWriter.Flush()
	}
	flushBuffered := func() error {
		if err := commitBuffered(); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	usage := &OpenAIUsage{}
	imageCounter := newOpenAIImageOutputCounter()
	responseID := ""
	// 流式预扣补扣：仅当请求持有带 tracker 的活动预扣 guard 时非空；逐帧仅整数
	// 累加，跨输出窗口时才原子补扣一次，补扣失败中止上游流。
	streamBalanceGuardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(ctx, c)
	var firstOutputScanGuard atomic.Bool
	firstOutputScanGuard.Store(stageFirstOutput)
	scanner := bufio.NewScanner(resp.Body)
	scanBuf := getSSEScannerBuf64K()
	attachSSEScannerBufferCapped(scanner, scanBuf[:], maxLineSize, sseScannerTokenMaxOpenAI)
	splitLines := bufio.SplitFunc(bufio.ScanLines)
	if stageFirstOutput {
		splitLines = openAIFirstOutputDynamicScanLines(&firstOutputScanGuard)
		scanner.Split(splitLines)
	}
	observeOpenAIStreamSilence(scanner, resp.Body, splitLines)
	documentScanner := newOpenAISSEJSONDocumentScanner(scanner)

	cfgIntervalSec := 0
	cfgKeepaliveSec := 0
	if s.cfg != nil {
		cfgIntervalSec = s.cfg.Gateway.StreamDataIntervalTimeout
		cfgKeepaliveSec = s.cfg.Gateway.StreamKeepaliveInterval
	}
	streamInterval := streamengine.ResolveDataIntervalTimeout(cfgIntervalSec, persistentStream)
	// Grok: always enforce an upstream-read idle so hung SSE bodies fail over
	// instead of holding the OAuth slot until the client cancels. Prefer the
	// global gateway setting when set; otherwise apply a Grok-only default.
	if account != nil && account.Platform == PlatformGrok {
		streamInterval = resolveGrokStreamIdleTimeout(cfgIntervalSec)
	}
	streamInterval = applyDeepSeekStreamIntervalOverride(account, resp.Body, streamInterval)
	// 仅监控上游数据间隔超时，不被下游写入阻塞影响
	watchdog := streamengine.NewIntervalTimer(streamInterval)
	defer watchdog.Stop()

	keepaliveInterval := streamengine.ResolveKeepaliveInterval(cfgKeepaliveSec)
	// 下游 keepalive 仅用于防止代理空闲断开
	keepalive := streamengine.NewKeepaliveTicker(keepaliveInterval)
	defer keepalive.Stop()

	var firstOutputTimer *time.Timer
	var firstOutputCh <-chan time.Time
	if firstOutputTimeout > 0 {
		remaining := time.Until(startTime.Add(firstOutputTimeout))
		if remaining <= 0 {
			remaining = time.Nanosecond
		}
		firstOutputTimer = time.NewTimer(remaining)
		firstOutputCh = firstOutputTimer.C
		defer firstOutputTimer.Stop()
	}
	stopFirstOutputTimer := func() {
		if firstOutputTimer == nil {
			return
		}
		if !firstOutputTimer.Stop() {
			select {
			case <-firstOutputTimer.C:
			default:
			}
		}
		firstOutputTimer = nil
		firstOutputCh = nil
	}
	// Track downstream writes separately from upstream reads: pre-output failover
	// can buffer response.created / response.in_progress, so keepalive must be
	// based on downstream idle time.
	lastDownstreamWriteAt := time.Now()

	// 仅发送一次错误事件，避免多次写入导致协议混乱。
	// 注意：OpenAI `/v1/responses` streaming 事件必须符合 OpenAI Responses schema；
	// 否则下游 SDK（例如 OpenCode）会因为类型校验失败而报错。
	errorEventSent := false
	sawTerminalEvent := false
	sawFailedEvent := false
	failedRequestScoped := false
	sawBareError := false
	sawResponseFailed := false
	terminalEventType := ""
	responsesSemanticOutputSeen := false
	capacityFailoverSuppressedLogged := false
	failedMessage := ""
	clientOutputStarted := false
	// API-key providers can return the same bare Responses errors as OAuth.
	codexFailureTerminal := account != nil && account.IsOpenAICompatible() && account.Platform != PlatformGrok
	upstreamRequestID := strings.TrimSpace(resp.Header.Get("x-request-id"))
	var streamEarlyErr error
	terminalFailurePending := false
	nonBillableUpstreamError := false
	evictStickySession := false
	failureDelivered := false
	suppressCurrentEvent := false
	var bareErrorPayload []byte
	bareErrorAccountSideEffectsPending := false
	pendingSSEEventType := ""
	eventInProgress := false
	eventStartsClientOutput := false
	eventStartsTTFTOutput := false
	eventShouldFlush := false

	// Direct requesttiming / StreamOutcomeReporter wiring so RequestTiming can
	// skip redundant per-byte OutcomeObserver re-parsing while keeping identical
	// TTFT, first_output_flush, Terminal, and TerminalFlushed telemetry.
	timingCtx := ctx
	if c != nil && c.Request != nil && requesttiming.From(c.Request.Context()) != nil {
		timingCtx = c.Request.Context()
	}
	timingCtx = requesttiming.ResponseContext(timingCtx, resp)
	outcomeReporter := streamOutcomeReporterFromContext(c)
	directOutcomeEnabled := outcomeReporter != nil && outcomeReporter.EnableDirectStreamOutcome()
	directSemanticReported := false
	directVisibleReported := false
	directTextReported := false
	directExpectsTerminal := false
	directSawCompleted := false
	directSawFailed := false
	directTerminalReported := false
	stagedHasTextDelta := false
	stagedExpectsTerminal := false
	stagedSawCompleted := false
	stagedSawFailed := false
	eventHasTextDelta := false
	eventExpectsTerminal := false
	eventSawCompleted := false
	eventSawFailed := false
	resolveDirectTerminal := func() string {
		switch {
		case directSawFailed:
			return "failed"
		case directSawCompleted:
			return "completed"
		case directExpectsTerminal:
			return "incomplete"
		default:
			return ""
		}
	}
	commitDirectEventOutcome := func(hasText, expectsTerm, sawComp, sawFail bool) {
		if expectsTerm {
			directExpectsTerminal = true
		}
		if sawComp {
			directSawCompleted = true
		}
		if sawFail {
			directSawFailed = true
		}
		if hasText && !directTextReported && directOutcomeEnabled {
			outcomeReporter.MarkStreamTextDelta()
			directTextReported = true
		}
	}
	reportDirectTerminalOnce := func() {
		if directTerminalReported {
			return
		}
		terminal := resolveDirectTerminal()
		if terminal == "" {
			return
		}
		directTerminalReported = true
		requesttiming.Output(timingCtx, false, false, terminal)
		if directOutcomeEnabled {
			outcomeReporter.ReportStreamTerminal(terminal)
		}
	}
	disableDirectOutcome := func() {
		if !directOutcomeEnabled {
			return
		}
		outcomeReporter.DisableDirectStreamOutcome()
		directOutcomeEnabled = false
	}
	defer func() {
		if !directOutcomeEnabled {
			return
		}
		if directSawFailed || directSawCompleted || directExpectsTerminal {
			reportDirectTerminalOnce()
			return
		}
		if !clientOutputStarted && !failureDelivered {
			outcomeReporter.DisableDirectStreamOutcome()
		}
	}()

	handlePendingWriteError := func(err error) {
		if errors.Is(err, errOpenAIFirstOutputClientWrite) {
			onClientDisconnect()
			return
		}
		if firstOutputStage != nil && !firstOutputStage.closed {
			message := "OpenAI first-output staging failed"
			if errors.Is(err, errOpenAIFirstOutputStageLimit) {
				message = "OpenAI first-output staging limit exceeded"
			}
			logger.LegacyPrintf("service.openai_gateway", "%s: account=%d model=%s error=%v", message, streamAccountID, originalModel, err)
			failoverErr := s.newOpenAIStreamFailoverErrorWithModel(c, account, false, upstreamRequestID, nil, message, mappedModel)
			failoverErr.SafeToFailoverAfterWrite = true
			streamEarlyErr = failoverErr
			_ = resp.Body.Close()
			return
		}
		onClientDisconnect()
	}
	completeGuardedEvent := func(queueDrained bool) {
		completedProgressEvent := eventStartsClientOutput
		completedTTFTEvent := eventStartsTTFTOutput
		completedHasTextDelta := eventHasTextDelta
		completedExpectsTerminal := eventExpectsTerminal
		completedSawCompleted := eventSawCompleted
		completedSawFailed := eventSawFailed
		shouldFlush := eventShouldFlush || (queueDrained && (clientOutputStarted || completedProgressEvent)) || (!clientOutputStarted && completedProgressEvent)
		eventInProgress = false
		// Measure the complete upstream event before downstream backpressure.
		if completedTTFTEvent {
			ttft.Mark()
		}
		if !clientDisconnected {
			if completedProgressEvent {
				applyAttemptResponseHeaders()
			}
			if shouldFlush {
				if err := commitBuffered(); err != nil {
					handlePendingWriteError(err)
				} else {
					commitDirectEventOutcome(
						stagedHasTextDelta || completedHasTextDelta,
						stagedExpectsTerminal || completedExpectsTerminal,
						stagedSawCompleted || completedSawCompleted,
						stagedSawFailed || completedSawFailed,
					)
					stagedHasTextDelta = false
					stagedExpectsTerminal = false
					stagedSawCompleted = false
					stagedSawFailed = false
					if !clientOutputStarted {
						TriggerRequestBodyRelease(ctx, c, account)
					}
					flusher.Flush()
					clientOutputStarted = true
					lastDownstreamWriteAt = time.Now()
				}
			} else {
				stagedHasTextDelta = stagedHasTextDelta || completedHasTextDelta
				stagedExpectsTerminal = stagedExpectsTerminal || completedExpectsTerminal
				stagedSawCompleted = stagedSawCompleted || completedSawCompleted
				stagedSawFailed = stagedSawFailed || completedSawFailed
			}
		}
		if completedProgressEvent && !firstOutputProgressObserved {
			firstOutputScanGuard.Store(false)
			firstOutputProgressObserved = true
			stopFirstOutputTimer()
		}
		eventStartsClientOutput = false
		eventStartsTTFTOutput = false
		eventShouldFlush = false
		eventHasTextDelta = false
		eventExpectsTerminal = false
		eventSawCompleted = false
		eventSawFailed = false
	}
	terminateOpenEvent := func() {
		if !eventInProgress || clientDisconnected {
			return
		}
		if _, err := writePendingString("\n"); err != nil {
			handlePendingWriteError(err)
			return
		}
		if stageFirstOutput {
			completeGuardedEvent(true)
		} else {
			stagedHasTextDelta = stagedHasTextDelta || eventHasTextDelta
			stagedExpectsTerminal = stagedExpectsTerminal || eventExpectsTerminal
			stagedSawCompleted = stagedSawCompleted || eventSawCompleted
			stagedSawFailed = stagedSawFailed || eventSawFailed
			eventHasTextDelta = false
			eventExpectsTerminal = false
			eventSawCompleted = false
			eventSawFailed = false
			eventInProgress = false
		}
	}
	emitErrorEvent := func(reason, message string, named, upstreamErrRecorded bool) {
		if errorEventSent || clientDisconnected || failureDelivered {
			return
		}
		s.markOpenAIStreamFinalFailure(c, account, false, upstreamRequestID, upstreamErrRecorded)
		errorEventSent = true
		terminateOpenEvent()
		if clientDisconnected {
			return
		}
		if err := commitBuffered(); err != nil {
			onClientDisconnect()
			return
		}
		if stagedHasTextDelta || stagedExpectsTerminal || stagedSawCompleted || stagedSawFailed {
			commitDirectEventOutcome(stagedHasTextDelta, stagedExpectsTerminal, stagedSawCompleted, stagedSawFailed)
			stagedHasTextDelta = false
			stagedExpectsTerminal = false
			stagedSawCompleted = false
			stagedSawFailed = false
		}
		frame := streamengine.FormatOpenAIErrorSSE(reason, message, named)
		if _, err := writePendingString(frame); err != nil {
			onClientDisconnect()
			return
		}
		if err := commitBuffered(); err != nil {
			onClientDisconnect()
			return
		}
		if named {
			MarkResponseCommitted(c)
		}
		commitDirectEventOutcome(false, true, false, true)
		if !clientOutputStarted {
			TriggerRequestBodyRelease(ctx, c, account)
		}
		flusher.Flush()
		clientOutputStarted = true
		lastDownstreamWriteAt = time.Now()
	}
	sendErrorEvent := func(reason string) {
		emitErrorEvent(reason, reason, false, false)
	}

	needModelReplace := originalModel != mappedModel
	mappedModelBytes := []byte(mappedModel)
	grokMapping, hasGrokMapping := grokResponsesClientToolMapping(c)
	nsNames := openAIResponsesNamespaceNames(c)
	redactUpstreamErrors := ContextShouldRedactUpstreamErrors(c)
	isNativeSearchBilled := openAINativeSearchBillingApplies(account)
	var deepSeekPass deepSeekPassthrough
	rewriteDeepSeek := account != nil && account.Platform == PlatformDeepseek && s.deepSeekResponseCompatEnabled()
	streamOutputAccumulator := apicompat.NewBufferedResponseAccumulator()
	var streamOutputMeter apicompat.ResponsesOutputMeter
	streamDoneItems := newResponsesStreamOutputItems()
	var streamImageOutputs []json.RawMessage
	var streamSeenImages map[string]struct{}
	searchCounter := 0
	// Dedup search tool calls across SSE events (item.done + response.completed
	// both list the same call_id — counting both would ~2× the surcharge).
	// 所有平台都要数：内置检索工具（web_search / web_search_preview 等）不是
	// Grok 独有的计费项，按次计费对 OpenAI / DeepSeek / Anthropic 兼容通道同样成立
	// （issue #491：此前只在 Grok 平台计数，其余通道次数被直接丢弃）。
	var streamSearchSeen map[string]struct{}
	searchSkipFunctionTools := openAINativeSearchSkipFunctionTools(c)
	terminalSnapshotOutputTokens := 0
	invalidDelta := false
	observedVideoReadToolCall := false
	resultWithUsage := func() *openaiStreamingResult {
		applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
		nonBillable := nonBillableUpstreamError || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
		balanceAborted := isBalanceHoldTopUpError(streamEarlyErr)
		incompleteStream := ((!sawTerminalEvent && !nonBillable) || balanceAborted) && (resp == nil || resp.StatusCode < http.StatusBadRequest)
		incompleteOutputTokens := 0
		if incompleteStream {
			// No terminal frame means no real usage can arrive. Keep a lower-bound
			// estimate of what the upstream already produced so it is not free.
			incompleteOutputTokens = max(streamOutputMeter.Tokens(), estimateIncompleteStreamOutputTokens(streamOutputAccumulator))
		} else if !nonBillable && !invalidDelta && usage != nil && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			// Upstream reached a terminal frame (e.g. response.incomplete or
			// response.completed with inline output snapshot) with output_tokens=0
			// despite delivering real non-whitespace output.
			deliveredOut := max(streamOutputMeter.Tokens(), max(estimateIncompleteStreamOutputTokens(streamOutputAccumulator), terminalSnapshotOutputTokens))
			if deliveredOut > 0 {
				modelMax := resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel)
				clamped, _ := clampIncompleteOutputTokens(deliveredOut, resolveIncompleteOutputTokenCap(0, modelMax))
				if clamped > 0 {
					usage.OutputTokens = clamped
				}
			}
		}
		return &openaiStreamingResult{
			usage:                     usage,
			firstTokenMs:              ttft.MillisecondsPtr(),
			responseID:                responseID,
			imageCount:                imageCounter.Count(),
			imageOutputSizes:          imageCounter.Sizes(),
			searchCount:               searchCounter,
			nonBillableUpstreamError:  nonBillable,
			evictStickySession:        evictStickySession,
			clientDisconnect:          clientDisconnected,
			incompleteStream:          incompleteStream,
			incompleteOutputTokens:    incompleteOutputTokens,
			hasFinalOutput:            sawTerminalEvent && terminalEventType != "error" && usage.OutputTokens > 0,
			observedVideoReadToolCall: observedVideoReadToolCall,
		}
	}
	flushPending := func(disconnectMessage string) {
		if clientDisconnected || pendingBytes() == 0 {
			return
		}
		if err := commitBuffered(); err != nil {
			onClientDisconnect()
			logger.LegacyPrintf("service.openai_gateway", "%s", disconnectMessage)
			return
		}
		commitDirectEventOutcome(
			stagedHasTextDelta || eventHasTextDelta,
			stagedExpectsTerminal || eventExpectsTerminal,
			stagedSawCompleted || eventSawCompleted,
			stagedSawFailed || eventSawFailed,
		)
		stagedHasTextDelta = false
		stagedExpectsTerminal = false
		stagedSawCompleted = false
		stagedSawFailed = false
		eventHasTextDelta = false
		eventExpectsTerminal = false
		eventSawCompleted = false
		eventSawFailed = false
		if !clientOutputStarted {
			TriggerRequestBodyRelease(ctx, c, account)
		}
		flusher.Flush()
		clientOutputStarted = true
		lastDownstreamWriteAt = time.Now()
	}
	finalizeStream := func() (*openaiStreamingResult, error) {
		observeClientCancellation()
		if invalidDelta {
			return resultWithUsage(), errInvalidResponsesDelta
		}
		if codexFailureTerminal && sawBareError && !sawResponseFailed {
			// The synthesized failure is a separate SSE event, even at EOF.
			terminateOpenEvent()
		}
		if !sawTerminalEvent && !clientDisconnected && eventInProgress &&
			(openAIStreamClientOutputStarted(c, clientOutputStarted) || eventShouldFlush || (stageFirstOutput && eventStartsClientOutput)) {
			// Close an unfinished SSE event before returning a missing-terminal error so any
			// downstream fallback error frame starts on a clean SSE event boundary.
			terminateOpenEvent()
		}
		if stageFirstOutput && eventInProgress {
			// EOF dispatches the final SSE event even without a trailing blank line.
			completeGuardedEvent(true)
		}
		if codexFailureTerminal && sawBareError && !sawResponseFailed {
			if hit, _, _ := detectOpenAICyberPolicy(bareErrorPayload); !hit {
				s.recordOpenAIStreamUpstreamError(c, account, false, upstreamRequestID, "stream_failed", bareErrorPayload, failedMessage)
			}
		}
		if codexFailureTerminal && sawBareError && !sawResponseFailed && bareErrorAccountSideEffectsPending {
			s.handleOpenAIStreamTerminalAccountSideEffects(c, account, bareErrorPayload, failedMessage, resp.Header, mappedModel)
			bareErrorAccountSideEffectsPending = false
		}
		if codexFailureTerminal && sawBareError && !sawResponseFailed && !clientDisconnected {
			if IsUpstreamFinancialError(0, bareErrorPayload) {
				disableDirectOutcome()
			}
			if WriteUpstreamFinancialError(c, 0, bareErrorPayload) {
				failureDelivered = true
				return resultWithUsage(), fmt.Errorf("upstream response failed: %s", failedMessage)
			}
			applyAttemptResponseHeaders()
			// 裸 error 被抑制后由本函数合成 response.failed：合成帧同样代表客户端最终看到
			// 的错误，命中规则时用自定义文案，但 code/type 仍取上游原值。ops 记录与账号
			// 状态副作用已在上方用原始 payload 完成。cyber policy 帧与写路径保持一致，
			// 不套用管理员文案。
			failedSource := bareErrorPayload
			synthFallback := failedMessage
			if account != nil {
				if hit, _, _ := detectOpenAICyberPolicy(bareErrorPayload); !hit {
					if message, ok := openAIStreamFailedErrorPassthroughMessage(c, account.Platform, bareErrorPayload, "error"); ok {
						synthFallback = message
						if rewritten, changed := rewriteOpenAIStreamFailedErrorMessage(bareErrorPayload, message); changed {
							failedSource = rewritten
						}
					}
				}
			}
			if _, err := writePendingString(buildOpenAIResponseFailedSSEForContext(c, responseID, originalModel, failedSource, synthFallback)); err != nil {
				handlePendingWriteError(err)
			} else {
				stagedSawFailed = true
				stagedExpectsTerminal = true
				failureDelivered = true
			}
		}
		if sawTerminalEvent && !sawFailedEvent {
			s.clearOpenAIProxyStreamDisconnect(account)
		}
		if !clientDisconnected && !sawTerminalEvent && !openAIStreamClientOutputStarted(c, clientOutputStarted) && !eventShouldFlush {
			return resultWithUsage(), markOpenAIStreamEndedWithoutTerminal(s.newOpenAIStreamFailoverErrorWithModel(
				c,
				account,
				false,
				upstreamRequestID,
				nil,
				"OpenAI stream ended before a terminal event",
				mappedModel,
			))
		}
		flushPending("Client disconnected during final flush, returning collected usage")
		if !sawTerminalEvent {
			if openAIStreamClientOutputStarted(c, clientOutputStarted) && !clientDisconnected {
				s.markOpenAIStreamFinalFailure(c, account, false, upstreamRequestID, false)
				s.recordOpenAIProxyStreamDisconnect(account, errors.New("stream ended before terminal event"), upstreamRequestID)
			}
			missingTerminalErr := fmt.Errorf("stream usage incomplete: missing terminal event")
			if clientDisconnected {
				return resultWithUsage(), markClientStreamDisconnectedError(missingTerminalErr)
			}
			return resultWithUsage(), missingTerminalErr
		}
		if sawFailedEvent {
			if failedRequestScoped {
				MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
			} else {
				s.markOpenAIStreamFinalFailure(c, account, false, upstreamRequestID, true)
			}
			return resultWithUsage(), fmt.Errorf("upstream response failed: %s", failedMessage)
		}
		logOpenAISuccessMissingUsage(ctx, c, account, resp, usage, terminalEventType, clientDisconnected)
		return resultWithUsage(), nil
	}
	handleScanErr := func(scanErr error) (*openaiStreamingResult, error, bool) {
		observeClientCancellation()
		if scanErr == nil {
			return nil, nil, false
		}
		if clientDisconnected {
			if sawTerminalEvent {
				result, err := finalizeStream()
				return result, err, true
			}
			disconnectErr := fmt.Errorf("stream usage incomplete after disconnect: %w", scanErr)
			if isClientCloseInducedReadError(scanErr) {
				return resultWithUsage(), markClientStreamDisconnectedError(disconnectErr), true
			}
			return resultWithUsage(), disconnectErr, true
		}
		if errors.Is(scanErr, errOpenAIFirstOutputScannerLimit) && !firstOutputProgressObserved {
			logger.LegacyPrintf("service.openai_gateway", "SSE token exceeded guarded first-output limit: account=%d limit=%d error=%v", streamAccountID, openAIFirstOutputStageMaxBytes+openAIFirstOutputScannerFramingAllowance, scanErr)
			failoverErr := s.newOpenAIStreamFailoverErrorWithModel(
				c, account, false, upstreamRequestID, nil,
				"OpenAI SSE line exceeds guarded first-output limit",
				mappedModel,
			)
			failoverErr.SafeToFailoverAfterWrite = true
			return resultWithUsage(), failoverErr, true
		}
		if errors.Is(scanErr, bufio.ErrTooLong) && stageFirstOutput && !firstOutputProgressObserved {
			logger.LegacyPrintf("service.openai_gateway", "SSE line too long before first output: account=%d max_size=%d error=%v", streamAccountID, maxLineSize, scanErr)
			failoverErr := s.newOpenAIStreamFailoverErrorWithModel(
				c, account, false, upstreamRequestID, nil,
				"OpenAI SSE line exceeds guarded first-output limit",
				mappedModel,
			)
			failoverErr.SafeToFailoverAfterWrite = true
			return resultWithUsage(), failoverErr, true
		}
		if sawTerminalEvent {
			if errors.Is(scanErr, errOpenAIUpstreamWaitLimit) {
				// A parsed terminal needs its blank line before the held body closes.
				terminateOpenEvent()
			}
			if !sawFailedEvent {
				s.clearOpenAIProxyStreamDisconnect(account)
				logger.LegacyPrintf("service.openai_gateway", "Upstream scan ended after terminal event: %v", scanErr)
			}
			result, err := finalizeStream()
			return result, err, true
		}
		if errors.Is(scanErr, errOpenAISSEPanic) {
			terminateOpenEvent()
			return resultWithUsage(), errOpenAISSEPanic, true
		}
		if errors.Is(scanErr, errOpenAIUpstreamWaitLimit) {
			nonBillableUpstreamError = true
			terminateOpenEvent()
			flushPending("Client disconnected during silence-limit flush")
			if !clientDisconnected {
				writeOpenAIStreamSilenceError(c, true)
				directSawFailed = true
				directExpectsTerminal = true
			}
			return resultWithUsage(), openAIStreamSilenceError(scanErr), true
		}
		// 客户端断开/取消请求时，上游读取往往会返回 context canceled。
		// /v1/responses 的 SSE 事件必须符合 OpenAI 协议；这里不注入自定义 error event，避免下游 SDK 解析失败。
		// 但若客户端仍在线且尚未向客户端写出任何输出，上游自身的 Canceled / DeadlineExceeded 应交由下方走 failover 换号。
		clientGone := isClientStreamDisconnect(ctx, c, clientDisconnected, false)
		if (errors.Is(scanErr, context.Canceled) || errors.Is(scanErr, context.DeadlineExceeded)) &&
			(clientGone || openAIStreamClientOutputStarted(c, clientOutputStarted) || eventShouldFlush) {
			if !clientGone {
				s.markOpenAIStreamFinalFailure(c, account, false, upstreamRequestID, false)
				scanErr = normalizeNonClientCancelError(scanErr)
			}
			if eventShouldFlush {
				flushPending("Client disconnected during canceled stream flush, returning collected usage")
			}
			return resultWithUsage(), fmt.Errorf("stream usage incomplete: %w", scanErr), true
		}
		if errors.Is(scanErr, bufio.ErrTooLong) {
			logger.LegacyPrintf("service.openai_gateway", "SSE line too long: account=%d max_size=%d error=%v", streamAccountID, maxLineSize, scanErr)
			sendErrorEvent("response_too_large")
			return resultWithUsage(), scanErr, true
		}
		if clientGone {
			return resultWithUsage(), fmt.Errorf("stream usage incomplete after disconnect: %w", scanErr), true
		}
		if !openAIStreamClientOutputStarted(c, clientOutputStarted) && !eventShouldFlush {
			s.observeOpenAIUpstreamStreamReadError(ctx, account, scanErr, clientGone)
			msg := "OpenAI stream disconnected before completion"
			if errText := strings.TrimSpace(scanErr.Error()); errText != "" {
				msg += ": " + errText
			}
			failoverErr := s.newOpenAIStreamFailoverErrorWithModel(c, account, false, upstreamRequestID, nil, msg, mappedModel)
			if !errors.Is(scanErr, context.Canceled) && !errors.Is(scanErr, ErrUpstreamContextCanceled) {
				failoverErr = markOpenAIStreamEndedWithoutTerminal(failoverErr)
			}
			return resultWithUsage(), failoverErr, true
		}
		s.observeOpenAIUpstreamStreamReadError(ctx, account, scanErr, clientGone)
		s.recordOpenAIProxyStreamDisconnect(account, scanErr, upstreamRequestID)
		recorded := false
		if !failureDelivered {
			recorded = s.recordOpenAIStreamReadErrorAfterOutput(c, account, false, upstreamRequestID, scanErr)
		}
		emitErrorEvent("stream_read_error", "stream_read_error", false, recorded)
		return resultWithUsage(), fmt.Errorf("stream read error: %w", scanErr), true
	}
	processSSELine := func(line []byte, queueDrained bool) {
		if streamEarlyErr != nil {
			return
		}
		if eventTypeBytes, ok := extractOpenAISSEEventLineBytes(line); ok {
			eventType := canonicalOpenAISSEEventTypeBytes(eventTypeBytes)
			pendingSSEEventType = eventType
			suppressCurrentEvent = codexFailureTerminal && (eventType == "error" || (sawBareError && !sawResponseFailed && eventType != "response.failed" && eventType != "response.completed" && eventType != "response.done"))
		}
		// Extract data from SSE line (supports both "data: " and "data:" formats)
		if dataBytes, ok := extractOpenAISSEDataLineBytes(line); ok {
			frame := parseOpenAISSEDataFrame(dataBytes, pendingSSEEventType)
			// Reuse the parsed envelope; untyped error frames are provider failures too.
			if frame.eventType == "" && openAIExplicitUpstreamError(frame.root, "") {
				frame.eventType = "error"
			}
			nativeReasoning.ObserveFrame(frame)
			eventType := frame.eventType
			successAfterError := openAIResponsesSuccessTerminal(frame.root, eventType)
			switch eventType {
			case "error", "response.failed", "response.completed", "response.done":
				observeDeepSeekHostedUpstreamEvent(ctx, eventType)
			}
			if sawResponseFailed && (eventType == "response.failed" || eventType == "error") {
				if frame.mayContainUsage() {
					s.parseSSEUsageBytesWithType(dataBytes, eventType, usage)
					applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
				}
				return
			}
			if codexFailureTerminal && sawBareError && !sawResponseFailed && successAfterError {
				// A later successful terminal is authoritative over a pending bare
				// error. Keep its usage and terminal visible to the client.
				sawBareError = false
				sawFailedEvent = false
				failedRequestScoped = false
				terminalFailurePending = false
				suppressCurrentEvent = false
				bareErrorPayload = nil
				bareErrorAccountSideEffectsPending = false
				nonBillableUpstreamError = false
				failedMessage = ""
			}
			if codexFailureTerminal && sawBareError && !sawResponseFailed && eventType != "response.failed" {
				// Keep actual answer deltas; only the error and empty success are held.
				suppressCurrentEvent = eventType == "error" || eventType == "response.completed" || eventType == "response.done" || frame.isDone()
			}
			observer.ObserveOpenAIFrame(frame)
			// 初始上游 data 的 type 只解析一次：原始值保持终止事件的精确匹配，规范化值供后续分支复用。
			if openAIStreamEventIsTerminalWithType(jsonView(dataBytes), eventType) {
				sawTerminalEvent = true
				terminalEventType = eventType
				if frame.isDone() {
					terminalEventType = "[DONE]"
				}
				if eventType == "response.incomplete" && isResponsesContentFilterIncompleteJSON(frame.root.Get("response")) && usage != nil {
					usage.Refusal = true
				}
				if eventType == "response.incomplete" && isResponsesAgentTaskUnavailableIncompleteJSON(frame.root.Get("response")) &&
					(usage == nil || (usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0)) {
					nonBillableUpstreamError = true
					evictStickySession = true
					s.RecordOpenAISIWCAgentTaskUnavailable(ctx, account)
				}
				if !nonBillableUpstreamError && (eventType == "response.completed" || eventType == "response.done" || eventType == "response.incomplete") {
					if snapOut := estimateOpenAIResponsesNonStreamOutputTokens(dataBytes); snapOut > terminalSnapshotOutputTokens {
						terminalSnapshotOutputTokens = snapOut
					}
				}
			}
			if responseID == "" {
				responseID = strings.Clone(extractOpenAIResponseIDFromSSEFrame(frame))
			}
			if eventType == "response.failed" || eventType == "error" {
				// Detach rare terminal error payloads from the pooled scanner ring once so
				// failover errors, ops context marks, and account side-effects never alias it.
				dataBytes = append([]byte(nil), dataBytes...)
			}
			if refusalErr := grokModerationRefusalProtocolError(account, dataBytes); refusalErr != nil &&
				(eventType == "response.failed" || eventType == "error") {
				// An HTTP 200 stream can carry an authoritative 403. Preserve its
				// refusal frame and the handler's fixed-price settlement signal;
				// generic terminal sanitization/failover must not replace either.
				if frame.mayContainUsage() {
					s.parseSSEUsageBytesWithType(dataBytes, eventType, usage)
					applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
				}
				s.recordOpenAIStreamUpstreamError(c, account, false, upstreamRequestID, "stream_failed", dataBytes, extractOpenAISSEErrorMessage(dataBytes))
				s.markOpenAIStreamFinalFailure(c, account, false, upstreamRequestID, true)
				if !clientDisconnected {
					applyAttemptResponseHeaders()
					if _, err := writePendingBytes(line); err != nil {
						handlePendingWriteError(err)
					} else if _, err := writePendingString("\n\n"); err != nil {
						handlePendingWriteError(err)
					} else if err := flushBuffered(); err != nil {
						handlePendingWriteError(err)
					} else {
						directSawFailed = true
						directExpectsTerminal = true
					}
				}
				streamEarlyErr = refusalErr
				return
			}
			forceFlushFailedEvent := false
			if !capacityFailoverSuppressedLogged && account != nil && account.Platform == PlatformOpenAI &&
				(eventType == "error" || eventType == "response.failed") &&
				openAIStreamClientOutputStarted(c, clientOutputStarted) &&
				isOpenAIUpstreamCapacityShedEvent(dataBytes) {
				logOpenAICapacityFailoverSuppressed(ctx, account, "native_sse", upstreamRequestID, eventType)
				capacityFailoverSuppressedLogged = true
			}
			if eventType == "response.incomplete" || IsOpenAIRefusalStreamEvent(eventType, dataBytes) {
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, dataBytes, upstreamRequestID)
			}
			cyberHit := false
			if eventType == "response.failed" || eventType == "error" {
				// Financial bare-error preludes must resolve to one Responses terminal.
				if IsUpstreamFinancialError(0, dataBytes) {
					codexFailureTerminal = true
				}
				if codexFailureTerminal && eventType == "error" {
					sawBareError = true
					bareErrorPayload = append(bareErrorPayload[:0], dataBytes...)
					suppressCurrentEvent = true
				} else if codexFailureTerminal && eventType == "response.failed" {
					sawResponseFailed = true
				}
				failedMessage = extractOpenAISSEErrorMessage(dataBytes)
				if failedMessage == "" {
					failedMessage = "Upstream response failed"
				}
				// response.failed 自带上游已消耗的 usage（input token 通常已扣）；必须先解析
				// 再打 cyber 标记，否则 mark 记到的是解析前的 0，导致流式 cyber 按 0 token 计费
				// 而漏记真实用量。对齐 WS V2 / Chat 流式路径（均先解析 usage 再 Mark）。
				if frame.mayContainUsage() {
					s.parseSSEUsageBytesWithType(dataBytes, eventType, usage)
					applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
				}
				if hit, code, msg := detectOpenAICyberPolicy(dataBytes); hit {
					cyberHit = true
					MarkOpsCyberPolicy(c, CyberPolicyMark{
						Code:           code,
						Message:        msg,
						Body:           truncateString(string(dataBytes), 4096),
						UpstreamStatus: http.StatusOK,
						UpstreamInTok:  usage.InputTokens,
						UpstreamOutTok: usage.OutputTokens,
					})
				}
				outputStarted := openAIStreamClientOutputStarted(c, clientOutputStarted)
				if !cyberHit {
					nonBillableUpstreamError = true
				}
				if !clientDisconnected && !outputStarted && !cyberHit {
					if compactErr := newOpenAICompactFallbackSignal(c, dataBytes, failedMessage); compactErr != nil {
						sawFailedEvent = true
						streamEarlyErr = compactErr
						return
					}
				}
				if outputStarted && !cyberHit {
					if codexFailureTerminal && eventType == "error" {
						// OpenAI commonly follows a bare error with response.failed.
						// Defer account health updates so the pair is applied once.
						bareErrorAccountSideEffectsPending = true
					} else {
						s.handleOpenAIStreamTerminalAccountSideEffects(c, account, dataBytes, failedMessage, resp.Header, mappedModel)
						bareErrorAccountSideEffectsPending = false
					}
				}
				safeguardHit := !cyberHit && isClaudeSafeguardForAccount(account, http.StatusOK, dataBytes, originalModel, mappedModel)
				if !clientDisconnected && !outputStarted {
					shouldFailover := false
					if !cyberHit && !safeguardHit {
						if eventType == "error" {
							shouldFailover = openAIStreamErrorEventShouldFailoverForContext(ctx, dataBytes, failedMessage)
						} else {
							shouldFailover = openAIStreamFailedEventShouldFailoverForContext(ctx, dataBytes, failedMessage)
						}
					}
					if shouldFailover {
						sawFailedEvent = true
						streamEarlyErr = s.newOpenAIStreamFailoverErrorWithModel(c, account, false, upstreamRequestID, dataBytes, failedMessage, mappedModel, resp.Header)
						return
					}
					if eventType == "response.failed" && IsUpstreamFinancialError(0, dataBytes) {
						s.recordOpenAIStreamUpstreamError(c, account, false, upstreamRequestID, "stream_failed", dataBytes, failedMessage)
						disableDirectOutcome()
						WriteUpstreamFinancialError(c, 0, dataBytes)
						failureDelivered = true
						streamEarlyErr = fmt.Errorf("upstream response failed: %s", failedMessage)
						return
					}
				}
				if !cyberHit {
					if !MarkClaudeSafeguardErrorForAccount(c, account, http.StatusOK, dataBytes, nil, originalModel, mappedModel) {
						MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, dataBytes, upstreamRequestID)
					}
				}
				if !clientDisconnected && !outputStarted && !cyberHit && !sawBareError {
					if status, errType, errMsg, matched := applyOpenAIStreamFailedErrorPassthroughRule(c, account.Platform, dataBytes, failedMessage); matched {
						sawFailedEvent = true
						// 命中透传规则也要记录 ops 上游错误事件（对齐 CC/Messages 与
						// antigravity 先例），否则透传命中的 failed 在监控中不可见。
						s.recordOpenAIStreamUpstreamError(c, account, false, upstreamRequestID, "http_error", dataBytes, failedMessage)
						disableDirectOutcome()
						MarkResponseCommitted(c)
						c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
						c.JSON(status, gin.H{
							"error": gin.H{
								"type":    errType,
								"message": errMsg,
							},
						})
						streamEarlyErr = fmt.Errorf("upstream response failed: passthrough rule matched message=%s", errMsg)
						return
					}
				}
				if !cyberHit && (eventType == "response.failed" || !codexFailureTerminal) {
					s.recordOpenAIStreamUpstreamError(c, account, false, upstreamRequestID, "stream_failed", dataBytes, failedMessage)
				}
				forceFlushFailedEvent = true
				sawFailedEvent = true
				failedRequestScoped = isOpenAIStreamDeterministicClientError(dataBytes, failedMessage)
				terminalFailurePending = !codexFailureTerminal || eventType == "response.failed"
			}
			if normalizedData, normalized := normalizeCompletedImageGenerationStatusFrame(frame); normalized {
				dataBytes = normalizedData
				line = prependSSEDataPrefix(normalizedData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
			}
			if openAISSEFrameMayContainImageOutput(frame) {
				imageCounter.AddSSEFrame(frame)
			}
			if !observedVideoReadToolCall && responseSSEFrameContainsVideoReadToolCall(eventType, dataBytes) {
				observedVideoReadToolCall = true
			}
			if isNativeSearchBilled && openAISSEFrameMayContainGrokSearch(frame) {
				if streamSearchSeen == nil {
					streamSearchSeen = make(map[string]struct{})
				}
				searchCounter += countNativeSearchCallsInSSEFrameDedup(frame, streamSearchSeen, searchSkipFunctionTools)
			}

			// Correct Codex tool calls if needed (apply_patch -> edit, etc.)
			if frame.mayContainToolCall() {
				if correctedData, corrected := s.toolCorrector.CorrectToolCallsInSSEBytes(dataBytes); corrected {
					dataBytes = correctedData
					line = prependSSEDataPrefix(correctedData)
					frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
					eventType = frame.eventType
				}
			}
			if eventType == "response.output_item.done" {
				if streamSeenImages == nil {
					streamSeenImages = make(map[string]struct{})
				}
				if imageOutput, ok := extractImageGenerationOutputFromSSEFrame(frame, streamSeenImages); ok {
					streamImageOutputs = append(streamImageOutputs, imageOutput)
				}
				streamDoneItems.ObserveFrame(frame)
			}
			streamOutputMeter.ObserveEvent(eventType, dataBytes)
			if responsesStreamEventMayContributeToOutput(eventType) {
				observeResponsesStreamOutputFrame(streamOutputAccumulator, frame)
			}
			upstreamCompletedEmpty := (eventType == "response.completed" || eventType == "response.done") &&
				openAIResponsesCompletedFrameIsEmpty(frame, usage)
			if normalizedData, normalized := normalizeResponsesStreamingTerminalFrameOutput(frame, streamOutputAccumulator, streamDoneItems, streamImageOutputs); normalized {
				dataBytes = normalizedData
				line = prependSSEDataPrefix(normalizedData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
				eventType = frame.eventType
			}
			if rewriteDeepSeek {
				before, after, next, drop := deepSeekPass.rewrite(c, eventType, dataBytes)
				writeDeepSeek := func(lines []string) bool {
					for _, extra := range lines {
						if _, err := writePendingString(extra + "\n"); err != nil {
							handlePendingWriteError(err)
							return false
						}
						eventShouldFlush = true
						eventExpectsTerminal = true
					}
					return true
				}
				if !writeDeepSeek(before) {
					return
				}
				if drop {
					_ = writeDeepSeek(after)
					return
				}
				if next != nil {
					dataBytes = next
					line = prependSSEDataPrefix(next)
					frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
				}
				if len(after) > 0 {
					if _, err := writePendingBytes(line); err != nil {
						handlePendingWriteError(err)
						return
					}
					if _, err := writePendingBytes(sseNewlineBytes); err != nil {
						handlePendingWriteError(err)
						return
					}
					eventInProgress = true
					eventShouldFlush = true
					if !writeDeepSeek(after) {
						return
					}
					return
				}
			}
			restoredData := dataBytes
			if hasGrokMapping {
				var restoreErr error
				restoredData, restoreErr = restoreGrokResponsesClientToolPayloadWithMapping(grokMapping, restoredData)
				if restoreErr != nil {
					streamEarlyErr = fmt.Errorf("restore Grok Responses client tool response: %w", restoreErr)
					return
				}
			}
			if len(nsNames) > 0 {
				var restoreErr error
				restoredData, restoreErr = restoreOpenAIResponsesNamespacePayloadWithNames(nsNames, restoredData)
				if restoreErr != nil {
					streamEarlyErr = fmt.Errorf("restore OpenAI namespace response: %w", restoreErr)
					return
				}
			}
			if !bytes.Equal(restoredData, dataBytes) {
				frame = parseTrustedOpenAISSEDataFrame(restoredData, eventType)
			}
			restoredData = restoreCodexToolNamesFromSSEFrame(c, frame)
			if !bytes.Equal(restoredData, dataBytes) {
				dataBytes = restoredData
				line = prependSSEDataPrefix(restoredData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
				eventType = frame.eventType
			}
			if !nonBillableUpstreamError {
				s.observeOpenAICompactionSSEFrame(ctx, account, originalModel, mappedModel, eventType, dataBytes)
			}
			if sanitizedData, sanitized := sanitizeOpenAICompactionSSEDataForClient(dataBytes, eventType); sanitized {
				dataBytes = sanitizedData
				line = prependSSEDataPrefix(sanitizedData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
			}
			if eventType == "response.failed" || eventType == "error" {
				// 规则匹配必须用 sanitize 前的 payload：sanitize 会把容量降载码改写为客户端
				// 可重试码、改写上下文超限 type/code；在改写后匹配会让按错误码配置的规则出现
				// “流前命中、已提交后不命中”的不一致。
				ruleMatchPayload := dataBytes
				if sanitizedData, sanitized := sanitizeOpenAIResponseFailedEventForClientWithRedaction(
					dataBytes,
					eventType,
					openAIStreamClientOutputStarted(c, clientOutputStarted),
					redactUpstreamErrors,
				); sanitized {
					dataBytes = sanitizedData
					line = prependSSEDataPrefix(sanitizedData)
					frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
				}
				if !cyberHit && account != nil && openAIStreamClientOutputStarted(c, clientOutputStarted) {
					// 已向客户端输出内容后无法再改 HTTP 状态码；命中错误透传规则时只替换
					// 终止帧的文案（事件类型/错误码/sequence_number 保持不变），避免把上游
					// 内部路由与 request_id 直接暴露给客户端。
					if message, ok := openAIStreamFailedErrorPassthroughMessage(c, account.Platform, ruleMatchPayload, eventType); ok {
						if rewritten, changed := rewriteOpenAIStreamFailedErrorMessage(dataBytes, message); changed {
							dataBytes = rewritten
							line = prependSSEDataPrefix(rewritten)
							frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
						}
					}
				}
			}
			if frame.mayContainUsage() {
				// Merge the upstream frame's own usage before applying any MSH
				// header fallback so an explicit body split from an earlier or
				// current frame can never be overwritten by response headers.
				s.parseSSEUsageBytesWithType(dataBytes, eventType, usage)
			}
			if streamCacheBucketsOK && frame.mayContainUsage() && !openAIUsageHasExplicitCacheCreationBuckets(usage) &&
				(!usage.cacheCreationInputTokensZero || (streamCacheFiveMinute == 0 && streamCacheOneHour == 0)) {
				if injectedData, injected := InjectResponsesCacheCreationIntoDataBytes(dataBytes, streamCacheFiveMinute, streamCacheOneHour); injected {
					dataBytes = injectedData
					line = prependSSEDataPrefix(injectedData)
					frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
				}
			}
			// Replace model in response if needed.
			// Fast path: most events do not contain model field values.
			if needModelReplace && len(mappedModelBytes) > 0 && bytes.Contains(line, mappedModelBytes) {
				line = []byte(s.replaceModelInSSELine(jsonView(line), mappedModel, originalModel))
			}
			startsClientOutput := forceFlushFailedEvent || openAIStreamFrameStartsClientOutput(frame)
			startsVisibleOutput := false
			if !ttft.Recorded() || !directVisibleReported {
				startsVisibleOutput = openAIStreamFrameStartsVisibleOutput(frame)
			}
			var startsTTFTOutput bool
			if ttftMode == OpenAITTFTModeVisible {
				startsTTFTOutput = startsVisibleOutput
			} else if !ttft.Recorded() {
				startsTTFTOutput = forceFlushFailedEvent || openAIStreamFrameStartsSemanticTTFT(frame)
			}
			eventStartsClientOutput = eventStartsClientOutput || startsClientOutput
			if stageFirstOutput {
				eventStartsTTFTOutput = eventStartsTTFTOutput || startsTTFTOutput
				if startsClientOutput {
					firstOutputScanGuard.Store(false)
				}
			}
			if startsClientOutput && !openAIStreamEventTypeIsTerminal(eventType) {
				responsesSemanticOutputSeen = true
			}
			// OpenAI Responses streams that terminate with an empty
			// response.completed (no output, no usage, no error, nothing sent
			// to the client) are silent upstream refusals: fail over instead of
			// recording a successful 0/0 usage turn (issue #5009).
			if account != nil && (account.Platform == PlatformOpenAI || account.Platform == PlatformGrok) &&
				(eventType == "response.completed" || eventType == "response.done") &&
				!clientDisconnected && !sawFailedEvent && !responsesSemanticOutputSeen && !clientOutputStarted &&
				(upstreamCompletedEmpty || openAIResponsesCompletedFrameIsEmpty(frame, usage)) {
				sawTerminalEvent = true
				streamEarlyErr = newOpenAIResponsesEmptyCompletedFailoverError(c, account, upstreamRequestID)
				return
			}
			needSemanticTiming := startsClientOutput && !directSemanticReported
			needVisibleTiming := startsVisibleOutput && !directVisibleReported
			if needSemanticTiming || needVisibleTiming {
				if needSemanticTiming {
					directSemanticReported = true
				}
				if needVisibleTiming {
					directVisibleReported = true
				}
				requesttiming.Output(timingCtx, needSemanticTiming, needVisibleTiming, "")
			}

			// 写入客户端（客户端断开后继续 drain 上游）
			if !clientDisconnected && !failureDelivered && !suppressCurrentEvent {
				if frame.isDone() {
					eventExpectsTerminal = true
					eventSawCompleted = true
				} else if frame.validJSON {
					frameFailed := false
					switch frame.payloadEventType {
					case "response.output_text.delta":
						eventExpectsTerminal = true
						if frame.mayContainStatusOrError() &&
							(frame.flagsExact || bytes.Contains(frame.trimmed, []byte(`"error"`)) || bytes.Contains(frame.trimmed, []byte(`"status"`)) || bytes.Contains(frame.trimmed, []byte(`\u`))) &&
							openAIStreamFrameStatusOrErrorFailed(frame.root) {
							frameFailed = true
						} else if !directTextReported && !eventHasTextDelta {
							if d, ok := frame.deltaString(); ok && d != "" {
								eventHasTextDelta = true
							}
						}
					case "response.completed", "response.done":
						eventExpectsTerminal = true
						eventSawCompleted = true
						if openAIStreamFrameStatusOrErrorFailed(frame.root) {
							frameFailed = true
						}
					case "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "error":
						eventExpectsTerminal = true
						frameFailed = true
					case "message_start", "message_delta":
						eventExpectsTerminal = true
					case "message_stop":
						eventExpectsTerminal = true
						eventSawCompleted = true
					default:
						if strings.HasPrefix(frame.payloadEventType, "response.") {
							eventExpectsTerminal = true
						}
						if frame.mayContainStatusOrError() &&
							(frame.flagsExact || bytes.Contains(frame.trimmed, []byte(`"error"`)) || bytes.Contains(frame.trimmed, []byte(`"status"`)) || bytes.Contains(frame.trimmed, []byte(`\u`))) &&
							openAIStreamFrameStatusOrErrorFailed(frame.root) {
							frameFailed = true
						}
					}
					if frameFailed {
						eventSawFailed = true
						eventHasTextDelta = false
					}
				}
				shouldFlush := queueDrained && (clientOutputStarted || startsClientOutput)
				if (!ttft.Recorded() && startsVisibleOutput) || sawTerminalEvent {
					// 保证首个 token 事件与终止事件尽快出站，避免影响 TTFT 或延迟尾帧提交。
					shouldFlush = true
				}
				eventShouldFlush = eventShouldFlush || shouldFlush
				if _, err := writePendingBytes(line); err != nil {
					handlePendingWriteError(err)
				} else if _, err := writePendingBytes(sseNewlineBytes); err != nil {
					handlePendingWriteError(err)
				} else {
					eventInProgress = true
					// 语义输出增量计量：仅提取真实输出 delta 字节（不计 JSON 信封、.done、
					// output_item.done、response.completed 或 [DONE]），跨预扣窗口时补扣。
					// 补扣失败通过 streamEarlyErr 中止：补齐当前 SSE 事件空行分隔符并刷出，
					// 后续行被 processSSELine 顶部守卫跳过，scanner 循环结束后返回并关闭上游连接。
					// tracker 为 nil 时整体零开销。
					if streamBalanceGuard != nil && streamEarlyErr == nil {
						if observedBytes := responsesSSEDataOutputBytes(eventType, dataBytes); observedBytes > 0 {
							if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamBalanceGuardCtx, observedBytes); topUpErr != nil {
								terminateOpenEvent()
								if !clientDisconnected {
									if err := commitBuffered(); err == nil {
										commitDirectEventOutcome(
											stagedHasTextDelta || eventHasTextDelta,
											stagedExpectsTerminal || eventExpectsTerminal,
											stagedSawCompleted || eventSawCompleted,
											stagedSawFailed || eventSawFailed,
										)
										stagedHasTextDelta = false
										stagedExpectsTerminal = false
										stagedSawCompleted = false
										stagedSawFailed = false
										eventHasTextDelta = false
										eventExpectsTerminal = false
										eventSawCompleted = false
										eventSawFailed = false
										flusher.Flush()
									}
								}
								nonBillableUpstreamError = false
								sawTerminalEvent = false
								streamEarlyErr = wrapStreamOutputHoldTopUpFailure(topUpErr)
								s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI responses", topUpErr)
							}
						}
					}
				}
			}

			// Record first token time
			if !guardFirstOutput && !ttft.Recorded() && startsTTFTOutput {
				ttft.Mark()
				stopFirstOutputTimer()
			}
			return
		}

		// A blank line dispatches a guarded event from the attempt-local stage.
		if stageFirstOutput && len(line) == 0 {
			pendingSSEEventType = ""
			if suppressCurrentEvent {
				suppressCurrentEvent = false
				terminalFailurePending = false
				eventInProgress = false
				eventStartsClientOutput = false
				eventStartsTTFTOutput = false
				eventShouldFlush = false
				eventHasTextDelta = false
				eventExpectsTerminal = false
				eventSawCompleted = false
				eventSawFailed = false
				return
			}
			if failureDelivered {
				terminalFailurePending = false
				eventInProgress = false
				eventStartsClientOutput = false
				eventStartsTTFTOutput = false
				eventShouldFlush = false
				eventHasTextDelta = false
				eventExpectsTerminal = false
				eventSawCompleted = false
				eventSawFailed = false
				return
			}
			if !clientDisconnected {
				if _, err := writePendingBytes(sseNewlineBytes); err != nil {
					handlePendingWriteError(err)
				}
			}
			if streamEarlyErr == nil {
				completeGuardedEvent(queueDrained)
			}
			if terminalFailurePending && streamEarlyErr == nil {
				terminalFailurePending = false
				failureDelivered = true
			}
			return
		}
		// Non-guarded streams retain upstream's event-boundary flushing: a keepalive
		// or queue-drain flush must never split an open SSE event.
		shouldFlush := false
		if len(line) == 0 {
			pendingSSEEventType = ""
			if suppressCurrentEvent {
				suppressCurrentEvent = false
				terminalFailurePending = false
				eventInProgress = false
				eventStartsClientOutput = false
				eventShouldFlush = false
				eventHasTextDelta = false
				eventExpectsTerminal = false
				eventSawCompleted = false
				eventSawFailed = false
				return
			}
			completedProgressEvent := eventStartsClientOutput
			eventStartsClientOutput = false
			shouldFlush = eventShouldFlush || (queueDrained && (clientOutputStarted || completedProgressEvent)) || (!clientOutputStarted && completedProgressEvent)
			eventShouldFlush = false
			if failureDelivered {
				terminalFailurePending = false
			}
		}
		if !clientDisconnected && !failureDelivered && !suppressCurrentEvent {
			if _, err := writePendingBytes(line); err != nil {
				handlePendingWriteError(err)
			} else if _, err := writePendingBytes(sseNewlineBytes); err != nil {
				handlePendingWriteError(err)
			} else {
				eventInProgress = len(line) != 0
				if len(line) == 0 {
					stagedHasTextDelta = stagedHasTextDelta || eventHasTextDelta
					stagedExpectsTerminal = stagedExpectsTerminal || eventExpectsTerminal
					stagedSawCompleted = stagedSawCompleted || eventSawCompleted
					stagedSawFailed = stagedSawFailed || eventSawFailed
					eventHasTextDelta = false
					eventExpectsTerminal = false
					eventSawCompleted = false
					eventSawFailed = false
				}
				if shouldFlush {
					if err := commitBuffered(); err != nil {
						handlePendingWriteError(err)
					} else {
						commitDirectEventOutcome(stagedHasTextDelta, stagedExpectsTerminal, stagedSawCompleted, stagedSawFailed)
						stagedHasTextDelta = false
						stagedExpectsTerminal = false
						stagedSawCompleted = false
						stagedSawFailed = false
						if !clientOutputStarted {
							TriggerRequestBodyRelease(ctx, c, account)
						}
						flusher.Flush()
						clientOutputStarted = true
						lastDownstreamWriteAt = time.Now()
					}
				}
			}
			if len(line) == 0 && terminalFailurePending && streamEarlyErr == nil {
				terminalFailurePending = false
				failureDelivered = true
			}
		}
	}

	// 独立 goroutine 读上游，好发 keepalive / 做超时。
	// 有界通道（cap=16）让多帧同批到达时 len(events) > 0 真正生效，恢复批量 flush；
	// 首包守卫阶段与单行超 4KB 走单帧 ack 背压，把未消费内存封顶在几十 KB 内并保持边界语义精确。
	pump := streamengine.StartLinePump(streamengine.LinePumpConfig{
		Source:        documentScanner,
		Closer:        resp.Body,
		ScannerBuf:    scanBuf,
		QueueSize:     openAIStreamEventQueueSize,
		CanonicalLine: streamengine.CanonicalOpenAIEventLineBytes,
		NeedAck: func(raw []byte) bool {
			return firstOutputScanGuard.Load() || len(raw) > openAIStreamAsyncAckLineBytes
		},
		AckErrors:  true,
		PanicError: errOpenAISSEPanic,
		OnPanic: func(recovered any) {
			logOpenAISSEReaderPanic("responses", streamAccountID, originalModel, recovered)
		},
		OnShutdownTimeout: func() {
			logger.LegacyPrintf("service.openai_gateway", "OpenAI stream scanner did not exit after upstream body close: account=%d model=%s", streamAccountID, originalModel)
		},
	})
	defer pump.Stop()

	var event responsesEvent
	maxEventBytes := resolveOpenAIResponsesEventMaxBytes(maxLineSize)
	dispatch := func(queueDrained bool) {
		defer event.reset()
		data, valid := event.payloadBytes()
		if invalidDelta {
			if bytes.Equal(bytes.TrimSpace(data), openAISSEDoneBytes) {
				sawTerminalEvent = true
			} else if valid && validJSON(data) {
				kind := effectiveOpenAISSEEventType(data, jsonView(event.nameBytes()))
				if openAIStreamEventTypeIsTerminal(kind) {
					s.parseSSEUsageBytesWithType(data, kind, usage)
					sawTerminalEvent = true
				}
			}
			return
		}
		if !valid {
			invalidDelta = true
			stopFirstOutputTimer()
			firstOutputScanGuard.Store(false)
			emitErrorEvent("invalid_upstream_delta", "Invalid upstream Responses delta", true, false)
			return
		}
		for i := 0; i < event.lineCount(); i++ {
			processSSELine(event.lineBytes(i), queueDrained)
			if streamEarlyErr != nil {
				return
			}
		}
	}
	consume := func(ev streamengine.LineEvent, queueDrained bool) {
		isBlank := len(ev.Line) == 0
		if !stageFirstOutput {
			processSSELine(ev.Line, queueDrained)
			pump.Release(ev)
			return
		}
		if !isBlank {
			incoming := int64(len(ev.Line)) + 1
			// Enforce first-output staging byte/line cap while buffering a single SSE
			// event so an unterminated or oversized pre-output event triggers
			// safe failover instead of bypassing firstOutputStage.limit.
			if firstOutputStage != nil && !firstOutputStage.closed {
				buffered := firstOutputStage.size + event.bytes
				if buffered+incoming > firstOutputStage.limit || event.lineCount() >= openAIResponsesEventMaxLines {
					lines := event.lineCount()
					event.reset()
					handlePendingWriteError(fmt.Errorf("%w: buffered=%d incoming=%d limit=%d lines=%d", errOpenAIFirstOutputStageLimit, buffered, incoming, firstOutputStage.limit, lines))
					pump.Release(ev)
					return
				}
			} else if event.wouldExceed(incoming, maxEventBytes, openAIResponsesEventMaxLines) {
				event.reset()
				logger.LegacyPrintf("service.openai_gateway", "SSE event exceeded post-output limit: account=%d model=%s max_bytes=%d max_lines=%d", streamAccountID, originalModel, maxEventBytes, openAIResponsesEventMaxLines)
				if invalidDelta {
					streamEarlyErr = errInvalidResponsesDelta
				} else {
					emitErrorEvent("response_too_large", "SSE event exceeded maximum size", true, false)
					streamEarlyErr = bufio.ErrTooLong
				}
				_ = resp.Body.Close()
				pump.Release(ev)
				return
			}
			event.addBytes(ev.Line)
		} else {
			dispatch(queueDrained)
		}
		// Release the ring slot and scanner before a potentially blocking downstream flush.
		pump.Release(ev)
		if isBlank && !invalidDelta && streamEarlyErr == nil {
			processSSELine(nil, queueDrained)
		}
	}
	finish := func(scanErr error) (*openaiStreamingResult, error) {
		// Preserve legacy EOF handling for ordinary streams, but never bill a
		// pending terminal after a rejected delta without its SSE delimiter.
		if !invalidDelta && event.lineCount() > 0 && !errors.Is(scanErr, bufio.ErrTooLong) && !errors.Is(scanErr, errOpenAIFirstOutputScannerLimit) {
			dispatch(true)
		}
		if invalidDelta {
			return finalizeStream()
		}
		if streamEarlyErr != nil {
			return resultWithUsage(), streamEarlyErr
		}
		if result, err, done := handleScanErr(scanErr); done {
			return result, err
		}
		return finalizeStream()
	}

	for {
		select {
		case <-clientCancelCh:
			clientCancelCh = nil
			onClientDisconnect()

		case <-drainCh:
			_ = resp.Body.Close()
			if sawTerminalEvent || invalidDelta {
				return finalizeStream()
			}
			return resultWithUsage(), markClientStreamDisconnectedError(fmt.Errorf("stream usage incomplete after disconnect timeout"))

		case ev, ok := <-pump.Events():
			// An upstream event and cancellation can become ready together.
			// Observe cancellation before classifying a replayable failure.
			observeClientCancellation()
			if !ok || ev.Err != nil {
				pump.Release(ev)
				return finish(ev.Err)
			}
			consume(ev, pump.QueueDrained())
			if streamEarlyErr != nil {
				return resultWithUsage(), streamEarlyErr
			}
			// Terminal event already carries final usage. Do not hold the slot
			// or skip billing while the upstream keeps the body open.
			if sawTerminalEvent && terminalEventType != "error" && len(ev.Line) == 0 {
				if !invalidDelta {
					reportDirectTerminalOnce()
				}
				_ = resp.Body.Close()
				return finalizeStream()
			}

		case <-watchdog.C():
			observeClientCancellation()
			if clientDisconnected {
				continue
			}
			if failureDelivered {
				if failedRequestScoped {
					MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
				} else {
					s.markOpenAIStreamFinalFailure(c, account, false, upstreamRequestID, true)
				}
				return resultWithUsage(), fmt.Errorf("upstream response failed: %s", failedMessage)
			}
			if !watchdog.Expired(pump.SinceLastRead()) {
				continue
			}
			if invalidDelta || (codexFailureTerminal && sawBareError && !sawResponseFailed) {
				_ = resp.Body.Close()
				return finalizeStream()
			}
			logger.LegacyPrintf("service.openai_gateway", "Stream data interval timeout: account=%d model=%s interval=%s", streamAccountID, originalModel, streamInterval)
			_ = resp.Body.Close()
			// 处理流超时，可能标记账户为临时不可调度或错误状态
			if s.rateLimitService != nil {
				s.rateLimitService.HandleStreamTimeout(ctx, account, originalModel)
			}
			if account != nil && account.Platform == PlatformOpenAI &&
				!openAIStreamClientOutputStarted(c, clientOutputStarted) && !eventShouldFlush &&
				s.claimOpenAIPreOutputTimeoutFailover(c) {
				failoverErr := s.newOpenAIStreamFailoverErrorWithModel(
					c, account, false, upstreamRequestID, nil,
					"OpenAI upstream stream idle timeout before model output", mappedModel, resp.Header,
				)
				// Only keepalive comments can have reached the client. Joining the
				// first-output failover budget bounds replay to one account switch.
				failoverErr.SafeToFailoverAfterWrite = true
				return resultWithUsage(), failoverErr
			}
			// Grok: short cool + account failover when no client-visible bytes
			// were committed yet (pre-commit). After output started we keep the
			// legacy stream_timeout path so partial SSE is not dual-written.
			if account != nil && account.Platform == PlatformGrok {
				s.tempUnscheduleGrok(ctx, account, grokStreamIdleCooldown, "grok stream idle timeout")
				if !openAIStreamClientOutputStarted(c, clientOutputStarted) && !eventShouldFlush {
					_ = resp.Body.Close()
					return resultWithUsage(), grokStreamIdleFailoverError(account, streamInterval)
				}
			}
			sendErrorEvent("stream_timeout")
			return resultWithUsage(), fmt.Errorf("stream data interval timeout")

		case <-firstOutputCh:
			observeClientCancellation()
			if firstOutputProgressObserved {
				stopFirstOutputTimer()
				continue
			}
			if clientDisconnected {
				stopFirstOutputTimer()
				continue
			}
			if codexFailureTerminal && sawBareError && !sawResponseFailed && pump.QueueDrained() {
				_ = resp.Body.Close()
				return finalizeStream()
			}
			_ = resp.Body.Close()
			return resultWithUsage(), s.newOpenAIFirstOutputTimeoutError(
				ctx, c, account, opsUpstreamProxyID(account), opsUpstreamProxyName(account),
				startTime, originalModel, reasoningEffort,
				firstOutputTimeout, "semantic_output", resp.Header,
			)

		case <-keepalive.C():
			if clientDisconnected || failureDelivered || invalidDelta || event.lineCount() > 0 {
				continue
			}
			if eventInProgress {
				continue
			}
			if !keepalive.Ready(lastDownstreamWriteAt) {
				continue
			}
			if stageFirstOutput {
				// Bypass attempt-local buffered frames. The stable SSE headers may be
				// committed here, but account headers remain private until semantic output.
				n, err := w.Write(streamengine.KeepaliveCommentBytes)
				recordOpenAIStreamKeepaliveBytes(c, n)
				if err != nil {
					onClientDisconnect()
					continue
				}
				flusher.Flush()
				lastDownstreamWriteAt = time.Now()
				continue
			}
			if _, err := writePendingBytes(streamengine.KeepaliveCommentBytes); err != nil {
				handlePendingWriteError(err)
				if streamEarlyErr != nil {
					return resultWithUsage(), streamEarlyErr
				}
				continue
			}
			if err := commitBuffered(); err != nil {
				handlePendingWriteError(err)
				if streamEarlyErr != nil {
					return resultWithUsage(), streamEarlyErr
				}
				continue
			}
			if stagedHasTextDelta || stagedExpectsTerminal || stagedSawCompleted || stagedSawFailed {
				commitDirectEventOutcome(stagedHasTextDelta, stagedExpectsTerminal, stagedSawCompleted, stagedSawFailed)
				stagedHasTextDelta = false
				stagedExpectsTerminal = false
				stagedSawCompleted = false
				stagedSawFailed = false
			}
			flusher.Flush()
			lastDownstreamWriteAt = time.Now()
		}
	}

}

// extractOpenAISSEDataLine 低开销提取 SSE `data:` 行内容。
// 兼容 `data: xxx` 与 `data:xxx` 两种格式。
func extractOpenAISSEDataLine(line string) (string, bool) {
	return streamengine.ExtractSSEDataLine(line)
}

func extractOpenAISSEEventLine(line string) (string, bool) {
	return streamengine.ExtractSSEEventLine(line)
}

func extractOpenAISSEDataLineBytes(line []byte) ([]byte, bool) {
	return streamengine.ExtractSSEDataLineBytes(line)
}

func extractOpenAISSEEventLineBytes(line []byte) ([]byte, bool) {
	return streamengine.ExtractSSEEventLineBytes(line)
}

type openAICompatSSEFrame struct {
	EventType string
	Data      string
}

type openAICompatSSEFrameParser struct {
	eventType string
	dataLines []string
}

func (p *openAICompatSSEFrameParser) AddLine(line string) (openAICompatSSEFrame, bool) {
	if line == "" {
		return p.dispatch()
	}
	if strings.HasPrefix(line, ":") {
		return openAICompatSSEFrame{}, false
	}
	if eventType, ok := extractOpenAISSEEventLine(line); ok {
		p.eventType = eventType
		return openAICompatSSEFrame{}, false
	}
	if data, ok := extractOpenAISSEDataLine(line); ok {
		p.dataLines = append(p.dataLines, data)
	}
	return openAICompatSSEFrame{}, false
}

func (p *openAICompatSSEFrameParser) Finish() (openAICompatSSEFrame, bool) {
	return p.dispatch()
}

func (p *openAICompatSSEFrameParser) dispatch() (openAICompatSSEFrame, bool) {
	frame := openAICompatSSEFrame{
		EventType: p.eventType,
		Data:      strings.Join(p.dataLines, "\n"),
	}
	p.eventType = ""
	p.dataLines = nil
	return frame, frame.Data != ""
}

func openAICompatPayloadWithEventType(payload, eventType string) string {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" || strings.TrimSpace(payload) == "" || strings.TrimSpace(payload) == "[DONE]" {
		return payload
	}
	if strings.TrimSpace(gjson.Get(payload, "type").String()) != "" {
		return payload
	}
	patched, err := sjson.Set(payload, "type", eventType)
	if err != nil {
		return payload
	}
	return patched
}

func effectiveOpenAISSEEventType(payload []byte, eventType string) string {
	if payloadType := strings.TrimSpace(gjson.GetBytes(payload, "type").String()); payloadType != "" {
		return payloadType
	}
	return strings.TrimSpace(eventType)
}

func (s *OpenAIGatewayService) replaceModelInSSELine(line, fromModel, toModel string) string {
	data, ok := extractOpenAISSEDataLine(line)
	if !ok {
		return line
	}
	if data == "" || data == "[DONE]" {
		return line
	}

	// 使用 gjson 精确检查 model 字段，避免全量 JSON 反序列化
	if m := gjson.Get(data, "model"); m.Exists() && m.Str == fromModel {
		newData, err := sjson.Set(data, "model", toModel)
		if err != nil {
			return line
		}
		return "data: " + newData
	}

	// 检查嵌套的 response.model 字段
	if m := gjson.Get(data, "response.model"); m.Exists() && m.Str == fromModel {
		newData, err := sjson.Set(data, "response.model", toModel)
		if err != nil {
			return line
		}
		return "data: " + newData
	}

	return line
}

// correctToolCallsInResponseBody 修正响应体中的工具调用
func (s *OpenAIGatewayService) correctToolCallsInResponseBody(body []byte) []byte {
	if len(body) == 0 {
		return body
	}

	updated := body
	if s != nil && s.toolCorrector != nil {
		if corrected, changed := s.toolCorrector.CorrectToolCallsInSSEBytes(updated); changed {
			updated = corrected
		}
	}
	if normalized, changed := normalizeOpenAIResponsesFunctionCallArguments(updated); changed {
		updated = normalized
	}
	return updated
}

func normalizeOpenAIResponsesFunctionCallArguments(data []byte) ([]byte, bool) {
	if len(bytes.TrimSpace(data)) == 0 || !bytes.Contains(data, []byte(`"arguments"`)) {
		return data, false
	}
	// Fast single-pass top-level probe: skip non-matching events (such as
	// response.function_call_arguments.delta) without running 5 separate gjson scans.
	var (
		hasItem, hasResponse, hasOutput bool
		eventTypeRaw                    string
		hasType                         bool
	)
	if jsonForEachMember(jsonView(data), func(key, val string) bool {
		switch key {
		case "type":
			if !hasType {
				eventTypeRaw = val
				hasType = true
			}
		case "item":
			hasItem = true
		case "response":
			hasResponse = true
		case "output":
			hasOutput = true
		}
		return true
	}) {
		var eventType string
		if hasType && len(eventTypeRaw) >= 2 && eventTypeRaw[0] == '"' {
			eventType = strings.TrimSpace(extractJSONMemberString(eventTypeRaw, false))
		}
		if eventType != "response.function_call_arguments.done" && !hasItem && !hasResponse && !hasOutput {
			return data, false
		}
		if !gjson.ValidBytes(data) {
			return data, false
		}
		updated := data
		changed := false
		setDedupedArgument := func(path string) {
			arg := gjson.GetBytes(updated, path)
			if !arg.Exists() || arg.Type != gjson.String {
				return
			}
			deduped, ok := dedupeRepeatedJSONArgumentString(arg.Str)
			if !ok {
				return
			}
			next, err := sjson.SetBytes(updated, path, deduped)
			if err != nil {
				return
			}
			updated = next
			changed = true
		}
		if eventType == "response.function_call_arguments.done" {
			setDedupedArgument("arguments")
		}
		if hasItem {
			if itemType := strings.TrimSpace(gjson.GetBytes(updated, "item.type").String()); isResponsesFunctionCallItemType(itemType) {
				setDedupedArgument("item.arguments")
			}
		}
		if hasResponse {
			dedupeResponsesFunctionCallOutputArguments(updated, "response.output", setDedupedArgument)
		}
		if hasOutput {
			dedupeResponsesFunctionCallOutputArguments(updated, "output", setDedupedArgument)
		}
		return updated, changed
	}

	if !gjson.ValidBytes(data) {
		return data, false
	}

	updated := data
	changed := false
	setDedupedArgument := func(path string) {
		arg := gjson.GetBytes(updated, path)
		if !arg.Exists() || arg.Type != gjson.String {
			return
		}
		deduped, ok := dedupeRepeatedJSONArgumentString(arg.Str)
		if !ok {
			return
		}
		next, err := sjson.SetBytes(updated, path, deduped)
		if err != nil {
			return
		}
		updated = next
		changed = true
	}

	eventType := strings.TrimSpace(gjson.GetBytes(updated, "type").String())
	if eventType == "response.function_call_arguments.done" {
		setDedupedArgument("arguments")
	}
	if itemType := strings.TrimSpace(gjson.GetBytes(updated, "item.type").String()); isResponsesFunctionCallItemType(itemType) {
		setDedupedArgument("item.arguments")
	}
	dedupeResponsesFunctionCallOutputArguments(updated, "response.output", setDedupedArgument)
	dedupeResponsesFunctionCallOutputArguments(updated, "output", setDedupedArgument)

	return updated, changed
}

func dedupeResponsesFunctionCallOutputArguments(data []byte, outputPath string, setDedupedArgument func(string)) {
	output := gjson.GetBytes(data, outputPath)
	if !output.Exists() || !output.IsArray() {
		return
	}
	for i, item := range output.Array() {
		if !isResponsesFunctionCallItemType(strings.TrimSpace(item.Get("type").String())) {
			continue
		}
		setDedupedArgument(outputPath + "." + strconv.Itoa(i) + ".arguments")
	}
}

func isResponsesFunctionCallItemType(itemType string) bool {
	return itemType == "function_call" || itemType == "custom_tool_call"
}

func dedupeRepeatedJSONArgumentString(arguments string) (string, bool) {
	if len(arguments) == 0 || len(arguments)%2 != 0 {
		return "", false
	}
	halfLen := len(arguments) / 2
	first := arguments[:halfLen]
	if first != arguments[halfLen:] {
		return "", false
	}
	trimmed := strings.TrimSpace(first)
	if trimmed == "" || (!strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[")) {
		return "", false
	}
	// Guard the heuristic against a legitimately self-repeating payload. The
	// halves being byte-identical is only a duplication signal when the whole
	// value was NOT already valid JSON — if the full string parses on its own,
	// the two halves are the caller's real data (e.g. "[1,1]" style values are
	// saved by the trim above, but longer symmetric documents are not) and must
	// be left alone.
	if json.Valid([]byte(strings.TrimSpace(arguments))) {
		return "", false
	}
	if !json.Valid([]byte(first)) {
		return "", false
	}
	return first, true
}

func (s *OpenAIGatewayService) parseSSEUsage(data string, usage *OpenAIUsage) {
	s.parseSSEUsageBytes([]byte(data), usage)
}

func (s *OpenAIGatewayService) parseSSEUsageBytes(data []byte, usage *OpenAIUsage) {
	s.parseSSEUsageBytesWithType(data, "", usage)
}

func (s *OpenAIGatewayService) parseSSEUsageBytesWithType(data []byte, eventType string, usage *OpenAIUsage) {
	if usage == nil || len(data) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
		return
	}
	// Usage is absent from nearly every delta event. Avoid full JSON validation
	// and four gjson path scans on that hot path while retaining progressive
	// usage from compatible upstreams on any event type.
	if !bytes.Contains(data, []byte(`"usage"`)) {
		return
	}
	parsedUsage, ok := extractOpenAIUsageFromJSONBytes(data)
	if !ok {
		return
	}
	if openAIStreamEventTypeIsTerminal(effectiveOpenAISSEEventType(data, eventType)) {
		if !openAIUsageHasTokens(&parsedUsage) && openAIUsageHasTokens(usage) {
			mergeOpenAICacheCreationUsage(usage, parsedUsage)
			return
		}
		mergeOpenAICacheCreationUsage(usage, parsedUsage)
		parsedUsage.CacheCreationInputTokens = usage.CacheCreationInputTokens
		parsedUsage.CacheCreation5mTokens = usage.CacheCreation5mTokens
		parsedUsage.CacheCreation1hTokens = usage.CacheCreation1hTokens
		parsedUsage.CacheCreation30mInputTokens = usage.CacheCreation30mInputTokens
		parsedUsage.CacheCreation12hInputTokens = usage.CacheCreation12hInputTokens
		parsedUsage.cacheCreationTTLDetailsPresent = usage.cacheCreationTTLDetailsPresent
		parsedUsage.Refusal = usage.Refusal || parsedUsage.Refusal
		*usage = parsedUsage
		return
	}
	mergeOpenAIUsageNonZero(usage, parsedUsage)
}

// Compatible Responses upstreams may report usage before the terminal event.
// Retain non-zero fields as a fallback, except cache creation snapshots: their
// field presence is authoritative, including explicit zeroes. Terminal events
// retain missing cache-creation fields too; other tokens keep their existing
// whole-snapshot terminal semantics.
func mergeOpenAIUsageNonZero(dst *OpenAIUsage, src OpenAIUsage) {
	if dst == nil {
		return
	}
	if src.InputTokens > 0 {
		dst.InputTokens = src.InputTokens
	}
	if src.ImageInputTokens > 0 {
		dst.ImageInputTokens = src.ImageInputTokens
	}
	if src.ImageCacheReadTokens > 0 {
		dst.ImageCacheReadTokens = src.ImageCacheReadTokens
	}
	if src.OutputTokens > 0 {
		dst.OutputTokens = src.OutputTokens
	}
	mergeOpenAICacheCreationUsage(dst, src)
	if src.CacheReadInputTokens > 0 {
		dst.CacheReadInputTokens = src.CacheReadInputTokens
	}
	if src.ImageOutputTokens > 0 {
		dst.ImageOutputTokens = src.ImageOutputTokens
	}
}

func mergeOpenAICacheCreationUsage(dst *OpenAIUsage, src OpenAIUsage) {
	if src.cacheCreationInputTokensZero || src.CacheCreationInputTokens > 0 {
		dst.CacheCreationInputTokens = src.CacheCreationInputTokens
		dst.cacheCreationInputTokensZero = src.cacheCreationInputTokensZero
	}
	if src.cacheCreation5mTokensZero || src.CacheCreation5mTokens > 0 {
		dst.CacheCreation5mTokens = src.CacheCreation5mTokens
		dst.cacheCreation5mTokensZero = src.cacheCreation5mTokensZero
	}
	if src.cacheCreation1hTokensZero || src.CacheCreation1hTokens > 0 {
		dst.CacheCreation1hTokens = src.CacheCreation1hTokens
		dst.cacheCreation1hTokensZero = src.cacheCreation1hTokensZero
	}
	if src.cacheCreationTTLDetailsPresent || src.CacheCreation30mInputTokens > 0 || src.CacheCreation12hInputTokens > 0 {
		dst.CacheCreation30mInputTokens = src.CacheCreation30mInputTokens
		dst.CacheCreation12hInputTokens = src.CacheCreation12hInputTokens
		dst.cacheCreationTTLDetailsPresent = src.cacheCreationTTLDetailsPresent
	}
	if src.cacheCreationInputTokensZero {
		dst.CacheCreation5mTokens, dst.CacheCreation1hTokens = 0, 0
		dst.CacheCreation30mInputTokens, dst.CacheCreation12hInputTokens = 0, 0
		dst.cacheCreationTTLDetailsPresent = false
	}
}

func openAIUsageHasTokens(usage *OpenAIUsage) bool {
	return usage != nil && (usage.InputTokens > 0 || usage.ImageInputTokens > 0 ||
		usage.OutputTokens > 0 || usage.CacheCreationInputTokens > 0 ||
		usage.CacheReadInputTokens > 0 || usage.ImageOutputTokens > 0)
}

const openAIMissingUsageLogInterval = time.Minute

type openAIMissingUsageLogSampler struct {
	total      atomic.Uint64
	suppressed atomic.Uint64
	lastLog    atomic.Int64
}

var openAIMissingUsageSampler openAIMissingUsageLogSampler

func (s *openAIMissingUsageLogSampler) sample(now time.Time) (logNow bool, total uint64, suppressed uint64) {
	total = s.total.Add(1)
	nowNanos := now.UnixNano()
	for {
		last := s.lastLog.Load()
		if last != 0 && nowNanos-last < int64(openAIMissingUsageLogInterval) {
			s.suppressed.Add(1)
			return false, total, 0
		}
		if s.lastLog.CompareAndSwap(last, nowNanos) {
			return true, total, s.suppressed.Swap(0)
		}
	}
}

func logOpenAISuccessMissingUsage(ctx context.Context, c *gin.Context, account *Account, resp *http.Response, usage *OpenAIUsage, terminalEvent string, clientDisconnected bool) {
	if resp == nil || resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices || openAIUsageHasTokens(usage) {
		return
	}
	terminalEvent = strings.TrimSpace(terminalEvent)
	if terminalEvent != "response.completed" && terminalEvent != "response.done" && terminalEvent != "[DONE]" && terminalEvent != "json" {
		return
	}
	logNow, total, suppressed := openAIMissingUsageSampler.sample(time.Now())
	if !logNow {
		return
	}
	accountID := int64(0)
	accountType := ""
	if account != nil {
		accountID = account.ID
		accountType = string(account.Type)
	}
	inboundEndpoint := ""
	if c != nil && c.Request != nil && c.Request.URL != nil {
		inboundEndpoint = c.Request.URL.Path
	}
	logger.FromContext(ctx).With(
		zap.String("component", "service.openai_gateway"),
		zap.Int64("account_id", accountID),
		zap.String("account_type", accountType),
		zap.String("inbound_endpoint", inboundEndpoint),
		zap.String("upstream_request_id", strings.TrimSpace(resp.Header.Get("x-request-id"))),
		zap.Int("upstream_status_code", resp.StatusCode),
		zap.String("terminal_event", terminalEvent),
		zap.Bool("client_disconnected", clientDisconnected),
		zap.Uint64("missing_usage_total", total),
		zap.Uint64("suppressed_since_last", suppressed),
	).Warn("openai_usage.success_missing_usage")
}

func extractOpenAIUsageFromJSONBytes(body []byte) (OpenAIUsage, bool) {
	return extractOpenAIUsageFromJSONBytesWithPreference(body, false)
}

func extractOpenAIChatUsageFromJSONBytes(body []byte) (OpenAIUsage, bool) {
	return extractOpenAIUsageFromJSONBytesWithPreference(body, true)
}

func extractOpenAIUsageFromJSONBytesWithPreference(body []byte, preferChatFields bool) (OpenAIUsage, bool) {
	if len(body) == 0 {
		return OpenAIUsage{}, false
	}
	if !bytes.Contains(body, []byte(`"usage"`)) && !bytes.Contains(body, []byte(`\u`)) {
		return OpenAIUsage{}, false
	}
	if !validJSON(body) {
		return OpenAIUsage{}, false
	}
	root := parseRawJSONView(body)
	mayHaveImageUsage := bytes.Contains(body, []byte("tool_usage")) || bytes.Contains(body, []byte(`\u`))
	mayBeChatObject := !preferChatFields && (bytes.Contains(body, chatUsageObjectChatCompletionSubBytes) || bytes.Contains(body, []byte(`\u`)))
	rootPreferChat := preferChatFields || (mayBeChatObject && isChatCompletionObjectType(root.Get("object").String()))
	// 部分 OpenAI 兼容上游（例如 Cline API）会将标准响应包在 data 字段中：
	// {"data":{"choices": [...], "usage": {...}}, "success":true}。
	// 按优先级先保留原有路径，再尝试兼容层 data 包装，
	// 避免同步请求能正常返回但用量被静默记录为 0。
	if usage, ok := openAIUsageFromGJSONWithPreference(root.Get("usage"), rootPreferChat); ok {
		if mayHaveImageUsage {
			mergeHostedImageGenToolUsage(root.Get("tool_usage.image_gen"), &usage)
		}
		return usage, true
	}
	if resp := root.Get("response"); resp.IsObject() {
		if usage, ok := openAIUsageFromGJSONWithPreference(resp.Get("usage"), preferChatFields); ok {
			if mayHaveImageUsage {
				mergeHostedImageGenToolUsage(resp.Get("tool_usage.image_gen"), &usage)
			}
			return usage, true
		}
	}
	if data := root.Get("data"); data.IsObject() {
		dataPreferChat := rootPreferChat || (mayBeChatObject && isChatCompletionObjectType(data.Get("object").String()))
		if usage, ok := openAIUsageFromGJSONWithPreference(data.Get("usage"), dataPreferChat); ok {
			if mayHaveImageUsage {
				mergeHostedImageGenToolUsage(data.Get("tool_usage.image_gen"), &usage)
			}
			return usage, true
		}
		if resp := data.Get("response"); resp.IsObject() {
			if usage, ok := openAIUsageFromGJSONWithPreference(resp.Get("usage"), preferChatFields); ok {
				if mayHaveImageUsage {
					mergeHostedImageGenToolUsage(resp.Get("tool_usage.image_gen"), &usage)
				}
				return usage, true
			}
		}
	}
	return OpenAIUsage{}, false
}

// openAIResponsesCompletedEventIsEmpty reports whether a response.completed /
// response.done SSE payload carries no usage, no error and no output items.
// The accumulated usage is consulted too, because OpenAI may deliver usage on
// an earlier event. An empty terminal event after a stream with no semantic
// output is treated as a silent upstream refusal (issue #5009).
func openAIResponsesCompletedEventIsEmpty(data []byte, usage *OpenAIUsage) bool {
	return openAIResponsesCompletedFrameIsEmpty(parseOpenAISSEDataFrame(data, ""), usage)
}

func openAIResponsesCompletedFrameIsEmpty(frame openAISSEDataFrame, usage *OpenAIUsage) bool {
	if !frame.validJSON {
		return false
	}
	if usage != nil && (usage.InputTokens > 0 || usage.OutputTokens > 0 ||
		usage.ImageInputTokens > 0 || usage.ImageOutputTokens > 0 ||
		usage.CacheCreationInputTokens > 0 || usage.CacheReadInputTokens > 0) {
		return false
	}
	if frame.root.Get("usage").Exists() || frame.root.Get("response.usage").Exists() {
		return false
	}
	if frame.root.Get("error").Exists() || frame.root.Get("response.error").Exists() {
		return false
	}
	if output := frame.root.Get("response.output"); output.Exists() && output.IsArray() && len(output.Array()) > 0 {
		return false
	}
	return true
}

func mergeHostedImageGenToolUsage(imageGen gjson.Result, usage *OpenAIUsage) {
	if !imageGen.Exists() || !imageGen.IsObject() {
		return
	}
	if usage.ImageOutputTokens == 0 {
		if v := imageGen.Get("output_tokens_details.image_tokens").Int(); v > 0 {
			usage.ImageOutputTokens = int(v)
		}
	}
	if usage.ImageInputTokens == 0 {
		if v := imageGen.Get("input_tokens_details.image_tokens").Int(); v > 0 {
			usage.ImageInputTokens = int(v)
		}
	}
}

func extractOpenAIResponseIDFromJSONBytes(body []byte) string {
	return extractOpenAIResponseIDFromSSEFrame(parseOpenAISSEDataFrame(body, ""))
}

func extractOpenAIResponseIDFromSSEFrame(frame openAISSEDataFrame) string {
	if !frame.validJSON {
		return ""
	}
	if id := strings.TrimSpace(frame.root.Get("id").String()); id != "" {
		return id
	}
	return strings.TrimSpace(frame.root.Get("response.id").String())
}

const openAIHTTPResponseOwnerContextKey = "openai_http_response_owner"

type openAIHTTPResponseOwner struct {
	userID   int64
	apiKeyID int64
}

// SetOpenAIHTTPResponseOwner marks the authenticated downstream owner whose
// successful Responses IDs may be used for later HTTP continuations.
func SetOpenAIHTTPResponseOwner(c *gin.Context, userID, apiKeyID int64) {
	if c == nil || userID <= 0 || apiKeyID <= 0 {
		return
	}
	c.Set(openAIHTTPResponseOwnerContextKey, openAIHTTPResponseOwner{userID: userID, apiKeyID: apiKeyID})
}

// ValidateOpenAIHTTPResponseOwner authorizes a continuation by downstream
// tenant. API key identity is retained in the binding, while keys owned by the
// same user remain interoperable.
func (s *OpenAIGatewayService) ValidateOpenAIHTTPResponseOwner(
	ctx context.Context,
	groupID int64,
	responseID string,
	userID, apiKeyID int64,
) (bool, error) {
	if s == nil || strings.TrimSpace(responseID) == "" || userID <= 0 || apiKeyID <= 0 {
		return false, nil
	}
	ownerUserID, ownerAPIKeyID, found, err := s.getOpenAIWSStateStore().GetHTTPResponseOwner(ctx, groupID, responseID)
	if err != nil || !found {
		return false, err
	}
	return ownerUserID == userID || (ownerUserID <= 0 && ownerAPIKeyID == apiKeyID), nil
}

// BindOpenAIHTTPResponseOwner records an HTTP continuation owner independently
// from the upstream account selected for that response.
func (s *OpenAIGatewayService) BindOpenAIHTTPResponseOwner(
	ctx context.Context,
	groupID int64,
	responseID string,
	userID, apiKeyID int64,
) error {
	if s == nil {
		return nil
	}
	return s.getOpenAIWSStateStore().BindHTTPResponseOwner(
		ctx, groupID, responseID, userID, apiKeyID, s.openAIWSResponseStickyTTL(),
	)
}

const openAIResponseBindAsyncLimit = 512

// EnableAsyncResponseBinding enables bounded non-blocking Redis persistence for
// post-stream HTTP response-id affinity writes after the local in-process maps
// have been updated synchronously. Intended for production Wire bootstrap so
// cross-region Redis RTTs do not delay HTTP/2 END_STREAM after response.completed.
func (s *OpenAIGatewayService) EnableAsyncResponseBinding() {
	if s == nil {
		return
	}
	s.responseBindMu.Lock()
	defer s.responseBindMu.Unlock()
	if s.responseBindStopped {
		return
	}
	if s.responseBindAsyncSem == nil {
		s.responseBindAsyncSem = make(chan struct{}, openAIResponseBindAsyncLimit)
	}
}

func (s *OpenAIGatewayService) dispatchAsyncResponseBind(fn func()) bool {
	if s == nil || fn == nil {
		return false
	}
	s.responseBindMu.RLock()
	sem := s.responseBindAsyncSem
	stopped := s.responseBindStopped
	if sem != nil && !stopped {
		select {
		case sem <- struct{}{}:
			s.responseBindWG.Add(1)
			s.responseBindMu.RUnlock()
			go func() {
				defer s.responseBindWG.Done()
				defer func() { <-sem }()
				fn()
			}()
			return true
		default:
		}
	}
	s.responseBindMu.RUnlock()
	return false
}

// DrainAsyncResponseBindings stops admitting new asynchronous response-binding
// goroutines and waits for already-admitted Redis writes to complete, bounded
// by ctx so graceful shutdown flushes affinity writes before Redis closes.
func (s *OpenAIGatewayService) DrainAsyncResponseBindings(ctx context.Context) {
	if s == nil {
		return
	}
	s.responseBindMu.Lock()
	s.responseBindStopped = true
	s.responseBindMu.Unlock()

	done := make(chan struct{})
	go func() {
		s.responseBindWG.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *OpenAIGatewayService) openAIResponseStickyTTLForContext(c *gin.Context) time.Duration {
	ttl := s.openAIWSResponseStickyTTL()
	if hasOpenAIExtendedResponseStickyContext(c) && ttl < openAIPersistentResponseStickyTTL {
		return openAIPersistentResponseStickyTTL
	}
	return ttl
}

func (s *OpenAIGatewayService) bindHTTPResponseAccount(ctx context.Context, c *gin.Context, account *Account, responseID string) {
	if s == nil || account == nil || account.ID <= 0 {
		return
	}
	responseID = strings.TrimSpace(responseID)
	if responseID == "" {
		return
	}
	store := s.getOpenAIWSStateStore()
	if store == nil {
		return
	}
	// The client may close the stream immediately after receiving its terminal
	// event, canceling the request context before these durable affinity writes
	// run. Preserve request values, but give all Redis writes one bounded budget
	// independent of the downstream connection lifecycle.
	bindBaseCtx := context.Background()
	if ctx != nil {
		bindBaseCtx = context.WithoutCancel(ctx)
	}

	groupID := getOpenAIGroupIDFromContext(c)
	ttl := s.openAIResponseStickyTTLForContext(c)
	var ownerUserID, ownerAPIKeyID int64
	if c != nil {
		if rawOwner, ok := c.Get(openAIHTTPResponseOwnerContextKey); ok {
			if owner, ok := rawOwner.(openAIHTTPResponseOwner); ok && owner.userID > 0 && owner.apiKeyID > 0 {
				ownerUserID = owner.userID
				ownerAPIKeyID = owner.apiKeyID
			}
		}
	}

	if batchBinder, ok := store.(openAIHTTPResponseLocalBatchBinder); ok {
		persist := batchBinder.BindHTTPResponseAccountAndOwnerLocal(groupID, responseID, account.ID, ownerUserID, ownerAPIKeyID, ttl)
		if persist == nil {
			return
		}
		accountID := account.ID
		runPersist := func() {
			bindCtx, cancel := context.WithTimeout(bindBaseCtx, openAIWSStateStoreRedisTimeout)
			defer cancel()
			logOpenAIWSBindResponseAccountWarn(groupID, accountID, responseID, persist(bindCtx))
		}
		if s.dispatchAsyncResponseBind(runPersist) {
			return
		}
		runPersist()
		return
	}

	bindCtx, cancel := context.WithTimeout(bindBaseCtx, openAIWSStateStoreRedisTimeout)
	defer cancel()
	logOpenAIWSBindResponseAccountWarn(groupID, account.ID, responseID, store.BindResponseAccount(bindCtx, groupID, responseID, account.ID, ttl))
	if ownerUserID > 0 && ownerAPIKeyID > 0 {
		if err := store.BindHTTPResponseOwner(bindCtx, groupID, responseID, ownerUserID, ownerAPIKeyID, ttl); err != nil {
			logger.L().Warn(
				"openai.http_bind_response_owner_failed",
				zap.Int64("group_id", groupID),
				zap.Int64("account_id", account.ID),
				zap.Int64("user_id", ownerUserID),
				zap.Int64("api_key_id", ownerAPIKeyID),
				zap.String("response_id", truncateOpenAIWSLogValue(responseID, openAIWSIDValueMaxLen)),
				zap.Error(err),
			)
		}
	}
}

func openAIUsageFromGJSON(value gjson.Result) (OpenAIUsage, bool) {
	return openAIUsageFromGJSONWithPreference(value, false)
}

func openAIUsageFromChatGJSON(value gjson.Result) (OpenAIUsage, bool) {
	return openAIUsageFromGJSONWithPreference(value, true)
}

func openAIUsageFromGJSONWithPreference(value gjson.Result, preferChatFields bool) (OpenAIUsage, bool) {
	if !value.Exists() || !value.IsObject() {
		return OpenAIUsage{}, false
	}
	var inputTokens, outputTokens int
	if preferChatFields {
		inputTokens = clampNonNegativeInt(int(value.Get("prompt_tokens").Int()))
		if inputTokens == 0 {
			inputTokens = clampNonNegativeInt(int(value.Get("input_tokens").Int()))
		}
		outputTokens = clampNonNegativeInt(int(value.Get("completion_tokens").Int()))
		if outputTokens == 0 {
			outputTokens = clampNonNegativeInt(int(value.Get("output_tokens").Int()))
		}
	} else {
		inputTokens = clampNonNegativeInt(int(value.Get("input_tokens").Int()))
		if inputTokens == 0 {
			inputTokens = clampNonNegativeInt(int(value.Get("prompt_tokens").Int()))
		}
		outputTokens = clampNonNegativeInt(int(value.Get("output_tokens").Int()))
		if outputTokens == 0 {
			outputTokens = clampNonNegativeInt(int(value.Get("completion_tokens").Int()))
		}
	}
	// xAI reports visible output separately from reasoning_tokens; OpenAI
	// folds reasoning into completion/output. Use total_tokens to tell them apart.
	reasoningTokens := max(int(firstPositiveGJSONInt(
		value.Get("completion_tokens_details.reasoning_tokens"),
		value.Get("output_tokens_details.reasoning_tokens"),
	)), 0)
	if reasoningTokens > 0 {
		totalTokens := value.Get("total_tokens").Int()
		if totalTokens < 0 {
			totalTokens = 0
		}
		outputTokens = clampNonNegativeInt(int(xai.IncludeIndependentReasoningTokens(
			int64(inputTokens), int64(outputTokens), totalTokens, int64(reasoningTokens),
		)))
	}
	cacheReadTokens := clampNonNegativeInt(openAICacheReadTokensFromUsageWithPreference(value, preferChatFields))
	cacheCreationTokens, cacheCreationPresent := apicompat.CacheCreationTokensFromUsageWithPreference(value, preferChatFields)
	cacheCreationTokens = clampNonNegativeInt(cacheCreationTokens)
	cache30m, cache12h, cacheTTLPresent := openAICacheCreationTTLTokensFromUsageWithPreference(value, cacheCreationTokens, preferChatFields)
	cache30m = clampNonNegativeInt(cache30m)
	cache12h = clampNonNegativeInt(cache12h)
	var imageOutputTokens, imageInputTokens int
	if preferChatFields {
		imageOutputTokens = clampNonNegativeInt(firstPositiveGJSONInt(
			value.Get("completion_tokens_details.image_tokens"),
			value.Get("output_tokens_details.image_tokens"),
		))
		imageInputTokens = clampNonNegativeInt(firstPositiveGJSONInt(
			value.Get("prompt_tokens_details.image_tokens"),
			value.Get("input_tokens_details.image_tokens"),
		))
	} else {
		imageOutputTokens = clampNonNegativeInt(int(value.Get("output_tokens_details.image_tokens").Int()))
		if imageOutputTokens == 0 {
			imageOutputTokens = clampNonNegativeInt(int(value.Get("completion_tokens_details.image_tokens").Int()))
		}
		// 图片输入 token（如 gpt-image-2 的 /v1/images/edits 带图请求），
		// 上游在 input_tokens_details.image_tokens 单独回传，用于图/文输入分价计费。
		// 普通文本请求该字段为 0，走原路径行为不变。
		imageInputTokens = clampNonNegativeInt(firstPositiveGJSONInt(
			value.Get("input_tokens_details.image_tokens"),
			value.Get("prompt_tokens_details.image_tokens"),
		))
	}
	return OpenAIUsage{
		InputTokens:                    inputTokens,
		ImageInputTokens:               imageInputTokens,
		OutputTokens:                   outputTokens,
		CacheCreationInputTokens:       cacheCreationTokens,
		CacheCreation5mTokens:          max(int(value.Get("cache_creation.ephemeral_5m_input_tokens").Int()), 0),
		CacheCreation1hTokens:          max(int(value.Get("cache_creation.ephemeral_1h_input_tokens").Int()), 0),
		CacheCreation30mInputTokens:    cache30m,
		CacheCreation12hInputTokens:    cache12h,
		cacheCreationInputTokensZero:   cacheCreationPresent && cacheCreationTokens == 0,
		cacheCreation5mTokensZero:      value.Get("cache_creation.ephemeral_5m_input_tokens").Exists() && value.Get("cache_creation.ephemeral_5m_input_tokens").Int() <= 0,
		cacheCreation1hTokensZero:      value.Get("cache_creation.ephemeral_1h_input_tokens").Exists() && value.Get("cache_creation.ephemeral_1h_input_tokens").Int() <= 0,
		cacheCreationTTLDetailsPresent: cacheTTLPresent,
		CacheReadInputTokens:           cacheReadTokens,
		ImageOutputTokens:              imageOutputTokens,
	}, true
}

// openAICacheReadTokensFromUsage 单遍扫描 usage 顶层键提取缓存命中 token 数，
// 零额外切片分配且不重复扫描 JSON：
//  1. 嵌套 input_tokens_details.cached_tokens / prompt_tokens_details.cached_tokens 优先（即使显式为 0）；
//  2. 顶层回退按 cache_read_input_tokens > cache_read_tokens > cached_tokens > prompt_cache_hit_tokens（DeepSeek）取首个正值。
func openAICacheReadTokensFromUsage(value gjson.Result) int {
	return openAICacheReadTokensFromUsageWithPreference(value, false)
}

func openAICacheReadTokensFromUsageWithPreference(value gjson.Result, preferChatFields bool) int {
	if !value.IsObject() {
		return 0
	}
	var (
		hasInputNested, hasPromptNested bool
		inputNested, promptNested       int
		seenInputDetails                bool
		seenPromptDetails               bool
		seenCacheReadInput              bool
		seenCacheRead                   bool
		seenCached                      bool
		seenPromptCacheHit              bool
		cacheReadInput                  int
		cacheRead                       int
		cached                          int
		promptCacheHit                  int
	)
	value.ForEach(func(key, v gjson.Result) bool {
		switch key.Str {
		case "input_tokens_details":
			if !seenInputDetails {
				seenInputDetails = true
				if nested := v.Get("cached_tokens"); nested.Exists() {
					hasInputNested = true
					inputNested = max(int(nested.Int()), 0)
					if !preferChatFields {
						return false // 最高优先级，立即提前结束扫描
					}
				}
			}
		case "prompt_tokens_details":
			if !seenPromptDetails {
				seenPromptDetails = true
				if nested := v.Get("cached_tokens"); nested.Exists() {
					hasPromptNested = true
					promptNested = max(int(nested.Int()), 0)
					if preferChatFields {
						return false // Chat Completions 路径以 prompt_tokens_details 为最高优先级
					}
				}
			}
		case "cache_read_input_tokens":
			if !seenCacheReadInput {
				seenCacheReadInput = true
				cacheReadInput = int(v.Int())
			}
		case "cache_read_tokens":
			if !seenCacheRead {
				seenCacheRead = true
				cacheRead = int(v.Int())
			}
		case "cached_tokens":
			if !seenCached {
				seenCached = true
				cached = int(v.Int())
			}
		case "prompt_cache_hit_tokens":
			// DeepSeek：prompt_tokens = prompt_cache_hit_tokens + prompt_cache_miss_tokens
			if !seenPromptCacheHit {
				seenPromptCacheHit = true
				promptCacheHit = int(v.Int())
			}
		}
		return true
	})

	if preferChatFields {
		if hasPromptNested {
			return promptNested
		}
		if hasInputNested {
			return inputNested
		}
	} else {
		if hasInputNested {
			return inputNested
		}
		if hasPromptNested {
			return promptNested
		}
	}
	if cacheReadInput > 0 {
		return cacheReadInput
	}
	if cacheRead > 0 {
		return cacheRead
	}
	if cached > 0 {
		return cached
	}
	if promptCacheHit > 0 {
		return promptCacheHit
	}
	return 0
}

func openAICacheCreationTokensFromUsage(value gjson.Result) int {
	tokens, _ := apicompat.CacheCreationTokensFromUsage(value)
	return tokens
}

// openAICacheCreationTTLTokensFromUsage 解析 OpenAI 原生缓存写入寿命明细：
// input_tokens_details.cache_write_tokens_details.ttl_30m_tokens / ttl_12h_tokens
// （兼容 prompt_tokens_details）。只有上游明确上报、且两桶之和等于聚合值时才采用；
// 缺失、部分或矛盾时返回 present=false，调用方保留聚合值走通用写入价。
func openAICacheCreationTTLTokensFromUsageWithPreference(value gjson.Result, aggregate int, preferChatFields bool) (int, int, bool) {
	var paths [2]string
	if preferChatFields {
		paths = [2]string{"prompt_tokens_details", "input_tokens_details"}
	} else {
		paths = [2]string{"input_tokens_details", "prompt_tokens_details"}
	}
	for _, path := range paths {
		details := value.Get(path + ".cache_write_tokens_details")
		if !details.Exists() {
			continue
		}
		short, long := details.Get("ttl_30m_tokens"), details.Get("ttl_12h_tokens")
		if short.Type != gjson.Number || long.Type != gjson.Number {
			return 0, 0, false
		}
		a, b := short.Int(), long.Int()
		if a < 0 || b < 0 || float64(a) != short.Float() || float64(b) != long.Float() ||
			a > int64(aggregate) || b != int64(aggregate)-a {
			return 0, 0, false
		}
		return int(a), int(b), true
	}
	return 0, 0, false
}

type openAINonStreamingOptions struct {
	convertGrokCompact bool
	bridgeSSE          bool
}

func (s *OpenAIGatewayService) handleNonStreamingResponse(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, originalModel, mappedModel string) (*openaiNonStreamingResult, error) {
	return s.handleNonStreamingResponseWithOptions(ctx, resp, c, account, originalModel, mappedModel, openAINonStreamingOptions{
		convertGrokCompact: account != nil && account.IsGrok() && isOpenAIResponsesCompactPath(c),
	})
}

func (s *OpenAIGatewayService) handleNonStreamingResponseWithOptions(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, originalModel, mappedModel string, opts openAINonStreamingOptions) (*openaiNonStreamingResult, error) {
	inspectSSE := isEventStreamResponse(resp.Header) || (account != nil && account.Type == AccountTypeOAuth)
	body, partialUsage, incompleteOutputTokens, hasTerminalOutput, err := readUpstreamResponseBodyWithBalanceGuard(ctx, resp, s.cfg, c, openAITooLargeError, inspectSSE)
	if errors.Is(err, errOpenAIUpstreamWaitLimit) && openAIStreamSilenceHasCompletedJSON(body) {
		err = nil
	}
	if err != nil {
		if isBalanceHoldTopUpError(err) {
			s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI responses buffered", err)
			if c != nil && c.Writer != nil && !c.Writer.Written() {
				status, errType, message := balanceHoldAbortClientError(err)
				writeResponsesError(c, status, errType, message)
			}
			if partialUsage == nil {
				partialUsage = &OpenAIUsage{}
			}
			return &openaiNonStreamingResult{
				OpenAIUsage:            partialUsage,
				usage:                  partialUsage,
				incompleteOutputTokens: incompleteOutputTokens,
				hasFinalOutput:         hasTerminalOutput,
				balanceAborted:         true,
			}, err
		}
		if errors.Is(err, errOpenAIUpstreamWaitLimit) {
			if openAIStreamSilenceHasSuccessfulTerminal(body) {
				return s.handleSSEToJSONWithOptions(resp, c, account, body, originalModel, mappedModel, opts)
			}
			writeOpenAIStreamSilenceError(c, opts.bridgeSSE || isOpenAISSEStreamCommitted(c))
			usage := s.openAIStreamSilenceUsage(body)
			return &openaiNonStreamingResult{OpenAIUsage: &usage, usage: &usage, nonBillableUpstreamError: true}, openAIStreamSilenceError(err)
		}
		if partialUsage != nil || incompleteOutputTokens > 0 {
			return &openaiNonStreamingResult{
				OpenAIUsage:            partialUsage,
				usage:                  partialUsage,
				incompleteOutputTokens: incompleteOutputTokens,
				hasFinalOutput:         hasTerminalOutput,
			}, err
		}
		return nil, err
	}
	s.cacheDeepSeekNativeReasoningBody(c, account, body)
	if upstreamFinancialFailureEnvelope(body) {
		defer GuardUpstreamFinancialError(c, 0, body)()
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	if bodyHasSSEFraming(body) {
		observeOpenAISSEBody(observer, string(body))
	} else {
		observer.ObserveOpenAI(body, strings.TrimSpace(gjson.GetBytes(body, "type").String()))
	}

	// bodyLooksLikeSSE is a line-level heuristic: real SSE framing requires
	// "data:"/"event:" field names at the very start of a physical line. A
	// plain bytes.Contains scan would also match ordinary JSON responses
	// whose string content merely echoes the literal text "data:" or
	// "event:" (e.g. compact tool output), causing those JSON bodies to be
	// misrouted into handleSSEToJSON and lose their usage accounting.
	bodyLooksLikeSSE := bodyHasSSEFraming(body)
	// Some OpenAI-compatible upstreams return SSE for stream=false, while
	// others attach an SSE Content-Type to a complete JSON document. Prefer the
	// actual body shape when it is valid JSON; this preserves usage accounting
	// and prevents returning a JSON document with an SSE media type.
	if isEventStreamResponse(resp.Header) && (!gjson.ValidBytes(body) || bodyLooksLikeSSE) {
		return s.handleSSEToJSONWithOptions(resp, c, account, body, originalModel, mappedModel, opts)
	}

	// For OAuth accounts, also fall back to a body-content heuristic because
	// the upstream may omit the Content-Type header while still sending SSE.
	// This heuristic is NOT applied to API-key accounts to avoid false
	// positives on JSON responses that coincidentally contain "data:" or
	// "event:" in their text content.
	if account.Type == AccountTypeOAuth && bodyLooksLikeSSE {
		return s.handleSSEToJSONWithOptions(resp, c, account, body, originalModel, mappedModel, opts)
	}
	if refusalErr := s.writeGrokModerationRefusalProtocolError(resp, c, account, body); refusalErr != nil {
		return nil, refusalErr
	}
	if opts.convertGrokCompact && !bodyLooksLikeSSE {
		converted, convertErr := convertGrokResponseToOpenAICompact(body)
		if convertErr != nil {
			if parsedUsage, parsed := extractOpenAIUsageFromJSONBytes(InjectResponsesCacheCreation(body, resp.Header)); parsed {
				usageCopy := parsedUsage
				applyMSHCacheWriteBucketsToOpenAIUsage(&usageCopy, resp.Header)
				return &openaiNonStreamingResult{
					OpenAIUsage: &usageCopy,
					usage:       &usageCopy,
					responseID:  extractOpenAIResponseIDFromJSONBytes(body),
				}, fmt.Errorf("convert Grok compact response: %w", convertErr)
			}
			return nil, fmt.Errorf("convert Grok compact response: %w", convertErr)
		}
		body = converted
	}

	nonBillableUpstreamError := openAIBufferedUpstreamError(gjson.ParseBytes(body), "") || resp.StatusCode >= http.StatusBadRequest
	if nonBillableUpstreamError {
		// Preserve a provider rejection even if usage validation discards this round.
		observeDeepSeekHostedUpstreamEvent(ctx, "error")
	}
	usageValue, usageOK := extractOpenAIUsageFromJSONBytes(InjectResponsesCacheCreation(body, resp.Header))
	if !usageOK {
		if bodyLooksLikeSSE {
			return s.handleSSEToJSONWithOptions(resp, c, account, body, originalModel, mappedModel, opts)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c != nil && c.Request != nil {
			if err := c.Request.Context().Err(); err != nil {
				return nil, err
			}
		}
		if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices && account != nil && !IsResponseCommitted(c) {
			if isResponsesAgentTaskUnavailableIncompleteJSON(gjson.ParseBytes(body)) {
				s.RecordOpenAISIWCAgentTaskUnavailable(ctx, account)
				message := s.recordOpenAIStreamUpstreamError(c, account, false,
					resp.Header.Get("x-request-id"), "failover", nil, "upstream response incomplete: agent_task_unavailable")
				errorBody, _ := json.Marshal(gin.H{"error": gin.H{"type": "upstream_error", "message": message}})
				return nil, &UpstreamFailoverError{
					StatusCode:             http.StatusBadGateway,
					ResponseBody:           errorBody,
					ResponseHeaders:        resp.Header.Clone(),
					RetryableOnSameAccount: false,
					RequestScopedTransient: true,
					Scope:                  GatewayFailureScopeRequest,
				}
			}
			// Invalid JSON or missing usage is not evidence of credential failure.
			// Record a fixed error without classifying or retaining arbitrary body text.
			message := s.recordOpenAIStreamUpstreamError(c, account, false,
				resp.Header.Get("x-request-id"), "failover", nil, "parse response: invalid json response")
			errorBody, _ := json.Marshal(gin.H{"error": gin.H{"type": "upstream_error", "message": message}})
			return nil, &UpstreamFailoverError{
				StatusCode:             http.StatusBadGateway,
				ResponseBody:           errorBody,
				ResponseHeaders:        resp.Header.Clone(),
				RetryableOnSameAccount: account.IsPoolMode() && account.IsPoolModeRetryableStatus(http.StatusBadGateway),
				RequestScopedTransient: true,
				Scope:                  GatewayFailureScopeRequest,
			}
		}
		return nil, fmt.Errorf("parse response: invalid json response")
	}
	usage := &usageValue
	evictStickySession := false
	if !nonBillableUpstreamError {
		parsedResp := gjson.ParseBytes(body)
		if isResponsesContentFilterIncompleteJSON(parsedResp) {
			usage.Refusal = true
		}
		if isResponsesAgentTaskUnavailableIncompleteJSON(parsedResp) &&
			usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			nonBillableUpstreamError = true
			evictStickySession = true
			s.RecordOpenAISIWCAgentTaskUnavailable(ctx, account)
		}
		if !nonBillableUpstreamError && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			if deliveredOut := estimateOpenAIResponsesNonStreamOutputTokens(body); deliveredOut > 0 {
				modelMax := resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel)
				clamped, _ := clampIncompleteOutputTokens(deliveredOut, resolveIncompleteOutputTokenCap(0, modelMax))
				if clamped > 0 {
					usage.OutputTokens = clamped
				}
			}
		}
	}
	logOpenAISuccessMissingUsage(ctx, c, account, resp, usage, "json", false)
	MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, body, resp.Header.Get("x-request-id"))

	// Replace model in response if needed
	if originalModel != mappedModel {
		body = s.replaceModelInResponseBody(body, mappedModel, originalModel)
	}
	if account != nil && account.Platform == PlatformDeepseek && s.deepSeekResponseCompatEnabled() {
		body = rewriteDeepSeekResponseBody(c, body)
	}
	body, err = restoreGrokResponsesClientToolPayload(c, body)
	if err != nil {
		return nil, fmt.Errorf("restore Grok Responses client tool response: %w", err)
	}
	body, err = restoreOpenAIResponsesClientToolPayload(c, body)
	if err != nil {
		return nil, fmt.Errorf("restore OpenAI Responses client tool response: %w", err)
	}
	body, err = restoreOpenAIResponsesNamespacePayload(c, body)
	if err != nil {
		return nil, fmt.Errorf("restore OpenAI namespace response: %w", err)
	}
	body = restoreCodexToolNamesFromContext(c, body)
	body = InjectResponsesCacheCreation(body, resp.Header)
	if !nonBillableUpstreamError {
		s.observeOpenAICompactionResponseJSON(ctx, account, originalModel, mappedModel, body)
	}
	if sanitized, changed := sanitizeOpenAICompactionResponseJSONForClient(body); changed {
		body = sanitized
	}
	responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	s.reconcileOpenAIOutboundResponseHeaders(c.Writer.Header(), c, originalModel, mappedModel)
	if account != nil && account.Platform == PlatformKimi {
		if five, one, ok := parseCacheCreationBucketsFromJSONBytes(body); ok {
			writeSyntheticMSHCacheWriteHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter, five, one)
		}
	}
	// Codex 协议要求 /responses/compact JSON 响应携带 x-codex-turn-state
	// （codex-api/src/endpoint/compact.rs 从响应头捕获），显式回传。
	s.relayOpenAICodexTurnState(c, account, resp.Header)

	contentType := "application/json"
	if s.cfg != nil && !s.cfg.Security.ResponseHeaders.Enabled && !isEventStreamResponse(resp.Header) {
		if upstreamType := resp.Header.Get("Content-Type"); upstreamType != "" {
			contentType = upstreamType
		}
	}

	if !writeOpenAICompactSSEBridgeWithStream(c, resp.StatusCode, body, opts.bridgeSSE) {
		c.Writer.Header().Set("Content-Type", contentType)
		c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
	}

	searchCount := 0
	if openAINativeSearchBillingApplies(account) {
		searchCount = countNativeSearchCallsFromJSONBytes(body, openAINativeSearchSkipFunctionTools(c))
	}
	return &openaiNonStreamingResult{
		OpenAIUsage:               usage,
		usage:                     usage,
		responseID:                extractOpenAIResponseIDFromJSONBytes(body),
		imageCount:                countOpenAIResponseImageOutputsFromJSONBytes(body),
		imageOutputSizes:          collectOpenAIResponseImageOutputSizesFromJSONBytes(body),
		searchCount:               searchCount,
		nonBillableUpstreamError:  nonBillableUpstreamError,
		evictStickySession:        evictStickySession,
		observedVideoReadToolCall: !nonBillableUpstreamError && responseJSONContainsVideoReadToolCall(body),
	}, nil
}

func isEventStreamResponse(header http.Header) bool {
	contentType := strings.ToLower(header.Get("Content-Type"))
	return strings.Contains(contentType, "text/event-stream")
}

// bodyHasSSEFraming reports whether body contains genuine SSE framing by
// scanning for physical lines that begin with the "data:" or "event:"
// field names, per the SSE spec. Unlike a raw substring scan, this does not
// match when those strings only appear embedded inside JSON string values
// (e.g. "data: foo" quoted as part of an assistant text field), since such
// occurrences never start a physical line in a valid JSON encoding.
func bodyHasSSEFraming(body []byte) bool {
	for _, line := range bytes.Split(body, []byte("\n")) {
		line = bytes.TrimRight(line, "\r")
		if bytes.HasPrefix(line, []byte("data:")) || bytes.HasPrefix(line, []byte("event:")) {
			return true
		}
	}
	return false
}

func (s *OpenAIGatewayService) handleSSEToJSON(resp *http.Response, c *gin.Context, account *Account, body []byte, originalModel, mappedModel string) (*openaiNonStreamingResult, error) {
	return s.handleSSEToJSONWithOptions(resp, c, account, body, originalModel, mappedModel, openAINonStreamingOptions{
		convertGrokCompact: account != nil && account.IsGrok() && isOpenAIResponsesCompactPath(c),
	})
}

func (s *OpenAIGatewayService) handleSSEToJSONWithOptions(resp *http.Response, c *gin.Context, account *Account, body []byte, originalModel, mappedModel string, opts openAINonStreamingOptions) (*openaiNonStreamingResult, error) {
	return s.handleOpenAISSEToJSONCommonWithOptions(resp, c, account, body, originalModel, mappedModel, false, opts)
}

func (s *OpenAIGatewayService) handleOpenAISSEToJSONCommon(resp *http.Response, c *gin.Context, account *Account, body []byte, originalModel, mappedModel string, passthrough bool) (*openaiNonStreamingResult, error) {
	return s.handleOpenAISSEToJSONCommonWithOptions(resp, c, account, body, originalModel, mappedModel, passthrough, openAINonStreamingOptions{})
}

func (s *OpenAIGatewayService) handleOpenAISSEToJSONCommonWithOptions(resp *http.Response, c *gin.Context, account *Account, body []byte, originalModel, mappedModel string, passthrough bool, opts openAINonStreamingOptions) (*openaiNonStreamingResult, error) {
	bodyText := string(body)
	terminalType, terminalPayload, nonBillableUpstreamError := inspectOpenAIBufferedSSE(c.Request.Context(), bodyText)
	usage := s.parseSSEUsageFromBody(bodyText)
	if terminalType == "response.failed" || terminalType == "error" {
		if refusalErr := s.writeGrokModerationRefusalProtocolError(resp, c, account, terminalPayload); refusalErr != nil {
			return nil, refusalErr
		}
		msg := extractOpenAISSEErrorMessage(terminalPayload)
		if msg == "" {
			msg = "Upstream compact response failed"
		}
		if !opts.convertGrokCompact {
			if compactErr := newOpenAICompactFallbackSignal(c, terminalPayload, msg); compactErr != nil {
				return nil, compactErr
			}
		}
		if failoverErr := s.nonStreamingTerminalFailureFailover(c, resp, account, passthrough, terminalType, terminalPayload, msg, mappedModel); failoverErr != nil {
			return nil, failoverErr
		}
		if !markOpenAICyberPolicyEvent(c, terminalPayload, http.StatusOK, usage) {
			if !MarkClaudeSafeguardErrorForAccount(c, account, http.StatusOK, terminalPayload, nil, originalModel, mappedModel) {
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, terminalPayload, resp.Header.Get("x-request-id"))
			}
		}
		defer GuardUpstreamFinancialError(c, 0, terminalPayload)()
		var result *openaiNonStreamingResult
		if nonBillableUpstreamError && openAIUsageHasTokens(usage) {
			result = &openaiNonStreamingResult{
				OpenAIUsage: usage, usage: usage, nonBillableUpstreamError: true,
			}
		}
		return result, s.writeOpenAINonStreamingProtocolError(resp, c, account, terminalPayload, msg)
	}
	finalResponse, ok := extractCodexFinalResponse(bodyText)
	if opts.convertGrokCompact && ok && terminalType != "" && terminalType != "response.completed" && terminalType != "response.done" {
		finalResponse, ok = nil, false
	}

	shouldRemapModel := originalModel != mappedModel
	if passthrough {
		shouldRemapModel = originalModel != "" && mappedModel != "" && originalModel != mappedModel
	}

	if ok {
		if parsedUsage, parsed := extractOpenAIUsageFromJSONBytes(InjectResponsesCacheCreation(finalResponse, resp.Header)); parsed {
			*usage = parsedUsage
		}
		// When the terminal event has an empty output array, reconstruct
		// output from accumulated delta events so the client gets full content.
		// Never re-inject cleared text/thinking when upstream stopped on content_filter.
		// gjson Array() returns empty slice for null, missing, or empty arrays.
		if len(gjson.GetBytes(finalResponse, "output").Array()) == 0 && !isResponsesContentFilterIncompleteJSON(gjson.ParseBytes(finalResponse)) {
			if outputJSON, reconstructed := reconstructResponseOutputFromSSE(bodyText); reconstructed {
				if patched, err := sjson.SetRawBytes(finalResponse, "output", outputJSON); err == nil {
					finalResponse = patched
				}
			}
		}
		if opts.convertGrokCompact {
			converted, convertErr := convertGrokResponseToOpenAICompact(finalResponse)
			if convertErr != nil {
				applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
				return &openaiNonStreamingResult{
					OpenAIUsage: usage,
					usage:       usage,
					responseID:  extractOpenAIResponseIDFromJSONBytes(finalResponse),
				}, fmt.Errorf("convert Grok compact response: %w", convertErr)
			}
			finalResponse = converted
		}
		finalResponse = supplementCompactionItemFromSSE(c, finalResponse, bodyText)
		MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, finalResponse, resp.Header.Get("x-request-id"))
		body = finalResponse
		if shouldRemapModel {
			body = s.replaceModelInResponseBody(body, mappedModel, originalModel)
		}
		// Correct tool calls in final response
		body = s.correctToolCallsInResponseBody(body)
		restoredBody := body
		if passthrough {
			var restoreErr error
			restoredBody, restoreErr = restoreOpenAIResponsesNamespacePayload(c, restoredBody)
			if restoreErr != nil {
				return nil, fmt.Errorf("restore OpenAI passthrough namespace response: %w", restoreErr)
			}
		} else {
			var restoreErr error
			restoredBody, restoreErr = restoreGrokResponsesClientToolPayload(c, restoredBody)
			if restoreErr != nil {
				return nil, fmt.Errorf("restore Grok Responses client tool response: %w", restoreErr)
			}
			restoredBody, restoreErr = restoreOpenAIResponsesClientToolPayload(c, restoredBody)
			if restoreErr != nil {
				return nil, fmt.Errorf("restore OpenAI Responses client tool response: %w", restoreErr)
			}
			restoredBody, restoreErr = restoreOpenAIResponsesNamespacePayload(c, restoredBody)
			if restoreErr != nil {
				return nil, fmt.Errorf("restore OpenAI namespace response: %w", restoreErr)
			}
		}
		restoredBody = restoreCodexToolNamesFromContext(c, restoredBody)
		body = InjectResponsesCacheCreation(restoredBody, resp.Header)
	} else {
		if opts.convertGrokCompact {
			applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
			var rejectErr error
			if terminalType != "" {
				rejectErr = fmt.Errorf("convert Grok compact response: terminal event %s", terminalType)
			} else {
				rejectErr = fmt.Errorf("convert Grok compact response: missing terminal response")
			}
			return &openaiNonStreamingResult{
				OpenAIUsage: usage,
				usage:       usage,
				responseID:  extractOpenAIResponseIDFromJSONBytes(body),
			}, rejectErr
		}
		if shouldRemapModel {
			bodyText = s.replaceModelInSSEBody(bodyText, mappedModel, originalModel)
		}
		if passthrough {
			if sanitized, changed := sanitizeChatCompletionUsageSSEBodyIfChatObject(bodyText); changed {
				bodyText = sanitized
			}
		}
		body = []byte(bodyText)
	}
	applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
	evictStickySession := false
	if !nonBillableUpstreamError && usage != nil {
		if ok && terminalType == "response.incomplete" {
			parsedBody := gjson.ParseBytes(body)
			if isResponsesContentFilterIncompleteJSON(parsedBody) {
				usage.Refusal = true
			}
			if isResponsesAgentTaskUnavailableIncompleteJSON(parsedBody) &&
				usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
				nonBillableUpstreamError = true
				evictStickySession = true
				s.RecordOpenAISIWCAgentTaskUnavailable(c.Request.Context(), account)
			}
		}
		if !nonBillableUpstreamError && ok && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			if deliveredOut := estimateOpenAIResponsesNonStreamOutputTokens(body); deliveredOut > 0 {
				modelMax := resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel)
				clamped, _ := clampIncompleteOutputTokens(deliveredOut, resolveIncompleteOutputTokenCap(0, modelMax))
				if clamped > 0 {
					usage.OutputTokens = clamped
				}
			}
		}
	}

	if passthrough {
		writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	} else {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	s.reconcileOpenAIOutboundResponseHeaders(c.Writer.Header(), c, originalModel, mappedModel)
	if account != nil && account.Platform == PlatformKimi && ok {
		if five, one, parsed := parseCacheCreationBucketsFromJSONBytes(body); parsed {
			writeSyntheticMSHCacheWriteHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter, five, one)
		}
	}
	logOpenAISuccessMissingUsage(c.Request.Context(), c, account, resp, usage, terminalType, false)
	executedSearchCalls := 0
	if passthrough {
		if account != nil && account.Platform == PlatformDeepseek && s.deepSeekResponseCompatEnabled() {
			body = rewriteDeepSeekResponseBody(c, body)
			// 模型的 web_search tool_call 由网关执行一次，把结果直接交给客户端。
			// 不回填上游，所以这一轮不会再有第二次上游请求。
			if group, enabled := deepSeekSearchGroupEnabled(c, account); enabled {
				executed, calls, ok := s.applyDeepSeekSearchResults(c, account, group, body)
				if ok {
					body = executed
				}
				executedSearchCalls += calls
			}
		}
		if normalized, changed := normalizeFractionalCreatedAtForClient(body); changed {
			body = normalized
		}
	} else {
		s.relayOpenAICodexTurnState(c, account, resp.Header)
	}
	if !nonBillableUpstreamError {
		// Always observe the original upstream SSE body (in addition to the
		// extracted JSON when ok==true) so synthetic compaction emitted in
		// output_item.done is recorded even if response.completed omits it.
		s.observeOpenAICompactionSSEBody(c.Request.Context(), account, originalModel, mappedModel, []byte(bodyText))
	}
	if ok {
		if !nonBillableUpstreamError {
			s.observeOpenAICompactionResponseJSON(c.Request.Context(), account, originalModel, mappedModel, body)
		}
		if sanitized, changed := sanitizeOpenAICompactionResponseJSONForClient(body); changed {
			body = sanitized
		}
	} else {
		if sanitized, changed := sanitizeOpenAICompactionSSEBodyForClient(body); changed {
			body = sanitized
		}
	}

	contentType := "application/json; charset=utf-8"
	if !ok {
		contentType = resp.Header.Get("Content-Type")
		if contentType == "" {
			contentType = "text/event-stream"
		}
	}
	if !writeOpenAICompactSSEBridgeWithStream(c, resp.StatusCode, body, opts.bridgeSSE) {
		if !passthrough {
			c.Writer.Header().Set("Content-Type", contentType)
		}
		c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
	}

	searchCount := executedSearchCalls
	fixedToolBilling := executedSearchCalls > 0
	if !fixedToolBilling && openAINativeSearchBillingApplies(account) {
		searchCount = countNativeSearchCallsFromSSEBody(bodyText, openAINativeSearchSkipFunctionTools(c))
	}
	return &openaiNonStreamingResult{
		OpenAIUsage:               usage,
		usage:                     usage,
		nonBillableUpstreamError:  nonBillableUpstreamError,
		evictStickySession:        evictStickySession,
		responseID:                extractOpenAIResponseIDFromJSONBytes(body),
		imageCount:                countOpenAIImageOutputsFromSSEBody(bodyText),
		imageOutputSizes:          collectOpenAIImageOutputSizesFromSSEBody(bodyText),
		searchCount:               searchCount,
		fixedToolBilling:          fixedToolBilling,
		observedVideoReadToolCall: !nonBillableUpstreamError && (responseJSONContainsVideoReadToolCall(body) || responseSSEBodyContainsVideoReadToolCall([]byte(bodyText))),
	}, nil
}

// A provider's actual protocol status is required before a safety sentence can
// trigger the fixed refusal fee. Keep this error recognizable by the existing
// HTTP handler, which also persists the conversation block before settlement.
func grokModerationRefusalProtocolError(account *Account, payload []byte) error {
	if account == nil || !strings.EqualFold(strings.TrimSpace(account.Platform), PlatformGrok) {
		return nil
	}
	if !IsGrokModerationRefusalFailure(account.Platform, payload, nil) {
		return nil
	}
	return fmt.Errorf("%s %s", grokContentPolicyRejectionPrefix, extractOpenAISSEErrorMessage(payload))
}

// grokModerationRefusalProtocolErrorFromString is grokModerationRefusalProtocolError
// for callers holding the payload as a string: every non-Grok line returns
// before the payload is copied into a byte slice.
func grokModerationRefusalProtocolErrorFromString(account *Account, payload string) error {
	if account == nil || !strings.EqualFold(strings.TrimSpace(account.Platform), PlatformGrok) {
		return nil
	}
	return grokModerationRefusalProtocolError(account, []byte(payload))
}

func (s *OpenAIGatewayService) writeGrokModerationRefusalProtocolError(resp *http.Response, c *gin.Context, account *Account, payload []byte) error {
	refusalErr := grokModerationRefusalProtocolError(account, payload)
	if refusalErr == nil {
		return nil
	}
	setOpsUpstreamError(c, http.StatusForbidden, extractOpenAISSEErrorMessage(payload), truncateString(string(payload), 2048))
	MarkResponseCommitted(c)
	clientPayload := payload
	if ContextShouldRedactUpstreamErrors(c) || clientprivacy.HasVendorPromoBytes(payload) {
		clientPayload = clientprivacy.JSON(payload)
	}
	if isOpenAISSEStreamCommitted(c) {
		// A compact keepalive may already have committed HTTP 200. Compact any
		// already-framed SSE terminal event to a single data line, and wrap
		// non-streaming JSON refusals in a standard response.failed frame.
		eventType := strings.TrimSpace(gjson.GetBytes(clientPayload, "type").String())
		if eventType == "error" || eventType == "response.failed" {
			var compact bytes.Buffer
			if err := json.Compact(&compact, clientPayload); err == nil {
				_, _ = c.Writer.WriteString("event: " + eventType + "\ndata: " + compact.String() + "\n\n")
				c.Writer.Flush()
				return refusalErr
			}
		}
		clientMsg := ClientUpstreamErrorMessageForContext(c, sanitizeUpstreamErrorMessage(extractOpenAISSEErrorMessage(clientPayload)))
		if strings.TrimSpace(clientMsg) == "" {
			clientMsg = "Content violates usage policy"
		}
		writeOpenAICompactSSERequestScopedFailureEvent(c, http.StatusForbidden, "invalid_request_error", "content_policy_violation", clientMsg)
	} else {
		writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		c.Data(http.StatusForbidden, "application/json", clientPayload)
	}
	return refusalErr
}

// inspectOpenAIBufferedSSE retains the last unresolved provider failure. A later
// incomplete/cancelled terminal or EOF is not evidence that the request recovered.
func inspectOpenAIBufferedSSE(ctx context.Context, body string) (string, []byte, bool) {
	var terminalType string
	var terminalPayload, failurePayload []byte
	failureType := ""
	nonBillable := false
	forEachOpenAISSEFrame(body, func(eventType string, data []byte) {
		frame := parseOpenAISSEDataFrame(data, eventType)
		if openAIBufferedUpstreamError(frame.root, eventType) {
			nonBillable = true
			failureType = "error"
			if eventType == "response.failed" {
				failureType = eventType
			}
			failurePayload = append(failurePayload[:0], data...)
			observeDeepSeekHostedUpstreamEvent(ctx, "error")
		} else if eventType == "response.completed" || eventType == "response.done" {
			nonBillable = false
			failurePayload = nil
			observeDeepSeekHostedUpstreamEvent(ctx, eventType)
		}
		switch eventType {
		case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "error":
			terminalType, terminalPayload = eventType, append(terminalPayload[:0], data...)
		}
	})
	if failurePayload != nil {
		return failureType, failurePayload, nonBillable
	}
	return terminalType, terminalPayload, nonBillable
}

func extractOpenAISSETerminalEvent(body string) (string, []byte, bool) {
	var terminalType string
	var terminalPayload []byte
	forEachOpenAISSEFrame(body, func(eventType string, data []byte) {
		switch eventType {
		case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "error":
			terminalType = eventType
			terminalPayload = append([]byte(nil), data...)
		}
	})
	if terminalPayload != nil {
		return terminalType, terminalPayload, true
	}
	return "", nil, false
}

func extractOpenAISSEErrorMessageRaw(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	for _, path := range []string{"response.error.message", "error.message", "message"} {
		if msg := strings.TrimSpace(gjson.GetBytes(payload, path).String()); msg != "" {
			return msg
		}
	}
	return strings.TrimSpace(extractUpstreamErrorMessage(payload))
}

func extractOpenAISSEErrorMessage(payload []byte) string {
	return sanitizeUpstreamErrorMessage(extractOpenAISSEErrorMessageRaw(payload))
}

func buildOpenAIResponseFailedSSE(responseID, model string, source []byte, fallbackMessage string) string {
	return buildOpenAIResponseFailedSSEWithRedaction(responseID, model, source, fallbackMessage, true)
}

func buildOpenAIResponseFailedSSEForContext(c *gin.Context, responseID, model string, source []byte, fallbackMessage string) string {
	return buildOpenAIResponseFailedSSEWithRedaction(responseID, model, source, fallbackMessage, ContextShouldRedactUpstreamErrors(c))
}

func buildOpenAIResponseFailedSSEWithRedaction(responseID, model string, source []byte, fallbackMessage string, redact bool) string {

	if IsUpstreamFinancialError(0, source) || upstreamFinancialMessage(fallbackMessage) {
		source = nil
		fallbackMessage = UpstreamUnavailableMessage
	}
	responseID = strings.TrimSpace(responseID)
	if responseID == "" {
		responseID = "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	// 合成的 failed 帧同样写给客户端：容量降载码（server_is_overloaded / slow_down）
	// 会被 Codex 判为致命，须与透传路径一样改写为可重试码。调用方保留原始
	// bareErrorPayload 用于监控与账号状态判定，这里只影响下发内容。
	if rewritten, changed := sanitizeOpenAICapacityShedErrorCodeForClient(source); changed {
		source = rewritten
	}
	errorType := strings.TrimSpace(gjson.GetBytes(source, "error.type").String())
	if errorType == "" {
		errorType = strings.TrimSpace(gjson.GetBytes(source, "response.error.type").String())
	}
	code := strings.TrimSpace(gjson.GetBytes(source, "error.code").String())
	if code == "" {
		code = strings.TrimSpace(gjson.GetBytes(source, "response.error.code").String())
	}
	if code == "" {
		code = strings.TrimSpace(gjson.GetBytes(source, "code").String())
	}
	// 扁平顶层错误（如 {"type":"error","code":"server_is_overloaded","message":"..."}）
	// 未被嵌套 path 改写时，在此统一把容量降载码归一化为客户端可重试码。
	switch strings.ToLower(code) {
	case "server_is_overloaded", "slow_down", "policy_capacity_unavailable":
		code = openAICapacityShedRetryableClientCode
	}
	if code == "" {
		code = "upstream_error"
	}
	var message string
	if redact {
		message = extractOpenAISSEErrorMessage(source)
	} else {
		message = extractOpenAISSEErrorMessageRaw(source)
		if clientprivacy.HasVendorPromo(message) {
			message = sanitizeUpstreamErrorMessage(message)
		}
	}
	if openAIStreamHasUpstream524(source) {
		message = "Upstream request timed out (524)"
	}
	if message == "" {
		message = strings.TrimSpace(fallbackMessage)
		if !redact && clientprivacy.HasVendorPromo(message) {
			message = sanitizeUpstreamErrorMessage(message)
		}
	}
	if message == "" {
		message = "Upstream response failed"
	}
	errorBody := gin.H{"code": code, "message": message}
	if errorType != "" {
		errorBody["type"] = errorType
	}
	response := gin.H{
		"id":         responseID,
		"object":     "response",
		"created_at": time.Now().Unix(),
		"status":     "failed",
		"output":     []any{},
		"error":      errorBody,
	}
	if model = strings.TrimSpace(model); model != "" {
		response["model"] = model
	}
	payload, err := marshalOpenAIUpstreamJSON(gin.H{
		"type":            "response.failed",
		"sequence_number": gjson.GetBytes(source, "sequence_number").Int(),
		"response":        response,
	})
	if err != nil {
		// All values above are JSON primitives, so this is only a defensive fallback.
		payload = []byte(`{"type":"response.failed","sequence_number":0,"response":{"status":"failed","output":[],"error":{"code":"upstream_error","message":"Upstream response failed"}}}`)
	}
	if redact || clientprivacy.HasVendorPromoBytes(payload) {
		payload = clientprivacy.JSON(payload)
	}
	return "event: response.failed\ndata: " + string(payload) + "\n\n"
}

// stripOpenAISafetyReviewMisalignmentDetails removes cross-tenant safety-review
// details from OpenAI OAuth response.failed / error payloads while preserving
// stable status, code, and message. This runs unconditionally regardless of
// groups.redact_upstream_errors.
func stripOpenAISafetyReviewMisalignmentDetails(payload []byte) ([]byte, bool) {
	if len(payload) == 0 || (!bytes.Contains(payload, []byte("misalignment")) && !bytes.Contains(payload, []byte(`\u`))) {
		return payload, false
	}
	if !gjson.ValidBytes(payload) {
		return payload, false
	}
	updated := payload
	changed := false
	for _, path := range []string{"response.error.misalignment", "error.misalignment"} {
		if !gjson.GetBytes(updated, path).Exists() {
			continue
		}
		next, err := sjson.DeleteBytes(updated, path)
		if err != nil {
			return updated, changed
		}
		updated = next
		changed = true
	}
	return updated, changed
}

func sanitizeOpenAIResponseFailedEventForClient(payload []byte, eventType string, clientOutputStarted bool) ([]byte, bool) {
	return sanitizeOpenAIResponseFailedEventForClientWithRedaction(payload, eventType, clientOutputStarted, true)
}

func sanitizeOpenAIResponseFailedEventForClientWithContext(c *gin.Context, payload []byte, eventType string, clientOutputStarted bool) ([]byte, bool) {
	return sanitizeOpenAIResponseFailedEventForClientWithRedaction(payload, eventType, clientOutputStarted, ContextShouldRedactUpstreamErrors(c))
}

func sanitizeOpenAIResponseFailedEventForClientWithRedaction(payload []byte, eventType string, clientOutputStarted bool, redact bool) ([]byte, bool) {
	eventType = strings.TrimSpace(eventType)
	isFailedEvent := eventType == "response.failed"
	if (!isFailedEvent && eventType != "error") || len(payload) == 0 {
		return payload, false
	}
	if !gjson.ValidBytes(payload) {
		// A known terminal event must remain a valid protocol terminal even
		// when its provider JSON was truncated. Never write malformed private
		// diagnostics or an untyped fallback that a Responses client ignores.
		if isFailedEvent {
			wire := buildOpenAIResponseFailedSSE("", "", nil, "Upstream returned an invalid error event")
			return []byte(strings.TrimSuffix(strings.TrimPrefix(wire, "event: response.failed\ndata: "), "\n\n")), true
		}
		updated := payload
		if redact || clientprivacy.HasVendorPromoBytes(payload) {
			updated = clientprivacy.JSON(payload)
		}
		if next, err := sjson.SetBytes(updated, "type", "error"); err == nil {
			updated = next
		} else {
			updated = []byte(`{"type":"error","error":{"type":"upstream_error","message":"Upstream returned an invalid error event"}}`)
		}
		return updated, !bytes.Equal(updated, payload)
	}
	if IsUpstreamFinancialError(0, payload) {
		return redactUpstreamFinancialEvent(payload, eventType), true
	}
	updated := payload
	if redact || clientprivacy.HasVendorPromoBytes(payload) {
		updated = clientprivacy.JSON(payload)
	}
	if openAIStreamHasUpstream524(payload) {
		for _, path := range []string{"response.error.message", "error.message", "message"} {
			if gjson.GetBytes(updated, path).Exists() {
				next, err := sjson.SetBytes(updated, path, "Upstream request timed out (524)")
				if err == nil {
					updated = next
				}
			}
		}
	}
	// 容量降载码对 Codex CLI 是致命错误；事件既然要写给客户端（failover 已不可用），
	// 就改写为客户端可重试的错误码。error 帧与 response.failed 都要改：上游降载
	// 总是先推 error 帧再收 failed，两帧携带同一个错误。
	if rewritten, changed := sanitizeOpenAICapacityShedErrorCodeForClient(updated); changed {
		updated = rewritten
	}
	// A shared OAuth account can return a safety-review explanation that
	// belongs to another downstream user's session. Keep the stable status,
	// code and message, but never forward the review body regardless of
	// groups.redact_upstream_errors.
	if stripped, changed := stripOpenAISafetyReviewMisalignmentDetails(updated); changed {
		updated = stripped
	}
	if !isFailedEvent {
		return updated, !bytes.Equal(updated, payload)
	}
	if clientOutputStarted && isOpenAIContextWindowError(extractOpenAISSEErrorMessage(payload), payload) {
		errorPath := ""
		switch {
		case gjson.GetBytes(updated, "response.error").Exists():
			errorPath = "response.error"
		case gjson.GetBytes(updated, "error").Exists():
			errorPath = "error"
		}
		if errorPath != "" {
			next, err := sjson.SetBytes(updated, errorPath+".type", "invalid_request_error")
			if err != nil {
				return updated, !bytes.Equal(updated, payload)
			}
			updated = next
			next, err = sjson.SetBytes(updated, errorPath+".code", "context_length_exceeded")
			if err != nil {
				return updated, !bytes.Equal(updated, payload)
			}
			updated = next
		}
	}
	if !gjson.GetBytes(updated, "response").Exists() {
		return updated, !bytes.Equal(updated, payload)
	}
	for _, path := range []string{
		"response.instructions",
		"response.output",
		"response.usage",
		"response.metadata",
		"response.reasoning",
		"response.tools",
		"response.tool_choice",
		"response.parallel_tool_calls",
		"response.text",
		"response.truncation",
		"response.max_output_tokens",
		"response.incomplete_details",
	} {
		next, err := sjson.DeleteBytes(updated, path)
		if err != nil {
			return updated, !bytes.Equal(updated, payload)
		}
		updated = next
	}
	return updated, !bytes.Equal(updated, payload)
}

func (s *OpenAIGatewayService) writeOpenAINonStreamingProtocolError(resp *http.Response, c *gin.Context, account *Account, payload []byte, message string) error {
	// The service owns this terminal body; the handler must not append another one.
	MarkResponseCommitted(c)

	// Guard against leaking upstream financial/balance wording before any client write branch.
	defer GuardUpstreamFinancialError(c, http.StatusBadGateway, payload)()
	defer GuardUpstreamFinancialError(c, http.StatusBadGateway, []byte(message))()

	if account != nil {
		ctx := context.Background()
		if c != nil && c.Request != nil {
			ctx = c.Request.Context()
		}
		if len(payload) > 0 {
			payload = s.redactAgentIdentitySensitiveBody(ctx, account, payload)
		}
		if message != "" {
			message = string(s.redactAgentIdentitySensitiveBody(ctx, account, []byte(message)))
		}
	}
	if isOpenAIStreamDeterministicClientError(payload, message) {
		errType, code, param, clientMsg := openAINonStreamingClientErrorPayload(account, payload, message)
		MarkOpsRequestScopedError(c, errType)
		setOpsUpstreamError(c, http.StatusBadRequest, clientMsg, "")
		if isOpenAISSEStreamCommitted(c) {
			sseCode := code
			if sseCode == "" {
				sseCode = errType
			}
			writeOpenAICompactSSERequestScopedFailureEvent(c, http.StatusBadRequest, errType, sseCode, clientMsg)
			return fmt.Errorf("non-streaming openai protocol error: %s", clientMsg)
		}
		if resp != nil {
			responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
			s.reconcileOpenAIOutboundResponseHeaders(c.Writer.Header(), c, "", "")
		}
		c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
		errorBody := gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessageForContext(c, clientMsg),
		}
		if code != "" {
			errorBody["code"] = code
		}
		if param != "" {
			errorBody["param"] = param
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": errorBody})
		return fmt.Errorf("non-streaming openai protocol error: %s", clientMsg)
	}

	message = sanitizeOpenAIPassthroughClientErrorText(account, message)
	if message == "" {
		message = "Upstream returned an invalid non-streaming response"
	}
	setOpsUpstreamError(c, http.StatusBadGateway, message, "")
	// body-signal compact 心跳可能已把响应头提交为 200，此时只能以
	// response.failed 终止事件回传错误，不能再写 JSON+状态码。
	if isOpenAISSEStreamCommitted(c) {
		writeOpenAICompactSSEFailureMessage(c, http.StatusBadGateway, "upstream_error", message)
		return fmt.Errorf("non-streaming openai protocol error: %s", message)
	}
	if resp != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
		s.reconcileOpenAIOutboundResponseHeaders(c.Writer.Header(), c, "", "")
	}
	c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.JSON(http.StatusBadGateway, gin.H{
		"error": gin.H{
			"type":    "upstream_error",
			"message": ClientUpstreamErrorMessage(message),
		},
	})
	return fmt.Errorf("non-streaming openai protocol error: %s", message)
}

func groupHasLocalCodexModelsFilter(group *Group) bool {
	if group == nil {
		return false
	}
	return group.ModelAllowlistEnabled() ||
		group.HasSubsiteModelRestrictions() ||
		group.CodexModelsManifestConfig.Enabled
}

// reconcileOpenAIOutboundResponseHeaders keeps client-facing Codex/OpenAI
// response headers consistent with gateway policies:
//  1. X-Models-Etag: overrides raw upstream ETag with the locally cached
//     filtered group catalog ETag (when available and not force-removed). On a
//     cache miss, strips raw upstream X-Models-Etag whenever local catalog
//     filtering is active (allowlist / subsite blacklist / pinned manifest) to
//     prevent subsite leakage and Codex infinite model-refresh loops.
//  2. Openai-Model: restores originalModel whenever model mapping rewrote the
//     requested model, preventing upstream mapped model names from leaking.
func (s *OpenAIGatewayService) reconcileOpenAIOutboundResponseHeaders(
	dst http.Header,
	c *gin.Context,
	originalModel, mappedModel string,
) {
	if dst == nil {
		return
	}
	var group *Group
	if apiKey := getAPIKeyFromContext(c); apiKey != nil {
		group = apiKey.Group
	}
	if s != nil && group != nil && !s.IsResponseHeaderForceRemoved("X-Models-Etag") {
		if etag := strings.TrimSpace(s.CachedGroupCodexModelsETag(group)); etag != "" {
			if dst.Get("X-Models-Etag") != "" {
				dst.Set("X-Models-Etag", etag)
			}
		} else if groupHasLocalCodexModelsFilter(group) {
			dst.Del("X-Models-Etag")
		}
	}
	if orig := strings.TrimSpace(originalModel); orig != "" && orig != strings.TrimSpace(mappedModel) {
		if dst.Get("Openai-Model") != "" {
			dst.Set("Openai-Model", orig)
		}
	}
}

func extractCodexFinalResponse(body string) ([]byte, bool) {
	var finalResponse []byte
	forEachOpenAISSEFrame(body, func(eventType string, data []byte) {
		if finalResponse != nil {
			return
		}
		if normalized, changed := normalizeCompletedImageGenerationStatus(data); changed {
			data = normalized
		}
		if eventType == "response.done" || eventType == "response.completed" || eventType == "response.incomplete" {
			if response := gjson.GetBytes(data, "response"); response.Exists() && response.Type == gjson.JSON && response.Raw != "" {
				finalResponse = []byte(response.Raw)
			}
		}
	})
	if finalResponse != nil {
		return finalResponse, true
	}
	return nil, false
}

func normalizeCompletedImageGenerationStatus(data []byte) ([]byte, bool) {
	return normalizeCompletedImageGenerationStatusFrame(parseOpenAISSEDataFrame(data, ""))
}

func normalizeCompletedImageGenerationStatusFrame(frame openAISSEDataFrame) ([]byte, bool) {
	data := frame.data
	if !frame.validJSON || !openAISSEEventMayNormalizeImageStatus(frame.eventType) {
		return data, false
	}

	shouldNormalize := func(item gjson.Result) bool {
		if !item.Exists() || !item.IsObject() ||
			strings.TrimSpace(item.Get("type").String()) != "image_generation_call" {
			return false
		}
		switch strings.TrimSpace(item.Get("status").String()) {
		case "generating", "in_progress":
			return strings.TrimSpace(item.Get("result").String()) != ""
		default:
			return false
		}
	}

	switch frame.eventType {
	case "response.output_item.done":
		if !shouldNormalize(frame.root.Get("item")) {
			return data, false
		}
		updated, err := sjson.SetBytes(data, "item.status", "completed")
		if err != nil {
			return data, false
		}
		return updated, true
	case "response.completed", "response.done":
		output := frame.root.Get("response.output")
		if !output.Exists() || !output.IsArray() {
			return data, false
		}
		updated := data
		changed := false
		for i, item := range output.Array() {
			if !shouldNormalize(item) {
				continue
			}
			next, err := sjson.SetBytes(updated, "response.output."+strconv.Itoa(i)+".status", "completed")
			if err != nil {
				return data, false
			}
			updated = next
			changed = true
		}
		return updated, changed
	default:
		return data, false
	}
}

// responsesStreamOutputItems remembers the raw item carried by each
// response.output_item.done event, keyed by output_index.
//
// reconstructResponseOutputFromSSE already prefers the raw done items over
// delta accumulation when it rebuilds a buffered response, because the
// accumulator models only "one reasoning, one message, N function calls" and
// therefore cannot preserve item identity, per-item status/phase, ordering, or
// item types it does not know about. The streaming path had no equivalent
// because it never sees the whole body at once; this collector gives it one.
const (
	// responsesStreamOutputItemsMaxBytes caps retained raw output_item.done
	// payloads per stream so multi-image / massive tool outputs cannot blow up
	// heap allocations during long streaming turns.
	responsesStreamOutputItemsMaxBytes = 2 << 20
	// responsesStreamLargeImageItemSkipBytes skips copying large base64
	// image_generation_call items already tracked by imageCounter and
	// streamImageOutputs.
	responsesStreamLargeImageItemSkipBytes = 256 << 10
)

type responsesStreamImageFingerprint struct {
	id     string
	digest [32]byte
}

func responsesStreamImageKey(item gjson.Result) responsesStreamImageFingerprint {
	if id := strings.TrimSpace(item.Get("id").String()); id != "" {
		return responsesStreamImageFingerprint{id: strings.Clone(id)}
	}
	h := sha256.New()
	_, _ = io.WriteString(h, strings.TrimSpace(item.Get("output_format").String()))
	_, _ = io.WriteString(h, "|")
	_, _ = io.WriteString(h, strings.TrimSpace(item.Get("result").String()))
	var fp responsesStreamImageFingerprint
	h.Sum(fp.digest[:0])
	return fp
}

type responsesStreamOutputItems struct {
	items              map[int]json.RawMessage
	seenIndexes        map[int]struct{}
	skippedLargeImages map[int]responsesStreamImageFingerprint
	totalBytes         int
	cappedNonImage     bool
}

func newResponsesStreamOutputItems() *responsesStreamOutputItems {
	return &responsesStreamOutputItems{
		items:       make(map[int]json.RawMessage),
		seenIndexes: make(map[int]struct{}),
	}
}

// Observe records the item of a response.output_item.done event verbatim. The
// raw JSON is kept byte for byte so vendor extensions and future fields survive
// the rebuild.
func (r *responsesStreamOutputItems) Observe(data []byte) {
	r.ObserveFrame(parseOpenAISSEDataFrame(data, ""))
}

func isResponsesLargeBase64ImageItem(item gjson.Result) bool {
	if len(item.Raw) <= responsesStreamLargeImageItemSkipBytes {
		return false
	}
	if item.Get("type").String() != "image_generation_call" {
		return false
	}
	return strings.TrimSpace(item.Get("result").String()) != ""
}

func (r *responsesStreamOutputItems) ObserveFrame(frame openAISSEDataFrame) {
	if r == nil || !frame.validJSON || frame.eventType != "response.output_item.done" {
		return
	}
	item := frame.root.Get("item")
	if !item.Exists() || !item.IsObject() {
		return
	}
	if r.items == nil {
		r.items = make(map[int]json.RawMessage)
	}
	if r.seenIndexes == nil {
		r.seenIndexes = make(map[int]struct{})
	}
	index := int(frame.root.Get("output_index").Int())
	r.seenIndexes[index] = struct{}{}

	if isResponsesLargeBase64ImageItem(item) {
		if prev, exists := r.items[index]; exists {
			r.totalBytes -= len(prev)
			delete(r.items, index)
		}
		if r.skippedLargeImages == nil {
			r.skippedLargeImages = make(map[int]responsesStreamImageFingerprint, 1)
		}
		r.skippedLargeImages[index] = responsesStreamImageKey(item)
		return
	}

	if r.skippedLargeImages != nil {
		delete(r.skippedLargeImages, index)
	}

	prevLen := len(r.items[index])
	nextTotal := r.totalBytes - prevLen + len(item.Raw)
	if nextTotal > responsesStreamOutputItemsMaxBytes {
		if prevLen > 0 {
			r.totalBytes -= prevLen
			delete(r.items, index)
		}
		r.cappedNonImage = true
		return
	}

	r.items[index] = json.RawMessage(append([]byte(nil), item.Raw...))
	r.totalBytes = nextTotal
}

func (r *responsesStreamOutputItems) HasItems() bool {
	return r != nil && (len(r.items) > 0 || len(r.seenIndexes) > 0)
}

// Count reports how many distinct output items the stream reported as done.
func (r *responsesStreamOutputItems) Count() int {
	if r == nil {
		return 0
	}
	if len(r.seenIndexes) > 0 {
		return len(r.seenIndexes)
	}
	return len(r.items)
}

// BuildOutput returns the remembered items ordered by output_index.
// When any non-image item was dropped by the 2 MiB retention cap or any skipped
// large image cannot be fulfilled without imageOutputs, BuildOutput declines
// partial reconstruction and returns (nil, false).
func (r *responsesStreamOutputItems) BuildOutput() ([]byte, bool) {
	return r.buildOutputWithImages(nil)
}

func (r *responsesStreamOutputItems) hasMessageItem() bool {
	if r == nil {
		return false
	}
	for _, raw := range r.items {
		if gjson.GetBytes(raw, "type").String() == "message" {
			return true
		}
	}
	return false
}

func (r *responsesStreamOutputItems) buildOutputItemsWithImages(imageOutputs []json.RawMessage) ([]json.RawMessage, bool) {
	if r == nil || r.cappedNonImage {
		return nil, false
	}
	if len(r.items) == 0 && len(r.skippedLargeImages) == 0 {
		return nil, false
	}
	var imagesByKey map[responsesStreamImageFingerprint]json.RawMessage
	if len(r.skippedLargeImages) > 0 {
		if len(imageOutputs) == 0 {
			return nil, false
		}
		imagesByKey = make(map[responsesStreamImageFingerprint]json.RawMessage, len(imageOutputs))
		for _, raw := range imageOutputs {
			parsed := gjson.ParseBytes(raw)
			fp := responsesStreamImageKey(parsed)
			if _, exists := imagesByKey[fp]; !exists {
				imagesByKey[fp] = raw
			}
		}
	}
	indexes := make([]int, 0, len(r.items)+len(r.skippedLargeImages))
	for index := range r.items {
		indexes = append(indexes, index)
	}
	for index := range r.skippedLargeImages {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	ordered := make([]json.RawMessage, 0, len(indexes))
	for _, index := range indexes {
		if raw, ok := r.items[index]; ok {
			ordered = append(ordered, raw)
			continue
		}
		if fp, ok := r.skippedLargeImages[index]; ok {
			raw, found := imagesByKey[fp]
			if !found {
				return nil, false
			}
			ordered = append(ordered, raw)
		}
	}
	if len(ordered) == 0 {
		return nil, false
	}
	return ordered, true
}

func (r *responsesStreamOutputItems) buildOutputWithImages(imageOutputs []json.RawMessage) ([]byte, bool) {
	ordered, ok := r.buildOutputItemsWithImages(imageOutputs)
	if !ok {
		return nil, false
	}
	encoded, err := json.Marshal(ordered)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

func isResponsesContentFilterIncompleteJSON(resp gjson.Result) bool {
	return resp.Get("status").String() == "incomplete" &&
		resp.Get("incomplete_details.reason").String() == "content_filter"
}

// isResponsesAgentTaskUnavailableIncompleteJSON reports whether a Responses
// object is a Codex/SIWC pre-execution unsupported-input rejection disguised as
// HTTP 200 response.incomplete with reason "agent_task_unavailable" and zero
// reported upstream token usage.
func isResponsesAgentTaskUnavailableIncompleteJSON(resp gjson.Result) bool {
	if !resp.Exists() {
		return false
	}
	if resp.Get("status").String() != "incomplete" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(resp.Get("incomplete_details.reason").String()), "agent_task_unavailable") {
		return false
	}
	if u := resp.Get("usage"); u.Exists() && u.Type == gjson.JSON {
		if u.Get("input_tokens").Int() > 0 || u.Get("output_tokens").Int() > 0 || u.Get("total_tokens").Int() > 0 {
			return false
		}
	}
	return true
}

func normalizeResponsesStreamingTerminalOutput(data []byte, acc *apicompat.BufferedResponseAccumulator, doneItems *responsesStreamOutputItems, imageOutputs []json.RawMessage) ([]byte, bool) {
	return normalizeResponsesStreamingTerminalFrameOutput(parseOpenAISSEDataFrame(data, ""), acc, doneItems, imageOutputs)
}

func normalizeResponsesStreamingTerminalFrameOutput(frame openAISSEDataFrame, acc *apicompat.BufferedResponseAccumulator, doneItems *responsesStreamOutputItems, imageOutputs []json.RawMessage) ([]byte, bool) {
	data := frame.data
	if !frame.validJSON {
		return data, false
	}
	switch frame.eventType {
	case "response.completed", "response.done", "response.incomplete", "response.cancelled", "response.canceled":
	default:
		return data, false
	}

	// Upstream safety moderation clears response.output on response.incomplete
	// (reason="content_filter"); strictly respect the cleared output and never
	// re-inject accumulated streaming deltas.
	if isResponsesContentFilterIncompleteJSON(frame.root.Get("response")) {
		return data, false
	}

	pendingMsg, hasPendingMsg := apicompat.ResponsesOutput{}, false
	if acc != nil && !doneItems.hasMessageItem() {
		pendingMsg, hasPendingMsg = acc.BuildMessageOutput()
		if hasPendingMsg && frame.eventType == "response.incomplete" {
			pendingMsg.Status = "incomplete"
		}
	}

	output := frame.root.Get("response.output")
	hasAccumulatedOutput := (acc != nil && acc.HasContent()) || len(imageOutputs) > 0 || doneItems.HasItems()
	terminalCount := 0
	terminalHasMessage := false
	if output.Exists() && output.IsArray() {
		arr := output.Array()
		terminalCount = len(arr)
		for _, item := range arr {
			if item.Get("type").String() == "message" {
				terminalHasMessage = true
				break
			}
		}
		missingTruncatedMessage := frame.eventType == "response.incomplete" && hasPendingMsg && !terminalHasMessage
		// A terminal output carrying at least as many items as the stream
		// reported is left untouched, unless response.incomplete omitted an
		// in-progress message whose text/refusal deltas were already streamed.
		if terminalCount > 0 && terminalCount >= doneItems.Count() && !missingTruncatedMessage {
			return data, false
		}
		if terminalCount == 0 && !hasAccumulatedOutput {
			return data, false
		}
	}

	var outputJSON []byte
	// Same precedence as reconstructResponseOutputFromSSE: the items the stream
	// actually reported win over anything rebuilt from deltas, merging any
	// skipped >256KiB base64 image items back at their recorded output_index
	// without duplicating small images already retained in doneItems.items.
	// When an earlier item (e.g. reasoning) completed via output_item.done and
	// a subsequent message was truncated before its own output_item.done,
	// append the delta-accumulated message alongside the completed items rather
	// than silently dropping all streamed text deltas.
	// If doneItems dropped a non-image item due to the 2 MiB retention cap,
	// decline partial reconstruction and fall back to acc + imageOutputs.
	if ordered, ok := doneItems.buildOutputItemsWithImages(imageOutputs); ok {
		if hasPendingMsg {
			if msgRaw, err := json.Marshal(pendingMsg); err == nil {
				ordered = append(ordered, json.RawMessage(msgRaw))
			}
		}
		if encoded, err := json.Marshal(ordered); err == nil {
			outputJSON = encoded
		}
	} else if frame.eventType == "response.incomplete" && terminalCount > 0 && hasPendingMsg && !terminalHasMessage {
		var existing []json.RawMessage
		if err := json.Unmarshal([]byte(output.Raw), &existing); err == nil {
			if msgRaw, err := json.Marshal(pendingMsg); err == nil {
				existing = append(existing, json.RawMessage(msgRaw))
				if encoded, err := json.Marshal(existing); err == nil {
					outputJSON = encoded
				}
			}
		}
	}
	if len(outputJSON) == 0 {
		if reconstructed, ok := buildResponsesOutputJSON(acc, imageOutputs); ok {
			if terminalCount > 0 && doneItems != nil && doneItems.cappedNonImage {
				if len(gjson.ParseBytes(reconstructed).Array()) <= terminalCount {
					return data, false
				}
			}
			outputJSON = reconstructed
		} else {
			if terminalCount > 0 {
				return data, false
			}
			outputJSON = []byte("[]")
		}
	}
	updated, err := sjson.SetRawBytes(data, "response.output", outputJSON)
	if err != nil {
		return data, false
	}
	return updated, true
}

func responsesStreamEventMayContributeToOutput(eventType string) bool {
	return passthroughStreamEventContributesOutput(eventType)
}

// observeResponsesStreamOutputFrame feeds an already-parsed Responses SSE frame
// into BufferedResponseAccumulator without running reflection-heavy json.Unmarshal
// on high-frequency delta frames.
func observeResponsesStreamOutputFrame(acc *apicompat.BufferedResponseAccumulator, frame openAISSEDataFrame) {
	if acc == nil || !frame.validJSON {
		return
	}
	payloadType := frame.payloadEventType
	if payloadType == "" {
		return
	}
	switch payloadType {
	case "response.output_text.delta",
		"response.refusal.delta",
		"response.reasoning_summary_text.delta",
		"response.reasoning_text.delta":
		if delta, ok := frame.deltaString(); ok && delta != "" {
			acc.ProcessEvent(&apicompat.ResponsesStreamEvent{
				Type:  payloadType,
				Delta: delta,
			})
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		if delta, ok := frame.deltaString(); ok && delta != "" {
			acc.ProcessEvent(&apicompat.ResponsesStreamEvent{
				Type:        payloadType,
				OutputIndex: frame.outputIndexInt(),
				Delta:       delta,
			})
		}
	case "response.function_call_arguments.done", "response.custom_tool_call_input.done":
		event := apicompat.ResponsesStreamEvent{
			Type:        payloadType,
			OutputIndex: frame.outputIndexInt(),
		}
		if payloadType == "response.custom_tool_call_input.done" {
			if v := frame.root.Get("input"); v.Type == gjson.String {
				event.Input = v.Str
			}
		} else {
			if v := frame.root.Get("arguments"); v.Type == gjson.String {
				event.Arguments = v.Str
			}
		}
		acc.ProcessEvent(&event)
	case "response.output_item.added", "response.output_item.done":
		item := frame.root.Get("item")
		if !item.IsObject() {
			return
		}
		itemType := item.Get("type").String()
		if itemType != "function_call" && itemType != "custom_tool_call" {
			return
		}
		var streamEvent apicompat.ResponsesStreamEvent
		if err := json.Unmarshal(frame.trimmed, &streamEvent); err == nil {
			acc.ProcessEvent(&streamEvent)
		}
	}
}

// collectRawResponsesOutputItemsFromSSE 按到达顺序收集 SSE 流中
// response.output_item.done 携带的原始 item。除已产生结果但仍停留在进行中
// 的图片状态外，item 以 raw JSON 逐字节保留，
// 避免经窄结构体重建时丢弃 encrypted_content/summary/opaque 等 compact
// 专属或未来新增字段（#3777 问题 2）。若整条流没有任何 done 事件，退回
// 收集 output_item.added 中的 compaction 类 item——compaction 结果没有
// delta 事件，部分上游只在 added 事件中携带完整 item。
func collectRawResponsesOutputItemsFromSSE(bodyText string) ([]byte, bool) {
	var items []json.RawMessage
	seen := make(map[string]struct{})
	hasCompactionItem := false
	appendItem := func(item gjson.Result) {
		if !item.Exists() || !item.IsObject() {
			return
		}
		key := strings.TrimSpace(item.Get("id").String())
		if key == "" {
			key = item.Raw
		}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		if isResponsesCompactionItemType(item.Get("type").String()) {
			hasCompactionItem = true
		}
		items = append(items, json.RawMessage(item.Raw))
	}
	forEachOpenAISSEFrame(bodyText, func(eventType string, data []byte) {
		data = []byte(openAICompatPayloadWithEventType(string(data), eventType))
		if normalized, changed := normalizeCompletedImageGenerationStatus(data); changed {
			data = normalized
		}
		if eventType != "response.output_item.done" {
			return
		}
		appendItem(gjson.GetBytes(data, "item"))
	})
	// done 事件未携带 compaction item 时再看 added：覆盖"其他 item 有 done、
	// compaction 只在 added 中"的混合形态；done 已含 compaction 时跳过，
	// 避免同一 item 在无 id 可去重时被收集两份（Codex 要求恰好一个）。
	if !hasCompactionItem {
		forEachOpenAISSEFrame(bodyText, func(eventType string, data []byte) {
			if eventType != "response.output_item.added" {
				return
			}
			item := gjson.GetBytes(data, "item")
			if !isResponsesCompactionItemType(item.Get("type").String()) {
				return
			}
			appendItem(item)
		})
	}
	if len(items) == 0 {
		return nil, false
	}
	outputJSON, err := json.Marshal(items)
	if err != nil {
		return nil, false
	}
	return outputJSON, true
}

// isResponsesCompactionItemType reports whether the item type is the Codex
// remote-compact result item ("compaction", upstream alias "compaction_summary").
func isResponsesCompactionItemType(itemType string) bool {
	switch strings.TrimSpace(itemType) {
	case "compaction", "compaction_summary":
		return true
	default:
		return false
	}
}

// supplementCompactionItemFromSSE 保证 compact 请求的终态 output 携带
// compaction item：终态 output 非空但缺失 compaction、而原始事件流的
// output_item.done（或 added）中存在时（上游不一致形态），以 raw JSON 补入。
// Codex remote compact v2 只从 output_item.done 收集 item 且要求恰好一个
// compaction item——纯流式透传（v0.1.146）下客户端直接读事件流天然拿得到，
// SSE→JSON 提取链路必须给出等价结果。非 compact 请求原样返回。
func supplementCompactionItemFromSSE(c *gin.Context, finalResponse []byte, bodyText string) []byte {
	if !isOpenAIResponsesCompactPath(c) {
		return finalResponse
	}
	if len(gjson.GetBytes(finalResponse, "output").Array()) == 0 {
		// 空 output 由 reconstructResponseOutputFromSSE 整体修补，不在此处理。
		return finalResponse
	}
	if responsesOutputHasCompactionItem(finalResponse) {
		return finalResponse
	}
	item, found := findRawCompactionItemFromSSE(bodyText)
	if !found {
		return finalResponse
	}
	patched, err := sjson.SetRawBytes(finalResponse, "output.-1", item)
	if err != nil {
		return finalResponse
	}
	return patched
}

// responsesOutputHasCompactionItem reports whether the response JSON already
// carries a compaction item in its output array.
func responsesOutputHasCompactionItem(response []byte) bool {
	for _, item := range gjson.GetBytes(response, "output").Array() {
		if isResponsesCompactionItemType(item.Get("type").String()) {
			return true
		}
	}
	return false
}

// findRawCompactionItemFromSSE 从原始 SSE 事件流中提取第一个 compaction 类
// item 的 raw JSON：output_item.done 优先，output_item.added 兜底。
func findRawCompactionItemFromSSE(bodyText string) (json.RawMessage, bool) {
	var found json.RawMessage
	pick := func(eventType string) {
		forEachOpenAISSEFrame(bodyText, func(effectiveType string, data []byte) {
			if found != nil {
				return
			}
			if effectiveType != eventType {
				return
			}
			item := gjson.GetBytes(data, "item")
			if !item.IsObject() || !isResponsesCompactionItemType(item.Get("type").String()) {
				return
			}
			found = json.RawMessage(item.Raw)
		})
	}
	pick("response.output_item.done")
	if found == nil {
		pick("response.output_item.added")
	}
	return found, found != nil
}

// reconstructResponseOutputFromSSE scans raw SSE body text and returns a
// JSON-encoded output array for a terminal event whose output is empty.
// Raw output_item.done items are preferred: per the Responses protocol they
// are the authoritative final form of each item. Delta accumulation only
// covers text/function_call/reasoning content and silently drops unknown
// item types such as compaction — Codex remote compact v2 then fails with
// "expected exactly one compaction output item, got 0" (#3887).
// Returns (nil, false) if nothing could be reconstructed.
func reconstructResponseOutputFromSSE(bodyText string) ([]byte, bool) {
	if outputJSON, ok := collectRawResponsesOutputItemsFromSSE(bodyText); ok {
		hasMessage := false
		for _, item := range gjson.ParseBytes(outputJSON).Array() {
			if item.Get("type").String() == "message" {
				hasMessage = true
				break
			}
		}
		if !hasMessage {
			acc := apicompat.NewBufferedResponseAccumulator()
			forEachOpenAISSEFrame(bodyText, func(eventType string, data []byte) {
				if eventType != "response.output_text.delta" && eventType != "response.refusal.delta" {
					return
				}
				data = []byte(openAICompatPayloadWithEventType(string(data), eventType))
				var event apicompat.ResponsesStreamEvent
				if err := json.Unmarshal(data, &event); err == nil {
					acc.ProcessEvent(&event)
				}
			})
			if msg, ok := acc.BuildMessageOutput(); ok {
				var items []json.RawMessage
				if err := json.Unmarshal(outputJSON, &items); err == nil {
					if msgRaw, err := json.Marshal(msg); err == nil {
						items = append(items, json.RawMessage(msgRaw))
						if merged, err := json.Marshal(items); err == nil {
							return merged, true
						}
					}
				}
			}
		}
		return outputJSON, true
	}
	acc := apicompat.NewBufferedResponseAccumulator()
	imageOutputs := make([]json.RawMessage, 0, 1)
	seenImages := make(map[string]struct{})
	forEachOpenAISSEFrame(bodyText, func(eventType string, data []byte) {
		data = []byte(openAICompatPayloadWithEventType(string(data), eventType))
		if imageOutput, ok := extractImageGenerationOutputFromSSEData(data, seenImages); ok {
			imageOutputs = append(imageOutputs, imageOutput)
		}
		if responsesStreamEventMayContributeToOutput(eventType) {
			var event apicompat.ResponsesStreamEvent
			if err := json.Unmarshal(data, &event); err == nil {
				acc.ProcessEvent(&event)
			}
		}
	})
	return buildResponsesOutputJSON(acc, imageOutputs)
}

func buildResponsesOutputJSON(acc *apicompat.BufferedResponseAccumulator, imageOutputs []json.RawMessage) ([]byte, bool) {
	if (acc == nil || !acc.HasContent()) && len(imageOutputs) == 0 {
		return nil, false
	}
	var output []json.RawMessage
	if acc != nil && acc.HasContent() {
		outputJSON, err := json.Marshal(acc.BuildOutput())
		if err == nil {
			_ = json.Unmarshal(outputJSON, &output)
		}
	}
	output = append(output, imageOutputs...)
	if len(output) == 0 {
		return nil, false
	}

	outputJSON, err := json.Marshal(output)
	if err != nil {
		return nil, false
	}
	return outputJSON, true
}

func extractImageGenerationOutputFromSSEData(data []byte, seen map[string]struct{}) (json.RawMessage, bool) {
	return extractImageGenerationOutputFromSSEFrame(parseOpenAISSEDataFrame(data, ""), seen)
}

func extractImageGenerationOutputFromSSEFrame(frame openAISSEDataFrame, seen map[string]struct{}) (json.RawMessage, bool) {
	if !frame.validJSON || frame.eventType != "response.output_item.done" {
		return nil, false
	}
	item := frame.root.Get("item")
	if !item.Exists() || !item.IsObject() || item.Get("type").String() != "image_generation_call" {
		return nil, false
	}
	if strings.TrimSpace(item.Get("result").String()) == "" {
		return nil, false
	}
	key := strings.TrimSpace(item.Get("id").String())
	if key == "" {
		key = strings.TrimSpace(item.Get("output_format").String()) + "|" + strings.TrimSpace(item.Get("result").String())
	}
	if key != "" && seen != nil {
		if _, exists := seen[key]; exists {
			return nil, false
		}
		seen[strings.Clone(key)] = struct{}{}
	}
	return json.RawMessage(item.Raw), true
}

func (s *OpenAIGatewayService) parseSSEUsageFromBody(body string) *OpenAIUsage {
	usage := &OpenAIUsage{}
	forEachOpenAISSEFrame(body, func(eventType string, data []byte) {
		s.parseSSEUsageBytesWithType(data, eventType, usage)
	})
	return usage
}

func (s *OpenAIGatewayService) replaceModelInSSEBody(body, fromModel, toModel string) string {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if _, ok := extractOpenAISSEDataLine(line); !ok {
			continue
		}
		lines[i] = s.replaceModelInSSELine(line, fromModel, toModel)
	}
	return strings.Join(lines, "\n")
}
