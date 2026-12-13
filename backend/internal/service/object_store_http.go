package service

import (
	"context"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service/outbound"
)

// WithObjectStoreHTTPClient 把这次对象存储操作要用的 HTTP 客户端放进 context。
// client 为 nil 时等价于不注入。
func WithObjectStoreHTTPClient(ctx context.Context, client *http.Client) context.Context {
	return outbound.WithObjectStoreHTTPClient(ctx, client)
}

// ObjectStoreHTTPClientFromContext 取出注入的 HTTP 客户端；未注入返回 nil。
// 只供 repository 层的 S3 客户端构造使用。
func ObjectStoreHTTPClientFromContext(ctx context.Context) *http.Client {
	return outbound.ObjectStoreHTTPClientFromContext(ctx)
}

func s3EndpointOrigin(raw string) string {
	return outbound.S3EndpointOrigin(raw)
}

func newObjectStoreSafeHTTPClient() *http.Client {
	return outbound.NewObjectStoreSafeHTTPClient()
}
