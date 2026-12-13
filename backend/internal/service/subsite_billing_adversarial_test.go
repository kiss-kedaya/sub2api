//go:build unit

package service

import (
	"context"
	"math"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// --- Adversarial billing & attribution test stubs ---

type advLedgerRow struct {
	id        int64
	subsite   int64
	userID    int64
	spread    decimal.Decimal
	reversed  decimal.Decimal
	status    string
	createdAt time.Time
}

type advSubsiteRepo struct {
	SubsiteRepository
	mu                 sync.Mutex
	subsites           map[int64]*Subsite
	domains            map[string]*SubsiteDomain
	distGroups         []SubsiteDistributableGroup
	groupConfigs       map[int64][]SubsiteGroupConfig
	userRates          map[int64][]SubsiteUserGroupRate
	userSubsite        map[int64]*int64
	getUserSubsiteErr  error
	subUsers           map[int64]*SubsiteUserSummary
	wallets            map[int64]*SubsiteWallet
	ledger             []advLedgerRow
	earnedByUser       map[int64]decimal.Decimal
	creditCalls        []SubsiteCommissionCreditInput
	hourlyCalls        []SubsiteUsageDeltaInput
	dailyCalls         []SubsiteUsageDeltaInput
	reverseCalls       int
	transferToBalCalls int
	issueRedeemCalls   int
	transferSubCalls   int
	pgQueryCount       int
	forbidPGQuery      bool
}

func (r *advSubsiteRepo) checkPG(op string) {
	r.pgQueryCount++
	if r.forbidPGQuery {
		panic("unexpected PG query on zero-PG hot path: " + op)
	}
}

func (r *advSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("GetSubsiteByID")
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *advSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *advSubsiteRepo) GetLatestApplicationByUserID(_ context.Context, _ int64) (*SubsiteApplication, error) {
	return nil, ErrSubsiteApplicationNotFound
}

func (r *advSubsiteRepo) GetTenantByDomain(_ context.Context, domain string) (*SubsiteTenant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.domains[domain]
	if !ok {
		return nil, ErrSubsiteDomainNotFound
	}
	s, ok := r.subsites[d.SubsiteID]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	return s.ToTenant(d.Domain, d.Status), nil
}

func (r *advSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("ListGroupConfigsBySubsiteID")
	return append([]SubsiteGroupConfig(nil), r.groupConfigs[subsiteID]...), nil
}

func (r *advSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteUserGroupRate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("ListUserGroupRatesBySubsiteID")
	return append([]SubsiteUserGroupRate(nil), r.userRates[subsiteID]...), nil
}

func (r *advSubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("ListDistributableGroups")
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *advSubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("GetUserSubsiteID")
	if r.getUserSubsiteErr != nil {
		return nil, r.getUserSubsiteErr
	}
	return cloneInt64Pointer(r.userSubsite[userID]), nil
}

func (r *advSubsiteRepo) BindUserSubsiteIfEmpty(_ context.Context, userID, subsiteID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.userSubsite[userID]; ok && cur != nil {
		return false, nil
	}
	v := subsiteID
	r.userSubsite[userID] = &v
	return true, nil
}

func (r *advSubsiteRepo) IncrementDailyNewUsers(_ context.Context, _ int64, _ time.Time, _ int64) error {
	return nil
}

func (r *advSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.subUsers[userID]
	if !ok || u.SubsiteID != subsiteID {
		return nil, ErrSubsiteUserNotMember
	}
	cp := *u
	return &cp, nil
}

func (r *advSubsiteRepo) UpsertGroupConfig(_ context.Context, _ *SubsiteGroupConfig) error {
	return nil
}

func (r *advSubsiteRepo) UpsertUserGroupRate(_ context.Context, _ *SubsiteUserGroupRate) error {
	return nil
}

func (r *advSubsiteRepo) CreateSubsite(_ context.Context, sub *Subsite) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.subsites == nil {
		r.subsites = map[int64]*Subsite{}
	}
	sub.ID = int64(len(r.subsites) + 100)
	cp := *sub
	r.subsites[sub.ID] = &cp
	return nil
}

func (r *advSubsiteRepo) GetDomainByName(_ context.Context, normalizedDomain string) (*SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[normalizedDomain]; ok {
		cp := *d
		return &cp, nil
	}
	return nil, ErrSubsiteDomainNotFound
}

func (r *advSubsiteRepo) GetDomainByID(_ context.Context, id int64) (*SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.ID == id {
			cp := *d
			return &cp, nil
		}
	}
	return nil, ErrSubsiteDomainNotFound
}

func (r *advSubsiteRepo) UpdateDomainDNSVerified(_ context.Context, domainID int64, verifiedAt time.Time, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.ID == domainID {
			t := verifiedAt
			d.DNSVerifiedAt = &t
			d.Status = status
			return nil
		}
	}
	return ErrSubsiteDomainNotFound
}

func (r *advSubsiteRepo) UpdateDomainCertStatus(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.ID == domainID {
			d.CertStatus = certStatus
			d.CertLastError = lastError
			t := checkedAt
			d.CertCheckedAt = &t
			d.Status = status
			return nil
		}
	}
	return ErrSubsiteDomainNotFound
}

func (r *advSubsiteRepo) UpdateDomainCertStatusIfActive(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.ID == domainID {
			if d.Status != SubsiteDomainStatusActive {
				return false, nil
			}
			d.CertStatus = certStatus
			d.CertLastError = lastError
			t := checkedAt
			d.CertCheckedAt = &t
			return true, nil
		}
	}
	return false, nil
}

func (r *advSubsiteRepo) CountDomainsByStatus(_ context.Context, status string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int64
	for _, d := range r.domains {
		if d.Status == status {
			count++
		}
	}
	return count, nil
}

func (r *advSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID && d.Status == SubsiteDomainStatusActive && d.IsPrimary {
			return d.Domain, nil
		}
	}
	return "", ErrSubsiteDomainNotFound
}

func (r *advSubsiteRepo) SetPrimaryDomain(_ context.Context, subsiteID, domainID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID {
			d.IsPrimary = d.ID == domainID
		}
	}
	return nil
}

func (r *advSubsiteRepo) EnsureWallet(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.wallets[subsiteID]; ok {
		cp := *w
		return &cp, nil
	}
	w := &SubsiteWallet{SubsiteID: subsiteID}
	r.wallets[subsiteID] = w
	cp := *w
	return &cp, nil
}

func (r *advSubsiteRepo) GetWalletBySubsiteID(ctx context.Context, subsiteID int64) (*SubsiteWallet, error) {
	return r.EnsureWallet(ctx, subsiteID)
}

func (r *advSubsiteRepo) CreditFrozenCommissionAtomic(_ context.Context, input SubsiteCommissionCreditInput) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creditCalls = append(r.creditCalls, input)
	return true, nil
}

func (r *advSubsiteRepo) UpsertUsageHourlyDelta(_ context.Context, delta SubsiteUsageDeltaInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hourlyCalls = append(r.hourlyCalls, delta)
	return nil
}

func (r *advSubsiteRepo) UpsertUsageDailyDelta(_ context.Context, delta SubsiteUsageDeltaInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dailyCalls = append(r.dailyCalls, delta)
	return nil
}

func (r *advSubsiteRepo) SumUserEarnedSpreadSince(_ context.Context, _, userID int64, _ time.Time) (decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.earnedByUser[userID], nil
}

// Mirrors SQL in repository/subsite_repo.go verbatim:
//   - applies created_at >= since (when !since.IsZero()) to both frozen and thawed rows
//   - reverses user's frozen rows first, then thawed rows
//   - bounds total reversal by actual locked unreversed spread (reversedFromFrozen + reversedFromThawed)
//   - increments debt_balance strictly by reversedFromThawed (never maxReverse - deductFrozen)
func (r *advSubsiteRepo) ReverseCommissionForUserOrderAtomic(_ context.Context, subsiteID, userID, _ int64, maxReverse decimal.Decimal, since time.Time, _, _ string) (decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reverseCalls++
	remaining := maxReverse.Truncate(8)
	reversedFromFrozen := decimal.Zero
	for i := range r.ledger {
		row := &r.ledger[i]
		if row.subsite != subsiteID || row.userID != userID || row.status != SubsiteLedgerStatusFrozen {
			continue
		}
		if !since.IsZero() && !row.createdAt.IsZero() && row.createdAt.Before(since.UTC()) {
			continue
		}
		if remaining.LessThanOrEqual(decimal.Zero) {
			break
		}
		avail := row.spread.Sub(row.reversed)
		if avail.LessThanOrEqual(decimal.Zero) {
			continue
		}
		take := decimal.Min(avail, remaining)
		row.reversed = row.reversed.Add(take).Truncate(8)
		if row.reversed.GreaterThanOrEqual(row.spread) {
			row.status = SubsiteLedgerStatusReversed
		}
		reversedFromFrozen = reversedFromFrozen.Add(take)
		remaining = remaining.Sub(take)
	}
	reversedFromThawed := decimal.Zero
	if remaining.IsPositive() {
		for i := range r.ledger {
			row := &r.ledger[i]
			if row.subsite != subsiteID || row.userID != userID || row.status != SubsiteLedgerStatusThawed {
				continue
			}
			if !since.IsZero() && !row.createdAt.IsZero() && row.createdAt.Before(since.UTC()) {
				continue
			}
			if remaining.LessThanOrEqual(decimal.Zero) {
				break
			}
			avail := row.spread.Sub(row.reversed)
			if avail.LessThanOrEqual(decimal.Zero) {
				continue
			}
			take := decimal.Min(avail, remaining)
			row.reversed = row.reversed.Add(take).Truncate(8)
			reversedFromThawed = reversedFromThawed.Add(take)
			remaining = remaining.Sub(take)
		}
	}
	totalReversed := reversedFromFrozen.Add(reversedFromThawed).Truncate(8)
	if totalReversed.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}
	w := r.wallets[subsiteID]
	frozenDec := decimal.NewFromFloat(w.FrozenCommission).Truncate(8)
	deductFrozen := decimal.Min(frozenDec, reversedFromFrozen)
	w.FrozenCommission, _ = frozenDec.Sub(deductFrozen).Float64()
	w.DebtBalance, _ = decimal.NewFromFloat(w.DebtBalance).Add(reversedFromThawed).Truncate(8).Float64()
	return totalReversed, nil
}

