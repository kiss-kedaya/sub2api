package repository

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

const (
	billingBalanceKeyPrefix              = "billing:balance:"
	billingBalanceDisabledKeyPrefix      = "billing:balance_disabled:"
	billingBalanceDisabledEpochKeyPrefix = "billing:balance_disabled_epoch:"
	billingSubsiteBonusKeyPrefix         = "billing:subsite_bonus:"
	billingSubsiteBonusEpochKeyPrefix    = "billing:subsite_bonus_epoch:"
	billingSubsiteBonusEpochTTLSeconds   = 86400
	billingSubKeyPrefix                  = "billing:sub:"
	billingRateLimitKeyPrefix            = "apikey:rate:"
	subCacheInvalidateChannel            = "subscription:cache:invalidate"
	billingCacheTTL                      = 5 * time.Minute
	billingCacheJitter                   = 30 * time.Second
	rateLimitCacheTTL                    = 7 * 24 * time.Hour // 7 days matches the longest window

	// Rate limit window durations — must match service.RateLimitWindow* constants.
	rateLimitWindow5h = 5 * time.Hour
	rateLimitWindow1d = 24 * time.Hour
	rateLimitWindow7d = 7 * 24 * time.Hour
)

// jitteredTTL 返回带随机抖动的 TTL，防止缓存雪崩
func jitteredTTL() time.Duration {
	// 只做“减法抖动”，确保实际 TTL 不会超过 billingCacheTTL（避免上界预期被打破）。
	if billingCacheJitter <= 0 {
		return billingCacheTTL
	}
	jitter := time.Duration(rand.IntN(int(billingCacheJitter)))
	return billingCacheTTL - jitter
}

// billingBalanceKey generates the Redis key for user balance cache.
func billingBalanceKey(userID int64) string {
	return fmt.Sprintf("%s%d", billingBalanceKeyPrefix, userID)
}

func billingBalanceDisabledKey(userID int64) string {
	return fmt.Sprintf("%s%d", billingBalanceDisabledKeyPrefix, userID)
}

func billingBalanceDisabledEpochKey(userID int64) string {
	return fmt.Sprintf("%s%d", billingBalanceDisabledEpochKeyPrefix, userID)
}

// billingSubsiteBonusKeys returns hash-tagged Redis keys for subsite bonus
// wallet balance cache and its invalidation epoch so Lua scripts execute in a
// single Redis Cluster slot.
func billingSubsiteBonusKeys(subsiteID, userID int64) (string, string) {
	return fmt.Sprintf("%s{%d:%d}", billingSubsiteBonusKeyPrefix, subsiteID, userID),
		fmt.Sprintf("%s{%d:%d}", billingSubsiteBonusEpochKeyPrefix, subsiteID, userID)
}

var invalidateSubsiteBonusBalanceScript = redis.NewScript(`
redis.call("INCR", KEYS[2])
redis.call("EXPIRE", KEYS[2], ARGV[1])
redis.call("DEL", KEYS[1])
return 1
`)

var setSubsiteBonusBalanceIfEpochScript = redis.NewScript(`
local cur = tonumber(redis.call("GET", KEYS[2]) or "0")
if cur ~= tonumber(ARGV[3]) then
    return 0
end
redis.call("SET", KEYS[1], ARGV[1], "PX", ARGV[2])
return 1
`)

// invalidateUserBalanceDisabledScript atomically advances the per-user
// invalidation epoch (persistent, no TTL) and deletes the cached freeze bit so
// any in-flight DB read that started before the freeze commit cannot repopulate
// a stale "0" after this invalidation.
var invalidateUserBalanceDisabledScript = redis.NewScript(`
redis.call("INCR", KEYS[2])
redis.call("DEL", KEYS[1])
return 1
`)

// setUserBalanceDisabledIfEpochScript writes the cached balance-freeze bit only
// if the per-user invalidation epoch is still equal to ARGV[3].
var setUserBalanceDisabledIfEpochScript = redis.NewScript(`
local cur = tonumber(redis.call("GET", KEYS[2]) or "0")
if cur ~= tonumber(ARGV[3]) then
    return 0
end
redis.call("SET", KEYS[1], ARGV[1], "PX", ARGV[2])
return 1
`)

var (
	_ service.UserBalanceDisabledCache      = (*billingCache)(nil)
	_ service.UserBalanceDisabledEpochCache = (*billingCache)(nil)
	_ service.SubsiteBonusBalanceCache      = (*billingCache)(nil)
)

func (c *billingCache) GetUserBalanceDisabled(ctx context.Context, userID int64) (bool, bool, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return false, false, nil
	}
	val, err := c.rdb.Get(ctx, billingBalanceDisabledKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return val == "1" || strings.EqualFold(val, "true"), true, nil
}

func (c *billingCache) SetUserBalanceDisabled(ctx context.Context, userID int64, disabled bool, ttl time.Duration) error {
	if c == nil || c.rdb == nil || userID <= 0 {
		return nil
	}
	if ttl <= 0 {
		ttl = jitteredTTL()
	}
	val := "0"
	if disabled {
		val = "1"
	}
	return c.rdb.Set(ctx, billingBalanceDisabledKey(userID), val, ttl).Err()
}

func (c *billingCache) DeleteUserBalanceDisabled(ctx context.Context, userID int64) error {
	if c == nil || c.rdb == nil || userID <= 0 {
		return nil
	}
	return c.rdb.Del(ctx, billingBalanceDisabledKey(userID)).Err()
}

