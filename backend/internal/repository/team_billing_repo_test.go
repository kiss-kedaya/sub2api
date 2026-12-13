//go:build unit

package repository

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestMigrations376To383AndRunnerRegistration(t *testing.T) {
	t.Parallel()

	m376, err := os.ReadFile(filepath.Join("..", "..", "migrations", "376_usage_logs_team_id.sql"))
	require.NoError(t, err)
	s376 := string(m376)
	require.True(t, strings.HasPrefix(strings.TrimSpace(s376), "SET LOCAL lock_timeout = '5s';"))
	require.Contains(t, s376, "ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS team_id BIGINT NULL;")
	require.NotContains(t, strings.ToUpper(s376), "REFERENCES")

	m377, err := os.ReadFile(filepath.Join("..", "..", "migrations", "377_usage_logs_team_created_index_notx.sql"))
	require.NoError(t, err)
	s377 := string(m377)
	require.Contains(t, s377, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_team_created")
	require.Contains(t, s377, "ON usage_logs (team_id, created_at DESC)")
	require.Contains(t, s377, "WHERE team_id IS NOT NULL")

	// Non-transactional runner registration must validate 377_ without error.
	dbMig, mockMig, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = dbMig.Close() }()
	mockMig.ExpectQuery(regexp.QuoteMeta("SELECT EXISTS")).
		WithArgs(usageLogsTeamCreatedIndex).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	require.NoError(t, prepareNonTransactionalMigration(context.Background(), dbMig, "377_usage_logs_team_created_index_notx.sql"))
	require.NoError(t, mockMig.ExpectationsWereMet())

	m378, err := os.ReadFile(filepath.Join("..", "..", "migrations", "378_billing_settlements_team_id.sql"))
	require.NoError(t, err)
	s378 := string(m378)
	require.True(t, strings.HasPrefix(strings.TrimSpace(s378), "SET LOCAL lock_timeout = '5s';"))
	require.Contains(t, s378, "ALTER TABLE billing_balance_settlements ADD COLUMN IF NOT EXISTS team_id BIGINT NULL;")

	m379, err := os.ReadFile(filepath.Join("..", "..", "migrations", "379_batch_image_jobs_team_id.sql"))
	require.NoError(t, err)
	s379 := string(m379)
	require.True(t, strings.HasPrefix(strings.TrimSpace(s379), "SET LOCAL lock_timeout = '5s';"))
	require.Contains(t, s379, "ALTER TABLE batch_image_jobs")
	require.Contains(t, s379, "ADD COLUMN IF NOT EXISTS team_id BIGINT NULL")
	require.NotContains(t, strings.ToUpper(s379), "CREATE INDEX")

	m381, err := os.ReadFile(filepath.Join("..", "..", "migrations", "381_batch_image_jobs_team_id_index_notx.sql"))
	require.NoError(t, err)
	s381 := strings.TrimSpace(string(m381))
	require.Equal(t,
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_batch_image_jobs_team_id ON batch_image_jobs (team_id, created_at DESC) WHERE team_id IS NOT NULL;",
		s381,
	)

	dbMig381, mockMig381, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = dbMig381.Close() }()
	mockMig381.ExpectQuery(regexp.QuoteMeta("SELECT EXISTS")).
		WithArgs(batchImageJobsTeamIDIndex).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	require.NoError(t, prepareNonTransactionalMigration(context.Background(), dbMig381, batchImageJobsTeamIDIndexMigration))
	require.NoError(t, mockMig381.ExpectationsWereMet())

	m382, err := os.ReadFile(filepath.Join("..", "..", "migrations", "382_billing_settlements_team_unsettled_index_notx.sql"))
	require.NoError(t, err)
	s382 := strings.TrimSpace(string(m382))
	require.Contains(t, s382, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_billing_balance_settlements_team_unsettled")
	require.Contains(t, s382, "WHERE status IN (0, 1, 2, 3) AND team_id IS NOT NULL")

	m383, err := os.ReadFile(filepath.Join("..", "..", "migrations", "383_subsite_commission_ledger_funding_scope.sql"))
	require.NoError(t, err)
	s383 := string(m383)
	require.True(t, strings.HasPrefix(strings.TrimSpace(s383), "SET LOCAL lock_timeout = '5s';"))
	require.Contains(t, s383, "ALTER TABLE subsite_commission_ledger")
	require.Contains(t, s383, "ADD COLUMN IF NOT EXISTS funding_scope VARCHAR(16) NOT NULL DEFAULT 'personal'")
}

