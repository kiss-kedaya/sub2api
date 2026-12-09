package opsreconcile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

// RefundTableNames holds validated PostgreSQL table names for a reprice-refund run.
type RefundTableNames struct {
	Meta        string `json:"meta"`
	Usage       string `json:"usage"`
	Users       string `json:"users"`
	Keys        string `json:"keys"`
	RateHistory string `json:"rate_history"`
}

// NewRefundTableNames validates runID and returns the five audit/backup table names.
func NewRefundTableNames(runID string) (RefundTableNames, error) {
	var t RefundTableNames
	var err error
	if t.Meta, err = buildSafeTableName("ops_refund_", runID, "meta"); err != nil {
		return t, err
	}
	if t.Usage, err = buildSafeTableName("ops_refund_", runID, "usage"); err != nil {
		return t, err
	}
	if t.Users, err = buildSafeTableName("ops_refund_", runID, "users"); err != nil {
		return t, err
	}
	if t.Keys, err = buildSafeTableName("ops_refund_", runID, "keys"); err != nil {
		return t, err
	}
	if t.RateHistory, err = buildSafeTableName("ops_refund_", runID, "rate_history"); err != nil {
		return t, err
	}
	return t, nil
}

// RefundSourceRef formats the idempotent redeem_codes.source_ref key.
func RefundSourceRef(runID string, runNo, userID int64) string {
	return fmt.Sprintf("refund:%s:run%d:user%d", runID, runNo, userID)
}

// RepriceRefundOptions configures the reprice-refund workflow.
type RepriceRefundOptions struct {
	RunID            string
	GroupID          int64
	FromRate         decimal.Decimal
	ToRate           decimal.Decimal
	Since            time.Time
	Until            time.Time
	Mode             ExecutionMode
	CleanRateHistory bool
	Note             string
	LockTimeout      time.Duration
	StatementTimeout time.Duration
}

// Validate checks all input invariants before opening a database transaction.
func (o RepriceRefundOptions) Validate() error {
	if err := o.Mode.Validate(); err != nil {
		return err
	}
	if _, err := NewRefundTableNames(o.RunID); err != nil {
		return err
	}
	if o.Mode == ModeRollback {
		if o.GroupID < 0 {
			return errors.New("group_id must not be negative")
		}
		return nil
	}
	if o.GroupID <= 0 {
		return errors.New("group_id must be positive")
	}
	if !o.FromRate.IsPositive() {
		return errors.New("from_rate must be positive")
	}
	if o.ToRate.IsNegative() {
		return errors.New("to_rate must not be negative")
	}
	if !o.ToRate.LessThan(o.FromRate) {
		return fmt.Errorf("to_rate (%s) must be strictly less than from_rate (%s)", o.ToRate.String(), o.FromRate.String())
	}
	if o.Since.IsZero() || o.Until.IsZero() {
		return errors.New("since and until timestamps are required")
	}
	if o.Until.Before(o.Since) {
		return fmt.Errorf("until (%s) must not be before since (%s)", o.Until.UTC().Format(time.RFC3339), o.Since.UTC().Format(time.RFC3339))
	}
	return nil
}

func (o RepriceRefundOptions) resolvedNote() string {
	if trimmed := strings.TrimSpace(o.Note); trimmed != "" {
		return trimmed
	}
	return fmt.Sprintf("Billing rate adjustment refund (group=%d, rate %s -> %s, run=%s)",
		o.GroupID, o.FromRate.StringFixed(RatePrecision), o.ToRate.StringFixed(RatePrecision), o.RunID)
}

// RepriceExcludedCounts records non-eligible rows observed in the target window.
type RepriceExcludedCounts struct {
	TotalMatchedRows             int64 `json:"total_matched_rows"`
	EligibleRows                 int64 `json:"eligible_rows"`
	ExcludedSubscriptionRows     int64 `json:"excluded_subscription_rows"`
	ExcludedTeamRows             int64 `json:"excluded_team_rows"`
	ExcludedSubsiteCommissionHit int64 `json:"excluded_subsite_commission_hits"`
	ExcludedNonPositiveRefund    int64 `json:"excluded_non_positive_refund_rows"`
}

// RepriceReconciliation holds the four mandatory post-mutation invariant checks.
type RepriceReconciliation struct {
	MaxBalanceDrift       decimal.Decimal `json:"max_balance_drift"`
	UsersMissingRedeem    int64           `json:"users_missing_redeem"`
	RemainingFromRateRows int64           `json:"remaining_from_rate_rows"`
	QuotaDrift            decimal.Decimal `json:"quota_drift"`
}

// Passed reports whether all four reconciliation invariants equal zero.
func (r RepriceReconciliation) Passed() bool {
	return r.MaxBalanceDrift.IsZero() &&
		r.UsersMissingRedeem == 0 &&
		r.RemainingFromRateRows == 0 &&
		r.QuotaDrift.IsZero()
}

// FailureDetail describes every failing invariant for actionable operator output.
func (r RepriceReconciliation) FailureDetail() string {
	var parts []string
	if !r.MaxBalanceDrift.IsZero() {
		parts = append(parts, fmt.Sprintf("max_balance_drift=%s", r.MaxBalanceDrift.String()))
	}
	if r.UsersMissingRedeem != 0 {
		parts = append(parts, fmt.Sprintf("users_missing_redeem=%d", r.UsersMissingRedeem))
	}
	if r.RemainingFromRateRows != 0 {
		parts = append(parts, fmt.Sprintf("remaining_from_rate_rows=%d", r.RemainingFromRateRows))
	}
	if !r.QuotaDrift.IsZero() {
		parts = append(parts, fmt.Sprintf("quota_drift=%s", r.QuotaDrift.String()))
	}
	return strings.Join(parts, ", ")
}

// RateHistoryRow mirrors one row of group_rate_history.
type RateHistoryRow struct {
	ID        int64
	GroupID   int64
	OldRate   decimal.Decimal
	NewRate   decimal.Decimal
	ChangedAt time.Time
}

