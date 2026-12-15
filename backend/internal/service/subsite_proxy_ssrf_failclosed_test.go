package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/oauth"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

var (
	mockPublicHTTPDialMu      sync.Mutex
	mockPublicHTTPDialTargets = map[string]string{}
	mockPublicHTTPDialRefCnt  int
	mockPublicHTTPDialRestore func()
)

// withMockPublicHTTPServerForTest exposes a local httptest.Server under a
// synthetic public IP literal (93.184.216.34:<port>) so unit tests exercise
// real urlvalidator.NewSafeDialContext public-IP validation without weakening
// production SSRF checks.
func withMockPublicHTTPServerForTest(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	parsed, err := url.Parse(srv.URL)
	require.NoError(t, err)
	_, port, err := net.SplitHostPort(parsed.Host)
	require.NoError(t, err)
	syntheticAddr := net.JoinHostPort("93.184.216.34", port)
	realAddr := parsed.Host

	mockPublicHTTPDialMu.Lock()
	mockPublicHTTPDialTargets[syntheticAddr] = realAddr
	if mockPublicHTTPDialRefCnt == 0 {
		mockPublicHTTPDialRestore = urlvalidator.SetDialOutboundAddrForTest(func(ctx context.Context, network, addr string) (net.Conn, error) {
			mockPublicHTTPDialMu.Lock()
			mapped, ok := mockPublicHTTPDialTargets[addr]
			mockPublicHTTPDialMu.Unlock()
			if ok {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, mapped)
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
		})
	}
	mockPublicHTTPDialRefCnt++
	mockPublicHTTPDialMu.Unlock()

	t.Cleanup(func() {
		mockPublicHTTPDialMu.Lock()
		delete(mockPublicHTTPDialTargets, syntheticAddr)
		mockPublicHTTPDialRefCnt--
		if mockPublicHTTPDialRefCnt == 0 && mockPublicHTTPDialRestore != nil {
			mockPublicHTTPDialRestore()
			mockPublicHTTPDialRestore = nil
		}
		mockPublicHTTPDialMu.Unlock()
	})
	return "http://" + syntheticAddr
}

type failClosedSubsiteProxyRepoStub struct {
	ProxyRepository
	SubsiteProxyRepository
	mainProxies    map[int64]*Proxy
	subsiteProxies map[int64]map[int64]*Proxy
}

func (r *failClosedSubsiteProxyRepoStub) GetByID(_ context.Context, id int64) (*Proxy, error) {
	if p, ok := r.mainProxies[id]; ok {
		return p, nil
	}
	return nil, ErrProxyNotFound
}

func (r *failClosedSubsiteProxyRepoStub) GetByIDForSubsite(_ context.Context, subsiteID, id int64) (*Proxy, error) {
	if bySub, ok := r.subsiteProxies[subsiteID]; ok {
		if p, ok := bySub[id]; ok {
			return p, nil
		}
	}
	return nil, ErrProxyNotFound
}

type recordingClaudeOAuthClient struct {
	ClaudeOAuthClient
	calls      int
	lastProxy  string
	returnResp *oauth.TokenResponse
}

func (c *recordingClaudeOAuthClient) RefreshToken(_ context.Context, _, proxyURL string) (*oauth.TokenResponse, error) {
	c.calls++
	c.lastProxy = proxyURL
	if c.returnResp != nil {
		return c.returnResp, nil
	}
	return &oauth.TokenResponse{AccessToken: "tok", ExpiresIn: 3600}, nil
}

type recordingOpenAIOAuthClient struct {
	OpenAIOAuthClient
	calls     int
	lastProxy string
}

func (c *recordingOpenAIOAuthClient) RefreshTokenWithClientID(_ context.Context, _, proxyURL, _ string) (*openai.TokenResponse, error) {
	c.calls++
	c.lastProxy = proxyURL
	return &openai.TokenResponse{AccessToken: "tok", ExpiresIn: 3600}, nil
}

func (c *recordingOpenAIOAuthClient) RefreshToken(_ context.Context, _, proxyURL string) (*openai.TokenResponse, error) {
	c.calls++
	c.lastProxy = proxyURL
	return &openai.TokenResponse{AccessToken: "tok", ExpiresIn: 3600}, nil
}

type recordingGeminiOAuthClient struct {
	GeminiOAuthClient
	calls     int
	lastProxy string
}

