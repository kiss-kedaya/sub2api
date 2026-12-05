package openai

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCanonicalizeOpenAIModelAliasSpellingFastPathEquivalence(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{input: "", want: ""},
		{input: "   ", want: ""},
		{input: "gpt-5.4", want: "gpt-5.4"},
		{input: "gpt-5.4-mini", want: "gpt-5.4-mini"},
		{input: "gpt-6.1-sol", want: "gpt-6.1-sol"},
		{input: "gpt-5.3-codex-spark", want: "gpt-5.3-codex-spark"},
		{input: "codex-auto-review", want: "codex-auto-review"},
		{input: "claude-opus-4-6", want: ""},
		{input: "gemini-2.5-pro", want: ""},
		{input: "deepseek-chat", want: ""},
		{input: "openai/GPT-5.4", want: "gpt-5.4"},
		{input: "  openai / gpt_5.4__mini  ", want: "gpt-5.4-mini"},
		{input: "gpt5.4", want: "gpt-5.4"},
		{input: "gpt5.4mini", want: "gpt-5.4-mini"},
		{input: "gpt-5.4mini", want: "gpt-5.4-mini"},
		{input: "gpt-5.4nano", want: "gpt-5.4-nano"},
		{input: "gpt-5.3codex", want: "gpt-5.3-codex"},
		{input: "gpt-5.3codexspark", want: "gpt-5.3-codex-spark"},
		{input: "gpt-5.3-codexspark", want: "gpt-5.3-codex-spark"},
		{input: "GPT 5.3   CODEX  SPARK", want: "gpt-5.3-codex-spark"},
		{input: "gpt-5.4\u00a0mini", want: "gpt-5.4-mini"},
		{input: "gpt-5.4--mini", want: "gpt-5.4-mini"},
	}

	for _, tc := range tests {
		require.Equal(t, tc.want, CanonicalizeOpenAIModelAliasSpelling(tc.input), "input=%q", tc.input)
	}
}

func TestCanonicalizeOpenAIModelAliasSpellingCleanFastPathZeroAllocs(t *testing.T) {
	for _, model := range []string{"gpt-5.4", "gpt-5.4-mini", "gpt-6.1-sol", "claude-opus-4-6", "gemini-2.5-pro"} {
		allocs := testing.AllocsPerRun(100, func() {
			_ = CanonicalizeOpenAIModelAliasSpelling(model)
		})
		require.Zero(t, allocs, "clean ASCII model %q must not allocate", model)
	}
}

func BenchmarkCanonicalizeOpenAIModelAliasSpelling(b *testing.B) {
	inputs := []string{"gpt-5.4", "gpt-5.4-mini", "gpt-6.1-sol", "claude-opus-4-6", "openai/GPT-5.4_mini"}
	b.ReportAllocs()
	for i := range b.N {
		_ = CanonicalizeOpenAIModelAliasSpelling(inputs[i%len(inputs)])
	}
}
