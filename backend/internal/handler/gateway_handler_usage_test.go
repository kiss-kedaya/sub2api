package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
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

type usageCountingUserRepo struct {
	service.UserRepository
	calls   int
	balance float64
}

func (r *usageCountingUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	r.calls++
	return &service.User{ID: id, Balance: r.balance, TokenVersionResolved: true}, nil
}

func (r *usageCountingUserRepo) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}

type usageTeamWalletStubRepo struct {
	service.TeamRepository
	teams        map[int64]*service.Team
	getTeamErr   error
	effective    map[int64]float64
	effectiveErr error
	events       *[]string
	deadline     time.Time
	hasDeadln    bool
}

func (r *usageTeamWalletStubRepo) GetTeamByID(ctx context.Context, teamID int64) (*service.Team, error) {
	if r.events != nil {
		*r.events = append(*r.events, "team_wallet")
	}
	r.deadline, r.hasDeadln = ctx.Deadline()
	if r.getTeamErr != nil {
		return nil, r.getTeamErr
	}
	team, ok := r.teams[teamID]
	if !ok {
		return nil, service.ErrTeamNotFound
	}
	cp := *team
	return &cp, nil
}

func (r *usageTeamWalletStubRepo) GetTeamEffectiveBalance(_ context.Context, teamID int64) (float64, error) {
	if r.effectiveErr != nil {
		return 0, r.effectiveErr
	}
	if v, ok := r.effective[teamID]; ok {
		return v, nil
	}
	team, ok := r.teams[teamID]
	if !ok {
		return 0, service.ErrTeamNotFound
	}
	return team.Balance, nil
}

func TestUsageTeamKeyReturnsTeamWalletNeverPersonalBalance(t *testing.T) {
	gin.SetMode(gin.TestMode)

	events := []string{}
	teamID := int64(501)
	teamRepo := &usageTeamWalletStubRepo{
		teams: map[int64]*service.Team{
			teamID: {ID: teamID, Name: "Prod Team", Status: service.TeamStatusActive, OwnerUserID: 11, Balance: 120.0},
		},
		effective: map[int64]float64{teamID: 88.25},
		events:    &events,
	}

	userRepo := &usageCountingUserRepo{balance: 9999.99}
	requestCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	statsRepo := &usageWalletStatsRepo{events: &events, cancel: cancel}

	apiKeySvc := service.NewAPIKeyService(&keyInfoAPIKeyRepo{}, nil, nil, nil, nil, nil, &config.Config{})
	apiKeySvc.SetTeamDependencies(teamRepo, nil)

	h := &GatewayHandler{
		userService:   service.NewUserService(userRepo, nil, nil, nil),
		apiKeyService: apiKeySvc,
		usageService:  service.NewUsageService(statsRepo, nil, nil, nil),
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil).WithContext(requestCtx)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID:         70,
		UserID:     11,
		Status:     service.StatusAPIKeyActive,
		TeamID:     &teamID,
		Team:       &service.APIKeyTeamContext{ID: teamID, Status: service.TeamStatusActive, Balance: 10.0},
		TeamMember: &service.APIKeyTeamMemberContext{ID: 1, Role: service.TeamRoleOwner, Status: service.TeamMemberStatusActive},
		User:       &service.User{ID: 11, Status: service.StatusActive, Balance: 9999.99},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})

	started := time.Now()
	h.Usage(c)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t, 0, userRepo.calls, "team key /v1/usage must never query personal user wallet")
	require.Equal(t, []string{"team_wallet", "stats"}, events)
	require.True(t, teamRepo.hasDeadln)
	require.WithinDuration(t, started.Add(5*time.Second), teamRepo.deadline, time.Second)
	require.NotContains(t, recorder.Body.String(), "9999.99")
	require.JSONEq(t, `{"mode":"unrestricted","isValid":true,"planName":"团队钱包","remaining":88.25,"unit":"USD","balance":88.25}`, recorder.Body.String())
}

