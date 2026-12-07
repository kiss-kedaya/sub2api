package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type usageRepoStub struct {
	UsageLogRepository
	stats      *usagestats.DashboardStats
	rangeStats *usagestats.DashboardStats
	err        error
	rangeErr   error
	calls      int32
	rangeCalls int32
	rangeStart time.Time
	rangeEnd   time.Time
	onCall     chan struct{}
}

func (s *usageRepoStub) GetDashboardStats(ctx context.Context) (*usagestats.DashboardStats, error) {
	atomic.AddInt32(&s.calls, 1)
	if s.onCall != nil {
		select {
		case s.onCall <- struct{}{}:
		default:
		}
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.stats, nil
}

func (s *usageRepoStub) GetDashboardStatsWithRange(ctx context.Context, start, end time.Time) (*usagestats.DashboardStats, error) {
	atomic.AddInt32(&s.rangeCalls, 1)
	s.rangeStart = start
	s.rangeEnd = end
	if s.rangeErr != nil {
		return nil, s.rangeErr
	}
	if s.rangeStats != nil {
		return s.rangeStats, nil
	}
	return s.stats, nil
}

type dashboardCacheStub struct {
	get       func(ctx context.Context) (string, error)
	set       func(ctx context.Context, data string, ttl time.Duration) error
	del       func(ctx context.Context) error
	getCalls  int32
	setCalls  int32
	delCalls  int32
	lastSetMu sync.Mutex
	lastSet   string
}

func (c *dashboardCacheStub) GetDashboardStats(ctx context.Context) (string, error) {
	atomic.AddInt32(&c.getCalls, 1)
	if c.get != nil {
		return c.get(ctx)
	}
	return "", ErrDashboardStatsCacheMiss
}

func (c *dashboardCacheStub) SetDashboardStats(ctx context.Context, data string, ttl time.Duration) error {
	atomic.AddInt32(&c.setCalls, 1)
	c.lastSetMu.Lock()
	c.lastSet = data
	c.lastSetMu.Unlock()
	if c.set != nil {
		return c.set(ctx, data, ttl)
	}
	return nil
}

func (c *dashboardCacheStub) DeleteDashboardStats(ctx context.Context) error {
	atomic.AddInt32(&c.delCalls, 1)
	if c.del != nil {
		return c.del(ctx)
	}
	return nil
}

type dashboardAggregationRepoStub struct {
	watermark time.Time
	err       error
}

func (s *dashboardAggregationRepoStub) AggregateRange(ctx context.Context, start, end time.Time) error {
	return nil
}

func (s *dashboardAggregationRepoStub) RecomputeRange(ctx context.Context, start, end time.Time) error {
	return nil
}

func (s *dashboardAggregationRepoStub) GetAggregationWatermark(ctx context.Context) (time.Time, error) {
	if s.err != nil {
		return time.Time{}, s.err
	}
	return s.watermark, nil
}

func (s *dashboardAggregationRepoStub) UpdateAggregationWatermark(ctx context.Context, aggregatedAt time.Time) error {
	return nil
}

func (s *dashboardAggregationRepoStub) CleanupAggregates(ctx context.Context, hourlyCutoff, dailyCutoff time.Time) error {
	return nil
}

func (s *dashboardAggregationRepoStub) CleanupUsageLogs(ctx context.Context, cutoff time.Time) error {
	return nil
}

func (s *dashboardAggregationRepoStub) CleanupUsageBillingDedup(ctx context.Context, cutoff time.Time) error {
	return nil
}

func (s *dashboardAggregationRepoStub) EnsureUsageLogsPartitions(ctx context.Context, now time.Time) error {
	return nil
}

func (c *dashboardCacheStub) readLastEntry(t *testing.T) dashboardStatsCacheEntry {
	t.Helper()
	c.lastSetMu.Lock()
	data := c.lastSet
	c.lastSetMu.Unlock()

	var entry dashboardStatsCacheEntry
	err := json.Unmarshal([]byte(data), &entry)
	require.NoError(t, err)
	return entry
}

func TestDashboardService_CacheHitFresh(t *testing.T) {
	stats := &usagestats.DashboardStats{
		TotalUsers:     10,
		StatsUpdatedAt: time.Unix(0, 0).UTC().Format(time.RFC3339),
		StatsStale:     true,
	}
	entry := dashboardStatsCacheEntry{
		Stats:     stats,
		UpdatedAt: time.Now().Unix(),
	}
	payload, err := json.Marshal(entry)
	require.NoError(t, err)

	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			return string(payload), nil
		},
	}
	repo := &usageRepoStub{
		stats: &usagestats.DashboardStats{TotalUsers: 99},
	}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Unix(0, 0).UTC()}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: true,
		},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)

	got, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, stats, got)
	require.Equal(t, int32(0), atomic.LoadInt32(&repo.calls))
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.getCalls))
	require.Equal(t, int32(0), atomic.LoadInt32(&cache.setCalls))
}