func (r *advSubsiteRepo) TransferCommissionToOwnerBalanceAtomic(_ context.Context, _, _ int64, _ decimal.Decimal, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.transferToBalCalls++
	return nil
}

func (r *advSubsiteRepo) IssueSubsiteRedeemCodesAtomic(_ context.Context, _ SubsiteIssueRedeemCodesInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.issueRedeemCalls++
	return nil
}

func (r *advSubsiteRepo) TransferFromOwnerToSubUserAtomic(_ context.Context, _ SubsiteOwnerTransferInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.transferSubCalls++
	return nil
}

func (r *advSubsiteRepo) GetSubsiteUserInviteRate(_ context.Context, _, _ int64) (*SubsiteUserInviteRate, error) {
	return nil, nil
}

type advAffiliateRepo struct {
	AffiliateRepository
	mu          sync.Mutex
	summaries   map[int64]*AffiliateSummary
	accruedList []struct {
		inviter int64
		invitee int64
		amount  float64
	}
}

func (r *advAffiliateRepo) EnsureUserAffiliate(_ context.Context, userID int64) (*AffiliateSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.summaries[userID]; ok {
		cp := *s
		return &cp, nil
	}
	return &AffiliateSummary{UserID: userID}, nil
}

func (r *advAffiliateRepo) AccrueQuota(_ context.Context, inviterID, inviteeUserID int64, amount float64, _ int, _ *int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accruedList = append(r.accruedList, struct {
		inviter int64
		invitee int64
		amount  float64
	}{inviterID, inviteeUserID, amount})
	return true, nil
}

func (r *advAffiliateRepo) GetAccruedRebateFromInvitee(_ context.Context, _, _ int64) (float64, error) {
	return 0, nil
}

type advSettingRepo struct {
	SettingRepository
	values map[string]string
}

