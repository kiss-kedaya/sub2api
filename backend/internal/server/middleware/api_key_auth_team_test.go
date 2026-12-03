//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func buildTeamMiddlewareTestKey(teamStatus, memberStatus string, teamSubsite, userSubsite *int64, subType string, teamBal, userBal, memberQuotaLimit, memberQuotaUsed float64, dailyLimit *float64, dailyUsage float64) *service.APIKey {
	teamID := int64(77)
	groupID := int64(5)
	now := time.Now().UTC()
	return &service.APIKey{
		ID:      101,
		UserID:  11,
		TeamID:  &teamID,
		GroupID: &groupID,
		Key:     "test-team-key-must-not-leak",
		Status:  service.StatusActive,
		User: &service.User{
			ID:          11,
			Role:        service.RoleUser,
			Status:      service.StatusActive,
			Balance:     userBal,
			Concurrency: 2,
			SubsiteID:   userSubsite,
		},
		Group: &service.Group{
			ID:               groupID,
			Name:             "team-grp",
			Status:           service.StatusActive,
			Hydrated:         true,
			SubscriptionType: subType,
		},
		Team: &service.APIKeyTeamContext{
			ID:               teamID,
			Name:             "Alpha",
			Status:           teamStatus,
			OwnerUserID:      11,
			SubsiteID:        teamSubsite,
			Balance:          teamBal,
			DailyLimitUSD:    dailyLimit,
			DailyUsageUSD:    dailyUsage,
			DailyWindowStart: &now,
		},
		TeamMember: &service.APIKeyTeamMemberContext{
			ID:         201,
			Role:       service.TeamRoleMember,
			Status:     memberStatus,
			QuotaLimit: memberQuotaLimit,
			QuotaUsed:  memberQuotaUsed,
		},
	}
}

func TestTeamAPIKeyAuth_StandardMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sub1 := int64(1)
	sub2 := int64(2)
	dailyCap := 10.0

	run := func(t *testing.T, cfg *config.Config, key *service.APIKey, path string) (*httptest.ResponseRecorder, *int64) {
		t.Helper()
		repo := &stubApiKeyRepo{
			getByKey: func(_ context.Context, raw string) (*service.APIKey, error) {
				if raw != key.Key {
					return nil, service.ErrAPIKeyNotFound
				}
				cp := *key
				return &cp, nil
			},
		}
		svc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
		r := gin.New()
		r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(svc, nil, cfg)))
		var gotTeamID *int64
		r.Any("/*any", func(c *gin.Context) {
			if v, ok := c.Request.Context().Value(ctxkey.TeamID).(int64); ok {
				gotTeamID = &v
			}
			c.Status(http.StatusOK)
		})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", "Bearer "+key.Key)
		r.ServeHTTP(w, req)
		return w, gotTeamID
	}

	stdCfg := &config.Config{RunMode: config.RunModeStandard}

	t.Run("rejects disabled team", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusDisabled, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 50, 0, 0, 0, nil, 0)
		w, _ := run(t, stdCfg, k, "/v1/messages")
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "TEAM_DISABLED")
	})

	t.Run("rejects inactive member", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusRemoved, nil, nil, service.SubscriptionTypeStandard, 50, 0, 0, 0, nil, 0)
		w, _ := run(t, stdCfg, k, "/v1/messages")
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "TEAM_MEMBER_INACTIVE")
	})

	t.Run("rejects cross-subsite team key", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, &sub1, &sub2, service.SubscriptionTypeStandard, 50, 0, 0, 0, nil, 0)
		w, _ := run(t, stdCfg, k, "/v1/messages")
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "TEAM_SITE_MISMATCH")
		require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
	})

	t.Run("rejects subscription group on team key", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeSubscription, 50, 0, 0, 0, nil, 0)
		w, _ := run(t, stdCfg, k, "/v1/messages")
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "TEAM_SUBSCRIPTION_NOT_SUPPORTED")
	})

	t.Run("rejects member quota exhausted", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 50, 0, 5.0, 5.0, nil, 0)
		w, _ := run(t, stdCfg, k, "/v1/messages")
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Contains(t, w.Body.String(), "TEAM_MEMBER_QUOTA_EXHAUSTED")
	})

	t.Run("rejects team budget exhausted", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 50, 0, 0, 0, &dailyCap, 10.0)
		w, _ := run(t, stdCfg, k, "/v1/messages")
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Contains(t, w.Body.String(), "TEAM_BUDGET_EXHAUSTED")
	})

	t.Run("checks team balance instead of user balance", func(t *testing.T) {
		// Creator has $999 personal balance, team has $0 -> must be rejected with INSUFFICIENT_TEAM_BALANCE.
		kZeroTeam := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 0, 999, 0, 0, nil, 0)
		w, _ := run(t, stdCfg, kZeroTeam, "/v1/messages")
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Contains(t, w.Body.String(), "INSUFFICIENT_TEAM_BALANCE")

		// Creator has $0 personal balance, team has $15 -> must succeed and inject TeamID.
		kFundedTeam := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, &sub1, &sub1, service.SubscriptionTypeStandard, 15, 0, 0, 0, nil, 0)
		w2, gotTeam := run(t, stdCfg, kFundedTeam, "/v1/messages")
		require.Equal(t, http.StatusOK, w2.Code)
		require.NotNil(t, gotTeam)
		require.Equal(t, int64(77), *gotTeam)
	})

	t.Run("simple mode still sets TeamID while skipping balance checks", func(t *testing.T) {
		simpleCfg := &config.Config{RunMode: config.RunModeSimple}
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 0, 0, 0, 0, nil, 0)
		w, gotTeam := run(t, simpleCfg, k, "/v1/messages")
		require.Equal(t, http.StatusOK, w.Code)
		require.NotNil(t, gotTeam)
		require.Equal(t, int64(77), *gotTeam)
	})
}

