package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

func extractCodexModelEfforts(t *testing.T, model map[string]any) []string {
	t.Helper()
	rawLevels, ok := model["supported_reasoning_levels"].([]any)
	require.True(t, ok, "supported_reasoning_levels must be an array")
	efforts := make([]string, 0, len(rawLevels))
	for _, item := range rawLevels {
		m, ok := item.(map[string]any)
		require.True(t, ok)
		effort, ok := m["effort"].(string)
		require.True(t, ok)
		efforts = append(efforts, effort)
	}
	return efforts
}

func extractCodexModelInstructionsTemplate(t *testing.T, model map[string]any) (map[string]any, string) {
	t.Helper()
	msgs, ok := model["model_messages"].(map[string]any)
	require.True(t, ok, "model_messages must be an object")
	tmpl, ok := msgs["instructions_template"].(string)
	require.True(t, ok, "instructions_template must be a string")
	return msgs, tmpl
}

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
			require.Equal(t, wantEfforts, extractCodexModelEfforts(t, parsed))

			_, tmpl := extractCodexModelInstructionsTemplate(t, parsed)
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
					"default_reasoning_level": "high",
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
			require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra"}, extractCodexModelEfforts(t, m))

			msgs, tmpl := extractCodexModelInstructionsTemplate(t, m)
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
			require.Len(t, extractCodexModelEfforts(t, m), 6)
			_, tmpl := extractCodexModelInstructionsTemplate(t, m)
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
		require.Equal(t, []string{"medium", "high", "ultra"}, extractCodexModelEfforts(t, m))
		_, tmpl := extractCodexModelInstructionsTemplate(t, m)
		require.Equal(t, customGPT6Template, tmpl)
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
		require.Equal(t, []string{"medium", "high"}, extractCodexModelEfforts(t, m))
	})
}

type gpt62CodexModelsAccountRepoStub struct {
	AccountRepository
	accounts []Account
}

func (s *gpt62CodexModelsAccountRepoStub) ListSchedulableByGroupID(_ context.Context, _ int64) ([]Account, error) {
	return s.accounts, nil
}

func (s *gpt62CodexModelsAccountRepoStub) ListModelAvailabilityCandidates(_ context.Context, _ *int64, _ []string, _ bool) ([]Account, error) {
	return s.accounts, nil
}

