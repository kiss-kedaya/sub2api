package handler

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubHandlerUsageExportRepo struct {
	nextID int64
	jobs   map[int64]*service.UsageExportJob
	files  map[int64]*service.UsageExportJobFile
}

func newStubHandlerUsageExportRepo() *stubHandlerUsageExportRepo {
	return &stubHandlerUsageExportRepo{
		jobs:  make(map[int64]*service.UsageExportJob),
		files: make(map[int64]*service.UsageExportJobFile),
	}
}

func (r *stubHandlerUsageExportRepo) CreateJobWithActiveCap(_ context.Context, job *service.UsageExportJob, _ int) error {
	r.nextID++
	now := time.Now().UTC()
	job.ID = r.nextID
	job.CreatedAt = now
	job.UpdatedAt = now
	cp := *job
	r.jobs[job.ID] = &cp
	return nil
}

func (r *stubHandlerUsageExportRepo) ListJobsByActor(_ context.Context, scope string, actorUserID int64, _ int, excludeTeamJobs bool) ([]service.UsageExportJob, error) {
	var out []service.UsageExportJob
	for _, j := range r.jobs {
		if j.Scope == scope && j.ActorUserID == actorUserID {
			if excludeTeamJobs && j.Filters.TeamID != nil && *j.Filters.TeamID > 0 {
				continue
			}
			out = append(out, *j)
		}
	}
	return out, nil
}

func (r *stubHandlerUsageExportRepo) GetJobByIDForActor(_ context.Context, id int64, scope string, actorUserID int64) (*service.UsageExportJob, error) {
	j, ok := r.jobs[id]
	if !ok || j.Scope != scope || j.ActorUserID != actorUserID {
		return nil, service.ErrUsageExportNotFound
	}
	cp := *j
	return &cp, nil
}

func (r *stubHandlerUsageExportRepo) GetJobFileForActor(ctx context.Context, id int64, scope string, actorUserID int64) (*service.UsageExportJobFile, error) {
	j, err := r.GetJobByIDForActor(ctx, id, scope, actorUserID)
	if err != nil {
		return nil, err
	}
	f, ok := r.files[id]
	if !ok {
		return &service.UsageExportJobFile{Job: *j}, nil
	}
	cp := *f
	cp.Job = *j
	return &cp, nil
}

func (r *stubHandlerUsageExportRepo) CancelJobForActor(_ context.Context, id int64, scope string, actorUserID int64) (*service.UsageExportJob, error) {
	j, ok := r.jobs[id]
	if !ok || j.Scope != scope || j.ActorUserID != actorUserID {
		return nil, service.ErrUsageExportNotFound
	}
	j.Status = service.UsageExportStatusCanceled
	cp := *j
	return &cp, nil
}

func (r *stubHandlerUsageExportRepo) ClaimNextPendingJob(_ context.Context, _ string) (*service.UsageExportJob, error) {
	return nil, nil
}
func (r *stubHandlerUsageExportRepo) UpdateJobProgress(_ context.Context, _ int64, _ int64) (bool, error) {
	return true, nil
}
func (r *stubHandlerUsageExportRepo) TouchJobHeartbeat(_ context.Context, _ int64, _ string) (bool, error) {
	return true, nil
}
func (r *stubHandlerUsageExportRepo) CompleteJobWithFile(_ context.Context, _ int64, _ int64, _ bool, _ int64, _ time.Time, _ bool, _ int64, _ string, _ []byte) (bool, error) {
	return true, nil
}
func (r *stubHandlerUsageExportRepo) FailJob(_ context.Context, _ int64, _ string) error { return nil }
func (r *stubHandlerUsageExportRepo) RecoverStaleRunningJobs(_ context.Context, _ time.Time, _ string) (int64, error) {
	return 0, nil
}
func (r *stubHandlerUsageExportRepo) ExpireCompletedJobs(_ context.Context, _ time.Time) (int64, error) {
	return 0, nil
}

type noopExportReader struct{}

