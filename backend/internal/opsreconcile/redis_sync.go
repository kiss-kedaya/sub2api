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
)

// rollbackBalanceRelativeDeductScript deducts a positive rolled-back refund
// amount relatively from billing:balance:{uid} while preserving the key's
// remaining TTL (KEEPTTL). If the key does not exist, it is a safe no-op.
//
// Why relative deduction instead of DEL:
// Under merge settlement, users.balance in PostgreSQL lags behind unsettled
// rows in billing_balance_settlements. Deleting billing:balance:{uid} after a
// negative balance adjustment would force the next gateway request to reload
// raw users.balance and resurrect unsettled charges.
var rollbackBalanceRelativeDeductScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if cur == false then
	return 0
end
local current = tonumber(cur)
local delta = tonumber(ARGV[1])
if not current or not delta then
	return 0
end
local nextVal = current - delta
redis.call('SET', KEYS[1], string.format('%.8f', nextVal), 'KEEPTTL')
return 1
`)

// rollbackQuotaRelativeIncrementScript restores a rolled-back quota decrement
// relatively on apikey:quota:{id} only when the cache hash exists, preserving
// any concurrent in-flight charges and leaving TTL untouched.
var rollbackQuotaRelativeIncrementScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
	return 0
end
local delta = tonumber(ARGV[1])
if not delta or delta <= 0 then
	return 0
end
redis.call('HINCRBYFLOAT', KEYS[1], 'quota_used', delta)
return 1
`)

// RedisBalanceKey returns billing:balance:<userID>.
func RedisBalanceKey(userID int64) string {
	return fmt.Sprintf("%s%d", redisBillingBalanceKeyPrefix, userID)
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
	BalanceKeysDeleted      int  `json:"balance_keys_deleted"`
	BalanceKeysAdjusted     int  `json:"balance_keys_adjusted"`
	BalanceKeysMissing      int  `json:"balance_keys_missing"`
	QuotaKeysDeleted        int  `json:"quota_keys_deleted"`
	QuotaKeysAdjusted       int  `json:"quota_keys_adjusted"`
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

// SyncRefundApply refreshes Redis after a committed positive refund:
//   - DEL billing:balance:<uid>
//   - DEL apikey:quota:{<keyID>}
//   - INCR apikey:auth:user_gen:<uid> + PUBLISH auth:cache:invalidate user:<uid>:<epoch>
//   - DEL apikey:auth:v<ver>:<hash> + PUBLISH auth:cache:invalidate <hash> (when key hashes are known)
func (s *RedisCacheSyncer) SyncRefundApply(
	ctx context.Context,
	users []UserBalanceDelta,
	keys []KeyQuotaDelta,
) (RedisSyncSummary, error) {
	if s == nil || s.rdb == nil {
		return RedisSyncSummary{Enabled: false}, nil
	}
	summary := RedisSyncSummary{Enabled: true}

	userIDs := make([]int64, 0, len(users))
	seenUsers := make(map[int64]struct{}, len(users))
	for _, u := range users {
		if u.UserID <= 0 || !u.Delta.IsPositive() {
			continue
		}
		if _, dup := seenUsers[u.UserID]; dup {
			continue
		}
		seenUsers[u.UserID] = struct{}{}
		userIDs = append(userIDs, u.UserID)
	}
	sort.Slice(userIDs, func(i, j int) bool { return userIDs[i] < userIDs[j] })

	for _, uid := range userIDs {
		deleted, err := s.rdb.Del(ctx, RedisBalanceKey(uid)).Result()
		if err != nil {
			return summary, fmt.Errorf("redis DEL %s: %w", RedisBalanceKey(uid), err)
		}
		summary.BalanceKeysDeleted += int(deleted)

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

		deleted, err := s.rdb.Del(ctx, RedisAPIKeyQuotaKey(k.APIKeyID)).Result()
		if err != nil {
			return summary, fmt.Errorf("redis DEL %s: %w", RedisAPIKeyQuotaKey(k.APIKeyID), err)
		}
		summary.QuotaKeysDeleted += int(deleted)

		if hash := strings.ToLower(strings.TrimSpace(k.KeyHash)); len(hash) == 64 {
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

// SyncRefundRollback refreshes Redis after a committed refund rollback:
//   - Relative Lua deduction with KEEPTTL on billing:balance:<uid> (NEVER DEL, NEVER SCAN)
//   - Relative Lua HINCRBYFLOAT on apikey:quota:{<keyID>} if present
//   - INCR apikey:auth:user_gen:<uid> + PUBLISH auth:cache:invalidate user:<uid>:<epoch>
//   - DEL apikey:auth:v<ver>:<hash> + PUBLISH auth:cache:invalidate <hash>
func (s *RedisCacheSyncer) SyncRefundRollback(
	ctx context.Context,
	users []UserBalanceDelta,
	keys []KeyQuotaDelta,
) (RedisSyncSummary, error) {
	if s == nil || s.rdb == nil {
		return RedisSyncSummary{Enabled: false}, nil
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
		res, err := rollbackBalanceRelativeDeductScript.Run(
			ctx,
			s.rdb,
			[]string{RedisBalanceKey(uid)},
			delta.StringFixed(BalancePrecision),
		).Int()
		if err != nil {
			return summary, fmt.Errorf("redis Lua relative deduct %s: %w", RedisBalanceKey(uid), err)
		}
		if res == 1 {
			summary.BalanceKeysAdjusted++
		} else {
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

	keyDeltas := make(map[int64]KeyQuotaDelta, len(keys))
	keyIDs := make([]int64, 0, len(keys))
	for _, k := range keys {
		if k.APIKeyID <= 0 {
			continue
		}
		cur, ok := keyDeltas[k.APIKeyID]
		if !ok {
			keyIDs = append(keyIDs, k.APIKeyID)
		}
		cur.APIKeyID = k.APIKeyID
		if cur.KeyHash == "" {
			cur.KeyHash = k.KeyHash
		}
		if k.Delta.IsPositive() {
			cur.Delta = cur.Delta.Add(k.Delta)
		}
		keyDeltas[k.APIKeyID] = cur
	}
	sort.Slice(keyIDs, func(i, j int) bool { return keyIDs[i] < keyIDs[j] })

	for _, kid := range keyIDs {
		item := keyDeltas[kid]
		if item.Delta.IsPositive() {
			res, err := rollbackQuotaRelativeIncrementScript.Run(
				ctx,
				s.rdb,
				[]string{RedisAPIKeyQuotaKey(kid)},
				RoundBalanceAmount(item.Delta).StringFixed(BalancePrecision),
			).Int()
			if err != nil {
				return summary, fmt.Errorf("redis Lua quota restore %s: %w", RedisAPIKeyQuotaKey(kid), err)
			}
			if res == 1 {
				summary.QuotaKeysAdjusted++
			}
		}
		if hash := strings.ToLower(strings.TrimSpace(item.KeyHash)); len(hash) == 64 {
			n, err := s.rdb.Del(ctx, RedisAuthCacheKey(hash), redisAPIKeyAuthLegacyPrefix+hash).Result()
			if err != nil {
				return summary, fmt.Errorf("redis DEL auth cache for key %d: %w", kid, err)
			}
			summary.AuthCacheEntriesDeleted += int(n)
			if err := s.rdb.Publish(ctx, redisAuthInvalidateChannel, hash).Err(); err != nil {
				return summary, fmt.Errorf("redis PUBLISH auth invalidation for key %d: %w", kid, err)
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
		h := strings.ToLower(strings.TrimSpace(raw))
		if len(h) != 64 {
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
