//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type stubTeamInflightAndRetireCache struct {
	BillingCache

	mu             sync.Mutex
	teamInflight   map[int64]bool
	userInflight   map[int64]bool
	teamErr        error
	userErr        error
	retiredTeamIDs []int64
}

func (c *stubTeamInflightAndRetireCache) HasActiveTeamInflightBalance(_ context.Context, teamID int64) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.teamErr != nil {
		return false, c.teamErr
	}
	return c.teamInflight[teamID], nil
}

func (c *stubTeamInflightAndRetireCache) HasActiveInflightBalance(_ context.Context, userID int64) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.userErr != nil {
		return false, c.userErr
	}
	return c.userInflight[userID], nil
}

func (c *stubTeamInflightAndRetireCache) InvalidateUserBalance(context.Context, int64) error {
	return nil
}

func (c *stubTeamInflightAndRetireCache) InvalidateTeamBalance(context.Context, int64) error {
	return nil
}

func (c *stubTeamInflightAndRetireCache) RetireTeamLiveBalanceIfIdle(_ context.Context, teamID int64) (LiveBalanceResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retiredTeamIDs = append(c.retiredTeamIDs, teamID)
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}, nil
}

type memAdminTeamRepo struct {
	*memTeamRepo
	TeamAdminRepository
}

func (r *memAdminTeamRepo) AdminDissolveTeamAtomic(ctx context.Context, teamID int64, refID string, txHook TeamTxHook) (*TeamDissolveResult, error) {
	t, ok := r.teams[teamID]
	if !ok || t.DeletedAt != nil {
		return nil, ErrTeamNotFound
	}
	return r.DissolveTeamAtomic(ctx, teamID, t.OwnerUserID, refID, txHook)
}

