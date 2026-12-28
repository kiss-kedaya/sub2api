//go:build unit

package service

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type optionAAffiliateRepoStub struct {
	*paymentFulfillmentAffiliateRepoStub
	summaries     map[int64]*AffiliateSummary
	offlineCalls  []AffiliateSubsiteOwnerOfflineRebateRepoInput
	offlineResult SubsiteOwnerOfflineRebateResult
	offlineErr    error
	commDropCalls []struct {
		subsiteID   int64
		ownerUserID int64
		refID       string
	}
	commDropResult SubsiteOwnerOfflineRebateReversalDetail
	commDropErr    error
}

func (r *optionAAffiliateRepoStub) ReverseSubsiteOwnerOfflineRebatesForCommissionDrop(_ context.Context, subsiteID, ownerUserID int64, refID string) (SubsiteOwnerOfflineRebateReversalDetail, error) {
	r.commDropCalls = append(r.commDropCalls, struct {
		subsiteID   int64
		ownerUserID int64
		refID       string
	}{subsiteID: subsiteID, ownerUserID: ownerUserID, refID: refID})
	if r.commDropErr != nil {
		return SubsiteOwnerOfflineRebateReversalDetail{}, r.commDropErr
	}
	return r.commDropResult, nil
}

func (r *optionAAffiliateRepoStub) EnsureUserAffiliate(_ context.Context, userID int64) (*AffiliateSummary, error) {
	if s, ok := r.summaries[userID]; ok {
		cp := *s
		return &cp, nil
	}
	return &AffiliateSummary{UserID: userID, AffCode: "AFF" + strconv.FormatInt(userID, 10), CreatedAt: time.Now().UTC()}, nil
}

func (r *optionAAffiliateRepoStub) AccrueSubsiteOwnerOfflineRebate(_ context.Context, input AffiliateSubsiteOwnerOfflineRebateRepoInput) (SubsiteOwnerOfflineRebateResult, error) {
	r.offlineCalls = append(r.offlineCalls, input)
	if r.offlineErr != nil {
		return SubsiteOwnerOfflineRebateResult{}, r.offlineErr
	}
	if r.offlineResult.Applied {
		return r.offlineResult, nil
	}
	rebate, _ := input.Principal.Mul(decimal.NewFromFloat(input.RatePercent)).Div(decimal.NewFromInt(100)).Truncate(8).Float64()
	prin, _ := input.Principal.Float64()
	return SubsiteOwnerOfflineRebateResult{
		Applied:           rebate > 0,
		RebatedPrincipal:  prin,
		RebateAmount:      rebate,
		RatePercent:       input.RatePercent,
		Frozen:            input.FreezeHours > 0,
		AffiliateLedgerID: 999,
	}, nil
}

type optionAClawbackStubRepo struct {
	SubsiteRepository
	balResult     *SubsiteBalanceClawbackResult
	disableResult *SubsiteDisableAndReclaimResult
	audits        []*SubsiteAuditLog
}

func (r *optionAClawbackStubRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	return &SubsiteUserSummary{ID: userID, SubsiteID: subsiteID, Status: StatusActive}, nil
}

func (r *optionAClawbackStubRepo) GetSubsiteByOwnerUserID(_ context.Context, _ int64) (*Subsite, error) {
	return nil, ErrSubsiteNotFound
}

func (r *optionAClawbackStubRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *optionAClawbackStubRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *optionAClawbackStubRepo) GetSubsiteUserClawbackPreview(_ context.Context, _, _, _ int64) (*SubsiteUserClawbackPreview, error) {
	return &SubsiteUserClawbackPreview{}, nil
}

func (r *optionAClawbackStubRepo) ClawbackUserBonusAtomic(_ context.Context, _ SubsiteBonusClawbackAtomicInput) (*SubsiteBonusClawbackResult, error) {
	return &SubsiteBonusClawbackResult{}, nil
}

func (r *optionAClawbackStubRepo) ClawbackUserBalanceAtomic(_ context.Context, _ SubsiteBalanceClawbackAtomicInput) (*SubsiteBalanceClawbackResult, error) {
	cp := *r.balResult
	return &cp, nil
}

func (r *optionAClawbackStubRepo) UpdateSubsiteUserBalanceDisabled(_ context.Context, _, _ int64, _ bool) error {
	return nil
}

func (r *optionAClawbackStubRepo) DisableSubsiteUserAndReclaimAtomic(_ context.Context, _ SubsiteDisableAndReclaimAtomicInput) (*SubsiteDisableAndReclaimResult, error) {
	cp := *r.disableResult
	return &cp, nil
}

func (r *optionAClawbackStubRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	if log != nil {
		cp := *log
		r.audits = append(r.audits, &cp)
	}
	return nil
}

func TestParseSubsiteRedeemCodeFundingSource(t *testing.T) {
	t.Parallel()

	src, ok := ParseSubsiteRedeemCodeFundingSource(7, "subsite:7:fund:balance:subsite-redeem:7:abcd1234")
	require.True(t, ok)
	require.Equal(t, "balance", src)

	src, ok = ParseSubsiteRedeemCodeFundingSource(7, "subsite:7:fund:commission:subsite-redeem:7:abcd1234")
	require.True(t, ok)
	require.Equal(t, "commission", src)

	// Fail-closed for empty, legacy, wrong subsite, or empty ref suffix.
	for _, raw := range []string{
		"",
		"subsite:7:fund:balance:",
		"subsite:7:fund:commission:   ",
		"subsite:8:fund:balance:subsite-redeem:8:abcd",
		"subsite:7:fund:bonus:abc",
		"legacy-ref",
	} {
		src, ok = ParseSubsiteRedeemCodeFundingSource(7, raw)
		require.False(t, ok, "expected fail-closed for %q", raw)
		require.Empty(t, src)
	}
	src, ok = ParseSubsiteRedeemCodeFundingSource(0, "subsite:0:fund:balance:abc")
	require.False(t, ok)
	require.Empty(t, src)
}

