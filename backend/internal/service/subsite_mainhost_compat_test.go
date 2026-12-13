//go:build unit

package service

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

type mainHostCompatSubsiteRepo struct {
	*wlSubsiteRepoStub
	dailyNewUsersCalls []int64
	boundUsers         map[int64]int64
	lastBindTxPresent  bool
	updatedPolicy      string
	cumReverseCalls    int
}

func (r *mainHostCompatSubsiteRepo) IncrementDailyNewUsers(_ context.Context, subsiteID int64, _ time.Time, _ int64) error {
	r.dailyNewUsersCalls = append(r.dailyNewUsersCalls, subsiteID)
	return nil
}

func (r *mainHostCompatSubsiteRepo) BindUserSubsiteIfEmpty(ctx context.Context, userID, subsiteID int64) (bool, error) {
	r.lastBindTxPresent = dbent.TxFromContext(ctx) != nil
	if r.boundUsers == nil {
		r.boundUsers = map[int64]int64{}
	}
	if _, exists := r.boundUsers[userID]; exists {
		return false, nil
	}
	r.boundUsers[userID] = subsiteID
	if r.userSubsite == nil {
		r.userSubsite = map[int64]*int64{}
	}
	id := subsiteID
	r.userSubsite[userID] = &id
	return true, nil
}

func (r *mainHostCompatSubsiteRepo) UpdateSubsiteAdminConfig(_ context.Context, id int64, input SubsiteAdminConfigUpdateInput) (*Subsite, error) {
	sub, ok := r.subsites[id]
	if !ok || sub == nil {
		return nil, ErrSubsiteNotFound
	}
	if input.MainSiteAffPolicy != nil {
		sub.MainSiteAffPolicy = *input.MainSiteAffPolicy
		r.updatedPolicy = *input.MainSiteAffPolicy
	}
	cp := *sub
	return &cp, nil
}

func (r *mainHostCompatSubsiteRepo) ReverseCommissionForUserOrderByCumulativeRatioAtomic(
	_ context.Context,
	subsiteID, userID, orderID int64,
	_ decimal.Decimal,
	refundCap decimal.Decimal,
	since time.Time,
	_, _ string,
) (decimal.Decimal, error) {
	r.cumReverseCalls++
	r.reverseCalls = append(r.reverseCalls, struct {
		subsiteID  int64
		userID     int64
		orderID    int64
		maxReverse decimal.Decimal
		since      time.Time
	}{subsiteID: subsiteID, userID: userID, orderID: orderID, maxReverse: refundCap, since: since})
	return refundCap, nil
}

type mainHostCompatUserRepo struct {
	wlUserRepoStub
	nextID  int64
	created []*User
}

func (r *mainHostCompatUserRepo) Create(_ context.Context, u *User) error {
	return r.storeUser(u)
}

func (r *mainHostCompatUserRepo) CreateWithEmailAliasGuard(_ context.Context, u *User) error {
	return r.storeUser(u)
}

func (r *mainHostCompatUserRepo) storeUser(u *User) error {
	if r.nextID == 0 {
		r.nextID = 500
	}
	r.nextID++
	u.ID = r.nextID
	cp := *u
	if r.byID == nil {
		r.byID = map[int64]*User{}
	}
	if r.byEmail == nil {
		r.byEmail = map[string]*User{}
	}
	r.byID[u.ID] = &cp
	r.byEmail[u.Email] = &cp
	r.created = append(r.created, &cp)
	return nil
}

type mainHostCompatAffRepo struct {
	advAffiliateRepo
	byCode   map[string]*AffiliateSummary
	bindings map[int64]int64
}

func (r *mainHostCompatAffRepo) GetAffiliateByCode(_ context.Context, code string) (*AffiliateSummary, error) {
	if s, ok := r.byCode[code]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return nil, ErrAffiliateProfileNotFound
}

func (r *mainHostCompatAffRepo) BindInviter(_ context.Context, userID, inviterID int64, _ string) (bool, error) {
	if r.bindings == nil {
		r.bindings = map[int64]int64{}
	}
	if _, exists := r.bindings[userID]; exists {
		return false, nil
	}
	r.bindings[userID] = inviterID
	if r.summaries == nil {
		r.summaries = map[int64]*AffiliateSummary{}
	}
	inv := inviterID
	if s, ok := r.summaries[userID]; ok && s != nil {
		s.InviterID = &inv
	} else {
		r.summaries[userID] = &AffiliateSummary{UserID: userID, InviterID: &inv}
	}
	return true, nil
}

