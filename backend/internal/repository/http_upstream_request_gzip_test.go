package repository

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func buildLargePromptJSON(repeat int) []byte {
	var sb strings.Builder
	sb.Grow(repeat * 80)
	_, _ = sb.WriteString(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"`)
	for i := 0; i < repeat; i++ {
		_, _ = sb.WriteString("The quick brown fox jumps over the lazy dog while coding JSON prompts. ")
	}
	_, _ = sb.WriteString(`"}]}`)
	return []byte(sb.String())
}

func TestUpstreamRequestGzipState_HostAllowlistMatching(t *testing.T) {
	state := newUpstreamRequestGzipState([]string{
		"198.51.100.10:18080",
		"direct.example.com",
		"https://relay.example.org:8443/v1",
		"https://strict-https.example.org",
		"http://strict-http.example.org",
		"[2001:0DB8:0000::0001]:9443",
		"fqdn.example.net.",
		"*",
		"*.wildcard.example.com",
		"bad host/path",
		"",
	}, 4096, false)
	require.NotNil(t, state)

	mustURL := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		return u
	}

	hostKey, ok := state.matchURL(mustURL("http://198.51.100.10:18080/v1/messages"))
	require.True(t, ok)
	require.Equal(t, "198.51.100.10:18080", hostKey)

	// Port mismatch for exact host:port entry must NOT match.
	_, ok = state.matchURL(mustURL("http://198.51.100.10:8080/v1/messages"))
	require.False(t, ok)

	// Bare host matches both default and explicit ports, returning host:port cooldown key.
	hostKey, ok = state.matchURL(mustURL("https://DIRECT.EXAMPLE.COM/v1/responses"))
	require.True(t, ok)
	require.Equal(t, "direct.example.com:443", hostKey)

	hostKey, ok = state.matchURL(mustURL("https://direct.example.com:8443/v1/responses"))
	require.True(t, ok)
	require.Equal(t, "direct.example.com:8443", hostKey)

	// URL-prefixed entry binds scheme + port strictly.
	hostKey, ok = state.matchURL(mustURL("https://relay.example.org:8443/v1/chat/completions"))
	require.True(t, ok)
	require.Equal(t, "relay.example.org:8443", hostKey)
	_, ok = state.matchURL(mustURL("http://relay.example.org:8443/v1/chat/completions"))
	require.False(t, ok, "https:// allowlist entry must not match plaintext http")

	// URL-prefixed entry without explicit port binds default scheme+port (https:443 / http:80),
	// never degrading into bareHosts across arbitrary ports or schemes.
	hostKey, ok = state.matchURL(mustURL("https://strict-https.example.org/v1/messages"))
	require.True(t, ok)
	require.Equal(t, "strict-https.example.org:443", hostKey)
	hostKey, ok = state.matchURL(mustURL("https://strict-https.example.org.:443/v1/messages"))
	require.True(t, ok)
	require.Equal(t, "strict-https.example.org:443", hostKey)
	_, ok = state.matchURL(mustURL("http://strict-https.example.org/v1/messages"))
	require.False(t, ok)
	_, ok = state.matchURL(mustURL("https://strict-https.example.org:8443/v1/messages"))
	require.False(t, ok)

	hostKey, ok = state.matchURL(mustURL("http://strict-http.example.org/v1/messages"))
	require.True(t, ok)
	require.Equal(t, "strict-http.example.org:80", hostKey)
	_, ok = state.matchURL(mustURL("https://strict-http.example.org/v1/messages"))
	require.False(t, ok)
	_, ok = state.matchURL(mustURL("http://strict-http.example.org:8080/v1/messages"))
	require.False(t, ok)

	// Trailing dots and non-canonical IPv6 normalize on both sides.
	hostKey, ok = state.matchURL(mustURL("https://fqdn.example.net/v1/messages"))
	require.True(t, ok)
	require.Equal(t, "fqdn.example.net:443", hostKey)
	hostKey, ok = state.matchURL(mustURL("https://[2001:db8::1]:9443/v1/messages"))
	require.True(t, ok)
	require.Equal(t, "[2001:db8::1]:9443", hostKey)

	// Wildcards and non-allowlisted hosts are never allowed.
	_, ok = state.matchURL(mustURL("https://sub.wildcard.example.com/v1/messages"))
	require.False(t, ok)
	_, ok = state.matchURL(mustURL("https://api.openai.com/v1/responses"))
	require.False(t, ok)
}

func TestHTTPUpstreamRequestGzip_CompressesAllowlistedLargeJSONAndRoundTrips(t *testing.T) {
	rawPayload := buildLargePromptJSON(400) // ~28 KiB highly compressible JSON
	require.Greater(t, len(rawPayload), 16*1024)

	var (
		gotEncoding  atomic.Value
		gotWireBytes atomic.Int64
		gotDecoded   atomic.Value
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEncoding.Store(r.Header.Get("Content-Encoding"))
		wire, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		gotWireBytes.Store(int64(len(wire)))

		gz, err := gzip.NewReader(bytes.NewReader(wire))
		require.NoError(t, err)
		decoded, err := io.ReadAll(gz)
		require.NoError(t, err)
		require.NoError(t, gz.Close())
		gotDecoded.Store(decoded)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	require.NoError(t, err)

	svc := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipHosts:    []string{parsedURL.Host},
			UpstreamRequestGzipMinBytes: 4096,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	})

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := svc.Do(req, "", 1, 1)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Equal(t, "gzip", gotEncoding.Load())
	require.Less(t, gotWireBytes.Load(), int64(len(rawPayload)/5), "gzipped JSON prompt should shrink >5x on the wire")
	require.Equal(t, rawPayload, gotDecoded.Load())
	// Caller's original request headers must not be mutated.
	require.Empty(t, req.Header.Get("Content-Encoding"))
}

func TestHTTPUpstreamRequestGzip_SkipsIneligibleRequests(t *testing.T) {
	var lastEncoding atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastEncoding.Store(r.Header.Get("Content-Encoding"))
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	require.NoError(t, err)

	svc := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipHosts:    []string{parsedURL.Host},
			UpstreamRequestGzipMinBytes: 4096,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	})

	largeJSON := buildLargePromptJSON(200)
	incompressible := make([]byte, 8192)
	_, err = rand.Read(incompressible)
	require.NoError(t, err)

	cases := []struct {
		name  string
		build func() *http.Request
		want  string
	}{
		{
			name: "below_min_bytes",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader([]byte(`{"hi":"small"}`)))
				r.Header.Set("Content-Type", "application/json")
				return r
			},
			want: "",
		},
		{
			name: "non_json_content_type",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/files", bytes.NewReader(largeJSON))
				r.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
				return r
			},
			want: "",
		},
		{
			name: "already_encoded",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(largeJSON))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Content-Encoding", "br")
				return r
			},
			want: "br",
		},
		{
			name: "aws_sigv4_signed",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/model/invoke", bytes.NewReader(largeJSON))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=test")
				return r
			},
			want: "",
		},
		{
			name: "redirects_allowed_context",
			build: func() *http.Request {
				ctx := service.WithHTTPUpstreamRedirectsAllowed(context.Background())
				r, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(largeJSON))
				r.Header.Set("Content-Type", "application/json")
				return r
			},
			want: "",
		},
		{
			name: "incompressible_payload",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(incompressible))
				r.Header.Set("Content-Type", "application/json")
				return r
			},
			want: "",
		},
		{
			name: "streaming_unknown_length",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", io.NopCloser(bytes.NewReader(largeJSON)))
				r.ContentLength = -1
				r.Header.Set("Content-Type", "application/json")
				return r
			},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.build()
			resp, err := svc.Do(req, "", 1, 1)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, tc.want, lastEncoding.Load())
		})
	}
}

