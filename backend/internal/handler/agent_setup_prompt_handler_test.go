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

func TestAgentSetupPromptHandler_TLSRejectsHTTPConfiguredOrigin(t *testing.T) {
	// 1) TLS request (direct TLS or trusted-proxy HTTPS) with empty APIBaseURL and http:// frontend_url
	// must NOT emit plaintext http:// credential instructions; returns 503 + private, no-store.
	hHTTPFrontend := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName: "Insecure Frontend Brand",
		},
		frontendURL: "http://gateway.example.com/app",
	})

	for _, tc := range []struct {
		name    string
		headers map[string]string
		opts    *agentPromptReqOpts
	}{
		{
			name: "direct TLS",
			opts: &agentPromptReqOpts{
				remoteAddr: "203.0.113.11:443",
				withTLS:    true,
			},
		},
		{
			name:    "trusted proxy HTTPS",
			headers: map[string]string{"X-Forwarded-Proto": "https"},
			opts: &agentPromptReqOpts{
				remoteAddr:     "127.0.0.1:44321",
				trustedProxies: []string{"127.0.0.1/32"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := runAgentSetupPromptRequestWithOpts(hHTTPFrontend, http.MethodGet, "gateway.example.com", nil, tc.headers, tc.opts)
			require.Equal(t, http.StatusServiceUnavailable, w.Code)
			require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
			require.NotContains(t, w.Body.String(), "http://gateway.example.com")
			require.NotContains(t, w.Body.String(), "/api/v1/auth/me")

			wHead := runAgentSetupPromptRequestWithOpts(hHTTPFrontend, http.MethodHead, "gateway.example.com", nil, tc.headers, tc.opts)
			require.Equal(t, http.StatusServiceUnavailable, wHead.Code)
			require.Equal(t, "private, no-store", wHead.Header().Get("Cache-Control"))
			require.Empty(t, wHead.Body.String())
		})
	}

	// 2) TLS request with http:// APIBaseURL must also be rejected with 503.
	hHTTPAPI := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName:   "Insecure API Brand",
			APIBaseURL: "http://api.example.com/v1",
		},
	})
	wAPI := runAgentSetupPromptRequestWithOpts(hHTTPAPI, http.MethodGet, "api.example.com", nil, nil, &agentPromptReqOpts{
		remoteAddr: "203.0.113.11:443",
		withTLS:    true,
	})
	require.Equal(t, http.StatusServiceUnavailable, wAPI.Code)
	require.Equal(t, "private, no-store", wAPI.Header().Get("Cache-Control"))
	require.NotContains(t, wAPI.Body.String(), "http://api.example.com")

	// 3) TLS request with https:// frontend_url succeeds and stays cacheable.
	hHTTPSFrontend := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName: "Secure Frontend Brand",
		},
		frontendURL: "https://console.example.com/dashboard",
	})
	wSecure := runAgentSetupPromptRequestWithOpts(hHTTPSFrontend, http.MethodGet, "console.example.com", nil, nil, &agentPromptReqOpts{
		remoteAddr: "203.0.113.11:443",
		withTLS:    true,
	})
	require.Equal(t, http.StatusOK, wSecure.Code)
	require.Equal(t, "public, max-age=300", wSecure.Header().Get("Cache-Control"))
	require.Contains(t, wSecure.Body.String(), "https://console.example.com/profile")

	// 4) Non-TLS local/dev request still allows http:// frontend_url (with private, no-store).
	hLocal := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName: "Local Dev",
		},
		frontendURL: "http://localhost:8080",
	})
	wLocal := runAgentSetupPromptRequestWithOpts(hLocal, http.MethodGet, "localhost:8080", nil, nil, &agentPromptReqOpts{
		remoteAddr: "127.0.0.1:54321",
	})
	require.Equal(t, http.StatusOK, wLocal.Code)
	require.Equal(t, "private, no-store", wLocal.Header().Get("Cache-Control"))
	require.Contains(t, wLocal.Body.String(), "http://localhost:8080/profile")
}

