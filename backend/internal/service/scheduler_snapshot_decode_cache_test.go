//go:build unit

package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type decodeCacheProbe struct {
	SchedulerCache
	snapshotCalls int
	setCalls      int
	mu            sync.Mutex
	hit           bool
	accounts      []*Account
	getBarrier    chan struct{}
	getArrivals   int
}

func (c *decodeCacheProbe) GetSnapshot(context.Context, SchedulerBucket) ([]*Account, bool, error) {
	c.mu.Lock()
	c.snapshotCalls++
	barrier := c.getBarrier
	if barrier != nil {
		c.getArrivals++
		if c.getArrivals == 2 {
			close(barrier)
		}
	}
	accounts, hit := c.accounts, c.hit
	c.mu.Unlock()
	if barrier != nil {
		<-barrier
	}
	return accounts, hit, nil
}

func (c *decodeCacheProbe) CaptureBucketWriteToken(_ context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}

func (c *decodeCacheProbe) SetSnapshot(_ context.Context, _ SchedulerBucket, _ SchedulerBucketWriteToken, accounts []Account) error {
	c.mu.Lock()
	c.setCalls++
	c.accounts = accountsToPointers(accounts)
	c.hit = true
	c.mu.Unlock()
	return nil
}

func accountsToPointers(accounts []Account) []*Account {
	if len(accounts) == 0 {
		return nil
	}
	out := make([]*Account, len(accounts))
	for i := range accounts {
		account := accounts[i]
		out[i] = &account
	}
	return out
}

func TestSchedulerSnapshotDecodedCacheAvoidsRepeatedCacheReads(t *testing.T) {
	cache := &decodeCacheProbe{
		hit: true,
		accounts: []*Account{{
			ID:          7,
			Platform:    PlatformOpenAI,
			Status:      StatusActive,
			Schedulable: true,
		}},
	}
	svc := NewSchedulerSnapshotService(cache, nil, nil, nil, nil)

	first, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	if err != nil {
		t.Fatalf("first list: %v", err)
	}
	second, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	if err != nil {
		t.Fatalf("second list: %v", err)
	}
	if len(first) != 1 || len(second) != 1 || first[0].ID != second[0].ID {
		t.Fatalf("unexpected accounts: first=%+v second=%+v", first, second)
	}
	cache.mu.Lock()
	calls := cache.snapshotCalls
	cache.mu.Unlock()
	if calls != 1 {
		t.Fatalf("decoded cache should avoid second SchedulerCache.GetSnapshot call, got %d", calls)
	}
}

func TestSchedulerSnapshotDecodedCacheDoesNotShareMutableAccountMaps(t *testing.T) {
	cache := &decodeCacheProbe{
		hit: true,
		accounts: []*Account{{
			ID:          8,
			Platform:    PlatformOpenAI,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{"nested": map[string]any{"token": "original"}},
			Extra:       map[string]any{"limits": map[string]any{"remaining": float64(3)}},
		}},
	}
	svc := NewSchedulerSnapshotService(cache, nil, nil, nil, nil)

	first, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	if err != nil {
		t.Fatalf("first list: %v", err)
	}
	mustType[map[string]any](t, first[0].Credentials["nested"])["token"] = "mutated"
	mustType[map[string]any](t, first[0].Extra["limits"])["remaining"] = float64(0)

	second, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	if err != nil {
		t.Fatalf("second list: %v", err)
	}
	if got := mustType[map[string]any](t, second[0].Credentials["nested"])["token"]; got != "original" {
		t.Fatalf("credentials map leaked through decoded cache: %v", got)
	}
	if got := mustType[map[string]any](t, second[0].Extra["limits"])["remaining"]; got != float64(3) {
		t.Fatalf("extra map leaked through decoded cache: %v", got)
	}
}

type snapshotFallbackProbeRepo struct {
	AccountRepository
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	calls   int
}

func (r *snapshotFallbackProbeRepo) ListSchedulableUngroupedByPlatform(context.Context, string) ([]Account, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	select {
	case r.started <- struct{}{}:
	default:
	}
	<-r.release
	return []Account{{ID: 42, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true}}, nil
}

func TestSchedulerSnapshotFallbackSingleflightPerBucket(t *testing.T) {
	cache := &decodeCacheProbe{hit: false}
	repo := &snapshotFallbackProbeRepo{started: make(chan struct{}, 2), release: make(chan struct{})}
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, nil)

	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
			results <- err
		}()
	}
	select {
	case <-repo.started:
	case <-time.After(time.Second):
		t.Fatal("fallback query did not start")
	}
	close(repo.release)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("fallback list: %v", err)
		}
	}
	repo.mu.Lock()
	calls := repo.calls
	repo.mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected one DB fallback for concurrent bucket misses, got %d", calls)
	}
	cache.mu.Lock()
	sets := cache.setCalls
	cache.mu.Unlock()
	if sets != 1 {
		t.Fatalf("expected one cache publication for concurrent bucket misses, got %d", sets)
	}
}

