package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func rawHeaderValues(h http.Header, key string) []string {
	return h[key]
}

func countHeaderKeysFold(h http.Header, target string) int {
	n := 0
	for k := range h {
		if strings.EqualFold(k, target) {
			n++
		}
	}
	return n
}

func newSigSelfTestContext(path string, headerKey string, headerVals ...string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(http.MethodPost, path, nil)
	if headerKey != "" {
		req.Header[headerKey] = append([]string(nil), headerVals...)
	}
	c.Request = req
	return c
}

func TestHeaderUtil_AnthropicSigSelfWireCasingAndSanitize(t *testing.T) {
	for _, key := range []string{
		"X-Anthropic-sig-self",
		"x-anthropic-sig-self",
		"X-Anthropic-Sig-Self",
		"X-ANTHROPIC-SIG-SELF",
	} {
		require.Equal(t, "X-Anthropic-sig-self", resolveWireCasing(key), "key=%q", key)
	}

	t.Run("case_insensitive_keys_and_trim", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			key  string
			vals []string
			want string
		}{
			{name: "wire_casing", key: "X-Anthropic-sig-self", vals: []string{"1"}, want: "1"},
			{name: "lowercase", key: "x-anthropic-sig-self", vals: []string{"1"}, want: "1"},
			{name: "go_canonical", key: "X-Anthropic-Sig-Self", vals: []string{"1"}, want: "1"},
			{name: "uppercase_trimmed", key: "X-ANTHROPIC-SIG-SELF", vals: []string{"  1  "}, want: "1"},
			{name: "skip_leading_empty", key: "X-Anthropic-Sig-Self", vals: []string{"", "1"}, want: "1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := http.Header{tc.key: tc.vals}
				dst := http.Header{"X-Anthropic-Sig-Self": []string{"stale"}}
				copyAnthropicSigSelfHeader(dst, src)
				require.Equal(t, []string{tc.want}, rawHeaderValues(dst, "X-Anthropic-sig-self"))
				require.Equal(t, 1, countHeaderKeysFold(dst, "x-anthropic-sig-self"))
				require.Equal(t, tc.want, getHeaderRaw(dst, "x-anthropic-sig-self"))
				require.Equal(t, tc.want, getHeaderRaw(dst, "X-Anthropic-Sig-Self"))
			})
		}
	})

	t.Run("absent_empty_or_unsafe_values_dropped", func(t *testing.T) {
		cases := []struct {
			name string
			src  http.Header
		}{
			{name: "nil_src", src: nil},
			{name: "absent", src: http.Header{"Content-Type": []string{"application/json"}}},
			{name: "empty", src: http.Header{"X-Anthropic-Sig-Self": []string{""}}},
			{name: "whitespace_only", src: http.Header{"X-Anthropic-Sig-Self": []string{"   "}}},
			{name: "crlf_injection", src: http.Header{"X-Anthropic-Sig-Self": []string{"1\r\nX-Injected: evil"}}},
			{name: "lf_only", src: http.Header{"X-Anthropic-Sig-Self": []string{"1\n"}}},
			{name: "cr_only", src: http.Header{"X-Anthropic-Sig-Self": []string{"1\r"}}},
			{name: "nul_byte", src: http.Header{"X-Anthropic-Sig-Self": []string{"1\x00"}}},
			{name: "del_byte", src: http.Header{"X-Anthropic-Sig-Self": []string{"1\x7f"}}},
			{name: "tab_char", src: http.Header{"X-Anthropic-Sig-Self": []string{"1\t2"}}},
			{name: "non_ascii", src: http.Header{"X-Anthropic-Sig-Self": []string{"1\x80"}}},
			{name: "mixed_valid_and_crlf", src: http.Header{"X-Anthropic-Sig-Self": []string{"1", "1\r\nX-Evil: 1"}}},
			{name: "overlong", src: http.Header{"X-Anthropic-Sig-Self": []string{strings.Repeat("1", maxHeaderOverrideValueLength+1)}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dst := http.Header{}
				copyAnthropicSigSelfHeader(dst, tc.src)
				require.Equal(t, 0, countHeaderKeysFold(dst, "x-anthropic-sig-self"))
			})
		}
	})
}

