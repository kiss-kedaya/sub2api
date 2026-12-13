//go:build unit

package handler

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type settingHandlerPublicRepoStub struct {
	values map[string]string
}

func (s *settingHandlerPublicRepoStub) Get(ctx context.Context, key string) (*service.Setting, error) {
	panic("unexpected Get call")
}

func (s *settingHandlerPublicRepoStub) GetValue(ctx context.Context, key string) (string, error) {
	panic("unexpected GetValue call")
}

func (s *settingHandlerPublicRepoStub) Set(ctx context.Context, key, value string) error {
	panic("unexpected Set call")
}

func (s *settingHandlerPublicRepoStub) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			out[key] = value
		}
	}
	return out, nil
}

func (s *settingHandlerPublicRepoStub) SetMultiple(ctx context.Context, settings map[string]string) error {
	panic("unexpected SetMultiple call")
}

func (s *settingHandlerPublicRepoStub) GetAll(ctx context.Context) (map[string]string, error) {
	panic("unexpected GetAll call")
}

func (s *settingHandlerPublicRepoStub) Delete(ctx context.Context, key string) error {
	panic("unexpected Delete call")
}

func TestSettingHandler_GetPublicSettings_ExposesForceEmailOnThirdPartySignup(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &settingHandlerPublicRepoStub{
		values: map[string]string{
			service.SettingKeyForceEmailOnThirdPartySignup: "true",
		},
	}
	h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), "test-version")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)

	h.GetPublicSettings(c)

	require.Equal(t, http.StatusOK, recorder.Code)

	var resp struct {
		Code int `json:"code"`
		Data struct {
			ForceEmailOnThirdPartySignup bool `json:"force_email_on_third_party_signup"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.True(t, resp.Data.ForceEmailOnThirdPartySignup)
}

func TestSettingHandler_GetPublicSettings_ExposesIssue953FeatureToggles(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. Default values (unset in DB) must all be true for backwards compatibility.
	defaultHandler := NewSettingHandler(service.NewSettingService(&settingHandlerPublicRepoStub{values: map[string]string{}}, &config.Config{}), "test-version")
	recDefault := httptest.NewRecorder()
	cDefault, _ := gin.CreateTestContext(recDefault)
	cDefault.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	defaultHandler.GetPublicSettings(cDefault)
	require.Equal(t, http.StatusOK, recDefault.Code)

	var defaultResp struct {
		Code int `json:"code"`
		Data struct {
			AIToolsEnabled                  bool `json:"ai_tools_enabled"`
			PersonalAPIKeyEnabled           bool `json:"personal_api_key_enabled"`
			APIKeyCreateVerificationEnabled bool `json:"api_key_create_verification_enabled"`
			BarkNotifyEnabled               bool `json:"bark_notify_enabled"`
			FeishuNotifyEnabled             bool `json:"feishu_notify_enabled"`
			WeComNotifyEnabled              bool `json:"wecom_notify_enabled"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recDefault.Body.Bytes(), &defaultResp))
	require.Equal(t, 0, defaultResp.Code)
	require.True(t, defaultResp.Data.AIToolsEnabled)
	require.True(t, defaultResp.Data.PersonalAPIKeyEnabled)
	require.True(t, defaultResp.Data.APIKeyCreateVerificationEnabled)
	require.True(t, defaultResp.Data.BarkNotifyEnabled)
	require.True(t, defaultResp.Data.FeishuNotifyEnabled)
	require.True(t, defaultResp.Data.WeComNotifyEnabled)

	// 2. Explicitly disabled settings propagate to public settings.
	disabledRepo := &settingHandlerPublicRepoStub{
		values: map[string]string{
			service.SettingKeyAIToolsEnabled:                  "false",
			service.SettingKeyPersonalAPIKeyEnabled:           "false",
			service.SettingKeyAPIKeyCreateVerificationEnabled: "false",
			service.SettingKeyBarkNotifyEnabled:               "false",
			service.SettingKeyFeishuNotifyEnabled:             "false",
			service.SettingKeyWeComNotifyEnabled:              "false",
		},
	}
	disabledHandler := NewSettingHandler(service.NewSettingService(disabledRepo, &config.Config{}), "test-version")
	recDisabled := httptest.NewRecorder()
	cDisabled, _ := gin.CreateTestContext(recDisabled)
	cDisabled.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	disabledHandler.GetPublicSettings(cDisabled)
	require.Equal(t, http.StatusOK, recDisabled.Code)

	var disabledResp struct {
		Code int `json:"code"`
		Data struct {
			AIToolsEnabled                  bool `json:"ai_tools_enabled"`
			PersonalAPIKeyEnabled           bool `json:"personal_api_key_enabled"`
			APIKeyCreateVerificationEnabled bool `json:"api_key_create_verification_enabled"`
			BarkNotifyEnabled               bool `json:"bark_notify_enabled"`
			FeishuNotifyEnabled             bool `json:"feishu_notify_enabled"`
			WeComNotifyEnabled              bool `json:"wecom_notify_enabled"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recDisabled.Body.Bytes(), &disabledResp))
	require.Equal(t, 0, disabledResp.Code)
	require.False(t, disabledResp.Data.AIToolsEnabled)
	require.False(t, disabledResp.Data.PersonalAPIKeyEnabled)
	require.False(t, disabledResp.Data.APIKeyCreateVerificationEnabled)
	require.False(t, disabledResp.Data.BarkNotifyEnabled)
	require.False(t, disabledResp.Data.FeishuNotifyEnabled)
	require.False(t, disabledResp.Data.WeComNotifyEnabled)
}

func TestSettingHandler_GetPublicSettings_ExposesTencentCaptchaConfiguration(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &settingHandlerPublicRepoStub{
		values: map[string]string{
			service.SettingKeyTencentCaptchaEnabled: "true",
			service.SettingKeyTencentCaptchaAppID:   "123456789",
			service.SettingKeyTencentCaptchaRegion:  captcha.TencentCaptchaRegionINTL,
		},
	}
	h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), "test-version")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)

	h.GetPublicSettings(c)

	require.Equal(t, http.StatusOK, recorder.Code)

	var resp struct {
		Code int `json:"code"`
		Data struct {
			TencentCaptchaEnabled bool   `json:"tencent_captcha_enabled"`
			TencentCaptchaAppID   string `json:"tencent_captcha_app_id"`
			TencentCaptchaRegion  string `json:"tencent_captcha_region"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.True(t, resp.Data.TencentCaptchaEnabled)
	require.Equal(t, "123456789", resp.Data.TencentCaptchaAppID)
	require.Equal(t, captcha.TencentCaptchaRegionINTL, resp.Data.TencentCaptchaRegion)
}

func TestSettingHandler_GetPublicSettings_ExposesWeChatOAuthModeCapabilities(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewSettingHandler(service.NewSettingService(&settingHandlerPublicRepoStub{
		values: map[string]string{
			service.SettingKeyWeChatConnectEnabled:             "true",
			service.SettingKeyWeChatConnectAppID:               "wx-mp-app",
			service.SettingKeyWeChatConnectAppSecret:           "wx-mp-secret",
			service.SettingKeyWeChatConnectMode:                "mp",
			service.SettingKeyWeChatConnectScopes:              "snsapi_base",
			service.SettingKeyWeChatConnectOpenEnabled:         "true",
			service.SettingKeyWeChatConnectMPEnabled:           "true",
			service.SettingKeyWeChatConnectRedirectURL:         "https://api.example.com/api/v1/auth/oauth/wechat/callback",
			service.SettingKeyWeChatConnectFrontendRedirectURL: "/auth/wechat/callback",
		},
	}, &config.Config{}), "test-version")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)

	h.GetPublicSettings(c)

	require.Equal(t, http.StatusOK, recorder.Code)

	var resp struct {
		Code int `json:"code"`
		Data struct {
			WeChatOAuthEnabled     bool `json:"wechat_oauth_enabled"`
			WeChatOAuthOpenEnabled bool `json:"wechat_oauth_open_enabled"`
			WeChatOAuthMPEnabled   bool `json:"wechat_oauth_mp_enabled"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.True(t, resp.Data.WeChatOAuthEnabled)
	require.True(t, resp.Data.WeChatOAuthOpenEnabled)
	require.True(t, resp.Data.WeChatOAuthMPEnabled)
}

func TestSettingHandler_PublicCodexVersionMatchesGateway(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := NewSettingHandler(service.NewSettingService(&settingHandlerPublicRepoStub{}, &config.Config{}), "test-version")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	h.GetPublicSettings(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	var resp struct {
		Data struct {
			Version      string `json:"version"`
			CodexVersion string `json:"codex_client_version"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, "test-version", resp.Data.Version)
	require.NotEmpty(t, resp.Data.CodexVersion)
	require.Equal(t, service.CodexCanonicalClientVersion(), resp.Data.CodexVersion)
}

// A login page that remounts on every redirect must not be able to re-download the
// public settings payload (100 KB+) once per mount: an uncached, rate-limited
// response turned into thousands of requests per second. The endpoint is public and
// read-only, so it carries a short shared-cache directive.
func TestSettingHandler_GetPublicSettings_AllowsShortSharedCache(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &settingHandlerPublicRepoStub{values: map[string]string{}}
	h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), "test-version")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)

	h.GetPublicSettings(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "public, max-age=30", recorder.Header().Get("Cache-Control"))
}