func TestUsageLogInsertAndSelectColumnsIncludeTeamID(t *testing.T) {
	t.Parallel()

	require.Len(t, usageLogInsertArgTypes, 74)
	require.Equal(t, "bigint", usageLogInsertArgTypes[11])
	require.Contains(t, usageLogSelectColumns, "team_id")

	teamID := int64(42)
	row := &service.UsageLog{
		UserID:    7,
		APIKeyID:  11,
		AccountID: 13,
		RequestID: "req-team-shape",
		Model:     "claude-sonnet-4-6",
		TeamID:    &teamID,
		CreatedAt: time.Now().UTC(),
	}
	prep := prepareUsageLogInsert(row)
	require.Len(t, prep.args, 74)
	require.Equal(t, sql.NullInt64{Int64: 42, Valid: true}, prep.args[11])

	row.TeamID = nil
	prepNil := prepareUsageLogInsert(row)
	require.Len(t, prepNil.args, 74)
	require.Equal(t, sql.NullInt64{Valid: false}, prepNil.args[11])
}

func TestRedisTeamBillingCachesAndInflightWithMiniredis(t *testing.T) {
	t.Parallel()

	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	cacheImpl, ok := NewBillingCache(rdb).(*billingCache)
	require.True(t, ok)
	ctx := context.Background()

	const teamID int64 = 77

	require.NoError(t, cacheImpl.SetTeamBalance(ctx, teamID, 12.5))
	require.True(t, mr.Exists("billing:team_balance:77"))
	got, err := cacheImpl.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 12.5, got, 1e-9)

	// SetTeamBalanceAtMost should lower to 10.0, not raise back to 15.0.
	require.NoError(t, cacheImpl.SetTeamBalanceAtMost(ctx, teamID, 15.0))
	got, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 12.5, got, 1e-9)

	require.NoError(t, cacheImpl.SetTeamBalanceAtMost(ctx, teamID, 10.0))
	got, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 10.0, got, 1e-9)

	require.NoError(t, cacheImpl.DeductTeamBalance(ctx, teamID, 2.25))
	got, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 7.75, got, 1e-9)

	require.NoError(t, cacheImpl.InvalidateTeamBalance(ctx, teamID))
	_, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.ErrorIs(t, err, redis.Nil)
	genAfterInvalidate, err := cacheImpl.GetTeamBalanceGeneration(ctx, teamID)
	require.NoError(t, err)
	require.Greater(t, genAfterInvalidate, int64(0), "team balance generation token must be a non-zero positive token")

	// When Redis fails during InvalidateTeamBalance, the error must be surfaced and the cached balance preserved (never deleted unfenced).
	require.NoError(t, cacheImpl.SetTeamBalance(ctx, teamID, 42.0))
	genBeforeAtMost, err := cacheImpl.GetTeamBalanceGeneration(ctx, teamID)
	require.NoError(t, err)
	// Matching generation allows SetTeamBalanceAtMostAtGeneration to lower cached balance.
	require.NoError(t, cacheImpl.SetTeamBalanceAtMostAtGeneration(ctx, teamID, 30.0, genBeforeAtMost))
	got, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 30.0, got, 1e-9)
	// After invalidation advances generation, stale expectedGen must NOT resurrect older balance into empty key.
	require.NoError(t, cacheImpl.InvalidateTeamBalance(ctx, teamID))
	require.NoError(t, cacheImpl.SetTeamBalanceAtMostAtGeneration(ctx, teamID, 9.0, genBeforeAtMost))
	_, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.ErrorIs(t, err, redis.Nil)

	require.NoError(t, cacheImpl.SetTeamBalance(ctx, teamID, 42.0))
	closedClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	defer func() { _ = closedClient.Close() }()
	brokenCache := repoMustType[*billingCache](t, NewBillingCache(closedClient))
	require.Error(t, brokenCache.InvalidateTeamBalance(ctx, teamID))
	require.Error(t, brokenCache.SetTeamBalance(ctx, teamID, 99.0))
	require.Error(t, brokenCache.SetTeamBalanceAtMost(ctx, teamID, 1.0))
	require.Error(t, brokenCache.DeductTeamBalance(ctx, teamID, 1.0))
	require.True(t, mr.Exists("billing:team_balance:77"))

	// Team inflight reservation keyed by teamID (returns prior inflight sum)
	allowed, priorSum, err := cacheImpl.ReserveTeamInflightBalance(ctx, teamID, "req-1", 4.0, 5.0, 30*time.Second)
	require.NoError(t, err)
	require.True(t, allowed)
	require.InDelta(t, 0.0, priorSum, 1e-9)
	require.True(t, mr.Exists("billing:team_inflight:{77}"))

	allowed2, sum2, err := cacheImpl.ReserveTeamInflightBalance(ctx, teamID, "req-2", 2.0, 5.0, 30*time.Second)
	require.NoError(t, err)
	require.False(t, allowed2)
	require.InDelta(t, 4.0, sum2, 1e-9)

	renewed, err := cacheImpl.RenewTeamInflightBalance(ctx, teamID, "req-1", 45*time.Second)
	require.NoError(t, err)
	require.True(t, renewed)

	require.NoError(t, cacheImpl.ReleaseTeamInflightBalance(ctx, teamID, "req-1"))
	allowedAfterRelease, _, err := cacheImpl.ReserveTeamInflightBalance(ctx, teamID, "req-2", 2.0, 5.0, 30*time.Second)
	require.NoError(t, err)
	require.True(t, allowedAfterRelease)

	// Team live wallet authorization -> finalize
	res, err := cacheImpl.AuthorizeTeamLiveBalance(ctx, teamID, "att-1", 10.0, 3.0)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeApplied, res.Outcome)
	require.InDelta(t, 7.0, res.AvailableBalance, 1e-9)
	require.True(t, mr.Exists("billing:live_team_wallet:{77}"))

	fin, err := cacheImpl.FinalizeTeamLiveBalance(ctx, teamID, "att-1", 1.5)
	require.NoError(t, err)
	require.InDelta(t, 8.5, fin.AvailableBalance, 1e-9)

	// Replay of team finalization must preserve wallet_after even after subsequent balance mutations.
	_, err = cacheImpl.AdjustTeamLiveBalance(ctx, teamID, "adj-after-fin", -50.0)
	require.NoError(t, err)
	replay, err := cacheImpl.FinalizeTeamLiveBalance(ctx, teamID, "att-1", 1.5)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeIdempotent, replay.Outcome)
	require.InDelta(t, 8.5, replay.AvailableBalance, 1e-9)
}

