//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

func TestV0233WaveA_OpenAIImageCounterIgnoresPromptTextPartialImageAndSkipsRealPartials(t *testing.T) {
	counter := newOpenAIImageOutputCounter()
	// Completed image_generation_call whose revised_prompt echoes "partial_image" must NOT be dropped.
	counter.AddSSEData([]byte(`{"type":"response.output_item.done","item":{"id":"img_1","type":"image_generation_call","status":"completed","revised_prompt":"render partial_image preview nicely","size":"1024x1024","result":"base64data=="}}`))
	require.Equal(t, 1, counter.Count())
	require.Equal(t, []string{"1024x1024"}, counter.Sizes())

	// Genuine partial/in_progress items MUST still be ignored.
	counter.AddSSEData([]byte(`{"type":"response.image_generation_call.partial_image","item":{"id":"img_2","type":"image_generation_call","status":"partial_image","partial_image_b64":"abc","result":"abc"}}`))
	counter.AddSSEData([]byte(`{"type":"response.output_item.added","item":{"id":"img_3","type":"image_generation_call","status":"in_progress","result":"abc"}}`))
	counter.AddSSEData([]byte(`{"type":"response.output_item.done","item":{"id":"img_4","type":"image_generation_call","status":"completed","partial_image_index":0,"result":"abc"}}`))
	require.Equal(t, 1, counter.Count())

	// Explicit JSON null / empty string partial_image_* fields (common in Pydantic/OpenAI SDK serializers) must NOT drop completed images.
	counter.AddSSEData([]byte(`{"type":"response.output_item.done","item":{"id":"img_5","type":"image_generation_call","status":"completed","partial_image_b64":null,"partial_image_index":null,"size":"1536x1024","result":"base64data2=="}}`))
	counter.AddSSEData([]byte(`{"type":"response.output_item.done","item":{"id":"img_6","type":"image_generation_call","status":"completed","partial_image_b64":"","size":"1024x1024","result":"base64data3=="}}`))
	require.Equal(t, 3, counter.Count())
}

func TestV0233WaveA_ZeroImageWaiverRefusesUnmeasuredAndImageOutputTokens(t *testing.T) {
	groupID := int64(8955)
	model := "gpt-image-2.5-sunburst"
	resolver := newOpenAIImageChannelPricingResolverForTest(t, groupID, model, 3)
	group := &Group{
		ID: groupID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true,
		RateMultiplier: 1.0, ImageRateIndependent: true, ImageRateMultiplier: 1.0,
	}
	apiKey := &APIKey{ID: 10, GroupID: &groupID, Group: group}
	svc := &OpenAIGatewayService{billingService: resolver.billingService, resolver: resolver}
	now := time.Time{}

	// 1. Measured 0-image response with 0 image output tokens -> waived ($0).
	measuredZero, err := svc.calculateOpenAIRecordUsageTokenCostForResult(
		context.Background(),
		&OpenAIForwardResult{Model: model, ImageCount: 0, ImageCountUnmeasured: false},
		apiKey, model, 1.0, now, UsageTokens{InputTokens: 100, OutputTokens: 20}, "", "", nil,
	)
	require.NoError(t, err)
	require.Equal(t, float64(0), measuredZero.TotalCost)

	// 2. Unmeasured path (raw Chat Completions / fallback) with ImageCount==0 MUST NOT waive image billing!
	unmeasured, err := svc.calculateOpenAIRecordUsageTokenCostForResult(
		context.Background(),
		&OpenAIForwardResult{Model: model, ImageCount: 0, ImageCountUnmeasured: true},
		apiKey, model, 1.0, now, UsageTokens{InputTokens: 100, OutputTokens: 20}, "", "", nil,
	)
	require.NoError(t, err)
	require.Greater(t, unmeasured.TotalCost, float64(0), "unmeasured path must not waive BillingModeImage charge")

	// 3. Measured ImageCount==0 but ImageOutputTokens > 0 MUST NOT waive billing!
	withImgToks, err := svc.calculateOpenAIRecordUsageTokenCostForResult(
		context.Background(),
		&OpenAIForwardResult{Model: model, ImageCount: 0, ImageCountUnmeasured: false},
		apiKey, model, 1.0, now, UsageTokens{InputTokens: 100, OutputTokens: 20, ImageOutputTokens: 512}, "", "", nil,
	)
	require.NoError(t, err)
	require.Greater(t, withImgToks.TotalCost, float64(0), "nonzero ImageOutputTokens must not waive BillingModeImage charge")

	// 4. Multi-turn TurnUsages where Turn 0 has largest context (0 image tokens) and Turn 1 has ImageOutputTokens > 0 MUST NOT waive billing!
	multiTurnRes := &OpenAIForwardResult{
		Model:      model,
		ImageCount: 0,
		TurnUsages: []OpenAIUsage{
			{InputTokens: 2000, OutputTokens: 50},
			{InputTokens: 500, OutputTokens: 20, ImageOutputTokens: 512},
		},
	}
	multiTurnCost, err := svc.calculateOpenAIRecordUsageTokenCostForResult(
		context.Background(),
		multiTurnRes,
		apiKey, model, 1.0, now, UsageTokens{InputTokens: 2500, OutputTokens: 70, ImageOutputTokens: 512}, "", "", nil,
	)
	require.NoError(t, err)
	require.Greater(t, multiTurnCost.TotalCost, float64(0), "multi-turn nonzero ImageOutputTokens must not waive BillingModeImage charge")
}

