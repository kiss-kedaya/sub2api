//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSecAuditC1_UnicodeEscapedKeysAcrossAllProtocols(t *testing.T) {
	prompt := strings.Repeat("billing security audit prompt verification ", 40)

	t.Run("anthropic_messages_top_and_nested_escaped_keys", func(t *testing.T) {
		plain := []byte(`{"model":"claude-sonnet-4","max_tokens":8192,"system":"Follow all rules.","messages":[{"role":"user","content":[{"type":"text","text":"` + prompt + `"}]}],"tools":[{"name":"lookup_order","input_schema":{"type":"object","properties":{"order_id":{"type":"string"}}}}]}`)
		escaped := []byte(`{"\u006dodel":"claude-sonnet-4","max\u005ftokens":8192,"\u0073ystem":"Follow all rules.","\u006dessages":[{"\u0072ole":"user","\u0063ontent":[{"\u0074ype":"text","\u0074ext":"` + prompt + `"}]}],"\u0074ools":[{"\u006eame":"lookup_order","\u0069nput_schema":{"\u0074ype":"object","\u0070roperties":{"\u006frder_id":{"\u0074ype":"string"}}}}]}`)

		want := estimateRequestInputTokensForProtocol(plain, incompleteProtocolAnthropic)
		require.Greater(t, want, 200)
		require.Equal(t, want, estimateRequestInputTokensForProtocol(escaped, incompleteProtocolAnthropic))
		require.Equal(t, want, estimateRequestInputTokensForProtocol(escaped, incompleteProtocolAuto))
		require.Equal(t, 8192, extractRequestedMaxOutputTokensForProtocol(escaped, incompleteProtocolAnthropic))

		var claudeUsage ClaudeUsage
		_, _, _, filled := fillIncompleteAnthropicUsageWithCap(&claudeUsage, nil, escaped, 0, false, 0)
		require.Equal(t, want, filled)
		require.Equal(t, want, claudeUsage.InputTokens+claudeUsage.CacheReadInputTokens)
	})

	t.Run("anthropic_tool_use_and_binary_source_with_escaped_keys_and_values", func(t *testing.T) {
		plainTool := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"write_file","input":{"path":"orders.go","line":42,"content":"` + prompt + `"}}]}]}`)
		escapedTool := []byte(`{"model":"claude-sonnet-4","messages":[{"\u0072ole":"assistant","content":[{"\u0074ype":"\u0074ool_use","id":"tu_1","name":"write_file","\u0069nput":{"\u0070ath":"orders.go","\u006cine":42,"\u0063ontent":"` + prompt + `"}}]}]}`)
		require.Equal(t,
			estimateRequestInputTokensForProtocol(plainTool, incompleteProtocolAnthropic),
			estimateRequestInputTokensForProtocol(escapedTool, incompleteProtocolAnthropic),
		)

		blob := randomBase64(31, 120_000)
		escapedImage := []byte(`{"model":"claude-sonnet-4","messages":[{"\u0072ole":"user","content":[{"\u0074ype":"text","\u0074ext":"describe image"},{"\u0074ype":"image","source":{"\u0074ype":"\u0062ase64","\u006dedia_type":"image/png","\u0064ata":"` + blob + `"}}]}]}`)
		got := estimateRequestInputTokensForProtocol(escapedImage, incompleteProtocolAnthropic)
		require.Greater(t, got, 0)
		require.Less(t, got, 50, "escaped image source keys/values must still skip inline base64 data")
	})

	t.Run("openai_chat_completions_escaped_keys", func(t *testing.T) {
		plain := []byte(`{"model":"gpt-5.4","max_completion_tokens":4096,"messages":[{"role":"system","content":"Be concise."},{"role":"user","content":"` + prompt + `"}]}`)
		escaped := []byte(`{"\u006dodel":"gpt-5.4","max\u005fcompletion_tokens":4096,"\u006dessages":[{"\u0072ole":"system","\u0063ontent":"Be concise."},{"\u0072ole":"user","\u0063ontent":"` + prompt + `"}]}`)

		want := estimateRequestInputTokensForProtocol(plain, incompleteProtocolOpenAIChat)
		require.Greater(t, want, 200)
		require.Equal(t, want, estimateRequestInputTokensForProtocol(escaped, incompleteProtocolOpenAIChat))
		require.Equal(t, 4096, extractRequestedMaxOutputTokensForProtocol(escaped, incompleteProtocolOpenAIChat))
	})

	t.Run("openai_responses_escaped_keys", func(t *testing.T) {
		plain := []byte(`{"model":"gpt-5.4","max_output_tokens":6144,"instructions":"Verify billing.","input":[{"role":"user","type":"message","content":[{"type":"input_text","text":"` + prompt + `"}]}]}`)
		escaped := []byte(`{"\u006dodel":"gpt-5.4","max\u005foutput_tokens":6144,"\u0069nstructions":"Verify billing.","\u0069nput":[{"\u0072ole":"user","\u0074ype":"message","\u0063ontent":[{"\u0074ype":"input_text","\u0074ext":"` + prompt + `"}]}]}`)

		want, err := estimateIncompleteResponsesInput(plain)
		require.NoError(t, err)
		require.Greater(t, want, 200)

		got, err := estimateIncompleteResponsesInput(escaped)
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.Equal(t, 6144, extractRequestedMaxOutputTokensForProtocol(escaped, incompleteProtocolOpenAIResponses))
	})

	t.Run("gemini_escaped_keys_and_partial_escape_no_double_count", func(t *testing.T) {
		plain := []byte(`{"systemInstruction":{"parts":[{"text":"System rule."}]},"contents":[{"role":"user","parts":[{"text":"first part "},{"text":"` + prompt + `"}]}],"tools":[{"functionDeclarations":[{"name":"calc","description":"compute"}]}],"generationConfig":{"maxOutputTokens":8192}}`)
		escaped := []byte(`{"\u0073ystemInstruction":{"\u0070arts":[{"\u0074ext":"System rule."}]},"c\u006fntents":[{"\u0072ole":"user","\u0070arts":[{"text":"first part "},{"\u0074ext":"` + prompt + `"}]}],"\u0074ools":[{"\u0066unctionDeclarations":[{"\u006eame":"calc","\u0064escription":"compute"}]}],"\u0067enerationConfig":{"\u006daxOutputTokens":8192}}`)

		want := estimateRequestInputTokensForProtocol(plain, incompleteProtocolGemini)
		require.Greater(t, want, 200)
		require.Equal(t, want, estimateRequestInputTokensForProtocol(escaped, incompleteProtocolGemini))
		require.Equal(t, 8192, extractRequestedMaxOutputTokensForProtocol(escaped, incompleteProtocolGemini))
	})

	t.Run("deepseek_safety_400_escaped_keys_never_zero", func(t *testing.T) {
		noUsage400 := []byte(`{"error":{"message":"Content Exists Risk","type":"invalid_request_error"}}`)
		for _, tc := range []struct {
			name     string
			endpoint string
			plain    []byte
			escaped  []byte
		}{
			{
				name:     "chat_completions",
				endpoint: "/v1/chat/completions",
				plain:    []byte(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"` + prompt + `"}]}`),
				escaped:  []byte(`{"\u006dodel":"deepseek-v4.1-flash","\u006dessages":[{"\u0072ole":"user","\u0063ontent":"` + prompt + `"}]}`),
			},
			{
				name:     "anthropic_messages",
				endpoint: "/v1/messages",
				plain:    []byte(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":[{"type":"text","text":"` + prompt + `"}]}]}`),
				escaped:  []byte(`{"\u006dodel":"deepseek-v4.1-flash","\u006dessages":[{"\u0072ole":"user","\u0063ontent":[{"\u0074ype":"text","\u0074ext":"` + prompt + `"}]}]}`),
			},
			{
				name:     "responses",
				endpoint: "/v1/responses",
				plain:    []byte(`{"model":"deepseek-v4.1-flash","input":"` + prompt + `"}`),
				escaped:  []byte(`{"\u006dodel":"deepseek-v4.1-flash","\u0069nput":"` + prompt + `"}`),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				plainRes := buildDeepSeekSafety400BillingResult(nil, nil, newDeepSeekSafetyTestAccount(APIProtocolChatCompletions), tc.plain, noUsage400, deepSeekSafetyRequestMeta{
					UpstreamEndpoint: tc.endpoint,
				})
				escapedRes := buildDeepSeekSafety400BillingResult(nil, nil, newDeepSeekSafetyTestAccount(APIProtocolChatCompletions), tc.escaped, noUsage400, deepSeekSafetyRequestMeta{
					UpstreamEndpoint: tc.endpoint,
				})
				require.Greater(t, plainRes.Usage.InputTokens, 200)
				require.Equal(t, plainRes.Usage.InputTokens, escapedRes.Usage.InputTokens)
				require.Equal(t, "deepseek-v4.1-flash", escapedRes.Model)
			})
		}
	})

	t.Run("bounded_deep_nesting_and_malformed_escaped_payloads_safe", func(t *testing.T) {
		// Deeply nested sibling junk alongside escaped top-level keys must not
		// stack-overflow or zero out the real prompt.
		deepSibling := strings.Repeat("[", 2048) + "1" + strings.Repeat("]", 2048)
		withDeepSibling := []byte(`{"\u006dodel":"gpt-5.4","\u0069nput":"` + prompt + `","junk":` + deepSibling + `}`)
		plain := []byte(`{"model":"gpt-5.4","input":"` + prompt + `"}`)
		require.NotPanics(t, func() {
			got, err := estimateIncompleteResponsesInput(withDeepSibling)
			require.NoError(t, err)
			want, err := estimateIncompleteResponsesInput(plain)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})

		// Deeply nested object inside messages must remain stack-safe via fastMaxRecursionDepth.
		deepMsg := strings.Repeat(`{"a":`, 200) + `"` + prompt + `"` + strings.Repeat(`}`, 200)
		deepNested := []byte(`{"\u006dodel":"claude-sonnet-4","\u006dessages":[` + deepMsg + `]}`)
		require.NotPanics(t, func() {
			_ = estimateRequestInputTokensForProtocol(deepNested, incompleteProtocolAnthropic)
		})

		// Malformed JSON and whitespace-only escaped model must fail cleanly without partial leakage.
		require.Zero(t, estimateRequestInputTokensForProtocol([]byte(`{"\u006dodel":"gpt-5.4","\u0069nput":"`+prompt+`", invalid}`), incompleteProtocolAuto))
		require.Zero(t, estimateRequestInputTokensForProtocol([]byte(`{"\u006dodel":"\u0020\u0020","\u0069nput":"`+prompt+`"}`), incompleteProtocolAuto))
	})
}

