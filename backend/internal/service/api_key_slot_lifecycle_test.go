//go:build unit

// Adapted from ranxi2001/sub2api @ 9620d315, LGPL-3.0-or-later.
package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type apiKeyLifecycleCache struct {
	mu sync.Mutex
	stubConcurrencyCacheForTest
	id              string
	expires         time.Time
	trackErr        error
	refreshErr      error
	releaseFailures int
	releases        []string
	refreshes       int
	blockRefresh    bool
}

func (c *apiKeyLifecycleCache) TrackAPIKeySlot(_ context.Context, _ int64, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.id = id
	c.expires = time.Now().Add(3 * time.Second)
	return c.trackErr
}
func (c *apiKeyLifecycleCache) APIKeySlotRefreshInterval() time.Duration { return time.Second }
func (c *apiKeyLifecycleCache) RefreshAPIKeySlot(ctx context.Context, _ int64, id string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshes++
	if c.refreshErr != nil {
		return false, c.refreshErr
	}
	if c.blockRefresh {
		<-ctx.Done()
		return false, ctx.Err()
	}
	if c.id != id || !time.Now().Before(c.expires) {
		return false, nil
	}
	c.expires = time.Now().Add(3 * time.Second)
	return true, nil
}
func (c *apiKeyLifecycleCache) ReleaseAPIKeySlot(ctx context.Context, _ int64, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.releases = append(c.releases, id)
	if len(c.releases) <= c.releaseFailures {
		return errors.New("transient release failure")
	}
	if c.id == id {
		c.id = ""
	}
	return nil
}

func TestAPIKeySlotLifecycleAmbiguousWriteAndReleaseRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &apiKeyLifecycleCache{trackErr: errors.New("write applied but reply lost"), releaseFailures: 1}
		release := NewConcurrencyService(cache).TrackAPIKeySlot(context.Background(), 8)
		id := cache.id
		release()
		release()
		require.Equal(t, []string{id, id}, cache.releases)
		require.Empty(t, cache.id)
	})
}

type apiKeyAdmissionLifecycleCache struct{ apiKeyLifecycleCache }

func (*apiKeyAdmissionLifecycleCache) APIKeySlotTTL() time.Duration { return 3 * time.Second }

func (c *apiKeyAdmissionLifecycleCache) AcquireAPIKeySlot(ctx context.Context, id int64, _ int, request string) (bool, error) {
	c.mu.Lock()
	busy := c.id != "" && time.Now().Before(c.expires)
	c.mu.Unlock()
	if busy {
		return false, nil
	}
	err := c.TrackAPIKeySlot(ctx, id, request)
	return err == nil, err
}

func TestAPIKeyAdmissionAmbiguousFailureClosesAndCleansUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &apiKeyAdmissionLifecycleCache{apiKeyLifecycleCache: apiKeyLifecycleCache{trackErr: errors.New("write applied but reply lost"), releaseFailures: 1}}
		ctx, cancel := WithAPIKeyAdmissionOwner(context.Background())
		defer cancel()
		result, err := NewConcurrencyService(cache).AcquireAPIKeySlot(ctx, 8, 1)
		require.Error(t, err)
		require.Nil(t, result, "ambiguous admission must never forward")
		require.Len(t, cache.releases, 2)
		require.NotEmpty(t, cache.releases[0])
		require.Equal(t, cache.releases[0], cache.releases[1])
		require.Empty(t, cache.id)
	})
}

func TestAPIKeyAdmissionRequiresCacheCapability(t *testing.T) {
	for _, cache := range []ConcurrencyCache{nil, &stubConcurrencyCacheForTest{}} {
		svc := NewConcurrencyService(cache)
		result, err := svc.AcquireAPIKeySlot(context.Background(), 8, 1)
		require.Error(t, err)
		require.Nil(t, result)
		result, err = svc.AcquireAPIKeySlot(context.Background(), 8, 0)
		require.NoError(t, err)
		require.True(t, result.Acquired)
		result.ReleaseFunc()
	}
}

