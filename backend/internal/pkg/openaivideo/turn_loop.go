package openaivideo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	// DefaultMaxWorkingBytes bounds shared in-flight memory across concurrent
	// video_read executions (MCP responses, decoded frames, replay documents,
	// turn payloads, and upstream turn response buffers).
	DefaultMaxWorkingBytes int64 = 128 << 20
	// DefaultMaxActiveReads bounds the number of concurrent in-flight
	// server-side video_read executions on a single gateway instance.
	DefaultMaxActiveReads = 8
	// DefaultUploadTimeout bounds upstream media upload operations.
	DefaultUploadTimeout = 2 * time.Minute

	// MaxInferenceTurns is the maximum number of inference turns executed by a
	// single server-side video_read request (up to 4 video_read calls + 1 final answer).
	MaxInferenceTurns = 5

	defaultFilename          = "video.mp4"
	maxVideoRequestBodyBytes = 4 << 20
	maxUsageAggregationDepth = 8
	readerToolDefinition     = `[{"type":"function","name":"video_read","description":"Inspect the attached video in seconds [start,end), frames only. Start at 0. At most 12 frames per call, 4 calls total. Choose fps for the window. Shorter results may indicate the end.","strict":true,"parameters":{"type":"object","properties":{"start":{"type":"number"},"end":{"type":"number"},"fps":{"type":"number"}},"required":["start","end","fps"],"additionalProperties":false}}]`
)

// UpstreamStatusError reports an upstream HTTP failure without retaining raw
// response bodies or signed upload URLs in its error string.
//
// Only a rejected file creation or preflight probe (before any video bytes are
// transmitted via PUT) may fail over to another credential. Once the blob
// upload begins, any failure is bound to the current request and must never
// replay onto another account.
type UpstreamStatusError struct {
	code         int
	beforeUpload bool
	headers      http.Header
	rawBody      []byte
}

func NewPreUploadStatusError(code int, headers http.Header, rawBody []byte) UpstreamStatusError {
	var clonedHeaders http.Header
	if headers != nil {
		clonedHeaders = headers.Clone()
	}
	var clonedBody []byte
	if len(rawBody) > 0 {
		clonedBody = append([]byte(nil), rawBody...)
	}
	return UpstreamStatusError{
		code:         code,
		beforeUpload: true,
		headers:      clonedHeaders,
		rawBody:      clonedBody,
	}
}

func NewPostUploadStatusError(code int) UpstreamStatusError {
	return UpstreamStatusError{
		code:         code,
		beforeUpload: false,
	}
}

func (e UpstreamStatusError) StatusCode() int              { return e.code }
func (e UpstreamStatusError) BeforeUpload() bool           { return e.beforeUpload }
func (e UpstreamStatusError) IsRequestScoped() bool        { return !e.beforeUpload }
func (e UpstreamStatusError) IsRequestStop() bool          { return !e.beforeUpload }
func (e UpstreamStatusError) ResponseHeaders() http.Header { return e.headers }
func (e UpstreamStatusError) ResponseBody() []byte         { return e.rawBody }

func (e UpstreamStatusError) Error() string {
	text := http.StatusText(e.code)
	if text == "" {
		text = "upstream failure"
	}
	return "openai video: " + text
}

// TurnError represents a deterministic request-scoped validation or protocol
// error during server-side video inspection. It stops account failover.
type TurnError struct {
	reason string
}

func NewTurnError(reason string) TurnError {
	return TurnError{reason: reason}
}

// ErrUnsupported indicates that the selected account cannot execute server-side
// video inspection because either a direct OpenAI OAuth credential or an
// explicitly enabled OpenAI API key credential is required.
var ErrUnsupported = TurnError{reason: "video_read requires a direct OpenAI OAuth credential or an OpenAI API key with video_read bridge enabled"}

func (e TurnError) Error() string       { return e.reason }
func (TurnError) StatusCode() int       { return http.StatusUnprocessableEntity }
func (TurnError) IsRequestScoped() bool { return true }
func (TurnError) IsRequestStop() bool   { return true }

// ErrIdleTimeout reports that an upstream stream stalled longer than the
// configured idle data interval without delivering bytes or a terminal event.
var ErrIdleTimeout = errors.New("openaivideo: upstream stream idle timeout")

// ErrNoVideoFrames reports that an upstream video_view call completed without
// error (`isError: false`) but returned zero image frames (for example, when a
// follow-up window probes past the end of the clip).
var ErrNoVideoFrames = errors.New("openaivideo: video_view returned no frames")

// ErrVideoToolUnsupported reports that the upstream OAuth account's MCP runtime
// does not expose the hosted video_understanding.video_view tool (for example,
// on plans or workspaces where OpenAI has not enabled video_understanding).
var ErrVideoToolUnsupported = errors.New("openaivideo: video_understanding tool is not available on upstream account")

// ErrRedirectBlocked reports that an upstream HTTP endpoint attempted a 3xx
// redirect, which is unconditionally disallowed for credential-bearing and
// signed-storage video requests.
var ErrRedirectBlocked = errors.New("openaivideo: HTTP redirects are not allowed")

// NewFrameBudgetExceededError returns the request-scoped TurnError reported
// when sampled video frames exceed the per-request frame memory budget.
func NewFrameBudgetExceededError() TurnError {
	return TurnError{reason: "video frame budget exceeded"}
}

// MemoryLimitError reports that concurrent video frame extraction and replay
// payloads exceeded the shared in-flight working memory budget.
type MemoryLimitError struct {
	reason string
}

func NewMemoryLimitError() MemoryLimitError {
	return MemoryLimitError{reason: "Temporary video processing memory is full; retry later"}
}

