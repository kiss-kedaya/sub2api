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
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type r4MWSubsiteRepo struct {
	service.SubsiteRepository
	subsites  map[int64]*service.Subsite
	userRates map[int64][]service.SubsiteUserGroupRate
}

func (r *r4MWSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *r4MWSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *r4MWSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteUserGroupRate, error) {
	if r.userRates != nil {
		return append([]service.SubsiteUserGroupRate(nil), r.userRates[subsiteID]...), nil
	}
	return nil, nil
}

func (r *r4MWSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return nil, nil
}

type r4MWBonusRepo struct {
	balance decimal.Decimal
	err     error
}

func (r *r4MWBonusRepo) GetWallet(_ context.Context, subsiteID, userID int64) (*service.SubsiteBonusWallet, error) {
	return &service.SubsiteBonusWallet{SubsiteID: subsiteID, UserID: userID, Balance: r.balance}, r.err
}

func (r *r4MWBonusRepo) GetBalance(_ context.Context, _, _ int64) (decimal.Decimal, error) {
	return r.balance, r.err
}

func (r *r4MWBonusRepo) CreditFromRedeemAtomic(_ context.Context, _ service.SubsiteBonusCreditInput) (*service.SubsiteBonusMutationResult, error) {
	panic("unexpected CreditFromRedeemAtomic")
}

func (r *r4MWBonusRepo) DebitForConsumptionAtomic(_ context.Context, _ service.SubsiteBonusDebitInput) (*service.SubsiteBonusMutationResult, error) {
	panic("unexpected DebitForConsumptionAtomic")
}

