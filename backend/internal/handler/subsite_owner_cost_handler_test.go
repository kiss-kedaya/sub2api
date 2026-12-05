//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type ownerCostUsageRepo struct {
	*m1StubUsageRepo
	platformCosts  map[string]float64
	sum            float64
	lastSumSubsite int64
	lastSumFilters usagestats.UsageLogFilters
	lastLookupIDs  []string
}

func (r *ownerCostUsageRepo) SumSubsiteOwnerUsageCost(_ context.Context, subsiteID int64, filters usagestats.UsageLogFilters) (float64, error) {
	r.lastSumSubsite = subsiteID
	r.lastSumFilters = filters
	return r.sum, nil
}

func (r *ownerCostUsageRepo) ListSubsiteUsagePlatformCosts(_ context.Context, subsiteID int64, requestIDs []string) (map[string]float64, error) {
	r.lastLookupIDs = append([]string(nil), requestIDs...)
	out := make(map[string]float64)
	for _, id := range requestIDs {
		if v, ok := r.platformCosts[id]; ok {
			out[id] = v
		}
	}
	return out, nil
}

func ownerCostFixtureLogs(subID int64) []service.UsageLog {
	now := time.Now().UTC()
	statsCost := 0.88
	accMult := 1.25
	distGroupID := int64(500)
	return []service.UsageLog{
		{ID: 1, UserID: 101, APIKeyID: 201, AccountID: 9001, RequestID: "req_dist_spread", Model: "gpt-4o",
			GroupID: &distGroupID, TotalCost: 1.0, ActualCost: 1.4, AccountRateMultiplier: &accMult, AccountStatsCost: &statsCost, CreatedAt: now},
		{ID: 2, UserID: 101, APIKeyID: 201, AccountID: 9001, RequestID: "req_dist_flat", Model: "gpt-4o",
			GroupID: &distGroupID, TotalCost: 0.3, ActualCost: 0.3123456789, CreatedAt: now},
		{ID: 3, UserID: 101, APIKeyID: 201, AccountID: 7001, RequestID: "req_self", Model: "gpt-4o",
			TotalCost: 2.0, ActualCost: 3.0, AccountRateMultiplier: &accMult, AccountStatsCost: &statsCost, SubsiteID: &subID, CreatedAt: now},
	}
}

func TestSubsiteUsage_OwnerCostPerRow(t *testing.T) {
	h, _, baseRepo, _, _, _, sub := newM1TestHarness(t)
	baseRepo.logs = ownerCostFixtureLogs(sub.ID)
	repo := &ownerCostUsageRepo{m1StubUsageRepo: baseRepo, platformCosts: map[string]float64{
		"req_dist_spread": 1.0,
		"req_self":        0.12, // self-operated rows never read the ledger
	}}
	h.SetUsageService(service.NewUsageService(repo, nil, nil, nil))

	w := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.ElementsMatch(t, []string{"req_dist_spread", "req_dist_flat"}, repo.lastLookupIDs)

	var resp struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Items, 3)
	// Distributed with credited spread: the ledger wholesale cost, never the main-site account cost (0.88*1.25).
	require.Equal(t, 1.0, resp.Data.Items[0]["owner_cost"])
	// Distributed without spread: the whole billed amount, rounded to 8 decimals.
	require.Equal(t, 0.31234568, resp.Data.Items[1]["owner_cost"])
	// Self-operated: the owner's own upstream account cost 0.88 * 1.25.
	require.Equal(t, 1.1, resp.Data.Items[2]["owner_cost"])
	require.NotContains(t, w.Body.String(), "account_stats_cost")
}

func TestSubsiteUsage_OwnerCostOmittedWhenLedgerUnavailable(t *testing.T) {
	h, _, baseRepo, _, _, _, sub := newM1TestHarness(t)
	baseRepo.logs = ownerCostFixtureLogs(sub.ID)

	w := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Data.Items, 3)
	_, hasDistCost := resp.Data.Items[0]["owner_cost"]
	require.False(t, hasDistCost, "distributed cost must not be guessed when the ledger is unavailable")
	require.Equal(t, 1.1, resp.Data.Items[2]["owner_cost"])
}

func TestSubsiteUsageStats_TotalOwnerCostScopedToSubsite(t *testing.T) {
	h, _, baseRepo, _, _, _, sub := newM1TestHarness(t)
	baseRepo.stats = &usagestats.UsageStats{TotalRequests: 3, TotalActualCost: 4.71}
	repo := &ownerCostUsageRepo{m1StubUsageRepo: baseRepo, sum: 2.41234568}
	h.SetUsageService(service.NewUsageService(repo, nil, nil, nil))

	w := runSubsiteHandlerReq(h.GetUsageStats, sub, http.MethodGet, "/api/v1/subsite-admin/usage/stats?period=week", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, sub.ID, repo.lastSumSubsite)
	require.Equal(t, sub.ID, repo.lastSumFilters.UserSubsiteID)
	require.NotNil(t, repo.lastSumFilters.StartTime)
	require.NotNil(t, repo.lastSumFilters.EndTime)

	var resp struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, 2.41234568, resp.Data["total_owner_cost"])
	require.NotContains(t, w.Body.String(), "total_account_cost")
}

func TestSubsiteUsageStats_TotalOwnerCostOmittedWhenUnavailable(t *testing.T) {
	h, _, baseRepo, _, _, _, sub := newM1TestHarness(t)
	baseRepo.stats = &usagestats.UsageStats{TotalRequests: 3}

	w := runSubsiteHandlerReq(h.GetUsageStats, sub, http.MethodGet, "/api/v1/subsite-admin/usage/stats", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "total_owner_cost")
}

func TestSubsiteUsageExport_IncludesOwnerCostColumn(t *testing.T) {
	h, _, baseRepo, _, _, _, sub := newM1TestHarness(t)
	baseRepo.logs = ownerCostFixtureLogs(sub.ID)
	repo := &ownerCostUsageRepo{m1StubUsageRepo: baseRepo, platformCosts: map[string]float64{"req_dist_spread": 1.0}}
	h.SetUsageService(service.NewUsageService(repo, nil, nil, nil))

	w := runSubsiteHandlerReq(h.ExportUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage/export", nil)
	require.Equal(t, http.StatusOK, w.Code)
	body := bytes.TrimPrefix(w.Body.Bytes(), []byte{0xEF, 0xBB, 0xBF})
	records, err := csv.NewReader(strings.NewReader(string(body))).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 4)
	header := records[0]
	require.Equal(t, "owner_cost", header[len(header)-1])
	costs := []string{records[1][len(header)-1], records[2][len(header)-1], records[3][len(header)-1]}
	require.Equal(t, []string{"1.00000000", "0.31234568", "1.10000000"}, costs)
}
