//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type stubUnifiedAffiliateRepo struct {
	AffiliateRepository
	summary          *AffiliateSummary
	mergeResult      *AffiliateWalletMergeResult
	mergeCalls       []int64
	thawCalls        []int64
	transferErr      error
	transferQuotaRes float64
	transferBalRes   float64
}

func (s *stubUnifiedAffiliateRepo) EnsureUserAffiliate(_ context.Context, userID int64) (*AffiliateSummary, error) {
	if s.summary != nil {
		return s.summary, nil
	}
	return &AffiliateSummary{UserID: userID, AffCode: "TESTCODE"}, nil
}

func (s *stubUnifiedAffiliateRepo) ThawFrozenQuota(_ context.Context, userID int64) (float64, error) {
	s.thawCalls = append(s.thawCalls, userID)
	return 0, nil
}

func (s *stubUnifiedAffiliateRepo) ListInvitees(_ context.Context, _ int64, _ int) ([]AffiliateInvitee, error) {
	return []AffiliateInvitee{}, nil
}

func (s *stubUnifiedAffiliateRepo) ListUserAffiliateCodes(_ context.Context, _ int64) ([]UserAffiliateCode, error) {
	return []UserAffiliateCode{}, nil
}

func (s *stubUnifiedAffiliateRepo) CountUserAffiliateCodes(_ context.Context, _ int64) (int, error) {
	return 0, nil
}

func (s *stubUnifiedAffiliateRepo) ListAffiliateCodeStats(_ context.Context, _ int64) (map[string]AffiliateCodeStat, error) {
	return map[string]AffiliateCodeStat{}, nil
}

func (s *stubUnifiedAffiliateRepo) TransferQuotaToBalance(_ context.Context, _ int64) (float64, float64, error) {
	if s.transferErr != nil {
		return 0, 0, s.transferErr
	}
	return s.transferQuotaRes, s.transferBalRes, nil
}

func (s *stubUnifiedAffiliateRepo) MergeOwnerAffiliateWalletIntoSubsiteAtomic(_ context.Context, ownerUserID int64) (*AffiliateWalletMergeResult, error) {
	s.mergeCalls = append(s.mergeCalls, ownerUserID)
	if s.mergeResult != nil {
		return s.mergeResult, nil
	}
	return &AffiliateWalletMergeResult{OwnerUserID: ownerUserID}, nil
}

func (s *stubUnifiedAffiliateRepo) MergeAllActiveSubsiteOwnerAffiliateWallets(_ context.Context) (*AffiliateBatchWalletMergeResult, error) {
	return &AffiliateBatchWalletMergeResult{ScannedOwners: 1, MergedOwners: 1}, nil
}

type stubSubsiteThawRepo struct {
	SubsiteRepository
	subsite      *Subsite
	wallet       *SubsiteWallet
	thawCalls    []int64
	approvedSubs []int64
}

func (s *stubSubsiteThawRepo) GetSubsiteByID(_ context.Context, _ int64) (*Subsite, error) {
	return s.subsite, nil
}

func (s *stubSubsiteThawRepo) GetSubsiteByOwnerUserID(_ context.Context, _ int64) (*Subsite, error) {
	if s.subsite == nil {
		return nil, ErrSubsiteNotFound
	}
	return s.subsite, nil
}

func (s *stubSubsiteThawRepo) GetUserSubsiteID(_ context.Context, _ int64) (*int64, error) {
	return nil, nil
}

func (s *stubSubsiteThawRepo) CreateAuditLog(_ context.Context, _ *SubsiteAuditLog) error {
	return nil
}

func (s *stubSubsiteThawRepo) UpdateSubsiteStatus(_ context.Context, subsiteID int64, status string, _ *int64, _ *string) (*Subsite, error) {
	s.approvedSubs = append(s.approvedSubs, subsiteID)
	cp := *s.subsite
	cp.Status = status
	return &cp, nil
}

func (s *stubSubsiteThawRepo) ListDomainsBySubsiteID(_ context.Context, _ int64) ([]SubsiteDomain, error) {
	return []SubsiteDomain{}, nil
}

func (s *stubSubsiteThawRepo) EnsureWallet(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	if s.wallet != nil {
		return s.wallet, nil
	}
	return &SubsiteWallet{SubsiteID: subsiteID}, nil
}

func (s *stubSubsiteThawRepo) ThawDueCommissionsForSubsiteAtomic(_ context.Context, subsiteID int64, _ time.Time, _ int) (*SubsiteThawResult, error) {
	s.thawCalls = append(s.thawCalls, subsiteID)
	return &SubsiteThawResult{ThawedCount: 1}, nil
}