func (c *billingCache) GetUserBalanceDisabledEpoch(ctx context.Context, userID int64) (int64, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return 0, nil
	}
	val, err := c.rdb.Get(ctx, billingBalanceDisabledEpochKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	ep, parseErr := strconv.ParseInt(val, 10, 64)
	if parseErr != nil {
		return 0, parseErr
	}
	return ep, nil
}

func (c *billingCache) SetUserBalanceDisabledIfEpoch(ctx context.Context, userID int64, disabled bool, expectedEpoch int64, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return false, nil
	}
	if ttl <= 0 {
		ttl = jitteredTTL()
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1000
	}
	val := "0"
	if disabled {
		val = "1"
	}
	res, err := setUserBalanceDisabledIfEpochScript.Run(
		ctx,
		c.rdb,
		[]string{billingBalanceDisabledKey(userID), billingBalanceDisabledEpochKey(userID)},
		val,
		ttlMs,
		expectedEpoch,
	).Int()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

func (c *billingCache) InvalidateUserBalanceDisabledAtomic(ctx context.Context, userID int64) error {
	if c == nil || c.rdb == nil || userID <= 0 {
		return nil
	}
	return invalidateUserBalanceDisabledScript.Run(
		ctx,
		c.rdb,
		[]string{billingBalanceDisabledKey(userID), billingBalanceDisabledEpochKey(userID)},
	).Err()
}

func (c *billingCache) GetSubsiteBonusBalance(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, bool, error) {
	if c == nil || c.rdb == nil || subsiteID <= 0 || userID <= 0 {
		return decimal.Zero, false, nil
	}
	balKey, _ := billingSubsiteBonusKeys(subsiteID, userID)
	val, err := c.rdb.Get(ctx, balKey).Result()
	if errors.Is(err, redis.Nil) {
		return decimal.Zero, false, nil
	}
	if err != nil {
		return decimal.Zero, false, err
	}
	parsed, parseErr := decimal.NewFromString(strings.TrimSpace(val))
	if parseErr != nil {
		return decimal.Zero, false, parseErr
	}
	return parsed, true, nil
}

func (c *billingCache) GetSubsiteBonusBalanceEpoch(ctx context.Context, subsiteID, userID int64) (int64, error) {
	if c == nil || c.rdb == nil || subsiteID <= 0 || userID <= 0 {
		return 0, nil
	}
	_, epochKey := billingSubsiteBonusKeys(subsiteID, userID)
	val, err := c.rdb.Get(ctx, epochKey).Result()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	ep, parseErr := strconv.ParseInt(val, 10, 64)
	if parseErr != nil {
		return 0, parseErr
	}
	return ep, nil
}

