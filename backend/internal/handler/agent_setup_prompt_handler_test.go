package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubAgentPromptSettings struct {
	pub *service.PublicSettings
	err error
}

func (s *stubAgentPromptSettings) GetPublicSettings(_ context.Context) (*service.PublicSettings, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.pub, nil
}

func runAgentSetupPromptRequest(
	h *AgentSetupPromptHandler,
	method string,
	host string,
	tenant *service.SubsiteTenant,
	headers map[string]string,
) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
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
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestAgentSetupPromptHandler_MainSiteRendering(t *testing.T) {
	h := NewAgentSetupPromptHandler(&stubAgentPromptSettings{
		pub: &service.PublicSettings{
			SiteName:   "Aurora Gateway",
			APIBaseURL: "https://api.aurora.example/v1",
			DocURL:     "https://aurora.example/docs",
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
	require.Contains(t, body, "https://aurora.example/profile")
	require.Contains(t, body, "https://aurora.example/api/v1/auth/me")
	require.Contains(t, body, "https://aurora.example/api/v1/groups/available")
	require.Contains(t, body, "https://aurora.example/api/v1/channels/available")
	require.Contains(t, body, "https://aurora.example/api/v1/model-plaza")
	require.Contains(t, body, "https://aurora.example/api/v1/channel-monitor-v2/matrix?range=90m&group_by=platform_group")
	require.Contains(t, body, "https://aurora.example/api/v1/channel-monitors")
	require.Contains(t, body, "https://aurora.example/api/v1/keys")
	require.Contains(t, body, "https://aurora.example/api/v1/usage/stats?period=today&scope=summary")
	require.Contains(t, body, "POST https://aurora.example/v1/messages")
	require.Contains(t, body, "POST https://aurora.example/v1/chat/completions")
	require.Contains(t, body, "POST https://aurora.example/v1/responses")
	require.Contains(t, body, "POST https://aurora.example/v1beta/models/{model}:generateContent")
	require.Contains(t, body, "GET https://aurora.example/v1/models")
	require.Contains(t, body, "https://aurora.example/docs")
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

	wGet := runAgentSetupPromptRequest(h, http.MethodGet, "fallback.example.com", nil, map[string]string{
		"X-Forwarded-Proto": "https",
	})
	require.Equal(t, http.StatusOK, wGet.Code)
	require.Contains(t, wGet.Body.String(), "https://fallback.example.com/profile")
	require.Contains(t, wGet.Body.String(), "# fallback.example.com — AI Agent Onboarding Guide")

	wHead := runAgentSetupPromptRequest(h, http.MethodHead, "fallback.example.com", nil, map[string]string{
		"X-Forwarded-Proto": "https",
	})
	require.Equal(t, http.StatusOK, wHead.Code)
	require.Equal(t, "text/markdown; charset=utf-8", wHead.Header().Get("Content-Type"))
	require.Empty(t, wHead.Body.String())
	require.NotEmpty(t, wHead.Header().Get("Content-Length"))
}
