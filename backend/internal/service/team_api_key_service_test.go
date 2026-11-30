//go:build unit

package service

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type fakeTeamAPIKeyRepo struct {
	APIKeyRepository

	mu           sync.Mutex
	keys         map[int64]*APIKey
	nextID       int64
	disabledTeam []int64
	disabledUser [][2]int64
}

func newFakeTeamAPIKeyRepo() *fakeTeamAPIKeyRepo {
	return &fakeTeamAPIKeyRepo{
		keys:   make(map[int64]*APIKey),
		nextID: 1,
	}
}

func (r *fakeTeamAPIKeyRepo) seed(k *APIKey) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *k
	if cp.ID == 0 {
		cp.ID = r.nextID
		r.nextID++
	} else if cp.ID >= r.nextID {
		r.nextID = cp.ID + 1
	}
	r.keys[cp.ID] = &cp
}

func (r *fakeTeamAPIKeyRepo) Create(_ context.Context, key *APIKey) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if key.ID == 0 {
		key.ID = r.nextID
		r.nextID++
	}
	cp := *key
	r.keys[cp.ID] = &cp
	return nil
}

func (r *fakeTeamAPIKeyRepo) GetByID(_ context.Context, id int64) (*APIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[id]
	if !ok {
		return nil, ErrAPIKeyNotFound
	}
	cp := *k
	return &cp, nil
}

func (r *fakeTeamAPIKeyRepo) Update(_ context.Context, key *APIKey, fields APIKeyUpdateFields) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.keys[key.ID]
	if !ok {
		return ErrAPIKeyNotFound
	}
	cp := *cur
	if fields.Name {
		cp.Name = key.Name
	}
	if fields.Status {
		cp.Status = key.Status
	}
	if fields.Key {
		cp.Key = key.Key
		cp.KeyHash = key.KeyHash
		cp.KeyPrefix = key.KeyPrefix
		cp.KeyRotatedAt = key.KeyRotatedAt
	}
	if fields.GroupID {
		cp.GroupID = key.GroupID
	}
	if fields.Quota {
		cp.Quota = key.Quota
	}
	r.keys[key.ID] = &cp
	return nil
}

func (r *fakeTeamAPIKeyRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.keys[id]; !ok {
		return ErrAPIKeyNotFound
	}
	delete(r.keys, id)
	return nil
}

func (r *fakeTeamAPIKeyRepo) DeleteWithAudit(ctx context.Context, id int64) error {
	return r.Delete(ctx, id)
}

func (r *fakeTeamAPIKeyRepo) ExistsByKey(_ context.Context, key string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range r.keys {
		if k.Key == key {
			return true, nil
		}
	}
	return false, nil
}

func (r *fakeTeamAPIKeyRepo) ReplaceGroupRoutes(_ context.Context, id int64, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if k, ok := r.keys[id]; ok {
		k.RouteGroupIDs = append([]int64(nil), groupIDs...)
	}
	return nil
}

func (r *fakeTeamAPIKeyRepo) ListByTeamID(_ context.Context, teamID int64, onlyUserID *int64, params pagination.PaginationParams, _ APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []APIKey
	for _, k := range r.keys {
		if k.TeamID == nil || *k.TeamID != teamID {
			continue
		}
		if onlyUserID != nil && k.UserID != *onlyUserID {
			continue
		}
		out = append(out, *k)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *fakeTeamAPIKeyRepo) CountActiveByTeamID(_ context.Context, teamID int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var cnt int64
	for _, k := range r.keys {
		if k.TeamID != nil && *k.TeamID == teamID && k.Status != StatusAPIKeyDisabled {
			cnt++
		}
	}
	return cnt, nil
}

func (r *fakeTeamAPIKeyRepo) DisableTeamKeysByTeamID(_ context.Context, teamID int64) error {
	return r.DisableTeamKeysByTeamIDTx(context.Background(), nil, teamID)
}

func (r *fakeTeamAPIKeyRepo) DisableTeamKeysByTeamIDTx(_ context.Context, _ *sql.Tx, teamID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.disabledTeam = append(r.disabledTeam, teamID)
	for _, k := range r.keys {
		if k.TeamID != nil && *k.TeamID == teamID {
			k.Status = StatusAPIKeyDisabled
		}
	}
	return nil
}

func (r *fakeTeamAPIKeyRepo) DisableTeamKeysByTeamAndUserID(_ context.Context, teamID, userID int64) error {
	return r.DisableTeamKeysByTeamAndUserIDTx(context.Background(), nil, teamID, userID)
}

func (r *fakeTeamAPIKeyRepo) DisableTeamKeysByTeamAndUserIDTx(_ context.Context, _ *sql.Tx, teamID, userID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.disabledUser = append(r.disabledUser, [2]int64{teamID, userID})
	for _, k := range r.keys {
		if k.TeamID != nil && *k.TeamID == teamID && k.UserID == userID {
			k.Status = StatusAPIKeyDisabled
		}
	}
	return nil
}

func (r *fakeTeamAPIKeyRepo) ListKeyHashesByTeamID(_ context.Context, teamID int64) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var hashes []string
	for _, k := range r.keys {
		if k.TeamID != nil && *k.TeamID == teamID && k.KeyHash != "" {
			hashes = append(hashes, k.KeyHash)
		}
	}
	return hashes, nil
}

