package service

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/googleapi"
	"github.com/gin-gonic/gin"
)

var (
	// SSEKeepalivePayloadComment is the standard SSE comment heartbeat used by
	// OpenAI Responses and Chat Completions streams.
	SSEKeepalivePayloadComment = []byte(": keepalive\n\n")
	// SSEKeepalivePayloadAnthropicPing is the Anthropic Messages SSE ping event.
	SSEKeepalivePayloadAnthropicPing = []byte("event: ping\ndata: {\"type\":\"ping\"}\n\n")
	// SSEKeepalivePayloadGeminiEmpty is the SDK-compatible empty JSON SSE event
	// for Gemini native streaming endpoints (official Google SDKs reject SSE comments).
	SSEKeepalivePayloadGeminiEmpty = []byte(geminiNativeSSEKeepaliveFrame)
)

// StreamSSEKeepaliveProtocol identifies the downstream SSE protocol for
// pre-header keepalive policy and frame-format resolution.
type StreamSSEKeepaliveProtocol string

const (
	StreamSSEKeepaliveProtocolOpenAIResponses StreamSSEKeepaliveProtocol = "openai_responses"
	StreamSSEKeepaliveProtocolOpenAIChat      StreamSSEKeepaliveProtocol = "openai_chat"
	StreamSSEKeepaliveProtocolAnthropic       StreamSSEKeepaliveProtocol = "anthropic_messages"
	StreamSSEKeepaliveProtocolGeminiNative    StreamSSEKeepaliveProtocol = "gemini_native"
)

// StreamSSEKeepaliveOptions configures the unified pre-header SSE keepalive manager.
type StreamSSEKeepaliveOptions struct {
	// Interval is the steady-state heartbeat interval. Non-positive disables keepalive.
	Interval time.Duration
	// InitialDelay is the delay before the first pre-header heartbeat.
	// When <= 0, Interval is used.
	InitialDelay time.Duration
	// Payload is the protocol-compatible SSE frame bytes emitted on each tick.
	// When empty, SSEKeepalivePayloadComment is used.
	Payload []byte
	// GateUntilUpstream suppresses pre-header writes until ArmOpenAIStreamSSEKeepalive
	// is called after upstream 2xx headers arrive (preserving HTTP 4xx/5xx passthrough).
	GateUntilUpstream bool
}

// ResolveStreamSSEKeepaliveOptions maps gateway configuration and downstream SSE
// protocol to unified pre-header keepalive options while keeping "default" 100%
// backwards-compatible with existing protocol defaults.
func ResolveStreamSSEKeepaliveOptions(cfg *config.Config, protocol StreamSSEKeepaliveProtocol) StreamSSEKeepaliveOptions {
	if cfg == nil || cfg.Gateway.StreamKeepaliveInterval <= 0 {
		return StreamSSEKeepaliveOptions{}
	}
	interval := time.Duration(cfg.Gateway.StreamKeepaliveInterval) * time.Second
	initialDelay := interval
	if cfg.Gateway.StreamPreHeaderKeepaliveDelay > 0 {
		initialDelay = time.Duration(cfg.Gateway.StreamPreHeaderKeepaliveDelay) * time.Second
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.Gateway.StreamPreHeaderKeepaliveMode))
	if mode == "" {
		mode = config.StreamPreHeaderKeepaliveModeDefault
	}

	opts := StreamSSEKeepaliveOptions{
		Interval:     interval,
		InitialDelay: initialDelay,
		Payload:      SSEKeepalivePayloadComment,
	}
	switch protocol {
	case StreamSSEKeepaliveProtocolAnthropic:
		opts.Payload = SSEKeepalivePayloadAnthropicPing
		opts.GateUntilUpstream = mode != config.StreamPreHeaderKeepaliveModeEnabled
	case StreamSSEKeepaliveProtocolGeminiNative:
		opts.Payload = SSEKeepalivePayloadGeminiEmpty
		opts.GateUntilUpstream = mode != config.StreamPreHeaderKeepaliveModeEnabled
	case StreamSSEKeepaliveProtocolOpenAIResponses, StreamSSEKeepaliveProtocolOpenAIChat:
		opts.Payload = SSEKeepalivePayloadComment
		opts.GateUntilUpstream = mode == config.StreamPreHeaderKeepaliveModeDisabled
	default:
		opts.Payload = SSEKeepalivePayloadComment
		opts.GateUntilUpstream = mode == config.StreamPreHeaderKeepaliveModeDisabled
	}
	return opts
}

