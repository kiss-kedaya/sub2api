//go:build unit

package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func newCodexCompressionAccount(accountType string, extra map[string]any) *Account {
	return &Account{ID: 41, Platform: PlatformOpenAI, Type: accountType, Extra: extra}
}

func codexCompressionEnabledAccount() *Account {
	return newCodexCompressionAccount(AccountTypeOAuth, map[string]any{CodexRequestCompressionExtraKey: true})
}

func newCodexUpstreamTestRequest(t *testing.T, target string, body []byte) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("content-type", "application/json")
	return req
}

func decodeZstd(t *testing.T, compressed []byte) []byte {
	t.Helper()
	decoder, err := zstd.NewReader(nil)
	require.NoError(t, err)
	defer decoder.Close()
	decoded, err := decoder.DecodeAll(compressed, nil)
	require.NoError(t, err)
	return decoded
}

func readRequestBody(t *testing.T, body io.Reader) []byte {
	t.Helper()
	data, err := io.ReadAll(body)
	require.NoError(t, err)
	return data
}

func codexCompressionTestBody() []byte {
	return []byte(`{"model":"gpt-5.4","input":[` +
		strings.Repeat(`{"type":"message","role":"user","content":[{"type":"input_text","text":"hello world"}]},`, 200) +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"done"}]}],"stream":true}`)
}

func TestApplyCodexRequestCompressionCompressesCodexResponses(t *testing.T) {
	body := codexCompressionTestBody()
	origSnapshot := append([]byte(nil), body...)
	req := newCodexUpstreamTestRequest(t, chatgptCodexURL, body)
	req.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))

	require.NoError(t, applyCodexRequestCompression(req, codexCompressionEnabledAccount()))

	require.Equal(t, "zstd", req.Header.Get("Content-Encoding"))
	require.Empty(t, req.Header.Get("Content-Length"))
	require.Equal(t, "application/json", req.Header.Get("content-type"))
	wire := readRequestBody(t, req.Body)
	require.Less(t, len(wire), len(body)/4)
	require.Equal(t, int64(len(wire)), req.ContentLength)
	require.Equal(t, origSnapshot, decodeZstd(t, wire))
	// Caller's original body slice must never be mutated.
	require.Equal(t, origSnapshot, body)

	// Retries replay the compressed body, consistent with the header.
	replay, err := req.GetBody()
	require.NoError(t, err)
	defer func() { _ = replay.Close() }()
	require.Equal(t, wire, readRequestBody(t, replay))
}

func TestApplyCodexRequestCompressionSkipsWhenNotApplicable(t *testing.T) {
	body := codexCompressionTestBody()
	tests := []struct {
		name    string
		account *Account
		target  string
		method  string
		prepare func(req *http.Request)
	}{
		{name: "nil account", account: nil, target: chatgptCodexURL},
		{name: "switch missing", account: newCodexCompressionAccount(AccountTypeOAuth, nil), target: chatgptCodexURL},
		{
			name:    "switch off",
			account: newCodexCompressionAccount(AccountTypeOAuth, map[string]any{CodexRequestCompressionExtraKey: false}),
			target:  chatgptCodexURL,
		},
		{
			name:    "non-boolean switch",
			account: newCodexCompressionAccount(AccountTypeOAuth, map[string]any{CodexRequestCompressionExtraKey: "true"}),
			target:  chatgptCodexURL,
		},
		{
			name:    "API key account",
			account: newCodexCompressionAccount(AccountTypeAPIKey, map[string]any{CodexRequestCompressionExtraKey: true}),
			target:  chatgptCodexURL,
		},
		{
			name:    "non-OpenAI OAuth account",
			account: &Account{ID: 42, Platform: PlatformAnthropic, Type: AccountTypeOAuth, Extra: map[string]any{CodexRequestCompressionExtraKey: true}},
			target:  chatgptCodexURL,
		},
		{name: "compact sub-path", account: codexCompressionEnabledAccount(), target: chatgptCodexURL + "/compact"},
		{name: "platform API", account: codexCompressionEnabledAccount(), target: openaiPlatformAPIURL},
		{name: "custom base URL", account: codexCompressionEnabledAccount(), target: "https://relay.example.com/backend-api/codex/responses"},
		{name: "websocket URL", account: codexCompressionEnabledAccount(), target: "wss://chatgpt.com/backend-api/codex/responses"},
		{name: "non-POST method", account: codexCompressionEnabledAccount(), target: chatgptCodexURL, method: http.MethodGet},
		{
			name:    "already encoded gzip",
			account: codexCompressionEnabledAccount(),
			target:  chatgptCodexURL,
			prepare: func(req *http.Request) { req.Header.Set("Content-Encoding", "gzip") },
		},
		{
			name:    "already encoded non-canonical header key",
			account: codexCompressionEnabledAccount(),
			target:  chatgptCodexURL,
			prepare: func(req *http.Request) {
				rawHeaders := map[string][]string(req.Header)
				rawHeaders["content-encoding"] = []string{"gzip"}
			},
		},
		{
			name:    "nil GetBody",
			account: codexCompressionEnabledAccount(),
			target:  chatgptCodexURL,
			prepare: func(req *http.Request) { req.GetBody = nil },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := newCodexUpstreamTestRequest(t, tt.target, body)
			if tt.method != "" {
				req.Method = tt.method
			}
			wantEncoding := ""
			wantNonCanonical := false
			if tt.prepare != nil {
				tt.prepare(req)
				wantEncoding = req.Header.Get("Content-Encoding")
				if vals := map[string][]string(req.Header)["content-encoding"]; len(vals) > 0 {
					wantNonCanonical = true
				}
			}

			require.NoError(t, applyCodexRequestCompression(req, tt.account))

			if wantNonCanonical {
				require.Equal(t, []string{"gzip"}, map[string][]string(req.Header)["content-encoding"])
				require.Empty(t, req.Header.Get("Content-Encoding"))
			} else {
				require.Equal(t, wantEncoding, req.Header.Get("Content-Encoding"))
			}
			require.Equal(t, int64(len(body)), req.ContentLength)
			require.Equal(t, body, readRequestBody(t, req.Body))
		})
	}
}

func TestApplyCodexRequestCompressionSkipsEmptyBodyAndNilRequest(t *testing.T) {
	require.NoError(t, applyCodexRequestCompression(nil, codexCompressionEnabledAccount()))

	req := newCodexUpstreamTestRequest(t, chatgptCodexURL, nil)
	require.NoError(t, applyCodexRequestCompression(req, codexCompressionEnabledAccount()))
	require.Empty(t, req.Header.Get("Content-Encoding"))
}

func TestApplyCodexRequestCompressionSupportsSetupTokenAccounts(t *testing.T) {
	account := newCodexCompressionAccount(AccountTypeSetupToken, map[string]any{CodexRequestCompressionExtraKey: true})
	require.True(t, account.IsCodexRequestCompressionEnabled())

	req := newCodexUpstreamTestRequest(t, chatgptCodexURL, codexCompressionTestBody())
	require.NoError(t, applyCodexRequestCompression(req, account))
	require.Equal(t, "zstd", req.Header.Get("Content-Encoding"))
}

func TestApplyCodexRequestCompressionIdempotentAndFailoverSafe(t *testing.T) {
	body := codexCompressionTestBody()
	origSnapshot := append([]byte(nil), body...)
	accountOn := codexCompressionEnabledAccount()
	accountOff := newCodexCompressionAccount(AccountTypeOAuth, map[string]any{CodexRequestCompressionExtraKey: false})

	req := newCodexUpstreamTestRequest(t, chatgptCodexURL, body)
	require.NoError(t, applyCodexRequestCompression(req, accountOn))
	firstReplay, err := req.GetBody()
	require.NoError(t, err)
	firstWire := readRequestBody(t, firstReplay)
	_ = firstReplay.Close()

	// Calling again on the same request must be a no-op (no double compression).
	require.NoError(t, applyCodexRequestCompression(req, accountOn))
	require.Equal(t, "zstd", req.Header.Get("Content-Encoding"))
	secondWire := readRequestBody(t, req.Body)
	require.Equal(t, firstWire, secondWire)
	require.Equal(t, origSnapshot, decodeZstd(t, secondWire))

	// Failover to another account with compression disabled reuses untouched body cleanly.
	failoverReq := newCodexUpstreamTestRequest(t, chatgptCodexURL, body)
	require.NoError(t, applyCodexRequestCompression(failoverReq, accountOff))
	require.Empty(t, failoverReq.Header.Get("Content-Encoding"))
	require.Equal(t, origSnapshot, readRequestBody(t, failoverReq.Body))
}

func TestApplyCodexRequestCompressionHandlesNilHeader(t *testing.T) {
	body := codexCompressionTestBody()
	req := newCodexUpstreamTestRequest(t, chatgptCodexURL, body)
	req.Header = nil

	require.NoError(t, applyCodexRequestCompression(req, codexCompressionEnabledAccount()))
	require.Equal(t, "zstd", req.Header.Get("Content-Encoding"))
	require.Equal(t, body, decodeZstd(t, readRequestBody(t, req.Body)))
}

func TestApplyCodexRequestCompressionConcurrentRaceSafe(t *testing.T) {
	account := codexCompressionEnabledAccount()
	const workers = 16
	const iters = 12

	var wg sync.WaitGroup
	errs := make(chan error, workers*iters)

	for w := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			decoder, err := zstd.NewReader(nil)
			if err != nil {
				errs <- err
				return
			}
			defer decoder.Close()

			for i := range iters {
				payload := []byte(fmt.Sprintf(`{"model":"gpt-5.4","worker":%d,"iter":%d,"pad":"%s"}`, workerID, i, strings.Repeat("codex-zstd-", 64)))
				req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, chatgptCodexURL, bytes.NewReader(payload))
				if err != nil {
					errs <- err
					return
				}
				if err := applyCodexRequestCompression(req, account); err != nil {
					errs <- err
					return
				}
				if got := req.Header.Get("Content-Encoding"); got != "zstd" {
					errs <- fmt.Errorf("unexpected Content-Encoding %q", got)
					return
				}
				wire, err := io.ReadAll(req.Body)
				if err != nil {
					errs <- err
					return
				}
				decoded, err := decoder.DecodeAll(wire, nil)
				if err != nil {
					errs <- err
					return
				}
				if !bytes.Equal(decoded, payload) {
					errs <- fmt.Errorf("decoded mismatch for worker=%d iter=%d", workerID, i)
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

// codexCompressionCaptureUpstream records the last request it receives.
type codexCompressionCaptureUpstream struct {
	header http.Header
	body   []byte
	length int64
}

func (u *codexCompressionCaptureUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.header = req.Header.Clone()
	u.length = req.ContentLength
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	u.body = body
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func (u *codexCompressionCaptureUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func TestDoOpenAIUpstreamSendsCompressedCodexPassthroughBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := codexCompressionEnabledAccount()
	account.Credentials = map[string]any{"chatgpt_account_id": "account-compression"}
	body := codexCompressionTestBody()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))

	upstream := &codexCompressionCaptureUpstream{}
	svc := &OpenAIGatewayService{httpUpstream: upstream}

	req, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, account, body, "oauth-token")
	require.NoError(t, err)
	// The builder leaves the body untouched; compression happens on send.
	require.Empty(t, req.Header.Get("Content-Encoding"))

	resp, err := svc.doOpenAIUpstream(req, "", account)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, "zstd", upstream.header.Get("Content-Encoding"))
	require.Equal(t, int64(len(upstream.body)), upstream.length)
	require.Equal(t, body, decodeZstd(t, upstream.body))
}

func TestDoOpenAIUpstreamWithHeaderCancelCompressesCodexBody(t *testing.T) {
	account := codexCompressionEnabledAccount()
	body := codexCompressionTestBody()
	upstream := &codexCompressionCaptureUpstream{}
	svc := &OpenAIGatewayService{httpUpstream: upstream}

	req := newCodexUpstreamTestRequest(t, chatgptCodexURL, body)
	resp, err := svc.doOpenAIUpstreamWithHeaderCancel(context.Background(), req, "", account)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, "zstd", upstream.header.Get("Content-Encoding"))
	require.Equal(t, int64(len(upstream.body)), upstream.length)
	require.Equal(t, body, decodeZstd(t, upstream.body))
}

func TestDoOpenAIUpstreamKeepsCodexBodyWhenAccountSwitchOff(t *testing.T) {
	account := newCodexCompressionAccount(AccountTypeOAuth, nil)
	body := codexCompressionTestBody()
	upstream := &codexCompressionCaptureUpstream{}
	svc := &OpenAIGatewayService{httpUpstream: upstream}

	resp, err := svc.doOpenAIUpstream(newCodexUpstreamTestRequest(t, chatgptCodexURL, body), "", account)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Empty(t, upstream.header.Get("Content-Encoding"))
	require.Equal(t, body, upstream.body)
}

func TestDoOpenAIUpstreamSkipsCompactSubPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := codexCompressionEnabledAccount()
	account.Credentials = map[string]any{"chatgpt_account_id": "account-compression"}
	body := codexCompressionTestBody()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", bytes.NewReader(body))

	upstream := &codexCompressionCaptureUpstream{}
	svc := &OpenAIGatewayService{httpUpstream: upstream}

	req, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, account, body, "oauth-token")
	require.NoError(t, err)
	require.Equal(t, chatgptCodexURL+"/compact", req.URL.String())

	resp, err := svc.doOpenAIUpstream(req, "", account)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Empty(t, upstream.header.Get("Content-Encoding"))
	require.Equal(t, body, upstream.body)
}
