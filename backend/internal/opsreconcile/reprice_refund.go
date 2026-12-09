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

// RefundTableNames holds schema-qualified, validated PostgreSQL table names
// (`"schema"."ops_refund_<run_id>_*"`) for a reprice-refund run.
type RefundTableNames struct {
	Schema      string `json:"schema"`
	Meta        string `json:"meta"`
	Usage       string `json:"usage"`
	Users       string `json:"users"`
	Keys        string `json:"keys"`
	RateHistory string `json:"rate_history"`
}

// NewRefundTableNames validates runID and schema (defaulting to "public") and
// returns the five schema-qualified audit/backup table names.
func NewRefundTableNames(runID string, schema ...string) (RefundTableNames, error) {
	rawSchema := DefaultSchema
	if len(schema) > 0 && strings.TrimSpace(schema[0]) != "" {
		rawSchema = schema[0]
	}
	resolvedSchema, err := ResolveSchema(rawSchema)
	if err != nil {
		return RefundTableNames{}, err
	}
	t := RefundTableNames{Schema: resolvedSchema}
	if t.Meta, err = buildSafeTableName(resolvedSchema, "ops_refund_", runID, "meta"); err != nil {
		return t, err
	}
	if t.Usage, err = buildSafeTableName(resolvedSchema, "ops_refund_", runID, "usage"); err != nil {
		return t, err
	}
	if t.Users, err = buildSafeTableName(resolvedSchema, "ops_refund_", runID, "users"); err != nil {
		return t, err
	}
	if t.Keys, err = buildSafeTableName(resolvedSchema, "ops_refund_", runID, "keys"); err != nil {
		return t, err
	}
	if t.RateHistory, err = buildSafeTableName(resolvedSchema, "ops_refund_", runID, "rate_history"); err != nil {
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
	Schema           string
	GroupID          int64
	FromRate         decimal.Decimal
	ToRate           decimal.Decimal
	Since            time.Time // inclusive start of half-open [Since, Until)
	Until            time.Time // exclusive end of half-open [Since, Until)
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
	if _, err := NewRefundTableNames(o.RunID, o.Schema); err != nil {
		return err
	}
	if o.Mode == ModeRollback || o.Mode == ModeSyncRedisOnly {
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
	if err := ValidateRateScale("from_rate", o.FromRate); err != nil {
		return err
	}
	if err := ValidateRateScale("to_rate", o.ToRate); err != nil {
		return err
	}
	if !o.ToRate.LessThan(o.FromRate) {
		return fmt.Errorf("to_rate (%s) must be strictly less than from_rate (%s)", o.ToRate.String(), o.FromRate.String())
	}
	if o.Since.IsZero() || o.Until.IsZero() {
		return errors.New("since and until timestamps are required")
	}
	if !o.Until.After(o.Since) {
		return fmt.Errorf("until (%s) must be strictly after since (%s) for half-open [since, until)",
			o.Until.UTC().Format(time.RFC3339), o.Since.UTC().Format(time.RFC3339))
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

// RepriceExcludedCounts records non-eligible rows observed in [since, until).
type RepriceExcludedCounts struct {
	TotalMatchedRows             int64 `json:"total_matched_rows"`
	EligibleRows                 int64 `json:"eligible_rows"`
	ExcludedSubscriptionRows     int64 `json:"excluded_subscription_rows"`
	ExcludedTeamRows             int64 `json:"excluded_team_rows"`
	ExcludedSubsiteBonusRows     int64 `json:"excluded_subsite_bonus_rows"`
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

// RateHistoryBackupEntry preserves the exact pre-cleanup row (and expected post-state) for rollback.
type RateHistoryBackupEntry struct {
	Row                RateHistoryRow
	Action             RateHistoryBackupAction
	ExpectedNewOldRate *decimal.Decimal // non-nil only when Action == RateHistoryActionUpdated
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
// When since and until are non-zero, only hops whose active half-open interval
// [hop1.ChangedAt, hop2.ChangedAt) overlaps [since, until) are selected (or for
// zero-width same-timestamp hops, since <= hop1.ChangedAt < until).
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
		if checkWindow {
			if a.ChangedAt.Equal(b.ChangedAt) {
				if a.ChangedAt.Before(since) || !a.ChangedAt.Before(until) {
					i++
					continue
				}
			} else {
				// Half-open [a.ChangedAt, b.ChangedAt) overlaps [since, until)
				// iff a.ChangedAt < until && b.ChangedAt > since.
				if !a.ChangedAt.Before(until) || !b.ChangedAt.After(since) {
					i++
					continue
				}
			}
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
			newOld := a.OldRate
			plan.Updates = append(plan.Updates, RateHistoryUpdate{
				ID:         b.ID,
				NewOldRate: newOld,
			})
			plan.Backups = append(plan.Backups,
				RateHistoryBackupEntry{Row: a, Action: RateHistoryActionDeleted},
				RateHistoryBackupEntry{Row: b, Action: RateHistoryActionUpdated, ExpectedNewOldRate: &newOld},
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
	SyncedRunNos        []int64                 `json:"synced_run_nos,omitempty"`
	GroupID             int64                   `json:"group_id"`
	FromRate            string                  `json:"from_rate,omitempty"`
	ToRate              string                  `json:"to_rate,omitempty"`
	Tables              RefundTableNames        `json:"tables"`
	Committed           bool                    `json:"committed"`
	NoOp                bool                    `json:"no_op,omitempty"`
	RedisSyncPending    bool                    `json:"redis_sync_pending,omitempty"`
	Preflight           RepriceExcludedCounts   `json:"preflight,omitempty"`
	UsageRowsUpdated    int64                   `json:"usage_rows_updated"`
	UsersRefunded       int64                   `json:"users_refunded"`
	TotalRefundUSD      decimal.Decimal         `json:"total_refund_usd"`
	RedeemCodesIssued   int64                   `json:"redeem_codes_issued"`
	RedeemCodesDeleted  int64                   `json:"redeem_codes_deleted,omitempty"`
	APIKeysUpdated      int64                   `json:"api_keys_updated"`
	APIKeysReactivated  int64                   `json:"api_keys_reactivated,omitempty"`
	APIKeysReexhausted  int64                   `json:"api_keys_reexhausted,omitempty"`
	RateHistory         RateHistoryCollapsePlan `json:"rate_history,omitempty"`
	RateHistoryRestored int64                   `json:"rate_history_restored,omitempty"`
	Reconciliation      *RepriceReconciliation  `json:"reconciliation,omitempty"`
	Redis               RedisSyncSummary        `json:"redis"`
}

type refundAppTables struct {
	usageLogs     string
	users         string
	redeemCodes   string
	redeemHashes  string
	apiKeys       string
	rateHistory   string
	subsiteLedger string
}

func newRefundAppTables(schema string) refundAppTables {
	return refundAppTables{
		usageLogs:     mustQualifyAppTable(schema, "usage_logs"),
		users:         mustQualifyAppTable(schema, "users"),
		redeemCodes:   mustQualifyAppTable(schema, "redeem_codes"),
		redeemHashes:  mustQualifyAppTable(schema, "redeem_code_hashes"),
		apiKeys:       mustQualifyAppTable(schema, "api_keys"),
		rateHistory:   mustQualifyAppTable(schema, "group_rate_history"),
		subsiteLedger: mustQualifyAppTable(schema, "subsite_commission_ledger"),
	}
}

// RunRepriceRefund executes the historical billing repricing & refund workflow
// in dry-run (ROLLBACK), apply (COMMIT on full reconciliation), rollback, or
// sync-redis-only mode.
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
	tables, err := NewRefundTableNames(opts.RunID, opts.Schema)
	if err != nil {
		return nil, err
	}
	app := newRefundAppTables(tables.Schema)

	switch opts.Mode {
	case ModeRollback:
		return runRepriceRefundRollback(ctx, db, redisSync, opts, tables, app)
	case ModeSyncRedisOnly:
		return runRepriceRefundSyncRedisOnly(ctx, db, redisSync, opts, tables)
	default:
		return runRepriceRefundApply(ctx, db, redisSync, opts, tables, app)
	}
}

func runRepriceRefundApply(
	ctx context.Context,
	db *sql.DB,
	redisSync *RedisCacheSyncer,
	opts RepriceRefundOptions,
	tables RefundTableNames,
	app refundAppTables,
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

	if err := applyTxSessionSettings(ctx, tx, tables.Schema, opts.LockTimeout, opts.StatementTimeout); err != nil {
		return nil, err
	}

	// 1. Preflight classification of all rows in half-open [since, until).
	// Excludes subscription, team, subsite bonus-funded (bonus_only / bonus_deducted > 0),
	// subsite commission ledger hits, and non-positive refund rows.
	preflightSQL := fmt.Sprintf(`
		SELECT
			COUNT(*)::bigint AS total_matched,
			COUNT(*) FILTER (
				WHERE ul.billing_type = 0
				  AND ul.subscription_id IS NULL
				  AND ul.team_id IS NULL
				  AND COALESCE(ul.subsite_funding_mode, '') <> 'bonus_only'
				  AND COALESCE(ul.subsite_bonus_deducted, 0) = 0
				  AND ul.actual_cost > ROUND((ul.total_cost * $5::numeric)::numeric, 10)
				  AND NOT EXISTS (
				      SELECT 1 FROM %s scl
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
				WHERE COALESCE(ul.subsite_funding_mode, '') = 'bonus_only'
				   OR COALESCE(ul.subsite_bonus_deducted, 0) > 0
			)::bigint AS excluded_subsite_bonus,
			COUNT(*) FILTER (
				WHERE EXISTS (
				    SELECT 1 FROM %s scl
				    WHERE scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
				      AND scl.source_ref_id = ul.request_id
				)
			)::bigint AS excluded_subsite_commission,
			COUNT(*) FILTER (
				WHERE ul.billing_type = 0
				  AND ul.subscription_id IS NULL
				  AND ul.team_id IS NULL
				  AND COALESCE(ul.subsite_funding_mode, '') <> 'bonus_only'
				  AND COALESCE(ul.subsite_bonus_deducted, 0) = 0
				  AND ul.actual_cost <= ROUND((ul.total_cost * $5::numeric)::numeric, 10)
			)::bigint AS excluded_non_positive
		FROM %s ul
		WHERE ul.group_id = $1
		  AND ul.rate_multiplier = $2::numeric
		  AND ul.created_at >= $3
		  AND ul.created_at < $4`, app.subsiteLedger, app.subsiteLedger, app.usageLogs)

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
		&report.Preflight.ExcludedSubsiteBonusRows,
		&report.Preflight.ExcludedSubsiteCommissionHit,
		&report.Preflight.ExcludedNonPositiveRefund,
	); err != nil {
		return nil, fmt.Errorf("preflight usage_logs scan: %w", err)
	}

	var ratePlan RateHistoryCollapsePlan
	if opts.CleanRateHistory {
		histRows, err := lockAndLoadGroupRateHistory(ctx, tx, app.rateHistory, opts.GroupID)
		if err != nil {
			return nil, err
		}
		ratePlan = PlanRateHistoryCollapse(histRows, opts.FromRate, opts.ToRate, opts.Since.UTC(), opts.Until.UTC())
		report.RateHistory = ratePlan
	}

	if report.Preflight.EligibleRows == 0 && ratePlan.MatchedHops == 0 {
		pending, err := hasPendingRefundRedisSync(ctx, tx, tables.Meta, opts.RunID)
		if err != nil {
			return nil, err
		}
		report.RedisSyncPending = pending
		report.NoOp = true
		report.Reconciliation = &RepriceReconciliation{}
		if err := tx.Rollback(); err != nil {
			return nil, fmt.Errorf("rollback no-op transaction: %w", err)
		}
		if pending {
			return report, fmt.Errorf("no new eligible rows, but prior run %q has pending Redis sync; run with --sync-redis-only", opts.RunID)
		}
		return report, nil
	}

	// 2. Create idempotent backup/audit tables in the pinned schema.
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
		// 4. Atomically lock, reprice eligible usage_logs, and populate backup ONLY
		// from rows actually mutated by THIS transaction via UPDATE ... RETURNING.
		// Concurrent runs cannot double-refund because the losing transaction's
		// UPDATE matches 0 rows and inserts 0 backup/refund rows.
		// Per-row balance/quota refund uses 8-decimal quantized debits
		// (ROUND(old_actual_cost, 8) - ROUND(new_actual_cost, 8)) matching
		// service.UsageBillingMonetaryScale, while usage_logs.actual_cost keeps 10-decimal precision.
		res, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				WITH target AS (
					SELECT ul.id,
					       ul.user_id,
					       ul.api_key_id,
					       ul.group_id,
					       ul.total_cost,
					       ul.rate_multiplier AS old_rate_multiplier,
					       ul.actual_cost AS old_actual_cost,
					       ROUND((ul.total_cost * $6::numeric)::numeric, 10) AS new_actual_cost
					FROM %s ul
					WHERE ul.group_id = $2
					  AND ul.rate_multiplier = $3::numeric
					  AND ul.created_at >= $4
					  AND ul.created_at < $5
					  AND ul.billing_type = 0
					  AND ul.subscription_id IS NULL
					  AND ul.team_id IS NULL
					  AND COALESCE(ul.subsite_funding_mode, '') <> 'bonus_only'
					  AND COALESCE(ul.subsite_bonus_deducted, 0) = 0
					  AND ul.actual_cost > ROUND((ul.total_cost * $6::numeric)::numeric, 10)
					  AND NOT EXISTS (
					      SELECT 1 FROM %s scl
					      WHERE scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
					        AND scl.source_ref_id = ul.request_id
					  )
					ORDER BY ul.id
					FOR UPDATE
				),
				updated AS (
					UPDATE %s ul
					SET rate_multiplier = $6::numeric,
					    actual_cost = t.new_actual_cost
					FROM target t
					WHERE ul.id = t.id
					  AND ul.rate_multiplier = $3::numeric
					  AND ul.actual_cost = t.old_actual_cost
					RETURNING
						ul.id AS usage_log_id,
						t.user_id,
						t.api_key_id,
						t.group_id,
						t.total_cost,
						t.old_rate_multiplier,
						$6::numeric AS new_rate_multiplier,
						t.old_actual_cost,
						t.new_actual_cost,
						GREATEST(ROUND(t.old_actual_cost::numeric, 8) - ROUND(t.new_actual_cost::numeric, 8), 0) AS row_refund
				)
				INSERT INTO %s (
					run_no, usage_log_id, user_id, api_key_id, group_id,
					total_cost, old_rate_multiplier, new_rate_multiplier,
					old_actual_cost, new_actual_cost, row_refund
				)
				SELECT
					$1, usage_log_id, user_id, api_key_id, group_id,
					total_cost, old_rate_multiplier, new_rate_multiplier,
					old_actual_cost, new_actual_cost, row_refund
				FROM updated
				ON CONFLICT (run_no, usage_log_id) DO NOTHING`,
				app.usageLogs, app.subsiteLedger, app.usageLogs, tables.Usage),
			runNo,
			opts.GroupID,
			opts.FromRate.StringFixed(RatePrecision),
			opts.Since.UTC(),
			opts.Until.UTC(),
			opts.ToRate.StringFixed(RatePrecision),
		)
		if err != nil {
			return nil, fmt.Errorf("reprice and backup eligible usage_logs: %w", err)
		}
		report.UsageRowsUpdated, _ = res.RowsAffected()

		// If a concurrent run already repriced every eligible row before our FOR UPDATE,
		// abort cleanly with no balance/quota mutation and no empty meta row.
		if report.UsageRowsUpdated == 0 && ratePlan.MatchedHops == 0 {
			report.NoOp = true
			report.RunNo = 0
			report.Reconciliation = &RepriceReconciliation{}
			if err := tx.Rollback(); err != nil {
				return nil, fmt.Errorf("rollback concurrent no-op transaction: %w", err)
			}
			return report, nil
		}
	}

	if report.UsageRowsUpdated > 0 {
		// 5. Lock affected users in deterministic ORDER BY u.id FOR UPDATE.
		if err := lockRowsByOrderedQuery(
			ctx,
			tx,
			fmt.Sprintf(`
				SELECT u.id
				FROM %s u
				WHERE u.id IN (SELECT DISTINCT user_id FROM %s WHERE run_no = $1)
				ORDER BY u.id
				FOR UPDATE`, app.users, tables.Usage),
			runNo,
		); err != nil {
			return nil, fmt.Errorf("lock affected users: %w", err)
		}

		// 6. Snapshot per-user pre-run balances & summed 8-decimal refunds strictly
		// from rows mutated by THIS transaction in ops_refund_<run_id>_usage.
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
				FROM %s u
				JOIN user_agg a ON a.user_id = u.id
				WHERE a.refund_amount > 0
				ORDER BY u.id
				ON CONFLICT (run_no, user_id) DO NOTHING`, tables.Usage, tables.Users, app.users),
			runNo,
			opts.RunID,
		); err != nil {
			return nil, fmt.Errorf("backup affected users: %w", err)
		}

		// 7. Atomically insert idempotent redeem_codes (+ redeem_code_hashes) guarded by
		// NOT EXISTS on source_ref, and credit users.balance strictly FROM inserted_redeems
		// so a user can never be credited without a newly created ledger row.
		res, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				WITH inserted_redeems AS (
					INSERT INTO %s (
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
					      SELECT 1 FROM %s rc
					      WHERE rc.source_ref = b.source_ref
					  )
					RETURNING id, code_hash, code_prefix, used_by, value
				),
				inserted_hashes AS (
					INSERT INTO %s (redeem_code_id, code_hash, code_prefix)
					SELECT id, code_hash, code_prefix
					FROM inserted_redeems
					ON CONFLICT (redeem_code_id) DO NOTHING
				)
				UPDATE %s u
				SET balance = ROUND((u.balance + ir.value)::numeric, 8),
				    updated_at = NOW()
				FROM inserted_redeems ir
				WHERE u.id = ir.used_by`,
				app.redeemCodes, tables.Users, app.redeemCodes, app.redeemHashes, app.users),
			runNo,
			opts.resolvedNote(),
		)
		if err != nil {
			return nil, fmt.Errorf("insert refund redeem_codes and credit users: %w", err)
		}
		credited, _ := res.RowsAffected()
		report.UsersRefunded = credited
		report.RedeemCodesIssued = credited

		// 8. Lock affected quota>0 API keys in deterministic ORDER BY k.id FOR UPDATE.
		if err := lockRowsByOrderedQuery(
			ctx,
			tx,
			fmt.Sprintf(`
				SELECT k.id
				FROM %s k
				WHERE k.quota > 0
				  AND k.id IN (SELECT DISTINCT api_key_id FROM %s WHERE run_no = $1)
				ORDER BY k.id
				FOR UPDATE`, app.apiKeys, tables.Usage),
			runNo,
		); err != nil {
			return nil, fmt.Errorf("lock affected quota api_keys: %w", err)
		}

		// 9. Snapshot affected quota>0 API keys (including old_status/new_status so
		// quota_exhausted recovery is audited and reversible; disabled keys are untouched).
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
					run_no, api_key_id, key_hash,
					old_quota_used, refund_amount, new_quota_used, applied_quota_delta,
					old_status, new_status
				)
				SELECT
					$1,
					k.id,
					COALESCE(NULLIF(k.key_hash, ''), ''),
					k.quota_used,
					a.refund_amount,
					GREATEST(ROUND((k.quota_used - a.refund_amount)::numeric, 8), 0),
					ROUND((k.quota_used - GREATEST(ROUND((k.quota_used - a.refund_amount)::numeric, 8), 0))::numeric, 8),
					k.status,
					CASE
						WHEN k.status = 'quota_exhausted'
						 AND GREATEST(ROUND((k.quota_used - a.refund_amount)::numeric, 8), 0) < k.quota
						THEN 'active'
						ELSE k.status
					END
				FROM %s k
				JOIN key_agg a ON a.api_key_id = k.id
				WHERE k.quota > 0
				  AND a.refund_amount > 0
				ORDER BY k.id
				ON CONFLICT (run_no, api_key_id) DO NOTHING`, tables.Usage, tables.Keys, app.apiKeys),
			runNo,
		); err != nil {
			return nil, fmt.Errorf("backup affected api_keys: %w", err)
		}

		// 10. Decrement api_keys.quota_used = GREATEST(quota_used - refund, 0) and
		// recover status = 'active' ONLY when current status = 'quota_exhausted' and
		// new quota_used drops below quota (never touching 'disabled' or other states).
		if err := tx.QueryRowContext(
			ctx,
			fmt.Sprintf(`
				WITH updated AS (
					UPDATE %s k
					SET quota_used = GREATEST(ROUND((k.quota_used - b.refund_amount)::numeric, 8), 0),
					    status = CASE
					        WHEN k.status = 'quota_exhausted'
					         AND GREATEST(ROUND((k.quota_used - b.refund_amount)::numeric, 8), 0) < k.quota
					        THEN 'active'
					        ELSE k.status
					    END,
					    updated_at = NOW()
					FROM %s b
					WHERE b.run_no = $1
					  AND k.id = b.api_key_id
					  AND k.quota > 0
					RETURNING (b.old_status = 'quota_exhausted' AND k.status = 'active') AS reactivated
				)
				SELECT COUNT(*)::bigint, COUNT(*) FILTER (WHERE reactivated)::bigint
				FROM updated`, app.apiKeys, tables.Keys),
			runNo,
		).Scan(&report.APIKeysUpdated, &report.APIKeysReactivated); err != nil {
			return nil, fmt.Errorf("decrement api_keys quota_used: %w", err)
		}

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

	// 11. Apply rate-history cleanup if enabled and erroneous hops were found.
	if opts.CleanRateHistory && ratePlan.MatchedHops > 0 {
		if err := applyRateHistoryCollapse(ctx, tx, app.rateHistory, tables.RateHistory, runNo, ratePlan); err != nil {
			return nil, err
		}
	}

	// 12. Execute mandatory reconciliation assertions before deciding COMMIT vs ROLLBACK.
	reconcile, err := verifyRepriceReconciliation(ctx, tx, tables, app, runNo, opts)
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

	// 13. Optional post-commit Redis cache refresh + durable redis_apply_synced_at watermark.
	if redisSync != nil {
		scope := BuildRefundRedisEventScope(opts.RunID, "apply", []int64{runNo})
		redisSummary, syncErr := redisSync.SyncRefundApply(ctx, scope, userDeltas, keyDeltas)
		report.Redis = redisSummary
		if syncErr != nil {
			report.RedisSyncPending = true
			return report, fmt.Errorf("committed PG refund (run_no=%d) but Redis sync failed (resume with --sync-redis-only): %w", runNo, syncErr)
		}
		if err := markRefundRedisSynced(ctx, db, tables.Meta, "redis_apply_synced_at", []int64{runNo}); err != nil {
			return report, fmt.Errorf("committed PG refund and synced Redis, but failed to record redis_apply_synced_at: %w", err)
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
	app refundAppTables,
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

	if err := applyTxSessionSettings(ctx, tx, tables.Schema, opts.LockTimeout, opts.StatementTimeout); err != nil {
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

	// 1. Lock affected usage_logs, group_rate_history, users, and api_keys deterministically.
	if err := lockRowsByOrderedQuery(
		ctx,
		tx,
		fmt.Sprintf(`
			SELECT ul.id
			FROM %s ul
			WHERE ul.id IN (SELECT DISTINCT usage_log_id FROM %s WHERE run_no = ANY($1))
			ORDER BY ul.id
			FOR UPDATE`, app.usageLogs, tables.Usage),
		pq.Array(runNos),
	); err != nil {
		return nil, fmt.Errorf("lock usage_logs for rollback: %w", err)
	}
	if err := lockRowsByOrderedQuery(
		ctx,
		tx,
		fmt.Sprintf(`
			SELECT id
			FROM %s
			WHERE group_id = $1
			ORDER BY id
			FOR UPDATE`, app.rateHistory),
		metaGroupID,
	); err != nil {
		return nil, fmt.Errorf("lock group_rate_history for rollback: %w", err)
	}
	if err := lockRowsByOrderedQuery(
		ctx,
		tx,
		fmt.Sprintf(`
			SELECT u.id
			FROM %s u
			WHERE u.id IN (SELECT DISTINCT user_id FROM %s WHERE run_no = ANY($1))
			ORDER BY u.id
			FOR UPDATE`, app.users, tables.Users),
		pq.Array(runNos),
	); err != nil {
		return nil, fmt.Errorf("lock users for rollback: %w", err)
	}
	if err := lockRowsByOrderedQuery(
		ctx,
		tx,
		fmt.Sprintf(`
			SELECT k.id
			FROM %s k
			WHERE k.id IN (SELECT DISTINCT api_key_id FROM %s WHERE run_no = ANY($1))
			ORDER BY k.id
			FOR UPDATE`, app.apiKeys, tables.Keys),
		pq.Array(runNos),
	); err != nil {
		return nil, fmt.Errorf("lock api_keys for rollback: %w", err)
	}

	// 2. Post-run drift guard: verify current usage_logs and group_rate_history
	// still match this run's expected post-state so rollback cannot overwrite a
	// newer overlapping correction.
	var usageDrift int64
	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			WITH expected AS (
				SELECT DISTINCT ON (usage_log_id)
				       usage_log_id, new_rate_multiplier, new_actual_cost
				FROM %s
				WHERE run_no = ANY($1)
				ORDER BY usage_log_id, run_no DESC
			)
			SELECT COUNT(*)::bigint
			FROM expected e
			LEFT JOIN %s ul ON ul.id = e.usage_log_id
			WHERE ul.id IS NULL
			   OR ul.rate_multiplier IS DISTINCT FROM e.new_rate_multiplier
			   OR ul.actual_cost IS DISTINCT FROM e.new_actual_cost`,
			tables.Usage, app.usageLogs),
		pq.Array(runNos),
	).Scan(&usageDrift); err != nil {
		return nil, fmt.Errorf("verify usage_logs rollback drift: %w", err)
	}
	if usageDrift > 0 {
		return nil, fmt.Errorf("%w: %d usage_logs rows changed since run %q", ErrRollbackDrift, usageDrift, opts.RunID)
	}

	var historyDrift int64
	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			WITH expected AS (
				SELECT DISTINCT ON (history_id)
				       history_id, group_id, new_rate, action, expected_new_old_rate
				FROM %s
				WHERE run_no = ANY($1)
				ORDER BY history_id, run_no DESC
			)
			SELECT COUNT(*)::bigint
			FROM expected e
			LEFT JOIN %s h ON h.id = e.history_id
			WHERE (e.action = 'deleted' AND h.id IS NOT NULL)
			   OR (e.action = 'updated' AND (
			       h.id IS NULL
			       OR h.group_id IS DISTINCT FROM e.group_id
			       OR h.old_rate IS DISTINCT FROM e.expected_new_old_rate
			       OR h.new_rate IS DISTINCT FROM e.new_rate
			   ))`,
			tables.RateHistory, app.rateHistory),
		pq.Array(runNos),
	).Scan(&historyDrift); err != nil {
		return nil, fmt.Errorf("verify group_rate_history rollback drift: %w", err)
	}
	if historyDrift > 0 {
		return nil, fmt.Errorf("%w: %d group_rate_history rows changed since run %q", ErrRollbackDrift, historyDrift, opts.RunID)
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

	// 3. Restore usage_logs rate_multiplier and actual_cost (using earliest snapshot per usage_log_id).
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
			UPDATE %s ul
			SET rate_multiplier = orig.old_rate_multiplier,
			    actual_cost = orig.old_actual_cost
			FROM orig
			WHERE ul.id = orig.usage_log_id`, tables.Usage, app.usageLogs),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("restore usage_logs: %w", err)
	}
	report.UsageRowsUpdated, _ = res.RowsAffected()

	// 4. Deduct refunded amounts relatively from users.balance.
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			WITH agg AS (
				SELECT user_id, ROUND(SUM(refund_amount)::numeric, 8) AS total_refund
				FROM %s
				WHERE run_no = ANY($1) AND refund_amount > 0
				GROUP BY user_id
			)
			UPDATE %s u
			SET balance = ROUND((u.balance - agg.total_refund)::numeric, 8),
			    updated_at = NOW()
			FROM agg
			WHERE u.id = agg.user_id`, tables.Users, app.users),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("reverse users.balance: %w", err)
	}
	report.UsersRefunded, _ = res.RowsAffected()

	// 5. Delete synthetic refund redeem_codes (redeem_code_hashes cascades on delete).
	res, err = tx.ExecContext(
		ctx,
		fmt.Sprintf(`
			DELETE FROM %s rc
			USING %s b
			WHERE b.run_no = ANY($1)
			  AND rc.source_ref = b.source_ref
			  AND rc.used_by = b.user_id
			  AND rc.type = 'admin_balance'`, app.redeemCodes, tables.Users),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("delete refund redeem_codes: %w", err)
	}
	report.RedeemCodesDeleted, _ = res.RowsAffected()

	// 6. Restore api_keys.quota_used and re-exhaust status ONLY when earliest
	// old_status was 'quota_exhausted', current status is 'active', and restored
	// quota_used >= quota (never overwriting manual 'disabled').
	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			WITH agg AS (
				SELECT api_key_id,
				       ROUND(SUM(applied_quota_delta)::numeric, 8) AS total_delta
				FROM %s
				WHERE run_no = ANY($1) AND applied_quota_delta > 0
				GROUP BY api_key_id
			),
			first_status AS (
				SELECT DISTINCT ON (api_key_id)
				       api_key_id, old_status
				FROM %s
				WHERE run_no = ANY($1)
				ORDER BY api_key_id, run_no ASC
			),
			updated AS (
				UPDATE %s k
				SET quota_used = ROUND((k.quota_used + agg.total_delta)::numeric, 8),
				    status = CASE
				        WHEN fs.old_status = 'quota_exhausted'
				         AND k.status = 'active'
				         AND k.quota > 0
				         AND ROUND((k.quota_used + agg.total_delta)::numeric, 8) >= k.quota
				        THEN 'quota_exhausted'
				        ELSE k.status
				    END,
				    updated_at = NOW()
				FROM agg
				JOIN first_status fs ON fs.api_key_id = agg.api_key_id
				WHERE k.id = agg.api_key_id
				RETURNING (fs.old_status = 'quota_exhausted' AND k.status = 'quota_exhausted') AS reexhausted
			)
			SELECT COUNT(*)::bigint, COUNT(*) FILTER (WHERE reexhausted)::bigint
			FROM updated`, tables.Keys, tables.Keys, app.apiKeys),
		pq.Array(runNos),
	).Scan(&report.APIKeysUpdated, &report.APIKeysReexhausted); err != nil {
		return nil, fmt.Errorf("restore api_keys.quota_used: %w", err)
	}

	// 7. Restore backed-up group_rate_history rows.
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
			INSERT INTO %s (id, group_id, old_rate, new_rate, changed_at)
			SELECT history_id, group_id, old_rate, new_rate, changed_at
			FROM orig
			ON CONFLICT (id) DO UPDATE
			SET group_id = EXCLUDED.group_id,
			    old_rate = EXCLUDED.old_rate,
			    new_rate = EXCLUDED.new_rate,
			    changed_at = EXCLUDED.changed_at`, tables.RateHistory, app.rateHistory),
		pq.Array(runNos),
	)
	if err != nil {
		return nil, fmt.Errorf("restore group_rate_history: %w", err)
	}
	report.RateHistoryRestored, _ = res.RowsAffected()

	// 8. Mark meta rows as rolled_back.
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

	// 9. Merge-settlement-safe, idempotent Redis relative deduction + quota invalidation.
	if redisSync != nil {
		scope := BuildRefundRedisEventScope(opts.RunID, "rollback", runNos)
		redisSummary, syncErr := redisSync.SyncRefundRollback(ctx, scope, userDeltas, keyDeltas)
		report.Redis = redisSummary
		if syncErr != nil {
			report.RedisSyncPending = true
			return report, fmt.Errorf("committed PG rollback but Redis sync failed (resume with --sync-redis-only): %w", syncErr)
		}
		if err := markRefundRedisSynced(ctx, db, tables.Meta, "redis_rollback_synced_at", runNos); err != nil {
			return report, fmt.Errorf("committed PG rollback and synced Redis, but failed to record redis_rollback_synced_at: %w", err)
		}
	}
	return report, nil
}