// The entry HTML carries window.__APP_CONFIG__ and the browser compares its
// version against /settings/public to notice that its page is out of date. The
// embedded copy used to be "" in production because nothing ever told the
// settings service which release it belongs to, which silently disabled that
// check. The wire provider is the one place that has both the service and the
// build version.
func TestProvideSettingHandler_EmbeddedConfigCarriesBuildVersion(t *testing.T) {
	repo := &settingHandlerPublicRepoStub{values: map[string]string{}}
	settings := service.NewSettingService(repo, &config.Config{})

	h := ProvideSettingHandler(settings, BuildInfo{Version: "9.8.7"}, nil, nil)
	require.NotNil(t, h)

	payload, err := settings.GetPublicSettingsForInjection(context.Background())
	require.NoError(t, err)
	injected, ok := payload.(*service.PublicSettingsInjectionPayload)
	require.True(t, ok, "unexpected payload type %T", payload)
	require.Equal(t, "9.8.7", injected.Version)

	// ...and it is the same value /settings/public reports, so the two can be compared.
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	h.GetPublicSettings(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	var resp struct {
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, injected.Version, resp.Data.Version)
}

func TestProvideSettingHandler_ToleratesMissingSettingsService(t *testing.T) {
	require.NotPanics(t, func() { ProvideSettingHandler(nil, BuildInfo{Version: "9.8.7"}, nil, nil) })
}

type versionedSettingRepoStub struct {
	mu      sync.RWMutex
	values  map[string]string
	version atomic.Uint64
	reads   atomic.Int64
}

func (s *versionedSettingRepoStub) CacheVersion() uint64 { return s.version.Load() }

func (s *versionedSettingRepoStub) setValue(key, value string) {
	s.mu.Lock()
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[key] = value
	s.version.Add(1)
	s.mu.Unlock()
}

func (s *versionedSettingRepoStub) Get(context.Context, string) (*service.Setting, error) {
	panic("unexpected Get call")
}

func (s *versionedSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	s.reads.Add(1)
	s.mu.RLock()
	v, ok := s.values[key]
	s.mu.RUnlock()
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}

func (s *versionedSettingRepoStub) Set(_ context.Context, key, value string) error {
	s.setValue(key, value)
	return nil
}

func (s *versionedSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	s.reads.Add(1)
	s.mu.RLock()
	out := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			out[key] = value
		}
	}
	s.mu.RUnlock()
	return out, nil
}

