package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/gin-gonic/gin"
)

type antigravityStreamResult struct {
	usage            *ClaudeUsage
	firstTokenMs     *int
	clientDisconnect bool // 客户端是否在流式传输过程中断开
	// outputTokens estimates the content relayed before the client left, for a request
	// whose upstream never reported usage (gemini_family_incomplete_usage.go).
	outputTokens             int
	hasFinalOutput           bool
	sawTerminal              bool
	nonClientInterrupted     bool
	balanceAborted           bool
	balanceAbortErr          error
	streamErr                error
	nonBillableUpstreamError bool
}

func resolveAntigravityClaudeErrorSignal(sig geminiResponseSignal, raw []byte) (status int, errType, errMsg string) {
	status = sig.Status
	errType = mapGeminiStatusToClaudeErrorType(sig.Reason)
	errMsg = strings.TrimSpace(sig.Message)
	if len(raw) > 0 {
		anthStatus, anthType, anthMsg := anthropicStreamErrorSemantics(string(raw))
		if errType == "" && anthType != "" {
			errType = anthType
			if status < 400 || status > 599 || (status == http.StatusBadGateway && anthStatus >= 400 && anthStatus <= 599) {
				status = anthStatus
			}
		}
		if errMsg == "" && anthMsg != "" {
			errMsg = anthMsg
		}
	}
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	if errType == "" {
		errType = "upstream_error"
	}
	if errMsg == "" {
		errMsg = "Upstream request failed"
	}
	return status, errType, errMsg
}

var (
	antigravityModelVersionKeyBytes = []byte(`"modelVersion"`)
	antigravityUnicodeEscapeBytes   = []byte(`\u`)
)

// antigravityGeminiModelObserver caches the gin context observer and short-circuits
// repeated identical modelVersion chunks in a single SIMD pass while strictly
// preserving conflict detection whenever a different modelVersion appears.
type antigravityGeminiModelObserver struct {
	observer       *upstreamResponseModelObserver
	lastModel      string
	sameCompactPat []byte
	sameSpacedPat  []byte
}

func newAntigravityGeminiModelObserver(c *gin.Context) antigravityGeminiModelObserver {
	obs := upstreamResponseModelObserverFromContext(c)
	if obs == nil {
		obs = beginUpstreamResponseModelObservation(c)
	}
	o := antigravityGeminiModelObserver{observer: obs}
	o.syncCache()
	return o
}

func (o *antigravityGeminiModelObserver) syncCache() {
	if o.observer == nil {
		return
	}
	m := o.observer.Model()
	if m == "" || m == o.lastModel {
		return
	}
	o.lastModel = m
	o.sameCompactPat = make([]byte, 0, len(antigravityModelVersionKeyBytes)+len(m)+3)
	o.sameCompactPat = append(o.sameCompactPat, `"modelVersion":"`...)
	o.sameCompactPat = append(o.sameCompactPat, m...)
	o.sameCompactPat = append(o.sameCompactPat, '"')
	o.sameSpacedPat = make([]byte, 0, len(antigravityModelVersionKeyBytes)+len(m)+4)
	o.sameSpacedPat = append(o.sameSpacedPat, `"modelVersion": "`...)
	o.sameSpacedPat = append(o.sameSpacedPat, m...)
	o.sameSpacedPat = append(o.sameSpacedPat, '"')
}

func (o *antigravityGeminiModelObserver) observePayloadBytes(payload []byte) {
	if o.observer == nil || len(payload) == 0 {
		return
	}
	idx := bytes.Index(payload, antigravityModelVersionKeyBytes)
	if idx < 0 {
		if !bytes.Contains(payload, antigravityUnicodeEscapeBytes) {
			return
		}
		o.observer.ObserveGemini(payload)
		o.syncCache()
		return
	}
	if o.lastModel != "" &&
		(bytes.HasPrefix(payload[idx:], o.sameCompactPat) || bytes.HasPrefix(payload[idx:], o.sameSpacedPat)) &&
		!bytes.Contains(payload[idx+len(antigravityModelVersionKeyBytes):], antigravityModelVersionKeyBytes) &&
		!bytes.Contains(payload, antigravityUnicodeEscapeBytes) {
		return
	}
	o.observer.ObserveGemini(payload)
	o.syncCache()
}

func (o *antigravityGeminiModelObserver) observeLine(line string) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" {
		return
	}
	o.observePayloadBytes(unsafe.Slice(unsafe.StringData(payload), len(payload)))
}

func (s *AntigravityGatewayService) observeAntigravityGeminiSSELine(c *gin.Context, line string) {
	o := newAntigravityGeminiModelObserver(c)
	o.observeLine(line)
}

// antigravityClientWriter 封装流式响应的客户端写入，自动检测断开并标记。
// 断开后所有写入操作变为 no-op，调用方通过 Disconnected() 判断是否继续 drain 上游。
type antigravityClientWriter struct {
	w                gin.ResponseWriter
	flusher          http.Flusher
	disconnected     bool
	prefix           string // 日志前缀，标识来源方法
	beforeFirstWrite func()
	hasPendingEvents func() bool
	firstFlushed     bool
	pendingFlush     bool
}

func newAntigravityClientWriter(w gin.ResponseWriter, flusher http.Flusher, prefix string) *antigravityClientWriter {
	return &antigravityClientWriter{w: w, flusher: flusher, prefix: prefix}
}

// Write 写入数据到客户端，写入失败时标记断开并返回 false。
// 首帧立即 Flush 保证 TTFT，随后当 pump 缓冲队列还有待消费帧时合并 Flush。
func (cw *antigravityClientWriter) Write(p []byte) bool {
	if cw.disconnected {
		return false
	}
	cw.prepareFirstWrite()
	if _, err := cw.w.Write(p); err != nil {
		cw.markDisconnected()
		return false
	}
	if !cw.firstFlushed || cw.hasPendingEvents == nil || !cw.hasPendingEvents() {
		cw.flusher.Flush()
		cw.firstFlushed = true
		cw.pendingFlush = false
	} else {
		cw.pendingFlush = true
	}
	return true
}

// Flush 刷出已合并但尚未 Flush 的下游数据。
func (cw *antigravityClientWriter) Flush() {
	if cw.disconnected || !cw.pendingFlush {
		return
	}
	cw.flusher.Flush()
	cw.firstFlushed = true
	cw.pendingFlush = false
}

// Fprintf 格式化写入数据到客户端，写入失败时标记断开并返回 false
func (cw *antigravityClientWriter) Fprintf(format string, args ...any) bool {
	if cw.disconnected {
		return false
	}
	cw.prepareFirstWrite()
	if _, err := fmt.Fprintf(cw.w, format, args...); err != nil {
		cw.markDisconnected()
		return false
	}
	cw.flusher.Flush()
	cw.firstFlushed = true
	cw.pendingFlush = false
	return true
}

func (cw *antigravityClientWriter) Disconnected() bool { return cw.disconnected }

func (cw *antigravityClientWriter) prepareFirstWrite() {
	if cw.beforeFirstWrite == nil {
		return
	}
	prepare := cw.beforeFirstWrite
	cw.beforeFirstWrite = nil
	prepare()
}

func (cw *antigravityClientWriter) markDisconnected() {
	cw.disconnected = true
	logger.LegacyPrintf("service.antigravity_gateway", "Client disconnected during streaming (%s)", cw.prefix)
}

// antigravityStreamHasSettledWork reports whether a failed stream already
// observed upstream-reported usage, delivered metered output tokens, or
// recorded image outputs to the client, so mid-stream upstream deadlines/read
// errors preserve settled work while failover errors and zero-output upstream
// failures stay unbilled.
func antigravityStreamHasSettledWork(res *antigravityStreamResult, err error, observedImages int) bool {
	var failoverErr *UpstreamFailoverError
	if errors.As(err, &failoverErr) {
		return false
	}
	if observedImages > 0 {
		return true
	}
	if res == nil {
		return false
	}
	return res.usage.hasObservedTokens() || res.outputTokens > 0
}

// preserveAntigravityMeteredOutput records already-delivered metered output
// tokens on an attached client's mid-stream upstream error without inventing
// client-disconnect input estimates. Callers pass account and resolved model
// identities (mapped/billing model first, original model fallback) so the
// physical model output cap remains available after requestBody is released.
func preserveAntigravityMeteredOutput(usage *ClaudeUsage, outputTokens int, requestBody []byte, requestedMaxOutputTokens int, hasFinalOutput bool, account *Account, models ...string) {
	if usage == nil || usage.ImageOutputTokens > 0 || outputTokens <= 0 {
		return
	}
	modelMax := resolveModelMaxOutputTokens(nil, account, models...)
	if modelMax <= 0 && len(requestBody) > 0 {
		modelMax = resolveModelMaxOutputTokens(nil, account, extractJSONModelFromBody(requestBody))
	}
	effectiveCap := resolveIncompleteOutputTokenCap(requestedMaxOutputTokens, modelMax)
	clamped, _ := clampIncompleteOutputTokens(outputTokens, effectiveCap)
	if usage.OutputTokens == 0 || (!hasFinalOutput && clamped > usage.OutputTokens) {
		usage.OutputTokens = clamped
	}
}

