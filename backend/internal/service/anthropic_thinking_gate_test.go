package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// newThinkingRewriteEnabledSettingService 显式打开「请求整流器 → Anthropic thinking
// 改写」开关：下面两个端到端用例锁的是「打开后」的既有改写行为。
// 默认关闭（thinking 原样透传）由 anthropic_thinking_rewrite_toggle_test.go 覆盖。
func newThinkingRewriteEnabledSettingService(t *testing.T) *SettingService {
	t.Helper()
	raw, err := json.Marshal(RectifierSettings{
		Enabled:                         true,
		ThinkingSignatureEnabled:        true,
		ThinkingBudgetEnabled:           true,
		AnthropicThinkingRewriteEnabled: true,
	})
	require.NoError(t, err)
	return NewSettingService(&anthropicThinkingRewriteRepo{values: map[string]string{
		SettingKeyRectifierSettings: string(raw),
	}}, &config.Config{})
}

// 上游原文（实测）：
//
//	claude-opus-5-5 requires adaptive thinking; omit thinking or use
//	thinking.type=adaptive and output_config.effort
//
//	claude-sonnet-5-5 requires adaptive thinking or thinking.type=between_tools
//
//	"thinking.type.enabled" is not supported for this model.
//
// fable-5 全系连 disabling 都不允许（always-on adaptive）。
func TestAnthropicModelRequiresAdaptiveThinking(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		// 有上游原文的型号族
		{"claude-opus-5-5", true},
		{"claude-opus-5.5", true},
		{"claude-sonnet-5-5", true},
		{"claude-opus-5-6", true},
		{"claude-sonnet-5-6", true},
		{"claude-fable-5", true},
		{"claude-fable-5-1", true},
		// 带厂商前缀的别名（claudeVersionRe 未锚定，必须同样命中）
		{"anthropic/claude-opus-5.5", true},
		{"us.anthropic.claude-opus-5-5-v1", true},
		{"openrouter/anthropic/claude-fable-5-1", true},

		// claude-opus-5 故意不在内：它的 400 是 ".enabled.budget_tokens: Field required"，
		// 即 enabled 仍可用、只是必须带预算。
		{"claude-opus-5", false},
		{"us.anthropic.claude-opus-5-v1", false},
		{"claude-sonnet-5", false},
		// 5.5 之前的型号仍是老协议
		{"claude-opus-4-7", false},
		{"claude-opus-4-8", false},
		{"claude-sonnet-4-6", false},
		{"claude-haiku-4-5", false},
		{"claude-3-opus-20240229", false},
		// 5.5 不能被次版本前缀匹配误伤
		{"claude-opus-5-50", true},
		{"", false},
		{"gpt-5.6-sol", false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			require.Equal(t, tt.want, anthropicModelRequiresAdaptiveThinking(tt.model))
		})
	}
}

