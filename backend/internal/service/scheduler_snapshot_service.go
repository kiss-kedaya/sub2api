package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"golang.org/x/sync/singleflight"
)

var (
	ErrSchedulerCacheNotReady           = errors.New("scheduler cache not ready")
	ErrSchedulerFallbackLimited         = errors.New("scheduler db fallback limited")
	ErrSchedulerGroupLifecycleLeaseBusy = errors.New("scheduler group lifecycle lease busy")
	ErrSchedulerBucketRebuildBusy       = errors.New("scheduler bucket rebuild busy")
)

const (
	outboxEventTimeout                    = 2 * time.Minute
	schedulerOutboxCleanupBatch           = 5000
	schedulerGroupLifecycleTimeout        = 30 * time.Second
	schedulerGroupLifecycleLeaseTTL       = 60 * time.Second
	schedulerGroupLifecycleReleaseTimeout = 2 * time.Second
	outboxRebuildRetryBaseDelay           = 5 * time.Second
	outboxRebuildRetryMaxDelay            = 5 * time.Minute
	outboxMaxIDErrorLogSampleInterval     = time.Minute
)

// batchSeenKey tracks completed per-platform rebuilds and group lifecycle work
// within one pollOutbox call.
type batchSeenKey struct {
	groupID   int64
	platform  string
	lifecycle bool
}

type schedulerBucketWriteTask struct {
	bucket SchedulerBucket
	token  SchedulerBucketWriteToken
}

type schedulerAccountQueryKey struct {
	groupID  int64
	platform string
}

// 查询结果只在一次 rebuild batch 内，按原始 groupID+platform 复用成功的 single/forced 查询；
// mixed 与历史模式保持独立。每个 task 都用 defer 消费 remaining，最后一个消费者会立即释放结果，
// 避免把账号切片的生命周期扩大到整轮 full rebuild。
type schedulerAccountQueryCache struct {
	remaining          map[schedulerAccountQueryKey]int
	accounts           map[schedulerAccountQueryKey][]Account
	snapshotAccountIDs map[schedulerAccountQueryKey][]int64
}

// schedulerSnapshotAccountIDWriter 是 SchedulerCache 的可选批次优化能力。
// 首次完整发布成功后返回实际可编码账号 ID；同一查询结果的后续桶只需发布这些 ID，
// 避免重复序列化并覆盖全局账号缓存。未实现该接口的缓存继续走原 SetSnapshot 路径。
type schedulerSnapshotAccountIDWriter interface {
	SetSnapshotAndReturnAccountIDs(ctx context.Context, bucket SchedulerBucket, token SchedulerBucketWriteToken, accounts []Account) ([]int64, error)
	SetSnapshotByAccountIDs(ctx context.Context, bucket SchedulerBucket, token SchedulerBucketWriteToken, accountIDs []int64) error
}

func newSchedulerAccountQueryCache(taskSets ...[]schedulerBucketWriteTask) *schedulerAccountQueryCache {
	queries := &schedulerAccountQueryCache{
		remaining:          make(map[schedulerAccountQueryKey]int),
		accounts:           make(map[schedulerAccountQueryKey][]Account),
		snapshotAccountIDs: make(map[schedulerAccountQueryKey][]int64),
	}
	for _, tasks := range taskSets {
		for _, task := range tasks {
			if key, ok := schedulerAccountQueryKeyForBucket(task.bucket); ok {
				queries.remaining[key]++
			}
		}
	}
	return queries
}

func schedulerAccountQueryKeyForBucket(bucket SchedulerBucket) (schedulerAccountQueryKey, bool) {
	if bucket.Mode != SchedulerModeSingle && bucket.Mode != SchedulerModeForced {
		return schedulerAccountQueryKey{}, false
	}
	return schedulerAccountQueryKey{groupID: bucket.GroupID, platform: bucket.Platform}, true
}

func (c *schedulerAccountQueryCache) release(bucket SchedulerBucket) {
	if c == nil {
		return
	}
	key, ok := schedulerAccountQueryKeyForBucket(bucket)
	if !ok {
		return
	}
	remaining := c.remaining[key] - 1
	if remaining <= 0 {
		delete(c.remaining, key)
		delete(c.accounts, key)
		delete(c.snapshotAccountIDs, key)
		return
	}
	c.remaining[key] = remaining
}

type schedulerGroupLifecyclePlan struct {
	active bool
	tasks  []schedulerBucketWriteTask
}

type schedulerActiveGroupIDLister interface {
	ListActiveIDs(ctx context.Context) ([]int64, error)
}

type SchedulerSnapshotService struct {
	cache                        SchedulerCache
	outboxRepo                   SchedulerOutboxRepository
	accountRepo                  AccountRepository
	groupRepo                    GroupRepository
	cfg                          *config.Config
	stopCh                       chan struct{}
	stopOnce                     sync.Once
	wg                           sync.WaitGroup
	fallbackLimit                *fallbackLimiter
	lagMu                        sync.Mutex
	lagFailures                  int
	outboxRebuildLatched         bool
	outboxRebuildRunning         bool
	outboxRebuildFailures        int
	outboxRebuildRetryAt         time.Time
	outboxRebuildRetryReason     string
	outboxLagWarningActive       bool
	outboxMaxIDErrorLastLoggedAt time.Time

	fullRebuildRunMu     sync.Mutex
	fullRebuildStateMu   sync.Mutex
	fullRebuildRequested uint64
	fullRebuildCompleted uint64
	fullRebuildLastErr   error

	// decodeCache avoids decoding every account JSON payload on every request.
	// Scheduler snapshots are immutable in this cache; derefAccounts clones the
	// request-mutable JSON maps while preserving ordering and overlay semantics.
	decodeCache        sync.Map // SchedulerBucket -> *schedulerSnapshotDecodeCacheEntry
	decodeSingleflight singleflight.Group

	// snapshotVersionCache bounds the number of cache-version reads to one per
	// bucket per second when a cache implementation exposes GetSnapshotVersion.
	// The current Redis cache does not require that optional method, so a local
	// generation is also maintained and TTL remains the cross-instance safety net.
	snapshotVersionCacheTTL time.Duration
	snapshotVersionCache    sync.Map // SchedulerBucket -> *schedulerSnapshotVersionCacheEntry
	snapshotGenerationMu    sync.Mutex
	snapshotGenerations     map[SchedulerBucket]uint64
	invalidationListenersMu sync.RWMutex
	invalidationListeners   []func(groupID *int64)

	// A cold bucket can be observed as a miss by many concurrent requests.  Keep
	// the database fallback and cache write single-flight per bucket; callers
	// still receive their own context cancellation after the shared work ends.
	snapshotFallbackGroup singleflight.Group

	// A selected account can be hydrated by many concurrent requests after a
	// snapshot/cache miss.  Coalesce that per-account database fallback so a
	// Redis outage does not turn into one GetByID query per request.
	accountFallbackGroup singleflight.Group

	// Optional short-TTL in-process L1 cache for hydrated single-account
	// snapshots (enabled in production Wire bootstrap; disabled by default so
	// unit tests observe direct cache mutations immediately).
	accountSnapshotCacheTTL atomic.Int64
	accountSnapshotCacheGen atomic.Uint64
	accountSnapshotCacheMu  sync.Mutex
	accountSnapshotCache    sync.Map // int64(accountID) -> *schedulerAccountSnapshotCacheEntry
	accountSnapshotSF       singleflight.Group

	// groupCache stores the small routing-policy projection used by gateway
	// admission (platform, privacy, profit and model-routing fields). It is
	// refreshed by group outbox events and serves stale-while-revalidate on the
	// request path, so a group lookup cannot become a hidden PostgreSQL hotspot.
	groupCacheMu   sync.RWMutex
	groupCache     map[int64]schedulerGroupCacheEntry
	groupSF        singleflight.Group
	groupRefreshSF singleflight.Group
	// groupRefreshState bounds retries after a failed stale-while-revalidate
	// load. Without a backoff, every request that observes an expired group
	// entry can launch a new PostgreSQL query as soon as the previous attempt
	// returns an error, recreating a DB retry storm during an outage.
	groupRefreshStateMu sync.Mutex
	groupRefreshState   map[int64]schedulerGroupRefreshState
}

const (
	// Versioned entries are invalidated by a successful local publication (or by
	// an optional remote version reader).  The TTL is the correctness fallback
	// for cache implementations without version introspection and for writes from
	// another process.
	snapshotDecodeCacheTTL     = 5 * time.Second
	snapshotDecodeVersionedTTL = 30 * time.Second
	snapshotVersionCacheWindow = time.Second
	snapshotVersionReadTimeout = 2 * time.Second
	snapshotFallbackHardLimit  = 30 * time.Second
)

type schedulerSnapshotDecodeCacheEntry struct {
	accounts []*Account
	version  string
	exp      time.Time
}

type schedulerSnapshotVersionCacheEntry struct {
	version string
	readAt  time.Time
}

type schedulerAccountSnapshotCacheEntry struct {
	account Account
	exp     time.Time
}

const (
	defaultAccountSnapshotLocalCacheTTL = 3 * time.Second
	accountSnapshotReadTimeout          = 5 * time.Second
)

// EnableAccountSnapshotLocalCache enables a short-TTL process-local L1 cache
// for GetAccountSnapshot so cross-region replicas avoid a Redis MGET RTT on
// every hydrated account lookup. A non-positive ttl disables and clears it.
func (s *SchedulerSnapshotService) EnableAccountSnapshotLocalCache(ttl time.Duration) {
	if s == nil {
		return
	}
	if ttl <= 0 {
		s.accountSnapshotCacheTTL.Store(0)
		s.invalidateAccountSnapshotLocalCacheAll()
		return
	}
	s.accountSnapshotCacheTTL.Store(int64(ttl))
}

// InvalidateAccountLocalCache evicts one account from the local L1 snapshot cache
// and advances the generation fence so an in-flight singleflight read cannot
// store a stale snapshot after this invalidation.
func (s *SchedulerSnapshotService) InvalidateAccountLocalCache(accountID int64) {
	if s == nil || accountID <= 0 {
		return
	}
	s.accountSnapshotCacheMu.Lock()
	s.accountSnapshotCacheGen.Add(1)
	s.accountSnapshotCache.Delete(accountID)
	s.accountSnapshotCacheMu.Unlock()
}

func (s *SchedulerSnapshotService) invalidateAccountSnapshotLocalCacheAll() {
	if s == nil {
		return
	}
	s.accountSnapshotCacheMu.Lock()
	s.accountSnapshotCacheGen.Add(1)
	s.accountSnapshotCache.Range(func(key, _ any) bool {
		s.accountSnapshotCache.Delete(key)
		return true
	})
	s.accountSnapshotCacheMu.Unlock()
}

type schedulerGroupCacheEntry struct {
	group     *Group
	expiresAt time.Time
}

type schedulerGroupRefreshState struct {
	failures int
	nextTry  time.Time
}

// schedulerGroupCacheTTL bounds how long one process may keep serving a group
// policy it read earlier. The outbox event for a group edit is consumed by a single
// process (they share one watermark), so every other process only learns about the
// edit when its own entry expires: with the old 10 minutes a rate or policy change
// kept applying to a share of requests for minutes after the admin saved it.
// Expired entries are refreshed in the background (coalesced per group), never on
// the request path.
const schedulerGroupCacheTTL = 30 * time.Second

const (
	schedulerGroupRefreshRetryBase = 5 * time.Second
	schedulerGroupRefreshRetryMax  = time.Minute
)

// snapshotVersionReader is intentionally optional so SchedulerCache remains
// backwards compatible with test and third-party implementations.  The Redis
// implementation can add this method independently; without it, local
// generation + TTL still provide bounded stale reads.
type snapshotVersionReader interface {
	GetSnapshotVersion(context.Context, SchedulerBucket) (string, error)
}

// schedulerSnapshotBatchReader is an optional capability implemented by the
// Redis scheduler cache so multi-platform catalog loads can read every missing
// platform bucket for a group in a single pipelined Redis round-trip instead of
// N serial per-platform reads.
type schedulerSnapshotBatchReader interface {
	GetSnapshotsBatch(ctx context.Context, buckets []SchedulerBucket) (map[SchedulerBucket][]*Account, map[SchedulerBucket]bool, error)
}

func NewSchedulerSnapshotService(
	cache SchedulerCache,
	outboxRepo SchedulerOutboxRepository,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	cfg *config.Config,
) *SchedulerSnapshotService {
	maxQPS := 0
	if cfg != nil {
		maxQPS = cfg.Gateway.Scheduling.DbFallbackMaxQPS
	}
	return &SchedulerSnapshotService{
		cache:                   cache,
		outboxRepo:              outboxRepo,
		accountRepo:             accountRepo,
		groupRepo:               groupRepo,
		cfg:                     cfg,
		stopCh:                  make(chan struct{}),
		fallbackLimit:           newFallbackLimiter(maxQPS),
		snapshotVersionCacheTTL: snapshotVersionCacheWindow,
		snapshotGenerations:     make(map[SchedulerBucket]uint64),
		groupCache:              make(map[int64]schedulerGroupCacheEntry),
		groupRefreshState:       make(map[int64]schedulerGroupRefreshState),
	}
}

func (s *SchedulerSnapshotService) Start() {
	if s == nil || s.cache == nil {
		return
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runInitialRebuild()
	}()

	interval := s.outboxPollInterval()
	if s.outboxRepo != nil && interval > 0 {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runOutboxWorker(interval)
		}()
	}

	fullInterval := s.fullRebuildInterval()
	if fullInterval > 0 {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.runFullRebuildWorker(fullInterval)
		}()
	}
}

func (s *SchedulerSnapshotService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	s.wg.Wait()
}

// requestFreshnessEnabled reports whether the legacy request-level durable
// projection is enabled. A fully wired production service always has Config;
// nil is kept enabled for old lightweight callers and tests that construct the
// snapshot service directly and explicitly exercise the projection helpers.
func (s *SchedulerSnapshotService) requestFreshnessEnabled() bool {
	if s == nil || s.cfg == nil {
		return true
	}
	return s.cfg.Gateway.Scheduling.RequestFreshnessEnabled
}

type snapshotMaterializeMode uint8

const (
	snapshotMaterializeSchedulableClone snapshotMaterializeMode = iota
	snapshotMaterializeSchedulableReadOnly
	snapshotMaterializeConfiguredPoolReadOnly
)

// ListSchedulableAccounts returns a published scheduler snapshot when
// available and retains the legacy database fallback for explicit callers
// (startup/recovery and compatibility paths).
func (s *SchedulerSnapshotService) ListSchedulableAccounts(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]Account, bool, error) {
	return s.listSchedulableAccounts(ctx, groupID, platform, hasForcePlatform, true, snapshotMaterializeSchedulableClone)
}

// ListSchedulableAccountsSnapshot is the normal request-path API.  It is
// snapshot-authoritative: a cache miss or unavailable cache is surfaced to the
// caller instead of implicitly scanning PostgreSQL.  The explicit
// ListSchedulableAccounts method remains available for cold-start/recovery.
func (s *SchedulerSnapshotService) ListSchedulableAccountsSnapshot(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]Account, bool, error) {
	return s.listSchedulableAccounts(ctx, groupID, platform, hasForcePlatform, false, snapshotMaterializeSchedulableClone)
}

