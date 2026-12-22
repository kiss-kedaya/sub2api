package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/dgraph-io/ristretto"
)

const (
	apiKeyAuthSnapshotVersion = APIKeyAuthCacheSchemaVersion
	// AuthCacheTeamInvalidationPrefix namespaces team-wide pubsub invalidation
	// messages ("team:<teamID>:<epoch>") so every gateway instance can evict all
	// L1 snapshots for a disabled/changed team without needing DB key-hash listings.
	AuthCacheTeamInvalidationPrefix = "team:"
	// AuthCacheUserInvalidationPrefix namespaces user-wide pubsub invalidation
	// messages ("user:<userID>:<epoch>") so personal-key snapshots started before
	// a balance freeze or status change cannot repopulate stale auth entries.
	AuthCacheUserInvalidationPrefix = "user:"
)

// TeamAuthEpochCache is an optional extension on APIKeyCache providing a shared
// monotonic per-team auth invalidation epoch in Redis so stale L2 snapshots are
// rejected even if per-key hash enumeration fails during team disablement.
type TeamAuthEpochCache interface {
	GetTeamAuthEpoch(ctx context.Context, teamID int64) (int64, error)
	BumpTeamAuthEpoch(ctx context.Context, teamID int64) (int64, error)
}

// UserAuthEpochCache is an optional extension on APIKeyCache providing a shared
// monotonic per-user auth invalidation epoch in Redis so personal-key fills
// racing a balance freeze cannot publish stale BalanceDisabled=false snapshots.
type UserAuthEpochCache interface {
	GetUserAuthEpoch(ctx context.Context, userID int64) (int64, error)
	BumpUserAuthEpoch(ctx context.Context, userID int64) (int64, error)
}

// AuthCacheBatchReader is an optional extension on APIKeyCache that fetches both
// personal and team L2 auth cache entries in a single Redis round trip.
type AuthCacheBatchReader interface {
	MGetAuthCache(ctx context.Context, personalKey, teamKey string) (personal *APIKeyAuthCacheEntry, team *APIKeyAuthCacheEntry, err error)
}

type groupSubsiteOnlyBatchReader interface {
	ListSubsiteOnlyFlagsByIDs(ctx context.Context, ids []int64) (map[int64]bool, error)
}

func formatUserAuthCacheInvalidation(userID, epoch int64) string {
	return AuthCacheUserInvalidationPrefix + strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(epoch, 10)
}

func parseUserAuthCacheInvalidation(payload string) (userID int64, epoch int64, ok bool) {
	if !strings.HasPrefix(payload, AuthCacheUserInvalidationPrefix) {
		return 0, 0, false
	}
	rest := strings.TrimPrefix(payload, AuthCacheUserInvalidationPrefix)
	parts := strings.SplitN(rest, ":", 2)
	uid, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || uid <= 0 {
		return 0, 0, false
	}
	var ep int64
	if len(parts) == 2 && parts[1] != "" {
		if parsed, err := strconv.ParseInt(parts[1], 10, 64); err == nil && parsed > 0 {
			ep = parsed
		}
	}
	return uid, ep, true
}

func formatTeamAuthCacheInvalidation(teamID, epoch int64) string {
	return AuthCacheTeamInvalidationPrefix + strconv.FormatInt(teamID, 10) + ":" + strconv.FormatInt(epoch, 10)
}

func parseTeamAuthCacheInvalidation(payload string) (teamID int64, epoch int64, ok bool) {
	if !strings.HasPrefix(payload, AuthCacheTeamInvalidationPrefix) {
		return 0, 0, false
	}
	rest := strings.TrimPrefix(payload, AuthCacheTeamInvalidationPrefix)
	parts := strings.SplitN(rest, ":", 2)
	tid, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || tid <= 0 {
		return 0, 0, false
	}
	var ep int64
	if len(parts) == 2 && parts[1] != "" {
		if parsed, err := strconv.ParseInt(parts[1], 10, 64); err == nil && parsed > 0 {
			ep = parsed
		}
	}
	return tid, ep, true
}

type apiKeyAuthCacheConfig struct {
	l1Size        int
	l1TTL         time.Duration
	l2TTL         time.Duration
	negativeTTL   time.Duration
	jitterPercent int
	singleflight  bool
}

func newAPIKeyAuthCacheConfig(cfg *config.Config) apiKeyAuthCacheConfig {
	if cfg == nil {
		return apiKeyAuthCacheConfig{}
	}
	auth := cfg.APIKeyAuth
	return apiKeyAuthCacheConfig{
		l1Size:        auth.L1Size,
		l1TTL:         time.Duration(auth.L1TTLSeconds) * time.Second,
		l2TTL:         time.Duration(auth.L2TTLSeconds) * time.Second,
		negativeTTL:   time.Duration(auth.NegativeTTLSeconds) * time.Second,
		jitterPercent: auth.JitterPercent,
		singleflight:  auth.Singleflight,
	}
}

func (c apiKeyAuthCacheConfig) l1Enabled() bool {
	return c.l1Size > 0 && c.l1TTL > 0
}

func (c apiKeyAuthCacheConfig) l2Enabled() bool {
	return c.l2TTL > 0
}

func (c apiKeyAuthCacheConfig) negativeEnabled() bool {
	return c.negativeTTL > 0
}

// jitterTTL 为缓存 TTL 添加抖动，避免多个请求在同一时刻同时过期触发集中回源。
// 这里直接使用 rand/v2 的顶层函数：并发安全，无需全局互斥锁。
func (c apiKeyAuthCacheConfig) jitterTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return ttl
	}
	if c.jitterPercent <= 0 {
		return ttl
	}
	percent := c.jitterPercent
	if percent > 100 {
		percent = 100
	}
	delta := float64(percent) / 100
	randVal := rand.Float64()
	factor := 1 - delta + randVal*(2*delta)
	if factor <= 0 {
		return ttl
	}
	return time.Duration(float64(ttl) * factor)
}

func (s *APIKeyService) initAuthCache(cfg *config.Config) {
	s.authCfg = newAPIKeyAuthCacheConfig(cfg)
	if s.authCfg.negativeEnabled() {
		negativeSize := defaultNegativeAuthCacheSize
		if s.authCfg.l1Size > 0 && s.authCfg.l1Size < negativeSize {
			negativeSize = s.authCfg.l1Size
		}
		cache, err := ristretto.NewCache(&ristretto.Config{
			NumCounters: int64(negativeSize) * 10,
			MaxCost:     int64(negativeSize),
			BufferItems: 64,
		})
		if err == nil {
			s.authNegativeCacheL1 = cache
		}
	}
	if s.authCfg.l1Enabled() {
		cache, err := ristretto.NewCache(&ristretto.Config{
			NumCounters: int64(s.authCfg.l1Size) * 10,
			MaxCost:     int64(s.authCfg.l1Size),
			BufferItems: 64,
		})
		if err == nil {
			s.authCacheL1 = cache
		}
	}
}