func TestAPIKeyAdmissionRenewsUntilExplicitRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &apiKeyAdmissionLifecycleCache{}
		ctx, cancel := context.WithCancel(context.Background())
		ctx, cancelOwner := WithAPIKeyAdmissionOwner(ctx)
		defer cancelOwner()
		result, err := NewConcurrencyService(cache).AcquireAPIKeySlot(ctx, 8, 1)
		require.NoError(t, err)
		require.True(t, result.Acquired)
		id := cache.id
		cancel()
		time.Sleep(7 * time.Second)
		synctest.Wait()
		require.Equal(t, id, cache.id, "WS cancellation must not release before upstream shutdown")
		require.True(t, time.Now().Before(cache.expires))
		require.Positive(t, cache.refreshes)
		result.ReleaseFunc()
		result.ReleaseFunc()
		require.Empty(t, cache.id)
		require.Equal(t, []string{id}, cache.releases)
	})
}

func TestAPIKeySlotLifecycleLongRequestAndStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &apiKeyLifecycleCache{}
		release := NewConcurrencyService(cache).TrackAPIKeySlot(context.Background(), 8)
		synctest.Wait()
		time.Sleep(10 * time.Second) // virtual time; crosses the original three-second TTL
		synctest.Wait()
		require.True(t, time.Now().Before(cache.expires))
		require.NotEmpty(t, cache.id)
		release()
		refreshes := cache.refreshes
		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Equal(t, refreshes, cache.refreshes)
		require.Len(t, cache.releases, 1)
	})
}

func TestAPIKeySlotLifecycleMissingMemberStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &apiKeyLifecycleCache{}
		release := NewConcurrencyService(cache).TrackAPIKeySlot(context.Background(), 8)
		synctest.Wait()
		cache.mu.Lock()
		cache.id = "" // simulate administrative removal
		cache.mu.Unlock()
		time.Sleep(time.Second)
		synctest.Wait()
		require.Empty(t, cache.id)
		require.Len(t, cache.releases, 1)
		release()
		require.Equal(t, 1, cache.refreshes)
	})
}

func TestAPIKeySlotLifecycleCancellationJoinsRefreshAndBoundsCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &apiKeyLifecycleCache{blockRefresh: true, releaseFailures: 100}
		ctx, cancel := context.WithCancel(context.Background())
		release := NewConcurrencyService(cache).TrackAPIKeySlot(ctx, 8)
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		require.Equal(t, 1, cache.refreshes)
		cancel()
		release()
		require.Len(t, cache.releases, 3, "cleanup uses detached context but bounded attempts")
		release()
		require.Len(t, cache.releases, 3)
	})
}

type apiKeyBatchLifecycleCache struct {
	mu sync.Mutex
	stubConcurrencyCacheForTest
	interval     time.Duration
	slots        map[string]time.Time
	batchCalls   int
	singleCalls  int
	releases     []string
	onBatchStart func(ctx context.Context, targets []APIKeySlotRefreshTarget)
	onRelease    func(id string)
}

func newAPIKeyBatchLifecycleCache() *apiKeyBatchLifecycleCache {
	return &apiKeyBatchLifecycleCache{
		interval: time.Second,
		slots:    make(map[string]time.Time),
	}
}

func (c *apiKeyBatchLifecycleCache) TrackAPIKeySlot(_ context.Context, _ int64, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slots[id] = time.Now().Add(3 * time.Second)
	return nil
}

func (c *apiKeyBatchLifecycleCache) APIKeySlotRefreshInterval() time.Duration {
	if c.interval > 0 {
		return c.interval
	}
	return time.Second
}

func (c *apiKeyBatchLifecycleCache) RefreshAPIKeySlot(_ context.Context, _ int64, _ string) (bool, error) {
	c.mu.Lock()
	c.singleCalls++
	c.mu.Unlock()
	return true, nil
}

