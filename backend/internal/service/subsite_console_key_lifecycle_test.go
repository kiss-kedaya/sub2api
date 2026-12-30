//go:build unit

package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSanitizeAPIKeyDisableReason_AndWhiteLabelEndUserFilter(t *testing.T) {
	t.Run("strips html, control chars, collapses whitespace, and enforces 200 rune cap", func(t *testing.T) {
		raw := "  <b>违规调用</b>\r\n\t已暂停使用  "
		require.Equal(t, "违规调用 已暂停使用", SanitizeAPIKeyDisableReason(raw))

		longRaw := strings.Repeat("停", 250)
		got := SanitizeAPIKeyDisableReason(longRaw)
		require.Equal(t, 200, len([]rune(got)))
	})

	t.Run("neutral user-facing reasons pass through cleanly", func(t *testing.T) {
		for _, okReason := range []string{
			"异常高频调用，已临时停用",
			"Key paused due to unusual request volume",
			"请勿共享密钥，如有疑问请联系客服",
			"已于 12:30:00 临时停用，请稍后联系客服",
			"Paused at 2026-12-30 09:45:12 due to policy check",
		} {
			require.Equal(t, okReason, SanitizeEndUserAPIKeyDisableReason(okReason))
		}
	})

	t.Run("tainted reasons with URLs, IPs, internal/reseller/upstream/brand terms are suppressed to empty string", func(t *testing.T) {
		tainted := []string{
			"分站管理员停用该密钥",
			"主站风控拦截",
			"自营线路触发限制",
			"上游通道报错",
			"subsite #37 policy violation",
			"kedaya.ai compliance lock",
			"Sub2API internal review",
			"Detected reseller abuse",
			"Contact https://example.com/help",
			"Blocked IP 203.0.113.42",
			"Blocked IPv6 2001:db8::1",
			"Blocked compressed loopback ::1",
			"Blocked bracketed [::1]",
			"Blocked hostport [::1]:8080",
			"Blocked trailing double-colon 2001:db8::",
			"Blocked IPv4-mapped ::ffff:192.0.2.1",
			"Blocked link-local fe80::1%eth0",
			"Blocked CIDR 2001:db8::/32",
			"来源：::1 异常访问",
			"ip:2001:db8::1 anomaly",
			"super_admin forced lock",
			"account_id=42 anomaly",
		}
		for _, bad := range tainted {
			require.Equal(t, "", SanitizeEndUserAPIKeyDisableReason(bad), "expected %q to be suppressed for end-users", bad)
		}
	})
}

