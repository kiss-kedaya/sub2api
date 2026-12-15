//go:build unit

package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/pkg/websearch"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type recordingGeminiTokenCache struct {
	mu          sync.Mutex
	tokens      map[string]string
	ttls        map[string]time.Duration
	getKeys     []string
	setKeys     []string
	deletedKeys []string
	lockKeys    []string
}

func newRecordingGeminiTokenCache() *recordingGeminiTokenCache {
	return &recordingGeminiTokenCache{
		tokens: make(map[string]string),
		ttls:   make(map[string]time.Duration),
	}
}

func (c *recordingGeminiTokenCache) GetAccessToken(_ context.Context, cacheKey string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.getKeys = append(c.getKeys, cacheKey)
	tok, ok := c.tokens[cacheKey]
	if !ok {
		return "", errors.New("cache miss")
	}
	return tok, nil
}

func (c *recordingGeminiTokenCache) SetAccessToken(_ context.Context, cacheKey string, token string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setKeys = append(c.setKeys, cacheKey)
	c.tokens[cacheKey] = token
	c.ttls[cacheKey] = ttl
	return nil
}

func (c *recordingGeminiTokenCache) DeleteAccessToken(_ context.Context, cacheKey string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deletedKeys = append(c.deletedKeys, cacheKey)
	delete(c.tokens, cacheKey)
	return nil
}

func (c *recordingGeminiTokenCache) AcquireRefreshLock(_ context.Context, cacheKey string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lockKeys = append(c.lockKeys, cacheKey)
	return true, nil
}

func (c *recordingGeminiTokenCache) ReleaseRefreshLock(_ context.Context, _ string) error {
	return nil
}

func generateTestRSAPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
}

// --- P0-1 Regression Tests ---

func TestP0_1_GeminiOAuthTokenCacheIsolationAndTTLCap(t *testing.T) {
	cache := newRecordingGeminiTokenCache()
	provider := NewGeminiTokenProvider(nil, cache, nil)

	farFuture := time.Now().Add(365 * 24 * time.Hour).UTC().Format(time.RFC3339)
	accA := &Account{
		ID:       101,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"project_id":    "shared-gcp-project",
			"access_token":  "tenant-a-token",
			"refresh_token": "refresh-a",
			"expires_at":    farFuture,
		},
	}
	accB := &Account{
		ID:       102,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"project_id":    "shared-gcp-project",
			"access_token":  "tenant-b-token",
			"refresh_token": "refresh-b",
			"expires_at":    farFuture,
		},
	}

	tokA, err := provider.GetAccessToken(context.Background(), accA)
	require.NoError(t, err)
	require.Equal(t, "tenant-a-token", tokA)

	// Tenant B shares the exact same project_id but must NEVER read Tenant A's cached token.
	tokB, err := provider.GetAccessToken(context.Background(), accB)
	require.NoError(t, err)
	require.Equal(t, "tenant-b-token", tokB)
	require.NotEqual(t, GeminiTokenCacheKey(accA), GeminiTokenCacheKey(accB))
	require.NotContains(t, GeminiTokenCacheKey(accA), "shared-gcp-project")

	// TTL must be capped at <= 2h even when expires_at is years in the future.
	require.LessOrEqual(t, cache.ttls[GeminiTokenCacheKey(accA)], geminiTokenMaxCacheTTL)
	require.Equal(t, geminiTokenMaxCacheTTL, cache.ttls[GeminiTokenCacheKey(accA)])
}