func TestV0233WaveA_WSPassthroughImageTrackerPerTurnAndTotal(t *testing.T) {
	tracker := newOpenAIWSPassthroughImageTracker()
	tracker.Observe(coderws.MessageText, []byte(`{"type":"response.output_item.done","item":{"id":"img_t1","type":"image_generation_call","status":"completed","size":"1024x1024","result":"AAA"}}`))
	c1, s1 := tracker.CompleteTurn()
	require.Equal(t, 1, c1)
	require.Equal(t, []string{"1024x1024"}, s1)

	// Turn 2 with no images
	c2, s2 := tracker.CompleteTurn()
	require.Equal(t, 0, c2)
	require.Empty(t, s2)

	// Turn 3 with image + unfinished flush on Finish()
	tracker.Observe(coderws.MessageText, []byte(`{"type":"response.output_item.done","item":{"id":"img_t3","type":"image_generation_call","status":"completed","size":"1536x1024","result":"BBB"}}`))
	totalCount, totalSizes := tracker.Finish()
	require.Equal(t, 2, totalCount)
	require.Equal(t, []string{"1024x1024", "1536x1024"}, totalSizes)
}

func TestV0233WaveA_Gemini4HydrogenAndThinkingTierAliases(t *testing.T) {
	for _, m := range []string{
		"gemini-4-hydrogen",
		"gemini-4-hydrogen-minimal",
		"gemini-4-hydrogen-low",
		"gemini-4-hydrogen-medium",
		"gemini-4-hydrogen-high",
		"gemini-4-hydrogen-xhigh",
		"gemini-4-hydrogen-max",
		"gemini-4-hydrogen-sonar",
		"models/gemini-4-hydrogen-xhigh",
	} {
		require.True(t, isGemini4HydrogenModel(m), "expected %s to match gemini-4-hydrogen", m)
	}
	require.Equal(t, "gemini-4-argon", normalizeGeminiThinkingTierAlias("gemini-4-argon-xhigh"))
	require.Equal(t, "gemini-4-carbon", normalizeGeminiThinkingTierAlias("gemini-4-carbon-minimal"))
	require.Equal(t, "gemini-3.8-flash", normalizeGeminiThinkingTierAlias("gemini-3.8-flash-max"))
}

