package handler

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubAgentPromptSettings struct {
	pub         *service.PublicSettings
	frontendURL string
	err         error
}

func (s *stubAgentPromptSettings) GetPublicSettings(_ context.Context) (*service.PublicSettings, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.pub, nil
}

func (s *stubAgentPromptSettings) GetFrontendURL(_ context.Context) string {
	return s.frontendURL
}

type agentPromptReqOpts struct {
	remoteAddr     string
	trustedProxies []string
	withTLS        bool
}

func runAgentSetupPromptRequestWithOpts(
	h *AgentSetupPromptHandler,
	method string,
	host string,
	tenant *service.SubsiteTenant,
	headers map[string]string,
	opts *agentPromptReqOpts,
) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if opts != nil && len(opts.trustedProxies) > 0 {
			ip.SetTrustedProxyConfig(c, opts.trustedProxies, true)
		}
		if tenant != nil {
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
		}
		c.Next()
	})
	r.GET("/agent-setup/prompt.md", h.Get)
	r.HEAD("/agent-setup/prompt.md", h.Get)

	req := httptest.NewRequest(method, "/agent-setup/prompt.md", nil)
	if host != "" {
		req.Host = host
	}
	if opts != nil {
		if opts.remoteAddr != "" {
			req.RemoteAddr = opts.remoteAddr
		}
		if opts.withTLS {
			req.TLS = &tls.ConnectionState{}
		}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func runAgentSetupPromptRequest(
	h *AgentSetupPromptHandler,
	method string,
	host string,
	tenant *service.SubsiteTenant,
	headers map[string]string,
) *httptest.ResponseRecorder {
	return runAgentSetupPromptRequestWithOpts(h, method, host, tenant, headers, nil)
}

func TestAgentSetupPromptHandler_MainSiteRendering(t *testing.T) {
	h := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName:   "Aurora Gateway",
			APIBaseURL: "https://api.aurora.example/v1",
			DocURL:     "https://docs.external.example/guides",
		},
	})

	w := runAgentSetupPromptRequest(h, http.MethodGet, "aurora.example", nil, map[string]string{
		"X-Forwarded-Host": "evil.spoofed.test",
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "text/markdown; charset=utf-8", w.Header().Get("Content-Type"))
	require.Equal(t, "public, max-age=300", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Header().Get("Vary"), "Host")
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))

	body := w.Body.String()
	require.Contains(t, body, "# Aurora Gateway — AI Agent Onboarding Guide")
	require.Contains(t, body, "https://api.aurora.example/profile")
	require.Contains(t, body, "https://api.aurora.example/api/v1/auth/me")
	require.Contains(t, body, "https://api.aurora.example/api/v1/groups/available")
	require.Contains(t, body, "https://api.aurora.example/api/v1/channels/available")
	require.Contains(t, body, "https://api.aurora.example/api/v1/model-plaza")
	require.Contains(t, body, "https://api.aurora.example/api/v1/channel-monitor-v2/matrix?range=90m&group_by=platform_group")
	require.Contains(t, body, "https://api.aurora.example/api/v1/channel-monitors")
	require.Contains(t, body, "https://api.aurora.example/api/v1/keys")
	require.Contains(t, body, "https://api.aurora.example/api/v1/usage/stats?period=today&scope=summary")
	require.Contains(t, body, "POST https://api.aurora.example/v1/messages")
	require.Contains(t, body, "POST https://api.aurora.example/v1/chat/completions")
	require.Contains(t, body, "POST https://api.aurora.example/v1/responses")
	require.Contains(t, body, "POST https://api.aurora.example/v1beta/models/{model}:generateContent")
	require.Contains(t, body, "GET https://api.aurora.example/v1/models")
	require.Contains(t, body, "https://api.aurora.example/docs")
	require.NotContains(t, body, "docs.external.example")
	require.NotContains(t, body, "evil.spoofed.test")
	require.NotContains(t, body, "%s")
	require.NotContains(t, body, "{{ORIGIN}}")
	require.NotContains(t, body, "{{SITE_NAME}}")
}

func TestAgentSetupPromptHandler_SubsiteWhiteLabelIsolation(t *testing.T) {
	h := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName:   "Main Platform Brand",
			APIBaseURL: "https://main.platform.example/v1",
			DocURL:     "https://main.platform.example/docs",
		},
	})

	tenant := &service.SubsiteTenant{
		ID:       42,
		Domain:   "partner-ai.example.net",
		SiteName: "Partner Cloud AI",
		Status:   service.SubsiteStatusActive,
	}

	w := runAgentSetupPromptRequest(h, http.MethodGet, "partner-ai.example.net", tenant, map[string]string{
		"X-Forwarded-Host": "main.platform.example",
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "text/markdown; charset=utf-8", w.Header().Get("Content-Type"))
	require.Contains(t, w.Header().Get("Vary"), "Host")
	require.Equal(t, "public, max-age=300", w.Header().Get("Cache-Control"))

	body := w.Body.String()
	require.Contains(t, body, "# Partner Cloud AI — AI Agent Onboarding Guide")
	require.Contains(t, body, "https://partner-ai.example.net/profile")
	require.Contains(t, body, "https://partner-ai.example.net/api/v1/model-plaza")
	require.Contains(t, body, "https://partner-ai.example.net/docs")

	// Zero main-site or platform brand leakage on active subsite hosts.
	require.NotContains(t, body, "Main Platform Brand")
	require.NotContains(t, body, "main.platform.example")
	require.NotContains(t, body, "Sub2API")
	require.NotContains(t, body, "sub2api")
}

