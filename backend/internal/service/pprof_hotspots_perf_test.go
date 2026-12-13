//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/stretchr/testify/require"
)

func TestStripEmptyChatToolCallIdentityParityAndAllocs(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{
			name: "standard_arg_delta_no_empty_strings",
			line: `data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a.go\"}"}}]}}]}`,
		},
		{
			name: "dashscope_empty_id_and_name",
			line: `data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"","type":"function","function":{"name":"","arguments":"foo"}}]}}]}`,
		},
		{
			name: "function_before_id_reverse_order",
			line: `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"bar","name":""},"index":0,"id":""}]}}]}`,
		},
		{
			name: "sole_empty_id_and_sole_empty_name",
			line: `data: {"choices":[{"delta":{"tool_calls":[{"id":""},{"function":{"name":""}}]}}]}`,
		},
		{
			name: "empty_arguments_preserved_nonempty_id_kept",
			line: `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"read","arguments":""}}]}}]}`,
		},
		{
			name: "multi_choice_multi_tool_calls",
			line: `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"","function":{"name":"keep","arguments":"a"}},{"index":1,"id":"keep","function":{"name":"","arguments":"b"}}]}},{"delta":{"tool_calls":[{"index":0,"id":"","function":{"name":"","arguments":"c"}}]}}]}`,
		},
		{
			name: "loose_pretty_spacing_fallback",
			line: `data: {"choices": [ {"delta": {"tool_calls": [ {"id": "", "function": {"name": "", "arguments": "x"}} ]}} ]}`,
		},
		{
			name: "escaped_key_fallback",
			line: `data: {"choices":[{"delta":{"tool_calls":[{"\u0069d":"","function":{"name":"","arguments":"x"}}]}}]}`,
		},
		{
			name: "malformed_json_fail_closed",
			line: `data: {"choices":[{"delta":{"tool_calls":[{"id":"","function":{"name":""}}]`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotLine := stripEmptyChatToolCallIdentityFromSSELine(tc.line)
			payload, ok := extractOpenAISSEDataLine(tc.line)
			require.True(t, ok)

			legacyBytes, legacyChanged := stripEmptyChatToolCallIdentityLegacyGJSON([]byte(payload))
			wantLine := tc.line
			if legacyChanged {
				prefixLen := len(tc.line) - len(payload)
				wantLine = tc.line[:prefixLen] + string(legacyBytes)
			}
			require.Equal(t, wantLine, gotLine)

			gotBytes, gotChanged := stripEmptyChatToolCallIdentity([]byte(payload))
			require.Equal(t, legacyChanged, gotChanged)
			if legacyChanged {
				require.Equal(t, string(legacyBytes), string(gotBytes))
			}
		})
	}

	// Verify zero-alloc fast exit on standard tool_calls delta chunks (99% of frames).
	noEmptyLine := `data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a.go\"}"}}]}}]}`
	if !raceDetectorEnabled() {
		allocs := testing.AllocsPerRun(100, func() {
			if out := stripEmptyChatToolCallIdentityFromSSELine(noEmptyLine); out != noEmptyLine {
				t.Fatalf("unexpected rewrite: %s", out)
			}
		})
		require.Equal(t, float64(0), allocs)
	}
}

func TestReplaceCCVersionInBillingTextParity(t *testing.T) {
	body := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=1.0.0.abc; cc_version=2.3.4; cc_version=1.2.3.abcd"}]}`)
	updated := syncBillingHeaderVersion(body, "claude-cli/2.5.1 (external, cli)")
	fp := computeClaudeCodeFingerprint(body, "2.5.1")
	want := `{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.5.1.` + fp + `; cc_version=2.5.1; cc_version=2.5.1.abcd"}]}`
	require.Equal(t, want, string(updated))

	// Fast skip when no billing header exists.
	plain := []byte(`{"system":[{"type":"text","text":"hello world"}]}`)
	require.Equal(t, string(plain), string(syncBillingHeaderVersion(plain, "claude-cli/2.5.1")))
}

