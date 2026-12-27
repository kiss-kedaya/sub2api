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

func TestHeaderUtil_EndUserIDWireCasingAndMultiTierCascade(t *testing.T) {
	for _, key := range []string{
		"X-End-User-Id",
		"x-end-user-id",
		"X-END-USER-ID",
		"X-End-User-ID",
	} {
		require.Equal(t, "X-End-User-Id", resolveWireCasing(key), "key=%q", key)
	}

	t.Run("single_comma_joined_and_multiline_add_cascades", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			src  http.Header
			want []string
		}{
			{
				name: "single_layer_canonical",
				src:  http.Header{"X-End-User-Id": []string{"10086"}},
				want: []string{"10086"},
			},
			{
				name: "single_layer_lowercase_trimmed",
				src:  http.Header{"x-end-user-id": []string{"  10086  "}},
				want: []string{"10086"},
			},
			{
				name: "comma_joined_cascade",
				src:  http.Header{"X-End-User-Id": []string{"leaf_u1, sub_b2, top_a"}},
				want: []string{"leaf_u1, sub_b2, top_a"},
			},
			{
				name: "multiline_header_add_cascade_preserves_order",
				src:  http.Header{"X-End-User-Id": []string{"leaf_u1", "sub_b2", "top_a"}},
				want: []string{"leaf_u1", "sub_b2", "top_a"},
			},
			{
				name: "multiline_skips_blank_entries",
				src:  http.Header{"X-End-User-Id": []string{"", " leaf_u1 ", "   ", "sub_b2"}},
				want: []string{"leaf_u1", "sub_b2"},
			},
			{
				name: "mixed_comma_and_multiline",
				src:  http.Header{"x-end-user-id": []string{"leaf_u1, sub_b2", "top_a"}},
				want: []string{"leaf_u1, sub_b2", "top_a"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dst := http.Header{"x-end-user-id": []string{"stale"}}
				copyEndUserIDHeader(dst, tc.src)
				require.Equal(t, tc.want, rawHeaderValues(dst, "X-End-User-Id"))
				require.Equal(t, 1, countHeaderKeysFold(dst, "x-end-user-id"))
				require.Equal(t, tc.want[0], getHeaderRaw(dst, "x-end-user-id"))
			})
		}
	})

	t.Run("absent_empty_unsafe_or_overlimit_dropped_fail_closed", func(t *testing.T) {
		overCount := make([]string, maxEndUserIDHeaderValues+1)
		for i := range overCount {
			overCount[i] = "u"
		}
		cases := []struct {
			name string
			src  http.Header
		}{
			{name: "nil_src", src: nil},
			{name: "absent", src: http.Header{"Content-Type": []string{"application/json"}}},
			{name: "empty", src: http.Header{"X-End-User-Id": []string{""}}},
			{name: "whitespace_only", src: http.Header{"X-End-User-Id": []string{"   ", ""}}},
			{name: "crlf_injection", src: http.Header{"X-End-User-Id": []string{"leaf_u1\r\nX-Injected: evil"}}},
			{name: "lf_only", src: http.Header{"X-End-User-Id": []string{"leaf_u1\n"}}},
			{name: "cr_only", src: http.Header{"X-End-User-Id": []string{"leaf_u1\r"}}},
			{name: "nul_byte", src: http.Header{"X-End-User-Id": []string{"leaf_u1\x00"}}},
			{name: "del_byte", src: http.Header{"X-End-User-Id": []string{"leaf_u1\x7f"}}},
			{name: "tab_char", src: http.Header{"X-End-User-Id": []string{"leaf_u1\tsub_b2"}}},
			{name: "non_ascii", src: http.Header{"X-End-User-Id": []string{"user-\x80"}}},
			{name: "mixed_valid_and_unsafe_drops_all", src: http.Header{"X-End-User-Id": []string{"leaf_u1", "bad\r\nX-Evil: 1"}}},
			{name: "single_overlong", src: http.Header{"X-End-User-Id": []string{strings.Repeat("a", maxHeaderOverrideValueLength+1)}}},
			{name: "combined_overlong", src: http.Header{"X-End-User-Id": []string{strings.Repeat("a", maxHeaderOverrideValueLength/2+1), strings.Repeat("b", maxHeaderOverrideValueLength/2+1)}}},
			{name: "too_many_values", src: http.Header{"X-End-User-Id": overCount}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dst := http.Header{}
				copyEndUserIDHeader(dst, tc.src)
				require.Equal(t, 0, countHeaderKeysFold(dst, "x-end-user-id"))
			})
		}
	})
}

