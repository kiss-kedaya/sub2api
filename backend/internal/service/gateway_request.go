package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ErrDuplicateModelField is returned when the request body declares the
// top-level "model" field more than once. Route selection and billing read the
// first value while a last-wins JSON decoder would forward the second, so a
// duplicate lets the upstream model diverge from the billed model.
var ErrDuplicateModelField = errors.New("duplicate model field in request body")

// MaxGatewayModelNameLength bounds inbound model identifiers accepted at gateway
// ingress to prevent unbounded string retention across billing warnings, logs,
// and per-model caches.
const MaxGatewayModelNameLength = 256

// ErrModelNameTooLong is returned when an inbound request specifies a model
// name exceeding MaxGatewayModelNameLength bytes.
var ErrModelNameTooLong = errors.New("model name exceeds maximum length of 256 bytes")

// hasDuplicateTopLevelKey reports whether the top-level JSON object declares key
// more than once (case-insensitively). Reuses the already-parsed gjson view, so
// it costs no extra decode on the hot path.
func hasDuplicateTopLevelKey(jsonStr, key string) bool {
	seen := 0
	gjson.Parse(jsonStr).ForEach(func(k, _ gjson.Result) bool {
		if strings.EqualFold(k.String(), key) {
			seen++
		}
		return seen < 2
	})
	return seen > 1
}

var (
	// 这些字节模式用于 fast-path 判断，避免每次 []byte("...") 产生临时分配。
	patternTypeThinking         = []byte(`"type":"thinking"`)
	patternTypeThinkingSpaced   = []byte(`"type": "thinking"`)
	patternTypeRedactedThinking = []byte(`"type":"redacted_thinking"`)
	patternTypeRedactedSpaced   = []byte(`"type": "redacted_thinking"`)

	patternThinkingField       = []byte(`"thinking":`)
	patternThinkingFieldSpaced = []byte(`"thinking" :`)

	patternEmptyContent       = []byte(`"content":[]`)
	patternEmptyContentSpaced = []byte(`"content": []`)
	patternEmptyContentSp1    = []byte(`"content" : []`)
	patternEmptyContentSp2    = []byte(`"content" :[]`)

	// Fast-path patterns for empty text blocks: {"type":"text","text":""}
	patternEmptyText       = []byte(`"text":""`)
	patternEmptyTextSpaced = []byte(`"text": ""`)
	patternEmptyTextSp1    = []byte(`"text" : ""`)
	patternEmptyTextSp2    = []byte(`"text" :""`)

	sessionUserAgentProductPattern = regexp.MustCompile(`([A-Za-z0-9._-]+)/[A-Za-z0-9._-]+`)
	sessionUserAgentVersionPattern = regexp.MustCompile(`\bv?\d+(?:\.\d+){1,3}\b`)
)

// SessionContext 粘性会话上下文，用于区分不同来源的请求。
// 仅在 GenerateSessionHash 第 3 级 fallback（消息内容 hash）时混入，
// 避免不同用户发送相同消息产生相同 hash 导致账号集中。
type SessionContext struct {
	ClientIP        string
	UserAgent       string
	APIKeyID        int64
	HeaderSessionID string
}

type jsonRange struct {
	start int        // 原始请求体中的起始偏移（闭区间）
	end   int        // 原始请求体中的结束偏移（开区间）
	kind  gjson.Type // JSON 值类型，用于调用方做轻量分支
}

type RequestBodyRef struct {
	data []byte
}

func NewRequestBodyRef(data []byte) *RequestBodyRef {
	return &RequestBodyRef{data: data}
}

func (b *RequestBodyRef) Bytes() []byte {
	if b == nil {
		return nil
	}
	return b.data
}

func (b *RequestBodyRef) Len() int {
	if b == nil {
		return 0
	}
	return len(b.data)
}

func (b *RequestBodyRef) Replace(data []byte) {
	if b == nil {
		return
	}
	b.data = data
}

func missingJSONRange() jsonRange {
	return jsonRange{start: -1, end: -1}
}

func rangeFromResult(r gjson.Result) jsonRange {
	if r.Raw == "" || r.Index <= 0 {
		return missingJSONRange()
	}
	end := r.Index + len(r.Raw)
	if end < r.Index {
		return missingJSONRange()
	}
	return jsonRange{start: r.Index, end: end, kind: r.Type}
}

func (r jsonRange) exists() bool {
	return r.start >= 0 && r.end >= r.start
}

// clearGatewayRequestDerivedState 清空绑定当前 body 的轻量派生字段，防止 ReplaceBody 后读到旧值。
func clearGatewayRequestDerivedState(parsed *ParsedRequest) {
	if parsed == nil {
		return
	}
	parsed.Model = ""
	parsed.Stream = false
	parsed.MetadataUserID = ""
	parsed.HasSystem = false
	parsed.ThinkingEnabled = false
	parsed.OutputEffort = ""
	parsed.Speed = ""
	parsed.MaxTokens = 0
	parsed.systemRange = missingJSONRange()
	parsed.messagesRange = missingJSONRange()
	parsed.inputRange = missingJSONRange()
}

func clearGatewayRequestRanges(parsed *ParsedRequest) {
	if parsed == nil {
		return
	}
	parsed.HasSystem = false
	parsed.systemRange = missingJSONRange()
	parsed.messagesRange = missingJSONRange()
	parsed.inputRange = missingJSONRange()
}

// gatewayBodyView is everything parseGatewayRequestCurrentBody derives from one
// body: the scalars and the three raw ranges. A ParsedRequest keeps the view of the
// last body it parsed successfully, so that ReplaceBody / CloneForBody called with
// byte-identical content restore it instead of validating and scanning the whole
// body again. A no-op rewrite hands the very same bytes back, and one Anthropic
// forward does that a dozen times (profile: 87% of parseGatewayRequestCurrentBody).
//
// Restoring is exactly what re-parsing would do: the parse is a pure function of
// (bytes, protocol), including the [1m] model rewrite, which is idempotent (the view
// records the body AFTER that rewrite). The view is only created by a successful parse,
// is dropped before every parse (a failed parse leaves none, so the same bad body is
// validated again and fails again), and remembers the slice it was derived from, so
// writing Body directly cannot revive a stale view.
//
// Same slice means same bytes: slices handed around the gateway are never modified in
// place (the contract RequestBodyTop already depends on, guarded by
// TestRequestBodyTopContractNoInPlaceBodyRewrites). A different slice with the same
// content is compared byte for byte, which does not rely on that.
type gatewayBodyView struct {
	body     []byte // the exact bytes the fields below were derived from; empty means no view
	protocol string

	model           string
	stream          bool
	metadataUserID  string
	hasSystem       bool
	thinkingEnabled bool
	outputEffort    string
	speed           string
	maxTokens       int
	systemRange     jsonRange
	messagesRange   jsonRange
	inputRange      jsonRange
}

// captureBodyView records the view of the body parsed last. Call it only after a
// successful parse, with the final (post-normalization) body in parsed.Body.
func (p *ParsedRequest) captureBodyView() {
	p.view = gatewayBodyView{
		body:            p.Body.Bytes(),
		protocol:        p.protocol,
		model:           p.Model,
		stream:          p.Stream,
		metadataUserID:  p.MetadataUserID,
		hasSystem:       p.HasSystem,
		thinkingEnabled: p.ThinkingEnabled,
		outputEffort:    p.OutputEffort,
		speed:           p.Speed,
		maxTokens:       p.MaxTokens,
		systemRange:     p.systemRange,
		messagesRange:   p.messagesRange,
		inputRange:      p.inputRange,
	}
}

// reuseBodyView restores the derived fields from the view when the current Body is
// byte-identical to the body the view was derived from. It reports whether it did.
func (p *ParsedRequest) reuseBodyView(protocol string) bool {
	v := &p.view
	body := p.Body.Bytes()
	if len(v.body) == 0 || v.protocol != protocol || !sameBodyBytes(v.body, body) {
		return false
	}
	p.protocol = protocol
	p.Model = v.model
	p.Stream = v.stream
	p.MetadataUserID = v.metadataUserID
	p.HasSystem = v.hasSystem
	p.ThinkingEnabled = v.thinkingEnabled
	p.OutputEffort = v.outputEffort
	p.Speed = v.speed
	p.MaxTokens = v.maxTokens
	p.systemRange = v.systemRange
	p.messagesRange = v.messagesRange
	p.inputRange = v.inputRange
	// Same bytes, possibly another array: follow the current slice so the view does
	// not keep the old one alive.
	v.body = body
	return true
}

// sameBodyBytes reports whether a and b hold the same bytes: the same slice (data pointer and length,
// the identity RequestBodyTop keys on) or equal content.
func sameBodyBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 || unsafe.SliceData(a) == unsafe.SliceData(b) {
		return true
	}
	return bytes.Equal(a, b)
}

func setGatewayRequestRanges(parsed *ParsedRequest, protocol string, jsonStr string) {
	if parsed == nil {
		return
	}
	switch protocol {
	case domain.PlatformGemini:
		if sysParts := gjson.Get(jsonStr, "systemInstruction.parts"); sysParts.Exists() && sysParts.IsArray() {
			parsed.systemRange = rangeFromResult(sysParts)
		}
		if contents := gjson.Get(jsonStr, "contents"); contents.Exists() && contents.IsArray() {
			parsed.messagesRange = rangeFromResult(contents)
		}
	default:
		if sys := gjson.Get(jsonStr, "system"); sys.Exists() {
			parsed.HasSystem = true
			parsed.systemRange = rangeFromResult(sys)
		}
		if msgs := gjson.Get(jsonStr, "messages"); msgs.Exists() && msgs.IsArray() {
			parsed.messagesRange = rangeFromResult(msgs)
		}
		if protocol == "responses" {
			if input := gjson.Get(jsonStr, "input"); input.Exists() {
				parsed.inputRange = rangeFromResult(input)
			}
		}
	}
}

const claudeCodeLongContextModelSuffix = "[1m]"

// Claude Code treats [1m] as a client-side context selector and normally removes it
// before provider requests. Normalize leaked suffixes, including its duplicated form.
//
// NormalizeClaudeCodeLongContextModel 剥掉 Claude Code 的 [1m] 上下文选择后缀。
//
// Claude Code 把它当成客户端语法，正常情况下自己会剥；但它也会出现在手动
// /model 输入的模型名里，直接送到上游就是 404/400。OpenAI 兼容入口
// （OpenAIGatewayHandler.Messages）不经过 ParseGatewayRequest，必须显式调用
// 这里，否则 gpt-6-astra[1M] 会被当成一个不存在的模型名。
func NormalizeClaudeCodeLongContextModel(model string) string {
	return normalizeClaudeCodeLongContextModel(model)
}

func normalizeClaudeCodeLongContextModel(model string) string {
	for len(model) > len(claudeCodeLongContextModelSuffix) &&
		strings.EqualFold(model[len(model)-len(claudeCodeLongContextModelSuffix):], claudeCodeLongContextModelSuffix) {
		model = model[:len(model)-len(claudeCodeLongContextModelSuffix)]
	}
	return model
}

