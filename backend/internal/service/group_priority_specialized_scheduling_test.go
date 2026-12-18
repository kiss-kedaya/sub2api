//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSchedulerFreshnessPreservesPerGroupPriority(t *testing.T) {
	groupA := int64(10)
	groupB := int64(20)
	repo := &schedulerFreshnessRepoStub{projection: map[int64]SchedulerFreshness{
		11: {
			ID:          11,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			GroupIDs:    []int64{groupA, groupB},
		},
	}}
	account := Account{
		ID:          11,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    99,
		GroupIDs:    []int64{groupA},
		AccountGroups: []AccountGroup{{
			AccountID: 11,
			GroupID:   groupA,
			Priority:  3,
		}},
	}
	ctx := withSchedulerFreshness(context.Background(), repo, &SchedulerSnapshotService{})
	ctx = withSchedulerFreshnessAccounts(ctx, repo, &SchedulerSnapshotService{}, []Account{account})
	got := applySchedulerFreshnessAccounts(ctx, []Account{account})
	require.Len(t, got, 1)
	require.Len(t, got[0].AccountGroups, 2)

	priorities := map[int64]int{}
	for _, ag := range got[0].AccountGroups {
		priorities[ag.GroupID] = ag.Priority
	}
	groupAutoA := &Group{ID: groupA, AutoPriorityByRateEnabled: true}
	groupManualA := &Group{ID: groupA, AutoPriorityByRateEnabled: false}
	require.Equal(t, 3, priorities[groupA], "surviving group membership must keep the snapshot per-group priority")
	require.Equal(t, 0, priorities[groupB], "new membership falls back to global priority")
	require.Equal(t, 3, schedulingPriorityKeyForGroup(&got[0], groupAutoA).primary)
	require.Equal(t, 99, schedulingPriorityKeyForGroup(&got[0], groupManualA).primary, "non-auto group must ignore per-group priority and use global priority")
}

func TestOpenAIAndGeminiSchedulersRespectPerGroupPriority(t *testing.T) {
	groupA := &Group{ID: 10, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, AutoPriorityByRateEnabled: true}
	groupB := &Group{ID: 20, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, AutoPriorityByRateEnabled: true}
	groupManual := &Group{ID: 30, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, AutoPriorityByRateEnabled: false}
	acc1 := &Account{
		ID:       1,
		Priority: 1,
		AccountGroups: []AccountGroup{
			{AccountID: 1, GroupID: groupA.ID, Priority: 2},
			{AccountID: 1, GroupID: groupB.ID, Priority: 1},
			{AccountID: 1, GroupID: groupManual.ID, Priority: 50},
		},
	}
	acc2 := &Account{
		ID:       2,
		Priority: 50,
		AccountGroups: []AccountGroup{
			{AccountID: 2, GroupID: groupA.ID, Priority: 1},
			{AccountID: 2, GroupID: groupB.ID, Priority: 2},
			{AccountID: 2, GroupID: groupManual.ID, Priority: 1},
		},
	}

	score1A := openAIAccountCandidateScore{account: acc1, loadInfo: &AccountLoadInfo{AccountID: 1}, priorityKey: schedulingPriorityKeyForGroup(acc1, groupA), prioritySet: true}
	score2A := openAIAccountCandidateScore{account: acc2, loadInfo: &AccountLoadInfo{AccountID: 2}, priorityKey: schedulingPriorityKeyForGroup(acc2, groupA), prioritySet: true}
	require.True(t, isOpenAIAccountCandidateBetter(score2A, score1A), "auto group A must prefer acc2 by per-group priority")
	require.Less(t, compareOpenAIAccountCandidate(score2A, score1A), 0)

	score1B := openAIAccountCandidateScore{account: acc1, loadInfo: &AccountLoadInfo{AccountID: 1}, priorityKey: schedulingPriorityKeyForGroup(acc1, groupB), prioritySet: true}
	score2B := openAIAccountCandidateScore{account: acc2, loadInfo: &AccountLoadInfo{AccountID: 2}, priorityKey: schedulingPriorityKeyForGroup(acc2, groupB), prioritySet: true}
	require.True(t, isOpenAIAccountCandidateBetter(score1B, score2B), "auto group B must prefer acc1 by per-group priority")

	score1M := openAIAccountCandidateScore{account: acc1, loadInfo: &AccountLoadInfo{AccountID: 1}, priorityKey: schedulingPriorityKeyForGroup(acc1, groupManual), prioritySet: true}
	score2M := openAIAccountCandidateScore{account: acc2, loadInfo: &AccountLoadInfo{AccountID: 2}, priorityKey: schedulingPriorityKeyForGroup(acc2, groupManual), prioritySet: true}
	require.True(t, isOpenAIAccountCandidateBetter(score1M, score2M), "manual group must ignore ag.Priority and prefer acc1 by global priority")

	openAI := &OpenAIGatewayService{}
	require.True(t, openAI.isBetterAccount(acc2, acc1, groupA))
	require.True(t, openAI.isBetterAccount(acc1, acc2, groupB))
	require.True(t, openAI.isBetterAccount(acc1, acc2, groupManual))

	gemini := &GeminiMessagesCompatService{}
	require.True(t, gemini.isBetterGeminiAccount(acc2, acc1, groupA))
	require.True(t, gemini.isBetterGeminiAccount(acc1, acc2, groupB))
	require.True(t, gemini.isBetterGeminiAccount(acc1, acc2, groupManual))

	fillOrder := buildOpenAIFillSelectionOrder([]openAIAccountCandidateScore{
		{account: acc1, score: 100, priorityKey: schedulingPriorityKeyForGroup(acc1, groupA), prioritySet: true},
		{account: acc2, score: 1, priorityKey: schedulingPriorityKeyForGroup(acc2, groupA), prioritySet: true},
	}, OpenAIAccountScheduleRequest{GroupID: &groupA.ID, FillScheduling: true})
	require.Len(t, fillOrder, 2)
	require.Equal(t, int64(2), fillOrder[0].account.ID, "fill scheduling must layer by per-group priority before weighted score")
}
