//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func newCurrentUserContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 31})
	return c, recorder
}

// The endpoint is the busiest API route in the product: a second poll inside the
// reuse window must not reach the database again.
func TestGetCurrentUserReusesPayloadInsideTheWindow(t *testing.T) {
	repo := &userHandlerRepoStub{
		user: &service.User{
			ID:       31,
			Email:    "me@example.com",
			Username: "linuxdo-handle",
			Role:     service.RoleUser,
			Status:   service.StatusActive,
		},
	}
	handler := &AuthHandler{userService: service.NewUserService(repo, nil, nil, nil)}
	now := time.Date(2026, 11, 18, 10, 30, 0, 0, time.UTC)
	handler.currentUserCache.now = func() time.Time { return now }

	c1, r1 := newCurrentUserContext(t)
	handler.GetCurrentUser(c1)
	require.Equal(t, http.StatusOK, r1.Code)
	firstCalls := repo.getByIDCalls

	now = now.Add(time.Second)
	c2, r2 := newCurrentUserContext(t)
	handler.GetCurrentUser(c2)
	require.Equal(t, http.StatusOK, r2.Code)

	require.Equal(t, firstCalls, repo.getByIDCalls, "a poll inside the TTL must not query the database again")
	require.JSONEq(t, r1.Body.String(), r2.Body.String(), "cached payload must match the fresh one")
}

// Once the window closes the handler must go back to the database so a balance
// change is visible again.
func TestGetCurrentUserRefreshesAfterTheWindow(t *testing.T) {
	repo := &userHandlerRepoStub{
		user: &service.User{
			ID:       31,
			Email:    "me@example.com",
			Username: "linuxdo-handle",
			Role:     service.RoleUser,
			Status:   service.StatusActive,
		},
	}
	handler := &AuthHandler{userService: service.NewUserService(repo, nil, nil, nil)}
	now := time.Date(2026, 11, 18, 10, 30, 0, 0, time.UTC)
	handler.currentUserCache.now = func() time.Time { return now }

	c1, _ := newCurrentUserContext(t)
	handler.GetCurrentUser(c1)
	firstCalls := repo.getByIDCalls

	now = now.Add(authCurrentUserCacheTTL + time.Second)
	c2, _ := newCurrentUserContext(t)
	handler.GetCurrentUser(c2)

	require.Greater(t, repo.getByIDCalls, firstCalls, "an expired entry must be refetched")
}

func TestCurrentUserCacheKillSwitch(t *testing.T) {
	t.Setenv(authCurrentUserCacheOffEnv, "true")
	cache := &authCurrentUserCache{}
	cache.put(31, &currentUserResponse{RunMode: "standard"})
	if _, ok := cache.get(31); ok {
		t.Fatalf("cache must stay disabled when %s is true", authCurrentUserCacheOffEnv)
	}
}

func TestCurrentUserCacheDropsExpiredEntriesWhenFull(t *testing.T) {
	cache := &authCurrentUserCache{}
	now := time.Date(2026, 11, 18, 10, 30, 0, 0, time.UTC)
	cache.now = func() time.Time { return now }

	// Fill with expired entries plus one live one.
	now = now.Add(authCurrentUserCacheTTL * 2)
	for i := int64(1); i <= 5000; i++ {
		cache.entriesSet(t, i, now.Add(-time.Minute))
	}
	cache.put(9999, &currentUserResponse{RunMode: "standard"})

	if _, ok := cache.get(1); ok {
		t.Fatal("expired entry should have been swept")
	}
	if _, ok := cache.get(9999); !ok {
		t.Fatal("live entry must survive the sweep")
	}
}

func TestCurrentUserCacheIsolatesHostSubsiteContext(t *testing.T) {
	cache := &authCurrentUserCache{}
	cache.putForHostWithVersion(42, 0, &currentUserResponse{RunMode: "main"}, 0)

	gotMain, okMain := cache.getForHost(42, 0)
	require.True(t, okMain)
	require.Equal(t, "main", gotMain.RunMode)

	_, okSub := cache.getForHost(42, 77)
	require.False(t, okSub, "main-host entry must not be served to active subsite host")

	cache.putForHostWithVersion(42, 77, &currentUserResponse{RunMode: "subsite"}, 0)
	gotSub, okSub := cache.getForHost(42, 77)
	require.True(t, okSub)
	require.Equal(t, "subsite", gotSub.RunMode)
	_, okMainAfter := cache.getForHost(42, 0)
	require.False(t, okMainAfter, "subsite-host entry must not be served to main host")
}

