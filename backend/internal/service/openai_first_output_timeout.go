package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	openAIPersistentRequestContextKey      = "openai_persistent_request"
	openAIExtendedResponseStickyContextKey = "openai_extended_response_sticky_ttl"
	openAIPersistentResponseStickyTTL      = 25 * time.Hour
)

func isOpenAIPersistentExperimentalField(top BodyTop) bool {
	if !top.Get("reasoning").Exists() {
		return false
	}
	if exp := top.Get("reasoning.experimental"); exp.Exists() && exp.IsObject() {
		p := exp.Get("persistent")
		return p.Exists() && p.Type != gjson.Null
	}
	return false
}

func isOpenAIPersistentRequestWithTop(top BodyTop, body []byte, model string) bool {
	if len(body) == 0 {
		return false
	}
	if top.idx == nil && !bytes.Contains(body, []byte("reasoning")) && !bytes.Contains(body, []byte(`\u`)) {
		return false
	}
	if isOpenAIPersistentExperimentalField(top) {
		return true
	}
	targetModel := strings.TrimSpace(model)
	if targetModel == "" {
		targetModel = strings.TrimSpace(top.Get("model").String())
	}
	if openai.GPT63ModelID(targetModel) != "" {
		if strings.EqualFold(strings.TrimSpace(top.Get("reasoning.effort").String()), "disabled") {
			return true
		}
	}
	return false
}

// isOpenAIPersistentRequest reports whether an OpenAI Responses request uses
// Persistent Mode: either direct Responses API reasoning.experimental.persistent
// or Codex CLI's GPT-6.3 wire encoding reasoning.effort == "disabled".
func isOpenAIPersistentRequest(body []byte, model string) bool {
	if len(body) == 0 {
		return false
	}
	if !bytes.Contains(body, []byte("reasoning")) && !bytes.Contains(body, []byte(`\u`)) {
		return false
	}
	var (
		reasoningRaw string
		modelRaw     string
		seenReason   bool
		seenModel    bool
		dup          bool
	)
	if jsonForEachMember(jsonView(body), func(k, v string) bool {
		switch k {
		case "reasoning":
			if seenReason {
				dup = true
				return false
			}
			seenReason = true
			reasoningRaw = v
		case "model":
			if seenModel {
				dup = true
				return false
			}
			seenModel = true
			modelRaw = v
		}
		return true
	}) && !dup {
		if !seenReason || len(reasoningRaw) == 0 || reasoningRaw[0] != '{' {
			return false
		}
		if p := gjson.Get(reasoningRaw, "experimental.persistent"); p.Exists() && p.Type != gjson.Null {
			return true
		}
		targetModel := strings.TrimSpace(model)
		if targetModel == "" && seenModel {
			targetModel = strings.TrimSpace(gjson.Parse(modelRaw).String())
		}
		if openai.GPT63ModelID(targetModel) != "" {
			if strings.EqualFold(strings.TrimSpace(gjson.Get(reasoningRaw, "effort").String()), "disabled") {
				return true
			}
		}
		return false
	}
	view := jsonView(body)
	if p := gjson.Get(view, "reasoning.experimental.persistent"); p.Exists() && p.Type != gjson.Null {
		return true
	}
	targetModel := strings.TrimSpace(model)
	if targetModel == "" {
		targetModel = strings.TrimSpace(gjson.Get(view, "model").String())
	}
	if openai.GPT63ModelID(targetModel) != "" {
		if strings.EqualFold(strings.TrimSpace(gjson.Get(view, "reasoning.effort").String()), "disabled") {
			return true
		}
	}
	return false
}

func markOpenAIPersistentContext(c *gin.Context, body []byte, model string) bool {
	top := RequestBodyTop(c, body)
	var persistent bool
	if top.idx != nil {
		persistent = isOpenAIPersistentRequestWithTop(top, body, model)
	} else {
		persistent = isOpenAIPersistentRequest(body, model)
	}
	if c != nil {
		extendedSticky := persistent
		if !extendedSticky && len(body) > 0 {
			if top.idx != nil {
				extendedSticky = top.Get("background").Bool()
			} else if bytes.Contains(body, []byte("background")) || bytes.Contains(body, []byte(`\u`)) {
				extendedSticky = gjson.Get(jsonView(body), "background").Bool()
			}
		}
		c.Set(openAIPersistentRequestContextKey, persistent)
		c.Set(openAIExtendedResponseStickyContextKey, extendedSticky)
	}
	return persistent
}