func TestAffiliateService_GetAffiliateDetail_UnifiedModeAndLazyMergeThaw(t *testing.T) {
	ctx := context.Background()

	t.Run("active subsite owner gets wallet_mode=subsite, runs lazy merge and subsite thaw", func(t *testing.T) {
		affRepo := &stubUnifiedAffiliateRepo{
			summary: &AffiliateSummary{
				UserID:               10,
				AffCode:              "OWNER10",
				AffHistoryQuota:      42.5,
				AffPendingWithdrawal: 0,
				AffTotalWithdrawn:    0,
			},
			mergeResult: &AffiliateWalletMergeResult{
				OwnerUserID: 10,
				SubsiteID:   7,
				Merged:      true,
			},
		}
		subRepo := &stubSubsiteThawRepo{
			subsite: &Subsite{ID: 7, OwnerUserID: 10, Status: SubsiteStatusActive},
		}
		affSvc := NewAffiliateService(affRepo, nil, nil, nil)
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, affSvc)
		affSvc.SetSubsiteService(subSvc)

		detail, err := affSvc.GetAffiliateDetail(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, AffiliateWalletModeSubsite, detail.WalletMode)
		require.NotNil(t, detail.UnifiedSubsiteID)
		require.Equal(t, int64(7), *detail.UnifiedSubsiteID)
		require.Equal(t, []int64{10}, affRepo.mergeCalls)
		require.Empty(t, affRepo.thawCalls, "unified subsite owner must thaw via subsite thawer, not user_affiliates")
		require.Equal(t, []int64{7}, subRepo.thawCalls)
	})

	t.Run("normal user gets wallet_mode=affiliate, omits unified_subsite_id, and runs user_affiliates thaw", func(t *testing.T) {
		affRepo := &stubUnifiedAffiliateRepo{
			summary: &AffiliateSummary{
				UserID:               20,
				AffCode:              "USER20",
				AffQuota:             12.0,
				AffPendingWithdrawal: 5.0,
				AffTotalWithdrawn:    10.0,
			},
			mergeResult: &AffiliateWalletMergeResult{OwnerUserID: 20, SubsiteID: 0},
		}
		affSvc := NewAffiliateService(affRepo, nil, nil, nil)

		detail, err := affSvc.GetAffiliateDetail(ctx, 20)
		require.NoError(t, err)
		require.Equal(t, AffiliateWalletModeAffiliate, detail.WalletMode)
		require.Nil(t, detail.UnifiedSubsiteID)
		require.InDelta(t, 5.0, detail.AffPendingWithdrawal, 1e-9)
		require.InDelta(t, 10.0, detail.AffTotalWithdrawn, 1e-9)
		require.Equal(t, []int64{20}, affRepo.thawCalls)
	})
}

func TestAffiliateService_TransferAffiliateQuota_UnifiedOwnerTriggersLazyMerge(t *testing.T) {
	ctx := context.Background()
	affRepo := &stubUnifiedAffiliateRepo{
		transferErr: ErrAffiliateWalletUnifiedToSubsite,
		mergeResult: &AffiliateWalletMergeResult{OwnerUserID: 10, SubsiteID: 7, Merged: true},
	}
	affSvc := NewAffiliateService(affRepo, nil, nil, nil)

	_, _, err := affSvc.TransferAffiliateQuota(ctx, 10)
	require.ErrorIs(t, err, ErrAffiliateWalletUnifiedToSubsite)
	require.Equal(t, []int64{10}, affRepo.mergeCalls)
}

func TestSubsiteService_ApproveSubsite_TriggersTx2AffiliateMerge(t *testing.T) {
	ctx := context.Background()
	affRepo := &stubUnifiedAffiliateRepo{
		mergeResult: &AffiliateWalletMergeResult{OwnerUserID: 10, SubsiteID: 7, Merged: true},
	}
	affSvc := NewAffiliateService(affRepo, nil, nil, nil)
	subRepo := &stubSubsiteThawRepo{
		subsite: &Subsite{ID: 7, OwnerUserID: 10, Status: SubsiteStatusPending},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, affSvc)

	sub, err := subSvc.ApproveSubsite(ctx, 7, 1, "approved")
	require.NoError(t, err)
	require.Equal(t, SubsiteStatusActive, sub.Status)
	require.Equal(t, []int64{7}, subRepo.approvedSubs)
	require.Equal(t, []int64{10}, affRepo.mergeCalls)
}

func TestSubsiteConsoleService_WalletHooks_RunLazyMergeAndThaw(t *testing.T) {
	ctx := context.Background()
	affRepo := &stubUnifiedAffiliateRepo{
		mergeResult: &AffiliateWalletMergeResult{OwnerUserID: 10, SubsiteID: 7, Merged: false},
	}
	affSvc := NewAffiliateService(affRepo, nil, nil, nil)
	subRepo := &stubSubsiteThawRepo{
		subsite: &Subsite{ID: 7, OwnerUserID: 10, Status: SubsiteStatusActive},
		wallet:  &SubsiteWallet{SubsiteID: 7, AvailableCommission: 15.0},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, affSvc)
	console := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	cfg, err := console.GetOwnerAffiliateConfig(ctx, subRepo.subsite)
	require.NoError(t, err)
	require.InDelta(t, 15.0, cfg.AvailableCommission, 1e-9)
	require.Equal(t, []int64{10}, affRepo.mergeCalls)
	require.Equal(t, []int64{7}, subRepo.thawCalls)
}

func TestSettingService_AffiliateWithdrawalDefaults(t *testing.T) {
	ctx := context.Background()
	var nilSvc *SettingService
	require.False(t, nilSvc.IsAffiliateWithdrawalEnabled(ctx), "affiliate_withdrawal_enabled must default false (blue-green safe)")
	require.InDelta(t, 10.0, nilSvc.GetAffiliateMinWithdrawalAmount(ctx), 1e-9)
}
