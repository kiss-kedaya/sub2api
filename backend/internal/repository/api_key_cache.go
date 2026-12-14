package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	apiKeyRateLimitKeyPrefix    = "apikey:ratelimit:"
	apiKeyRateLimitDuration     = 24 * time.Hour
	apiKeyCreateCountKeyPrefix  = "apikey:create_count:"
	apiKeyAuthCacheLegacyPrefix = "apikey:auth:"
	apiKeyAuthTeamEpochPrefix   = "apikey:auth:team_gen:"
	apiKeyAuthTeamEpochTTL      = 24 * time.Hour
	apiKeyAuthUserEpochPrefix   = "apikey:auth:user_gen:"
	authCacheInvalidateChannel  = "auth:cache:invalidate"
)

var (
	_ service.TeamAuthEpochCache   = (*apiKeyCache)(nil)
	_ service.UserAuthEpochCache   = (*apiKeyCache)(nil)
	_ service.AuthCacheBatchReader = (*apiKeyCache)(nil)
)

var bumpTeamAuthEpochScript = redis.NewScript(`
local next_epoch = redis.call('INCR', KEYS[1])
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))
return next_epoch
`)

// apiKeyRateLimitKey generates the Redis key for API key creation rate limiting.
func apiKeyRateLimitKey(userID int64) string {
	return fmt.Sprintf("%s%d", apiKeyRateLimitKeyPrefix, userID)
}

// apiKeyCreateCountKey generates the Redis key for per-user API key creation counting.
func apiKeyCreateCountKey(userID int64) string {
	return fmt.Sprintf("%s%d", apiKeyCreateCountKeyPrefix, userID)
}

func apiKeyAuthCacheKey(key string) string {
	return fmt.Sprintf("%sv%d:%s", apiKeyAuthCacheLegacyPrefix, service.APIKeyAuthCacheSchemaVersion, key)
}

type apiKeyCache struct {
	rdb         *redis.Client
	disableMGet atomic.Bool
}

func NewAPIKeyCache(rdb *redis.Client) service.APIKeyCache {
	return &apiKeyCache{rdb: rdb}
}

func (c *apiKeyCache) GetCreateAttemptCount(ctx context.Context, userID int64) (int, error) {
	key := apiKeyRateLimitKey(userID)
	count, err := c.rdb.Get(ctx, key).Int()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return count, err
}

func (c *apiKeyCache) IncrementCreateAttemptCount(ctx context.Context, userID int64) error {
	key := apiKeyRateLimitKey(userID)
	pipe := c.rdb.Pipeline()
	pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, apiKeyRateLimitDuration)
	_, err := pipe.Exec(ctx)
	return err
}

// IncrementCreateCount 在固定窗口内累加创建次数并返回累加后的值。
// ExpireNX 只在首次创建计数键时设置过期，后续创建不会延长窗口；
// MULTI 保证 INCR 与 EXPIRE 同时生效，避免计数键丢失 TTL 后永久封禁。
func (c *apiKeyCache) IncrementCreateCount(ctx context.Context, userID int64, window time.Duration) (int64, error) {
	key := apiKeyCreateCountKey(userID)
	pipe := c.rdb.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, window)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incr.Val(), nil
}

func (c *apiKeyCache) IncrementDailyUsage(ctx context.Context, apiKey string) error {
	return c.rdb.Incr(ctx, apiKey).Err()
}

func (c *apiKeyCache) SetDailyUsageExpiry(ctx context.Context, apiKey string, ttl time.Duration) error {
	return c.rdb.Expire(ctx, apiKey, ttl).Err()
}

func (c *apiKeyCache) GetAuthCache(ctx context.Context, key string) (*service.APIKeyAuthCacheEntry, error) {
	val, err := c.rdb.Get(ctx, apiKeyAuthCacheKey(key)).Bytes()
	if err != nil {
		return nil, err
	}
	var entry service.APIKeyAuthCacheEntry
	if err := json.Unmarshal(val, &entry); err != nil {
		return nil, err
	}
	return &entry, nil
}

