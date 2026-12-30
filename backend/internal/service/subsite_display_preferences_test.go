//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type displayPrefsTestSubsiteRepo struct {
	SubsiteRepository
	subsites     map[int64]*Subsite
	distGroups   []SubsiteDistributableGroup
	ownerAllowed map[int64][]int64
	updateCalls  int
}

func (r *displayPrefsTestSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if s, ok := r.subsites[id]; ok && s != nil {
		cp := *s
		cp.APIKeyPlatformOrder = cloneStringSlice(s.APIKeyPlatformOrder)
		cp.ChannelStatusGroupOrder = cloneSubsiteInt64Slice(s.ChannelStatusGroupOrder)
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *displayPrefsTestSubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *displayPrefsTestSubsiteRepo) GetUserAllowedGroupIDs(_ context.Context, userID int64) ([]int64, error) {
	return append([]int64(nil), r.ownerAllowed[userID]...), nil
}

func (r *displayPrefsTestSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *displayPrefsTestSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *displayPrefsTestSubsiteRepo) UpdateSubsiteDisplayPreferences(_ context.Context, id int64, input SubsiteDisplayPreferencesUpdateInput) (*Subsite, error) {
	r.updateCalls++
	sub, ok := r.subsites[id]
	if !ok || sub == nil {
		return nil, ErrSubsiteNotFound
	}
	if input.APIKeyPlatformOrder != nil {
		sub.APIKeyPlatformOrder = cloneStringSlice(*input.APIKeyPlatformOrder)
	}
	if input.ChannelStatusGroupOrder != nil {
		sub.ChannelStatusGroupOrder = cloneSubsiteInt64Slice(*input.ChannelStatusGroupOrder)
	}
	if input.DefaultSmartRoutingEnabled != nil {
		sub.DefaultSmartRoutingEnabled = *input.DefaultSmartRoutingEnabled
	}
	return r.GetSubsiteByID(context.Background(), id)
}

type displayPrefsTestGroupRepo struct {
	GroupRepository
	selfGroups []Group
}

func (r *displayPrefsTestGroupRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	var out []Group
	for _, g := range r.selfGroups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID {
			out = append(out, g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func (r *displayPrefsTestGroupRepo) ListAllSelfOperated(_ context.Context, _ *int64, _ pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *displayPrefsTestGroupRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Group, error) {
	for _, g := range r.selfGroups {
		if g.ID == id && g.SubsiteID != nil && *g.SubsiteID == subsiteID {
			cp := g
			return &cp, nil
		}
	}
	return nil, ErrGroupNotFound
}

func (r *displayPrefsTestGroupRepo) ListSelfOperatedActiveBySubsite(_ context.Context, subsiteID int64) ([]Group, error) {
	var out []Group
	for _, g := range r.selfGroups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID && g.Status == StatusActive {
			out = append(out, g)
		}
	}
	return out, nil
}

func TestNormalizeSubsiteAPIKeyPlatformOrder(t *testing.T) {
	empty, err := NormalizeSubsiteAPIKeyPlatformOrder(nil)
	require.NoError(t, err)
	require.Empty(t, empty)
	require.NotNil(t, empty)

	got, err := NormalizeSubsiteAPIKeyPlatformOrder([]string{" OpenAI ", "cn", "openai", "ANTHROPIC", "other"})
	require.NoError(t, err)
	require.Equal(t, []string{"openai", "cn", "anthropic", "other"}, got)

	_, err = NormalizeSubsiteAPIKeyPlatformOrder([]string{"openai", "gemini"})
	require.ErrorIs(t, err, ErrSubsiteInvalidAPIKeyPlatformOrder)

	_, err = NormalizeSubsiteAPIKeyPlatformOrder([]string{""})
	require.ErrorIs(t, err, ErrSubsiteInvalidAPIKeyPlatformOrder)

	tooMany := make([]string, SubsiteMaxAPIKeyPlatformOrderInput+1)
	for i := range tooMany {
		tooMany[i] = "openai"
	}
	_, err = NormalizeSubsiteAPIKeyPlatformOrder(tooMany)
	require.ErrorIs(t, err, ErrSubsiteInvalidAPIKeyPlatformOrder)
}

func TestNormalizeSubsiteChannelStatusGroupOrder(t *testing.T) {
	empty, err := NormalizeSubsiteChannelStatusGroupOrder([]int64{})
	require.NoError(t, err)
	require.Empty(t, empty)
	require.NotNil(t, empty)

	got, err := NormalizeSubsiteChannelStatusGroupOrder([]int64{30, 10, 20})
	require.NoError(t, err)
	require.Equal(t, []int64{30, 10, 20}, got)

	_, err = NormalizeSubsiteChannelStatusGroupOrder([]int64{10, 0})
	require.ErrorIs(t, err, ErrSubsiteInvalidChannelStatusGroupOrder)

	_, err = NormalizeSubsiteChannelStatusGroupOrder([]int64{-5})
	require.ErrorIs(t, err, ErrSubsiteInvalidChannelStatusGroupOrder)

	_, err = NormalizeSubsiteChannelStatusGroupOrder([]int64{10, 20, 10})
	require.ErrorIs(t, err, ErrSubsiteInvalidChannelStatusGroupOrder)

	tooMany := make([]int64, SubsiteMaxChannelStatusGroupOrder+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	_, err = NormalizeSubsiteChannelStatusGroupOrder(tooMany)
	require.ErrorIs(t, err, ErrSubsiteInvalidChannelStatusGroupOrder)
}

func TestSubsiteConsoleService_UpdateOwnerDisplayPreferences_AuthAndCacheInvalidation(t *testing.T) {
	ctx := context.Background()
	subID := int64(42)
	otherSubID := int64(99)
	sub := &Subsite{
		ID:          subID,
		OwnerUserID: 420,
		Status:      SubsiteStatusActive,
		SiteName:    "Brand42",
	}

	subRepo := &displayPrefsTestSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: sub,
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 10, Name: "Claude", Platform: PlatformAnthropic, Status: StatusActive, SubsiteDistributable: true},
			{ID: 20, Name: "OpenAI", Platform: PlatformOpenAI, Status: StatusActive, SubsiteDistributable: true},
		},
	}
	groupRepo := &displayPrefsTestGroupRepo{
		selfGroups: []Group{
			{ID: 501, Name: "Self-Grok", Platform: PlatformGrok, Status: StatusActive, SubsiteID: &subID},
			{ID: 999, Name: "Foreign-Self", Platform: PlatformGrok, Status: StatusActive, SubsiteID: &otherSubID},
		},
	}

	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	secSvc := NewSubsiteSecurityService(newStubSubsiteSecurityRepo(), subSvc, nil, nil, nil)
	settingRepo := &versionedSettingRepoStub{values: map[string]string{}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	settingSvc.SetSubsiteSecurityReader(secSvc)

	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(nil, groupRepo, nil)

	// Warm subsite pricing cache + PublicSettingsCacheToken before mutation.
	require.Nil(t, subSvc.GetChannelStatusGroupOrderForSubsite(ctx, subID))
	subCtx := WithSubsiteTenant(ctx, sub.ToTenant("brand42.example.test", SubsiteDomainStatusActive))
	_, tokenBefore, cacheable := settingSvc.PublicSettingsCacheToken(subCtx)
	require.True(t, cacheable)

	// Unauthorized hosted or foreign self-operated group IDs fail closed without DB writes.
	foreignOrder := []int64{10, 999}
	_, err := consoleSvc.UpdateOwnerDisplayPreferences(ctx, sub, SubsiteDisplayPreferencesUpdateInput{
		ChannelStatusGroupOrder: &foreignOrder,
	})
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)
	require.Equal(t, 0, subRepo.updateCalls)

	unknownOrder := []int64{888}
	_, err = consoleSvc.UpdateOwnerDisplayPreferences(ctx, sub, SubsiteDisplayPreferencesUpdateInput{
		ChannelStatusGroupOrder: &unknownOrder,
	})
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)
	require.Equal(t, 0, subRepo.updateCalls)

	// Valid update with authorized hosted + owned self-operated groups persists and invalidates caches.
	platformOrder := []string{"cn", "openai", "anthropic", "other"}
	groupOrder := []int64{501, 20, 10}
	smartOn := true
	updated, err := consoleSvc.UpdateOwnerDisplayPreferences(ctx, sub, SubsiteDisplayPreferencesUpdateInput{
		APIKeyPlatformOrder:        &platformOrder,
		ChannelStatusGroupOrder:    &groupOrder,
		DefaultSmartRoutingEnabled: &smartOn,
	})
	require.NoError(t, err)
	require.Equal(t, []string{"cn", "openai", "anthropic", "other"}, updated.APIKeyPlatformOrder)
	require.Equal(t, []int64{501, 20, 10}, updated.ChannelStatusGroupOrder)
	require.True(t, updated.DefaultSmartRoutingEnabled)

	// Cached lookup immediately sees updated channel_status_group_order.
	require.Equal(t, []int64{501, 20, 10}, subSvc.GetChannelStatusGroupOrderForSubsite(ctx, subID))

	// PublicSettingsCacheToken immediately bumped via SubsiteService.OnInvalidate -> SubsiteSecurityService.
	_, tokenAfter, cacheableAfter := settingSvc.PublicSettingsCacheToken(subCtx)
	require.True(t, cacheableAfter)
	require.NotEqual(t, tokenBefore, tokenAfter)

	// Resetting channel_status_group_order to empty succeeds without group auth failure.
	emptyGroups := []int64{}
	resetSub, err := consoleSvc.UpdateOwnerDisplayPreferences(ctx, updated, SubsiteDisplayPreferencesUpdateInput{
		ChannelStatusGroupOrder: &emptyGroups,
	})
	require.NoError(t, err)
	require.Empty(t, resetSub.ChannelStatusGroupOrder)
	require.Nil(t, subSvc.GetChannelStatusGroupOrderForSubsite(ctx, subID))
}

