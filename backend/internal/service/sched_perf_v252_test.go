package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestSchedPerfV252_AccountRuntimeQualityFastPathAndRace(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	var clockCalls atomic.Int64
	q := NewAccountRuntimeQuality()
	q.now = func() time.Time {
		clockCalls.Add(1)
		return now
	}
	gw := &GatewayService{
		rateLimitService: &RateLimitService{accountRuntime: q},
	}

	t1 := now.Add(-10 * time.Minute)
	t2 := now.Add(-5 * time.Minute)
	candidates := []accountWithLoad{
		{account: &Account{ID: 1, LastUsedAt: &t1}, loadInfo: &AccountLoadInfo{LoadRate: 50}},
		{account: &Account{ID: 2, LastUsedAt: &t2}, loadInfo: &AccountLoadInfo{LoadRate: 10}},
	}

	// Empty fault table: lock-free fast path picks lowest loadRate without calling clock().
	got := gw.selectByRuntimeQuality(candidates, false)
	require.NotNil(t, got)
	require.Equal(t, int64(2), got.account.ID)
	require.Equal(t, int64(0), clockCalls.Load(), "empty fast path should not call clock()")
	require.Equal(t, 0.0, q.ErrorRate(2))
	q.ObserveSuccess(2)
	require.Equal(t, int64(0), clockCalls.Load())

	// Equal loadRate falls back to LRU (account 1 used earlier).
	tied := []accountWithLoad{
		{account: &Account{ID: 1, LastUsedAt: &t1}, loadInfo: &AccountLoadInfo{LoadRate: 20}},
		{account: &Account{ID: 2, LastUsedAt: &t2}, loadInfo: &AccountLoadInfo{LoadRate: 20}},
	}
	got = gw.selectByRuntimeQuality(tied, false)
	require.NotNil(t, got)
	require.Equal(t, int64(1), got.account.ID)

	// Record failures on account 2: batch RLock scoring prefers healthy account 1.
	q.ObserveFailure(2)
	q.ObserveFailure(2)
	require.Greater(t, q.ErrorRate(2), 0.4)
	beforeCalls := clockCalls.Load()
	got = gw.selectByRuntimeQuality(candidates, false)
	require.NotNil(t, got)
	require.Equal(t, int64(1), got.account.ID)
	require.Equal(t, beforeCalls+1, clockCalls.Load(), "non-empty batch scoring should call clock() once")

	// Concurrent read/write race check.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				accID := int64((id+i)%4 + 1)
				switch i % 3 {
				case 0:
					q.ObserveFailure(accID)
				case 1:
					q.ObserveSuccess(accID)
				}
				_ = q.ErrorRate(accID)
				_ = gw.selectByRuntimeQuality(candidates, false)
			}
		}(g)
	}
	wg.Wait()
}

func TestSchedPerfV252_ShouldAutoPauseOpenAIAccountByQuota(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	freshAt := now.Add(-5 * time.Minute).Format(time.RFC3339)
	staleAt := now.Add(-10 * time.Hour).Format(time.RFC3339)
	futureReset := now.Add(2 * time.Hour).Format(time.RFC3339)
	pastReset := now.Add(-1 * time.Minute).Format(time.RFC3339)

	// 5h threshold hit with fresh snapshot & future reset -> auto-pause.
	accHit := &Account{
		ID:       101,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			"auto_pause_5h_threshold": 0.90,
			"auto_pause_7d_threshold": 0.95,
			"codex_5h_used_percent":   95.0,
			"codex_5h_reset_at":       futureReset,
			"codex_usage_updated_at":  freshAt,
		},
	}
	pause, decision := shouldAutoPauseOpenAIAccountByQuotaAt(ctx, accHit, now)
	require.True(t, pause)
	require.Equal(t, "5h", decision.window)

	// Already reset window -> do NOT auto-pause.
	accReset := &Account{
		ID:       102,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			"auto_pause_5h_threshold": 0.90,
			"auto_pause_7d_threshold": 0.95,
			"codex_5h_used_percent":   99.0,
			"codex_5h_reset_at":       pastReset,
			"codex_usage_updated_at":  freshAt,
		},
	}
	pause, _ = shouldAutoPauseOpenAIAccountByQuotaAt(ctx, accReset, now)
	require.False(t, pause)

	// Stale snapshot (>8h old) -> do NOT auto-pause.
	accStale := &Account{
		ID:       103,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			"auto_pause_5h_threshold": 0.90,
			"auto_pause_7d_threshold": 0.95,
			"codex_7d_used_percent":   99.0,
			"codex_7d_reset_at":       futureReset,
			"codex_usage_updated_at":  staleAt,
		},
	}
	pause, _ = shouldAutoPauseOpenAIAccountByQuotaAt(ctx, accStale, now)
	require.False(t, pause)

	// reset_after_seconds fallback with fresh updated_at -> auto-pause on 7d.
	accResetAfter := &Account{
		ID:       104,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			"auto_pause_5h_threshold":      0.90,
			"auto_pause_7d_threshold":      0.95,
			"codex_7d_used_percent":        97.0,
			"codex_7d_reset_after_seconds": 3600,
			"codex_usage_updated_at":       freshAt,
		},
	}
	pause, decision = shouldAutoPauseOpenAIAccountByQuotaAt(ctx, accResetAfter, now)
	require.True(t, pause)
	require.Equal(t, "7d", decision.window)
}

