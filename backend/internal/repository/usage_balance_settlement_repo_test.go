package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func expectBalanceSettlementTransaction(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock`).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SET LOCAL statement_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
}

// settlementReturningColumns mirrors the RETURNING list of the settlement UPDATE:
// the new balance plus the low-balance alert preferences of the same row.
var settlementReturningColumns = []string{
	"id", "balance", "balance_notify_enabled", "balance_notify_threshold",
	"balance_notify_threshold_type", "total_recharged", "bark_notify_enabled", "webhook_notify_enabled",
}

// settledRow builds one RETURNING row for a user with default alert preferences.
func settledRow(rows *sqlmock.Rows, id int64, balance float64) *sqlmock.Rows {
	return rows.AddRow(id, balance, true, nil, "fixed", 0.0, false, false)
}

func TestFlushPendingBalanceSettlementsCoalescesUsers(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE status = 3 AND attempts < \$2 AND available_at <= NOW\(\).*FOR UPDATE SKIP LOCKED`).
		WithArgs(100, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(1, 42, nil, "0.10000000", true).
			AddRow(2, 42, nil, "0.25000000", true).
			AddRow(3, 77, nil, "0.50000000", true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(settledRow(settledRow(sqlmock.NewRows(settlementReturningColumns), 42, 9.65), 77, 4.5))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements.*applied_at = NOW`).
		WithArgs(sqlmock.AnyArg(), 4, 3).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushPendingBalanceSettlements(context.Background(), 100)
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, int64(42), results[0].UserID)
	require.Equal(t, 2, results[0].EventCount)
	require.InDelta(t, 0.35, results[0].Amount, 1e-12)
	require.InDelta(t, 9.65, results[0].NewBalance, 1e-12)
	require.Equal(t, int64(77), results[1].UserID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushPendingBalanceSettlementsSkipsOutboxOnlyForRedisPreappliedRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text, wallet_preapplied.*WHERE status = 3 AND attempts < \$2 AND available_at <= NOW\(\).*FOR UPDATE SKIP LOCKED`).
		WithArgs(100, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(1, 42, nil, "0.10000000", true).
			AddRow(2, 42, nil, "0.20000000", false).
			AddRow(3, 77, nil, "0.50000000", false))
	// Non-preapplied rows update first with the trigger enabled, producing the
	// durable live-wallet delta for legacy/uncovered billing paths.
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(settledRow(settledRow(sqlmock.NewRows(settlementReturningColumns), 42, 9.8), 77, 4.5))
	// Only Redis-finalized charges suppress the generic balance trigger.
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(settledRow(sqlmock.NewRows(settlementReturningColumns), 42, 9.7))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements.*applied_at = NOW`).
		WithArgs(sqlmock.AnyArg(), 4, 3).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushPendingBalanceSettlements(context.Background(), 100)
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.Equal(t, int64(42), results[0].UserID)
	require.InDelta(t, 0.3, results[0].Amount, 1e-12)
	require.InDelta(t, 9.7, results[0].NewBalance, 1e-12)
	require.Equal(t, int64(77), results[1].UserID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushPendingBalanceSettlementsQuarantinesDeletedUser(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE status = 3 AND attempts < \$2 AND available_at <= NOW\(\).*FOR UPDATE SKIP LOCKED`).
		WithArgs(100, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(10, 42, nil, "0.10000000", true).
			AddRow(11, 99, nil, "0.20000000", true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(settledRow(sqlmock.NewRows(settlementReturningColumns), 42, 9.9))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements.*applied_at = NOW`).
		WithArgs(sqlmock.AnyArg(), 4, 3).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements.*user or team is missing or deleted`).
		WithArgs(sqlmock.AnyArg(), 6, 3).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushPendingBalanceSettlements(context.Background(), 100)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, int64(42), results[0].UserID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushPendingBalanceSettlementsBacksOffSelectedRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE status = 3 AND attempts < \$2 AND available_at <= NOW\(\).*FOR UPDATE SKIP LOCKED`).
		WithArgs(100, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).AddRow(1, 42, nil, "0.10000000", true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("lock timeout"))
	mock.ExpectRollback()
	mock.ExpectQuery(`(?s)WITH updated AS \(.*UPDATE billing_balance_settlements.*WHEN attempts \+ 1 >= \$3 THEN NOW\(\) \+ INTERVAL '300 seconds'.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3.*RETURNING attempts.*SELECT COUNT\(\*\) FILTER \(WHERE attempts >= \$3\) FROM updated`).
		WithArgs(sqlmock.AnyArg(), "lock timeout", balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"stalled"}).AddRow(int64(0)))

	repo := &usageBalanceSettlementRepository{db: db}
	_, err = repo.FlushPendingBalanceSettlements(context.Background(), 100)
	require.EqualError(t, err, "lock timeout")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRecordBalanceSettlementFailureEscalatesBackoffWithoutDroppingStatus3(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery(`(?s)WITH updated AS \(.*SET attempts = attempts \+ 1,\s+available_at = CASE\s+WHEN attempts \+ 1 >= \$3 THEN NOW\(\) \+ INTERVAL '300 seconds'.*last_error = \$2.*WHERE id = ANY\(\$1::bigint\[\]\) AND status = 3.*SELECT COUNT\(\*\) FILTER \(WHERE attempts >= \$3\) FROM updated`).
		WithArgs(sqlmock.AnyArg(), "persistent lock contention", balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"stalled"}).AddRow(int64(2)))

	repo := &usageBalanceSettlementRepository{db: db}
	require.NoError(t, repo.recordBalanceSettlementFailure(context.Background(), []int64{10, 11}, errors.New("persistent lock contention")))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushPendingBalanceSettlementsSkipsWhenAnotherInstanceLeads(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock`).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(false))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushPendingBalanceSettlements(context.Background(), 100)
	require.NoError(t, err)
	require.Empty(t, results)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFlushPendingBalanceSettlementsCommitsEmptyBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE status = 3 AND attempts < \$2 AND available_at <= NOW\(\).*ORDER BY available_at, id.*FOR UPDATE SKIP LOCKED`).
		WithArgs(1000, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushPendingBalanceSettlements(context.Background(), 0)
	require.NoError(t, err)
	require.Empty(t, results)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeleteAppliedBalanceSettlementsUsesAdvisoryLockedCtidBatch(t *testing.T) {
	require.NotEqual(t, usageBalanceSettlementAdvisoryLock, usageBalanceSettlementCleanupAdvisoryLock,
		"cleanup must use a distinct advisory lock key from flush")

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	before := time.Now().UTC().Add(-15 * time.Minute)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock\(\$1\)`).
		WithArgs(usageBalanceSettlementCleanupAdvisoryLock).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	mock.ExpectExec(`SET LOCAL lock_timeout = '2s'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SET LOCAL statement_timeout = '8s'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)DELETE FROM billing_balance_settlements\s+WHERE ctid = ANY\(ARRAY\(\s+SELECT ctid\s+FROM billing_balance_settlements\s+WHERE status IN \(4, 5\) AND applied_at < \$1\s+ORDER BY applied_at, id\s+LIMIT \$2\s+\)\)\s+AND status IN \(4, 5\)`).
		WithArgs(before, 5000).
		WillReturnResult(sqlmock.NewResult(0, 321))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	deleted, err := repo.DeleteAppliedBalanceSettlements(context.Background(), before, 0)
	require.NoError(t, err)
	require.Equal(t, int64(321), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeleteAppliedBalanceSettlementsSkipsWhenAnotherInstanceLeads(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock\(\$1\)`).
		WithArgs(usageBalanceSettlementCleanupAdvisoryLock).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(false))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	deleted, err := repo.DeleteAppliedBalanceSettlements(context.Background(), time.Now().UTC(), 5000)
	require.NoError(t, err)
	require.Zero(t, deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

// 结算 UPDATE 的 RETURNING 带出的提醒偏好必须原样进入结果：低余额观察者靠它判断
// 阈值，不再为此查库。同一用户既有预扣行又有普通行时，以第二次 UPDATE（最终状态）为准。
func TestFlushPendingBalanceSettlementsReturnsAlertPreferences(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)SELECT id, user_id, team_id, amount_usd::text.*WHERE status = 3 AND attempts < \$2 AND available_at <= NOW\(\).*FOR UPDATE SKIP LOCKED`).
		WithArgs(100, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(1, 42, nil, "0.10000000", false).
			AddRow(2, 42, nil, "0.20000000", true).
			AddRow(3, 77, nil, "0.50000000", false))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users.*RETURNING u\.id, u\.balance,\s+\(u\.balance_notify_enabled AND u\.status = 'active' AND NOT u\.balance_disabled\),\s+u\.balance_notify_threshold,\s+u\.balance_notify_threshold_type, u\.total_recharged,\s+\(u\.bark_notify_enabled AND u\.bark_device_key_encrypted <> ''\),\s+EXISTS \(\s+SELECT 1 FROM user_notification_channels unc\s+WHERE unc\.user_id = u\.id\s+AND unc\.enabled = TRUE\s+AND unc\.webhook_url_encrypted <> ''\s+\)`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(settlementReturningColumns).
			AddRow(42, 9.9, true, 12.5, "fixed", 100.0, true, false).
			AddRow(77, 4.5, false, nil, "percentage", 250.0, false, true))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(settlementReturningColumns).
			AddRow(42, 9.7, true, 12.5, "fixed", 100.0, true, false))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements.*applied_at = NOW`).
		WithArgs(sqlmock.AnyArg(), 4, 3).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushPendingBalanceSettlements(context.Background(), 100)
	require.NoError(t, err)
	require.Len(t, results, 2)

	first := results[0]
	require.Equal(t, int64(42), first.UserID)
	require.InDelta(t, 9.7, first.NewBalance, 1e-12, "the later (pre-applied) UPDATE is the final state")
	require.InDelta(t, 0.3, first.Amount, 1e-12)
	require.True(t, first.NotifyEnabled)
	require.NotNil(t, first.NotifyThreshold)
	require.InDelta(t, 12.5, *first.NotifyThreshold, 1e-12)
	require.Equal(t, "fixed", first.NotifyThresholdType)
	require.InDelta(t, 100.0, first.TotalRecharged, 1e-12)
	require.True(t, first.BarkNotifyEnabled)
	require.False(t, first.WebhookNotifyEnabled)

	second := results[1]
	require.Equal(t, int64(77), second.UserID)
	require.False(t, second.NotifyEnabled)
	require.Nil(t, second.NotifyThreshold, "a NULL per-user threshold means the global default applies")
	require.Equal(t, "percentage", second.NotifyThresholdType)
	require.InDelta(t, 250.0, second.TotalRecharged, 1e-12)
	require.False(t, second.BarkNotifyEnabled)
	require.True(t, second.WebhookNotifyEnabled)
	require.NoError(t, mock.ExpectationsWereMet())
}

