package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/gin-gonic/gin"
)

// isClaudeCodeClient 判断请求是否来自真正的 Claude Code 客户端。
// 判定条件：
//  1. User-Agent 匹配 claude-cli/X.Y.Z（大小写不敏感）
//  2. metadata.user_id 符合 Claude Code 格式（legacy 或 JSON 格式）
//
// 只检查 metadata.user_id 非空不够严格：第三方工具（opencode 等）可能伪造 UA
// 并附带任意 metadata.user_id 字符串，从而绕过 mimicry。必须通过 ParseMetadataUserID
// 验证格式才能确认是真正的 Claude Code 客户端。
func isClaudeCodeClient(userAgent string, metadataUserID string) bool {
	if !claudeCliUserAgentRe.MatchString(userAgent) {
		return false
	}
	return ParseMetadataUserID(metadataUserID) != nil
}

func shouldUseClaudeCodeNoopDeltaKeepalive(userAgent string) bool {
	version := ExtractCLIVersion(userAgent)
	if version == "" {
		return false
	}
	return CompareVersions(version, claudeCodeNoopDeltaKeepaliveMinVersion) >= 0
}

func claudeCodeKeepaliveDeltaTypeForContentBlock(blockType string) string {
	switch blockType {
	case "text":
		return "text_delta"
	case "tool_use":
		return "input_json_delta"
	case "thinking":
		return "thinking_delta"
	default:
		return ""
	}
}

func claudeCodeKeepaliveFieldForDeltaType(deltaType string) string {
	switch deltaType {
	case "text_delta":
		return "text"
	case "input_json_delta":
		return "partial_json"
	case "thinking_delta":
		return "thinking"
	default:
		return ""
	}
}

func buildClaudeCodeNoopDeltaKeepalive(index int, deltaType string) (string, bool) {
	fieldName := claudeCodeKeepaliveFieldForDeltaType(deltaType)
	if fieldName == "" {
		return "", false
	}
	return fmt.Sprintf("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":%d,\"delta\":{\"type\":\"%s\",\"%s\":\"\"}}\n\n", index, deltaType, fieldName), true
}

func sseEventIndex(event map[string]any) (int, bool) {
	switch v := event["index"].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case json.Number:
		i, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	default:
		return 0, false
	}
}

// shouldRectifySignatureError 统一判断是否应触发签名整流（strip thinking blocks 并重试）。
// 根据账号类型检查对应的开关和匹配模式。
//
// mappedModel 用于按 thinking 协议族分流：passback-required (DeepSeek/Kimi/GLM 等) 上游
// 的 400 不是签名缺失问题，retry 任何 thinking 变形都会破坏「原样回传」契约——直接透传
// 错误给客户端。详见 thinking_protocol.go。
//
// Anthropic 平台账号保持官方签名校验语义：转发前不预过滤、400 后也不降级重试，
// 空/缺失签名错误原样返回客户端。
func (s *GatewayService) shouldRectifySignatureError(ctx context.Context, account *Account, respBody []byte, mappedModel string) bool {
	if !ShouldRectifyThinkingSignatureError(mappedModel) {
		return false
	}
	if account != nil && account.Platform == PlatformAnthropic {
		return false
	}
	if account.Type == AccountTypeAPIKey {
		// API Key 账号：独立开关，一次读取配置
		settings, err := s.settingService.GetRectifierSettings(ctx)
		if err != nil || !settings.Enabled || !settings.APIKeySignatureEnabled {
			return false
		}
		// 先检查内置模式（同 OAuth），再检查自定义关键词
		if s.isThinkingBlockSignatureError(respBody) {
			return true
		}
		return matchSignaturePatterns(respBody, settings.APIKeySignaturePatterns)
	}
	// OAuth/SetupToken/Upstream/Bedrock 等：保持原有行为（内置模式 + 原开关）
	return s.isThinkingBlockSignatureError(respBody) && s.settingService.IsSignatureRectifierEnabled(ctx)
}

// isSignatureErrorPattern 仅做模式匹配，不检查开关。
// 用于已进入重试流程后的二阶段检测（此时开关已在首次调用时验证过）。
func (s *GatewayService) isSignatureErrorPattern(ctx context.Context, account *Account, respBody []byte) bool {
	if s.isThinkingBlockSignatureError(respBody) {
		return true
	}
	if account.Type == AccountTypeAPIKey {
		settings, err := s.settingService.GetRectifierSettings(ctx)
		if err != nil {
			return false
		}
		return matchSignaturePatterns(respBody, settings.APIKeySignaturePatterns)
	}
	return false
}

// matchSignaturePatterns 检查响应体是否匹配自定义关键词列表（不区分大小写）。
func matchSignaturePatterns(respBody []byte, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	bodyLower := strings.ToLower(string(respBody))
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.Contains(bodyLower, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

// isThinkingBlockSignatureError 检测是否是thinking block相关错误
// 这类错误可以通过过滤thinking blocks并重试来解决
func (s *GatewayService) isThinkingBlockSignatureError(respBody []byte) bool {
	msg := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
	if msg == "" {
		return false
	}

	// 检测signature相关的错误（更宽松的匹配）
	// 例如: "Invalid `signature` in `thinking` block", "***.signature" 等
	if strings.Contains(msg, "signature") {
		return true
	}

	// 检测 thinking block 顺序/类型错误
	// 例如: "Expected `thinking` or `redacted_thinking`, but found `text`"
	if strings.Contains(msg, "expected") && (strings.Contains(msg, "thinking") || strings.Contains(msg, "redacted_thinking")) {
		logger.LegacyPrintf("service.gateway", "[SignatureCheck] Detected thinking block type error")
		return true
	}

	// 检测 thinking block 被修改的错误
	// 例如: "thinking or redacted_thinking blocks in the latest assistant message cannot be modified"
	if strings.Contains(msg, "cannot be modified") && (strings.Contains(msg, "thinking") || strings.Contains(msg, "redacted_thinking")) {
		logger.LegacyPrintf("service.gateway", "[SignatureCheck] Detected thinking block modification error")
		return true
	}

	// 检测空消息内容错误（可能是过滤 thinking blocks 后导致的，或客户端发送了空 text block）
	// 例如: "all messages must have non-empty content"
	//       "messages: text content blocks must be non-empty"
	if strings.Contains(msg, "non-empty content") || strings.Contains(msg, "empty content") ||
		strings.Contains(msg, "content blocks must be non-empty") {
		logger.LegacyPrintf("service.gateway", "[SignatureCheck] Detected empty content error")
		return true
	}

	// 检测 thinking block 缺少 thinking 字段的错误（跨模型切换时常见：
	// 其他模型回过的 assistant 历史里有 type=thinking 但没有 thinking 文本，
	// 喂给开启 extended thinking 的 claude 时会被拒）
	// 例如: "messages.1.content.0.thinking: each thinking block must contain thinking"
	if strings.Contains(msg, "thinking block must contain") {
		logger.LegacyPrintf("service.gateway", "[SignatureCheck] Detected thinking block missing content error")
		return true
	}

	return false
}

// sanitizeStreamError 返回不含网络地址的客户端可见错误描述。
// 默认 (*net.OpError).Error() 会拼接 Source/Addr 字段，泄露内部 IP/端口与上游
// 服务器地址（例如 "read tcp 10.0.0.1:54321->52.1.2.3:443: read: connection
// reset by peer"）。该函数只保留可识别的错误类别，原始 err 仍在调用点写入日志。
func sanitizeStreamError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected EOF"
	case errors.Is(err, io.EOF):
		return "EOF"
	case errors.Is(err, ErrUpstreamContextCanceled):
		return "upstream canceled"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection reset by peer"
	case errors.Is(err, syscall.ECONNABORTED):
		return "connection aborted"
	case errors.Is(err, syscall.ETIMEDOUT):
		return "connection timed out"
	case errors.Is(err, syscall.EPIPE):
		return "broken pipe"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	}
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			if netErr.Op != "" {
				return netErr.Op + " timeout"
			}
			return "i/o timeout"
		}
		if netErr.Op != "" {
			return netErr.Op + " network error"
		}
	}
	return "upstream connection error"
}

// ExtractUpstreamErrorMessage 从上游响应体中提取错误消息
// 支持 Claude 风格的错误格式：{"type":"error","error":{"type":"...","message":"..."}}
func ExtractUpstreamErrorMessage(body []byte) string {
	return extractUpstreamErrorMessage(body)
}

// SanitizeUpstreamErrorMessage redacts sensitive query parameter values before
// an upstream error message is recorded or returned to a client.
func SanitizeUpstreamErrorMessage(message string) string {
	return sanitizeUpstreamErrorMessage(message)
}

func extractUpstreamErrorMessage(body []byte) string {
	// Claude 风格：{"type":"error","error":{"type":"...","message":"..."}}
	if m := gjson.GetBytes(body, "error.message").String(); strings.TrimSpace(m) != "" {
		inner := strings.TrimSpace(m)
		// 有些上游会把完整 JSON 作为字符串塞进 message
		if strings.HasPrefix(inner, "{") {
			if innerMsg := gjson.Get(inner, "error.message").String(); strings.TrimSpace(innerMsg) != "" {
				return innerMsg
			}
		}
		return m
	}

	// 字符串 error 风格：{"error":"Overloaded"}
	if errVal := gjson.GetBytes(body, "error"); errVal.Type == gjson.String && strings.TrimSpace(errVal.Str) != "" {
		return errVal.Str
	}

	// ChatGPT 内部 API 风格：{"detail":"..."}
	if d := gjson.GetBytes(body, "detail").String(); strings.TrimSpace(d) != "" {
		return d
	}

	// 兜底：尝试顶层 message
	return gjson.GetBytes(body, "message").String()
}

// IsPassthroughJSONErrorBody reports whether body is a valid JSON object
// suitable for verbatim passthrough on unredacted Anthropic passthrough errors
// (excluding empty bodies, plain text, and proxy/WAF HTML error pages).
func IsPassthroughJSONErrorBody(body []byte) bool {
	return isPassthroughJSONErrorBody(body)
}

func isPassthroughJSONErrorBody(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return false
	}
	return gjson.ValidBytes(trimmed)
}

// ResolvePassthroughJSONContentType returns a safe JSON Content-Type header
// preserved from upstream headers, defaulting to "application/json".
func ResolvePassthroughJSONContentType(headers http.Header) string {
	if headers != nil {
		if ct := strings.TrimSpace(headers.Get("Content-Type")); ct != "" && !strings.ContainsAny(ct, "\r\n") {
			mediaType, _, err := mime.ParseMediaType(ct)
			if err == nil && (mediaType == "application/json" ||
				(strings.HasPrefix(mediaType, "application/") && strings.HasSuffix(mediaType, "+json"))) {
				return ct
			}
		}
	}
	return "application/json"
}

func canPassthroughRawAnthropicError(c *gin.Context, account *Account, statusCode int, body []byte) bool {
	if account == nil || !account.IsAnthropicAPIKeyPassthroughEnabled() {
		return false
	}
	if statusCode < http.StatusBadRequest || statusCode > 599 {
		return false
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return false
	}
	if ContextShouldRedactUpstreamErrors(c) {
		return false
	}
	if IsUpstreamFinancialError(statusCode, body) || IsUpstreamRequestBodyBudgetExhausted(body) {
		return false
	}
	return isPassthroughJSONErrorBody(body)
}

const upstreamBillingAccountFrozenRefCode int64 = 400901

func isUpstreamBillingAccountFrozen(body []byte) bool {
	if len(bytes.TrimSpace(body)) == 0 {
		return false
	}
	if isUpstreamBillingAccountFrozenNode(gjson.ParseBytes(body)) {
		return true
	}
	inner := strings.TrimSpace(gjson.GetBytes(body, "error.message").String())
	if strings.HasPrefix(inner, "{") && isUpstreamBillingAccountFrozenNode(gjson.Parse(inner)) {
		return true
	}
	return isUpstreamBillingAccountFrozenMessage(extractUpstreamErrorMessage(body))
}

func isUpstreamBillingAccountFrozenNode(node gjson.Result) bool {
	if !node.Exists() {
		return false
	}
	if isUpstreamBillingAccountFrozenRefCode(node.Get("ref_code")) ||
		isUpstreamBillingAccountFrozenRefCode(node.Get("error.ref_code")) {
		return true
	}
	code := strings.ToLower(strings.TrimSpace(firstNonEmpty(
		node.Get("code").String(),
		node.Get("error.code").String(),
	)))
	if code != "billing" {
		return false
	}
	return isUpstreamBillingAccountFrozenMessage(firstNonEmpty(
		node.Get("message").String(),
		node.Get("error.message").String(),
	))
}

func isUpstreamBillingAccountFrozenRefCode(v gjson.Result) bool {
	return upstreamRefCodeEquals(v, upstreamBillingAccountFrozenRefCode)
}

func upstreamRefCodeEquals(v gjson.Result, want int64) bool {
	if !v.Exists() {
		return false
	}
	switch v.Type {
	case gjson.Number:
		return v.Int() == want
	case gjson.String:
		n, err := strconv.ParseInt(strings.TrimSpace(v.String()), 10, 64)
		return err == nil && n == want
	default:
		return false
	}
}

func isUpstreamBillingAccountFrozenMessage(msg string) bool {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "\u8ba1\u8d39\u8d26\u6237\u5df2\u88ab\u51bb\u7ed3") {
		return true
	}
	low := strings.ToLower(msg)
	return strings.Contains(low, "billing account has been frozen") ||
		strings.Contains(low, "billing account is frozen")
}

// DeepSeek 400001「已达到使用限制或余额不足」是账号额度耗尽，不是参数 400。
// 必须同时命中 ref_code 和这句话，避免把其它 invalid 400 当成停号。
const upstreamUsageLimitExhaustedRefCode int64 = 400001