type mainHostCompatDefaultSubAssigner struct {
	calls int
}

func (a *mainHostCompatDefaultSubAssigner) AssignOrExtendSubscription(_ context.Context, _ *AssignSubscriptionInput) (*UserSubscription, bool, error) {
	a.calls++
	return &UserSubscription{ID: int64(a.calls)}, true, nil
}

func TestP0_1_MainSiteOrderRefundNeverClawsBackSubsiteCommissionOrPollutesRollup(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	userID := int64(701)

	base := &m3StubSubsiteRepo{
		subsites:     map[int64]*Subsite{subID: {ID: subID, OwnerUserID: 8299, Status: SubsiteStatusActive}},
		userSubsite:  map[int64]*int64{userID: &subID},
		earnedSpread: decimal.NewFromInt(50),
	}
	repo := &mainHostCompatSubsiteRepo{
		wlSubsiteRepoStub: &wlSubsiteRepoStub{m3StubSubsiteRepo: base},
	}
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)

	// 1. Pre-migration main-site order (orderSubsiteID == nil) MUST NOT reverse subsite commission
	//    on either ReverseCommissionForRefundOrder or ReverseCommissionForRefundOrderCumulative.
	rev1, err := svc.ReverseCommissionForRefundOrder(ctx, userID, nil, 1001, 1.0, 25.0, time.Now().Add(-24*time.Hour), "ref-main-1", "main refund")
	require.NoError(t, err)
	require.Zero(t, rev1)
	require.Empty(t, repo.reverseCalls)

	rev2, err := svc.ReverseCommissionForRefundOrderCumulative(ctx, userID, nil, 1002, 1.0, 1.0, 25.0, time.Now().Add(-24*time.Hour), "ref-main-2", "main refund cum")
	require.NoError(t, err)
	require.Zero(t, rev2)
	require.Zero(t, repo.cumReverseCalls)

	// 2. RecordRechargeRollup with orderSubsiteID == nil MUST NOT fall back to user's post-migration subsite.
	svc.RecordRechargeRollup(ctx, userID, nil, 100.0, time.Now())
	require.Empty(t, repo.hourlyDeltas)
	require.Empty(t, repo.dailyDeltas)

	// 3. Explicit subsite order (orderSubsiteID == &7) still reverses and records rollups normally.
	rev3, err := svc.ReverseCommissionForRefundOrderCumulative(ctx, userID, &subID, 1003, 1.0, 1.0, 12.5, time.Now().Add(-time.Hour), "ref-sub-1", "sub refund")
	require.NoError(t, err)
	require.InDelta(t, 12.5, rev3, 1e-9)
	require.Equal(t, 1, repo.cumReverseCalls)

	svc.RecordRechargeRollup(ctx, userID, &subID, 88.0, time.Now())
	require.Len(t, repo.hourlyDeltas, 1)
	require.Equal(t, subID, repo.hourlyDeltas[0].SubsiteID)
	require.Len(t, repo.dailyDeltas, 1)
}