func TestSecAuditC2_CrossProtocolPoisoningNewlinesGeminiAndNonZeroCap(t *testing.T) {
	realPrompt := strings.Repeat("legitimate request prompt text for billing verification ", 60)

	t.Run("cross_protocol_poison_field_never_inflates_or_zeros_active_protocol", func(t *testing.T) {
		hugePoisonText := strings.Repeat("poison-word ", 2_500_000)

		// OpenAI Chat ignores huge smuggled "contents", "input", and top-level "system".
		chatClean := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"` + realPrompt + `"}]}`)
		chatPoisoned := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"` + realPrompt + `"}],"system":"` + hugePoisonText + `","input":"` + hugePoisonText + `","contents":[{"role":"user","parts":[{"text":"` + hugePoisonText + `"}]}]}`)
		before := GatewayInputEstimateHitCapTotal()
		wantChat := estimateRequestInputTokensForProtocol(chatClean, incompleteProtocolOpenAIChat)
		gotChat := estimateRequestInputTokensForProtocol(chatPoisoned, incompleteProtocolOpenAIChat)
		require.Greater(t, wantChat, 300)
		require.Equal(t, wantChat, gotChat)
		require.Equal(t, before, GatewayInputEstimateHitCapTotal(), "ignored sibling poison must not trigger cap hit")

		// OpenAI Responses ignores huge smuggled "contents" and "messages".
		respClean := []byte(`{"model":"gpt-5.4","input":"` + realPrompt + `"}`)
		respPoisoned := []byte(`{"model":"gpt-5.4","input":"` + realPrompt + `","messages":[{"role":"user","content":"` + hugePoisonText + `"}],"contents":[{"role":"user","parts":[{"text":"` + hugePoisonText + `"}]}]}`)
		wantResp, err := estimateIncompleteResponsesInput(respClean)
		require.NoError(t, err)
		gotResp, err := estimateIncompleteResponsesInput(respPoisoned)
		require.NoError(t, err)
		require.Equal(t, wantResp, gotResp)
		require.Equal(t, before, GatewayInputEstimateHitCapTotal())

		// Anthropic Messages ignores huge smuggled "contents" and "input".
		anthClean := []byte(`{"model":"claude-sonnet-4","system":"sys","messages":[{"role":"user","content":"` + realPrompt + `"}]}`)
		anthPoisoned := []byte(`{"model":"claude-sonnet-4","system":"sys","messages":[{"role":"user","content":"` + realPrompt + `"}],"input":"` + hugePoisonText + `","contents":[{"role":"user","parts":[{"text":"` + hugePoisonText + `"}]}]}`)
		wantAnth := estimateRequestInputTokensForProtocol(anthClean, incompleteProtocolAnthropic)
		gotAnth := estimateRequestInputTokensForProtocol(anthPoisoned, incompleteProtocolAnthropic)
		require.Equal(t, wantAnth, gotAnth)
		require.Equal(t, before, GatewayInputEstimateHitCapTotal())

		// Gemini ignores huge smuggled "messages" and "input".
		gemClean := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + realPrompt + `"}]}]}`)
		gemPoisoned := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + realPrompt + `"}]}],"messages":[{"role":"user","content":"` + hugePoisonText + `"}],"input":"` + hugePoisonText + `"}`)
		wantGem := estimateRequestInputTokensForProtocol(gemClean, incompleteProtocolGemini)
		gotGem := estimateRequestInputTokensForProtocol(gemPoisoned, incompleteProtocolGemini)
		require.Equal(t, wantGem, gotGem)
		require.Equal(t, before, GatewayInputEstimateHitCapTotal())

		// DeepSeek Safety 400 on /v1/chat/completions ignores smuggled "contents".
		noUsage400 := []byte(`{"error":{"message":"Content Exists Risk","type":"invalid_request_error"}}`)
		dsRes := buildDeepSeekSafety400BillingResult(nil, nil, newDeepSeekSafetyTestAccount(APIProtocolChatCompletions), chatPoisoned, noUsage400, deepSeekSafetyRequestMeta{
			UpstreamEndpoint: "/v1/chat/completions",
		})
		require.Equal(t, wantChat, dsRes.Usage.InputTokens)
		require.Equal(t, before, GatewayInputEstimateHitCapTotal())
	})

	t.Run("consecutive_newline_runs_fold_without_cap_amplification", func(t *testing.T) {
		before := GatewayInputEstimateHitCapTotal()
		// 3.3M raw newlines previously scored 3.3M * 640 / 1024 > 2M and tripped the cap.
		lfBody := []byte(`{"model":"gpt-5.4","input":"hello` + strings.Repeat(`\n`, 3_300_000) + `world"}`)
		gotLF, err := estimateIncompleteResponsesInput(lfBody)
		require.NoError(t, err)
		require.Greater(t, gotLF, 100_000)
		require.Less(t, gotLF, 500_000, "consecutive \\n runs must fold like repeated whitespace")

		crlfBody := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hello` + strings.Repeat(`\r\n`, 1_650_000) + `world"}]}`)
		gotCRLF := estimateRequestInputTokensForProtocol(crlfBody, incompleteProtocolAnthropic)
		require.Greater(t, gotCRLF, 100_000)
		require.Less(t, gotCRLF, 500_000, "consecutive \\r\\n runs must also fold")
		require.Equal(t, before, GatewayInputEstimateHitCapTotal(), "newline runs must not trip 2M cap")
	})

	t.Run("gemini_mixed_utf8_and_spaces_no_4x_cliff_amplification", func(t *testing.T) {
		before := GatewayInputEstimateHitCapTotal()
		// 79.9% spaces + 20.1% 2-byte UTF-8 ('é') totaling 2,000,000 runes previously
		// tripped the <80% ASCII 4x cliff and scored 2,000,000 (hitting cap).
		interleaved := strings.Repeat("    é", 400_000) // 1,600,000 spaces + 400,000 'é' (2M runes)
		gemInterleaved := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + interleaved + `"}]}]}`)
		gotInterleaved := estimateRequestInputTokensForProtocol(gemInterleaved, incompleteProtocolGemini)
		require.Greater(t, gotInterleaved, 200_000)
		require.Less(t, gotInterleaved, 600_000, "mixed 2-byte UTF-8 + spaces must not amplify 4x into 2M cap")

		contiguous := strings.Repeat(" ", 1_598_000) + strings.Repeat("é", 402_000)
		gemContiguous := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + contiguous + `"}]}]}`)
		gotContiguous := estimateRequestInputTokensForProtocol(gemContiguous, incompleteProtocolGemini)
		require.Greater(t, gotContiguous, 200_000)
		require.Less(t, gotContiguous, 500_000)
		require.Equal(t, before, GatewayInputEstimateHitCapTotal())

		// Gemini tools are counted under Gemini protocol.
		gemWithTools := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"query_orders","description":"Query order status by id"}]}]}`)
		gemWithoutTools := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		require.Greater(t,
			estimateRequestInputTokensForProtocol(gemWithTools, incompleteProtocolGemini),
			estimateRequestInputTokensForProtocol(gemWithoutTools, incompleteProtocolGemini)+5,
		)
	})

	t.Run("cap_hit_uses_model_max_input_limit_or_safe_default_never_zero_and_race_safe", func(t *testing.T) {
		ps := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"claude-opus-4-6": {MaxInputTokens: 1_000_000, MaxOutputTokens: 64_000},
				"gpt-5.4":         {MaxInputTokens: 400_000, MaxOutputTokens: 128_000},
				"gemini-2.5-pro":  {MaxInputTokens: 1_048_576, MaxOutputTokens: 65_536},
				"huge-context":    {MaxInputTokens: 5_000_000, MaxOutputTokens: 64_000},
			},
		}
		prev := defaultOutputCapPricingService.Load()
		SetDefaultOutputCapPricingService(ps)
		t.Cleanup(func() { SetDefaultOutputCapPricingService(prev) })

		sink, cleanup := captureStructuredLog(t)
		defer cleanup()

		oversizedOpus := []byte(`{"model":"claude-opus-4-6","messages":[{"role":"user","content":"` + strings.Repeat("reasoning-and-context ", 800_000) + `"}]}`)
		require.Equal(t, 1_000_000, estimateRequestInputTokensForProtocol(oversizedOpus, incompleteProtocolAnthropic))

		oversizedGPT := []byte(`{"model":"gpt-5.4","input":"` + strings.Repeat("token ", 2_800_000) + `"}`)
		gotGPT, err := estimateIncompleteResponsesInput(oversizedGPT)
		require.NoError(t, err)
		require.Equal(t, 400_000, gotGPT)

		oversizedGem := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + strings.Repeat("gemini context text ", 450_000) + `"}]}]}`)
		require.Equal(t, 1_048_576, estimateRequestInputTokensForProtocol(oversizedGem, incompleteProtocolGemini, "gemini-2.5-pro"))

		oversizedUnknown := []byte(`{"model":"unknown-custom-model","input":"` + strings.Repeat("token ", 2_800_000) + `"}`)
		gotUnknown, err := estimateIncompleteResponsesInput(oversizedUnknown)
		require.NoError(t, err)
		require.Equal(t, defaultIncompleteInputCapFallback, gotUnknown)

		require.Equal(t, maxIncompleteInputTokens, clampIncompleteInputTokensForModels(maxIncompleteInputTokens+10, "huge-context"))
		require.True(t, sink.ContainsMessageAtLevel("gateway.input_estimate_hit_cap", "warn"))

		// Concurrency smoke under -race.
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				require.Equal(t, 400_000, clampIncompleteInputTokensForModels(maxIncompleteInputTokens+5, "gpt-5.4"))
			}()
		}
		wg.Wait()
	})
}

