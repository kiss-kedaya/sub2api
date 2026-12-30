package service

import (
	"context"
	"fmt"
	"strings"
)

const (
	// ErrCodeSubsiteUserNotDeletable is the machine-readable 409 error reason
	// returned when a subsite user fails one or more zero-footprint soft-delete checks.
	ErrCodeSubsiteUserNotDeletable = "SUBSITE_USER_NOT_DELETABLE"

	// Machine-readable soft-delete block reasons (shared by list DTOs and DELETE 409).
	SoftDeleteBlockNonUserRole          = "non_user_role"
	SoftDeleteBlockSubsiteOwner         = "subsite_owner"
	SoftDeleteBlockOwnsSubsite          = "owns_subsite"
	SoftDeleteBlockNonZeroBalance       = "non_zero_balance"
	SoftDeleteBlockNonZeroFrozenBalance = "non_zero_frozen_balance"
	SoftDeleteBlockHasRecharged         = "has_recharged"
	SoftDeleteBlockHasDebt              = "has_debt"
	SoftDeleteBlockHasPendingSettlement = "has_pending_settlement"
	SoftDeleteBlockHasBonusWallet       = "has_bonus_wallet"
	SoftDeleteBlockHasBonusLedger       = "has_bonus_ledger"
	SoftDeleteBlockHasPaymentOrders     = "has_payment_orders"
	SoftDeleteBlockHasCryptoDeposits    = "has_crypto_deposits"
	SoftDeleteBlockHasRedeemCodes       = "has_redeem_codes"
	SoftDeleteBlockHasUsageLogs         = "has_usage_logs"
	SoftDeleteBlockHasSubscriptions     = "has_subscriptions"
	SoftDeleteBlockHasTeams             = "has_teams"
	SoftDeleteBlockHasCommissionRecords = "has_commission_records"
	SoftDeleteBlockHasClawbackRecords   = "has_clawback_records"
	SoftDeleteBlockHasAffiliateRecords  = "has_affiliate_records"
	SoftDeleteBlockHasWithdrawals       = "has_withdrawals"
	SoftDeleteBlockHasInvoices          = "has_invoices"
	SoftDeleteBlockCheckUnavailable     = "eligibility_check_unavailable"
)

// SubsiteUserNotDeletableError is returned when a subsite user cannot be safely
// soft-deleted because one or more balance/billing/activity invariants failed.
type SubsiteUserNotDeletableError struct {
	Reasons []string
}

func (e *SubsiteUserNotDeletableError) Error() string {
	if e == nil || len(e.Reasons) == 0 {
		return "This user account cannot be deleted"
	}
	return fmt.Sprintf("This user account cannot be deleted (%s)", strings.Join(e.Reasons, ", "))
}

// SubsiteUserSoftDeleteResult summarizes the committed atomic soft-delete so the
// service can invalidate all revoked API key auth caches and record audit logs.
type SubsiteUserSoftDeleteResult struct {
	UserID            int64
	Email             string
	RevokedKeyHashes  []string
	RevokedKeyStrings []string
	RevokedKeysCount  int
}

// SubsiteUserLifecycleRepository is an optional SubsiteRepository extension
// providing serialized, transaction-safe zombie/test-account soft-deletion.
type SubsiteUserLifecycleRepository interface {
	SoftDeleteSubsiteUserAtomic(
		ctx context.Context,
		subsiteID, ownerUserID, targetUserID int64,
	) (*SubsiteUserSoftDeleteResult, error)
}

// SoftDeleteOwnerUser safely soft-deletes a zero-balance, zero-recharge, zero-usage
// test/zombie user belonging strictly to this subsite, atomically revoking their API
// keys and cleaning up auth identities under a per-(subsite, user) advisory lock +
// FOR UPDATE row lock, then invalidating all auth caches post-commit.
func (s *SubsiteConsoleService) SoftDeleteOwnerUser(
	ctx context.Context,
	subsite *Subsite,
	targetUserID int64,
) (*SubsiteUserSoftDeleteResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if targetUserID <= 0 {
		return nil, ErrSubsiteUserNotMember
	}
	if targetUserID == subsite.OwnerUserID {
		return nil, &SubsiteUserNotDeletableError{Reasons: []string{SoftDeleteBlockSubsiteOwner}}
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}

	lifecycleRepo, ok := repo.(SubsiteUserLifecycleRepository)
	if !ok || lifecycleRepo == nil {
		return nil, ErrServiceUnavailable
	}

	res, err := lifecycleRepo.SoftDeleteSubsiteUserAtomic(ctx, subsite.ID, subsite.OwnerUserID, targetUserID)
	if err != nil {
		return nil, err
	}

	// Post-commit auth cache invalidation for every revoked API key and the user.
	if s.authCache != nil && res != nil {
		for _, h := range res.RevokedKeyHashes {
			if h != "" {
				s.authCache.InvalidateAuthCacheByHash(ctx, h)
			}
		}
		for _, plain := range res.RevokedKeyStrings {
			if plain != "" {
				s.authCache.InvalidateAuthCacheByKey(ctx, plain)
			}
		}
		s.authCache.InvalidateAuthCacheByUserID(ctx, targetUserID)
	}
	if s.subsiteService != nil {
		s.subsiteService.InvalidateUserSubsiteCache(targetUserID)
	}
	return res, nil
}
