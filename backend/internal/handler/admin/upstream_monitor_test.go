//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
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
	rows             []service.UpstreamMonitorAccount
	lastFilter       service.UpstreamMonitorFilter
	lastAlertFilt    service.UpstreamAlertFilter
	overview         service.UpstreamMonitorOverview
	openByKind       map[string]int
	ackCount         int64
	lastAckReq       service.UpstreamAlertAckBatchRequest
	unhealthyIDs     []int64
	lastOverviewMode string
	lastTrendMode    string
	trendPoints      []service.UpstreamTrendPoint
}

func (s *upstreamMonitorExportRepoStub) OverviewWithDedupMode(_ context.Context, _ time.Time, dedupMode string) (service.UpstreamMonitorOverview, error) {
	s.lastOverviewMode = dedupMode
	ov := s.overview
	ov.DedupMode = dedupMode
	return ov, nil
}
func (s *upstreamMonitorExportRepoStub) TrendWithDedupMode(_ context.Context, _ time.Time, dedupMode string) ([]service.UpstreamTrendPoint, error) {
	s.lastTrendMode = dedupMode
	return s.trendPoints, nil
}

func (s *upstreamMonitorExportRepoStub) ListAccountsForExport(context.Context, service.UpstreamMonitorFilter, int) ([]service.UpstreamMonitorAccount, error) {
	return s.rows, nil
}
func (s *upstreamMonitorExportRepoStub) ListAccounts(_ context.Context, filter service.UpstreamMonitorFilter) ([]service.UpstreamMonitorAccount, int64, error) {
	s.lastFilter = filter
	return s.rows, int64(len(s.rows)), nil
}
func (s *upstreamMonitorExportRepoStub) Alerts(_ context.Context, filter service.UpstreamAlertFilter) ([]service.UpstreamAlert, int64, error) {
	s.lastAlertFilt = filter
	return []service.UpstreamAlert{}, 0, nil
}
func (s *upstreamMonitorExportRepoStub) Overview(context.Context, time.Time) (service.UpstreamMonitorOverview, error) {
	return s.overview, nil
}
func (s *upstreamMonitorExportRepoStub) SpendTotals(context.Context, time.Time) ([]service.UpstreamSpendTotal, error) {
	return []service.UpstreamSpendTotal{}, nil
}
func (s *upstreamMonitorExportRepoStub) OpenAlertCountsByKind(context.Context, time.Time) (map[string]int, error) {
	return s.openByKind, nil
}
func (s *upstreamMonitorExportRepoStub) AckAlertsBatch(_ context.Context, req service.UpstreamAlertAckBatchRequest, _ *time.Time) (int64, error) {
	s.lastAckReq = req
	return s.ackCount, nil
}
func (s *upstreamMonitorExportRepoStub) FilterMainSiteActiveAccountIDs(_ context.Context, ids []int64) ([]int64, error) {
	return ids, nil
}
func (s *upstreamMonitorExportRepoStub) ListUnhealthyAccountIDs(context.Context, []string, int) ([]int64, error) {
	return s.unhealthyIDs, nil
}
func (s *upstreamMonitorExportRepoStub) ListProbeSnapshots(context.Context) ([]service.UpstreamProbeSnapshot, error) {
	return nil, nil
}

type upstreamMonitorHandlerProberStub struct{}