func (s *versionedSettingRepoStub) SetMultiple(context.Context, map[string]string) error {
	panic("unexpected SetMultiple call")
}

func (s *versionedSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	panic("unexpected GetAll call")
}

func (s *versionedSettingRepoStub) Delete(context.Context, string) error {
	panic("unexpected Delete call")
}

func gunzipBytes(t *testing.T, compressed []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(compressed))
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return out
}

func TestSettingHandler_GetPublicSettings_TenantIsolationETag304GzipAndInvalidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	largeAgreement := `[{"id":"terms","title":"Main Terms","content_md":"` + strings.Repeat("Main Legal Text ", 500) + `"}]`
	repo := &versionedSettingRepoStub{
		values: map[string]string{
			service.SettingKeySiteName:                "Main Secret Brand",
			service.SettingKeyAPIBaseURL:              "https://api.main.example.test/v1",
			service.SettingKeyDocURL:                  "https://docs.main.example.test",
			service.SettingKeyLoginAgreementEnabled:   "true",
			service.SettingKeyLoginAgreementDocuments: largeAgreement,
			service.SettingKeyTurnstileEnabled:        "true",
			service.SettingKeyTurnstileSiteKey:        "main-turnstile-key",
		},
	}
	h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), "2.4.39")
	fixedNow := time.Date(2026, time.December, 7, 10, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return fixedNow }

	req := func(tenant *service.SubsiteTenant, acceptEnc, ifNoneMatch string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
		if acceptEnc != "" {
			r.Header.Set("Accept-Encoding", acceptEnc)
		}
		if ifNoneMatch != "" {
			r.Header.Set("If-None-Match", ifNoneMatch)
		}
		if tenant != nil {
			r = r.WithContext(service.WithSubsiteTenant(r.Context(), tenant))
		}
		c.Request = r
		h.GetPublicSettings(c)
		return w
	}

	// 1. Main site cold raw request -> 200 OK with ETag, Cache-Control, Vary: Host, Accept-Encoding.
	wMainRaw := req(nil, "", "")
	require.Equal(t, http.StatusOK, wMainRaw.Code)
	require.Equal(t, "public, max-age=30", wMainRaw.Header().Get("Cache-Control"))
	varyHeader := strings.Join(wMainRaw.Header().Values("Vary"), ", ")
	require.Contains(t, varyHeader, "Host")
	require.Contains(t, varyHeader, "Accept-Encoding")
	require.Empty(t, wMainRaw.Header().Get("Content-Encoding"))
	rawETag := wMainRaw.Header().Get("ETag")
	require.NotEmpty(t, rawETag)
	require.Equal(t, int64(1), repo.reads.Load())

	// 2. Warm hit with Accept-Encoding: gzip -> 0 DB reads, valid gzip round-trip, distinct gzip ETag!
	wMainGzip := req(nil, "deflate, gzip", "")
	require.Equal(t, http.StatusOK, wMainGzip.Code)
	require.Equal(t, "gzip", wMainGzip.Header().Get("Content-Encoding"))
	gzipETag := wMainGzip.Header().Get("ETag")
	require.NotEmpty(t, gzipETag)
	require.NotEqual(t, rawETag, gzipETag, "raw and gzip representations must carry distinct ETags")
	require.Equal(t, wMainRaw.Body.Bytes(), gunzipBytes(t, wMainGzip.Body.Bytes()))
	require.Less(t, wMainGzip.Body.Len(), wMainRaw.Body.Len()/3, "gzip payload should compress dramatically")
	require.Equal(t, int64(1), repo.reads.Load(), "warm gzip hit must not query repository")

	// 3. If-None-Match -> 304 Not Modified (both exact & weak ETag); mismatched encoding ETag returns 200.
	w304Raw := req(nil, "", rawETag)
	require.Equal(t, http.StatusNotModified, w304Raw.Code)
	require.Empty(t, w304Raw.Body.Bytes())

	w304Weak := req(nil, "", "W/"+rawETag)
	require.Equal(t, http.StatusNotModified, w304Weak.Code)

	w304Gzip := req(nil, "gzip", gzipETag)
	require.Equal(t, http.StatusNotModified, w304Gzip.Code)
	require.Empty(t, w304Gzip.Body.Bytes())

	wEncodingMismatch := req(nil, "gzip", rawETag)
	require.Equal(t, http.StatusOK, wEncodingMismatch.Code, "raw ETag must not falsely match gzip representation")
	require.Equal(t, "gzip", wEncodingMismatch.Header().Get("Content-Encoding"))

	// 4. Accept-Encoding: gzip;q=0 must NOT return gzip.
	wQZero := req(nil, "gzip;q=0, identity", "")
	require.Equal(t, http.StatusOK, wQZero.Code)
	require.Empty(t, wQZero.Header().Get("Content-Encoding"))
	require.Equal(t, rawETag, wQZero.Header().Get("ETag"))

	// 5. Strict white-label tenant isolation: Subsite A & Subsite B never receive main snapshot or each other's.
	subA := &service.SubsiteTenant{
		ID: 101, Status: service.SubsiteStatusActive, Domain: "a.sub.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		SiteName: "Subsite Alpha", FooterText: "Alpha Footer",
	}
	subB := &service.SubsiteTenant{
		ID: 102, Status: service.SubsiteStatusActive, Domain: "b.sub.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		SiteName: "", FooterText: "Beta Footer", // blank SiteName must fall back to subsite domain, NEVER main brand
	}

	wSubA := req(subA, "", "")
	require.Equal(t, http.StatusOK, wSubA.Code)
	require.NotContains(t, wSubA.Body.String(), "Main Secret Brand")
	require.NotContains(t, wSubA.Body.String(), "Main Legal Text")
	require.NotContains(t, wSubA.Body.String(), "docs.main.example.test")
	require.NotContains(t, wSubA.Body.String(), "2.4.39")
	require.Contains(t, wSubA.Body.String(), "Subsite Alpha")
	require.Contains(t, wSubA.Body.String(), "https://a.sub.example.test/v1")

	wSubB := req(subB, "", "")
	require.Equal(t, http.StatusOK, wSubB.Code)
	require.NotContains(t, wSubB.Body.String(), "Subsite Alpha")
	require.NotContains(t, wSubB.Body.String(), "Main Secret Brand")
	require.Contains(t, wSubB.Body.String(), `"site_name":"b.sub.example.test"`)

	// Warm hit for Subsite A does 0 extra DB reads; editing Subsite A brand immediately misses cache!
	readsBeforeSubAHit := repo.reads.Load()
	wSubAHit := req(subA, "gzip", "")
	require.Equal(t, http.StatusOK, wSubAHit.Code)
	require.Equal(t, readsBeforeSubAHit, repo.reads.Load())
	require.Contains(t, string(gunzipBytes(t, wSubAHit.Body.Bytes())), "Subsite Alpha")

	subARenamed := *subA
	subARenamed.SiteName = "Subsite Alpha V2"
	wSubAV2 := req(&subARenamed, "", "")
	require.Equal(t, http.StatusOK, wSubAV2.Code)
	require.Contains(t, wSubAV2.Body.String(), "Subsite Alpha V2")

	// 6. Platform setting write bumps repoVersion -> immediate invalidation (0 stale reads).
	repo.setValue(service.SettingKeySiteName, "Main Brand V2")
	wMainV2 := req(nil, "", rawETag)
	require.Equal(t, http.StatusOK, wMainV2.Code)
	require.Contains(t, wMainV2.Body.String(), "Main Brand V2")
	require.NotEqual(t, rawETag, wMainV2.Header().Get("ETag"))

	// 7. Raw ContactURL (including leading/trailing spaces) must not collide in publicCache.
	subContactRaw1 := &service.SubsiteTenant{
		ID: 103, Status: service.SubsiteStatusActive, Domain: "c.sub.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		SiteName: "Sub C", ContactURL: "https://support.c.test",
	}
	subContactRaw2 := *subContactRaw1
	subContactRaw2.ContactURL = "  https://support.c.test  "

	wContact1 := req(subContactRaw1, "", "")
	require.Equal(t, http.StatusOK, wContact1.Code)
	require.Contains(t, wContact1.Body.String(), `"site_contact_url":"https://support.c.test"`)

	wContact2 := req(&subContactRaw2, "", "")
	require.Equal(t, http.StatusOK, wContact2.Code)
	require.Contains(t, wContact2.Body.String(), `"site_contact_url":"  https://support.c.test  "`)
}

