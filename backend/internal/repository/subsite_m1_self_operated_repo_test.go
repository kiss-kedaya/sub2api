//go:build unit

package repository

import (
	"context"
	"testing"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbaccountgroup "github.com/Wei-Shaw/sub2api/ent/accountgroup"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupRepo_GetByIDForSubsite_HydratesOnlyOwnedBoundAccounts(t *testing.T) {
	client := newSelfOperatedSQLiteClient(t, "file:m1_group_bound_iso?mode=memory&cache=shared")
	ctx := context.Background()

	groupRepo := newGroupRepositoryWithSQL(client, nil)
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)

	sub1 := int64(101)
	sub2 := int64(202)

	g1 := &service.Group{
		Name:                    "sub1-op-group",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.5,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: ptrString(service.SubsiteFundingModeBalanceOnly),
	}
	require.NoError(t, groupRepo.Create(ctx, g1))

	rate1 := 1.75
	acc1 := &service.Account{
		Name:           "sub1-acc-1",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Credentials:    map[string]any{"api_key": "test-key-must-not-leak-sub1"},
		Extra:          map[string]any{"internal_secret": "do-not-expose"},
		Concurrency:    5,
		Priority:       10,
		RateMultiplier: &rate1,
		Status:         service.StatusActive,
		Schedulable:    true,
		SubsiteID:      &sub1,
	}
	require.NoError(t, accountRepo.Create(ctx, acc1))

	rate2 := 3.50
	accForeign := &service.Account{
		Name:           "sub2-foreign-acc",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Credentials:    map[string]any{"api_key": "test-key-must-not-leak-sub2"},
		Concurrency:    5,
		Priority:       1,
		RateMultiplier: &rate2,
		Status:         service.StatusActive,
		Schedulable:    true,
		SubsiteID:      &sub2,
	}
	require.NoError(t, accountRepo.Create(ctx, accForeign))

	// Manually insert both owned and foreign accounts into account_groups to simulate tampering.
	_, err := client.AccountGroup.Create().SetAccountID(acc1.ID).SetGroupID(g1.ID).SetPriority(2).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(accForeign.ID).SetGroupID(g1.ID).SetPriority(1).Save(ctx)
	require.NoError(t, err)

	gotGroup, err := groupRepo.GetByIDForSubsite(ctx, g1.ID, sub1)
	require.NoError(t, err)
	require.Len(t, gotGroup.AccountGroups, 1, "foreign subsite account must never hydrate")
	require.Equal(t, acc1.ID, gotGroup.AccountGroups[0].AccountID)
	require.Equal(t, 2, gotGroup.AccountGroups[0].Priority)
	require.NotNil(t, gotGroup.AccountGroups[0].Account)
	require.InDelta(t, 1.75, gotGroup.AccountGroups[0].Account.BillingRateMultiplier(), 1e-9)
	require.Nil(t, gotGroup.AccountGroups[0].Account.Credentials)
	require.Nil(t, gotGroup.AccountGroups[0].Account.Extra)
	require.Nil(t, gotGroup.AccountGroups[0].Account.Proxy)

	// Account GetByIDForSubsite also hydrates AccountGroups
	gotAcc, err := accountRepo.GetByIDForSubsite(ctx, acc1.ID, sub1)
	require.NoError(t, err)
	require.Equal(t, []int64{g1.ID}, gotAcc.GroupIDs)
	require.Len(t, gotAcc.AccountGroups, 1)
}