// parseGatewayRequestCurrentBody 只做标量和 raw range 轻量解析，不恢复 system/messages 对象图。
func parseGatewayRequestCurrentBody(parsed *ParsedRequest, protocol string) error {
	if parsed == nil || parsed.Body == nil {
		return fmt.Errorf("empty request body")
	}
	// Whatever view the previous body had is void from here on; a view is only
	// recorded once this parse has succeeded.
	parsed.view = gatewayBodyView{}

	bodyBytes := parsed.Body.Bytes()
	// Keep the hard JSON validity gate: callers rely on rejecting malformed
	// or over-nested bodies before any downstream rewrite runs. validJSON is
	// bounded iterative RFC 8259 SWAR validation (never fall back to recursive
	// gjson.ValidBytes, which can stack-overflow on deeply nested payloads).
	if !validJSON(bodyBytes) {
		return DescribeInvalidJSON(bodyBytes)
	}
	clearGatewayRequestDerivedState(parsed)
	parsed.protocol = protocol

	// Single pass: one walk over the byte stream collects every hot-path field.
	// The previous code ran nine gjson.Get calls plus three range lookups over
	// the same body, each rescanning from the start (gjson.parseSquash measured
	// at 27% of CPU in an online profile).
	scan, err := scanGatewayRequestTopLevel(bodyBytes)
	if err != nil {
		return DescribeInvalidJSON(bodyBytes)
	}
	if scan.modelKeyCount > 1 {
		return ErrDuplicateModelField
	}

	rewritten := false
	if scan.modelSet {
		if scan.modelType != '"' {
			return fmt.Errorf("invalid model field type")
		}
		if len(scan.modelRaw) > MaxGatewayModelNameLength*6+2 {
			return ErrModelNameTooLong
		}
		parsed.Model = rawJSONString(scan.modelRaw)
		if len(parsed.Model) > MaxGatewayModelNameLength {
			return ErrModelNameTooLong
		}
		if protocol == domain.PlatformAnthropic {
			normalizedModel := normalizeClaudeCodeLongContextModel(parsed.Model)
			if normalizedModel != parsed.Model {
				normalizedBody, err := sjson.SetBytes(bodyBytes, "model", normalizedModel)
				if err != nil {
					return fmt.Errorf("normalize model field: %w", err)
				}
				parsed.Body.Replace(normalizedBody)
				bodyBytes = normalizedBody
				parsed.Model = normalizedModel
				rewritten = true
				// 模型名改写会改变字节偏移，range 必须基于新 body 重算。
				if scan, err = scanGatewayRequestTopLevel(bodyBytes); err != nil {
					return DescribeInvalidJSON(bodyBytes)
				}
			}
		}
	}

	if scan.streamSet {
		if !rawJSONBool(scan.streamRaw) && !rawJSONFalse(scan.streamRaw) {
			return fmt.Errorf("invalid stream field type")
		}
		parsed.Stream = rawJSONBool(scan.streamRaw)
	}

	parsed.MetadataUserID = rawJSONSubString(scan.metadataRaw, "user_id")

	thinkingType := rawJSONSubString(scan.thinkingRaw, "type")
	parsed.ThinkingEnabled = thinkingType == "enabled" || thinkingType == "adaptive"

	parsed.OutputEffort = strings.TrimSpace(rawJSONSubString(scan.outputConfigRaw, "effort"))
	if protocol == domain.PlatformAnthropic {
		parsed.Speed = strings.ToLower(strings.TrimSpace(rawJSONScalarString(scan.speedRaw)))
	}

	if f, ok := rawJSONNumber(scan.maxTokensRaw); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) && f == math.Trunc(f) &&
			f <= float64(math.MaxInt) && f >= float64(math.MinInt) {
			parsed.MaxTokens = int(f)
		}
	}

	applyGatewayRequestRanges(parsed, protocol, scan)
	// A view has to be what parsing these exact bytes would give. A parse that rewrote the body
	// (the [1m] suffix) is not: Model was read before the rewrite, and sjson writes invalid UTF-8
	// back as U+FFFD, so parsing the rewritten bytes again reads another Model. No view then; the
	// next ReplaceBody / CloneForBody of those bytes parses them in full, and records a view of
	// that parse.
	if !rewritten {
		parsed.captureBodyView()
	}
	return nil
}

// applyGatewayRequestRanges 把扫描结果里的 raw range 落到 ParsedRequest。
func applyGatewayRequestRanges(parsed *ParsedRequest, protocol string, scan gatewayTopLevelScan) {
	if parsed == nil {
		return
	}
	if protocol == domain.PlatformGemini {
		parsed.systemRange = scan.geminiPartsRaw
		parsed.messagesRange = scan.contentsRaw
		return
	}
	parsed.HasSystem = scan.hasSystem
	parsed.systemRange = scan.systemRaw
	parsed.messagesRange = scan.messagesRaw
	if protocol == "responses" {
		parsed.inputRange = scan.inputRaw
	}
}

// refreshGatewayRequestRanges brings the derived fields of parsed in line with its
// current Body. When Body is byte-identical to the body of the last successful
// parse, that parse's result is restored instead of validating and scanning again.
// Every other body, including every body that differs by a single byte, takes the
// full parse (validity gate included).
func refreshGatewayRequestRanges(parsed *ParsedRequest, protocol string) error {
	if parsed != nil && parsed.reuseBodyView(protocol) {
		return nil
	}
	return parseGatewayRequestCurrentBody(parsed, protocol)
}

// DescribeInvalidJSON returns a diagnostic error for a request body that
// failed JSON validation. It re-parses with encoding/json (failure path only)
// to pinpoint the first offending byte, so operators can distinguish genuinely
// invalid JSON from a truncated / partially consumed body. The error carries
// only length/offset/character information — never body content — so callers
// may safely wrap or log it.
func DescribeInvalidJSON(body []byte) error {
	var raw json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) {
			return fmt.Errorf("invalid json (len=%d, offset=%d): %s", len(body), syntaxErr.Offset, syntaxErr.Error())
		}
		return fmt.Errorf("invalid json (len=%d): %w", len(body), err)
	}
	// gjson rejected the body but encoding/json accepted it (divergent edge
	// cases, e.g. certain malformed UTF-8 sequences); report the basics.
	return fmt.Errorf("invalid json (len=%d)", len(body))
}

// ParsedRequest 保存网关请求的预解析结果
//
// 性能优化说明：
// 原实现在多个位置重复解析请求体（Handler、Service 各解析一次）：
// 1. gateway_handler.go 解析获取 model 和 stream
// 2. gateway_service.go 再次解析获取 system、messages、metadata
// 3. GenerateSessionHash 又一次解析获取会话哈希所需字段
//
// 新实现一次解析，多处复用：
// 1. 在 Handler 层统一调用 ParseGatewayRequest 一次性解析
// 2. 将解析结果 ParsedRequest 传递给 Service 层
// 3. 避免重复 json.Unmarshal，减少 CPU 和内存开销
type ParsedRequest struct {
	Body            *RequestBodyRef // 原始请求体引用（保留用于转发）；替换内容请走 ReplaceBody
	Model           string          // 请求的模型名称
	Stream          bool            // 是否为流式请求
	MetadataUserID  string          // metadata.user_id（用于会话亲和）
	HasSystem       bool            // 是否包含 system 字段（包含 null 也视为显式传入）
	ThinkingEnabled bool            // 是否开启 thinking（部分平台会影响最终模型名）
	OutputEffort    string          // output_config.effort（Claude API 的推理强度控制）
	Speed           string          // Anthropic speed（当前可计费值为 "fast"）
	MaxTokens       int             // max_tokens 值（用于探测请求拦截）
	SessionContext  *SessionContext // 可选：请求上下文区分因子（nil 时行为不变）

	protocol      string          // 当前 Body 的协议格式，用于 Body 替换后刷新 raw range
	systemRange   jsonRange       // system/systemInstruction.parts 的 raw JSON 范围，绑定 Body 当前内容
	messagesRange jsonRange       // messages/contents 的 raw JSON 范围，绑定 Body 当前内容
	inputRange    jsonRange       // Responses API input 的 raw JSON 范围，绑定 Body 当前内容
	view          gatewayBodyView // 上一次成功解析的结果，Body 字节不变时 ReplaceBody/CloneForBody 直接复用

	// GroupID 请求所属分组 ID（来自 API Key）
	GroupID *int64

	// OnUpstreamAccepted 上游接受请求后立即调用（用于提前释放串行锁）
	// 流式请求在收到 2xx 响应头后调用，避免持锁等流完成
	OnUpstreamAccepted func()
}

// NormalizeSessionUserAgent reduces UA noise for sticky-session and digest hashing.
// It preserves the set of product names from Product/Version tokens while
// discarding version-only changes and incidental comments.
func NormalizeSessionUserAgent(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	matches := sessionUserAgentProductPattern.FindAllStringSubmatch(raw, -1)
	if len(matches) == 0 {
		return normalizeSessionUserAgentFallback(raw)
	}

	products := make([]string, 0, len(matches))
	seen := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		product := strings.ToLower(strings.TrimSpace(match[1]))
		if product == "" {
			continue
		}
		if _, exists := seen[product]; exists {
			continue
		}
		seen[product] = struct{}{}
		products = append(products, product)
	}
	if len(products) == 0 {
		return normalizeSessionUserAgentFallback(raw)
	}
	sort.Strings(products)
	return strings.Join(products, "+")
}

func normalizeSessionUserAgentFallback(raw string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(raw), " "))
	normalized = sessionUserAgentVersionPattern.ReplaceAllString(normalized, "")
	return strings.Join(strings.Fields(normalized), " ")
}

// ParseGatewayRequest 解析网关请求体并返回结构化结果。
// protocol 指定请求协议格式（domain.PlatformAnthropic / domain.PlatformGemini），
// 不同协议使用不同的 system/messages 字段名。
func ParseGatewayRequest(body *RequestBodyRef, protocol string) (*ParsedRequest, error) {
	parsed := &ParsedRequest{Body: body}
	if err := parseGatewayRequestCurrentBody(parsed, protocol); err != nil {
		return nil, err
	}
	return parsed, nil
}

func (p *ParsedRequest) raw(r jsonRange) []byte {
	if p == nil || p.Body == nil || !r.exists() {
		return nil
	}
	body := p.Body.Bytes()
	if r.end > len(body) {
		return nil
	}
	return body[r.start:r.end]
}

func (p *ParsedRequest) SystemRaw() []byte {
	return p.raw(p.systemRange)
}

func (p *ParsedRequest) MessagesRaw() []byte {
	return p.raw(p.messagesRange)
}

func (p *ParsedRequest) InputRaw() []byte {
	return p.raw(p.inputRange)
}