func TestSanitizeAnthropicThinkingForModel(t *testing.T) {
	t.Run("enabled 转 adaptive 并删掉预算", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","thinking":{"type":"enabled","budget_tokens":10000},"max_tokens":32000,"messages":[]}`)
		out := sanitizeAnthropicThinkingForModel(body, "claude-opus-5-5")

		require.Equal(t, "adaptive", gjson.GetBytes(out, "thinking.type").String())
		require.False(t, gjson.GetBytes(out, "thinking.budget_tokens").Exists())
		// 其它字段一个字节都不能动
		require.Equal(t, int64(32000), gjson.GetBytes(out, "max_tokens").Int())
		require.Equal(t, "claude-opus-5-5", gjson.GetBytes(out, "model").String())
	})

	t.Run("sonnet 5.5 走同一条路", func(t *testing.T) {
		body := []byte(`{"thinking":{"type":"enabled","budget_tokens":1024},"messages":[]}`)
		out := sanitizeAnthropicThinkingForModel(body, "anthropic/claude-sonnet-5.5")
		require.Equal(t, "adaptive", gjson.GetBytes(out, "thinking.type").String())
		require.False(t, gjson.GetBytes(out, "thinking.budget_tokens").Exists())
	})

	t.Run("已经是 adaptive 时字节级 no-op", func(t *testing.T) {
		body := []byte(`{"thinking":{"type":"adaptive","budget_tokens":5000},"messages":[]}`)
		require.Equal(t, string(body), string(sanitizeAnthropicThinkingForModel(body, "claude-opus-5-5")))
	})

	// 上游实测（2026-10-19）：opus-5-5 对 disabled 同样返回
	// "requires adaptive thinking"，所以必须整段删除（等价于省略 thinking）。
	t.Run("disabled 整段删除", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","thinking":{"type":"disabled"},"max_tokens":1024,"messages":[]}`)
		out := sanitizeAnthropicThinkingForModel(body, "claude-opus-5-5")
		require.False(t, gjson.GetBytes(out, "thinking").Exists())
		require.Equal(t, int64(1024), gjson.GetBytes(out, "max_tokens").Int())
	})

	t.Run("disabled 连同 budget_tokens 一起消失", func(t *testing.T) {
		body := []byte(`{"thinking":{"type":"disabled","budget_tokens":1024},"messages":[]}`)
		out := sanitizeAnthropicThinkingForModel(body, "claude-sonnet-5-5")
		require.False(t, gjson.GetBytes(out, "thinking").Exists())
	})

	t.Run("disabled 删除后一并清理依赖 thinking 的 context_management", func(t *testing.T) {
		body := []byte(`{"thinking":{"type":"disabled"},"context_management":{"edits":[{"type":"clear_thinking_20251015"},{"type":"compact_20251015"}]},"messages":[]}`)
		out := sanitizeAnthropicThinkingForModel(body, "claude-opus-5-5")
		require.False(t, gjson.GetBytes(out, "thinking").Exists())
		require.Len(t, gjson.GetBytes(out, "context_management.edits").Array(), 1)
		require.Equal(t, "compact_20251015", gjson.GetBytes(out, "context_management.edits.0.type").String())
	})

	// sonnet 5.5 接受 between_tools；opus 5.5 不接受（实测 400），要转 adaptive。
	t.Run("sonnet between_tools 原样保留", func(t *testing.T) {
		body := []byte(`{"thinking":{"type":"between_tools"},"messages":[]}`)
		require.Equal(t, string(body), string(sanitizeAnthropicThinkingForModel(body, "claude-sonnet-5-5")))
	})

	t.Run("opus between_tools 转 adaptive", func(t *testing.T) {
		body := []byte(`{"thinking":{"type":"between_tools","budget_tokens":2048},"messages":[]}`)
		out := sanitizeAnthropicThinkingForModel(body, "claude-opus-5-5")
		require.Equal(t, "adaptive", gjson.GetBytes(out, "thinking.type").String())
		require.False(t, gjson.GetBytes(out, "thinking.budget_tokens").Exists())
	})

	t.Run("老模型不碰", func(t *testing.T) {
		body := []byte(`{"thinking":{"type":"enabled","budget_tokens":10000},"messages":[]}`)
		require.Equal(t, string(body), string(sanitizeAnthropicThinkingForModel(body, "claude-opus-4-8")))
		require.Equal(t, string(body), string(sanitizeAnthropicThinkingForModel(body, "claude-opus-5")))
		disabled := []byte(`{"thinking":{"type":"disabled"},"messages":[]}`)
		require.Equal(t, string(disabled), string(sanitizeAnthropicThinkingForModel(disabled, "claude-opus-4-8")))
	})

	t.Run("无 thinking / 非对象都不碰", func(t *testing.T) {
		for _, raw := range []string{
			`{"thinking":{"type":"interleaved"}}`,
			`{"messages":[]}`,
			`{"thinking":"adaptive"}`,
			`{"thinking":null}`,
		} {
			body := []byte(raw)
			require.Equal(t, raw, string(sanitizeAnthropicThinkingForModel(body, "claude-opus-5-5")))
		}
	})

	t.Run("空 body 安全", func(t *testing.T) {
		require.Nil(t, sanitizeAnthropicThinkingForModel(nil, "claude-opus-5-5"))
		require.Empty(t, sanitizeAnthropicThinkingForModel([]byte{}, "claude-opus-5-5"))
	})
}