// handleStreamReadError 处理上游读取错误的通用逻辑。
// 返回 (clientDisconnect, handled)：handled=true 表示错误已处理，调用方应返回已收集的 usage。
// 客户端仍在线时的 context.Canceled / context.DeadlineExceeded 均属于上游/传输中断，
// 绝不归类为 clientDisconnect。
func handleStreamReadError(err error, clientDisconnected bool, prefix string) (disconnect bool, handled bool) {
	if clientDisconnected {
		logger.LegacyPrintf("service.antigravity_gateway", "Upstream read error after client disconnect (%s): %v, returning collected usage", prefix, err)
		return true, true
	}
	return false, false
}

type antigravityScanEvent struct {
	line string
	err  error
}

type antigravitySSELinePump struct {
	events         chan antigravityScanEvent
	done           chan struct{}
	lastReadAt     int64
	maxLineSize    int
	streamInterval time.Duration
	intervalTicker *time.Ticker
	intervalCh     <-chan time.Time
}

func (s *AntigravityGatewayService) antigravityStreamConfig() (totalReadLimit int64, maxLineSize int, streamInterval time.Duration, keepaliveInterval time.Duration) {
	totalReadLimit = resolveUpstreamResponseReadLimit(nil)
	maxLineSize = defaultMaxLineSize
	if s.settingService == nil || s.settingService.cfg == nil {
		return totalReadLimit, maxLineSize, 0, 0
	}
	cfg := s.settingService.cfg
	totalReadLimit = resolveUpstreamResponseReadLimit(cfg)
	if cfg.Gateway.MaxLineSize > 0 {
		maxLineSize = cfg.Gateway.MaxLineSize
	}
	if cfg.Gateway.StreamDataIntervalTimeout > 0 {
		streamInterval = time.Duration(cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	if cfg.Gateway.StreamKeepaliveInterval > 0 {
		keepaliveInterval = time.Duration(cfg.Gateway.StreamKeepaliveInterval) * time.Second
	}
	return totalReadLimit, maxLineSize, streamInterval, keepaliveInterval
}

func newAntigravityCollectReader(body io.Reader, totalReadLimit int64, maxLineSize int) io.Reader {
	frameLimit := int64(maxLineSize)
	if frameLimit <= 0 || frameLimit > totalReadLimit {
		frameLimit = totalReadLimit
	}
	return newUpstreamErrorFrameReader(newBoundedTotalBytesReader(body, totalReadLimit), frameLimit)
}

func newAntigravitySSELinePump(reader io.Reader, maxLineSize int, streamInterval time.Duration) *antigravitySSELinePump {
	scanner := bufio.NewScanner(reader)
	scanBuf := getSSEScannerBuf64K()
	attachSSEScannerBuffer(scanner, scanBuf[:], maxLineSize)

	p := &antigravitySSELinePump{
		events:         make(chan antigravityScanEvent, 16),
		done:           make(chan struct{}),
		maxLineSize:    maxLineSize,
		streamInterval: streamInterval,
	}
	atomic.StoreInt64(&p.lastReadAt, time.Now().UnixNano())

	sendEvent := func(ev antigravityScanEvent) bool {
		select {
		case p.events <- ev:
			return true
		case <-p.done:
			return false
		}
	}
	// 独立 goroutine 读取上游，避免读取阻塞影响超时处理
	go func(scanBuf *sseScannerBuf64K) {
		defer putSSEScannerBuf64K(scanBuf)
		defer close(p.events)
		// Must run before close(events): LIFO; a send on a closed channel would panic.
		defer func() {
			if recovered := recover(); recovered != nil {
				logSSEReaderPanic("service.antigravity_gateway", "Antigravity", recovered)
				_ = sendEvent(antigravityScanEvent{err: errAntigravitySSEPanic})
			}
		}()
		for scanner.Scan() {
			atomic.StoreInt64(&p.lastReadAt, time.Now().UnixNano())
			if !sendEvent(antigravityScanEvent{line: scanner.Text()}) {
				return
			}
		}
		if err := scanner.Err(); err != nil {
			_ = sendEvent(antigravityScanEvent{err: err})
		}
	}(scanBuf)

	if streamInterval > 0 {
		p.intervalTicker = time.NewTicker(streamInterval)
		p.intervalCh = p.intervalTicker.C
	}
	return p
}

func (p *antigravitySSELinePump) stop() {
	if p.intervalTicker != nil {
		p.intervalTicker.Stop()
	}
	close(p.done)
}

func (p *antigravitySSELinePump) isIntervalExpired() bool {
	return time.Since(time.Unix(0, atomic.LoadInt64(&p.lastReadAt))) >= p.streamInterval
}

type antigravityStreamErrorSender struct {
	c             *gin.Context
	flusher       http.Flusher
	cw            *antigravityClientWriter
	directOutcome *directStreamOutcome
	sent          bool
}

func (e *antigravityStreamErrorSender) send(reason string) {
	if e.sent || e.cw.Disconnected() {
		return
	}
	e.sent = true
	e.directOutcome.MarkFailed()
	_, _ = fmt.Fprintf(e.c.Writer, "event: error\ndata: {\"error\":\"%s\"}\n\n", reason)
	e.flusher.Flush()
	MarkResponseCommitted(e.c)
}

func parseAntigravityCollectSSELine(line string, upstreamEventType *string) (string, bool) {
	trimmed := strings.TrimRight(line, "\r\n")
	if eventType, ok := extractOpenAISSEEventLine(trimmed); ok {
		*upstreamEventType = eventType
		return "", false
	}
	if trimmed == "" {
		*upstreamEventType = ""
		return "", false
	}
	if !strings.HasPrefix(trimmed, "data:") {
		return "", false
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" {
		return "", false
	}
	return payload, true
}

func (s *AntigravityGatewayService) unwrapAntigravityPayload(payload string) (origBytes, inner, rawBytes []byte, parseErr error) {
	origBytes = unsafe.Slice(unsafe.StringData(payload), len(payload))
	inner, parseErr = s.unwrapV1InternalResponse(origBytes)
	rawBytes = origBytes
	if parseErr == nil && inner != nil {
		rawBytes = inner
	}
	return origBytes, inner, rawBytes, parseErr
}

func logAntigravityMalformedFunctionCall(parsed map[string]any, contextLabel string) {
	candidates, ok := parsed["candidates"].([]any)
	if !ok || len(candidates) == 0 {
		return
	}
	cand, ok := candidates[0].(map[string]any)
	if !ok {
		return
	}
	fr, ok := cand["finishReason"].(string)
	if !ok || fr != "MALFORMED_FUNCTION_CALL" {
		return
	}
	logger.LegacyPrintf("service.antigravity_gateway", "[Antigravity] MALFORMED_FUNCTION_CALL detected in %s", contextLabel)
	if content, ok := cand["content"]; ok {
		if b, err := json.Marshal(content); err == nil {
			logger.LegacyPrintf("service.antigravity_gateway", "[Antigravity] Malformed content: %s", string(b))
		}
	}
}

func antigravityEmptyStreamFailover(logMsg string) *UpstreamFailoverError {
	logger.LegacyPrintf("service.antigravity_gateway", "%s", logMsg)
	return &UpstreamFailoverError{
		StatusCode:             http.StatusBadGateway,
		ResponseBody:           []byte(`{"error":"empty stream response from upstream"}`),
		RetryableOnSameAccount: true,
	}
}

func buildAntigravityStreamResult(
	usage *ClaudeUsage,
	firstTokenMs *int,
	clientDisconnect bool,
	meter *geminiOutputMeter,
	sawFinishReason bool,
	nonBillableUpstreamError bool,
) *antigravityStreamResult {
	if usage == nil {
		usage = &ClaudeUsage{}
	}
	return &antigravityStreamResult{
		usage:                    usage,
		firstTokenMs:             firstTokenMs,
		clientDisconnect:         clientDisconnect,
		outputTokens:             meter.tokens(),
		hasFinalOutput:           sawFinishReason && usage.OutputTokens > 0,
		nonBillableUpstreamError: nonBillableUpstreamError,
	}
}

type antigravityCollectLoopSpec struct {
	c                   *gin.Context
	resp                *http.Response
	pump                *antigravitySSELinePump
	watchClientDone     bool
	checkClientGoneEOF  bool
	tooLongLabel        string
	timeoutLabel        string
	disconnectResult    func() *antigravityStreamResult
	shouldReturnOnError func() bool
	onLine              func(line string) (*antigravityStreamResult, error, bool)
}

func runAntigravityCollectLoop(spec antigravityCollectLoopSpec) (res *antigravityStreamResult, err error, earlyReturn bool) {
	var clientDoneCh <-chan struct{}
	if spec.watchClientDone && spec.c != nil && spec.c.Request != nil && spec.c.Request.Context().Done() != nil {
		clientDoneCh = spec.c.Request.Context().Done()
		stopClose := context.AfterFunc(spec.c.Request.Context(), func() { _ = spec.resp.Body.Close() })
		defer stopClose()
	}

	for {
		if geminiClientGone(spec.c) {
			return spec.disconnectResult(), nil, true
		}
		select {
		case <-clientDoneCh:
			_ = spec.resp.Body.Close()
			return spec.disconnectResult(), nil, true
		case ev, ok := <-spec.pump.events:
			if !ok {
				if spec.checkClientGoneEOF && geminiClientGone(spec.c) {
					return spec.disconnectResult(), nil, true
				}
				return nil, nil, false
			}
			if ev.err != nil {
				if errors.Is(ev.err, errAntigravitySSEPanic) {
					return nil, errAntigravitySSEPanic, true
				}
				if errors.Is(ev.err, bufio.ErrTooLong) {
					logger.LegacyPrintf("service.antigravity_gateway", "SSE line too long (%s): max_size=%d error=%v", spec.tooLongLabel, spec.pump.maxLineSize, ev.err)
				}
				if geminiClientGone(spec.c) {
					return spec.disconnectResult(), nil, true
				}
				if spec.shouldReturnOnError != nil && spec.shouldReturnOnError() {
					return nil, nil, false
				}
				return nil, normalizeNonClientCancelError(ev.err), true
			}
			if stopRes, stopErr, stop := spec.onLine(ev.line); stop {
				return stopRes, stopErr, true
			}
		case <-spec.pump.intervalCh:
			if !spec.pump.isIntervalExpired() {
				continue
			}
			logger.LegacyPrintf("service.antigravity_gateway", "Stream data interval timeout (%s)", spec.timeoutLabel)
			if spec.shouldReturnOnError != nil && spec.shouldReturnOnError() {
				return nil, nil, false
			}
			return nil, fmt.Errorf("stream data interval timeout"), true
		}
	}
}

type antigravityStreamLoopSpec struct {
	c                       *gin.Context
	pump                    *antigravitySSELinePump
	cw                      *antigravityClientWriter
	errSender               *antigravityStreamErrorSender
	prefix                  string
	keepaliveCh             <-chan time.Time
	sendErrorEventOnPanic   bool
	wrapReadErr             bool
	disconnectResult        func() *antigravityStreamResult
	buildErrorResult        func(clientDisconnect bool) *antigravityStreamResult
	buildTooLongResult      func() *antigravityStreamResult
	buildTimeoutResult      func() *antigravityStreamResult
	onEOF                   func() (*antigravityStreamResult, error)
	onBeforeReadOrIdleError func() (*antigravityStreamResult, error, bool)
	onLine                  func(line string) (*antigravityStreamResult, error, bool)
	onKeepalive             func() (*antigravityStreamResult, error, bool)
}

func runAntigravityStreamLoop(spec antigravityStreamLoopSpec) (*antigravityStreamResult, error) {
	for {
		if spec.cw.Disconnected() || geminiClientGone(spec.c) {
			spec.cw.Flush()
			return spec.disconnectResult(), nil
		}
		select {
		case ev, ok := <-spec.pump.events:
			if !ok {
				spec.cw.Flush()
				return spec.onEOF()
			}
			if ev.err != nil {
				spec.cw.Flush()
				if errors.Is(ev.err, errAntigravitySSEPanic) {
					if spec.sendErrorEventOnPanic {
						spec.errSender.send("stream_read_error")
					}
					return spec.buildErrorResult(false), errAntigravitySSEPanic
				}
				if disconnect, handled := handleStreamReadError(ev.err, isGinClientStreamDisconnect(spec.c, spec.cw.Disconnected(), geminiClientGone(spec.c)), spec.prefix); handled {
					return spec.buildErrorResult(disconnect), nil
				}
				if spec.onBeforeReadOrIdleError != nil {
					if r, e, handled := spec.onBeforeReadOrIdleError(); handled {
						return r, e
					}
				}
				readErr := normalizeNonClientCancelError(ev.err)
				if errors.Is(readErr, bufio.ErrTooLong) {
					logger.LegacyPrintf("service.antigravity_gateway", "SSE line too long (antigravity): max_size=%d error=%v", spec.pump.maxLineSize, readErr)
					spec.errSender.send("response_too_large")
					return spec.buildTooLongResult(), readErr
				}
				spec.errSender.send("stream_read_error")
				if spec.wrapReadErr {
					return spec.buildErrorResult(false), fmt.Errorf("stream read error: %w", readErr)
				}
				return spec.buildErrorResult(false), readErr
			}
			if r, e, stop := spec.onLine(ev.line); stop {
				spec.cw.Flush()
				return r, e
			}
			if len(spec.pump.events) == 0 {
				spec.cw.Flush()
			}
		case <-spec.pump.intervalCh:
			if !spec.pump.isIntervalExpired() {
				continue
			}
			spec.cw.Flush()
			if spec.cw.Disconnected() || geminiClientGone(spec.c) {
				logger.LegacyPrintf("service.antigravity_gateway", "Upstream timeout after client disconnect (%s), returning collected usage", spec.prefix)
				return spec.disconnectResult(), nil
			}
			if spec.onBeforeReadOrIdleError != nil {
				if r, e, handled := spec.onBeforeReadOrIdleError(); handled {
					return r, e
				}
			}
			logger.LegacyPrintf("service.antigravity_gateway", "Stream data interval timeout (antigravity)")
			spec.errSender.send("stream_timeout")
			return spec.buildTimeoutResult(), fmt.Errorf("stream data interval timeout")
		case <-spec.keepaliveCh:
			spec.cw.Flush()
			if r, e, stop := spec.onKeepalive(); stop {
				return r, e
			}
		}
	}
}

func (s *AntigravityGatewayService) handleGeminiStreamingResponse(c *gin.Context, resp *http.Response, startTime time.Time) (*antigravityStreamResult, error) {
	if upstreamResponseModelObserverFromContext(c) == nil {
		beginUpstreamResponseModelObservation(c)
	}
	// 上游已确认 2xx 才开始允许 pre-header 心跳写下游（Messages 入口有 gate）。
	ArmOpenAIStreamSSEKeepalive(c)
	c.Status(resp.StatusCode)
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "text/event-stream; charset=utf-8"
	}
	c.Header("Content-Type", contentType)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	directOutcome := newDirectStreamOutcome(context.Background(), c, resp)
	directOutcome.Enable()
	directOutcome.MarkOutputCommitted()
	defer directOutcome.Finish()

	totalReadLimit, maxLineSize, streamInterval, keepaliveInterval := s.antigravityStreamConfig()
	pump := newAntigravitySSELinePump(newUpstreamErrorFrameReader(resp.Body, totalReadLimit), maxLineSize, streamInterval)
	defer pump.stop()
	defer func() { _ = resp.Body.Close() }()

	var counters geminiUsageCounters
	usage := &ClaudeUsage{}
	var firstTokenMs *int

	lastDataAt := time.Now()
	var keepaliveTimer *time.Timer
	var keepaliveCh <-chan time.Time
	if keepaliveInterval > 0 {
		keepaliveTimer = time.NewTimer(keepaliveInterval)
		defer keepaliveTimer.Stop()
		keepaliveCh = keepaliveTimer.C
	}

	modelObserver := newAntigravityGeminiModelObserver(c)
	cw := newAntigravityClientWriter(c.Writer, flusher, "antigravity gemini")
	cw.hasPendingEvents = func() bool { return len(pump.events) > 0 }
	errSender := &antigravityStreamErrorSender{c: c, flusher: flusher, cw: cw, directOutcome: directOutcome}
	framer := geminiNativeSSEFramer{appendNewline: true, translateCommentToPing: keepaliveInterval == 0}
	nonBillableUpstreamError := false
	var meter geminiOutputMeter
	sawFinishReason := false
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)

	return runAntigravityStreamLoop(antigravityStreamLoopSpec{
		c:                     c,
		pump:                  pump,
		cw:                    cw,
		errSender:             errSender,
		prefix:                "antigravity gemini",
		keepaliveCh:           keepaliveCh,
		sendErrorEventOnPanic: true,
		disconnectResult: func() *antigravityStreamResult {
			return buildAntigravityStreamResult(usage, firstTokenMs, true, &meter, sawFinishReason, nonBillableUpstreamError)
		},
		buildErrorResult: func(clientDisconnect bool) *antigravityStreamResult {
			return buildAntigravityStreamResult(usage, firstTokenMs, clientDisconnect, &meter, sawFinishReason, nonBillableUpstreamError)
		},
		buildTooLongResult: func() *antigravityStreamResult {
			return &antigravityStreamResult{usage: usage, firstTokenMs: firstTokenMs}
		},
		buildTimeoutResult: func() *antigravityStreamResult {
			return &antigravityStreamResult{usage: usage, firstTokenMs: firstTokenMs, nonBillableUpstreamError: nonBillableUpstreamError}
		},
		onEOF: func() (*antigravityStreamResult, error) {
			return buildAntigravityStreamResult(usage, firstTokenMs, cw.Disconnected() || geminiClientGone(c), &meter, sawFinishReason, nonBillableUpstreamError), nil
		},
		onLine: func(line string) (*antigravityStreamResult, error, bool) {
			kind, payload, framed := framer.Classify(line)
			switch kind {
			case geminiSSELineSkip:
				return nil, nil, false
			case geminiSSELineEmit, geminiSSELineOther:
				if kind == geminiSSELineOther {
					modelObserver.observeLine(line)
				}
				cw.Write(framed)
				lastDataAt = time.Now()
				return nil, nil, false
			}

			// 解包 v1internal 响应（零拷贝切片）
			origBytes, _, rawBytes, _ := s.unwrapAntigravityPayload(payload)
			modelObserver.observePayloadBytes(origBytes)

			isKeepaliveObj := !framer.IsErrorEvent() && isGeminiEmptyKeepalivePayload(rawBytes)
			if isKeepaliveObj && framer.SuppressKeepalive() {
				return nil, nil, false
			}
			isPresetFiller := !framer.IsErrorEvent() && !isKeepaliveObj && zerooutputdiag.IsGeminiPresetFillerPayload(rawBytes)
			sig, _ := detectGeminiResponseSignal(rawBytes, framer.EventType())
			nonBillableUpstreamError = geminiNativeErrorBillingSignal(nonBillableUpstreamError, sig)

			hasFinish := geminiChunkHasFinishReason(rawBytes)
			if hasFinish {
				sawFinishReason = true
			}
			framer.ObserveTerminal(rawBytes, hasFinish)
			if u := counters.observe(rawBytes); u != nil {
				usage = u
			}
			var observedBytes int
			if !isPresetFiller {
				observedBytes = meter.observe(rawBytes)
			}
			if finBytes, ok := antigravityFinancialErrorPayload(sig, rawBytes, origBytes); ok {
				directOutcome.MarkFailed()
				if !cw.Disconnected() {
					WriteUpstreamFinancialError(c, sig.Status, finBytes)
				}
				return &antigravityStreamResult{
					usage:                    usage,
					firstTokenMs:             firstTokenMs,
					clientDisconnect:         cw.Disconnected() || geminiClientGone(c),
					nonBillableUpstreamError: true,
				}, nil, true
			}
			if sig.Kind == geminiSignalError || framer.IsErrorEvent() {
				directOutcome.MarkFailed()
			} else if observedBytes > 0 {
				nonBillableUpstreamError = false
				directOutcome.MarkTextDelta()
			}
			if bytes.Contains(rawBytes, geminiMalformedFnCallNeedle) {
				var parsed map[string]any
				if json.Unmarshal(rawBytes, &parsed) == nil {
					logAntigravityMalformedFunctionCall(parsed, "forward stream")
				}
			}

			if firstTokenMs == nil && !isKeepaliveObj && !isPresetFiller {
				ms := int(time.Since(startTime).Milliseconds())
				firstTokenMs = &ms
			}

			clientBytes := rawBytes
			isErrorFrame := sig.Kind == geminiSignalError || framer.IsErrorEvent()
			if ContextShouldRedactUpstreamErrors(c) {
				if isErrorFrame {
					clientBytes = clientprivacy.JSONWithStatus(rawBytes, sig.Status)
				} else if bytes.Contains(rawBytes, []byte(`"error"`)) || bytes.Contains(rawBytes, []byte(`"response.failed"`)) {
					clientBytes = sanitizeClientUpstreamErrorBody(http.StatusOK, rawBytes)
				}
			} else if isErrorFrame && clientprivacy.HasVendorPromoBytes(rawBytes) {
				clientBytes = clientprivacy.JSONWithStatus(rawBytes, sig.Status)
			}
			if cw.Write(framer.FrameDataTerminated(clientBytes)) {
				observeGeminiImageOutputs(c, rawBytes)
			}
			lastDataAt = time.Now()
			if observedBytes > 0 {
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
					_ = resp.Body.Close()
					logger.LegacyPrintf("service.antigravity_gateway", "Stream output hold top-up failed, aborting upstream (antigravity gemini): error=%v", topUpErr)
					res := buildAntigravityStreamResult(usage, firstTokenMs, cw.Disconnected() || geminiClientGone(c), &meter, sawFinishReason, false)
					res.balanceAborted = true
					return res, wrapStreamOutputHoldTopUpFailure(topUpErr), true
				}
			}
			return nil, nil, false
		},
		onKeepalive: func() (*antigravityStreamResult, error, bool) {
			if cw.Disconnected() || geminiClientGone(c) {
				return buildAntigravityStreamResult(usage, firstTokenMs, true, &meter, sawFinishReason, nonBillableUpstreamError), nil, true
			}
			if framer.SuppressKeepalive() {
				return nil, nil, false
			}
			if framer.MidEvent() {
				keepaliveTimer.Reset(keepaliveInterval)
				return nil, nil, false
			}
			if elapsed := time.Since(lastDataAt); elapsed < keepaliveInterval {
				keepaliveTimer.Reset(keepaliveInterval - elapsed)
				return nil, nil, false
			}
			// Gemini 原生 SSE keepalive：使用空 JSON 帧 `data: {}\n\n` 而非注释 `:\n\n`，
			// 避免 Google 官方 Go/Python/legacy-JS SDK 解析注释行崩溃，同时保持代理连接活跃。
			if !cw.Write(geminiNativeSSEKeepaliveBytes) {
				logger.LegacyPrintf("service.antigravity_gateway", "Client disconnected during keepalive ping (antigravity gemini), closing upstream")
				return nil, nil, false
			}
			lastDataAt = time.Now()
			keepaliveTimer.Reset(keepaliveInterval)
			return nil, nil, false
		},
	})
}

