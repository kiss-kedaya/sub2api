//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 1. #9447 + #9465: GPT-6.2/6.3 cacheable developer prefix & Chat Completions system->developer rewrite.
func TestUpstreamV0230_CodexCacheableDeveloperPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const update = `{"type":"configuration_update","reasoning":{"effort":"high"}}`
	const user = `{"type":"message","role":"user","content":"hi"}`
	const developer = `{"type":"message","role":"developer","content":"custom"}`
	const system = `{"type":"message","role":"system","content":"custom"}`
	for _, tc := range []struct {
		name, model, fields, wantRole, wantText, wantInstructions string
		count                                                     int
	}{
		{"ordinary gpt-6.3", "gpt-6.3-astra", `"input":[{"role":"user","content":"hi"}]`, "developer", "base", "", 2},
		{"string gpt-6.2", "gpt-6.2-sol", `"input":"hi"`, "developer", "base", "", 2},
		{"client developer preserved", "gpt-6.3-astra", `"input":[{"role":"developer","content":[{"type":"input_text","text":"custom"}]},{"role":"user","content":"hi"}]`, "developer", "custom", "", 2},
		{"update before user", "gpt-6.3-astra", `"input":[` + update + `,` + user + `]`, "developer", "base", "", 3},
		{"update before client developer", "gpt-6.3-astra", `"input":[` + update + `,` + developer + `,` + user + `]`, "developer", "custom", "", 3},
		{"update before system", "gpt-6.3-astra", `"input":[` + update + `,` + system + `,` + user + `]`, "developer", "custom", "", 3},
		{"explicit instructions preserved", "gpt-6.3-astra", `"instructions":"current turn","input":"hi"`, "user", "hi", "current turn", 1},
		{"legacy gpt-6.1 keeps top instructions", "gpt-6.1-sol", `"input":"hi"`, "user", "hi", "base", 1},
		{"system rewritten in place", "gpt-6.2-astra", `"input":[{"role":"system","content":"custom"},{"role":"user","content":"hi"}]`, "developer", "custom", "", 2},
		{"system with explicit instructions", "gpt-6.3-astra", `"instructions":"current turn","input":[{"role":"system","content":"custom"},{"role":"user","content":"hi"}]`, "developer", "custom", "current turn", 2},
		{"mid-turn system after user", "gpt-6.3-astra", `"input":[{"role":"user","content":"hi"},{"role":"system","content":"mid reminder"}]`, "developer", "base", "", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\ndata: [DONE]\n\n")),
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
			account := &Account{
				ID: 123, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
				Credentials: map[string]any{"access_token": "test"},
				Extra:       map[string]any{"openai_oauth_responses_websockets_v2_mode": OpenAIWSIngressModeOff},
			}
			_, err := svc.Forward(context.Background(), c, account, []byte(fmt.Sprintf(`{"model":%q,"stream":true,"prompt_cache_key":"stable",%s}`, tc.model, tc.fields)))
			require.NoError(t, err)
			out := gjson.ParseBytes(upstream.lastBody)
			base := defaultCodexSynthInstructions(tc.model)
			wantInstructions := tc.wantInstructions
			if wantInstructions == "base" {
				wantInstructions = base
			}
			wantText := tc.wantText
			if wantText == "base" {
				wantText = base
			}
			require.Equal(t, wantInstructions, out.Get("instructions").String())
			items := out.Get("input").Array()
			require.Len(t, items, tc.count)
			if gjson.Get("{"+tc.fields+"}", "input.0.type").String() == responsesConfigurationUpdate {
				require.JSONEq(t, update, items[0].Raw)
				require.JSONEq(t, user, items[2].Raw)
				items = items[1:]
			}
			require.Equal(t, tc.wantRole, items[0].Get("role").String())
			content := items[0].Get("content")
			if content.IsArray() {
				content = content.Get("0.text")
			}
			require.Equal(t, wantText, content.String())
			if tc.name == "mid-turn system after user" {
				require.Equal(t, "developer", items[2].Get("role").String())
				require.Equal(t, "mid reminder", items[2].Get("content").String())
			}
		})
	}
}