func (r *fakeTeamAPIKeyRepo) ListKeyHashesByTeamAndUserID(_ context.Context, teamID, userID int64) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var hashes []string
	for _, k := range r.keys {
		if k.TeamID != nil && *k.TeamID == teamID && k.UserID == userID && k.KeyHash != "" {
			hashes = append(hashes, k.KeyHash)
		}
	}
	return hashes, nil
}

type fakeTeamAuthCache struct {
	APIKeyCache
	mu      sync.Mutex
	entries map[string]*APIKeyAuthCacheEntry
	deleted []string
}

func newFakeTeamAuthCache() *fakeTeamAuthCache {
	return &fakeTeamAuthCache{entries: make(map[string]*APIKeyAuthCacheEntry)}
}

func (c *fakeTeamAuthCache) GetAuthCache(_ context.Context, cacheKey string) (*APIKeyAuthCacheEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[cacheKey]
	if !ok {
		return nil, errors.New("miss")
	}
	return v, nil
}
func (c *fakeTeamAuthCache) SetAuthCache(_ context.Context, cacheKey string, entry *APIKeyAuthCacheEntry, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[cacheKey] = entry
	return nil
}
func (c *fakeTeamAuthCache) DeleteAuthCache(_ context.Context, cacheKey string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, cacheKey)
	c.deleted = append(c.deleted, cacheKey)
	return nil
}
func (c *fakeTeamAuthCache) PublishAuthCacheInvalidation(_ context.Context, _ string) error {
	return nil
}
func (c *fakeTeamAuthCache) SubscribeAuthCacheInvalidation(_ context.Context, _ func(string)) error {
	return nil
}

type fakeTeamUserRepo struct {
	UserRepository
	users map[int64]*User
}