type toggleSubsiteSecurityRepoStub struct {
	mu  sync.RWMutex
	cfg *service.SubsiteSecurityConfig
	err error
}

func (s *toggleSubsiteSecurityRepoStub) GetBySubsiteID(_ context.Context, _ int64) (*service.SubsiteSecurityConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.err != nil {
		return nil, s.err
	}
	return service.CloneSubsiteSecurityConfig(s.cfg), nil
}

func (s *toggleSubsiteSecurityRepoStub) Upsert(_ context.Context, cfg *service.SubsiteSecurityConfig) error {
	s.mu.Lock()
	s.cfg = service.CloneSubsiteSecurityConfig(cfg)
	s.mu.Unlock()
	return nil
}

func (s *toggleSubsiteSecurityRepoStub) AdminResetOrDisable(_ context.Context, _, _ int64, _, _, _ string) (*service.SubsiteSecurityConfig, error) {
	return s.GetBySubsiteID(context.Background(), 0)
}

type toggleSubsiteSecurityVersionStoreStub struct {
	mu      sync.RWMutex
	version string
	fail    bool
}

func (s *toggleSubsiteSecurityVersionStoreStub) GetVersion(_ context.Context, _ int64) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.fail {
		return "", false
	}
	return s.version, true
}

func (s *toggleSubsiteSecurityVersionStoreStub) BumpVersion(_ context.Context, _ int64) error {
	s.mu.Lock()
	s.version += "+1"
	s.mu.Unlock()
	return nil
}