func TestP0_4_MainSiteAffPolicyValidationAndRegistrationAutoBind(t *testing.T) {
	ctx := context.Background()
	subAutoID := int64(7)
	subKeepID := int64(8)
	subSuspID := int64(9)
	ownerAuto := int64(8299)
	ownerKeep := int64(8300)
	ownerSusp := int64(8301)

	base := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subAutoID: {ID: subAutoID, OwnerUserID: ownerAuto, Status: SubsiteStatusActive, MainSiteAffPolicy: SubsiteMainSiteAffPolicyAutoBindSubsite, SiteName: "Sub7"},
			subKeepID: {ID: subKeepID, OwnerUserID: ownerKeep, Status: SubsiteStatusActive, MainSiteAffPolicy: SubsiteMainSiteAffPolicyKeepMainSite, SiteName: "Sub8"},
			subSuspID: {ID: subSuspID, OwnerUserID: ownerSusp, Status: SubsiteStatusSuspended, MainSiteAffPolicy: SubsiteMainSiteAffPolicyAutoBindSubsite, SiteName: "Sub9"},
		},
		userSubsite: map[int64]*int64{},
	}
	subRepo := &mainHostCompatSubsiteRepo{
		wlSubsiteRepoStub: &wlSubsiteRepoStub{m3StubSubsiteRepo: base},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	// 1. AdminUpdateSubsiteConfig validates main_site_aff_policy.
	bad := "bogus_policy"
	_, err := subSvc.AdminUpdateSubsiteConfig(ctx, subKeepID, SubsiteAdminConfigUpdateInput{MainSiteAffPolicy: &bad})
	require.Error(t, err)
	good := SubsiteMainSiteAffPolicyAutoBindSubsite
	updated, err := subSvc.AdminUpdateSubsiteConfig(ctx, subKeepID, SubsiteAdminConfigUpdateInput{MainSiteAffPolicy: &good})
	require.NoError(t, err)
	require.Equal(t, SubsiteMainSiteAffPolicyAutoBindSubsite, updated.MainSiteAffPolicy)
	// Restore subKeepID to keep_main_site for registration tests below.
	keep := SubsiteMainSiteAffPolicyKeepMainSite
	_, err = subSvc.AdminUpdateSubsiteConfig(ctx, subKeepID, SubsiteAdminConfigUpdateInput{MainSiteAffPolicy: &keep})
	require.NoError(t, err)

	settingRepo := &subsiteEmailSettingRepo{
		values: map[string]string{
			SettingKeyRegistrationEnabled:  "true",
			SettingKeyEmailVerifyEnabled:   "false",
			SettingKeyAffiliateEnabled:     "true",
			SettingKeyDefaultSubscriptions: `[{"group_id":1,"validity_days":7}]`,
		},
	}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	affRepo := &mainHostCompatAffRepo{
		advAffiliateRepo: advAffiliateRepo{
			summaries: map[int64]*AffiliateSummary{
				ownerAuto: {UserID: ownerAuto, AffCode: "AUTO7777"},
				ownerKeep: {UserID: ownerKeep, AffCode: "KEEP8888"},
				ownerSusp: {UserID: ownerSusp, AffCode: "SUSP9999"},
			},
		},
		byCode: map[string]*AffiliateSummary{
			"AUTO7777": {UserID: ownerAuto, AffCode: "AUTO7777"},
			"KEEP8888": {UserID: ownerKeep, AffCode: "KEEP8888"},
			"SUSP9999": {UserID: ownerSusp, AffCode: "SUSP9999"},
		},
	}
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	affSvc.SetSubsiteService(subSvc)
	subSvc.SetAffiliateBinder(affSvc)

	userRepo := &mainHostCompatUserRepo{}
	defaultSubs := &mainHostCompatDefaultSubAssigner{}
	cfg := &config.Config{JWT: config.JWTConfig{Secret: "test-jwt-secret-for-unit-only", ExpireHour: 24}}
	authSvc := NewAuthService(nil, userRepo, nil, nil, cfg, settingSvc, nil, nil, nil, nil, nil, nil, nil)
	authSvc.SetSubsiteService(subSvc)
	authSvc.affiliateService = affSvc
	authSvc.defaultSubAssigner = defaultSubs

	// 2. Email registration with auto_bind_subsite binds user.SubsiteID & SubsiteBoundAt BEFORE default subscriptions.
	_, uAuto, err := authSvc.RegisterWithVerification(ctx, "new-auto@example.test", "StrongPass123!", "", "", "", "AUTO7777")
	require.NoError(t, err)
	require.NotNil(t, uAuto.SubsiteID)
	require.Equal(t, subAutoID, *uAuto.SubsiteID)
	require.NotNil(t, uAuto.SubsiteBoundAt)
	require.Equal(t, 0, defaultSubs.calls, "auto-bound subsite user must NOT receive main-site default subscriptions")
	require.Equal(t, []int64{subAutoID}, subRepo.dailyNewUsersCalls)
	require.Equal(t, ownerAuto, affRepo.bindings[uAuto.ID])

	// 3. Email registration with keep_main_site keeps user on main site and grants default subscriptions.
	_, uKeep, err := authSvc.RegisterWithVerification(ctx, "new-keep@example.test", "StrongPass123!", "", "", "", "KEEP8888")
	require.NoError(t, err)
	require.Nil(t, uKeep.SubsiteID)
	require.Nil(t, uKeep.SubsiteBoundAt)
	require.Equal(t, 1, defaultSubs.calls)
	require.Equal(t, ownerKeep, affRepo.bindings[uKeep.ID])

	// 4. Email registration with suspended subsite does NOT auto-bind.
	_, uSusp, err := authSvc.RegisterWithVerification(ctx, "new-susp@example.test", "StrongPass123!", "", "", "", "SUSP9999")
	require.NoError(t, err)
	require.Nil(t, uSusp.SubsiteID)
	require.Equal(t, 2, defaultSubs.calls)

	// 5. OAuth registration (createEmailOAuthUser) with lowercase auto_bind_subsite code binds BEFORE default subscriptions.
	uOAuth, err := authSvc.createEmailOAuthUser(ctx, "oauth-auto@example.test", "oauth-user", "github", "", "auto7777")
	require.NoError(t, err)
	require.NotNil(t, uOAuth.SubsiteID)
	require.Equal(t, subAutoID, *uOAuth.SubsiteID)
	require.NotNil(t, uOAuth.SubsiteBoundAt)
	require.Equal(t, 2, defaultSubs.calls, "OAuth auto-bound subsite user must NOT receive main-site default subscriptions")
	require.Equal(t, []int64{subAutoID, subAutoID}, subRepo.dailyNewUsersCalls)
	require.Equal(t, ownerAuto, affRepo.bindings[uOAuth.ID])

	// 6. When affiliate feature is disabled globally, auto_bind_subsite is NOT triggered.
	settingRepo.values[SettingKeyAffiliateEnabled] = "false"
	_, uAffOff, err := authSvc.RegisterWithVerification(ctx, "aff-off@example.test", "StrongPass123!", "", "", "", "AUTO7777")
	require.NoError(t, err)
	require.Nil(t, uAffOff.SubsiteID, "disabled affiliate feature must not auto-bind to subsite")
	require.Equal(t, 3, defaultSubs.calls)
	settingRepo.values[SettingKeyAffiliateEnabled] = "true"

	// 7. Single pre-registration decision: flipping policy to auto_bind_subsite AFTER assignSubscriptions
	//    must NOT trigger a second auto-bind post-registration.
	uPostDecision := &User{ID: 9001, Email: "late-flip@example.test"}
	require.False(t, authSvc.bindSubsitePostRegistrationWithAutoBound(ctx, uPostDecision, "AUTO7777", nil))
	require.Nil(t, uPostDecision.SubsiteID)

	// 8. FinalizeOAuthEmailAccount inside an active Ent tx passes txCtx through to BindUserSubsiteIfEmpty
	//    (no nested tx self-deadlock), skips main-site default subscriptions, and binds owner inviter.
	dsn := fmt.Sprintf("file:oauth_tx_autobind_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano())
	sqlDB, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = sqlDB.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	entClient := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(entsql.OpenDB(dialect.SQLite, sqlDB))))
	t.Cleanup(func() { _ = entClient.Close() })
	require.NoError(t, EnsureAuthIdentitySQLiteTables(ctx, sqlDB))

	entUser, err := entClient.User.Create().
		SetEmail("oauth-tx-auto@example.test").
		SetPasswordHash("test-only").
		Save(ctx)
	require.NoError(t, err)

	txAuthSvc := NewAuthService(entClient, userRepo, nil, nil, cfg, settingSvc, nil, nil, nil, nil, nil, nil, nil)
	txAuthSvc.SetSubsiteService(subSvc)
	txAuthSvc.affiliateService = affSvc
	txAuthSvc.defaultSubAssigner = defaultSubs

	tx, err := entClient.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)
	txUser := &User{ID: entUser.ID, Email: entUser.Email}
	err = txAuthSvc.FinalizeOAuthEmailAccount(txCtx, txUser, "", "github", "auto7777")
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	require.True(t, subRepo.lastBindTxPresent, "BindUserSubsiteIfEmpty must receive caller txCtx inside FinalizeOAuthEmailAccount")
	require.NotNil(t, txUser.SubsiteID)
	require.Equal(t, subAutoID, *txUser.SubsiteID)
	require.Equal(t, 3, defaultSubs.calls, "in-tx OAuth auto-bind must skip main-site default subscriptions")
	require.Equal(t, ownerAuto, affRepo.bindings[txUser.ID])
}

