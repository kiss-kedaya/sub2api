package service

import (
	"context"
	"slices"
)

// ActorRole identifies the authenticated security boundary of an incoming request.
// Roles are populated exclusively by trusted authentication middlewares — never
// from client query/body parameters.
type ActorRole string

const (
	ActorRoleSuperAdmin     ActorRole = "super_admin"
	ActorRoleScopedAdminKey ActorRole = "scoped_admin_key"
	ActorRoleAccountOwner   ActorRole = "account_owner"
	ActorRoleSubsiteOwner   ActorRole = "subsite_owner"
)

// ActorCapabilities enumerates coarse-grained privilege gates that shared
// domain services and handlers can check fail-closed via ActorScope.
type ActorCapabilities struct {
	AllowGlobalRead    bool
	AllowOpsCost       bool
	AllowPlatformInfra bool
	AllowForceRefund   bool
}

// ActorScope carries the verified caller identity, tenant boundary, and
// capability flags across middleware -> handler -> service layers.
type ActorScope struct {
	Role             ActorRole
	ActorUserID      int64
	SubsiteID        *int64
	ScopedAccountIDs []int64
	Capabilities     ActorCapabilities
}

type actorScopeContextKey struct{}

// SuperAdminActorScope constructs a full-privilege primary super-admin scope.
func SuperAdminActorScope(actorUserID int64) ActorScope {
	return ActorScope{
		Role:        ActorRoleSuperAdmin,
		ActorUserID: actorUserID,
		Capabilities: ActorCapabilities{
			AllowGlobalRead:    true,
			AllowOpsCost:       true,
			AllowPlatformInfra: true,
			AllowForceRefund:   true,
		},
	}
}

// ScopedAdminKeyActorScope constructs a restricted scoped admin API key scope.
// Scoped keys may perform explicitly authorized reads/mutations under their
// adminaccess.Policy, but never hold interactive-only force-refund or platform
// infrastructure privileges.
func ScopedAdminKeyActorScope(actorUserID int64) ActorScope {
	return ActorScope{
		Role:        ActorRoleScopedAdminKey,
		ActorUserID: actorUserID,
		Capabilities: ActorCapabilities{
			AllowGlobalRead:    true,
			AllowOpsCost:       false,
			AllowPlatformInfra: false,
			AllowForceRefund:   false,
		},
	}
}

// AccountOwnerActorScope constructs a secondary/account-owner scoped admin boundary.
// All platform-wide privileged capabilities default to false (fail-closed).
func AccountOwnerActorScope(actorUserID int64, scopedAccountIDs []int64) ActorScope {
	var ids []int64
	if len(scopedAccountIDs) > 0 {
		ids = make([]int64, 0, len(scopedAccountIDs))
		for _, id := range scopedAccountIDs {
			if id > 0 {
				ids = append(ids, id)
			}
		}
	}
	return ActorScope{
		Role:             ActorRoleAccountOwner,
		ActorUserID:      actorUserID,
		ScopedAccountIDs: ids,
		Capabilities:     ActorCapabilities{},
	}
}

// SubsiteOwnerActorScope constructs a strictly tenant-isolated subsite owner scope.
// Privileged platform capabilities are always stripped to false.
func SubsiteOwnerActorScope(actorUserID, subsiteID int64) ActorScope {
	var subID *int64
	if subsiteID > 0 {
		v := subsiteID
		subID = &v
	}
	return ActorScope{
		Role:         ActorRoleSubsiteOwner,
		ActorUserID:  actorUserID,
		SubsiteID:    subID,
		Capabilities: ActorCapabilities{},
	}
}

func normalizeActorScope(scope ActorScope) (ActorScope, bool) {
	if scope.ActorUserID <= 0 {
		return ActorScope{}, false
	}
	out := ActorScope{
		Role:         scope.Role,
		ActorUserID:  scope.ActorUserID,
		Capabilities: scope.Capabilities,
	}
	if scope.SubsiteID != nil && *scope.SubsiteID > 0 {
		v := *scope.SubsiteID
		out.SubsiteID = &v
	}
	if len(scope.ScopedAccountIDs) > 0 {
		out.ScopedAccountIDs = make([]int64, 0, len(scope.ScopedAccountIDs))
		for _, id := range scope.ScopedAccountIDs {
			if id > 0 {
				out.ScopedAccountIDs = append(out.ScopedAccountIDs, id)
			}
		}
	}

	switch out.Role {
	case ActorRoleSuperAdmin:
		// Super admin is never bound to a single subsite tenant.
		out.SubsiteID = nil
		return out, true
	case ActorRoleScopedAdminKey:
		// Scoped admin keys cannot force-refund or mutate platform infra.
		out.SubsiteID = nil
		out.Capabilities.AllowForceRefund = false
		out.Capabilities.AllowPlatformInfra = false
		return out, true
	case ActorRoleAccountOwner:
		out.SubsiteID = nil
		out.Capabilities.AllowGlobalRead = false
		out.Capabilities.AllowOpsCost = false
		out.Capabilities.AllowPlatformInfra = false
		out.Capabilities.AllowForceRefund = false
		return out, true
	case ActorRoleSubsiteOwner:
		// Fail-closed: subsite owner MUST carry a positive SubsiteID and zero privileged caps.
		if out.SubsiteID == nil || *out.SubsiteID <= 0 {
			return ActorScope{}, false
		}
		out.ScopedAccountIDs = nil
		out.Capabilities = ActorCapabilities{}
		return out, true
	default:
		return ActorScope{}, false
	}
}