func TestTeamAPIKeyAuth_GoogleMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sub1 := int64(1)
	sub2 := int64(2)
	dailyCap := 10.0

	run := func(t *testing.T, key *service.APIKey) (*httptest.ResponseRecorder, *int64) {
		t.Helper()
		cfg := &config.Config{RunMode: config.RunModeStandard}
		repo := &stubApiKeyRepo{
			getByKey: func(_ context.Context, raw string) (*service.APIKey, error) {
				if raw != key.Key {
					return nil, service.ErrAPIKeyNotFound
				}
				cp := *key
				return &cp, nil
			},
		}
		svc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
		r := gin.New()
		r.Use(APIKeyAuthWithSubscriptionGoogle(svc, nil, cfg))
		var gotTeamID *int64
		r.POST("/v1beta/models/gemini:generateContent", func(c *gin.Context) {
			if v, ok := c.Request.Context().Value(ctxkey.TeamID).(int64); ok {
				gotTeamID = &v
			}
			c.Status(http.StatusOK)
		})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini:generateContent", nil)
		req.Header.Set("x-goog-api-key", key.Key)
		r.ServeHTTP(w, req)
		return w, gotTeamID
	}

	t.Run("rejects disabled team", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusDisabled, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 50, 0, 0, 0, nil, 0)
		w, _ := run(t, k)
		require.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("rejects inactive member", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusRemoved, nil, nil, service.SubscriptionTypeStandard, 50, 0, 0, 0, nil, 0)
		w, _ := run(t, k)
		require.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("rejects subsite mismatch", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, &sub1, &sub2, service.SubscriptionTypeStandard, 50, 0, 0, 0, nil, 0)
		w, _ := run(t, k)
		require.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("rejects subscription group", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeSubscription, 50, 0, 0, 0, nil, 0)
		w, _ := run(t, k)
		require.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("rejects member quota exhausted", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 50, 0, 2.0, 2.5, nil, 0)
		w, _ := run(t, k)
		require.Equal(t, http.StatusTooManyRequests, w.Code)
	})

	t.Run("rejects team budget exhausted", func(t *testing.T) {
		k := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 50, 0, 0, 0, &dailyCap, 11.0)
		w, _ := run(t, k)
		require.Equal(t, http.StatusTooManyRequests, w.Code)
	})

	t.Run("checks team balance instead of creator balance", func(t *testing.T) {
		kZero := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 0, 500, 0, 0, nil, 0)
		w, _ := run(t, kZero)
		require.Equal(t, http.StatusTooManyRequests, w.Code)

		kOK := buildTeamMiddlewareTestKey(service.TeamStatusActive, service.TeamMemberStatusActive, nil, nil, service.SubscriptionTypeStandard, 20, 0, 0, 0, nil, 0)
		w2, gotTeam := run(t, kOK)
		require.Equal(t, http.StatusOK, w2.Code)
		require.NotNil(t, gotTeam)
		require.Equal(t, int64(77), *gotTeam)
	})
}
