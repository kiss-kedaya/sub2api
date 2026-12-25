package service

import (
	"net/http"
	"net/textproto"
	"sort"
	"strings"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"golang.org/x/net/http/httpguts"
)

// AccountExtraUpstreamRequestIDHeader 是账户 extra 中的键，值为直接上游声明请求标识的响应头名。
// 未指定时不记录上游请求标识。
const AccountExtraUpstreamRequestIDHeader = "upstream_request_id_header"

const (
	maxUpstreamRequestIDHeaderNameLen = 64
	// maxUsageUpstreamRequestIDLen 与 usage_logs.upstream_request_id VARCHAR(128) 对齐。
	maxUsageUpstreamRequestIDLen = 128
)

// UpstreamRequestIDHeaderCandidate 表示自动探测从上游响应头中识别出的一个候选请求 ID 头。
// 为满足无 step-up 探测路由的 secret-free 契约，响应仅返回头名与来源，不回传上游头值。
type UpstreamRequestIDHeaderCandidate struct {
	Header string `json:"header"`
	Source string `json:"source"`
}

// UpstreamRequestIDHeaderDetectResult 是自动探测上游请求标识响应头的结果。
type UpstreamRequestIDHeaderDetectResult struct {
	DetectedHeader string                             `json:"detected_header"`
	Candidates     []UpstreamRequestIDHeaderCandidate `json:"candidates"`
	StatusCode     int                                `json:"status_code"`
	Found          bool                               `json:"found"`
}

// knownUpstreamRequestIDHeaders 按识别优先级排列（不区分大小写匹配）：
// 1. 中转网关专属请求 ID 头优先于通用 x-request-id（中转常同时透传下游/上游的 x-request-id）；
// 2. 平台专属请求 ID 头次之；
// 3. 标准/通用请求与链路追踪头兜底。
var knownUpstreamRequestIDHeaders = []string{
	"X-Client-Request-ID",
	"X-Oneapi-Request-Id",
	"xai-request-id",
	"x-goog-request-id",
	"anthropic-request-id",
	"x-amzn-requestid",
	"apim-request-id",
	"x-ms-request-id",
	"x-dashscope-request-id",
	"x-ds-trace-id",
	"msh-request-id",
	"x-tt-logid",
	"x-log-id",
	"request-id",
	"x-request-id",
	"x-correlation-id",
	"x-trace-id",
	"trace-id",
}

// ignoredHeuristicRequestIDHeaderPrefixes 过滤 CDN / 代理 / 遥测等非上游业务请求 ID 头。
var ignoredHeuristicRequestIDHeaderPrefixes = []string{
	"cf-",
	"x-amz-cf-",
	"x-envoy-",
	"x-vercel-",
	"x-fastly-",
	"x-akamai-",
	"x-cache-",
	"x-varnish",
	"x-b3-",
	"x-datadog-",
	"x-sentry-",
}

var ignoredHeuristicRequestIDHeaders = map[string]struct{}{
	"x-cloud-trace-context": {},
	"x-served-by":           {},
	"x-kong-request-id":     {},
	"x-nginx-request-id":    {},
	"x-edge-request-id":     {},
}