func isUpstreamUsageLimitExhausted(body []byte) bool {
	if len(bytes.TrimSpace(body)) == 0 {
		return false
	}
	if isUpstreamUsageLimitExhaustedNode(gjson.ParseBytes(body)) {
		return true
	}
	inner := strings.TrimSpace(gjson.GetBytes(body, "error.message").String())
	return strings.HasPrefix(inner, "{") && isUpstreamUsageLimitExhaustedNode(gjson.Parse(inner))
}

func isUpstreamUsageLimitExhaustedNode(node gjson.Result) bool {
	if !node.Exists() {
		return false
	}
	if !upstreamRefCodeEquals(node.Get("ref_code"), upstreamUsageLimitExhaustedRefCode) &&
		!upstreamRefCodeEquals(node.Get("error.ref_code"), upstreamUsageLimitExhaustedRefCode) {
		return false
	}
	return isUpstreamUsageLimitExhaustedMessage(firstNonEmpty(
		node.Get("message").String(),
		node.Get("error.message").String(),
	))
}

func isUpstreamUsageLimitExhaustedMessage(msg string) bool {
	return strings.Contains(strings.TrimSpace(msg), "\u5df2\u8fbe\u5230\u4f7f\u7528\u9650\u5236\u6216\u4f59\u989d\u4e0d\u8db3")
}

func extractUpstreamErrorCode(body []byte) string {
	if code := strings.TrimSpace(gjson.GetBytes(body, "error.code").String()); code != "" {
		return code
	}

	inner := strings.TrimSpace(gjson.GetBytes(body, "error.message").String())
	if !strings.HasPrefix(inner, "{") {
		return ""
	}

	if code := strings.TrimSpace(gjson.Get(inner, "error.code").String()); code != "" {
		return code
	}

	if lastBrace := strings.LastIndex(inner, "}"); lastBrace >= 0 {
		if code := strings.TrimSpace(gjson.Get(inner[:lastBrace+1], "error.code").String()); code != "" {
			return code
		}
	}

	return ""
}

func isCountTokensUnsupported404(statusCode int, body []byte) bool {
	if statusCode != http.StatusNotFound {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "/v1/messages/count_tokens") {
		return true
	}
	return strings.Contains(msg, "count_tokens") && strings.Contains(msg, "not found")
}

func (s *GatewayService) readUpstreamErrorBody(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	limit := gatewayUpstreamErrorBodyReadLimit
	if s != nil && s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody && s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes > int(limit) {
		limit = int64(s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func (s *GatewayService) handleErrorResponse(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, requestedModel ...string) (*ForwardResult, error) {
	// Upstream returned a non-success HTTP status; count Ollama Cloud activity.
	scheduleOllamaCloudUsageActivity(s.deferredService, account)
	body, readErr := s.readUpstreamErrorBody(resp)
	defer GuardUpstreamFinancialError(c, resp.StatusCode, body)()
	if readErr != nil {
		// 读取失败时 body 可能被截断，错误分类会基于不完整数据；记录日志以便排查，
		// 避免静默吞掉导致误判。
		logger.LegacyPrintf("service.gateway", "[Forward] Failed to fully read upstream error body: Account=%d(%s) Status=%d err=%v",
			account.ID, account.Name, resp.StatusCode, readErr)
	}

	// 调试日志：打印上游错误响应
	logger.LegacyPrintf("service.gateway", "[Forward] Upstream error (non-retryable): Account=%d(%s) Status=%d RequestID=%s Body=%s",
		account.ID, account.Name, resp.StatusCode, resp.Header.Get("x-request-id"), truncateString(string(body), 1000))

	rawUpstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	upstreamMsg := sanitizeUpstreamErrorMessage(rawUpstreamMsg)

	// Print a compact upstream request fingerprint when we hit the Claude Code OAuth
	// credential scope error. This avoids requiring env-var tweaks in a fixed deploy.
	if isClaudeCodeCredentialScopeError(upstreamMsg) && c != nil {
		if v, ok := c.Get(claudeMimicDebugInfoKey); ok {
			if line := resolveClaudeMimicDebugInfo(v); strings.TrimSpace(line) != "" {
				logger.LegacyPrintf("service.gateway", "[ClaudeMimicDebugOnError] status=%d request_id=%s %s",
					resp.StatusCode,
					resp.Header.Get("x-request-id"),
					line,
				)
			}
		}
	}

	// Enrich Ops error logs with upstream status + message, and optionally a truncated body snippet.
	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  resp.Header.Get("x-request-id"),
		Kind:               "http_error",
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})

	safeguardHit := MarkClaudeSafeguardError(c, claudeAccountPlatform(account), resp.StatusCode, body, nil)

	// 处理上游错误，标记账号状态（请求级 Safeguard 拦截不冷却/禁用账号，避免自定义规则误伤）
	shouldDisable := false
	if !safeguardHit && s.rateLimitService != nil {
		if len(requestedModel) > 0 {
			shouldDisable = s.rateLimitService.HandleUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, requestedModel[0])
		} else {
			shouldDisable = s.rateLimitService.HandleUpstreamError(ctx, account, resp.StatusCode, resp.Header, body)
		}
	}
	if shouldDisable {
		return nil, &UpstreamFailoverError{
			StatusCode:           resp.StatusCode,
			ResponseBody:         body,
			ResponseHeaders:      resp.Header.Clone(),
			AnthropicPassthrough: account != nil && account.IsAnthropicAPIKeyPassthroughEnabled(),
		}
	}

	MarkResponseCommitted(c)

	// 记录上游错误响应体摘要便于排障（可选：由配置控制；不回显到客户端）
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		logger.LegacyPrintf("service.gateway",
			"Upstream error %d (account=%d platform=%s type=%s): %s",
			resp.StatusCode,
			account.ID,
			account.Platform,
			account.Type,
			truncateForLog(body, s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes),
		)
	}

	// 非 failover 错误也支持错误透传规则匹配。
	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c,
		account.Platform,
		resp.StatusCode,
		body,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed",
	); matched {
		c.JSON(status, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    errType,
				"message": ClientUpstreamErrorMessageForContext(c, errMsg),
			},
		})

		summary := upstreamMsg
		if summary == "" {
			summary = errMsg
		}
		if summary == "" {
			return nil, fmt.Errorf("upstream error: %d (passthrough rule matched)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (passthrough rule matched) message=%s", resp.StatusCode, summary)
	}
	if canPassthroughRawAnthropicError(c, account, resp.StatusCode, body) {
		copySafeRetryAfterHeader(c, resp.Header)
		s.WriteAnthropicPassthroughErrorHeaders(c, c.Writer.Header(), resp.Header)
		contentType := ResolvePassthroughJSONContentType(resp.Header)
		c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
		summary := upstreamMsg
		if summary == "" {
			summary = truncateForLog(body, 512)
		}
		if summary == "" {
			return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, summary)
	}
	if resp.StatusCode == http.StatusUnprocessableEntity && !isOpenAIDeterministicClientErrorMessage("", body) {
		c.JSON(http.StatusBadGateway, gin.H{"type": "error", "error": gin.H{
			"type": "upstream_error", "message": "Upstream request failed",
		}})
		return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
	}

	// 根据状态码返回适当的自定义错误响应（不透传上游详细信息）
	var errType, errMsg string
	var statusCode int

	switch resp.StatusCode {
	case 400:
		c.Data(http.StatusBadRequest, "application/json", sanitizeClientUpstreamErrorBodyForContext(c, http.StatusBadRequest, body))
		summary := upstreamMsg
		if summary == "" {
			summary = truncateForLog(body, 512)
		}
		if summary == "" {
			return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, summary)
	default:
		// Bedrock 内容过滤是请求级的确定性结果，按请求错误返回，客户端不应原样重试。
		if account.IsBedrock() && isBedrockContentFilterError(resp.StatusCode, body) && upstreamMsg != "" {
			statusCode = http.StatusBadRequest
			errType = "invalid_request_error"
			errMsg = upstreamMsg
			break
		}
		statusCode, errType, _, errMsg = WrapUpstreamErrorForClientWithContext(c, resp.StatusCode, body)
		if !IsUpstreamFinancialError(resp.StatusCode, body) && !IsUpstreamRequestBodyBudgetExhausted(body) {
			if ContextShouldRedactUpstreamErrors(c) {
				if strings.TrimSpace(upstreamMsg) != "" {
					errMsg = upstreamMsg
				}
			} else if rawUpstreamMsg != "" {
				errMsg = rawUpstreamMsg
			}
		}
	}

	c.JSON(statusCode, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessageForContext(c, errMsg),
		},
	})

	if upstreamMsg == "" {
		return nil, fmt.Errorf("upstream error: %d", resp.StatusCode)
	}
	return nil, fmt.Errorf("upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
}

func (s *GatewayService) handleRetryExhaustedSideEffects(ctx context.Context, resp *http.Response, account *Account) {
	body, _ := s.readUpstreamErrorBody(resp)
	statusCode := resp.StatusCode

	// OAuth/Setup Token 账号的 403：标记账号异常
	if account.IsOAuth() && statusCode == 403 {
		s.rateLimitService.HandleUpstreamError(ctx, account, statusCode, resp.Header, body)
		logger.LegacyPrintf("service.gateway", "Account %d: marked as error after %d retries for status %d", account.ID, maxRetryAttempts, statusCode)
	} else {
		// API Key 未配置错误码：不标记账号状态
		logger.LegacyPrintf("service.gateway", "Account %d: upstream error %d after %d retries (not marking account)", account.ID, statusCode, maxRetryAttempts)
	}
}

func (s *GatewayService) handleFailoverSideEffects(ctx context.Context, resp *http.Response, account *Account, requestedModel ...string) {
	if s.rateLimitService == nil {
		return
	}
	body, _ := s.readUpstreamErrorBody(resp)
	if len(requestedModel) > 0 {
		s.rateLimitService.HandleUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, requestedModel[0])
		return
	}
	s.rateLimitService.HandleUpstreamError(ctx, account, resp.StatusCode, resp.Header, body)
}

// handleRetryExhaustedError 处理重试耗尽后的错误
// OAuth 403：标记账号异常
// API Key 未配置错误码：仅返回错误，不标记账号
func (s *GatewayService) handleRetryExhaustedError(ctx context.Context, resp *http.Response, c *gin.Context, account *Account) (*ForwardResult, error) {
	MarkResponseCommitted(c)
	// Capture upstream error body before side-effects consume the stream.
	respBody, _ := s.readUpstreamErrorBody(resp)
	defer GuardUpstreamFinancialError(c, resp.StatusCode, respBody)()
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(respBody))

	safeguardHit := MarkClaudeSafeguardError(c, claudeAccountPlatform(account), resp.StatusCode, respBody, nil)
	if !safeguardHit {
		s.handleRetryExhaustedSideEffects(ctx, resp, account)
	}

	upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
	upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)

	if isClaudeCodeCredentialScopeError(upstreamMsg) && c != nil {
		if v, ok := c.Get(claudeMimicDebugInfoKey); ok {
			if line := resolveClaudeMimicDebugInfo(v); strings.TrimSpace(line) != "" {
				logger.LegacyPrintf("service.gateway", "[ClaudeMimicDebugOnError] status=%d request_id=%s %s",
					resp.StatusCode,
					resp.Header.Get("x-request-id"),
					line,
				)
			}
		}
	}

	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(respBody), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  resp.Header.Get("x-request-id"),
		Kind:               "retry_exhausted",
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})

	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		logger.LegacyPrintf("service.gateway",
			"Upstream error %d retries_exhausted (account=%d platform=%s type=%s): %s",
			resp.StatusCode,
			account.ID,
			account.Platform,
			account.Type,
			truncateForLog(respBody, s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes),
		)
	}

	copySafeRetryAfterHeader(c, resp.Header)

	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c,
		account.Platform,
		resp.StatusCode,
		respBody,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed after retries",
	); matched {
		c.JSON(status, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    errType,
				"message": ClientUpstreamErrorMessageForContext(c, errMsg),
			},
		})

		summary := upstreamMsg
		if summary == "" {
			summary = errMsg
		}
		if summary == "" {
			return nil, fmt.Errorf("upstream error: %d (retries exhausted, passthrough rule matched)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (retries exhausted, passthrough rule matched) message=%s", resp.StatusCode, summary)
	}

	if canPassthroughRawAnthropicError(c, account, resp.StatusCode, respBody) {
		s.WriteAnthropicPassthroughErrorHeaders(c, c.Writer.Header(), resp.Header)
		contentType := ResolvePassthroughJSONContentType(resp.Header)
		c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, respBody))
		if upstreamMsg == "" {
			return nil, fmt.Errorf("upstream error: %d (retries exhausted)", resp.StatusCode)
		}
		return nil, fmt.Errorf("upstream error: %d (retries exhausted) message=%s", resp.StatusCode, upstreamMsg)
	}

	// 重试耗尽：返回最后一次上游重试的真实状态码与错误消息（401/403 仍折为 502 防误导客户端鉴权）
	statusCode, errType, _, errMsg := WrapUpstreamErrorForClientWithContext(c, resp.StatusCode, respBody)
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		if strings.TrimSpace(errMsg) == "" || strings.EqualFold(errMsg, "Forbidden") {
			errMsg = "Upstream request failed"
		}
		statusCode = http.StatusBadGateway
		errType = "upstream_error"
	}
	c.JSON(statusCode, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessageForContext(c, errMsg),
		},
	})

	if upstreamMsg == "" {
		return nil, fmt.Errorf("upstream error: %d (retries exhausted)", resp.StatusCode)
	}
	return nil, fmt.Errorf("upstream error: %d (retries exhausted) message=%s", resp.StatusCode, upstreamMsg)
}

func copySafeRetryAfterHeader(c *gin.Context, headers http.Header) {
	if c == nil || headers == nil {
		return
	}
	retryAfter := strings.TrimSpace(headers.Get("Retry-After"))
	if retryAfter == "" || len(retryAfter) > 128 || strings.ContainsAny(retryAfter, "\r\n") || !isSafeRetryAfterValue(retryAfter) {
		return
	}
	c.Header("Retry-After", retryAfter)
}

