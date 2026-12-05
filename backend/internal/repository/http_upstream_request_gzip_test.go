package repository

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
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
		"[2001:db8::1]:9443",
		"*",
		"*.wildcard.example.com",
		"bad host/path",
		"",
	}, 4096)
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

	// URL-prefixed entry normalizes to host:port.
	hostKey, ok = state.matchURL(mustURL("https://relay.example.org:8443/v1/chat/completions"))
	require.True(t, ok)
	require.Equal(t, "relay.example.org:8443", hostKey)

	// IPv6 host:port matches cleanly.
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
