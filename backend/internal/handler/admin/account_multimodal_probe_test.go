package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAccountHandlerProbeOpenAIMultimodal_ValidationAndUnavailable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("unavailable_service_returns_503", func(t *testing.T) {
		router := gin.New()
		h := &AccountHandler{}
		router.POST("/admin/accounts/:id/multimodal-probe", h.ProbeOpenAIMultimodal)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/admin/accounts/1/multimodal-probe", nil)
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})

	t.Run("invalid_account_id_returns_400", func(t *testing.T) {
		router := gin.New()
		h := &AccountHandler{accountTestService: &service.AccountTestService{}}
		router.POST("/admin/accounts/:id/multimodal-probe", h.ProbeOpenAIMultimodal)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/admin/accounts/not-an-id/multimodal-probe", nil)
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})
}