// runRepriceRefundSyncRedisOnly resumes pending post-commit Redis cache sync
// for previously committed apply or rollback runs without re-executing business SQL.
func runRepriceRefundSyncRedisOnly(
	ctx context.Context,
	db *sql.DB,
	redisSync *RedisCacheSyncer,
	opts RepriceRefundOptions,
	tables RefundTableNames,
) (*RepriceRefundReport, error) {
	if redisSync == nil {
		return nil, errors.New("--sync-redis-only requires --redis-addr (or REDIS_ADDR)")
	}
	report := &RepriceRefundReport{
		Mode:    ModeSyncRedisOnly,
		RunID:   opts.RunID,
		GroupID: opts.GroupID,
		Tables:  tables,
	}

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin read-only transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := applyTxSessionSettings(ctx, tx, tables.Schema, opts.LockTimeout, opts.StatementTimeout); err != nil {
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
			SELECT run_no, group_id, status
			FROM %s
			WHERE run_id = $1
			  AND (
			      (status = 'applied' AND redis_apply_synced_at IS NULL)
			      OR (status = 'rolled_back' AND redis_rollback_synced_at IS NULL)
			  )
			ORDER BY run_no ASC`, tables.Meta),
		opts.RunID,
	)
	if err != nil {
		return nil, fmt.Errorf("query pending Redis sync runs: %w", err)
	}
	var appliedRunNos, rolledBackRunNos []int64
	for rows.Next() {
		var runNo, gid int64
		var status string
		if err := rows.Scan(&runNo, &gid, &status); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan pending Redis sync run: %w", err)
		}
		if opts.GroupID > 0 && gid != opts.GroupID {
			_ = rows.Close()
			return nil, fmt.Errorf("run_id %q belongs to group %d, not %d", opts.RunID, gid, opts.GroupID)
		}
		report.GroupID = gid
		switch status {
		case "applied":
			appliedRunNos = append(appliedRunNos, runNo)
		case "rolled_back":
			rolledBackRunNos = append(rolledBackRunNos, runNo)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	if len(appliedRunNos) == 0 && len(rolledBackRunNos) == 0 {
		report.NoOp = true
		report.Redis = RedisSyncSummary{Enabled: true}
		return report, nil
	}

	var applyUsers, rbUsers []UserBalanceDelta
	var applyKeys, rbKeys []KeyQuotaDelta
	if len(appliedRunNos) > 0 {
		if applyUsers, err = loadUserBalanceDeltas(ctx, tx, tables.Users, appliedRunNos); err != nil {
			return nil, err
		}
		if applyKeys, err = loadKeyQuotaDeltas(ctx, tx, tables.Keys, appliedRunNos); err != nil {
			return nil, err
		}
	}
	if len(rolledBackRunNos) > 0 {
		if rbUsers, err = loadUserBalanceDeltas(ctx, tx, tables.Users, rolledBackRunNos); err != nil {
			return nil, err
		}
		if rbKeys, err = loadKeyQuotaDeltas(ctx, tx, tables.Keys, rolledBackRunNos); err != nil {
			return nil, err
		}
	}
	_ = tx.Rollback()

	combined := RedisSyncSummary{Enabled: true}
	if len(appliedRunNos) > 0 {
		scope := BuildRefundRedisEventScope(opts.RunID, "apply", appliedRunNos)
		s, syncErr := redisSync.SyncRefundApply(ctx, scope, applyUsers, applyKeys)
		mergeRedisSummary(&combined, s)
		report.Redis = combined
		if syncErr != nil {
			report.RedisSyncPending = true
			return report, fmt.Errorf("resume apply Redis sync failed: %w", syncErr)
		}
		if err := markRefundRedisSynced(ctx, db, tables.Meta, "redis_apply_synced_at", appliedRunNos); err != nil {
			return report, err
		}
		report.SyncedRunNos = append(report.SyncedRunNos, appliedRunNos...)
	}
	if len(rolledBackRunNos) > 0 {
		scope := BuildRefundRedisEventScope(opts.RunID, "rollback", rolledBackRunNos)
		s, syncErr := redisSync.SyncRefundRollback(ctx, scope, rbUsers, rbKeys)
		mergeRedisSummary(&combined, s)
		report.Redis = combined
		if syncErr != nil {
			report.RedisSyncPending = true
			return report, fmt.Errorf("resume rollback Redis sync failed: %w", syncErr)
		}
		if err := markRefundRedisSynced(ctx, db, tables.Meta, "redis_rollback_synced_at", rolledBackRunNos); err != nil {
			return report, err
		}
		report.SyncedRunNos = append(report.SyncedRunNos, rolledBackRunNos...)
	}

	report.Committed = true
	return report, nil
}

func mergeRedisSummary(dst *RedisSyncSummary, src RedisSyncSummary) {
	dst.Enabled = dst.Enabled || src.Enabled
	dst.BalanceKeysAdjusted += src.BalanceKeysAdjusted
	dst.BalanceKeysAlreadyDone += src.BalanceKeysAlreadyDone
	dst.BalanceKeysMissing += src.BalanceKeysMissing
	dst.QuotaKeysDeleted += src.QuotaKeysDeleted
	dst.AuthInvalidationsSent += src.AuthInvalidationsSent
	dst.AuthCacheEntriesDeleted += src.AuthCacheEntriesDeleted
}

func hasPendingRefundRedisSync(ctx context.Context, tx *sql.Tx, metaTable, runID string) (bool, error) {
	exists, err := checkTableExists(ctx, tx, metaTable)
	if err != nil || !exists {
		return false, err
	}
	var count int64
	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			SELECT COUNT(*)::bigint
			FROM %s
			WHERE run_id = $1
			  AND (
			      (status = 'applied' AND redis_apply_synced_at IS NULL)
			      OR (status = 'rolled_back' AND redis_rollback_synced_at IS NULL)
			  )`, metaTable),
		runID,
	).Scan(&count); err != nil {
		return false, fmt.Errorf("check pending Redis sync: %w", err)
	}
	return count > 0, nil
}

