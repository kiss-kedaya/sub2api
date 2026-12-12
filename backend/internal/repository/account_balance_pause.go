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

// ApplyUpstreamBalancePause stops scheduling an active account (NEVER modifying
// status='active') and records the server-owned upstream_balance_pause marker
// atomically alongside the scheduler outbox event.
//
// Invariants:
//   - Keeps status='active' so ListDueUpstreamBillingProbeAccounts continues
//     probing for balance recovery and stays decoupled from manual disable.
//   - Fences on accounts.updated_at (when non-zero), credentials CAS match, and
//     extra.upstream_balance_alert.auto_pause_enabled = true.
//   - Respects accounttimer.ManualOffSQL and refuses to attach onto an already
//     unschedulable account that has no automated pause ownership.
//   - Advances account_updated_at on matching local_reasoning_owners,
//     local_quality_group_owners, and oauth_admission_leases.
func (r *accountRepository) ApplyUpstreamBalancePause(
	ctx context.Context,
	account *service.Account,
	pause map[string]any,
	expectedUpdatedAt time.Time,
) (bool, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ApplyUpstreamBalancePause(ctx, account, pause, expectedUpdatedAt)
	}
	if account == nil || account.ID <= 0 || len(pause) == 0 {
		return false, nil
	}
	if r.sql == nil {
		return false, errors.New("account repository SQL executor not configured")
	}
	payload, err := json.Marshal(pause)
	if err != nil {
		return false, err
	}
	credentials, err := credentialsCASParam(account.Credentials)
	if err != nil {
		return false, err
	}
	checkUpdatedAt := !expectedUpdatedAt.IsZero()
	query := `WITH prior_stamp AS MATERIALIZED (
		SELECT id, updated_at AS previous_updated_at
		FROM accounts
		WHERE id = $1
		FOR UPDATE
	), changed AS (
		UPDATE accounts
		SET schedulable = FALSE,
			extra = jsonb_set(COALESCE(extra, '{}'::jsonb), '{` + accounttimer.BalancePauseExtraKey + `}', $2::jsonb, true),
			updated_at = clock_timestamp()
		FROM prior_stamp stamp
		WHERE accounts.id = stamp.id
			AND deleted_at IS NULL
			AND status = 'active'
			AND platform = $6
			AND type = $7
			AND credentials = ` + credentialsCASMatchSQL("credentials", "$8") + `
			AND extra #>> '{` + service.UpstreamBalanceAlertExtraKey + `,auto_pause_enabled}' = 'true'
			AND (NOT $4::boolean OR accounts.updated_at = $5)
			AND NOT ` + accountManualOffSQL + `
			AND (
				schedulable IS TRUE
				OR ` + accountBalancePauseSQL + `
				OR ` + accountRateGuardPauseSQL + `
				OR (jsonb_typeof(extra->'chanshui_quality_pauses') = 'object' AND extra->'chanshui_quality_pauses' <> '{}'::jsonb)
				OR (jsonb_typeof(extra->'local_reasoning_quality_pauses') = 'object' AND extra->'local_reasoning_quality_pauses' <> '{}'::jsonb)
				OR COALESCE(NULLIF(extra->'oauth_admission_pause'->>'token', '') IS NOT NULL, FALSE)
			)
			AND (
				schedulable IS TRUE
				OR COALESCE(extra -> '` + accounttimer.BalancePauseExtraKey + `', 'null'::jsonb) IS DISTINCT FROM $2::jsonb
			)
		RETURNING accounts.id, accounts.updated_at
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
	)
	INSERT INTO scheduler_outbox(event_type, account_id, group_id, payload)
	SELECT $3, id, NULL, NULL FROM changed`

	result, err := r.sql.ExecContext(
		ctx,
		query,
		account.ID,
		string(payload),
		service.SchedulerOutboxEventAccountChanged,
		checkUpdatedAt,
		expectedUpdatedAt,
		account.Platform,
		account.Type,
		string(credentials),
	)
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
			r.syncSchedulerAccountSnapshot(refreshCtx, account.ID)
		}
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	}
	return rows > 0, nil
}

// ClearUpstreamBalancePause removes the upstream_balance_pause marker and, when
// autoResume is true, re-enables scheduling ONLY if no manual-off, rate-guard,
// quality, admission, or expiry pause holds.
func (r *accountRepository) ClearUpstreamBalancePause(
	ctx context.Context,
	accountID int64,
	autoResume bool,
	expectedUpdatedAt time.Time,
) (bool, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ClearUpstreamBalancePause(ctx, accountID, autoResume, expectedUpdatedAt)
	}
	if accountID <= 0 {
		return false, nil
	}
	if r.sql == nil {
		return false, errors.New("account repository SQL executor not configured")
	}
	checkUpdatedAt := !expectedUpdatedAt.IsZero()
	query := `WITH prior_stamp AS MATERIALIZED (
		SELECT id, updated_at AS previous_updated_at
		FROM accounts
		WHERE id = $1
		FOR UPDATE
	), changed AS (
		UPDATE accounts
		SET extra = ` + accounttimer.BalancePauseClearExpr("extra") + `,
			schedulable = CASE
				WHEN $2::boolean IS TRUE
					AND status = 'active'
					AND NOT ` + accountManualOffSQL + `
					AND NOT ` + accountRateGuardPauseSQL + `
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
			AND ` + accountBalancePauseSQL + `
		RETURNING accounts.id, accounts.updated_at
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
