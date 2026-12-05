package repository

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

// httpClientSink 用于防止编译器优化掉基准测试中的赋值操作
// 这是 Go 基准测试的常见模式，确保测试结果准确
var httpClientSink *http.Client

// BenchmarkHTTPUpstreamProxyClient 对比重复创建与复用代理客户端的开销
//
// 测试目的：
// - 验证连接池复用相比每次新建的性能提升
// - 量化内存分配差异
//
// 预期结果：
// - "复用" 子测试应显著快于 "新建"
// - "复用" 子测试应零内存分配
func BenchmarkHTTPUpstreamProxyClient(b *testing.B) {
	// 创建测试配置
	cfg := &config.Config{
		Gateway: config.GatewayConfig{ResponseHeaderTimeout: 300},
	}
	upstream := NewHTTPUpstream(cfg)
	svc, ok := upstream.(*httpUpstreamService)
	if !ok {
		b.Fatalf("类型断言失败，无法获取 httpUpstreamService")
	}

	proxyURL := "http://127.0.0.1:8080"
	b.ReportAllocs() // 报告内存分配统计

	// 子测试：每次新建客户端
	// 模拟未优化前的行为，每次请求都创建新的 http.Client
	b.Run("新建", func(b *testing.B) {
		parsedProxy, err := url.Parse(proxyURL)
		if err != nil {
			b.Fatalf("解析代理地址失败: %v", err)
		}
		settings := defaultPoolSettings(cfg)
		for i := 0; i < b.N; i++ {
			// 每次迭代都创建新客户端，包含 Transport 分配
			transport, err := buildUpstreamTransport(settings, parsedProxy, upstreamProtocolModeDefault)
			if err != nil {
				b.Fatalf("创建 Transport 失败: %v", err)
			}
			httpClientSink = &http.Client{
				Transport: transport,
			}
		}
	})

	// 子测试：复用已缓存的客户端
	// 模拟优化后的行为，从缓存获取客户端
	b.Run("复用", func(b *testing.B) {
		// 预热：确保客户端已缓存
		entry, err := svc.getOrCreateClient(proxyURL, 1, 1)
		if err != nil {
			b.Fatalf("getOrCreateClient: %v", err)
		}
		client := entry.client
		b.ResetTimer() // 重置计时器，排除预热时间
		for i := 0; i < b.N; i++ {
			// 直接使用缓存的客户端，无内存分配
			httpClientSink = client
		}
	})
}

// BenchmarkHTTPUpstreamCacheMissEviction 验证缓存满容时淘汰为 O(1)，
// N=50 与 N=5000 的单次淘汰耗时保持同一量级，不再线性退化。
func BenchmarkHTTPUpstreamCacheMissEviction(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{name: "N50", size: 50},
		{name: "N5000", size: 5000},
	} {
		b.Run(tc.name, func(b *testing.B) {
			cfg := &config.Config{
				Gateway: config.GatewayConfig{
					ConnectionPoolIsolation: config.ConnectionPoolIsolationAccount,
					MaxUpstreamClients:      tc.size,
					ClientIdleTTLSeconds:    900,
				},
			}
			svc, ok := NewHTTPUpstream(cfg).(*httpUpstreamService)
			if !ok {
				b.Fatalf("expected *httpUpstreamService")
			}
			for i := 0; i < tc.size; i++ {
				entry, err := svc.acquireClient("", int64(i+1), 1)
				if err != nil {
					b.Fatalf("prefill acquireClient: %v", err)
				}
				releaseUpstreamClientEntry(entry)
			}

			b.ReportAllocs()
			b.ResetTimer()
			nextID := int64(tc.size + 1)
			for i := 0; i < b.N; i++ {
				entry, err := svc.acquireClient("", nextID, 1)
				if err != nil {
					b.Fatalf("acquireClient: %v", err)
				}
				httpClientSink = entry.client
				releaseUpstreamClientEntry(entry)
				nextID++
			}
		})
	}
}

// BenchmarkHTTPUpstreamValidateRequestHostCached 验证公网校验热路径命中短 TTL DNS 缓存时
// 零网络解析且极低开销。
func BenchmarkHTTPUpstreamValidateRequestHostCached(b *testing.B) {
	restore := urlvalidator.SetResolveOutboundHostForTest(func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	defer restore()

	svc, ok := NewHTTPUpstream(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				AllowPrivateHosts: false,
			},
		},
	}).(*httpUpstreamService)
	if !ok {
		b.Fatalf("expected *httpUpstreamService")
	}

	req, err := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/responses", nil)
	if err != nil {
		b.Fatalf("NewRequest: %v", err)
	}
	if err := svc.validateRequestHost(req); err != nil {
		b.Fatalf("warmup validateRequestHost: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := svc.validateRequestHost(req); err != nil {
				b.Fatalf("validateRequestHost: %v", err)
			}
		}
	})
}
