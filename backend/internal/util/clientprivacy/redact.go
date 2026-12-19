// Package clientprivacy removes private upstream diagnostics at client-facing
// error boundaries. It must never be applied to successful model/tool content.
package clientprivacy

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

const (
	redacted      = "[redacted]"
	maxDepth      = 32
	maxInputBytes = 2 << 20
	fallbackJSON  = `{"error":{"type":"upstream_error","message":"Upstream error details redacted"}}`
)

var (
	privateKeyPattern        = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
	urlPattern               = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s<>"'\\]+`)
	credentialPattern        = regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+[a-z0-9_./+=:-]+`)
	tokenPattern             = regexp.MustCompile(`\b(?:(?:sk|rk|pk|ghp|gho|github_pat)[-_][A-Za-z0-9_-]{12,}|AIza[A-Za-z0-9_-]{30,}|GOCSPX-[A-Za-z0-9_-]{20,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)\b`)
	emailPattern             = regexp.MustCompile(`(?i)\b[a-z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-z0-9.-]+\.[a-z]{2,63}\b`)
	hostDiagnosticPattern    = regexp.MustCompile(`(?i)(\b(?:lookup|dial\s+(?:tcp|udp|ip|unix)[46]?|connect(?:ing)?\s+to|resolve|for\s+host|server\s+name|certificate\s+is\s+valid\s+for)\s+)((?:[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?\.)+[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?(?::[0-9]{1,5})?)\b`)
	domainPattern            = regexp.MustCompile(`(?i)\b(?:[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?\.)+[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?(?::[0-9]{1,5})?\b`)
	ipv4Pattern              = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b(?::[0-9]{1,5})?`)
	ipv6Pattern              = regexp.MustCompile(`[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]+(?:%[0-9A-Za-z_.-]+)?`)
	assignmentPattern        = regexp.MustCompile(`(?i)(\b(?:api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|client[_-]?secret|secret|password|passwd|authorization|cookie|credential(?:s)?|private[_-]?key|mnemonic|seed|account(?:[_-]?(?:id|name|email))?|upstream(?:[_-]?(?:url|host|endpoint|account|name))?|proxy(?:[_-]?(?:url|host|name))?|base[_-]?url|endpoint|hostname|server[_-]?ip|token|key)\b["']?\s*[:=]\s*)(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\r\n,;}&<>]+)`)
	unicodeEscapePattern     = regexp.MustCompile(`\\u[0-9a-fA-F]{4}`)
	credentialContextPattern = regexp.MustCompile(`(?i)(\b(?:(?:incorrect|invalid|revoked|expired)\s+(?:api[ _-]?key|access[ _-]?token|token|credential|authorization)(?:\s+(?:provided|supplied|used|received))?|(?:api[ _-]?key|access[ _-]?token|token|credential)\s+(?:provided|supplied|used|received))\s*[:=]\s*)(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s,;<>]+)`)
	accountContextPattern    = regexp.MustCompile(`(?i)\b(?:account|proxy)\s+(?:id\s*[:=#]?\s*)?#?[0-9]+(?:\s*\([^\r\n)]*\))?`)
)

// Text sanitizes free-form error text without altering safe text or whitespace.
// Every URL is redacted except official public vendor links (publicurl.go).
func Text(input string) string {
	return redactText(input, true)
}

// redactText is Text with the public-link exemption switchable: false redacts
// every URL.
func redactText(input string, keepPublicURLs bool) string {
	if len(input) > maxInputBytes {
		return redacted
	}
	if len(input) == 0 {
		return input
	}
	// Diagnostics can contain HTML entities or JSON escapes even when they are
	// embedded in a larger text message. Decode for detection, but preserve the
	// original encoding when it contained no sensitive content.
	decoded, ok := decodeDiagnosticText(input)
	if !ok {
		return redacted
	}

	// Single-pass ASCII feature scan to skip regexes that mathematically cannot
	// match harmless header/status strings (e.g. "text/event-stream", "no-cache",
	// "1000", ISO timestamps, request IDs).
	var (
		hasDash, hasUnderscore, hasColon, hasSlash  bool
		hasAt, hasSpace, hasDigit, hasA, hasB, hasP bool
		hasDoubleColon, hasAlphaBeforeDelim         bool
		hasContactDelim                             bool
		hasNonASCII, hasASCIIContactPair            bool
		colonCount, dotCount                        int
	)
	var prev byte
	for i := 0; i < len(decoded); i++ {
		c := decoded[i]
		if c >= 0x80 {
			hasNonASCII = true
			prev = c
			continue
		}
		if i > 0 && isASCIIContactPair(prev, c) {
			hasASCIIContactPair = true
		}
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '-':
			hasDash = true
			if isASCIIAlpha(prev) || prev == '.' || prev == '"' || prev == '\'' || prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' || prev == '\f' {
				hasContactDelim = true
			}
		case c == '#':
			if isASCIIAlpha(prev) || prev == '.' || prev == '"' || prev == '\'' || prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' || prev == '\f' {
				hasContactDelim = true
			}
		case c == '_':
			hasUnderscore = true
		case c == ':':
			hasColon = true
			colonCount++
			if prev == ':' {
				hasDoubleColon = true
			}
			if isASCIIAlpha(prev) || prev == '"' || prev == '\'' || prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' || prev == '\f' {
				hasAlphaBeforeDelim = true
			} else if prev == '.' {
				hasContactDelim = true
			}
		case c == '=':
			if isASCIIAlpha(prev) || prev == '"' || prev == '\'' || prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' || prev == '\f' {
				hasAlphaBeforeDelim = true
			} else if prev == '.' {
				hasContactDelim = true
			}
		case c == '/':
			hasSlash = true
		case c == '@':
			hasAt = true
		case c == '.':
			dotCount++
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			hasSpace = true
		case c == 'a' || c == 'A':
			hasA = true
		case c == 'b' || c == 'B':
			hasB = true
		case c == 'p' || c == 'P':
			hasP = true
		}
		prev = c
	}

	hasDot := dotCount > 0
	out := decoded
	if hasDash && strings.Contains(out, "-----BEGIN ") && privateKeyPattern.MatchString(out) {
		out = privateKeyPattern.ReplaceAllString(out, redacted)
	}
	var keeper urlKeeper
	if hasColon && hasSlash && strings.Contains(out, "://") && urlPattern.MatchString(out) {
		// Input that already carries placeholder runes could forge a kept link, so
		// it gets the strict path.
		keeper.enabled = keepPublicURLs && !hasURLPlaceholder(decoded)
		out = urlPattern.ReplaceAllStringFunc(out, keeper.replace)
	}
	if hasNonASCII || hasASCIIContactPair || (hasDot && hasSlash) {
		out = redactVendorPromo(out, hasNonASCII, hasASCIIContactPair, hasSpace, hasAlphaBeforeDelim || hasContactDelim, hasAt, hasDot, hasSlash)
	}
	if hasSpace && hasB && credentialPattern.MatchString(out) {
		out = credentialPattern.ReplaceAllString(out, redacted)
	}
	if hasAlphaBeforeDelim && hasSpace && credentialContextPattern.MatchString(out) {
		out = credentialContextPattern.ReplaceAllString(out, `${1}`+redacted)
	}
	if hasSpace && hasDigit && (hasA || hasP) && accountContextPattern.MatchString(out) {
		out = accountContextPattern.ReplaceAllString(out, redacted)
	}
	if mayContainTokenPrefix(out, hasDash, hasUnderscore, dotCount) && tokenPattern.MatchString(out) {
		out = tokenPattern.ReplaceAllString(out, redacted)
	}
	if hasAt && hasDot && emailPattern.MatchString(out) {
		out = emailPattern.ReplaceAllString(out, redacted)
	}
	// IPv6 runs first so IPv4-mapped IPv6 addresses are removed as a whole.
	// Every valid RFC 4291 IPv6 address has either "::" or at least 6 colons.
	if (hasDoubleColon || colonCount >= 6) && ipv6Pattern.MatchString(out) {
		out = ipv6Pattern.ReplaceAllStringFunc(out, func(value string) string {
			if _, err := netip.ParseAddr(value); err == nil {
				return redacted
			}
			return value
		})
	}
	if dotCount >= 3 && hasDigit && ipv4Pattern.MatchString(out) {
		out = ipv4Pattern.ReplaceAllStringFunc(out, func(value string) string {
			address := value
			if host, _, err := net.SplitHostPort(value); err == nil {
				address = host
			}
			if _, err := netip.ParseAddr(address); err == nil {
				return redacted
			}
			return value
		})
	}
	// Redact hostnames appearing in transport/DNS diagnostic phrases before
	// JSON-path exemptions so hosts like "lookup messages.relay.it" never slip through.
	if hasDot && hasSpace && hostDiagnosticPattern.MatchString(out) {
		out = hostDiagnosticPattern.ReplaceAllStringFunc(out, func(match string) string {
			parts := hostDiagnosticPattern.FindStringSubmatch(match)
			if len(parts) != 3 {
				return match
			}
			if !isHostDiagnosticToken(parts[2]) {
				return match
			}
			return parts[1] + redacted
		})
	}
	if hasDot && domainPattern.MatchString(out) {
		out = domainPattern.ReplaceAllStringFunc(out, func(value string) string {
			if !shouldRedactDomainToken(value) {
				return value
			}
			return redacted
		})
	}
	if hasAlphaBeforeDelim && assignmentPattern.MatchString(out) {
		out = assignmentPattern.ReplaceAllString(out, `${1}`+redacted)
	}
	out = keeper.restore(out)
	if out == decoded {
		return input
	}
	return out
}