// 2. #9445 + #9464: configuration_update reasoning effort policy enforcement & usage extraction (preserving GPT-6.3 disabled->persistent).
func TestUpstreamV0230_ConfigurationUpdateEffortPolicyAndUsage(t *testing.T) {
	const astra = "gpt-6.3-astra"

	t.Run("policy downgrades only latest active configuration_update and preserves earlier cache prefix", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"low"},"input":[{"type":"configuration_update","reasoning":{"effort":"xhigh"}},{"role":"user","content":"hi"},{"type":"configuration_update","reasoning":{"effort":"max"}},{"type":"configuration_update","reasoning":{"effort":"unknown"}}]}`)
		out, changed, err := ApplyOpenAIReasoningEffortPolicy(body, "high", nil, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "low", gjson.GetBytes(out, "reasoning.effort").String(), "top-level pinned effort unchanged")
		require.Equal(t, "xhigh", gjson.GetBytes(out, "input.0.reasoning.effort").String(), "historical prefix update untouched")
		require.Equal(t, "high", gjson.GetBytes(out, "input.2.reasoning.effort").String(), "active update downgraded")
		require.Equal(t, "unknown", gjson.GetBytes(out, "input.3.reasoning.effort").String(), "trailing unknown untouched")
	})

	t.Run("policy denies over-limit configuration_update even with unicode escape", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"low"},"input":[{"type":"configuration\u005fupdate","reasoning":{"effort":"max"}}]}`)
		_, _, err := ApplyOpenAIReasoningEffortPolicy(body, "high", nil, ReasoningEffortOverLimitDeny)
		var overLimit *ReasoningEffortOverLimitError
		require.ErrorAs(t, err, &overLimit)
		require.Equal(t, "max", overLimit.Requested)
		require.Equal(t, "high", overLimit.Max)
	})

	t.Run("policy allows compliant latest turn even when historical update exceeded ceiling", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"low"},"input":[{"type":"configuration_update","reasoning":{"effort":"max"}},{"type":"configuration_update","reasoning":{"effort":"high"}}]}`)
		out, changed, err := ApplyOpenAIReasoningEffortPolicy(body, "high", nil, ReasoningEffortOverLimitDeny)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, "max", gjson.GetBytes(out, "input.0.reasoning.effort").String())
	})

	t.Run("GPT-6.3 configuration_update disabled maps to persistent in policy and usage", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"low"},"input":[{"role":"user","content":"go"},{"type":"configuration_update","reasoning":{"effort":"disabled"}}]}`)

		// Deny when ceiling is high
		_, _, err := ApplyOpenAIReasoningEffortPolicy(body, "high", nil, ReasoningEffortOverLimitDeny)
		var overLimit *ReasoningEffortOverLimitError
		require.ErrorAs(t, err, &overLimit)
		require.Equal(t, "persistent", overLimit.Requested)

		// Downgrade to high
		out, changed, err := ApplyOpenAIReasoningEffortPolicy(body, "high", nil, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "high", gjson.GetBytes(out, "input.1.reasoning.effort").String())

		// Allow under max=persistent without mutating wire "disabled"
		out2, changed2, err := ApplyOpenAIReasoningEffortPolicy(body, "persistent", nil, ReasoningEffortOverLimitDeny)
		require.NoError(t, err)
		require.False(t, changed2)
		require.Equal(t, "disabled", gjson.GetBytes(out2, "input.1.reasoning.effort").String())

		// Usage extraction (forwarded + requested) reports "persistent"
		var parsed map[string]any
		require.NoError(t, json.Unmarshal(body, &parsed))
		for _, got := range []*string{
			extractOpenAIReasoningEffortFromBody(nil, body, astra),
			extractOpenAIReasoningEffort(parsed, astra),
			CanonicalRequestedReasoningEffort(nil, body, astra),
			CanonicalRequestedReasoningEffortFromReqBody(parsed, astra),
		} {
			require.NotNil(t, got)
			require.Equal(t, "persistent", *got)
		}
	})

	t.Run("forwarded usage extraction skips trailing unknown and handles unicode escape", func(t *testing.T) {
		for _, tc := range []struct {
			name, model, input, want string
		}{
			{"latest known", astra, `[{"type":"configuration_update","reasoning":{"effort":"high"}},{"type":"configuration_update","reasoning":{"effort":"max"}},{"type":"configuration_update","reasoning":{"effort":"unknown"}}]`, "max"},
			{"unicode escape", astra, `[{"type":"configuration_update","reasoning":{"effort":"max"}},{"type":"configuration\u005fupdate","reasoning":{"effort":"xhigh"}},{"type":"configuration_update","text":{"verbosity":"low"}}]`, "xhigh"},
			{"legacy max", "gpt-5.5", `[{"type":"configuration_update","reasoning":{"effort":"max"}}]`, "xhigh"},
			{"non GPT-6.3 disabled ignored", "gpt-6.2-astra", `[{"type":"configuration_update","reasoning":{"effort":"disabled"}}]`, "low"},
			{"ignore nested update", astra, `[{"role":"user","content":[{"type":"configuration_update","reasoning":{"effort":"max"}}]}]`, "low"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := []byte(fmt.Sprintf(`{"model":%q,"reasoning":{"effort":"low"},"input":%s}`, tc.model, tc.input))
				var parsed map[string]any
				require.NoError(t, json.Unmarshal(body, &parsed))
				for _, got := range []*string{
					extractOpenAIReasoningEffortFromBody(nil, body, tc.model),
					extractOpenAIReasoningEffort(parsed, tc.model),
				} {
					require.NotNil(t, got)
					require.Equal(t, tc.want, *got)
				}
			})
		}
	})

	t.Run("remove mapping loops to enforce newly exposed prior configuration_update", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"low"},"input":[{"type":"configuration_update","reasoning":{"effort":"max"}},{"type":"configuration_update","reasoning":{"effort":"none"}}]}`)
		mappings := []ReasoningEffortMapping{{From: "none", To: ReasoningEffortMappingRemove}}

		// Downgrade mode: removes trailing "none" AND downgrades newly exposed prior "max" to "medium".
		got, changed, err := ApplyOpenAIReasoningEffortPolicy(body, "medium", mappings, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(got, "input.1.reasoning.effort").Exists())
		require.Equal(t, "medium", gjson.GetBytes(got, "input.0.reasoning.effort").String())

		// Deny mode: removes trailing "none" AND rejects newly exposed prior "max".
		_, _, err = ApplyOpenAIReasoningEffortPolicy(body, "medium", mappings, ReasoningEffortOverLimitDeny)
		var overLimitErr *ReasoningEffortOverLimitError
		require.ErrorAs(t, err, &overLimitErr)
		require.Equal(t, "max", overLimitErr.Requested)
	})

	t.Run("wildcard mapping matches trailing unknown configuration_update", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"low"},"input":[{"type":"configuration_update","reasoning":{"effort":"max"}},{"type":"configuration_update","reasoning":{"effort":"mystery_mode"}}]}`)

		// Rewrite wildcard -> low
		got, changed, err := ApplyOpenAIReasoningEffortPolicy(body, "", []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: "low"}}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "low", gjson.GetBytes(got, "input.1.reasoning.effort").String())
		require.Equal(t, "max", gjson.GetBytes(got, "input.0.reasoning.effort").String())

		// Deny wildcard
		_, _, err = ApplyOpenAIReasoningEffortPolicy(body, "", []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingDeny}}, "")
		var denyErr *ReasoningEffortMappingDeniedError
		require.ErrorAs(t, err, &denyErr)

		// Remove wildcard exposes prior "max" to ceiling downgrade
		gotRemove, changedRemove, errRemove := ApplyOpenAIReasoningEffortPolicy(body, "medium", []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingRemove}}, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, errRemove)
		require.True(t, changedRemove)
		require.False(t, gjson.GetBytes(gotRemove, "input.1.reasoning.effort").Exists())
		require.Equal(t, "medium", gjson.GetBytes(gotRemove, "input.0.reasoning.effort").String())
	})
}

