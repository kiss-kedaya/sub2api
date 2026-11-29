package repository

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type cyberRedisCommandHook struct {
	mu            sync.Mutex
	mgetKeyCounts []int
	setBatchSizes []int
	evalCalls     int
}

func (h *cyberRedisCommandHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *cyberRedisCommandHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		switch cmd.Name() {
		case "mget":
			h.mu.Lock()
			h.mgetKeyCounts = append(h.mgetKeyCounts, len(cmd.Args())-1)
			h.mu.Unlock()
		case "eval", "evalsha":
			h.mu.Lock()
			h.evalCalls++
			h.mu.Unlock()
		}
		return next(ctx, cmd)
	}
}

func (h *cyberRedisCommandHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		setCount := 0
		for _, cmd := range cmds {
			if cmd.Name() == "set" {
				setCount++
			}
		}
		if setCount > 0 {
			h.mu.Lock()
			h.setBatchSizes = append(h.setBatchSizes, setCount)
			h.mu.Unlock()
		}
		return next(ctx, cmds)
	}
}

func TestGatewayCacheCyberBlockWritesScopeAndExactKeysTogether(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	store, ok := NewGatewayCache(client).(service.CyberSessionBlockStore)
	require.True(t, ok)

	ctx := context.Background()
	require.NoError(t, store.SetCyberSessionBlocked(ctx, "scope-1", []string{"block-1", "block-2"}, time.Minute))
	active, err := store.IsCyberSessionScopeActive(ctx, "scope-1")
	require.NoError(t, err)
	require.True(t, active)
	matched, err := store.FindCyberSessionBlocked(ctx, []string{"missing", "block-1", "block-2"})
	require.NoError(t, err)
	require.Equal(t, "block-1", matched)
	require.Greater(t, server.TTL(cyberSessionScopePrefix+"scope-1"), time.Duration(0))
	require.Equal(t, server.TTL(cyberSessionBlockPrefix+"block-1"), server.TTL(cyberSessionBlockPrefix+"block-2"))
}

func TestGatewayCacheCyberBlockCommandsAreBoundedAndLookupShortCircuits(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	hook := &cyberRedisCommandHook{}
	client.AddHook(hook)
	store, ok := NewGatewayCache(client).(service.CyberSessionBlockStore)
	require.True(t, ok)

	keys := make([]string, cyberSessionRedisCommandMaxKeys*2+44)
	for i := range keys {
		keys[i] = "block-" + strconv.Itoa(i)
	}
	ctx := context.Background()
	require.NoError(t, store.SetCyberSessionBlocked(ctx, "large-scope", keys, time.Minute))
	require.Equal(t, []int{cyberSessionRedisCommandMaxKeys, cyberSessionRedisCommandMaxKeys, 44}, hook.setBatchSizes)

	lookup := make([]string, len(keys))
	for i := range lookup {
		lookup[i] = "missing-" + strconv.Itoa(i)
	}
	lookup[cyberSessionRedisCommandMaxKeys+3] = keys[cyberSessionRedisCommandMaxKeys+3]
	matched, err := store.FindCyberSessionBlocked(ctx, lookup)
	require.NoError(t, err)
	require.Equal(t, keys[cyberSessionRedisCommandMaxKeys+3], matched)
	require.Equal(t, []int{cyberSessionRedisCommandMaxKeys, cyberSessionRedisCommandMaxKeys}, hook.mgetKeyCounts)
}

