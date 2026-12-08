package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type descTestSubsiteRepo struct {
	SubsiteRepository
	subsites     map[int64]*Subsite
	distGroups   []SubsiteDistributableGroup
	groupConfigs map[int64][]SubsiteGroupConfig
	userSubsite  map[int64]*int64
}

func (r *descTestSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *descTestSubsiteRepo) UpdateSubsiteBranding(_ context.Context, id int64, input SubsiteBrandUpdateInput) (*Subsite, error) {
	s, ok := r.subsites[id]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	cp := *s
	if input.LogoURL != nil {
		cp.LogoURL = *input.LogoURL
	}
	r.subsites[id] = &cp
	return &cp, nil
}

func (r *descTestSubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *descTestSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteGroupConfig, error) {
	return append([]SubsiteGroupConfig(nil), r.groupConfigs[subsiteID]...), nil
}

func (r *descTestSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *descTestSubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	return r.userSubsite[userID], nil
}

type descTestBonusRepo struct {
	SubsiteBonusRepository
}

type descTestUserRepo struct {
	UserRepository
	users map[int64]*User
}

func (r *descTestUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func TestSubsiteGroupDescription_ThreeStateProjectionAcrossAllOverlaySites(t *testing.T) {
	subID := int64(50)
	userID := int64(5001)
	repo := &descTestSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 1, Name: "G1", Description: "Platform G1 desc", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 2, Name: "G2", Description: "Platform G2 main brand desc", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 3, Name: "G3", Description: "Platform G3 inherit desc", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: 1, Enabled: true, DisplayName: "Custom G1", Description: "Subsite custom G1", HideDescription: false, RateMultiplier: 1.5},
				{SubsiteID: subID, GroupID: 2, Enabled: true, DisplayName: "Hidden G2", Description: "Should not show", HideDescription: true, RateMultiplier: 1.5},
				{SubsiteID: subID, GroupID: 3, Enabled: true, DisplayName: "Inherit G3", Description: "", HideDescription: false, RateMultiplier: 1.5},
			},
		},
		userSubsite: map[int64]*int64{userID: &subID},
	}
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	ctx := context.Background()
	user := &User{ID: userID, SubsiteID: &subID}
	tenant := &SubsiteTenant{ID: subID, Status: SubsiteStatusActive, Domain: "sub50.example.test", DomainStatus: SubsiteDomainStatusActive}

	cases := []struct {
		id       int64
		rawDesc  string
		wantDesc string
	}{
		{id: 1, rawDesc: "Platform G1 desc", wantDesc: "Subsite custom G1"},
		{id: 2, rawDesc: "Platform G2 main brand desc", wantDesc: ""},
		{id: 3, rawDesc: "Platform G3 inherit desc", wantDesc: "Platform G3 inherit desc"},
	}

	for _, tc := range cases {
		grp := Group{ID: tc.id, Name: "Raw", Description: tc.rawDesc, RateMultiplier: 1.0, SubsiteDistributable: true}

		overlaidUser := svc.OverlaySubsiteGroupForUser(ctx, user, grp)
		require.Equal(t, tc.wantDesc, overlaidUser.Description, "OverlaySubsiteGroupForUser group %d", tc.id)

		overlaidTenant, allowed := svc.OverlaySubsiteGroupForTenant(ctx, tenant, grp)
		require.True(t, allowed)
		require.Equal(t, tc.wantDesc, overlaidTenant.Description, "OverlaySubsiteGroupForTenant group %d", tc.id)

		proj := svc.ProjectSubsiteGroupForUser(ctx, userID, &subID, tc.id, "Raw", tc.rawDesc, 1.0)
		require.True(t, proj.Applied)
		require.Equal(t, tc.wantDesc, proj.Description, "ProjectSubsiteGroupForUser group %d", tc.id)
	}
}

func TestSubsiteBranding_RejectsMainSiteHostLogoURL(t *testing.T) {
	subID := int64(60)
	repo := &descTestSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 600, Status: SubsiteStatusActive, SiteName: "Sub60"},
		},
	}
	cfg := &config.Config{
		Server: config.ServerConfig{
			FrontendURL: "https://main-platform.example.test",
		},
	}
	svc := NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	ctx := context.Background()

	badURL := "https://MAIN-PLATFORM.example.test/site-logo"
	_, err := svc.UpdateSubsiteBranding(ctx, subID, SubsiteBrandUpdateInput{LogoURL: &badURL})
	require.Error(t, err)
	require.Equal(t, "INVALID_BRAND_URL", infraerrors.Reason(err))

	goodURL := "https://cdn.partner-subsite.example.test/logo.png"
	updated, err := svc.UpdateSubsiteBranding(ctx, subID, SubsiteBrandUpdateInput{LogoURL: &goodURL})
	require.NoError(t, err)
	require.Equal(t, goodURL, updated.LogoURL)

	emptyURL := ""
	updated, err = svc.UpdateSubsiteBranding(ctx, subID, SubsiteBrandUpdateInput{LogoURL: &emptyURL})
	require.NoError(t, err)
	require.Equal(t, "", updated.LogoURL)
}

func TestGetUserSubsiteBonusOverview_NeutralErrorCode(t *testing.T) {
	subA := int64(71)
	subB := int64(72)
	repo := &descTestSubsiteRepo{
		subsites: map[int64]*Subsite{
			subA: {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive},
		},
	}
	subSvc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	subSvc.SetBonusRepository(&descTestBonusRepo{})
	userRepo := &descTestUserRepo{
		users: map[int64]*User{
			1: {ID: 1, SubsiteID: nil},
			2: {ID: 2, SubsiteID: &subA},
		},
	}
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	_, err := consoleSvc.GetUserSubsiteBonusOverview(context.Background(), 1, pagination.PaginationParams{Page: 1, PageSize: 10})
	require.Error(t, err)
	require.Equal(t, "BONUS_WALLET_UNAVAILABLE", infraerrors.Reason(err))
	require.NotContains(t, strings.ToUpper(err.Error()), "SUBSITE")

	otherTenantCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{ID: subB, Status: SubsiteStatusActive})
	_, err = consoleSvc.GetUserSubsiteBonusOverview(otherTenantCtx, 2, pagination.PaginationParams{Page: 1, PageSize: 10})
	require.Error(t, err)
	require.Equal(t, "BONUS_WALLET_UNAVAILABLE", infraerrors.Reason(err))
	require.NotContains(t, strings.ToUpper(err.Error()), "SUBSITE")
}