// handleGeminiStreamToNonStreaming 读取上游流式响应，合并为非流式响应返回给客户端
// Gemini 流式响应是增量的，需要累积所有 chunk 的内容
func (s *AntigravityGatewayService) handleGeminiStreamToNonStreaming(c *gin.Context, resp *http.Response, startTime time.Time) (*antigravityStreamResult, error) {
	if upstreamResponseModelObserverFromContext(c) == nil {
		beginUpstreamResponseModelObservation(c)
	}
	totalReadLimit, maxLineSize, streamInterval, _ := s.antigravityStreamConfig()
	pump := newAntigravitySSELinePump(newAntigravityCollectReader(resp.Body, totalReadLimit, maxLineSize), maxLineSize, streamInterval)
	defer pump.stop()
	defer func() { _ = resp.Body.Close() }()

	var counters geminiUsageCounters
	usage := &ClaudeUsage{}
	var firstTokenMs *int
	var last map[string]any
	var lastWithParts map[string]any
	var collectedImageParts []map[string]any // 收集所有包含图片的 parts
	var collectedTextParts []string          // 收集所有文本片段
	var meter geminiOutputMeter
	sawFinishReason := false
	upstreamEventType := ""
	nonBillableUpstreamError := false
	var lastError map[string]any
	lastErrorStatus := 0
	modelObserver := newAntigravityGeminiModelObserver(c)
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)

	if earlyRes, earlyErr, stopped := runAntigravityCollectLoop(antigravityCollectLoopSpec{
		c:            c,
		resp:         resp,
		pump:         pump,
		tooLongLabel: "antigravity non-stream",
		timeoutLabel: "antigravity non-stream",
		disconnectResult: func() *antigravityStreamResult {
			return buildAntigravityStreamResult(usage, firstTokenMs, true, &meter, sawFinishReason, nonBillableUpstreamError)
		},
		shouldReturnOnError: func() bool {
			return nonBillableUpstreamError && lastError != nil
		},
		onLine: func(line string) (*antigravityStreamResult, error, bool) {
			payload, ok := parseAntigravityCollectSSELine(line, &upstreamEventType)
			if !ok {
				return nil, nil, false
			}

			origBytes, inner, rawBytes, parseErr := s.unwrapAntigravityPayload(payload)
			modelObserver.observePayloadBytes(origBytes)
			sig, _ := detectGeminiResponseSignal(rawBytes, upstreamEventType)
			nonBillableUpstreamError = geminiNativeErrorBillingSignal(nonBillableUpstreamError, sig)
			if finBytes, ok := antigravityFinancialErrorPayload(sig, rawBytes, origBytes); ok {
				WriteUpstreamFinancialError(c, sig.Status, finBytes)
				return &antigravityStreamResult{usage: usage, firstTokenMs: firstTokenMs, nonBillableUpstreamError: true}, nil, true
			}
			if parseErr != nil {
				return nil, nil, false
			}

			var parsed map[string]any
			if err := json.Unmarshal(rawBytes, &parsed); err != nil {
				return nil, nil, false
			}
			if sig.Kind == geminiSignalError {
				lastError = parsed
				lastErrorStatus = sig.Status
				if u := counters.observe(rawBytes); u != nil {
					usage = u
				}
				return nil, nil, false
			}

			if firstTokenMs == nil {
				ms := int(time.Since(startTime).Milliseconds())
				firstTokenMs = &ms
			}

			last = parsed
			if geminiChunkHasFinishReason(inner) {
				sawFinishReason = true
			}
			if u := counters.observe(inner); u != nil {
				usage = u
			}
			if observedBytes := meter.observe(inner); observedBytes > 0 {
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
					_ = resp.Body.Close()
					status, _, msg := balanceHoldAbortClientError(topUpErr)
					c.JSON(status, gin.H{
						"error": gin.H{
							"code":    status,
							"message": msg,
							"status":  http.StatusText(status),
						},
					})
					res := buildAntigravityStreamResult(usage, firstTokenMs, false, &meter, sawFinishReason, false)
					res.balanceAborted = true
					return res, wrapStreamOutputHoldTopUpFailure(topUpErr), true
				}
			}

			logAntigravityMalformedFunctionCall(parsed, "forward non-stream collect")

			if parts := extractGeminiParts(parsed); len(parts) > 0 {
				lastWithParts = parsed
				for _, part := range parts {
					if inlineData, ok := part["inlineData"].(map[string]any); ok {
						collectedImageParts = append(collectedImageParts, part)
						_ = inlineData
					}
					if text, ok := part["text"].(string); ok && text != "" {
						collectedTextParts = append(collectedTextParts, text)
					}
				}
			} else {
				mergeGeminiFrameWithoutParts(lastWithParts, parsed)
			}
			return nil, nil, false
		},
	}); stopped {
		return earlyRes, earlyErr
	}

	if nonBillableUpstreamError && lastError != nil {
		respBody, err := json.Marshal(lastError)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal response: %w", err)
		}
		if ContextShouldRedactUpstreamErrors(c) || clientprivacy.HasVendorPromoBytes(respBody) {
			respBody = clientprivacy.JSONWithStatus(respBody, lastErrorStatus)
		}
		c.Data(http.StatusOK, "application/json", respBody)
		return &antigravityStreamResult{
			usage:                    usage,
			firstTokenMs:             firstTokenMs,
			nonBillableUpstreamError: true,
		}, nil
	}

	finalResponse := pickGeminiCollectResult(last, lastWithParts)
	if last == nil && lastWithParts == nil {
		return nil, antigravityEmptyStreamFailover("[antigravity-Forward] warning: empty stream response (gemini non-stream), triggering failover")
	}

	if len(collectedImageParts) > 0 {
		finalResponse = mergeImagePartsToResponse(finalResponse, collectedImageParts)
	}
	if len(collectedTextParts) > 0 {
		finalResponse = mergeTextPartsToResponse(finalResponse, collectedTextParts)
	}

	respBody, err := json.Marshal(finalResponse)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}
	if nonBillableUpstreamError && (ContextShouldRedactUpstreamErrors(c) || clientprivacy.HasVendorPromoBytes(respBody)) {
		respBody = clientprivacy.JSONWithStatus(respBody, lastErrorStatus)
	}
	observeGeminiImageOutputs(c, respBody)
	c.Data(http.StatusOK, "application/json", respBody)

	return &antigravityStreamResult{
		usage:                    usage,
		firstTokenMs:             firstTokenMs,
		nonBillableUpstreamError: nonBillableUpstreamError,
	}, nil
}