func isSafeRetryAfterValue(value string) bool {
	digitsOnly := true
	for _, char := range value {
		if char < '0' || char > '9' {
			digitsOnly = false
			break
		}
	}
	if digitsOnly {
		seconds, err := strconv.ParseUint(value, 10, 32)
		return err == nil && seconds <= uint64((7*24*time.Hour)/time.Second)
	}
	retryAt, err := http.ParseTime(value)
	if err != nil {
		return false
	}
	return !retryAt.After(time.Now().Add(7 * 24 * time.Hour))
}

// streamingResult 流式响应结果
type streamingResult struct {
	usage            *ClaudeUsage
	firstTokenMs     *int
	clientDisconnect bool // 客户端是否在流式传输过程中断开
	// Only errors received from the upstream waive billing; local stream failures do not.
	nonBillableUpstreamError bool
	// incompleteStream 表示流在没有终帧的情况下结束，上游不会再报 usage。
	incompleteStream bool
	// progress 记录上游已产出的内容，供无 usage 时估算输出。
	progress *anthropicStreamProgress
}

// hasObservedTokens 报告流式过程中是否已观测到任何上游计量的用量。
//
// 内置检索（usage.server_tool_use.web_search_requests）也是一次已经发生并被上游
// 计费的动作：流在终帧前断掉时，只要它已经上报过，就必须保留按次费用
// （issue #491 边际审查项：流式中断不得漏收）。
func (u *ClaudeUsage) hasObservedTokens() bool {
	return u.hasObservedTokensForAccount(nil)
}

func (u *ClaudeUsage) hasObservedTokensForAccount(account *Account) bool {
	if u == nil {
		return false
	}
	return u.InputTokens > 0 || u.OutputTokens > 0 ||
		u.CacheCreationInputTokens > 0 || u.CacheReadInputTokens > 0 ||
		u.CacheCreation5mTokens > 0 || u.CacheCreation1hTokens > 0 ||
		u.ImageOutputTokens > 0 || anthropicNativeSearchCount(account, u.WebSearchRequests) > 0
}

// partialStreamUsageResult 在流式转发中途出错时，把已观测到 usage 的部分结果包装为
// ForwardResult（与错误一起返回给 handler 记录）。上游一旦下发过 message_start，
// input/cache token 就已计量，直接丢弃会让请求完全漏记漏计费（issue #5148）。
// 无已观测 usage 时返回 nil。
//
// 不变式：UpstreamFailoverError 必须保持 result=nil——failover 重试成功后按成功请求
// 计费，若同时返回部分 usage 会造成双重计费，此处显式拦截兜底。
//
// 例外——流式补扣失败主动中止（ErrBalanceWithholdingFailed）时保留
// result，让统一计费任务记录诊断信息并完成幂等结算。若上游未返回
// usage，actual=0 会释放整笔预扣；不得把预扣额写成实际消费。failover
// 仍恒返回 nil，避免重试成功后双重计费。
func partialStreamUsageResult(c *gin.Context, resp *http.Response, streamResult *streamingResult, model, upstreamModel string, startTime time.Time, err error) *ForwardResult {
	return partialStreamUsageResultForAccount(c, resp, nil, streamResult, model, upstreamModel, startTime, err)
}

func partialStreamUsageResultForAccount(c *gin.Context, resp *http.Response, account *Account, streamResult *streamingResult, model, upstreamModel string, startTime time.Time, err error) *ForwardResult {
	if streamResult == nil {
		return nil
	}
	var failoverErr *UpstreamFailoverError
	if errors.As(err, &failoverErr) {
		return nil
	}
	if !streamResult.usage.hasObservedTokensForAccount(account) && !isBalanceHoldTopUpError(err) {
		return nil
	}
	var streamErr *AnthropicPassthroughStreamError
	nonBillable := streamResult.nonBillableUpstreamError || errors.As(err, &streamErr)
	return &ForwardResult{
		NonBillableUpstreamError:      nonBillable,
		RequestID:                     resp.Header.Get("x-request-id"),
		ResponseMsgID:                 observedUpstreamResponseMessageID(c),
		UpstreamHeaders:               resp.Header,
		Usage:                         *streamResult.usage,
		Model:                         model,
		UpstreamModel:                 upstreamModel,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
		Stream:                        true,
		Duration:                      time.Since(startTime),
		FirstTokenMs:                  streamResult.firstTokenMs,
		ClientDisconnect:              streamResult.clientDisconnect,
		IncompleteStream:              streamResult.incompleteStream && !nonBillable,
		SearchCount:                   anthropicNativeSearchCount(account, streamResult.usage.WebSearchRequests),
	}
}

