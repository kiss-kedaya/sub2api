//go:build unit

package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
)

type batchSnapshotCacheStub struct {
	openAISnapshotCacheStub
	mu           sync.Mutex
	batchCalls   atomic.Int64
	singleCalls  atomic.Int64
	buckets      map[SchedulerBucket][]*Account
	batchBuckets [][]SchedulerBucket
}

func (c *batchSnapshotCacheStub) GetSnapshot(_ context.Context, bucket SchedulerBucket) ([]*Account, bool, error) {
	c.singleCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	accounts := c.buckets[bucket]
	return accounts, len(accounts) > 0, nil
}

func (c *batchSnapshotCacheStub) GetSnapshotsBatch(_ context.Context, buckets []SchedulerBucket) (map[SchedulerBucket][]*Account, map[SchedulerBucket]bool, error) {
	c.batchCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	copied := append([]SchedulerBucket(nil), buckets...)
	c.batchBuckets = append(c.batchBuckets, copied)
	snaps := make(map[SchedulerBucket][]*Account, len(buckets))
	hits := make(map[SchedulerBucket]bool, len(buckets))
	for _, b := range buckets {
		if accs := c.buckets[b]; len(accs) > 0 {
			snaps[b] = accs
			hits[b] = true
		}
	}
	return snaps, hits, nil
}

func TestOpenAIRouteModelsCatalogUsesBatchCacheAndSingleflight(t *testing.T) {
	groupID := int64(55)
	bucket := SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	cache := &batchSnapshotCacheStub{
		buckets: map[SchedulerBucket][]*Account{
			bucket: {{
				ID:          11,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{"model_mapping": map[string]any{"gpt-6-sol": "gpt-6-sol"}},
			}},
		},
	}
	snapshot := NewSchedulerSnapshotService(cache, nil, nil, nil, &config.Config{})
	svc := &OpenAIGatewayService{
		schedulerSnapshot:  snapshot,
		modelsListCache:    gocache.New(time.Minute, time.Minute),
		modelsListCacheTTL: time.Minute,
	}

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cat := svc.routeModelsCatalog(withSchedulerSnapshotOnly(context.Background()), &groupID)
			require.Equal(t, []string{"gpt-6-sol"}, cat.modelsFor(PlatformOpenAI))
		}()
	}
	wg.Wait()

	require.Equal(t, int64(1), cache.batchCalls.Load(), "20 concurrent callers must coalesce into 1 batched snapshot read")
	require.Zero(t, cache.singleCalls.Load(), "batch reader must avoid serial per-platform GetSnapshot calls")

	// Warm cache must avoid Redis completely.
	cat := svc.routeModelsCatalog(withSchedulerSnapshotOnly(context.Background()), &groupID)
	require.Equal(t, []string{"gpt-6-sol"}, cat.modelsFor(PlatformOpenAI))
	require.Equal(t, int64(1), cache.batchCalls.Load())

	// Invalidation triggers a fresh read where newly added accounts on a previously empty platform appear immediately.
	deepseekBucket := SchedulerBucket{GroupID: groupID, Platform: PlatformDeepseek, Mode: SchedulerModeSingle}
	cache.mu.Lock()
	cache.buckets[deepseekBucket] = []*Account{{
		ID:          12,
		Platform:    PlatformDeepseek,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"deepseek-flash": "deepseek-flash"}},
	}}
	cache.mu.Unlock()
	svc.InvalidateAvailableModelsCache(&groupID)

	cat = svc.routeModelsCatalog(withSchedulerSnapshotOnly(context.Background()), &groupID)
	require.Equal(t, []string{"deepseek-flash"}, cat.modelsFor(PlatformDeepseek))
	require.Equal(t, int64(2), cache.batchCalls.Load())
	// OpenAI bucket was already warm in decodeCache, so the second batch must not re-fetch it.
	cache.mu.Lock()
	secondBatch := cache.batchBuckets[1]
	cache.mu.Unlock()
	require.NotContains(t, secondBatch, bucket, "warm decodeCache bucket should be skipped on subsequent batch refresh")
	require.Contains(t, secondBatch, deepseekBucket, "previously empty bucket must not be cached and must observe new accounts")
}

type batchGatewayCacheStub struct {
	GatewayCache
	mu          sync.Mutex
	stored      map[string]int64
	batchSets   atomic.Int64
	singleSets  atomic.Int64
	batchGets   atomic.Int64
	singleGets  atomic.Int64
	writeGate   chan struct{}
	writeDoneCh chan struct{}
}

func (c *batchGatewayCacheStub) SetSessionAccountID(_ context.Context, _ int64, sessionHash string, accountID int64, _ time.Duration) error {
	c.singleSets.Add(1)
	c.mu.Lock()
	if c.stored == nil {
		c.stored = make(map[string]int64)
	}
	c.stored[sessionHash] = accountID
	c.mu.Unlock()
	return nil
}

func (c *batchGatewayCacheStub) GetSessionAccountID(_ context.Context, _ int64, sessionHash string) (int64, error) {
	c.singleGets.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if id, ok := c.stored[sessionHash]; ok {
		return id, nil
	}
	return 0, ErrStickySessionNotFound
}

