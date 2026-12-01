//go:build unit

package service

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

// --- 1B. Bidirectional Main-Site / Subsite Redeem Code Isolation & Anti-Rebate Farming ---

func TestRedeemService_BidirectionalSubsiteIsolationAndZeroStatusOracle(t *testing.T) {
	ctx := context.Background()
	subA := int64(1)
	subB := int64(2)
	past := time.Now().UTC().Add(-24 * time.Hour)
	future := time.Now().UTC().Add(24 * time.Hour)

	redeemRepo := &advRedeemRepo{
		codes: map[string]*RedeemCode{
			"MAIN-UNUSED":  {ID: 10, Code: "MAIN-UNUSED", Type: RedeemTypeBalance, Value: 10, Status: StatusUnused, SubsiteID: nil, ExpiresAt: &future},
			"MAIN-USED":    {ID: 11, Code: "MAIN-USED", Type: RedeemTypeBalance, Value: 10, Status: StatusUsed, SubsiteID: nil},
			"MAIN-EXPIRED": {ID: 12, Code: "MAIN-EXPIRED", Type: RedeemTypeBalance, Value: 10, Status: StatusUnused, SubsiteID: nil, ExpiresAt: &past},
			"SUB-A-UNUSED": {ID: 20, Code: "SUB-A-UNUSED", Type: RedeemTypeBalance, Value: 10, Status: StatusUnused, SubsiteID: &subA, ExpiresAt: &future},
			"SUB-A-USED":   {ID: 21, Code: "SUB-A-USED", Type: RedeemTypeBalance, Value: 10, Status: StatusUsed, SubsiteID: &subA},
		},
	}
	userRepo := &advUserRepo{
		users: map[int64]*User{
			100: {ID: 100, SubsiteID: nil},   // main-site user (or subsite owner)
			200: {ID: 200, SubsiteID: &subA}, // Subsite A user
			300: {ID: 300, SubsiteID: &subB}, // Subsite B user
		},
	}
	svc := NewRedeemService(redeemRepo, userRepo, nil, nil, nil, nil, nil, nil)

	subACtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subA, OwnerUserID: 100, Status: SubsiteStatusActive, Domain: "cs.example.test", DomainStatus: SubsiteDomainStatusActive,
	})
	subBCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subB, OwnerUserID: 101, Status: SubsiteStatusActive, Domain: "other.example.test", DomainStatus: SubsiteDomainStatusActive,
	})

	// 1. Main-site code redeemed on a subsite host MUST fail with ErrRedeemCodeSubsiteMismatch
	//    for unused/used/expired codes (even when called by the subsite owner whose users.subsite_id is NULL!).
	for _, code := range []string{"MAIN-UNUSED", "MAIN-USED", "MAIN-EXPIRED"} {
		_, err := svc.Redeem(subACtx, 100, code)
		require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch, "subsite host MUST reject main-site code %s without status oracle", code)
	}

	// 2. Main-site code redeemed by a subsite user (on main-site host OR subsite host) MUST fail
	//    with ErrRedeemCodeSubsiteMismatch for unused/used/expired codes (zero status oracle!).
	for _, reqCtx := range []context.Context{ctx, subACtx} {
		for _, code := range []string{"MAIN-UNUSED", "MAIN-USED", "MAIN-EXPIRED"} {
			_, err := svc.Redeem(reqCtx, 200, code)
			require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch, "subsite user MUST NOT redeem main-site code %s", code)
		}
	}

	// 3. Subsite A code redeemed on Subsite B host MUST fail even by Subsite A's member
	for _, code := range []string{"SUB-A-UNUSED", "SUB-A-USED"} {
		_, err := svc.Redeem(subBCtx, 200, code)
		require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch, "Subsite B host MUST reject Subsite A code %s", code)
	}

	// 4. Legitimate main-site user on main-site host observes true status on main-site codes
	_, err := svc.Redeem(ctx, 100, "MAIN-USED")
	require.ErrorIs(t, err, ErrRedeemCodeUsed)
	_, err = svc.Redeem(ctx, 100, "MAIN-EXPIRED")
	require.ErrorIs(t, err, ErrRedeemCodeExpired)

	// 5. Legitimate Subsite A user on Subsite A host passes isolation gate
	_, err = svc.Redeem(subACtx, 200, "SUB-A-USED")
	require.ErrorIs(t, err, ErrRedeemCodeUsed)

	// 6. Payment fulfillment redeem bypasses subsite host/user mismatch so subsite users'
	//    online payment orders (which create SubsiteID=nil payment_balance codes) still fulfill.
	redeemRepo.codes["PAY-USED"] = &RedeemCode{
		ID: 30, Code: "PAY-USED", Type: RedeemTypePaymentBalance, Value: 10, Status: StatusUsed, SubsiteID: nil,
	}
	_, err = svc.redeemForPaymentFulfillment(subACtx, 200, "PAY-USED")
	require.ErrorIs(t, err, ErrRedeemCodeUsed, "payment fulfillment MUST bypass public code subsite isolation")
}

