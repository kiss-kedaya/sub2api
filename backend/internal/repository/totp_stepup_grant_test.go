//go:build unit

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newStepUpGrantTestCache(t *testing.T) (service.TotpCache, *redis.Client, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return NewTotpCache(client), client, server
}

// 授权窗口必须是 5 分钟（与链上充值 crypto grant 对齐），而不是原来的 15 分钟。
func TestStepUpGrantTTLIsFiveMinutes(t *testing.T) {
	require.Equal(t, 5*time.Minute, service.StepUpGrantTTL)

	cache, _, _ := newStepUpGrantTestCache(t)
	ctx := context.Background()
	require.NoError(t, cache.SetStepUpGrant(ctx, 42, "session-a", service.FactorTOTP, service.StepUpGrantTTL))

	granted, err := cache.HasStepUpGrant(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.True(t, granted)

	remaining, ok, err := cache.StepUpGrantRemaining(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.True(t, ok, "刚签发的授权必须能读到剩余时间")
	require.Greater(t, remaining, 4*time.Minute+59*time.Second)
	require.LessOrEqual(t, remaining, 5*time.Minute)
}

// 边界：4:59 仍在窗口内（还能免验证码，剩余秒数 > 0）。
func TestStepUpGrantStillValidAtFourFiftyNine(t *testing.T) {
	cache, _, server := newStepUpGrantTestCache(t)
	ctx := context.Background()
	require.NoError(t, cache.SetStepUpGrant(ctx, 42, "session-a", service.FactorTOTP, service.StepUpGrantTTL))
	server.FastForward(4*time.Minute + 59*time.Second)

	granted, err := cache.HasStepUpGrant(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.True(t, granted, "4:59 时授权仍然有效")

	remaining, ok, err := cache.StepUpGrantRemaining(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.True(t, ok)
	require.Greater(t, remaining, time.Duration(0))
	require.LessOrEqual(t, remaining, 2*time.Second)
}

// 边界：5:01 已失效（必须重新输码，剩余时间读不到）。
func TestStepUpGrantInvalidAfterFiveMinutesOneSecond(t *testing.T) {
	cache, _, server := newStepUpGrantTestCache(t)
	ctx := context.Background()
	require.NoError(t, cache.SetStepUpGrant(ctx, 42, "session-a", service.FactorTOTP, service.StepUpGrantTTL))
	server.FastForward(5*time.Minute + time.Second)

	granted, err := cache.HasStepUpGrant(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.False(t, granted, "5:01 时授权必须失效")

	_, ok, err := cache.StepUpGrantRemaining(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.False(t, ok)
}

// 剩余时间必须随真实 TTL 递减，而不是每次都返回常量 5 分钟。
func TestStepUpGrantRemainingCountsDown(t *testing.T) {
	cache, _, server := newStepUpGrantTestCache(t)
	ctx := context.Background()
	require.NoError(t, cache.SetStepUpGrant(ctx, 42, "session-a", service.FactorTOTP, service.StepUpGrantTTL))

	server.FastForward(time.Minute)
	remaining, ok, err := cache.StepUpGrantRemaining(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.True(t, ok)
	require.Greater(t, remaining, 3*time.Minute+59*time.Second)
	require.LessOrEqual(t, remaining, 4*time.Minute)
}

// 没有授权时读不到剩余时间（前端不应显示跳过提示）。
func TestStepUpGrantRemainingMissing(t *testing.T) {
	cache, _, _ := newStepUpGrantTestCache(t)
	remaining, ok, err := cache.StepUpGrantRemaining(context.Background(), 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.False(t, ok)
	require.Zero(t, remaining)
}

// 授权 key 绑定用户+会话：其它会话读不到剩余窗口。
func TestStepUpGrantRemainingIsSessionBound(t *testing.T) {
	cache, _, _ := newStepUpGrantTestCache(t)
	ctx := context.Background()
	require.NoError(t, cache.SetStepUpGrant(ctx, 42, "session-a", service.FactorTOTP, service.StepUpGrantTTL))

	_, ok, err := cache.StepUpGrantRemaining(ctx, 42, "session-b", service.FactorTOTP)
	require.NoError(t, err)
	require.False(t, ok, "另一个会话不能看到该授权")

	_, ok, err = cache.StepUpGrantRemaining(ctx, 43, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.False(t, ok, "另一个用户不能看到该授权")
}

// 残留的无过期时间 key 属于异常状态：HasStepUpGrant 会看到 key 存在，但
// Remaining 必须按「无授权」处理，门控据此 fail-closed 拒绝，而不是放行。
func TestStepUpGrantRemainingRejectsNonExpiringKey(t *testing.T) {
	cache, client, _ := newStepUpGrantTestCache(t)
	ctx := context.Background()

	require.NoError(t, client.Set(ctx, totpStepUpKey(42, "session-a", service.FactorTOTP), "1", 0).Err())

	exists, err := cache.HasStepUpGrant(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.True(t, exists)

	_, ok, err := cache.StepUpGrantRemaining(ctx, 42, "session-a", service.FactorTOTP)
	require.NoError(t, err)
	require.False(t, ok, "无 TTL 的 key 不能当作有效授权")
}

func TestStepUpGrantHMACStrictAndDualRead(t *testing.T) {
	const testTOTPKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	t.Run("strict_mode_writes_signed_payload_and_rejects_unsigned_legacy_value", func(t *testing.T) {
		t.Setenv(StepUpHMACEnabledEnv, "true")
		t.Setenv(stepUpTOTPKeyEnv, testTOTPKey)

		cache, client, _ := newStepUpGrantTestCache(t)
		ctx := context.Background()

		require.NoError(t, cache.SetStepUpGrant(ctx, 42, "session-hmac", service.FactorTOTP, service.StepUpGrantTTL))

		rawVal, err := client.Get(ctx, totpStepUpKey(42, "session-hmac", service.FactorTOTP)).Result()
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(rawVal, "v1:"), "strict mode must store v1:<exp>:<hmac>, got %q", rawVal)
		require.Len(t, strings.Split(rawVal, ":"), 3)

		granted, err := cache.HasStepUpGrant(ctx, 42, "session-hmac", service.FactorTOTP)
		require.NoError(t, err)
		require.True(t, granted)

		remaining, ok, err := cache.StepUpGrantRemaining(ctx, 42, "session-hmac", service.FactorTOTP)
		require.NoError(t, err)
		require.True(t, ok)
		require.Greater(t, remaining, 4*time.Minute+50*time.Second)
		require.LessOrEqual(t, remaining, 5*time.Minute)

		// Forged unsigned "1" directly written into Redis MUST be rejected in strict mode.
		require.NoError(t, client.Set(ctx, totpStepUpKey(99, "forged-session", service.FactorTOTP), "1", 5*time.Minute).Err())
		forgedGranted, err := cache.HasStepUpGrant(ctx, 99, "forged-session", service.FactorTOTP)
		require.NoError(t, err)
		require.False(t, forgedGranted, "strict HMAC mode must reject unsigned '1' value")

		_, forgedOK, err := cache.StepUpGrantRemaining(ctx, 99, "forged-session", service.FactorTOTP)
		require.NoError(t, err)
		require.False(t, forgedOK, "strict HMAC mode must reject unsigned '1' in remaining check")
	})

	t.Run("rejects_tampered_cross_bound_and_expired_payloads", func(t *testing.T) {
		t.Setenv(StepUpHMACEnabledEnv, "true")
		t.Setenv(stepUpTOTPKeyEnv, testTOTPKey)

		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = client.Close() })

		now := time.Unix(1_800_000_000, 0)
		store := NewTotpCacheStore(client)
		store.now = func() time.Time { return now }
		ctx := context.Background()

		require.NoError(t, store.SetStepUpGrant(ctx, 42, "sess-1", service.FactorTOTP, 5*time.Minute))
		signed, err := client.Get(ctx, totpStepUpKey(42, "sess-1", service.FactorTOTP)).Result()
		require.NoError(t, err)

		// 1. Copy signed payload to another user -> MUST fail HMAC binding check.
		require.NoError(t, client.Set(ctx, totpStepUpKey(43, "sess-1", service.FactorTOTP), signed, 5*time.Minute).Err())
		granted, err := store.HasStepUpGrant(ctx, 43, "sess-1", service.FactorTOTP)
		require.NoError(t, err)
		require.False(t, granted, "copied grant must not validate for another user")

		// 2. Copy signed payload to another factor -> MUST fail HMAC binding check.
		require.NoError(t, client.Set(ctx, totpStepUpKey(42, "sess-1", service.FactorPasskey), signed, 5*time.Minute).Err())
		granted, err = store.HasStepUpGrant(ctx, 42, "sess-1", service.FactorPasskey)
		require.NoError(t, err)
		require.False(t, granted, "copied grant must not validate for another factor")

		// 3. Copy signed payload to another session -> MUST fail HMAC binding check.
		require.NoError(t, client.Set(ctx, totpStepUpKey(42, "sess-2", service.FactorTOTP), signed, 5*time.Minute).Err())
		granted, err = store.HasStepUpGrant(ctx, 42, "sess-2", service.FactorTOTP)
		require.NoError(t, err)
		require.False(t, granted, "copied grant must not validate for another session")

		// 4. Tamper with signature byte -> MUST fail.
		parts := strings.Split(signed, ":")
		tamperedSig := parts[2][:len(parts[2])-2] + "00"
		if tamperedSig == parts[2] {
			tamperedSig = parts[2][:len(parts[2])-2] + "ff"
		}
		tampered := parts[0] + ":" + parts[1] + ":" + tamperedSig
		require.NoError(t, client.Set(ctx, totpStepUpKey(42, "sess-tamper", service.FactorTOTP), tampered, 5*time.Minute).Err())
		granted, err = store.HasStepUpGrant(ctx, 42, "sess-tamper", service.FactorTOTP)
		require.NoError(t, err)
		require.False(t, granted)

		// 5. Attacker extends Redis TTL past signed exp -> MUST fail once clock reaches exp.
		require.NoError(t, client.Expire(ctx, totpStepUpKey(42, "sess-1", service.FactorTOTP), time.Hour).Err())
		rem, ok, err := store.StepUpGrantRemaining(ctx, 42, "sess-1", service.FactorTOTP)
		require.NoError(t, err)
		require.True(t, ok)
		require.LessOrEqual(t, rem, 5*time.Minute, "remaining duration must be capped by signed exp even if Redis TTL was extended")

		now = now.Add(5*time.Minute + time.Second)
		granted, err = store.HasStepUpGrant(ctx, 42, "sess-1", service.FactorTOTP)
		require.NoError(t, err)
		require.False(t, granted, "expired signed payload must be rejected even if Redis key still has TTL")
		_, ok, err = store.StepUpGrantRemaining(ctx, 42, "sess-1", service.FactorTOTP)
		require.NoError(t, err)
		require.False(t, ok)
	})

	t.Run("transition_dual_read_when_flag_disabled_reads_both_signed_and_legacy", func(t *testing.T) {
		t.Setenv(stepUpTOTPKeyEnv, testTOTPKey)

		cache, client, _ := newStepUpGrantTestCache(t)
		ctx := context.Background()

		// Phase 2 instance writes signed payload.
		t.Setenv(StepUpHMACEnabledEnv, "true")
		require.NoError(t, cache.SetStepUpGrant(ctx, 42, "sess-signed", service.FactorTOTP, service.StepUpGrantTTL))

		// Phase 1 / rolled-back instance (flag=false) writes "1" AND still verifies signed payloads.
		t.Setenv(StepUpHMACEnabledEnv, "false")
		require.NoError(t, cache.SetStepUpGrant(ctx, 42, "sess-legacy", service.FactorTOTP, service.StepUpGrantTTL))
		rawLegacy, err := client.Get(ctx, totpStepUpKey(42, "sess-legacy", service.FactorTOTP)).Result()
		require.NoError(t, err)
		require.Equal(t, "1", rawLegacy)

		legacyOK, err := cache.HasStepUpGrant(ctx, 42, "sess-legacy", service.FactorTOTP)
		require.NoError(t, err)
		require.True(t, legacyOK)

		signedOK, err := cache.HasStepUpGrant(ctx, 42, "sess-signed", service.FactorTOTP)
		require.NoError(t, err)
		require.True(t, signedOK, "dual-read mode must verify and accept v1 HMAC payloads")

		// Tampered v1 payload is STILL rejected even in dual-read mode.
		require.NoError(t, client.Set(ctx, totpStepUpKey(42, "sess-bad", service.FactorTOTP), "v1:9999999999:deadbeef", 5*time.Minute).Err())
		badOK, err := cache.HasStepUpGrant(ctx, 42, "sess-bad", service.FactorTOTP)
		require.NoError(t, err)
		require.False(t, badOK)
	})

	t.Run("falls_back_to_jwt_secret_and_fails_closed_without_any_key", func(t *testing.T) {
		t.Setenv(StepUpHMACEnabledEnv, "true")
		t.Setenv(stepUpTOTPKeyEnv, "")
		t.Setenv(stepUpJWTSecretEnv, "")

		server := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		ctx := context.Background()

		// Without any key, strict mode fails closed on write and read.
		noKeyCache := NewTotpCache(client)
		require.Error(t, noKeyCache.SetStepUpGrant(ctx, 1, "s", service.FactorTOTP, time.Minute))
		granted, err := noKeyCache.HasStepUpGrant(ctx, 1, "s", service.FactorTOTP)
		require.Error(t, err)
		require.False(t, granted)

		// Config-provided JWT secret works when TOTP_ENCRYPTION_KEY is absent.
		cfgCache := NewTotpCacheWithConfig(client, &config.Config{
			JWT: config.JWTConfig{Secret: "config-jwt-secret-for-stepup-hmac-32!!"},
		})
		require.NoError(t, cfgCache.SetStepUpGrant(ctx, 1, "s", service.FactorTOTP, time.Minute))
		granted, err = cfgCache.HasStepUpGrant(ctx, 1, "s", service.FactorTOTP)
		require.NoError(t, err)
		require.True(t, granted)
	})
}