func TestTeamService_InflightBlocksWalletDissolveTransferAndRetiresLiveBalance(t *testing.T) {
	baseRepo := newMemTeamRepo()
	repo := &memAdminTeamRepo{memTeamRepo: baseRepo}
	repo.users[1] = &TeamUserRecord{ID: 1, Email: "owner@example.com", Username: "owner", Status: StatusActive, Balance: decimal.NewFromInt(100)}
	repo.users[2] = &TeamUserRecord{ID: 2, Email: "admin@example.com", Username: "admin", Status: StatusActive, Balance: decimal.NewFromInt(50)}

	cacheStub := &stubTeamInflightAndRetireCache{
		teamInflight: map[int64]bool{},
		userInflight: map[int64]bool{},
	}
	billingCache := NewBillingCacheService(cacheStub, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(billingCache.Stop)

	svc := NewTeamService(repo, billingCache, nil, nil)
	ctx := context.Background()

	team, err := svc.CreateTeam(ctx, 1, CreateTeamRequest{Name: "Inflight Team"})
	require.NoError(t, err)
	repo.members[team.ID][2] = &TeamMember{ID: 22, TeamID: team.ID, UserID: 2, Role: TeamRoleAdmin, Status: TeamMemberStatusActive}

	// 1. Active user inflight blocks DepositToTeam
	cacheStub.userInflight[1] = true
	_, err = svc.DepositToTeam(ctx, team.ID, 1, 20, "dep-inf-1", "")
	require.ErrorIs(t, err, ErrUserInflightRequestsActive)

	// Redis error on user inflight check fails closed
	cacheStub.userErr = errors.New("redis down")
	_, err = svc.DepositToTeam(ctx, team.ID, 1, 20, "dep-inf-err", "")
	require.ErrorIs(t, err, ErrServiceUnavailable)
	cacheStub.userErr = nil
	cacheStub.userInflight[1] = false

	_, err = svc.DepositToTeam(ctx, team.ID, 1, 20, "dep-ok", "")
	require.NoError(t, err)

	// 2. Active team inflight blocks WithdrawFromTeam, DissolveTeam, TransferOwnership, AdminDissolveTeam
	cacheStub.teamInflight[team.ID] = true
	_, err = svc.WithdrawFromTeam(ctx, team.ID, 1, 10, "wd-inf", "")
	require.ErrorIs(t, err, ErrTeamInflightRequestsActive)

	_, err = svc.DissolveTeam(ctx, team.ID, 1)
	require.ErrorIs(t, err, ErrTeamInflightRequestsActive)

	_, err = svc.TransferOwnership(ctx, team.ID, 1, 2)
	require.ErrorIs(t, err, ErrTeamInflightRequestsActive)

	_, err = svc.AdminDissolveTeam(ctx, team.ID)
	require.ErrorIs(t, err, ErrTeamInflightRequestsActive)

	// Redis error on team inflight check fails closed
	cacheStub.teamErr = errors.New("redis timeout")
	_, err = svc.WithdrawFromTeam(ctx, team.ID, 1, 10, "wd-err", "")
	require.ErrorIs(t, err, ErrServiceUnavailable)
	cacheStub.teamErr = nil
	cacheStub.teamInflight[team.ID] = false

	// 3. Once idle, DissolveTeam succeeds and calls RetireTeamLiveBalanceIfIdle
	_, err = svc.DissolveTeam(ctx, team.ID, 1)
	require.NoError(t, err)
	require.Contains(t, cacheStub.retiredTeamIDs, team.ID)

	// 4. AdminDissolveTeam also retires live team wallet after commit
	team2, err := svc.CreateTeam(ctx, 1, CreateTeamRequest{Name: "Admin Dissolve Team"})
	require.NoError(t, err)
	_, err = svc.AdminDissolveTeam(ctx, team2.ID)
	require.NoError(t, err)
	require.Contains(t, cacheStub.retiredTeamIDs, team2.ID)
}

func TestTeamService_CreateInvitation_StrictEmailValidationAndNoUIDPath(t *testing.T) {
	repo := newMemTeamRepo()
	repo.users[1] = &TeamUserRecord{ID: 1, Email: "owner@example.com", Username: "owner", Status: StatusActive}
	repo.users[2] = &TeamUserRecord{ID: 2, Email: "secret-user2@example.com", Username: "u2", Status: StatusActive}

	svc := NewTeamService(repo, nil, nil, nil)
	ctx := context.Background()
	team, err := svc.CreateTeam(ctx, 1, CreateTeamRequest{Name: "Invite Team"})
	require.NoError(t, err)

	badEmails := []string{
		"",
		"   ",
		"not-an-email",
		"user@localhost",
		"user@bad..domain.com",
		"<script>@example.com",
		"bad\nheader@example.com",
		strings.Repeat("a", 250) + "@example.com",
	}
	for _, em := range badEmails {
		_, err := svc.CreateInvitation(ctx, team.ID, 1, CreateTeamInvitationRequest{
			InviteType:   TeamInviteTypeDirect,
			InviteeEmail: em,
			Role:         TeamRoleMember,
		})
		require.Error(t, err, "expected invalid email %q to be rejected", em)
		require.Contains(t, err.Error(), "TEAM_INVALID_INPUT")
	}

	// Direct invite with valid email stores email and leaves InviteeUserID nil (no global UID lookup)
	created, err := svc.CreateInvitation(ctx, team.ID, 1, CreateTeamInvitationRequest{
		InviteType:   TeamInviteTypeDirect,
		InviteeEmail: "secret-user2@example.com",
		Role:         TeamRoleMember,
	})
	require.NoError(t, err)
	require.Equal(t, "secret-user2@example.com", created.Invitation.InviteeEmail)
	require.Nil(t, created.Invitation.InviteeUserID)

	// Inviting an already-member email of this team is rejected
	_, err = svc.CreateInvitation(ctx, team.ID, 1, CreateTeamInvitationRequest{
		InviteType:   TeamInviteTypeDirect,
		InviteeEmail: "owner@example.com",
		Role:         TeamRoleMember,
	})
	require.ErrorIs(t, err, ErrTeamAlreadyMember)

	// Link invitation clears any stray invitee_email and leaves InviteeUserID nil
	linkInv, err := svc.CreateInvitation(ctx, team.ID, 1, CreateTeamInvitationRequest{
		InviteType:   TeamInviteTypeLink,
		InviteeEmail: "ignored@example.com",
		Role:         TeamRoleMember,
	})
	require.NoError(t, err)
	require.Empty(t, linkInv.Invitation.InviteeEmail)
	require.Nil(t, linkInv.Invitation.InviteeUserID)
}

type failingUpdateTeamAPIKeyRepo struct {
	*fakeTeamAPIKeyRepo
	updateErr error
}

func (r *failingUpdateTeamAPIKeyRepo) Update(ctx context.Context, key *APIKey, fields APIKeyUpdateFields) error {
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.fakeTeamAPIKeyRepo.Update(ctx, key, fields)
}

func TestTeamAPIKeyService_DisabledBypassAdminRBACSelfOperatedAndRiskMarkerOrder(t *testing.T) {
	resetAPIKeyRiskMarkers()
	t.Cleanup(resetAPIKeyRiskMarkers)

	teamRepo := newMemTeamRepo()
	baseKeyRepo := newFakeTeamAPIKeyRepo()
	keyRepo := &failingUpdateTeamAPIKeyRepo{fakeTeamAPIKeyRepo: baseKeyRepo}
	subOwnerID := int64(50)
	userRepo := &fakeTeamUserRepo{users: map[int64]*User{
		1: {ID: 1, Status: StatusActive, Role: RoleUser, Email: "owner@example.test"},
		2: {ID: 2, Status: StatusActive, Role: RoleUser, Email: "admin1@example.test"},
		3: {ID: 3, Status: StatusActive, Role: RoleUser, Email: "admin2@example.test"},
		4: {ID: 4, Status: StatusActive, Role: RoleUser, Email: "member@example.test"},
		5: {ID: 5, Status: StatusActive, Role: RoleUser, Email: "removed@example.test"},
	}}
	groupRepo := &fakeTeamGroupRepo{groups: map[int64]*Group{
		10: {ID: 10, Name: "std-active", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard},
		12: {ID: 12, Name: "std-disabled", Status: StatusDisabled, SubscriptionType: SubscriptionTypeStandard},
		13: {ID: 13, Name: "self-operated", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, SubsiteID: &subOwnerID},
	}}

	teamRepo.users[1] = &TeamUserRecord{ID: 1, Email: "owner@example.test", Username: "owner", Status: StatusActive}
	teamSvc := NewTeamService(teamRepo, nil, nil, nil)
	allowMem := true
	team, err := teamSvc.CreateTeam(context.Background(), 1, CreateTeamRequest{
		Name:                   "RBAC Key Team",
		AllowMemberKeyCreation: &allowMem,
	})
	require.NoError(t, err)
	teamRepo.members[team.ID][2] = &TeamMember{ID: 202, TeamID: team.ID, UserID: 2, Role: TeamRoleAdmin, Status: TeamMemberStatusActive}
	teamRepo.members[team.ID][3] = &TeamMember{ID: 203, TeamID: team.ID, UserID: 3, Role: TeamRoleAdmin, Status: TeamMemberStatusActive}
	teamRepo.members[team.ID][4] = &TeamMember{ID: 204, TeamID: team.ID, UserID: 4, Role: TeamRoleMember, Status: TeamMemberStatusActive}
	teamRepo.members[team.ID][5] = &TeamMember{ID: 205, TeamID: team.ID, UserID: 5, Role: TeamRoleMember, Status: TeamMemberStatusSuspended}

	apiKeySvc := NewAPIKeyService(keyRepo, userRepo, groupRepo, nil, nil, newFakeTeamAuthCache(), &config.Config{})
	apiKeySvc.SetTeamDependencies(teamRepo, nil)
	ctx := context.Background()

	gActive := int64(10)
	gDisabled := int64(12)
	gSelfOp := int64(13)

	// 1. Self-operated and inactive groups rejected unconditionally
	_, err = apiKeySvc.CreateTeamAPIKey(ctx, team.ID, 1, CreateAPIKeyRequest{Name: "bad-self-op", GroupID: &gSelfOp})
	require.ErrorIs(t, err, ErrTeamSelfOperatedNotSupported)
	_, err = apiKeySvc.CreateTeamAPIKey(ctx, team.ID, 1, CreateAPIKeyRequest{Name: "bad-inactive", GroupID: &gDisabled})
	require.ErrorIs(t, err, ErrGroupNotAllowed)

	ownerKey, err := apiKeySvc.CreateTeamAPIKey(ctx, team.ID, 1, CreateAPIKeyRequest{Name: "owner-key", GroupID: &gActive})
	require.NoError(t, err)
	admin2Key, err := apiKeySvc.CreateTeamAPIKey(ctx, team.ID, 3, CreateAPIKeyRequest{Name: "admin2-key", GroupID: &gActive})
	require.NoError(t, err)
	memberKey, err := apiKeySvc.CreateTeamAPIKey(ctx, team.ID, 4, CreateAPIKeyRequest{Name: "member-key", GroupID: &gActive})
	require.NoError(t, err)

	// Seed a legacy key belonging to suspended member 5 and another belonging to removed user 99
	tid := team.ID
	baseKeyRepo.seed(&APIKey{ID: 500, TeamID: &tid, UserID: 5, Name: "suspended-mem-key", Status: StatusActive, Key: "test-key-must-not-leak-susp-500"})
	baseKeyRepo.seed(&APIKey{ID: 501, TeamID: &tid, UserID: 99, Name: "removed-mem-key", Status: StatusActive, Key: "test-key-must-not-leak-rem-501"})

	// 2. Admin (user 2) CANNOT edit, rotate, or delete Owner's key or Admin2's key
	newName := "hijack"
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, ownerKey.ID, 2, UpdateAPIKeyRequest{Name: &newName})
	require.ErrorIs(t, err, ErrTeamForbidden)
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, ownerKey.ID, 2, UpdateAPIKeyRequest{RegenerateKey: true})
	require.ErrorIs(t, err, ErrTeamForbidden)
	require.ErrorIs(t, apiKeySvc.DeleteTeamAPIKey(ctx, team.ID, ownerKey.ID, 2), ErrTeamForbidden)

	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, admin2Key.ID, 2, UpdateAPIKeyRequest{Name: &newName})
	require.ErrorIs(t, err, ErrTeamForbidden)
	require.ErrorIs(t, apiKeySvc.DeleteTeamAPIKey(ctx, team.ID, admin2Key.ID, 2), ErrTeamForbidden)

	// 3. Non-creator (even Owner or Admin) CANNOT rotate member's key and steal plaintext
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, memberKey.ID, 1, UpdateAPIKeyRequest{RegenerateKey: true})
	require.ErrorIs(t, err, ErrTeamForbidden)
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, memberKey.ID, 2, UpdateAPIKeyRequest{RegenerateKey: true})
	require.ErrorIs(t, err, ErrTeamForbidden)

	// Admin CAN rename Member's key
	renamed := "admin-renamed-member-key"
	upd, err := apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, memberKey.ID, 2, UpdateAPIKeyRequest{Name: &renamed})
	require.NoError(t, err)
	require.Equal(t, renamed, upd.Name)

	// 4. Editing a suspended or removed member's legacy key is forbidden even for Owner,
	// while Owner CAN delete orphaned legacy keys to clean up the team (Admin still cannot).
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, 500, 1, UpdateAPIKeyRequest{Name: &newName})
	require.ErrorIs(t, err, ErrTeamForbidden)
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, 501, 1, UpdateAPIKeyRequest{Name: &newName})
	require.ErrorIs(t, err, ErrTeamForbidden)
	require.ErrorIs(t, apiKeySvc.DeleteTeamAPIKey(ctx, team.ID, 500, 2), ErrTeamForbidden)
	require.ErrorIs(t, apiKeySvc.DeleteTeamAPIKey(ctx, team.ID, 501, 2), ErrTeamForbidden)
	require.NoError(t, apiKeySvc.DeleteTeamAPIKey(ctx, team.ID, 500, 1))
	require.NoError(t, apiKeySvc.DeleteTeamAPIKey(ctx, team.ID, 501, 1))

	// 5. ALL roles (Owner, Admin, Member) blocked from reactivating, downgrading to inactive, or rotating StatusAPIKeyDisabled key
	baseKeyRepo.keys[ownerKey.ID].Status = StatusAPIKeyDisabled
	baseKeyRepo.keys[memberKey.ID].Status = StatusAPIKeyDisabled
	activeStatus := StatusActive
	inactiveStatus := StatusAPIKeyInactive

	for _, tc := range []struct {
		name   string
		keyID  int64
		caller int64
		req    UpdateAPIKeyRequest
	}{
		{"owner_reactivate_own_disabled", ownerKey.ID, 1, UpdateAPIKeyRequest{Status: &activeStatus}},
		{"owner_downgrade_own_disabled", ownerKey.ID, 1, UpdateAPIKeyRequest{Status: &inactiveStatus}},
		{"owner_rotate_own_disabled", ownerKey.ID, 1, UpdateAPIKeyRequest{RegenerateKey: true}},
		{"owner_reactivate_member_disabled", memberKey.ID, 1, UpdateAPIKeyRequest{Status: &activeStatus}},
		{"admin_downgrade_member_disabled", memberKey.ID, 2, UpdateAPIKeyRequest{Status: &inactiveStatus}},
		{"member_reactivate_own_disabled", memberKey.ID, 4, UpdateAPIKeyRequest{Status: &activeStatus}},
		{"member_rotate_own_disabled", memberKey.ID, 4, UpdateAPIKeyRequest{RegenerateKey: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, tc.keyID, tc.caller, tc.req)
			require.ErrorIs(t, err, ErrAPIKeyDisabledByAdmin)
		})
	}

	// 6. Risk marker must NOT be cleared on route validation failure or DB Update failure; ONLY after DB commit succeeds
	baseKeyRepo.keys[ownerKey.ID].Status = StatusAPIKeyInactive
	markAPIKeyRiskDisabled(ownerKey.ID, APIKeyRiskInfo{Reason: KeyRiskReasonAutoIPSharing, IP: "198.51.100.1"})
	_, marked := APIKeyRiskInfoFor(ownerKey.ID)
	require.True(t, marked)

	// 6a. Route validation fails (self-operated group) -> marker MUST remain
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, ownerKey.ID, 1, UpdateAPIKeyRequest{
		RegenerateKey: true,
		GroupID:       &gSelfOp,
	})
	require.ErrorIs(t, err, ErrTeamSelfOperatedNotSupported)
	_, stillMarked := APIKeyRiskInfoFor(ownerKey.ID)
	require.True(t, stillMarked, "risk marker must not be cleared when route validation fails")

	// 6b. DB Update fails -> marker MUST remain
	keyRepo.updateErr = errors.New("db write failed")
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, ownerKey.ID, 1, UpdateAPIKeyRequest{
		RegenerateKey: true,
	})
	require.Error(t, err)
	_, stillMarked = APIKeyRiskInfoFor(ownerKey.ID)
	require.True(t, stillMarked, "risk marker must not be cleared when DB Update fails")

	// 6c. DB Update succeeds -> marker IS cleared
	keyRepo.updateErr = nil
	_, err = apiKeySvc.UpdateTeamAPIKey(ctx, team.ID, ownerKey.ID, 1, UpdateAPIKeyRequest{
		RegenerateKey: true,
	})
	require.NoError(t, err)
	_, stillMarked = APIKeyRiskInfoFor(ownerKey.ID)
	require.False(t, stillMarked, "risk marker must be cleared after successful DB update")
}

