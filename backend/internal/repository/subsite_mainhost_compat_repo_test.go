//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestComputeProtectedClawbackLimits_ProtectsPreMigrationBalance(t *testing.T) {
	d := func(v string) decimal.Decimal { return decimal.RequireFromString(v) }

	t.Run("pure pre-migration balance cannot be forfeited by owner", func(t *testing.T) {
		w, ref, forf, maxDed, prot := computeProtectedClawbackLimits(d("200"), d("0"), d("0"), d("200"))
		require.True(t, w.Equal(d("200")))
		require.True(t, ref.Equal(d("0")))
		require.True(t, forf.Equal(d("0")))
		require.True(t, maxDed.Equal(d("0")))
		require.True(t, prot.Equal(d("200")))
	})

	t.Run("ownerNetFunded Tier 1 stays refundable while pre-migration balance stays protected from Tier 2", func(t *testing.T) {
		// bal=250 (200 pre-migration + 50 owner transfer), netFunded=50 -> ref=50, forf=0, maxDed=50
		_, ref, forf, maxDed, prot := computeProtectedClawbackLimits(d("250"), d("0"), d("50"), d("200"))
		require.True(t, ref.Equal(d("50")))
		require.True(t, forf.Equal(d("0")))
		require.True(t, maxDed.Equal(d("50")))
		require.True(t, prot.Equal(d("200")))
	})

	t.Run("post-migration online topup above protected pre-migration balance remains forfeitable", func(t *testing.T) {
		// bal=350 (200 pre-migration + 50 owner + 100 post-migration online), netFunded=50 -> ref=50, forf=100, maxDed=150
		_, ref, forf, maxDed, prot := computeProtectedClawbackLimits(d("350"), d("0"), d("50"), d("200"))
		require.True(t, ref.Equal(d("50")))
		require.True(t, forf.Equal(d("100")))
		require.True(t, maxDed.Equal(d("150")))
		require.True(t, prot.Equal(d("200")))
	})

	t.Run("current balance below pre-migration snapshot caps protected to current balance and keeps Tier 1 bounded by ownerNetFunded", func(t *testing.T) {
		// bal=150, pre=200, netFunded=50 -> protected=150, ref=50, forf=0, maxDed=50
		_, ref, forf, maxDed, prot := computeProtectedClawbackLimits(d("150"), d("0"), d("50"), d("200"))
		require.True(t, prot.Equal(d("150")))
		require.True(t, ref.Equal(d("50")))
		require.True(t, forf.Equal(d("0")))
		require.True(t, maxDed.Equal(d("50")))
	})

	t.Run("unsettled settlements reduce forfeitable ceiling without eroding protected balance", func(t *testing.T) {
		// bal=250, unsettled=30 (withdrawable=220), pre=200, netFunded=0 -> forf=20, maxDed=20
		w, ref, forf, maxDed, prot := computeProtectedClawbackLimits(d("250"), d("30"), d("0"), d("200"))
		require.True(t, w.Equal(d("220")))
		require.True(t, ref.Equal(d("0")))
		require.True(t, forf.Equal(d("20")))
		require.True(t, maxDed.Equal(d("20")))
		require.True(t, prot.Equal(d("200")))
	})
}

