//go:build unit

package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestUserUsageLogs_TeamViewScrubsTeammateBalances(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	h := &UsageHandler{}
	records := []service.UsageLog{
		{
			ID:        1,
			UserID:    100,
			APIKeyID:  10,
			AccountID: 50,
			Model:     "gpt-5",
			User: &service.User{
				ID:             100,
				Email:          "self@example.test",
				Balance:        25.5,
				FrozenBalance:  2.0,
				TotalRecharged: 100.0,
				RefundedAmount: 5.0,
			},
			Account: &service.Account{
				ID:           50,
				Name:         "secret-pool",
				UpstreamHost: "secret.upstream.internal",
			},
		},
		{
			ID:        2,
			UserID:    200,
			APIKeyID:  20,
			AccountID: 50,
			Model:     "gpt-5",
			User: &service.User{
				ID:             200,
				Email:          "teammate@example.test",
				Balance:        999.99,
				FrozenBalance:  50.0,
				TotalRecharged: 5000.0,
				RefundedAmount: 10.0,
			},
			Account: &service.Account{
				ID:           50,
				Name:         "secret-pool",
				UpstreamHost: "secret.upstream.internal",
			},
		},
	}

	out := h.userUsageLogs(c, 100, records)
	require.Len(t, out, 2)

	// Viewer's own row keeps own balance, never exposes account/upstream.
	require.NotNil(t, out[0].User)
	require.InDelta(t, 25.5, out[0].User.Balance, 1e-9)
	require.Nil(t, out[0].AccountSummary)

	// Teammate's row strictly scrubs personal balance & recharge totals, and never exposes account/upstream.
	require.NotNil(t, out[1].User)
	require.Equal(t, float64(0), out[1].User.Balance)
	require.Equal(t, float64(0), out[1].User.FrozenBalance)
	require.Equal(t, float64(0), out[1].User.TotalRecharged)
	require.Equal(t, float64(0), out[1].User.RefundedAmount)
	require.Nil(t, out[1].AccountSummary)
}