func TestAgentSetupPromptHandler_SubsiteBlankOrDefaultNameFallsBackToDomain(t *testing.T) {
	h := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName: "Main Brand Should Not Leak",
		},
	})

	tenant := &service.SubsiteTenant{
		ID:       7,
		Domain:   "studio.example.org",
		SiteName: "Sub2API",
		Status:   service.SubsiteStatusActive,
	}

	w := runAgentSetupPromptRequest(h, http.MethodGet, "studio.example.org", tenant, nil)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	require.Contains(t, body, "# studio.example.org — AI Agent Onboarding Guide")
	require.NotContains(t, body, "Sub2API")
	require.NotContains(t, body, "Main Brand Should Not Leak")
}

func TestAgentSetupPromptHandler_SettingsErrorAndHeadRequest(t *testing.T) {
	h := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		err: errors.New("db unavailable"),
	})

	trustedProxyOpts := &agentPromptReqOpts{
		remoteAddr:     "127.0.0.1:44321",
		trustedProxies: []string{"127.0.0.1/32"},
	}

	wGet := runAgentSetupPromptRequestWithOpts(h, http.MethodGet, "fallback.example.com", nil, map[string]string{
		"X-Forwarded-Proto": "https",
	}, trustedProxyOpts)
	require.Equal(t, http.StatusOK, wGet.Code)
	require.Equal(t, "private, no-store", wGet.Header().Get("Cache-Control"))
	require.Contains(t, wGet.Body.String(), "https://fallback.example.com/profile")
	require.Contains(t, wGet.Body.String(), "# fallback.example.com — AI Agent Onboarding Guide")

	wHead := runAgentSetupPromptRequestWithOpts(h, http.MethodHead, "fallback.example.com", nil, map[string]string{
		"X-Forwarded-Proto": "https",
	}, trustedProxyOpts)
	require.Equal(t, http.StatusOK, wHead.Code)
	require.Equal(t, "text/markdown; charset=utf-8", wHead.Header().Get("Content-Type"))
	require.Equal(t, "private, no-store", wHead.Header().Get("Cache-Control"))
	require.Empty(t, wHead.Body.String())
	require.NotEmpty(t, wHead.Header().Get("Content-Length"))
}

func TestAgentSetupPromptHandler_FallbackPrefersFrontendURL(t *testing.T) {
	h := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName: "Configured Frontend Brand",
		},
		frontendURL: "https://console.example.com/dashboard",
	})

	w := runAgentSetupPromptRequestWithOpts(h, http.MethodGet, "spoof.example.com", nil, map[string]string{
		"X-Forwarded-Proto": "http",
	}, &agentPromptReqOpts{
		remoteAddr: "203.0.113.10:12345",
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "public, max-age=300", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Body.String(), "https://console.example.com/profile")
	require.NotContains(t, w.Body.String(), "http://spoof.example.com")
}

func TestAgentSetupPromptHandler_UntrustedForwardedProtoCannotPoisonCacheOrDowngrade(t *testing.T) {
	h := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName: "Fallback Gateway",
		},
	})

	// 1) Direct TLS request from an untrusted peer spoofing X-Forwarded-Proto: http
	// must NOT downgrade origin to http:// and must NOT emit public cache headers.
	wTLS := runAgentSetupPromptRequestWithOpts(h, http.MethodGet, "gateway.example.com", nil, map[string]string{
		"X-Forwarded-Proto": "http",
	}, &agentPromptReqOpts{
		remoteAddr:     "203.0.113.9:443",
		trustedProxies: []string{"127.0.0.1/32"},
		withTLS:        true,
	})
	require.Equal(t, http.StatusOK, wTLS.Code)
	require.Equal(t, "private, no-store", wTLS.Header().Get("Cache-Control"))
	require.Contains(t, wTLS.Body.String(), "https://gateway.example.com/profile")
	require.NotContains(t, wTLS.Body.String(), "http://gateway.example.com")

	// 2) Plain HTTP request from an untrusted peer spoofing X-Forwarded-Proto: http or https
	// must ignore the untrusted header and emit private, no-store so public caches cannot be poisoned.
	for _, spoofedProto := range []string{"http", "https"} {
		wPlain := runAgentSetupPromptRequestWithOpts(h, http.MethodGet, "gateway.example.com", nil, map[string]string{
			"X-Forwarded-Proto": spoofedProto,
		}, &agentPromptReqOpts{
			remoteAddr:     "203.0.113.9:54321",
			trustedProxies: []string{"127.0.0.1/32"},
		})
		require.Equal(t, http.StatusOK, wPlain.Code)
		require.Equal(t, "private, no-store", wPlain.Header().Get("Cache-Control"))
		require.Contains(t, wPlain.Body.String(), "http://gateway.example.com/profile")
		require.NotContains(t, wPlain.Body.String(), "https://gateway.example.com/profile")
	}
}