func TestSettingHandler_GetPublicSettings_SubsiteSecurityDegradedNoStoreAndVersionStoreFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &versionedSettingRepoStub{
		values: map[string]string{
			service.SettingKeySiteName:             "Main Brand",
			service.SettingKeyEmailVerifyEnabled:   "true",
			service.SettingKeyPasswordResetEnabled: "true",
		},
	}
	secRepo := &toggleSubsiteSecurityRepoStub{
		cfg: &service.SubsiteSecurityConfig{
			SubsiteID:       201,
			CaptchaProvider: service.SubsiteCaptchaProviderTurnstile,
			CaptchaPublic: service.SubsiteCaptchaPublicConfig{
				TurnstileSiteKey: "sub201-turnstile-key",
			},
			OAuthConfigs: map[string]service.SubsiteOAuthProviderConfig{},
			OAuthSecrets: map[string]service.SubsiteOAuthProviderSecret{},
		},
	}
	verStore := &toggleSubsiteSecurityVersionStoreStub{version: "1"}
	secSvc := service.NewSubsiteSecurityService(secRepo, nil, nil, nil, nil)
	secSvc.SetVersionStore(verStore)

	settingSvc := service.NewSettingService(repo, &config.Config{})
	settingSvc.SetSubsiteSecurityReader(secSvc)
	h := NewSettingHandler(settingSvc, "2.4.39")

	tenant := &service.SubsiteTenant{
		ID: 201, Status: service.SubsiteStatusActive, Domain: "sec201.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		SiteName: "Sec 201",
	}

	call := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
		r = r.WithContext(service.WithSubsiteTenant(r.Context(), tenant))
		c.Request = r
		h.GetPublicSettings(c)
		return w
	}

	// 1. Healthy subsite security -> cached with public, max-age=30.
	w1 := call()
	require.Equal(t, http.StatusOK, w1.Code)
	require.Equal(t, "public, max-age=30", w1.Header().Get("Cache-Control"))
	require.Contains(t, w1.Body.String(), `"turnstile_enabled":true`)
	require.Contains(t, w1.Body.String(), `"turnstile_site_key":"sub201-turnstile-key"`)
	readsAfterWarm := repo.reads.Load()

	w1Hit := call()
	require.Equal(t, http.StatusOK, w1Hit.Code)
	require.Equal(t, readsAfterWarm, repo.reads.Load(), "warm subsite public settings hit must not query repo")

	// 2. Redis versionStore failure -> PublicSettingsCacheToken returns cacheable=false, bypassing publicCache.
	verStore.mu.Lock()
	verStore.fail = true
	verStore.mu.Unlock()

	_, _, cacheable := settingSvc.PublicSettingsCacheToken(service.WithSubsiteTenant(context.Background(), tenant))
	require.False(t, cacheable, "Redis versionStore outage must fail closed to uncached")

	wRedisDown := call()
	require.Equal(t, http.StatusOK, wRedisDown.Code)
	require.Greater(t, repo.reads.Load(), readsAfterWarm, "Redis outage must bypass local snapshot cache")

	// 3. Restore versionStore and bump version; inject transient DB error in GetPublicSecurity.
	// Response fails closed, emits Cache-Control: no-store, and MUST NOT cache degraded state!
	verStore.mu.Lock()
	verStore.fail = false
	verStore.version = "2"
	verStore.mu.Unlock()
	secSvc.InvalidateLocalCache()
	secRepo.mu.Lock()
	secRepo.err = errors.New("subsite security db timeout")
	secRepo.mu.Unlock()

	wDegraded := call()
	require.Equal(t, http.StatusOK, wDegraded.Code)
	require.Equal(t, "no-store", wDegraded.Header().Get("Cache-Control"))
	require.Contains(t, wDegraded.Body.String(), `"turnstile_enabled":false`)
	require.Contains(t, wDegraded.Body.String(), `"password_reset_enabled":false`)

	// Clear DB error without bumping version -> immediate next request MUST NOT serve cached degraded payload!
	secRepo.mu.Lock()
	secRepo.err = nil
	secRepo.mu.Unlock()

	wRecovered := call()
	require.Equal(t, http.StatusOK, wRecovered.Code)
	require.Equal(t, "public, max-age=30", wRecovered.Header().Get("Cache-Control"))
	require.Contains(t, wRecovered.Body.String(), `"turnstile_enabled":true`)
	require.Contains(t, wRecovered.Body.String(), `"turnstile_site_key":"sub201-turnstile-key"`)
}