func (e MemoryLimitError) Error() string {
	if e.reason == "" {
		return "Temporary video processing memory is full; retry later"
	}
	return e.reason
}
func (MemoryLimitError) StatusCode() int       { return http.StatusServiceUnavailable }
func (MemoryLimitError) IsRequestScoped() bool { return true }
func (MemoryLimitError) IsRequestStop() bool   { return true }

// ModerationError reports that extracted video frames were blocked by content
// moderation before being sent to inference.
type ModerationError struct {
	code   int
	reason string
}

func NewModerationError(code int, reason string) ModerationError {
	if code < http.StatusBadRequest || code > 599 {
		code = http.StatusForbidden
	}
	if reason == "" {
		reason = "Request blocked by content policy"
	}
	return ModerationError{code: code, reason: reason}
}

func (e ModerationError) Error() string       { return e.reason }
func (e ModerationError) StatusCode() int     { return e.code }
func (ModerationError) IsRequestScoped() bool { return true }
func (ModerationError) IsRequestStop() bool   { return true }

// IsAccountNeutralError reports whether err reflects local request validation,
// content moderation, or local working-memory pressure rather than an upstream
// credential/service failure, so account scheduler health scores stay unaffected.
func IsAccountNeutralError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrVideoToolUnsupported) {
		return true
	}
	var modErr ModerationError
	if errors.As(err, &modErr) {
		return true
	}
	var memErr MemoryLimitError
	if errors.As(err, &memErr) {
		return true
	}
	var turnErr TurnError
	return errors.As(err, &turnErr)
}

// VideoFailure normalizes errors returned from upload, frame inspection, or
// inference turns while preserving context cancellation and typed boundaries.
func VideoFailure(ctx context.Context, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, ErrVideoToolUnsupported) {
		return ErrVideoToolUnsupported
	}
	var modErr ModerationError
	if errors.As(err, &modErr) {
		return modErr
	}
	var memErr MemoryLimitError
	if errors.As(err, &memErr) {
		return memErr
	}
	var local TurnError
	if errors.As(err, &local) {
		return local
	}
	var status UpstreamStatusError
	if errors.As(err, &status) {
		return status
	}
	var statusCoder interface {
		error
		StatusCode() int
	}
	if errors.As(err, &statusCoder) {
		if code := statusCoder.StatusCode(); code >= http.StatusBadRequest && code <= 599 {
			return NewPostUploadStatusError(code)
		}
	}
	return NewPostUploadStatusError(http.StatusBadGateway)
}

// WorkingPool coordinates bounded in-flight concurrency and shared working
// memory for server-side video_read execution without holding staged MP4 files
// in process memory (staged MP4 files live in the cross-node OpenAIVideoStageStore).
type WorkingPool struct {
	mu             sync.Mutex
	maxWorking     int64
	maxActiveReads int
	workingUsed    int64
	activeReads    int
}

// NewWorkingPool constructs a WorkingPool with optional custom memory and
// concurrency limits (zero values use defaults).
func NewWorkingPool(maxWorkingBytes int64, maxActiveReads int) *WorkingPool {
	if maxWorkingBytes <= 0 {
		maxWorkingBytes = DefaultMaxWorkingBytes
	}
	if maxActiveReads <= 0 {
		maxActiveReads = DefaultMaxActiveReads
	}
	return &WorkingPool{
		maxWorking:     maxWorkingBytes,
		maxActiveReads: maxActiveReads,
	}
}

type workingLeaseKey struct{}

// WorkingLease tracks shared working memory reserved by one in-flight
// video_read request across all concurrently live buffers: MCP response read
// buffers, decoded frame data URLs, mutable multi-turn replay document state,
// serialized turn/final payloads, outbound JSON transformation buffers, and
// inbound inference SSE response buffers.
type WorkingLease struct {
	pool            *WorkingPool
	mu              sync.Mutex
	slotHeld        bool
	readHeld        int64
	framesHeld      int64
	docHeld         int64
	turnPayloadHeld int64
	transformHeld   int64
	inferRespHeld   int64
}

// NewWorkingLease creates a per-request working-memory lease backed by p
// without consuming a concurrent read slot (intended for lightweight probes).
func (p *WorkingPool) NewWorkingLease() *WorkingLease {
	if p == nil {
		return nil
	}
	return &WorkingLease{pool: p}
}

// AcquireWorkingLease reserves one active concurrent video_read execution slot
// and returns a WorkingLease backed by p.
func (p *WorkingPool) AcquireWorkingLease() (*WorkingLease, error) {
	if p == nil {
		return nil, NewMemoryLimitError()
	}
	p.mu.Lock()
	limit := p.maxActiveReads
	if limit <= 0 {
		limit = DefaultMaxActiveReads
	}
	if p.activeReads >= limit {
		p.mu.Unlock()
		return nil, NewMemoryLimitError()
	}
	p.activeReads++
	p.mu.Unlock()
	return &WorkingLease{pool: p, slotHeld: true}, nil
}

// WorkingUsed returns the current shared working-memory bytes reserved across
// active video_read requests.
func (p *WorkingPool) WorkingUsed() int64 {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.workingUsed
}

// ActiveReads returns the number of currently held video_read execution slots.
func (p *WorkingPool) ActiveReads() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeReads
}