// StartAuthCacheInvalidationSubscriber starts cross-version L2 and local L1
// invalidation, including peers configured without a local cache.
// This should be called after the service is fully initialized.
func (s *APIKeyService) StartAuthCacheInvalidationSubscriber(ctx context.Context) {
	if s.cache == nil {
		return
	}
	s.authInvalidationStart.Do(func() {
		subscriberCtx, cancel := context.WithCancel(ctx)
		subscriberCtx = withAuthCacheSubscriptionReady(subscriberCtx, func() {
			if s.authInvalidationFailures.Load() > 0 {
				if s.authCacheL1 != nil {
					s.authCacheL1.Clear()
				}
				if s.authNegativeCacheL1 != nil {
					s.authNegativeCacheL1.Clear()
				}
			}
			s.authInvalidationConnected.Store(true)
		})
		s.authInvalidationCancel = cancel
		s.authInvalidationWG.Add(1)
		go func() {
			defer s.authInvalidationWG.Done()
			backoff := time.Second
			for {
				err := s.cache.SubscribeAuthCacheInvalidation(subscriberCtx, func(cacheKey string) {
					s.invalidateLocalAuthCache(cacheKey)
				})
				wasConnected := s.authInvalidationConnected.Swap(false)
				if subscriberCtx.Err() != nil {
					return
				}
				if wasConnected {
					backoff = time.Second
				}
				s.authInvalidationFailures.Add(1)
				if err == nil {
					err = errors.New("auth cache invalidation subscription closed")
				}
				slog.Warn("failed to start auth cache invalidation subscriber; retrying", "error", err, "retry_in", backoff)
				timer := time.NewTimer(backoff)
				select {
				case <-subscriberCtx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				if backoff < 30*time.Second {
					backoff *= 2
					if backoff > 30*time.Second {
						backoff = 30 * time.Second
					}
				}
			}
		}()
	})
}

func (s *APIKeyService) invalidateLocalAuthCache(cacheKey string) {
	if s == nil {
		return
	}
	if teamID, epoch, ok := parseTeamAuthCacheInvalidation(cacheKey); ok {
		s.bumpLocalTeamAuthGen(teamID)
		if epoch > 0 {
			s.advanceLocalTeamAuthEpoch(teamID, epoch)
		}
		return
	}
	if userID, epoch, ok := parseUserAuthCacheInvalidation(cacheKey); ok {
		s.bumpLocalUserAuthGen(userID)
		if epoch > 0 {
			s.advanceLocalUserAuthEpoch(userID, epoch)
		}
		return
	}
	if s.authCacheL1 != nil {
		s.authCacheL1.Del(cacheKey)
	}
	if s.authNegativeCacheL1 != nil {
		s.authNegativeCacheL1.Del(cacheKey)
	}
}

func (s *APIKeyService) getLocalTeamAuthGen(teamID int64) int64 {
	if s == nil || teamID <= 0 {
		return 0
	}
	v, ok := s.teamAuthLocalGen.Load(teamID)
	if !ok {
		return 0
	}
	counter, ok := v.(*atomic.Int64)
	if !ok || counter == nil {
		return 0
	}
	return counter.Load()
}

func (s *APIKeyService) bumpLocalTeamAuthGen(teamID int64) int64 {
	if s == nil || teamID <= 0 {
		return 0
	}
	s.teamInvalidationSeq.Add(1)
	v, _ := s.teamAuthLocalGen.LoadOrStore(teamID, &atomic.Int64{})
	if counter, ok := v.(*atomic.Int64); ok && counter != nil {
		return counter.Add(1)
	}
	return 0
}

func (s *APIKeyService) getLocalTeamAuthEpoch(teamID int64) int64 {
	if s == nil || teamID <= 0 {
		return 0
	}
	v, ok := s.teamAuthMinEpoch.Load(teamID)
	if !ok {
		return 0
	}
	counter, ok := v.(*atomic.Int64)
	if !ok || counter == nil {
		return 0
	}
	return counter.Load()
}

func (s *APIKeyService) advanceLocalTeamAuthEpoch(teamID, epoch int64) {
	if s == nil || teamID <= 0 || epoch <= 0 {
		return
	}
	v, _ := s.teamAuthMinEpoch.LoadOrStore(teamID, &atomic.Int64{})
	counter, ok := v.(*atomic.Int64)
	if !ok || counter == nil {
		return
	}
	for {
		cur := counter.Load()
		if cur >= epoch {
			return
		}
		if counter.CompareAndSwap(cur, epoch) {
			s.teamInvalidationSeq.Add(1)
			return
		}
	}
}

func (s *APIKeyService) isTeamAuthSnapshotFreshLocal(snapshot *APIKeyAuthSnapshot) bool {
	if snapshot == nil || snapshot.TeamID == nil || *snapshot.TeamID <= 0 {
		return true
	}
	tid := *snapshot.TeamID
	if snapshot.teamLocalAuthGen < s.getLocalTeamAuthGen(tid) {
		return false
	}
	if snapshot.TeamAuthEpoch < s.getLocalTeamAuthEpoch(tid) {
		return false
	}
	return true
}

func (s *APIKeyService) getLocalUserAuthGen(userID int64) int64 {
	if s == nil || userID <= 0 {
		return 0
	}
	v, ok := s.userAuthLocalGen.Load(userID)
	if !ok {
		return 0
	}
	counter, ok := v.(*atomic.Int64)
	if !ok || counter == nil {
		return 0
	}
	return counter.Load()
}

func (s *APIKeyService) bumpLocalUserAuthGen(userID int64) int64 {
	if s == nil || userID <= 0 {
		return 0
	}
	s.userInvalidationSeq.Add(1)
	v, _ := s.userAuthLocalGen.LoadOrStore(userID, &atomic.Int64{})
	if counter, ok := v.(*atomic.Int64); ok && counter != nil {
		return counter.Add(1)
	}
	return 0
}

func (s *APIKeyService) getLocalUserAuthEpoch(userID int64) int64 {
	if s == nil || userID <= 0 {
		return 0
	}
	v, ok := s.userAuthMinEpoch.Load(userID)
	if !ok {
		return 0
	}
	counter, ok := v.(*atomic.Int64)
	if !ok || counter == nil {
		return 0
	}
	return counter.Load()
}

func (s *APIKeyService) advanceLocalUserAuthEpoch(userID, epoch int64) {
	if s == nil || userID <= 0 || epoch <= 0 {
		return
	}
	v, _ := s.userAuthMinEpoch.LoadOrStore(userID, &atomic.Int64{})
	counter, ok := v.(*atomic.Int64)
	if !ok || counter == nil {
		return
	}
	for {
		cur := counter.Load()
		if cur >= epoch {
			return
		}
		if counter.CompareAndSwap(cur, epoch) {
			s.userInvalidationSeq.Add(1)
			return
		}
	}
}

func (s *APIKeyService) isUserAuthSnapshotFreshLocal(snapshot *APIKeyAuthSnapshot) bool {
	if snapshot == nil || snapshot.UserID <= 0 {
		return true
	}
	if snapshot.TeamID != nil && *snapshot.TeamID > 0 {
		return true
	}
	uid := snapshot.UserID
	if snapshot.userLocalAuthGen < s.getLocalUserAuthGen(uid) {
		return false
	}
	if snapshot.UserAuthEpoch < s.getLocalUserAuthEpoch(uid) {
		return false
	}
	return true
}

type AuthCacheInvalidationSubscriberHealth struct {
	Connected bool   `json:"connected"`
	Failures  uint64 `json:"failures"`
}

func (s *APIKeyService) AuthCacheInvalidationSubscriberHealth() AuthCacheInvalidationSubscriberHealth {
	if s == nil {
		return AuthCacheInvalidationSubscriberHealth{}
	}
	return AuthCacheInvalidationSubscriberHealth{
		Connected: s.authInvalidationConnected.Load(),
		Failures:  s.authInvalidationFailures.Load(),
	}
}

func (s *APIKeyService) StopAuthCacheInvalidationSubscriber() {
	if s != nil && s.concurrencyService != nil {
		s.concurrencyService.StopAPIKeyQueue()
	}
	if s == nil {
		return
	}
	s.authInvalidationStop.Do(func() {
		if s.authInvalidationCancel != nil {
			s.authInvalidationCancel()
		}
		s.authInvalidationWG.Wait()
	})
}

func (s *APIKeyService) authCacheKey(key string) string {
	return HashAPIKey(key)
}

func (s *APIKeyService) authTeamCacheKey(key string) string {
	return HashTeamAPIKey(key)
}

func (s *APIKeyService) getAuthCacheEntryL1ForPlaintext(key, personalCacheKey string) (*APIKeyAuthCacheEntry, string, bool) {
	if s.authCacheL1 != nil {
		if val, ok := s.authCacheL1.Get(personalCacheKey); ok {
			if entry, ok := val.(*APIKeyAuthCacheEntry); ok {
				if s.isUserAuthSnapshotFreshLocal(entry.Snapshot) {
					return entry, personalCacheKey, true
				}
				s.authCacheL1.Del(personalCacheKey)
			}
		}
		teamCacheKey := s.authTeamCacheKey(key)
		if val, ok := s.authCacheL1.Get(teamCacheKey); ok {
			if entry, ok := val.(*APIKeyAuthCacheEntry); ok {
				if s.isTeamAuthSnapshotFreshLocal(entry.Snapshot) {
					return entry, teamCacheKey, true
				}
				s.authCacheL1.Del(teamCacheKey)
			}
		}
	}
	if s.authNegativeCacheL1 != nil {
		if val, ok := s.authNegativeCacheL1.Get(personalCacheKey); ok {
			if entry, ok := val.(*APIKeyAuthCacheEntry); ok && entry.NotFound {
				return entry, personalCacheKey, true
			}
		}
	}
	return nil, "", false
}

func (s *APIKeyService) validateAndPromotePersonalL2Entry(ctx context.Context, personalCacheKey string, entry *APIKeyAuthCacheEntry) (*APIKeyAuthCacheEntry, string, bool) {
	if entry != nil && entry.Snapshot != nil && entry.Snapshot.UserID > 0 && (entry.Snapshot.TeamID == nil || *entry.Snapshot.TeamID <= 0) {
		uid := entry.Snapshot.UserID
		if entry.Snapshot.UserAuthEpoch < s.getLocalUserAuthEpoch(uid) {
			return nil, "", false
		}
		if epochCache, ok := s.cache.(UserAuthEpochCache); ok {
			redisEpoch, epochErr := epochCache.GetUserAuthEpoch(ctx, uid)
			if epochErr != nil {
				return nil, "", false
			}
			if redisEpoch > s.getLocalUserAuthEpoch(uid) {
				s.advanceLocalUserAuthEpoch(uid, redisEpoch)
			}
			if entry.Snapshot.UserAuthEpoch < redisEpoch {
				return nil, "", false
			}
		}
		entry.Snapshot.userLocalAuthGen = s.getLocalUserAuthGen(uid)
	}
	prepareAuthCacheEntryForL1(entry)
	s.setAuthCacheL1(personalCacheKey, entry)
	return entry, personalCacheKey, true
}

func (s *APIKeyService) validateAndPromoteTeamL2Entry(ctx context.Context, teamCacheKey string, entry *APIKeyAuthCacheEntry) (*APIKeyAuthCacheEntry, string, bool) {
	if entry != nil && entry.Snapshot != nil && entry.Snapshot.TeamID != nil && *entry.Snapshot.TeamID > 0 {
		tid := *entry.Snapshot.TeamID
		if entry.Snapshot.TeamAuthEpoch < s.getLocalTeamAuthEpoch(tid) {
			return nil, "", false
		}
		if epochCache, ok := s.cache.(TeamAuthEpochCache); ok {
			redisEpoch, epochErr := epochCache.GetTeamAuthEpoch(ctx, tid)
			if epochErr != nil {
				return nil, "", false
			}
			if redisEpoch > s.getLocalTeamAuthEpoch(tid) {
				s.advanceLocalTeamAuthEpoch(tid, redisEpoch)
			}
			if entry.Snapshot.TeamAuthEpoch < redisEpoch {
				return nil, "", false
			}
		}
		entry.Snapshot.teamLocalAuthGen = s.getLocalTeamAuthGen(tid)
	}
	prepareAuthCacheEntryForL1(entry)
	s.setAuthCacheL1(teamCacheKey, entry)
	return entry, teamCacheKey, true
}

func (s *APIKeyService) getAuthCacheEntryL2ForPlaintext(ctx context.Context, key, personalCacheKey string) (*APIKeyAuthCacheEntry, string, bool) {
	if s.cache == nil || !s.authCfg.l2Enabled() {
		return nil, "", false
	}
	teamCacheKey := s.authTeamCacheKey(key)
	if batchCache, ok := s.cache.(AuthCacheBatchReader); ok {
		personalEntry, teamEntry, err := batchCache.MGetAuthCache(ctx, personalCacheKey, teamCacheKey)
		if err != nil {
			return nil, "", false
		}
		// Preserve exact personal-before-team precedence (including stale rejection).
		if personalEntry != nil {
			return s.validateAndPromotePersonalL2Entry(ctx, personalCacheKey, personalEntry)
		}
		if teamEntry != nil {
			return s.validateAndPromoteTeamL2Entry(ctx, teamCacheKey, teamEntry)
		}
		return nil, "", false
	}
	if entry, err := s.cache.GetAuthCache(ctx, personalCacheKey); err == nil {
		return s.validateAndPromotePersonalL2Entry(ctx, personalCacheKey, entry)
	}
	if entry, err := s.cache.GetAuthCache(ctx, teamCacheKey); err == nil {
		return s.validateAndPromoteTeamL2Entry(ctx, teamCacheKey, entry)
	}
	return nil, "", false
}

func prepareAuthCacheEntryForL1(entry *APIKeyAuthCacheEntry) {
	if entry == nil || entry.Snapshot == nil {
		return
	}
	snap := entry.Snapshot
	if !snap.ipRulesCompiled {
		snap.compiledIPWhitelist = ip.CompileIPRules(snap.IPWhitelist)
		snap.compiledIPBlacklist = ip.CompileIPRules(snap.IPBlacklist)
		snap.ipRulesCompiled = true
	}
	if snap.Group == nil {
		return
	}
	g := snap.Group
	if !g.videoModelPricesNormalized {
		g.VideoModelPrices = NormalizeVideoModelPrices(g.VideoModelPrices)
		g.videoModelPricesNormalized = true
	}
}

func (s *APIKeyService) setAuthCacheL1(cacheKey string, entry *APIKeyAuthCacheEntry) {
	if entry == nil {
		return
	}
	if entry.NotFound {
		if s.authNegativeCacheL1 != nil && s.authCfg.negativeTTL > 0 {
			_ = s.authNegativeCacheL1.SetWithTTL(cacheKey, entry, 1, s.authCfg.jitterTTL(s.authCfg.negativeTTL))
		}
		return
	}
	if s.authCacheL1 == nil {
		return
	}
	ttl := s.authCfg.l1TTL
	ttl = s.authCfg.jitterTTL(ttl)
	_ = s.authCacheL1.SetWithTTL(cacheKey, entry, 1, ttl)
}

func (s *APIKeyService) setAuthCacheEntry(ctx context.Context, cacheKey string, entry *APIKeyAuthCacheEntry, ttl time.Duration) {
	if entry == nil {
		return
	}
	s.setAuthCacheL1(cacheKey, entry)
	if s.cache == nil || !s.authCfg.l2Enabled() {
		return
	}
	_ = s.cache.SetAuthCache(ctx, cacheKey, entry, s.authCfg.jitterTTL(ttl))
}

func (s *APIKeyService) deleteAuthCache(ctx context.Context, cacheKey string) {
	if s.authCacheL1 != nil {
		s.authCacheL1.Del(cacheKey)
	}
	if s.authNegativeCacheL1 != nil {
		s.authNegativeCacheL1.Del(cacheKey)
	}
	if s.cache == nil {
		return
	}
	_ = s.cache.DeleteAuthCache(ctx, cacheKey)
	// Publish invalidation message to other instances
	_ = s.cache.PublishAuthCacheInvalidation(ctx, cacheKey)
}

func (s *APIKeyService) loadAuthCacheEntry(ctx context.Context, key, cacheKey string) (*APIKeyAuthCacheEntry, error) {
	preLocalSeq := s.teamInvalidationSeq.Load()
	preUserLocalSeq := s.userInvalidationSeq.Load()
	apiKey, err := s.lookupAPIKeyForAuth(ctx, key)
	if err != nil {
		if errors.Is(err, ErrAPIKeyNotFound) {
			entry := &APIKeyAuthCacheEntry{NotFound: true}
			if s.authCfg.negativeEnabled() {
				// Invalid keys are attacker-controlled and high-cardinality. Keep their
				// negative entries in the bounded process-local cache; do not amplify
				// random-key scans into Redis writes on every instance.
				s.setAuthCacheL1(cacheKey, entry)
			}
			return entry, nil
		}
		return nil, fmt.Errorf("get api key: %w", err)
	}
	var teamAuthEpoch int64
	var teamLocalGen int64
	var userAuthEpoch int64
	var userLocalGen int64
	canCache := true
	if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
		tid := *apiKey.TeamID
		teamLocalGen = s.getLocalTeamAuthGen(tid)
		if epochCache, ok := s.cache.(TeamAuthEpochCache); ok {
			ep, epErr := epochCache.GetTeamAuthEpoch(ctx, tid)
			if epErr != nil {
				canCache = false
			} else {
				teamAuthEpoch = ep
				if ep > s.getLocalTeamAuthEpoch(tid) {
					s.advanceLocalTeamAuthEpoch(tid, ep)
					preLocalSeq = s.teamInvalidationSeq.Load()
					teamLocalGen = s.getLocalTeamAuthGen(tid)
					// A remote team invalidation advanced the Redis epoch before this
					// lookup completed; reload once from DB so the newer epoch is never
					// stamped onto a pre-disablement snapshot.
					refreshed, refreshErr := s.lookupAPIKeyForAuth(ctx, key)
					if refreshErr != nil {
						if errors.Is(refreshErr, ErrAPIKeyNotFound) {
							return &APIKeyAuthCacheEntry{NotFound: true}, nil
						}
						return nil, fmt.Errorf("get api key: %w", refreshErr)
					}
					apiKey = refreshed
					ep2, ep2Err := epochCache.GetTeamAuthEpoch(ctx, tid)
					if ep2Err != nil || ep2 != teamAuthEpoch {
						canCache = false
					}
				}
			}
		}
		if s.teamInvalidationSeq.Load() != preLocalSeq {
			canCache = false
		}
	} else if apiKey.UserID > 0 {
		uid := apiKey.UserID
		userLocalGen = s.getLocalUserAuthGen(uid)
		if epochCache, ok := s.cache.(UserAuthEpochCache); ok {
			ep, epErr := epochCache.GetUserAuthEpoch(ctx, uid)
			if epErr != nil {
				canCache = false
			} else {
				userAuthEpoch = ep
				if ep > s.getLocalUserAuthEpoch(uid) {
					s.advanceLocalUserAuthEpoch(uid, ep)
					preUserLocalSeq = s.userInvalidationSeq.Load()
					userLocalGen = s.getLocalUserAuthGen(uid)
					// A remote user invalidation (e.g. balance freeze) advanced the Redis
					// epoch before this lookup completed; reload once from DB so the newer
					// epoch is never stamped onto a stale pre-freeze snapshot.
					refreshed, refreshErr := s.lookupAPIKeyForAuth(ctx, key)
					if refreshErr != nil {
						if errors.Is(refreshErr, ErrAPIKeyNotFound) {
							return &APIKeyAuthCacheEntry{NotFound: true}, nil
						}
						return nil, fmt.Errorf("get api key: %w", refreshErr)
					}
					apiKey = refreshed
					ep2, ep2Err := epochCache.GetUserAuthEpoch(ctx, uid)
					if ep2Err != nil || ep2 != userAuthEpoch {
						canCache = false
					}
				} else if localFloor := s.getLocalUserAuthEpoch(uid); ep < localFloor {
					// Redis lost its epoch counter (restart/flush) while this node holds
					// a higher local floor. Suppress shared L2 caching during recovery so
					// a pre-invalidation snapshot can never be stamped with localFloor and
					// survive a concurrent invalidation in shared cache (CWE-863).
					canCache = false
				}
			}
		}
		if s.userInvalidationSeq.Load() != preUserLocalSeq {
			canCache = false
		}
	}
	apiKey.Key = key
	apiKey.EnsureKeyHash()
	snapshot := s.snapshotFromAPIKey(ctx, apiKey)
	if snapshot == nil {
		return nil, fmt.Errorf("get api key: %w", ErrAPIKeyNotFound)
	}
	if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
		snapshot.TeamAuthEpoch = teamAuthEpoch
		snapshot.teamLocalAuthGen = teamLocalGen
	} else if apiKey.UserID > 0 {
		snapshot.UserAuthEpoch = userAuthEpoch
		snapshot.userLocalAuthGen = userLocalGen
	}
	entry := &APIKeyAuthCacheEntry{Snapshot: snapshot}
	// Team API keys are cached under their domain-separated key_hash (HashTeamAPIKey)
	// so pre-team gateways querying sha256(plaintext) in shared Redis L2 never hit them,
	// and DB invalidation triggers emitting api_keys.key_hash evict them directly.
	targetCacheKey := cacheKey
	if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
		targetCacheKey = s.authTeamCacheKey(key)
	}
	isTeam := apiKey.TeamID != nil && *apiKey.TeamID > 0
	if canCache && ((isTeam && s.teamInvalidationSeq.Load() == preLocalSeq) || (!isTeam && s.userInvalidationSeq.Load() == preUserLocalSeq)) {
		prepareAuthCacheEntryForL1(entry)
		s.setAuthCacheEntry(ctx, targetCacheKey, entry, s.authCfg.l2TTL)
	}
	return entry, nil
}