func TestClientAcceptsGzipAndIfNoneMatch_RFC9110EdgeCases(t *testing.T) {
	t.Parallel()

	gzipCases := []struct {
		name    string
		headers []string
		want    bool
	}{
		{name: "empty", headers: nil, want: false},
		{name: "wildcard", headers: []string{"*"}, want: true},
		{name: "wildcard_with_q", headers: []string{"br, *;q=0.5"}, want: true},
		{name: "wildcard_q_zero", headers: []string{"*;q=0"}, want: false},
		{name: "explicit_gzip_q0_overrides_wildcard", headers: []string{"gzip;q=0, *;q=1"}, want: false},
		{name: "multiline_wildcard_then_gzip_q0", headers: []string{"*;q=1", "gzip;q=0"}, want: false},
		{name: "multiline_deflate_then_gzip", headers: []string{"deflate, br", "gzip"}, want: true},
		{name: "invalid_q_alpha", headers: []string{"gzip;q=abc"}, want: false},
		{name: "invalid_q_nan", headers: []string{"gzip;q=NaN"}, want: false},
		{name: "invalid_q_inf", headers: []string{"gzip;q=Inf"}, want: false},
		{name: "invalid_q_negative", headers: []string{"gzip;q=-0.1"}, want: false},
		{name: "invalid_q_above_one", headers: []string{"gzip;q=1.5"}, want: false},
		{name: "invalid_wildcard_q", headers: []string{"*;q=abc"}, want: false},
		{name: "x_gzip_valid", headers: []string{"x-gzip;q=0.8"}, want: true},
	}
	for _, tc := range gzipCases {
		tc := tc
		t.Run("accept_encoding/"+tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, clientAcceptsGzip(tc.headers))
		})
	}

	require.True(t, ifNoneMatchMatches([]string{`"other"`, `W/"abc-gzip"`}, `"abc-gzip"`))
	require.True(t, ifNoneMatchMatches([]string{`"other"`, `*`}, `"abc-gzip"`))
	require.False(t, ifNoneMatchMatches([]string{`"other-1"`, `"other-2"`}, `"abc-gzip"`))

	// End-to-end multi-header Accept-Encoding + If-None-Match check through SettingHandler.
	gin.SetMode(gin.TestMode)
	repo := &versionedSettingRepoStub{
		values: map[string]string{service.SettingKeySiteName: "MultiHeader Site"},
	}
	h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), "2.4.39")

	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	r1 := httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	r1.Header.Add("Accept-Encoding", "br")
	r1.Header.Add("Accept-Encoding", "gzip")
	c1.Request = r1
	h.GetPublicSettings(c1)
	require.Equal(t, http.StatusOK, w1.Code)
	require.Equal(t, "gzip", w1.Header().Get("Content-Encoding"))
	etag := w1.Header().Get("ETag")
	require.NotEmpty(t, etag)

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	r2 := httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	r2.Header.Add("Accept-Encoding", "br")
	r2.Header.Add("Accept-Encoding", "gzip")
	r2.Header.Add("If-None-Match", `"stale-etag"`)
	r2.Header.Add("If-None-Match", etag)
	c2.Request = r2
	h.GetPublicSettings(c2)
	require.Equal(t, http.StatusNotModified, w2.Code)
}

