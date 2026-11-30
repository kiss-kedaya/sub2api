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

func TestMigrations375To377AndRunnerRegistration(t *testing.T) {
	t.Parallel()

	m375, err := os.ReadFile(filepath.Join("..", "..", "migrations", "375_usage_logs_team_id.sql"))
	require.NoError(t, err)
	s375 := string(m375)
	require.True(t, strings.HasPrefix(strings.TrimSpace(s375), "SET LOCAL lock_timeout = '5s';"))
	require.Contains(t, s375, "ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS team_id BIGINT NULL;")
	require.NotContains(t, strings.ToUpper(s375), "REFERENCES")

	m376, err := os.ReadFile(filepath.Join("..", "..", "migrations", "376_usage_logs_team_created_index_notx.sql"))
	require.NoError(t, err)
	s376 := string(m376)
	require.Contains(t, s376, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_team_created")
	require.Contains(t, s376, "ON usage_logs (team_id, created_at DESC)")
	require.Contains(t, s376, "WHERE team_id IS NOT NULL")

	// Non-transactional runner registration must validate 376_ without error.
	dbMig, mockMig, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = dbMig.Close() }()
	mockMig.ExpectQuery(regexp.QuoteMeta("SELECT EXISTS")).
		WithArgs(usageLogsTeamCreatedIndex).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	require.NoError(t, prepareNonTransactionalMigration(context.Background(), dbMig, "376_usage_logs_team_created_index_notx.sql"))
	require.NoError(t, mockMig.ExpectationsWereMet())

	m377, err := os.ReadFile(filepath.Join("..", "..", "migrations", "377_billing_settlements_team_id.sql"))
	require.NoError(t, err)
	s377 := string(m377)
	require.True(t, strings.HasPrefix(strings.TrimSpace(s377), "SET LOCAL lock_timeout = '5s';"))
	require.Contains(t, s377, "ALTER TABLE billing_balance_settlements ADD COLUMN IF NOT EXISTS team_id BIGINT NULL;")
}

func TestUsageLogInsertAndSelectColumnsIncludeTeamID(t *testing.T) {
	t.Parallel()

	require.Len(t, usageLogInsertArgTypes, 67)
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
	require.Len(t, prep.args, 67)
	require.Equal(t, sql.NullInt64{Int64: 42, Valid: true}, prep.args[11])

	row.TeamID = nil
	prepNil := prepareUsageLogInsert(row)
	require.Len(t, prepNil.args, 67)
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
