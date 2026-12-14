package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupRepository_PreservesMessagesDispatchModelConfig(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	groupRepo := newGroupRepositoryWithSQL(client, repo.sql)
	ctx := context.Background()

	group := &service.Group{
		Name:                  "openai-dispatch",
		Platform:              service.PlatformOpenAI,
		Status:                service.StatusActive,
		SubscriptionType:      service.SubscriptionTypeStandard,
		RateMultiplier:        1,
		AllowMessagesDispatch: true,
		DefaultMappedModel:    "gpt-5.4",
		VideoModelPrices: map[string]map[string]float64{
			service.VideoPriceFamilyGrokImagineVideo15: {service.VideoBillingResolution720P: 0.14},
		},
		MessagesDispatchModelConfig: service.OpenAIMessagesDispatchModelConfig{
			OpusMappedModel:   "gpt-5.4-nano",
			SonnetMappedModel: "gpt-5.3-codex",
			HaikuMappedModel:  "gpt-5.4-mini",
			ExactModelMappings: map[string]string{
				"claude-sonnet-4.5": "gpt-5.4-nano",
			},
		},
	}

	require.NoError(t, groupRepo.Create(ctx, group))
	got, err := groupRepo.GetByID(ctx, group.ID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, group.MessagesDispatchModelConfig, got.MessagesDispatchModelConfig)
	require.Equal(t, group.VideoModelPrices, got.VideoModelPrices)
}

func TestAPIKeyRepository_GetByKeyForAuth_PreservesMessagesDispatchModelConfig_SQLite(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	groupRepo := newGroupRepositoryWithSQL(client, repo.sql)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "getbykey-auth-dispatch-unit@test.com")

	group := &service.Group{
		Name:                  "g-auth-dispatch-unit",
		Platform:              service.PlatformOpenAI,
		Status:                service.StatusActive,
		SubscriptionType:      service.SubscriptionTypeStandard,
		RateMultiplier:        1,
		AllowMessagesDispatch: true,
		DefaultMappedModel:    "gpt-5.4",
		MessagesDispatchModelConfig: service.OpenAIMessagesDispatchModelConfig{
			OpusMappedModel:   "gpt-5.4-nano",
			SonnetMappedModel: "gpt-5.3-codex",
			HaikuMappedModel:  "gpt-5.4-mini",
			ExactModelMappings: map[string]string{
				"claude-sonnet-4.5": "gpt-5.4-nano",
			},
		},
	}
	require.NoError(t, groupRepo.Create(ctx, group))

	key := &service.APIKey{
		UserID:  user.ID,
		Key:     "test-getbykey-auth-dispatch-unit",
		Name:    "Dispatch Key Unit",
		GroupID: &group.ID,
		Status:  service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, key))

	got, err := repo.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.Equal(t, key.Name, got.Name)
	require.NotNil(t, got.Group)
	require.Equal(t, group.MessagesDispatchModelConfig, got.Group.MessagesDispatchModelConfig)
}

func TestAPIKeyRepository_GetByKeyForAuth_PreservesSubsiteAttributionAndDistribution_SQLite(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	groupRepo := newGroupRepositoryWithSQL(client, repo.sql)
	ctx := context.Background()
	subsiteID := int64(42)
	u, err := service.CreateUserSQL(ctx, client, &service.User{Email: "getbykey-auth-subsite-unit@test.com", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, Concurrency: 5, SubsiteID: service.UserPtr[int64](subsiteID)})
	require.NoError(t, err)

	group := &service.Group{
		Name:             "g-auth-subsite-unit",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.0,
	}
	require.NoError(t, groupRepo.Create(ctx, group))
	_, err = client.ExecContext(ctx, `UPDATE groups SET subsite_distributable = 1, subsite_min_rate_multiplier = $1 WHERE id = $2`, 1.5, group.ID)
	require.NoError(t, err)

	key := &service.APIKey{
		UserID:  u.ID,
		Key:     "test-key-auth-subsite-proj",
		Name:    "Subsite Auth Key",
		GroupID: &group.ID,
		Status:  service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, key))

	got, err := repo.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.NotNil(t, got.User)
	require.NotNil(t, got.User.SubsiteID, "GetByKeyForAuth must project user.FieldSubsiteID")
	require.Equal(t, subsiteID, *got.User.SubsiteID)
	require.NotNil(t, got.Group)
	require.True(t, got.Group.SubsiteDistributable)
	require.NotNil(t, got.Group.SubsiteMinRateMultiplier)
	require.InDelta(t, 1.5, *got.Group.SubsiteMinRateMultiplier, 1e-9)
}
