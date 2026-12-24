package repository

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	totpSetupKeyPrefix        = "totp:setup:"
	totpLoginKeyPrefix        = "totp:login:"
	totpAttemptsKeyPrefix     = "totp:attempts:"
	totpStepUpKeyPrefix       = "totp:stepup:"
	totpLoginReplayKeyPrefix  = "totp:login-replay:"
	admin2FAApprovalKeyPrefix = "totp:admin-approval:"
	totpAttemptsTTL           = 15 * time.Minute

	// StepUpHMACEnabledEnv enables signed HMAC-SHA256 payloads for totp:stepup:* keys
	// and rejects unsigned legacy "1" values. Default false for 2-phase blue-green rollout.
	StepUpHMACEnabledEnv     = "SECURITY_STEP_UP_HMAC_ENABLED"
	stepUpTOTPKeyEnv         = "TOTP_ENCRYPTION_KEY"
	stepUpJWTSecretEnv       = "JWT_SECRET"
	stepUpHMACPayloadVersion = "v1"
	stepUpHMACPayloadPrefix  = stepUpHMACPayloadVersion + ":"
	stepUpHMACInfo           = "sub2api/totp-stepup-grant/hmac-sha256/v1"
)

// TotpCache implements service.TotpCache using Redis
type TotpCache struct {
	rdb               *redis.Client
	totpEncryptionKey string
	jwtSecret         string
	now               func() time.Time
}

var (
	cryptoTotpAttemptScript = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
if redis.call('PTTL', KEYS[1]) < 0 then return -1 end
return n
`)
	cryptoTotpReleaseScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end
return 0
`)
)

var _ service.Admin2FAApprovalStore = (*TotpCache)(nil)

func (c *TotpCache) SetAdmin2FAApproval(ctx context.Context, userID int64, digest string, ttl time.Duration) error {
	if userID <= 0 || digest == "" || ttl <= 0 {
		return fmt.Errorf("invalid administrator two-factor authorization")
	}
	return c.rdb.Set(ctx, fmt.Sprintf("%s{%d}", admin2FAApprovalKeyPrefix, userID), digest, ttl).Err()
}

func (c *TotpCache) ConsumeAdmin2FAApproval(ctx context.Context, userID int64, digest string) (bool, error) {
	if userID <= 0 || digest == "" {
		return false, nil
	}
	consumed, err := cryptoTotpReleaseScript.Run(ctx, c.rdb, []string{fmt.Sprintf("%s{%d}", admin2FAApprovalKeyPrefix, userID)}, digest).Int()
	return consumed == 1, err
}

// MarkLoginCodeUsed 用 SETNX 记录登录动态码重放键：只有第一次写入成功，
// 之后的同一码（同用户+同时间步）在 TTL 内会被判定为重放。
func (c *TotpCache) MarkLoginCodeUsed(ctx context.Context, userID int64, codeDigest string, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil || userID <= 0 || codeDigest == "" || ttl <= 0 {
		return false, fmt.Errorf("invalid login code replay marker")
	}
	key := fmt.Sprintf("%s{%d}:%s", totpLoginReplayKeyPrefix, userID, codeDigest)
	return c.rdb.SetNX(ctx, key, "1", ttl).Result()
}

// NewTotpCache creates a new TOTP cache
func NewTotpCache(rdb *redis.Client) service.TotpCache {
	return NewTotpCacheStore(rdb)
}

// NewTotpCacheWithConfig creates a TOTP cache with optional config-sourced secret
// material for step-up HMAC signing/verification (env vars still take priority).
func NewTotpCacheWithConfig(rdb *redis.Client, cfg *config.Config) service.TotpCache {
	store := NewTotpCacheStore(rdb)
	if cfg != nil {
		if cfg.Totp.HasPersistentEncryptionKey() {
			store.totpEncryptionKey = strings.TrimSpace(cfg.Totp.EncryptionKey)
		}
		store.jwtSecret = strings.TrimSpace(cfg.JWT.Secret)
	}
	return store
}

// NewTotpCacheStore 返回具体类型：需要 step-up 授权撤销（break-glass 重置 2FA）
// 或其它 TotpCache 接口之外能力的装配点用它，避免调用方再做类型断言。
func NewTotpCacheStore(rdb *redis.Client) *TotpCache {
	return &TotpCache{rdb: rdb}
}

func (c *TotpCache) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func isStepUpHMACEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(StepUpHMACEnabledEnv))) {
	case "true", "1":
		return true
	default:
		return false
	}
}