func (c *recordingGeminiOAuthClient) RefreshToken(_ context.Context, _, _, proxyURL string) (*geminicli.TokenResponse, error) {
	c.calls++
	c.lastProxy = proxyURL
	return &geminicli.TokenResponse{AccessToken: "tok", ExpiresIn: 3600}, nil
}

type countingHTTPUpstream struct {
	HTTPUpstream
	calls     atomic.Int32
	lastProxy atomic.Value
}

func (u *countingHTTPUpstream) Do(_ *http.Request, proxyURL string, _ int64, _ int) (*http.Response, error) {
	u.calls.Add(1)
	u.lastProxy.Store(proxyURL)
	return nil, errors.New("unexpected upstream call")
}

func (u *countingHTTPUpstream) DoWithTLS(_ *http.Request, proxyURL string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	u.calls.Add(1)
	u.lastProxy.Store(proxyURL)
	return nil, errors.New("unexpected upstream call")
}

func TestM8_OAuthRefreshServices_ResolveSubsiteProxyAndFailClosed(t *testing.T) {
	subsiteID := int64(42)
	goodProxyID := int64(101)
	missingProxyID := int64(999)
	repo := &failClosedSubsiteProxyRepoStub{
		subsiteProxies: map[int64]map[int64]*Proxy{
			subsiteID: {
				goodProxyID: {
					ID:        goodProxyID,
					Protocol:  "http",
					Host:      "93.184.216.34",
					Port:      8080,
					SubsiteID: &subsiteID,
				},
			},
		},
	}

	t.Run("claude_oauth_service", func(t *testing.T) {
		client := &recordingClaudeOAuthClient{}
		svc := NewOAuthService(repo, client)
		defer svc.Stop()

		accOK := &Account{
			Platform:    PlatformAnthropic,
			Type:        AccountTypeOAuth,
			SubsiteID:   &subsiteID,
			ProxyID:     &goodProxyID,
			Credentials: map[string]any{"refresh_token": "rt"},
		}
		_, err := svc.RefreshAccountToken(context.Background(), accOK)
		require.NoError(t, err)
		require.Equal(t, 1, client.calls)
		require.Equal(t, "http://93.184.216.34:8080", client.lastProxy)

		accMissing := &Account{
			Platform:    PlatformAnthropic,
			Type:        AccountTypeOAuth,
			SubsiteID:   &subsiteID,
			ProxyID:     &missingProxyID,
			Credentials: map[string]any{"refresh_token": "rt"},
		}
		_, err = svc.RefreshAccountToken(context.Background(), accMissing)
		require.ErrorIs(t, err, ErrProxyNotFound)
		require.Equal(t, 1, client.calls, "must fail closed without direct egress")
	})

	t.Run("openai_oauth_service", func(t *testing.T) {
		client := &recordingOpenAIOAuthClient{}
		svc := NewOpenAIOAuthService(repo, client)
		defer svc.Stop()

		accOK := &Account{
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			SubsiteID:   &subsiteID,
			ProxyID:     &goodProxyID,
			Credentials: map[string]any{"refresh_token": "rt"},
		}
		_, err := svc.RefreshAccountToken(context.Background(), accOK)
		require.NoError(t, err)
		require.Equal(t, 1, client.calls)
		require.Equal(t, "http://93.184.216.34:8080", client.lastProxy)

		accMissing := &Account{
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			SubsiteID:   &subsiteID,
			ProxyID:     &missingProxyID,
			Credentials: map[string]any{"refresh_token": "rt"},
		}
		_, err = svc.RefreshAccountToken(context.Background(), accMissing)
		require.ErrorIs(t, err, ErrProxyNotFound)
		require.Equal(t, 1, client.calls, "must fail closed without direct egress")
	})

	t.Run("gemini_oauth_service", func(t *testing.T) {
		client := &recordingGeminiOAuthClient{}
		svc := NewGeminiOAuthService(repo, client, nil, nil, &config.Config{})
		defer svc.Stop()

		accOK := &Account{
			Platform:  PlatformGemini,
			Type:      AccountTypeOAuth,
			SubsiteID: &subsiteID,
			ProxyID:   &goodProxyID,
			Credentials: map[string]any{
				"refresh_token": "rt",
				"oauth_type":    "code_assist",
				"project_id":    "proj-1",
			},
		}
		_, err := svc.RefreshAccountToken(context.Background(), accOK)
		require.NoError(t, err)
		require.Equal(t, 1, client.calls)
		require.Equal(t, "http://93.184.216.34:8080", client.lastProxy)

		accMissing := &Account{
			Platform:  PlatformGemini,
			Type:      AccountTypeOAuth,
			SubsiteID: &subsiteID,
			ProxyID:   &missingProxyID,
			Credentials: map[string]any{
				"refresh_token": "rt",
				"oauth_type":    "code_assist",
				"project_id":    "proj-1",
			},
		}
		_, err = svc.RefreshAccountToken(context.Background(), accMissing)
		require.ErrorIs(t, err, ErrProxyNotFound)
		require.Equal(t, 1, client.calls, "must fail closed without direct egress")
	})

	t.Run("antigravity_oauth_service_refresh_and_fill_project_id", func(t *testing.T) {
		svc := NewAntigravityOAuthService(repo)
		defer svc.Stop()

		accMissing := &Account{
			Platform:    PlatformAntigravity,
			Type:        AccountTypeOAuth,
			SubsiteID:   &subsiteID,
			ProxyID:     &missingProxyID,
			Credentials: map[string]any{"refresh_token": "rt"},
		}
		_, err := svc.RefreshAccountToken(context.Background(), accMissing)
		require.ErrorIs(t, err, ErrProxyNotFound)

		_, err = svc.FillProjectID(context.Background(), accMissing, "access-tok")
		require.ErrorIs(t, err, ErrProxyNotFound)
	})
}

