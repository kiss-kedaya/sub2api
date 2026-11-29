package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestUsageUnrestrictedIncludesWeeklyWindowStart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)

	weeklyWindowStart := time.Date(2026, time.July, 13, 0, 30, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	c.Set(string(middleware.ContextKeySubscription), &service.UserSubscription{
		WeeklyWindowStart: &weeklyWindowStart,
	})

	handler := &GatewayHandler{}
	handler.usageUnrestricted(
		c,
		context.Background(),
		&service.APIKey{Group: &service.Group{
			Name:             "Weekly plan",
			SubscriptionType: service.SubscriptionTypeSubscription,
		}},
		middleware.AuthSubject{},
		nil,
		nil,
		nil,
		nil,
	)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Subscription struct {
			WeeklyWindowStart *time.Time `json:"weekly_window_start"`
		} `json:"subscription"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.NotNil(t, response.Subscription.WeeklyWindowStart)
	require.True(t, weeklyWindowStart.Equal(*response.Subscription.WeeklyWindowStart))
}

// 回归：/v1/usage 的余额分支不允许在 handler 内重新查用户。
// 该 key 的 usage_logs 可能有几十万行，统计查询会把请求拖到客户端（监控探针）
// 主动断开；此时 ctx 已取消，任何再查库都会返回 context canceled 并恒返回 500。
// 修复后用户由调用方在统计之前用 WithoutCancel 取好，这里只做 nil 校验。
func TestUsageUnrestrictedRequiresPreloadedUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)

	// 模拟客户端已断连：ctx 已取消。
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	handler := &GatewayHandler{}
	handler.usageUnrestricted(
		c,
		cancelled,
		&service.APIKey{Group: &service.Group{Name: "Wallet"}},
		middleware.AuthSubject{UserID: 7},
		nil, // 调用方未预加载 → 必须直接报错，不得回落到 ctx 已取消的查询
		nil,
		nil,
		nil,
	)

	require.Equal(t, http.StatusInternalServerError, recorder.Code)
	require.Contains(t, recorder.Body.String(), "Failed to get user info")
}

// Exercise the public handler, including request cancellation during statistics.
type usageWalletUserRepo struct {
	service.UserRepository
	events      *[]string
	deadline    time.Time
	hasDeadline bool
}

func (r *usageWalletUserRepo) GetByID(ctx context.Context, id int64) (*service.User, error) {
	*r.events = append(*r.events, "user")
	r.deadline, r.hasDeadline = ctx.Deadline()
	return &service.User{ID: id, Balance: 12.5, TokenVersionResolved: true}, nil
}
func (r *usageWalletUserRepo) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}

type usageWalletStatsRepo struct {
	service.UsageLogRepository
	events *[]string
	cancel context.CancelFunc
}

func (r *usageWalletStatsRepo) GetAPIKeyDashboardStats(ctx context.Context, _ int64) (*usagestats.UserDashboardStats, error) {
	*r.events = append(*r.events, "stats")
	r.cancel()
	return nil, ctx.Err()
}
func (r *usageWalletStatsRepo) GetUsageTrendWithFilters(ctx context.Context, _, _ time.Time, _ string, _, _, _, _ int64, _ string, _ *int16, _ *bool, _ *int8) ([]usagestats.TrendDataPoint, error) {
	return nil, ctx.Err()
}
func (r *usageWalletStatsRepo) GetModelStatsWithFilters(ctx context.Context, _, _ time.Time, _, _, _, _ int64, _ *int16, _ *bool, _ *int8) ([]usagestats.ModelStat, error) {
	return nil, ctx.Err()
}
func TestUsageLoadsWalletBeforeStatsWithBoundedContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	events := []string{}
	repo := &usageWalletUserRepo{events: &events}
	requestCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	statsRepo := &usageWalletStatsRepo{events: &events, cancel: cancel}
	h := &GatewayHandler{userService: service.NewUserService(repo, nil, nil, nil), usageService: service.NewUsageService(statsRepo, nil, nil, nil)}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil).WithContext(requestCtx)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 7})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})
	started := time.Now()
	h.Usage(c)
	require.Equal(t, []string{"user", "stats"}, events)
	require.True(t, repo.hasDeadline)
	require.WithinDuration(t, started.Add(5*time.Second), repo.deadline, time.Second)
	require.ErrorIs(t, requestCtx.Err(), context.Canceled)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.JSONEq(t, `{"mode":"unrestricted","isValid":true,"planName":"钱包余额","remaining":12.5,"unit":"USD","balance":12.5}`, recorder.Body.String())
}

type usageBudgetStatsRepo struct {
	service.UsageLogRepository
	query func(context.Context, string) error
}

func (r *usageBudgetStatsRepo) GetAPIKeyDashboardStats(ctx context.Context, _ int64) (*usagestats.UserDashboardStats, error) {
	if err := r.query(ctx, "summary"); err != nil {
		return nil, err
	}
	return &usagestats.UserDashboardStats{TodayRequests: 2}, nil
}

func (r *usageBudgetStatsRepo) GetUsageTrendWithFilters(ctx context.Context, _, _ time.Time, _ string, _, _, _, _ int64, _ string, _ *int16, _ *bool, _ *int8) ([]usagestats.TrendDataPoint, error) {
	if err := r.query(ctx, "daily"); err != nil {
		return nil, err
	}
	return []usagestats.TrendDataPoint{{Date: "2026-11-21", Requests: 2}}, nil
}

func (r *usageBudgetStatsRepo) GetModelStatsWithFilters(ctx context.Context, _, _ time.Time, _, _, _, _ int64, _ *int16, _ *bool, _ *int8) ([]usagestats.ModelStat, error) {
	if err := r.query(ctx, "models"); err != nil {
		return nil, err
	}
	return []usagestats.ModelStat{{Model: "gemini-test", Requests: 2}}, nil
}

func TestUsageOptionalStatsShareOneDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name       string
		dailyDelay time.Duration
		complete   bool
	}{
		{name: "all stats available", dailyDelay: 100 * time.Millisecond, complete: true},
		{name: "slow daily stats", dailyDelay: 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls []string
				started := time.Now()
				stats := &usageBudgetStatsRepo{query: func(ctx context.Context, operation string) error {
					calls = append(calls, operation)
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					require.Equal(t, started.Add(2*time.Second), deadline)
					delay := 500 * time.Millisecond
					if operation == "daily" {
						delay = tc.dailyDelay
					}
					select {
					case <-time.After(delay):
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}}
				h := &GatewayHandler{
					userService:  service.NewUserService(&usageWalletUserRepo{events: &calls}, nil, nil, nil),
					usageService: service.NewUsageService(stats, nil, nil, nil),
				}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 7})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})
				h.Usage(c)

				require.Equal(t, http.StatusOK, recorder.Code)
				var result map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &result))
				require.JSONEq(t, "12.5", string(result["balance"]))
				require.Contains(t, result, "usage")
				if tc.complete {
					require.Equal(t, []string{"user", "summary", "daily", "models"}, calls)
					require.Contains(t, result, "daily_usage")
					require.Contains(t, result, "model_stats")
				} else {
					require.Equal(t, 2*time.Second, time.Since(started))
					require.Equal(t, []string{"user", "summary", "daily"}, calls)
					require.NotContains(t, result, "daily_usage")
					require.NotContains(t, result, "model_stats")
				}
			})
		})
	}
}

func TestUsageOmitsAccountCostFromModelStatsAndMarksExhaustedKeyInvalid(t *testing.T) {
	gin.SetMode(gin.TestMode)

	statsRepo := &usageBudgetStatsRepo{query: func(context.Context, string) error { return nil }}
	// Override GetModelStatsWithFilters with non-zero AccountCost via a tiny wrapper.
	costRepo := &usageAccountCostStatsRepo{usageBudgetStatsRepo: statsRepo}
	h := &GatewayHandler{
		usageService: service.NewUsageService(costRepo, nil, nil, nil),
	}

	// 1. Quota-exhausted key: isValid must be false and model_stats must NOT expose account_cost.
	recExhausted := httptest.NewRecorder()
	cExhausted, _ := gin.CreateTestContext(recExhausted)
	cExhausted.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
	cExhausted.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:        7,
		Status:    service.StatusAPIKeyQuotaExhausted,
		Quota:     10,
		QuotaUsed: 10,
	})
	cExhausted.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})
	h.Usage(cExhausted)
	require.Equal(t, http.StatusOK, recExhausted.Code)
	require.NotContains(t, recExhausted.Body.String(), "account_cost")
	require.Contains(t, recExhausted.Body.String(), `"actual_cost":0.05`)

	var exhaustedResp map[string]any
	require.NoError(t, json.Unmarshal(recExhausted.Body.Bytes(), &exhaustedResp))
	require.Equal(t, false, exhaustedResp["isValid"])
	require.Equal(t, service.StatusAPIKeyQuotaExhausted, exhaustedResp["status"])

	// 2. Active quota-limited key with remaining quota: isValid must be true, still omitting account_cost.
	recActive := httptest.NewRecorder()
	cActive, _ := gin.CreateTestContext(recActive)
	cActive.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
	cActive.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:        7,
		Status:    service.StatusAPIKeyActive,
		Quota:     10,
		QuotaUsed: 3,
	})
	cActive.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})
	h.Usage(cActive)
	require.Equal(t, http.StatusOK, recActive.Code)
	require.NotContains(t, recActive.Body.String(), "account_cost")

	var activeResp map[string]any
	require.NoError(t, json.Unmarshal(recActive.Body.Bytes(), &activeResp))
	require.Equal(t, true, activeResp["isValid"])
}

type usageAccountCostStatsRepo struct {
	*usageBudgetStatsRepo
}

func (r *usageAccountCostStatsRepo) GetModelStatsWithFilters(context.Context, time.Time, time.Time, int64, int64, int64, int64, *int16, *bool, *int8) ([]usagestats.ModelStat, error) {
	return []usagestats.ModelStat{{
		Model:       "claude-test",
		Requests:    3,
		TotalTokens: 1200,
		Cost:        1.0,
		ActualCost:  0.05,
		AccountCost: 0.37,
	}}, nil
}