func decodeAuthCacheMGetValue(raw any) *service.APIKeyAuthCacheEntry {
	var data []byte
	switch v := raw.(type) {
	case string:
		data = []byte(v)
	case []byte:
		data = v
	default:
		return nil
	}
	if len(data) == 0 {
		return nil
	}
	var entry service.APIKeyAuthCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil
	}
	return &entry
}

// MGetAuthCache fetches the personal and team L2 auth cache entries in a single
// Redis round trip (falling back to pipelined GETs if a Redis Cluster proxy
// rejects multi-key MGET with CROSSSLOT).
func (c *apiKeyCache) MGetAuthCache(ctx context.Context, personalKey, teamKey string) (*service.APIKeyAuthCacheEntry, *service.APIKeyAuthCacheEntry, error) {
	pKey := apiKeyAuthCacheKey(personalKey)
	tKey := apiKeyAuthCacheKey(teamKey)

	if !c.disableMGet.Load() {
		vals, err := c.rdb.MGet(ctx, pKey, tKey).Result()
		if err == nil {
			var personalEntry, teamEntry *service.APIKeyAuthCacheEntry
			if len(vals) > 0 {
				personalEntry = decodeAuthCacheMGetValue(vals[0])
			}
			if len(vals) > 1 {
				teamEntry = decodeAuthCacheMGetValue(vals[1])
			}
			return personalEntry, teamEntry, nil
		}
		if !isRedisCrossSlotErr(err) {
			return nil, nil, err
		}
		c.disableMGet.Store(true)
	}

	pipe := c.rdb.Pipeline()
	pCmd := pipe.Get(ctx, pKey)
	tCmd := pipe.Get(ctx, tKey)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, nil, err
	}
	var personalEntry, teamEntry *service.APIKeyAuthCacheEntry
	if b, err := pCmd.Bytes(); err == nil {
		personalEntry = decodeAuthCacheMGetValue(b)
	}
	if b, err := tCmd.Bytes(); err == nil {
		teamEntry = decodeAuthCacheMGetValue(b)
	}
	return personalEntry, teamEntry, nil
}

func (c *apiKeyCache) SetAuthCache(ctx context.Context, key string, entry *service.APIKeyAuthCacheEntry, ttl time.Duration) error {
	if entry == nil {
		return nil
	}
	payload, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, apiKeyAuthCacheKey(key), payload, ttl).Err()
}

func (c *apiKeyCache) DeleteAuthCache(ctx context.Context, key string) error {
	return c.rdb.Del(ctx, apiKeyAuthCacheKey(key), apiKeyAuthCacheLegacyPrefix+key).Err()
}

func apiKeyAuthTeamEpochKey(teamID int64) string {
	return fmt.Sprintf("%s%d", apiKeyAuthTeamEpochPrefix, teamID)
}

func (c *apiKeyCache) GetTeamAuthEpoch(ctx context.Context, teamID int64) (int64, error) {
	if teamID <= 0 {
		return 0, nil
	}
	epoch, err := c.rdb.Get(ctx, apiKeyAuthTeamEpochKey(teamID)).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return epoch, err
}

func (c *apiKeyCache) BumpTeamAuthEpoch(ctx context.Context, teamID int64) (int64, error) {
	if teamID <= 0 {
		return 0, nil
	}
	return bumpTeamAuthEpochScript.Run(
		ctx,
		c.rdb,
		[]string{apiKeyAuthTeamEpochKey(teamID)},
		int(apiKeyAuthTeamEpochTTL.Seconds()),
	).Int64()
}

func apiKeyAuthUserEpochKey(userID int64) string {
	return fmt.Sprintf("%s%d", apiKeyAuthUserEpochPrefix, userID)
}

func (c *apiKeyCache) GetUserAuthEpoch(ctx context.Context, userID int64) (int64, error) {
	if userID <= 0 {
		return 0, nil
	}
	epoch, err := c.rdb.Get(ctx, apiKeyAuthUserEpochKey(userID)).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return epoch, err
}

func (c *apiKeyCache) BumpUserAuthEpoch(ctx context.Context, userID int64) (int64, error) {
	if userID <= 0 {
		return 0, nil
	}
	// Keep user epoch monotonic without a 24h TTL so live nodes retaining a local
	// minimum epoch floor never diverge from an expired Redis 0 counter.
	return c.rdb.Incr(ctx, apiKeyAuthUserEpochKey(userID)).Result()
}