// getOrCreateGeminiParts 获取 Gemini 响应的 parts 结构，返回深拷贝和更新回调
func getOrCreateGeminiParts(response map[string]any) (result map[string]any, existingParts []any, setParts func([]any)) {
	// 深拷贝 response
	result = make(map[string]any)
	for k, v := range response {
		result[k] = v
	}

	// 获取或创建 candidates
	candidates, ok := result["candidates"].([]any)
	if !ok || len(candidates) == 0 {
		candidates = []any{map[string]any{}}
	}

	// 获取第一个 candidate
	candidate, ok := candidates[0].(map[string]any)
	if !ok {
		candidate = make(map[string]any)
		candidates[0] = candidate
	}

	// 获取或创建 content
	content, ok := candidate["content"].(map[string]any)
	if !ok {
		content = map[string]any{"role": "model"}
		candidate["content"] = content
	}

	// 获取现有 parts
	existingParts, ok = content["parts"].([]any)
	if !ok {
		existingParts = []any{}
	}

	// 返回更新回调
	setParts = func(newParts []any) {
		content["parts"] = newParts
		result["candidates"] = candidates
	}

	return result, existingParts, setParts
}

// mergeCollectedPartsToResponse 将收集的所有 parts 合并到 Gemini 响应中
// 这个函数会合并所有类型的 parts：text、thinking、functionCall、inlineData 等
// 保持原始顺序，只合并连续的普通 text parts
func mergeCollectedPartsToResponse(response map[string]any, collectedParts []map[string]any) map[string]any {
	if len(collectedParts) == 0 {
		return response
	}

	result, _, setParts := getOrCreateGeminiParts(response)

	// 合并策略：
	// 1. 保持原始顺序
	// 2. 连续的普通 text parts 合并为一个
	// 3. thinking、functionCall、inlineData 等保持原样
	var mergedParts []any
	var textBuffer strings.Builder

	flushTextBuffer := func() {
		if textBuffer.Len() > 0 {
			mergedParts = append(mergedParts, map[string]any{
				"text": textBuffer.String(),
			})
			textBuffer.Reset()
		}
	}

	for _, part := range collectedParts {
		// 检查是否是普通 text part
		if text, ok := part["text"].(string); ok {
			// 检查是否有 thought 标记
			if thought, _ := part["thought"].(bool); thought {
				// thinking part，先刷新 text buffer，然后保留原样
				flushTextBuffer()
				mergedParts = append(mergedParts, part)
			} else {
				// 普通 text，累积到 buffer
				_, _ = textBuffer.WriteString(text)
			}
		} else {
			// 非 text part（functionCall、inlineData 等），先刷新 text buffer，然后保留原样
			flushTextBuffer()
			mergedParts = append(mergedParts, part)
		}
	}

	// 刷新剩余的 text
	flushTextBuffer()

	setParts(mergedParts)
	return result
}