// 端到端：apikey 直连账号（无 passthrough）+ claude-opus-5-5，
// 客户端发 thinking.type=enabled → 出站必须是 adaptive。
func TestForwardAnthropicAPIKeyConvertsEnabledThinkingForOpus55(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &anthropicHTTPUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":10,"output_tokens":2}}`)),
		},
	}
	cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
	svc := &GatewayService{
		cfg:                  cfg,
		responseHeaderFilter: compileResponseHeaderFilter(cfg),
		httpUpstream:         upstream,
		rateLimitService:     &RateLimitService{},
		deferredService:      &DeferredService{},
		settingService:       newThinkingRewriteEnabledSettingService(t),
	}
	account := &Account{
		ID: 7, Name: "upstream-fixture", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "k", "base_url": "https://api.anthropic.com"},
		Status:      StatusActive, Schedulable: true,
	}

	body := []byte(`{"model":"claude-opus-5-5","max_tokens":32000,"stream":false,` +
		`"thinking":{"type":"enabled","budget_tokens":10000},` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)
	parsed := &ParsedRequest{Body: NewRequestBodyRef(body), Model: "claude-opus-5-5"}

	_, err := svc.Forward(context.Background(), c, account, parsed)
	require.NoError(t, err)

	wire := upstream.lastBody
	require.NotEmpty(t, wire)
	require.Equal(t, "adaptive", gjson.GetBytes(wire, "thinking.type").String())
	require.False(t, gjson.GetBytes(wire, "thinking.budget_tokens").Exists())
	require.Equal(t, "claude-opus-5-5", gjson.GetBytes(wire, "model").String())
	require.Equal(t, int64(32000), gjson.GetBytes(wire, "max_tokens").Int())
	require.Equal(t, "hi", gjson.GetBytes(wire, "messages.0.content.0.text").String())
}

// 端到端：CC 入站（/v1/chat/completions）经 CC→Responses→Anthropic 转换后，
// 合成的 thinking.type=enabled 必须在出站前改成 adaptive，否则 opus-5-5 必 400。
func TestForwardAsChatCompletionsRewritesSynthesizedThinkingForOpus55(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &anthropicHTTPUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader(strings.Join([]string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-opus-5-5","usage":{"input_tokens":3,"output_tokens":0}}}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`,
				``,
				`event: message_delta`,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
				``,
				`event: message_stop`,
				`data: {"type":"message_stop"}`,
				``,
			}, "\n"))),
		},
	}
	cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
	svc := &GatewayService{
		cfg:                  cfg,
		responseHeaderFilter: compileResponseHeaderFilter(cfg),
		httpUpstream:         upstream,
		rateLimitService:     &RateLimitService{},
		deferredService:      &DeferredService{},
		settingService:       newThinkingRewriteEnabledSettingService(t),
	}
	account := &Account{
		ID: 201, Name: "anthropic-apikey-cc", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "k", "base_url": "https://api.anthropic.com"},
		Status:      StatusActive, Schedulable: true,
	}

	body := []byte(`{"model":"claude-opus-5-5","stream":false,"reasoning_effort":"high",` +
		`"messages":[{"role":"user","content":"hi"}]}`)

	_, _ = svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)

	wire := upstream.lastBody
	require.NotEmpty(t, wire, "upstream request must have been built")
	require.Equal(t, "adaptive", gjson.GetBytes(wire, "thinking.type").String(),
		"CC→Anthropic conversion synthesizes enabled; it must be rewritten to adaptive")
	require.False(t, gjson.GetBytes(wire, "thinking.budget_tokens").Exists())
	require.Equal(t, "claude-opus-5-5", gjson.GetBytes(wire, "model").String())
}

