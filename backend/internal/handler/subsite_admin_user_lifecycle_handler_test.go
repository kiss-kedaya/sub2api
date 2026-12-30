//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type userLifecycleSubsiteRepoStub struct {
	*fakeConsoleSubsiteRepo
	costByDate     map[string]float64
	costErr        error
	deleteRes      *service.SubsiteUserSoftDeleteResult
	deleteErr      error
	deletedUserIDs []int64
}

func (r *userLifecycleSubsiteRepoStub) QuerySelfOperatedUpstreamCostDailyByTimezone(
	_ context.Context,
	_ int64,
	_, _ time.Time,
	_ string,
	_ *time.Location,
) (map[string]float64, error) {
	if r.costErr != nil {
		return nil, r.costErr
	}
	return r.costByDate, nil
}

func (r *userLifecycleSubsiteRepoStub) SoftDeleteSubsiteUserAtomic(
	_ context.Context,
	_, _, targetUserID int64,
) (*service.SubsiteUserSoftDeleteResult, error) {
	if r.deleteErr != nil {
		return nil, r.deleteErr
	}
	r.deletedUserIDs = append(r.deletedUserIDs, targetUserID)
	if r.deleteRes != nil {
		return r.deleteRes, nil
	}
	return &service.SubsiteUserSoftDeleteResult{
		UserID:           targetUserID,
		Email:            "zombie@demo.test",
		RevokedKeyHashes: []string{"h-revoked-1"},
		RevokedKeysCount: 1,
	}, nil
}