func (r *r4MWBonusRepo) ListLedger(_ context.Context, _ service.SubsiteBonusLedgerFilter) ([]service.SubsiteBonusLedgerEntry, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

type r4MWAPIKeyRepo struct {
	service.APIKeyRepository
	keys map[string]*service.APIKey
}

func (r *r4MWAPIKeyRepo) GetByKeyForAuth(_ context.Context, key string) (*service.APIKey, error) {
	if k, ok := r.keys[key]; ok {
		cp := *k
		if k.User != nil {
			u := *k.User
			cp.User = &u
		}
		if k.Group != nil {
			g := *k.Group
			cp.Group = &g
		}
		if k.Team != nil {
			tm := *k.Team
			cp.Team = &tm
		}
		if k.TeamMember != nil {
			mem := *k.TeamMember
			cp.TeamMember = &mem
		}
		return &cp, nil
	}
	return nil, service.ErrAPIKeyNotFound
}

func (r *r4MWAPIKeyRepo) GetByKey(_ context.Context, key string) (*service.APIKey, error) {
	return r.GetByKeyForAuth(context.Background(), key)
}

func (r *r4MWAPIKeyRepo) UpdateLastUsed(_ context.Context, _ int64, _ time.Time) error {
	return nil
}

func TestMiddleware_R4_SelfOperatedAdmissionAndFundingIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subID := int64(10)
	bonusGroupID := int64(501)
	balGroupID := int64(502)
	teamID := int64(88)
	bonusMode := service.SubsiteFundingModeBonusOnly
	balanceMode := service.SubsiteFundingModeBalanceOnly

	subRepo := &r4MWSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: service.SubsiteStatusActive},
		},
	}
	bonusRepo := &r4MWBonusRepo{balance: decimal.Zero}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(bonusRepo)

	buildKey := func(rawKey string, balance float64, gid int64, mode *string, withTeam bool) *service.APIKey {
		u := &service.User{
			ID:          101,
			Role:        service.RoleUser,
			Status:      service.StatusActive,
			Balance:     balance,
			Concurrency: 5,
			SubsiteID:   &subID,
		}
		g := &service.Group{
			ID:                      gid,
			Name:                    "so-group",
			Status:                  service.StatusActive,
			Platform:                service.PlatformOpenAI,
			SubsiteID:               &subID,
			SelfOperatedFundingMode: mode,
			RateMultiplier:          1.5,
			Hydrated:                true,
		}
		k := &service.APIKey{
			ID:      gid,
			UserID:  u.ID,
			Key:     rawKey,
			Status:  service.StatusActive,
			GroupID: &g.ID,
			User:    u,
			Group:   g,
		}
		if withTeam {
			k.TeamID = &teamID
			k.Team = &service.APIKeyTeamContext{ID: teamID, Name: "T1", Status: service.StatusActive, Balance: 100, SubsiteID: &subID}
			k.TeamMember = &service.APIKeyTeamMemberContext{ID: 1, Status: service.StatusActive}
		}
		return k
	}

	keyRepo := &r4MWAPIKeyRepo{
		keys: map[string]*service.APIKey{
			"test-bonus-key":       buildKey("test-bonus-key", 10000, bonusGroupID, &bonusMode, false),
			"test-balance-key":     buildKey("test-balance-key", 0, balGroupID, &balanceMode, false),
			"test-team-on-self-op": buildKey("test-team-on-self-op", 1000, bonusGroupID, &bonusMode, true),
		},
	}

	cfg := &config.Config{RunMode: config.RunModeStandard}
	apiKeySvc := service.NewAPIKeyService(keyRepo, nil, nil, nil, nil, nil, cfg)
	apiKeySvc.SetSubsiteService(subSvc)

	tenantMiddleware := func(c *gin.Context) {
		ctx := service.WithSubsiteTenant(c.Request.Context(), &service.SubsiteTenant{
			ID:          subID,
			OwnerUserID: 1,
			Status:      service.SubsiteStatusActive,
		})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}

	r := gin.New()
	r.Use(tenantMiddleware)
	r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)))
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		snap, ok := service.SubsiteSelfOperatedSnapshotFromContext(c.Request.Context())
		if !ok {
			c.JSON(http.StatusInternalServerError, gin.H{"missing_snapshot": true})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"subsite_id":   snap.SubsiteID,
			"funding_mode": snap.FundingMode,
		})
	})
	r.POST("/messages", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	rg := gin.New()
	rg.Use(tenantMiddleware)
	rg.Use(APIKeyAuthWithSubscriptionGoogle(apiKeySvc, nil, cfg))
	rg.POST("/v1beta/models/gemini-pro:generateContent", func(c *gin.Context) {
		snap, ok := service.SubsiteSelfOperatedSnapshotFromContext(c.Request.Context())
		require.True(t, ok)
		c.JSON(http.StatusOK, gin.H{"funding_mode": snap.FundingMode})
	})

	// 1. bonus_only rejects when bonus == 0 even though users.balance == 10000
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer test-bonus-key")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "Insufficient bonus balance")
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")

	// Bare /messages (non-/v1/ fallback branch) must also never leak "subsite" in error code or message.
	wMsg := httptest.NewRecorder()
	reqMsg := httptest.NewRequest(http.MethodPost, "/messages", nil)
	reqMsg.Header.Set("x-api-key", "test-bonus-key")
	r.ServeHTTP(wMsg, reqMsg)
	require.Equal(t, http.StatusTooManyRequests, wMsg.Code, wMsg.Body.String())
	require.Contains(t, wMsg.Body.String(), "INSUFFICIENT_BONUS_BALANCE")
	require.Contains(t, wMsg.Body.String(), "Insufficient bonus balance")
	require.NotContains(t, strings.ToLower(wMsg.Body.String()), "subsite")

	wG := httptest.NewRecorder()
	reqG := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-pro:generateContent", nil)
	reqG.Header.Set("x-api-key", "test-bonus-key")
	rg.ServeHTTP(wG, reqG)
	require.Equal(t, http.StatusTooManyRequests, wG.Code, wG.Body.String())
	require.Contains(t, wG.Body.String(), "Insufficient bonus balance")
	require.NotContains(t, strings.ToLower(wG.Body.String()), "subsite")

	// 2. When bonus > 0, bonus_only passes (even on L1 auth cache hit!) and attaches snapshot
	bonusRepo.balance = decimal.NewFromFloat(5.0)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer test-bonus-key")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"funding_mode":"bonus_only"`)

	// 3. balance_only rejects when users.balance == 0 even though bonus == 5.0
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer test-balance-key")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())

	// 4. balance_only passes when users.balance > 0 and attaches snapshot
	keyRepo.keys["test-balance-key"].User.Balance = 12.5
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer test-balance-key")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"funding_mode":"balance_only"`)

	// 5. Team API key rejected on self-operated group on both standard & Google middlewares
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer test-team-on-self-op")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "TEAM_GROUP_NOT_SUPPORTED")
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
	require.NotContains(t, strings.ToLower(w.Body.String()), "self-operated")

	wG = httptest.NewRecorder()
	reqG = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-pro:generateContent", nil)
	reqG.Header.Set("x-api-key", "test-team-on-self-op")
	rg.ServeHTTP(wG, reqG)
	require.Equal(t, http.StatusForbidden, wG.Code)
	require.NotContains(t, strings.ToLower(wG.Body.String()), "subsite")
	require.NotContains(t, strings.ToLower(wG.Body.String()), "self-operated")
	_ = time.Second
}