func (c *apiKeyBatchLifecycleCache) RefreshAPIKeySlotsBatch(ctx context.Context, targets []APIKeySlotRefreshTarget) ([]APIKeySlotRefreshResult, error) {
	c.mu.Lock()
	c.batchCalls++
	hook := c.onBatchStart
	c.mu.Unlock()
	if hook != nil {
		hook(ctx, targets)
	}
	if err := ctx.Err(); err != nil {
		results := make([]APIKeySlotRefreshResult, len(targets))
		for i := range results {
			results[i].Err = err
		}
		return results, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	results := make([]APIKeySlotRefreshResult, len(targets))
	now := time.Now()
	for i, target := range targets {
		exp, ok := c.slots[target.RequestID]
		if !ok || !now.Before(exp) {
			results[i] = APIKeySlotRefreshResult{Exists: false}
			continue
		}
		c.slots[target.RequestID] = now.Add(3 * time.Second)
		results[i] = APIKeySlotRefreshResult{Exists: true}
	}
	return results, nil
}

func (c *apiKeyBatchLifecycleCache) ReleaseAPIKeySlot(_ context.Context, _ int64, id string) error {
	c.mu.Lock()
	hook := c.onRelease
	c.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releases = append(c.releases, id)
	delete(c.slots, id)
	return nil
}

func TestAPIKeySlotLifecycleBatchPipelineAndLazyExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newAPIKeyBatchLifecycleCache()
		svc := NewConcurrencyService(cache)

		const n = 5
		releases := make([]func(), n)
		for i := 0; i < n; i++ {
			releases[i] = svc.TrackAPIKeySlot(context.Background(), int64(10+i))
		}
		synctest.Wait()

		time.Sleep(5 * time.Second)
		synctest.Wait()

		cache.mu.Lock()
		require.Zero(t, cache.singleCalls, "batch-capable cache must use RefreshAPIKeySlotsBatch")
		require.GreaterOrEqual(t, cache.batchCalls, 4)
		require.Len(t, cache.slots, n)
		for _, exp := range cache.slots {
			require.True(t, time.Now().Before(exp))
		}
		cache.mu.Unlock()

		for _, rel := range releases {
			rel()
		}
		synctest.Wait()

		svc.apiKeySlotRenewer.mu.Lock()
		running := svc.apiKeySlotRenewer.running
		entryCount := len(svc.apiKeySlotRenewer.entries)
		svc.apiKeySlotRenewer.mu.Unlock()
		require.False(t, running, "shared renewer must exit when active entries drop to 0")
		require.Zero(t, entryCount)

		// Re-entering 0->1 after automatic exit must work cleanly.
		rel2 := svc.TrackAPIKeySlot(context.Background(), 99)
		synctest.Wait()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		rel2()
		synctest.Wait()
	})
}

func TestAPIKeySlotLifecycleBatchPauseAndCancelLiveInRound(t *testing.T) {
	t.Run("pausing one slot does not cancel healthy peer in same batch round", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cache := newAPIKeyBatchLifecycleCache()
			entered := make(chan struct{})
			unblock := make(chan struct{})
			var roundCtxErr error
			cache.onBatchStart = func(ctx context.Context, targets []APIKeySlotRefreshTarget) {
				require.Len(t, targets, 2)
				close(entered)
				select {
				case <-unblock:
				case <-ctx.Done():
				}
				roundCtxErr = ctx.Err()
			}

			svc := NewConcurrencyService(cache)
			_, release1, pause1 := svc.TrackAPIKeySlotOwned(context.Background(), 1)
			_, release2, _ := svc.TrackAPIKeySlotOwned(context.Background(), 2)
			synctest.Wait()

			time.Sleep(time.Second)
			<-entered

			// Pause slot 1 while slot 2 is still healthy: pause1 must wait for round.done
			// without canceling the shared roundCtx and without releasing slot 1.
			pauseDone := make(chan struct{})
			go func() {
				defer close(pauseDone)
				pause1()
			}()
			synctest.Wait()

			select {
			case <-pauseDone:
				t.Fatal("pause1 returned before in-flight batch round completed")
			default:
			}

			close(unblock)
			<-pauseDone
			require.NoError(t, roundCtxErr, "healthy peer must keep roundCtx alive")

			cache.mu.Lock()
			require.Empty(t, cache.releases, "pause must never delete slot during Live transfer")
			cache.mu.Unlock()

			release2()
			release1()
			synctest.Wait()
		})
	})

	t.Run("canceling or pausing last live slot in round cancels roundCtx immediately", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cache := newAPIKeyBatchLifecycleCache()
			entered := make(chan struct{})
			cache.onBatchStart = func(ctx context.Context, _ []APIKeySlotRefreshTarget) {
				close(entered)
				<-ctx.Done()
			}

			svc := NewConcurrencyService(cache)
			ctx1, cancel1 := context.WithCancel(context.Background())
			_, release1, _ := svc.TrackAPIKeySlotOwned(ctx1, 1)
			_, release2, pause2 := svc.TrackAPIKeySlotOwned(context.Background(), 2)
			synctest.Wait()

			time.Sleep(time.Second)
			<-entered

			// Cancel 1 -> liveInRound drops 2->1 (still blocked).
			cancel1()
			synctest.Wait()
			// Pause 2 -> liveInRound drops 1->0 -> roundCancel fires immediately without 2s timeout!
			before := time.Now()
			pause2()
			require.Equal(t, before, time.Now(), "pause2 should unblock immediately via roundCancel")

			release1()
			release2()
			synctest.Wait()
		})
	})
}