// entriesSet inserts an entry with an explicit expiry, keeping the production
// map shape so the sweep path is exercised.
func (c *authCurrentUserCache) entriesSet(t *testing.T, userID int64, expires time.Time) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[int64]authCurrentUserCacheEntry, 64)
	}
	c.entries[userID] = authCurrentUserCacheEntry{
		value:   &currentUserResponse{RunMode: "standard"},
		expires: expires,
	}
}

// Guard the JSON contract: the cached payload keeps the run_mode field.
func TestCurrentUserResponseKeepsRunMode(t *testing.T) {
	raw, err := json.Marshal(currentUserResponse{RunMode: "standard"})
	require.NoError(t, err)
	require.Contains(t, string(raw), `"run_mode":"standard"`)
}

// Fresh query (?fresh=1) and Cache-Control: no-cache must bypass the 5s local
// cache so post-redeem / post-topup balance refreshes immediately reflect the
// new database total and refresh the cached payload for subsequent normal polls.
func TestGetCurrentUserFreshBypassAndCacheRefresh(t *testing.T) {
	repo := &userHandlerRepoStub{
		user: &service.User{
			ID:       31,
			Email:    "me@example.com",
			Username: "fresh-user",
			Role:     service.RoleUser,
			Status:   service.StatusActive,
			Balance:  0,
		},
	}
	handler := &AuthHandler{userService: service.NewUserService(repo, nil, nil, nil)}
	now := time.Date(2026, 11, 30, 2, 11, 40, 0, time.UTC)
	handler.currentUserCache.now = func() time.Time { return now }

	// Initial poll populates cache with balance=0
	c1, r1 := newCurrentUserContext(t)
	handler.GetCurrentUser(c1)
	require.Equal(t, http.StatusOK, r1.Code)
	require.Contains(t, r1.Body.String(), `"balance":0`)
	callsAfterFirst := repo.getByIDCalls

	// Simulate $10 redeem committed 1s later
	repo.user.Balance = 10
	now = now.Add(time.Second)

	// Regular poll inside TTL still reuses cached payload
	cCached, rCached := newCurrentUserContext(t)
	handler.GetCurrentUser(cCached)
	require.Equal(t, http.StatusOK, rCached.Code)
	require.Equal(t, callsAfterFirst, repo.getByIDCalls)
	require.Contains(t, rCached.Body.String(), `"balance":0`)

	// ?fresh=1 bypasses cache, queries DB, returns 10, and updates cache
	cFresh, rFresh := newCurrentUserContext(t)
	cFresh.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me?fresh=1", nil)
	handler.GetCurrentUser(cFresh)
	require.Equal(t, http.StatusOK, rFresh.Code)
	require.Greater(t, repo.getByIDCalls, callsAfterFirst)
	require.Contains(t, rFresh.Body.String(), `"balance":10`)
	callsAfterFresh := repo.getByIDCalls

	// Subsequent normal poll inside TTL now sees refreshed balance=10 without hitting DB
	cAfter, rAfter := newCurrentUserContext(t)
	handler.GetCurrentUser(cAfter)
	require.Equal(t, http.StatusOK, rAfter.Code)
	require.Equal(t, callsAfterFresh, repo.getByIDCalls)
	require.Contains(t, rAfter.Body.String(), `"balance":10`)

	// Cache-Control: no-cache also bypasses cache
	repo.user.Balance = 25
	cNoCache, rNoCache := newCurrentUserContext(t)
	cNoCache.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	cNoCache.Request.Header.Set("Cache-Control", "no-cache")
	handler.GetCurrentUser(cNoCache)
	require.Equal(t, http.StatusOK, rNoCache.Code)
	require.Greater(t, repo.getByIDCalls, callsAfterFresh)
	require.Contains(t, rNoCache.Body.String(), `"balance":25`)
}

type authMeAdminServiceStub struct {
	service.AdminService
	user *service.User
}

func (s *authMeAdminServiceStub) UpdateUserBalance(_ context.Context, userID int64, balance float64, _ string, _ string) (*service.User, error) {
	u := *s.user
	u.ID = userID
	u.Balance = balance
	return &u, nil
}

