//go:build embed

package web

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func testSiteLogoJPEGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 37, G: 99, B: 235, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode test jpeg fixture: %v", err)
	}
	return buf.Bytes()
}

const testSiteLogoPNG1x1Base64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
const testSiteLogoPNG1x1DataURL = "data:image/png;base64," + testSiteLogoPNG1x1Base64

func TestNormalizeInjectedSettingsRemovesInlineLogo(t *testing.T) {
	raw := []byte(`{"site_name":"Kedaya","site_logo":"` + testSiteLogoPNG1x1DataURL + `"}`)
	normalized := string(normalizeInjectedSettings(raw))

	if !strings.Contains(normalized, `"site_logo":"/site-logo"`) {
		t.Fatalf("expected site_logo to point to the cached endpoint, got %s", normalized)
	}
	if strings.Contains(normalized, "data:image/") {
		t.Fatalf("inline image data leaked into injected settings: %s", normalized)
	}

	svgRaw := []byte(`{"site_name":"Kedaya","site_logo":"data:image/svg+xml;base64,PHN2Zy8+"}`)
	svgNormalized := string(normalizeInjectedSettings(svgRaw))
	if strings.Contains(svgNormalized, "/site-logo") || strings.Contains(svgNormalized, "svg+xml") {
		t.Fatalf("svg data url must be cleared from injected settings, got %s", svgNormalized)
	}
}

func TestDecodeSiteLogoDataURL(t *testing.T) {
	wantPNG, err := base64.StdEncoding.DecodeString(testSiteLogoPNG1x1Base64)
	if err != nil {
		t.Fatalf("decode test png fixture: %v", err)
	}

	contentType, content, ok := decodeSiteLogoDataURL(testSiteLogoPNG1x1DataURL)
	if !ok || contentType != "image/png" || !bytes.Equal(content, wantPNG) {
		t.Fatalf("unexpected decoded logo: ok=%v contentType=%q len=%d", ok, contentType, len(content))
	}
	upperURL := "DATA:IMAGE/PNG;BASE64," + testSiteLogoPNG1x1Base64
	contentType, content, ok = decodeSiteLogoDataURL(upperURL)
	if !ok || contentType != "image/png" || !bytes.Equal(content, wantPNG) {
		t.Fatalf("uppercase data URL should decode: ok=%v contentType=%q len=%d", ok, contentType, len(content))
	}

	jpegBytes := testSiteLogoJPEGBytes(t)
	mismatchedJPEGURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(jpegBytes)
	contentType, content, ok = decodeSiteLogoDataURL(mismatchedJPEGURL)
	if !ok || contentType != "image/jpeg" || !bytes.Equal(content, jpegBytes) {
		t.Fatalf("mismatched raster prefix JPEG should decode with detected image/jpeg MIME: ok=%v contentType=%q len=%d", ok, contentType, len(content))
	}

	for _, rejected := range []string{
		"https://example.com/logo.png",
		"data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)),
		"data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)),
		"data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(`<script>alert(1)</script>`)),
		"data:image/png;base64,aGVsbG8=",
	} {
		if _, _, ok := decodeSiteLogoDataURL(rejected); ok {
			t.Fatalf("rejected logo URL %q must not decode", rejected)
		}
	}
}

func TestFrontendServer_ServesSiteLogoWithETag(t *testing.T) {
	wantPNG, err := base64.StdEncoding.DecodeString(testSiteLogoPNG1x1Base64)
	if err != nil {
		t.Fatalf("decode test png fixture: %v", err)
	}
	provider := &mockSettingsProvider{
		settings: map[string]string{
			"site_logo": testSiteLogoPNG1x1DataURL,
		},
	}
	server, err := NewFrontendServer(provider)
	if err != nil {
		t.Fatalf("create frontend server: %v", err)
	}

	router := gin.New()
	router.Use(server.Middleware())

	first := httptest.NewRecorder()
	router.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/site-logo", nil))
	if first.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", first.Code, first.Body.String())
	}
	body, err := io.ReadAll(first.Body)
	if err != nil {
		t.Fatalf("read logo response: %v", err)
	}
	if !bytes.Equal(body, wantPNG) {
		t.Fatalf("unexpected logo body len=%d", len(body))
	}
	if got := first.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("expected image/png content type, got %q", got)
	}
	if first.Header().Get("ETag") == "" {
		t.Fatal("expected ETag on logo response")
	}
	if !strings.Contains(first.Header().Get("Cache-Control"), "max-age=3600") {
		t.Fatalf("expected cache policy, got %q", first.Header().Get("Cache-Control"))
	}

	second := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/site-logo", nil)
	request.Header.Set("If-None-Match", first.Header().Get("ETag"))
	router.ServeHTTP(second, request)
	if second.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for matching ETag, got %d", second.Code)
	}
	if provider.called != 1 {
		t.Fatalf("expected logo settings to be cached, provider called %d times", provider.called)
	}
}

func TestFrontendServer_ServesLegacyMismatchedRasterLogoWithDetectedMIME(t *testing.T) {
	wantJPEG := testSiteLogoJPEGBytes(t)
	provider := &mockSettingsProvider{
		settings: map[string]string{
			"site_logo": "data:image/png;base64," + base64.StdEncoding.EncodeToString(wantJPEG),
		},
	}
	server, err := NewFrontendServer(provider)
	if err != nil {
		t.Fatalf("create frontend server: %v", err)
	}

	router := gin.New()
	router.Use(server.Middleware())

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/site-logo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("expected image/jpeg content type, got %q", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), wantJPEG) {
		t.Fatalf("unexpected jpeg logo body len=%d", rec.Body.Len())
	}
}