func (p *ParsedRequest) DecodeSystem(dst any) error {
	raw := p.SystemRaw()
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func (p *ParsedRequest) DecodeMessages(dst any) error {
	raw := p.MessagesRaw()
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func (p *ParsedRequest) SystemValue() (any, bool) {
	raw := p.SystemRaw()
	if len(raw) == 0 {
		return nil, false
	}
	var system any
	if err := json.Unmarshal(raw, &system); err != nil {
		return nil, false
	}
	return system, true
}

// CloneForBody 为单次账号尝试创建独立 body 视图，避免 failover 复用已改写的 ParsedRequest。
// body 与 p 上次成功解析的字节完全相同时（failover 循环里的常态）直接带走解析结果，
// 不再整段校验/重扫；其余 body 照旧完整解析。
func (p *ParsedRequest) CloneForBody(body []byte) (*ParsedRequest, error) {
	if p == nil {
		return nil, fmt.Errorf("parse request: empty request")
	}
	clone := *p
	clone.Body = NewRequestBodyRef(body)
	clone.OnUpstreamAccepted = nil
	if err := refreshGatewayRequestRanges(&clone, clone.protocol); err != nil {
		return nil, err
	}
	return &clone, nil
}

// ReplaceBody 统一刷新当前 body 和 raw range，保证后续 helper 读取的是最新请求体。
// data 与上次成功解析的字节完全相同时（空操作改写原样返回同一个切片）直接复用解析结果，
// 派生字段照样被恢复成该 body 的解析值；其余 data 完整解析（有效性校验照旧）。
func (p *ParsedRequest) ReplaceBody(data []byte) error {
	if p == nil {
		return fmt.Errorf("parse request: empty request")
	}
	if p.Body == nil {
		p.Body = NewRequestBodyRef(data)
	} else {
		p.Body.Replace(data)
	}
	if err := refreshGatewayRequestRanges(p, p.protocol); err != nil {
		clearGatewayRequestRanges(p)
		return err
	}
	return nil
}

// ReleaseBody clears both Body and the cached gatewayBodyView slice while
// cloning retained scalar string fields so no backing array of the request
// body remains pinned during active streaming.
func (p *ParsedRequest) ReleaseBody() {
	if p == nil {
		return
	}
	p.Model = strings.Clone(p.Model)
	p.MetadataUserID = strings.Clone(p.MetadataUserID)
	p.OutputEffort = strings.Clone(p.OutputEffort)
	p.Speed = strings.Clone(p.Speed)
	if p.Body != nil {
		p.Body.Replace(nil)
	}
	p.view = gatewayBodyView{}
}

// sliceRawFromBody 返回 Result.Raw 对应的原始字节切片。
// 优先使用 Result.Index 直接从 body 切片，避免对大字段（如 messages）产生额外拷贝。
// 当 Index 不可用时，退化为复制（理论上极少发生）。
func sliceRawFromBody(body []byte, r gjson.Result) []byte {
	if r.Index > 0 {
		end := r.Index + len(r.Raw)
		if end <= len(body) {
			return body[r.Index:end]
		}
	}
	// fallback: 不影响正确性，但会产生一次拷贝
	return []byte(r.Raw)
}

// stripEmptyTextBlocksFromSlice removes empty text blocks from a content slice (including nested tool_result content).
// Returns (cleaned slice, true) if any blocks were removed, or (original, false) if unchanged.
func stripEmptyTextBlocksFromSlice(blocks []any) ([]any, bool) {
	var result []any
	changed := false
	for i, block := range blocks {
		blockMap, ok := block.(map[string]any)
		if !ok {
			if result != nil {
				result = append(result, block)
			}
			continue
		}
		blockType, _ := blockMap["type"].(string)

		// Strip empty text blocks
		if blockType == "text" {
			if txt, _ := blockMap["text"].(string); txt == "" {
				if result == nil {
					result = make([]any, 0, len(blocks))
					result = append(result, blocks[:i]...)
				}
				changed = true
				continue
			}
		}

		// Recurse into tool_result nested content
		if blockType == "tool_result" {
			if nestedContent, ok := blockMap["content"].([]any); ok {
				if cleaned, nestedChanged := stripEmptyTextBlocksFromSlice(nestedContent); nestedChanged {
					if result == nil {
						result = make([]any, 0, len(blocks))
						result = append(result, blocks[:i]...)
					}
					changed = true
					blockCopy := make(map[string]any, len(blockMap))
					for k, v := range blockMap {
						blockCopy[k] = v
					}
					blockCopy["content"] = cleaned
					result = append(result, blockCopy)
					continue
				}
			}
		}

		if result != nil {
			result = append(result, block)
		}
	}
	if !changed {
		return blocks, false
	}
	return result, true
}

// containsEmptyTextMember reports whether body contains an empty text member in one of the four
// spellings the old pre-filter listed, `"text":""`, `"text": ""`, `"text" : ""` and `"text" :""`
// (one optional space before the colon, one after). It has the truth value of four bytes.Contains
// calls, but those start every search at a quote, the commonest byte of a JSON body, so bytes.Index
// spends its time restarting; here the search runs on the 'x' of "text", which in a request is
// mostly the 'x' of "text" itself, and looks at the bytes around each one. A body that is full of
// 'x' (hex, a padded string) would make that slower than the plain searches, so after enough misses
// at a high enough rate the rest of the body goes to them.
func containsEmptyTextMember(body []byte) bool {
	misses := 0
	for off := 0; ; {
		i := bytes.IndexByte(body[off:], 'x')
		if i < 0 {
			return false
		}
		x := off + i
		off = x + 1
		if emptyTextMemberAround(body, x) {
			return true
		}
		// more than one miss per 64 bytes scanned: the anchor is not skipping anything
		if misses++; misses >= 64 && misses > off>>6 {
			// a match not yet looked at has its 'x' at off or later, so it starts at off-3 or later
			return containsEmptyTextMemberPlain(body[off-3:])
		}
	}
}

// emptyTextMemberAround: is the 'x' at body[x] the one of an empty `"text"` member?
func emptyTextMemberAround(body []byte, x int) bool {
	// the key is "text": quote, t, e, x, t, quote
	if x < 3 || x+3 > len(body) || string(body[x-3:x+3]) != `"text"` {
		return false
	}
	j := x + 3
	if j < len(body) && body[j] == ' ' {
		j++
	}
	if j >= len(body) || body[j] != ':' {
		return false
	}
	j++
	if j < len(body) && body[j] == ' ' {
		j++
	}
	return j+1 < len(body) && body[j] == '"' && body[j+1] == '"'
}

// containsEmptyTextMemberPlain is the four-search form containsEmptyTextMember stands for.
func containsEmptyTextMemberPlain(body []byte) bool {
	return bytes.Contains(body, patternEmptyText) ||
		bytes.Contains(body, patternEmptyTextSpaced) ||
		bytes.Contains(body, patternEmptyTextSp1) ||
		bytes.Contains(body, patternEmptyTextSp2)
}

// StripEmptyTextBlocks removes empty text blocks from the request body (including nested tool_result content).
// This is a lightweight pre-filter for the initial request path to prevent upstream 400 errors.
// Returns the original body unchanged if no empty text blocks are found.
func StripEmptyTextBlocks(body []byte) []byte {
	// Fast path: check if body contains empty text patterns
	if !containsEmptyTextMember(body) {
		return body
	}

	jsonStr := *(*string)(unsafe.Pointer(&body))
	msgsRes := gjson.Get(jsonStr, "messages")
	if !msgsRes.Exists() || !msgsRes.IsArray() {
		return body
	}

	var messages []any
	if err := decodeOpenAIJSONUseNumber(sliceRawFromBody(body, msgsRes), &messages); err != nil {
		return body
	}

	modified := false
	for _, msg := range messages {
		msgMap, ok := msg.(map[string]any)
		if !ok {
			continue
		}
		content, ok := msgMap["content"].([]any)
		if !ok {
			continue
		}
		if cleaned, changed := stripEmptyTextBlocksFromSlice(content); changed {
			modified = true
			msgMap["content"] = cleaned
		}
	}

	if !modified {
		return body
	}

	msgsBytes, err := json.Marshal(messages)
	if err != nil {
		return body
	}
	out, err := sjson.SetRawBytes(body, "messages", msgsBytes)
	if err != nil {
		return body
	}
	return out
}

// FilterThinkingBlocks removes thinking blocks from request body
// Returns filtered body or original body if filtering fails (fail-safe)
// This prevents 400 errors from invalid thinking block signatures.
//
// mappedModel 是「实际发给上游的模型 ID」(after account model mapping)，用于按
// 协议族分流。仅 anthropic-strict 走原过滤逻辑；passback-required 与 unknown
// 一律保留全部 thinking block，避免误伤第三方兼容上游
// (DeepSeek `/anthropic`、Kimi `/coding`、GLM、Moonshot 等)，详见
// .pensieve/short-term/knowledge/thinking-block-filter-third-party-upstream-inversion/。
//
// 策略 (anthropic-strict only)：
//   - 当 thinking.type 不是 "enabled"/"adaptive"：移除所有 thinking 相关块
//   - 当 thinking.type 是 "enabled"/"adaptive"：仅移除缺失/无效 signature 的 thinking 块（避免 400）
//     (blocks with missing/empty/dummy signatures that would cause 400 errors)
func FilterThinkingBlocks(body []byte, mappedModel string) []byte {
	if !ShouldPreFilterThinkingBlocks(mappedModel) {
		return body
	}
	return filterThinkingBlocksInternal(body, false)
}

// FilterThinkingBlocksForRetry strips thinking-related constructs for retry scenarios.
//
// Why:
//   - Upstreams may reject historical `thinking`/`redacted_thinking` blocks due to invalid/missing signatures.
//   - Anthropic extended thinking has a structural constraint: when top-level `thinking` is enabled and the
//     final message is an assistant prefill, the assistant content must start with a thinking block.
//   - If we remove thinking blocks but keep top-level `thinking` enabled, we can trigger:
//     "Expected `thinking` or `redacted_thinking`, but found `text`"
//
// Strategy (B: preserve content as text):
//   - Disable top-level `thinking` (remove `thinking` field).
//   - Convert `thinking` blocks to `text` blocks (preserve the thinking content).
//   - Remove `redacted_thinking` blocks (cannot be converted to text).
//   - Ensure no message ends up with empty content.
//
// mappedModel 用于按协议族分流：仅 anthropic-strict 执行上述变形；
// passback-required (DeepSeek/Kimi/GLM 等) 与 unknown 一律返回原 body，
// 因为这类上游的契约就是「thinking block 原样回传」（或我们不了解），
// retry 任何变形都不会修好 400，反而破坏契约。详见 thinking_protocol.go。
func FilterThinkingBlocksForRetry(body []byte, mappedModel string) []byte {
	// 仅 anthropic-strict 走整流；passback-required 与 unknown 都返回原 body。
	if !ShouldApplyRetryFilters(mappedModel) {
		return body
	}

	hasThinkingContent := bytes.Contains(body, patternTypeThinking) ||
		bytes.Contains(body, patternTypeThinkingSpaced) ||
		bytes.Contains(body, patternTypeRedactedThinking) ||
		bytes.Contains(body, patternTypeRedactedSpaced) ||
		bytes.Contains(body, patternThinkingField) ||
		bytes.Contains(body, patternThinkingFieldSpaced)

	// Also check for empty content arrays and empty text blocks that need fixing.
	// Note: This is a heuristic check; the actual empty content handling is done below.
	hasEmptyContent := bytes.Contains(body, patternEmptyContent) ||
		bytes.Contains(body, patternEmptyContentSpaced) ||
		bytes.Contains(body, patternEmptyContentSp1) ||
		bytes.Contains(body, patternEmptyContentSp2)

	// Check for empty text blocks: {"type":"text","text":""}
	// These cause upstream 400: "text content blocks must be non-empty"
	hasEmptyTextBlock := containsEmptyTextMember(body)

	// Fast path: nothing to process
	if !hasThinkingContent && !hasEmptyContent && !hasEmptyTextBlock {
		return body
	}

	// 尽量避免把整个 body Unmarshal 成 map（会产生大量 map/接口分配）。
	// 这里先用 gjson 把 messages 子树摘出来，后续只对 messages 做 Unmarshal/Marshal。
	jsonStr := *(*string)(unsafe.Pointer(&body))
	msgsRes := gjson.Get(jsonStr, "messages")
	if !msgsRes.Exists() || !msgsRes.IsArray() {
		return body
	}

	// Fast path：只需要删除顶层 thinking，不需要改 messages。
	// 注意：patternThinkingField 可能来自嵌套字段（如 tool_use.input.thinking），因此必须用 gjson 判断顶层字段是否存在。
	containsThinkingBlocks := bytes.Contains(body, patternTypeThinking) ||
		bytes.Contains(body, patternTypeThinkingSpaced) ||
		bytes.Contains(body, patternTypeRedactedThinking) ||
		bytes.Contains(body, patternTypeRedactedSpaced) ||
		bytes.Contains(body, patternThinkingFieldSpaced)
	if !hasEmptyContent && !hasEmptyTextBlock && !containsThinkingBlocks {
		if topThinking := gjson.Get(jsonStr, "thinking"); topThinking.Exists() {
			if out, err := sjson.DeleteBytes(body, "thinking"); err == nil {
				out = removeThinkingDependentContextStrategies(out)
				return out
			}
			return body
		}
		return body
	}

	var messages []any
	if err := decodeOpenAIJSONUseNumber(sliceRawFromBody(body, msgsRes), &messages); err != nil {
		return body
	}

	modified := false

	// Disable top-level thinking mode for retry to avoid structural/signature constraints upstream.
	deleteTopLevelThinking := gjson.Get(jsonStr, "thinking").Exists()

	for i := 0; i < len(messages); i++ {
		msgMap, ok := messages[i].(map[string]any)
		if !ok {
			continue
		}

		role, _ := msgMap["role"].(string)
		content, ok := msgMap["content"].([]any)
		if !ok {
			// String content or other format - keep as is
			continue
		}

		// 延迟分配：只有检测到需要修改的块，才构建新 slice。
		var newContent []any
		modifiedThisMsg := false

		ensureNewContent := func(prefixLen int) {
			if newContent != nil {
				return
			}
			newContent = make([]any, 0, len(content))
			if prefixLen > 0 {
				newContent = append(newContent, content[:prefixLen]...)
			}
		}

		for bi := 0; bi < len(content); bi++ {
			block := content[bi]
			blockMap, ok := block.(map[string]any)
			if !ok {
				if newContent != nil {
					newContent = append(newContent, block)
				}
				continue
			}

			blockType, _ := blockMap["type"].(string)

			// Strip empty text blocks: {"type":"text","text":""}
			// Upstream rejects these with 400: "text content blocks must be non-empty"
			if blockType == "text" {
				if txt, _ := blockMap["text"].(string); txt == "" {
					modifiedThisMsg = true
					ensureNewContent(bi)
					continue
				}
			}

			// Convert thinking blocks to text (preserve content) and drop redacted_thinking.
			switch blockType {
			case "thinking":
				modifiedThisMsg = true
				ensureNewContent(bi)
				thinkingText, _ := blockMap["thinking"].(string)
				if thinkingText != "" {
					newContent = append(newContent, map[string]any{"type": "text", "text": thinkingText})
				}
				continue
			case "redacted_thinking":
				modifiedThisMsg = true
				ensureNewContent(bi)
				continue
			}

			// Handle blocks without type discriminator but with a "thinking" field.
			if blockType == "" {
				if rawThinking, hasThinking := blockMap["thinking"]; hasThinking {
					modifiedThisMsg = true
					ensureNewContent(bi)
					switch v := rawThinking.(type) {
					case string:
						if v != "" {
							newContent = append(newContent, map[string]any{"type": "text", "text": v})
						}
					default:
						if b, err := json.Marshal(v); err == nil && len(b) > 0 {
							newContent = append(newContent, map[string]any{"type": "text", "text": string(b)})
						}
					}
					continue
				}
			}

			// Recursively strip empty text blocks from tool_result nested content.
			if blockType == "tool_result" {
				if nestedContent, ok := blockMap["content"].([]any); ok {
					if cleaned, changed := stripEmptyTextBlocksFromSlice(nestedContent); changed {
						modifiedThisMsg = true
						ensureNewContent(bi)
						blockCopy := make(map[string]any, len(blockMap))
						for k, v := range blockMap {
							blockCopy[k] = v
						}
						blockCopy["content"] = cleaned
						newContent = append(newContent, blockCopy)
						continue
					}
				}
			}

			if newContent != nil {
				newContent = append(newContent, block)
			}
		}

		// Handle empty content: either from filtering or originally empty
		if newContent == nil {
			if len(content) == 0 {
				modified = true
				placeholder := "(content removed)"
				if role == "assistant" {
					placeholder = "(assistant content removed)"
				}
				msgMap["content"] = []any{map[string]any{"type": "text", "text": placeholder}}
			}
			continue
		}

		if len(newContent) == 0 {
			modified = true
			placeholder := "(content removed)"
			if role == "assistant" {
				placeholder = "(assistant content removed)"
			}
			msgMap["content"] = []any{map[string]any{"type": "text", "text": placeholder}}
			continue
		}

		if modifiedThisMsg {
			modified = true
			msgMap["content"] = newContent
		}
	}

	if !modified && !deleteTopLevelThinking {
		// Avoid rewriting JSON when no changes are needed.
		return body
	}

	out := body
	if deleteTopLevelThinking {
		if b, err := sjson.DeleteBytes(out, "thinking"); err == nil {
			out = b
		} else {
			return body
		}
		// Removing "thinking" makes any context_management strategy that requires it invalid
		// (e.g. clear_thinking_20251015).  Strip those entries so the retry request does not
		// receive a 400 "strategy requires thinking to be enabled or adaptive".
		out = removeThinkingDependentContextStrategies(out)
	}
	if modified {
		msgsBytes, err := json.Marshal(messages)
		if err != nil {
			return body
		}
		out, err = sjson.SetRawBytes(out, "messages", msgsBytes)
		if err != nil {
			return body
		}
	}
	return out
}

// removeThinkingDependentContextStrategies 从 context_management.edits 中移除
// 需要 thinking 启用的策略（如 clear_thinking_20251015）。
// 当顶层 "thinking" 字段被禁用时必须调用，否则上游会返回
// "strategy requires thinking to be enabled or adaptive"。
func removeThinkingDependentContextStrategies(body []byte) []byte {
	jsonStr := *(*string)(unsafe.Pointer(&body))
	editsRes := gjson.Get(jsonStr, "context_management.edits")
	if !editsRes.Exists() || !editsRes.IsArray() {
		return body
	}

	var filtered []json.RawMessage
	hasRemoved := false
	editsRes.ForEach(func(_, v gjson.Result) bool {
		if v.Get("type").String() == "clear_thinking_20251015" {
			hasRemoved = true
			return true
		}
		filtered = append(filtered, json.RawMessage(v.Raw))
		return true
	})

	if !hasRemoved {
		return body
	}

	if len(filtered) == 0 {
		if b, err := sjson.DeleteBytes(body, "context_management.edits"); err == nil {
			return b
		}
		return body
	}

	filteredBytes, err := json.Marshal(filtered)
	if err != nil {
		return body
	}
	if b, err := sjson.SetRawBytes(body, "context_management.edits", filteredBytes); err == nil {
		return b
	}
	return body
}

// anthropicBetaContextManagementToken 是 context_management 字段受的 beta token。
// 与 claude.BetaContextManagement 保持一致；在本文件本地定义以避免震荡
// claude package 的该常量含义。
const anthropicBetaContextManagementToken = "context-management-2025-06-27"

// anthropicBetaCompactToken 是 context_management 的第二种授权 beta。
// compact_20260112 是 context_management.edits 里的压缩触发器（官方 beta
// `compact-2026-01-12`），客户端只带这个 token 时上游同样接受 context_management。
// 若只认 context-management-2025-06-27，该字段会被剥掉：上游收不到 trigger，
// compaction 永不触发，stop_reason 从 "compaction" 退化成 "end_turn"（P1 beta compact）。
const anthropicBetaCompactToken = "compact-2026-01-12"

// sanitizeAnthropicBodyForBetaTokens 是对 Anthropic 直连路径上 body↔beta header
// **能力维度**对称约束的统一实现，与 Bedrock 路径的
// `sanitizeBedrockFieldsForBetaTokens` 对称。
//
// 问题场景：
//   - context_management 是 Claude Code CLI 2.1.87+ 默认携带的 beta 字段
//     （含 clear_thinking_20251015 等清理策略）
//   - 其被 Anthropic 上游接受的前提是 anthropic-beta header 含
//     `context-management-2025-06-27`，或含 `compact-2026-01-12`
//     （compact_20260112 压缩触发器专用授权，见 anthropicBetaCompactToken）
//   - 若两侧不一致上游 Pydantic schema 拒收：
//     "context_management: Extra inputs are not permitted"
//
// fallbacks 场景（与 context_management 同构）：
//   - `fallbacks` / `fallback_credit_token` 是 beta Messages API 的
//     server-side refusal fallback 字段；标准 Messages schema 没有它们，
//     客户端（Claude Code / SDK / OpenCode 等）最近开始默认透传
//     `"fallbacks":"default"`（或模型列表）
//   - 上游接受的前提是 anthropic-beta 含 `server-side-fallback-2026-07-01`
//     （fallback_credit_token 额外接受 credit beta，见下）
//   - 缺 token 时上游 Pydantic extra='forbid' 拒收：
//     "fallbacks: Extra inputs are not permitted"
//   - 本仓不写入该字段，全部来自客户端透传；OAuth mimic 用
//     FullClaudeCodeMimicryBetas 覆盖客户端 beta（该列表不含 fallback beta），
//     若不 strip，body 字段与 header 不对称 → 所有模型 400
//
// thinking.block_binding 场景：
//   - Claude Fable 5.1 的会话前缀绑定控制受
//     `thinking-binding-controls-2026-08-01` beta 保护
//   - 缺 token 时上游拒收：
//     "thinking.adaptive.block_binding: Extra inputs are not permitted"
//
// message-level output_config 场景：
//   - pi-ai（Harness 使用的 Anthropic provider）会为 opus5 生成形如
//     `{"role":"system","content":[],"output_config":{"effort":"high"}}` 的控制消息，
//     并请求 `mid-conversation-output-config-2026-07-01` beta
//   - 该 output_config 是 **message 级**字段，只有该 beta 保护；顶层 output_config/effort
//     不受它约束
//   - OAuth mimic 用 FullClaudeCodeMimicryBetas 覆盖客户端 beta；固定列表漏该 beta 时
//     body 字段与 header 不对称 → 上游报 "output_config: Extra inputs are not permitted"
//   - 缺 token 时净化消息级 output_config（详见 stripAnthropicMessageOutputConfigUnlessBeta）
//
// 本函数按最终发送的 anthropic-beta header 决定是否保留 body 中的上述字段：
// 缺对应 beta token → strip；客户端 header 已带对应 beta → 保留（不过度删除）。
// 这将限制完全建立在 "能力维度" 上，与 model 名 / token type / mimicry 子路径无关。
//
// 调用约束：必须在 CCH 签名之前调用，否则签名 hash 与最终 body
// 不一致，上游会以 third-party 拒收。
//
// 返回 (sanitized, changed)：changed 表示是否发生实际删除，供调用方决定
// 是否重用原 body 引用。
func sanitizeAnthropicBodyForBetaTokens(body []byte, anthropicBetaHeader string) ([]byte, bool) {
	if len(body) == 0 {
		return body, false
	}

	// Only a field the header does not authorize can be stripped, and only if the body could
	// carry it; both questions are answered without a gjson lookup per field
	// (anthropic_beta_field_probe.go). A field those answers rule out is skipped, every other one
	// goes through the original lookup below, unchanged. Deleting a field never makes another one
	// appear, so the answer for the incoming body holds for every step.
	maybe := anthropicBetaFieldsMaybeIn(body, anthropicBetaFieldsToStrip(anthropicBetaHeader))

	changed := false

	// context_management：需要 context-management 或 compact beta。
	if maybe&betaFieldContextManagement != 0 {
		if b, deleted := stripAnthropicBodyFieldUnlessBeta(
			body, "context_management", anthropicBetaHeader,
			anthropicBetaContextManagementToken, anthropicBetaCompactToken,
		); deleted {
			body, changed = b, true
		}
	}

	// thinking.block_binding：需要 thinking-binding-controls beta。
	if maybe&betaFieldThinkingBlockBinding != 0 {
		if b, deleted := stripAnthropicBodyFieldUnlessBeta(
			body, "thinking.block_binding", anthropicBetaHeader, claude.BetaThinkingBindingControls,
		); deleted {
			body, changed = b, true
		}
	}

	// fallbacks：server-side refusal fallback，仅接受 server-side-fallback beta。
	if maybe&betaFieldFallbacks != 0 {
		if b, deleted := stripAnthropicBodyFieldUnlessBeta(
			body, "fallbacks", anthropicBetaHeader, claude.BetaServerSideFallback,
		); deleted {
			body, changed = b, true
		}
	}

	// fallback_credit_token：server-side-fallback 或（新旧任一）fallback-credit beta
	// 任意一个即可保留。
	if maybe&betaFieldFallbackCreditToken != 0 {
		if b, deleted := stripAnthropicBodyFieldUnlessBeta(
			body, "fallback_credit_token", anthropicBetaHeader,
			claude.BetaServerSideFallback, claude.BetaFallbackCredit, claude.BetaFallbackCreditLegacy,
		); deleted {
			body, changed = b, true
		}
	}

	// messages[].output_config：mid-conversation-output-config beta 专属字段。
	// 顶层 output_config / effort 不受该 beta 约束，本分支只净化消息内字段。
	if maybe&betaFieldMessageOutputConfig != 0 {
		if b, deleted := stripAnthropicMessageOutputConfigUnlessBeta(body, anthropicBetaHeader); deleted {
			body, changed = b, true
		}
	}

	return body, changed
}

// stripAnthropicBodyFieldUnlessBeta 当 field 存在且 anthropic-beta header 不含
// requiredTokens 中**任何一个** token 时删除该字段（保留条件：含任一 required token）。
// 单 token 调用即「缺该 beta 则 strip」。返回 (newBody, deleted)。
func stripAnthropicBodyFieldUnlessBeta(body []byte, field, anthropicBetaHeader string, requiredTokens ...string) ([]byte, bool) {
	if !gjson.GetBytes(body, field).Exists() {
		return body, false
	}
	for _, token := range requiredTokens {
		if anthropicBetaTokensContains(anthropicBetaHeader, token) {
			return body, false
		}
	}
	b, err := sjson.DeleteBytes(body, field)
	if err != nil {
		// 不应发生：gjson 刚验证过字段存在 + body 是合法 JSON。如果 sjson 仍报错，
		// 调用方会拿到原 body（视为未删除），但此前 computeFinalAnthropicBeta 可能已按
		// "strip 后" 计算了 finalBeta——两侧会不一致。记录 warning 最小限度提醒运维。
		logger.LegacyPrintf("service.gateway",
			"[BetaFieldSanitize] sjson.DeleteBytes(%s) failed unexpectedly: %v (body len=%d). "+
				"body and final anthropic-beta header may be out of sync.", field, err, len(body))
		return body, false
	}
	return b, true
}

// sanitizeAnthropicFallbackFields removes server-side fallback fields unless
// the final beta header explicitly authorizes them. It is kept separate from
// the existing context-management sanitizer so the latter's established
// early-return behavior remains unchanged during rolling upgrades.
func sanitizeAnthropicFallbackFields(body []byte, anthropicBetaHeader string) ([]byte, bool) {
	// Same two-sided shortcut as sanitizeAnthropicBodyForBetaTokens, for the two fallback fields.
	maybe := anthropicBetaFieldsMaybeIn(body, anthropicBetaFieldsToStrip(anthropicBetaHeader)&(betaFieldFallbacks|betaFieldFallbackCreditToken))
	changed := false
	if maybe&betaFieldFallbacks != 0 {
		if updated, deleted := stripAnthropicBodyFieldUnlessBeta(
			body, "fallbacks", anthropicBetaHeader, claude.BetaServerSideFallback,
		); deleted {
			body, changed = updated, true
		}
	}
	if maybe&betaFieldFallbackCreditToken != 0 {
		if updated, deleted := stripAnthropicBodyFieldUnlessBeta(
			body, "fallback_credit_token", anthropicBetaHeader,
			claude.BetaServerSideFallback, claude.BetaFallbackCredit, claude.BetaFallbackCreditLegacy,
		); deleted {
			body, changed = updated, true
		}
	}
	return body, changed
}

// anthropicBetaTokensContains 检测逗号分隔的 anthropic-beta header 是否含指定 token。
// 宋体空格宽容；区分大小写（Anthropic beta token 始终是小写）。
func anthropicBetaTokensContains(header, token string) bool {
	if header == "" || token == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		if strings.TrimSpace(part) == token {
			return true
		}
	}
	return false
}

// stripAnthropicMessageOutputConfigUnlessBeta 在 anthropic-beta header 缺
// mid-conversation-output-config beta 时，净化 **messages[].output_config**：
//   - 仅为携带 message-level output_config 的消息剥该字段；
//   - 若该消息 role=system 且 content 无正文（缺失 / null / 空 string / 空 array /
//     仅空 text 块），整条删除（pi-ai 为 opus5 生成的空 system 控制消息即此形态）；
//   - system 有正文则保留正文与其余字段；user/assistant 只剥字段，绝不整条删除；
//   - 无任何消息携带该字段时返回原 body（字节 no-op）。
//
// header 含该 beta 时完全保留。顶层 output_config / effort 不属于该 beta 保护范围，
// 本函数不做任何处理。多条删除用「稳健重建」实现，保留其余字段与消息先后顺序。
func stripAnthropicMessageOutputConfigUnlessBeta(body []byte, anthropicBetaHeader string) ([]byte, bool) {
	if anthropicBetaTokensContains(anthropicBetaHeader, claude.BetaMidConversationOutputConfig) {
		return body, false
	}
	// 快速路径：body 中不含 output_config 字面量时无需解析。
	if !bytes.Contains(body, []byte("output_config")) {
		return body, false
	}
	msgsRes := parseRawJSONView(body).Get("messages")
	if !msgsRes.Exists() || !msgsRes.IsArray() {
		return body, false
	}
	if !strings.Contains(msgsRes.Raw, "output_config") && strings.IndexByte(msgsRes.Raw, '\\') < 0 {
		return body, false
	}

	hasMessageOutputConfig := false
	msgsRes.ForEach(func(_, msg gjson.Result) bool {
		if msg.Get("output_config").Exists() {
			hasMessageOutputConfig = true
			return false
		}
		return true
	})
	if !hasMessageOutputConfig {
		return body, false
	}

	// Fast single-allocation splice: validate the messages array span once via
	// SWAR validJSON and rebuild body directly without copying/unmarshaling/
	// marshaling every untouched message.
	if msgStart, msgEnd, ok := jsonResultSpan(body, msgsRes); ok {
		if !validJSON(body[msgStart:msgEnd]) {
			// gjson 的 IsArray 只做形态判断、不保证 JSON 完整合法；此分支保守返回原 body。
			return body, false
		}
		out := make([]byte, 0, len(body))
		out = append(out, body[:msgStart]...)
		out = append(out, '[')
		changed := false
		written := 0
		msgsRes.ForEach(func(_, msg gjson.Result) bool {
			if !msg.Get("output_config").Exists() {
				if written > 0 {
					out = append(out, ',')
				}
				out = append(out, msg.Raw...)
				written++
				return true
			}
			changed = true
			// 空正文的 system 控制消息整条删除；其余消息只剥字段。
			if msg.Get("role").String() == "system" && !anthropicMessageContentHasBody(msg.Get("content")) {
				return true
			}
			stripped, err := sjson.DeleteBytes([]byte(msg.Raw), "output_config")
			if written > 0 {
				out = append(out, ',')
			}
			if err != nil {
				out = append(out, msg.Raw...)
			} else {
				out = append(out, stripped...)
			}
			written++
			return true
		})
		if !changed {
			return body, false
		}
		out = append(out, ']')
		out = append(out, body[msgEnd:]...)
		return out, true
	}

	var messages []json.RawMessage
	if err := json.Unmarshal([]byte(msgsRes.Raw), &messages); err != nil {
		// gjson 的 IsArray 只做形态判断、不保证 JSON 完整合法；此分支保守返回原 body。
		return body, false
	}

	changed := false
	rebuilt := make([]json.RawMessage, 0, len(messages))
	for _, msg := range messages {
		if !gjson.GetBytes(msg, "output_config").Exists() {
			rebuilt = append(rebuilt, msg)
			continue
		}
		changed = true

		// 空正文的 system 控制消息整条删除；其余消息只剥字段。
		if gjson.GetBytes(msg, "role").String() == "system" &&
			!anthropicMessageContentHasBody(gjson.GetBytes(msg, "content")) {
			continue
		}
		stripped, err := sjson.DeleteBytes(msg, "output_config")
		if err != nil {
			// 不应发生：字段存在且 msg 是合法 JSON。保守整条保留，不产出半成品。
			rebuilt = append(rebuilt, msg)
			continue
		}
		rebuilt = append(rebuilt, json.RawMessage(stripped))
	}
	if !changed {
		return body, false
	}

	rebuiltBytes, err := json.Marshal(rebuilt)
	if err != nil {
		return body, false
	}
	out, err := sjson.SetRawBytes(body, "messages", rebuiltBytes)
	if err != nil {
		return body, false
	}
	return out, true
}

// anthropicMessageContentHasBody 判断单条消息的 content 是否携带正文。
// 返回 false 表示「无正文」：content 缺失 / null / 空 string / 空 array /
// 仅由空 text 块构成。未知或非 text 内容块（image / tool_use / tool_result 等）
// 一律视为有正文，避免把未来新增内容块误判为空而连带删除整条 system 消息。
func anthropicMessageContentHasBody(content gjson.Result) bool {
	switch {
	case !content.Exists():
		return false
	case content.Type == gjson.String:
		return content.String() != ""
	case content.IsArray():
		var blocks []any
		if err := json.Unmarshal([]byte(content.Raw), &blocks); err != nil {
			return true // 无法解析时保守视为有正文
		}
		cleaned, _ := stripEmptyTextBlocksFromSlice(blocks)
		return len(cleaned) > 0
	default:
		// null 视为无正文；object / number / bool 等非标准形态保守保留。
		return content.Type != gjson.Null
	}
}

// FilterSignatureSensitiveBlocksForRetry is a stronger retry filter for cases where upstream errors indicate
// signature/thought_signature validation issues involving tool blocks.
//
// This performs everything in FilterThinkingBlocksForRetry, plus:
//   - Convert `tool_use` blocks to text (name/id/input) so we stop sending structured tool calls.
//   - Convert `tool_result` blocks to text so we keep tool results visible without tool semantics.
//
// Use this only when needed: converting tool blocks to text changes model behaviour and can increase the
// risk of prompt injection (tool output becomes plain conversation text).
//
// mappedModel 同 FilterThinkingBlocksForRetry：仅 anthropic-strict 执行变形；
// passback-required 与 unknown 都返回原 body，避免在不熟悉的上游上盲目变形。
func FilterSignatureSensitiveBlocksForRetry(body []byte, mappedModel string) []byte {
	if !ShouldApplyRetryFilters(mappedModel) {
		return body
	}

	// Fast path: only run when we see likely relevant constructs.
	if !bytes.Contains(body, []byte(`"type":"thinking"`)) &&
		!bytes.Contains(body, []byte(`"type": "thinking"`)) &&
		!bytes.Contains(body, []byte(`"type":"redacted_thinking"`)) &&
		!bytes.Contains(body, []byte(`"type": "redacted_thinking"`)) &&
		!bytes.Contains(body, []byte(`"type":"tool_use"`)) &&
		!bytes.Contains(body, []byte(`"type": "tool_use"`)) &&
		!bytes.Contains(body, []byte(`"type":"tool_result"`)) &&
		!bytes.Contains(body, []byte(`"type": "tool_result"`)) &&
		!bytes.Contains(body, []byte(`"thinking":`)) &&
		!bytes.Contains(body, []byte(`"thinking" :`)) {
		return body
	}

	var req map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &req); err != nil {
		return body
	}

	modified := false

	// Disable top-level thinking for retry to avoid structural/signature constraints upstream.
	if _, exists := req["thinking"]; exists {
		delete(req, "thinking")
		modified = true
		// Remove context_management strategies that require thinking to be enabled
		// (e.g. clear_thinking_20251015), otherwise upstream returns 400.
		if cm, ok := req["context_management"].(map[string]any); ok {
			if edits, ok := cm["edits"].([]any); ok {
				filtered := make([]any, 0, len(edits))
				for _, edit := range edits {
					if editMap, ok := edit.(map[string]any); ok {
						if editMap["type"] == "clear_thinking_20251015" {
							continue
						}
					}
					filtered = append(filtered, edit)
				}
				if len(filtered) != len(edits) {
					if len(filtered) == 0 {
						delete(cm, "edits")
					} else {
						cm["edits"] = filtered
					}
				}
			}
		}
	}

	messages, ok := req["messages"].([]any)
	if !ok {
		return body
	}

	newMessages := make([]any, 0, len(messages))

	for _, msg := range messages {
		msgMap, ok := msg.(map[string]any)
		if !ok {
			newMessages = append(newMessages, msg)
			continue
		}

		role, _ := msgMap["role"].(string)
		content, ok := msgMap["content"].([]any)
		if !ok {
			newMessages = append(newMessages, msg)
			continue
		}

		newContent := make([]any, 0, len(content))
		modifiedThisMsg := false

		for _, block := range content {
			blockMap, ok := block.(map[string]any)
			if !ok {
				newContent = append(newContent, block)
				continue
			}

			blockType, _ := blockMap["type"].(string)
			switch blockType {
			case "thinking":
				modifiedThisMsg = true
				thinkingText, _ := blockMap["thinking"].(string)
				if thinkingText == "" {
					continue
				}
				newContent = append(newContent, map[string]any{"type": "text", "text": thinkingText})
				continue
			case "redacted_thinking":
				modifiedThisMsg = true
				continue
			case "tool_use":
				modifiedThisMsg = true
				name, _ := blockMap["name"].(string)
				id, _ := blockMap["id"].(string)
				input := blockMap["input"]
				inputJSON, _ := json.Marshal(input)
				text := "(tool_use)"
				if name != "" {
					text += " name=" + name
				}
				if id != "" {
					text += " id=" + id
				}
				if len(inputJSON) > 0 && string(inputJSON) != "null" {
					text += " input=" + string(inputJSON)
				}
				newContent = append(newContent, map[string]any{"type": "text", "text": text})
				continue
			case "tool_result":
				modifiedThisMsg = true
				toolUseID, _ := blockMap["tool_use_id"].(string)
				isError, _ := blockMap["is_error"].(bool)
				content := blockMap["content"]
				contentJSON, _ := json.Marshal(content)
				text := "(tool_result)"
				if toolUseID != "" {
					text += " tool_use_id=" + toolUseID
				}
				if isError {
					text += " is_error=true"
				}
				if len(contentJSON) > 0 && string(contentJSON) != "null" {
					text += "\n" + string(contentJSON)
				}
				newContent = append(newContent, map[string]any{"type": "text", "text": text})
				continue
			}

			if blockType == "" {
				if rawThinking, hasThinking := blockMap["thinking"]; hasThinking {
					modifiedThisMsg = true
					switch v := rawThinking.(type) {
					case string:
						if v != "" {
							newContent = append(newContent, map[string]any{"type": "text", "text": v})
						}
					default:
						if b, err := json.Marshal(v); err == nil && len(b) > 0 {
							newContent = append(newContent, map[string]any{"type": "text", "text": string(b)})
						}
					}
					continue
				}
			}

			newContent = append(newContent, block)
		}

		if modifiedThisMsg {
			modified = true
			if len(newContent) == 0 {
				placeholder := "(content removed)"
				if role == "assistant" {
					placeholder = "(assistant content removed)"
				}
				newContent = append(newContent, map[string]any{"type": "text", "text": placeholder})
			}
			msgMap["content"] = newContent
		}

		newMessages = append(newMessages, msgMap)
	}

	if !modified {
		return body
	}

	req["messages"] = newMessages
	newBody, err := json.Marshal(req)
	if err != nil {
		return body
	}
	return newBody
}