func TestAPIKeyService_PersonalDeleteRejectsTeamKeyAndRiskMarkerClearedAfterCommit(t *testing.T) {
	resetAPIKeyRiskMarkers()
	t.Cleanup(resetAPIKeyRiskMarkers)

	ctx := context.Background()
	teamID := int64(77)

	// 1. Delete and Update reject team key at service layer (even for non-owner userID -> ErrAPIKeyNotFound)
	stub := &apiKeyRepoStub{
		apiKey: &APIKey{
			ID:     10,
			UserID: 1,
			TeamID: &teamID,
			Status: StatusActive,
			Key:    "test-key-must-not-leak-team-del",
		},
	}
	svc := &APIKeyService{apiKeyRepo: stub}
	err := svc.Delete(ctx, 10, 1)
	require.ErrorIs(t, err, ErrAPIKeyNotFound)
	require.Empty(t, stub.deletedIDs, "DeleteWithAudit must not be called for a team key")
	newName := "other-user-rename"
	_, err = svc.Update(ctx, 10, 999, UpdateAPIKeyRequest{Name: &newName})
	require.ErrorIs(t, err, ErrAPIKeyNotFound)

	// 2. Personal Update preserves risk marker when DB Update fails, clears after success
	personalRepo := &failingUpdateTeamAPIKeyRepo{fakeTeamAPIKeyRepo: newFakeTeamAPIKeyRepo()}
	personalRepo.seed(&APIKey{
		ID:     20,
		UserID: 1,
		Status: StatusAPIKeyInactive,
		Key:    "test-key-must-not-leak-personal-20",
	})
	personalSvc := NewAPIKeyService(personalRepo, nil, nil, nil, nil, newFakeTeamAuthCache(), &config.Config{})

	markAPIKeyRiskDisabled(20, APIKeyRiskInfo{Reason: KeyRiskReasonAutoIPSharing, IP: "198.51.100.2"})
	personalRepo.updateErr = errors.New("pg timeout")
	active := StatusActive
	_, err = personalSvc.Update(ctx, 20, 1, UpdateAPIKeyRequest{Status: &active})
	require.Error(t, err)
	_, stillMarked := APIKeyRiskInfoFor(20)
	require.True(t, stillMarked, "personal Update must not clear risk marker on DB error")

	personalRepo.updateErr = nil
	_, err = personalSvc.Update(ctx, 20, 1, UpdateAPIKeyRequest{Status: &active})
	require.NoError(t, err)
	_, stillMarked = APIKeyRiskInfoFor(20)
	require.False(t, stillMarked, "personal Update must clear risk marker once DB Update succeeds")
}