func (s *GatewayService) handleStreamingResponse(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, startTime time.Time, originalModel, mappedModel string, mimicClaudeCode bool) (result *streamingResult, err error) {
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	// 更新5h窗口状态
	s.rateLimitService.UpdateSessionWindow(ctx, account, resp.Header)

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}

	// 设置SSE响应头
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	// 透传其他响应头
	if v := resp.Header.Get("x-request-id"); v != "" {
		c.Header("x-request-id", v)
	}
	// 上游已确认 200 + SSE，解锁 handler 层的 pre-header keepalive 门控。
	ArmOpenAIStreamSSEKeepalive(c)

	w := c.Writer
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	directOutcome := newDirectStreamOutcome(ctx, c, resp)
	defer directOutcome.Finish()

	clientOutputCommitted := false
	if isPreOutputFailoverDisabled(ctx) {
		clientOutputCommitted = true
		TriggerRequestBodyRelease(ctx, c, account)
	}

	usage := &ClaudeUsage{}
	ttft := streamengine.NewTTFTTracker(startTime)
	// 流式预扣补扣：仅当请求持有带 tracker 的活动预扣 guard 时非空；逐帧仅整数
	// 累加，跨输出窗口时才原子补扣一次，补扣失败中止上游流。
	streamBalanceGuardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(ctx, c)
	scanner := bufio.NewScanner(newUpstreamErrorFrameReader(resp.Body, resolveUpstreamResponseReadLimit(s.cfg)))
	// 设置更大的buffer以处理长行
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil {
		maxLineSize = streamengine.ResolveMaxLineSize(s.cfg.Gateway.MaxLineSize, defaultMaxLineSize)
	}
	scanBuf := streamengine.GetScannerBuf64K()
	streamengine.AttachScannerBuffer(scanner, scanBuf[:], maxLineSize)

	// 独立 goroutine 读取上游，避免读取阻塞导致超时/keepalive无法处理
	pump := streamengine.StartLinePump(streamengine.LinePumpConfig{
		Source:        scanner,
		Closer:        resp.Body,
		ScannerBuf:    scanBuf,
		CanonicalLine: streamengine.CanonicalAnthropicEventLineBytes,
		PanicError:    errGatewaySSEPanic,
		OnPanic: func(recovered any) {
			logSSEReaderPanic("service.gateway", "Gateway", recovered)
		},
	})
	defer pump.Stop()

	var cfgIntervalSec, cfgKeepaliveSec int
	if s.cfg != nil {
		cfgIntervalSec = s.cfg.Gateway.StreamDataIntervalTimeout
		cfgKeepaliveSec = s.cfg.Gateway.StreamKeepaliveInterval
	}
	// 仅监控上游数据间隔超时，避免下游写入阻塞导致误判
	streamInterval := streamengine.ResolveDataIntervalTimeout(cfgIntervalSec, false)
	watchdog := streamengine.NewIntervalTicker(streamInterval)
	defer watchdog.Stop()

	// 下游 keepalive：防止代理/Cloudflare Tunnel 因连接空闲而断开
	keepaliveInterval := streamengine.ResolveKeepaliveInterval(cfgKeepaliveSec)
	keepalive := streamengine.NewKeepaliveTimer(keepaliveInterval)
	defer keepalive.Stop()
	lastDataAt := time.Now()
	toolRewrite := toolNameRewriteFromContext(c)
	firstEventFlushed := false
	unflushedOutput := false
	var pendingRingEndPos uint64

	// 仅发送一次错误事件，避免多次写入导致协议混乱（写失败时尽力通知客户端）。
	// 事件格式遵循 Anthropic SSE 标准：{"type":"error","error":{"type":<reason>,"message":<message>}}
	// 这样 Anthropic SDK / Claude Code 等客户端能按标准 error 类型解析，UI 能显示具体错误文案，
	// 服务端 ExtractUpstreamErrorMessage 也能从透传的 body 中提取 message。
	errorEventSent := false
	sendErrorEvent := func(reason, message string) bool {
		if errorEventSent {
			return false
		}
		errorEventSent = true
		directOutcome.Enable()
		directOutcome.MarkFailed()
		if _, werr := w.Write(streamengine.FormatAnthropicErrorSSE(reason, message)); werr != nil {
			return false
		}
		directOutcome.MarkOutputCommitted()
		flusher.Flush()
		MarkResponseCommitted(c)
		if !clientOutputCommitted {
			clientOutputCommitted = true
			TriggerRequestBodyRelease(ctx, c, account)
		}
		return true
	}

	needModelReplace := originalModel != mappedModel
	clientDisconnected := false // 客户端断开标志；断开后立即关闭上游，不再排空
	sawTerminalEvent := false
	progress := &anthropicStreamProgress{}
	runawayOutputLimit := resolveRunawayStreamOutputLimit(resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel))
	clientWatch := newAnthropicClientWatch(ctx, c, resp.Body)
	defer clientWatch.stop()
	defer func() {
		if result != nil {
			result.progress = progress
			result.incompleteStream = err != nil && !sawTerminalEvent
		}
	}()
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	// 客户端已走：立刻关上游。已读入队列的帧仍会处理，已到达的终帧保留真实 usage。
	markClientGone := func(reason string) {
		if clientDisconnected {
			return
		}
		clientDisconnected = true
		clientWatch.markGone()
		logger.LegacyPrintf("service.gateway", "Client disconnected during streaming (%s), upstream connection closed: account=%d model=%s", reason, accountID, originalModel)
	}
	useNoopDeltaKeepalive := c != nil && c.Request != nil && shouldUseClaudeCodeNoopDeltaKeepalive(c.GetHeader("User-Agent"))
	noopDeltaKeepaliveBlockIndex := -1
	noopDeltaKeepaliveDeltaType := ""

	pendingEventLines := make([]string, 0, 4)
	lastObservedOutputBytes := 0
	var sseWriteBuf []byte
	var sseUnescapeBuf []byte

	const sseLoopScratchRetainCap = 64 << 10

	formatSSEBlock := func(eventName, payload string) []byte {
		need := len("data: \n\n") + len(payload)
		if eventName != "" {
			need += len("event: \n") + len(eventName)
		}
		buf := slices.Grow(sseWriteBuf[:0], need)
		if eventName != "" {
			buf = append(buf, "event: "...)
			buf = append(buf, eventName...)
			buf = append(buf, '\n')
		}
		buf = append(buf, "data: "...)
		buf = append(buf, payload...)
		buf = append(buf, '\n', '\n')
		sseWriteBuf = buf
		return buf
	}

	processSSEEvent := func(lines []string) ([]byte, bool, bool, *sseUsagePatch, error) {
		lastObservedOutputBytes = 0
		if len(lines) == 0 {
			return nil, false, false, nil, nil
		}

		eventName := ""
		dataLine := ""
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "event:") {
				eventName = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
				continue
			}
			// 等价于原来的 `^data:\s*` 正则，但不必跑两趟正则引擎：
			// 每个 SSE 事件都会走到这里，长回答动辄上千帧。
			if dataLine == "" {
				if rest, ok := strings.CutPrefix(trimmed, "data:"); ok {
					dataLine = strings.TrimLeft(rest, " \t\n\f\r")
				}
			}
		}

		if eventName == "error" || (eventName == "" && strings.HasPrefix(strings.TrimSpace(dataLine), "{") && strings.EqualFold(strings.TrimSpace(gjson.Get(dataLine, "type").String()), "error")) {
			return nil, dataLine != "", false, nil, &sseStreamErrorEventError{RawData: strings.Clone(dataLine)}
		}

		if dataLine == "" {
			need := 2
			for _, line := range lines {
				need += len(line) + 1
			}
			buf := slices.Grow(sseWriteBuf[:0], need)
			for i, line := range lines {
				if i > 0 {
					buf = append(buf, '\n')
				}
				buf = append(buf, line...)
			}
			buf = append(buf, '\n', '\n')
			sseWriteBuf = buf
			return buf, false, false, nil, nil
		}

		if dataLine == "[DONE]" {
			sawTerminalEvent = true
			directOutcome.MarkCompleted()
			return formatSSEBlock(eventName, dataLine), true, true, nil, nil
		}

		dataBytes := unsafe.Slice(unsafe.StringData(dataLine), len(dataLine))

		// Fast path for 98%+ high-frequency SSE frames (content_block_delta, ping,
		// content_block_stop, message_stop, content_block_start) without map[string]any
		// unmarshaling or redundant gjson/validJSON rescans (RFC 8259 validated in-pass).
		if fast, handled := scanAnthropicFastSSEFrame(dataLine, dataBytes); handled {
			eventType := fast.eventType
			if eventName == "" {
				eventName = eventType
			}
			switch eventType {
			case "content_block_delta":
				lastObservedOutputBytes, sseUnescapeBuf = observeAnthropicFastDeltaProgress(progress, fast.deltaType, fast.deltaPayloadRaw, sseUnescapeBuf)
				if cap(sseUnescapeBuf) > sseLoopScratchRetainCap {
					sseUnescapeBuf = nil
				}
				if lastObservedOutputBytes > 0 && fast.deltaType == "text_delta" {
					directOutcome.Enable()
					directOutcome.MarkTextDelta()
				}
				if useNoopDeltaKeepalive && fast.hasIndex && claudeCodeKeepaliveFieldForDeltaType(fast.deltaType) != "" {
					noopDeltaKeepaliveBlockIndex = fast.index
					noopDeltaKeepaliveDeltaType = strings.Clone(fast.deltaType)
				}
			case "content_block_start":
				lastObservedOutputBytes, sseUnescapeBuf = observeAnthropicFastStartProgress(progress, fast.blockType, fast.blockPayloadRaw, sseUnescapeBuf)
				if cap(sseUnescapeBuf) > sseLoopScratchRetainCap {
					sseUnescapeBuf = nil
				}
				if useNoopDeltaKeepalive && fast.hasIndex {
					noopDeltaKeepaliveBlockIndex = -1
					noopDeltaKeepaliveDeltaType = ""
					if deltaType := claudeCodeKeepaliveDeltaTypeForContentBlock(fast.blockType); deltaType != "" {
						noopDeltaKeepaliveBlockIndex = fast.index
						noopDeltaKeepaliveDeltaType = deltaType
					}
				}
			case "content_block_stop":
				if useNoopDeltaKeepalive && fast.hasIndex && fast.index == noopDeltaKeepaliveBlockIndex {
					noopDeltaKeepaliveBlockIndex = -1
					noopDeltaKeepaliveDeltaType = ""
				}
			case "message_stop":
				sawTerminalEvent = true
				directOutcome.MarkCompleted()
				if useNoopDeltaKeepalive {
					noopDeltaKeepaliveBlockIndex = -1
					noopDeltaKeepaliveDeltaType = ""
				}
			}
			if !sawTerminalEvent && strings.EqualFold(eventName, "message_stop") {
				sawTerminalEvent = true
				directOutcome.MarkCompleted()
			}
			return formatSSEBlock(eventName, dataLine), true, false, nil, nil
		}

		// Typed lifecycle path for message_start / message_delta (and non-mutating frames)
		// avoids map[string]any unless a field rewrite (Kimi cached_tokens, cache TTL
		// override, or model replacement) actually triggers.
		if lifecycle, ok := parseAnthropicSSELifecycleEvent(dataBytes); ok {
			eventType := lifecycle.Type
			if eventType == "error" || upstreamFinancialFailureEnvelopeText(dataLine) {
				return nil, true, false, nil, &sseStreamErrorEventError{RawData: strings.Clone(dataLine)}
			}
			if eventType == "message_start" || eventType == "message_delta" {
				overrideTarget, hasOverride := s.resolveCacheTTLUsageOverrideTarget(ctx, getAPIKeyFromContext(c), account)
				if !lifecycle.needsJSONRewrite(needModelReplace, mappedModel, hasOverride, overrideTarget) {
					if eventType == "message_start" || lifecycle.Model != "" || (lifecycle.Message != nil && lifecycle.Message.Model != "") {
						observer.ObserveAnthropic(dataBytes)
					}
					if eventType == "message_delta" && lifecycle.Usage != nil && lifecycle.Usage.OutputTokens.isNumber && lifecycle.Usage.OutputTokens.val > 0 {
						progress.outputReported = true
					}
					MarkClaudeRefusalPayload(c, claudeAccountPlatform(account), dataBytes, nil)
					if eventName == "" {
						eventName = eventType
					}
					directOutcome.MarkExpectsTerminal()
					usagePatch := lifecycle.extractUsagePatch()
					if strings.EqualFold(eventName, "message_stop") {
						sawTerminalEvent = true
						directOutcome.MarkCompleted()
					}
					outData := sanitizeAnthropicMessagesUsageSSEData(dataBytes)
					return formatSSEBlock(eventName, jsonView(outData)), true, false, usagePatch, nil
				}
			}
		}

		var event map[string]any
		if err := json.Unmarshal(dataBytes, &event); err != nil {
			// JSON 解析失败，直接透传原始数据
			return formatSSEBlock(eventName, dataLine), true, false, nil, nil
		}

		eventType, _ := event["type"].(string)
		if eventType == "error" || upstreamFinancialFailureEnvelopeText(dataLine) {
			return nil, true, false, nil, &sseStreamErrorEventError{RawData: strings.Clone(dataLine)}
		}
		observer.ObserveAnthropic(dataBytes)
		MarkClaudeRefusalPayload(c, claudeAccountPlatform(account), dataBytes, nil)
		lastObservedOutputBytes = progress.observeData(dataLine)
		if eventName == "" {
			eventName = eventType
		}
		eventChanged := false

		if useNoopDeltaKeepalive {
			switch eventType {
			case "content_block_start":
				if idx, ok := sseEventIndex(event); ok {
					noopDeltaKeepaliveBlockIndex = -1
					noopDeltaKeepaliveDeltaType = ""
					if contentBlock, ok := event["content_block"].(map[string]any); ok {
						blockType, _ := contentBlock["type"].(string)
						if deltaType := claudeCodeKeepaliveDeltaTypeForContentBlock(blockType); deltaType != "" {
							noopDeltaKeepaliveBlockIndex = idx
							noopDeltaKeepaliveDeltaType = deltaType
						}
					}
				}
			case "content_block_delta":
				if idx, ok := sseEventIndex(event); ok {
					if delta, ok := event["delta"].(map[string]any); ok {
						deltaType, _ := delta["type"].(string)
						if claudeCodeKeepaliveFieldForDeltaType(deltaType) != "" {
							noopDeltaKeepaliveBlockIndex = idx
							noopDeltaKeepaliveDeltaType = deltaType
						}
					}
				}
			case "content_block_stop":
				if idx, ok := sseEventIndex(event); ok && idx == noopDeltaKeepaliveBlockIndex {
					noopDeltaKeepaliveBlockIndex = -1
					noopDeltaKeepaliveDeltaType = ""
				}
			case "message_stop":
				noopDeltaKeepaliveBlockIndex = -1
				noopDeltaKeepaliveDeltaType = ""
			}
		}

		// 兼容 Kimi cached_tokens → cache_read_input_tokens
		if eventType == "message_start" {
			if msg, ok := event["message"].(map[string]any); ok {
				if u, ok := msg["usage"].(map[string]any); ok {
					eventChanged = reconcileCachedTokens(u) || eventChanged
				}
			}
		}
		if eventType == "message_delta" {
			if u, ok := event["usage"].(map[string]any); ok {
				eventChanged = reconcileCachedTokens(u) || eventChanged
			}
		}

		// Cache TTL Override: 重写 SSE 事件中的 cache_creation 分类。
		// 优先级：密钥 > 账号 > 全局（见 resolveCacheTTLUsageOverrideTarget）。
		if eventType == "message_start" || eventType == "message_delta" {
			if overrideTarget, ok := s.resolveCacheTTLUsageOverrideTarget(ctx, getAPIKeyFromContext(c), account); ok {
				if eventType == "message_start" {
					if msg, ok := event["message"].(map[string]any); ok {
						if u, ok := msg["usage"].(map[string]any); ok {
							eventChanged = rewriteCacheCreationJSON(u, overrideTarget) || eventChanged
						}
					}
				}
				if eventType == "message_delta" {
					if u, ok := event["usage"].(map[string]any); ok {
						eventChanged = rewriteCacheCreationJSON(u, overrideTarget) || eventChanged
					}
				}
			}
		}

		if needModelReplace {
			if msg, ok := event["message"].(map[string]any); ok {
				if model, ok := msg["model"].(string); ok && model == mappedModel {
					msg["model"] = originalModel
					eventChanged = true
				}
			}
		}

		usagePatch := s.extractSSEUsagePatch(event)
		directOutcome.ObserveEvent(eventType)
		if eventType == "content_block_delta" && lastObservedOutputBytes > 0 {
			if delta, ok := event["delta"].(map[string]any); ok {
				if text, ok := delta["text"].(string); ok && text != "" {
					directOutcome.Enable()
					directOutcome.MarkTextDelta()
				}
			}
		}
		if anthropicStreamEventIsTerminal(eventName, dataLine) {
			sawTerminalEvent = true
			directOutcome.MarkCompleted()
		}
		if !eventChanged {
			outData := sanitizeAnthropicMessagesUsageSSEData(dataBytes)
			return formatSSEBlock(eventName, jsonView(outData)), true, false, usagePatch, nil
		}

		newData, err := json.Marshal(event)
		if err != nil {
			// 序列化失败，直接透传原始数据
			outData := sanitizeAnthropicMessagesUsageSSEData(dataBytes)
			return formatSSEBlock(eventName, jsonView(outData)), true, false, usagePatch, nil
		}

		newData = sanitizeAnthropicMessagesUsageSSEData(newData)
		return formatSSEBlock(eventName, jsonView(newData)), true, false, usagePatch, nil
	}

	goneResult := func(cause error) (*streamingResult, error) {
		return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: true}, newAnthropicClientGoneError(anthropicGoneStream, cause)
	}

	for {
		if !clientDisconnected && clientWatch.isGoneFast() {
			markClientGone("request context ended")
		}
		select {
		case ev, ok := <-pump.Events():
			if !ok {
				if unflushedOutput && !clientDisconnected {
					flusher.Flush()
				}
				// 上游完成，返回结果
				if !sawTerminalEvent {
					if isClientStreamDisconnect(ctx, c, clientDisconnected, clientWatch.isGone()) {
						markClientGone("request context ended")
						return goneResult(errors.New("missing terminal event"))
					}
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, fmt.Errorf("stream usage incomplete: missing terminal event")
				}
				return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, nil
			}
			if ev.Err != nil {
				if unflushedOutput && !clientDisconnected {
					flusher.Flush()
				}
				if sawTerminalEvent {
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, nil
				}
				if errors.Is(ev.Err, errGatewaySSEPanic) {
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr()}, errGatewaySSEPanic
				}
				// 客户端已走（写失败或请求 context 结束）：上游是被我们自己关掉的，
				// 读错误只是关闭的结果，不是上游故障。
				if isClientStreamDisconnect(ctx, c, clientDisconnected, clientWatch.isGone()) {
					markClientGone("request context ended")
					return goneResult(ev.Err)
				}
				// 客户端未断开却收到 context.Canceled / context.DeadlineExceeded：属于上游/传输中断
				// 而非客户端断开；剥离 context.Canceled 链并交由下方上游读错误路径处理
				// （尚未写任何输出时走 failover 不计费，已写输出按真实产出结算）。
				readErr := normalizeNonClientCancelError(ev.Err)
				// 客户端未断开，正常的错误处理
				if errors.Is(readErr, bufio.ErrTooLong) {
					logger.LegacyPrintf("service.gateway", "SSE line too long: account=%d max_size=%d error=%v", account.ID, maxLineSize, readErr)
					sendErrorEvent("response_too_large", fmt.Sprintf("upstream SSE line exceeded %d bytes", maxLineSize))
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr()}, readErr
				}
				// 上游中途读错误（unexpected EOF / connection reset 等，常见于 HTTP/2 GOAWAY）：
				// 若尚未向客户端写过任何字节，包成 UpstreamFailoverError 让 handler 层走 failover/重试。
				// 已经开始写流时 SSE 协议无 resume，只能透传错误事件给客户端。
				// 注意:面向客户端的 disconnectMsg 必须用 sanitizeStreamError 剥离地址,
				// 默认 *net.OpError 的 Error() 会泄露内部 IP/端口和上游地址。完整 ev.Err
				// 仅在下方 LegacyPrintf 内部日志中保留供运维诊断。
				disconnectMsg := "upstream stream disconnected: " + sanitizeStreamError(readErr)
				if !c.Writer.Written() {
					directOutcome.Disable()
					logger.LegacyPrintf("service.gateway", "Upstream stream read error before any client output (account=%d), failing over: %v", account.ID, ev.Err)
					body, _ := json.Marshal(map[string]any{
						"type": "error",
						"error": map[string]string{
							"type":    "upstream_disconnected",
							"message": disconnectMsg,
						},
					})
					return nil, &UpstreamFailoverError{
						StatusCode:             http.StatusBadGateway,
						ResponseBody:           body,
						RetryableOnSameAccount: true,
					}
				}
				sendErrorEvent("stream_read_error", disconnectMsg)
				return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr()}, fmt.Errorf("stream read error: %w", readErr)
			}
			line := jsonView(ev.Line)
			trimmed := strings.TrimSpace(line)

			if trimmed == "" {
				if len(pendingEventLines) == 0 {
					pump.ReleaseRingPos(ev.RingEndPos)
					continue
				}

				outputBlock, hasData, isDone, usagePatch, err := processSSEEvent(pendingEventLines)
				pendingEventLines = pendingEventLines[:0]
				if ev.RingEndPos != 0 {
					pump.ReleaseRingPos(ev.RingEndPos)
					pendingRingEndPos = 0
				} else if pendingRingEndPos != 0 {
					pump.ReleaseRingPos(pendingRingEndPos)
					pendingRingEndPos = 0
				}
				if err != nil {
					if unflushedOutput && !clientDisconnected {
						flusher.Flush()
					}
					var sseErr *sseStreamErrorEventError
					if errors.As(err, &sseErr) && usage != nil && usage.hasObservedTokensForAccount(account) {
						usageCopy := *usage
						sseErr.ObservedUsage = &usageCopy
					}
					if clientDisconnected {
						return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: true, nonBillableUpstreamError: true}, nil
					}
					return nil, err
				}
				if runawayOutputLimit > 0 && !sawTerminalEvent && progress.bpeApproxTokens() > runawayOutputLimit {
					_ = resp.Body.Close()
					logger.LegacyPrintf("service.gateway", "[Anthropic] Aborting runaway upstream stream: account=%d model=%s bpe_approx_tokens=%d limit=%d", accountID, originalModel, progress.bpeApproxTokens(), runawayOutputLimit)
					setOpsUpstreamError(c, http.StatusBadGateway, anthropicRunawayStreamErrorMessage, "")
					MarkOpsStreamFailure(c, "upstream_stream_runaway", "", anthropicRunawayStreamErrorMessage, http.StatusBadGateway)
					wroteErr := false
					if !clientDisconnected {
						wroteErr = sendErrorEvent("upstream_error", anthropicRunawayStreamErrorMessage)
						if !wroteErr {
							markClientGone("runaway error event write failed")
						}
					}
					if clientDisconnected {
						MarkResponseCommitted(c)
					}
					res := &streamingResult{
						usage:                    usage,
						firstTokenMs:             ttft.MillisecondsPtr(),
						clientDisconnect:         clientDisconnected,
						nonBillableUpstreamError: true,
					}
					streamErr := &AnthropicPassthroughStreamError{
						StatusCode:      http.StatusBadGateway,
						ErrorType:       "upstream_error",
						Message:         anthropicRunawayStreamErrorMessage,
						ResponseWritten: wroteErr || clientDisconnected,
					}
					return res, streamErr
				}

				if len(outputBlock) > 0 {
					wroteBlock := false
					if !clientDisconnected {
						directOutcome.Enable()
						restored := restoreToolNamesInBytes(outputBlock, toolRewrite)
						if _, werr := w.Write(restored); werr != nil {
							// 立即关闭上游，不再排空。不 break：本事件携带的 usage 仍要合并，
							// 已读入队列的帧也继续处理；后续写入由 clientDisconnected 守卫跳过。
							markClientGone("client write failed")
						} else {
							directOutcome.MarkOutputCommitted()
							wroteBlock = true
							lastDataAt = time.Now()
							if pump.QueueDrained() || !firstEventFlushed || sawTerminalEvent || isDone {
								flusher.Flush()
								firstEventFlushed = true
								unflushedOutput = false
							} else {
								unflushedOutput = true
							}
							// 输出块计量：累加已发可见/思考/工具输出字节作 token 上界，跨预扣窗口时补扣。
							// 补扣失败中止上游流并返回错误，避免继续产生无法结算的输出
							// 成本。tracker 为 nil 时逐块零开销。
							observedBytes := lastObservedOutputBytes
							lastObservedOutputBytes = 0
							if observedBytes > 0 {
								if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamBalanceGuardCtx, observedBytes); topUpErr != nil {
									if unflushedOutput {
										flusher.Flush()
									}
									if hasData {
										if !isDone {
											ttft.Mark()
										}
										if usagePatch != nil {
											mergeSSEUsagePatch(usage, usagePatch)
										}
									}
									_ = resp.Body.Close()
									logger.LegacyPrintf("service.gateway", "Stream output hold top-up failed, aborting upstream: account=%d error=%v", account.ID, topUpErr)
									return &streamingResult{
										usage:            usage,
										firstTokenMs:     ttft.MillisecondsPtr(),
										clientDisconnect: clientDisconnected,
										incompleteStream: !sawTerminalEvent,
										progress:         progress,
									}, wrapStreamOutputHoldTopUpFailure(topUpErr)
								}
							}
						}
					}
					if cap(sseWriteBuf) > sseLoopScratchRetainCap {
						sseWriteBuf = nil
					}
					if hasData {
						if !isDone {
							ttft.Mark()
						}
						if usagePatch != nil {
							mergeSSEUsagePatch(usage, usagePatch)
							if usage.InputTokens > 0 || usage.CacheReadInputTokens > 0 || usage.CacheCreationInputTokens > 0 {
								MarkStreamInputUsageObserved(ctx, c)
							}
						}
					}
					if wroteBlock && !clientOutputCommitted {
						clientOutputCommitted = true
						TriggerRequestBodyRelease(ctx, c, account)
					}
				}
				if sawTerminalEvent {
					return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: clientDisconnected}, nil
				}
				continue
			}

			pendingEventLines = append(pendingEventLines, line)
			if ev.RingEndPos != 0 {
				pendingRingEndPos = ev.RingEndPos
			}
			if unflushedOutput && !clientDisconnected && pump.QueueDrained() {
				flusher.Flush()
				unflushedOutput = false
			}

		case <-watchdog.C():
			if !watchdog.Expired(pump.SinceLastRead()) {
				continue
			}
			if clientDisconnected {
				return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr(), clientDisconnect: true}, fmt.Errorf("stream usage incomplete after timeout")
			}
			logger.LegacyPrintf("service.gateway", "Stream data interval timeout: account=%d model=%s interval=%s", account.ID, originalModel, streamInterval)
			// 处理流超时，可能标记账户为临时不可调度或错误状态
			if s.rateLimitService != nil {
				s.rateLimitService.HandleStreamTimeout(ctx, account, originalModel)
			}
			sendErrorEvent("stream_timeout", fmt.Sprintf("upstream stream idle for %s", streamInterval))
			return &streamingResult{usage: usage, firstTokenMs: ttft.MillisecondsPtr()}, fmt.Errorf("stream data interval timeout")

		case <-keepalive.C():
			if clientDisconnected {
				keepalive.Disable()
				continue
			}
			if !keepalive.Ready(lastDataAt) {
				continue
			}
			keepaliveBlock := streamengine.AnthropicPingFrame
			if useNoopDeltaKeepalive && noopDeltaKeepaliveBlockIndex >= 0 {
				if block, ok := buildClaudeCodeNoopDeltaKeepalive(noopDeltaKeepaliveBlockIndex, noopDeltaKeepaliveDeltaType); ok {
					keepaliveBlock = block
				}
			}
			if _, werr := fmt.Fprint(w, keepaliveBlock); werr != nil {
				markClientGone("keepalive write failed")
				keepalive.Disable()
				continue
			}
			flusher.Flush()
			unflushedOutput = false
			if !clientOutputCommitted {
				clientOutputCommitted = true
				TriggerRequestBodyRelease(ctx, c, account)
			}
			lastDataAt = time.Now()
			keepalive.ResetInterval()
		}
	}

}