func TestUsageTeamKeyFailsClosedOnTeamWalletErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	teamID := int64(999)
	makeTeamKey := func() *service.APIKey {
		return &service.APIKey{
			ID:         71,
			UserID:     11,
			Status:     service.StatusAPIKeyActive,
			TeamID:     &teamID,
			Team:       &service.APIKeyTeamContext{ID: teamID, Status: service.TeamStatusActive},
			TeamMember: &service.APIKeyTeamMemberContext{ID: 1, Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive},
			User:       &service.User{ID: 11, Status: service.StatusActive, Balance: 7777.77},
		}
	}

	t.Run("team not found fails closed with 404", func(t *testing.T) {
		userRepo := &usageCountingUserRepo{balance: 7777.77}
		teamRepo := &usageTeamWalletStubRepo{teams: map[int64]*service.Team{}}
		apiKeySvc := service.NewAPIKeyService(&keyInfoAPIKeyRepo{}, nil, nil, nil, nil, nil, &config.Config{})
		apiKeySvc.SetTeamDependencies(teamRepo, nil)
		h := &GatewayHandler{
			userService:   service.NewUserService(userRepo, nil, nil, nil),
			apiKeyService: apiKeySvc,
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware.ContextKeyAPIKey), makeTeamKey())
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})

		h.Usage(c)
		require.Equal(t, http.StatusNotFound, rec.Code)
		require.Equal(t, 0, userRepo.calls)
		require.NotContains(t, rec.Body.String(), "7777.77")
	})

	t.Run("db error fails closed with 500", func(t *testing.T) {
		userRepo := &usageCountingUserRepo{balance: 7777.77}
		teamRepo := &usageTeamWalletStubRepo{
			teams:      map[int64]*service.Team{},
			getTeamErr: errors.New("db unavailable"),
		}
		apiKeySvc := service.NewAPIKeyService(&keyInfoAPIKeyRepo{}, nil, nil, nil, nil, nil, &config.Config{})
		apiKeySvc.SetTeamDependencies(teamRepo, nil)
		h := &GatewayHandler{
			userService:   service.NewUserService(userRepo, nil, nil, nil),
			apiKeyService: apiKeySvc,
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware.ContextKeyAPIKey), makeTeamKey())
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})

		h.Usage(c)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, 0, userRepo.calls)
		require.NotContains(t, rec.Body.String(), "7777.77")
	})

	t.Run("nil apiKeyService fails closed with 500", func(t *testing.T) {
		userRepo := &usageCountingUserRepo{balance: 7777.77}
		h := &GatewayHandler{
			userService: service.NewUserService(userRepo, nil, nil, nil),
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware.ContextKeyAPIKey), makeTeamKey())
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})

		h.Usage(c)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, 0, userRepo.calls)
		require.NotContains(t, rec.Body.String(), "7777.77")
	})

	t.Run("effective balance error fails closed with 500", func(t *testing.T) {
		userRepo := &usageCountingUserRepo{balance: 7777.77}
		teamRepo := &usageTeamWalletStubRepo{
			teams: map[int64]*service.Team{
				teamID: {ID: teamID, Name: "Team", Status: service.TeamStatusActive, Balance: 50.0},
			},
			effectiveErr: errors.New("settlement ledger unavailable"),
		}
		apiKeySvc := service.NewAPIKeyService(&keyInfoAPIKeyRepo{}, nil, nil, nil, nil, nil, &config.Config{})
		apiKeySvc.SetTeamDependencies(teamRepo, nil)
		h := &GatewayHandler{
			userService:   service.NewUserService(userRepo, nil, nil, nil),
			apiKeyService: apiKeySvc,
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware.ContextKeyAPIKey), makeTeamKey())
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})

		h.Usage(c)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, 0, userRepo.calls)
		require.NotContains(t, rec.Body.String(), "7777.77")
	})

	t.Run("direct usageUnrestricted call with personal latestUser never leaks creator balance", func(t *testing.T) {
		h := &GatewayHandler{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)

		h.usageUnrestricted(
			c,
			context.Background(),
			makeTeamKey(),
			middleware.AuthSubject{UserID: 11},
			&service.User{ID: 11, Balance: 7777.77},
			nil,
			nil,
			nil,
		)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.NotContains(t, rec.Body.String(), "7777.77")
	})
}

func TestUsageTeamKeyIsValidReflectsTeamStatusBudgetAndMemberQuota(t *testing.T) {
	gin.SetMode(gin.TestMode)

	now := time.Now()
	recentWin := now.Add(-time.Hour)
	expiredDailyWin := now.Add(-25 * time.Hour)
	dailyLimit := 20.0
	monthlyLimit := 100.0
	teamID := int64(502)

	teamRepo := &usageTeamWalletStubRepo{
		teams: map[int64]*service.Team{
			teamID: {ID: teamID, Name: "Budget Team", Status: service.TeamStatusActive, OwnerUserID: 11, Balance: 55.5},
		},
	}

	apiKeySvc := service.NewAPIKeyService(&keyInfoAPIKeyRepo{}, nil, nil, nil, nil, nil, &config.Config{})
	apiKeySvc.SetTeamDependencies(teamRepo, nil)
	h := &GatewayHandler{apiKeyService: apiKeySvc}

	cases := []struct {
		name      string
		mutate    func(*service.APIKey)
		wantValid bool
	}{
		{
			name:      "active team and active member within limits",
			mutate:    func(*service.APIKey) {},
			wantValid: true,
		},
		{
			name:      "team context missing",
			mutate:    func(k *service.APIKey) { k.Team = nil },
			wantValid: false,
		},
		{
			name:      "team disabled",
			mutate:    func(k *service.APIKey) { k.Team.Status = service.TeamStatusDisabled },
			wantValid: false,
		},
		{
			name:      "team member context missing",
			mutate:    func(k *service.APIKey) { k.TeamMember = nil },
			wantValid: false,
		},
		{
			name:      "team member suspended",
			mutate:    func(k *service.APIKey) { k.TeamMember.Status = service.TeamMemberStatusSuspended },
			wantValid: false,
		},
		{
			name: "team member quota exhausted",
			mutate: func(k *service.APIKey) {
				k.TeamMember.QuotaLimit = 10
				k.TeamMember.QuotaUsed = 10
			},
			wantValid: false,
		},
		{
			name: "team daily budget exhausted",
			mutate: func(k *service.APIKey) {
				k.Team.DailyLimitUSD = &dailyLimit
				k.Team.DailyUsageUSD = 20
				k.Team.DailyWindowStart = &recentWin
			},
			wantValid: false,
		},
		{
			name: "team monthly budget exhausted",
			mutate: func(k *service.APIKey) {
				k.Team.MonthlyLimitUSD = &monthlyLimit
				k.Team.MonthlyUsageUSD = 100
				k.Team.MonthlyWindowStart = &recentWin
			},
			wantValid: false,
		},
		{
			name: "team daily budget window expired is valid again",
			mutate: func(k *service.APIKey) {
				k.Team.DailyLimitUSD = &dailyLimit
				k.Team.DailyUsageUSD = 20
				k.Team.DailyWindowStart = &expiredDailyWin
			},
			wantValid: true,
		},
	}

	for _, mode := range []string{"unrestricted", "quota_limited"} {
		for _, tc := range cases {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				key := &service.APIKey{
					ID:         72,
					UserID:     11,
					Status:     service.StatusAPIKeyActive,
					TeamID:     &teamID,
					Team:       &service.APIKeyTeamContext{ID: teamID, Status: service.TeamStatusActive, Balance: 55.5},
					TeamMember: &service.APIKeyTeamMemberContext{ID: 1, Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive, QuotaLimit: 50, QuotaUsed: 5},
				}
				if mode == "quota_limited" {
					key.Quota = 25
					key.QuotaUsed = 2
				}
				tc.mutate(key)

				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
				c.Set(string(middleware.ContextKeyAPIKey), key)
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 11})

				h.Usage(c)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

				var body map[string]any
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				require.Equal(t, mode, body["mode"])
				require.Equal(t, tc.wantValid, body["isValid"])
				if mode == "unrestricted" {
					require.Equal(t, "团队钱包", body["planName"])
					require.EqualValues(t, 55.5, body["balance"])
					require.EqualValues(t, 55.5, body["remaining"])
				}
			})
		}
	}
}