func markRefundRedisSynced(ctx context.Context, db *sql.DB, metaTable, column string, runNos []int64) error {
	if column != "redis_apply_synced_at" && column != "redis_rollback_synced_at" {
		return fmt.Errorf("invalid redis sync column %q", column)
	}
	_, err := db.ExecContext(
		ctx,
		fmt.Sprintf(`UPDATE %s SET %s = NOW() WHERE run_no = ANY($1)`, metaTable, column),
		pq.Array(runNos),
	)
	return err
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
				rolled_back_at TIMESTAMPTZ NULL,
				redis_apply_synced_at TIMESTAMPTZ NULL,
				redis_rollback_synced_at TIMESTAMPTZ NULL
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
				row_refund NUMERIC(20, 8) NOT NULL,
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
				old_status TEXT NOT NULL DEFAULT '',
				new_status TEXT NOT NULL DEFAULT '',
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
				expected_new_old_rate NUMERIC(10, 4) NULL,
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

func lockAndLoadGroupRateHistory(ctx context.Context, tx *sql.Tx, rateHistoryTable string, groupID int64) ([]RateHistoryRow, error) {
	rows, err := tx.QueryContext(
		ctx,
		fmt.Sprintf(`
			SELECT id, group_id, old_rate::text, new_rate::text, changed_at
			FROM %s
			WHERE group_id = $1
			ORDER BY changed_at ASC, id ASC
			FOR UPDATE`, rateHistoryTable),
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
	rateHistoryTable string,
	backupTable string,
	runNo int64,
	plan RateHistoryCollapsePlan,
) error {
	for _, entry := range plan.Backups {
		var expectedNewOld any
		if entry.ExpectedNewOldRate != nil {
			expectedNewOld = entry.ExpectedNewOldRate.StringFixed(RatePrecision)
		}
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`
				INSERT INTO %s (
					run_no, history_id, group_id, old_rate, new_rate, changed_at, action, expected_new_old_rate
				)
				VALUES ($1, $2, $3, $4::numeric, $5::numeric, $6, $7, $8::numeric)
				ON CONFLICT (run_no, history_id) DO NOTHING`, backupTable),
			runNo,
			entry.Row.ID,
			entry.Row.GroupID,
			entry.Row.OldRate.StringFixed(RatePrecision),
			entry.Row.NewRate.StringFixed(RatePrecision),
			entry.Row.ChangedAt.UTC(),
			string(entry.Action),
			expectedNewOld,
		); err != nil {
			return fmt.Errorf("backup group_rate_history id=%d: %w", entry.Row.ID, err)
		}
	}
	for _, upd := range plan.Updates {
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`UPDATE %s SET old_rate = $2::numeric WHERE id = $1`, rateHistoryTable),
			upd.ID,
			upd.NewOldRate.StringFixed(RatePrecision),
		); err != nil {
			return fmt.Errorf("collapse group_rate_history id=%d: %w", upd.ID, err)
		}
	}
	if len(plan.DeleteIDs) > 0 {
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf(`DELETE FROM %s WHERE id = ANY($1)`, rateHistoryTable),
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
	app refundAppTables,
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
			JOIN %s u ON u.id = b.user_id
			WHERE b.run_no = $1`, tables.Users, app.users),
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
			      SELECT 1 FROM %s rc
			      WHERE rc.source_ref = b.source_ref
			        AND rc.used_by = b.user_id
			        AND rc.type = 'admin_balance'
			        AND rc.status = 'used'
			        AND rc.value = b.refund_amount
			  )`, tables.Users, app.redeemCodes),
		runNo,
	).Scan(&rec.UsersMissingRedeem); err != nil {
		return rec, fmt.Errorf("verify users_missing_redeem: %w", err)
	}

	if err := tx.QueryRowContext(
		ctx,
		fmt.Sprintf(`
			SELECT COUNT(*)::bigint
			FROM %s ul
			WHERE ul.group_id = $1
			  AND ul.rate_multiplier = $2::numeric
			  AND ul.created_at >= $3
			  AND ul.created_at < $4
			  AND ul.billing_type = 0
			  AND ul.subscription_id IS NULL
			  AND ul.team_id IS NULL
			  AND COALESCE(ul.subsite_funding_mode, '') <> 'bonus_only'
			  AND COALESCE(ul.subsite_bonus_deducted, 0) = 0
			  AND ul.actual_cost > ROUND((ul.total_cost * $5::numeric)::numeric, 10)
			  AND NOT EXISTS (
			      SELECT 1 FROM %s scl
			      WHERE scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
			        AND scl.source_ref_id = ul.request_id
			  )`, app.usageLogs, app.subsiteLedger),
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
			JOIN %s k ON k.id = b.api_key_id
			WHERE b.run_no = $1`, tables.Keys, app.apiKeys),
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
