package responseheaders

import (
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
)

// defaultAllowed 定义允许透传的响应头白名单
// 注意：以下头部由 Go HTTP 包自动处理，不应手动设置：
//   - content-length: 由 ResponseWriter 根据实际写入数据自动设置
//   - transfer-encoding: 由 HTTP 库根据需要自动添加/移除
//   - connection: 由 HTTP 库管理连接复用
var defaultAllowed = map[string]struct{}{
	"content-type":                                {},
	"content-encoding":                            {},
	"content-language":                            {},
	"cache-control":                               {},
	"etag":                                        {},
	"last-modified":                               {},
	"expires":                                     {},
	"vary":                                        {},
	"date":                                        {},
	"x-request-id":                                {},
	"request-id":                                  {},
	"x-ratelimit-limit-requests":                  {},
	"x-ratelimit-limit-tokens":                    {},
	"x-ratelimit-remaining-requests":              {},
	"x-ratelimit-remaining-tokens":                {},
	"x-ratelimit-reset-requests":                  {},
	"x-ratelimit-reset-tokens":                    {},
	"anthropic-ratelimit-requests-limit":          {},
	"anthropic-ratelimit-requests-remaining":      {},
	"anthropic-ratelimit-requests-reset":          {},
	"anthropic-ratelimit-tokens-limit":            {},
	"anthropic-ratelimit-tokens-remaining":        {},
	"anthropic-ratelimit-tokens-reset":            {},
	"anthropic-ratelimit-input-tokens-limit":      {},
	"anthropic-ratelimit-input-tokens-remaining":  {},
	"anthropic-ratelimit-input-tokens-reset":      {},
	"anthropic-ratelimit-output-tokens-limit":     {},
	"anthropic-ratelimit-output-tokens-remaining": {},
	"anthropic-ratelimit-output-tokens-reset":     {},
	"retry-after":                                 {},
	// Codex uses this response header to avoid estimating reasoning tokens a
	// second time when upstream usage already includes them.
	"x-reasoning-included": {},
	// Codex uses x-models-etag for catalog hot-refresh and openai-model to
	// observe the resolved upstream model slug.
	"x-models-etag": {},
	"openai-model":  {},
	// Kimi/Moonshot reports prompt-cache writes per TTL bucket in these
	// response headers. Clients use them to verify cache warm-up.
	"msh-usage-cache-write-tokens-5m": {},
	"msh-usage-cache-write-tokens-1h": {},
	"msh-context-cache-token-saved":   {},
}

// hopByHopHeaders 是跳过的 hop-by-hop 头部，这些头部由 HTTP 库自动处理
var hopByHopHeaders = map[string]struct{}{
	"content-length":    {},
	"transfer-encoding": {},
	"connection":        {},
}

// These headers can expose upstream routing or credentials. Operators cannot
// opt them back in with AdditionalAllowed.
func privateHeader(name string) bool {
	switch name {
	case "location", "content-location", "www-authenticate", "proxy-authenticate",
		"authentication-info", "proxy-authentication-info", "authorization",
		"proxy-authorization", "cookie", "set-cookie", "set-cookie2", "key", "token":
		return true
	}
	return strings.Contains(name, "api-key") || strings.Contains(name, "apikey") ||
		strings.Contains(name, "authorization") || strings.Contains(name, "cookie") ||
		strings.Contains(name, "secret") || strings.Contains(name, "credential") ||
		strings.HasSuffix(name, "-key") || strings.HasSuffix(name, "-token")
}

type CompiledHeaderFilter struct {
	allowed     map[string]struct{}
	forceRemove map[string]struct{}
}

var defaultCompiledHeaderFilter = CompileHeaderFilter(config.ResponseHeaderConfig{})

func CompileHeaderFilter(cfg config.ResponseHeaderConfig) *CompiledHeaderFilter {
	allowed := make(map[string]struct{}, len(defaultAllowed)+len(cfg.AdditionalAllowed))
	for key := range defaultAllowed {
		allowed[key] = struct{}{}
	}
	// 关闭时只使用默认白名单，additional/force_remove 不生效
	if cfg.Enabled {
		for _, key := range cfg.AdditionalAllowed {
			normalized := strings.ToLower(strings.TrimSpace(key))
			if normalized == "" {
				continue
			}
			allowed[normalized] = struct{}{}
		}
	}

	forceRemove := map[string]struct{}{}
	if cfg.Enabled {
		forceRemove = make(map[string]struct{}, len(cfg.ForceRemove))
		for _, key := range cfg.ForceRemove {
			normalized := strings.ToLower(strings.TrimSpace(key))
			if normalized == "" {
				continue
			}
			forceRemove[normalized] = struct{}{}
		}
	}

	return &CompiledHeaderFilter{
		allowed:     allowed,
		forceRemove: forceRemove,
	}
}

func FilterHeaders(src http.Header, filter *CompiledHeaderFilter) http.Header {
	if filter == nil {
		filter = defaultCompiledHeaderFilter
	}

	filtered := make(http.Header, len(src))
	for key, values := range src {
		lower := strings.ToLower(key)
		if privateHeader(lower) {
			continue
		}
		if _, blocked := filter.forceRemove[lower]; blocked {
			continue
		}
		if _, ok := filter.allowed[lower]; !ok {
			continue
		}
		// 跳过 hop-by-hop 头部，这些由 HTTP 库自动处理
		if _, isHopByHop := hopByHopHeaders[lower]; isHopByHop {
			continue
		}
		for _, value := range values {
			// A header whose value needs redaction is optional metadata, not a
			// safe channel for a partially rewritten upstream diagnostic.
			if clientprivacy.Text(value) != value {
				continue
			}
			filtered.Add(key, value)
		}
	}
	return filtered
}

// IsForceRemoved reports whether the operator explicitly blocked this header
// via security.response_headers.force_remove.
func (f *CompiledHeaderFilter) IsForceRemoved(name string) bool {
	if f == nil {
		return false
	}
	_, blocked := f.forceRemove[strings.ToLower(strings.TrimSpace(name))]
	return blocked
}

func WritePreparedHeaders(dst http.Header, filtered http.Header) {
	for key, values := range filtered {
		if strings.EqualFold(key, "x-request-id") || strings.EqualFold(key, "request-id") {
			// Replace default correlation headers cleanly and collapse
			// duplicate upstream values (including comma-joined single-header
			// duplicates) so clients receive strictly one value.
			set := false
			for _, value := range values {
				for _, part := range strings.Split(value, ",") {
					if v := strings.TrimSpace(part); v != "" {
						dst.Set(key, v)
						set = true
						break
					}
				}
				if set {
					break
				}
			}
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func WriteFilteredHeaders(dst http.Header, src http.Header, filter *CompiledHeaderFilter) {
	WritePreparedHeaders(dst, FilterHeaders(src, filter))
}
