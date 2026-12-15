//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

type totpRevocationUserRepo struct {
	service.UserRepository
	user *service.User
}

func (r *totpRevocationUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	if r.user == nil || r.user.ID != id {
		return nil, service.ErrUserNotFound
	}
	cp := *r.user
	return &cp, nil
}

func (r *totpRevocationUserRepo) BindTotpIfDisabled(_ context.Context, userID int64, encryptedSecret string) error {
	if r.user == nil || r.user.ID != userID || r.user.TotpEnabled {
		return service.ErrUserSecurityStateChanged
	}
	r.user.TotpEnabled = true
	r.user.TotpSecretEncrypted = &encryptedSecret
	now := time.Now()
	r.user.TotpEnabledAt = &now
	return nil
}

func (r *totpRevocationUserRepo) DisableTotpWithExpectedRole(_ context.Context, userID int64, expectedRole string, expectedSecret *string) error {
	if r.user == nil || r.user.ID != userID || r.user.Role != expectedRole {
		return service.ErrUserSecurityStateChanged
	}
	if (r.user.TotpSecretEncrypted == nil) != (expectedSecret == nil) {
		return service.ErrUserSecurityStateChanged
	}
	if expectedSecret != nil && *r.user.TotpSecretEncrypted != *expectedSecret {
		return service.ErrUserSecurityStateChanged
	}
	r.user.TotpEnabled = false
	r.user.TotpSecretEncrypted = nil
	r.user.TotpEnabledAt = nil
	return nil
}

type totpRevocationCacheStub struct {
	*twoFactorGrantCacheStub
	setupSession          *service.TotpSetupSession
	approvals             map[int64]string
	revokedStepUpUserID   int64
	revokedStepUpSessions []string
	stepUpRevokeCalls     int
}

func newTotpRevocationCacheStub() *totpRevocationCacheStub {
	return &totpRevocationCacheStub{
		twoFactorGrantCacheStub: newTwoFactorGrantCacheStub(),
		approvals:               make(map[int64]string),
	}
}

func (c *totpRevocationCacheStub) GetSetupSession(_ context.Context, _ int64) (*service.TotpSetupSession, error) {
	if c.setupSession == nil {
		return nil, nil
	}
	cp := *c.setupSession
	return &cp, nil
}

func (c *totpRevocationCacheStub) DeleteSetupSession(_ context.Context, _ int64) error {
	c.setupSession = nil
	return nil
}

func (c *totpRevocationCacheStub) SetAdmin2FAApproval(_ context.Context, userID int64, digest string, _ time.Duration) error {
	c.approvals[userID] = digest
	return nil
}

func (c *totpRevocationCacheStub) ConsumeAdmin2FAApproval(_ context.Context, userID int64, digest string) (bool, error) {
	stored, ok := c.approvals[userID]
	if !ok || stored != digest {
		return false, nil
	}
	delete(c.approvals, userID)
	return true, nil
}

func (c *totpRevocationCacheStub) IncrementCryptoAttempt(_ context.Context, _ string, _ time.Duration) (int, error) {
	return 1, nil
}

type totpRevocationEncryptor struct{}

func (totpRevocationEncryptor) Encrypt(v string) (string, error) { return "enc:" + v, nil }
func (totpRevocationEncryptor) Decrypt(v string) (string, error) {
	return strings.TrimPrefix(v, "enc:"), nil
}

func (c *totpRevocationCacheStub) RevokeStepUpGrantsForUser(_ context.Context, userID int64, sessionKeys []string) (int64, error) {
	c.stepUpRevokeCalls++
	c.revokedStepUpUserID = userID
	c.revokedStepUpSessions = append(c.revokedStepUpSessions, sessionKeys...)
	return int64(len(sessionKeys) + 1), nil
}

