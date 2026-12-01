package repository

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyurl"
	"github.com/Wei-Shaw/sub2api/internal/pkg/proxyutil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

const (
	pricingClientTimeout    = 30 * time.Second
	maxPricingResponseBytes = 32 << 20 // 32 MiB upper cap for pricing catalog JSON
	maxPricingHashBytes     = 64 << 10 // 64 KiB upper cap for hash text files
)

var (
	_ service.PricingRemoteClient            = (*pricingRemoteClient)(nil)
	_ service.PricingConditionalRemoteClient = (*pricingRemoteClient)(nil)
	_ service.PricingRemoteClient            = (*pricingRemoteClientError)(nil)
	_ service.PricingConditionalRemoteClient = (*pricingRemoteClientError)(nil)
)

type pricingRemoteClient struct {
	httpClient   *http.Client
	usesProxy    bool
	allowPrivate bool
}

// pricingRemoteClientError 代理初始化失败时的错误占位客户端
// 所有请求直接返回初始化错误，禁止回退到直连
type pricingRemoteClientError struct {
	err error
}

func (c *pricingRemoteClientError) FetchPricingJSON(_ context.Context, _ string) ([]byte, error) {
	return nil, c.err
}

func (c *pricingRemoteClientError) FetchPricingJSONConditional(_ context.Context, _ string, _ string) (*service.PricingConditionalFetchResult, error) {
	return nil, c.err
}

func (c *pricingRemoteClientError) FetchHashText(_ context.Context, _ string) (string, error) {
	return "", c.err
}

// NewPricingRemoteClient 创建定价数据远程客户端（默认启用 urlvalidator 公网安全拨号与防降级跳转）。
// proxyURL 为空时直连，支持 http/https/socks5/socks5h 协议
// 代理配置失败时行为由 allowDirectOnProxyError 控制：
//   - false（默认）：返回错误占位客户端，禁止回退到直连
//   - true：回退到直连（仅限管理员显式开启，仍强制走安全拨号）
func NewPricingRemoteClient(proxyURL string, allowDirectOnProxyError bool) service.PricingRemoteClient {
	return NewPricingRemoteClientWithPolicy(proxyURL, allowDirectOnProxyError, urlvalidator.OutboundPolicy{})
}

// NewPricingRemoteClientWithPolicy 创建带显式出站安全策略的定价数据远程客户端。
// 直连时强制通过 urlvalidator.NewSafeDialContext 做拨号前 IP 校验（防 DNS Rebinding），
// 并在每一跳重定向时校验目标地址且禁止 HTTPS → HTTP 降级跳转。
func NewPricingRemoteClientWithPolicy(proxyURL string, allowDirectOnProxyError bool, policy urlvalidator.OutboundPolicy) service.PricingRemoteClient {
	return NewPricingRemoteClientWithOptions(proxyURL, allowDirectOnProxyError, policy, false, nil)
}

// NewPricingRemoteClientWithOptions 创建带出站策略和可选主机白名单的定价数据远程客户端。
// 显式配置的代理地址走独立拨号器（允许本机/内网代理），目标目录主机在发起请求与每次重定向时
// 仍受 urlvalidator 公网 IP 策略与 PricingHosts 白名单约束。
func NewPricingRemoteClientWithOptions(proxyURL string, allowDirectOnProxyError bool, policy urlvalidator.OutboundPolicy, allowlistEnabled bool, allowedHosts []string) service.PricingRemoteClient {
	transport := buildSafePricingTransport(policy)
	usesProxy := false

	if trimmedProxy := strings.TrimSpace(proxyURL); trimmedProxy != "" {
		_, parsed, err := proxyurl.Parse(trimmedProxy)
		if err == nil && parsed != nil {
			proxyTransport := buildProxyPricingTransport()
			err = proxyutil.ConfigureTransportProxy(proxyTransport, parsed)
			if err == nil {
				transport = proxyTransport
				usesProxy = true
			}
		}
		if err != nil {
			if !allowDirectOnProxyError {
				slog.Warn("proxy client init failed, all requests will fail", "service", "pricing", "error", err)
				return &pricingRemoteClientError{err: fmt.Errorf("proxy client init failed and direct fallback is disabled; set security.proxy_fallback.allow_direct_on_error=true to allow fallback: %w", err)}
			}
			// 回退直连时仍使用安全拨号传输层，绝不退化为裸 http.Client。
			transport = buildSafePricingTransport(policy)
		}
	}

	var hostsCopy []string
	if allowlistEnabled && len(allowedHosts) > 0 {
		hostsCopy = append([]string(nil), allowedHosts...)
	}

	return &pricingRemoteClient{
		httpClient: &http.Client{
			Transport:     servertiming.WrapRoundTripper(transport),
			Timeout:       pricingClientTimeout,
			CheckRedirect: pricingRedirectGuard(policy, allowlistEnabled, hostsCopy),
		},
		usesProxy:    usesProxy,
		allowPrivate: policy.AllowPrivate,
	}
}

