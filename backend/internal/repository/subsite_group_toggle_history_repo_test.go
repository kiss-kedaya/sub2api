package repository

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

const subsiteGroupToggleHistoryFromJoin = `FROM subsite_group_toggle_history h LEFT JOIN groups g ON g\.id = h\.group_id LEFT JOIN subsite_group_configs c ON c\.subsite_id = h\.subsite_id AND c\.group_id = h\.group_id`

func TestListSubsiteGroupToggleHistoryMapsRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	changedAt := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT COUNT\(\*\) ` + subsiteGroupToggleHistoryFromJoin + ` WHERE h\.subsite_id = \$1`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(2)))
	mock.ExpectQuery(`SELECT h\.id, h\.subsite_id, h\.group_id, COALESCE\(g\.name, ''\), COALESCE\(c\.display_name, ''\),\s+h\.old_enabled, h\.new_enabled, h\.changed_at `+subsiteGroupToggleHistoryFromJoin+` WHERE h\.subsite_id = \$1 ORDER BY h\.changed_at DESC, h\.id DESC LIMIT \$2 OFFSET \$3`).
		WithArgs(int64(55), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "group_id", "group_name", "display_name", "old_enabled", "new_enabled", "changed_at"}).
			AddRow(int64(10), int64(55), int64(3), "Claude Core", "主力 Claude", true, false, changedAt).
			AddRow(int64(11), int64(55), int64(5), "DeepSeek", "", false, true, changedAt.Add(-time.Minute)))

	repo := &subsiteRepository{db: db}
	got, pageRes, err := repo.ListSubsiteGroupToggleHistory(context.Background(), 55, service.SubsiteGroupToggleHistoryFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.Equal(t, []service.SubsiteGroupToggleHistoryEntry{
		{ID: 10, SubsiteID: 55, GroupID: 3, GroupName: "Claude Core", DisplayName: "主力 Claude", OldEnabled: true, NewEnabled: false, ChangedAt: changedAt},
		{ID: 11, SubsiteID: 55, GroupID: 5, GroupName: "DeepSeek", DisplayName: "", OldEnabled: false, NewEnabled: true, ChangedAt: changedAt.Add(-time.Minute)},
	}, got)
	require.Equal(t, int64(2), pageRes.Total)
	require.Equal(t, 1, pageRes.Pages)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListSubsiteGroupToggleHistoryAppliesActionAndSearchFilters(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery(`SELECT COUNT\(\*\) `+subsiteGroupToggleHistoryFromJoin+` WHERE h\.subsite_id = \$1 AND h\.new_enabled = FALSE AND \(h\.group_id::text = \$3 OR COALESCE\(g\.name, ''\) ILIKE \$2 ESCAPE '\\' OR COALESCE\(c\.display_name, ''\) ILIKE \$2 ESCAPE '\\'\)`).
		WithArgs(int64(77), `%Claude%`, "Claude").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(`SELECT h\.id, h\.subsite_id, h\.group_id, COALESCE\(g\.name, ''\), COALESCE\(c\.display_name, ''\),\s+h\.old_enabled, h\.new_enabled, h\.changed_at `+subsiteGroupToggleHistoryFromJoin+` WHERE h\.subsite_id = \$1 AND h\.new_enabled = FALSE AND \(h\.group_id::text = \$3 OR COALESCE\(g\.name, ''\) ILIKE \$2 ESCAPE '\\' OR COALESCE\(c\.display_name, ''\) ILIKE \$2 ESCAPE '\\'\) ORDER BY h\.changed_at DESC, h\.id DESC LIMIT \$4 OFFSET \$5`).
		WithArgs(int64(77), `%Claude%`, "Claude", 20, 20).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "group_id", "group_name", "display_name", "old_enabled", "new_enabled", "changed_at"}))

	repo := &subsiteRepository{db: db}
	got, pageRes, err := repo.ListSubsiteGroupToggleHistory(context.Background(), 77, service.SubsiteGroupToggleHistoryFilter{
		Action:           service.SubsiteGroupToggleActionUnlisted,
		Search:           "Claude",
		PaginationParams: pagination.PaginationParams{Page: 2, PageSize: 20},
	})
	require.NoError(t, err)
	require.Empty(t, got)
	require.Equal(t, int64(0), pageRes.Total)
	require.Equal(t, 2, pageRes.Page)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListSubsiteGroupToggleHistorySkipsInvalidInputs(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var nilRepo *subsiteRepository
	got, _, err := nilRepo.ListSubsiteGroupToggleHistory(context.Background(), 55, service.SubsiteGroupToggleHistoryFilter{})
	require.NoError(t, err)
	require.Empty(t, got)

	got, _, err = (&subsiteRepository{}).ListSubsiteGroupToggleHistory(context.Background(), 55, service.SubsiteGroupToggleHistoryFilter{})
	require.NoError(t, err)
	require.Empty(t, got)

	repo := &subsiteRepository{db: db}
	got, _, err = repo.ListSubsiteGroupToggleHistory(context.Background(), 0, service.SubsiteGroupToggleHistoryFilter{})
	require.NoError(t, err)
	require.Empty(t, got)

	require.NoError(t, mock.ExpectationsWereMet(), "no query may be issued for empty/invalid inputs")
}

func TestListSubsiteGroupToggleHistoryPropagatesErrors(t *testing.T) {
	t.Run("count error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`SELECT COUNT\(\*\) ` + subsiteGroupToggleHistoryFromJoin).WillReturnError(errors.New("boom"))

		repo := &subsiteRepository{db: db}
		_, _, err = repo.ListSubsiteGroupToggleHistory(context.Background(), 55, service.SubsiteGroupToggleHistoryFilter{})
		require.EqualError(t, err, "boom")
	})

	t.Run("rows query error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`SELECT COUNT\(\*\) ` + subsiteGroupToggleHistoryFromJoin).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
		mock.ExpectQuery(`SELECT h\.id`).WillReturnError(errors.New("boom"))

		repo := &subsiteRepository{db: db}
		_, _, err = repo.ListSubsiteGroupToggleHistory(context.Background(), 55, service.SubsiteGroupToggleHistoryFilter{})
		require.EqualError(t, err, "boom")
	})

	t.Run("scan error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`SELECT COUNT\(\*\) ` + subsiteGroupToggleHistoryFromJoin).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
		mock.ExpectQuery(`SELECT h\.id`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "group_id", "group_name", "display_name", "old_enabled", "new_enabled", "changed_at"}).
				AddRow("not-a-number", int64(55), int64(1), "G", "", true, false, time.Now()))

		repo := &subsiteRepository{db: db}
		_, _, err = repo.ListSubsiteGroupToggleHistory(context.Background(), 55, service.SubsiteGroupToggleHistoryFilter{})
		require.Error(t, err)
	})

	t.Run("row iteration error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`SELECT COUNT\(\*\) ` + subsiteGroupToggleHistoryFromJoin).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
		mock.ExpectQuery(`SELECT h\.id`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "group_id", "group_name", "display_name", "old_enabled", "new_enabled", "changed_at"}).
				AddRow(int64(1), int64(55), int64(1), "G", "", true, false, time.Now()).
				RowError(0, errors.New("broken cursor")))

		repo := &subsiteRepository{db: db}
		_, _, err = repo.ListSubsiteGroupToggleHistory(context.Background(), 55, service.SubsiteGroupToggleHistoryFilter{})
		require.EqualError(t, err, "broken cursor")
	})
}

func TestListSubsiteGroupToggleHistoryClampsPagePageSizeAndSearchBounds(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &subsiteRepository{db: db}
	longSearch := strings.Repeat("分", 140)
	clampedSearch := strings.Repeat("分", service.SubsiteGroupToggleHistoryMaxSearchRunes)
	expectedPattern := "%" + clampedSearch + "%"

	mock.ExpectQuery(`SELECT COUNT\(\*\) `+subsiteGroupToggleHistoryFromJoin).
		WithArgs(int64(77), expectedPattern, clampedSearch).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(`SELECT h\.id, h\.subsite_id,.*LIMIT \$4 OFFSET \$5`).
		WithArgs(int64(77), expectedPattern, clampedSearch, 100, (500-1)*100).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "group_id", "group_name", "display_name", "old_enabled", "new_enabled", "changed_at"}))

	items, pageRes, err := repo.ListSubsiteGroupToggleHistory(context.Background(), 77, service.SubsiteGroupToggleHistoryFilter{
		Search: longSearch,
		PaginationParams: pagination.PaginationParams{
			Page:     99999,
			PageSize: 5000,
		},
	})
	require.NoError(t, err)
	require.Empty(t, items)
	require.Equal(t, 500, pageRes.Page)
	require.Equal(t, 100, pageRes.PageSize)
	require.NoError(t, mock.ExpectationsWereMet())
}
