package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCanonicalRequestedReasoningEffort(t *testing.T) {
	t.Parallel()

	max := CanonicalRequestedReasoningEffort(nil, []byte(`{"model":"gpt-5.4","reasoning":{"effort":"MAX"}}`), "gpt-5.4")
	require.NotNil(t, max)
	require.Equal(t, "max", *max)

	fromSuffix := CanonicalRequestedReasoningEffort(nil, []byte(`{"model":"gpt-5.4-max"}`), "gpt-5.4-max")
	require.NotNil(t, fromSuffix)
	require.Equal(t, "max", *fromSuffix)

	claude := CanonicalRequestedReasoningEffort(nil, []byte(`{"model":"claude-sonnet-4","output_config":{"effort":"high"}}`))
	require.NotNil(t, claude)
	require.Equal(t, "high", *claude)

	require.Nil(t, CanonicalRequestedReasoningEffort(nil, []byte(`{"model":"gpt-5.4"}`), "gpt-5.4"))

	// GPT-6.3 Persistent mode: Codex CLI wire value ("disabled") and public API
	// reasoning.experimental.persistent record as "persistent"; non-GPT-6.3
	// models ignore both.
	for _, body := range []string{
		`{"model":"gpt-6.3-astra","reasoning":{"effort":"disabled"}}`,
		`{"model":"gpt-6.3-astra-2026-12-11","reasoning_effort":"DISABLED"}`,
		`{"model":"gpt-6.3-astra","tools":[{"type":"clock"}],"reasoning":{"summary":"auto","experimental":{"persistent":{"deadline":"24h"}}}}`,
	} {
		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(body), &parsed))
		got := CanonicalRequestedReasoningEffort(nil, []byte(body))
		require.NotNil(t, got, body)
		require.Equal(t, "persistent", *got, body)
		gotMap := CanonicalRequestedReasoningEffortFromReqBody(parsed)
		require.NotNil(t, gotMap, body)
		require.Equal(t, "persistent", *gotMap, body)
	}
	require.Nil(t, CanonicalRequestedReasoningEffort(nil, []byte(`{"model":"gpt-6.2-astra","reasoning":{"effort":"disabled"}}`)))
	require.Nil(t, CanonicalRequestedReasoningEffort(nil, []byte(`{"model":"gpt-6.2-astra","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`)))
	// Anthropic output_config.effort="disabled" is not an OpenAI persistent wire value.
	require.Nil(t, CanonicalRequestedReasoningEffort(nil, []byte(`{"model":"gpt-6.3-astra","output_config":{"effort":"disabled"}}`)))

	// Mixed top-level effort + experimental.persistent aligns with policy priority:
	// GPT-6.3 treats experimental.persistent as persistent unless configuration_update overrides it.
	mixedBody := []byte(`{"model":"gpt-6.3-astra","output_config":{"effort":"low"},"reasoning":{"effort":"low","experimental":{"persistent":{"deadline":"24h"}}}}`)
	mixedReq := CanonicalRequestedReasoningEffort(nil, mixedBody)
	require.NotNil(t, mixedReq)
	require.Equal(t, "persistent", *mixedReq)
	mixedFwd := extractOpenAIReasoningEffortFromView(newOpenAIRequestView(mixedBody), "gpt-6.3-astra")
	require.NotNil(t, mixedFwd)
	require.Equal(t, "persistent", *mixedFwd)

	// Flat reasoning_effort="disabled" on ExtractResponsesReasoningEffortFromBody
	flatResp := ExtractResponsesReasoningEffortFromBody([]byte(`{"model":"gpt-6.3-astra","reasoning_effort":"disabled"}`), "gpt-6.3-astra")
	require.NotNil(t, flatResp)
	require.Equal(t, "persistent", *flatResp)

	// ResolveRequestedReasoningEffort never derives model suffixes from admin-mapped target models.
	require.Nil(t, ResolveRequestedReasoningEffort([]byte(`{"type":"response.create","model":"public","input":"hi"}`), "public", "gpt-5.4-max"))
	require.Nil(t, ResolveRequestedReasoningEffort([]byte(`{"type":"response.create","model":"gpt-5.4-max","input":"hi"}`), "public", "gpt-5.4-max"))
	wsPersistent := ResolveRequestedReasoningEffort([]byte(`{"type":"response.create","model":"public","reasoning":{"effort":"disabled"}}`), "public", "gpt-6.3-astra")
	require.NotNil(t, wsPersistent)
	require.Equal(t, "persistent", *wsPersistent)
}

func TestForwardedReasoningEffortPersistentModes(t *testing.T) {
	t.Parallel()

	const astra = "gpt-6.3-astra"
	for _, bodyStr := range []string{
		`{"model":"gpt-6.3-astra","reasoning":{"effort":"disabled"}}`,
		`{"model":"gpt-6.3-astra","tools":[{"type":"clock"}],"reasoning":{"summary":"auto","experimental":{"persistent":{"deadline":"24h"}}}}`,
	} {
		body := []byte(bodyStr)
		var parsed map[string]any
		require.NoError(t, json.Unmarshal(body, &parsed))
		for _, got := range []*string{
			extractOpenAIReasoningEffortFromView(newOpenAIRequestView(body), astra),
			extractOpenAIReasoningEffortFromBody(nil, body, astra),
			extractOpenAIReasoningEffort(parsed, astra),
			ExtractResponsesReasoningEffortFromBody(body, astra),
		} {
			require.NotNil(t, got, bodyStr)
			require.Equal(t, "persistent", *got, bodyStr)
		}
	}
	ccPersistent := extractCCReasoningEffortFromBody([]byte(`{"model":"gpt-6.3-astra","reasoning_effort":"disabled"}`), astra)
	require.NotNil(t, ccPersistent)
	require.Equal(t, "persistent", *ccPersistent)
	require.Nil(t, extractOpenAIReasoningEffortFromBody(nil, []byte(`{"model":"gpt-6.2-astra","reasoning":{"effort":"disabled"}}`), "gpt-6.2-astra"))
	require.Nil(t, extractOpenAIReasoningEffortFromBody(nil, []byte(`{"model":"gpt-6.2-astra","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`), "gpt-6.2-astra"))
}

func TestRequestedReasoningEffortContext(t *testing.T) {
	t.Parallel()

	require.Nil(t, RequestedReasoningEffortFromContext(context.Background()))
	ctx := WithRequestedReasoningEffort(context.Background(), " max ")
	got := RequestedReasoningEffortFromContext(ctx)
	require.NotNil(t, got)
	require.Equal(t, "max", *got)

	pendingCtx := WithPendingPersistentReasoningEffort(context.Background())
	require.Nil(t, RequestedReasoningEffortFromContext(pendingCtx))
	require.Nil(t, RequestedReasoningEffortFromContextForModels(pendingCtx, "gpt-6.2-astra", "public"))
	// Effective upstream model (first non-empty) wins over intermediate channel-mapped model.
	require.Nil(t, RequestedReasoningEffortFromContextForModels(pendingCtx, "gpt-6.2-astra", "gpt-6.2-astra", "gpt-6.3-astra"))
	resolved := RequestedReasoningEffortFromContextForModels(pendingCtx, "gpt-6.3-astra", "public")
	require.NotNil(t, resolved)
	require.Equal(t, "persistent", *resolved)

	// Pending persistent overrides fallback fixed effort on GPT-6.3, but falls back on non-GPT-6.3.
	mixedPendingCtx := WithPendingPersistentReasoningEffort(WithRequestedReasoningEffort(context.Background(), "low"))
	resolvedMixed63 := RequestedReasoningEffortFromContextForModels(mixedPendingCtx, "gpt-6.3-astra", "public")
	require.NotNil(t, resolvedMixed63)
	require.Equal(t, "persistent", *resolvedMixed63)
	resolvedMixed62 := RequestedReasoningEffortFromContextForModels(mixedPendingCtx, "gpt-6.2-astra", "public")
	require.NotNil(t, resolvedMixed62)
	require.Equal(t, "low", *resolvedMixed62)

	require.True(t, ReasoningEffortValuesEqual("persistent", "Persistent"))
	require.True(t, ReasoningEffortValuesEqual("x-high", "xhigh"))
	require.False(t, ReasoningEffortValuesEqual("none", "persistent"))
	require.False(t, ReasoningEffortValuesEqual("persistent", "high"))
}