func isOpenAIPersistentRequestContext(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(openAIPersistentRequestContextKey)
	return ok && v == true
}

func hasOpenAIExtendedResponseStickyContext(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(openAIExtendedResponseStickyContextKey)
	return ok && v == true
}

const (
	openAIFirstOutputStageMemoryLimit        = 512 * 1024
	openAIFirstOutputStageMaxBytes           = 8 * 1024 * 1024
	openAIFirstOutputScannerFramingAllowance = 64
	openAIFirstOutputGuardQueueSize          = 1
	openAIDefaultStreamQueueSize             = 1
	openAIFirstOutputSpoolRetryInterval      = time.Minute
	openAIFirstOutputSpoolDirectoryMode      = os.ModeSticky | 0o777
)

var (
	errOpenAIFirstOutputStageLimit   = errors.New("openai first-output staging limit exceeded")
	errOpenAIFirstOutputScannerLimit = errors.New("openai pre-output scanner token limit exceeded")
	errOpenAIFirstOutputClientWrite  = errors.New("openai first-output client write failed")
	openAIFirstOutputSpoolRetryAfter atomic.Int64
)

type openAIFirstOutputStage struct {
	limit      int64
	size       int64
	memory     bytes.Buffer
	tempFile   *os.File
	tempPath   string
	createTemp func() (*os.File, error)
	removeFile func(string) error
	memoryOnly bool
	cleanupErr error
	closed     bool
}

func newOpenAIFirstOutputStage(limit int64) *openAIFirstOutputStage {
	if limit < 1 {
		limit = 1
	}
	return &openAIFirstOutputStage{
		limit: limit,
		createTemp: func() (*os.File, error) {
			return createOpenAIFirstOutputSpool("/var/tmp/sub2api")
		},
		removeFile: os.Remove,
		memoryOnly: runtime.GOOS == "windows",
	}
}

