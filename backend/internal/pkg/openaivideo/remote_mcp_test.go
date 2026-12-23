//go:build unit

package openaivideo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func httpResponse(status int, contentType string, body string, headers ...string) *http.Response {
	h := make(http.Header)
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestValidateUploadURL_SSRFAndAllowlist(t *testing.T) {
	validCases := []string{
		"https://estuary.blob.core.windows.net/container/video.mp4?sig=secret123",
		"https://a.b.blob.core.windows.net:443/obj?sv=2024",
		"https://files.oaiusercontent.com/file-123?se=2026",
	}
	for _, raw := range validCases {
		parsed, err := ValidateUploadURL(raw)
		require.NoError(t, err, "expected valid upload url: %s", raw)
		require.NotNil(t, parsed)
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"http scheme", "http://estuary.blob.core.windows.net/x"},
		{"bare suffix windows", "https://blob.core.windows.net/x"},
		{"bare suffix oai", "https://oaiusercontent.com/x"},
		{"non-443 port", "https://estuary.blob.core.windows.net:8443/x"},
		{"userinfo smuggling", "https://user:pass@estuary.blob.core.windows.net/x"},
		{"evil suffix bypass", "https://estuary.blob.core.windows.net.evil.com/x"},
		{"loopback ip", "https://127.0.0.1/x"},
		{"aws metadata", "https://169.254.169.254/latest/meta-data"},
		{"private rfc1918", "https://10.0.0.1/x"},
		{"backslash injection", `https://estuary.blob.core.windows.net\@evil.com/x`},
		{"control char", "https://estuary.blob.core.windows.net/x\r\nHost: evil.com"},
		{"empty label", "https://.blob.core.windows.net/x"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := ValidateUploadURL(tc.raw)
			require.Error(t, err, "expected rejection for %s", tc.raw)
			require.Nil(t, parsed)
		})
	}
}

func TestRemoteUpload_StripsAuthHeadersRetriesAndPollsFinalize(t *testing.T) {
	origSleep := sleepContext
	sleepContext = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { sleepContext = origSleep })

	var (
		putAttempts      int
		finalizeAttempts int
		seenPutHeaders   http.Header
	)
	remote := Remote{
		Token:     "oauth-token-1",
		AccountID: "acct-plus-1",
		UserAgent: "codex-cli/1.0",
		FedRAMP:   true,
		Do: func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodPost && req.URL.String() == filesURL:
				require.Equal(t, "chatgpt.com", req.Host)
				require.Equal(t, "Bearer oauth-token-1", req.Header.Get("Authorization"))
				require.Equal(t, "acct-plus-1", req.Header.Get("ChatGPT-Account-ID"))
				require.Equal(t, "true", req.Header.Get("X-OpenAI-FedRAMP"))
				return httpResponse(http.StatusOK, "application/json", `{
					"file_id": "file_abc123",
					"upload_url": "https://storage1.blob.core.windows.net/upload/file_abc123?sig=topsecret",
					"upload_headers": {
						"x-ms-meta-test": "allowed",
						"Authorization": "Bearer leaked",
						"Cookie": "session=leaked",
						"ChatGPT-Account-ID": "leaked",
						"Proxy-Authorization": "leaked"
					}
				}`), nil
			case req.Method == http.MethodPut && strings.HasPrefix(req.URL.String(), "https://storage1.blob.core.windows.net/"):
				putAttempts++
				seenPutHeaders = req.Header.Clone()
				if putAttempts == 1 {
					return httpResponse(http.StatusServiceUnavailable, "text/plain", "busy", "x-ms-retry-after-ms", "50"), nil
				}
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, []byte("mp4-bytes"), body)
				return httpResponse(http.StatusCreated, "", ""), nil
			case req.Method == http.MethodPost && req.URL.String() == filesURL+"/file_abc123/uploaded":
				finalizeAttempts++
				if finalizeAttempts == 1 {
					return httpResponse(http.StatusOK, "application/json", `{"status":"retry"}`), nil
				}
				return httpResponse(http.StatusOK, "application/json", `{"status":"success","download_url":"https://files.oaiusercontent.com/dl"}`), nil
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		},
	}

	ref, err := remote.Upload(context.Background(), []byte("mp4-bytes"), "gpt-5.4")
	require.NoError(t, err)
	require.Equal(t, "sediment://file_abc123", ref)
	require.Equal(t, 2, putAttempts)
	require.Equal(t, 2, finalizeAttempts)
	require.Equal(t, "BlockBlob", seenPutHeaders.Get("x-ms-blob-type"))
	require.Equal(t, "allowed", seenPutHeaders.Get("x-ms-meta-test"))
	require.Empty(t, seenPutHeaders.Get("Authorization"))
	require.Empty(t, seenPutHeaders.Get("Cookie"))
	require.Empty(t, seenPutHeaders.Get("ChatGPT-Account-ID"))
	require.Empty(t, seenPutHeaders.Get("Proxy-Authorization"))
}

