//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type subsiteOnlyGroupRepoStub struct {
	GroupRepository
	byID    map[int64]*Group
	errByID map[int64]error
	active  []Group
}

func (r *subsiteOnlyGroupRepoStub) GetByID(_ context.Context, id int64) (*Group, error) {
	if err, ok := r.errByID[id]; ok && err != nil {
		return nil, err
	}
	if g, ok := r.byID[id]; ok && g != nil {
		cp := *g
		return &cp, nil
	}
	return nil, ErrGroupNotFound
}

func (r *subsiteOnlyGroupRepoStub) GetByIDLite(ctx context.Context, id int64) (*Group, error) {
	return r.GetByID(ctx, id)
}

func (r *subsiteOnlyGroupRepoStub) ListActive(_ context.Context) ([]Group, error) {
	out := make([]Group, len(r.active))
	copy(out, r.active)
	return out, nil
}

type subsiteOnlyAPIKeyRepoStub struct {
	APIKeyRepository
	byID  map[int64]*APIKey
	byKey map[string]*APIKey
	list  []APIKey
}

func (r *subsiteOnlyAPIKeyRepoStub) GetByID(_ context.Context, id int64) (*APIKey, error) {
	if k, ok := r.byID[id]; ok && k != nil {
		cp := *k
		return &cp, nil
	}
	return nil, ErrAPIKeyNotFound
}

func (r *subsiteOnlyAPIKeyRepoStub) GetByKeyForAuth(_ context.Context, key string) (*APIKey, error) {
	if k, ok := r.byKey[key]; ok && k != nil {
		cp := *k
		if k.Group != nil {
			g := *k.Group
			cp.Group = &g
		}
		if k.User != nil {
			u := *k.User
			cp.User = &u
		}
		if k.Team != nil {
			tm := *k.Team
			cp.Team = &tm
		}
		if len(k.RouteGroupIDs) > 0 {
			cp.RouteGroupIDs = append([]int64(nil), k.RouteGroupIDs...)
		}
		return &cp, nil
	}
	return nil, ErrAPIKeyNotFound
}

func (r *subsiteOnlyAPIKeyRepoStub) Create(_ context.Context, key *APIKey) error {
	if r.byID == nil {
		r.byID = make(map[int64]*APIKey)
	}
	if key.ID == 0 {
		key.ID = int64(len(r.byID) + 1)
	}
	cp := *key
	r.byID[cp.ID] = &cp
	return nil
}

func (r *subsiteOnlyAPIKeyRepoStub) Update(_ context.Context, key *APIKey, _ APIKeyUpdateFields) error {
	if r.byID == nil {
		r.byID = make(map[int64]*APIKey)
	}
	cp := *key
	r.byID[cp.ID] = &cp
	return nil
}

func (r *subsiteOnlyAPIKeyRepoStub) ExistsByKey(_ context.Context, _ string) (bool, error) {
	return false, nil
}

func (r *subsiteOnlyAPIKeyRepoStub) CountByUserID(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}

func (r *subsiteOnlyAPIKeyRepoStub) ListByUserID(_ context.Context, _ int64, _ pagination.PaginationParams, _ APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error) {
	out := make([]APIKey, len(r.list))
	copy(out, r.list)
	return out, &pagination.PaginationResult{Total: int64(len(out))}, nil
}

type subsiteOnlySubsiteRepoStub struct {
	SubsiteRepository
	subsites      map[int64]*Subsite
	groupConfigs  map[int64][]SubsiteGroupConfig
	distGroups    []SubsiteDistributableGroup
	userSubsiteID map[int64]*int64
}

func (r *subsiteOnlySubsiteRepoStub) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if id, ok := r.userSubsiteID[userID]; ok && id != nil {
		cp := *id
		return &cp, nil
	}
	return nil, nil
}

func (r *subsiteOnlySubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if s, ok := r.subsites[id]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *subsiteOnlySubsiteRepoStub) GetPrimaryActiveDomain(_ context.Context, _ int64) (string, error) {
	return "", nil
}

func (r *subsiteOnlySubsiteRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, id int64) ([]SubsiteGroupConfig, error) {
	return append([]SubsiteGroupConfig(nil), r.groupConfigs[id]...), nil
}

func (r *subsiteOnlySubsiteRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *subsiteOnlySubsiteRepoStub) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

type subsiteOnlySubRepoStub struct {
	UserSubscriptionRepository
}

func (r *subsiteOnlySubRepoStub) GetActiveByUserIDAndGroupID(_ context.Context, _, _ int64) (*UserSubscription, error) {
	return nil, ErrSubscriptionNotFound
}

type subsiteOnlyTeamRepoStub struct {
	TeamRepository
	teams   map[int64]*Team
	members map[[2]int64]*TeamMember
}

func (r *subsiteOnlyTeamRepoStub) GetTeamByID(_ context.Context, id int64) (*Team, error) {
	if tm, ok := r.teams[id]; ok && tm != nil {
		cp := *tm
		return &cp, nil
	}
	return nil, ErrTeamNotFound
}

func (r *subsiteOnlyTeamRepoStub) GetMember(_ context.Context, teamID, userID int64) (*TeamMember, error) {
	if m, ok := r.members[[2]int64{teamID, userID}]; ok && m != nil {
		cp := *m
		return &cp, nil
	}
	return nil, ErrTeamNotMember
}

