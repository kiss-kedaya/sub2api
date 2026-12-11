package service

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type memoryUsageExportRepo struct {
	mu     sync.Mutex
	nextID int64
	jobs   map[int64]*UsageExportJob
	files  map[int64]*UsageExportJobFile
}

func newMemoryUsageExportRepo() *memoryUsageExportRepo {
	return &memoryUsageExportRepo{
		jobs:  make(map[int64]*UsageExportJob),
		files: make(map[int64]*UsageExportJobFile),
	}
}

func (r *memoryUsageExportRepo) CreateJobWithActiveCap(_ context.Context, job *UsageExportJob, maxActive int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	active := 0
	for _, existing := range r.jobs {
		if existing.Scope == job.Scope && existing.ActorUserID == job.ActorUserID &&
			(existing.Status == UsageExportStatusPending || existing.Status == UsageExportStatusRunning) {
			active++
		}
	}
	if maxActive > 0 && active >= maxActive {
		return ErrUsageExportTaskLimitReached
	}
	r.nextID++
	now := time.Now().UTC()
	job.ID = r.nextID
	job.CreatedAt = now
	job.UpdatedAt = now
	cp := *job
	r.jobs[job.ID] = &cp
	return nil
}

func (r *memoryUsageExportRepo) ListJobsByActor(_ context.Context, scope string, actorUserID int64, limit int) ([]UsageExportJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []UsageExportJob
	for id := r.nextID; id >= 1 && len(out) < limit; id-- {
		if j, ok := r.jobs[id]; ok && j.Scope == scope && j.ActorUserID == actorUserID {
			out = append(out, *j)
		}
	}
	return out, nil
}

func (r *memoryUsageExportRepo) GetJobByIDForActor(_ context.Context, id int64, scope string, actorUserID int64) (*UsageExportJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok || j.Scope != scope || j.ActorUserID != actorUserID {
		return nil, ErrUsageExportNotFound
	}
	cp := *j
	return &cp, nil
}

func (r *memoryUsageExportRepo) GetJobFileForActor(ctx context.Context, id int64, scope string, actorUserID int64) (*UsageExportJobFile, error) {
	j, err := r.GetJobByIDForActor(ctx, id, scope, actorUserID)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.files[id]
	if !ok {
		return &UsageExportJobFile{Job: *j}, nil
	}
	cp := *f
	cp.Job = *j
	return &cp, nil
}

func (r *memoryUsageExportRepo) CancelJobForActor(_ context.Context, id int64, scope string, actorUserID int64) (*UsageExportJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok || j.Scope != scope || j.ActorUserID != actorUserID {
		return nil, ErrUsageExportNotFound
	}
	if j.Status == UsageExportStatusCanceled {
		cp := *j
		return &cp, nil
	}
	if j.Status != UsageExportStatusPending && j.Status != UsageExportStatusRunning {
		return nil, ErrUsageExportCancelNotAllowed
	}
	now := time.Now().UTC()
	j.Status = UsageExportStatusCanceled
	j.FinishedAt = &now
	j.UpdatedAt = now
	cp := *j
	return &cp, nil
}

