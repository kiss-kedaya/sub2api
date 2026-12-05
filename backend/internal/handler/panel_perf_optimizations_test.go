//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type countingUserSnapshotUsageRepo struct {
	service.UsageLogRepository
	trendCalls atomic.Int32
}

func (r *countingUserSnapshotUsageRepo) GetUsageTrendWithUsageFilters(ctx context.Context, startTime, endTime time.Time, granularity string, filters usagestats.UsageLogFilters) ([]usagestats.TrendDataPoint, error) {
	r.trendCalls.Add(1)
	return []usagestats.TrendDataPoint{{Date: "2026-11-26", Requests: filters.UserID}}, nil
}

func (r *countingUserSnapshotUsageRepo) GetModelStatsWithUsageFiltersBySource(ctx context.Context, startTime, endTime time.Time, filters usagestats.UsageLogFilters, source string) ([]usagestats.ModelStat, error) {
	return []usagestats.ModelStat{}, nil
}

func (r *countingUserSnapshotUsageRepo) GetGroupStatsWithUsageFilters(ctx context.Context, startTime, endTime time.Time, filters usagestats.UsageLogFilters) ([]usagestats.GroupStat, error) {
	return []usagestats.GroupStat{}, nil
}

func TestUserUsageDashboardSnapshotV2_CacheHitAndUserIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &countingUserSnapshotUsageRepo{}
	h := NewUsageHandler(service.NewUsageService(repo, nil, nil, nil), nil, nil, nil)

	call := func(userID int64) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/usage/dashboard/snapshot-v2?period=today&include_trend=true&include_models=false&include_groups=false", nil)
		c.Request = req
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		h.DashboardSnapshotV2(c)
		return rec
	}

	r1 := call(101)
	require.Equal(t, http.StatusOK, r1.Code)
	require.Equal(t, "miss", r1.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(1), repo.trendCalls.Load())

	// Same user repeat within 45s hits singleflight cache without touching repo.
	r2 := call(101)
	require.Equal(t, http.StatusOK, r2.Code)
	require.Equal(t, "hit", r2.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(1), repo.trendCalls.Load())
	require.Equal(t, r1.Body.String(), r2.Body.String())

	// Different user must NOT hit user 101's cache entry.
	r3 := call(202)
	require.Equal(t, http.StatusOK, r3.Code)
	require.Equal(t, "miss", r3.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(2), repo.trendCalls.Load())
	require.Contains(t, r3.Body.String(), `"requests":202`)
}

type batchSubsiteChannelRepoStub struct {
	service.ChannelRepository
	service.SubsiteScopedChannelRepository
	listCalls atomic.Int32
	getCalls  atomic.Int32
	channels  []service.Channel
}

func (r *batchSubsiteChannelRepoStub) ListByScope(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, status, search string) ([]service.Channel, *pagination.PaginationResult, error) {
	r.listCalls.Add(1)
	return r.channels, &pagination.PaginationResult{Total: int64(len(r.channels)), Page: 1, PageSize: params.Limit()}, nil
}

func (r *batchSubsiteChannelRepoStub) GetByIDForScope(ctx context.Context, id int64, subsiteID *int64) (*service.Channel, error) {
	r.getCalls.Add(1)
	for i := range r.channels {
		if r.channels[i].ID == id {
			cp := r.channels[i]
			return &cp, nil
		}
	}
	return nil, service.ErrChannelNotFound
}

func TestSubsiteAdminUsageHandler_ResolveOwnedUsageChannelIDs_BatchList(t *testing.T) {
	subID := int64(77)
	repo := &batchSubsiteChannelRepoStub{
		channels: []service.Channel{
			{ID: 11, Name: "c1", SubsiteID: &subID},
			{ID: 22, Name: "c2", SubsiteID: &subID},
		},
	}
	h := &SubsiteAdminHandler{
		channelSvc: service.NewChannelService(repo, nil, nil, nil, nil),
	}
	ch11, ch22, ch99 := int64(11), int64(22), int64(99)
	logs := []service.UsageLog{
		{SubsiteID: &subID, ChannelID: &ch11},
		{SubsiteID: &subID, ChannelID: &ch22},
		{SubsiteID: &subID, ChannelID: &ch99},
		{SubsiteID: &subID, ChannelID: &ch11},
	}
	owned := h.resolveOwnedUsageChannelIDs(context.Background(), subID, logs)
	require.Equal(t, int32(1), repo.listCalls.Load(), "must batch-load owned channels in 1 query")
	require.Equal(t, int32(0), repo.getCalls.Load(), "must not execute N+1 GetByID calls")
	_, has11 := owned[11]
	_, has22 := owned[22]
	_, has99 := owned[99]
	require.True(t, has11)
	require.True(t, has22)
	require.False(t, has99)
}