// filterThinkingBlocksInternal removes invalid thinking blocks from request.
//
// 策略（与顶层 thinking 参数无关）：
//   - assistant 消息里「签名非空且非 dummy」的 thinking 块一律保留，交由上游验签：
//     上游对历史 thinking 签名独立校验，顶层是否声明 thinking 不影响结论；把真实但
//     非法的签名剥掉会让上游的 400 消失，客户端于是拿到 200 却看不到预期的
//     "Invalid signature in thinking block" 报错（P0 不支持错误签名）。
//   - assistant 消息里「data 非空」的 redacted_thinking 块一律保留：Anthropic 官方
//     redacted_thinking 仅含加密 data 字段而无 signature 字段，误删会破坏后续 prompt
//     缓存前缀，并导致前缀绑定的后续 thinking 块验签 400。
//   - 仅移除签名缺失 / 空串 / dummy 占位 的 thinking 块，以及缺 data / 空 data / 非
//     assistant 角色的 redacted_thinking 块。
var (
	thinkingPatternNeedle         = []byte(`thinking"`)
	thinkingTypePrefixCompact     = []byte(`"type":"`)
	thinkingTypePrefixSpaced      = []byte(`"type": "`)
	redactedThinkingPrefixCompact = []byte(`"type":"redacted_`)
	redactedThinkingPrefixSpaced  = []byte(`"type": "redacted_`)
)