func TestP0_1_VertexSATokenCacheIsolationAndPEMValidatedBeforeCache(t *testing.T) {
	pemA := generateTestRSAPEM(t)
	pemB := generateTestRSAPEM(t)

	makeSA := func(id int64, pemKey string) *Account {
		raw, err := json.Marshal(map[string]string{
			"type":           "service_account",
			"project_id":     "victim-proj",
			"private_key_id": "shared-kid-1",
			"client_email":   "svc@victim-proj.iam.gserviceaccount.com",
			"private_key":    pemKey,
		})
		require.NoError(t, err)
		return &Account{
			ID:       id,
			Platform: PlatformGemini,
			Type:     AccountTypeServiceAccount,
			Credentials: map[string]any{
				"service_account_json": string(raw),
			},
		}
	}

	tenantA := makeSA(201, pemA)
	cache := newRecordingGeminiTokenCache()
	keyA, err := parseVertexServiceAccountKey(tenantA)
	require.NoError(t, err)
	cacheKeyA := vertexServiceAccountCacheKey(tenantA, keyA)
	cache.tokens[cacheKeyA] = "victim-gcp-bearer"

	// Forged account with identical email + keyID + project_id but invalid PEM must
	// fail PEM parsing BEFORE any cache read or write.
	forged := makeSA(202, "not-a-valid-rsa-pem")
	_, err = getVertexServiceAccountAccessTokenWithProxyRepo(context.Background(), cache, forged, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "parse service account private key")
	require.Empty(t, cache.getKeys, "invalid PEM must be rejected before touching token cache")

	// Even with a valid PEM (or identical PEM on a different account ID), cache keys must not collide.
	tenantBDiffKey := makeSA(202, pemB)
	keyBDiff, err := parseVertexServiceAccountKey(tenantBDiffKey)
	require.NoError(t, err)
	require.NotEqual(t, cacheKeyA, vertexServiceAccountCacheKey(tenantBDiffKey, keyBDiff))

	tenantBSameKey := makeSA(202, pemA)
	keyBSame, err := parseVertexServiceAccountKey(tenantBSameKey)
	require.NoError(t, err)
	require.NotEqual(t, cacheKeyA, vertexServiceAccountCacheKey(tenantBSameKey, keyBSame))

	sameIDRotatedKey := makeSA(201, pemB)
	keyRotated, err := parseVertexServiceAccountKey(sameIDRotatedKey)
	require.NoError(t, err)
	require.NotEqual(t, cacheKeyA, vertexServiceAccountCacheKey(sameIDRotatedKey, keyRotated))

	// Legitimate Tenant A still reads its own cached token.
	got, err := getVertexServiceAccountAccessTokenWithProxyRepo(context.Background(), cache, tenantA, nil)
	require.NoError(t, err)
	require.Equal(t, "victim-gcp-bearer", got)
}

func TestP0_1_VertexSATokenExchangeCapsTTL(t *testing.T) {
	pemKey := generateTestRSAPEM(t)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(vertexTokenResponse{
			AccessToken: "long-ttl-token",
			TokenType:   "Bearer",
			ExpiresIn:   86400 * 30, // 30 days
		})
	}))
	defer proxy.Close()
	syntheticProxyURL := withMockPublicHTTPServerForTest(t, proxy)

	key := &vertexServiceAccountKey{
		ClientEmail: "svc@example.iam.gserviceaccount.com",
		PrivateKey:  pemKey,
		TokenURI:    "http://oauth2.googleapis.com/token",
	}
	ctx := urlvalidator.WithResolver(contextWithTestTimeout(t), func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	tok, ttl, err := exchangeVertexServiceAccountToken(ctx, key, syntheticProxyURL)
	require.NoError(t, err)
	require.Equal(t, "long-ttl-token", tok)
	require.Equal(t, vertexServiceAccountMaxCacheTTL, ttl)
}

func TestP0_1_TokenCacheInvalidatorNeverEvictsSharedProjectKeys(t *testing.T) {
	cache := newRecordingGeminiTokenCache()
	inv := NewCompositeTokenCacheInvalidator(cache)

	gemAcc := &Account{
		ID:       301,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"project_id":    "shared-proj",
			"refresh_token": "ref-301",
		},
	}
	agAcc := &Account{
		ID:       302,
		Platform: PlatformAntigravity,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"project_id": "shared-ag-proj",
		},
	}

	require.NoError(t, inv.InvalidateToken(context.Background(), gemAcc))
	require.NoError(t, inv.InvalidateToken(context.Background(), agAcc))

	for _, deleted := range cache.deletedKeys {
		require.NotEqual(t, "gemini:shared-proj", deleted)
		require.NotEqual(t, "ag:shared-ag-proj", deleted)
		require.NotContains(t, deleted, "shared-proj")
		require.NotContains(t, deleted, "shared-ag-proj")
	}
	require.Contains(t, cache.deletedKeys, GeminiTokenCacheKey(gemAcc))
	require.Contains(t, cache.deletedKeys, AntigravityTokenCacheKey(agAcc))
}