func TestAffiliateService_AccrueSubsiteOwnerOfflineRebate_EligibilityAndLock1(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	ownerID := int64(10)
	targetID := int64(101)
	otherInviterID := int64(202)
	upstreamInviterID := int64(1)
	now := time.Now().UTC()
	ownerCustomRate := 25.0
	subInviteRate := 15.0
	inviteOn := true

	newFixture := func(
		sub *Subsite,
		settings map[string]string,
		summaries map[int64]*AffiliateSummary,
		targetSubID *int64,
	) (*AffiliateService, *optionAAffiliateRepoStub) {
		subRepo := &advSubsiteRepo{
			subsites:    map[int64]*Subsite{sub.ID: sub},
			userSubsite: map[int64]*int64{},
			wallets:     map[int64]*SubsiteWallet{sub.ID: {SubsiteID: sub.ID, AvailableCommission: 500, DebtBalance: 0}},
		}
		if targetSubID != nil {
			subRepo.userSubsite[targetID] = targetSubID
		}
		settingSvc := NewSettingService(&paymentFulfillmentSettingRepoStub{values: settings}, nil)
		affRepo := &optionAAffiliateRepoStub{
			paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
			summaries:                           summaries,
		}
		affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
		subSvc := NewSubsiteService(subRepo, nil, settingSvc, nil, nil, affSvc)
		affSvc.SetSubsiteService(subSvc)
		return affSvc, affRepo
	}

	baseSettings := func() map[string]string {
		return map[string]string{
			SettingKeyAffiliateEnabled:             "true",
			SettingKeyAffiliateRebateRate:          "3",
			SettingKeyAffiliateRebateFreezeHours:   "72",
			SettingKeyAffiliateRebateDurationDays:  "30",
			SettingKeyAffiliateRebatePerInviteeCap: "50",
		}
	}

	baseSummaries := func() map[int64]*AffiliateSummary {
		return map[int64]*AffiliateSummary{
			ownerID: {
				UserID:               ownerID,
				AffCode:              "OWNER10",
				AffRebateRatePercent: &ownerCustomRate, // must be IGNORED; platform baseline applies
				InviterID:            nil,
				CreatedAt:            now.Add(-90 * 24 * time.Hour),
			},
			targetID: {
				UserID:    targetID,
				AffCode:   "TARGET101",
				InviterID: &ownerID,
				CreatedAt: now.Add(-5 * 24 * time.Hour),
			},
		}
	}

	baseSub := func() *Subsite {
		return &Subsite{
			ID:                      subID,
			OwnerUserID:             ownerID,
			Status:                  SubsiteStatusActive,
			RebateMode:              SubsiteRebateModeHybrid,
			InviteRebateEnabled:     &inviteOn,
			InviteRebateRatePercent: &subInviteRate, // must be IGNORED; pure platform baseline applies
		}
	}

	t.Run("eligible hybrid balance transfer accrues pure platform baseline rate", func(t *testing.T) {
		affSvc, affRepo := newFixture(baseSub(), baseSettings(), baseSummaries(), &subID)
		res, err := affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID:     subID,
			OwnerUserID:   ownerID,
			TargetUserID:  targetID,
			FundingSource: "balance",
			SourceType:    SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer:7:101:ref1",
			Principal:     decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 3.0, res.RebateAmount, 1e-9)
		require.Len(t, affRepo.offlineCalls, 1)
		require.InDelta(t, 3.0, affRepo.offlineCalls[0].RatePercent, 1e-9, "must use platform baseline 3%, ignoring owner/subsite custom rates")
		require.Equal(t, 72, affRepo.offlineCalls[0].FreezeHours)
		require.InDelta(t, 50.0, affRepo.offlineCalls[0].PerInviteeCap, 1e-9)
	})

	t.Run("Lock #1: commission funding allowed for sub_user_transfer when debt==0, blocked for redeem_code and debt>0", func(t *testing.T) {
		// 1) Commission-funded sub_user_transfer with debt == 0 passes Lock #1 and forwards FundingSource="commission" to repo.
		affSvc, affRepo := newFixture(baseSub(), baseSettings(), baseSummaries(), &subID)
		res, err := affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID:     subID,
			OwnerUserID:   ownerID,
			TargetUserID:  targetID,
			FundingSource: "commission",
			SourceType:    SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer:7:101:comm",
			Principal:     decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 3.0, res.RebateAmount, 1e-9)
		require.Len(t, affRepo.offlineCalls, 1)
		require.Equal(t, "commission", affRepo.offlineCalls[0].FundingSource)
		require.Equal(t, SubsiteOwnerRebateSourceSubUserTransfer, affRepo.offlineCalls[0].SourceType)

		// 2) Commission-funded redeem_code stays strictly blocked.
		res, err = affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID:     subID,
			OwnerUserID:   ownerID,
			TargetUserID:  targetID,
			FundingSource: "commission",
			SourceType:    SubsiteOwnerRebateSourceRedeemCode,
			SourceRefID:   "5099",
			Principal:     decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Len(t, affRepo.offlineCalls, 1)

		// 3) Spoofed "comm:" prefix or unknown funding_source stays strictly blocked.
		for _, bad := range []SubsiteOwnerOfflineRebateInput{
			{SubsiteID: subID, OwnerUserID: ownerID, TargetUserID: targetID, FundingSource: "balance", SourceType: SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "comm:spoof", Principal: decimal.NewFromInt(100)},
			{SubsiteID: subID, OwnerUserID: ownerID, TargetUserID: targetID, FundingSource: "commission", SourceType: SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "comm:double", Principal: decimal.NewFromInt(100)},
			{SubsiteID: subID, OwnerUserID: ownerID, TargetUserID: targetID, FundingSource: "bonus", SourceType: SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "subsite-xfer:7:101:bonus", Principal: decimal.NewFromInt(100)},
		} {
			res, err = affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, bad)
			require.NoError(t, err)
			require.False(t, res.Applied)
		}
		require.Len(t, affRepo.offlineCalls, 1)

		// 4) Commission-funded sub_user_transfer blocked when wallet.DebtBalance > 0.
		subRepoDebt := &advSubsiteRepo{
			subsites:    map[int64]*Subsite{subID: baseSub()},
			userSubsite: map[int64]*int64{targetID: &subID},
			wallets:     map[int64]*SubsiteWallet{subID: {SubsiteID: subID, AvailableCommission: 100, DebtBalance: 5}},
		}
		settingSvcDebt := NewSettingService(&paymentFulfillmentSettingRepoStub{values: baseSettings()}, nil)
		affRepoDebt := &optionAAffiliateRepoStub{
			paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
			summaries:                           baseSummaries(),
		}
		affSvcDebt := NewAffiliateService(affRepoDebt, settingSvcDebt, nil, nil)
		subSvcDebt := NewSubsiteService(subRepoDebt, nil, settingSvcDebt, nil, nil, affSvcDebt)
		affSvcDebt.SetSubsiteService(subSvcDebt)
		res, err = affSvcDebt.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID:     subID,
			OwnerUserID:   ownerID,
			TargetUserID:  targetID,
			FundingSource: "commission",
			SourceType:    SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer:7:101:debt",
			Principal:     decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Empty(t, affRepoDebt.offlineCalls)
	})

	t.Run("Lock #1: owner with upstream inviter is blocked (no 3%+3% double-rebate)", func(t *testing.T) {
		sums := baseSummaries()
		sums[ownerID].InviterID = &upstreamInviterID
		affSvc, affRepo := newFixture(baseSub(), baseSettings(), sums, &subID)
		res, err := affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID:     subID,
			OwnerUserID:   ownerID,
			TargetUserID:  targetID,
			FundingSource: "balance",
			SourceType:    SubsiteOwnerRebateSourceRedeemCode,
			SourceRefID:   "5001",
			Principal:     decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Empty(t, affRepo.offlineCalls)
	})

	t.Run("spread_only mode is blocked even if invite_rebate_enabled is true", func(t *testing.T) {
		sub := baseSub()
		sub.RebateMode = SubsiteRebateModeSpreadOnly
		affSvc, affRepo := newFixture(sub, baseSettings(), baseSummaries(), &subID)
		res, err := affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID:     subID,
			TargetUserID:  targetID,
			FundingSource: "balance",
			SourceType:    SubsiteOwnerRebateSourceRedeemCode,
			SourceRefID:   "5002",
			Principal:     decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Empty(t, affRepo.offlineCalls)
	})

	t.Run("closed, suspended, and pending subsites are blocked", func(t *testing.T) {
		for _, status := range []string{SubsiteStatusClosed, SubsiteStatusSuspended, SubsiteStatusPending} {
			sub := baseSub()
			sub.Status = status
			affSvc, affRepo := newFixture(sub, baseSettings(), baseSummaries(), &subID)
			res, err := affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
				SubsiteID:     subID,
				TargetUserID:  targetID,
				FundingSource: "balance",
				SourceType:    SubsiteOwnerRebateSourceRedeemCode,
				SourceRefID:   "5003-" + status,
				Principal:     decimal.NewFromInt(100),
			})
			require.NoError(t, err)
			require.False(t, res.Applied, "status %s must accrue 0", status)
			require.Empty(t, affRepo.offlineCalls)
		}
	})

	t.Run("self-transfer, non-direct inviter, expired duration, disabled affiliate, and non-member are blocked", func(t *testing.T) {
		// Self-transfer
		affSvc, affRepo := newFixture(baseSub(), baseSettings(), baseSummaries(), &subID)
		res, err := affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID: subID, TargetUserID: ownerID, FundingSource: "balance",
			SourceType: SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "self-1", Principal: decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Empty(t, affRepo.offlineCalls)

		// Non-direct inviter (downstream user invited target)
		sums := baseSummaries()
		sums[targetID].InviterID = &otherInviterID
		affSvc, affRepo = newFixture(baseSub(), baseSettings(), sums, &subID)
		res, err = affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID: subID, TargetUserID: targetID, FundingSource: "balance",
			SourceType: SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "indirect-1", Principal: decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Empty(t, affRepo.offlineCalls)

		// Past rebate duration days
		sums = baseSummaries()
		sums[targetID].CreatedAt = now.Add(-31 * 24 * time.Hour)
		affSvc, affRepo = newFixture(baseSub(), baseSettings(), sums, &subID)
		res, err = affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID: subID, TargetUserID: targetID, FundingSource: "balance",
			SourceType: SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "expired-dur", Principal: decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Empty(t, affRepo.offlineCalls)

		// Affiliate disabled
		sets := baseSettings()
		sets[SettingKeyAffiliateEnabled] = "false"
		affSvc, affRepo = newFixture(baseSub(), sets, baseSummaries(), &subID)
		res, err = affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID: subID, TargetUserID: targetID, FundingSource: "balance",
			SourceType: SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "aff-off", Principal: decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Empty(t, affRepo.offlineCalls)

		// Target user not a member of this subsite
		affSvc, affRepo = newFixture(baseSub(), baseSettings(), baseSummaries(), nil)
		res, err = affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
			SubsiteID: subID, TargetUserID: targetID, FundingSource: "balance",
			SourceType: SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "non-member", Principal: decimal.NewFromInt(100),
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Empty(t, affRepo.offlineCalls)
	})
}