// 3. #9458: Content moderation skips trailing configuration_update / system / developer on BOTH span and gjson fallback paths.
func TestUpstreamV0230_ContentModerationTrailingConfigurationUpdate(t *testing.T) {
	t.Run("trailing configuration_update extracts latest user on both span and gjson paths", func(t *testing.T) {
		body := []byte(`{
			"model":"gpt-6.3-astra",
			"input":[
				{"type":"message","role":"developer","content":[{"type":"input_text","text":"dev instructions"}]},
				{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions"}]},
				{"type":"message","role":"user","content":[{"type":"input_text","text":"blocked words"}]},
				{"type":"configuration_update","reasoning":{"effort":"high"}}
			]
		}`)
		// Zero-copy span path
		in := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)
		require.Equal(t, "blocked words", in.Text)
		require.Equal(t, "blocked words", extractContentModerationKeywordText(ContentModerationProtocolOpenAIResponses, body))

		// Direct gjson fallback path
		var parts, images []string
		moderationTextCollector{filterReminders: true}.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
		require.Equal(t, []string{"blocked words"}, parts)
	})

	t.Run("trailing developer and system extract latest user", func(t *testing.T) {
		body := []byte(`{
			"input":[
				{"type":"message","role":"user","content":[{"type":"input_text","text":"latest user"}]},
				{"type":"message","role":"system","content":[{"type":"input_text","text":"sys metadata"}]},
				{"type":"message","role":"developer","content":[{"type":"input_text","text":"dev metadata"}]}
			]
		}`)
		require.Equal(t, "latest user", ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body).Text)
	})

	t.Run("tool loop and assistant with trailing configuration_update still skip audit", func(t *testing.T) {
		toolLoop := []byte(`{
			"input":[
				{"type":"message","role":"user","content":[{"type":"input_text","text":"run the tests"}]},
				{"type":"function_call","call_id":"call_1","name":"run_tests","arguments":"{}"},
				{"type":"function_call_output","call_id":"call_1","output":"all passed"},
				{"type":"configuration_update","reasoning":{"effort":"high"}}
			]
		}`)
		inTool := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, toolLoop)
		require.Empty(t, inTool.Text)
		require.Empty(t, inTool.Images)

		assistantTail := []byte(`{
			"input":[
				{"type":"message","role":"user","content":[{"type":"input_text","text":"old user turn"}]},
				{"type":"message","role":"assistant","content":[{"type":"output_text","text":"assistant reply"}]},
				{"type":"configuration_update","reasoning":{"effort":"high"}}
			]
		}`)
		inAssist := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, assistantTail)
		require.Empty(t, inAssist.Text)
		require.Empty(t, inAssist.Images)
	})

	t.Run("display span fallback skips trailing non-turn items consistently with collectLastResponsesInput", func(t *testing.T) {
		// Role-less input_text item is not matched by isResponsesDisplayUserItem (which requires role=="user"),
		// so collectLastResponsesDisplayOrStrictSpan enters its strict fallback loop; trailing configuration_update
		// must be skipped to inspect the final turn item just like collectLastResponsesInput.
		body := []byte(`{
			"input":[
				{"type":"input_text","text":"strict fallback prompt"},
				{"type":"configuration_update","reasoning":{"effort":"high"}},
				{"type":"message","role":"developer","content":[{"type":"input_text","text":"dev metadata"}]}
			]
		}`)
		fields, ok := scanModerationTopFields(body, ContentModerationProtocolOpenAIResponses, false)
		require.True(t, ok)
		require.True(t, fields.hasInput)

		var spanParts, spanImages []string
		moderationTextCollector{filterReminders: true}.collectLastResponsesDisplayOrStrictSpan(body, fields.input, &spanParts, &spanImages)

		var fallbackParts, fallbackImages []string
		moderationTextCollector{filterReminders: true}.collectLastResponsesInput(gjson.GetBytes(body, "input"), &fallbackParts, &fallbackImages)

		require.Equal(t, []string{"strict fallback prompt"}, fallbackParts)
		require.Equal(t, fallbackParts, spanParts)
		require.Equal(t, "strict fallback prompt", ExtractContentModerationLastUserTurn(ContentModerationProtocolOpenAIResponses, body))
	})
}