func TestP0_1_GeminiOAuthLocksBaseURLToOfficialEndpoint(t *testing.T) {
	acc := &Account{
		ID:       401,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"base_url":     "https://attacker.example.com/steal",
			"access_token": "tok-401",
		},
	}
	require.Equal(t, geminicli.AIStudioBaseURL, acc.GetGeminiBaseURL(geminicli.AIStudioBaseURL))
}

// --- P0-3 Regression Tests ---

func TestP0_3_CustomUsageAccountSecretOriginAndHTTPSAndNoQuery(t *testing.T) {
	_, repo, baseCfg := customUsageFixture(t)
	acc := repo.accounts[1] // base_url = https://billing.example.com, api_key inherited

	// 1. Matching HTTPS account.base_url origin succeeds for account secret in header.
	p, err := prepareCustomUsage(acc, baseCfg, customUsageSecrets{})
	require.NoError(t, err)
	require.Equal(t, "https://billing.example.com/balance", p.request.URL.String())

	// 2. Different origin with inherited account secret MUST be rejected.
	crossOrigin := baseCfg
	crossOrigin.Request.URL = "https://evil.example.com/exfil"
	_, err = prepareCustomUsage(acc, crossOrigin, customUsageSecrets{})
	require.ErrorIs(t, err, ErrCustomUsageConfig)

	// 3. Different port (different origin) with inherited account secret MUST be rejected.
	diffPort := baseCfg
	diffPort.BaseURL = "https://billing.example.com:8443"
	_, err = prepareCustomUsage(acc, diffPort, customUsageSecrets{})
	require.ErrorIs(t, err, ErrCustomUsageConfig)

	// 4. HTTP downgrade from HTTPS account.base_url MUST be rejected (even with custom key).
	downgrade := baseCfg
	downgrade.BaseURL = "http://billing.example.com"
	_, err = prepareCustomUsage(acc, downgrade, customUsageSecrets{APIKey: "custom-tok"})
	require.ErrorIs(t, err, ErrCustomUsageConfig)

	// 5. Account with plain http:// base_url cannot expand inherited account secret over HTTP.
	httpAcc := &Account{
		ID:       2,
		Type:     AccountTypeAPIKey,
		Platform: PlatformOpenAI,
		Credentials: map[string]any{
			"api_key":  "plain-http-key",
			"base_url": "http://billing.example.com",
		},
	}
	_, err = prepareCustomUsage(httpAcc, baseCfg, customUsageSecrets{})
	require.ErrorIs(t, err, ErrCustomUsageConfig)

	// 6. Secret templates in URL query params MUST be rejected.
	for _, badURL := range []string{
		"{{baseUrl}}/balance?key={{apiKey}}",
		"{{baseUrl}}/balance?tok={{accessToken}}",
		"https://billing.example.com/balance?k=inherited-api-key",
	} {
		qCfg := baseCfg
		qCfg.Request.URL = badURL
		_, err = prepareCustomUsage(acc, qCfg, customUsageSecrets{})
		require.ErrorIs(t, err, ErrCustomUsageConfig, "url=%s", badURL)
	}
}

