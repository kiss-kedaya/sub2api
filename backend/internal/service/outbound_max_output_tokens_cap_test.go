package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestClampOutboundMaxOutputTokens_ZeroMutationFastPath(t *testing.T) {
	cases := []struct {
		name     string
		protocol incompleteRequestProtocol
		body     string
		cap      int
	}{
		{
			name:     "anthropic omitted max_tokens",
			protocol: incompleteProtocolAnthropic,
			body:     `{"model":"claude-haiku-4-5","messages":[{"role":"user","content":"hi"}]}`,
			cap:      64000,
		},
		{
			name:     "anthropic equal to cap with invalid thinking budget untouched",
			protocol: incompleteProtocolAnthropic,
			body:     `{"model":"claude-haiku-4-5","max_tokens":64000,"thinking":{"type":"enabled","budget_tokens":64000},"messages":[]}`,
			cap:      64000,
		},
		{
			name:     "anthropic zero and negative untouched",
			protocol: incompleteProtocolAnthropic,
			body:     `{"model":"claude-haiku-4-5","max_tokens":-100,"messages":[]}`,
			cap:      64000,
		},
		{
			name:     "anthropic non-number untouched",
			protocol: incompleteProtocolAnthropic,
			body:     `{"model":"claude-haiku-4-5","max_tokens":"99999999","messages":[]}`,
			cap:      64000,
		},
		{
			name:     "openai chat within cap",
			protocol: incompleteProtocolOpenAIChat,
			body:     `{"model":"gpt-5.4","max_tokens":4096,"max_completion_tokens":8192,"messages":[]}`,
			cap:      128000,
		},
		{
			name:     "openai responses within cap",
			protocol: incompleteProtocolOpenAIResponses,
			body:     `{"model":"gpt-5.4","max_output_tokens":16384,"input":"hi"}`,
			cap:      128000,
		},
		{
			name:     "gemini 1M model within 1.1M cap",
			protocol: incompleteProtocolGemini,
			body:     `{"contents":[],"generationConfig":{"maxOutputTokens":1048576}}`,
			cap:      DefaultMaxOutputTokensGlobalCap,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := []byte(tc.body)
			out, res := clampOutboundMaxOutputTokens(orig, tc.protocol, tc.cap)
			require.False(t, res.Clamped)
			require.Equal(t, tc.body, string(out))
			require.Equal(t, unsafe.SliceData(orig), unsafe.SliceData(out), "no-op fast path must return caller slice untouched")
		})
	}
}