func TestUsageBillingRepositoryApplyTeamDeductsTeamOnly(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewUsageBillingRepository(nil, db)
	teamID := int64(55)
	cmd := &service.UsageBillingCommand{
		RequestID:   "req-team-apply-1",
		APIKeyID:    101,
		UserID:      202,
		TeamID:      &teamID,
		BalanceCost: 1.5,
	}
	personalCmd := &service.UsageBillingCommand{
		RequestID:   "req-team-apply-1",
		APIKeyID:    101,
		UserID:      202,
		BalanceCost: 1.5,
	}
	personalCmd.Normalize()
	cmd.Normalize()
	require.NotEmpty(t, cmd.RequestFingerprint)
	require.NotEqual(t, personalCmd.RequestFingerprint, cmd.RequestFingerprint)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("WITH archived AS")).
		WithArgs(cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint).
		WillReturnRows(sqlmock.NewRows([]string{"inserted_id", "archived_fingerprint", "existing_fingerprint"}).
			AddRow(int64(1), nil, nil))

	mock.ExpectQuery(regexp.QuoteMeta("UPDATE teams")).
		WithArgs(1.5, int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "sufficient", "budget_exhausted"}).
			AddRow(8.5, true, true))

	mock.ExpectQuery(regexp.QuoteMeta("UPDATE team_members")).
		WithArgs(1.5, int64(55), int64(202)).
		WillReturnRows(sqlmock.NewRows([]string{"member_quota_exhausted"}).
			AddRow(true))

	mock.ExpectCommit()

	res, err := repo.Apply(context.Background(), cmd)
	require.NoError(t, err)
	require.True(t, res.Applied)
	require.NotNil(t, res.NewBalance)
	require.InDelta(t, 8.5, *res.NewBalance, 1e-9)
	require.False(t, res.BalanceOverdrafted)
	require.True(t, res.TeamBudgetExhausted)
	require.True(t, res.TeamMemberQuotaExhausted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepositoryUpsertTeamUsageDaily(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewTeamRepository(db).(service.TeamUsageDailyRecorder)
	require.True(t, ok)

	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO team_usage_daily")).
		WithArgs(int64(10), int64(20), "2026-11-30", int64(1), int64(100), int64(50), int64(25), "0.25000000", "0.20000000").
		WillReturnResult(sqlmock.NewResult(1, 1))

	err = repo.UpsertTeamUsageDaily(context.Background(), service.TeamUsageDailyDelta{
		TeamID:       10,
		UserID:       20,
		BucketDate:   "2026-11-30",
		Requests:     1,
		InputTokens:  100,
		OutputTokens: 50,
		CacheTokens:  25,
		TotalCost:    0.25,
		ActualCost:   0.20,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTeamRepositoryGetTeamEffectiveBalance(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &teamRepository{db: db}
	mock.ExpectQuery(`(?s)FROM teams AS t`).
		WithArgs(int64(77)).
		WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(80.0))

	bal, err := repo.GetTeamEffectiveBalance(context.Background(), 77)
	require.NoError(t, err)
	require.InDelta(t, 80.0, bal, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

// M1: Generation token must never repeat across Redis key TTL expiry, and fenced writes
// must fail closed if the generation key expired between read and write.
func TestRedisTeamBalanceGenerationNonRepeatingAcrossTTLExpiry(t *testing.T) {
	t.Parallel()

	mr, err := miniredis.Run()
	require.NoError(t, err)
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	cacheImpl, ok := NewBillingCache(rdb).(*billingCache)
	require.True(t, ok)
	ctx := context.Background()
	const teamID int64 = 88

	gen1, err := cacheImpl.GetTeamBalanceGeneration(ctx, teamID)
	require.NoError(t, err)
	require.Greater(t, gen1, int64(0))

	// Simulate TTL expiry of the generation key.
	mr.Del("billing:team_balance_gen:88")

	// Fenced seed / at-most writes captured before expiry must fail closed while key is absent.
	require.NoError(t, cacheImpl.SetTeamBalanceIfAbsentAtGeneration(ctx, teamID, 12.0, gen1))
	_, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.ErrorIs(t, err, redis.Nil, "seed with pre-expiry generation must fail closed when gen key is missing")

	require.NoError(t, cacheImpl.SetTeamBalanceAtMostAtGeneration(ctx, teamID, 5.0, gen1))
	_, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.ErrorIs(t, err, redis.Nil, "at-most write with pre-expiry generation must fail closed when gen key is missing")

	// Invalidation after expiry rotates to a fresh random token != gen1.
	require.NoError(t, cacheImpl.InvalidateTeamBalance(ctx, teamID))
	gen2, err := cacheImpl.GetTeamBalanceGeneration(ctx, teamID)
	require.NoError(t, err)
	require.Greater(t, gen2, int64(0))
	require.NotEqual(t, gen1, gen2)

	// Stale gen1 is still rejected after fresh token creation; matching gen2 succeeds.
	require.NoError(t, cacheImpl.SetTeamBalanceIfAbsentAtGeneration(ctx, teamID, 12.0, gen1))
	_, err = cacheImpl.GetTeamBalance(ctx, teamID)
	require.ErrorIs(t, err, redis.Nil)

	require.NoError(t, cacheImpl.SetTeamBalanceIfAbsentAtGeneration(ctx, teamID, 34.5, gen2))
	got, err := cacheImpl.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 34.5, got, 1e-9)
}

// M11 + M4: UsageBillingRepository.Apply persists team_usage_daily inside the same
// dedup-guarded transaction and acquires the shared withdraw advisory lock when enqueueing
// deferred merge-settlement rows for a team.
func TestUsageBillingRepositoryApplyTeamPersistsDailyUsageAndTakesWithdrawSharedLock(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.MatchExpectationsInOrder(true)

	repo := &usageBillingRepository{db: db}

	teamID := int64(66)
	cmd := &service.UsageBillingCommand{
		RequestID:            "req-team-daily-preauth-1",
		APIKeyID:             101,
		UserID:               202,
		TeamID:               &teamID,
		InputTokens:          100,
		OutputTokens:         40,
		CacheCreationTokens:  10,
		CacheReadTokens:      5,
		BalanceCost:          1.5,
		BalancePreauthorized: true,
		TeamUsageBucketDate:  "2026-11-30",
		TeamUsageTotalCost:   2.0,
		TeamUsageActualCost:  1.5,
	}
	cmd.Normalize()

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("WITH archived AS")).
		WithArgs(cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint).
		WillReturnRows(sqlmock.NewRows([]string{"inserted_id", "archived_fingerprint", "existing_fingerprint"}).
			AddRow(int64(1), nil, nil))
	// Preauthorized team balance finalization takes shared advisory lock matching WithdrawFromTeamAtomic.
	mock.ExpectExec(regexp.QuoteMeta("SELECT pg_advisory_xact_lock_shared($1::bigint)")).
		WithArgs(teamBalanceWithdrawLockKey(teamID)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)UPDATE billing_balance_settlements`).
		WithArgs(cmd.RequestID, cmd.APIKeyID, cmd.BalanceCost, cmd.RequestFingerprint, service.BalanceSettlementFinalizationPending, service.BalanceSettlementAuthorized).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// Team daily/monthly budget & member quota counters still update in-tx.
	mock.ExpectQuery(regexp.QuoteMeta("UPDATE teams")).
		WithArgs(1.5, teamID).
		WillReturnRows(sqlmock.NewRows([]string{"balance", "sufficient", "budget_exhausted"}).
			AddRow(50.0, true, false))
	mock.ExpectQuery(regexp.QuoteMeta("UPDATE team_members")).
		WithArgs(1.5, teamID, int64(202)).
		WillReturnRows(sqlmock.NewRows([]string{"member_quota_exhausted"}).
			AddRow(false))
	// Exact-once in-tx team_usage_daily upsert.
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO team_usage_daily")).
		WithArgs(teamID, int64(202), "2026-11-30", int64(100), int64(40), int64(15), "2.00000000", "1.50000000").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := repo.Apply(context.Background(), cmd)
	require.NoError(t, err)
	require.True(t, res.Applied)
	require.True(t, res.BalanceFinalizationPending)
	require.True(t, res.TeamUsageDailyRecorded)
	require.NoError(t, mock.ExpectationsWereMet())
}
