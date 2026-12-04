package middleware

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

// Scanner-only traps. Real panel, gateway, payment return, canvas, and assets are not in this list.
var honeypotPrefixes = []string{
	"/.aws",
	"/.bzr",
	"/.dockerenv",
	"/.ds_store",
	"/.env",
	"/.git",
	"/.hg",
	"/.ssh",
	"/.svn",
	"/_ignition",
	"/actuator",
	"/adminer",
	"/api/install",
	"/autodiscover",
	"/boaform",
	"/cgi-bin",
	"/cfide",
	"/dana-na",
	"/debug/pprof",
	"/debug/vars",
	"/druid",
	"/ecp",
	"/elmah.axd",
	"/exchange",
	"/goform",
	"/gponform",
	"/heapdump",
	"/hnap1",
	"/horizon",
	"/id_rsa",
	"/invoker",
	"/jenkins",
	"/jmx-console",
	"/jndi",
	"/jolokia",
	"/manager/html",
	"/manager/text",
	"/myadmin",
	"/owa",
	"/phpmyadmin",
	"/pma",
	"/rdweb",
	"/remote/login",
	"/server-info",
	"/server-status",
	"/solr",
	"/sslvpn",
	"/telescope",
	"/trace.axd",
	"/v2/api-docs",
	"/v3/api-docs",
	"/vendor/phpunit",
	"/web-console",
	"/web.config",
	"/wp-admin",
	"/wp-config.php",
	"/wp-content",
	"/wp-includes",
	"/wp-login.php",
	"/xmlrpc.php",
	"/swagger",
	"/swagger-ui",
	"/swagger-ui.html",
}

var honeypotExts = []string{".php", ".asp", ".aspx", ".jsp", ".cgi", ".axd", ".sql"}

// honeypotPrefixesByFirstKey 按首段主干（首个非位置 0 的 '.' 之前）索引蜜罐前缀，
// 使常规路径（/v1/*、/v1beta/*、/api/v1/* 等）在 O(1) 零分配内完成前缀判定。
var honeypotPrefixesByFirstKey = buildHoneypotPrefixIndex(honeypotPrefixes)

func buildHoneypotPrefixIndex(prefixes []string) map[string][]string {
	idx := make(map[string][]string, len(prefixes))
	for _, prefix := range prefixes {
		key := honeypotFirstSegmentKey(honeypotFirstSegment(prefix))
		idx[key] = append(idx[key], prefix)
	}
	return idx
}

func honeypotFirstSegment(p string) string {
	rest := p[1:]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		return rest[:slash]
	}
	return rest
}

func honeypotFirstSegmentKey(seg string) string {
	if len(seg) <= 1 {
		return seg
	}
	if dot := strings.IndexByte(seg[1:], '.'); dot >= 0 {
		return seg[:1+dot]
	}
	return seg
}

func matchHoneypotPrefix(p, prefix string) bool {
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	if len(p) == len(prefix) {
		return true
	}
	next := p[len(prefix)]
	return next == '/' || next == '.'
}

const (
	honeypotBanTTL       = 24 * time.Hour
	honeypotBanKeyPrefix = "kedaya:security:v1:ban:"
)

// honeypotExemptNets holds the operator's own edge CIDRs. A request that
// appears to come from one of these must not be banned, otherwise the gateway
// bans its own reverse proxy on the first scanner hit.
//
// The list is deliberately configuration, not source: this repository is
// public, so real addresses must never be compiled into it. Configure with
// security.honeypot_exempt_nets (or SECURITY_HONEYPOT_EXEMPT_NETS).
var honeypotExemptNets atomic.Pointer[[]netip.Prefix]