func (s *GatewayService) parseSSEUsage(data string, usage *ClaudeUsage) {
	if usage == nil {
		return
	}

	var event map[string]any
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		return
	}

	if patch := s.extractSSEUsagePatch(event); patch != nil {
		mergeSSEUsagePatch(usage, patch)
	}
}

type sseUsagePatch struct {
	inputTokens              int
	hasInputTokens           bool
	outputTokens             int
	hasOutputTokens          bool
	cacheCreationInputTokens int
	hasCacheCreationInput    bool
	cacheReadInputTokens     int
	hasCacheReadInput        bool
	cacheCreation5mTokens    int
	hasCacheCreation5m       bool
	cacheCreation1hTokens    int
	hasCacheCreation1h       bool
	webSearchRequests        int
	hasWebSearchRequests     bool
	// refusal：message_delta.delta.stop_reason == "refusal"。该事件可以不带 usage。
	refusal                              bool
	cacheCreationRecoveredFromIterations bool
}

func (s *GatewayService) extractSSEUsagePatch(event map[string]any) *sseUsagePatch {
	if len(event) == 0 {
		return nil
	}

	eventType, _ := event["type"].(string)
	switch eventType {
	case "message_start":
		msg, _ := event["message"].(map[string]any)
		usageObj, _ := msg["usage"].(map[string]any)
		if len(usageObj) == 0 {
			return nil
		}

		patch := &sseUsagePatch{}
		if v, ok := parseSSEUsageInt(usageObj["output_tokens"]); ok {
			patch.outputTokens = clampNonNegativeInt(v)
			patch.hasOutputTokens = true
		}
		patch.hasInputTokens = true
		if v, ok := parseSSEUsageInt(usageObj["input_tokens"]); ok {
			patch.inputTokens = clampNonNegativeInt(v)
		}
		patch.hasCacheCreationInput = true
		if v, ok := parseSSEUsageInt(usageObj["cache_creation_input_tokens"]); ok {
			patch.cacheCreationInputTokens = clampNonNegativeInt(v)
		}
		patch.hasCacheReadInput = true
		if v, ok := parseSSEUsageInt(usageObj["cache_read_input_tokens"]); ok {
			patch.cacheReadInputTokens = clampNonNegativeInt(v)
		}
		if cc, ok := usageObj["cache_creation"].(map[string]any); ok {
			if v, exists := parseSSEUsageInt(cc["ephemeral_5m_input_tokens"]); exists {
				patch.cacheCreation5mTokens = clampNonNegativeInt(v)
				patch.hasCacheCreation5m = true
			}
			if v, exists := parseSSEUsageInt(cc["ephemeral_1h_input_tokens"]); exists {
				patch.cacheCreation1hTokens = clampNonNegativeInt(v)
				patch.hasCacheCreation1h = true
			}
		}
		if v, exists := mapServerToolWebSearchRequests(usageObj); exists {
			patch.webSearchRequests = v
			patch.hasWebSearchRequests = true
		}
		mergeAnthropicUsageIterationsFromMap(usageObj, patch)
		return patch

	case "message_delta":
		patch := &sseUsagePatch{}
		if delta, ok := event["delta"].(map[string]any); ok {
			if reason, _ := delta["stop_reason"].(string); isClaudeRefusalStopReason(reason) {
				patch.refusal = true
			}
		}
		usageObj, _ := event["usage"].(map[string]any)
		if len(usageObj) == 0 {
			if patch.refusal {
				return patch
			}
			return nil
		}

		// An explicit input_tokens=0 is only authoritative when the same event
		// restates the cache split (Kiro-style final usage, upstream issue
		// #8407). A bare placeholder zero - what re-serializing relays emit -
		// must keep the message_start input, otherwise the whole
		// uncached-input bucket disappears from billing.
		hasPositiveInputUsage := sseDeltaReportsPositiveInputUsage(usageObj)
		if raw, ok := parseSSEUsageInt(usageObj["input_tokens"]); ok {
			v := clampNonNegativeInt(raw)
			if v != 0 || (raw == 0 && sseDeltaReportsPositiveCacheUsage(usageObj)) {
				patch.inputTokens = v
				patch.hasInputTokens = true
			}
		}
		if v, ok := parseSSEUsageInt(usageObj["output_tokens"]); ok {
			patch.outputTokens = clampNonNegativeInt(v)
			patch.hasOutputTokens = true
		}
		if raw, ok := parseSSEUsageInt(usageObj["cache_creation_input_tokens"]); ok {
			v := clampNonNegativeInt(raw)
			if v != 0 || (raw == 0 && hasPositiveInputUsage) {
				patch.cacheCreationInputTokens = v
				patch.hasCacheCreationInput = true
			}
		}
		if raw, ok := parseSSEUsageInt(usageObj["cache_read_input_tokens"]); ok {
			v := clampNonNegativeInt(raw)
			if v != 0 || (raw == 0 && hasPositiveInputUsage) {
				patch.cacheReadInputTokens = v
				patch.hasCacheReadInput = true
			}
		}
		if cc, ok := usageObj["cache_creation"].(map[string]any); ok {
			if v, exists := parseSSEUsageInt(cc["ephemeral_5m_input_tokens"]); exists {
				patch.cacheCreation5mTokens = clampNonNegativeInt(v)
				patch.hasCacheCreation5m = true
			}
			if v, exists := parseSSEUsageInt(cc["ephemeral_1h_input_tokens"]); exists {
				patch.cacheCreation1hTokens = clampNonNegativeInt(v)
				patch.hasCacheCreation1h = true
			}
		}
		if v, exists := mapServerToolWebSearchRequests(usageObj); exists {
			patch.webSearchRequests = v
			patch.hasWebSearchRequests = true
		}
		mergeAnthropicUsageIterationsFromMap(usageObj, patch)
		return patch
	}

	return nil
}

// mapServerToolWebSearchRequests 从 map 形式的 usage 对象里读取
// server_tool_use.web_search_requests（按次计费的内置检索调用数）。
func mapServerToolWebSearchRequests(usageObj map[string]any) (int, bool) {
	serverToolUse, ok := usageObj["server_tool_use"].(map[string]any)
	if !ok || len(serverToolUse) == 0 {
		return 0, false
	}
	v, exists := parseSSEUsageInt(serverToolUse["web_search_requests"])
	if !exists {
		return 0, false
	}
	if v < 0 {
		v = 0
	}
	return v, true
}

// sseDeltaReportsPositiveCacheUsage reports whether a message_delta usage
// object restates the cached portion of the prompt in the same event. The
// helper mirrors anthropicDeltaCarriesPositiveCacheUsage for the map-based
// event parser; see the message_delta branch in extractSSEUsagePatch.
func sseDeltaReportsPositiveInputUsage(usageObj map[string]any) bool {
	if v, ok := parseSSEUsageInt(usageObj["input_tokens"]); ok && v > 0 {
		return true
	}
	return sseDeltaReportsPositiveCacheUsage(usageObj)
}

func sseDeltaReportsPositiveCacheUsage(usageObj map[string]any) bool {
	for _, key := range []string{"cache_read_input_tokens", "cache_creation_input_tokens", "cached_tokens"} {
		if v, ok := parseSSEUsageInt(usageObj[key]); ok && v > 0 {
			return true
		}
	}
	if cc, ok := usageObj["cache_creation"].(map[string]any); ok {
		for _, key := range []string{"ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens"} {
			if v, ok := parseSSEUsageInt(cc[key]); ok && v > 0 {
				return true
			}
		}
	}
	return false
}

func mergeSSEUsagePatch(usage *ClaudeUsage, patch *sseUsagePatch) {
	if usage == nil || patch == nil {
		return
	}

	// 只置位不清除：后续事件不能把已确认的拒答标记清掉（拒答照常计费，标记只决定用量日志的类型）。
	if patch.refusal {
		usage.Refusal = true
	}
	if patch.hasInputTokens {
		usage.InputTokens = patch.inputTokens
	}
	if patch.hasCacheCreationInput {
		usage.CacheCreationInputTokens = patch.cacheCreationInputTokens
		if patch.cacheCreationInputTokens == 0 && !patch.hasCacheCreation5m && !patch.hasCacheCreation1h {
			usage.CacheCreation5mTokens = 0
			usage.CacheCreation1hTokens = 0
		}
	}
	if patch.cacheCreationRecoveredFromIterations {
		usage.CacheCreationRecoveredFromIterations = true
	}
	if patch.hasCacheReadInput {
		usage.CacheReadInputTokens = patch.cacheReadInputTokens
	}
	if patch.hasOutputTokens {
		usage.OutputTokens = patch.outputTokens
	}
	if patch.hasCacheCreation5m {
		usage.CacheCreation5mTokens = patch.cacheCreation5mTokens
	}
	if patch.hasCacheCreation1h {
		usage.CacheCreation1hTokens = patch.cacheCreation1hTokens
	}
	// 累计值取最大，避免 message_start 的较小值覆盖 message_delta 的最终值，
	// 也避免重复事件被累加成 N 倍。
	if patch.hasWebSearchRequests && patch.webSearchRequests > usage.WebSearchRequests {
		usage.WebSearchRequests = patch.webSearchRequests
	}
}

