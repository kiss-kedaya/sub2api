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

func TestOpsRepositoryGetBillingAnomalySnapshotGapTolerantRollupDisablesSkipScan(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)
	end := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	prevStart := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	missingPrev := time.Date(2026, 12, 5, 10, 12, 0, 0, time.UTC)
	missingCur := time.Date(2026, 12, 5, 10, 59, 0, 0, time.UTC)

	mock.ExpectBegin()
	// 58 of 60 minutes present (2 missing: 10:12 in prev, 10:59 in cur).
	mock.ExpectQuery(`FROM ops_traffic_metrics_1m`).
		WithArgs(prevStart, end).
		WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
			AddRow(int64(58), time.Date(2026, 12, 5, 10, 58, 0, 0, time.UTC)))
	mock.ExpectQuery(`(?s)FROM generate_series\(\$1::timestamptz.*FROM ops_traffic_metrics_1m`).
		WithArgs(prevStart, end, maxBillingAnomalyRollupGaps+1).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}).
			AddRow(missingPrev).
			AddRow(missingCur))
	// Sum all 58 covered buckets from ops_traffic_metrics_1m.
	mock.ExpectQuery(`(?s)FROM ops_traffic_metrics_1m\s+WHERE scope = 0`).
		WithArgs(start, end, prevStart).
		WillReturnRows(sqlmock.NewRows([]string{
			"metered_requests", "zero_cost_requests", "window_cost", "previous_window_cost", "previous_zero_cost_requests",
		}).AddRow(int64(500), int64(2), 50.0, 40.0, int64(1)))
	// Disable PG18 Index-Only Skip Scan once before patching the 2 missing 1m slices.
	mock.ExpectQuery(`SELECT set_config\('enable_indexonlyscan', 'off', true\)`).
		WillReturnRows(sqlmock.NewRows([]string{"set_config"}).AddRow("off"))
	mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$3 AND created_at < \$2`).
		WithArgs(start, missingPrev.Add(time.Minute), missingPrev).
		WillReturnRows(sqlmock.NewRows([]string{
			"metered_requests", "zero_cost_requests", "window_cost", "previous_window_cost", "previous_zero_cost_requests",
		}).AddRow(int64(0), int64(0), 0.0, 2.5, int64(1)))
	mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$3 AND created_at < \$2`).
		WithArgs(start, missingCur.Add(time.Minute), missingCur).
		WillReturnRows(sqlmock.NewRows([]string{
			"metered_requests", "zero_cost_requests", "window_cost", "previous_window_cost", "previous_zero_cost_requests",
		}).AddRow(int64(20), int64(1), 3.0, 0.0, int64(0)))
	mock.ExpectRollback()
	mock.ExpectQuery(`FROM users`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery(`FROM billing_balance_settlements`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))

	repo := &opsRepository{db: db}
	snap, err := repo.GetBillingAnomalySnapshot(context.Background(), start, end)
	require.NoError(t, err)
	require.Equal(t, int64(520), snap.MeteredRequests)
	require.Equal(t, int64(3), snap.ZeroCostRequests)
	require.InDelta(t, 53.0, snap.WindowCostUSD, 1e-9)
	require.InDelta(t, 42.5, snap.PreviousWindowCostUSD, 1e-9)
	require.Equal(t, int64(2), snap.PreviousWindowZeroCostRequests)
	require.Equal(t, int64(1), snap.NegativeBalanceUsers)
	require.Equal(t, int64(0), snap.StuckHolds)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepositoryGetBillingAnomalySnapshotOverThresholdGapsFallsBackWithSkipScanGuard(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 5, 10, 30, 0, 0, time.UTC)
	end := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	prevStart := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	// 40 of 60 minutes present (20 missing > maxBillingAnomalyRollupGaps=10) -> single raw fallback with enable_indexonlyscan=off.
	mock.ExpectQuery(`FROM ops_traffic_metrics_1m`).
		WithArgs(prevStart, end).
		WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket_start"}).
			AddRow(int64(40), time.Date(2026, 12, 5, 10, 59, 0, 0, time.UTC)))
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