func TestSettingService_PublicSettingsDisplayPreferences_NeutralAndIsolated(t *testing.T) {
	ctx := context.Background()
	settingSvc := NewSettingService(&settingPublicRepoStub{
		values: map[string]string{
			SettingKeySiteName: "Main Brand",
		},
	}, &config.Config{})

	// 1. Main site defaults: default_smart_routing_enabled=false, api_key_platform_order omitted.
	mainPub, err := settingSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.False(t, mainPub.DefaultSmartRoutingEnabled)
	require.Nil(t, mainPub.APIKeyPlatformOrder)

	mainInjAny, err := settingSvc.GetPublicSettingsForInjection(ctx)
	require.NoError(t, err)
	mainInj, ok := mainInjAny.(*PublicSettingsInjectionPayload)
	require.True(t, ok)
	require.False(t, mainInj.DefaultSmartRoutingEnabled)
	require.Nil(t, mainInj.APIKeyPlatformOrder)

	mainJSON, err := json.Marshal(mainInj)
	require.NoError(t, err)
	require.NotContains(t, string(mainJSON), `"api_key_platform_order"`)
	require.Contains(t, string(mainJSON), `"default_smart_routing_enabled":false`)

	// 2. Active subsite with custom preferences projects neutral keys (and zero subsite_* keys).
	tenant := &SubsiteTenant{
		ID:                         71,
		Status:                     SubsiteStatusActive,
		Domain:                     "alpha.example.test",
		DomainStatus:               SubsiteDomainStatusActive,
		SiteName:                   "Alpha Studio",
		APIKeyPlatformOrder:        []string{"cn", "anthropic", "openai", "other"},
		ChannelStatusGroupOrder:    []int64{30, 10},
		DefaultSmartRoutingEnabled: true,
	}
	subCtx := WithSubsiteTenant(ctx, tenant)
	// Mutating caller slice after WithSubsiteTenant must not affect context snapshot.
	tenant.APIKeyPlatformOrder[0] = "openai"
	tenant.ChannelStatusGroupOrder[0] = 999

	subPub, err := settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.Equal(t, []string{"cn", "anthropic", "openai", "other"}, subPub.APIKeyPlatformOrder)
	require.True(t, subPub.DefaultSmartRoutingEnabled)

	subInjAny, err := settingSvc.GetPublicSettingsForInjection(subCtx)
	require.NoError(t, err)
	subInj, ok := subInjAny.(*PublicSettingsInjectionPayload)
	require.True(t, ok)
	require.Equal(t, []string{"cn", "anthropic", "openai", "other"}, subInj.APIKeyPlatformOrder)
	require.True(t, subInj.DefaultSmartRoutingEnabled)

	subJSON, err := json.Marshal(subInj)
	require.NoError(t, err)
	require.Contains(t, string(subJSON), `"api_key_platform_order":["cn","anthropic","openai","other"]`)
	require.Contains(t, string(subJSON), `"default_smart_routing_enabled":true`)
	require.NotContains(t, string(subJSON), `"subsite_`)
	require.NotContains(t, string(subJSON), `"channel_status_group_order"`)

	// Verify context clone isolation on read too.
	ctxTenant, ok := SubsiteTenantFromContext(subCtx)
	require.True(t, ok)
	require.Equal(t, []int64{30, 10}, ctxTenant.ChannelStatusGroupOrder)
}

type versionedSettingRepoStub struct {
	SettingRepository
	values  map[string]string
	version uint64
}

func (s *versionedSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (s *versionedSettingRepoStub) CacheVersion() uint64 {
	return s.version
}