func TestRedeemService_SubsiteBalanceCodeTriggersOptionARebateWithLock1(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	ownerID := int64(10)
	targetID := int64(101)
	now := time.Now().UTC()

	client := newPaymentConfigServiceTestClient(t)
	settingSvc := NewSettingService(&paymentFulfillmentSettingRepoStub{values: map[string]string{
		SettingKeyAffiliateEnabled:           "true",
		SettingKeyAffiliateRebateRate:        "3",
		SettingKeyAffiliateRebateFreezeHours: "72",
	}}, nil)
	affRepo := &optionAAffiliateRepoStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		summaries: map[int64]*AffiliateSummary{
			ownerID:  {UserID: ownerID, AffCode: "OWNER10", CreatedAt: now.Add(-10 * 24 * time.Hour)},
			targetID: {UserID: targetID, AffCode: "TARGET101", InviterID: &ownerID, CreatedAt: now.Add(-1 * 24 * time.Hour)},
		},
	}
	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeHybrid},
		},
		userSubsite: map[int64]*int64{targetID: &subID},
	}
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	subSvc := NewSubsiteService(subRepo, nil, settingSvc, nil, nil, affSvc)
	affSvc.SetSubsiteService(subSvc)

	balCode := &RedeemCode{
		ID: 301, Code: "SUB-BAL-001", Type: RedeemTypeBalance, Value: 100, Status: StatusUnused,
		SubsiteID: &subID, SourceRef: "subsite:7:fund:balance:subsite-redeem:7:abc1",
	}
	commCode := &RedeemCode{
		ID: 302, Code: "SUB-COMM-001", Type: RedeemTypeBalance, Value: 100, Status: StatusUnused,
		SubsiteID: &subID, SourceRef: "subsite:7:fund:commission:subsite-redeem:7:abc2",
	}
	legacyCode := &RedeemCode{
		ID: 303, Code: "SUB-LEG-001", Type: RedeemTypeBalance, Value: 100, Status: StatusUnused,
		SubsiteID: &subID, SourceRef: "",
	}
	redeemRepo := &paymentFulfillmentRedeemRepo{
		paymentOrderLifecycleRedeemRepo: paymentOrderLifecycleRedeemRepo{
			codesByCode: map[string]*RedeemCode{
				balCode.Code:    balCode,
				commCode.Code:   commCode,
				legacyCode.Code: legacyCode,
			},
		},
	}
	userRepo := &mockUserRepo{getByIDUser: &User{ID: targetID, SubsiteID: &subID, Balance: 0}}
	userRepo.updateBalanceFn = func(context.Context, int64, float64) error { return nil }
	cache := &paymentFulfillmentRedeemCacheStub{}

	svc := NewRedeemService(redeemRepo, userRepo, nil, cache, nil, client, nil, affSvc)
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, Domain: "sub7.example.test", DomainStatus: SubsiteDomainStatusActive,
	})

	// 1. Balance-funded subsite balance code triggers Option A rebate.
	got, err := svc.Redeem(subCtx, targetID, balCode.Code)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Len(t, affRepo.offlineCalls, 1)
	require.Equal(t, SubsiteOwnerRebateSourceRedeemCode, affRepo.offlineCalls[0].SourceType)
	require.Equal(t, "301", affRepo.offlineCalls[0].SourceRefID)
	require.Equal(t, "100.00000000", affRepo.offlineCalls[0].Principal.StringFixed(8))

	// 2. Commission-funded subsite balance code NEVER triggers rebate, redeem still succeeds.
	got, err = svc.Redeem(subCtx, targetID, commCode.Code)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Len(t, affRepo.offlineCalls, 1)

	// 3. Legacy/empty source_ref code fails closed (0 rebate), redeem still succeeds.
	got, err = svc.Redeem(subCtx, targetID, legacyCode.Code)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Len(t, affRepo.offlineCalls, 1)

	// 4. Rebate repo error never breaks already-committed redeem.
	errCode := &RedeemCode{
		ID: 304, Code: "SUB-BAL-ERR", Type: RedeemTypeBalance, Value: 50, Status: StatusUnused,
		SubsiteID: &subID, SourceRef: "subsite:7:fund:balance:subsite-redeem:7:abc4",
	}
	redeemRepo.codesByCode[errCode.Code] = errCode
	affRepo.offlineErr = errors.New("transient db timeout")
	got, err = svc.Redeem(subCtx, targetID, errCode.Code)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Len(t, affRepo.offlineCalls, 2)
}

