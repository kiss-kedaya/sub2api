//go:build unit

package repository

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

var errSchedulerCacheInjectedMGet = errors.New("injected scheduler cache mget failure")

type schedulerCacheWriteCmdRecorder struct {
	mu       sync.Mutex
	commands []string
	batches  [][]string
}

func (r *schedulerCacheWriteCmdRecorder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (r *schedulerCacheWriteCmdRecorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		r.record(formatSchedulerCacheCmd(cmd))
		return next(ctx, cmd)
	}
}

func (r *schedulerCacheWriteCmdRecorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		batch := make([]string, 0, len(cmds))
		for _, cmd := range cmds {
			entry := formatSchedulerCacheCmd(cmd)
			batch = append(batch, entry)
		}
		r.mu.Lock()
		r.commands = append(r.commands, batch...)
		r.batches = append(r.batches, batch)
		r.mu.Unlock()
		return next(ctx, cmds)
	}
}

func formatSchedulerCacheCmd(cmd redis.Cmder) string {
	args := cmd.Args()
	if len(args) >= 2 {
		return strings.ToLower(cmd.Name()) + " " + fmt.Sprint(args[1])
	}
	return strings.ToLower(cmd.Name())
}

func (r *schedulerCacheWriteCmdRecorder) record(entry string) {
	r.mu.Lock()
	r.commands = append(r.commands, entry)
	r.mu.Unlock()
}

func (r *schedulerCacheWriteCmdRecorder) reset() {
	r.mu.Lock()
	r.commands = nil
	r.batches = nil
	r.mu.Unlock()
}

func (r *schedulerCacheWriteCmdRecorder) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.commands...)
}

func (r *schedulerCacheWriteCmdRecorder) pipelineBatches() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]string, len(r.batches))
	for i, batch := range r.batches {
		out[i] = append([]string(nil), batch...)
	}
	return out
}

func (r *schedulerCacheWriteCmdRecorder) countPrefix(prefix string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, cmd := range r.commands {
		if strings.HasPrefix(cmd, prefix) {
			n++
		}
	}
	return n
}

// schedulerCacheMGetFailHook 让写前读取失败，用于覆盖 MGET 失败后的降级写入路径。
type schedulerCacheMGetFailHook struct {
	mu       sync.Mutex
	failures int
}

func (h *schedulerCacheMGetFailHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *schedulerCacheMGetFailHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "mget") {
			h.recordFailure()
			return errSchedulerCacheInjectedMGet
		}
		return next(ctx, cmd)
	}
}

func (h *schedulerCacheMGetFailHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		for _, cmd := range cmds {
			if strings.EqualFold(cmd.Name(), "mget") {
				h.recordFailure()
				return errSchedulerCacheInjectedMGet
			}
		}
		return next(ctx, cmds)
	}
}

func (h *schedulerCacheMGetFailHook) recordFailure() {
	h.mu.Lock()
	h.failures++
	h.mu.Unlock()
}

func (h *schedulerCacheMGetFailHook) failureCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failures
}

type blockingSchedulerSnapshotEvalHook struct {
	release chan struct{}
}

func (h *blockingSchedulerSnapshotEvalHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *blockingSchedulerSnapshotEvalHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "evalsha") || strings.EqualFold(cmd.Name(), "eval") {
			<-h.release
		}
		return next(ctx, cmd)
	}
}

func (h *blockingSchedulerSnapshotEvalHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func newSchedulerCacheWriteUnit(t *testing.T, mgetChunkSize, writeChunkSize int) (*schedulerCache, *schedulerCacheWriteCmdRecorder) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	recorder := &schedulerCacheWriteCmdRecorder{}
	rdb.AddHook(recorder)
	cache, ok := newSchedulerCacheWithChunkSizes(rdb, mgetChunkSize, writeChunkSize).(*schedulerCache)
	require.True(t, ok)
	return cache, recorder
}

func writeTestAccount(id int64, name string) service.Account {
	return service.Account{
		ID:          id,
		Name:        name,
		Platform:    service.PlatformAnthropic,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 2,
		Credentials: map[string]any{"api_key": "test-key-write-unit"},
	}
}

