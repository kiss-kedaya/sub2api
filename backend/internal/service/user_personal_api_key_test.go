//go:build unit

package service

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type memoryPersonalAPIKeyRepo struct {
	mu          sync.Mutex
	byUser      map[int64]*UserPersonalAPIKey
	byHash      map[string]*UserPersonalAPIKey
	touchCalls  int
	lastTouched *UserPersonalAPIKey
	touchDoneCh chan struct{}
}

func newMemoryPersonalAPIKeyRepo() *memoryPersonalAPIKeyRepo {
	return &memoryPersonalAPIKeyRepo{
		byUser:      make(map[int64]*UserPersonalAPIKey),
		byHash:      make(map[string]*UserPersonalAPIKey),
		touchDoneCh: make(chan struct{}, 8),
	}
}

func (r *memoryPersonalAPIKeyRepo) GetByUserID(_ context.Context, userID int64) (*UserPersonalAPIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.byUser[userID]
	if !ok {
		return nil, ErrUserPersonalAPIKeyNotFound
	}
	cp := *item
	return &cp, nil
}

func (r *memoryPersonalAPIKeyRepo) GetByHash(_ context.Context, keyHash string) (*UserPersonalAPIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.byHash[keyHash]
	if !ok {
		return nil, ErrUserPersonalAPIKeyNotFound
	}
	cp := *item
	return &cp, nil
}

func (r *memoryPersonalAPIKeyRepo) Upsert(_ context.Context, key *UserPersonalAPIKey) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, existed := r.byUser[key.UserID]
	if existed {
		delete(r.byHash, old.KeyHash)
	}
	cp := *key
	r.byUser[key.UserID] = &cp
	r.byHash[key.KeyHash] = &cp
	return existed, nil
}

func (r *memoryPersonalAPIKeyRepo) UpdatePermissions(_ context.Context, userID int64, allowAPIKeyWrite bool, updatedAt time.Time) (*UserPersonalAPIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.byUser[userID]
	if !ok {
		return nil, ErrUserPersonalAPIKeyNotFound
	}
	item.AllowAPIKeyWrite = allowAPIKeyWrite
	item.UpdatedAt = updatedAt.UTC()
	cp := *item
	return &cp, nil
}

func (r *memoryPersonalAPIKeyRepo) DeleteByUserID(_ context.Context, userID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, existed := r.byUser[userID]
	if !existed {
		return false, nil
	}
	delete(r.byUser, userID)
	delete(r.byHash, old.KeyHash)
	return true, nil
}

func (r *memoryPersonalAPIKeyRepo) TouchLastUsed(_ context.Context, userID int64, expectedHash, clientIP string, usedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.byUser[userID]
	if !ok || item.KeyHash != expectedHash {
		return nil
	}
	t := usedAt.UTC()
	item.LastUsedAt = &t
	item.LastUsedIP = clientIP
	r.touchCalls++
	cp := *item
	r.lastTouched = &cp
	select {
	case r.touchDoneCh <- struct{}{}:
	default:
	}
	return nil
}

