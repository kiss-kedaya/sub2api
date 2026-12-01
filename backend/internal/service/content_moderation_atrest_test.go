package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/stretchr/testify/require"
)

func TestContentModerationConfigAtRestEncryptionAndPlaintextCompatibility(t *testing.T) {
	t.Run("disabled without key writes plaintext and reads legacy plaintext", func(t *testing.T) {
		atrest.Reset()
		t.Cleanup(atrest.Reset)

		repo := &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyContentModerationConfig: `{"enabled":true,"mode":"pre_block","api_key":"legacy-moderation-key","base_url":"https://openai.example","model":"omni"}`,
		}}
		svc := &ContentModerationService{settingRepo: repo}

		cfg, err := svc.loadConfig(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"legacy-moderation-key"}, cfg.APIKeys)

		keys := []string{"new-plain-moderation-key"}
		mode := contentModerationAPIKeysModeReplace
		view, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{
			APIKeys:     &keys,
			APIKeysMode: mode,
		})
		require.NoError(t, err)
		require.Equal(t, 1, view.APIKeyCount)
		require.Contains(t, repo.values[SettingKeyContentModerationConfig], "new-plain-moderation-key")
		require.NotContains(t, repo.values[SettingKeyContentModerationConfig], atrest.Prefix)

		// Reject ambiguous enc:v2:-prefixed plaintext keys when sealing is disabled.
		badKeys := []string{atrest.Prefix + "literal-while-disabled"}
		_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{
			APIKeys:     &badKeys,
			APIKeysMode: mode,
		})
		require.Error(t, err)
	})

	t.Run("sealing enabled encrypts openai and typesafe keys at rest and keeps runtime decrypted", func(t *testing.T) {
		configureServiceAtRest(t, true)

		repo := &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyRiskControlEnabled:      "true",
			SettingKeyContentModerationConfig: `{"enabled":true,"mode":"pre_block","api_key":"legacy-openai-mod-secret","base_url":"https://openai.example","model":"omni"}`,
		}}
		svc := &ContentModerationService{settingRepo: repo}

		// Prime runtime snapshot from legacy plaintext config.
		snap, err := svc.refreshRuntimeSnapshot(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"legacy-openai-mod-secret"}, snap.config.APIKeys)

		// Update TypeSafe profile while keeping legacy OpenAI key; both engines must encrypt on save.
		engine := ContentModerationEngineTypeSafe
		tsBase := "https://typesafe.example"
		tsModel := "jev-test"
		tsKeys := []string{"typesafe-mod-secret-alpha", "typesafe-mod-secret-beta"}
		view, err := svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{
			Engine:  &engine,
			BaseURL: &tsBase,
			Model:   &tsModel,
			APIKeys: &tsKeys,
		})
		require.NoError(t, err)

		rawStored := repo.values[SettingKeyContentModerationConfig]
		require.NotContains(t, rawStored, "legacy-openai-mod-secret")
		require.NotContains(t, rawStored, "typesafe-mod-secret-alpha")
		require.NotContains(t, rawStored, "typesafe-mod-secret-beta")
		require.Contains(t, rawStored, `"base_url":"https://openai.example"`)
		require.Contains(t, rawStored, `"base_url":"https://typesafe.example"`)

		var stored ContentModerationConfig
		require.NoError(t, json.Unmarshal([]byte(rawStored), &stored))
		require.Len(t, stored.APIKeys, 1)
		require.True(t, atrest.IsEncrypted(stored.APIKeys[0]))
		require.NotNil(t, stored.TypeSafe)
		require.Len(t, stored.TypeSafe.APIKeys, 2)
		require.True(t, atrest.IsEncrypted(stored.TypeSafe.APIKeys[0]))
		require.True(t, atrest.IsEncrypted(stored.TypeSafe.APIKeys[1]))

		// Masked view and key hashes must reflect plaintext keys (not ciphertext).
		require.Equal(t, 2, view.APIKeyCount)
		require.Len(t, view.APIKeyStatuses, 2)
		require.Equal(t, scopedModerationKeyHash("typesafe-mod-secret-alpha", ContentModerationEngineTypeSafe), view.APIKeyStatuses[0].KeyHash)
		require.Equal(t, 1, view.EngineConfigs[ContentModerationEngineOpenAI].APIKeyCount)
		require.Equal(t, scopedModerationKeyHash("legacy-openai-mod-secret", ContentModerationEngineOpenAI), view.EngineConfigs[ContentModerationEngineOpenAI].APIKeyStatuses[0].KeyHash)

		// Runtime snapshot kept plaintext keys in memory and matches persisted digest.
		refreshedSnap, err := svc.refreshRuntimeSnapshot(context.Background())
		require.NoError(t, err)
		require.Equal(t, tsKeys, refreshedSnap.config.APIKeys)

		// Fresh service cold-reads and decrypts both engine profiles from persisted JSON.
		freshSvc := &ContentModerationService{settingRepo: repo}
		loaded, err := freshSvc.loadConfig(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"legacy-openai-mod-secret"}, loaded.APIKeys)
		require.NotNil(t, loaded.TypeSafe)
		require.Equal(t, tsKeys, loaded.TypeSafe.APIKeys)

		freshView, err := freshSvc.GetConfig(context.Background())
		require.NoError(t, err)
		require.Equal(t, scopedModerationKeyHash("typesafe-mod-secret-alpha", ContentModerationEngineTypeSafe), freshView.APIKeyStatuses[0].KeyHash)

		// A literal plaintext API key starting with enc:v2: must still be encrypted
		// on save so subsequent reads decrypt back cleanly instead of failing closed.
		literalPrefixKey := atrest.Prefix + "literal-moderation-key"
		prefixKeys := []string{literalPrefixKey}
		mode := contentModerationAPIKeysModeReplace
		_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{
			APIKeys:     &prefixKeys,
			APIKeysMode: mode,
		})
		require.NoError(t, err)
		require.NotContains(t, repo.values[SettingKeyContentModerationConfig], literalPrefixKey)
		reloadedPrefix, err := freshSvc.loadConfig(context.Background())
		require.NoError(t, err)
		require.NotNil(t, reloadedPrefix.TypeSafe)
		require.Equal(t, []string{literalPrefixKey}, reloadedPrefix.TypeSafe.APIKeys)
	})

	t.Run("key configured with sealing disabled decrypts historical ciphertext and writes plaintext", func(t *testing.T) {
		configureServiceAtRest(t, true)
		encLegacyKey, err := atrest.EncryptString("hist-legacy-key")
		require.NoError(t, err)
		encOpenAIKey, err := atrest.EncryptString("hist-openai-key")
		require.NoError(t, err)
		encTypeSafeKey, err := atrest.EncryptString("hist-typesafe-key")
		require.NoError(t, err)

		histRaw, err := json.Marshal(ContentModerationConfig{
			Enabled: true,
			Mode:    ContentModerationModeObserve,
			BaseURL: "https://openai.example",
			Model:   "omni",
			APIKey:  encLegacyKey,
			APIKeys: []string{encOpenAIKey},
			TypeSafe: &ContentModerationEngineConfig{
				BaseURL: "https://typesafe.example",
				Model:   "jev-latest",
				APIKeys: []string{encTypeSafeKey},
			},
		})
		require.NoError(t, err)

		configureServiceAtRest(t, false)
		repo := &contentModerationTestSettingRepo{values: map[string]string{
			SettingKeyContentModerationConfig: string(histRaw),
		}}
		svc := &ContentModerationService{settingRepo: repo}

		loaded, err := svc.loadConfig(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"hist-openai-key", "hist-legacy-key"}, loaded.APIKeys)
		require.NotNil(t, loaded.TypeSafe)
		require.Equal(t, []string{"hist-typesafe-key"}, loaded.TypeSafe.APIKeys)

		// Saving with sealing disabled writes plaintext.
		enabled := true
		_, err = svc.UpdateConfig(context.Background(), UpdateContentModerationConfigInput{Enabled: &enabled})
		require.NoError(t, err)
		require.Contains(t, repo.values[SettingKeyContentModerationConfig], "hist-openai-key")
		require.Contains(t, repo.values[SettingKeyContentModerationConfig], "hist-typesafe-key")
		require.NotContains(t, repo.values[SettingKeyContentModerationConfig], atrest.Prefix)
	})

	t.Run("fail closed on undecryptable api_key, api_keys, or typesafe.api_keys", func(t *testing.T) {
		configureServiceAtRest(t, true)
		encKey, err := atrest.EncryptString("secret-moderation-key")
		require.NoError(t, err)

		cases := []struct {
			name    string
			payload string
		}{
			{
				name:    "legacy api_key without key",
				payload: `{"enabled":true,"api_key":"` + encKey + `"}`,
			},
			{
				name:    "openai api_keys without key",
				payload: `{"enabled":true,"api_keys":["` + encKey + `"]}`,
			},
			{
				name:    "typesafe api_keys without key",
				payload: `{"enabled":true,"typesafe":{"base_url":"https://typesafe.example","model":"jev-latest","api_keys":["` + encKey + `"]}}`,
			},
		}

		atrest.Reset()
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := parseContentModerationConfig(tc.payload)
				require.ErrorIs(t, err, atrest.ErrNoKey)
			})
		}

		configureServiceAtRest(t, true)
		corruptCases := []string{
			`{"enabled":true,"api_key":"enc:v2:broken"}`,
			`{"enabled":true,"api_keys":["enc:v2:broken"]}`,
			`{"enabled":true,"typesafe":{"base_url":"https://typesafe.example","model":"jev-latest","api_keys":["enc:v2:broken"]}}`,
		}
		for _, payload := range corruptCases {
			_, err := parseContentModerationConfig(payload)
			require.ErrorIs(t, err, atrest.ErrDecrypt)
		}
	})
}
