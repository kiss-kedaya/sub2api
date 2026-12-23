package repository

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	videoStageChunkKeyPrefix     = "openai:vstage:chunk:"
	videoStageGlobalQuotaKey     = "openai:vstage:quota:global"
	videoStageTenantQuotaPrefix  = "openai:vstage:quota:tenant:"
	videoStageRateLimitKeyPrefix = "openai:vstage:rl:"

	defaultVideoStageMaxFileBytes      int64 = 32 << 20
	defaultVideoStageGlobalBudgetBytes int64 = 512 << 20
	defaultVideoStageTenantBudgetBytes int64 = 64 << 20
	defaultVideoStageTenantMaxFiles          = 16
	defaultVideoStageGlobalMaxFiles          = 4096
	defaultVideoStageTTLSeconds              = 900
	defaultVideoStageRateLimitPerWin         = 10
	videoStageUnlinkBatchSize                = 64
	videoStageRollbackTimeout                = 3 * time.Second
)

// OpenAIVideoStageStoreConfig configures the dedicated cross-node video
// staging blob store.
type OpenAIVideoStageStoreConfig struct {
	ChunkSize          int
	MaxFileBytes       int64
	GlobalBudgetBytes  int64
	TenantBudgetBytes  int64
	TenantMaxFiles     int
	GlobalMaxFiles     int
	TTLSeconds         int
	RateLimitPerWindow int
}

type openAIVideoStageStore struct {
	rdb        *redis.Client
	ownsClient bool
	cfg        OpenAIVideoStageStoreConfig
	now        func() time.Time
}

var _ service.OpenAIVideoStageStore = (*openAIVideoStageStore)(nil)
var _ io.Closer = (*openAIVideoStageStore)(nil)

// ProvideOpenAIVideoStageStore connects to the dedicated persistence-free video
// staging Redis configured by gateway.video_stage_redis_addr.
//
// HARD GATE A: NEVER falls back to the primary auth/concurrency Redis
// (cfg.Redis / *redis.Client). When gateway.video_stage_redis_addr is empty,
// returns nil so local video staging stays fail-closed.
func ProvideOpenAIVideoStageStore(cfg *config.Config) service.OpenAIVideoStageStore {
	if cfg == nil {
		return nil
	}
	addr := strings.TrimSpace(cfg.Gateway.VideoStageRedisAddr)
	if addr == "" {
		return nil
	}
	client := redis.NewClient(&redis.Options{
		Addr:                  addr,
		Password:              cfg.Gateway.VideoStageRedisPassword,
		DB:                    cfg.Gateway.VideoStageRedisDB,
		DialTimeout:           3 * time.Second,
		ReadTimeout:           10 * time.Second,
		WriteTimeout:          10 * time.Second,
		ContextTimeoutEnabled: true,
		PoolSize:              32,
		MinIdleConns:          0,
		MaxIdleConns:          8,
		PoolFIFO:              true,
	})
	store := newOpenAIVideoStageStore(client, true, OpenAIVideoStageStoreConfig{
		ChunkSize:          service.OpenAIVideoStageChunkSize,
		MaxFileBytes:       cfg.Gateway.VideoStageMaxFileBytes,
		GlobalBudgetBytes:  cfg.Gateway.VideoStageGlobalBudgetBytes,
		TenantBudgetBytes:  cfg.Gateway.VideoStageTenantBudgetBytes,
		TenantMaxFiles:     cfg.Gateway.VideoStageTenantMaxFiles,
		GlobalMaxFiles:     defaultVideoStageGlobalMaxFiles,
		TTLSeconds:         cfg.Gateway.VideoStageTTLSeconds,
		RateLimitPerWindow: cfg.Gateway.VideoStageRateLimitPerWindow,
	})
	return store
}

// NewOpenAIVideoStageStoreWithClient creates a video staging store backed by
// an explicit Redis client (intended for unit/miniredis tests). Returns nil
// when rdb is nil (fail-closed).
func NewOpenAIVideoStageStoreWithClient(rdb *redis.Client, cfg OpenAIVideoStageStoreConfig) service.OpenAIVideoStageStore {
	if rdb == nil {
		return nil
	}
	return newOpenAIVideoStageStore(rdb, false, cfg)
}