func (s *APIKeyService) lookupAPIKeyForAuth(ctx context.Context, key string) (*APIKey, error) {
	if s == nil || s.apiKeyRepo == nil {
		return nil, ErrAPIKeyNotFound
	}
	var (
		apiKey *APIKey
		err    error
	)
	if s.authLookupSlots == nil {
		apiKey, err = s.apiKeyRepo.GetByKeyForAuth(ctx, key)
	} else {
		s.authLookupTotal.Add(1)
		select {
		case s.authLookupSlots <- struct{}{}:
			s.authLookupInFlight.Add(1)
			defer func() {
				s.authLookupInFlight.Add(-1)
				<-s.authLookupSlots
			}()
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
			s.authLookupRejected.Add(1)
			return nil, ErrAPIKeyAuthOverloaded
		}
		apiKey, err = s.apiKeyRepo.GetByKeyForAuth(ctx, key)
	}
	if err != nil || apiKey == nil {
		return apiKey, err
	}
	if err := s.filterMainSiteSubsiteOnlyRoutes(ctx, apiKey); err != nil {
		return nil, err
	}
	return apiKey, nil
}

// filterMainSiteSubsiteOnlyRoutes prunes subsite_only groups from a main-site
// multi-group key at auth-load time (once per cache miss, zero PG hits on cache
// hit). When the primary group is subsite_only, the first remaining active and
// allowed candidate is promoted (verifying active subscriptions for subscription
// candidates); if zero active allowed candidates remain, the original
// subsite_only primary stays intact so middleware rejects with GROUP_DISABLED.
// Any transient repository lookup error is returned so loadAuthCacheEntry fails
// closed without caching a pruned or mis-promoted route list.
func (s *APIKeyService) filterMainSiteSubsiteOnlyRoutes(ctx context.Context, apiKey *APIKey) error {
	if s == nil || s.groupRepo == nil || apiKey == nil || apiKey.EffectiveSubsiteID() != nil {
		return nil
	}
	candidateIDs := apiKey.CandidateGroupIDs()
	if len(candidateIDs) <= 1 {
		return nil
	}
	loaded := make(map[int64]*Group, len(candidateIDs))
	if apiKey.Group != nil && apiKey.Group.ID > 0 {
		loaded[apiKey.Group.ID] = apiKey.Group
	}
	filteredIDs := make([]int64, 0, len(candidateIDs))
	if batchReader, ok := s.groupRepo.(groupSubsiteOnlyBatchReader); ok {
		missingIDs := make([]int64, 0, len(candidateIDs))
		for _, gid := range candidateIDs {
			if _, exists := loaded[gid]; !exists {
				missingIDs = append(missingIDs, gid)
			}
		}
		var flags map[int64]bool
		if len(missingIDs) > 0 {
			var err error
			flags, err = batchReader.ListSubsiteOnlyFlagsByIDs(ctx, missingIDs)
			if err != nil {
				return fmt.Errorf("load route group subsite flags: %w", err)
			}
		}
		for _, gid := range candidateIDs {
			if g, exists := loaded[gid]; exists {
				if g != nil && g.IsSubsiteOnly() {
					continue
				}
			} else if flags[gid] {
				continue
			}
			filteredIDs = append(filteredIDs, gid)
		}
	} else {
		for _, gid := range candidateIDs {
			g, ok := loaded[gid]
			if !ok {
				fetched, err := s.groupRepo.GetByIDLite(ctx, gid)
				if err != nil && !errors.Is(err, ErrGroupNotFound) {
					return fmt.Errorf("load route group %d: %w", gid, err)
				}
				if fetched != nil {
					g = fetched
					loaded[gid] = g
				}
			}
			if g != nil && g.IsSubsiteOnly() {
				continue
			}
			filteredIDs = append(filteredIDs, gid)
		}
	}
	if len(filteredIDs) == len(candidateIDs) {
		return nil
	}
	primaryWasSubsiteOnly := apiKey.Group != nil && apiKey.Group.IsSubsiteOnly()
	if primaryWasSubsiteOnly {
		var promoted *Group
		for _, gid := range filteredIDs {
			g, ok := loaded[gid]
			if !ok {
				fetched, err := s.groupRepo.GetByIDLite(ctx, gid)
				if err != nil && !errors.Is(err, ErrGroupNotFound) {
					return fmt.Errorf("load route group %d: %w", gid, err)
				}
				if fetched != nil {
					g = fetched
					loaded[gid] = g
				}
			}
			if g == nil || !g.IsActiveForMainSite() || g.IsSelfOperated() {
				continue
			}
			if apiKey.TeamID != nil && *apiKey.TeamID > 0 && (g.IsSubscriptionType() || g.IsSelfOperated()) {
				continue
			}
			if g.IsSubscriptionType() {
				if s.userSubRepo == nil || apiKey.UserID <= 0 {
					continue
				}
				sub, subErr := s.userSubRepo.GetActiveByUserIDAndGroupID(ctx, apiKey.UserID, g.ID)
				if subErr != nil {
					if errors.Is(subErr, ErrSubscriptionNotFound) {
						continue
					}
					return fmt.Errorf("check route subscription for group %d: %w", g.ID, subErr)
				}
				if sub == nil || !sub.IsActive() {
					continue
				}
			} else if apiKey.User != nil && !apiKey.User.CanBindGroup(g.ID, g.IsExclusive) {
				continue
			}
			promoted = g
			break
		}
		if promoted == nil {
			// Zero active allowed non-subsite_only routes remain: keep the
			// subsite_only primary so auth rejects identically to inactive.
			apiKey.RouteGroupIDs = nil
			return nil
		}
		// Move the promoted primary to the head of RouteGroupIDs while preserving order.
		reordered := make([]int64, 0, len(filteredIDs))
		reordered = append(reordered, promoted.ID)
		for _, gid := range filteredIDs {
			if gid != promoted.ID {
				reordered = append(reordered, gid)
			}
		}
		promotedID := promoted.ID
		apiKey.GroupID = &promotedID
		apiKey.Group = promoted
		apiKey.RouteGroupIDs = persistedRouteGroupIDs(reordered)
		return nil
	}
	apiKey.RouteGroupIDs = persistedRouteGroupIDs(filteredIDs)
	return nil
}