// listConfiguredPoolAccountsSnapshotReadOnly returns read-only shallow views of
// every persistently configured pool account (active + schedulable=true) stored
// in the snapshot, deliberately retaining accounts under transient runtime
// blocks (temp_unschedulable, rate limit, overload, expiry, quota). Used by
// model-availability diagnosis so transient capacity outages stay 503/429
// instead of flipping into bogus 404 model_not_found errors.
func (s *SchedulerSnapshotService) listConfiguredPoolAccountsSnapshotReadOnly(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]Account, bool, error) {
	return s.listSchedulableAccounts(ctx, groupID, platform, hasForcePlatform, false, snapshotMaterializeConfiguredPoolReadOnly)
}

func (s *SchedulerSnapshotService) listConfiguredPoolAccountsForRequest(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]Account, bool, error) {
	return s.listSchedulableAccounts(ctx, groupID, platform, hasForcePlatform, !schedulerSnapshotOnlyFromContext(ctx), snapshotMaterializeConfiguredPoolReadOnly)
}

// listSchedulableAccountsForRequest selects the strict snapshot path for a
// normal request while preserving the legacy fallback for explicit callers
// that did not opt into snapshot-only mode.
//
// Request-path callers only read candidate accounts during filtering and
// hydrate the single selected account via getAccountForRequest (which returns
// a mutable deep clone). Returning read-only shallow views avoids deep-cloning
// Credentials/Extra maps and preserves the pre-warmed atomic modelMappingCache
// across all candidates.
func (s *SchedulerSnapshotService) listSchedulableAccountsForRequest(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]Account, bool, error) {
	return s.listSchedulableAccounts(ctx, groupID, platform, hasForcePlatform, !schedulerSnapshotOnlyFromContext(ctx), snapshotMaterializeSchedulableReadOnly)
}

// listSchedulableAccountsBatchForRequest resolves multiple platform buckets for
// one group. When the underlying cache supports GetSnapshotsBatch, all local
// decodeCache misses are fetched in a single pipelined Redis round-trip instead
// of serial per-platform reads (critical for cross-region replicas).
func (s *SchedulerSnapshotService) listSchedulableAccountsBatchForRequest(
	ctx context.Context,
	groupID *int64,
	platforms []string,
	hasForcePlatform bool,
) map[string][]Account {
	out := make(map[string][]Account, len(platforms))
	if s == nil || len(platforms) == 0 {
		return out
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return out
	}

	batchReader, supportsBatch := s.cache.(schedulerSnapshotBatchReader)
	_, hasVersionReader := s.cache.(snapshotVersionReader)
	if !supportsBatch || hasVersionReader {
		for _, platform := range platforms {
			accounts, _, err := s.listSchedulableAccountsForRequest(ctx, groupID, platform, hasForcePlatform)
			if err != nil {
				continue
			}
			out[platform] = accounts
		}
		return out
	}

	snapshotOnly := schedulerSnapshotOnlyFromContext(ctx)
	now := time.Now()
	type pendingPlatform struct {
		platform string
		bucket   SchedulerBucket
	}
	var missing []pendingPlatform
	missingBuckets := make([]SchedulerBucket, 0, len(platforms))

	for _, platform := range platforms {
		mode := s.resolveMode(platform, hasForcePlatform)
		bucket := s.bucketFor(groupID, platform, mode)
		if entry, ok := s.decodeCache.Load(bucket); ok {
			if e, ok := entry.(*schedulerSnapshotDecodeCacheEntry); ok && now.Before(e.exp) {
				if version, fresh := s.cachedSnapshotVersion(bucket, now); fresh && e.version == version {
					out[platform] = derefAccountsReadOnly(e.accounts)
					continue
				}
				if s.snapshotVersionCacheTTL > 0 {
					localVer := s.localSnapshotVersion(bucket)
					s.storeSnapshotVersion(bucket, localVer, now)
					if e.version == localVer {
						out[platform] = derefAccountsReadOnly(e.accounts)
						continue
					}
				} else if e.version == "" {
					out[platform] = derefAccountsReadOnly(e.accounts)
					continue
				}
			}
		}
		missing = append(missing, pendingPlatform{
			platform: platform,
			bucket:   bucket,
		})
		missingBuckets = append(missingBuckets, bucket)
	}

	if len(missing) == 0 {
		return out
	}

	capturedVersions := make(map[SchedulerBucket]string, len(missing))
	if s.snapshotVersionCacheTTL > 0 {
		captureAt := time.Now()
		for _, item := range missing {
			version := s.localSnapshotVersion(item.bucket)
			capturedVersions[item.bucket] = version
			s.storeSnapshotVersion(item.bucket, version, captureAt)
		}
	}

	snapshots, hits, err := batchReader.GetSnapshotsBatch(ctx, missingBuckets)
	if ctx.Err() != nil {
		return out
	}
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] batch cache read failed: group=%d err=%v", derefGroupID(groupID), err)
		for _, item := range missing {
			if ctx.Err() != nil {
				return out
			}
			accounts, _, singleErr := s.listSchedulableAccountsForRequest(ctx, groupID, item.platform, hasForcePlatform)
			if singleErr != nil {
				continue
			}
			out[item.platform] = accounts
		}
		return out
	}

	loadedAt := time.Now()
	for _, item := range missing {
		if hits[item.bucket] {
			cached := snapshots[item.bucket]
			if len(cached) > 0 {
				prepared := prepareDecodedSnapshotAccounts(cached)
				version := ""
				if s.snapshotVersionCacheTTL > 0 {
					version = capturedVersions[item.bucket]
				}
				s.decodeCache.Store(item.bucket, &schedulerSnapshotDecodeCacheEntry{
					accounts: prepared,
					version:  version,
					exp:      loadedAt.Add(snapshotDecodeCacheTTL),
				})
				out[item.platform] = derefAccountsReadOnly(prepared)
				continue
			}
			out[item.platform] = []Account{}
			continue
		}
		if !snapshotOnly {
			useMixed := (item.platform == PlatformAnthropic || item.platform == PlatformGemini) && !hasForcePlatform
			accounts, _, fallbackErr := s.listSchedulableAccountsFallback(ctx, item.bucket, useMixed, snapshotMaterializeSchedulableReadOnly)
			if fallbackErr == nil {
				out[item.platform] = accounts
			}
		}
	}
	return out
}

// listSchedulableAccountPtrsForRequest returns a freshly allocated pointer slice
// referencing the immutable decoded snapshot accounts without copying Account
// structs by value. Callers MUST NOT mutate returned *Account fields; selected
// accounts are cloned via hydrateSelectedAccount / isolateSelectedSnapshotAccount.
func (s *SchedulerSnapshotService) listSchedulableAccountPtrsForRequest(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]*Account, bool, error) {
	useMixed := (platform == PlatformAnthropic || platform == PlatformGemini) && !hasForcePlatform
	mode := s.resolveMode(platform, hasForcePlatform)
	bucket := s.bucketFor(groupID, platform, mode)
	if err := ctx.Err(); err != nil {
		return nil, useMixed, err
	}
	if prepared, hit, err := s.loadDecodedSnapshotForBucket(ctx, bucket); err != nil {
		return nil, useMixed, err
	} else if hit {
		if len(prepared) == 0 {
			return []*Account{}, useMixed, nil
		}
		return filterSchedulableAccountPtrsReadOnly(prepared), useMixed, nil
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		return nil, useMixed, ErrSchedulerCacheNotReady
	}
	accounts, fallbackMixed, err := s.listSchedulableAccountsFallback(ctx, bucket, useMixed, snapshotMaterializeSchedulableReadOnly)
	if err != nil {
		return nil, fallbackMixed, err
	}
	ptrs := make([]*Account, len(accounts))
	for i := range accounts {
		ptrs[i] = &accounts[i]
	}
	return ptrs, fallbackMixed, nil
}

func (s *SchedulerSnapshotService) loadDecodedSnapshotForBucket(ctx context.Context, bucket SchedulerBucket) ([]*Account, bool, error) {
	if s.cache == nil {
		return nil, false, nil
	}
	if prepared, ok := s.loadDecodedSnapshotFastPath(ctx, bucket); ok {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		return prepared, true, nil
	}

	type decodeFlightResult struct {
		prepared []*Account
		hit      bool
	}
	resultCh := s.decodeSingleflight.DoChan(bucket.String(), func() (any, error) {
		readCtx, cancel := context.WithTimeout(context.Background(), accountSnapshotReadTimeout)
		defer cancel()

		if prepared, ok := s.loadDecodedSnapshotFastPath(readCtx, bucket); ok {
			return decodeFlightResult{prepared: prepared, hit: true}, nil
		}

		version, versionAvailable := s.readSnapshotVersion(readCtx, bucket)
		versioned := snapshotVersionHasRemoteAuthority(version)
		if versionAvailable {
			s.storeSnapshotVersion(bucket, version, time.Now())
		}
		cached, hit, err := s.cache.GetSnapshot(readCtx, bucket)
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] cache read failed: bucket=%s err=%v", bucket.String(), err)
			return decodeFlightResult{hit: false}, nil
		}
		if !hit {
			return decodeFlightResult{hit: false}, nil
		}
		if len(cached) == 0 {
			return decodeFlightResult{prepared: nil, hit: true}, nil
		}
		prepared := prepareDecodedSnapshotAccounts(cached)
		ttl := snapshotDecodeCacheTTL
		if versioned {
			ttl = snapshotDecodeVersionedTTL
		}
		if versioned || !versionAvailable || s.localSnapshotVersion(bucket) == version {
			s.decodeCache.Store(bucket, &schedulerSnapshotDecodeCacheEntry{
				accounts: prepared,
				version:  version,
				exp:      time.Now().Add(ttl),
			})
		}
		return decodeFlightResult{prepared: prepared, hit: true}, nil
	})

	select {
	case res := <-resultCh:
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, ctxErr
		}
		if res.Err == nil {
			if flight, ok := res.Val.(decodeFlightResult); ok && flight.hit {
				return flight.prepared, true, nil
			}
		}
		return nil, false, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

func (s *SchedulerSnapshotService) listSchedulableAccounts(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool, allowDBFallback bool, materializeMode snapshotMaterializeMode) ([]Account, bool, error) {
	useMixed := (platform == PlatformAnthropic || platform == PlatformGemini) && !hasForcePlatform
	mode := s.resolveMode(platform, hasForcePlatform)
	bucket := s.bucketFor(groupID, platform, mode)
	if err := ctx.Err(); err != nil {
		return nil, useMixed, err
	}

	var materialize func([]*Account) []Account
	switch materializeMode {
	case snapshotMaterializeConfiguredPoolReadOnly:
		materialize = derefConfiguredPoolAccountsReadOnly
	case snapshotMaterializeSchedulableReadOnly:
		materialize = derefAccountsReadOnly
	default:
		materialize = derefAccounts
	}

	if prepared, hit, err := s.loadDecodedSnapshotForBucket(ctx, bucket); err != nil {
		return nil, useMixed, err
	} else if hit {
		if len(prepared) == 0 {
			return []Account{}, useMixed, nil
		}
		return materialize(prepared), useMixed, nil
	}
	if !allowDBFallback || schedulerSnapshotOnlyFromContext(ctx) {
		return nil, useMixed, ErrSchedulerCacheNotReady
	}

	return s.listSchedulableAccountsFallback(ctx, bucket, useMixed, materializeMode)
}

func (s *SchedulerSnapshotService) listSchedulableAccountsFallback(ctx context.Context, bucket SchedulerBucket, useMixed bool, materializeMode snapshotMaterializeMode) ([]Account, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, useMixed, err
	}
	// Cold misses are a shared slow path.  Only one caller performs the DB
	// query and fenced cache publication for this bucket; waiters reuse its
	// result and retain their own cancellation semantics.
	resultCh := s.snapshotFallbackGroup.DoChan(bucket.String(), func() (result any, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("scheduler db fallback panicked", "bucket", bucket.String(), "panic", recovered, "stack", string(debug.Stack()))
				result, err = nil, fmt.Errorf("scheduler db fallback panicked: %v", recovered)
			}
		}()
		fallbackCtx, cancel := s.fallbackQueryContext(ctx)
		defer cancel()

		// A caller can arrive just after the previous leader completed. Recheck
		// the shared cache inside the flight before touching the database so that
		// such a late overlap observes the published snapshot instead of causing
		// a second rebuild.
		if s.cache != nil {
			if cached, hit, cacheErr := s.cache.GetSnapshot(fallbackCtx, bucket); cacheErr == nil && hit {
				return derefConfiguredPoolAccountsReadOnly(prepareDecodedSnapshotAccounts(cached)), nil
			}
		}
		// Only charge the fallback budget after the shared-cache recheck has
		// confirmed that a database read is still necessary. A late waiter must
		// not be rejected merely because another instance published the snapshot
		// between the initial miss and this flight.
		if err := s.guardFallback(fallbackCtx); err != nil {
			return nil, err
		}

		var token SchedulerBucketWriteToken
		canPublish := false
		if s.cache != nil {
			captured, captureErr := s.cache.CaptureBucketWriteToken(fallbackCtx, bucket)
			if captureErr != nil {
				if errors.Is(captureErr, ErrSchedulerBucketRetired) || errors.Is(captureErr, ErrSchedulerBucketWriteFenced) {
					slog.Debug("[Scheduler] cache publish fenced", "bucket", bucket.String())
				} else {
					logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] cache publish token failed: bucket=%s err=%v", bucket.String(), captureErr)
				}
			} else {
				token = captured
				canPublish = true
			}
		}

		accounts, loadErr := s.loadAccountsFromDB(fallbackCtx, bucket, useMixed)
		if loadErr != nil {
			return nil, loadErr
		}
		for i := range accounts {
			_ = accounts[i].GetModelMapping()
		}
		if canPublish {
			if publishErr := s.publishSnapshot(fallbackCtx, bucket, token, accounts); publishErr != nil {
				if errors.Is(publishErr, ErrSchedulerBucketRetired) || errors.Is(publishErr, ErrSchedulerBucketWriteFenced) {
					slog.Debug("[Scheduler] cache publish fenced", "bucket", bucket.String())
				} else {
					logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] cache write failed: bucket=%s err=%v", bucket.String(), publishErr)
				}
			}
		}
		return accounts, nil
	})
	var value any
	select {
	case result := <-resultCh:
		if result.Err != nil {
			return nil, useMixed, result.Err
		}
		value = result.Val
	case <-ctx.Done():
		return nil, useMixed, ctx.Err()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, useMixed, ctxErr
	}
	accounts, _ := value.([]Account)
	if len(accounts) == 0 {
		return []Account{}, useMixed, nil
	}
	switch materializeMode {
	case snapshotMaterializeConfiguredPoolReadOnly:
		out := make([]Account, 0, len(accounts))
		for i := range accounts {
			if accounts[i].IsActive() && accounts[i].Schedulable {
				out = append(out, accounts[i])
			}
		}
		return out, useMixed, nil
	case snapshotMaterializeSchedulableReadOnly:
		out := make([]Account, 0, len(accounts))
		for i := range accounts {
			if accounts[i].IsSchedulable() {
				out = append(out, accounts[i])
			}
		}
		return out, useMixed, nil
	}
	// singleflight publishes the same result value to every waiter. Keep that
	// shared value immutable and filter out timed-blocked accounts on read.
	return cloneSchedulableSnapshotAccounts(accounts), useMixed, nil
}