// bodyMayContainThinkingPattern merges the six thinking/redacted_thinking
// bytes.Contains prefilters into a single SIMD scan over body.
func bodyMayContainThinkingPattern(body []byte) bool {
	offset := 0
	for {
		idx := bytes.Index(body[offset:], thinkingPatternNeedle)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		after := pos + len(thinkingPatternNeedle)
		if pos >= 1 && body[pos-1] == '"' {
			if after < len(body) && body[after] == ':' {
				return true
			}
			if after+1 < len(body) && body[after] == ' ' && body[after+1] == ':' {
				return true
			}
		}
		if bytes.HasSuffix(body[:pos], thinkingTypePrefixCompact) ||
			bytes.HasSuffix(body[:pos], thinkingTypePrefixSpaced) ||
			bytes.HasSuffix(body[:pos], redactedThinkingPrefixCompact) ||
			bytes.HasSuffix(body[:pos], redactedThinkingPrefixSpaced) {
			return true
		}
		offset = after
	}
}

func filterThinkingBlocksInternal(body []byte, _ bool) []byte {
	// Fast path: if body doesn't contain any thinking pattern, skip parsing
	if !bodyMayContainThinkingPattern(body) {
		return body
	}
	// History that only carries signed thinking blocks (the usual Claude Code
	// replay) needs no rewrite; check the raw text before decoding everything.
	if !thinkingFilterMayChange(body) {
		return body
	}
	// Byte-span rewrite removes only invalid thinking blocks and their commas,
	// preserving kept blocks, redacted_thinking data, cache_control, and all
	// untouched bytes verbatim without decoding the full body into map[string]any.
	if out, handled := filterThinkingBlocksFast(body); handled {
		return out
	}
	return filterThinkingBlocksDecoded(body)
}