// 端到端：非透传 Anthropic apikey 账号绝不自动吞掉空签名或缺失签名的 thinking 块，
// 必须原样转发给上游并返回上游 400 错误。
func TestForwardAnthropicAPIKeyPreservesEmptyAndMissingSignatureThinkingBlocks(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		expectSig bool
		errMsg    string
	}{
		{
			name:      "empty signature preserved and upstream 400 returned",
			body:      `{"model":"claude-opus-4-6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":[{"type":"text","text":"q"}]},{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""},{"type":"text","text":"a"}]},{"role":"user","content":[{"type":"text","text":"q2"}]}]}`,
			expectSig: true,
			errMsg:    `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid signature in thinking block"}}`,
		},
		{
			name:      "missing signature field preserved and upstream 400 returned",
			body:      `{"model":"claude-opus-4-6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":[{"type":"text","text":"q"}]},{"role":"assistant","content":[{"type":"thinking","thinking":"t"},{"type":"text","text":"a"}]},{"role":"user","content":[{"type":"text","text":"q2"}]}]}`,
			expectSig: false,
			errMsg:    `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0.thinking.signature: Field required"}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			c.Request.Header.Set("Content-Type", "application/json")

			upstream := &anthropicHTTPUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(tc.errMsg)),
				},
			}
			cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
			svc := &GatewayService{
				cfg:                  cfg,
				responseHeaderFilter: compileResponseHeaderFilter(cfg),
				httpUpstream:         upstream,
				rateLimitService:     &RateLimitService{},
				deferredService:      &DeferredService{},
			}
			account := &Account{
				ID: 8, Name: "anthropic-non-passthrough", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Concurrency: 1,
				Credentials: map[string]any{"api_key": "k", "base_url": "https://api.anthropic.com"},
				Status:      StatusActive, Schedulable: true,
			}

			parsed := &ParsedRequest{Body: NewRequestBodyRef([]byte(tc.body)), Model: "claude-opus-4-6"}
			_, err := svc.Forward(context.Background(), c, account, parsed)
			require.Error(t, err)
			require.Equal(t, http.StatusBadRequest, rec.Code)

			wire := upstream.lastBody
			require.NotEmpty(t, wire)
			require.Equal(t, "thinking", gjson.GetBytes(wire, "messages.1.content.0.type").String(),
				"empty/missing-signature thinking block must NOT be stripped before forwarding on Anthropic accounts")
			require.Equal(t, tc.expectSig, gjson.GetBytes(wire, "messages.1.content.0.signature").Exists())
		})
	}
}

// 端到端：OAuth Anthropic 账号即使默认开启签名整流，收到空签名 400 也不能降级 thinking 后重试成 200。
func TestForwardOAuthAnthropicPreservesSignature400WithoutDowngradeRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	upstream := &anthropicHTTPUpstreamRecorder{
		respQueue: []*http.Response{
			{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid signature in thinking block"}}`)),
			},
			{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":10,"output_tokens":2}}`)),
			},
		},
	}
	cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
	svc := &GatewayService{
		cfg:                  cfg,
		responseHeaderFilter: compileResponseHeaderFilter(cfg),
		httpUpstream:         upstream,
		rateLimitService:     &RateLimitService{},
		deferredService:      &DeferredService{},
		settingService:       newThinkingRewriteEnabledSettingService(t),
	}
	account := &Account{
		ID: 9, Name: "anthropic-oauth", Platform: PlatformAnthropic, Type: AccountTypeOAuth,
		Concurrency: 1,
		Credentials: map[string]any{"access_token": "test-oauth-token"},
		Status:      StatusActive, Schedulable: true,
	}
	body := `{"model":"claude-opus-4-6","max_tokens":64,"stream":false,"messages":[{"role":"user","content":[{"type":"text","text":"q"}]},{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""},{"type":"text","text":"a"}]},{"role":"user","content":[{"type":"text","text":"q2"}]}]}`
	parsed := &ParsedRequest{Body: NewRequestBodyRef([]byte(body)), Model: "claude-opus-4-6"}

	ctx := SetClaudeCodeClient(context.Background(), true)
	_, err := svc.Forward(ctx, c, account, parsed)
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, 1, upstream.calls, "Anthropic signature 400 must not trigger a downgrade retry")
	require.Equal(t, "thinking", gjson.GetBytes(upstream.lastBody, "messages.1.content.0.type").String(),
		"OAuth Anthropic account wire body must keep the unsigned thinking block")
}