func TestHTTPUpstreamRequestGzip_FallsBackToPlaintextOn415AndCachesCooldown(t *testing.T) {
	rawPayload := buildLargePromptJSON(300)
	var (
		gzipAttempts  atomic.Int32
		plainAttempts atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Encoding") == "gzip" {
			gzipAttempts.Add(1)
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		plainAttempts.Add(1)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, rawPayload, body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"fallback":"ok"}`))
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	require.NoError(t, err)

	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipHosts:    []string{parsedURL.Host},
			UpstreamRequestGzipMinBytes: 4096,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	now := time.Date(2026, 12, 5, 16, 0, 0, 0, time.UTC)
	state := svc.getRequestGzipState()
	require.NotNil(t, state)
	state.nowFn = func() time.Time { return now }

	// First request tries gzip -> upstream returns 415 -> transparent plaintext replay succeeds.
	req1, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := svc.Do(req1, "", 1, 1)
	require.NoError(t, err)
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	require.Equal(t, http.StatusOK, resp1.StatusCode)
	require.Equal(t, `{"fallback":"ok"}`, string(body1))
	require.Equal(t, int32(1), gzipAttempts.Load())
	require.Equal(t, int32(1), plainAttempts.Load())

	// Second request within cooldown skips gzip completely (no 415 round trip).
	req2, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := svc.Do(req2, "", 1, 1)
	require.NoError(t, err)
	_ = resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.Equal(t, int32(1), gzipAttempts.Load(), "must not retry gzip while host is in cooldown")
	require.Equal(t, int32(2), plainAttempts.Load())

	// After cooldown expires, gzip is attempted again.
	now = now.Add(upstreamRequestGzipUnsupportedTTL + time.Second)
	req3, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req3.Header.Set("Content-Type", "application/json")
	resp3, err := svc.Do(req3, "", 1, 1)
	require.NoError(t, err)
	_ = resp3.Body.Close()
	require.Equal(t, http.StatusOK, resp3.StatusCode)
	require.Equal(t, int32(2), gzipAttempts.Load())
	require.Equal(t, int32(3), plainAttempts.Load())
}

func TestHTTPUpstreamRequestGzip_CaseInsensitiveHeadersAndContextDisable(t *testing.T) {
	rawPayload := buildLargePromptJSON(300)
	var (
		lastEncoding     atomic.Value
		lastContentLens  atomic.Int32
		lastDecodedBytes atomic.Value
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastEncoding.Store(r.Header.Get("Content-Encoding"))
		lastContentLens.Store(int32(len(r.Header.Values("Content-Length"))))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		if r.Header.Get("Content-Encoding") == "gzip" {
			gz, gzErr := gzip.NewReader(bytes.NewReader(body))
			require.NoError(t, gzErr)
			decoded, decErr := io.ReadAll(gz)
			require.NoError(t, decErr)
			require.NoError(t, gz.Close())
			lastDecodedBytes.Store(decoded)
		} else {
			lastDecodedBytes.Store(body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	require.NoError(t, err)
	svc := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipHosts:    []string{parsedURL.Host},
			UpstreamRequestGzipMinBytes: 4096,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	})

	// Lowercase Anthropic-style headers (non-canonical map keys) MUST compress and strip duplicate content-length.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req.Header["content-type"] = []string{"application/json"}
	req.Header["content-length"] = []string{"999999"}
	resp, err := svc.Do(req, "", 1, 1)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, "gzip", lastEncoding.Load())
	require.Equal(t, rawPayload, lastDecodedBytes.Load())
	require.LessOrEqual(t, lastContentLens.Load(), int32(1))

	// Lowercase signed/digest headers and WithHTTPUpstreamRequestGzipDisabled must skip gzip.
	skipCases := []struct {
		name  string
		build func() *http.Request
	}{
		{
			name: "context_gzip_disabled",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(service.WithHTTPUpstreamRequestGzipDisabled(context.Background()), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
				r.Header["content-type"] = []string{"application/json"}
				return r
			},
		},
		{
			name: "lowercase_content_md5",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
				r.Header["content-type"] = []string{"application/json"}
				r.Header["content-md5"] = []string{"1B2M2Y8AsgTpgAmY7PhCfg=="}
				return r
			},
		},
		{
			name: "lowercase_digest",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
				r.Header["content-type"] = []string{"application/json"}
				r.Header["digest"] = []string{"sha-256=abc"}
				return r
			},
		},
		{
			name: "lowercase_content_digest",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
				r.Header["content-type"] = []string{"application/json"}
				r.Header["content-digest"] = []string{"sha-256=:abc:"}
				return r
			},
		},
		{
			name: "lowercase_x_amz_signature",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
				r.Header["content-type"] = []string{"application/json"}
				r.Header["x-amz-signature"] = []string{"deadbeef"}
				return r
			},
		},
		{
			name: "lowercase_content_encoding",
			build: func() *http.Request {
				r, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
				r.Header["content-type"] = []string{"application/json"}
				r.Header["content-encoding"] = []string{"deflate"}
				return r
			},
		},
	}
	for _, tc := range skipCases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.build()
			res, doErr := svc.Do(r, "", 1, 1)
			require.NoError(t, doErr)
			_ = res.Body.Close()
			require.NotEqual(t, "gzip", lastEncoding.Load())
		})
	}
}

func TestHTTPUpstreamRequestGzip_FallbackOn501AndGzip400PreservesNormal400Losslessly(t *testing.T) {
	rawPayload := buildLargePromptJSON(300)

	t.Run("501_triggers_plaintext_fallback_and_cooldown", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusNotImplemented)
				return
			}
			plainHits.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, rawPayload, body)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"501-fallback"}`))
		}))
		defer srv.Close()

		parsedURL, err := url.Parse(srv.URL)
		require.NoError(t, err)
		svc := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipHosts:    []string{parsedURL.Host},
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		})

		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		b1, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusOK, resp1.StatusCode)
		require.Equal(t, `{"ok":"501-fallback"}`, string(b1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Cooldown must suppress gzip on subsequent request.
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())
	})

	t.Run("400_with_gzip_signature_falls_back_and_normal_400_body_is_lossless", func(t *testing.T) {
		var mode atomic.Int32 // 0 = normal large 400 (>4KB), 1 = gzip-parse 400
		var gzipHits, plainHits atomic.Int32
		largeNormal400 := `{"type":"error","error":{"type":"invalid_request_error","message":"` + strings.Repeat("parameter_validation_detail_", 200) + `"}}`
		require.Greater(t, len(largeNormal400), upstreamRequestGzipErrorPeekBytes)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				if mode.Load() == 0 {
					_, _ = w.Write([]byte(largeNormal400))
				} else {
					_, _ = w.Write([]byte(`{"error":"invalid character '\\x1f' looking for beginning of value"}`))
				}
				return
			}
			plainHits.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, rawPayload, body)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"400-fallback"}`))
		}))
		defer srv.Close()

		parsedURL, err := url.Parse(srv.URL)
		require.NoError(t, err)
		svc := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipHosts:    []string{parsedURL.Host},
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		})

		// Normal 400 (>4KB) must NOT fallback, must NOT enter cooldown, and must return full lossless body.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got400, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp1.StatusCode)
		require.Equal(t, largeNormal400, string(got400))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(0), plainHits.Load())

		// Gzip-parse 400 triggers fallback + cooldown.
		mode.Store(1)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		gotOK, err := io.ReadAll(resp2.Body)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, `{"ok":"400-fallback"}`, string(gotOK))
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Next request is in cooldown (no gzip attempt).
		req3, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req3.Header.Set("Content-Type", "application/json")
		resp3, err := svc.Do(req3, "", 1, 1)
		require.NoError(t, err)
		_ = resp3.Body.Close()
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())
	})

	t.Run("400_over_4kb_or_unrelated_gzip_model_error_never_falls_back_and_restores_body_losslessly", func(t *testing.T) {
		var mode atomic.Int32 // 0 = 8KB body with "Unknown model gzip-test" + "content-encoding", 1 = small body with "Unknown model gzip-test"
		var gzipHits, plainHits atomic.Int32
		large8KB400 := `{"type":"error","error":{"type":"invalid_request_error","message":"Unknown model gzip-test; content-encoding hint: ` + strings.Repeat("x", 8192) + `"}}`
		smallModel400 := `{"type":"error","error":{"type":"invalid_request_error","message":"Unknown model gzip-test"}}`
		require.Greater(t, len(large8KB400), 8192)
		require.Less(t, len(smallModel400), upstreamRequestGzipErrorPeekBytes)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				if mode.Load() == 0 {
					_, _ = w.Write([]byte(large8KB400))
				} else {
					_, _ = w.Write([]byte(smallModel400))
				}
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		parsedURL, err := url.Parse(srv.URL)
		require.NoError(t, err)
		svc := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipHosts:    []string{parsedURL.Host},
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		})

		// 1. 8KB 400 containing "Unknown model gzip-test" and even "content-encoding" in first 4KB MUST NOT fallback.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp1.StatusCode)
		require.Equal(t, large8KB400, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(0), plainHits.Load())

		// 2. Small (<=4KB) 400 with unrelated "Unknown model gzip-test" MUST NOT fallback or trigger cooldown.
		mode.Store(1)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		got2, err := io.ReadAll(resp2.Body)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp2.StatusCode)
		require.Equal(t, smallModel400, string(got2))
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(0), plainHits.Load())

		// Verify signature classifier directly for positive compression errors vs false positives.
		require.False(t, looksLikeUnsupportedGzipBadRequest([]byte(smallModel400)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"Unsupported Content-Encoding: gzip"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"invalid gzip header"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"failed to decompress request body"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"gunzip failed"}`)))
	})

	t.Run("gzip_compressed_400_response_body_avoids_false_positive_and_detects_real_gzip_error", func(t *testing.T) {
		var mode atomic.Int32 // 0 = gzipped normal 400, 1 = gzipped x1f 400
		var gzipHits, plainHits atomic.Int32
		normal400 := `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens exceeded"}}`
		x1f400 := `{"error":{"code":400,"message":"请求体 JSON 格式错误: invalid character '\\x1f' looking for beginning of value"}}`

		gzipBytes := func(src string) []byte {
			var buf bytes.Buffer
			gw := gzip.NewWriter(&buf)
			_, _ = gw.Write([]byte(src))
			_ = gw.Close()
			return buf.Bytes()
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
				w.WriteHeader(http.StatusBadRequest)
				if mode.Load() == 0 {
					_, _ = w.Write(gzipBytes(normal400))
				} else {
					_, _ = w.Write(gzipBytes(x1f400))
				}
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"gzip-resp-fallback"}`))
		}))
		defer srv.Close()

		parsedURL, err := url.Parse(srv.URL)
		require.NoError(t, err)
		svc := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipHosts:    []string{parsedURL.Host},
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		})

		// 1. Gzip-compressed normal 400 response must NOT trigger fallback or host cooldown,
		// and its decompressed response body must remain intact.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set("Accept-Encoding", "gzip")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		require.Equal(t, http.StatusBadRequest, resp1.StatusCode)
		gotNormal, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, normal400, string(gotNormal))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(0), plainHits.Load())

		// 1b. Direct shouldFallbackGzipResponse on an unstripped Content-Encoding: gzip 400
		// must decompress before inspecting (no false-positive on raw 0x1f gzip header).
		rawNormalGz := gzipBytes(normal400)
		directNormal := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Encoding": {"gzip"}},
			Body:       io.NopCloser(bytes.NewReader(rawNormalGz)),
		}
		require.False(t, shouldFallbackGzipResponse(directNormal))
		restoredGz, err := io.ReadAll(directNormal.Body)
		require.NoError(t, err)
		require.Equal(t, rawNormalGz, restoredGz)

		directX1F := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Encoding": {"gzip"}},
			Body:       io.NopCloser(bytes.NewReader(gzipBytes(x1f400))),
		}
		require.True(t, shouldFallbackGzipResponse(directX1F))

		// 2. Gzip-compressed 400 response whose decompressed JSON reports invalid character '\x1f'
		// MUST still trigger plaintext fallback and host cooldown.
		mode.Store(1)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("Accept-Encoding", "gzip")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		gotOK, err := io.ReadAll(resp2.Body)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, `{"ok":"gzip-resp-fallback"}`, string(gotOK))
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
	})
}

func TestHTTPUpstreamRequestGzip_ConcurrentRaceSafety(t *testing.T) {
	rawPayload := buildLargePromptJSON(250)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "gzip", r.Header.Get("Content-Encoding"))
		gz, err := gzip.NewReader(r.Body)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.NewDecoder(gz).Decode(&decoded))
		require.NoError(t, gz.Close())
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	require.NoError(t, err)

	svc := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipHosts:    []string{parsedURL.Host},
			UpstreamRequestGzipMinBytes: 4096,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true},
		},
	})

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				resp, err := svc.Do(req, "", int64(id+1), 4)
				require.NoError(t, err)
				_ = resp.Body.Close()
				require.Equal(t, http.StatusOK, resp.StatusCode)
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkCompressUpstreamRequestBody_200KB(b *testing.B) {
	rawPayload := buildLargePromptJSON(2800) // ~200 KiB JSON prompt
	b.SetBytes(int64(len(rawPayload)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req, err := http.NewRequest(http.MethodPost, "https://relay.example.org/v1/messages", bytes.NewReader(rawPayload))
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		out, _, ok := compressUpstreamRequestBody(req, 4096)
		if !ok || len(out) == 0 {
			b.Fatal("expected compressed output")
		}
	}
}

func BenchmarkCompressUpstreamRequestBodyPooled_200KB(b *testing.B) {
	rawPayload := buildLargePromptJSON(2800) // ~200 KiB JSON prompt
	b.SetBytes(int64(len(rawPayload)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req, err := http.NewRequest(http.MethodPost, "https://relay.example.org/v1/messages", bytes.NewReader(rawPayload))
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		pooled, _, ok := compressUpstreamRequestBodyPooled(req, 4096)
		if !ok || pooled == nil || len(pooled.bytes()) == 0 {
			b.Fatal("expected pooled compressed output")
		}
		pooled.release()
	}
}

func buildHighEntropyBase64JSON(rawRandomBytes int) []byte {
	raw := make([]byte, rawRandomBytes)
	// Deterministic high-entropy pseudo-random bytes (base64 compresses ~22-25%).
	var state uint64 = 0x9e3779b97f4a7c15
	for i := range raw {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		raw[i] = byte(state)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	return []byte(`{"model":"claude-opus-4-5","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"` + encoded + `"}}]}]}`)
}

func TestHTTPUpstreamRequestGzip_ReleasesBufferToPoolBeforeResponseHeaders(t *testing.T) {
	rawPayload := buildLargePromptJSON(400)
	bodyReceived := make(chan []byte, 1)
	allowHeaders := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyReceived <- wire
		<-allowHeaders
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	require.NoError(t, err)
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipHosts:    []string{parsedURL.Host},
			UpstreamRequestGzipMinBytes: 4096,
		},
		Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
	}).(*httpUpstreamService)
	require.True(t, ok)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	gzipReq, _, compressed := svc.prepareGzipUpstreamRequest(req)
	require.True(t, compressed)

	rc, ok := gzipReq.Body.(*pooledGzipReadCloser)
	require.True(t, ok)
	owner := rc.owner
	require.Equal(t, int32(1), owner.refCount(), "gzipReq.Body must be the sole owner (refs=1)")
	require.False(t, owner.returned.Load())

	type doResult struct {
		resp *http.Response
		err  error
	}
	done := make(chan doResult, 1)
	go func() {
		resp, doErr := srv.Client().Do(gzipReq)
		done <- doResult{resp: resp, err: doErr}
	}()

	wire := <-bodyReceived
	// While server is still blocking before sending response headers (simulating 30-180s TTFT),
	// Transport must have closed gzipReq.Body and returned the pooled buffer immediately.
	require.Eventually(t, func() bool {
		return rc.closed.Load() && owner.refCount() == 0 && owner.returned.Load()
	}, 2*time.Second, 2*time.Millisecond, "pooled gzip buffer must return to pool as soon as Transport finishes writing body")

	// Request is still waiting for response headers.
	select {
	case res := <-done:
		t.Fatalf("unexpected early response before headers released: %+v", res)
	default:
	}

	close(allowHeaders)
	res := <-done
	require.NoError(t, res.err)
	_ = res.resp.Body.Close()
	require.Equal(t, http.StatusOK, res.resp.StatusCode)

	gz, err := gzip.NewReader(bytes.NewReader(wire))
	require.NoError(t, err)
	decoded, err := io.ReadAll(gz)
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	require.Equal(t, rawPayload, decoded)
}