func createOpenAIFirstOutputSpool(dir string) (*os.File, error) {
	// Mkdir, unlike MkdirAll, tells us whether this process created the leaf.
	// Never chmod an existing directory owned by another service or operator.
	if err := os.Mkdir(dir, openAIFirstOutputSpoolDirectoryMode); err == nil {
		if err := os.Chmod(dir, openAIFirstOutputSpoolDirectoryMode); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	return os.CreateTemp(dir, "sub2api-openai-first-output-*")
}

func newDefaultOpenAIFirstOutputStage() *openAIFirstOutputStage {
	return newOpenAIFirstOutputStage(openAIFirstOutputStageMaxBytes)
}

func openAIFirstOutputEventQueueSize(guardFirstOutput bool) int {
	if guardFirstOutput {
		return openAIFirstOutputGuardQueueSize
	}
	return openAIDefaultStreamQueueSize
}

func openAIFirstOutputDynamicScanLines(guardActive *atomic.Bool) bufio.SplitFunc {
	return func(data []byte, atEOF bool) (advance int, token []byte, err error) {
		advance, token, err = bufio.ScanLines(data, atEOF)
		if err != nil || guardActive == nil || !guardActive.Load() {
			return advance, token, err
		}
		limit := openAIFirstOutputStageMaxBytes + openAIFirstOutputScannerFramingAllowance
		if token != nil {
			if len(token) > limit {
				return 0, nil, errOpenAIFirstOutputScannerLimit
			}
			return advance, token, nil
		}
		// At the limit with no delimiter, another byte would necessarily exceed
		// the guarded token budget. Fail before Scanner grows toward MaxLineSize.
		if len(data) >= limit {
			return 0, nil, errOpenAIFirstOutputScannerLimit
		}
		return advance, token, nil
	}
}

func (s *openAIFirstOutputStage) Buffered() int64 {
	if s == nil {
		return 0
	}
	return s.size
}

func (s *openAIFirstOutputStage) WriteString(value string) (int, error) {
	if err := s.prepareWrite(len(value)); err != nil {
		return 0, err
	}
	var n int
	var err error
	if s.tempFile == nil {
		n, err = s.memory.WriteString(value)
	} else {
		n, err = io.WriteString(s.tempFile, value)
	}
	s.size += int64(n)
	if err != nil {
		return n, fmt.Errorf("write first-output stage: %w", err)
	}
	return n, nil
}

func (s *openAIFirstOutputStage) Write(p []byte) (int, error) {
	if err := s.prepareWrite(len(p)); err != nil {
		return 0, err
	}
	var n int
	var err error
	if s.tempFile == nil {
		n, err = s.memory.Write(p)
	} else {
		n, err = s.tempFile.Write(p)
	}
	s.size += int64(n)
	if err != nil {
		return n, fmt.Errorf("write first-output stage: %w", err)
	}
	return n, nil
}

func (s *openAIFirstOutputStage) prepareWrite(incoming int) error {
	if s == nil || s.closed {
		return os.ErrClosed
	}
	if int64(incoming) > s.limit-s.size {
		return fmt.Errorf("%w: buffered=%d incoming=%d limit=%d", errOpenAIFirstOutputStageLimit, s.size, incoming, s.limit)
	}
	if s.tempFile != nil || s.memoryOnly || s.size+int64(incoming) <= openAIFirstOutputStageMemoryLimit {
		return nil
	}
	var file *os.File
	var err error
	retryAfter := openAIFirstOutputSpoolRetryAfter.Load()
	now := time.Now()
	nextProbe := now.Add(openAIFirstOutputSpoolRetryInterval).UnixNano()
	// Once unavailable, reserve the expired window before probing so concurrent
	// requests keep using the fallback instead of stampeding the bad directory.
	if now.UnixNano() >= retryAfter && (retryAfter == 0 || openAIFirstOutputSpoolRetryAfter.CompareAndSwap(retryAfter, nextProbe)) {
		file, err = s.createTemp()
		if err != nil {
			if retryAfter != 0 || openAIFirstOutputSpoolRetryAfter.CompareAndSwap(0, nextProbe) {
				slog.Error("OpenAI first-output preferred spool directory unavailable; falling back to system temp directory",
					"component", "service.openai_gateway", "directory", "/var/tmp/sub2api", "error", err)
			}
		} else if retryAfter != 0 {
			openAIFirstOutputSpoolRetryAfter.CompareAndSwap(nextProbe, 0)
		}
	}
	if file == nil {
		file, err = os.CreateTemp("", "sub2api-openai-first-output-*")
		if err != nil {
			return fmt.Errorf("create first-output spool: %w", err)
		}
	}
	path := file.Name()
	// Unlink before writing any request data. Unix keeps the file descriptor
	// readable, while crashes and SIGKILL cannot leave a named plaintext spool.
	if unlinkErr := s.removeFile(path); unlinkErr != nil {
		closeErr := file.Close()
		removeErr := s.removeFile(path)
		if errors.Is(removeErr, os.ErrNotExist) {
			removeErr = nil
		}
		s.memoryOnly = true
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			s.tempPath = path
		}
		s.cleanupErr = errors.Join(
			s.cleanupErr,
			fmt.Errorf("unlink first-output spool before use: %w", unlinkErr),
			closeErr,
			removeErr,
		)
		return nil
	}
	if _, err := file.Write(s.memory.Bytes()); err != nil {
		_ = file.Close()
		return fmt.Errorf("initialize first-output spool: %w", err)
	}
	s.tempFile = file
	s.memory = bytes.Buffer{}
	return nil
}

// Preserve the source of copy failures: spool reads can fail over, but a failed
// downstream write must drain the existing attempt for usage.
type openAIFirstOutputClientWriter struct{ io.Writer }

func (w openAIFirstOutputClientWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		err = fmt.Errorf("%w: %w", errOpenAIFirstOutputClientWrite, err)
	}
	return n, err
}

func (s *openAIFirstOutputStage) CommitTo(dst io.Writer) error {
	if s == nil || s.closed {
		return os.ErrClosed
	}
	dst = openAIFirstOutputClientWriter{Writer: dst}
	if s.tempFile == nil {
		if _, err := io.Copy(dst, bytes.NewReader(s.memory.Bytes())); err != nil {
			return err
		}
	} else {
		if _, err := s.tempFile.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("seek first-output spool: %w", err)
		}
		if _, err := io.CopyN(dst, s.tempFile, s.size); err != nil {
			return err
		}
	}
	if err := s.Close(); err != nil {
		// Delivery succeeded. Preserve cleanup failures for the handler's deferred
		// cleanup/logging pass instead of turning committed bytes into a stream error.
		s.cleanupErr = errors.Join(s.cleanupErr, err)
	}
	return nil
}