func TestSecAuditH1_ProtocolScopedMaxTokensAnd499DeliveredOutputNeverCompressedToOne(t *testing.T) {
	t.Run("extractRequestedMaxOutputTokensForProtocol_ignores_cross_protocol_poison", func(t *testing.T) {
		anthPoison := []byte(`{"model":"claude-opus-4-6","max_tokens":16384,"max_output_tokens":1,"max_completion_tokens":1,"generationConfig":{"maxOutputTokens":1}}`)
		require.Equal(t, 16384, extractRequestedMaxOutputTokensForProtocol(anthPoison, incompleteProtocolAnthropic))
		anthOmitted := []byte(`{"model":"claude-opus-4-6","max_output_tokens":1,"max_completion_tokens":1,"generationConfig":{"maxOutputTokens":1}}`)
		require.Equal(t, 0, extractRequestedMaxOutputTokensForProtocol(anthOmitted, incompleteProtocolAnthropic))

		chatPoison := []byte(`{"model":"gpt-5.4","max_completion_tokens":12000,"max_output_tokens":1,"generationConfig":{"maxOutputTokens":1}}`)
		require.Equal(t, 12000, extractRequestedMaxOutputTokensForProtocol(chatPoison, incompleteProtocolOpenAIChat))
		chatOmitted := []byte(`{"model":"gpt-5.4","max_output_tokens":1,"generationConfig":{"maxOutputTokens":1}}`)
		require.Equal(t, 0, extractRequestedMaxOutputTokensForProtocol(chatOmitted, incompleteProtocolOpenAIChat))

		respPoison := []byte(`{"model":"gpt-5.4","max_output_tokens":8192,"max_tokens":1,"max_completion_tokens":1,"generationConfig":{"maxOutputTokens":1}}`)
		require.Equal(t, 8192, extractRequestedMaxOutputTokensForProtocol(respPoison, incompleteProtocolOpenAIResponses))
		respOmitted := []byte(`{"model":"gpt-5.4","max_tokens":1,"max_completion_tokens":1,"generationConfig":{"maxOutputTokens":1}}`)
		require.Equal(t, 0, extractRequestedMaxOutputTokensForProtocol(respOmitted, incompleteProtocolOpenAIResponses))

		gemPoison := []byte(`{"contents":[],"generationConfig":{"maxOutputTokens":32768},"max_output_tokens":1,"max_tokens":1,"max_completion_tokens":1}`)
		require.Equal(t, 32768, extractRequestedMaxOutputTokensForProtocol(gemPoison, incompleteProtocolGemini))
		gemOmitted := []byte(`{"contents":[],"max_output_tokens":1,"max_tokens":1,"max_completion_tokens":1}`)
		require.Equal(t, 0, extractRequestedMaxOutputTokensForProtocol(gemOmitted, incompleteProtocolGemini))
	})

	t.Run("499_delivered_output_never_compressed_to_1_across_all_protocols", func(t *testing.T) {
		ps := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"claude-opus-4-6": {MaxOutputTokens: 64_000},
				"gpt-5.4":         {MaxOutputTokens: 32_768},
				"gemini-2.5-pro":  {MaxOutputTokens: 65_536},
			},
		}
		prev := defaultOutputCapPricingService.Load()
		SetDefaultOutputCapPricingService(ps)
		t.Cleanup(func() { SetDefaultOutputCapPricingService(prev) })

		// 1. Anthropic 499: client set max_tokens=1 & max_output_tokens=1, lenient upstream streamed 8,000 CJK chars.
		anthBody := []byte(`{"model":"claude-opus-4-6","max_tokens":1,"max_output_tokens":1,"messages":[{"role":"user","content":"write essay"}]}`)
		progress := &anthropicStreamProgress{}
		progress.text.add(strings.Repeat("汉", 8_000))
		sr := &streamingResult{
			usage:            &ClaudeUsage{InputTokens: 500, OutputTokens: 1},
			progress:         progress,
			incompleteStream: true,
			clientDisconnect: true,
		}
		anthCap := resolveIncompleteOutputTokenCap(
			extractRequestedMaxOutputTokensForProtocol(anthBody, incompleteProtocolAnthropic),
			resolveModelMaxOutputTokens(nil, nil, "claude-opus-4-6"),
		)
		require.Equal(t, 64_000, anthCap)
		outAnth, _ := applyIncompleteAnthropicStreamUsageWithCap(&Account{ID: 1}, sr, anthBody, 500, true, anthCap, "claude-opus-4-6", "req_h1_anth", context.Canceled)
		require.Equal(t, 8_000, outAnth)
		require.Equal(t, 8_000, sr.usage.OutputTokens)

		// 2. OpenAI Responses 499: max_output_tokens=1 after 8,000 delivered tokens.
		respBody := []byte(`{"model":"gpt-5.4","max_output_tokens":1,"input":"write essay"}`)
		openAIRes := &openaiStreamingResult{
			usage:                  &OpenAIUsage{InputTokens: 500},
			incompleteStream:       true,
			clientDisconnect:       true,
			incompleteOutputTokens: 8_000,
		}
		respCap := resolveIncompleteOutputTokenCap(
			extractRequestedMaxOutputTokensForProtocol(respBody, incompleteProtocolOpenAIResponses),
			resolveModelMaxOutputTokens(nil, nil, "gpt-5.4"),
		)
		require.Equal(t, 32_768, respCap)
		applyIncompleteOpenAIStreamUsageWithCap(&Account{ID: 2}, openAIRes, respBody, 500, true, respCap, "gpt-5.4", context.Canceled)
		require.Equal(t, 8_000, openAIRes.usage.OutputTokens)

		// 3. OpenAI Chat / Compat 499: max_tokens=1 & max_output_tokens=1 after 8,000 delivered tokens.
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		acct := &Account{ID: 3}
		chatBody := []byte(`{"model":"gpt-5.4","max_tokens":1,"max_output_tokens":1,"messages":[{"role":"user","content":"write essay"}]}`)
		stashCompatUpstreamRequestBodyForProtocol(c, acct, chatBody, incompleteProtocolOpenAIChat)
		compatUsage := &OpenAIUsage{InputTokens: 500}
		applyCompatIncompleteUsage(c, compatUsage, compatIncompleteUsage{
			Path:           "chat_raw",
			Account:        acct,
			Model:          "gpt-5.4",
			RequestID:      "req_h1_chat",
			ClientGone:     true,
			Cause:          context.Canceled,
			OutputEstimate: 8_000,
		})
		require.Equal(t, 8_000, compatUsage.OutputTokens)

		goneRes := newClientGoneOpenAIForwardResultWithPartialForProtocol(
			c, acct, chatBody, "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, true, time.Now(),
			&OpenAIUsage{InputTokens: 500}, 8_000, false, incompleteProtocolOpenAIChat,
		)
		require.NotNil(t, goneRes)
		require.Equal(t, 8_000, goneRes.Usage.OutputTokens)

		// 4. Gemini 499: generationConfig.maxOutputTokens=1 & max_output_tokens=1 after 8,000 delivered tokens.
		gemBody := []byte(`{"contents":[{"role":"user","parts":[{"text":"write essay"}]}],"generationConfig":{"maxOutputTokens":1},"max_output_tokens":1}`)
		gemUsage := &ClaudeUsage{InputTokens: 500}
		applyIncompleteGeminiUsageWithCapForProtocol(
			"gemini_usage.client_gone_estimated", &Account{ID: 4}, "gemini-2.5-pro",
			gemUsage, 8_000, gemBody, 500, true, 1, false, incompleteProtocolGemini,
		)
		require.Equal(t, 8_000, gemUsage.OutputTokens)

		// Runaway flood still caps at model physical max_output_tokens (65,536).
		runawayGem := &ClaudeUsage{InputTokens: 500}
		applyIncompleteGeminiUsageWithCapForProtocol(
			"gemini_usage.client_gone_estimated", &Account{ID: 4}, "gemini-2.5-pro",
			runawayGem, 500_000, gemBody, 500, true, 1, false, incompleteProtocolGemini,
		)
		require.Equal(t, 65_536, runawayGem.OutputTokens)
	})
}

