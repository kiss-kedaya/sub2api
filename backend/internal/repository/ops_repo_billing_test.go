package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestOpsRepositoryBillingStockReadersAvoidUsageLogs(t *testing.T) {
	require.NotContains(t, opsBillingNegativeBalanceUsersSQL, "usage_logs")
	require.NotContains(t, opsBillingStuckHoldsSQL, "usage_logs")
	require.Contains(t, opsBillingStuckHoldsSQL, "WHERE status IN (0, 1)")

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := &opsRepository{db: db}
	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\)\s+FROM users\s+WHERE balance < 0 AND deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(7)))
	neg, err := repo.GetBillingNegativeBalanceUsers(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(7), neg)

	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\)\s+FROM billing_balance_settlements\s+WHERE status IN \(0, 1\)\s+AND expires_at IS NOT NULL\s+AND expires_at < NOW\(\)`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(13)))
	holds, err := repo.GetBillingStuckHolds(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(13), holds)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepositoryBillingStockReadersHandleNilAndErrors(t *testing.T) {
	var nilRepo *opsRepository
	_, err := nilRepo.GetBillingNegativeBalanceUsers(context.Background())
	require.Error(t, err)
	_, err = nilRepo.GetBillingStuckHolds(context.Background())
	require.Error(t, err)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := &opsRepository{db: db}
	mock.ExpectQuery(`FROM users`).WillReturnError(errors.New("users down"))
	_, err = repo.GetBillingNegativeBalanceUsers(context.Background())
	require.ErrorContains(t, err, "users down")

	mock.ExpectQuery(`FROM billing_balance_settlements`).WillReturnError(errors.New("holds down"))
	_, err = repo.GetBillingStuckHolds(context.Background())
	require.ErrorContains(t, err, "holds down")

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepositoryGetBillingAnomalySnapshotPopulatesAllFields(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)
	end := start.Add(5 * time.Minute)
	prevStart := start.Add(-5 * time.Minute)

	mock.ExpectBegin()
	mock.ExpectQuery(`FROM ops_traffic_metrics_1m`).
		WithArgs(prevStart, end).
		WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).AddRow(int64(0), nil))
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT set_config\('enable_indexonlyscan', 'off', true\)`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("off"))
	mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$3 AND created_at < \$2`).
		WithArgs(start, end, prevStart).
		WillReturnRows(sqlmock.NewRows([]string{
			"metered_requests", "zero_cost_requests", "window_cost", "previous_window_cost", "previous_zero_cost_requests",
		}).AddRow(int64(200), int64(4), 12.5, 10.0, int64(2)))
	mock.ExpectRollback()
	mock.ExpectQuery(`FROM users`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(3)))
	mock.ExpectQuery(`FROM billing_balance_settlements`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(5)))

	repo := &opsRepository{db: db}
	snap, err := repo.GetBillingAnomalySnapshot(context.Background(), start, end)
	require.NoError(t, err)
	require.Equal(t, int64(200), snap.MeteredRequests)
	require.Equal(t, int64(4), snap.ZeroCostRequests)
	require.InDelta(t, 12.5, snap.WindowCostUSD, 1e-9)
	require.InDelta(t, 10.0, snap.PreviousWindowCostUSD, 1e-9)
	require.Equal(t, int64(2), snap.PreviousWindowZeroCostRequests)
	require.Equal(t, int64(3), snap.NegativeBalanceUsers)
	require.Equal(t, int64(5), snap.StuckHolds)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepositoryGetBillingAnomalySnapshotInteriorGapFallsBackWithSkipScanGuard(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)
	end := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	prevStart := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	// Interior gap (58 of 60 contiguous minutes) rejects gapped rollup so late-row
	// buckets cannot be read stale, and falls back to raw usage_logs with
	// enable_indexonlyscan=off inside a read-only snapshot.
	mock.ExpectQuery(`FROM ops_traffic_metrics_1m`).
		WithArgs(prevStart, end).
		WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
			AddRow(int64(58), time.Date(2026, 12, 5, 10, 59, 0, 0, time.UTC)))
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT set_config\('enable_indexonlyscan', 'off', true\)`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("off"))
	mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$3 AND created_at < \$2`).
		WithArgs(start, end, prevStart).
		WillReturnRows(sqlmock.NewRows([]string{
			"metered_requests", "zero_cost_requests", "window_cost", "previous_window_cost", "previous_zero_cost_requests",
		}).AddRow(int64(900), int64(5), 90.0, 80.0, int64(4)))
	mock.ExpectRollback()
	mock.ExpectQuery(`FROM users`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(2)))
	mock.ExpectQuery(`FROM billing_balance_settlements`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))

	repo := &opsRepository{db: db}
	snap, err := repo.GetBillingAnomalySnapshot(context.Background(), start, end)
	require.NoError(t, err)
	require.Equal(t, int64(900), snap.MeteredRequests)
	require.Equal(t, int64(5), snap.ZeroCostRequests)
	require.InDelta(t, 90.0, snap.WindowCostUSD, 1e-9)
	require.InDelta(t, 80.0, snap.PreviousWindowCostUSD, 1e-9)
	require.Equal(t, int64(4), snap.PreviousWindowZeroCostRequests)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepositoryZeroCostFilterExcludesWaivedExplicitFreeSubscriptionAndQuantized(t *testing.T) {
	// Verify raw SQL excludes:
	// - DiagFlagZeroOutputWaived (2) | DiagFlagExplicitFree (512) => bitmask 514
	// - subscription rows (billing_type != 0)
	// - zero rate_multiplier (COALESCE(rate_multiplier, 1) > 0)
	// - sub-cent quantized rows (total_cost > 0)
	for _, snippet := range []string{
		"AND actual_cost = 0",
		"AND total_cost = 0",
		"AND billing_type = 0",
		"AND COALESCE(rate_multiplier, 1) > 0",
		"AND (COALESCE(diag_flags, 0) & 514) = 0",
	} {
		require.Contains(t, opsBillingUsageWindowRawSQL, snippet)
		require.Contains(t, opsBillingTopZeroCostModelsSQL, snippet)
	}

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	end := start.Add(5 * time.Minute)
	groupFilter := int64(12)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT set_config\('enable_indexonlyscan', 'off', true\)`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("off"))
	mock.ExpectQuery(`(?s)AND \(\$3::bigint IS NULL OR group_id = \$3\).*GROUP BY model, COALESCE\(group_id, 0\)\s+ORDER BY cnt DESC, model ASC\s+LIMIT \$4`).
		WithArgs(start, end, groupFilter, 3).
		WillReturnRows(sqlmock.NewRows([]string{"model", "group_id", "cnt"}).
			AddRow("unpriced-foo", int64(12), int64(25)).
			AddRow("empty-bar", int64(36), int64(7)))
	mock.ExpectRollback()

	repo := &opsRepository{db: db}
	items, err := repo.GetTopZeroCostModels(context.Background(), start, end, &groupFilter, 3)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, "unpriced-foo", items[0].Model)
	require.Equal(t, int64(12), items[0].GroupID)
	require.Equal(t, int64(25), items[0].Count)

	// Minor 3 regression: repo hard-clamps window width to <= 6h.
	wideStart := end.Add(-24 * time.Hour)
	clampedStart := end.Add(-6 * time.Hour)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT set_config\('enable_indexonlyscan', 'off', true\)`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("off"))
	mock.ExpectQuery(`(?s)LIMIT \$4`).
		WithArgs(clampedStart, end, nil, 3).
		WillReturnRows(sqlmock.NewRows([]string{"model", "group_id", "cnt"}))
	mock.ExpectRollback()

	clampedItems, err := repo.GetTopZeroCostModels(context.Background(), wideStart, end, nil, 3)
	require.NoError(t, err)
	require.Empty(t, clampedItems)
	require.NoError(t, mock.ExpectationsWereMet())
}