func TestSubsiteRepoClawback_PreMigrationBalanceProtection(t *testing.T) {
	ctx := context.Background()

	t.Run("preview reports protected_pre_migration_balance and caps forfeitable/max_balance_clawback", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db).(*subsiteRepository)

		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, status, balance_disabled, subsite_id, balance::text, COALESCE\(subsite_pre_migration_balance, 0\)::text`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "status", "balance_disabled", "subsite_id", "balance", "pre_mig"}).
				AddRow("migrated@example.test", "mig", "user", "active", false, int64(7), "300.00000000", "200.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text`)).
			WithArgs(int64(7), int64(101)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("40.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))

		preview, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 101)
		require.NoError(t, err)
		require.InDelta(t, 200.0, preview.ProtectedPreMigrationBalance, 1e-9)
		require.InDelta(t, 40.0, preview.MaxRefundableClawback, 1e-9)
		require.InDelta(t, 60.0, preview.ForfeitableBalance, 1e-9)
		require.InDelta(t, 100.0, preview.MaxBalanceClawback, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ClawbackUserBalanceAtomic rejects explicit amount encroaching on protected pre-migration balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db).(*subsiteRepository)

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "263.92000000", int64(7), "user", "263.92000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-prot-1").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectRollback()

		_, err = repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(10),
			Reason:         "attempt forfeit protected",
			IdempotencyKey: "k-prot-1",
		})
		require.Error(t, err)
		require.Equal(t, "CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE", infraerrors.Reason(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("DisableSubsiteUserAndReclaimAtomic all_available preserves protected pre-migration balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db).(*subsiteRepository)

		// bal=260, pre_migration=200, ownerNetFunded=20 -> maxRefundable=20, maxForfeitable=40, deduct=60, afterBal=200!
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, status, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", "active", nil, "user", "0.00000000").
				AddRow(int64(101), "260.00000000", "active", int64(7), "user", "200.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_disable_reclaims`)).
			WithArgs(int64(7), "k-dis-prot").WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`UPDATE users\s+SET status = \$1, updated_at = NOW\(\)`).
			WithArgs(service.StatusDisabled, int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("20.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1, updated_at = NOW\(\)`).
			WithArgs("60.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1, updated_at = NOW\(\)`).
			WithArgs("20.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "dr:b:k-dis-prot", false, "60.00000000", "60.00000000", "0.00000000", "20.00000000", "40.00000000", "ban user").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text FROM subsite_bonus_wallets`)).
			WithArgs(int64(7), int64(101)).WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_disable_reclaims`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-dis-prot", service.SubsiteDisableReclaimModeAllAvailable, "ban user", "60.00000000", "260.00000000", "200.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "20.00000000", "40.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.DisableSubsiteUserAndReclaimAtomic(ctx, service.SubsiteDisableAndReclaimAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			ReclaimMode:    service.SubsiteDisableReclaimModeAllAvailable,
			Reason:         "ban user",
			IdempotencyKey: "k-dis-prot",
		})
		require.NoError(t, err)
		require.InDelta(t, 60.0, res.BalanceDeducted, 1e-9)
		require.InDelta(t, 200.0, res.AfterBalance, 1e-9)
		require.InDelta(t, 20.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 40.0, res.ForfeitedAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteBoundAtUsageCutoff_QueriesAndHourlyRollup(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	boundAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	// 1. Hourly subsite rollup builder applies exact same subsite_bound_at cutoff.
	require.Contains(t, usageSubsiteHourlyUpsertSQL, "INNER JOIN users u ON u.id = ul.user_id AND u.subsite_id IS NOT NULL AND u.subsite_id > 0 AND (u.subsite_bound_at IS NULL OR ul.created_at >= u.subsite_bound_at)")

	// 2. When any subsite member has subsite_bound_at != NULL, raw list/stats/trend/model/group/owner-cost
	//    keep user_id = ANY($N) for index selectivity AND enforce the EXISTS subsite_bound_at cutoff.
	t.Run("ListWithFilters enforces subsite_bound_at when any member has boundAt", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).
			AddRow(int64(10), boundAt).AddRow(int64(11), nil))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id"}))

		_, _, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, usagestats.UsageLogFilters{
			UserSubsiteID: 7,
			StartTime:     &start,
			EndTime:       &end,
		})
		require.NoError(t, err)
		var sawCutoff bool
		for _, q := range captured.queries {
			if strings.Contains(q, "FROM usage_logs") {
				require.Contains(t, q, "user_id = ANY($1)")
				require.Contains(t, q, "EXISTS (SELECT 1 FROM users u WHERE u.id = usage_logs.user_id AND u.subsite_id = $2 AND (u.subsite_bound_at IS NULL OR usage_logs.created_at >= u.subsite_bound_at))")
				sawCutoff = true
			}
		}
		require.True(t, sawCutoff)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("SumSubsiteOwnerUsageCost raw enforces subsite_bound_at when any member has boundAt", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).
			AddRow(int64(10), boundAt))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(1.25))

		total, err := repo.SumSubsiteOwnerUsageCost(ctx, 7, usagestats.UsageLogFilters{
			UserSubsiteID: 7,
			StartTime:     &start,
			EndTime:       &end,
		})
		require.NoError(t, err)
		require.InDelta(t, 1.25, total, 1e-9)
		require.Contains(t, captured.last(), "user_id = ANY($1)")
		require.Contains(t, captured.last(), "AND (u.subsite_bound_at IS NULL OR usage_logs.created_at >= u.subsite_bound_at))")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetUserBreakdownStats raw enforces u.subsite_bound_at cutoff on joined users", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		subID := int64(7)

		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "email", "requests", "input_tokens", "output_tokens", "cache_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}))

		_, err := repo.GetUserBreakdownStats(ctx, start, end, usagestats.UserBreakdownDimension{
			UserSubsiteID: &subID,
		}, 10)
		require.NoError(t, err)
		require.Contains(t, captured.last(), "AND u.subsite_id = $3 AND (u.subsite_bound_at IS NULL OR ul.created_at >= u.subsite_bound_at)")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