func TestClampOutboundMaxOutputTokens_AllProtocolsAndThinkingGuard(t *testing.T) {
	t.Run("anthropic clamps max_tokens and thinking budget when budget >= cap", func(t *testing.T) {
		orig := []byte(`{"model":"claude-haiku-4-5","max_tokens":128000,"thinking":{"type":"enabled","budget_tokens":100000},"messages":[]}`)
		out, res := clampOutboundMaxOutputTokens(orig, incompleteProtocolAnthropic, 64000)
		require.True(t, res.Clamped)
		require.Equal(t, "max_tokens", res.Field)
		require.Equal(t, "128000", res.Original)
		require.True(t, res.ThinkingBudgetClamped)
		require.Equal(t, int64(64000), gjson.GetBytes(out, "max_tokens").Int())
		require.Equal(t, int64(63999), gjson.GetBytes(out, "thinking.budget_tokens").Int())
		require.Equal(t, int64(128000), gjson.GetBytes(orig, "max_tokens").Int(), "caller slice must not be mutated")
	})

	t.Run("anthropic clamps thinking budget when budget == cap", func(t *testing.T) {
		orig := []byte(`{"model":"claude-haiku-4-5","max_tokens":128000,"thinking":{"type":"enabled","budget_tokens":64000}}`)
		out, res := clampOutboundMaxOutputTokens(orig, incompleteProtocolAnthropic, 64000)
		require.True(t, res.Clamped)
		require.True(t, res.ThinkingBudgetClamped)
		require.Equal(t, int64(64000), gjson.GetBytes(out, "max_tokens").Int())
		require.Equal(t, int64(63999), gjson.GetBytes(out, "thinking.budget_tokens").Int())
	})

	t.Run("anthropic preserves thinking budget below cap", func(t *testing.T) {
		orig := []byte(`{"model":"claude-haiku-4-5","max_tokens":128000,"thinking":{"type":"enabled","budget_tokens":16000}}`)
		out, res := clampOutboundMaxOutputTokens(orig, incompleteProtocolAnthropic, 64000)
		require.True(t, res.Clamped)
		require.False(t, res.ThinkingBudgetClamped)
		require.Equal(t, int64(64000), gjson.GetBytes(out, "max_tokens").Int())
		require.Equal(t, int64(16000), gjson.GetBytes(out, "thinking.budget_tokens").Int())
	})

	t.Run("openai chat clamps both max_tokens and max_completion_tokens", func(t *testing.T) {
		orig := []byte(`{"model":"deepseek-chat","max_tokens":200000,"max_completion_tokens":300000,"messages":[]}`)
		out, res := clampOutboundMaxOutputTokens(orig, incompleteProtocolOpenAIChat, 65536)
		require.True(t, res.Clamped)
		require.Equal(t, "max_tokens,max_completion_tokens", res.Field)
		require.Equal(t, int64(65536), gjson.GetBytes(out, "max_tokens").Int())
		require.Equal(t, int64(65536), gjson.GetBytes(out, "max_completion_tokens").Int())
	})

	t.Run("openai responses clamps max_output_tokens", func(t *testing.T) {
		orig := []byte(`{"type":"response.create","model":"gpt-5.4","max_output_tokens":99999999,"input":"hi"}`)
		out, res := clampOutboundMaxOutputTokens(orig, incompleteProtocolOpenAIResponses, 128000)
		require.True(t, res.Clamped)
		require.Equal(t, "max_output_tokens", res.Field)
		require.Equal(t, int64(128000), gjson.GetBytes(out, "max_output_tokens").Int())
	})

	t.Run("gemini clamps camelCase, snake_case, and wrapped request fields plus thinkingBudget", func(t *testing.T) {
		camel := []byte(`{"contents":[],"generationConfig":{"maxOutputTokens":99999999,"thinkingConfig":{"thinkingBudget":80000}}}`)
		out, res := clampOutboundMaxOutputTokens(camel, incompleteProtocolGemini, 65536)
		require.True(t, res.Clamped)
		require.True(t, res.ThinkingBudgetClamped)
		require.Equal(t, int64(65536), gjson.GetBytes(out, "generationConfig.maxOutputTokens").Int())
		require.Equal(t, int64(65535), gjson.GetBytes(out, "generationConfig.thinkingConfig.thinkingBudget").Int())

		snake := []byte(`{"contents":[],"generation_config":{"max_output_tokens":99999999,"thinking_config":{"thinking_budget":65536}}}`)
		outSnake, resSnake := clampOutboundMaxOutputTokens(snake, incompleteProtocolGemini, 65536)
		require.True(t, resSnake.Clamped)
		require.True(t, resSnake.ThinkingBudgetClamped)
		require.Equal(t, int64(65536), gjson.GetBytes(outSnake, "generation_config.max_output_tokens").Int())
		require.Equal(t, int64(65535), gjson.GetBytes(outSnake, "generation_config.thinking_config.thinking_budget").Int())

		wrapped := []byte(`{"project":"p","model":"gemini-3-pro","request":{"contents":[],"generationConfig":{"maxOutputTokens":99999999}}}`)
		outWrapped, resWrapped := clampOutboundMaxOutputTokens(wrapped, incompleteProtocolGemini, 65536)
		require.True(t, resWrapped.Clamped)
		require.Equal(t, int64(65536), gjson.GetBytes(outWrapped, "request.generationConfig.maxOutputTokens").Int())
	})
}