func TestUserPersonalAPIKeyLifecycleAndHashAuth(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryPersonalAPIKeyRepo()
	svc := NewUserPersonalAPIKeyService(repo, nil)

	// 初始状态不存在，且兜底限流始终生效。
	status, err := svc.GetStatus(ctx, 42)
	require.NoError(t, err)
	require.False(t, status.Exists)
	require.Empty(t, status.KeyPrefix)
	require.Equal(t, UserPersonalAPIKeyFallbackReadRPM, status.RateLimitRPM)
	require.Equal(t, UserPersonalAPIKeyFallbackWriteRPM, status.WriteRateLimitRPM)

	// 创建密钥：默认只读（allow_api_key_write=false），返回一次明文，库内只存 SHA-256 哈希与脱敏前缀。
	plain1, status1, replaced1, err := svc.CreateOrRegenerate(ctx, 42, false)
	require.NoError(t, err)
	require.False(t, replaced1)
	require.True(t, IsUserPersonalAPIKeyFormat(plain1))
	require.True(t, strings.HasPrefix(plain1, UserPersonalAPIKeyPrefix))
	require.Len(t, plain1, UserPersonalAPIKeyLength)
	require.True(t, status1.Exists)
	require.False(t, status1.AllowAPIKeyWrite)
	require.NotEqual(t, plain1, status1.KeyPrefix)
	require.True(t, strings.Contains(status1.KeyPrefix, "..."))

	stored, err := repo.GetByUserID(ctx, 42)
	require.NoError(t, err)
	require.Equal(t, HashUserPersonalAPIKey(plain1), stored.KeyHash)
	require.NotEqual(t, plain1, stored.KeyHash)
	require.False(t, stored.AllowAPIKeyWrite)

	// GetStatus 永远不返回明文。
	statusAgain, err := svc.GetStatus(ctx, 42)
	require.NoError(t, err)
	require.True(t, statusAgain.Exists)
	require.False(t, statusAgain.AllowAPIKeyWrite)
	require.Equal(t, status1.KeyPrefix, statusAgain.KeyPrefix)

	// 原地开启与收回 API Key 写权限（不轮换密钥明文）。
	statusUpgraded, err := svc.UpdatePermissions(ctx, 42, true)
	require.NoError(t, err)
	require.True(t, statusUpgraded.AllowAPIKeyWrite)
	require.Equal(t, status1.KeyPrefix, statusUpgraded.KeyPrefix)

	authUpgraded, err := svc.Authenticate(ctx, plain1, "203.0.113.8")
	require.NoError(t, err)
	require.True(t, authUpgraded.AllowAPIKeyWrite)

	statusDowngraded, err := svc.UpdatePermissions(ctx, 42, false)
	require.NoError(t, err)
	require.False(t, statusDowngraded.AllowAPIKeyWrite)

	// 哈希鉴权成功，并异步去抖记录 last_used_at / last_used_ip。
	authRecord, err := svc.Authenticate(ctx, plain1, "203.0.113.9")
	require.NoError(t, err)
	require.Equal(t, int64(42), authRecord.UserID)
	require.False(t, authRecord.AllowAPIKeyWrite)

	select {
	case <-repo.touchDoneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected async TouchLastUsed to run")
	}
	repo.mu.Lock()
	require.Equal(t, 1, repo.touchCalls)
	require.Equal(t, "203.0.113.8", repo.lastTouched.LastUsedIP)
	repo.mu.Unlock()

	// 60 秒内重复鉴权不应再次写库（防止热行锁车队）。
	_, err = svc.Authenticate(ctx, plain1, "203.0.113.10")
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	repo.mu.Lock()
	require.Equal(t, 1, repo.touchCalls)
	repo.mu.Unlock()

	// 重置密钥并显式开启 API Key 写权限后，旧密钥立即失效，新密钥立即带写权限生效。
	plain2, status2, replaced2, err := svc.CreateOrRegenerate(ctx, 42, true)
	require.NoError(t, err)
	require.True(t, replaced2)
	require.True(t, status2.AllowAPIKeyWrite)
	require.NotEqual(t, plain1, plain2)
	require.NotEqual(t, status1.KeyPrefix, status2.KeyPrefix)

	_, err = svc.Authenticate(ctx, plain1, "203.0.113.9")
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyInvalid)

	authRecord2, err := svc.Authenticate(ctx, plain2, "198.51.100.7")
	require.NoError(t, err)
	require.Equal(t, int64(42), authRecord2.UserID)
	require.True(t, authRecord2.AllowAPIKeyWrite)

	select {
	case <-repo.touchDoneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected async TouchLastUsed to run after key regeneration")
	}

	// 删除密钥后立即失效，再更新权限返回 NotFound。
	deleted, err := svc.Delete(ctx, 42)
	require.NoError(t, err)
	require.True(t, deleted)

	_, err = svc.UpdatePermissions(ctx, 42, true)
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyNotFound)

	_, err = svc.Authenticate(ctx, plain2, "198.51.100.7")
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyInvalid)

	deletedAgain, err := svc.Delete(ctx, 42)
	require.NoError(t, err)
	require.False(t, deletedAgain)
}

func TestIsUserPersonalAPIKeyFormat(t *testing.T) {
	valid := UserPersonalAPIKeyPrefix + strings.Repeat("a1", 32)
	require.True(t, IsUserPersonalAPIKeyFormat(valid))
	require.False(t, IsUserPersonalAPIKeyFormat(""))
	require.False(t, IsUserPersonalAPIKeyFormat("adm_sc_"+strings.Repeat("a1", 32)))
	require.False(t, IsUserPersonalAPIKeyFormat("uak_short"))
	require.False(t, IsUserPersonalAPIKeyFormat(UserPersonalAPIKeyPrefix+strings.Repeat("A1", 32)))
	require.False(t, IsUserPersonalAPIKeyFormat(UserPersonalAPIKeyPrefix+strings.Repeat("zz", 32)))
}