type thinkingKeptBlockSpan struct {
	origIdx int
	start   int
	end     int
}

func filterThinkingBlocksFast(body []byte) ([]byte, bool) {
	if !validJSON(body) {
		return nil, false
	}
	objStart := skipJSONWhitespace(body, 0)
	objEnd := len(body)
	for objEnd > objStart && isJSONSpace(body[objEnd-1]) {
		objEnd--
	}
	if objEnd-objStart < 2 || body[objStart] != '{' || body[objEnd-1] != '}' {
		return nil, false
	}

	var (
		msgArrStart, msgArrEnd int
		hasMessages            bool
		rootDup                bool
	)
	if !jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		if key == "messages" {
			if hasMessages {
				rootDup = true
				return false
			}
			hasMessages = true
			msgArrStart = valStart
			msgArrEnd = valEnd
		}
		return true
	}) || rootDup {
		return nil, false
	}
	if !hasMessages || msgArrEnd-msgArrStart < 2 || body[msgArrStart] != '[' {
		return body, true
	}

	patcher := newJSONSpanPatcher(body)
	var keptBuf [16]thinkingKeptBlockSpan
	kept := keptBuf[:0]
	fallback := false
	thinkingNeedle := []byte("thinking")

	walkOK := jsonForEachElementSpan(body, msgArrStart, msgArrEnd, func(mStart, mEnd int) bool {
		if mEnd-mStart < 2 || body[mStart] != '{' {
			return true
		}
		var (
			roleStart, roleEnd       int
			contentStart, contentEnd int
			hasRole, hasContent      bool
			msgDup                   bool
		)
		if !jsonForEachMemberSpan(body, mStart, mEnd, func(key string, valStart, valEnd, _, _ int) bool {
			switch key {
			case "role":
				if hasRole {
					msgDup = true
					return false
				}
				hasRole = true
				roleStart, roleEnd = valStart, valEnd
			case "content":
				if hasContent {
					msgDup = true
					return false
				}
				hasContent = true
				contentStart, contentEnd = valStart, valEnd
			}
			return true
		}) || msgDup {
			fallback = true
			return false
		}
		if !hasContent || contentEnd-contentStart < 2 || body[contentStart] != '[' {
			return true
		}
		// Messages without any "thinking" substring or backslash escape cannot hold
		// thinking, redacted_thinking, or untyped {"thinking":...} blocks.
		contentSlice := body[contentStart:contentEnd]
		if !bytes.Contains(contentSlice, thinkingNeedle) && bytes.IndexByte(contentSlice, '\\') < 0 {
			return true
		}

		assistant := false
		if hasRole && roleStart < roleEnd && body[roleStart] == '"' {
			role, plain := jsonPlainString(jsonView(body[roleStart:roleEnd]))
			if !plain {
				fallback = true
				return false
			}
			assistant = role == "assistant"
		}

		kept = kept[:0]
		totalBlocks := 0
		droppedAny := false
		contentOK := jsonForEachElementSpan(body, contentStart, contentEnd, func(bStart, bEnd int) bool {
			idx := totalBlocks
			totalBlocks++
			if bEnd-bStart < 2 || body[bStart] != '{' {
				kept = append(kept, thinkingKeptBlockSpan{origIdx: idx, start: bStart, end: bEnd})
				return true
			}
			var (
				typeStart, typeEnd int
				sigStart, sigEnd   int
				dataStart, dataEnd int
				seenType           bool
				seenSig            bool
				seenData           bool
				seenThinking       bool
				blockDup           bool
			)
			if !jsonForEachMemberSpan(body, bStart, bEnd, func(key string, valStart, valEnd, _, _ int) bool {
				switch key {
				case "type":
					if seenType {
						blockDup = true
						return false
					}
					seenType = true
					typeStart, typeEnd = valStart, valEnd
				case "signature":
					if seenSig {
						blockDup = true
						return false
					}
					seenSig = true
					sigStart, sigEnd = valStart, valEnd
				case "data":
					if seenData {
						blockDup = true
						return false
					}
					seenData = true
					dataStart, dataEnd = valStart, valEnd
				case "thinking":
					if seenThinking {
						blockDup = true
						return false
					}
					seenThinking = true
				}
				return true
			}) || blockDup {
				fallback = true
				return false
			}

			blockType := ""
			if seenType && typeStart < typeEnd && body[typeStart] == '"' {
				bt, plain := jsonPlainString(jsonView(body[typeStart:typeEnd]))
				if !plain {
					fallback = true
					return false
				}
				blockType = bt
			}

			keep := true
			switch blockType {
			case "thinking":
				keep = false
				if assistant && seenSig && sigStart < sigEnd && body[sigStart] == '"' {
					sigRaw := jsonView(body[sigStart:sigEnd])
					if sig, plain := jsonPlainString(sigRaw); plain {
						keep = sig != "" && sig != antigravity.DummyThoughtSignature
					} else {
						sig := gjson.Parse(sigRaw).String()
						keep = sig != "" && sig != antigravity.DummyThoughtSignature
					}
				}
			case "redacted_thinking":
				keep = false
				if assistant && seenData && dataStart < dataEnd && body[dataStart] == '"' {
					dataRaw := jsonView(body[dataStart:dataEnd])
					if d, plain := jsonPlainString(dataRaw); plain {
						keep = d != ""
					} else {
						d := gjson.Parse(dataRaw).String()
						keep = d != ""
					}
				}
			case "":
				if seenThinking {
					keep = false
				}
			}
			if keep {
				kept = append(kept, thinkingKeptBlockSpan{origIdx: idx, start: bStart, end: bEnd})
			} else {
				droppedAny = true
			}
			return true
		})
		if !contentOK || fallback {
			fallback = true
			return false
		}
		if droppedAny {
			if len(kept) == 0 {
				patcher.add(contentStart, contentEnd, false, "[]")
			} else {
				if kept[0].origIdx > 0 {
					patcher.add(contentStart+1, kept[0].start, false, "")
				}
				for j := 0; j+1 < len(kept); j++ {
					if kept[j+1].origIdx != kept[j].origIdx+1 {
						patcher.add(kept[j].end, kept[j+1].start, false, ",")
					}
				}
				if kept[len(kept)-1].origIdx != totalBlocks-1 {
					patcher.add(kept[len(kept)-1].end, contentEnd-1, false, "")
				}
			}
		}
		return true
	})
	if !walkOK || fallback {
		return nil, false
	}
	if !patcher.dirty() {
		return body, true
	}
	out, ok := patcher.apply()
	if !ok {
		return nil, false
	}
	return out, true
}