func (c *TotpCache) stepUpHMACKey() ([]byte, error) {
	if raw := strings.TrimSpace(os.Getenv(stepUpTOTPKeyEnv)); raw != "" {
		return deriveStepUpHMACKey(raw, true)
	}
	if c != nil && strings.TrimSpace(c.totpEncryptionKey) != "" {
		return deriveStepUpHMACKey(strings.TrimSpace(c.totpEncryptionKey), true)
	}
	if raw := strings.TrimSpace(os.Getenv(stepUpJWTSecretEnv)); raw != "" {
		return deriveStepUpHMACKey(raw, false)
	}
	if c != nil && strings.TrimSpace(c.jwtSecret) != "" {
		return deriveStepUpHMACKey(strings.TrimSpace(c.jwtSecret), false)
	}
	return nil, fmt.Errorf("step-up grant HMAC key unavailable: set %s or %s", stepUpTOTPKeyEnv, stepUpJWTSecretEnv)
}

func deriveStepUpHMACKey(secret string, allowHexDecode bool) ([]byte, error) {
	ikm := []byte(secret)
	if allowHexDecode && len(secret) == 64 {
		if decoded, err := hex.DecodeString(secret); err == nil && len(decoded) == 32 {
			ikm = decoded
		}
	}
	derived, err := hkdf.Key(sha256.New, ikm, nil, stepUpHMACInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("derive step-up grant HMAC key: %w", err)
	}
	return derived, nil
}

func computeStepUpGrantHMACBytes(key []byte, userID int64, factor service.Factor, sessionKey string, expUnix int64) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%d|%s|%s|%d", userID, factor, sessionKey, expUnix)
	return mac.Sum(nil)
}

func (c *TotpCache) formatStepUpGrantValue(userID int64, sessionKey string, factor service.Factor, ttl time.Duration) (string, error) {
	if !isStepUpHMACEnabled() {
		return "1", nil
	}
	key, err := c.stepUpHMACKey()
	if err != nil {
		return "", err
	}
	exp := c.currentTime().Add(ttl)
	expUnix := exp.Unix()
	if exp.Nanosecond() > 0 {
		expUnix++
	}
	sig := hex.EncodeToString(computeStepUpGrantHMACBytes(key, userID, factor, sessionKey, expUnix))
	return fmt.Sprintf("%s%d:%s", stepUpHMACPayloadPrefix, expUnix, sig), nil
}

func (c *TotpCache) verifyStepUpGrantValue(raw string, userID int64, sessionKey string, factor service.Factor) (time.Time, bool, bool, error) {
	strict := isStepUpHMACEnabled()
	if strings.HasPrefix(raw, stepUpHMACPayloadPrefix) {
		key, err := c.stepUpHMACKey()
		if err != nil {
			return time.Time{}, false, false, err
		}
		parts := strings.Split(raw, ":")
		if len(parts) != 3 || parts[0] != stepUpHMACPayloadVersion {
			return time.Time{}, false, false, nil
		}
		expUnix, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || expUnix <= 0 {
			return time.Time{}, false, false, nil
		}
		gotMAC, err := hex.DecodeString(parts[2])
		if err != nil || len(gotMAC) != sha256.Size {
			return time.Time{}, false, false, nil
		}
		expectedMAC := computeStepUpGrantHMACBytes(key, userID, factor, sessionKey, expUnix)
		if !hmac.Equal(gotMAC, expectedMAC) {
			return time.Time{}, false, false, nil
		}
		expAt := time.Unix(expUnix, 0)
		if !c.currentTime().Before(expAt) {
			return time.Time{}, false, false, nil
		}
		return expAt, true, true, nil
	}
	if strict {
		if _, err := c.stepUpHMACKey(); err != nil {
			return time.Time{}, false, false, err
		}
		// Reject unsigned legacy "1" or arbitrary strings when strict HMAC mode is enabled.
		return time.Time{}, false, false, nil
	}
	// Transition dual-read mode (SECURITY_STEP_UP_HMAC_ENABLED=false): accept legacy "1".
	return time.Time{}, false, raw == "1", nil
}