func TestP0_6_SelfOperatedGroupHostAllowed_MainHostAndSubsiteHostMatrix(t *testing.T) {
	ctx := context.Background()
	subActiveID := int64(7)
	subSuspID := int64(8)
	subClosedID := int64(9)
	otherSubID := int64(10)

	subRepo := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subActiveID: {ID: subActiveID, OwnerUserID: 1, Status: SubsiteStatusActive},
			subSuspID:   {ID: subSuspID, OwnerUserID: 2, Status: SubsiteStatusSuspended},
			subClosedID: {ID: subClosedID, OwnerUserID: 3, Status: SubsiteStatusClosed},
			otherSubID:  {ID: otherSubID, OwnerUserID: 4, Status: SubsiteStatusActive},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	apiKeySvc := &APIKeyService{subsiteService: subSvc}

	activeGroup := &Group{ID: 101, Status: StatusActive, SubsiteID: &subActiveID}
	suspGroup := &Group{ID: 102, Status: StatusActive, SubsiteID: &subSuspID}
	closedGroup := &Group{ID: 103, Status: StatusActive, SubsiteID: &subClosedID}

	userActive := &User{ID: 11, Status: StatusActive, SubsiteID: &subActiveID}
	userSusp := &User{ID: 12, Status: StatusActive, SubsiteID: &subSuspID}
	userClosed := &User{ID: 13, Status: StatusActive, SubsiteID: &subClosedID}
	userOther := &User{ID: 14, Status: StatusActive, SubsiteID: &otherSubID}
	userMain := &User{ID: 15, Status: StatusActive}

	// Main host (tenant == nil): active subsite user matches own self-operated group; suspended/closed/cross/main denied!
	require.True(t, subSvc.IsSelfOperatedGroupHostAllowed(ctx, userActive.SubsiteID, subActiveID))
	require.True(t, subSvc.IsGroupAllowedForSubsiteUser(ctx, userActive, activeGroup))
	require.True(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(ctx, &APIKey{User: userActive}, activeGroup))
	require.True(t, apiKeySvc.canUserBindGroup(ctx, userActive, activeGroup))

	require.False(t, subSvc.IsSelfOperatedGroupHostAllowed(ctx, userSusp.SubsiteID, subSuspID), "suspended subsite MUST NOT run self-operated groups on main host")
	require.False(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(ctx, &APIKey{User: userSusp}, suspGroup))
	require.False(t, subSvc.IsSelfOperatedGroupHostAllowed(ctx, userClosed.SubsiteID, subClosedID))
	require.False(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(ctx, &APIKey{User: userClosed}, closedGroup))
	require.False(t, subSvc.IsSelfOperatedGroupHostAllowed(ctx, userOther.SubsiteID, subActiveID))
	require.False(t, subSvc.IsSelfOperatedGroupHostAllowed(ctx, userMain.SubsiteID, subActiveID))

	// Active subsite host: matching tenant allowed; cross-subsite host strictly denied (fail-closed)!
	activeTenantCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: subActiveID, Status: SubsiteStatusActive, Domain: "sub7.example.test", DomainStatus: SubsiteDomainStatusActive})
	otherTenantCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: otherSubID, Status: SubsiteStatusActive, Domain: "sub10.example.test", DomainStatus: SubsiteDomainStatusActive})
	require.True(t, subSvc.IsSelfOperatedGroupHostAllowed(activeTenantCtx, userActive.SubsiteID, subActiveID))
	require.False(t, subSvc.IsSelfOperatedGroupHostAllowed(otherTenantCtx, userActive.SubsiteID, subActiveID))
	require.False(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(otherTenantCtx, &APIKey{User: userActive}, activeGroup))
}

