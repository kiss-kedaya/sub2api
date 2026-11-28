package service

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"
	"weak"

	"github.com/stretchr/testify/require"
)

func TestOpenAIWSStateStore_BindGetDeleteResponseAccount(t *testing.T) {
	cache := &stubGatewayCache{}
	store := NewOpenAIWSStateStore(cache)
	ctx := context.Background()
	groupID := int64(7)

	require.NoError(t, store.BindResponseAccount(ctx, groupID, "resp_abc", 101, time.Minute))

	accountID, err := store.GetResponseAccount(ctx, groupID, "resp_abc")
	require.NoError(t, err)
	require.Equal(t, int64(101), accountID)

	require.NoError(t, store.DeleteResponseAccount(ctx, groupID, "resp_abc"))
	accountID, err = store.GetResponseAccount(ctx, groupID, "resp_abc")
	require.NoError(t, err)
	require.Zero(t, accountID)
}

func TestOpenAIWSStateStore_HTTPResponseOwnerPersistsAcrossStoreInstances(t *testing.T) {
	cache := &stubGatewayCache{}
	ctx := context.Background()
	groupID := int64(8)
	writer := NewOpenAIWSStateStore(cache)

	require.NoError(t, writer.BindHTTPResponseOwner(ctx, groupID, "resp_owned", 201, 301, time.Minute))
	userID, apiKeyID, found, err := writer.GetHTTPResponseOwner(ctx, groupID, "resp_owned")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(201), userID)
	require.Equal(t, int64(301), apiKeyID)

	reader := NewOpenAIWSStateStore(cache)
	userID, apiKeyID, found, err = reader.GetHTTPResponseOwner(ctx, groupID, "resp_owned")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(201), userID)
	require.Equal(t, int64(301), apiKeyID)
}

func TestOpenAIWSStateStore_ResponseConnTTL(t *testing.T) {
	store := NewOpenAIWSStateStore(nil)
	store.BindResponseConn("resp_conn", "conn_1", 30*time.Millisecond)

	connID, ok := store.GetResponseConn("resp_conn")
	require.True(t, ok)
	require.Equal(t, "conn_1", connID)

	time.Sleep(60 * time.Millisecond)
	_, ok = store.GetResponseConn("resp_conn")
	require.False(t, ok)
}

func TestOpenAIWSStateStore_SessionTurnStateTTL(t *testing.T) {
	store := NewOpenAIWSStateStore(nil)
	store.BindSessionTurnState(9, "session_hash_1", "turn_state_1", 30*time.Millisecond)

	state, ok := store.GetSessionTurnState(9, "session_hash_1")
	require.True(t, ok)
	require.Equal(t, "turn_state_1", state)

	// group 隔离
	_, ok = store.GetSessionTurnState(10, "session_hash_1")
	require.False(t, ok)

	time.Sleep(60 * time.Millisecond)
	_, ok = store.GetSessionTurnState(9, "session_hash_1")
	require.False(t, ok)
}

func TestOpenAIWSStateStore_SessionConnTTL(t *testing.T) {
	store := NewOpenAIWSStateStore(nil)
	store.BindSessionConn(9, "session_hash_conn_1", "conn_1", 30*time.Millisecond)

	connID, ok := store.GetSessionConn(9, "session_hash_conn_1")
	require.True(t, ok)
	require.Equal(t, "conn_1", connID)

	// group 隔离
	_, ok = store.GetSessionConn(10, "session_hash_conn_1")
	require.False(t, ok)

	time.Sleep(60 * time.Millisecond)
	_, ok = store.GetSessionConn(9, "session_hash_conn_1")
	require.False(t, ok)
}

func TestOpenAIWSStateStore_GetResponseAccount_NoStaleAfterCacheMiss(t *testing.T) {
	cache := &stubGatewayCache{sessionBindings: map[string]int64{}}
	store := NewOpenAIWSStateStore(cache)
	ctx := context.Background()
	groupID := int64(17)
	responseID := "resp_cache_stale"
	cacheKey := openAIWSResponseAccountCacheKey(responseID)

	cache.sessionBindings[cacheKey] = 501
	accountID, err := store.GetResponseAccount(ctx, groupID, responseID)
	require.NoError(t, err)
	require.Equal(t, int64(501), accountID)

	delete(cache.sessionBindings, cacheKey)
	accountID, err = store.GetResponseAccount(ctx, groupID, responseID)
	require.NoError(t, err)
	require.Zero(t, accountID, "上游缓存失效后不应继续命中本地陈旧映射")
}