func TestSubsiteConsole_DisableAndRestoreUserAPIKey_SecurityGuards(t *testing.T) {
	ctx := context.Background()
	resetAPIKeyRiskMarkers()
	t.Cleanup(resetAPIKeyRiskMarkers)

	subID := int64(37)
	otherSubID := int64(99)
	sub := &Subsite{ID: subID, OwnerUserID: 10, Status: SubsiteStatusActive}
	targetUserID := int64(201)

	setupConsole := func(keys ...*APIKey) (*SubsiteConsoleService, *riskKeyRepoStub, *recordingAuthCacheStub) {
		keyRepo := newRiskKeyRepo(keys...)
		cacheStub := &recordingAuthCacheStub{}
		subRepo := &p0SecSubsiteRepoStub{
			subsites:    map[int64]*Subsite{subID: sub},
			userSummary: &SubsiteUserSummary{ID: targetUserID, SubsiteID: subID, Status: StatusActive},
		}
		userRepo := &p0SecUserRepoStub{
			users: map[int64]*User{
				targetUserID: {ID: targetUserID, Role: RoleUser, SubsiteID: &subID},
			},
		}
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, keyRepo, nil, nil, nil, nil, nil, cacheStub, nil)
		return consoleSvc, keyRepo, cacheStub
	}

	t.Run("disable persists sanitized reason & subsite_owner scope, restore clears metadata & invalidates auth cache", func(t *testing.T) {
		consoleSvc, keyRepo, cacheStub := setupConsole(&APIKey{
			ID: 501, UserID: targetUserID, KeyHash: "hash-501", Name: "prod", Status: StatusAPIKeyActive,
		})

		cleanReason, err := consoleSvc.DisableOwnerUserAPIKeyWithReason(ctx, sub, targetUserID, 501, " <i>异常并发</i>\n请核查 ")
		require.NoError(t, err)
		require.Equal(t, "异常并发 请核查", cleanReason)

		saved := keyRepo.keys[501]
		require.Equal(t, StatusAPIKeyDisabled, saved.Status)
		require.Equal(t, APIKeyDisabledByScopeSubsiteOwner, saved.DisabledByScope)
		require.NotNil(t, saved.DisabledBySubsiteID)
		require.Equal(t, subID, *saved.DisabledBySubsiteID)
		require.Equal(t, "异常并发 请核查", saved.DisableReason)
		require.NotNil(t, saved.DisabledAt)
		canRestore, blocked := CanSubsiteOwnerRestoreAPIKey(subID, saved)
		require.True(t, canRestore)
		require.Empty(t, blocked)

		nextStatus, err := consoleSvc.RestoreOwnerUserAPIKey(ctx, sub, targetUserID, 501)
		require.NoError(t, err)
		require.Equal(t, StatusAPIKeyActive, nextStatus)

		restored := keyRepo.keys[501]
		require.Equal(t, StatusAPIKeyActive, restored.Status)
		require.Equal(t, APIKeyDisabledByScopeNone, restored.DisabledByScope)
		require.Nil(t, restored.DisabledBySubsiteID)
		require.Equal(t, "", restored.DisableReason)
		require.Nil(t, restored.DisabledAt)
		require.Equal(t, 2, cacheStub.byHashCalls["hash-501"])
		require.Equal(t, 2, cacheStub.byUserCalls[targetUserID])
	})

	t.Run("restore sets expired or quota_exhausted when applicable", func(t *testing.T) {
		past := time.Now().Add(-time.Hour)
		consoleSvc, _, _ := setupConsole(
			&APIKey{
				ID: 502, UserID: targetUserID, KeyHash: "hash-502", Status: StatusAPIKeyDisabled,
				DisabledByScope: APIKeyDisabledByScopeSubsiteOwner, DisabledBySubsiteID: &subID,
				ExpiresAt: &past,
			},
			&APIKey{
				ID: 503, UserID: targetUserID, KeyHash: "hash-503", Status: StatusAPIKeyDisabled,
				DisabledByScope: APIKeyDisabledByScopeSubsiteOwner, DisabledBySubsiteID: &subID,
				Quota: 10, QuotaUsed: 10,
			},
		)

		st1, err := consoleSvc.RestoreOwnerUserAPIKey(ctx, sub, targetUserID, 502)
		require.NoError(t, err)
		require.Equal(t, StatusAPIKeyExpired, st1)

		st2, err := consoleSvc.RestoreOwnerUserAPIKey(ctx, sub, targetUserID, 503)
		require.NoError(t, err)
		require.Equal(t, StatusAPIKeyQuotaExhausted, st2)
	})

	t.Run("fail-closed: super_admin, platform_risk, legacy empty-scope, and other-subsite keys cannot be overwritten or restored", func(t *testing.T) {
		consoleSvc, keyRepo, _ := setupConsole(
			&APIKey{ID: 601, UserID: targetUserID, Status: StatusAPIKeyDisabled, DisabledByScope: APIKeyDisabledByScopeSuperAdmin},
			&APIKey{ID: 602, UserID: targetUserID, Status: StatusAPIKeyDisabled, DisabledByScope: APIKeyDisabledByScopePlatformRisk},
			&APIKey{ID: 603, UserID: targetUserID, Status: StatusAPIKeyDisabled, DisabledByScope: APIKeyDisabledByScopeNone},
			&APIKey{ID: 604, UserID: targetUserID, Status: StatusAPIKeyDisabled, DisabledByScope: APIKeyDisabledByScopeSubsiteOwner, DisabledBySubsiteID: &otherSubID},
			&APIKey{ID: 605, UserID: targetUserID, Status: StatusAPIKeyInactive, DisabledByScope: APIKeyDisabledByScopePlatformRisk},
		)
		// Also attach runtime risk marker on a key that has subsite_owner scope to verify double defense.
		markAPIKeyRiskDisabled(606, APIKeyRiskInfo{Reason: KeyRiskReasonAutoIPSharing, IP: "203.0.113.5"})
		keyRepo.keys[606] = &APIKey{
			ID: 606, UserID: targetUserID, Status: StatusAPIKeyDisabled,
			DisabledByScope: APIKeyDisabledByScopeSubsiteOwner, DisabledBySubsiteID: &subID,
		}

		for _, kid := range []int64{601, 602, 603, 604, 605, 606} {
			_, err := consoleSvc.DisableOwnerUserAPIKeyWithReason(ctx, sub, targetUserID, kid, "override attempt")
			require.ErrorIs(t, err, ErrSubsiteAPIKeyLockedByPlatform, "key %d must reject disable overwrite", kid)

			_, err = consoleSvc.RestoreOwnerUserAPIKey(ctx, sub, targetUserID, kid)
			require.ErrorIs(t, err, ErrSubsiteAPIKeyRestoreForbidden, "key %d must reject restore", kid)

			canRestore, blocked := CanSubsiteOwnerRestoreAPIKey(subID, keyRepo.keys[kid])
			require.False(t, canRestore, "key %d must have can_restore=false", kid)
			require.Equal(t, APIKeyRestoreBlockedReasonPlatformLocked, blocked, "key %d must report platform_locked", kid)
		}
	})

	t.Run("user-self-paused inactive key cannot be overwritten into subsite_owner disabled state", func(t *testing.T) {
		consoleSvc, keyRepo, cacheStub := setupConsole(
			&APIKey{ID: 607, UserID: targetUserID, KeyHash: "hash-607", Status: StatusAPIKeyInactive, DisabledByScope: APIKeyDisabledByScopeNone},
		)

		_, err := consoleSvc.DisableOwnerUserAPIKeyWithReason(ctx, sub, targetUserID, 607, "owner attempt")
		require.ErrorIs(t, err, ErrSubsiteAPIKeyInactiveByUser)
		require.Equal(t, StatusAPIKeyInactive, keyRepo.keys[607].Status)
		require.Equal(t, APIKeyDisabledByScopeNone, keyRepo.keys[607].DisabledByScope)
		require.Nil(t, keyRepo.keys[607].DisabledBySubsiteID)
		require.Empty(t, cacheStub.byHashCalls)

		_, err = consoleSvc.RestoreOwnerUserAPIKey(ctx, sub, targetUserID, 607)
		require.ErrorIs(t, err, ErrSubsiteAPIKeyRestoreForbidden)
	})

	t.Run("atomic restorer closes TOCTOU race when key is concurrently locked before restore UPDATE", func(t *testing.T) {
		baseRepo := newRiskKeyRepo(&APIKey{
			ID: 608, UserID: targetUserID, KeyHash: "hash-608", Status: StatusAPIKeyDisabled,
			DisabledByScope: APIKeyDisabledByScopeSubsiteOwner, DisabledBySubsiteID: &subID,
		})
		atomicRepo := &atomicRestoreKeyRepoStub{
			riskKeyRepoStub: baseRepo,
			restoreResult:   false, // simulate concurrent super_admin/risk lock flipping scope before UPDATE
		}
		cacheStub := &recordingAuthCacheStub{}
		subRepo := &p0SecSubsiteRepoStub{
			subsites:    map[int64]*Subsite{subID: sub},
			userSummary: &SubsiteUserSummary{ID: targetUserID, SubsiteID: subID, Status: StatusActive},
		}
		userRepo := &p0SecUserRepoStub{
			users: map[int64]*User{
				targetUserID: {ID: targetUserID, Role: RoleUser, SubsiteID: &subID},
			},
		}
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, atomicRepo, nil, nil, nil, nil, nil, cacheStub, nil)

		_, err := consoleSvc.RestoreOwnerUserAPIKey(ctx, sub, targetUserID, 608)
		require.ErrorIs(t, err, ErrSubsiteAPIKeyRestoreForbidden)
		require.Equal(t, 1, atomicRepo.restoreCalls)
		require.Equal(t, StatusAPIKeyActive, atomicRepo.lastNextStatus)
		require.Empty(t, cacheStub.byHashCalls)

		// When atomic conditional UPDATE affects 1 row, restore succeeds and invalidates caches.
		atomicRepo.restoreResult = true
		nextStatus, err := consoleSvc.RestoreOwnerUserAPIKey(ctx, sub, targetUserID, 608)
		require.NoError(t, err)
		require.Equal(t, StatusAPIKeyActive, nextStatus)
		require.Equal(t, 2, atomicRepo.restoreCalls)
		require.Equal(t, 1, cacheStub.byHashCalls["hash-608"])
		require.Equal(t, 1, cacheStub.byUserCalls[targetUserID])
	})
}