func (r *advSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

type advRedeemRepo struct {
	RedeemCodeRepository
	codes map[string]*RedeemCode
}

func (r *advRedeemRepo) GetByCode(_ context.Context, code string) (*RedeemCode, error) {
	if c, ok := r.codes[code]; ok {
		cp := *c
		return &cp, nil
	}
	return nil, ErrRedeemCodeNotFound
}

type advUserRepo struct {
	UserRepository
	users map[int64]*User
}

func (r *advUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

type advTurnstileVerifier struct {
	hostname string
	success  bool
}

func (v *advTurnstileVerifier) VerifyToken(_ context.Context, _, _, _ string) (*captcha.TurnstileVerifyResponse, error) {
	return &captcha.TurnstileVerifyResponse{Success: v.success, Hostname: v.hostname}, nil
}

// 1. Pricing Floor/Ceiling, Main-Site Bypass Prevention, Lifecycle Pricing & Zero-PG Snapshot
func TestAdversarialBilling_PricingFloorCeilingAndMainSiteBypassPrevention(t *testing.T) {
	subA := int64(10)
	subLow := int64(11)
	subHigh := int64(12)
	subSusp := int64(13)
	subClosed := int64(14)
	minRate := 1.5

	repo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subA:      {ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
			subLow:    {ID: subLow, OwnerUserID: 2, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
			subHigh:   {ID: subHigh, OwnerUserID: 3, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
			subSusp:   {ID: subSusp, OwnerUserID: 4, Status: SubsiteStatusSuspended, MaxMarkupRatio: 3.0},
			subClosed: {ID: subClosed, OwnerUserID: 5, Status: SubsiteStatusClosed, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 7, Name: "Claude", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &minRate},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subA:      {{SubsiteID: subA, GroupID: 7, Enabled: true, RateMultiplier: 2.4}},
			subLow:    {{SubsiteID: subLow, GroupID: 7, Enabled: true, RateMultiplier: 0.4}},  // < floor 1.5
			subHigh:   {{SubsiteID: subHigh, GroupID: 7, Enabled: true, RateMultiplier: 9.9}}, // > floor*3 = 4.5
			subSusp:   {{SubsiteID: subSusp, GroupID: 7, Enabled: true, RateMultiplier: 2.8}},
			subClosed: {{SubsiteID: subClosed, GroupID: 7, Enabled: true, RateMultiplier: 2.8}},
		},
		userRates: map[int64][]SubsiteUserGroupRate{
			subA: {
				{SubsiteID: subA, UserID: 1002, GroupID: 7, RateMultiplier: 0.1},  // L2 undercut floor -> clamp 1.5
				{SubsiteID: subA, UserID: 1003, GroupID: 7, RateMultiplier: 50.0}, // L2 exceed ceiling -> clamp 4.5
				{SubsiteID: subA, UserID: 1004, GroupID: 7, RateMultiplier: 3.3},  // Valid L2 override
			},
		},
		userSubsite: map[int64]*int64{
			1001: &subA,
			1002: &subA,
			1003: &subA,
			1004: &subA,
			1005: &subLow,
			1006: &subHigh,
			1007: &subSusp,
			1008: &subClosed,
		},
		subUsers: map[int64]*SubsiteUserSummary{
			1001: {ID: 1001, SubsiteID: subA, Status: StatusActive},
		},
	}

	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	resolver := newUserGroupRateResolver(nil, nil, 0, nil, "adversarial")
	resolver.SetSubsiteService(svc)

	// Main-site context (NO SubsiteTenant attached) — attacker logs in via main site to dodge markup!
	mainCtx := context.Background()
	group := &Group{ID: 7, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &minRate}

	// 1. Subsite A user calling API on main site MUST still be billed at Subsite A's 2.4x rate
	eff, floor, sid, eligible := svc.ResolveWithSubsiteSpread(mainCtx, &User{ID: 1001, SubsiteID: &subA}, group)
	require.NotNil(t, sid)
	require.Equal(t, subA, *sid)
	require.True(t, eligible)
	require.InDelta(t, 1.5, floor, 1e-9)
	require.InDelta(t, 2.4, eff, 1e-9)
	require.InDelta(t, 2.4, resolver.Resolve(mainCtx, 1001, 7, 1.0), 1e-9)

	// 2. L1 below floor clamps to floor (1.5); L1 above old floor*max_markup is NOT capped
	effLow, _, _, eligLow := svc.ResolveWithSubsiteSpread(mainCtx, &User{ID: 1005, SubsiteID: &subLow}, group)
	require.InDelta(t, 1.5, effLow, 1e-9)
	require.False(t, eligLow)
	effHigh, _, _, eligHigh := svc.ResolveWithSubsiteSpread(mainCtx, &User{ID: 1006, SubsiteID: &subHigh}, group)
	require.InDelta(t, 9.9, effHigh, 1e-9)
	require.True(t, eligHigh)

	// 3. L2 per-user overrides cannot undercut floor, and have no upper markup cap
	effL2Low, _, _, _ := svc.ResolveWithSubsiteSpread(mainCtx, &User{ID: 1002, SubsiteID: &subA}, group)
	require.InDelta(t, 1.5, effL2Low, 1e-9)
	effL2High, _, _, _ := svc.ResolveWithSubsiteSpread(mainCtx, &User{ID: 1003, SubsiteID: &subA}, group)
	require.InDelta(t, 50.0, effL2High, 1e-9)
	effL2Valid, _, _, _ := svc.ResolveWithSubsiteSpread(mainCtx, &User{ID: 1004, SubsiteID: &subA}, group)
	require.InDelta(t, 3.3, effL2Valid, 1e-9)

	// Write-time validation rejects below floor, while allowing rates above old floor*max_markup for both L1 and L2
	_, err := consoleSvc.UpdateOwnerGroup(mainCtx, repo.subsites[subA], 7, SubsiteOwnerGroupUpdateInput{Enabled: true, RateMultiplier: 1.49})
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)
	updatedHigh, err := consoleSvc.UpdateOwnerGroup(mainCtx, repo.subsites[subA], 7, SubsiteOwnerGroupUpdateInput{Enabled: true, RateMultiplier: 12.5})
	require.NoError(t, err)
	require.InDelta(t, 12.5, updatedHigh.RateMultiplier, 1e-9)
	require.Zero(t, updatedHigh.MaxRateMultiplier)
	_, err = consoleSvc.SetOwnerUserGroupRate(mainCtx, repo.subsites[subA], 1001, 7, 1.49)
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)
	userRateHigh, err := consoleSvc.SetOwnerUserGroupRate(mainCtx, repo.subsites[subA], 1001, 7, 25.0)
	require.NoError(t, err)
	require.InDelta(t, 25.0, userRateHigh.RateMultiplier, 1e-9)

	// NaN / Inf / negative inputs clamp safely to floor
	require.InDelta(t, 1.5, ComputeSubsiteEffectiveRate(1.5, math.NaN(), 3.0), 1e-9)
	require.InDelta(t, 1.5, ComputeSubsiteEffectiveRate(1.5, math.Inf(1), 3.0), 1e-9)
	require.InDelta(t, 1.5, ComputeSubsiteEffectiveRate(1.5, -5.0, 3.0), 1e-9)

	// 4. Suspended subsite charges floor (1.5) with spread = 0 (no commission credited)
	effSusp, floorSusp, _, eligSusp := svc.ResolveWithSubsiteSpread(mainCtx, &User{ID: 1007, SubsiteID: &subSusp}, group)
	require.InDelta(t, 1.5, effSusp, 1e-9)
	require.InDelta(t, 1.5, floorSusp, 1e-9)
	require.False(t, eligSusp)
	gid := int64(7)
	require.NoError(t, svc.SettleConsumptionSpread(mainCtx, SubsiteSpreadSettlementInput{
		User: &User{ID: 1007, SubsiteID: &subSusp}, Group: group, GroupID: &gid,
		SourceRefID: "susp-req-1", BaseCostUSD: 1.0, BilledAmountUSD: 1.5, Tokens: 100,
	}))
	require.Empty(t, repo.creditCalls, "suspended subsite MUST NOT accrue spread commission")

	// 5. Closed subsite falls back to main standard rate (1.0) with spread = 0 and skips rollups
	effClosed, _, _, eligClosed := svc.ResolveWithSubsiteSpread(mainCtx, &User{ID: 1008, SubsiteID: &subClosed}, group)
	require.InDelta(t, 1.0, effClosed, 1e-9)
	require.False(t, eligClosed)
	hourlyBefore := len(repo.hourlyCalls)
	require.NoError(t, svc.SettleConsumptionSpread(mainCtx, SubsiteSpreadSettlementInput{
		User: &User{ID: 1008, SubsiteID: &subClosed}, Group: group, GroupID: &gid,
		SourceRefID: "closed-req-1", BaseCostUSD: 1.0, BilledAmountUSD: 1.0, Tokens: 100,
	}))
	require.Empty(t, repo.creditCalls)
	require.Equal(t, hourlyBefore, len(repo.hourlyCalls), "closed subsite MUST NOT write usage rollups")

	// 6. ResolveSnapshotOnly executes strictly ZERO PG calls (cold AND warm)
	svc.InvalidateLocalCaches()
	repo.pgQueryCount = 0
	repo.forbidPGQuery = true
	require.InDelta(t, 1.0, resolver.ResolveSnapshotOnly(1001, 7, 1.0), 1e-9)
	require.Equal(t, 0, repo.pgQueryCount)

	// Warm once via non-hot-path Resolve, then forbid PG again
	repo.forbidPGQuery = false
	require.InDelta(t, 2.4, resolver.Resolve(mainCtx, 1001, 7, 1.0), 1e-9)
	queriesAfterWarm := repo.pgQueryCount
	repo.forbidPGQuery = true
	require.InDelta(t, 2.4, resolver.ResolveSnapshotOnly(1001, 7, 1.0), 1e-9)
	require.Equal(t, queriesAfterWarm, repo.pgQueryCount, "ResolveSnapshotOnly MUST execute 0 PG queries")
}

// 2. Anti-Arbitrage & Decimal Spread Precision
func TestAdversarialBilling_AntiArbitrageAndSpreadPrecision(t *testing.T) {
	// A. Decimal Truncate(8) conservation & non-negative invariants across tiny/fractional/huge amounts
	cases := []struct {
		billed, base, eff, floor float64
		eligible                 bool
	}{
		{0.00000001, 0.000000005, 2.0, 1.0, true},
		{0.00000003, 0.00000001, 3.0, 1.0, true},
		{0.00000009, 0.00000003, 2.77777777, 1.33333333, true},
		{1.0 / 3.0, 0.1, 2.99999999, 1.11111111, true},
		{999999.99999999, 333333.33333333, 3.0, 1.0, true},
		{12.34567891, 5.0, 1.5, 1.5, true},  // eff == floor -> spread 0
		{12.34567891, 5.0, 1.2, 1.5, true},  // eff < floor -> spread 0 (never negative)
		{12.34567891, 5.0, 2.5, 1.5, false}, // ineligible -> spread 0
		{0, 0, 2.0, 1.0, true},
		{-5.0, -2.5, 2.0, 1.0, true},
		{math.NaN(), 1.0, 2.0, 1.0, true},
		{math.Inf(1), 1.0, 2.0, 1.0, true},
	}
	for _, tc := range cases {
		billed, platformCost, spread := ComputeSubsiteSpreadDecimal(tc.billed, tc.base, tc.eff, tc.floor, tc.eligible)
		require.False(t, billed.IsNegative(), "billed negative for %+v", tc)
		require.False(t, platformCost.IsNegative(), "platformCost negative for %+v", tc)
		require.False(t, spread.IsNegative(), "spread negative for %+v", tc)
		require.True(t, platformCost.LessThanOrEqual(billed), "platformCost > billed for %+v", tc)
		require.True(t, platformCost.Add(spread).Equal(billed),
			"money conservation violated: platform(%s)+spread(%s) != billed(%s)", platformCost, spread, billed)
	}

	// B. Anti-arbitrage via real AffiliateService.AccrueInviteRebateForOrder
	subSpreadOnly := int64(40)
	subHybrid := int64(41)
	subClosed := int64(42)
	subHybridDisabled := int64(43)
	falseVal := false
	ownerID := int64(1)
	inviterID := int64(2)
	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subSpreadOnly:     {ID: subSpreadOnly, OwnerUserID: ownerID, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeSpreadOnly},
			subHybrid:         {ID: subHybrid, OwnerUserID: ownerID, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeHybrid},
			subClosed:         {ID: subClosed, OwnerUserID: ownerID, Status: SubsiteStatusClosed, RebateMode: SubsiteRebateModeSpreadOnly},
			subHybridDisabled: {ID: subHybridDisabled, OwnerUserID: ownerID, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeHybrid, InviteRebateEnabled: &falseVal},
		},
		userSubsite: map[int64]*int64{
			700: &subSpreadOnly,
			701: &subHybrid,
			702: &subClosed,
			703: nil,
			704: &subHybrid,
			705: &subSpreadOnly,
			706: &subHybridDisabled,
			707: &subHybridDisabled,
		},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	affRepo := &advAffiliateRepo{
		summaries: map[int64]*AffiliateSummary{
			ownerID:   {UserID: ownerID},
			inviterID: {UserID: inviterID},
			700:       {UserID: 700, InviterID: &inviterID},
			701:       {UserID: 701, InviterID: &inviterID},
			702:       {UserID: 702, InviterID: &inviterID},
			703:       {UserID: 703, InviterID: &inviterID},
			704:       {UserID: 704, InviterID: &ownerID},   // direct owner invitee on hybrid -> allowed (platform-funded rebate)
			705:       {UserID: 705, InviterID: &ownerID},   // direct owner invitee on admin-locked spread_only -> suppressed
			706:       {UserID: 706, InviterID: &inviterID}, // downstream inviter on owner-disabled hybrid -> suppressed
			707:       {UserID: 707, InviterID: &ownerID},   // direct owner invitee on owner-disabled hybrid -> allowed (platform baseline)
		},
	}
	settingSvc := NewSettingService(&advSettingRepo{
		values: map[string]string{
			SettingKeyAffiliateEnabled:           "true",
			SettingKeyAffiliateRebateRate:        "10",
			SettingKeyAffiliateRebateFreezeHours: "0",
		},
	}, &config.Config{})
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	affSvc.SetSubsiteService(subSvc)
	ctx := context.Background()

	// spread_only (admin-locked) -> rebate suppressed for both downstream and owner
	rebate, err := affSvc.AccrueInviteRebateForOrder(ctx, 700, 100.0, nil)
	require.NoError(t, err)
	require.Zero(t, rebate)
	rebate, err = affSvc.AccrueInviteRebateForOrder(ctx, 705, 100.0, nil)
	require.NoError(t, err)
	require.Zero(t, rebate)
	require.Empty(t, affRepo.accruedList, "spread_only subsite user MUST NOT accrue recharge affiliate rebate")

	// hybrid with non-owner inviter -> rebate allowed (10% of 100 = 10)
	rebate, err = affSvc.AccrueInviteRebateForOrder(ctx, 701, 100.0, nil)
	require.NoError(t, err)
	require.InDelta(t, 10.0, rebate, 1e-9)
	require.Len(t, affRepo.accruedList, 1)

	// hybrid with subsite owner as inviter -> allowed to earn platform-funded recharge rebate alongside spread
	rebate, err = affSvc.AccrueInviteRebateForOrder(ctx, 704, 100.0, nil)
	require.NoError(t, err)
	require.InDelta(t, 10.0, rebate, 1e-9)
	require.Len(t, affRepo.accruedList, 2, "hybrid subsite owner should accrue platform invite rebate on direct invitees")

	// hybrid with invite_rebate_enabled=false -> downstream suppressed, owner still earns platform baseline
	rebate, err = affSvc.AccrueInviteRebateForOrder(ctx, 706, 100.0, nil)
	require.NoError(t, err)
	require.Zero(t, rebate)
	require.Len(t, affRepo.accruedList, 2)
	rebate, err = affSvc.AccrueInviteRebateForOrder(ctx, 707, 100.0, nil)
	require.NoError(t, err)
	require.InDelta(t, 10.0, rebate, 1e-9)
	require.Len(t, affRepo.accruedList, 3)

	// closed subsite -> falls back to main affiliate rules (allowed)
	rebate, err = affSvc.AccrueInviteRebateForOrder(ctx, 702, 100.0, nil)
	require.NoError(t, err)
	require.InDelta(t, 10.0, rebate, 1e-9)

	// main-site user -> allowed
	rebate, err = affSvc.AccrueInviteRebateForOrder(ctx, 703, 100.0, nil)
	require.NoError(t, err)
	require.InDelta(t, 10.0, rebate, 1e-9)
}