type schedulerLateSnapshotCache struct {
	SchedulerCache
	mu    sync.Mutex
	calls int
}

func (c *schedulerLateSnapshotCache) GetSnapshot(context.Context, SchedulerBucket) ([]*Account, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.calls == 1 {
		return nil, false, nil
	}
	return []*Account{{ID: 44, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true}}, true, nil
}

func TestSchedulerSnapshotFallbackRechecksCacheBeforeLimiter(t *testing.T) {
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.DbFallbackEnabled = true
	cfg.Gateway.Scheduling.DbFallbackMaxQPS = 1
	cache := &schedulerLateSnapshotCache{}
	svc := NewSchedulerSnapshotService(cache, nil, nil, nil, cfg)
	// Exhaust the current fallback window. A cache hit observed by the
	// singleflight recheck must not need a database fallback token.
	require.True(t, svc.fallbackLimit.Allow())

	accounts, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(44), accounts[0].ID)
	cache.mu.Lock()
	calls := cache.calls
	cache.mu.Unlock()
	require.Equal(t, 2, calls, "the shared fallback must recheck the cache before consuming the limiter")
}

func TestSchedulerSnapshotFallbackSingleflightDoesNotShareMutableAccountMaps(t *testing.T) {
	cache := &decodeCacheProbe{hit: false}
	repo := &snapshotFallbackProbeRepoWithMaps{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, nil)

	type result struct {
		accounts []Account
		err      error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			accounts, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
			results <- result{accounts: accounts, err: err}
		}()
	}
	select {
	case <-repo.started:
	case <-time.After(time.Second):
		t.Fatal("fallback query did not start")
	}
	close(repo.release)

	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("fallback errors: first=%v second=%v", first.err, second.err)
	}
	mustType[map[string]any](t, first.accounts[0].Credentials["nested"])["token"] = "mutated"
	mustType[map[string]any](t, first.accounts[0].Extra["limits"])["remaining"] = float64(0)
	if got := mustType[map[string]any](t, second.accounts[0].Credentials["nested"])["token"]; got != "original" {
		t.Fatalf("credentials map shared between fallback waiters: %v", got)
	}
	if got := mustType[map[string]any](t, second.accounts[0].Extra["limits"])["remaining"]; got != float64(3) {
		t.Fatalf("extra map shared between fallback waiters: %v", got)
	}
}

type snapshotFallbackProbeRepoWithMaps struct {
	AccountRepository
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *snapshotFallbackProbeRepoWithMaps) ListSchedulableUngroupedByPlatform(context.Context, string) ([]Account, error) {
	r.once.Do(func() { close(r.started) })
	<-r.release
	return []Account{{
		ID:          43,
		Platform:    PlatformOpenAI,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"nested": map[string]any{"token": "original"}},
		Extra:       map[string]any{"limits": map[string]any{"remaining": float64(3)}},
	}}, nil
}

type blockingDecodeCacheProbe struct {
	SchedulerCache
	mu            sync.Mutex
	snapshotCalls int
	started       chan struct{}
	release       chan struct{}
	once          sync.Once
	accounts      []*Account
}

func (c *blockingDecodeCacheProbe) GetSnapshot(context.Context, SchedulerBucket) ([]*Account, bool, error) {
	c.mu.Lock()
	c.snapshotCalls++
	c.mu.Unlock()
	c.once.Do(func() { close(c.started) })
	<-c.release
	return c.accounts, true, nil
}

func TestSchedulerSnapshotDecodeSingleflightCoalescesConcurrentMisses(t *testing.T) {
	cache := &blockingDecodeCacheProbe{
		started: make(chan struct{}),
		release: make(chan struct{}),
		accounts: []*Account{{
			ID:          101,
			Platform:    PlatformOpenAI,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{"nested": map[string]any{"token": "original"}},
			Extra:       map[string]any{"limits": map[string]any{"remaining": float64(5)}},
		}},
	}
	svc := NewSchedulerSnapshotService(cache, nil, nil, nil, nil)

	const callers = 24
	type result struct {
		accounts []Account
		err      error
	}
	results := make(chan result, callers)
	for i := range callers {
		readOnly := i%2 == 0
		go func() {
			var (
				accounts []Account
				err      error
			)
			if readOnly {
				accounts, _, err = svc.listSchedulableAccountsForRequest(context.Background(), nil, PlatformOpenAI, false)
			} else {
				accounts, _, err = svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
			}
			results <- result{accounts: accounts, err: err}
		}()
	}

	select {
	case <-cache.started:
	case <-time.After(time.Second):
		t.Fatal("GetSnapshot did not start")
	}
	// Let peer goroutines attach to the in-flight decodeSingleflight.
	time.Sleep(20 * time.Millisecond)
	close(cache.release)

	for range callers {
		res := <-results
		require.NoError(t, res.err)
		require.Len(t, res.accounts, 1)
		require.Equal(t, int64(101), res.accounts[0].ID)
	}

	cache.mu.Lock()
	calls := cache.snapshotCalls
	cache.mu.Unlock()
	require.Equal(t, 1, calls, "concurrent misses on the same bucket must coalesce into 1 GetSnapshot + decode")

	// Verify mutable map isolation for cloned callers.
	clonedA, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	mustType[map[string]any](t, clonedA[0].Credentials["nested"])["token"] = "mutated"
	clonedB, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Equal(t, "original", mustType[map[string]any](t, clonedB[0].Credentials["nested"])["token"])
}

