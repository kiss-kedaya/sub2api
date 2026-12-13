package outbound

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

// 对象存储（备份 / 图床）的出站客户端注入。
type objectStoreHTTPClientContextKey struct{}

// WithObjectStoreHTTPClient 把这次对象存储操作要用的 HTTP 客户端放进 context。
// client 为 nil 时等价于不注入。
func WithObjectStoreHTTPClient(ctx context.Context, client *http.Client) context.Context {
	if client == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, objectStoreHTTPClientContextKey{}, client)
}

// ObjectStoreHTTPClientFromContext 取出注入的 HTTP 客户端；未注入返回 nil。
// 只供 repository 层的 S3 客户端构造使用。
func ObjectStoreHTTPClientFromContext(ctx context.Context) *http.Client {
	if ctx == nil {
		return nil
	}
	client, _ := ctx.Value(objectStoreHTTPClientContextKey{}).(*http.Client)
	return client
}

// S3EndpointOrigin normalizes an S3 endpoint URL into its canonical origin for
// credential-origin binding checks.
func S3EndpointOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return strings.ToLower(trimmed)
	}
	if origin := urlvalidator.CanonicalOrigin(parsed); origin != "" {
		return origin
	}
	return strings.ToLower(trimmed)
}

// NewObjectStoreSafeHTTPClient builds a streaming-safe SSRF-hardened HTTP client
// for S3/R2 uploads and downloads (no short client timeout, redirects validated).
func NewObjectStoreSafeHTTPClient() *http.Client {
	policy := urlvalidator.OutboundPolicy{
		AllowInsecureHTTP: true,
		AllowPrivate:      AllowPrivateForTestFlag.Load(),
	}
	client := urlvalidator.NewSafeHTTPClient(policy, urlvalidator.HTTPClientOptions{
		// Do not set a short client-level Timeout here: backup uploads/downloads
		// can stream gigabytes and are bounded by the caller's request context.
		Timeout:             0,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 8,
	})
	baseCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req == nil || req.URL == nil {
			return urlvalidator.ErrOutboundTargetNotAllowed
		}
		scheme := strings.ToLower(req.URL.Scheme)
		if scheme != "http" && scheme != "https" {
			return urlvalidator.ErrOutboundTargetNotAllowed
		}
		if baseCheckRedirect != nil {
			return baseCheckRedirect(req, via)
		}
		return nil
	}
	return client
}