type gzipRetryRoundTripFunc func(*http.Request) (*http.Response, error)

func (f gzipRetryRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestHTTPUpstreamRequestGzip_GetBodyRecompressesOnIdleConnRetryAndHandlesNilOrigGetBody(t *testing.T) {
	rawPayload := buildLargePromptJSON(400)

	// 1. Nil origReq / nil origReq.GetBody boundary must never panic.
	nilGetBody := makeGzipRequestGetBody(nil, 100, 4096)
	rc, err := nilGetBody()
	require.Nil(t, rc)
	require.ErrorIs(t, err, errUpstreamGzipBodyUnavailable)

	emptyReqGetBody := makeGzipRequestGetBody(&http.Request{}, 100, 4096)
	rc, err = emptyReqGetBody()
	require.Nil(t, rc)
	require.ErrorIs(t, err, errUpstreamGzipBodyUnavailable)

	// 2. Idle-connection retry after attempt 1 closes Body (returning buffer #1 to pool)
	// must re-compress from origReq.GetBody into a fresh pooled buffer and succeed.
	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipHosts:    []string{"retry.example.com"},
			UpstreamRequestGzipMinBytes: 4096,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	var attempts atomic.Int32
	client := &http.Client{
		Transport: gzipRetryRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			attempt := attempts.Add(1)
			require.Equal(t, "gzip", r.Header.Get("Content-Encoding"))
			wire, readErr := io.ReadAll(r.Body)
			_ = r.Body.Close()
			require.NoError(t, readErr)
			require.Equal(t, r.ContentLength, int64(len(wire)))

			gz, gzErr := gzip.NewReader(bytes.NewReader(wire))
			require.NoError(t, gzErr)
			decoded, decErr := io.ReadAll(gz)
			require.NoError(t, decErr)
			require.NoError(t, gz.Close())
			require.Equal(t, rawPayload, decoded)

			if attempt == 1 {
				return nil, errors.New("http: server closed idle connection")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"retried":true}`)),
				Request:    r,
			}, nil
		}),
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://retry.example.com/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	_, resp, release, err := svc.executeRequestWithOptionalGzip(client, req)
	require.NoError(t, err)
	defer release()
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int32(2), attempts.Load())
}

type countingReadCloser struct {
	r    io.Reader
	read atomic.Int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read.Add(int64(n))
	return n, err
}

func (c *countingReadCloser) Close() error { return nil }

func TestHTTPUpstreamRequestGzip_EarlyAbortsIncompressibleLargePayload(t *testing.T) {
	incompressible := make([]byte, 1024*1024) // 1 MiB random bytes
	_, err := rand.Read(incompressible)
	require.NoError(t, err)

	// Case A: non-WriterTo streaming reader verifies we stop reading well before 1 MiB.
	var readerCounter *countingReadCloser
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://relay.example.org/v1/messages", bytes.NewReader(incompressible))
	require.NoError(t, err)
	req.GetBody = func() (io.ReadCloser, error) {
		readerCounter = &countingReadCloser{r: bytes.NewReader(incompressible)}
		return readerCounter, nil
	}
	pooled, _, ok := compressUpstreamRequestBodyPooled(req, 4096)
	require.False(t, ok, "incompressible 1 MiB payload must fall back to plaintext")
	require.Nil(t, pooled)
	require.Less(t, readerCounter.read.Load(), int64(len(incompressible)/2),
		"expected early abort on incompressible payload, read=%d of %d", readerCounter.read.Load(), len(incompressible))

	// Case B: WriterTo (*bytes.Reader) also aborts early via chunked cappedGzipWriter.
	reqWT, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://relay.example.org/v1/messages", bytes.NewReader(incompressible))
	require.NoError(t, err)
	pooledWT, rawBytes, errWT := compressUpstreamRequestBodyFromGetBody(reqWT.GetBody, reqWT.ContentLength, 4096)
	require.Nil(t, pooledWT)
	require.Zero(t, rawBytes)
	require.ErrorIs(t, errWT, errUpstreamGzipIncompressible)
}

func TestHTTPUpstreamRequestGzip_TieredPoolRouting(t *testing.T) {
	require.Equal(t, upstreamRequestGzipSmallPoolCap, estimateUpstreamRequestGzipCap(0))
	require.Equal(t, 8192, estimateUpstreamRequestGzipCap(4096))
	require.Equal(t, 200*1024/2+512, estimateUpstreamRequestGzipCap(200*1024))
	require.Equal(t, upstreamRequestGzipXLargePoolCap, estimateUpstreamRequestGzipCap(10*1024*1024))
	require.Equal(t, 20*1024*1024/4+512, estimateUpstreamRequestGzipCap(20*1024*1024))
	require.Equal(t, maxUpstreamRequestGzipBytes, estimateUpstreamRequestGzipCap(200*1024*1024))

	small := getUpstreamRequestGzipBuffer(16 * 1024)
	require.Equal(t, upstreamRequestGzipSmallPoolCap, small.Cap())
	putUpstreamRequestGzipBuffer(small)

	med := getUpstreamRequestGzipBuffer(200 * 1024)
	require.Equal(t, upstreamRequestGzipMediumPoolCap, med.Cap())
	putUpstreamRequestGzipBuffer(med)

	large := getUpstreamRequestGzipBuffer(600 * 1024)
	require.Equal(t, upstreamRequestGzipLargePoolCap, large.Cap())
	putUpstreamRequestGzipBuffer(large)

	xlarge := getUpstreamRequestGzipBuffer(2 * 1024 * 1024)
	require.Equal(t, upstreamRequestGzipXLargePoolCap, xlarge.Cap())
	putUpstreamRequestGzipBuffer(xlarge)

	// Contiguous gap-free tiers [64K,256K), [256K,1M), [1M,4M), [4M]: every
	// intermediate grown capacity stays in a tier whose floor it satisfies so
	// no tier is ever poisoned with an undersized buffer.
	for _, tc := range []struct {
		name     string
		capBytes int
		reqEst   int
		minCap   int
	}{
		{name: "144KB_stays_small_does_not_poison_medium", capBytes: 144 * 1024, reqEst: 200 * 1024, minCap: upstreamRequestGzipMediumPoolCap},
		{name: "512KB_stays_medium_does_not_poison_large", capBytes: 512 * 1024, reqEst: 768 * 1024, minCap: upstreamRequestGzipLargePoolCap},
		{name: "2MB_stays_large_does_not_poison_xlarge", capBytes: 2 * 1024 * 1024, reqEst: 3 * 1024 * 1024, minCap: upstreamRequestGzipXLargePoolCap},
		{name: "32KB_undersized_dropped", capBytes: 32 * 1024, reqEst: 64 * 1024, minCap: upstreamRequestGzipSmallPoolCap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := bytes.NewBuffer(make([]byte, 0, tc.capBytes))
			putUpstreamRequestGzipBuffer(b)
			got := getUpstreamRequestGzipBuffer(tc.reqEst)
			require.GreaterOrEqual(t, got.Cap(), tc.minCap)
			putUpstreamRequestGzipBuffer(got)
		})
	}

	oversized := getUpstreamRequestGzipBuffer(5 * 1024 * 1024)
	require.GreaterOrEqual(t, oversized.Cap(), 5*1024*1024)
	// Oversized buffer (>4MB) must be dropped safely without panic.
	putUpstreamRequestGzipBuffer(oversized)
}

func TestHTTPUpstreamRequestGzip_ConcurrentReadCloseAndPoolReuseRaceSafety(t *testing.T) {
	// Verify pooledGzipReadCloser does not promote unlocked io.WriterTo from bytes.Reader.
	sampleBuf := getUpstreamRequestGzipBuffer(16 * 1024)
	_, _ = sampleBuf.WriteString("hello-gzip-sample")
	sampleRC := newPooledGzipBuffer(sampleBuf).intoReadCloser()
	_, hasWriterTo := sampleRC.(io.WriterTo)
	require.False(t, hasWriterTo, "pooledGzipReadCloser must not expose unlocked WriterTo")
	require.NoError(t, sampleRC.Close())

	// Stress concurrent Read, Close, and immediate pool reuse/overwrite under -race.
	payload := bytes.Repeat([]byte("A"), 32*1024)
	var wg sync.WaitGroup
	for iter := 0; iter < 64; iter++ {
		buf := getUpstreamRequestGzipBuffer(len(payload))
		_, _ = buf.Write(payload)
		rc := newPooledGzipBuffer(buf).intoReadCloser()

		wg.Add(3)
		go func() {
			defer wg.Done()
			scratch := make([]byte, 512)
			for {
				_, err := rc.Read(scratch)
				if err != nil {
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			_ = rc.Close()
		}()
		go func() {
			defer wg.Done()
			reused := getUpstreamRequestGzipBuffer(len(payload))
			_, _ = reused.Write(bytes.Repeat([]byte("B"), 4096))
			putUpstreamRequestGzipBuffer(reused)
		}()
	}
	wg.Wait()
}

func BenchmarkCompressUpstreamRequestBodyPooled_2MBBase64(b *testing.B) {
	rawPayload := buildHighEntropyBase64JSON(1536 * 1024) // ~2 MiB base64 JSON (~1.5 MiB compressed)
	b.SetBytes(int64(len(rawPayload)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req, err := http.NewRequest(http.MethodPost, "https://relay.example.org/v1/messages", bytes.NewReader(rawPayload))
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		pooled, _, ok := compressUpstreamRequestBodyPooled(req, 4096)
		if !ok || pooled == nil || len(pooled.bytes()) == 0 {
			b.Fatal("expected pooled compressed output")
		}
		pooled.release()
	}
}

func BenchmarkCompressUpstreamRequestBodyPooled_1MBIncompressible(b *testing.B) {
	rawPayload := make([]byte, 1024*1024)
	var state uint64 = 0x517cc1b727220a95
	for i := range rawPayload {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		rawPayload[i] = byte(state)
	}
	b.SetBytes(int64(len(rawPayload)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req, err := http.NewRequest(http.MethodPost, "https://relay.example.org/v1/messages", bytes.NewReader(rawPayload))
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if _, _, ok := compressUpstreamRequestBodyPooled(req, 4096); ok {
			b.Fatal("expected incompressible fallback")
		}
	}
}

func normalizeUpstreamGzipOrigin(u *url.URL) (string, string, bool) {
	var stackBuf [256]byte
	b, hostStart, ok := appendNormalizedUpstreamGzipOrigin(stackBuf[:0], u)
	if !ok {
		return "", "", false
	}
	s := string(b)
	return s, s[hostStart:], true
}

func TestHTTPUpstreamRequestGzipAuto_ProbesCachesSupportedAndReprobesAfterTTL(t *testing.T) {
	rawPayload := buildLargePromptJSON(350)
	var (
		gzipHits  atomic.Int32
		plainHits atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Encoding") == "gzip" {
			gzipHits.Add(1)
			gz, err := gzip.NewReader(r.Body)
			require.NoError(t, err)
			decoded, err := io.ReadAll(gz)
			require.NoError(t, err)
			require.NoError(t, gz.Close())
			require.Equal(t, rawPayload, decoded)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"gzip"}`))
			return
		}
		plainHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":"plain"}`))
	}))
	defer srv.Close()

	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipAuto:     true,
			UpstreamRequestGzipMinBytes: 4096,
		},
		Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
	}).(*httpUpstreamService)
	require.True(t, ok)

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	state := svc.getRequestGzipState()
	require.NotNil(t, state)
	state.nowFn = func() time.Time { return now }

	// First request auto-probes with gzip (no manual allowlist) and caches supported for 24h.
	req1, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := svc.Do(req1, "", 1, 1)
	require.NoError(t, err)
	b1, err := io.ReadAll(resp1.Body)
	require.NoError(t, err)
	_ = resp1.Body.Close()
	require.Equal(t, http.StatusOK, resp1.StatusCode)
	require.Equal(t, `{"ok":"gzip"}`, string(b1))
	require.Equal(t, int32(1), gzipHits.Load())
	require.Equal(t, int32(0), plainHits.Load())

	// Subsequent requests within 24h TTL compress directly on lock-free hot path.
	now = now.Add(12 * time.Hour)
	for i := 0; i < 4; i++ {
		req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		require.NoError(t, reqErr)
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := svc.Do(req, "", 1, 1)
		require.NoError(t, doErr)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	}
	require.Equal(t, int32(5), gzipHits.Load())
	require.Equal(t, int32(0), plainHits.Load())

	// After 24h TTL expires, origin cleanly re-probes and re-caches supported.
	now = now.Add(12*time.Hour + time.Second)
	reqAfter, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	reqAfter.Header.Set("Content-Type", "application/json")
	respAfter, err := svc.Do(reqAfter, "", 1, 1)
	require.NoError(t, err)
	_ = respAfter.Body.Close()
	require.Equal(t, http.StatusOK, respAfter.StatusCode)
	require.Equal(t, int32(6), gzipHits.Load())
	require.Equal(t, int32(0), plainHits.Load())
}