func (s *openAIFirstOutputStage) Close() error {
	if s == nil {
		return nil
	}
	if s.closed && s.tempFile == nil && s.tempPath == "" && s.cleanupErr == nil {
		return nil
	}
	s.closed = true
	s.size = 0
	s.memory = bytes.Buffer{}
	closeErr := s.cleanupErr
	s.cleanupErr = nil
	if s.tempFile != nil {
		closeErr = errors.Join(closeErr, s.tempFile.Close())
		s.tempFile = nil
	}
	if s.tempPath != "" {
		removeErr := s.removeFile(s.tempPath)
		if removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
			s.tempPath = ""
		} else {
			closeErr = errors.Join(closeErr, removeErr)
		}
	}
	return closeErr
}

func (s *OpenAIGatewayService) openAIFirstOutputTimeout(reasoningEffort string) time.Duration {
	if s == nil || s.cfg == nil || s.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds <= 0 {
		return 0
	}
	seconds := s.cfg.Gateway.OpenAIFirstOutputTimeoutSeconds
	switch strings.ToLower(strings.TrimSpace(reasoningEffort)) {
	case "high", "xhigh", "max", "ultra", ReasoningEffortPersistent:
		if override := s.cfg.Gateway.OpenAIHighEffortFirstOutputTimeoutSeconds; override > 0 {
			seconds = override
		}
	}
	return time.Duration(seconds) * time.Second
}

const (
	openAIPreOutputTimeoutFailoverTurnKey      = "openai_pre_output_timeout_failover_turn"
	defaultOpenAIFirstOutputTimeoutMaxSwitches = 1
)

type openAIPreOutputTimeoutFailoverBudget struct {
	turn  int
	count int
}

// claimOpenAIPreOutputTimeoutFailover enforces the request/turn switch budget
// for OpenAI pre-output timeouts (both first-output deadline and pre-output
// stream idle timeout), defaulting to 1 switch and configurable via
// gateway.openai_first_output_timeout_max_switches.
func (s *OpenAIGatewayService) claimOpenAIPreOutputTimeoutFailover(c *gin.Context) bool {
	maxSwitches := defaultOpenAIFirstOutputTimeoutMaxSwitches
	if s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIFirstOutputTimeoutMaxSwitches > 0 {
		maxSwitches = s.cfg.Gateway.OpenAIFirstOutputTimeoutMaxSwitches
	}
	return claimOpenAIPreOutputTimeoutFailoverWithLimit(c, maxSwitches)
}

func claimOpenAIPreOutputTimeoutFailover(c *gin.Context) bool {
	return claimOpenAIPreOutputTimeoutFailoverWithLimit(c, defaultOpenAIFirstOutputTimeoutMaxSwitches)
}

func claimOpenAIPreOutputTimeoutFailoverWithLimit(c *gin.Context, maxSwitches int) bool {
	if c == nil {
		return true
	}
	if maxSwitches < 1 {
		maxSwitches = defaultOpenAIFirstOutputTimeoutMaxSwitches
	}
	currentTurn := 0
	if raw, ok := c.Get(OpsStreamTurnKey); ok {
		if turn, ok := raw.(int); ok && turn > 0 {
			currentTurn = turn
		}
	}
	state := openAIPreOutputTimeoutFailoverBudget{turn: currentTurn}
	if raw, ok := c.Get(openAIPreOutputTimeoutFailoverTurnKey); ok {
		if prev, ok := raw.(openAIPreOutputTimeoutFailoverBudget); ok && prev.turn == currentTurn {
			state = prev
		}
	}
	if state.count >= maxSwitches {
		return false
	}
	state.count++
	c.Set(openAIPreOutputTimeoutFailoverTurnKey, state)
	return true
}

// newOpenAIFirstOutputTimeoutError records the timeout as an upstream attempt
// and returns the failover error. proxyID/proxyName are supplied by the caller
// because the same deadline is enforced over HTTP and WebSocket transports,
// whose direct-route semantics differ (see opsUpstreamWSProxyAttribution).
func (s *OpenAIGatewayService) newOpenAIFirstOutputTimeoutError(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	proxyID *int64,
	proxyName string,
	startTime time.Time,
	originalModel string,
	reasoningEffort string,
	timeout time.Duration,
	phase string,
	responseHeaders http.Header,
) *UpstreamFailoverError {
	elapsed := time.Since(startTime)
	logger.LegacyPrintf(
		"service.openai_gateway",
		"OpenAI first output timeout: account=%d model=%s effort=%s phase=%s elapsed=%s limit=%s",
		account.ID, originalModel, reasoningEffort, phase, elapsed, timeout,
	)
	requestID := strings.TrimSpace(responseHeaders.Get("x-request-id"))
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:   proxyID,
		ProxyName: proxyName,
		Platform:  account.Platform, AccountID: account.ID, AccountName: account.Name,
		UpstreamStatusCode: http.StatusGatewayTimeout, UpstreamRequestID: requestID,
		Kind: "first_output_timeout", Message: "OpenAI upstream produced no semantic output before the deadline",
		Detail: fmt.Sprintf("phase=%s elapsed_ms=%d timeout_ms=%d", phase, elapsed.Milliseconds(), timeout.Milliseconds()),
	})
	if s.rateLimitService != nil {
		s.rateLimitService.HandleStreamTimeout(ctx, account, originalModel)
	}
	failoverErr := &UpstreamFailoverError{
		StatusCode:               http.StatusGatewayTimeout,
		ResponseBody:             []byte(`{"error":{"type":"first_output_timeout","message":"Upstream produced no output before the deadline"}}`),
		ResponseHeaders:          responseHeaders.Clone(),
		SafeToFailoverAfterWrite: true,
	}
	if !s.claimOpenAIPreOutputTimeoutFailover(c) {
		failoverErr.NextAccountAction = NextAccountStop
	}
	return failoverErr
}