type privacyNoopAccountRepo struct {
	AccountRepository
}

func (r *privacyNoopAccountRepo) UpdateExtra(_ context.Context, _ int64, _ map[string]any) error {
	return nil
}

func TestM8_TokenRefreshServicePrivacyEnsure_FailClosedOnUnresolvedProxy(t *testing.T) {
	subsiteID := int64(42)
	goodProxyID := int64(101)
	missingProxyID := int64(999)
	repo := &failClosedSubsiteProxyRepoStub{
		subsiteProxies: map[int64]map[int64]*Proxy{
			subsiteID: {
				goodProxyID: {
					ID:        goodProxyID,
					Protocol:  "http",
					Host:      "93.184.216.34",
					Port:      8080,
					SubsiteID: &subsiteID,
				},
			},
		},
	}

	var privacyFactoryCalls atomic.Int32
	var seenProxy string
	svc := &TokenRefreshService{
		accountRepo: &privacyNoopAccountRepo{},
		proxyRepo:   repo,
		privacyClientFactory: func(proxyURL string) (*req.Client, error) {
			privacyFactoryCalls.Add(1)
			seenProxy = proxyURL
			return nil, errors.New("stop before network")
		},
	}

	// Missing subsite proxy -> MUST fail closed (0 factory calls).
	svc.ensureOpenAIPrivacy(context.Background(), &Account{
		ID:          1,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		SubsiteID:   &subsiteID,
		ProxyID:     &missingProxyID,
		Credentials: map[string]any{"access_token": "tok"},
	})
	require.Zero(t, privacyFactoryCalls.Load())

	// Valid subsite proxy -> resolves subsite proxy URL and passes it to factory.
	svc.ensureOpenAIPrivacy(context.Background(), &Account{
		ID:          2,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		SubsiteID:   &subsiteID,
		ProxyID:     &goodProxyID,
		Credentials: map[string]any{"access_token": "tok"},
	})
	require.Equal(t, int32(1), privacyFactoryCalls.Load())
	require.Equal(t, "http://93.184.216.34:8080", seenProxy)

	// Antigravity privacy ensure with missing proxy -> returns cleanly without dialing.
	svc.ensureAntigravityPrivacy(context.Background(), &Account{
		ID:          3,
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		SubsiteID:   &subsiteID,
		ProxyID:     &missingProxyID,
		Credentials: map[string]any{"access_token": "tok", "project_id": "proj"},
	})
}

