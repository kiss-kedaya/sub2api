package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type cacheStatsUsageRepoStub struct {
	service.UsageLogRepository
	calls int
	data  map[int64]*usagestats.AccountCacheStats
}

func (s *cacheStatsUsageRepoStub) GetAccountRecentCacheStatsBatch(
	_ context.Context,
	accountIDs []int64,
	_ int64,
	_ time.Time,
) (map[int64]*usagestats.AccountCacheStats, error) {
	s.calls++
	out := make(map[int64]*usagestats.AccountCacheStats, len(accountIDs))
	for _, id := range accountIDs {
		if st, ok := s.data[id]; ok && st != nil {
			cp := *st
			cp.Finalize()
			out[id] = &cp
		} else {
			out[id] = &usagestats.AccountCacheStats{}
		}
	}
	return out, nil
}

type cacheStatsAdminServiceStub struct {
	service.AdminService
	group    *service.Group
	accounts []service.Account
}

func (s *cacheStatsAdminServiceStub) GetGroup(_ context.Context, id int64) (*service.Group, error) {
	if s.group == nil || s.group.ID != id {
		return nil, service.ErrGroupNotFound
	}
	return s.group, nil
}

func (s *cacheStatsAdminServiceStub) ListAccountsForSchedulerScoreFilter(
	ctx context.Context,
	_, _, _, _ string,
	groupID int64,
	_ string,
) ([]service.Account, error) {
	if s.group == nil || s.group.ID != groupID {
		return nil, nil
	}
	adminID, allOwners, scoped := service.AccountOwnerScopeDetail(ctx)
	var out []service.Account
	for _, acc := range s.accounts {
		if scoped && !service.AccountVisibleToOwner(acc.CreatedBy, adminID, allOwners) {
			continue
		}
		out = append(out, acc)
	}
	return out, nil
}

func resetAccountCacheStatsCachesForTest() {
	for _, store := range []*accountStatsPerIDCache[usagestats.AccountCacheStats]{
		accountCacheStats5mCache,
		accountCacheStats15mCache,
		accountCacheStats60mCache,
	} {
		store.mu.Lock()
		store.entries = make(map[string]accountStatsCacheEntry[usagestats.AccountCacheStats])
		store.mu.Unlock()
	}
}

func TestGetBatchCacheStats_SkipsAuditCachesAndSupportsETag304(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resetAccountCacheStatsCachesForTest()
	t.Cleanup(resetAccountCacheStatsCachesForTest)

	repoStub := &cacheStatsUsageRepoStub{
		data: map[int64]*usagestats.AccountCacheStats{
			34763: {
				Requests:        100,
				CacheHitRequests: 80,
				InputTokens:     2500,
				CacheReadTokens: 7500,
			},
			34764: {
				Requests:        50,
				CacheHitRequests: 20,
				InputTokens:     8000,
				CacheReadTokens: 2000,
			},
		},
	}
	usageSvc := service.NewAccountUsageService(nil, repoStub, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &AccountHandler{accountUsageService: usageSvc}

	var auditSkipped bool
	router := gin.New()
	router.POST("/cache-stats/batch", func(c *gin.Context) {
		h.GetBatchCacheStats(c)
		auditSkipped = middleware.IsAuditSkipped(c)
	})

	body := `{"account_ids":[34763,34764,34763],"group_id":109,"window_minutes":5}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/cache-stats/batch", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, auditSkipped, "read-only cache-stats batch POST must call middleware.SkipAudit")
	require.Equal(t, 1, repoStub.calls)
	etag := w.Header().Get("ETag")
	require.NotEmpty(t, etag)

	var resp struct {
		Data struct {
			WindowMinutes int                                    `json:"window_minutes"`
			GroupID       int64                                  `json:"group_id"`
			Stats         map[string]usagestats.AccountCacheStats `json:"stats"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, 5, resp.Data.WindowMinutes)
	require.Equal(t, int64(109), resp.Data.GroupID)
	require.NotNil(t, resp.Data.Stats["34763"].CacheRate)
	require.InDelta(t, 0.75, *resp.Data.Stats["34763"].CacheRate, 1e-6)
	require.NotNil(t, resp.Data.Stats["34764"].CacheRate)
	require.InDelta(t, 0.20, *resp.Data.Stats["34764"].CacheRate, 1e-6)

	// Second request hits local cache and returns 304 when ETag matches.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/cache-stats/batch", strings.NewReader(body))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("If-None-Match", etag)
	router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusNotModified, w2.Code)
	require.Equal(t, 1, repoStub.calls, "second call within TTL should hit L1 cache without DB query")
}

