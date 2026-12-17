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