func TestSubsiteAdminHandler_OverviewProfitTrendAndUserLifecycleDTOs(t *testing.T) {
	now := time.Now().UTC()
	loc, _ := time.LoadLocation(service.DefaultSubsiteOverviewTimezone)
	if loc == nil {
		loc = time.FixedZone("Asia/Shanghai", 8*3600)
	}
	todayKey := now.In(loc).Format("2006-01-02")
	loginAt := now.Add(-2 * time.Hour).Truncate(time.Second)

	subsite := &service.Subsite{ID: 7, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Demo"}
	base := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{7: subsite},
		wallets:  map[int64]*service.SubsiteWallet{7: {SubsiteID: 7}},
		summary: &service.SubsiteDashboardSummary{
			SubsiteID:        7,
			TodaySpread:      10.0,
			Last7DaysSpread:  25.0,
			Last30DaysSpread: 60.0,
		},
		dailyTrend: []service.SubsiteUsageDaily{
			{
				SubsiteID:    7,
				BucketDate:   time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, time.UTC),
				Requests:     20,
				SpreadAmount: 10.0,
			},
		},
		subUsers: map[int64]*service.SubsiteUserSummary{
			301: {
				ID:            301,
				SubsiteID:     7,
				Email:         "zombie@demo.test",
				Status:        service.StatusActive,
				LastLoginAt:   &loginAt,
				CanSoftDelete: true,
				CreatedAt:     now.Add(-24 * time.Hour),
			},
			302: {
				ID:                     302,
				SubsiteID:              7,
				Email:                  "paying@demo.test",
				Status:                 service.StatusActive,
				Balance:                12.5,
				CanSoftDelete:          false,
				SoftDeleteBlockReasons: []string{service.SoftDeleteBlockNonZeroBalance},
				CreatedAt:              now.Add(-48 * time.Hour),
			},
		},
	}
	repo := &userLifecycleSubsiteRepoStub{
		fakeConsoleSubsiteRepo: base,
		costByDate: map[string]float64{
			todayKey: 14.5, // exceeds today's spread (10.0) -> negative estimated_net_profit (-4.5)!
		},
	}

	subSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/subsite-admin", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subsite.OwnerUserID})
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, subsite)
		c.Next()
	})
	g.GET("/overview", h.GetOverview)
	g.GET("/users/:id", h.GetUser)
	g.DELETE("/users/:id", h.SoftDeleteUser)

	// 1. Overview exposes all 6 stats fields and 2 daily_trend fields (negative net profit preserved!)
	recOv := httptest.NewRecorder()
	r.ServeHTTP(recOv, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusOK, recOv.Code)
	var ovEnv struct {
		Data struct {
			Stats      subsiteOverviewStatsDTO     `json:"stats"`
			DailyTrend []subsiteDailyTrendPointDTO `json:"daily_trend"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recOv.Body.Bytes(), &ovEnv))
	require.True(t, ovEnv.Data.Stats.SelfOperatedUpstreamCostAvailable)
	require.InDelta(t, 14.5, ovEnv.Data.Stats.TodaySelfOperatedUpstreamCost, 1e-9)
	require.InDelta(t, -4.5, ovEnv.Data.Stats.TodayEstimatedNetProfit, 1e-9)
	require.InDelta(t, 14.5, ovEnv.Data.Stats.D7SelfOperatedUpstreamCost, 1e-9)
	require.InDelta(t, 10.5, ovEnv.Data.Stats.D7EstimatedNetProfit, 1e-9)
	require.InDelta(t, 14.5, ovEnv.Data.Stats.D30SelfOperatedUpstreamCost, 1e-9)
	require.InDelta(t, 45.5, ovEnv.Data.Stats.D30EstimatedNetProfit, 1e-9)
	require.Len(t, ovEnv.Data.DailyTrend, 1)
	require.InDelta(t, 14.5, ovEnv.Data.DailyTrend[0].SelfOperatedUpstreamCost, 1e-9)
	require.InDelta(t, -4.5, ovEnv.Data.DailyTrend[0].EstimatedNetProfit, 1e-9)

	// 1b. When self-operated cost query fails, overview returns self_operated_upstream_cost_available=false
	// and zeroes estimated_net_profit instead of fabricating spread_amount.
	repo.costErr = context.DeadlineExceeded
	recOvDegraded := httptest.NewRecorder()
	r.ServeHTTP(recOvDegraded, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	repo.costErr = nil
	require.Equal(t, http.StatusOK, recOvDegraded.Code)
	require.Contains(t, recOvDegraded.Body.String(), `"self_operated_upstream_cost_available":false`)
	var ovDegEnv struct {
		Data struct {
			Stats      subsiteOverviewStatsDTO     `json:"stats"`
			DailyTrend []subsiteDailyTrendPointDTO `json:"daily_trend"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recOvDegraded.Body.Bytes(), &ovDegEnv))
	require.False(t, ovDegEnv.Data.Stats.SelfOperatedUpstreamCostAvailable)
	require.Zero(t, ovDegEnv.Data.Stats.TodaySelfOperatedUpstreamCost)
	require.Zero(t, ovDegEnv.Data.Stats.TodayEstimatedNetProfit)
	require.Zero(t, ovDegEnv.Data.Stats.D7EstimatedNetProfit)
	require.Zero(t, ovDegEnv.Data.Stats.D30EstimatedNetProfit)
	require.Len(t, ovDegEnv.Data.DailyTrend, 1)
	require.Zero(t, ovDegEnv.Data.DailyTrend[0].EstimatedNetProfit)

	// 2. GetUser exposes last_login_at, can_soft_delete, and soft_delete_block_reasons
	recU1 := httptest.NewRecorder()
	r.ServeHTTP(recU1, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users/301", nil))
	require.Equal(t, http.StatusOK, recU1.Code)
	var u1Env struct {
		Data subsiteUserDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recU1.Body.Bytes(), &u1Env))
	require.NotNil(t, u1Env.Data.LastLoginAt)
	require.True(t, u1Env.Data.LastLoginAt.Equal(loginAt))
	require.True(t, u1Env.Data.CanSoftDelete)
	require.Empty(t, u1Env.Data.SoftDeleteBlockReasons)

	recU2 := httptest.NewRecorder()
	r.ServeHTTP(recU2, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users/302", nil))
	require.Equal(t, http.StatusOK, recU2.Code)
	var u2Env struct {
		Data subsiteUserDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recU2.Body.Bytes(), &u2Env))
	require.Nil(t, u2Env.Data.LastLoginAt)
	require.False(t, u2Env.Data.CanSoftDelete)
	require.Equal(t, []string{service.SoftDeleteBlockNonZeroBalance}, u2Env.Data.SoftDeleteBlockReasons)

	// 3. DELETE /users/301 succeeds and returns {id, deleted: true}
	recDel := httptest.NewRecorder()
	r.ServeHTTP(recDel, httptest.NewRequest(http.MethodDelete, "/api/v1/subsite-admin/users/301", nil))
	require.Equal(t, http.StatusOK, recDel.Code)
	require.Equal(t, []int64{301}, repo.deletedUserIDs)
	var delEnv struct {
		Data struct {
			ID      int64 `json:"id"`
			Deleted bool  `json:"deleted"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recDel.Body.Bytes(), &delEnv))
	require.Equal(t, int64(301), delEnv.Data.ID)
	require.True(t, delEnv.Data.Deleted)

	// 4. DELETE /users/302 returns 409 SUBSITE_USER_NOT_DELETABLE with details.reasons
	repo.deleteErr = &service.SubsiteUserNotDeletableError{
		Reasons: []string{service.SoftDeleteBlockHasUsageLogs, service.SoftDeleteBlockNonZeroBalance},
	}
	recConflict := httptest.NewRecorder()
	r.ServeHTTP(recConflict, httptest.NewRequest(http.MethodDelete, "/api/v1/subsite-admin/users/302", nil))
	require.Equal(t, http.StatusConflict, recConflict.Code)
	var conflictEnv struct {
		Code    int    `json:"code"`
		Reason  string `json:"reason"`
		Details struct {
			Reasons []string `json:"reasons"`
		} `json:"details"`
	}
	require.NoError(t, json.Unmarshal(recConflict.Body.Bytes(), &conflictEnv))
	require.Equal(t, http.StatusConflict, conflictEnv.Code)
	require.Equal(t, service.ErrCodeSubsiteUserNotDeletable, conflictEnv.Reason)
	require.Equal(t, []string{service.SoftDeleteBlockHasUsageLogs, service.SoftDeleteBlockNonZeroBalance}, conflictEnv.Details.Reasons)
}
