//go:build unit

package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type videoStageCmdRecorder struct {
	mu   sync.Mutex
	cmds []string
}

func (h *videoStageCmdRecorder) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h *videoStageCmdRecorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.mu.Lock()
		h.cmds = append(h.cmds, strings.ToUpper(cmd.Name()))
		h.mu.Unlock()
		return next(ctx, cmd)
	}
}

func (h *videoStageCmdRecorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		h.mu.Lock()
		for _, c := range cmds {
			h.cmds = append(h.cmds, strings.ToUpper(c.Name()))
		}
		h.mu.Unlock()
		return next(ctx, cmds)
	}
}

func (h *videoStageCmdRecorder) snapshot() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, len(h.cmds))
	copy(out, h.cmds)
	return out
}

func TestProvideOpenAIVideoStageStoreFailsClosedWithoutDedicatedAddr(t *testing.T) {
	// Even when main Redis and VideoBridgeEnabled are configured, empty
	// VideoStageRedisAddr MUST fail closed (return nil) and never reuse main Redis.
	cfg := &config.Config{}
	cfg.Redis.Host = "127.0.0.1"
	cfg.Redis.Port = 6379
	cfg.Gateway.VideoBridgeEnabled = true
	cfg.Gateway.VideoStageRedisAddr = ""

	require.Nil(t, ProvideOpenAIVideoStageStore(nil))
	require.Nil(t, ProvideOpenAIVideoStageStore(cfg))
	require.Nil(t, NewOpenAIVideoStageStoreWithClient(nil, OpenAIVideoStageStoreConfig{}))

	// With a dedicated staging Redis address, ProvideOpenAIVideoStageStore connects to it.
	mr := miniredis.RunT(t)
	cfg.Gateway.VideoStageRedisAddr = mr.Addr()
	store := ProvideOpenAIVideoStageStore(cfg)
	require.NotNil(t, store)
	closer, ok := store.(io.Closer)
	require.True(t, ok)
	t.Cleanup(func() { _ = closer.Close() })

	ctx := context.Background()
	tenant := service.OpenAIFileTenant{UserID: 7}
	payload := []byte("chunk-data-check")
	chunks, sum, err := store.Put(ctx, tenant, "file-stg-0123456789abcdef0123456789abcdef", bytes.NewReader(payload), int64(len(payload)), 15*time.Minute)
	require.NoError(t, err)
	require.Equal(t, 1, chunks)
	wantSum := sha256.Sum256(payload)
	require.Equal(t, hex.EncodeToString(wantSum[:]), sum)
}