func TestDashboardService_CacheMiss_StoresCache(t *testing.T) {
	stats := &usagestats.DashboardStats{
		TotalUsers:     7,
		StatsUpdatedAt: time.Unix(0, 0).UTC().Format(time.RFC3339),
		StatsStale:     true,
	}
	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			return "", ErrDashboardStatsCacheMiss
		},
	}
	repo := &usageRepoStub{stats: stats}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Unix(0, 0).UTC()}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: true,
		},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)

	got, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, stats, got)
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.calls))
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.getCalls))
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.setCalls))
	entry := cache.readLastEntry(t)
	require.Equal(t, stats, entry.Stats)
	require.WithinDuration(t, time.Now(), time.Unix(entry.UpdatedAt, 0), time.Second)
}

func TestDashboardService_CacheDisabled_SkipsCache(t *testing.T) {
	stats := &usagestats.DashboardStats{
		TotalUsers:     3,
		StatsUpdatedAt: time.Unix(0, 0).UTC().Format(time.RFC3339),
		StatsStale:     true,
	}
	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			return "", nil
		},
	}
	repo := &usageRepoStub{stats: stats}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Unix(0, 0).UTC()}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: false},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: true,
		},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)

	got, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, stats, got)
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.calls))
	require.Equal(t, int32(0), atomic.LoadInt32(&cache.getCalls))
	require.Equal(t, int32(0), atomic.LoadInt32(&cache.setCalls))
}

func TestDashboardService_CacheHitStale_TriggersAsyncRefresh(t *testing.T) {
	staleStats := &usagestats.DashboardStats{
		TotalUsers:     11,
		StatsUpdatedAt: time.Unix(0, 0).UTC().Format(time.RFC3339),
		StatsStale:     true,
	}
	entry := dashboardStatsCacheEntry{
		Stats:     staleStats,
		UpdatedAt: time.Now().Add(-defaultDashboardStatsFreshTTL * 2).Unix(),
	}
	payload, err := json.Marshal(entry)
	require.NoError(t, err)

	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			return string(payload), nil
		},
	}
	refreshCh := make(chan struct{}, 1)
	repo := &usageRepoStub{
		stats:  &usagestats.DashboardStats{TotalUsers: 22},
		onCall: refreshCh,
	}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Unix(0, 0).UTC()}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: true,
		},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)

	got, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, staleStats, got)

	select {
	case <-refreshCh:
	case <-time.After(1 * time.Second):
		t.Fatal("等待异步刷新超时")
	}
	require.Eventually(t, func() bool {
		return atomic.LoadInt32(&cache.setCalls) >= 1
	}, 1*time.Second, 10*time.Millisecond)
}

func TestDashboardService_CacheParseError_EvictsAndRefetches(t *testing.T) {
	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			return "not-json", nil
		},
	}
	stats := &usagestats.DashboardStats{TotalUsers: 9}
	repo := &usageRepoStub{stats: stats}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Unix(0, 0).UTC()}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: true,
		},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)

	got, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, stats, got)
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.delCalls))
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.calls))
}

func TestDashboardService_CacheParseError_RepoFailure(t *testing.T) {
	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			return "not-json", nil
		},
	}
	repo := &usageRepoStub{err: errors.New("db down")}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Unix(0, 0).UTC()}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: true,
		},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)

	_, err := svc.GetDashboardStats(context.Background())
	require.Error(t, err)
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.delCalls))
}

func TestDashboardService_StatsUpdatedAtEpochWhenMissing(t *testing.T) {
	stats := &usagestats.DashboardStats{}
	repo := &usageRepoStub{stats: stats}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Unix(0, 0).UTC()}
	cfg := &config.Config{Dashboard: config.DashboardCacheConfig{Enabled: false}}
	svc := NewDashboardService(repo, aggRepo, nil, cfg)

	got, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, "1970-01-01T00:00:00Z", got.StatsUpdatedAt)
	require.True(t, got.StatsStale)
}