func TestPricingServiceFastPathZeroAllocAndParity(t *testing.T) {
	svc := NewPricingService(nil, nil)
	p := &LiteLLMModelPricing{InputCostPerToken: 2.5e-6, OutputCostPerToken: 1.5e-5}
	svc.pricingData["gpt-5.4"] = p
	svc.pricingData["claude-opus-4-6"] = p
	svc.pricingData["claude-opus-5-5"] = p

	require.Same(t, p, svc.GetModelPricing("gpt-5.4"))
	require.Same(t, p, svc.GetModelPricing("GPT-5.4"))
	require.Same(t, p, svc.GetModelPricing("anthropic/claude-opus-5.5"))
	require.Same(t, p, svc.GetIdentifiedModelPricing("claude-opus-4-6"))
	require.Equal(t, "gpt-5-4", claude.DottedVersionToHyphen("gpt-5.4"))
	require.Equal(t, "claude-opus-5-5", claude.DottedVersionToHyphen("claude-opus-5.5"))
	require.Equal(t, "plain.model", claude.DottedVersionToHyphen("plain.model"))

	if !raceDetectorEnabled() {
		allocs := testing.AllocsPerRun(100, func() {
			if got := svc.GetModelPricing("claude-opus-4-6"); got != p {
				t.Fatalf("unexpected pricing: %v", got)
			}
		})
		require.Equal(t, float64(0), allocs)
	}
}

func TestAnthropicClientWatchIsGoneFast(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	wCanceled := newAnthropicClientWatch(canceledCtx, nil, nil)
	defer wCanceled.stop()
	require.True(t, wCanceled.isGoneFast())
	require.True(t, wCanceled.isGone())

	liveCtx, liveCancel := context.WithCancel(context.Background())
	wLive := newAnthropicClientWatch(liveCtx, nil, nil)
	defer wLive.stop()
	require.False(t, wLive.isGoneFast())
	liveCancel()
	require.Eventually(t, wLive.isGoneFast, time.Second, 5*time.Millisecond)
}

func TestCloneSnapshotAccountIsolationAndProfitControlZeroClone(t *testing.T) {
	orig := &Account{
		ID:          77,
		Platform:    PlatformAnthropic,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		Extra: map[string]any{
			"privacy_mode":      "off",
			"model_rate_limits": map[string]any{"claude": map[string]any{"reset": "now"}},
		},
	}
	cloned := cloneSnapshotAccount(orig)
	cloned.Credentials["plan_type"] = "pro"
	cloned.Extra["privacy_mode"] = "on"
	clonedLimits := mustType[map[string]any](t, cloned.Extra["model_rate_limits"])
	clonedLimits["new_model"] = "limited"

	require.NotContains(t, orig.Credentials, "plan_type")
	require.Equal(t, "off", orig.Extra["privacy_mode"])
	require.NotContains(t, mustType[map[string]any](t, orig.Extra["model_rate_limits"]), "new_model")

	req, _ := http.NewRequest(http.MethodPost, "https://example.invalid/v1/messages", nil)
	snap := claudeMimicDebugSnapshot{req: req, body: []byte(`{}`), account: orig, tokenType: "oauth", mimicClaudeCode: true}
	require.Contains(t, resolveClaudeMimicDebugInfo(snap), "account=77(")
	require.Equal(t, "preformatted", resolveClaudeMimicDebugInfo("preformatted"))
}

func TestNormalizeOpenAIResponsesFunctionCallArgumentsFastSkip(t *testing.T) {
	delta := []byte(`{"type":"response.function_call_arguments.delta","delta":"{\"arguments\":1}"}`)
	out, changed := normalizeOpenAIResponsesFunctionCallArguments(delta)
	require.False(t, changed)
	require.Equal(t, string(delta), string(out))

	doneDup := []byte(`{"type":"response.function_call_arguments.done","arguments":"{\"a\":1}{\"a\":1}"}`)
	out, changed = normalizeOpenAIResponsesFunctionCallArguments(doneDup)
	require.True(t, changed)
	require.Equal(t, `{"type":"response.function_call_arguments.done","arguments":"{\"a\":1}"}`, string(out))
}

func BenchmarkStripEmptyChatToolCallIdentityFromSSELine_NoEmpty(b *testing.B) {
	line := `data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a.go\"}"}}]}}]}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if out := stripEmptyChatToolCallIdentityFromSSELine(line); out == "" {
			b.Fatal("empty")
		}
	}
}

func BenchmarkStripEmptyChatToolCallIdentityFromSSELine_Rewrite(b *testing.B) {
	line := `data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"","type":"function","function":{"name":"","arguments":"foo"}}]}}]} `
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if out := stripEmptyChatToolCallIdentityFromSSELine(line); out == "" {
			b.Fatal("empty")
		}
	}
}

func BenchmarkPricingServiceGetModelPricing_ExactHit(b *testing.B) {
	svc := NewPricingService(nil, nil)
	p := &LiteLLMModelPricing{InputCostPerToken: 2.5e-6, OutputCostPerToken: 1.5e-5}
	svc.pricingData["claude-opus-4-6"] = p
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if got := svc.GetModelPricing("claude-opus-4-6"); got != p {
			b.Fatal("miss")
		}
	}
}