func TestNormalizeMaxReasoningEffort(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "separator", in: "x-high", want: "xhigh"},
		{name: "max is distinct", in: "max", want: "max"},
		{name: "none is unsupported", in: "none", want: ""},
		{name: "invalid", in: "banana", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, NormalizeMaxReasoningEffort(tt.in))
		})
	}
}

func TestNormalizeReasoningEffortMappings(t *testing.T) {
	t.Run("canonicalizes fixed OpenAI values", func(t *testing.T) {
		for _, platform := range []string{PlatformOpenAI, PlatformComposite} {
			got, err := NormalizeReasoningEffortMappings(platform, []ReasoningEffortMapping{
				{From: " MAX ", To: " x-high "},
				{From: "minimal", To: "high"},
			})
			require.NoError(t, err)
			require.Equal(t, []ReasoningEffortMapping{
				{From: "max", To: "xhigh"},
				{From: "minimal", To: "high"},
			}, got)
		}
	})

	t.Run("rejects empty values", func(t *testing.T) {
		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{{From: "max"}})
		require.ErrorContains(t, err, "empty or unknown")
	})

	t.Run("rejects duplicate sources case insensitively", func(t *testing.T) {
		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "max", To: "xhigh"},
			{From: " MAX ", To: "high"},
		})
		require.ErrorContains(t, err, "duplicate")
	})

	t.Run("allows same source across different model scopes", func(t *testing.T) {
		got, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "max", To: "low", MatchType: "prefix", Model: " gpt "},
			{From: "max", To: "medium", MatchType: "exact", Model: "GPT-5.4"},
			{From: "max", To: "high"},
		})
		require.NoError(t, err)
		require.Equal(t, []ReasoningEffortMapping{
			{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt"},
			{From: "max", To: "medium", MatchType: domain.ReasoningEffortMatchExact, Model: "GPT-5.4"},
			{From: "max", To: "high"},
		}, got)
	})

	t.Run("defaults missing match type to exact when model is set", func(t *testing.T) {
		got, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "max", To: "low", Model: "gpt-5.4"},
		})
		require.NoError(t, err)
		require.Equal(t, []ReasoningEffortMapping{
			{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5.4"},
		}, got)
	})

	t.Run("empty type and model collapse to a global mapping", func(t *testing.T) {
		got, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "max", To: "low", MatchType: "prefix"},
			{From: "high", To: "low", MatchType: "suffix"},
		})
		require.NoError(t, err)
		require.Equal(t, []ReasoningEffortMapping{
			{From: "max", To: "low"},
			{From: "high", To: "low"},
		}, got)
	})

	t.Run("canonicalizes suffix match", func(t *testing.T) {
		got, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "max", To: "low", MatchType: " SUFFIX ", Model: " mini "},
		})
		require.NoError(t, err)
		require.Equal(t, []ReasoningEffortMapping{
			{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchSuffix, Model: "mini"},
		}, got)
	})

	t.Run("rejects invalid match type", func(t *testing.T) {
		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "max", To: "low", MatchType: "wildcard", Model: "gpt"},
		})
		require.ErrorContains(t, err, "invalid match_type")
	})

	t.Run("rejects duplicate source within the same model scope", func(t *testing.T) {
		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "max", To: "low", MatchType: "prefix", Model: "gpt"},
			{From: "MAX", To: "high", MatchType: "PREFIX", Model: " GPT "},
		})
		require.ErrorContains(t, err, "duplicate")
		require.ErrorContains(t, err, "gpt")
	})

	t.Run("rejects mappings for non supported platforms and invalid source values", func(t *testing.T) {
		for _, platform := range []string{PlatformGemini, PlatformAntigravity, PlatformGrok} {
			_, err := NormalizeReasoningEffortMappings(platform, []ReasoningEffortMapping{{From: "low", To: "high"}})
			require.ErrorContains(t, err, "only supported for platforms")
		}

		for _, invalidFrom := range []string{"bad value", "bad/value", "bad*value", "超高", "a@b"} {
			_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{{From: invalidFrom, To: "high"}})
			require.ErrorContains(t, err, "empty or unknown")
		}

		tooLong := strings.Repeat("a", maxReasoningEffortValueLen+1)
		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{{From: tooLong, To: "high"}})
		require.ErrorContains(t, err, "cannot exceed 64 characters")
	})

	t.Run("allows custom source values, unknown fallback, and remove target", func(t *testing.T) {
		for _, platform := range []string{PlatformOpenAI, PlatformComposite, PlatformAnthropic} {
			got, err := NormalizeReasoningEffortMappings(platform, []ReasoningEffortMapping{
				{From: " ULTRA ", To: "max"},
				{From: "DISABLED", To: "low"},
				{From: " off ", To: " REMOVE "},
				{From: "custom_level-2.0", To: "high"},
				{From: " UNKNOWN ", To: "low"},
				{From: " * ", To: "remove", MatchType: "prefix", Model: "gpt-5"},
			})
			require.NoError(t, err)
			require.Equal(t, []ReasoningEffortMapping{
				{From: "ultra", To: "max"},
				{From: "disabled", To: "low"},
				{From: "off", To: ReasoningEffortMappingRemove},
				{From: "custom_level-2.0", To: "high"},
				{From: ReasoningEffortSourceUnknown, To: "low"},
				{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingRemove, MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt-5"},
			}, got)
		}

		// unknown and * in the same scope collide as duplicate "*"
		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "unknown", To: "low"},
			{From: "*", To: "remove"},
		})
		require.ErrorContains(t, err, "duplicate")

		// custom max-length boundary (64 chars) is accepted
		exactLen := strings.Repeat("a", maxReasoningEffortValueLen)
		got, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{{From: exactLen, To: "low"}})
		require.NoError(t, err)
		require.Equal(t, []ReasoningEffortMapping{{From: exactLen, To: "low"}}, got)

		// unsupported platform still rejects custom source / remove target
		_, err = NormalizeReasoningEffortMappings(PlatformGemini, []ReasoningEffortMapping{{From: "ultra", To: "remove"}})
		require.ErrorContains(t, err, "only supported for platforms")
	})

	t.Run("allows none only as a source for OpenAI routes", func(t *testing.T) {
		for _, platform := range []string{PlatformOpenAI, PlatformComposite} {
			got, err := NormalizeReasoningEffortMappings(platform, []ReasoningEffortMapping{{From: " NONE ", To: "low"}})
			require.NoError(t, err)
			require.Equal(t, []ReasoningEffortMapping{{From: "none", To: "low"}}, got)
		}

		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{{From: "low", To: "none"}})
		require.ErrorContains(t, err, "empty or unknown")
	})

	t.Run("allows deny as a mapping target", func(t *testing.T) {
		for _, platform := range []string{PlatformOpenAI, PlatformComposite, PlatformAnthropic} {
			got, err := NormalizeReasoningEffortMappings(platform, []ReasoningEffortMapping{{From: " XHIGH ", To: " DENY "}})
			require.NoError(t, err)
			require.Equal(t, []ReasoningEffortMapping{{From: "xhigh", To: ReasoningEffortMappingDeny}}, got)
		}

		got, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{
			{From: "none", To: "deny"},
			{From: "max", To: "deny", MatchType: "prefix", Model: "gpt"},
		})
		require.NoError(t, err)
		require.Equal(t, []ReasoningEffortMapping{
			{From: "none", To: ReasoningEffortMappingDeny},
			{From: "max", To: ReasoningEffortMappingDeny, MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt"},
		}, got)

		_, err = NormalizeReasoningEffortMappings(PlatformGemini, []ReasoningEffortMapping{{From: "high", To: "deny"}})
		require.ErrorContains(t, err, "only supported for platforms")
	})

	t.Run("supports Anthropic values and allows non-Anthropic sources while rejecting minimal target", func(t *testing.T) {
		got, err := NormalizeReasoningEffortMappings(PlatformAnthropic, []ReasoningEffortMapping{
			{From: " MAX ", To: " x-high "},
			{From: "minimal", To: "low"},
			{From: "none", To: "low"},
			{From: "ultra", To: "max"},
			{From: "unknown", To: "remove"},
		})
		require.NoError(t, err)
		require.Equal(t, []ReasoningEffortMapping{
			{From: "max", To: "xhigh"},
			{From: "minimal", To: "low"},
			{From: "none", To: "low"},
			{From: "ultra", To: "max"},
			{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingRemove},
		}, got)

		_, err = NormalizeReasoningEffortMappings(PlatformAnthropic, []ReasoningEffortMapping{{From: "high", To: "minimal"}})
		require.ErrorContains(t, err, "not supported for platform \"anthropic\"")
	})
}