func TestSubsiteConsoleService_TransferOwnerToSubUserTriggersOptionARebateWithLock1(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	ownerID := int64(10)
	targetID := int64(101)
	now := time.Now().UTC()

	settingSvc := NewSettingService(&paymentFulfillmentSettingRepoStub{values: map[string]string{
		SettingKeyAffiliateEnabled:           "true",
		SettingKeyAffiliateRebateRate:        "3",
		SettingKeyAffiliateRebateFreezeHours: "72",
	}}, nil)
	affRepo := &optionAAffiliateRepoStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		summaries: map[int64]*AffiliateSummary{
			ownerID:  {UserID: ownerID, AffCode: "OWNER10", CreatedAt: now.Add(-10 * 24 * time.Hour)},
			targetID: {UserID: targetID, AffCode: "TARGET101", InviterID: &ownerID, CreatedAt: now.Add(-1 * 24 * time.Hour)},
		},
	}
	sub := &Subsite{
		ID:                 subID,
		OwnerUserID:        ownerID,
		Status:             SubsiteStatusActive,
		RebateMode:         SubsiteRebateModeHybrid,
		DailyTransferLimit: 1000,
	}
	subRepo := &advSubsiteRepo{
		subsites:    map[int64]*Subsite{subID: sub},
		subUsers:    map[int64]*SubsiteUserSummary{targetID: {ID: targetID, SubsiteID: subID, Status: StatusActive}},
		userSubsite: map[int64]*int64{targetID: &subID},
		wallets:     map[int64]*SubsiteWallet{subID: {SubsiteID: subID, AvailableCommission: 500, DebtBalance: 0}},
	}
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	// Wiring via NewSubsiteService (matching ProvideSubsiteService) automatically exposes AffiliateService.
	subSvc := NewSubsiteService(subRepo, nil, settingSvc, nil, nil, affSvc)
	affSvc.SetSubsiteService(subSvc)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)

	// 1. Balance-funded transfer triggers Option A rebate via shared AffiliateService core.
	res, err := consoleSvc.TransferOwnerToSubUser(ctx, sub, targetID, 200.0, "balance", "offline topup")
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Len(t, affRepo.offlineCalls, 1)
	require.Equal(t, "balance", affRepo.offlineCalls[0].FundingSource)
	require.Equal(t, SubsiteOwnerRebateSourceSubUserTransfer, affRepo.offlineCalls[0].SourceType)
	require.Equal(t, "200.00000000", affRepo.offlineCalls[0].Principal.StringFixed(8))
	require.Contains(t, affRepo.offlineCalls[0].SourceRefID, "subsite-xfer:7:101:")

	// 2. Commission-funded transfer ALSO invokes Option A rebate with FundingSource="commission" and distinct subsite-xfer-comm: ref prefix.
	res, err = consoleSvc.TransferOwnerToSubUser(ctx, sub, targetID, 200.0, "commission", "commission topup")
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Len(t, affRepo.offlineCalls, 2)
	require.Equal(t, "commission", affRepo.offlineCalls[1].FundingSource)
	require.Equal(t, SubsiteOwnerRebateSourceSubUserTransfer, affRepo.offlineCalls[1].SourceType)
	require.Equal(t, "200.00000000", affRepo.offlineCalls[1].Principal.StringFixed(8))
	require.Contains(t, affRepo.offlineCalls[1].SourceRefID, "subsite-xfer-comm:7:101:")
}