// GetSetupSession retrieves a TOTP setup session
func (c *TotpCache) GetSetupSession(ctx context.Context, userID int64) (*service.TotpSetupSession, error) {
	key := fmt.Sprintf("%s%d", totpSetupKeyPrefix, userID)
	data, err := c.rdb.Get(ctx, key).Bytes()
	if err != nil {
		if err == redis.Nil {
			return nil, nil
		}
		return nil, fmt.Errorf("get setup session: %w", err)
	}

	var session service.TotpSetupSession
	if err := json.Unmarshal(data, &session); err != nil {
		return nil, fmt.Errorf("unmarshal setup session: %w", err)
	}

	return &session, nil
}

// SetSetupSession stores a TOTP setup session
func (c *TotpCache) SetSetupSession(ctx context.Context, userID int64, session *service.TotpSetupSession, ttl time.Duration) error {
	key := fmt.Sprintf("%s%d", totpSetupKeyPrefix, userID)
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("marshal setup session: %w", err)
	}

	if err := c.rdb.Set(ctx, key, data, ttl).Err(); err != nil {
		return fmt.Errorf("set setup session: %w", err)
	}

	return nil
}

// DeleteSetupSession deletes a TOTP setup session
func (c *TotpCache) DeleteSetupSession(ctx context.Context, userID int64) error {
	key := fmt.Sprintf("%s%d", totpSetupKeyPrefix, userID)
	return c.rdb.Del(ctx, key).Err()
}

// GetLoginSession retrieves a TOTP login session
func (c *TotpCache) GetLoginSession(ctx context.Context, tempToken string) (*service.TotpLoginSession, error) {
	key := totpLoginKeyPrefix + tempToken
	data, err := c.rdb.Get(ctx, key).Bytes()
	if err != nil {
		if err == redis.Nil {
			return nil, nil
		}
		return nil, fmt.Errorf("get login session: %w", err)
	}

	var session service.TotpLoginSession
	if err := json.Unmarshal(data, &session); err != nil {
		return nil, fmt.Errorf("unmarshal login session: %w", err)
	}

	return &session, nil
}

// SetLoginSession stores a TOTP login session
func (c *TotpCache) SetLoginSession(ctx context.Context, tempToken string, session *service.TotpLoginSession, ttl time.Duration) error {
	key := totpLoginKeyPrefix + tempToken
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("marshal login session: %w", err)
	}

	if err := c.rdb.Set(ctx, key, data, ttl).Err(); err != nil {
		return fmt.Errorf("set login session: %w", err)
	}

	return nil
}

// DeleteLoginSession deletes a TOTP login session
func (c *TotpCache) DeleteLoginSession(ctx context.Context, tempToken string) error {
	key := totpLoginKeyPrefix + tempToken
	return c.rdb.Del(ctx, key).Err()
}

// IncrementVerifyAttempts increments the verify attempt counter
func (c *TotpCache) IncrementVerifyAttempts(ctx context.Context, userID int64) (int, error) {
	key := fmt.Sprintf("%s%d", totpAttemptsKeyPrefix, userID)

	// Use pipeline for atomic increment and set TTL
	pipe := c.rdb.Pipeline()
	incrCmd := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, totpAttemptsTTL)

	if _, err := pipe.Exec(ctx); err != nil {
		return 0, fmt.Errorf("increment verify attempts: %w", err)
	}

	count, err := incrCmd.Result()
	if err != nil {
		return 0, fmt.Errorf("get increment result: %w", err)
	}

	return int(count), nil
}

// GetVerifyAttempts gets the current verify attempt count
func (c *TotpCache) GetVerifyAttempts(ctx context.Context, userID int64) (int, error) {
	key := fmt.Sprintf("%s%d", totpAttemptsKeyPrefix, userID)
	count, err := c.rdb.Get(ctx, key).Int()
	if err != nil {
		if err == redis.Nil {
			return 0, nil
		}
		return 0, fmt.Errorf("get verify attempts: %w", err)
	}
	return count, nil
}

// ClearVerifyAttempts clears the verify attempt counter
func (c *TotpCache) ClearVerifyAttempts(ctx context.Context, userID int64) error {
	key := fmt.Sprintf("%s%d", totpAttemptsKeyPrefix, userID)
	return c.rdb.Del(ctx, key).Err()
}

func (c *TotpCache) IncrementCryptoAttempt(ctx context.Context, key string, ttl time.Duration) (int, error) {
	count, err := cryptoTotpAttemptScript.Run(ctx, c.rdb, []string{key}, ttl.Milliseconds()).Int()
	if err != nil {
		return 0, fmt.Errorf("increment crypto TOTP attempts: %w", err)
	}
	return count, nil
}