type geminiAsyncStickyCacheStub struct {
	GatewayCache
	sessionAccountID int64
	refreshStarted   chan struct{}
	refreshRelease   chan struct{}
	refreshCalls     atomic.Int64
	setCalls         atomic.Int64
}

func (c *geminiAsyncStickyCacheStub) GetSessionAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	return c.sessionAccountID, nil
}

func (c *geminiAsyncStickyCacheStub) RefreshSessionTTL(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) error {
	if c.refreshStarted != nil {
		select {
		case c.refreshStarted <- struct{}{}:
		default:
		}
	}
	if c.refreshRelease != nil {
		<-c.refreshRelease
	}
	c.refreshCalls.Add(1)
	return nil
}

func (c *geminiAsyncStickyCacheStub) SetSessionAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) error {
	c.setCalls.Add(1)
	return nil
}

type geminiSingleAccountRepoStub struct {
	AccountRepository
	acc *Account
}

func (r *geminiSingleAccountRepoStub) GetByID(ctx context.Context, id int64) (*Account, error) {
	if r.acc != nil && r.acc.ID == id {
		cp := *r.acc
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

func TestSchedPerfV252_GeminiStickyRefreshAsyncAndDrain(t *testing.T) {
	cache := &geminiAsyncStickyCacheStub{
		sessionAccountID: 501,
		refreshStarted:   make(chan struct{}, 1),
		refreshRelease:   make(chan struct{}),
	}
	acc := &Account{
		ID:          501,
		Name:        "gem-1",
		Platform:    PlatformGemini,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"api_key": "tok-gem"},
	}
	svc := NewGeminiMessagesCompatService(
		&geminiSingleAccountRepoStub{acc: acc},
		nil,
		cache,
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{},
	)
	svc.EnableAsyncSessionWrites()

	// Sticky hit must return immediately even while RefreshSessionTTL blocks.
	done := make(chan *Account, 1)
	go func() {
		selected, err := svc.SelectAccountForModelWithExclusions(context.Background(), nil, "sess-gem-1", "gemini-2.5-pro", nil)
		if err == nil {
			done <- selected
		} else {
			done <- nil
		}
	}()

	select {
	case selected := <-done:
		require.NotNil(t, selected)
		require.Equal(t, int64(501), selected.ID)
	case <-time.After(2 * time.Second):
		close(cache.refreshRelease)
		t.Fatal("Gemini sticky hit blocked on RefreshSessionTTL")
	}

	// Wait until background worker enters RefreshSessionTTL, then release and drain.
	select {
	case <-cache.refreshStarted:
	case <-time.After(2 * time.Second):
		close(cache.refreshRelease)
		t.Fatal("async RefreshSessionTTL never started")
	}
	close(cache.refreshRelease)
	svc.DrainAsyncSessionWrites(context.Background())
	require.Equal(t, int64(1), cache.refreshCalls.Load())
}

type recordingSessionLimitCacheStub struct {
	SessionLimitCache
	mu         sync.Mutex
	batchCalls [][]int64
}

func (s *recordingSessionLimitCacheStub) GetWindowCostBatch(ctx context.Context, accountIDs []int64) (map[int64]float64, error) {
	s.mu.Lock()
	cp := append([]int64(nil), accountIDs...)
	s.batchCalls = append(s.batchCalls, cp)
	s.mu.Unlock()
	out := make(map[int64]float64, len(accountIDs))
	for _, id := range accountIDs {
		out[id] = 10.0
	}
	return out, nil
}

type recordingRPMCacheStub struct {
	RPMCache
	mu         sync.Mutex
	batchCalls [][]int64
}

func (s *recordingRPMCacheStub) GetRPMBatch(ctx context.Context, accountIDs []int64) (map[int64]int, error) {
	s.mu.Lock()
	cp := append([]int64(nil), accountIDs...)
	s.batchCalls = append(s.batchCalls, cp)
	s.mu.Unlock()
	out := make(map[int64]int, len(accountIDs))
	for _, id := range accountIDs {
		out[id] = 1
	}
	return out, nil
}

type recordingGatewayCacheStub struct {
	GatewayCache
	stickyAccountID int64
}

func (s *recordingGatewayCacheStub) GetSessionAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	return s.stickyAccountID, nil
}

