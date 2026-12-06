//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9" //nolint:depguard // Exercise snapshotCache distributed Redis lock/unlock script against miniredis.
	"github.com/stretchr/testify/require"
)

func TestSnapshotPayloadAs_RedisRawMessage(t *testing.T) {
	raw := json.RawMessage(`[{"value":7}]`)
	got, err := snapshotPayloadAs[[]struct {
		Value int `json:"value"`
	}](raw)
	require.NoError(t, err)
	require.Equal(t, 7, got[0].Value)
}

func TestSnapshotCache_SetAndGet(t *testing.T) {
	c := newSnapshotCache(5 * time.Second)

	entry := c.Set("key1", map[string]string{"hello": "world"})
	require.NotEmpty(t, entry.ETag)
	require.NotNil(t, entry.Payload)

	got, ok := c.Get("key1")
	require.True(t, ok)
	require.Equal(t, entry.ETag, got.ETag)
}

func TestSnapshotCache_Expiration(t *testing.T) {
	c := newSnapshotCache(1 * time.Millisecond)

	c.Set("key1", "value")
	time.Sleep(5 * time.Millisecond)

	_, ok := c.Get("key1")
	require.False(t, ok, "expired entry should not be returned")
}

func TestSnapshotCache_SweepsExpiredEntriesOnAccess(t *testing.T) {
	c := newSnapshotCache(time.Minute)
	c.sweepEvery = time.Second
	c.Set("expired", "value")
	c.mu.Lock()
	entry := c.items["expired"]
	entry.ExpiresAt = time.Now().Add(-time.Second)
	c.items["expired"] = entry
	c.lastSweepAt = time.Now().Add(-2 * time.Second)
	c.mu.Unlock()
	c.Set("fresh", "value")

	c.mu.Lock()
	_, expiredStillStored := c.items["expired"]
	c.mu.Unlock()
	require.False(t, expiredStillStored)
}

func TestSnapshotCache_BoundsEntries(t *testing.T) {
	c := newSnapshotCache(time.Minute)
	for i := 0; i < reportCacheMaxEntries+1; i++ {
		c.Set(fmt.Sprintf("key-%d", i), i)
	}

	c.mu.Lock()
	count := len(c.items)
	c.mu.Unlock()
	require.LessOrEqual(t, count, reportCacheMaxEntries)
}

func TestSnapshotCache_GetEmptyKey(t *testing.T) {
	c := newSnapshotCache(5 * time.Second)
	_, ok := c.Get("")
	require.False(t, ok)
}

func TestSnapshotCache_GetMiss(t *testing.T) {
	c := newSnapshotCache(5 * time.Second)
	_, ok := c.Get("nonexistent")
	require.False(t, ok)
}

func TestSnapshotCache_NilReceiver(t *testing.T) {
	var c *snapshotCache
	_, ok := c.Get("key")
	require.False(t, ok)

	entry := c.Set("key", "value")
	require.Empty(t, entry.ETag)
}

func TestSnapshotCache_SetEmptyKey(t *testing.T) {
	c := newSnapshotCache(5 * time.Second)

	// Set with empty key should return entry but not store it
	entry := c.Set("", "value")
	require.NotEmpty(t, entry.ETag)

	_, ok := c.Get("")
	require.False(t, ok)
}

func TestSnapshotCache_DefaultTTL(t *testing.T) {
	c := newSnapshotCache(0)
	require.Equal(t, 30*time.Second, c.ttl)

	c2 := newSnapshotCache(-1 * time.Second)
	require.Equal(t, 30*time.Second, c2.ttl)
}

func TestSnapshotCache_ETagDeterministic(t *testing.T) {
	c := newSnapshotCache(5 * time.Second)
	payload := map[string]int{"a": 1, "b": 2}

	entry1 := c.Set("k1", payload)
	entry2 := c.Set("k2", payload)
	require.Equal(t, entry1.ETag, entry2.ETag, "same payload should produce same ETag")
}

func TestSnapshotCache_ETagFormat(t *testing.T) {
	c := newSnapshotCache(5 * time.Second)
	entry := c.Set("k", "test")
	// ETag should be quoted hex string: "abcdef..."
	require.True(t, len(entry.ETag) > 2)
	require.Equal(t, byte('"'), entry.ETag[0])
	require.Equal(t, byte('"'), entry.ETag[len(entry.ETag)-1])
}

func TestBuildETagFromAny_UnmarshalablePayload(t *testing.T) {
	// channels are not JSON-serializable
	etag := buildETagFromAny(make(chan int))
	require.Empty(t, etag)
}

func TestSnapshotCache_GetOrLoad_MissThenHit(t *testing.T) {
	c := newSnapshotCache(5 * time.Second)
	var loads atomic.Int32

	entry, hit, err := c.GetOrLoad("key1", func() (any, error) {
		loads.Add(1)
		return map[string]string{"hello": "world"}, nil
	})
	require.NoError(t, err)
	require.False(t, hit)
	require.NotEmpty(t, entry.ETag)
	require.Equal(t, int32(1), loads.Load())

	entry2, hit, err := c.GetOrLoad("key1", func() (any, error) {
		loads.Add(1)
		return map[string]string{"unexpected": "value"}, nil
	})
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, entry.ETag, entry2.ETag)
	require.Equal(t, int32(1), loads.Load())
}

func TestSnapshotCache_GetOrLoad_ConcurrentSingleflight(t *testing.T) {
	c := newSnapshotCache(5 * time.Second)
	var loads atomic.Int32
	start := make(chan struct{})
	const callers = 8
	errCh := make(chan error, callers)

	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			<-start
			_, _, err := c.GetOrLoad("shared", func() (any, error) {
				loads.Add(1)
				time.Sleep(20 * time.Millisecond)
				return "value", nil
			})
			errCh <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		require.NoError(t, err)
	}

	require.Equal(t, int32(1), loads.Load())
}