// 3. Wash-Trading Refund Reversal & Debt Guard
func TestAdversarialBilling_WashTradingRefundReversalAndDebtGuard(t *testing.T) {
	ctx := context.Background()
	subID := int64(50)
	ownerID := int64(500)
	userA := int64(501)
	userB := int64(502)

	now := time.Now().UTC()
	orderTime := now.Add(-time.Hour)
	repo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, DailyTransferLimit: 1000},
		},
		wallets: map[int64]*SubsiteWallet{
			// Wallet holds User A's $50 frozen + User B's $4 frozen + User B's pre-order $20 frozen = $74 frozen; $100 available; $0 debt
			subID: {SubsiteID: subID, FrozenCommission: 74.0, AvailableCommission: 100.0, DebtBalance: 0},
		},
		ledger: []advLedgerRow{
			{id: 1, subsite: subID, userID: userA, spread: decimal.NewFromInt(50), status: SubsiteLedgerStatusFrozen, createdAt: now.Add(-30 * time.Minute)},
			{id: 2, subsite: subID, userID: userB, spread: decimal.NewFromInt(20), status: SubsiteLedgerStatusFrozen, createdAt: orderTime.Add(-2 * time.Hour)}, // pre-order: MUST NOT be reversed!
			{id: 3, subsite: subID, userID: userB, spread: decimal.NewFromInt(4), status: SubsiteLedgerStatusFrozen, createdAt: orderTime.Add(10 * time.Minute)},
			{id: 4, subsite: subID, userID: userB, spread: decimal.NewFromInt(6), status: SubsiteLedgerStatusThawed, createdAt: orderTime.Add(20 * time.Minute)},
		},
		earnedByUser: map[int64]decimal.Decimal{
			userA: decimal.NewFromInt(50),
			userB: decimal.NewFromInt(10), // $4 still frozen + $6 already thawed/withdrawn since orderTime
		},
		subUsers: map[int64]*SubsiteUserSummary{
			userA: {ID: userA, SubsiteID: subID, Status: StatusActive},
			userB: {ID: userB, SubsiteID: subID, Status: StatusActive},
		},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// A. Unspent order refund (earned spread == 0) generates ZERO phantom debt
	userUnspent := int64(503)
	repo.earnedByUser[userUnspent] = decimal.Zero
	rev0, err := subSvc.ReverseCommissionForRefundOrder(ctx, userUnspent, &subID, 9001, 1.0, 200.0, orderTime, "ref-unspent", "unspent")
	require.NoError(t, err)
	require.Zero(t, rev0)
	require.Equal(t, 0, repo.reverseCalls)
	require.Zero(t, repo.wallets[subID].DebtBalance)

	// B. User B refunds 100% of $100 order after earning $10 spread ($4 frozen + $6 already thawed since orderTime):
	//    User A's $50 frozen & User B's pre-order $20 frozen MUST stay intact; User B's $4 frozen is reversed; $6 thawed enters debt_balance!
	revB, err := subSvc.ReverseCommissionForRefundOrder(ctx, userB, &subID, 9002, 1.0, 100.0, orderTime, "ref-userb", "wash-trade")
	require.NoError(t, err)
	require.InDelta(t, 10.0, revB, 1e-9)
	require.Equal(t, SubsiteLedgerStatusFrozen, repo.ledger[0].status, "User A frozen row MUST NOT be touched")
	require.True(t, repo.ledger[0].reversed.IsZero(), "User A frozen amount MUST NOT be reversed")
	require.Equal(t, SubsiteLedgerStatusFrozen, repo.ledger[1].status, "Pre-order ledger row before since MUST NOT be touched")
	require.True(t, repo.ledger[1].reversed.IsZero(), "Pre-order ledger row before since MUST NOT be reversed")
	require.Equal(t, SubsiteLedgerStatusReversed, repo.ledger[2].status, "User B post-order frozen row reversed")
	require.True(t, repo.ledger[3].reversed.Equal(decimal.NewFromInt(6)), "User B post-order thawed row marked reversed")
	require.InDelta(t, 70.0, repo.wallets[subID].FrozenCommission, 1e-9, "User A ($50) + User B pre-order ($20) frozen MUST stay untouched")
	require.InDelta(t, 6.0, repo.wallets[subID].DebtBalance, 1e-9, "thawed reversal ($6) MUST enter debt_balance")

	// B2. Concurrent second refund on a different order for User B after all post-order rows were already consumed
	//     (simulating stale pre-lock earnedByUser=$10): MUST reverse $0 and MUST NOT double-charge debt_balance!
	revConcurrent, err := subSvc.ReverseCommissionForRefundOrder(ctx, userB, &subID, 9003, 1.0, 100.0, orderTime, "ref-userb-order2", "concurrent-order")
	require.NoError(t, err)
	require.Zero(t, revConcurrent, "concurrent refund after rows consumed MUST reverse $0")
	require.InDelta(t, 6.0, repo.wallets[subID].DebtBalance, 1e-9, "concurrent refund MUST NEVER double-charge debt_balance")

	// C. Debt Guard (debt_balance = $6 > 0): ALL 3 commission spend paths MUST be rejected with SUBSITE_DEBT_OUTSTANDING!
	sub := repo.subsites[subID]
	amt := 10.0
	_, err = consoleSvc.TransferCommissionToOwnerBalance(ctx, sub, &amt)
	require.Error(t, err)
	require.Contains(t, err.Error(), "debt")
	require.Equal(t, 0, repo.transferToBalCalls)

	_, err = consoleSvc.IssueOwnerRedeemCodes(ctx, sub, 5.0, 2, "commission", "debt-bypass", 30)
	require.Error(t, err)
	require.Contains(t, err.Error(), "debt")
	require.Equal(t, 0, repo.issueRedeemCalls)

	_, err = consoleSvc.TransferOwnerToSubUser(ctx, sub, userA, 5.0, "commission", "debt-bypass")
	require.Error(t, err)
	require.Contains(t, err.Error(), "debt")
	require.Equal(t, 0, repo.transferSubCalls)

	// Balance-funded transfer (owner's own cash balance, NOT commission) is NOT blocked by commission debt
	_, err = consoleSvc.TransferOwnerToSubUser(ctx, sub, userA, 5.0, "balance", "cash-ok")
	require.NoError(t, err)
	require.Equal(t, 1, repo.transferSubCalls)
}

// 4. Subsite Redeem Code Isolation & Zero Status Oracle
func TestAdversarialBilling_RedeemCodeIsolationAndNoStatusOracle(t *testing.T) {
	ctx := context.Background()
	subA := int64(60)
	subB := int64(61)
	past := time.Now().UTC().Add(-24 * time.Hour)
	future := time.Now().UTC().Add(24 * time.Hour)

	redeemRepo := &advRedeemRepo{
		codes: map[string]*RedeemCode{
			"SUB-A-UNUSED":  {ID: 1, Code: "SUB-A-UNUSED", Type: RedeemTypeBalance, Value: 10, Status: StatusUnused, SubsiteID: &subA, ExpiresAt: &future},
			"SUB-A-USED":    {ID: 2, Code: "SUB-A-USED", Type: RedeemTypeBalance, Value: 10, Status: StatusUsed, SubsiteID: &subA},
			"SUB-A-EXPIRED": {ID: 3, Code: "SUB-A-EXPIRED", Type: RedeemTypeBalance, Value: 10, Status: StatusUnused, SubsiteID: &subA, ExpiresAt: &past},
		},
	}
	userRepo := &advUserRepo{
		users: map[int64]*User{
			800: {ID: 800, SubsiteID: nil},   // Main-site user
			801: {ID: 801, SubsiteID: &subB}, // Subsite B user
			802: {ID: 802, SubsiteID: &subA}, // Subsite A legitimate user
		},
	}
	svc := NewRedeemService(redeemRepo, userRepo, nil, nil, nil, nil, nil, nil)

	// Main-site user & Subsite B user probing unused/used/expired Subsite A codes MUST ALWAYS receive
	// identical 403 REDEEM_CODE_SUBSITE_MISMATCH (zero status oracle leak!).
	for _, attackerID := range []int64{800, 801} {
		for _, code := range []string{"SUB-A-UNUSED", "SUB-A-USED", "SUB-A-EXPIRED"} {
			_, err := svc.Redeem(ctx, attackerID, code)
			require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch,
				"attacker %d probing %s MUST get ErrRedeemCodeSubsiteMismatch without status oracle", attackerID, code)
		}
	}

	// Legitimate Subsite A member passes isolation gate and observes true status
	_, err := svc.Redeem(ctx, 802, "SUB-A-USED")
	require.ErrorIs(t, err, ErrRedeemCodeUsed)
	_, err = svc.Redeem(ctx, 802, "SUB-A-EXPIRED")
	require.ErrorIs(t, err, ErrRedeemCodeExpired)
}