type authMeSubsiteClawbackRepoStub struct {
	fakeConsoleSubsiteRepo
	balRes     *service.SubsiteBalanceClawbackResult
	disableRes *service.SubsiteDisableAndReclaimResult
}

func (r *authMeSubsiteClawbackRepoStub) GetSubsiteUserClawbackPreview(context.Context, int64, int64, int64) (*service.SubsiteUserClawbackPreview, error) {
	return &service.SubsiteUserClawbackPreview{}, nil
}

func (r *authMeSubsiteClawbackRepoStub) ClawbackUserBonusAtomic(context.Context, service.SubsiteBonusClawbackAtomicInput) (*service.SubsiteBonusClawbackResult, error) {
	return &service.SubsiteBonusClawbackResult{}, nil
}

func (r *authMeSubsiteClawbackRepoStub) ClawbackUserBalanceAtomic(context.Context, service.SubsiteBalanceClawbackAtomicInput) (*service.SubsiteBalanceClawbackResult, error) {
	cp := *r.balRes
	return &cp, nil
}

func (r *authMeSubsiteClawbackRepoStub) UpdateSubsiteUserBalanceDisabled(context.Context, int64, int64, bool) error {
	return nil
}

func (r *authMeSubsiteClawbackRepoStub) DisableSubsiteUserAndReclaimAtomic(context.Context, service.SubsiteDisableAndReclaimAtomicInput) (*service.SubsiteDisableAndReclaimResult, error) {
	cp := *r.disableRes
	return &cp, nil
}

type authMeAffiliateRepoStub struct {
	service.AffiliateRepository
	revDetail   service.AffiliateRebateReversalDetail
	ownerDetail service.SubsiteOwnerOfflineRebateReversalDetail
}

func (r *authMeAffiliateRepoStub) ReverseAdminBalanceRebateDetailed(context.Context, int64, decimal.Decimal, int64) (service.AffiliateRebateReversalDetail, error) {
	return r.revDetail, nil
}

func (r *authMeAffiliateRepoStub) ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(context.Context, int64, int64) (service.SubsiteOwnerOfflineRebateReversalDetail, error) {
	return r.ownerDetail, nil
}

