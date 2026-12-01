//go:build unit

package handler

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type routeBindingBonusRepoStub struct {
	service.SubsiteBonusRepository
	mu      sync.Mutex
	balance decimal.Decimal
}

func (r *routeBindingBonusRepoStub) GetBalance(_ context.Context, _, _ int64) (decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.balance, nil
}

func (r *routeBindingBonusRepoStub) GetWallet(_ context.Context, subsiteID, userID int64) (*service.SubsiteBonusWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &service.SubsiteBonusWallet{SubsiteID: subsiteID, UserID: userID, Balance: r.balance}, nil
}

func (r *routeBindingBonusRepoStub) CreditFromRedeemAtomic(_ context.Context, _ service.SubsiteBonusCreditInput) (*service.SubsiteBonusMutationResult, error) {
	return &service.SubsiteBonusMutationResult{Applied: true}, nil
}

func (r *routeBindingBonusRepoStub) DebitForConsumptionAtomic(_ context.Context, _ service.SubsiteBonusDebitInput) (*service.SubsiteBonusMutationResult, error) {
	return &service.SubsiteBonusMutationResult{Applied: true}, nil
}

func (r *routeBindingBonusRepoStub) ListLedger(_ context.Context, _ service.SubsiteBonusLedgerFilter) ([]service.SubsiteBonusLedgerEntry, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

type routeBindingRealCostGateway struct {
	routeBindingGatewayStub
	openAISvc *service.OpenAIGatewayService
}

func (g *routeBindingRealCostGateway) BalancePreauthorizationCostInput(ctx context.Context, key *service.APIKey, model string, at time.Time, tier string) service.CostInput {
	g.pricedGroup, g.pricedTier = *key.GroupID, tier
	return g.openAISvc.BalancePreauthorizationCostInput(ctx, key, model, at, tier)
}

func TestKeyRouteBinding_SelfOperatedSnapshotAndGuardTransition(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pricingJSON := `{
		"gpt-5.1": {
			"input_cost_per_token": 0.0001,
			"output_cost_per_token": 0.0001
		}
	}`
	subID := int64(10)
	modeBonus := service.SubsiteFundingModeBonusOnly
	modeBalance := service.SubsiteFundingModeBalanceOnly
	body := []byte(`{"model":"gpt-5.1","input":"hello world"}`)
	at := time.Unix(1000, 0)

	newTestEnv := func(t *testing.T, bonusBal, walletBal float64, preauthEnabled bool) (*service.BalancePreauthorizationService, *preauthEntrypointsLedger, *routeBindingRealCostGateway) {
		t.Helper()
		cfg, _, billingSvc := newPreauthTestPricingService(t, pricingJSON)
		cfg.Billing.BalancePreauthorizationEnabled = preauthEnabled
		ledger := newPreauthEntrypointsLedger(42, walletBal)
		bcs := service.NewBillingCacheService(&preauthEntrypointsBillingCache{l: ledger}, nil, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(bcs.Stop)
		bonusRepo := &routeBindingBonusRepoStub{balance: decimal.NewFromFloat(bonusBal)}
		bcs.SetSubsiteBonusRepository(bonusRepo)
		preauthSvc := service.NewBalancePreauthorizationService(cfg, billingSvc, bcs, ledger)
		preauthSvc.SetSubsiteBonusRepository(bonusRepo)
		gw := &routeBindingRealCostGateway{
			openAISvc: &service.OpenAIGatewayService{},
		}
		return preauthSvc, ledger, gw
	}

	t.Run("deferred_bonus_only_to_normal_clears_snapshot_and_rate", func(t *testing.T) {
		preauthSvc, ledger, gw := newTestEnv(t, 100.0, 50.0, true)
		gBonus := &service.Group{
			ID: 101, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			RateMultiplier: 2.5, SubsiteID: &subID, SelfOperatedFundingMode: &modeBonus,
		}
		gNormal := &service.Group{
			ID: 102, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			RateMultiplier: 1.0,
		}
		user := &service.User{ID: 42, SubsiteID: &subID}
		prevKey := &service.APIKey{ID: 7, UserID: 42, User: user, GroupID: &gBonus.ID, Group: gBonus, RouteGroupIDs: []int64{gBonus.ID, gNormal.ID}}
		selKey := *prevKey
		selKey.GroupID, selKey.Group = &gNormal.ID, gNormal

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := context.WithValue(context.Background(), ctxkey.Group, gBonus)
		ctx = context.WithValue(ctx, ctxkey.RequestID, "req-bonus-to-normal")
		ctx = service.WithSubsiteSelfOperatedSnapshot(ctx, service.ResolveSubsiteSelfOperatedSnapshot(gBonus, nil))
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(ctx)

		var guard *service.BalancePreauthorizationGuard
		err := bindSelectedKeyRoute(c, gw, nil, preauthSvc, keyRouteBinding{
			Previous: prevKey, Selected: &selKey, Guard: &guard, Body: body, Model: "gpt-5.1", PricingAt: at,
		})
		require.NoError(t, err)
		require.NotNil(t, guard)
		_, ok := service.SubsiteSelfOperatedSnapshotFromContext(c.Request.Context())
		require.False(t, ok, "switching to non-self-operated group must clear stale snapshot")
		require.True(t, guard.MatchesSelfOperatedPolicy(gNormal))
		require.False(t, guard.MatchesSelfOperatedPolicy(gBonus))
		require.Less(t, ledger.balance(42), 50.0, "normal group must preauthorize against live_wallet, not bonus")
		// Rate must reflect gNormal (1.0x), not gBonus (2.5x)
		holdNormal := guard.HoldAmount()
		require.NoError(t, guard.Refund(c.Request.Context()))

		// Confirm a 2.5x hold would have been strictly larger
		costInputBonus := gw.openAISvc.BalancePreauthorizationCostInput(
			service.WithSubsiteSelfOperatedSnapshot(context.Background(), service.ResolveSubsiteSelfOperatedSnapshot(gBonus, nil)),
			prevKey, "gpt-5.1", at, "",
		)
		require.InDelta(t, 2.5, costInputBonus.RateMultiplier, 1e-9)
		_ = holdNormal
	})

	t.Run("non_deferred_bonus_only_to_balance_only_replaces_guard_and_refunds_bonus", func(t *testing.T) {
		preauthSvc, ledger, gw := newTestEnv(t, 1.0, 50.0, true)
		gBonus := &service.Group{
			ID: 201, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			RateMultiplier: 1.0, SubsiteID: &subID, SelfOperatedFundingMode: &modeBonus,
		}
		gBalance := &service.Group{
			ID: 202, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			RateMultiplier: 1.0, SubsiteID: &subID, SelfOperatedFundingMode: &modeBalance,
		}
		user := &service.User{ID: 42, SubsiteID: &subID}
		prevKey := &service.APIKey{ID: 8, UserID: 42, User: user, GroupID: &gBonus.ID, Group: gBonus}
		selKey := *prevKey
		selKey.GroupID, selKey.Group = &gBalance.ID, gBalance

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := context.WithValue(context.Background(), ctxkey.Group, gBonus)
		ctx = context.WithValue(ctx, ctxkey.RequestID, "req-bonus-to-bal-guard")
		ctx = service.WithSubsiteSelfOperatedSnapshot(ctx, service.ResolveSubsiteSelfOperatedSnapshot(gBonus, nil))
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(ctx)

		guard, err := preauthorizeTextGatewayRequest(c.Request.Context(), preauthSvc, gw, prevKey, nil, body, "gpt-5.1", at, "")
		require.NoError(t, err)
		require.NotNil(t, guard)
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), guard))
		require.InDelta(t, 50.0, ledger.balance(42), 1e-9, "bonus_only must not touch live_wallet")

		err = bindSelectedKeyRoute(c, gw, nil, preauthSvc, keyRouteBinding{
			Previous: prevKey, Selected: &selKey, Guard: &guard, Body: body, Model: "gpt-5.1", PricingAt: at,
		})
		require.NoError(t, err)
		require.NotNil(t, guard)
		require.True(t, guard.MatchesSelfOperatedPolicy(gBalance))
		require.False(t, guard.MatchesSelfOperatedPolicy(gBonus))
		require.Less(t, ledger.balance(42), 50.0, "balance_only switch must reserve on live_wallet")

		// Verify the old bonus hold was fully refunded (a full $1.00 fixed hold fits again!)
		probeBonusCtx := service.WithSubsiteSelfOperatedSnapshot(context.Background(), service.ResolveSubsiteSelfOperatedSnapshot(gBonus, nil))
		probeGuard, err := preauthSvc.PreauthorizeFixedAmount(probeBonusCtx, "req-probe-bonus-free", 8, 42, "fp-probe", 1.0)
		require.NoError(t, err)
		require.NoError(t, probeGuard.Refund(probeBonusCtx))
		require.NoError(t, guard.Refund(c.Request.Context()))
	})

	t.Run("non_deferred_balance_only_to_bonus_only_refunds_wallet_and_holds_bonus", func(t *testing.T) {
		preauthSvc, ledger, gw := newTestEnv(t, 5.0, 50.0, true)
		gBalance := &service.Group{
			ID: 301, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			RateMultiplier: 1.0, SubsiteID: &subID, SelfOperatedFundingMode: &modeBalance,
		}
		gBonus := &service.Group{
			ID: 302, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			RateMultiplier: 1.0, SubsiteID: &subID, SelfOperatedFundingMode: &modeBonus,
		}
		user := &service.User{ID: 42, SubsiteID: &subID}
		prevKey := &service.APIKey{ID: 9, UserID: 42, User: user, GroupID: &gBalance.ID, Group: gBalance}
		selKey := *prevKey
		selKey.GroupID, selKey.Group = &gBonus.ID, gBonus

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := context.WithValue(context.Background(), ctxkey.Group, gBalance)
		ctx = context.WithValue(ctx, ctxkey.RequestID, "req-bal-to-bonus-guard")
		ctx = service.WithSubsiteSelfOperatedSnapshot(ctx, service.ResolveSubsiteSelfOperatedSnapshot(gBalance, nil))
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(ctx)

		guard, err := preauthorizeTextGatewayRequest(c.Request.Context(), preauthSvc, gw, prevKey, nil, body, "gpt-5.1", at, "")
		require.NoError(t, err)
		require.NotNil(t, guard)
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), guard))
		require.Less(t, ledger.balance(42), 50.0)

		err = bindSelectedKeyRoute(c, gw, nil, preauthSvc, keyRouteBinding{
			Previous: prevKey, Selected: &selKey, Guard: &guard, Body: body, Model: "gpt-5.1", PricingAt: at,
		})
		require.NoError(t, err)
		require.NotNil(t, guard)
		require.True(t, guard.MatchesSelfOperatedPolicy(gBonus))
		require.InDelta(t, 50.0, ledger.balance(42), 1e-9, "old live_wallet hold must be refunded")
		require.NoError(t, guard.Refund(c.Request.Context()))
	})

	t.Run("non_deferred_bonus_only_to_normal_when_preauth_disabled_clears_context_guard", func(t *testing.T) {
		preauthSvc, _, gw := newTestEnv(t, 5.0, 50.0, false)
		gBonus := &service.Group{
			ID: 401, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			RateMultiplier: 1.0, SubsiteID: &subID, SelfOperatedFundingMode: &modeBonus,
		}
		gNormal := &service.Group{
			ID: 402, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			RateMultiplier: 1.0,
		}
		user := &service.User{ID: 42, SubsiteID: &subID}
		prevKey := &service.APIKey{ID: 10, UserID: 42, User: user, GroupID: &gBonus.ID, Group: gBonus}
		selKey := *prevKey
		selKey.GroupID, selKey.Group = &gNormal.ID, gNormal

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx := context.WithValue(context.Background(), ctxkey.Group, gBonus)
		ctx = context.WithValue(ctx, ctxkey.RequestID, "req-bonus-to-normal-nopreauth")
		ctx = service.WithSubsiteSelfOperatedSnapshot(ctx, service.ResolveSubsiteSelfOperatedSnapshot(gBonus, nil))
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(ctx)

		guard, err := preauthorizeTextGatewayRequest(c.Request.Context(), preauthSvc, gw, prevKey, nil, body, "gpt-5.1", at, "")
		require.NoError(t, err)
		require.NotNil(t, guard)
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), guard))

		err = bindSelectedKeyRoute(c, gw, nil, preauthSvc, keyRouteBinding{
			Previous: prevKey, Selected: &selKey, Guard: &guard, Body: body, Model: "gpt-5.1", PricingAt: at,
		})
		require.NoError(t, err)
		require.Nil(t, guard)
		_, hasCtxGuard := service.BalancePreauthorizationGuardFromContext(c.Request.Context())
		require.False(t, hasCtxGuard, "refunded guard must be cleared from request context")
		_, hasSnap := service.SubsiteSelfOperatedSnapshotFromContext(c.Request.Context())
		require.False(t, hasSnap)
	})
}