func TestDashboardService_StatsStaleFalseWhenFresh(t *testing.T) {
	aggNow := time.Now().UTC().Truncate(time.Second)
	stats := &usagestats.DashboardStats{}
	repo := &usageRepoStub{stats: stats}
	aggRepo := &dashboardAggregationRepoStub{watermark: aggNow}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: false},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled:         true,
			IntervalSeconds: 60,
			LookbackSeconds: 120,
		},
	}
	svc := NewDashboardService(repo, aggRepo, nil, cfg)

	got, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, aggNow.Format(time.RFC3339), got.StatsUpdatedAt)
	require.False(t, got.StatsStale)
}

func TestDashboardService_AggDisabled_UsesUsageLogsFallback(t *testing.T) {
	expected := &usagestats.DashboardStats{TotalUsers: 42}
	repo := &usageRepoStub{
		rangeStats: expected,
		err:        errors.New("should not call aggregated stats"),
	}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: false},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: false,
			Retention: config.DashboardAggregationRetentionConfig{
				UsageLogsDays: 7,
			},
		},
	}
	svc := NewDashboardService(repo, nil, nil, cfg)

	got, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(42), got.TotalUsers)
	require.Equal(t, int32(0), atomic.LoadInt32(&repo.calls))
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.rangeCalls))
	require.False(t, repo.rangeEnd.IsZero())
	require.Equal(t, truncateToDayUTC(repo.rangeEnd.AddDate(0, 0, -7)), repo.rangeStart)
}

func TestDashboardService_RefreshDashboardStats_BypassesFreshCacheAndDebounces(t *testing.T) {
	var storedMu sync.Mutex
	staleEntry := dashboardStatsCacheEntry{
		Stats:     &usagestats.DashboardStats{TotalUsers: 10, TodayRequests: 1},
		UpdatedAt: time.Now().Unix(),
	}
	raw, err := json.Marshal(staleEntry)
	require.NoError(t, err)
	stored := string(raw)

	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			storedMu.Lock()
			defer storedMu.Unlock()
			return stored, nil
		},
		set: func(ctx context.Context, data string, ttl time.Duration) error {
			storedMu.Lock()
			defer storedMu.Unlock()
			stored = data
			return nil
		},
	}
	repo := &usageRepoStub{
		stats: &usagestats.DashboardStats{TotalUsers: 99, TodayRequests: 42},
	}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Now().UTC()}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: true,
		},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)
	svc.manualRefreshCooldown = 40 * time.Millisecond

	// Normal read returns fresh cached value.
	gotCached, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(10), gotCached.TotalUsers)
	require.Equal(t, int32(0), atomic.LoadInt32(&repo.calls))

	// Manual refresh bypasses fresh cache, fetches from repo, and updates cache.
	gotFresh, err := svc.RefreshDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(99), gotFresh.TotalUsers)
	require.Equal(t, int64(42), gotFresh.TodayRequests)
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.calls))
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.setCalls))

	// Rapid second manual refresh within cooldown reuses the freshly saved cache.
	gotDebounced, err := svc.RefreshDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(99), gotDebounced.TotalUsers)
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.calls))

	// After cooldown expires, manual refresh queries repo again.
	time.Sleep(50 * time.Millisecond)
	repo.stats = &usagestats.DashboardStats{TotalUsers: 120, TodayRequests: 55}
	gotAgain, err := svc.RefreshDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(120), gotAgain.TotalUsers)
	require.Equal(t, int32(2), atomic.LoadInt32(&repo.calls))
}

func TestDashboardService_RefreshDashboardStats_CooldownReusesInMemoryResultWhenRedisSetFails(t *testing.T) {
	staleEntry := dashboardStatsCacheEntry{
		Stats:     &usagestats.DashboardStats{TotalUsers: 10, TodayRequests: 1},
		UpdatedAt: time.Now().Unix(),
	}
	raw, err := json.Marshal(staleEntry)
	require.NoError(t, err)

	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			return string(raw), nil
		},
		set: func(ctx context.Context, data string, ttl time.Duration) error {
			return errors.New("redis write failed")
		},
	}
	repo := &usageRepoStub{
		stats: &usagestats.DashboardStats{TotalUsers: 88, TodayRequests: 25},
	}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Now().UTC()}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{
			Enabled: true,
		},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)
	svc.manualRefreshCooldown = time.Second

	first, err := svc.RefreshDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(88), first.TotalUsers)
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.calls))

	// Even though Redis SET failed and still holds stale 10, cooldown returns fresh 88.
	second, err := svc.RefreshDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(88), second.TotalUsers)
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.calls))
}