// publishSnapshot wraps the fenced cache write so successful local rebuilds
// immediately invalidate any decoded entry for the bucket.  Keeping this in
// the service avoids changing the SchedulerCache interface (and therefore all
// existing test/third-party cache stubs).
func (s *SchedulerSnapshotService) publishSnapshot(ctx context.Context, bucket SchedulerBucket, token SchedulerBucketWriteToken, accounts []Account) error {
	if s == nil || s.cache == nil {
		return ErrSchedulerCacheNotReady
	}
	if err := s.cache.SetSnapshot(ctx, bucket, token, accounts); err != nil {
		return err
	}
	s.bumpSnapshotGeneration(bucket)
	// Seed the local decode cache with the exact data that was just published;
	// the next request need not perform a Redis round trip or JSON decode.
	s.storeDecodedSnapshot(bucket, accounts)
	return nil
}

func (s *SchedulerSnapshotService) storeDecodedSnapshot(bucket SchedulerBucket, accounts []Account) {
	if s == nil {
		return
	}
	// 空快照不进本地解码缓存（与 listSchedulableAccounts 的读路径同口径）。
	// 但必须删掉旧条目：否则上一份非空快照会继续命中，删掉的号还会被选中。
	if len(accounts) == 0 {
		s.decodeCache.Delete(bucket)
		return
	}
	// Publishing a snapshot must not inherit an unbounded cache-version read:
	// optional third-party readers may perform network I/O. A short detached
	// timeout keeps the local decode seed fast while the normal TTL remains the
	// cross-instance consistency fallback.
	versionCtx, versionCancel := context.WithTimeout(context.Background(), snapshotVersionReadTimeout)
	version, versionAvailable := s.readSnapshotVersion(versionCtx, bucket)
	versionCancel()
	versioned := snapshotVersionHasRemoteAuthority(version)
	if !versionAvailable {
		version = s.localSnapshotVersion(bucket)
	}
	ttl := snapshotDecodeCacheTTL
	if versioned {
		ttl = snapshotDecodeVersionedTTL
	}
	s.decodeCache.Store(bucket, &schedulerSnapshotDecodeCacheEntry{
		accounts: prepareDecodedSnapshotAccountsFromSlice(accounts),
		version:  version,
		exp:      time.Now().Add(ttl),
	})
}

// prepareDecodedSnapshotAccounts owns an immutable deep clone of each cached
// account and pre-warms its thread-safe modelMappingCache BEFORE publishing
// into s.decodeCache. Subsequent request-path reads can copy Account structs
// by value via derefAccountsReadOnly with zero map allocations and zero races.
func prepareDecodedSnapshotAccounts(accounts []*Account) []*Account {
	if len(accounts) == 0 {
		return nil
	}
	out := make([]*Account, 0, len(accounts))
	for _, account := range accounts {
		if account == nil {
			continue
		}
		cloned := cloneSnapshotAccount(account)
		_ = cloned.GetModelMapping()
		_ = cloned.GetHeaderOverrides()
		out = append(out, &cloned)
	}
	return out
}

func prepareDecodedSnapshotAccountsFromSlice(accounts []Account) []*Account {
	if len(accounts) == 0 {
		return nil
	}
	out := make([]*Account, len(accounts))
	for i := range accounts {
		cloned := cloneSnapshotAccount(&accounts[i])
		_ = cloned.GetModelMapping()
		_ = cloned.GetHeaderOverrides()
		out[i] = &cloned
	}
	return out
}

func cloneSchedulableSnapshotAccounts(accounts []Account) []Account {
	if len(accounts) == 0 {
		return []Account{}
	}
	out := make([]Account, 0, len(accounts))
	for i := range accounts {
		if accounts[i].IsSchedulable() {
			out = append(out, cloneSnapshotAccount(&accounts[i]))
		}
	}
	return out
}

func (s *SchedulerSnapshotService) cachedSnapshotVersion(bucket SchedulerBucket, now time.Time) (string, bool) {
	if s == nil || s.snapshotVersionCacheTTL <= 0 {
		return "", false
	}
	if raw, ok := s.snapshotVersionCache.Load(bucket); ok {
		if entry, ok := raw.(*schedulerSnapshotVersionCacheEntry); ok && entry.version != "" && now.Sub(entry.readAt) < s.snapshotVersionCacheTTL {
			return entry.version, true
		}
	}
	return "", false
}

func (s *SchedulerSnapshotService) storeSnapshotVersion(bucket SchedulerBucket, version string, now time.Time) {
	if s == nil || s.snapshotVersionCacheTTL <= 0 || version == "" {
		return
	}
	s.snapshotVersionCache.Store(bucket, &schedulerSnapshotVersionCacheEntry{version: version, readAt: now})
}

// readSnapshotVersion uses an optional remote version reader when available;
// otherwise it returns a process-local generation.  The latter is bumped only
// after successful fenced writes, while the decode entry TTL bounds staleness
// for writes performed by another instance.
func (s *SchedulerSnapshotService) readSnapshotVersion(ctx context.Context, bucket SchedulerBucket) (string, bool) {
	if s == nil {
		return "", false
	}
	if reader, ok := s.cache.(snapshotVersionReader); ok {
		version, err := reader.GetSnapshotVersion(ctx, bucket)
		if err == nil && version != "" {
			return "remote:" + version, true
		}
		if err != nil {
			slog.Debug("[Scheduler] snapshot version read failed", "bucket", bucket.String(), "err", err)
		}
	}
	// A zero TTL is used by tests and legacy direct struct construction to
	// preserve the pre-cache behavior; keep those entries short-lived and do not
	// claim a durable version source.
	if s.snapshotVersionCacheTTL <= 0 {
		return "", false
	}
	return s.localSnapshotVersion(bucket), true
}

func snapshotVersionHasRemoteAuthority(version string) bool {
	return strings.HasPrefix(version, "remote:")
}

func formatLocalSnapshotVersion(version uint64) string {
	if version == 0 {
		return "local:0"
	}
	var buf [32]byte
	out := append(buf[:0], "local:"...)
	out = strconv.AppendUint(out, version, 10)
	return string(out)
}

func (s *SchedulerSnapshotService) localSnapshotVersion(bucket SchedulerBucket) string {
	s.snapshotGenerationMu.Lock()
	version := s.snapshotGenerations[bucket]
	s.snapshotGenerationMu.Unlock()
	return formatLocalSnapshotVersion(version)
}

// RegisterBucketInvalidationListener registers a callback invoked whenever a
// snapshot bucket or decoded account cache is invalidated locally.
func (s *SchedulerSnapshotService) RegisterBucketInvalidationListener(fn func(groupID *int64)) {
	if s == nil || fn == nil {
		return
	}
	s.invalidationListenersMu.Lock()
	s.invalidationListeners = append(s.invalidationListeners, fn)
	s.invalidationListenersMu.Unlock()
}

func (s *SchedulerSnapshotService) notifyBucketInvalidation(groupID *int64) {
	if s == nil {
		return
	}
	s.invalidationListenersMu.RLock()
	listeners := make([]func(groupID *int64), len(s.invalidationListeners))
	copy(listeners, s.invalidationListeners)
	s.invalidationListenersMu.RUnlock()
	for _, fn := range listeners {
		fn(groupID)
	}
}

func (s *SchedulerSnapshotService) bumpSnapshotGeneration(bucket SchedulerBucket) {
	if s == nil {
		return
	}
	s.snapshotGenerationMu.Lock()
	if s.snapshotGenerations == nil {
		s.snapshotGenerations = make(map[SchedulerBucket]uint64)
	}
	s.snapshotGenerations[bucket]++
	version := formatLocalSnapshotVersion(s.snapshotGenerations[bucket])
	s.snapshotGenerationMu.Unlock()
	// Refresh the version cache timestamp so the just-published generation is
	// immediately visible to concurrent readers without a Redis lookup.
	s.storeSnapshotVersion(bucket, version, time.Now())
	if bucket.GroupID > 0 {
		gid := bucket.GroupID
		s.notifyBucketInvalidation(&gid)
	} else {
		s.notifyBucketInvalidation(nil)
	}
}

func (s *SchedulerSnapshotService) loadDecodedSnapshotFastPath(ctx context.Context, bucket SchedulerBucket) ([]*Account, bool) {
	entry, ok := s.decodeCache.Load(bucket)
	if !ok {
		return nil, false
	}
	now := time.Now()
	e, ok := entry.(*schedulerSnapshotDecodeCacheEntry)
	if !ok || !now.Before(e.exp) {
		return nil, false
	}
	if version, fresh := s.cachedSnapshotVersion(bucket, now); fresh {
		if e.version == version {
			return e.accounts, true
		}
		return nil, false
	}
	if version, ok := s.readSnapshotVersion(ctx, bucket); ok {
		s.storeSnapshotVersion(bucket, version, now)
		if e.version == version {
			return e.accounts, true
		}
		return nil, false
	}
	if e.version == "" {
		// A cache implementation without version support can still
		// safely use an unversioned entry until its short TTL expires.
		return e.accounts, true
	}
	return nil, false
}

func (s *SchedulerSnapshotService) invalidateSnapshotDecodeCache() {
	if s == nil {
		return
	}
	s.invalidateSnapshotDecodeCacheBucketsOnly()
	s.invalidateAccountSnapshotLocalCacheAll()
}

func schedulerAffectedPlatformsForAccount(platform string) ([]string, bool) {
	switch platform {
	case PlatformAnthropic, PlatformGemini, PlatformOpenAI, PlatformGrok, PlatformKimi, PlatformZhipu, PlatformDeepseek, PlatformMiniMax, PlatformCline, PlatformCommandCode, PlatformTypeSafe:
		return []string{platform}, true
	case PlatformAntigravity:
		// Antigravity accounts participate in Anthropic/Gemini mixed buckets
		// (and mixed_scheduling may have just been disabled).
		return []string{PlatformAntigravity, PlatformAnthropic, PlatformGemini}, true
	default:
		return nil, false
	}
}

func mergeUniquePositiveGroupIDs(a, b []int64) []int64 {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(a)+len(b))
	out := make([]int64, 0, len(a)+len(b))
	for _, src := range [][]int64{a, b} {
		for _, id := range src {
			if id <= 0 {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

func (s *SchedulerSnapshotService) invalidateDecodeBucket(bucket SchedulerBucket) {
	s.decodeCache.Delete(bucket)
	s.snapshotGenerationMu.Lock()
	if s.snapshotGenerations == nil {
		s.snapshotGenerations = make(map[SchedulerBucket]uint64)
	}
	s.snapshotGenerations[bucket]++
	version := formatLocalSnapshotVersion(s.snapshotGenerations[bucket])
	s.snapshotGenerationMu.Unlock()
	s.storeSnapshotVersion(bucket, version, time.Now())
}

func (s *SchedulerSnapshotService) invalidateSnapshotDecodeCacheBucketsOnly() {
	if s == nil {
		return
	}
	s.decodeCache.Range(func(key, _ any) bool {
		if bucket, ok := key.(SchedulerBucket); ok {
			s.invalidateDecodeBucket(bucket)
		} else {
			s.decodeCache.Delete(key)
		}
		return true
	})
	s.notifyBucketInvalidation(nil)
}

func (s *SchedulerSnapshotService) invalidateSnapshotDecodeCacheForTargets(platforms []string, groupIDs []int64, includeWildcardGroupZero bool) {
	if s == nil {
		return
	}
	if len(platforms) == 0 {
		s.invalidateSnapshotDecodeCacheBucketsOnly()
		return
	}
	targetGroups := s.normalizeGroupIDs(groupIDs)
	notifyGroups := make([]int64, 0, len(targetGroups))
	notifyAll := false
	hasZero := false
	for _, gid := range targetGroups {
		if gid == 0 {
			hasZero = true
			notifyAll = true
		} else {
			notifyGroups = append(notifyGroups, gid)
		}
	}
	invalidateGroups := targetGroups
	if includeWildcardGroupZero && !hasZero {
		invalidateGroups = append(append([]int64(nil), targetGroups...), 0)
	}
	for _, platform := range platforms {
		for _, gid := range invalidateGroups {
			s.invalidateDecodeBucket(SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeSingle})
			s.invalidateDecodeBucket(SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeForced})
			if platform == PlatformAnthropic || platform == PlatformGemini {
				s.invalidateDecodeBucket(SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeMixed})
			}
		}
	}
	if notifyAll {
		s.notifyBucketInvalidation(nil)
		return
	}
	for _, gid := range notifyGroups {
		id := gid
		s.notifyBucketInvalidation(&id)
	}
}