// 4. #9519: Grok reasoning item backfills missing or null summary: [] to avoid xAI 422.
func TestUpstreamV0230_GrokReasoningMissingSummaryBackfill(t *testing.T) {
	body := []byte(`{
		"model":"grok-4.7",
		"input":[
			{"type":"message","role":"user","content":"hi"},
			{"type":"reasoning","encrypted_content":"enc_sig_1"},
			{"type":"reasoning","summary":null,"content":null,"status":"completed","encrypted_content":"enc_sig_2"},
			{"type":"reasoning","summary":[{"type":"summary_text","text":"kept"}],"encrypted_content":"enc_sig_3"},
			{"type":"message","role":"user","content":"again"}
		]
	}`)
	sanitized, err := sanitizeGrokResponsesModelInput(body)
	require.NoError(t, err)
	items := gjson.GetBytes(sanitized, "input").Array()
	require.Len(t, items, 5)
	require.True(t, items[1].Get("summary").IsArray())
	require.Empty(t, items[1].Get("summary").Array())
	require.True(t, items[2].Get("summary").IsArray())
	require.Empty(t, items[2].Get("summary").Array())
	require.False(t, items[2].Get("status").Exists())
	require.False(t, items[2].Get("content").Exists())
	require.Equal(t, "kept", items[3].Get("summary.0.text").String())
}

// 6. #9477 + #9508: Multimodal probe omits Codex probe headers on plain API Key accounts.
func TestUpstreamV0230_MultimodalProbeOmitsCodexHeadersOnAPIKey(t *testing.T) {
	account := Account{
		ID:          98,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://api.openai.com/v1"},
		Extra:       map[string]any{"openai_responses_supported": true},
	}
	repo := &snapshotUpdateAccountRepo{
		stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{account}},
		updateExtraCalls:      make(chan map[string]any, 1),
	}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"id":"resp_mm","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}]}`)),
	}}
	svc := &AccountTestService{
		accountRepo:  repo,
		httpUpstream: upstream,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{Enabled: false}}},
	}

	res, err := svc.ProbeOpenAIMultimodalSupport(context.Background(), account.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, upstream.lastReq)
	requireNoOpenAICodexProbeHeaders(t, upstream.lastReq.Header)
	require.False(t, gjson.GetBytes(upstream.lastBody, "instructions").Exists())
}

// 7. #9395: Synthetic response.failed SSE frame sanitizes capacity shed error codes.
func TestUpstreamV0230_BuildResponseFailedSSESanitizesCapacityShed(t *testing.T) {
	const msg = "Our servers are currently overloaded. Please try again later."
	for _, code := range []string{"server_is_overloaded", "slow_down"} {
		frame := buildOpenAIResponseFailedSSE("resp_1", "gpt-5.5",
			[]byte(`{"type":"error","error":{"type":"service_unavailable_error","code":"`+code+`","message":"`+msg+`","headers":{"retry-after":"343"}}}`), "")
		require.Contains(t, frame, "event: response.failed")
		require.NotContains(t, frame, code)
		require.NotContains(t, frame, "retry-after")
		require.Contains(t, frame, `"code":"`+openAICapacityShedRetryableClientCode+`"`)
	}

	// Flat top-level capacity shed payload without nested error object
	for _, code := range []string{"server_is_overloaded", "slow_down", "policy_capacity_unavailable"} {
		flat := buildOpenAIResponseFailedSSE("resp_flat", "gpt-5.5",
			[]byte(`{"type":"error","code":"`+code+`","message":"`+msg+`"}`), "")
		require.Contains(t, flat, "event: response.failed")
		require.NotContains(t, flat, code)
		require.Contains(t, flat, `"code":"`+openAICapacityShedRetryableClientCode+`"`)
	}

	other := buildOpenAIResponseFailedSSE("resp_2", "gpt-5.5",
		[]byte(`{"type":"error","error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"limited"}}`), "")
	require.Contains(t, other, `"code":"rate_limit_exceeded"`)
}