func newOpenAIVideoStageStore(rdb *redis.Client, ownsClient bool, cfg OpenAIVideoStageStoreConfig) *openAIVideoStageStore {
	if cfg.ChunkSize <= 0 {
		cfg.ChunkSize = service.OpenAIVideoStageChunkSize
	}
	if cfg.MaxFileBytes <= 0 {
		cfg.MaxFileBytes = defaultVideoStageMaxFileBytes
	}
	if cfg.GlobalBudgetBytes <= 0 {
		cfg.GlobalBudgetBytes = defaultVideoStageGlobalBudgetBytes
	}
	if cfg.TenantBudgetBytes <= 0 {
		cfg.TenantBudgetBytes = defaultVideoStageTenantBudgetBytes
	}
	if cfg.TenantMaxFiles <= 0 {
		cfg.TenantMaxFiles = defaultVideoStageTenantMaxFiles
	}
	if cfg.GlobalMaxFiles <= 0 {
		cfg.GlobalMaxFiles = defaultVideoStageGlobalMaxFiles
	}
	if cfg.TTLSeconds <= 0 {
		cfg.TTLSeconds = defaultVideoStageTTLSeconds
	}
	if cfg.RateLimitPerWindow <= 0 {
		cfg.RateLimitPerWindow = defaultVideoStageRateLimitPerWin
	}
	return &openAIVideoStageStore{
		rdb:        rdb,
		ownsClient: ownsClient,
		cfg:        cfg,
		now:        time.Now,
	}
}

func (s *openAIVideoStageStore) Close() error {
	if s == nil || !s.ownsClient || s.rdb == nil {
		return nil
	}
	return s.rdb.Close()
}

func buildVideoStageChunkKey(fileID string, idx int) string {
	return videoStageChunkKeyPrefix + fileID + ":" + strconv.Itoa(idx)
}

func buildVideoStageTenantQuotaKey(t service.OpenAIFileTenant) string {
	return fmt.Sprintf("%s%d:%d:%d", videoStageTenantQuotaPrefix, t.SubsiteID, t.TeamID, t.UserID)
}

func buildVideoStageRateLimitKey(t service.OpenAIFileTenant) string {
	return fmt.Sprintf("%s%d:%d:%d", videoStageRateLimitKeyPrefix, t.SubsiteID, t.TeamID, t.UserID)
}

// videoStageReserveQuotaScript atomically prunes expired ZSET entries
// (self-healing quota ledger), recomputes active tenant and global bytes/counts,
// and reserves space for the new file. Never uses drift-prone INCRBY/DECRBY.
var videoStageReserveQuotaScript = redis.NewScript(`
	local globalKey = KEYS[1]
	local tenantKey = KEYS[2]

	local nowMs = tonumber(ARGV[1])
	local expireAtMs = tonumber(ARGV[2])
	local fileID = ARGV[3]
	local newSize = tonumber(ARGV[4])
	local tenantBudgetBytes = tonumber(ARGV[5])
	local tenantMaxFiles = tonumber(ARGV[6])
	local globalBudgetBytes = tonumber(ARGV[7])
	local globalMaxFiles = tonumber(ARGV[8])
	local zsetTTLMs = tonumber(ARGV[9])

	redis.call('ZREMRANGEBYSCORE', globalKey, '-inf', nowMs)
	redis.call('ZREMRANGEBYSCORE', tenantKey, '-inf', nowMs)

	local prefix = fileID .. ':'
	local plen = #prefix

	local function parse_size(m)
		local s = string.match(m, ':(%d+)$')
		if not s then return 0 end
		return tonumber(s) or 0
	end

	local tenantMembers = redis.call('ZRANGE', tenantKey, 0, -1)
	local tenantBytes = 0
	local tenantFiles = 0
	for _, m in ipairs(tenantMembers) do
		if string.sub(m, 1, plen) == prefix then
			redis.call('ZREM', tenantKey, m)
		else
			tenantFiles = tenantFiles + 1
			tenantBytes = tenantBytes + parse_size(m)
		end
	end

	if tenantFiles + 1 > tenantMaxFiles or tenantBytes + newSize > tenantBudgetBytes then
		return {0, 'tenant_quota'}
	end

	local globalMembers = redis.call('ZRANGE', globalKey, 0, -1)
	local globalBytes = 0
	local globalFiles = 0
	for _, m in ipairs(globalMembers) do
		if string.sub(m, 1, plen) == prefix then
			redis.call('ZREM', globalKey, m)
		else
			globalFiles = globalFiles + 1
			globalBytes = globalBytes + parse_size(m)
		end
	end

	if globalFiles + 1 > globalMaxFiles or globalBytes + newSize > globalBudgetBytes then
		return {0, 'global_full'}
	end

	local member = prefix .. tostring(newSize)
	redis.call('ZADD', globalKey, expireAtMs, member)
	redis.call('ZADD', tenantKey, expireAtMs, member)

	local gTTL = redis.call('PTTL', globalKey)
	if gTTL < zsetTTLMs then
		redis.call('PEXPIRE', globalKey, zsetTTLMs)
	end
	local tTTL = redis.call('PTTL', tenantKey)
	if tTTL < zsetTTLMs then
		redis.call('PEXPIRE', tenantKey, zsetTTLMs)
	end

	return {1, 'ok'}
`)