// 积压读取必须是有界查询：深度计数带 LIMIT、最老一笔只看索引序的队首若干行，
// 两处都使用字面量 status = 3（对应 BalanceSettlementPending，避免通用执行计划跳过部分索引）、
// 没有 FOR UPDATE（不和结算 worker 争锁）。
func TestBalanceSettlementBacklogQueryIsBoundedAndIndexShaped(t *testing.T) {
	require.Equal(t, int16(3), service.BalanceSettlementPending, "balanceSettlementBacklogSQL hardcodes status = 3")

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery(`(?s)WITH head_sample AS \(\s+SELECT attempts, created_at\s+FROM billing_balance_settlements\s+WHERE status = 3\s+ORDER BY available_at, id\s+LIMIT \$1\s+\).*COUNT\(\*\)::bigint.*FILTER \(WHERE attempts < \$2\).*FILTER \(WHERE attempts >= \$2\).*MIN\(created_at\) FILTER \(WHERE attempts < \$2\).*FROM head_sample`).
		WithArgs(int64(40000), balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"pending", "active_pending", "stalled_count", "oldest_ms"}).AddRow(int64(1234), int64(1231), int64(3), int64(2500)))

	repo := &usageBalanceSettlementRepository{db: db}
	backlog, err := repo.BalanceSettlementBacklog(context.Background(), 40000)
	require.NoError(t, err)
	require.Equal(t, int64(1234), backlog.Pending)
	require.Equal(t, int64(1231), backlog.ActivePending)
	require.True(t, backlog.HasActivePending)
	require.False(t, backlog.PendingCapped)
	require.Equal(t, 2500*time.Millisecond, backlog.OldestAge)
	require.Equal(t, int64(3), backlog.StalledCount)
	require.NoError(t, mock.ExpectationsWereMet())

	require.NotContains(t, balanceSettlementBacklogSQL, "FOR UPDATE")
	require.NotContains(t, balanceSettlementBacklogSQL, "status = $")
}

