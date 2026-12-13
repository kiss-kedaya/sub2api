package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNormalizeMessageContentBlocks_CoreAndEdgeCases(t *testing.T) {
	t.Run("no-op inputs return exact original slice", func(t *testing.T) {
		noOps := [][]byte{
			nil,
			{},
			[]byte(`{}`),
			[]byte(`{"model":"claude-sonnet-4-5"}`),
			[]byte(`{"messages":null}`),
			[]byte(`{"messages":[]}`),
			[]byte(`{"messages":"not-an-array"}`),
			[]byte(`{"system":"keep system string","messages":[{"role":"user","content":[{"type":"text","text":"already array"}]}]}`),
			[]byte(`{"messages":[{"role":"user","content":""},{"role":"assistant","content":""}]}`),
			[]byte(`{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"nested tool output"}]}]}`),
			[]byte(`{"messages":[{"role":"user","content":123},{"role":"assistant","content":null},{"role":"user","content":true}]}`),
			[]byte(`not valid json at all`),
			[]byte(`{"messages":[{"role":"user","content":"unclosed`),
			[]byte(`{"messages":[{"role":"user","content":"ok"}],"broken":invalid}`),
			[]byte(`{"messages":[{"role":"user","content":"ok"}]}{"extra":1}`),
		}
		for _, in := range noOps {
			var orig []byte
			if in != nil {
				orig = append([]byte{}, in...)
			}
			out := normalizeMessageContentBlocks(in)
			require.Equal(t, orig, out)
			if len(in) > 0 {
				require.Equal(t, unsafe.SliceData(in), unsafe.SliceData(out), "no-op must return the exact backing slice")
			}
		}
	})

	t.Run("empty string left untouched while non-empty sibling normalized", func(t *testing.T) {
		in := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":""},{"role":"assistant","content":" "},{"role":"user","content":"hello"}]}`)
		origCopy := append([]byte(nil), in...)

		out := normalizeMessageContentBlocks(in)
		require.Equal(t, origCopy, in, "must never mutate caller input buffer in place")

		var decoded map[string]any
		require.NoError(t, json.Unmarshal(out, &decoded))

		// Empty string "" stays "" (never converted to invalid [{"type":"text","text":""}]).
		c0 := gjson.GetBytes(out, "messages.0.content")
		require.Equal(t, gjson.String, c0.Type)
		require.Equal(t, "", c0.String())

		// Whitespace string " " is non-empty and normalized.
		c1 := gjson.GetBytes(out, "messages.1.content")
		require.True(t, c1.IsArray())
		require.Equal(t, "text", c1.Get("0.type").String())
		require.Equal(t, " ", c1.Get("0.text").String())

		// Normal string normalized to single text block array.
		c2 := gjson.GetBytes(out, "messages.2.content")
		require.True(t, c2.IsArray())
		require.Len(t, c2.Array(), 1)
		require.Equal(t, "text", c2.Get("0.type").String())
		require.Equal(t, "hello", c2.Get("0.text").String())

		// StripEmptyTextBlocks after normalization must not collapse messages.0 or messages.2.
		stripped := StripEmptyTextBlocks(out)
		require.Equal(t, out, stripped)

		// Idempotent: second call returns the exact same slice.
		out2 := normalizeMessageContentBlocks(out)
		require.Equal(t, unsafe.SliceData(out), unsafe.SliceData(out2))
	})

	t.Run("preserves escaped characters, unicode, HTML chars, and field order verbatim", func(t *testing.T) {
		in := []byte(`{"alpha":1,"system":"raw system <tag>&\"q\"","messages":[{"role":"user","content":"line1\nline2\t\"quoted\" \\slash <tag>&</tag> 中文 😀 \u0000\u001b\u007f \uD83D\uDE00","extra":true}],"omega":2}`)
		out := normalizeMessageContentBlocks(in)

		var decoded map[string]any
		require.NoError(t, json.Unmarshal(out, &decoded))

		// Top-level and message-level field order preserved.
		assertJSONTokenOrder(t, string(out), `"alpha"`, `"system"`, `"messages"`, `"role"`, `"content"`, `"extra"`, `"omega"`)

		// Raw HTML chars <tag>&</tag> preserved without encoding/json \u003c mangling.
		require.Contains(t, string(out), `<tag>&</tag>`)
		// system string left untouched.
		require.Equal(t, gjson.String, gjson.GetBytes(out, "system").Type)
		// Message text round-trips identically via encoding/json.
		msgs, ok := decoded["messages"].([]any)
		require.True(t, ok)
		msg0, ok := msgs[0].(map[string]any)
		require.True(t, ok)
		blocks, ok := msg0["content"].([]any)
		require.True(t, ok)
		require.Len(t, blocks, 1)
		blk, ok := blocks[0].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "text", blk["type"])
		require.Equal(t, "line1\nline2\t\"quoted\" \\slash <tag>&</tag> 中文 😀 \x00\x1b\x7f 😀", blk["text"])
		require.Equal(t, true, msg0["extra"])
	})

	t.Run("handles UTF-8 BOM and escaped JSON keys", func(t *testing.T) {
		in := append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"\u006dessages":[{"role":"user","\u0063ontent":"escaped key text"}]}`)...)
		out := normalizeMessageContentBlocks(in)
		require.True(t, bytes.HasPrefix(out, []byte{0xef, 0xbb, 0xbf}))
		trimmed := out[3:]
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(trimmed, &decoded))
		require.Equal(t, "text", gjson.GetBytes(trimmed, "messages.0.content.0.type").String())
		require.Equal(t, "escaped key text", gjson.GetBytes(trimmed, "messages.0.content.0.text").String())
	})

	t.Run("mixed string and array messages preserve cache_control and system role", func(t *testing.T) {
		in := []byte(`{"model":"claude-opus-5","messages":[` +
			`{"role":"user","content":[{"type":"text","text":"anchor","cache_control":{"type":"ephemeral","ttl":"1h"}}]},` +
			`{"role":"assistant","content":"reply-1"},` +
			`{"role":"system","content":"do not hoist"},` +
			`{"role":"user","content":[{"type":"text","text":"turn-2","cache_control":{"type":"ephemeral","ttl":"5m"}}]},` +
			`{"role":"assistant","content":"reply-2"}` +
			`]}`)
		out := normalizeMessageContentBlocks(in)

		require.False(t, gjson.GetBytes(out, "system").Exists(), "messages[].role=system must never be hoisted")
		require.Equal(t, "system", gjson.GetBytes(out, "messages.2.role").String())
		require.Equal(t, "do not hoist", gjson.GetBytes(out, "messages.2.content.0.text").String())

		// Original cache_control blocks and TTLs are completely untouched.
		require.Equal(t, "ephemeral", gjson.GetBytes(out, "messages.0.content.0.cache_control.type").String())
		require.Equal(t, "1h", gjson.GetBytes(out, "messages.0.content.0.cache_control.ttl").String())
		require.Equal(t, "ephemeral", gjson.GetBytes(out, "messages.3.content.0.cache_control.type").String())
		require.Equal(t, "5m", gjson.GetBytes(out, "messages.3.content.0.cache_control.ttl").String())

		// String messages normalized without injecting cache_control.
		require.Equal(t, "reply-1", gjson.GetBytes(out, "messages.1.content.0.text").String())
		require.False(t, gjson.GetBytes(out, "messages.1.content.0.cache_control").Exists())
		require.Equal(t, "reply-2", gjson.GetBytes(out, "messages.4.content.0.text").String())
		require.False(t, gjson.GetBytes(out, "messages.4.content.0.cache_control").Exists())
	})
}

func TestNormalizeMessageContentBlocks_SlidingBreakpoint4TurnStability(t *testing.T) {
	// Turn 3: messages[2] carries cache_control, so client serializes it as array.
	turn3 := []byte(`{"model":"claude-sonnet-4-5","system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"u1","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"assistant","content":"a1"},` +
		`{"role":"user","content":[{"type":"text","text":"u2","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"assistant","content":"a2"},` +
		`{"role":"user","content":[{"type":"text","text":"u3","cache_control":{"type":"ephemeral"}}]}` +
		`]}`)

	// Turn 4: breakpoint slides off messages[2] onto messages[6], so client degrades
	// messages[2].content from [{"type":"text","text":"u2","cache_control":...}] to "u2".
	turn4 := []byte(`{"model":"claude-sonnet-4-5","system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"u1","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"assistant","content":"a1"},` +
		`{"role":"user","content":"u2"},` +
		`{"role":"assistant","content":"a2"},` +
		`{"role":"user","content":[{"type":"text","text":"u3","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"assistant","content":"a3"},` +
		`{"role":"user","content":[{"type":"text","text":"u4","cache_control":{"type":"ephemeral"}}]}` +
		`]}`)

	out3 := enforceCacheControlLimit(normalizeMessageContentBlocks(turn3))
	out4 := enforceCacheControlLimit(normalizeMessageContentBlocks(turn4))

	// Across Turn 3 and Turn 4, every message up to index 4 has canonical array shape.
	for idx := 0; idx < 5; idx++ {
		c3 := gjson.GetBytes(out3, "messages."+string(rune('0'+idx))+".content")
		c4 := gjson.GetBytes(out4, "messages."+string(rune('0'+idx))+".content")
		require.True(t, c3.IsArray(), "turn 3 message %d content must be array", idx)
		require.True(t, c4.IsArray(), "turn 4 message %d content must be array", idx)
		require.Equal(t, c3.Get("0.type").String(), c4.Get("0.type").String())
		require.Equal(t, c3.Get("0.text").String(), c4.Get("0.text").String())
	}

	// Specifically verify degraded intermediate turn messages[2] in Turn 4 is canonical array.
	require.JSONEq(t, `[{"type":"text","text":"u2"}]`, gjson.GetBytes(out4, "messages.2.content").Raw)
	// And verify Turn 4 keeps all 4 cache_control breakpoints intact (system + u1 + u3 + u4).
	require.Equal(t, 4, strings.Count(string(out4), `"cache_control"`))
	require.True(t, gjson.GetBytes(out4, "system.0.cache_control").Exists())
	require.True(t, gjson.GetBytes(out4, "messages.0.content.0.cache_control").Exists())
	require.False(t, gjson.GetBytes(out4, "messages.2.content.0.cache_control").Exists())
	require.True(t, gjson.GetBytes(out4, "messages.4.content.0.cache_control").Exists())
	require.True(t, gjson.GetBytes(out4, "messages.6.content.0.cache_control").Exists())
}

func TestNormalizeMessageContentBlocks_ZeroAllocFastPath(t *testing.T) {
	// Build a realistic multi-turn payload where all messages[*].content are already arrays.
	var sb strings.Builder
	_, _ = sb.WriteString(`{"model":"claude-opus-5","system":[{"type":"text","text":"system prompt","cache_control":{"type":"ephemeral"}}],"messages":[`)
	for i := 0; i < 40; i++ {
		if i > 0 {
			_ = sb.WriteByte(',')
		}
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		_, _ = sb.WriteString(`{"role":"` + role + `","content":[{"type":"text","text":"` + strings.Repeat("payload-", 32) + `"}]}`)
	}
	_, _ = sb.WriteString(`]}`)
	body := []byte(sb.String())

	out := normalizeMessageContentBlocks(body)
	require.Equal(t, unsafe.SliceData(body), unsafe.SliceData(out))

	allocs := testing.AllocsPerRun(100, func() {
		res := normalizeMessageContentBlocks(body)
		if len(res) != len(body) {
			t.Fatal("unexpected length")
		}
	})
	require.Zero(t, allocs, "already-array messages must take zero-allocation fast path")
}

func TestNormalizeMessageContentBlocks_GenerateSessionHashParity(t *testing.T) {
	svc := &GatewayService{}
	cases := []struct {
		name string
		body []byte
	}{
		{
			name: "metadata user_id",
			body: []byte(`{"model":"claude-sonnet-4-5","metadata":{"user_id":"user_1234567890abcdef_account__session_11111111-2222-3333-4444-555555555555"},"messages":[{"role":"user","content":"hello"}]}`),
		},
		{
			name: "cacheable_content",
			body: []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":[{"type":"text","text":"anchor","cache_control":{"type":"ephemeral"}}]},{"role":"assistant","content":"reply"}]}`),
		},
		{
			name: "content fallback",
			body: []byte(`{"model":"claude-sonnet-4-5","system":"sys","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"world"}]}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parsedOrig, err := ParseGatewayRequest(NewRequestBodyRef(tc.body), "")
			require.NoError(t, err)
			normBody := normalizeMessageContentBlocks(tc.body)
			parsedNorm, err := ParseGatewayRequest(NewRequestBodyRef(normBody), "")
			require.NoError(t, err)

			require.Equal(t, svc.GenerateSessionHash(parsedOrig), svc.GenerateSessionHash(parsedNorm))
		})
	}
}

func TestGatewayService_Forward_NormalizesStringContentExceptStrictPassthrough(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Turn 4 sliding-breakpoint body: messages[2] degraded to bare string "u2".
	// 64-hex-char device id matches Claude Code's metadata.user_id pattern so
	// claude-cli UA is recognized as isClaudeCode=true (shouldMimicClaudeCode=false).
	ccUserID := "user_" + strings.Repeat("a", 64) + "_account__session_11111111-2222-3333-4444-555555555555"
	rawBody := []byte(`{"model":"claude-sonnet-4-5-20250929","stream":false,"max_tokens":64,"metadata":{"user_id":"` + ccUserID + `"},"system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"u1","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"assistant","content":"a1"},` +
		`{"role":"user","content":"u2"},` +
		`{"role":"assistant","content":"a2"},` +
		`{"role":"user","content":[{"type":"text","text":"u3","cache_control":{"type":"ephemeral"}}]}` +
		`]}`)

	tests := []struct {
		name               string
		userAgent          string
		account            *Account
		expectArrayContent bool
	}{
		{
			name:      "claude code client on OAuth (shouldMimicClaudeCode=false) normalizes string content",
			userAgent: "claude-cli/2.1.0",
			account: &Account{
				ID:          801,
				Name:        "oauth-cc",
				Platform:    PlatformAnthropic,
				Type:        AccountTypeOAuth,
				Concurrency: 1,
				Credentials: map[string]any{"access_token": "test-oauth-token"},
				Status:      StatusActive,
				Schedulable: true,
			},
			expectArrayContent: true,
		},
		{
			name:      "standard Anthropic APIKey (anthropic_passthrough=false) normalizes string content",
			userAgent: "custom-client/1.0",
			account: &Account{
				ID:          802,
				Name:        "apikey-standard",
				Platform:    PlatformAnthropic,
				Type:        AccountTypeAPIKey,
				Concurrency: 1,
				Credentials: map[string]any{"api_key": "test-upstream-key", "base_url": "https://api.anthropic.com"},
				Extra:       map[string]any{"anthropic_passthrough": false},
				Status:      StatusActive,
				Schedulable: true,
			},
			expectArrayContent: true,
		},
		{
			name:      "strict Anthropic APIKey passthrough (anthropic_passthrough=true) preserves body verbatim",
			userAgent: "claude-cli/2.1.0",
			account: &Account{
				ID:          803,
				Name:        "apikey-strict-passthrough",
				Platform:    PlatformAnthropic,
				Type:        AccountTypeAPIKey,
				Concurrency: 1,
				Credentials: map[string]any{"api_key": "test-upstream-key", "base_url": "https://api.anthropic.com"},
				Extra:       map[string]any{"anthropic_passthrough": true},
				Status:      StatusActive,
				Schedulable: true,
			},
			expectArrayContent: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			c.Request.Header.Set("User-Agent", tc.userAgent)

			upstream := &anthropicHTTPUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5-20250929","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":10,"output_tokens":5}}`)),
				},
			}
			cfg := &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
				Security: config.SecurityConfig{
					URLAllowlist: config.URLAllowlistConfig{Enabled: false},
				},
			}
			svc := &GatewayService{
				cfg:                  cfg,
				responseHeaderFilter: compileResponseHeaderFilter(cfg),
				httpUpstream:         upstream,
				rateLimitService:     &RateLimitService{},
				deferredService:      &DeferredService{},
			}

			parsed, err := ParseGatewayRequest(NewRequestBodyRef(append([]byte(nil), rawBody...)), "")
			require.NoError(t, err)

			res, err := svc.Forward(context.Background(), c, tc.account, parsed)
			require.NoError(t, err)
			require.NotNil(t, res)

			sent := upstream.lastBody
			if tc.expectArrayContent {
				require.JSONEq(t, `[{"type":"text","text":"a1"}]`, gjson.GetBytes(sent, "messages.1.content").Raw)
				require.JSONEq(t, `[{"type":"text","text":"u2"}]`, gjson.GetBytes(sent, "messages.2.content").Raw)
				require.JSONEq(t, `[{"type":"text","text":"a2"}]`, gjson.GetBytes(sent, "messages.3.content").Raw)
				// Original breakpoints preserved without rewriting.
				require.True(t, gjson.GetBytes(sent, "messages.0.content.0.cache_control").Exists())
				require.False(t, gjson.GetBytes(sent, "messages.2.content.0.cache_control").Exists())
				require.True(t, gjson.GetBytes(sent, "messages.4.content.0.cache_control").Exists())
			} else {
				require.Equal(t, gjson.String, gjson.GetBytes(sent, "messages.2.content").Type, "strict passthrough must not mutate string content")
				require.Equal(t, "u2", gjson.GetBytes(sent, "messages.2.content").String())
			}
		})
	}
}