func TestAPIKeySlotLifecycleMissingMemberConcurrentReleaseWaits(t *testing.T) {
	// Run outside synctest because sync.OnceFunc blocks concurrent callers on an
	// internal sync.Mutex, which synctest.Wait does not treat as durably blocked.
	cache := newAPIKeyBatchLifecycleCache()
	cache.interval = 20 * time.Millisecond
	releaseStarted := make(chan struct{})
	releaseGate := make(chan struct{})
	cache.onRelease = func(_ string) {
		close(releaseStarted)
		<-releaseGate
	}

	svc := NewConcurrencyService(cache)
	t.Cleanup(svc.StopAPIKeySlotRenewer)
	id, release, _ := svc.TrackAPIKeySlotOwned(context.Background(), 8)

	// Administratively delete the member so the next batch refresh returns Exists=false.
	cache.mu.Lock()
	delete(cache.slots, id)
	cache.mu.Unlock()

	select {
	case <-releaseStarted:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for async deleteOnce on missing member")
	}

	// Concurrent release() MUST wait for the async sync.OnceFunc cleanup to complete.
	callerDone := make(chan struct{})
	go func() {
		defer close(callerDone)
		release()
	}()

	select {
	case <-callerDone:
		t.Fatal("release() returned before async deleteOnce completed")
	case <-time.After(40 * time.Millisecond):
	}

	close(releaseGate)
	select {
	case <-callerDone:
	case <-time.After(time.Second):
		t.Fatal("release() did not unblock after async deleteOnce finished")
	}

	cache.mu.Lock()
	require.Equal(t, []string{id}, cache.releases)
	cache.mu.Unlock()
}

func TestAPIKeySlotLifecycleStopExitsCleanlyAndZeroValueUsable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newAPIKeyBatchLifecycleCache()
		entered := make(chan struct{})
		cache.onBatchStart = func(ctx context.Context, _ []APIKeySlotRefreshTarget) {
			close(entered)
			<-ctx.Done()
		}
		// Zero-value ConcurrencyService (only cache field set) must work without constructor.
		svc := &ConcurrencyService{cache: cache}
		release := svc.TrackAPIKeySlot(context.Background(), 7)
		synctest.Wait()

		time.Sleep(time.Second)
		<-entered

		before := time.Now()
		svc.StopAPIKeySlotRenewer()
		require.Equal(t, before, time.Now(), "Stop must cancel blocked refresh round immediately")
		release()
		synctest.Wait()
	})
}

type nonComparableAPIKeyRefreshCache struct {
	*stubConcurrencyCacheForTest
	tags      []string // intentionally non-comparable
	refreshes *int64
	mu        *sync.Mutex
}

func (c nonComparableAPIKeyRefreshCache) TrackAPIKeySlot(_ context.Context, _ int64, _ string) error {
	return nil
}
func (c nonComparableAPIKeyRefreshCache) ReleaseAPIKeySlot(_ context.Context, _ int64, _ string) error {
	return nil
}
func (c nonComparableAPIKeyRefreshCache) APIKeySlotRefreshInterval() time.Duration {
	return time.Second
}
func (c nonComparableAPIKeyRefreshCache) RefreshAPIKeySlot(_ context.Context, _ int64, _ string) (bool, error) {
	c.mu.Lock()
	*c.refreshes++
	c.mu.Unlock()
	return true, nil
}