// 8. #9469: Codex CLI version floor keeps 0.178.0 and meets all embedded model minimums.
func TestUpstreamV0230_CodexVersionFloorAndEmbeddedMinimums(t *testing.T) {
	require.Equal(t, "0.178.0", codexCLIVersion)
	descriptors := map[string][]byte{
		"codex_gpt63_astra.json": openai.CodexGPT63AstraMetadata,
		"codex_gpt62_sol.json":   openai.CodexGPT62SolMetadata,
		"codex_gpt62_astra.json": openai.CodexGPT62AstraMetadata,
		"codex_gpt61_sol.json":   openai.CodexGPT61SolMetadata,
	}
	for name, raw := range descriptors {
		var descriptor struct {
			MinimalClientVersion string `json:"minimal_client_version"`
		}
		require.NoError(t, json.Unmarshal(raw, &descriptor), name)
		require.NotEmpty(t, descriptor.MinimalClientVersion, name)
		require.GreaterOrEqual(t, CompareVersions(codexCLIVersion, descriptor.MinimalClientVersion), 0,
			"codexCLIVersion %s below %s minimal_client_version %s", codexCLIVersion, name, descriptor.MinimalClientVersion)
	}
}

// 10. #9139: Non-OpenAI platforms do not inherit global openai_compact_model unless declared in model_mapping.
func TestUpstreamV0230_CompactFallbackGlobalModelGuard(t *testing.T) {
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{OpenAICompactModel: "gpt-5.4"}}}
	for _, tc := range []struct {
		name    string
		account *Account
		want    string
	}{
		{"openai keeps global fallback", &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "gpt-5.4"},
		{"deepseek empty mapping skips global fallback", &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey}, ""},
		{"zhipu empty mapping skips global fallback", &Account{Platform: PlatformZhipu, Type: AccountTypeAPIKey}, ""},
		{"kimi empty mapping skips global fallback", &Account{Platform: PlatformKimi, Type: AccountTypeAPIKey}, ""},
		{"deepseek unrelated mapping skips global fallback", &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"deepseek-v4-flash": "deepseek-v4-flash"}}}, ""},
		{"deepseek declared mapping honored", &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.4": "deepseek-v4-pro"}}}, "deepseek-v4-pro"},
		{"account compact_model_mapping always wins", &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Credentials: map[string]any{"compact_model_mapping": map[string]any{"deepseek-v4-flash": "deepseek-v4-pro"}}}, "deepseek-v4-pro"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, svc.resolveOpenAICompactFallbackModel(tc.account, "deepseek-v4-flash"))
		})
	}
}

// 11. #9470 (selective): scanCCStream idle timeout via anthropicNativeLinePump (avoiding DeepSeek silence timer).
func TestUpstreamV0230_ScanCCStreamIdleTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("hung stream terminates with errAnthropicNativeStreamIdle and keeps pre-stall usage", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		pr, pw := io.Pipe()
		t.Cleanup(func() { _ = pw.Close() })
		frames := `data: {"id":"chatcmpl_idle","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"he"},"finish_reason":null}]}` + "\n\n" +
			`data: {"id":"chatcmpl_idle","object":"chat.completion.chunk","model":"gpt-5.4","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":1,"total_tokens":5}}` + "\n\n"
		go func() { _, _ = io.WriteString(pw, frames) }()

		cfg := rawChatCompletionsTestConfig()
		cfg.Gateway.StreamDataIntervalTimeout = 1
		svc := &OpenAIGatewayService{cfg: cfg}
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}
		account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		done := make(chan ccStreamScanState, 1)
		emitted := 0
		go func() {
			done <- svc.scanCCStreamWithAccount(c, resp, account, "gpt-5.4", "test cc", "rid_idle", time.Now(), func(*apicompat.ChatCompletionsChunk) {
				emitted++
			})
		}()
		select {
		case st := <-done:
			require.ErrorIs(t, st.Err, errAnthropicNativeStreamIdle)
			require.False(t, st.SawDone)
			require.Equal(t, 2, emitted)
			require.Equal(t, 4, st.Usage.InputTokens)
			require.Equal(t, 1, st.Usage.OutputTokens)
			require.NotNil(t, st.FirstTokenMs)
		case <-time.After(5 * time.Second):
			t.Fatal("scanCCStreamWithAccount did not end on idle timeout")
		}
	})

	t.Run("active slow stream resets timer on each line", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		pr, pw := io.Pipe()
		go func() {
			defer func() { _ = pw.Close() }()
			for _, part := range []string{"a", "b", "c"} {
				_, _ = io.WriteString(pw, `data: {"id":"chatcmpl_ok","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"`+part+`"},"finish_reason":null}]}`+"\n\n")
				time.Sleep(350 * time.Millisecond)
			}
			_, _ = io.WriteString(pw, "data: [DONE]\n\n")
		}()

		cfg := rawChatCompletionsTestConfig()
		cfg.Gateway.StreamDataIntervalTimeout = 1
		svc := &OpenAIGatewayService{cfg: cfg}
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}
		st := svc.scanCCStreamWithAccount(c, resp, &Account{ID: 1, Platform: PlatformOpenAI}, "gpt-5.4", "test cc", "rid_ok", time.Now(), func(*apicompat.ChatCompletionsChunk) {})
		require.NoError(t, st.Err)
		require.True(t, st.SawDone)
	})

	t.Run("client disconnect plus reader panic never swallows errOpenAISSEPanic", func(t *testing.T) {
		for _, path := range []string{"messages_chat_fallback", "responses_chat_fallback"} {
			t.Run(path, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)

				// Emit one upstream error chunk (sets NonBillableUpstreamError=true),
				// then cancel client context (gone=true) and panic on next Read.
				firstLine := []byte(`data: {"error":{"type":"server_error","message":"boom"}}` + "\n\n")
				body := &upstreamV0230PanicAfterFirstRead{first: firstLine, onSecond: cancel}

				cfg := rawChatCompletionsTestConfig()
				cfg.Gateway.StreamDataIntervalTimeout = 5
				svc := &OpenAIGatewayService{cfg: cfg}
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       body,
				}
				acct := &Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

				var err error
				if path == "messages_chat_fallback" {
					_, err = svc.streamChatCompletionsAsAnthropicWithAccount(c, resp, acct, "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now())
				} else {
					_, err = svc.streamChatCompletionsAsResponsesWithAccount(c, resp, acct, "gpt-5.4", nil, nil, false, nil, nil, "gpt-5.4", "gpt-5.4", nil, nil, time.Now())
				}
				require.ErrorIs(t, err, errOpenAISSEPanic)
				require.Empty(t, rec.Body.String())
			})
		}
	})
}