type targetedEventAccountRepo struct {
	AccountRepository
	accounts map[int64]*Account
}

func (r *targetedEventAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if acc, ok := r.accounts[id]; ok {
		cp := *acc
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

type targetedEventCache struct {
	SchedulerCache
	mu       sync.Mutex
	accounts map[int64]*Account
}

func (c *targetedEventCache) SetAccount(_ context.Context, account *Account) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accounts == nil {
		c.accounts = make(map[int64]*Account)
	}
	cp := *account
	c.accounts[account.ID] = &cp
	return nil
}

func (c *targetedEventCache) DeleteAccount(_ context.Context, accountID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.accounts, accountID)
	return nil
}

func (c *targetedEventCache) CaptureBucketWriteToken(_ context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return SchedulerBucketWriteToken{Bucket: bucket, Epoch: 1}, nil
}

func (c *targetedEventCache) TryLockBucket(context.Context, SchedulerBucket, time.Duration) (bool, error) {
	// Skip rebuild body so test observes pre-rebuild targeted invalidation state cleanly.
	return false, nil
}

func TestSchedulerSnapshotHandleAccountEventTargetedInvalidation(t *testing.T) {
	acc1 := &Account{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{7}}
	repo := &targetedEventAccountRepo{accounts: map[int64]*Account{1: acc1}}
	cache := &targetedEventCache{}
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, nil)
	svc.EnableAccountSnapshotLocalCache(time.Minute)

	exp := time.Now().Add(time.Minute)
	bAffectedOld := SchedulerBucket{GroupID: 5, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	bAffectedNew := SchedulerBucket{GroupID: 7, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	bAffectedZero := SchedulerBucket{GroupID: 0, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	bOtherGroup := SchedulerBucket{GroupID: 9, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	bOtherPlatform := SchedulerBucket{GroupID: 5, Platform: PlatformAnthropic, Mode: SchedulerModeMixed}

	for _, b := range []SchedulerBucket{bAffectedOld, bAffectedNew, bAffectedZero, bOtherGroup, bOtherPlatform} {
		svc.decodeCache.Store(b, &schedulerSnapshotDecodeCacheEntry{
			accounts: []*Account{{ID: 999, Platform: b.Platform, Status: StatusActive, Schedulable: true}},
			exp:      exp,
		})
	}
	svc.accountSnapshotCache.Store(int64(1), &schedulerAccountSnapshotCacheEntry{account: Account{ID: 1}, exp: exp})
	svc.accountSnapshotCache.Store(int64(2), &schedulerAccountSnapshotCacheEntry{account: Account{ID: 2}, exp: exp})

	// Account 1 moved from group 5 (in payload) to group 7 (in DB).
	id := int64(1)
	err := svc.handleAccountEvent(context.Background(), &id, map[string]any{"group_ids": []any{int64(5)}}, make(map[batchSeenKey]struct{}))
	require.NoError(t, err)

	_, okOld := svc.decodeCache.Load(bAffectedOld)
	_, okNew := svc.decodeCache.Load(bAffectedNew)
	_, okZero := svc.decodeCache.Load(bAffectedZero)
	_, okOtherGroup := svc.decodeCache.Load(bOtherGroup)
	_, okOtherPlatform := svc.decodeCache.Load(bOtherPlatform)

	require.False(t, okOld, "old group bucket for affected platform must be invalidated")
	require.False(t, okNew, "new group bucket for affected platform must be invalidated")
	require.False(t, okZero, "wildcard group=0 bucket for affected platform must be invalidated")
	require.True(t, okOtherGroup, "unrelated group bucket must stay cached")
	require.True(t, okOtherPlatform, "unrelated platform bucket must stay cached")

	_, okAcc1 := svc.accountSnapshotCache.Load(int64(1))
	_, okAcc2 := svc.accountSnapshotCache.Load(int64(2))
	require.False(t, okAcc1, "affected account L1 snapshot must be evicted")
	require.True(t, okAcc2, "unrelated account L1 snapshot must stay cached")

	// Missing account with no group_ids hint must fall back to clearing decodeCache
	// buckets while still keeping unrelated account L1 entries intact.
	missingID := int64(404)
	err = svc.handleAccountEvent(context.Background(), &missingID, nil, make(map[batchSeenKey]struct{}))
	require.NoError(t, err)
	_, okOtherGroup = svc.decodeCache.Load(bOtherGroup)
	_, okOtherPlatform = svc.decodeCache.Load(bOtherPlatform)
	_, okAcc2 = svc.accountSnapshotCache.Load(int64(2))
	require.False(t, okOtherGroup)
	require.False(t, okOtherPlatform)
	require.True(t, okAcc2)
}
