package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

func TestUpstreamRequestIDFromHeaders_UnconfiguredAccountRecordsNothing(t *testing.T) {
	h := http.Header{}
	h.Set("X-Client-Request-ID", "sub2api-client")
	h.Set("X-Request-ID", "sub2api-local")
	h.Set("X-Oneapi-Request-Id", "oneapi-1")
	h.Set("Request-Id", "req_official")
	h.Set("xai-request-id", "xai-1")
	h.Set("x-goog-request-id", "goog-1")

	require.Equal(t, "", UpstreamRequestIDFromHeaders(nil, h))
	for _, platform := range []string{PlatformAnthropic, PlatformOpenAI, PlatformGemini, PlatformAntigravity, PlatformGrok} {
		require.Equal(t, "", UpstreamRequestIDFromHeaders(&Account{Platform: platform}, h), platform)
	}
	blank := &Account{Platform: PlatformOpenAI, Extra: map[string]any{AccountExtraUpstreamRequestIDHeader: "   "}}
	require.Equal(t, "", UpstreamRequestIDFromHeaders(blank, h))
}

func TestUpstreamRequestIDFromHeaders_ReadsOnlyConfiguredHeader(t *testing.T) {
	account := &Account{
		Platform: PlatformOpenAI,
		Extra:    map[string]any{AccountExtraUpstreamRequestIDHeader: " x-oneapi-request-id "},
	}
	h := http.Header{}
	h.Set("X-Request-ID", "passthrough-from-real-upstream")
	require.Equal(t, "", UpstreamRequestIDFromHeaders(account, h))

	h.Set("X-Oneapi-Request-Id", " oneapi-2 ")
	require.Equal(t, "oneapi-2", UpstreamRequestIDFromHeaders(account, h))
	require.Equal(t, "", UpstreamRequestIDFromHeaders(account, nil))

	official := &Account{Platform: PlatformAnthropic, Extra: map[string]any{AccountExtraUpstreamRequestIDHeader: "request-id"}}
	only := http.Header{}
	only.Set("Request-Id", "req_official")
	require.Equal(t, "req_official", UpstreamRequestIDFromHeaders(official, only))
}

func TestUsageUpstreamRequestIDPtr(t *testing.T) {
	account := &Account{Extra: map[string]any{AccountExtraUpstreamRequestIDHeader: "X-Request-ID"}}
	h := http.Header{}
	h.Set("X-Request-ID", strings.Repeat("a", 200))
	wsGot := usageUpstreamRequestIDPtr(account, h, true)
	require.NotNil(t, wsGot)
	require.Len(t, *wsGot, maxUsageUpstreamRequestIDLen)

	// WS v2 standard header & response.created response.id fallback when unconfigured.
	wsStd := http.Header{}
	wsStd.Set("x-request-id", "ws-req-std-123")
	wsStdGot := usageUpstreamRequestIDPtr(&Account{Platform: PlatformOpenAI}, wsStd, true)
	require.NotNil(t, wsStdGot)
	require.Equal(t, "ws-req-std-123", *wsStdGot)

	wsFallback := buildWSUpstreamHeaders(nil, "resp_ws_fallback_999")
	wsFallbackGot := usageUpstreamRequestIDPtr(&Account{Platform: PlatformOpenAI}, wsFallback, true)
	require.NotNil(t, wsFallbackGot)
	require.Equal(t, "resp_ws_fallback_999", *wsFallbackGot)

	// Non-WS unconfigured account still records nothing.
	require.Nil(t, usageUpstreamRequestIDPtr(account, http.Header{}, false))
	require.Nil(t, usageUpstreamRequestIDPtr(nil, h, false))
	require.Nil(t, usageUpstreamRequestIDPtr(&Account{}, h, false))

	got := usageUpstreamRequestIDPtr(account, h, false)
	require.NotNil(t, got)
	require.Len(t, *got, maxUsageUpstreamRequestIDLen)
}