func TestNormalizeMaxReasoningEffortForPlatform(t *testing.T) {
	value, err := normalizeMaxReasoningEffortForPlatform(PlatformOpenAI, "max")
	require.NoError(t, err)
	require.Equal(t, "max", value)
	value, err = normalizeMaxReasoningEffortForPlatform(PlatformComposite, "max")
	require.NoError(t, err)
	require.Equal(t, "max", value)

	value, err = normalizeMaxReasoningEffortForPlatform(PlatformAnthropic, "xhigh")
	require.NoError(t, err)
	require.Equal(t, "xhigh", value)
	_, err = normalizeMaxReasoningEffortForPlatform(PlatformAnthropic, "minimal")
	require.ErrorContains(t, err, "not supported")

	for _, platform := range []string{PlatformGemini, PlatformAntigravity, PlatformGrok} {
		_, err = normalizeMaxReasoningEffortForPlatform(platform, "low")
		require.ErrorContains(t, err, "only supported for platforms")
	}

	_, err = normalizeMaxReasoningEffortForPlatform(PlatformOpenAI, "none")
	require.ErrorContains(t, err, "not supported")
}

func TestNormalizeMaxReasoningEffortOverLimit(t *testing.T) {
	require.Equal(t, ReasoningEffortOverLimitDowngrade, NormalizeMaxReasoningEffortOverLimit(""))
	require.Equal(t, ReasoningEffortOverLimitDowngrade, NormalizeMaxReasoningEffortOverLimit(" downgrade "))
	require.Equal(t, ReasoningEffortOverLimitDeny, NormalizeMaxReasoningEffortOverLimit("DENY"))
	require.Empty(t, NormalizeMaxReasoningEffortOverLimit("block"))
}

func TestNormalizeMaxReasoningEffortOverLimitForPlatform(t *testing.T) {
	value, err := normalizeMaxReasoningEffortOverLimitForPlatform(PlatformOpenAI, "")
	require.NoError(t, err)
	require.Equal(t, ReasoningEffortOverLimitDowngrade, value)

	value, err = normalizeMaxReasoningEffortOverLimitForPlatform(PlatformComposite, "deny")
	require.NoError(t, err)
	require.Equal(t, ReasoningEffortOverLimitDeny, value)

	value, err = normalizeMaxReasoningEffortOverLimitForPlatform(PlatformAnthropic, "")
	require.NoError(t, err)
	require.Equal(t, ReasoningEffortOverLimitDowngrade, value)

	value, err = normalizeMaxReasoningEffortOverLimitForPlatform(PlatformAnthropic, "deny")
	require.NoError(t, err)
	require.Equal(t, ReasoningEffortOverLimitDeny, value)

	_, err = normalizeMaxReasoningEffortOverLimitForPlatform(PlatformOpenAI, "block")
	require.ErrorContains(t, err, "not supported")
}

func TestOpenAIReasoningEffortPolicyContext(t *testing.T) {
	body := []byte(`{"reasoning":{"effort":"max"}}`)

	unbound, changed, err := ApplyOpenAIReasoningEffortPolicyFromContext(context.Background(), body)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, body, unbound)

	mappings := []ReasoningEffortMapping{{From: "max", To: "xhigh"}}
	ctx := WithOpenAIReasoningEffortPolicy(context.Background(), "medium", mappings, "")
	mappings[0].To = "low"
	got, changed, err := ApplyOpenAIReasoningEffortPolicyFromContext(ctx, body)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "medium", gjson.GetBytes(got, "reasoning.effort").String())

	denyCtx := WithOpenAIReasoningEffortPolicy(context.Background(), "medium", nil, ReasoningEffortOverLimitDeny)
	_, _, err = ApplyOpenAIReasoningEffortPolicyFromContext(denyCtx, body)
	require.Error(t, err)
	var overLimit *ReasoningEffortOverLimitError
	require.ErrorAs(t, err, &overLimit)
	require.Equal(t, "max", overLimit.Requested)
	require.Equal(t, "medium", overLimit.Max)
}