func TestOpenAIVideoStageStoreChunkedPutOpenToWriterAndUnlinkDelete(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	rec := &videoStageCmdRecorder{}
	client.AddHook(rec)

	// Use 256 KiB chunk size in test to exercise multi-chunk streaming quickly.
	const chunkSize = 256 * 1024
	store := newOpenAIVideoStageStore(client, false, OpenAIVideoStageStoreConfig{
		ChunkSize:          chunkSize,
		MaxFileBytes:       2 * 1024 * 1024,
		GlobalBudgetBytes:  4 * 1024 * 1024,
		TenantBudgetBytes:  2 * 1024 * 1024,
		TenantMaxFiles:     4,
		TTLSeconds:         900,
		RateLimitPerWindow: 10,
	})

	ctx := context.Background()
	tenant := service.OpenAIFileTenant{SubsiteID: 2, TeamID: 5, UserID: 99}
	fileID := "file-stg-aaaabbbbccccddddeeeeffff00001111"

	// 2.5 chunks = 640 KiB -> 3 chunks (256K, 256K, 128K).
	payload := make([]byte, 2*chunkSize+128*1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	wantHash := sha256.Sum256(payload)

	chunks, gotHash, err := store.Put(ctx, tenant, fileID, bytes.NewReader(payload), int64(len(payload)), 15*time.Minute)
	require.NoError(t, err)
	require.Equal(t, 3, chunks)
	require.Equal(t, hex.EncodeToString(wantHash[:]), gotHash)

	// Every chunk must have an explicit TTL (<= 15m).
	for i := 0; i < chunks; i++ {
		key := buildVideoStageChunkKey(fileID, i)
		require.True(t, mr.Exists(key), "chunk %d must exist", i)
		ttl := mr.TTL(key)
		require.Greater(t, ttl, 14*time.Minute)
		require.LessOrEqual(t, ttl, 15*time.Minute)
	}

	// OpenToWriter streams exact bytes back.
	var out bytes.Buffer
	require.NoError(t, store.OpenToWriter(ctx, fileID, chunks, &out))
	require.Equal(t, payload, out.Bytes())

	// Delete uses UNLINK (never KEYS/SCAN/DEL) and frees chunks.
	require.NoError(t, store.Delete(ctx, tenant, fileID, chunks))
	for i := 0; i < chunks; i++ {
		require.False(t, mr.Exists(buildVideoStageChunkKey(fileID, i)))
	}
	err = store.OpenToWriter(ctx, fileID, chunks, io.Discard)
	require.ErrorIs(t, err, service.ErrOpenAIFileNotFound)

	cmds := rec.snapshot()
	require.Contains(t, cmds, "UNLINK")
	require.NotContains(t, cmds, "KEYS")
	require.NotContains(t, cmds, "SCAN")
	require.NotContains(t, cmds, "DEL")
}

func TestOpenAIVideoStageStoreSelfHealingQuotasAndRateLimit(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	now := time.Unix(1700000000, 0)
	store := newOpenAIVideoStageStore(client, false, OpenAIVideoStageStoreConfig{
		ChunkSize:          64 * 1024,
		MaxFileBytes:       100 * 1024,
		TenantBudgetBytes:  150 * 1024,
		TenantMaxFiles:     2,
		GlobalBudgetBytes:  220 * 1024,
		TTLSeconds:         900,
		RateLimitPerWindow: 3,
	})
	store.now = func() time.Time { return now }

	ctx := context.Background()
	t1 := service.OpenAIFileTenant{UserID: 1}
	t2 := service.OpenAIFileTenant{UserID: 2}
	blob80K := bytes.Repeat([]byte("A"), 80*1024)
	blob60K := bytes.Repeat([]byte("B"), 60*1024)

	// 1. Tenant 1 puts 80 KiB -> OK.
	c1, _, err := store.Put(ctx, t1, "file-stg-10000000000000000000000000000001", bytes.NewReader(blob80K), int64(len(blob80K)), 15*time.Minute)
	require.NoError(t, err)
	require.Equal(t, 2, c1)

	// 2. Tenant 1 tries another 80 KiB (80+80=160 > 150 KiB tenant budget) -> 429 tenant quota!
	_, _, err = store.Put(ctx, t1, "file-stg-10000000000000000000000000000002", bytes.NewReader(blob80K), int64(len(blob80K)), 15*time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIVideoStorageQuotaExceeded)

	// 3. Tenant 1 puts 60 KiB (80+60=140 <= 150 KiB, 2 files <= 2) -> OK.
	c2, _, err := store.Put(ctx, t1, "file-stg-10000000000000000000000000000003", bytes.NewReader(blob60K), int64(len(blob60K)), 15*time.Minute)
	require.NoError(t, err)
	require.Equal(t, 1, c2)

	// 4. Tenant 1 puts a 3rd tiny file (3 > 2 max files) -> 429 tenant quota!
	tiny := []byte("tiny")
	_, _, err = store.Put(ctx, t1, "file-stg-10000000000000000000000000000004", bytes.NewReader(tiny), int64(len(tiny)), 15*time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIVideoStorageQuotaExceeded)

	// 5. Tenant 2 tries 90 KiB: tenant2 has 0/150 KiB, BUT global is 140+90=230 > 220 KiB -> 503 global full!
	blob90K := bytes.Repeat([]byte("C"), 90*1024)
	_, _, err = store.Put(ctx, t2, "file-stg-20000000000000000000000000000001", bytes.NewReader(blob90K), int64(len(blob90K)), 15*time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIVideoStorageFull)

	// 6. Self-healing: even if Delete was NEVER called (e.g. TTL expiry or rolling upgrade drop),
	// advancing clock past 15m causes ZREMRANGEBYSCORE to prune expired entries and heal quota!
	now = now.Add(16 * time.Minute)
	mr.FastForward(16 * time.Minute)

	_, _, err = store.Put(ctx, t2, "file-stg-20000000000000000000000000000002", bytes.NewReader(blob90K), int64(len(blob90K)), 15*time.Minute)
	require.NoError(t, err, "expired entries must be auto-pruned so global quota self-heals")
	_, _, err = store.Put(ctx, t1, "file-stg-10000000000000000000000000000005", bytes.NewReader(blob80K), int64(len(blob80K)), 15*time.Minute)
	require.NoError(t, err, "expired entries must be auto-pruned so tenant quota self-heals")

	// 7. Rate limit: 3 uploads allowed per 15m window; 4th rejected with ErrOpenAIVideoStageRateLimited;
	// advancing past window self-heals!
	for i := 0; i < 3; i++ {
		require.NoError(t, store.CheckRateLimit(ctx, t1))
	}
	require.ErrorIs(t, store.CheckRateLimit(ctx, t1), service.ErrOpenAIVideoStageRateLimited)
	// Different tenant unaffected.
	require.NoError(t, store.CheckRateLimit(ctx, t2))
	// Advance past window -> tenant 1 allowed again.
	now = now.Add(16 * time.Minute)
	require.NoError(t, store.CheckRateLimit(ctx, t1))
}

type failingAfterNReader struct {
	data []byte
	pos  int
	err  error
}

func (r *failingAfterNReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, r.err
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

func TestOpenAIVideoStageStoreRollbackOnMidStreamError(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	store := newOpenAIVideoStageStore(client, false, OpenAIVideoStageStoreConfig{
		ChunkSize:         32 * 1024,
		MaxFileBytes:      128 * 1024,
		TenantBudgetBytes: 128 * 1024,
		TenantMaxFiles:    1,
		GlobalBudgetBytes: 128 * 1024,
		TTLSeconds:        900,
	})

	ctx := context.Background()
	tenant := service.OpenAIFileTenant{UserID: 42}
	fileID := "file-stg-deadbeefdeadbeefdeadbeefdeadbeef"

	// Reader yields 40 KiB (>1 chunk) then fails mid-stream while declared size is 64 KiB.
	badReader := &failingAfterNReader{
		data: bytes.Repeat([]byte("X"), 40*1024),
		err:  errors.New("simulated network reset"),
	}
	_, _, err := store.Put(ctx, tenant, fileID, badReader, 64*1024, 15*time.Minute)
	require.Error(t, err)

	// Chunk 0 must be rolled back (unlinked) and tenant quota must be freed (TenantMaxFiles=1)!
	require.False(t, mr.Exists(buildVideoStageChunkKey(fileID, 0)))

	good := bytes.Repeat([]byte("Y"), 64*1024)
	chunks, _, err := store.Put(ctx, tenant, "file-stg-00001111222233334444555566667777", bytes.NewReader(good), int64(len(good)), 15*time.Minute)
	require.NoError(t, err, "quota must be freed after mid-stream Put rollback")
	require.Equal(t, 2, chunks)
}

type failNthSetAfterCommitHook struct {
	mu       sync.Mutex
	setCount int
	failOn   int
	unlinked []string
}

func (h *failNthSetAfterCommitHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h *failNthSetAfterCommitHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		name := strings.ToUpper(cmd.Name())
		if name == "UNLINK" {
			h.mu.Lock()
			for _, arg := range cmd.Args()[1:] {
				if k, ok := arg.(string); ok {
					h.unlinked = append(h.unlinked, k)
				}
			}
			h.mu.Unlock()
		}
		err := next(ctx, cmd)
		if name == "SET" {
			h.mu.Lock()
			h.setCount++
			shouldFail := h.setCount == h.failOn
			h.mu.Unlock()
			if shouldFail {
				// Simulate timeout AFTER server already committed the SET.
				return errors.New("simulated post-commit write timeout")
			}
		}
		return err
	}
}

func (h *failNthSetAfterCommitHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		return next(ctx, cmds)
	}
}