func TestHTTPUpstreamRequestGzipAuto_415FallbackNegativeCacheAndSame415NoFalseNegative(t *testing.T) {
	rawPayload := buildLargePromptJSON(300)

	t.Run("415_fallback_succeeds_and_negative_caches_6h", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			plainHits.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, rawPayload, body)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"auto-415-fallback"}`))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		state := svc.getRequestGzipState()
		require.NotNil(t, state)
		state.nowFn = func() time.Time { return now }

		// Request 1: gzip 415 -> transparent plaintext replay returns 200 OK.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		b1, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusOK, resp1.StatusCode)
		require.Equal(t, `{"ok":"auto-415-fallback"}`, string(b1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Request 2 at +5h (within 6h negative cache TTL): goes straight plaintext, zero 415 RTT.
		now = now.Add(5 * time.Hour)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())

		// Request 3 after 6h TTL expires: re-probes gzip once.
		now = now.Add(time.Hour + time.Second)
		req3, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req3.Header.Set("Content-Type", "application/json")
		resp3, err := svc.Do(req3, "", 1, 1)
		require.NoError(t, err)
		_ = resp3.Body.Close()
		require.Equal(t, http.StatusOK, resp3.StatusCode)
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(3), plainHits.Load())
	})

	t.Run("same_415_on_plaintext_does_not_poison_origin_as_unsupported", func(t *testing.T) {
		var always415 atomic.Bool
		always415.Store(true)
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
			} else {
				plainHits.Add(1)
			}
			if always415.Load() {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		// Endpoint returns 415 for both gzip and plaintext -> must NOT mark origin unsupported.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/odd-route", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusUnsupportedMediaType, resp1.StatusCode)
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Next request to a normal route on the same origin still tries gzip and learns supported.
		always415.Store(false)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
	})
}

func TestHTTPUpstreamRequestGzipAuto_400And422ClassificationAndAntiFalseNegative(t *testing.T) {
	rawPayload := buildLargePromptJSON(300)

	t.Run("ordinary_business_400_during_probe_verifies_plaintext_then_skips_replay_once_supported", func(t *testing.T) {
		var mode atomic.Int32 // 0 = business 400, 1 = 200 OK
		var gzipHits, plainHits atomic.Int32
		business400 := `{"error":{"type":"invalid_request_error","message":"This model's maximum context length is 128000 tokens."}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
			} else {
				plainHits.Add(1)
			}
			if mode.Load() == 1 {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(business400))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		// Request 1 (probe): ordinary business 400 replays plaintext once to verify it is not a
		// silent gzip parse rejection, preserves body losslessly, and leaves cache uncached (neither
		// falsely Supported nor falsely Unsupported).
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp1.StatusCode)
		require.Equal(t, business400, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
		require.Nil(t, svc.getRequestGzipState().cacheSnap.Load())

		// Request 2 (200 OK): confirms gzip support and caches Supported.
		mode.Store(1)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		originKey, _, hasOrigin := normalizeUpstreamGzipOrigin(req2.URL)
		require.True(t, hasOrigin)
		snap := svc.getRequestGzipState().cacheSnap.Load()
		require.NotNil(t, snap)
		require.Equal(t, upstreamGzipOriginSupported, (*snap)[originKey].status)

		// Request 3 (already Supported): ordinary business 400 does NOT replay plaintext.
		mode.Store(0)
		req3, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req3.Header.Set("Content-Type", "application/json")
		resp3, err := svc.Do(req3, "", 1, 1)
		require.NoError(t, err)
		got3, err := io.ReadAll(resp3.Body)
		require.NoError(t, err)
		_ = resp3.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp3.StatusCode)
		require.Equal(t, business400, string(got3))
		require.Equal(t, int32(3), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
	})

	t.Run("identical_business_400_on_plaintext_does_not_mark_unsupported", func(t *testing.T) {
		var mode atomic.Int32 // 0 = both gzip & plain return same 400 mentioning "decompress", 1 = 200 OK
		var gzipHits, plainHits atomic.Int32
		same400 := `{"error":{"type":"invalid_request_error","message":"failed to decompress user attachment"}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
			} else {
				plainHits.Add(1)
			}
			if mode.Load() == 0 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(same400))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		// Request 1: trigger phrase causes plaintext replay, plaintext returns exact same 400 ->
		// response body is lossless AND origin is NOT marked unsupported.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp1.StatusCode)
		require.Equal(t, same400, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Request 2: origin was NOT poisoned as unsupported, so it still probes gzip and caches supported.
		mode.Store(1)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
	})

	t.Run("gzip_400_followed_by_different_business_400_marks_unsupported_and_preserves_plain_body", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		plainBusiness400 := `{"error":{"type":"invalid_request_error","message":"max_tokens exceeded"}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"request body is empty"}`))
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(plainBusiness400))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp1.StatusCode)
		require.Equal(t, plainBusiness400, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Next request skips gzip due to negative cache.
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())
	})

	t.Run("plaintext_replay_429_or_5xx_is_inconclusive", func(t *testing.T) {
		for _, plainStatus := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
			var mode atomic.Int32 // 0 = gzip 400 + plain transient error, 1 = both 200
			var gzipHits, plainHits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Content-Encoding") == "gzip" {
					gzipHits.Add(1)
				} else {
					plainHits.Add(1)
				}
				if mode.Load() == 0 {
					if r.Header.Get("Content-Encoding") == "gzip" {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write([]byte(`{"error":"request body is empty"}`))
						return
					}
					w.WriteHeader(plainStatus)
					_, _ = w.Write([]byte(`{"error":"temporarily unavailable"}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":"recovered"}`))
			}))
			defer srv.Close()

			svc, ok := NewHTTPUpstream(&config.Config{
				Gateway: config.GatewayConfig{
					ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
					UpstreamRequestGzipAuto:     true,
					UpstreamRequestGzipMinBytes: 4096,
				},
				Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
			}).(*httpUpstreamService)
			require.True(t, ok)

			// Gzip 400 triggers a plaintext replay; the replay's transient 429/5xx must not
			// be treated as proof that the origin rejects gzip.
			req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
			req1.Header.Set("Content-Type", "application/json")
			resp1, err := svc.Do(req1, "", 1, 1)
			require.NoError(t, err)
			_ = resp1.Body.Close()
			require.Equal(t, plainStatus, resp1.StatusCode)
			require.Equal(t, int32(1), gzipHits.Load())
			require.Equal(t, int32(1), plainHits.Load())
			require.Nil(t, svc.getRequestGzipState().cacheSnap.Load())

			// Once the upstream recovers, the next request still probes gzip and learns supported.
			mode.Store(1)
			req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
			req2.Header.Set("Content-Type", "application/json")
			resp2, err := svc.Do(req2, "", 1, 1)
			require.NoError(t, err)
			_ = resp2.Body.Close()
			require.Equal(t, http.StatusOK, resp2.StatusCode)
			require.Equal(t, int32(2), gzipHits.Load())
			require.Equal(t, int32(1), plainHits.Load())
		}

		// Direct checks for both 400/422 and 415/501 fallback paths.
		for _, gzipStatus := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity, http.StatusUnsupportedMediaType, http.StatusNotImplemented} {
			for _, plainStatus := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
				require.False(t, confirmPlaintextFallbackProvesGzipUnsupported(
					gzipStatus,
					[]byte(`{"error":"request body is empty"}`),
					&http.Response{
						StatusCode: plainStatus,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":"temporarily unavailable"}`)),
					},
					nil,
				))
			}
		}
	})

	t.Run("422_utf8_decode_error_and_accept_encoding_identity_trigger_fallback", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"detail":"'utf-8' codec can't decode byte 0x8b in position 1"}`))
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"422-fallback"}`))
		}))
		defer srv.Close()

		svc := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		})

		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		b1, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusOK, resp1.StatusCode)
		require.Equal(t, `{"ok":"422-fallback"}`, string(b1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Direct classifier checks for added signatures and business 400 non-matches.
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"Illegal character ((CTRL-CHAR, code 31))"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"stream did not contain valid UTF-8"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"unexpected end of JSON input"}`)))
		require.False(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"Invalid 'messages[0].content': empty string"}`)))
		require.False(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"invalid JSON in tool arguments"}`)))
		require.False(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":{"message":"Failed to deserialize the JSON body into the target type: messages[1]: unknown variant 'tool_use'"}}`)))
		require.False(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":{"message":"Response input messages must contain the word 'json' in some form to use 'text.format' of type 'json_object'"}}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":{"message":"Request body must be JSON.","type":"invalid_request_error"}}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"detail":"request body must be json"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":{"code":"INVALID_PARAM","message":"Invalid request: Invalid request: invalid JSON request body","request_id":"46c50381"}}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"Failed to parse the request body as JSON"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"Malformed JSON"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"invalid JSON"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`invalid json`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"detail":"Expecting value: line 1 column 1 (char 0)"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"expected value at line 1 column 1"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"Unexpected token in JSON at position 0"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"解析请求体失败"}`)))
		require.True(t, looksLikeUnsupportedGzipBadRequest([]byte(`{"error":"JSON 格式错误"}`)))

		// RFC 7694 Accept-Encoding: identity on 400 triggers fallback.
		respIdentity := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Accept-Encoding": {"identity"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"bad request"}`)),
		}
		require.True(t, shouldFallbackGzipResponse(respIdentity))
	})

	t.Run("gzip_400_generic_must_be_json_triggers_plaintext_fallback_and_negative_cache", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		const mustBeJSON = `{"error":{"message":"Request body must be JSON.","type":"invalid_request_error"}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(mustBeJSON))
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"plain-after-must-be-json"}`))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/chat/completions", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusOK, resp1.StatusCode)
		require.Equal(t, `{"ok":"plain-after-must-be-json"}`, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Negative cache: the next large request goes out as plaintext directly.
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/chat/completions", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())
	})

	t.Run("gzip_400_invalid_json_request_body_on_images_edits_triggers_plaintext_fallback_and_negative_cache", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		const invalidJSONBody = `{"error":{"code":"INVALID_PARAM","message":"Invalid request: Invalid request: invalid JSON request body","request_id":"46c50381"}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(invalidJSONBody))
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"created":1797529736,"data":[{"b64_json":"ok"}]}`))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		// First large JSON /v1/images/edits request probes gzip, gets INVALID_PARAM invalid JSON request body,
		// transparently replays plaintext and returns 200 OK while caching the origin as unsupported.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/images/edits", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusOK, resp1.StatusCode)
		require.Equal(t, `{"created":1797529736,"data":[{"b64_json":"ok"}]}`, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		originKey, _, hasOrigin := normalizeUpstreamGzipOrigin(req1.URL)
		require.True(t, hasOrigin)
		snap := svc.getRequestGzipState().cacheSnap.Load()
		require.NotNil(t, snap)
		require.Equal(t, upstreamGzipOriginUnsupported, (*snap)[originKey].status)

		// Next large JSON /v1/images/generations request skips gzip immediately.
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/images/generations", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())
	})

	t.Run("gzip_400_invalid_json_request_body_on_already_supported_origin_recovers_and_flips_unsupported", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				if r.URL.Path == "/v1/images/edits" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"code":"INVALID_PARAM","message":"Invalid request: Invalid request: invalid JSON request body","request_id":"69460ae3"}}`))
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":"chat-gzip"}`))
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":"edits-plain"}`))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		// Step 1: /v1/chat/completions succeeds with gzip -> origin cached as supported.
		reqChat, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/chat/completions", bytes.NewReader(rawPayload))
		reqChat.Header.Set("Content-Type", "application/json")
		respChat, err := svc.Do(reqChat, "", 1, 1)
		require.NoError(t, err)
		_ = respChat.Body.Close()
		require.Equal(t, http.StatusOK, respChat.StatusCode)

		// Step 2: /v1/images/edits on same origin rejects gzip -> replays plaintext, returns 200, and flips origin unsupported.
		reqEdit1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/images/edits", bytes.NewReader(rawPayload))
		reqEdit1.Header.Set("Content-Type", "application/json")
		respEdit1, err := svc.Do(reqEdit1, "", 1, 1)
		require.NoError(t, err)
		gotEdit1, err := io.ReadAll(respEdit1.Body)
		require.NoError(t, err)
		_ = respEdit1.Body.Close()
		require.Equal(t, http.StatusOK, respEdit1.StatusCode)
		require.Equal(t, `{"ok":"edits-plain"}`, string(gotEdit1))
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Step 3: Next /v1/images/edits goes straight plaintext without hitting gzip 400.
		reqEdit2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/images/edits", bytes.NewReader(rawPayload))
		reqEdit2.Header.Set("Content-Type", "application/json")
		respEdit2, err := svc.Do(reqEdit2, "", 1, 1)
		require.NoError(t, err)
		_ = respEdit2.Body.Close()
		require.Equal(t, http.StatusOK, respEdit2.StatusCode)
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())
	})

	t.Run("gzip_and_plain_both_return_invalid_json_body_with_distinct_request_ids_does_not_poison_origin", func(t *testing.T) {
		var mode atomic.Int32
		var seq atomic.Int32
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
			} else {
				plainHits.Add(1)
			}
			if mode.Load() == 0 {
				id := seq.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"error":{"code":"INVALID_PARAM","message":"Invalid request: invalid JSON request body","request_id":"req-%d"}}`, id)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		// Both gzip and plaintext fail with invalid JSON request body (distinct request_id) -> must NOT mark unsupported.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/images/edits", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusBadRequest, resp1.StatusCode)
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
		require.Nil(t, svc.getRequestGzipState().cacheSnap.Load())

		// Next healthy request still probes gzip and caches supported.
		mode.Store(1)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/images/edits", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
	})

	t.Run("gzip_400_plaintext_422_same_invalid_json_body_does_not_poison_origin", func(t *testing.T) {
		var seq atomic.Int32
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := seq.Add(1)
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
			} else {
				plainHits.Add(1)
				w.WriteHeader(http.StatusUnprocessableEntity)
			}
			_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid JSON request body","request_id":"req-%d"}}`, id)
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		// Gzip returns 400 and the plaintext replay returns 422 with the same parse
		// error (distinct request_id) -> must NOT mark the origin unsupported.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/images/edits", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusUnprocessableEntity, resp1.StatusCode)
		require.Equal(t, `{"error":{"message":"invalid JSON request body","request_id":"req-2"}}`, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
		require.Nil(t, svc.getRequestGzipState().cacheSnap.Load())

		// Direct boundary checks for the 400/422 cross-status decision.
		require.False(t, confirmPlaintextFallbackProvesGzipUnsupported(
			http.StatusBadRequest,
			[]byte(`{"error":"invalid JSON request body","request_id":"a"}`),
			&http.Response{
				StatusCode: http.StatusUnprocessableEntity,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":"invalid JSON request body","request_id":"b"}`)),
			},
			nil,
		))
		require.True(t, confirmPlaintextFallbackProvesGzipUnsupported(
			http.StatusBadRequest,
			[]byte(`{"error":"invalid JSON request body"}`),
			&http.Response{
				StatusCode: http.StatusUnprocessableEntity,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":"missing field: messages"}`)),
			},
			nil,
		))
	})

	t.Run("arbitrary_unknown_vendor_400_on_probe_recovers_on_plaintext_and_caches_unsupported", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				// Arbitrary vendor error NOT in any phrase list.
				_, _ = w.Write([]byte(`{"code":400,"msg":"自定义参数校验失败"}`))
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"resp_plain_ok"}`))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/responses", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusOK, resp1.StatusCode)
		require.Equal(t, `{"id":"resp_plain_ok"}`, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		originKey, _, hasOrigin := normalizeUpstreamGzipOrigin(req1.URL)
		require.True(t, hasOrigin)
		snap := svc.getRequestGzipState().cacheSnap.Load()
		require.NotNil(t, snap)
		require.Equal(t, upstreamGzipOriginUnsupported, (*snap)[originKey].status)

		// Next request skips gzip directly.
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/responses", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())
	})

	t.Run("missing_model_400_on_gzip_recovers_and_does_not_false_negative_when_both_fail", func(t *testing.T) {
		var gzipHits, plainHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":"missing_model","message":"model is required","type":"invalid_request_error"}}`))
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"resp_8token_ok"}`))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		// Even if origin was previously marked Supported, missing_model still triggers plaintext recovery.
		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/responses", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		originKey, _, hasOrigin := normalizeUpstreamGzipOrigin(req1.URL)
		require.True(t, hasOrigin)
		svc.getRequestGzipState().markSupported(originKey)

		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		got1, err := io.ReadAll(resp1.Body)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusOK, resp1.StatusCode)
		require.Equal(t, `{"id":"resp_8token_ok"}`, string(got1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())
		snap := svc.getRequestGzipState().cacheSnap.Load()
		require.Equal(t, upstreamGzipOriginUnsupported, (*snap)[originKey].status)
	})

	t.Run("inconclusive_401_429_502_releases_probe_without_marking_supported", func(t *testing.T) {
		var status atomic.Int32
		status.Store(http.StatusTooManyRequests)
		var gzipHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
			}
			w.WriteHeader(int(status.Load()))
		}))
		defer srv.Close()

		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)

		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		resp1, err := svc.Do(req1, "", 1, 1)
		require.NoError(t, err)
		_ = resp1.Body.Close()
		require.Equal(t, http.StatusTooManyRequests, resp1.StatusCode)
		require.Equal(t, int32(1), gzipHits.Load())

		// Cache must have released probe slot (no supported/probing entry left behind).
		require.Nil(t, svc.getRequestGzipState().cacheSnap.Load())

		// Next 200 OK request probes cleanly and locks in supported.
		status.Store(http.StatusOK)
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		resp2, err := svc.Do(req2, "", 1, 1)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Equal(t, http.StatusOK, resp2.StatusCode)
		require.Equal(t, int32(2), gzipHits.Load())
		require.NotNil(t, svc.getRequestGzipState().cacheSnap.Load())
	})
}

func TestHTTPUpstreamRequestGzipAuto_ProbeTransportFallbackAndSafetyGuards(t *testing.T) {
	rawPayload := buildLargePromptJSON(300)

	t.Run("fast_protocol_drop_during_probe_falls_back_and_caches_unsupported", func(t *testing.T) {
		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
		}).(*httpUpstreamService)
		require.True(t, ok)

		var gzipHits, plainHits atomic.Int32
		client := &http.Client{
			Transport: gzipRetryRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				if r.Header.Get("Content-Encoding") == "gzip" {
					gzipHits.Add(1)
					return nil, errors.New("http2: stream error: stream ID 1; PROTOCOL_ERROR")
				}
				plainHits.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"ok":"transport-fallback"}`)),
					Request:    r,
				}, nil
			}),
		}

		req1, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://drop-gzip.example.com/v1/messages", bytes.NewReader(rawPayload))
		req1.Header.Set("Content-Type", "application/json")
		_, resp1, release1, err := svc.executeRequestWithOptionalGzip(client, req1)
		require.NoError(t, err)
		b1, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		release1()
		require.Equal(t, http.StatusOK, resp1.StatusCode)
		require.Equal(t, `{"ok":"transport-fallback"}`, string(b1))
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(1), plainHits.Load())

		// Origin is now negatively cached -> second request goes straight plaintext.
		req2, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://drop-gzip.example.com/v1/messages", bytes.NewReader(rawPayload))
		req2.Header.Set("Content-Type", "application/json")
		_, resp2, release2, err := svc.executeRequestWithOptionalGzip(client, req2)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		release2()
		require.Equal(t, int32(1), gzipHits.Load())
		require.Equal(t, int32(2), plainHits.Load())
	})

	t.Run("transport_drop_on_both_gzip_and_plain_does_not_mark_unsupported", func(t *testing.T) {
		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
		}).(*httpUpstreamService)
		require.True(t, ok)

		client := &http.Client{
			Transport: gzipRetryRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				return nil, io.EOF
			}),
		}
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://flaky.example.com/v1/messages", bytes.NewReader(rawPayload))
		req.Header.Set("Content-Type", "application/json")
		_, _, release, err := svc.executeRequestWithOptionalGzip(client, req)
		release()
		require.ErrorIs(t, err, io.EOF)
		require.Nil(t, svc.getRequestGzipState().cacheSnap.Load())
	})

	t.Run("timeout_dial_error_or_already_supported_eof_never_replays_plaintext", func(t *testing.T) {
		svc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
		}).(*httpUpstreamService)
		require.True(t, ok)

		var calls atomic.Int32
		client := &http.Client{
			Transport: gzipRetryRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				return nil, context.DeadlineExceeded
			}),
		}
		reqTimeout, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://timeout.example.com/v1/messages", bytes.NewReader(rawPayload))
		reqTimeout.Header.Set("Content-Type", "application/json")
		_, _, rel1, err := svc.executeRequestWithOptionalGzip(client, reqTimeout)
		rel1()
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, int32(1), calls.Load(), "timeout must never replay plaintext")

		// Already-supported origin hitting EOF must NOT replay plaintext (prevents double-billing).
		svc.getRequestGzipState().markSupported("https://known-ok.example.com:443")
		calls.Store(0)
		eofClient := &http.Client{
			Transport: gzipRetryRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				return nil, io.EOF
			}),
		}
		reqSupportedEOF, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://known-ok.example.com/v1/messages", bytes.NewReader(rawPayload))
		reqSupportedEOF.Header.Set("Content-Type", "application/json")
		_, _, rel2, err := svc.executeRequestWithOptionalGzip(eofClient, reqSupportedEOF)
		rel2()
		require.ErrorIs(t, err, io.EOF)
		require.Equal(t, int32(1), calls.Load(), "already-supported origin must not replay on EOF")

		// Slow transport drop (>5s) must never replay plaintext.
		require.False(t, shouldFallbackGzipTransportError(io.EOF, upstreamRequestGzipProbeTransportMaxWait+time.Second))
		// Dial/DNS/TLS errors must never replay plaintext.
		require.False(t, shouldFallbackGzipTransportError(errors.New("dial tcp 198.51.100.1:443: connect: connection refused"), 10*time.Millisecond))
		require.False(t, shouldFallbackGzipTransportError(errors.New("tls: handshake failure"), 10*time.Millisecond))
	})
}

