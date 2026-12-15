package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBuildVertexGeminiURL(t *testing.T) {
	got, err := buildVertexGeminiURL("my-project", "us-central1", "gemini-3-pro", "streamGenerateContent", true)
	require.NoError(t, err)
	require.Equal(t, "https://us-central1-aiplatform.googleapis.com/v1/projects/my-project/locations/us-central1/publishers/google/models/gemini-3-pro:streamGenerateContent?alt=sse", got)
}

func TestBuildVertexGeminiURLUsesGlobalEndpointHost(t *testing.T) {
	got, err := buildVertexGeminiURL("my-project", "global", "gemini-3-flash-preview", "streamGenerateContent", true)
	require.NoError(t, err)
	require.Equal(t, "https://aiplatform.googleapis.com/v1/projects/my-project/locations/global/publishers/google/models/gemini-3-flash-preview:streamGenerateContent?alt=sse", got)
}

func TestBuildVertexAnthropicURL(t *testing.T) {
	got, err := buildVertexAnthropicURL("my-project", "us-east5", "claude-sonnet-4-5@20250929", false)
	require.NoError(t, err)
	require.Equal(t, "https://us-east5-aiplatform.googleapis.com/v1/projects/my-project/locations/us-east5/publishers/anthropic/models/claude-sonnet-4-5@20250929:rawPredict", got)
}

func TestBuildVertexAnthropicURLUsesGlobalEndpointHost(t *testing.T) {
	got, err := buildVertexAnthropicURL("my-project", "global", "claude-haiku-4-5@20251001", true)
	require.NoError(t, err)
	require.Equal(t, "https://aiplatform.googleapis.com/v1/projects/my-project/locations/global/publishers/anthropic/models/claude-haiku-4-5@20251001:streamRawPredict", got)
}

func TestNormalizeVertexAnthropicModelID(t *testing.T) {
	require.Equal(t, "claude-sonnet-4-5@20250929", normalizeVertexAnthropicModelID("claude-sonnet-4-5-20250929"))
	require.Equal(t, "claude-sonnet-4-5@20250929", normalizeVertexAnthropicModelID("claude-sonnet-4-5@20250929"))
	require.Equal(t, "claude-sonnet-4-6", normalizeVertexAnthropicModelID("claude-sonnet-4-6"))
}