func (s *SchedulerSnapshotService) GetAccount(ctx context.Context, accountID int64) (*Account, error) {
	if accountID <= 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.cache != nil {
		account, err := s.cache.GetAccount(ctx, accountID)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] account cache read failed: id=%d err=%v", accountID, err)
		} else if account != nil {
			return account, nil
		}
	}

	if s.accountRepo == nil {
		return nil, ErrSchedulerCacheNotReady
	}

	resultCh := s.accountFallbackGroup.DoChan(strconv.FormatInt(accountID, 10), func() (any, error) {
		// The first request to observe the miss must not own the shared
		// database query's cancellation or deadline.  Other waiters still
		// retain independent cancellation while waiting below.
		fallbackCtx, cancel := s.fallbackQueryContext(ctx)
		defer cancel()
		// A cache publisher may have repaired the account between the caller's
		// miss and execution of this flight.  Recheck before consuming the DB
		// fallback budget or issuing a query.
		if s.cache != nil {
			account, err := s.cache.GetAccount(fallbackCtx, accountID)
			if err == nil && account != nil {
				return account, nil
			}
			if err := fallbackCtx.Err(); err != nil {
				return nil, err
			}
		}
		if err := s.guardFallback(fallbackCtx); err != nil {
			return nil, err
		}
		account, err := s.accountRepo.GetByID(fallbackCtx, accountID)
		if err == nil && account != nil && s.cache != nil {
			// A successful DB fallback is authoritative until the next scheduler
			// invalidation. Publish it back to the account cache so a Redis miss
			// does not turn every subsequent request for the same account into a
			// full GetByID + proxy/groups hydration query.
			if cacheErr := setSchedulerAccountCacheBestEffort(s.cache, fallbackCtx, account); cacheErr != nil {
				slog.Debug("scheduler account fallback cache write failed", "account_id", accountID, "err", cacheErr)
			} else {
				s.InvalidateAccountLocalCache(account.ID)
			}
		}
		return account, err
	})
	select {
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		account, _ := result.Val.(*Account)
		if account == nil {
			return nil, nil
		}
		cloned := cloneSnapshotAccount(account)
		return &cloned, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// GetAccountSnapshot reads one account from the published scheduler cache
// without invoking the PostgreSQL compatibility fallback.  Normal scheduling
// uses this variant so a Redis/cache miss cannot fan out into per-candidate
// GetByID queries.  Callers that explicitly need durable recovery should use
// GetAccount, whose historical fallback behavior is retained.
func (s *SchedulerSnapshotService) GetAccountSnapshot(ctx context.Context, accountID int64) (*Account, error) {
	return s.getAccountSnapshot(ctx, accountID, false)
}

// getAccountSnapshotReadOnly returns a shallow value copy of the immutable
// cached account snapshot with its pre-warmed modelMappingCache intact and
// zero JSON map cloning. Callers MUST NOT mutate Credentials or Extra maps.
func (s *SchedulerSnapshotService) getAccountSnapshotReadOnly(ctx context.Context, accountID int64) (*Account, error) {
	return s.getAccountSnapshot(ctx, accountID, true)
}

func (s *SchedulerSnapshotService) getAccountSnapshot(ctx context.Context, accountID int64, readOnly bool) (*Account, error) {
	if accountID <= 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil || s.cache == nil {
		return nil, ErrSchedulerCacheNotReady
	}
	materialize := func(account *Account) *Account {
		if account == nil {
			return nil
		}
		if readOnly {
			cp := *account
			return &cp
		}
		cloned := cloneSnapshotAccount(account)
		return &cloned
	}
	ttl := time.Duration(s.accountSnapshotCacheTTL.Load())
	if ttl > 0 {
		now := time.Now()
		if raw, ok := s.accountSnapshotCache.Load(accountID); ok {
			if entry, ok := raw.(*schedulerAccountSnapshotCacheEntry); ok && now.Before(entry.exp) {
				return materialize(&entry.account), nil
			}
		}
		key := strconv.FormatInt(accountID, 10)
		ch := s.accountSnapshotSF.DoChan(key, func() (any, error) {
			nowInner := time.Now()
			if raw, ok := s.accountSnapshotCache.Load(accountID); ok {
				if entry, ok := raw.(*schedulerAccountSnapshotCacheEntry); ok && nowInner.Before(entry.exp) {
					return &entry.account, nil
				}
			}
			genBefore := s.accountSnapshotCacheGen.Load()
			readCtx, cancel := context.WithTimeout(context.Background(), accountSnapshotReadTimeout)
			defer cancel()
			account, err := s.cache.GetAccount(readCtx, accountID)
			if err != nil {
				return nil, err
			}
			if account == nil {
				s.InvalidateAccountLocalCache(accountID)
				return nil, ErrSchedulerCacheNotReady
			}
			stored := cloneSnapshotAccount(account)
			_ = stored.GetModelMapping()
			s.accountSnapshotCacheMu.Lock()
			if s.accountSnapshotCacheGen.Load() == genBefore && time.Duration(s.accountSnapshotCacheTTL.Load()) > 0 {
				s.accountSnapshotCache.Store(accountID, &schedulerAccountSnapshotCacheEntry{
					account: stored,
					exp:     time.Now().Add(ttl),
				})
			}
			s.accountSnapshotCacheMu.Unlock()
			return &stored, nil
		})
		select {
		case res := <-ch:
			if res.Err != nil {
				return nil, res.Err
			}
			account, _ := res.Val.(*Account)
			if account == nil {
				return nil, ErrSchedulerCacheNotReady
			}
			return materialize(account), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	account, err := s.cache.GetAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if account == nil {
		return nil, ErrSchedulerCacheNotReady
	}
	if readOnly {
		// Uncached snapshot adapters may still reuse backing pointers across
		// calls, so only cached immutable entries skip deep cloning; uncached
		// single-account reads fall back to cloneSnapshotAccount.
		cloned := cloneSnapshotAccount(account)
		return &cloned, nil
	}
	// Scheduler cache adapters are allowed to reuse decoded objects internally.
	// Never expose that pointer to request code: rate-limit/credential refresh
	// paths mutate Account and its nested JSON maps, so sharing it would both
	// corrupt the published snapshot and introduce a data race between turns.
	cloned := cloneSnapshotAccount(account)
	return &cloned, nil
}

// getAccountForRequest mirrors listSchedulableAccountsForRequest for single
// account hydration and sticky lookups.
func (s *SchedulerSnapshotService) getAccountForRequest(ctx context.Context, accountID int64) (*Account, error) {
	if schedulerSnapshotOnlyFromContext(ctx) {
		return s.GetAccountSnapshot(ctx, accountID)
	}
	return s.GetAccount(ctx, accountID)
}

// getAccountForRequestReadOnly mirrors getAccountForRequest for read-only
// candidate/sticky/shadow-parent checks without deep-cloning JSON maps.
func (s *SchedulerSnapshotService) getAccountForRequestReadOnly(ctx context.Context, accountID int64) (*Account, error) {
	if schedulerSnapshotOnlyFromContext(ctx) {
		return s.getAccountSnapshotReadOnly(ctx, accountID)
	}
	return s.GetAccount(ctx, accountID)
}

// setSchedulerAccountCacheBestEffort keeps compatibility with read-only or
// partially implemented SchedulerCache adapters used during rolling upgrades.
// A cache seed is an optimization only; a panic or write error must never turn
// a successful DB fallback into a failed account selection.
func setSchedulerAccountCacheBestEffort(cache SchedulerCache, ctx context.Context, account *Account) (err error) {
	if cache == nil || account == nil {
		return nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("scheduler account cache write panic: %v", recovered)
		}
	}()
	return cache.SetAccount(ctx, account)
}

// GetGroupByID 获取分组信息（供调度器使用）
func (s *SchedulerSnapshotService) GetGroupByID(ctx context.Context, groupID int64) (*Group, error) {
	if s == nil || s.groupRepo == nil {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.groupRepo.GetByID(ctx, groupID)
}

// GetGroupByIDLite 获取分组配置但不加载账号计数聚合。
// 利润门只需要平台、倍率、利润与高峰字段，GetByID 附带的那条账号计数聚合
// 查询纯属浪费——composite / 模型路由 / fallback 每次装门都要付一次，WS 更是
// 每个 turn 一次，且发生在「是否启用利润控制」判定之前。
func (s *SchedulerSnapshotService) GetGroupByIDLite(ctx context.Context, groupID int64) (*Group, error) {
	if s == nil || groupID <= 0 {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if cached, ok := s.loadCachedGroup(groupID); ok {
		if time.Now().Before(cached.expiresAt) {
			return cloneSchedulerGroup(cached.group), nil
		}
		if schedulerSnapshotOnlyFromContext(ctx) {
			// Keep the last known routing policy while a background refresh picks
			// up the outbox change/TTL expiry.
			s.refreshGroupCacheAsync(groupID)
			return cloneSchedulerGroup(cached.group), nil
		}
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		// A cold snapshot is a startup/readiness condition, not a reason to
		// synchronously scan PostgreSQL from a model request.  Kick off one
		// coalesced control-plane refresh so a process that restarted with warm
		// account buckets but an empty local group-policy cache can recover
		// without waiting for a new outbox event.
		s.refreshGroupCacheAsync(groupID)
		return nil, ErrSchedulerCacheNotReady
	}
	if s.groupRepo == nil {
		return nil, nil
	}
	value, err, _ := s.groupSF.Do(strconv.FormatInt(groupID, 10), func() (any, error) {
		group, loadErr := s.groupRepo.GetByIDLite(ctx, groupID)
		if loadErr != nil {
			return nil, loadErr
		}
		s.storeCachedGroup(group)
		return group, nil
	})
	if err != nil {
		return nil, err
	}
	group, _ := value.(*Group)
	return cloneSchedulerGroup(group), nil
}

func (s *SchedulerSnapshotService) loadCachedGroup(groupID int64) (schedulerGroupCacheEntry, bool) {
	s.groupCacheMu.RLock()
	entry, ok := s.groupCache[groupID]
	s.groupCacheMu.RUnlock()
	return entry, ok && entry.group != nil
}

func (s *SchedulerSnapshotService) storeCachedGroup(group *Group) {
	s.storeCachedGroupWithMode(group, false)
}

// seedCachedGroup publishes a request-authenticated group only when it is
// newer than the existing control-plane entry (or when no entry exists). It
// intentionally does not extend an existing entry's TTL on every request;
// otherwise a busy tenant could keep an out-of-date group policy alive
// forever, defeating outbox/TTL refresh.
func (s *SchedulerSnapshotService) seedCachedGroup(group *Group) {
	s.storeCachedGroupWithMode(group, true)
}

func (s *SchedulerSnapshotService) storeCachedGroupWithMode(group *Group, seedOnly bool) {
	if s == nil || group == nil || group.ID <= 0 {
		return
	}
	copy := cloneSchedulerGroup(group)
	s.groupCacheMu.Lock()
	if s.groupCache == nil {
		s.groupCache = make(map[int64]schedulerGroupCacheEntry)
	}
	if seedOnly {
		if existing, ok := s.groupCache[group.ID]; ok && existing.group != nil {
			// UpdatedAt is the authoritative version when available. For legacy
			// zero timestamps, retain the first seed until it expires rather than
			// extending it on every request.
			if !group.UpdatedAt.IsZero() && !existing.group.UpdatedAt.IsZero() && !group.UpdatedAt.After(existing.group.UpdatedAt) {
				s.groupCacheMu.Unlock()
				return
			}
			if group.UpdatedAt.IsZero() && existing.expiresAt.After(time.Now()) {
				s.groupCacheMu.Unlock()
				return
			}
		}
	}
	s.groupCache[group.ID] = schedulerGroupCacheEntry{group: copy, expiresAt: time.Now().Add(schedulerGroupCacheTTL)}
	s.groupCacheMu.Unlock()
	s.clearGroupRefreshBackoff(group.ID)
}

func (s *SchedulerSnapshotService) deleteCachedGroup(groupID int64) {
	if s == nil || groupID <= 0 {
		return
	}
	s.groupCacheMu.Lock()
	delete(s.groupCache, groupID)
	s.groupCacheMu.Unlock()
}

func (s *SchedulerSnapshotService) refreshGroupCacheAsync(groupID int64) {
	if s == nil || s.groupRepo == nil || groupID <= 0 {
		return
	}
	if !s.groupRefreshRetryAllowed(groupID, time.Now()) {
		return
	}
	key := strconv.FormatInt(groupID, 10)
	// DoChan launches the refresh without making the request wait. The
	// per-group singleflight key prevents a burst of stale reads from creating
	// one database query per request.
	s.groupRefreshSF.DoChan(key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		group, err := s.groupRepo.GetByIDLite(ctx, groupID)
		if err != nil {
			if errors.Is(err, ErrGroupNotFound) {
				s.deleteCachedGroup(groupID)
			}
			s.recordGroupRefreshFailure(groupID)
			return nil, err
		}
		if group == nil {
			s.recordGroupRefreshFailure(groupID)
			return nil, ErrGroupNotFound
		}
		s.storeCachedGroup(group)
		return nil, nil
	})
}

func (s *SchedulerSnapshotService) groupRefreshRetryAllowed(groupID int64, now time.Time) bool {
	if s == nil || groupID <= 0 {
		return false
	}
	s.groupRefreshStateMu.Lock()
	defer s.groupRefreshStateMu.Unlock()
	if s.groupRefreshState == nil {
		s.groupRefreshState = make(map[int64]schedulerGroupRefreshState)
	}
	state, ok := s.groupRefreshState[groupID]
	return !ok || state.nextTry.IsZero() || !now.Before(state.nextTry)
}

func (s *SchedulerSnapshotService) recordGroupRefreshFailure(groupID int64) {
	if s == nil || groupID <= 0 {
		return
	}
	now := time.Now()
	s.groupRefreshStateMu.Lock()
	defer s.groupRefreshStateMu.Unlock()
	if s.groupRefreshState == nil {
		s.groupRefreshState = make(map[int64]schedulerGroupRefreshState)
	}
	state := s.groupRefreshState[groupID]
	state.failures++
	delay := schedulerGroupRefreshRetryBase
	for i := 1; i < state.failures && delay < schedulerGroupRefreshRetryMax; i++ {
		delay *= 2
		if delay >= schedulerGroupRefreshRetryMax {
			delay = schedulerGroupRefreshRetryMax
			break
		}
	}
	state.nextTry = now.Add(delay)
	s.groupRefreshState[groupID] = state
}

func (s *SchedulerSnapshotService) clearGroupRefreshBackoff(groupID int64) {
	if s == nil || groupID <= 0 {
		return
	}
	s.groupRefreshStateMu.Lock()
	if s.groupRefreshState != nil {
		delete(s.groupRefreshState, groupID)
	}
	s.groupRefreshStateMu.Unlock()
}

func cloneSchedulerGroup(group *Group) *Group {
	if group == nil {
		return nil
	}
	cp := *group
	cp.DailyLimitUSD = cloneGroupValuePointer(group.DailyLimitUSD)
	cp.WeeklyLimitUSD = cloneGroupValuePointer(group.WeeklyLimitUSD)
	cp.MonthlyLimitUSD = cloneGroupValuePointer(group.MonthlyLimitUSD)
	cp.ImagePrice1K = cloneGroupValuePointer(group.ImagePrice1K)
	cp.ImagePrice2K = cloneGroupValuePointer(group.ImagePrice2K)
	cp.ImagePrice4K = cloneGroupValuePointer(group.ImagePrice4K)
	cp.VideoPrice480P = cloneGroupValuePointer(group.VideoPrice480P)
	cp.VideoPrice720P = cloneGroupValuePointer(group.VideoPrice720P)
	cp.VideoPrice1080P = cloneGroupValuePointer(group.VideoPrice1080P)
	cp.WebSearchPricePerCall = cloneGroupValuePointer(group.WebSearchPricePerCall)
	cp.SearchPricePer1k = cloneGroupValuePointer(group.SearchPricePer1k)
	cp.FetchPricePer1k = cloneGroupValuePointer(group.FetchPricePer1k)
	cp.OCRPricePer1kPages = cloneGroupValuePointer(group.OCRPricePer1kPages)
	cp.GrokModerationRefusalPrice = cloneGroupValuePointer(group.GrokModerationRefusalPrice)
	cp.AudioRealtimePricePerMin = cloneGroupValuePointer(group.AudioRealtimePricePerMin)
	cp.AudioTTSPricePerMillionChars = cloneGroupValuePointer(group.AudioTTSPricePerMillionChars)
	cp.AudioSTTPricePerHour = cloneGroupValuePointer(group.AudioSTTPricePerHour)
	cp.FallbackGroupID = cloneGroupValuePointer(group.FallbackGroupID)
	cp.FallbackGroupIDOnInvalidRequest = cloneGroupValuePointer(group.FallbackGroupIDOnInvalidRequest)
	cp.ModelRouting = cloneGroupModelRouting(group.ModelRouting)
	cp.VideoModelPrices = cloneGroupVideoModelPrices(group.VideoModelPrices)
	cp.SupportedModelScopes = append([]string(nil), group.SupportedModelScopes...)
	if group.ModelPricing != nil {
		cp.ModelPricing = make([]ChannelModelPricing, len(group.ModelPricing))
		for i := range group.ModelPricing {
			// Group policy snapshots are published once and then read concurrently
			// by request goroutines. Clone nested model/interval/time-pricing slices
			// as well as the outer slice so a later admin update or caller mutation
			// cannot race with a hot-path pricing lookup.
			cp.ModelPricing[i] = group.ModelPricing[i].Clone()
		}
	}
	cp.ReasoningEffortMappings = append([]ReasoningEffortMapping(nil), group.ReasoningEffortMappings...)
	cp.AccountGroups = append([]AccountGroup(nil), group.AccountGroups...)
	cp.MessagesDispatchModelConfig = cloneGroupMessagesDispatchModelConfig(group.MessagesDispatchModelConfig)
	cp.ModelAllowlist.Models = append([]string(nil), group.ModelAllowlist.Models...)
	cp.SubsiteDisabledModels = append([]string(nil), group.SubsiteDisabledModels...)
	return &cp
}

// UpdateAccountInCache 立即更新 Redis 中单个账号的数据（用于模型限流后立即生效）
func (s *SchedulerSnapshotService) UpdateAccountInCache(ctx context.Context, account *Account) error {
	if s.cache == nil || account == nil {
		return nil
	}
	err := s.cache.SetAccount(ctx, account)
	if err == nil {
		s.InvalidateAccountLocalCache(account.ID)
		s.invalidateSnapshotDecodeCache()
	}
	return err
}

func (s *SchedulerSnapshotService) runInitialRebuild() {
	if s.cache == nil {
		return
	}
	_ = s.coalesceFullRebuild(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.rebuildFullSnapshot(ctx, "startup"); err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] rebuild startup failed: %v", err)
			return err
		}
		return nil
	})
}