func TestAnthropicSigSelfHeader_AllForwardPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	msgBody := []byte(`{"model":"claude-sonnet-4-6","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)
	countBody := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)
	svc := &GatewayService{cfg: &config.Config{}}
	openaiSvc := &OpenAIGatewayService{cfg: &config.Config{}}

	casings := []string{
		"X-Anthropic-sig-self",
		"x-anthropic-sig-self",
		"X-Anthropic-Sig-Self",
	}

	t.Run("standard_apikey_messages", func(t *testing.T) {
		acc := &Account{
			ID:       1001,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "upstream-key",
				"base_url": "https://relay.example.com",
			},
		}
		for _, key := range casings {
			c := newSigSelfTestContext("/v1/messages", key, "1")
			req, _, err := svc.buildUpstreamRequest(context.Background(), c, acc, msgBody, "upstream-key", "apikey", "claude-sonnet-4-6", false, false)
			require.NoError(t, err)
			require.Equal(t, []string{"1"}, rawHeaderValues(req.Header, "X-Anthropic-sig-self"), "key=%s", key)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-anthropic-sig-self"))
		}
		// Absent: never injected by default.
		reqAbsent, _, err := svc.buildUpstreamRequest(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "upstream-key", "apikey", "claude-sonnet-4-6", false, false)
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-anthropic-sig-self"))
		// Unsafe CRLF: dropped.
		reqCRLF, _, err := svc.buildUpstreamRequest(context.Background(), newSigSelfTestContext("/v1/messages", "X-Anthropic-sig-self", "1\r\nX-Injected: bad"), acc, msgBody, "upstream-key", "apikey", "claude-sonnet-4-6", false, false)
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqCRLF.Header, "x-anthropic-sig-self"))
	})

	t.Run("standard_oauth_messages_real_cc_and_mimic", func(t *testing.T) {
		acc := &Account{
			ID:       1002,
			Platform: PlatformAnthropic,
			Type:     AccountTypeOAuth,
		}
		for _, mimic := range []bool{false, true} {
			c := newSigSelfTestContext("/v1/messages", "x-anthropic-sig-self", "1")
			req, _, err := svc.buildUpstreamRequest(context.Background(), c, acc, msgBody, "oauth-tok", "oauth", "claude-sonnet-4-6", false, mimic)
			require.NoError(t, err)
			require.Equal(t, []string{"1"}, rawHeaderValues(req.Header, "X-Anthropic-sig-self"), "mimic=%v", mimic)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-anthropic-sig-self"))

			// Absent: never injected by default.
			reqAbsent, _, err := svc.buildUpstreamRequest(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "oauth-tok", "oauth", "claude-sonnet-4-6", false, mimic)
			require.NoError(t, err)
			require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-anthropic-sig-self"))
		}
	})

	t.Run("strict_passthrough_apikey_messages", func(t *testing.T) {
		acc := &Account{
			ID:       1003,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":               "upstream-key",
				"base_url":              "https://relay.example.com",
				"anthropic_passthrough": true,
			},
		}
		for _, key := range casings {
			c := newSigSelfTestContext("/v1/messages", key, "1")
			req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, msgBody, "upstream-key")
			require.NoError(t, err)
			require.Equal(t, []string{"1"}, rawHeaderValues(req.Header, "X-Anthropic-sig-self"), "key=%s", key)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-anthropic-sig-self"))
		}
		reqAbsent, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-anthropic-sig-self"))
	})

	t.Run("count_tokens_normal_and_passthrough", func(t *testing.T) {
		apiAcc := &Account{
			ID:       1004,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "upstream-key",
				"base_url": "https://relay.example.com",
			},
		}
		oauthAcc := &Account{
			ID:       1005,
			Platform: PlatformAnthropic,
			Type:     AccountTypeOAuth,
		}

		// Standard count_tokens (API Key + OAuth mimic + OAuth real CC)
		for _, tc := range []struct {
			name      string
			acc       *Account
			tokenType string
			mimic     bool
		}{
			{name: "apikey", acc: apiAcc, tokenType: "apikey", mimic: false},
			{name: "oauth_cc", acc: oauthAcc, tokenType: "oauth", mimic: false},
			{name: "oauth_mimic", acc: oauthAcc, tokenType: "oauth", mimic: true},
		} {
			c := newSigSelfTestContext("/v1/messages/count_tokens", "X-Anthropic-Sig-Self", "1")
			req, _, err := svc.buildCountTokensRequest(context.Background(), c, tc.acc, countBody, "tok", tc.tokenType, "claude-sonnet-4-6", tc.mimic)
			require.NoError(t, err, tc.name)
			require.Equal(t, []string{"1"}, rawHeaderValues(req.Header, "X-Anthropic-sig-self"), tc.name)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-anthropic-sig-self"))

			reqAbsent, _, err := svc.buildCountTokensRequest(context.Background(), newSigSelfTestContext("/v1/messages/count_tokens", ""), tc.acc, countBody, "tok", tc.tokenType, "claude-sonnet-4-6", tc.mimic)
			require.NoError(t, err, tc.name)
			require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-anthropic-sig-self"))
		}

		// Strict passthrough count_tokens
		for _, key := range casings {
			c := newSigSelfTestContext("/v1/messages/count_tokens", key, "1")
			req, err := svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), c, apiAcc, countBody, "upstream-key")
			require.NoError(t, err)
			require.Equal(t, []string{"1"}, rawHeaderValues(req.Header, "X-Anthropic-sig-self"), "key=%s", key)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-anthropic-sig-self"))
		}
		reqAbsent, err := svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), newSigSelfTestContext("/v1/messages/count_tokens", ""), apiAcc, countBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-anthropic-sig-self"))
	})

	t.Run("openai_cn_native_anthropic_messages", func(t *testing.T) {
		acc := &Account{
			ID:       1006,
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "upstream-key",
				"api_protocol": APIProtocolAnthropic,
				"api_base_urls": map[string]any{
					APIProtocolAnthropic: "https://cn-relay.example.com",
				},
			},
		}
		for _, key := range casings {
			c := newSigSelfTestContext("/v1/messages", key, "1")
			req, _, err := openaiSvc.buildNativeAnthropicUpstreamRequest(context.Background(), c, acc, msgBody, "upstream-key", "https://cn-relay.example.com/v1/messages")
			require.NoError(t, err)
			require.Equal(t, []string{"1"}, rawHeaderValues(req.Header, "X-Anthropic-sig-self"), "key=%s", key)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-anthropic-sig-self"))
		}
		reqAbsent, _, err := openaiSvc.buildNativeAnthropicUpstreamRequest(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "upstream-key", "https://cn-relay.example.com/v1/messages")
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-anthropic-sig-self"))
	})

	t.Run("antigravity_upstream_messages", func(t *testing.T) {
		up := &captureHTTPUpstream{
			response: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`)),
				}, nil
			},
		}
		agSvc := &AntigravityGatewayService{
			settingService: NewSettingService(nil, &config.Config{}),
			httpUpstream:   up,
		}
		acc := &Account{
			ID:       1007,
			Name:     "ag-upstream",
			Platform: PlatformAntigravity,
			Type:     AccountTypeUpstream,
			Credentials: map[string]any{
				"base_url": "https://relay.example.com",
				"api_key":  "upstream-key",
			},
		}

		// Present (non-canonical raw lowercase key)
		c := newSigSelfTestContext("/antigravity/v1/messages", "x-anthropic-sig-self", "1")
		_, err := agSvc.ForwardUpstream(context.Background(), c, acc, msgBody)
		require.NoError(t, err)
		require.NotNil(t, up.lastReq)
		require.Equal(t, []string{"1"}, rawHeaderValues(up.lastReq.Header, "X-Anthropic-sig-self"))
		require.Equal(t, 1, countHeaderKeysFold(up.lastReq.Header, "x-anthropic-sig-self"))

		// Absent
		up.lastReq = nil
		_, err = agSvc.ForwardUpstream(context.Background(), newSigSelfTestContext("/antigravity/v1/messages", ""), acc, msgBody)
		require.NoError(t, err)
		require.NotNil(t, up.lastReq)
		require.Equal(t, 0, countHeaderKeysFold(up.lastReq.Header, "x-anthropic-sig-self"))
	})
}

