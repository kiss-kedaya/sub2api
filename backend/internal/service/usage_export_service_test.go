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
	mu               sync.Mutex
	nextID           int64
	jobs             map[int64]*UsageExportJob
	files            map[int64]*UsageExportJobFile
	heartbeatTouches int
	onHeartbeat      func()
	fileLoadCount    int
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

func (r *memoryUsageExportRepo) ListJobsByActor(_ context.Context, scope string, actorUserID int64, limit int, excludeTeamJobs bool) ([]UsageExportJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var active, terminal []UsageExportJob
	for id := r.nextID; id >= 1; id-- {
		j, ok := r.jobs[id]
		if !ok || j.Scope != scope || j.ActorUserID != actorUserID {
			continue
		}
		if excludeTeamJobs && j.Filters.TeamID != nil && *j.Filters.TeamID > 0 {
			continue
		}
		if j.Status == UsageExportStatusPending || j.Status == UsageExportStatusRunning {
			active = append(active, *j)
		} else {
			terminal = append(terminal, *j)
		}
	}
	out := append(active, terminal...)
	if len(out) > limit {
		out = out[:limit]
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
	if j.Status == UsageExportStatusExpired || (j.ExpiresAt != nil && !j.ExpiresAt.After(time.Now())) {
		return nil, ErrUsageExportExpired
	}
	if j.Status != UsageExportStatusCompleted {
		return &UsageExportJobFile{Job: *j}, nil
	}
	r.fileLoadCount++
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

func (r *memoryUsageExportRepo) TouchJobHeartbeat(_ context.Context, id int64, workerID string) (bool, error) {
	r.mu.Lock()
	j, ok := r.jobs[id]
	if !ok || j.Status != UsageExportStatusRunning || j.WorkerID != workerID {
		r.mu.Unlock()
		return false, nil
	}
	now := time.Now().UTC()
	j.HeartbeatAt = &now
	j.UpdatedAt = now
	r.heartbeatTouches++
	cb := r.onHeartbeat
	r.mu.Unlock()
	if cb != nil {
		cb()
	}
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
	pages         [][]UsageLog
	calls         int
	lastFlt       usagestats.UsageLogFilters
	lastParams    pagination.PaginationParams
	beforeFirstPg func(ctx context.Context) error
}

func (s *stubUsageExportReader) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]UsageLog, *pagination.PaginationResult, error) {
	if s.calls == 0 && s.beforeFirstPg != nil {
		if err := s.beforeFirstPg(ctx); err != nil {
			return nil, nil, err
		}
	}
	s.lastParams = params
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
		sortBy := params.SortBy
		if sortBy == "" {
			sortBy = "created_at"
		}
		sortOrder := params.SortOrder
		if sortOrder == "" {
			sortOrder = "desc"
		}
		cur := usagestats.UsageLogCursor{
			SortBy:    sortBy,
			SortOrder: sortOrder,
			ID:        last.ID,
			MaxID:     last.ID,
		}
		switch sortBy {
		case "created_at":
			cur.CreatedAt = &createdAt
		case "model":
			m := last.Model
			cur.Model = &m
		}
		nextCursor = usagestats.EncodeUsageLogCursor(cur)
	}
	return rows, &pagination.PaginationResult{HasMore: hasMore, NextCursor: nextCursor}, nil
}

type stubUsageExportTeamAuth struct {
	mu      sync.Mutex
	onlyUID *int64
	err     error
	callCnt int
}

func (a *stubUsageExportTeamAuth) ResolveTeamUsageScope(_ context.Context, _, _ int64) (*int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.callCnt++
	return a.onlyUID, a.err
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

func TestUsageExportService_WorkersDisabledDoesNotClaimOnCreate(t *testing.T) {
	repo := newMemoryUsageExportRepo()
	reader := &stubUsageExportReader{
		pages: [][]UsageLog{{{ID: 1, UserID: 10, Model: "gpt-6.2-sol", CreatedAt: time.Now().UTC()}}},
	}
	// Do NOT call Start() — simulates a replica with SUB2API_DISABLE_BACKGROUND_JOBS=true.
	svc := NewUsageExportServiceWithReader(repo, reader, nil)
	defer svc.Stop()

	job, err := svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope: UsageExportScopeUser, ActorUserID: 10, Format: UsageExportFormatCSV,
	})
	require.NoError(t, err)
	time.Sleep(40 * time.Millisecond)

	stored, err := repo.GetJobByIDForActor(context.Background(), job.ID, UsageExportScopeUser, 10)
	require.NoError(t, err)
	require.Equal(t, UsageExportStatusPending, stored.Status, "worker-disabled replica must leave job pending for primary")
	require.Equal(t, 0, reader.calls)
}