func TestClampOutboundMaxOutputTokens_OverflowFloatAndEscapedKeys(t *testing.T) {
	clampedCases := []struct {
		name string
		body string
	}{
		{name: "huge int overflow", body: `{"max_tokens":99999999999999999999999999}`},
		{name: "int64 max + 1", body: `{"max_tokens":9223372036854775808}`},
		{name: "float infinity overflow", body: `{"max_tokens":1e400}`},
		{name: "positive float", body: `{"max_tokens":99999999.5}`},
		{name: "scientific notation", body: `{"max_tokens":1e9}`},
		{name: "unicode escaped key", body: `{"\u006dax_tokens":99999999}`},
	}
	for _, tc := range clampedCases {
		t.Run(tc.name, func(t *testing.T) {
			out, res := clampOutboundMaxOutputTokens([]byte(tc.body), incompleteProtocolAnthropic, 64000)
			require.True(t, res.Clamped, "body=%s", tc.body)
			require.Equal(t, int64(64000), gjson.GetBytes(out, "max_tokens").Int())
		})
	}

	untouchedCases := []struct {
		name string
		body string
	}{
		{name: "negative overflow", body: `{"max_tokens":-99999999999999999999999}`},
		{name: "zero float", body: `{"max_tokens":0.0}`},
		{name: "underflow scientific", body: `{"max_tokens":1e-400}`},
		{name: "small float below cap", body: `{"max_tokens":4096.5}`},
	}
	for _, tc := range untouchedCases {
		t.Run(tc.name, func(t *testing.T) {
			orig := []byte(tc.body)
			out, res := clampOutboundMaxOutputTokens(orig, incompleteProtocolAnthropic, 64000)
			require.False(t, res.Clamped)
			require.Equal(t, tc.body, string(out))
		})
	}
}

func TestClampOutboundMaxOutputTokens_FailoverImmutability(t *testing.T) {
	original := []byte(`{"model":"claude-opus-5-5","max_tokens":256000,"messages":[]}`)

	// First attempt hits a 64k-cap account/model.
	firstOut, firstRes := clampOutboundMaxOutputTokens(original, incompleteProtocolAnthropic, 64000)
	require.True(t, firstRes.Clamped)
	require.Equal(t, int64(64000), gjson.GetBytes(firstOut, "max_tokens").Int())

	// Second attempt fails over to a 128k-cap model; must recompute from original 256000.
	secondOut, secondRes := clampOutboundMaxOutputTokens(original, incompleteProtocolAnthropic, 128000)
	require.True(t, secondRes.Clamped)
	require.Equal(t, int64(128000), gjson.GetBytes(secondOut, "max_tokens").Int())
	require.Equal(t, int64(256000), gjson.GetBytes(original, "max_tokens").Int())
}

func TestResolveEffectiveMaxOutputTokensCap_PrecedenceAndSettings(t *testing.T) {
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"claude-haiku-4-5": {MaxOutputTokens: 64000},
			"gemini-4-argon":   {MaxOutputTokens: 1_048_576},
		},
	}
	billingSvc := &BillingService{pricingService: ps}
	settingSvc := &SettingService{}

	// Default settings: enabled=true, globalCap=1,100,000.
	capVal, src := resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, nil, "claude-haiku-4-5")
	require.Equal(t, 64000, capVal)
	require.Equal(t, "model", src)

	// 1M-class model stays at 1,048,576 under 1.1M global ceiling.
	capVal, src = resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, nil, "gemini-4-argon")
	require.Equal(t, 1_048_576, capVal)
	require.Equal(t, "model", src)

	// Unknown model falls back to global cap 1,100,000.
	capVal, src = resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, nil, "brand-new-unknown-model")
	require.Equal(t, DefaultMaxOutputTokensGlobalCap, capVal)
	require.Equal(t, "global", src)

	// Built-in catalog metadata supplies model max_output_tokens (384K = 393,216) for DeepSeek V4.1 Flash 1214
	// even when neither PricingService nor account upstream_model_metadata has an entry yet.
	capVal, src = resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, nil, "deepseek-v4.1-flash-1214")
	require.Equal(t, 393_216, capVal)
	require.Equal(t, "model", src)
	out, res := clampOutboundMaxOutputTokens([]byte(`{"model":"deepseek-v4.1-flash-1214","max_tokens":9999999,"messages":[]}`), incompleteProtocolOpenAIChat, capVal)
	require.True(t, res.Clamped)
	require.Equal(t, int64(393_216), gjson.GetBytes(out, "max_tokens").Int())

	// Account-level upstream_model_metadata applies when PricingService doesn't know the model.
	accWithMeta := &Account{
		ID: 42,
		Extra: map[string]any{
			"upstream_model_metadata": map[string]any{
				"models": map[string]any{
					"vendor-custom-model": map[string]any{"max_output_tokens": 32768},
				},
			},
		},
	}
	capVal, src = resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, accWithMeta, "vendor-custom-model")
	require.Equal(t, 32768, capVal)
	require.Equal(t, "model", src)

	// Lowered global cap acts as hard ceiling over larger model limits.
	settingSvc.publishMaxOutputTokensCapSettings(MaxOutputTokensCapSettings{
		Enabled:   true,
		GlobalCap: 16384,
	})
	capVal, src = resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, nil, "claude-haiku-4-5")
	require.Equal(t, 16384, capVal)
	require.Equal(t, "global", src)

	// Disabled toggle turns off clamping completely.
	settingSvc.publishMaxOutputTokensCapSettings(MaxOutputTokensCapSettings{
		Enabled:   false,
		GlobalCap: 16384,
	})
	capVal, src = resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, nil, "claude-haiku-4-5")
	require.Equal(t, 0, capVal)
	require.Equal(t, "", src)

	// Cache invalidation restores defaults when settingRepo is nil.
	settingSvc.invalidateMaxOutputTokensCapSettingsCache()
	require.Equal(t, DefaultMaxOutputTokensCapSettings(), settingSvc.GetMaxOutputTokensCapSettings(context.Background()))
}