func TestGatewayCacheCyberFirstTurnScopeCacheAndLocalInvalidation(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	hook := &cyberRedisCommandHook{}
	client.AddHook(hook)

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	rawCache := NewGatewayCache(client).(*gatewayCache)
	rawCache.nowFunc = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	ctx := context.Background()
	scope := "grok-moderation-user:3076"

	// Initial miss hits Redis once and caches negative result for 5s.
	state, err := rawCache.GetCyberSessionScopeState(ctx, scope)
	require.NoError(t, err)
	require.False(t, state.Active)
	require.False(t, state.HasCompleteFirstTurnSet)
	firstEvals := hook.evalCalls
	require.GreaterOrEqual(t, firstEvals, 1)

	// Repeated checks within 5s must be served purely from in-process cache.
	for i := 0; i < 10; i++ {
		state, err = rawCache.GetCyberSessionScopeState(ctx, scope)
		require.NoError(t, err)
		require.False(t, state.Active)
		active, activeErr := rawCache.IsCyberSessionScopeActive(ctx, scope)
		require.NoError(t, activeErr)
		require.False(t, active)
	}
	require.Equal(t, firstEvals, hook.evalCalls, "negative cache must absorb repeated reads within TTL")

	// After TTL elapses, read refreshes from Redis.
	advance(cyberSessionScopeCacheTTL + time.Millisecond)
	state, err = rawCache.GetCyberSessionScopeState(ctx, scope)
	require.NoError(t, err)
	require.False(t, state.Active)
	require.Greater(t, hook.evalCalls, firstEvals)

	// Local write with first-turn fingerprint must invalidate negative cache immediately.
	require.NoError(t, rawCache.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"block-a"}, "fp-1", 24*time.Hour))
	state, err = rawCache.GetCyberSessionScopeState(ctx, scope)
	require.NoError(t, err)
	require.True(t, state.Active)
	require.True(t, state.HasCompleteFirstTurnSet)
	require.Contains(t, state.FirstTurns, "fp-1")
	require.Greater(t, server.TTL(cyberSessionScopePrefix+scope), time.Duration(0))
	require.Greater(t, server.TTL(cyberSessionFirstTurnsPrefix+scope), time.Duration(0))

	// Positive cache absorbs subsequent reads within 5s.
	evalsAfterPos := hook.evalCalls
	for i := 0; i < 5; i++ {
		state, err = rawCache.GetCyberSessionScopeState(ctx, scope)
		require.NoError(t, err)
		require.True(t, state.Active)
		require.True(t, state.HasCompleteFirstTurnSet)
		require.Contains(t, state.FirstTurns, "fp-1")
	}
	require.Equal(t, evalsAfterPos, hook.evalCalls, "positive cache must absorb repeated reads within TTL")

	// Second local write invalidates positive cache immediately and merges fp-2.
	require.NoError(t, rawCache.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"block-b"}, "fp-2", 24*time.Hour))
	state, err = rawCache.GetCyberSessionScopeState(ctx, scope)
	require.NoError(t, err)
	require.True(t, state.Active)
	require.True(t, state.HasCompleteFirstTurnSet)
	require.Contains(t, state.FirstTurns, "fp-1")
	require.Contains(t, state.FirstTurns, "fp-2")
}

func TestGatewayCacheCyberFirstTurnRollingUpgradeCompatibility(t *testing.T) {
	ctx := context.Background()

	t.Run("legacy v2.4.11 write stays legacy even after new write", func(t *testing.T) {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		store := NewGatewayCache(client).(service.CyberSessionFirstTurnBlockStore)
		scope := "grok-moderation-user:7055"

		// Old v2.4.11 node writes scope="1" without a first-turn set.
		require.NoError(t, server.Set(cyberSessionBlockPrefix+"legacy-block", "1"))
		require.NoError(t, server.Set(cyberSessionScopePrefix+scope, "1"))

		state, err := store.GetCyberSessionScopeState(ctx, scope)
		require.NoError(t, err)
		require.True(t, state.Active)
		require.False(t, state.HasCompleteFirstTurnSet, "legacy scope must force full fallback")

		// New node records a second refusal for the same user while legacy scope is active:
		// must NOT upgrade scope to "2" and hide the legacy refusal.
		require.NoError(t, store.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"new-block"}, "fp-new", 24*time.Hour))
		val, getErr := server.Get(cyberSessionScopePrefix + scope)
		require.NoError(t, getErr)
		require.Equal(t, "1", val)

		state, err = store.GetCyberSessionScopeState(ctx, scope)
		require.NoError(t, err)
		require.True(t, state.Active)
		require.False(t, state.HasCompleteFirstTurnSet, "must remain in full fallback until legacy TTL expires")
	})

	t.Run("new write followed by old v2.4.11 write downgrades safely", func(t *testing.T) {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		store := NewGatewayCache(client).(service.CyberSessionFirstTurnBlockStore)
		scope := "grok-moderation-user:7056"

		require.NoError(t, store.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"b1"}, "fp-1", 24*time.Hour))
		state, err := store.GetCyberSessionScopeState(ctx, scope)
		require.NoError(t, err)
		require.True(t, state.Active)
		require.True(t, state.HasCompleteFirstTurnSet)

		// Old v2.4.11 write uses SetCyberSessionBlocked (sets scope="1").
		require.NoError(t, store.SetCyberSessionBlocked(ctx, scope, []string{"b2"}, 24*time.Hour))
		state, err = store.GetCyberSessionScopeState(ctx, scope)
		require.NoError(t, err)
		require.True(t, state.Active)
		require.False(t, state.HasCompleteFirstTurnSet)
	})

	t.Run("evicted first-turn set with scope=2 falls back safely and downgrades on next write", func(t *testing.T) {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		now := time.Now()
		rawCache := NewGatewayCache(client).(*gatewayCache)
		rawCache.nowFunc = func() time.Time { return now }
		scope := "grok-moderation-user:7057"

		require.NoError(t, rawCache.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"b1"}, "fp-1", 24*time.Hour))
		server.Del(cyberSessionFirstTurnsPrefix + scope)
		now = now.Add(cyberSessionScopeCacheTTL + time.Second)

		state, err := rawCache.GetCyberSessionScopeState(ctx, scope)
		require.NoError(t, err)
		require.True(t, state.Active)
		require.False(t, state.HasCompleteFirstTurnSet, "missing set key must fail safe to full lookup")

		require.NoError(t, rawCache.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"b2"}, "fp-2", 24*time.Hour))
		val, getErr := server.Get(cyberSessionScopePrefix + scope)
		require.NoError(t, getErr)
		require.Equal(t, "1", val, "write seeing scope=2 with empty set must downgrade to legacy mode")
	})

	t.Run("empty first-turn fingerprint downgrades safely", func(t *testing.T) {
		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		store := NewGatewayCache(client).(service.CyberSessionFirstTurnBlockStore)
		scope := "grok-moderation-user:7058"

		require.NoError(t, store.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"b1"}, "fp-1", 24*time.Hour))
		require.NoError(t, store.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"b2"}, "", 24*time.Hour))

		state, err := store.GetCyberSessionScopeState(ctx, scope)
		require.NoError(t, err)
		require.True(t, state.Active)
		require.False(t, state.HasCompleteFirstTurnSet)
	})
}