type keyRotationTeamRepoStub struct {
	APIKeyRepository
	personalKeys []APIKey
	allKeys      []APIKey
}

func (s *keyRotationTeamRepoStub) ListAllByUserID(context.Context, int64, APIKeyListFilters) ([]APIKey, error) {
	return s.personalKeys, nil
}

func (s *keyRotationTeamRepoStub) ListAllByUserIDIncludingTeams(context.Context, int64, APIKeyListFilters) ([]APIKey, error) {
	return s.allKeys, nil
}

func TestKeyRotationGate_IncludesActiveTeamAPIKeys(t *testing.T) {
	cutoff := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	teamID := int64(88)
	oldTime := cutoff.Add(-24 * time.Hour)
	newTime := cutoff.Add(time.Hour)

	repo := &keyRotationTeamRepoStub{
		personalKeys: nil, // user has zero personal keys
		allKeys: []APIKey{
			{ID: 501, UserID: 7, TeamID: &teamID, Status: StatusAPIKeyActive, CreatedAt: oldTime},
		},
	}
	apiKeySvc := &APIKeyService{apiKeyRepo: repo}
	gate := NewKeyRotationGateService(apiKeySvc, keyRotationTestConfig(t, true, cutoff), nil)

	// Unrotated active team key must block the gate even with zero personal keys.
	status, err := gate.Evaluate(context.Background(), 7)
	require.NoError(t, err)
	require.True(t, status.Required)
	require.Equal(t, KeyRotationReasonRotationRequired, status.Reason)
	require.Equal(t, 1, status.ActiveKeyCount)
	require.Equal(t, 1, status.PendingKeyCount)

	// Once the team key is rotated at/after cutoff, the gate opens.
	repo.allKeys[0].KeyRotatedAt = &newTime
	status, err = gate.Evaluate(context.Background(), 7)
	require.NoError(t, err)
	require.False(t, status.Required)
	require.Equal(t, KeyRotationReasonAllKeysRotated, status.Reason)
}

