//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyRepository_RestoreSubsiteOwnerDisabledKeyAtomic(t *testing.T) {
	ctx := context.Background()
	client, db := newEntSlice4ASQLiteClient(t)
	keyRepo := newAPIKeyRepositoryWithSQL(client, db)

	subID := int64(37)
	otherSubID := int64(99)
	now := time.Now().UTC().Truncate(time.Second)

	user, err := service.CreateUserSQL(ctx, client, &service.User{
		Email:        "owner-restore-atomic@example.com",
		PasswordHash: "hash",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
		SubsiteID:    &subID,
	})
	require.NoError(t, err)

	createKey := func(name, rawTok, status, scope string, scopeSubID *int64, reason string) *service.APIKey {
		t.Helper()
		k := &service.APIKey{
			UserID:              user.ID,
			Key:                 rawTok,
			Name:                name,
			Status:              status,
			DisabledByScope:     scope,
			DisabledBySubsiteID: scopeSubID,
			DisableReason:       reason,
			DisabledAt:          &now,
		}
		require.NoError(t, keyRepo.Create(ctx, k))
		require.NoError(t, keyRepo.Update(ctx, k, service.APIKeyUpdateFields{Status: true, DisableMetadata: true}))
		return k
	}

	t.Run("restores matching subsite_owner disabled key atomically and clears disable metadata", func(t *testing.T) {
		k := createKey(
			"owner-disabled",
			"tok-owner-restore-001",
			service.StatusAPIKeyDisabled,
			service.APIKeyDisabledByScopeSubsiteOwner,
			&subID,
			"异常高频调用",
		)

		restored, err := keyRepo.RestoreSubsiteOwnerDisabledKeyAtomic(ctx, k.ID, user.ID, subID, service.StatusAPIKeyActive)
		require.NoError(t, err)
		require.True(t, restored)

		got, err := keyRepo.GetByID(ctx, k.ID)
		require.NoError(t, err)
		require.Equal(t, service.StatusAPIKeyActive, got.Status)
		require.Equal(t, service.APIKeyDisabledByScopeNone, got.DisabledByScope)
		require.Nil(t, got.DisabledBySubsiteID)
		require.Equal(t, "", got.DisableReason)
		require.Nil(t, got.DisabledAt)
	})

	t.Run("returns false and leaves row untouched when key is super_admin, platform_risk, other-subsite, legacy, or inactive", func(t *testing.T) {
		cases := []struct {
			name   string
			tok    string
			status string
			scope  string
			subRef *int64
		}{
			{"super-admin", "tok-owner-restore-002", service.StatusAPIKeyDisabled, service.APIKeyDisabledByScopeSuperAdmin, nil},
			{"platform-risk", "tok-owner-restore-003", service.StatusAPIKeyDisabled, service.APIKeyDisabledByScopePlatformRisk, nil},
			{"other-subsite", "tok-owner-restore-004", service.StatusAPIKeyDisabled, service.APIKeyDisabledByScopeSubsiteOwner, &otherSubID},
			{"legacy-empty", "tok-owner-restore-005", service.StatusAPIKeyDisabled, service.APIKeyDisabledByScopeNone, nil},
			{"user-inactive", "tok-owner-restore-006", service.StatusAPIKeyInactive, service.APIKeyDisabledByScopeNone, nil},
		}

		for _, tc := range cases {
			k := createKey(tc.name, tc.tok, tc.status, tc.scope, tc.subRef, "locked")
			restored, err := keyRepo.RestoreSubsiteOwnerDisabledKeyAtomic(ctx, k.ID, user.ID, subID, service.StatusAPIKeyActive)
			require.NoError(t, err)
			require.False(t, restored, "case %s must NOT be restored", tc.name)

			got, err := keyRepo.GetByID(ctx, k.ID)
			require.NoError(t, err)
			require.Equal(t, tc.status, got.Status, "case %s status must remain unchanged", tc.name)
			require.Equal(t, tc.scope, got.DisabledByScope, "case %s scope must remain unchanged", tc.name)
			require.Equal(t, "locked", got.DisableReason, "case %s reason must remain unchanged", tc.name)
		}
	})
}