func (c *batchGatewayCacheStub) SetSessionAccountIDs(ctx context.Context, _ int64, entries map[string]int64, _ time.Duration) error {
	if c.writeGate != nil {
		select {
		case <-c.writeGate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.batchSets.Add(1)
	c.mu.Lock()
	if c.stored == nil {
		c.stored = make(map[string]int64)
	}
	for k, v := range entries {
		c.stored[k] = v
	}
	c.mu.Unlock()
	if c.writeDoneCh != nil {
		select {
		case c.writeDoneCh <- struct{}{}:
		default:
		}
	}
	return nil
}

func (c *batchGatewayCacheStub) GetSessionAccountIDs(_ context.Context, _ int64, sessionHashes []string) (map[string]int64, error) {
	c.batchGets.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int64, len(sessionHashes))
	for _, h := range sessionHashes {
		if id, ok := c.stored[h]; ok {
			out[h] = id
		}
	}
	return out, nil
}

func TestOpenAIWSStateStoreBatchAndAsyncResponseBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := &batchGatewayCacheStub{
		writeGate:   make(chan struct{}),
		writeDoneCh: make(chan struct{}, 1),
	}
	svc := &OpenAIGatewayService{
		cache: cache,
	}
	svc.EnableAsyncResponseBinding()

	c, _ := gin.CreateTestContext(nil)
	SetOpenAIHTTPResponseOwner(c, 501, 601)

	started := time.Now()
	svc.bindHTTPResponseAccount(context.Background(), c, &Account{ID: 701}, "resp_async_1")
	require.Less(t, time.Since(started), 100*time.Millisecond, "async response binding must not block stream completion")

	// Local in-memory bindings must be visible immediately even while Redis write is blocked.
	accID, err := svc.getOpenAIWSStateStore().GetResponseAccount(context.Background(), 0, "resp_async_1")
	require.NoError(t, err)
	require.Equal(t, int64(701), accID)
	uid, kid, found, err := svc.getOpenAIWSStateStore().GetHTTPResponseOwner(context.Background(), 0, "resp_async_1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(501), uid)
	require.Equal(t, int64(601), kid)

	// Unblock Redis and confirm all 3 keys persisted in 1 batch call (0 serial calls).
	close(cache.writeGate)
	select {
	case <-cache.writeDoneCh:
	case <-time.After(time.Second):
		t.Fatal("async batch response binding did not finish")
	}
	require.Equal(t, int64(1), cache.batchSets.Load())
	require.Zero(t, cache.singleSets.Load())

	// A cold peer store reading owner from Redis must use 1 batch GET instead of 2 serial GETs.
	peerStore := NewOpenAIWSStateStore(cache)
	uid, kid, found, err = peerStore.GetHTTPResponseOwner(context.Background(), 0, "resp_async_1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(501), uid)
	require.Equal(t, int64(601), kid)
	require.Equal(t, int64(1), cache.batchGets.Load())
	require.Zero(t, cache.singleGets.Load())
}

type blockingSlotReleaseCache struct {
	stubConcurrencyCacheForTest
	gate            chan struct{}
	accountReleased atomic.Int64
	userReleased    atomic.Int64
	apiKeyReleased  atomic.Int64
}

func (c *blockingSlotReleaseCache) ReleaseAccountSlot(ctx context.Context, _ int64, _ string) error {
	select {
	case <-c.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	c.accountReleased.Add(1)
	return nil
}

func (c *blockingSlotReleaseCache) ReleaseUserSlot(ctx context.Context, _ int64, _ string) error {
	select {
	case <-c.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	c.userReleased.Add(1)
	return nil
}

func (c *blockingSlotReleaseCache) ReleaseAPIKeySlot(ctx context.Context, _ int64, _ string) error {
	select {
	case <-c.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	c.apiKeyReleased.Add(1)
	return nil
}

func TestConcurrencyServiceAsyncSlotReleaseNonBlockingAndDrains(t *testing.T) {
	cache := &blockingSlotReleaseCache{
		stubConcurrencyCacheForTest: stubConcurrencyCacheForTest{acquireResult: true},
		gate:                        make(chan struct{}),
	}
	svc := NewConcurrencyService(cache)
	svc.EnableAsyncSlotRelease()
	t.Cleanup(svc.StopAsyncSlotRelease)

	accRes, err := svc.AcquireAccountSlot(context.Background(), 10, 5)
	require.NoError(t, err)
	require.True(t, accRes.Acquired)
	userRes, err := svc.AcquireUserSlot(context.Background(), 20, 5)
	require.NoError(t, err)
	require.True(t, userRes.Acquired)
	_, keyRelease, _ := svc.TrackAPIKeySlotOwned(context.Background(), 30)

	started := time.Now()
	accRes.ReleaseFunc()
	accRes.ReleaseFunc() // idempotent second call must not double-release
	userRes.ReleaseFunc()
	keyRelease()
	require.Less(t, time.Since(started), 100*time.Millisecond, "async slot release must return without waiting for cross-region Redis RTT")

	close(cache.gate)
	svc.StopAsyncSlotRelease()

	require.Equal(t, int64(1), cache.accountReleased.Load())
	require.Equal(t, int64(1), cache.userReleased.Load())
	require.Equal(t, int64(1), cache.apiKeyReleased.Load())
}