const (
	openAIFirstOutputWinnerPending int32 = 0
	openAIFirstOutputWinnerTimer   int32 = 1
	openAIFirstOutputWinnerClient  int32 = 2
)

type openAIFirstOutputHeaderGuard struct {
	clientCtx  context.Context
	cancel     context.CancelFunc
	release    context.CancelFunc
	stopTimer  func() bool
	fired      chan struct{}
	stopClient func() bool
	winner     atomic.Int32
	once       sync.Once
}

func newOpenAIFirstOutputHeaderGuard(
	ctx context.Context,
	clientCtx context.Context,
	release context.CancelFunc,
	deadline time.Time,
) (context.Context, *openAIFirstOutputHeaderGuard) {
	return newOpenAIFirstOutputHeaderGuardWithScheduler(ctx, clientCtx, release, deadline, func(d time.Duration, fn func()) func() bool {
		return time.AfterFunc(d, fn).Stop
	})
}

func newOpenAIFirstOutputHeaderGuardWithScheduler(
	ctx context.Context,
	clientCtx context.Context,
	release context.CancelFunc,
	deadline time.Time,
	afterFunc func(time.Duration, func()) func() bool,
) (context.Context, *openAIFirstOutputHeaderGuard) {
	guardedCtx, cancel := context.WithCancel(ctx)
	guard := &openAIFirstOutputHeaderGuard{
		clientCtx: clientCtx,
		cancel:    cancel,
		release:   release,
		fired:     make(chan struct{}),
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		remaining = time.Nanosecond
	}
	guard.stopTimer = afterFunc(remaining, func() {
		if clientCtx != nil && clientCtx.Err() != nil {
			guard.winner.CompareAndSwap(openAIFirstOutputWinnerPending, openAIFirstOutputWinnerClient)
		} else if guard.winner.CompareAndSwap(openAIFirstOutputWinnerPending, openAIFirstOutputWinnerTimer) {
			cancel()
		}
		close(guard.fired)
	})
	if clientCtx != nil {
		guard.stopClient = context.AfterFunc(clientCtx, func() {
			if guard.winner.CompareAndSwap(openAIFirstOutputWinnerPending, openAIFirstOutputWinnerClient) {
				guard.stopTimer()
			}
		})
	}
	return guardedCtx, guard
}

func (g *openAIFirstOutputHeaderGuard) stopHeaderWait() bool {
	if g.stopClient != nil {
		g.stopClient()
	}
	if g.clientCtx != nil && g.clientCtx.Err() != nil {
		g.winner.CompareAndSwap(openAIFirstOutputWinnerPending, openAIFirstOutputWinnerClient)
	}
	if g.stopTimer() {
		return false
	}
	if g.winner.Load() == openAIFirstOutputWinnerClient {
		return false
	}
	<-g.fired
	return g.winner.Load() == openAIFirstOutputWinnerTimer
}

func (g *openAIFirstOutputHeaderGuard) close() {
	g.once.Do(func() {
		if g.stopClient != nil {
			g.stopClient()
		}
		g.stopTimer()
		g.cancel()
		g.release()
	})
}

type openAIRequestContextReadCloser struct {
	io.ReadCloser
	cleanup func()
	once    sync.Once
	err     error
}

func (r *openAIRequestContextReadCloser) Close() error {
	r.once.Do(func() {
		r.cleanup()
		r.err = r.ReadCloser.Close()
	})
	return r.err
}