// 5. Attribution Hijacking & Turnstile Hostname Enforcement
func TestAdversarialBilling_AttributionHijackingAndTurnstileHostname(t *testing.T) {
	ctx := context.Background()
	subA := int64(70)
	subB := int64(71)
	subSusp := int64(72)

	repo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subA:    {ID: subA, OwnerUserID: 700, Status: SubsiteStatusActive, SiteName: "SubA"},
			subB:    {ID: subB, OwnerUserID: 701, Status: SubsiteStatusActive, SiteName: "SubB"},
			subSusp: {ID: subSusp, OwnerUserID: 702, Status: SubsiteStatusSuspended, SiteName: "SubSusp"},
		},
		domains: map[string]*SubsiteDomain{
			"sub-a.example.test":      {ID: 1, SubsiteID: subA, Domain: "sub-a.example.test", Status: SubsiteDomainStatusActive},
			"unverified.example.test": {ID: 2, SubsiteID: subA, Domain: "unverified.example.test", Status: SubsiteDomainStatusPendingDNS},
			"susp.example.test":       {ID: 3, SubsiteID: subSusp, Domain: "susp.example.test", Status: SubsiteDomainStatusActive},
		},
		userSubsite: map[int64]*int64{
			901: &subB,
		},
	}
	cfg := &config.Config{Server: config.ServerConfig{FrontendURL: "https://main.example.test"}}
	subSvc := NewSubsiteService(repo, cfg, nil, nil, nil, nil)

	// A. Existing main-site user paying on Subsite A domain -> resolvePaymentOrderSubsiteID MUST return nil
	subACtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subA, OwnerUserID: 700, Status: SubsiteStatusActive, Domain: "sub-a.example.test", DomainStatus: SubsiteDomainStatusActive,
	})
	mainUser := &User{ID: 900, SubsiteID: nil}
	require.Nil(t, resolvePaymentOrderSubsiteID(subACtx, mainUser), "main-site user order MUST NEVER be hijacked to Subsite A")

	// Existing Subsite B user paying on Subsite A domain -> retains Subsite B, never hijacked to Subsite A
	subBUser := &User{ID: 901, SubsiteID: &subB}
	gotOrderSub := resolvePaymentOrderSubsiteID(subACtx, subBUser)
	require.NotNil(t, gotOrderSub)
	require.Equal(t, subB, *gotOrderSub)

	// BindUserToSubsiteIfEmpty cannot poach Subsite B user to Subsite A or self-bind owner
	bound, err := subSvc.BindUserToSubsiteIfEmpty(ctx, 901, subA)
	require.NoError(t, err)
	require.False(t, bound)
	require.Equal(t, subB, *repo.userSubsite[901])

	boundSelf, err := subSvc.BindUserToSubsiteIfEmpty(ctx, 700, subA)
	require.NoError(t, err)
	require.False(t, boundSelf)

	// B. Full TurnstileService.VerifyTokenWithSecret hostname enforcement
	settingSvc := NewSettingService(nil, cfg)
	verifier := &advTurnstileVerifier{success: true}
	turnstileSvc := NewTurnstileService(settingSvc, verifier)
	turnstileSvc.SetSubsiteDomainChecker(subSvc)

	// Main-site context accepts main.example.test ONLY; active subsite domains MUST be rejected on main site!
	verifier.hostname = "main.example.test"
	require.NoError(t, turnstileSvc.VerifyTokenWithSecret(ctx, "secret-key", "valid-tok", "198.51.100.1"))
	for _, subHostOnMain := range []string{"sub-a.example.test", "SUB-A.EXAMPLE.TEST."} {
		verifier.hostname = subHostOnMain
		require.ErrorIs(t, turnstileSvc.VerifyTokenWithSecret(ctx, "secret-key", "valid-tok", "198.51.100.1"), captcha.ErrTurnstileVerificationFailed,
			"main-site Turnstile check MUST reject token solved on active subsite %q", subHostOnMain)
	}

	// Subsite A tenant context accepts sub-a.example.test (including uppercase & trailing dot)
	for _, allowedSubHost := range []string{"sub-a.example.test", "SUB-A.EXAMPLE.TEST."} {
		verifier.hostname = allowedSubHost
		require.NoError(t, turnstileSvc.VerifyTokenWithSecret(subACtx, "secret-key", "valid-tok", "198.51.100.1"),
			"expected Turnstile hostname %q to be accepted under subsite A context", allowedSubHost)
	}

	// Hostile, unverified, suspended, and control-char hostnames -> rejected
	for _, badHost := range []string{
		"evil.example.test",
		"susp.example.test",
		"unverified.example.test",
		"sub-a.example.test\r\n",
		"sub-a.example.test\\evil.test",
		"evil.sub-a.example.test",
	} {
		verifier.hostname = badHost
		err := turnstileSvc.VerifyTokenWithSecret(ctx, "secret-key", "valid-tok", "198.51.100.1")
		require.ErrorIs(t, err, captcha.ErrTurnstileVerificationFailed,
			"hostile/inactive Turnstile hostname %q MUST be rejected", badHost)
	}
}