// --- 1C. Exclusive Group Permission Isolation for Subsite Owners ---

type exclusiveSubsiteRepoStub struct {
	advSubsiteRepo
	ownerAllowedGroups       map[int64][]int64
	ownerAllowedErr          error
	usersBySubsite           map[int64][]SubsiteUserSummary
	revokeForSubsiteCalls    [][2]any
	revokeGroupOnSubsiteIDs  []int64
	revokedUserIDsToReturn   []int64
	upsertedGroupConfigs     []*SubsiteGroupConfig
	setAllowedGroupsCalls    [][]int64
	upsertedUserGroupRates   []*SubsiteUserGroupRate
	invalidateBroadcastCount int
}

func (r *exclusiveSubsiteRepoStub) GetUserAllowedGroupIDs(_ context.Context, userID int64) ([]int64, error) {
	if r.ownerAllowedErr != nil {
		return nil, r.ownerAllowedErr
	}
	return append([]int64(nil), r.ownerAllowedGroups[userID]...), nil
}

func (r *exclusiveSubsiteRepoStub) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *exclusiveSubsiteRepoStub) UpsertGroupConfig(_ context.Context, cfg *SubsiteGroupConfig) error {
	cp := *cfg
	r.upsertedGroupConfigs = append(r.upsertedGroupConfigs, &cp)
	if r.groupConfigs == nil {
		r.groupConfigs = map[int64][]SubsiteGroupConfig{}
	}
	replaced := false
	for i := range r.groupConfigs[cfg.SubsiteID] {
		if r.groupConfigs[cfg.SubsiteID][i].GroupID == cfg.GroupID {
			r.groupConfigs[cfg.SubsiteID][i] = cp
			replaced = true
			break
		}
	}
	if !replaced {
		r.groupConfigs[cfg.SubsiteID] = append(r.groupConfigs[cfg.SubsiteID], cp)
	}
	return nil
}