// mergeImagePartsToResponse 将收集到的图片 parts 合并到 Gemini 响应中
func mergeImagePartsToResponse(response map[string]any, imageParts []map[string]any) map[string]any {
	if len(imageParts) == 0 {
		return response
	}

	result, existingParts, setParts := getOrCreateGeminiParts(response)

	// 检查现有 parts 中是否已经有图片
	for _, p := range existingParts {
		if pm, ok := p.(map[string]any); ok {
			if _, hasInline := pm["inlineData"]; hasInline {
				return result // 已有图片，不重复添加
			}
		}
	}

	// 添加收集到的图片 parts
	for _, imgPart := range imageParts {
		existingParts = append(existingParts, imgPart)
	}
	setParts(existingParts)
	return result
}

// mergeTextPartsToResponse 将收集到的文本合并到 Gemini 响应中
func mergeTextPartsToResponse(response map[string]any, textParts []string) map[string]any {
	if len(textParts) == 0 {
		return response
	}

	mergedText := strings.Join(textParts, "")
	result, existingParts, setParts := getOrCreateGeminiParts(response)

	// 查找并更新第一个 text part，或创建新的
	newParts := make([]any, 0, len(existingParts)+1)
	textUpdated := false

	for _, p := range existingParts {
		pm, ok := p.(map[string]any)
		if !ok {
			newParts = append(newParts, p)
			continue
		}
		if _, hasText := pm["text"]; hasText && !textUpdated {
			// 用累积的文本替换
			newPart := make(map[string]any)
			for k, v := range pm {
				newPart[k] = v
			}
			newPart["text"] = mergedText
			newParts = append(newParts, newPart)
			textUpdated = true
		} else {
			newParts = append(newParts, pm)
		}
	}

	if !textUpdated {
		newParts = append([]any{map[string]any{"text": mergedText}}, newParts...)
	}

	setParts(newParts)
	return result
}

func (s *AntigravityGatewayService) writeClaudeError(c *gin.Context, status int, errType, message string) error {
	MarkResponseCommitted(c)
	c.JSON(status, gin.H{
		"type":  "error",
		"error": gin.H{"type": errType, "message": ClientUpstreamErrorMessage(message)},
	})
	return fmt.Errorf("%s", message)
}

// WriteMappedClaudeError 导出版本，供 handler 层使用（如 fallback 错误处理）
func (s *AntigravityGatewayService) WriteMappedClaudeError(c *gin.Context, account *Account, upstreamStatus int, upstreamRequestID string, body []byte) error {
	return s.writeMappedClaudeError(c, account, upstreamStatus, upstreamRequestID, body)
}

func (s *AntigravityGatewayService) writeMappedClaudeError(c *gin.Context, account *Account, upstreamStatus int, upstreamRequestID string, body []byte) error {

	defer GuardUpstreamFinancialError(c, upstreamStatus, body)()
	MarkResponseCommitted(c)
	MarkClaudeSafeguardError(c, claudeAccountPlatform(account), upstreamStatus, body, nil)
	upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
	logBody, maxBytes := s.getLogConfig()
	upstreamDetail := s.getUpstreamErrorDetail(body)
	setOpsUpstreamError(c, upstreamStatus, upstreamMsg, upstreamDetail)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: upstreamStatus,
		UpstreamRequestID:  upstreamRequestID,
		Kind:               "http_error",
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})

	// 记录上游错误详情便于排障（可选：由配置控制；不回显到客户端）
	if logBody {
		logger.LegacyPrintf("service.antigravity_gateway", "[antigravity-Forward] upstream_error status=%d body=%s", upstreamStatus, truncateForLog(body, maxBytes))
	}

	// 检查错误透传规则
	if ptStatus, ptErrType, ptErrMsg, matched := applyErrorPassthroughRule(
		c, account.Platform, upstreamStatus, body,
		0, "", "",
	); matched {
		c.JSON(ptStatus, gin.H{
			"type":  "error",
			"error": gin.H{"type": ptErrType, "message": ptErrMsg},
		})
		if upstreamMsg == "" {
			return fmt.Errorf("upstream error: %d", upstreamStatus)
		}
		return fmt.Errorf("upstream error: %d message=%s", upstreamStatus, upstreamMsg)
	}

	var statusCode int
	var errType, errMsg string

	switch upstreamStatus {
	case 400:
		statusCode = http.StatusBadRequest
		errType = "invalid_request_error"
		errMsg = getPassthroughOrDefault(upstreamMsg, "Invalid request")
	case 401:
		statusCode = http.StatusBadGateway
		errType = "authentication_error"
		errMsg = "Upstream authentication failed"
	case 403:
		statusCode = http.StatusBadGateway
		errType = "permission_error"
		errMsg = "Upstream access forbidden"
	case 429:
		statusCode = http.StatusTooManyRequests
		errType = "rate_limit_error"
		errMsg = "Upstream rate limit exceeded"
	case 529:
		statusCode = http.StatusServiceUnavailable
		errType = "overloaded_error"
		errMsg = "Upstream service overloaded"
	default:
		statusCode = http.StatusBadGateway
		errType = "upstream_error"
		errMsg = "Upstream request failed"
	}

	c.JSON(statusCode, gin.H{
		"type":  "error",
		"error": gin.H{"type": errType, "message": ClientUpstreamErrorMessage(errMsg)},
	})
	if upstreamMsg == "" {
		return fmt.Errorf("upstream error: %d", upstreamStatus)
	}
	return fmt.Errorf("upstream error: %d message=%s", upstreamStatus, upstreamMsg)
}