// PublishAuthCacheInvalidation publishes a cache invalidation message to all instances
func (c *apiKeyCache) PublishAuthCacheInvalidation(ctx context.Context, cacheKey string) error {
	return c.rdb.Publish(ctx, authCacheInvalidateChannel, cacheKey).Err()
}

var (
	authCacheInvalidationDeleteTimeout   = 2 * time.Second
	authCacheInvalidationRetryBackoffs   = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond}
	authCacheInvalidationRetryMaxWorkers = 16
)

func (c *apiKeyCache) deleteAuthCacheWithTimeout(ctx context.Context, key string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = authCacheInvalidationDeleteTimeout
	}
	delCtx, delCancel := context.WithTimeout(ctx, timeout)
	defer delCancel()
	return c.DeleteAuthCache(delCtx, key)
}

// SubscribeAuthCacheInvalidation subscribes to cache invalidation messages
func (c *apiKeyCache) SubscribeAuthCacheInvalidation(ctx context.Context, handler func(cacheKey string)) error {
	pubsub := c.rdb.Subscribe(ctx, authCacheInvalidateChannel)

	// Verify subscription is working
	_, err := pubsub.Receive(ctx)
	if err != nil {
		_ = pubsub.Close()
		return fmt.Errorf("subscribe to auth cache invalidation: %w", err)
	}

	var retryWG sync.WaitGroup
	retrySem := make(chan struct{}, max(1, authCacheInvalidationRetryMaxWorkers))
	defer func() {
		retryWG.Wait()
		if err := pubsub.Close(); err != nil {
			log.Printf("Warning: failed to close auth cache invalidation pubsub: %v", err)
		}
	}()
	service.NotifyAuthCacheSubscriptionReady(ctx)

	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, ok := <-ch:
			if !ok {
				return errors.New("auth cache invalidation pubsub channel closed")
			}
			if msg != nil {
				if strings.HasPrefix(msg.Payload, service.AuthCacheTeamInvalidationPrefix) ||
					strings.HasPrefix(msg.Payload, service.AuthCacheUserInvalidationPrefix) {
					handler(msg.Payload)
					continue
				}
				// Clear L1 immediately so a slow or transient Redis DEL never delays local eviction.
				handler(msg.Payload)
				// Keep the wire message as the shared key hash. An old binary
				// publishes exactly this payload, so every current-version peer
				// must evict its own L2 namespace even when it has no L1 cache.
				deleteErr := c.deleteAuthCacheWithTimeout(ctx, msg.Payload, authCacheInvalidationDeleteTimeout)
				if deleteErr == nil {
					// Re-evict L1 after L2 deletion succeeds so a concurrent auth lookup
					// that refilled L1 from stale L2 between the initial eviction and DEL
					// cannot leave stale authorization state pinned in L1.
					handler(msg.Payload)
				} else {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					payload := msg.Payload
					select {
					case retrySem <- struct{}{}:
						retryWG.Add(1)
						go func() {
							defer func() {
								<-retrySem
								retryWG.Done()
							}()
							c.retryDeleteAuthCache(ctx, payload, handler)
						}()
					default:
						slog.Warn("failed to evict versioned auth cache on pubsub invalidation; async retry queue saturated",
							"error", deleteErr,
						)
					}
				}
			}
		}
	}
}

func (c *apiKeyCache) retryDeleteAuthCache(ctx context.Context, payload string, handler func(cacheKey string)) {
	var lastErr error
	for _, delay := range authCacheInvalidationRetryBackoffs {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		err := c.deleteAuthCacheWithTimeout(ctx, payload, authCacheInvalidationDeleteTimeout)
		if err == nil {
			// Re-evict L1 after L2 deletion succeeds in case a concurrent reader
			// re-hydrated L1 from stale L2 during the transient Redis failure.
			handler(payload)
			return
		}
		if ctx.Err() != nil {
			return
		}
		lastErr = err
	}
	if lastErr != nil {
		slog.Warn("failed to evict versioned auth cache on pubsub invalidation after retries",
			"error", lastErr,
		)
	}
}