func TestAnthropicSigSelfHeader_ExcludedFromVertexAndBedrock(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &GatewayService{cfg: &config.Config{}}
	body := []byte(`{"model":"claude-sonnet-4-6","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)

	t.Run("vertex_service_account_never_forwards_sig_self", func(t *testing.T) {
		acc := &Account{
			ID:       1101,
			Platform: PlatformAnthropic,
			Type:     AccountTypeServiceAccount,
			Credentials: map[string]any{
				"project_id": "vertex-proj",
				"location":   "us-east5",
			},
		}
		c := newSigSelfTestContext("/v1/messages", "X-Anthropic-sig-self", "1")
		req, _, err := svc.buildUpstreamRequest(context.Background(), c, acc, body, "vertex-tok", "service_account", "claude-sonnet-4-6@20260218", false, false)
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(req.Header, "x-anthropic-sig-self"),
			"Vertex AI official endpoint must not receive third-party X-Anthropic-sig-self header")
	})

	t.Run("bedrock_sigv4_and_apikey_keep_strict_aws_headers", func(t *testing.T) {
		signer := NewBedrockSigner("AKIAEXAMPLE", "secret-example", "", "us-east-1")
		reqSigV4, err := svc.buildUpstreamRequestBedrock(context.Background(), body, "anthropic.claude-sonnet-4-6-v1:0", "us-east-1", false, signer)
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqSigV4.Header, "x-anthropic-sig-self"))

		reqAPIKey, err := svc.buildUpstreamRequestBedrockAPIKey(context.Background(), body, "anthropic.claude-sonnet-4-6-v1:0", "us-east-1", false, "bedrock-key")
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAPIKey.Header, "x-anthropic-sig-self"))
	})
}

func TestAnthropicSigSelfHeader_HeaderOverridesPrecedence(t *testing.T) {
	gin.SetMode(gin.TestMode)
	msgBody := []byte(`{"model":"claude-sonnet-4-6","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)
	countBody := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)
	svc := &GatewayService{cfg: &config.Config{}}
	openaiSvc := &OpenAIGatewayService{cfg: &config.Config{}}

	t.Run("account_override_wins_over_client_header_across_paths", func(t *testing.T) {
		acc := &Account{
			ID:       1201,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":                    "upstream-key",
				"base_url":                   "https://relay.example.com",
				credKeyHeaderOverrideEnabled: true,
				credKeyHeaderOverrides: map[string]any{
					"X-Anthropic-sig-self": "0",
				},
			},
		}

		cMsg := newSigSelfTestContext("/v1/messages", "X-Anthropic-Sig-Self", "1")
		reqNormal, _, err := svc.buildUpstreamRequest(context.Background(), cMsg, acc, msgBody, "upstream-key", "apikey", "claude-sonnet-4-6", false, false)
		require.NoError(t, err)
		require.Equal(t, []string{"0"}, rawHeaderValues(reqNormal.Header, "X-Anthropic-sig-self"))
		require.Equal(t, 1, countHeaderKeysFold(reqNormal.Header, "x-anthropic-sig-self"))

		reqPass, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), cMsg, acc, msgBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, []string{"0"}, rawHeaderValues(reqPass.Header, "X-Anthropic-sig-self"))
		require.Equal(t, 1, countHeaderKeysFold(reqPass.Header, "x-anthropic-sig-self"))

		cCT := newSigSelfTestContext("/v1/messages/count_tokens", "x-anthropic-sig-self", "1")
		reqCT, _, err := svc.buildCountTokensRequest(context.Background(), cCT, acc, countBody, "upstream-key", "apikey", "claude-sonnet-4-6", false)
		require.NoError(t, err)
		require.Equal(t, []string{"0"}, rawHeaderValues(reqCT.Header, "X-Anthropic-sig-self"))
		require.Equal(t, 1, countHeaderKeysFold(reqCT.Header, "x-anthropic-sig-self"))

		reqCTPass, err := svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), cCT, acc, countBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, []string{"0"}, rawHeaderValues(reqCTPass.Header, "X-Anthropic-sig-self"))
		require.Equal(t, 1, countHeaderKeysFold(reqCTPass.Header, "x-anthropic-sig-self"))

		cnAcc := &Account{
			ID:       1202,
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":                    "upstream-key",
				"api_protocol":               APIProtocolAnthropic,
				"api_base_urls":              map[string]any{APIProtocolAnthropic: "https://cn-relay.example.com"},
				credKeyHeaderOverrideEnabled: true,
				credKeyHeaderOverrides: map[string]any{
					"x-anthropic-sig-self": "0",
				},
			},
		}
		reqNative, _, err := openaiSvc.buildNativeAnthropicUpstreamRequest(context.Background(), cMsg, cnAcc, msgBody, "upstream-key", "https://cn-relay.example.com/v1/messages")
		require.NoError(t, err)
		require.Equal(t, []string{"0"}, rawHeaderValues(reqNative.Header, "X-Anthropic-sig-self"))
		require.Equal(t, 1, countHeaderKeysFold(reqNative.Header, "x-anthropic-sig-self"))
	})

	t.Run("unrelated_or_empty_override_preserves_client_header", func(t *testing.T) {
		acc := &Account{
			ID:       1203,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":                    "upstream-key",
				credKeyHeaderOverrideEnabled: true,
				credKeyHeaderOverrides: map[string]any{
					"user-agent":           "custom-relay-agent/1.0",
					"x-anthropic-sig-self": "",
				},
			},
		}
		c := newSigSelfTestContext("/v1/messages", "X-Anthropic-sig-self", "1")
		req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, msgBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, []string{"1"}, rawHeaderValues(req.Header, "X-Anthropic-sig-self"))
		require.Equal(t, []string{"custom-relay-agent/1.0"}, req.Header["User-Agent"])
	})

	t.Run("account_override_injects_when_client_omits_header", func(t *testing.T) {
		acc := &Account{
			ID:       1204,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":                    "upstream-key",
				credKeyHeaderOverrideEnabled: true,
				credKeyHeaderOverrides: map[string]any{
					"x-anthropic-sig-self": "1",
				},
			},
		}
		req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, []string{"1"}, rawHeaderValues(req.Header, "X-Anthropic-sig-self"))
		require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-anthropic-sig-self"))
	})
}