func (s *SchedulerSnapshotService) runOutboxWorker(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	s.pollOutbox()
	for {
		select {
		case <-ticker.C:
			s.pollOutbox()
		case <-s.stopCh:
			return
		}
	}
}

func (s *SchedulerSnapshotService) runFullRebuildWorker(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if err := s.triggerFullRebuild("interval"); err != nil {
				logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] full rebuild failed: %v", err)
			}
		case <-s.stopCh:
			return
		}
	}
}

func (s *SchedulerSnapshotService) pollOutbox() {
	if s.outboxRepo == nil || s.cache == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	watermark, err := s.cache.GetOutboxWatermark(ctx)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox watermark read failed: %v", err)
		return
	}

	events, err := s.outboxRepo.ListAfterAndReleaseDedup(ctx, watermark, 200)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox poll failed: %v", err)
		return
	}
	if len(events) == 0 {
		// The outbox query itself proves there is no event after the watermark.
		// Clear degraded/retry state without adding two more repository queries to
		// the healthy one-second poll path.
		s.clearOutboxDegradedEpisode()
		return
	}

	seen := make(map[batchSeenKey]struct{})
	for _, event := range events {
		eventCtx, cancel := context.WithTimeout(context.Background(), outboxEventTimeout)
		err := s.handleOutboxEvent(eventCtx, event, seen)
		cancel()
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox handle failed: id=%d type=%s err=%v", event.ID, event.EventType, err)
			return
		}
	}

	lastID := events[len(events)-1].ID
	var wmErr error
	for i := range 3 {
		wmCtx, wmCancel := context.WithTimeout(context.Background(), 5*time.Second)
		wmErr = s.cache.SetOutboxWatermark(wmCtx, lastID)
		wmCancel()
		if wmErr == nil {
			break
		}
		if i < 2 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if wmErr != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox watermark write failed: %v", wmErr)
		return
	}
	s.cleanupConsumedOutbox(lastID)

	// 只有 watermark 成功推进后，当前批次才算已消费。延迟必须按下一条待消费事件计算，
	// 否则本批次处理越慢，越容易误触发一次更慢的全量重建，形成正反馈。
	lagCtx, lagCancel := context.WithTimeout(context.Background(), 5*time.Second)
	s.checkOutboxLag(lagCtx, lastID)
	lagCancel()
}

func (s *SchedulerSnapshotService) cleanupConsumedOutbox(watermark int64) {
	if s == nil || s.outboxRepo == nil || watermark <= 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	lease, acquired, err := s.outboxRepo.TryAcquireCleanupLock(ctx)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox cleanup lock failed: %v", err)
		return
	}
	if !acquired {
		return
	}
	defer lease.Release()

	for {
		deleted, err := s.outboxRepo.DeleteConsumedUpTo(ctx, watermark, schedulerOutboxCleanupBatch)
		if err != nil {
			logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox cleanup failed: watermark=%d err=%v", watermark, err)
			return
		}
		if deleted == 0 || deleted < schedulerOutboxCleanupBatch {
			return
		}
	}
}

func (s *SchedulerSnapshotService) handleOutboxEvent(ctx context.Context, event SchedulerOutboxEvent, seen map[batchSeenKey]struct{}) error {
	switch event.EventType {
	case SchedulerOutboxEventAccountLastUsed:
		return s.handleLastUsedEvent(ctx, event.Payload)
	case SchedulerOutboxEventAccountBulkChanged:
		return s.handleBulkAccountEvent(ctx, event.Payload, seen)
	case SchedulerOutboxEventAccountGroupsChanged:
		return s.handleAccountEvent(ctx, event.AccountID, event.Payload, seen)
	case SchedulerOutboxEventAccountChanged:
		return s.handleAccountEvent(ctx, event.AccountID, event.Payload, seen)
	case SchedulerOutboxEventGroupChanged:
		return s.handleGroupEvent(ctx, event.GroupID, seen)
	case SchedulerOutboxEventFullRebuild:
		return s.triggerFullRebuild("outbox")
	default:
		return nil
	}
}

func (s *SchedulerSnapshotService) handleLastUsedEvent(ctx context.Context, payload map[string]any) error {
	if s.cache == nil || payload == nil {
		return nil
	}
	raw, ok := payload["last_used"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	updates := make(map[int64]time.Time, len(raw))
	for key, value := range raw {
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		sec, ok := toInt64(value)
		if !ok || sec <= 0 {
			continue
		}
		updates[id] = time.Unix(sec, 0)
	}
	if len(updates) == 0 {
		return nil
	}
	err := s.cache.UpdateLastUsed(ctx, updates)
	if err == nil {
		// GetSnapshot overlays the side-key values onto decoded accounts.  Drop
		// local entries after a successful update to preserve ordering semantics.
		s.invalidateSnapshotDecodeCache()
	}
	return err
}

func (s *SchedulerSnapshotService) handleBulkAccountEvent(ctx context.Context, payload map[string]any, seen map[batchSeenKey]struct{}) error {
	if payload == nil {
		return nil
	}
	if s.accountRepo == nil {
		return nil
	}

	rawIDs := parseInt64Slice(payload["account_ids"])
	if len(rawIDs) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(rawIDs))
	seenIDs := make(map[int64]struct{}, len(rawIDs))
	for _, id := range rawIDs {
		if id <= 0 {
			continue
		}
		if _, exists := seenIDs[id]; exists {
			continue
		}
		seenIDs[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}
	// Account metadata is embedded in every bucket snapshot that contains the
	// account.  Invalidate decoded entries before applying the event so a
	// concurrent request cannot reuse an old account struct after publication.
	s.invalidateSnapshotDecodeCache()

	preloadGroupIDs := parseInt64Slice(payload["group_ids"])
	accounts, err := s.accountRepo.GetByIDs(ctx, ids)
	if err != nil {
		return err
	}

	found := make(map[int64]struct{}, len(accounts))
	rebuildGroupSet := make(map[int64]struct{}, len(preloadGroupIDs))
	for _, gid := range preloadGroupIDs {
		if gid > 0 {
			rebuildGroupSet[gid] = struct{}{}
		}
	}

	for _, account := range accounts {
		if account == nil || account.ID <= 0 {
			continue
		}
		found[account.ID] = struct{}{}
		if s.cache != nil {
			if err := s.cache.SetAccount(ctx, account); err != nil {
				return err
			}
			s.InvalidateAccountLocalCache(account.ID)
		}
		for _, gid := range account.GroupIDs {
			if gid > 0 {
				rebuildGroupSet[gid] = struct{}{}
			}
		}
	}

	allAccountsFound := true
	for _, id := range ids {
		if _, ok := found[id]; ok {
			continue
		}
		allAccountsFound = false
		if s.cache != nil {
			if err := s.cache.DeleteAccount(ctx, id); err != nil {
				return err
			}
			s.InvalidateAccountLocalCache(id)
		}
	}

	rebuildGroupIDs := make([]int64, 0, len(rebuildGroupSet))
	for gid := range rebuildGroupSet {
		rebuildGroupIDs = append(rebuildGroupIDs, gid)
	}

	// 缺失账户无法确定原平台，保留全平台重建以避免遗留旧快照。
	if !allAccountsFound {
		return s.rebuildByGroupIDs(ctx, rebuildGroupIDs, "account_bulk_change", seen)
	}

	platformGroupSets := make(map[string]map[int64]struct{}, len(accounts))
	addPlatformGroups := func(platform string, groupIDs []int64) {
		groupSet := platformGroupSets[platform]
		if groupSet == nil {
			groupSet = make(map[int64]struct{}, len(groupIDs))
			platformGroupSets[platform] = groupSet
		}
		for _, groupID := range groupIDs {
			groupSet[groupID] = struct{}{}
		}
	}
	for _, account := range accounts {
		if account == nil || account.ID <= 0 {
			continue
		}
		accountGroupIDs := s.normalizeGroupIDs(account.GroupIDs)
		switch account.Platform {
		case PlatformAnthropic, PlatformGemini, PlatformOpenAI, PlatformGrok, PlatformKimi, PlatformZhipu, PlatformDeepseek, PlatformMiniMax, PlatformCline, PlatformCommandCode, PlatformTypeSafe:
			addPlatformGroups(account.Platform, accountGroupIDs)
		case PlatformAntigravity:
			// 批量更新可能刚关闭 mixed_scheduling，仍需清理两个兼容平台的旧快照。
			addPlatformGroups(PlatformAntigravity, accountGroupIDs)
			addPlatformGroups(PlatformAnthropic, accountGroupIDs)
			addPlatformGroups(PlatformGemini, accountGroupIDs)
		default:
			return s.rebuildByGroupIDs(ctx, rebuildGroupIDs, "account_bulk_change", seen)
		}
	}

	// payload 携带更新前的组；只扩散到本事件实际涉及的平台，避免平台间交叉重建。
	if len(preloadGroupIDs) > 0 {
		preloadGroupIDs = s.normalizeGroupIDs(preloadGroupIDs)
		for platform := range platformGroupSets {
			addPlatformGroups(platform, preloadGroupIDs)
		}
	}

	bucketCapacity := 0
	for _, groupSet := range platformGroupSets {
		bucketCapacity += len(groupSet) * 3
	}
	buckets := make([]SchedulerBucket, 0, bucketCapacity)
	for _, platform := range schedulerSnapshotPlatforms() {
		groupSet, ok := platformGroupSets[platform]
		if !ok {
			continue
		}
		platformGroupIDs := make([]int64, 0, len(groupSet))
		for groupID := range groupSet {
			platformGroupIDs = append(platformGroupIDs, groupID)
		}
		sort.Slice(platformGroupIDs, func(i, j int) bool { return platformGroupIDs[i] < platformGroupIDs[j] })
		buckets = append(buckets, s.bucketsForPlatform(platform, platformGroupIDs, seen)...)
	}
	return s.rebuildBuckets(ctx, buckets, "account_bulk_change")
}

func (s *SchedulerSnapshotService) handleAccountEvent(ctx context.Context, accountID *int64, payload map[string]any, seen map[batchSeenKey]struct{}) error {
	if accountID == nil || *accountID <= 0 {
		return nil
	}
	if s.accountRepo == nil {
		return nil
	}
	// Evict only the affected account from local L1 cache instead of flushing
	// every account and every bucket across the entire instance.
	s.InvalidateAccountLocalCache(*accountID)

	var payloadGroupIDs []int64
	if payload != nil {
		payloadGroupIDs = parseInt64Slice(payload["group_ids"])
	}

	account, err := s.accountRepo.GetByID(ctx, *accountID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			if s.cache != nil {
				if err := s.cache.DeleteAccount(ctx, *accountID); err != nil {
					return err
				}
				s.InvalidateAccountLocalCache(*accountID)
			}
			if len(payloadGroupIDs) > 0 {
				platforms := schedulerSnapshotPlatforms()
				s.invalidateSnapshotDecodeCacheForTargets(platforms[:], payloadGroupIDs, true)
			} else {
				// Deleted account with no group_ids hint: fall back to clearing
				// decoded bucket snapshots while preserving unrelated account L1 entries.
				s.invalidateSnapshotDecodeCacheBucketsOnly()
			}
			return s.rebuildByGroupIDs(ctx, payloadGroupIDs, "account_miss", seen)
		}
		return err
	}
	if s.cache != nil {
		if err := s.cache.SetAccount(ctx, account); err != nil {
			return err
		}
		s.InvalidateAccountLocalCache(account.ID)
	}
	groupIDs := mergeUniquePositiveGroupIDs(payloadGroupIDs, account.GroupIDs)
	if platforms, ok := schedulerAffectedPlatformsForAccount(account.Platform); ok {
		s.invalidateSnapshotDecodeCacheForTargets(platforms, groupIDs, true)
	} else {
		s.invalidateSnapshotDecodeCacheBucketsOnly()
	}
	return s.rebuildByAccount(ctx, account, groupIDs, "account_change", seen)
}

func (s *SchedulerSnapshotService) handleGroupEvent(ctx context.Context, groupID *int64, seen map[batchSeenKey]struct{}) error {
	if groupID == nil || *groupID <= 0 || s.isRunModeSimple() {
		return nil
	}
	if seen != nil {
		if _, ok := seen[batchSeenKey{groupID: *groupID, lifecycle: true}]; ok {
			return nil
		}
	}
	return s.reconcileGroupLifecycle(ctx, *groupID, seen)
}

func (s *SchedulerSnapshotService) reconcileGroupLifecycle(ctx context.Context, groupID int64, seen map[batchSeenKey]struct{}) error {
	plan, err := s.prepareGroupLifecycle(ctx, groupID, nil)
	if err != nil {
		return err
	}
	if plan.active {
		queries := newSchedulerAccountQueryCache(plan.tasks)
		for _, task := range plan.tasks {
			if err := s.rebuildBucketWithTokenPolicyAndQueryCache(ctx, task, "group_change", true, queries); err != nil {
				return err
			}
		}
	}
	markGroupLifecycleSeen(seen, groupID)
	return nil
}

