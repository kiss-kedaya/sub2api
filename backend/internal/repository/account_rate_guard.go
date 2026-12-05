package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ApplyUpstreamRateGuardPause stops scheduling an active account and records
// the server-owned upstream_rate_guard_pause metadata atomically alongside the
// scheduler outbox event. It never modifies schedulable_manual_off (#873).
func (r *accountRepository) ApplyUpstreamRateGuardPause(ctx context.Context, accountID int64, pause map[string]any) (bool, error) {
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
	const query = `WITH changed AS (
		UPDATE accounts
		SET schedulable = FALSE,
			extra = jsonb_set(COALESCE(extra, '{}'::jsonb), '{` + accounttimer.RateGuardPauseExtraKey + `}', $2::jsonb, true),
			updated_at = NOW()
		WHERE id = $1
			AND deleted_at IS NULL
			AND status = 'active'
			AND (
				schedulable IS TRUE
				OR COALESCE(extra -> '` + accounttimer.RateGuardPauseExtraKey + `', 'null'::jsonb) IS DISTINCT FROM $2::jsonb
			)
		RETURNING id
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
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		r.syncSchedulerAccountSnapshot(refreshCtx, accountID)
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	}
	return rows > 0, nil
}

// ClearUpstreamRateGuardPause removes the upstream_rate_guard_pause marker and,
// when autoResume is true, re-enables scheduling ONLY if no manual-off (#873),
// quality, admission, or expiry pause holds.
func (r *accountRepository) ClearUpstreamRateGuardPause(ctx context.Context, accountID int64, autoResume bool) (bool, error) {
	if accountID <= 0 {
		return false, nil
	}
	if r.sql == nil {
		return false, errors.New("account repository SQL executor not configured")
	}
	const query = `WITH changed AS (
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
			updated_at = NOW()
		WHERE id = $1
			AND deleted_at IS NULL
			AND ` + accountRateGuardPauseSQL + `
		RETURNING id
	)
	INSERT INTO scheduler_outbox(event_type, account_id, group_id, payload)
	SELECT $3, id, NULL, NULL FROM changed`

	result, err := r.sql.ExecContext(ctx, query, accountID, autoResume, service.SchedulerOutboxEventAccountChanged)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows > 0 {
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		r.syncSchedulerAccountSnapshot(refreshCtx, accountID)
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	}
	return rows > 0, nil
}

// ListUpstreamRateGuardAccounts returns bounded active accounts that have opted
// into upstream_rate_guard or still carry an upstream_rate_guard_pause marker.
func (r *accountRepository) ListUpstreamRateGuardAccounts(ctx context.Context, limit int) ([]service.Account, error) {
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
			AND (
				extra #>> '{upstream_rate_guard,enabled}' = 'true'
				OR `+accountRateGuardPauseSQL+`
			)
		ORDER BY id ASC
		LIMIT $1
	`, limit)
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

// ListUpstreamRateGuardAccountIDsByGroupID returns bounded IDs of active
// accounts bound to groupID that have upstream_rate_guard enabled or an active
// rate-guard pause marker.
func (r *accountRepository) ListUpstreamRateGuardAccountIDsByGroupID(ctx context.Context, groupID int64, limit int) ([]int64, error) {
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
			AND a.deleted_at IS NULL
			AND a.status = 'active'
			AND (
				a.extra #>> '{upstream_rate_guard,enabled}' = 'true'
				OR COALESCE(jsonb_typeof(a.extra->'`+accounttimer.RateGuardPauseExtraKey+`')='object', FALSE)
			)
		ORDER BY a.id ASC
		LIMIT $2
	`, groupID, limit)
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
