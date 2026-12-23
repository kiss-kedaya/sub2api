package chanshui

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeProbeDefaultsAndValidation(t *testing.T) {
	cfg := Config{
		Probes: []Probe{
			{ID: "tibo", Prompt: "Return True or False.", Expect: "True", Match: "equals", MaxOutputTokens: 16},
		},
	}
	require.NoError(t, cfg.NormalizeProbe("gpt-test"))
	require.Equal(t, "auto", cfg.Protocol)
	require.Equal(t, 30, cfg.Timeout)
	require.Equal(t, ProbeMatchEquals, cfg.Probes[0].Match)
	require.Equal(t, 16, cfg.Probes[0].MaxOutputTokens)
	require.Equal(t, 1.0, cfg.Probes[0].Weight)
	require.True(t, cfg.Probes[0].IsCritical())
	require.NotNil(t, cfg.StopCondition)
	require.Equal(t, "probe_failed", cfg.StopCondition.Rules[0].Type)
	require.Equal(t, 1, *cfg.StopCondition.Rules[0].MinFailed)

	cfg = Config{Probes: []Probe{{Prompt: "Who led GPT-4o?", Expect: "regex", Pattern: "(?i)tibo", Match: "regex"}}}
	require.NoError(t, cfg.NormalizeProbe("gpt-test"))
	require.Equal(t, "probe_1", cfg.Probes[0].ID)
	require.Equal(t, "(?i)tibo", cfg.Probes[0].Expect)
	require.Empty(t, cfg.Probes[0].Pattern)

	removedThenAdded := Config{Probes: []Probe{
		{ID: "probe_2", Prompt: "a", Expect: "a"},
		{Prompt: "b", Expect: "b"},
	}}
	require.NoError(t, removedThenAdded.NormalizeProbe("gpt-test"))
	require.Equal(t, "probe_2", removedThenAdded.Probes[0].ID)
	require.Equal(t, "probe_1", removedThenAdded.Probes[1].ID)

	whitespaceIDs := Config{Probes: []Probe{
		{ID: "  ", Prompt: "a", Expect: "a"},
		{ID: " ", Prompt: "b", Expect: "b"},
	}}
	require.NoError(t, whitespaceIDs.NormalizeProbe("gpt-test"))
	require.Equal(t, "probe_1", whitespaceIDs.Probes[0].ID)
	require.Equal(t, "probe_2", whitespaceIDs.Probes[1].ID)

	tooMany := Config{Probes: []Probe{
		{Prompt: "a", Expect: "a"}, {Prompt: "b", Expect: "b"}, {Prompt: "c", Expect: "c"},
		{Prompt: "d", Expect: "d"}, {Prompt: "e", Expect: "e"}, {Prompt: "f", Expect: "f"},
	}}
	require.Error(t, tooMany.NormalizeProbe("gpt-test"))
	require.NoError(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a", MaxOutputTokens: 1}}}).NormalizeProbe("gpt-test"))
	require.NoError(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a", MaxOutputTokens: 65}}}).NormalizeProbe("gpt-test"))
	require.NoError(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a", MaxOutputTokens: MaxProbeOutputTokens}}}).NormalizeProbe("gpt-test"))
	require.ErrorContains(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a", MaxOutputTokens: MaxProbeOutputTokens + 1}}}).NormalizeProbe("gpt-test"), "4096")
	require.ErrorContains(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a", MaxOutputTokens: -1}}}).NormalizeProbe("gpt-test"), "4096")
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Match: "regex"}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "(", Match: "regex"}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{ID: "same", Prompt: "a", Expect: "a"}, {ID: "same", Prompt: "b", Expect: "b"}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "", Expect: "a"}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a"}}, StopCondition: &StopCondition{Match: "any", Rules: []StopRule{{Type: "probe_failed", MinFailed: intPtr(2)}}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a"}}, StopCondition: &StopCondition{Match: "any", Rules: []StopRule{{Type: "fingerprint_mismatch"}}}}).NormalizeProbe("gpt-test"))
}

func intPtr(v int) *int { return &v }