// mayContainTokenPrefix checks exact case-sensitive prefixes required by
// tokenPattern before entering the regexp engine.
func mayContainTokenPrefix(s string, hasDash, hasUnderscore bool, dotCount int) bool {
	if hasDash {
		if strings.Contains(s, "sk-") || strings.Contains(s, "rk-") || strings.Contains(s, "pk-") ||
			strings.Contains(s, "ghp-") || strings.Contains(s, "gho-") ||
			strings.Contains(s, "github_pat-") || strings.Contains(s, "GOCSPX-") {
			return true
		}
	}
	if hasUnderscore {
		if strings.Contains(s, "sk_") || strings.Contains(s, "rk_") || strings.Contains(s, "pk_") ||
			strings.Contains(s, "ghp_") || strings.Contains(s, "gho_") || strings.Contains(s, "github_pat_") {
			return true
		}
	}
	if len(s) >= 34 && strings.Contains(s, "AIza") {
		return true
	}
	if dotCount >= 2 && strings.Contains(s, "eyJ") {
		return true
	}
	return false
}

func decodeDiagnosticText(input string) (string, bool) {
	if strings.IndexByte(input, '&') < 0 && strings.IndexByte(input, '\\') < 0 {
		return input, true
	}
	decoded := input
	for depth := 0; depth <= maxDepth; depth++ {
		next := decoded
		if strings.Contains(next, `\/`) {
			next = strings.ReplaceAll(next, `\/`, "/")
		}
		if strings.IndexByte(next, '&') >= 0 {
			next = html.UnescapeString(next)
		}
		if strings.Contains(next, `\u`) {
			next = unicodeEscapePattern.ReplaceAllStringFunc(next, func(value string) string {
				if unquoted, err := strconv.Unquote(`"` + value + `"`); err == nil {
					return unquoted
				}
				return value
			})
		}
		if next == decoded {
			return decoded, true
		}
		decoded = next
	}
	return "", false
}