// NormalizeSingleUpstreamRequestID collapses comma-joined multi-value header
// snapshots (for example when a relay emits duplicate x-request-id headers
// "relay-id, origin-id") down to strictly the first non-empty correlation ID.
func NormalizeSingleUpstreamRequestID(raw string) string {
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstNonEmptyHeaderValue(values []string) string {
	for _, raw := range values {
		if single := NormalizeSingleUpstreamRequestID(raw); single != "" {
			return single
		}
	}
	return ""
}

// lookupHeaderCaseInsensitive 在 http.Header 中按大小写无关方式查找头值。
// 除走 O(1) 规范化键快路径外，还兼容未规范化（如原始小写 "x-client-request-id"
// 或全大写 "X-Client-Request-ID"）的 map 键，并在多个大小写变体同时存在时保持确定性。
func lookupHeaderCaseInsensitive(h http.Header, name string) string {
	name = strings.TrimSpace(name)
	if len(h) == 0 || name == "" {
		return ""
	}
	if v := firstNonEmptyHeaderValue(h[name]); v != "" {
		return v
	}
	canonical := textproto.CanonicalMIMEHeaderKey(name)
	if canonical != name {
		if v := firstNonEmptyHeaderValue(h[canonical]); v != "" {
			return v
		}
	}
	bestKey := ""
	bestVal := ""
	for k, vals := range h {
		if !strings.EqualFold(k, name) {
			continue
		}
		v := firstNonEmptyHeaderValue(vals)
		if v == "" {
			continue
		}
		if bestKey == "" || k < bestKey {
			bestKey = k
			bestVal = v
		}
	}
	return bestVal
}

func hasNonEmptyRequestIDHeaderValue(raw string) bool {
	for _, r := range strings.TrimSpace(raw) {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if r != ' ' && r != '\t' {
			return true
		}
	}
	return false
}

func isIgnoredHeuristicRequestIDHeader(lower string) bool {
	if _, blocked := ignoredHeuristicRequestIDHeaders[lower]; blocked {
		return true
	}
	for _, prefix := range ignoredHeuristicRequestIDHeaderPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func matchesHeuristicRequestIDHeader(lower string) bool {
	return strings.HasSuffix(lower, "-request-id") ||
		strings.HasSuffix(lower, "-requestid") ||
		strings.HasSuffix(lower, "_request_id") ||
		strings.HasSuffix(lower, "-trace-id") ||
		strings.HasSuffix(lower, "-log-id")
}

// DetectUpstreamRequestIDHeaderFromHeaders 从上游 HTTP 响应头中不区分大小写地识别
// 最合适的请求标识响应头名及全部候选列表。
func DetectUpstreamRequestIDHeaderFromHeaders(h http.Header) (string, []UpstreamRequestIDHeaderCandidate) {
	if len(h) == 0 {
		return "", nil
	}
	candidates := make([]UpstreamRequestIDHeaderCandidate, 0, 4)
	seenLower := make(map[string]struct{}, 8)

	for _, known := range knownUpstreamRequestIDHeaders {
		if !hasNonEmptyRequestIDHeaderValue(lookupHeaderCaseInsensitive(h, known)) {
			continue
		}
		lower := strings.ToLower(known)
		if _, dup := seenLower[lower]; dup {
			continue
		}
		seenLower[lower] = struct{}{}
		candidates = append(candidates, UpstreamRequestIDHeaderCandidate{
			Header: known,
			Source: "known",
		})
	}

	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		trimmedKey := strings.TrimSpace(key)
		if trimmedKey == "" || len(trimmedKey) > maxUpstreamRequestIDHeaderNameLen || !httpguts.ValidHeaderFieldName(trimmedKey) {
			continue
		}
		lower := strings.ToLower(trimmedKey)
		if _, dup := seenLower[lower]; dup {
			continue
		}
		if isIgnoredHeuristicRequestIDHeader(lower) || !matchesHeuristicRequestIDHeader(lower) {
			continue
		}
		if !hasNonEmptyRequestIDHeaderValue(firstNonEmptyHeaderValue(h[key])) {
			continue
		}
		seenLower[lower] = struct{}{}
		candidates = append(candidates, UpstreamRequestIDHeaderCandidate{
			Header: trimmedKey,
			Source: "heuristic",
		})
	}

	if len(candidates) == 0 {
		return "", nil
	}
	return candidates[0].Header, candidates
}

// UpstreamRequestIDHeaderName 返回账户指定的上游请求标识头名，未指定时为空串。
func UpstreamRequestIDHeaderName(account *Account) string {
	if account == nil {
		return ""
	}
	return strings.TrimSpace(account.GetExtraString(AccountExtraUpstreamRequestIDHeader))
}

// UpstreamRequestIDFromHeaders 从直接上游的响应头解析请求标识（头名不区分大小写）。
// 只读账户指定的头；账户未指定头名时恒为空串。
func UpstreamRequestIDFromHeaders(account *Account, h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	name := UpstreamRequestIDHeaderName(account)
	if name == "" {
		return ""
	}
	return lookupHeaderCaseInsensitive(h, name)
}

// ResolveOpsUpstreamRequestIDFromHeaders 为错误日志与上游失败事件提取单一的直接上游请求 ID：
// 1. 优先读取账户显式配置的 upstream_request_id_header（如 X-Client-Request-ID）；
// 2. 其次按 knownUpstreamRequestIDHeaders 优先级读取（中转专属头优先于通用 x-request-id）；
// 3. 自动拆分去重多值/逗号拼接头，绝不落库多个拼接 ID。
func ResolveOpsUpstreamRequestIDFromHeaders(account *Account, h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	if id := UpstreamRequestIDFromHeaders(account, h); id != "" {
		return id
	}
	for _, known := range knownUpstreamRequestIDHeaders {
		if id := lookupHeaderCaseInsensitive(h, known); hasNonEmptyRequestIDHeaderValue(id) {
			return id
		}
	}
	return ""
}

// wsFallbackResponseIDHeader is an internal-only header placed on
// OpenAIForwardResult.UpstreamHeaders (never forwarded to clients) so WS v2
// turns without an upstream request-id handshake header fall back cleanly to
// the response.created response.id.
const wsFallbackResponseIDHeader = "X-Sub2api-WS-Response-Id"

// buildWSUpstreamHeaders constructs the internal UpstreamHeaders map for a
// WebSocket turn from its HTTP 101 handshake headers and optional response.id.
func buildWSUpstreamHeaders(handshakeHeaders http.Header, responseID string) http.Header {
	responseID = strings.TrimSpace(responseID)
	if len(handshakeHeaders) == 0 && responseID == "" {
		return nil
	}
	out := make(http.Header, len(handshakeHeaders)+1)
	for k, vals := range handshakeHeaders {
		if len(vals) == 0 {
			continue
		}
		cp := make([]string, len(vals))
		copy(cp, vals)
		out[k] = cp
	}
	if responseID != "" {
		out.Set(wsFallbackResponseIDHeader, responseID)
	}
	return out
}

// usageUpstreamRequestIDPtr 生成落库到 usage_logs.upstream_request_id 的值。
// 普通 HTTP 轮次仅按账户配置的头提取；WS v2 轮次优先按账户配置头，其次标准请求
// ID 握手头，最后回退到 response.created 的 response.id。超长时截断到列宽。
func usageUpstreamRequestIDPtr(account *Account, h http.Header, wsMode bool) *string {
	id := UpstreamRequestIDFromHeaders(account, h)
	if id == "" && wsMode && len(h) > 0 {
		for _, known := range knownUpstreamRequestIDHeaders {
			if v := lookupHeaderCaseInsensitive(h, known); hasNonEmptyRequestIDHeaderValue(v) {
				id = v
				break
			}
		}
		if id == "" {
			if v := lookupHeaderCaseInsensitive(h, wsFallbackResponseIDHeader); hasNonEmptyRequestIDHeaderValue(v) {
				id = v
			}
		}
	}
	if id == "" {
		return nil
	}
	if len(id) > maxUsageUpstreamRequestIDLen {
		id = id[:maxUsageUpstreamRequestIDLen]
		for len(id) > 0 && !utf8.ValidString(id) {
			id = id[:len(id)-1]
		}
	}
	if id == "" {
		return nil
	}
	return &id
}

// ValidateUpstreamRequestIDHeaderExtra 校验并规范化 extra 中的上游请求标识头名：
// 必须是合法的 HTTP 头字段名且不超过 64 字节；空白值视为未指定并从 extra 中移除。
func ValidateUpstreamRequestIDHeaderExtra(extra map[string]any) error {
	if extra == nil {
		return nil
	}
	raw, ok := extra[AccountExtraUpstreamRequestIDHeader]
	if !ok || raw == nil {
		return nil
	}
	name, ok := raw.(string)
	if !ok {
		return infraerrors.BadRequest("INVALID_UPSTREAM_REQUEST_ID_HEADER",
			"upstream_request_id_header must be a string")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		delete(extra, AccountExtraUpstreamRequestIDHeader)
		return nil
	}
	if len(name) > maxUpstreamRequestIDHeaderNameLen || !httpguts.ValidHeaderFieldName(name) {
		return infraerrors.BadRequest("INVALID_UPSTREAM_REQUEST_ID_HEADER",
			"upstream_request_id_header must be a valid HTTP header name of at most 64 bytes")
	}
	extra[AccountExtraUpstreamRequestIDHeader] = name
	return nil
}