func buildSafePricingTransport(policy urlvalidator.OutboundPolicy) *http.Transport {
	return &http.Transport{
		Proxy:                 nil, // 禁止隐式继承环境代理绕过 urlvalidator
		DialContext:           urlvalidator.NewSafeDialContext(policy),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
}

// buildProxyPricingTransport 用于连接管理员显式配置的 HTTP/SOCKS 代理地址本身
// （如本机 127.0.0.1:7890）；目标定价源的主机/IP 策略由 validateRequestTarget 与 CheckRedirect 强制执行。
func buildProxyPricingTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
}

func pricingRedirectGuard(policy urlvalidator.OutboundPolicy, allowlistEnabled bool, allowedHosts []string) func(req *http.Request, via []*http.Request) error {
	baseGuard := urlvalidator.NewRedirectGuard(policy)
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && via[0] != nil && via[0].URL != nil && req != nil && req.URL != nil {
			if strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return urlvalidator.ErrOutboundTargetNotAllowed
			}
		}
		if allowlistEnabled && req != nil && req.URL != nil {
			if _, err := urlvalidator.ValidateHTTPSURL(req.URL.String(), urlvalidator.ValidationOptions{
				AllowedHosts:     allowedHosts,
				RequireAllowlist: true,
				AllowPrivate:     policy.AllowPrivate,
			}); err != nil {
				return fmt.Errorf("%w: %v", urlvalidator.ErrOutboundTargetNotAllowed, err)
			}
		}
		return baseGuard(req, via)
	}
}

func (c *pricingRemoteClient) validateRequestTarget(ctx context.Context, req *http.Request) error {
	if c == nil || !c.usesProxy || c.allowPrivate || req == nil || req.URL == nil {
		return nil
	}
	return urlvalidator.ValidateOutboundHost(ctx, req.URL.Hostname(), false)
}

func (c *pricingRemoteClient) FetchPricingJSON(ctx context.Context, rawURL string) ([]byte, error) {
	res, err := c.FetchPricingJSONConditional(ctx, rawURL, "")
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

func (c *pricingRemoteClient) FetchPricingJSONConditional(ctx context.Context, rawURL string, ifNoneMatch string) (*service.PricingConditionalFetchResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	trimmedETag := strings.TrimSpace(ifNoneMatch)
	if trimmedETag != "" {
		req.Header.Set("If-None-Match", trimmedETag)
	}
	if err := c.validateRequestTarget(ctx, req); err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if trimmedETag == "" {
			return nil, fmt.Errorf("HTTP 304 without If-None-Match")
		}
		etag := strings.TrimSpace(resp.Header.Get("ETag"))
		if etag == "" {
			etag = trimmedETag
		}
		return &service.PricingConditionalFetchResult{
			NotModified: true,
			ETag:        etag,
		}, nil
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPricingResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxPricingResponseBytes {
		return nil, fmt.Errorf("pricing response exceeds %d bytes", maxPricingResponseBytes)
	}

	return &service.PricingConditionalFetchResult{
		Body: body,
		ETag: strings.TrimSpace(resp.Header.Get("ETag")),
	}, nil
}

func (c *pricingRemoteClient) FetchHashText(ctx context.Context, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	if err := c.validateRequestTarget(ctx, req); err != nil {
		return "", err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPricingHashBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(body)) > maxPricingHashBytes {
		return "", fmt.Errorf("pricing hash response exceeds %d bytes", maxPricingHashBytes)
	}

	// 哈希文件格式：hash  filename 或者纯 hash
	hash := strings.TrimSpace(string(body))
	parts := strings.Fields(hash)
	if len(parts) > 0 {
		return parts[0], nil
	}
	return hash, nil
}