func TestBalanceSettlementBacklogReportsCappedDepthAndDefaultsTheCap(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery(`(?s)FROM billing_balance_settlements`).
		WithArgs(int64(20000), balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"pending", "active_pending", "stalled_count", "oldest_ms"}).AddRow(int64(20000), int64(20000), int64(0), int64(0)))

	repo := &usageBalanceSettlementRepository{db: db}
	backlog, err := repo.BalanceSettlementBacklog(context.Background(), 0)
	require.NoError(t, err)
	require.True(t, backlog.PendingCapped, "reaching the cap means \"at least this many\"")
	require.Equal(t, int64(20000), backlog.Pending)
	require.Equal(t, int64(20000), backlog.ActivePending)
	require.True(t, backlog.HasActivePending)
	require.Zero(t, backlog.OldestAge)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBalanceSettlementBacklogPropagatesQueryError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery(`(?s)FROM billing_balance_settlements`).WillReturnError(errors.New("db down"))

	repo := &usageBalanceSettlementRepository{db: db}
	_, err = repo.BalanceSettlementBacklog(context.Background(), 100)
	require.EqualError(t, err, "db down")

	var nilRepo *usageBalanceSettlementRepository
	_, err = nilRepo.BalanceSettlementBacklog(context.Background(), 100)
	require.Error(t, err)
}

