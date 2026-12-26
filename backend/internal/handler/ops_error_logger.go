package handler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	opsModelKey                   = "ops_model"
	opsStreamKey                  = "ops_stream"
	opsAccountIDKey               = "ops_account_id"
	opsUpstreamRequestIDHeaderKey = "ops_upstream_request_id_header"
	opsRoutingCapacityLimitedKey  = "ops_routing_capacity_limited"
	opsDedicatedErrorRecordedKey  = "ops_dedicated_error_recorded"

	opsUpstreamModelKey = service.OpsUpstreamModelKey
	opsRequestTypeKey   = "ops_request_type"
	opsRequestStartKey  = "ops_request_start"

	// 错误过滤匹配常量 — shouldSkipOpsErrorLog 和错误分类共用
	opsErrContextCanceled            = "context canceled"
	opsErrNoAvailableAccounts        = "no available accounts"
	opsErrInvalidAPIKey              = "invalid_api_key"
	opsErrAPIKeyRequired             = "api_key_required"
	opsErrInsufficientBalance        = "insufficient balance"
	opsErrInsufficientAccountBalance = "insufficient account balance"
	opsErrInsufficientQuota          = "insufficient_quota"

	// 上游错误码常量 — 错误分类 (normalizeOpsErrorType / classifyOpsPhase / classifyOpsIsBusinessLimited)
	opsCodeInsufficientBalance   = "INSUFFICIENT_BALANCE"
	opsCodeUsageLimitExceeded    = "USAGE_LIMIT_EXCEEDED"
	opsCodeSubscriptionNotFound  = "SUBSCRIPTION_NOT_FOUND"
	opsCodeSubscriptionInvalid   = "SUBSCRIPTION_INVALID"
	opsCodeUserInactive          = "USER_INACTIVE"
	opsCodeInvalidAPIKey         = "INVALID_API_KEY"
	opsCodeAPIKeyRequired        = "API_KEY_REQUIRED"
	opsCodeAPIKeyExpired         = "API_KEY_EXPIRED"
	opsCodeAPIKeyDisabled        = "API_KEY_DISABLED"
	opsCodeUserNotFound          = "USER_NOT_FOUND"
	opsCodeAPIKeyQuotaExhausted  = "API_KEY_QUOTA_EXHAUSTED"
	opsCodeSpendLimitReached     = "spend_limit_reached"
	opsCodeUsageLimitReached     = "usage_limit_reached"
	opsCodeAPIKeyQueryDeprecated = "api_key_in_query_deprecated"
	opsCodeGroupDeleted          = "GROUP_DELETED"
	opsCodeGroupDisabled         = "GROUP_DISABLED"
)

const (
	opsErrorLogTimeout      = 5 * time.Second
	opsErrorLogDrainTimeout = 10 * time.Second
	opsErrorLogBatchWindow  = 200 * time.Millisecond

	// Error logging is best-effort telemetry. Keep the writer deliberately
	// small because every API instance has its own queue and worker pool; a
	// large per-process pool multiplies PostgreSQL transactions during an
	// upstream error storm.
	opsErrorLogMinWorkerCount = 1
	opsErrorLogMaxWorkerCount = 2

	opsErrorLogQueueSizePerWorker = 128
	opsErrorLogMinQueueSize       = 256
	opsErrorLogMaxQueueSize       = 8192
	opsErrorLogBatchSize          = 128
	opsErrorLogMaxQueueBytes      = 32 * 1024 * 1024
	opsErrorLogMaxUserAgentBytes  = 512
)

// keyPrefix 返回脱敏前缀(前 n 个字符);不足 n 则原样返回。
func keyPrefix(key string, n int) string {
	if len(key) <= n {
		return key
	}
	return key[:n]
}

// apiKeyDisplayPrefix 返回可落日志的 API Key 前缀：优先用库里落着的
// key_prefix（明文不再落库，只有它可用），鉴权路径手上带明文时再按明文截取。
func apiKeyDisplayPrefix(apiKey *service.APIKey) string {
	if apiKey == nil {
		return ""
	}
	return apiKey.DisplayPrefix()
}

type opsErrorLogJob struct {
	ops         *service.OpsService
	entry       *service.OpsInsertErrorLogInput
	queuedBytes int64
}

var (
	opsErrorLogOnce  sync.Once
	opsErrorLogQueue chan opsErrorLogJob

	opsErrorLogStopOnce   sync.Once
	opsErrorLogWorkersWg  sync.WaitGroup
	opsErrorLogMu         sync.RWMutex
	opsErrorLogStopping   bool
	opsErrorLogQueueLen   atomic.Int64
	opsErrorLogQueueBytes atomic.Int64
	opsErrorLogEnqueued   atomic.Int64
	opsErrorLogDropped    atomic.Int64
	opsErrorLogProcessed  atomic.Int64
	opsErrorLogFailed     atomic.Int64
	opsErrorLogSanitized  atomic.Int64

	opsErrorLogLastDropLogAt atomic.Int64

	opsErrorLogShutdownCh   = make(chan struct{})
	opsErrorLogShutdownOnce sync.Once
	opsErrorLogDrained      atomic.Bool
)

func startOpsErrorLogWorkers() {
	opsErrorLogMu.Lock()
	defer opsErrorLogMu.Unlock()

	if opsErrorLogStopping {
		return
	}

	workerCount, queueSize := opsErrorLogConfig()
	opsErrorLogQueue = make(chan opsErrorLogJob, queueSize)
	opsErrorLogQueueLen.Store(0)
	opsErrorLogQueueBytes.Store(0)

	opsErrorLogWorkersWg.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go func() {
			defer opsErrorLogWorkersWg.Done()
			for {
				job, ok := <-opsErrorLogQueue
				if !ok {
					return
				}
				opsErrorLogQueueLen.Add(-1)
				opsErrorLogQueueBytes.Add(-job.queuedBytes)
				batch := make([]opsErrorLogJob, 0, opsErrorLogBatchSize)
				batch = append(batch, job)

				timer := time.NewTimer(opsErrorLogBatchWindow)
			batchLoop:
				for len(batch) < opsErrorLogBatchSize {
					select {
					case nextJob, ok := <-opsErrorLogQueue:
						if !ok {
							if !timer.Stop() {
								select {
								case <-timer.C:
								default:
								}
							}
							flushOpsErrorLogBatch(batch)
							return
						}
						opsErrorLogQueueLen.Add(-1)
						opsErrorLogQueueBytes.Add(-nextJob.queuedBytes)
						batch = append(batch, nextJob)
					case <-timer.C:
						break batchLoop
					}
				}
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				flushOpsErrorLogBatch(batch)
			}
		}()
	}
}

func flushOpsErrorLogBatch(batch []opsErrorLogJob) {
	if len(batch) == 0 {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[OpsErrorLogger] worker panic: %v\n%s", r, debug.Stack())
		}
	}()

	grouped := make(map[*service.OpsService][]*service.OpsInsertErrorLogInput, len(batch))
	var queued int64
	for _, job := range batch {
		if job.ops == nil || job.entry == nil {
			continue
		}
		grouped[job.ops] = append(grouped[job.ops], job.entry)
		queued++
	}
	if queued == 0 {
		return
	}

	var persisted int64
	for opsSvc, entries := range grouped {
		if opsSvc == nil || len(entries) == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), opsErrorLogTimeout)
		err := opsSvc.RecordErrorBatch(ctx, entries)
		cancel()
		if err != nil {
			// RecordErrorBatch is atomic for a batch. Do not report failed writes
			// as processed: otherwise the canary dashboard hides telemetry loss
			// exactly while PostgreSQL is unhealthy. Retrying here could duplicate
			// a batch after an ambiguous commit, so leave retry policy to the
			// durable writer instead of adding an unsafe blind retry.
			opsErrorLogFailed.Add(int64(len(entries)))
			log.Printf("[OpsErrorLogger] persist batch failed (entries=%d): %v", len(entries), err)
			continue
		}
		persisted += int64(len(entries))
	}
	opsErrorLogProcessed.Add(persisted)
}

func enqueueOpsErrorLog(ops *service.OpsService, entry *service.OpsInsertErrorLogInput) {
	if ops == nil || entry == nil {
		return
	}
	entry.UserAgent = normalizeOpsPersistentUserAgent(entry.UserAgent)
	if entry.ErrorBody != "" {
		originalBody := entry.ErrorBody
		body, truncated := service.SanitizeOpsErrorBodyForQueue(originalBody)
		entry.ErrorBody = body
		if truncated || body != originalBody {
			opsErrorLogSanitized.Add(1)
		}
	}
	if err := service.SanitizeOpsUpstreamErrorsForQueue(entry); err != nil {
		opsErrorLogDropped.Add(1)
		maybeLogOpsErrorLogDrop()
		return
	}
	select {
	case <-opsErrorLogShutdownCh:
		return
	default:
	}

	opsErrorLogMu.RLock()
	stopping := opsErrorLogStopping
	opsErrorLogMu.RUnlock()
	if stopping {
		return
	}

	opsErrorLogOnce.Do(startOpsErrorLogWorkers)

	opsErrorLogMu.RLock()
	defer opsErrorLogMu.RUnlock()
	if opsErrorLogStopping || opsErrorLogQueue == nil {
		return
	}
	queuedBytes := estimateOpsErrorLogJobBytes(entry)
	if !reserveOpsErrorLogQueueBytes(queuedBytes) {
		opsErrorLogDropped.Add(1)
		maybeLogOpsErrorLogDrop()
		return
	}

	select {
	case opsErrorLogQueue <- opsErrorLogJob{ops: ops, entry: entry, queuedBytes: queuedBytes}:
		opsErrorLogEnqueued.Add(1)
	default:
		opsErrorLogQueueLen.Add(-1)
		opsErrorLogQueueBytes.Add(-queuedBytes)
		// Queue is full; drop to avoid blocking request handling.
		opsErrorLogDropped.Add(1)
		maybeLogOpsErrorLogDrop()
	}
}

func normalizeOpsPersistentUserAgent(value string) string {
	// The async queue owns only the bounded value, not the original header.
	return strings.Clone(truncateString(strings.TrimSpace(strings.ToValidUTF8(value, "")), opsErrorLogMaxUserAgentBytes))
}

func StopOpsErrorLogWorkers() bool {
	opsErrorLogStopOnce.Do(func() {
		opsErrorLogShutdownOnce.Do(func() {
			close(opsErrorLogShutdownCh)
		})
		opsErrorLogDrained.Store(stopOpsErrorLogWorkers())
	})
	return opsErrorLogDrained.Load()
}

func stopOpsErrorLogWorkers() bool {
	opsErrorLogMu.Lock()
	opsErrorLogStopping = true
	ch := opsErrorLogQueue
	if ch != nil {
		close(ch)
	}
	opsErrorLogQueue = nil
	opsErrorLogMu.Unlock()

	if ch == nil {
		opsErrorLogQueueLen.Store(0)
		opsErrorLogQueueBytes.Store(0)
		return true
	}

	done := make(chan struct{})
	go func() {
		opsErrorLogWorkersWg.Wait()
		close(done)
	}()

	select {
	case <-done:
		opsErrorLogQueueLen.Store(0)
		opsErrorLogQueueBytes.Store(0)
		return true
	case <-time.After(opsErrorLogDrainTimeout):
		return false
	}
}

func OpsErrorLogQueueLength() int64 {
	return opsErrorLogQueueLen.Load()
}

func OpsErrorLogQueueBytes() int64 {
	return opsErrorLogQueueBytes.Load()
}

func OpsErrorLogQueueBytesCapacity() int64 {
	return opsErrorLogMaxQueueBytes
}

func OpsErrorLogQueueCapacity() int {
	opsErrorLogMu.RLock()
	ch := opsErrorLogQueue
	opsErrorLogMu.RUnlock()
	if ch == nil {
		return 0
	}
	return cap(ch)
}

func OpsErrorLogDroppedTotal() int64 {
	return opsErrorLogDropped.Load()
}

func OpsErrorLogEnqueuedTotal() int64 {
	return opsErrorLogEnqueued.Load()
}

func OpsErrorLogProcessedTotal() int64 {
	return opsErrorLogProcessed.Load()
}

func OpsErrorLogFailedTotal() int64 {
	return opsErrorLogFailed.Load()
}

func OpsErrorLogSanitizedTotal() int64 {
	return opsErrorLogSanitized.Load()
}

func maybeLogOpsErrorLogDrop() {
	now := time.Now().Unix()

	for {
		last := opsErrorLogLastDropLogAt.Load()
		if last != 0 && now-last < 60 {
			return
		}
		if opsErrorLogLastDropLogAt.CompareAndSwap(last, now) {
			break
		}
	}

	queued := opsErrorLogQueueLen.Load()
	queuedBytes := opsErrorLogQueueBytes.Load()
	queueCap := OpsErrorLogQueueCapacity()

	log.Printf(
		"[OpsErrorLogger] queue is full; dropping logs (queued=%d cap=%d queued_bytes=%d bytes_cap=%d enqueued_total=%d dropped_total=%d processed_total=%d failed_total=%d sanitized_total=%d)",
		queued,
		queueCap,
		queuedBytes,
		opsErrorLogMaxQueueBytes,
		opsErrorLogEnqueued.Load(),
		opsErrorLogDropped.Load(),
		opsErrorLogProcessed.Load(),
		opsErrorLogFailed.Load(),
		opsErrorLogSanitized.Load(),
	)
}

func reserveOpsErrorLogQueueBytes(size int64) bool {
	if size < 1 {
		size = 1
	}
	for {
		current := opsErrorLogQueueBytes.Load()
		if current > opsErrorLogMaxQueueBytes-size {
			return false
		}
		if opsErrorLogQueueBytes.CompareAndSwap(current, current+size) {
			opsErrorLogQueueLen.Add(1)
			return true
		}
	}
}

func estimateOpsErrorLogJobBytes(entry *service.OpsInsertErrorLogInput) int64 {
	if entry == nil {
		return 1
	}
	const fixedOverhead = 512
	size := fixedOverhead + len(entry.RequestID) + len(entry.ClientRequestID) +
		len(entry.Platform) + len(entry.Model) + len(entry.RequestPath) +
		len(entry.InboundEndpoint) + len(entry.UpstreamEndpoint) +
		len(entry.RequestedModel) + len(entry.UpstreamModel) + len(entry.UserAgent) +
		len(entry.ErrorPhase) + len(entry.ErrorType) + len(entry.Severity) +
		len(entry.ErrorMessage) + len(entry.ErrorBody) + len(entry.ErrorSource) +
		len(entry.ErrorOwner) + len(entry.APIKeyPrefix)
	if entry.UpstreamErrorMessage != nil {
		size += len(*entry.UpstreamErrorMessage)
	}
	if entry.UpstreamErrorDetail != nil {
		size += len(*entry.UpstreamErrorDetail)
	}
	if entry.UpstreamErrorsJSON != nil {
		size += len(*entry.UpstreamErrorsJSON)
	}
	return int64(size)
}