func TestOpenAIVideoStageStoreRollbackUnlinksCurrentChunkOnSetError(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	hook := &failNthSetAfterCommitHook{failOn: 2}
	client.AddHook(hook)

	store := newOpenAIVideoStageStore(client, false, OpenAIVideoStageStoreConfig{
		ChunkSize:         16 * 1024,
		MaxFileBytes:      64 * 1024,
		TenantBudgetBytes: 64 * 1024,
		TenantMaxFiles:    1,
		GlobalBudgetBytes: 64 * 1024,
		TTLSeconds:        900,
	})

	ctx := context.Background()
	tenant := service.OpenAIFileTenant{UserID: 77}
	fileID := "file-stg-12121212121212121212121212121212"
	payload := bytes.Repeat([]byte("Z"), 32*1024)

	_, _, err := store.Put(ctx, tenant, fileID, bytes.NewReader(payload), int64(len(payload)), 15*time.Minute)
	require.ErrorIs(t, err, service.ErrOpenAIVideoStageUnavailable)

	// Both chunk 0 AND chunk 1 (committed before timeout) must be unlinked!
	require.False(t, mr.Exists(buildVideoStageChunkKey(fileID, 0)))
	require.False(t, mr.Exists(buildVideoStageChunkKey(fileID, 1)))
	require.Contains(t, hook.unlinked, buildVideoStageChunkKey(fileID, 1))
}