// RateHistoryBackupAction records how a rate_history row was modified.
type RateHistoryBackupAction string

const (
	RateHistoryActionDeleted RateHistoryBackupAction = "deleted"
	RateHistoryActionUpdated RateHistoryBackupAction = "updated"
)

// RateHistoryUpdate describes an in-place old_rate rewrite on a surviving hop row.
type RateHistoryUpdate struct {
	ID         int64
	NewOldRate decimal.Decimal
}

// RateHistoryBackupEntry preserves the exact pre-cleanup row for rollback.
type RateHistoryBackupEntry struct {
	Row    RateHistoryRow
	Action RateHistoryBackupAction
}

// RateHistoryCollapsePlan captures the deterministic cleanup plan for erroneous hops.
type RateHistoryCollapsePlan struct {
	MatchedHops  int                      `json:"matched_hops"`
	Collapsed    int                      `json:"collapsed"`
	DeletedPairs int                      `json:"deleted_pairs"`
	DeleteIDs    []int64                  `json:"delete_ids,omitempty"`
	Updates      []RateHistoryUpdate      `json:"-"`
	Backups      []RateHistoryBackupEntry `json:"-"`
}

// PlanRateHistoryCollapse inspects chronological group_rate_history rows and
// identifies adjacent erroneous hops `prev -> fromRate -> toRate`:
//   - When prev != toRate: deletes the first hop (`prev -> fromRate`) and rewrites
//     the second hop to `prev -> toRate`.
//   - When prev == toRate: deletes both hops so no redundant no-op row remains.
//
// When since and until are non-zero, only hops whose active interval
// [hop1.ChangedAt, hop2.ChangedAt] overlaps [since, until] are modified.
func PlanRateHistoryCollapse(
	rows []RateHistoryRow,
	fromRate, toRate decimal.Decimal,
	since, until time.Time,
) RateHistoryCollapsePlan {
	var plan RateHistoryCollapsePlan
	if len(rows) < 2 {
		return plan
	}
	sorted := make([]RateHistoryRow, len(rows))
	copy(sorted, rows)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].GroupID != sorted[j].GroupID {
			return sorted[i].GroupID < sorted[j].GroupID
		}
		if !sorted[i].ChangedAt.Equal(sorted[j].ChangedAt) {
			return sorted[i].ChangedAt.Before(sorted[j].ChangedAt)
		}
		return sorted[i].ID < sorted[j].ID
	})

	checkWindow := !since.IsZero() && !until.IsZero()
	for i := 0; i+1 < len(sorted); {
		a := sorted[i]
		b := sorted[i+1]
		if a.GroupID != b.GroupID ||
			!a.NewRate.Equal(fromRate) ||
			!b.OldRate.Equal(fromRate) ||
			!b.NewRate.Equal(toRate) {
			i++
			continue
		}
		if checkWindow && (a.ChangedAt.After(until) || b.ChangedAt.Before(since)) {
			i++
			continue
		}

		plan.MatchedHops++
		if a.OldRate.Equal(toRate) {
			plan.DeletedPairs++
			plan.DeleteIDs = append(plan.DeleteIDs, a.ID, b.ID)
			plan.Backups = append(plan.Backups,
				RateHistoryBackupEntry{Row: a, Action: RateHistoryActionDeleted},
				RateHistoryBackupEntry{Row: b, Action: RateHistoryActionDeleted},
			)
		} else {
			plan.Collapsed++
			plan.DeleteIDs = append(plan.DeleteIDs, a.ID)
			plan.Updates = append(plan.Updates, RateHistoryUpdate{
				ID:         b.ID,
				NewOldRate: a.OldRate,
			})
			plan.Backups = append(plan.Backups,
				RateHistoryBackupEntry{Row: a, Action: RateHistoryActionDeleted},
				RateHistoryBackupEntry{Row: b, Action: RateHistoryActionUpdated},
			)
		}
		i += 2
	}
	return plan
}

// RepriceRefundReport is the structured execution summary returned to operators.
type RepriceRefundReport struct {
	Mode                ExecutionMode           `json:"mode"`
	RunID               string                  `json:"run_id"`
	RunNo               int64                   `json:"run_no,omitempty"`
	RolledBackRunNos    []int64                 `json:"rolled_back_run_nos,omitempty"`
	GroupID             int64                   `json:"group_id"`
	FromRate            string                  `json:"from_rate,omitempty"`
	ToRate              string                  `json:"to_rate,omitempty"`
	Tables              RefundTableNames        `json:"tables"`
	Committed           bool                    `json:"committed"`
	NoOp                bool                    `json:"no_op,omitempty"`
	Preflight           RepriceExcludedCounts   `json:"preflight,omitempty"`
	UsageRowsUpdated    int64                   `json:"usage_rows_updated"`
	UsersRefunded       int64                   `json:"users_refunded"`
	TotalRefundUSD      decimal.Decimal         `json:"total_refund_usd"`
	RedeemCodesIssued   int64                   `json:"redeem_codes_issued"`
	RedeemCodesDeleted  int64                   `json:"redeem_codes_deleted,omitempty"`
	APIKeysUpdated      int64                   `json:"api_keys_updated"`
	RateHistory         RateHistoryCollapsePlan `json:"rate_history,omitempty"`
	RateHistoryRestored int64                   `json:"rate_history_restored,omitempty"`
	Reconciliation      *RepriceReconciliation  `json:"reconciliation,omitempty"`
	Redis               RedisSyncSummary        `json:"redis"`
}