func TestValidateUpstreamRequestIDHeaderExtra(t *testing.T) {
	require.NoError(t, ValidateUpstreamRequestIDHeaderExtra(nil))
	require.NoError(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{}))

	blank := map[string]any{AccountExtraUpstreamRequestIDHeader: "   "}
	require.NoError(t, ValidateUpstreamRequestIDHeaderExtra(blank))
	_, present := blank[AccountExtraUpstreamRequestIDHeader]
	require.False(t, present, "blank header name must be removed")

	valid := map[string]any{AccountExtraUpstreamRequestIDHeader: " X-Oneapi-Request-Id "}
	require.NoError(t, ValidateUpstreamRequestIDHeaderExtra(valid))
	require.Equal(t, "X-Oneapi-Request-Id", valid[AccountExtraUpstreamRequestIDHeader])

	require.Error(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{AccountExtraUpstreamRequestIDHeader: 1}))
	require.Error(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{AccountExtraUpstreamRequestIDHeader: "X Request Id"}))
	require.Error(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{AccountExtraUpstreamRequestIDHeader: "X-Request-Id:"}))
	require.Error(t, ValidateUpstreamRequestIDHeaderExtra(map[string]any{AccountExtraUpstreamRequestIDHeader: strings.Repeat("x", 65)}))
}

func TestUpstreamRequestIDFromHeaders_CaseInsensitiveAndNonCanonicalKeys(t *testing.T) {
	cases := []struct {
		name       string
		configured string
		headers    http.Header
		want       string
	}{
		{
			name:       "lowercase raw header key matched by mixed-case config",
			configured: "X-Client-Request-ID",
			headers:    http.Header{"x-client-request-id": []string{"cid-lower-1"}},
			want:       "cid-lower-1",
		},
		{
			name:       "uppercase raw header key matched by lowercase config",
			configured: "x-client-request-id",
			headers:    http.Header{"X-Client-Request-ID": []string{"cid-upper-2"}},
			want:       "cid-upper-2",
		},
		{
			name:       "all-caps raw key matched by mixed-case config",
			configured: "X-Oneapi-Request-Id",
			headers:    http.Header{"X-ONEAPI-REQUEST-ID": []string{"  oneapi-upper-3  "}},
			want:       "oneapi-upper-3",
		},
		{
			name:       "canonicalized net/http key matched by lowercase config",
			configured: "x-client-request-id",
			headers: func() http.Header {
				h := http.Header{}
				h.Set("X-Client-Request-ID", "cid-canon-4")
				return h
			}(),
			want: "cid-canon-4",
		},
		{
			name:       "skips blank leading value and reads next non-empty value",
			configured: "X-Client-Request-ID",
			headers:    http.Header{"x-client-request-id": []string{"   ", "cid-second-5"}},
			want:       "cid-second-5",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				Platform: PlatformOpenAI,
				Extra:    map[string]any{AccountExtraUpstreamRequestIDHeader: tc.configured},
			}
			require.Equal(t, tc.want, UpstreamRequestIDFromHeaders(account, tc.headers))
		})
	}
}

func TestDetectUpstreamRequestIDHeaderFromHeaders_PriorityAndFiltering(t *testing.T) {
	t.Run("sub2api header outranks generic x-request-id regardless of casing", func(t *testing.T) {
		h := http.Header{
			"x-request-id":        []string{"upstream-req-1"},
			"x-client-request-id": []string{"sub2-cid-99"},
			"cf-ray":              []string{"cf-noise"},
		}
		detected, candidates := DetectUpstreamRequestIDHeaderFromHeaders(h)
		require.Equal(t, "X-Client-Request-ID", detected)
		require.Len(t, candidates, 2)
		require.Equal(t, "X-Client-Request-ID", candidates[0].Header)
		require.Equal(t, "known", candidates[0].Source)
		require.Equal(t, "x-request-id", candidates[1].Header)
	})

	t.Run("new-api header outranks generic x-request-id", func(t *testing.T) {
		h := http.Header{
			"X-Request-Id":        []string{"req-generic"},
			"x-oneapi-request-id": []string{"20261208-oneapi"},
		}
		detected, candidates := DetectUpstreamRequestIDHeaderFromHeaders(h)
		require.Equal(t, "X-Oneapi-Request-Id", detected)
		require.Len(t, candidates, 2)
	})

	t.Run("heuristic matches custom vendor header and ignores CDN/proxy noise", func(t *testing.T) {
		h := http.Header{
			"cf-ray":               []string{"89ab"},
			"cf-request-id":        []string{"cf-id"},
			"x-envoy-request-id":   []string{"envoy-1"},
			"x-amz-cf-id":          []string{"cf-amz"},
			"X-Partner-Request-ID": []string{"partner-id-1\r\n"},
		}
		detected, candidates := DetectUpstreamRequestIDHeaderFromHeaders(h)
		require.Equal(t, "X-Partner-Request-ID", detected)
		require.Len(t, candidates, 1)
		require.Equal(t, "heuristic", candidates[0].Source)
	})

	t.Run("ignores control-char-only header values", func(t *testing.T) {
		h := http.Header{
			"X-Client-Request-ID": []string{"\r\n\t "},
			"x-request-id":        []string{"req-valid-1"},
		}
		detected, candidates := DetectUpstreamRequestIDHeaderFromHeaders(h)
		require.Equal(t, "x-request-id", detected)
		require.Len(t, candidates, 1)
	})

	t.Run("no matching headers returns empty", func(t *testing.T) {
		h := http.Header{
			"Content-Type": []string{"application/json"},
			"Cf-Ray":       []string{"89ab"},
		}
		detected, candidates := DetectUpstreamRequestIDHeaderFromHeaders(h)
		require.Empty(t, detected)
		require.Empty(t, candidates)
	})
}