func (s *AntigravityGatewayService) writeGoogleError(c *gin.Context, status int, message string) error {
	if WriteGoogleSSEErrorIfCommitted(c, status, message) {
		return fmt.Errorf("%s", message)
	}
	MarkResponseCommitted(c)
	statusStr := "UNKNOWN"
	switch status {
	case 400:
		statusStr = "INVALID_ARGUMENT"
	case 404:
		statusStr = "NOT_FOUND"
	case 429:
		statusStr = "RESOURCE_EXHAUSTED"
	case 500:
		statusStr = "INTERNAL"
	case 502, 503:
		statusStr = "UNAVAILABLE"
	}

	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    status,
			"message": ClientUpstreamErrorMessage(message),
			"status":  statusStr,
		},
	})
	return fmt.Errorf("%s", message)
}

// collectClaudeStreamResponse 收集上游流式响应，转换为 Claude 非流式格式返回
// 用于处理客户端非流式请求但上游只支持流式的情况
func (s *AntigravityGatewayService) collectClaudeStreamResponse(c *gin.Context, resp *http.Response, startTime time.Time, originalModel string) ([]byte, *antigravityStreamResult, error) {
	if upstreamResponseModelObserverFromContext(c) == nil {
		beginUpstreamResponseModelObservation(c)
	}
	totalReadLimit, maxLineSize, streamInterval, _ := s.antigravityStreamConfig()
	pump := newAntigravitySSELinePump(newAntigravityCollectReader(resp.Body, totalReadLimit, maxLineSize), maxLineSize, streamInterval)
	defer pump.stop()
	defer func() { _ = resp.Body.Close() }()

	var firstTokenMs *int
	var last map[string]any
	var lastWithParts map[string]any
	var collectedParts []map[string]any // 收集所有 parts（包括 text、thinking、functionCall、inlineData 等）
	var meaningfulResponse bool
	var meter geminiOutputMeter
	var counters geminiUsageCounters
	var observedUsage *ClaudeUsage
	sawFinishReason := false
	upstreamEventType := ""
	nonBillableUpstreamError := false
	var errorSignal geminiResponseSignal
	var errorRaw []byte
	modelObserver := newAntigravityGeminiModelObserver(c)
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)

	if earlyRes, earlyErr, stopped := runAntigravityCollectLoop(antigravityCollectLoopSpec{
		c:                  c,
		resp:               resp,
		pump:               pump,
		watchClientDone:    true,
		checkClientGoneEOF: true,
		tooLongLabel:       "antigravity claude non-stream",
		timeoutLabel:       "antigravity claude non-stream",
		disconnectResult: func() *antigravityStreamResult {
			return buildAntigravityStreamResult(observedUsage, firstTokenMs, true, &meter, sawFinishReason, nonBillableUpstreamError)
		},
		shouldReturnOnError: func() bool {
			return nonBillableUpstreamError
		},
		onLine: func(line string) (*antigravityStreamResult, error, bool) {
			payload, ok := parseAntigravityCollectSSELine(line, &upstreamEventType)
			if !ok {
				return nil, nil, false
			}

			origBytes, inner, rawBytes, parseErr := s.unwrapAntigravityPayload(payload)
			if upstreamEventType == "error" || geminiPayloadMayCarrySignal(rawBytes) || geminiPayloadMayCarrySignal(origBytes) || bytes.Contains(rawBytes, []byte(`"failed"`)) || bytes.Contains(rawBytes, []byte(`"response.failed"`)) {
				sig, _ := detectGeminiResponseSignal(rawBytes, upstreamEventType)
				if finBytes, ok := antigravityFinancialErrorPayload(sig, rawBytes, origBytes); ok {
					setOpsUpstreamError(c, http.StatusBadGateway, extractUpstreamErrorMessage(finBytes), "")
					WriteUpstreamFinancialError(c, sig.Status, finBytes)
					u := observedUsage
					if u == nil {
						u = counters.observe(rawBytes)
					}
					if u == nil {
						u = &ClaudeUsage{}
					}
					return &antigravityStreamResult{
						usage:                    u,
						firstTokenMs:             firstTokenMs,
						nonBillableUpstreamError: true,
					}, nil, true
				}
				nonBillableUpstreamError = geminiNativeErrorBillingSignal(nonBillableUpstreamError, sig)
				if sig.Kind == geminiSignalError {
					errorSignal = sig
					errorRaw = append(errorRaw[:0], rawBytes...)
					if u := counters.observe(rawBytes); u != nil {
						observedUsage = u
					}
					return nil, nil, false
				}
			}
			if parseErr != nil {
				return nil, nil, false
			}
			if geminiChunkHasFinishReason(inner) {
				sawFinishReason = true
			}
			observedBytes := meter.observe(inner)
			if u := counters.observe(inner); u != nil {
				observedUsage = u
			}
			if observedBytes > 0 {
				nonBillableUpstreamError = false
				errorSignal = geminiResponseSignal{}
				errorRaw = nil
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
					_ = resp.Body.Close()
					res := buildAntigravityStreamResult(observedUsage, firstTokenMs, false, &meter, sawFinishReason, false)
					res.balanceAborted = true
					return res, wrapStreamOutputHoldTopUpFailure(topUpErr), true
				}
			}
			modelObserver.observePayloadBytes(inner)

			var parsed map[string]any
			if err := json.Unmarshal(inner, &parsed); err != nil {
				return nil, nil, false
			}

			last = parsed
			parts := extractGeminiParts(parsed)
			if len(parts) > 0 {
				lastWithParts = parsed
				collectedParts = append(collectedParts, parts...)
			} else {
				mergeGeminiFrameWithoutParts(lastWithParts, parsed)
			}
			if len(parts) > 0 || strings.TrimSpace(extractGeminiFinishReason(parsed)) != "" {
				meaningfulResponse = true
				if firstTokenMs == nil {
					ms := int(time.Since(startTime).Milliseconds())
					firstTokenMs = &ms
				}
			}
			return nil, nil, false
		},
	}); stopped {
		return nil, earlyRes, earlyErr
	}

	if nonBillableUpstreamError {
		status, errType, errMsg := resolveAntigravityClaudeErrorSignal(errorSignal, errorRaw)
		setOpsUpstreamError(c, status, errMsg, "")
		MarkOpsStreamFailure(c, errType, errorSignal.Reason, errMsg, status)
		clientErrType, clientErrMsg := sanitizeClientUpstreamErrorTypeAndMessageForContext(c, status, errType, errMsg)
		MarkResponseCommitted(c)
		c.JSON(status, gin.H{
			"type":  "error",
			"error": gin.H{"type": clientErrType, "message": clientErrMsg},
		})
		u := observedUsage
		if u == nil {
			u = &ClaudeUsage{}
		}
		streamRes := &antigravityStreamResult{
			usage:                    u,
			firstTokenMs:             firstTokenMs,
			nonBillableUpstreamError: true,
		}
		streamErr := &AnthropicPassthroughStreamError{
			StatusCode:      status,
			ErrorType:       errType,
			Message:         errMsg,
			RawData:         errorSignal.Detail,
			ResponseWritten: true,
		}
		return nil, streamRes, streamErr
	}
	if !meaningfulResponse {
		return nil, nil, antigravityEmptyStreamFailover("[antigravity-Forward] warning: empty stream response (claude non-stream), triggering failover")
	}

	finalResponse := pickGeminiCollectResult(last, lastWithParts)
	if len(collectedParts) > 0 {
		finalResponse = mergeCollectedPartsToResponse(finalResponse, collectedParts)
	}

	geminiBody, err := json.Marshal(finalResponse)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal gemini response: %w", err)
	}

	claudeResp, agUsage, err := antigravity.TransformGeminiToClaude(geminiBody, originalModel)
	if err != nil {
		logger.LegacyPrintf("service.antigravity_gateway", "[antigravity-Forward] transform_error error=%v body=%s", err, string(geminiBody))
		return nil, nil, fmt.Errorf("failed to parse upstream response: %w", err)
	}

	usage := &ClaudeUsage{
		InputTokens:              agUsage.InputTokens,
		OutputTokens:             agUsage.OutputTokens,
		CacheCreationInputTokens: agUsage.CacheCreationInputTokens,
		CacheReadInputTokens:     agUsage.CacheReadInputTokens,
		ImageOutputTokens:        agUsage.ImageOutputTokens,
	}
	if observedUsage != nil {
		usage = observedUsage
	}

	return claudeResp, &antigravityStreamResult{usage: usage, firstTokenMs: firstTokenMs}, nil
}

