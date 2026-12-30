//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_QuerySelfOperatedUpstreamCostDailyByTimezone(t *testing.T) {
	ctx := context.Background()

	t.Run("fast exit with zero rollup/usage queries when subsite has no self-operated accounts", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		mock.ExpectQuery(`SELECT id FROM accounts WHERE subsite_id = \$1 ORDER BY id ASC`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		loc := time.FixedZone("Asia/Shanghai", 8*3600)
		endDay := time.Date(2026, 12, 30, 0, 0, 0, 0, loc)
		startDay := endDay.AddDate(0, 0, -29)

		got, err := repo.QuerySelfOperatedUpstreamCostDailyByTimezone(ctx, 7, startDay, endDay, "Asia/Shanghai", loc)
		require.NoError(t, err)
		require.Empty(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("server timezone merges usage_account_daily + usage_account_hourly + open-hour usage_logs tail without overlap", func(t *testing.T) {
		require.NoError(t, timezone.Init("Asia/Shanghai"))
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		loc := timezone.Location()
		// 3-day window: Dec 28, Dec 29, Dec 30 in server TZ
		startDay := time.Date(2026, 12, 28, 0, 0, 0, 0, loc)
		endDay := time.Date(2026, 12, 30, 0, 0, 0, 0, loc)
		rangeStartUTC := startDay.UTC()
		rangeEndUTC := endDay.AddDate(0, 0, 1).UTC()
		acctIDs := []int64{401, 402}

		mock.ExpectQuery(`SELECT id FROM accounts WHERE subsite_id = \$1 ORDER BY id ASC`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(401)).AddRow(int64(402)))

		mock.ExpectBegin()
		// Covered closed hours: Dec 29 00:00..23:00 and Dec 30 00:00..01:00 (server TZ)
		// -> Dec 28 is served from usage_account_daily;
		// -> Dec 29 00:00..Dec 30 02:00 is served from usage_account_hourly;
		// -> Dec 30 02:00..Dec 31 00:00 is served from account-indexed usage_logs tail.
		covRows := sqlmock.NewRows([]string{"bucket_start"})
		hourlyStart := time.Date(2026, 12, 29, 0, 0, 0, 0, loc).UTC()
		for h := 0; h < 26; h++ {
			covRows.AddRow(hourlyStart.Add(time.Duration(h) * time.Hour))
		}
		mock.ExpectExec(`^SAVEPOINT sp_selfop_cov$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_dimension_coverage c`).
			WithArgs(rangeStartUTC, rangeEndUTC).
			WillReturnRows(covRows)
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_cov$`).WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectExec(`^SAVEPOINT sp_selfop_min_daily$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT MIN\(bucket_date\) FROM usage_account_daily`).
			WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_min_daily$`).WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectExec(`^SAVEPOINT sp_selfop_daily$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)FROM usage_account_daily\s+WHERE account_id = ANY\(\$1\)\s+AND bucket_date >= \$2::date\s+AND bucket_date < \$3::date`).
			WithArgs(pq.Array(acctIDs), "2026-12-28", "2026-12-29").
			WillReturnRows(sqlmock.NewRows([]string{"bucket_date", "cost"}).AddRow("2026-12-28", 11.25))
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_daily$`).WillReturnResult(sqlmock.NewResult(0, 0))

		hourlyEnd := hourlyStart.Add(26 * time.Hour)
		mock.ExpectExec(`^SAVEPOINT sp_selfop_hourly$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)FROM usage_account_hourly\s+WHERE account_id = ANY\(\$1\)\s+AND bucket_start >= \$2\s+AND bucket_start < \$3`).
			WithArgs(pq.Array(acctIDs), hourlyStart, hourlyEnd, timezone.Name()).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_date", "cost"}).
				AddRow("2026-12-29", 22.50).
				AddRow("2026-12-30", 3.10))
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_hourly$`).WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE account_id = ANY\(\$1\)\s+AND created_at >= \$2\s+AND created_at < \$3`).
			WithArgs(pq.Array(acctIDs), hourlyEnd, rangeEndUTC, timezone.Name()).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_date", "cost"}).AddRow("2026-12-30", 1.90))

		mock.ExpectRollback()

		got, err := repo.QuerySelfOperatedUpstreamCostDailyByTimezone(ctx, 7, startDay, endDay, timezone.Name(), loc)
		require.NoError(t, err)
		require.InDelta(t, 11.25, got["2026-12-28"], 1e-9)
		require.InDelta(t, 22.50, got["2026-12-29"], 1e-9)
		require.InDelta(t, 5.00, got["2026-12-30"], 1e-9) // 3.10 hourly + 1.90 raw tail
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing rollup relation degrades cleanly to account-indexed usage_logs query", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		startDay := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
		endDay := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
		acctIDs := []int64{501}

		mock.ExpectQuery(`SELECT id FROM accounts WHERE subsite_id = \$1 ORDER BY id ASC`).
			WithArgs(int64(8)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(501)))
		mock.ExpectBegin()
		mock.ExpectExec(`^SAVEPOINT sp_selfop_cov$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_dimension_coverage c`).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation does not exist"})
		mock.ExpectExec(`^ROLLBACK TO SAVEPOINT sp_selfop_cov$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_cov$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE account_id = ANY\(\$1\)\s+AND created_at >= \$2\s+AND created_at < \$3`).
			WithArgs(pq.Array(acctIDs), startDay.UTC(), endDay.AddDate(0, 0, 1).UTC(), "UTC").
			WillReturnRows(sqlmock.NewRows([]string{"bucket_date", "cost"}).AddRow("2026-12-30", 7.75))
		mock.ExpectRollback()

		got, err := repo.QuerySelfOperatedUpstreamCostDailyByTimezone(ctx, 8, startDay, endDay, "UTC", time.UTC)
		require.NoError(t, err)
		require.InDelta(t, 7.75, got["2026-12-30"], 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing usage_account_hourly after daily read rolls back savepoint and clears partial daily totals before raw fallback", func(t *testing.T) {
		require.NoError(t, timezone.Init("Asia/Shanghai"))
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		loc := timezone.Location()
		startDay := time.Date(2026, 12, 28, 0, 0, 0, 0, loc)
		endDay := time.Date(2026, 12, 29, 0, 0, 0, 0, loc)
		rangeStartUTC := startDay.UTC()
		rangeEndUTC := endDay.AddDate(0, 0, 1).UTC()
		acctIDs := []int64{601}

		mock.ExpectQuery(`SELECT id FROM accounts WHERE subsite_id = \$1 ORDER BY id ASC`).
			WithArgs(int64(9)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(601)))
		mock.ExpectBegin()
		hourlyStart := time.Date(2026, 12, 29, 0, 0, 0, 0, loc).UTC()
		mock.ExpectExec(`^SAVEPOINT sp_selfop_cov$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_dimension_coverage c`).
			WithArgs(rangeStartUTC, rangeEndUTC).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}).AddRow(hourlyStart))
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_cov$`).WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectExec(`^SAVEPOINT sp_selfop_min_daily$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT MIN\(bucket_date\) FROM usage_account_daily`).
			WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_min_daily$`).WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectExec(`^SAVEPOINT sp_selfop_daily$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)FROM usage_account_daily`).
			WithArgs(pq.Array(acctIDs), "2026-12-28", "2026-12-29").
			WillReturnRows(sqlmock.NewRows([]string{"bucket_date", "cost"}).AddRow("2026-12-28", 11.25))
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_daily$`).WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectExec(`^SAVEPOINT sp_selfop_hourly$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)FROM usage_account_hourly`).
			WillReturnError(&pq.Error{Code: "42P01", Message: "relation usage_account_hourly does not exist"})
		mock.ExpectExec(`^ROLLBACK TO SAVEPOINT sp_selfop_hourly$`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`^RELEASE SAVEPOINT sp_selfop_hourly$`).WillReturnResult(sqlmock.NewResult(0, 0))

		// Raw fallback covers full range and must NOT double-count Dec 28's earlier 11.25 daily read!
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE account_id = ANY\(\$1\)\s+AND created_at >= \$2\s+AND created_at < \$3`).
			WithArgs(pq.Array(acctIDs), rangeStartUTC, rangeEndUTC, timezone.Name()).
			WillReturnRows(sqlmock.NewRows([]string{"bucket_date", "cost"}).
				AddRow("2026-12-28", 11.25).
				AddRow("2026-12-29", 4.50))
		mock.ExpectRollback()

		got, err := repo.QuerySelfOperatedUpstreamCostDailyByTimezone(ctx, 9, startDay, endDay, timezone.Name(), loc)
		require.NoError(t, err)
		require.InDelta(t, 11.25, got["2026-12-28"], 1e-9)
		require.InDelta(t, 4.50, got["2026-12-29"], 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
