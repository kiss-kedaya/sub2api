//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestIPKeySharingDetector_ObserveDedupAllowsDistinctUsersAndKeys(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })

	settings := noticeTestSettings(t)
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	detector := NewIPKeySharingDetector(settings, client).WithObserveDedup(60*time.Second, 1024)
	detector.now = func() time.Time { return now }
	stubDatacenterClassifier(t, true)

	ip := "203.0.113.55"
	k1 := &service.APIKey{ID: 101, UserID: 1, KeyPrefix: "pref-1", CreatedAt: sharingTestKeyCreatedAt}
	k1Alt := &service.APIKey{ID: 102, UserID: 1, KeyPrefix: "pref-2", CreatedAt: sharingTestKeyCreatedAt}
	k2 := &service.APIKey{ID: 201, UserID: 2, KeyPrefix: "pref-3", CreatedAt: sharingTestKeyCreatedAt}
	k3 := &service.APIKey{ID: 301, UserID: 3, KeyPrefix: "pref-4", CreatedAt: sharingTestKeyCreatedAt}

	// First observation records (ip, user=1, key=101) in Redis and warms local dedup.
	_, hit := detector.Observe(context.Background(), ip, 1, k1)
	require.False(t, hit)
	require.True(t, server.Exists("gateway_ip_sharing:users:"+ip))

	// Delete Redis key to prove repeat (ip, user=1, key=101) within dedup TTL skips Redis completely.
	server.Del("gateway_ip_sharing:users:" + ip)
	_, hit = detector.Observe(context.Background(), ip, 1, k1)
	require.False(t, hit)
	require.False(t, server.Exists("gateway_ip_sharing:users:"+ip), "repeat (ip, user, key) within TTL must hit local dedup")

	// Different key of the same user is NOT deduped and writes to Redis immediately.
	_, hit = detector.Observe(context.Background(), ip, 1, k1Alt)
	require.False(t, hit)
	require.True(t, server.Exists("gateway_ip_sharing:users:"+ip))

	// Distinct users 2 and 3 bypass user 1's dedup entry and trigger threshold immediately.
	_, hit = detector.Observe(context.Background(), ip, 2, k2)
	require.False(t, hit)
	res, hit := detector.Observe(context.Background(), ip, 3, k3)
	require.True(t, hit)
	require.Equal(t, 3, res.DistinctUsers)
	require.Equal(t, ip, res.IP)

	// Advancing clock past dedup TTL expires the cached entry cleanly.
	now = now.Add(61 * time.Second)
	require.False(t, detector.isRecentlyObserved(ip, 1, k1, now))

	// Keyless entries (ID == 0) must isolate by masked prefix rather than colliding on keyID=0.
	keylessA := &service.APIKey{ID: 0, UserID: 10, KeyPrefix: "pref-a", CreatedAt: sharingTestKeyCreatedAt}
	keylessB := &service.APIKey{ID: 0, UserID: 10, KeyPrefix: "pref-b", CreatedAt: sharingTestKeyCreatedAt}
	_, hit = detector.Observe(context.Background(), "203.0.113.56", 10, keylessA)
	require.False(t, hit)
	require.True(t, detector.isRecentlyObserved("203.0.113.56", 10, keylessA, now))
	require.False(t, detector.isRecentlyObserved("203.0.113.56", 10, keylessB, now))

	// Sliding window remainder cap: an entry near the end of its window must not
	// be deduped past scoreMs + window.
	window := settings.GatewayIPNoticeSnapshot().SharingWindow()
	nearExpiryNow := now.Add(window - 10*time.Second)
	detector.rememberObserved("203.0.113.57", 11, k1, nearExpiryNow, window, 10*time.Second)
	require.True(t, detector.isRecentlyObserved("203.0.113.57", 11, k1, nearExpiryNow.Add(5*time.Second)))
	require.False(t, detector.isRecentlyObserved("203.0.113.57", 11, k1, nearExpiryNow.Add(11*time.Second)))
}

func TestGatewayIPSharing_AsyncObserveDetectsAndDrainsCleanly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})

	settings := noticeTestSettings(t)
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	detector := NewIPKeySharingDetector(settings, client).
		WithObserveDedup(60*time.Second, 1024).
		EnableAsyncObserve(4, 64)
	detector.now = func() time.Time { return now }
	stubDatacenterClassifier(t, true)

	// Drain async workers BEFORE closing miniredis/redis client.
	t.Cleanup(func() {
		detector.Stop(context.Background())
		require.NoError(t, client.Close())
	})

	router := gin.New()
	router.Use(func(c *gin.Context) {
		uid, _ := strconv.ParseInt(c.GetHeader("X-Test-User"), 10, 64)
		c.Set(string(ContextKeyAPIKey), &service.APIKey{
			ID:        uid,
			UserID:    uid,
			KeyPrefix: "key-pref-" + strconv.FormatInt(uid, 10),
			CreatedAt: sharingTestKeyCreatedAt,
		})
		c.Next()
	})
	router.Use(GatewayIPSharing(settings, detector, nil))
	router.POST("/v1/responses", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, uid := range []int64{1, 2, 3} {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req.RemoteAddr = "203.0.113.99:55555"
		req.Header.Set("X-Test-User", strconv.FormatInt(uid, 10))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}

	detector.Stop(context.Background())
	policy := settings.GatewayIPNoticeSnapshot()
	require.Len(t, policy.AutoEntries, 1)
	require.Equal(t, "203.0.113.99", policy.AutoEntries[0].IP)
	require.Equal(t, 3, policy.AutoEntries[0].DistinctUsers)
}