// handleClaudeStreamToNonStreaming 收集上游流式响应，转换为 Claude 非流式格式返回
// 用于处理客户端非流式请求但上游只支持流式的情况
func (s *AntigravityGatewayService) handleClaudeStreamToNonStreaming(c *gin.Context, resp *http.Response, startTime time.Time, originalModel string) (*antigravityStreamResult, error) {
	claudeResp, streamRes, err := s.collectClaudeStreamResponse(c, resp, startTime, originalModel)
	if err != nil {
		if isBalanceHoldTopUpError(err) || (streamRes != nil && streamRes.balanceAborted) {
			status, errType, msg := balanceHoldAbortClientError(err)
			_ = s.writeClaudeError(c, status, errType, msg)
			return streamRes, err
		}
		if streamRes != nil && streamRes.nonBillableUpstreamError {
			return streamRes, err
		}
		var failoverErr *UpstreamFailoverError
		if errors.As(err, &failoverErr) {
			return nil, err
		}

		if isGinClientContextErrorMatch(c, err) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}

		errMsg := "Failed to parse upstream response"
		errType := "upstream_error"
		if strings.Contains(err.Error(), "stream data interval timeout") {
			errMsg = "Upstream stream data interval timeout"
			errType = "upstream_timeout"
		} else if errors.Is(err, bufio.ErrTooLong) {
			errMsg = "Upstream response line too long"
			errType = "response_too_large"
		}

		return nil, s.writeClaudeError(c, http.StatusBadGateway, errType, errMsg)
	}
	if streamRes != nil && (streamRes.clientDisconnect || streamRes.nonBillableUpstreamError) {
		return streamRes, nil
	}
	if obs := upstreamResponseModelObserverFromContext(c); obs != nil {
		obs.ObserveMessageID(firstValidTrimmedGJSONString(claudeResp, "id"))
	}
	if isClaudeModelName(originalModel) {
		if streamRes != nil && streamRes.usage == nil {
			streamRes.usage = &ClaudeUsage{}
		}
		var usage *ClaudeUsage
		if streamRes != nil {
			usage = streamRes.usage
		}
		MarkClaudeRefusalPayload(c, PlatformAntigravity, claudeResp, usage)
	}
	c.Data(http.StatusOK, "application/json", claudeResp)
	return streamRes, nil
}