// 6. P0-1 A, B, C: Triple Spread Billing Vulnerability Regression Suite
func TestAdversarialBilling_P0_1_TripleSpreadVulnerabilityRegressions(t *testing.T) {
	ctx := context.Background()

	t.Run("A_batch_image_applies_subsite_markup_and_blocks_independent_image_rate_free_money", func(t *testing.T) {
		subID := int64(81)
		groupID := int64(7)
		userID := int64(11)
		subRepo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 800, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
			},
			distGroups: []SubsiteDistributableGroup{
				{ID: groupID, RateMultiplier: 1.0, SubsiteDistributable: true},
			},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				subID: {{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 1.5}},
			},
			userSubsite: map[int64]*int64{userID: &subID},
		}
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

		// A1: ImageRateIndependent=false -> subsite 1.5x markup applied at submit AND frozen!
		svc, repo, _, _, _ := newTestBatchImagePublicService(true)
		svc.SubsiteService = subSvc
		svc.GroupRepo = &publicBatchImageGroupRepo{groups: map[int64]*Group{
			groupID: {
				ID:                           groupID,
				Platform:                     PlatformGemini,
				RateMultiplier:               1.0,
				SubsiteDistributable:         true,
				AllowImageGeneration:         true,
				AllowBatchImageGeneration:    true,
				ImageRateIndependent:         false,
				BatchImageDiscountMultiplier: 0.5,
				BatchImageHoldMultiplier:     0.6,
			},
		}}
		got, err := svc.Submit(ctx, BatchImageOwner{UserID: userID, APIKeyID: 22, GroupID: &groupID}, validBatchImageSubmitRequest(), "")
		require.NoError(t, err)
		job := repo.jobs[got.ID]
		require.InDelta(t, 1.5, job.GroupRateMultiplier, 1e-9, "subsite markup 1.5x MUST apply to batch image job")
		require.NotNil(t, job.SubsiteFloorRate)
		require.InDelta(t, 1.0, *job.SubsiteFloorRate, 1e-9)
		require.NotNil(t, job.SubsiteSpreadEligible)
		require.True(t, *job.SubsiteSpreadEligible)

		// Owner bumps markup to 3.0x mid-flight BEFORE worker settles!
		subRepo.groupConfigs[subID] = []SubsiteGroupConfig{{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 3.0}}
		subSvc.InvalidateCaches(ctx)

		// Settle 2 succeeded images (unit=0.25, groupMult=1.5, discount=0.5 => billableUnit=0.1875 => actualCost=0.375)
		job.Status = BatchImageJobStatusSettling
		job.SuccessCount = 2
		job.FailCount = 0
		settlementSvc := &BatchImageSettlementService{
			Repo:           repo,
			BillingRepo:    &fakeBatchImageBillingRepo{},
			Pricing:        svc.Pricing,
			SubsiteService: subSvc,
		}
		res, err := settlementSvc.Settle(ctx, job.BatchID)
		require.NoError(t, err)
		require.InDelta(t, 0.375, res.ActualCost, 1e-9)
		require.Len(t, subRepo.creditCalls, 1)
		// Frozen rate 1.5 / floor 1.0 => platformCost = 0.375 * (1.0/1.5) = 0.25, spread = 0.125 (NOT 0.25 from live 3.0x!)
		require.Equal(t, "0.25000000", subRepo.creditCalls[0].PlatformCost.StringFixed(8))
		require.Equal(t, "0.12500000", subRepo.creditCalls[0].SpreadAmount.StringFixed(8))

		// A2: ImageRateIndependent=true (0.8x) -> bypasses group/subsite markup => SubsiteSpreadEligible=false => 0 spread!
		subRepo.creditCalls = nil
		svcIndep, repoIndep, _, _, _ := newTestBatchImagePublicService(true)
		svcIndep.SubsiteService = subSvc
		svcIndep.GroupRepo = &publicBatchImageGroupRepo{groups: map[int64]*Group{
			groupID: {
				ID:                           groupID,
				Platform:                     PlatformGemini,
				RateMultiplier:               1.0,
				SubsiteDistributable:         true,
				AllowImageGeneration:         true,
				AllowBatchImageGeneration:    true,
				ImageRateIndependent:         true,
				ImageRateMultiplier:          0.8,
				BatchImageDiscountMultiplier: 0.5,
				BatchImageHoldMultiplier:     0.6,
			},
		}}
		got2, err := svcIndep.Submit(ctx, BatchImageOwner{UserID: userID, APIKeyID: 22, GroupID: &groupID}, validBatchImageSubmitRequest(), "")
		require.NoError(t, err)
		job2 := repoIndep.jobs[got2.ID]
		require.InDelta(t, 0.8, job2.GroupRateMultiplier, 1e-9)
		require.NotNil(t, job2.SubsiteSpreadEligible)
		require.False(t, *job2.SubsiteSpreadEligible, "independent image rate MUST freeze SubsiteSpreadEligible=false")

		job2.Status = BatchImageJobStatusSettling
		job2.SuccessCount = 2
		settlementSvc2 := &BatchImageSettlementService{
			Repo:           repoIndep,
			BillingRepo:    &fakeBatchImageBillingRepo{},
			Pricing:        svcIndep.Pricing,
			SubsiteService: subSvc,
		}
		_, err = settlementSvc2.Settle(ctx, job2.BatchID)
		require.NoError(t, err)
		require.Empty(t, subRepo.creditCalls, "ImageRateIndependent batch image MUST mint ZERO spread")

		// A3a: Transient GetUserSubsiteID failure MUST fail closed on image submission so a
		// subsite user can never bypass subsite allow_image_generation=false during a DB outage.
		subRepo.creditCalls = nil
		subRepo.getUserSubsiteErr = context.DeadlineExceeded
		subSvc.InvalidateCaches(ctx)
		svcTransient, repoTransient, _, _, _ := newTestBatchImagePublicService(true)
		svcTransient.SubsiteService = subSvc
		svcTransient.GroupRepo = svc.GroupRepo
		_, err = svcTransient.Submit(ctx, BatchImageOwner{UserID: userID, APIKeyID: 22, GroupID: &groupID}, validBatchImageSubmitRequest(), "")
		require.ErrorIs(t, err, ErrBatchImageGroupDisabled, "transient GetUserSubsiteID error MUST fail closed on batch image submit")

		// A3b: Non-active/closed subsite at submit time MUST freeze explicit SubsiteSpreadEligible=false
		// (non-nil!) so settlement never treats it as legacy NULL and retroactively mints phantom spread
		// if the subsite is later active!
		subRepo.getUserSubsiteErr = nil
		subRepo.subsites[subID].Status = SubsiteStatusClosed
		subSvc.InvalidateCaches(ctx)
		got3, err := svcTransient.Submit(ctx, BatchImageOwner{UserID: userID, APIKeyID: 22, GroupID: &groupID}, validBatchImageSubmitRequest(), "")
		require.NoError(t, err)
		job3 := repoTransient.jobs[got3.ID]
		require.InDelta(t, 1.0, job3.GroupRateMultiplier, 1e-9)
		require.NotNil(t, job3.SubsiteSpreadEligible, "new job without subsite spread MUST persist explicit non-nil false")
		require.False(t, *job3.SubsiteSpreadEligible)

		// Now subsite becomes active with 3.0x live markup before settlement: MUST still mint ZERO spread!
		subRepo.subsites[subID].Status = SubsiteStatusActive
		subSvc.InvalidateCaches(ctx)
		job3.Status = BatchImageJobStatusSettling
		job3.SuccessCount = 2
		settlementSvc3 := &BatchImageSettlementService{
			Repo:           repoTransient,
			BillingRepo:    &fakeBatchImageBillingRepo{},
			Pricing:        svcTransient.Pricing,
			SubsiteService: subSvc,
		}
		_, err = settlementSvc3.Settle(ctx, job3.BatchID)
		require.NoError(t, err)
		require.Empty(t, subRepo.creditCalls, "closed-subsite batch image job MUST NOT retroactively mint phantom spread")
	})

	t.Run("B_async_group_nil_uses_distributable_group_rate_as_floor_never_hardcoded_1", func(t *testing.T) {
		subID := int64(82)
		groupID := int64(9)
		userID := int64(2002)
		subRepo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 801, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
			},
			distGroups: []SubsiteDistributableGroup{
				// Platform group rate is 2.0 (SubsiteMinRateMultiplier is nil)
				{ID: groupID, RateMultiplier: 2.0, SubsiteDistributable: true},
			},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				// Subsite sells at exact platform floor 2.0 (zero markup!)
				subID: {{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 2.0}},
			},
			userSubsite: map[int64]*int64{userID: &subID},
		}
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

		// Legacy async settlement with Group=nil, HasFrozenRates=false MUST use dg.RateMultiplier=2.0 as floor -> 0 spread!
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:          userID,
			Group:           nil,
			GroupID:         &groupID,
			SourceType:      SubsiteLedgerSourceMedia,
			SourceRefID:     "async-nil-group-zero-markup",
			BaseCostUSD:     1.0,
			BilledAmountUSD: 2.0,
		}))
		require.Empty(t, subRepo.creditCalls, "Group==nil with rate==dg.RateMultiplier(2.0) MUST NOT invent spread against hardcoded 1.0")

		// Now subsite sets 2.5x over platform group rate 2.0 -> spread = 2.50 - 2.00 = 0.50 (NOT 1.50!)
		subRepo.groupConfigs[subID] = []SubsiteGroupConfig{{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 2.5}}
		subSvc.InvalidateCaches(ctx)
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:          userID,
			Group:           nil,
			GroupID:         &groupID,
			SourceType:      SubsiteLedgerSourceMedia,
			SourceRefID:     "async-nil-group-real-markup",
			BaseCostUSD:     1.0,
			BilledAmountUSD: 2.5,
		}))
		require.Len(t, subRepo.creditCalls, 1)
		require.Equal(t, "2.00000000", subRepo.creditCalls[0].PlatformCost.StringFixed(8))
		require.Equal(t, "0.50000000", subRepo.creditCalls[0].SpreadAmount.StringFixed(8))
	})

	t.Run("C_mid_flight_markup_bump_cannot_arbitrage_frozen_settlement", func(t *testing.T) {
		subID := int64(83)
		groupID := int64(10)
		userID := int64(2003)
		subRepo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 802, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
			},
			distGroups: []SubsiteDistributableGroup{
				{ID: groupID, RateMultiplier: 1.0, SubsiteDistributable: true},
			},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				// Owner bumped live rate to 3.0x while request was in flight!
				subID: {{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 3.0}},
			},
			userSubsite: map[int64]*int64{userID: &subID},
		}
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

		// Case C1: Request was priced at 1.2x over 1.0x floor ($1.20 billed). Frozen rates MUST win over live 3.0x!
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:               userID,
			GroupID:              &groupID,
			SourceType:           SubsiteLedgerSourceVideo,
			SourceRefID:          "frozen-1.2-vs-live-3.0",
			BaseCostUSD:          1.0,
			BilledAmountUSD:      1.2,
			HasFrozenRates:       true,
			AppliedEffectiveRate: 1.2,
			AppliedFloorRate:     1.0,
			SpreadEligible:       true,
		}))
		require.Len(t, subRepo.creditCalls, 1)
		require.Equal(t, "1.00000000", subRepo.creditCalls[0].PlatformCost.StringFixed(8))
		require.Equal(t, "0.20000000", subRepo.creditCalls[0].SpreadAmount.StringFixed(8))

		// Case C2: Request was priced at floor (1.0x, SpreadEligible=false) and bumped to 3.0x mid-flight -> 0 spread!
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:               userID,
			GroupID:              &groupID,
			SourceType:           SubsiteLedgerSourceVideo,
			SourceRefID:          "frozen-floor-vs-live-3.0",
			BaseCostUSD:          1.0,
			BilledAmountUSD:      1.0,
			HasFrozenRates:       true,
			AppliedEffectiveRate: 1.0,
			AppliedFloorRate:     1.0,
			SpreadEligible:       false,
		}))
		require.Len(t, subRepo.creditCalls, 1, "frozen ineligible settlement MUST NOT credit spread even if live markup was bumped")
	})
}