func TestAuthMeCacheInvalidatedByAdminSubsiteAndAffiliateMutations(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		targetID  int64 = 701
		ownerID   int64 = 702
		inviterID int64 = 703
	)

	// 1. admin.UserHandler.UpdateBalance triggers InvalidateCurrentUserCacheForUser via callback.
	vBefore := globalAuthCurrentUserVersions.version(targetID)
	adminUserHandler := admin.NewUserHandler(
		&authMeAdminServiceStub{user: &service.User{ID: targetID, Email: "u@example.com", Role: service.RoleUser, Status: service.StatusActive}},
		nil, nil, nil, nil, nil, nil,
	)
	adminUserHandler.SetOnUserBalanceChanged(InvalidateCurrentUserCacheForUser)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Params = gin.Params{{Key: "id", Value: "701"}}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/users/701/balance", bytes.NewBufferString(`{"balance":50,"operation":"add","notes":"topup"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	adminUserHandler.UpdateBalance(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Greater(t, globalAuthCurrentUserVersions.version(targetID), vBefore,
		"admin UpdateBalance must invalidate /api/v1/auth/me cache for mutated userID")

	// 2. AffiliateService balance mutations invalidate /api/v1/auth/me cache for inviterID and ownerUserID.
	vInvBefore := globalAuthCurrentUserVersions.version(inviterID)
	vOwnerBefore := globalAuthCurrentUserVersions.version(ownerID)
	affSvc := service.NewAffiliateService(&authMeAffiliateRepoStub{
		revDetail: service.AffiliateRebateReversalDetail{
			InviterID:       inviterID,
			BalanceDeducted: 2.5,
			TotalReversed:   2.5,
		},
		ownerDetail: service.SubsiteOwnerOfflineRebateReversalDetail{
			OwnerUserID:     ownerID,
			BalanceDeducted: 3.0,
			TotalReversed:   3.0,
		},
	}, nil, nil, nil)
	affSvc.SetOnUserBalanceChanged(InvalidateCurrentUserCacheForUser)

	_, err := affSvc.ReverseInviteRebateForAdminBalance(context.Background(), targetID, 50, 901)
	require.NoError(t, err)
	require.Greater(t, globalAuthCurrentUserVersions.version(inviterID), vInvBefore,
		"affiliate rebate balance deduction must invalidate /api/v1/auth/me cache for inviterID")

	_, err = affSvc.ReconcileSubsiteOwnerOfflineRebateForAdminBalance(context.Background(), ownerID, 902)
	require.NoError(t, err)
	require.Greater(t, globalAuthCurrentUserVersions.version(ownerID), vOwnerBefore,
		"subsite owner cash-drop rebate deduction must invalidate /api/v1/auth/me cache for ownerUserID")

	// 3. SubsiteAdminHandler.ClawbackUserBalance invalidates target, owner, and affected inviter.
	sub := &service.Subsite{ID: 7, OwnerUserID: ownerID, Status: service.SubsiteStatusActive}
	cbRepo := &authMeSubsiteClawbackRepoStub{
		fakeConsoleSubsiteRepo: fakeConsoleSubsiteRepo{
			subsites: map[int64]*service.Subsite{7: sub},
			subUsers: map[int64]*service.SubsiteUserSummary{
				targetID: {ID: targetID, Email: "sub-u@example.com", Status: service.StatusActive},
			},
		},
		balRes: &service.SubsiteBalanceClawbackResult{
			UserID:         targetID,
			DeductedAmount: 30,
			OwnerRefunded:  30,
			RebateReversed: 3,
			OnlineRebateBalanceDeltas: []service.SubsiteClawbackBalanceDelta{
				{UserID: inviterID, Delta: -1.5},
			},
		},
		disableRes: &service.SubsiteDisableAndReclaimResult{
			UserID:                   targetID,
			Status:                   service.StatusDisabled,
			ReclaimMode:              service.SubsiteDisableReclaimModeAllAvailable,
			BalanceDeducted:          10,
			OwnerRefunded:            10,
			ReplayAffectedInviterIDs: []int64{inviterID},
			IdempotentReplay:         true,
		},
	}
	subSvc := service.NewSubsiteService(cbRepo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	subAdminHandler := NewSubsiteAdminHandler(consoleSvc)

	vTargetBefore := globalAuthCurrentUserVersions.version(targetID)
	vOwnerBefore = globalAuthCurrentUserVersions.version(ownerID)
	vInvBefore = globalAuthCurrentUserVersions.version(inviterID)

	recCB := httptest.NewRecorder()
	cCB, _ := gin.CreateTestContext(recCB)
	cCB.Params = gin.Params{{Key: "id", Value: "701"}}
	cCB.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: ownerID})
	cCB.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
	cCB.Request = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/701/balance-clawback", bytes.NewBufferString(`{"amount":30,"reason":"test","idempotency_key":"k-cb-cache"}`))
	cCB.Request.Header.Set("Content-Type", "application/json")
	subAdminHandler.ClawbackUserBalance(cCB)
	require.Equal(t, http.StatusOK, recCB.Code)
	require.Greater(t, globalAuthCurrentUserVersions.version(targetID), vTargetBefore)
	require.Greater(t, globalAuthCurrentUserVersions.version(ownerID), vOwnerBefore)
	require.Greater(t, globalAuthCurrentUserVersions.version(inviterID), vInvBefore)

	vTargetBefore = globalAuthCurrentUserVersions.version(targetID)
	vOwnerBefore = globalAuthCurrentUserVersions.version(ownerID)
	vInvBefore = globalAuthCurrentUserVersions.version(inviterID)

	recDR := httptest.NewRecorder()
	cDR, _ := gin.CreateTestContext(recDR)
	cDR.Params = gin.Params{{Key: "id", Value: "701"}}
	cDR.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: ownerID})
	cDR.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
	cDR.Request = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/701/disable-and-reclaim", bytes.NewBufferString(`{"reclaim_mode":"all_available","reason":"test","idempotency_key":"k-dr-cache"}`))
	cDR.Request.Header.Set("Content-Type", "application/json")
	subAdminHandler.DisableUserAndReclaim(cDR)
	require.Equal(t, http.StatusOK, recDR.Code)
	require.Greater(t, globalAuthCurrentUserVersions.version(targetID), vTargetBefore)
	require.Greater(t, globalAuthCurrentUserVersions.version(ownerID), vOwnerBefore)
	require.Greater(t, globalAuthCurrentUserVersions.version(inviterID), vInvBefore)
}
