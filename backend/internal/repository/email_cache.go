package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	verifyCodeKeyPrefix          = "verify_code:"
	notifyVerifyKeyPrefix        = "notify_verify:"
	passwordResetKeyPrefix       = "password_reset:"
	passwordResetSentAtKeyPrefix = "password_reset_sent:"
	notifyCodeUserRateKeyPrefix  = "notify_code_user_rate:"
)

// verifyCodeKey generates the Redis key for email verification code.
// Email is lowercased for case-insensitive consistency.
func verifyCodeKey(email string) string {
	return verifyCodeKeyPrefix + strings.ToLower(email)
}

// notifyVerifyKey generates the Redis key for notify email verification code.
// Email is lowercased to prevent case-sensitive key mismatch (the business layer
// uses strings.EqualFold for comparison).
func notifyVerifyKey(email string) string {
	return notifyVerifyKeyPrefix + strings.ToLower(email)
}

// passwordResetKey generates the Redis key for password reset token.
func passwordResetKey(email string) string {
	return passwordResetKeyPrefix + strings.ToLower(email)
}

// passwordResetSentAtKey generates the Redis key for password reset email sent timestamp.
func passwordResetSentAtKey(email string) string {
	return passwordResetSentAtKeyPrefix + strings.ToLower(email)
}

type emailCache struct {
	rdb *redis.Client
}

func NewEmailCache(rdb *redis.Client) service.EmailCache {
	return &emailCache{rdb: rdb}
}

func (c *emailCache) GetVerificationCode(ctx context.Context, email string) (*service.VerificationCodeData, error) {
	key := verifyCodeKey(email)
	val, err := c.rdb.Get(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	var data service.VerificationCodeData
	if err := json.Unmarshal([]byte(val), &data); err != nil {
		return nil, err
	}
	return &data, nil
}

func (c *emailCache) SetVerificationCode(ctx context.Context, email string, data *service.VerificationCodeData, ttl time.Duration) error {
	key := verifyCodeKey(email)
	val, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, key, val, ttl).Err()
}

func (c *emailCache) DeleteVerificationCode(ctx context.Context, email string) error {
	key := verifyCodeKey(email)
	return c.rdb.Del(ctx, key).Err()
}

// Password reset token methods

func (c *emailCache) GetPasswordResetToken(ctx context.Context, email string) (*service.PasswordResetTokenData, error) {
	key := passwordResetKey(email)
	val, err := c.rdb.Get(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	var data service.PasswordResetTokenData
	if err := json.Unmarshal([]byte(val), &data); err != nil {
		return nil, err
	}
	return &data, nil
}

func (c *emailCache) SetPasswordResetToken(ctx context.Context, email string, data *service.PasswordResetTokenData, ttl time.Duration) error {
	key := passwordResetKey(email)
	val, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, key, val, ttl).Err()
}

func (c *emailCache) DeletePasswordResetToken(ctx context.Context, email string) error {
	key := passwordResetKey(email)
	return c.rdb.Del(ctx, key).Err()
}

// Password reset email cooldown methods

func (c *emailCache) IsPasswordResetEmailInCooldown(ctx context.Context, email string) bool {
	key := passwordResetSentAtKey(email)
	exists, err := c.rdb.Exists(ctx, key).Result()
	return err == nil && exists > 0
}

func (c *emailCache) SetPasswordResetEmailCooldown(ctx context.Context, email string, ttl time.Duration) error {
	key := passwordResetSentAtKey(email)
	return c.rdb.Set(ctx, key, "1", ttl).Err()
}

var releasePasswordResetCooldownScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

var deletePasswordResetTokenIfMatchScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then return 0 end
local ok, data = pcall(cjson.decode, raw)
if not ok or type(data) ~= 'table' or data.Token ~= ARGV[1] then
  return 0
end
return redis.call('DEL', KEYS[1])
`)

func (c *emailCache) AcquirePasswordResetEmailCooldown(ctx context.Context, email, ownerID string, ttl time.Duration) (bool, error) {
	key := passwordResetSentAtKey(email)
	return c.rdb.SetNX(ctx, key, ownerID, ttl).Result()
}

func (c *emailCache) ReleasePasswordResetEmailCooldown(ctx context.Context, email, ownerID string) error {
	key := passwordResetSentAtKey(email)
	return releasePasswordResetCooldownScript.Run(ctx, c.rdb, []string{key}, ownerID).Err()
}

func (c *emailCache) DeletePasswordResetTokenIfMatch(ctx context.Context, email, expectedToken string) error {
	key := passwordResetKey(email)
	return deletePasswordResetTokenIfMatchScript.Run(ctx, c.rdb, []string{key}, expectedToken).Err()
}

// consumePasswordResetTokenScript atomically verifies token + AdminIssued policy
// and deletes the token on match so concurrent requests cannot double-consume it.
// Return values: 1 = consumed, 0 = invalid/missing, -1 = disabled.
var consumePasswordResetTokenScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
local expected = ARGV[1]
local allowRegular = ARGV[2] == '1'
if not raw then
  if not allowRegular then return -1 end
  return 0
end
local ok, data = pcall(cjson.decode, raw)
if not ok or type(data) ~= 'table' or type(data.Token) ~= 'string' then
  if not allowRegular then return -1 end
  return 0
end
if not allowRegular and data.admin_issued ~= true then
  return -1
end
if data.Token ~= expected then
  if not allowRegular then return -1 end
  return 0
end
redis.call('DEL', KEYS[1])
return 1
`)

