package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ApplyUpstreamRateGuardPause stops scheduling an active account and records
// the server-owned upstream_rate_guard_pause metadata atomically alongside the
// scheduler outbox event.
//
// Invariants:
//   - Participates in any outer caller transaction via accountTransactionScope
//     (avoiding self-deadlocks with scopedAdminTransaction).
//   - Never attaches a rate-guard pause to an already-unschedulable account
//     that has no automated pause ownership (e.g., DuplicateAccount review hold
//     or manual-off #873), so later rate recovery cannot accidentally enable it.
//   - Advances account_updated_at on matching local_reasoning_owners,
//     local_quality_group_owners, and oauth_admission_leases (strictly disjoint
//     from the 303_oauth_admission.sql idle-lease trigger) without laundering
//     any previously fenced owner.
func (r *accountRepository) ApplyUpstreamRateGuardPause(ctx context.Context, accountID int64, pause map[string]any) (bool, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ApplyUpstreamRateGuardPause(ctx, accountID, pause)
	}
	if accountID <= 0 || len(pause) == 0 {
		return false, nil
	}
	if r.sql == nil {
		return false, errors.New("account repository SQL executor not configured")
	}
	payload, err := json.Marshal(pause)
	if err != nil {
		return false, err
	}
	const query = `WITH prior_stamp AS MATERIALIZED (
		SELECT id, updated_at AS previous_updated_at, schedulable AS previous_schedulable
		FROM accounts
		WHERE id = $1
		FOR UPDATE
	), changed AS (
		UPDATE accounts
		SET schedulable = FALSE,
			extra = jsonb_set(COALESCE(extra, '{}'::jsonb), '{` + accounttimer.RateGuardPauseExtraKey + `}', $2::jsonb, true),
			updated_at = clock_timestamp()
		FROM prior_stamp stamp
		WHERE accounts.id = stamp.id
			AND deleted_at IS NULL
			AND status = 'active'
			AND NOT ` + accountManualOffSQL + `
			AND (
				schedulable IS TRUE
				OR ` + accountRateGuardPauseSQL + `
				OR (jsonb_typeof(extra->'chanshui_quality_pauses') = 'object' AND extra->'chanshui_quality_pauses' <> '{}'::jsonb)
				OR (jsonb_typeof(extra->'local_reasoning_quality_pauses') = 'object' AND extra->'local_reasoning_quality_pauses' <> '{}'::jsonb)
				OR COALESCE(NULLIF(extra->'oauth_admission_pause'->>'token', '') IS NOT NULL, FALSE)
			)
			AND (
				schedulable IS TRUE
				OR COALESCE(extra -> '` + accounttimer.RateGuardPauseExtraKey + `', 'null'::jsonb) IS DISTINCT FROM $2::jsonb
			)
		RETURNING accounts.id, accounts.updated_at, accounts.schedulable
	), local_owners AS (
		UPDATE local_reasoning_owners o
		SET account_updated_at = c.updated_at
		FROM changed c, prior_stamp stamp
		WHERE o.account_id = c.id AND stamp.id = c.id AND o.account_updated_at = stamp.previous_updated_at
	), group_owners AS (
		UPDATE local_quality_group_owners o
		SET account_updated_at = c.updated_at
		FROM changed c, prior_stamp stamp
		WHERE o.account_id = c.id AND stamp.id = c.id AND o.account_updated_at = stamp.previous_updated_at
	), admission_owners AS (
		UPDATE oauth_admission_leases o
		SET account_updated_at = c.updated_at
		FROM changed c, prior_stamp stamp
		WHERE o.account_id = c.id
			AND stamp.id = c.id
			AND o.account_updated_at = stamp.previous_updated_at
			AND (o.lease <> '' OR stamp.previous_schedulable IS DISTINCT FROM c.schedulable)
	)
	INSERT INTO scheduler_outbox(event_type, account_id, group_id, payload)
	SELECT $3, id, NULL, NULL FROM changed`

	result, err := r.sql.ExecContext(ctx, query, accountID, string(payload), service.SchedulerOutboxEventAccountChanged)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows > 0 {
		if dbent.TxFromContext(ctx) == nil {
			refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			r.syncSchedulerAccountSnapshot(refreshCtx, accountID)
		}
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	}
	return rows > 0, nil
}

