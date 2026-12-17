package chanshui

import (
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
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a", MaxOutputTokens: 65}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Match: "regex"}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "(", Match: "regex"}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{ID: "same", Prompt: "a", Expect: "a"}, {ID: "same", Prompt: "b", Expect: "b"}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "", Expect: "a"}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a"}}, StopCondition: &StopCondition{Match: "any", Rules: []StopRule{{Type: "probe_failed", MinFailed: intPtr(2)}}}}).NormalizeProbe("gpt-test"))
	require.Error(t, (&Config{Probes: []Probe{{Prompt: "a", Expect: "a"}}, StopCondition: &StopCondition{Match: "any", Rules: []StopRule{{Type: "fingerprint_mismatch"}}}}).NormalizeProbe("gpt-test"))
}

func intPtr(v int) *int { return &v }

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
