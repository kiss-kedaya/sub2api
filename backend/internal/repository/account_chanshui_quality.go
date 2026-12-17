package repository

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// These per-plan ownership markers are independent of temporary rate limits,
// overload flags and status. Multiple failing plans must each pass before the
// account can resume. State and scheduler outbox commit in one SQL statement.
func (r *accountRepository) ApplyChanshuiQualityState(ctx context.Context, accountID, planID int64, planUpdatedAt time.Time, paused bool) (bool, error) {
	const owners = `CASE WHEN jsonb_typeof(extra->'chanshui_quality_pauses')='object' THEN extra->'chanshui_quality_pauses' ELSE '{}'::jsonb END`
	query := ""
	// Carry forward only ownership stamps that still matched before this
	// automated edit. A prior manual edit must never be laundered into ownership.
	const priorStamp = `WITH prior_stamp AS MATERIALIZED (SELECT id,updated_at AS previous_updated_at FROM accounts WHERE id=$1 FOR UPDATE), changed AS (`
	const currentPlan = ` AND EXISTS (SELECT 1 FROM scheduled_test_plans p WHERE p.id=$2::bigint AND p.account_id=$1
 AND p.enabled=TRUE AND p.quality_check_enabled=TRUE AND p.quality_provider IN ('chanshui','probe') AND p.updated_at=$4)`
	if paused {
		query = priorStamp + `
   UPDATE accounts SET schedulable=FALSE,
    extra=jsonb_set(COALESCE(extra,'{}'::jsonb),'{chanshui_quality_pauses}',(` + owners + `) || jsonb_build_object($2::bigint::text,true)),
    updated_at=NOW()
   FROM prior_stamp stamp WHERE accounts.id=stamp.id AND deleted_at IS NULL AND status='active'
    AND (schedulable IS TRUE OR (` + owners + `)<>'{}'::jsonb)
    AND NOT ((` + owners + `) ? $2::bigint::text)` + currentPlan + `
   RETURNING accounts.id,accounts.updated_at
  )
  INSERT INTO scheduler_outbox(event_type,account_id,group_id,payload) SELECT $3,id,NULL,NULL FROM changed`
	} else {
		remaining := `((` + owners + `) - $2::bigint::text)`
		query = priorStamp + `
   UPDATE accounts SET
    schedulable=CASE WHEN ` + remaining + `='{}'::jsonb
      AND NOT (COALESCE(temp_unschedulable_reason,'') LIKE 'scheduled_quality_check:%' AND temp_unschedulable_until IS NULL)
      AND NOT ` + accountRateGuardPauseSQL + `
      AND NOT ` + accountBalancePauseSQL + `
      AND NOT ` + accountManualOffSQL + `
      THEN TRUE ELSE schedulable END,
    extra=CASE WHEN ` + remaining + `='{}'::jsonb THEN COALESCE(extra,'{}'::jsonb)-'chanshui_quality_pauses'
      ELSE jsonb_set(COALESCE(extra,'{}'::jsonb),'{chanshui_quality_pauses}',` + remaining + `) END,
    updated_at=NOW()
   FROM prior_stamp stamp WHERE accounts.id=stamp.id AND deleted_at IS NULL AND status='active' AND schedulable IS FALSE
    AND (auto_pause_on_expired IS NOT TRUE OR expires_at IS NULL OR expires_at>NOW())
    AND ((` + owners + `) ? $2::bigint::text)` + currentPlan + `
   RETURNING accounts.id,accounts.updated_at
  )
  INSERT INTO scheduler_outbox(event_type,account_id,group_id,payload) SELECT $3,id,NULL,NULL FROM changed`
	}
	result, err := r.sql.ExecContext(ctx, query, accountID, planID, service.SchedulerOutboxEventAccountChanged, planUpdatedAt)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows > 0 {
		r.notifyChanshuiQualityStateChanged(ctx, accountID)
	}
	return rows > 0, nil
}

