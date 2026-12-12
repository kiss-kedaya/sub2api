//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type proxyStatsAdminStub struct {
	service.AdminService
	proxy    *service.Proxy
	proxyErr error
	accounts []service.ProxyAccountSummary
	latency  *service.ProxyLatencyInfo
}

func (s *proxyStatsAdminStub) GetProxy(_ context.Context, id int64) (*service.Proxy, error) {
	if s.proxyErr != nil {
		return nil, s.proxyErr
	}
	if s.proxy == nil || s.proxy.ID != id {
		return nil, service.ErrProxyNotFound
	}
	return s.proxy, nil
}

func (s *proxyStatsAdminStub) GetProxyAccounts(_ context.Context, _ int64) ([]service.ProxyAccountSummary, error) {
	return s.accounts, nil
}

func (s *proxyStatsAdminStub) GetProxyLatency(_ context.Context, _ int64) (*service.ProxyLatencyInfo, error) {
	return s.latency, nil
}

func TestProxyHandler_GetStats_ReturnsRealAccountCountsAndLatency(t *testing.T) {
	gin.SetMode(gin.TestMode)
	latencyMs := int64(142)
	stub := &proxyStatsAdminStub{
		proxy: &service.Proxy{ID: 7, Name: "tokyo-1", Status: service.StatusActive},
		accounts: []service.ProxyAccountSummary{
			{ID: 1, Name: "acc-1", Status: service.StatusActive},
			{ID: 2, Name: "acc-2", Status: service.StatusDisabled},
			{ID: 3, Name: "acc-3", Status: service.StatusActive},
		},
		latency: &service.ProxyLatencyInfo{Success: true, LatencyMs: &latencyMs},
	}

	h := NewProxyHandler(stub)
	r := gin.New()
	r.GET("/api/v1/admin/proxies/:id/stats", h.GetStats)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/proxies/7/stats", nil))
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Data struct {
			TotalAccounts  int     `json:"total_accounts"`
			ActiveAccounts int     `json:"active_accounts"`
			TotalRequests  int     `json:"total_requests"`
			SuccessRate    float64 `json:"success_rate"`
			AverageLatency int64   `json:"average_latency"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, 3, resp.Data.TotalAccounts)
	require.Equal(t, 2, resp.Data.ActiveAccounts)
	require.Equal(t, 100.0, resp.Data.SuccessRate)
	require.Equal(t, int64(142), resp.Data.AverageLatency)

	// Missing proxy returns 404 instead of mock zeros.
	w404 := httptest.NewRecorder()
	r.ServeHTTP(w404, httptest.NewRequest(http.MethodGet, "/api/v1/admin/proxies/999/stats", nil))
	require.Equal(t, http.StatusNotFound, w404.Code)
}
