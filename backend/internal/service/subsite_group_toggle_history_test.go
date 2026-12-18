//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type toggleHistoryTestSubsiteRepo struct {
	SubsiteRepository
	gotSubsiteID int64
	gotFilter    SubsiteGroupToggleHistoryFilter
	entries      []SubsiteGroupToggleHistoryEntry
	pageRes      *pagination.PaginationResult
	err          error
}

func (r *toggleHistoryTestSubsiteRepo) ListSubsiteGroupToggleHistory(
	_ context.Context,
	subsiteID int64,
	filter SubsiteGroupToggleHistoryFilter,
) ([]SubsiteGroupToggleHistoryEntry, *pagination.PaginationResult, error) {
	r.gotSubsiteID = subsiteID
	r.gotFilter = filter
	return r.entries, r.pageRes, r.err
}

func TestListOwnerGroupToggleHistoryScopesSubsiteAndNormalizesFilter(t *testing.T) {
	repo := &toggleHistoryTestSubsiteRepo{
		entries: []SubsiteGroupToggleHistoryEntry{
			{ID: 1, SubsiteID: 55, GroupID: 3, GroupName: "Claude Core", NewEnabled: false, OldEnabled: true},
		},
		pageRes: &pagination.PaginationResult{Total: 1, Page: 1, PageSize: 20},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	got, pageRes, err := consoleSvc.ListOwnerGroupToggleHistory(context.Background(), &Subsite{ID: 55}, SubsiteGroupToggleHistoryFilter{
		Action: " UNLISTED ",
		Search: "  Claude  ",
		PaginationParams: pagination.PaginationParams{
			Page:     0,
			PageSize: 0,
		},
	})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, int64(1), pageRes.Total)
	require.Equal(t, int64(55), repo.gotSubsiteID)
	require.Equal(t, SubsiteGroupToggleActionUnlisted, repo.gotFilter.Action)
	require.Equal(t, "Claude", repo.gotFilter.Search)
	require.Equal(t, 1, repo.gotFilter.Page)
	require.Equal(t, 20, repo.gotFilter.PageSize)
}

func TestListOwnerGroupToggleHistoryRejectsUnknownAction(t *testing.T) {
	repo := &toggleHistoryTestSubsiteRepo{}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	_, _, err := consoleSvc.ListOwnerGroupToggleHistory(context.Background(), &Subsite{ID: 55}, SubsiteGroupToggleHistoryFilter{
		Action: "deleted",
	})
	require.ErrorIs(t, err, ErrSubsiteGroupToggleHistoryInvalidAction)
	require.Zero(t, repo.gotSubsiteID, "invalid filter must not reach repository")
}

func TestListOwnerGroupToggleHistoryRequiresSubsiteAndRepository(t *testing.T) {
	consoleSvc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	_, _, err := consoleSvc.ListOwnerGroupToggleHistory(context.Background(), &Subsite{ID: 55}, SubsiteGroupToggleHistoryFilter{})
	require.ErrorIs(t, err, ErrServiceUnavailable)

	repo := &toggleHistoryTestSubsiteRepo{}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc = NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	_, _, err = consoleSvc.ListOwnerGroupToggleHistory(context.Background(), nil, SubsiteGroupToggleHistoryFilter{})
	require.ErrorIs(t, err, ErrServiceUnavailable)
	require.Zero(t, repo.gotSubsiteID)
}

func TestListOwnerGroupToggleHistoryPropagatesRepositoryError(t *testing.T) {
	repo := &toggleHistoryTestSubsiteRepo{err: context.DeadlineExceeded}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	start := time.Now()
	_, _, err := consoleSvc.ListOwnerGroupToggleHistory(context.Background(), &Subsite{ID: 55}, SubsiteGroupToggleHistoryFilter{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.WithinDuration(t, start, time.Now(), time.Minute)
}

func TestNormalizeSubsiteGroupToggleHistoryFilterClampsBounds(t *testing.T) {
	longCJK := ""
	for i := 0; i < 130; i++ {
		longCJK += "组"
	}
	got, err := NormalizeSubsiteGroupToggleHistoryFilter(SubsiteGroupToggleHistoryFilter{
		Action: "listed",
		Search: "  " + longCJK + "  ",
		PaginationParams: pagination.PaginationParams{
			Page:     9999,
			PageSize: 500,
		},
	})
	require.NoError(t, err)
	require.Equal(t, SubsiteGroupToggleHistoryMaxPage, got.Page)
	require.Equal(t, SubsiteGroupToggleHistoryMaxPageSize, got.PageSize)
	require.Equal(t, SubsiteGroupToggleHistoryMaxSearchRunes, len([]rune(got.Search)))
}