func TestUsageSubscriptionLazyResetCalendarAnchoredWeeklyAndMonthly(t *testing.T) {
	gin.SetMode(gin.TestMode)

	now := timezone.Now()
	midnight := timezone.StartOfDay(now)
	yesterdayMidnight := midnight.AddDate(0, 0, -1)
	dailyLimit := 10.0
	weeklyLimit := 20.0
	monthlyLimit := 100.0

	t.Run("calendar mode lazy resets rolled-over daily without mutating caller subscription", func(t *testing.T) {
		sub := &service.UserSubscription{
			ID:                 1,
			UserID:             7,
			GroupID:            5,
			Status:             service.SubscriptionStatusActive,
			StartsAt:           now.Add(-10 * 24 * time.Hour),
			ExpiresAt:          now.Add(20 * 24 * time.Hour),
			DailyUsageUSD:      10,
			WeeklyUsageUSD:     18,
			MonthlyUsageUSD:    25,
			DailyWindowStart:   &yesterdayMidnight,
			WeeklyWindowStart:  timePtr(now.Add(-2 * 24 * time.Hour)),
			MonthlyWindowStart: timePtr(now.Add(-5 * 24 * time.Hour)),
		}
		group := &service.Group{
			ID:               5,
			Name:             "Calendar Plan",
			SubscriptionType: service.SubscriptionTypeSubscription,
			DailyLimitUSD:    &dailyLimit,
			WeeklyLimitUSD:   &weeklyLimit,
			MonthlyLimitUSD:  &monthlyLimit,
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware.ContextKeySubscription), sub)

		h := &GatewayHandler{}
		h.usageUnrestricted(c, context.Background(), &service.APIKey{Status: service.StatusAPIKeyActive, Group: group}, middleware.AuthSubject{UserID: 7}, nil, nil, nil, nil)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Remaining    float64 `json:"remaining"`
			Subscription struct {
				DailyUsageUSD    float64    `json:"daily_usage_usd"`
				WeeklyUsageUSD   float64    `json:"weekly_usage_usd"`
				MonthlyUsageUSD  float64    `json:"monthly_usage_usd"`
				DailyWindowStart *time.Time `json:"daily_window_start"`
				DailyResetMode   string     `json:"daily_reset_mode"`
			} `json:"subscription"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.InDelta(t, 2.0, body.Remaining, 1e-9, "daily rolled over to 10 remaining, weekly 2 remaining is tightest")
		require.Zero(t, body.Subscription.DailyUsageUSD)
		require.InDelta(t, 18.0, body.Subscription.WeeklyUsageUSD, 1e-9)
		require.InDelta(t, 25.0, body.Subscription.MonthlyUsageUSD, 1e-9)
		require.NotNil(t, body.Subscription.DailyWindowStart)
		require.True(t, yesterdayMidnight.Equal(*body.Subscription.DailyWindowStart))
		require.Equal(t, service.DailyResetModeCalendar, body.Subscription.DailyResetMode)
		require.InDelta(t, 10.0, sub.DailyUsageUSD, 1e-9, "lazy reset must operate on a copy without mutating caller subscription")
	})

	t.Run("anchored_24h before 24h stays used even when sub.Group is nil", func(t *testing.T) {
		start := now.Add(-14 * time.Hour)
		sub := &service.UserSubscription{
			ID:               2,
			UserID:           7,
			GroupID:          6,
			Status:           service.SubscriptionStatusActive,
			StartsAt:         start,
			ExpiresAt:        start.Add(48 * time.Hour),
			DailyUsageUSD:    10,
			DailyWindowStart: &start,
		}
		group := &service.Group{
			ID:               6,
			Name:             "Anchored Plan",
			SubscriptionType: service.SubscriptionTypeSubscription,
			DailyResetMode:   service.DailyResetModeAnchored24h,
			DailyLimitUSD:    &dailyLimit,
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware.ContextKeySubscription), sub)

		h := &GatewayHandler{}
		h.usageUnrestricted(c, context.Background(), &service.APIKey{Status: service.StatusAPIKeyActive, Group: group}, middleware.AuthSubject{UserID: 7}, nil, nil, nil, nil)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Remaining    float64 `json:"remaining"`
			Subscription struct {
				DailyUsageUSD    float64    `json:"daily_usage_usd"`
				DailyWindowStart *time.Time `json:"daily_window_start"`
				DailyResetMode   string     `json:"daily_reset_mode"`
			} `json:"subscription"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Zero(t, body.Remaining)
		require.InDelta(t, 10.0, body.Subscription.DailyUsageUSD, 1e-9)
		require.NotNil(t, body.Subscription.DailyWindowStart)
		require.True(t, start.Equal(*body.Subscription.DailyWindowStart))
		require.Equal(t, service.DailyResetModeAnchored24h, body.Subscription.DailyResetMode)
	})

	t.Run("anchored_24h after 24h lazy resets daily usage and remaining", func(t *testing.T) {
		start := now.Add(-25 * time.Hour)
		sub := &service.UserSubscription{
			ID:               3,
			UserID:           7,
			GroupID:          6,
			Status:           service.SubscriptionStatusActive,
			StartsAt:         start,
			ExpiresAt:        start.Add(48 * time.Hour),
			DailyUsageUSD:    10,
			DailyWindowStart: &start,
		}
		group := &service.Group{
			ID:               6,
			Name:             "Anchored Plan",
			SubscriptionType: service.SubscriptionTypeSubscription,
			DailyResetMode:   service.DailyResetModeAnchored24h,
			DailyLimitUSD:    &dailyLimit,
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware.ContextKeySubscription), sub)

		h := &GatewayHandler{}
		h.usageUnrestricted(c, context.Background(), &service.APIKey{Status: service.StatusAPIKeyActive, Group: group}, middleware.AuthSubject{UserID: 7}, nil, nil, nil, nil)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Remaining    float64 `json:"remaining"`
			Subscription struct {
				DailyUsageUSD    float64    `json:"daily_usage_usd"`
				DailyWindowStart *time.Time `json:"daily_window_start"`
				DailyResetMode   string     `json:"daily_reset_mode"`
			} `json:"subscription"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.InDelta(t, 10.0, body.Remaining, 1e-9)
		require.Zero(t, body.Subscription.DailyUsageUSD)
		require.NotNil(t, body.Subscription.DailyWindowStart)
		require.True(t, start.Equal(*body.Subscription.DailyWindowStart))
		require.Equal(t, service.DailyResetModeAnchored24h, body.Subscription.DailyResetMode)
		require.InDelta(t, 10.0, sub.DailyUsageUSD, 1e-9)
	})

	t.Run("rolled-over weekly and monthly windows lazy reset via handler and direct calculateSubscriptionRemaining", func(t *testing.T) {
		weeklyStart := now.Add(-8 * 24 * time.Hour)
		monthlyStart := now.Add(-31 * 24 * time.Hour)
		sub := &service.UserSubscription{
			ID:                 4,
			UserID:             7,
			GroupID:            7,
			Status:             service.SubscriptionStatusActive,
			StartsAt:           now.Add(-40 * 24 * time.Hour),
			ExpiresAt:          now.Add(20 * 24 * time.Hour),
			DailyUsageUSD:      10,
			WeeklyUsageUSD:     20,
			MonthlyUsageUSD:    100,
			DailyWindowStart:   &yesterdayMidnight,
			WeeklyWindowStart:  &weeklyStart,
			MonthlyWindowStart: &monthlyStart,
		}
		group := &service.Group{
			ID:               7,
			Name:             "All Rolled",
			SubscriptionType: service.SubscriptionTypeSubscription,
			DailyLimitUSD:    &dailyLimit,
			WeeklyLimitUSD:   &weeklyLimit,
			MonthlyLimitUSD:  &monthlyLimit,
		}

		h := &GatewayHandler{}
		require.InDelta(t, 10.0, h.calculateSubscriptionRemaining(group, sub), 1e-9)
		require.InDelta(t, 10.0, sub.DailyUsageUSD, 1e-9)
		require.InDelta(t, 20.0, sub.WeeklyUsageUSD, 1e-9)
		require.InDelta(t, 100.0, sub.MonthlyUsageUSD, 1e-9)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		c.Set(string(middleware.ContextKeySubscription), sub)
		h.usageUnrestricted(c, context.Background(), &service.APIKey{Status: service.StatusAPIKeyActive, Group: group}, middleware.AuthSubject{UserID: 7}, nil, nil, nil, nil)

		require.Equal(t, http.StatusOK, rec.Code)
		var body struct {
			Remaining    float64 `json:"remaining"`
			Subscription struct {
				DailyUsageUSD   float64 `json:"daily_usage_usd"`
				WeeklyUsageUSD  float64 `json:"weekly_usage_usd"`
				MonthlyUsageUSD float64 `json:"monthly_usage_usd"`
			} `json:"subscription"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.InDelta(t, 10.0, body.Remaining, 1e-9)
		require.Zero(t, body.Subscription.DailyUsageUSD)
		require.Zero(t, body.Subscription.WeeklyUsageUSD)
		require.Zero(t, body.Subscription.MonthlyUsageUSD)
	})

	t.Run("deterministic cross-midnight anchored_24h vs calendar and one-time card boundaries", func(t *testing.T) {
		loc := timezone.Location()
		// Sub started yesterday 14:00; evaluation at today 02:00 (crossed calendar midnight, only 12h elapsed).
		startsAt := time.Date(2026, time.August, 10, 14, 0, 0, 0, loc)
		evalCrossMidnight := time.Date(2026, time.August, 11, 2, 0, 0, 0, loc)
		evalAfter24h := time.Date(2026, time.August, 11, 14, 0, 0, 0, loc)
		expiresMultiDay := startsAt.Add(72 * time.Hour)
		expiresOneDay := startsAt.Add(24 * time.Hour)

		anchoredGroup := &service.Group{
			ID:               8,
			SubscriptionType: service.SubscriptionTypeSubscription,
			DailyResetMode:   service.DailyResetModeAnchored24h,
			DailyLimitUSD:    &dailyLimit,
		}
		calendarGroup := &service.Group{
			ID:               9,
			SubscriptionType: service.SubscriptionTypeSubscription,
			DailyResetMode:   service.DailyResetModeCalendar,
			DailyLimitUSD:    &dailyLimit,
		}

		subAnchored := &service.UserSubscription{
			StartsAt:         startsAt,
			ExpiresAt:        expiresMultiDay,
			DailyUsageUSD:    10,
			DailyWindowStart: &startsAt,
		}
		h := &GatewayHandler{}
		// Crossed midnight (12h elapsed): anchored_24h MUST NOT reset, calendar MUST reset.
		require.Zero(t, h.calculateSubscriptionRemainingAt(anchoredGroup, subAnchored, evalCrossMidnight))
		require.InDelta(t, 10.0, h.calculateSubscriptionRemainingAt(calendarGroup, subAnchored, evalCrossMidnight), 1e-9)
		// Exactly 24h elapsed: anchored_24h MUST reset.
		require.InDelta(t, 10.0, h.calculateSubscriptionRemainingAt(anchoredGroup, subAnchored, evalAfter24h), 1e-9)

		// One-day card (ExpiresAt == StartsAt + 24h): MUST NOT reset across midnight even in calendar mode.
		subOneDay := &service.UserSubscription{
			StartsAt:         startsAt,
			ExpiresAt:        expiresOneDay,
			DailyUsageUSD:    10,
			DailyWindowStart: &startsAt,
		}
		require.Zero(t, h.calculateSubscriptionRemainingAt(calendarGroup, subOneDay, evalCrossMidnight))

		// Expired subscription: MUST NOT reset daily, weekly, or monthly counters even when
		// WeeklyResetTime()/MonthlyResetTime() fell before ExpiresAt.
		require.Zero(t, h.calculateSubscriptionRemainingAt(calendarGroup, subAnchored, expiresMultiDay.Add(time.Hour)))

		expiredWeeklySub := &service.UserSubscription{
			StartsAt:           time.Date(2026, time.August, 1, 0, 0, 0, 0, loc),
			ExpiresAt:          time.Date(2026, time.August, 10, 0, 0, 0, 0, loc),
			Status:             service.SubscriptionStatusActive,
			WeeklyUsageUSD:     20,
			WeeklyWindowStart:  timePtr(time.Date(2026, time.August, 1, 0, 0, 0, 0, loc)),
			MonthlyUsageUSD:    100,
			MonthlyWindowStart: timePtr(time.Date(2026, time.July, 1, 0, 0, 0, 0, loc)),
		}
		weeklyMonthlyGroup := &service.Group{
			ID:               10,
			SubscriptionType: service.SubscriptionTypeSubscription,
			WeeklyLimitUSD:   &weeklyLimit,
			MonthlyLimitUSD:  &monthlyLimit,
		}
		evalAfterExpiry := time.Date(2026, time.August, 12, 0, 0, 0, 0, loc)
		effectiveExpired := lazyResetSubscriptionUsageAt(weeklyMonthlyGroup, expiredWeeklySub, evalAfterExpiry)
		require.InDelta(t, 20.0, effectiveExpired.WeeklyUsageUSD, 1e-9, "expired sub must not lazy-reset weekly counter")
		require.InDelta(t, 100.0, effectiveExpired.MonthlyUsageUSD, 1e-9, "expired sub must not lazy-reset monthly counter")
		require.Zero(t, h.calculateSubscriptionRemainingAt(weeklyMonthlyGroup, expiredWeeklySub, evalAfterExpiry))

		// Revoked/deleted subscription with future ExpiresAt MUST NOT lazy-reset counters.
		deletedAt := evalCrossMidnight.Add(-time.Hour)
		for _, tc := range []struct {
			name   string
			mutate func(*service.UserSubscription)
		}{
			{name: "revoked status", mutate: func(s *service.UserSubscription) { s.Status = service.SubscriptionStatusRevoked }},
			{name: "expired status", mutate: func(s *service.UserSubscription) { s.Status = service.SubscriptionStatusExpired }},
			{name: "soft deleted", mutate: func(s *service.UserSubscription) { s.DeletedAt = &deletedAt }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s := &service.UserSubscription{
					StartsAt:         startsAt,
					ExpiresAt:        expiresMultiDay,
					Status:           service.SubscriptionStatusActive,
					DailyUsageUSD:    10,
					DailyWindowStart: &startsAt,
				}
				tc.mutate(s)
				eff := lazyResetSubscriptionUsageAt(calendarGroup, s, evalCrossMidnight)
				require.InDelta(t, 10.0, eff.DailyUsageUSD, 1e-9)
				require.Zero(t, h.calculateSubscriptionRemainingAt(calendarGroup, s, evalCrossMidnight))
			})
		}

		// UTC-persisted DailyWindowStart evaluated across server-timezone midnight:
		// startsAtUTC is yesterday 22:00 in server loc (same instant stored in UTC).
		local22 := time.Date(2026, time.August, 10, 22, 0, 0, 0, loc)
		startsAtUTC := local22.UTC()
		evalThreeHoursLater := local22.Add(3 * time.Hour) // 01:00 next day in server loc
		subUTC := &service.UserSubscription{
			StartsAt:         startsAtUTC,
			ExpiresAt:        startsAtUTC.Add(72 * time.Hour),
			Status:           service.SubscriptionStatusActive,
			DailyUsageUSD:    10,
			DailyWindowStart: &startsAtUTC,
		}
		require.InDelta(t, 10.0, h.calculateSubscriptionRemainingAt(calendarGroup, subUTC, evalThreeHoursLater), 1e-9, "calendar mode resets across configured-timezone midnight even when DailyWindowStart is UTC")
		require.Zero(t, h.calculateSubscriptionRemainingAt(anchoredGroup, subUTC, evalThreeHoursLater), "anchored_24h stays in window 1 after only 3h even across midnight")
		require.InDelta(t, 10.0, h.calculateSubscriptionRemainingAt(anchoredGroup, subUTC, startsAtUTC.Add(24*time.Hour)), 1e-9, "anchored_24h resets at exact 24h anchor")
	})
}

