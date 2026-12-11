//go:build unit

package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsFingerprintedEmbeddedAssetPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		path string
		want bool
	}{
		{name: "fingerprinted_js", path: "assets/index-AbCd1234.js", want: true},
		{name: "fingerprinted_css", path: "assets/app-a1B2c3D4.css", want: true},
		{name: "fingerprinted_url_safe_hash", path: "assets/app-aB1-2_Cd.css", want: true},
		{name: "nested_fingerprinted_asset", path: "assets/vendor/chunk-AbCd1234.js", want: true},
		{name: "leading_slash_fingerprinted_asset", path: "/assets/index-AbCd1234.js", want: true},
		{name: "unhashed_asset", path: "assets/index.js", want: false},
		{name: "short_suffix", path: "assets/index-abc123.js", want: false},
		{name: "logo", path: "logo.png", want: false},
		{name: "favicon", path: "favicon.ico", want: false},
		{name: "fingerprint_outside_assets", path: "downloads/index-AbCd1234.js", want: false},
		{name: "index_html", path: "index.html", want: false},
		{name: "spa_route", path: "dashboard", want: false},
		{name: "assets_prefix_only", path: "assets", want: false},
		{name: "similar_name", path: "assets-backup/x.js", want: false},
		{name: "empty", path: "", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, isFingerprintedEmbeddedAssetPath(tc.path))
		})
	}
}

func TestIsEmbeddedStaticAssetPath(t *testing.T) {
	t.Parallel()

	assert.True(t, isEmbeddedStaticAssetPath("assets/DashboardView-CRpF0aUO.js"))
	assert.True(t, isEmbeddedStaticAssetPath("/assets/index-AbCd1234.js"))
	assert.True(t, isEmbeddedStaticAssetPath("assets/index.js"))
	assert.False(t, isEmbeddedStaticAssetPath("dashboard"))
	assert.False(t, isEmbeddedStaticAssetPath("index.html"))
	assert.False(t, isEmbeddedStaticAssetPath("assets-backup/x.js"))
}

func TestApplyStaticAssetCacheHeaders(t *testing.T) {
	t.Parallel()

	t.Run("sets_immutable_cache_for_fingerprinted_asset", func(t *testing.T) {
		t.Parallel()
		header := make(http.Header)
		applyStaticAssetCacheHeaders(header, "assets/index-AbCd1234.js")
		assert.Equal(t, staticAssetsCacheControl, header.Get("Cache-Control"))
	})

	for _, path := range []string{"assets/index.js", "logo.png", "favicon.ico", "index.html"} {
		path := path
		t.Run("skips_"+path, func(t *testing.T) {
			t.Parallel()
			header := make(http.Header)
			applyStaticAssetCacheHeaders(header, path)
			assert.Empty(t, header.Get("Cache-Control"))
		})
	}

	t.Run("nil_header_is_noop", func(t *testing.T) {
		t.Parallel()
		assert.NotPanics(t, func() {
			applyStaticAssetCacheHeaders(nil, "assets/index-AbCd1234.js")
		})
	})
}

func TestAcceptsGzipEncoding(t *testing.T) {
	t.Parallel()

	assert.True(t, acceptsGzipEncoding("gzip, deflate, br"))
	assert.True(t, acceptsGzipEncoding("br, GZIP;q=0.8"))
	assert.True(t, acceptsGzipEncoding("x-gzip"))
	assert.False(t, acceptsGzipEncoding(""))
	assert.False(t, acceptsGzipEncoding("br, deflate"))
	assert.False(t, acceptsGzipEncoding("gzip;q=0"))
	assert.False(t, acceptsGzipEncoding("gzip; q=0.000, br;q=1"))
}