func opsErrorLogConfig() (workerCount int, queueSize int) {
	workerCount = runtime.GOMAXPROCS(0) / 4
	if workerCount < opsErrorLogMinWorkerCount {
		workerCount = opsErrorLogMinWorkerCount
	}
	if workerCount > opsErrorLogMaxWorkerCount {
		workerCount = opsErrorLogMaxWorkerCount
	}

	queueSize = workerCount * opsErrorLogQueueSizePerWorker
	if queueSize < opsErrorLogMinQueueSize {
		queueSize = opsErrorLogMinQueueSize
	}
	if queueSize > opsErrorLogMaxQueueSize {
		queueSize = opsErrorLogMaxQueueSize
	}

	return workerCount, queueSize
}

func setOpsRequestContext(c *gin.Context, model string, stream bool) {
	if c == nil {
		return
	}
	model = strings.TrimSpace(model)
	c.Set(opsModelKey, model)
	c.Set(opsStreamKey, stream)
	if c.Request != nil && model != "" {
		ctx := context.WithValue(c.Request.Context(), ctxkey.Model, model)
		c.Request = c.Request.WithContext(ctx)
		c.Set(service.UsageInflightRequestContextKey, ctx)
		service.NotifyUsageInflightMetadataChanged(c)
	}
}

// setOpsEndpointContext stores upstream model and request type for ops error logging.
// Called by handlers after model mapping and request type determination.
func setOpsEndpointContext(c *gin.Context, upstreamModel string, requestType int16) {
	if c == nil {
		return
	}
	if upstreamModel = strings.TrimSpace(upstreamModel); upstreamModel != "" {
		c.Set(opsUpstreamModelKey, upstreamModel)
	}
	c.Set(opsRequestTypeKey, requestType)
}

func setOpsSelectedAccount(c *gin.Context, accountID int64, platform string, accountName ...string) {
	if c == nil || accountID <= 0 {
		return
	}
	service.ClearOpsUpstreamModel(c)
	service.SetOpsLocalErrorType(c, "", "")
	c.Set(opsAccountIDKey, accountID)
	c.Set(opsUpstreamRequestIDHeaderKey, "")
	if c.Request != nil {
		ctx := context.WithValue(c.Request.Context(), ctxkey.AccountID, accountID)
		name := ""
		if len(accountName) > 0 {
			name = strings.TrimSpace(accountName[0])
		}
		// Publish strings with the selected ID, never a mutable account object.
		// An ID-only selection must also clear the previous account's name and
		// circuit-breaker override so failover never leaks per-account state.
		ctx = context.WithValue(ctx, ctxkey.AccountName, name)
		ctx = context.WithValue(ctx, ctxkey.AccountCircuitBreakerDisabled, false)
		if p := strings.TrimSpace(platform); p != "" {
			ctx = context.WithValue(ctx, ctxkey.Platform, p)
		}
		c.Request = c.Request.WithContext(ctx)
		c.Set(service.UsageInflightRequestContextKey, ctx)
		service.NotifyUsageInflightMetadataChanged(c)
	}
}

func setOpsSelectedAccountModel(c *gin.Context, account *service.Account) {
	if c == nil || account == nil || account.ID <= 0 {
		return
	}
	setOpsSelectedAccount(c, account.ID, account.Platform, account.Name)
	c.Set(opsUpstreamRequestIDHeaderKey, service.UpstreamRequestIDHeaderName(account))
	if !account.IsCircuitBreakerEnabled() && c.Request != nil {
		ctx := context.WithValue(c.Request.Context(), ctxkey.AccountCircuitBreakerDisabled, true)
		c.Request = c.Request.WithContext(ctx)
		c.Set(service.UsageInflightRequestContextKey, ctx)
	}
}

func markOpsRoutingCapacityLimited(c *gin.Context) {
	if c == nil {
		return
	}
	c.Set(opsRoutingCapacityLimitedKey, true)
}

func markOpsRoutingCapacityLimitedIfNoAvailable(c *gin.Context, err error) {
	if !isOpsNoAvailableAccountError(err) {
		return
	}
	markOpsRoutingCapacityLimited(c)
}

func isOpsRoutingCapacityLimited(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(opsRoutingCapacityLimitedKey)
	if !ok {
		return false
	}
	marked, _ := v.(bool)
	return marked
}

func isOpsNoAvailableAccountError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, service.ErrNoAvailableAccounts) || errors.Is(err, service.ErrNoAvailableCompactAccounts) {
		return true
	}
	return isOpsNoAvailableAccountMessage(err.Error())
}

type opsCaptureWriter struct {
	// Handles are never pooled. A generation binds each handle to exactly one
	// pooled state lease, so a stale handle cannot reach a later request.
	state      *opsCaptureWriterState
	generation uint64
	pool       opsCaptureWriterStatePool
}

type opsCaptureWriterState struct {
	mu              sync.RWMutex
	inFlight        sync.WaitGroup
	generation      uint64
	responseWriter  gin.ResponseWriter
	limit           int
	buf             bytes.Buffer
	probe           []byte
	lineProbe       []byte
	frameLineLen    int
	frameTruncated  bool
	lineTruncated   bool
	skipLF          bool
	sseCapturing    bool
	terminalError   parsedOpsError
	terminalFound   bool
	errorEvent      sseErrorEvent
	ctx             *gin.Context
	ops             *service.OpsService
	hasOps          bool
	ingressRejected bool
}

const (
	opsCaptureWriterLimit         = service.OpsErrorLogQueueBodyMaxBytes
	opsTerminalSSEFrameProbeLimit = 16 * 1024
)

const opsCaptureWriterPoolMaxRetainedCapacity = service.OpsErrorLogQueueBodyMaxBytes

type opsCaptureWriterStatePool interface {
	Get() any
	Put(any)
}

var opsCaptureWriterPool opsCaptureWriterStatePool = &sync.Pool{
	New: func() any {
		return &opsCaptureWriterState{limit: opsCaptureWriterLimit}
	},
}

func acquireOpsCaptureWriter(rw gin.ResponseWriter) *opsCaptureWriter {
	return acquireOpsCaptureWriterFromPool(opsCaptureWriterPool, rw)
}

func acquireOpsCaptureWriterFromPool(pool opsCaptureWriterStatePool, rw gin.ResponseWriter) *opsCaptureWriter {
	var pooled any
	if pool != nil {
		pooled = pool.Get()
	}
	state, ok := pooled.(*opsCaptureWriterState)
	if !ok || state == nil {
		state = &opsCaptureWriterState{}
	}
	state.mu.Lock()
	state.generation++
	state.responseWriter = rw
	state.limit = opsCaptureWriterLimit
	state.buf.Reset()
	state.probe = state.probe[:0]
	state.lineProbe = state.lineProbe[:0]
	state.frameLineLen = 0
	state.frameTruncated = false
	state.lineTruncated = false
	state.skipLF = false
	state.sseCapturing = false
	state.terminalError = parsedOpsError{}
	state.terminalFound = false
	state.errorEvent = sseErrorEvent{}
	state.ctx = nil
	state.ops = nil
	state.hasOps = false
	state.ingressRejected = false
	generation := state.generation
	state.mu.Unlock()
	return &opsCaptureWriter{state: state, generation: generation, pool: pool}
}

func releaseOpsCaptureWriter(w *opsCaptureWriter) {
	if w == nil || w.state == nil {
		return
	}
	state := w.state
	state.mu.Lock()
	if state.generation != w.generation {
		state.mu.Unlock()
		return
	}
	// Invalidate the lease before waiting. No new delegated calls can start for
	// this handle, while calls that already copied the writer keep it alive via
	// inFlight until their network operation returns.
	state.generation++
	state.responseWriter = nil
	state.ctx = nil
	state.ops = nil
	state.hasOps = false
	state.ingressRejected = false
	state.mu.Unlock()
	state.inFlight.Wait()
	state.mu.Lock()
	state.limit = opsCaptureWriterLimit
	state.probe = state.probe[:0]
	state.lineProbe = state.lineProbe[:0]
	state.frameLineLen = 0
	state.frameTruncated = false
	state.lineTruncated = false
	state.skipLF = false
	state.sseCapturing = false
	state.terminalError = parsedOpsError{}
	state.terminalFound = false
	state.errorEvent = sseErrorEvent{}
	poolable := shouldPoolOpsCaptureWriterState(state)
	state.buf.Reset()
	state.mu.Unlock()
	if poolable && w.pool != nil {
		w.pool.Put(state)
	}
}

func shouldPoolOpsCaptureWriterState(state *opsCaptureWriterState) bool {
	return state != nil && state.buf.Cap() <= opsCaptureWriterPoolMaxRetainedCapacity &&
		cap(state.probe) <= opsTerminalSSEFrameProbeLimit && cap(state.lineProbe) <= 256
}

func (w *opsCaptureWriter) lockActive() (*opsCaptureWriterState, gin.ResponseWriter) {
	if w == nil || w.state == nil {
		return nil, nil
	}
	state := w.state
	state.mu.RLock()
	if state.generation != w.generation || state.responseWriter == nil {
		state.mu.RUnlock()
		return nil, nil
	}
	return state, state.responseWriter
}

func (w *opsCaptureWriter) lockActiveWrite() (*opsCaptureWriterState, gin.ResponseWriter) {
	if w == nil || w.state == nil {
		return nil, nil
	}
	state := w.state
	state.mu.Lock()
	if state.generation != w.generation || state.responseWriter == nil {
		state.mu.Unlock()
		return nil, nil
	}
	return state, state.responseWriter
}

func (w *opsCaptureWriter) beginDelegatedCall() (*opsCaptureWriterState, gin.ResponseWriter) {
	if w == nil || w.state == nil {
		return nil, nil
	}
	state := w.state
	state.mu.Lock()
	if state.generation != w.generation || state.responseWriter == nil {
		state.mu.Unlock()
		return nil, nil
	}
	rw := state.responseWriter
	state.inFlight.Add(1)
	return state, rw
}

func finishDelegatedCall(state *opsCaptureWriterState) {
	if state != nil {
		state.inFlight.Done()
	}
}

func (w *opsCaptureWriter) setContextAndOps(ctx *gin.Context, ops *service.OpsService) {
	state, _ := w.lockActiveWrite()
	if state == nil {
		return
	}
	state.ctx = ctx
	state.ops = ops
	state.hasOps = true
	state.ingressRejected = false
	state.mu.Unlock()
}

func (w *opsCaptureWriter) capturedBytes() []byte {
	state, _ := w.lockActive()
	if state == nil {
		return nil
	}
	defer state.mu.RUnlock()
	return append([]byte(nil), state.buf.Bytes()...)
}

func (w *opsCaptureWriter) capturedTerminalError() (parsedOpsError, bool) {
	state, _ := w.lockActive()
	if state == nil {
		return parsedOpsError{}, false
	}
	defer state.mu.RUnlock()
	return state.terminalError, state.terminalFound
}

func (w *opsCaptureWriter) finalizeCapture() {
	state, _ := w.lockActiveWrite()
	if state == nil {
		return
	}
	defer state.mu.Unlock()
	state.finalizeResponseCapture()
}

func (w *opsCaptureWriter) Header() http.Header {
	state, rw := w.lockActive()
	if state == nil {
		return http.Header{}
	}
	defer state.mu.RUnlock()
	return rw.Header()
}
func (w *opsCaptureWriter) WriteHeader(code int) {
	state, rw := w.beginDelegatedCall()
	if state == nil {
		return
	}
	state.mu.Unlock()
	defer finishDelegatedCall(state)
	rw.WriteHeader(code)
}
func (w *opsCaptureWriter) WriteHeaderNow() {
	state, rw := w.beginDelegatedCall()
	if state == nil {
		return
	}
	state.mu.Unlock()
	defer finishDelegatedCall(state)
	rw.WriteHeaderNow()
}
func (w *opsCaptureWriter) Status() int {
	state, rw := w.lockActive()
	if state == nil {
		return 0
	}
	defer state.mu.RUnlock()
	return rw.Status()
}
func (w *opsCaptureWriter) Size() int {
	state, rw := w.lockActive()
	if state == nil {
		return -1
	}
	defer state.mu.RUnlock()
	return rw.Size()
}
func (w *opsCaptureWriter) Written() bool {
	state, rw := w.lockActive()
	if state == nil {
		return false
	}
	defer state.mu.RUnlock()
	return rw.Written()
}
func (w *opsCaptureWriter) Flush() {
	state, rw := w.beginDelegatedCall()
	if state == nil {
		return
	}
	state.mu.Unlock()
	defer finishDelegatedCall(state)
	rw.Flush()
}
func (w *opsCaptureWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	state, rw := w.beginDelegatedCall()
	if state == nil {
		return nil, nil, errors.New("response writer released")
	}
	state.mu.Unlock()
	defer finishDelegatedCall(state)
	return rw.Hijack()
}
func (w *opsCaptureWriter) CloseNotify() <-chan bool {
	state, rw := w.lockActive()
	if state == nil {
		ch := make(chan bool)
		close(ch)
		return ch
	}
	defer state.mu.RUnlock()
	return rw.CloseNotify()
}
func (w *opsCaptureWriter) Pusher() http.Pusher {
	state, rw := w.lockActive()
	if state == nil {
		return nil
	}
	defer state.mu.RUnlock()
	return rw.Pusher()
}

func (w *opsCaptureWriter) Write(b []byte) (int, error) {
	state, rw := w.beginDelegatedCall()
	if state == nil {
		return 0, nil
	}
	status := rw.Status()
	if status < 400 && len(b) > 0 {
		state.errorEvent.follow(b)
	}
	if !state.ingressRejected && !state.monitoringDisabledFor2xx(status) {
		state.captureResponseChunk(b, status)
	}
	state.mu.Unlock()
	defer finishDelegatedCall(state)
	return rw.Write(b)
}

func (w *opsCaptureWriter) WriteString(s string) (int, error) {
	state, rw := w.beginDelegatedCall()
	if state == nil {
		return 0, nil
	}
	status := rw.Status()
	if status < 400 && len(s) > 0 {
		state.errorEvent.follow(unsafe.Slice(unsafe.StringData(s), len(s)))
	}
	if !state.ingressRejected && !state.monitoringDisabledFor2xx(status) {
		state.captureResponseString(s, status)
	}
	state.mu.Unlock()
	defer finishDelegatedCall(state)
	return rw.WriteString(s)
}

var _ gin.ResponseWriter = (*opsCaptureWriter)(nil)

// writeErrorEvent sends data as an SSE event named error, unless the client already got one.
// Ops captures data as it was given in both cases, so it records the same failure.
func writeErrorEvent(writer gin.ResponseWriter, data string) error {
	w, ok := writer.(*opsCaptureWriter)
	if !ok {
		_, err := writer.WriteString("event: error\n" + data)
		return err
	}
	state, rw := w.beginDelegatedCall()
	if state == nil {
		return nil
	}
	sent := state.errorEvent.sent
	status := rw.Status()
	if !state.ingressRejected && !state.monitoringDisabledFor2xx(status) {
		state.captureResponseString(data, status)
	}
	if !sent {
		state.errorEvent.sent = true
	}
	state.mu.Unlock()
	defer finishDelegatedCall(state)
	if sent {
		return nil
	}
	_, err := rw.WriteString("event: error\n" + data)
	return err
}