type fenceTrackingBillingCache struct {
	BillingCache

	mu           sync.Mutex
	teamFences   map[int64]string
	userFences   map[int64]string
	teamInflight map[int64]bool
	userInflight map[int64]bool
	teamFenceErr error
	userFenceErr error
	teamAcquires int
	teamReleases int
	userAcquires int
	userReleases int
}

func (c *fenceTrackingBillingCache) AcquireTeamInflightBalanceFence(_ context.Context, teamID int64, token string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.teamFenceErr != nil {
		return false, c.teamFenceErr
	}
	if c.teamInflight[teamID] || c.teamFences[teamID] != "" {
		return false, nil
	}
	c.teamFences[teamID] = token
	c.teamAcquires++
	return true, nil
}

func (c *fenceTrackingBillingCache) ReleaseTeamInflightBalanceFence(_ context.Context, teamID int64, token string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.teamFences[teamID] == token {
		delete(c.teamFences, teamID)
		c.teamReleases++
	}
	return nil
}

func (c *fenceTrackingBillingCache) AcquireInflightBalanceFence(_ context.Context, userID int64, token string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.userFenceErr != nil {
		return false, c.userFenceErr
	}
	if c.userInflight[userID] || c.userFences[userID] != "" {
		return false, nil
	}
	c.userFences[userID] = token
	c.userAcquires++
	return true, nil
}

func (c *fenceTrackingBillingCache) ReleaseInflightBalanceFence(_ context.Context, userID int64, token string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.userFences[userID] == token {
		delete(c.userFences, userID)
		c.userReleases++
	}
	return nil
}

func (c *fenceTrackingBillingCache) InvalidateUserBalance(context.Context, int64) error { return nil }
func (c *fenceTrackingBillingCache) InvalidateTeamBalance(context.Context, int64) error { return nil }

func (c *fenceTrackingBillingCache) isTeamFenced(teamID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.teamFences[teamID] != ""
}

func (c *fenceTrackingBillingCache) isUserFenced(userID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userFences[userID] != ""
}

type fenceObservingTeamRepo struct {
	*memAdminTeamRepo
	cache                    *fenceTrackingBillingCache
	observedUserFenceDeposit bool
	observedTeamFenceOp      map[string]bool
}

func (r *fenceObservingTeamRepo) DepositToTeamAtomic(ctx context.Context, teamID, actorUserID int64, amount decimal.Decimal, refID, note string) (*TeamWalletTransferResult, error) {
	r.observedUserFenceDeposit = r.cache.isUserFenced(actorUserID)
	return r.memAdminTeamRepo.DepositToTeamAtomic(ctx, teamID, actorUserID, amount, refID, note)
}

func (r *fenceObservingTeamRepo) WithdrawFromTeamAtomic(ctx context.Context, teamID, ownerUserID int64, amount decimal.Decimal, refID, note string) (*TeamWalletTransferResult, error) {
	r.observedTeamFenceOp["withdraw"] = r.cache.isTeamFenced(teamID)
	return r.memAdminTeamRepo.WithdrawFromTeamAtomic(ctx, teamID, ownerUserID, amount, refID, note)
}

func (r *fenceObservingTeamRepo) GetWalletLedgerByRef(_ context.Context, teamID int64, refID string) (*TeamWalletLedgerEntry, decimal.Decimal, error) {
	for i := range r.ledger[teamID] {
		entry := r.ledger[teamID][i]
		if entry.RefID == refID {
			cp := entry
			if entry.UserBalanceAfter != nil {
				u := *entry.UserBalanceAfter
				cp.UserBalanceAfter = &u
			}
			return &cp, decimal.NewFromFloat(entry.Amount).Truncate(8), nil
		}
	}
	return nil, decimal.Zero, nil
}