func TestAnthropicSigSelfHeader_ThinkingSignatureNotDisturbedAndWireRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Confirm non-empty self-signed thinking signature survives FilterThinkingBlocks untouched.
	bodyWithSig := []byte(`{"model":"claude-sonnet-4-6","max_tokens":64,"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"thinking","thinking":"step","signature":"self-sig-token-123"},{"type":"text","text":"answer"}]},{"role":"user","content":"next"}]}`)
	filtered := FilterThinkingBlocks(bodyWithSig, "claude-sonnet-4-6")
	require.True(t, bytes.Equal(bodyWithSig, filtered), "non-empty thinking signature must stay untouched for upstream verification")

	// Verify exact HTTP/1.1 wire casing before sending over the network.
	svc := &GatewayService{cfg: &config.Config{}}
	acc := &Account{ID: 1301, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
	wireReq, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(
		context.Background(),
		newSigSelfTestContext("/v1/messages", "x-anthropic-sig-self", "1"),
		acc,
		bodyWithSig,
		"upstream-key",
	)
	require.NoError(t, err)
	var wireBuf bytes.Buffer
	require.NoError(t, wireReq.Write(&wireBuf))
	require.Contains(t, wireBuf.String(), "\r\nX-Anthropic-sig-self: 1\r\n")

	// Verify real wire transmission over both HTTP/1.1 and HTTP/2.
	for _, proto := range []struct {
		name  string
		major int
	}{
		{name: "HTTP1", major: 1},
		{name: "HTTP2", major: 2},
	} {
		t.Run(proto.name, func(t *testing.T) {
			if proto.major == 2 && strings.Contains(os.Getenv("GODEBUG"), "http2client=0") {
				t.Skip("skipping HTTP/2 wire check: GODEBUG disables http2client")
			}
			type captured struct {
				values []string
				proto  int
			}
			ch := make(chan captured, 1)
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ch <- captured{values: r.Header.Values("X-Anthropic-sig-self"), proto: r.ProtoMajor}
				w.WriteHeader(http.StatusNoContent)
			}))
			srv.EnableHTTP2 = proto.major == 2
			srv.StartTLS()
			defer srv.Close()

			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			client := srv.Client()
			client.Timeout = 5 * time.Second

			c := newSigSelfTestContext("/v1/messages", "X-Anthropic-Sig-Self", "1")
			req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, bodyWithSig, "upstream-key")
			require.NoError(t, err)
			req.URL.Scheme = u.Scheme
			req.URL.Host = u.Host
			req.Host = ""

			resp, err := client.Do(req)
			require.NoError(t, err)
			_, err = io.Copy(io.Discard, resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			got := <-ch
			require.Equal(t, proto.major, got.proto)
			require.Equal(t, []string{"1"}, got.values)
		})
	}
}