func TestIPKeySharingDetector_DedupAboveThresholdNonDatacenterAndThrottled(t *testing.T) {
	t.Run("non_datacenter_above_threshold_dedups_for_write_throttle_cooldown", func(t *testing.T) {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { require.NoError(t, client.Close()) })

		settings := noticeTestSettings(t)
		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		detector := NewIPKeySharingDetector(settings, client).WithObserveDedup(60*time.Second, 1024)
		detector.now = func() time.Time { return now }

		prev := datacenterClassifier
		t.Cleanup(func() { datacenterClassifier = prev })
		var classifyCalls atomic.Int32
		datacenterClassifier = func(context.Context, string) bool {
			classifyCalls.Add(1)
			return false
		}

		ip := "203.0.113.120"
		k1 := &service.APIKey{ID: 101, UserID: 1, KeyPrefix: "pref-1", CreatedAt: sharingTestKeyCreatedAt}
		k2 := &service.APIKey{ID: 201, UserID: 2, KeyPrefix: "pref-2", CreatedAt: sharingTestKeyCreatedAt}
		k3 := &service.APIKey{ID: 301, UserID: 3, KeyPrefix: "pref-3", CreatedAt: sharingTestKeyCreatedAt}
		k4 := &service.APIKey{ID: 401, UserID: 4, KeyPrefix: "pref-4", CreatedAt: sharingTestKeyCreatedAt}

		_, hit := detector.Observe(context.Background(), ip, 1, k1)
		require.False(t, hit)
		_, hit = detector.Observe(context.Background(), ip, 2, k2)
		require.False(t, hit)
		require.Zero(t, classifyCalls.Load())

		// Third distinct user crosses threshold and triggers classifier once (non-datacenter).
		_, hit = detector.Observe(context.Background(), ip, 3, k3)
		require.False(t, hit)
		require.Equal(t, int32(1), classifyCalls.Load())

		// Repeat requests for (ip, user=3, key=301) within writeThrottle must hit local dedup
		// without calling Redis or the classifier again.
		for range 10 {
			_, hit = detector.Observe(context.Background(), ip, 3, k3)
			require.False(t, hit)
		}
		require.Equal(t, int32(1), classifyCalls.Load())

		// A new user (user=4) is not suppressed by user=3's dedup entry.
		_, hit = detector.Observe(context.Background(), ip, 4, k4)
		require.False(t, hit)
		require.Equal(t, int32(2), classifyCalls.Load())

		// After writeThrottle (30s) expires, (ip, user=3, key=301) is observed again.
		now = now.Add(ipKeySharingWriteThrottle + time.Second)
		server.FastForward(ipKeySharingWriteThrottle + time.Second)
		_, hit = detector.Observe(context.Background(), ip, 3, k3)
		require.False(t, hit)
		require.Equal(t, int32(3), classifyCalls.Load())
	})

	t.Run("datacenter_claimed_and_setnx_throttled_outcomes_dedup_within_cooldown", func(t *testing.T) {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { require.NoError(t, client.Close()) })

		settings := noticeTestSettings(t)
		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		detector := NewIPKeySharingDetector(settings, client).WithObserveDedup(60*time.Second, 1024)
		detector.now = func() time.Time { return now }

		prev := datacenterClassifier
		t.Cleanup(func() { datacenterClassifier = prev })
		var classifyCalls atomic.Int32
		datacenterClassifier = func(context.Context, string) bool {
			classifyCalls.Add(1)
			return true
		}

		ip := "203.0.113.121"
		k1 := &service.APIKey{ID: 111, UserID: 11, KeyPrefix: "pref-11", CreatedAt: sharingTestKeyCreatedAt}
		k2 := &service.APIKey{ID: 112, UserID: 12, KeyPrefix: "pref-12", CreatedAt: sharingTestKeyCreatedAt}
		k3 := &service.APIKey{ID: 113, UserID: 13, KeyPrefix: "pref-13", CreatedAt: sharingTestKeyCreatedAt}
		k4 := &service.APIKey{ID: 114, UserID: 14, KeyPrefix: "pref-14", CreatedAt: sharingTestKeyCreatedAt}

		_, hit := detector.Observe(context.Background(), ip, 11, k1)
		require.False(t, hit)
		_, hit = detector.Observe(context.Background(), ip, 12, k2)
		require.False(t, hit)

		// User 13 crosses threshold and claims SetNX write throttle.
		res, hit := detector.Observe(context.Background(), ip, 13, k3)
		require.True(t, hit)
		require.Equal(t, 3, res.DistinctUsers)
		require.Equal(t, int32(1), classifyCalls.Load())

		// Repeat requests from user 13 within throttle cooldown are suppressed locally.
		for range 10 {
			_, hit = detector.Observe(context.Background(), ip, 13, k3)
			require.False(t, hit)
		}
		require.Equal(t, int32(1), classifyCalls.Load())

		// User 14 arrives within throttle window: updates Redis counters, hits SetNX throttle (!claimed),
		// and remembers local cooldown so repeats from user 14 do not hammer Redis/classifier.
		_, hit = detector.Observe(context.Background(), ip, 14, k4)
		require.False(t, hit)
		require.Equal(t, int32(2), classifyCalls.Load())
		for range 10 {
			_, hit = detector.Observe(context.Background(), ip, 14, k4)
			require.False(t, hit)
		}
		require.Equal(t, int32(2), classifyCalls.Load())

		// Once writeThrottle elapses, dedup expires and peak growth (4 users) is reported.
		now = now.Add(ipKeySharingWriteThrottle + time.Second)
		server.FastForward(ipKeySharingWriteThrottle + time.Second)
		res, hit = detector.Observe(context.Background(), ip, 14, k4)
		require.True(t, hit)
		require.Equal(t, 4, res.PeakUsers)
		require.Equal(t, int32(3), classifyCalls.Load())
	})
}