func (c *emailCache) ConsumePasswordResetTokenAtomic(ctx context.Context, email, token string, allowRegular bool) (int, error) {
	allowFlag := "0"
	if allowRegular {
		allowFlag = "1"
	}
	res, err := consumePasswordResetTokenScript.Run(ctx, c.rdb, []string{passwordResetKey(email)}, token, allowFlag).Int()
	if err != nil {
		return 0, err
	}
	return res, nil
}

// Notify email verification code methods

func (c *emailCache) GetNotifyVerifyCode(ctx context.Context, email string) (*service.VerificationCodeData, error) {
	key := notifyVerifyKey(email)
	val, err := c.rdb.Get(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	var data service.VerificationCodeData
	if err := json.Unmarshal([]byte(val), &data); err != nil {
		return nil, err
	}
	return &data, nil
}

func (c *emailCache) SetNotifyVerifyCode(ctx context.Context, email string, data *service.VerificationCodeData, ttl time.Duration) error {
	key := notifyVerifyKey(email)
	val, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, key, val, ttl).Err()
}

func (c *emailCache) DeleteNotifyVerifyCode(ctx context.Context, email string) error {
	key := notifyVerifyKey(email)
	return c.rdb.Del(ctx, key).Err()
}

// User-level rate limiting for notify email verification codes

func notifyCodeUserRateKey(userID int64) string {
	return notifyCodeUserRateKeyPrefix + fmt.Sprintf("%d", userID)
}

