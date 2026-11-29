//go:build unit

package handler

import (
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