func TestApplyOpenAIReasoningEffortPolicy(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		max         string
		overLimit   string
		mappings    []ReasoningEffortMapping
		path        string
		want        string
		changed     bool
		deny        bool
		mappingDeny bool
	}{
		{name: "nested caps high", body: `{"reasoning":{"effort":"xhigh"}}`, max: "medium", path: "reasoning.effort", want: "medium", changed: true},
		{name: "flat caps high", body: `{"reasoning_effort":"high"}`, max: "low", path: "reasoning_effort", want: "low", changed: true},
		{name: "Anthropic output config caps max", body: `{"output_config":{"effort":"max"}}`, max: "xhigh", path: "output_config.effort", want: "xhigh", changed: true},
		{name: "Anthropic output config maps before cap", body: `{"output_config":{"effort":"max"}}`, max: "high", mappings: []ReasoningEffortMapping{{From: "max", To: "xhigh"}}, path: "output_config.effort", want: "high", changed: true},
		{name: "does not raise omitted", body: `{"model":"gpt-5"}`, max: "low", path: "reasoning_effort", want: "", changed: false},
		{name: "keeps lower value", body: `{"reasoning_effort":"low"}`, max: "high", path: "reasoning_effort", want: "low", changed: false},
		{name: "normalizes request alias", body: `{"reasoning_effort":"x-high"}`, max: "xhigh", path: "reasoning_effort", want: "xhigh", changed: true},
		{name: "caps max below its distinct rank", body: `{"reasoning_effort":"max"}`, max: "xhigh", path: "reasoning_effort", want: "xhigh", changed: true},
		{name: "keeps xhigh below max", body: `{"reasoning_effort":"xhigh"}`, max: "max", path: "reasoning_effort", want: "xhigh", changed: false},
		{name: "ignores stale none ceiling", body: `{"reasoning_effort":"high"}`, max: "none", path: "reasoning_effort", want: "high", changed: false},
		{name: "caps both shapes", body: `{"reasoning":{"effort":"high"},"reasoning_effort":"xhigh"}`, max: "low", path: "reasoning.effort", want: "low", changed: true},
		{name: "maps before cap", body: `{"reasoning":{"effort":"MAX"}}`, max: "medium", mappings: []ReasoningEffortMapping{{From: "max", To: "xhigh"}}, path: "reasoning.effort", want: "medium", changed: true},
		{name: "does not chain mappings", body: `{"reasoning_effort":"max"}`, mappings: []ReasoningEffortMapping{{From: "max", To: "xhigh"}, {From: "xhigh", To: "low"}}, path: "reasoning_effort", want: "xhigh", changed: true},
		{name: "maps nested none", body: `{"reasoning":{"effort":"none"}}`, mappings: []ReasoningEffortMapping{{From: "none", To: "low"}}, path: "reasoning.effort", want: "low", changed: true},
		{name: "maps flat none", body: `{"reasoning_effort":"none"}`, mappings: []ReasoningEffortMapping{{From: "none", To: "low"}}, path: "reasoning_effort", want: "low", changed: true},
		{name: "none mapping runs before cap", body: `{"reasoning_effort":"none"}`, max: "low", mappings: []ReasoningEffortMapping{{From: "none", To: "high"}}, path: "reasoning_effort", want: "low", changed: true},
		{name: "keeps none byte for byte without mappings", body: `{ "reasoning_effort": " none " }`, max: "low", path: "reasoning_effort", want: " none ", changed: false},
		{name: "keeps none byte for byte when scope does not match", body: `{ "model":"o3", "reasoning_effort":"none" }`, mappings: []ReasoningEffortMapping{{From: "none", To: "low", MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5"}}, path: "reasoning_effort", want: "none", changed: false},
		{name: "exact scope maps none", body: `{"model":"gpt-5","reasoning_effort":"none"}`, mappings: []ReasoningEffortMapping{{From: "none", To: "low", MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5"}}, path: "reasoning_effort", want: "low", changed: true},
		{name: "prefix scope maps none", body: `{"model":"gpt-5-mini","reasoning_effort":"none"}`, mappings: []ReasoningEffortMapping{{From: "none", To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt-5"}}, path: "reasoning_effort", want: "low", changed: true},
		{name: "suffix scope maps none", body: `{"model":"gpt-5-mini","reasoning_effort":"none"}`, mappings: []ReasoningEffortMapping{{From: "none", To: "low", MatchType: domain.ReasoningEffortMatchSuffix, Model: "mini"}}, path: "reasoning_effort", want: "low", changed: true},
		{name: "global scope maps none", body: `{"model":"o3","reasoning_effort":"none"}`, mappings: []ReasoningEffortMapping{{From: "none", To: "low"}}, path: "reasoning_effort", want: "low", changed: true},
		{name: "keeps unknown without mapping", body: `{"reasoning_effort":"future"}`, max: "low", path: "reasoning_effort", want: "future", changed: false},
		{name: "keeps non string value", body: `{"reasoning_effort":{"level":"high"}}`, max: "low", path: "reasoning_effort.level", want: "high", changed: false},
		{
			name:     "prefix mapping applies to matching model",
			body:     `{"model":"gpt-5.4","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt"}},
			path:     "reasoning_effort",
			want:     "low",
			changed:  true,
		},
		{
			name:     "prefix mapping skips non matching model",
			body:     `{"model":"o3","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt"}},
			path:     "reasoning_effort",
			want:     "max",
			changed:  false,
		},
		{
			name: "exact mapping beats prefix",
			body: `{"model":"gpt-5.4","reasoning":{"effort":"max"}}`,
			mappings: []ReasoningEffortMapping{
				{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt"},
				{From: "max", To: "medium", MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5.4"},
			},
			path:    "reasoning.effort",
			want:    "medium",
			changed: true,
		},
		{
			name: "longer prefix beats shorter prefix",
			body: `{"model":"gpt-5.4","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{
				{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt"},
				{From: "max", To: "high", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt-5"},
			},
			path:    "reasoning_effort",
			want:    "high",
			changed: true,
		},
		{
			name: "falls back to global mapping when no model scope hits",
			body: `{"model":"o3","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{
				{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt"},
				{From: "max", To: "medium"},
			},
			path:    "reasoning_effort",
			want:    "medium",
			changed: true,
		},
		{
			name: "model scoped mapping still respects ceiling",
			body: `{"model":"gpt-5.4","reasoning":{"effort":"max"}}`,
			max:  "medium",
			mappings: []ReasoningEffortMapping{
				{From: "max", To: "xhigh", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt"},
			},
			path:    "reasoning.effort",
			want:    "medium",
			changed: true,
		},
		{
			name:     "model match is case insensitive",
			body:     `{"model":"GPT-5.4","reasoning_effort":"MAX"}`,
			mappings: []ReasoningEffortMapping{{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5.4"}},
			path:     "reasoning_effort",
			want:     "low",
			changed:  true,
		},
		{
			name:     "suffix mapping applies to matching model",
			body:     `{"model":"gpt-5.4-mini","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchSuffix, Model: "mini"}},
			path:     "reasoning_effort",
			want:     "low",
			changed:  true,
		},
		{
			name:     "suffix mapping skips non matching model",
			body:     `{"model":"gpt-5.4","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchSuffix, Model: "mini"}},
			path:     "reasoning_effort",
			want:     "max",
			changed:  false,
		},
		{
			name: "exact mapping beats suffix",
			body: `{"model":"gpt-5.4-mini","reasoning":{"effort":"max"}}`,
			mappings: []ReasoningEffortMapping{
				{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchSuffix, Model: "mini"},
				{From: "max", To: "medium", MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5.4-mini"},
			},
			path:    "reasoning.effort",
			want:    "medium",
			changed: true,
		},
		{
			name: "longer suffix beats shorter suffix",
			body: `{"model":"gpt-5.4-mini","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{
				{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchSuffix, Model: "i"},
				{From: "max", To: "high", MatchType: domain.ReasoningEffortMatchSuffix, Model: "mini"},
			},
			path:    "reasoning_effort",
			want:    "high",
			changed: true,
		},
		{
			name: "longer affix beats the other affix",
			body: `{"model":"gpt-5.4-mini","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{
				{From: "max", To: "low", MatchType: domain.ReasoningEffortMatchSuffix, Model: "mini"},
				{From: "max", To: "high", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt-5.4"},
			},
			path:    "reasoning_effort",
			want:    "high",
			changed: true,
		},
		{
			name:     "empty type and model apply to every model",
			body:     `{"model":"o3","reasoning_effort":"max"}`,
			mappings: []ReasoningEffortMapping{{From: "max", To: "low"}},
			path:     "reasoning_effort",
			want:     "low",
			changed:  true,
		},
		{name: "deny rejects over ceiling", body: `{"reasoning_effort":"high"}`, max: "low", overLimit: ReasoningEffortOverLimitDeny, path: "reasoning_effort", want: "high", deny: true},
		{name: "deny keeps value at ceiling", body: `{"reasoning_effort":"low"}`, max: "low", overLimit: ReasoningEffortOverLimitDeny, path: "reasoning_effort", want: "low"},
		{name: "deny after mapping still over ceiling", body: `{"reasoning":{"effort":"max"}}`, max: "medium", overLimit: ReasoningEffortOverLimitDeny, mappings: []ReasoningEffortMapping{{From: "max", To: "xhigh"}}, path: "reasoning.effort", want: "max", deny: true},
		{name: "deny allows mapping under ceiling", body: `{"reasoning":{"effort":"max"}}`, max: "medium", overLimit: ReasoningEffortOverLimitDeny, mappings: []ReasoningEffortMapping{{From: "max", To: "low"}}, path: "reasoning.effort", want: "low", changed: true},
		{name: "deny ignored without ceiling", body: `{"reasoning_effort":"high"}`, overLimit: ReasoningEffortOverLimitDeny, path: "reasoning_effort", want: "high"},
		{name: "mapping deny rejects matching nested effort", body: `{"reasoning":{"effort":"xhigh"}}`, mappings: []ReasoningEffortMapping{{From: "xhigh", To: ReasoningEffortMappingDeny}}, path: "reasoning.effort", want: "xhigh", mappingDeny: true},
		{name: "mapping deny rejects matching flat effort", body: `{"reasoning_effort":"X-HIGH"}`, mappings: []ReasoningEffortMapping{{From: "xhigh", To: " DENY "}}, path: "reasoning_effort", want: "X-HIGH", mappingDeny: true},
		{name: "mapping deny rejects Anthropic output config", body: `{"output_config":{"effort":"max"}}`, mappings: []ReasoningEffortMapping{{From: "max", To: ReasoningEffortMappingDeny}}, path: "output_config.effort", want: "max", mappingDeny: true},
		{name: "mapping deny rejects none source", body: `{"reasoning_effort":"none"}`, mappings: []ReasoningEffortMapping{{From: "none", To: ReasoningEffortMappingDeny}}, path: "reasoning_effort", want: "none", mappingDeny: true},
		{
			name:        "mapping deny respects model scope",
			body:        `{"model":"gpt-5.6-sol","reasoning":{"effort":"xhigh"}}`,
			mappings:    []ReasoningEffortMapping{{From: "xhigh", To: ReasoningEffortMappingDeny, MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt-5.6-sol"}},
			path:        "reasoning.effort",
			want:        "xhigh",
			mappingDeny: true,
		},
		{
			name:     "mapping deny skips non matching model",
			body:     `{"model":"gpt-5.6-terra","reasoning":{"effort":"xhigh"}}`,
			mappings: []ReasoningEffortMapping{{From: "xhigh", To: ReasoningEffortMappingDeny, MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5.6-sol"}},
			path:     "reasoning.effort",
			want:     "xhigh",
		},
		{
			name:     "mapping deny leaves other efforts unchanged",
			body:     `{"reasoning_effort":"high"}`,
			mappings: []ReasoningEffortMapping{{From: "xhigh", To: ReasoningEffortMappingDeny}},
			path:     "reasoning_effort",
			want:     "high",
		},
		{
			name:        "mapping deny takes precedence over ceiling rewrite",
			body:        `{"reasoning":{"effort":"xhigh"}}`,
			max:         "medium",
			mappings:    []ReasoningEffortMapping{{From: "xhigh", To: ReasoningEffortMappingDeny}},
			path:        "reasoning.effort",
			want:        "xhigh",
			mappingDeny: true,
		},
		{
			name:     "maps custom ultra source to max",
			body:     `{"reasoning_effort":"ultra"}`,
			mappings: []ReasoningEffortMapping{{From: "ultra", To: "max"}},
			path:     "reasoning_effort",
			want:     "max",
			changed:  true,
		},
		{
			name:     "maps uppercase custom ULTRA source case insensitively",
			body:     `{"reasoning":{"effort":" ULTRA "}}`,
			mappings: []ReasoningEffortMapping{{From: "ultra", To: "max"}},
			path:     "reasoning.effort",
			want:     "max",
			changed:  true,
		},
		{
			name:     "maps custom disabled and off sources on non-GPT63 model",
			body:     `{"model":"gpt-5.4","reasoning":{"effort":"disabled"}}`,
			mappings: []ReasoningEffortMapping{{From: "disabled", To: "low"}},
			path:     "reasoning.effort",
			want:     "low",
			changed:  true,
		},
		{
			name:     "maps custom off source on flat reasoning_effort",
			body:     `{"model":"gpt-5.4","reasoning_effort":"OFF"}`,
			mappings: []ReasoningEffortMapping{{From: "off", To: "low"}},
			path:     "reasoning_effort",
			want:     "low",
			changed:  true,
		},
		{
			name:     "custom source mapping still passes max_reasoning_effort downgrade ceiling",
			body:     `{"reasoning_effort":"ultra"}`,
			max:      "high",
			mappings: []ReasoningEffortMapping{{From: "ultra", To: "max"}},
			path:     "reasoning_effort",
			want:     "high",
			changed:  true,
		},
		{
			name:      "custom source mapping still passes max_reasoning_effort deny ceiling",
			body:      `{"reasoning_effort":"ultra"}`,
			max:       "high",
			overLimit: ReasoningEffortOverLimitDeny,
			mappings:  []ReasoningEffortMapping{{From: "ultra", To: "max"}},
			path:      "reasoning_effort",
			want:      "ultra",
			deny:      true,
		},
		{
			name:     "unknown fallback maps unrecognized effort value",
			body:     `{"reasoning_effort":"unknown-effort"}`,
			mappings: []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: "low"}},
			path:     "reasoning_effort",
			want:     "low",
			changed:  true,
		},
		{
			name:     "unknown fallback catches unrecognized value with non-identifier characters",
			body:     `{"reasoning_effort":"super high/v2"}`,
			mappings: []ReasoningEffortMapping{{From: "unknown", To: "medium"}},
			path:     "reasoning_effort",
			want:     "medium",
			changed:  true,
		},
		{
			name:     "unknown fallback does not override recognized enum without explicit mapping",
			body:     `{"reasoning_effort":"high"}`,
			mappings: []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: "low"}},
			path:     "reasoning_effort",
			want:     "high",
			changed:  false,
		},
		{
			name:     "unknown fallback does not override recognized none without explicit mapping",
			body:     `{"reasoning_effort":"none"}`,
			mappings: []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: "low"}},
			path:     "reasoning_effort",
			want:     "none",
			changed:  false,
		},
		{
			name:     "unknown fallback does not override recognized ultra without explicit mapping",
			body:     `{"reasoning_effort":"ultra"}`,
			mappings: []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: "low"}},
			path:     "reasoning_effort",
			want:     "ultra",
			changed:  false,
		},
		{
			name: "explicit custom mapping beats unknown fallback even with more specific fallback scope",
			body: `{"model":"gpt-5.4","reasoning_effort":"hyper"}`,
			mappings: []ReasoningEffortMapping{
				{From: "hyper", To: "max"},
				{From: ReasoningEffortSourceUnknown, To: "low", MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5.4"},
			},
			path:    "reasoning_effort",
			want:    "max",
			changed: true,
		},
		{
			name: "unknown fallback applies when explicit mapping scope does not match model",
			body: `{"model":"gpt-5.4","reasoning_effort":"hyper"}`,
			mappings: []ReasoningEffortMapping{
				{From: "hyper", To: "max", MatchType: domain.ReasoningEffortMatchExact, Model: "o3"},
				{From: ReasoningEffortSourceUnknown, To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt-5"},
			},
			path:    "reasoning_effort",
			want:    "low",
			changed: true,
		},
		{
			name: "unknown fallback preserves exact over prefix over global scope priority",
			body: `{"model":"gpt-5.4","reasoning_effort":"mystery"}`,
			mappings: []ReasoningEffortMapping{
				{From: ReasoningEffortSourceUnknown, To: "low"},
				{From: ReasoningEffortSourceUnknown, To: "medium", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt-5"},
				{From: ReasoningEffortSourceUnknown, To: "high", MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-5.4"},
			},
			path:    "reasoning_effort",
			want:    "high",
			changed: true,
		},
		{
			name:     "unknown fallback result still respects max_reasoning_effort ceiling",
			body:     `{"reasoning_effort":"mystery"}`,
			max:      "medium",
			mappings: []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: "max"}},
			path:     "reasoning_effort",
			want:     "medium",
			changed:  true,
		},
		{
			name:        "unknown fallback deny rejects unrecognized effort",
			body:        `{"reasoning_effort":"mystery"}`,
			mappings:    []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingDeny}},
			path:        "reasoning_effort",
			want:        "mystery",
			mappingDeny: true,
		},
		{
			name:     "unknown fallback does not inject when effort is omitted",
			body:     `{"model":"gpt-5.4"}`,
			mappings: []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: "low"}},
			path:     "reasoning_effort",
			want:     "",
			changed:  false,
		},
		{
			name:     "unknown fallback ignores non-string effort values",
			body:     `{"reasoning_effort":123}`,
			mappings: []ReasoningEffortMapping{{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingRemove}},
			path:     "reasoning_effort",
			want:     "123",
			changed:  false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed, err := ApplyOpenAIReasoningEffortPolicy([]byte(tt.body), tt.max, tt.mappings, tt.overLimit)
			if tt.deny {
				require.Error(t, err)
				var overLimit *ReasoningEffortOverLimitError
				require.ErrorAs(t, err, &overLimit)
				require.True(t, IsReasoningEffortPolicyDenied(err))
				require.False(t, changed)
				require.Equal(t, tt.body, string(got))
				return
			}
			if tt.mappingDeny {
				require.Error(t, err)
				var mappingDenied *ReasoningEffortMappingDeniedError
				require.ErrorAs(t, err, &mappingDenied)
				require.True(t, IsReasoningEffortPolicyDenied(err))
				require.Contains(t, mappingDenied.Error(), "denied by this group's mapping policy")
				if requested := normalizeReasoningEffortMappingSource(tt.want); requested != "" {
					require.Equal(t, requested, mappingDenied.Requested)
				}
				require.False(t, changed)
				require.Equal(t, tt.body, string(got))
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.changed, changed)
			if !tt.changed {
				require.Equal(t, tt.body, string(got))
			}
			if tt.path != "" {
				require.Equal(t, tt.want, gjson.GetBytes(got, tt.path).String())
			}
		})
	}
}

func TestApplyReasoningEffortPolicyRemoveAndCleanup(t *testing.T) {
	t.Parallel()

	t.Run("removes flat reasoning_effort", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","reasoning_effort":"unknown-effort"}`)
		got, changed, err := ApplyReasoningEffortPolicy(body, "low", []ReasoningEffortMapping{
			{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingRemove},
		}, ReasoningEffortOverLimitDeny)
		require.NoError(t, err)
		require.True(t, changed)
		require.JSONEq(t, `{"model":"gpt-5.4"}`, string(got))
	})

	t.Run("removes nested reasoning.effort and prunes empty reasoning object", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","reasoning":{"effort":"ultra"}}`)
		got, changed, err := ApplyReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: "ultra", To: ReasoningEffortMappingRemove},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(got, "reasoning").Exists())
		require.JSONEq(t, `{"model":"gpt-5.4"}`, string(got))
	})

	t.Run("removes nested reasoning.effort while preserving sibling keys", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","reasoning":{"effort":"ultra","summary":"concise"}}`)
		got, changed, err := ApplyReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: "ultra", To: ReasoningEffortMappingRemove},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(got, "reasoning.effort").Exists())
		require.JSONEq(t, `{"model":"gpt-5.4","reasoning":{"summary":"concise"}}`, string(got))
	})

	t.Run("removes Anthropic output_config.effort and prunes empty output_config", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4","output_config":{"effort":"unknown-level"}}`)
		got, changed, err := ApplyReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingRemove},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(got, "output_config").Exists())
		require.JSONEq(t, `{"model":"claude-sonnet-4"}`, string(got))
	})

	t.Run("removes Anthropic output_config.effort while preserving sibling format", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4","output_config":{"effort":"off","format":{"type":"json_schema"}}}`)
		got, changed, err := ApplyReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: "off", To: ReasoningEffortMappingRemove},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(got, "output_config.effort").Exists())
		require.JSONEq(t, `{"model":"claude-sonnet-4","output_config":{"format":{"type":"json_schema"}}}`, string(got))
	})

	t.Run("unknown literal denied reports unknown instead of asterisk", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","reasoning_effort":"unknown"}`)
		_, changed, err := ApplyReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingDeny},
		}, "")
		require.Error(t, err)
		require.False(t, changed)
		var denied *ReasoningEffortMappingDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, "unknown", denied.Requested)
	})
}