func (noopExportReader) ListWithFilters(_ context.Context, _ pagination.PaginationParams, _ usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func TestUserUsageExportHandler_CreateDownloadAndIDOR(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newStubHandlerUsageExportRepo()
	exportSvc := service.NewUsageExportServiceWithReader(repo, noopExportReader{}, nil)
	exportSvc.Stop() // keep jobs deterministic without background goroutine

	h := NewUsageHandler(nil, nil, nil, nil)
	h.SetExportService(exportSvc)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		if uid := c.GetHeader("X-Test-UID"); uid == "42" {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		} else if uid == "99" {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99})
		}
		if c.GetHeader("X-Test-Personal-Key") == "1" {
			c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
		}
		c.Next()
	})
	router.POST("/api/v1/usage/exports", h.CreateExportJob)
	router.GET("/api/v1/usage/exports", h.ListExportJobs)
	router.POST("/api/v1/usage/exports/:id/cancel", h.CancelExportJob)
	router.GET("/api/v1/usage/exports/:id/download", h.DownloadExportJob)

	// 1. Create CSV job as user 42.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/usage/exports", bytes.NewBufferString(`{"format":"csv","locale":"zh","start_date":"2026-12-10","end_date":"2026-12-11"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-UID", "42")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var envelope struct {
		Data service.UsageExportJob `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	require.Equal(t, int64(1), envelope.Data.ID)
	require.Equal(t, "usage_2026-12-10_to_2026-12-11.csv", envelope.Data.FileName)

	// 2. Seed completed gzipped CSV payload and verify owner downloads plain UTF-8 BOM CSV with private no-store headers.
	rawCSV := []byte("\xEF\xBB\xBFTime,Model\n2026-12-11T00:00:00Z,gpt-6.2-sol\n")
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, err := gzw.Write(rawCSV)
	require.NoError(t, err)
	require.NoError(t, gzw.Close())

	exp := time.Now().UTC().Add(time.Hour)
	repo.jobs[1].Status = service.UsageExportStatusCompleted
	repo.jobs[1].ExpiresAt = &exp
	repo.files[1] = &service.UsageExportJobFile{
		Job:        *repo.jobs[1],
		Compressed: true,
		RawSize:    int64(len(rawCSV)),
		Data:       gzBuf.Bytes(),
	}

	dlReq := httptest.NewRequest(http.MethodGet, "/api/v1/usage/exports/1/download", nil)
	dlReq.Header.Set("X-Test-UID", "42")
	dlRec := httptest.NewRecorder()
	router.ServeHTTP(dlRec, dlReq)
	require.Equal(t, http.StatusOK, dlRec.Code)
	require.Equal(t, "private, no-store", dlRec.Header().Get("Cache-Control"))
	require.Equal(t, "nosniff", dlRec.Header().Get("X-Content-Type-Options"))
	require.Contains(t, dlRec.Header().Get("Content-Disposition"), `filename="usage_2026-12-10_to_2026-12-11.csv"`)
	require.Equal(t, rawCSV, dlRec.Body.Bytes())

	// 3. Different user (99) gets 404 on download (zero IDOR).
	idorReq := httptest.NewRequest(http.MethodGet, "/api/v1/usage/exports/1/download", nil)
	idorReq.Header.Set("X-Test-UID", "99")
	idorRec := httptest.NewRecorder()
	router.ServeHTTP(idorRec, idorReq)
	require.Equal(t, http.StatusNotFound, idorRec.Code)

	// 4. Personal API key (uak_) must NOT list, cancel, or download a JWT-created team export job.
	teamID := int64(7)
	repo.jobs[2] = &service.UsageExportJob{
		ID:          2,
		Scope:       service.UsageExportScopeUser,
		ActorUserID: 42,
		Format:      service.UsageExportFormatCSV,
		Status:      service.UsageExportStatusCompleted,
		Filters:     service.UsageExportFilters{TeamID: &teamID, UserID: 0},
		FileName:    "team_usage.csv",
		ContentType: "text/csv; charset=utf-8",
		ExpiresAt:   &exp,
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}
	repo.files[2] = &service.UsageExportJobFile{
		Job:        *repo.jobs[2],
		Compressed: true,
		RawSize:    int64(len(rawCSV)),
		Data:       gzBuf.Bytes(),
	}

	uakListReq := httptest.NewRequest(http.MethodGet, "/api/v1/usage/exports", nil)
	uakListReq.Header.Set("X-Test-UID", "42")
	uakListReq.Header.Set("X-Test-Personal-Key", "1")
	uakListRec := httptest.NewRecorder()
	router.ServeHTTP(uakListRec, uakListReq)
	require.Equal(t, http.StatusOK, uakListRec.Code)
	var listResp struct {
		Data struct {
			Items []service.UsageExportJob `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(uakListRec.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data.Items, 1)
	require.Equal(t, int64(1), listResp.Data.Items[0].ID, "personal API key list must omit team export jobs")

	uakDlReq := httptest.NewRequest(http.MethodGet, "/api/v1/usage/exports/2/download", nil)
	uakDlReq.Header.Set("X-Test-UID", "42")
	uakDlReq.Header.Set("X-Test-Personal-Key", "1")
	uakDlRec := httptest.NewRecorder()
	router.ServeHTTP(uakDlRec, uakDlReq)
	require.Equal(t, http.StatusForbidden, uakDlRec.Code, "personal API key must not download team export jobs")

	uakCancelReq := httptest.NewRequest(http.MethodPost, "/api/v1/usage/exports/2/cancel", nil)
	uakCancelReq.Header.Set("X-Test-UID", "42")
	uakCancelReq.Header.Set("X-Test-Personal-Key", "1")
	uakCancelRec := httptest.NewRecorder()
	router.ServeHTTP(uakCancelRec, uakCancelReq)
	require.Equal(t, http.StatusForbidden, uakCancelRec.Code, "personal API key must not cancel team export jobs")

	// 5. Unbounded substring request_id search without dates must be rejected with 400,
	//    while exact "=req-123" search without dates remains allowed.
	badReqID := httptest.NewRequest(http.MethodPost, "/api/v1/usage/exports", bytes.NewBufferString(`{"format":"csv","request_id":"ab"}`))
	badReqID.Header.Set("Content-Type", "application/json")
	badReqID.Header.Set("X-Test-UID", "42")
	badReqIDRec := httptest.NewRecorder()
	router.ServeHTTP(badReqIDRec, badReqID)
	require.Equal(t, http.StatusBadRequest, badReqIDRec.Code, "unbounded short substring request_id must be rejected")

	exactReqID := httptest.NewRequest(http.MethodPost, "/api/v1/usage/exports", bytes.NewBufferString(`{"format":"csv","request_id":"=req-exact-123"}`))
	exactReqID.Header.Set("Content-Type", "application/json")
	exactReqID.Header.Set("X-Test-UID", "42")
	exactReqIDRec := httptest.NewRecorder()
	router.ServeHTTP(exactReqIDRec, exactReqID)
	require.Equal(t, http.StatusOK, exactReqIDRec.Code, exactReqIDRec.Body.String())
}