func TestRemoteUpload_BlocksRedirectAndRedactsSignedQuery(t *testing.T) {
	remote := Remote{
		Token:     "oauth-token-1",
		AccountID: "acct-plus-1",
		Do: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPost && req.URL.String() == filesURL {
				return httpResponse(http.StatusOK, "application/json", `{
					"file_id": "file_redir",
					"upload_url": "https://storage1.blob.core.windows.net/upload/file_redir?sig=SUPER_SECRET_SAS"
				}`), nil
			}
			if req.Method == http.MethodPut {
				return httpResponse(http.StatusFound, "", "", "Location", "http://127.0.0.1/ssrf"), nil
			}
			return httpResponse(http.StatusInternalServerError, "", ""), nil
		},
	}

	_, err := remote.Upload(context.Background(), []byte("mp4-bytes"), "gpt-5.4")
	require.Error(t, err)
	require.ErrorIs(t, err, ErrRedirectBlocked)
	require.NotContains(t, err.Error(), "SUPER_SECRET_SAS")
}

func TestRemoteUpload_PreVsPostUploadStatusBoundary(t *testing.T) {
	t.Run("429 on files create is pre-upload failover", func(t *testing.T) {
		remote := Remote{
			Token: "tok",
			Do: func(req *http.Request) (*http.Response, error) {
				return httpResponse(http.StatusTooManyRequests, "application/json", `{"error":"rate_limited"}`), nil
			},
		}
		_, err := remote.Upload(context.Background(), []byte("mp4"), "gpt-5.4")
		var statusErr UpstreamStatusError
		require.ErrorAs(t, err, &statusErr)
		require.True(t, statusErr.BeforeUpload())
		require.Equal(t, http.StatusTooManyRequests, statusErr.StatusCode())
	})

	t.Run("401 on finalize is post-upload request-scoped", func(t *testing.T) {
		remote := Remote{
			Token: "tok",
			Do: func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost && req.URL.String() == filesURL:
					return httpResponse(http.StatusOK, "application/json", `{"file_id":"file_post","upload_url":"https://s.blob.core.windows.net/x"}`), nil
				case req.Method == http.MethodPut:
					return httpResponse(http.StatusCreated, "", ""), nil
				default:
					return httpResponse(http.StatusUnauthorized, "application/json", `{"error":"expired"}`), nil
				}
			},
		}
		_, err := remote.Upload(context.Background(), []byte("mp4"), "gpt-5.4")
		var statusErr UpstreamStatusError
		require.ErrorAs(t, err, &statusErr)
		require.False(t, statusErr.BeforeUpload())
		require.True(t, statusErr.IsRequestStop())
	})
}

func TestRemoteView_SSEAndUnknownToolError(t *testing.T) {
	pngB64 := base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a})
	var deletedSession atomic.Bool

	t.Run("SSE response with session cleanup", func(t *testing.T) {
		remote := Remote{
			Token:     "tok",
			AccountID: "acct-1",
			UserAgent: "codex-cli/1.0",
			Do: func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodDelete {
					require.Equal(t, "sess-1", req.Header.Get("Mcp-Session-Id"))
					deletedSession.Store(true)
					return httpResponse(http.StatusNoContent, "", ""), nil
				}
				body, _ := io.ReadAll(req.Body)
				switch {
				case bytes.Contains(body, []byte(`"method":"initialize"`)):
					return httpResponse(http.StatusOK, "application/json",
						`{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"2025-06-18"}}`,
						"Mcp-Session-Id", "sess-1",
					), nil
				case bytes.Contains(body, []byte(`"method":"notifications/initialized"`)):
					return httpResponse(http.StatusAccepted, "", ""), nil
				case bytes.Contains(body, []byte(`"method":"tools/call"`)):
					var payload map[string]any
					require.NoError(t, json.Unmarshal(body, &payload))
					sse := "event: message\n" +
						`data: {"jsonrpc":"2.0","id":1,"result":{"isError":false,"content":[{"type":"image","mimeType":"image/png","data":"` + pngB64 + `"}]}}` + "\n\n"
					return httpResponse(http.StatusOK, "text/event-stream", sse), nil
				default:
					t.Fatalf("unexpected MCP body: %s", string(body))
					return nil, nil
				}
			},
		}
		pool := NewWorkingPool(16<<20, 4)
		lease, err := pool.AcquireWorkingLease()
		require.NoError(t, err)
		defer lease.ReleaseAll()

		frames, err := remote.View(WithWorkingLease(context.Background(), lease), "sediment://file_ok", 0, 4, 1)
		require.NoError(t, err)
		require.Equal(t, []string{"data:image/png;base64," + pngB64}, frames)
		require.True(t, deletedSession.Load())
	})

	t.Run("JSON-RPC -32001 unknown tool returns ErrVideoToolUnsupported", func(t *testing.T) {
		remote := Remote{
			Token:     "tok",
			AccountID: "acct-team",
			Do: func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodDelete {
					return httpResponse(http.StatusNoContent, "", ""), nil
				}
				body, _ := io.ReadAll(req.Body)
				if bytes.Contains(body, []byte(`"method":"initialize"`)) {
					return httpResponse(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"2025-06-18"}}`), nil
				}
				if bytes.Contains(body, []byte(`"method":"notifications/initialized"`)) {
					return httpResponse(http.StatusAccepted, "", ""), nil
				}
				return httpResponse(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"Unknown tool: video_understanding.video_view"}}`), nil
			},
		}
		_, err := remote.View(context.Background(), "sediment://file_team", 0, 2, 1)
		require.ErrorIs(t, err, ErrVideoToolUnsupported)
	})
}