// ReleaseChanshuiQualityPauseForPlan removes a single plan's quality-pause
// ownership marker (for example when the plan is deleted, disabled, or turned
// off from quality-check mode) and restores schedulable only when no other
// quality pause owners or unrelated suspension guards remain.
func (r *accountRepository) ReleaseChanshuiQualityPauseForPlan(ctx context.Context, accountID, planID int64) (bool, error) {
	const owners = `CASE WHEN jsonb_typeof(extra->'chanshui_quality_pauses')='object' THEN extra->'chanshui_quality_pauses' ELSE '{}'::jsonb END`
	const priorStamp = `WITH prior_stamp AS MATERIALIZED (SELECT id,updated_at AS previous_updated_at FROM accounts WHERE id=$1 FOR UPDATE), changed AS (`
	remaining := `((` + owners + `) - $2::bigint::text)`
	query := priorStamp + `
   UPDATE accounts SET
    schedulable=CASE WHEN ` + remaining + `='{}'::jsonb
      AND status='active'
      AND (auto_pause_on_expired IS NOT TRUE OR expires_at IS NULL OR expires_at>NOW())
      AND NOT (COALESCE(temp_unschedulable_reason,'') LIKE 'scheduled_quality_check:%' AND temp_unschedulable_until IS NULL)
      AND NOT ` + accountRateGuardPauseSQL + `
      AND NOT ` + accountBalancePauseSQL + `
      AND NOT ` + accountManualOffSQL + `
      THEN TRUE ELSE schedulable END,
    extra=CASE WHEN ` + remaining + `='{}'::jsonb THEN COALESCE(extra,'{}'::jsonb)-'chanshui_quality_pauses'
      ELSE jsonb_set(COALESCE(extra,'{}'::jsonb),'{chanshui_quality_pauses}',` + remaining + `) END,
    updated_at=NOW()
   FROM prior_stamp stamp WHERE accounts.id=stamp.id AND deleted_at IS NULL
    AND ((` + owners + `) ? $2::bigint::text)
   RETURNING accounts.id,accounts.updated_at
  )
  INSERT INTO scheduler_outbox(event_type,account_id,group_id,payload) SELECT $3,id,NULL,NULL FROM changed`
	result, err := r.sql.ExecContext(ctx, query, accountID, planID, service.SchedulerOutboxEventAccountChanged)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows > 0 {
		r.notifyChanshuiQualityStateChanged(ctx, accountID)
	}
	return rows > 0, nil
}

// ClearChanshuiQualityPausesForAccount clears all quality-pause ownership
// markers on an account (optionally scoped to subsiteID for tenant defense-in-depth)
// and restores schedulable only when no unrelated suspension guards remain.
func (r *accountRepository) ClearChanshuiQualityPausesForAccount(ctx context.Context, accountID int64, subsiteID *int64) (bool, error) {
	const owners = `CASE WHEN jsonb_typeof(extra->'chanshui_quality_pauses')='object' THEN extra->'chanshui_quality_pauses' ELSE '{}'::jsonb END`
	const priorStamp = `WITH prior_stamp AS MATERIALIZED (SELECT id,updated_at AS previous_updated_at FROM accounts WHERE id=$1 FOR UPDATE), changed AS (`
	tenantClause := ""
	args := []any{accountID, service.SchedulerOutboxEventAccountChanged}
	if subsiteID != nil {
		tenantClause = ` AND subsite_id=$3`
		args = append(args, *subsiteID)
	}
	query := priorStamp + `
   UPDATE accounts SET
    schedulable=CASE WHEN status='active'
      AND (auto_pause_on_expired IS NOT TRUE OR expires_at IS NULL OR expires_at>NOW())
      AND NOT (COALESCE(temp_unschedulable_reason,'') LIKE 'scheduled_quality_check:%' AND temp_unschedulable_until IS NULL)
      AND NOT ` + accountRateGuardPauseSQL + `
      AND NOT ` + accountBalancePauseSQL + `
      AND NOT ` + accountManualOffSQL + `
      THEN TRUE ELSE schedulable END,
    extra=COALESCE(extra,'{}'::jsonb)-'chanshui_quality_pauses',
    updated_at=NOW()
   FROM prior_stamp stamp WHERE accounts.id=stamp.id AND deleted_at IS NULL` + tenantClause + `
    AND (` + owners + `)<>'{}'::jsonb
   RETURNING accounts.id,accounts.updated_at
  )
  INSERT INTO scheduler_outbox(event_type,account_id,group_id,payload) SELECT $2,id,NULL,NULL FROM changed`
	result, err := r.sql.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rows > 0 {
		r.notifyChanshuiQualityStateChanged(ctx, accountID)
	}
	return rows > 0, nil
}

func (r *accountRepository) notifyChanshuiQualityStateChanged(ctx context.Context, accountID int64) {
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	r.syncSchedulerAccountSnapshot(refreshCtx, accountID)
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
}
