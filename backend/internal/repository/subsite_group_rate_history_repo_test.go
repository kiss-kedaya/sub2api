package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var _ service.SubsiteGroupRateHistoryReader = (*subsiteRepository)(nil)

const subsiteGroupRateHistoryQueryPattern = `FROM subsite_group_rate_history\s+WHERE subsite_id = \$1 AND group_id = ANY\(\$2\) AND changed_at >= \$3\s+ORDER BY group_id, changed_at, id\s+LIMIT \$4`

func TestListSubsiteGroupRateChangesSinceMapsRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	since := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	changedAt := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	mock.ExpectQuery(subsiteGroupRateHistoryQueryPattern).
		WithArgs(int64(55), sqlmock.AnyArg(), since, groupRateHistoryRowCap).
		WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "old_rate", "new_rate", "changed_at"}).
			AddRow(int64(10), int64(3), 1.5, 1.8, changedAt).
			AddRow(int64(11), int64(5), 2.0, 1.6, changedAt.Add(time.Minute)))

	repo := &subsiteRepository{db: db}
	got, err := repo.ListSubsiteGroupRateChangesSince(context.Background(), 55, []int64{3, 5}, since)
	require.NoError(t, err)
	require.Equal(t, []service.GroupRateChange{
		{ID: 10, GroupID: 3, OldRate: 1.5, NewRate: 1.8, ChangedAt: changedAt},
		{ID: 11, GroupID: 5, OldRate: 2.0, NewRate: 1.6, ChangedAt: changedAt.Add(time.Minute)},
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListSubsiteGroupRateChangesSinceSendsUTCCutoff(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	zone := time.FixedZone("UTC+8", 8*3600)
	since := time.Date(2026, 11, 3, 20, 0, 0, 0, zone)
	mock.ExpectQuery(subsiteGroupRateHistoryQueryPattern).
		WithArgs(int64(77), sqlmock.AnyArg(), since.UTC(), groupRateHistoryRowCap).
		WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "old_rate", "new_rate", "changed_at"}))

	repo := &subsiteRepository{db: db}
	got, err := repo.ListSubsiteGroupRateChangesSince(context.Background(), 77, []int64{3}, since)
	require.NoError(t, err)
	require.Empty(t, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListSubsiteGroupRateChangesSinceSkipsInvalidInputs(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var nilRepo *subsiteRepository
	got, err := nilRepo.ListSubsiteGroupRateChangesSince(context.Background(), 55, []int64{1}, time.Now())
	require.NoError(t, err)
	require.Empty(t, got)

	got, err = (&subsiteRepository{}).ListSubsiteGroupRateChangesSince(context.Background(), 55, []int64{1}, time.Now())
	require.NoError(t, err)
	require.Empty(t, got)

	repo := &subsiteRepository{db: db}
	got, err = repo.ListSubsiteGroupRateChangesSince(context.Background(), 0, []int64{1}, time.Now())
	require.NoError(t, err)
	require.Empty(t, got)

	got, err = repo.ListSubsiteGroupRateChangesSince(context.Background(), 55, nil, time.Now())
	require.NoError(t, err)
	require.Empty(t, got)

	require.NoError(t, mock.ExpectationsWereMet(), "no query may be issued for empty/invalid inputs")
}

func TestListSubsiteGroupRateChangesSincePropagatesErrors(t *testing.T) {
	t.Run("query error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(subsiteGroupRateHistoryQueryPattern).WillReturnError(errors.New("boom"))

		repo := &subsiteRepository{db: db}
		_, err = repo.ListSubsiteGroupRateChangesSince(context.Background(), 55, []int64{1}, time.Now())
		require.EqualError(t, err, "boom")
	})

	t.Run("scan error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(subsiteGroupRateHistoryQueryPattern).
			WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "old_rate", "new_rate", "changed_at"}).
				AddRow("not-a-number", int64(1), 1.2, 1.5, time.Now()))

		repo := &subsiteRepository{db: db}
		_, err = repo.ListSubsiteGroupRateChangesSince(context.Background(), 55, []int64{1}, time.Now())
		require.Error(t, err)
	})

	t.Run("row iteration error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(subsiteGroupRateHistoryQueryPattern).
			WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "old_rate", "new_rate", "changed_at"}).
				AddRow(int64(1), int64(1), 1.2, 1.5, time.Now()).
				RowError(0, errors.New("broken cursor")))

		repo := &subsiteRepository{db: db}
		_, err = repo.ListSubsiteGroupRateChangesSince(context.Background(), 55, []int64{1}, time.Now())
		require.EqualError(t, err, "broken cursor")
	})
}
