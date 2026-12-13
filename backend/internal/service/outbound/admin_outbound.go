package outbound

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

// ErrAdminOutboundTargetRejected 管理面出站入口的公共错误文案：固定一句话，不区分 DNS 失败 /
// 解析到私网 / 字面量私网，避免把校验器变成内网存在性预言机。
var ErrAdminOutboundTargetRejected = errors.New("目标地址不被允许：仅允许公网可达地址")

// AllowPrivateForTestFlag 只由单元测试打开：让管理面出站校验放行 127.0.0.1 上的
// httptest 服务。生产恒为 false。
var AllowPrivateForTestFlag atomic.Bool

// SetAllowPrivateForTest 仅供单元测试放行本地 httptest 服务，返回还原函数。
func SetAllowPrivateForTest(allow bool) func() {
	previous := AllowPrivateForTestFlag.Swap(allow)
	return func() { AllowPrivateForTestFlag.Store(previous) }
}

// AllowPrivateForTest reports whether tests temporarily allowed private outbound targets.
func AllowPrivateForTest() bool {
	return AllowPrivateForTestFlag.Load()
}

// ValidateTarget 校验管理员填写的出站 URL（字面量 + 解析）。
// 仅允许公网；返回规范化后的 URL。失败返回固定文案错误。
func ValidateTarget(ctx context.Context, raw string) (string, error) {
	normalized, err := urlvalidator.ValidateOutboundURL(ctx, raw, urlvalidator.OutboundPolicy{
		// 与生产 ALLOW_INSECURE_HTTP=true 的现状一致：只拦内网，不额外收紧 scheme。
		AllowInsecureHTTP: true,
		AllowPrivate:      AllowPrivateForTestFlag.Load(),
	})
	if err != nil {
		return "", ErrAdminOutboundTargetRejected
	}
	return normalized, nil
}

// ValidateHTTPSTarget 校验携带凭据的出站 URL：除禁止内网外强制要求 HTTPS，
// 防止 API Key 等凭据经明文 HTTP 发出（CWE-319）。
func ValidateHTTPSTarget(ctx context.Context, raw string) (string, error) {
	normalized, err := urlvalidator.ValidateOutboundURL(ctx, raw, urlvalidator.OutboundPolicy{
		AllowInsecureHTTP: false,
		AllowPrivate:      AllowPrivateForTestFlag.Load(),
	})
	if err != nil {
		return "", ErrAdminOutboundTargetRejected
	}
	return normalized, nil
}

// NewHTTPClient 构造管理面出站校验用的安全客户端：
// 连接前按解析后的 IP 校验、重定向每一跳都校验。
func NewHTTPClient() *http.Client {
	return urlvalidator.NewSafeHTTPClient(urlvalidator.OutboundPolicy{
		AllowInsecureHTTP: true,
		AllowPrivate:      AllowPrivateForTestFlag.Load(),
	}, urlvalidator.HTTPClientOptions{
		Timeout: 15 * time.Second,
	})
}

type adminOutboundHTTPClientContextKey struct{}

// WithHTTPClient 注入本次请求使用的安全出站客户端。
func WithHTTPClient(ctx context.Context, client *http.Client) context.Context {
	if client == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, adminOutboundHTTPClientContextKey{}, client)
}

// HTTPClientFromContext 取出注入的安全客户端；未注入返回 nil。
func HTTPClientFromContext(ctx context.Context) *http.Client {
	if ctx == nil {
		return nil
	}
	client, _ := ctx.Value(adminOutboundHTTPClientContextKey{}).(*http.Client)
	return client
}
