//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type stubUnifiedAffiliateRepo struct {
	AffiliateRepository
	summary          *AffiliateSummary
	afterMerge       *AffiliateSummary
	mergeResult      *AffiliateWalletMergeResult
	mergeCalls       []int64
	thawCalls        []int64
	transferErr      error
	transferQuotaRes float64
	transferBalRes   float64
}

func (s *stubUnifiedAffiliateRepo) EnsureUserAffiliate(_ context.Context, userID int64) (*AffiliateSummary, error) {
	if len(s.mergeCalls) > 0 && s.afterMerge != nil {
		return s.afterMerge, nil
	}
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
	subsite          *Subsite
	wallet           *SubsiteWallet
	userSubsiteID    *int64
	ownerLookupCalls []int64
	thawCalls        []int64
	approvedSubs     []int64
}

func (s *stubSubsiteThawRepo) GetSubsiteByID(_ context.Context, _ int64) (*Subsite, error) {
	return s.subsite, nil
}

func (s *stubSubsiteThawRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	s.ownerLookupCalls = append(s.ownerLookupCalls, ownerUserID)
	if s.subsite == nil {
		return nil, ErrSubsiteNotFound
	}
	return s.subsite, nil
}

func (s *stubSubsiteThawRepo) GetUserSubsiteID(_ context.Context, _ int64) (*int64, error) {
	return s.userSubsiteID, nil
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

	t.Run("active subsite owner with zero residual balance skips merge write tx on read hot path", func(t *testing.T) {
		affRepo := &stubUnifiedAffiliateRepo{
			summary: &AffiliateSummary{
				UserID:               10,
				AffCode:              "OWNER10",
				AffQuota:             0,
				AffFrozenQuota:       0,
				AffHistoryQuota:      42.5,
				AffPendingWithdrawal: 0,
				AffTotalWithdrawn:    0,
			},
			mergeResult: &AffiliateWalletMergeResult{
				OwnerUserID: 10,
				SubsiteID:   7,
				Merged:      false,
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
		require.Equal(t, []int64{10}, subRepo.ownerLookupCalls)
		require.Empty(t, affRepo.mergeCalls, "must skip merge write tx + advisory lock when aff_quota and aff_frozen_quota are zero")
		require.Empty(t, affRepo.thawCalls, "unified subsite owner must thaw via subsite thawer, not user_affiliates")
		require.Equal(t, []int64{7}, subRepo.thawCalls)
	})

	t.Run("active subsite owner with residual aff_quota runs lazy merge and refreshes summary", func(t *testing.T) {
		affRepo := &stubUnifiedAffiliateRepo{
			summary: &AffiliateSummary{
				UserID:          10,
				AffCode:         "OWNER10",
				AffQuota:        12.5,
				AffFrozenQuota:  0,
				AffHistoryQuota: 42.5,
			},
			afterMerge: &AffiliateSummary{
				UserID:          10,
				AffCode:         "OWNER10",
				AffQuota:        0,
				AffFrozenQuota:  0,
				AffHistoryQuota: 42.5,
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
		require.Zero(t, detail.AffQuota, "post-merge refreshed summary must show 0 aff_quota")
		require.Equal(t, []int64{7}, subRepo.thawCalls)
	})

	t.Run("normal main-site user with zero frozen skips both merge and thaw write txs", func(t *testing.T) {
		affRepo := &stubUnifiedAffiliateRepo{
			summary: &AffiliateSummary{
				UserID:               20,
				AffCode:              "USER20",
				AffQuota:             12.0,
				AffFrozenQuota:       0,
				AffPendingWithdrawal: 5.0,
				AffTotalWithdrawn:    10.0,
			},
		}
		subRepo := &stubSubsiteThawRepo{subsite: nil}
		affSvc := NewAffiliateService(affRepo, nil, nil, nil)
		subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, affSvc)
		affSvc.SetSubsiteService(subSvc)

		detail, err := affSvc.GetAffiliateDetail(ctx, 20)
		require.NoError(t, err)
		require.Equal(t, AffiliateWalletModeAffiliate, detail.WalletMode)
		require.Nil(t, detail.UnifiedSubsiteID)
		require.InDelta(t, 5.0, detail.AffPendingWithdrawal, 1e-9)
		require.InDelta(t, 10.0, detail.AffTotalWithdrawn, 1e-9)
		require.Empty(t, affRepo.mergeCalls, "normal main-site user must never open merge write tx")
		require.Empty(t, affRepo.thawCalls, "normal user with zero frozen quota must skip thaw write tx")
	})

	t.Run("normal main-site user with frozen quota runs user_affiliates thaw without merge", func(t *testing.T) {
		affRepo := &stubUnifiedAffiliateRepo{
			summary: &AffiliateSummary{
				UserID:         21,
				AffCode:        "USER21",
				AffQuota:       2.0,
				AffFrozenQuota: 8.0,
			},
		}
		affSvc := NewAffiliateService(affRepo, nil, nil, nil)

		detail, err := affSvc.GetAffiliateDetail(ctx, 21)
		require.NoError(t, err)
		require.Equal(t, AffiliateWalletModeAffiliate, detail.WalletMode)
		require.Empty(t, affRepo.mergeCalls)
		require.Equal(t, []int64{21}, affRepo.thawCalls)
	})

	t.Run("subsite end-user via tenant context or subsite_id binding hides main-site wallet/withdrawal fields (white-label)", func(t *testing.T) {
		subID := int64(7)
		cases := []struct {
			name   string
			reqCtx context.Context
			bound  *int64
		}{
			{
				name:   "active subsite tenant context",
				reqCtx: WithSubsiteTenant(ctx, &SubsiteTenant{ID: 7, OwnerUserID: 10, Status: SubsiteStatusActive}),
				bound:  nil,
			},
			{
				name:   "user bound to subsite_id on main host",
				reqCtx: ctx,
				bound:  &subID,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				affRepo := &stubUnifiedAffiliateRepo{
					summary: &AffiliateSummary{
						UserID:               30,
						AffCode:              "SUBUSER30",
						AffQuota:             5.0,
						AffFrozenQuota:       3.0,
						AffPendingWithdrawal: 99.0,
						AffTotalWithdrawn:    88.0,
					},
				}
				subRepo := &stubSubsiteThawRepo{
					subsite:       &Subsite{ID: 7, OwnerUserID: 10, Status: SubsiteStatusActive},
					userSubsiteID: tc.bound,
				}
				affSvc := NewAffiliateService(affRepo, nil, nil, nil)
				subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, affSvc)
				affSvc.SetSubsiteService(subSvc)

				detail, err := affSvc.GetAffiliateDetail(tc.reqCtx, 30)
				require.NoError(t, err)
				require.Empty(t, detail.WalletMode)
				require.Nil(t, detail.UnifiedSubsiteID)
				require.Zero(t, detail.AffPendingWithdrawal)
				require.Zero(t, detail.AffTotalWithdrawn)
				require.Empty(t, subRepo.ownerLookupCalls, "subsite end-user must skip GetSubsiteByOwnerUserID")
				require.Empty(t, affRepo.mergeCalls, "subsite end-user must never invoke MergeOwnerAffiliateWallet")
				require.Equal(t, []int64{30}, affRepo.thawCalls)

				rawJSON, jErr := json.Marshal(detail)
				require.NoError(t, jErr)
				var payload map[string]any
				require.NoError(t, json.Unmarshal(rawJSON, &payload))
				require.NotContains(t, payload, "wallet_mode")
				require.NotContains(t, payload, "unified_subsite_id")
				require.NotContains(t, payload, "aff_pending_withdrawal")
				require.NotContains(t, payload, "aff_total_withdrawn")
			})
		}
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