func (r *memoryUsageExportRepo) ClaimNextPendingJob(_ context.Context, workerID string) (*UsageExportJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id := int64(1); id <= r.nextID; id++ {
		if j, ok := r.jobs[id]; ok && j.Status == UsageExportStatusPending {
			now := time.Now().UTC()
			j.Status = UsageExportStatusRunning
			j.WorkerID = workerID
			j.StartedAt = &now
			j.HeartbeatAt = &now
			j.UpdatedAt = now
			cp := *j
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *memoryUsageExportRepo) UpdateJobProgress(_ context.Context, id int64, processedRows int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok || j.Status != UsageExportStatusRunning {
		return false, nil
	}
	now := time.Now().UTC()
	j.ProcessedRows = processedRows
	j.HeartbeatAt = &now
	j.UpdatedAt = now
	return true, nil
}

func (r *memoryUsageExportRepo) CompleteJobWithFile(_ context.Context, id int64, processedRows int64, truncated bool, fileSizeBytes int64, expiresAt time.Time, compressed bool, rawSize int64, sha256Hex string, data []byte) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, ok := r.jobs[id]
	if !ok || j.Status != UsageExportStatusRunning {
		return false, nil
	}
	now := time.Now().UTC()
	j.Status = UsageExportStatusCompleted
	j.TotalRows = processedRows
	j.ProcessedRows = processedRows
	j.Truncated = truncated
	j.FileSizeBytes = fileSizeBytes
	j.FinishedAt = &now
	j.ExpiresAt = &expiresAt
	j.UpdatedAt = now
	r.files[id] = &UsageExportJobFile{
		Job:        *j,
		Compressed: compressed,
		RawSize:    rawSize,
		SHA256:     sha256Hex,
		Data:       append([]byte(nil), data...),
	}
	return true, nil
}

func (r *memoryUsageExportRepo) FailJob(_ context.Context, id int64, errMsg string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if j, ok := r.jobs[id]; ok && (j.Status == UsageExportStatusPending || j.Status == UsageExportStatusRunning) {
		now := time.Now().UTC()
		j.Status = UsageExportStatusFailed
		j.ErrorMessage = errMsg
		j.FinishedAt = &now
		j.UpdatedAt = now
	}
	return nil
}

func (r *memoryUsageExportRepo) RecoverStaleRunningJobs(_ context.Context, cutoff time.Time, reason string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int64
	for _, j := range r.jobs {
		if j.Status == UsageExportStatusRunning && (j.HeartbeatAt == nil || j.HeartbeatAt.Before(cutoff)) {
			now := time.Now().UTC()
			j.Status = UsageExportStatusFailed
			j.ErrorMessage = reason
			j.FinishedAt = &now
			j.UpdatedAt = now
			count++
		}
	}
	return count, nil
}

func (r *memoryUsageExportRepo) ExpireCompletedJobs(_ context.Context, now time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int64
	for id, j := range r.jobs {
		if j.Status == UsageExportStatusCompleted && j.ExpiresAt != nil && !j.ExpiresAt.After(now) {
			j.Status = UsageExportStatusExpired
			delete(r.files, id)
			count++
		}
	}
	return count, nil
}

type stubUsageExportReader struct {
	pages   [][]UsageLog
	calls   int
	lastFlt usagestats.UsageLogFilters
}

func (s *stubUsageExportReader) ListWithFilters(_ context.Context, _ pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]UsageLog, *pagination.PaginationResult, error) {
	s.lastFlt = filters
	idx := s.calls
	s.calls++
	if idx >= len(s.pages) {
		return nil, &pagination.PaginationResult{HasMore: false}, nil
	}
	rows := s.pages[idx]
	hasMore := idx+1 < len(s.pages)
	nextCursor := ""
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		createdAt := last.CreatedAt
		nextCursor = usagestats.EncodeUsageLogCursor(usagestats.UsageLogCursor{
			SortBy:    "created_at",
			SortOrder: "desc",
			CreatedAt: &createdAt,
			ID:        last.ID,
			MaxID:     last.ID,
		})
	}
	return rows, &pagination.PaginationResult{HasMore: hasMore, NextCursor: nextCursor}, nil
}

