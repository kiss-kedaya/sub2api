package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildCodexModelsManifestForGroupCorrectsOfficialAstraStaleModalities(t *testing.T) {
	t.Parallel()

	const groupID int64 = 780
	account := Account{
		ID:          1,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test"},
	}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{
			"gpt-6-astra": {ID: "gpt-6-astra", InputModalities: []string{"text"}},
		},
	})

	svc := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{
		byGroup: map[int64][]Account{groupID: {account}},
	}}

	body, err := svc.BuildCodexModelsManifestForGroup(
		context.Background(),
		&Group{ID: groupID, Platform: PlatformOpenAI},
		"",
		[]string{"gpt-6-astra"},
	)
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, body)
	require.Len(t, models, 1)
	require.Equal(t, []any{"text", "image"}, models[0]["input_modalities"])
}

func TestBuildCodexModelsManifestForGroupPreservesCompatibleAstraTextOnlyMetadata(t *testing.T) {
	t.Parallel()

	const groupID int64 = 781
	account := Account{
		ID:          2,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://relay.example.test/v1"},
	}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{
			"gpt-6-astra": {ID: "gpt-6-astra", InputModalities: []string{"text"}},
		},
	})

	svc := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{
		byGroup: map[int64][]Account{groupID: {account}},
	}}

	body, err := svc.BuildCodexModelsManifestForGroup(
		context.Background(),
		&Group{ID: groupID, Platform: PlatformOpenAI},
		"",
		[]string{"gpt-6-astra"},
	)
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, body)
	require.Len(t, models, 1)
	require.Equal(t, []any{"text"}, models[0]["input_modalities"])
}

func TestBuildCodexModelsManifestForGroupPreservesAstraAudioModality(t *testing.T) {
	t.Parallel()

	const groupID int64 = 782
	account := Account{
		ID:          3,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://relay.example.test/v1"},
	}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{
			"gpt-6.3-astra": {ID: "gpt-6.3-astra", InputModalities: []string{"text", "image", "audio"}},
		},
	})

	svc := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{
		byGroup: map[int64][]Account{groupID: {account}},
	}}

	body, err := svc.BuildCodexModelsManifestForGroup(
		context.Background(),
		&Group{ID: groupID, Platform: PlatformOpenAI},
		"",
		[]string{"gpt-6.3-astra"},
	)
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, body)
	require.Len(t, models, 1)
	require.Equal(t, []any{"text", "image", "audio"}, models[0]["input_modalities"])
}

func TestBuildCodexModelsManifestForGroupAnthropicAudioOnlyAstraFailsClosedToText(t *testing.T) {
	t.Parallel()

	const groupID int64 = 783
	account := Account{
		ID:          5,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
	}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{
			"gpt-6.3-astra": {ID: "gpt-6.3-astra", InputModalities: []string{"audio"}},
		},
	})

	svc := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{
		byGroup: map[int64][]Account{groupID: {account}},
	}}

	body, err := svc.BuildCodexModelsManifestForGroup(
		context.Background(),
		&Group{ID: groupID, Platform: PlatformAnthropic},
		"",
		[]string{"gpt-6.3-astra"},
	)
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, body)
	require.Len(t, models, 1)
	require.Equal(t, []any{"text"}, models[0]["input_modalities"])
}

func TestCompleteAPIKeyCodexModelsManifestPreservesOfficialAstraAudioModality(t *testing.T) {
	t.Parallel()

	account := &Account{
		ID:          4,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
	}

	raw := []byte(`{"models":[{"slug":"gpt-6.3-astra","input_modalities":["text","image","audio"]}]}`)
	completed, err := completeAPIKeyCodexModelsManifestMetadata(raw, true, account)
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, completed)
	require.Len(t, models, 1)
	require.Equal(t, []any{"text", "image", "audio"}, models[0]["input_modalities"])

	stale := []byte(`{"models":[{"slug":"gpt-6.3-astra","input_modalities":["text"]}]}`)
	repaired, err := completeAPIKeyCodexModelsManifestMetadata(stale, true, account)
	require.NoError(t, err)
	repairedModels := decodeCodexManifestModels(t, repaired)
	require.Len(t, repairedModels, 1)
	require.Equal(t, []any{"text", "image"}, repairedModels[0]["input_modalities"])
}

func TestBuildCodexModelsManifestForGroupAnthropicMissingMetadataFailsClosedWhilePreservingClaudeImageUpgrade(t *testing.T) {
	t.Parallel()

	const groupID int64 = 784
	accWithMeta := Account{
		ID:          11,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key"},
	}
	accWithMeta.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{
			"deepseek-v4-pro": {ID: "deepseek-v4-pro", InputModalities: []string{"text", "image", "audio"}},
		},
	})
	accMissingMeta := Account{
		ID:          12,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key"},
	}

	svc := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{
		byGroup: map[int64][]Account{groupID: {accWithMeta, accMissingMeta}},
	}}

	body, err := svc.BuildCodexModelsManifestForGroup(
		context.Background(),
		&Group{ID: groupID, Platform: PlatformAnthropic},
		"",
		[]string{"deepseek-v4-pro", "claude-sonnet-4-5"},
	)
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, body)
	require.Len(t, models, 2)
	bySlug := map[string]map[string]any{}
	for _, m := range models {
		slug, _ := m["slug"].(string)
		bySlug[slug] = m
	}
	require.Equal(t, []any{"text"}, bySlug["deepseek-v4-pro"]["input_modalities"],
		"Anthropic non-Claude model with missingMetadata must fail closed to text-only instead of leaking builtin image/audio modalities")
	require.Equal(t, []any{"text", "image"}, bySlug["claude-sonnet-4-5"]["input_modalities"],
		"Anthropic Claude model with missingMetadata must still preserve imageInputModels upgrade")
}