func (r *fenceObservingTeamRepo) AdminAdjustTeamBalanceAtomic(ctx context.Context, teamID, adminUserID int64, delta decimal.Decimal, refID, note string) (*TeamWalletTransferResult, error) {
	op := "admin_credit"
	if delta.IsNegative() {
		op = "admin_debit"
	}
	r.observedTeamFenceOp[op] = r.cache.isTeamFenced(teamID)
	t, ok := r.teams[teamID]
	if !ok || t.DeletedAt != nil {
		return nil, ErrTeamNotFound
	}
	next := decimal.NewFromFloat(t.Balance).Add(delta)
	t.Balance, _ = next.Float64()
	entry := TeamWalletLedgerEntry{
		ID:               r.nextLedgerID,
		TeamID:           teamID,
		ActorUserID:      adminUserID,
		Action:           TeamWalletActionAdminAdjust,
		Amount:           delta.InexactFloat64(),
		TeamBalanceAfter: t.Balance,
		RefID:            refID,
		Note:             note,
	}
	r.nextLedgerID++
	r.ledger[teamID] = append(r.ledger[teamID], entry)
	return &TeamWalletTransferResult{
		TeamBalance: t.Balance,
		Ledger:      &entry,
	}, nil
}

func TestTeamService_InflightFenceHeldDuringMutationsAndAdminAdjustParity(t *testing.T) {
	baseRepo := newMemTeamRepo()
	cache := &fenceTrackingBillingCache{
		teamFences:   map[int64]string{},
		userFences:   map[int64]string{},
		teamInflight: map[int64]bool{},
		userInflight: map[int64]bool{},
	}
	repo := &fenceObservingTeamRepo{
		memAdminTeamRepo:    &memAdminTeamRepo{memTeamRepo: baseRepo},
		cache:               cache,
		observedTeamFenceOp: map[string]bool{},
	}
	repo.users[1] = &TeamUserRecord{ID: 1, Email: "owner@example.com", Username: "owner", Status: StatusActive, Balance: decimal.NewFromInt(100)}

	billingCache := NewBillingCacheService(cache, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(billingCache.Stop)

	svc := NewTeamService(repo, billingCache, nil, nil)
	ctx := context.Background()

	team, err := svc.CreateTeam(ctx, 1, CreateTeamRequest{Name: "Fence Team"})
	require.NoError(t, err)

	// Deposit holds user fence across repo call and releases afterward
	_, err = svc.DepositToTeam(ctx, team.ID, 1, 25, "dep-fence-1", "")
	require.NoError(t, err)
	require.True(t, repo.observedUserFenceDeposit, "user inflight fence must be held during DepositToTeamAtomic")
	require.False(t, cache.isUserFenced(1), "user inflight fence must be released after DepositToTeam")
	require.Equal(t, 1, cache.userAcquires)
	require.Equal(t, 1, cache.userReleases)

	// Withdraw holds team fence across repo call and releases afterward
	_, err = svc.WithdrawFromTeam(ctx, team.ID, 1, 10, "wd-fence-1", "")
	require.NoError(t, err)
	require.True(t, repo.observedTeamFenceOp["withdraw"], "team inflight fence must be held during WithdrawFromTeamAtomic")
	require.False(t, cache.isTeamFenced(team.ID), "team inflight fence must be released after WithdrawFromTeam")

	// Admin negative adjust is blocked by active team inflight, while positive adjust still succeeds
	cache.teamInflight[team.ID] = true
	_, err = svc.AdminAdjustTeamBalance(ctx, team.ID, 99, -5, "adm-deb-blocked", "")
	require.ErrorIs(t, err, ErrTeamInflightRequestsActive)

	_, err = svc.AdminAdjustTeamBalance(ctx, team.ID, 99, 5, "adm-cred-allowed", "")
	require.NoError(t, err)
	require.False(t, repo.observedTeamFenceOp["admin_credit"], "positive admin credit should not require team inflight fence")

	// Once idle, admin negative adjust holds and releases the team fence
	cache.teamInflight[team.ID] = false
	_, err = svc.AdminAdjustTeamBalance(ctx, team.ID, 99, -5, "adm-deb-ok", "")
	require.NoError(t, err)
	require.True(t, repo.observedTeamFenceOp["admin_debit"], "negative admin adjust must hold team inflight fence")
	require.False(t, cache.isTeamFenced(team.ID), "team inflight fence must be released after AdminAdjustTeamBalance")
	require.Equal(t, cache.teamAcquires, cache.teamReleases)
}

func TestTeamService_PreFenceAuthPreventsUnauthorizedFenceDoS(t *testing.T) {
	baseRepo := newMemTeamRepo()
	cache := &fenceTrackingBillingCache{
		teamFences:   map[int64]string{},
		userFences:   map[int64]string{},
		teamInflight: map[int64]bool{},
		userInflight: map[int64]bool{},
	}
	repo := &fenceObservingTeamRepo{
		memAdminTeamRepo:    &memAdminTeamRepo{memTeamRepo: baseRepo},
		cache:               cache,
		observedTeamFenceOp: map[string]bool{},
	}
	repo.users[1] = &TeamUserRecord{ID: 1, Email: "owner@example.com", Username: "owner", Status: StatusActive, Balance: decimal.NewFromInt(100)}
	repo.users[2] = &TeamUserRecord{ID: 2, Email: "admin@example.com", Username: "admin", Status: StatusActive, Balance: decimal.NewFromInt(50)}
	repo.users[3] = &TeamUserRecord{ID: 3, Email: "member@example.com", Username: "member", Status: StatusActive, Balance: decimal.NewFromInt(50)}
	repo.users[4] = &TeamUserRecord{ID: 4, Email: "outsider@example.com", Username: "outsider", Status: StatusActive, Balance: decimal.NewFromInt(50)}

	billingCache := NewBillingCacheService(cache, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(billingCache.Stop)

	svc := NewTeamService(repo, billingCache, nil, nil)
	ctx := context.Background()

	team, err := svc.CreateTeam(ctx, 1, CreateTeamRequest{Name: "Victim Team"})
	require.NoError(t, err)
	repo.members[team.ID][2] = &TeamMember{ID: 22, TeamID: team.ID, UserID: 2, Role: TeamRoleAdmin, Status: TeamMemberStatusActive}
	repo.members[team.ID][3] = &TeamMember{ID: 23, TeamID: team.ID, UserID: 3, Role: TeamRoleMember, Status: TeamMemberStatusActive}

	// Non-owners (outsider, regular member, admin) must be rejected BEFORE touching the team's Redis fence.
	for _, attackerID := range []int64{4, 3, 2} {
		_, err = svc.WithdrawFromTeam(ctx, team.ID, attackerID, 5, "dos-wd", "")
		require.ErrorIs(t, err, ErrTeamForbidden)
		_, err = svc.DissolveTeam(ctx, team.ID, attackerID)
		require.ErrorIs(t, err, ErrTeamForbidden)
		_, err = svc.TransferOwnership(ctx, team.ID, attackerID, 1)
		require.ErrorIs(t, err, ErrTeamForbidden)
	}
	// Missing team IDs must also fail without installing a Redis fence.
	_, err = svc.WithdrawFromTeam(ctx, 99999, 1, 5, "missing-wd", "")
	require.ErrorIs(t, err, ErrTeamNotFound)
	_, err = svc.DissolveTeam(ctx, 99999, 1)
	require.ErrorIs(t, err, ErrTeamNotFound)
	_, err = svc.TransferOwnership(ctx, 99999, 1, 2)
	require.ErrorIs(t, err, ErrTeamNotFound)
	_, err = svc.AdminDissolveTeam(ctx, 99999)
	require.ErrorIs(t, err, ErrTeamNotFound)
	_, err = svc.AdminAdjustTeamBalance(ctx, 99999, 99, -5, "missing-adj", "")
	require.ErrorIs(t, err, ErrTeamNotFound)

	// Disabled team transfer fails before acquiring the team fence.
	repo.teams[team.ID].Status = TeamStatusDisabled
	_, err = svc.TransferOwnership(ctx, team.ID, 1, 2)
	require.ErrorIs(t, err, ErrTeamDisabled)
	repo.teams[team.ID].Status = TeamStatusActive

	// Unauthorized deposit (outsider or regular member) fails before acquiring user fence.
	_, err = svc.DepositToTeam(ctx, team.ID, 4, 10, "dos-dep-out", "")
	require.ErrorIs(t, err, ErrTeamNotMember)
	_, err = svc.DepositToTeam(ctx, team.ID, 3, 10, "dos-dep-mem", "")
	require.ErrorIs(t, err, ErrTeamForbidden)

	require.Zero(t, cache.teamAcquires, "unauthorized or invalid operations must never acquire team Redis fence")
	require.Zero(t, cache.userAcquires, "unauthorized deposit must never acquire user Redis fence")
}

func TestTeamService_CommittedReplayBypassesInflightFenceAndPreservesAuth(t *testing.T) {
	baseRepo := newMemTeamRepo()
	cache := &fenceTrackingBillingCache{
		teamFences:   map[int64]string{},
		userFences:   map[int64]string{},
		teamInflight: map[int64]bool{},
		userInflight: map[int64]bool{},
	}
	repo := &fenceObservingTeamRepo{
		memAdminTeamRepo:    &memAdminTeamRepo{memTeamRepo: baseRepo},
		cache:               cache,
		observedTeamFenceOp: map[string]bool{},
	}
	repo.users[1] = &TeamUserRecord{ID: 1, Email: "owner@example.com", Username: "owner", Status: StatusActive, Balance: decimal.NewFromInt(100)}
	repo.users[2] = &TeamUserRecord{ID: 2, Email: "admin@example.com", Username: "admin", Status: StatusActive, Balance: decimal.NewFromInt(50)}
	repo.users[3] = &TeamUserRecord{ID: 3, Email: "member@example.com", Username: "member", Status: StatusActive, Balance: decimal.NewFromInt(50)}

	billingCache := NewBillingCacheService(cache, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(billingCache.Stop)

	svc := NewTeamService(repo, billingCache, nil, nil)
	ctx := context.Background()

	team, err := svc.CreateTeam(ctx, 1, CreateTeamRequest{Name: "Replay Team"})
	require.NoError(t, err)
	repo.members[team.ID][2] = &TeamMember{ID: 22, TeamID: team.ID, UserID: 2, Role: TeamRoleAdmin, Status: TeamMemberStatusActive}
	repo.members[team.ID][3] = &TeamMember{ID: 23, TeamID: team.ID, UserID: 3, Role: TeamRoleMember, Status: TeamMemberStatusActive}

	// Commit initial deposit, withdraw, and negative admin adjust while idle.
	depRes, err := svc.DepositToTeam(ctx, team.ID, 1, 40, "dep-commit-1", "seed")
	require.NoError(t, err)
	require.False(t, depRes.IdempotentReplay)

	wdRes, err := svc.WithdrawFromTeam(ctx, team.ID, 1, 10, "wd-commit-1", "cashout")
	require.NoError(t, err)
	require.False(t, wdRes.IdempotentReplay)

	admRes, err := svc.AdminAdjustTeamBalance(ctx, team.ID, 99, -5, "adm-commit-1", "correction")
	require.NoError(t, err)
	require.False(t, admRes.IdempotentReplay)

	teamAcqBefore := cache.teamAcquires
	userAcqBefore := cache.userAcquires

	// Simulate both active in-flight traffic AND Redis outage on the fence path.
	cache.userInflight[1] = true
	cache.teamInflight[team.ID] = true
	cache.userFenceErr = errors.New("redis unavailable")
	cache.teamFenceErr = errors.New("redis unavailable")

	// Exact replays must recover the committed receipts without touching Redis.
	depReplay, err := svc.DepositToTeam(ctx, team.ID, 1, 40, "dep-commit-1", "seed")
	require.NoError(t, err)
	require.True(t, depReplay.IdempotentReplay)
	require.Equal(t, depRes.Ledger.ID, depReplay.Ledger.ID)
	require.InDelta(t, depRes.TeamBalance, depReplay.TeamBalance, 1e-9)

	wdReplay, err := svc.WithdrawFromTeam(ctx, team.ID, 1, 10, "wd-commit-1", "cashout")
	require.NoError(t, err)
	require.True(t, wdReplay.IdempotentReplay)
	require.Equal(t, wdRes.Ledger.ID, wdReplay.Ledger.ID)
	require.InDelta(t, wdRes.TeamBalance, wdReplay.TeamBalance, 1e-9)

	admReplay, err := svc.AdminAdjustTeamBalance(ctx, team.ID, 99, -5, "adm-commit-1", "correction")
	require.NoError(t, err)
	require.True(t, admReplay.IdempotentReplay)
	require.Equal(t, admRes.Ledger.ID, admReplay.Ledger.ID)

	// Mismatched amount or different actor must return ErrTeamRefIDConflict, not leak the receipt.
	_, err = svc.DepositToTeam(ctx, team.ID, 1, 41, "dep-commit-1", "")
	require.ErrorIs(t, err, ErrTeamRefIDConflict)
	_, err = svc.DepositToTeam(ctx, team.ID, 2, 40, "dep-commit-1", "")
	require.ErrorIs(t, err, ErrTeamRefIDConflict)
	_, err = svc.WithdrawFromTeam(ctx, team.ID, 1, 11, "wd-commit-1", "")
	require.ErrorIs(t, err, ErrTeamRefIDConflict)
	_, err = svc.AdminAdjustTeamBalance(ctx, team.ID, 99, -6, "adm-commit-1", "")
	require.ErrorIs(t, err, ErrTeamRefIDConflict)

	// Unauthorized caller must get ErrTeamForbidden even when supplying a valid committed ref_id.
	_, err = svc.DepositToTeam(ctx, team.ID, 3, 40, "dep-commit-1", "")
	require.ErrorIs(t, err, ErrTeamForbidden)
	_, err = svc.WithdrawFromTeam(ctx, team.ID, 2, 10, "wd-commit-1", "")
	require.ErrorIs(t, err, ErrTeamForbidden)

	// A brand-new ref_id still hits the fence and fails closed during outage.
	_, err = svc.DepositToTeam(ctx, team.ID, 1, 5, "dep-new-blocked", "")
	require.ErrorIs(t, err, ErrServiceUnavailable)
	_, err = svc.WithdrawFromTeam(ctx, team.ID, 1, 5, "wd-new-blocked", "")
	require.ErrorIs(t, err, ErrServiceUnavailable)

	require.Equal(t, teamAcqBefore, cache.teamAcquires)
	require.Equal(t, userAcqBefore, cache.userAcquires)
}

type stubGateTeamAPIKeyRepo struct {
	APIKeyRepository
	personalKeys []APIKey
	allKeys      []APIKey
}

func (r *stubGateTeamAPIKeyRepo) ListAllByUserID(_ context.Context, _ int64, _ APIKeyListFilters) ([]APIKey, error) {
	return r.personalKeys, nil
}

func (r *stubGateTeamAPIKeyRepo) ListAllByUserIDIncludingTeams(_ context.Context, _ int64, _ APIKeyListFilters) ([]APIKey, error) {
	return r.allKeys, nil
}

func TestAPIKeyService_ListActiveKeysByUserIncludingTeams_SkipsTeamsWhenFeatureDisabled(t *testing.T) {
	teamID := int64(42)
	repo := &stubGateTeamAPIKeyRepo{
		personalKeys: []APIKey{{ID: 1, UserID: 7, Status: StatusAPIKeyActive}},
		allKeys: []APIKey{
			{ID: 1, UserID: 7, Status: StatusAPIKeyActive},
			{ID: 2, UserID: 7, TeamID: &teamID, Status: StatusAPIKeyActive},
		},
	}
	settingSvc := NewSettingService(&stubTeamSettingRepo{
		values: map[string]string{SettingKeyTeamsEnabled: "false"},
	}, nil)
	svc := NewAPIKeyService(repo, nil, nil, nil, nil, nil, &config.Config{})
	svc.SetTeamDependencies(nil, settingSvc)

	keys, err := svc.ListActiveKeysByUserIncludingTeams(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, int64(1), keys[0].ID)
}
