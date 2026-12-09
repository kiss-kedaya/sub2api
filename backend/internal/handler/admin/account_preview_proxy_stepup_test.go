package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type previewProxyStepUpAdminStub struct {
	service.AdminService
	proxy         *service.Proxy
	getProxyCalls atomic.Int32
}

func (s *previewProxyStepUpAdminStub) GetProxy(_ context.Context, id int64) (*service.Proxy, error) {
	s.getProxyCalls.Add(1)
	if s.proxy != nil && s.proxy.ID == id {
		cp := *s.proxy
		return &cp, nil
	}
	return nil, service.ErrProxyNotFound
}

type previewProxyStepUpUpstream struct {
	calls atomic.Int32
	resp  func() *http.Response
}

func (u *previewProxyStepUpUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls.Add(1)
	return u.resp(), nil
}

func (u *previewProxyStepUpUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, concurrency)
}

func setupPreviewProxyStepUpRouter(t *testing.T, h accountOutboundHarness) (*gin.Engine, *previewProxyStepUpAdminStub, *previewProxyStepUpUpstream, *bool) {
	t.Helper()
	service.SetAccountTestAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { service.SetAccountTestAllowPrivateTargetsForTest(false) })
	gin.SetMode(gin.TestMode)

	adminStub := &previewProxyStepUpAdminStub{
		proxy: &service.Proxy{
			ID:       9,
			Name:     "egress-proxy",
			Protocol: "http",
			Host:     "proxy.example.com",
			Port:     8080,
		},
	}
	upstream := &previewProxyStepUpUpstream{
		resp: func() *http.Response {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"X-Request-Id": []string{"req-12345"},
				},
				Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"gpt-5.4"}]}`)),
			}
		},
	}

	accountTestSvc := service.NewAccountTestService(
		nil, nil, nil, nil, nil, upstream,
		&config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{Enabled: false}}},
		nil,
	)

	actorRepo := &totpDemotionActorRepo{actor: &service.User{ID: 41, Role: service.RoleAdmin, Status: service.StatusActive, TotpEnabled: h.actorTotp}}
	cache := &totpDemotionGrantCache{}
	if h.grant {
		cache.grantUserID = 41
		cache.grantSession = "admin-session"
	}
	totpSvc := service.NewTotpService(actorRepo, nil, cache, nil, nil, nil)
	userSvc := service.NewUserService(actorRepo, nil, nil, nil)
	enabled := "false"
	if h.stepUpEnabled {
		enabled = "true"
	}
	settings := service.NewSettingService(&settingHandlerRepoStub{values: map[string]string{service.SettingKeyStepUpEnabled: enabled}}, nil)

	handler := NewAccountHandler(adminStub, nil, nil, nil, nil, nil, nil, nil, accountTestSvc, nil, nil, nil, nil, nil)
	handler.SetStepUpDependencies(totpSvc, userSvc, settings)

	auditSkipped := false
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 41})
		c.Set(middleware.ContextKeySessionID, "admin-session")
		if h.adminAPIKey {
			c.Set("auth_method", service.AuditAuthMethodAdminAPIKey)
		} else {
			c.Set("auth_method", "jwt")
		}
		c.Next()
		auditSkipped = middleware.IsAuditSkipped(c)
	})
	router.POST("/api/v1/admin/accounts/models/sync-upstream-preview", handler.SyncUpstreamModelsPreview)
	router.POST("/api/v1/admin/accounts/upstream-request-id-header/detect-preview", handler.DetectUpstreamRequestIDHeaderPreview)
	return router, adminStub, upstream, &auditSkipped
}

func TestAccountPreviewRoutes_ProxyIDRequiresStepUp(t *testing.T) {
	endpoints := []struct {
		name string
		path string
	}{
		{name: "sync-upstream-preview", path: "/api/v1/admin/accounts/models/sync-upstream-preview"},
		{name: "detect-preview", path: "/api/v1/admin/accounts/upstream-request-id-header/detect-preview"},
	}

	makeBody := func(proxyID *int64) string {
		payload := map[string]any{
			"platform": "openai",
			"type":     "apikey",
			"base_url": "https://relay.example.com/v1",
			"api_key":  "test-preview-key",
		}
		if proxyID != nil {
			payload["proxy_id"] = *proxyID
		}
		raw, _ := json.Marshal(payload)
		return string(raw)
	}
	pid := int64(9)

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			t.Run("without proxy_id bypasses step-up", func(t *testing.T) {
				router, adminStub, upstream, _ := setupPreviewProxyStepUpRouter(t, accountOutboundHarness{
					stepUpEnabled: true,
					actorTotp:     true,
					grant:         false,
				})
				req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(makeBody(nil)))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				require.Equal(t, http.StatusOK, w.Code)
				require.Zero(t, adminStub.getProxyCalls.Load())
				require.GreaterOrEqual(t, upstream.calls.Load(), int32(1))
			})

			t.Run("with proxy_id and no grant returns 403 STEP_UP_REQUIRED before GetProxy", func(t *testing.T) {
				router, adminStub, upstream, _ := setupPreviewProxyStepUpRouter(t, accountOutboundHarness{
					stepUpEnabled: true,
					actorTotp:     true,
					grant:         false,
				})
				req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(makeBody(&pid)))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				require.Equal(t, http.StatusForbidden, w.Code)
				require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED")
				require.Zero(t, adminStub.getProxyCalls.Load(), "must reject before loading proxy record")
				require.Zero(t, upstream.calls.Load(), "must reject before making outbound request")
			})

			t.Run("with proxy_id and machine credential returns 403 STEP_UP_ADMIN_API_KEY_FORBIDDEN", func(t *testing.T) {
				router, adminStub, upstream, _ := setupPreviewProxyStepUpRouter(t, accountOutboundHarness{
					stepUpEnabled: true,
					actorTotp:     true,
					grant:         true,
					adminAPIKey:   true,
				})
				req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(makeBody(&pid)))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				require.Equal(t, http.StatusForbidden, w.Code)
				require.Contains(t, w.Body.String(), "STEP_UP_ADMIN_API_KEY_FORBIDDEN")
				require.Zero(t, adminStub.getProxyCalls.Load())
				require.Zero(t, upstream.calls.Load())
			})

			t.Run("with proxy_id and valid grant succeeds and keeps audit active", func(t *testing.T) {
				router, adminStub, upstream, auditSkipped := setupPreviewProxyStepUpRouter(t, accountOutboundHarness{
					stepUpEnabled: true,
					actorTotp:     true,
					grant:         true,
				})
				req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(makeBody(&pid)))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				require.Equal(t, http.StatusOK, w.Code)
				require.EqualValues(t, 1, adminStub.getProxyCalls.Load())
				require.GreaterOrEqual(t, upstream.calls.Load(), int32(1))
				require.False(t, *auditSkipped, "proxy-routed preview must not skip admin audit logging")
			})

			t.Run("with proxy_id and step_up_enabled=false preserves legacy behavior", func(t *testing.T) {
				router, adminStub, upstream, _ := setupPreviewProxyStepUpRouter(t, accountOutboundHarness{
					stepUpEnabled: false,
					actorTotp:     true,
					grant:         false,
				})
				req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(makeBody(&pid)))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)

				require.Equal(t, http.StatusOK, w.Code)
				require.EqualValues(t, 1, adminStub.getProxyCalls.Load())
				require.GreaterOrEqual(t, upstream.calls.Load(), int32(1))
			})
		})
	}
}