type atomicRestoreKeyRepoStub struct {
	*riskKeyRepoStub
	restoreCalls   int
	restoreResult  bool
	restoreErr     error
	lastNextStatus string
}

func (r *atomicRestoreKeyRepoStub) RestoreSubsiteOwnerDisabledKeyAtomic(
	_ context.Context,
	_, _, _ int64,
	nextStatus string,
) (bool, error) {
	r.restoreCalls++
	r.lastNextStatus = nextStatus
	if r.restoreErr != nil {
		return false, r.restoreErr
	}
	return r.restoreResult, nil
}

type recordingAuthCacheStub struct {
	byHashCalls map[string]int
	byKeyCalls  map[string]int
	byUserCalls map[int64]int
}

func (c *recordingAuthCacheStub) InvalidateAuthCacheByKey(_ context.Context, key string) {
	if c.byKeyCalls == nil {
		c.byKeyCalls = map[string]int{}
	}
	c.byKeyCalls[key]++
}

func (c *recordingAuthCacheStub) InvalidateAuthCacheByHash(_ context.Context, keyHash string) {
	if c.byHashCalls == nil {
		c.byHashCalls = map[string]int{}
	}
	c.byHashCalls[keyHash]++
}

func (c *recordingAuthCacheStub) InvalidateAuthCacheForAPIKey(_ context.Context, key *APIKey) {
	if key == nil {
		return
	}
	if key.KeyHash != "" {
		c.InvalidateAuthCacheByHash(context.Background(), key.KeyHash)
	}
	if key.Key != "" {
		c.InvalidateAuthCacheByKey(context.Background(), key.Key)
	}
}