// sseErrorEvent reads a stream like the Anthropic SDKs: the event name loses one space after
// the colon and nothing else, and the event is out only once a blank line ends it.
type sseErrorEvent struct {
	line  []byte
	cr    bool
	named bool
	sent  bool
}

func (e *sseErrorEvent) follow(chunk []byte) {
	for _, b := range chunk {
		crlf := e.cr && b == '\n'
		e.cr = b == '\r'
		switch {
		case crlf:
		case b != '\n' && b != '\r':
			if len(e.line) <= len("event: error") {
				e.line = append(e.line, b)
			}
		case len(e.line) == 0:
			e.sent = e.sent || e.named
		default:
			if name, ok := bytes.CutPrefix(e.line, []byte("event:")); ok {
				e.named = string(bytes.TrimPrefix(name, []byte{' '})) == "error"
			}
			e.line = e.line[:0]
		}
	}
}

func isOpsTerminalSSEFrame(frame []byte) bool {
	eventType, payload := parseOpsSSEFrameEnvelope(frame)
	if bytes.Equal(eventType, []byte("response.failed")) || bytes.Equal(eventType, []byte("error")) {
		return true
	}
	if len(payload) == 0 {
		return false
	}
	// Most successful frames cannot be terminal. Avoid JSON decoding on this
	// hot path while still validating any plausible terminal payload below.
	if !bytes.Contains(payload, []byte("response.failed")) && !bytes.Contains(payload, []byte(`"error"`)) {
		return false
	}
	var event struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(payload, &event) == nil &&
		(event.Type == "response.failed" || event.Type == "error")
}

func parseOpsSSEFrameEnvelope(frame []byte) ([]byte, []byte) {
	var eventType []byte
	var data []byte
	dataOwned := false
	dataSeen := false
	for len(frame) > 0 {
		line := frame
		lf := bytes.IndexByte(frame, '\n')
		cr := bytes.IndexByte(frame, '\r')
		idx := lf
		if idx < 0 || (cr >= 0 && cr < idx) {
			idx = cr
		}
		if idx >= 0 {
			line = frame[:idx]
			consume := idx + 1
			if frame[idx] == '\r' && consume < len(frame) && frame[consume] == '\n' {
				consume++
			}
			frame = frame[consume:]
		} else {
			frame = nil
		}
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		field, value, found := bytes.Cut(line, []byte{':'})
		if !found {
			value = nil
		}
		field = bytes.TrimSpace(field)
		value = bytes.TrimSpace(value)
		switch {
		case bytes.Equal(field, []byte("event")):
			eventType = value
		case bytes.Equal(field, []byte("data")):
			if !dataSeen {
				data = value
				dataSeen = true
				continue
			}
			if !dataOwned {
				data = append([]byte(nil), data...)
				dataOwned = true
			}
			data = append(data, '\n')
			data = append(data, value...)
		}
	}
	return bytes.TrimSpace(eventType), data
}

func (state *opsCaptureWriterState) monitoringDisabledFor2xx(status int) bool {
	return status < 400 && state.hasOps && (state.ops == nil || !state.ops.IsMonitoringEnabled(context.Background()))
}

func (state *opsCaptureWriterState) captureResponseString(s string, status int) {
	if len(s) == 0 {
		return
	}
	// captureResponseChunk never mutates or retains its input slice.
	state.captureResponseChunk(unsafe.Slice(unsafe.StringData(s), len(s)), status)
}

func (state *opsCaptureWriterState) captureResponseChunk(chunk []byte, status int) {
	if state == nil || state.limit <= 0 || len(chunk) == 0 || state.ingressRejected {
		return
	}
	if status >= 400 {
		if !state.shouldCapture() {
			return
		}
		state.appendCapturedResponse(chunk)
		return
	}
	if state.sseCapturing {
		if !state.shouldCapture() {
			return
		}
		state.appendTerminalProbe(chunk)
		state.appendCapturedResponse(chunk)
		return
	}
	if len(state.probe) == 0 && len(state.lineProbe) == 0 && !state.skipLF {
		// Most stream writes contain one or more complete successful SSE frames.
		// Skip the byte-wise frame parser when the chunk cannot contain a terminal
		// event and leaves no split frame to carry into the next write.
		if endsAtOpsSSEFrameBoundary(chunk) && !mayContainOpsTerminalSSE(chunk) {
			return
		}
		// Line-by-line SSE writes (and large response.created/completed frames
		// carrying "error":null) can also be skipped without buffering state.probe.
		if pos := skipBenignCompleteSSELines(chunk); pos > 0 {
			if pos == len(chunk) {
				return
			}
			chunk = chunk[pos:]
		}
	}
	if !state.shouldCapture() {
		return
	}
	for i, b := range chunk {
		if state.skipLF {
			state.skipLF = false
			if b == '\n' {
				continue
			}
		}
		if !state.lineTruncated {
			if len(state.lineProbe) < 256 {
				state.lineProbe = append(state.lineProbe, b)
			} else {
				state.lineTruncated = true
			}
		}
		if !state.frameTruncated {
			if len(state.probe) < opsTerminalSSEFrameProbeLimit {
				state.probe = append(state.probe, b)
			} else {
				state.frameTruncated = true
			}
		}
		if b != '\n' && b != '\r' {
			state.frameLineLen++
			continue
		}
		if b == '\r' {
			state.skipLF = true
		}
		if !state.lineTruncated && isOpsTerminalSSEEventLine(state.lineProbe) {
			state.sseCapturing = true
			state.terminalError = parsedOpsError{ErrorType: "upstream_error", StreamFailure: true}
			state.terminalFound = true
			state.appendCapturedResponse(state.lineProbe)
			state.probe = state.probe[:0]
			state.appendTerminalProbe(state.lineProbe)
			state.lineProbe = state.lineProbe[:0]
			state.frameLineLen = 0
			state.frameTruncated = false
			state.lineTruncated = false
			state.skipLF = false
			state.appendTerminalProbe(chunk[i+1:])
			state.appendCapturedResponse(chunk[i+1:])
			return
		}
		if state.frameLineLen != 0 {
			state.frameLineLen = 0
			state.lineProbe = state.lineProbe[:0]
			state.lineTruncated = false
			continue
		}
		if !state.frameTruncated && isOpsTerminalSSEFrame(state.probe) {
			state.sseCapturing = true
			state.terminalError, state.terminalFound = parseOpsSSEFailure(state.probe)
			state.appendCapturedResponse(state.probe)
			state.probe = state.probe[:0]
			state.appendCapturedResponse(chunk[i+1:])
			return
		}
		state.probe = state.probe[:0]
		state.lineProbe = state.lineProbe[:0]
		state.frameTruncated = false
		state.lineTruncated = false
	}
}

func skipBenignCompleteSSELines(chunk []byte) int {
	pos := 0
	for pos < len(chunk) {
		nl := bytes.IndexByte(chunk[pos:], '\n')
		if nl < 0 {
			break
		}
		line := chunk[pos : pos+nl]
		if cr := bytes.IndexByte(line, '\r'); cr >= 0 {
			if cr != len(line)-1 {
				break
			}
			line = line[:len(line)-1]
		}
		if len(line) == 0 || line[0] == ':' ||
			bytes.HasPrefix(line, []byte("id:")) ||
			bytes.HasPrefix(line, []byte("retry:")) {
			pos += nl + 1
			continue
		}
		if bytes.HasPrefix(line, []byte("event:")) {
			if isOpsTerminalSSEEventLine(line) {
				break
			}
			pos += nl + 1
			continue
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			payload := trimOpsASCIIWhitespace(line[len("data:"):])
			if !isBenignCompleteSSEDataPayload(payload) {
				break
			}
			pos += nl + 1
			continue
		}
		break
	}
	return pos
}

func trimOpsASCIIWhitespace(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t' || b[start] == '\r') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\r') {
		end--
	}
	return b[start:end]
}

func isBenignCompleteSSEDataPayload(payload []byte) bool {
	if bytes.Equal(payload, []byte("[DONE]")) {
		return true
	}
	if len(payload) < 2 || payload[0] != '{' || payload[len(payload)-1] != '}' {
		return false
	}
	hasNeedle := bytes.Contains(payload, []byte("response.failed")) || bytes.Contains(payload, []byte(`"error"`))
	validSingleObj, hasEscapedTopKey, typeCount, typePlain, typeVal := inspectOpsSSEJSONObject(payload)
	if !validSingleObj {
		return false
	}
	if !hasNeedle {
		return true
	}
	if hasEscapedTopKey || typeCount != 1 || !typePlain {
		return false
	}
	return string(typeVal) != "error" && string(typeVal) != "response.failed"
}

const (
	opsJSONMaxDepth = 10000
	opsJSONSWARLo   = uint64(0x0101010101010101)
	opsJSONSWARHi   = uint64(0x8080808080808080)
)

var opsJSONStringClass = func() (t [256]uint8) {
	for i := 0; i < 0x20; i++ {
		t[i] = 3
	}
	t['"'] = 1
	t['\\'] = 2
	return
}()

// inspectOpsSSEJSONObject validates in zero allocations that b is one complete
// JSON object (closing only at len(b)-1) and inspects top-level "type" strings.
func inspectOpsSSEJSONObject(b []byte) (validSingleObj, hasEscapedTopKey bool, typeCount int, typePlain bool, typeVal []byte) {
	n := len(b)
	if n < 2 || b[0] != '{' || b[n-1] != '}' {
		return false, false, 0, false, nil
	}
	var stackBuf [64]byte
	stack := stackBuf[:0]
	stack = append(stack, '{')

	const (
		sValue = iota
		sObjFirst
		sKey
		sColon
		sArrFirst
		sAfter
	)
	state := sObjFirst
	i := 1
	expectingTypeVal := false

	for {
		for i < n && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
			i++
		}
		if i >= n {
			return state == sAfter && len(stack) == 0, hasEscapedTopKey, typeCount, typePlain, typeVal
		}
		c := b[i]
		switch state {
		case sValue:
			isTopTypeVal := expectingTypeVal && len(stack) == 1
			expectingTypeVal = false
			switch {
			case c == '{':
				if len(stack) >= opsJSONMaxDepth {
					return false, false, 0, false, nil
				}
				stack = append(stack, '{')
				i++
				state = sObjFirst
			case c == '[':
				if len(stack) >= opsJSONMaxDepth {
					return false, false, 0, false, nil
				}
				stack = append(stack, '[')
				i++
				state = sArrFirst
			case c == '"':
				strStart := i + 1
				next, esc, ok := validOpsJSONString(b, strStart)
				if !ok {
					return false, false, 0, false, nil
				}
				if isTopTypeVal {
					if !esc {
						typePlain = true
						typeVal = b[strStart : next-1]
					} else {
						typePlain = false
					}
				}
				i = next
				state = sAfter
			case c == '-' || (c >= '0' && c <= '9'):
				next, ok := validOpsJSONNumber(b, i)
				if !ok {
					return false, false, 0, false, nil
				}
				i = next
				state = sAfter
			case c == 't':
				if n-i < 4 || string(b[i:i+4]) != "true" {
					return false, false, 0, false, nil
				}
				i += 4
				state = sAfter
			case c == 'f':
				if n-i < 5 || string(b[i:i+5]) != "false" {
					return false, false, 0, false, nil
				}
				i += 5
				state = sAfter
			case c == 'n':
				if n-i < 4 || string(b[i:i+4]) != "null" {
					return false, false, 0, false, nil
				}
				i += 4
				state = sAfter
			default:
				return false, false, 0, false, nil
			}
		case sObjFirst:
			switch c {
			case '}':
				stack = stack[:len(stack)-1]
				i++
				if len(stack) == 0 && i != n {
					return false, false, 0, false, nil
				}
				state = sAfter
			case '"':
				keyStart := i + 1
				next, esc, ok := validOpsJSONString(b, keyStart)
				if !ok {
					return false, false, 0, false, nil
				}
				if len(stack) == 1 {
					if esc {
						hasEscapedTopKey = true
					} else if k := b[keyStart : next-1]; string(k) == "type" {
						typeCount++
						expectingTypeVal = true
					} else if len(k) == 4 &&
						(k[0]|0x20) == 't' && (k[1]|0x20) == 'y' && (k[2]|0x20) == 'p' && (k[3]|0x20) == 'e' {
						hasEscapedTopKey = true
					}
				}
				i = next
				state = sColon
			default:
				return false, false, 0, false, nil
			}
		case sKey:
			if c != '"' {
				return false, false, 0, false, nil
			}
			keyStart := i + 1
			next, esc, ok := validOpsJSONString(b, keyStart)
			if !ok {
				return false, false, 0, false, nil
			}
			if len(stack) == 1 {
				if esc {
					hasEscapedTopKey = true
				} else if k := b[keyStart : next-1]; string(k) == "type" {
					typeCount++
					expectingTypeVal = true
				} else if len(k) == 4 &&
					(k[0]|0x20) == 't' && (k[1]|0x20) == 'y' && (k[2]|0x20) == 'p' && (k[3]|0x20) == 'e' {
					hasEscapedTopKey = true
				}
			}
			i = next
			state = sColon
		case sColon:
			if c != ':' {
				return false, false, 0, false, nil
			}
			i++
			state = sValue
		case sArrFirst:
			if c == ']' {
				stack = stack[:len(stack)-1]
				i++
				state = sAfter
			} else {
				state = sValue
			}
		case sAfter:
			if len(stack) == 0 {
				return false, false, 0, false, nil
			}
			if stack[len(stack)-1] == '{' {
				switch c {
				case ',':
					i++
					state = sKey
				case '}':
					stack = stack[:len(stack)-1]
					i++
					if len(stack) == 0 && i != n {
						return false, false, 0, false, nil
					}
				default:
					return false, false, 0, false, nil
				}
			} else {
				switch c {
				case ',':
					i++
					state = sValue
				case ']':
					stack = stack[:len(stack)-1]
					i++
				default:
					return false, false, 0, false, nil
				}
			}
		}
	}
}

