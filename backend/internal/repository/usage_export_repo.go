package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var _ service.UsageExportRepository = (*usageExportRepository)(nil)

type usageExportRepository struct {
	db *sql.DB
}

// NewUsageExportRepository creates a SQL-backed repository for async usage export jobs.
func NewUsageExportRepository(sqlDB *sql.DB) service.UsageExportRepository {
	return &usageExportRepository{db: sqlDB}
}

func (r *usageExportRepository) CreateJobWithActiveCap(ctx context.Context, job *service.UsageExportJob, maxActive int) error {
	if r == nil || r.db == nil {
		return service.ErrUsageExportServiceUnavailable
	}
	filtersJSON, err := json.Marshal(job.Filters)
	if err != nil {
		return fmt.Errorf("marshal usage export filters: %w", err)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin usage export create tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Serialize per-(scope, actor) active-cap checks with an advisory xact lock
	// so two concurrent POSTs cannot bypass the per-user concurrency limit.
	lockKey := int64(0x75657870) ^ (job.ActorUserID << 2)
	if job.Scope == service.UsageExportScopeAdmin {
		lockKey |= 1
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		return fmt.Errorf("lock usage export actor: %w", err)
	}

	if maxActive > 0 {
		var activeCount int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*)
			  FROM usage_export_jobs
			 WHERE scope = $1
			   AND actor_user_id = $2
			   AND status IN ('pending', 'running')
		`, job.Scope, job.ActorUserID).Scan(&activeCount); err != nil {
			return fmt.Errorf("count active usage export jobs: %w", err)
		}
		if activeCount >= maxActive {
			return service.ErrUsageExportTaskLimitReached
		}
	}

	var subsiteID sql.NullInt64
	if job.SubsiteID != nil && *job.SubsiteID > 0 {
		subsiteID = sql.NullInt64{Int64: *job.SubsiteID, Valid: true}
	}
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO usage_export_jobs (
			scope, actor_user_id, subsite_id, format, locale, status,
			filters_json, file_name, content_type
		) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)
		RETURNING id, created_at, updated_at
	`,
		job.Scope, job.ActorUserID, subsiteID, job.Format, job.Locale, job.Status,
		string(filtersJSON), job.FileName, job.ContentType,
	).Scan(&job.ID, &job.CreatedAt, &job.UpdatedAt); err != nil {
		return fmt.Errorf("insert usage export job: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit usage export create tx: %w", err)
	}
	return nil
}

func (r *usageExportRepository) ListJobsByActor(ctx context.Context, scope string, actorUserID int64, limit int, excludeTeamJobs bool) ([]service.UsageExportJob, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrUsageExportServiceUnavailable
	}
	teamPredicate := ""
	if excludeTeamJobs {
		teamPredicate = `
		   AND (filters_json->>'team_id' IS NULL OR filters_json->>'team_id' IN ('', '0'))`
	}

	// Query active jobs first via the active-status index, then fill remaining
	// slots with recent terminal jobs via (scope, actor_user_id, created_at DESC, id DESC)
	// so polling never scans or sorts an actor's entire export history.
	activeQuery := `
		SELECT id, scope, actor_user_id, subsite_id, format, locale, status,
		       filters_json, total_rows, processed_rows, truncated,
		       file_name, content_type, file_size_bytes, COALESCE(error_message, ''),
		       started_at, finished_at, expires_at, created_at, updated_at
		  FROM usage_export_jobs
		 WHERE scope = $1
		   AND actor_user_id = $2
		   AND status IN ('pending', 'running')` + teamPredicate + `
		 ORDER BY created_at DESC, id DESC
		 LIMIT $3`

	out := make([]service.UsageExportJob, 0, limit)
	if err := r.queryJobsInto(ctx, &out, activeQuery, scope, actorUserID, limit); err != nil {
		return nil, fmt.Errorf("list active usage export jobs: %w", err)
	}
	remaining := limit - len(out)
	if remaining <= 0 {
		return out, nil
	}

	terminalQuery := `
		SELECT id, scope, actor_user_id, subsite_id, format, locale, status,
		       filters_json, total_rows, processed_rows, truncated,
		       file_name, content_type, file_size_bytes, COALESCE(error_message, ''),
		       started_at, finished_at, expires_at, created_at, updated_at
		  FROM usage_export_jobs
		 WHERE scope = $1
		   AND actor_user_id = $2
		   AND status NOT IN ('pending', 'running')` + teamPredicate + `
		 ORDER BY created_at DESC, id DESC
		 LIMIT $3`
	if err := r.queryJobsInto(ctx, &out, terminalQuery, scope, actorUserID, remaining); err != nil {
		return nil, fmt.Errorf("list recent usage export jobs: %w", err)
	}
	return out, nil
}

func (r *usageExportRepository) queryJobsInto(ctx context.Context, out *[]service.UsageExportJob, query string, scope string, actorUserID int64, limit int) error {
	rows, err := r.db.QueryContext(ctx, query, scope, actorUserID, limit)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		job, scanErr := scanUsageExportJob(rows)
		if scanErr != nil {
			return scanErr
		}
		*out = append(*out, job)
	}
	return rows.Err()
}