// 生命周期决策必须在所有者安全的租约内读取 fresh 且完整的分组权威状态。
// active 仅 Reopen canonical bucket；missing/inactive 同时 Retire canonical 与已登记历史 bucket；
// group event 路径只有在权威决策和后续重建全部成功后才会标记 seen。
func (s *SchedulerSnapshotService) prepareGroupLifecycle(ctx context.Context, groupID int64, knownHistorical []SchedulerBucket) (plan schedulerGroupLifecyclePlan, retErr error) {
	if groupID <= 0 || s.isRunModeSimple() {
		return schedulerGroupLifecyclePlan{}, nil
	}
	// Group lifecycle changes retire/reopen buckets and may rebuild their
	// membership. Drop decoded local snapshots before touching Redis so a
	// concurrent request cannot reuse members from the previous lifecycle while
	// the authoritative state is being changed.
	s.invalidateSnapshotDecodeCache()
	if s.cache == nil || s.groupRepo == nil {
		return schedulerGroupLifecyclePlan{}, ErrSchedulerCacheNotReady
	}

	lifecycleCtx, cancel := context.WithTimeout(ctx, schedulerGroupLifecycleTimeout)
	defer cancel()
	lease, acquired, err := s.cache.TryAcquireGroupLifecycleLease(lifecycleCtx, groupID, schedulerGroupLifecycleLeaseTTL)
	if err != nil {
		return schedulerGroupLifecyclePlan{}, err
	}
	if !acquired {
		return schedulerGroupLifecyclePlan{}, fmt.Errorf("%w: group=%d", ErrSchedulerGroupLifecycleLeaseBusy, groupID)
	}
	leaseHeld := true
	defer func() {
		if leaseHeld {
			retErr = errors.Join(retErr, s.releaseGroupLifecycleLease(lease))
		}
	}()

	group, err := s.groupRepo.GetByIDLite(lifecycleCtx, groupID)
	missing := errors.Is(err, ErrGroupNotFound)
	if err != nil && !missing {
		return schedulerGroupLifecyclePlan{}, err
	}
	if err == nil && (group == nil || group.ID != groupID || !group.Hydrated) {
		return schedulerGroupLifecyclePlan{}, fmt.Errorf("untrusted scheduler group lifecycle state: group=%d", groupID)
	}
	if missing {
		s.deleteCachedGroup(groupID)
	} else {
		s.storeCachedGroup(group)
	}

	plan = schedulerGroupLifecyclePlan{active: !missing && group.IsActive()}
	if plan.active {
		buckets := schedulerBucketsForGroup(groupID)
		plan.tasks = make([]schedulerBucketWriteTask, 0, len(buckets))
		for _, bucket := range buckets {
			token, err := s.cache.ReopenBucket(lifecycleCtx, bucket)
			if err != nil {
				return schedulerGroupLifecyclePlan{}, err
			}
			// Reopen changes the authoritative bucket generation before the
			// subsequent rebuild publishes a new snapshot. Invalidate this bucket
			// now so a request racing the rebuild cannot reuse a pre-retirement
			// decoded entry.
			s.bumpSnapshotGeneration(bucket)
			plan.tasks = append(plan.tasks, schedulerBucketWriteTask{bucket: bucket, token: token})
		}
	} else {
		registered := knownHistorical
		if registered == nil {
			registered, err = s.cache.ListBuckets(lifecycleCtx)
			if err != nil {
				return schedulerGroupLifecyclePlan{}, err
			}
		}
		buckets := schedulerBucketsForGroup(groupID)
		for _, bucket := range registered {
			if bucket.GroupID == groupID {
				buckets = append(buckets, bucket)
			}
		}
		for _, bucket := range dedupeBuckets(buckets) {
			if err := s.cache.RetireBucket(lifecycleCtx, bucket); err != nil {
				return schedulerGroupLifecyclePlan{}, err
			}
			// Retired buckets are not rebuilt. Bump the local generation after the
			// successful fenced mutation so cached account membership cannot remain
			// visible until the decode TTL expires.
			s.bumpSnapshotGeneration(bucket)
		}
	}

	releaseErr := s.releaseGroupLifecycleLease(lease)
	leaseHeld = false
	if releaseErr != nil {
		return schedulerGroupLifecyclePlan{}, releaseErr
	}
	return plan, nil
}

func (s *SchedulerSnapshotService) releaseGroupLifecycleLease(lease SchedulerGroupLifecycleLease) error {
	// 请求取消后仍需尝试释放自己的租约，因此使用独立且有界的后台上下文。
	releaseCtx, cancel := context.WithTimeout(context.Background(), schedulerGroupLifecycleReleaseTimeout)
	defer cancel()
	return s.cache.ReleaseGroupLifecycleLease(releaseCtx, lease)
}

func markGroupLifecycleSeen(seen map[batchSeenKey]struct{}, groupID int64) {
	if seen == nil {
		return
	}
	seen[batchSeenKey{groupID: groupID, lifecycle: true}] = struct{}{}
	for _, platform := range schedulerSnapshotPlatforms() {
		seen[batchSeenKey{groupID: groupID, platform: platform}] = struct{}{}
	}
}

func (s *SchedulerSnapshotService) rebuildByAccount(ctx context.Context, account *Account, groupIDs []int64, reason string, seen map[batchSeenKey]struct{}) error {
	if account == nil {
		return nil
	}
	groupIDs = s.normalizeGroupIDs(groupIDs)
	if len(groupIDs) == 0 {
		return nil
	}

	buckets := s.bucketsForPlatform(account.Platform, groupIDs, seen)
	if account.Platform == PlatformAntigravity && account.IsMixedSchedulingEnabled() {
		buckets = append(buckets, s.bucketsForPlatform(PlatformAnthropic, groupIDs, seen)...)
		buckets = append(buckets, s.bucketsForPlatform(PlatformGemini, groupIDs, seen)...)
	}
	return s.rebuildBuckets(ctx, buckets, reason)
}

func schedulerSnapshotPlatforms() [12]string {
	return [12]string{PlatformAnthropic, PlatformGemini, PlatformOpenAI, PlatformAntigravity, PlatformGrok, PlatformKimi, PlatformZhipu, PlatformDeepseek, PlatformMiniMax, PlatformCline, PlatformCommandCode, PlatformTypeSafe}
}

// 生命周期辅助函数有意排除 group0；full rebuild 构造 group0 canonical 集时必须显式调用 canonical helper。
func schedulerBucketsForGroup(groupID int64) []SchedulerBucket {
	if groupID <= 0 {
		return nil
	}
	return schedulerCanonicalBuckets(groupID)
}

func schedulerCanonicalBucketCount() int {
	count := 0
	for _, platform := range schedulerSnapshotPlatforms() {
		count += 2
		if platform == PlatformAnthropic || platform == PlatformGemini {
			count++
		}
	}
	return count
}

func schedulerCanonicalBuckets(groupID int64) []SchedulerBucket {
	platforms := schedulerSnapshotPlatforms()
	buckets := make([]SchedulerBucket, 0, len(platforms)*2+2)
	for _, platform := range platforms {
		buckets = append(buckets,
			SchedulerBucket{GroupID: groupID, Platform: platform, Mode: SchedulerModeSingle},
			SchedulerBucket{GroupID: groupID, Platform: platform, Mode: SchedulerModeForced},
		)
		if platform == PlatformAnthropic || platform == PlatformGemini {
			buckets = append(buckets, SchedulerBucket{GroupID: groupID, Platform: platform, Mode: SchedulerModeMixed})
		}
	}
	return buckets
}

func (s *SchedulerSnapshotService) rebuildByGroupIDs(ctx context.Context, groupIDs []int64, reason string, seen map[batchSeenKey]struct{}) error {
	groupIDs = s.normalizeGroupIDs(groupIDs)
	if len(groupIDs) == 0 {
		return nil
	}
	buckets := make([]SchedulerBucket, 0, len(groupIDs)*schedulerCanonicalBucketCount())
	for _, platform := range schedulerSnapshotPlatforms() {
		buckets = append(buckets, s.bucketsForPlatform(platform, groupIDs, seen)...)
	}
	return s.rebuildBuckets(ctx, buckets, reason)
}

func (s *SchedulerSnapshotService) bucketsForPlatform(platform string, groupIDs []int64, seen map[batchSeenKey]struct{}) []SchedulerBucket {
	if platform == "" {
		return nil
	}
	buckets := make([]SchedulerBucket, 0, len(groupIDs)*3)
	for _, gid := range groupIDs {
		// Within a single poll batch, skip (groupID, platform) pairs that were
		// already rebuilt. The first rebuild loads fresh DB data for all accounts
		// in the group, so subsequent rebuilds for the same group+platform within
		// the same batch are redundant.
		if seen != nil {
			key := batchSeenKey{groupID: gid, platform: platform}
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
		}
		buckets = append(buckets, SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeSingle})
		buckets = append(buckets, SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeForced})
		if platform == PlatformAnthropic || platform == PlatformGemini {
			buckets = append(buckets, SchedulerBucket{GroupID: gid, Platform: platform, Mode: SchedulerModeMixed})
		}
	}
	return buckets
}

func (s *SchedulerSnapshotService) rebuildBuckets(ctx context.Context, buckets []SchedulerBucket, reason string) error {
	tasks, firstErr := s.prepareBucketWriteTasks(ctx, buckets)
	queries := newSchedulerAccountQueryCache(tasks)
	if err := s.rebuildPreparedBucketTasks(ctx, tasks, reason, false, queries); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (s *SchedulerSnapshotService) prepareBucketWriteTasks(ctx context.Context, buckets []SchedulerBucket) ([]schedulerBucketWriteTask, error) {
	if s.cache == nil {
		return nil, ErrSchedulerCacheNotReady
	}
	tasks := make([]schedulerBucketWriteTask, 0, len(buckets))
	var firstErr error
	for _, bucket := range buckets {
		token, err := s.cache.CaptureBucketWriteToken(ctx, bucket)
		if err != nil {
			if errors.Is(err, ErrSchedulerBucketRetired) || errors.Is(err, ErrSchedulerBucketWriteFenced) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		tasks = append(tasks, schedulerBucketWriteTask{bucket: bucket, token: token})
	}
	return tasks, firstErr
}

func (s *SchedulerSnapshotService) rebuildPreparedBucketTasks(
	ctx context.Context,
	tasks []schedulerBucketWriteTask,
	reason string,
	strict bool,
	queries *schedulerAccountQueryCache,
) error {
	var firstErr error
	for _, task := range tasks {
		if err := s.rebuildBucketWithTokenPolicyAndQueryCache(ctx, task, reason, strict, queries); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *SchedulerSnapshotService) rebuildBucketWithTokenPolicyAndQueryCache(
	ctx context.Context,
	task schedulerBucketWriteTask,
	reason string,
	strict bool,
	queries *schedulerAccountQueryCache,
) error {
	if queries != nil {
		defer queries.release(task.bucket)
	}
	if s.cache == nil {
		return ErrSchedulerCacheNotReady
	}
	bucket := task.bucket
	ok, err := s.cache.TryLockBucket(ctx, bucket, 30*time.Second)
	if err != nil {
		return err
	}
	if !ok {
		if strict {
			return fmt.Errorf("%w: bucket=%s", ErrSchedulerBucketRebuildBusy, bucket.String())
		}
		return nil
	}
	defer func() {
		_ = s.cache.UnlockBucket(ctx, bucket)
	}()

	rebuildCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	accounts, err := s.loadAccountsForRebuild(rebuildCtx, bucket, queries)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] rebuild failed: bucket=%s reason=%s err=%v", bucket.String(), reason, err)
		return err
	}
	if err := s.setRebuildSnapshot(rebuildCtx, task, accounts, queries); err != nil {
		if errors.Is(err, ErrSchedulerBucketRetired) || errors.Is(err, ErrSchedulerBucketWriteFenced) {
			slog.Debug("[Scheduler] rebuild fenced", "bucket", bucket.String(), "reason", reason)
			if strict {
				return err
			}
			return nil
		}
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] rebuild cache failed: bucket=%s reason=%s err=%v", bucket.String(), reason, err)
		return err
	}
	slog.Debug("[Scheduler] rebuild ok", "bucket", bucket.String(), "reason", reason, "size", len(accounts))
	return nil
}

func (s *SchedulerSnapshotService) setRebuildSnapshot(
	ctx context.Context,
	task schedulerBucketWriteTask,
	accounts []Account,
	queries *schedulerAccountQueryCache,
) error {
	writer, ok := s.cache.(schedulerSnapshotAccountIDWriter)
	key, reusable := schedulerAccountQueryKeyForBucket(task.bucket)
	if !ok || queries == nil || !reusable {
		return s.publishSnapshot(ctx, task.bucket, task.token, accounts)
	}

	if accountIDs, exists := queries.snapshotAccountIDs[key]; exists {
		if err := writer.SetSnapshotByAccountIDs(ctx, task.bucket, task.token, accountIDs); err != nil {
			return err
		}
		s.bumpSnapshotGeneration(task.bucket)
		s.storeDecodedSnapshot(task.bucket, accounts)
		return nil
	}
	if queries.remaining[key] <= 1 {
		return s.publishSnapshot(ctx, task.bucket, task.token, accounts)
	}

	accountIDs, err := writer.SetSnapshotAndReturnAccountIDs(ctx, task.bucket, task.token, accounts)
	if err != nil {
		return err
	}
	if queries.remaining[key] > 1 {
		// 必须保存实际成功编码并写入的有序 ID，不能从原账号切片重新推导；
		// 否则不可编码账号会只出现在后续桶中，破坏两个快照的成员一致性。
		// 返回切片由当前批次独占，直接接管可避免 10k 账号场景再次复制。
		queries.snapshotAccountIDs[key] = accountIDs
	}
	s.bumpSnapshotGeneration(task.bucket)
	s.storeDecodedSnapshot(task.bucket, accounts)
	return nil
}

func (s *SchedulerSnapshotService) triggerFullRebuild(reason string) error {
	if s.cache == nil {
		return ErrSchedulerCacheNotReady
	}
	return s.coalesceFullRebuild(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return s.rebuildFullSnapshot(ctx, reason)
	})
}

