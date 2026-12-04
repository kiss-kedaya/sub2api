package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type schedulableTimerStubRepo struct {
	accounttimer.Repository
}

func (r *schedulableTimerStubRepo) BatchSummary(_ context.Context, ids []int64) (accounttimer.BatchSummaryResult, error) {
	return accounttimer.BatchSummaryResult{
		Summaries: map[string]accounttimer.Summary{},
		ServerNow: time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC),
	}, nil
}

type schedulableTimerStubAdminService struct {
	service.AdminService
	repo accounttimer.Repository
}

func (s *schedulableTimerStubAdminService) SchedulableTimers() accounttimer.Repository {
	return s.repo
}

func TestBatchSchedulableTimerSummariesSkipsAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AccountHandler{
		adminService: &schedulableTimerStubAdminService{repo: &schedulableTimerStubRepo{}},
	}
	auditSkipped := false
	r := gin.New()
	r.POST("/api/v1/admin/accounts/schedulable-timers/batch-summary", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Set(string(middleware.ContextKeyUserRole), "admin")
		c.Next()
		auditSkipped = middleware.IsAuditSkipped(c)
	}, h.BatchSchedulableTimerSummaries)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/schedulable-timers/batch-summary", strings.NewReader(`{"account_ids":[7]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.True(t, auditSkipped, "read-only batch-summary POST must call middleware.SkipAudit")
}