func cloneActorScope(scope ActorScope) ActorScope {
	out := scope
	if scope.SubsiteID != nil {
		v := *scope.SubsiteID
		out.SubsiteID = &v
	}
	if len(scope.ScopedAccountIDs) > 0 {
		out.ScopedAccountIDs = slices.Clone(scope.ScopedAccountIDs)
	}
	return out
}

// WithActorScope attaches a normalized, defensively cloned ActorScope onto ctx.
// Invalid scopes (unknown role, non-positive ActorUserID, or subsite_owner without
// a positive SubsiteID) are rejected fail-closed by leaving ctx unchanged.
func WithActorScope(ctx context.Context, scope ActorScope) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized, ok := normalizeActorScope(scope)
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, actorScopeContextKey{}, normalized)
}

// ActorScopeFromContext extracts a defensive copy of the ActorScope stored in ctx.
func ActorScopeFromContext(ctx context.Context) (ActorScope, bool) {
	if ctx == nil {
		return ActorScope{}, false
	}
	raw, ok := ctx.Value(actorScopeContextKey{}).(ActorScope)
	if !ok {
		return ActorScope{}, false
	}
	normalized, valid := normalizeActorScope(raw)
	if !valid {
		return ActorScope{}, false
	}
	return cloneActorScope(normalized), true
}

// IsValid reports whether the ActorScope represents a well-formed security boundary.
func (s ActorScope) IsValid() bool {
	_, ok := normalizeActorScope(s)
	return ok
}

// IsSuperAdmin reports whether the caller is the primary platform super admin.
func (s ActorScope) IsSuperAdmin() bool {
	return s.IsValid() && s.Role == ActorRoleSuperAdmin
}

// IsScopedAdminKey reports whether the caller authenticated with a scoped admin API key.
func (s ActorScope) IsScopedAdminKey() bool {
	return s.IsValid() && s.Role == ActorRoleScopedAdminKey
}

// IsAccountOwner reports whether the caller is an account-owner/observer scoped admin.
func (s ActorScope) IsAccountOwner() bool {
	return s.IsValid() && s.Role == ActorRoleAccountOwner
}

// IsSubsiteOwner reports whether the caller is a tenant-isolated subsite owner.
func (s ActorScope) IsSubsiteOwner() bool {
	return s.IsValid() && s.Role == ActorRoleSubsiteOwner
}

// EnforcedSubsiteID returns the mandatory tenant subsite ID when the actor is
// confined to a subsite (fail-closed: returns 0, false for non-subsite or invalid scopes).
func (s ActorScope) EnforcedSubsiteID() (int64, bool) {
	if !s.IsSubsiteOwner() || s.SubsiteID == nil || *s.SubsiteID <= 0 {
		return 0, false
	}
	return *s.SubsiteID, true
}

// AllowsSubsite reports whether this actor is allowed to read/manage resources
// belonging to targetSubsiteID.
func (s ActorScope) AllowsSubsite(targetSubsiteID int64) bool {
	if targetSubsiteID <= 0 || !s.IsValid() {
		return false
	}
	if s.IsSubsiteOwner() {
		enforced, ok := s.EnforcedSubsiteID()
		return ok && enforced == targetSubsiteID
	}
	return s.CanReadGlobal()
}

// AllowsAccount reports whether this actor may access the given accountID under
// explicit ScopedAccountIDs (for account_owner) or global read capability.
func (s ActorScope) AllowsAccount(accountID int64) bool {
	if accountID <= 0 || !s.IsValid() {
		return false
	}
	if s.CanReadGlobal() {
		return true
	}
	if s.IsAccountOwner() && len(s.ScopedAccountIDs) > 0 {
		return slices.Contains(s.ScopedAccountIDs, accountID)
	}
	return false
}

// CanReadGlobal reports whether the actor may query across tenants/accounts.
func (s ActorScope) CanReadGlobal() bool {
	return s.IsValid() && !s.IsSubsiteOwner() && !s.IsAccountOwner() && s.Capabilities.AllowGlobalRead
}

// CanViewOpsCost reports whether the actor may read wholesale/account_stats_cost fields.
func (s ActorScope) CanViewOpsCost() bool {
	return s.IsValid() && !s.IsSubsiteOwner() && !s.IsAccountOwner() && s.Capabilities.AllowOpsCost
}

// CanAccessPlatformInfra reports whether the actor may access platform-level infra
// (proxies, system settings, upstream ops).
func (s ActorScope) CanAccessPlatformInfra() bool {
	return s.IsValid() && s.IsSuperAdmin() && s.Capabilities.AllowPlatformInfra
}

// CanForceRefund reports whether the actor may execute direct/forced online payment refunds.
func (s ActorScope) CanForceRefund() bool {
	return s.IsValid() && s.IsSuperAdmin() && s.Capabilities.AllowForceRefund
}