func TestSecAuditM3_AsyncVideoZeroPriceGuardAndStrictTierSettlement(t *testing.T) {
	ctx := context.Background()

	t.Run("non_seedance_providers_reject_zero_or_nil_price_cards", func(t *testing.T) {
		zero := 0.0
		for _, tc := range []struct {
			name     string
			provider string
			model    string
			pricing  ChannelModelPricing
		}{
			{
				name:     "grok_per_request_nil_price",
				provider: "",
				model:    "kling-v2",
				pricing: ChannelModelPricing{
					Platform:    PlatformOpenAI,
					Models:      []string{"kling-v2"},
					BillingMode: BillingModePerRequest,
				},
			},
			{
				name:     "grok_per_request_zero_price",
				provider: "",
				model:    "kling-v2",
				pricing: ChannelModelPricing{
					Platform:        PlatformOpenAI,
					Models:          []string{"kling-v2"},
					BillingMode:     BillingModePerRequest,
					PerRequestPrice: &zero,
				},
			},
			{
				name:     "grok_video_unmatched_tier_zero_price",
				provider: "",
				model:    "kling-v2",
				pricing: ChannelModelPricing{
					Platform:    PlatformOpenAI,
					Models:      []string{"kling-v2"},
					BillingMode: BillingModeVideo,
					VideoPricing: &ChannelVideoPricing{
						Unit: ChannelVideoUnitPerRequest,
						DurationTiers: []ChannelVideoDurationTier{
							{Resolution: "1080p", DurationSeconds: 10, Price: 2.0, Unit: ChannelVideoUnitPerRequest},
						},
					},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				svc, _, input, _ := newMediaBillingServiceTest(t)
				input.APIKey.Group.Platform = PlatformOpenAI
				input.APIKey.Group.RateMultiplier = 1.0
				input.APIKey.Group.VideoRateIndependent = false
				input.APIKey.Group.VideoModelPrices = nil
				input.APIKey.Group.ModelPricing = []ChannelModelPricing{tc.pricing}
				svc.resolver = NewModelPricingResolver(nil, svc.billingService)
				input.Result = &OpenAIForwardResult{Model: tc.model, BillingModel: tc.model}
				pending := GrokVideoPendingBilling{
					Provider: tc.provider, GroupID: input.APIKey.Group.ID, BindingGroupID: 9,
					Model: tc.model, BillingModel: tc.model,
					VideoResolution: "720p", VideoDurationSeconds: 5,
					CreatedAt: time.Now().Format(time.RFC3339Nano),
				}
				_, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
				require.ErrorContains(t, err, "asynchronous video price must be greater than zero")
			})
		}

		// MiniMax-H3 with 0 base cost is also rejected.
		svc, _, input, pending := newMediaBillingServiceTest(t)
		input.Account.Platform, input.APIKey.Group.Platform = PlatformMiniMax, PlatformMiniMax
		input.Result.Model, input.Result.BillingModel = "MiniMax-H3", "MiniMax-H3"
		pending.Provider, pending.Model, pending.BillingModel = VideoProviderMiniMaxH3, "MiniMax-H3", "MiniMax-H3"
		pending.MiniMaxH3BaseCost, pending.VideoDurationSeconds = &zero, 5
		_, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.ErrorContains(t, err, "asynchronous video price must be greater than zero")
	})

	t.Run("strict_duration_tiers_midpoint_tie_cross_resolution_and_legacy_snapshot_never_refund_completed_video", func(t *testing.T) {
		svc, repo, input, _ := newMediaBillingServiceTest(t)
		rate := 7.0
		input.APIKey.Group.Platform = PlatformOpenAI
		input.APIKey.Group.RateMultiplier = 1.0
		input.APIKey.Group.VideoRateIndependent = false
		input.APIKey.Group.VideoModelPrices = nil
		input.APIKey.Group.ModelPricing = []ChannelModelPricing{{
			Platform:        PlatformOpenAI,
			Models:          []string{"kling-v2"},
			BillingMode:     BillingModeVideo,
			PricingCurrency: PricingCurrencyCNY,
			CNYExchangeRate: &rate,
			VideoPricing: &ChannelVideoPricing{
				Unit: ChannelVideoUnitPerRequest,
				DurationTiers: []ChannelVideoDurationTier{
					{Resolution: "720p", DurationSeconds: 5, Price: 1.40, Unit: ChannelVideoUnitPerRequest},   // $0.20
					{Resolution: "720p", DurationSeconds: 9, Price: 2.80, Unit: ChannelVideoUnitPerRequest},   // $0.40
					{Resolution: "1080p", DurationSeconds: 12, Price: 7.00, Unit: ChannelVideoUnitPerRequest}, // $1.00 (other resolution!)
				},
			},
		}}
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		input.Result = &OpenAIForwardResult{Model: "kling-v2", BillingModel: "kling-v2"}
		pending := GrokVideoPendingBilling{
			GroupID: input.APIKey.Group.ID, BindingGroupID: 9,
			Model: "kling-v2", BillingModel: "kling-v2",
			VideoResolution: "720p", VideoDurationSeconds: 5,
			CreatedAt: time.Now().Format(time.RFC3339Nano),
		}

		// 1. Midpoint tie (7s between 5s and 9s): tie-breaks conservatively to 9s ($0.40).
		jobMid, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, jobMid, "task_m3_midpoint", pending))
		storedMid, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_m3_midpoint")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, storedMid, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 7}))
		doneMid, err := repo.GetMediaBillingJobByID(ctx, jobMid.ID)
		require.NoError(t, err)
		require.Equal(t, MediaBillingDone, doneMid.Status)
		require.InDelta(t, 100.0-0.40, repo.balance, 1e-8)

		// 2. Cross-resolution duration (12s only configured for 1080p): 720p must NOT settle at $0;
		//    falls back to nearest valid 720p tier (9s = $0.40).
		jobCross, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, jobCross, "task_m3_cross_res", pending))
		storedCross, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_m3_cross_res")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, storedCross, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 12}))
		doneCross, err := repo.GetMediaBillingJobByID(ctx, jobCross.ID)
		require.NoError(t, err)
		require.Equal(t, MediaBillingDone, doneCross.Status)
		require.InDelta(t, 100.0-0.40-0.40, repo.balance, 1e-8)

		// 3. Actual failed upstream video still refunds normally.
		jobFail, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.NoError(t, err)
		require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, jobFail, "task_m3_failed", pending))
		storedFail, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_m3_failed")
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, storedFail, &OpenAIForwardResult{VideoStatus: "failed"}))
		failedJob, err := repo.GetMediaBillingJobByID(ctx, jobFail.ID)
		require.NoError(t, err)
		require.Equal(t, MediaBillingFailed, failedJob.Status)
		require.InDelta(t, 100.0-0.40-0.40, repo.balance, 1e-8)

		// 4. Legacy snapshot with empty DurationUnits and StrictDurationTiers=true falls back to frozen reserved Unit.
		legacySnap, err := json.Marshal(grokVideoBillingSnapshot{
			Pending: pending,
			Unit: MediaBillingIntent{
				RawAmounts: [5]float64{0.25, 0, 0.25, 0, 0},
				Command:    UsageBillingCommand{UserID: 42, APIKeyID: 71, AccountID: input.Account.ID, BalanceCost: 0.25},
				Usage:      UsageLog{UserID: 42, TotalCost: 0.25, ActualCost: 0.25},
			},
			StrictDurationTiers: true,
		})
		require.NoError(t, err)
		legacyJob, err := repo.CreateMediaBillingJob(ctx, &MediaBillingJob{
			ID: "video_legacy_strict", Kind: MediaBillingKindGrokVideo,
			UserID: 42, APIKeyID: 71, AccountID: input.Account.ID, GroupID: input.APIKey.Group.ID,
			Status: MediaBillingSubmitted, UpstreamTaskID: "task_m3_legacy",
			ReservedAmount: 0.25, Snapshot: legacySnap, CreatedAt: time.Now(),
		})
		require.NoError(t, err)
		require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, legacyJob, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 8}))
		doneLegacy, err := repo.GetMediaBillingJobByID(ctx, legacyJob.ID)
		require.NoError(t, err)
		require.Equal(t, MediaBillingDone, doneLegacy.Status)
		require.InDelta(t, 100.0-0.40-0.40-0.25, repo.balance, 1e-8)
		// Errors on already-refunded job still guard against settling failed jobs.
		require.Error(t, svc.SettleGrokVideoBillingJob(ctx, failedJob, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 5}))
	})
}