func TestAgentSetupPromptHandler_PersonalAPIKeyGuidanceAndDistinction(t *testing.T) {
	h := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName:   "Nebula API",
			APIBaseURL: "https://nebula.example.com/v1",
		},
	})

	w := runAgentSetupPromptRequest(h, http.MethodGet, "nebula.example.com", nil, nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "public, max-age=300", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Header().Get("Vary"), "Host")

	body := w.Body.String()

	// Exact dynamic URLs for Personal API Key (/profile) and Gateway/Inference API Key (/keys).
	require.Contains(t, body, "https://nebula.example.com/profile")
	require.Contains(t, body, "https://nebula.example.com/keys")

	// Bilingual UI click path matching real console labels (zh + en).
	require.Contains(t, body, "「个人资料」")
	require.Contains(t, body, "「个人设置」")
	require.Contains(t, body, "「基本资料」")
	require.Contains(t, body, "「个人接口密钥」")
	require.Contains(t, body, "「创建个人接口密钥」")
	require.Contains(t, body, "「重置密钥」")
	require.Contains(t, body, "**Profile Settings**")
	require.Contains(t, body, "**Personal API Key**")
	require.Contains(t, body, "**Create personal API key**")
	require.Contains(t, body, "**Regenerate**")

	// Explicit distinction between Personal API Key (uak_...) vs Gateway/Inference API Key (sk-...).
	require.Contains(t, body, "`uak_...`")
	require.Contains(t, body, "`sk-...`")
	require.Contains(t, body, "Gateway / Inference API Key")
	require.Contains(t, body, "GET https://nebula.example.com/v1/account/groups")

	// Explicit scope & revoke/rotate/restrict reminders.
	require.Contains(t, body, "收回为仅只读")
	require.Contains(t, body, "Revert to read-only")
	require.Contains(t, body, "删除密钥")
	require.Contains(t, body, "Delete")

	// Subsite white-label verification: dynamic origin & site name with zero platform leakage.
	tenant := &service.SubsiteTenant{
		ID:       99,
		Domain:   "tenant.example.org",
		SiteName: "Tenant AI",
		Status:   service.SubsiteStatusActive,
	}
	wSub := runAgentSetupPromptRequest(h, http.MethodGet, "tenant.example.org", tenant, nil)
	require.Equal(t, http.StatusOK, wSub.Code)
	require.Contains(t, wSub.Header().Get("Vary"), "Host")
	require.Equal(t, "public, max-age=300", wSub.Header().Get("Cache-Control"))
	subBody := wSub.Body.String()
	require.Contains(t, subBody, "https://tenant.example.org/profile")
	require.Contains(t, subBody, "https://tenant.example.org/keys")
	require.Contains(t, subBody, "https://tenant.example.org/v1")
	require.Contains(t, subBody, "**Tenant AI**")
	require.NotContains(t, subBody, "Nebula API")
	require.NotContains(t, subBody, "nebula.example.com")
	require.NotContains(t, subBody, "Sub2API")
	require.NotContains(t, subBody, "sub2api")

	// Open-source default verification: empty settings fall back cleanly to dynamic request host & generic brand.
	hDefault := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{},
	})
	wDefault := runAgentSetupPromptRequestWithOpts(hDefault, http.MethodGet, "selfhosted.example.com", nil, nil, &agentPromptReqOpts{
		remoteAddr: "203.0.113.20:443",
		withTLS:    true,
	})
	require.Equal(t, http.StatusOK, wDefault.Code)
	require.Contains(t, wDefault.Header().Get("Vary"), "Host")
	require.Equal(t, "private, no-store", wDefault.Header().Get("Cache-Control"))
	defaultBody := wDefault.Body.String()
	require.Contains(t, defaultBody, "# selfhosted.example.com — AI Agent Onboarding Guide")
	require.Contains(t, defaultBody, "https://selfhosted.example.com/profile")
	require.Contains(t, defaultBody, "https://selfhosted.example.com/keys")
	require.NotContains(t, defaultBody, "Sub2API")
	require.NotContains(t, defaultBody, "sub2api")
}