func TestHTTPUpstreamRequestGzipAuto_SingleFlightNoProbeStormAndAllowlistPriority(t *testing.T) {
	rawPayload := buildLargePromptJSON(300)

	t.Run("unknown_origin_single_flight_probe_prevents_probe_storm", func(t *testing.T) {
		probeStarted := make(chan struct{})
		releaseProbe := make(chan struct{})
		var gzipHits, plainHits atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			if r.Header.Get("Content-Encoding") == "gzip" {
				if gzipHits.Add(1) == 1 {
					close(probeStarted)
					<-releaseProbe
				}
				w.WriteHeader(http.StatusOK)
				return
			}
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		svc := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		})

		// Start request #1 which holds the single probe lease.
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
			req.Header.Set("Content-Type", "application/json")
			resp, err := svc.Do(req, "", 1, 16)
			require.NoError(t, err)
			_ = resp.Body.Close()
		}()
		<-probeStarted

		// While probe #1 is in-flight, 8 concurrent sibling requests must NOT block and must go plaintext.
		for i := 0; i < 8; i++ {
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
			req.Header.Set("Content-Type", "application/json")
			resp, err := svc.Do(req, "", int64(i+2), 16)
			require.NoError(t, err)
			_ = resp.Body.Close()
		}
		require.Equal(t, int32(1), gzipHits.Load(), "only one in-flight probe allowed per unknown origin")
		require.Equal(t, int32(8), plainHits.Load(), "concurrent siblings must pass through plaintext without blocking")

		close(releaseProbe)
		wg.Wait()

		// Once probe completes, subsequent requests all compress.
		reqAfter, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/messages", bytes.NewReader(rawPayload))
		reqAfter.Header.Set("Content-Type", "application/json")
		respAfter, err := svc.Do(reqAfter, "", 1, 16)
		require.NoError(t, err)
		_ = respAfter.Body.Close()
		require.Equal(t, int32(2), gzipHits.Load())
		require.Equal(t, int32(8), plainHits.Load())
	})

	t.Run("explicit_auto_false_and_ctx_disable_bypass_and_allowlist_priority", func(t *testing.T) {
		var lastEncoding atomic.Value
		srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lastEncoding.Store(r.Header.Get("Content-Encoding"))
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		defer srvA.Close()
		srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lastEncoding.Store(r.Header.Get("Content-Encoding"))
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		defer srvB.Close()

		parsedA, err := url.Parse(srvA.URL)
		require.NoError(t, err)

		// Auto=false + empty hosts -> state is nil, never compresses.
		disabledSvc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     false,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)
		require.Nil(t, disabledSvc.getRequestGzipState())

		// Auto=false + allowlist=[srvA] -> srvA compresses, srvB skips.
		allowlistOnlySvc := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     false,
				UpstreamRequestGzipHosts:    []string{parsedA.Host},
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		})
		reqA, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srvA.URL+"/v1/messages", bytes.NewReader(rawPayload))
		reqA.Header.Set("Content-Type", "application/json")
		respA, err := allowlistOnlySvc.Do(reqA, "", 1, 1)
		require.NoError(t, err)
		_ = respA.Body.Close()
		require.Equal(t, "gzip", lastEncoding.Load())

		reqB, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srvB.URL+"/v1/messages", bytes.NewReader(rawPayload))
		reqB.Header.Set("Content-Type", "application/json")
		respB, err := allowlistOnlySvc.Do(reqB, "", 1, 1)
		require.NoError(t, err)
		_ = respB.Body.Close()
		require.Equal(t, "", lastEncoding.Load())

		// Auto=true + WithHTTPUpstreamRequestGzipDisabled(ctx) skips compression and leaves cache untouched.
		autoSvc, ok := NewHTTPUpstream(&config.Config{
			Gateway: config.GatewayConfig{
				ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
				UpstreamRequestGzipAuto:     true,
				UpstreamRequestGzipMinBytes: 4096,
			},
			Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
		}).(*httpUpstreamService)
		require.True(t, ok)
		reqCtxDisabled, _ := http.NewRequestWithContext(
			service.WithHTTPUpstreamRequestGzipDisabled(context.Background()),
			http.MethodPost,
			srvB.URL+"/v1/messages",
			bytes.NewReader(rawPayload),
		)
		reqCtxDisabled.Header.Set("Content-Type", "application/json")
		respDisabled, err := autoSvc.Do(reqCtxDisabled, "", 1, 1)
		require.NoError(t, err)
		_ = respDisabled.Body.Close()
		require.Equal(t, "", lastEncoding.Load())
		require.Nil(t, autoSvc.getRequestGzipState().cacheSnap.Load())

		// Incompressible body on unknown origin must immediately release its probe slot.
		incompressible := make([]byte, 8192)
		_, err = rand.Read(incompressible)
		require.NoError(t, err)
		reqIncomp, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srvB.URL+"/v1/messages", bytes.NewReader(incompressible))
		reqIncomp.Header.Set("Content-Type", "application/json")
		respIncomp, err := autoSvc.Do(reqIncomp, "", 1, 1)
		require.NoError(t, err)
		_ = respIncomp.Body.Close()
		require.Equal(t, "", lastEncoding.Load())
		require.Nil(t, autoSvc.getRequestGzipState().cacheSnap.Load(), "incompressible payload must release probe lease immediately")
	})
}