// shouldRedactDomainToken decides whether a dotted token captured by domainPattern
// looks like a hostname rather than a version number or JSON API field path.
// Capturing the full dotted token before validating prevents prefix matches such
// as "messages.0.content" inside "messages.0.content.0.foo_unknown_field".
func shouldRedactDomainToken(value string) bool {
	host := value
	hasPort := false
	if idx := strings.LastIndexByte(value, ':'); idx >= 0 {
		host = value[:idx]
		hasPort = true
	}
	lastDot := strings.LastIndexByte(host, '.')
	if lastDot <= 0 || lastDot == len(host)-1 {
		return false
	}
	if !isValidDomainTLD(host[lastDot+1:]) {
		return false
	}
	if !hasPort && safeProtocolPath(host) {
		return false
	}
	return true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

// isValidDomainTLD checks whether a trailing DNS label is a syntactically valid
// top-level domain (pure ASCII letters 2..63 or punycode xn--...). Snake_case
// identifiers like "foo_unknown_field" or "block_binding" contain '_' and are
// never valid DNS TLDs.
func isValidDomainTLD(label string) bool {
	n := len(label)
	if n < 2 || n > 63 {
		return false
	}
	if n >= 6 && strings.EqualFold(label[:4], "xn--") {
		for i := 4; i < n; i++ {
			b := label[i]
			if !isASCIIAlpha(b) && !isASCIIDigit(b) && b != '-' {
				return false
			}
		}
		return label[n-1] != '-'
	}
	for i := 0; i < n; i++ {
		if !isASCIIAlpha(label[i]) {
			return false
		}
	}
	return true
}

// isHostDiagnosticToken checks whether the token after a DNS/transport keyword
// (e.g. "lookup <host>", "dial tcp <host>:443") has a syntactically valid DNS
// TLD or an explicit port, regardless of JSON schema root prefixes.
func isHostDiagnosticToken(value string) bool {
	host := value
	hasPort := false
	if idx := strings.LastIndexByte(value, ':'); idx >= 0 {
		host = value[:idx]
		hasPort = true
	}
	lastDot := strings.LastIndexByte(host, '.')
	if lastDot <= 0 || lastDot == len(host)-1 {
		return false
	}
	if hasPort {
		return true
	}
	return isValidDomainTLD(host[lastDot+1:])
}

var blockedInternalDomainTLDs = map[string]struct{}{
	"test": {}, "example": {}, "invalid": {}, "localhost": {},
	"local": {}, "internal": {}, "corp": {}, "lan": {}, "home": {}, "arpa": {},
	"svc": {}, "cluster": {}, "nip": {}, "sslip": {},
}

// safeIndexedJSONLeafFields lists common JSON schema leaf field names that
// happen to collide with ICANN gTLDs/ccTLDs (e.g. ".foo", ".id", ".name") and
// may appear directly after an integer array index like "messages.0.content.0.foo".
var safeIndexedJSONLeafFields = map[string]struct{}{
	"id": {}, "name": {}, "data": {}, "code": {}, "foo": {}, "bar": {},
	"call": {}, "chat": {}, "map": {}, "page": {}, "read": {}, "save": {},
	"search": {}, "show": {}, "talk": {}, "tools": {},
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return true
}

func isSafeProtocolPathRoot(part string) bool {
	switch part {
	case "messages", "tools", "tool_choice", "input", "output", "output_config",
		"choices", "content", "contents", "system", "system_instruction", "systemInstruction",
		"thinking", "metadata", "generation_config", "generationConfig", "response_format",
		"cache_control", "reasoning", "context_management", "mcp_servers", "container",
		"audio", "stream_options", "web_search_options", "safety_settings", "safetySettings",
		"prediction", "betas":
		return true
	default:
		return false
	}
}

func isJSONPathSegment(part string) bool {
	if part == "" {
		return false
	}
	allDigits := true
	for i := 0; i < len(part); i++ {
		b := part[i]
		if b < '0' || b > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return true
	}
	first := part[0]
	if !isASCIIAlpha(first) && first != '_' {
		return false
	}
	for i := 1; i < len(part); i++ {
		b := part[i]
		if !isASCIIAlpha(b) && !isASCIIDigit(b) && b != '_' {
			return false
		}
	}
	return true
}

// safeProtocolPath distinguishes documented event names and parameter paths
// from hostnames. Arbitrary dotted strings are deliberately not exempted.
func safeProtocolPath(value string) bool {
	for _, known := range []string{
		"response.failed", "response.completed", "response.created", "response.in_progress", "response.incomplete",
		"response.output_text.delta", "response.function_call_arguments.delta", "response.error.message",
		"error.message", "error.type", "error.code", "message.start", "message.stop",
		"io.EOF", "net.Error", "url.Error", "http.Client", "context.Canceled", "context.DeadlineExceeded",
		// Anthropic Messages 官方的参数路径与错误字段：这些是公开 API 文档里
		// 的字段名，暴露给客户端不构成上游诊断泄漏，但被误判成域名后客户端
		// 完全看不懂报错（曾把 thinking.type.enabled 打码成 [redacted]）。
		"thinking.type.enabled", "thinking.type.adaptive", "thinking.type.disabled", "thinking.type",
		"thinking.budget_tokens", "output_config.effort", "output_config.format",
		// OpenAI Responses 官方参数路径（structured outputs），避免将 text.format 误判为域名。
		"text.format", "text.format.type", "text.format.name", "text.format.schema", "text.verbosity",
		"temperature", "max_tokens", "top_p", "top_k", "stop_sequences",
		"tool_choice.type", "tool_choice.name", "content.type",
		"messages.content", "messages.role", "system.content", "metadata.user_id",
		"error.request_id", "error.docs",
	} {
		if value == known {
			return true
		}
	}
	parts := strings.Split(value, ".")
	if len(parts) < 2 {
		return false
	}
	if parts[0] == "response" && len(parts) >= 3 {
		suffix := strings.Join(parts[2:], ".")
		switch parts[1] {
		case "output_item", "content_part", "reasoning_summary_part":
			return suffix == "added" || suffix == "done"
		case "output_text":
			return suffix == "delta" || suffix == "done" || suffix == "annotation.added"
		case "refusal", "function_call_arguments", "reasoning_text", "reasoning_summary_text":
			return suffix == "delta" || suffix == "done"
		case "web_search_call", "file_search_call":
			return suffix == "in_progress" || suffix == "searching" || suffix == "completed"
		case "image_generation_call":
			return suffix == "in_progress" || suffix == "generating" || suffix == "partial_image" || suffix == "completed"
		case "error":
			return suffix == "message" || suffix == "type" || suffix == "code" || suffix == "param"
		}
	}
	// Support optional Pydantic/FastAPI "body." prefix before a known API schema root.
	if parts[0] == "body" && len(parts) >= 3 && isSafeProtocolPathRoot(parts[1]) {
		parts = parts[1:]
	}
	if !isSafeProtocolPathRoot(parts[0]) {
		return false
	}
	lastLower := lowerASCII(parts[len(parts)-1])
	if _, blocked := blockedInternalDomainTLDs[lastLower]; blocked {
		return false
	}
	if _, icann := publicsuffix.PublicSuffix(lowerASCII(value)); icann {
		// Reject any path ending in a real ICANN TLD (e.g. "messages.relay.it")
		// unless it is a recognized JSON leaf field inside an indexed schema path
		// (e.g. "messages.0.content.0.foo", "tools.0.name", "tools.0.function.name").
		hasArrayIndex := false
		for _, seg := range parts[1 : len(parts)-1] {
			if isAllDigits(seg) {
				hasArrayIndex = true
				break
			}
		}
		if !hasArrayIndex {
			return false
		}
		if _, allowedLeaf := safeIndexedJSONLeafFields[lastLower]; !allowedLeaf {
			return false
		}
	}
	for index, part := range parts[1:] {
		if index > 0 && parts[index] == "properties" && part != "" && !strings.ContainsAny(part, ":/@") {
			continue
		}
		if !isJSONPathSegment(part) {
			return false
		}
	}
	return true
}

func privateField(key string) bool {
	key = strings.ToLower(strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r == ' ' {
			return -1
		}
		return r
	}, key))
	// Provider-specific aliases must not bypass the same boundary. Keep only
	// correlation/status fields under the upstream namespace.
	if strings.HasPrefix(key, "upstream") {
		switch key {
		case "upstreamstatus", "upstreamstatuscode", "upstreamrequestid", "upstreamerrorcode":
			return false
		default:
			return true
		}
	}
	if strings.HasPrefix(key, "proxy") || strings.HasPrefix(key, "account") {
		return true
	}
	for _, suffix := range []string{"apikey", "accesstoken", "refreshtoken", "clientsecret", "password", "privatekey"} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	switch key {
	case "key", "apikey", "token", "accesstoken", "refreshtoken", "idtoken", "secret", "clientsecret", "password", "passwd",
		"authorization", "authorizationcode", "cookie", "setcookie", "credentials", "credential", "privatekey", "mnemonic", "seed",
		"account", "accountid", "accountname", "accountemail", "email", "useremail", "username", "userid",
		"upstream", "upstreamurl", "upstreamhost", "upstreamendpoint", "upstreamaccount", "upstreamaccountid", "upstreamname",
		"proxy", "proxyid", "proxyurl", "proxyhost", "proxyname", "baseurl", "endpoint", "url", "host", "hostname", "ip", "serverip",
		"headers", "requestheaders", "responseheaders", "stack", "stacktrace", "traceback", "debug", "debuginfo",
		"raw", "rawbody", "requestbody", "responsebody", "tenant", "tenantid", "organization", "organizationid":
		return true
	}
	return false
}