func (s *APIKeyService) applyAuthCacheEntry(key string, entry *APIKeyAuthCacheEntry, precomputedKeyHash ...string) (*APIKey, bool, error) {
	if entry == nil {
		return nil, false, nil
	}
	if entry.NotFound {
		return nil, true, ErrAPIKeyNotFound
	}
	if entry.Snapshot == nil {
		return nil, false, nil
	}
	if entry.Snapshot.Version != apiKeyAuthSnapshotVersion {
		return nil, false, nil
	}
	// Even a current-version DeepSeek entry must have its provider and tool
	// pricing fields loaded; otherwise rolling deployment against shared Redis
	// could read legacy snapshots with zeroed ToolRateIndependent/FetchPricePer1k
	// or missing search provider credentials.
	if group := entry.Snapshot.Group; group != nil && group.Platform == PlatformDeepseek &&
		(!group.SearchProviderConfigLoaded || !group.ToolPricingConfigLoaded) {
		return nil, false, nil
	}
	// Rolling upgrade guard: Grok snapshots written before GrokModerationRefusalPrice
	// was selected and serialized always decode with nil price, silently falling back
	// to the $0.10 default even when the group explicitly configured 0.
	if group := entry.Snapshot.Group; group != nil && group.Platform == PlatformGrok &&
		!group.GrokModerationRefusalConfigLoaded {
		return nil, false, nil
	}
	if group := entry.Snapshot.Group; group != nil && !group.SelfOperatedConfigLoaded &&
		entry.Snapshot.User.SubsiteID != nil && *entry.Snapshot.User.SubsiteID > 0 {
		return nil, false, nil
	}
	if !entry.Snapshot.TeamIdentityLoaded {
		return nil, false, nil
	}
	if entry.Snapshot.TeamID != nil && *entry.Snapshot.TeamID > 0 && entry.Snapshot.Team == nil {
		return nil, false, nil
	}
	return s.snapshotToAPIKey(key, entry.Snapshot, precomputedKeyHash...), true, nil
}