func (c *billingCache) SetSubsiteBonusBalanceIfEpoch(ctx context.Context, subsiteID, userID int64, balance decimal.Decimal, expectedEpoch int64, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil || subsiteID <= 0 || userID <= 0 {
		return false, nil
	}
	if ttl <= 0 {
		ttl = 15 * time.Second
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1000
	}
	balKey, epochKey := billingSubsiteBonusKeys(subsiteID, userID)
	res, err := setSubsiteBonusBalanceIfEpochScript.Run(
		ctx,
		c.rdb,
		[]string{balKey, epochKey},
		balance.String(),
		ttlMs,
		expectedEpoch,
	).Int()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

func (c *billingCache) InvalidateSubsiteBonusBalanceAtomic(ctx context.Context, subsiteID, userID int64) error {
	if c == nil || c.rdb == nil || subsiteID <= 0 || userID <= 0 {
		return nil
	}
	balKey, epochKey := billingSubsiteBonusKeys(subsiteID, userID)
	return invalidateSubsiteBonusBalanceScript.Run(
		ctx,
		c.rdb,
		[]string{balKey, epochKey},
		billingSubsiteBonusEpochTTLSeconds,
	).Err()
}

// billingSubKey generates the Redis key for subscription cache.
func billingSubKey(userID, groupID int64) string {
	return fmt.Sprintf("%s%d:%d", billingSubKeyPrefix, userID, groupID)
}

const (
	subFieldStatus       = "status"
	subFieldExpiresAt    = "expires_at"
	subFieldDailyUsage   = "daily_usage"
	subFieldWeeklyUsage  = "weekly_usage"
	subFieldMonthlyUsage = "monthly_usage"
	subFieldVersion      = "version"
)

// billingRateLimitKey generates the Redis key for API key rate limit cache.
func billingRateLimitKey(keyID int64) string {
	return fmt.Sprintf("%s%d", billingRateLimitKeyPrefix, keyID)
}

const (
	rateLimitFieldUsage5h  = "usage_5h"
	rateLimitFieldUsage1d  = "usage_1d"
	rateLimitFieldUsage7d  = "usage_7d"
	rateLimitFieldWindow5h = "window_5h"
	rateLimitFieldWindow1d = "window_1d"
	rateLimitFieldWindow7d = "window_7d"
)

var (
	setUserBalanceIfLowerScript = redis.NewScript(`
		local current = redis.call('GET', KEYS[1])
		if not current or tonumber(ARGV[1]) < tonumber(current) then
			redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
			return 1
		end
		return 0
	`)

	deductBalanceScript = redis.NewScript(`
		local current = redis.call('GET', KEYS[1])
		if current == false then
			return 0
		end
		local newVal = tonumber(current) - tonumber(ARGV[1])
		redis.call('SET', KEYS[1], newVal)
		redis.call('EXPIRE', KEYS[1], ARGV[2])
		return 1
	`)

	updateSubUsageScript = redis.NewScript(`
		local exists = redis.call('EXISTS', KEYS[1])
		if exists == 0 then
			return 0
		end
		local cost = tonumber(ARGV[1])
		redis.call('HINCRBYFLOAT', KEYS[1], 'daily_usage', cost)
		redis.call('HINCRBYFLOAT', KEYS[1], 'weekly_usage', cost)
		redis.call('HINCRBYFLOAT', KEYS[1], 'monthly_usage', cost)
		redis.call('EXPIRE', KEYS[1], ARGV[2])
		return 1
	`)

	// updateRateLimitUsageScript atomically increments all three rate limit usage counters
	// with window expiration checking. If a window has expired, its usage is reset to cost
	// (instead of accumulated) and the window timestamp is updated, matching the DB-side
	// IncrementRateLimitUsage semantics.
	//
	// ARGV: [1]=cost, [2]=ttl_seconds, [3]=now_unix, [4]=window_5h_seconds, [5]=window_1d_seconds, [6]=window_7d_seconds
	updateRateLimitUsageScript = redis.NewScript(`
		local exists = redis.call('EXISTS', KEYS[1])
		if exists == 0 then
			return 0
		end
		local cost = tonumber(ARGV[1])
		local now = tonumber(ARGV[3])
		local win5h = tonumber(ARGV[4])
		local win1d = tonumber(ARGV[5])
		local win7d = tonumber(ARGV[6])

		-- Helper: check if window is expired and update usage + window accordingly
		-- Returns nothing, modifies the hash in-place.
		local function update_window(usage_field, window_field, window_duration)
			local w = tonumber(redis.call('HGET', KEYS[1], window_field) or 0)
			if w == 0 or (now - w) >= window_duration then
				-- Window expired or never started: reset usage to cost, start new window
				redis.call('HSET', KEYS[1], usage_field, tostring(cost))
				redis.call('HSET', KEYS[1], window_field, tostring(now))
			else
				-- Window still valid: accumulate
				redis.call('HINCRBYFLOAT', KEYS[1], usage_field, cost)
			end
		end

		update_window('usage_5h', 'window_5h', win5h)
		update_window('usage_1d', 'window_1d', win1d)
		update_window('usage_7d', 'window_7d', win7d)
		redis.call('EXPIRE', KEYS[1], ARGV[2])
		return 1
	`)
)

type billingCache struct {
	rdb *redis.Client
}

func NewBillingCache(rdb *redis.Client) service.BillingCache {
	return &billingCache{rdb: rdb}
}

func (c *billingCache) GetUserBalance(ctx context.Context, userID int64) (float64, error) {
	key := billingBalanceKey(userID)
	val, err := c.rdb.Get(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(val, 64)
}

func (c *billingCache) SetUserBalance(ctx context.Context, userID int64, balance float64) error {
	key := billingBalanceKey(userID)
	return c.rdb.Set(ctx, key, balance, jitteredTTL()).Err()
}

// SetUserBalanceIfAbsent is used by cache-fill workers. A conditional write
// prevents a stale database read from overwriting a newer billing result.
func (c *billingCache) SetUserBalanceIfAbsent(ctx context.Context, userID int64, balance float64) error {
	key := billingBalanceKey(userID)
	_, err := c.rdb.SetNX(ctx, key, balance, jitteredTTL()).Result()
	return err
}

// SetUserBalanceIfLower atomically publishes a deduction result without
// allowing an older, larger balance to overwrite a newer one.
func (c *billingCache) SetUserBalanceIfLower(ctx context.Context, userID int64, balance float64) error {
	key := billingBalanceKey(userID)
	_, err := setUserBalanceIfLowerScript.Run(ctx, c.rdb, []string{key}, balance, int(jitteredTTL().Seconds())).Result()
	return err
}

func (c *billingCache) DeductUserBalance(ctx context.Context, userID int64, amount float64) error {
	key := billingBalanceKey(userID)
	_, err := deductBalanceScript.Run(ctx, c.rdb, []string{key}, amount, int(jitteredTTL().Seconds())).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		log.Printf("Warning: deduct balance cache failed for user %d: %v", userID, err)
		return err
	}
	return nil
}

func (c *billingCache) InvalidateUserBalance(ctx context.Context, userID int64) error {
	key := billingBalanceKey(userID)
	return c.rdb.Del(ctx, key).Err()
}

func (c *billingCache) GetSubscriptionCache(ctx context.Context, userID, groupID int64) (*service.SubscriptionCacheData, error) {
	key := billingSubKey(userID, groupID)
	result, err := c.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, redis.Nil
	}
	return c.parseSubscriptionCache(result)
}

func (c *billingCache) parseSubscriptionCache(data map[string]string) (*service.SubscriptionCacheData, error) {
	result := &service.SubscriptionCacheData{}

	result.Status = data[subFieldStatus]
	if result.Status == "" {
		return nil, errors.New("invalid cache: missing status")
	}

	expiresStr, ok := data[subFieldExpiresAt]
	if !ok || strings.TrimSpace(expiresStr) == "" {
		return nil, errors.New("invalid cache: missing expires_at")
	}
	expiresAt, err := strconv.ParseInt(expiresStr, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid cache: expires_at: %w", err)
	}
	result.ExpiresAt = time.Unix(expiresAt, 0)

	var parseErr error
	if result.DailyUsage, parseErr = parseBillingCacheFloat(data, subFieldDailyUsage); parseErr != nil {
		return nil, parseErr
	}
	if result.WeeklyUsage, parseErr = parseBillingCacheFloat(data, subFieldWeeklyUsage); parseErr != nil {
		return nil, parseErr
	}
	if result.MonthlyUsage, parseErr = parseBillingCacheFloat(data, subFieldMonthlyUsage); parseErr != nil {
		return nil, parseErr
	}
	versionStr, ok := data[subFieldVersion]
	if !ok || strings.TrimSpace(versionStr) == "" {
		return nil, errors.New("invalid cache: missing version")
	}
	if result.Version, parseErr = strconv.ParseInt(versionStr, 10, 64); parseErr != nil {
		return nil, fmt.Errorf("invalid cache: version: %w", parseErr)
	}

	return result, nil
}

