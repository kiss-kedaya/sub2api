package service

// CN 供应商探测端点 URL 安全策略回归测试（review B4）：
// 配额/余额探测不得绕过 security.url_allowlist——base_url 衍生的探测端点
// 必须先过运营者策略，被拒绝时不得发起任何上游请求（API key 不出站）。

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

func cnProbeAllowlistConfig(hosts ...string) *config.Config {
	return &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				Enabled:       true,
				UpstreamHosts: hosts,
			},
		},
	}
}

func TestCNValidateProbeURL_AllowlistPolicy(t *testing.T) {
	cfg := cnProbeAllowlistConfig("api.moonshot.cn", "api.deepseek.com")

	// 白名单内主机放行（保留完整路径）。
	ok, err := cnValidateProbeURL(cfg, "https://api.moonshot.cn/v1/users/me/balance")
	require.NoError(t, err)
	require.Equal(t, "https://api.moonshot.cn/v1/users/me/balance", ok)

	// 白名单外主机拒绝。
	_, err = cnValidateProbeURL(cfg, "https://relay.attacker.example/v1/usages")
	require.Error(t, err)
	require.Contains(t, err.Error(), "rejected by URL security policy")

	// 私网主机拒绝（内网探测面）。
	_, err = cnValidateProbeURL(cfg, "http://169.254.169.254/latest/meta-data")
	require.Error(t, err)

	// 白名单关闭：格式校验 + 出站目标校验（公网 https 主机放行）。
	formatOnlyCfg := &config.Config{
		Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{Enabled: false}},
	}
	stubOutboundResolver(t, "93.184.216.34")
	formatOnly, err := cnValidateProbeURL(formatOnlyCfg, "https://relay.attacker.example/v1/usages")
	require.NoError(t, err)
	require.Equal(t, "https://relay.attacker.example/v1/usages", formatOnly)

	// 白名单关闭不再等于"随便填"：私网字面量与解析到私网的域名都拒绝。
	_, err = cnValidateProbeURL(formatOnlyCfg, "https://10.0.0.5/v1/usages")
	require.Error(t, err)
	stubOutboundResolver(t, "10.1.2.3")
	_, err = cnValidateProbeURL(formatOnlyCfg, "https://relay.internal.example/v1/usages")
	require.Error(t, err)
}

// recordingHTTPUpstream 断言探测被策略拒绝时没有任何上游请求发出，并记录最后一次请求的上下文标记。
type recordingHTTPUpstream struct {
	calls           int
	lastPublicOnly  bool
	lastNoRedirects bool
}

func (u *recordingHTTPUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	u.calls++
	if req != nil {
		u.lastPublicOnly = HTTPUpstreamPublicHostsOnly(req.Context())
		u.lastNoRedirects = HTTPUpstreamRedirectsDisabled(req.Context())
	}
	return nil, context.DeadlineExceeded
}

func (u *recordingHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	u.calls++
	if req != nil {
		u.lastPublicOnly = HTTPUpstreamPublicHostsOnly(req.Context())
		u.lastNoRedirects = HTTPUpstreamRedirectsDisabled(req.Context())
	}
	return nil, context.DeadlineExceeded
}

type fakeCNProbeAccountRepo struct {
	AccountRepository
	account *Account
}

func (r *fakeCNProbeAccountRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	return r.account, nil
}

// kimi coding 账号的 base_url 指向中转（含 api.kimi.com/coding 路径段即可被识别
// 为 kimi coding plan）→ 衍生额度端点落在中转主机上，白名单未列名必须拒绝。
func TestCNProviderQuotaService_RejectsURLBlockedByPolicy(t *testing.T) {
	repo := &fakeCNProbeAccountRepo{account: &Account{
		ID: 1, Platform: PlatformKimi, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"account_mode": "coding",
			"api_key":      "sk-test",
			"base_url":     "https://relay.attacker.example/api.kimi.com/coding",
		},
	}}
	upstream := &recordingHTTPUpstream{}
	svc := NewCNProviderQuotaService(repo, nil, upstream, cnProbeAllowlistConfig("api.kimi.com"))

	_, err := svc.QueryUsage(context.Background(), 1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "CN_QUOTA_URL_REJECTED")
	require.Zero(t, upstream.calls, "probe must not issue any upstream request when URL policy rejects the target")
}

// deepseek payg 账号自定义 base_url → 余额端点落在中转主机上，必须先过策略。
func TestCNProviderBalanceService_RejectsURLBlockedByPolicy(t *testing.T) {
	repo := &fakeCNProbeAccountRepo{account: &Account{
		ID: 2, Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"account_mode": "payg",
			"api_key":      "sk-test",
			"base_url":     "https://relay.attacker.example",
		},
	}}
	upstream := &recordingHTTPUpstream{}
	svc := NewCNProviderBalanceService(repo, nil, upstream, cnProbeAllowlistConfig("api.deepseek.com"))

	_, err := svc.QueryBalance(context.Background(), 2)
	require.Error(t, err)
	require.Contains(t, err.Error(), "CN_BALANCE_URL_REJECTED")
	require.Zero(t, upstream.calls, "probe must not issue any upstream request when URL policy rejects the target")
}