func TestSecAudit_ResolveStrictDurationTierFallbackUnit(t *testing.T) {
	u5 := MediaBillingIntent{Usage: UsageLog{TotalCost: 0.20, ActualCost: 0.20}}
	u10 := MediaBillingIntent{Usage: UsageLog{TotalCost: 0.40, ActualCost: 0.40}}
	uZero := MediaBillingIntent{Usage: UsageLog{TotalCost: 0, ActualCost: 0}}
	snap := &grokVideoBillingSnapshot{
		Pending: GrokVideoPendingBilling{VideoDurationSeconds: 5},
		Unit:    u5,
		DurationUnits: map[int]MediaBillingIntent{
			5:  u5,
			8:  uZero, // zero-cost mismatched resolution entry must be skipped
			10: u10,
		},
		StrictDurationTiers: true,
	}
	got, dur, src := resolveStrictDurationTierFallback(snap, 8)
	require.Equal(t, "nearest_tier", src)
	require.Equal(t, 10, dur)
	require.InDelta(t, 0.40, got.Usage.ActualCost, 1e-9)

	// When no positive tier exists, fall back cleanly to frozen reserved unit.
	snapOnlyZero := &grokVideoBillingSnapshot{
		Pending:             GrokVideoPendingBilling{VideoDurationSeconds: 5},
		Unit:                u5,
		DurationUnits:       map[int]MediaBillingIntent{8: uZero},
		StrictDurationTiers: true,
	}
	got2, dur2, src2 := resolveStrictDurationTierFallback(snapOnlyZero, 8)
	require.Equal(t, "frozen_reserved_unit", src2)
	require.Equal(t, 5, dur2)
	require.InDelta(t, 0.20, got2.Usage.ActualCost, 1e-9)

	// Sanity check error type guard isn't broken.
	require.NotEqual(t, errors.New("other"), ErrBillingServiceUnavailable)
}