func parseBillingCacheFloat(data map[string]string, field string) (float64, error) {
	raw, ok := data[field]
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, fmt.Errorf("invalid cache: missing %s", field)
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		if err == nil {
			err = errors.New("non-finite value")
		}
		return 0, fmt.Errorf("invalid cache: %s: %w", field, err)
	}
	return value, nil
}

func (c *billingCache) SetSubscriptionCache(ctx context.Context, userID, groupID int64, data *service.SubscriptionCacheData) error {
	if data == nil {
		return nil
	}

	key := billingSubKey(userID, groupID)

	fields := map[string]any{
		subFieldStatus:       data.Status,
		subFieldExpiresAt:    data.ExpiresAt.Unix(),
		subFieldDailyUsage:   data.DailyUsage,
		subFieldWeeklyUsage:  data.WeeklyUsage,
		subFieldMonthlyUsage: data.MonthlyUsage,
		subFieldVersion:      data.Version,
	}

	pipe := c.rdb.Pipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, jitteredTTL())
	_, err := pipe.Exec(ctx)
	return err
}

func (c *billingCache) UpdateSubscriptionUsage(ctx context.Context, userID, groupID int64, cost float64) error {
	key := billingSubKey(userID, groupID)
	_, err := updateSubUsageScript.Run(ctx, c.rdb, []string{key}, cost, int(jitteredTTL().Seconds())).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		log.Printf("Warning: update subscription usage cache failed for user %d group %d: %v", userID, groupID, err)
		return err
	}
	return nil
}

func (c *billingCache) InvalidateSubscriptionCache(ctx context.Context, userID, groupID int64) error {
	key := billingSubKey(userID, groupID)
	return c.rdb.Del(ctx, key).Err()
}

func (c *billingCache) PublishSubscriptionCacheInvalidation(ctx context.Context, cacheKey string) error {
	return c.rdb.Publish(ctx, subCacheInvalidateChannel, cacheKey).Err()
}

func (c *billingCache) SubscribeSubscriptionCacheInvalidation(ctx context.Context, handler func(cacheKey string)) error {
	pubsub := c.rdb.Subscribe(ctx, subCacheInvalidateChannel)

	_, err := pubsub.Receive(ctx)
	if err != nil {
		_ = pubsub.Close()
		return fmt.Errorf("subscribe to subscription cache invalidation: %w", err)
	}

	go func() {
		defer func() {
			if err := pubsub.Close(); err != nil {
				log.Printf("Warning: failed to close subscription cache invalidation pubsub: %v", err)
			}
		}()

		ch := pubsub.Channel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				if msg != nil {
					handler(msg.Payload)
				}
			}
		}
	}()

	return nil
}

func (c *billingCache) GetAPIKeyRateLimit(ctx context.Context, keyID int64) (*service.APIKeyRateLimitCacheData, error) {
	key := billingRateLimitKey(keyID)
	result, err := c.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, redis.Nil
	}
	return parseAPIKeyRateLimitCache(result)
}

func parseAPIKeyRateLimitCache(result map[string]string) (*service.APIKeyRateLimitCacheData, error) {
	data := &service.APIKeyRateLimitCacheData{}
	var parseErr error
	if data.Usage5h, parseErr = parseBillingCacheFloat(result, rateLimitFieldUsage5h); parseErr != nil {
		return nil, parseErr
	}
	if data.Usage1d, parseErr = parseBillingCacheFloat(result, rateLimitFieldUsage1d); parseErr != nil {
		return nil, parseErr
	}
	if data.Usage7d, parseErr = parseBillingCacheFloat(result, rateLimitFieldUsage7d); parseErr != nil {
		return nil, parseErr
	}
	if data.Window5h, parseErr = parseBillingCacheInt64(result, rateLimitFieldWindow5h); parseErr != nil {
		return nil, parseErr
	}
	if data.Window1d, parseErr = parseBillingCacheInt64(result, rateLimitFieldWindow1d); parseErr != nil {
		return nil, parseErr
	}
	if data.Window7d, parseErr = parseBillingCacheInt64(result, rateLimitFieldWindow7d); parseErr != nil {
		return nil, parseErr
	}
	return data, nil
}

func parseBillingCacheInt64(data map[string]string, field string) (int64, error) {
	raw, ok := data[field]
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, fmt.Errorf("invalid cache: missing %s", field)
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid cache: %s: %w", field, err)
	}
	return value, nil
}

func (c *billingCache) SetAPIKeyRateLimit(ctx context.Context, keyID int64, data *service.APIKeyRateLimitCacheData) error {
	if data == nil {
		return nil
	}
	key := billingRateLimitKey(keyID)
	fields := map[string]any{
		rateLimitFieldUsage5h:  data.Usage5h,
		rateLimitFieldUsage1d:  data.Usage1d,
		rateLimitFieldUsage7d:  data.Usage7d,
		rateLimitFieldWindow5h: data.Window5h,
		rateLimitFieldWindow1d: data.Window1d,
		rateLimitFieldWindow7d: data.Window7d,
	}
	pipe := c.rdb.Pipeline()
	pipe.HSet(ctx, key, fields)
	pipe.Expire(ctx, key, rateLimitCacheTTL)
	_, err := pipe.Exec(ctx)
	return err
}

