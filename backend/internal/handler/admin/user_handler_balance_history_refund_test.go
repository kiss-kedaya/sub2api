//go:build unit

package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type balanceHistoryRefundAdminStub struct {
	service.AdminService
	totalRecharged float64
	refundedAmount float64
	user           *service.User
}

func (s *balanceHistoryRefundAdminStub) GetUserBalanceHistoryWithRefund(
	_ context.Context, _ int64, _, _ int, _ string,
) ([]service.RedeemCode, int64, float64, float64, error) {
	return []service.RedeemCode{}, 0, s.totalRecharged, s.refundedAmount, nil
}

func (s *balanceHistoryRefundAdminStub) GetUser(_ context.Context, _ int64) (*service.User, error) {
	return s.user, nil
}

func TestAdminUserHandler_GetBalanceHistory_IncludesNetTotalAndRefundedAmount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("with settled refund exposes net total_recharged and refunded_amount", func(t *testing.T) {
		stub := &balanceHistoryRefundAdminStub{
			AdminService:   newStubAdminService(),
			totalRecharged: 60,
			refundedAmount: 40,
		}
		r := gin.New()
		h := NewUserHandler(stub, nil, nil, nil, nil, nil, nil)
		r.GET("/admin/users/:id/balance-history", h.GetBalanceHistory)

		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, "/admin/users/42/balance-history", nil)
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"total_recharged":60`)
		require.Contains(t, w.Body.String(), `"refunded_amount":40`)
	})

	t.Run("without refund omits refunded_amount", func(t *testing.T) {
		stub := &balanceHistoryRefundAdminStub{
			AdminService:   newStubAdminService(),
			totalRecharged: 100,
			refundedAmount: 0,
		}
		r := gin.New()
		h := NewUserHandler(stub, nil, nil, nil, nil, nil, nil)
		r.GET("/admin/users/:id/balance-history", h.GetBalanceHistory)

		w := httptest.NewRecorder()
		req, _ := http.NewRequest(http.MethodGet, "/admin/users/42/balance-history", nil)
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"total_recharged":100`)
		require.NotContains(t, w.Body.String(), `"refunded_amount"`)
	})
}

func TestAdminUserResponse_ScopedKeyIncludesNetRechargeAndOptionalRefundedAmount(t *testing.T) {
	gin.SetMode(gin.TestMode)

	stub := &balanceHistoryRefundAdminStub{
		AdminService: newStubAdminService(),
		user: &service.User{
			ID:             77,
			Email:          "scoped@example.com",
			Balance:        25,
			TotalRecharged: 60,
			RefundedAmount: 40,
		},
	}
	r := gin.New()
	h := NewUserHandler(stub, nil, nil, nil, nil, nil, nil)
	r.GET("/admin/users/:id", func(c *gin.Context) {
		ctx := adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{
			Policy: adminaccess.Policy{
				GlobalPermissions: []string{"users.read", "users.balance.read"},
			},
		})
		c.Request = c.Request.WithContext(ctx)
		h.GetByID(c)
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/admin/users/77", nil)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"total_recharged":60`)
	require.Contains(t, w.Body.String(), `"refunded_amount":40`)
}
