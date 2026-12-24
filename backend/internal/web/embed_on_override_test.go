//go:build embed

package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOverrideAllowlistAllowsOnlyBrandIconsAndManifest(t *testing.T) {
	t.Parallel()

	overrideDir := t.TempDir()
	allowed := []string{
		"logo.svg",
		"favicon.ico",
		"favicon.png",
		"apple-touch-icon.png",
		"site.webmanifest",
	}
	for _, name := range allowed {
		require.NoError(t, os.WriteFile(filepath.Join(overrideDir, name), []byte("custom-"+name), 0o644))
	}

	server := &FrontendServer{overrideDir: overrideDir}
	for _, name := range allowed {
		t.Run("allowed_"+name, func(t *testing.T) {
			w1 := httptest.NewRecorder()
			c1, _ := gin.CreateTestContext(w1)
			c1.Request = httptest.NewRequest(http.MethodGet, "/"+name, nil)
			assert.True(t, server.tryServeOverride(c1, name))
			assert.Equal(t, http.StatusOK, w1.Code)
			assert.Equal(t, "custom-"+name, w1.Body.String())

			w2 := httptest.NewRecorder()
			c2, _ := gin.CreateTestContext(w2)
			c2.Request = httptest.NewRequest(http.MethodGet, "/"+name, nil)
			assert.True(t, tryServeOverrideFile(c2, overrideDir, name))
			assert.Equal(t, http.StatusOK, w2.Code)
			assert.Equal(t, "custom-"+name, w2.Body.String())
		})
	}
}

func TestOverrideAllowlistBlocksExecutableHTMLAndMetadataPaths(t *testing.T) {
	t.Parallel()

	overrideDir := t.TempDir()
	diskFiles := []string{
		"index.html",
		"frontend-build.json",
		"app.js",
		"chunk.mjs",
		"styles.css",
		"assets/index.js",
		"assets/index-AbCd1234.js",
		"assets/app.css",
		"sub/logo.svg",
	}
	for _, rel := range diskFiles {
		fullPath := filepath.Join(overrideDir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0o755))
		require.NoError(t, os.WriteFile(fullPath, []byte("disk-evil-"+rel), 0o644))
	}

	blockedPaths := append(append([]string(nil), diskFiles...),
		"../logo.svg",
		"./logo.svg",
		"assets/../logo.svg",
		`assets\index.js`,
		`logo.svg\..\index.html`,
		"LOGO.SVG",
		"",
		"/",
	)

	server := &FrontendServer{overrideDir: overrideDir}
	for _, candidate := range blockedPaths {
		t.Run("blocked_"+candidate, func(t *testing.T) {
			w1 := httptest.NewRecorder()
			c1, _ := gin.CreateTestContext(w1)
			c1.Request = httptest.NewRequest(http.MethodGet, "/test", nil)
			assert.False(t, server.tryServeOverride(c1, candidate), "tryServeOverride must reject %q", candidate)
			assert.Empty(t, w1.Body.String())

			w2 := httptest.NewRecorder()
			c2, _ := gin.CreateTestContext(w2)
			c2.Request = httptest.NewRequest(http.MethodGet, "/test", nil)
			assert.False(t, tryServeOverrideFile(c2, overrideDir, candidate), "tryServeOverrideFile must reject %q", candidate)
			assert.Empty(t, w2.Body.String())
		})
	}
}

func TestOverrideAllowlistRejectsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}
	t.Parallel()

	overrideDir := t.TempDir()
	outsideDir := t.TempDir()
	secretPath := filepath.Join(outsideDir, "secret.txt")
	require.NoError(t, os.WriteFile(secretPath, []byte("sensitive-outside-file"), 0o600))
	require.NoError(t, os.Symlink(secretPath, filepath.Join(overrideDir, "logo.svg")))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/logo.svg", nil)

	server := &FrontendServer{overrideDir: overrideDir}
	assert.False(t, server.tryServeOverride(c, "logo.svg"))
	assert.Empty(t, w.Body.String())
}

func TestFrontendServerMiddlewareNeverServesDiskIndexOrJSAssets(t *testing.T) {
	t.Parallel()

	overrideDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(overrideDir, "assets"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "assets", "index.js"), []byte("console.log('disk-hijack')"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "index.html"), []byte("<html>disk-hijack</html>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "frontend-build.json"), []byte(`{"commit":"disk-hijack"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "logo.svg"), []byte("<svg>brand-override</svg>"), 0o644))

	distFS := fstest.MapFS{
		"index.html":          {Data: []byte("<!doctype html><html><head><title>Embedded</title></head><body>embedded-index</body></html>")},
		"assets/index.js":     {Data: []byte("console.log('embedded-bundle')")},
		"frontend-build.json": {Data: []byte(`{"commit":"embedded-commit"}`)},
		"logo.svg":            {Data: []byte("<svg>embedded-logo</svg>")},
	}

	baseHTML := distFS["index.html"].Data
	cache := NewHTMLCache()
	cache.SetBaseHTML(baseHTML)
	server := &FrontendServer{
		distFS:      distFS,
		fileServer:  http.FileServer(http.FS(distFS)),
		staticCache: newEmbeddedStaticAssetCache(distFS),
		baseHTML:    baseHTML,
		cache:       cache,
		settings:    &mockSettingsProvider{settings: map[string]string{"site_name": "Embedded"}},
		overrideDir: overrideDir,
	}

	router := gin.New()
	router.Use(server.Middleware())

	t.Run("assets_index_js_served_from_embed_never_disk", func(t *testing.T) {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/assets/index.js", nil))
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "console.log('embedded-bundle')", w.Body.String())
		assert.NotContains(t, w.Body.String(), "disk-hijack")
	})

	t.Run("index_html_served_from_embed_never_disk", func(t *testing.T) {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/index.html", nil))
		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), "embedded-index")
		assert.NotContains(t, w.Body.String(), "disk-hijack")
	})

	t.Run("frontend_build_json_served_from_embed_never_disk", func(t *testing.T) {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/frontend-build.json", nil))
		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), "embedded-commit")
		assert.NotContains(t, w.Body.String(), "disk-hijack")
	})

	t.Run("logo_svg_still_overridden_from_disk", func(t *testing.T) {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/logo.svg", nil))
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "<svg>brand-override</svg>", w.Body.String())
	})
}

func TestLegacyServeEmbeddedFrontendNeverServesDiskIndexOrJS(t *testing.T) {
	// ServeEmbeddedFrontend reads from relative data/public; isolate via temp working dir.
	workDir := t.TempDir()
	origWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(workDir))
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	publicDir := filepath.Join(workDir, "data", "public")
	require.NoError(t, os.MkdirAll(filepath.Join(publicDir, "assets"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(publicDir, "index.html"), []byte("<html>legacy-disk-hijack</html>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(publicDir, "assets", "index.js"), []byte("legacy-disk-hijack-js"), 0o644))

	router := gin.New()
	router.Use(ServeEmbeddedFrontend())

	wIndex := httptest.NewRecorder()
	router.ServeHTTP(wIndex, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	assert.NotContains(t, wIndex.Body.String(), "legacy-disk-hijack")

	wJS := httptest.NewRecorder()
	router.ServeHTTP(wJS, httptest.NewRequest(http.MethodGet, "/assets/index.js", nil))
	assert.NotContains(t, wJS.Body.String(), "legacy-disk-hijack-js")
}