type usageAuthKeyRepo struct {
	service.APIKeyRepository
	keys map[string]*service.APIKey
}

func (r *usageAuthKeyRepo) GetByKeyForAuth(_ context.Context, key string) (*service.APIKey, error) {
	if k, ok := r.keys[key]; ok {
		cp := *k
		return &cp, nil
	}
	return nil, service.ErrAPIKeyNotFound
}

func (r *usageAuthKeyRepo) UpdateLastUsed(context.Context, int64, time.Time) error {
	return nil
}

func TestUsageAndKeyInfoTeamKeyThroughAuthMiddlewareSkipBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sharedKeyInfoCache = keyInfoCache{}

	now := time.Now()
	recentWin := now.Add(-30 * time.Minute)
	dailyLimit := 20.0

	teamID := int64(503)
	teamRepo := &usageTeamWalletStubRepo{
		teams: map[int64]*service.Team{
			teamID: {ID: teamID, Name: "MW Team", Status: service.TeamStatusActive, OwnerUserID: 11, Balance: 95.0},
		},
		effective: map[int64]float64{teamID: 88.25},
	}

	groupID := int64(1)
	group := &service.Group{
		ID:               groupID,
		Name:             "Standard Group",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		Hydrated:         true,
	}

	const memberQuotaKeyToken = "test-key-must-not-leak-member-quota"
	const teamBudgetKeyToken = "test-key-must-not-leak-team-budget"
	const disabledTeamKeyToken = "test-key-must-not-leak-team-disabled"

	authRepo := &usageAuthKeyRepo{
		keys: map[string]*service.APIKey{
			memberQuotaKeyToken: {
				ID:         81,
				UserID:     11,
				Name:       "team-key-member-exhausted",
				KeyPrefix:  "testkey1",
				Status:     service.StatusAPIKeyActive,
				GroupID:    &groupID,
				Group:      group,
				TeamID:     &teamID,
				Team:       &service.APIKeyTeamContext{ID: teamID, Status: service.TeamStatusActive, Balance: 88.25},
				TeamMember: &service.APIKeyTeamMemberContext{ID: 1, Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive, QuotaLimit: 10, QuotaUsed: 10},
				User:       &service.User{ID: 11, Role: service.RoleUser, Status: service.StatusActive, Balance: 9999.99},
			},
			teamBudgetKeyToken: {
				ID:        82,
				UserID:    11,
				Name:      "team-key-budget-exhausted",
				KeyPrefix: "testkey2",
				Status:    service.StatusAPIKeyActive,
				GroupID:   &groupID,
				Group:     group,
				TeamID:    &teamID,
				Team: &service.APIKeyTeamContext{
					ID:               teamID,
					Status:           service.TeamStatusActive,
					Balance:          88.25,
					DailyLimitUSD:    &dailyLimit,
					DailyUsageUSD:    20,
					DailyWindowStart: &recentWin,
				},
				TeamMember: &service.APIKeyTeamMemberContext{ID: 1, Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive, QuotaLimit: 100, QuotaUsed: 1},
				User:       &service.User{ID: 11, Role: service.RoleUser, Status: service.StatusActive, Balance: 9999.99},
			},
			disabledTeamKeyToken: {
				ID:         83,
				UserID:     11,
				Name:       "team-key-disabled-team",
				KeyPrefix:  "testkey3",
				Status:     service.StatusAPIKeyActive,
				GroupID:    &groupID,
				Group:      group,
				TeamID:     &teamID,
				Team:       &service.APIKeyTeamContext{ID: teamID, Status: service.TeamStatusDisabled, Balance: 88.25},
				TeamMember: &service.APIKeyTeamMemberContext{ID: 1, Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive},
				User:       &service.User{ID: 11, Role: service.RoleUser, Status: service.StatusActive, Balance: 9999.99},
			},
		},
	}

	userRepo := &usageCountingUserRepo{balance: 9999.99}
	groupRepo := &keyInfoGroupRepo{active: []service.Group{*group}}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	apiKeySvc := service.NewAPIKeyService(authRepo, userRepo, groupRepo, keyInfoSubRepo{}, nil, nil, cfg)
	apiKeySvc.SetTeamDependencies(teamRepo, nil)

	h := &GatewayHandler{
		userService:   service.NewUserService(userRepo, nil, nil, nil),
		apiKeyService: apiKeySvc,
		cfg:           cfg,
	}

	router := gin.New()
	router.Use(gin.HandlerFunc(middleware.NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)))
	router.GET("/v1/usage", h.Usage)
	router.GET("/v1/sub2api/key", h.KeyInfo)

	doGet := func(path, token string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Member quota exhausted: skipBilling lets request reach handlers; both report unusable/invalid and never leak creator balance.
	recUsage := doGet("/v1/usage", memberQuotaKeyToken)
	require.Equal(t, http.StatusOK, recUsage.Code, recUsage.Body.String())
	require.NotContains(t, recUsage.Body.String(), "9999.99")
	require.JSONEq(t, `{"mode":"unrestricted","isValid":false,"planName":"团队钱包","remaining":88.25,"unit":"USD","balance":88.25}`, recUsage.Body.String())

	recKey := doGet("/v1/sub2api/key", memberQuotaKeyToken)
	require.Equal(t, http.StatusOK, recKey.Code, recKey.Body.String())
	var keyBody map[string]any
	require.NoError(t, json.Unmarshal(recKey.Body.Bytes(), &keyBody))
	require.Equal(t, false, keyBody["is_usable"])
	require.Equal(t, "team_member_quota_exhausted", keyBody["unusable_cause"])

	// 2. Team budget exhausted: skipBilling lets request reach handlers; both report unusable/invalid.
	recUsage = doGet("/v1/usage", teamBudgetKeyToken)
	require.Equal(t, http.StatusOK, recUsage.Code, recUsage.Body.String())
	require.NotContains(t, recUsage.Body.String(), "9999.99")
	require.JSONEq(t, `{"mode":"unrestricted","isValid":false,"planName":"团队钱包","remaining":88.25,"unit":"USD","balance":88.25}`, recUsage.Body.String())

	recKey = doGet("/v1/sub2api/key", teamBudgetKeyToken)
	require.Equal(t, http.StatusOK, recKey.Code, recKey.Body.String())
	keyBody = nil
	require.NoError(t, json.Unmarshal(recKey.Body.Bytes(), &keyBody))
	require.Equal(t, false, keyBody["is_usable"])
	require.Equal(t, "team_budget_exhausted", keyBody["unusable_cause"])

	// 3. Disabled team is blocked at base auth before skipBilling.
	recUsage = doGet("/v1/usage", disabledTeamKeyToken)
	require.Equal(t, http.StatusForbidden, recUsage.Code, recUsage.Body.String())
	require.NotContains(t, recUsage.Body.String(), "9999.99")

	recKey = doGet("/v1/sub2api/key", disabledTeamKeyToken)
	require.Equal(t, http.StatusForbidden, recKey.Code, recKey.Body.String())

	require.Equal(t, 0, userRepo.calls, "personal user repository must never be queried for team keys")
}