func TestM8_AntigravityQuotaFetcherAndUsage_FailClosedOnSubsiteProxy(t *testing.T) {
	subsiteID := int64(42)
	goodProxyID := int64(101)
	missingProxyID := int64(999)
	repo := &failClosedSubsiteProxyRepoStub{
		subsiteProxies: map[int64]map[int64]*Proxy{
			subsiteID: {
				goodProxyID: {
					ID:        goodProxyID,
					Protocol:  "http",
					Host:      "93.184.216.34",
					Port:      8080,
					SubsiteID: &subsiteID,
				},
			},
		},
	}

	fetcher := NewAntigravityQuotaFetcher(repo, &config.Config{})
	gotURL, err := fetcher.GetProxyURL(context.Background(), &Account{
		SubsiteID: &subsiteID,
		ProxyID:   &goodProxyID,
	})
	require.NoError(t, err)
	require.Equal(t, "http://93.184.216.34:8080", gotURL)

	_, err = fetcher.GetProxyURL(context.Background(), &Account{
		SubsiteID: &subsiteID,
		ProxyID:   &missingProxyID,
	})
	require.ErrorIs(t, err, ErrProxyNotFound)

	// AccountUsageService.getAntigravityUsage must fail closed without touching HTTP client.
	var httpHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	fetcher.httpClient = srv.Client()

	usageSvc := &AccountUsageService{
		antigravityQuotaFetcher: fetcher,
		cache:                   &UsageCache{},
	}
	info, err := usageSvc.getAntigravityUsage(context.Background(), &Account{
		ID:          77,
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		SubsiteID:   &subsiteID,
		ProxyID:     &missingProxyID,
		Credentials: map[string]any{"access_token": "ag-token"},
	}, true)
	require.NoError(t, err)
	require.NotNil(t, info)
	require.Equal(t, errorCodeNetworkError, info.ErrorCode)
	require.Contains(t, info.Error, "resolve account proxy")
	require.Zero(t, httpHits.Load(), "unresolved proxy must never fall back to direct egress")
}

type subsiteAccountStubRepo struct {
	AccountRepository
	acc *Account
}

func (r *subsiteAccountStubRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	return r.acc, nil
}

func TestM8_SubsiteConsoleSyncAndDetect_FailClosedAndHydrateProxy(t *testing.T) {
	subsiteID := int64(55)
	missingProxyID := int64(777)
	upstream := &countingHTTPUpstream{}
	acc := &Account{
		ID:          10,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		SubsiteID:   &subsiteID,
		ProxyID:     &missingProxyID,
		Credentials: map[string]any{"api_key": "test-key", "base_url": "https://api.openai.com"},
	}
	consoleSvc := &SubsiteConsoleService{
		accountRepo:    &subsiteAccountStubRepo{acc: acc},
		proxyRepo:      &failClosedSubsiteProxyRepoStub{},
		accountTestSvc: &AccountTestService{httpUpstream: upstream},
	}

	sub := &Subsite{ID: subsiteID}
	_, err := consoleSvc.SyncOwnerSelfOperatedAccountUpstreamModels(context.Background(), sub, acc.ID)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrProxyNotFound)
	require.Zero(t, upstream.calls.Load())

	_, err = consoleSvc.DetectOwnerSelfOperatedAccountUpstreamRequestIDHeader(context.Background(), sub, acc.ID)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrProxyNotFound)
	require.Zero(t, upstream.calls.Load())

	// Defense-in-depth: direct AccountTestService calls with ProxyID!=nil && Proxy==nil also fail closed.
	_, err = consoleSvc.accountTestSvc.SyncUpstreamModelCatalog(context.Background(), acc)
	require.Error(t, err)
	require.Zero(t, upstream.calls.Load())

	_, err = consoleSvc.accountTestSvc.DetectUpstreamRequestIDHeader(context.Background(), acc)
	require.Error(t, err)
	require.Zero(t, upstream.calls.Load())

	// Positive path: valid subsite proxy is hydrated onto acc.Proxy and forwarded to upstream.
	validProxyID := int64(888)
	validAcc := &Account{
		ID:          11,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		SubsiteID:   &subsiteID,
		ProxyID:     &validProxyID,
		Credentials: map[string]any{"api_key": "test-key", "base_url": "https://93.184.216.34"},
	}
	validConsoleSvc := &SubsiteConsoleService{
		accountRepo: &subsiteAccountStubRepo{acc: validAcc},
		proxyRepo: &failClosedSubsiteProxyRepoStub{
			subsiteProxies: map[int64]map[int64]*Proxy{
				subsiteID: {
					validProxyID: {
						ID:        validProxyID,
						Protocol:  "http",
						Host:      "93.184.216.34",
						Port:      8080,
						SubsiteID: &subsiteID,
					},
				},
			},
		},
		accountTestSvc: &AccountTestService{httpUpstream: upstream, cfg: &config.Config{}},
	}
	_, detectErr := validConsoleSvc.DetectOwnerSelfOperatedAccountUpstreamRequestIDHeader(context.Background(), sub, validAcc.ID)
	require.NotNil(t, validAcc.Proxy)
	require.ErrorContains(t, detectErr, "unexpected upstream call")
	require.Equal(t, int32(1), upstream.calls.Load())
	require.Equal(t, "http://93.184.216.34:8080", upstream.lastProxy.Load())
}