func (p *WorkingPool) reserveWorking(n int64) bool {
	if p == nil || n <= 0 {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	limit := p.maxWorking
	if limit <= 0 {
		limit = DefaultMaxWorkingBytes
	}
	if n > limit-p.workingUsed {
		return false
	}
	p.workingUsed += n
	return true
}

func (p *WorkingPool) releaseWorking(n int64) {
	p.releaseWorkingAndSlot(n, false)
}

func (p *WorkingPool) releaseWorkingAndSlot(n int64, releaseSlot bool) {
	if p == nil || (n <= 0 && !releaseSlot) {
		return
	}
	p.mu.Lock()
	if n > 0 {
		p.workingUsed -= n
		if p.workingUsed < 0 {
			p.workingUsed = 0
		}
	}
	if releaseSlot && p.activeReads > 0 {
		p.activeReads--
	}
	p.mu.Unlock()
}

// WithWorkingLease attaches a shared working-memory lease to ctx.
func WithWorkingLease(ctx context.Context, lease *WorkingLease) context.Context {
	if lease == nil {
		return ctx
	}
	return context.WithValue(ctx, workingLeaseKey{}, lease)
}

// WorkingLeaseFromContext returns the request's WorkingLease, if any.
func WorkingLeaseFromContext(ctx context.Context) *WorkingLease {
	if ctx == nil {
		return nil
	}
	lease, _ := ctx.Value(workingLeaseKey{}).(*WorkingLease)
	return lease
}

func (l *WorkingLease) AddReadBytes(delta int64) error {
	if l == nil || l.pool == nil || delta <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.pool.reserveWorking(delta) {
		return NewMemoryLimitError()
	}
	l.readHeld += delta
	return nil
}

func (l *WorkingLease) ReleaseReadBytes(delta int64) {
	if l == nil || l.pool == nil || delta <= 0 {
		return
	}
	l.mu.Lock()
	refund := min(delta, l.readHeld)
	l.readHeld -= refund
	l.mu.Unlock()
	if refund > 0 {
		l.pool.releaseWorking(refund)
	}
}

func (l *WorkingLease) ClearReadBytes() {
	if l == nil || l.pool == nil {
		return
	}
	l.mu.Lock()
	refund := l.readHeld
	l.readHeld = 0
	l.mu.Unlock()
	if refund > 0 {
		l.pool.releaseWorking(refund)
	}
}

func (l *WorkingLease) AddFrameBytes(delta int64) error {
	if l == nil || l.pool == nil || delta <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.pool.reserveWorking(delta) {
		return NewMemoryLimitError()
	}
	l.framesHeld += delta
	return nil
}

func (l *WorkingLease) ReleaseFrameBytes(delta int64) {
	if l == nil || l.pool == nil || delta <= 0 {
		return
	}
	l.mu.Lock()
	refund := min(delta, l.framesHeld)
	l.framesHeld -= refund
	l.mu.Unlock()
	if refund > 0 {
		l.pool.releaseWorking(refund)
	}
}

func (l *WorkingLease) EnsureFramesRetained(totalBytes int64) error {
	if l == nil || l.pool == nil || totalBytes <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	diff := totalBytes - l.framesHeld
	if diff <= 0 {
		return nil
	}
	if !l.pool.reserveWorking(diff) {
		return NewMemoryLimitError()
	}
	l.framesHeld = totalBytes
	return nil
}

func (l *WorkingLease) SetDocBytes(n int64) error {
	if l == nil || l.pool == nil {
		return nil
	}
	if n < 0 {
		n = 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	diff := n - l.docHeld
	if diff > 0 {
		if !l.pool.reserveWorking(diff) {
			return NewMemoryLimitError()
		}
		l.docHeld = n
		return nil
	}
	if diff < 0 {
		l.docHeld = n
		l.pool.releaseWorking(-diff)
	}
	return nil
}

func (l *WorkingLease) AddDocBytes(delta int64) error {
	if l == nil || l.pool == nil || delta <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.pool.reserveWorking(delta) {
		return NewMemoryLimitError()
	}
	l.docHeld += delta
	return nil
}

func (l *WorkingLease) SetTurnPayloadBytes(n int64) error {
	if l == nil || l.pool == nil {
		return nil
	}
	if n < 0 {
		n = 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	diff := n - l.turnPayloadHeld
	if diff > 0 {
		if !l.pool.reserveWorking(diff) {
			return NewMemoryLimitError()
		}
		l.turnPayloadHeld = n
		return nil
	}
	if diff < 0 {
		l.turnPayloadHeld = n
		l.pool.releaseWorking(-diff)
	}
	return nil
}

func (l *WorkingLease) SetTransformBytes(n int64) error {
	if l == nil || l.pool == nil {
		return nil
	}
	if n < 0 {
		n = 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	diff := n - l.transformHeld
	if diff > 0 {
		if !l.pool.reserveWorking(diff) {
			return NewMemoryLimitError()
		}
		l.transformHeld = n
		return nil
	}
	if diff < 0 {
		l.transformHeld = n
		l.pool.releaseWorking(-diff)
	}
	return nil
}

func (l *WorkingLease) SetInferResponseBytes(n int64) error {
	if l == nil || l.pool == nil {
		return nil
	}
	if n < 0 {
		n = 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	diff := n - l.inferRespHeld
	if diff > 0 {
		if !l.pool.reserveWorking(diff) {
			return NewMemoryLimitError()
		}
		l.inferRespHeld = n
		return nil
	}
	if diff < 0 {
		l.inferRespHeld = n
		l.pool.releaseWorking(-diff)
	}
	return nil
}

func (l *WorkingLease) ReleaseAll() {
	if l == nil || l.pool == nil {
		return
	}
	l.mu.Lock()
	refund := l.readHeld + l.framesHeld + l.docHeld + l.turnPayloadHeld + l.transformHeld + l.inferRespHeld
	releaseSlot := l.slotHeld
	l.slotHeld = false
	l.readHeld = 0
	l.framesHeld = 0
	l.docHeld = 0
	l.turnPayloadHeld = 0
	l.transformHeld = 0
	l.inferRespHeld = 0
	l.mu.Unlock()
	if refund > 0 || releaseSlot {
		l.pool.releaseWorkingAndSlot(refund, releaseSlot)
	}
}

type (
	fileKey           struct{}
	clientModelKey    struct{}
	frameModeratorKey struct{}
)

// FrameModeratorFunc inspects a batch of extracted frame data URLs before they
// are replayed to upstream inference. Returning a non-nil error aborts the turn.
type FrameModeratorFunc func(ctx context.Context, frames []string) error

// FileLoaderFunc lazily loads staged video bytes right before upstream upload
// (after preflight checks succeed) and returns a release callback invoked as
// soon as upload completes so WorkingLease and heap buffers are freed promptly.
type FileLoaderFunc func(ctx context.Context) (data []byte, release func(), err error)

type stagedFile struct {
	id       string
	filename string
	data     []byte
	loader   FileLoaderFunc
}

// SanitizeFilename strips directory separators, control characters, and header
// quotes, falling back to "video.mp4".
func SanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	buf := make([]byte, 0, len(name))
	for i := 0; i < len(name) && len(buf) < 255; i++ {
		c := name[i]
		if c < 0x20 || c == 0x7f || c == '"' || c == '\\' {
			continue
		}
		buf = append(buf, c)
	}
	cleaned := strings.TrimSpace(string(buf))
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return defaultFilename
	}
	return cleaned
}

// WithFile attaches caller-verified staged video bytes to ctx without placing
// raw media bytes in JSON payloads, headers, or logs.
func WithFile(ctx context.Context, id string, data []byte) context.Context {
	return WithFileWithName(ctx, id, "", data)
}

// WithFileWithName behaves like WithFile and records the sanitized upload
// filename for upstream API-key relay uploads.
func WithFileWithName(ctx context.Context, id, filename string, data []byte) context.Context {
	return context.WithValue(ctx, fileKey{}, stagedFile{
		id:       id,
		filename: SanitizeFilename(filename),
		data:     data,
	})
}

// WithFileLoader attaches a lazy staged-video loader to ctx so bytes are
// fetched from the cross-node staging store only after preflight checks pass
// and are immediately released after upload completes.
func WithFileLoader(ctx context.Context, id, filename string, loader FileLoaderFunc) context.Context {
	return context.WithValue(ctx, fileKey{}, stagedFile{
		id:       id,
		filename: SanitizeFilename(filename),
		loader:   loader,
	})
}

// WithClientModel records the client-requested model name before channel or
// composite model rewriting so the final response can restore it accurately.
func WithClientModel(ctx context.Context, model string) context.Context {
	model = strings.TrimSpace(model)
	if model == "" {
		return ctx
	}
	return context.WithValue(ctx, clientModelKey{}, model)
}

// ClientModel returns the client-requested model name attached to ctx, or empty.
func ClientModel(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	model, _ := ctx.Value(clientModelKey{}).(string)
	return model
}

// WithFrameModerator attaches an image-moderation callback executed on each
// extracted frame batch before the next inference turn is dispatched.
func WithFrameModerator(ctx context.Context, fn FrameModeratorFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, frameModeratorKey{}, fn)
}

func frameModeratorFromContext(ctx context.Context) FrameModeratorFunc {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(frameModeratorKey{}).(FrameModeratorFunc)
	return fn
}

func fileFromContext(ctx context.Context) stagedFile {
	if ctx == nil {
		return stagedFile{}
	}
	file, _ := ctx.Value(fileKey{}).(stagedFile)
	return file
}

// File returns the staged video bytes attached to ctx, or nil when absent.
func File(ctx context.Context) []byte {
	return fileFromContext(ctx).data
}

// FileID returns the staged video file ID attached to ctx, or empty when absent.
func FileID(ctx context.Context) string {
	return fileFromContext(ctx).id
}

// FileName returns the sanitized staged video filename attached to ctx,
// defaulting to "video.mp4" when none was recorded.
func FileName(ctx context.Context) string {
	if name := strings.TrimSpace(fileFromContext(ctx).filename); name != "" {
		return name
	}
	return defaultFilename
}

var (
	videoReadMarkerBytes           = []byte("video_read")
	inputVideoReferenceMarkerBytes = []byte("input_video_reference")
	unicodeASCIIEscapeMarkerBytes  = []byte(`\u00`)
)

// MayContainVideoReference is a fast pre-filter that avoids parsing JSON on
// ordinary Responses payloads that mention neither video_read nor
// input_video_reference, while also accounting for JSON \u00XX ASCII escapes.
func MayContainVideoReference(body []byte) bool {
	return bytes.Contains(body, videoReadMarkerBytes) ||
		bytes.Contains(body, inputVideoReferenceMarkerBytes) ||
		bytes.Contains(body, unicodeASCIIEscapeMarkerBytes)
}

func isJSONBool(r gjson.Result) bool {
	return r.Type == gjson.True || r.Type == gjson.False
}

// Reference recognizes the hosted server-side video_read subset only.
// Unrelated Responses requests (including user-defined function tools named
// "video_read" and client-execution video_read requests, where the caller owns
// the video and fulfills the reads) return matched == false so existing routing
// is unaffected.
func Reference(body []byte) (string, bool, error) {
	if !MayContainVideoReference(body) {
		return "", false, nil
	}
	root := gjson.ParseBytes(body)
	var matched bool
	toolsVal := root.Get("tools")
	tools := toolsVal.Array()
	for _, t := range tools {
		// Only server-execution video_read belongs to the hosted bridge.
		// Client-execution reads are standard Responses API traffic.
		if t.IsObject() && t.Get("type").String() == "video_read" && t.Get("execution").String() != "client" {
			matched = true
		}
	}
	var id string
	unsupported := errors.New("expected one server video_read tool and one uploaded video in a non-streaming user message with text")
	invalid := !root.IsObject() || !toolsVal.IsArray() || !root.Get("input").IsArray()
	for _, m := range root.Get("input").Array() {
		if !m.IsObject() {
			invalid = true
			continue
		}
		kind := m.Get("type").String()
		if (kind != "" && kind != "message") || m.Get("role").String() != "user" || !m.Get("content").IsArray() {
			invalid = true
		}
		for _, part := range m.Get("content").Array() {
			if !part.IsObject() {
				invalid = true
				continue
			}
			switch part.Get("type").String() {
			case "input_video_reference":
				// Client-execution references stay on the normal Responses path.
				// Mixed server/client modes still fail the validation below.
				matched = matched || part.Get("execution").String() != "client"
				if id != "" || part.Get("execution").String() != "server" || part.Get("file_id").String() == "" {
					invalid = true
				}
				id = part.Get("file_id").String()
			case "input_text":
				if part.Get("text").Type != gjson.String {
					invalid = true
				}
			default:
				invalid = true
			}
		}
	}
	if !matched {
		return "", false, nil
	}
	if streamVal := root.Get("stream"); streamVal.Exists() && streamVal.Type != gjson.Null && (!isJSONBool(streamVal) || streamVal.Bool()) {
		invalid = true
	}
	if bgVal := root.Get("background"); bgVal.Exists() && bgVal.Type != gjson.Null && (!isJSONBool(bgVal) || bgVal.Bool()) {
		invalid = true
	}
	if incVal := root.Get("include"); incVal.Exists() && incVal.Type != gjson.Null && !incVal.IsArray() {
		invalid = true
	}
	if len(body) > maxVideoRequestBodyBytes || invalid || id == "" || len(tools) != 1 ||
		tools[0].Get("type").String() != "video_read" || tools[0].Get("execution").String() != "server" ||
		root.Get("previous_response_id").String() != "" || root.Get("conversation").Exists() ||
		root.Get("tool_choice").Exists() || root.Get("functions").Exists() || root.Get("function_call").Exists() ||
		!gjson.ValidBytes(body) {
		return "", true, unsupported
	}
	return id, true, nil
}

// RewriteReferenceFileID replaces the input_video_reference file_id inside a
// validated server-side video_read request body with upstreamFileID while
// preserving all other request fields.
func RewriteReferenceFileID(body []byte, expectedFileID, upstreamFileID string) ([]byte, error) {
	upstreamFileID = strings.TrimSpace(upstreamFileID)
	if upstreamFileID == "" {
		return nil, TurnError{reason: "missing upstream video file_id"}
	}
	id, matched, refErr := Reference(body)
	if !matched || refErr != nil || (expectedFileID != "" && id != expectedFileID) {
		return nil, TurnError{reason: "invalid hosted video request"}
	}
	out := append([]byte(nil), body...)
	root := gjson.ParseBytes(out)
	replaced := false
	for i, m := range root.Get("input").Array() {
		for j, p := range m.Get("content").Array() {
			if p.Get("type").String() != "input_video_reference" {
				continue
			}
			var partMap map[string]any
			dec := json.NewDecoder(strings.NewReader(p.Raw))
			dec.UseNumber()
			if err := dec.Decode(&partMap); err != nil || partMap == nil {
				return nil, fmt.Errorf("decode input_video_reference part: %w", err)
			}
			partMap["file_id"] = upstreamFileID
			var err error
			out, err = sjson.SetBytes(out, fmt.Sprintf("input.%d.content.%d", i, j), partMap)
			if err != nil {
				return nil, fmt.Errorf("rewrite input_video_reference file_id: %w", err)
			}
			replaced = true
		}
	}
	if !replaced {
		return nil, TurnError{reason: "invalid hosted video request"}
	}
	rewrittenID, ok, err := Reference(out)
	if !ok || err != nil || rewrittenID != upstreamFileID {
		return nil, TurnError{reason: "rewritten video request failed validation"}
	}
	return out, nil
}

// Viewer uploads a staged video and extracts sampled frames for a single request.
type Viewer interface {
	Upload(ctx context.Context, data []byte, model string) (string, error)
	View(ctx context.Context, ref string, start, end, fps float64) ([]string, error)
}

// Turn binds the upstream video upload and all extracted frames to one sequence
// of inference turns on a single credential.
type Turn struct {
	viewer Viewer
	ref    string
	frames []string
}

// Uploaded reports whether the video has been uploaded upstream.
func (t *Turn) Uploaded() bool {
	return t != nil && t.ref != ""
}

// Prepare validates the finalized outbound inference payload right before
// dispatch. Upload occurs only after the first turn passes payload and identity
// validation.
func (t *Turn) Prepare(ctx context.Context, finalPayload []byte) error {
	doc := gjson.ParseBytes(finalPayload)
	model := doc.Get("model")
	if !doc.IsObject() || !doc.Get("tools").IsArray() || !doc.Get("input").IsArray() ||
		model.Type != gjson.String || model.String() == "" || doc.Get("tools.#").Int() != 1 ||
		doc.Get("tools.0.type").String() != "function" || doc.Get("tools.0.name").String() != "video_read" {
		return TurnError{reason: "video requires a model and the video_read function in the final payload"}
	}
	remaining := t.frames
	for _, item := range doc.Get("input").Array() {
		for _, part := range item.Get("content").Array() {
			if part.Get("type").String() != "input_image" {
				continue
			}
			if item.Get("role").String() != "user" || len(remaining) == 0 || part.Get("image_url").String() != remaining[0] {
				return TurnError{reason: "video frames changed in the final payload"}
			}
			remaining = remaining[1:]
		}
	}
	if len(remaining) != 0 {
		return TurnError{reason: "video frames missing from the final payload"}
	}
	if t.ref == "" {
		file := fileFromContext(ctx)
		data := file.data
		var release func()
		if len(data) == 0 && file.loader != nil {
			var loadErr error
			data, release, loadErr = file.loader(ctx)
			if loadErr != nil {
				if release != nil {
					release()
				}
				return VideoFailure(ctx, loadErr)
			}
		}
		if release != nil {
			defer release()
		}
		ref, err := t.viewer.Upload(ctx, data, model.String())
		if err != nil || ref == "" {
			return VideoFailure(ctx, err)
		}
		t.ref = ref
	}
	return nil
}

// Run executes the multi-turn server-side video_read loop using gjson/sjson.
// Failed reads fail closed rather than degrading into a text-only guess.
func Run(ctx context.Context, body []byte, v Viewer, infer func([]byte, *Turn) ([]byte, error)) (out []byte, errRun error) {
	file := fileFromContext(ctx)
	hasSource := len(file.data) > 0 || file.loader != nil
	if id, matched, errRef := Reference(body); !matched || errRef != nil || !hasSource || id != file.id {
		return nil, TurnError{reason: "invalid hosted video request"}
	}
	workingLease := WorkingLeaseFromContext(ctx)
	docEstimate := int64(len(body)) + int64(len(readerToolDefinition)) + 512
	if workingLease != nil {
		if err := workingLease.SetDocBytes(docEstimate); err != nil {
			return nil, VideoFailure(ctx, err)
		}
		defer func() {
			// Retain turnPayloadHeld on success so the final response bytes stay
			// accounted until the caller finishes writing them and releases the lease.
			if errRun != nil {
				_ = workingLease.SetTurnPayloadBytes(0)
			}
			_ = workingLease.SetDocBytes(0)
		}()
	}

	docBytes := append([]byte(nil), body...)
	parsedBody := gjson.ParseBytes(docBytes)
	for i, m := range parsedBody.Get("input").Array() {
		for j, p := range m.Get("content").Array() {
			if p.Get("type").String() == "input_video_reference" {
				var err error
				docBytes, err = sjson.SetBytes(docBytes, fmt.Sprintf("input.%d.content.%d", i, j), map[string]string{
					"type": "input_text",
					"text": "[Attached video: use video_read to inspect it before answering.]",
				})
				if err != nil {
					return nil, err
				}
			}
		}
	}
	var err error
	docBytes, err = sjson.SetRawBytes(docBytes, "tools", []byte(readerToolDefinition))
	if err != nil {
		return nil, err
	}
	docBytes, err = sjson.SetBytes(docBytes, "parallel_tool_calls", false)
	if err != nil {
		return nil, err
	}
	docBytes, err = sjson.SetBytes(docBytes, "tool_choice", map[string]string{"type": "function", "name": "video_read"})
	if err != nil {
		return nil, err
	}
	docBytes, err = ensureDocReasoningIncludeBytes(docBytes)
	if err != nil {
		return nil, err
	}

	turn := &Turn{viewer: v}
	defer func() {
		if errRun != nil {
			errRun = VideoFailure(ctx, errRun)
		}
	}()

	// Sum every numeric usage field, including nested details such as
	// cached_tokens and reasoning_tokens, across all inference rounds.
	totals := map[string]int64{}
	var reads []map[string]any
	var frameBytes int
	for round := 0; round < MaxInferenceTurns; round++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if workingLease != nil {
			if err := workingLease.SetTurnPayloadBytes(docEstimate); err != nil {
				return nil, err
			}
		}
		turnPayload := append([]byte(nil), docBytes...)
		if int64(len(turnPayload)) > docEstimate {
			docEstimate = int64(len(turnPayload))
		}
		if workingLease != nil {
			if err := workingLease.SetTurnPayloadBytes(int64(len(turnPayload))); err != nil {
				return nil, err
			}
		}
		response, errInfer := infer(turnPayload, turn)
		if workingLease != nil {
			_ = workingLease.SetTurnPayloadBytes(0)
		}
		if errInfer != nil {
			return nil, errInfer
		}
		if turn.ref == "" {
			return nil, TurnError{reason: "video inference skipped upload validation"}
		}
		result := gjson.ParseBytes(response)
		accumulateUsageLeaves("", result.Get("usage"), totals, 0)
		turnStatus := strings.ToLower(strings.TrimSpace(result.Get("status").String()))
		if !result.IsObject() || result.Get("error").IsObject() || turnStatus == "failed" || turnStatus == "cancelled" || turnStatus == "canceled" || !result.Get("output").IsArray() {
			return nil, NewPostUploadStatusError(http.StatusBadGateway)
		}

		var call gjson.Result
		for _, item := range result.Get("output").Array() {
			if item.Get("type").String() != "function_call" {
				continue
			}
			if call.Exists() || item.Get("name").String() != "video_read" {
				return nil, NewPostUploadStatusError(http.StatusBadGateway)
			}
			call = item
		}
		if !call.Exists() {
			if round == 0 || !result.Get("output").IsArray() {
				return nil, NewPostUploadStatusError(http.StatusBadGateway)
			}
			if errTerm := validateTerminalTurnResponse(result); errTerm != nil {
				return nil, errTerm
			}
			if workingLease != nil {
				finalEstimate := int64(len(response)) + int64(len(reads)*256) + 512
				if err := workingLease.SetTurnPayloadBytes(finalEstimate); err != nil {
					return nil, err
				}
			}
			finalBytes := append([]byte(nil), response...)
			finalBytes, err = restoreFinalResponseRequestSettings(finalBytes, body)
			if err != nil {
				return nil, err
			}
			if len(totals) > 0 && !result.Get("usage").IsObject() {
				finalBytes, err = sjson.SetRawBytes(finalBytes, "usage", []byte("{}"))
				if err != nil {
					return nil, err
				}
			}
			for _, path := range slices.Sorted(maps.Keys(totals)) {
				finalBytes, err = sjson.SetBytes(finalBytes, "usage."+path, totals[path])
				if err != nil {
					return nil, err
				}
			}
			finalBytes, err = sjson.SetRawBytes(finalBytes, "output", []byte("[]"))
			if err != nil {
				return nil, err
			}
			for _, r := range reads {
				finalBytes, err = sjson.SetBytes(finalBytes, "output.-1", r)
				if err != nil {
					return nil, err
				}
			}
			for _, item := range result.Get("output").Array() {
				finalBytes, err = sjson.SetRawBytes(finalBytes, "output.-1", []byte(item.Raw))
				if err != nil {
					return nil, err
				}
			}
			if workingLease != nil {
				if err := workingLease.SetTurnPayloadBytes(int64(len(finalBytes))); err != nil {
					return nil, err
				}
			}
			return finalBytes, nil
		}

		callStatus := strings.ToLower(strings.TrimSpace(call.Get("status").String()))
		if turnStatus == "incomplete" || callStatus == "incomplete" || callStatus == "failed" || callStatus == "cancelled" || callStatus == "canceled" {
			return nil, NewPostUploadStatusError(http.StatusBadGateway)
		}
		rawArgs := []byte(call.Get("arguments").String())
		if !gjson.ValidBytes(rawArgs) {
			return nil, NewPostUploadStatusError(http.StatusBadGateway)
		}
		args := gjson.ParseBytes(rawArgs)
		start, end, fps := args.Get("start").Float(), args.Get("end").Float(), args.Get("fps").Float()
		callID := call.Get("call_id").String()
		if round == MaxInferenceTurns-1 || callID == "" || args.Get("start").Type != gjson.Number ||
			args.Get("end").Type != gjson.Number || args.Get("fps").Type != gjson.Number ||
			!(start >= 0 && start < end && end <= 36000 && fps >= 0.01 && fps <= 60 && math.Ceil((end-start)*fps-1e-9) <= 12) {
			return nil, NewPostUploadStatusError(http.StatusBadGateway)
		}
		remainingBudget := DefaultMaxTurnFrameBytes - frameBytes
		if remainingBudget <= 0 {
			return nil, NewFrameBudgetExceededError()
		}
		images, errView := v.View(WithFrameByteBudget(ctx, remainingBudget), turn.ref, start, end, fps)
		if round > 0 && len(turn.frames) > 0 && errors.Is(errView, ErrNoVideoFrames) {
			images = nil
			errView = nil
		}
		if errView != nil || len(images) > 12 || (len(images) == 0 && (round == 0 || len(turn.frames) == 0)) {
			return nil, VideoFailure(ctx, errView)
		}
		parts := make([]map[string]string, 0, len(images))
		var batchFrameBytes int64
		for _, img := range images {
			frameBytes += len(img)
			batchFrameBytes += int64(len(img))
			if frameBytes > DefaultMaxTurnFrameBytes {
				return nil, NewFrameBudgetExceededError()
			}
			parts = append(parts, map[string]string{"type": "input_image", "image_url": img})
		}
		if len(images) > 0 {
			if workingLease != nil {
				if err := workingLease.EnsureFramesRetained(int64(frameBytes)); err != nil {
					return nil, err
				}
			}
			if moderate := frameModeratorFromContext(ctx); moderate != nil {
				if errMod := moderate(ctx, images); errMod != nil {
					return nil, VideoFailure(ctx, errMod)
				}
			}
		}
		callOutputMsg := fmt.Sprintf("%d frames follow in order for [%g, %g) seconds at %g fps. %d further reads available.", len(images), start, end, fps, MaxInferenceTurns-2-round)
		if len(images) == 0 {
			callOutputMsg = fmt.Sprintf("0 frames returned for [%g, %g) seconds at %g fps (end of video reached). %d further reads available.", start, end, fps, MaxInferenceTurns-2-round)
		}
		var replayItemsBytes int64
		outputItems := result.Get("output").Array()
		for _, item := range outputItems {
			if item.Get("type").String() == "reasoning" && item.Get("encrypted_content").String() == "" {
				continue
			}
			replayItemsBytes += int64(len(item.Raw)) + 4
		}
		replayGrowth := replayItemsBytes + int64(len(callID)+len(callOutputMsg)+96)
		if len(parts) > 0 {
			replayGrowth += batchFrameBytes + int64(len(parts)*48+64)
		}
		if workingLease != nil {
			if err := workingLease.AddDocBytes(replayGrowth); err != nil {
				return nil, err
			}
		}
		docEstimate += replayGrowth

		turn.frames = append(turn.frames, images...)
		reads = append(reads, map[string]any{
			"type":          "video_read_call",
			"id":            "vrc_" + callID,
			"call_id":       callID,
			"status":        "completed",
			"execution":     "server",
			"start_seconds": start,
			"end_seconds":   end,
			"modalities":    []string{"frames"},
			"frames":        map[string]any{"fps": fps},
		})
		// Replay the completed turn in order under store=false: strip upstream
		// item IDs and keep reasoning items only when encrypted_content is present.
		for _, item := range outputItems {
			if item.Get("type").String() == "reasoning" && item.Get("encrypted_content").String() == "" {
				continue
			}
			replayItem, delErr := sjson.DeleteBytes([]byte(item.Raw), "id")
			if delErr != nil {
				return nil, delErr
			}
			docBytes, err = sjson.SetRawBytes(docBytes, "input.-1", replayItem)
			if err != nil {
				return nil, err
			}
		}
		docBytes, err = sjson.SetBytes(docBytes, "input.-1", map[string]string{
			"type":    "function_call_output",
			"call_id": callID,
			"output":  callOutputMsg,
		})
		if err != nil {
			return nil, err
		}
		if len(parts) > 0 {
			docBytes, err = sjson.SetBytes(docBytes, "input.-1", map[string]any{"role": "user", "content": parts})
			if err != nil {
				return nil, err
			}
		}
		choice := "auto"
		if round == MaxInferenceTurns-2 {
			choice = "none"
		}
		docBytes, err = sjson.SetBytes(docBytes, "tool_choice", choice)
		if err != nil {
			return nil, err
		}
	}
	return nil, NewPostUploadStatusError(http.StatusBadGateway)
}

func restoreFinalResponseRequestSettings(finalBytes []byte, body []byte) ([]byte, error) {
	var err error
	finalBytes, err = sjson.SetRawBytes(finalBytes, "tools", []byte(gjson.GetBytes(body, "tools").Raw))
	if err != nil {
		return nil, err
	}
	parallelToolCalls := true
	if origParallel := gjson.GetBytes(body, "parallel_tool_calls"); isJSONBool(origParallel) {
		parallelToolCalls = origParallel.Bool()
	}
	finalBytes, err = sjson.SetBytes(finalBytes, "parallel_tool_calls", parallelToolCalls)
	if err != nil {
		return nil, err
	}
	if origChoice := gjson.GetBytes(body, "tool_choice"); origChoice.Exists() && origChoice.Type != gjson.Null {
		return sjson.SetRawBytes(finalBytes, "tool_choice", []byte(origChoice.Raw))
	}
	return sjson.SetBytes(finalBytes, "tool_choice", "auto")
}

func validateTerminalTurnResponse(result gjson.Result) error {
	if result.Get("error").IsObject() {
		return NewPostUploadStatusError(http.StatusBadGateway)
	}
	status := strings.ToLower(strings.TrimSpace(result.Get("status").String()))
	switch status {
	case "failed", "cancelled", "canceled":
		return NewPostUploadStatusError(http.StatusBadGateway)
	case "incomplete":
		if len(result.Get("output").Array()) > 0 || result.Get("incomplete_details").IsObject() || hasPositiveUsageLeaf(result.Get("usage"), 0) {
			return nil
		}
		return NewPostUploadStatusError(http.StatusBadGateway)
	default:
		if !OutputHasVisibleProduct(result.Get("output")) {
			return NewPostUploadStatusError(http.StatusBadGateway)
		}
		return nil
	}
}

// OutputHasVisibleProduct reports whether a Responses output array contains
// non-reasoning visible content (message text/refusal or non-reasoning items).
func OutputHasVisibleProduct(output gjson.Result) bool {
	if !output.IsArray() {
		return false
	}
	for _, item := range output.Array() {
		if !item.IsObject() {
			return true
		}
		switch strings.TrimSpace(item.Get("type").String()) {
		case "reasoning":
			continue
		case "message":
			if messageItemHasVisibleText(item) {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func messageItemHasVisibleText(item gjson.Result) bool {
	if text := item.Get("text"); text.Exists() && strings.TrimSpace(text.String()) != "" {
		return true
	}
	content := item.Get("content")
	if !content.Exists() || content.Type == gjson.Null {
		return false
	}
	if content.Type == gjson.String {
		return strings.TrimSpace(content.String()) != ""
	}
	for _, part := range content.Array() {
		switch strings.TrimSpace(part.Get("type").String()) {
		case "output_text", "text":
			if strings.TrimSpace(part.Get("text").String()) != "" {
				return true
			}
		case "refusal":
			if strings.TrimSpace(part.Get("refusal").String()) != "" {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func hasPositiveUsageLeaf(obj gjson.Result, depth int) bool {
	if !obj.IsObject() || depth >= maxUsageAggregationDepth {
		return false
	}
	found := false
	obj.ForEach(func(_, value gjson.Result) bool {
		if value.Type == gjson.Number && value.Int() > 0 {
			found = true
			return false
		}
		if value.IsObject() && hasPositiveUsageLeaf(value, depth+1) {
			found = true
			return false
		}
		return true
	})
	return found
}

func ensureDocReasoningIncludeBytes(docBytes []byte) ([]byte, error) {
	const encrypted = "reasoning.encrypted_content"
	inc := gjson.GetBytes(docBytes, "include")
	if !inc.Exists() || inc.Type == gjson.Null {
		return sjson.SetBytes(docBytes, "include", []string{encrypted})
	}
	if !inc.IsArray() {
		return docBytes, nil
	}
	for _, item := range inc.Array() {
		if item.String() == encrypted {
			return docBytes, nil
		}
	}
	return sjson.SetBytes(docBytes, "include.-1", encrypted)
}

func accumulateUsageLeaves(prefix string, obj gjson.Result, totals map[string]int64, depth int) {
	if !obj.IsObject() || depth >= maxUsageAggregationDepth {
		return
	}
	obj.ForEach(func(key, value gjson.Result) bool {
		name := strings.TrimSpace(key.String())
		if name == "" || strings.ContainsAny(name, ".\\*?#:@|") {
			return true
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		if value.Type == gjson.Number {
			totals[path] += value.Int()
			return true
		}
		if value.IsObject() {
			accumulateUsageLeaves(path, value, totals, depth+1)
		}
		return true
	})
}