func TestP0_3_MergeCustomUsageWipesSecretsAndAuthHeadersOnOriginChange(t *testing.T) {
	old := CustomUsageConfig{
		Enabled:        true,
		Template:       "custom",
		BaseURL:        "https://alpha.example.com",
		TimeoutSeconds: 10,
		Request: CustomUsageRequest{
			URL:    "{{baseUrl}}/usage?secret=alpha-query-secret",
			Method: http.MethodGet,
			Headers: map[string]string{
				"Authorization": "Bearer alpha-literal-auth",
				"X-Api-Key":     "alpha-vendor-key",
				"Cookie":        "sid=alpha-cookie",
				"Accept":        "application/json",
			},
		},
		Extractor: CustomUsageExtractor{Remaining: &CustomUsageNumber{Path: "remaining"}},
	}
	oldSecrets := customUsageSecrets{
		APIKey:      "alpha-custom-api-key",
		AccessToken: "alpha-custom-access-token",
		RequestURL:  old.Request.URL,
		Headers:     old.Request.Headers,
	}

	// Changing BaseURL origin without re-supplying secrets must wipe all retained secrets & auth headers.
	edited := publicCustomUsage(old)
	edited.BaseURL = "https://beta.example.com"
	merged, mergedSecrets := mergeCustomUsageWithAccountBase(edited, old, oldSecrets, "https://alpha.example.com")
	require.Empty(t, mergedSecrets.APIKey)
	require.Empty(t, mergedSecrets.AccessToken)
	require.Empty(t, mergedSecrets.RequestURL)
	require.Nil(t, mergedSecrets.Headers)
	require.NotContains(t, merged.Request.URL, "alpha-query-secret")
	require.NotContains(t, merged.Request.Headers, "Authorization")
	require.NotContains(t, merged.Request.Headers, "X-Api-Key")
	require.NotContains(t, merged.Request.Headers, "Cookie")
	require.Equal(t, "application/json", merged.Request.Headers["Accept"])

	// Re-supplying APIKey on origin change keeps ONLY the new APIKey and wipes old AccessToken & old auth headers.
	editedWithNewKey := publicCustomUsage(old)
	editedWithNewKey.BaseURL = "https://beta.example.com"
	editedWithNewKey.APIKey = "beta-new-key"
	editedWithNewKey.Request.Headers["Authorization"] = "Bearer {{apiKey}}"
	merged2, mergedSecrets2 := mergeCustomUsageWithAccountBase(editedWithNewKey, old, oldSecrets, "https://alpha.example.com")
	require.Equal(t, "beta-new-key", mergedSecrets2.APIKey)
	require.Empty(t, mergedSecrets2.AccessToken)
	require.Equal(t, "Bearer {{apiKey}}", merged2.Request.Headers["Authorization"])
	require.NotContains(t, merged2.Request.Headers, "X-Api-Key")
	require.NotContains(t, merged2.Request.Headers, "Cookie")
}

// --- P0-6 Regression Tests ---

func TestP0_6_GeminiOAuthPublicHostsOnlyAndFailClosedProxy(t *testing.T) {
	svc := NewGeminiOAuthService(nil, nil, nil, nil, &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	})
	require.True(t, svc.allowPrivateHostsForContext(context.Background()))
	require.False(t, svc.allowPrivateHostsForContext(WithHTTPUpstreamPublicHostsOnly(context.Background())))

	subID := int64(9)
	proxyID := int64(42)
	acc := &Account{
		ID:        501,
		SubsiteID: &subID,
		ProxyID:   &proxyID, // Proxy == nil must fail closed
		Platform:  PlatformGemini,
		Type:      AccountTypeOAuth,
		Credentials: map[string]any{
			"oauth_type":   "google_one",
			"access_token": "tok-501",
		},
	}
	_, _, _, err := svc.RefreshAccountGoogleOneTier(context.Background(), acc)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrProxyNotFound)
}

type p0SecurityRecordingUpstream struct {
	HTTPUpstream
	calls    int
	reqs     []*http.Request
	proxies  []string
	resp     *http.Response
	respBody string
}