func parseSSEUsageInt(value any) (int, bool) {
	switch v := value.(type) {
	case float64:
		return int(v), true
	case float32:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case int32:
		return int(v), true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i), true
		}
		if f, err := v.Float64(); err == nil {
			return int(f), true
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return parsed, true
		}
	}
	return 0, false
}

// applyCacheTTLOverride 将所有 cache creation tokens 归入指定的 TTL 类型。
// target 为 "5m" 或 "1h"。返回 true 表示发生了变更。
func applyCacheTTLOverride(usage *ClaudeUsage, target string) bool {
	// Fallback: 如果只有聚合字段但无 5m/1h 明细，将聚合字段归入 5m 默认类别
	if usage.CacheCreation5mTokens == 0 && usage.CacheCreation1hTokens == 0 && usage.CacheCreationInputTokens > 0 {
		usage.CacheCreation5mTokens = usage.CacheCreationInputTokens
	}

	total := usage.CacheCreation5mTokens + usage.CacheCreation1hTokens
	if total == 0 {
		return false
	}
	switch target {
	case "1h":
		if usage.CacheCreation1hTokens == total {
			return false // 已经全是 1h
		}
		usage.CacheCreation1hTokens = total
		usage.CacheCreation5mTokens = 0
	default: // "5m"
		if usage.CacheCreation5mTokens == total {
			return false // 已经全是 5m
		}
		usage.CacheCreation5mTokens = total
		usage.CacheCreation1hTokens = 0
	}
	return true
}

// rewriteCacheCreationJSON 在 JSON usage 对象中重写 cache_creation 嵌套对象的 TTL 分类。
// usageObj 是 usage JSON 对象（map[string]any）。
func rewriteCacheCreationJSON(usageObj map[string]any, target string) bool {
	ccObj, ok := usageObj["cache_creation"].(map[string]any)
	if !ok {
		return false
	}
	v5m, _ := parseSSEUsageInt(ccObj["ephemeral_5m_input_tokens"])
	v1h, _ := parseSSEUsageInt(ccObj["ephemeral_1h_input_tokens"])
	total := v5m + v1h
	if total == 0 {
		return false
	}
	switch target {
	case "1h":
		if v1h == total {
			return false
		}
		ccObj["ephemeral_1h_input_tokens"] = float64(total)
		ccObj["ephemeral_5m_input_tokens"] = float64(0)
	default: // "5m"
		if v5m == total {
			return false
		}
		ccObj["ephemeral_5m_input_tokens"] = float64(total)
		ccObj["ephemeral_1h_input_tokens"] = float64(0)
	}
	return true
}

// resolveCacheTTLUsageOverrideTarget 决定 cache creation tokens 按哪种 TTL 计费。
//
// 优先级：密钥 > 账号 > 全局。
//
//	密钥 = 1h / 5m  -> 按密钥选的计费
//	密钥 = off      -> 不改写，按上游返回的计费
//	密钥 = inherit  -> 账号开了「缓存 TTL 强制替换」就按账号选的；
//	                   否则全局 1h 注入开着（且账号是 OAuth/SetupToken）就归回 5m；
//	                   都没有则不改写
//
// 密钥级设置只在请求落到 Anthropic 平台时生效，判定与请求侧改写
// （resolveAnthropicCacheTTLMode）共用 anthropicTargetForRequest，
// 这样「请求里写了什么 TTL」和「按什么 TTL 计费」不会各说各话。
func (s *GatewayService) resolveCacheTTLUsageOverrideTarget(ctx context.Context, apiKey *APIKey, account *Account) (string, bool) {
	if apiKey != nil && anthropicTargetForBilling(ctx, apiKey, account) {
		switch NormalizeAnthropicCacheTTLMode(apiKey.AnthropicCacheTTLMode) {
		case AnthropicCacheTTLMode1h:
			return cacheTTLTarget1h, true
		case AnthropicCacheTTLMode5m:
			return cacheTTLTarget5m, true
		case AnthropicCacheTTLModeOff:
			return "", false
		}
	}
	if account == nil {
		return "", false
	}
	if account.IsCacheTTLOverrideEnabled() {
		return account.GetCacheTTLOverrideTarget(), true
	}
	if account.IsAnthropicOAuthOrSetupToken() && s != nil && s.settingService != nil && s.settingService.IsAnthropicCacheTTL1hInjectionEnabled(ctx) {
		return cacheTTLTarget5m, true
	}
	return "", false
}

type anthropicNonStreamingResult struct {
	*ClaudeUsage
	nonBillableUpstreamError bool
}

// Only inspect the response envelope, never model output or tool arguments.
// A body counts as an upstream error when it says so itself (type "error"), or
// when it carries an error object and no message content. A relay that adds an
// empty or null "error" field to a normal answer must stay billable.
func anthropicNonStreamingUpstreamError(body []byte) bool {
	root := gjson.ParseBytes(body)
	if root.Get("type").String() == "error" {
		return true
	}
	upstreamError := root.Get("error")
	if !upstreamError.IsObject() || root.Get("content").Exists() {
		return false
	}
	return upstreamError.Get("message").Exists() || upstreamError.Get("type").Exists() || upstreamError.Get("code").Exists()
}

// anthropicDataOnlyErrorLine reports a bare `data:` line whose JSON root is an
// error frame. A relay may send its own error that way, with no event name. The
// conversion loops pair every event line with its data line, so only the stray
// lines they used to skip reach this check.
func anthropicDataOnlyErrorLine(line string) bool {
	payload, ok := extractOpenAISSEDataLine(line)
	if !ok || !strings.Contains(payload, `"error"`) {
		return false
	}
	return gjson.Get(payload, "type").String() == "error"
}

func (s *GatewayService) handleNonStreamingResponse(ctx context.Context, resp *http.Response, c *gin.Context, account *Account, originalModel, mappedModel string) (*anthropicNonStreamingResult, error) {
	// 更新5h窗口状态
	s.rateLimitService.UpdateSessionWindow(ctx, account, resp.Header)

	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, anthropicTooLargeError)
	if err != nil {
		return nil, err
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.ObserveAnthropic(body)
	if upstreamFinancialFailureEnvelope(body) {
		defer GuardUpstreamFinancialError(c, 0, body)()
	}

	// 解析usage
	var response struct {
		StopReason string `json:"stop_reason"`
		Usage      struct {
			ClaudeUsage
			CacheCreation *struct {
				Ephemeral5mInputTokens *int `json:"ephemeral_5m_input_tokens"`
				Ephemeral1hInputTokens *int `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
			CachedTokens int `json:"cached_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
			return nil, invalidNonStreamingJSONFailoverError(ctx, s.rateLimitService, resp, account, body, err, mappedModel)
		}
		return nil, fmt.Errorf("parse response: %w", err)
	}
	usage := response.Usage.ClaudeUsage
	// 违规拒答：只看顶层结构化 stop_reason，不看正文。
	usage.noteStopReason(response.StopReason)
	MarkClaudeRefusalPayload(c, claudeAccountPlatform(account), body, &usage)

	// 解析嵌套的 cache_creation 对象中的 5m/1h 明细
	if cc := response.Usage.CacheCreation; cc != nil && (cc.Ephemeral5mInputTokens != nil || cc.Ephemeral1hInputTokens != nil) {
		if cc.Ephemeral5mInputTokens != nil {
			usage.CacheCreation5mTokens = clampNonNegativeInt(*cc.Ephemeral5mInputTokens)
		}
		if cc.Ephemeral1hInputTokens != nil {
			usage.CacheCreation1hTokens = clampNonNegativeInt(*cc.Ephemeral1hInputTokens)
		}
	}
	mergeAnthropicUsageIterations(gjson.GetBytes(body, "usage"), &usage)
	clampNonNegativeClaudeUsage(&usage)
	nonBillable := anthropicNonStreamingUpstreamError(body) || resp.StatusCode >= http.StatusBadRequest
	if !nonBillable && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
		if deliveredOut := estimateAnthropicNonStreamOutputTokens(body); deliveredOut > 0 {
			modelMax := resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel)
			clamped, _ := clampIncompleteOutputTokens(deliveredOut, resolveIncompleteOutputTokenCap(0, modelMax))
			if clamped > 0 {
				usage.OutputTokens = clamped
			}
		}
	}

	// 兼容 Kimi cached_tokens → cache_read_input_tokens
	if usage.CacheReadInputTokens == 0 && response.Usage.CachedTokens > 0 {
		cachedTokens := response.Usage.CachedTokens
		usage.CacheReadInputTokens = cachedTokens
		if newBody, err := sjson.SetBytes(body, "usage.cache_read_input_tokens", cachedTokens); err == nil {
			body = newBody
		}
	}
	response.Usage.ClaudeUsage = usage

	// Cache TTL Override: 重写 non-streaming 响应中的 cache_creation 分类。
	// 优先级：密钥 > 账号 > 全局（见 resolveCacheTTLUsageOverrideTarget）。
	if overrideTarget, ok := s.resolveCacheTTLUsageOverrideTarget(ctx, getAPIKeyFromContext(c), account); ok {
		if applyCacheTTLOverride(&usage, overrideTarget) {
			// 同步更新 body JSON 中的嵌套 cache_creation 对象
			if newBody, err := sjson.SetBytes(body, "usage.cache_creation.ephemeral_5m_input_tokens", usage.CacheCreation5mTokens); err == nil {
				body = newBody
			}
			if newBody, err := sjson.SetBytes(body, "usage.cache_creation.ephemeral_1h_input_tokens", usage.CacheCreation1hTokens); err == nil {
				body = newBody
			}
		}
	}

	// 如果有模型映射，替换响应中的model字段
	if originalModel != mappedModel {
		body = s.replaceModelInResponseBody(body, mappedModel, originalModel)
	}

	responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)

	contentType := "application/json"
	if s.cfg != nil && !s.cfg.Security.ResponseHeaders.Enabled {
		if upstreamType := resp.Header.Get("Content-Type"); upstreamType != "" {
			contentType = upstreamType
		}
	}

	body = reverseToolNamesIfPresent(c, body)
	if !nonBillable {
		body = sanitizeAnthropicMessagesUsageJSON(body)
	}

	// 写入响应
	c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
	s.rateLimitService.observeModelTransientSuccess(ctx, c, account, mappedModel, body)

	return &anthropicNonStreamingResult{ClaudeUsage: &usage, nonBillableUpstreamError: nonBillable}, nil
}

// replaceModelInResponseBody 替换响应体中的model字段
// 使用 gjson/sjson 精确替换，避免全量 JSON 反序列化
func (s *GatewayService) replaceModelInResponseBody(body []byte, fromModel, toModel string) []byte {
	if m := gjson.GetBytes(body, "model"); m.Exists() && m.Str == fromModel {
		newBody, err := sjson.SetBytes(body, "model", toModel)
		if err != nil {
			return body
		}
		return newBody
	}
	return body
}

// reconcileCachedTokens 兼容 Kimi 等上游：
// 将 OpenAI 风格的 cached_tokens 映射到 Claude 标准的 cache_read_input_tokens
func reconcileCachedTokens(usage map[string]any) bool {
	if usage == nil {
		return false
	}
	cacheRead, _ := usage["cache_read_input_tokens"].(float64)
	if cacheRead > 0 {
		return false // 已有标准字段，无需处理
	}
	cached, _ := usage["cached_tokens"].(float64)
	if cached <= 0 {
		return false
	}
	usage["cache_read_input_tokens"] = cached
	return true
}

type anthropicFastSSEFrame struct {
	eventType       string
	index           int
	hasIndex        bool
	deltaType       string
	deltaPayloadRaw string
	blockType       string
	blockPayloadRaw string
}

