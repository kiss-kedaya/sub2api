//go:build unit

package repository

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type lastUsedEvalShaHook struct {
	mu   sync.Mutex
	cmds []string
}

func (h *lastUsedEvalShaHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h *lastUsedEvalShaHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.mu.Lock()
		h.cmds = append(h.cmds, strings.ToUpper(cmd.Name()))
		h.mu.Unlock()
		return next(ctx, cmd)
	}
}

func (h *lastUsedEvalShaHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		h.mu.Lock()
		for _, cmd := range cmds {
			h.cmds = append(h.cmds, strings.ToUpper(cmd.Name()))
		}
		h.mu.Unlock()
		return next(ctx, cmds)
	}
}

func (h *lastUsedEvalShaHook) drain() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := append([]string(nil), h.cmds...)
	h.cmds = h.cmds[:0]
	return out
}

func TestSchedulerCacheUpdateLastUsed_EvalShaAndNoScriptRecovery(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	rec := &lastUsedEvalShaHook{}
	rdb.AddHook(rec)

	cache := NewSchedulerCache(rdb)
	ctx := context.Background()

	// Seed scheduler account existence keys (script only updates existing accounts).
	require.NoError(t, rdb.Set(ctx, schedulerAccountKey("10"), "1", 0).Err())
	require.NoError(t, rdb.Set(ctx, schedulerAccountKey("20"), "1", 0).Err())
	rec.drain()

	// 1. Cold call: issues EVALSHA -> NOSCRIPT -> SCRIPT LOAD -> EVALSHA (never raw EVAL).
	t1 := time.UnixMilli(1700000001000)
	require.NoError(t, cache.UpdateLastUsed(ctx, map[int64]time.Time{10: t1, 20: t1}))
	coldCmds := rec.drain()
	require.NotContains(t, coldCmds, "EVAL", "UpdateLastUsed must use EVALSHA instead of raw EVAL")
	require.Contains(t, coldCmds, "EVALSHA")
	require.Contains(t, coldCmds, "SCRIPT")

	val10, err := rdb.Get(ctx, schedulerLastUsedKey("10")).Result()
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(t1.UnixMilli(), 10), val10)

	// 2. Warm call: single EVALSHA without SCRIPT LOAD or EVAL, preserves monotonic max.
	rec.drain()
	t2 := time.UnixMilli(1700000005000)
	tOlder := time.UnixMilli(1700000000500)
	require.NoError(t, cache.UpdateLastUsed(ctx, map[int64]time.Time{10: t2, 20: tOlder}))
	warmCmds := rec.drain()
	require.Equal(t, []string{"EVALSHA"}, warmCmds)

	val10, err = rdb.Get(ctx, schedulerLastUsedKey("10")).Result()
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(t2.UnixMilli(), 10), val10)

	val20, err := rdb.Get(ctx, schedulerLastUsedKey("20")).Result()
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(t1.UnixMilli(), 10), val20, "older timestamp must not overwrite newer value")

	// 3. After SCRIPT FLUSH: transparently reloads via SCRIPT LOAD + EVALSHA.
	require.NoError(t, rdb.ScriptFlush(ctx).Err())
	rec.drain()
	t3 := time.UnixMilli(1700000009000)
	require.NoError(t, cache.UpdateLastUsed(ctx, map[int64]time.Time{20: t3}))
	flushCmds := rec.drain()
	require.NotContains(t, flushCmds, "EVAL")
	require.Contains(t, flushCmds, "SCRIPT")
	require.Contains(t, flushCmds, "EVALSHA")

	val20, err = rdb.Get(ctx, schedulerLastUsedKey("20")).Result()
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(t3.UnixMilli(), 10), val20)
}