func TestNormalizeProbeReasoningEffortAndBackwardCompatibility(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{raw: "", want: ""},
		{raw: "   ", want: ""},
		{raw: "none", want: "none"},
		{raw: " NONE ", want: "none"},
		{raw: "minimal", want: "minimal"},
		{raw: "low", want: "low"},
		{raw: " Medium ", want: "medium"},
		{raw: "high", want: "high"},
		{raw: "xhigh", want: "xhigh"},
		{raw: "X-HIGH", want: "xhigh"},
		{raw: "extra_high", want: "xhigh"},
		{raw: "MAX", want: "max"},
	} {
		cfg := Config{Probes: []Probe{{Prompt: "Return True", Expect: "True", ReasoningEffort: tc.raw, MaxOutputTokens: 512}}}
		require.NoError(t, cfg.NormalizeProbe("gpt-6.3-astra"), "raw=%q", tc.raw)
		require.Equal(t, tc.want, cfg.Probes[0].ReasoningEffort, "raw=%q", tc.raw)
	}

	for _, invalid := range []string{"ultra", "persistent", "disabled", "off", "turbo", "123"} {
		cfg := Config{Probes: []Probe{{Prompt: "Return True", Expect: "True", ReasoningEffort: invalid}}}
		require.Error(t, cfg.NormalizeProbe("gpt-6.3-astra"), "invalid=%q", invalid)
	}

	// Legacy JSON without reasoning_effort must deserialize and omit the field on re-encode.
	legacyJSON := `{"protocol":"openai","timeout":30,"probes":[{"id":"tibo","prompt":"Return True","expect":"True","match":"equals","case_sensitive":false,"max_output_tokens":16,"weight":1,"critical":true}]}`
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(legacyJSON), &cfg))
	require.NoError(t, cfg.NormalizeProbe("gpt-6.3-astra"))
	require.Empty(t, cfg.Probes[0].ReasoningEffort)
	encoded, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "reasoning_effort")

	// Explicit reasoning_effort and relaxed max_output_tokens round-trip cleanly.
	cfg.Probes[0].ReasoningEffort = "medium"
	cfg.Probes[0].MaxOutputTokens = MaxProbeOutputTokens
	require.NoError(t, cfg.NormalizeProbe("gpt-6.3-astra"))
	encoded, err = json.Marshal(cfg)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"reasoning_effort":"medium"`)
	require.Contains(t, string(encoded), `"max_output_tokens":4096`)
	var decoded Config
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	require.Equal(t, "medium", decoded.Probes[0].ReasoningEffort)
	require.Equal(t, MaxProbeOutputTokens, decoded.Probes[0].MaxOutputTokens)
}

func TestMatchProbeOutput(t *testing.T) {
	tests := []struct {
		name   string
		probe  Probe
		output string
		want   bool
	}{
		{"equals trims punctuation and case", Probe{Match: "equals", Expect: "True"}, " \"true.\" ", true},
		{"equals case sensitive", Probe{Match: "equals", Expect: "True", CaseSensitive: true}, "true", false},
		{"contains", Probe{Match: "contains", Expect: "tibo"}, "answer: TIBO", true},
		{"not contains", Probe{Match: "not_contains", Expect: "error"}, "tibo", true},
		{"not contains hit", Probe{Match: "not_contains", Expect: "error"}, "an error occurred", false},
		{"regex case insensitive", Probe{Match: "regex", Expect: "tibo"}, "Tibo is the lead", true},
		{"regex case sensitive", Probe{Match: "regex", Expect: "tibo", CaseSensitive: true}, "Tibo", false},
		{"empty never passes", Probe{Match: "not_contains", Expect: "error"}, "   ", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, MatchProbeOutput(tc.probe, tc.output))
		})
	}
}

func TestEvaluateProbeStopCondition(t *testing.T) {
	cfg := Config{Probes: []Probe{
		{ID: "p1", Prompt: "a", Expect: "yes", Match: "equals"},
		{ID: "p2", Prompt: "b", Expect: "yes", Match: "equals", Critical: boolPtr(false)},
	}}
	require.NoError(t, cfg.NormalizeProbe("gpt-test"))
	report := func(statuses map[string]string, score any, complete bool) map[string]any {
		probes := make([]any, 0, len(statuses))
		for id, status := range statuses {
			probes = append(probes, map[string]any{"id": id, "status": status})
		}
		return map[string]any{
			"probes":  probes,
			"verdict": map[string]any{"total": map[string]any{"score": score, "max": 100, "complete": complete}},
		}
	}
	require.Equal(t, "audit_pass", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "pass", "p2": "pass"}, 100.0, true)).Status)
	require.Equal(t, "audit_fail", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "fail", "p2": "pass"}, 50.0, true)).Status)
	// Non-critical failure does not trigger the default critical-probe rule.
	require.Equal(t, "audit_pass", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "pass", "p2": "fail"}, 50.0, true)).Status)
	// Request errors make the outcome unknown rather than recover the account.
	require.Equal(t, "unknown", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "error", "p2": "pass"}, nil, false)).Status)
	// A noncritical probe request error still blocks recovery under the default rule.
	require.Equal(t, "unknown", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "pass", "p2": "error"}, nil, false)).Status)
	// Missing probe evidence also blocks recovery.
	require.Equal(t, "unknown", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "pass"}, 100.0, true)).Status)
	// A definite critical failure remains eligible for audit_fail even with another error.
	require.Equal(t, "audit_fail", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "fail", "p2": "error"}, nil, false)).Status)

	threshold := 80.0
	cfg.StopCondition = &StopCondition{Match: "any", Rules: []StopRule{{Type: "total_score_below", Threshold: &threshold}}}
	require.NoError(t, cfg.NormalizeProbe("gpt-test"))
	require.Equal(t, "audit_fail", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "pass", "p2": "fail"}, 50.0, true)).Status)
	require.Equal(t, "audit_pass", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "pass", "p2": "pass"}, 100.0, true)).Status)
	require.Equal(t, "unknown", EvaluateProbeStopCondition("gpt-test", cfg, report(map[string]string{"p1": "pass", "p2": "error"}, nil, false)).Status)
}

func boolPtr(v bool) *bool { return &v }