func validOpsJSONString(b []byte, i int) (end int, esc, ok bool) {
	n := len(b)
	for i < n {
		if opsJSONStringClass[b[i]] == 0 {
			for i+8 <= n {
				w := binary.LittleEndian.Uint64(b[i:])
				ctrl := (w - 0x20*opsJSONSWARLo) &^ w & opsJSONSWARHi
				q := w ^ (0x22 * opsJSONSWARLo)
				quote := (q - opsJSONSWARLo) &^ q & opsJSONSWARHi
				e := w ^ (0x5c * opsJSONSWARLo)
				bk := (e - opsJSONSWARLo) &^ e & opsJSONSWARHi
				if (ctrl | quote | bk) != 0 {
					break
				}
				i += 8
			}
			for i < n && opsJSONStringClass[b[i]] == 0 {
				i++
			}
		}
		if i >= n {
			return i, esc, false
		}
		switch opsJSONStringClass[b[i]] {
		case 1:
			return i + 1, esc, true
		case 2:
			esc = true
			i++
			if i >= n {
				return i, esc, false
			}
			switch b[i] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i++
			case 'u':
				if n-i < 5 {
					return i, esc, false
				}
				for k := 1; k <= 4; k++ {
					h := b[i+k]
					if (h < '0' || h > '9') && (h < 'a' || h > 'f') && (h < 'A' || h > 'F') {
						return i, esc, false
					}
				}
				i += 5
			default:
				return i, esc, false
			}
		default:
			return i, esc, false
		}
	}
	return i, esc, false
}

func validOpsJSONNumber(b []byte, i int) (int, bool) {
	n := len(b)
	if b[i] == '-' {
		i++
		if i >= n {
			return i, false
		}
	}
	switch {
	case b[i] == '0':
		i++
	case b[i] >= '1' && b[i] <= '9':
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	default:
		return i, false
	}
	if i < n && b[i] == '.' {
		i++
		if i >= n || b[i] < '0' || b[i] > '9' {
			return i, false
		}
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	if i < n && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < n && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if i >= n || b[i] < '0' || b[i] > '9' {
			return i, false
		}
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	return i, true
}

func endsAtOpsSSEFrameBoundary(chunk []byte) bool {
	return bytes.HasSuffix(chunk, []byte("\n\n")) ||
		bytes.HasSuffix(chunk, []byte("\r\n\r\n")) ||
		bytes.HasSuffix(chunk, []byte("\r\r"))
}

func mayContainOpsTerminalSSE(chunk []byte) bool {
	if bytes.Contains(chunk, []byte("response.failed")) {
		return true
	}
	return bytes.Contains(chunk, []byte("error")) &&
		(bytes.Contains(chunk, []byte("event")) || bytes.Contains(chunk, []byte(`"type"`)))
}

func isOpsTerminalSSEEventLine(line []byte) bool {
	line = bytes.TrimSpace(line)
	field, value, found := bytes.Cut(line, []byte{':'})
	return found && bytes.Equal(bytes.TrimSpace(field), []byte("event")) &&
		(bytes.Equal(bytes.TrimSpace(value), []byte("response.failed")) ||
			bytes.Equal(bytes.TrimSpace(value), []byte("error")))
}

func (state *opsCaptureWriterState) appendTerminalProbe(chunk []byte) {
	remaining := opsTerminalSSEFrameProbeLimit - len(state.probe)
	if remaining <= 0 {
		state.frameTruncated = true
		return
	}
	if len(chunk) > remaining {
		chunk = chunk[:remaining]
		state.frameTruncated = true
	}
	state.probe = append(state.probe, chunk...)
}

func (state *opsCaptureWriterState) finalizeResponseCapture() {
	if state == nil {
		return
	}
	if state.terminalFound {
		if parsed, ok := parseOpsSSEFailure(state.probe); ok {
			state.terminalError = parsed
		}
		return
	}
	if state.frameTruncated || len(state.probe) == 0 || !isOpsTerminalSSEFrame(state.probe) {
		return
	}
	state.sseCapturing = true
	state.appendCapturedResponse(state.probe)
	state.terminalError, state.terminalFound = parseOpsSSEFailure(state.probe)
	if !state.terminalFound {
		state.terminalError = parsedOpsError{ErrorType: "upstream_error", StreamFailure: true}
		state.terminalFound = true
	}
}

func (state *opsCaptureWriterState) appendCapturedResponse(chunk []byte) {
	remaining := state.limit - state.buf.Len()
	if remaining <= 0 {
		return
	}
	if len(chunk) > remaining {
		chunk = chunk[:remaining]
	}
	_, _ = state.buf.Write(chunk)
}

func (state *opsCaptureWriterState) shouldCapture() bool {
	if state.ingressRejected {
		return false
	}
	if state.ctx == nil {
		return true
	}
	if _, rejected := middleware2.GetIngressRejectReason(state.ctx); rejected {
		state.ingressRejected = true
		return false
	}
	return true
}

// OpsErrorLoggerMiddleware records error responses (status >= 400) into ops_error_logs.
//
// Notes:
// - It buffers response bodies only for status >= 400 or terminal SSE frames.
// - Streaming errors after the response has started (SSE) may still need explicit logging.
func OpsErrorLoggerMiddleware(ops *service.OpsService) gin.HandlerFunc {
	return func(c *gin.Context) {
		originalWriter := c.Writer
		w := acquireOpsCaptureWriter(originalWriter)
		w.setContextAndOps(c, ops)
		defer func() {
			// Restore the original writer before returning so outer middlewares
			// don't observe a pooled wrapper that has been released.
			if c.Writer == w {
				c.Writer = originalWriter
			}
			releaseOpsCaptureWriter(w)
		}()
		c.Writer = w
		c.Set(opsRequestStartKey, time.Now())
		// 入站请求头快照：在业务处理之前采一次（后续中间件/服务可能改写请求体，
		// 但原始头不会再变）。上游出站与回程头由 HTTPUpstream 装饰器回写。
		service.SetOpsRequestHeaders(c, c.Request.Header)
		// 把 gin.Context 挂到 request context，供只拿得到 *http.Request 的
		// 上游调用层回写头快照（见 service.CaptureOpsUpstreamHeaders）。
		c.Request = c.Request.WithContext(service.WithOpsGinContext(c.Request.Context(), c))
		c.Next()
		w.finalizeCapture()

		if _, rejected := middleware2.GetIngressRejectReason(c); rejected {
			return
		}

		if ops == nil {
			return
		}
		if !ops.IsMonitoringEnabled(c.Request.Context()) {
			return
		}
		if c.GetBool(opsDedicatedErrorRecordedKey) {
			return
		}

		if shouldSkipOpsErrorLogForCyber(c) {
			return
		}

		status := c.Writer.Status()
		body := w.capturedBytes()
		parsed := parseOpsErrorResponse(body)
		if !parsed.StreamFailure {
			if terminal, ok := w.capturedTerminalError(); ok {
				parsed = terminal
			}
		}
		if status < 400 {
			if parsed.StreamFailure {
				status = inferStreamFailureStatus(c, parsed)
				if service.IsOpsRequestScopedError(c) && status >= http.StatusInternalServerError {
					status = http.StatusBadRequest
				}
			} else {
				// A marked in-band error is a visible request failure even though its
				// wire status is already 200. Otherwise retain recovered attempts as a
				// provider-health row whose 2xx status keeps it outside request SLA.
				if streamErrs := service.GetOpsStreamErrors(c); len(streamErrs) > 0 {
					logOpsStreamError(c, ops, status)
					// 请求级带内结果不承载上游归因，此前尝试的上游错误仍按恢复行记录。
					if opsStreamErrorsAllRequestScoped(streamErrs) {
						logOpsRecoveredUpstream(c, ops, status)
					}
				} else {
					logOpsRecoveredUpstream(c, ops, status)
				}
				return
			}
		}

		// Skip logging if a passthrough rule with skip_monitoring=true matched.
		if shouldSkipFinalOpsFailure(c) {
			return
		}

		// Skip logging if the error should be filtered based on settings
		isUpstreamError := !service.IsOpsRequestScopedError(c) && (hasOpsUpstreamErrorContext(c) || hasOpsAccountAuthFailure(c))
		if shouldSkipOpsErrorLog(c.Request.Context(), ops, parsed.Message, string(body), c.Request.URL.Path, isUpstreamError) {
			return
		}
		if shouldSkipHighChurnOpsError(normalizeOpsErrorType(parsed.ErrorType, parsed.Code), status, parsed.Message) {
			return
		}

		apiKey := getOpsAPIKey(c)

		clientRequestID, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)

		model, _ := c.Get(opsModelKey)
		streamV, _ := c.Get(opsStreamKey)
		accountIDV, _ := c.Get(opsAccountIDKey)

		var modelName string
		if s, ok := model.(string); ok {
			modelName = s
		}
		stream := false
		if b, ok := streamV.(bool); ok {
			stream = b
		}
		var accountID *int64
		if v, ok := accountIDV.(int64); ok && v > 0 {
			accountID = &v
		}

		fallbackPlatform := guessPlatformFromPath(c.Request.URL.Path)
		platform := resolveOpsPlatform(c.Request.Context(), apiKey, fallbackPlatform)

		requestID, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
		requestID = strings.TrimSpace(requestID)
		if requestID == "" {
			requestID = c.Writer.Header().Get("X-Request-Id")
			if requestID == "" {
				requestID = c.Writer.Header().Get("x-request-id")
			}
		}

		// Google 格式错误体没有 type 字段，或请求级客户端失败携带非标准类型：按网关回写时登记的错误类型补齐。
		if errType, code := service.OpsLocalErrorType(c); errType != "" {
			if service.IsOpsRequestScopedError(c) && (parsed.StreamFailure || !isKnownOpsErrorType(parsed.ErrorType) || parsed.ErrorType == "api_error") {
				parsed.ErrorType = errType
				if code != "" && parsed.Code == "" {
					parsed.Code = code
				}
			} else if !parsed.StreamFailure && (parsed.ErrorType == "" || parsed.ErrorType == "api_error") {
				parsed.ErrorType = errType
				if code != "" {
					parsed.Code = code
				}
			}
		}
		normalizedType := normalizeOpsErrorType(parsed.ErrorType, parsed.Code)

		phase, isBusinessLimited, errorOwner, errorSource := classifyOpsErrorLog(c, normalizedType, parsed.Message, parsed.Code, status)

		entry := &service.OpsInsertErrorLogInput{
			RequestID:       requestID,
			ClientRequestID: clientRequestID,

			AccountID: accountID,
			Platform:  platform,
			Model:     modelName,
			RequestPath: func() string {
				if c.Request != nil && c.Request.URL != nil {
					return c.Request.URL.Path
				}
				return ""
			}(),
			Stream:           stream,
			InboundEndpoint:  GetInboundEndpoint(c),
			UpstreamEndpoint: GetUpstreamEndpoint(c, platform),
			RequestedModel:   modelName,
			UpstreamModel: func() string {
				if v, ok := c.Get(opsUpstreamModelKey); ok {
					if s, ok := v.(string); ok {
						return strings.TrimSpace(s)
					}
				}
				return ""
			}(),
			RequestType: func() *int16 {
				if v, ok := c.Get(opsRequestTypeKey); ok {
					switch t := v.(type) {
					case int16:
						return &t
					case int:
						v16 := int16(t)
						return &v16
					}
				}
				return nil
			}(),
			UserAgent: c.GetHeader("User-Agent"),

			// 三份头快照（入站 / 出站 / 回程）。快照在采集阶段已脱敏并截断。
			RequestHeaders:          service.GetOpsRequestHeaders(c),
			UpstreamRequestHeaders:  service.GetOpsUpstreamRequestHeaders(c),
			UpstreamResponseHeaders: service.GetOpsUpstreamResponseHeaders(c),

			ErrorPhase:        phase,
			ErrorType:         normalizedType,
			Severity:          classifyOpsSeverity(normalizedType, status),
			StatusCode:        status,
			IsBusinessLimited: isBusinessLimited,
			IsCountTokens:     isCountTokensRequest(c),

			ErrorMessage: parsed.Message,
			// Sanitize each SSE data payload before the body enters the async queue.
			ErrorBody:   sanitizeOpsSSEDataForPersistence(body),
			ErrorSource: errorSource,
			ErrorOwner:  errorOwner,

			CreatedAt: time.Now(),
		}
		applyOpsLatencyFieldsFromContext(c, entry)
		applyOpsUpstreamFieldsFromContext(c, entry)
		if parsed.StreamFailure {
			if message := strings.TrimSpace(parsed.Message); message != "" {
				// Keep the raw counterpart of this terminal message, not an earlier attempt.
				if entry.UpstreamErrorMessage != nil && service.ClientUpstreamErrorMessage(*entry.UpstreamErrorMessage) == message {
					message = *entry.UpstreamErrorMessage
				} else if streamErr, ok := service.GetOpsStreamError(c); ok && service.ClientUpstreamErrorMessage(streamErr.Message) == message {
					message = streamErr.Message
				}
				entry.UpstreamErrorMessage = &message
			}
			if status >= 400 {
				finalStatus := status
				entry.UpstreamStatusCode = &finalStatus
			}
		}
		suppressOpsUpstreamAttributionForLocalModelConfiguration(c, entry)
		if status == http.StatusBadRequest &&
			entry.UpstreamStatusCode != nil && *entry.UpstreamStatusCode == http.StatusBadRequest {
			code := parsed.Code
			// Protocol conversion can omit the client code; only consult the final upstream attempt.
			if code == "" && !parsed.StreamFailure && entry.UpstreamErrorDetail != nil {
				var upstream struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if json.Unmarshal([]byte(*entry.UpstreamErrorDetail), &upstream) == nil {
					code = upstream.Error.Code
				}
			}
			if code == "input_too_small" {
				entry.ErrorMessage = service.OpsMinimumInputPolicyMessagePrefix + entry.ErrorMessage
			}
		}

		if apiKey != nil {
			entry.APIKeyID = &apiKey.ID
			// 有效 key 报错时快照前缀，key 之后被删也保留。
			entry.APIKeyPrefix = apiKeyDisplayPrefix(apiKey)
			if apiKey.User != nil {
				entry.UserID = &apiKey.User.ID
				entry.UserSubsiteID = opsPositiveInt64Ptr(apiKey.User.SubsiteID)
			}
			if apiKey.GroupID != nil {
				entry.GroupID = apiKey.GroupID
			}
			// Prefer group platform if present (more stable than inferring from path).
			if apiKey.Group != nil && apiKey.Group.Platform != "" {
				entry.Platform = apiKey.Group.Platform
			}
		}

		var clientIP string
		if ip := strings.TrimSpace(ip.GetClientIP(c)); ip != "" {
			clientIP = ip
			entry.ClientIP = &clientIP
		}
		applyOpsTelemetryFields(c, entry, parsed.Code, body)

		enqueueOpsErrorLog(ops, entry)
	}
}