func TestAPIKeySlotLifecycleNonComparableRefreshCacheDoesNotPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var refreshes int64
		cache := nonComparableAPIKeyRefreshCache{
			stubConcurrencyCacheForTest: &stubConcurrencyCacheForTest{},
			tags:                        []string{"a"},
			refreshes:                   &refreshes,
			mu:                          &mu,
		}
		svc := NewConcurrencyService(cache)
		rel1 := svc.TrackAPIKeySlot(context.Background(), 1)
		rel2 := svc.TrackAPIKeySlot(context.Background(), 2)
		synctest.Wait()

		time.Sleep(time.Second)
		synctest.Wait()

		mu.Lock()
		got := refreshes
		mu.Unlock()
		require.GreaterOrEqual(t, got, int64(2))

		rel1()
		rel2()
		synctest.Wait()
	})
}

type shortResultBatchRefreshCache struct {
	apiKeyBatchLifecycleCache
}

func (c *shortResultBatchRefreshCache) RefreshAPIKeySlotsBatch(_ context.Context, targets []APIKeySlotRefreshTarget) ([]APIKeySlotRefreshResult, error) {
	c.mu.Lock()
	c.batchCalls++
	c.mu.Unlock()
	// Intentionally return a truncated slice with nil error.
	if len(targets) == 0 {
		return nil, nil
	}
	return []APIKeySlotRefreshResult{{Exists: true}}, nil
}

func TestAPIKeySlotLifecycleShortBatchResultNeverDeletesLiveSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := &shortResultBatchRefreshCache{
			apiKeyBatchLifecycleCache: *newAPIKeyBatchLifecycleCache(),
		}
		svc := NewConcurrencyService(cache)
		rel1 := svc.TrackAPIKeySlot(context.Background(), 1)
		rel2 := svc.TrackAPIKeySlot(context.Background(), 2)
		synctest.Wait()

		time.Sleep(time.Second)
		synctest.Wait()

		cache.mu.Lock()
		require.Equal(t, 1, cache.batchCalls)
		require.Empty(t, cache.releases, "missing batch result element must be treated as error, never !Exists")
		cache.mu.Unlock()

		// Both slots must still be tracked and refreshed on the next cycle.
		time.Sleep(time.Second)
		synctest.Wait()
		cache.mu.Lock()
		require.Equal(t, 2, cache.batchCalls)
		require.Empty(t, cache.releases)
		cache.mu.Unlock()

		rel1()
		rel2()
		synctest.Wait()
	})
}

func TestAPIKeySlotLifecycleMissingMemberPauseAndStopJoinAsyncDelete(t *testing.T) {
	t.Run("pause waits for async deleteOnce launched by missing member", func(t *testing.T) {
		cache := newAPIKeyBatchLifecycleCache()
		cache.interval = 20 * time.Millisecond
		releaseStarted := make(chan struct{})
		releaseGate := make(chan struct{})
		cache.onRelease = func(_ string) {
			close(releaseStarted)
			<-releaseGate
		}

		svc := NewConcurrencyService(cache)
		t.Cleanup(svc.StopAPIKeySlotRenewer)
		id, _, pause := svc.TrackAPIKeySlotOwned(context.Background(), 8)

		cache.mu.Lock()
		delete(cache.slots, id)
		cache.mu.Unlock()

		select {
		case <-releaseStarted:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for async deleteOnce on missing member")
		}

		pauseDone := make(chan struct{})
		go func() {
			defer close(pauseDone)
			pause()
		}()

		select {
		case <-pauseDone:
			t.Fatal("pause() returned while async deleteOnce was still running")
		case <-time.After(40 * time.Millisecond):
		}

		close(releaseGate)
		select {
		case <-pauseDone:
		case <-time.After(time.Second):
			t.Fatal("pause() did not unblock after async deleteOnce finished")
		}
	})

	t.Run("Stop waits for retrying async deleteOnce without leaking goroutines", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cache := newAPIKeyBatchLifecycleCache()
			releaseStarted := make(chan struct{})
			var startedOnce sync.Once
			cache.onRelease = func(_ string) {
				startedOnce.Do(func() { close(releaseStarted) })
			}
			retrying := &retryingBatchReleaseCache{
				apiKeyBatchLifecycleCache: cache,
				failFirst:                 2,
			}
			svc := NewConcurrencyService(retrying)
			id, _, _ := svc.TrackAPIKeySlotOwned(context.Background(), 8)
			synctest.Wait()

			cache.mu.Lock()
			delete(cache.slots, id) // simulate administrative removal
			cache.mu.Unlock()

			// Wait until refresh returns !Exists and async deleteOnce begins its first (failing) attempt.
			<-releaseStarted
			// Stop while async deleteOnce is in its 100ms+200ms retry backoff:
			// Stop must wait for deleteWG so all 3 attempts finish and synctest sees zero leaked goroutines.
			svc.StopAPIKeySlotRenewer()

			cache.mu.Lock()
			require.Len(t, cache.releases, 3, "Stop must join async deleteOnce retries to completion")
			cache.mu.Unlock()
		})
	})
}