// 端到端（工单 #492）：即使请求整流器默认关闭（AnthropicThinkingRewriteEnabled=false），
// /v1/chat/completions 与 /v1/responses 经跨协议桥发往 APIKey / OAuth 账号的
// claude-opus-5-6 / claude-sonnet-5-6 / claude-fable-5 以及映射后的目标模型，
// 均必须直接生成 adaptive thinking（不得生成 enabled+budget_tokens）且清理不兼容的 temperature。
func TestForwardAsChatCompletionsAndResponses_AdaptiveOnlyWithRewriteOff(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newSSEOK := func(model string) *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader(strings.Join([]string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"id":"msg_492","type":"message","role":"assistant","content":[],"model":"` + model + `","usage":{"input_tokens":5,"output_tokens":0}}}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"ok"}}`,
				``,
				`event: message_delta`,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
				``,
				`event: message_stop`,
				`data: {"type":"message_stop"}`,
				``,
			}, "\n"))),
		}
	}

	cases := []struct {
		name           string
		endpoint       string
		account        *Account
		body           string
		wantModel      string
		wantThinkType  string
		wantEffort     string
		wantTempExists bool
		wantTemp       float64
	}{
		{
			name:     "cc_apikey_opus_5_6_reasoning_effort_and_temp",
			endpoint: "/v1/chat/completions",
			account: &Account{
				ID: 4921, Name: "anthropic-apikey", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Concurrency: 1, Credentials: map[string]any{"api_key": "k", "base_url": "https://api.anthropic.com"},
				Status: StatusActive, Schedulable: true,
			},
			body:           `{"model":"claude-opus-5-6","stream":false,"reasoning_effort":"high","temperature":0.7,"messages":[{"role":"user","content":"hi"}]}`,
			wantModel:      "claude-opus-5-6",
			wantThinkType:  "adaptive",
			wantEffort:     "high",
			wantTempExists: false,
		},
		{
			name:     "cc_apikey_sonnet_5_6_nested_reasoning_effort",
			endpoint: "/v1/chat/completions",
			account: &Account{
				ID: 4922, Name: "anthropic-apikey", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Concurrency: 1, Credentials: map[string]any{"api_key": "k", "base_url": "https://api.anthropic.com"},
				Status: StatusActive, Schedulable: true,
			},
			body:           `{"model":"claude-sonnet-5-6","stream":false,"reasoning":{"effort":"xhigh"},"temperature":0.5,"messages":[{"role":"user","content":"hi"}]}`,
			wantModel:      "claude-sonnet-5-6",
			wantThinkType:  "adaptive",
			wantEffort:     "max",
			wantTempExists: false,
		},
		{
			name:     "cc_apikey_explicit_enabled_thinking_on_fable_5",
			endpoint: "/v1/chat/completions",
			account: &Account{
				ID: 4923, Name: "anthropic-apikey", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Concurrency: 1, Credentials: map[string]any{"api_key": "k", "base_url": "https://api.anthropic.com"},
				Status: StatusActive, Schedulable: true,
			},
			body:           `{"model":"claude-fable-5","stream":false,"thinking":{"type":"enabled","budget_tokens":10000},"temperature":0.4,"messages":[{"role":"user","content":"hi"}]}`,
			wantModel:      "claude-fable-5",
			wantThinkType:  "adaptive",
			wantEffort:     "",
			wantTempExists: false,
		},
		{
			name:     "cc_apikey_mapped_alias_to_opus_5_6",
			endpoint: "/v1/chat/completions",
			account: &Account{
				ID: 4924, Name: "anthropic-apikey-mapped", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Concurrency: 1,
				Credentials: map[string]any{
					"api_key":       "k",
					"base_url":      "https://api.anthropic.com",
					"model_mapping": map[string]any{"my-opus-alias": "claude-opus-5-6"},
				},
				Status: StatusActive, Schedulable: true,
			},
			body:           `{"model":"my-opus-alias","stream":false,"reasoning_effort":"medium","temperature":0.6,"messages":[{"role":"user","content":"hi"}]}`,
			wantModel:      "claude-opus-5-6",
			wantThinkType:  "adaptive",
			wantEffort:     "medium",
			wantTempExists: false,
		},
		{
			name:     "cc_oauth_mimicry_keeps_adaptive_and_temp_1",
			endpoint: "/v1/chat/completions",
			account: &Account{
				ID: 4925, Name: "anthropic-oauth", Platform: PlatformAnthropic, Type: AccountTypeOAuth,
				Concurrency: 1, Credentials: map[string]any{"access_token": "tok"},
				Status: StatusActive, Schedulable: true,
			},
			body:           `{"model":"claude-opus-5-6","stream":false,"reasoning_effort":"high","temperature":0.3,"messages":[{"role":"user","content":"hi"}]}`,
			wantModel:      "claude-opus-5-6",
			wantThinkType:  "adaptive",
			wantEffort:     "high",
			wantTempExists: true,
			wantTemp:       1,
		},
		{
			name:     "responses_apikey_opus_5_6_adaptive_and_drops_topk",
			endpoint: "/v1/responses",
			account: &Account{
				ID: 4926, Name: "anthropic-apikey-resp", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Concurrency: 1, Credentials: map[string]any{"api_key": "k", "base_url": "https://api.anthropic.com"},
				Status: StatusActive, Schedulable: true,
			},
			body:           `{"model":"claude-opus-5-6","stream":false,"reasoning":{"effort":"high"},"temperature":0.7,"top_k":40,"input":"hi"}`,
			wantModel:      "claude-opus-5-6",
			wantThinkType:  "adaptive",
			wantEffort:     "high",
			wantTempExists: false,
		},
		{
			name:     "cc_apikey_legacy_sonnet_4_5_keeps_enabled",
			endpoint: "/v1/chat/completions",
			account: &Account{
				ID: 4927, Name: "anthropic-apikey-legacy", Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
				Concurrency: 1, Credentials: map[string]any{"api_key": "k", "base_url": "https://api.anthropic.com"},
				Status: StatusActive, Schedulable: true,
			},
			body:           `{"model":"claude-sonnet-4-5","stream":false,"reasoning_effort":"high","temperature":0.7,"messages":[{"role":"user","content":"hi"}]}`,
			wantModel:      "claude-sonnet-4-5",
			wantThinkType:  "enabled",
			wantEffort:     "high",
			wantTempExists: false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, tc.endpoint, nil)
			c.Request.Header.Set("Content-Type", "application/json")

			upstream := &anthropicHTTPUpstreamRecorder{resp: newSSEOK(tc.wantModel)}
			cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
			// Default settingService keeps AnthropicThinkingRewriteEnabled == false.
			svc := &GatewayService{
				cfg:                  cfg,
				responseHeaderFilter: compileResponseHeaderFilter(cfg),
				httpUpstream:         upstream,
				rateLimitService:     &RateLimitService{},
				deferredService:      &DeferredService{},
				settingService:       newAnthropicThinkingRewriteService(t, &anthropicThinkingRewriteRepo{}),
			}

			if tc.endpoint == "/v1/responses" {
				_, err := svc.ForwardAsResponses(context.Background(), c, tc.account, []byte(tc.body), nil)
				require.NoError(t, err)
			} else {
				_, err := svc.ForwardAsChatCompletions(context.Background(), c, tc.account, []byte(tc.body), nil)
				require.NoError(t, err)
			}

			wire := upstream.lastBody
			require.NotEmpty(t, wire)
			require.Equal(t, tc.wantModel, gjson.GetBytes(wire, "model").String())
			require.Equal(t, tc.wantThinkType, gjson.GetBytes(wire, "thinking.type").String())
			if tc.wantThinkType == "adaptive" {
				require.False(t, gjson.GetBytes(wire, "thinking.budget_tokens").Exists())
			} else {
				require.Greater(t, gjson.GetBytes(wire, "thinking.budget_tokens").Int(), int64(0))
			}
			if tc.wantEffort != "" {
				require.Equal(t, tc.wantEffort, gjson.GetBytes(wire, "output_config.effort").String())
			}
			require.Equal(t, tc.wantTempExists, gjson.GetBytes(wire, "temperature").Exists())
			if tc.wantTempExists {
				require.Equal(t, tc.wantTemp, gjson.GetBytes(wire, "temperature").Float())
			}
			require.False(t, gjson.GetBytes(wire, "top_k").Exists())
		})
	}
}

func TestRectifyThinkingBudgetSkipsAdaptiveOnlyModels(t *testing.T) {
	t.Parallel()

	for _, model := range []string{"claude-opus-5-6", "claude-sonnet-5-6", "claude-fable-5"} {
		body := []byte(`{"model":"` + model + `","max_tokens":4096,"thinking":{"type":"disabled"},"messages":[]}`)
		got, applied := RectifyThinkingBudget(body)
		require.False(t, applied, "model=%s must never be rectified to thinking.type=enabled", model)
		require.Equal(t, string(body), string(got))
	}
}