func (c *billingCache) UpdateAPIKeyRateLimitUsage(ctx context.Context, keyID int64, cost float64) error {
	key := billingRateLimitKey(keyID)
	now := time.Now().Unix()
	_, err := updateRateLimitUsageScript.Run(ctx, c.rdb, []string{key},
		cost,
		int(rateLimitCacheTTL.Seconds()),
		now,
		int(rateLimitWindow5h.Seconds()),
		int(rateLimitWindow1d.Seconds()),
		int(rateLimitWindow7d.Seconds()),
	).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		log.Printf("Warning: update rate limit usage cache failed for api key %d: %v", keyID, err)
		return err
	}
	return nil
}

func (c *billingCache) InvalidateAPIKeyRateLimit(ctx context.Context, keyID int64) error {
	key := billingRateLimitKey(keyID)
	return c.rdb.Del(ctx, key).Err()
}

// ============================================
// user × platform quota 缓存
// ============================================

// userPlatformQuotaCacheKey 构造 Redis key
func userPlatformQuotaCacheKey(userID int64, platform string) string {
	return fmt.Sprintf("billing:user_platform_quota:%d:%s", userID, platform)
}

// parseUserPlatformQuotaHash 将 Redis HGETALL 返回的 map[string]string 反序列化为
// *service.UserPlatformQuotaCacheEntry。空 map（key 不存在）返回 nil。
// GetUserPlatformQuotaCache 和 BatchGetUserPlatformQuotaCache 共用此函数，确保解析逻辑一致。
func parseUserPlatformQuotaHash(m map[string]string) *service.UserPlatformQuotaCacheEntry {
	if len(m) == 0 {
		return nil
	}
	parseFloat := func(s string) float64 {
		if s == "" {
			return 0
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			log.Printf("billing_cache: corrupt quota usage field %q (using 0): %v", s, err)
			return 0
		}
		return f
	}
	parseFloatPtr := func(s string) *float64 {
		if s == "" {
			return nil
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil
		}
		return &f
	}
	parseTimePtr := func(s string) *time.Time {
		if s == "" {
			return nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil
		}
		t := time.Unix(n, 0).UTC()
		return &t
	}
	parseInt64 := func(s string) int64 {
		n, _ := strconv.ParseInt(s, 10, 64)
		return n
	}
	return &service.UserPlatformQuotaCacheEntry{
		DailyUsageUSD:      parseFloat(m["daily_usage"]),
		WeeklyUsageUSD:     parseFloat(m["weekly_usage"]),
		MonthlyUsageUSD:    parseFloat(m["monthly_usage"]),
		Version:            parseInt64(m["version"]),
		SchemaVersion:      parseInt64(m["schema_version"]),
		DailyLimitUSD:      parseFloatPtr(m["daily_limit"]),
		WeeklyLimitUSD:     parseFloatPtr(m["weekly_limit"]),
		MonthlyLimitUSD:    parseFloatPtr(m["monthly_limit"]),
		DailyWindowStart:   parseTimePtr(m["daily_window_start"]),
		WeeklyWindowStart:  parseTimePtr(m["weekly_window_start"]),
		MonthlyWindowStart: parseTimePtr(m["monthly_window_start"]),
	}
}

func (c *billingCache) GetUserPlatformQuotaCache(ctx context.Context, userID int64, platform string) (*service.UserPlatformQuotaCacheEntry, bool, error) {
	key := userPlatformQuotaCacheKey(userID, platform)
	m, err := c.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, false, err
	}
	entry := parseUserPlatformQuotaHash(m)
	if entry == nil {
		// 空 map → key 不存在 → MISS
		return nil, false, nil
	}
	return entry, true, nil
}

func formatUserPlatformQuotaFloatPtr(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', -1, 64)
}

func formatUserPlatformQuotaTimePtr(p *time.Time) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(p.Unix(), 10)
}

func (c *billingCache) SetUserPlatformQuotaCache(ctx context.Context, userID int64, platform string, entry *service.UserPlatformQuotaCacheEntry, ttl time.Duration) error {
	if entry == nil {
		return nil
	}
	key := userPlatformQuotaCacheKey(userID, platform)
	pipe := c.rdb.TxPipeline()

	pipe.HSet(ctx, key,
		"daily_usage", entry.DailyUsageUSD,
		"weekly_usage", entry.WeeklyUsageUSD,
		"monthly_usage", entry.MonthlyUsageUSD,
		"version", entry.Version,
		"schema_version", entry.SchemaVersion,
		"daily_limit", formatUserPlatformQuotaFloatPtr(entry.DailyLimitUSD),
		"weekly_limit", formatUserPlatformQuotaFloatPtr(entry.WeeklyLimitUSD),
		"monthly_limit", formatUserPlatformQuotaFloatPtr(entry.MonthlyLimitUSD),
		"daily_window_start", formatUserPlatformQuotaTimePtr(entry.DailyWindowStart),
		"weekly_window_start", formatUserPlatformQuotaTimePtr(entry.WeeklyWindowStart),
		"monthly_window_start", formatUserPlatformQuotaTimePtr(entry.MonthlyWindowStart),
	)
	pipe.Expire(ctx, key, ttl)
	_, err := pipe.Exec(ctx)
	return err
}

const userPlatformQuotaInvalidationTTL = 30 * time.Second

func userPlatformQuotaInvalidationKey(userID int64, platform string) string {
	return "billing:upq:inv:" + strconv.FormatInt(userID, 10) + ":" + platform
}