func TestTotpHandler_DisableRecoveryResetAndEnableRevokeStepUpGrantsAndClearCookies(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const secret = "JBSWY3DPEHPK3PXP"

	newEnv := func(role string, totpEnabled bool) (*TotpHandler, *service.TotpService, *totpRevocationUserRepo, *totpRevocationCacheStub, *passkeyPersonalKeyRevokerStub, *service.User) {
		encrypted := "enc:" + secret
		user := &service.User{
			ID:          77,
			Email:       "totp-rev@example.com",
			Role:        role,
			Status:      service.StatusActive,
			TotpEnabled: totpEnabled,
		}
		if totpEnabled {
			user.TotpSecretEncrypted = &encrypted
		}
		repo := &totpRevocationUserRepo{user: user}
		cache := newTotpRevocationCacheStub()
		settings := newTwoFactorGrantTestSettings(map[string]string{service.SettingKeyTotpEnabled: "true"})
		totpSvc := service.NewTotpService(repo, totpRevocationEncryptor{}, cache, settings, nil, nil)

		refreshCache := &passkeySessionFamilyCacheStub{
			hashes: []string{"h1", "h2"},
			tokens: map[string]*service.RefreshTokenData{
				"h1": {UserID: user.ID, FamilyID: "fam-other-device"},
				"h2": {UserID: user.ID + 1, FamilyID: "fam-foreign-user"},
			},
		}
		cfg := &config.Config{
			JWT: config.JWTConfig{
				Secret:                   "test-secret",
				ExpireHour:               1,
				AccessTokenExpireMinutes: 60,
				RefreshTokenExpireDays:   7,
			},
		}
		authSvc := service.NewAuthService(nil, repo, nil, refreshCache, cfg, settings, nil, nil, nil, nil, nil, nil, nil)
		keyRevoker := &passkeyPersonalKeyRevokerStub{}
		totpHandler := NewTotpHandler(totpSvc)
		totpHandler.SetPersonalAPIKeyRevoker(keyRevoker)
		totpHandler.SetSessionFamilyLister(authSvc.ActiveSessionFamilyIDs)
		return totpHandler, totpSvc, repo, cache, keyRevoker, user
	}

	assertCookiesCleared := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		var clearedTOTP, clearedPasskey bool
		for _, ck := range rec.Result().Cookies() {
			if ck.Name == service.TwoFactorGrantCookieName && ck.MaxAge < 0 {
				clearedTOTP = true
			}
			if ck.Name == service.TwoFactorPasskeyGrantCookieName && ck.MaxAge < 0 {
				clearedPasskey = true
			}
		}
		require.True(t, clearedTOTP, "response must clear TOTP 2FA grant cookie")
		require.True(t, clearedPasskey, "response must clear Passkey 2FA grant cookie")
	}

	addGrantsAndCookies := func(t *testing.T, totpSvc *service.TotpService, c *gin.Context, userID int64) {
		t.Helper()
		binding := service.TwoFactorGrantBinding{IP: ip.GetClientIP(c), UserAgent: c.GetHeader("User-Agent")}
		totpGrant, err := totpSvc.IssueTwoFactorGrant(c.Request.Context(), userID, service.TwoFactorGrantScopePassword, service.FactorTOTP, binding)
		require.NoError(t, err)
		pkGrant, err := totpSvc.IssueTwoFactorGrant(c.Request.Context(), userID, service.TwoFactorGrantScopePassword, service.FactorPasskey, binding)
		require.NoError(t, err)
		c.Request.AddCookie(&http.Cookie{Name: service.TwoFactorGrantCookieName, Value: totpGrant.Token})
		c.Request.AddCookie(&http.Cookie{Name: service.TwoFactorPasskeyGrantCookieName, Value: pkGrant.Token})
	}

	t.Run("TOTP disable revokes step-up grants across sessions, revokes 2FA grants and uak_, clears cookies", func(t *testing.T) {
		h, totpSvc, repo, cache, keyRevoker, user := newEnv(service.RoleUser, true)
		code, err := totp.GenerateCode(secret, time.Now())
		require.NoError(t, err)
		body, _ := json.Marshal(map[string]string{"totp_code": code})

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/user/totp/disable", strings.NewReader(string(body)))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("User-Agent", "totp-test-agent")
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})
		c.Set(middleware2.ContextKeySessionID, "fam-current-browser")
		addGrantsAndCookies(t, totpSvc, c, user.ID)

		h.Disable(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.False(t, repo.user.TotpEnabled)
		require.Equal(t, []int64{user.ID}, keyRevoker.revokedUserIDs)
		require.Empty(t, cache.records, "2FA grants must be revoked on TOTP disable")
		require.Equal(t, user.ID, cache.revokedStepUpUserID)
		require.Contains(t, cache.revokedStepUpSessions, "fam-current-browser")
		require.Contains(t, cache.revokedStepUpSessions, "fam-other-device")
		require.NotContains(t, cache.revokedStepUpSessions, "fam-foreign-user")
		assertCookiesCleared(t, rec)
	})

	t.Run("TOTP recovery-code reset revokes step-up grants across sessions, revokes 2FA grants and uak_, clears cookies", func(t *testing.T) {
		h, totpSvc, repo, cache, keyRevoker, user := newEnv(service.RoleAdmin, true)
		recoveryCode, _, err := service.NewAdmin2FAApprovalService(repo, cache).Issue(context.Background(), user.ID)
		require.NoError(t, err)
		body, _ := json.Marshal(map[string]string{"server_authorization_code": recoveryCode})

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/user/totp/disable", strings.NewReader(string(body)))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("User-Agent", "totp-test-agent")
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})
		c.Set(middleware2.ContextKeySessionID, "fam-recovery-browser")
		addGrantsAndCookies(t, totpSvc, c, user.ID)

		h.Disable(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.False(t, repo.user.TotpEnabled)
		require.Equal(t, []int64{user.ID}, keyRevoker.revokedUserIDs)
		require.Empty(t, cache.records, "2FA grants must be revoked on recovery-code reset")
		require.Equal(t, user.ID, cache.revokedStepUpUserID)
		require.Contains(t, cache.revokedStepUpSessions, "fam-recovery-browser")
		require.Contains(t, cache.revokedStepUpSessions, "fam-other-device")
		require.NotContains(t, cache.revokedStepUpSessions, "fam-foreign-user")
		assertCookiesCleared(t, rec)
	})

	t.Run("TOTP enable/rebind revokes step-up grants across sessions, revokes 2FA grants, sets no-store, clears cookies", func(t *testing.T) {
		h, totpSvc, repo, cache, keyRevoker, user := newEnv(service.RoleUser, false)
		cache.setupSession = &service.TotpSetupSession{
			Secret:     secret,
			SetupToken: "rebind-setup-token",
			CreatedAt:  time.Now(),
		}
		code, err := totp.GenerateCode(secret, time.Now())
		require.NoError(t, err)
		body, _ := json.Marshal(map[string]string{"totp_code": code, "setup_token": "rebind-setup-token"})

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/user/totp/enable", strings.NewReader(string(body)))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("User-Agent", "totp-test-agent")
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: user.ID})
		c.Set(middleware2.ContextKeySessionID, "fam-rebind-browser")
		addGrantsAndCookies(t, totpSvc, c, user.ID)

		h.Enable(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.True(t, repo.user.TotpEnabled)
		require.Equal(t, []int64{user.ID}, keyRevoker.revokedUserIDs)
		require.Empty(t, cache.records, "pre-existing 2FA grants must be revoked on TOTP enable/rebind")
		require.Equal(t, user.ID, cache.revokedStepUpUserID)
		require.Contains(t, cache.revokedStepUpSessions, "fam-rebind-browser")
		require.Contains(t, cache.revokedStepUpSessions, "fam-other-device")
		require.NotContains(t, cache.revokedStepUpSessions, "fam-foreign-user")
		assertCookiesCleared(t, rec)
	})
}