func (r *fakeTeamUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

type fakeTeamGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *fakeTeamGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func TestAPIKeyAuthSnapshot_TeamProjectionAndCacheMissOnMissingTeam(t *testing.T) {
	teamID := int64(42)
	subID := int64(7)
	dailyLimit := 100.0
	quotaLimit := 25.0
	now := time.Now().UTC().Truncate(time.Second)

	svc := &APIKeyService{}
	src := &APIKey{
		ID:     10,
		UserID: 5,
		TeamID: &teamID,
		Name:   "team-key",
		Status: StatusActive,
		User:   &User{ID: 5, Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
		Team: &APIKeyTeamContext{
			ID:               teamID,
			Name:             "Alpha",
			Status:           TeamStatusActive,
			OwnerUserID:      5,
			SubsiteID:        &subID,
			Balance:          88.5,
			DailyLimitUSD:    &dailyLimit,
			DailyUsageUSD:    12.5,
			DailyWindowStart: &now,
		},
		TeamMember: &APIKeyTeamMemberContext{
			ID:         77,
			Role:       TeamRoleAdmin,
			Status:     TeamMemberStatusActive,
			QuotaLimit: quotaLimit,
			QuotaUsed:  3.0,
		},
	}

	snap := svc.snapshotFromAPIKey(context.Background(), src)
	require.NotNil(t, snap)
	require.NotNil(t, snap.TeamID)
	require.Equal(t, teamID, *snap.TeamID)
	require.NotNil(t, snap.Team)
	require.Equal(t, 88.5, snap.Team.Balance)
	require.NotNil(t, snap.TeamMember)
	require.Equal(t, TeamRoleAdmin, snap.TeamMember.Role)

	restored := svc.snapshotToAPIKey("test-key-must-not-leak", snap)
	require.NotNil(t, restored)
	require.NotNil(t, restored.TeamID)
	require.Equal(t, teamID, *restored.TeamID)
	require.NotNil(t, restored.Team)
	require.Equal(t, 88.5, restored.Team.Balance)
	require.NotNil(t, restored.Team.SubsiteID)
	require.Equal(t, subID, *restored.Team.SubsiteID)
	require.NotNil(t, restored.TeamMember)
	require.Equal(t, 3.0, restored.TeamMember.QuotaUsed)

	// Legacy/corrupt cache entry with TeamID set but Team == nil must be treated as miss.
	_, hit, entryErr := svc.applyAuthCacheEntry("test-key-must-not-leak", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{
			Version:            apiKeyAuthSnapshotVersion,
			APIKeyID:           10,
			UserID:             5,
			TeamID:             &teamID,
			TeamIdentityLoaded: true,
			Status:             StatusActive,
			User:               APIKeyAuthUserSnapshot{ID: 5, Status: StatusActive},
			Team:               nil,
		},
	})
	require.NoError(t, entryErr)
	require.False(t, hit)

	// Legacy snapshot written without TeamIdentityLoaded marker must fail as cache miss.
	_, hitLegacy, errLegacy := svc.applyAuthCacheEntry("test-key-must-not-leak", &APIKeyAuthCacheEntry{
		Snapshot: &APIKeyAuthSnapshot{
			Version:            apiKeyAuthSnapshotVersion,
			APIKeyID:           11,
			UserID:             5,
			TeamIdentityLoaded: false,
			Status:             StatusActive,
			User:               APIKeyAuthUserSnapshot{ID: 5, Status: StatusActive},
		},
	})
	require.NoError(t, errLegacy)
	require.False(t, hitLegacy)
}

func TestTeamPlatformHooks_DissolveDeactivateAndBalanceInvalidation(t *testing.T) {
	keyRepo := newFakeTeamAPIKeyRepo()
	cache := newFakeTeamAuthCache()
	svc := NewAPIKeyService(keyRepo, nil, nil, nil, nil, cache, &config.Config{})

	teamID := int64(9)
	hash101 := HashAPIKey("team-key-user-101")
	hash102 := HashAPIKey("team-key-user-102")
	keyRepo.seed(&APIKey{ID: 1, TeamID: &teamID, UserID: 101, KeyHash: hash101, Status: StatusActive})
	keyRepo.seed(&APIKey{ID: 2, TeamID: &teamID, UserID: 102, KeyHash: hash102, Status: StatusActive})

	hooks := NewTeamPlatformHooks(svc, nil)

	// 1. Deactivating member 101 disables only member 101's team keys and invalidates hash101.
	require.NoError(t, hooks.OnMemberDeactivatedTx(context.Background(), nil, teamID, 101))
	k1, _ := keyRepo.GetByID(context.Background(), 1)
	k2, _ := keyRepo.GetByID(context.Background(), 2)
	require.Equal(t, StatusAPIKeyDisabled, k1.Status)
	require.Equal(t, StatusActive, k2.Status)

	hooks.AfterMemberDeactivated(context.Background(), teamID, 101)
	require.Contains(t, cache.deleted, hash101)

	// 2. Dissolving team disables all team keys and invalidates all team key hashes.
	cache.deleted = nil
	require.NoError(t, hooks.OnTeamDissolvedTx(context.Background(), nil, teamID))
	k2, _ = keyRepo.GetByID(context.Background(), 2)
	require.Equal(t, StatusAPIKeyDisabled, k2.Status)

	hooks.AfterTeamDissolved(context.Background(), teamID)
	require.Contains(t, cache.deleted, hash101)
	require.Contains(t, cache.deleted, hash102)

	// 3. Balance/status change invalidates team key auth caches.
	cache.deleted = nil
	hooks.OnTeamBalanceOrStatusChanged(context.Background(), teamID)
	require.Len(t, cache.deleted, 2)
}

func TestTeamAPIKeyService_CreateListUpdateDeleteAndRBAC(t *testing.T) {
	teamRepo := newMemTeamRepo()
	keyRepo := newFakeTeamAPIKeyRepo()
	userRepo := &fakeTeamUserRepo{users: map[int64]*User{
		1: {ID: 1, Status: StatusActive, Role: RoleUser, Email: "owner@example.test"},
		2: {ID: 2, Status: StatusActive, Role: RoleUser, Email: "member@example.test"},
	}}
	groupRepo := &fakeTeamGroupRepo{groups: map[int64]*Group{
		10: {ID: 10, Name: "payg", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard},
		11: {ID: 11, Name: "sub", Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription},
	}}

	teamRepo.users[1] = &TeamUserRecord{ID: 1, Email: "owner@example.test", Username: "owner", Status: StatusActive}
	teamRepo.users[2] = &TeamUserRecord{ID: 2, Email: "member@example.test", Username: "member", Status: StatusActive}
	teamSvc := NewTeamService(teamRepo, nil, nil, NewSettingService(nil, &config.Config{}))
	maxMem := 10
	maxKeys := 2
	allowMem := false
	team, err := teamSvc.CreateTeam(context.Background(), 1, CreateTeamRequest{
		Name:                   "Dev Team",
		MaxMembers:             &maxMem,
		MaxAPIKeys:             &maxKeys,
		AllowMemberKeyCreation: &allowMem,
	})
	require.NoError(t, err)
	teamRepo.members[team.ID][2] = &TeamMember{
		ID: 202, TeamID: team.ID, UserID: 2, Role: TeamRoleMember, Status: TeamMemberStatusActive, JoinedAt: time.Now(),
	}

	apiKeySvc := NewAPIKeyService(keyRepo, userRepo, groupRepo, nil, nil, newFakeTeamAuthCache(), &config.Config{})
	apiKeySvc.SetTeamDependencies(teamRepo, nil)

	gSub := int64(11)
	gPayg := int64(10)

	// 1. Subscription group rejected for team keys.
	_, err = apiKeySvc.CreateTeamAPIKey(context.Background(), team.ID, 1, CreateAPIKeyRequest{
		Name: "bad-sub", GroupID: &gSub,
	})
	require.ErrorIs(t, err, ErrTeamSubscriptionNotSupported)

	// 2. Member forbidden when allow_member_key_creation=false.
	_, err = apiKeySvc.CreateTeamAPIKey(context.Background(), team.ID, 2, CreateAPIKeyRequest{
		Name: "mem-key", GroupID: &gPayg,
	})
	require.ErrorIs(t, err, ErrTeamForbidden)

	// 3. Owner creates 2 keys hitting max_api_keys=2, 3rd key fails.
	k1, err := apiKeySvc.CreateTeamAPIKey(context.Background(), team.ID, 1, CreateAPIKeyRequest{
		Name: "owner-k1", GroupID: &gPayg,
	})
	require.NoError(t, err)
	require.NotNil(t, k1.TeamID)
	require.Equal(t, team.ID, *k1.TeamID)

	// 4. Enable allow_member_key_creation=true, member creates 2nd key.
	teamRepo.teams[team.ID].AllowMemberKeyCreation = true
	k2, err := apiKeySvc.CreateTeamAPIKey(context.Background(), team.ID, 2, CreateAPIKeyRequest{
		Name: "member-k2", GroupID: &gPayg,
	})
	require.NoError(t, err)

	// 5. 3rd key rejected by max_api_keys=2.
	_, err = apiKeySvc.CreateTeamAPIKey(context.Background(), team.ID, 1, CreateAPIKeyRequest{
		Name: "owner-k3", GroupID: &gPayg,
	})
	require.ErrorIs(t, err, ErrTeamAPIKeyLimitReached)

	// 6. List scoping: member sees only own key, owner sees both.
	memKeys, _, err := apiKeySvc.ListTeamAPIKeys(context.Background(), team.ID, 2, pagination.PaginationParams{Page: 1, PageSize: 20}, APIKeyListFilters{})
	require.NoError(t, err)
	require.Len(t, memKeys, 1)
	require.Equal(t, k2.ID, memKeys[0].ID)

	ownerKeys, _, err := apiKeySvc.ListTeamAPIKeys(context.Background(), team.ID, 1, pagination.PaginationParams{Page: 1, PageSize: 20}, APIKeyListFilters{})
	require.NoError(t, err)
	require.Len(t, ownerKeys, 2)

	// 7. Member cannot update owner's key; owner can update member's key.
	newName := "renamed-by-member"
	_, err = apiKeySvc.UpdateTeamAPIKey(context.Background(), team.ID, k1.ID, 2, UpdateAPIKeyRequest{Name: &newName})
	require.ErrorIs(t, err, ErrTeamForbidden)

	updated, err := apiKeySvc.UpdateTeamAPIKey(context.Background(), team.ID, k2.ID, 1, UpdateAPIKeyRequest{Name: &newName})
	require.NoError(t, err)
	require.Equal(t, "renamed-by-member", updated.Name)

	// 8. Member can delete own key, then personal Update guard refuses team keys.
	_, err = apiKeySvc.Update(context.Background(), k1.ID, 1, UpdateAPIKeyRequest{Name: &newName})
	require.ErrorIs(t, err, ErrAPIKeyNotFound)

	require.NoError(t, apiKeySvc.DeleteTeamAPIKey(context.Background(), team.ID, k2.ID, 2))
	_, err = keyRepo.GetByID(context.Background(), k2.ID)
	require.ErrorIs(t, err, ErrAPIKeyNotFound)

	// 9. GetTeamWallet & GetTeamDayUsageSummary delegate cleanly.
	teamRepo.teams[team.ID].Balance = 75.25
	teamRepo.teams[team.ID].FrozenBalance = 4.50
	wallet, err := apiKeySvc.GetTeamWallet(context.Background(), team.ID)
	require.NoError(t, err)
	require.Equal(t, 75.25, wallet.Balance)
	require.Equal(t, 4.50, wallet.Frozen)

	teamRepo.usageDaily[team.ID] = []TeamMemberUsageItem{
		{UserID: 1, Requests: 3, InputTokens: 100, OutputTokens: 50, TotalCost: 1.50, ActualCost: 1.25},
		{UserID: 2, Requests: 2, InputTokens: 40, OutputTokens: 20, TotalCost: 0.80, ActualCost: 0.75},
	}
	summary, err := apiKeySvc.GetTeamDayUsageSummary(context.Background(), team.ID, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, int64(5), summary.Requests)
	require.InDelta(t, 2.0, summary.ActualCost, 1e-9)
}

type teamDayUsageSpyRepo struct {
	*memTeamRepo
	capturedStart time.Time
	capturedEnd   time.Time
}

func (r *teamDayUsageSpyRepo) GetTeamUsageSummary(ctx context.Context, teamID int64, startDate, endDate time.Time, onlyUserID *int64) (*TeamUsageSummary, error) {
	r.capturedStart = startDate
	r.capturedEnd = endDate
	return r.memTeamRepo.GetTeamUsageSummary(ctx, teamID, startDate, endDate, onlyUserID)
}

func TestTeamAPIKeyService_GetTeamDayUsageSummary_NormalizesToConfiguredTimezone(t *testing.T) {
	useGroupUsageTestTimezone(t, "Asia/Shanghai")

	baseRepo := newMemTeamRepo()
	baseRepo.usageDaily[77] = []TeamMemberUsageItem{
		{UserID: 1, Requests: 1, TotalCost: 0.5, ActualCost: 0.5},
	}
	spyRepo := &teamDayUsageSpyRepo{memTeamRepo: baseRepo}

	apiKeySvc := &APIKeyService{teamRepo: spyRepo}

	// 2026-11-29 18:00:00 UTC is 2026-11-30 02:00:00 in Asia/Shanghai (+08:00).
	utcInstant := time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC)
	summary, err := apiKeySvc.GetTeamDayUsageSummary(context.Background(), 77, utcInstant)
	require.NoError(t, err)
	require.Equal(t, int64(1), summary.Requests)

	expectedDay := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	require.Equal(t, expectedDay, spyRepo.capturedStart)
	require.Equal(t, expectedDay, spyRepo.capturedEnd)
}

