//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestEnsureSimpleModeDefaultGroups_CreatesMissingDefaults(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()

	seedCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	require.NoError(t, ensureSimpleModeDefaultGroups(seedCtx, client))

	assertGroupExists := func(name string) {
		exists, err := sqlQueryExists(seedCtx, client, `SELECT 1 FROM groups WHERE name = $1 AND deleted_at IS NULL LIMIT 1`, name)
		require.NoError(t, err)
		require.True(t, exists, "expected group %s to exist", name)
	}

	assertGroupExists(service.PlatformAnthropic + "-default")
	assertGroupExists(service.PlatformOpenAI + "-default")
	assertGroupExists(service.PlatformGemini + "-default")
	assertGroupExists(service.PlatformAntigravity + "-default-1")
	assertGroupExists(service.PlatformAntigravity + "-default-2")

	grokDefault, err := queryGroupOnly(
		seedCtx,
		client,
		`SELECT `+groupSQLColumns+` FROM groups WHERE name = $1 AND deleted_at IS NULL`,
		service.PlatformGrok+"-default",
	)
	require.NoError(t, err)
	require.True(t, grokDefault.AllowImageGeneration)
}

func TestEnsureSimpleModeDefaultGroups_BackfillsOnlyAutoCreatedGrokDefault(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	groupRepo := newGroupRepositoryWithSQL(client, tx)

	seedCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	autoDefault := &service.Group{
		Name:                 service.PlatformGrok + "-default",
		Description:          "Auto-created default group",
		Platform:             service.PlatformGrok,
		Status:               service.StatusActive,
		SubscriptionType:     service.SubscriptionTypeStandard,
		RateMultiplier:       1.0,
		IsExclusive:          false,
		AllowImageGeneration: false,
	}
	require.NoError(t, groupRepo.Create(seedCtx, autoDefault))

	operatorGroup := &service.Group{
		Name:                 "operator-grok-images-disabled-" + time.Now().Format(time.RFC3339Nano),
		Description:          "Operator-managed group",
		Platform:             service.PlatformGrok,
		Status:               service.StatusActive,
		SubscriptionType:     service.SubscriptionTypeStandard,
		RateMultiplier:       1.0,
		IsExclusive:          false,
		AllowImageGeneration: false,
	}
	require.NoError(t, groupRepo.Create(seedCtx, operatorGroup))

	require.NoError(t, ensureSimpleModeDefaultGroups(seedCtx, client))

	autoDefault, err := groupRepo.GetByIDLite(seedCtx, autoDefault.ID)
	require.NoError(t, err)
	require.True(t, autoDefault.AllowImageGeneration)

	operatorGroup, err = groupRepo.GetByIDLite(seedCtx, operatorGroup.ID)
	require.NoError(t, err)
	require.False(t, operatorGroup.AllowImageGeneration, "operator-managed false must be preserved")
}

func TestEnsureSimpleModeDefaultGroups_PreservesExplicitFalse(t *testing.T) {
	tests := []struct {
		name        string
		description string
		status      string
	}{
		{
			name:        "operator managed default",
			description: "Operator-managed group",
			status:      service.StatusActive,
		},
		{
			name:        "disabled auto-created default",
			description: simpleModeDefaultGroupDescription,
			status:      service.StatusDisabled,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			tx := testEntTx(t)
			client := tx.Client()
			groupRepo := newGroupRepositoryWithSQL(client, tx)
			grokDefault := &service.Group{
				Name:                 service.PlatformGrok + "-default",
				Description:          tt.description,
				Platform:             service.PlatformGrok,
				Status:               tt.status,
				SubscriptionType:     service.SubscriptionTypeStandard,
				RateMultiplier:       1.0,
				IsExclusive:          false,
				AllowImageGeneration: false,
			}
			require.NoError(t, groupRepo.Create(ctx, grokDefault))

			require.NoError(t, ensureSimpleModeDefaultGroups(ctx, client))

			grokDefault, err := groupRepo.GetByIDLite(ctx, grokDefault.ID)
			require.NoError(t, err)
			require.False(t, grokDefault.AllowImageGeneration)
		})
	}
}

func TestEnsureSimpleModeDefaultGroups_IgnoresSoftDeletedGroups(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()
	groupRepo := newGroupRepositoryWithSQL(client, tx)

	seedCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// Create and then soft-delete an anthropic default group.
	g := &service.Group{
		Name:             service.PlatformAnthropic + "-default",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.0,
		IsExclusive:      false,
	}
	require.NoError(t, groupRepo.Create(seedCtx, g))

	_, err := softDeleteGroups(seedCtx, client, "id = $1", g.ID)
	require.NoError(t, err)

	require.NoError(t, ensureSimpleModeDefaultGroups(seedCtx, client))

	// New active one should exist.
	count, err := sqlQueryCount(seedCtx, client, `SELECT COUNT(*) FROM groups WHERE name = $1 AND deleted_at IS NULL`, service.PlatformAnthropic+"-default")
	require.NoError(t, err)
	require.Equal(t, int64(1), count)
}

func TestEnsureSimpleModeDefaultGroups_AntigravityNeedsTwoGroupsOnlyByCount(t *testing.T) {
	ctx := context.Background()
	tx := testEntTx(t)
	client := tx.Client()

	seedCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	mustCreateGroup(t, client, &service.Group{Name: "ag-custom-1-" + time.Now().Format(time.RFC3339Nano), Platform: service.PlatformAntigravity})
	mustCreateGroup(t, client, &service.Group{Name: "ag-custom-2-" + time.Now().Format(time.RFC3339Nano), Platform: service.PlatformAntigravity})

	require.NoError(t, ensureSimpleModeDefaultGroups(seedCtx, client))

	count, err := sqlQueryCount(seedCtx, client, `SELECT COUNT(*) FROM groups WHERE platform = $1 AND deleted_at IS NULL`, service.PlatformAntigravity)
	require.NoError(t, err)
	require.GreaterOrEqual(t, count, int64(2))
}