// openAICompactSSEKeepaliveKey 存放 body-signal compact 请求的下游 SSE 心跳器。
const openAICompactSSEKeepaliveKey = "openai_compact_sse_keepalive"

// openAICompactSSEKeepaliveAccountingKey 存放同一请求内所有心跳器共享的累计
// 注释字节数。/v1/responses 透传路径每次尝试进入流式循环都会新建心跳器并覆盖
// openAICompactSSEKeepaliveKey，而旧实例写出的注释仍留在底层 writer 的 Size
// 里；若只扣除当前实例的字节，failover 后的下一次尝试会把上一次尝试的心跳
// 误判为语义输出，从而放弃换号。
const openAICompactSSEKeepaliveAccountingKey = "openai_compact_sse_keepalive_accounting"

// openAICompactSSEKeepaliveAccounting 是请求级心跳字节计数，跨心跳器实例共享。
type openAICompactSSEKeepaliveAccounting struct {
	bytes atomic.Int64
}

func (a *openAICompactSSEKeepaliveAccounting) add(n int) {
	if a != nil && n > 0 {
		a.bytes.Add(int64(n))
	}
}

func (a *openAICompactSSEKeepaliveAccounting) load() int {
	if a == nil {
		return 0
	}
	return int(a.bytes.Load())
}

// openAICompactSSEKeepalive 在 compact 上游 unary 等待期间向下游写 SSE 注释行
// 心跳。上游 /responses/compact 在模型处理期间不发送任何字节（大上下文可长达
// 数分钟），下游若经过反向代理（Nginx/Cloudflare Tunnel 等），零字节静默会触发
// 代理的空闲/读超时并掐断连接，Codex 只会盲目重连并重复消耗上游 compact
// 配额（#3887）。SSE 注释行在 eventsource 解析层被直接忽略，不会进入客户端
// 事件流。
//
// 首拍延迟一个 interval：绝大多数硬错误（鉴权/参数/限流）在此之前返回，仍走
// 原 JSON+状态码链路（Codex 按 HTTP 状态码重试）；首拍之后状态码固化为 200，
// 后续错误由写回方降级为 response.failed 流内终止事件。
type openAICompactSSEKeepalive struct {
	mu            sync.Mutex
	stoppedAtomic atomic.Bool
	writer        gin.ResponseWriter
	started       bool
	stopped       bool
	// upstreamReady 表示上游已经返回 200 + text/event-stream。只有此时才允许
	// 向下游写心跳：在拿到上游响应头之前就写 200，会把「上游 400」永久固化成
	// 200，下游只能看到「流正常结束」，这是与官方语义不符的。
	upstreamReady bool
	// gateUntilUpstream 为真时，心跳必须等上游返回 200 + SSE 之后才允许写下游。
	// 仅用于 Anthropic/Gemini 门控路径或 disabled 策略；compact 路径仍需「先提交 200」的旧行为。
	gateUntilUpstream bool
	// payload 是每次心跳写出的协议兼容 SSE 帧字节（默认 SSE 注释，Anthropic 为 ping 事件，Gemini 原生为 data: {}\n\n）。
	payload []byte
	// accounting 是本请求所有心跳器已写出的注释字节累计（跨重试/嵌套实例
	// 共享）。心跳不构成语义响应，handler 的"Forward 期间是否已写响应"判定
	// （failover 放弃换号的依据）必须扣除这部分字节，见
	// OpenAICompactKeepaliveAdjustedWrittenSize。
	accounting *openAICompactSSEKeepaliveAccounting
	stop       chan struct{}
}

// StartOpenAICompactSSEKeepalive 为已标记 body-signal 客户端流式的 compact
// 请求启动下游心跳，返回幂等的停止函数。interval<=0 或请求未标记时为 no-op。
//
// 同时把 c.Writer 替换为 openAICompactKeepaliveWriter：请求 goroutine 的任何
// 响应构造都会先在心跳互斥锁下停拍，未被显式拦截的写回路径（如 Forward
// 内部的本地拒绝）也不会与心跳 goroutine 产生数据竞争或字节交错。
func StartOpenAICompactSSEKeepalive(c *gin.Context, interval time.Duration) func() {
	enabled := c != nil && openAICompactClientWantsStream(c)
	return startOpenAISSEKeepalive(c, interval, enabled)
}