func (s *recordingGatewayCacheStub) RefreshSessionTTL(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) error {
	return nil
}

type recordingAccountRepoStub struct {
	AccountRepository
	accounts []Account
}

func (r *recordingAccountRepoStub) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func (r *recordingAccountRepoStub) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func (r *recordingAccountRepoStub) GetByID(ctx context.Context, id int64) (*Account, error) {
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			cp := r.accounts[i]
			return &cp, nil
		}
	}
	return nil, ErrAccountNotFound
}

func (r *recordingAccountRepoStub) ListSchedulableByPlatform(ctx context.Context, platform string) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func (r *recordingAccountRepoStub) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

type recordingGroupRepoStub struct {
	GroupRepository
	group *Group
}

func (r *recordingGroupRepoStub) GetByIDLite(ctx context.Context, id int64) (*Group, error) {
	if r.group != nil && r.group.ID == id {
		return r.group, nil
	}
	return nil, ErrGroupNotFound
}

func TestSchedPerfV252_GatewayStickyLayer15DefersFullGroupPrefetch(t *testing.T) {
	gid := int64(99)
	grp := &Group{
		ID:       gid,
		Name:     "anthropic-test",
		Platform: PlatformAnthropic,
		Status:   StatusActive,
	}
	accounts := make([]Account, 5)
	for i := range accounts {
		id := int64(600 + i)
		extra := map[string]any{
			"window_cost_limit": 100.0,
			"base_rpm":          60,
		}
		accounts[i] = Account{
			ID:          id,
			Name:        "acc",
			Platform:    PlatformAnthropic,
			Type:        AccountTypeOAuth,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 5,
			Priority:    1,
			Extra:       extra,
		}
	}

	slCache := &recordingSessionLimitCacheStub{}
	rpmCache := &recordingRPMCacheStub{}
	gwCache := &recordingGatewayCacheStub{stickyAccountID: 600}
	concurrency := NewConcurrencyService(stubConcurrencyCache{})
	usageRepo := &usageLogWindowCostRepoStub{}
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			Scheduling: config.GatewaySchedulingConfig{
				LoadBatchEnabled: true,
			},
		},
	}
	gw := &GatewayService{
		accountRepo:        &recordingAccountRepoStub{accounts: accounts},
		groupRepo:          &recordingGroupRepoStub{group: grp},
		usageLogRepo:       usageRepo,
		cache:              gwCache,
		concurrencyService: concurrency,
		sessionLimitCache:  slCache,
		rpmCache:           rpmCache,
		cfg:                cfg,
	}

	ctx := context.WithValue(context.Background(), ctxkey.Group, grp)
	res, err := gw.SelectAccountWithLoadAwareness(ctx, &gid, "sess-layer15", "claude-sonnet-4-5", nil, "", 0)
	require.NoError(t, err)
	require.NotNil(t, res)
	if res.ReleaseFunc != nil {
		defer res.ReleaseFunc()
	}
	require.Equal(t, int64(600), res.Account.ID)

	// Verify only single sticky account [600] was prefetched, NOT all 5 accounts!
	slCache.mu.Lock()
	require.Len(t, slCache.batchCalls, 1)
	require.Equal(t, []int64{600}, slCache.batchCalls[0])
	slCache.mu.Unlock()

	rpmCache.mu.Lock()
	require.Len(t, rpmCache.batchCalls, 1)
	require.Equal(t, []int64{600}, rpmCache.batchCalls[0])
	rpmCache.mu.Unlock()

	// When sticky account has NO window_cost_limit / base_rpm (even while 4 other accounts do),
	// Layer 1.5 sticky hit must make ZERO GetWindowCostBatch / GetRPMBatch calls!
	accounts[0].Extra = nil
	slCache2 := &recordingSessionLimitCacheStub{}
	rpmCache2 := &recordingRPMCacheStub{}
	gw2 := &GatewayService{
		accountRepo:        &recordingAccountRepoStub{accounts: accounts},
		groupRepo:          &recordingGroupRepoStub{group: grp},
		usageLogRepo:       usageRepo,
		cache:              gwCache,
		concurrencyService: concurrency,
		sessionLimitCache:  slCache2,
		rpmCache:           rpmCache2,
		cfg:                cfg,
	}
	res2, err := gw2.SelectAccountWithLoadAwareness(ctx, &gid, "sess-layer15-none", "claude-sonnet-4-5", nil, "", 0)
	require.NoError(t, err)
	require.NotNil(t, res2)
	if res2.ReleaseFunc != nil {
		defer res2.ReleaseFunc()
	}
	require.Equal(t, int64(600), res2.Account.ID)

	slCache2.mu.Lock()
	require.Empty(t, slCache2.batchCalls)
	slCache2.mu.Unlock()
	rpmCache2.mu.Lock()
	require.Empty(t, rpmCache2.batchCalls)
	rpmCache2.mu.Unlock()
}