func TestGetBatchCacheStats_EnforcesOwnerScopeBeforeCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resetAccountCacheStatsCachesForTest()
	t.Cleanup(resetAccountCacheStatsCachesForTest)

	h := newOwnerScopeGuardHandler()
	// Pre-populate cache with foreign account 12 to prove scope runs BEFORE cache.
	rate := 0.99
	accountCacheStats5mCache.setLocalBatch(map[string]usagestats.AccountCacheStats{
		"0:12": {Requests: 42, CacheRate: &rate},
	}, time.Now())

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(service.WithAccountOwnerScope(c.Request.Context(), 7, 0))
		c.Next()
	})
	router.POST("/cache-stats/batch", h.GetBatchCacheStats)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/cache-stats/batch", strings.NewReader(`{"account_ids":[11,12]}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "0.99")
}

func TestGetBatchCacheStats_RejectsOverMaxIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AccountHandler{}
	router := gin.New()
	router.POST("/cache-stats/batch", h.GetBatchCacheStats)

	var sb strings.Builder
	sb.WriteString(`{"account_ids":[`)
	for i := 1; i <= 201; i++ {
		if i > 1 {
			sb.WriteByte(',')
		}
		sb.WriteString(strings.Repeat("", 0))
		sb.WriteString(jsonInt(i))
	}
	sb.WriteString(`]}`)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/cache-stats/batch", strings.NewReader(sb.String()))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusBadRequest, w.Code)
}

func jsonInt(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestGetGroupCacheSummary_WeightedAggregationOwnerScopeAndAnomalies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	resetAccountCacheStatsCachesForTest()
	t.Cleanup(resetAccountCacheStatsCachesForTest)

	ownerA, ownerB := int64(7), int64(8)
	adminStub := &cacheStatsAdminServiceStub{
		group: &service.Group{ID: 109, Name: "GPT-109", Platform: "openai"},
		accounts: []service.Account{
			{ID: 1, Name: "upstream-good", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true, Priority: 1, CreatedBy: &ownerA},
			{ID: 2, Name: "upstream-low", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true, Priority: 2, CreatedBy: &ownerA},
			{ID: 3, Name: "upstream-idle", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true, Priority: 3, CreatedBy: &ownerA},
			{ID: 4, Name: "upstream-other-owner", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true, Priority: 4, CreatedBy: &ownerB},
		},
	}
	repoStub := &cacheStatsUsageRepoStub{
		data: map[int64]*usagestats.AccountCacheStats{
			1: {Requests: 100, CacheHitRequests: 80, InputTokens: 2000, CacheReadTokens: 8000},
			2: {Requests: 20, CacheHitRequests: 4, InputTokens: 8000, CacheReadTokens: 2000},
			4: {Requests: 999, CacheHitRequests: 999, InputTokens: 1, CacheReadTokens: 99999},
		},
	}
	usageSvc := service.NewAccountUsageService(nil, repoStub, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &AccountHandler{
		adminService:        adminStub,
		accountUsageService: usageSvc,
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(service.WithAccountOwnerScope(c.Request.Context(), ownerA, 0))
		c.Next()
	})
	router.GET("/group-cache-summary", h.GetGroupCacheSummary)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/group-cache-summary?group_id=109&window_minutes=15", nil)
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Data struct {
			WindowMinutes int `json:"window_minutes"`
			Group         struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"group"`
			Summary  GroupCacheSummaryAggregate `json:"summary"`
			Accounts []GroupCacheSummaryAccount `json:"accounts"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, 15, resp.Data.WindowMinutes)
	require.Equal(t, int64(109), resp.Data.Group.ID)
	// Account 4 belongs to ownerB and MUST be hidden from ownerA.
	require.Len(t, resp.Data.Accounts, 3)
	require.Equal(t, 3, resp.Data.Summary.TotalAccounts)
	require.Equal(t, 2, resp.Data.Summary.ActiveAccounts)
	require.Equal(t, 1, resp.Data.Summary.LowCacheAccounts)
	require.Equal(t, 1, resp.Data.Summary.IdleAccounts)
	require.Equal(t, int64(120), resp.Data.Summary.Requests)
	// Weighted cache rate = (8000+2000) / (2000+8000+8000+2000) = 10000 / 20000 = 0.50
	require.NotNil(t, resp.Data.Summary.CacheRate)
	require.InDelta(t, 0.50, *resp.Data.Summary.CacheRate, 1e-6)
	// Sorted by requests desc: #1 (100), #2 (20, low_cache=true), #3 (0, nil rate).
	require.Equal(t, int64(1), resp.Data.Accounts[0].AccountID)
	require.False(t, resp.Data.Accounts[0].LowCache)
	require.Equal(t, int64(2), resp.Data.Accounts[1].AccountID)
	require.True(t, resp.Data.Accounts[1].LowCache)
	require.Equal(t, int64(3), resp.Data.Accounts[2].AccountID)
	require.Nil(t, resp.Data.Accounts[2].CacheRate)
}
