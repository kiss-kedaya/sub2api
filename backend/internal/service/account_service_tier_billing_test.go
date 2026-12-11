//go:build unit

package service

import (
	"context"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func TestAccount_IgnoresOpenAIDefaultServiceTierDowngrade(t *testing.T) {
	require.False(t, (*Account)(nil).IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())
	require.False(t, (*Account)(nil).IgnoresOpenAIDefaultServiceTierDowngrade())

	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	require.False(t, oauth.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())
	require.True(t, oauth.IgnoresOpenAIDefaultServiceTierDowngrade())

	setupToken := &Account{Platform: PlatformOpenAI, Type: AccountTypeSetupToken}
	require.False(t, setupToken.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())
	require.True(t, setupToken.IgnoresOpenAIDefaultServiceTierDowngrade())

	apiKeyDefault := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.False(t, apiKeyDefault.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())
	require.False(t, apiKeyDefault.IgnoresOpenAIDefaultServiceTierDowngrade())

	apiKeyEnabled := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true},
	}
	require.True(t, apiKeyEnabled.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())
	require.True(t, apiKeyEnabled.IgnoresOpenAIDefaultServiceTierDowngrade())

	apiKeyNonBool := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: "true"},
	}
	require.False(t, apiKeyNonBool.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())
	require.False(t, apiKeyNonBool.IgnoresOpenAIDefaultServiceTierDowngrade())

	nonOpenAI := &Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true},
	}
	require.False(t, nonOpenAI.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())
	require.False(t, nonOpenAI.IgnoresOpenAIDefaultServiceTierDowngrade())
}

func TestOpenAIIgnoreDefaultServiceTierDowngrade_ValidationAndNormalization(t *testing.T) {
	t.Run("validate rejects non-bool on openai", func(t *testing.T) {
		err := ValidateOpenAIIgnoreDefaultServiceTierDowngradeExtra(PlatformOpenAI, map[string]any{
			OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: "yes",
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "must be a boolean")
	})

	t.Run("validate account extra rejects non-apikey openai", func(t *testing.T) {
		err := ValidateOpenAIIgnoreDefaultServiceTierDowngradeAccountExtra(PlatformOpenAI, AccountTypeOAuth, map[string]any{
			OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "only supported for OpenAI API-key")

		require.NoError(t, ValidateOpenAIIgnoreDefaultServiceTierDowngradeAccountExtra(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
			OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true,
		}))
	})

	t.Run("normalize keeps true for apikey and deletes false or non-apikey", func(t *testing.T) {
		kept, err := normalizeOpenAIIgnoreDefaultServiceTierDowngradeExtra(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
			OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true,
			"other": "v",
		})
		require.NoError(t, err)
		require.Equal(t, true, kept[OpenAIIgnoreDefaultServiceTierDowngradeExtraKey])
		require.Equal(t, "v", kept["other"])

		strippedFalse, err := normalizeOpenAIIgnoreDefaultServiceTierDowngradeExtra(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
			OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: false,
		})
		require.NoError(t, err)
		require.NotContains(t, strippedFalse, OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)

		strippedOAuth, err := normalizeOpenAIIgnoreDefaultServiceTierDowngradeExtra(PlatformOpenAI, AccountTypeOAuth, map[string]any{
			OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true,
		})
		require.NoError(t, err)
		require.NotContains(t, strippedOAuth, OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)
	})

	t.Run("bulk settings require openai apikey targets", func(t *testing.T) {
		input := &BulkUpdateAccountsInput{
			AccountIDs: []int64{1, 2},
			Extra:      map[string]any{OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true},
		}
		settings, err := normalizeBulkOpenAISettings(input)
		require.NoError(t, err)
		require.True(t, settings.ignoreDefaultServiceTierDowngrade)

		_, err = validateBulkOpenAISettingsTargets(input, settings, map[int64]*Account{
			1: {ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			2: {ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "OpenAI API-key")

		_, err = validateBulkOpenAISettingsTargets(input, settings, map[int64]*Account{
			1: {ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			2: {ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		})
		require.NoError(t, err)
	})

	t.Run("crs merge preserves opt-in on apikey and strips on oauth", func(t *testing.T) {
		apiKeyMerged, err := mergeCRSOpenAIExtra(AccountTypeAPIKey, map[string]any{
			OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true,
		}, nil)
		require.NoError(t, err)
		require.Equal(t, true, apiKeyMerged[OpenAIIgnoreDefaultServiceTierDowngradeExtraKey])

		oauthMerged, err := mergeCRSOpenAIExtra(AccountTypeOAuth, map[string]any{
			OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true,
		}, nil)
		require.NoError(t, err)
		require.NotContains(t, oauthMerged, OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)
	})
}

func TestSubsiteSelfOperatedAccount_OpenAIIgnoreDefaultServiceTierDowngrade(t *testing.T) {
	subsite := &Subsite{ID: 88, OwnerUserID: 102, Status: SubsiteStatusActive}
	repo := newM2ProbeConsoleAccountRepo()
	consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(repo, nil, nil)

	// Invalid non-bool value must fail with 400.
	_, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 102, SubsiteSelfOperatedAccountCreateInput{
		Name:        "BadFlag",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		Extra:       map[string]any{OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: "true"},
	})
	require.Error(t, err)
	require.Equal(t, "OPENAI_IGNORE_DEFAULT_SERVICE_TIER_DOWNGRADE_INVALID", infraerrors.Reason(err))

	// Valid opt-in on OpenAI API key is persisted.
	created, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 102, SubsiteSelfOperatedAccountCreateInput{
		Name:        "RelayKey",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		Extra:       map[string]any{OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true},
	})
	require.NoError(t, err)
	require.True(t, created.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())

	// Turning it off via false removes the key.
	updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: false},
	})
	require.NoError(t, err)
	require.False(t, updated.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())
	require.NotContains(t, updated.Extra, OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)

	// Re-enabling then switching account type to OAuth strips the key even when Extra is omitted.
	reEnabled, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true},
	})
	require.NoError(t, err)
	require.True(t, reEnabled.IsOpenAIIgnoreDefaultServiceTierDowngradeEnabled())

	oauthType := AccountTypeOAuth
	switched, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Type: &oauthType,
	})
	require.NoError(t, err)
	require.NotContains(t, switched.Extra, OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)

	// DuplicateOwnerSelfOperatedAccount preserves opt-in on API key and strips on non-API key.
	dupExtraAPIKey, err := normalizeOpenAIIgnoreDefaultServiceTierDowngradeExtra(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		OpenAIIgnoreDefaultServiceTierDowngradeExtraKey: true,
	})
	require.NoError(t, err)
	require.Equal(t, true, dupExtraAPIKey[OpenAIIgnoreDefaultServiceTierDowngradeExtraKey])
}
