//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type turnstileFixedHostnameVerifier struct {
	hostname string
	calls    int
}

func (v *turnstileFixedHostnameVerifier) VerifyToken(_ context.Context, _, token, _ string) (*captcha.TurnstileVerifyResponse, error) {
	v.calls++
	if strings.TrimSpace(token) == "" {
		return &captcha.TurnstileVerifyResponse{Success: false}, nil
	}
	return &captcha.TurnstileVerifyResponse{
		Success:  true,
		Hostname: v.hostname,
	}, nil
}

type turnstileHandlerUserRepoStub struct {
	service.UserRepository
	existsByEmail bool
}

func (r *turnstileHandlerUserRepoStub) ExistsByEmail(_ context.Context, _ string) (bool, error) {
	return r.existsByEmail, nil
}

func (r *turnstileHandlerUserRepoStub) GetByEmail(_ context.Context, _ string) (*service.User, error) {
	return nil, service.ErrUserNotFound
}

type turnstileHandlerActiveDomainChecker map[string]bool

func (m turnstileHandlerActiveDomainChecker) IsActiveDomain(_ context.Context, domain string) bool {
	return m[domain]
}

func newTurnstileTestAuthHandler(
	settings map[string]string,
	cfg *config.Config,
	verifier captcha.TurnstileVerifier,
	activeSubsiteDomains map[string]bool,
) *AuthHandler {
	if cfg == nil {
		cfg = &config.Config{}
	}
	settingRepo := &oauthPendingFlowSettingRepoStub{values: settings}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	turnstileSvc := service.NewTurnstileService(settingSvc, verifier)
	if activeSubsiteDomains != nil {
		turnstileSvc.SetSubsiteDomainChecker(turnstileHandlerActiveDomainChecker(activeSubsiteDomains))
	}
	userRepo := &turnstileHandlerUserRepoStub{existsByEmail: true}
	authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, settingSvc, nil, turnstileSvc, nil, nil, nil, nil, nil)
	return NewAuthHandler(cfg, authSvc, nil, settingSvc, nil, nil, nil, nil)
}

func TestAuthHandler_TurnstileSplitDomainHostnameValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	baseSettings := func(extra map[string]string) map[string]string {
		m := map[string]string{
			service.SettingKeyRegistrationEnabled: "true",
			service.SettingKeyEmailVerifyEnabled:  "true",
			service.SettingKeyTurnstileEnabled:    "true",
			service.SettingKeyTurnstileSiteKey:    "site-key",
			service.SettingKeyTurnstileSecretKey:  "secret-key",
			service.SettingKeyAPIBaseURL:          "https://api.example.com",
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	t.Run("send_verify_code_split_domain_allows_apex_www_and_api_across_proxy_and_direct_calls", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			reqHost      string
			verifiedHost string
		}{
			{name: "same_origin_proxy_apex", reqHost: "example.com", verifiedHost: "example.com"},
			{name: "same_origin_proxy_www", reqHost: "www.example.com", verifiedHost: "www.example.com"},
			{name: "cross_origin_direct_to_api_from_apex", reqHost: "api.example.com", verifiedHost: "example.com"},
			{name: "cross_origin_direct_to_api_from_www", reqHost: "api.example.com", verifiedHost: "www.example.com"},
			{name: "api_domain_direct", reqHost: "api.example.com", verifiedHost: "api.example.com"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				verifier := &turnstileFixedHostnameVerifier{hostname: tc.verifiedHost}
				h := newTurnstileTestAuthHandler(baseSettings(nil), nil, verifier, map[string]bool{"sub.example.com": true})

				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/send-verify-code",
					strings.NewReader(`{"email":"newuser@example.org","turnstile_token":"valid-token"}`))
				req.Host = tc.reqHost
				req.Header.Set("Content-Type", "application/json")
				c.Request = req

				h.SendVerifyCode(c)
				require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
				require.Equal(t, 1, verifier.calls)
			})
		}
	})

	t.Run("send_verify_code_rejects_sibling_subdomain_even_with_matching_client_host_headers", func(t *testing.T) {
		for _, badHost := range []string{"evil.example.com", "site.org", "sub.example.com"} {
			t.Run(badHost, func(t *testing.T) {
				verifier := &turnstileFixedHostnameVerifier{hostname: badHost}
				h := newTurnstileTestAuthHandler(baseSettings(nil), nil, verifier, map[string]bool{"sub.example.com": true})

				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/send-verify-code",
					strings.NewReader(`{"email":"newuser@example.org","turnstile_token":"replayed-token"}`))
				// Even if attacker supplies matching Host / X-Forwarded-Host / Origin directly to backend, MUST reject.
				req.Host = badHost
				req.Header.Set("X-Forwarded-Host", badHost)
				req.Header.Set("Origin", "https://"+badHost)
				req.Header.Set("Content-Type", "application/json")
				c.Request = req

				h.SendVerifyCode(c)
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), "TURNSTILE_VERIFICATION_FAILED")
			})
		}
	})

	t.Run("cross_root_domain_passes_when_frontend_url_configured_and_blocks_spoofed_hosts", func(t *testing.T) {
		settings := baseSettings(map[string]string{
			service.SettingKeyFrontendURL:        "https://site.org",
			service.SettingKeyAPIBaseURL:         "https://api.other.com",
			service.SettingKeyEmailVerifyEnabled: "false",
		})

		endpoints := []struct {
			name string
			path string
			body string
			call func(*AuthHandler, *gin.Context)
		}{
			{
				name: "register",
				path: "/api/v1/auth/register",
				body: `{"email":"u@example.org","password":"Password123!","turnstile_token":"tok"}`,
				call: func(h *AuthHandler, c *gin.Context) { h.Register(c) },
			},
			{
				name: "login",
				path: "/api/v1/auth/login",
				body: `{"email":"u@example.org","password":"Password123!","turnstile_token":"tok"}`,
				call: func(h *AuthHandler, c *gin.Context) { h.Login(c) },
			},
			{
				name: "forgot_password",
				path: "/api/v1/auth/forgot-password",
				body: `{"email":"u@example.org","turnstile_token":"tok"}`,
				call: func(h *AuthHandler, c *gin.Context) { h.ForgotPassword(c) },
			},
		}

		for _, ep := range endpoints {
			t.Run(ep.name+"_rejects_spoofed_host", func(t *testing.T) {
				verifier := &turnstileFixedHostnameVerifier{hostname: "evil.site.org"}
				h := newTurnstileTestAuthHandler(settings, nil, verifier, nil)

				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(ep.body))
				req.Host = "evil.site.org"
				req.Header.Set("Content-Type", "application/json")
				c.Request = req

				ep.call(h, c)
				require.Equal(t, http.StatusBadRequest, w.Code)
				require.Contains(t, w.Body.String(), "TURNSTILE_VERIFICATION_FAILED")
			})

			t.Run(ep.name+"_accepts_configured_frontend_and_www", func(t *testing.T) {
				for _, okHost := range []string{"site.org", "www.site.org"} {
					verifier := &turnstileFixedHostnameVerifier{hostname: okHost}
					h := newTurnstileTestAuthHandler(settings, nil, verifier, nil)

					w := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(w)
					req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(ep.body))
					req.Host = okHost
					req.Header.Set("Content-Type", "application/json")
					c.Request = req

					ep.call(h, c)
					require.NotContains(t, w.Body.String(), "TURNSTILE_VERIFICATION_FAILED")
				}
			})
		}
	})
}