func (r *exclusiveSubsiteRepoStub) BatchUpsertGroupConfigs(ctx context.Context, cfgs []*SubsiteGroupConfig) error {
	for _, c := range cfgs {
		if err := r.UpsertGroupConfig(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

func (r *exclusiveSubsiteRepoStub) ListSubsiteUsers(_ context.Context, subsiteID int64, f SubsiteUserFilter) ([]SubsiteUserSummary, *pagination.PaginationResult, error) {
	src := r.usersBySubsite[subsiteID]
	out := make([]SubsiteUserSummary, len(src))
	for i := range src {
		out[i] = src[i]
		out[i].AllowedGroups = append([]int64(nil), src[i].AllowedGroups...)
		if src[i].GroupRates != nil {
			out[i].GroupRates = make(map[int64]float64, len(src[i].GroupRates))
			for k, v := range src[i].GroupRates {
				out[i].GroupRates[k] = v
			}
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: f.Page, PageSize: f.PageSize}, nil
}

func (r *exclusiveSubsiteRepoStub) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	for _, u := range r.usersBySubsite[subsiteID] {
		if u.ID == userID {
			cp := u
			cp.AllowedGroups = append([]int64(nil), u.AllowedGroups...)
			if u.GroupRates != nil {
				cp.GroupRates = make(map[int64]float64, len(u.GroupRates))
				for k, v := range u.GroupRates {
					cp.GroupRates[k] = v
				}
			}
			return &cp, nil
		}
	}
	return nil, ErrSubsiteUserNotMember
}

func (r *exclusiveSubsiteRepoStub) SetSubsiteUserAllowedGroups(_ context.Context, _ int64, _ int64, groupIDs []int64, _ bool) error {
	r.setAllowedGroupsCalls = append(r.setAllowedGroupsCalls, append([]int64(nil), groupIDs...))
	return nil
}

func (r *exclusiveSubsiteRepoStub) UpsertUserGroupRate(_ context.Context, rate *SubsiteUserGroupRate) error {
	cp := *rate
	r.upsertedUserGroupRates = append(r.upsertedUserGroupRates, &cp)
	return nil
}

func (r *exclusiveSubsiteRepoStub) DeleteUserGroupRate(_ context.Context, _, _, _ int64) error {
	return nil
}

func (r *exclusiveSubsiteRepoStub) RevokeUnauthorizedExclusiveGroupsForSubsite(_ context.Context, subsiteID int64, groupIDs []int64) ([]int64, error) {
	r.revokeForSubsiteCalls = append(r.revokeForSubsiteCalls, [2]any{subsiteID, append([]int64(nil), groupIDs...)})
	return append([]int64(nil), r.revokedUserIDsToReturn...), nil
}

func (r *exclusiveSubsiteRepoStub) RevokeUnauthorizedExclusiveGroupOnSubsites(_ context.Context, groupID int64) ([]int64, error) {
	r.revokeGroupOnSubsiteIDs = append(r.revokeGroupOnSubsiteIDs, groupID)
	return append([]int64(nil), r.revokedUserIDsToReturn...), nil
}

func (r *exclusiveSubsiteRepoStub) CreateAuditLog(_ context.Context, _ *SubsiteAuditLog) error {
	return nil
}

func (r *exclusiveSubsiteRepoStub) EnsureWallet(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	return &SubsiteWallet{SubsiteID: subsiteID}, nil
}

func (r *exclusiveSubsiteRepoStub) GetDashboardSummary(_ context.Context, _ int64, _ time.Time) (*SubsiteDashboardSummary, error) {
	return &SubsiteDashboardSummary{}, nil
}

func (r *exclusiveSubsiteRepoStub) QueryUsageDaily(_ context.Context, _ int64, _, _ time.Time) ([]SubsiteUsageDaily, error) {
	return []SubsiteUsageDaily{}, nil
}

func (r *exclusiveSubsiteRepoStub) ListDomainsBySubsiteID(_ context.Context, _ int64) ([]SubsiteDomain, error) {
	return []SubsiteDomain{}, nil
}

func (r *exclusiveSubsiteRepoStub) ListEnabledGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteGroupConfig, error) {
	var out []SubsiteGroupConfig
	for _, cfg := range r.groupConfigs[subsiteID] {
		if cfg.Enabled {
			out = append(out, cfg)
		}
	}
	return out, nil
}

func (r *exclusiveSubsiteRepoStub) CountOpenSubsiteTickets(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}

func TestSubsiteExclusiveGroupPermissionIsolation(t *testing.T) {
	ctx := context.Background()
	subUnauthID := int64(10) // Owner 1001 does NOT have exclusive group 99
	subAuthID := int64(11)   // Owner 1002 HAS exclusive group 99

	repo := &exclusiveSubsiteRepoStub{
		advSubsiteRepo: advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subUnauthID: {ID: subUnauthID, OwnerUserID: 1001, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
				subAuthID:   {ID: subAuthID, OwnerUserID: 1002, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
			},
			distGroups: []SubsiteDistributableGroup{
				{ID: 1, Name: "PublicPool", RateMultiplier: 1.0, FloorRateMultiplier: 1.0, SubsiteDistributable: true, IsExclusive: false},
				{ID: 99, Name: "SecretVIP", RateMultiplier: 1.0, FloorRateMultiplier: 1.0, SubsiteDistributable: true, IsExclusive: true},
			},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				// Even if stale DB configs exist for unauthorized subsite 10, runtime MUST block/ignore them!
				subUnauthID: {
					{SubsiteID: subUnauthID, GroupID: 1, Enabled: true, DisplayName: "Sub10Public", RateMultiplier: 1.5},
					{SubsiteID: subUnauthID, GroupID: 99, Enabled: true, DisplayName: "LeakedVIP", RateMultiplier: 2.0},
				},
				subAuthID: {
					{SubsiteID: subAuthID, GroupID: 1, Enabled: true, DisplayName: "Sub11Public", RateMultiplier: 1.5},
					{SubsiteID: subAuthID, GroupID: 99, Enabled: true, DisplayName: "AuthVIP", RateMultiplier: 2.2},
				},
			},
		},
		ownerAllowedGroups: map[int64][]int64{
			1001: {},   // unauthorized
			1002: {99}, // authorized
		},
		usersBySubsite: map[int64][]SubsiteUserSummary{
			subUnauthID: {
				{ID: 5001, SubsiteID: subUnauthID, AllowedGroups: []int64{1, 99}, GroupRates: map[int64]float64{1: 1.4, 99: 2.1}},
			},
			subAuthID: {
				{ID: 5002, SubsiteID: subAuthID, AllowedGroups: []int64{1, 99}, GroupRates: map[int64]float64{1: 1.4, 99: 2.1}},
			},
		},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	subUnauth := repo.subsites[subUnauthID]
	subAuth := repo.subsites[subAuthID]

	// 1. ListOwnerGroups & GetOwnerOverview: unauthorized owner sees ONLY public group 1 (active_groups_count=1)
	unauthGroups, err := consoleSvc.ListOwnerGroups(ctx, subUnauth)
	require.NoError(t, err)
	require.Len(t, unauthGroups, 1)
	require.Equal(t, int64(1), unauthGroups[0].GroupID)

	unauthOverview, err := consoleSvc.GetOwnerOverview(ctx, subUnauth)
	require.NoError(t, err)
	require.Equal(t, 1, unauthOverview.ActiveGroupsCount, "stale exclusive config must not be counted for unauthorized owner")

	// Authorized owner sees BOTH public group 1 and exclusive group 99
	authGroups, err := consoleSvc.ListOwnerGroups(ctx, subAuth)
	require.NoError(t, err)
	require.Len(t, authGroups, 2)

	// 2. Mutations on exclusive group 99 by unauthorized owner fail with ErrSubsiteGroupNotDistributable (zero existence oracle)
	_, err = consoleSvc.UpdateOwnerGroup(ctx, subUnauth, 99, SubsiteOwnerGroupUpdateInput{Enabled: true, RateMultiplier: 1.8})
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)

	err = consoleSvc.BatchUpdateOwnerGroups(ctx, subUnauth, []SubsiteOwnerGroupBatchUpdateItem{
		{GroupID: 99, Enabled: true, RateMultiplier: 1.8},
	})
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)

	unauthGrant := []int64{1, 99}
	_, err = consoleSvc.UpdateOwnerUserAllowedGroups(ctx, subUnauth, 5001, &unauthGrant)
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)

	_, err = consoleSvc.SetOwnerUserGroupRate(ctx, subUnauth, 5001, 99, 2.0)
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)
	require.Empty(t, repo.upsertedGroupConfigs)
	require.Empty(t, repo.setAllowedGroupsCalls)
	require.Empty(t, repo.upsertedUserGroupRates)

	// Authorized owner CAN configure, grant, and price exclusive group 99
	_, err = consoleSvc.UpdateOwnerGroup(ctx, subAuth, 99, SubsiteOwnerGroupUpdateInput{Enabled: true, DisplayName: "AuthVIP", RateMultiplier: 2.2})
	require.NoError(t, err)
	authGrant := []int64{1, 99}
	_, err = consoleSvc.UpdateOwnerUserAllowedGroups(ctx, subAuth, 5002, &authGrant)
	require.NoError(t, err)
	_, err = consoleSvc.SetOwnerUserGroupRate(ctx, subAuth, 5002, 99, 2.0)
	require.NoError(t, err)

	// 3. ListOwnerUsers & GetOwnerUser strip unauthorized exclusive group 99 & its rate from user summaries
	uList, _, err := consoleSvc.ListOwnerUsers(ctx, subUnauth, SubsiteUserFilter{PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20}})
	require.NoError(t, err)
	require.Len(t, uList, 1)
	require.Equal(t, []int64{1}, uList[0].AllowedGroups)
	require.Equal(t, map[int64]float64{1: 1.4}, uList[0].GroupRates)

	uOne, err := consoleSvc.GetOwnerUser(ctx, subUnauth, 5001)
	require.NoError(t, err)
	require.Equal(t, []int64{1}, uOne.AllowedGroups)
	require.Equal(t, map[int64]float64{1: 1.4}, uOne.GroupRates)

	// Authorized owner sees group 99 on their own downstream user
	authUOne, err := consoleSvc.GetOwnerUser(ctx, subAuth, 5002)
	require.NoError(t, err)
	require.Equal(t, []int64{1, 99}, authUOne.AllowedGroups)
	require.Equal(t, map[int64]float64{1: 1.4, 99: 2.1}, authUOne.GroupRates)

	// 4. Runtime enforcement: pricing, visibility, Model Plaza overlay
	exclusiveGrp := &Group{ID: 99, Name: "SecretVIP", RateMultiplier: 1.0, SubsiteDistributable: true, IsExclusive: true}
	unauthSubUser := &User{ID: 5001, SubsiteID: &subUnauthID, AllowedGroups: []int64{1, 99}, RestrictPublicGroups: true}
	unauthUnrestrictedSubUser := &User{ID: 5003, SubsiteID: &subUnauthID, AllowedGroups: []int64{1, 99}, RestrictPublicGroups: false}
	authSubUser := &User{ID: 5002, SubsiteID: &subAuthID, AllowedGroups: []int64{1, 99}, RestrictPublicGroups: true}

	require.False(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, unauthSubUser, exclusiveGrp),
		"unauthorized subsite user with stale config/grant MUST be denied exclusive group")
	require.False(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, unauthUnrestrictedSubUser, exclusiveGrp),
		"unauthorized subsite user with RestrictPublicGroups=false MUST STILL be denied distributable exclusive group")
	require.True(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, authSubUser, exclusiveGrp),
		"authorized subsite user MUST be allowed exclusive group")

	resUnauth := subSvc.ResolveSubsiteRate(ctx, unauthSubUser, exclusiveGrp, 5001, 99, 1.0)
	require.False(t, resUnauth.EligibleForSpread, "unauthorized subsite MUST NOT accrue spread on exclusive group")
	require.InDelta(t, 1.0, resUnauth.EffectiveRate, 1e-9)

	resAuth := subSvc.ResolveSubsiteRate(ctx, authSubUser, exclusiveGrp, 5002, 99, 1.0)
	require.True(t, resAuth.EligibleForSpread)
	require.InDelta(t, 2.2, resAuth.EffectiveRate, 1e-9)

	// OverlaySubsiteGroupForTenant hides exclusive group on unauthorized subsite, shows on authorized subsite
	tenantUnauth := &SubsiteTenant{ID: subUnauthID, Status: SubsiteStatusActive, Domain: "u.example.test", DomainStatus: SubsiteDomainStatusActive}
	tenantAuth := &SubsiteTenant{ID: subAuthID, Status: SubsiteStatusActive, Domain: "a.example.test", DomainStatus: SubsiteDomainStatusActive}
	_, okUnauth := subSvc.OverlaySubsiteGroupForTenant(ctx, tenantUnauth, *exclusiveGrp)
	require.False(t, okUnauth, "Model Plaza on unauthorized subsite MUST hide exclusive group")
	overlaidAuth, okAuth := subSvc.OverlaySubsiteGroupForTenant(ctx, tenantAuth, *exclusiveGrp)
	require.True(t, okAuth)
	require.Equal(t, "AuthVIP", overlaidAuth.Name)
	require.InDelta(t, 2.2, overlaidAuth.RateMultiplier, 1e-9)

	// 5. Fail-closed on transient GetUserAllowedGroupIDs error for exclusive groups
	repo.ownerAllowedErr = errors.New("temporary db blip")
	subSvc.InvalidateCaches(ctx)
	require.False(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, authSubUser, exclusiveGrp),
		"exclusive group permission check MUST fail closed on transient snapshot error")
	_, okErr := subSvc.OverlaySubsiteGroupForTenant(ctx, tenantAuth, *exclusiveGrp)
	require.False(t, okErr)
}