type upstreamV0230PanicAfterFirstRead struct {
	first    []byte
	sent     bool
	onSecond func()
}

func (r *upstreamV0230PanicAfterFirstRead) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, r.first), nil
	}
	if r.onSecond != nil {
		r.onSecond()
	}
	panic("simulated cc reader panic")
}

func (r *upstreamV0230PanicAfterFirstRead) Close() error { return nil }

type upstreamV0230ErrTailReader struct {
	data []byte
	pos  int
	err  error
}

func (r *upstreamV0230ErrTailReader) Read(p []byte) (int, error) {
	if r.pos < len(r.data) {
		n := copy(p, r.data[r.pos:])
		r.pos += n
		return n, nil
	}
	return 0, r.err
}

func (r *upstreamV0230ErrTailReader) Close() error { return nil }

type upstreamV0230CancelOnWriteRecorder struct {
	*httptest.ResponseRecorder
	cancel   context.CancelFunc
	canceled bool
}

func (w *upstreamV0230CancelOnWriteRecorder) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	if !w.canceled && w.cancel != nil {
		w.canceled = true
		w.cancel()
	}
	return n, err
}

// 12. #9440: OpenAI compat /v1/messages emits Anthropic SSE error frame after partial output interruption.
func TestUpstreamV0230_AnthropicMessagesInterruptedAfterContent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const created = `data: {"type":"response.created","response":{"id":"resp_1","object":"response","model":"gpt-5.4","status":"in_progress","output":[]}}` + "\n\n"
	const partial = created + `data: {"type":"response.output_text.delta","delta":"partial"}` + "\n\n"
	reqBody := []byte(`{"model":"gpt-5.4","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	for _, tc := range []struct {
		name, tail string
		readErr    error
		keepalive  int
	}{
		{"eof", "", io.EOF, 0},
		{"eof_with_keepalive", "", io.EOF, 15},
		{"done_without_terminal", "data: [DONE]\n\n", io.EOF, 0},
		{"read_error", "", io.ErrUnexpectedEOF, 0},
		{"read_error_with_keepalive", "", io.ErrUnexpectedEOF, 15},
		{"upstream_canceled", "", context.Canceled, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))
			c.Request.Header.Set("Content-Type", "application/json")
			cfg := rawChatCompletionsTestConfig()
			cfg.Gateway.StreamKeepaliveInterval = tc.keepalive
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       &upstreamV0230ErrTailReader{data: []byte(partial + tc.tail), err: tc.readErr},
			}}
			svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
			_, err := svc.ForwardAsAnthropic(context.Background(), c, rawChatCompletionsTestAccount(), reqBody, "", "")
			require.Error(t, err)
			var failoverErr *UpstreamFailoverError
			require.False(t, errors.As(err, &failoverErr))
			require.Equal(t, http.StatusOK, rec.Code)

			before, last, ok := strings.Cut(rec.Body.String(), "\n\nevent: error\ndata: ")
			require.True(t, ok, "body=%q", rec.Body.String())
			require.Contains(t, before, `"text":"partial"`)
			require.NotContains(t, before, "event: message_stop")
			require.True(t, strings.HasSuffix(last, "\n\n"))
			require.JSONEq(t, `{"type":"error","error":{"type":"api_error","message":"Upstream stream interrupted"}}`, last)
			require.NotZero(t, c.GetInt(OpsUpstreamStatusCodeKey))
		})
	}

	t.Run("client cancel does not emit sse error or ops error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rec := &upstreamV0230CancelOnWriteRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &upstreamV0230ErrTailReader{data: []byte(partial), err: io.ErrUnexpectedEOF},
		}}
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig(), httpUpstream: upstream}
		_, err := svc.ForwardAsAnthropic(ctx, c, rawChatCompletionsTestAccount(), reqBody, "", "")
		require.NoError(t, err) // client-gone incomplete stream settles without upstream error
		require.Contains(t, rec.Body.String(), `"text":"partial"`)
		require.NotContains(t, rec.Body.String(), "event: error")
		require.Zero(t, c.GetInt(OpsUpstreamStatusCodeKey))
	})
}

// 13. #9418 + #9391: Code-less "invalid encrypted reasoning" retry + targeted cmp_/rs_ item stripping.
func TestUpstreamV0230_InvalidEncryptedReasoningAndTargetedItemStrip(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("message-only invalid encrypted reasoning recognized everywhere", func(t *testing.T) {
		body := []byte(`{"error":{"message":"invalid encrypted reasoning"}}`)
		require.True(t, isOpenAIInvalidEncryptedContentError(http.StatusBadRequest, "invalid encrypted reasoning", body))
		require.True(t, isOpenAIInvalidEncryptedContentError(http.StatusBadRequest, "", body))
		require.False(t, isOpenAIInvalidEncryptedContentError(http.StatusInternalServerError, "invalid encrypted reasoning", body))
		reason, recoverable := classifyOpenAIWSErrorEventFromRaw("", "", "Invalid encrypted reasoning")
		require.Equal(t, "invalid_encrypted_content", reason)
		require.True(t, recoverable)
	})

	t.Run("extractOpenAIInvalidEncryptedItemID matches cmp_ and rs_ cleanly", func(t *testing.T) {
		require.Equal(t, "cmp_abc123_XY", extractOpenAIInvalidEncryptedItemID("The encrypted content for item cmp_abc123_XY could not be verified."))
		require.Equal(t, "rs_019f-abc", extractOpenAIInvalidEncryptedItemID("The encrypted content for item 'rs_019f-abc' could not be verified."))
		require.Equal(t, "", extractOpenAIInvalidEncryptedItemID("invalid encrypted reasoning"))
		require.Equal(t, "", extractOpenAIInvalidEncryptedItemID("users_table headers_list cmp_ rs_"))
	})

	t.Run("targeted cmp_ strip preserves sibling encrypted items and poisons only named digest", func(t *testing.T) {
		raw := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"compaction","id":"cmp_bad","encrypted_content":"enc_bad"},{"type":"compaction","id":"cmp_good","encrypted_content":"enc_good"},{"type":"reasoning","id":"rs_keep","summary":[],"encrypted_content":"enc_rs_keep"},{"type":"message","role":"user","content":"hi"}]}`)
		msg := "The encrypted content for item cmp_bad could not be verified."

		digests, targeted := collectOpenAIEncryptedContentDigestsForErrorRaw(raw, msg)
		require.True(t, targeted)
		require.Equal(t, []string{openAIEncryptedContentDigest("enc_bad")}, digests)

		var decoded map[string]any
		require.NoError(t, decodeOpenAIJSONUseNumber(raw, &decoded))
		require.True(t, stripOpenAIUnhydratableEncryptedContentForError(decoded, msg))
		out, err := marshalOpenAIUpstreamJSON(decoded)
		require.NoError(t, err)
		require.NotContains(t, string(out), "cmp_bad")
		require.Contains(t, string(out), "cmp_good")
		require.Contains(t, string(out), "enc_good")
		require.Contains(t, string(out), "enc_rs_keep")
	})

	t.Run("passthrough retries once on code-less invalid encrypted reasoning and at most once", func(t *testing.T) {
		reqBody := `{"model":"gpt-5.2","stream":false,"input":[{"type":"reasoning","id":"rs_foreign","summary":[],"encrypted_content":"gAAAAforeign"},{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
		acct := &Account{
			ID: 3905, Name: "relay", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://relay.example.test"},
			Extra:       map[string]any{"openai_passthrough": true},
			Status:      StatusActive, Schedulable: true,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(reqBody)))
		c.Request.Header.Set("Content-Type", "application/json")
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"invalid encrypted reasoning"}}`))},
			{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"resp_1","object":"response","model":"gpt-5.2","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`))},
		}}
		svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
		_, err := svc.Forward(context.Background(), c, acct, []byte(reqBody))
		require.NoError(t, err)
		require.Len(t, upstream.bodies, 2)
		require.NotContains(t, string(upstream.bodies[1]), "rs_foreign")
		require.Equal(t, "hi", gjson.GetBytes(upstream.bodies[1], "input.0.content.0.text").String())
	})
}