func (upstreamMonitorHandlerProberStub) ProbeAccounts(_ context.Context, ids []int64) []service.UpstreamBillingProbeResult {
	out := make([]service.UpstreamBillingProbeResult, len(ids))
	for i, id := range ids {
		out[i] = service.UpstreamBillingProbeResult{
			AccountID: id,
			Snapshot:  &service.UpstreamBillingProbeSnapshot{Balance: &service.UpstreamBalanceSnapshot{Status: service.UpstreamBillingProbeStatusOK}},
		}
	}
	return out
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

func TestUpstreamMonitorHandlerAccountsAlertsOverviewAndBatchOps(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &upstreamMonitorExportRepoStub{
		rows: []service.UpstreamMonitorAccount{{AccountID: 42, Name: "target"}},
		overview: service.UpstreamMonitorOverview{
			TotalAccounts: 10, Healthy: 5, Pending: 0, Stale: 1, Failed: 2, Unsupported: 1, Unknown: 1, UniqueWallets: 4,
		},
		openByKind:   map[string]int{service.UpstreamAlertKindRateJump: 3, service.UpstreamAlertKindQuotaLow: 2},
		ackCount:     4,
		unhealthyIDs: []int64{42, 43},
	}
	svc := service.NewUpstreamMonitorService(repo)
	h := NewUpstreamMonitorHandler(svc)

	// Accounts filters by account_id and forces page=1; invalid account_id returns 400.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/accounts?account_id=42&page=5", nil)
	h.Accounts(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.EqualValues(t, 42, repo.lastFilter.AccountID)
	require.Equal(t, 1, repo.lastFilter.Page)

	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/accounts?account_id=bad", nil)
	h.Accounts(c)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Alerts defaults to 90d when status=open and days omitted or 0; explicit days respected.
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/alerts?status=open&kind=quota_low", nil)
	h.Alerts(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.UpstreamAlertKindQuotaLow, repo.lastAlertFilt.Kind)
	require.InDelta(t, 90, time.Since(repo.lastAlertFilt.From).Hours()/24, 1)

	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/alerts?status=open&days=0", nil)
	h.Alerts(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.InDelta(t, 90, time.Since(repo.lastAlertFilt.From).Hours()/24, 1)

	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/alerts?status=open&days=7", nil)
	h.Alerts(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.InDelta(t, 7, time.Since(repo.lastAlertFilt.From).Hours()/24, 1)

	// Overview always serializes pending (even 0), unknown, unique_wallets, and open_alerts_by_kind.
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/overview", nil)
	h.Overview(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var ovResp struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ovResp))
	_, hasPending := ovResp.Data["pending"]
	require.True(t, hasPending, "pending must always be serialized")
	require.EqualValues(t, 0, ovResp.Data["pending"])
	require.EqualValues(t, 1, ovResp.Data["unknown"])
	require.EqualValues(t, 4, ovResp.Data["unique_wallets"])
	require.EqualValues(t, 5, ovResp.Data["open_alerts"])
	byKind, ok := ovResp.Data["open_alerts_by_kind"].(map[string]any)
	require.True(t, ok)
	require.EqualValues(t, 3, byKind[service.UpstreamAlertKindRateJump])
	require.EqualValues(t, 2, byKind[service.UpstreamAlertKindQuotaLow])

	// AckAlertsBatch rejects empty scope and returns acked_count when valid.
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/alerts/ack-batch", bytes.NewBufferString(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.AckAlertsBatch(c)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/alerts/ack-batch", bytes.NewBufferString(`{"kind":"rate_jump","all_open":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.AckAlertsBatch(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"acked_count":4`)

	// ProbeUnhealthy returns 503 when prober is not wired, 200 summary when wired.
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/probe-unhealthy", bytes.NewBufferString(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.ProbeUnhealthy(c)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	svc.SetProbeService(upstreamMonitorHandlerProberStub{})
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/probe-unhealthy", bytes.NewBufferString(`{"limit":10}`))
	c.Request.Header.Set("Content-Type", "application/json")
	h.ProbeUnhealthy(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"requested":2`)
	require.Contains(t, rec.Body.String(), `"succeeded":2`)

	// Chunked empty body (ContentLength == -1) must succeed with defaults instead of 400.
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/probe-unhealthy", http.NoBody)
	c.Request.ContentLength = -1
	h.ProbeUnhealthy(c)
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestUpstreamMonitorHandlerDedupModeQueryParams(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &upstreamMonitorExportRepoStub{
		overview: service.UpstreamMonitorOverview{
			TotalAccounts: 80, WithBalance: 80, UniqueWallets: 6, UniqueSites: 6,
			Currencies: []service.UpstreamCurrencyTotal{{Unit: "USD", Total: 2800, Accounts: 80, UniqueWallets: 6, UniqueSites: 6, DedupMode: "site"}},
		},
		trendPoints: []service.UpstreamTrendPoint{{Day: "2026-12-22", Unit: "USD", Spend: 10, Accounts: 6}},
	}
	h := NewUpstreamMonitorHandler(service.NewUpstreamMonitorService(repo))

	for _, tc := range []struct {
		url      string
		wantMode string
	}{
		{"/api/v1/admin/upstream-monitor/overview", service.UpstreamBalanceDedupModeSite},
		{"/api/v1/admin/upstream-monitor/overview?dedup_mode=wallet", service.UpstreamBalanceDedupModeWallet},
		{"/api/v1/admin/upstream-monitor/overview?group_by=account", service.UpstreamBalanceDedupModeAccount},
		{"/api/v1/admin/upstream-monitor/overview?dedup_mode=invalid", service.UpstreamBalanceDedupModeSite},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, tc.url, nil)
		h.Overview(c)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, tc.wantMode, repo.lastOverviewMode)
		var resp struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Equal(t, tc.wantMode, resp.Data["dedup_mode"])
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/trend?days=14&dedup_mode=wallet", nil)
	h.Trend(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.UpstreamBalanceDedupModeWallet, repo.lastTrendMode)
	require.Contains(t, rec.Body.String(), `"dedup_mode":"wallet"`)
}