func TestBuildGroupConfiguredCodexModelsManifest_GPT62DisablesResponsesLiteForRelayAPIKeyAndPreservesConflicts(t *testing.T) {
	t.Run("relay_apikey_group_manifest_disables_use_responses_lite", func(t *testing.T) {
		group := &Group{
			ID:       901,
			Platform: PlatformOpenAI,
		}
		relayAcc := Account{
			ID:          1,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":       "test-key-must-not-leak",
				"base_url":      "https://relay.example.com/v1",
				"model_mapping": map[string]any{"gpt-6.2-sol": "gpt-6.2-sol"},
			},
		}
		svc := &OpenAIGatewayService{
			accountRepo: &gpt62CodexModelsAccountRepoStub{accounts: []Account{relayAcc}},
		}
		manifest, ok, err := svc.BuildGroupConfiguredCodexModelsManifest(context.Background(), group, "")
		require.NoError(t, err)
		require.True(t, ok)

		var env struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(manifest.Body, &env))
		require.Len(t, env.Models, 1)
		require.Equal(t, "gpt-6.2-sol", env.Models[0]["slug"])
		require.Equal(t, false, env.Models[0]["use_responses_lite"], "relay API-key group manifest must disable Responses Lite for GPT-6.2")
		require.Equal(t, "low", env.Models[0]["default_reasoning_level"])
		require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra"}, extractCodexModelEfforts(t, env.Models[0]))
	})

	t.Run("preserves_reasoning_conflict_empty_list_in_group_manifest", func(t *testing.T) {
		group := &Group{
			ID:       902,
			Platform: PlatformOpenAI,
		}
		reasoningTrue := true
		accA := Account{
			ID:          10,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":       "test-key-must-not-leak-a",
				"base_url":      "https://relay-a.example.com/v1",
				"model_mapping": map[string]any{"gpt-6.2-sol": "gpt-6.2-sol"},
			},
			Extra: map[string]any{},
		}
		accA.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
			Models: map[string]UpstreamModelMetadata{
				"gpt-6.2-sol": {
					ID:                       "gpt-6.2-sol",
					Reasoning:                &reasoningTrue,
					DefaultReasoningLevel:    "medium",
					SupportedReasoningLevels: []string{"medium"},
				},
			},
		})
		accB := Account{
			ID:          11,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":       "test-key-must-not-leak-b",
				"base_url":      "https://relay-b.example.com/v1",
				"model_mapping": map[string]any{"gpt-6.2-sol": "gpt-6.2-sol"},
			},
			Extra: map[string]any{},
		}
		accB.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
			Models: map[string]UpstreamModelMetadata{
				"gpt-6.2-sol": {
					ID:                       "gpt-6.2-sol",
					Reasoning:                &reasoningTrue,
					DefaultReasoningLevel:    "high",
					SupportedReasoningLevels: []string{"high"},
				},
			},
		})
		svc := &OpenAIGatewayService{
			accountRepo: &gpt62CodexModelsAccountRepoStub{accounts: []Account{accA, accB}},
		}
		manifest, ok, err := svc.BuildGroupConfiguredCodexModelsManifest(context.Background(), group, "")
		require.NoError(t, err)
		require.True(t, ok)

		var env struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(manifest.Body, &env))
		require.Len(t, env.Models, 1)
		require.Empty(t, extractCodexModelEfforts(t, env.Models[0]), "intentional reasoningConflict empty intersection must not be refilled")
		_, hasDefault := env.Models[0]["default_reasoning_level"]
		require.False(t, hasDefault)
	})

	t.Run("repairs_degraded_none_only_snapshot_in_group_manifest", func(t *testing.T) {
		group := &Group{
			ID:       903,
			Platform: PlatformOpenAI,
		}
		reasoningTrue := true
		degradedAcc := Account{
			ID:          12,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":       "test-key-must-not-leak-c",
				"base_url":      "https://relay-c.example.com/v1",
				"model_mapping": map[string]any{"gpt-6.2-sol": "gpt-6.2-sol"},
			},
			Extra: map[string]any{},
		}
		degradedAcc.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
			Models: map[string]UpstreamModelMetadata{
				"gpt-6.2-sol": {
					ID:                       "gpt-6.2-sol",
					Reasoning:                &reasoningTrue,
					DefaultReasoningLevel:    "none",
					SupportedReasoningLevels: []string{"none"},
				},
			},
		})
		svc := &OpenAIGatewayService{
			accountRepo: &gpt62CodexModelsAccountRepoStub{accounts: []Account{degradedAcc}},
		}
		manifest, ok, err := svc.BuildGroupConfiguredCodexModelsManifest(context.Background(), group, "")
		require.NoError(t, err)
		require.True(t, ok)

		var env struct {
			Models []map[string]any `json:"models"`
		}
		require.NoError(t, json.Unmarshal(manifest.Body, &env))
		require.Len(t, env.Models, 1)
		require.Equal(t, "gpt-6.2-sol", env.Models[0]["slug"])
		require.Equal(t, "low", env.Models[0]["default_reasoning_level"])
		require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra"}, extractCodexModelEfforts(t, env.Models[0]))
		require.Equal(t, false, env.Models[0]["use_responses_lite"])
	})

	t.Run("completeAll_true_matches_false_when_gpt62_reasoning_levels_absent", func(t *testing.T) {
		raw := []byte(`{"models":[{"slug":"gpt-6.2-sol","default_reasoning_level":"high"}]}`)
		acc := &Account{
			ID:          13,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak-d", "base_url": "https://relay-d.example.com/v1"},
		}
		completedAll, err := completeAPIKeyCodexModelsManifestMetadata(raw, true, acc)
		require.NoError(t, err)
		completedPartial, err := completeAPIKeyCodexModelsManifestMetadata(raw, false, acc)
		require.NoError(t, err)

		for label, body := range map[string][]byte{"completeAll=true": completedAll, "completeAll=false": completedPartial} {
			var env struct {
				Models []map[string]any `json:"models"`
			}
			require.NoError(t, json.Unmarshal(body, &env), label)
			require.Len(t, env.Models, 1, label)
			require.Equal(t, "low", env.Models[0]["default_reasoning_level"], "%s must reset default_reasoning_level to official low when levels were absent", label)
			require.Equal(t, []string{"low", "medium", "high", "xhigh", "max", "ultra"}, extractCodexModelEfforts(t, env.Models[0]), label)
		}
	})
}