func filterThinkingBlocksDecoded(body []byte) []byte {
	var req map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &req); err != nil {
		return body
	}

	messages, ok := req["messages"].([]any)
	if !ok {
		return body
	}

	filtered := false
	for _, msg := range messages {
		msgMap, ok := msg.(map[string]any)
		if !ok {
			continue
		}

		role, _ := msgMap["role"].(string)
		content, ok := msgMap["content"].([]any)
		if !ok {
			continue
		}

		newContent := make([]any, 0, len(content))
		filteredThisMessage := false

		for _, block := range content {
			blockMap, ok := block.(map[string]any)
			if !ok {
				newContent = append(newContent, block)
				continue
			}

			blockType, _ := blockMap["type"].(string)

			if blockType == "thinking" {
				// Keep assistant thinking blocks that carry a non-empty, non-dummy
				// signature so the upstream can validate it and reply with its own 400
				// (e.g. "Invalid signature in thinking block") when the signature is foreign
				// or invalid. Dropping such blocks silently turns that 400 into a 200
				// and hides the real error from the client.
				// Missing/empty/dummy signatures are still stripped to keep clients that
				// omit the field (Claude Code history) from failing upstream.
				if role == "assistant" {
					signature, _ := blockMap["signature"].(string)
					if signature != "" && signature != antigravity.DummyThoughtSignature {
						newContent = append(newContent, block)
						continue
					}
				}
				filtered = true
				filteredThisMessage = true
				continue
			}

			if blockType == "redacted_thinking" {
				// Anthropic's redacted_thinking block carries an encrypted "data"
				// payload and has no "signature" field. Dropping it mutates the
				// conversation prefix, invalidating prompt caches and breaking
				// prefix-bound signatures on subsequent thinking blocks.
				if role == "assistant" {
					data, _ := blockMap["data"].(string)
					if data != "" {
						newContent = append(newContent, block)
						continue
					}
				}
				filtered = true
				filteredThisMessage = true
				continue
			}

			// Handle blocks without type discriminator but with "thinking" key
			if blockType == "" {
				if _, hasThinking := blockMap["thinking"]; hasThinking {
					filtered = true
					filteredThisMessage = true
					continue
				}
			}

			newContent = append(newContent, block)
		}

		if filteredThisMessage {
			msgMap["content"] = newContent
		}
	}

	if !filtered {
		return body
	}

	newBody, err := json.Marshal(req)
	if err != nil {
		return body
	}
	return newBody
}

// NormalizeClaudeOutputEffort normalizes Claude's output_config.effort value.
// Returns nil for empty or unrecognized values.
func NormalizeClaudeOutputEffort(raw string) *string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return nil
	}
	switch value {
	case "low", "medium", "high", "xhigh", "max":
		return &value
	default:
		return nil
	}
}

// DefaultEffortForThinkingEnabled 给"开启了 thinking 但协议层没有 effort 档位概念"
// 的国产模型族返回一个默认 effort 字符串（"high"），用于 usage_log.reasoning_effort
// 字段，避免该字段长期为 NULL 导致用量分析无法区分 thinking 开/关。
//
// 适用范围（按 ResolveThinkingProtocol 的 PassbackRequired 集合做白名单过滤）：
//   - Kimi (kimi-* / moonshot-*)
//   - GLM (glm-*)
//   - MiniMax (minimax-m*)
//   - Qwen thinking 变体 (qwen[1-4]?-*-thinking)
//
// **排除 DeepSeek**：DeepSeek 原生支持 reasoning_effort: high/max，客户端可显式指定，
// 网关不应注入默认值覆盖客户端意图（即便客户端没发，DeepSeek 上游自己会用 high default
// ——但那是上游行为，不是我们的语义注入）。
//
// 适用场景由调用方守卫：仅当 (1) ResolveThinkingProtocol == PassbackRequired
// (2) 已确认 thinking 启用（Anthropic: parsed.ThinkingEnabled；OpenAI: 见
// OpenAIBodyHasThinkingEnabled) (3) 已有 effort 解析返回 nil 三者同时成立时调用。
//
// 返回值固定指向 "high"。理由：Kimi/GLM/MiniMax 启用 thinking 都是"深度推理模式"，
// 等同 Claude/OpenAI 的 high 档位语义；用 high 比 medium/normal 更贴近实际行为，
// 也与 DeepSeek thinking-enabled 的默认 effort 一致。
//
// 未来兼容性：如果这些厂商后续加入真实 effort 档位（如 Kimi 跟进 DeepSeek 的
// reasoning_effort: high/max），客户端开始显式发 effort 值时，调用方的守卫条件 (3)
// 会因 extractor 返回非 nil 而不触发本函数，自动让出。
func DefaultEffortForThinkingEnabled(mappedModel string) *string {
	if ResolveThinkingProtocol(mappedModel) != ThinkingProtocolPassbackRequired {
		return nil
	}
	// DeepSeek 在 PassbackRequired 集合里但有原生 effort 支持，排除。
	if strings.HasPrefix(strings.ToLower(mappedModel), "deepseek-") {
		return nil
	}
	effort := "high"
	return &effort
}

