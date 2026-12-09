package opsreconcile

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

const (
	redisBillingBalanceKeyPrefix = "billing:balance:"
	redisAPIKeyQuotaKeyPrefix    = "apikey:quota:"
	redisAPIKeyAuthLegacyPrefix  = "apikey:auth:"
	redisAPIKeyAuthUserGenPrefix = "apikey:auth:user_gen:"
	redisAuthInvalidateChannel   = "auth:cache:invalidate"
	redisIdempotencyKeyPrefix    = "ops:reconcile:bal:"

	// 24h far exceeds billing:balance:{uid}'s ~5m TTL so mid-way retries via
	// --sync-redis-only are strictly idempotent without leaving permanent keys.
	redisIdempotencyMarkerTTLSeconds = 86400
)

// idempotentBalanceRelativeAdjustScript atomically applies a signed relative
// delta (+refund on apply, -refund on rollback) to billing:balance:{uid} while
// preserving the remaining TTL (KEEPTTL), guarded by an idempotency marker key.
//
// Return codes:
//
//	2 -> marker already exists (retry no-op; prevents double-credit / double-debit)
//	1 -> balance key existed and was updated with KEEPTTL; marker recorded
//	0 -> balance key was absent (no-op; marker recorded so retry cannot double-adjust a reseeded key)
//
// Why atomic relative adjustment with KEEPTTL instead of DEL:
// Under merge settlement, users.balance in PostgreSQL lags behind unsettled rows
// in billing_balance_settlements. Deleting billing:balance:{uid} (on either a
// positive refund or a negative rollback) can race with unsettled rows and
// resurrect un-flushed charges on the next request. Meanwhile, the PostgreSQL
// trigger trg_users_live_balance_adjustment durably delivers the delta to the
// persistent Redis live wallet via live_balance_adjustment_outbox.
var idempotentBalanceRelativeAdjustScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then
	return 2
end
local ttl = tonumber(ARGV[2])
local cur = redis.call('GET', KEYS[1])
if cur == false then
	redis.call('SET', KEYS[2], 'missing', 'EX', ttl)
	return 0
end
local current = tonumber(cur)
local delta = tonumber(ARGV[1])
if not current or not delta then
	return 0