func TestUsageExportService_TeamPermissionRevalidationBeforeProcessAndDownload(t *testing.T) {
	repo := newMemoryUsageExportRepo()
	teamID := int64(77)
	ts := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	reader := &stubUsageExportReader{
		pages: [][]UsageLog{
			{{ID: 10, UserID: 88, Model: "gpt-6.2-sol", CreatedAt: ts}},
		},
	}
	teamAuth := &stubUsageExportTeamAuth{onlyUID: nil} // initially team owner/admin
	svc := NewUsageExportServiceWithReader(repo, reader, nil)
	svc.SetTeamAuthorizer(teamAuth)
	defer svc.Stop()

	// 1. Admin creates team-wide export (UserID=0, TeamID=77) and it completes while authorized.
	job1, err := svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope:       UsageExportScopeUser,
		ActorUserID: 42,
		Format:      UsageExportFormatCSV,
		Filters:     UsageExportFilters{TeamID: &teamID, UserID: 0},
	})
	require.NoError(t, err)
	processed, err := svc.ProcessNextPendingForTest(context.Background())
	require.NoError(t, err)
	require.True(t, processed)

	// Still admin → download succeeds.
	file, err := svc.GetDownloadFile(context.Background(), job1.ID, UsageExportScopeUser, 42)
	require.NoError(t, err)
	require.NotEmpty(t, file.Data)
	loadsBeforeDemote := repo.fileLoadCount

	// Demote actor 42 to regular member (onlyUID=&42) → download of team-wide file must be rejected WITHOUT loading payload.
	uid42 := int64(42)
	teamAuth.mu.Lock()
	teamAuth.onlyUID = &uid42
	teamAuth.mu.Unlock()
	_, err = svc.GetDownloadFile(context.Background(), job1.ID, UsageExportScopeUser, 42)
	require.ErrorIs(t, err, ErrUsageExportTeamAccessRevoked)
	require.Equal(t, loadsBeforeDemote, repo.fileLoadCount, "revoked team export must not load file payload")

	// 2. Queued team-wide export processed AFTER demotion must fail without reading/publishing file.
	reader.calls = 0
	job2, err := svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope:       UsageExportScopeUser,
		ActorUserID: 42,
		Format:      UsageExportFormatCSV,
		Filters:     UsageExportFilters{TeamID: &teamID, UserID: 0},
	})
	require.NoError(t, err)
	processed, err = svc.ProcessNextPendingForTest(context.Background())
	require.NoError(t, err)
	require.True(t, processed)
	require.Equal(t, 0, reader.calls, "worker must abort before querying usage logs after demotion")
	j2, err := repo.GetJobByIDForActor(context.Background(), job2.ID, UsageExportScopeUser, 42)
	require.NoError(t, err)
	require.Equal(t, UsageExportStatusFailed, j2.Status)

	// 3. Regular member's own-rows team export (UserID==ActorUserID) still works while active member,
	//    and fails once removed from team.
	reader.calls = 0
	job3, err := svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope:       UsageExportScopeUser,
		ActorUserID: 42,
		Format:      UsageExportFormatCSV,
		Filters:     UsageExportFilters{TeamID: &teamID, UserID: 42},
	})
	require.NoError(t, err)
	processed, err = svc.ProcessNextPendingForTest(context.Background())
	require.NoError(t, err)
	require.True(t, processed)
	_, err = svc.GetDownloadFile(context.Background(), job3.ID, UsageExportScopeUser, 42)
	require.NoError(t, err)

	teamAuth.mu.Lock()
	teamAuth.err = ErrTeamNotMember
	teamAuth.mu.Unlock()
	_, err = svc.GetDownloadFile(context.Background(), job3.ID, UsageExportScopeUser, 42)
	require.ErrorIs(t, err, ErrTeamNotMember)
}

func TestUsageExportService_IndependentHeartbeatAndSortOrder(t *testing.T) {
	repo := newMemoryUsageExportRepo()
	ts1 := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	ts2 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	// Explicitly synchronize: block page 1 until the background heartbeat renews
	// while the query is still in flight, then release page 1.
	heartbeatObserved := make(chan struct{})
	var hbOnce sync.Once
	repo.onHeartbeat = func() {
		hbOnce.Do(func() { close(heartbeatObserved) })
	}

	reader := &stubUsageExportReader{
		beforeFirstPg: func(ctx context.Context) error {
			select {
			case <-heartbeatObserved:
				return nil
			case <-time.After(2 * time.Second):
				return context.DeadlineExceeded
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		pages: [][]UsageLog{
			{{ID: 1, UserID: 5, Model: "gpt-6.2-sol", CreatedAt: ts1}},
			{{ID: 2, UserID: 5, Model: "claude-opus-5-5", CreatedAt: ts2}},
		},
	}
	svc := NewUsageExportServiceWithReader(repo, reader, nil)
	svc.heartbeatInterval = 15 * time.Millisecond
	defer svc.Stop()

	job, err := svc.CreateJob(context.Background(), CreateUsageExportJobInput{
		Scope:       UsageExportScopeUser,
		ActorUserID: 5,
		Format:      UsageExportFormatCSV,
		Filters:     UsageExportFilters{UserID: 5, SortBy: "created_at", SortOrder: "asc"},
	})
	require.NoError(t, err)

	processed, err := svc.ProcessNextPendingForTest(context.Background())
	require.NoError(t, err)
	require.True(t, processed)
	require.Equal(t, "created_at", reader.lastParams.SortBy)
	require.Equal(t, "asc", reader.lastParams.SortOrder)

	repo.mu.Lock()
	touches := repo.heartbeatTouches
	repo.mu.Unlock()
	require.GreaterOrEqual(t, touches, 1, "background heartbeat must renew while page 1 is blocked")

	stored, err := repo.GetJobByIDForActor(context.Background(), job.ID, UsageExportScopeUser, 5)
	require.NoError(t, err)
	require.Equal(t, UsageExportStatusCompleted, stored.Status)
	require.Equal(t, int64(2), stored.ProcessedRows)
}