func TestP0_6_PaymentReturnURLPreservesMainHostOrigin(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	subRepo := &wlSubsiteRepoStub{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 8299, Status: SubsiteStatusActive, SiteName: "Sub7"},
			},
		},
		primaryDomains: map[int64]string{subID: "sub7.example.test"},
		domainsByName: map[string]*SubsiteDomain{
			"sub7.example.test": {SubsiteID: subID, Domain: "sub7.example.test", Status: SubsiteDomainStatusActive},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	paySvc := &PaymentService{
		cfg:            &config.Config{Server: config.ServerConfig{FrontendURL: "https://main.example.test"}},
		subsiteService: subSvc,
	}
	subUser := &User{ID: 701, Role: RoleUser, SubsiteID: &subID}

	// Main host (reqTenant == nil) with SrcHost = main host preserves main-site return_url origin.
	u1, err := paySvc.canonicalizeOrderReturnURL(ctx, CreateOrderRequest{
		ReturnURL: "",
		SrcHost:   "main.example.test",
		SrcScheme: "https",
	}, subUser, nil)
	require.NoError(t, err)
	require.Equal(t, "https://main.example.test/payment/result", u1)

	u2, err := paySvc.canonicalizeOrderReturnURL(ctx, CreateOrderRequest{
		ReturnURL: "https://main.example.test/payment/result",
		SrcHost:   "main.example.test",
		SrcScheme: "https",
	}, subUser, nil)
	require.NoError(t, err)
	require.Equal(t, "https://main.example.test/payment/result", u2)

	// Active subsite host still defaults to https://sub7.example.test/payment/result.
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, Status: SubsiteStatusActive, Domain: "sub7.example.test", DomainStatus: SubsiteDomainStatusActive,
	})
	u3, err := paySvc.canonicalizeOrderReturnURL(subCtx, CreateOrderRequest{
		ReturnURL: "",
		SrcHost:   "sub7.example.test",
		SrcScheme: "https",
	}, subUser, nil)
	require.NoError(t, err)
	require.Equal(t, "https://sub7.example.test/payment/result", u3)

	// Active subsite host whose domain misses ResolveActiveTenantByDomain still falls back to
	// GetActiveTenantByID instead of being swallowed by the main-host SrcHost bypass.
	staleDomainSubCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, Status: SubsiteStatusActive, Domain: "stale.example.test", DomainStatus: SubsiteDomainStatusActive,
	})
	u4, err := paySvc.canonicalizeOrderReturnURL(staleDomainSubCtx, CreateOrderRequest{
		ReturnURL: "",
		SrcHost:   "stale.example.test",
		SrcScheme: "https",
	}, subUser, nil)
	require.NoError(t, err)
	require.Equal(t, "https://sub7.example.test/payment/result", u4)
}