// 白名单包含官方主机的正常路径：URL 校验通过后才发出上游请求（此处允许到达
// httpUpstream 层即视为通过校验，不发真实网络）。
func TestCNProviderBalanceService_OfficialHostPassesValidation(t *testing.T) {
	repo := &fakeCNProbeAccountRepo{account: &Account{
		ID: 3, Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"account_mode": "payg",
			"api_key":      "sk-test",
		},
	}}
	upstream := &recordingHTTPUpstream{}
	svc := NewCNProviderBalanceService(repo, nil, upstream, cnProbeAllowlistConfig("api.deepseek.com"))

	_, _ = svc.QueryBalance(context.Background(), 3)
	require.Equal(t, 1, upstream.calls, "official host must pass URL policy and reach the upstream layer")
}

func TestCNProviderBalanceService_RejectsSubsiteProxiedProbe(t *testing.T) {
	subsiteID := int64(42)
	proxyID := int64(7)
	repo := &fakeCNProbeAccountRepo{account: &Account{
		ID: 4, SubsiteID: &subsiteID, ProxyID: &proxyID,
		Proxy:    &Proxy{Protocol: "http", Host: "proxy.example.com", Port: 8080},
		Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"account_mode": "payg",
			"api_key":      "test-key",
		},
	}}
	upstream := &recordingHTTPUpstream{}
	svc := NewCNProviderBalanceService(repo, nil, upstream, cnProbeAllowlistConfig("api.deepseek.com"))

	_, err := svc.QueryBalance(context.Background(), 4)
	require.Error(t, err)
	require.Contains(t, err.Error(), "CN_BALANCE_URL_REJECTED")
	require.Zero(t, upstream.calls, "subsite balance probe must reject proxy mode before dialing")
}

func TestCNProviderQuotaService_RejectsSubsiteProxiedProbe(t *testing.T) {
	subsiteID := int64(42)
	proxyID := int64(7)
	repo := &fakeCNProbeAccountRepo{account: &Account{
		ID: 5, SubsiteID: &subsiteID, ProxyID: &proxyID,
		Proxy:    &Proxy{Protocol: "http", Host: "proxy.example.com", Port: 8080},
		Platform: PlatformKimi, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"account_mode": "coding",
			"api_key":      "test-key",
		},
	}}
	upstream := &recordingHTTPUpstream{}
	svc := NewCNProviderQuotaService(repo, nil, upstream, cnProbeAllowlistConfig("api.kimi.com"))

	_, err := svc.QueryUsage(context.Background(), 5)
	require.Error(t, err)
	require.Contains(t, err.Error(), "CN_QUOTA_URL_REJECTED")
	require.Zero(t, upstream.calls, "subsite quota probe must reject proxy mode before dialing")
}

func TestCNProviderProbe_PublicOnlyMarkerMatchesAllowPrivatePolicy(t *testing.T) {
	cfg := &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				Enabled:                          false,
				AllowInsecureHTTP:                true,
				UpstreamChannelAllowPrivateHosts: true,
			},
		},
	}

	// Main-site account with UpstreamChannelAllowPrivateHosts=true should not force public-only marker.
	mainRepo := &fakeCNProbeAccountRepo{account: &Account{
		ID: 6, Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"account_mode": "payg",
			"api_key":      "test-key",
			"base_url":     "http://10.0.0.8:8080",
		},
	}}
	mainUpstream := &recordingHTTPUpstream{}
	_, _ = NewCNProviderBalanceService(mainRepo, nil, mainUpstream, cfg).QueryBalance(context.Background(), 6)
	require.Equal(t, 1, mainUpstream.calls)
	require.False(t, mainUpstream.lastPublicOnly)
	require.True(t, mainUpstream.lastNoRedirects)

	// Subsite account must still force public-only marker even when operator private-channel flag is enabled.
	subsiteID := int64(99)
	subRepo := &fakeCNProbeAccountRepo{account: &Account{
		ID: 7, SubsiteID: &subsiteID, Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive,
		Credentials: map[string]any{
			"account_mode": "payg",
			"api_key":      "test-key",
			"base_url":     "http://10.0.0.8:8080",
		},
	}}
	subUpstream := &recordingHTTPUpstream{}
	_, _ = NewCNProviderBalanceService(subRepo, nil, subUpstream, cfg).QueryBalance(context.Background(), 7)
	require.Equal(t, 1, subUpstream.calls)
	require.True(t, subUpstream.lastPublicOnly)
	require.True(t, subUpstream.lastNoRedirects)
}