func newTestSubsiteServiceForSubsiteOnly(activeSubID, closedSubID, groupID int64) *SubsiteService {
	repo := &subsiteOnlySubsiteRepoStub{
		subsites: map[int64]*Subsite{
			activeSubID: {ID: activeSubID, OwnerUserID: 9001, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
			closedSubID: {ID: closedSubID, OwnerUserID: 9002, Status: SubsiteStatusClosed, MaxMarkupRatio: 3.0},
		},
		userSubsiteID: map[int64]*int64{
			2: &activeSubID,
			3: &closedSubID,
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: groupID, Name: "DS-116", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 200, Name: "Public-200", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			activeSubID: {
				{SubsiteID: activeSubID, GroupID: groupID, Enabled: true, RateMultiplier: 1.2, DisplayName: "Partner DeepSeek"},
				{SubsiteID: activeSubID, GroupID: 200, Enabled: true, RateMultiplier: 1.1},
			},
			closedSubID: {
				{SubsiteID: closedSubID, GroupID: groupID, Enabled: true, RateMultiplier: 1.2},
			},
		},
	}
	return NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
}

func TestGroupSubsiteOnlyPredicatesAndEffectiveStatus(t *testing.T) {
	subID := int64(11)
	zero := int64(0)

	gSubOnly := &Group{ID: 116, Status: StatusActive, SubsiteOnly: true}
	gNormal := &Group{ID: 200, Status: StatusActive, SubsiteOnly: false}
	gInactive := &Group{ID: 201, Status: StatusGroupInactive, SubsiteOnly: true}

	require.True(t, gSubOnly.IsSubsiteOnly())
	require.False(t, gNormal.IsSubsiteOnly())
	require.False(t, (*Group)(nil).IsSubsiteOnly())

	require.False(t, gSubOnly.IsActiveForMainSite())
	require.True(t, gNormal.IsActiveForMainSite())
	require.False(t, gInactive.IsActiveForMainSite())

	require.False(t, gSubOnly.IsActiveForSubsiteID(nil))
	require.False(t, gSubOnly.IsActiveForSubsiteID(&zero))
	require.True(t, gSubOnly.IsActiveForSubsiteID(&subID))
	require.False(t, gInactive.IsActiveForSubsiteID(&subID))

	require.False(t, gSubOnly.IsActiveForUser(nil))
	require.False(t, gSubOnly.IsActiveForUser(&User{ID: 1}))
	require.True(t, gSubOnly.IsActiveForUser(&User{ID: 2, SubsiteID: &subID}))

	require.Equal(t, StatusGroupInactive, gSubOnly.EffectiveStatusForSubsiteID(nil))
	require.Equal(t, StatusGroupInactive, gSubOnly.EffectiveStatusForSubsiteID(&zero))
	require.Equal(t, StatusActive, gSubOnly.EffectiveStatusForSubsiteID(&subID))
	require.Equal(t, StatusActive, gNormal.EffectiveStatusForSubsiteID(nil))
	require.Equal(t, StatusGroupInactive, (*Group)(nil).EffectiveStatusForSubsiteID(&subID))

	// EffectiveSubsiteID prefers Team.SubsiteID for team keys, else User.SubsiteID.
	teamID := int64(50)
	teamKeyMain := &APIKey{TeamID: &teamID, Team: &APIKeyTeamContext{ID: teamID, SubsiteID: nil}, User: &User{ID: 1, SubsiteID: &subID}}
	require.Nil(t, teamKeyMain.EffectiveSubsiteID())

	teamKeySub := &APIKey{TeamID: &teamID, Team: &APIKeyTeamContext{ID: teamID, SubsiteID: &subID}, User: &User{ID: 1}}
	require.NotNil(t, teamKeySub.EffectiveSubsiteID())
	require.Equal(t, subID, *teamKeySub.EffectiveSubsiteID())

	personalKeySub := &APIKey{User: &User{ID: 2, SubsiteID: &subID}}
	require.NotNil(t, personalKeySub.EffectiveSubsiteID())
	require.Equal(t, subID, *personalKeySub.EffectiveSubsiteID())
	require.Nil(t, (&APIKey{User: &User{ID: 3}}).EffectiveSubsiteID())
}

func TestGroupSubsiteOnlyAdminCreateUpdateDuplicateAndKeyBind(t *testing.T) {
	ctx := context.Background()
	subID := int64(11)
	trueVal := true
	falseVal := false

	t.Run("create standard group with subsite_only succeeds and rejects subscription", func(t *testing.T) {
		repo := &groupRepoStubForAdmin{}
		svc := &adminServiceImpl{groupRepo: repo}
		created, err := svc.CreateGroup(ctx, &CreateGroupInput{
			Name:             "DS-116",
			Platform:         PlatformDeepseek,
			RateMultiplier:   1.0,
			SubscriptionType: SubscriptionTypeStandard,
			SubsiteOnly:      true,
		})
		require.NoError(t, err)
		require.True(t, created.SubsiteOnly)
		require.True(t, repo.created.SubsiteOnly)

		_, err = svc.CreateGroup(ctx, &CreateGroupInput{
			Name:             "Sub-Only-Invalid",
			Platform:         PlatformAnthropic,
			RateMultiplier:   1.0,
			SubscriptionType: SubscriptionTypeSubscription,
			SubsiteOnly:      true,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "subscription")
	})

	t.Run("update rejects subscription and self-operated, and invalidates auth/plaza/subsite caches on toggle", func(t *testing.T) {
		selfOpRepo := &groupRepoStubForAdmin{getByID: &Group{
			ID: 300, Name: "self-op", Platform: PlatformDeepseek, Status: StatusActive,
			SubscriptionType: SubscriptionTypeStandard, SubsiteID: &subID,
		}}
		svcSelf := &adminServiceImpl{groupRepo: selfOpRepo}
		_, err := svcSelf.UpdateGroup(ctx, 300, &UpdateGroupInput{SubsiteOnly: &trueVal})
		require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

		subTypeRepo := &groupRepoStubForAdmin{getByID: &Group{
			ID: 301, Name: "sub-type", Platform: PlatformAnthropic, Status: StatusActive,
			SubscriptionType: SubscriptionTypeStandard, SubsiteOnly: true,
		}}
		svcSubType := &adminServiceImpl{groupRepo: subTypeRepo}
		_, err = svcSubType.UpdateGroup(ctx, 301, &UpdateGroupInput{SubscriptionType: SubscriptionTypeSubscription})
		require.Error(t, err)

		// Turning SubsiteOnly on invalidates auth cache, model plaza cache, and subsite caches.
		repo := &groupRepoStubForAdmin{getByID: &Group{
			ID: 116, Name: "DS-116", Platform: PlatformDeepseek, Status: StatusActive,
			SubscriptionType: SubscriptionTypeStandard, SubsiteDistributable: true, SubsiteOnly: false,
		}}
		authInv := &authCacheInvalidatorStub{}
		plazaInvCalls := 0
		subSvc := newTestSubsiteServiceForSubsiteOnly(subID, 12, 116)
		svc := &adminServiceImpl{
			groupRepo:             repo,
			authCacheInvalidator:  authInv,
			modelPlazaInvalidator: func() { plazaInvCalls++ },
			subsiteService:        subSvc,
		}
		updated, err := svc.UpdateGroup(ctx, 116, &UpdateGroupInput{SubsiteOnly: &trueVal})
		require.NoError(t, err)
		require.True(t, updated.SubsiteOnly)
		require.Equal(t, []int64{116}, authInv.groupIDs)
		require.GreaterOrEqual(t, plazaInvCalls, 1)

		// Omitted SubsiteOnly preserves true; explicit false clears it.
		repo.getByID = updated
		preserved, err := svc.UpdateGroup(ctx, 116, &UpdateGroupInput{Name: "DS-116-Renamed"})
		require.NoError(t, err)
		require.True(t, preserved.SubsiteOnly)

		repo.getByID = preserved
		cleared, err := svc.UpdateGroup(ctx, 116, &UpdateGroupInput{SubsiteOnly: &falseVal})
		require.NoError(t, err)
		require.False(t, cleared.SubsiteOnly)
	})

	t.Run("duplicate copies subsite_only for standard platform group only", func(t *testing.T) {
		dup := cloneGroupForDuplicate(&Group{
			ID: 116, Name: "DS-116", Platform: PlatformDeepseek, SubscriptionType: SubscriptionTypeStandard, SubsiteOnly: true,
		}, "op-1")
		require.True(t, dup.SubsiteOnly)

		dupSub := cloneGroupForDuplicate(&Group{
			ID: 117, Name: "Sub-117", Platform: PlatformAnthropic, SubscriptionType: SubscriptionTypeSubscription, SubsiteOnly: true,
		}, "op-2")
		require.False(t, dupSub.SubsiteOnly)

		dupSelfOp := cloneGroupForDuplicate(&Group{
			ID: 118, Name: "Self-118", Platform: PlatformDeepseek, SubscriptionType: SubscriptionTypeStandard, SubsiteID: &subID, SubsiteOnly: true,
		}, "op-3")
		require.False(t, dupSelfOp.SubsiteOnly)
	})

	t.Run("AdminUpdateAPIKeyGroupID rejects binding subsite_only group to main-site personal/team keys", func(t *testing.T) {
		gid := int64(116)
		teamMainID := int64(80)
		teamSubID := int64(81)
		subSvc := newTestSubsiteServiceForSubsiteOnly(subID, 12, gid)
		groupRepo := &subsiteOnlyGroupRepoStub{byID: map[int64]*Group{
			gid: {ID: gid, Name: "DS-116", Platform: PlatformDeepseek, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, SubsiteDistributable: true, SubsiteOnly: true},
		}}
		userRepo := &fakeTeamUserRepo{users: map[int64]*User{
			1: {ID: 1, Status: StatusActive, Role: RoleUser},
			2: {ID: 2, Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
		}}
		teamRepo := &subsiteOnlyTeamRepoStub{teams: map[int64]*Team{
			teamMainID: {ID: teamMainID, Status: TeamStatusActive},
			teamSubID:  {ID: teamSubID, Status: TeamStatusActive, SubsiteID: &subID},
		}}
		keyRepo := &subsiteOnlyAPIKeyRepoStub{byID: map[int64]*APIKey{
			10: {ID: 10, UserID: 1, Status: StatusActive},
			11: {ID: 11, UserID: 2, Status: StatusActive},
			12: {ID: 12, UserID: 1, TeamID: &teamMainID, Status: StatusActive},
			13: {ID: 13, UserID: 2, TeamID: &teamSubID, Status: StatusActive},
		}}
		svc := &adminServiceImpl{
			apiKeyRepo:     keyRepo,
			groupRepo:      groupRepo,
			userRepo:       userRepo,
			teamRepo:       teamRepo,
			subsiteService: subSvc,
		}

		// Main-site personal key rejected with neutral GROUP_NOT_ACTIVE.
		_, err := svc.AdminUpdateAPIKeyGroupID(ctx, 10, &gid)
		require.Error(t, err)
		require.NotContains(t, strings.ToLower(err.Error()), "subsite")

		// Main-site team key rejected.
		_, err = svc.AdminUpdateAPIKeyGroupID(ctx, 12, &gid)
		require.Error(t, err)
		require.NotContains(t, strings.ToLower(err.Error()), "subsite")

		// Subsite personal key and subsite team key succeed.
		res, err := svc.AdminUpdateAPIKeyGroupID(ctx, 11, &gid)
		require.NoError(t, err)
		require.NotNil(t, res.APIKey.GroupID)
		require.Equal(t, gid, *res.APIKey.GroupID)

		resTeam, err := svc.AdminUpdateAPIKeyGroupID(ctx, 13, &gid)
		require.NoError(t, err)
		require.NotNil(t, resTeam.APIKey.GroupID)
		require.Equal(t, gid, *resTeam.APIKey.GroupID)
	})
}

func TestGroupSubsiteOnlyVisibilityBindingAndKeyProjection(t *testing.T) {
	ctx := context.Background()
	activeSubID := int64(11)
	closedSubID := int64(12)
	gidSubOnly := int64(116)
	gidPublic := int64(200)

	gSubOnly := Group{
		ID: gidSubOnly, Name: "DS-116", Platform: PlatformDeepseek, Status: StatusActive,
		SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true,
	}
	gSubOnlyNoDist := Group{
		ID: 117, Name: "DS-117-NoDist", Platform: PlatformDeepseek, Status: StatusActive,
		SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: false, SubsiteOnly: true, Hydrated: true,
	}
	gPublic := Group{
		ID: gidPublic, Name: "Public-200", Platform: PlatformDeepseek, Status: StatusActive,
		SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: false, Hydrated: true,
	}

	subSvc := newTestSubsiteServiceForSubsiteOnly(activeSubID, closedSubID, gidSubOnly)
	groupRepo := &subsiteOnlyGroupRepoStub{
		byID:   map[int64]*Group{gidSubOnly: &gSubOnly, 117: &gSubOnlyNoDist, gidPublic: &gPublic},
		active: []Group{gSubOnly, gSubOnlyNoDist, gPublic},
	}
	userRepo := &fakeTeamUserRepo{users: map[int64]*User{
		// Main-site user even with explicit AllowedGroups whitelist containing 116!
		1: {ID: 1, Status: StatusActive, Role: RoleUser, AllowedGroups: []int64{gidSubOnly, gidPublic}},
		2: {ID: 2, Status: StatusActive, Role: RoleUser, SubsiteID: &activeSubID},
		3: {ID: 3, Status: StatusActive, Role: RoleUser, SubsiteID: &closedSubID},
	}}
	keyRepo := &subsiteOnlyAPIKeyRepoStub{
		byID: map[int64]*APIKey{
			50: {ID: 50, UserID: 1, GroupID: &gidPublic, Group: &gPublic, Status: StatusActive},
			51: {ID: 51, UserID: 2, GroupID: &gidPublic, Group: &gPublic, Status: StatusActive},
		},
		list: []APIKey{
			{ID: 60, UserID: 1, GroupID: &gidSubOnly, Group: &gSubOnly, Status: StatusActive},
			{ID: 61, UserID: 2, GroupID: &gidSubOnly, Group: &gSubOnly, Status: StatusActive},
		},
	}
	subRepo := &visibilitySubRepo{}
	svc := NewAPIKeyService(keyRepo, userRepo, groupRepo, subRepo, nil, nil, &config.Config{RunMode: config.RunModeStandard})
	svc.SetSubsiteService(subSvc)

	// 1. GetAvailableGroups: main-site user (even whitelisted!) cannot see 116 or 117.
	mainGroups, err := svc.GetAvailableGroups(ctx, 1)
	require.NoError(t, err)
	require.Len(t, mainGroups, 1)
	require.Equal(t, gidPublic, mainGroups[0].ID)

	// Active subsite user sees 116 (distributable + enabled) and 200, but NOT 117 (subsite_distributable=false).
	subGroups, err := svc.GetAvailableGroups(ctx, 2)
	require.NoError(t, err)
	subIDs := make([]int64, 0, len(subGroups))
	for _, g := range subGroups {
		subIDs = append(subIDs, g.ID)
	}
	require.ElementsMatch(t, []int64{gidSubOnly, gidPublic}, subIDs)

	// Closed subsite user fails closed on 116 (cannot see subsite_only group).
	closedGroups, err := svc.GetAvailableGroups(ctx, 3)
	require.NoError(t, err)
	for _, g := range closedGroups {
		require.NotEqual(t, gidSubOnly, g.ID, "closed subsite must not expose subsite_only group")
	}

	// 2. APIKey Create / Update: main-site user rejected with neutral ErrGroupNotAllowed (NO "subsite" word).
	_, err = svc.Create(ctx, 1, CreateAPIKeyRequest{Name: "main-single", GroupID: &gidSubOnly})
	require.ErrorIs(t, err, ErrGroupNotAllowed)
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")

	_, err = svc.Create(ctx, 1, CreateAPIKeyRequest{Name: "main-multi", GroupIDs: []int64{gidPublic, gidSubOnly}})
	require.ErrorIs(t, err, ErrGroupNotAllowed)
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")

	_, err = svc.Update(ctx, 50, 1, UpdateAPIKeyRequest{GroupID: &gidSubOnly})
	require.ErrorIs(t, err, ErrGroupNotAllowed)
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")

	// Subsite user CAN bind 116 on Create & Update.
	createdSubKey, err := svc.Create(ctx, 2, CreateAPIKeyRequest{Name: "sub-single", GroupID: &gidSubOnly})
	require.NoError(t, err)
	require.NotNil(t, createdSubKey.GroupID)
	require.Equal(t, gidSubOnly, *createdSubKey.GroupID)

	updatedSubKey, err := svc.Update(ctx, 51, 2, UpdateAPIKeyRequest{GroupID: &gidSubOnly})
	require.NoError(t, err)
	require.NotNil(t, updatedSubKey.GroupID)
	require.Equal(t, gidSubOnly, *updatedSubKey.GroupID)

	// 3. Existing key list projection: main-site key bound to 116 projects group.status="inactive";
	// subsite key keeps group.status="active" and applies subsite display name overlay.
	mainKey := APIKey{ID: 60, UserID: 1, GroupID: &gidSubOnly, Group: &Group{
		ID: gidSubOnly, Name: "DS-116", Status: StatusActive, SubsiteDistributable: true, SubsiteOnly: true,
	}}
	svc.OverlaySubsiteGroupForAPIKey(ctx, &mainKey)
	require.Equal(t, StatusGroupInactive, mainKey.Group.Status)

	subKey := APIKey{ID: 61, UserID: 2, GroupID: &gidSubOnly, Group: &Group{
		ID: gidSubOnly, Name: "DS-116", Status: StatusActive, SubsiteDistributable: true, SubsiteOnly: true,
	}}
	svc.OverlaySubsiteGroupForAPIKey(ctx, &subKey)
	require.Equal(t, StatusActive, subKey.Group.Status)
	require.Equal(t, "Partner DeepSeek", subKey.Group.Name)

	// 4. Team API Key Create / Update: main-site team rejected; active subsite team allowed.
	teamMainID := int64(90)
	teamSubID := int64(91)
	teamKeyRepo := newFakeTeamAPIKeyRepo()
	teamKeyRepo.seed(&APIKey{ID: 70, UserID: 1, TeamID: &teamMainID, GroupID: &gidPublic, Status: StatusActive})
	teamRepo := &subsiteOnlyTeamRepoStub{
		teams: map[int64]*Team{
			teamMainID: {ID: teamMainID, Name: "MainTeam", Status: TeamStatusActive},
			teamSubID:  {ID: teamSubID, Name: "SubTeam", Status: TeamStatusActive, SubsiteID: &activeSubID},
		},
		members: map[[2]int64]*TeamMember{
			{teamMainID, 1}: {ID: 1, TeamID: teamMainID, UserID: 1, Role: TeamRoleOwner, Status: TeamMemberStatusActive},
			{teamSubID, 2}:  {ID: 2, TeamID: teamSubID, UserID: 2, Role: TeamRoleOwner, Status: TeamMemberStatusActive},
		},
	}
	teamSvc := NewAPIKeyService(teamKeyRepo, userRepo, groupRepo, subRepo, nil, nil, &config.Config{RunMode: config.RunModeStandard})
	teamSvc.teamRepo = teamRepo
	teamSvc.SetSubsiteService(subSvc)

	_, err = teamSvc.CreateTeamAPIKey(ctx, teamMainID, 1, CreateAPIKeyRequest{Name: "main-team-key", GroupID: &gidSubOnly})
	require.ErrorIs(t, err, ErrGroupNotAllowed)
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")

	updateRoutes := []int64{gidPublic, gidSubOnly}
	_, err = teamSvc.UpdateTeamAPIKey(ctx, teamMainID, 70, 1, UpdateAPIKeyRequest{GroupIDs: &updateRoutes})
	require.ErrorIs(t, err, ErrGroupNotAllowed)
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")

	createdTeamKey, err := teamSvc.CreateTeamAPIKey(ctx, teamSubID, 2, CreateAPIKeyRequest{Name: "sub-team-key", GroupID: &gidSubOnly})
	require.NoError(t, err)
	require.NotNil(t, createdTeamKey.GroupID)
	require.Equal(t, gidSubOnly, *createdTeamKey.GroupID)
}

func TestGroupSubsiteOnlyModelPlazaFiltering(t *testing.T) {
	ctx := context.Background()
	activeSubID := int64(11)
	closedSubID := int64(12)
	subSvc := newTestSubsiteServiceForSubsiteOnly(activeSubID, closedSubID, 116)
	userRepo := &fakeTeamUserRepo{users: map[int64]*User{
		1: {ID: 1, Status: StatusActive, Role: RoleUser, AllowedGroups: []int64{116, 200}},
		2: {ID: 2, Status: StatusActive, Role: RoleUser, SubsiteID: &activeSubID},
		3: {ID: 3, Status: StatusActive, Role: RoleUser, SubsiteID: &closedSubID},
	}}
	apiKeySvc := NewAPIKeyService(nil, userRepo, nil, &visibilitySubRepo{}, nil, nil, &config.Config{RunMode: config.RunModeStandard})
	apiKeySvc.SetSubsiteService(subSvc)

	plazaGroups := []PlazaGroup{
		{ID: 116, Name: "DS-116", Platform: PlatformDeepseek, RateMultiplier: 1.0, SubsiteOnly: true},
		{ID: 200, Name: "Public-200", Platform: PlatformDeepseek, RateMultiplier: 1.0, SubsiteOnly: false},
	}

	// Main-site anonymous (tenant == nil, userID == 0): 116 hidden.
	mainAnon, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 0, nil, plazaGroups, nil, nil)
	require.Len(t, mainAnon, 1)
	require.Equal(t, int64(200), mainAnon[0].ID)

	// Main-site logged-in user (even with allowedGroups containing 116): 116 hidden.
	mainUser, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 1, nil, plazaGroups, map[int64]struct{}{116: {}, 200: {}}, nil)
	require.Len(t, mainUser, 1)
	require.Equal(t, int64(200), mainUser[0].ID)

	// Active subsite anonymous visitor: 116 visible with subsite display name & rate overlay.
	activeTenant := &SubsiteTenant{ID: activeSubID, Status: SubsiteStatusActive}
	subAnon, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 0, activeTenant, plazaGroups, nil, nil)
	require.Len(t, subAnon, 2)
	subAnonByID := map[int64]PlazaGroup{}
	for _, g := range subAnon {
		subAnonByID[g.ID] = g
	}
	require.Contains(t, subAnonByID, int64(116))
	require.Contains(t, subAnonByID, int64(200))
	require.Equal(t, "Partner DeepSeek", subAnonByID[116].Name)
	require.InDelta(t, 1.2, subAnonByID[116].RateMultiplier, 1e-9)

	// Active subsite user: 116 visible.
	subUser, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 2, activeTenant, plazaGroups, nil, nil)
	require.Len(t, subUser, 2)
	subUserByID := map[int64]PlazaGroup{}
	for _, g := range subUser {
		subUserByID[g.ID] = g
	}
	require.Contains(t, subUserByID, int64(116))
	require.Contains(t, subUserByID, int64(200))

	// Closed subsite tenant: fails closed, 116 hidden.
	closedTenant := &SubsiteTenant{ID: closedSubID, Status: SubsiteStatusClosed}
	closedOut, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 0, closedTenant, plazaGroups, nil, nil)
	for _, g := range closedOut {
		require.NotEqual(t, int64(116), g.ID)
	}
}

