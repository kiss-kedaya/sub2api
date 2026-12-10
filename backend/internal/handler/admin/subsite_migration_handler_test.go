//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeAdminMigrationRepo struct {
	fakeAdminSubsiteRepo
	previewRes  *service.SubsiteUserMigrationPreviewResult
	executeRes  *service.SubsiteUserMigrationBatchDetail
	batches     []service.SubsiteUserMigrationBatch
	batchDetail *service.SubsiteUserMigrationBatchDetail
	rollbackRes *service.SubsiteUserMigrationRollbackResult
	rollbackErr error
}

func (r *fakeAdminMigrationRepo) PreviewSubsiteUserMigration(_ context.Context, _ int64, _ service.SubsiteUserMigrationFilterInput) (*service.SubsiteUserMigrationPreviewResult, error) {
	return r.previewRes, nil
}

func (r *fakeAdminMigrationRepo) ExecuteSubsiteUserMigrationAtomic(_ context.Context, _, _ int64, _ service.SubsiteUserMigrationExecuteInput) (*service.SubsiteUserMigrationBatchDetail, error) {
	return r.executeRes, nil
}

func (r *fakeAdminMigrationRepo) ListSubsiteUserMigrationBatches(_ context.Context, _ int64, params pagination.PaginationParams) ([]service.SubsiteUserMigrationBatch, *pagination.PaginationResult, error) {
	return r.batches, &pagination.PaginationResult{Total: int64(len(r.batches)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func (r *fakeAdminMigrationRepo) GetSubsiteUserMigrationBatchDetail(_ context.Context, _, _ int64) (*service.SubsiteUserMigrationBatchDetail, error) {
	return r.batchDetail, nil
}

func (r *fakeAdminMigrationRepo) RollbackSubsiteUserMigrationAtomic(_ context.Context, _, _, _ int64, _ service.SubsiteUserMigrationRollbackInput) (*service.SubsiteUserMigrationRollbackResult, error) {
	return r.rollbackRes, r.rollbackErr
}

func TestAdminSubsiteMigrationHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	repo := &fakeAdminMigrationRepo{
		previewRes: &service.SubsiteUserMigrationPreviewResult{
			SubsiteID:        7,
			SubsiteName:      "Partner Sub",
			SubsiteStatus:    "active",
			SourceType:       service.SubsiteUserMigrationSourceInviterDirect,
			CustomRatePolicy: service.SubsiteUserMigrationRatePolicyDrop,
			Summary:          service.SubsiteUserMigrationPreviewSummary{TotalMatched: 2, EligibleCount: 1, ExcludedCount: 1},
			ExclusionBuckets: map[string]int{service.SubsiteMigrationSkipNegativeBalance: 1},
		},
		executeRes: &service.SubsiteUserMigrationBatchDetail{
			Batch: service.SubsiteUserMigrationBatch{
				ID:             42,
				SubsiteID:      7,
				Status:         service.SubsiteUserMigrationBatchStatusCompleted,
				MigratedCount:  1,
				IdempotencyKey: "idem-handler-1",
				CreatedAt:      now,
			},
			MigratedUserIDs: []int64{101},
		},
		batches: []service.SubsiteUserMigrationBatch{
			{ID: 42, SubsiteID: 7, Status: service.SubsiteUserMigrationBatchStatusCompleted, MigratedCount: 1, CreatedAt: now},
		},
		batchDetail: &service.SubsiteUserMigrationBatchDetail{
			Batch: service.SubsiteUserMigrationBatch{ID: 42, SubsiteID: 7, Status: service.SubsiteUserMigrationBatchStatusCompleted, CreatedAt: now},
		},
		rollbackErr: &service.SubsiteUserMigrationRollbackBlockedError{
			BlockedUsers: []service.SubsiteUserMigrationRollbackBlockedUser{
				{UserID: 101, UserEmail: "alice@example.com", Reasons: []string{service.SubsiteMigrationRollbackBlockedBonusBalance}},
			},
		},
	}

	subSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteHandler(consoleSvc)

	r := gin.New()
	var previewAuditSkipped bool
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		c.Next()
		if c.FullPath() == "/api/v1/admin/subsites/:id/user-migrations/preview" {
			previewAuditSkipped = middleware.IsAuditSkipped(c)
		}
	})
	g := r.Group("/api/v1/admin/subsites")
	g.POST("/:id/user-migrations/preview", h.PreviewUserMigration)
	g.POST("/:id/user-migrations", h.ExecuteUserMigration)
	g.GET("/:id/user-migrations", h.ListUserMigrationBatches)
	g.GET("/:id/user-migrations/:batch_id", h.GetUserMigrationBatch)
	g.POST("/:id/user-migrations/:batch_id/rollback", h.RollbackUserMigration)

	// 1. Preview calls middleware.SkipAudit(c)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/7/user-migrations/preview", bytes.NewBufferString(`{"source_type":"inviter_direct"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, previewAuditSkipped, "preview POST must call middleware.SkipAudit(c)")

	// 2. Execute requires idempotency_key
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/7/user-migrations", bytes.NewBufferString(`{"source_type":"inviter_direct"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 3. Execute succeeds with idempotency_key
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/7/user-migrations", bytes.NewBufferString(`{"idempotency_key":"idem-handler-1","note":"batch"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// 4. List & Get batch
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/7/user-migrations?page=1&page_size=20", nil))
	require.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/7/user-migrations/42", nil))
	require.Equal(t, http.StatusOK, w.Code)

	// 5. Rollback blocked returns 409 with blocked_users
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/7/user-migrations/42/rollback", bytes.NewBufferString(`{"reason":"revert"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusConflict, w.Code)
	var body struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
		Data   struct {
			BlockedUsers []service.SubsiteUserMigrationRollbackBlockedUser `json:"blocked_users"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "SUBSITE_MIGRATION_ROLLBACK_BLOCKED", body.Reason)
	require.Len(t, body.Data.BlockedUsers, 1)
	require.Equal(t, int64(101), body.Data.BlockedUsers[0].UserID)
}