func TestParseBoolQueryWithDefault(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		def  bool
		want bool
	}{
		{"empty returns default true", "", true, true},
		{"empty returns default false", "", false, false},
		{"1", "1", false, true},
		{"true", "true", false, true},
		{"TRUE", "TRUE", false, true},
		{"yes", "yes", false, true},
		{"on", "on", false, true},
		{"0", "0", true, false},
		{"false", "false", true, false},
		{"FALSE", "FALSE", true, false},
		{"no", "no", true, false},
		{"off", "off", true, false},
		{"whitespace trimmed", "  true  ", false, true},
		{"unknown returns default true", "maybe", true, true},
		{"unknown returns default false", "maybe", false, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseBoolQueryWithDefault(tc.raw, tc.def)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSnapshotCache_SharedLockUnlockUsesHoistedScript(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		ConfigureReportCacheRedis(nil)
		_ = client.Close()
	})
	ConfigureReportCacheRedis(client)

	c := newNamedSnapshotCache("test-lock", time.Minute)
	lockKey, token, acquired := c.sharedLock(context.Background(), "report-key")
	require.True(t, acquired)
	require.NotEmpty(t, lockKey)
	require.NotEmpty(t, token)
	require.True(t, mr.Exists(lockKey))

	// Wrong token must not release another owner's lock.
	c.sharedUnlock(lockKey, "wrong-token")
	require.True(t, mr.Exists(lockKey))

	// Matching token releases the lock via snapshotCacheReleaseLockScript.
	c.sharedUnlock(lockKey, token)
	require.False(t, mr.Exists(lockKey))
}

func TestSnapshotCache_GetOrLoadContextWithRefresh_BypassesUpdatesAndDebounces(t *testing.T) {
	c := newSnapshotCache(time.Minute)
	c.refreshCooldown = 40 * time.Millisecond

	var loads atomic.Int32
	loadValue := func() (any, error) {
		n := loads.Add(1)
		return map[string]int{"version": int(n)}, nil
	}

	// 1. Initial normal load populates cache.
	e1, hit, err := c.GetOrLoadContextWithRefresh(context.Background(), "k1", false, loadValue)
	require.NoError(t, err)
	require.False(t, hit)
	require.Equal(t, int32(1), loads.Load())

	// 2. Normal read hits cache.
	e2, hit, err := c.GetOrLoadContextWithRefresh(context.Background(), "k1", false, loadValue)
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, e1.ETag, e2.ETag)
	require.Equal(t, int32(1), loads.Load())

	// 3. Explicit refresh right after initial load bypasses cache and updates it.
	e3, hit, err := c.GetOrLoadContextWithRefresh(context.Background(), "k1", true, loadValue)
	require.NoError(t, err)
	require.False(t, hit)
	require.NotEqual(t, e1.ETag, e3.ETag)
	require.Equal(t, int32(2), loads.Load())

	// 4. Rapid repeat refresh inside cooldown reuses the freshly loaded entry.
	e4, hit, err := c.GetOrLoadContextWithRefresh(context.Background(), "k1", true, loadValue)
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, e3.ETag, e4.ETag)
	require.Equal(t, int32(2), loads.Load())

	// 5. After cooldown expires, refresh reloads again and updates normal reads.
	time.Sleep(50 * time.Millisecond)
	e5, hit, err := c.GetOrLoadContextWithRefresh(context.Background(), "k1", true, loadValue)
	require.NoError(t, err)
	require.False(t, hit)
	require.NotEqual(t, e3.ETag, e5.ETag)
	require.Equal(t, int32(3), loads.Load())

	e6, hit, err := c.GetOrLoadContextWithRefresh(context.Background(), "k1", false, loadValue)
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, e5.ETag, e6.ETag)
	require.Equal(t, int32(3), loads.Load())
}

func TestSnapshotCache_GetOrLoadContextWithRefresh_ConcurrentSingleflight(t *testing.T) {
	c := newSnapshotCache(time.Minute)
	c.refreshCooldown = 0
	c.Set("k1", map[string]int{"version": 0})

	var loads atomic.Int32
	start := make(chan struct{})
	const callers = 6
	errCh := make(chan error, callers)

	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			<-start
			_, _, err := c.GetOrLoadContextWithRefresh(context.Background(), "k1", true, func() (any, error) {
				loads.Add(1)
				time.Sleep(25 * time.Millisecond)
				return map[string]int{"version": 1}, nil
			})
			errCh <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		require.NoError(t, err)
	}
	require.Equal(t, int32(1), loads.Load())
}

func TestSnapshotCache_StaleNormalLoadDoesNotOverwriteConcurrentRefresh(t *testing.T) {
	c := newSnapshotCache(time.Minute)
	c.refreshCooldown = 0

	normalStarted := make(chan struct{})
	releaseNormal := make(chan struct{})
	normalDone := make(chan snapshotCacheEntry, 1)

	go func() {
		entry, _, err := c.GetOrLoadContext(context.Background(), "k1", func() (any, error) {
			close(normalStarted)
			<-releaseNormal
			return map[string]string{"v": "stale"}, nil
		})
		require.NoError(t, err)
		normalDone <- entry
	}()

	<-normalStarted

	freshEntry, hit, err := c.GetOrLoadContextWithRefresh(context.Background(), "k1", true, func() (any, error) {
		return map[string]string{"v": "fresh"}, nil
	})
	require.NoError(t, err)
	require.False(t, hit)

	close(releaseNormal)
	<-normalDone

	got, ok := c.Get("k1")
	require.True(t, ok)
	require.Equal(t, freshEntry.ETag, got.ETag, "stale normal load must not overwrite fresher refresh entry")
}