func TestGatewayCacheCyberFirstTurnSetBoundedAndConcurrentSafe(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	rawCache := NewGatewayCache(client).(*gatewayCache)
	ctx := context.Background()
	scope := "grok-moderation-user:cap"

	for i := 0; i < cyberSessionFirstTurnsMaxEntries; i++ {
		require.NoError(t, rawCache.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"b-" + strconv.Itoa(i)}, "fp-"+strconv.Itoa(i), time.Hour))
	}
	// Adding a duplicate at cap stays indexed.
	require.NoError(t, rawCache.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"b-dup"}, "fp-0", time.Hour))
	state, err := rawCache.GetCyberSessionScopeState(ctx, scope)
	require.NoError(t, err)
	require.True(t, state.Active)
	require.True(t, state.HasCompleteFirstTurnSet)
	require.Len(t, state.FirstTurns, cyberSessionFirstTurnsMaxEntries)

	// One more distinct fingerprint exceeds cap -> deletes set and downgrades to legacy full lookup.
	require.NoError(t, rawCache.SetCyberSessionBlockedWithFirstTurn(ctx, scope, []string{"b-over"}, "fp-overflow", time.Hour))
	state, err = rawCache.GetCyberSessionScopeState(ctx, scope)
	require.NoError(t, err)
	require.True(t, state.Active)
	require.False(t, state.HasCompleteFirstTurnSet)
	require.False(t, server.Exists(cyberSessionFirstTurnsPrefix+scope))

	// In-process cache size remains bounded under high cardinality.
	now := time.Now()
	for i := 0; i < cyberSessionScopeCacheMaxEntries+500; i++ {
		rawCache.storeCyberSessionScopeCache("scope-card-"+strconv.Itoa(i), service.CyberSessionScopeState{Active: false}, now)
	}
	rawCache.scopeCacheMu.RLock()
	cacheLen := len(rawCache.scopeCache)
	rawCache.scopeCacheMu.RUnlock()
	require.LessOrEqual(t, cacheLen, cyberSessionScopeCacheMaxEntries)

	// Concurrent reads and writes must stay race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sc := "concurrent-scope-" + strconv.Itoa(id%3)
			for i := 0; i < 40; i++ {
				if i%7 == 0 {
					_ = rawCache.SetCyberSessionBlockedWithFirstTurn(ctx, sc, []string{"k-" + strconv.Itoa(i)}, "fp-"+strconv.Itoa(i%4), time.Minute)
				} else {
					st, stErr := rawCache.GetCyberSessionScopeState(ctx, sc)
					if stErr == nil && st.HasCompleteFirstTurnSet {
						_ = st.FirstTurns["fp-0"]
					}
					_, _ = rawCache.IsCyberSessionScopeActive(ctx, sc)
				}
			}
		}(g)
	}
	wg.Wait()
}