func TestParseMaxOutputTokensCapSettings(t *testing.T) {
	require.Equal(t, DefaultMaxOutputTokensCapSettings(), parseMaxOutputTokensCapSettings(nil))

	parsed := parseMaxOutputTokensCapSettings(map[string]string{
		SettingKeyMaxOutputTokensCapEnabled: "false",
		SettingKeyMaxOutputTokensGlobalCap:  "2000000",
	})
	require.False(t, parsed.Enabled)
	require.Equal(t, 2_000_000, parsed.GlobalCap)

	// Out-of-range values fall back to default 1.1M.
	badLow := parseMaxOutputTokensCapSettings(map[string]string{
		SettingKeyMaxOutputTokensGlobalCap: "100",
	})
	require.Equal(t, DefaultMaxOutputTokensGlobalCap, badLow.GlobalCap)

	badHigh := parseMaxOutputTokensCapSettings(map[string]string{
		SettingKeyMaxOutputTokensGlobalCap: "99999999",
	})
	require.Equal(t, DefaultMaxOutputTokensGlobalCap, badHigh.GlobalCap)
}

func TestOutboundBuilders_MaxOutputTokensCapIntegration(t *testing.T) {
	gin.SetMode(gin.TestMode)

	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"claude-haiku-4-5": {MaxOutputTokens: 64000},
			"gpt-5.4":          {MaxOutputTokens: 128000},
		},
	}
	billingSvc := &BillingService{pricingService: ps}
	settingSvc := &SettingService{}

	t.Run("Anthropic passthrough preserves per-model out-of-range values and clamps only above global ceiling", func(t *testing.T) {
		gw := &GatewayService{
			cfg:            &config.Config{},
			billingService: billingSvc,
			settingService: settingSvc,
		}
		acc := &Account{
			ID:       101,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Extra:    map[string]any{"anthropic_passthrough": true},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		// Exceeds model's 64K limit but stays within 1.1M global ceiling: must pass through
		// untouched so upstream enforces its native parameter bounds (HTTP 400).
		overModel := []byte(`{"model":"claude-haiku-4-5","max_tokens":128000,"thinking":{"type":"enabled","budget_tokens":96000},"messages":[]}`)
		_, overModelWire, err := gw.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, overModel, "test-token-value")
		require.NoError(t, err)
		require.Equal(t, string(overModel), string(overModelWire))

		// Exceeds 1.1M global ceiling: clamped to 1,100,000 with thinking.budget_tokens < cap.
		oversized := []byte(`{"model":"claude-haiku-4-5","max_tokens":2000000,"thinking":{"type":"enabled","budget_tokens":1500000},"messages":[]}`)
		_, wireBody, err := gw.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, oversized, "test-token-value")
		require.NoError(t, err)
		require.Equal(t, int64(DefaultMaxOutputTokensGlobalCap), gjson.GetBytes(wireBody, "max_tokens").Int())
		require.Equal(t, int64(DefaultMaxOutputTokensGlobalCap-1), gjson.GetBytes(wireBody, "thinking.budget_tokens").Int())

		normal := []byte(`{"model":"claude-haiku-4-5","max_tokens":8192,"messages":[]}`)
		_, normalWire, err := gw.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, normal, "test-token-value")
		require.NoError(t, err)
		require.Equal(t, string(normal), string(normalWire))

		// Disabled switch leaves even values above the global ceiling untouched.
		disabledSettings := &SettingService{}
		disabledSettings.publishMaxOutputTokensCapSettings(MaxOutputTokensCapSettings{Enabled: false, GlobalCap: DefaultMaxOutputTokensGlobalCap})
		gwDisabled := &GatewayService{
			cfg:            &config.Config{},
			billingService: billingSvc,
			settingService: disabledSettings,
		}
		_, disabledWire, err := gwDisabled.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, oversized, "test-token-value")
		require.NoError(t, err)
		require.Equal(t, string(oversized), string(disabledWire))
	})

	t.Run("OpenAI passthrough preserves per-model boundary tests and clamps only above global ceiling", func(t *testing.T) {
		ogw := &OpenAIGatewayService{
			cfg:            &config.Config{},
			billingService: billingSvc,
			settingService: settingSvc,
		}
		acc := &Account{
			ID:       102,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		// Exceeds gpt-5.4's 128K limit but <= 1.1M global ceiling: untouched.
		overModel := []byte(`{"model":"gpt-5.4","max_output_tokens":1000000,"input":"hello"}`)
		reqOverModel, err := ogw.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, acc, overModel, "test-token-value")
		require.NoError(t, err)
		var bufOver [512]byte
		nOver, _ := reqOverModel.Body.Read(bufOver[:])
		require.Equal(t, int64(1_000_000), gjson.GetBytes(bufOver[:nOver], "max_output_tokens").Int())

		// Absurd value > 1.1M global ceiling: clamped to 1,100,000.
		oversized := []byte(`{"model":"gpt-5.4","max_output_tokens":99999999,"input":"hello"}`)
		req, err := ogw.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, acc, oversized, "test-token-value")
		require.NoError(t, err)
		var buf [512]byte
		n, _ := req.Body.Read(buf[:])
		require.Equal(t, int64(DefaultMaxOutputTokensGlobalCap), gjson.GetBytes(buf[:n], "max_output_tokens").Int())
	})

	t.Run("DeepSeek chat outbound preserves 393217 and 1000000 so official upstream rejects 400", func(t *testing.T) {
		acc := &Account{ID: 34747, Platform: PlatformDeepseek, Type: AccountTypeAPIKey}
		for _, mt := range []int64{393_216, 393_217, 1_000_000} {
			body := []byte(fmt.Sprintf(`{"model":"deepseek-v4.1-flash-1214","max_tokens":%d,"messages":[{"role":"user","content":"hi"}]}`, mt))
			out := applyOutboundMaxOutputTokensCap(context.Background(), nil, settingSvc, billingSvc, acc, body, incompleteProtocolOpenAIChat, "deepseek-v4.1-flash-1214")
			require.Equal(t, string(body), string(out), "max_tokens=%d must pass through untouched for official validation", mt)
		}

		absurd := []byte(`{"model":"deepseek-v4.1-flash-1214","max_tokens":99999999,"messages":[{"role":"user","content":"hi"}]}`)
		outAbsurd := applyOutboundMaxOutputTokensCap(context.Background(), nil, settingSvc, billingSvc, acc, absurd, incompleteProtocolOpenAIChat, "deepseek-v4.1-flash-1214")
		require.Equal(t, int64(DefaultMaxOutputTokensGlobalCap), gjson.GetBytes(outAbsurd, "max_tokens").Int())
	})

	t.Run("BalancePreauthorization clamps absurd initial output window consistently", func(t *testing.T) {
		billingSvcWithPricing := NewBillingService(&config.Config{}, ps)
		cacheSvc := &BillingCacheService{settingService: settingSvc}
		preauthSvc := NewBalancePreauthorizationService(&config.Config{}, billingSvcWithPricing, cacheSvc, nil)

		// Compare hold with absurd 99,999,999 vs model cap 64,000 for claude-haiku-4-5.
		ps.pricingData["claude-haiku-4-5"] = &LiteLLMModelPricing{
			MaxOutputTokens:       64000,
			InputCostPerToken:     0.000001,
			OutputCostPerToken:    0.000005,
			SupportsPromptCaching: false,
		}
		baseReq := BalancePreauthorizationRequest{
			EstimatedInputTokens: 1000,
			CostInput: CostInput{
				Model: "claude-haiku-4-5",
			},
		}
		absurdReq := baseReq
		absurdReq.InitialOutputWindowTokens = 99_999_999
		cappedReq := baseReq
		cappedReq.InitialOutputWindowTokens = 64_000

		absurdEst, err := preauthSvc.estimateTokenUpperBoundHold(context.Background(), absurdReq)
		require.NoError(t, err)
		cappedEst, err := preauthSvc.estimateTokenUpperBoundHold(context.Background(), cappedReq)
		require.NoError(t, err)
		require.InDelta(t, cappedEst.HoldAmount, absurdEst.HoldAmount, 1e-9)
	})
}