// RunRepriceRefund executes the historical billing repricing & refund workflow
// in dry-run (ROLLBACK), apply (COMMIT on full reconciliation), or rollback mode.
func RunRepriceRefund(
	ctx context.Context,
	db *sql.DB,
	redisSync *RedisCacheSyncer,
	opts RepriceRefundOptions,
) (*RepriceRefundReport, error) {
	if db == nil {
		return nil, errors.New("database handle is nil")
	}
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	tables, err := NewRefundTableNames(opts.RunID)
	if err != nil {
		return nil, err
	}
	if opts.Mode == ModeRollback {
		return runRepriceRefundRollback(ctx, db, redisSync, opts, tables)
	}
	return runRepriceRefundApply(ctx, db, redisSync, opts, tables)
}

func runRepriceRefundApply(
	ctx context.Context,
	db *sql.DB,
	redisSync *RedisCacheSyncer,
	opts RepriceRefundOptions,
	tables RefundTableNames,
) (*RepriceRefundReport, error) {
	report := &RepriceRefundReport{
		Mode:     opts.Mode,
		RunID:    opts.RunID,
		GroupID:  opts.GroupID,
		FromRate: opts.FromRate.StringFixed(RatePrecision),
		ToRate:   opts.ToRate.StringFixed(RatePrecision),
		Tables:   tables,
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := applyTxTimeouts(ctx, tx, opts.LockTimeout, opts.StatementTimeout); err != nil {
		return nil, err
	}

	// 1. Preflight classification of all rows in [since, until] matching group_id & from_rate.
	preflightSQL := `
		SELECT
			COUNT(*)::bigint AS total_matched,
			COUNT(*) FILTER (
				WHERE ul.billing_type = 0
				  AND ul.subscription_id IS NULL
				  AND ul.team_id IS NULL
				  AND ul.actual_cost > ROUND((ul.total_cost * $5::numeric)::numeric, 10)
				  AND NOT EXISTS (
				      SELECT 1 FROM subsite_commission_ledger scl
				      WHERE scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
				        AND scl.source_ref_id = ul.request_id
				  )
			)::bigint AS eligible_rows,
			COUNT(*) FILTER (
				WHERE ul.billing_type <> 0 OR ul.subscription_id IS NOT NULL
			)::bigint AS excluded_subscription,
			COUNT(*) FILTER (
				WHERE ul.team_id IS NOT NULL
			)::bigint AS excluded_team,
			COUNT(*) FILTER (
				WHERE EXISTS (
				    SELECT 1 FROM subsite_commission_ledger scl
				    WHERE scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
				      AND scl.source_ref_id = ul.request_id
				)
			)::bigint AS excluded_subsite_commission,
			COUNT(*) FILTER (
				WHERE ul.billing_type = 0
				  AND ul.subscription_id IS NULL
				  AND ul.team_id IS NULL
				  AND ul.actual_cost <= ROUND((ul.total_cost * $5::numeric)::numeric, 10)
			)::bigint AS excluded_non_positive
		FROM usage_logs ul
		WHERE ul.group_id = $1
		  AND ul.rate_multiplier = $2::numeric
		  AND ul.created_at >= $3
		  AND ul.created_at <= $4`

	if err := tx.QueryRowContext(
		ctx,
		preflightSQL,
		opts.GroupID,
		opts.FromRate.StringFixed(RatePrecision),
		opts.Since.UTC(),
		opts.Until.UTC(),
		opts.ToRate.StringFixed(RatePrecision),
	).Scan(
		&report.Preflight.TotalMatchedRows,
		&report.Preflight.EligibleRows,
		&report.Preflight.ExcludedSubscriptionRows,
		&report.Preflight.ExcludedTeamRows,
		&report.Preflight.ExcludedSubsiteCommissionHit,
		&report.Preflight.ExcludedNonPositiveRefund,
	); err != nil {
		return nil, fmt.Errorf("preflight usage_logs scan: %w", err)
	}

	// Optional rate-history planning before deciding whether the run is a no-op.
	var ratePlan RateHistoryCollapsePlan
	if opts.CleanRateHistory {
		histRows, err := lockAndLoadGroupRateHistory(ctx, tx, opts.GroupID)
		if err != nil {
			return nil, err
		}
		ratePlan = PlanRateHistoryCollapse(histRows, opts.FromRate, opts.ToRate, opts.Since.UTC(), opts.Until.UTC())
		report.RateHistory = ratePlan
	}

	if report.Preflight.EligibleRows == 0 && ratePlan.MatchedHops == 0 {
		report.NoOp = true
		report.Reconciliation = &RepriceReconciliation{}
		if err := tx.Rollback(); err != nil {
			return nil, fmt.Errorf("rollback no-op transaction: %w", err)
		}
		return report, nil
	}

	// 2. Create idempotent backup/audit tables.
	if err := createRefundBackupTables(ctx, tx, tables); err != nil {
		return nil, err
	}

	// 3. Record run metadata and obtain sequential run_no.
	var runNo int64
	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			INSERT INTO %s (
				run_id, group_id, from_rate, to_rate, since_at, until_at, clean_rate_history, status
			) VALUES ($1, $2, $3::numeric, $4::numeric, $5, $6, $7, 'applied')
			RETURNING run_no`, tables.Meta),
		opts.RunID,
		opts.GroupID,
		opts.FromRate.StringFixed(RatePrecision),
		opts.ToRate.StringFixed(RatePrecision),
		opts.Since.UTC(),
		opts.Until.UTC(),
		opts.CleanRateHistory,
	).Scan(&runNo); err != nil {
		return nil, fmt.Errorf("insert refund run metadata: %w", err)
	}
	report.RunNo = runNo

	var userDeltas []UserBalanceDelta
	var keyDeltas []KeyQuotaDelta

	if report.Preflight.EligibleRows > 0 {
		// 4. Snapshot eligible usage_logs rows (never touching total_cost, account_rate_multiplier, or account_stats_cost).
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				INSERT INTO %s (
					run_no, usage_log_id, user_id, api_key_id, group_id,
					total_cost, old_rate_multiplier, new_rate_multiplier,
					old_actual_cost, new_actual_cost, row_refund
				)
				SELECT
					$1,
					ul.id,
					ul.user_id,
					ul.api_key_id,
					ul.group_id,
					ul.total_cost,
					ul.rate_multiplier,
					$6::numeric,
					ul.actual_cost,
					ROUND((ul.total_cost * $6::numeric)::numeric, 10),
					ul.actual_cost - ROUND((ul.total_cost * $6::numeric)::numeric, 10)
				FROM usage_logs ul
				WHERE ul.group_id = $2
				  AND ul.rate_multiplier = $3::numeric
				  AND ul.created_at >= $4
				  AND ul.created_at <= $5
				  AND ul.billing_type = 0
				  AND ul.subscription_id IS NULL
				  AND ul.team_id IS NULL
				  AND ul.actual_cost > ROUND((ul.total_cost * $6::numeric)::numeric, 10)
				  AND NOT EXISTS (
				      SELECT 1 FROM subsite_commission_ledger scl
				      WHERE scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
				        AND scl.source_ref_id = ul.request_id
				  )
				ORDER BY ul.id
				ON CONFLICT (run_no, usage_log_id) DO NOTHING`, tables.Usage),
			runNo,
			opts.GroupID,
			opts.FromRate.StringFixed(RatePrecision),
			opts.Since.UTC(),
			opts.Until.UTC(),
			opts.ToRate.StringFixed(RatePrecision),
		); err != nil {
			return nil, fmt.Errorf("backup eligible usage_logs: %w", err)
		}

		// 5. Reprice usage_logs in-place (only rate_multiplier and actual_cost).
		res, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				UPDATE usage_logs ul
				SET rate_multiplier = b.new_rate_multiplier,
				    actual_cost = b.new_actual_cost
				FROM %s b
				WHERE b.run_no = $1
				  AND ul.id = b.usage_log_id
				  AND ul.rate_multiplier = b.old_rate_multiplier`, tables.Usage),
			runNo,
		)
		if err != nil {
			return nil, fmt.Errorf("update usage_logs repriced cost: %w", err)
		}
		report.UsageRowsUpdated, _ = res.RowsAffected()

		// 6. Lock affected users in deterministic ORDER BY u.id FOR UPDATE.
		if err := lockRowsByOrderedQuery(
			ctx,
			tx,
			fmt.Sprintf(`
				SELECT u.id
				FROM users u
				WHERE u.id IN (SELECT DISTINCT user_id FROM %s WHERE run_no = $1)
				ORDER BY u.id
				FOR UPDATE`, tables.Usage),
			runNo,
		); err != nil {
			return nil, fmt.Errorf("lock affected users: %w", err)
		}

		// 7. Snapshot per-user pre-run balances & refund totals into ops_refund_<run_id>_users.
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				WITH user_agg AS (
					SELECT user_id,
					       COUNT(*)::bigint AS usage_rows,
					       ROUND(SUM(row_refund)::numeric, 8) AS refund_amount
					FROM %s
					WHERE run_no = $1
					GROUP BY user_id
				)
				INSERT INTO %s (
					run_no, user_id, usage_rows, old_balance, refund_amount, new_balance, source_ref
				)
				SELECT
					$1,
					u.id,
					a.usage_rows,
					u.balance,
					a.refund_amount,
					ROUND((u.balance + a.refund_amount)::numeric, 8),
					'refund:' || $2 || ':run' || $1::text || ':user' || u.id::text
				FROM users u
				JOIN user_agg a ON a.user_id = u.id
				WHERE a.refund_amount > 0
				ORDER BY u.id
				ON CONFLICT (run_no, user_id) DO NOTHING`, tables.Usage, tables.Users),
			runNo,
			opts.RunID,
		); err != nil {
			return nil, fmt.Errorf("backup affected users: %w", err)
		}

		// 8. Credit users.balance guarded by NOT EXISTS on redeem_codes.source_ref to prevent double-refund.
		res, err = tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				UPDATE users u
				SET balance = ROUND((u.balance + b.refund_amount)::numeric, 8),
				    updated_at = NOW()
				FROM %s b
				WHERE b.run_no = $1
				  AND u.id = b.user_id
				  AND b.refund_amount > 0
				  AND NOT EXISTS (
				      SELECT 1 FROM redeem_codes rc
				      WHERE rc.source_ref = b.source_ref
				  )`, tables.Users),
			runNo,
		)
		if err != nil {
			return nil, fmt.Errorf("credit user balances: %w", err)
		}
		report.UsersRefunded, _ = res.RowsAffected()

		// 9. Insert user-visible redeem_codes (admin_balance / used) + redeem_code_hashes, guarded by NOT EXISTS.
		res, err = tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				WITH inserted AS (
					INSERT INTO redeem_codes (
						code, code_hash, code_prefix, type, value, status,
						used_by, used_at, notes, source_ref
					)
					SELECT
						NULL,
						encode(sha256(convert_to(b.source_ref, 'UTF8')), 'hex'),
						'RF' || upper(left(encode(sha256(convert_to(b.source_ref, 'UTF8')), 'hex'), 6)),
						'admin_balance',
						b.refund_amount,
						'used',
						b.user_id,
						NOW(),
						$2,
						b.source_ref
					FROM %s b
					WHERE b.run_no = $1
					  AND b.refund_amount > 0
					  AND NOT EXISTS (
					      SELECT 1 FROM redeem_codes rc
					      WHERE rc.source_ref = b.source_ref
					  )
					RETURNING id, code_hash, code_prefix
				)
				INSERT INTO redeem_code_hashes (redeem_code_id, code_hash, code_prefix)
				SELECT id, code_hash, code_prefix
				FROM inserted
				ON CONFLICT (redeem_code_id) DO NOTHING`, tables.Users),
			runNo,
			opts.resolvedNote(),
		)
		if err != nil {
			return nil, fmt.Errorf("insert refund redeem_codes: %w", err)
		}
		report.RedeemCodesIssued, _ = res.RowsAffected()

		// 10. Lock affected quota>0 API keys in deterministic ORDER BY k.id FOR UPDATE.
		if err := lockRowsByOrderedQuery(
			ctx,
			tx,
			fmt.Sprintf(`
				SELECT k.id
				FROM api_keys k
				WHERE k.quota > 0
				  AND k.id IN (SELECT DISTINCT api_key_id FROM %s WHERE run_no = $1)
				ORDER BY k.id
				FOR UPDATE`, tables.Usage),
			runNo,
		); err != nil {
			return nil, fmt.Errorf("lock affected quota api_keys: %w", err)
		}

		// 11. Snapshot affected quota>0 API keys into ops_refund_<run_id>_keys.
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				WITH key_agg AS (
					SELECT api_key_id,
					       ROUND(SUM(row_refund)::numeric, 8) AS refund_amount
					FROM %s
					WHERE run_no = $1
					GROUP BY api_key_id
				)
				INSERT INTO %s (
					run_no, api_key_id, key_hash, old_quota_used, refund_amount, new_quota_used, applied_quota_delta
				)
				SELECT
					$1,
					k.id,
					COALESCE(NULLIF(k.key_hash, ''), ''),
					k.quota_used,
					a.refund_amount,
					GREATEST(ROUND((k.quota_used - a.refund_amount)::numeric, 8), 0),
					ROUND((k.quota_used - GREATEST(ROUND((k.quota_used - a.refund_amount)::numeric, 8), 0))::numeric, 8)
				FROM api_keys k
				JOIN key_agg a ON a.api_key_id = k.id
				WHERE k.quota > 0
				  AND a.refund_amount > 0
				ORDER BY k.id
				ON CONFLICT (run_no, api_key_id) DO NOTHING`, tables.Usage, tables.Keys),
			runNo,
		); err != nil {
			return nil, fmt.Errorf("backup affected api_keys: %w", err)
		}

		// 12. Decrement api_keys.quota_used = GREATEST(quota_used - refund, 0).
		res, err = tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				UPDATE api_keys k
				SET quota_used = GREATEST(ROUND((k.quota_used - b.refund_amount)::numeric, 8), 0),
				    updated_at = NOW()
				FROM %s b
				WHERE b.run_no = $1
				  AND k.id = b.api_key_id
				  AND k.quota > 0`, tables.Keys),
			runNo,
		)
		if err != nil {
			return nil, fmt.Errorf("decrement api_keys quota_used: %w", err)
		}
		report.APIKeysUpdated, _ = res.RowsAffected()

		// Load exact per-user & per-key deltas for summary and post-commit Redis sync.
		userDeltas, err = loadUserBalanceDeltas(ctx, tx, tables.Users, []int64{runNo})
		if err != nil {
			return nil, err
		}
		for _, ud := range userDeltas {
			report.TotalRefundUSD = report.TotalRefundUSD.Add(ud.Delta)
		}
		report.TotalRefundUSD = RoundBalanceAmount(report.TotalRefundUSD)

		keyDeltas, err = loadKeyQuotaDeltas(ctx, tx, tables.Keys, []int64{runNo})
		if err != nil {
			return nil, err
		}
	}

	// 13. Apply rate-history cleanup if enabled and erroneous hops were found.
	if opts.CleanRateHistory && ratePlan.MatchedHops > 0 {
		if err := applyRateHistoryCollapse(ctx, tx, tables.RateHistory, runNo, ratePlan); err != nil {
			return nil, err
		}
	}

	// 14. Execute mandatory reconciliation assertions before deciding COMMIT vs ROLLBACK.
	reconcile, err := verifyRepriceReconciliation(ctx, tx, tables, runNo, opts)
	if err != nil {
		return nil, err
	}
	report.Reconciliation = &reconcile
	if !reconcile.Passed() {
		return report, fmt.Errorf("%w: %s", ErrReconciliationFailed, reconcile.FailureDetail())
	}

	if opts.Mode == ModeDryRun {
		if err := tx.Rollback(); err != nil {
			return nil, fmt.Errorf("rollback dry-run transaction: %w", err)
		}
		report.Committed = false
		return report, nil
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit reprice-refund transaction: %w", err)
	}
	report.Committed = true

	// 15. Optional post-commit Redis cache refresh.
	if redisSync != nil {
		redisSummary, err := redisSync.SyncRefundApply(ctx, userDeltas, keyDeltas)
		report.Redis = redisSummary
		if err != nil {
			return report, fmt.Errorf("committed PG refund but Redis sync failed: %w", err)
		}
	}
	return report, nil
}