func (c *recordingAuthCacheStub) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	if c.byUserCalls == nil {
		c.byUserCalls = map[int64]int{}
	}
	c.byUserCalls[userID]++
}

func (c *recordingAuthCacheStub) InvalidateAuthCacheByGroupID(_ context.Context, _ int64) {}

func TestSubsiteConsole_DisableOwnerUserAPIKey_AtomicDisabler(t *testing.T) {
	ctx := context.Background()
	resetAPIKeyRiskMarkers()
	t.Cleanup(resetAPIKeyRiskMarkers)

	subID := int64(37)
	sub := &Subsite{ID: subID, OwnerUserID: 10, Status: SubsiteStatusActive}
	targetUserID := int64(201)

	newConsole := func(keyRepo APIKeyRepository) (*SubsiteConsoleService, *recordingAuthCacheStub) {
		cacheStub := &recordingAuthCacheStub{}
		subRepo := &p0SecSubsiteRepoStub{
			subsites:    map[int64]*Subsite{subID: sub},
			userSummary: &SubsiteUserSummary{ID: targetUserID, SubsiteID: subID, Status: StatusActive},
		}
		userRepo := &p0SecUserRepoStub{
			users: map[int64]*User{
				targetUserID: {ID: targetUserID, Role: RoleUser, SubsiteID: &subID},
			},
		}
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
		return NewSubsiteConsoleService(subSvc, userRepo, keyRepo, nil, nil, nil, nil, nil, cacheStub, nil), cacheStub
	}

	t.Run("conditional UPDATE mismatch rejects a concurrent platform lock without cache invalidation", func(t *testing.T) {
		baseRepo := newRiskKeyRepo(&APIKey{
			ID: 701, UserID: targetUserID, KeyHash: "hash-701", Status: StatusAPIKeyActive,
		})
		disableRepo := &atomicDisableKeyRepoStub{riskKeyRepoStub: baseRepo, disableResult: false}
		consoleSvc, cacheStub := newConsole(disableRepo)

		_, err := consoleSvc.DisableOwnerUserAPIKeyWithReason(ctx, sub, targetUserID, 701, "异常调用")
		require.ErrorIs(t, err, ErrSubsiteAPIKeyLockedByPlatform)
		require.Equal(t, 1, disableRepo.disableCalls)
		require.Empty(t, cacheStub.byHashCalls)
		require.Equal(t, StatusAPIKeyActive, baseRepo.keys[701].Status)
	})

	t.Run("conditional UPDATE match persists scope metadata and invalidates caches", func(t *testing.T) {
		baseRepo := newRiskKeyRepo(&APIKey{
			ID: 702, UserID: targetUserID, KeyHash: "hash-702", Status: StatusAPIKeyActive,
		})
		disableRepo := &atomicDisableKeyRepoStub{riskKeyRepoStub: baseRepo, disableResult: true}
		consoleSvc, cacheStub := newConsole(disableRepo)

		reason, err := consoleSvc.DisableOwnerUserAPIKeyWithReason(ctx, sub, targetUserID, 702, " <b>异常调用</b> ")
		require.NoError(t, err)
		require.Equal(t, "异常调用", reason)
		require.Equal(t, 1, disableRepo.disableCalls)
		require.Equal(t, reason, disableRepo.lastReason)
		require.False(t, disableRepo.lastDisabledAt.IsZero())
		require.Equal(t, 1, cacheStub.byHashCalls["hash-702"])
		require.Equal(t, 1, cacheStub.byUserCalls[targetUserID])
	})
}

type atomicDisableKeyRepoStub struct {
	*riskKeyRepoStub
	disableCalls   int
	disableResult  bool
	disableErr     error
	lastReason     string
	lastDisabledAt time.Time
}

func (r *atomicDisableKeyRepoStub) DisableSubsiteOwnerAPIKeyAtomic(
	_ context.Context,
	_, _, _ int64,
	reason string,
	disabledAt time.Time,
) (bool, error) {
	r.disableCalls++
	r.lastReason = reason
	r.lastDisabledAt = disabledAt
	if r.disableErr != nil {
		return false, r.disableErr
	}
	return r.disableResult, nil
}