func (r *usageExportRepository) GetJobByIDForActor(ctx context.Context, id int64, scope string, actorUserID int64) (*service.UsageExportJob, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrUsageExportServiceUnavailable
	}
	row := r.db.QueryRowContext(ctx, `
		SELECT id, scope, actor_user_id, subsite_id, format, locale, status,
		       filters_json, total_rows, processed_rows, truncated,
		       file_name, content_type, file_size_bytes, COALESCE(error_message, ''),
		       started_at, finished_at, expires_at, created_at, updated_at
		  FROM usage_export_jobs
		 WHERE id = $1
		   AND scope = $2
		   AND actor_user_id = $3
	`, id, scope, actorUserID)
	job, err := scanUsageExportJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUsageExportNotFound
		}
		return nil, fmt.Errorf("get usage export job: %w", err)
	}
	return &job, nil
}

func (r *usageExportRepository) GetJobFileForActor(ctx context.Context, id int64, scope string, actorUserID int64) (*service.UsageExportJobFile, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrUsageExportServiceUnavailable
	}
	job, err := r.GetJobByIDForActor(ctx, id, scope, actorUserID)
	if err != nil {
		return nil, err
	}
	if job.Status == service.UsageExportStatusExpired ||
		(job.ExpiresAt != nil && !job.ExpiresAt.After(time.Now())) {
		return nil, service.ErrUsageExportExpired
	}
	if job.Status != service.UsageExportStatusCompleted {
		return &service.UsageExportJobFile{Job: *job}, nil
	}
	var file service.UsageExportJobFile
	file.Job = *job
	if err := r.db.QueryRowContext(ctx, `
		SELECT compressed, raw_size_bytes, sha256, data
		  FROM usage_export_job_files
		 WHERE job_id = $1
	`, job.ID).Scan(&file.Compressed, &file.RawSize, &file.SHA256, &file.Data); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUsageExportExpired
		}
		return nil, fmt.Errorf("load usage export file: %w", err)
	}
	return &file, nil
}

func (r *usageExportRepository) CancelJobForActor(ctx context.Context, id int64, scope string, actorUserID int64) (*service.UsageExportJob, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrUsageExportServiceUnavailable
	}
	row := r.db.QueryRowContext(ctx, `
		UPDATE usage_export_jobs
		   SET status = 'canceled',
		       finished_at = NOW(),
		       updated_at = NOW()
		 WHERE id = $1
		   AND scope = $2
		   AND actor_user_id = $3
		   AND status IN ('pending', 'running')
		RETURNING id, scope, actor_user_id, subsite_id, format, locale, status,
		          filters_json, total_rows, processed_rows, truncated,
		          file_name, content_type, file_size_bytes, COALESCE(error_message, ''),
		          started_at, finished_at, expires_at, created_at, updated_at
	`, id, scope, actorUserID)
	job, err := scanUsageExportJob(row)
	if err == nil {
		return &job, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("cancel usage export job: %w", err)
	}
	// Distinguish not-found vs already-finished for clear HTTP status.
	existing, getErr := r.GetJobByIDForActor(ctx, id, scope, actorUserID)
	if getErr != nil {
		return nil, getErr
	}
	if existing.Status == service.UsageExportStatusCanceled {
		return existing, nil
	}
	return nil, service.ErrUsageExportCancelNotAllowed
}

func (r *usageExportRepository) ClaimNextPendingJob(ctx context.Context, workerID string) (*service.UsageExportJob, error) {
	if r == nil || r.db == nil {
		return nil, nil
	}
	row := r.db.QueryRowContext(ctx, `
		WITH next_job AS (
			SELECT id
			  FROM usage_export_jobs
			 WHERE status = 'pending'
			 ORDER BY created_at ASC, id ASC
			 FOR UPDATE SKIP LOCKED
			 LIMIT 1
		)
		UPDATE usage_export_jobs j
		   SET status = 'running',
		       worker_id = $1,
		       started_at = NOW(),
		       heartbeat_at = NOW(),
		       updated_at = NOW()
		  FROM next_job
		 WHERE j.id = next_job.id
		RETURNING j.id, j.scope, j.actor_user_id, j.subsite_id, j.format, j.locale, j.status,
		          j.filters_json, j.total_rows, j.processed_rows, j.truncated,
		          j.file_name, j.content_type, j.file_size_bytes, COALESCE(j.error_message, ''),
		          j.started_at, j.finished_at, j.expires_at, j.created_at, j.updated_at
	`, workerID)
	job, err := scanUsageExportJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("claim pending usage export job: %w", err)
	}
	return &job, nil
}