func TestEmbeddedStaticAssetCache_GzipETag304AndBoundaries(t *testing.T) {
	t.Parallel()

	jsPayload := []byte(strings.Repeat("export const answer = 42; console.log('sub2api-static-cache');\n", 120))
	pngPayload := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("\x00\x01\x02\x03", 64))
	htmlPayload := []byte("<!doctype html><html><body>dynamic</body></html>")

	fsys := fstest.MapFS{
		"assets/app-AbCd1234.js":  {Data: jsPayload},
		"assets/pic-EfGh5678.png": {Data: pngPayload},
		"frontend-build.json":     {Data: []byte(strings.Repeat(`{"commit":"abc123","version":"2.4.57"}`, 10))},
		"index.html":              {Data: htmlPayload},
	}
	cache := newEmbeddedStaticAssetCache(fsys)

	t.Run("serves_gzip_with_encoding_specific_etag_and_304", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/app-AbCd1234.js", nil)
		req.Header.Set("Accept-Encoding", "br, gzip, deflate")
		rec := httptest.NewRecorder()

		require.True(t, cache.ServeHTTP(rec, req, "assets/app-AbCd1234.js"))
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
		assert.Equal(t, "text/javascript; charset=utf-8", rec.Header().Get("Content-Type"))
		assert.Equal(t, staticAssetsCacheControl, rec.Header().Get("Cache-Control"))
		assert.Contains(t, rec.Header().Get("Vary"), "Accept-Encoding")
		gzipETag := rec.Header().Get("ETag")
		require.True(t, strings.HasSuffix(gzipETag, `-gzip"`), "expected gzip-suffixed ETag, got %s", gzipETag)
		assert.Less(t, rec.Body.Len(), len(jsPayload))

		zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		require.NoError(t, err)
		decoded, err := io.ReadAll(zr)
		require.NoError(t, err)
		require.NoError(t, zr.Close())
		assert.Equal(t, jsPayload, decoded)

		// Uncompressed request receives distinct ETag without -gzip suffix.
		reqRaw := httptest.NewRequest(http.MethodGet, "/assets/app-AbCd1234.js", nil)
		recRaw := httptest.NewRecorder()
		require.True(t, cache.ServeHTTP(recRaw, reqRaw, "assets/app-AbCd1234.js"))
		require.Equal(t, http.StatusOK, recRaw.Code)
		assert.Empty(t, recRaw.Header().Get("Content-Encoding"))
		assert.Equal(t, jsPayload, recRaw.Body.Bytes())
		rawETag := recRaw.Header().Get("ETag")
		assert.NotEqual(t, gzipETag, rawETag)
		assert.False(t, strings.HasSuffix(rawETag, `-gzip"`))
		assert.Contains(t, recRaw.Header().Get("Vary"), "Accept-Encoding")

		// Conditional 304 with gzip ETag returns empty body and preserves cache headers.
		req304 := httptest.NewRequest(http.MethodGet, "/assets/app-AbCd1234.js", nil)
		req304.Header.Set("Accept-Encoding", "gzip")
		req304.Header.Set("If-None-Match", gzipETag)
		rec304 := httptest.NewRecorder()
		require.True(t, cache.ServeHTTP(rec304, req304, "assets/app-AbCd1234.js"))
		assert.Equal(t, http.StatusNotModified, rec304.Code)
		assert.Empty(t, rec304.Body.Bytes())
		assert.Equal(t, gzipETag, rec304.Header().Get("ETag"))
		assert.Equal(t, staticAssetsCacheControl, rec304.Header().Get("Cache-Control"))
		assert.Contains(t, rec304.Header().Get("Vary"), "Accept-Encoding")

		// Cross-encoding If-None-Match (raw ETag sent with Accept-Encoding: gzip) must return 200, not 304.
		reqMismatch := httptest.NewRequest(http.MethodGet, "/assets/app-AbCd1234.js", nil)
		reqMismatch.Header.Set("Accept-Encoding", "gzip")
		reqMismatch.Header.Set("If-None-Match", rawETag)
		recMismatch := httptest.NewRecorder()
		require.True(t, cache.ServeHTTP(recMismatch, reqMismatch, "assets/app-AbCd1234.js"))
		assert.Equal(t, http.StatusOK, recMismatch.Code)
	})

	t.Run("head_request_sets_headers_without_body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodHead, "/assets/app-AbCd1234.js", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		require.True(t, cache.ServeHTTP(rec, req, "assets/app-AbCd1234.js"))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
		assert.Equal(t, "text/javascript; charset=utf-8", rec.Header().Get("Content-Type"))
		assert.NotEmpty(t, rec.Header().Get("Content-Length"))
		assert.Empty(t, rec.Body.Bytes())
	})

	t.Run("skips_precompressed_binary_formats_for_gzip", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/pic-EfGh5678.png", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		require.True(t, cache.ServeHTTP(rec, req, "assets/pic-EfGh5678.png"))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		assert.Equal(t, "image/png", rec.Header().Get("Content-Type"))
		assert.Empty(t, rec.Header().Get("Vary"))
		assert.Equal(t, pngPayload, rec.Body.Bytes())
	})

	t.Run("preserves_existing_vary_host_header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/frontend-build.json", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		rec.Header().Set("Vary", "Host")
		require.True(t, cache.ServeHTTP(rec, req, "frontend-build.json"))
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "Host, Accept-Encoding", rec.Header().Get("Vary"))
		assert.Empty(t, rec.Header().Get("Cache-Control"))
	})

	t.Run("never_caches_or_serves_index_html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/index.html", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		assert.False(t, cache.ServeHTTP(rec, req, "index.html"))
		assert.Empty(t, rec.Header().Get("ETag"))
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
	})

	t.Run("concurrent_access_and_missing_paths_do_not_leak_entries", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := httptest.NewRequest(http.MethodGet, "/assets/app-AbCd1234.js", nil)
				req.Header.Set("Accept-Encoding", "gzip")
				rec := httptest.NewRecorder()
				assert.True(t, cache.ServeHTTP(rec, req, "assets/app-AbCd1234.js"))
				assert.Equal(t, http.StatusOK, rec.Code)
			}()
		}
		wg.Wait()

		reqMissing := httptest.NewRequest(http.MethodGet, "/assets/does-not-exist.js", nil)
		recMissing := httptest.NewRecorder()
		assert.False(t, cache.ServeHTTP(recMissing, reqMissing, "assets/does-not-exist.js"))
		cache.mu.RLock()
		_, hasMissing := cache.entries["assets/does-not-exist.js"]
		cache.mu.RUnlock()
		assert.False(t, hasMissing)
	})
}