func TestEndUserIDHeader_AllForwardPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	msgBody := []byte(`{"model":"claude-sonnet-4-6","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)
	countBody := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)
	svc := &GatewayService{cfg: &config.Config{}}
	openaiSvc := &OpenAIGatewayService{cfg: &config.Config{}}

	casings := []string{
		"X-End-User-Id",
		"x-end-user-id",
		"X-END-USER-ID",
	}

	t.Run("standard_apikey_messages_single_comma_and_multiline", func(t *testing.T) {
		acc := &Account{
			ID:       2001,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "upstream-key",
				"base_url": "https://relay.example.com",
			},
		}
		for _, key := range casings {
			c := newSigSelfTestContext("/v1/messages", key, "leaf_u1, sub_b2, top_a")
			req, _, err := svc.buildUpstreamRequest(context.Background(), c, acc, msgBody, "upstream-key", "apikey", "claude-sonnet-4-6", false, false)
			require.NoError(t, err)
			require.Equal(t, []string{"leaf_u1, sub_b2, top_a"}, rawHeaderValues(req.Header, "X-End-User-Id"), "key=%s", key)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-end-user-id"))
		}

		// Multi-line Header.Add cascade + coexistence with X-Anthropic-sig-self
		cMulti := newSigSelfTestContext("/v1/messages", "X-End-User-Id", "leaf_u1", "sub_b2")
		cMulti.Request.Header.Set("X-Anthropic-sig-self", "1")
		reqMulti, _, err := svc.buildUpstreamRequest(context.Background(), cMulti, acc, msgBody, "upstream-key", "apikey", "claude-sonnet-4-6", false, false)
		require.NoError(t, err)
		require.Equal(t, []string{"leaf_u1", "sub_b2"}, rawHeaderValues(reqMulti.Header, "X-End-User-Id"))
		require.Equal(t, []string{"1"}, rawHeaderValues(reqMulti.Header, "X-Anthropic-sig-self"))

		// Absent: never injected by default.
		reqAbsent, _, err := svc.buildUpstreamRequest(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "upstream-key", "apikey", "claude-sonnet-4-6", false, false)
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-end-user-id"))

		// Unsafe CRLF: dropped.
		reqCRLF, _, err := svc.buildUpstreamRequest(context.Background(), newSigSelfTestContext("/v1/messages", "X-End-User-Id", "10086\r\nX-Injected: bad"), acc, msgBody, "upstream-key", "apikey", "claude-sonnet-4-6", false, false)
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqCRLF.Header, "x-end-user-id"))
	})

	t.Run("standard_oauth_messages_real_cc_and_mimic", func(t *testing.T) {
		acc := &Account{
			ID:       2002,
			Platform: PlatformAnthropic,
			Type:     AccountTypeOAuth,
		}
		for _, mimic := range []bool{false, true} {
			c := newSigSelfTestContext("/v1/messages", "x-end-user-id", "leaf_u1", "sub_b2")
			req, _, err := svc.buildUpstreamRequest(context.Background(), c, acc, msgBody, "oauth-tok", "oauth", "claude-sonnet-4-6", false, mimic)
			require.NoError(t, err)
			require.Equal(t, []string{"leaf_u1", "sub_b2"}, rawHeaderValues(req.Header, "X-End-User-Id"), "mimic=%v", mimic)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-end-user-id"))

			reqAbsent, _, err := svc.buildUpstreamRequest(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "oauth-tok", "oauth", "claude-sonnet-4-6", false, mimic)
			require.NoError(t, err)
			require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-end-user-id"))
		}
	})

	t.Run("strict_passthrough_apikey_messages", func(t *testing.T) {
		acc := &Account{
			ID:       2003,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":               "upstream-key",
				"base_url":              "https://relay.example.com",
				"anthropic_passthrough": true,
			},
		}
		for _, key := range casings {
			c := newSigSelfTestContext("/v1/messages", key, "leaf_u1", "sub_b2")
			req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, msgBody, "upstream-key")
			require.NoError(t, err)
			require.Equal(t, []string{"leaf_u1", "sub_b2"}, rawHeaderValues(req.Header, "X-End-User-Id"), "key=%s", key)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-end-user-id"))
		}
		reqAbsent, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-end-user-id"))
	})

	t.Run("count_tokens_normal_and_passthrough", func(t *testing.T) {
		apiAcc := &Account{
			ID:       2004,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "upstream-key",
				"base_url": "https://relay.example.com",
			},
		}
		oauthAcc := &Account{
			ID:       2005,
			Platform: PlatformAnthropic,
			Type:     AccountTypeOAuth,
		}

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
			c := newSigSelfTestContext("/v1/messages/count_tokens", "X-End-User-Id", "leaf_u1", "sub_b2")
			req, _, err := svc.buildCountTokensRequest(context.Background(), c, tc.acc, countBody, "tok", tc.tokenType, "claude-sonnet-4-6", tc.mimic)
			require.NoError(t, err, tc.name)
			require.Equal(t, []string{"leaf_u1", "sub_b2"}, rawHeaderValues(req.Header, "X-End-User-Id"), tc.name)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-end-user-id"))

			reqAbsent, _, err := svc.buildCountTokensRequest(context.Background(), newSigSelfTestContext("/v1/messages/count_tokens", ""), tc.acc, countBody, "tok", tc.tokenType, "claude-sonnet-4-6", tc.mimic)
			require.NoError(t, err, tc.name)
			require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-end-user-id"))
		}

		for _, key := range casings {
			c := newSigSelfTestContext("/v1/messages/count_tokens", key, "10086")
			req, err := svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), c, apiAcc, countBody, "upstream-key")
			require.NoError(t, err)
			require.Equal(t, []string{"10086"}, rawHeaderValues(req.Header, "X-End-User-Id"), "key=%s", key)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-end-user-id"))
		}
		reqAbsent, err := svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), newSigSelfTestContext("/v1/messages/count_tokens", ""), apiAcc, countBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-end-user-id"))
	})

	t.Run("openai_cn_native_anthropic_messages", func(t *testing.T) {
		acc := &Account{
			ID:       2006,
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
			c := newSigSelfTestContext("/v1/messages", key, "leaf_u1, sub_b2")
			req, _, err := openaiSvc.buildNativeAnthropicUpstreamRequest(context.Background(), c, acc, msgBody, "upstream-key", "https://cn-relay.example.com/v1/messages")
			require.NoError(t, err)
			require.Equal(t, []string{"leaf_u1, sub_b2"}, rawHeaderValues(req.Header, "X-End-User-Id"), "key=%s", key)
			require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-end-user-id"))
		}
		reqAbsent, _, err := openaiSvc.buildNativeAnthropicUpstreamRequest(context.Background(), newSigSelfTestContext("/v1/messages", ""), acc, msgBody, "upstream-key", "https://cn-relay.example.com/v1/messages")
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAbsent.Header, "x-end-user-id"))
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
			ID:       2007,
			Name:     "ag-upstream",
			Platform: PlatformAntigravity,
			Type:     AccountTypeUpstream,
			Credentials: map[string]any{
				"base_url": "https://relay.example.com",
				"api_key":  "upstream-key",
			},
		}

		c := newSigSelfTestContext("/antigravity/v1/messages", "x-end-user-id", "leaf_u1", "sub_b2")
		_, err := agSvc.ForwardUpstream(context.Background(), c, acc, msgBody)
		require.NoError(t, err)
		require.NotNil(t, up.lastReq)
		require.Equal(t, []string{"leaf_u1", "sub_b2"}, rawHeaderValues(up.lastReq.Header, "X-End-User-Id"))
		require.Equal(t, 1, countHeaderKeysFold(up.lastReq.Header, "x-end-user-id"))

		up.lastReq = nil
		_, err = agSvc.ForwardUpstream(context.Background(), newSigSelfTestContext("/antigravity/v1/messages", ""), acc, msgBody)
		require.NoError(t, err)
		require.NotNil(t, up.lastReq)
		require.Equal(t, 0, countHeaderKeysFold(up.lastReq.Header, "x-end-user-id"))
	})
}

func TestEndUserIDHeader_ExcludedFromVertexAndBedrock(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &GatewayService{cfg: &config.Config{}}
	body := []byte(`{"model":"claude-sonnet-4-6","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)

	t.Run("vertex_service_account_never_forwards_end_user_id", func(t *testing.T) {
		acc := &Account{
			ID:       2101,
			Platform: PlatformAnthropic,
			Type:     AccountTypeServiceAccount,
			Credentials: map[string]any{
				"project_id": "vertex-proj",
				"location":   "us-east5",
			},
		}
		c := newSigSelfTestContext("/v1/messages", "X-End-User-Id", "10086")
		req, _, err := svc.buildUpstreamRequest(context.Background(), c, acc, body, "vertex-tok", "service_account", "claude-sonnet-4-6@20260218", false, false)
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(req.Header, "x-end-user-id"))
	})

	t.Run("bedrock_sigv4_and_apikey_exclude_end_user_id", func(t *testing.T) {
		signer := NewBedrockSigner("AKIAEXAMPLE", "secret-example", "", "us-east-1")
		reqSigV4, err := svc.buildUpstreamRequestBedrock(context.Background(), body, "anthropic.claude-sonnet-4-6-v1:0", "us-east-1", false, signer)
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqSigV4.Header, "x-end-user-id"))

		reqAPIKey, err := svc.buildUpstreamRequestBedrockAPIKey(context.Background(), body, "anthropic.claude-sonnet-4-6-v1:0", "us-east-1", false, "bedrock-key")
		require.NoError(t, err)
		require.Equal(t, 0, countHeaderKeysFold(reqAPIKey.Header, "x-end-user-id"))
	})
}