type teamWalletEffectiveStubRepo struct {
	*memTeamRepo
	effective map[int64]float64
}

func (r *teamWalletEffectiveStubRepo) GetTeamEffectiveBalance(_ context.Context, teamID int64) (float64, error) {
	if bal, ok := r.effective[teamID]; ok {
		return bal, nil
	}
	return 0, ErrTeamNotFound
}

// Minor A: GetTeamWallet reports effective spendable balance (subtracting unsettled
// team settlements) when the repository supports GetTeamEffectiveBalance, while keeping
// Frozen scoped to teams.frozen_balance.
func TestTeamAPIKeyService_GetTeamWalletUsesEffectiveBalanceWhenSupported(t *testing.T) {
	baseRepo := newMemTeamRepo()
	baseRepo.teams[7] = &Team{ID: 7, Status: TeamStatusActive, Balance: 75.25, FrozenBalance: 4.50}
	effRepo := &teamWalletEffectiveStubRepo{
		memTeamRepo: baseRepo,
		effective:   map[int64]float64{7: 60.0},
	}

	apiKeySvc := &APIKeyService{teamRepo: effRepo}
	wallet, err := apiKeySvc.GetTeamWallet(context.Background(), 7)
	require.NoError(t, err)
	require.InDelta(t, 60.0, wallet.Balance, 1e-9)
	require.InDelta(t, 4.50, wallet.Frozen, 1e-9)
}