// handleClaudeStreamingResponse 处理 Claude 流式响应（Gemini SSE → Claude SSE 转换）
func (s *AntigravityGatewayService) handleClaudeStreamingResponse(c *gin.Context, resp *http.Response, startTime time.Time, originalModel string) (*antigravityStreamResult, error) {
	ArmOpenAIStreamSSEKeepalive(c)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	directOutcome := newDirectStreamOutcome(context.Background(), c, resp)
	defer directOutcome.Finish()

	processor := antigravity.NewStreamingProcessor(originalModel)
	var counters geminiUsageCounters
	var cumulativeUsage *ClaudeUsage
	var firstTokenMs *int

	_, maxLineSize, streamInterval, keepaliveInterval := s.antigravityStreamConfig()
	pump := newAntigravitySSELinePump(resp.Body, maxLineSize, streamInterval)
	defer pump.stop()
	defer func() { _ = resp.Body.Close() }()

	convertUsage := func(agUsage *antigravity.ClaudeUsage) *ClaudeUsage {
		if agUsage == nil {
			return &ClaudeUsage{}
		}
		return &ClaudeUsage{
			InputTokens:              agUsage.InputTokens,
			OutputTokens:             agUsage.OutputTokens,
			CacheCreationInputTokens: agUsage.CacheCreationInputTokens,
			CacheReadInputTokens:     agUsage.CacheReadInputTokens,
		}
	}

	var keepaliveTicker *time.Ticker
	var keepaliveCh <-chan time.Time
	if keepaliveInterval > 0 {
		keepaliveTicker = time.NewTicker(keepaliveInterval)
		defer keepaliveTicker.Stop()
		keepaliveCh = keepaliveTicker.C
	}
	lastDataAt := time.Now()

	modelObserver := newAntigravityGeminiModelObserver(c)
	cw := newAntigravityClientWriter(c.Writer, flusher, "antigravity claude")
	cw.hasPendingEvents = func() bool { return len(pump.events) > 0 }
	errSender := &antigravityStreamErrorSender{c: c, flusher: flusher, cw: cw, directOutcome: directOutcome}

	finishUsage := func() *ClaudeUsage {
		_, agUsage := processor.Finish()
		if cumulativeUsage != nil {
			return cumulativeUsage
		}
		return convertUsage(agUsage)
	}

	var meter geminiOutputMeter
	sawFinishReason := false
	upstreamEventType := ""
	nonBillableUpstreamError := false
	var errorSignal geminiResponseSignal
	var errorRaw []byte
	var errorUsage *ClaudeUsage
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	msgIDObserved := false

	writeClaudeStreamSignalError := func() (*antigravityStreamResult, error) {
		u := finishUsage()
		if errorUsage != nil && !u.hasObservedTokens() {
			u = errorUsage
		}
		status, errType, errMsg := resolveAntigravityClaudeErrorSignal(errorSignal, errorRaw)
		setOpsUpstreamError(c, status, errMsg, "")
		MarkOpsStreamFailure(c, errType, errorSignal.Reason, errMsg, status)
		clientErrType, clientErrMsg := sanitizeClientUpstreamErrorTypeAndMessageForContext(c, status, errType, errMsg)
		responseWritten := false
		if !cw.Disconnected() {
			directOutcome.Enable()
			directOutcome.MarkFailed()
			errPayload, _ := json.Marshal(gin.H{
				"type": "error",
				"error": gin.H{
					"type":    clientErrType,
					"message": clientErrMsg,
				},
			})
			if cw.Fprintf("event: error\ndata: %s\n\n", errPayload) {
				responseWritten = true
				MarkResponseCommitted(c)
			}
		}
		streamRes := &antigravityStreamResult{
			usage:                    u,
			firstTokenMs:             firstTokenMs,
			clientDisconnect:         cw.Disconnected(),
			nonBillableUpstreamError: true,
		}
		streamErr := &AnthropicPassthroughStreamError{
			StatusCode:      status,
			ErrorType:       errType,
			Message:         errMsg,
			RawData:         errorSignal.Detail,
			ResponseWritten: responseWritten,
		}
		return streamRes, streamErr
	}

	return runAntigravityStreamLoop(antigravityStreamLoopSpec{
		c:           c,
		pump:        pump,
		cw:          cw,
		errSender:   errSender,
		prefix:      "antigravity claude",
		keepaliveCh: keepaliveCh,
		wrapReadErr: true,
		disconnectResult: func() *antigravityStreamResult {
			return buildAntigravityStreamResult(finishUsage(), firstTokenMs, true, &meter, sawFinishReason, nonBillableUpstreamError)
		},
		buildErrorResult: func(clientDisconnect bool) *antigravityStreamResult {
			return buildAntigravityStreamResult(finishUsage(), firstTokenMs, clientDisconnect, &meter, sawFinishReason, nonBillableUpstreamError)
		},
		buildTooLongResult: func() *antigravityStreamResult {
			return &antigravityStreamResult{usage: convertUsage(nil), firstTokenMs: firstTokenMs}
		},
		buildTimeoutResult: func() *antigravityStreamResult {
			return &antigravityStreamResult{usage: convertUsage(nil), firstTokenMs: firstTokenMs}
		},
		onBeforeReadOrIdleError: func() (*antigravityStreamResult, error, bool) {
			if nonBillableUpstreamError {
				res, err := writeClaudeStreamSignalError()
				return res, err, true
			}
			return nil, nil, false
		},
		onEOF: func() (*antigravityStreamResult, error) {
			if nonBillableUpstreamError {
				return writeClaudeStreamSignalError()
			}
			if cumulativeUsage != nil {
				processor.OverrideUsage(antigravity.ClaudeUsage{
					InputTokens:          cumulativeUsage.InputTokens,
					OutputTokens:         cumulativeUsage.OutputTokens,
					CacheReadInputTokens: cumulativeUsage.CacheReadInputTokens,
					ImageOutputTokens:    cumulativeUsage.ImageOutputTokens,
				})
			}
			finalEvents, agUsage := processor.Finish()
			convertedFinalUsage := convertUsage(agUsage)
			disconnectedBeforeFinal := cw.Disconnected() || geminiClientGone(c)
			finalWriteOK := true
			if len(finalEvents) > 0 {
				if isClaudeModelName(originalModel) {
					for _, line := range strings.Split(string(finalEvents), "\n") {
						if data, ok := extractAnthropicSSEDataLine(line); ok {
							MarkClaudeRefusalPayload(c, PlatformAntigravity, []byte(strings.TrimSpace(data)), convertedFinalUsage)
						}
					}
				}
				if !disconnectedBeforeFinal {
					directOutcome.Enable()
					directOutcome.MarkOutputCommitted()
					if bytes.Contains(finalEvents, []byte("message_stop")) {
						directOutcome.MarkCompleted()
					}
					finalWriteOK = cw.Write(finalEvents)
				}
			} else if !processor.MessageStartSent() && !disconnectedBeforeFinal {
				directOutcome.Disable()
				return nil, antigravityEmptyStreamFailover("[antigravity-Claude-Stream] empty stream response (no valid events parsed), triggering failover")
			}
			u := convertUsage(agUsage)
			if cumulativeUsage != nil {
				u = cumulativeUsage
			}
			if convertedFinalUsage != nil && convertedFinalUsage.Refusal {
				u.Refusal = true
			}
			return &antigravityStreamResult{
				usage:            u,
				firstTokenMs:     firstTokenMs,
				clientDisconnect: disconnectedBeforeFinal || !finalWriteOK,
				outputTokens:     meter.tokens(),
				hasFinalOutput:   sawFinishReason && u.OutputTokens > 0,
			}, nil
		},
		onLine: func(line string) (*antigravityStreamResult, error, bool) {
			lastDataAt = time.Now()
			trimmed := strings.TrimRight(line, "\r\n")
			if eventType, ok := extractOpenAISSEEventLine(trimmed); ok {
				upstreamEventType = eventType
				return nil, nil, false
			}
			if trimmed == "" {
				upstreamEventType = ""
				return nil, nil, false
			}
			if strings.HasPrefix(trimmed, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if payload != "" && payload != "[DONE]" {
					payloadBytes := unsafe.Slice(unsafe.StringData(payload), len(payload))
					modelObserver.observePayloadBytes(payloadBytes)
					if upstreamEventType == "error" || geminiPayloadMayCarrySignal(payloadBytes) || bytes.Contains(payloadBytes, []byte(`"failed"`)) || bytes.Contains(payloadBytes, []byte(`"response.failed"`)) {
						_, _, rawBytes, _ := s.unwrapAntigravityPayload(payload)
						sig, _ := detectGeminiResponseSignal(rawBytes, upstreamEventType)
						if finBytes, ok := antigravityFinancialErrorPayload(sig, rawBytes, payloadBytes); ok {
							setOpsUpstreamError(c, http.StatusBadGateway, extractUpstreamErrorMessage(finBytes), "")
							directOutcome.MarkFailed()
							if !cw.Disconnected() {
								WriteUpstreamFinancialError(c, sig.Status, finBytes)
							}
							u := finishUsage()
							if eu := counters.observe(rawBytes); eu != nil && !u.hasObservedTokens() {
								u = eu
							}
							return &antigravityStreamResult{
								usage:                    u,
								firstTokenMs:             firstTokenMs,
								clientDisconnect:         cw.Disconnected(),
								nonBillableUpstreamError: true,
							}, nil, true
						}
						nonBillableUpstreamError = geminiNativeErrorBillingSignal(nonBillableUpstreamError, sig)
						if sig.Kind == geminiSignalError {
							errorSignal = sig
							errorRaw = append(errorRaw[:0], rawBytes...)
							if eu := counters.observe(rawBytes); eu != nil {
								errorUsage = eu
							}
							return nil, nil, false
						}
					}
				}
			} else {
				modelObserver.observeLine(line)
			}
			if geminiSSELineHasFinishReason(line) {
				sawFinishReason = true
			}
			observedBytes := meter.observeSSELine(line)
			if payload, ok := extractOpenAISSEDataLine(line); ok {
				if observed := counters.observeEnvelope([]byte(payload)); observed != nil {
					cumulativeUsage = observed
				}
			}
			if cumulativeUsage != nil {
				processor.OverrideUsage(antigravity.ClaudeUsage{
					InputTokens:          cumulativeUsage.InputTokens,
					OutputTokens:         cumulativeUsage.OutputTokens,
					CacheReadInputTokens: cumulativeUsage.CacheReadInputTokens,
					ImageOutputTokens:    cumulativeUsage.ImageOutputTokens,
				})
			}

			claudeEvents := processor.ProcessLine(trimmed)
			if len(claudeEvents) > 0 {
				if !msgIDObserved {
					if obs := modelObserver.observer; obs != nil {
						rem := claudeEvents
						for len(rem) > 0 {
							var claudeLineBytes []byte
							if nl := bytes.IndexByte(rem, '\n'); nl >= 0 {
								claudeLineBytes = rem[:nl]
								rem = rem[nl+1:]
							} else {
								claudeLineBytes = rem
								rem = nil
							}
							if data, ok := extractAnthropicSSEDataLine(jsonView(claudeLineBytes)); ok {
								trimmedData := strings.TrimSpace(data)
								if id := firstValidTrimmedGJSONString(unsafe.Slice(unsafe.StringData(trimmedData), len(trimmedData)), "message.id", "id"); id != "" {
									obs.ObserveMessageID(id)
									msgIDObserved = true
									break
								}
							}
						}
					} else {
						msgIDObserved = true
					}
				}
				if firstTokenMs == nil {
					ms := int(time.Since(startTime).Milliseconds())
					firstTokenMs = &ms
				}
				directOutcome.Enable()
				directOutcome.MarkOutputCommitted()
				directOutcome.MarkExpectsTerminal()
				if observedBytes > 0 && bytes.Contains(claudeEvents, []byte(`"text_delta"`)) {
					directOutcome.MarkTextDelta()
				}
				cw.Write(claudeEvents)
			}
			if observedBytes > 0 {
				nonBillableUpstreamError = false
				errorSignal = geminiResponseSignal{}
				errorRaw = nil
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, observedBytes); topUpErr != nil {
					_ = resp.Body.Close()
					logger.LegacyPrintf("service.antigravity_gateway", "Stream output hold top-up failed, aborting upstream (antigravity claude): error=%v", topUpErr)
					res := buildAntigravityStreamResult(finishUsage(), firstTokenMs, cw.Disconnected(), &meter, sawFinishReason, false)
					res.balanceAborted = true
					return res, wrapStreamOutputHoldTopUpFailure(topUpErr), true
				}
			}
			return nil, nil, false
		},
		onKeepalive: func() (*antigravityStreamResult, error, bool) {
			if cw.Disconnected() {
				return nil, nil, false
			}
			if time.Since(lastDataAt) < keepaliveInterval {
				return nil, nil, false
			}
			// SSE ping 事件：Anthropic 原生格式，客户端会正确处理，
			// 同时保持连接活跃防止 Cloudflare Tunnel 等代理断开
			if !cw.Fprintf("event: ping\ndata: {\"type\": \"ping\"}\n\n") {
				logger.LegacyPrintf("service.antigravity_gateway", "Client disconnected during keepalive ping (antigravity claude), closing upstream")
			}
			return nil, nil, false
		},
	})
}

func (s *AntigravityGatewayService) extractImageInputSize(body []byte) string {
	var req antigravity.GeminiRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return ""
	}

	if req.GenerationConfig != nil && req.GenerationConfig.ImageConfig != nil {
		return strings.TrimSpace(req.GenerationConfig.ImageConfig.ImageSize)
	}

	return ""
}

// antigravityFinancialErrorPayload picks the exact payload (unwrapped or original)
// that triggered financial-error detection, including flat named `event: error` frames.
func antigravityFinancialErrorPayload(sig geminiResponseSignal, rawBytes, origBytes []byte) ([]byte, bool) {
	if upstreamFinancialFailureEnvelope(rawBytes) {
		return rawBytes, true
	}
	if upstreamFinancialFailureEnvelope(origBytes) {
		return origBytes, true
	}
	if sig.Kind == geminiSignalError {
		if IsUpstreamFinancialError(sig.Status, rawBytes) {
			return rawBytes, true
		}
		if IsUpstreamFinancialError(sig.Status, origBytes) {
			return origBytes, true
		}
	}
	return nil, false
}

// isImageGenerationModel 判断模型是否为图片生成模型
// 支持的模型：gemini-3.1-flash-image, gemini-3-pro-image, gemini-2.5-flash-image 等
func isImageGenerationModel(model string) bool {
	modelLower := strings.ToLower(model)
	// 移除 models/ 前缀
	modelLower = strings.TrimPrefix(modelLower, "models/")

	// 精确匹配或前缀匹配
	return modelLower == "gemini-3.1-flash-image" ||
		modelLower == "gemini-3.1-flash-image-preview" ||
		strings.HasPrefix(modelLower, "gemini-3.1-flash-image-") ||
		modelLower == "gemini-3-pro-image" ||
		modelLower == "gemini-3-pro-image-preview" ||
		strings.HasPrefix(modelLower, "gemini-3-pro-image-") ||
		modelLower == "gemini-2.5-flash-image" ||
		modelLower == "gemini-2.5-flash-image-preview" ||
		strings.HasPrefix(modelLower, "gemini-2.5-flash-image-")
}