// scanAnthropicFastSSEFrame parses high-frequency Anthropic SSE frames
// (content_block_delta, content_block_start, content_block_stop, ping,
// message_stop) in a single zero-allocation pass without map[string]any.
// Any frame carrying error/message/model/usage/status/response fields, escaped
// scanAnthropicFastSSEFrame extracts fields from hot Anthropic SSE frames
// (content_block_delta, content_block_start, content_block_stop, ping,
// message_stop) while validating RFC 8259 JSON in the same single pass so the
// caller does not run a second validJSON scan. Any invalid JSON, escaped keys,
// duplicate keys, special keys, or unknown event types returns handled=false so
// the caller defers to the lifecycle/map path.
func scanAnthropicFastSSEFrame(dataLine string, dataBytes []byte) (anthropicFastSSEFrame, bool) {
	var out anthropicFastSSEFrame
	i := skipJSONWhitespace(dataBytes, 0)
	if i >= len(dataBytes) || dataBytes[i] != '{' {
		return out, false
	}
	i = skipJSONWhitespace(dataBytes, i+1)
	if i >= len(dataBytes) || dataBytes[i] == '}' {
		return out, false
	}

	var (
		seenType, seenIndex, seenDelta, seenBlock bool
		deltaIsObj, blockIsObj                    bool
		deltaRaw, blockRaw, indexRaw              string
		deltaTextRaw, deltaThinkingRaw            string
		deltaPartialRaw, deltaContentRaw          string
		blockTextRaw, blockThinkingRaw            string
		blockNameRaw, blockContentRaw             string
		blockDataRaw                              string
	)
	for {
		if i >= len(dataBytes) || dataBytes[i] != '"' {
			return out, false
		}
		keyEnd, ok := validJSONString(dataBytes, i+1)
		if !ok || bytes.IndexByte(dataBytes[i+1:keyEnd-1], '\\') >= 0 {
			return out, false
		}
		key := dataLine[i+1 : keyEnd-1]
		i = skipJSONWhitespace(dataBytes, keyEnd)
		if i >= len(dataBytes) || dataBytes[i] != ':' {
			return out, false
		}
		i = skipJSONWhitespace(dataBytes, i+1)
		if i >= len(dataBytes) {
			return out, false
		}
		valStart := i
		switch key {
		case "type":
			if seenType {
				return out, false
			}
			seenType = true
			valEnd, ok := validJSONValue(dataBytes, valStart)
			if !ok {
				return out, false
			}
			evType, plain := jsonPlainString(dataLine[valStart:valEnd])
			if !plain || evType == "" {
				return out, false
			}
			out.eventType = evType
			i = valEnd
		case "index":
			if seenIndex {
				return out, false
			}
			seenIndex = true
			valEnd, ok := validJSONValue(dataBytes, valStart)
			if !ok {
				return out, false
			}
			indexRaw = dataLine[valStart:valEnd]
			i = valEnd
		case "delta":
			if seenDelta {
				return out, false
			}
			seenDelta = true
			if dataBytes[valStart] == '{' {
				deltaIsObj = true
				valEnd, dt, textR, thinkR, partR, contR, ok := scanAnthropicFastDeltaObject(dataLine, dataBytes, valStart)
				if !ok {
					return out, false
				}
				out.deltaType = dt
				deltaTextRaw = textR
				deltaThinkingRaw = thinkR
				deltaPartialRaw = partR
				deltaContentRaw = contR
				i = valEnd
			} else {
				valEnd, ok := validJSONValue(dataBytes, valStart)
				if !ok {
					return out, false
				}
				deltaRaw = dataLine[valStart:valEnd]
				i = valEnd
			}
		case "content_block":
			if seenBlock {
				return out, false
			}
			seenBlock = true
			if dataBytes[valStart] == '{' {
				blockIsObj = true
				valEnd, bt, textR, thinkR, nameR, contR, dataR, ok := scanAnthropicFastBlockObject(dataLine, dataBytes, valStart)
				if !ok {
					return out, false
				}
				out.blockType = bt
				blockTextRaw = textR
				blockThinkingRaw = thinkR
				blockNameRaw = nameR
				blockContentRaw = contR
				blockDataRaw = dataR
				i = valEnd
			} else {
				valEnd, ok := validJSONValue(dataBytes, valStart)
				if !ok {
					return out, false
				}
				blockRaw = dataLine[valStart:valEnd]
				i = valEnd
			}
		case "error", "errors", "response", "status", "message", "model", "usage":
			return out, false
		default:
			valEnd, ok := validJSONValue(dataBytes, valStart)
			if !ok {
				return out, false
			}
			i = valEnd
		}
		i = skipJSONWhitespace(dataBytes, i)
		if i >= len(dataBytes) {
			return out, false
		}
		if dataBytes[i] == ',' {
			i = skipJSONWhitespace(dataBytes, i+1)
			continue
		}
		if dataBytes[i] == '}' {
			i = skipJSONWhitespace(dataBytes, i+1)
			break
		}
		return out, false
	}
	if i != len(dataBytes) || !seenType {
		return out, false
	}
	switch out.eventType {
	case "ping", "message_stop":
		return out, true
	case "content_block_stop":
		if seenIndex {
			if idx, ok := parseAnthropicFastJSONInt(indexRaw); ok {
				out.index = idx
				out.hasIndex = true
			} else if indexRaw != "null" {
				return out, false
			}
		}
		return out, true
	case "content_block_delta":
		if seenIndex {
			if idx, ok := parseAnthropicFastJSONInt(indexRaw); ok {
				out.index = idx
				out.hasIndex = true
			} else if indexRaw != "null" {
				return out, false
			}
		}
		if seenDelta {
			if deltaIsObj {
				switch out.deltaType {
				case "text_delta":
					out.deltaPayloadRaw = deltaTextRaw
				case "thinking_delta":
					out.deltaPayloadRaw = deltaThinkingRaw
				case "input_json_delta":
					out.deltaPayloadRaw = deltaPartialRaw
				case "compaction_delta":
					out.deltaPayloadRaw = deltaContentRaw
				}
			} else if deltaRaw != "null" {
				return out, false
			}
		}
		return out, true
	case "content_block_start":
		if seenIndex {
			if idx, ok := parseAnthropicFastJSONInt(indexRaw); ok {
				out.index = idx
				out.hasIndex = true
			} else if indexRaw != "null" {
				return out, false
			}
		}
		if seenBlock {
			if blockIsObj {
				switch out.blockType {
				case "text":
					out.blockPayloadRaw = blockTextRaw
				case "thinking":
					out.blockPayloadRaw = blockThinkingRaw
				case "tool_use", "server_tool_use", "mcp_tool_use":
					out.blockPayloadRaw = blockNameRaw
				case "compaction":
					out.blockPayloadRaw = blockContentRaw
				case "redacted_thinking":
					out.blockPayloadRaw = blockDataRaw
				}
			} else if blockRaw != "null" {
				return out, false
			}
		}
		return out, true
	default:
		return out, false
	}
}

func scanAnthropicFastDeltaObject(dataLine string, dataBytes []byte, start int) (end int, deltaType, textRaw, thinkingRaw, partialRaw, contentRaw string, ok bool) {
	i := skipJSONWhitespace(dataBytes, start+1)
	if i >= len(dataBytes) {
		return 0, "", "", "", "", "", false
	}
	if dataBytes[i] == '}' {
		return i + 1, "", "", "", "", "", true
	}
	seenType := false
	for {
		if i >= len(dataBytes) || dataBytes[i] != '"' {
			return 0, "", "", "", "", "", false
		}
		keyEnd, keyOK := validJSONString(dataBytes, i+1)
		if !keyOK || bytes.IndexByte(dataBytes[i+1:keyEnd-1], '\\') >= 0 {
			return 0, "", "", "", "", "", false
		}
		key := dataLine[i+1 : keyEnd-1]
		i = skipJSONWhitespace(dataBytes, keyEnd)
		if i >= len(dataBytes) || dataBytes[i] != ':' {
			return 0, "", "", "", "", "", false
		}
		i = skipJSONWhitespace(dataBytes, i+1)
		if i >= len(dataBytes) {
			return 0, "", "", "", "", "", false
		}
		valStart := i
		valEnd, valOK := validJSONValue(dataBytes, valStart)
		if !valOK {
			return 0, "", "", "", "", "", false
		}
		val := dataLine[valStart:valEnd]
		switch key {
		case "type":
			if seenType {
				return 0, "", "", "", "", "", false
			}
			seenType = true
			dt, plain := jsonPlainString(val)
			if !plain {
				return 0, "", "", "", "", "", false
			}
			deltaType = dt
		case "text":
			if textRaw != "" {
				return 0, "", "", "", "", "", false
			}
			textRaw = val
		case "thinking":
			if thinkingRaw != "" {
				return 0, "", "", "", "", "", false
			}
			thinkingRaw = val
		case "partial_json":
			if partialRaw != "" {
				return 0, "", "", "", "", "", false
			}
			partialRaw = val
		case "content":
			if contentRaw != "" {
				return 0, "", "", "", "", "", false
			}
			contentRaw = val
		}
		i = skipJSONWhitespace(dataBytes, valEnd)
		if i >= len(dataBytes) {
			return 0, "", "", "", "", "", false
		}
		if dataBytes[i] == ',' {
			i = skipJSONWhitespace(dataBytes, i+1)
			continue
		}
		if dataBytes[i] == '}' {
			return i + 1, deltaType, textRaw, thinkingRaw, partialRaw, contentRaw, true
		}
		return 0, "", "", "", "", "", false
	}
}

func scanAnthropicFastBlockObject(dataLine string, dataBytes []byte, start int) (end int, blockType, textRaw, thinkingRaw, nameRaw, contentRaw, dataRaw string, ok bool) {
	i := skipJSONWhitespace(dataBytes, start+1)
	if i >= len(dataBytes) {
		return 0, "", "", "", "", "", "", false
	}
	if dataBytes[i] == '}' {
		return i + 1, "", "", "", "", "", "", true
	}
	seenType := false
	for {
		if i >= len(dataBytes) || dataBytes[i] != '"' {
			return 0, "", "", "", "", "", "", false
		}
		keyEnd, keyOK := validJSONString(dataBytes, i+1)
		if !keyOK || bytes.IndexByte(dataBytes[i+1:keyEnd-1], '\\') >= 0 {
			return 0, "", "", "", "", "", "", false
		}
		key := dataLine[i+1 : keyEnd-1]
		i = skipJSONWhitespace(dataBytes, keyEnd)
		if i >= len(dataBytes) || dataBytes[i] != ':' {
			return 0, "", "", "", "", "", "", false
		}
		i = skipJSONWhitespace(dataBytes, i+1)
		if i >= len(dataBytes) {
			return 0, "", "", "", "", "", "", false
		}
		valStart := i
		valEnd, valOK := validJSONValue(dataBytes, valStart)
		if !valOK {
			return 0, "", "", "", "", "", "", false
		}
		val := dataLine[valStart:valEnd]
		switch key {
		case "type":
			if seenType {
				return 0, "", "", "", "", "", "", false
			}
			seenType = true
			bt, plain := jsonPlainString(val)
			if !plain {
				return 0, "", "", "", "", "", "", false
			}
			blockType = bt
		case "text":
			if textRaw != "" {
				return 0, "", "", "", "", "", "", false
			}
			textRaw = val
		case "thinking":
			if thinkingRaw != "" {
				return 0, "", "", "", "", "", "", false
			}
			thinkingRaw = val
		case "name":
			if nameRaw != "" {
				return 0, "", "", "", "", "", "", false
			}
			nameRaw = val
		case "content":
			if contentRaw != "" {
				return 0, "", "", "", "", "", "", false
			}
			contentRaw = val
		case "data":
			if dataRaw != "" {
				return 0, "", "", "", "", "", "", false
			}
			dataRaw = val
		}
		i = skipJSONWhitespace(dataBytes, valEnd)
		if i >= len(dataBytes) {
			return 0, "", "", "", "", "", "", false
		}
		if dataBytes[i] == ',' {
			i = skipJSONWhitespace(dataBytes, i+1)
			continue
		}
		if dataBytes[i] == '}' {
			return i + 1, blockType, textRaw, thinkingRaw, nameRaw, contentRaw, dataRaw, true
		}
		return 0, "", "", "", "", "", "", false
	}
}

func parseAnthropicFastJSONInt(raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	if i, err := strconv.Atoi(raw); err == nil {
		return i, true
	}
	if f, err := strconv.ParseFloat(raw, 64); err == nil {
		return int(f), true
	}
	return 0, false
}

func observeAnthropicFastMeterPayload(meter *anthropicOutputMeter, raw string, scratch []byte) (int, []byte) {
	if meter == nil || raw == "" || raw == "null" || raw == `""` {
		return 0, scratch
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		return meter.addJSONRaw(unsafe.Slice(unsafe.StringData(raw), len(raw))), scratch
	}
	decoded := appendGJSONRawAsString(scratch[:0], raw)
	if len(decoded) > 0 {
		meter.add(jsonView(decoded))
	}
	return len(decoded), decoded
}

func observeAnthropicFastDeltaProgress(progress *anthropicStreamProgress, deltaType, payloadRaw string, scratch []byte) (int, []byte) {
	if progress == nil || payloadRaw == "" {
		return 0, scratch
	}
	switch deltaType {
	case "text_delta", "compaction_delta":
		return observeAnthropicFastMeterPayload(&progress.text, payloadRaw, scratch)
	case "thinking_delta":
		return observeAnthropicFastMeterPayload(&progress.thinking, payloadRaw, scratch)
	case "input_json_delta":
		return observeAnthropicFastMeterPayload(&progress.tool, payloadRaw, scratch)
	default:
		return 0, scratch
	}
}

func observeAnthropicFastStartProgress(progress *anthropicStreamProgress, blockType, payloadRaw string, scratch []byte) (int, []byte) {
	if progress == nil || payloadRaw == "" {
		return 0, scratch
	}
	switch blockType {
	case "text", "compaction":
		return observeAnthropicFastMeterPayload(&progress.text, payloadRaw, scratch)
	case "thinking":
		return observeAnthropicFastMeterPayload(&progress.thinking, payloadRaw, scratch)
	case "tool_use", "server_tool_use", "mcp_tool_use":
		return observeAnthropicFastMeterPayload(&progress.tool, payloadRaw, scratch)
	case "redacted_thinking":
		if len(payloadRaw) >= 2 && payloadRaw[0] == '"' && payloadRaw[len(payloadRaw)-1] == '"' {
			decLen := apicompat.JSONStringDecodedLen(unsafe.Slice(unsafe.StringData(payloadRaw), len(payloadRaw)))
			if toks := apicompat.EstimateEncryptedBlobTokens(decLen); toks > 0 {
				progress.redactedThinkingTokens += toks
				return toks * 4, scratch
			}
		}
		return 0, scratch
	default:
		return 0, scratch
	}
}

type anthropicFlexibleInt struct {
	val      int
	valid    bool
	isNumber bool
}

func decodeAnthropicLifecycleJSONString(raw string) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	if strings.IndexByte(raw, '\\') < 0 {
		return raw[1 : len(raw)-1], true
	}
	var s string
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return "", false
	}
	return s, true
}

// parseAnthropicFlexibleIntRaw mirrors encoding/json -> map[string]any +
// parseSSEUsageInt semantics for a single raw JSON value. Returning a zero
// anthropicFlexibleInt on non-numeric / non-integer values guarantees that a
// duplicate key (e.g. `"output_tokens":42,"output_tokens":false`) clears the
// earlier value just like map[string]any overwriting the key.
func parseAnthropicFlexibleIntRaw(raw string) anthropicFlexibleInt {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 {
		return anthropicFlexibleInt{}
	}
	if raw[0] == '"' {
		if s, ok := decodeAnthropicLifecycleJSONString(raw); ok {
			if parsed, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
				return anthropicFlexibleInt{val: parsed, valid: true}
			}
		}
		return anthropicFlexibleInt{}
	}
	if raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9') {
		if len(raw) <= 15 {
			if parsed, err := strconv.Atoi(raw); err == nil {
				return anthropicFlexibleInt{val: parsed, valid: true, isNumber: true}
			}
		}
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil {
			return anthropicFlexibleInt{val: int(parsed), valid: true, isNumber: true}
		}
	}
	return anthropicFlexibleInt{}
}