// OpenAIBodyHasThinkingEnabled 检测 OpenAI 协议的请求体里是否启用了 thinking。
//
// 国产 OpenAI-兼容上游（GLM via thinkingFormat=zai / Kimi 等）在请求体里用
// `thinking: {type: "enabled"}` 或 `thinking: {type: "adaptive"}` 表达启用。
// 仅 "enabled" / "adaptive" 视为开启；"disabled" 或缺省 → 视为关闭。
//
// 配合 DefaultEffortForThinkingEnabled 使用：OpenAI 路径上 reasoning_effort 解析为空
// 但本函数返回 true 时，给 usage_log 填默认 effort。
func OpenAIBodyHasThinkingEnabled(body []byte) bool {
	if !bytes.Contains(body, []byte(`"thinking"`)) && !bytes.Contains(body, []byte(`\u`)) {
		return false
	}
	thinkingType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "thinking.type").String()))
	return thinkingType == "enabled" || thinkingType == "adaptive"
}

// ApplyThinkingEnabledFallback 补丁已解析出的 effort，仅在 effort 为 nil 且
// 检测到 body 里 thinking 启用 + mappedModel 属于国产 passback-required 上游时，
// 返回 DefaultEffortForThinkingEnabled 的默认值（"high"）。不覆盖已解析出的值。
//
// 适用于 OpenAI 网关的多条路径调用方（避免重复的 if-nil 表达式）。
func ApplyThinkingEnabledFallback(effort *string, body []byte, mappedModel string) *string {
	if effort != nil {
		return effort
	}
	fallback := DefaultEffortForThinkingEnabled(mappedModel)
	if fallback == nil {
		return nil
	}
	if !OpenAIBodyHasThinkingEnabled(body) {
		return nil
	}
	return fallback
}

// NormalizeGLMOpenAIReasoningEffort rewrites OpenAI Chat Completions
// reasoning_effort values to the GLM native scale used by z.ai: high/max
// (plus native low on forced-thinking 3-tier models like glm-5.3/5.3-flash/5.4).
// It only applies to glm-* mapped models and leaves all other providers untouched.
func NormalizeGLMOpenAIReasoningEffort(body []byte, mappedModel string) ([]byte, bool) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(mappedModel)), "glm-") {
		return body, false
	}

	path := "reasoning.effort"
	raw := strings.TrimSpace(gjson.GetBytes(body, path).String())
	if raw == "" {
		path = "reasoning_effort"
		raw = strings.TrimSpace(gjson.GetBytes(body, path).String())
	}
	if raw == "" {
		return body, false
	}

	mapped := normalizeGLMOpenAIReasoningEffort(raw)
	if isGLMThreeTierForcedThinkingModel(mappedModel) && mapped == "high" && normalizeEffortToken(raw) == "low" {
		mapped = "low"
	}
	if mapped == "" || mapped == raw {
		return body, false
	}

	modified, err := sjson.SetBytes(body, path, mapped)
	if err != nil {
		return body, false
	}
	return modified, true
}

func normalizeEffortToken(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	return strings.NewReplacer("-", "", "_", "", " ", "").Replace(value)
}

func isGLMThreeTierForcedThinkingModel(model string) bool {
	normalized := strings.ToLower(strings.TrimSpace(model))
	switch normalized {
	case "glm-5.3", "glm-5.3-flash", "glm-5.3-flashx", "glm-5.4":
		return true
	default:
		return strings.HasPrefix(normalized, "glm-5.3-") || strings.HasPrefix(normalized, "glm-5.4-")
	}
}

func normalizeGLMOpenAIReasoningEffort(raw string) string {
	value := normalizeEffortToken(raw)
	if value == "" {
		return ""
	}

	switch value {
	case "low", "medium", "high":
		return "high"
	case "xhigh", "extrahigh", "max", "ultracode":
		return "max"
	default:
		return ""
	}
}

// NormalizeGLM53AnthropicThinking maps explicit client thinking effort onto the
// GLM-5.3 / GLM-5.4 Anthropic-compatible scale (low / high / max). Requests
// without an effort or thinking preference are left unchanged so the upstream
// default remains in effect.
func NormalizeGLM53AnthropicThinking(body []byte, mappedModel string) ([]byte, bool) {
	if !isGLMThreeTierForcedThinkingModel(mappedModel) {
		return body, false
	}

	raw := gjson.GetBytes(body, "output_config.effort").String()
	if strings.TrimSpace(raw) == "" {
		raw = gjson.GetBytes(body, "thinking.type").String()
	}

	var effort string
	switch normalizeEffortToken(raw) {
	case "disabled", "off", "none", "minimal", "low":
		effort = "low"
	case "enabled", "adaptive", "medium", "high":
		effort = "high"
	case "xhigh", "max", "ultra":
		effort = "max"
	default:
		return body, false
	}

	modified, err := sjson.SetBytes(body, "thinking.type", "enabled")
	if err != nil {
		return body, false
	}
	modified, err = sjson.SetBytes(modified, "output_config.effort", effort)
	if err != nil {
		return body, false
	}
	return modified, true
}

// =========================
// Thinking Budget Rectifier
// =========================

const (
	// BudgetRectifyBudgetTokens is the budget_tokens value to set when rectifying.
	BudgetRectifyBudgetTokens = 32000
	// BudgetRectifyMaxTokens is the max_tokens value to set when rectifying.
	BudgetRectifyMaxTokens = 64000
	// BudgetRectifyMinMaxTokens is the minimum max_tokens that must exceed budget_tokens.
	BudgetRectifyMinMaxTokens = 32001
)

// isThinkingBudgetConstraintError detects whether an upstream error message indicates
// a budget_tokens constraint violation (e.g. "budget_tokens >= 1024").
// Matches three conditions (all must be true):
//  1. Contains "budget_tokens" or "budget tokens"
//  2. Contains "thinking"
//  3. Contains ">= 1024" or "greater than or equal to 1024" or ("1024" + "input should be")
func isThinkingBudgetConstraintError(errMsg string) bool {
	m := strings.ToLower(errMsg)

	// Condition 1: budget_tokens or budget tokens
	hasBudget := strings.Contains(m, "budget_tokens") || strings.Contains(m, "budget tokens")
	if !hasBudget {
		return false
	}

	// Condition 2: thinking
	if !strings.Contains(m, "thinking") {
		return false
	}

	// Condition 3: constraint indicator
	if strings.Contains(m, ">= 1024") || strings.Contains(m, "greater than or equal to 1024") {
		return true
	}
	if strings.Contains(m, "1024") && strings.Contains(m, "input should be") {
		return true
	}

	return false
}

// RectifyThinkingBudget modifies the request body to fix budget_tokens constraint errors.
// It sets thinking.budget_tokens = 32000, thinking.type = "enabled" (unless adaptive
// or the model requires adaptive thinking), and ensures max_tokens >= 32001.
// Returns (modified body, true) if changes were applied, or (original body, false) if not.
func RectifyThinkingBudget(body []byte) ([]byte, bool) {
	// If thinking type is "adaptive" or the target model rejects "enabled",
	// skip budget_tokens rectification entirely.
	thinkingType := gjson.GetBytes(body, "thinking.type").String()
	if thinkingType == "adaptive" || anthropicModelRequiresAdaptiveThinking(gjson.GetBytes(body, "model").String()) {
		return body, false
	}

	modified := body
	changed := false

	// Set thinking.type = "enabled"
	if thinkingType != "enabled" {
		if result, err := sjson.SetBytes(modified, "thinking.type", "enabled"); err == nil {
			modified = result
			changed = true
		}
	}

	// Set thinking.budget_tokens = 32000
	currentBudget := gjson.GetBytes(modified, "thinking.budget_tokens").Int()
	if currentBudget != BudgetRectifyBudgetTokens {
		if result, err := sjson.SetBytes(modified, "thinking.budget_tokens", BudgetRectifyBudgetTokens); err == nil {
			modified = result
			changed = true
		}
	}

	// Ensure max_tokens >= BudgetRectifyMinMaxTokens
	maxTokens := gjson.GetBytes(modified, "max_tokens").Int()
	if maxTokens < int64(BudgetRectifyMinMaxTokens) {
		if result, err := sjson.SetBytes(modified, "max_tokens", BudgetRectifyMaxTokens); err == nil {
			modified = result
			changed = true
		}
	}

	return modified, changed
}

// NormalizeChineseLLMThinking rewrites the top-level `thinking` object for Chinese
// LLM providers that use Anthropic-compatible endpoints but have different accepted
// values for `thinking.type`. Currently scoped to:
//   - MiniMax M-series (`MiniMax-m*`, covering M2.x / M3 / M3.x): official docs accept
//     only `thinking.type` of "adaptive" or "disabled"; "enabled" is not a valid value
//     and may be rejected/ignored. Pi-ai and other Anthropic-SDK clients default to
//     "enabled" (Anthropic-original) and never auto-rewrite for non-Anthropic models.
//
// Non-MiniMax models (Kimi/GLM/DeepSeek) currently accept "enabled" as-is, so this
// function is intentionally a no-op for them. New Chinese LLM quirks should be
// added here as separate case branches.
//
// Returns (modified body, true) if a rewrite was applied, or (original body, false)
// if no rewrite was needed. Caller should be on the Anthropic forward path AFTER
// FilterThinkingBlocks and BEFORE building the upstream request, only for
// passback-required models (ResolveThinkingProtocol == PassbackRequired).
func NormalizeChineseLLMThinking(body []byte, mappedModel string) ([]byte, bool) {
	modelLower := strings.ToLower(mappedModel)
	if !strings.HasPrefix(modelLower, "minimax-m") {
		return body, false
	}
	thinkingType := gjson.GetBytes(body, "thinking.type").String()
	if thinkingType != "enabled" {
		return body, false
	}
	modified, err := sjson.SetBytes(body, "thinking.type", "adaptive")
	if err != nil {
		return body, false
	}
	return modified, true
}