func runRepriceRefundRollback(
	ctx context.Context,
	db *sql.DB,
	redisSync *RedisCacheSyncer,
	opts RepriceRefundOptions,
	tables RefundTableNames,
) (*RepriceRefundReport, error) {
	report := &RepriceRefundReport{
		Mode:    ModeRollback,
		RunID:   opts.RunID,
		GroupID: opts.GroupID,
		Tables:  tables,
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin rollback transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := applyTxTimeouts(ctx, tx, opts.LockTimeout, opts.StatementTimeout); err != nil {
		return nil, err
	}

	exists, err := checkTableExists(ctx, tx, tables.Meta)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("backup metadata table %s does not exist", tables.Meta)
	}

	rows, err := tx.QueryContext(
		ctx,
		fmt.Sprintf(`
			SELECT run_no, group_id, from_rate::text, to_rate::text
			FROM %s
			WHERE run_id = $1 AND status = 'applied'
			ORDER BY run_no DESC
			FOR UPDATE`, tables.Meta),
		opts.RunID,
	)
	if err != nil {
		return nil, fmt.Errorf("load applied refund runs: %w", err)
	}
	var runNos []int64
	var metaGroupID int64
	for rows.Next() {
		var runNo, gid int64
		var fromStr, toStr string
		if err := rows.Scan(&runNo, &gid, &fromStr, &toStr); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan refund metadata: %w", err)
		}
		if opts.GroupID > 0 && gid != opts.GroupID {
			_ = rows.Close()
			return nil, fmt.Errorf("run_id %q belongs to group %d, not %d", opts.RunID, gid, opts.GroupID)
		}
		metaGroupID = gid
		report.FromRate = fromStr
		report.ToRate = toStr
		runNos = append(runNos, runNo)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate refund metadata: %w", err)
	}
	_ = rows.Close()

	if len(runNos) == 0 {
		return nil, fmt.Errorf("no applied runs found to rollback for run_id %q", opts.RunID)
	}
	report.GroupID = metaGroupID
	report.RolledBackRunNos = runNos

	// Lock affected users and API keys in deterministic order before reversing.
	if err := lockRowsByOrderedQuery(
		ctx,
		tx,
		fmt.Sprintf(`
			SELECT u.id
			FROM users u
			WHERE u.id IN (SELECT DISTINCT user_id FROM %s WHERE run_no = ANY($1))
			ORDER BY u.id
			FOR UPDATE`, tables.Users),
		pq.Array(runNos),
	); err != nil {
		return nil, fmt.Errorf("lock users for rollback: %w", err)
	}
	if err := lockRowsByOrderedQuery(
		ctx,
		tx,
		fmt.Sprintf(`
			SELECT k.id
			FROM api_keys k
			WHERE k.id IN (SELECT DISTINCT api_key_id FROM %s WHERE run_no = ANY($1))
			ORDER BY k.id
			FOR UPDATE`, tables.Keys),
		pq.Array(runNos),
	); err != nil {
		return nil, fmt.Errorf("lock api_keys for rollback: %w", err)
	}

	// Capture deltas before restoring so post-commit Redis sync knows exact relative adjustments.
	userDeltas, err := loadUserBalanceDeltas(ctx, tx, tables.Users, runNos)
	if err != nil {
		return nil, err
	}
	for _, ud := range userDeltas {
		report.TotalRefundUSD = report.TotalRefundUSD.Add(ud.Delta)
	}
	report.TotalRefundUSD = RoundBalanceAmount(report.TotalRefundUSD)

	keyDeltas, err := loadKeyQuotaDeltas(ctx, tx, tables.Keys, runNos)
	if err != nil {
		return nil, err
	}

	// 1. Restore usage_logs rate_multiplier and actual_cost (using earliest snapshot per usage_log_id).
	res, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			WITH orig AS (
				SELECT DISTINCT ON (usage_log_id)
				       usage_log_id, old_rate_multiplier, old_actual_cost
				FROM %s
				WHERE run_no = ANY($1)
				ORDER BY usage_log_id, run_no ASC
			)
			UPDATE usage_logs ul
			SET rate_multiplier = orig.old_rate_multiplier,
			    actual_cost = orig.old_actual_cost
			FROM orig
			WHERE ul.id = orig.usage_log_id`, tables.Usage),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("restore usage_logs: %w", err)
	}
	report.UsageRowsUpdated, _ = res.RowsAffected()

	// 2. Deduct refunded amounts relatively from users.balance (restores exact pre-run
	// balance when idle, while preserving concurrent live traffic/deposits).
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			WITH agg AS (
				SELECT user_id, ROUND(SUM(refund_amount)::numeric, 8) AS total_refund
				FROM %s
				WHERE run_no = ANY($1) AND refund_amount > 0
				GROUP BY user_id
			)
			UPDATE users u
			SET balance = ROUND((u.balance - agg.total_refund)::numeric, 8),
			    updated_at = NOW()
			FROM agg
			WHERE u.id = agg.user_id`, tables.Users),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("reverse users.balance: %w", err)
	}
	report.UsersRefunded, _ = res.RowsAffected()

	// 3. Delete synthetic refund redeem_codes (redeem_code_hashes cascades on delete).
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			DELETE FROM redeem_codes rc
			USING %s b
			WHERE b.run_no = ANY($1)
			  AND rc.source_ref = b.source_ref
			  AND rc.used_by = b.user_id
			  AND rc.type = 'admin_balance'`, tables.Users),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("delete refund redeem_codes: %w", err)
	}
	report.RedeemCodesDeleted, _ = res.RowsAffected()

	// 4. Restore api_keys.quota_used by adding back the exact applied_quota_delta.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			WITH agg AS (
				SELECT api_key_id, ROUND(SUM(applied_quota_delta)::numeric, 8) AS total_delta
				FROM %s
				WHERE run_no = ANY($1) AND applied_quota_delta > 0
				GROUP BY api_key_id
			)
			UPDATE api_keys k
			SET quota_used = ROUND((k.quota_used + agg.total_delta)::numeric, 8),
			    updated_at = NOW()
			FROM agg
			WHERE k.id = agg.api_key_id`, tables.Keys),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("restore api_keys.quota_used: %w", err)
	}
	report.APIKeysUpdated, _ = res.RowsAffected()

	// 5. Restore backed-up group_rate_history rows.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			WITH orig AS (
				SELECT DISTINCT ON (history_id)
				       history_id, group_id, old_rate, new_rate, changed_at
				FROM %s
				WHERE run_no = ANY($1)
				ORDER BY history_id, run_no ASC
			)
			INSERT INTO group_rate_history (id, group_id, old_rate, new_rate, changed_at)
			SELECT history_id, group_id, old_rate, new_rate, changed_at
			FROM orig
			ON CONFLICT (id) DO UPDATE
			SET group_id = EXCLUDED.group_id,
			    old_rate = EXCLUDED.old_rate,
			    new_rate = EXCLUDED.new_rate,
			    changed_at = EXCLUDED.changed_at`, tables.RateHistory),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("restore group_rate_history: %w", err)
	}
	report.RateHistoryRestored, _ = res.RowsAffected()

	// 6. Mark meta rows as rolled_back.
	if _, err := tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			UPDATE %s
			SET status = 'rolled_back',
			    rolled_back_at = NOW()
			WHERE run_no = ANY($1)`, tables.Meta),
		pq.Array(runNos),
	); err != nil {
		return nil, fmt.Errorf("mark refund metadata rolled_back: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit rollback transaction: %w", err)
	}
	report.Committed = true

	// 7. Merge-settlement-safe Redis relative deduction with KEEPTTL.
	if redisSync != nil {
		redisSummary, err := redisSync.SyncRefundRollback(ctx, userDeltas, keyDeltas)
		report.Redis = redisSummary
		if err != nil {
			return report, fmt.Errorf("committed PG rollback but Redis sync failed: %w", err)
		}
	}
	return report, nil
}