type personalKeyFeatureSettingRepo struct {
	mu     sync.Mutex
	values map[string]string
}

func (r *personalKeyFeatureSettingRepo) Get(context.Context, string) (*Setting, error) {
	return nil, ErrSettingNotFound
}
func (r *personalKeyFeatureSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}
func (r *personalKeyFeatureSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
	return nil
}
func (r *personalKeyFeatureSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *personalKeyFeatureSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}
func (r *personalKeyFeatureSettingRepo) GetAll(context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.values))
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}
func (r *personalKeyFeatureSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

func TestUserPersonalAPIKeyService_DisabledByFeatureToggle(t *testing.T) {
	ctx := context.Background()
	repo := newMemoryPersonalAPIKeyRepo()
	settingRepo := &personalKeyFeatureSettingRepo{values: map[string]string{
		SettingKeyPersonalAPIKeyEnabled: "true",
	}}
	settingSvc := NewSettingService(settingRepo, nil)
	svc := NewUserPersonalAPIKeyService(repo, settingSvc)

	// Enabled: create & authenticate works.
	plain, _, _, err := svc.CreateOrRegenerate(ctx, 42, false)
	require.NoError(t, err)
	rec, err := svc.Authenticate(ctx, plain, "203.0.113.1")
	require.NoError(t, err)
	require.Equal(t, int64(42), rec.UserID)

	// Disabled: all lifecycle & auth entry points return ErrUserPersonalAPIKeyDisabled.
	require.NoError(t, settingRepo.Set(ctx, SettingKeyPersonalAPIKeyEnabled, "false"))
	require.ErrorIs(t, svc.EnsureEnabled(ctx), ErrUserPersonalAPIKeyDisabled)
	_, err = svc.GetStatus(ctx, 42)
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyDisabled)
	_, _, _, err = svc.CreateOrRegenerate(ctx, 42, true)
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyDisabled)
	_, err = svc.UpdatePermissions(ctx, 42, true)
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyDisabled)
	_, err = svc.Delete(ctx, 42)
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyDisabled)
	_, err = svc.Authenticate(ctx, plain, "203.0.113.2")
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyDisabled)

	// Re-enabled: existing key resumes working without data loss.
	require.NoError(t, settingRepo.Set(ctx, SettingKeyPersonalAPIKeyEnabled, "true"))
	rec2, err := svc.Authenticate(ctx, plain, "203.0.113.3")
	require.NoError(t, err)
	require.Equal(t, int64(42), rec2.UserID)

	// Security revocation (e.g. passkey delete / password reset / 2FA reset) must still delete
	// existing keys while the feature is disabled so they cannot resurrect once re-enabled.
	require.NoError(t, settingRepo.Set(ctx, SettingKeyPersonalAPIKeyEnabled, "false"))
	authSvc := &AuthService{}
	authSvc.SetPersonalAPIKeyRevoker(svc)
	authSvc.RevokePersonalAPIKeyQuietly(ctx, 42, "passkey_delete")

	require.NoError(t, settingRepo.Set(ctx, SettingKeyPersonalAPIKeyEnabled, "true"))
	_, err = svc.Authenticate(ctx, plain, "203.0.113.4")
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyInvalid)

	// Repeat via TotpService.revokePersonalAPIKeyQuietly.
	plain2, _, _, err := svc.CreateOrRegenerate(ctx, 42, false)
	require.NoError(t, err)
	require.NoError(t, settingRepo.Set(ctx, SettingKeyPersonalAPIKeyEnabled, "false"))
	totpSvc := &TotpService{}
	totpSvc.SetPersonalAPIKeyRevoker(svc)
	totpSvc.revokePersonalAPIKeyQuietly(ctx, 42, "totp_disable")

	require.NoError(t, settingRepo.Set(ctx, SettingKeyPersonalAPIKeyEnabled, "true"))
	_, err = svc.Authenticate(ctx, plain2, "203.0.113.5")
	require.ErrorIs(t, err, ErrUserPersonalAPIKeyInvalid)
}