func TestAdminSync_RevokesSubsiteExclusiveGroupsOnOwnerUpdateAndGroupFlip(t *testing.T) {
	ctx := context.Background()
	subID := int64(20)
	ownerID := int64(2001)

	repo := &exclusiveSubsiteRepoStub{
		advSubsiteRepo: advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
			},
		},
		revokedUserIDsToReturn: []int64{8001, 8002},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)

	// A. RevokeUnauthorizedExclusiveGroupsForOwner invokes repo cleanup and returns revoked downstream users
	revoked, err := subSvc.RevokeUnauthorizedExclusiveGroupsForOwner(ctx, ownerID, []int64{99})
	require.NoError(t, err)
	require.Equal(t, []int64{8001, 8002}, revoked)
	require.Len(t, repo.revokeForSubsiteCalls, 1)
	require.Equal(t, subID, repo.revokeForSubsiteCalls[0][0])
	require.Equal(t, []int64{99}, repo.revokeForSubsiteCalls[0][1])

	// Non-owner user is a safe no-op
	revokedNone, err := subSvc.RevokeUnauthorizedExclusiveGroupsForOwner(ctx, 9999, []int64{99})
	require.NoError(t, err)
	require.Nil(t, revokedNone)
	require.Len(t, repo.revokeForSubsiteCalls, 1)

	// B. RevokeUnauthorizedExclusiveGroup invokes repo cleanup across unauthorized subsites
	revokedByGroup, err := subSvc.RevokeUnauthorizedExclusiveGroup(ctx, 99)
	require.NoError(t, err)
	require.Equal(t, []int64{8001, 8002}, revokedByGroup)
	require.Equal(t, []int64{99}, repo.revokeGroupOnSubsiteIDs)

	// C. nil groupIDs triggers full persisted-state reconciliation for the owner's subsite
	revokedAll, err := subSvc.RevokeUnauthorizedExclusiveGroupsForOwner(ctx, ownerID, nil)
	require.NoError(t, err)
	require.Equal(t, []int64{8001, 8002}, revokedAll)
	require.Len(t, repo.revokeForSubsiteCalls, 2)
	require.Equal(t, subID, repo.revokeForSubsiteCalls[1][0])
	require.Empty(t, repo.revokeForSubsiteCalls[1][1])
}