func TestReasoningEffortMappingDeniedError(t *testing.T) {
	t.Parallel()

	err := &ReasoningEffortMappingDeniedError{Requested: "xhigh"}
	require.Equal(t, `reasoning effort "xhigh" is denied by this group's mapping policy`, err.Error())
	require.True(t, IsReasoningEffortPolicyDenied(err))
	require.True(t, IsReasoningEffortPolicyDenied(&ReasoningEffortOverLimitError{Requested: "max", Max: "low"}))
	require.False(t, IsReasoningEffortPolicyDenied(nil))
	require.False(t, IsReasoningEffortPolicyDenied(context.Canceled))
}

func TestApplyReasoningEffortPolicyCrossProtocolMandatoryThinking(t *testing.T) {
	t.Parallel()

	t.Run("rewrites Anthropic thinking disabled to adaptive on adaptive-required Claude models", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","max_tokens":4096,"temperature":0.4,"top_p":0.9,"thinking":{"type":"disabled","budget_tokens":1024},"messages":[{"role":"user","content":"hi"}]}`)
		got, changed, err := ApplyAnthropicReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: "disabled", To: "low"},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "adaptive", gjson.GetBytes(got, "thinking.type").String())
		require.False(t, gjson.GetBytes(got, "thinking.budget_tokens").Exists())
		require.Equal(t, "low", gjson.GetBytes(got, "output_config.effort").String())
		require.False(t, gjson.GetBytes(got, "temperature").Exists())
		require.False(t, gjson.GetBytes(got, "top_p").Exists())
	})

	t.Run("rewrites Anthropic thinking disabled on legacy Claude without injecting output_config", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4","max_tokens":8192,"temperature":1,"thinking":{"type":"disabled"}}`)
		got, changed, err := ApplyAnthropicReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: "disabled", To: "medium"},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "enabled", gjson.GetBytes(got, "thinking.type").String())
		require.Equal(t, int64(4096), gjson.GetBytes(got, "thinking.budget_tokens").Int())
		require.Equal(t, int64(8192), gjson.GetBytes(got, "max_tokens").Int())
		require.Equal(t, float64(1), gjson.GetBytes(got, "temperature").Float())
		require.False(t, gjson.GetBytes(got, "output_config").Exists())
	})

	t.Run("rewrites Anthropic thinking disabled and preserves max_tokens > budget_tokens invariant", func(t *testing.T) {
		lowMax := []byte(`{"model":"claude-opus-4-6","max_tokens":1024,"thinking":{"type":"disabled"}}`)
		got, changed, err := ApplyAnthropicReasoningEffortPolicy(lowMax, "", []ReasoningEffortMapping{
			{From: "none", To: "low"},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "enabled", gjson.GetBytes(got, "thinking.type").String())
		require.Equal(t, int64(1024), gjson.GetBytes(got, "thinking.budget_tokens").Int())
		require.Equal(t, int64(2048), gjson.GetBytes(got, "max_tokens").Int())
		require.Equal(t, "low", gjson.GetBytes(got, "output_config.effort").String())

		tightMax := []byte(`{"model":"claude-opus-4-6","max_tokens":4096,"thinking":{"type":"disabled"}}`)
		got2, changed2, err2 := ApplyAnthropicReasoningEffortPolicy(tightMax, "", []ReasoningEffortMapping{
			{From: ReasoningEffortSourceUnknown, To: "high"},
		}, "")
		require.NoError(t, err2)
		require.True(t, changed2)
		require.Equal(t, "enabled", gjson.GetBytes(got2, "thinking.type").String())
		require.Equal(t, int64(3072), gjson.GetBytes(got2, "thinking.budget_tokens").Int())
		require.Equal(t, int64(4096), gjson.GetBytes(got2, "max_tokens").Int())
		require.Equal(t, "high", gjson.GetBytes(got2, "output_config.effort").String())
	})

	t.Run("enforces group ceiling downgrade and deny on rewritten disabled thinking", func(t *testing.T) {
		body := []byte(`{"model":"claude-fable-5-1","max_tokens":4096,"thinking":{"type":"disabled"}}`)
		got, changed, err := ApplyAnthropicReasoningEffortPolicy(body, "medium", []ReasoningEffortMapping{
			{From: "disabled", To: "max"},
		}, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "adaptive", gjson.GetBytes(got, "thinking.type").String())
		require.Equal(t, "medium", gjson.GetBytes(got, "output_config.effort").String())

		_, changed, err = ApplyAnthropicReasoningEffortPolicy(body, "medium", []ReasoningEffortMapping{
			{From: "disabled", To: "max"},
		}, ReasoningEffortOverLimitDeny)
		require.Error(t, err)
		require.False(t, changed)
		var overLimit *ReasoningEffortOverLimitError
		require.ErrorAs(t, err, &overLimit)
		require.Equal(t, "max", overLimit.Requested)
		require.Equal(t, "medium", overLimit.Max)
	})

	t.Run("supports remove and deny targets on Anthropic thinking disabled", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4","max_tokens":2048,"thinking":{"type":"disabled"}}`)
		got, changed, err := ApplyAnthropicReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: "disabled", To: ReasoningEffortMappingRemove},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(got, "thinking").Exists())

		_, changed, err = ApplyAnthropicReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: "disabled", To: ReasoningEffortMappingDeny},
		}, "")
		require.Error(t, err)
		require.False(t, changed)
		var denied *ReasoningEffortMappingDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, "disabled", denied.Requested)
	})

	t.Run("rewrites vendor enable_thinking false and chat_template_kwargs enable_thinking false", func(t *testing.T) {
		qwenBody := []byte(`{"model":"qwen3-235b","enable_thinking":false,"messages":[{"role":"user","content":"hi"}]}`)
		got, changed, err := ApplyOpenAIReasoningEffortPolicy(qwenBody, "", []ReasoningEffortMapping{
			{From: "disabled", To: "low", MatchType: domain.ReasoningEffortMatchPrefix, Model: "qwen3"},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.True(t, gjson.GetBytes(got, "enable_thinking").Bool())
		require.Equal(t, "low", gjson.GetBytes(got, "reasoning_effort").String())

		dsBody := []byte(`{"model":"deepseek-r1","chat_template_kwargs":{"enable_thinking":false},"messages":[{"role":"user","content":"hi"}]}`)
		got2, changed2, err2 := ApplyOpenAIReasoningEffortPolicy(dsBody, "medium", []ReasoningEffortMapping{
			{From: "none", To: "high", MatchType: domain.ReasoningEffortMatchPrefix, Model: "deepseek"},
		}, "")
		require.NoError(t, err2)
		require.True(t, changed2)
		require.True(t, gjson.GetBytes(got2, "chat_template_kwargs.enable_thinking").Bool())
		require.Equal(t, "medium", gjson.GetBytes(got2, "reasoning_effort").String())

		glmChatBody := []byte(`{"model":"glm-5.3","thinking":{"type":"disabled"},"messages":[{"role":"user","content":"hi"}]}`)
		got3, changed3, err3 := ApplyOpenAIReasoningEffortPolicy(glmChatBody, "", []ReasoningEffortMapping{
			{From: "disabled", To: "high"},
			{From: "none", To: "low", MatchType: domain.ReasoningEffortMatchExact, Model: "glm-5.3"},
		}, "")
		require.NoError(t, err3)
		require.True(t, changed3)
		require.Equal(t, "enabled", gjson.GetBytes(got3, "thinking.type").String())
		require.Equal(t, "low", gjson.GetBytes(got3, "reasoning_effort").String())
		require.False(t, gjson.GetBytes(got3, "output_config").Exists())

		kimiBody := []byte(`{"model":"kimi-k2.5","chat_template_kwargs":{"enable_thinking":false},"messages":[{"role":"user","content":"hi"}]}`)
		got4, changed4, err4 := ApplyOpenAIReasoningEffortPolicy(kimiBody, "", []ReasoningEffortMapping{
			{From: "disabled", To: ReasoningEffortMappingRemove},
		}, "")
		require.NoError(t, err4)
		require.True(t, changed4)
		require.False(t, gjson.GetBytes(got4, "chat_template_kwargs").Exists())

		claudeAdaptiveChatBody := []byte(`{"model":"claude-opus-5-6","thinking":{"type":"disabled","budget_tokens":1024},"messages":[{"role":"user","content":"hi"}]}`)
		got5, changed5, err5 := ApplyOpenAIReasoningEffortPolicy(claudeAdaptiveChatBody, "", []ReasoningEffortMapping{
			{From: "disabled", To: "high"},
		}, "")
		require.NoError(t, err5)
		require.True(t, changed5)
		require.Equal(t, "adaptive", gjson.GetBytes(got5, "thinking.type").String())
		require.False(t, gjson.GetBytes(got5, "thinking.budget_tokens").Exists())
		require.Equal(t, "high", gjson.GetBytes(got5, "reasoning_effort").String())
	})

	t.Run("strictly preserves GPT-6.3 Codex CLI Persistent Mode disabled semantics", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"disabled"},"input":"hi"}`)
		got, changed, err := ApplyOpenAIReasoningEffortPolicy(body, "", []ReasoningEffortMapping{
			{From: "disabled", To: "low"},
			{From: "none", To: "low"},
			{From: ReasoningEffortSourceUnknown, To: "low"},
		}, "")
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, string(body), string(got))
	})

	t.Run("never regresses normal passthrough when no disabled/none/wildcard rule matches", func(t *testing.T) {
		anthropicBody := []byte(`{"model":"claude-sonnet-4","max_tokens":1024,"thinking":{"type":"disabled"}}`)
		got, changed, err := ApplyAnthropicReasoningEffortPolicy(anthropicBody, "high", []ReasoningEffortMapping{
			{From: "max", To: "high"},
			{From: "disabled", To: "low", MatchType: domain.ReasoningEffortMatchExact, Model: "glm-5.3"},
		}, "")
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, string(anthropicBody), string(got))

		vendorBody := []byte(`{"model":"qwen3-235b","enable_thinking":false,"messages":[{"role":"user","content":"hi"}]}`)
		got2, changed2, err2 := ApplyOpenAIReasoningEffortPolicy(vendorBody, "high", []ReasoningEffortMapping{
			{From: "max", To: "high"},
		}, "")
		require.NoError(t, err2)
		require.False(t, changed2)
		require.Equal(t, string(vendorBody), string(got2))
	})
}

func TestApplyProbeReasoningEffortPolicy(t *testing.T) {
	t.Parallel()

	t.Run("upgrades omitted probe payloads when disabled or none mapping matches", func(t *testing.T) {
		respBody := []byte(`{"model":"gpt-5.4","input":"hi","stream":true}`)
		got, changed, err := ApplyProbeReasoningEffortPolicy(respBody, reasoningEffortProtocolOpenAIResponses, "gpt-5.4", "", []ReasoningEffortMapping{
			{From: "none", To: "low"},
		}, "")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "low", gjson.GetBytes(got, "reasoning.effort").String())

		chatBody := []byte(`{"model":"glm-5.3","messages":[{"role":"user","content":"hi"}],"stream":true}`)
		gotChat, changedChat, errChat := ApplyProbeReasoningEffortPolicy(chatBody, reasoningEffortProtocolOpenAIChat, "glm-5.3", "low", []ReasoningEffortMapping{
			{From: "disabled", To: "high", MatchType: domain.ReasoningEffortMatchPrefix, Model: "glm-"},
		}, "")
		require.NoError(t, errChat)
		require.True(t, changedChat)
		require.Equal(t, "low", gjson.GetBytes(gotChat, "reasoning_effort").String())

		anthBody := []byte(`{"model":"claude-opus-5-5","max_tokens":1024,"temperature":1,"messages":[]}`)
		gotAnth, changedAnth, errAnth := ApplyProbeReasoningEffortPolicy(anthBody, reasoningEffortProtocolAnthropic, "claude-opus-5-5", "", []ReasoningEffortMapping{
			{From: "disabled", To: "low"},
		}, "")
		require.NoError(t, errAnth)
		require.True(t, changedAnth)
		require.Equal(t, "adaptive", gjson.GetBytes(gotAnth, "thinking.type").String())
		require.Equal(t, "low", gjson.GetBytes(gotAnth, "output_config.effort").String())
	})

	t.Run("ignores wildcard deny on synthetic probes and leaves unmatched probes untouched", func(t *testing.T) {
		chatBody := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`)
		got, changed, err := ApplyProbeReasoningEffortPolicy(chatBody, reasoningEffortProtocolOpenAIChat, "gpt-5.4", "", []ReasoningEffortMapping{
			{From: ReasoningEffortSourceUnknown, To: ReasoningEffortMappingDeny},
		}, "")
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, string(chatBody), string(got))

		got2, changed2, err2 := ApplyProbeReasoningEffortPolicy(chatBody, reasoningEffortProtocolOpenAIChat, "gpt-5.4", "low", []ReasoningEffortMapping{
			{From: "max", To: "high"},
		}, "")
		require.NoError(t, err2)
		require.False(t, changed2)
		require.Equal(t, string(chatBody), string(got2))
	})
}