func TestOpenAIWSStateStore_MaybeCleanupRemovesExpiredIncrementally(t *testing.T) {
	raw := NewOpenAIWSStateStore(nil)
	store, ok := raw.(*defaultOpenAIWSStateStore)
	require.True(t, ok)

	expiredAt := time.Now().Add(-time.Minute)
	total := 2048
	store.responseToConnMu.Lock()
	for i := 0; i < total; i++ {
		store.responseToConn[fmt.Sprintf("resp_%d", i)] = openAIWSConnBinding{
			connID:    "conn_incremental",
			expiresAt: expiredAt,
		}
	}
	store.responseToConnMu.Unlock()

	store.lastCleanupUnixNano.Store(time.Now().Add(-2 * openAIWSStateStoreCleanupInterval).UnixNano())
	store.maybeCleanup()

	store.responseToConnMu.RLock()
	remainingAfterFirst := len(store.responseToConn)
	store.responseToConnMu.RUnlock()
	require.Less(t, remainingAfterFirst, total, "单轮 cleanup 应至少有进展")
	require.Greater(t, remainingAfterFirst, 0, "增量清理不要求单轮清空全部键")

	for i := 0; i < 8; i++ {
		store.lastCleanupUnixNano.Store(time.Now().Add(-2 * openAIWSStateStoreCleanupInterval).UnixNano())
		store.maybeCleanup()
	}

	store.responseToConnMu.RLock()
	remaining := len(store.responseToConn)
	store.responseToConnMu.RUnlock()
	require.Zero(t, remaining, "多轮 cleanup 后应逐步清空全部过期键")
}

func TestEnsureBindingCapacity_EvictsOneWhenMapIsFull(t *testing.T) {
	bindings := map[string]int{
		"a": 1,
		"b": 2,
	}

	ensureBindingCapacity(bindings, "c", 2)
	bindings["c"] = 3

	require.Len(t, bindings, 2)
	require.Equal(t, 3, bindings["c"])
}

func TestEnsureBindingCapacity_DoesNotEvictWhenUpdatingExistingKey(t *testing.T) {
	bindings := map[string]int{
		"a": 1,
		"b": 2,
	}

	ensureBindingCapacity(bindings, "a", 2)
	bindings["a"] = 9

	require.Len(t, bindings, 2)
	require.Equal(t, 9, bindings["a"])
}

type openAIWSStateStoreTimeoutProbeCache struct {
	setHasDeadline    bool
	getHasDeadline    bool
	deleteHasDeadline bool
	setDeadlineDelta  time.Duration
	getDeadlineDelta  time.Duration
	delDeadlineDelta  time.Duration
}

func (c *openAIWSStateStoreTimeoutProbeCache) GetSessionAccountID(ctx context.Context, _ int64, _ string) (int64, error) {
	if deadline, ok := ctx.Deadline(); ok {
		c.getHasDeadline = true
		c.getDeadlineDelta = time.Until(deadline)
	}
	return 123, nil
}

func (c *openAIWSStateStoreTimeoutProbeCache) SetSessionAccountID(ctx context.Context, _ int64, _ string, _ int64, _ time.Duration) error {
	if deadline, ok := ctx.Deadline(); ok {
		c.setHasDeadline = true
		c.setDeadlineDelta = time.Until(deadline)
	}
	return errors.New("set failed")
}

