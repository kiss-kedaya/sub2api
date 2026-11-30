package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type concurrentUserUsageRepoStub struct {
	service.UsageLogRepository
	arrived chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *concurrentUserUsageRepoStub) barrier(ctx context.Context) error {
	r.arrived <- struct{}{}
	select {
	case <-r.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *concurrentUserUsageRepoStub) GetUsageTrendWithFilters(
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
	return []usagestats.TrendDataPoint{{Date: "2026-11-30", Requests: 5}}, nil
}

func (r *concurrentUserUsageRepoStub) GetModelStatsWithFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	userID, apiKeyID, accountID, groupID int64,
	requestType *int16,
	stream *bool,
	billingType *int8,
) ([]usagestats.ModelStat, error) {
	if err := r.barrier(ctx); err != nil {
		return nil, err
	}
	return []usagestats.ModelStat{{Model: "claude-sonnet-4", Requests: 5}}, nil
}

func (r *concurrentUserUsageRepoStub) GetGroupStatsWithFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	userID, apiKeyID, accountID, groupID int64,
	requestType *int16,
	stream *bool,
	billingType *int8,
) ([]usagestats.GroupStat, error) {
	if err := r.barrier(ctx); err != nil {
		return nil, err
	}
	return []usagestats.GroupStat{{GroupID: 9, GroupName: "default", Requests: 5}}, nil
}

func TestUsageHandler_DashboardSnapshotV2_RunsSectionsConcurrently(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &concurrentUserUsageRepoStub{
		arrived: make(chan struct{}, 3),
		release: make(chan struct{}),
	}
	go func() {
		<-repo.arrived
		<-repo.arrived
		<-repo.arrived
		repo.once.Do(func() { close(repo.release) })
	}()

	h := NewUsageHandler(service.NewUsageService(repo, nil, nil, nil), nil, nil, nil)
	r := gin.New()
	r.GET("/api/v1/usage/dashboard/snapshot-v2", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})
		h.DashboardSnapshotV2(c)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/usage/dashboard/snapshot-v2?start_date=2026-11-29&end_date=2026-11-30&include_trend=true&include_model_stats=true&include_group_stats=true",
		nil,
	).WithContext(ctx)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Code int `json:"code"`
		Data struct {
			Trend  []usagestats.TrendDataPoint `json:"trend"`
			Models []userModelStat             `json:"models"`
			Groups []userGroupStat             `json:"groups"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, 0, body.Code)
	require.Len(t, body.Data.Trend, 1)
	require.Len(t, body.Data.Models, 1)
	require.Len(t, body.Data.Groups, 1)
}
