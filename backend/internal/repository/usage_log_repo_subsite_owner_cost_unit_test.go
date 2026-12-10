//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestSumSubsiteOwnerUsageCost_RequiresMatchingBoundedScope(t *testing.T) {
	repo := &usageLogRepository{}
	start := time.Now().Add(-time.Hour)
	end := time.Now()

	_, err := repo.SumSubsiteOwnerUsageCost(context.Background(), 7, UsageLogFilters{UserSubsiteID: 8, StartTime: &start, EndTime: &end})
	require.ErrorIs(t, err, errSubsiteOwnerCostScope, "cross-tenant scope must be refused")
	_, err = repo.SumSubsiteOwnerUsageCost(context.Background(), 7, UsageLogFilters{UserSubsiteID: 7})
	require.ErrorIs(t, err, errSubsiteOwnerCostScope, "unbounded window must be refused")
	_, err = repo.SumSubsiteOwnerUsageCost(context.Background(), 0, UsageLogFilters{StartTime: &start, EndTime: &end})
	require.ErrorIs(t, err, errSubsiteOwnerCostScope)
}

func TestSumSubsiteOwnerUsageCost_JoinsOnlyOwnLedgerConsumptionRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	// Args: user subsite scope, start, end, then the owner subsite id used by the cost expression.
	mock.ExpectQuery(`(?s)SUM\(ROUND\(CASE\s+WHEN ul\.subsite_id = \$4 THEN\s+COALESCE\(ul\.account_stats_cost, ul\.total_cost\) \* COALESCE\(ul\.account_rate_multiplier, 1\)\s+ELSE COALESCE\(scl\.platform_cost, ul\.actual_cost\)\s+END, 8\)\).*FROM usage_logs\s+WHERE EXISTS \(SELECT 1 FROM users u WHERE u\.id = usage_logs\.user_id AND u\.subsite_id = \$1 AND \(u\.subsite_bound_at IS NULL OR usage_logs\.created_at >= u\.subsite_bound_at\)\).*LEFT JOIN LATERAL \(\s*SELECT scl\.platform_cost\s+FROM subsite_commission_ledger scl\s+WHERE scl\.subsite_id = \$4\s+AND scl\.source_type IN \('usage', 'media', 'batch_image', 'video', 'ws', 'tool'\)\s+AND scl\.source_ref_id = ul\.request_id\s+ORDER BY scl\.id ASC\s+LIMIT 1\s*\) scl ON ul\.subsite_id IS DISTINCT FROM \$4 AND ul\.request_id <> ''`).
		WithArgs(int64(7), start, end, int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(2.41234568))

	repo := &usageLogRepository{sql: db}
	total, err := repo.SumSubsiteOwnerUsageCost(context.Background(), 7, UsageLogFilters{UserSubsiteID: 7, StartTime: &start, EndTime: &end})
	require.NoError(t, err)
	require.Equal(t, 2.41234568, total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListSubsiteUsagePlatformCosts_ScopedAndDeduplicated(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND source_type IN \('usage', 'media', 'batch_image', 'video', 'ws', 'tool'\)\s+AND source_ref_id = ANY\(\$2\)\s+ORDER BY id ASC`).
		WithArgs(int64(7), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"source_ref_id", "platform_cost"}).
			AddRow("req_a", 0.5).
			AddRow("req_a", 0.9))

	repo := &usageLogRepository{sql: db}
	got, err := repo.ListSubsiteUsagePlatformCosts(context.Background(), 7, []string{"req_a", " req_a ", "", "req_b"})
	require.NoError(t, err)
	require.Equal(t, map[string]float64{"req_a": 0.5}, got, "first row by id ASC wins deterministically, matching SumSubsiteOwnerUsageCost")
	require.NoError(t, mock.ExpectationsWereMet())

	empty, err := repo.ListSubsiteUsagePlatformCosts(context.Background(), 7, []string{"  "})
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)
}