// ClearUpstreamRateGuardPause removes the upstream_rate_guard_pause marker and,
// when autoResume is true, re-enables scheduling ONLY if no manual-off (#873),
// quality, admission, or expiry pause holds.
//
// When expectedUpdatedAt is non-zero, the update is fenced on accounts.updated_at
// matching expectedUpdatedAt so a stale periodic snapshot cannot clear a newer
// violation pause or resume a concurrently updated account.
func (r *accountRepository) ClearUpstreamRateGuardPause(ctx context.Context, accountID int64, autoResume bool, expectedUpdatedAt time.Time) (bool, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ClearUpstreamRateGuardPause(ctx, accountID, autoResume, expectedUpdatedAt)
	}
	if accountID <= 0 {
		return false, nil
	}
	if r.sql == nil {
		return false, errors.New("account repository SQL executor not configured")
	}
	checkUpdatedAt := !expectedUpdatedAt.IsZero()
	const query = `WITH prior_stamp AS MATERIALIZED (
		SELECT id, updated_at AS previous_updated_at, schedulable AS previous_schedulable
		FROM accounts
		WHERE id = $1
		FOR UPDATE
	), changed AS (
		UPDATE accounts
		SET extra = ` + "(COALESCE(extra, '{}'::jsonb) - '" + accounttimer.RateGuardPauseExtraKey + "')" + `,
			schedulable = CASE
				WHEN $2::boolean IS TRUE
					AND status = 'active'
					AND NOT ` + accountManualOffSQL + `
					AND (extra->'chanshui_quality_pauses' IS NULL OR extra->'chanshui_quality_pauses' = '{}'::jsonb)
					AND (extra->'local_reasoning_quality_pauses' IS NULL OR extra->'local_reasoning_quality_pauses' = '{}'::jsonb)
					AND COALESCE(NULLIF(extra->'oauth_admission_pause'->>'token', '') IS NULL, TRUE)
					AND NOT (COALESCE(temp_unschedulable_reason, '') LIKE 'scheduled_quality_check:%' AND temp_unschedulable_until IS NULL)
					AND (auto_pause_on_expired IS NOT TRUE OR expires_at IS NULL OR expires_at > NOW())
				THEN TRUE
				ELSE schedulable
			END,
			updated_at = clock_timestamp()
		FROM prior_stamp stamp
		WHERE accounts.id = stamp.id
			AND deleted_at IS NULL
			AND (NOT $4::boolean OR accounts.updated_at = $5)
			AND ` + accountRateGuardPauseSQL + `
		RETURNING accounts.id, accounts.updated_at, accounts.schedulable
	), local_owners AS (
		UPDATE local_reasoning_owners o
		SET account_updated_at = c.updated_at
		FROM changed c, prior_stamp stamp
		WHERE o.account_id = c.id AND stamp.id = c.id AND o.account_updated_at = stamp.previous_updated_at
	), group_owners AS (
		UPDATE local_quality_group_owners o
		SET account_updated_at = c.updated_at
		FROM changed c, prior_stamp stamp
		WHERE o.account_id = c.id AND stamp.id = c.id AND o.account_updated_at = stamp.previous_updated_at
	), admission_owners AS (
		UPDATE oauth_admission_leases o
		SET account_updated_at = c.updated_at
		FROM changed c, prior_stamp stamp
		WHERE o.account_id = c.id
			AND stamp.id = c.id
			AND o.account_updated_at = stamp.previous_updated_at
			AND (o.lease <> '' OR stamp.previous_schedulable IS DISTINCT FROM c.schedulable)
	)
	INSERT INTO scheduler_outbox(event_type, account_id, group_id, payload)
	SELECT $3, id, NULL, NULL FROM changed`

	result, err := r.sql.ExecContext(ctx, query, accountID, autoResume, service.SchedulerOutboxEventAccountChanged, checkUpdatedAt, expectedUpdatedAt)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows > 0 {
		if dbent.TxFromContext(ctx) == nil {
			refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			r.syncSchedulerAccountSnapshot(refreshCtx, accountID)
		}
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	}
	return rows > 0, nil
}

// ListUpstreamRateGuardAccounts returns one keyset-paginated batch (id > afterID)
// of active accounts that have opted into upstream_rate_guard or still carry an
// upstream_rate_guard_pause marker.
func (r *accountRepository) ListUpstreamRateGuardAccounts(ctx context.Context, afterID int64, limit int) ([]service.Account, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ListUpstreamRateGuardAccounts(ctx, afterID, limit)
	}
	if limit <= 0 {
		return []service.Account{}, nil
	}
	if r.sql == nil {
		return nil, errors.New("account repository SQL executor not configured")
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT id
		FROM accounts
		WHERE deleted_at IS NULL
			AND status = 'active'
			AND id > $1
			AND (
				extra #>> '{upstream_rate_guard,enabled}' = 'true'
				OR `+accountRateGuardPauseSQL+`
			)
		ORDER BY id ASC
		LIMIT $2
	`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ids := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []service.Account{}, nil
	}

	loaded, err := r.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	accounts := make([]service.Account, 0, len(loaded))
	for _, account := range loaded {
		if account == nil {
			continue
		}
		accounts = append(accounts, *account)
	}
	return accounts, nil
}

// ListUpstreamRateGuardAccountIDsByGroupID returns one keyset-paginated batch
// (a.id > afterID) of active account IDs bound to groupID that have
// upstream_rate_guard enabled or an active rate-guard pause marker.
func (r *accountRepository) ListUpstreamRateGuardAccountIDsByGroupID(ctx context.Context, groupID int64, afterID int64, limit int) ([]int64, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ListUpstreamRateGuardAccountIDsByGroupID(ctx, groupID, afterID, limit)
	}
	if groupID <= 0 || limit <= 0 {
		return []int64{}, nil
	}
	if r.sql == nil {
		return nil, errors.New("account repository SQL executor not configured")
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT a.id
		FROM accounts a
		INNER JOIN account_groups ag ON ag.account_id = a.id
		WHERE ag.group_id = $1
			AND a.id > $2
			AND a.deleted_at IS NULL
			AND a.status = 'active'
			AND (
				a.extra #>> '{upstream_rate_guard,enabled}' = 'true'
				OR COALESCE(jsonb_typeof(a.extra->'`+accounttimer.RateGuardPauseExtraKey+`')='object', FALSE)
			)
		ORDER BY a.id ASC
		LIMIT $3
	`, groupID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ids := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}