// 7. P0-4, P0-5, P1-3, P1-5, P1-6, P1-7, P1-8, P2-1, P2-6 Targeted Regressions
func TestAdversarialBilling_P0_P1_P2_HardeningRegressions(t *testing.T) {
	ctx := context.Background()

	t.Run("P0_4_closed_and_suspended_subsite_disabled_domain_returns_blocked_tenant", func(t *testing.T) {
		repo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				90: {ID: 90, OwnerUserID: 900, Status: SubsiteStatusClosed, SiteName: "ClosedOne"},
				91: {ID: 91, OwnerUserID: 901, Status: SubsiteStatusSuspended, SiteName: "SuspOne"},
			},
			domains: map[string]*SubsiteDomain{
				"closed.example.test":       {ID: 1, SubsiteID: 90, Domain: "closed.example.test", Status: SubsiteDomainStatusDisabled},
				"suspended.example.test":    {ID: 2, SubsiteID: 91, Domain: "suspended.example.test", Status: SubsiteDomainStatusDisabled},
				"closed-unver.example.test": {ID: 3, SubsiteID: 90, Domain: "closed-unver.example.test", Status: SubsiteDomainStatusPendingDNS},
			},
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)

		for _, host := range []string{"closed.example.test", "suspended.example.test"} {
			tenant, found, err := svc.ResolveTenantForMiddleware(ctx, host)
			require.NoError(t, err)
			require.True(t, found, "blocked subsite domain %q MUST resolve as found so middleware serves 503", host)
			require.NotNil(t, tenant)
			require.True(t, tenant.IsBlocked())
			require.False(t, svc.IsActiveDomain(ctx, host))
		}
		_, foundPending, err := svc.ResolveTenantForMiddleware(ctx, "closed-unver.example.test")
		require.NoError(t, err)
		require.False(t, foundPending, "never-verified pending_dns domain on closed subsite should remain unregistered")
	})

	t.Run("P0_5_equal_amount_partial_refunds_produce_unique_refIDs", func(t *testing.T) {
		p1 := &RefundPlan{OrderID: 777, Order: &PaymentOrder{ID: 777, Amount: 100}, RefundAmount: 50, PriorRefundedAmount: 0}
		p2 := &RefundPlan{OrderID: 777, Order: &PaymentOrder{ID: 777, Amount: 100}, RefundAmount: 50, PriorRefundedAmount: 50}
		id1 := buildSubsiteRefundReversalRefID(p1)
		id2 := buildSubsiteRefundReversalRefID(p2)
		require.NotEqual(t, id1, id2, "two equal-amount partial refunds MUST NOT collide on refID")
		require.Equal(t, id1, buildSubsiteRefundReversalRefID(p1), "same refund plan replay MUST remain idempotent")

		pEv1 := &RefundPlan{OrderID: 777, RefundAmount: 50, RefundEventID: "gw-ref-1"}
		pEv2 := &RefundPlan{OrderID: 777, RefundAmount: 50, RefundEventID: "gw-ref-2"}
		require.NotEqual(t, buildSubsiteRefundReversalRefID(pEv1), buildSubsiteRefundReversalRefID(pEv2))
	})

	t.Run("P1_3_transfer_commission_rejects_non_positive_and_non_finite_amounts", func(t *testing.T) {
		sub := &Subsite{ID: 92, OwnerUserID: 920, Status: SubsiteStatusActive}
		repo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{92: sub},
			wallets:  map[int64]*SubsiteWallet{92: {SubsiteID: 92, AvailableCommission: 50}},
		}
		consoleSvc := NewSubsiteConsoleService(NewSubsiteService(repo, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, nil, nil, nil)
		for _, bad := range []float64{0, -1, -0.0001, math.NaN(), math.Inf(1), math.Inf(-1)} {
			v := bad
			_, err := consoleSvc.TransferCommissionToOwnerBalance(ctx, sub, &v)
			require.Error(t, err, "amount %v MUST be rejected", bad)
			var appErr *infraerrors.ApplicationError
			require.ErrorAs(t, err, &appErr)
			require.Equal(t, int32(http.StatusBadRequest), appErr.Code)
		}
	})

	t.Run("P1_5_show_main_announcements_and_auto_approve_domains", func(t *testing.T) {
		subID := int64(93)
		hideMain := false
		subRepo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 930, Status: SubsiteStatusActive, ShowMainAnnouncements: false, AutoApproveDomains: false},
			},
			domains: map[string]*SubsiteDomain{
				"manual.example.test": {ID: 931, SubsiteID: subID, Domain: "manual.example.test", VerifyToken: "tok-931", Status: SubsiteDomainStatusPendingDNS, CertStatus: SubsiteCertStatusPendingDNS},
			},
		}
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
		subSvc.SetDNSResolver(&stubSubsiteDNSResolver{
			txtRecords: map[string][]string{"_kedaya-verify.manual.example.test": {"tok-931"}},
		})

		// show_main_announcements = false hides main announcements even when ShowOnSubsites=true
		mainBroadcast := announcement.Announcement{ID: 1, SubsiteID: nil, ShowOnSubsites: true}
		subOwn := announcement.Announcement{ID: 2, SubsiteID: &subID, ShowOnSubsites: false}
		subUser := &User{ID: 935, SubsiteID: &subID}

		tenantHide := &SubsiteTenant{ID: subID, Status: SubsiteStatusActive, Domain: "manual.example.test", DomainStatus: SubsiteDomainStatusActive, ShowMainAnnouncements: &hideMain}
		require.False(t, announcementVisibleForUserSubsite(WithSubsiteTenant(ctx, tenantHide), subUser, mainBroadcast))
		require.True(t, announcementVisibleForUserSubsite(WithSubsiteTenant(ctx, tenantHide), subUser, subOwn))

		annSvc := NewAnnouncementService(nil, nil, nil, nil)
		annSvc.SetSubsiteVisibilityChecker(subSvc)
		// Subsite user visiting main site (no tenant in ctx) STILL honors subsite's show_main_announcements=false
		require.False(t, annSvc.IsVisibleForUser(ctx, toAnnouncementUserAccount(subUser), mainBroadcast))
		require.True(t, annSvc.IsVisibleForUser(ctx, toAnnouncementUserAccount(subUser), subOwn))

		// Active subsite auto-activates domain on TXT verification even if legacy auto_approve_domains = false
		dom, method, err := subSvc.VerifyDomainDNS(ctx, subID, 931)
		require.NoError(t, err)
		require.Equal(t, "txt", method)
		require.Equal(t, SubsiteDomainStatusActive, dom.Status)
		require.Equal(t, SubsiteCertStatusPendingCert, dom.CertStatus)
		require.True(t, dom.IsPrimary)

		// Disabled domain cannot be revived via VerifyDomainDNS
		subRepo.domains["manual.example.test"].Status = SubsiteDomainStatusDisabled
		_, _, err = subSvc.VerifyDomainDNS(ctx, subID, 931)
		require.ErrorIs(t, err, ErrSubsiteDomainNotVerified)
	})

	t.Run("P1_6_admin_activate_domain_requires_dns_verified_at", func(t *testing.T) {
		subRepo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{94: {ID: 94, OwnerUserID: 940, Status: SubsiteStatusActive}},
			domains: map[string]*SubsiteDomain{
				"nodns.example.test": {ID: 941, SubsiteID: 94, Domain: "nodns.example.test", Status: SubsiteDomainStatusPendingDNS, DNSVerifiedAt: nil},
			},
		}
		consoleSvc := NewSubsiteConsoleService(NewSubsiteService(subRepo, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, nil, nil, nil)
		_, err := consoleSvc.AdminActivateDomain(ctx, 94, 941)
		require.Error(t, err)
		var appErr *infraerrors.ApplicationError
		require.ErrorAs(t, err, &appErr)
		require.Equal(t, int32(http.StatusBadRequest), appErr.Code)
	})

	t.Run("P1_7_turnstile_strict_tenant_binding_and_reserved_main_domains", func(t *testing.T) {
		subA := int64(95)
		subB := int64(96)
		repo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subA: {ID: subA, OwnerUserID: 950, Status: SubsiteStatusActive},
				subB: {ID: subB, OwnerUserID: 960, Status: SubsiteStatusActive},
			},
			domains: map[string]*SubsiteDomain{
				"sub-a.example.test": {ID: 1, SubsiteID: subA, Domain: "sub-a.example.test", Status: SubsiteDomainStatusActive},
				"sub-b.example.test": {ID: 2, SubsiteID: subB, Domain: "sub-b.example.test", Status: SubsiteDomainStatusActive},
			},
		}
		cfg := &config.Config{
			Server: config.ServerConfig{FrontendURL: "https://main.example.test"},
			Subsite: config.SubsiteConfig{
				ReservedDomains: []string{"api.example.test", "*.wildcard.test", "localhost", ""},
			},
		}
		subSvc := NewSubsiteService(repo, cfg, nil, nil, nil, nil)
		verifier := &advTurnstileVerifier{success: true}
		ts := NewTurnstileService(NewSettingService(nil, cfg), verifier)
		ts.SetSubsiteDomainChecker(subSvc)

		// Active subsite A context: ONLY sub-a.example.test accepted; sub-b & main REJECTED!
		subACtx := WithSubsiteTenant(ctx, &SubsiteTenant{
			ID: subA, Status: SubsiteStatusActive, Domain: "sub-a.example.test", DomainStatus: SubsiteDomainStatusActive,
		})
		verifier.hostname = "sub-a.example.test"
		require.NoError(t, ts.VerifyTokenWithSecret(subACtx, "secret", "tok", "198.51.100.1"))
		for _, crossHost := range []string{"sub-b.example.test", "main.example.test", "api.example.test"} {
			verifier.hostname = crossHost
			require.ErrorIs(t, ts.VerifyTokenWithSecret(subACtx, "secret", "tok", "198.51.100.1"), captcha.ErrTurnstileVerificationFailed,
				"subsite A context MUST reject cross-tenant/main Turnstile token from %q", crossHost)
		}

		// Main site context: ReservedDomains alias accepted; wildcard & localhost rejected
		verifier.hostname = "api.example.test"
		require.NoError(t, ts.VerifyTokenWithSecret(ctx, "secret", "tok", "198.51.100.1"))
		for _, ignored := range []string{"localhost", "foo.wildcard.test"} {
			verifier.hostname = ignored
			require.ErrorIs(t, ts.VerifyTokenWithSecret(ctx, "secret", "tok", "198.51.100.1"), captcha.ErrTurnstileVerificationFailed)
		}
	})

	t.Run("P1_8_snapshot_only_returns_miss_when_dist_groups_cache_cold", func(t *testing.T) {
		subID := int64(97)
		groupID := int64(17)
		userID := int64(970)
		repo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 9700, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
			},
			distGroups:   []SubsiteDistributableGroup{{ID: groupID, RateMultiplier: 1.0, SubsiteDistributable: true}},
			groupConfigs: map[int64][]SubsiteGroupConfig{subID: {{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 2.0}}},
			userSubsite:  map[int64]*int64{userID: &subID},
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		// Warm all caches first
		res := svc.ResolveSubsiteRate(ctx, nil, nil, userID, groupID, 1.0)
		require.True(t, res.Applied)
		require.InDelta(t, 2.0, res.EffectiveRate, 1e-9)

		// Now evict ONLY distGroupsCache: SnapshotOnly MUST report hit=false instead of undercharging at 1.0!
		svc.distGroupsCache.Flush()
		rate, applied := svc.ResolveSubsiteRateSnapshotOnly(userID, groupID, 1.0)
		require.False(t, applied, "cold distGroupsCache MUST return applied=false")
		require.InDelta(t, 1.0, rate, 1e-9)
	})

	t.Run("P2_1_admin_create_subsite_prevalidates_initial_domain_without_orphan", func(t *testing.T) {
		repo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{},
			domains: map[string]*SubsiteDomain{
				"taken.example.test": {ID: 1, SubsiteID: 1, Domain: "taken.example.test", Status: SubsiteDomainStatusActive},
			},
		}
		userRepo := &advUserRepo{users: map[int64]*User{500: {ID: 500, Email: "owner@example.test", Role: RoleUser}}}
		cfg := &config.Config{Subsite: config.SubsiteConfig{ReservedDomains: []string{"main.example.test"}}}
		consoleSvc := NewSubsiteConsoleService(NewSubsiteService(repo, cfg, nil, nil, nil, nil), userRepo, nil, nil, nil, nil, nil, nil, nil, nil)

		for _, badDom := range []string{"taken.example.test", "main.example.test", "127.0.0.1"} {
			_, err := consoleSvc.AdminCreateSubsite(ctx, 1, AdminCreateSubsiteInput{
				OwnerUserID:   500,
				SiteName:      "NoOrphan",
				InitialDomain: badDom,
			})
			require.Error(t, err, "bad initial_domain %q must fail", badDom)
			require.Empty(t, repo.subsites, "failed initial_domain %q MUST NOT leave an orphan subsite row", badDom)
		}
	})

	t.Run("P2_6_loaded_main_site_user_short_circuits_with_zero_pg_queries", func(t *testing.T) {
		repo := &advSubsiteRepo{forbidPGQuery: true}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		mainUser := &User{ID: 9999, Email: "main@example.test", Role: RoleUser, SubsiteID: nil}
		res := svc.ResolveSubsiteRate(ctx, mainUser, nil, mainUser.ID, 7, 1.25)
		require.False(t, res.Applied)
		require.InDelta(t, 1.25, res.EffectiveRate, 1e-9)
		require.Zero(t, repo.pgQueryCount)
	})
}