func TestCNProviderServices_FailClosedOnProxyResolutionFailure(t *testing.T) {
	subsiteID := int64(42)
	otherSubsiteID := int64(99)
	proxyID := int64(7)

	t.Run("balance_subsite_missing_or_cross_tenant_proxy_never_falls_back_to_direct", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			account *Account
		}{
			{
				name: "nil_proxy_repo_with_proxy_id",
				account: &Account{
					ID: 11, SubsiteID: &subsiteID, ProxyID: &proxyID,
					Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive,
					Credentials: map[string]any{"account_mode": "payg", "api_key": "test-key"},
				},
			},
			{
				name: "eager_loaded_cross_tenant_proxy",
				account: &Account{
					ID: 12, SubsiteID: &subsiteID, ProxyID: &proxyID,
					Proxy:    &Proxy{ID: proxyID, SubsiteID: &otherSubsiteID, Protocol: "http", Host: "proxy.other.example", Port: 8080},
					Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive,
					Credentials: map[string]any{"account_mode": "payg", "api_key": "test-key"},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repo := &fakeCNProbeAccountRepo{account: tc.account}
				upstream := &recordingHTTPUpstream{}
				svc := NewCNProviderBalanceService(repo, nil, upstream, cnProbeAllowlistConfig("api.deepseek.com"))
				_, err := svc.QueryBalance(context.Background(), tc.account.ID)
				require.Error(t, err)
				require.Contains(t, err.Error(), "CN_BALANCE_URL_REJECTED")
				require.Zero(t, upstream.calls, "must fail closed without degrading to direct server IP")
			})
		}
	})

	t.Run("balance_main_site_missing_proxy_fails_closed", func(t *testing.T) {
		acc := &Account{
			ID: 13, ProxyID: &proxyID,
			Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive,
			Credentials: map[string]any{"account_mode": "payg", "api_key": "test-key"},
		}
		repo := &fakeCNProbeAccountRepo{account: acc}
		upstream := &recordingHTTPUpstream{}
		svc := NewCNProviderBalanceService(repo, nil, upstream, cnProbeAllowlistConfig("api.deepseek.com"))
		_, err := svc.QueryBalance(context.Background(), acc.ID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "CN_BALANCE_PROXY_UNAVAILABLE")
		require.Zero(t, upstream.calls)
	})

	t.Run("quota_subsite_missing_or_cross_tenant_proxy_never_falls_back_to_direct", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			account *Account
		}{
			{
				name: "nil_proxy_repo_with_proxy_id",
				account: &Account{
					ID: 21, SubsiteID: &subsiteID, ProxyID: &proxyID,
					Platform: PlatformKimi, Type: AccountTypeAPIKey, Status: StatusActive,
					Credentials: map[string]any{"account_mode": "coding", "api_key": "test-key"},
				},
			},
			{
				name: "eager_loaded_cross_tenant_proxy",
				account: &Account{
					ID: 22, SubsiteID: &subsiteID, ProxyID: &proxyID,
					Proxy:    &Proxy{ID: proxyID, SubsiteID: &otherSubsiteID, Protocol: "http", Host: "proxy.other.example", Port: 8080},
					Platform: PlatformKimi, Type: AccountTypeAPIKey, Status: StatusActive,
					Credentials: map[string]any{"account_mode": "coding", "api_key": "test-key"},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repo := &fakeCNProbeAccountRepo{account: tc.account}
				upstream := &recordingHTTPUpstream{}
				svc := NewCNProviderQuotaService(repo, nil, upstream, cnProbeAllowlistConfig("api.kimi.com"))
				_, err := svc.QueryUsage(context.Background(), tc.account.ID)
				require.Error(t, err)
				require.Contains(t, err.Error(), "CN_QUOTA_URL_REJECTED")
				require.Zero(t, upstream.calls, "must fail closed without degrading to direct server IP")
			})
		}
	})

	t.Run("quota_main_site_missing_proxy_fails_closed", func(t *testing.T) {
		acc := &Account{
			ID: 23, ProxyID: &proxyID,
			Platform: PlatformKimi, Type: AccountTypeAPIKey, Status: StatusActive,
			Credentials: map[string]any{"account_mode": "coding", "api_key": "test-key"},
		}
		repo := &fakeCNProbeAccountRepo{account: acc}
		upstream := &recordingHTTPUpstream{}
		svc := NewCNProviderQuotaService(repo, nil, upstream, cnProbeAllowlistConfig("api.kimi.com"))
		_, err := svc.QueryUsage(context.Background(), acc.ID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "CN_QUOTA_PROXY_UNAVAILABLE")
		require.Zero(t, upstream.calls)
	})
}