func TestSchedulerCacheWriteAccountIDsSkipsUnchangedPayloads(t *testing.T) {
	ctx := context.Background()
	cache, recorder := newSchedulerCacheWriteUnit(t, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize)
	accounts := []service.Account{
		writeTestAccount(901, "steady"),
		writeTestAccount(902, "steady-2"),
	}

	ids, err := cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)
	require.Equal(t, []int64{901, 902}, ids)

	recorder.reset()
	ids, err = cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)
	require.Equal(t, []int64{901, 902}, ids, "unchanged accounts are still reported to the caller")
	require.Equal(t, []string{"mget " + schedulerAccountKey("901")}, recorder.recorded(),
		"unchanged payloads must not be rewritten")
}

func TestSchedulerCacheWriteAccountIDsRewritesChangedPayloads(t *testing.T) {
	ctx := context.Background()
	cache, recorder := newSchedulerCacheWriteUnit(t, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize)
	accounts := []service.Account{
		writeTestAccount(911, "steady"),
		writeTestAccount(912, "before"),
	}
	_, err := cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)

	changed := []service.Account{accounts[0], accounts[1]}
	changed[1].Name = "after"
	changed[1].Status = service.StatusDisabled
	changed[1].GroupIDs = []int64{77}
	recorder.reset()
	ids, err := cache.writeAccountIDs(ctx, changed)
	require.NoError(t, err)
	require.Equal(t, []int64{911, 912}, ids)
	require.Equal(t, []string{
		"mget " + schedulerAccountKey("911"),
		"set " + schedulerAccountKey("912"),
		"set " + schedulerAccountMetaKey("912"),
	}, recorder.recorded(), "only the changed account is rewritten")

	cached, err := cache.GetAccount(ctx, 912)
	require.NoError(t, err)
	require.NotNil(t, cached)
	require.Equal(t, "after", cached.Name)
	require.Equal(t, service.StatusDisabled, cached.Status)
	require.Equal(t, []int64{77}, cached.GroupIDs)

	unchanged, err := cache.GetAccount(ctx, 911)
	require.NoError(t, err)
	require.NotNil(t, unchanged)
	require.Equal(t, "steady", unchanged.Name)
}

func TestSchedulerCacheWriteAccountIDsSkipsUnchangedChunks(t *testing.T) {
	ctx := context.Background()
	cache, recorder := newSchedulerCacheWriteUnit(t, defaultSchedulerSnapshotMGetChunkSize, 1)
	accounts := []service.Account{
		writeTestAccount(921, "a"),
		writeTestAccount(922, "b"),
	}
	_, err := cache.writeAccountIDs(ctx, accounts)
	require.NoError(t, err)

	changed := []service.Account{accounts[0], accounts[1]}
	changed[1].Name = "b2"
	recorder.reset()
	_, err = cache.writeAccountIDs(ctx, changed)
	require.NoError(t, err)
	require.Equal(t, []string{
		"mget " + schedulerAccountKey("921"),
		"mget " + schedulerAccountKey("922"),
		"set " + schedulerAccountKey("922"),
		"set " + schedulerAccountMetaKey("922"),
	}, recorder.recorded(), "unchanged chunks are read but not rewritten")
}

func TestSchedulerCacheWriteAccountIDsFallsBackWhenPayloadReadFails(t *testing.T) {
	ctx := context.Background()
	cache, recorder := newSchedulerCacheWriteUnit(t, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize)
	account := writeTestAccount(941, "initial")
	_, err := cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err)

	hook := &schedulerCacheMGetFailHook{}
	cache.rdb.AddHook(hook)

	recorder.reset()
	_, err = cache.writeAccountIDs(ctx, []service.Account{account})
	require.NoError(t, err, "a payload read failure must not fail the write")
	require.Positive(t, hook.failureCount())
	require.Equal(t, []string{
		"mget " + schedulerAccountKey("941"),
		"set " + schedulerAccountKey("941"),
		"set " + schedulerAccountMetaKey("941"),
	}, recorder.recorded(), "the fallback reads first, then rewrites the account unconditionally")
}

