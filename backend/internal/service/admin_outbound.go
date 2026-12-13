package service

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service/outbound"
)

// ErrAdminOutboundTargetRejected re-exports the shared admin outbound error sentinel.
var ErrAdminOutboundTargetRejected = outbound.ErrAdminOutboundTargetRejected

// adminOutboundAllowPrivateForTest shares the atomic test flag with internal/service/outbound.
var adminOutboundAllowPrivateForTest = &outbound.AllowPrivateForTestFlag

// SetAdminOutboundAllowPrivateForTest 仅供单元测试放行本地 httptest 服务，
// 返回还原函数。
func SetAdminOutboundAllowPrivateForTest(allow bool) func() {
	return outbound.SetAllowPrivateForTest(allow)
}

func validateAdminOutboundTarget(ctx context.Context, raw string) (string, error) {
	return outbound.ValidateTarget(ctx, raw)
}

func validateAdminHTTPSOutboundTarget(ctx context.Context, raw string) (string, error) {
	return outbound.ValidateHTTPSTarget(ctx, raw)
}

func newAdminOutboundHTTPClient() *http.Client {
	return outbound.NewHTTPClient()
}

// WithAdminOutboundHTTPClient 注入本次请求使用的安全出站客户端。
func WithAdminOutboundHTTPClient(ctx context.Context, client *http.Client) context.Context {
	return outbound.WithHTTPClient(ctx, client)
}

func adminOutboundHTTPClientFromContext(ctx context.Context) *http.Client {
	return outbound.HTTPClientFromContext(ctx)
}