end
local nextVal = current + delta
redis.call('SET', KEYS[1], string.format('%.8f', nextVal), 'KEEPTTL')
redis.call('SET', KEYS[2], ARGV[1], 'EX', ttl)
return 1
`)

// RedisBalanceKey returns billing:balance:<userID>.
func RedisBalanceKey(userID int64) string {
	return fmt.Sprintf("%s%d", redisBillingBalanceKeyPrefix, userID)
}

// RedisBalanceEventMarkerKey returns the idempotency marker key for one
// (scope, userID) balance cache adjustment.
func RedisBalanceEventMarkerKey(eventScope string, userID int64) string {
	return fmt.Sprintf("%s%s:u%d", redisIdempotencyKeyPrefix, eventScope, userID)
}

// RedisAPIKeyQuotaKey returns apikey:quota:{<keyID>}, matching repository.apiKeyQuotaKeys.
func RedisAPIKeyQuotaKey(keyID int64) string {
	return fmt.Sprintf("%s{%d}", redisAPIKeyQuotaKeyPrefix, keyID)
}

// RedisUserAuthEpochKey returns apikey:auth:user_gen:<userID>.
func RedisUserAuthEpochKey(userID int64) string {
	return fmt.Sprintf("%s%d", redisAPIKeyAuthUserGenPrefix, userID)
}

// RedisAuthCacheKey returns the versioned L2 auth cache key for a key hash.
func RedisAuthCacheKey(keyHash string) string {
	return fmt.Sprintf("%sv%d:%s", redisAPIKeyAuthLegacyPrefix, service.APIKeyAuthCacheSchemaVersion, strings.ToLower(strings.TrimSpace(keyHash)))
}

// FormatUserAuthInvalidationPayload formats the user-wide pubsub invalidation
// payload consumed by gateway L1/L2 auth caches ("user:<userID>:<epoch>").
func FormatUserAuthInvalidationPayload(userID, epoch int64) string {
	return service.AuthCacheUserInvalidationPrefix + strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(epoch, 10)
}

// RedisSyncSummary reports exact Redis cache refresh counts without using SCAN.
type RedisSyncSummary struct {
	Enabled                 bool `json:"enabled"`
	BalanceKeysAdjusted     int  `json:"balance_keys_adjusted"`
	BalanceKeysAlreadyDone  int  `json:"balance_keys_already_done"`
	BalanceKeysMissing      int  `json:"balance_keys_missing"`
	QuotaKeysDeleted        int  `json:"quota_keys_deleted"`
	AuthInvalidationsSent   int  `json:"auth_invalidations_sent"`
	AuthCacheEntriesDeleted int  `json:"auth_cache_entries_deleted"`
}

// UserBalanceDelta pairs a user ID with a positive refund amount (USD).
type UserBalanceDelta struct {
	UserID int64           `json:"user_id"`
	Delta  decimal.Decimal `json:"delta"`
}

// KeyQuotaDelta pairs an API key ID with its applied quota_used delta (USD).
type KeyQuotaDelta struct {
	APIKeyID int64           `json:"api_key_id"`
	KeyHash  string          `json:"key_hash,omitempty"`
	Delta    decimal.Decimal `json:"delta"`
}

// RedisCacheSyncer refreshes targeted Redis keys after a committed PG transaction.
// It NEVER runs whole-database SCAN or KEYS.
type RedisCacheSyncer struct {
	rdb redis.UniversalClient
}

// NewRedisCacheSyncer creates a RedisCacheSyncer backed by a go-redis client.
func NewRedisCacheSyncer(rdb redis.UniversalClient) *RedisCacheSyncer {
	if rdb == nil {
		return nil
	}
	return &RedisCacheSyncer{rdb: rdb}
}

// BuildRefundRedisEventScope constructs a deterministic idempotency scope for a
// refund apply or rollback sync across one or more run numbers.
func BuildRefundRedisEventScope(runID, action string, runNos []int64) string {
	sorted := append([]int64(nil), runNos...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	parts := make([]string, len(sorted))
	for i, n := range sorted {
		parts[i] = strconv.FormatInt(n, 10)
	}
	return fmt.Sprintf("%s:%s:r%s", runID, action, strings.Join(parts, "_"))
}

// SyncRefundApply refreshes Redis after a committed positive refund:
//   - Merge-settlement-safe, idempotent Lua +delta with KEEPTTL on billing:balance:<uid>
//   - DEL apikey:quota:{<keyID>} (forces reseed from authoritative PG while preserving inflight keys)
//   - INCR apikey:auth:user_gen:<uid> + PUBLISH auth:cache:invalidate user:<uid>:<epoch>
//   - DEL apikey:auth:v<ver>:<hash> + PUBLISH auth:cache:invalidate <hash>
func (s *RedisCacheSyncer) SyncRefundApply(
	ctx context.Context,
	eventScope string,
	users []UserBalanceDelta,
	keys []KeyQuotaDelta,
) (RedisSyncSummary, error) {
	return s.syncRefundSigned(ctx, eventScope, users, keys, false)
}

// SyncRefundRollback refreshes Redis after a committed refund rollback:
//   - Merge-settlement-safe, idempotent Lua -delta with KEEPTTL on billing:balance:<uid>
//   - DEL apikey:quota:{<keyID>} (avoids double-adding via HINCRBYFLOAT on an already reseeded hash)
//   - INCR apikey:auth:user_gen:<uid> + PUBLISH auth:cache:invalidate user:<uid>:<epoch>
//   - DEL apikey:auth:v<ver>:<hash> + PUBLISH auth:cache:invalidate <hash>
func (s *RedisCacheSyncer) SyncRefundRollback(
	ctx context.Context,
	eventScope string,
	users []UserBalanceDelta,
	keys []KeyQuotaDelta,
) (RedisSyncSummary, error) {
	return s.syncRefundSigned(ctx, eventScope, users, keys, true)
}

func (s *RedisCacheSyncer) syncRefundSigned(
	ctx context.Context,
	eventScope string,
	users []UserBalanceDelta,
	keys []KeyQuotaDelta,
	negate bool,
) (RedisSyncSummary, error) {
	if s == nil || s.rdb == nil {
		return RedisSyncSummary{Enabled: false}, nil
	}
	if strings.TrimSpace(eventScope) == "" {
		return RedisSyncSummary{Enabled: true}, fmt.Errorf("redis sync eventScope is required for idempotency")
	}
	summary := RedisSyncSummary{Enabled: true}

	userDeltas := make(map[int64]decimal.Decimal, len(users))
	userIDs := make([]int64, 0, len(users))
	for _, u := range users {
		if u.UserID <= 0 || !u.Delta.IsPositive() {
			continue
		}
		if _, ok := userDeltas[u.UserID]; !ok {
			userIDs = append(userIDs, u.UserID)
		}
		userDeltas[u.UserID] = userDeltas[u.UserID].Add(u.Delta)
	}
	sort.Slice(userIDs, func(i, j int) bool { return userIDs[i] < userIDs[j] })

	for _, uid := range userIDs {
		delta := RoundBalanceAmount(userDeltas[uid])
		if negate {
			delta = delta.Neg()
		}
		res, err := idempotentBalanceRelativeAdjustScript.Run(
			ctx,
			s.rdb,
			[]string{RedisBalanceKey(uid), RedisBalanceEventMarkerKey(eventScope, uid)},
			delta.StringFixed(BalancePrecision),
			redisIdempotencyMarkerTTLSeconds,
		).Int()
		if err != nil {
			return summary, fmt.Errorf("redis Lua balance adjust %s: %w", RedisBalanceKey(uid), err)
		}
		switch res {
		case 1:
			summary.BalanceKeysAdjusted++
		case 2:
			summary.BalanceKeysAlreadyDone++
		default:
			summary.BalanceKeysMissing++
		}

		epoch, err := s.rdb.Incr(ctx, RedisUserAuthEpochKey(uid)).Result()
		if err != nil {
			return summary, fmt.Errorf("redis INCR %s: %w", RedisUserAuthEpochKey(uid), err)
		}
		payload := FormatUserAuthInvalidationPayload(uid, epoch)
		if err := s.rdb.Publish(ctx, redisAuthInvalidateChannel, payload).Err(); err != nil {
			return summary, fmt.Errorf("redis PUBLISH %s (%s): %w", redisAuthInvalidateChannel, payload, err)
		}
		summary.AuthInvalidationsSent++
	}

	sortedKeys := append([]KeyQuotaDelta(nil), keys...)
	sort.Slice(sortedKeys, func(i, j int) bool { return sortedKeys[i].APIKeyID < sortedKeys[j].APIKeyID })
	seenKeys := make(map[int64]struct{}, len(sortedKeys))
	for _, k := range sortedKeys {
		if k.APIKeyID <= 0 {
			continue
		}
		if _, dup := seenKeys[k.APIKeyID]; dup {
			continue
		}
		seenKeys[k.APIKeyID] = struct{}{}

		// DEL apikey:quota:{id} invalidates ONLY the quota_used mirror hash, leaving
		// apikey:quota_inflight:{id} and apikey:quota_inflight_amt:{id} intact.
		// On both apply and rollback this is strictly idempotent and avoids
		// double-adding via HINCRBYFLOAT onto an already-reseeded hash.
		deleted, err := s.rdb.Del(ctx, RedisAPIKeyQuotaKey(k.APIKeyID)).Result()
		if err != nil {
			return summary, fmt.Errorf("redis DEL %s: %w", RedisAPIKeyQuotaKey(k.APIKeyID), err)
		}
		summary.QuotaKeysDeleted += int(deleted)

		if hash, ok := ResolveValidKeyHash(k.KeyHash, ""); ok {
			n, err := s.rdb.Del(ctx, RedisAuthCacheKey(hash), redisAPIKeyAuthLegacyPrefix+hash).Result()
			if err != nil {
				return summary, fmt.Errorf("redis DEL auth cache for key %d: %w", k.APIKeyID, err)
			}
			summary.AuthCacheEntriesDeleted += int(n)
			if err := s.rdb.Publish(ctx, redisAuthInvalidateChannel, hash).Err(); err != nil {
				return summary, fmt.Errorf("redis PUBLISH auth invalidation for key %d: %w", k.APIKeyID, err)
			}
			summary.AuthInvalidationsSent++
		}
	}

	return summary, nil
}

// SyncAuthKeyHashes invalidates explicit API key hashes in Redis L2 and
// broadcasts L1 evictions on auth:cache:invalidate (used optionally after merge-group).
func (s *RedisCacheSyncer) SyncAuthKeyHashes(ctx context.Context, keyHashes []string) (RedisSyncSummary, error) {
	if s == nil || s.rdb == nil {
		return RedisSyncSummary{Enabled: false}, nil
	}
	summary := RedisSyncSummary{Enabled: true}
	seen := make(map[string]struct{}, len(keyHashes))
	ordered := make([]string, 0, len(keyHashes))
	for _, raw := range keyHashes {
		h, ok := ResolveValidKeyHash(raw, "")
		if !ok {
			continue
		}
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		ordered = append(ordered, h)
	}
	sort.Strings(ordered)
	for _, h := range ordered {
		n, err := s.rdb.Del(ctx, RedisAuthCacheKey(h), redisAPIKeyAuthLegacyPrefix+h).Result()
		if err != nil {
			return summary, fmt.Errorf("redis DEL auth cache: %w", err)
		}
		summary.AuthCacheEntriesDeleted += int(n)
		if err := s.rdb.Publish(ctx, redisAuthInvalidateChannel, h).Err(); err != nil {
			return summary, fmt.Errorf("redis PUBLISH %s: %w", redisAuthInvalidateChannel, err)
		}
		summary.AuthInvalidationsSent++
	}
	return summary, nil
}
