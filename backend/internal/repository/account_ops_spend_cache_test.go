package repository

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestAccountOpsSpendCache_RedisFlushPruneAndDBFallback(t *testing.T) {
	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	cache := newAccountOpsSpendCache(rdb)
	now := time.Now().UTC().Truncate(time.Minute)

	// Record buckets and flush synchronously.
	cache.Record(42, 1.5, now.Add(-2*time.Minute))
	cache.Record(42, 0.5, now.Add(-2*time.Minute))
	cache.Record(42, 2.0, now.Add(-10*time.Minute))
	cache.Record(42, 4.0, now.Add(-30*time.Minute))
	cache.flushOnce(context.Background(), now)

	// Seed >95 fields to verify lazy pruning bounds hash size <=95.
	oldKey := accountOpsSpendKeyPrefix + "42"
	for i := 0; i < 110; i++ {
		mr.HSet(oldKey, strconv.FormatInt(now.Unix()/60-int64(i+5), 10), "1000")
	}
	cache.pruneIfOversized(context.Background(), oldKey, now.Unix()/60-accountOpsSpendRetentionMinutes)
	hlen, err := rdb.HLen(context.Background(), oldKey).Result()
	require.NoError(t, err)
	require.LessOrEqual(t, hlen, int64(accountOpsSpendMaxFields))

	// Read back from Redis (42) and fallback to indexed usage_logs SQL (99).
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.accountOpsSpend = cache

	mock.ExpectQuery(`FROM usage_logs`).
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "epoch_min", "cost", "reqs"}).
			AddRow(int64(99), now.Add(-3*time.Minute).Unix()/60, 3.25, int64(4)))

	out, err := repo.ReadAccountOpsSpend(context.Background(), []int64{42, 99}, now)
	require.NoError(t, err)
	require.Equal(t, "redis", out[42].Source)
	require.InDelta(t, 2.0, out[42].Spend5m, 0.001)
	require.Equal(t, "usage_logs", out[99].Source)
	require.InDelta(t, 3.25, out[99].Spend5m, 0.001)
	require.Equal(t, int64(4), out[99].Requests5m)

	// Cooldown hit reuses cached fallback summary for 99 without re-querying DB.
	outCached, err := repo.ReadAccountOpsSpend(context.Background(), []int64{42, 99}, now.Add(15*time.Second))
	require.NoError(t, err)
	require.Equal(t, "usage_logs", outCached[99].Source)
	require.InDelta(t, 3.25, outCached[99].Spend5m, 0.001)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestObserveThreshold_RepeatRemindIdempotentAndEtaEvent(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := &accountOpsRepository{db: db}

	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	lastSent := base
	now := base.Add(31 * time.Minute)

	// Active & adverse after 31m with repeat_minutes=30 and no in-flight event -> writes phase='remind' episode='ep-1:r:1'.
	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO account_ops_threshold_monitors`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT criteria,identity,episode_id,adverse,eligible,healthy_since,checked_at,last_alert_sent_at,repeat_count`).
		WillReturnRows(sqlmock.NewRows([]string{"criteria", "identity", "episode_id", "adverse", "eligible", "healthy_since", "checked_at", "last_alert_sent_at", "repeat_count"}).
			AddRow("crit", "grp-1", "ep-1", true, true, nil, base, lastSent, 0))
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM account_ops_threshold_events`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`UPDATE account_ops_threshold_monitors SET`).
		WithArgs("grp-1", "balance_threshold", int64(101), "crit", "grp-1", "ep-1", true, true, sqlmock.AnyArg(), now, now, 1).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO account_ops_threshold_events`).
		WithArgs(sqlmock.AnyArg(), "ep-1:r:1", "remind", true, int64(101), "grp-1", "Group 1", "balance_threshold", "Acct 1", now, "pending", sqlmock.AnyArg(), "grp-1", "crit").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ev := service.AccountOpsEvent{
		AccountID: 101, AccountName: "Acct 1", GroupID: "grp-1", GroupName: "Group 1",
		Identity: "grp-1", Criteria: "crit", Kind: "balance_threshold", RepeatMinutes: 30,
	}
	require.NoError(t, repo.ObserveThreshold(context.Background(), ev, "active", now, true, true))

	// ObserveBalanceEta queues balance_eta with phase='alert'.
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE account_ops_threshold_monitors SET eta_state=`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO account_ops_threshold_events`).
		WithArgs(sqlmock.AnyArg(), "eta-1:tier:20", true, int64(101), "grp-1", "Group 1", "Acct 1", sqlmock.AnyArg(), "pending", sqlmock.AnyArg(), "grp-1", "crit").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	etaEv := service.AccountOpsEvent{
		AccountID: 101, AccountName: "Acct 1", GroupID: "grp-1", GroupName: "Group 1",
		Identity: "grp-1", Criteria: "crit", Kind: "balance_eta", Phase: "alert", EpisodeID: "eta-1:tier:20",
	}
	require.NoError(t, repo.ObserveBalanceEta(context.Background(), etaEv, []byte(`{"lowest_tier_notified":20}`), true, true, false))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestReserveRobotTest_CommitsBeforeSleeping(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := &accountOpsRepository{db: db}

	now := time.Now().UTC()
	last := now.Add(-3050 * time.Millisecond) // only ~50ms wait so test runs fast
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT value::timestamptz FROM settings`).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(last))
	mock.ExpectQuery(`SELECT clock_timestamp\(\)`).
		WillReturnRows(sqlmock.NewRows([]string{"clock_timestamp"}).AddRow(now))
	mock.ExpectExec(`INSERT INTO settings`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	start := time.Now()
	require.NoError(t, repo.ReserveRobotTest(context.Background(), "bot-hash"))
	require.GreaterOrEqual(t, time.Since(start), 30*time.Millisecond)

	// When queue wait exceeds 10s budget, requeue back to pending without burning an attempt.
	futureLast := now.Add(15 * time.Second)
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT value::timestamptz FROM settings`).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(futureLast))
	mock.ExpectQuery(`SELECT clock_timestamp\(\)`).
		WillReturnRows(sqlmock.NewRows([]string{"clock_timestamp"}).AddRow(now))
	mock.ExpectExec(`UPDATE account_ops_threshold_events SET state='pending',attempts=GREATEST`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	owned, err := repo.ReserveRobotDelivery(context.Background(), &service.AccountOpsEvent{ID: "ev-1", Phase: "alert", Lease: "l1"}, "robot:1", "wecom", "bot-hash")
	require.NoError(t, err)
	require.False(t, owned)
	require.NoError(t, mock.ExpectationsWereMet())
}