func (c *emailCache) IncrNotifyCodeUserRate(ctx context.Context, userID int64, window time.Duration) (int64, error) {
	key := notifyCodeUserRateKey(userID)
	count, err := c.rdb.Incr(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	// Always set TTL (idempotent) to avoid orphan keys if process crashes between INCR and EXPIRE.
	if err := c.rdb.Expire(ctx, key, window).Err(); err != nil {
		return count, fmt.Errorf("expire notify code rate key: %w", err)
	}
	return count, nil
}

func (c *emailCache) GetNotifyCodeUserRate(ctx context.Context, userID int64) (int64, error) {
	key := notifyCodeUserRateKey(userID)
	count, err := c.rdb.Get(ctx, key).Int64()
	if err != nil {
		return 0, err
	}
	return count, nil
}

// consumeVerifyCodeScript atomically compares the code, increments the attempt
// counter and deletes the code on success. The previous read-modify-write in
// the service allowed concurrent guesses to bypass the attempt limit.
var consumeVerifyCodeScript = redis.NewScript(`
local key = KEYS[1]
local code = ARGV[1]
local maxAttempts = tonumber(ARGV[2])
local raw = redis.call('GET', key)
if not raw then
  return {-1, 0}
end
local data = cjson.decode(raw)
local attempts = tonumber(data.Attempts) or 0
if attempts >= maxAttempts then
  return {-2, attempts}
end
if tostring(data.Code) == code then
  redis.call('DEL', key)
  return {1, 0}
end
attempts = attempts + 1
data.Attempts = attempts
local ttl = redis.call('PTTL', key)
if ttl <= 0 then
  ttl = 900000
end
redis.call('SET', key, cjson.encode(data), 'PX', ttl)
if attempts >= maxAttempts then
  return {-2, attempts}
end
return {0, attempts}
`)

// ConsumeVerificationCode returns 1 on success, 0 on mismatch, -1 when the
// code is absent and -2 when the attempt limit is reached.
func (c *emailCache) ConsumeVerificationCode(ctx context.Context, email, code string, maxAttempts int) (int, int, error) {
	result, err := consumeVerifyCodeScript.Run(ctx, c.rdb, []string{verifyCodeKey(email)}, code, maxAttempts).Int64Slice()
	if err != nil {
		return -1, 0, err
	}
	if len(result) != 2 {
		return -1, 0, fmt.Errorf("unexpected verify-code script result")
	}
	return int(result[0]), int(result[1]), nil
}

// appendTriedRelayScript atomically appends a delivered relay ID to the stored
// credential JSON ONLY when the key still exists and the stored credential
// matches the expected value. It preserves Attempts and remaining TTL and never
// recreates a consumed/expired entry.
var appendTriedRelayScript = redis.NewScript(`
local key = KEYS[1]
local field = ARGV[1]
local expected = ARGV[2]
local relayID = ARGV[3]
local maxTracked = tonumber(ARGV[4]) or 21
if expected == '' or relayID == '' then
  return 0
end
local raw = redis.call('GET', key)
if not raw then
  return 0
end
local ok, data = pcall(cjson.decode, raw)
if not ok or type(data) ~= 'table' then
  return 0
end
if tostring(data[field] or '') ~= expected then
  return 0
end
local existing = data['tried_relay_ids']
local out = {}
if type(existing) == 'table' then
  for _, v in ipairs(existing) do
    local s = string.lower(tostring(v or ''))
    if s ~= '' and s ~= relayID then
      table.insert(out, s)
    end
  end
end
table.insert(out, relayID)
while #out > maxTracked do
  table.remove(out, 1)
end
data['tried_relay_ids'] = out
local ttl = redis.call('PTTL', key)
if ttl == -2 or ttl == 0 then
  return 0
end
if ttl > 0 then
  redis.call('SET', key, cjson.encode(data), 'PX', ttl)
else
  redis.call('SET', key, cjson.encode(data))
end
return 1
`)

func (c *emailCache) AppendVerificationCodeTriedRelay(ctx context.Context, email, expectedCode, relayID string, maxTracked int) error {
	normRelay := strings.ToLower(strings.TrimSpace(relayID))
	if c == nil || c.rdb == nil || expectedCode == "" || normRelay == "" {
		return nil
	}
	if maxTracked <= 0 {
		maxTracked = 21
	}
	return appendTriedRelayScript.Run(ctx, c.rdb, []string{verifyCodeKey(email)}, "Code", expectedCode, normRelay, maxTracked).Err()
}

func (c *emailCache) AppendPasswordResetTokenTriedRelay(ctx context.Context, email, expectedToken, relayID string, maxTracked int) error {
	normRelay := strings.ToLower(strings.TrimSpace(relayID))
	if c == nil || c.rdb == nil || expectedToken == "" || normRelay == "" {
		return nil
	}
	if maxTracked <= 0 {
		maxTracked = 21
	}
	return appendTriedRelayScript.Run(ctx, c.rdb, []string{passwordResetKey(email)}, "Token", expectedToken, normRelay, maxTracked).Err()
}

// acquireEmailGuardScript atomically checks and acquires per-recipient cooldown,
// per-event cap, and global non-transactional daily cap across instances.
var acquireEmailGuardScript = redis.NewScript(`
local cdKey = KEYS[1]
local evKey = KEYS[2]
local glKey = KEYS[3]
local cdTTL = tonumber(ARGV[1]) or 0
local evTTL = tonumber(ARGV[2]) or 0
local evCap = tonumber(ARGV[3]) or 0
local glTTL = tonumber(ARGV[4]) or 0
local glCap = tonumber(ARGV[5]) or 0

if cdKey ~= '' and cdTTL > 0 then
  if redis.call('EXISTS', cdKey) == 1 then
    return {0, 'cooldown'}
  end
end
if evKey ~= '' and evCap > 0 and evTTL > 0 then
  local cur = tonumber(redis.call('GET', evKey)) or 0
  if cur >= evCap then
    return {0, 'event_cap'}
  end
end
if glKey ~= '' and glCap > 0 and glTTL > 0 then
  local cur = tonumber(redis.call('GET', glKey)) or 0
  if cur >= glCap then
    return {0, 'global_cap'}
  end
end

if cdKey ~= '' and cdTTL > 0 then
  redis.call('SET', cdKey, '1', 'PX', cdTTL)
end
if evKey ~= '' and evCap > 0 and evTTL > 0 then
  local c = redis.call('INCR', evKey)
  if c == 1 or redis.call('PTTL', evKey) <= 0 then
    redis.call('PEXPIRE', evKey, evTTL)
  end
end
if glKey ~= '' and glCap > 0 and glTTL > 0 then
  local c = redis.call('INCR', glKey)
  if c == 1 or redis.call('PTTL', glKey) <= 0 then
    redis.call('PEXPIRE', glKey, glTTL)
  end
end
return {1, 'ok'}
`)

// CheckAndAcquireEmailGuard implements the optional distributed email frequency guard.
func (c *emailCache) CheckAndAcquireEmailGuard(
	ctx context.Context,
	cooldownKey string,
	cooldownTTL time.Duration,
	eventCapKey string,
	eventCapWindow time.Duration,
	eventCap int,
	globalCapKey string,
	globalCapWindow time.Duration,
	globalCap int,
) (bool, string, error) {
	if c == nil || c.rdb == nil {
		return false, "", fmt.Errorf("redis client unavailable")
	}
	res, err := acquireEmailGuardScript.Run(
		ctx,
		c.rdb,
		[]string{cooldownKey, eventCapKey, globalCapKey},
		cooldownTTL.Milliseconds(),
		eventCapWindow.Milliseconds(),
		eventCap,
		globalCapWindow.Milliseconds(),
		globalCap,
	).Slice()
	if err != nil {
		return false, "", err
	}
	if len(res) != 2 {
		return false, "", fmt.Errorf("unexpected email guard script result")
	}
	allowedNum, ok1 := res[0].(int64)
	reason, ok2 := res[1].(string)
	if !ok1 || !ok2 {
		return false, "", fmt.Errorf("unexpected email guard script result types")
	}
	return allowedNum == 1, reason, nil
}
