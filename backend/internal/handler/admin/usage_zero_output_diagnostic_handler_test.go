//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubUsageRepoForZeroOutputDiag struct {
	service.UsageLogRepository
	diag *service.UsageZeroOutputDiagnostic
	err  error
}

func (s *stubUsageRepoForZeroOutputDiag) GetZeroOutputDiagnosticByUsageLogID(_ context.Context, _ int64) (*service.UsageZeroOutputDiagnostic, error) {
	return s.diag, s.err
}

func TestUsageHandler_GetZeroOutputDiagnostic(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("super admin fetches found diagnostic", func(t *testing.T) {
		diag := &service.UsageZeroOutputDiagnostic{
			ID:                  1,
			UsageLogID:          613074372,
			RequestID:           "client:abc",
			Phase:               service.ZeroOutputPhasePreHeaderClientCancel,
			RequestWritten:      true,
			UpstreamStatus:      0,
			DownstreamBytes:     39,
			UpstreamBodySnippet: "",
			CreatedAt:           time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC),
		}
		repo := &stubUsageRepoForZeroOutputDiag{diag: diag}
		usageSvc := service.NewUsageService(repo, nil, nil, nil)
		h := NewUsageHandler(usageSvc, nil, nil, nil)

		r := gin.New()
		r.GET("/api/v1/admin/usage/:id/zero-output-diagnostic", func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: middleware.PrimaryAdminUserID})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
			h.GetZeroOutputDiagnostic(c)
		})

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/613074372/zero-output-diagnostic", nil)
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		var body struct {
			Code int `json:"code"`
			Data struct {
				Found      bool                               `json:"found"`
				Diagnostic *service.UsageZeroOutputDiagnostic `json:"diagnostic"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.True(t, body.Data.Found)
		require.NotNil(t, body.Data.Diagnostic)
		require.Equal(t, service.ZeroOutputPhasePreHeaderClientCancel, body.Data.Diagnostic.Phase)
	})

	t.Run("observer is strictly forbidden", func(t *testing.T) {
		repo := &stubUsageRepoForZeroOutputDiag{}
		usageSvc := service.NewUsageService(repo, nil, nil, nil)
		h := NewUsageHandler(usageSvc, nil, nil, nil)

		r := gin.New()
		r.GET("/api/v1/admin/usage/:id/zero-output-diagnostic", func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 2})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
			h.GetZeroOutputDiagnostic(c)
		})

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/613074372/zero-output-diagnostic", nil)
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("invalid id returns 400", func(t *testing.T) {
		h := NewUsageHandler(service.NewUsageService(&stubUsageRepoForZeroOutputDiag{}, nil, nil, nil), nil, nil, nil)
		r := gin.New()
		r.GET("/api/v1/admin/usage/:id/zero-output-diagnostic", func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: middleware.PrimaryAdminUserID})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
			h.GetZeroOutputDiagnostic(c)
		})

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/not-a-num/zero-output-diagnostic", nil)
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code)
	})
}
