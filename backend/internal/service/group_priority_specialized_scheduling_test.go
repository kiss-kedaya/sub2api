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
	require.Equal(t, 3, priorities[groupA], "surviving group membership must keep the snapshot per-group priority")
	require.Equal(t, 0, priorities[groupB], "new membership falls back to global priority")
	require.Equal(t, 3, schedulingPriorityKeyForGroup(&got[0], &groupA).primary)
}

func TestOpenAIAndGeminiSchedulersRespectPerGroupPriority(t *testing.T) {
	groupA := int64(10)
	groupB := int64(20)
	acc1 := &Account{
		ID:       1,
		Priority: 1,
		AccountGroups: []AccountGroup{
			{AccountID: 1, GroupID: groupA, Priority: 2},
			{AccountID: 1, GroupID: groupB, Priority: 1},
		},
	}
	acc2 := &Account{
		ID:       2,
		Priority: 50,
		AccountGroups: []AccountGroup{
			{AccountID: 2, GroupID: groupA, Priority: 1},
			{AccountID: 2, GroupID: groupB, Priority: 2},
		},
	}

	score1 := openAIAccountCandidateScore{account: acc1, loadInfo: &AccountLoadInfo{AccountID: 1}, schedulingGroupID: &groupA}
	score2 := openAIAccountCandidateScore{account: acc2, loadInfo: &AccountLoadInfo{AccountID: 2}, schedulingGroupID: &groupA}
	require.True(t, isOpenAIAccountCandidateBetter(score2, score1), "group A must prefer acc2 by per-group priority")
	require.Less(t, compareOpenAIAccountCandidate(score2, score1), 0)

	score1B := score1
	score2B := score2
	score1B.schedulingGroupID = &groupB
	score2B.schedulingGroupID = &groupB
	require.True(t, isOpenAIAccountCandidateBetter(score1B, score2B), "group B must prefer acc1 by per-group priority")

	openAI := &OpenAIGatewayService{}
	require.True(t, openAI.isBetterAccount(acc2, acc1, &groupA))
	require.True(t, openAI.isBetterAccount(acc1, acc2, &groupB))

	gemini := &GeminiMessagesCompatService{}
	require.True(t, gemini.isBetterGeminiAccount(acc2, acc1, &groupA))
	require.True(t, gemini.isBetterGeminiAccount(acc1, acc2, &groupB))

	fillOrder := buildOpenAIFillSelectionOrder([]openAIAccountCandidateScore{
		{account: acc1, score: 100},
		{account: acc2, score: 1},
	}, OpenAIAccountScheduleRequest{GroupID: &groupA, FillScheduling: true})
	require.Len(t, fillOrder, 2)
	require.Equal(t, int64(2), fillOrder[0].account.ID, "fill scheduling must layer by per-group priority before weighted score")
}
