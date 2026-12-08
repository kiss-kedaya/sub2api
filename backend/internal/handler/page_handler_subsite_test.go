//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPageRoutesAndHandlersBlockActiveSubsite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dataDir := t.TempDir()
	pagesDir := filepath.Join(dataDir, "pages")
	imgDir := filepath.Join(pagesDir, "welcome")
	require.NoError(t, os.MkdirAll(imgDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pagesDir, "welcome.md"), []byte("# Main Site Guide"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(imgDir, "logo.png"), []byte("\x89PNG\r\n\x1a\n"), 0o600))

	settings := service.NewSettingService(&passkeySwitchSettingRepo{
		value: `[{"page_slug":"welcome","url":"md:welcome","visibility":"user"}]`,
		values: map[string]string{
			service.SettingKeyCustomMenuItems: `[{"page_slug":"welcome","url":"md:welcome","visibility":"user"}]`,
		},
	}, &config.Config{})

	var tenant *service.SubsiteTenant
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if tenant != nil {
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
		}
		c.Next()
	})
	noopAuth := func(c *gin.Context) { c.Next() }
	RegisterPageRoutes(r.Group("/api/v1"), dataDir, noopAuth, noopAuth, settings, nil)

	// Active subsite gets 404 on all three page endpoints (list, content, image).
	tenant = &service.SubsiteTenant{
		ID:           88,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
	}
	for _, target := range []string{
		"/api/v1/pages",
		"/api/v1/pages/welcome",
		"/api/v1/pages/welcome/images/logo.png",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		require.Equal(t, http.StatusNotFound, w.Code, "target=%s must return 404 on active subsite", target)
		require.NotContains(t, w.Body.String(), "Main Site Guide")
	}

	// Direct handler calls also enforce defense-in-depth subsite isolation.
	h := NewPageHandler(dataDir, settings)
	for _, tc := range []struct {
		name   string
		target string
		params gin.Params
		call   func(*gin.Context)
	}{
		{"ListPages", "/api/v1/pages", nil, h.ListPages},
		{"GetPageContent", "/api/v1/pages/welcome", gin.Params{{Key: "slug", Value: "welcome"}}, h.GetPageContent},
		{"ServePageImage", "/api/v1/pages/welcome/images/logo.png", gin.Params{{Key: "slug", Value: "welcome"}, {Key: "filename", Value: "/logo.png"}}, h.ServePageImage},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, tc.target, nil)
		c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
		c.Params = tc.params
		tc.call(c)
		require.Equal(t, http.StatusNotFound, w.Code, "direct %s must return 404 on active subsite", tc.name)
	}

	// Main-site requests continue to serve pages and page images normally.
	tenant = nil
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/pages/welcome", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "Main Site Guide")

	wImg := httptest.NewRecorder()
	r.ServeHTTP(wImg, httptest.NewRequest(http.MethodGet, "/api/v1/pages/welcome/images/logo.png", nil))
	require.Equal(t, http.StatusOK, wImg.Code)
}
