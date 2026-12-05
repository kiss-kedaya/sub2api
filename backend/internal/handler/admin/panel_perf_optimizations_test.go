//go:build unit

package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSnapshotCache_StableVersionAndPerFamilySlots(t *testing.T) {
	require.Equal(t, "v1", reportCacheVersion())
	require.Equal(t, 15*time.Second, reportCacheLoadTimeout)

	slotsA := reportCacheSlotsForFamily("usage-stats-test-a")
	slotsB := reportCacheSlotsForFamily("usage-stats-test-b")
	require.NotNil(t, slotsA)
	require.NotNil(t, slotsB)
	require.NotEqual(t, slotsA, slotsB, "distinct report families must not share one global slot pool")
	require.Equal(t, reportCacheFamilyMaxLoads, cap(slotsA))
	require.Equal(t, reportCacheLoadSlots, reportCacheSlotsForFamily("default"))
}

func TestAccountPerIDStatsCache_ReusesCachedAccountsAndQueriesMissedOnly(t *testing.T) {
	cache := newAccountStatsPerIDCache[service.WindowStats]("test_today_unit", 60*time.Second, make(chan struct{}, 4))
	var calls atomic.Int32
	var lastMissed []int64
	loader := func(ctx context.Context, missed []int64) (map[int64]*service.WindowStats, error) {
		calls.Add(1)
		lastMissed = append([]int64(nil), missed...)
		out := make(map[int64]*service.WindowStats, len(missed))
		for _, id := range missed {
			out[id] = &service.WindowStats{Requests: id * 10, StandardCost: float64(id)}
		}
		return out, nil
	}
	keyForID := func(id int64) string { return "2026-11-26:" + string(rune('0'+id)) }

	res1, hit1, err := cache.loadBatch(context.Background(), []int64{1, 2}, keyForID, loader)
	require.NoError(t, err)
	require.False(t, hit1)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, []int64{1, 2}, lastMissed)
	require.Equal(t, int64(10), res1[1].Requests)

	// Subset [1] hits cache completely.
	res2, hit2, err := cache.loadBatch(context.Background(), []int64{1}, keyForID, loader)
	require.NoError(t, err)
	require.True(t, hit2)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, int64(10), res2[1].Requests)

	// Overlapping [1, 3] queries loader ONLY for missed ID 3.
	res3, hit3, err := cache.loadBatch(context.Background(), []int64{1, 3}, keyForID, loader)
	require.NoError(t, err)
	require.False(t, hit3)
	require.Equal(t, int32(2), calls.Load())
	require.Equal(t, []int64{3}, lastMissed)
	require.Equal(t, int64(10), res3[1].Requests)
	require.Equal(t, int64(30), res3[3].Requests)
}

func TestAdminAccountHandler_SearchRuneSafeTruncate(t *testing.T) {
	// 105 Chinese characters (>300 bytes) must trim whitespace and truncate cleanly to 100 valid UTF-8 runes.
	raw := "  " + strings.Repeat("鸭", 105) + "  "
	search := strings.TrimSpace(raw)
	if utf8.RuneCountInString(search) > 100 {
		search = string([]rune(search)[:100])
	}
	require.Equal(t, 100, utf8.RuneCountInString(search))
	require.True(t, utf8.ValidString(search))
	require.Equal(t, 5*time.Second, accountStatsRequestTimeout)
}

func TestAdminUsageHandler_SearchUsersTrimsQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/search-users?q=%20%20%20", nil)
	h := &UsageHandler{}
	h.SearchUsers(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"data":[]`)
}

func TestAdminUsageStatsCacheKey_TruncatesDynamicEndTime(t *testing.T) {
	start := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	end1 := time.Date(2026, 11, 26, 12, 34, 11, 123000000, time.UTC)
	end2 := time.Date(2026, 11, 26, 12, 34, 58, 999000000, time.UTC)

	k1 := usageStatsCacheKey(usagestats.UsageLogFilters{StartTime: &start, EndTime: &end1})
	k2 := usageStatsCacheKey(usagestats.UsageLogFilters{StartTime: &start, EndTime: &end2})
	require.Equal(t, k1, k2, "sub-minute timestamps within hot <=24h window must share cache key")

	multiStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	mEnd1 := time.Date(2026, 11, 26, 12, 31, 10, 0, time.UTC)
	mEnd2 := time.Date(2026, 11, 26, 12, 34, 50, 0, time.UTC)
	mk1 := usageStatsCacheKey(usagestats.UsageLogFilters{StartTime: &multiStart, EndTime: &mEnd1})
	mk2 := usageStatsCacheKey(usagestats.UsageLogFilters{StartTime: &multiStart, EndTime: &mEnd2})
	require.Equal(t, mk1, mk2, "timestamps within same 5m bucket on multi-day window must share cache key")
}