// --- 1D. Multi-TXT Record Matching & Public DNS Resolver Fallback ---

type stubFallbackDNSResolver struct {
	stubSubsiteDNSResolver
	fallbackTXT      map[string][]string
	fallbackTXTErr   error
	fallbackCNAME    map[string][]string
	fallbackCNAMEErr error
	fallbackTXTCalls int
	fallbackCNCalls  int
}

func (d *stubFallbackDNSResolver) LookupTXTFallback(_ context.Context, name string) ([]string, error) {
	d.fallbackTXTCalls++
	if d.fallbackTXTErr != nil {
		return nil, d.fallbackTXTErr
	}
	return d.fallbackTXT[strings.ToLower(strings.TrimSuffix(name, "."))], nil
}

func (d *stubFallbackDNSResolver) LookupCNAMEFallback(_ context.Context, host string) ([]string, error) {
	d.fallbackCNCalls++
	if d.fallbackCNAMEErr != nil {
		return nil, d.fallbackCNAMEErr
	}
	return d.fallbackCNAME[strings.ToLower(strings.TrimSuffix(host, "."))], nil
}

func TestSubsiteDNS_MultiTXTAndPublicResolverFallback(t *testing.T) {
	token := "kv-33145ac77deb965ba4519e82e41bb0f2"

	// 1. Matching multiple TXT records, quoted values, and delimited multi-token values
	require.True(t, recordsContainSubsiteVerifyToken([]string{
		"20261117181746ihnzbog9ytqtse2t7osalegsl6pim48",
		token,
	}, token))
	require.True(t, recordsContainSubsiteVerifyToken([]string{`"` + token + `"`}, token))
	require.True(t, recordsContainSubsiteVerifyToken([]string{`"old; kedaya-verify=` + token + `"`}, token))
	require.True(t, recordsContainSubsiteVerifyToken([]string{"v=spf1; " + token + " other=1"}, token))
	require.True(t, recordsContainSubsiteVerifyToken([]string{"line1\n" + token + "\nline3"}, token))

	// Reject substring / prefix / suffix spoofing
	require.False(t, recordsContainSubsiteVerifyToken([]string{token + "extra"}, token))
	require.False(t, recordsContainSubsiteVerifyToken([]string{"prefix-" + token}, token))
	require.False(t, recordsContainSubsiteVerifyToken([]string{"unrelated-txt"}, token))

	// 2. VerifyDomainDNS falls back to public resolvers when host resolver serves stale NXDOMAIN
	ctx := context.Background()
	subID := int64(2)
	repo := newStubSubsiteRepo()
	repo.subsitesByID[subID] = &Subsite{ID: subID, OwnerUserID: 20, Status: SubsiteStatusActive, AutoApproveDomains: true}
	repo.domainsByName["lfsc6.example.test"] = &SubsiteDomain{
		ID:          2,
		SubsiteID:   subID,
		Domain:      "lfsc6.example.test",
		VerifyToken: token,
		Status:      SubsiteDomainStatusPendingDNS,
	}
	repo.domainsByName["txt-only.example.test"] = &SubsiteDomain{
		ID:          3,
		SubsiteID:   subID,
		Domain:      "txt-only.example.test",
		VerifyToken: token,
		Status:      SubsiteDomainStatusPendingDNS,
	}
	cfg := &config.Config{
		Subsite: config.SubsiteConfig{
			CnameTarget: "edge.example.test",
		},
	}
	subSvc := NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	resolver := &stubFallbackDNSResolver{
		stubSubsiteDNSResolver: stubSubsiteDNSResolver{
			err: errors.New("no such host (stale ISP NXDOMAIN cache)"),
		},
		fallbackTXT: map[string][]string{
			"_kedaya-verify.txt-only.example.test": {
				"20261117181746ihnzbog9ytqtse2t7osalegsl6pim48",
				`"` + token + `"`,
			},
		},
		fallbackCNAME: map[string][]string{
			"lfsc6.example.test": {"edge.example.test."},
		},
	}
	subSvc.SetDNSResolver(resolver)

	// CNAME-primary verification succeeds via public fallback without requiring TXT.
	verified, method, err := subSvc.VerifyDomainDNS(ctx, subID, 2)
	require.NoError(t, err)
	require.NotNil(t, verified)
	require.Equal(t, "cname", method)
	require.Equal(t, SubsiteDomainStatusActive, verified.Status)
	require.Equal(t, 1, resolver.fallbackCNCalls, "should query public fallback resolvers for CNAME on stale NXDOMAIN")

	// Legacy TXT fallback still works when no CNAME points to edge yet.
	verifiedTXT, methodTXT, err := subSvc.VerifyDomainDNS(ctx, subID, 3)
	require.NoError(t, err)
	require.NotNil(t, verifiedTXT)
	require.Equal(t, "txt", methodTXT)
	require.Equal(t, SubsiteDomainStatusActive, verifiedTXT.Status)
	require.Equal(t, 1, resolver.fallbackTXTCalls, "should query public fallback resolvers on stale NXDOMAIN")

	// 3. CheckDomainCNAME falls back to public resolvers when host resolver misses CNAME
	cnameRes, err := subSvc.CheckDomainCNAME(ctx, subID, 2)
	require.NoError(t, err)
	require.True(t, cnameRes.Matched)
	require.Equal(t, "edge.example.test", cnameRes.ResolvedCname)
	require.Equal(t, 3, resolver.fallbackCNCalls)

	// 4. Chained target CNAME fallback (customer -> edge.example.test -> lb.provider.test)
	//    resolves the configured target via fallback DNS when primary LookupCNAME fails.
	chainedResolver := &stubFallbackDNSResolver{
		stubSubsiteDNSResolver: stubSubsiteDNSResolver{
			err: errors.New("primary dns timeout"),
		},
		fallbackCNAME: map[string][]string{
			"lfsc6.example.test": {"lb.provider.test."},
			"edge.example.test":  {"lb.provider.test."},
		},
	}
	subSvc.SetDNSResolver(chainedResolver)
	chainedRes, err := subSvc.CheckDomainCNAME(ctx, subID, 2)
	require.NoError(t, err)
	require.True(t, chainedRes.Matched)
	require.Equal(t, "lb.provider.test", chainedRes.ResolvedCname)
	require.Equal(t, 2, chainedResolver.fallbackCNCalls)
}

