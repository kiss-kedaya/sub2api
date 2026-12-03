package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestActorScope_RoleConstructorsAndCapabilities(t *testing.T) {
	t.Run("super_admin holds all capabilities and no subsite confinement", func(t *testing.T) {
		scope := SuperAdminActorScope(1)
		require.True(t, scope.IsValid())
		require.True(t, scope.IsSuperAdmin())
		require.False(t, scope.IsSubsiteOwner())
		require.False(t, scope.IsScopedAdminKey())
		require.False(t, scope.IsAccountOwner())
		require.True(t, scope.CanReadGlobal())
		require.True(t, scope.CanViewOpsCost())
		require.True(t, scope.CanAccessPlatformInfra())
		require.True(t, scope.CanForceRefund())
		require.True(t, scope.AllowsSubsite(42))
		require.False(t, scope.AllowsSubsite(0))
		require.True(t, scope.AllowsAccount(99))
		_, enforced := scope.EnforcedSubsiteID()
		require.False(t, enforced)
	})

	t.Run("scoped_admin_key allows global read but denies force refund and platform infra", func(t *testing.T) {
		scope := ScopedAdminKeyActorScope(1)
		require.True(t, scope.IsValid())
		require.True(t, scope.IsScopedAdminKey())
		require.True(t, scope.CanReadGlobal())
		require.False(t, scope.CanViewOpsCost())
		require.False(t, scope.CanAccessPlatformInfra())
		require.False(t, scope.CanForceRefund())
		require.True(t, scope.AllowsSubsite(7))
	})

	t.Run("account_owner is fail-closed for global/ops/refund and honors scoped account list", func(t *testing.T) {
		scope := AccountOwnerActorScope(7, []int64{10, 20, -1, 0})
		require.True(t, scope.IsValid())
		require.True(t, scope.IsAccountOwner())
		require.False(t, scope.CanReadGlobal())
		require.False(t, scope.CanViewOpsCost())
		require.False(t, scope.CanAccessPlatformInfra())
		require.False(t, scope.CanForceRefund())
		require.Equal(t, []int64{10, 20}, scope.ScopedAccountIDs)
		require.True(t, scope.AllowsAccount(10))
		require.False(t, scope.AllowsAccount(30))
		require.False(t, scope.AllowsSubsite(10))
	})

	t.Run("subsite_owner enforces SubsiteID and strips all privileged capabilities", func(t *testing.T) {
		scope := SubsiteOwnerActorScope(55, 101)
		require.True(t, scope.IsValid())
		require.True(t, scope.IsSubsiteOwner())
		require.False(t, scope.CanReadGlobal())
		require.False(t, scope.CanViewOpsCost())
		require.False(t, scope.CanAccessPlatformInfra())
		require.False(t, scope.CanForceRefund())

		enforcedID, ok := scope.EnforcedSubsiteID()
		require.True(t, ok)
		require.Equal(t, int64(101), enforcedID)
		require.True(t, scope.AllowsSubsite(101))
		require.False(t, scope.AllowsSubsite(202))
		require.False(t, scope.AllowsSubsite(0))
		require.False(t, scope.AllowsAccount(1))
	})
}

func TestActorScope_ContextRoundTripAndFailClosedInvariants(t *testing.T) {
	t.Run("nil or empty context returns false", func(t *testing.T) {
		var nilCtx context.Context
		_, ok := ActorScopeFromContext(nilCtx)
		require.False(t, ok)

		_, ok = ActorScopeFromContext(context.Background())
		require.False(t, ok)
	})

	t.Run("invalid scopes are never stored in context", func(t *testing.T) {
		subZero := int64(0)
		invalidScopes := []ActorScope{
			{},
			{Role: ActorRoleSuperAdmin, ActorUserID: 0},
			{Role: ActorRole("unknown"), ActorUserID: 1},
			{Role: ActorRoleSubsiteOwner, ActorUserID: 10, SubsiteID: nil},
			{Role: ActorRoleSubsiteOwner, ActorUserID: 10, SubsiteID: &subZero},
		}
		for _, s := range invalidScopes {
			ctx := WithActorScope(context.Background(), s)
			_, ok := ActorScopeFromContext(ctx)
			require.False(t, ok, "scope %+v must be rejected fail-closed", s)
		}
	})

	t.Run("subsite_owner capabilities are forcefully stripped even if caller attempts elevation", func(t *testing.T) {
		subID := int64(77)
		attempted := ActorScope{
			Role:             ActorRoleSubsiteOwner,
			ActorUserID:      99,
			SubsiteID:        &subID,
			ScopedAccountIDs: []int64{1, 2},
			Capabilities: ActorCapabilities{
				AllowGlobalRead:    true,
				AllowOpsCost:       true,
				AllowPlatformInfra: true,
				AllowForceRefund:   true,
			},
		}
		ctx := WithActorScope(context.Background(), attempted)
		// Mutate caller pointer/slice after storing to verify defensive clone.
		subID = 999
		attempted.ScopedAccountIDs[0] = 888

		got, ok := ActorScopeFromContext(ctx)
		require.True(t, ok)
		require.True(t, got.IsSubsiteOwner())
		enforced, hasSub := got.EnforcedSubsiteID()
		require.True(t, hasSub)
		require.Equal(t, int64(77), enforced)
		require.Empty(t, got.ScopedAccountIDs)
		require.False(t, got.CanReadGlobal())
		require.False(t, got.CanViewOpsCost())
		require.False(t, got.CanAccessPlatformInfra())
		require.False(t, got.CanForceRefund())

		// Mutating returned copy must not affect stored context value.
		*got.SubsiteID = 1234
		gotAgain, ok := ActorScopeFromContext(ctx)
		require.True(t, ok)
		require.Equal(t, int64(77), *gotAgain.SubsiteID)
	})

	t.Run("account_owner and scoped_admin_key reject privilege escalation on WithActorScope", func(t *testing.T) {
		ownerCtx := WithActorScope(context.Background(), ActorScope{
			Role:             ActorRoleAccountOwner,
			ActorUserID:      7,
			ScopedAccountIDs: []int64{11},
			Capabilities: ActorCapabilities{
				AllowGlobalRead:    true,
				AllowOpsCost:       true,
				AllowPlatformInfra: true,
				AllowForceRefund:   true,
			},
		})
		ownerScope, ok := ActorScopeFromContext(ownerCtx)
		require.True(t, ok)
		require.False(t, ownerScope.CanReadGlobal())
		require.False(t, ownerScope.CanViewOpsCost())
		require.False(t, ownerScope.CanAccessPlatformInfra())
		require.False(t, ownerScope.CanForceRefund())
		require.True(t, ownerScope.AllowsAccount(11))

		keyCtx := WithActorScope(context.Background(), ActorScope{
			Role:        ActorRoleScopedAdminKey,
			ActorUserID: 1,
			Capabilities: ActorCapabilities{
				AllowGlobalRead:    true,
				AllowOpsCost:       true,
				AllowPlatformInfra: true,
				AllowForceRefund:   true,
			},
		})
		keyScope, ok := ActorScopeFromContext(keyCtx)
		require.True(t, ok)
		require.True(t, keyScope.CanReadGlobal())
		require.False(t, keyScope.CanAccessPlatformInfra())
		require.False(t, keyScope.CanForceRefund())
	})
}