// JSON sanitizes an error document while preserving safe documents byte for
// byte. A token walk visits duplicate object keys too, so an overwritten secret
// cannot survive in the original bytes returned by the unchanged fast path.
// Malformed JSON is treated as free-form diagnostic text.
func JSON(input []byte) []byte {
	return JSONWithStatus(input, 0)
}

// JSONWithStatus also supplies the HTTP status for relay-owned error types.
// A stream without an error HTTP status uses the neutral upstream_error type.
func JSONWithStatus(input []byte, status int) []byte {
	if len(input) > maxInputBytes {
		return []byte(fallbackJSON)
	}
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	value, changed, err := readJSONValue(decoder, 0, status)
	if err != nil {
		// JSON-valid but excessively nested diagnostics fail closed.
		trimmed := bytes.TrimSpace(input)
		if json.Valid(input) || len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			return []byte(fallbackJSON)
		}
		return []byte(Text(string(input)))
	}
	if _, err := decoder.Token(); err != io.EOF {
		return []byte(fallbackJSON)
	}
	if !changed {
		return input
	}
	result, err := json.Marshal(value)
	if err != nil {
		return []byte(fallbackJSON)
	}
	return result
}

func readJSONValue(decoder *json.Decoder, depth, status int) (any, bool, error) {
	if depth > maxDepth {
		return nil, true, errTooDeep
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, false, err
	}
	switch value := token.(type) {
	case string:
		safe := Text(value)
		return safe, safe != value, nil
	case json.Delim:
		switch value {
		case '{':
			result := make(map[string]any)
			changed := false
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return nil, changed, err
				}
				key, ok := keyToken.(string)
				if !ok {
					return nil, changed, errInvalidJSON
				}
				item, itemChanged, err := readJSONValue(decoder, depth+1, status)
				if err != nil {
					return nil, changed, err
				}
				if text, ok := item.(string); ok {
					safe := text
					switch key {
					case "type":
						safe = ErrorType(status, text)
					case "message":
						safe = ErrorMessage(text)
					}
					item, itemChanged = safe, itemChanged || safe != text
				}
				if privateField(key) {
					item, itemChanged = redacted, true
				}
				safeKey := Text(key)
				changed = changed || itemChanged || safeKey != key
				result[safeKey] = item
			}
			end, err := decoder.Token()
			if err != nil || end != json.Delim('}') {
				return nil, changed, errInvalidJSON
			}
			return result, changed, nil
		case '[':
			result := make([]any, 0)
			changed := false
			for decoder.More() {
				item, itemChanged, err := readJSONValue(decoder, depth+1, status)
				if err != nil {
					return nil, changed, err
				}
				changed = changed || itemChanged
				result = append(result, item)
			}
			end, err := decoder.Token()
			if err != nil || end != json.Delim(']') {
				return nil, changed, errInvalidJSON
			}
			return result, changed, nil
		}
		return nil, false, errInvalidJSON
	default:
		return token, false, nil
	}
}