func TestE7_SubsiteCredentialsValidationRejectsInvalidAgentRuntimeID(t *testing.T) {
	for _, bad := range []string{"../admin", "rt/evil", "rt?x=1", ".", "..", "a b"} {
		err := validateSelfOperatedAccountCredentialsOutbound(context.Background(), map[string]any{
			"agent_runtime_id": bad,
		})
		require.Error(t, err, "expected invalid agent_runtime_id %q to fail", bad)
	}
	require.NoError(t, validateSelfOperatedAccountCredentialsOutbound(context.Background(), map[string]any{
		"agent_runtime_id": "rt_valid-01.test:2",
	}))
}

func TestE9_SecondaryNilProxySitesFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	proxyID := int64(88)
	upstream := &countingHTTPUpstream{}
	gatewaySvc := &OpenAIGatewayService{
		cfg:          &config.Config{},
		httpUpstream: upstream,
	}

	t.Run("openai_alpha_search_nil_proxy", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", strings.NewReader(`{"model":"gpt-5.4","query":"hi"}`))
		acc := &Account{
			ID:          1,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			ProxyID:     &proxyID,
			Credentials: map[string]any{"api_key": "test-key"},
		}
		_, err := gatewaySvc.ForwardAlphaSearch(context.Background(), c, acc, []byte(`{"model":"gpt-5.4","query":"hi"}`))
		require.ErrorIs(t, err, ErrProxyNotFound)
		require.Zero(t, upstream.calls.Load())
	})

	t.Run("video_provider_content_nil_proxy", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/vid-1/content", nil)
		acc := &Account{
			ID:          2,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			ProxyID:     &proxyID,
			Credentials: map[string]any{"api_key": "test-key"},
		}
		_, err := gatewaySvc.forwardVideoProviderContent(context.Background(), c, acc, "https://cdn.example.com/video.mp4", &OpenAIForwardResult{})
		require.ErrorIs(t, err, ErrProxyNotFound)
		require.Zero(t, upstream.calls.Load())
	})

	t.Run("minimax_h3_nil_proxy", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/minimax-h3:123", nil)
		acc := &Account{
			ID:       9,
			Platform: PlatformMiniMax,
			Type:     AccountTypeAPIKey,
			ProxyID:  &proxyID,
			Credentials: map[string]any{
				"api_key":      "test-upstream-key",
				"base_url":     "https://relay.example/v1",
				"account_mode": AccountModePayG,
			},
		}
		_, err := gatewaySvc.ForwardMiniMaxH3(context.Background(), c, acc, MiniMaxH3EndpointStatus, "minimax-h3:123", nil)
		require.ErrorIs(t, err, ErrProxyNotFound)
		require.Zero(t, upstream.calls.Load())
	})
}

func TestH2_ProbeOpenAICodexSnapshot_SubsiteNeverAllowsPrivateProxy(t *testing.T) {
	var proxyHits atomic.Int32
	localProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer localProxy.Close()

	parsed, err := url.Parse(localProxy.URL)
	require.NoError(t, err)
	host, portStr, err := net.SplitHostPort(parsed.Host)
	require.NoError(t, err)
	port, err := net.LookupPort("tcp", portStr)
	require.NoError(t, err)

	cfgAllowPrivate := &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				AllowPrivateHosts: true,
			},
		},
	}
	svc := &AccountUsageService{cfg: cfgAllowPrivate}

	subsiteID := int64(9)
	proxyID := int64(12)
	subAcc := &Account{
		ID:        100,
		Platform:  PlatformOpenAI,
		Type:      AccountTypeOAuth,
		SubsiteID: &subsiteID,
		ProxyID:   &proxyID,
		Proxy: &Proxy{
			ID:        proxyID,
			Protocol:  "http",
			Host:      host,
			Port:      port,
			SubsiteID: &subsiteID,
		},
		Credentials: map[string]any{"access_token": "tok"},
	}

	require.False(t, svc.allowPrivateHostsForProbe(subAcc), "subsite account must NEVER inherit main-site AllowPrivateHosts")
	require.True(t, svc.allowPrivateHostsForProbe(&Account{ID: 101}), "main-site account respects cfg AllowPrivateHosts")
	require.False(t, (&AccountUsageService{}).allowPrivateHostsForProbe(&Account{ID: 101}), "default config blocks private hosts")

	// Subsite account pointing at loopback proxy MUST be rejected at dial time even when main-site AllowPrivateHosts=true.
	ctx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	_, err = svc.probeOpenAICodexSnapshot(ctx, subAcc)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Zero(t, proxyHits.Load())

	// Unresolved ProxyID != nil && Proxy == nil MUST fail closed.
	_, err = svc.probeOpenAICodexSnapshot(ctx, &Account{
		ID:          102,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		ProxyID:     &proxyID,
		Credentials: map[string]any{"access_token": "tok"},
	})
	require.ErrorIs(t, err, ErrProxyNotFound)
}