func TestResolveEffectiveMaxOutputTokensCap_DeepSeekAuthoritativeBeatsResellerAndStaleAccount(t *testing.T) {
	// Reproduce live production poisoning:
	// - models.dev lacks deepseek-v4.1-flash under [deepseek], so PricingService picks up [azure]'s 128000.
	// - Stale account snapshots carry 65536 / 32768 / 1048576 from reseller syncs.
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"deepseek-v4.1-flash": {MaxOutputTokens: 128_000, LiteLLMProvider: "azure"},
			"deepseek-v4-pro":     {MaxOutputTokens: 65_536, LiteLLMProvider: "openrouter"},
		},
	}
	billingSvc := &BillingService{pricingService: ps}
	settingSvc := &SettingService{}
	staleAcc := &Account{
		ID:       34747,
		Platform: PlatformDeepseek,
		Extra: map[string]any{
			UpstreamModelMetadataExtraKey: map[string]any{
				"source": "models.dev",
				"models": map[string]any{
					"deepseek-v4.1-flash":             map[string]any{"max_output_tokens": 65_536},
					"deepseek-v4.1-flash-1017":        map[string]any{"max_output_tokens": 65_536},
					"deepseek-v4.1-flash-abliterated": map[string]any{"max_output_tokens": 1_048_576},
					"deepseek-flash":                  map[string]any{"max_output_tokens": 32_768},
				},
			},
		},
	}

	for _, model := range []string{
		"deepseek-v4.1-flash",
		"deepseek-v4.1-flash-1017",
		"deepseek-v4.1-flash-1214",
		"deepseek-v4.1-flash-abliterated",
		"deepseek-flash",
		"deepseek-v4-pro",
	} {
		capVal, src := resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, staleAcc, model)
		require.Equal(t, 393_216, capVal, "model=%s", model)
		require.Equal(t, "model", src, "model=%s", model)
	}

	// Valid 200K request must NOT be prematurely clamped down to Azure's 128K or account's 65K.
	validBody := []byte(`{"model":"deepseek-v4.1-flash","max_tokens":200000,"messages":[]}`)
	outValid, resValid := clampOutboundMaxOutputTokens(validBody, incompleteProtocolOpenAIChat, 393_216)
	require.False(t, resValid.Clamped)
	require.Equal(t, int64(200_000), gjson.GetBytes(outValid, "max_tokens").Int())

	// Oversized 500K request must clamp to authoritative 393,216 (not 1,048,576 or 128,000).
	overBody := []byte(`{"model":"deepseek-v4.1-flash","max_tokens":500000,"messages":[]}`)
	outOver, resOver := clampOutboundMaxOutputTokens(overBody, incompleteProtocolOpenAIChat, 393_216)
	require.True(t, resOver.Clamped)
	require.Equal(t, int64(393_216), gjson.GetBytes(outOver, "max_tokens").Int())

	// Non-DeepSeek mapped upstream model still takes precedence over DeepSeek originalModel.
	customAcc := &Account{
		ID:       99,
		Platform: PlatformOpenAI,
		Extra: map[string]any{
			UpstreamModelMetadataExtraKey: map[string]any{
				"models": map[string]any{
					"custom-upstream-model": map[string]any{"max_output_tokens": 16_384},
				},
			},
		},
	}
	capVal, src := resolveEffectiveMaxOutputTokensCap(context.Background(), settingSvc, billingSvc, customAcc, "custom-upstream-model", "deepseek-v4.1-flash")
	require.Equal(t, 16_384, capVal)
	require.Equal(t, "model", src)
}