func createRefundBackupTables(ctx context.Context, tx *sql.Tx, tables RefundTableNames) error {
	stmts := []string{
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				run_no BIGSERIAL PRIMARY KEY,
				run_id TEXT NOT NULL,
				group_id BIGINT NOT NULL,
				from_rate NUMERIC(10, 4) NOT NULL,
				to_rate NUMERIC(10, 4) NOT NULL,
				since_at TIMESTAMPTZ NOT NULL,
				until_at TIMESTAMPTZ NOT NULL,
				clean_rate_history BOOLEAN NOT NULL DEFAULT FALSE,
				status TEXT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				rolled_back_at TIMESTAMPTZ NULL
			)`, tables.Meta),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				run_no BIGINT NOT NULL,
				usage_log_id BIGINT NOT NULL,
				user_id BIGINT NOT NULL,
				api_key_id BIGINT NOT NULL,
				group_id BIGINT NOT NULL,
				total_cost NUMERIC(20, 10) NOT NULL,
				old_rate_multiplier NUMERIC(10, 4) NOT NULL,
				new_rate_multiplier NUMERIC(10, 4) NOT NULL,
				old_actual_cost NUMERIC(20, 10) NOT NULL,
				new_actual_cost NUMERIC(20, 10) NOT NULL,
				row_refund NUMERIC(20, 10) NOT NULL,
				PRIMARY KEY (run_no, usage_log_id)
			)`, tables.Usage),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				run_no BIGINT NOT NULL,
				user_id BIGINT NOT NULL,
				usage_rows BIGINT NOT NULL,
				old_balance NUMERIC(20, 8) NOT NULL,
				refund_amount NUMERIC(20, 8) NOT NULL,
				new_balance NUMERIC(20, 8) NOT NULL,
				source_ref VARCHAR(160) NOT NULL,
				PRIMARY KEY (run_no, user_id)
			)`, tables.Users),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				run_no BIGINT NOT NULL,
				api_key_id BIGINT NOT NULL,
				key_hash TEXT NOT NULL DEFAULT '',
				old_quota_used NUMERIC(20, 8) NOT NULL,
				refund_amount NUMERIC(20, 8) NOT NULL,
				new_quota_used NUMERIC(20, 8) NOT NULL,
				applied_quota_delta NUMERIC(20, 8) NOT NULL,
				PRIMARY KEY (run_no, api_key_id)
			)`, tables.Keys),
		fmt.Sprintf(`
			CREATE TABLE IF NOT EXISTS %s (
				run_no BIGINT NOT NULL,
				history_id BIGINT NOT NULL,
				group_id BIGINT NOT NULL,
				old_rate NUMERIC(10, 4) NOT NULL,
				new_rate NUMERIC(10, 4) NOT NULL,
				changed_at TIMESTAMPTZ NOT NULL,
				action TEXT NOT NULL,
				PRIMARY KEY (run_no, history_id)
			)`, tables.RateHistory),
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create refund backup table: %w", err)
		}
	}
	return nil
}