func logOpsRecoveredUpstream(c *gin.Context, ops *service.OpsService, finalStatus int) {
	if c == nil || ops == nil || finalStatus >= 400 {
		return
	}

	entry := &service.OpsInsertErrorLogInput{StatusCode: finalStatus}
	applyOpsUpstreamFieldsFromContext(c, entry)
	if len(entry.UpstreamErrors) > 0 {
		visibleEvents := make([]*service.OpsUpstreamErrorEvent, 0, len(entry.UpstreamErrors))
		for _, event := range entry.UpstreamErrors {
			if event != nil && !event.SkipMonitoring {
				visibleEvents = append(visibleEvents, event)
			}
		}
		if len(visibleEvents) == 0 {
			return
		}
		applyOpsUpstreamErrorEvents(entry, visibleEvents)
	}
	if entry.UpstreamStatusCode == nil && entry.UpstreamErrorMessage == nil &&
		entry.UpstreamErrorDetail == nil && len(entry.UpstreamErrors) == 0 {
		return
	}

	lastStatus := 0
	if entry.UpstreamStatusCode != nil {
		lastStatus = *entry.UpstreamStatusCode
	}
	lastStage := ""
	for i := len(entry.UpstreamErrors) - 1; i >= 0; i-- {
		if event := entry.UpstreamErrors[i]; event != nil {
			lastStage = event.Stage
			if event.AccountID > 0 {
				accountID := event.AccountID
				entry.AccountID = &accountID
			}
			break
		}
	}
	if entry.AccountID == nil {
		if accountID, ok := c.Get(opsAccountIDKey); ok {
			if value, ok := accountID.(int64); ok && value > 0 {
				entry.AccountID = &value
			}
		}
	}

	entry.ErrorPhase = "upstream"
	entry.ErrorType = "upstream_error"
	entry.ErrorSource = "upstream_http"
	entry.ErrorOwner = "provider"
	entry.Severity = classifyOpsSeverity(entry.ErrorType, lastStatus)
	entry.IsCountTokens = isCountTokensRequest(c)
	entry.CreatedAt = time.Now()
	entry.ErrorMessage = "Recovered upstream error"
	if lastStage == string(service.GatewayFailureStageAccountAuth) {
		entry.ErrorPhase = string(service.GatewayFailureStageAccountAuth)
		entry.ErrorMessage = "Recovered account authentication failure"
	} else if lastStatus > 0 {
		entry.ErrorMessage += " " + strconv.Itoa(lastStatus)
	}
	if entry.UpstreamErrorMessage != nil && strings.TrimSpace(*entry.UpstreamErrorMessage) != "" {
		entry.ErrorMessage += ": " + strings.TrimSpace(*entry.UpstreamErrorMessage)
	}
	entry.ErrorMessage = truncateString(entry.ErrorMessage, 2048)
	if shouldSkipHighChurnOpsRecovered(entry) {
		return
	}

	if c.Request != nil {
		entry.UserAgent = c.GetHeader("User-Agent")
		if c.Request.URL != nil {
			entry.RequestPath = c.Request.URL.Path
		}
		if c.Request.Context() != nil {
			entry.ClientRequestID, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
			entry.RequestID, _ = c.Request.Context().Value(ctxkey.RequestID).(string)
		}
	}
	entry.RequestID = strings.TrimSpace(entry.RequestID)
	if entry.RequestID == "" {
		entry.RequestID = c.Writer.Header().Get("X-Request-Id")
	}
	entry.RequestHeaders = service.GetOpsRequestHeaders(c)
	entry.UpstreamRequestHeaders = service.GetOpsUpstreamRequestHeaders(c)
	entry.UpstreamResponseHeaders = service.GetOpsUpstreamResponseHeaders(c)
	entry.Model = c.GetString(opsModelKey)
	entry.RequestedModel = entry.Model
	entry.Stream = c.GetBool(opsStreamKey)
	entry.InboundEndpoint = GetInboundEndpoint(c)
	entry.UpstreamModel = c.GetString(opsUpstreamModelKey)
	entry.RequestType = opsRequestTypeFromContext(c)

	apiKey := getOpsAPIKey(c)
	fallbackPlatform := guessPlatformFromPath(entry.RequestPath)
	requestContext := context.Background()
	if c.Request != nil {
		requestContext = c.Request.Context()
	}
	entry.Platform = resolveOpsPlatform(requestContext, apiKey, fallbackPlatform)
	entry.UpstreamEndpoint = GetUpstreamEndpoint(c, entry.Platform)
	if apiKey != nil {
		entry.APIKeyID = &apiKey.ID
		entry.APIKeyPrefix = apiKeyDisplayPrefix(apiKey)
		if apiKey.User != nil {
			entry.UserID = &apiKey.User.ID
			entry.UserSubsiteID = opsPositiveInt64Ptr(apiKey.User.SubsiteID)
		}
		if apiKey.GroupID != nil {
			entry.GroupID = apiKey.GroupID
		}
		if apiKey.Group != nil && apiKey.Group.Platform != "" {
			entry.Platform = apiKey.Group.Platform
		}
	}
	if clientIP := strings.TrimSpace(ip.GetClientIP(c)); clientIP != "" {
		entry.ClientIP = &clientIP
	}
	applyOpsLatencyFieldsFromContext(c, entry)
	applyOpsTelemetryFields(c, entry, "", nil)
	enqueueOpsErrorLog(ops, entry)
}

func opsPositiveInt64Ptr(v *int64) *int64 {
	if v == nil || *v <= 0 {
		return nil
	}
	copied := *v
	return &copied
}

func opsRequestTypeFromContext(c *gin.Context) *int16 {
	if c == nil {
		return nil
	}
	if value, ok := c.Get(opsRequestTypeKey); ok {
		switch typed := value.(type) {
		case int16:
			result := typed
			return &result
		case int:
			result := int16(typed)
			return &result
		}
	}
	return nil
}

// logOpsStreamError 记录挂在 2xx 响应上的带内错误（就地 SSE error 帧、非流式正文里的
// 请求级结果等）。由于 wire 状态码停留在 2xx，常规的 status>=400 捕获路径不会触发；
// 标记方通过 service.MarkOpsStreamError / MarkOpsStreamErrorValue 登记，此函数据此补记
// 错误日志。上游错误上下文（若有）是否参与分类与归因由标记的 RequestScoped 决定。
func logOpsStreamError(c *gin.Context, ops *service.OpsService, wireStatus int) {
	for _, streamErr := range service.GetOpsStreamErrors(c) {
		logOpsStreamErrorValue(c, ops, wireStatus, streamErr)
	}
}

func opsStreamErrorsAllRequestScoped(streamErrs []service.OpsStreamError) bool {
	if len(streamErrs) == 0 {
		return false
	}
	for _, streamErr := range streamErrs {
		if !streamErr.RequestScoped {
			return false
		}
	}
	return true
}

func logOpsStreamErrorValue(c *gin.Context, ops *service.OpsService, wireStatus int, streamErr service.OpsStreamError) {
	// 命中 skip_monitoring=true 透传规则的请求跳过落库，与其它分支一致。
	if streamErr.SkipMonitoring || (streamErr.Turn == 0 && !streamErr.RequestScoped && shouldSkipFinalOpsFailure(c)) {
		return
	}

	// 复用与 status>=400 分支相同的设置过滤（context canceled / 无可用账号等）。
	var isUpstreamError bool
	if !streamErr.RequestScoped {
		if streamErr.Turn > 0 {
			isUpstreamError = streamErr.UpstreamStatus > 0 ||
				strings.TrimSpace(streamErr.UpstreamMessage) != "" ||
				strings.TrimSpace(streamErr.UpstreamDetail) != "" ||
				len(streamErr.UpstreamErrors) > 0
		} else {
			isUpstreamError = hasOpsUpstreamErrorContext(c) || hasOpsAccountAuthFailure(c)
		}
	}
	if shouldSkipOpsErrorLog(c.Request.Context(), ops, streamErr.Message, streamErr.Message, c.Request.URL.Path, isUpstreamError) {
		return
	}

	// 分级用「本应返回的状态码」(如并发限流 429)，wire 状态码缺省时回退。
	classifyStatus := streamErr.IntendedStatus
	if classifyStatus <= 0 {
		classifyStatus = wireStatus
	}
	normalizedType := normalizeOpsErrorType(streamErr.ErrType, streamErr.Code)
	var phase, errorOwner, errorSource string
	var isBusinessLimited bool
	if streamErr.RequestScoped {
		// 请求级带内结果只按错误类型分类，此前尝试残留的上游错误上下文不参与判定。
		phase = classifyOpsPhase(normalizedType, streamErr.Message, streamErr.Code)
		isBusinessLimited = true
		errorOwner = classifyOpsErrorOwner(phase, streamErr.Message)
		errorSource = classifyOpsErrorSource(phase, streamErr.Message)
	} else {
		phase, isBusinessLimited, errorOwner, errorSource = classifyOpsErrorLog(c, normalizedType, streamErr.Message, streamErr.Code, classifyStatus)
	}
	recordedStatus := wireStatus
	if streamErr.IntendedStatus >= 400 && (streamErr.CountTowardsSLA || streamErr.RequestScoped) {
		recordedStatus = streamErr.IntendedStatus
	}
	errorBody := ""
	if streamErr.Code != "" {
		if payload, err := json.Marshal(gin.H{"error": gin.H{
			"type": normalizedType, "code": streamErr.Code, "message": streamErr.Message,
		}}); err == nil {
			errorBody = string(payload)
		}
	}

	apiKey := getOpsAPIKey(c)
	clientRequestID, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)

	model, _ := c.Get(opsModelKey)
	var modelName string
	if s, ok := model.(string); ok {
		modelName = s
	}
	accountIDV, _ := c.Get(opsAccountIDKey)
	var accountID *int64
	if v, ok := accountIDV.(int64); ok && v > 0 {
		accountID = &v
	}

	fallbackPlatform := guessPlatformFromPath(c.Request.URL.Path)
	platform := resolveOpsPlatform(c.Request.Context(), apiKey, fallbackPlatform)

	requestID, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID = c.Writer.Header().Get("X-Request-Id")
		if requestID == "" {
			requestID = c.Writer.Header().Get("x-request-id")
		}
	}

	entry := &service.OpsInsertErrorLogInput{
		RequestID:       requestID,
		ClientRequestID: clientRequestID,

		AccountID: accountID,
		Platform:  platform,
		Model:     modelName,
		RequestPath: func() string {
			if c.Request != nil && c.Request.URL != nil {
				return c.Request.URL.Path
			}
			return ""
		}(),
		// 带内错误默认挂在 SSE 流上；NonStream 标记的来自非流式 2xx 响应体。
		Stream:           !streamErr.NonStream,
		InboundEndpoint:  GetInboundEndpoint(c),
		UpstreamEndpoint: GetUpstreamEndpoint(c, platform),
		RequestedModel:   modelName,
		UpstreamModel: func() string {
			if v, ok := c.Get(opsUpstreamModelKey); ok {
				if s, ok := v.(string); ok {
					return strings.TrimSpace(s)
				}
			}
			return ""
		}(),
		RequestType: func() *int16 {
			if v, ok := c.Get(opsRequestTypeKey); ok {
				switch t := v.(type) {
				case int16:
					return &t
				case int:
					v16 := int16(t)
					return &v16
				}
			}
			return nil
		}(),
		UserAgent: c.GetHeader("User-Agent"),

		RequestHeaders: service.GetOpsRequestHeaders(c),

		ErrorPhase:        phase,
		ErrorType:         normalizedType,
		Severity:          classifyOpsSeverity(normalizedType, classifyStatus),
		StatusCode:        recordedStatus,
		IsBusinessLimited: isBusinessLimited,
		IsCountTokens:     isCountTokensRequest(c),

		ErrorMessage: streamErr.Message,
		ErrorBody:    errorBody,
		ErrorSource:  errorSource,
		ErrorOwner:   errorOwner,

		CreatedAt: time.Now(),
	}
	applyOpsLatencyFieldsFromContext(c, entry)
	if !streamErr.RequestScoped {
		entry.UpstreamRequestHeaders = service.GetOpsUpstreamRequestHeaders(c)
		entry.UpstreamResponseHeaders = service.GetOpsUpstreamResponseHeaders(c)
		applyOpsUpstreamFieldsFromContext(c, entry)
	}
	if streamErr.Turn > 0 && !streamErr.RequestScoped {
		applyOpsStreamErrorSnapshot(entry, streamErr)
	}

	if apiKey != nil {
		entry.APIKeyID = &apiKey.ID
		entry.APIKeyPrefix = apiKeyDisplayPrefix(apiKey)
		if apiKey.User != nil {
			entry.UserID = &apiKey.User.ID
			entry.UserSubsiteID = opsPositiveInt64Ptr(apiKey.User.SubsiteID)
		}
		if apiKey.GroupID != nil {
			entry.GroupID = apiKey.GroupID
		}
		if apiKey.Group != nil && apiKey.Group.Platform != "" {
			entry.Platform = apiKey.Group.Platform
		}
	}

	if clientIP := strings.TrimSpace(ip.GetClientIP(c)); clientIP != "" {
		entry.ClientIP = &clientIP
	}
	applyOpsTelemetryFields(c, entry, streamErr.Code, []byte(errorBody))

	enqueueOpsErrorLog(ops, entry)
}

func applyOpsStreamErrorSnapshot(entry *service.OpsInsertErrorLogInput, streamErr service.OpsStreamError) {
	if entry == nil {
		return
	}
	if streamErr.AccountID > 0 {
		accountID := streamErr.AccountID
		entry.AccountID = &accountID
	}
	entry.UpstreamModel = strings.TrimSpace(streamErr.UpstreamModel)
	entry.UpstreamStatusCode = nil
	if streamErr.UpstreamStatus > 0 {
		status := streamErr.UpstreamStatus
		entry.UpstreamStatusCode = &status
	}
	entry.UpstreamErrorMessage = nil
	if message := strings.TrimSpace(streamErr.UpstreamMessage); message != "" {
		entry.UpstreamErrorMessage = &message
	}
	entry.UpstreamErrorDetail = nil
	if detail := strings.TrimSpace(streamErr.UpstreamDetail); detail != "" {
		entry.UpstreamErrorDetail = &detail
	}
	entry.UpstreamErrors = streamErr.UpstreamErrors
	lastStage := ""
	for i := len(streamErr.UpstreamErrors) - 1; i >= 0; i-- {
		if streamErr.UpstreamErrors[i] != nil {
			lastStage = streamErr.UpstreamErrors[i].Stage
			break
		}
	}
	if lastStage == string(service.GatewayFailureStageAccountAuth) {
		entry.ErrorPhase = string(service.GatewayFailureStageAccountAuth)
		entry.ErrorOwner = "provider"
		entry.ErrorSource = "gateway"
		entry.IsBusinessLimited = false
	} else if streamErr.UpstreamStatus > 0 || len(streamErr.UpstreamErrors) > 0 {
		entry.ErrorPhase = "upstream"
		entry.ErrorOwner = "provider"
		entry.ErrorSource = "upstream_http"
		entry.IsBusinessLimited = false
	}
}

func shouldSkipFinalOpsFailure(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if v, ok := c.Get(service.OpsSkipPassthroughKey); ok {
		if skip, _ := v.(bool); skip {
			return true
		}
	}
	if v, ok := c.Get(service.OpsUpstreamErrorsKey); ok {
		if events, ok := v.([]*service.OpsUpstreamErrorEvent); ok {
			for i := len(events) - 1; i >= 0; i-- {
				if events[i] != nil {
					return events[i].SkipMonitoring
				}
			}
		}
	}
	return false
}