func TestSchedulerCacheChunkedMGetUsesOnePipeline(t *testing.T) {
	ctx := context.Background()
	cache, recorder := newSchedulerCacheWriteUnit(t, 2, defaultSchedulerSnapshotWriteChunkSize)
	bucket := service.SchedulerBucket{GroupID: 133, Platform: service.PlatformAnthropic, Mode: service.SchedulerModeSingle}
	accounts := make([]service.Account, 0, 5)
	metaKeys := make([]string, 0, 5)
	lastUsedKeys := make([]string, 0, 5)
	for id := int64(161); id <= 165; id++ {
		accounts = append(accounts, writeTestAccount(id, strconv.FormatInt(id, 10)))
		idText := strconv.FormatInt(id, 10)
		metaKeys = append(metaKeys, schedulerAccountMetaKey(idText))
		lastUsedKeys = append(lastUsedKeys, schedulerLastUsedKey(idText))
	}
	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, accounts))

	recorder.reset()
	vals, err := cache.mgetChunked(ctx, metaKeys)
	require.NoError(t, err)
	require.Len(t, vals, 5)
	batches := recorder.pipelineBatches()
	require.Len(t, batches, 1, "chunked mget travels in one pipeline")
	require.Len(t, batches[0], 3)

	recorder.reset()
	got, hit, err := cache.decodeSnapshotFromIDs(ctx, []string{"161", "162", "163", "164", "165"})
	require.NoError(t, err)
	require.True(t, hit)
	require.Len(t, got, 5)
	batches = recorder.pipelineBatches()
	require.Len(t, batches, 1, "metadata and last_used pair travel together in one pipeline")
	require.Len(t, batches[0], 6)
	require.Equal(t, 3, recorder.countPrefix("mget "+schedulerAccountMetaPrefix))
}

func TestSchedulerCacheConcurrentSnapshotLoadsAreCoalesced(t *testing.T) {
	ctx := context.Background()
	cache, recorder := newSchedulerCacheWriteUnit(t, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize)
	bucket := service.SchedulerBucket{GroupID: 129, Platform: service.PlatformAnthropic, Mode: service.SchedulerModeSingle}
	token, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.NoError(t, err)
	require.NoError(t, cache.SetSnapshot(ctx, bucket, token, []service.Account{
		writeTestAccount(154, "a"),
		writeTestAccount(155, "b"),
	}))
	require.NoError(t, getSnapshotInlineScript.Load(ctx, cache.rdb).Err())

	hook := &blockingSchedulerSnapshotEvalHook{release: make(chan struct{})}
	cache.rdb.AddHook(hook)
	recorder.reset()

	const readers = 16
	results := make(chan []*service.Account, readers)
	errs := make(chan error, readers)
	for i := 0; i < readers; i++ {
		go func() {
			accounts, hit, err := cache.GetSnapshot(ctx, bucket)
			if err == nil && (!hit || len(accounts) != 2) {
				err = fmt.Errorf("hit=%v accounts=%d", hit, len(accounts))
			}
			results <- accounts
			errs <- err
		}()
	}
	require.Eventually(t, func() bool {
		return recorder.countPrefix("evalsha ") == 1
	}, time.Second, time.Millisecond)
	// 让其余并发 goroutine 进入 singleflight.DoChan 等待，再放行单次 Lua 读取。
	time.Sleep(20 * time.Millisecond)
	close(hook.release)
	var first []*service.Account
	for i := 0; i < readers; i++ {
		require.NoError(t, <-errs)
		got := <-results
		if first == nil {
			first = got
		} else {
			require.NotSame(t, first[0], got[0], "coalesced readers must receive isolated Account copies")
		}
	}
	require.Equal(t, 1, recorder.countPrefix("evalsha "))
	require.Zero(t, recorder.countPrefix("mget "))
	require.Zero(t, recorder.countPrefix("zrange "))
}