func TestRemoteProbeVideoTool_PaginationFallbackAndLimits(t *testing.T) {
	t.Run("stateless pagination finds video_view on page 2", func(t *testing.T) {
		var calls int
		remote := Remote{
			Token:     "tok",
			AccountID: "acct-1",
			Do: func(req *http.Request) (*http.Response, error) {
				calls++
				body, _ := io.ReadAll(req.Body)
				if calls == 1 {
					require.Contains(t, string(body), `"method":"tools/list"`)
					return httpResponse(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":100,"result":{"tools":[{"name":"other.tool"}],"nextCursor":"p2"}}`), nil
				}
				require.Contains(t, string(body), `"cursor":"p2"`)
				return httpResponse(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":101,"result":{"tools":[{"name":"video_understanding.video_view"}]}}`), nil
			},
		}
		supported, err := remote.ProbeVideoTool(context.Background())
		require.NoError(t, err)
		require.True(t, supported)
		require.Equal(t, 2, calls)
	})

	t.Run("falls back to initialize when stateless tools/list gets 400", func(t *testing.T) {
		var initialized bool
		remote := Remote{
			Token:     "tok",
			AccountID: "acct-2",
			Do: func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodDelete {
					return httpResponse(http.StatusNoContent, "", ""), nil
				}
				body, _ := io.ReadAll(req.Body)
				if !initialized && bytes.Contains(body, []byte(`"method":"tools/list"`)) {
					return httpResponse(http.StatusBadRequest, "text/plain", "session required"), nil
				}
				if bytes.Contains(body, []byte(`"method":"initialize"`)) {
					initialized = true
					return httpResponse(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"2025-06-18"}}`, "Mcp-Session-Id", "s2"), nil
				}
				if bytes.Contains(body, []byte(`"method":"notifications/initialized"`)) {
					return httpResponse(http.StatusAccepted, "", ""), nil
				}
				return httpResponse(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":100,"result":{"tools":[{"name":"other.tool"}]}}`), nil
			},
		}
		supported, err := remote.ProbeVideoTool(context.Background())
		require.NoError(t, err)
		require.False(t, supported)
		require.True(t, initialized)
	})

	t.Run("stops at maxToolsListPages on infinite cursor", func(t *testing.T) {
		var pageCount int
		remote := Remote{
			Token:     "tok",
			AccountID: "acct-3",
			Do: func(req *http.Request) (*http.Response, error) {
				pageCount++
				id := 99 + pageCount
				resp := `{"jsonrpc":"2.0","id":` + strconvItoa(id) + `,"result":{"tools":[{"name":"t"}],"nextCursor":"c` + strconvItoa(pageCount) + `"}}`
				return httpResponse(http.StatusOK, "application/json", resp), nil
			},
		}
		supported, err := remote.ProbeVideoTool(context.Background())
		require.NoError(t, err)
		require.False(t, supported)
		require.Equal(t, maxToolsListPages, pageCount)
	})

	t.Run("429 during tools/list returns PreUploadStatusError", func(t *testing.T) {
		remote := Remote{
			Token:     "tok",
			AccountID: "acct-4",
			Do: func(req *http.Request) (*http.Response, error) {
				return httpResponse(http.StatusTooManyRequests, "application/json", `{"error":"rate_limit"}`), nil
			},
		}
		_, err := remote.ProbeVideoTool(context.Background())
		var statusErr UpstreamStatusError
		require.ErrorAs(t, err, &statusErr)
		require.True(t, statusErr.BeforeUpload())
	})
}

func strconvItoa(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}