func (s *APIKeyService) snapshotFromAPIKey(ctx context.Context, apiKey *APIKey) *APIKeyAuthSnapshot {
	if apiKey == nil || apiKey.User == nil {
		return nil
	}
	snapshot := &APIKeyAuthSnapshot{
		Version:            apiKeyAuthSnapshotVersion,
		APIKeyID:           apiKey.ID,
		UserID:             apiKey.UserID,
		GroupID:            apiKey.GroupID,
		TeamID:             cloneInt64Pointer(apiKey.TeamID),
		TeamIdentityLoaded: true,
		RouteGroupIDs:      apiKey.RouteGroupIDs,
		Name:               apiKey.Name,
		Status:             apiKey.Status,
		IPWhitelist:        apiKey.IPWhitelist,
		IPBlacklist:        apiKey.IPBlacklist,
		Quota:              apiKey.Quota,
		QuotaUsed:          apiKey.QuotaUsed,
		ExpiresAt:          apiKey.ExpiresAt,
		RateLimit5h:        apiKey.RateLimit5h,
		RateLimit1d:        apiKey.RateLimit1d,
		RateLimit7d:        apiKey.RateLimit7d,

		AnthropicCacheTTLMode:        NormalizeAnthropicCacheTTLMode(apiKey.AnthropicCacheTTLMode),
		DeepSeekToolInjectionEnabled: apiKey.DeepSeekToolInjectionEnabled,
		ConcurrencyLimit:             apiKey.ConcurrencyLimit,
		User: APIKeyAuthUserSnapshot{
			ID:                                apiKey.User.ID,
			Status:                            apiKey.User.Status,
			Role:                              apiKey.User.Role,
			Balance:                           apiKey.User.Balance,
			Concurrency:                       apiKey.User.Concurrency,
			AllowedGroups:                     apiKey.User.AllowedGroups,
			Email:                             apiKey.User.Email,
			Username:                          apiKey.User.Username,
			BalanceNotifyEnabled:              apiKey.User.BalanceNotifyEnabled,
			RestrictPublicGroups:              apiKey.User.RestrictPublicGroups,
			BalanceNotifyThresholdType:        apiKey.User.BalanceNotifyThresholdType,
			BalanceNotifyThreshold:            apiKey.User.BalanceNotifyThreshold,
			BalanceNotifyExtraEmails:          apiKey.User.BalanceNotifyExtraEmails,
			BalanceNotifyPrimaryEmailDisabled: apiKey.User.BalanceNotifyPrimaryEmailDisabled,
			TotalRecharged:                    apiKey.User.TotalRecharged,
			RPMLimit:                          apiKey.User.RPMLimit,
			SubsiteID:                         cloneInt64Pointer(apiKey.User.SubsiteID),
			BalanceDisabled:                   apiKey.User.BalanceDisabled,
		},
	}

	// 填充 (user, group) RPM override —— snapshot 构建时优先复用单查询预加载结果，否则查一次 DB。
	if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
		if apiKey.User.UserGroupRPMOverrideGroupID == *apiKey.GroupID {
			snapshot.User.UserGroupRPMOverride = apiKey.User.UserGroupRPMOverride
			snapshot.User.UserGroupRPMOverrideGroupID = *apiKey.GroupID
		} else if s.userGroupRateRepo != nil {
			override, err := s.userGroupRateRepo.GetRPMOverrideByUserAndGroup(ctx, apiKey.UserID, *apiKey.GroupID)
			if err == nil {
				snapshot.User.UserGroupRPMOverride = override
				snapshot.User.UserGroupRPMOverrideGroupID = *apiKey.GroupID
			} else {
				// Mark the optional override as resolved for THIS group even when the
				// control-plane lookup is temporarily unavailable, preventing a per-request
				// DB retry storm while keeping other groups isolated via GroupID matching.
				snapshot.User.UserGroupRPMOverrideGroupID = *apiKey.GroupID
			}
		}
	}
	if apiKey.Group != nil {
		snapshot.Group = &APIKeyAuthGroupSnapshot{
			ID:                                apiKey.Group.ID,
			Name:                              apiKey.Group.Name,
			Platform:                          apiKey.Group.Platform,
			IsExclusive:                       apiKey.Group.IsExclusive,
			Status:                            apiKey.Group.Status,
			SubscriptionType:                  apiKey.Group.SubscriptionType,
			DailyResetMode:                    apiKey.Group.EffectiveDailyResetMode(),
			RateMultiplier:                    apiKey.Group.RateMultiplier,
			DailyLimitUSD:                     apiKey.Group.DailyLimitUSD,
			WeeklyLimitUSD:                    apiKey.Group.WeeklyLimitUSD,
			MonthlyLimitUSD:                   apiKey.Group.MonthlyLimitUSD,
			AllowImageGeneration:              apiKey.Group.AllowImageGeneration,
			AllowBatchImageGeneration:         apiKey.Group.AllowBatchImageGeneration,
			ImageRateIndependent:              apiKey.Group.ImageRateIndependent,
			ImageRateMultiplier:               apiKey.Group.ImageRateMultiplier,
			ImagePrice1K:                      apiKey.Group.ImagePrice1K,
			ImagePrice2K:                      apiKey.Group.ImagePrice2K,
			ImagePrice4K:                      apiKey.Group.ImagePrice4K,
			VideoRateIndependent:              apiKey.Group.VideoRateIndependent,
			VideoRateMultiplier:               apiKey.Group.VideoRateMultiplier,
			VideoPrice480P:                    apiKey.Group.VideoPrice480P,
			VideoPrice720P:                    apiKey.Group.VideoPrice720P,
			VideoPrice1080P:                   apiKey.Group.VideoPrice1080P,
			VideoModelPrices:                  NormalizeVideoModelPrices(apiKey.Group.VideoModelPrices),
			videoModelPricesNormalized:        true,
			WebSearchPricePerCall:             apiKey.Group.WebSearchPricePerCall,
			ToolRateIndependent:               apiKey.Group.ToolRateIndependent,
			ToolRateMultiplier:                apiKey.Group.ToolRateMultiplier,
			SearchPricePer1k:                  cloneGroupValuePointer(apiKey.Group.SearchPricePer1k),
			FetchPricePer1k:                   cloneGroupValuePointer(apiKey.Group.FetchPricePer1k),
			OCRPricePer1kPages:                cloneGroupValuePointer(apiKey.Group.OCRPricePer1kPages),
			ToolPricingConfigLoaded:           true,
			GrokModerationRefusalPrice:        cloneGroupValuePointer(apiKey.Group.GrokModerationRefusalPrice),
			GrokModerationRefusalConfigLoaded: true,
			SearchProviderBaseURL:             apiKey.Group.SearchProviderBaseURL,
			SearchProviderAPIKey:              apiKey.Group.SearchProviderAPIKey,
			SearchProviderConfigLoaded:        true,
			AudioRealtimePricePerMin:          apiKey.Group.AudioRealtimePricePerMin,
			AudioTTSPricePerMillionChars:      apiKey.Group.AudioTTSPricePerMillionChars,
			AudioSTTPricePerHour:              apiKey.Group.AudioSTTPricePerHour,
			LongContextPricingEnabled:         apiKey.Group.LongContextPricingEnabled,
			ModelPricing:                      apiKey.Group.ModelPricing,
			ClaudeCodeOnly:                    apiKey.Group.ClaudeCodeOnly,
			FallbackGroupID:                   apiKey.Group.FallbackGroupID,
			FallbackGroupIDOnInvalidRequest:   apiKey.Group.FallbackGroupIDOnInvalidRequest,
			ModelRouting:                      apiKey.Group.ModelRouting,
			ModelRoutingEnabled:               apiKey.Group.ModelRoutingEnabled,
			MCPXMLInject:                      apiKey.Group.MCPXMLInject,
			SupportedModelScopes:              apiKey.Group.SupportedModelScopes,
			AllowMessagesDispatch:             apiKey.Group.AllowMessagesDispatch,
			CrossProtocolConversionEnabled:    boolPtr(apiKey.Group.CrossProtocolConversionEnabled),
			ReturnRequestedModel:              apiKey.Group.ReturnRequestedModel,
			SaveResponseMsgID:                 apiKey.Group.SaveResponseMsgID,
			RedactUpstreamErrors:              boolPtr(apiKey.Group.RedactUpstreamErrors),
			StrictMessagesValidation:          apiKey.Group.StrictMessagesValidation,
			AllowLive:                         apiKey.Group.AllowLive,
			ForceOpenAIFast:                   apiKey.Group.ForceOpenAIFast,
			FreeOpenAIFast:                    apiKey.Group.FreeOpenAIFast,
			OpenAIFastMultiplier:              cloneGroupValuePointer(apiKey.Group.OpenAIFastMultiplier),
			OpenAIUltrafastMultiplier:         cloneGroupValuePointer(apiKey.Group.OpenAIUltrafastMultiplier),
			DefaultMappedModel:                apiKey.Group.DefaultMappedModel,
			MessagesDispatchModelConfig:       apiKey.Group.MessagesDispatchModelConfig,
			ModelAllowlist:                    apiKey.Group.ModelAllowlist,
			CodexModelsManifestConfig:         apiKey.Group.CodexModelsManifestConfig,
			RPMLimit:                          apiKey.Group.RPMLimit,
			MaxReasoningEffort:                apiKey.Group.MaxReasoningEffort,
			MaxReasoningEffortOverLimit:       apiKey.Group.MaxReasoningEffortOverLimit,
			ReasoningEffortMappings:           apiKey.Group.ReasoningEffortMappings,
			PeakRateEnabled:                   apiKey.Group.PeakRateEnabled,
			PeakStart:                         apiKey.Group.PeakStart,
			PeakEnd:                           apiKey.Group.PeakEnd,
			PeakRateMultiplier:                apiKey.Group.PeakRateMultiplier,
			ProfitControlEnabled:              apiKey.Group.ProfitControlEnabled,
			ProfitMinMargin:                   apiKey.Group.ProfitMinMargin,
			ProfitSafetyBuffer:                apiKey.Group.ProfitSafetyBuffer,
			SubsiteDistributable:              apiKey.Group.SubsiteDistributable,
			SubsiteOnly:                       apiKey.Group.SubsiteOnly,
			SubsiteMinRateMultiplier:          cloneGroupValuePointer(apiKey.Group.SubsiteMinRateMultiplier),
			SubsiteID:                         cloneInt64Pointer(apiKey.Group.SubsiteID),
			SelfOperatedFundingMode:           cloneStringPtr(apiKey.Group.SelfOperatedFundingMode),
			SelfOperatedConfigLoaded:          true,
		}
	}
	if apiKey.Team != nil {
		snapshot.Team = &APIKeyAuthTeamSnapshot{
			ID:                 apiKey.Team.ID,
			Name:               apiKey.Team.Name,
			Status:             apiKey.Team.Status,
			OwnerUserID:        apiKey.Team.OwnerUserID,
			SubsiteID:          cloneInt64Pointer(apiKey.Team.SubsiteID),
			Balance:            apiKey.Team.Balance,
			DailyLimitUSD:      cloneGroupValuePointer(apiKey.Team.DailyLimitUSD),
			DailyUsageUSD:      apiKey.Team.DailyUsageUSD,
			DailyWindowStart:   cloneTimePointer(apiKey.Team.DailyWindowStart),
			MonthlyLimitUSD:    cloneGroupValuePointer(apiKey.Team.MonthlyLimitUSD),
			MonthlyUsageUSD:    apiKey.Team.MonthlyUsageUSD,
			MonthlyWindowStart: cloneTimePointer(apiKey.Team.MonthlyWindowStart),
		}
	}
	if apiKey.TeamMember != nil {
		snapshot.TeamMember = &APIKeyAuthTeamMemberSnapshot{
			ID:         apiKey.TeamMember.ID,
			Role:       apiKey.TeamMember.Role,
			Status:     apiKey.TeamMember.Status,
			QuotaLimit: apiKey.TeamMember.QuotaLimit,
			QuotaUsed:  apiKey.TeamMember.QuotaUsed,
		}
	}
	return snapshot
}