func TestM8_OpenAIQuotaService_BuildCodexQuotaHeadersPassesProxyRepo(t *testing.T) {
	_, privateKey := newTestAgentIdentityKey(t)
	subsiteID := int64(31)
	proxyID := int64(61)

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"task_id":"task-via-subsite-proxy"}`))
	}))
	defer proxySrv.Close()
	syntheticProxyURL := withMockPublicHTTPServerForTest(t, proxySrv)
	parsedProxy, err := url.Parse(syntheticProxyURL)
	require.NoError(t, err)
	proxyHost, proxyPortStr, err := net.SplitHostPort(parsedProxy.Host)
	require.NoError(t, err)
	proxyPort, err := net.LookupPort("tcp", proxyPortStr)
	require.NoError(t, err)

	// Target URL is a synthetic public host so validatedTransport passes offline.
	oldBase := openAIAgentIdentityAuthAPIBaseURL
	openAIAgentIdentityAuthAPIBaseURL = "http://93.184.216.34"
	t.Cleanup(func() { openAIAgentIdentityAuthAPIBaseURL = oldBase })

	acc := &Account{
		ID:        305,
		Platform:  PlatformOpenAI,
		Type:      AccountTypeOAuth,
		SubsiteID: &subsiteID,
		ProxyID:   &proxyID,
		Proxy:     nil, // not preloaded; buildCodexQuotaHeaders must resolve via s.proxyRepo
		Credentials: map[string]any{
			"auth_mode":          OpenAIAuthModeAgentIdentity,
			"agent_runtime_id":   "runtime-quota-proxy",
			"agent_private_key":  privateKey,
			"chatgpt_account_id": "acct-305",
		},
	}
	accRepo := &agentIdentityCredentialsRepo{account: acc}
	proxyRepo := &failClosedSubsiteProxyRepoStub{
		subsiteProxies: map[int64]map[int64]*Proxy{
			subsiteID: {
				proxyID: {
					ID:        proxyID,
					Protocol:  "http",
					Host:      proxyHost,
					Port:      proxyPort,
					SubsiteID: &subsiteID,
				},
			},
		},
	}
	quotaSvc := NewOpenAIQuotaService(accRepo, proxyRepo, nil, nil)
	headers, taskID, err := quotaSvc.buildCodexQuotaHeaders(context.Background(), acc.ID, "", "acct-305", false)
	require.NoError(t, err)
	require.Equal(t, "task-via-subsite-proxy", taskID)
	require.True(t, strings.HasPrefix(headers["authorization"], "AgentAssertion "))
	require.Equal(t, int32(1), proxyHits.Load())
}

func TestH3_ParseMiniMaxH3Request_RejectsDeeplyNestedJSONWithoutStackOverflow(t *testing.T) {
	deep := []byte(strings.Repeat("[", 10005) + strings.Repeat("]", 10005))
	_, err := ParseMiniMaxH3Request(deep)
	require.Error(t, err)
	require.Contains(t, err.Error(), "JSON object")
}

func TestProvideAccountUsageService_WiresConfigExplicitly(t *testing.T) {
	cfg := &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				AllowPrivateHosts: true,
			},
		},
	}
	svc := ProvideAccountUsageService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, cfg)
	require.True(t, svc.allowPrivateHostsForProbe(&Account{ID: 1}))
	subID := int64(5)
	require.False(t, svc.allowPrivateHostsForProbe(&Account{ID: 2, SubsiteID: &subID}))
}