type probeStubHTTPUpstream struct {
	lastReq *http.Request
	resp    *http.Response
	err     error
}

func (p *probeStubHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	p.lastReq = req
	return p.resp, p.err
}

func (p *probeStubHTTPUpstream) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	p.lastReq = req
	return p.resp, p.err
}

func TestAccountTestService_DetectUpstreamRequestIDHeader(t *testing.T) {
	t.Run("detects lowercase header on 401 preview response without API key", func(t *testing.T) {
		stub := &probeStubHTTPUpstream{
			resp: &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header: http.Header{
					"x-client-request-id": []string{"req-sub2-401"},
					"x-request-id":        []string{"req-other"},
				},
				Body: io.NopCloser(strings.NewReader(`{"error":"unauthorized"}`)),
			},
		}
		svc := &AccountTestService{
			cfg:          &config.Config{},
			httpUpstream: stub,
		}
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"base_url": "https://relay.example.com/v1",
			},
		}

		res, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.Found)
		require.Equal(t, "X-Client-Request-ID", res.DetectedHeader)
		require.Equal(t, http.StatusUnauthorized, res.StatusCode)
		require.Len(t, res.Candidates, 2)
		require.NotNil(t, stub.lastReq)
		require.Equal(t, "https://relay.example.com/v1/models", stub.lastReq.URL.String())
		require.Empty(t, stub.lastReq.Header.Get("Authorization"))
	})

	t.Run("sends auth header when API key is provided", func(t *testing.T) {
		stub := &probeStubHTTPUpstream{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"X-Oneapi-Request-Id": []string{"oneapi-200"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
			},
		}
		svc := &AccountTestService{
			cfg:          &config.Config{},
			httpUpstream: stub,
		}
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"base_url": "https://newapi.example.com",
				"api_key":  "test-key-must-not-leak",
			},
		}

		res, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
		require.NoError(t, err)
		require.True(t, res.Found)
		require.Equal(t, "X-Oneapi-Request-Id", res.DetectedHeader)
		require.Equal(t, "Bearer test-key-must-not-leak", stub.lastReq.Header.Get("Authorization"))
	})

	t.Run("rejects loopback SSRF target before dialing", func(t *testing.T) {
		prevAllow := accountTestAllowPrivateTargets.Load()
		SetAccountTestAllowPrivateTargetsForTest(false)
		t.Cleanup(func() { SetAccountTestAllowPrivateTargetsForTest(prevAllow) })

		stub := &probeStubHTTPUpstream{}
		svc := &AccountTestService{
			cfg:          &config.Config{},
			httpUpstream: stub,
		}
		account := &Account{
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"base_url": "https://127.0.0.1:8443/v1",
			},
		}

		_, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
		require.Error(t, err)
		require.Nil(t, stub.lastReq)
	})

	t.Run("rejects plaintext HTTP when probe sends credentials via api_key or header_overrides", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true

		t.Run("api_key over http", func(t *testing.T) {
			stub := &probeStubHTTPUpstream{}
			svc := &AccountTestService{cfg: cfg, httpUpstream: stub}
			account := &Account{
				Platform: PlatformKimi,
				Type:     AccountTypeAPIKey,
				Credentials: map[string]any{
					"base_url":     "http://relay.example.com/anthropic",
					"api_key":      "test-key-must-not-leak",
					"api_protocol": APIProtocolAnthropic,
				},
			}
			_, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
			require.Error(t, err)
			require.Contains(t, err.Error(), "HTTPS")
			require.Nil(t, stub.lastReq)
		})

		t.Run("credential header override over http", func(t *testing.T) {
			stub := &probeStubHTTPUpstream{}
			svc := &AccountTestService{cfg: cfg, httpUpstream: stub}
			account := &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Credentials: map[string]any{
					"base_url":                "http://relay.example.com/v1",
					"header_override_enabled": true,
					"header_overrides": map[string]any{
						"X-Custom-Token": "override-secret-value",
					},
				},
			}
			_, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
			require.Error(t, err)
			require.Contains(t, err.Error(), "HTTPS")
			require.Nil(t, stub.lastReq)
		})
	})

	t.Run("grok OAuth probe stays read-only and never triggers token refresh", func(t *testing.T) {
		stub := &probeStubHTTPUpstream{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"xai-request-id": []string{"xai-req-1"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
			},
		}
		// refreshAPI/executor intentionally nil; calling GetAccessTokenForManualTest would fail or attempt refresh.
		svc := &AccountTestService{
			cfg:               &config.Config{},
			httpUpstream:      stub,
			grokTokenProvider: &GrokTokenProvider{},
		}
		account := &Account{
			ID:       88,
			Platform: PlatformGrok,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"access_token":  "grok-readonly-token",
				"refresh_token": "grok-refresh-must-not-rotate",
				"expires_at":    "2020-01-01T00:00:00Z",
			},
		}

		res, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
		require.NoError(t, err)
		require.True(t, res.Found)
		require.Equal(t, "xai-request-id", res.DetectedHeader)
		require.NotNil(t, stub.lastReq)
		require.Equal(t, "Bearer grok-readonly-token", stub.lastReq.Header.Get("Authorization"))
		require.Equal(t, "grok-refresh-must-not-rotate", account.GetCredential("refresh_token"))
	})

	t.Run("kimi anthropic protocol probes custom base_url instead of official OpenAI endpoint", func(t *testing.T) {
		stub := &probeStubHTTPUpstream{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"X-Client-Request-ID": []string{"relay-kimi-1"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
			},
		}
		svc := &AccountTestService{
			cfg:          &config.Config{},
			httpUpstream: stub,
		}
		account := &Account{
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"base_url":     "https://relay.example.com/anthropic",
				"api_key":      "test-key-must-not-leak",
				"api_protocol": APIProtocolAnthropic,
			},
		}

		res, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
		require.NoError(t, err)
		require.True(t, res.Found)
		require.Equal(t, "X-Client-Request-ID", res.DetectedHeader)
		require.NotNil(t, stub.lastReq)
		require.Equal(t, "https://relay.example.com/anthropic/v1/models", stub.lastReq.URL.String())
		require.Equal(t, "2023-06-01", stub.lastReq.Header.Get("anthropic-version"))
		require.Equal(t, "test-key-must-not-leak", stub.lastReq.Header.Get("x-api-key"))
	})

	t.Run("gemini Code Assist OAuth with project_id returns unsupported without probing AI Studio", func(t *testing.T) {
		stub := &probeStubHTTPUpstream{}
		svc := &AccountTestService{
			cfg:          &config.Config{},
			httpUpstream: stub,
		}
		account := &Account{
			Platform: PlatformGemini,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"project_id":   "my-gcp-project",
				"access_token": "oauth-token-1",
			},
		}

		_, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
		require.Error(t, err)
		var syncErr *UpstreamModelSyncError
		require.True(t, errorsAsUpstreamModelSyncError(err, &syncErr))
		require.Equal(t, UpstreamModelSyncErrorUnsupported, syncErr.Kind)
		require.Nil(t, stub.lastReq)
	})

	t.Run("gemini AI Studio OAuth stays read-only even with auto_detect_project_id enabled", func(t *testing.T) {
		stub := &probeStubHTTPUpstream{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"x-goog-request-id": []string{"goog-req-1"}},
				Body:       io.NopCloser(strings.NewReader(`{"models":[]}`)),
			},
		}
		svc := &AccountTestService{
			cfg:                 &config.Config{},
			httpUpstream:        stub,
			geminiTokenProvider: &GeminiTokenProvider{},
		}
		account := &Account{
			ID:       77,
			Platform: PlatformGemini,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"access_token":           "oauth-token-readonly",
				"auto_detect_project_id": "true",
				"tier_id":                "existing-tier",
			},
		}

		res, err := svc.DetectUpstreamRequestIDHeader(context.Background(), account)
		require.NoError(t, err)
		require.True(t, res.Found)
		require.Equal(t, "x-goog-request-id", res.DetectedHeader)
		require.NotNil(t, stub.lastReq)
		require.Equal(t, "Bearer oauth-token-readonly", stub.lastReq.Header.Get("Authorization"))
		require.Empty(t, account.GetCredential("project_id"))
		require.Equal(t, "existing-tier", account.GetCredential("tier_id"))
	})
}