func TestV0233WaveA_WSBridgeNextHistoryConsumesCompactionTrigger(t *testing.T) {
	msg1 := json.RawMessage(`{"type":"message","role":"user","content":"hi"}`)
	trigger := json.RawMessage(`{"type":"compaction_trigger"}`)
	compacted := json.RawMessage(`{"type":"compaction","encrypted_content":"enc_window_1"}`)
	cfgUpdate := json.RawMessage(`{"type":"configuration_update","model":"gpt-5.4"}`)

	// Case 1: Compaction succeeded -> both replay paths reset to compacted window + trailing updates (no trigger replayed).
	replay, failover := openAIWSBridgeNextHistory(
		PlatformOpenAI,
		[]json.RawMessage{msg1, trigger},
		[]json.RawMessage{msg1, trigger},
		&OpenAIForwardResult{
			wsReplayInput:                []json.RawMessage{compacted, cfgUpdate},
			wsAccountFailoverReplayInput: []json.RawMessage{compacted, cfgUpdate},
		},
	)
	require.Len(t, replay, 2)
	require.JSONEq(t, string(compacted), string(replay[0]))
	require.JSONEq(t, string(cfgUpdate), string(replay[1]))
	require.Equal(t, replay, failover)

	// Case 2: Compaction returned no encrypted compaction item -> drop one-shot trigger without losing prior context.
	assistantMsg := json.RawMessage(`{"type":"message","role":"assistant","content":"ok"}`)
	replay2, failover2 := openAIWSBridgeNextHistory(
		PlatformOpenAI,
		[]json.RawMessage{msg1, trigger},
		[]json.RawMessage{msg1, trigger},
		&OpenAIForwardResult{
			wsReplayInput:                []json.RawMessage{assistantMsg},
			wsAccountFailoverReplayInput: []json.RawMessage{assistantMsg},
		},
	)
	require.Len(t, replay2, 2)
	require.JSONEq(t, string(msg1), string(replay2[0]))
	require.JSONEq(t, string(assistantMsg), string(replay2[1]))
	require.Equal(t, replay2, failover2)

	// Case 3: nil result must not panic and returns inputs untouched.
	replayNil, failoverNil := openAIWSBridgeNextHistory(PlatformOpenAI, []json.RawMessage{msg1}, []json.RawMessage{msg1}, nil)
	require.Len(t, replayNil, 1)
	require.Len(t, failoverNil, 1)
}

func TestV0233WaveA_OpenAIThresholdCandidatesHonorAutoPauseDisableFlags(t *testing.T) {
	now := time.Now().UTC()
	future5h := now.Add(2 * time.Hour).Format(time.RFC3339)
	future7d := now.Add(48 * time.Hour).Format(time.RFC3339)
	baseExtra := func(disable5h, disable7d bool) map[string]any {
		return map[string]any{
			"codex_5h_used_percent":  95.0,
			"codex_5h_reset_at":      future5h,
			"codex_7d_used_percent":  95.0,
			"codex_7d_reset_at":      future7d,
			"auto_pause_5h_disabled": disable5h,
			"auto_pause_7d_disabled": disable7d,
		}
	}

	accBoth := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: baseExtra(false, false)}
	require.Len(t, openAIThresholdCandidates(accBoth, now), 2)

	accNo5h := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: baseExtra(true, false)}
	cands5h := openAIThresholdCandidates(accNo5h, now)
	require.Len(t, cands5h, 1)
	require.Equal(t, "7d", cands5h[0].window)

	accNo7d := &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: baseExtra(false, true)}
	cands7d := openAIThresholdCandidates(accNo7d, now)
	require.Len(t, cands7d, 1)
	require.Equal(t, "5h", cands7d[0].window)

	accNone := &Account{ID: 4, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: baseExtra(true, true)}
	require.Empty(t, openAIThresholdCandidates(accNone, now))
}

func TestV0233WaveA_OpenAIForceProbeCooldownAndRelease(t *testing.T) {
	svc := &AccountUsageService{cache: NewUsageCache()}
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	require.True(t, svc.shouldProbeOpenAICodexSnapshot(42, t0, true))
	// Within 30s cooldown, second force probe is suppressed.
	require.False(t, svc.shouldProbeOpenAICodexSnapshot(42, t0.Add(15*time.Second), true))
	// After 30s cooldown, force probe is allowed again.
	t1 := t0.Add(31 * time.Second)
	require.True(t, svc.shouldProbeOpenAICodexSnapshot(42, t1, true))
	// Releasing cooldown on a failed probe immediately allows retry.
	svc.releaseOpenAIForceProbeCooldown(42, t1)
	require.True(t, svc.shouldProbeOpenAICodexSnapshot(42, t1.Add(1*time.Second), true))
	// Normal (non-force) probe remains throttled by 10m openAIProbeCacheTTL.
	require.False(t, svc.shouldProbeOpenAICodexSnapshot(42, t1.Add(2*time.Minute), false))
}