type optionACumulativeReversalRepoStub struct {
	*advSubsiteRepo
	cumReversed     decimal.Decimal
	hasPersistedRef map[string]bool
	hasPersistedErr error
}

func (r *optionACumulativeReversalRepoStub) ReverseCommissionForUserOrderByCumulativeRatioAtomic(
	_ context.Context, _, _, _ int64, _, _ decimal.Decimal, _ time.Time, refID, _ string,
) (decimal.Decimal, error) {
	if r.hasPersistedRef != nil && r.hasPersistedRef[refID] {
		return decimal.Zero, nil
	}
	if r.cumReversed.IsPositive() {
		if r.hasPersistedRef == nil {
			r.hasPersistedRef = make(map[string]bool)
		}
		r.hasPersistedRef[refID] = true
	}
	return r.cumReversed, nil
}

func (r *optionACumulativeReversalRepoStub) HasRefundCommissionReversal(_ context.Context, _ int64, refID string) (bool, error) {
	if r.hasPersistedErr != nil {
		return false, r.hasPersistedErr
	}
	return r.hasPersistedRef != nil && r.hasPersistedRef[refID], nil
}

func TestSubsiteService_ReverseCommissionForRefundOrderReconcilesCommissionDropOfflineRebate(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	ownerID := int64(10)
	buyerID := int64(202)
	now := time.Now().UTC()

	liveCache := &liveBalanceAdjustmentCacheStub{}
	invalidator := &authCacheInvalidatorStub{}
	affRepo := &optionAAffiliateRepoStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		commDropResult: SubsiteOwnerOfflineRebateReversalDetail{
			OwnerUserID:       ownerID,
			ExcessPrincipal:   60,
			ReversedPrincipal: 60,
			TotalReversed:     1.8,
			FrozenDeducted:    1.8,
		},
	}
	affSvc := NewAffiliateService(affRepo, nil, invalidator, &BillingCacheService{cache: liveCache})

	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeHybrid},
		},
		wallets: map[int64]*SubsiteWallet{
			subID: {SubsiteID: subID, FrozenCommission: 100},
		},
		earnedByUser: map[int64]decimal.Decimal{
			buyerID: decimal.NewFromInt(100),
		},
		ledger: []advLedgerRow{
			{subsite: subID, userID: buyerID, status: SubsiteLedgerStatusFrozen, spread: decimal.NewFromInt(100), createdAt: now.Add(-10 * time.Minute)},
		},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, affSvc)

	// 1. Positive commission reversal on ReverseCommissionForRefundOrder triggers commission-drop offline rebate reconciliation.
	rev, err := subSvc.ReverseCommissionForRefundOrder(ctx, buyerID, &subID, 9001, 0.6, 60, now.Add(-time.Hour), "refund:9001", "partial refund")
	require.NoError(t, err)
	require.InDelta(t, 60.0, rev, 1e-9)
	require.Len(t, affRepo.commDropCalls, 1)
	require.Equal(t, subID, affRepo.commDropCalls[0].subsiteID)
	require.Equal(t, ownerID, affRepo.commDropCalls[0].ownerUserID)
	require.Equal(t, "refund:9001", affRepo.commDropCalls[0].refID)
	require.Contains(t, invalidator.userIDs, ownerID)

	// 2. Zero commission reversal (unspent user) does NOT trigger unnecessary reconciliation.
	revZero, err := subSvc.ReverseCommissionForRefundOrder(ctx, 9999, &subID, 9002, 1.0, 50, now.Add(-time.Hour), "refund:9002", "unspent refund")
	require.NoError(t, err)
	require.Zero(t, revZero)
	require.Len(t, affRepo.commDropCalls, 1)

	// 3. Positive commission reversal on ReverseCommissionForRefundOrderCumulative ALSO triggers commission-drop reconciliation.
	cumRepo := &optionACumulativeReversalRepoStub{
		advSubsiteRepo: subRepo,
		cumReversed:    decimal.NewFromInt(40),
	}
	cumSubSvc := NewSubsiteService(cumRepo, nil, nil, nil, nil, affSvc)
	revCum, err := cumSubSvc.ReverseCommissionForRefundOrderCumulative(ctx, buyerID, &subID, 9003, 0.4, 0.4, 40, now.Add(-time.Hour), "refund:9003", "cumulative refund")
	require.NoError(t, err)
	require.InDelta(t, 40.0, revCum, 1e-9)
	require.Len(t, affRepo.commDropCalls, 2)
	require.Equal(t, subID, affRepo.commDropCalls[1].subsiteID)
	require.Equal(t, ownerID, affRepo.commDropCalls[1].ownerUserID)
	require.Equal(t, "refund:9003", affRepo.commDropCalls[1].refID)

	// 4. Transient reconciliation failure surfaces error (preserving refund commit via LedgerPostCommitStep)
	// and replaying the same refund retries reconciliation even when commission repo returns 0!
	affRepo.commDropErr = errors.New("temporary db timeout")
	revFail, err := cumSubSvc.ReverseCommissionForRefundOrderCumulative(ctx, buyerID, &subID, 9004, 0.5, 0.5, 50, now.Add(-time.Hour), "refund:9004", "transient failure")
	require.ErrorContains(t, err, "temporary db timeout")
	require.InDelta(t, 40.0, revFail, 1e-9)
	require.Len(t, affRepo.commDropCalls, 3)

	// Replay after DB recovers: commission repo returns 0 (already reversed), HasRefundCommissionReversal=true -> retries reconciliation!
	affRepo.commDropErr = nil
	revReplay, err := cumSubSvc.ReverseCommissionForRefundOrderCumulative(ctx, buyerID, &subID, 9004, 0.5, 0.5, 50, now.Add(-time.Hour), "refund:9004", "replay after recovery")
	require.NoError(t, err)
	require.Zero(t, revReplay)
	require.Len(t, affRepo.commDropCalls, 4)
	require.Equal(t, "refund:9004", affRepo.commDropCalls[3].refID)

	// 4b. Lookup error from HasRefundCommissionReversal MUST propagate on replay (never return success when reconciliation state is unknown).
	cumRepo.hasPersistedErr = errors.New("lookup db timeout")
	_, err = cumSubSvc.ReverseCommissionForRefundOrderCumulative(ctx, buyerID, &subID, 9004, 0.5, 0.5, 50, now.Add(-time.Hour), "refund:9004", "lookup error cumulative")
	require.ErrorContains(t, err, "lookup db timeout")
	_, err = cumSubSvc.ReverseCommissionForRefundOrder(ctx, 9999, &subID, 9004, 1.0, 50, now.Add(-time.Hour), "refund:9004", "lookup error fixed")
	require.ErrorContains(t, err, "lookup db timeout")
	cumRepo.hasPersistedErr = nil

	// 5. Audit key stays deterministically <= 64 chars (payment_audit_logs.order_id VARCHAR(64)) for ordinary refund refs.
	longRef := "refund:order:889:inst:rf-889-1:delta:50.0000"
	key1 := FormatSubsiteCommissionDropOwnerRebateRevokeRef(subID, longRef)
	key2 := FormatSubsiteCommissionDropOwnerRebateRevokeRef(subID, longRef)
	require.Equal(t, key1, key2)
	require.LessOrEqual(t, len(key1), 64)
	require.NotEqual(t, key1, FormatSubsiteCommissionDropOwnerRebateRevokeRef(subID, "refund:order:889:inst:rf-889-2:delta:50.0000"))
}

