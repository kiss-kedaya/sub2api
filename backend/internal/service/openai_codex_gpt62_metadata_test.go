package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func TestCodexModels_GPT62SynthesizedOfficial0174Metadata(t *testing.T) {
	wantEfforts := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	for _, slug := range []string{"gpt-6.2-sol", "gpt-6.2-astra"} {
		t.Run(slug, func(t *testing.T) {
			desc := newConfiguredCodexModelDescriptor(slug)
			raw, err := json.Marshal(desc)
			require.NoError(t, err)

			var parsed map[string]any
			require.NoError(t, json.Unmarshal(raw, &parsed))
			require.Equal(t, slug, parsed["slug"])
			require.Equal(t, "low", parsed["default_reasoning_level"])
			require.Equal(t, "0.166.0", parsed["minimal_client_version"])
			require.Equal(t, []any{"text", "image"}, parsed["input_modalities"])

			rawLevels, ok := parsed["supported_reasoning_levels"].([]any)
			require.True(t, ok)
			gotEfforts := make([]string, 0, len(rawLevels))
			for _, item := range rawLevels {
				m, ok := item.(map[string]any)
				require.True(t, ok)
				gotEfforts = append(gotEfforts, m["effort"].(string))
			}
			require.Equal(t, wantEfforts, gotEfforts)

			msgs, ok := parsed["model_messages"].(map[string]any)
			require.True(t, ok)
			tmpl, _ := msgs["instructions_template"].(string)
			require.True(t, strings.HasPrefix(tmpl, "You are Codex, an agent based on GPT-6."), "got prefix=%q", tmpl[:min(len(tmpl), 80)])
			require.Greater(t, len(tmpl), 24000)
			require.NotContains(t, tmpl, "based on GPT-5")
			require.Equal(t, openai.CodexBaseInstructionsForModel(slug), tmpl)
		})
	}
}