func TestSnapshotFlightKeys_UnambiguousWithDelimiters(t *testing.T) {
	t.Parallel()

	k1 := publicSettingsCacheKey{tenantKey: "subsite:1", tenantSiteName: "Alpha|Beta", tenantSiteSubtitle: "Gamma"}
	k2 := publicSettingsCacheKey{tenantKey: "subsite:1", tenantSiteName: "Alpha", tenantSiteSubtitle: "Beta|Gamma"}
	require.NotEqual(t, k1.flightKey(), k2.flightKey(), "fields containing | must never collide in publicSettings flightKey")

	p1 := plazaAnonCacheKey{tenantKey: "subsite:1", tenantDesc: "A|B", mainDesc: "C"}
	p2 := plazaAnonCacheKey{tenantKey: "subsite:1", tenantDesc: "A", mainDesc: "B|C"}
	require.NotEqual(t, p1.flightKey(), p2.flightKey(), "fields containing | must never collide in plazaAnon flightKey")
}

type handlerSettingInvalidationBusStub struct {
	mu   sync.Mutex
	subs []func()
}

func (b *handlerSettingInvalidationBusStub) PublishSettingsChanged(_ context.Context) error {
	b.mu.Lock()
	subs := append([]func(){}, b.subs...)
	b.mu.Unlock()
	for _, fn := range subs {
		fn()
	}
	return nil
}

func (b *handlerSettingInvalidationBusStub) SubscribeSettingsChanged(ctx context.Context, handler func()) error {
	if handler != nil {
		b.mu.Lock()
		b.subs = append(b.subs, handler)
		b.mu.Unlock()
	}
	<-ctx.Done()
	return ctx.Err()
}

func (b *handlerSettingInvalidationBusStub) subscriberCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

type peerCachingHandlerSettingRepo struct {
	shared  *versionedSettingRepoStub
	mu      sync.RWMutex
	cache   map[string]string
	version atomic.Uint64
}

func newPeerCachingHandlerSettingRepo(shared *versionedSettingRepoStub) *peerCachingHandlerSettingRepo {
	return &peerCachingHandlerSettingRepo{
		shared: shared,
		cache:  make(map[string]string),
	}
}

func (r *peerCachingHandlerSettingRepo) CacheVersion() uint64 { return r.version.Load() }

func (r *peerCachingHandlerSettingRepo) InvalidateAll() {
	r.mu.Lock()
	clear(r.cache)
	r.mu.Unlock()
	r.version.Add(1)
}

func (r *peerCachingHandlerSettingRepo) Get(ctx context.Context, key string) (*service.Setting, error) {
	v, err := r.GetValue(ctx, key)
	if err != nil {
		return nil, err
	}
	return &service.Setting{Key: key, Value: v}, nil
}

func (r *peerCachingHandlerSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	r.mu.RLock()
	if v, ok := r.cache[key]; ok {
		r.mu.RUnlock()
		return v, nil
	}
	r.mu.RUnlock()
	m, err := r.shared.GetMultiple(ctx, []string{key})
	if err != nil {
		return "", err
	}
	v, ok := m[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	r.mu.Lock()
	r.cache[key] = v
	r.mu.Unlock()
	return v, nil
}

func (r *peerCachingHandlerSettingRepo) Set(_ context.Context, key, value string) error {
	r.shared.setValue(key, value)
	r.mu.Lock()
	delete(r.cache, key)
	r.mu.Unlock()
	r.version.Add(1)
	return nil
}

func (r *peerCachingHandlerSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	var missing []string
	r.mu.RLock()
	for _, k := range keys {
		if v, ok := r.cache[k]; ok {
			out[k] = v
		} else {
			missing = append(missing, k)
		}
	}
	r.mu.RUnlock()
	if len(missing) > 0 {
		loaded, err := r.shared.GetMultiple(ctx, missing)
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		for k, v := range loaded {
			r.cache[k] = v
			out[k] = v
		}
		r.mu.Unlock()
	}
	return out, nil
}

func (r *peerCachingHandlerSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		r.shared.setValue(k, v)
	}
	r.mu.Lock()
	for k := range settings {
		delete(r.cache, k)
	}
	r.mu.Unlock()
	r.version.Add(1)
	return nil
}