// setUserPlatformQuotaCacheIfAbsentOrOldSchemaScript atomically backfills a
// quota hash only when the key does not exist or holds an older schema version.
// For asynchronous unlimited sentinels (ARGV[13] == "1"), it also aborts when
// a recent admin invalidation marker (KEYS[2]) is present, so a queued sentinel
// can never resurrect a no-limit entry after an admin commits a quota and
// deletes the cache key.
//
// KEYS[1] = hash key, KEYS[2] = recent admin invalidation marker key
// ARGV[1..11] = hash fields, ARGV[12] = ttl millis, ARGV[13] = isSentinel ("1"/"0")
var setUserPlatformQuotaCacheIfAbsentOrOldSchemaScript = redis.NewScript(`
if ARGV[13] == "1" and redis.call("EXISTS", KEYS[2]) == 1 then
    return 0
end
if redis.call("EXISTS", KEYS[1]) == 1 then
    local ver = redis.call("HGET", KEYS[1], "schema_version")
    if ver ~= false and tonumber(ver) == tonumber(ARGV[5]) then
        return 0
    end
end
redis.call("HSET", KEYS[1],
    "daily_usage", ARGV[1],
    "weekly_usage", ARGV[2],
    "monthly_usage", ARGV[3],
    "version", ARGV[4],
    "schema_version", ARGV[5],
    "daily_limit", ARGV[6],
    "weekly_limit", ARGV[7],
    "monthly_limit", ARGV[8],
    "daily_window_start", ARGV[9],
    "weekly_window_start", ARGV[10],
    "monthly_window_start", ARGV[11]
)
redis.call("PEXPIRE", KEYS[1], ARGV[12])
if ARGV[13] == "0" then
    redis.call("DEL", KEYS[2])
end
return 1
`)

func (c *billingCache) SetUserPlatformQuotaCacheIfAbsent(
	ctx context.Context,
	userID int64,
	platform string,
	entry *service.UserPlatformQuotaCacheEntry,
	ttl time.Duration,
	isSentinel bool,
) (bool, error) {
	if entry == nil {
		return false, nil
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		return false, nil
	}
	sentinelFlag := "0"
	if isSentinel {
		sentinelFlag = "1"
	}
	key := userPlatformQuotaCacheKey(userID, platform)
	invKey := userPlatformQuotaInvalidationKey(userID, platform)
	res, err := setUserPlatformQuotaCacheIfAbsentOrOldSchemaScript.Run(ctx, c.rdb, []string{key, invKey},
		strconv.FormatFloat(entry.DailyUsageUSD, 'f', -1, 64),
		strconv.FormatFloat(entry.WeeklyUsageUSD, 'f', -1, 64),
		strconv.FormatFloat(entry.MonthlyUsageUSD, 'f', -1, 64),
		entry.Version,
		entry.SchemaVersion,
		formatUserPlatformQuotaFloatPtr(entry.DailyLimitUSD),
		formatUserPlatformQuotaFloatPtr(entry.WeeklyLimitUSD),
		formatUserPlatformQuotaFloatPtr(entry.MonthlyLimitUSD),
		formatUserPlatformQuotaTimePtr(entry.DailyWindowStart),
		formatUserPlatformQuotaTimePtr(entry.WeeklyWindowStart),
		formatUserPlatformQuotaTimePtr(entry.MonthlyWindowStart),
		ttlMs,
		sentinelFlag,
	).Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		return false, err
	}
	return res == 1, nil
}

// refreshExpiredUserPlatformQuotaCacheScript resets only the specific window(s)
// whose stored window_start still matches the observed expired timestamp.
// It leaves unexpired window usages, admin-updated limits, and deleted keys
// untouched so concurrent HINCRBYFLOAT increments or admin mutations are never
// overwritten.
//
// KEYS[1] = hash key
// ARGV[1] = expected schema_version
// ARGV[2] = resetDaily ("1"/"0"), ARGV[3] = expectedDailyStart, ARGV[4] = newDailyStart
// ARGV[5] = resetWeekly ("1"/"0"), ARGV[6] = expectedWeeklyStart, ARGV[7] = newWeeklyStart
// ARGV[8] = resetMonthly ("1"/"0"), ARGV[9] = expectedMonthlyStart, ARGV[10] = newMonthlyStart
// ARGV[11] = ttl millis
var refreshExpiredUserPlatformQuotaCacheScript = redis.NewScript(`
if redis.call("EXISTS", KEYS[1]) == 0 then
    return 0
end
local ver = redis.call("HGET", KEYS[1], "schema_version")
if ver == false or tonumber(ver) ~= tonumber(ARGV[1]) then
    return 0
end
local changed = 0
if ARGV[2] == "1" then
    local cur = redis.call("HGET", KEYS[1], "daily_window_start") or ""
    if cur == ARGV[3] then
        redis.call("HSET", KEYS[1], "daily_usage", "0", "daily_window_start", ARGV[4])
        changed = 1
    end
end
if ARGV[5] == "1" then
    local cur = redis.call("HGET", KEYS[1], "weekly_window_start") or ""
    if cur == ARGV[6] then
        redis.call("HSET", KEYS[1], "weekly_usage", "0", "weekly_window_start", ARGV[7])
        changed = 1
    end
end
if ARGV[8] == "1" then
    local cur = redis.call("HGET", KEYS[1], "monthly_window_start") or ""
    if cur == ARGV[9] then
        redis.call("HSET", KEYS[1], "monthly_usage", "0", "monthly_window_start", ARGV[10])
        changed = 1
    end
end
if changed == 1 then
    redis.call("HINCRBY", KEYS[1], "version", 1)
    redis.call("PEXPIRE", KEYS[1], ARGV[11])
end
return changed
`)