func TestHTTPUpstreamRequestGzipAuto_BoundedCacheEvictionAndOriginNormalization(t *testing.T) {
	state := newUpstreamRequestGzipState(nil, 4096, true)
	require.NotNil(t, state)
	state.maxEntries = 4

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	state.nowFn = func() time.Time { return now }

	mustURL := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		return u
	}

	// Origin normalization: case, trailing dot, default port, and canonical IPv6 collapse;
	// scheme and non-default port remain isolated.
	k1, _, ok1 := normalizeUpstreamGzipOrigin(mustURL("https://API.EXAMPLE.COM.:443/v1/messages"))
	k2, _, ok2 := normalizeUpstreamGzipOrigin(mustURL("https://api.example.com/v1/responses"))
	k3, _, ok3 := normalizeUpstreamGzipOrigin(mustURL("http://api.example.com/v1/responses"))
	k4, _, ok4 := normalizeUpstreamGzipOrigin(mustURL("https://api.example.com:8443/v1/responses"))
	k5, _, ok5 := normalizeUpstreamGzipOrigin(mustURL("https://[2001:0DB8:0000::0001]/v1/messages"))
	require.True(t, ok1 && ok2 && ok3 && ok4 && ok5)
	require.Equal(t, "https://api.example.com:443", k1)
	require.Equal(t, k1, k2)
	require.Equal(t, "http://api.example.com:80", k3)
	require.Equal(t, "https://api.example.com:8443", k4)
	require.Equal(t, "https://[2001:db8::1]:443", k5)

	// Fill up to maxEntries=4 with increasing timestamps.
	state.markSupported("https://origin-1.example.com:443")
	now = now.Add(time.Minute)
	state.markUnsupported("https://origin-2.example.com:443", false)
	now = now.Add(time.Minute)
	state.markSupported("https://origin-3.example.com:443")
	now = now.Add(time.Minute)
	// Active probe entry (4th slot) must be preserved over older non-probing entries on eviction.
	probeKey, _, mode, probeID := state.acquireAttempt(mustURL("https://origin-4.example.com/v1/messages"))
	require.Equal(t, upstreamGzipAttemptProbe, mode)
	require.NotZero(t, probeID)
	require.Equal(t, "https://origin-4.example.com:443", probeKey)

	// Inserting 5th origin must evict oldest non-probing entry (origin-1) and keep len <= maxEntries.
	now = now.Add(time.Second)
	state.markSupported("https://origin-5.example.com:443")
	snap := state.cacheSnap.Load()
	require.NotNil(t, snap)
	require.LessOrEqual(t, len(*snap), 4)
	_, hasOrigin1 := (*snap)["https://origin-1.example.com:443"]
	require.False(t, hasOrigin1, "oldest non-probing entry must be evicted")
	_, hasProbe := (*snap)["https://origin-4.example.com:443"]
	require.True(t, hasProbe, "active probing entry must be preserved over older non-probing entries")

	// Expired entries are purged before evicting live entries.
	now = now.Add(7 * time.Hour) // origin-2 (6h unsupported) and origin-4 (60s probe) are now expired
	state.markSupported("https://origin-6.example.com:443")
	snap = state.cacheSnap.Load()
	require.NotNil(t, snap)
	require.LessOrEqual(t, len(*snap), 4)
	_, hasOrigin2 := (*snap)["https://origin-2.example.com:443"]
	require.False(t, hasOrigin2, "expired unsupported entry should be swept first")
	_, hasOrigin3 := (*snap)["https://origin-3.example.com:443"]
	require.True(t, hasOrigin3, "live supported entry should survive when expired entries exist")

	// Stale probeID release must never delete a newer entry.
	state.releaseProbe(probeKey, probeID)
	require.Equal(t, len(state.entries), len(*state.cacheSnap.Load()))
}