// isCountTokensRequest checks if the request is a count_tokens request
func isCountTokensRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	return isTokenCountRequestPath(c.Request.URL.Path)
}

func isTokenCountRequestPath(path string) bool {
	return strings.Contains(path, "/count_tokens") || strings.Contains(path, "/responses/input_tokens")
}

func applyOpsLatencyFieldsFromContext(c *gin.Context, entry *service.OpsInsertErrorLogInput) {
	if c == nil || entry == nil {
		return
	}
	entry.AuthLatencyMs = getContextLatencyMs(c, service.OpsAuthLatencyMsKey)
	entry.RoutingLatencyMs = getContextLatencyMs(c, service.OpsRoutingLatencyMsKey)
	entry.UpstreamLatencyMs = getContextLatencyMs(c, service.OpsUpstreamLatencyMsKey)
	entry.ResponseLatencyMs = getContextLatencyMs(c, service.OpsResponseLatencyMsKey)
	entry.TimeToFirstTokenMs = getContextLatencyMs(c, service.OpsTimeToFirstTokenMsKey)
	if entry.UpstreamLatencyMs == nil && c.Request != nil {
		if collector := requesttiming.From(c.Request.Context()); collector != nil {
			if ms, ok := collector.LastAttemptUpstreamLatencyMs(); ok && ms >= 0 {
				entry.UpstreamLatencyMs = &ms
			}
		}
	}
}

var opsUpstreamRequestIDHeaderPriority = []string{
	"x-client-request-id",
	"x-oneapi-request-id",
	"xai-request-id",
	"x-goog-request-id",
	"anthropic-request-id",
	"x-amzn-requestid",
	"x-openai-request-id",
	"apim-request-id",
	"x-ms-request-id",
	"x-dashscope-request-id",
	"x-ds-trace-id",
	"msh-request-id",
	"x-tt-logid",
	"x-log-id",
	"request-id",
	"x-request-id",
	"cf-ray",
	"x-trace-id",
	"trace-id",
	"x-correlation-id",
	"x-b3-traceid",
}

func applyOpsTelemetryFields(c *gin.Context, entry *service.OpsInsertErrorLogInput, parsedCode string, body []byte) {
	if entry == nil {
		return
	}
	if entry.DurationMs == nil {
		entry.DurationMs = opsRequestDurationMs(c)
	}
	if strings.TrimSpace(entry.UpstreamRequestID) == "" {
		preferredHeader := ""
		if c != nil {
			if raw, ok := c.Get(opsUpstreamRequestIDHeaderKey); ok {
				if h, ok := raw.(string); ok {
					preferredHeader = strings.TrimSpace(h)
				}
			}
		}
		entry.UpstreamRequestID = extractOpsUpstreamRequestIDWithPreferred(preferredHeader, entry.UpstreamResponseHeaders, entry.UpstreamRequestHeaders, entry.UpstreamErrors)
	} else {
		entry.UpstreamRequestID = truncateString(service.NormalizeSingleUpstreamRequestID(entry.UpstreamRequestID), 128)
	}
	if strings.TrimSpace(entry.ProviderErrorCode) == "" {
		entry.ProviderErrorCode = extractOpsProviderErrorCode(parsedCode, entry.UpstreamErrorDetail, entry.UpstreamErrors, body)
	}
	if strings.TrimSpace(entry.NetworkErrorType) == "" {
		entry.NetworkErrorType = classifyOpsNetworkErrorType(c, entry)
	}
}

func opsRequestDurationMs(c *gin.Context) *int {
	if c == nil {
		return nil
	}
	if v, ok := c.Get(opsRequestStartKey); ok {
		if start, ok := v.(time.Time); ok && !start.IsZero() {
			ms := int(time.Since(start).Milliseconds())
			if ms < 0 {
				ms = 0
			}
			return &ms
		}
	}
	if c.Request != nil {
		if collector := requesttiming.From(c.Request.Context()); collector != nil {
			ms := int(collector.ElapsedMs())
			if ms < 0 {
				ms = 0
			}
			return &ms
		}
	}
	return nil
}

func lookupOpsHeaderCaseInsensitive(headers service.OpsHeaderSnapshot, name string) string {
	if len(headers) == 0 {
		return ""
	}
	if v := strings.TrimSpace(headers[name]); v != "" {
		return v
	}
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func extractOpsUpstreamRequestID(respHeaders, reqHeaders service.OpsHeaderSnapshot, events []*service.OpsUpstreamErrorEvent) string {
	return extractOpsUpstreamRequestIDWithPreferred("", respHeaders, reqHeaders, events)
}

func extractOpsUpstreamRequestIDWithPreferred(preferredHeader string, respHeaders, reqHeaders service.OpsHeaderSnapshot, events []*service.OpsUpstreamErrorEvent) string {
	if preferredHeader = strings.TrimSpace(preferredHeader); preferredHeader != "" {
		if v := service.NormalizeSingleUpstreamRequestID(lookupOpsHeaderCaseInsensitive(respHeaders, preferredHeader)); v != "" {
			return truncateString(v, 128)
		}
	}
	for _, key := range opsUpstreamRequestIDHeaderPriority {
		if v := service.NormalizeSingleUpstreamRequestID(lookupOpsHeaderCaseInsensitive(respHeaders, key)); v != "" {
			return truncateString(v, 128)
		}
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i] != nil {
			if v := service.NormalizeSingleUpstreamRequestID(events[i].UpstreamRequestID); v != "" {
				return truncateString(v, 128)
			}
		}
	}
	if v := service.NormalizeSingleUpstreamRequestID(lookupOpsHeaderCaseInsensitive(reqHeaders, "x-request-id")); v != "" {
		return truncateString(v, 128)
	}
	return ""
}

func extractProviderErrorCodeFromJSON(raw []byte) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	// Handle SSE error payloads by checking the last data: line containing JSON.
	if raw[0] != '{' {
		lines := bytes.Split(raw, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			line := bytes.TrimSpace(lines[i])
			if bytes.HasPrefix(line, []byte("data:")) {
				payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
				if len(payload) > 0 && payload[0] == '{' {
					if code := extractProviderErrorCodeFromJSON(payload); code != "" {
						return code
					}
				}
			}
		}
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	stringVal := func(m map[string]any, key string) string {
		if m == nil {
			return ""
		}
		switch v := m[key].(type) {
		case string:
			return strings.TrimSpace(v)
		case float64:
			if v != 0 {
				return strconv.FormatInt(int64(v), 10)
			}
		}
		return ""
	}
	pickFromErrorObj := func(errObj map[string]any) string {
		if code := stringVal(errObj, "code"); code != "" {
			return code
		}
		if typ := stringVal(errObj, "type"); typ != "" {
			return typ
		}
		if status := stringVal(errObj, "status"); status != "" {
			return status
		}
		return ""
	}
	if errObj, ok := obj["error"].(map[string]any); ok {
		if code := pickFromErrorObj(errObj); code != "" {
			return truncateString(code, 64)
		}
	}
	if respObj, ok := obj["response"].(map[string]any); ok {
		if errObj, ok := respObj["error"].(map[string]any); ok {
			if code := pickFromErrorObj(errObj); code != "" {
				return truncateString(code, 64)
			}
		}
	}
	if code := stringVal(obj, "code"); code != "" {
		return truncateString(code, 64)
	}
	if typ := stringVal(obj, "type"); typ != "" && typ != "error" {
		return truncateString(typ, 64)
	}
	return ""
}

func extractOpsProviderErrorCode(parsedCode string, upstreamDetail *string, events []*service.OpsUpstreamErrorEvent, body []byte) string {
	if upstreamDetail != nil {
		if code := extractProviderErrorCodeFromJSON([]byte(*upstreamDetail)); code != "" {
			return code
		}
	}
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		if ev == nil {
			continue
		}
		if code := extractProviderErrorCodeFromJSON([]byte(ev.UpstreamResponseBody)); code != "" {
			return code
		}
		if code := extractProviderErrorCodeFromJSON([]byte(ev.Detail)); code != "" {
			return code
		}
	}
	if code := extractProviderErrorCodeFromJSON(body); code != "" {
		return code
	}
	if c := strings.TrimSpace(parsedCode); c != "" {
		return truncateString(c, 64)
	}
	return ""
}

func classifyOpsNetworkErrorType(c *gin.Context, entry *service.OpsInsertErrorLogInput) string {
	if entry == nil {
		return ""
	}
	transportErr := ""
	if c != nil && c.Request != nil {
		if collector := requesttiming.From(c.Request.Context()); collector != nil {
			transportErr = strings.TrimSpace(collector.CurrentTransportError())
		}
	}
	var parts []string
	if entry.ErrorType != "" {
		parts = append(parts, entry.ErrorType)
	}
	if entry.ErrorMessage != "" {
		parts = append(parts, entry.ErrorMessage)
	}
	if entry.UpstreamErrorMessage != nil && *entry.UpstreamErrorMessage != "" {
		parts = append(parts, *entry.UpstreamErrorMessage)
	}
	if entry.UpstreamErrorDetail != nil && *entry.UpstreamErrorDetail != "" {
		parts = append(parts, *entry.UpstreamErrorDetail)
	}
	hasRequestErrorEvent := false
	for i := len(entry.UpstreamErrors) - 1; i >= 0; i-- {
		ev := entry.UpstreamErrors[i]
		if ev == nil {
			continue
		}
		if ev.Kind == "request_error" || ev.Kind == "transport_error" || ev.UpstreamStatusCode == 0 {
			hasRequestErrorEvent = true
		}
		if ev.Message != "" {
			parts = append(parts, ev.Message)
		}
		if ev.Reason != "" {
			parts = append(parts, ev.Reason)
		}
		break
	}
	lowerPhase := strings.ToLower(strings.TrimSpace(entry.ErrorPhase))
	lowerType := strings.ToLower(strings.TrimSpace(entry.ErrorType))
	hasUpstreamHTTPStatus := entry.UpstreamStatusCode != nil && *entry.UpstreamStatusCode >= 400
	// Pure HTTP 4xx/5xx from upstream without any transport error should leave network_error_type empty,
	// except when the gateway itself timed out (504) or experienced mid-stream transport failure.
	isNetworkCandidate := lowerPhase == "network" ||
		transportErr != "" ||
		hasRequestErrorEvent ||
		!hasUpstreamHTTPStatus && (entry.StatusCode == http.StatusBadGateway || entry.StatusCode == http.StatusGatewayTimeout || entry.StatusCode == 499) ||
		strings.Contains(lowerType, "timeout") ||
		strings.Contains(lowerType, "network") ||
		strings.Contains(lowerType, "transport") ||
		strings.Contains(lowerType, "cancel") ||
		strings.Contains(lowerType, "eof") ||
		strings.Contains(lowerType, "reset") ||
		strings.Contains(lowerType, "http2")
	if !isNetworkCandidate {
		return ""
	}
	combined := strings.ToLower(strings.Join(parts, " | "))
	switch {
	case strings.Contains(combined, "no such host") || strings.Contains(combined, "lookup ") || strings.Contains(combined, "server misbehaving") || strings.Contains(combined, "dns"):
		return "dns_error"
	case strings.Contains(combined, "connection refused"):
		return "connection_refused"
	case strings.Contains(combined, "connection reset") || strings.Contains(combined, "reset by peer") || strings.Contains(combined, "rst_stream") || strings.Contains(combined, "http2_stream_error") || strings.Contains(combined, "stream error:"):
		return "connection_reset"
	case strings.Contains(combined, "broken pipe"):
		return "broken_pipe"
	case strings.Contains(combined, "tls:") || strings.Contains(combined, "x509:") || strings.Contains(combined, "handshake timeout") || strings.Contains(combined, "certificate") || strings.Contains(combined, "remote error: tls"):
		return "tls_error"
	case strings.Contains(combined, "proxyconnect") || strings.Contains(combined, "socks") || strings.Contains(combined, "proxy error") || strings.Contains(combined, "407 proxy"):
		return "proxy_error"
	case strings.Contains(combined, "unexpected eof") || strings.Contains(combined, " eof") || strings.HasSuffix(combined, "eof") || strings.Contains(combined, "stream_truncated"):
		return "eof"
	case strings.Contains(combined, "deadline exceeded") || strings.Contains(combined, "i/o timeout") || strings.Contains(combined, "timed out") || strings.Contains(combined, "timeout"):
		return "timeout"
	case strings.Contains(combined, "context canceled") || strings.Contains(combined, "client disconnected") || strings.Contains(combined, "canceled"):
		return "context_canceled"
	}
	if transportErr != "" {
		if transportErr == "canceled" {
			return "context_canceled"
		}
		return truncateString(transportErr, 50)
	}
	if lowerPhase == "network" || hasRequestErrorEvent {
		return "transport_error"
	}
	return ""
}

// applyOpsUpstreamFieldsFromContext captures attempt-level upstream context.
// A final account_auth event owns the top-level status and forces it to zero;
// prior inference statuses remain available in UpstreamErrors.
func applyOpsUpstreamFieldsFromContext(c *gin.Context, entry *service.OpsInsertErrorLogInput) {
	if c == nil || entry == nil {
		return
	}
	if v, ok := c.Get(service.OpsUpstreamStatusCodeKey); ok {
		switch t := v.(type) {
		case int:
			if t > 0 {
				code := t
				entry.UpstreamStatusCode = &code
			}
		case int64:
			if t > 0 {
				code := int(t)
				entry.UpstreamStatusCode = &code
			}
		}
	}
	if v, ok := c.Get(service.OpsUpstreamErrorMessageKey); ok {
		if value, ok := v.(string); ok {
			if message := strings.TrimSpace(value); message != "" {
				entry.UpstreamErrorMessage = &message
			}
		}
	}
	if v, ok := c.Get(service.OpsUpstreamErrorDetailKey); ok {
		if value, ok := v.(string); ok {
			if detail := strings.TrimSpace(value); detail != "" {
				entry.UpstreamErrorDetail = &detail
			}
		}
	}
	if v, ok := c.Get(service.OpsUpstreamErrorsKey); ok {
		if events, ok := v.([]*service.OpsUpstreamErrorEvent); ok && len(events) > 0 {
			applyOpsUpstreamErrorEvents(entry, events)
		}
	}
}

func applyOpsUpstreamErrorEvents(entry *service.OpsInsertErrorLogInput, events []*service.OpsUpstreamErrorEvent) {
	entry.UpstreamErrors = events
	var last *service.OpsUpstreamErrorEvent
	for i := len(events) - 1; i >= 0; i-- {
		if events[i] != nil {
			last = events[i]
			break
		}
	}
	if last == nil {
		return
	}

	entry.UpstreamStatusCode = nil
	entry.UpstreamErrorMessage = nil
	entry.UpstreamErrorDetail = nil
	if last.Stage == string(service.GatewayFailureStageAccountAuth) {
		code := 0
		entry.UpstreamStatusCode = &code
	} else if last.UpstreamStatusCode > 0 {
		code := last.UpstreamStatusCode
		entry.UpstreamStatusCode = &code
	}
	if message := strings.TrimSpace(last.Message); message != "" {
		entry.UpstreamErrorMessage = &message
	}
	if detail := strings.TrimSpace(last.Detail); detail != "" {
		entry.UpstreamErrorDetail = &detail
	}
}