type parseError string

func (e parseError) Error() string { return string(e) }

const errTooDeep parseError = "error payload exceeds privacy depth limit"
const errInvalidJSON parseError = "invalid error JSON payload"

// SSE sanitizes only error events in a mixed stream. Successful content,
// including generated URLs and search results, remains byte-for-byte intact.
func SSE(input string) string {
	return sanitizeSSE(input, false, 0)
}

// ErrorSSE sanitizes an already identified error stream/event. Callers handling
// an HTTP non-2xx body or a protocol-confirmed error may use this variant when
// its payload does not itself contain a named error event.
func ErrorSSE(input string) string {
	return ErrorSSEWithStatus(input, 0)
}

// ErrorSSEWithStatus supplies the HTTP status of an identified error stream.
func ErrorSSEWithStatus(input string, status int) string {
	return sanitizeSSE(input, true, status)
}

func sanitizeSSE(input string, knownError bool, status int) string {
	if len(input) > maxInputBytes && knownError {
		return "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"upstream_error\",\"message\":\"Upstream error details redacted\"}}\n\n"
	}
	var output strings.Builder
	var event []string
	for _, line := range strings.SplitAfter(input, "\n") {
		event = append(event, line)
		if strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r") == "" && line != "" {
			_, _ = output.WriteString(sanitizeEvent(event, knownError, status))
			event = event[:0]
		}
	}
	if len(event) > 0 {
		_, _ = output.WriteString(sanitizeEvent(event, knownError, status))
	}
	return output.String()
}