// videoStageReleaseQuotaScript prunes expired ZSET entries and removes any
// quota ledger entry matching fileID from both tenant and global ZSETs.
var videoStageReleaseQuotaScript = redis.NewScript(`
	local globalKey = KEYS[1]
	local tenantKey = KEYS[2]
	local nowMs = tonumber(ARGV[1])
	local fileID = ARGV[2]

	redis.call('ZREMRANGEBYSCORE', globalKey, '-inf', nowMs)
	redis.call('ZREMRANGEBYSCORE', tenantKey, '-inf', nowMs)

	local prefix = fileID .. ':'
	local plen = #prefix
	local removed = 0

	local tenantMembers = redis.call('ZRANGE', tenantKey, 0, -1)
	for _, m in ipairs(tenantMembers) do
		if string.sub(m, 1, plen) == prefix then
			redis.call('ZREM', tenantKey, m)
			redis.call('ZREM', globalKey, m)
			removed = removed + 1
		end
	end

	if removed == 0 then
		local globalMembers = redis.call('ZRANGE', globalKey, 0, -1)
		for _, m in ipairs(globalMembers) do
			if string.sub(m, 1, plen) == prefix then
				redis.call('ZREM', globalKey, m)
				removed = removed + 1
			end
		end
	end

	return removed
`)

// videoStageRateLimitScript enforces a sliding-window per-tenant staged upload
// rate limit (default 10 uploads / 15m) using a self-pruning ZSET.
var videoStageRateLimitScript = redis.NewScript(`
	local rlKey = KEYS[1]
	local nowMs = tonumber(ARGV[1])
	local windowMs = tonumber(ARGV[2])
	local limit = tonumber(ARGV[3])
	local member = ARGV[4]

	local cutoff = nowMs - windowMs
	redis.call('ZREMRANGEBYSCORE', rlKey, '-inf', cutoff)
	local current = redis.call('ZCARD', rlKey)
	if current >= limit then
		return 0
	end
	redis.call('ZADD', rlKey, nowMs, member)
	local curTTL = redis.call('PTTL', rlKey)
	if curTTL < windowMs then
		redis.call('PEXPIRE', rlKey, windowMs)
	end
	return 1
`)

