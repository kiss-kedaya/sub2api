//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeAdminSubsiteSecurityRepo struct {
	configs map[int64]*service.SubsiteSecurityConfig
}

func newFakeAdminSubsiteSecurityRepo() *fakeAdminSubsiteSecurityRepo {
	return &fakeAdminSubsiteSecurityRepo{configs: make(map[int64]*service.SubsiteSecurityConfig)}
}

func (r *fakeAdminSubsiteSecurityRepo) GetBySubsiteID(_ context.Context, subsiteID int64) (*service.SubsiteSecurityConfig, error) {
	cfg, ok := r.configs[subsiteID]
	if !ok || cfg == nil {
		return nil, service.ErrSubsiteSecurityNotFound
	}
	cp := *cfg
	return &cp, nil
}

func (r *fakeAdminSubsiteSecurityRepo) Upsert(_ context.Context, cfg *service.SubsiteSecurityConfig) error {
	cp := *cfg
	cp.UpdatedAt = time.Now().UTC()
	r.configs[cfg.SubsiteID] = &cp
	return nil
}

func (r *fakeAdminSubsiteSecurityRepo) AdminResetOrDisable(_ context.Context, subsiteID, adminUserID int64, scope, mode, reason string) (*service.SubsiteSecurityConfig, error) {
	cfg, ok := r.configs[subsiteID]
	if !ok || cfg == nil {
		cfg = &service.SubsiteSecurityConfig{SubsiteID: subsiteID, SMTPMode: service.SubsiteSMTPModeInheritPlatform}
	}
	cp := *cfg
	cp.AdminResetReason = reason
	cp.AdminUpdatedBy = &adminUserID
	if mode == service.SubsiteSecurityAdminActionDisable {
		if scope == service.SubsiteSecurityScopeOAuth || scope == service.SubsiteSecurityScopeAll {
			cp.AdminDisabledOAuth = true
		}
		if scope == service.SubsiteSecurityScopeCaptcha || scope == service.SubsiteSecurityScopeAll {
			cp.AdminDisabledCaptcha = true
		}
		if scope == service.SubsiteSecurityScopeSMTP || scope == service.SubsiteSecurityScopeAll {
			cp.AdminDisabledSMTP = true
		}
	} else {
		if scope == service.SubsiteSecurityScopeAll {
			cp.AdminDisabledCaptcha = false
			cp.AdminDisabledOAuth = false
			cp.AdminDisabledSMTP = false
			cp.CaptchaProvider = service.SubsiteCaptchaProviderDisabled
			cp.CaptchaPublic = service.SubsiteCaptchaPublicConfig{}
			cp.CaptchaSecrets = service.SubsiteCaptchaSecrets{}
			cp.OAuthConfigs = nil
			cp.OAuthSecrets = nil
			cp.SMTPMode = service.SubsiteSMTPModeInheritPlatform
			cp.SMTPHost = ""
			cp.SMTPPassword = ""
		}
	}
	cp.UpdatedAt = time.Now().UTC()
	r.configs[subsiteID] = &cp
	out := cp
	return &out, nil
}

func TestAdminSubsiteHandler_SecurityGetAndReset(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &fakeAdminSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 88, Status: service.SubsiteStatusActive, SiteName: "SubOne"},
		},
		domains:    map[int64]*service.SubsiteDomain{},
		wallets:    map[int64]service.SubsiteWallet{1: {SubsiteID: 1}},
		userCounts: map[int64]int64{},
	}
	settingRepo := &fakeAdminSettingRepo{values: map[string]string{}}
	cfg := &config.Config{
		Totp: config.TotpConfig{
			EncryptionKey:           "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			EncryptionKeyConfigured: true,
		},
	}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	subSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	secRepo := newFakeAdminSubsiteSecurityRepo()
	secSvc := service.NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	consoleSvc.SetSecurityService(secSvc)
	h := NewSubsiteHandler(consoleSvc)

	// Seed custom secrets on subsite 1 so we verify GET never exposes plaintext secrets
	// and POST /security/reset clears/disables them cleanly.
	_, err := secSvc.UpdateCaptchaConfig(t.Context(), 1, 88, service.SubsiteCaptchaUpdateInput{
		CaptchaProvider:    service.SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-public-key",
		TurnstileSecretKey: "ultra-secret-turnstile-token",
	}, "203.0.113.10")
	require.NoError(t, err)
	_, err = secSvc.UpdateOAuthConfig(t.Context(), 1, 88, map[string]service.SubsiteOAuthProviderUpdateInput{
		"github": {
			Mode:         service.SubsiteOAuthModeCustom,
			ClientID:     "gh-client-id",
			ClientSecret: "ultra-secret-github-secret",
		},
	}, "203.0.113.10")
	require.NoError(t, err)
	_, err = secSvc.UpdateSMTPConfig(t.Context(), 1, 88, service.SubsiteSMTPUpdateInput{
		SMTPMode:      service.SubsiteSMTPModeCustom,
		SMTPHost:      "smtp.example.org",
		SMTPPort:      587,
		SMTPUsername:  "mailer",
		SMTPFromEmail: "noreply@example.org",
		SMTPPassword:  "ultra-secret-smtp-password",
	}, "203.0.113.10")
	require.NoError(t, err)

	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 777})
		c.Next()
	})
	g.GET("/:id/security", h.GetSecurity)
	g.POST("/:id/security/reset", h.ResetSecurity)

	// 1. GET /:id/security returns redacted DTO and NEVER exposes any plaintext secret
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/1/security", nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	require.NotContains(t, body, "ultra-secret-turnstile-token")
	require.NotContains(t, body, "ultra-secret-github-secret")
	require.NotContains(t, body, "ultra-secret-smtp-password")
	require.Contains(t, body, `"turnstile_secret_key_configured":true`)
	require.Contains(t, body, `"client_secret_configured":true`)
	require.Contains(t, body, `"smtp_password_configured":true`)

	// 2. GET /999/security returns 404 for unknown subsite
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/999/security", nil))
	require.Equal(t, http.StatusNotFound, w.Code)

	// 3. POST /:id/security/reset validates required fields
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/1/security/reset", bytes.NewBufferString(`{"scope":"oauth"}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 4. POST /:id/security/reset disables OAuth with audit reason
	payload, _ := json.Marshal(map[string]string{
		"scope":  "oauth",
		"mode":   "disable",
		"reason": "Abusive custom OAuth client reported",
	})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/1/security/reset", bytes.NewReader(payload)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"admin_disabled_oauth":true`)
	require.Contains(t, w.Body.String(), `"admin_reset_reason":"Abusive custom OAuth client reported"`)
	require.Contains(t, w.Body.String(), `"admin_updated_by":777`)

	// 5. POST /:id/security/reset reset all clears admin_disabled_* flags and custom configs
	payloadAll, _ := json.Marshal(map[string]string{
		"scope":  "all",
		"mode":   "reset",
		"reason": "Owner verified cleanup",
	})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/1/security/reset", bytes.NewReader(payloadAll)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"admin_disabled_oauth":false`)
	require.Contains(t, w.Body.String(), `"captcha_provider":"disabled"`)
	require.Contains(t, w.Body.String(), `"smtp_mode":"inherit_platform"`)
}