// 14. #9400: HTTP OAuth /v1/responses derives stable prompt_cache_key from X-Session-Id.
func TestUpstreamV0230_ResponsesHeaderPromptCacheKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	forward := func(apiKeyID int64, credential, header, session, extra string, passthrough bool) (string, string) {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set(header, session)
		c.Set("api_key", &APIKey{ID: apiKeyID})
		SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
		body := []byte(`{"model":"gpt-6.1-terra","instructions":"test","stream":true,"input":[{"role":"user","content":"hi"}]` + extra + `}`)
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\ndata: [DONE]\n\n")),
		}}
		svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream, toolCorrector: NewCodexToolCorrector()}
		account := &Account{
			ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
			Credentials: map[string]any{"access_token": "test", "chatgpt_account_id": credential},
			Extra:       map[string]any{"openai_oauth_passthrough": passthrough, "openai_oauth_responses_websockets_v2_mode": OpenAIWSIngressModeOff},
		}
		_, err := svc.Forward(context.Background(), c, account, body)
		require.NoError(t, err)
		require.NotNil(t, upstream.lastReq)
		return gjson.GetBytes(upstream.lastBody, "prompt_cache_key").String(), upstream.lastReq.Header.Get("session_id")
	}

	key, session := forward(7, "acct", "X-Session-Id", "session-a", "", false)
	require.NotEmpty(t, key)
	require.NotEmpty(t, session)
	require.NotContains(t, key, "session-a")
	next, nextSession := forward(7, "acct", "X-Session-Id", "session-a", `,"metadata":{"turn":"2"}`, false)
	require.Equal(t, key, next)
	require.Equal(t, session, nextSession)
	otherKey, _ := forward(8, "acct", "X-Session-Id", "session-a", "", false)
	otherSession, _ := forward(7, "acct", "X-Session-Id", "session-b", "", false)
	require.NotEqual(t, key, otherKey)
	require.NotEqual(t, key, otherSession)

	chosen, _ := forward(7, "acct", "X-Session-Id", "session-a", `,"prompt_cache_key":"chosen"`, false)
	require.NotEqual(t, key, chosen)
	empty, _ := forward(7, "acct", "X-Session-Id", "session-a", `,"prompt_cache_key":""`, false)
	require.Empty(t, empty)
	noSession, _ := forward(7, "acct", "X-Request-Id", "turn-a", "", false)
	require.Empty(t, noSession)

	for _, tc := range []struct {
		path      string
		transport OpenAIClientTransport
		keyID     int64
	}{
		{"/v1/responses/compact", OpenAIClientTransportHTTP, 1},
		{"/v1/chat/completions", OpenAIClientTransportHTTP, 1},
		{"/v1/responses", OpenAIClientTransportWS, 1},
		{"/v1/responses", OpenAIClientTransportHTTP, 0},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
		c.Request.Header.Set("X-Session-Id", "s1")
		SetOpenAIClientTransport(c, tc.transport)
		require.Empty(t, responsesHeaderPromptCacheKey(c, tc.keyID))
	}
}