func TestMiddleware_SelfOperatedSnapshotFreezesL2UserGroupRate(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subID := int64(7)
	groupID := int64(229)
	balanceMode := service.SubsiteFundingModeBalanceOnly

	subRepo := &r4MWSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 8299, Status: service.SubsiteStatusActive},
		},
		userRates: map[int64][]service.SubsiteUserGroupRate{
			subID: {
				{SubsiteID: subID, UserID: 14736, GroupID: groupID, RateMultiplier: 0.05},
			},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	buildKey := func(rawKey string, uid int64) *service.APIKey {
		u := &service.User{
			ID:          uid,
			Role:        service.RoleUser,
			Status:      service.StatusActive,
			Balance:     20.0,
			Concurrency: 5,
			SubsiteID:   &subID,
		}
		g := &service.Group{
			ID:                      groupID,
			Name:                    "self-op-0.2x",
			Status:                  service.StatusActive,
			Platform:                service.PlatformOpenAI,
			SubsiteID:               &subID,
			SelfOperatedFundingMode: &balanceMode,
			RateMultiplier:          0.20,
			Hydrated:                true,
		}
		return &service.APIKey{
			ID:      uid,
			UserID:  uid,
			Key:     rawKey,
			Status:  service.StatusActive,
			GroupID: &g.ID,
			User:    u,
			Group:   g,
		}
	}

	keyRepo := &r4MWAPIKeyRepo{
		keys: map[string]*service.APIKey{
			"test-custom-user-key":  buildKey("test-custom-user-key", 14736),
			"test-default-user-key": buildKey("test-default-user-key", 14737),
		},
	}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	apiKeySvc := service.NewAPIKeyService(keyRepo, nil, nil, nil, nil, nil, cfg)
	apiKeySvc.SetSubsiteService(subSvc)

	tenantMW := func(c *gin.Context) {
		ctx := service.WithSubsiteTenant(c.Request.Context(), &service.SubsiteTenant{
			ID:          subID,
			OwnerUserID: 8299,
			Status:      service.SubsiteStatusActive,
		})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}

	var gotStdCustom, gotStdDefault, gotGoogleCustom float64
	r := gin.New()
	r.Use(tenantMW)
	r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)))
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		snap, ok := service.SubsiteSelfOperatedSnapshotFromContext(c.Request.Context())
		require.True(t, ok)
		require.NotNil(t, snap.EffectiveRate)
		if c.GetHeader("X-Which") == "custom" {
			gotStdCustom = *snap.EffectiveRate
		} else {
			gotStdDefault = *snap.EffectiveRate
		}
		c.JSON(http.StatusOK, gin.H{"rate": *snap.EffectiveRate})
	})

	rg := gin.New()
	rg.Use(tenantMW)
	rg.Use(APIKeyAuthWithSubscriptionGoogle(apiKeySvc, nil, cfg))
	rg.POST("/v1beta/models/gemini-pro:generateContent", func(c *gin.Context) {
		snap, ok := service.SubsiteSelfOperatedSnapshotFromContext(c.Request.Context())
		require.True(t, ok)
		require.NotNil(t, snap.EffectiveRate)
		gotGoogleCustom = *snap.EffectiveRate
		c.JSON(http.StatusOK, gin.H{"rate": *snap.EffectiveRate})
	})

	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req1.Header.Set("Authorization", "Bearer test-custom-user-key")
	req1.Header.Set("X-Which", "custom")
	r.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code, w1.Body.String())
	require.InDelta(t, 0.05, gotStdCustom, 1e-12)

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req2.Header.Set("Authorization", "Bearer test-default-user-key")
	req2.Header.Set("X-Which", "default")
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	require.InDelta(t, 0.20, gotStdDefault, 1e-12)

	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-pro:generateContent", nil)
	req3.Header.Set("x-api-key", "test-custom-user-key")
	rg.ServeHTTP(w3, req3)
	require.Equal(t, http.StatusOK, w3.Code, w3.Body.String())
	require.InDelta(t, 0.05, gotGoogleCustom, 1e-12)
}