func (c *TotpCache) SetCryptoValueIfAbsent(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	return c.rdb.SetNX(ctx, key, value, ttl).Result()
}

func (c *TotpCache) CryptoValueExists(ctx context.Context, key string) (bool, error) {
	count, err := c.rdb.Exists(ctx, key).Result()
	return count != 0, err
}

// CryptoGrantRevocationTimes returns the latest logout timestamps. Missing
// tombstones are zero; malformed values and Redis failures deny grant use.
func (c *TotpCache) CryptoGrantRevocationTimes(ctx context.Context, userID int64, sessionID string) (int64, int64, error) {
	keys := []string{service.CryptoGrantUserRevocationKey(userID), service.CryptoGrantSessionRevocationKey(sessionID)}
	values, err := c.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return 0, 0, fmt.Errorf("read payment grant revocations: %w", err)
	}
	if len(values) != 2 {
		return 0, 0, fmt.Errorf("invalid payment grant revocation response")
	}
	var times [2]int64
	for index, value := range values {
		if value == nil {
			continue
		}
		raw, ok := value.(string)
		if !ok {
			return 0, 0, fmt.Errorf("invalid payment grant revocation")
		}
		if _, err := fmt.Sscan(raw, &times[index]); err != nil || times[index] <= 0 || fmt.Sprint(times[index]) != raw {
			return 0, 0, fmt.Errorf("invalid payment grant revocation")
		}
	}
	return times[0], times[1], nil
}

func (c *TotpCache) ReleaseCryptoValue(ctx context.Context, key, value string) error {
	return cryptoTotpReleaseScript.Run(ctx, c.rdb, []string{key}, value).Err()
}

// totpStepUpKey 按「用户 + 会话 + 因子」隔离 step-up 授权：
// 同一会话里 TOTP 与 Passkey 各有一枚 5 分钟授权，互不覆盖。
func totpStepUpKey(userID int64, sessionKey string, factor service.Factor) string {
	return fmt.Sprintf("%s%d:%s:%s", totpStepUpKeyPrefix, userID, factor, sessionKey)
}

// totpStepUpLegacyKey 是 #561 之前的旧布局（没有因子维度）。滚动发布期间旧二进制
// 仍按它读写授权，所以撤销时必须一并删除。
func totpStepUpLegacyKey(userID int64, sessionKey string) string {
	return fmt.Sprintf("%s%d:%s", totpStepUpKeyPrefix, userID, sessionKey)
}

// TotpStepUpGrantKeys 列出某用户在某个会话下全部可能存在的 step-up 授权键：
// 每个受支持因子各一枚，外加旧布局键。break-glass 重置 2FA 用它撤销授权：
// 只能按会话键枚举，不能 SCAN Redis；键格式因此只在本文件定义一份。
func TotpStepUpGrantKeys(userID int64, sessionKey string) []string {
	factors := service.AllFactors()
	keys := make([]string, 0, len(factors)+1)
	for _, factor := range factors {
		keys = append(keys, totpStepUpKey(userID, sessionKey, factor))
	}
	return append(keys, totpStepUpLegacyKey(userID, sessionKey))
}

// RevokeStepUpGrantsForUser 撤销某用户全部会话、全部因子的 step-up 授权。
//
// 与 RevokeTwoFactorGrantsForUser 的区别：后者撤销的是登录用的 2FA 凭证
// （two_factor_grant:*，按用户索引集合删除），而 step-up 的 5 分钟免验证窗口
// 是按「用户 + 会话 + 因子」存的（totp:stepup:*），删前者不会让后者失效。
// 管理员破玻璃重置 2FA 必须两者都撤销，否则重置前刚过 2FA 的那台浏览器还能
// 在 5 分钟内继续跑敏感操作。
//
// 会话键来源：
//   - 遗留会话键 u<uid>（无会话绑定的旧 JWT）；
//   - 该用户每个 refresh token 的 FamilyID（当前会话）。只按用户索引集合列举，
//     绝不 SCAN 整库。
func (c *TotpCache) RevokeStepUpGrantsForUser(ctx context.Context, userID int64, sessionKeys []string) (int64, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return 0, fmt.Errorf("invalid step-up grant user")
	}
	seen := make(map[string]struct{}, len(sessionKeys)+1)
	sessions := make([]string, 0, len(sessionKeys)+1)
	addSession := func(key string) {
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		sessions = append(sessions, key)
	}
	addSession(fmt.Sprintf("u%d", userID))
	for _, key := range sessionKeys {
		addSession(key)
	}

	keys := make([]string, 0, len(sessions)*len(service.AllFactors()))
	for _, session := range sessions {
		keys = append(keys, TotpStepUpGrantKeys(userID, session)...)
	}
	// 旧二进制会在滚动发布期间按旧布局读写，键清单里已包含旧布局；
	// 这里一次性 DEL（键数量 = 会话数 × (因子数+1)，极小，不需要分块）。
	if _, err := c.rdb.Del(ctx, keys...).Result(); err != nil {
		return 0, fmt.Errorf("delete step-up grants: %w", err)
	}
	return int64(len(keys)), nil
}