func sanitizeEvent(lines []string, knownError bool, status int) string {
	var data []string
	for _, line := range lines {
		content := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if value, ok := strings.CutPrefix(content, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
		if value, ok := strings.CutPrefix(content, "event:"); ok {
			switch strings.TrimSpace(value) {
			case "error", "response.failed":
				knownError = true
			}
		}
	}
	if !knownError {
		payload := strings.Join(data, "\n")
		if len(data) == 0 {
			payload = strings.TrimSpace(strings.Join(lines, ""))
		}
		var envelope map[string]json.RawMessage
		if json.Unmarshal([]byte(payload), &envelope) == nil {
			var eventType, status string
			_ = json.Unmarshal(envelope["type"], &eventType)
			_ = json.Unmarshal(envelope["status"], &status)
			errorData := bytes.TrimSpace(envelope["error"])
			knownError = eventType == "error" || eventType == "response.failed" || status == "failed" || len(errorData) > 0 && !bytes.Equal(errorData, []byte("null"))
		}
		if !knownError {
			return strings.Join(lines, "")
		}
	}
	if len(data) == 0 {
		joined := strings.Join(lines, "")
		trimmed := strings.TrimSpace(joined)
		safe := string(JSONWithStatus([]byte(trimmed), status))
		if safe != trimmed {
			return strings.Replace(joined, trimmed, safe, 1)
		}
		return joined
	}
	originalData := strings.Join(data, "\n")
	if strings.TrimSpace(originalData) == "[DONE]" {
		var output strings.Builder
		for _, line := range lines {
			content := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if strings.HasPrefix(content, "data:") {
				_, _ = output.WriteString(line)
			} else {
				_, _ = output.WriteString(Text(line))
			}
		}
		return output.String()
	}
	if len(data) > 1 && len(data) <= maxStandaloneSSEDataFrames && !json.Valid([]byte(originalData)) && allSSEDataLinesStandaloneJSONOrDone(data) {
		var output strings.Builder
		dataIdx := 0
		for _, line := range lines {
			content := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if !strings.HasPrefix(content, "data:") {
				_, _ = output.WriteString(Text(line))
				continue
			}
			item := data[dataIdx]
			dataIdx++
			if strings.TrimSpace(item) == "[DONE]" {
				_, _ = output.WriteString(line)
				continue
			}
			safeItem := string(JSONWithStatus([]byte(item), status))
			if safeItem == item {
				_, _ = output.WriteString(line)
				continue
			}
			newline := strings.TrimPrefix(line, content)
			_, _ = output.WriteString("data: " + strings.ReplaceAll(safeItem, "\n", "\ndata: ") + newline)
		}
		return output.String()
	}
	safeData := string(JSONWithStatus([]byte(originalData), status))
	var output strings.Builder
	wroteData := false
	for _, line := range lines {
		content := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if strings.HasPrefix(content, "data:") && safeData != originalData {
			if !wroteData {
				newline := strings.TrimPrefix(line, content)
				if newline == "" && len(data) > 1 {
					newline = "\n"
				}
				// Malformed data can contain real newlines; each remains an SSE
				// data line rather than becoming an injected event/header.
				_, _ = output.WriteString("data: " + strings.ReplaceAll(safeData, "\n", "\ndata: ") + newline)
				wroteData = true
			}
			continue
		}
		if strings.HasPrefix(content, "data:") {
			_, _ = output.WriteString(line)
		} else {
			_, _ = output.WriteString(Text(line))
		}
	}
	return output.String()
}

const maxStandaloneSSEDataFrames = 256

func allSSEDataLinesStandaloneJSONOrDone(data []string) bool {
	if len(data) == 0 || len(data) > maxStandaloneSSEDataFrames {
		return false
	}
	for _, item := range data {
		trimmed := strings.TrimSpace(item)
		if trimmed == "[DONE]" {
			continue
		}
		if !json.Valid([]byte(item)) {
			return false
		}
		if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
			return false
		}
	}
	return true
}