func (c *openAIWSStateStoreTimeoutProbeCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (c *openAIWSStateStoreTimeoutProbeCache) DeleteSessionAccountID(ctx context.Context, _ int64, _ string) error {
	if deadline, ok := ctx.Deadline(); ok {
		c.deleteHasDeadline = true
		c.delDeadlineDelta = time.Until(deadline)
	}
	return nil
}

func (c *openAIWSStateStoreTimeoutProbeCache) SetGrokVideoPendingBilling(_ context.Context, _ string, _ []byte, _ time.Duration) error {
	return nil
}
func (c *openAIWSStateStoreTimeoutProbeCache) GetGrokVideoPendingBilling(_ context.Context, _ string) ([]byte, error) {
	return nil, nil
}
func (c *openAIWSStateStoreTimeoutProbeCache) ClaimGrokVideoBilled(_ context.Context, _ string, _ time.Duration) (bool, error) {
	return true, nil
}

func (c *openAIWSStateStoreTimeoutProbeCache) ReleaseGrokVideoBilled(_ context.Context, _ string) error {
	return nil
}

func (c *openAIWSStateStoreTimeoutProbeCache) SetReasoningContent(_ context.Context, _ string, _ string, _ time.Duration) error {
	return nil
}
func (c *openAIWSStateStoreTimeoutProbeCache) BlockSession(_ context.Context, _ int64, _ string, _ time.Duration) error {
	return nil
}

func (c *openAIWSStateStoreTimeoutProbeCache) IsSessionBlocked(_ context.Context, _ int64, _ string) (bool, error) {
	return false, nil
}

func (c *openAIWSStateStoreTimeoutProbeCache) GetReasoningContent(_ context.Context, _ string) (string, error) {
	return "", ErrReasoningContentNotFound
}

func TestOpenAIWSStateStore_RedisOpsUseShortTimeout(t *testing.T) {
	probe := &openAIWSStateStoreTimeoutProbeCache{}
	store := NewOpenAIWSStateStore(probe)
	ctx := context.Background()
	groupID := int64(5)

	err := store.BindResponseAccount(ctx, groupID, "resp_timeout_probe", 11, time.Minute)
	require.Error(t, err)

	accountID, getErr := store.GetResponseAccount(ctx, groupID, "resp_timeout_probe")
	require.NoError(t, getErr)
	require.Equal(t, int64(11), accountID, "本地缓存命中应优先返回已绑定账号")

	require.NoError(t, store.DeleteResponseAccount(ctx, groupID, "resp_timeout_probe"))

	require.True(t, probe.setHasDeadline, "SetSessionAccountID 应携带独立超时上下文")
	require.True(t, probe.deleteHasDeadline, "DeleteSessionAccountID 应携带独立超时上下文")
	require.False(t, probe.getHasDeadline, "GetSessionAccountID 本用例应由本地缓存命中，不触发 Redis 读取")
	require.Greater(t, probe.setDeadlineDelta, 2*time.Second)
	require.LessOrEqual(t, probe.setDeadlineDelta, 3*time.Second)
	require.Greater(t, probe.delDeadlineDelta, 2*time.Second)
	require.LessOrEqual(t, probe.delDeadlineDelta, 3*time.Second)

	probe2 := &openAIWSStateStoreTimeoutProbeCache{}
	store2 := NewOpenAIWSStateStore(probe2)
	accountID2, err2 := store2.GetResponseAccount(ctx, groupID, "resp_cache_only")
	require.NoError(t, err2)
	require.Equal(t, int64(123), accountID2)
	require.True(t, probe2.getHasDeadline, "GetSessionAccountID 在缓存未命中时应携带独立超时上下文")
	require.Greater(t, probe2.getDeadlineDelta, 2*time.Second)
	require.LessOrEqual(t, probe2.getDeadlineDelta, 3*time.Second)
}

func TestWithOpenAIWSStateStoreRedisTimeout_WithParentContext(t *testing.T) {
	ctx, cancel := withOpenAIWSStateStoreRedisTimeout(context.Background())
	defer cancel()
	require.NotNil(t, ctx)
	_, ok := ctx.Deadline()
	require.True(t, ok, "应附加短超时")
}

func TestOpenAIWSStateStore_GroupIsolationResponseAccountAndOwner(t *testing.T) {
	store := NewOpenAIWSStateStore(nil)
	ctx := context.Background()

	require.NoError(t, store.BindResponseAccount(ctx, 1, "resp_same", 101, time.Minute))
	require.NoError(t, store.BindResponseAccount(ctx, 2, "resp_same", 202, time.Minute))
	require.NoError(t, store.BindHTTPResponseOwner(ctx, 1, "resp_same", 10, 11, time.Minute))
	require.NoError(t, store.BindHTTPResponseOwner(ctx, 2, "resp_same", 20, 22, time.Minute))

	acc1, err := store.GetResponseAccount(ctx, 1, "resp_same")
	require.NoError(t, err)
	require.Equal(t, int64(101), acc1)

	acc2, err := store.GetResponseAccount(ctx, 2, "resp_same")
	require.NoError(t, err)
	require.Equal(t, int64(202), acc2)

	u1, k1, ok1, err := store.GetHTTPResponseOwner(ctx, 1, "resp_same")
	require.NoError(t, err)
	require.True(t, ok1)
	require.Equal(t, int64(10), u1)
	require.Equal(t, int64(11), k1)

	u2, k2, ok2, err := store.GetHTTPResponseOwner(ctx, 2, "resp_same")
	require.NoError(t, err)
	require.True(t, ok2)
	require.Equal(t, int64(20), u2)
	require.Equal(t, int64(22), k2)
}

func TestOpenAIWSStateStore_CleanupExpiredShrinksAndResetsMaps(t *testing.T) {
	raw := NewOpenAIWSStateStore(nil)
	store, ok := raw.(*defaultOpenAIWSStateStore)
	require.True(t, ok)

	ctx := context.Background()
	const total = 4096
	const keepLive = 256
	for i := 0; i < total; i++ {
		id := fmt.Sprintf("resp_%d", i)
		sess := fmt.Sprintf("sess_%d", i)
		require.NoError(t, store.BindResponseAccount(ctx, 7, id, int64(i+1), time.Hour))
		require.NoError(t, store.BindHTTPResponseOwner(ctx, 7, id, int64(i+1), int64(i+100), time.Hour))
		store.BindResponseConn(id, "conn_a", time.Hour)
		store.BindSessionTurnState(7, sess, "turn_a", time.Hour)
		store.BindSessionConn(7, sess, "conn_a", time.Hour)
	}

	expiredAt := time.Now().Add(-time.Minute)
	store.responseToAccountMu.Lock()
	for i := keepLive; i < total; i++ {
		k := openAIWSResponseKey{groupID: 7, responseID: fmt.Sprintf("resp_%d", i)}
		b := store.responseToAccount[k]
		b.expiresAt = expiredAt
		store.responseToAccount[k] = b
	}
	store.responseToAccountMu.Unlock()

	store.responseOwnerMu.Lock()
	for i := keepLive; i < total; i++ {
		k := openAIWSResponseKey{groupID: 7, responseID: fmt.Sprintf("resp_%d", i)}
		b := store.responseOwners[k]
		b.expiresAt = expiredAt
		store.responseOwners[k] = b
	}
	store.responseOwnerMu.Unlock()

	store.responseToConnMu.Lock()
	for i := keepLive; i < total; i++ {
		k := fmt.Sprintf("resp_%d", i)
		b := store.responseToConn[k]
		b.expiresAt = expiredAt
		store.responseToConn[k] = b
	}
	store.responseToConnMu.Unlock()

	store.sessionToTurnStateMu.Lock()
	for i := keepLive; i < total; i++ {
		k := openAIWSSessionKey{groupID: 7, sessionHash: fmt.Sprintf("sess_%d", i)}
		b := store.sessionToTurnState[k]
		b.expiresAt = expiredAt
		store.sessionToTurnState[k] = b
	}
	store.sessionToTurnStateMu.Unlock()

	store.sessionToConnMu.Lock()
	for i := keepLive; i < total; i++ {
		k := openAIWSSessionKey{groupID: 7, sessionHash: fmt.Sprintf("sess_%d", i)}
		b := store.sessionToConn[k]
		b.expiresAt = expiredAt
		store.sessionToConn[k] = b
	}
	store.sessionToConnMu.Unlock()

	// Partial expiry (>75% expired): CleanupExpired shrinks peak down to live count.
	store.CleanupExpired()
	require.Len(t, store.responseToAccount, keepLive)
	require.Equal(t, keepLive, store.responseToAccountPeak)
	require.Len(t, store.responseOwners, keepLive)
	require.Equal(t, keepLive, store.responseOwnersPeak)
	require.Len(t, store.responseToConn, keepLive)
	require.Equal(t, keepLive, store.responseToConnPeak)
	require.Len(t, store.sessionToTurnState, keepLive)
	require.Equal(t, keepLive, store.sessionToTurnStatePeak)
	require.Len(t, store.sessionToConn, keepLive)
	require.Equal(t, keepLive, store.sessionToConnPeak)

	// Surviving entries must still be intact.
	acc, err := store.GetResponseAccount(ctx, 7, "resp_0")
	require.NoError(t, err)
	require.Equal(t, int64(1), acc)

	// Expire remaining entries -> CleanupExpired resets maps and peaks to 0.
	store.responseToAccountMu.Lock()
	for k, b := range store.responseToAccount {
		b.expiresAt = expiredAt
		store.responseToAccount[k] = b
	}
	store.responseToAccountMu.Unlock()
	store.responseOwnerMu.Lock()
	for k, b := range store.responseOwners {
		b.expiresAt = expiredAt
		store.responseOwners[k] = b
	}
	store.responseOwnerMu.Unlock()
	store.responseToConnMu.Lock()
	for k, b := range store.responseToConn {
		b.expiresAt = expiredAt
		store.responseToConn[k] = b
	}
	store.responseToConnMu.Unlock()
	store.sessionToTurnStateMu.Lock()
	for k, b := range store.sessionToTurnState {
		b.expiresAt = expiredAt
		store.sessionToTurnState[k] = b
	}
	store.sessionToTurnStateMu.Unlock()
	store.sessionToConnMu.Lock()
	for k, b := range store.sessionToConn {
		b.expiresAt = expiredAt
		store.sessionToConn[k] = b
	}
	store.sessionToConnMu.Unlock()

	store.CleanupExpired()
	require.Empty(t, store.responseToAccount)
	require.Zero(t, store.responseToAccountPeak)
	require.Empty(t, store.responseOwners)
	require.Zero(t, store.responseOwnersPeak)
	require.Empty(t, store.responseToConn)
	require.Zero(t, store.responseToConnPeak)
	require.Empty(t, store.sessionToTurnState)
	require.Zero(t, store.sessionToTurnStatePeak)
	require.Empty(t, store.sessionToConn)
	require.Zero(t, store.sessionToConnPeak)
}

func TestOpenAIWSStateStore_LongIdleTriggersFullSweepWithoutGoroutineLeak(t *testing.T) {
	runtime.GC()
	beforeGoroutines := runtime.NumGoroutine()

	stores := make([]OpenAIWSStateStore, 32)
	for i := range stores {
		stores[i] = NewOpenAIWSStateStore(nil)
	}
	require.LessOrEqual(t, runtime.NumGoroutine(), beforeGoroutines+4, "NewOpenAIWSStateStore must not leak background goroutines")

	store, ok := stores[0].(*defaultOpenAIWSStateStore)
	require.True(t, ok)

	expiredAt := time.Now().Add(-time.Hour)
	store.responseToAccountMu.Lock()
	for i := 0; i < 4096; i++ {
		store.responseToAccount[openAIWSResponseKey{groupID: 1, responseID: fmt.Sprintf("resp_%d", i)}] = openAIWSAccountBinding{
			accountID: 99,
			expiresAt: expiredAt,
		}
	}
	store.responseToAccountPeak = 4096
	store.responseToAccountMu.Unlock()

	// Simulate 15 minutes of zero traffic before the next request arrives.
	store.lastCleanupUnixNano.Store(time.Now().Add(-15 * openAIWSStateStoreCleanupInterval).UnixNano())
	_, err := store.GetResponseAccount(context.Background(), 1, "resp_missing")
	require.NoError(t, err)

	store.responseToAccountMu.RLock()
	require.Empty(t, store.responseToAccount)
	require.Zero(t, store.responseToAccountPeak)
	store.responseToAccountMu.RUnlock()
}

//go:noinline
func bindSubstringFromLargeBuffer(store OpenAIWSStateStore) weak.Pointer[byte] {
	large := strings.Repeat("z", 1<<20)
	buf := []byte(large)
	copy(buf[:16], "resp_detached_01")
	sub := string(buf)
	wp := weak.Make(unsafe.StringData(sub))
	_ = store.BindResponseAccount(context.Background(), 3, sub[:16], 42, time.Hour)
	_ = store.BindHTTPResponseOwner(context.Background(), 3, sub[:16], 11, 22, time.Hour)
	store.BindResponseConn(sub[:16], sub[:16], time.Hour)
	store.BindSessionTurnState(3, sub[:16], sub[:16], time.Hour)
	store.BindSessionConn(3, sub[:16], sub[:16], time.Hour)
	return wp
}

func TestOpenAIWSStateStore_DetachesSubstringFromLargeBuffer(t *testing.T) {
	store := NewOpenAIWSStateStore(nil)
	wpInsert := bindSubstringFromLargeBuffer(store)
	// Update all existing bindings with slices of a second 1 MiB string to verify
	// map-key overwrite in Go 1.26+ does not pin the caller's backing storage.
	wpUpdate := bindSubstringFromLargeBuffer(store)
	defer runtime.KeepAlive(store)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if wpInsert.Value() == nil && wpUpdate.Value() == nil {
			acc, err := store.GetResponseAccount(context.Background(), 3, "resp_detached_01")
			require.NoError(t, err)
			require.Equal(t, int64(42), acc)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("state store retained large backing string (insertCollected=%v updateCollected=%v)", wpInsert.Value() == nil, wpUpdate.Value() == nil)
}

func TestOpenAIWSStateStore_ZeroAllocHotLookups(t *testing.T) {
	store := NewOpenAIWSStateStore(nil)
	ctx := context.Background()
	const groupID = int64(1024)
	const respID = "resp_0123456789abcdef0123456789abcdef"
	const sessHash = "sess_0123456789abcdef0123456789abcdef"

	require.NoError(t, store.BindResponseAccount(ctx, groupID, respID, 77, time.Hour))
	require.NoError(t, store.BindHTTPResponseOwner(ctx, groupID, respID, 88, 99, time.Hour))
	store.BindSessionTurnState(groupID, sessHash, "turn_state_token", time.Hour)
	store.BindSessionConn(groupID, sessHash, "conn_xyz", time.Hour)

	require.Zero(t, testing.AllocsPerRun(100, func() {
		_, _ = store.GetResponseAccount(ctx, groupID, respID)
	}), "GetResponseAccount should not allocate")
	require.Zero(t, testing.AllocsPerRun(100, func() {
		_, _, _, _ = store.GetHTTPResponseOwner(ctx, groupID, respID)
	}), "GetHTTPResponseOwner should not allocate")
	require.Zero(t, testing.AllocsPerRun(100, func() {
		_ = store.BindResponseAccount(ctx, groupID, respID, 77, time.Hour)
	}), "BindResponseAccount update should not allocate")
	require.Zero(t, testing.AllocsPerRun(100, func() {
		_ = store.BindHTTPResponseOwner(ctx, groupID, respID, 88, 99, time.Hour)
	}), "BindHTTPResponseOwner update should not allocate")
	require.Zero(t, testing.AllocsPerRun(100, func() {
		_, _ = store.GetSessionTurnState(groupID, sessHash)
	}), "GetSessionTurnState should not allocate")
	require.Zero(t, testing.AllocsPerRun(100, func() {
		_, _ = store.GetSessionConn(groupID, sessHash)
	}), "GetSessionConn should not allocate")
}

func BenchmarkOpenAIWSStateStoreHotPaths(b *testing.B) {
	ctx := context.Background()
	const groupID = int64(1024)
	const respID = "resp_0123456789abcdef0123456789abcdef"
	const sessHash = "sess_0123456789abcdef0123456789abcdef"

	store := NewOpenAIWSStateStore(nil)
	_ = store.BindResponseAccount(ctx, groupID, respID, 77, time.Hour)
	_ = store.BindHTTPResponseOwner(ctx, groupID, respID, 88, 99, time.Hour)
	store.BindSessionTurnState(groupID, sessHash, "turn_state_token", time.Hour)
	store.BindSessionConn(groupID, sessHash, "conn_xyz", time.Hour)

	b.Run("GetResponseAccount", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			acc, err := store.GetResponseAccount(ctx, groupID, respID)
			if err != nil || acc != 77 {
				b.Fatalf("unexpected result: acc=%d err=%v", acc, err)
			}
		}
	})

	b.Run("GetHTTPResponseOwner", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			u, k, ok, err := store.GetHTTPResponseOwner(ctx, groupID, respID)
			if err != nil || !ok || u != 88 || k != 99 {
				b.Fatalf("unexpected result: u=%d k=%d ok=%v err=%v", u, k, ok, err)
			}
		}
	})

	b.Run("BindResponseAccount_Update", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := store.BindResponseAccount(ctx, groupID, respID, 77, time.Hour); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("GetSessionTurnState", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if st, ok := store.GetSessionTurnState(groupID, sessHash); !ok || st != "turn_state_token" {
				b.Fatalf("unexpected result: st=%q ok=%v", st, ok)
			}
		}
	})

	b.Run("GetSessionConn", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if c, ok := store.GetSessionConn(groupID, sessHash); !ok || c != "conn_xyz" {
				b.Fatalf("unexpected result: c=%q ok=%v", c, ok)
			}
		}
	})
}