func (c *billingCache) RefreshExpiredUserPlatformQuotaCache(
	ctx context.Context,
	userID int64,
	platform string,
	req service.UserPlatformQuotaWindowRefresh,
	ttl time.Duration,
) (bool, error) {
	if !req.ResetDaily && !req.ResetWeekly && !req.ResetMonthly {
		return false, nil
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		return false, nil
	}
	boolFlag := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	key := userPlatformQuotaCacheKey(userID, platform)
	res, err := refreshExpiredUserPlatformQuotaCacheScript.Run(ctx, c.rdb, []string{key},
		service.UserPlatformQuotaCacheSchemaV1,
		boolFlag(req.ResetDaily), formatUserPlatformQuotaTimePtr(req.ExpectedDailyStart), formatUserPlatformQuotaTimePtr(req.NewDailyStart),
		boolFlag(req.ResetWeekly), formatUserPlatformQuotaTimePtr(req.ExpectedWeeklyStart), formatUserPlatformQuotaTimePtr(req.NewWeeklyStart),
		boolFlag(req.ResetMonthly), formatUserPlatformQuotaTimePtr(req.ExpectedMonthlyStart), formatUserPlatformQuotaTimePtr(req.NewMonthlyStart),
		ttlMs,
	).Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		return false, err
	}
	return res == 1, nil
}

func (c *billingCache) DeleteUserPlatformQuotaCache(ctx context.Context, userID int64, platform string) error {
	pipe := c.rdb.TxPipeline()
	pipe.Del(ctx, userPlatformQuotaCacheKey(userID, platform))
	pipe.Set(ctx, userPlatformQuotaInvalidationKey(userID, platform), "1", userPlatformQuotaInvalidationTTL)
	_, err := pipe.Exec(ctx)
	return err
}

// updateUserPlatformQuotaUsageScript 缓存累加：EXISTS + schema_version 双重守卫。
// 旧版 entry（schema_version != ARGV[3]，包括缺字段的 0 值）不参与累加，由上层走 DB fallback 后
// SetCache 重建为新版 entry —— 若此处仍累加，上层覆盖时会丢失这部分增量，导致 Redis usage 比真实偏小。
// key 不存在同样跳过（由下次 SetCache 重建）。
// KEYS[1] = hash key
// KEYS[2] = 脏集 key（dirty set）
// ARGV[1] = cost (string float)
// ARGV[2] = ttl seconds
// ARGV[3] = expected schema_version (Go 侧 UserPlatformQuotaCacheSchemaV1)
// ARGV[4] = dirty set member（空串则不 SADD）
// ARGV[5] = 脏集兜底 TTL 秒
var updateUserPlatformQuotaUsageScript = redis.NewScript(`
if redis.call("EXISTS", KEYS[1]) == 0 then
    return 0
end
local ver = redis.call("HGET", KEYS[1], "schema_version")
if ver == false or tonumber(ver) ~= tonumber(ARGV[3]) then
    return 0
end
redis.call("HINCRBYFLOAT", KEYS[1], "daily_usage", ARGV[1])
redis.call("HINCRBYFLOAT", KEYS[1], "weekly_usage", ARGV[1])
redis.call("HINCRBYFLOAT", KEYS[1], "monthly_usage", ARGV[1])
redis.call("HINCRBY", KEYS[1], "version", 1)
redis.call("EXPIRE", KEYS[1], ARGV[2])
if ARGV[4] ~= "" then
    redis.call("SADD", KEYS[2], ARGV[4])
    redis.call("EXPIRE", KEYS[2], ARGV[5])
end
return 1
`)

// userPlatformQuotaDirtySetKey 返回脏集（dirty set）的 Redis key。
// 使用与 userPlatformQuotaCacheKey 相同的前缀 "billing:"。
func userPlatformQuotaDirtySetKey() string { return "billing:" + "upq:dirty" }

// userPlatformQuotaDirtyTTLSeconds 脏集兜底 TTL（秒）：初始 SADD（Lua）与 Readd 共用，
// 确保 flusher 长期停摆时脏集最终过期；正常运行因持续 SADD 不断续期。
const userPlatformQuotaDirtyTTLSeconds = 86400

// userPlatformQuotaDirtyMember 构造脏集成员字符串 "userID:platform"。
func userPlatformQuotaDirtyMember(userID int64, platform string) string {
	return strconv.FormatInt(userID, 10) + ":" + platform
}

func (c *billingCache) IncrUserPlatformQuotaUsageCache(ctx context.Context, userID int64, platform string, cost float64, ttl time.Duration, markDirty bool) error {
	member := ""
	if markDirty {
		member = userPlatformQuotaDirtyMember(userID, platform)
	}
	_, err := updateUserPlatformQuotaUsageScript.Run(ctx, c.rdb,
		[]string{userPlatformQuotaCacheKey(userID, platform), userPlatformQuotaDirtySetKey()},
		strconv.FormatFloat(cost, 'f', -1, 64),
		int(ttl.Seconds()),
		service.UserPlatformQuotaCacheSchemaV1,
		member,
		userPlatformQuotaDirtyTTLSeconds,
	).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	return nil
}