func TestHTTPUpstreamRequestGzipAuto_FallbackReleasesPooledBufferCleanly(t *testing.T) {
	rawPayload := buildLargePromptJSON(350)
	var trackedOwner *pooledGzipBuffer
	var gzipHits, plainHits atomic.Int32

	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipAuto:     true,
			UpstreamRequestGzipMinBytes: 4096,
		},
	}).(*httpUpstreamService)
	require.True(t, ok)

	client := &http.Client{
		Transport: gzipRetryRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Content-Encoding") == "gzip" {
				gzipHits.Add(1)
				if rb, isRB := r.Body.(*releasableRequestBody); isRB {
					rb.mu.Lock()
					if prc, isPRC := rb.rc.(*pooledGzipReadCloser); isPRC {
						trackedOwner = prc.owner
					}
					rb.mu.Unlock()
				}
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				return &http.Response{
					StatusCode: http.StatusUnsupportedMediaType,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader("unsupported encoding")),
					Request:    r,
				}, nil
			}
			plainHits.Add(1)
			body, err := io.ReadAll(r.Body)
			_ = r.Body.Close()
			require.NoError(t, err)
			require.Equal(t, rawPayload, body)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Request:    r,
			}, nil
		}),
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://pool-release.example.com/v1/messages", bytes.NewReader(rawPayload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	_, resp, release, err := svc.executeRequestWithOptionalGzip(client, req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	release()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int32(1), gzipHits.Load())
	require.Equal(t, int32(1), plainHits.Load())
	require.NotNil(t, trackedOwner)
	require.Equal(t, int32(0), trackedOwner.refCount())
	require.True(t, trackedOwner.returned.Load(), "pooled gzip buffer must return cleanly on fallback")
}