func lockAndLoadGroupRateHistory(ctx context.Context, tx *sql.Tx, groupID int64) ([]RateHistoryRow, error) {
	rows, err := tx.QueryContext(
		ctx,
		`SELECT id, group_id, old_rate::text, new_rate::text, changed_at
		 FROM group_rate_history
		 WHERE group_id = $1
		 ORDER BY changed_at ASC, id ASC
		 FOR UPDATE`,
		groupID,
	)
	if err != nil {
		return nil, fmt.Errorf("lock group_rate_history: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []RateHistoryRow
	for rows.Next() {
		var row RateHistoryRow
		var oldStr, newStr string
		if err := rows.Scan(&row.ID, &row.GroupID, &oldStr, &newStr, &row.ChangedAt); err != nil {
			return nil, fmt.Errorf("scan group_rate_history: %w", err)
		}
		if row.OldRate, err = parseDecimalText(oldStr); err != nil {
			return nil, fmt.Errorf("parse old_rate: %w", err)
		}
		if row.NewRate, err = parseDecimalText(newStr); err != nil {
			return nil, fmt.Errorf("parse new_rate: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate group_rate_history: %w", err)
	}
	return out, nil
}

func applyRateHistoryCollapse(
	ctx context.Context,
	tx *sql.Tx,
	backupTable string,
	runNo int64,
	plan RateHistoryCollapsePlan,
) error {
	for _, entry := range plan.Backups {
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				INSERT INTO %s (run_no, history_id, group_id, old_rate, new_rate, changed_at, action)
				VALUES ($1, $2, $3, $4::numeric, $5::numeric, $6, $7)
				ON CONFLICT (run_no, history_id) DO NOTHING`, backupTable),
			runNo,
			entry.Row.ID,
			entry.Row.GroupID,
			entry.Row.OldRate.StringFixed(RatePrecision),
			entry.Row.NewRate.StringFixed(RatePrecision),
			entry.Row.ChangedAt.UTC(),
			string(entry.Action),
		); err != nil {
			return fmt.Errorf("backup group_rate_history id=%d: %w", entry.Row.ID, err)
		}
	}
	for _, upd := range plan.Updates {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE group_rate_history SET old_rate = $2::numeric WHERE id = $1`,
			upd.ID,
			upd.NewOldRate.StringFixed(RatePrecision),
		); err != nil {
			return fmt.Errorf("collapse group_rate_history id=%d: %w", upd.ID, err)
		}
	}
	if len(plan.DeleteIDs) > 0 {
		if _, err := tx.ExecContext(
			ctx,
			`DELETE FROM group_rate_history WHERE id = ANY($1)`,
			pq.Array(plan.DeleteIDs),
		); err != nil {
			return fmt.Errorf("delete erroneous group_rate_history rows: %w", err)
		}
	}
	return nil
}

func verifyRepriceReconciliation(
	ctx context.Context,
	tx *sql.Tx,
	tables RefundTableNames,
	runNo int64,
	opts RepriceRefundOptions,
) (RepriceReconciliation, error) {
	var rec RepriceReconciliation
	var balDriftStr, quotaDriftStr string

	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			SELECT COALESCE(MAX(ABS(u.balance - (b.old_balance + b.refund_amount))), 0)::text
			FROM %s b
			JOIN users u ON u.id = b.user_id
			WHERE b.run_no = $1`, tables.Users),
		runNo,
	).Scan(&balDriftStr); err != nil {
		return rec, fmt.Errorf("verify max_balance_drift: %w", err)
	}
	var err error
	if rec.MaxBalanceDrift, err = parseDecimalText(balDriftStr); err != nil {
		return rec, fmt.Errorf("parse max_balance_drift: %w", err)
	}

	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			SELECT COUNT(*)::bigint
			FROM %s b
			WHERE b.run_no = $1
			  AND b.refund_amount > 0
			  AND NOT EXISTS (
			      SELECT 1 FROM redeem_codes rc
			      WHERE rc.source_ref = b.source_ref
			        AND rc.used_by = b.user_id
			        AND rc.type = 'admin_balance'
			        AND rc.status = 'used'
			        AND rc.value = b.refund_amount
			  )`, tables.Users),
		runNo,
	).Scan(&rec.UsersMissingRedeem); err != nil {
		return rec, fmt.Errorf("verify users_missing_redeem: %w", err)
	}

	if err := tx.QueryRowContext(
		ctx,
		`SELECT COUNT(*)::bigint
		 FROM usage_logs ul
		 WHERE ul.group_id = $1
		   AND ul.rate_multiplier = $2::numeric
		   AND ul.created_at >= $3
		   AND ul.created_at <= $4
		   AND ul.billing_type = 0
		   AND ul.subscription_id IS NULL
		   AND ul.team_id IS NULL
		   AND ul.actual_cost > ROUND((ul.total_cost * $5::numeric)::numeric, 10)
		   AND NOT EXISTS (
		       SELECT 1 FROM subsite_commission_ledger scl
		       WHERE scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
		         AND scl.source_ref_id = ul.request_id
		   )`,
		opts.GroupID,
		opts.FromRate.StringFixed(RatePrecision),
		opts.Since.UTC(),
		opts.Until.UTC(),
		opts.ToRate.StringFixed(RatePrecision),
	).Scan(&rec.RemainingFromRateRows); err != nil {
		return rec, fmt.Errorf("verify remaining_from_rate_rows: %w", err)
	}

	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			SELECT COALESCE(MAX(ABS(k.quota_used - b.new_quota_used)), 0)::text
			FROM %s b
			JOIN api_keys k ON k.id = b.api_key_id
			WHERE b.run_no = $1`, tables.Keys),
		runNo,
	).Scan(&quotaDriftStr); err != nil {
		return rec, fmt.Errorf("verify quota_drift: %w", err)
	}
	if rec.QuotaDrift, err = parseDecimalText(quotaDriftStr); err != nil {
		return rec, fmt.Errorf("parse quota_drift: %w", err)
	}

	return rec, nil
}

func loadUserBalanceDeltas(ctx context.Context, tx *sql.Tx, usersTable string, runNos []int64) ([]UserBalanceDelta, error) {
	rows, err := tx.QueryContext(
		ctx,
		fmt.Sprintf(`
			SELECT user_id, ROUND(SUM(refund_amount)::numeric, 8)::text
			FROM %s
			WHERE run_no = ANY($1) AND refund_amount > 0
			GROUP BY user_id
			ORDER BY user_id`, usersTable),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("load user balance deltas: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []UserBalanceDelta
	for rows.Next() {
		var uid int64
		var amtStr string
		if err := rows.Scan(&uid, &amtStr); err != nil {
			return nil, fmt.Errorf("scan user balance delta: %w", err)
		}
		amt, err := parseDecimalText(amtStr)
		if err != nil {
			return nil, fmt.Errorf("parse user balance delta: %w", err)
		}
		out = append(out, UserBalanceDelta{UserID: uid, Delta: amt})
	}
	return out, rows.Err()
}

func loadKeyQuotaDeltas(ctx context.Context, tx *sql.Tx, keysTable string, runNos []int64) ([]KeyQuotaDelta, error) {
	rows, err := tx.QueryContext(
		ctx,
		fmt.Sprintf(`
			SELECT api_key_id, MAX(key_hash), ROUND(SUM(applied_quota_delta)::numeric, 8)::text
			FROM %s
			WHERE run_no = ANY($1)
			GROUP BY api_key_id
			ORDER BY api_key_id`, keysTable),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("load api_key quota deltas: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []KeyQuotaDelta
	for rows.Next() {
		var kid int64
		var keyHash, deltaStr string
		if err := rows.Scan(&kid, &keyHash, &deltaStr); err != nil {
			return nil, fmt.Errorf("scan api_key quota delta: %w", err)
		}
		delta, err := parseDecimalText(deltaStr)
		if err != nil {
			return nil, fmt.Errorf("parse api_key quota delta: %w", err)
		}
		out = append(out, KeyQuotaDelta{APIKeyID: kid, KeyHash: keyHash, Delta: delta})
	}
	return out, rows.Err()
}

func lockRowsByOrderedQuery(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
	}
	return rows.Err()
}