// CheckRateLimit enforces the per-tenant staged video upload rate limit.
func (s *openAIVideoStageStore) CheckRateLimit(ctx context.Context, tenant service.OpenAIFileTenant) error {
	if s == nil || s.rdb == nil {
		return service.ErrOpenAIVideoStageUnavailable
	}
	nowMs := s.now().UnixMilli()
	windowMs := int64(s.cfg.TTLSeconds) * 1000
	if windowMs <= 0 {
		windowMs = int64(defaultVideoStageTTLSeconds) * 1000
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	member := strconv.FormatInt(nowMs, 10) + ":" + hex.EncodeToString(rnd[:])

	rlKey := buildVideoStageRateLimitKey(tenant)
	res, err := videoStageRateLimitScript.Run(ctx, s.rdb, []string{rlKey}, nowMs, windowMs, s.cfg.RateLimitPerWindow, member).Int64()
	if err != nil {
		return fmt.Errorf("%w: %w", service.ErrOpenAIVideoStageUnavailable, err)
	}
	if res == 0 {
		return service.ErrOpenAIVideoStageRateLimited
	}
	return nil
}

// Put reserves self-healing ZSET quota, streams the reader in fixed 1 MiB
// chunks with explicit PX ttlMs (keeping peak heap ~1-2 MiB), computes SHA-256,
// and rolls back both chunks (via UNLINK) and quota on any error.
func (s *openAIVideoStageStore) Put(
	ctx context.Context,
	tenant service.OpenAIFileTenant,
	fileID string,
	reader io.Reader,
	size int64,
	ttl time.Duration,
) (int, string, error) {
	if s == nil || s.rdb == nil {
		return 0, "", service.ErrOpenAIVideoStageUnavailable
	}
	if !service.ValidateOpenAIFileID(fileID) {
		return 0, "", service.ErrOpenAIFileInvalidID
	}
	if reader == nil || size <= 0 || ttl <= 0 {
		return 0, "", fmt.Errorf("invalid staged video upload arguments")
	}
	if s.cfg.MaxFileBytes > 0 && size > s.cfg.MaxFileBytes {
		return 0, "", fmt.Errorf("staged video size %d exceeds maximum %d", size, s.cfg.MaxFileBytes)
	}

	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1000
	}
	nowMs := s.now().UnixMilli()
	expireAtMs := nowMs + ttlMs
	zsetTTLMs := ttlMs + 60_000
	tenantKey := buildVideoStageTenantQuotaKey(tenant)

	rawRes, err := videoStageReserveQuotaScript.Run(
		ctx,
		s.rdb,
		[]string{videoStageGlobalQuotaKey, tenantKey},
		nowMs,
		expireAtMs,
		fileID,
		size,
		s.cfg.TenantBudgetBytes,
		s.cfg.TenantMaxFiles,
		s.cfg.GlobalBudgetBytes,
		s.cfg.GlobalMaxFiles,
		zsetTTLMs,
	).Slice()
	if err != nil {
		return 0, "", fmt.Errorf("%w: %w", service.ErrOpenAIVideoStageUnavailable, err)
	}
	if len(rawRes) < 2 {
		return 0, "", fmt.Errorf("%w: unexpected quota script response", service.ErrOpenAIVideoStageUnavailable)
	}
	allowed, _ := rawRes[0].(int64)
	reason, _ := rawRes[1].(string)
	if allowed == 0 {
		switch reason {
		case "tenant_quota":
			return 0, "", service.ErrOpenAIVideoStorageQuotaExceeded
		case "global_full":
			return 0, "", service.ErrOpenAIVideoStorageFull
		default:
			return 0, "", service.ErrOpenAIVideoStageUnavailable
		}
	}

	buf := make([]byte, s.cfg.ChunkSize)
	hasher := sha256.New()
	chunkIdx := 0
	var totalBytes int64

	rollback := func(chunksToUnlink int) {
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), videoStageRollbackTimeout)
		defer cancel()
		_ = s.unlinkChunks(rbCtx, fileID, chunksToUnlink)
		_ = s.releaseQuota(rbCtx, tenant, fileID)
	}

	for {
		n, readErr := io.ReadFull(reader, buf)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			rollback(chunkIdx)
			return 0, "", fmt.Errorf("read staged video chunk: %w", readErr)
		}
		if n > 0 {
			totalBytes += int64(n)
			if totalBytes > size || (s.cfg.MaxFileBytes > 0 && totalBytes > s.cfg.MaxFileBytes) {
				rollback(chunkIdx)
				return 0, "", fmt.Errorf("staged video stream exceeded declared size %d", size)
			}
			_, _ = hasher.Write(buf[:n])
			chunkKey := buildVideoStageChunkKey(fileID, chunkIdx)
			if setErr := s.rdb.Do(ctx, "SET", chunkKey, buf[:n], "PX", ttlMs).Err(); setErr != nil {
				// Include chunkIdx in UNLINK because a timeout/reset after server commit
				// may have persisted the current chunk; UNLINK on a missing key is a no-op.
				rollback(chunkIdx + 1)
				return 0, "", fmt.Errorf("%w: %w", service.ErrOpenAIVideoStageUnavailable, setErr)
			}
			chunkIdx++
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
	}

	if totalBytes != size || chunkIdx == 0 {
		rollback(chunkIdx)
		return 0, "", fmt.Errorf("staged video stream size mismatch: got %d want %d", totalBytes, size)
	}

	return chunkIdx, hex.EncodeToString(hasher.Sum(nil)), nil
}