// SetHoneypotExemptNets replaces the exempt CIDR set. Accepts CIDRs and bare
// IPs; invalid entries are ignored so a typo cannot silently disable the ban
// path.
func SetHoneypotExemptNets(cidrs []string) {
	prefixes := make([]netip.Prefix, 0, len(cidrs))
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if strings.Contains(raw, "/") {
			if prefix, err := netip.ParsePrefix(raw); err == nil {
				prefixes = append(prefixes, prefix.Masked())
			}
			continue
		}
		if addr, err := netip.ParseAddr(raw); err == nil {
			addr = addr.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	honeypotExemptNets.Store(&prefixes)
}

func Honeypot(rdb *redis.Client, exemptNets ...string) gin.HandlerFunc {
	if len(exemptNets) > 0 {
		SetHoneypotExemptNets(exemptNets)
	}
	return func(c *gin.Context) {
		if c.Request == nil || c.Request.URL == nil {
			c.Next()
			return
		}
		class := honeypotClass(c)
		if class == "" {
			c.Next()
			return
		}
		MarkIngressRejected(c, IngressRejectHoneypot)
		// 封禁键必须使用与审计/会话绑定同一套加固后的客户端 IP 解析：
		// 只有可信代理转发的地址才采信转发头，直连对端伪造的 IP 不会进入封禁键。
		noteHoneypotBan(rdb, SecurityClientIP(c), class)
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatus(http.StatusNotFound)
	}
}

func honeypotClass(c *gin.Context) string {
	path, rawPath, rawQuery := honeypotRequestParts(c)
	if honeypotTraversal(path) || (rawPath != path && honeypotTraversal(rawPath)) || honeypotQuery(rawQuery) {
		return "scanner"
	}
	// SigV4 只在“本网关根本不存在的路径”上才算扫描（如把这里当 S3/aws 端点扫）。
	// 合法的 S3 预签名回链、任何正常 SigV4 调用方走真实 API 路径时，这里放行，
	// 由后续鉴权返回 401，不再直接 404 + 封 IP。honeypotPath 已覆盖 /.aws、/.env 等
	// 扫描器特征路径，所以拦得住的仍然是扫描器。
	norm := honeypotNorm(path)
	if honeypotPathNormalized(norm) {
		if honeypotSignature(c) {
			return "scanner"
		}
		if strings.HasSuffix(norm, ".php") {
			return "unknown_php"
		}
		return "trap"
	}
	return ""
}

func noteHoneypotBan(rdb *redis.Client, ip, class string) {
	if rdb == nil {
		return
	}
	key, value, ok := honeypotBanSpec(ip, class)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	// NX keeps a longer edge ban intact. ponytail: fixed 24h, edge escalates on its own hits.
	_ = rdb.SetNX(ctx, key, value, honeypotBanTTL).Err()
}

func honeypotBanSpec(ip, class string) (key, value string, ok bool) {
	switch class {
	case "trap", "unknown_php", "scanner":
	default:
		return "", "", false
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return "", "", false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || honeypotExempt(addr) {
		return "", "", false
	}
	return honeypotBanKeyPrefix + addr.String(), class, true
}

func honeypotExempt(addr netip.Addr) bool {
	prefixes := honeypotExemptNets.Load()
	if prefixes == nil {
		return false
	}
	for _, prefix := range *prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func honeypotRequestParts(c *gin.Context) (path, rawPath, rawQuery string) {
	path = c.Request.URL.Path
	rawQuery = c.Request.URL.RawQuery
	rawPath = c.Request.RequestURI
	if i := strings.IndexByte(rawPath, '?'); i >= 0 {
		rawPath = rawPath[:i]
	}
	if c.Request.URL.RawPath != "" {
		rawPath = c.Request.URL.RawPath
	}
	return path, rawPath, rawQuery
}

func honeypotTraversal(s string) bool {
	if s == "" {
		return false
	}
	if strings.Contains(s, "..") || strings.Contains(s, "\x00") {
		return true
	}
	if strings.IndexByte(s, '%') < 0 {
		return false
	}
	lower := strings.ToLower(s)
	return strings.Contains(lower, "%2e%2e") || strings.Contains(lower, "%00") || strings.Contains(lower, "%252e")
}

func honeypotQuery(raw string) bool {
	if raw == "" {
		return false
	}
	lower := strings.ToLower(raw)
	return strings.Contains(lower, "php://") ||
		strings.Contains(lower, "phar://") ||
		strings.Contains(lower, "expect://") ||
		strings.Contains(lower, "gopher://") ||
		strings.Contains(lower, "dict://") ||
		strings.Contains(lower, "xdebug_session") ||
		strings.Contains(lower, "auto_prepend_file") ||
		strings.Contains(lower, "allow_url_include") ||
		strings.Contains(lower, "auto_append_file")
	// 注意：x-amz-* 不再在这里判。真实路径上的 S3 预签名回链会带这些参数，
	// 误判就会封正常调用方的 IP。SigV4 的判定收在 honeypotSignature，只在
	// 与 honeypotPath 命中的扫描器路径一起出现时才升级为 scanner。
}

// honeypotSignature 报告请求是否自称 Cos/S3 端点（SigV4）：Authorization 头
// 是 aws4-hmac-sha256 / aws，或带了 X-Amz-Algorithm / X-Amz-Credential（头或 query）。
// 本网关是 API 入口，不是 S3 端点，所以这本身不是罪证，调用方要配合路径一起判。
func honeypotSignature(c *gin.Context) bool {
	if c == nil {
		return false
	}
	auth := strings.ToLower(strings.TrimSpace(c.GetHeader("Authorization")))
	if strings.HasPrefix(auth, "aws4-hmac-sha256") || strings.HasPrefix(auth, "aws ") {
		return true
	}
	if c.GetHeader("X-Amz-Algorithm") != "" || c.GetHeader("X-Amz-Credential") != "" {
		return true
	}
	if c.Request != nil && c.Request.URL != nil {
		raw := strings.ToLower(c.Request.URL.RawQuery)
		return strings.Contains(raw, "x-amz-algorithm") || strings.Contains(raw, "x-amz-credential")
	}
	return false
}

func honeypotPath(path string) bool {
	return honeypotPathNormalized(honeypotNorm(path))
}

func honeypotPathNormalized(p string) bool {
	if p == "" || p == "/" {
		return false
	}
	key := honeypotFirstSegmentKey(honeypotFirstSegment(p))
	for _, prefix := range honeypotPrefixesByFirstKey[key] {
		if matchHoneypotPrefix(p, prefix) {
			return true
		}
	}
	base := p
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		base = p[i+1:]
	}
	if strings.IndexByte(base, '.') >= 0 {
		for _, ext := range honeypotExts {
			if strings.HasSuffix(base, ext) {
				return true
			}
		}
	}
	return false
}

func isASCIIWhitespaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

func honeypotNorm(path string) string {
	// 绝大多数真实 API/前端请求已满足小写 ASCII、以 / 开头、无 //、无尾部 / 与空白，
	// 单趟扫描确认后直接原样返回，零分配。
	if len(path) >= 2 && path[0] == '/' && path[len(path)-1] != '/' && !isASCIIWhitespaceByte(path[len(path)-1]) {
		clean := true
		prevSlash := true
		for i := 1; i < len(path); i++ {
			b := path[i]
			if (b >= 'A' && b <= 'Z') || b >= 0x80 || (b == '/' && prevSlash) {
				clean = false
				break
			}
			prevSlash = b == '/'
		}
		if clean {
			return path
		}
	}
	p := strings.ToLower(strings.TrimSpace(path))
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	return strings.TrimRight(p, "/")
}
