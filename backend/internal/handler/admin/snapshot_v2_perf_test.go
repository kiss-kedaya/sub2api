package admin

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// concurrentDashboardRepoStub blocks both calls at a shared barrier so the test
// proves buildSnapshotV2Response invokes sections in parallel (a serial loop
// would hit the context deadline).
type concurrentDashboardRepoStub struct {
	service.UsageLogRepository
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *concurrentDashboardRepoStub) barrier(ctx context.Context) error {
	r.arrived <- struct{}{}
	select {
	case <-r.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *concurrentDashboardRepoStub) GetUsageTrendWithFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	userID, apiKeyID, accountID, groupID int64,
	model string,
	requestType *int16,
	stream *bool,
	billingType *int8,
) ([]usagestats.TrendDataPoint, error) {
	if err := r.barrier(ctx); err != nil {
		return nil, err
	}
	return []usagestats.TrendDataPoint{{Date: "2026-11-30", Requests: 10}}, nil
}

func (r *concurrentDashboardRepoStub) GetUserUsageTrend(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	limit int,
) ([]usagestats.UserUsageTrendPoint, error) {
	if err := r.barrier(ctx); err != nil {
		return nil, err
	}
	return []usagestats.UserUsageTrendPoint{{Date: "2026-11-30", UserID: 7, Requests: 10}}, nil
}

func TestDashboardHandler_BuildSnapshotV2_RunsSectionsConcurrently(t *testing.T) {
	repo := &concurrentDashboardRepoStub{
		arrived: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	go func() {
		<-repo.arrived
		<-repo.arrived
		repo.once.Do(func() { close(repo.release) })
	}()

	dashboardSvc := service.NewDashboardService(repo, nil, nil, nil)
	handler := NewDashboardHandler(dashboardSvc, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	start := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	resp, err := handler.buildSnapshotV2Response(
		ctx, start, end, "day", &dashboardSnapshotV2Filters{},
		false, true, false, false, true, 12,
	)
	require.NoError(t, err)
	require.Len(t, resp.Trend, 1)
	require.Len(t, resp.UsersTrend, 1)
}

func TestBuildAccountTodayStatsBatchCacheKey_CanonicalOrder(t *testing.T) {
	input := []int64{42, 7, 19}
	keyA := buildAccountTodayStatsBatchCacheKey(input)
	keyB := buildAccountTodayStatsBatchCacheKey([]int64{7, 19, 42})
	require.Equal(t, keyB, keyA)
	require.Equal(t, []int64{42, 7, 19}, input, "caller slice must not be mutated")
}