func TestGroupSubsiteOnlyAuthCacheAndMultiGroupRouting(t *testing.T) {
	ctx := context.Background()
	subID := int64(11)
	gid116 := int64(116)
	gid117 := int64(117)
	gid200 := int64(200)

	g116 := &Group{ID: gid116, Name: "DS-116", Platform: PlatformDeepseek, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true}
	g117 := &Group{ID: gid117, Name: "DS-117", Platform: PlatformDeepseek, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true}
	g200 := &Group{ID: gid200, Name: "DS-200", Platform: PlatformDeepseek, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteOnly: false, Hydrated: true}

	t.Run("auth cache schema v31 rejects v30 and preserves SubsiteOnly", func(t *testing.T) {
		require.Equal(t, 31, APIKeyAuthCacheSchemaVersion)
		svc := &APIKeyService{}

		// Stale v30 snapshot MUST be rejected so SubsiteOnly is never silently defaulted to false.
		got, ok, err := svc.applyAuthCacheEntry("test-v30-key", &APIKeyAuthCacheEntry{
			Snapshot: &APIKeyAuthSnapshot{Version: 30, APIKeyID: 1, UserID: 1, Status: StatusActive},
		})
		require.NoError(t, err)
		require.False(t, ok)
		require.Nil(t, got)

		src := &APIKey{
			ID: 10, UserID: 1, Key: "test-v31-key", Status: StatusActive,
			GroupID: &gid116, Group: g116,
			User: &User{ID: 1, Status: StatusActive, Role: RoleUser},
		}
		snap := svc.snapshotFromAPIKey(ctx, src)
		require.NotNil(t, snap)
		require.Equal(t, 31, snap.Version)
		require.NotNil(t, snap.Group)
		require.True(t, snap.Group.SubsiteOnly)

		restored := svc.snapshotToAPIKey("test-v31-key", snap)
		require.NotNil(t, restored)
		require.NotNil(t, restored.Group)
		require.True(t, restored.Group.SubsiteOnly)
	})

	t.Run("lookupAPIKeyForAuth prunes subsite_only routes for main-site keys and keeps for subsite keys", func(t *testing.T) {
		groupRepo := &subsiteOnlyGroupRepoStub{byID: map[int64]*Group{
			gid116: g116, gid117: g117, gid200: g200,
		}}
		keyRepo := &subsiteOnlyAPIKeyRepoStub{byKey: map[string]*APIKey{
			"main-promote": {
				ID: 1, UserID: 1, Status: StatusActive, GroupID: &gid116, Group: g116,
				RouteGroupIDs: []int64{gid116, gid200},
				User:          &User{ID: 1, Status: StatusActive, Role: RoleUser},
			},
			"main-strip-secondary": {
				ID: 2, UserID: 1, Status: StatusActive, GroupID: &gid200, Group: g200,
				RouteGroupIDs: []int64{gid200, gid116},
				User:          &User{ID: 1, Status: StatusActive, Role: RoleUser},
			},
			"main-all-subsite-only": {
				ID: 3, UserID: 1, Status: StatusActive, GroupID: &gid116, Group: g116,
				RouteGroupIDs: []int64{gid116, gid117},
				User:          &User{ID: 1, Status: StatusActive, Role: RoleUser},
			},
			"subsite-keeps-all": {
				ID: 4, UserID: 2, Status: StatusActive, GroupID: &gid116, Group: g116,
				RouteGroupIDs: []int64{gid116, gid200},
				User:          &User{ID: 2, Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
			},
		}}
		svc := NewAPIKeyService(keyRepo, nil, groupRepo, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard})

		// Primary 116 (subsite_only) + fallback 200 -> promotes 200 and strips 116.
		k1, err := svc.lookupAPIKeyForAuth(ctx, "main-promote")
		require.NoError(t, err)
		require.NotNil(t, k1.GroupID)
		require.Equal(t, gid200, *k1.GroupID)
		require.Equal(t, gid200, k1.Group.ID)
		require.Equal(t, []int64{gid200}, k1.CandidateGroupIDs())

		// Primary 200 + secondary 116 -> drops 116.
		k2, err := svc.lookupAPIKeyForAuth(ctx, "main-strip-secondary")
		require.NoError(t, err)
		require.Equal(t, gid200, *k2.GroupID)
		require.Equal(t, []int64{gid200}, k2.CandidateGroupIDs())

		// All routes subsite_only -> keeps 116 primary with RouteGroupIDs=nil so middleware rejects GROUP_DISABLED.
		k3, err := svc.lookupAPIKeyForAuth(ctx, "main-all-subsite-only")
		require.NoError(t, err)
		require.Equal(t, gid116, *k3.GroupID)
		require.True(t, k3.Group.SubsiteOnly)
		require.Empty(t, k3.RouteGroupIDs)

		// Subsite user retains [116, 200].
		k4, err := svc.lookupAPIKeyForAuth(ctx, "subsite-keeps-all")
		require.NoError(t, err)
		require.Equal(t, gid116, *k4.GroupID)
		require.Equal(t, []int64{gid116, gid200}, k4.CandidateGroupIDs())

		// Transient GetByIDLite failure on a route candidate fails closed (returns error so loadAuthCacheEntry does not cache a pruned list).
		errGroupRepo := &subsiteOnlyGroupRepoStub{
			byID:    map[int64]*Group{gid116: g116},
			errByID: map[int64]error{gid200: errors.New("db timeout")},
		}
		errSvc := NewAPIKeyService(keyRepo, nil, errGroupRepo, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard})
		_, err = errSvc.lookupAPIKeyForAuth(ctx, "main-promote")
		require.Error(t, err)

		// Promotion skips a subscription group when the user has no active subscription and promotes the healthy standard group B instead.
		gidSub := int64(250)
		gSub := &Group{ID: gidSub, Name: "Sub-250", Platform: PlatformDeepseek, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 1.0, Hydrated: true}
		subRouteGroupRepo := &subsiteOnlyGroupRepoStub{byID: map[int64]*Group{gid116: g116, gidSub: gSub, gid200: g200}}
		subRouteKeyRepo := &subsiteOnlyAPIKeyRepoStub{byKey: map[string]*APIKey{
			"main-skip-expired-sub": {
				ID: 9, UserID: 1, Status: StatusActive, GroupID: &gid116, Group: g116,
				RouteGroupIDs: []int64{gid116, gidSub, gid200},
				User:          &User{ID: 1, Status: StatusActive, Role: RoleUser},
			},
		}}
		subRouteSvc := NewAPIKeyService(subRouteKeyRepo, nil, subRouteGroupRepo, &subsiteOnlySubRepoStub{}, nil, nil, &config.Config{RunMode: config.RunModeStandard})
		promotedKey, err := subRouteSvc.lookupAPIKeyForAuth(ctx, "main-skip-expired-sub")
		require.NoError(t, err)
		require.NotNil(t, promotedKey.GroupID)
		require.Equal(t, gid200, *promotedKey.GroupID)
	})

	t.Run("route helpers, smart-route planner, live route, and ClaudeCode fallback block subsite_only for main-site", func(t *testing.T) {
		mainKey := &APIKey{
			ID: 7, UserID: 1, Status: StatusActive, GroupID: &gid200, Group: g200,
			RouteGroupIDs: []int64{gid116, gid200},
			User:          &User{ID: 1, Status: StatusActive, Role: RoleUser, AllowedGroups: []int64{gid116, gid200}},
		}
		subKey := &APIKey{
			ID: 8, UserID: 2, Status: StatusActive, GroupID: &gid116, Group: g116,
			RouteGroupIDs: []int64{gid116, gid200},
			User:          &User{ID: 2, Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
		}

		mainCandidate116 := *mainKey
		mainCandidate116.GroupID = &gid116
		mainCandidate116.Group = g116
		mainCandidate200 := *mainKey
		mainCandidate200.GroupID = &gid200
		mainCandidate200.Group = g200

		require.False(t, apiKeyRouteGroupAllowed(&mainCandidate116))
		require.True(t, apiKeyRouteGroupAllowed(&mainCandidate200))
		require.True(t, apiKeyRouteGroupAllowed(subKey))

		gLive116 := *g116
		gLive116.Platform = PlatformOpenAI
		gLive116.AllowLive = true
		gLive200 := *g200
		gLive200.Platform = PlatformOpenAI
		gLive200.AllowLive = true
		mainLive116 := mainCandidate116
		mainLive116.Group = &gLive116
		mainLive200 := mainCandidate200
		mainLive200.Group = &gLive200
		subLive116 := *subKey
		subLive116.Group = &gLive116
		require.False(t, liveRouteGroupAllowed(&mainLive116))
		require.True(t, liveRouteGroupAllowed(&mainLive200))
		require.True(t, liveRouteGroupAllowed(&subLive116))

		// Sticky Redis route binding pointing to 116 must NOT pin a main-site key to 116,
		// and 116 (subsite_only) must not set the cost baseline for main-site keys.
		bindings := &fakeRouteBindings{}
		bindings.bind(mainKey.ID, "deepseek-chat", "sess-1", gid116)
		deps := routeTestDeps([]*Group{g116, g200}, map[int64]GroupRouteQualitySnapshot{
			gid116: goodQuality(),
			gid200: goodQuality(),
		}, bindings)
		plan := planRouteGroups(ctx, deps, mainKey, []int64{gid116, gid200}, "deepseek-chat", "sess-1")
		require.Equal(t, int64(0), plan.Bound, "main-site sticky binding to subsite_only group must be ignored")
		costTerms := routeCostTerms([]int64{gid116, gid200}, map[int64]*Group{gid116: g116, gid200: g200}, map[int64]float64{gid116: 0.1, gid200: 1.0}, "deepseek-chat", nil)
		require.InDelta(t, 0.5, costTerms[gid116], 1e-9, "subsite_only group must stay neutral and not drag down main-site cost baseline")

		// Subsite key sticky binding to 116 still works.
		bindings.bind(subKey.ID, "deepseek-chat", "sess-2", gid116)
		subPlan := planRouteGroups(ctx, deps, subKey, []int64{gid116, gid200}, "deepseek-chat", "sess-2")
		require.Equal(t, gid116, subPlan.Bound)
		require.Equal(t, []int64{gid116, gid200}, subPlan.Order)

		// ClaudeCodeOnly fallback into a subsite_only group:
		// - Main-site caller is rejected with ErrClaudeCodeOnly.
		// - Active subsite caller with B enabled & distributable falls back cleanly to B.
		// - Subsite caller where B is NOT enabled/distributable (closed subsite) is rejected.
		gOrigin := &Group{
			ID: 300, Name: "CC-Main", Platform: PlatformAnthropic, Status: StatusActive,
			ClaudeCodeOnly: true, FallbackGroupID: &gid116, SubsiteDistributable: true, Hydrated: true,
		}
		gwSvc := &GatewayService{
			groupRepo:      &subsiteOnlyGroupRepoStub{byID: map[int64]*Group{300: gOrigin, gid116: g116}},
			subsiteService: newTestSubsiteServiceForSubsiteOnly(subID, 12, gid116),
		}
		originID := int64(300)
		_, _, err := gwSvc.resolveGatewayGroup(ctx, &originID)
		require.ErrorIs(t, err, ErrClaudeCodeOnly)

		subCtx := context.WithValue(context.WithValue(ctx, ctxkey.CallerSubsiteID, subID), ctxkey.UserID, int64(2))
		resolvedGroup, resolvedID, err := gwSvc.resolveGatewayGroup(subCtx, &originID)
		require.NoError(t, err)
		require.NotNil(t, resolvedGroup)
		require.NotNil(t, resolvedID)
		require.Equal(t, gid116, resolvedGroup.ID)
		require.Equal(t, gid116, *resolvedID)

		closedSubCtx := context.WithValue(context.WithValue(ctx, ctxkey.CallerSubsiteID, int64(12)), ctxkey.UserID, int64(3))
		_, _, err = gwSvc.resolveGatewayGroup(closedSubCtx, &originID)
		require.ErrorIs(t, err, ErrClaudeCodeOnly)
	})
}