func TestDashboardService_InvalidateDashboardStatsCache_EvictsRedisAndCooldown(t *testing.T) {
	var storedMu sync.Mutex
	stored := ""

	cache := &dashboardCacheStub{
		get: func(ctx context.Context) (string, error) {
			storedMu.Lock()
			defer storedMu.Unlock()
			if stored == "" {
				return "", ErrDashboardStatsCacheMiss
			}
			return stored, nil
		},
		set: func(ctx context.Context, data string, ttl time.Duration) error {
			storedMu.Lock()
			defer storedMu.Unlock()
			stored = data
			return nil
		},
		del: func(ctx context.Context) error {
			storedMu.Lock()
			defer storedMu.Unlock()
			stored = ""
			return nil
		},
	}
	repo := &usageRepoStub{
		stats: &usagestats.DashboardStats{TotalAccounts: 20, NormalAccounts: 12, ErrorAccounts: 1},
	}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Now().UTC()}
	cfg := &config.Config{
		Dashboard:    config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{Enabled: true},
	}
	svc := NewDashboardService(repo, aggRepo, cache, cfg)
	svc.manualRefreshCooldown = time.Minute

	first, err := svc.RefreshDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(20), first.TotalAccounts)
	require.Equal(t, int64(1), first.ErrorAccounts)
	require.Equal(t, int32(1), atomic.LoadInt32(&repo.calls))

	// Update underlying data (simulate deleting an error account) and invalidate.
	repo.stats = &usagestats.DashboardStats{TotalAccounts: 19, NormalAccounts: 12, ErrorAccounts: 0}
	svc.InvalidateDashboardStatsCache(context.Background())
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.delCalls))

	// Both normal GetDashboardStats and RefreshDashboardStats (even within cooldown)
	// must observe the updated counts immediately.
	afterGet, err := svc.GetDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(19), afterGet.TotalAccounts)
	require.Equal(t, int64(0), afterGet.ErrorAccounts)
	require.Equal(t, int32(2), atomic.LoadInt32(&repo.calls))

	afterRefresh, err := svc.RefreshDashboardStats(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(19), afterRefresh.TotalAccounts)
	require.Equal(t, int64(0), afterRefresh.ErrorAccounts)
	require.Equal(t, int32(3), atomic.LoadInt32(&repo.calls))
}

func TestDashboardService_InvalidateDashboardStatsCache_BlocksInflightStaleWriteBack(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	cache := &dashboardCacheStub{}
	repo := &usageRepoStub{
		stats:  &usagestats.DashboardStats{TotalAccounts: 20, ErrorAccounts: 1},
		onCall: started,
	}
	blockingRepo := &blockingDashboardUsageRepoStub{
		usageRepoStub: repo,
		started:       started,
		release:       release,
	}
	aggRepo := &dashboardAggregationRepoStub{watermark: time.Now().UTC()}
	cfg := &config.Config{
		Dashboard:    config.DashboardCacheConfig{Enabled: true},
		DashboardAgg: config.DashboardAggregationConfig{Enabled: true},
	}
	svc := NewDashboardService(blockingRepo, aggRepo, cache, cfg)

	done := make(chan error, 1)
	go func() {
		_, err := svc.GetDashboardStats(context.Background())
		done <- err
	}()

	<-started
	svc.InvalidateDashboardStatsCache(context.Background())
	close(release)
	require.NoError(t, <-done)
	require.Equal(t, int32(0), atomic.LoadInt32(&cache.setCalls), "pre-invalidation flight must not repopulate cache")
}

type blockingDashboardUsageRepoStub struct {
	*usageRepoStub
	started chan struct{}
	release chan struct{}
}

func (b *blockingDashboardUsageRepoStub) GetDashboardStats(ctx context.Context) (*usagestats.DashboardStats, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-b.release
	return b.usageRepoStub.GetDashboardStats(ctx)
}