type materializedAuthAPIKey struct {
	apiKey APIKey
	user   User
	group  Group
}

func (s *APIKeyService) snapshotToAPIKey(key string, snapshot *APIKeyAuthSnapshot, precomputedKeyHash ...string) *APIKey {
	if snapshot == nil {
		return nil
	}
	var keyHash string
	if len(precomputedKeyHash) > 0 && precomputedKeyHash[0] != "" {
		keyHash = precomputedKeyHash[0]
	} else {
		keyHash = HashAPIKeyForScope(key, snapshot.TeamID)
	}
	// Allocate APIKey + User + Group in one contiguous block to cut L1-hit heap churn.
	mat := &materializedAuthAPIKey{
		user: User{
			ID:                                snapshot.User.ID,
			Status:                            snapshot.User.Status,
			Role:                              snapshot.User.Role,
			Balance:                           snapshot.User.Balance,
			Concurrency:                       snapshot.User.Concurrency,
			AllowedGroups:                     snapshot.User.AllowedGroups,
			Email:                             snapshot.User.Email,
			Username:                          snapshot.User.Username,
			BalanceNotifyEnabled:              snapshot.User.BalanceNotifyEnabled,
			RestrictPublicGroups:              snapshot.User.RestrictPublicGroups,
			BalanceNotifyThresholdType:        snapshot.User.BalanceNotifyThresholdType,
			BalanceNotifyThreshold:            snapshot.User.BalanceNotifyThreshold,
			BalanceNotifyExtraEmails:          snapshot.User.BalanceNotifyExtraEmails,
			BalanceNotifyPrimaryEmailDisabled: snapshot.User.BalanceNotifyPrimaryEmailDisabled,
			TotalRecharged:                    snapshot.User.TotalRecharged,
			RPMLimit:                          snapshot.User.RPMLimit,
			UserGroupRPMOverride:              snapshot.User.UserGroupRPMOverride,
			UserGroupRPMOverrideGroupID:       snapshot.User.UserGroupRPMOverrideGroupID,
			SubsiteID:                         cloneInt64Pointer(snapshot.User.SubsiteID),
			BalanceDisabled:                   snapshot.User.BalanceDisabled,
		},
	}
	apiKey := &mat.apiKey
	*apiKey = APIKey{
		ID:            snapshot.APIKeyID,
		UserID:        snapshot.UserID,
		GroupID:       snapshot.GroupID,
		TeamID:        cloneInt64Pointer(snapshot.TeamID),
		RouteGroupIDs: snapshot.RouteGroupIDs,
		Key:           key,
		// 缓存键与落库 key_hash 一致：个人 key 为 sha256(明文)，团队 key 为域分离摘要。
		KeyHash:     keyHash,
		KeyPrefix:   APIKeyPrefixFromPlaintext(key),
		Name:        snapshot.Name,
		Status:      snapshot.Status,
		IPWhitelist: snapshot.IPWhitelist,
		IPBlacklist: snapshot.IPBlacklist,
		Quota:       snapshot.Quota,
		QuotaUsed:   snapshot.QuotaUsed,
		ExpiresAt:   snapshot.ExpiresAt,
		RateLimit5h: snapshot.RateLimit5h,
		RateLimit1d: snapshot.RateLimit1d,
		RateLimit7d: snapshot.RateLimit7d,

		AnthropicCacheTTLMode:        NormalizeAnthropicCacheTTLMode(snapshot.AnthropicCacheTTLMode),
		DeepSeekToolInjectionEnabled: snapshot.DeepSeekToolInjectionEnabled,
		ConcurrencyLimit:             snapshot.ConcurrencyLimit,
		User:                         &mat.user,
	}
	if snapshot.Group != nil {
		mat.group = Group{
			ID:                        snapshot.Group.ID,
			Name:                      snapshot.Group.Name,
			Platform:                  snapshot.Group.Platform,
			IsExclusive:               snapshot.Group.IsExclusive,
			Status:                    snapshot.Group.Status,
			Hydrated:                  true,
			SubscriptionType:          snapshot.Group.SubscriptionType,
			DailyResetMode:            NormalizeDailyResetMode(snapshot.Group.DailyResetMode),
			RateMultiplier:            snapshot.Group.RateMultiplier,
			DailyLimitUSD:             snapshot.Group.DailyLimitUSD,
			WeeklyLimitUSD:            snapshot.Group.WeeklyLimitUSD,
			MonthlyLimitUSD:           snapshot.Group.MonthlyLimitUSD,
			AllowImageGeneration:      snapshot.Group.AllowImageGeneration,
			AllowBatchImageGeneration: snapshot.Group.AllowBatchImageGeneration,
			ImageRateIndependent:      snapshot.Group.ImageRateIndependent,
			ImageRateMultiplier:       snapshot.Group.ImageRateMultiplier,
			ImagePrice1K:              snapshot.Group.ImagePrice1K,
			ImagePrice2K:              snapshot.Group.ImagePrice2K,
			ImagePrice4K:              snapshot.Group.ImagePrice4K,
			VideoRateIndependent:      snapshot.Group.VideoRateIndependent,
			VideoRateMultiplier:       snapshot.Group.VideoRateMultiplier,
			VideoPrice480P:            snapshot.Group.VideoPrice480P,
			VideoPrice720P:            snapshot.Group.VideoPrice720P,
			VideoPrice1080P:           snapshot.Group.VideoPrice1080P,
			VideoModelPrices: func() map[string]map[string]float64 {
				if snapshot.Group.videoModelPricesNormalized {
					return snapshot.Group.VideoModelPrices
				}
				return NormalizeVideoModelPrices(snapshot.Group.VideoModelPrices)
			}(),
			WebSearchPricePerCall:           snapshot.Group.WebSearchPricePerCall,
			ToolRateIndependent:             snapshot.Group.ToolRateIndependent,
			ToolRateMultiplier:              snapshot.Group.ToolRateMultiplier,
			SearchPricePer1k:                cloneGroupValuePointer(snapshot.Group.SearchPricePer1k),
			FetchPricePer1k:                 cloneGroupValuePointer(snapshot.Group.FetchPricePer1k),
			OCRPricePer1kPages:              cloneGroupValuePointer(snapshot.Group.OCRPricePer1kPages),
			GrokModerationRefusalPrice:      cloneGroupValuePointer(snapshot.Group.GrokModerationRefusalPrice),
			SearchProviderBaseURL:           snapshot.Group.SearchProviderBaseURL,
			SearchProviderAPIKey:            snapshot.Group.SearchProviderAPIKey,
			AudioRealtimePricePerMin:        snapshot.Group.AudioRealtimePricePerMin,
			AudioTTSPricePerMillionChars:    snapshot.Group.AudioTTSPricePerMillionChars,
			AudioSTTPricePerHour:            snapshot.Group.AudioSTTPricePerHour,
			LongContextPricingEnabled:       snapshot.Group.LongContextPricingEnabled,
			ModelPricing:                    snapshot.Group.ModelPricing,
			ClaudeCodeOnly:                  snapshot.Group.ClaudeCodeOnly,
			FallbackGroupID:                 snapshot.Group.FallbackGroupID,
			FallbackGroupIDOnInvalidRequest: snapshot.Group.FallbackGroupIDOnInvalidRequest,
			ModelRouting:                    snapshot.Group.ModelRouting,
			ModelRoutingEnabled:             snapshot.Group.ModelRoutingEnabled,
			MCPXMLInject:                    snapshot.Group.MCPXMLInject,
			SupportedModelScopes:            snapshot.Group.SupportedModelScopes,
			AllowMessagesDispatch:           snapshot.Group.AllowMessagesDispatch,
			CrossProtocolConversionEnabled:  snapshotCrossProtocolEnabled(snapshot.Group.CrossProtocolConversionEnabled),
			ReturnRequestedModel:            snapshot.Group.ReturnRequestedModel,
			SaveResponseMsgID:               snapshot.Group.SaveResponseMsgID,
			RedactUpstreamErrors:            snapshotRedactUpstreamErrors(snapshot.Group.Platform, snapshot.Group.RedactUpstreamErrors),
			StrictMessagesValidation:        snapshot.Group.StrictMessagesValidation,
			AllowLive:                       snapshot.Group.AllowLive,
			ForceOpenAIFast:                 snapshot.Group.ForceOpenAIFast,
			FreeOpenAIFast:                  snapshot.Group.FreeOpenAIFast,
			OpenAIFastMultiplier:            cloneGroupValuePointer(snapshot.Group.OpenAIFastMultiplier),
			OpenAIUltrafastMultiplier:       cloneGroupValuePointer(snapshot.Group.OpenAIUltrafastMultiplier),
			DefaultMappedModel:              snapshot.Group.DefaultMappedModel,
			MessagesDispatchModelConfig:     snapshot.Group.MessagesDispatchModelConfig,
			ModelAllowlist:                  snapshot.Group.ModelAllowlist,
			CodexModelsManifestConfig:       snapshot.Group.CodexModelsManifestConfig,
			RPMLimit:                        snapshot.Group.RPMLimit,
			MaxReasoningEffort:              snapshot.Group.MaxReasoningEffort,
			MaxReasoningEffortOverLimit:     snapshot.Group.MaxReasoningEffortOverLimit,
			ReasoningEffortMappings:         snapshot.Group.ReasoningEffortMappings,
			PeakRateEnabled:                 snapshot.Group.PeakRateEnabled,
			PeakStart:                       snapshot.Group.PeakStart,
			PeakEnd:                         snapshot.Group.PeakEnd,
			PeakRateMultiplier:              snapshot.Group.PeakRateMultiplier,
			ProfitControlEnabled:            snapshot.Group.ProfitControlEnabled,
			ProfitMinMargin:                 snapshot.Group.ProfitMinMargin,
			ProfitSafetyBuffer:              snapshot.Group.ProfitSafetyBuffer,
			SubsiteDistributable:            snapshot.Group.SubsiteDistributable,
			SubsiteOnly:                     snapshot.Group.SubsiteOnly,
			SubsiteMinRateMultiplier:        cloneGroupValuePointer(snapshot.Group.SubsiteMinRateMultiplier),
			SubsiteID:                       cloneInt64Pointer(snapshot.Group.SubsiteID),
			SelfOperatedFundingMode:         cloneStringPtr(snapshot.Group.SelfOperatedFundingMode),
		}
		apiKey.Group = &mat.group
	}
	if snapshot.Team != nil {
		apiKey.Team = &APIKeyTeamContext{
			ID:                 snapshot.Team.ID,
			Name:               snapshot.Team.Name,
			Status:             snapshot.Team.Status,
			OwnerUserID:        snapshot.Team.OwnerUserID,
			SubsiteID:          cloneInt64Pointer(snapshot.Team.SubsiteID),
			Balance:            snapshot.Team.Balance,
			DailyLimitUSD:      cloneGroupValuePointer(snapshot.Team.DailyLimitUSD),
			DailyUsageUSD:      snapshot.Team.DailyUsageUSD,
			DailyWindowStart:   cloneTimePointer(snapshot.Team.DailyWindowStart),
			MonthlyLimitUSD:    cloneGroupValuePointer(snapshot.Team.MonthlyLimitUSD),
			MonthlyUsageUSD:    snapshot.Team.MonthlyUsageUSD,
			MonthlyWindowStart: cloneTimePointer(snapshot.Team.MonthlyWindowStart),
		}
	}
	if snapshot.TeamMember != nil {
		apiKey.TeamMember = &APIKeyTeamMemberContext{
			ID:         snapshot.TeamMember.ID,
			Role:       snapshot.TeamMember.Role,
			Status:     snapshot.TeamMember.Status,
			QuotaLimit: snapshot.TeamMember.QuotaLimit,
			QuotaUsed:  snapshot.TeamMember.QuotaUsed,
		}
	}
	if snapshot.ipRulesCompiled {
		apiKey.CompiledIPWhitelist = snapshot.compiledIPWhitelist
		apiKey.CompiledIPBlacklist = snapshot.compiledIPBlacklist
	} else if len(snapshot.IPWhitelist) > 0 || len(snapshot.IPBlacklist) > 0 {
		s.compileAPIKeyIPRules(apiKey)
	}
	return apiKey
}

// snapshotCrossProtocolEnabled 解析认证快照里的跨协议开关。
// nil = 快照由不认识该字段的旧版进程写入：按"允许"处理。这与迁移 251 的回填一致
// （升级前已有的分组都回填为 true），保证灰度期间旧版写的缓存不会让新版把
// 原本可用的跨协议请求误判为 400。新版写入的快照总是带显式值。
func snapshotCrossProtocolEnabled(v *bool) bool {
	if v == nil {
		return true
	}
	return *v
}

func cloneTimePointer(v *time.Time) *time.Time {
	if v == nil {
		return nil
	}
	t := *v
	return &t
}

func cloneStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

// snapshotRedactUpstreamErrors 解析认证快照里的上游报错脱敏开关。
// nil = 快照由不认识该字段的旧版进程写入：按平台默认策略（仅 OpenAI 开启）回退，
// 与迁移 372 的回填口径一致；新版写入的快照总是带显式值。
func snapshotRedactUpstreamErrors(platform string, v *bool) bool {
	if v == nil {
		return DefaultRedactUpstreamErrorsForPlatform(platform)
	}
	return *v
}