func TestGroupSubsiteOnlyGroupWatch(t *testing.T) {
	ctx := context.Background()
	subID := int64(11)
	gid116 := int64(116)

	g116 := Group{
		ID: gid116, Name: "DS-116", Platform: PlatformDeepseek, Status: StatusActive,
		SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true,
	}
	subSvc := newTestSubsiteServiceForSubsiteOnly(subID, 12, gid116)
	groupRepo := &subsiteOnlyGroupRepoStub{
		byID:   map[int64]*Group{gid116: &g116},
		active: []Group{g116},
	}
	userRepo := &fakeTeamUserRepo{users: map[int64]*User{
		1: {ID: 1, Status: StatusActive, Role: RoleUser, AllowedGroups: []int64{gid116}},
		2: {ID: 2, Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
	}}
	apiKeySvc := NewAPIKeyService(nil, userRepo, groupRepo, &visibilitySubRepo{}, nil, nil, &config.Config{RunMode: config.RunModeStandard})
	apiKeySvc.SetSubsiteService(subSvc)

	gwRepo := newMemoryGroupWatchRepo()
	gwSvc := NewGroupWatchService(gwRepo, nil, apiKeySvc, nil, nil)

	// Main-site user cannot subscribe to subsite_only group (neutral GROUP_NOT_AVAILABLE, zero "subsite" leak).
	err := gwSvc.Subscribe(ctx, 1, gid116, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "GROUP_NOT_AVAILABLE")
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")

	// Subsite user CAN subscribe.
	require.NoError(t, gwSvc.Subscribe(ctx, 2, gid116, false))

	// Fanout must skip a pre-existing main-site subscriber after group became subsite_only,
	// while still delivering to the active subsite subscriber.
	gwRepo.subscribers[gid116] = []GroupWatchSubscriber{
		{UserID: 1, Email: "main@example.test"},
		{UserID: 2, Email: "sub@example.test"},
	}
	gwSvc.deliverEventToSubscribers(ctx, groupWatchDispatchEvent{
		GroupID:       gid116,
		GroupName:     "DS-116",
		Platform:      PlatformDeepseek,
		PlatformLabel: "DeepSeek",
		EventType:     GroupWatchEventStatusBlack,
		EmailEvent:    NotificationEmailEventGroupWatchStatusBlack,
		DedupeKey:     "status-black-116",
		Title:         "分组异常：DS-116",
		Content:       "分组 DS-116 暂不可用",
		Metadata:      map[string]string{"group_id": "116", "group_name": "DS-116"},
	})

	require.Len(t, gwRepo.notifications, 1)
	require.Equal(t, int64(2), gwRepo.notifications[0].UserID)
	require.Contains(t, gwRepo.notifications[0].Title, "Partner DeepSeek")
}