// parseUserPlatformQuotaDirtyMember 将脏集成员字符串 "userID:platform" 解析为
// service.UserPlatformQuotaKey。解析失败返回 ok=false。
func parseUserPlatformQuotaDirtyMember(m string) (service.UserPlatformQuotaKey, bool) {
	parts := strings.SplitN(m, ":", 2)
	if len(parts) != 2 {
		return service.UserPlatformQuotaKey{}, false
	}
	uid, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return service.UserPlatformQuotaKey{}, false
	}
	return service.UserPlatformQuotaKey{UserID: uid, Platform: parts[1]}, true
}

// PopDirtyUserPlatformQuotaKeys 从脏集随机弹出最多 n 个 key。
// 脏集为空时返回 (nil, nil)。
func (c *billingCache) PopDirtyUserPlatformQuotaKeys(ctx context.Context, n int) ([]service.UserPlatformQuotaKey, error) {
	members, err := c.rdb.SPopN(ctx, userPlatformQuotaDirtySetKey(), int64(n)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	keys := make([]service.UserPlatformQuotaKey, 0, len(members))
	for _, m := range members {
		k, ok := parseUserPlatformQuotaDirtyMember(m)
		if !ok {
			log.Printf("billing_cache: skipping invalid dirty member %q", m)
			continue
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// ReaddDirtyUserPlatformQuotaKeys 将 keys 重新加入脏集（flush 失败时回填）。
// 通过 pipeline 同时执行 SAdd + Expire，确保 Readd 后脏集具有兜底 TTL。
// 空切片时直接返回 nil。
func (c *billingCache) ReaddDirtyUserPlatformQuotaKeys(ctx context.Context, keys []service.UserPlatformQuotaKey) error {
	if len(keys) == 0 {
		return nil
	}
	dirtyKey := userPlatformQuotaDirtySetKey()
	members := make([]any, len(keys))
	for i, k := range keys {
		members[i] = userPlatformQuotaDirtyMember(k.UserID, k.Platform)
	}
	pipe := c.rdb.Pipeline()
	pipe.SAdd(ctx, dirtyKey, members...)
	pipe.Expire(ctx, dirtyKey, userPlatformQuotaDirtyTTLSeconds*time.Second)
	_, err := pipe.Exec(ctx)
	return err
}

// BatchGetUserPlatformQuotaCache 通过 Pipeline 批量 HGETALL 获取多个 user×platform 的
// quota cache。返回切片与 keys 顺序、长度对齐；MISS 或解析失败位置返回 nil。
func (c *billingCache) BatchGetUserPlatformQuotaCache(ctx context.Context, keys []service.UserPlatformQuotaKey) ([]*service.UserPlatformQuotaCacheEntry, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	pipe := c.rdb.Pipeline()
	cmds := make([]*redis.MapStringStringCmd, len(keys))
	for i, k := range keys {
		cmds[i] = pipe.HGetAll(ctx, userPlatformQuotaCacheKey(k.UserID, k.Platform))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	results := make([]*service.UserPlatformQuotaCacheEntry, len(keys))
	for i, cmd := range cmds {
		m, err := cmd.Result()
		if err != nil {
			if !errors.Is(err, redis.Nil) {
				log.Printf("billing_cache: BatchGet HGETALL cmd[%d] failed: %v (skip, self-heal)", i, err)
			}
			// 单个命令失败 → 对应位置 nil，继续
			continue
		}
		results[i] = parseUserPlatformQuotaHash(m)
	}
	return results, nil
}

// PrefetchBillingEligibility fetches balance, optional user×platform quota, and
// optional API key rate-limit hashes in a single Redis pipeline round-trip.
func (c *billingCache) PrefetchBillingEligibility(
	ctx context.Context,
	userID int64,
	platform string,
	rateLimitKeyID int64,
) service.BillingEligibilityPrefetchResult {
	res := service.BillingEligibilityPrefetchResult{}
	if c == nil || c.rdb == nil {
		return res
	}
	pipe := c.rdb.Pipeline()
	balanceCmd := pipe.Get(ctx, billingBalanceKey(userID))
	fenceCmd := pipe.Exists(ctx, userBillingInflightScope.fenceKey(userID))
	var quotaCmd *redis.MapStringStringCmd
	if platform != "" {
		quotaCmd = pipe.HGetAll(ctx, userPlatformQuotaCacheKey(userID, platform))
	}
	var rateLimitCmd *redis.MapStringStringCmd
	if rateLimitKeyID > 0 {
		rateLimitCmd = pipe.HGetAll(ctx, billingRateLimitKey(rateLimitKeyID))
	}
	_, _ = pipe.Exec(ctx)

	res.BalanceFetched = true
	if val, err := balanceCmd.Result(); err != nil {
		res.BalanceErr = err
	} else if parsed, parseErr := strconv.ParseFloat(val, 64); parseErr != nil {
		res.BalanceErr = parseErr
	} else {
		res.Balance = parsed
	}

	res.InflightFenceChecked = true
	if exists, err := fenceCmd.Result(); err != nil {
		res.InflightFenceErr = err
	} else {
		res.InflightFenceActive = exists > 0
	}

	if quotaCmd != nil {
		res.QuotaFetched = true
		m, err := quotaCmd.Result()
		if err != nil {
			res.QuotaErr = err
		} else if entry := parseUserPlatformQuotaHash(m); entry != nil {
			res.QuotaEntry = entry
			res.QuotaFound = true
		}
	}

	if rateLimitCmd != nil {
		res.RateLimitFetched = true
		m, err := rateLimitCmd.Result()
		if err != nil {
			res.RateLimitErr = err
		} else if len(m) == 0 {
			res.RateLimitErr = redis.Nil
		} else {
			res.RateLimit, res.RateLimitErr = parseAPIKeyRateLimitCache(m)
		}
	}

	return res
}