// SetStepUpGrant 记录一次某因子的 step-up 验证通过（sudo 窗口），绑定用户+会话+因子。
func (c *TotpCache) SetStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor service.Factor, ttl time.Duration) error {
	if !factor.Valid() || userID <= 0 || sessionKey == "" || ttl <= 0 {
		return fmt.Errorf("invalid step-up grant")
	}
	value, err := c.formatStepUpGrantValue(userID, sessionKey, factor, ttl)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, totpStepUpKey(userID, sessionKey, factor), value, ttl).Err()
}

// HasStepUpGrant 检查某因子的 step-up 授权是否仍在有效期内。
func (c *TotpCache) HasStepUpGrant(ctx context.Context, userID int64, sessionKey string, factor service.Factor) (bool, error) {
	if !factor.Valid() {
		return false, fmt.Errorf("invalid step-up factor")
	}
	if isStepUpHMACEnabled() {
		if _, err := c.stepUpHMACKey(); err != nil {
			return false, err
		}
	}
	raw, err := c.rdb.Get(ctx, totpStepUpKey(userID, sessionKey, factor)).Result()
	if err != nil {
		if err == redis.Nil {
			return false, nil
		}
		return false, fmt.Errorf("get step-up grant: %w", err)
	}
	_, _, valid, verifyErr := c.verifyStepUpGrantValue(raw, userID, sessionKey, factor)
	if verifyErr != nil {
		return false, verifyErr
	}
	return valid, nil
}

// StepUpGrantRemaining 返回 step-up 授权的剩余有效期（Redis PTTL，毫秒精度）。
//
// 门控用它向响应头回传「还剩多少秒免授权」，所以必须读真实 TTL，不能拿
// StepUpGrantTTL 常量代替。key 不存在 → (0, false, nil)。PTTL 对没有过期时间
// 的 key 返回 -1：这种异常状态同样按「无授权」处理（fail-closed），绝不放行。
// 开启 HMAC 校验时同步校验载荷签名并按签发 exp 上限截断剩余时长，防止延长 TTL 绕过。
func (c *TotpCache) StepUpGrantRemaining(ctx context.Context, userID int64, sessionKey string, factor service.Factor) (time.Duration, bool, error) {
	if !factor.Valid() {
		return 0, false, fmt.Errorf("invalid step-up factor")
	}
	if isStepUpHMACEnabled() {
		if _, err := c.stepUpHMACKey(); err != nil {
			return 0, false, err
		}
	}
	key := totpStepUpKey(userID, sessionKey, factor)
	pipe := c.rdb.Pipeline()
	getCmd := pipe.Get(ctx, key)
	pttlCmd := pipe.PTTL(ctx, key)
	_, pipeErr := pipe.Exec(ctx)
	if pipeErr != nil && pipeErr != redis.Nil {
		return 0, false, fmt.Errorf("read step-up grant ttl: %w", pipeErr)
	}
	raw, getErr := getCmd.Result()
	if getErr != nil {
		if getErr == redis.Nil {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("read step-up grant value: %w", getErr)
	}
	ttl, pttlErr := pttlCmd.Result()
	if pttlErr != nil {
		if pttlErr == redis.Nil {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("read step-up grant ttl: %w", pttlErr)
	}
	if ttl <= 0 {
		return 0, false, nil
	}
	expAt, hasExp, valid, verifyErr := c.verifyStepUpGrantValue(raw, userID, sessionKey, factor)
	if verifyErr != nil {
		return 0, false, verifyErr
	}
	if !valid {
		return 0, false, nil
	}
	if hasExp {
		signedRemaining := expAt.Sub(c.currentTime())
		if signedRemaining <= 0 {
			return 0, false, nil
		}
		if signedRemaining < ttl {
			ttl = signedRemaining
		}
	}
	return ttl, true, nil
}