func TestUsageExportService_UserCSVAndAdminXLSXEndToEnd(t *testing.T) {
	repo := newMemoryUsageExportRepo()
	ts1 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	ts2 := time.Date(2026, 12, 11, 9, 59, 0, 0, time.UTC)
	reqID := "req-user-1"
	upReqID := "up-secret-admin-only"
	accMult := 0.5
	dur := 420
	reader := &stubUsageExportReader{
		pages: [][]UsageLog{
			{
				{
					ID:                    102,
					UserID:                42,
					Model:                 "gpt-6.2-sol",
					RequestedModel:        "gpt-6.2-sol",
					InputTokens:           100,
					OutputTokens:          50,
					RateMultiplier:        1.0,
					TotalCost:             0.01,
					ActualCost:            0.01,
					AccountRateMultiplier: &accMult,
					DurationMs:            &dur,
					ResponseRequestID:     &reqID,
					UpstreamRequestID:     &upReqID,
					RequestType:           RequestTypeStream,
					Stream:                true,
					CreatedAt:             ts1,
					User:                  &User{Email: "u@example.com"},
					APIKey:                &APIKey{Name: "my-key"},
					Account:               &Account{Name: "secret-upstream-account"},
				},
			},
			{
				{
					ID:             101,
					UserID:         42,
					Model:          "claude-opus-5-5",
					RequestedModel: "claude-opus-5-5",
					InputTokens:    200,
					OutputTokens:   80,
					RateMultiplier: 0.5,
					TotalCost:      0.02,
					ActualCost:     0.01,
					RequestType:    RequestTypeSync,
					CreatedAt:      ts2,
					APIKey:         &APIKey{Name: "my-key"},
				},
			},
		},
	}

	svc := NewUsageExportServiceWithReader(repo, reader, nil)
	// Stop auto-dispatch goroutine so test controls execution deterministically.
	svc.workerCancel()

	// 1. User CSV export: must NOT leak admin-only fields (account name / upstream request ID)
	job, err := svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope:       UsageExportScopeUser,
		ActorUserID: 42,
		Format:      UsageExportFormatCSV,
		Locale:      "en",
		Filters:     UsageExportFilters{UserID: 42, AccountID: 999, StartDateLabel: "2026-12-10", EndDateLabel: "2026-12-11"},
	})
	require.NoError(t, err)
	require.Equal(t, "usage_2026-12-10_to_2026-12-11.csv", job.FileName)

	// Re-enable workerCtx for synchronous single-job execution.
	svc.workerCtx, svc.workerCancel = context.WithCancel(context.Background())
	defer svc.workerCancel()

	processed, err := svc.ProcessNextPendingForTest(context.Background())
	require.NoError(t, err)
	require.True(t, processed)
	require.Zero(t, reader.lastFlt.AccountID, "user scope must clear AccountID filter")
	require.True(t, reader.lastFlt.ExcludeUpstreamRequestIDSearch)
	require.True(t, reader.lastFlt.OmitAccountCost)

	// Cross-user IDOR must fail with NotFound.
	_, err = svc.GetDownloadFile(context.Background(), job.ID, UsageExportScopeUser, 9999)
	require.ErrorIs(t, err, ErrUsageExportNotFound)
	_, err = svc.GetDownloadFile(context.Background(), job.ID, UsageExportScopeAdmin, 42)
	require.ErrorIs(t, err, ErrUsageExportNotFound)

	// Owner download succeeds and decompresses to valid UTF-8 BOM CSV without admin secrets.
	file, err := svc.GetDownloadFile(context.Background(), job.ID, UsageExportScopeUser, 42)
	require.NoError(t, err)
	require.True(t, file.Compressed)
	require.Equal(t, int64(2), file.Job.ProcessedRows)
	gz, err := gzip.NewReader(bytes.NewReader(file.Data))
	require.NoError(t, err)
	csvBytes, err := io.ReadAll(gz)
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	csvText := string(csvBytes)
	require.Contains(t, csvText, "gpt-6.2-sol")
	require.Contains(t, csvText, "claude-opus-5-5")
	require.NotContains(t, csvText, "secret-upstream-account")
	require.NotContains(t, csvText, "up-secret-admin-only")

	// 2. Admin XLSX export includes admin columns and builds a valid ZIP workbook.
	reader.calls = 0
	svc.workerCancel()
	adminJob, err := svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope:       UsageExportScopeAdmin,
		ActorUserID: 1,
		Format:      UsageExportFormatXLSX,
		Locale:      "zh",
		Filters:     UsageExportFilters{StartDateLabel: "2026-12-10", EndDateLabel: "2026-12-11"},
	})
	require.NoError(t, err)
	require.Equal(t, "usage_2026-12-10_to_2026-12-11.xlsx", adminJob.FileName)

	svc.workerCtx, svc.workerCancel = context.WithCancel(context.Background())
	processed, err = svc.ProcessNextPendingForTest(context.Background())
	require.NoError(t, err)
	require.True(t, processed)

	adminFile, err := svc.GetDownloadFile(context.Background(), adminJob.ID, UsageExportScopeAdmin, 1)
	require.NoError(t, err)
	require.False(t, adminFile.Compressed)
	zr, err := zip.NewReader(bytes.NewReader(adminFile.Data), int64(len(adminFile.Data)))
	require.NoError(t, err)
	var sheetXML string
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			rc, openErr := f.Open()
			require.NoError(t, openErr)
			b, readErr := io.ReadAll(rc)
			require.NoError(t, readErr)
			require.NoError(t, rc.Close())
			sheetXML = string(b)
		}
	}
	require.Contains(t, sheetXML, "secret-upstream-account")
	require.Contains(t, sheetXML, "up-secret-admin-only")
}

func TestUsageExportService_ActiveJobCapAndCancel(t *testing.T) {
	repo := newMemoryUsageExportRepo()
	reader := &stubUsageExportReader{}
	svc := NewUsageExportServiceWithReader(repo, reader, nil)
	svc.workerCancel() // keep jobs pending

	j1, err := svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope: UsageExportScopeUser, ActorUserID: 7, Format: UsageExportFormatCSV,
	})
	require.NoError(t, err)
	_, err = svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope: UsageExportScopeUser, ActorUserID: 7, Format: UsageExportFormatXLSX,
	})
	require.NoError(t, err)
	// Third concurrent user job must be rejected with 409 cap.
	_, err = svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope: UsageExportScopeUser, ActorUserID: 7, Format: UsageExportFormatCSV,
	})
	require.ErrorIs(t, err, ErrUsageExportTaskLimitReached)

	// Canceling job 1 frees a slot.
	canceled, err := svc.CancelJob(context.Background(), j1.ID, UsageExportScopeUser, 7)
	require.NoError(t, err)
	require.Equal(t, UsageExportStatusCanceled, canceled.Status)

	_, err = svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope: UsageExportScopeUser, ActorUserID: 7, Format: UsageExportFormatCSV,
	})
	require.NoError(t, err)
}