type anthropicSSECacheCreation struct {
	Ephemeral5mInputTokens anthropicFlexibleInt
	Ephemeral1hInputTokens anthropicFlexibleInt
}

type anthropicSSEServerToolUse struct {
	WebSearchRequests anthropicFlexibleInt
}

type anthropicSSEUsage struct {
	InputTokens              anthropicFlexibleInt
	OutputTokens             anthropicFlexibleInt
	CacheCreationInputTokens anthropicFlexibleInt
	CacheReadInputTokens     anthropicFlexibleInt
	CachedTokens             anthropicFlexibleInt
	CacheCreation            *anthropicSSECacheCreation
	ServerToolUse            *anthropicSSEServerToolUse
}

type anthropicSSELifecycleMessage struct {
	ID    string
	Model string
	Usage *anthropicSSEUsage
}

type anthropicSSELifecycleDelta struct {
	StopReason string
}

type anthropicSSELifecycleEvent struct {
	Type    string
	Model   string
	Message *anthropicSSELifecycleMessage
	Delta   *anthropicSSELifecycleDelta
	Usage   *anthropicSSEUsage
}

func parseAnthropicCacheCreationFast(raw string) (*anthropicSSECacheCreation, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, true
	}
	var cc anthropicSSECacheCreation
	ok := jsonForEachMember(raw, func(key, val string) bool {
		switch key {
		case "ephemeral_5m_input_tokens":
			cc.Ephemeral5mInputTokens = parseAnthropicFlexibleIntRaw(val)
		case "ephemeral_1h_input_tokens":
			cc.Ephemeral1hInputTokens = parseAnthropicFlexibleIntRaw(val)
		}
		return true
	})
	if !ok {
		return nil, false
	}
	return &cc, true
}

func parseAnthropicServerToolUseFast(raw string) (*anthropicSSEServerToolUse, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, true
	}
	var stu anthropicSSEServerToolUse
	memberCount := 0
	ok := jsonForEachMember(raw, func(key, val string) bool {
		memberCount++
		if key == "web_search_requests" {
			stu.WebSearchRequests = parseAnthropicFlexibleIntRaw(val)
		}
		return true
	})
	if !ok {
		return nil, false
	}
	if memberCount == 0 {
		return nil, true
	}
	return &stu, true
}

func parseAnthropicSSEUsageFast(raw string) (*anthropicSSEUsage, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, true
	}
	var u anthropicSSEUsage
	memberCount := 0
	nestedOK := true
	ok := jsonForEachMember(raw, func(key, val string) bool {
		memberCount++
		switch key {
		case "input_tokens":
			u.InputTokens = parseAnthropicFlexibleIntRaw(val)
		case "output_tokens":
			u.OutputTokens = parseAnthropicFlexibleIntRaw(val)
		case "cache_creation_input_tokens":
			u.CacheCreationInputTokens = parseAnthropicFlexibleIntRaw(val)
		case "cache_read_input_tokens":
			u.CacheReadInputTokens = parseAnthropicFlexibleIntRaw(val)
		case "cached_tokens":
			u.CachedTokens = parseAnthropicFlexibleIntRaw(val)
		case "cache_creation":
			cc, ccOK := parseAnthropicCacheCreationFast(val)
			if !ccOK {
				nestedOK = false
				return false
			}
			u.CacheCreation = cc
		case "server_tool_use":
			stu, stuOK := parseAnthropicServerToolUseFast(val)
			if !stuOK {
				nestedOK = false
				return false
			}
			u.ServerToolUse = stu
		case "iterations":
			nestedOK = false
			return false
		}
		return true
	})
	if !ok || !nestedOK {
		return nil, false
	}
	if memberCount == 0 {
		return nil, true
	}
	return &u, true
}

// parseAnthropicSSELifecycleEvent decodes message_start / message_delta frames
// via a single-pass exact-key scanner. Unlike encoding/json struct unmarshaling,
// key matching is strictly case-sensitive and duplicate keys overwrite earlier
// values identically to map[string]any. Any escaped key or malformed JSON
// returns ok=false so the caller falls back to map[string]any.
func parseAnthropicSSELifecycleEvent(data []byte) (anthropicSSELifecycleEvent, bool) {
	var ev anthropicSSELifecycleEvent
	if !validJSON(data) {
		return ev, false
	}
	nestedOK := true
	ok := jsonForEachMember(jsonView(data), func(key, val string) bool {
		switch key {
		case "type":
			if s, sOK := decodeAnthropicLifecycleJSONString(val); sOK {
				ev.Type = s
			} else {
				ev.Type = ""
			}
		case "model":
			if s, sOK := decodeAnthropicLifecycleJSONString(val); sOK {
				ev.Model = s
			} else {
				ev.Model = ""
			}
		case "message":
			trimmed := strings.TrimSpace(val)
			if len(trimmed) == 0 || trimmed[0] != '{' {
				ev.Message = nil
				return true
			}
			msg := &anthropicSSELifecycleMessage{}
			msgNestedOK := true
			msgOK := jsonForEachMember(trimmed, func(mk, mv string) bool {
				switch mk {
				case "id":
					if s, sOK := decodeAnthropicLifecycleJSONString(mv); sOK {
						msg.ID = s
					} else {
						msg.ID = ""
					}
				case "model":
					if s, sOK := decodeAnthropicLifecycleJSONString(mv); sOK {
						msg.Model = s
					} else {
						msg.Model = ""
					}
				case "usage":
					u, uOK := parseAnthropicSSEUsageFast(mv)
					if !uOK {
						msgNestedOK = false
						return false
					}
					msg.Usage = u
				}
				return true
			})
			if !msgOK || !msgNestedOK {
				nestedOK = false
				return false
			}
			ev.Message = msg
		case "delta":
			trimmed := strings.TrimSpace(val)
			if len(trimmed) == 0 || trimmed[0] != '{' {
				ev.Delta = nil
				return true
			}
			delta := &anthropicSSELifecycleDelta{}
			deltaOK := jsonForEachMember(trimmed, func(dk, dv string) bool {
				if dk == "stop_reason" {
					if s, sOK := decodeAnthropicLifecycleJSONString(dv); sOK {
						delta.StopReason = s
					} else {
						delta.StopReason = ""
					}
				}
				return true
			})
			if !deltaOK {
				nestedOK = false
				return false
			}
			ev.Delta = delta
		case "usage":
			u, uOK := parseAnthropicSSEUsageFast(val)
			if !uOK {
				nestedOK = false
				return false
			}
			ev.Usage = u
		}
		return true
	})
	if !ok || !nestedOK {
		return ev, false
	}
	if ev.Type != "message_start" && ev.Type != "message_delta" {
		return ev, false
	}
	return ev, true
}

func anthropicSSEUsageNeedsReconcileCachedTokens(u *anthropicSSEUsage) bool {
	if u == nil {
		return false
	}
	if u.CacheReadInputTokens.isNumber && u.CacheReadInputTokens.val > 0 {
		return false
	}
	return u.CachedTokens.isNumber && u.CachedTokens.val > 0
}

func anthropicSSEUsageNeedsCacheTTLRewrite(u *anthropicSSEUsage, target string) bool {
	if u == nil || u.CacheCreation == nil {
		return false
	}
	v5m := 0
	if u.CacheCreation.Ephemeral5mInputTokens.valid {
		v5m = u.CacheCreation.Ephemeral5mInputTokens.val
	}
	v1h := 0
	if u.CacheCreation.Ephemeral1hInputTokens.valid {
		v1h = u.CacheCreation.Ephemeral1hInputTokens.val
	}
	total := v5m + v1h
	if total == 0 {
		return false
	}
	if target == "1h" {
		return v1h != total
	}
	return v5m != total
}

func (ev *anthropicSSELifecycleEvent) needsJSONRewrite(needModelReplace bool, mappedModel string, hasOverride bool, overrideTarget string) bool {
	if needModelReplace && ev.Message != nil && ev.Message.Model == mappedModel {
		return true
	}
	if ev.Type == "message_start" {
		if ev.Message != nil && ev.Message.Usage != nil {
			if anthropicSSEUsageNeedsReconcileCachedTokens(ev.Message.Usage) {
				return true
			}
			if hasOverride && anthropicSSEUsageNeedsCacheTTLRewrite(ev.Message.Usage, overrideTarget) {
				return true
			}
		}
		return false
	}
	if ev.Type == "message_delta" && ev.Usage != nil {
		if anthropicSSEUsageNeedsReconcileCachedTokens(ev.Usage) {
			return true
		}
		if hasOverride && anthropicSSEUsageNeedsCacheTTLRewrite(ev.Usage, overrideTarget) {
			return true
		}
	}
	return false
}

func (u *anthropicSSEUsage) reportsPositiveCacheUsage() bool {
	if u == nil {
		return false
	}
	if u.CacheReadInputTokens.valid && u.CacheReadInputTokens.val > 0 {
		return true
	}
	if u.CacheCreationInputTokens.valid && u.CacheCreationInputTokens.val > 0 {
		return true
	}
	if u.CachedTokens.valid && u.CachedTokens.val > 0 {
		return true
	}
	if u.CacheCreation != nil {
		if u.CacheCreation.Ephemeral5mInputTokens.valid && u.CacheCreation.Ephemeral5mInputTokens.val > 0 {
			return true
		}
		if u.CacheCreation.Ephemeral1hInputTokens.valid && u.CacheCreation.Ephemeral1hInputTokens.val > 0 {
			return true
		}
	}
	return false
}

func (u *anthropicSSEUsage) reportsPositiveInputUsage() bool {
	if u == nil {
		return false
	}
	if u.InputTokens.valid && u.InputTokens.val > 0 {
		return true
	}
	return u.reportsPositiveCacheUsage()
}

func (ev *anthropicSSELifecycleEvent) extractUsagePatch() *sseUsagePatch {
	switch ev.Type {
	case "message_start":
		if ev.Message == nil || ev.Message.Usage == nil {
			return nil
		}
		u := ev.Message.Usage
		patch := &sseUsagePatch{}
		if u.OutputTokens.valid {
			patch.outputTokens = clampNonNegativeInt(u.OutputTokens.val)
			patch.hasOutputTokens = true
		}
		patch.hasInputTokens = true
		if u.InputTokens.valid {
			patch.inputTokens = clampNonNegativeInt(u.InputTokens.val)
		}
		patch.hasCacheCreationInput = true
		if u.CacheCreationInputTokens.valid {
			patch.cacheCreationInputTokens = clampNonNegativeInt(u.CacheCreationInputTokens.val)
		}
		patch.hasCacheReadInput = true
		if u.CacheReadInputTokens.valid {
			patch.cacheReadInputTokens = clampNonNegativeInt(u.CacheReadInputTokens.val)
		}
		if u.CacheCreation != nil {
			if u.CacheCreation.Ephemeral5mInputTokens.valid {
				patch.cacheCreation5mTokens = clampNonNegativeInt(u.CacheCreation.Ephemeral5mInputTokens.val)
				patch.hasCacheCreation5m = true
			}
			if u.CacheCreation.Ephemeral1hInputTokens.valid {
				patch.cacheCreation1hTokens = clampNonNegativeInt(u.CacheCreation.Ephemeral1hInputTokens.val)
				patch.hasCacheCreation1h = true
			}
		}
		if u.ServerToolUse != nil && u.ServerToolUse.WebSearchRequests.valid {
			patch.webSearchRequests = clampNonNegativeInt(u.ServerToolUse.WebSearchRequests.val)
			patch.hasWebSearchRequests = true
		}
		return patch

	case "message_delta":
		patch := &sseUsagePatch{}
		if ev.Delta != nil && isClaudeRefusalStopReason(ev.Delta.StopReason) {
			patch.refusal = true
		}
		u := ev.Usage
		if u == nil {
			if patch.refusal {
				return patch
			}
			return nil
		}
		hasPositiveInputUsage := u.reportsPositiveInputUsage()
		if u.InputTokens.valid {
			raw := u.InputTokens.val
			v := clampNonNegativeInt(raw)
			if v != 0 || (raw == 0 && u.reportsPositiveCacheUsage()) {
				patch.inputTokens = v
				patch.hasInputTokens = true
			}
		}
		if u.OutputTokens.valid {
			patch.outputTokens = clampNonNegativeInt(u.OutputTokens.val)
			patch.hasOutputTokens = true
		}
		if u.CacheCreationInputTokens.valid {
			raw := u.CacheCreationInputTokens.val
			v := clampNonNegativeInt(raw)
			if v != 0 || (raw == 0 && hasPositiveInputUsage) {
				patch.cacheCreationInputTokens = v
				patch.hasCacheCreationInput = true
			}
		}
		if u.CacheReadInputTokens.valid {
			raw := u.CacheReadInputTokens.val
			v := clampNonNegativeInt(raw)
			if v != 0 || (raw == 0 && hasPositiveInputUsage) {
				patch.cacheReadInputTokens = v
				patch.hasCacheReadInput = true
			}
		}
		if u.CacheCreation != nil {
			if u.CacheCreation.Ephemeral5mInputTokens.valid {
				patch.cacheCreation5mTokens = clampNonNegativeInt(u.CacheCreation.Ephemeral5mInputTokens.val)
				patch.hasCacheCreation5m = true
			}
			if u.CacheCreation.Ephemeral1hInputTokens.valid {
				patch.cacheCreation1hTokens = clampNonNegativeInt(u.CacheCreation.Ephemeral1hInputTokens.val)
				patch.hasCacheCreation1h = true
			}
		}
		if u.ServerToolUse != nil && u.ServerToolUse.WebSearchRequests.valid {
			patch.webSearchRequests = clampNonNegativeInt(u.ServerToolUse.WebSearchRequests.val)
			patch.hasWebSearchRequests = true
		}
		return patch
	}
	return nil
}