type txAwareSubsiteIDStubRepo struct {
	*m3StubSubsiteRepo
	inTxSubsiteID map[int64]*int64
}

func (r *txAwareSubsiteIDStubRepo) GetUserSubsiteID(ctx context.Context, userID int64) (*int64, error) {
	if dbent.TxFromContext(ctx) != nil {
		if sid, ok := r.inTxSubsiteID[userID]; ok {
			return cloneInt64Pointer(sid), nil
		}
	}
	return r.m3StubSubsiteRepo.GetUserSubsiteID(ctx, userID)
}

func TestSubsiteService_GetUserSubsiteIDCached_TxBypassDoesNotPolluteSharedCache(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)

	dsn := fmt.Sprintf("file:tx_cache_bypass_%d?mode=memory&cache=shared&_fk=1", time.Now().UnixNano())
	sqlDB, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = sqlDB.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	entClient := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(entsql.OpenDB(dialect.SQLite, sqlDB))))
	t.Cleanup(func() { _ = entClient.Close() })
	require.NoError(t, EnsureAuthIdentitySQLiteTables(ctx, sqlDB))

	repo := &txAwareSubsiteIDStubRepo{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			userSubsite: map[int64]*int64{},
		},
		inTxSubsiteID: map[int64]*int64{
			501: &subID,
			502: &subID,
		},
	}
	subSvc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)

	// Prime shared negative cache (nil) for user 502 before transaction begins.
	pre, err := subSvc.GetUserSubsiteIDCached(ctx, 502)
	require.NoError(t, err)
	require.Nil(t, pre)
	_, hitBeforeTx := subSvc.getCachedUserSubsiteIDOnly(502)
	require.True(t, hitBeforeTx)

	tx, err := entClient.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)

	// 1. Inside tx, uncommitted positive binding for 501 is visible AND must NOT populate shared cache.
	got501, err := subSvc.GetUserSubsiteIDCached(txCtx, 501)
	require.NoError(t, err)
	require.NotNil(t, got501)
	require.Equal(t, subID, *got501)
	_, hit501 := subSvc.getCachedUserSubsiteIDOnly(501)
	require.False(t, hit501, "in-tx GetUserSubsiteIDCached must NEVER write uncommitted state into shared userSubsiteIDCache")

	// 2. Inside tx, stale pre-tx negative cache for 502 is bypassed so uncommitted binding is visible.
	got502, err := subSvc.GetUserSubsiteIDCached(txCtx, 502)
	require.NoError(t, err)
	require.NotNil(t, got502)
	require.Equal(t, subID, *got502)
	require.NoError(t, tx.Rollback())

	// 3. After rollback, non-tx read for 501 still sees committed nil (zero uncommitted cache leak).
	after501, err := subSvc.GetUserSubsiteIDCached(ctx, 501)
	require.NoError(t, err)
	require.Nil(t, after501)

	// 4. Simulate commit + post-commit invalidation for 502: stale negative cache is evicted and committed binding is seen.
	repo.userSubsite[502] = &subID
	subSvc.InvalidateUserSubsiteCache(502)
	after502, err := subSvc.GetUserSubsiteIDCached(ctx, 502)
	require.NoError(t, err)
	require.NotNil(t, after502)
	require.Equal(t, subID, *after502)
}