func (r *usageExportRepository) UpdateJobProgress(ctx context.Context, id int64, processedRows int64) (bool, error) {
	if r == nil || r.db == nil {
		return false, service.ErrUsageExportServiceUnavailable
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE usage_export_jobs
		   SET processed_rows = $2,
		       heartbeat_at = NOW(),
		       updated_at = NOW()
		 WHERE id = $1
		   AND status = 'running'
	`, id, processedRows)
	if err != nil {
		return false, fmt.Errorf("update usage export job progress: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (r *usageExportRepository) TouchJobHeartbeat(ctx context.Context, id int64, workerID string) (bool, error) {
	if r == nil || r.db == nil {
		return false, service.ErrUsageExportServiceUnavailable
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE usage_export_jobs
		   SET heartbeat_at = NOW(),
		       updated_at = NOW()
		 WHERE id = $1
		   AND status = 'running'
		   AND worker_id = $2
	`, id, workerID)
	if err != nil {
		return false, fmt.Errorf("touch usage export job heartbeat: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (r *usageExportRepository) CompleteJobWithFile(
	ctx context.Context,
	id int64,
	processedRows int64,
	truncated bool,
	fileSizeBytes int64,
	expiresAt time.Time,
	compressed bool,
	rawSize int64,
	sha256Hex string,
	data []byte,
) (bool, error) {
	if r == nil || r.db == nil {
		return false, service.ErrUsageExportServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin usage export complete tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE usage_export_jobs
		   SET status = 'completed',
		       total_rows = $2,
		       processed_rows = $2,
		       truncated = $3,
		       file_size_bytes = $4,
		       finished_at = NOW(),
		       expires_at = $5,
		       updated_at = NOW()
		 WHERE id = $1
		   AND status = 'running'
	`, id, processedRows, truncated, fileSizeBytes, expiresAt)
	if err != nil {
		return false, fmt.Errorf("complete usage export job: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		// Job was canceled before completion; rollback without persisting file bytes.
		return false, nil
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO usage_export_job_files (job_id, compressed, raw_size_bytes, sha256, data)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (job_id) DO UPDATE
		   SET compressed = EXCLUDED.compressed,
		       raw_size_bytes = EXCLUDED.raw_size_bytes,
		       sha256 = EXCLUDED.sha256,
		       data = EXCLUDED.data
	`, id, compressed, rawSize, sha256Hex, data); err != nil {
		return false, fmt.Errorf("insert usage export job file: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit usage export complete tx: %w", err)
	}
	return true, nil
}

func (r *usageExportRepository) FailJob(ctx context.Context, id int64, errMsg string) error {
	if r == nil || r.db == nil {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `
		UPDATE usage_export_jobs
		   SET status = 'failed',
		       error_message = $2,
		       finished_at = NOW(),
		       updated_at = NOW()
		 WHERE id = $1
		   AND status IN ('pending', 'running')
	`, id, errMsg)
	return err
}

func (r *usageExportRepository) RecoverStaleRunningJobs(ctx context.Context, heartbeatCutoff time.Time, reason string) (int64, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}
	res, err := r.db.ExecContext(ctx, `
		UPDATE usage_export_jobs
		   SET status = 'failed',
		       error_message = $2,
		       finished_at = NOW(),
		       updated_at = NOW()
		 WHERE status = 'running'
		   AND (heartbeat_at IS NULL OR heartbeat_at < $1)
	`, heartbeatCutoff, reason)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *usageExportRepository) ExpireCompletedJobs(ctx context.Context, now time.Time) (int64, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		UPDATE usage_export_jobs
		   SET status = 'expired',
		       updated_at = NOW()
		 WHERE status = 'completed'
		   AND expires_at IS NOT NULL
		   AND expires_at <= $1
		RETURNING id
	`, now)
	if err != nil {
		return 0, err
	}
	var expiredIDs []int64
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		expiredIDs = append(expiredIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	for _, id := range expiredIDs {
		if _, delErr := tx.ExecContext(ctx, `DELETE FROM usage_export_job_files WHERE job_id = $1`, id); delErr != nil {
			return 0, delErr
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int64(len(expiredIDs)), nil
}

type usageExportRowScanner interface {
	Scan(dest ...any) error
}

func scanUsageExportJob(s usageExportRowScanner) (service.UsageExportJob, error) {
	var (
		job        service.UsageExportJob
		subsiteID  sql.NullInt64
		filtersRaw []byte
		startedAt  sql.NullTime
		finishedAt sql.NullTime
		expiresAt  sql.NullTime
	)
	if err := s.Scan(
		&job.ID, &job.Scope, &job.ActorUserID, &subsiteID, &job.Format, &job.Locale, &job.Status,
		&filtersRaw, &job.TotalRows, &job.ProcessedRows, &job.Truncated,
		&job.FileName, &job.ContentType, &job.FileSizeBytes, &job.ErrorMessage,
		&startedAt, &finishedAt, &expiresAt, &job.CreatedAt, &job.UpdatedAt,
	); err != nil {
		return job, err
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		job.SubsiteID = &v
	}
	if len(filtersRaw) > 0 {
		_ = json.Unmarshal(filtersRaw, &job.Filters)
	}
	if startedAt.Valid {
		t := startedAt.Time
		job.StartedAt = &t
	}
	if finishedAt.Valid {
		t := finishedAt.Time
		job.FinishedAt = &t
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		job.ExpiresAt = &t
	}
	return job, nil
}