func TestReasoningEffortPolicy_EffectiveModelAndConfigUpdateAliasParity(t *testing.T) {
	t.Parallel()

	t.Run("HTTP helper matches rules scoped to effective upstream model when body carries alias", func(t *testing.T) {
		ctx := WithOpenAIReasoningEffortPolicy(context.Background(), "", []ReasoningEffortMapping{
			{From: ReasoningEffortPersistent, To: ReasoningEffortMappingDeny, MatchType: domain.ReasoningEffortMatchExact, Model: "gpt-6.3-astra"},
		}, "")
		body := []byte(`{"model":"public","input":"hi","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`)
		_, _, err := ApplyOpenAIReasoningEffortPolicyForModelFromContext(ctx, body, "gpt-6.3-astra")
		var denied *ReasoningEffortMappingDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, ReasoningEffortPersistent, denied.Requested)
	})

	t.Run("HTTP helper rejects GPT-6.3 configuration_update disabled when body carries alias", func(t *testing.T) {
		ctx := WithOpenAIReasoningEffortPolicy(context.Background(), "high", nil, ReasoningEffortOverLimitDeny)
		body := []byte(`{"model":"public","input":[{"type":"configuration_update","reasoning":{"effort":"disabled"}}]}`)
		_, _, err := ApplyOpenAIReasoningEffortPolicyForModelFromContext(ctx, body, "gpt-6.3-astra")
		var overLimit *ReasoningEffortOverLimitError
		require.ErrorAs(t, err, &overLimit)
		require.Equal(t, ReasoningEffortPersistent, overLimit.Requested)
	})

	t.Run("WS helper recognizes GPT-6.3 configuration_update disabled via upstream model while matching client alias rules", func(t *testing.T) {
		body := []byte(`{"type":"response.create","model":"gpt-6.3-astra","input":[{"type":"configuration_update","reasoning":{"effort":"disabled"}}]}`)
		_, err := applyOpenAIWSReasoningEffortPolicyForModels(body, &OpenAIWSIngressHooks{
			MaxReasoningEffort:          "high",
			MaxReasoningEffortOverLimit: ReasoningEffortOverLimitDeny,
		}, "public", "gpt-6.3-astra")
		var overLimit *ReasoningEffortOverLimitError
		require.ErrorAs(t, err, &overLimit)
		require.Equal(t, ReasoningEffortPersistent, overLimit.Requested)

		got, err := applyOpenAIWSReasoningEffortPolicyForModels(body, &OpenAIWSIngressHooks{
			ReasoningEffortMappings: []ReasoningEffortMapping{
				{From: ReasoningEffortPersistent, To: "medium", MatchType: domain.ReasoningEffortMatchExact, Model: "public"},
			},
		}, "public", "gpt-6.3-astra")
		require.NoError(t, err)
		require.Equal(t, "medium", gjson.GetBytes(got, "input.0.reasoning.effort").String())
	})
}
