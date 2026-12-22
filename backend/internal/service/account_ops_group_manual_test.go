package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReconcileAccountOpsGroupsAfterCompaction(t *testing.T) {
	const site = "https://shared.example.invalid"
	accounts := []Account{
		{ID: 1, Name: "one", Extra: map[string]any{UpstreamBillingSiteExtraKey: site}},
		{ID: 2, Name: "two", Extra: map[string]any{UpstreamBillingSiteExtraKey: site}},
		{ID: 3, Name: "three", Extra: map[string]any{UpstreamBillingSiteExtraKey: site}},
	}
	target := legacyAccountOpsGroupAssignment(&accounts[1], AccountOpsConfig{}).ID
	for _, tt := range []struct {
		name     string
		existing bool
		trailing bool
		wantIDs  []int64
	}{
		{name: "unrelated group must not receive member", existing: true, trailing: true, wantIDs: []int64{2, 1, 3}},
		{name: "reuse group created by migration", wantIDs: []int64{1, 2, 3}},
		{name: "target was last group", existing: true, wantIDs: []int64{2, 1, 3}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultAccountOpsConfig()
			cfg.Groups = []AccountOpsGroup{{ID: "account:1", Name: "old", AccountIDs: []int64{1}}}
			if tt.existing {
				cfg.Groups = append(cfg.Groups, AccountOpsGroup{ID: target, Name: "shared", AccountIDs: []int64{2}})
			}
			if tt.trailing {
				cfg.Groups = append(cfg.Groups, AccountOpsGroup{ID: "manual-unrelated", Name: "empty"})
			}
			require.NoError(t, ValidateAccountOpsConfig(cfg))

			svc := &AccountOpsService{}
			ctx := context.Background()
			require.True(t, svc.reconcileAccountOpsGroups(ctx, &cfg, accounts))
			require.NoError(t, ValidateAccountOpsConfig(cfg))
			if tt.trailing {
				require.Len(t, cfg.Groups, 2)
				require.Equal(t, "manual-unrelated", cfg.Groups[1].ID)
				require.Empty(t, cfg.Groups[1].AccountIDs)
			} else {
				require.Len(t, cfg.Groups, 1)
			}
			require.Equal(t, manualAccountOpsGroupID(target), cfg.Groups[0].ID)
			require.Equal(t, tt.wantIDs, cfg.Groups[0].AccountIDs)
			require.False(t, svc.reconcileAccountOpsGroups(ctx, &cfg, accounts))
		})
	}
}

func TestReconcileAccountOpsGroupsPreservesExplicitUngrouped(t *testing.T) {
	const site = "https://shared.example.invalid"
	cfg := defaultAccountOpsConfig()
	cfg.GroupsInitialized = true
	cfg.Groups = []AccountOpsGroup{
		{ID: "manual-existing1", Name: "first", Site: site, AccountIDs: []int64{1}},
		{ID: "manual-existing2", Name: "second", Site: site},
	}
	cfg.UngroupedAccountIDs = []int64{2}
	accounts := []Account{
		{ID: 1, Extra: map[string]any{UpstreamBillingSiteExtraKey: site}},
		{ID: 2, Extra: map[string]any{UpstreamBillingSiteExtraKey: site}},
		{ID: 3, Extra: map[string]any{UpstreamBillingSiteExtraKey: site}},
	}
	svc := &AccountOpsService{}
	ctx := context.Background()
	require.True(t, svc.reconcileAccountOpsGroups(ctx, &cfg, accounts))
	require.Equal(t, []int64{2}, cfg.UngroupedAccountIDs)
	require.Len(t, cfg.Groups, 2)
	require.Equal(t, []int64{1, 3}, cfg.Groups[0].AccountIDs)
	require.Empty(t, cfg.Groups[1].AccountIDs)
	require.False(t, svc.reconcileAccountOpsGroups(ctx, &cfg, accounts))
}

func TestAccountOpsGroupUpstreamHostAndUserIDSeparation(t *testing.T) {
	accounts := []Account{
		// Different subpaths on same custom relay (including new_api without user_id) -> SAME group
		{ID: 1, Name: "claude-key", Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://relay.example.invalid/claude/v1"}, Extra: map[string]any{accountOpsProviderExtraKey: "new_api"}},
		{ID: 2, Name: "openai-key", Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://relay.example.invalid/openai/v1"}, Extra: map[string]any{accountOpsProviderExtraKey: "new_api"}},
		// Distinct positive user_ids on same relay -> SEPARATE groups
		{ID: 3, Name: "uid-101", Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://relay2.example.invalid/v1"}, Extra: map[string]any{UpstreamBillingUserIDExtraKey: int64(101)}},
		{ID: 4, Name: "uid-202", Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://relay2.example.invalid/v1"}, Extra: map[string]any{UpstreamBillingUserIDExtraKey: int64(202)}},
		// Official OpenAI API -> separate per-account groups
		{ID: 5, Name: "official-1", Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://api.openai.com/v1"}},
		{ID: 6, Name: "official-2", Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://api.openai.com/v1"}},
	}

	g1 := legacyAccountOpsGroupAssignment(&accounts[0], AccountOpsConfig{})
	g2 := legacyAccountOpsGroupAssignment(&accounts[1], AccountOpsConfig{})
	require.Equal(t, g1.ID, g2.ID, "different path prefixes on same custom relay must share one upstream group")
	require.Equal(t, "auto", g1.Mode)
	require.Equal(t, "https://relay.example.invalid", g1.Site)

	g3 := legacyAccountOpsGroupAssignment(&accounts[2], AccountOpsConfig{})
	g4 := legacyAccountOpsGroupAssignment(&accounts[3], AccountOpsConfig{})
	require.NotEqual(t, g3.ID, g4.ID, "distinct proven user_ids on same relay must stay in separate groups")

	g5 := legacyAccountOpsGroupAssignment(&accounts[4], AccountOpsConfig{})
	g6 := legacyAccountOpsGroupAssignment(&accounts[5], AccountOpsConfig{})
	require.Equal(t, "account:5", g5.ID)
	require.Equal(t, "account:6", g6.ID)

	// Reconcile bootstrap + adding a new account with conflicting user_id must not merge into another user_id's group.
	cfg := defaultAccountOpsConfig()
	svc := &AccountOpsService{}
	ctx := context.Background()
	require.True(t, svc.reconcileAccountOpsGroups(ctx, &cfg, accounts[:3]))
	require.Len(t, cfg.Groups, 2)
	require.Equal(t, []int64{1, 2}, cfg.Groups[0].AccountIDs)
	require.Equal(t, []int64{3}, cfg.Groups[1].AccountIDs)

	// Now account 4 (same host as account 3, but uid 202 != 101) arrives post-bootstrap.
	require.True(t, svc.reconcileAccountOpsGroups(ctx, &cfg, accounts[:4]))
	require.Len(t, cfg.Groups, 3, "new account with distinct user_id must not merge into existing user_id group")
	require.Equal(t, []int64{3}, cfg.Groups[1].AccountIDs)
	require.Equal(t, []int64{4}, cfg.Groups[2].AccountIDs)
}