func TestGroupAndAccountRepo_DuplicateAndBatchIsolation_SQLite(t *testing.T) {
	client := newSelfOperatedSQLiteClient(t, "file:m1_batch_iso?mode=memory&cache=shared")
	ctx := context.Background()

	groupRepo := newGroupRepositoryWithSQL(client, nil)
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)

	sub1 := int64(101)
	sub2 := int64(202)

	g1 := &service.Group{
		Name:                    "g-src",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.2,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: ptrString(service.SubsiteFundingModeBonusOnly),
	}
	gForeign := &service.Group{
		Name:                    "g-foreign",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.0,
		SubsiteID:               &sub2,
		SelfOperatedFundingMode: ptrString(service.SubsiteFundingModeBalanceOnly),
	}
	require.NoError(t, groupRepo.Create(ctx, g1))
	require.NoError(t, groupRepo.Create(ctx, gForeign))

	a1 := &service.Account{
		Name:         "a1-err",
		Platform:     service.PlatformOpenAI,
		Type:         service.AccountTypeAPIKey,
		Credentials:  map[string]any{"api_key": "test-key-must-not-leak-a1"},
		Concurrency:  5,
		Priority:     1,
		Status:       service.StatusError,
		ErrorMessage: "upstream boom",
		Schedulable:  false,
		SubsiteID:    &sub1,
	}
	aForeign := &service.Account{
		Name:        "a-foreign",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-a2"},
		Concurrency: 5,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub2,
	}
	require.NoError(t, accountRepo.Create(ctx, a1))
	require.NoError(t, accountRepo.Create(ctx, aForeign))

	// Bind both a1 and foreign account to g1, then duplicate g1 via CreateFromSourceForSubsite
	_, err := client.AccountGroup.Create().SetAccountID(a1.ID).SetGroupID(g1.ID).SetPriority(5).Save(ctx)
	require.NoError(t, err)
	_, err = client.AccountGroup.Create().SetAccountID(aForeign.ID).SetGroupID(g1.ID).SetPriority(1).Save(ctx)
	require.NoError(t, err)

	gCopy := &service.Group{
		Name:                    "g-src (Copy)",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusDisabled,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.2,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: ptrString(service.SubsiteFundingModeBonusOnly),
	}
	require.NoError(t, groupRepo.CreateFromSourceForSubsite(ctx, gCopy, g1.ID, sub1))

	copiedBindings, err := client.AccountGroup.Query().Where(dbaccountgroup.GroupIDEQ(gCopy.ID)).All(ctx)
	require.NoError(t, err)
	require.Len(t, copiedBindings, 1)
	require.Equal(t, a1.ID, copiedBindings[0].AccountID)
	require.Equal(t, 5, copiedBindings[0].Priority)

	// Batch account clear_error on mixed [a1, aForeign]: only a1 is updated
	accBatchRes, err := accountRepo.BatchUpdateForSubsite(ctx, sub1, []int64{a1.ID, aForeign.ID}, "clear_error", nil)
	require.NoError(t, err)
	require.Equal(t, []int64{a1.ID}, accBatchRes.SuccessIDs)
	require.Equal(t, []int64{aForeign.ID}, accBatchRes.FailedIDs)

	reloadedA1, err := client.Account.Query().Where(dbaccount.IDEQ(a1.ID)).Only(ctx)
	require.NoError(t, err)
	require.Equal(t, service.StatusActive, reloadedA1.Status)
	if reloadedA1.ErrorMessage != nil {
		require.Equal(t, "", *reloadedA1.ErrorMessage)
	}
	require.True(t, reloadedA1.Schedulable)

	// Batch group funding_mode on mixed [g1, gForeign]: only g1 is updated, gForeign untouched
	grpBatchRes, err := groupRepo.BatchUpdateForSubsite(ctx, sub1, []int64{g1.ID, gForeign.ID}, "funding_mode", service.SubsiteFundingModeBalanceOnly)
	require.NoError(t, err)
	require.Equal(t, []int64{g1.ID}, grpBatchRes.SuccessIDs)
	require.Equal(t, []int64{gForeign.ID}, grpBatchRes.FailedIDs)

	reloadedGForeign, err := groupRepo.GetByIDForSubsite(ctx, gForeign.ID, sub2)
	require.NoError(t, err)
	require.Equal(t, service.StatusActive, reloadedGForeign.Status)
}

func ptrString(s string) *string { return &s }