// Minor B: When an owner/admin updates another member's team key group routes,
// group entitlement is validated against the key owner (apiKey.UserID), not the caller.
func TestTeamAPIKeyService_UpdateGroupRoutesValidatesAgainstKeyOwnerNotCaller(t *testing.T) {
	teamRepo := newMemTeamRepo()
	keyRepo := newFakeTeamAPIKeyRepo()
	userRepo := &fakeTeamUserRepo{users: map[int64]*User{
		1: {ID: 1, Status: StatusActive, Role: RoleUser, Email: "owner@example.test", AllowedGroups: []int64{10, 20}},
		2: {ID: 2, Status: StatusActive, Role: RoleUser, Email: "member@example.test", AllowedGroups: []int64{10}},
	}}
	groupRepo := &fakeTeamGroupRepo{groups: map[int64]*Group{
		10: {ID: 10, Name: "public", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: false},
		20: {ID: 20, Name: "exclusive-vip", Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, IsExclusive: true},
	}}

	teamRepo.users[1] = &TeamUserRecord{ID: 1, Email: "owner@example.test", Username: "owner", Status: StatusActive}
	teamRepo.users[2] = &TeamUserRecord{ID: 2, Email: "member@example.test", Username: "member", Status: StatusActive}
	teamSvc := NewTeamService(teamRepo, nil, nil, NewSettingService(nil, &config.Config{}))
	allowMem := true
	team, err := teamSvc.CreateTeam(context.Background(), 1, CreateTeamRequest{
		Name:                   "Group Scope Team",
		AllowMemberKeyCreation: &allowMem,
	})
	require.NoError(t, err)
	teamRepo.members[team.ID][2] = &TeamMember{
		ID: 202, TeamID: team.ID, UserID: 2, Role: TeamRoleMember, Status: TeamMemberStatusActive, JoinedAt: time.Now(),
	}

	apiKeySvc := NewAPIKeyService(keyRepo, userRepo, groupRepo, nil, nil, newFakeTeamAuthCache(), &config.Config{})
	apiKeySvc.SetTeamDependencies(teamRepo, nil)

	gPublic := int64(10)
	gVIP := int64(20)
	memberKey, err := apiKeySvc.CreateTeamAPIKey(context.Background(), team.ID, 2, CreateAPIKeyRequest{
		Name:    "member-key",
		GroupID: &gPublic,
	})
	require.NoError(t, err)

	// Owner (who CAN access exclusive group 20) tries to assign group 20 to member 2's key (member 2 CANNOT access 20).
	_, err = apiKeySvc.UpdateTeamAPIKey(context.Background(), team.ID, memberKey.ID, 1, UpdateAPIKeyRequest{
		GroupID: &gVIP,
	})
	require.ErrorIs(t, err, ErrGroupNotAllowed, "owner must not assign an exclusive group the key owner lacks access to")
}