func (r *peerCachingHandlerSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	return map[string]string{}, nil
}

func (r *peerCachingHandlerSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	delete(r.cache, key)
	r.mu.Unlock()
	r.version.Add(1)
	return nil
}

func TestSettingHandler_GetPublicSettings_RemoteBroadcastInvalidatesPeerSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)

	shared := &versionedSettingRepoStub{
		values: map[string]string{
			service.SettingKeySiteName: "Original Brand",
		},
	}
	bus := &handlerSettingInvalidationBusStub{}

	writerRepo := newPeerCachingHandlerSettingRepo(shared)
	writerSvc := service.NewSettingService(writerRepo, &config.Config{})
	writerSvc.SetSettingsCacheInvalidationBus(bus)
	writerSvc.StartSettingsCacheInvalidationSubscriber(context.Background())
	t.Cleanup(writerSvc.StopSettingsCacheInvalidationSubscriber)

	peerRepo := newPeerCachingHandlerSettingRepo(shared)
	peerSvc := service.NewSettingService(peerRepo, &config.Config{})
	peerSvc.SetSettingsCacheInvalidationBus(bus)
	peerSvc.StartSettingsCacheInvalidationSubscriber(context.Background())
	t.Cleanup(peerSvc.StopSettingsCacheInvalidationSubscriber)
	require.Eventually(t, func() bool { return bus.subscriberCount() == 2 }, time.Second, 5*time.Millisecond)

	peerHandler := NewSettingHandler(peerSvc, "2.4.39")
	fixedNow := time.Date(2026, time.December, 9, 10, 0, 0, 0, time.UTC)
	peerHandler.now = func() time.Time { return fixedNow }

	fetchPeer := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
		peerHandler.GetPublicSettings(c)
		return w
	}

	// Warm peer snapshot cache and peer repo keyCache.
	w1 := fetchPeer()
	require.Equal(t, http.StatusOK, w1.Code)
	require.Contains(t, w1.Body.String(), `"site_name":"Original Brand"`)

	// Writer updates settings and publishes invalidation across Redis Pub/Sub.
	require.NoError(t, writerSvc.UpdateSettings(context.Background(), &service.SystemSettings{
		SiteName: "Updated Across Nodes",
	}))

	// Peer's /api/v1/settings/public must immediately drop both handler snapshot and repo keyCache.
	w2 := fetchPeer()
	require.Equal(t, http.StatusOK, w2.Code)
	require.Contains(t, w2.Body.String(), `"site_name":"Updated Across Nodes"`)
	require.NotEqual(t, w1.Header().Get("ETag"), w2.Header().Get("ETag"))
}

func BenchmarkSettingHandler_GetPublicSettings_WarmSnapshot(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)

	// Build a realistic ~108 KB public settings payload (matching production pprof evidence).
	largeAgreement := `[{"id":"terms","title":"Terms of Service","content_md":"` + strings.Repeat("Service terms clause paragraph with standard billing and compliance obligations. ", 1300) + `"}]`
	repo := &versionedSettingRepoStub{
		values: map[string]string{
			service.SettingKeySiteName:                "Bench Site",
			service.SettingKeySiteSubtitle:            "High Throughput Gateway",
			service.SettingKeyAPIBaseURL:              "https://api.bench.example.test/v1",
			service.SettingKeyLoginAgreementEnabled:   "true",
			service.SettingKeyLoginAgreementDocuments: largeAgreement,
		},
	}
	h := NewSettingHandler(service.NewSettingService(repo, &config.Config{}), "2.4.39")
	fixedNow := time.Date(2026, time.December, 7, 10, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return fixedNow }

	// Warm the cache once.
	warmW := httptest.NewRecorder()
	warmC, _ := gin.CreateTestContext(warmW)
	warmC.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	warmC.Request.Header.Set("Accept-Encoding", "gzip")
	h.GetPublicSettings(warmC)
	if warmW.Code != http.StatusOK {
		b.Fatalf("expected 200 warm response, got %d", warmW.Code)
	}
	gzipETag := warmW.Header().Get("ETag")
	readsAfterWarm := repo.reads.Load()

	b.Run("gzip_200", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
			c.Request.Header.Set("Accept-Encoding", "gzip")
			h.GetPublicSettings(c)
		}
		if repo.reads.Load() != readsAfterWarm {
			b.Fatalf("expected 0 repo reads on warm path, got %d", repo.reads.Load()-readsAfterWarm)
		}
	})

	b.Run("etag_304", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
			c.Request.Header.Set("Accept-Encoding", "gzip")
			c.Request.Header.Set("If-None-Match", gzipETag)
			h.GetPublicSettings(c)
		}
		if repo.reads.Load() != readsAfterWarm {
			b.Fatalf("expected 0 repo reads on 304 path, got %d", repo.reads.Load()-readsAfterWarm)
		}
	})
}