type retryingBatchReleaseCache struct {
	*apiKeyBatchLifecycleCache
	failFirst int
}

func (c *retryingBatchReleaseCache) ReleaseAPIKeySlot(ctx context.Context, apiKeyID int64, id string) error {
	_ = c.apiKeyBatchLifecycleCache.ReleaseAPIKeySlot(ctx, apiKeyID, id)
	c.mu.Lock()
	attempts := len(c.releases)
	c.mu.Unlock()
	if attempts <= c.failFirst {
		return errors.New("transient release failure")
	}
	return nil
}

type partialErrorBatchRefreshCache struct {
	*apiKeyBatchLifecycleCache
	fn func(targets []APIKeySlotRefreshTarget) ([]APIKeySlotRefreshResult, error)
}

func (c *partialErrorBatchRefreshCache) RefreshAPIKeySlotsBatch(_ context.Context, targets []APIKeySlotRefreshTarget) ([]APIKeySlotRefreshResult, error) {
	c.mu.Lock()
	c.batchCalls++
	c.mu.Unlock()
	return c.fn(targets)
}

func TestAPIKeySlotLifecyclePartialBatchErrorKeepsExplicitMissingResult(t *testing.T) {
	t.Run("explicit !Exists is cleaned up even when sibling returns batch error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := newAPIKeyBatchLifecycleCache()
			cache := &partialErrorBatchRefreshCache{
				apiKeyBatchLifecycleCache: base,
				fn: func(targets []APIKeySlotRefreshTarget) ([]APIKeySlotRefreshResult, error) {
					res := make([]APIKeySlotRefreshResult, len(targets))
					for i, tgt := range targets {
						if tgt.APIKeyID == 1 {
							res[i] = APIKeySlotRefreshResult{Exists: false, Err: nil}
						} else {
							res[i] = APIKeySlotRefreshResult{Exists: false, Err: context.Canceled}
						}
					}
					return res, context.Canceled
				},
			}
			svc := NewConcurrencyService(cache)
			id1, rel1, _ := svc.TrackAPIKeySlotOwned(context.Background(), 1)
			_, rel2, _ := svc.TrackAPIKeySlotOwned(context.Background(), 2)
			synctest.Wait()

			time.Sleep(time.Second)
			synctest.Wait()

			base.mu.Lock()
			require.Equal(t, []string{id1}, base.releases, "explicitly missing slot must be cleaned up while errored peer stays alive")
			base.mu.Unlock()

			rel1()
			rel2()
			synctest.Wait()
		})
	})

	t.Run("all-zero results with non-nil batchErr fails closed without deleting slots", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := newAPIKeyBatchLifecycleCache()
			cache := &partialErrorBatchRefreshCache{
				apiKeyBatchLifecycleCache: base,
				fn: func(targets []APIKeySlotRefreshTarget) ([]APIKeySlotRefreshResult, error) {
					return make([]APIKeySlotRefreshResult, len(targets)), context.Canceled
				},
			}
			svc := NewConcurrencyService(cache)
			rel1 := svc.TrackAPIKeySlot(context.Background(), 1)
			rel2 := svc.TrackAPIKeySlot(context.Background(), 2)
			synctest.Wait()

			time.Sleep(time.Second)
			synctest.Wait()

			base.mu.Lock()
			require.Empty(t, base.releases, "unpopulated zero-value results with batchErr must never delete live slots")
			base.mu.Unlock()

			rel1()
			rel2()
			synctest.Wait()
		})
	})
}