func TestFlushPendingBalanceSettlementsOrdersTeamsBeforeUsersAndResetsSkipFlag(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(true)

	expectBalanceSettlementTransaction(mock)
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements.*WHERE status = 3 AND attempts < \$2`).
		WithArgs(100, balanceSettlementStalledAttemptsThreshold).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "team_id", "amount", "wallet_preapplied"}).
			AddRow(1, 42, nil, "0.25000000", false).
			AddRow(2, 42, 9, "0.50000000", false).
			AddRow(3, 77, nil, "0.15000000", true).
			AddRow(4, 77, 12, "0.30000000", true))

	// Strict lock/update order: teams first (unapplied, then SET LOCAL + preapplied),
	// then RESET outbox flag before unapplied users, then SET LOCAL + preapplied users.
	mock.ExpectQuery(`(?s)WITH deltas\(team_id, amount_usd\).*UPDATE teams`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance"}).AddRow(9, 19.5))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(team_id, amount_usd\).*UPDATE teams`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "balance"}).AddRow(12, 14.7))
	mock.ExpectExec(`RESET sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(settlementReturningColumns).AddRow(42, 9.75, false, nil, "fixed", 0.0, false, false))
	mock.ExpectExec(`SET LOCAL sub2api.skip_live_balance_outbox`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)WITH deltas\(user_id, amount_usd\).*UPDATE users`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows(settlementReturningColumns).AddRow(77, 4.85, false, nil, "fixed", 0.0, false, false))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements.*applied_at = NOW`).
		WithArgs(sqlmock.AnyArg(), 4, 3).
		WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectCommit()

	repo := &usageBalanceSettlementRepository{db: db}
	results, err := repo.FlushPendingBalanceSettlements(context.Background(), 100)
	require.NoError(t, err)
	require.Len(t, results, 4)
	require.NoError(t, mock.ExpectationsWereMet())
}
