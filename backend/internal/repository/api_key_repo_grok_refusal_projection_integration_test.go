//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGetByKeyForAuthCarriesGroupGrokModerationRefusalPriceZero(t *testing.T) {
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	zero := 0.0
	group := mustCreateGroup(t, integrationEntClient, &service.Group{
		Name:                       fmt.Sprintf("grok-refusal-proj-%d", suffix),
		Platform:                   service.PlatformGrok,
		RateMultiplier:             0.14,
		GrokModerationRefusalPrice: &zero,
	})
	user := mustCreateUser(t, integrationEntClient, &service.User{
		Email:       fmt.Sprintf("grok-refusal-proj-%d@example.com", suffix),
		Concurrency: 5,
	})
	groupID := group.ID
	keyValue := fmt.Sprintf("test-grok-refusal-proj-%d", suffix)
	apiKeyRepo := NewAPIKeyRepository(integrationEntClient, integrationDB)
	key := &service.APIKey{
		UserID:  user.ID,
		GroupID: &groupID,
		Key:     keyValue,
		Name:    "grok-refusal-proj",
		Status:  service.StatusActive,
	}
	require.NoError(t, apiKeyRepo.Create(ctx, key))
	t.Cleanup(func() {
		_, err := integrationDB.ExecContext(ctx, "DELETE FROM auth_cache_invalidation_outbox WHERE cache_key = encode(sha256(convert_to($1, 'UTF8')), 'hex')", keyValue)
		require.NoError(t, err)
		_, err = integrationDB.ExecContext(ctx, "DELETE FROM api_keys WHERE id = $1", key.ID)
		require.NoError(t, err)
		_, err = integrationDB.ExecContext(ctx, "DELETE FROM users WHERE id = $1", user.ID)
		require.NoError(t, err)
		_, err = integrationDB.ExecContext(ctx, "DELETE FROM groups WHERE id = $1", group.ID)
		require.NoError(t, err)
	})

	groupRepo := NewGroupRepository(integrationEntClient, integrationDB)
	fetchedGroup, err := groupRepo.GetByID(ctx, group.ID)
	require.NoError(t, err)
	require.NotNil(t, fetchedGroup.GrokModerationRefusalPrice)
	require.Zero(t, *fetchedGroup.GrokModerationRefusalPrice)

	got, err := apiKeyRepo.GetByKeyForAuth(ctx, keyValue)
	require.NoError(t, err)
	require.NotNil(t, got.Group)
	require.NotNil(t, got.Group.GrokModerationRefusalPrice)
	require.Zero(t, *got.Group.GrokModerationRefusalPrice)
	require.Zero(t, service.GrokModerationRefusalBilledCost(got.Group))
}
