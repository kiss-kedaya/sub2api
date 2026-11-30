package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestTeamLiveBalanceAdjustmentOutboxClaimSQLPreservesUnbrokenPrefix(t *testing.T) {
	require.Contains(t, liveTeamBalanceOutboxClaimSQL, "locked AS MATERIALIZED")
	require.Contains(t, liveTeamBalanceOutboxClaimSQL, "FOR UPDATE OF o SKIP LOCKED")
	require.Contains(t, liveTeamBalanceOutboxClaimSQL, "missing.seq < l.seq")
	require.Contains(t, liveTeamBalanceOutboxClaimSQL, "missing.team_id = l.team_id")
	lockedIdx := indexAfter(liveTeamBalanceOutboxClaimSQL, "locked AS MATERIALIZED")
	require.Greater(t, lockedIdx, 0)
	lockedSection := liveTeamBalanceOutboxClaimSQL[lockedIdx:]
	claimedIdx := indexAfter(lockedSection, "claimed AS")
	require.Greater(t, claimedIdx, 0)
	lockedOnly := lockedSection[:claimedIdx]
	require.Contains(t, lockedOnly, "o.delivered_at IS NULL")
	require.Contains(t, lockedOnly, "o.available_at <= NOW()")
	require.Contains(t, lockedOnly, "o.claimed_at IS NULL OR o.claimed_at < NOW()")
}

func indexAfter(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestTeamLiveBalanceAdjustmentOutboxClaimIsolatesOutOfRangeDelta(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	createdAt := time.Now().UTC()
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock\(\$1::bigint\)`).
		WithArgs(liveTeamBalanceOutboxClaimLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"acquired"}).AddRow(true))
	mock.ExpectExec(`SET LOCAL enable_sort = off; SET LOCAL jit = off`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	// Team 10 has event 101 exceeding 2^53-1 at scale 8 and successor 102; Team 20 has valid event 201.
	// Event 101 must remain claimed (NEVER discarded via delivered_at=NOW()) and be returned with
	// RequiresReconcile=true so the worker reconciles from PostgreSQL; successor 102 is released cleanly.
	mock.ExpectQuery(`(?s)WITH RECURSIVE pending_teams`).
		WithArgs("worker-team", 64, int64(30), service.LiveBalanceOutboxPerUserMaxBatchSize, int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "team_id", "predecessor_id", "delta", "attempts", "created_at"}).
			AddRow(101, 10, 0, "90071992.54740992", 0, createdAt).
			AddRow(102, 10, 101, "1.00000000", 0, createdAt).
			AddRow(201, 20, 0, "2.50000000", 0, createdAt))
	mock.ExpectExec(`(?s)UPDATE live_team_balance_adjustment_outbox.*SET claimed_at = NULL.*claimed_by = NULL.*WHERE id = ANY\(\$1::bigint\[\]\)`).
		WithArgs(pq.Array([]int64{102}), "worker-team").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)SELECT COUNT\(team_id\), COALESCE\(MAX\(team_id\), 0\)`).
		WithArgs(int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"count", "max_team_id"}).AddRow(2, int64(20)))
	mock.ExpectCommit()

	events, err := (&liveBalanceAdjustmentOutboxRepository{db: db}).ClaimTeam(context.Background(), "worker-team", 64, 30*time.Second)
	require.NoError(t, err)
	require.Len(t, events, 2)
	require.Equal(t, int64(101), events[0].ID)
	require.Equal(t, int64(10), events[0].TeamID)
	require.True(t, events[0].RequiresReconcile)
	require.Contains(t, events[0].DecodeError, "exceeds exact Redis money range")
	require.Equal(t, int64(201), events[1].ID)
	require.Equal(t, int64(20), events[1].TeamID)
	require.False(t, events[1].RequiresReconcile)
	require.Equal(t, int64(250000000), events[1].DeltaUnits)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamLiveBalanceAdjustmentOutboxBatchMismatchReturnsAffectedCount(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := &liveBalanceAdjustmentOutboxRepository{db: db}
	ctx := context.Background()

	mock.ExpectExec(`(?s)UPDATE live_team_balance_adjustment_outbox.*delivered_at = NOW`).
		WithArgs(pq.Array([]int64{1, 2, 3}), "w1").
		WillReturnResult(sqlmock.NewResult(0, 2))
	acked, err := repo.MarkTeamDeliveredBatch(ctx, []int64{1, 2, 3}, "w1")
	require.ErrorContains(t, err, "updated 2 of 3")
	require.Equal(t, int64(2), acked)

	retryAt := time.Now().UTC().Add(time.Minute)
	mock.ExpectExec(`(?s)UPDATE live_team_balance_adjustment_outbox.*attempts = attempts \+ 1`).
		WithArgs(pq.Array([]int64{4, 5}), "w1", retryAt, "boom").
		WillReturnResult(sqlmock.NewResult(0, 1))
	retried, err := repo.RetryTeamClaimedBatch(ctx, []int64{4, 5}, "w1", retryAt, "boom")
	require.ErrorContains(t, err, "updated 1 of 2")
	require.Equal(t, int64(1), retried)

	mock.ExpectExec(`(?s)UPDATE live_team_balance_adjustment_outbox.*SET claimed_at = NULL.*claimed_by = NULL`).
		WithArgs(pq.Array([]int64{8, 9}), "w1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	released, err := repo.ReleaseTeamClaimedBatch(ctx, []int64{8, 9}, "w1")
	require.ErrorContains(t, err, "updated 1 of 2")
	require.Equal(t, int64(1), released)

	mock.ExpectExec(`(?s)UPDATE live_team_balance_adjustment_outbox.*last_error = \$3`).
		WithArgs(pq.Array([]int64{6, 7}), "w1", "abandoned").
		WillReturnResult(sqlmock.NewResult(0, 1))
	abandoned, err := repo.AbandonTeamClaimedBatch(ctx, []int64{6, 7}, "w1", "abandoned")
	require.ErrorContains(t, err, "updated 1 of 2")
	require.Equal(t, int64(1), abandoned)

	require.NoError(t, mock.ExpectationsWereMet())
}