func TestSubsiteConsoleService_ClawbackSyncsOwnerRebateBalanceDeductionCaches(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	ownerID := int64(10)
	targetID := int64(101)
	sub := &Subsite{ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeHybrid}

	t.Run("ClawbackUserBalance syncs negative owner balance adjustment and invalidates auth cache even when ownerRefunded is 0", func(t *testing.T) {
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                targetID,
				DeductedAmount:        100,
				BeforeBalance:         100,
				AfterBalance:          0,
				DebtOffset:            100, // all $100 offset debt -> OwnerRefunded == 0
				OwnerRefunded:         0,
				RebateReversed:        3.0,
				RebateBalanceDeducted: 1.5, // remaining $1.50 clawed back from owner users.balance
				IdempotentReplay:      false,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cache: liveCache}, invalidator, nil)

		res, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 100, Reason: "debt offset clawback", IdempotencyKey: "k-rev-1",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
		require.InDelta(t, 1.5, res.RebateBalanceDeducted, 1e-9)

		// Live cache synced target (-100) AND owner (-1.5)
		require.Equal(t, 2, liveCache.invalidateCalls)
		require.Contains(t, liveCache.invalidatedUserIDs, ownerID)
		require.Contains(t, liveCache.invalidatedUserIDs, targetID)
		require.Contains(t, invalidator.userIDs, ownerID)
		require.Contains(t, invalidator.userIDs, targetID)
		require.Len(t, repo.audits, 1)
		require.InDelta(t, 3.0, repo.audits[0].DetailJSON["rebate_reversed"], 1e-9)
		require.InDelta(t, 1.5, repo.audits[0].DetailJSON["rebate_balance_deducted"], 1e-9)
	})

	t.Run("DisableOwnerUserAndReclaim combines owner refund and rebate deduction into ONE net owner sync", func(t *testing.T) {
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			disableResult: &SubsiteDisableAndReclaimResult{
				UserID:                targetID,
				Status:                StatusDisabled,
				ReclaimMode:           SubsiteDisableReclaimModeOwnerFunded,
				BalanceDeducted:       100,
				DebtOffset:            0,
				OwnerRefunded:         100,
				RebateReversed:        3.0,
				RebateBalanceDeducted: 3.0,
				IdempotentReplay:      false,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cache: liveCache}, invalidator, nil)

		res, err := consoleSvc.DisableOwnerUserAndReclaim(ctx, sub, ownerID, targetID, SubsiteDisableAndReclaimInput{
			ReclaimMode: SubsiteDisableReclaimModeOwnerFunded, Reason: "ban + reclaim", IdempotencyKey: "k-dr-1",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
		// Target (-100) + single combined owner net (+97) = 2 live balance sync calls (never separate DEL + DECRBYFLOAT).
		require.Equal(t, 2, liveCache.invalidateCalls)
		require.Zero(t, liveCache.deductCalls)
		require.Contains(t, liveCache.invalidatedUserIDs, ownerID)
		require.Contains(t, liveCache.invalidatedUserIDs, targetID)
		require.Contains(t, invalidator.userIDs, ownerID)
		require.Len(t, repo.audits, 1)
		require.InDelta(t, 3.0, repo.audits[0].DetailJSON["rebate_reversed"], 1e-9)
	})

	t.Run("Merge-settlement mode: positive owner net delta (+97) invalidates once with ZERO relative DECRBYFLOAT", func(t *testing.T) {
		mergeCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                 targetID,
				DeductedAmount:         100,
				BeforeBalance:          100,
				AfterBalance:           0,
				TargetSpendableBalance: 0,
				DebtOffset:             0,
				OwnerRefunded:          100,
				RebateReversed:         3.0,
				RebateBalanceDeducted:  3.0,
				IdempotentReplay:       false,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCache}, invalidator, nil)

		_, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 100, Reason: "merge positive net", IdempotencyKey: "k-merge-pos",
		}, "127.0.0.1")
		require.NoError(t, err)
		// Target clamped via SetUserBalanceIfLower; owner gets ONE positive InvalidateUserBalance (DEL) and ZERO DeductUserBalance!
		require.Equal(t, 1, liveCache.setLowerCalls)
		require.Equal(t, targetID, liveCache.setLowerUserID)
		require.Equal(t, 1, liveCache.invalidateCalls)
		require.Equal(t, []int64{ownerID}, liveCache.invalidatedUserIDs)
		require.Zero(t, liveCache.deductCalls)
		require.Contains(t, invalidator.userIDs, ownerID)
	})

	t.Run("Merge-settlement mode: negative owner net delta (-2) deducts ONLY net delta without deleting cache", func(t *testing.T) {
		mergeCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                 targetID,
				DeductedAmount:         100,
				TargetSpendableBalance: 0,
				DebtOffset:             99,
				OwnerRefunded:          1.0,
				RebateReversed:         3.0,
				RebateBalanceDeducted:  3.0,
				IdempotentReplay:       false,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCache}, invalidator, nil)

		_, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 100, Reason: "merge negative net", IdempotencyKey: "k-merge-neg",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.Zero(t, liveCache.invalidateCalls, "must never DEL owner balance cache when net delta < 0 under merge settlement")
		require.Equal(t, 1, liveCache.deductCalls)
		require.Equal(t, ownerID, liveCache.deductUserID)
		require.InDelta(t, 2.0, liveCache.deductAmount, 1e-9, "must deduct exact net 3.0 - 1.0 = 2.0")
		require.Contains(t, invalidator.userIDs, ownerID)
	})

	t.Run("Merge-settlement mode: exact offset (ownerRefunded == rebateBalanceDeducted) skips owner balance cache mutation but still invalidates auth cache", func(t *testing.T) {
		mergeCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                 targetID,
				DeductedAmount:         100,
				TargetSpendableBalance: 0,
				DebtOffset:             97,
				OwnerRefunded:          3.0,
				RebateReversed:         3.0,
				RebateBalanceDeducted:  3.0,
				IdempotentReplay:       false,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCache}, invalidator, nil)

		_, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 100, Reason: "exact net zero", IdempotencyKey: "k-merge-zero",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.Zero(t, liveCache.invalidateCalls)
		require.Zero(t, liveCache.deductCalls)
		require.Contains(t, invalidator.userIDs, ownerID)
	})

	t.Run("IdempotentReplay never re-syncs balance deduction or duplicates audit, but refreshes owner auth cache when debt_offset > 0", func(t *testing.T) {
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                targetID,
				DeductedAmount:        0,
				DebtOffset:            100,
				OwnerRefunded:         0,
				RebateReversed:        3.0,
				RebateBalanceDeducted: 3.0,
				IdempotentReplay:      true,
			},
			disableResult: &SubsiteDisableAndReclaimResult{
				UserID:                targetID,
				Status:                StatusDisabled,
				ReclaimMode:           SubsiteDisableReclaimModeOwnerFunded,
				BalanceDeducted:       0,
				DebtOffset:            100,
				OwnerRefunded:         0,
				RebateReversed:        3.0,
				RebateBalanceDeducted: 3.0,
				IdempotentReplay:      true,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cache: liveCache}, invalidator, nil)

		res, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 100, Reason: "replay", IdempotencyKey: "k-rev-replay",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.True(t, res.IdempotentReplay)
		require.Zero(t, liveCache.invalidateCalls)
		require.Zero(t, liveCache.adjustCalls)
		require.Zero(t, liveCache.deductCalls)
		require.Contains(t, invalidator.userIDs, ownerID, "idempotent replay with debt_offset > 0 must refresh owner auth cache")
		require.Empty(t, repo.audits)

		invalidator.userIDs = nil
		dRes, err := consoleSvc.DisableOwnerUserAndReclaim(ctx, sub, ownerID, targetID, SubsiteDisableAndReclaimInput{
			ReclaimMode: SubsiteDisableReclaimModeOwnerFunded, Reason: "replay", IdempotencyKey: "k-dr-replay",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.True(t, dRes.IdempotentReplay)
		require.Zero(t, liveCache.invalidateCalls)
		require.Zero(t, liveCache.adjustCalls)
		require.Zero(t, liveCache.deductCalls)
		require.Contains(t, invalidator.userIDs, ownerID, "disable-reclaim replay with debt_offset > 0 must refresh owner auth cache")
		require.Empty(t, repo.audits)

		// Pure Tier-2 forfeit replay (debt_offset == 0, owner_refunded == 0) does NOT touch owner auth cache.
		invalidator.userIDs = nil
		repo.balResult.DebtOffset = 0
		_, err = consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 100, Reason: "forfeit replay", IdempotencyKey: "k-forfeit-replay",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.NotContains(t, invalidator.userIDs, ownerID)
	})

	t.Run("P1-3 IdempotentReplay under merge-settlement clamps ownerUserID via SetBalanceCacheAtMost and never DELs", func(t *testing.T) {
		mergeCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
		ownerBalNegNet := 48.0
		ownerBalDebtOnly := 97.0
		ownerBalPos := 130.0

		// Case 1: Original tx had ownerRefunded=1, offlineRebateBalDeducted=3 (true net = -2).
		// On replay, RebateBalanceDeducted is absent; MUST clamp owner via SetUserBalanceIfLower(48.0)
		// instead of computing bogus +1.0 relative delta and DEL-ing in-flight deductions.
		liveCache1 := &liveBalanceAdjustmentCacheStub{}
		invalidator1 := &authCacheInvalidatorStub{}
		repo1 := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                 targetID,
				DeductedAmount:         100,
				TargetSpendableBalance: 0,
				OwnerBalance:           &ownerBalNegNet,
				DebtOffset:             99,
				OwnerRefunded:          1.0,
				IdempotentReplay:       true,
			},
			disableResult: &SubsiteDisableAndReclaimResult{
				UserID:                 targetID,
				Status:                 StatusDisabled,
				ReclaimMode:            SubsiteDisableReclaimModeOwnerFunded,
				BalanceDeducted:        100,
				TargetSpendableBalance: 0,
				OwnerBalance:           &ownerBalNegNet,
				DebtOffset:             99,
				OwnerRefunded:          1.0,
				IdempotentReplay:       true,
			},
		}
		subSvc1 := NewSubsiteService(repo1, nil, nil, nil, nil, nil)
		consoleSvc1 := NewSubsiteConsoleService(subSvc1, nil, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCache1}, invalidator1, nil)

		res1, err := consoleSvc1.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 100, Reason: "replay neg net", IdempotencyKey: "k-p13-neg",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.True(t, res1.IdempotentReplay)
		require.Zero(t, liveCache1.invalidateCalls, "replay must NEVER DEL owner balance cache in merge-settlement mode")
		require.Zero(t, liveCache1.deductCalls)
		require.Equal(t, 2, liveCache1.setLowerCalls, "target + owner must both be monotonically clamped")
		require.Equal(t, ownerID, liveCache1.setLowerUserID)
		require.InDelta(t, ownerBalNegNet, liveCache1.setLowerBalance, 1e-9)
		require.Contains(t, invalidator1.userIDs, ownerID)

		// Same check for DisableOwnerUserAndReclaim replay.
		liveCacheDR := &liveBalanceAdjustmentCacheStub{}
		invalidatorDR := &authCacheInvalidatorStub{}
		consoleSvcDR := NewSubsiteConsoleService(subSvc1, nil, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCacheDR}, invalidatorDR, nil)
		dRes, err := consoleSvcDR.DisableOwnerUserAndReclaim(ctx, sub, ownerID, targetID, SubsiteDisableAndReclaimInput{
			ReclaimMode: SubsiteDisableReclaimModeOwnerFunded, Reason: "replay dr neg", IdempotencyKey: "k-p13-dr-neg",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.True(t, dRes.IdempotentReplay)
		require.Zero(t, liveCacheDR.invalidateCalls)
		require.Zero(t, liveCacheDR.deductCalls)
		require.Equal(t, 2, liveCacheDR.setLowerCalls)
		require.Equal(t, ownerID, liveCacheDR.setLowerUserID)
		require.InDelta(t, ownerBalNegNet, liveCacheDR.setLowerBalance, 1e-9)
		require.Contains(t, invalidatorDR.userIDs, ownerID)

		// Case 2: OwnerRefunded=0, DebtOffset=100 (original tx debited $3 rebate from owner balance):
		// replay MUST NOT skip clamping owner down to 97.0!
		liveCache2 := &liveBalanceAdjustmentCacheStub{}
		repo2 := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:           targetID,
				DeductedAmount:   0,
				OwnerBalance:     &ownerBalDebtOnly,
				DebtOffset:       100,
				OwnerRefunded:    0,
				IdempotentReplay: true,
			},
		}
		consoleSvc2 := NewSubsiteConsoleService(NewSubsiteService(repo2, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCache2}, &authCacheInvalidatorStub{}, nil)
		_, err = consoleSvc2.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 100, Reason: "replay debt only", IdempotencyKey: "k-p13-debt",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.Zero(t, liveCache2.invalidateCalls)
		require.Equal(t, 1, liveCache2.setLowerCalls)
		require.Equal(t, ownerID, liveCache2.setLowerUserID)
		require.InDelta(t, ownerBalDebtOnly, liveCache2.setLowerBalance, 1e-9)

		// Case 3: Positive OwnerRefunded=30 replay also uses SetBalanceCacheAtMost instead of DEL.
		liveCache3 := &liveBalanceAdjustmentCacheStub{}
		repo3 := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                 targetID,
				DeductedAmount:         30,
				TargetSpendableBalance: 0,
				OwnerBalance:           &ownerBalPos,
				OwnerRefunded:          30,
				IdempotentReplay:       true,
			},
		}
		consoleSvc3 := NewSubsiteConsoleService(NewSubsiteService(repo3, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCache3}, &authCacheInvalidatorStub{}, nil)
		_, err = consoleSvc3.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 30, Reason: "replay pos", IdempotencyKey: "k-p13-pos",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.Zero(t, liveCache3.invalidateCalls)
		require.Equal(t, 2, liveCache3.setLowerCalls)
		require.Equal(t, ownerID, liveCache3.setLowerUserID)
		require.InDelta(t, ownerBalPos, liveCache3.setLowerBalance, 1e-9)
	})

	t.Run("P1-3 IdempotentReplay legacy mode invalidates positive owner refund instead of clamping", func(t *testing.T) {
		ownerBalPos := 130.0
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:           targetID,
				DeductedAmount:   0,
				OwnerBalance:     &ownerBalPos,
				OwnerRefunded:    30,
				IdempotentReplay: true,
			},
		}
		consoleSvc := NewSubsiteConsoleService(NewSubsiteService(repo, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, &BillingCacheService{cache: liveCache}, invalidator, nil)
		_, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 30, Reason: "legacy replay pos", IdempotencyKey: "k-p13-legacy-pos",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.Equal(t, 1, liveCache.invalidateCalls, "legacy mode must invalidate owner balance cache so positive credit reloads from DB")
		require.Equal(t, []int64{ownerID}, liveCache.invalidatedUserIDs)
		require.Zero(t, liveCache.setLowerCalls)
		require.Contains(t, invalidator.userIDs, ownerID)
	})
}