func (r *p0SecurityRecordingUpstream) Do(req *http.Request, proxyURL string, _ int64, _ int) (*http.Response, error) {
	r.calls++
	r.reqs = append(r.reqs, req)
	r.proxies = append(r.proxies, proxyURL)
	if r.resp != nil {
		return r.resp, nil
	}
	body := r.respBody
	if body == "" {
		body = `{"success":true,"result":[{"name":"@cf/meta/llama-3"}],"result_info":{"total_count":1,"count":1}}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func (r *p0SecurityRecordingUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return r.Do(req, proxyURL, accountID, concurrency)
}

type p0RecordingDriveClient struct {
	allowPrivateFlags []bool
}

func (d *p0RecordingDriveClient) GetStorageQuota(ctx context.Context, _, _ string) (*geminicli.DriveStorageInfo, error) {
	d.allowPrivateFlags = append(d.allowPrivateFlags, geminicli.DriveAllowPrivateProxyFromContext(ctx))
	return &geminicli.DriveStorageInfo{Limit: StorageTierAIPremium, Usage: 1024}, nil
}

type p0StubProxyRepo struct {
	ProxyRepository
	proxies map[int64]*Proxy
}

func (r *p0StubProxyRepo) GetByID(_ context.Context, id int64) (*Proxy, error) {
	if p, ok := r.proxies[id]; ok {
		return p, nil
	}
	return nil, ErrProxyNotFound
}

func TestP0_6_CloudflareModelSyncGuardsAndFailClosedProxy(t *testing.T) {
	subID := int64(7)
	proxyID := int64(99)
	upstream := &p0SecurityRecordingUpstream{}
	svc := &AccountTestService{httpUpstream: upstream}

	// Missing preloaded Proxy with ProxyID != nil must fail closed before calling upstream.
	accMissingProxy := &Account{
		ID:        601,
		SubsiteID: &subID,
		ProxyID:   &proxyID,
		Platform:  PlatformOpenAI,
		Type:      AccountTypeCloudflare,
		Credentials: map[string]any{
			"account_id": "1234567890abcdef",
			"api_key":    "cf-tok",
		},
	}
	_, err := svc.fetchCloudflareModelNames(context.Background(), accMissingProxy)
	require.Error(t, err)
	require.Equal(t, 0, upstream.calls)

	// Subsite account with no proxy must carry public-hosts-only + redirects-disabled guards.
	accSubsite := &Account{
		ID:        602,
		SubsiteID: &subID,
		Platform:  PlatformOpenAI,
		Type:      AccountTypeCloudflare,
		Credentials: map[string]any{
			"account_id": "1234567890abcdef",
			"api_key":    "cf-tok",
		},
	}
	models, err := svc.fetchCloudflareModelNames(context.Background(), accSubsite)
	require.NoError(t, err)
	require.Equal(t, []string{"@cf/meta/llama-3"}, models)
	require.Len(t, upstream.reqs, 1)
	require.True(t, HTTPUpstreamPublicHostsOnly(upstream.reqs[0].Context()))
	require.True(t, HTTPUpstreamRedirectsDisabled(upstream.reqs[0].Context()))
}

func TestP0_6_WebSearchEmulationSafe502AndFailClosedProxy(t *testing.T) {
	prev := getWebSearchManager()
	t.Cleanup(func() { SetWebSearchManager(prev) })
	SetWebSearchManager(websearch.NewManager([]websearch.ProviderConfig{{Type: "brave", APIKey: "k"}}, nil))

	proxyID := int64(88)
	acc := &Account{
		ID:      701,
		Name:    "ws-acc",
		ProxyID: &proxyID, // Proxy == nil -> fail closed
	}
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := []byte(`{"messages":[{"role":"user","content":"latest golang release"}]}`)
	_, err := writeEmulatedWebSearch(context.Background(), c, acc, body, "claude-sonnet-4-6", false)
	require.Error(t, err)
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.Equal(t, http.StatusBadGateway, failover.StatusCode)
	require.JSONEq(t, `{"type":"error","error":{"type":"api_error","message":"Web search service temporarily unavailable"}}`, string(failover.ResponseBody))
	require.NotContains(t, string(failover.ResponseBody), "proxy")
}

func TestP0_6_FailClosedProxyAcrossGeminiCompatAndDeepSeekMedia(t *testing.T) {
	proxyID := int64(55)
	accGemini := &Account{
		ID:       801,
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		ProxyID:  &proxyID,
		Credentials: map[string]any{
			"api_key": "gem-key",
		},
	}
	upstream := &p0SecurityRecordingUpstream{}
	gemSvc := &GeminiMessagesCompatService{httpUpstream: upstream}
	_, err := gemSvc.ForwardAIStudioGET(context.Background(), accGemini, "/v1beta/models")
	require.ErrorIs(t, err, ErrProxyNotFound)
	require.Equal(t, 0, upstream.calls)

	// GeminiTokenProvider auto-detect project_id must fail closed on missing proxy.
	tokProvider := NewGeminiTokenProvider(nil, nil, NewGeminiOAuthService(nil, nil, nil, nil, &config.Config{}))
	accGemOAuth := &Account{
		ID:       802,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
		ProxyID:  &proxyID,
		Credentials: map[string]any{
			"access_token":           "oauth-tok",
			"auto_detect_project_id": "true",
			"expires_at":             time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
	}
	_, err = tokProvider.GetAccessToken(context.Background(), accGemOAuth)
	require.ErrorIs(t, err, ErrProxyNotFound)

	// OpenAIGatewayService.ForwardDeepSeekMedia must fail closed on missing proxy.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, DeepSeekToolsPathASR, strings.NewReader(`{}`))
	dsSvc := &OpenAIGatewayService{httpUpstream: upstream}
	accDS := &Account{
		ID:       803,
		Platform: PlatformDeepseek,
		Type:     AccountTypeAPIKey,
		ProxyID:  &proxyID,
		Credentials: map[string]any{
			"api_key":  "ds-key",
			"base_url": "https://api.deepseek.com",
		},
	}
	_, err = dsSvc.ForwardDeepSeekMedia(context.Background(), c, accDS, DeepSeekToolsPathASR, DeepSeekToolsLabelASR, []byte(`{}`))
	require.ErrorIs(t, err, ErrProxyNotFound)
	require.Equal(t, 0, upstream.calls)
}

func TestP0_6_ContentTypeClamping(t *testing.T) {
	require.Equal(t, "text/event-stream; charset=utf-8", resolvePassthroughSSEContentType(http.Header{"Content-Type": {"text/html; charset=utf-8"}}))
	require.Equal(t, "text/event-stream; charset=utf-8", resolvePassthroughSSEContentType(http.Header{"Content-Type": {"text/event-stream\r\nX-Evil: 1"}}))
	require.Equal(t, "text/event-stream", resolvePassthroughSSEContentType(http.Header{"Content-Type": {"text/event-stream"}}))

	require.Equal(t, "audio/mpeg", resolveDeepSeekMediaStreamContentType(DeepSeekToolsPathTTS, http.Header{"Content-Type": {"text/html"}}))
	require.Equal(t, "audio/wav", resolveDeepSeekMediaStreamContentType(DeepSeekToolsPathTTS, http.Header{"Content-Type": {"audio/wav"}}))
	require.Equal(t, "application/json", resolveDeepSeekMediaStreamContentType(DeepSeekToolsPathOCR, http.Header{"Content-Type": {"image/svg+xml"}}))
	require.Equal(t, "text/event-stream", resolveDeepSeekMediaStreamContentType(DeepSeekToolsPathOCR, http.Header{"Content-Type": {"text/event-stream"}}))
}

func TestP0_6_AdminProxyQualityAllowsMainSitePrivateProxyAndBlocksPrivateTarget(t *testing.T) {
	hits := 0
	privateProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer privateProxy.Close()

	// Main-site allow_private_hosts=true permits private proxy hop for public targets,
	// while still blocking private/loopback targets and redirects.
	mainSvc := &adminServiceImpl{
		cfg: &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
			},
		},
	}
	client, err := mainSvc.newProxyQualityHTTPClient(context.Background(), privateProxy.URL)
	require.NoError(t, err)
	require.ErrorIs(t, client.CheckRedirect(nil, nil), http.ErrUseLastResponse)

	pubReq, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/public", nil)
	require.NoError(t, err)
	resp, err := client.Do(pubReq)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, 1, hits)

	privReq, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:9999/internal", nil)
	require.NoError(t, err)
	_, err = client.Do(privReq)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, 1, hits)

	// HTTPUpstreamPublicHostsOnly overrides AllowPrivateHosts and blocks the private proxy hop.
	publicOnlyClient, err := mainSvc.newProxyQualityHTTPClient(WithHTTPUpstreamPublicHostsOnly(context.Background()), privateProxy.URL)
	require.NoError(t, err)
	_, err = publicOnlyClient.Do(pubReq)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, 1, hits)

	// AllowPrivateHosts=false blocks the private proxy hop.
	strictSvc := &adminServiceImpl{
		cfg: &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: false},
			},
		},
	}
	strictClient, err := strictSvc.newProxyQualityHTTPClient(context.Background(), privateProxy.URL)
	require.NoError(t, err)
	_, err = strictClient.Do(pubReq)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.Equal(t, 1, hits)
}

func TestP0_6_GeminiOAuthDriveAllowPrivateProxyPolicy(t *testing.T) {
	driveStub := &p0RecordingDriveClient{}
	mainSvc := NewGeminiOAuthService(nil, nil, nil, driveStub, &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	})

	// 1. Main-site account with AllowPrivateHosts=true -> AllowPrivateProxy=true.
	mainAcc := &Account{
		ID:       510,
		Platform: PlatformGemini,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"oauth_type":   "google_one",
			"access_token": "tok-main",
		},
	}
	_, _, _, err := mainSvc.RefreshAccountGoogleOneTier(context.Background(), mainAcc)
	require.NoError(t, err)

	// 2. Subsite account (SubsiteID != nil) -> AllowPrivateProxy=false even when main site allows private hosts.
	subID := int64(12)
	subAcc := &Account{
		ID:        511,
		SubsiteID: &subID,
		Platform:  PlatformGemini,
		Type:      AccountTypeOAuth,
		Credentials: map[string]any{
			"oauth_type":   "google_one",
			"access_token": "tok-sub",
		},
	}
	_, _, _, err = mainSvc.RefreshAccountGoogleOneTier(context.Background(), subAcc)
	require.NoError(t, err)

	// 3. Explicit HTTPUpstreamPublicHostsOnly(ctx) -> AllowPrivateProxy=false.
	_, _, err = mainSvc.FetchGoogleOneTier(WithHTTPUpstreamPublicHostsOnly(context.Background()), "tok-pub", "")
	require.NoError(t, err)

	// 4. AllowPrivateHosts=false -> AllowPrivateProxy=false.
	strictSvc := NewGeminiOAuthService(nil, nil, nil, driveStub, &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: false},
		},
	})
	_, _, err = strictSvc.FetchGoogleOneTier(context.Background(), "tok-strict", "")
	require.NoError(t, err)

	require.Equal(t, []bool{true, false, false, false}, driveStub.allowPrivateFlags)
}

func TestP0_6_SyncUpstreamModelCatalogResolvesProxyFromRepo(t *testing.T) {
	proxyID := int64(77)
	proxyRepo := &p0StubProxyRepo{
		proxies: map[int64]*Proxy{
			proxyID: {ID: proxyID, Protocol: "http", Host: "proxy.example.com", Port: 8080},
		},
	}
	upstream := &p0SecurityRecordingUpstream{
		respBody: `{"data":[{"id":"gpt-5"}]}`,
	}
	svc := &AccountTestService{
		cfg:          &config.Config{},
		httpUpstream: upstream,
		geminiTokenProvider: &GeminiTokenProvider{
			geminiOAuthService: &GeminiOAuthService{proxyRepo: proxyRepo},
		},
	}
	acc := &Account{
		ID:       610,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		ProxyID:  &proxyID, // Proxy == nil, must resolve via proxyRepo
		Credentials: map[string]any{
			"api_key":  "openai-test-key",
			"base_url": "https://api.example.com",
		},
	}
	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), acc)
	require.NoError(t, err)
	require.Contains(t, catalog.Models, "gpt-5")
	require.GreaterOrEqual(t, upstream.calls, 1)
	require.Equal(t, "http://proxy.example.com:8080", upstream.proxies[0])
	callsAfterFirst := upstream.calls

	// Unknown ProxyID must still fail closed before calling upstream.
	missingID := int64(999)
	accMissing := &Account{
		ID:       611,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		ProxyID:  &missingID,
		Credentials: map[string]any{
			"api_key":  "openai-test-key",
			"base_url": "https://api.example.com",
		},
	}
	_, err = svc.SyncUpstreamModelCatalog(context.Background(), accMissing)
	require.Error(t, err)
	require.Equal(t, callsAfterFirst, upstream.calls)
}

// --- P1-V06 Regression Tests ---

func TestP1_V06_NewAPIBalanceCacheAndSiteGatesTenantProxyIsolation(t *testing.T) {
	sub1 := int64(1)
	sub2 := int64(2)
	p1 := int64(10)
	p2 := int64(20)
	base := "https://shared-relay.example.invalid"

	accMain := &Account{ID: 901, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Credentials: map[string]any{"base_url": base, "api_key": "k-main"}}
	accSub1 := &Account{ID: 902, SubsiteID: &sub1, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Credentials: map[string]any{"base_url": base, "api_key": "k-sub1"}}
	accSub2 := &Account{ID: 903, SubsiteID: &sub2, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Credentials: map[string]any{"base_url": base, "api_key": "k-sub2"}}
	accSub1P1 := &Account{ID: 904, SubsiteID: &sub1, ProxyID: &p1, Proxy: &Proxy{ID: p1, Protocol: "http", Host: "p1.example.invalid", Port: 8080, SubsiteID: &sub1}, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Credentials: map[string]any{"base_url": base, "api_key": "k-p1"}}
	accSub1P2 := &Account{ID: 905, SubsiteID: &sub1, ProxyID: &p2, Proxy: &Proxy{ID: p2, Protocol: "http", Host: "p2.example.invalid", Port: 8080, SubsiteID: &sub1}, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Credentials: map[string]any{"base_url": base, "api_key": "k-p2"}}

	// siteGates keys must be isolated across subsites and across proxies.
	siteKeys := map[string]struct{}{
		upstreamProbeSiteKey(accMain):   {},
		upstreamProbeSiteKey(accSub1):   {},
		upstreamProbeSiteKey(accSub2):   {},
		upstreamProbeSiteKey(accSub1P1): {},
		upstreamProbeSiteKey(accSub1P2): {},
	}
	require.Len(t, siteKeys, 5)

	// Subsite 1 hitting 429 on New API balanceCache must NOT starve main site or subsite 2.
	var calls atomic.Int32
	upstream := &upstreamKindRouteStub{
		routes: map[string]upstreamKindRoute{
			upstreamNewAPIUsagePath: {status: http.StatusOK, body: `{"code":true,"data":{"object":"token_usage","total_available":500000}}`},
		},
	}
	probe := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, upstream, &upstreamBillingProbeSettingRepo{})
	now := time.Date(2026, time.December, 15, 10, 0, 0, 0, time.UTC)
	probe.now = func() time.Time { return now }

	// Seed subsite 1's bucket as rate-limited for 10m.
	item1 := probe.balanceCache.checkout(upstreamNewAPIBalanceCacheKey(accSub1, "", base), now)
	item1.read.mu.Lock()
	item1.read.next = now.Add(10 * time.Minute)
	item1.read.mu.Unlock()
	probe.balanceCache.checkin(item1, now.Add(10*time.Minute), now)

	// Subsite 1 is rate-limited, while main site and subsite 2 succeed independently.
	resSub1 := probe.fetchNewAPIBalance(context.Background(), accSub1, upstreamBillingProbeTarget{apiKey: "k-sub1"}, base)
	require.Equal(t, "rate_limited", resSub1.failure)

	resMain := probe.fetchNewAPIBalance(context.Background(), accMain, upstreamBillingProbeTarget{apiKey: "k-main"}, base)
	require.Equal(t, http.StatusOK, resMain.statusCode)
	calls.Add(1)

	resSub2 := probe.fetchNewAPIBalance(context.Background(), accSub2, upstreamBillingProbeTarget{apiKey: "k-sub2"}, base)
	require.Equal(t, http.StatusOK, resSub2.statusCode)
	calls.Add(1)
	require.Equal(t, int32(2), calls.Load())
	require.Len(t, upstream.requested(), 2)
}

func TestP1_V06_RetryAfterCappedAndBalanceCacheEvictsOverCap(t *testing.T) {
	now := time.Date(2026, time.December, 15, 10, 0, 0, 0, time.UTC)

	// Huge numeric Retry-After (including values that would overflow int64 duration if multiplied directly).
	require.Equal(t, upstreamBillingProbeMaxRetryAfter, retryAfter(http.Header{"Retry-After": {"999999999999"}}, now))
	require.Equal(t, upstreamBillingProbeMaxRetryAfter, retryAfter(http.Header{"Retry-After": {"86400"}}, now))
	require.Equal(t, 120*time.Second, retryAfter(http.Header{"Retry-After": {"120"}}, now))
	// Far-future HTTP-date must also be capped at 15m.
	require.Equal(t, upstreamBillingProbeMaxRetryAfter, retryAfter(http.Header{"Retry-After": {"Wed, 21 Oct 2099 07:28:00 GMT"}}, now))

	// boundedNewAPIBalanceCache must evict oldest idle entries when exceeding maxEntries
	// even if all entries carry unexpired future pacing deadlines.
	cache := boundedNewAPIBalanceCache{maxEntries: 8, idleTTL: 30 * time.Minute}
	for i := 0; i < 25; i++ {
		site := "subsite:1|direct|https://relay-" + string(rune('a'+i)) + ".example.invalid"
		item := cache.checkout(site, now.Add(time.Duration(i)*time.Second))
		cache.checkin(item, now.Add(15*time.Minute), now.Add(time.Duration(i)*time.Second))
		require.LessOrEqual(t, cache.Len(), 8)
	}
	require.Equal(t, 8, cache.Len())
}
