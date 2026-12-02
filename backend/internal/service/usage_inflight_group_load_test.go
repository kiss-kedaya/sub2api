package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSummarizeUserGroupLoadGroupsAndSorts(t *testing.T) {
	rows := []UsageInflightSnapshot{
		{RequestID: "a", GroupID: 7, GroupName: "gpt", Model: "gpt-5"},
		{RequestID: "b", GroupID: 7, GroupName: "gpt", Model: "gpt-5-mini"},
		{RequestID: "c", GroupID: 7, GroupName: "gpt", Model: "gpt-5"},
		{RequestID: "d", GroupID: 9, GroupName: "claude", Model: "claude-opus"},
		{RequestID: "e", GroupID: 0, Model: "unknown"},
	}
	got := SummarizeUserGroupLoad(rows)
	require.Len(t, got, 3)
	require.Equal(t, int64(7), got[0].GroupID)
	require.Equal(t, 3, got[0].Inflight)
	require.Equal(t, "gpt", got[0].GroupName)
	require.Equal(t, []string{"gpt-5", "gpt-5-mini"}, got[0].Models)
	require.Equal(t, int64(9), got[1].GroupID)
	require.Equal(t, 1, got[1].Inflight)
	require.Equal(t, int64(0), got[2].GroupID)
	require.Equal(t, 1, got[2].Inflight)
}

func TestSummarizeUserGroupLoadEmpty(t *testing.T) {
	require.Empty(t, SummarizeUserGroupLoad(nil))
}

func TestSummarizeGroupTopUsersRanksCapsAndSortsModels(t *testing.T) {
	rows := []UsageInflightSnapshot{
		{RequestID: "r1", UserID: 20, Email: "", GroupID: 3, Model: "gpt-5"},
		{RequestID: "r2", UserID: 20, Email: "twenty@example.com", GroupID: 3, Model: "claude-opus-4-6"},
		{RequestID: "r3", UserID: 20, Email: "twenty@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "r4", UserID: 10, Email: "ten@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "r5", UserID: 10, Email: "ten@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "r6", UserID: 10, Email: "ten@example.com", GroupID: 3, Model: "gpt-5-mini"},
		{RequestID: "r7", UserID: 30, Email: "thirty@example.com", GroupID: 3, Model: "claude-sonnet-4-6"},
		{RequestID: "r8", UserID: 30, Email: "thirty@example.com", GroupID: 3, Model: "claude-sonnet-4-6"},
		{RequestID: "r9", UserID: 40, Email: "forty@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "r10", UserID: 50, Email: "fifty@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "r11", UserID: 60, Email: "sixty@example.com", GroupID: 3, Model: "gpt-5"},
		{RequestID: "r12", UserID: 0, Email: "ignored@example.com", GroupID: 3, Model: "gpt-5"},
	}

	top, activeUsers, totalInflight := SummarizeGroupTopUsers(rows, 5)
	require.Equal(t, 6, activeUsers)
	require.Equal(t, 11, totalInflight)
	require.Len(t, top, 5)

	// Ties (3 vs 3) break by ascending user_id: 10 before 20.
	require.Equal(t, int64(10), top[0].UserID)
	require.Equal(t, "ten@example.com", top[0].Email)
	require.Equal(t, 3, top[0].Inflight)
	require.Equal(t, []string{"gpt-5", "gpt-5-mini"}, top[0].Models)

	require.Equal(t, int64(20), top[1].UserID)
	require.Equal(t, "twenty@example.com", top[1].Email)
	require.Equal(t, 3, top[1].Inflight)
	require.Equal(t, []string{"claude-opus-4-6", "gpt-5"}, top[1].Models)

	require.Equal(t, int64(30), top[2].UserID)
	require.Equal(t, 2, top[2].Inflight)
	require.Equal(t, int64(40), top[3].UserID)
	require.Equal(t, 1, top[3].Inflight)
	require.Equal(t, int64(50), top[4].UserID)
	require.Equal(t, 1, top[4].Inflight)
}

func TestSummarizeGroupTopUsersEmpty(t *testing.T) {
	top, activeUsers, totalInflight := SummarizeGroupTopUsers(nil, 5)
	require.Empty(t, top)
	require.Zero(t, activeUsers)
	require.Zero(t, totalInflight)
}