func (s *SchedulerSnapshotService) rebuildFullSnapshot(ctx context.Context, reason string) error {
	if s.cache == nil {
		return ErrSchedulerCacheNotReady
	}

	// 当前模式所需的全局读取必须先成功：桶注册表始终必需，standard 还需活跃分组 ID；
	// 失败时不执行 Capture/Retire/Reopen 或 DB 查询。
	// simple 模式不获取分组生命周期权威；standard 的 stale candidate 仍须在租约内 fresh 确认后才能退休。
	registered, err := s.cache.ListBuckets(ctx)
	if err != nil {
		return err
	}
	registered = dedupeBuckets(registered)

	if s.isRunModeSimple() {
		canonical := schedulerCanonicalBuckets(0)
		captured, err := s.captureFullRebuildCanonicalTasks(ctx, canonical)
		if err != nil {
			return err
		}
		ordinary := appendBucketsExcept(nil, registered, canonical)
		return s.prepareAndRebuildFullSnapshot(ctx, captured, nil, ordinary, reason)
	}

	activeGroupIDs, err := s.listActiveSchedulerGroupIDs(ctx)
	if err != nil {
		return err
	}
	activeGroups := make(map[int64]struct{}, len(activeGroupIDs))
	for _, groupID := range activeGroupIDs {
		activeGroups[groupID] = struct{}{}
	}

	registeredByGroup := make(map[int64][]SchedulerBucket)
	for _, bucket := range registered {
		registeredByGroup[bucket.GroupID] = append(registeredByGroup[bucket.GroupID], bucket)
	}

	groupZeroCanonical := schedulerCanonicalBuckets(0)
	capturedTasks, err := s.captureFullRebuildCanonicalTasks(ctx, groupZeroCanonical)
	if err != nil {
		return err
	}
	ordinaryBuckets := appendBucketsExcept(nil, registeredByGroup[0], groupZeroCanonical)
	for groupID, buckets := range registeredByGroup {
		if groupID < 0 {
			ordinaryBuckets = append(ordinaryBuckets, buckets...)
		}
	}

	reopenedTasks := make([]schedulerBucketWriteTask, 0)
	for _, groupID := range activeGroupIDs {
		canonical := schedulerBucketsForGroup(groupID)
		canonicalTasks, captureErr := s.captureFullRebuildCanonicalTasks(ctx, canonical)
		if captureErr == nil {
			capturedTasks = append(capturedTasks, canonicalTasks...)
			ordinaryBuckets = appendBucketsExcept(ordinaryBuckets, registeredByGroup[groupID], canonical)
			continue
		}
		if !errors.Is(captureErr, ErrSchedulerBucketRetired) && !errors.Is(captureErr, ErrSchedulerBucketWriteFenced) {
			return captureErr
		}

		// A prior full_rebuild event can observe the active state committed for a
		// later group_changed event. Recover here under fresh authority so the
		// earlier event cannot block the outbox watermark before that event runs.
		knownHistorical := registeredByGroup[groupID]
		if knownHistorical == nil {
			knownHistorical = []SchedulerBucket{}
		}
		plan, err := s.prepareGroupLifecycle(ctx, groupID, knownHistorical)
		if err != nil {
			return err
		}
		if plan.active {
			reopenedTasks = append(reopenedTasks, plan.tasks...)
			ordinaryBuckets = appendBucketsExcept(ordinaryBuckets, registeredByGroup[groupID], canonical)
		}
	}

	staleGroupIDs := make([]int64, 0)
	for groupID := range registeredByGroup {
		if groupID <= 0 {
			continue
		}
		if _, active := activeGroups[groupID]; !active {
			staleGroupIDs = append(staleGroupIDs, groupID)
		}
	}
	sort.Slice(staleGroupIDs, func(i, j int) bool { return staleGroupIDs[i] < staleGroupIDs[j] })

	for _, groupID := range staleGroupIDs {
		plan, err := s.prepareGroupLifecycle(ctx, groupID, registeredByGroup[groupID])
		if err != nil {
			return err
		}
		if plan.active {
			reopenedTasks = append(reopenedTasks, plan.tasks...)
			ordinaryBuckets = appendBucketsExcept(ordinaryBuckets, registeredByGroup[groupID], schedulerBucketsForGroup(groupID))
		}
	}

	return s.prepareAndRebuildFullSnapshot(ctx, capturedTasks, reopenedTasks, ordinaryBuckets, reason)
}

func (s *SchedulerSnapshotService) listActiveSchedulerGroupIDs(ctx context.Context) ([]int64, error) {
	if s.groupRepo == nil {
		return nil, ErrSchedulerCacheNotReady
	}

	// 轻量接口一旦实现，其错误直接失败；只有仓储不支持该接口时才回退完整 ListActive。
	var groupIDs []int64
	if lister, ok := s.groupRepo.(schedulerActiveGroupIDLister); ok {
		ids, err := lister.ListActiveIDs(ctx)
		if err != nil {
			return nil, err
		}
		groupIDs = ids
	} else {
		groups, err := s.groupRepo.ListActive(ctx)
		if err != nil {
			return nil, err
		}
		groupIDs = make([]int64, 0, len(groups))
		for _, group := range groups {
			groupIDs = append(groupIDs, group.ID)
		}
	}

	seen := make(map[int64]struct{}, len(groupIDs))
	normalized := make([]int64, 0, len(groupIDs))
	for _, groupID := range groupIDs {
		if groupID <= 0 {
			continue
		}
		if _, ok := seen[groupID]; ok {
			continue
		}
		seen[groupID] = struct{}{}
		normalized = append(normalized, groupID)
	}
	sort.Slice(normalized, func(i, j int) bool { return normalized[i] < normalized[j] })
	return normalized, nil
}

func (s *SchedulerSnapshotService) prepareAndRebuildFullSnapshot(
	ctx context.Context,
	captured []schedulerBucketWriteTask,
	reopened []schedulerBucketWriteTask,
	ordinaryBuckets []SchedulerBucket,
	reason string,
) error {
	// 首个 DB 查询前必须完成全部普通 bucket 的 token 预备；任何预备错误都不会留下部分发布。
	// fresh Reopen task 保持严格锁与 fencing 语义，普通 captured task 继续沿用 lock busy/fence 跳过语义。
	preparedBuckets := make(map[SchedulerBucket]struct{}, len(captured)+len(reopened))
	for _, task := range captured {
		preparedBuckets[task.bucket] = struct{}{}
	}
	for _, task := range reopened {
		preparedBuckets[task.bucket] = struct{}{}
	}

	ordinaryBuckets = dedupeBuckets(ordinaryBuckets)
	toCapture := make([]SchedulerBucket, 0, len(ordinaryBuckets))
	for _, bucket := range ordinaryBuckets {
		if _, ok := preparedBuckets[bucket]; !ok {
			toCapture = append(toCapture, bucket)
		}
	}
	ordinary, firstErr := s.prepareBucketWriteTasks(ctx, toCapture)
	if firstErr != nil {
		return firstErr
	}
	captured = append(captured, ordinary...)
	queries := newSchedulerAccountQueryCache(reopened, captured)
	if err := s.rebuildPreparedBucketTasks(ctx, reopened, reason, true, queries); err != nil {
		firstErr = err
	}
	if err := s.rebuildPreparedBucketTasks(ctx, captured, reason, false, queries); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func (s *SchedulerSnapshotService) captureFullRebuildCanonicalTasks(ctx context.Context, buckets []SchedulerBucket) ([]schedulerBucketWriteTask, error) {
	if s.cache == nil {
		return nil, ErrSchedulerCacheNotReady
	}
	tasks := make([]schedulerBucketWriteTask, 0, len(buckets))
	for _, bucket := range buckets {
		token, err := s.cache.CaptureBucketWriteToken(ctx, bucket)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, schedulerBucketWriteTask{bucket: bucket, token: token})
	}
	return tasks, nil
}

func appendBucketsExcept(dst, buckets, excluded []SchedulerBucket) []SchedulerBucket {
	excludedKeys := make(map[SchedulerBucket]struct{}, len(excluded))
	for _, bucket := range excluded {
		excludedKeys[bucket] = struct{}{}
	}
	for _, bucket := range buckets {
		if _, ok := excludedKeys[bucket]; !ok {
			dst = append(dst, bucket)
		}
	}
	return dst
}

func (s *SchedulerSnapshotService) coalesceFullRebuild(run func() error) error {
	s.fullRebuildStateMu.Lock()
	s.fullRebuildRequested++
	requestID := s.fullRebuildRequested
	s.fullRebuildStateMu.Unlock()

	s.fullRebuildRunMu.Lock()
	defer s.fullRebuildRunMu.Unlock()

	s.fullRebuildStateMu.Lock()
	if s.fullRebuildCompleted >= requestID {
		err := s.fullRebuildLastErr
		s.fullRebuildStateMu.Unlock()
		return err
	}
	// 当前轮重建可能早于新 outbox 事件对应事务的提交，不能让后到请求直接复用当前轮。
	// 每轮开始前记录可覆盖的请求代次，执行期间登记的请求统一合并到下一轮。
	coveredThrough := s.fullRebuildRequested
	s.fullRebuildStateMu.Unlock()

	err := run()

	s.fullRebuildStateMu.Lock()
	s.fullRebuildCompleted = coveredThrough
	s.fullRebuildLastErr = err
	s.fullRebuildStateMu.Unlock()
	return err
}

func (s *SchedulerSnapshotService) checkOutboxLag(ctx context.Context, watermark int64) {
	if s.cfg == nil || s.outboxRepo == nil {
		return
	}
	now := time.Now()
	oldestCreatedAt, ok, err := s.outboxRepo.FirstCreatedAtAfter(ctx, watermark)
	if err != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox pending event read failed: %v", err)
		return
	}
	var lag time.Duration
	if ok && !oldestCreatedAt.IsZero() {
		lag = now.Sub(oldestCreatedAt)
	}
	lagSeconds := int(lag.Seconds())
	lagWarning := ok && !oldestCreatedAt.IsZero() &&
		s.cfg.Gateway.Scheduling.OutboxLagWarnSeconds > 0 &&
		lagSeconds >= s.cfg.Gateway.Scheduling.OutboxLagWarnSeconds

	lagDegraded := ok && !oldestCreatedAt.IsZero() &&
		s.cfg.Gateway.Scheduling.OutboxLagRebuildSeconds > 0 &&
		lagSeconds >= s.cfg.Gateway.Scheduling.OutboxLagRebuildSeconds

	backlogThreshold := s.cfg.Gateway.Scheduling.OutboxBacklogRebuildRows
	backlogKnown := true
	var backlog int64
	if backlogThreshold > 0 {
		maxID, maxErr := s.outboxRepo.MaxID(ctx)
		if maxErr != nil {
			backlogKnown = false
			if s.shouldLogOutboxMaxIDError(now) {
				logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox max id read failed: %v", maxErr)
			}
		} else {
			backlog = maxID - watermark
		}
	}
	backlogDegraded := backlogKnown && backlogThreshold > 0 && backlog >= int64(backlogThreshold)

	// A successful rebuild latches the degraded episode until recovery. A failed
	// rebuild remains retryable, but only after an exponentially backed-off
	// cooldown so a one-second poll cannot create a rebuild storm.
	logLagWarning := s.shouldLogOutboxLagWarning(lagWarning)
	s.lagMu.Lock()
	fullyRecovered := !lagDegraded && backlogKnown && !backlogDegraded
	if fullyRecovered {
		s.lagFailures = 0
		s.outboxRebuildLatched = false
		s.outboxRebuildFailures = 0
		s.outboxRebuildRetryAt = time.Time{}
		s.outboxRebuildRetryReason = ""
	}

	if s.outboxRebuildRetryReason != "" {
		retryReasonActive := (s.outboxRebuildRetryReason == "outbox_lag" && lagDegraded) ||
			(s.outboxRebuildRetryReason == "outbox_backlog" && (!backlogKnown || backlogDegraded))
		if !retryReasonActive {
			s.outboxRebuildFailures = 0
			s.outboxRebuildRetryAt = time.Time{}
			s.outboxRebuildRetryReason = ""
		}
	}

	lagRetryPending := s.outboxRebuildRetryReason == "outbox_lag" && !s.outboxRebuildRetryAt.IsZero()
	if lagDegraded {
		if !s.outboxRebuildLatched && !s.outboxRebuildRunning && !lagRetryPending {
			s.lagFailures++
		}
	} else {
		s.lagFailures = 0
	}
	failures := s.lagFailures
	lagReady := lagDegraded && failures >= s.cfg.Gateway.Scheduling.OutboxLagRebuildFailures
	retryDue := s.outboxRebuildRetryReason != "" &&
		!s.outboxRebuildRetryAt.IsZero() && !now.Before(s.outboxRebuildRetryAt)

	reason := ""
	lagCanPreemptRetry := lagReady && s.outboxRebuildRetryReason != "outbox_lag"
	if !s.outboxRebuildLatched && !s.outboxRebuildRunning &&
		(s.outboxRebuildRetryAt.IsZero() || retryDue || lagCanPreemptRetry) {
		switch {
		case lagReady || (retryDue && s.outboxRebuildRetryReason == "outbox_lag" && lagDegraded):
			if s.outboxRebuildRetryReason != "" && s.outboxRebuildRetryReason != "outbox_lag" {
				s.outboxRebuildFailures = 0
				s.outboxRebuildRetryAt = time.Time{}
				s.outboxRebuildRetryReason = ""
			}
			reason = "outbox_lag"
			s.lagFailures = 0
		case backlogDegraded && (s.outboxRebuildRetryReason == "" ||
			(retryDue && s.outboxRebuildRetryReason == "outbox_backlog")):
			reason = "outbox_backlog"
		}
		if reason != "" {
			s.outboxRebuildRunning = true
		}
	}
	s.lagMu.Unlock()

	if logLagWarning {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox lag warning: %ds", lagSeconds)
	}

	if reason == "" {
		return
	}

	var rebuildErr error
	switch reason {
	case "outbox_lag":
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox lag rebuild triggered: lag=%s failures=%d", lag, failures)
		rebuildErr = s.triggerFullRebuild(reason)
	case "outbox_backlog":
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] outbox backlog rebuild triggered: backlog=%d", backlog)
		rebuildErr = s.triggerFullRebuild(reason)
	}

	s.lagMu.Lock()
	s.outboxRebuildRunning = false
	if rebuildErr == nil {
		s.outboxRebuildLatched = true
		s.outboxRebuildFailures = 0
		s.outboxRebuildRetryAt = time.Time{}
		s.outboxRebuildRetryReason = ""
	} else {
		s.outboxRebuildLatched = false
		s.outboxRebuildFailures++
		s.outboxRebuildRetryAt = time.Now().Add(outboxRebuildRetryDelay(s.outboxRebuildFailures))
		s.outboxRebuildRetryReason = reason
	}
	s.lagMu.Unlock()

	if rebuildErr != nil {
		logger.LegacyPrintf("service.scheduler_snapshot", "[Scheduler] %s rebuild failed: %v", reason, rebuildErr)
	}
}

func outboxRebuildRetryDelay(failures int) time.Duration {
	delay := outboxRebuildRetryBaseDelay
	for i := 1; i < failures && delay < outboxRebuildRetryMaxDelay; i++ {
		delay *= 2
		if delay >= outboxRebuildRetryMaxDelay {
			return outboxRebuildRetryMaxDelay
		}
	}
	return delay
}

func (s *SchedulerSnapshotService) clearOutboxDegradedEpisode() {
	if s == nil {
		return
	}
	s.lagMu.Lock()
	if s.lagFailures != 0 || s.outboxRebuildLatched || s.outboxRebuildRunning ||
		s.outboxRebuildFailures != 0 || !s.outboxRebuildRetryAt.IsZero() ||
		s.outboxRebuildRetryReason != "" || s.outboxLagWarningActive {
		s.lagFailures = 0
		s.outboxRebuildLatched = false
		s.outboxRebuildFailures = 0
		s.outboxRebuildRetryAt = time.Time{}
		s.outboxRebuildRetryReason = ""
		s.outboxLagWarningActive = false
	}
	s.lagMu.Unlock()
}

func (s *SchedulerSnapshotService) shouldLogOutboxMaxIDError(now time.Time) bool {
	s.lagMu.Lock()
	defer s.lagMu.Unlock()
	if !s.outboxMaxIDErrorLastLoggedAt.IsZero() && now.Sub(s.outboxMaxIDErrorLastLoggedAt) < outboxMaxIDErrorLogSampleInterval {
		return false
	}
	s.outboxMaxIDErrorLastLoggedAt = now
	return true
}

func (s *SchedulerSnapshotService) shouldLogOutboxLagWarning(active bool) bool {
	s.lagMu.Lock()
	defer s.lagMu.Unlock()
	shouldLog := active && !s.outboxLagWarningActive
	s.outboxLagWarningActive = active
	return shouldLog
}

// schedulerSnapshotPoolLister is an optional AccountRepository extension that
// loads full Account records (credentials, extra, proxy, groups, status,
// schedulable, cooldown timestamps) for the persistently configured pool
// including cooling-down accounts. Repositories that do not implement it (such
// as legacy unit-test stubs) fall back to the ListSchedulable* methods.
type schedulerSnapshotPoolLister interface {
	ListSchedulerSnapshotPoolAccounts(ctx context.Context, groupID *int64, platforms []string, includeAllGroups bool) ([]Account, error)
}