// StartOpenAIStreamSSEKeepalive starts the same guarded SSE heartbeat for a
// normal streaming Responses request.  Compact requests already own the
// heartbeat, so this function is a no-op when another request heartbeat is
// installed.  Keeping the state in the existing manager makes the adjusted
// writer-size and failover accounting apply consistently to both paths.
func StartOpenAIStreamSSEKeepalive(c *gin.Context, interval time.Duration) func() {
	return startOpenAISSEKeepalive(c, interval, true)
}

// StartStreamSSEKeepalive starts the unified guarded SSE heartbeat with
// protocol-specific payload, optional initial delay, and optional upstream gating.
func StartStreamSSEKeepalive(c *gin.Context, opts StreamSSEKeepaliveOptions) func() {
	return startOpenAISSEKeepaliveWithOptions(c, opts, true)
}

// GateOpenAIStreamSSEKeepaliveUntilUpstream 让心跳在上游响应头到达前保持静默。
// Anthropic 直通路径用它保证上游的 400/500 能按真实状态码返回。
func GateOpenAIStreamSSEKeepaliveUntilUpstream(c *gin.Context) {
	if c == nil {
		return
	}
	v, ok := c.Get(openAICompactSSEKeepaliveKey)
	if !ok {
		return
	}
	k, ok := v.(*openAICompactSSEKeepalive)
	if !ok || k == nil {
		return
	}
	k.mu.Lock()
	k.gateUntilUpstream = true
	k.mu.Unlock()
}

// ArmOpenAIStreamSSEKeepalive 在上游已经返回 200 + text/event-stream 之后调用，
// 允许心跳真正开始写下游。在此之前心跳保持静默，保证上游的 4xx/5xx 能按真实
// 状态码返回给客户端（与官方上游一致）。
func ArmOpenAIStreamSSEKeepalive(c *gin.Context) {
	if c == nil {
		return
	}
	v, ok := c.Get(openAICompactSSEKeepaliveKey)
	if !ok {
		return
	}
	k, ok := v.(*openAICompactSSEKeepalive)
	if !ok || k == nil {
		return
	}
	k.mu.Lock()
	k.upstreamReady = true
	k.mu.Unlock()
}