func TestSecAudit_DeepNestedEscapedKeysLinearTime(t *testing.T) {
	// CodeRabbit Major #4 regression guard: a trailing escaped key at every level
	// of a 40-deep nested object would trigger 2^40 (~10^12) recursive visits if
	// the walker aborted and replayed children on escape. The unified single-pass
	// walker must complete in linear time and match the unescaped estimate exactly.
	const depth = 40
	buildNested := func(escaped bool) string {
		suffix := `,"b":1}`
		if escaped {
			suffix = `,"\u0062":1}`
		}
		var sb strings.Builder
		for i := 0; i < depth; i++ {
			_, _ = sb.WriteString(`{"a":`)
		}
		_, _ = sb.WriteString(`"leaf billing payload verification text"`)
		for i := 0; i < depth; i++ {
			_, _ = sb.WriteString(suffix)
		}
		return sb.String()
	}

	plainNested := buildNested(false)
	escapedNested := buildNested(true)

	cases := []struct {
		name     string
		protocol incompleteRequestProtocol
		plain    []byte
		escaped  []byte
	}{
		{
			name:     "anthropic_tool_schema",
			protocol: incompleteProtocolAnthropic,
			plain:    []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hi"}],"tools":[{"name":"deep_tool","input_schema":` + plainNested + `}]}`),
			escaped:  []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hi"}],"tools":[{"name":"deep_tool","input_schema":` + escapedNested + `}]}`),
		},
		{
			name:     "anthropic_messages_nested",
			protocol: incompleteProtocolAnthropic,
			plain:    []byte(`{"model":"claude-sonnet-4","messages":[` + plainNested + `]}`),
			escaped:  []byte(`{"model":"claude-sonnet-4","messages":[` + escapedNested + `]}`),
		},
		{
			name:     "openai_responses_input_nested",
			protocol: incompleteProtocolOpenAIResponses,
			plain:    []byte(`{"model":"gpt-5.4","input":[` + plainNested + `]}`),
			escaped:  []byte(`{"model":"gpt-5.4","input":[` + escapedNested + `]}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := estimateRequestInputTokensForProtocol(tc.plain, tc.protocol)
			require.Greater(t, want, 0)

			start := time.Now()
			got := estimateRequestInputTokensForProtocol(tc.escaped, tc.protocol)
			elapsed := time.Since(start)

			require.Equal(t, want, got, "single-pass escape decoding must match literal-key estimate")
			require.Less(t, elapsed, 250*time.Millisecond, "40-deep nested escaped JSON must complete linearly (elapsed=%v)", elapsed)
		})
	}
}

func TestSecAudit_MiniMaxH3ExplicitFreeTariffPreserved(t *testing.T) {
	ctx := context.Background()

	// Explicit free MiniMax-H3 group tariffs (per_request: 0, per_second: 0,
	// request_5s: 0) must remain accepted and settle cleanly at $0.
	freeCases := []struct {
		name     string
		tariff   map[string]float64
		duration int
	}{
		{name: "per_request_zero", tariff: map[string]float64{MiniMaxH3PerRequest: 0}, duration: 0},
		{name: "per_second_zero", tariff: map[string]float64{MiniMaxH3PerSecond: 0}, duration: 5},
		{name: "request_5s_zero", tariff: map[string]float64{"request_5s": 0}, duration: 5},
	}
	for _, tc := range freeCases {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, input, pending := newMediaBillingServiceTest(t)
			input.Account.Platform, input.APIKey.Group.Platform = PlatformMiniMax, PlatformMiniMax
			input.APIKey.Group.VideoModelPrices = map[string]map[string]float64{
				MiniMaxH3PriceFamily: tc.tariff,
			}
			quote, err := QuoteMiniMaxH3Video(input.APIKey.Group.VideoModelPrices, tc.duration, "768p")
			require.NoError(t, err)
			require.Zero(t, quote)

			input.Result.Model, input.Result.BillingModel = "MiniMax-H3", "MiniMax-H3"
			pending.Provider, pending.Model, pending.BillingModel = VideoProviderMiniMaxH3, "MiniMax-H3", "MiniMax-H3"
			pending.MiniMaxH3BaseCost, pending.VideoDurationSeconds = &quote, tc.duration

			job, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
			require.NoError(t, err, "explicitly free MiniMax-H3 group tariff must be accepted")
			require.NotNil(t, job)
			require.Zero(t, job.ReservedAmount)
			require.NoError(t, svc.SubmitGrokVideoBillingJob(ctx, job, "task_mm_free_"+tc.name, pending))
			stored, err := repo.GetMediaBillingJob(ctx, 42, 71, "task_mm_free_"+tc.name)
			require.NoError(t, err)
			require.NoError(t, svc.SettleGrokVideoBillingJob(ctx, stored, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 5}))
			doneJob, err := repo.GetMediaBillingJobByID(ctx, job.ID)
			require.NoError(t, err)
			require.Equal(t, MediaBillingDone, doneJob.Status)
			require.InDelta(t, 100.0, repo.balance, 1e-9)
		})
	}

	// Missing MiniMax-H3 group tariff (nil quote or zero quote without an explicit
	// free tariff on the group) and negative quotes must remain rejected.
	t.Run("missing_or_negative_minimax_tariff_still_rejected", func(t *testing.T) {
		svc, _, input, pending := newMediaBillingServiceTest(t)
		input.Account.Platform, input.APIKey.Group.Platform = PlatformMiniMax, PlatformMiniMax
		input.APIKey.Group.VideoModelPrices = nil
		input.Result.Model, input.Result.BillingModel = "MiniMax-H3", "MiniMax-H3"
		pending.Provider, pending.Model, pending.BillingModel = VideoProviderMiniMaxH3, "MiniMax-H3", "MiniMax-H3"
		pending.MiniMaxH3BaseCost, pending.VideoDurationSeconds = nil, 5
		_, err := svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.ErrorContains(t, err, "MiniMax-H3 video price is not configured")

		neg := -0.5
		pending.MiniMaxH3BaseCost = &neg
		_, err = svc.CreateGrokVideoBillingJob(ctx, input, pending)
		require.ErrorContains(t, err, "asynchronous video price must be greater than zero")
	})
}

func TestSecAudit_PreserveAntigravityMeteredOutputUsesMappedModelAfterBodyRelease(t *testing.T) {
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"small-cap-model": {MaxOutputTokens: 8_192},
			"large-cap-model": {MaxOutputTokens: 64_000},
		},
	}
	prev := defaultOutputCapPricingService.Swap(ps)
	t.Cleanup(func() { defaultOutputCapPricingService.Store(prev) })

	// 1. After streaming caller clears requestBody=nil, model cap still resolves from passed model.
	usageReleased := &ClaudeUsage{}
	preserveAntigravityMeteredOutput(usageReleased, 10_000, nil, 0, false, nil, "small-cap-model", "small-cap-model")
	require.Equal(t, 8_192, usageReleased.OutputTokens, "released body must still enforce physical 8192 cap rather than 128k default")

	// 2. Mapped billing model (64000) takes precedence over smaller originalBody model (8192).
	origBody := []byte(`{"model":"small-cap-model","messages":[{"role":"user","content":"hi"}]}`)
	usageMapped := &ClaudeUsage{}
	preserveAntigravityMeteredOutput(usageMapped, 10_000, origBody, 0, false, nil, "large-cap-model", "small-cap-model")
	require.Equal(t, 10_000, usageMapped.OutputTokens, "mapped 64000-cap model must retain 10000 metered tokens")

	// 3. Account-level upstream metadata for mapped model is respected even without global catalog entry.
	acct := &Account{
		ID: 88,
		Extra: map[string]any{
			UpstreamModelMetadataExtraKey: map[string]any{
				"models": map[string]any{
					"custom-mapped-model": map[string]any{"max_output_tokens": 4_096},
				},
			},
		},
	}
	usageAcct := &ClaudeUsage{}
	preserveAntigravityMeteredOutput(usageAcct, 10_000, nil, 0, false, acct, "custom-mapped-model", "large-cap-model")
	require.Equal(t, 4_096, usageAcct.OutputTokens, "account-level metadata on mapped model must cap metered output")

	// 4. When mapped model has no metadata, fall back to original model cap.
	usageFallback := &ClaudeUsage{}
	preserveAntigravityMeteredOutput(usageFallback, 10_000, origBody, 0, false, nil, "unknown-mapped-model", "small-cap-model")
	require.Equal(t, 8_192, usageFallback.OutputTokens, "unknown mapped model must fall back to original model cap")
}

func TestSecAudit_ResponsesCapHitPrioritizesMappedUpstreamModel(t *testing.T) {
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"alias-small-input":    {MaxInputTokens: 128_000},
			"upstream-large-input": {MaxInputTokens: 1_000_000},
		},
	}
	prev := defaultOutputCapPricingService.Swap(ps)
	t.Cleanup(func() { defaultOutputCapPricingService.Store(prev) })

	oversized := []byte(`{"model":"alias-small-input","input":"` + strings.Repeat("token ", 2_800_000) + `"}`)

	// Direct estimateIncompleteResponsesInput prioritizes mapped upstreamModel ahead of body alias.
	got, err := estimateIncompleteResponsesInput(oversized, "upstream-large-input", "alias-small-input")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, got)

	// Stash path (Responses-to-Chat fallback) propagates upstreamModel to both cap-hit lookup and stash metadata.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	acct := &Account{ID: 77}
	stashCompatUpstreamRequestBodyForProtocol(c, acct, oversized, incompleteProtocolOpenAIResponses, "upstream-large-input", "alias-small-input")
	stash := compatUpstreamStashFor(c, acct)
	require.Equal(t, 1_000_000, stash.estimatedInputTokens)
	require.Equal(t, "upstream-large-input", stash.upstreamModel)
}