func TestEndUserIDHeader_HeaderOverridesPrecedenceAndWireRoundTrip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	msgBody := []byte(`{"model":"claude-sonnet-4-6","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)
	svc := &GatewayService{cfg: &config.Config{}}

	t.Run("account_override_replaces_multiline_client_header", func(t *testing.T) {
		acc := &Account{
			ID:       2201,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":                    "upstream-key",
				"base_url":                   "https://relay.example.com",
				credKeyHeaderOverrideEnabled: true,
				credKeyHeaderOverrides: map[string]any{
					"X-End-User-Id": "override_user",
				},
			},
		}
		c := newSigSelfTestContext("/v1/messages", "X-End-User-Id", "leaf_u1", "sub_b2")
		req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, msgBody, "upstream-key")
		require.NoError(t, err)
		require.Equal(t, []string{"override_user"}, rawHeaderValues(req.Header, "X-End-User-Id"))
		require.Equal(t, 1, countHeaderKeysFold(req.Header, "x-end-user-id"))
	})

	t.Run("wire_roundtrip_preserves_multiline_and_comma_cascades", func(t *testing.T) {
		acc := &Account{ID: 2301, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
		wireReq, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(
			context.Background(),
			newSigSelfTestContext("/v1/messages", "x-end-user-id", "leaf_u1", "sub_b2"),
			acc,
			msgBody,
			"upstream-key",
		)
		require.NoError(t, err)
		var wireBuf bytes.Buffer
		require.NoError(t, wireReq.Write(&wireBuf))
		require.Contains(t, wireBuf.String(), "\r\nX-End-User-Id: leaf_u1\r\nX-End-User-Id: sub_b2\r\n")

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
					ch <- captured{values: r.Header.Values("X-End-User-Id"), proto: r.ProtoMajor}
					w.WriteHeader(http.StatusNoContent)
				}))
				srv.EnableHTTP2 = proto.major == 2
				srv.StartTLS()
				defer srv.Close()

				u, err := url.Parse(srv.URL)
				require.NoError(t, err)
				client := srv.Client()
				client.Timeout = 5 * time.Second

				c := newSigSelfTestContext("/v1/messages", "X-End-User-Id", "leaf_u1", "sub_b2")
				req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, msgBody, "upstream-key")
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
				require.Equal(t, []string{"leaf_u1", "sub_b2"}, got.values)
			})
		}
	})
}