// M13 + M14: Team usage commission carries funding_scope='team' (isolated from personal
// refunds), and billing-time subsite team rate lookup failure freezes zero spread so
// settlement never invents spread from live settlement-time markups.
func TestSubsiteTeamSpreadFundingScopeAndZeroSpreadFreeze(t *testing.T) {
	ctx := context.Background()
	subID := int64(95)
	groupID := int64(12)
	teamID := int64(60)
	userID := int64(3001)

	t.Run("M13_team_vs_personal_commission_sets_distinct_funding_scope", func(t *testing.T) {
		repo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 950, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
			},
			distGroups: []SubsiteDistributableGroup{
				{ID: groupID, RateMultiplier: 1.0, SubsiteDistributable: true},
			},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				subID: {{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 2.0}},
			},
			userSubsite: map[int64]*int64{userID: &subID},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)

		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:               userID,
			IsTeamScope:          true,
			TeamSubsiteID:        &subID,
			GroupID:              &groupID,
			SourceType:           SubsiteLedgerSourceUsage,
			SourceRefID:          "team-spread-1",
			BaseCostUSD:          1.0,
			BilledAmountUSD:      2.0,
			HasFrozenRates:       true,
			AppliedEffectiveRate: 2.0,
			AppliedFloorRate:     1.0,
			SpreadEligible:       true,
		}))
		require.NoError(t, subSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:               userID,
			IsTeamScope:          false,
			GroupID:              &groupID,
			SourceType:           SubsiteLedgerSourceUsage,
			SourceRefID:          "personal-spread-1",
			BaseCostUSD:          1.0,
			BilledAmountUSD:      2.0,
			HasFrozenRates:       true,
			AppliedEffectiveRate: 2.0,
			AppliedFloorRate:     1.0,
			SpreadEligible:       true,
		}))
		require.Len(t, repo.creditCalls, 2)
		require.Equal(t, SubsiteCommissionFundingScopeTeam, repo.creditCalls[0].FundingScope)
		require.Equal(t, SubsiteCommissionFundingScopePersonal, repo.creditCalls[1].FundingScope)
	})

	t.Run("M14_team_rate_resolution_failure_freezes_zero_spread_and_settlement_never_invents_spread", func(t *testing.T) {
		// 1. Billing-time team subsite resolution fails (subsite not found / snapshot error) ->
		// resolver must freeze zero spread (Applied=true, EffectiveRate=FloorRate=groupDefault, EligibleForSpread=false).
		missingRepo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{},
		}
		missingSubSvc := NewSubsiteService(missingRepo, nil, nil, nil, nil, nil)
		resolver := newUserGroupRateResolver(nil, nil, time.Minute, nil, "test")
		resolver.SetSubsiteService(missingSubSvc)

		teamKey := &APIKey{
			ID:     501,
			UserID: userID,
			TeamID: &teamID,
			Team:   &APIKeyTeamContext{ID: teamID, Status: TeamStatusActive, SubsiteID: &subID},
		}
		group := &Group{ID: groupID, RateMultiplier: 1.4}
		rate, res := resolver.ResolveForAPIKeyWithSubsiteMeta(ctx, teamKey, &User{ID: userID}, group, userID, groupID, 1.4)
		require.InDelta(t, 1.4, rate, 1e-9)
		require.True(t, res.Applied, "failed subsite team rate lookup must still freeze rate metadata")
		require.InDelta(t, 1.4, res.EffectiveRate, 1e-9)
		require.InDelta(t, 1.4, res.FloorRate, 1e-9)
		require.False(t, res.EligibleForSpread, "failed subsite team rate lookup must disable spread eligibility")

		// 2. Settlement-time call for team usage with HasFrozenRates=false MUST NEVER
		// credit spread from live settlement-time subsite markup (2.5x).
		liveRepo := &advSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 950, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7},
			},
			distGroups: []SubsiteDistributableGroup{
				{ID: groupID, RateMultiplier: 1.0, SubsiteDistributable: true},
			},
			groupConfigs: map[int64][]SubsiteGroupConfig{
				subID: {{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 2.5}},
			},
			userSubsite: map[int64]*int64{userID: &subID},
		}
		liveSubSvc := NewSubsiteService(liveRepo, nil, nil, nil, nil, nil)
		require.NoError(t, liveSubSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:          userID,
			IsTeamScope:     true,
			TeamSubsiteID:   &subID,
			GroupID:         &groupID,
			SourceType:      SubsiteLedgerSourceUsage,
			SourceRefID:     "team-unfrozen-live-markup",
			BaseCostUSD:     1.0,
			BilledAmountUSD: 1.0,
			HasFrozenRates:  false,
		}))
		require.Empty(t, liveRepo.creditCalls, "unfrozen team settlement must never accrue spread from settlement-time markup")
	})
}