// IsOpenAIStreamSSEKeepaliveArmed 报告下游 SSE 响应头是否已经提交（即上游
// 已返回 200 + SSE 且心跳已获准开始）。一旦提交，状态码就固定为 200，此时
// 不能再换号重试——换号也无法撤销已发出的 200。
func IsOpenAIStreamSSEKeepaliveArmed(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(openAICompactSSEKeepaliveKey)
	if !ok {
		return false
	}
	k, ok := v.(*openAICompactSSEKeepalive)
	if !ok || k == nil {
		return false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	// 只有被 gate 的入口（/v1/messages）在解锁后确实向客户端写下了 200，才代表
	// 状态码已固化、不能再换号。未 gate 的入口（chat-completions / responses /
	// compact）仍靠心跳字节扣除来判定能否重放，不在此一刀切禁掉。
	return k.gateUntilUpstream && k.started
}

// TryDisarmOpenAIStreamSSEKeepalive atomically clears k.upstreamReady when the
// gated pre-header keepalive has not yet emitted any bytes to the client.
// Returns true if failover is safe and keepalive has been re-gated for the next
// attempt, or false if a gated keepalive frame was already committed.
func TryDisarmOpenAIStreamSSEKeepalive(c *gin.Context) bool {
	if c == nil {
		return true
	}
	v, ok := c.Get(openAICompactSSEKeepaliveKey)
	if !ok {
		return true
	}
	k, ok := v.(*openAICompactSSEKeepalive)
	if !ok || k == nil {
		return true
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.gateUntilUpstream && k.started {
		return false
	}
	k.upstreamReady = false
	return true
}

func startOpenAISSEKeepalive(c *gin.Context, interval time.Duration, enabled bool) func() {
	return startOpenAISSEKeepaliveWithOptions(c, StreamSSEKeepaliveOptions{
		Interval: interval,
		Payload:  SSEKeepalivePayloadComment,
	}, enabled)
}

func startOpenAISSEKeepaliveWithOptions(c *gin.Context, opts StreamSSEKeepaliveOptions, enabled bool) func() {
	if c == nil || c.Writer == nil || opts.Interval <= 0 || !enabled {
		return func() {}
	}
	if value, exists := c.Get(openAICompactSSEKeepaliveKey); exists {
		if existing, ok := value.(*openAICompactSSEKeepalive); ok && existing != nil && !existing.stoppedAtomic.Load() {
			return func() {}
		}
	}
	firstDelay := opts.InitialDelay
	if firstDelay <= 0 {
		firstDelay = opts.Interval
	}
	payload := opts.Payload
	if len(payload) == 0 {
		payload = SSEKeepalivePayloadComment
	}
	originalWriter := c.Writer
	k := &openAICompactSSEKeepalive{
		writer:            originalWriter,
		gateUntilUpstream: opts.GateUntilUpstream,
		payload:           payload,
		accounting:        openAICompactSSEKeepaliveAccountingFor(c),
		stop:              make(chan struct{}),
	}
	c.Set(openAICompactSSEKeepaliveKey, k)
	wrappedWriter := &openAICompactKeepaliveWriter{ResponseWriter: originalWriter, k: k}
	c.Writer = wrappedWriter

	var reqDone <-chan struct{}
	if c.Request != nil {
		reqDone = c.Request.Context().Done()
	}
	interval := opts.Interval
	go func() {
		timer := time.NewTimer(firstDelay)
		defer timer.Stop()
		for {
			select {
			case <-k.stop:
				return
			case <-reqDone:
				return
			case <-timer.C:
			}
			if !k.beat() {
				return
			}
			timer.Reset(interval)
		}
	}()
	return func() {
		k.Stop()
		// Do not leave a pooled middleware writer reachable through the compact
		// wrapper after the request finishes.
		if current, ok := c.Writer.(*openAICompactKeepaliveWriter); ok && current == wrappedWriter {
			c.Writer = originalWriter
		}
	}
}

// beat 在锁内提交（首次）响应头并写出一条协议兼容 SSE 心跳帧；返回 false 表示心跳已
// 停止或下游写入失败，goroutine 应退出。
func (k *openAICompactSSEKeepalive) beat() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.stopped {
		return false
	}
	// gateUntilUpstream 为真时（默认 Anthropic/Gemini 门控或 disabled 策略），
	// 上游还没给出 200 + SSE 之前绝不向下游写响应头。否则上游随后返回 400/5xx
	// 时状态码已被固化成 200，与默认 HTTP 错误透传语义不符。
	if k.gateUntilUpstream && !k.upstreamReady {
		return true
	}
	if !k.started {
		header := k.writer.Header()
		header.Set("Content-Type", "text/event-stream")
		header.Set("Cache-Control", "no-cache")
		header.Set("Connection", "keep-alive")
		header.Set("X-Accel-Buffering", "no")
		k.writer.WriteHeader(http.StatusOK)
		k.started = true
	}
	payload := k.payload
	if len(payload) == 0 {
		payload = SSEKeepalivePayloadComment
	}
	n, err := k.writer.Write(payload)
	k.accounting.add(n)
	if err != nil {
		k.markStoppedLocked()
		return false
	}
	k.writer.Flush()
	return true
}

// WriteOpenAIStreamSSEHeartbeat writes a handler-owned SSE heartbeat through
// the active pre-header keepalive manager without stopping that manager. This
// is used while waiting for a concurrency slot: the slot ping is transport
// padding just like the manager's own comment, so routing it through the
// wrapper's normal Write/Header methods would incorrectly suspend the
// pre-header protection immediately before a provider stall.
//
// handled is false when no active manager is installed (or it has already
// been stopped); callers should then use their normal ResponseWriter path.
func WriteOpenAIStreamSSEHeartbeat(c *gin.Context, payload []byte) (written int, err error, handled bool) {
	if c == nil || len(payload) == 0 {
		return 0, nil, false
	}
	value, ok := c.Get(openAICompactSSEKeepaliveKey)
	if !ok {
		return 0, nil, false
	}
	k, ok := value.(*openAICompactSSEKeepalive)
	if !ok || k == nil {
		return 0, nil, false
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	if k.stopped {
		return 0, nil, false
	}
	// 与定时心跳保持同一门控：上游响应头到达前不提交 200，
	// 否则上游随后返回 400/529 时状态码无法回传。这里必须返回
	// handled=true（写出 0 字节），否则调用方会退回直接写 ResponseWriter，
	// 绕过门控把状态码固化成 200。
	if k.gateUntilUpstream && !k.upstreamReady {
		return 0, nil, true
	}
	if !k.started {
		header := k.writer.Header()
		header.Set("Content-Type", "text/event-stream")
		header.Set("Cache-Control", "no-cache")
		header.Set("Connection", "keep-alive")
		header.Set("X-Accel-Buffering", "no")
		k.writer.WriteHeader(http.StatusOK)
		k.started = true
	}
	written, err = k.writer.Write(payload)
	if err != nil {
		k.markStoppedLocked()
		return written, err, true
	}
	k.writer.Flush()
	return written, nil, true
}

// Stop 停止心跳；幂等，可与写回路径并发调用。
func (k *openAICompactSSEKeepalive) Stop() {
	if k == nil || k.stoppedAtomic.Load() {
		return
	}
	k.mu.Lock()
	k.markStoppedLocked()
	k.mu.Unlock()
}

func (k *openAICompactSSEKeepalive) markStoppedLocked() {
	if k.stopped {
		return
	}
	k.stopped = true
	if k.stop != nil {
		close(k.stop)
	}
	k.stoppedAtomic.Store(true)
}

// StopOpenAICompactSSEKeepaliveCommitted 停止当前请求的 compact 心跳（若有）
// 并报告响应头是否已被心跳提交为 200。写回方以此决定继续走原 JSON/状态码
// 链路，还是降级为流内终止事件。调用后不会再有心跳字节写出，且经由互斥锁
// 与心跳 goroutine 建立 happens-before，调用方可安全接管 ResponseWriter。
func StopOpenAICompactSSEKeepaliveCommitted(c *gin.Context) bool {
	if c == nil {
		return false
	}
	value, ok := c.Get(openAICompactSSEKeepaliveKey)
	if !ok {
		return false
	}
	k, ok := value.(*openAICompactSSEKeepalive)
	if !ok || k == nil {
		return false
	}
	k.mu.Lock()
	k.markStoppedLocked()
	// 当前实例未心跳时，前一次尝试（或外层）的心跳器可能已把响应头提交为 200。
	committed := k.started || k.accounting.load() > 0
	k.mu.Unlock()
	return committed
}

// WriteGoogleSSEErrorIfCommitted degrades a Gemini native error response into a
// valid Gemini SSE data frame when pre-header SSE keepalive has already committed
// HTTP 200 to the client. Returns false when headers have not yet been committed,
// allowing the caller to emit its normal HTTP JSON error response.
func WriteGoogleSSEErrorIfCommitted(c *gin.Context, status int, message string) bool {
	if !StopOpenAICompactSSEKeepaliveCommitted(c) {
		return false
	}
	if c == nil || c.Writer == nil {
		return true
	}
	safeMsg := ClientUpstreamErrorMessageForContext(c, message)
	googleStatus := googleapi.HTTPStatusToGoogleStatus(status)
	MarkOpsStreamErrorValue(c, OpsStreamError{
		ErrType:        googleStatus,
		Message:        safeMsg,
		IntendedStatus: status,
	})
	payload, err := json.Marshal(gin.H{
		"error": gin.H{
			"code":    status,
			"message": safeMsg,
			"status":  googleStatus,
		},
	})
	if err != nil {
		payload = []byte(`{"error":{"code":502,"message":"Upstream request failed","status":"UNAVAILABLE"}}`)
	}
	writeGoogleSSEErrorFrame(c, payload)
	return true
}

// WriteGoogleRawSSEErrorIfCommitted degrades a raw upstream Gemini error body
// into a single-line Gemini SSE error frame when pre-header keepalive has
// already committed HTTP 200. Non-JSON upstream bodies fall back to the
// structured Gemini error envelope.
func WriteGoogleRawSSEErrorIfCommitted(c *gin.Context, status int, rawBody []byte) bool {
	if !StopOpenAICompactSSEKeepaliveCommitted(c) {
		return false
	}
	if c == nil || c.Writer == nil {
		return true
	}
	sanitized := sanitizeClientUpstreamErrorBodyForContext(c, status, rawBody)
	msg := strings.TrimSpace(extractUpstreamErrorMessage(sanitized))
	if msg == "" {
		msg = "Upstream request failed"
	}
	safeMsg := ClientUpstreamErrorMessageForContext(c, msg)
	googleStatus := googleapi.HTTPStatusToGoogleStatus(status)
	MarkOpsStreamErrorValue(c, OpsStreamError{
		ErrType:        googleStatus,
		Message:        safeMsg,
		IntendedStatus: status,
	})
	var compact bytes.Buffer
	trimmed := bytes.TrimSpace(sanitized)
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Compact(&compact, trimmed) == nil {
		writeGoogleSSEErrorFrame(c, compact.Bytes())
		return true
	}
	payload, err := json.Marshal(gin.H{
		"error": gin.H{
			"code":    status,
			"message": safeMsg,
			"status":  googleStatus,
		},
	})
	if err != nil {
		payload = []byte(`{"error":{"code":502,"message":"Upstream request failed","status":"UNAVAILABLE"}}`)
	}
	writeGoogleSSEErrorFrame(c, payload)
	return true
}

func writeGoogleSSEErrorFrame(c *gin.Context, jsonPayload []byte) {
	MarkResponseCommitted(c)
	frame := make([]byte, 0, len(geminiNativeSSEDataPrefixBytes)+len(jsonPayload)+len(geminiNativeSSEDoubleLFBytes))
	frame = append(frame, geminiNativeSSEDataPrefixBytes...)
	frame = append(frame, jsonPayload...)
	frame = append(frame, geminiNativeSSEDoubleLFBytes...)
	if _, err := c.Writer.Write(frame); err != nil {
		_ = c.Error(err)
	}
	if flusher, ok := c.Writer.(http.Flusher); ok {
		flusher.Flush()
	}
}

// OpenAICompactKeepaliveAdjustedWrittenSize 返回排除 compact 心跳注释字节后
// 的响应已写字节数；无心跳的请求等价于 c.Writer.Size()。心跳字节不构成语义
// 响应——handler 以"Forward 前后 Size 是否变化"判定是否已向客户端写出响应
// （变化则放弃 failover 换号），该判定不得被心跳污染，否则 compact 请求
// 一旦在上游等待期间发过心跳，上游 429/5xx 就不再换号（#3887 加固审计）。
// 仅心跳字节时归一化为 -1（gin 的"未写出"哨兵值），与提交前的快照可比。
func OpenAICompactKeepaliveAdjustedWrittenSize(c *gin.Context) int {
	if c == nil || c.Writer == nil {
		return -1
	}
	streamKeepaliveBytes := 0
	if value, ok := c.Get(openAIStreamKeepaliveBytesKey); ok {
		streamKeepaliveBytes, _ = value.(int)
	}
	size := c.Writer.Size()
	compactKeepaliveBytes := 0
	if value, ok := c.Get(openAICompactSSEKeepaliveKey); ok {
		if k, valid := value.(*openAICompactSSEKeepalive); valid && k != nil {
			if k.stoppedAtomic.Load() {
				size = k.writer.Size()
				compactKeepaliveBytes = k.accounting.load()
			} else {
				k.mu.Lock()
				size = k.writer.Size()
				compactKeepaliveBytes = k.accounting.load()
				k.mu.Unlock()
			}
		}
	}
	if size < 0 {
		return size
	}
	keepaliveBytes := compactKeepaliveBytes + streamKeepaliveBytes
	if keepaliveBytes <= 0 {
		return size
	}
	if real := size - keepaliveBytes; real > 0 {
		return real
	}
	return -1
}

// openAICompactSSEKeepaliveAccountingFor 返回本请求共享的心跳字节计数，
// 首次调用时创建并存入 gin.Context。
func openAICompactSSEKeepaliveAccountingFor(c *gin.Context) *openAICompactSSEKeepaliveAccounting {
	if value, ok := c.Get(openAICompactSSEKeepaliveAccountingKey); ok {
		if accounting, valid := value.(*openAICompactSSEKeepaliveAccounting); valid && accounting != nil {
			return accounting
		}
	}
	accounting := &openAICompactSSEKeepaliveAccounting{}
	c.Set(openAICompactSSEKeepaliveAccountingKey, accounting)
	return accounting
}

// openAICompactKeepaliveWriter 包装 gin.ResponseWriter：写侧方法先停拍心跳
// （互斥锁下建立 happens-before），读侧方法仅加锁不停拍——热路径的状态读取
// （如 Forward 前的 Size 快照）不能误杀心跳。心跳 goroutine 直接写内层
// writer（k.writer），不经过本包装器，不会递归。
type openAICompactKeepaliveWriter struct {
	gin.ResponseWriter
	k *openAICompactSSEKeepalive
}

// suspend 停拍心跳；幂等。任何响应构造（含 Header 访问——写响应必先操作
// 响应头）都视为请求侧接管 ResponseWriter。
func (w *openAICompactKeepaliveWriter) suspend() {
	if w.k == nil || w.k.stoppedAtomic.Load() {
		return
	}
	w.k.Stop()
}

func (w *openAICompactKeepaliveWriter) Header() http.Header {
	w.suspend()
	if w.ResponseWriter == nil {
		return http.Header{}
	}
	return w.ResponseWriter.Header()
}

func (w *openAICompactKeepaliveWriter) Write(data []byte) (int, error) {
	w.suspend()
	if w.ResponseWriter == nil {
		return 0, nil
	}
	return w.ResponseWriter.Write(data)
}

func (w *openAICompactKeepaliveWriter) WriteString(s string) (int, error) {
	w.suspend()
	if w.ResponseWriter == nil {
		return 0, nil
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *openAICompactKeepaliveWriter) WriteHeader(code int) {
	w.suspend()
	if w.ResponseWriter == nil {
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *openAICompactKeepaliveWriter) WriteHeaderNow() {
	w.suspend()
	if w.ResponseWriter == nil {
		return
	}
	w.ResponseWriter.WriteHeaderNow()
}

func (w *openAICompactKeepaliveWriter) Flush() {
	w.suspend()
	if w.ResponseWriter == nil {
		return
	}
	w.ResponseWriter.Flush()
}

func (w *openAICompactKeepaliveWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if w.ResponseWriter == nil {
		return nil, nil, errors.New("response writer released")
	}
	return w.ResponseWriter.Hijack()
}

func (w *openAICompactKeepaliveWriter) CloseNotify() <-chan bool {
	if w.ResponseWriter == nil {
		ch := make(chan bool)
		close(ch)
		return ch
	}
	return w.ResponseWriter.CloseNotify()
}

func (w *openAICompactKeepaliveWriter) Pusher() http.Pusher {
	if w.ResponseWriter == nil {
		return nil
	}
	return w.ResponseWriter.Pusher()
}

func (w *openAICompactKeepaliveWriter) Status() int {
	if w.k == nil || w.ResponseWriter == nil {
		return 0
	}
	if w.k.stoppedAtomic.Load() {
		return w.ResponseWriter.Status()
	}
	w.k.mu.Lock()
	defer w.k.mu.Unlock()
	return w.ResponseWriter.Status()
}

func (w *openAICompactKeepaliveWriter) Size() int {
	if w.k == nil || w.ResponseWriter == nil {
		return 0
	}
	if w.k.stoppedAtomic.Load() {
		return w.ResponseWriter.Size()
	}
	w.k.mu.Lock()
	defer w.k.mu.Unlock()
	return w.ResponseWriter.Size()
}

func (w *openAICompactKeepaliveWriter) Written() bool {
	if w.k == nil || w.ResponseWriter == nil {
		return false
	}
	if w.k.stoppedAtomic.Load() {
		return w.ResponseWriter.Written()
	}
	w.k.mu.Lock()
	defer w.k.mu.Unlock()
	return w.ResponseWriter.Written()
}