func TestBuildVertexAnthropicRequestBody(t *testing.T) {
	got, err := buildVertexAnthropicRequestBody([]byte(`{"model":"claude-sonnet-4-5","anthropic_version":"2023-06-01","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	require.Equal(t, "", gjson.GetBytes(got, "model").String())
	require.Equal(t, vertexAnthropicVersion, gjson.GetBytes(got, "anthropic_version").String())
	require.Equal(t, int64(64), gjson.GetBytes(got, "max_tokens").Int())
	require.Equal(t, "hi", gjson.GetBytes(got, "messages.0.content").String())
}

func TestBuildVertexGeminiURLRejectsInvalidLocation(t *testing.T) {
	_, err := buildVertexGeminiURL("my-project", "us-central1/path", "gemini-3-pro", "generateContent", false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid vertex location")
}

func TestParseVertexServiceAccountKey(t *testing.T) {
	fakePEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("fake-vertex-key")}))
	rawBytes, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     "vertex-proj",
		"private_key_id": "kid",
		"private_key":    fakePEM,
		"client_email":   "svc@vertex-proj.iam.gserviceaccount.com",
	})
	require.NoError(t, err)
	account := &Account{
		Type:     AccountTypeServiceAccount,
		Platform: PlatformGemini,
		Credentials: map[string]any{
			"service_account_json": string(rawBytes),
		},
	}
	key, err := parseVertexServiceAccountKey(account)
	require.NoError(t, err)
	require.Equal(t, "vertex-proj", key.ProjectID)
	require.Equal(t, "svc@vertex-proj.iam.gserviceaccount.com", key.ClientEmail)
	require.Equal(t, vertexDefaultTokenURL, key.TokenURI)
	require.Equal(t, fakePEM, key.PrivateKey)
}

func TestVertexServiceAccountProxyURL(t *testing.T) {
	proxyID := int64(7)
	subA := int64(11)
	subB := int64(22)
	account := &Account{
		ProxyID: &proxyID,
		Proxy: &Proxy{
			Protocol: "http",
			Host:     "proxy.example.com",
			Port:     8080,
		},
	}

	got, err := vertexServiceAccountProxyURL(context.Background(), account, nil)
	require.NoError(t, err)
	require.Equal(t, "http://proxy.example.com:8080", got)

	got, err = vertexServiceAccountProxyURL(context.Background(), &Account{Proxy: account.Proxy}, nil)
	require.NoError(t, err)
	require.Empty(t, got)

	// E9: ProxyID != nil && Proxy == nil must fail closed (never silently fall back to direct egress).
	_, err = vertexServiceAccountProxyURL(context.Background(), &Account{ProxyID: &proxyID}, nil)
	require.ErrorIs(t, err, ErrProxyNotFound)

	// Cross-tenant subsite mismatch must also fail closed.
	_, err = vertexServiceAccountProxyURL(context.Background(), &Account{
		SubsiteID: &subA,
		ProxyID:   &proxyID,
		Proxy:     &Proxy{Protocol: "http", Host: "proxy.example.com", Port: 8080, SubsiteID: &subB},
	}, nil)
	require.ErrorIs(t, err, ErrProxyNotFound)
}

func TestVertexServiceAccountHTTPClientRecordsDependency(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	syntheticURL := withMockPublicHTTPServerForTest(t, server)

	client, err := newVertexServiceAccountHTTPClient("")
	require.NoError(t, err)
	collector := servertiming.New(time.Now())
	ctx := servertiming.WithCollector(context.Background(), collector)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, syntheticURL, nil)
	require.NoError(t, err)
	response, err := client.Do(request)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Contains(t, collector.HeaderValue(time.Now(), "bypass"), "dep_http;dur=")
}

func TestExchangeVertexServiceAccountTokenUsesProxy(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})

	seenProxyRequest := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenProxyRequest <- r.URL.String()
		require.Equal(t, "oauth2.googleapis.com", r.URL.Host)
		require.Equal(t, "/token", r.URL.Path)
		require.NoError(t, r.ParseForm())
		require.Equal(t, "urn:ietf:params:oauth:grant-type:jwt-bearer", r.PostForm.Get("grant_type"))

		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(vertexTokenResponse{
			AccessToken: "proxied-token",
			TokenType:   "Bearer",
			ExpiresIn:   3600,
		}))
	}))
	defer proxy.Close()
	syntheticProxyURL := withMockPublicHTTPServerForTest(t, proxy)

	key := &vertexServiceAccountKey{
		ClientEmail: "svc@example.iam.gserviceaccount.com",
		PrivateKey:  string(pemBytes),
		TokenURI:    "http://oauth2.googleapis.com/token",
	}

	ctx := urlvalidator.WithResolver(contextWithTestTimeout(t), func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	token, ttl, err := exchangeVertexServiceAccountToken(ctx, key, syntheticProxyURL)
	require.NoError(t, err)
	require.Equal(t, "proxied-token", token)
	require.Equal(t, 55*time.Minute, ttl)

	select {
	case got := <-seenProxyRequest:
		require.Equal(t, "http://oauth2.googleapis.com/token", got)
	default:
		t.Fatal("token request did not reach proxy")
	}
}

func contextWithTestTimeout(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestExchangeVertexServiceAccountToken_BlocksPrivateProxyRebindingRedirectsAndSanitizesDialErrors(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})
	key := &vertexServiceAccountKey{
		ClientEmail: "svc@example.iam.gserviceaccount.com",
		PrivateKey:  string(pemBytes),
		TokenURI:    "https://oauth2.googleapis.com/token",
	}
	publicTargetCtx := urlvalidator.WithResolver(contextWithTestTimeout(t), func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "oauth2.googleapis.com" {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return nil, errors.New("unexpected host")
	})

	// 1. Literal private/loopback/WireGuard HTTP & SOCKS5 proxies blocked without leaking internal IP/host.
	for _, badProxy := range []string{
		"http://127.0.0.1:18080",
		"http://10.254.0.10:8080",
		"socks5h://127.0.0.1:1080",
	} {
		_, _, err := exchangeVertexServiceAccountToken(publicTargetCtx, key, badProxy)
		require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed, "proxy=%s", badProxy)
		require.NotContains(t, err.Error(), "127.0.0.1")
		require.NotContains(t, err.Error(), "10.254.0.10")
	}

	// 2. Non-policy dial errors must not leak internal host/port details to callers/SSE.
	restoreDial := urlvalidator.SetDialOutboundAddrForTest(func(_ context.Context, _, _ string) (net.Conn, error) {
		return nil, errors.New("dial tcp 10.254.0.112:5432: connect: connection refused")
	})
	_, _, err = exchangeVertexServiceAccountToken(publicTargetCtx, key, "http://93.184.216.34:18081")
	restoreDial()
	require.Error(t, err)
	require.Equal(t, "service account token request failed", err.Error())
	require.NotContains(t, err.Error(), "10.254.0.112")
	require.NotContains(t, err.Error(), "5432")

	// 3. DNS rebinding on proxy hop blocked at dial time.
	var rebindHits atomic.Int32
	rebindCtx := urlvalidator.WithResolver(contextWithTestTimeout(t), func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "oauth2.googleapis.com" {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		if host == "rebind-vertex.example.com" {
			if rebindHits.Add(1) == 1 {
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("10.254.0.10")}, nil
		}
		return nil, errors.New("unexpected host")
	})
	restoreDial2 := urlvalidator.SetDialOutboundAddrForTest(func(_ context.Context, _, addr string) (net.Conn, error) {
		require.Equal(t, "93.184.216.34:18082", addr)
		return nil, errors.New("dial stopped")
	})
	_, _, err1 := exchangeVertexServiceAccountToken(rebindCtx, key, "http://rebind-vertex.example.com:18082")
	require.Error(t, err1)
	require.NotErrorIs(t, err1, urlvalidator.ErrOutboundTargetNotAllowed)
	_, _, err2 := exchangeVertexServiceAccountToken(rebindCtx, key, "http://rebind-vertex.example.com:18082")
	restoreDial2()
	require.ErrorIs(t, err2, urlvalidator.ErrOutboundTargetNotAllowed)

	// 4. Redirects must be blocked (never forward JWT assertion on 302).
	var redirectTargetHits atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()
	targetSynthetic := withMockPublicHTTPServerForTest(t, redirectTarget)

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSynthetic+"/steal", http.StatusFound)
	}))
	defer redirector.Close()
	redirectorSynthetic := withMockPublicHTTPServerForTest(t, redirector)

	redirectKey := *key
	redirectKey.TokenURI = redirectorSynthetic + "/token"
	_, _, err = exchangeVertexServiceAccountToken(contextWithTestTimeout(t), &redirectKey, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "returned 302")
	require.Zero(t, redirectTargetHits.Load(), "JWT bearer exchange must never follow redirects")
}

var (
	testVertexRSAPEMOnce sync.Once
	testVertexRSAPEMData string
)

func testValidVertexRSAPEM() string {
	testVertexRSAPEMOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testVertexRSAPEMData = string(pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(key),
		}))
	})
	return testVertexRSAPEMData
}
