package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// --- Plan Repository ---

type scheduledTestPlanRepository struct {
	db *sql.DB
}

func NewScheduledTestPlanRepository(db *sql.DB) service.ScheduledTestPlanRepository {
	return &scheduledTestPlanRepository{db: db}
}

func (r *scheduledTestPlanRepository) Create(ctx context.Context, plan *service.ScheduledTestPlan) (*service.ScheduledTestPlan, error) {
	config, err := json.Marshal(plan.QualityConfig)
	if err != nil {
		return nil, err
	}
	row := r.db.QueryRowContext(ctx, `
		INSERT INTO scheduled_test_plans (account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, next_run_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NOW(), NOW())
		RETURNING id, account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, quality_audit_state, last_run_at, next_run_at, created_at, updated_at
	`, plan.AccountID, plan.SubsiteID, plan.GroupID, plan.ModelID, plan.PromptText, plan.CronExpression, plan.Enabled, plan.MaxResults, plan.AutoRecover, plan.QualityCheckEnabled, plan.QualityProvider, string(config), plan.NextRunAt)
	return scanPlan(row)
}

func (r *scheduledTestPlanRepository) GetByID(ctx context.Context, id int64) (*service.ScheduledTestPlan, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT id, account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, quality_audit_state, last_run_at, next_run_at, created_at, updated_at
		FROM scheduled_test_plans WHERE id = $1
	`, id)
	return scanPlan(row)
}

func (r *scheduledTestPlanRepository) ListByAccountID(ctx context.Context, accountID int64) ([]*service.ScheduledTestPlan, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, quality_audit_state, last_run_at, next_run_at, created_at, updated_at
		FROM scheduled_test_plans WHERE account_id = $1
		ORDER BY created_at DESC, id DESC
	`, accountID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanPlans(rows)
}

func (r *scheduledTestPlanRepository) ListDue(ctx context.Context, now time.Time) ([]*service.ScheduledTestPlan, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, quality_audit_state, last_run_at, next_run_at, created_at, updated_at
		FROM scheduled_test_plans
		WHERE enabled = true AND next_run_at <= $1
		ORDER BY (subsite_id IS NOT NULL) ASC, next_run_at ASC, id ASC
		LIMIT 100
	`, now)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanPlans(rows)
}

func (r *scheduledTestPlanRepository) Update(ctx context.Context, plan *service.ScheduledTestPlan) (*service.ScheduledTestPlan, error) {
	config, err := json.Marshal(plan.QualityConfig)
	if err != nil {
		return nil, err
	}
	row := r.db.QueryRowContext(ctx, `
		UPDATE scheduled_test_plans
		SET group_id = $2, model_id = $3, prompt_text = $4, cron_expression = $5, enabled = $6, max_results = $7, auto_recover = $8, quality_check_enabled = $9, quality_provider = $10::text, quality_config = $11,
			quality_audit_state = CASE WHEN $9::boolean AND $10::text = 'chanshui' THEN quality_audit_state ELSE '{}'::jsonb END,
			next_run_at = $12, updated_at = NOW()
		WHERE id = $1
		RETURNING id, account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, quality_audit_state, last_run_at, next_run_at, created_at, updated_at
	`, plan.ID, plan.GroupID, plan.ModelID, plan.PromptText, plan.CronExpression, plan.Enabled, plan.MaxResults, plan.AutoRecover, plan.QualityCheckEnabled, plan.QualityProvider, string(config), plan.NextRunAt)
	return scanPlan(row)
}

func (r *scheduledTestPlanRepository) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM scheduled_test_plans WHERE id = $1`, id)
	return err
}

func (r *scheduledTestPlanRepository) UpdateAfterRun(ctx context.Context, id int64, lastRunAt time.Time, nextRunAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE scheduled_test_plans SET last_run_at = $2, next_run_at = $3, updated_at = NOW() WHERE id = $1
	`, id, lastRunAt, nextRunAt)
	return err
}

func (r *scheduledTestPlanRepository) CountBySubsite(ctx context.Context, subsiteID int64) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE subsite_id = $1`, subsiteID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (r *scheduledTestPlanRepository) CountEnabledQualityBySubsite(ctx context.Context, subsiteID int64) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE subsite_id = $1 AND enabled = true AND quality_check_enabled = true`, subsiteID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (r *scheduledTestPlanRepository) CountQualityByAccount(ctx context.Context, accountID int64) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE account_id = $1 AND quality_check_enabled = true`, accountID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (r *scheduledTestPlanRepository) DisablePlan(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, `UPDATE scheduled_test_plans SET enabled = false, updated_at = NOW() WHERE id = $1`, id)
	return err
}

func isScheduledTestAccountQualityUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505" && pqErr.Constraint == "uq_stp_subsite_account_quality"
}

