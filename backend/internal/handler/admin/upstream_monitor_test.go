//go:build unit

package admin

import (
	"context"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type upstreamMonitorExportRepoStub struct {
	service.UpstreamMonitorRepository
	rows []service.UpstreamMonitorAccount
}

func (s *upstreamMonitorExportRepoStub) ListAccountsForExport(context.Context, service.UpstreamMonitorFilter, int) ([]service.UpstreamMonitorAccount, error) {
	return s.rows, nil
}

func TestUpstreamMonitorHandlerExportIncludesKindWalletAndSanitizesFormulas(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Date(2026, time.November, 18, 12, 0, 0, 0, time.UTC)
	wallet := 209.88
	rate := 0.85
	repo := &upstreamMonitorExportRepoStub{
		rows: []service.UpstreamMonitorAccount{
			{
				AccountID:     21,
				Name:          "=SUM(A1:A2)",
				Notes:         "relay note",
				Platform:      service.PlatformOpenAI,
				Type:          service.AccountTypeAPIKey,
				Status:        service.StatusActive,
				UpstreamKind:  service.UpstreamKindNewAPI,
				WalletBalance: &wallet,
				WalletStatus:  "available",
				Unit:          "USD",
				UnitAssumed:   true,
				Unlimited:     true,
				BalanceStatus: service.UpstreamBalanceStatusOK,
				BalanceReadAt: &now,
				Rate:          &rate,
				Usage: &service.UpstreamUsageSummary{
					PlanName: "+默认令牌",
				},
			},
		},
	}

	handler := NewUpstreamMonitorHandler(service.NewUpstreamMonitorService(repo))
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/export", nil)

	handler.Export(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Header().Get("Content-Type"), "text/csv")
	body := strings.TrimPrefix(recorder.Body.String(), "\xef\xbb\xbf")
	records, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 2)

	header := records[0]
	row := records[1]
	col := make(map[string]string, len(header))
	for i, name := range header {
		col[name] = row[i]
	}

	require.Equal(t, "'=SUM(A1:A2)", col["name"])
	require.Equal(t, "newapi", col["upstream_kind"])
	require.Equal(t, "unlimited", col["balance"])
	require.Equal(t, "209.88", col["wallet_balance"])
	require.Equal(t, "available", col["wallet_status"])
	require.Equal(t, "USD", col["unit"])
	require.Equal(t, "true", col["unit_assumed"])
	require.Equal(t, "true", col["unlimited"])
	require.Equal(t, "'+默认令牌", col["plan_name"])
}