type usageActiveSubRepo struct {
	service.UserSubscriptionRepository
	subs map[[2]int64]*service.UserSubscription
}

func (r *usageActiveSubRepo) GetActiveByUserIDAndGroupID(_ context.Context, userID, groupID int64) (*service.UserSubscription, error) {
	if s, ok := r.subs[[2]int64{userID, groupID}]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubscriptionNotFound
}

func TestUsageSubscriptionAnchored24hThroughAuthMiddlewareSkipBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)

	now := timezone.Now()
	dailyLimit := 10.0
	groupID := int64(66)
	group := &service.Group{
		ID:               groupID,
		Name:             "Anchored MW Plan",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeSubscription,
		DailyResetMode:   service.DailyResetModeAnchored24h,
		DailyLimitUSD:    &dailyLimit,
		Hydrated:         true,
	}

	const rolledToken = "test-key-must-not-leak-sub-anchored-rolled"
	const activeToken = "test-key-must-not-leak-sub-anchored-active"

	rolledStart := now.Add(-25 * time.Hour)
	activeStart := now.Add(-12 * time.Hour)

	authRepo := &usageAuthKeyRepo{
		keys: map[string]*service.APIKey{
			rolledToken: {
				ID:      91,
				UserID:  21,
				Status:  service.StatusAPIKeyActive,
				GroupID: &groupID,
				Group:   group,
				User:    &service.User{ID: 21, Role: service.RoleUser, Status: service.StatusActive},
			},
			activeToken: {
				ID:      92,
				UserID:  22,
				Status:  service.StatusAPIKeyActive,
				GroupID: &groupID,
				Group:   group,
				User:    &service.User{ID: 22, Role: service.RoleUser, Status: service.StatusActive},
			},
		},
	}

	// Note: Group is intentionally nil on both stored subscriptions, matching GetActiveSubscription
	// on the /v1/usage skipBilling path where middleware skips ValidateAndCheckLimits.
	subRepo := &usageActiveSubRepo{
		subs: map[[2]int64]*service.UserSubscription{
			{21, groupID}: {
				ID:               101,
				UserID:           21,
				GroupID:          groupID,
				Status:           service.SubscriptionStatusActive,
				StartsAt:         rolledStart,
				ExpiresAt:        rolledStart.Add(72 * time.Hour),
				DailyUsageUSD:    10,
				DailyWindowStart: &rolledStart,
			},
			{22, groupID}: {
				ID:               102,
				UserID:           22,
				GroupID:          groupID,
				Status:           service.SubscriptionStatusActive,
				StartsAt:         activeStart,
				ExpiresAt:        activeStart.Add(72 * time.Hour),
				DailyUsageUSD:    10,
				DailyWindowStart: &activeStart,
			},
		},
	}

	cfg := &config.Config{RunMode: config.RunModeStandard}
	groupRepo := &keyInfoGroupRepo{active: []service.Group{*group}}
	apiKeySvc := service.NewAPIKeyService(authRepo, &usageCountingUserRepo{}, groupRepo, subRepo, nil, nil, cfg)
	subSvc := service.NewSubscriptionService(groupRepo, subRepo, nil, nil, cfg)
	h := &GatewayHandler{apiKeyService: apiKeySvc, cfg: cfg}

	router := gin.New()
	router.Use(gin.HandlerFunc(middleware.NewAPIKeyAuthMiddleware(apiKeySvc, subSvc, cfg)))
	router.GET("/v1/usage", h.Usage)

	doGet := func(token string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/usage", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. After 24h anchor: lazy-zeroed to 0 usage and full remaining, with daily_window_start & daily_reset_mode.
	recRolled := doGet(rolledToken)
	require.Equal(t, http.StatusOK, recRolled.Code, recRolled.Body.String())
	var rolledBody struct {
		Remaining    float64 `json:"remaining"`
		Subscription struct {
			DailyUsageUSD    float64    `json:"daily_usage_usd"`
			DailyWindowStart *time.Time `json:"daily_window_start"`
			DailyResetMode   string     `json:"daily_reset_mode"`
		} `json:"subscription"`
	}
	require.NoError(t, json.Unmarshal(recRolled.Body.Bytes(), &rolledBody))
	require.InDelta(t, 10.0, rolledBody.Remaining, 1e-9)
	require.Zero(t, rolledBody.Subscription.DailyUsageUSD)
	require.NotNil(t, rolledBody.Subscription.DailyWindowStart)
	require.True(t, rolledStart.Equal(*rolledBody.Subscription.DailyWindowStart))
	require.Equal(t, service.DailyResetModeAnchored24h, rolledBody.Subscription.DailyResetMode)

	// 2. Before 24h anchor: stays used even though sub.Group was nil in repository.
	recActive := doGet(activeToken)
	require.Equal(t, http.StatusOK, recActive.Code, recActive.Body.String())
	var activeBody struct {
		Remaining    float64 `json:"remaining"`
		Subscription struct {
			DailyUsageUSD    float64    `json:"daily_usage_usd"`
			DailyWindowStart *time.Time `json:"daily_window_start"`
			DailyResetMode   string     `json:"daily_reset_mode"`
		} `json:"subscription"`
	}
	require.NoError(t, json.Unmarshal(recActive.Body.Bytes(), &activeBody))
	require.Zero(t, activeBody.Remaining)
	require.InDelta(t, 10.0, activeBody.Subscription.DailyUsageUSD, 1e-9)
	require.NotNil(t, activeBody.Subscription.DailyWindowStart)
	require.True(t, activeStart.Equal(*activeBody.Subscription.DailyWindowStart))
	require.Equal(t, service.DailyResetModeAnchored24h, activeBody.Subscription.DailyResetMode)
}