func TestHTTPUpstreamRequestGzipAuto_ConcurrentMixedOriginsRaceSafety(t *testing.T) {
	rawPayload := buildLargePromptJSON(220)

	srvSupported := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Encoding") == "gzip" {
			gz, err := gzip.NewReader(r.Body)
			require.NoError(t, err)
			_, err = io.Copy(io.Discard, gz)
			require.NoError(t, err)
			require.NoError(t, gz.Close())
		} else {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srvSupported.Close()

	srv415 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv415.Close()

	srvGzip400 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid character '\\x1f' looking for beginning of value"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srvGzip400.Close()

	srvBusiness400 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_model"}`))
	}))
	defer srvBusiness400.Close()

	svc, ok := NewHTTPUpstream(&config.Config{
		Gateway: config.GatewayConfig{
			ConnectionPoolIsolation:     config.ConnectionPoolIsolationAccount,
			UpstreamRequestGzipAuto:     true,
			UpstreamRequestGzipMinBytes: 4096,
		},
		Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowPrivateHosts: true}},
	}).(*httpUpstreamService)
	require.True(t, ok)
	// Tight cache cap to simultaneously stress concurrent reads, probe claims, and eviction under -race.
	svc.getRequestGzipState().maxEntries = 3

	targets := []struct {
		url        string
		wantStatus int
	}{
		{url: srvSupported.URL + "/v1/messages", wantStatus: http.StatusOK},
		{url: srv415.URL + "/v1/messages", wantStatus: http.StatusOK},
		{url: srvGzip400.URL + "/v1/messages", wantStatus: http.StatusOK},
		{url: srvBusiness400.URL + "/v1/messages", wantStatus: http.StatusBadRequest},
	}

	var wg sync.WaitGroup
	for g := 0; g < 20; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 8; i++ {
				target := targets[(id+i)%len(targets)]
				req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target.url, bytes.NewReader(rawPayload))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				resp, err := svc.Do(req, "", int64(id+1), 8)
				require.NoError(t, err)
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				require.Equal(t, target.wantStatus, resp.StatusCode)
			}
		}(g)
	}
	wg.Wait()
	snap := svc.getRequestGzipState().cacheSnap.Load()
	if snap != nil {
		require.LessOrEqual(t, len(*snap), 3)
	}
}

func BenchmarkUpstreamRequestGzipAuto_AcquireAttemptHotPath(b *testing.B) {
	state := newUpstreamRequestGzipState(nil, 4096, true)
	state.markSupported("https://api.example.com:443")
	state.markUnsupported("http://198.51.100.10:18080", false)

	supportedURL, err := url.Parse("https://api.example.com/v1/responses")
	if err != nil {
		b.Fatal(err)
	}
	unsupportedURL, err := url.Parse("http://198.51.100.10:18080/v1/messages")
	if err != nil {
		b.Fatal(err)
	}

	b.Run("supported_domain", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _, mode, _ := state.acquireAttempt(supportedURL)
			if mode != upstreamGzipAttemptSupported {
				b.Fatalf("unexpected mode: %v", mode)
			}
		}
	})

	b.Run("unsupported_ipv4", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _, mode, _ := state.acquireAttempt(unsupportedURL)
			if mode != upstreamGzipAttemptSkip {
				b.Fatalf("unexpected mode: %v", mode)
			}
		}
	})
}