func (r *scheduledTestPlanRepository) CreateSubsitePlanWithQuota(
	ctx context.Context,
	subsiteID int64,
	plan *service.ScheduledTestPlan,
	limits service.ScheduledTestSubsiteQuotaLimits,
) (*service.ScheduledTestPlan, error) {
	config, err := json.Marshal(plan.QualityConfig)
	if err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	lockKey := fmt.Sprintf("subsite_scheduled_test_plans:%d", subsiteID)
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return nil, err
	}

	var total int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE subsite_id = $1`, subsiteID).Scan(&total); err != nil {
		return nil, err
	}
	if total >= limits.MaxPlans {
		return nil, service.ErrSubsiteScheduledTestQuotaExceeded
	}
	if plan.QualityCheckEnabled {
		var acctQuality int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE account_id = $1 AND quality_check_enabled = true`, plan.AccountID).Scan(&acctQuality); err != nil {
			return nil, err
		}
		if acctQuality >= limits.MaxQualityPerAccount {
			return nil, service.ErrSubsiteAccountQualityPlanLimit
		}
		if plan.Enabled {
			var enabledQuality int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE subsite_id = $1 AND enabled = true AND quality_check_enabled = true`, subsiteID).Scan(&enabledQuality); err != nil {
				return nil, err
			}
			if enabledQuality >= limits.MaxEnabledQualityPlans {
				return nil, service.ErrSubsiteQualityPlanQuotaExceeded
			}
		}
	}

	row := tx.QueryRowContext(ctx, `
		INSERT INTO scheduled_test_plans (account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, next_run_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NOW(), NOW())
		RETURNING id, account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, quality_audit_state, last_run_at, next_run_at, created_at, updated_at
	`, plan.AccountID, plan.SubsiteID, plan.GroupID, plan.ModelID, plan.PromptText, plan.CronExpression, plan.Enabled, plan.MaxResults, plan.AutoRecover, plan.QualityCheckEnabled, plan.QualityProvider, string(config), plan.NextRunAt)
	saved, err := scanPlan(row)
	if err != nil {
		if isScheduledTestAccountQualityUniqueViolation(err) {
			return nil, service.ErrSubsiteAccountQualityPlanLimit
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return saved, nil
}

func (r *scheduledTestPlanRepository) UpdateSubsitePlanWithQuota(
	ctx context.Context,
	subsiteID int64,
	updated *service.ScheduledTestPlan,
	limits service.ScheduledTestSubsiteQuotaLimits,
) (*service.ScheduledTestPlan, error) {
	config, err := json.Marshal(updated.QualityConfig)
	if err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	lockKey := fmt.Sprintf("subsite_scheduled_test_plans:%d", subsiteID)
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return nil, err
	}

	var existingAccountID int64
	var existingEnabled, existingQuality bool
	if err := tx.QueryRowContext(ctx, `
		SELECT account_id, enabled, quality_check_enabled
		FROM scheduled_test_plans
		WHERE id = $1 AND subsite_id = $2
		FOR UPDATE
	`, updated.ID, subsiteID).Scan(&existingAccountID, &existingEnabled, &existingQuality); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteScheduledTestPlanNotFound
		}
		return nil, err
	}

	if !existingQuality && updated.QualityCheckEnabled {
		var acctQuality int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE account_id = $1 AND quality_check_enabled = true AND id <> $2`, existingAccountID, updated.ID).Scan(&acctQuality); err != nil {
			return nil, err
		}
		if acctQuality >= limits.MaxQualityPerAccount {
			return nil, service.ErrSubsiteAccountQualityPlanLimit
		}
	}
	if updated.Enabled && updated.QualityCheckEnabled && (!existingEnabled || !existingQuality) {
		var enabledQuality int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_test_plans WHERE subsite_id = $1 AND enabled = true AND quality_check_enabled = true AND id <> $2`, subsiteID, updated.ID).Scan(&enabledQuality); err != nil {
			return nil, err
		}
		if enabledQuality >= limits.MaxEnabledQualityPlans {
			return nil, service.ErrSubsiteQualityPlanQuotaExceeded
		}
	}

	row := tx.QueryRowContext(ctx, `
		UPDATE scheduled_test_plans
		SET group_id = $3, model_id = $4, prompt_text = $5, cron_expression = $6, enabled = $7, max_results = $8, auto_recover = $9, quality_check_enabled = $10, quality_provider = $11::text, quality_config = $12,
			quality_audit_state = CASE WHEN $10::boolean AND $11::text = 'chanshui' THEN quality_audit_state ELSE '{}'::jsonb END,
			next_run_at = $13, updated_at = NOW()
		WHERE id = $1 AND subsite_id = $2
		RETURNING id, account_id, subsite_id, group_id, model_id, prompt_text, cron_expression, enabled, max_results, auto_recover, quality_check_enabled, quality_provider, quality_config, quality_audit_state, last_run_at, next_run_at, created_at, updated_at
	`, updated.ID, subsiteID, updated.GroupID, updated.ModelID, updated.PromptText, updated.CronExpression, updated.Enabled, updated.MaxResults, updated.AutoRecover, updated.QualityCheckEnabled, updated.QualityProvider, string(config), updated.NextRunAt)
	saved, err := scanPlan(row)
	if err != nil {
		if isScheduledTestAccountQualityUniqueViolation(err) {
			return nil, service.ErrSubsiteAccountQualityPlanLimit
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return saved, nil
}

// --- Result Repository ---

type scheduledTestResultRepository struct {
	db *sql.DB
}

func NewScheduledTestResultRepository(db *sql.DB) service.ScheduledTestResultRepository {
	return &scheduledTestResultRepository{db: db}
}

func (r *scheduledTestResultRepository) Create(ctx context.Context, result *service.ScheduledTestResult) (*service.ScheduledTestResult, error) {
	row := r.db.QueryRowContext(ctx, `
		INSERT INTO scheduled_test_results (plan_id, status, response_text, error_message, latency_ms, started_at, finished_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NOW())
		RETURNING id, plan_id, status, response_text, error_message, latency_ms, started_at, finished_at, created_at
	`, result.PlanID, result.Status, result.ResponseText, result.ErrorMessage, result.LatencyMs, result.StartedAt, result.FinishedAt)

	out := &service.ScheduledTestResult{}
	if err := row.Scan(
		&out.ID, &out.PlanID, &out.Status, &out.ResponseText, &out.ErrorMessage,
		&out.LatencyMs, &out.StartedAt, &out.FinishedAt, &out.CreatedAt,
	); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *scheduledTestResultRepository) ListByPlanID(ctx context.Context, planID int64, limit int) ([]*service.ScheduledTestResult, error) {
	return r.ListByPlanIDAfter(ctx, planID, limit, 0)
}

func (r *scheduledTestResultRepository) ListByPlanIDAfter(ctx context.Context, planID int64, limit int, afterID int64) ([]*service.ScheduledTestResult, error) {
	filter := ""
	args := []any{planID, limit}
	if afterID > 0 {
		filter = " AND id > $3"
		args = append(args, afterID)
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, plan_id, status, response_text, error_message, latency_ms, started_at, finished_at, created_at
		FROM scheduled_test_results
		WHERE plan_id = $1`+filter+`
		ORDER BY created_at DESC, id DESC
		LIMIT $2
	`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var results []*service.ScheduledTestResult
	for rows.Next() {
		r := &service.ScheduledTestResult{}
		if err := rows.Scan(
			&r.ID, &r.PlanID, &r.Status, &r.ResponseText, &r.ErrorMessage,
			&r.LatencyMs, &r.StartedAt, &r.FinishedAt, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

func (r *scheduledTestResultRepository) PruneOldResults(ctx context.Context, planID int64, keepCount int) error {
	_, err := r.db.ExecContext(ctx, `
		DELETE FROM scheduled_test_results
		WHERE id IN (
			SELECT id FROM (
				SELECT id, ROW_NUMBER() OVER (PARTITION BY plan_id ORDER BY created_at DESC, id DESC) AS rn
				FROM scheduled_test_results
				WHERE plan_id = $1
			) ranked
			WHERE rn > $2
		)
	`, planID, keepCount)
	return err
}

// --- scan helpers ---

type scannable interface {
	Scan(dest ...any) error
}

func scanPlan(row scannable) (*service.ScheduledTestPlan, error) {
	p := &service.ScheduledTestPlan{}
	var subsiteID, groupID sql.NullInt64
	var config, audit []byte
	if err := row.Scan(
		&p.ID, &p.AccountID, &subsiteID, &groupID, &p.ModelID, &p.PromptText, &p.CronExpression, &p.Enabled, &p.MaxResults, &p.AutoRecover, &p.QualityCheckEnabled, &p.QualityProvider, &config, &audit,
		&p.LastRunAt, &p.NextRunAt, &p.CreatedAt, &p.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		p.SubsiteID = &v
	}
	if groupID.Valid {
		v := groupID.Int64
		p.GroupID = &v
	}
	if err := json.Unmarshal(config, &p.QualityConfig); err != nil {
		return nil, err
	}
	var state service.ChanshuiAuditState
	if err := json.Unmarshal(audit, &state); err != nil {
		return nil, err
	}
	if state.ID != "" || state.Status == "submitting" {
		p.ActiveAudit = &service.ChanshuiAuditView{ID: state.ID, Status: state.Status, StartedAt: state.StartedAt, ExpiresAt: state.ExpiresAt}
	}
	return p, nil
}

func scanPlans(rows *sql.Rows) ([]*service.ScheduledTestPlan, error) {
	var plans []*service.ScheduledTestPlan
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}