type stubMixedPrimaryIPResolver struct {
	stubSubsiteDNSResolver
	primaryAddrs  []net.IPAddr
	fallbackAddrs []net.IPAddr
	fallbackCalls int
}

func (r *stubMixedPrimaryIPResolver) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	return r.primaryAddrs, nil
}

func (r *stubMixedPrimaryIPResolver) LookupIPAddrFallback(_ context.Context, _ string) ([]net.IPAddr, error) {
	r.fallbackCalls++
	return r.fallbackAddrs, nil
}

func TestLookupSubsitePublicIPSet_MixedPrimaryDoesNotBypassViaFallback(t *testing.T) {
	r := &stubMixedPrimaryIPResolver{
		primaryAddrs: []net.IPAddr{
			{IP: net.ParseIP("198.51.100.10")},
			{IP: net.ParseIP("127.0.0.1")},
		},
		fallbackAddrs: []net.IPAddr{
			{IP: net.ParseIP("198.51.100.10")},
		},
	}
	got := lookupSubsitePublicIPSet(context.Background(), r, "mixed.example.test")
	require.Nil(t, got, "mixed public+loopback primary answer must fail closed")
	require.Equal(t, 0, r.fallbackCalls, "must not query fallback resolver when primary returned a non-empty mixed RRset")
}