func suppressOpsUpstreamAttributionForLocalModelConfiguration(c *gin.Context, entry *service.OpsInsertErrorLogInput) {
	if entry == nil || !service.HasOpsClientBusinessLimited(c) || service.OpsClientBusinessLimitedReason(c) != service.OpsClientBusinessLimitedReasonLocalModelConfiguration {
		return
	}
	entry.AccountID = nil
	entry.UpstreamEndpoint = ""
	entry.UpstreamModel = ""
	entry.UpstreamStatusCode = nil
	entry.UpstreamErrorMessage = nil
	entry.UpstreamErrorDetail = nil
	entry.UpstreamErrors = nil
}

func getContextLatencyMs(c *gin.Context, key string) *int64 {
	if c == nil || strings.TrimSpace(key) == "" {
		return nil
	}
	v, ok := c.Get(key)
	if !ok {
		return nil
	}
	var ms int64
	switch t := v.(type) {
	case int:
		ms = int64(t)
	case int32:
		ms = int64(t)
	case int64:
		ms = t
	case float64:
		ms = int64(t)
	default:
		return nil
	}
	if ms < 0 {
		return nil
	}
	return &ms
}

type parsedOpsError struct {
	ErrorType     string
	Message       string
	Code          string
	StatusCode    int
	StreamFailure bool
}

func parseOpsErrorResponse(body []byte) parsedOpsError {
	if len(body) == 0 {
		return parsedOpsError{}
	}
	if parsed, ok := parseOpsSSEFailure(body); ok {
		return parsed
	}

	// Fast path: attempt to decode into a generic map.
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return parsedOpsError{Message: truncateString(string(body), 1024)}
	}

	// Claude/OpenAI-style gateway error: { type:"error", error:{ type, message } }
	if errObj, ok := m["error"].(map[string]any); ok {
		t, _ := errObj["type"].(string)
		msg, _ := errObj["message"].(string)
		if t == "" {
			t = "api_error"
		}
		code := opsJSONScalarString(errObj["code"])
		return parsedOpsError{ErrorType: t, Message: msg, Code: code}
	}
	if errMessage, ok := m["error"].(string); ok && strings.TrimSpace(errMessage) != "" {
		t, _ := m["type"].(string)
		if t == "" || t == "error" {
			t = "api_error"
		}
		return parsedOpsError{ErrorType: t, Message: strings.TrimSpace(errMessage), Code: opsJSONScalarString(m["code"])}
	}

	// APIKeyAuth-style: { code:"INSUFFICIENT_BALANCE", message:"..." }
	code := opsJSONScalarString(m["code"])
	msg, _ := m["message"].(string)
	if code != "" || msg != "" {
		t, _ := m["type"].(string)
		if t == "" || t == "error" {
			t = "api_error"
		}
		return parsedOpsError{ErrorType: t, Message: msg, Code: code}
	}

	return parsedOpsError{Message: truncateString(string(body), 1024)}
}

func opsJSONScalarString(value any) string {
	switch value := value.(type) {
	case string:
		return strings.TrimSpace(value)
	case float64:
		return strconvItoa(int(value))
	case json.Number:
		return strings.TrimSpace(value.String())
	case int:
		return strconvItoa(value)
	case int64:
		return strconv.FormatInt(value, 10)
	default:
		return ""
	}
}

func opsJSONInt(value any) int {
	switch value := value.(type) {
	case float64:
		return int(value)
	case json.Number:
		parsed, _ := strconv.Atoi(value.String())
		return parsed
	case string:
		parsed, _ := strconv.Atoi(strings.TrimSpace(value))
		return parsed
	case int:
		return value
	case int64:
		return int(value)
	default:
		return 0
	}
}