// OpenToWriter streams stored 1 MiB chunks sequentially into w with O(1) RAM.
func (s *openAIVideoStageStore) OpenToWriter(ctx context.Context, fileID string, chunkCount int, w io.Writer) error {
	if s == nil || s.rdb == nil {
		return service.ErrOpenAIVideoStageUnavailable
	}
	if !service.ValidateOpenAIFileID(fileID) {
		return service.ErrOpenAIFileInvalidID
	}
	if chunkCount <= 0 || w == nil {
		return service.ErrOpenAIFileNotFound
	}
	for i := 0; i < chunkCount; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunkKey := buildVideoStageChunkKey(fileID, i)
		data, err := s.rdb.Get(ctx, chunkKey).Bytes()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				return service.ErrOpenAIFileNotFound
			}
			return fmt.Errorf("%w: %w", service.ErrOpenAIVideoStageUnavailable, err)
		}
		if len(data) > 0 {
			if _, writeErr := w.Write(data); writeErr != nil {
				return writeErr
			}
		}
	}
	return nil
}

// Delete removes all staged chunks using non-blocking UNLINK (never KEYS/SCAN
// or blocking DEL) and releases the file from both tenant and global quota ZSETs.
func (s *openAIVideoStageStore) Delete(ctx context.Context, tenant service.OpenAIFileTenant, fileID string, chunkCount int) error {
	if s == nil || s.rdb == nil {
		return service.ErrOpenAIVideoStageUnavailable
	}
	if !service.ValidateOpenAIFileID(fileID) {
		return service.ErrOpenAIFileInvalidID
	}
	var firstErr error
	if chunkCount > 0 {
		if err := s.unlinkChunks(ctx, fileID, chunkCount); err != nil {
			firstErr = err
		}
	}
	if err := s.releaseQuota(ctx, tenant, fileID); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (s *openAIVideoStageStore) unlinkChunks(ctx context.Context, fileID string, chunkCount int) error {
	if chunkCount <= 0 {
		return nil
	}
	for start := 0; start < chunkCount; start += videoStageUnlinkBatchSize {
		end := start + videoStageUnlinkBatchSize
		if end > chunkCount {
			end = chunkCount
		}
		keys := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			keys = append(keys, buildVideoStageChunkKey(fileID, i))
		}
		if err := s.rdb.Unlink(ctx, keys...).Err(); err != nil {
			return fmt.Errorf("%w: %w", service.ErrOpenAIVideoStageUnavailable, err)
		}
	}
	return nil
}

func (s *openAIVideoStageStore) releaseQuota(ctx context.Context, tenant service.OpenAIFileTenant, fileID string) error {
	nowMs := s.now().UnixMilli()
	tenantKey := buildVideoStageTenantQuotaKey(tenant)
	if err := videoStageReleaseQuotaScript.Run(ctx, s.rdb, []string{videoStageGlobalQuotaKey, tenantKey}, nowMs, fileID).Err(); err != nil {
		return fmt.Errorf("%w: %w", service.ErrOpenAIVideoStageUnavailable, err)
	}
	return nil
}