func (s *SchedulerSnapshotService) loadAccountsFromDB(ctx context.Context, bucket SchedulerBucket, useMixed bool) ([]Account, error) {
	if s.accountRepo == nil {
		return nil, ErrSchedulerCacheNotReady
	}
	groupID := bucket.GroupID
	if s.isRunModeSimple() {
		groupID = 0
	}
	if poolLister, ok := s.accountRepo.(schedulerSnapshotPoolLister); ok {
		var groupIDPtr *int64
		if groupID > 0 {
			groupIDPtr = &groupID
		}
		platforms := []string{bucket.Platform}
		if useMixed {
			platforms = append(platforms, PlatformAntigravity)
		}
		// Cache the configured pool (active + schedulable) including cooling-down
		// accounts so timed blocks expire automatically without waiting for rebuild.
		accounts, err := poolLister.ListSchedulerSnapshotPoolAccounts(ctx, groupIDPtr, platforms, s.isRunModeSimple())
		if err != nil || !useMixed {
			return accounts, err
		}
		filtered := make([]Account, 0, len(accounts))
		for _, acc := range accounts {
			if acc.Platform == PlatformAntigravity && !acc.IsMixedSchedulingEnabled() {
				continue
			}
			filtered = append(filtered, acc)
		}
		return filtered, nil
	}

	if useMixed {
		platforms := []string{bucket.Platform, PlatformAntigravity}
		var accounts []Account
		var err error
		if groupID > 0 {
			accounts, err = s.accountRepo.ListSchedulableByGroupIDAndPlatforms(ctx, groupID, platforms)
		} else if s.isRunModeSimple() {
			accounts, err = s.accountRepo.ListSchedulableByPlatforms(ctx, platforms)
		} else {
			accounts, err = s.accountRepo.ListSchedulableUngroupedByPlatforms(ctx, platforms)
		}
		if err != nil {
			return nil, err
		}
		filtered := make([]Account, 0, len(accounts))
		for _, acc := range accounts {
			if acc.Platform == PlatformAntigravity && !acc.IsMixedSchedulingEnabled() {
				continue
			}
			filtered = append(filtered, acc)
		}
		return filtered, nil
	}

	if groupID > 0 {
		return s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, bucket.Platform)
	}
	if s.isRunModeSimple() {
		return s.accountRepo.ListSchedulableByPlatform(ctx, bucket.Platform)
	}
	return s.accountRepo.ListSchedulableUngroupedByPlatform(ctx, bucket.Platform)
}

func (s *SchedulerSnapshotService) loadAccountsForRebuild(
	ctx context.Context,
	bucket SchedulerBucket,
	queries *schedulerAccountQueryCache,
) ([]Account, error) {
	key, cacheable := schedulerAccountQueryKeyForBucket(bucket)
	if queries == nil || !cacheable {
		return s.loadAccountsFromDB(ctx, bucket, bucket.Mode == SchedulerModeMixed)
	}

	if accounts, ok := queries.accounts[key]; ok {
		return accounts, nil
	}
	if queries.remaining[key] <= 1 {
		return s.loadAccountsFromDB(ctx, bucket, false)
	}
	accounts, err := s.loadAccountsFromDB(ctx, bucket, false)
	if err != nil {
		return nil, err
	}
	queries.accounts[key] = accounts
	return accounts, nil
}

func (s *SchedulerSnapshotService) bucketFor(groupID *int64, platform string, mode string) SchedulerBucket {
	return SchedulerBucket{
		GroupID:  s.normalizeGroupID(groupID),
		Platform: platform,
		Mode:     mode,
	}
}

func (s *SchedulerSnapshotService) normalizeGroupID(groupID *int64) int64 {
	if s.isRunModeSimple() {
		return 0
	}
	if groupID == nil || *groupID <= 0 {
		return 0
	}
	return *groupID
}

func (s *SchedulerSnapshotService) normalizeGroupIDs(groupIDs []int64) []int64 {
	if s.isRunModeSimple() {
		return []int64{0}
	}
	if len(groupIDs) == 0 {
		return []int64{0}
	}
	seen := make(map[int64]struct{}, len(groupIDs))
	out := make([]int64, 0, len(groupIDs))
	for _, id := range groupIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return []int64{0}
	}
	return out
}

func (s *SchedulerSnapshotService) resolveMode(platform string, hasForcePlatform bool) string {
	if hasForcePlatform {
		return SchedulerModeForced
	}
	if platform == PlatformAnthropic || platform == PlatformGemini {
		return SchedulerModeMixed
	}
	return SchedulerModeSingle
}

func (s *SchedulerSnapshotService) guardFallback(ctx context.Context) error {
	if s.cfg == nil || s.cfg.Gateway.Scheduling.DbFallbackEnabled {
		if s.fallbackLimit == nil || s.fallbackLimit.Allow() {
			return nil
		}
		return ErrSchedulerFallbackLimited
	}
	return ErrSchedulerCacheNotReady
}

func (s *SchedulerSnapshotService) withFallbackTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.cfg == nil || s.cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds <= 0 {
		return context.WithCancel(ctx)
	}
	timeout := time.Duration(s.cfg.Gateway.Scheduling.DbFallbackTimeoutSeconds) * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return context.WithCancel(ctx)
		}
		if remaining < timeout {
			timeout = remaining
		}
	}
	return context.WithTimeout(ctx, timeout)
}

// fallbackQueryContext detaches the singleflight leader's database work from
// the first request's cancellation.  A client disconnect must not cancel the
// shared refresh for other waiters; a hard bound still prevents a stuck DB from
// holding the bucket flight forever when no explicit timeout is configured.
func (s *SchedulerSnapshotService) fallbackQueryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	// Keep request values, but detach both cancellation and the request deadline:
	// the first caller is only one waiter and must not own the shared flight's
	// lifetime. The configured fallback timeout and hard limit bound the work.
	base := context.WithoutCancel(ctx)
	bounded, boundedCancel := context.WithTimeout(base, snapshotFallbackHardLimit)
	fallbackCtx, fallbackCancel := s.withFallbackTimeout(bounded)
	return fallbackCtx, func() {
		fallbackCancel()
		boundedCancel()
	}
}

func (s *SchedulerSnapshotService) isRunModeSimple() bool {
	return s.cfg != nil && s.cfg.RunMode == config.RunModeSimple
}

func (s *SchedulerSnapshotService) outboxPollInterval() time.Duration {
	if s.cfg == nil {
		return time.Second
	}
	sec := s.cfg.Gateway.Scheduling.OutboxPollIntervalSeconds
	if sec <= 0 {
		return time.Second
	}
	return time.Duration(sec) * time.Second
}

func (s *SchedulerSnapshotService) fullRebuildInterval() time.Duration {
	if s.cfg == nil {
		return 0
	}
	sec := s.cfg.Gateway.Scheduling.FullRebuildIntervalSeconds
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

func dedupeBuckets(in []SchedulerBucket) []SchedulerBucket {
	seen := make(map[string]struct{}, len(in))
	out := make([]SchedulerBucket, 0, len(in))
	for _, bucket := range in {
		key := bucket.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, bucket)
	}
	return out
}

// filterSchedulableAccountPtrsReadOnly returns a pointer slice referencing the
// immutable decoded snapshot accounts that are currently schedulable without
// copying Account structs by value.
func filterSchedulableAccountPtrsReadOnly(accounts []*Account) []*Account {
	if len(accounts) == 0 {
		return []*Account{}
	}
	out := make([]*Account, 0, len(accounts))
	for _, account := range accounts {
		if account == nil || !account.IsSchedulable() {
			continue
		}
		out = append(out, account)
	}
	return out
}

// derefAccountsReadOnly returns shallow value copies of immutable decoded
// snapshot accounts for read-only request candidate filtering. Callers MUST NOT
// mutate Credentials or Extra maps on these views; selected accounts are
// hydrated via getAccountForRequest which returns an isolated deep clone.
// Because prepareDecodedSnapshotAccounts pre-warms modelMappingCache before
// publication, every copy reuses the thread-safe atomic memo without allocating.
func derefAccountsReadOnly(accounts []*Account) []Account {
	if len(accounts) == 0 {
		return []Account{}
	}
	out := make([]Account, 0, len(accounts))
	for _, account := range accounts {
		if account == nil || !account.IsSchedulable() {
			continue
		}
		out = append(out, *account)
	}
	return out
}

// derefConfiguredPoolAccountsReadOnly returns shallow value copies of every
// persistently eligible pool account (active + schedulable=true) without
// filtering transient runtime blocks (rate limit, overload, temp_unschedulable,
// expiry, quota, or runtime pauses). Mirrors ListModelAvailabilityCandidates.
func derefConfiguredPoolAccountsReadOnly(accounts []*Account) []Account {
	if len(accounts) == 0 {
		return []Account{}
	}
	out := make([]Account, 0, len(accounts))
	for _, account := range accounts {
		if account == nil || !account.IsActive() || !account.Schedulable {
			continue
		}
		out = append(out, *account)
	}
	return out
}

func derefAccounts(accounts []*Account) []Account {
	if len(accounts) == 0 {
		return []Account{}
	}
	out := make([]Account, 0, len(accounts))
	for _, account := range accounts {
		if account == nil || !account.IsSchedulable() {
			continue
		}
		out = append(out, cloneSnapshotAccount(account))
	}
	return out
}

// isImmutableSnapshotCredentialKey reports nested Credentials entries that are
// only ever read or replaced wholesale (never mutated in-place by request-path
// handlers), allowing cloneSnapshotAccount to share their backing maps/slices
// safely while still deep-cloning any other nested values.
func isImmutableSnapshotCredentialKey(key string) bool {
	switch key {
	case "model_mapping",
		"api_base_urls",
		"temp_unschedulable_rules",
		"custom_error_codes",
		"pool_mode_retry_status_codes",
		openAIEndpointCapabilitiesCredentialKey:
		return true
	default:
		return false
	}
}

// isImmutableSnapshotExtraKey reports nested Extra entries that are only ever
// read or replaced wholesale (never mutated in-place by request-path handlers).
func isImmutableSnapshotExtraKey(key string) bool {
	switch key {
	case UpstreamBillingProbeExtraKey,
		UpstreamModelMetadataExtraKey,
		grokQuotaSnapshotExtraKey,
		OllamaCloudUsageSnapshotExtraKey,
		"openai_codex_usage_snapshot",
		"claude_usage_snapshot":
		return true
	default:
		return false
	}
}

// cloneSnapshotAccount keeps the scheduler decode cache immutable from request
// handlers. Account is intentionally copied by value for the hot path, and its
// JSON maps are cloned so per-request mutations never alias cached entries,
// while known read-only/wholesale-replaced large subtrees (model_mapping,
// upstream_model_metadata, billing probes, etc.) avoid recursive allocation.
func cloneSnapshotAccount(account *Account) Account {
	if account == nil {
		return Account{}
	}
	clone := *account
	if account.Credentials != nil {
		creds := make(map[string]any, len(account.Credentials))
		for k, v := range account.Credentials {
			if isImmutableSnapshotCredentialKey(k) {
				creds[k] = v
			} else {
				creds[k] = cloneSnapshotJSONValue(v)
			}
		}
		clone.Credentials = creds
	}
	if account.Extra != nil {
		extra := make(map[string]any, len(account.Extra))
		for k, v := range account.Extra {
			if isImmutableSnapshotExtraKey(k) {
				extra[k] = v
			} else {
				extra[k] = cloneSnapshotJSONValue(v)
			}
		}
		clone.Extra = extra
	}
	// Credentials/Extra now belong exclusively to this request object. Reset
	// non-persistent memo fields instead of sharing a model-mapping atomic state
	// or a header override map whose fingerprints refer to the old map identity.
	clone.modelMappingCache = nil
	clone.headerOverrideCache = nil
	return clone
}

// isolateSelectedSnapshotAccount returns a deep-cloned Account so downstream
// request/rate-limit/token-refresh mutations to Credentials or Extra never
// alias immutable entries cached in accountSnapshotCache.
func isolateSelectedSnapshotAccount(account *Account) *Account {
	if account == nil {
		return nil
	}
	cloned := cloneSnapshotAccount(account)
	return &cloned
}

func cloneSnapshotJSONMap(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	output := make(map[string]any, len(input))
	for key, value := range input {
		output[key] = cloneSnapshotJSONValue(value)
	}
	return output
}

func cloneSnapshotJSONValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneSnapshotJSONMap(typed)
	case map[string]string:
		output := make(map[string]string, len(typed))
		for key, item := range typed {
			output[key] = item
		}
		return output
	case []any:
		output := make([]any, len(typed))
		for index, item := range typed {
			output[index] = cloneSnapshotJSONValue(item)
		}
		return output
	case []string:
		return append([]string(nil), typed...)
	default:
		return value
	}
}

func parseInt64Slice(value any) []int64 {
	raw, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]int64, 0, len(raw))
	for _, item := range raw {
		if v, ok := toInt64(item); ok && v > 0 {
			out = append(out, v)
		}
	}
	return out
}

func toInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	case json.Number:
		parsed, err := strconv.ParseInt(v.String(), 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

type fallbackLimiter struct {
	maxQPS int
	mu     sync.Mutex
	window time.Time
	count  int
}

func newFallbackLimiter(maxQPS int) *fallbackLimiter {
	if maxQPS <= 0 {
		return nil
	}
	return &fallbackLimiter{
		maxQPS: maxQPS,
		window: time.Now(),
	}
}

func (l *fallbackLimiter) Allow() bool {
	if l == nil || l.maxQPS <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	if now.Sub(l.window) >= time.Second {
		l.window = now
		l.count = 0
	}
	if l.count >= l.maxQPS {
		return false
	}
	l.count++
	return true
}

// InvalidateGroup evicts cached group metadata and decoded snapshots, and
// best-effort reconciles/rebuilds the scheduler bucket for groupID.
func (s *SchedulerSnapshotService) InvalidateGroup(ctx context.Context, groupID int64) {
	if s == nil || groupID <= 0 {
		return
	}
	s.deleteCachedGroup(groupID)
	s.invalidateSnapshotDecodeCache()
	if s.cache != nil && s.accountRepo != nil {
		if ctx == nil || ctx.Err() != nil {
			ctx = context.Background()
		}
		_ = s.rebuildByGroupIDs(ctx, []int64{groupID}, "subsite_self_operated_group_changed", nil)
	}
}

// InvalidateAccount evicts decoded snapshots and refreshes account-level cache/buckets.
func (s *SchedulerSnapshotService) InvalidateAccount(ctx context.Context, account *Account) {
	if s == nil {
		return
	}
	s.invalidateSnapshotDecodeCache()
	if account != nil && s.cache != nil && s.accountRepo != nil {
		if ctx == nil || ctx.Err() != nil {
			ctx = context.Background()
		}
		_ = s.UpdateAccountInCache(ctx, account)
		if len(account.GroupIDs) > 0 {
			_ = s.rebuildByGroupIDs(ctx, account.GroupIDs, "subsite_self_operated_account_changed", nil)
		}
	}
}