func TestCodexModels_GPT62RepairsDegradedUpstreamAndPreservesHealthyUpstream(t *testing.T) {
	acc := &Account{
		ID:       30772,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://relay.example.com/v1",
		},
	}

	t.Run("repairs_none_only_reasoning_and_legacy_gpt5_template_on_apikey_passthrough", func(t *testing.T) {
		brokenManifest := []byte(`{
			"models": [
				{
					"slug": "gpt-6.2-sol",
					"display_name": "gpt-6.2-sol",
					"default_reasoning_level": "none",
					"supported_reasoning_levels": [{"effort": "none", "description": "No reasoning"}],
					"model_messages": {
						"instructions_template": "You are Codex, a coding agent based on GPT-5. You and the user share the same workspace.",
						"custom_marker": "keep-me"
					},
					"use_responses_lite": true
				},
				{
					"slug": "gpt-6.2-astra",
					"display_name": "gpt-6.2-astra",
					"default_reasoning_level": "none",
					"supported_reasoning_levels": [{"effort": "none", "description": "No reasoning"}],
					"model_messages": {
						"instructions_template": "You are Codex, a coding agent based on GPT-5. Legacy prompt."
					}
				}
			]
		}`)

		// Even with completeAll=false (native upstream Codex manifest), broken GPT-6.2 fields are repaired.
		repaired, err := completeAPIKeyCodexModelsManifestMetadata(brokenManifest, false, acc)
		require.NoError(t, err)
		adjusted, err := adjustAPIKeyCodexModelsManifest(repaired, acc)
		require.NoError(t, err)

		var env struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(adjusted, &env))
		require.Len(t, env.Models, 2)

		for _, m := range env.Models {
			require.Equal(t, "low", m["default_reasoning_level"])
			require.Equal(t, "0.166.0", m["minimal_client_version"])
			rawLevels := m["supported_reasoning_levels"].([]any)
			gotEfforts := make([]string, 0, len(rawLevels))
			for _, item := range rawLevels {
				gotEfforts = append(gotEfforts, item.(map[string]any)["effort"].(string))
			}
			require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra"}, gotEfforts)

			msgs := m["model_messages"].(map[string]any)
			tmpl := msgs["instructions_template"].(string)
			require.Contains(t, tmpl, "You are Codex, an agent based on GPT-6.")
			require.NotContains(t, tmpl, "based on GPT-5")
			if m["slug"] == "gpt-6.2-sol" {
				require.Equal(t, "keep-me", msgs["custom_marker"])
				require.Equal(t, false, m["use_responses_lite"], "API-key GPT-6.2 must not advertise Responses Lite")
			}
		}
	})

	t.Run("repairs_broken_upstream_and_synthesizes_missing_in_mergeConfiguredCodexModelsManifest", func(t *testing.T) {
		brokenManifest := []byte(`{
			"models": [
				{
					"slug": "gpt-6.2-sol",
					"default_reasoning_level": "none",
					"supported_reasoning_levels": [{"effort": "none", "description": "No reasoning"}],
					"model_messages": {
						"instructions_template": "You are Codex, a coding agent based on GPT-5."
					}
				}
			]
		}`)

		merged, changed, err := mergeConfiguredCodexModelsManifest(
			brokenManifest,
			[]string{"gpt-6.2-sol", "gpt-6.2-astra"},
			nil,
			false,
		)
		require.NoError(t, err)
		require.True(t, changed)

		var env struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(merged, &env))
		require.Len(t, env.Models, 2)
		for _, m := range env.Models {
			require.Equal(t, "low", m["default_reasoning_level"])
			require.Len(t, m["supported_reasoning_levels"].([]any), 6)
			tmpl := m["model_messages"].(map[string]any)["instructions_template"].(string)
			require.Contains(t, tmpl, "based on GPT-6")
		}
	})

	t.Run("preserves_healthy_upstream_gpt6_template_and_reasoning_levels", func(t *testing.T) {
		customGPT6Template := "You are Codex, an agent based on GPT-6. Custom healthy upstream 0.175 template."
		healthyManifest := []byte(`{
			"models": [
				{
					"slug": "gpt-6.2-sol",
					"display_name": "GPT-6.2-Sol Custom",
					"default_reasoning_level": "medium",
					"minimal_client_version": "0.174.0",
					"supported_reasoning_levels": [
						{"effort": "medium", "description": "Medium"},
						{"effort": "high", "description": "High"},
						{"effort": "ultra", "description": "Ultra"}
					],
					"model_messages": {
						"instructions_template": "` + customGPT6Template + `"
					}
				}
			]
		}`)

		out, err := completeAPIKeyCodexModelsManifestMetadata(healthyManifest, false, acc)
		require.NoError(t, err)

		var env struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(out, &env))
		require.Len(t, env.Models, 1)
		m := env.Models[0]
		require.Equal(t, "medium", m["default_reasoning_level"])
		require.Equal(t, "0.174.0", m["minimal_client_version"])
		require.Len(t, m["supported_reasoning_levels"].([]any), 3)
		require.Equal(t, customGPT6Template, m["model_messages"].(map[string]any)["instructions_template"])
	})

	t.Run("repairs_degraded_default_level_without_overwriting_valid_non_low_subset", func(t *testing.T) {
		partialManifest := []byte(`{
			"models": [
				{
					"slug": "gpt-6.2-sol",
					"default_reasoning_level": "none",
					"minimal_client_version": "0.174.0",
					"supported_reasoning_levels": [
						{"effort": "medium", "description": "Medium"},
						{"effort": "high", "description": "High"}
					],
					"model_messages": {
						"instructions_template": "You are Codex, an agent based on GPT-6. Healthy."
					}
				}
			]
		}`)

		out, err := completeAPIKeyCodexModelsManifestMetadata(partialManifest, false, acc)
		require.NoError(t, err)

		var env struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(out, &env))
		m := env.Models[0]
		require.Equal(t, "medium", m["default_reasoning_level"])
		require.Len(t, m["supported_reasoning_levels"].([]any), 2)
	})
}