func parseOpsSSEFailure(body []byte) (parsedOpsError, bool) {
	normalized := strings.ReplaceAll(string(body), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	var errorCandidate *parsedOpsError
	for _, frame := range strings.Split(normalized, "\n\n") {
		frame = strings.TrimSpace(frame)
		if frame == "" {
			continue
		}
		eventTypeBytes, payloadBytes := parseOpsSSEFrameEnvelope([]byte(frame))
		eventType := string(eventTypeBytes)
		if eventType != "response.failed" && eventType != "error" && len(payloadBytes) == 0 {
			continue
		}

		payload := string(payloadBytes)
		var event map[string]any
		if err := json.Unmarshal(payloadBytes, &event); err == nil {
			if eventType == "" {
				eventType, _ = event["type"].(string)
			}
		}
		if eventType != "response.failed" && eventType != "error" {
			continue
		}

		parsed := parsedOpsError{ErrorType: "upstream_error", StreamFailure: true}
		if eventType == "error" {
			parsed.ErrorType = "api_error"
		}
		errObj := opsSSEErrorObject(event)
		if errObj == nil && event != nil && (event["message"] != nil || event["code"] != nil) {
			errObj = event
		}
		if errObj != nil {
			parsed.ErrorType, _ = errObj["type"].(string)
			if parsed.ErrorType == "error" || parsed.ErrorType == "response.failed" {
				parsed.ErrorType = ""
			}
			parsed.Message, _ = errObj["message"].(string)
			switch code := errObj["code"].(type) {
			case string:
				parsed.Code = strings.TrimSpace(code)
			case float64:
				parsed.Code = strconvItoa(int(code))
			}
			parsed.StatusCode = opsJSONInt(errObj["status_code"])
			if parsed.StatusCode == 0 {
				parsed.StatusCode = opsJSONInt(errObj["status"])
			}
			if parsed.StatusCode == 0 {
				parsed.StatusCode = opsJSONInt(event["status_code"])
			}
			if parsed.StatusCode == 0 {
				parsed.StatusCode = opsJSONInt(event["status"])
			}
			if parsed.ErrorType == "" {
				parsed.ErrorType = inferResponsesFailedOpsErrorType(parsed.Code)
			}
			if parsed.ErrorType == "" {
				if eventType == "error" {
					parsed.ErrorType = "api_error"
				} else {
					parsed.ErrorType = "upstream_error"
				}
			}
		}
		if strings.TrimSpace(parsed.Message) == "" && payload != "" {
			trimmedPayload := strings.TrimSpace(payload)
			if strings.HasPrefix(trimmedPayload, "{") || strings.HasPrefix(trimmedPayload, "[") {
				parsed.Message = "upstream stream failed"
			} else {
				parsed.Message = truncateString(trimmedPayload, 1024)
			}
		}
		if eventType == "response.failed" {
			return parsed, true
		}
		candidate := parsed
		errorCandidate = &candidate
	}
	if errorCandidate != nil {
		return *errorCandidate, true
	}
	return parsedOpsError{}, false
}

func opsSSEErrorObject(event map[string]any) map[string]any {
	if event == nil {
		return nil
	}
	if errObj, ok := event["error"].(map[string]any); ok {
		return errObj
	}
	if response, ok := event["response"].(map[string]any); ok {
		if errObj, ok := response["error"].(map[string]any); ok {
			return errObj
		}
	}
	// Some providers flatten error fields onto the terminal event itself:
	// {"type":"error","code":"service_unavailable","message":"..."}.
	if eventType, _ := event["type"].(string); eventType == "error" {
		return event
	}
	return nil
}

func sanitizeOpsSSEDataForPersistence(body []byte) string {
	if len(body) == 0 || !bytes.Contains(body, []byte("data")) {
		return string(body)
	}
	normalized := bytes.ReplaceAll(body, []byte("\r\n"), []byte{'\n'})
	normalized = bytes.ReplaceAll(normalized, []byte{'\r'}, []byte{'\n'})
	frames := bytes.Split(normalized, []byte("\n\n"))
	var out bytes.Buffer
	out.Grow(len(body))
	for frameIndex, frame := range frames {
		if frameIndex > 0 {
			_, _ = out.WriteString("\n\n")
		}
		_, payload := parseOpsSSEFrameEnvelope(frame)
		trimmedPayload := bytes.TrimSpace(payload)
		replacement := ""
		if json.Valid(trimmedPayload) {
			replacement, _ = service.SanitizeOpsErrorBodyForQueue(string(trimmedPayload))
		} else if len(trimmedPayload) > 0 && (trimmedPayload[0] == '{' || trimmedPayload[0] == '[') {
			// Captured terminal frames can be truncated at the queue bound. Never
			// persist a JSON-looking fragment that could contain an unredacted key.
			replacement = `{"payload_truncated":true}`
		}
		if replacement == "" {
			_, _ = out.Write(frame)
			continue
		}
		wroteData := false
		emittedLine := false
		for _, line := range bytes.Split(frame, []byte{'\n'}) {
			field, _, found := bytes.Cut(line, []byte{':'})
			if found && bytes.Equal(bytes.TrimSpace(field), []byte("data")) {
				if wroteData {
					continue
				}
				line = append([]byte("data: "), replacement...)
				wroteData = true
			}
			if emittedLine {
				_ = out.WriteByte('\n')
			}
			_, _ = out.Write(line)
			emittedLine = true
		}
	}
	return out.String()
}

func inferResponsesFailedOpsErrorType(code string) string {
	switch strings.TrimSpace(code) {
	case "rate_limit_exceeded":
		return "rate_limit_error"
	case "permission_denied", "permission_error", "insufficient_permissions", "cyber_policy", "content_policy":
		return "permission_error"
	case "invalid_request", "context_length_exceeded",
		"codex_unsupported_capability", "subscription_sharing_unsupported_capability",
		"audio_input_not_supported", "audio_not_supported", "unsupported_audio_input",
		"video_read_not_supported":
		return "invalid_request_error"
	case "server_is_overloaded":
		return "overloaded_error"
	case "service_unavailable", "service_unavailable_error", "server_error":
		return "service_unavailable_error"
	case "authentication_failed":
		return "authentication_error"
	default:
		return ""
	}
}

func inferStreamFailureStatus(c *gin.Context, parsed parsedOpsError) int {
	if parsed.StatusCode >= 400 && parsed.StatusCode <= 599 {
		return parsed.StatusCode
	}
	// Synthetic SSE errors can carry only a protocol code (e.g. upstream_error),
	// which cannot distinguish 500/502/503/504/529. Preserve the status already
	// confirmed by the emitter, but only for the matching terminal error. Never
	// infer the final result from a prior account attempt or WebSocket turn.
	if marked, ok := service.GetOpsStreamError(c); ok && marked.Turn == 0 && !marked.NonStream &&
		marked.IntendedStatus >= 400 && marked.IntendedStatus <= 599 &&
		strings.TrimSpace(marked.Message) != "" && (strings.TrimSpace(marked.Message) == strings.TrimSpace(parsed.Message) ||
		service.ClientUpstreamErrorMessage(strings.TrimSpace(marked.Message)) == strings.TrimSpace(parsed.Message)) {
		code := strings.TrimSpace(parsed.Code)
		expectedType := inferResponsesFailedOpsErrorType(code)
		if expectedType == "" {
			expectedType = "upstream_error"
		}
		matchingResponses := inboundIsResponses(c) && code == mapResponsesErrorCode(marked.ErrType, marked.Code) &&
			strings.TrimSpace(parsed.ErrorType) == expectedType
		matchingSSE := strings.TrimSpace(parsed.ErrorType) == marked.ErrType && code == marked.Code
		if matchingResponses || matchingSSE {
			return marked.IntendedStatus
		}
	}
	switch strings.TrimSpace(parsed.Code) {
	case "rate_limit_exceeded":
		return http.StatusTooManyRequests
	case "permission_denied", "permission_error", "insufficient_permissions", "cyber_policy", "content_policy":
		return http.StatusForbidden
	case "invalid_request", "context_length_exceeded",
		"codex_unsupported_capability", "subscription_sharing_unsupported_capability",
		"audio_input_not_supported", "audio_not_supported", "unsupported_audio_input",
		"video_read_not_supported":
		return http.StatusBadRequest
	case "server_is_overloaded":
		return http.StatusServiceUnavailable
	case "service_unavailable", "service_unavailable_error", "server_error":
		return http.StatusServiceUnavailable
	case "authentication_failed":
		return http.StatusUnauthorized
	}

	switch strings.TrimSpace(parsed.ErrorType) {
	case "rate_limit_error":
		return http.StatusTooManyRequests
	case "permission_error", "forbidden_error":
		return http.StatusForbidden
	case "authentication_error":
		return http.StatusUnauthorized
	case "invalid_request_error":
		return http.StatusBadRequest
	case "overloaded_error", "service_unavailable_error":
		return http.StatusServiceUnavailable
	}

	return http.StatusBadGateway
}

// getOpsAPIKey 返回用于 Ops 错误日志的 API Key：优先取已鉴权写入的正式 key；
// 鉴权早退（分组停用/删除、Key 停用/过期/额度、用户停用、IP 限制等）时，
// 正式 key 尚未写入，回退到 middleware 写入的 ops fallback key
// （含 User/Group/Platform），从而让日志能展示 用户/分组/平台。
func getOpsAPIKey(c *gin.Context) *service.APIKey {
	if apiKey, ok := middleware2.GetAPIKeyFromContext(c); ok && apiKey != nil {
		return apiKey
	}
	if apiKey, ok := middleware2.GetOpsFallbackAPIKey(c); ok && apiKey != nil {
		return apiKey
	}
	return nil
}

func resolveOpsPlatform(ctx context.Context, apiKey *service.APIKey, fallback string) string {
	if platform, ok := service.ResolvedTargetPlatformFromContext(ctx); ok {
		return platform
	}
	if apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform != "" {
		return apiKey.Group.Platform
	}
	return fallback
}

func guessPlatformFromPath(path string) string {
	p := strings.ToLower(path)
	switch {
	case strings.HasPrefix(p, "/antigravity/"):
		return service.PlatformAntigravity
	case strings.HasPrefix(p, "/v1beta/"):
		return service.PlatformGemini
	case strings.Contains(p, "/responses"), strings.Contains(p, "/images/"):
		return service.PlatformOpenAI
	default:
		return ""
	}
}

// isKnownOpsErrorType returns true if t is a recognized error type used by the
// ops classification pipeline.  Upstream proxies sometimes return garbage values
// (e.g. the Go-serialized literal "<nil>") which would pollute phase/severity
// classification if accepted blindly.
func isKnownOpsErrorType(t string) bool {
	switch t {
	case "invalid_request_error",
		"authentication_error",
		"permission_error",
		"model_not_found",
		"service_unavailable",
		"rate_limit_error",
		"billing_error",
		"subscription_error",
		"upstream_error",
		"overloaded_error",
		"service_unavailable_error",
		"api_error",
		"video_task_unavailable",
		"video_task_lookup_unavailable",
		"not_found_error",
		"forbidden_error":
		return true
	}
	return false
}

func normalizeOpsErrorType(errType string, code string) string {
	if errType != "" && isKnownOpsErrorType(errType) {
		return errType
	}
	switch strings.TrimSpace(code) {
	case opsCodeInsufficientBalance, opsCodeSpendLimitReached, opsCodeUsageLimitReached:
		return "billing_error"
	case opsCodeUsageLimitExceeded, opsCodeSubscriptionNotFound, opsCodeSubscriptionInvalid:
		return "subscription_error"
	default:
		if strings.TrimSpace(errType) == opsCodeUsageLimitReached {
			return "billing_error"
		}
		return "api_error"
	}
}

func classifyOpsPhase(errType, message, code string) string {
	msg := strings.ToLower(message)
	// Standardized phases: request|auth|account_auth|routing|upstream|network|internal
	// Map billing/concurrency/response => request; scheduling => routing.
	if isOpsClientAuthError(code, msg) {
		return "auth"
	}
	if isOpsLocalBusinessLimitError(code, msg) {
		return "request"
	}

	switch errType {
	case "authentication_error":
		return "auth"
	case "video_task_unavailable":
		return "routing"
	case "video_task_lookup_unavailable":
		return "internal"
	case "billing_error", "subscription_error":
		return "request"
	case "rate_limit_error":
		if strings.Contains(msg, "concurrency") || strings.Contains(msg, "pending") || strings.Contains(msg, "queue") {
			return "request"
		}
		return "upstream"
	case "invalid_request_error", "permission_error", "forbidden_error", "not_found_error", "model_not_found":
		return "request"
	case "upstream_error", "overloaded_error":
		return "upstream"
	case "api_error":
		if isOpsNoAvailableAccountMessage(msg) {
			return "routing"
		}
		return "internal"
	default:
		return "internal"
	}
}

func classifyOpsSeverity(errType string, status int) string {
	switch errType {
	case "invalid_request_error", "authentication_error", "permission_error", "forbidden_error", "not_found_error", "model_not_found", "billing_error", "subscription_error":
		return "P3"
	}
	if status >= 500 {
		return "P1"
	}
	if status == 429 {
		return "P1"
	}
	if status >= 400 {
		return "P2"
	}
	return "P3"
}

func classifyOpsErrorLog(c *gin.Context, errType, message, code string, status int) (phase string, isBusinessLimited bool, errorOwner string, errorSource string) {
	phase = classifyOpsPhase(errType, message, code)
	routingCapacityLimited := isOpsRoutingCapacityLimited(c)
	clientBusinessLimited := service.HasOpsClientBusinessLimited(c)
	localModelConfiguration := clientBusinessLimited && service.OpsClientBusinessLimitedReason(c) == service.OpsClientBusinessLimitedReasonLocalModelConfiguration
	// 分组模型白名单的入口拒绝发生在调度之前（本地面请求策略，业务限流原因与
	// 账号模型映射复用 local_model_configuration）：保持 classifyOpsPhase 的
	// 自然分类（not_found/invalid_request → request，owner=client），不落到
	// routing；上游归因仍由 suppressOpsUpstreamAttributionForLocalModelConfiguration 清空。
	ingressModelNotAllowed := false
	if reason, rejected := middleware2.GetIngressRejectReason(c); rejected && reason == middleware2.IngressRejectModelNotAllowed {
		ingressModelNotAllowed = true
	}
	requestScoped := service.IsOpsRequestScopedError(c)
	upstreamError := !requestScoped && hasOpsUpstreamErrorContext(c)
	accountAuthFailure := !requestScoped && hasOpsAccountAuthFailure(c)
	if localModelConfiguration && !ingressModelNotAllowed {
		phase = "routing"
	} else if accountAuthFailure && !routingCapacityLimited {
		phase = "account_auth"
	} else if upstreamError && !routingCapacityLimited {
		phase = "upstream"
	}
	if clientBusinessLimited && !upstreamError && !routingCapacityLimited && !localModelConfiguration {
		phase = "auth"
	}
	if routingCapacityLimited {
		phase = "routing"
	}
	msg := strings.ToLower(message)
	effectiveUpstreamError := upstreamError && !localModelConfiguration
	localClientAuthError := !effectiveUpstreamError && phase == "auth" && isOpsClientAuthError(code, msg)
	localBusinessLimited := !effectiveUpstreamError && classifyOpsIsBusinessLimited(errType, phase, code, status, message, localClientAuthError)
	isBusinessLimited = localModelConfiguration || routingCapacityLimited || (clientBusinessLimited && !effectiveUpstreamError) || localBusinessLimited
	errorOwner = classifyOpsErrorOwner(phase, message)
	errorSource = classifyOpsErrorSource(phase, message)
	return phase, isBusinessLimited, errorOwner, errorSource
}

func classifyOpsIsBusinessLimited(errType, phase, code string, status int, message string, localClientAuthError ...bool) bool {
	if len(localClientAuthError) > 0 && localClientAuthError[0] {
		return true
	}
	if isOpsLocalBusinessLimitError(code, strings.ToLower(message)) {
		return true
	}
	if phase == "billing" || phase == "concurrency" {
		// SLA/错误率排除“用户级业务限制”
		return true
	}
	// Avoid treating upstream rate limits as business-limited.
	if errType == "rate_limit_error" && strings.Contains(strings.ToLower(message), "upstream") {
		return false
	}
	_ = status
	return false
}

func isOpsClientAuthError(code string, msg string) bool {
	switch strings.TrimSpace(code) {
	case opsCodeInvalidAPIKey,
		opsCodeAPIKeyRequired,
		opsCodeAPIKeyExpired,
		opsCodeAPIKeyDisabled,
		opsCodeUserNotFound,
		opsCodeUserInactive,
		opsCodeGroupDeleted,
		opsCodeGroupDisabled:
		return true
	}
	return strings.Contains(msg, "invalid api key") ||
		strings.Contains(msg, "api key is required") ||
		strings.Contains(msg, "api key is disabled") ||
		strings.Contains(msg, "user associated with api key not found") ||
		strings.Contains(msg, "user account is not active") ||
		strings.Contains(msg, "api key 所属分组已删除") ||
		strings.Contains(msg, "api key 所属分组已停用") ||
		strings.Contains(msg, "api key is not assigned to any group")
}

func isOpsLocalBusinessLimitError(code string, msg string) bool {
	switch strings.TrimSpace(code) {
	case opsCodeInsufficientBalance,
		opsCodeUsageLimitExceeded,
		opsCodeSubscriptionNotFound,
		opsCodeSubscriptionInvalid,
		opsCodeAPIKeyQuotaExhausted,
		opsCodeSpendLimitReached,
		opsCodeUsageLimitReached,
		opsCodeAPIKeyQueryDeprecated:
		return true
	}
	return strings.Contains(msg, "api key in query parameter is deprecated") ||
		strings.Contains(msg, "query parameter api_key is deprecated") ||
		strings.Contains(msg, "no active subscription found for this group") ||
		strings.Contains(msg, "subscription is invalid or expired") ||
		strings.Contains(msg, opsErrInsufficientBalance) ||
		strings.Contains(msg, "insufficient account balance") ||
		strings.Contains(msg, "api key spend limit reached") ||
		strings.Contains(msg, "account balance exhausted") ||
		strings.Contains(msg, "api key group platform is not gemini") ||
		strings.Contains(msg, "api key 额度已用完") ||
		strings.Contains(msg, "api key 5小时限额已用完") ||
		strings.Contains(msg, "api key 日限额已用完") ||
		strings.Contains(msg, "api key 7天限额已用完") ||
		strings.Contains(msg, "daily usage limit exceeded") ||
		strings.Contains(msg, "weekly usage limit exceeded") ||
		strings.Contains(msg, "monthly usage limit exceeded") ||
		strings.Contains(msg, "usage quota exhausted for this platform") ||
		strings.Contains(msg, "requests-per-minute limit exceeded") ||
		strings.Contains(msg, "too many pending requests") ||
		strings.Contains(msg, "concurrency limit exceeded") ||
		strings.Contains(msg, "image generation concurrency limit exceeded") ||
		strings.Contains(msg, "this group is restricted to claude code clients") ||
		strings.Contains(msg, "this group does not allow /v1/messages dispatch") ||
		strings.Contains(msg, "image generation is not enabled for this group") ||
		(strings.Contains(msg, "reasoning effort") && strings.Contains(msg, "exceeds this group's limit")) ||
		strings.Contains(msg, "token counting is not supported for this platform") ||
		strings.Contains(msg, "images api is not supported for this platform") ||
		(strings.Contains(msg, "model ") && strings.Contains(msg, " not in whitelist")) ||
		(strings.Contains(msg, "beta feature ") && strings.Contains(msg, " is not allowed")) ||
		(strings.Contains(msg, "openai service_tier=") && strings.Contains(msg, " is not allowed for model")) ||
		strings.Contains(msg, "this account only allows codex official clients") ||
		strings.Contains(msg, "openai wsv1 is temporarily unsupported") ||
		strings.Contains(msg, "openai codex passthrough requires a non-empty instructions field")
}

func hasOpsUpstreamErrorContext(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if v, ok := c.Get(service.OpsUpstreamStatusCodeKey); ok {
		switch code := v.(type) {
		case int:
			if code > 0 {
				return true
			}
		case int64:
			if code > 0 {
				return true
			}
		}
	}
	if v, ok := c.Get(service.OpsUpstreamErrorsKey); ok {
		if events, ok := v.([]*service.OpsUpstreamErrorEvent); ok && len(events) > 0 {
			return true
		}
	}
	return false
}

func hasOpsAccountAuthFailure(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if v, ok := c.Get(service.OpsUpstreamErrorsKey); ok {
		if events, ok := v.([]*service.OpsUpstreamErrorEvent); ok {
			for i := len(events) - 1; i >= 0; i-- {
				if events[i] != nil {
					return events[i].Stage == string(service.GatewayFailureStageAccountAuth)
				}
			}
		}
	}
	return false
}

func isOpsNoAvailableAccountMessage(message string) bool {
	msg := strings.ToLower(message)
	return strings.Contains(msg, opsErrNoAvailableAccounts) ||
		strings.Contains(msg, "no available account") ||
		strings.Contains(msg, "no available gemini accounts") ||
		strings.Contains(msg, "no available openai accounts") ||
		strings.Contains(msg, "no available compatible accounts")
}

func classifyOpsErrorOwner(phase string, message string) string {
	// Standardized owners: client|provider|platform
	switch phase {
	case "upstream", "network":
		return "provider"
	case "account_auth":
		return "provider"
	case "request", "auth":
		return "client"
	case "routing", "internal":
		return "platform"
	default:
		if strings.Contains(strings.ToLower(message), "upstream") {
			return "provider"
		}
		return "platform"
	}
}

func classifyOpsErrorSource(phase string, message string) string {
	// Standardized sources: client_request|upstream_http|gateway
	switch phase {
	case "upstream":
		return "upstream_http"
	case "account_auth":
		return "gateway"
	case "network":
		return "gateway"
	case "request", "auth":
		return "client_request"
	case "routing", "internal":
		return "gateway"
	default:
		if strings.Contains(strings.ToLower(message), "upstream") {
			return "upstream_http"
		}
		return "gateway"
	}
}

func truncateString(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	// Ensure truncation does not split multi-byte characters.
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

func strconvItoa(v int) string {
	return strconv.Itoa(v)
}

// shouldSkipOpsErrorLog determines if an error should be skipped from logging based on settings.
// Returns true for errors that should be filtered according to OpsAdvancedSettings.
func shouldSkipOpsErrorLog(ctx context.Context, ops *service.OpsService, message, body, requestPath string, isUpstream bool) bool {
	if ops == nil {
		return false
	}

	// Get advanced settings to check filter configuration
	_ = ctx
	settings := ops.OpsAdvancedSettingsSnapshot()

	msgLower := strings.ToLower(message)
	bodyLower := strings.ToLower(body)

	// Check if count_tokens errors should be ignored
	if settings.IgnoreCountTokensErrors && isTokenCountRequestPath(requestPath) {
		return true
	}

	// Check if context canceled errors should be ignored (client disconnects)
	if settings.IgnoreContextCanceled {
		if strings.Contains(msgLower, opsErrContextCanceled) || strings.Contains(bodyLower, opsErrContextCanceled) {
			return true
		}
	}

	// Check if "no available accounts" errors should be ignored
	if settings.IgnoreNoAvailableAccounts {
		if strings.Contains(msgLower, opsErrNoAvailableAccounts) || strings.Contains(bodyLower, opsErrNoAvailableAccounts) {
			return true
		}
	}

	// Check if invalid/missing API key errors should be ignored (user misconfiguration).
	// Upstream/account_auth failures must never be swallowed here, because an
	// upstream provider returning "Invalid API key" indicates a broken upstream account.
	if settings.IgnoreInvalidApiKeyErrors && !isUpstream {
		if strings.Contains(bodyLower, opsErrInvalidAPIKey) || strings.Contains(bodyLower, opsErrAPIKeyRequired) ||
			strings.Contains(msgLower, "invalid api key") || strings.Contains(msgLower, "api key is required") {
			return true
		}
	}

	// Check if insufficient balance errors should be ignored
	if settings.IgnoreInsufficientBalanceErrors {
		if strings.Contains(bodyLower, opsErrInsufficientBalance) || strings.Contains(bodyLower, opsErrInsufficientAccountBalance) ||
			strings.Contains(bodyLower, opsErrInsufficientQuota) ||
			(!isUpstream && (strings.Contains(bodyLower, opsCodeSpendLimitReached) || strings.Contains(bodyLower, opsCodeUsageLimitReached))) ||
			strings.Contains(msgLower, opsErrInsufficientBalance) || strings.Contains(msgLower, opsErrInsufficientAccountBalance) ||
			(!isUpstream && (strings.Contains(msgLower, "api key spend limit reached") || strings.Contains(msgLower, "account balance exhausted"))) {
			return true
		}
	}

	return false
}

func shouldSkipHighChurnOpsError(errType string, status int, message string) bool {
	msg := strings.ToLower(strings.TrimSpace(message))
	if status == http.StatusTooManyRequests || errType == "rate_limit_error" {
		if strings.Contains(msg, "too many rate-limited requests from this key") {
			return true
		}
	}
	return false
}

func shouldSkipHighChurnOpsRecovered(entry *service.OpsInsertErrorLogInput) bool {
	if entry == nil {
		return false
	}
	if strings.Contains(strings.ToLower(entry.ErrorMessage), "timeout awaiting response headers") {
		return true
	}
	if entry.UpstreamErrorMessage != nil &&
		strings.Contains(strings.ToLower(*entry.UpstreamErrorMessage), "timeout awaiting response headers") {
		return true
	}
	return false
}

// shouldSkipOpsErrorLogForCyber：cyber_policy 命中的请求由 recordCyberPolicyIfMarked
// 统一落一条 status=403 的错误请求，故中间件跳过自身落库，避免双写。
func shouldSkipOpsErrorLogForCyber(c *gin.Context) bool {
	return service.GetOpsCyberPolicy(c) != nil
}