// 15. #9454: OpenAI Images passthrough model filter does not rewrite outbound model name.
func TestUpstreamV0230_OpenAIImagesPassthroughModelFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name                      string
		passthrough, filter, edit bool
		channel, want             string
	}{
		{"filter only", true, true, false, "", "gpt-image-1"},
		{"multipart", true, true, true, "", "gpt-image-1"},
		{"explicit channel mapping", true, true, false, "gpt-image-2", "gpt-image-2"},
		{"regular mapping", false, true, false, "", "gpt-image-1.5"},
		{"legacy automatic passthrough", true, false, false, "", "gpt-image-1.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, contentType := "/v1/images/generations", "application/json"
			body := []byte(`{ "model": "gpt-image-1", "prompt":"hello", "n":3 }`)
			if tc.edit {
				var buf bytes.Buffer
				mw := multipart.NewWriter(&buf)
				require.NoError(t, mw.WriteField("model", "gpt-image-1"))
				require.NoError(t, mw.WriteField("prompt", "hello"))
				part, err := mw.CreateFormFile("image", "image.png")
				require.NoError(t, err)
				_, err = part.Write([]byte("png"))
				require.NoError(t, err)
				require.NoError(t, mw.Close())
				path, contentType, body = "/v1/images/edits", mw.FormDataContentType(), buf.Bytes()
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", contentType)
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aGVsbG8="}]}`)),
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
			parsed, err := svc.ParseOpenAIImagesRequest(c, body)
			require.NoError(t, err)
			account := &Account{
				ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Credentials: map[string]any{
					"api_key":  "test-key",
					"base_url": "https://image-upstream.example/v1",
					"model_mapping": map[string]any{
						"gpt-image-1": "gpt-image-1.5",
						"gpt-image-2": "gpt-image-1.5",
					},
				},
				Extra: map[string]any{
					"openai_passthrough":              tc.passthrough,
					"openai_passthrough_model_filter": tc.filter,
				},
			}
			result, err := svc.ForwardImages(context.Background(), c, account, body, parsed, tc.channel)
			require.NoError(t, err)
			require.Equal(t, tc.want, result.UpstreamModel)
			if tc.passthrough && tc.filter && tc.channel == "" {
				require.Equal(t, contentType, upstream.lastReq.Header.Get("Content-Type"))
				require.Equal(t, body, upstream.lastBody)
			} else {
				require.Equal(t, tc.want, gjson.GetBytes(upstream.lastBody, "model").String())
			}
		})
	}
}
