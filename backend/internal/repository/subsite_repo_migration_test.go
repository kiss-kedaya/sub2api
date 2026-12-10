//go:build unit

package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func mockPreviewOrExecEvaluationQueries(
	mock sqlmock.Sqlmock,
	subsiteID, ownerID int64,
	lockUsers bool,
) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// 1. Candidate IDs
	candQ := mock.ExpectQuery(`FROM user_affiliates ua`)
	if lockUsers {
		candQ.WithArgs(ownerID, sqlmock.AnyArg(), sqlmock.AnyArg(), subsiteMigrationExecuteCandidateScanLimit)
	} else {
		candQ.WithArgs(ownerID, sqlmock.AnyArg(), sqlmock.AnyArg())
	}
	candQ.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(101).AddRow(102).AddRow(103))

	// 2. Load users (with or without FOR UPDATE)
	userQueryPattern := `FROM users u\s+WHERE u\.id = ANY\(\$1\)\s+AND u\.deleted_at IS NULL\s+ORDER BY u\.id ASC`
	if lockUsers {
		userQueryPattern += `\s+FOR UPDATE`
	}
	mock.ExpectQuery(userQueryPattern).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "username", "role", "status", "subsite_id",
			"balance", "frozen_balance", "total_recharged", "totp_enabled", "created_at",
		}).
			// 101: eligible, custom rate 1.2 on group 10, passkey-only, uninvoiced main order
			AddRow(101, "alice@example.com", "alice", "user", "active", nil, "50.25000000", "0", "100.00000000", false, now).
			// 102: hard excluded by frozen_balance > 0
			AddRow(102, "bob@example.com", "bob", "user", "active", nil, "20.00000000", "5.00000000", "20.00000000", true, now).
			// 103: soft skipped by negative balance (when include_negative_balance=false)
			AddRow(103, "carol@example.com", "carol", "user", "active", nil, "-3.50000000", "0", "10.00000000", true, now))

	// 3. owns_subsite
	mock.ExpectQuery(`FROM subsites\s+WHERE owner_user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"owner_user_id"}))

	// 4. in_main_team
	mock.ExpectQuery(`FROM teams\s+WHERE owner_user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"uid"}))

	// 5. has_active_subscription
	mock.ExpectQuery(`FROM user_subscriptions`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}))

	// 6. has_inflight_order
	mock.ExpectQuery(`FROM payment_orders\s+WHERE user_id = ANY\(\$1\)\s+AND status IN \('PENDING', 'PAID', 'RECHARGING'\)`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}))

	// 7. has_pending_refund_or_invoice
	mock.ExpectQuery(`status IN \('REFUND_REQUESTED', 'REFUNDING', 'REFUND_PENDING'\)`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"uid"}))

	// 8. has_downstream_invitees
	mock.ExpectQuery(`FROM user_affiliates ua\s+JOIN users u2`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}))

	// 9. passkey_credentials
	mock.ExpectQuery(`FROM passkey_credentials`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(101))

	// 10. user_group_rate_multipliers (alice has custom rate 1.2 on group 10)
	mock.ExpectQuery(`FROM user_group_rate_multipliers\s+WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id", "rate_multiplier"}).
			AddRow(101, 10, 1.2))

	// 11. uninvoiced main orders
	mock.ExpectQuery(`FROM payment_orders po\s+LEFT JOIN invoice_request_orders iro`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "sum"}).
			AddRow(101, "88.50"))

	// 12. owner allowed groups
	mock.ExpectQuery(`FROM user_allowed_groups WHERE user_id = \$1`).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"group_id"}))

	// 13. owner personal rates
	mock.ExpectQuery(`FROM user_group_rate_multipliers\s+WHERE user_id = \$1`).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "rate_multiplier"}))

	// 14. subsite group configs (group 10 enabled at 2.0)
	mock.ExpectQuery(`FROM subsite_group_configs\s+WHERE subsite_id = \$1`).
		WithArgs(subsiteID).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "enabled", "rate_multiplier"}).
			AddRow(10, true, 2.0))

	// 15. candidate active API keys (alice has 1 compatible key on group 10 and 1 incompatible key on group 20)
	mock.ExpectQuery(`FROM api_keys ak\s+LEFT JOIN groups g ON g\.id = ak\.group_id`).
		WithArgs(pq.Array([]int64{101, 102, 103})).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "name", "group_id", "g_name", "platform", "g_status",
			"subsite_distributable", "is_exclusive", "g_subsite_id", "rate_multiplier",
			"subsite_min_rate_multiplier", "group_deleted",
		}).
			AddRow(501, 101, "prod-claude", 10, "Claude Pro", "anthropic", "active", true, false, nil, 1.0, 1.5, false).
			AddRow(502, 101, "private-key", 20, "Internal Only", "openai", "active", false, false, nil, 1.0, nil, false))
}

func TestSubsiteRepo_PreviewSubsiteUserMigration(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &subsiteRepository{db: db}

	// Load target subsite
	mock.ExpectQuery(`FROM subsites s\s+LEFT JOIN users u ON u\.id = s\.owner_user_id\s+WHERE s\.id = \$1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "owner_user_id", "status", "site_name", "max_markup_ratio", "owner_email",
		}).AddRow(7, 900, "active", "Partner Sub", 3.0, "owner@example.com"))

	mockPreviewOrExecEvaluationQueries(mock, 7, 900, false)

	res, err := repo.PreviewSubsiteUserMigration(context.Background(), 7, service.SubsiteUserMigrationFilterInput{
		SourceType:       service.SubsiteUserMigrationSourceInviterDirect,
		CustomRatePolicy: service.SubsiteUserMigrationRatePolicyCarryOver,
		Limit:            500,
	})
	require.NoError(t, err)
	require.Equal(t, int64(7), res.SubsiteID)
	require.Equal(t, 3, res.Summary.TotalMatched)
	require.Equal(t, 1, res.Summary.EligibleCount)
	require.Equal(t, 2, res.Summary.ExcludedCount)
	require.Equal(t, 1, res.Summary.HardExcludedCount)
	require.Equal(t, 1, res.Summary.SoftSkippedCount)
	require.Equal(t, 1, res.ExclusionBuckets[service.SubsiteMigrationSkipHasFrozenBalance])
	require.Equal(t, 1, res.ExclusionBuckets[service.SubsiteMigrationSkipNegativeBalance])
	require.Equal(t, 1, res.Summary.IncompatibleKeyCount)
	require.Equal(t, 1, res.Summary.PasskeyOnlyCount)
	require.Equal(t, 1, res.Summary.CustomMainRateUserCount)
	require.InDelta(t, 88.5, res.Summary.UninvoicedMainOrdersTotal, 1e-6)
	require.InDelta(t, 50.25, res.Summary.TotalPreMigrationBalance, 1e-6)

	// Verify carry_over_clamped_to_floor clamped alice's 1.2 rate up to floor 1.5
	require.Len(t, res.Candidates, 3)
	require.True(t, res.Candidates[0].Eligible)
	require.InDelta(t, 1.5, res.Candidates[0].PlannedSubsiteGroupRates[10], 1e-6)
	require.Len(t, res.IncompatibleKeys, 1)
	require.Equal(t, service.SubsiteMigrationKeyReasonGroupNotDistributable, res.IncompatibleKeys[0].Reason)
	require.Len(t, res.GroupRateComparisons, 2)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ExecuteSubsiteUserMigrationAtomic_CarryOverAndRollupInvalidation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	fixedNow := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	repo := &subsiteRepository{db: db, clock: func() time.Time { return fixedNow }}

	// Fast-path idempotency miss
	mock.ExpectQuery(`FROM subsite_user_migration_batches b.*WHERE b\.subsite_id = \$1 AND b\.idempotency_key = \$2`).
		WithArgs(int64(7), "idem-001").
		WillReturnError(sql.ErrNoRows)

	mock.ExpectBegin()

	// Lock subsite FOR SHARE
	mock.ExpectQuery(`FROM subsites s.*WHERE s\.id = \$1 FOR SHARE OF s`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "owner_user_id", "status", "site_name", "max_markup_ratio", "owner_email",
		}).AddRow(7, 900, "active", "Partner Sub", 3.0, "owner@example.com"))

	// In-tx idempotency miss
	mock.ExpectQuery(`FROM subsite_user_migration_batches b.*WHERE b\.subsite_id = \$1 AND b\.idempotency_key = \$2`).
		WithArgs(int64(7), "idem-001").
		WillReturnError(sql.ErrNoRows)

	// Insert batch header
	mock.ExpectQuery(`INSERT INTO subsite_user_migration_batches`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(55, fixedNow))

	// Evaluate candidates under FOR UPDATE
	mockPreviewOrExecEvaluationQueries(mock, 7, 900, true)

	// Migrate user 101 (with GREATEST(balance, 0))
	mock.ExpectExec(`UPDATE users\s+SET subsite_id = \$1,\s+subsite_bound_at = \$2,\s+subsite_pre_migration_balance = GREATEST\(balance, 0\)`).
		WithArgs(int64(7), fixedNow, int64(101)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Carry over clamped rate (1.5) into subsite_user_group_rates with ON CONFLICT DO NOTHING RETURNING group_id
	mock.ExpectQuery(`INSERT INTO subsite_user_group_rates`).
		WithArgs(int64(7), int64(101), int64(10), 1.5).
		WillReturnRows(sqlmock.NewRows([]string{"group_id"}).AddRow(10))

	// Insert 3 migration items (1 migrated, 2 skipped)
	mock.ExpectQuery(`INSERT INTO subsite_user_migration_items`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(1, fixedNow))
	mock.ExpectQuery(`INSERT INTO subsite_user_migration_items`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(2, fixedNow))
	mock.ExpectQuery(`INSERT INTO subsite_user_migration_items`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(3, fixedNow))

	// Update batch counts
	mock.ExpectExec(`UPDATE subsite_user_migration_batches\s+SET matched_count = \$1`).
		WithArgs(3, 1, 2, int64(55)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Same-tx rollup invalidation (NO subsite_usage_daily.new_users touch!)
	mock.ExpectExec(regexp.QuoteMeta("SAVEPOINT usage_subsite_hourly_invalidate")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO usage_subsite_hourly_invalidations`).
		WithArgs(pq.Array([]int64{7})).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("RELEASE SAVEPOINT usage_subsite_hourly_invalidate")).
		WillReturnResult(sqlmock.NewResult(0, 0))

	mock.ExpectCommit()

	detail, err := repo.ExecuteSubsiteUserMigrationAtomic(context.Background(), 7, 1, service.SubsiteUserMigrationExecuteInput{
		SubsiteUserMigrationFilterInput: service.SubsiteUserMigrationFilterInput{
			SourceType:       service.SubsiteUserMigrationSourceInviterDirect,
			CustomRatePolicy: service.SubsiteUserMigrationRatePolicyCarryOver,
			Limit:            100,
		},
		IdempotencyKey: "idem-001",
		Note:           "Wave 2 batch 1",
	})
	require.NoError(t, err)
	require.False(t, detail.IdempotentReplay)
	require.Equal(t, int64(55), detail.Batch.ID)
	require.Equal(t, 1, detail.Batch.MigratedCount)
	require.Equal(t, 2, detail.Batch.SkippedCount)
	require.Equal(t, []int64{101}, detail.MigratedUserIDs)
	require.InDelta(t, 1.5, detail.Items[0].AppliedSubsiteGroupRates[10], 1e-6)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_ExecuteSubsiteUserMigrationAtomic_IdempotentReplay(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	fixedNow := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	repo := &subsiteRepository{db: db}

	mock.ExpectQuery(`FROM subsite_user_migration_batches b.*WHERE b\.subsite_id = \$1 AND b\.idempotency_key = \$2`).
		WithArgs(int64(7), "idem-replay").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "subsite_id", "owner_user_id", "actor_user_id", "actor_email",
			"source_type", "status", "options_json",
			"matched_count", "migrated_count", "skipped_count", "rolled_back_count",
			"idempotency_key", "note", "created_at", "rolled_back_at", "rolled_back_by",
		}).AddRow(55, 7, 900, 1, "admin@example.com", "inviter_direct", "completed", []byte(`{}`), 1, 1, 0, 0, "idem-replay", "first", fixedNow, nil, nil))

	mock.ExpectQuery(`FROM subsite_user_migration_items i`).
		WithArgs(int64(55), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "batch_id", "subsite_id", "user_id", "email", "username",
			"status", "skip_reason", "pre_balance_snapshot", "pre_total_recharged_snapshot",
			"pre_user_group_rates_json", "applied_subsite_group_rates_json", "incompatible_keys_json",
			"created_at", "migrated_at", "rolled_back_at",
		}).AddRow(1, 55, 7, 101, "alice@example.com", "alice", "migrated", "", "50.00000000", "100.00000000", []byte(`{}`), []byte(`{"10":1.5}`), []byte(`[]`), fixedNow, fixedNow, nil))

	detail, err := repo.ExecuteSubsiteUserMigrationAtomic(context.Background(), 7, 1, service.SubsiteUserMigrationExecuteInput{
		SubsiteUserMigrationFilterInput: service.SubsiteUserMigrationFilterInput{
			SourceType: service.SubsiteUserMigrationSourceInviterDirect,
			Limit:      100,
		},
		IdempotencyKey: "idem-replay",
	})
	require.NoError(t, err)
	require.True(t, detail.IdempotentReplay)
	require.Equal(t, int64(55), detail.Batch.ID)
	require.Len(t, detail.Items, 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_RollbackSubsiteUserMigrationAtomic_BlockedAndSuccess(t *testing.T) {
	t.Run("blocked by bonus balance returns typed error and rolls back tx", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		fixedNow := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
		repo := &subsiteRepository{db: db, clock: func() time.Time { return fixedNow }}

		mock.ExpectBegin()
		mock.ExpectQuery(`FROM subsites s.*WHERE s\.id = \$1 FOR SHARE OF s`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status", "site_name", "max_markup_ratio", "owner_email"}).
				AddRow(7, 900, "suspended", "Partner Sub", 3.0, "owner@example.com"))

		mock.ExpectQuery(`FROM subsite_user_migration_batches b.*FOR UPDATE OF b`).
			WithArgs(int64(55), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "subsite_id", "owner_user_id", "actor_user_id", "actor_email",
				"source_type", "status", "options_json",
				"matched_count", "migrated_count", "skipped_count", "rolled_back_count",
				"idempotency_key", "note", "created_at", "rolled_back_at", "rolled_back_by",
			}).AddRow(55, 7, 900, 1, "admin@example.com", "inviter_direct", "completed", []byte(`{}`), 1, 1, 0, 0, "idem-1", "", fixedNow, nil, nil))

		mock.ExpectQuery(`FROM subsite_user_migration_items i`).
			WithArgs(int64(55), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "batch_id", "subsite_id", "user_id", "email", "username",
				"status", "skip_reason", "pre_balance_snapshot", "pre_total_recharged_snapshot",
				"pre_user_group_rates_json", "applied_subsite_group_rates_json", "incompatible_keys_json",
				"created_at", "migrated_at", "rolled_back_at",
			}).AddRow(1, 55, 7, 101, "alice@example.com", "alice", "migrated", "", "50.00000000", "100.00000000", []byte(`{}`), []byte(`{"10":1.5}`), []byte(`[]`), fixedNow, fixedNow, nil))

		mock.ExpectQuery(`FROM users\s+WHERE id = ANY\(\$1\)\s+AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{101})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "subsite_id"}).AddRow(101, "alice@example.com", int64(7)))

		// Bonus wallet > 0!
		mock.ExpectQuery(`FROM subsite_bonus_wallets`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow("12.00000000"))

		// computeOwnerNetFundedQuery (3 queries)
		mock.ExpectQuery(`FROM subsite_commission_ledger`).WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0"))
		mock.ExpectQuery(`FROM redeem_codes`).WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0"))
		mock.ExpectQuery(`FROM subsite_offline_clawbacks`).WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0"))

		// Inflight order check
		mock.ExpectQuery(`FROM payment_orders`).WithArgs(int64(101), int64(7)).WillReturnError(sql.ErrNoRows)
		// Subsite team check
		mock.ExpectQuery(`FROM teams`).WithArgs(int64(101), int64(7)).WillReturnError(sql.ErrNoRows)

		mock.ExpectRollback()

		_, err = repo.RollbackSubsiteUserMigrationAtomic(context.Background(), 7, 55, 1, service.SubsiteUserMigrationRollbackInput{
			Reason:      "mistaken batch",
			SkipBlocked: false,
		})
		var blockedErr *service.SubsiteUserMigrationRollbackBlockedError
		require.True(t, errors.As(err, &blockedErr))
		require.Len(t, blockedErr.BlockedUsers, 1)
		require.Equal(t, int64(101), blockedErr.BlockedUsers[0].UserID)
		require.Contains(t, blockedErr.BlockedUsers[0].Reasons, service.SubsiteMigrationRollbackBlockedBonusBalance)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("clean rollback restores user fields, deletes only applied rates, invalidates rollups", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		fixedNow := time.Date(2026, 12, 10, 15, 30, 0, 0, time.UTC)
		repo := &subsiteRepository{db: db, clock: func() time.Time { return fixedNow }}

		mock.ExpectBegin()
		mock.ExpectQuery(`FROM subsites s.*WHERE s\.id = \$1 FOR SHARE OF s`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "owner_user_id", "status", "site_name", "max_markup_ratio", "owner_email"}).
				AddRow(7, 900, "active", "Partner Sub", 3.0, "owner@example.com"))

		mock.ExpectQuery(`FROM subsite_user_migration_batches b.*FOR UPDATE OF b`).
			WithArgs(int64(55), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "subsite_id", "owner_user_id", "actor_user_id", "actor_email",
				"source_type", "status", "options_json",
				"matched_count", "migrated_count", "skipped_count", "rolled_back_count",
				"idempotency_key", "note", "created_at", "rolled_back_at", "rolled_back_by",
			}).AddRow(55, 7, 900, 1, "admin@example.com", "inviter_direct", "completed", []byte(`{}`), 1, 1, 0, 0, "idem-1", "", fixedNow, nil, nil))

		mock.ExpectQuery(`FROM subsite_user_migration_items i`).
			WithArgs(int64(55), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "batch_id", "subsite_id", "user_id", "email", "username",
				"status", "skip_reason", "pre_balance_snapshot", "pre_total_recharged_snapshot",
				"pre_user_group_rates_json", "applied_subsite_group_rates_json", "incompatible_keys_json",
				"created_at", "migrated_at", "rolled_back_at",
			}).AddRow(1, 55, 7, 101, "alice@example.com", "alice", "migrated", "", "50.00000000", "100.00000000", []byte(`{}`), []byte(`{"10":1.5}`), []byte(`[]`), fixedNow, fixedNow, nil))

		mock.ExpectQuery(`FROM users\s+WHERE id = ANY\(\$1\)\s+AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{101})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "email", "subsite_id"}).AddRow(101, "alice@example.com", int64(7)))

		mock.ExpectQuery(`FROM subsite_bonus_wallets`).WithArgs(int64(7), int64(101)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM subsite_commission_ledger`).WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0"))
		mock.ExpectQuery(`FROM redeem_codes`).WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0"))
		mock.ExpectQuery(`FROM subsite_offline_clawbacks`).WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0"))
		mock.ExpectQuery(`FROM payment_orders`).WithArgs(int64(101), int64(7)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`FROM teams`).WithArgs(int64(101), int64(7)).WillReturnError(sql.ErrNoRows)

		// Restore user columns atomically
		mock.ExpectExec(`UPDATE users\s+SET subsite_id = NULL,\s+subsite_bound_at = NULL,\s+subsite_pre_migration_balance = 0`).
			WithArgs(int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Delete ONLY group 10 written by migration
		mock.ExpectExec(`DELETE FROM subsite_user_group_rates\s+WHERE subsite_id = \$1\s+AND user_id = \$2\s+AND group_id = ANY\(\$3\)`).
			WithArgs(int64(7), int64(101), pq.Array([]int64{10})).
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Mark item rolled_back
		mock.ExpectExec(`UPDATE subsite_user_migration_items\s+SET status = \$1,\s+rolled_back_at = \$2\s+WHERE id = \$3`).
			WithArgs(service.SubsiteUserMigrationItemStatusRolledBack, fixedNow, int64(1)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Recount batch
		mock.ExpectQuery(`FROM subsite_user_migration_items\s+WHERE batch_id = \$1`).
			WithArgs(int64(55)).
			WillReturnRows(sqlmock.NewRows([]string{"rem", "rb"}).AddRow(0, 1))

		// Update batch status
		mock.ExpectExec(`UPDATE subsite_user_migration_batches\s+SET status = \$1,\s+rolled_back_count = \$2`).
			WithArgs(service.SubsiteUserMigrationBatchStatusRolledBack, 1, fixedNow, int64(1), int64(55)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		// Same-tx rollup invalidation
		mock.ExpectExec(regexp.QuoteMeta("SAVEPOINT usage_subsite_hourly_invalidate")).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`INSERT INTO usage_subsite_hourly_invalidations`).
			WithArgs(pq.Array([]int64{7})).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta("RELEASE SAVEPOINT usage_subsite_hourly_invalidate")).
			WillReturnResult(sqlmock.NewResult(0, 0))

		mock.ExpectCommit()

		res, err := repo.RollbackSubsiteUserMigrationAtomic(context.Background(), 7, 55, 1, service.SubsiteUserMigrationRollbackInput{
			Reason: "revert test batch",
		})
		require.NoError(t, err)
		require.Equal(t, []int64{101}, res.RolledBackUserIDs)
		require.Empty(t, res.BlockedUsers)
		require.Equal(t, service.SubsiteUserMigrationBatchStatusRolledBack, res.Batch.Status)
		require.Equal(t, 1, res.Batch.RolledBackCount)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
