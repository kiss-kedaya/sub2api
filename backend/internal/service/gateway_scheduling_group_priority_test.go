//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatewayScheduling_RespectsPerGroupPriorityWithoutGlobalClobber(t *testing.T) {
	groupA := int64(10)
	groupB := int64(20)

	// Shared accounts bound to BOTH groupA and groupB with opposite per-group priorities
	// while global Account.Priority stays unchanged (acc1=1, acc2=50).
	acc1 := Account{
		ID:          1,
		Name:        "global-high-but-low-in-groupA",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    1,
		AccountGroups: []AccountGroup{
			{AccountID: 1, GroupID: groupA, Priority: 2},
			{AccountID: 1, GroupID: groupB, Priority: 1},
		},
	}
	acc2 := Account{
		ID:          2,
		Name:        "global-low-but-high-in-groupA",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		AccountGroups: []AccountGroup{
			{AccountID: 2, GroupID: groupA, Priority: 1},
			{AccountID: 2, GroupID: groupB, Priority: 2},
		},
	}

	// 1. Unit helper checks: per-group priority takes precedence over global Priority.
	available := []accountWithLoad{
		{account: &acc1, loadInfo: &AccountLoadInfo{AccountID: 1, LoadRate: 0}},
		{account: &acc2, loadInfo: &AccountLoadInfo{AccountID: 2, LoadRate: 0}},
	}
	gotA := filterByMinPriorityForGroup(available, &groupA)
	require.Len(t, gotA, 1)
	require.Equal(t, int64(2), gotA[0].account.ID, "groupA must pick acc2 (ag.Priority=1) over acc1 (ag.Priority=2)")

	gotB := filterByMinPriorityForGroup(available, &groupB)
	require.Len(t, gotB, 1)
	require.Equal(t, int64(1), gotB[0].account.ID, "groupB must pick acc1 (ag.Priority=1) over acc2 (ag.Priority=2)")

	// 2. When per-group priorities are tied (e.g. default BindGroups Priority=1) or unset (0),
	// global Account.Priority cleanly breaks ties / acts as fallback.
	tiedGroup := int64(30)
	accTied1 := &Account{ID: 3, Priority: 1, AccountGroups: []AccountGroup{{GroupID: tiedGroup, Priority: 1}}}
	accTied2 := &Account{ID: 4, Priority: 50, AccountGroups: []AccountGroup{{GroupID: tiedGroup, Priority: 1}}}
	gotTied := filterByMinPriorityForGroup([]accountWithLoad{
		{account: accTied2, loadInfo: &AccountLoadInfo{AccountID: 4}},
		{account: accTied1, loadInfo: &AccountLoadInfo{AccountID: 3}},
	}, &tiedGroup)
	require.Len(t, gotTied, 1)
	require.Equal(t, int64(3), gotTied[0].account.ID)

	unsetGroup := int64(40)
	accUnset1 := &Account{ID: 5, Priority: 1, AccountGroups: []AccountGroup{{GroupID: unsetGroup, Priority: 0}}}
	accUnset2 := &Account{ID: 6, Priority: 5, AccountGroups: []AccountGroup{{GroupID: unsetGroup, Priority: 0}}}
	gotUnset := filterByMinPriorityForGroup([]accountWithLoad{
		{account: accUnset2, loadInfo: &AccountLoadInfo{AccountID: 6}},
		{account: accUnset1, loadInfo: &AccountLoadInfo{AccountID: 5}},
	}, &unsetGroup)
	require.Len(t, gotUnset, 1)
	require.Equal(t, int64(5), gotUnset[0].account.ID)

	// 3. End-to-end legacy selection path respects per-group priority per group.
	repo := &stubPerGroupPriorityAccountRepo{accounts: []Account{acc1, acc2}}
	svc := &GatewayService{accountRepo: repo}
	selA, err := svc.selectAccountForModelWithPlatform(context.Background(), &groupA, "", "", nil, PlatformOpenAI)
	require.NoError(t, err)
	require.Equal(t, int64(2), selA.ID)

	selB, err := svc.selectAccountForModelWithPlatform(context.Background(), &groupB, "", "", nil, PlatformOpenAI)
	require.NoError(t, err)
	require.Equal(t, int64(1), selB.ID)
}

type stubPerGroupPriorityAccountRepo struct {
	AccountRepository
	accounts []Account
}

func (r *stubPerGroupPriorityAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]Account, error) {
	out := make([]Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if acc.Platform != platform {
			continue
		}
		for _, ag := range acc.AccountGroups {
			if ag.GroupID == groupID {
				out = append(out, acc)
				break
			}
		}
	}
	return out, nil
}
