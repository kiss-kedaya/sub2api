package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	"github.com/shopspring/decimal"
)

// ErrPayoutStepUpAborted signals that a handler-level Step-Up enforcer has
// already written the HTTP 403 STEP_UP_REQUIRED response and aborted the context.
var ErrPayoutStepUpAborted = errors.New("payout step-up response already written")

// AffiliateUnifiedWalletSummary exposes the subsite owner's unified commission
// wallet snapshot on GET /api/v1/user/aff when wallet_mode == "subsite".
type AffiliateUnifiedWalletSummary struct {
	AvailableCommission float64 `json:"available_commission"`
	FrozenCommission    float64 `json:"frozen_commission"`
	PendingWithdrawal   float64 `json:"pending_withdrawal"`
	TotalWithdrawn      float64 `json:"total_withdrawn"`
	PaidWithdrawn       float64 `json:"paid_withdrawn"`
	ClawbackDeducted    float64 `json:"clawback_deducted"`
	DebtBalance         float64 `json:"debt_balance"`
}

// AffiliateWithdrawalUserSnapshot aggregates lightweight withdrawal status and
// debt telemetry for GET /api/v1/user/aff on main-site accounts.
type AffiliateWithdrawalUserSnapshot struct {
	HasWithdrawalHistory         bool
	DebtBalance                  float64
	PaidWithdrawn                float64
	ClawbackDeducted             float64
	LegacyPendingWithdrawalCount int64
	UnifiedWalletSummary         *AffiliateUnifiedWalletSummary
}

// AffiliateWithdrawalPreflightState holds non-consuming preflight state checked
// before burning single-use email/TOTP verification codes on withdrawal submit.
type AffiliateWithdrawalPreflightState struct {
	HasNonClosedSubsite bool
	LiveDebtBalance     decimal.Decimal
	EffectiveAvailable  decimal.Decimal
	PayoutAccount       *SubsitePayoutAccount
}

// CreateAffiliateWithdrawalInput carries user inputs for POST /api/v1/user/aff/withdrawals.
type CreateAffiliateWithdrawalInput struct {
	Amount                float64
	PayoutMethod          string
	OwnerNote             string
	IdempotencyKey        string
	ExpectedPayoutVersion string
	VerifyMethod          string
	VerifyCode            string
	EmailCodeProvided     bool
}

// CreateAffiliateWithdrawalAtomicInput carries validated inputs into the atomic DB tx.
type CreateAffiliateWithdrawalAtomicInput struct {
	OwnerUserID           int64
	RequestNo             string
	IdempotencyKey        string
	Amount                decimal.Decimal
	MinAmount             decimal.Decimal
	PayoutMethod          string
	OwnerNote             string
	ExpectedPayoutVersion string
	AutoApprove           bool
}

// CreateAffiliateWithdrawalAtomicResult holds the committed affiliate withdrawal
// and the post-mutation wallet snapshot mapped to the shared PayoutWallet shape.
type CreateAffiliateWithdrawalAtomicResult struct {
	Withdrawal       *SubsiteWithdrawalRequest
	Wallet           *SubsiteWallet
	OwnerBalance     float64
	IdempotentReplay bool
}

// CancelAffiliateWithdrawalAtomicResult holds the committed cancellation result
// plus post-commit cache synchronization details when negative user balance was offset.
type CancelAffiliateWithdrawalAtomicResult struct {
	Withdrawal        *SubsiteWithdrawalRequest
	Wallet            *SubsiteWallet
	OwnerBalance      float64
	BalanceOffset     float64
	RoutedToSubsiteID int64
}

// RejectWithdrawalAtomicResult holds the committed admin rejection result plus
// post-commit cache synchronization details for affiliate negative-balance offsets.
type RejectWithdrawalAtomicResult struct {
	Withdrawal        *SubsiteWithdrawalRequest
	BalanceOffset     float64
	RoutedToSubsiteID int64
}

// AdminWithdrawalConfig holds super-admin withdrawal thresholds and toggles.
type AdminWithdrawalConfig struct {
	AffiliateWithdrawalEnabled     bool    `json:"affiliate_withdrawal_enabled"`
	AffiliateWithdrawalAutoApprove bool    `json:"affiliate_withdrawal_auto_approve"`
	AffiliateMinWithdrawalAmount   float64 `json:"affiliate_min_withdrawal_amount"`
	SubsiteWithdrawalAutoApprove   bool    `json:"subsite_withdrawal_auto_approve"`
	SubsiteMinWithdrawalAmount     float64 `json:"subsite_min_withdrawal_amount"`
}

// AdminWithdrawalConfigUpdate carries partial updates for PUT /api/v1/admin/withdrawals/config.
type AdminWithdrawalConfigUpdate struct {
	AffiliateWithdrawalEnabled     *bool
	AffiliateWithdrawalAutoApprove *bool
	AffiliateMinWithdrawalAmount   *float64
	SubsiteWithdrawalAutoApprove   *bool
	SubsiteMinWithdrawalAmount     *float64
}

// PayoutWithdrawalRepository is the unified payout/withdrawal repository
// extension implemented alongside SubsiteWithdrawalRepository.
type PayoutWithdrawalRepository interface {
	GetUserPayoutAccount(ctx context.Context, userID int64) (*SubsitePayoutAccount, error)
	GetUserPayoutAlipayQRBlob(ctx context.Context, userID int64) (*SubsitePayoutQRBlob, error)
	UpsertUserPayoutAccount(ctx context.Context, userID int64, patch SubsitePayoutAccountPatch) (*SubsitePayoutAccount, error)
	UpsertUserPayoutAlipayQR(ctx context.Context, userID int64, update SubsitePayoutAlipayQRUpdate) (*SubsitePayoutAccount, error)

	FindAffiliateWithdrawalByIdempotencyKey(ctx context.Context, ownerUserID int64, idempotencyKey string) (*SubsiteWithdrawalRequest, error)
	PreflightAffiliateWithdrawal(ctx context.Context, ownerUserID int64) (*AffiliateWithdrawalPreflightState, error)
	CreateAffiliateWithdrawalRequestAtomic(ctx context.Context, input CreateAffiliateWithdrawalAtomicInput) (*CreateAffiliateWithdrawalAtomicResult, error)
	CancelAffiliateWithdrawalRequestAtomic(ctx context.Context, ownerUserID, withdrawalID int64) (*CancelAffiliateWithdrawalAtomicResult, error)
	RejectWithdrawalRequestAtomicWithEffect(ctx context.Context, withdrawalID, adminUserID int64, rejectReason, adminNote string) (*RejectWithdrawalAtomicResult, error)

	ListAffiliateWithdrawals(ctx context.Context, ownerUserID int64, filter SubsiteWithdrawalFilter) ([]SubsiteWithdrawalRequest, *pagination.PaginationResult, error)
	GetAffiliateWithdrawalAlipayQRBlob(ctx context.Context, withdrawalID, ownerUserID int64) (*SubsitePayoutQRBlob, error)
	GetAffiliateWithdrawalSummary(ctx context.Context, ownerUserID int64, minAmount float64) (*SubsiteOwnerWithdrawalSummary, error)
	GetAffiliateWithdrawalSnapshot(ctx context.Context, ownerUserID, unifiedSubsiteID int64) (*AffiliateWithdrawalUserSnapshot, error)
	GetAdminWithdrawalSummaryWithFilter(ctx context.Context, filter SubsiteWithdrawalFilter) (*SubsiteAdminWithdrawalSummary, error)
	GetUserLiveDebtBalance(ctx context.Context, userID int64) (float64, error)
}

var allowedSubsiteCommissionLedgerSourceTypes = map[string]struct{}{
	SubsiteLedgerSourceUsage:                   {},
	SubsiteLedgerSourceMedia:                   {},
	SubsiteLedgerSourceBatchImage:              {},
	SubsiteLedgerSourceVideo:                   {},
	SubsiteLedgerSourceWS:                      {},
	SubsiteLedgerSourceTool:                    {},
	SubsiteLedgerSourceRefundReversal:          {},
	SubsiteLedgerSourceThaw:                    {},
	SubsiteLedgerSourceTransferToBalance:       {},
	SubsiteLedgerSourceRedeemCodeIssue:         {},
	SubsiteLedgerSourceRedeemCodeRevoke:        {},
	SubsiteLedgerSourceSubUserTransfer:         {},
	SubsiteLedgerSourceAdminAdjust:             {},
	SubsiteLedgerSourceInviteRebateExcess:      {},
	SubsiteLedgerSourceInviteRebateReversal:    {},
	SubsiteLedgerSourceWithdrawalRequest:       {},
	SubsiteLedgerSourceWithdrawalRefund:        {},
	SubsiteLedgerSourceMainSiteInviteRebate:    {},
	SubsiteLedgerSourceSubsiteInviteRebate:     {},
	SubsiteLedgerSourceAffiliateWalletMerge:    {},
	SubsiteLedgerSourceAffiliateRebateReversal: {},
}

// ValidateSubsiteCommissionLedgerSourceType validates an optional ?source_type=
// filter against migration 498's exact allowed enum values.
func ValidateSubsiteCommissionLedgerSourceType(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if _, ok := allowedSubsiteCommissionLedgerSourceTypes[trimmed]; !ok {
		return "", infraerrors.BadRequest("INVALID_SOURCE_TYPE", "invalid source_type filter")
	}
	return trimmed, nil
}

// NormalizeAdminWithdrawalSourceType validates the admin withdrawal source_type query.
// "" and "all" normalize to "" (all sources); "subsite" and "affiliate" pass through.
func NormalizeAdminWithdrawalSourceType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return "", nil
	case WithdrawalSourceSubsite:
		return WithdrawalSourceSubsite, nil
	case WithdrawalSourceAffiliate:
		return WithdrawalSourceAffiliate, nil
	default:
		return "", infraerrors.BadRequest("INVALID_SOURCE_TYPE", "source_type must be one of all, subsite, or affiliate")
	}
}

func mapPayoutErrorToNeutral(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrSubsitePayoutMethodInvalid):
		return ErrPayoutMethodInvalid
	case errors.Is(err, ErrSubsitePayoutMethodNotConfigured):
		return ErrPayoutMethodNotConfigured
	case errors.Is(err, ErrSubsitePayoutAccountChanged):
		return ErrPayoutAccountChanged
	case errors.Is(err, ErrSubsiteUSDTNetworkInvalid):
		return ErrUSDTNetworkInvalid
	case errors.Is(err, ErrSubsiteUSDTAddressInvalid):
		return ErrUSDTAddressInvalid
	case errors.Is(err, ErrSubsiteAlipayQRTooLarge):
		return ErrAlipayQRTooLarge
	case errors.Is(err, ErrSubsiteAlipayQRDimensionsTooLarge):
		return ErrAlipayQRDimensionsTooLarge
	case errors.Is(err, ErrSubsiteAlipayQRUnsupported):
		return ErrAlipayQRUnsupported
	case errors.Is(err, ErrSubsiteAlipayQRInvalid):
		return ErrAlipayQRInvalid
	case errors.Is(err, ErrSubsiteAlipayQRNotFound):
		return ErrAlipayQRNotFound
	case errors.Is(err, ErrSubsiteWithdrawalNotFound):
		return ErrWithdrawalNotFound
	case errors.Is(err, ErrSubsiteWithdrawalStatusConflict):
		return ErrWithdrawalStatusConflict
	case errors.Is(err, ErrSubsiteWithdrawalApproveFirstRequired):
		return ErrWithdrawalApproveFirstRequired
	case errors.Is(err, ErrSubsiteWithdrawalClaimedByOther):
		return ErrWithdrawalClaimedByOther
	case errors.Is(err, ErrSubsiteWithdrawalDebtExists):
		return ErrWithdrawalDebtExists
	case errors.Is(err, ErrSubsiteWithdrawalAmountTooLow):
		return ErrWithdrawalAmountBelowMin
	case errors.Is(err, ErrSubsiteWithdrawalAmountInvalid):
		return ErrWithdrawalAmountInvalid
	case errors.Is(err, ErrSubsiteWithdrawalAmountPrecision):
		return ErrWithdrawalAmountPrecision
	case errors.Is(err, ErrSubsiteInsufficientBalance):
		return ErrWithdrawalInsufficientBalance
	case errors.Is(err, ErrSubsiteWithdrawalRejectReasonRequired):
		return ErrWithdrawalRejectReasonRequired
	case errors.Is(err, ErrSubsiteWithdrawalIdempotencyInvalid):
		return ErrWithdrawalIdempotencyInvalid
	case errors.Is(err, ErrSubsiteWithdrawalIdempotencyConflict):
		return ErrWithdrawalIdempotencyConflict
	case errors.Is(err, subemail.ErrPayoutVerifyPurposeInvalid):
		return ErrPayoutVerifyPurposeInvalid
	default:
		return err
	}
}

func (s *SubsiteConsoleService) payoutWithdrawalRepo() (PayoutWithdrawalRepository, error) {
	repo, ok := s.repo().(PayoutWithdrawalRepository)
	if !ok || repo == nil {
		return nil, ErrServiceUnavailable
	}
	return repo, nil
}

// syncAffiliateDebtOffsetPostCommit synchronizes Redis live balance and
// invalidates auth/user caches via a detached context after a committed
// negative-balance debt offset during affiliate withdrawal cancel/reject.
func (s *SubsiteConsoleService) syncAffiliateDebtOffsetPostCommit(ctx context.Context, userID int64, eventTag string, balanceOffset float64) {
	if s == nil || userID <= 0 || balanceOffset <= 0 {
		return
	}
	syncCommittedLiveBalanceAdjustment(
		s.billingCache,
		userID,
		newLiveBalanceAdjustmentEventID(eventTag),
		balanceOffset,
	)
	detachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if s.authCache != nil {
		s.authCache.InvalidateAuthCacheByUserID(detachCtx, userID)
	}
	if aff := s.affiliate(); aff != nil {
		aff.invalidateAffiliateCaches(detachCtx, userID)
	}
}

func generateAffiliateWithdrawalRequestNo() (string, error) {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate affiliate withdrawal request no: %w", err)
	}
	return "AW" + time.Now().UTC().Format("20060102150405") + strings.ToUpper(hex.EncodeToString(buf[:])), nil
}

// --- Main-Site User Payout Account & Affiliate Withdrawal Services ---

func (s *SubsiteConsoleService) GetUserPayoutAccount(ctx context.Context, userID int64, host, origin string) (*SubsitePayoutAccountView, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	pRepo, err := s.payoutWithdrawalRepo()
	if err != nil {
		return nil, err
	}
	acc, err := pRepo.GetUserPayoutAccount(ctx, userID)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	owner, err := s.loadOwnerUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return buildPayoutAccountView(acc, s.buildPayoutVerificationInfo(ctx, owner, host, origin)), nil
}

func (s *SubsiteConsoleService) GetUserPayoutAlipayQR(ctx context.Context, userID int64) (*SubsitePayoutQRBlob, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	pRepo, err := s.payoutWithdrawalRepo()
	if err != nil {
		return nil, err
	}
	blob, err := pRepo.GetUserPayoutAlipayQRBlob(ctx, userID)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	if blob == nil || len(blob.Data) == 0 || !IsAllowedAlipayQRMIME(blob.MIME) {
		return nil, ErrAlipayQRNotFound
	}
	return blob, nil
}

// ensureNotNonClosedSubsiteOwner rejects any active/pending/suspended subsite
// owner from mutating payout accounts through the standalone affiliate endpoints
// so subsite write-freeze and dual-write parity cannot be bypassed.
func (s *SubsiteConsoleService) ensureNotNonClosedSubsiteOwner(ctx context.Context, userID int64) error {
	repo := s.repo()
	if repo == nil {
		return ErrServiceUnavailable
	}
	sub, err := repo.GetSubsiteByOwnerUserID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrSubsiteNotFound) {
			return nil
		}
		return ErrServiceUnavailable.WithCause(err)
	}
	if sub != nil && sub.Status != SubsiteStatusClosed {
		return ErrAffiliateWalletUnifiedToSubsite
	}
	return nil
}

func (s *SubsiteConsoleService) SendUserPayoutVerifyCode(ctx context.Context, userID int64, purpose, locale string) (*SubsitePayoutSendVerifyCodeResult, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	if err := s.ensureNotNonClosedSubsiteOwner(ctx, userID); err != nil {
		return nil, err
	}
	if s.emailService == nil {
		return nil, subemail.ErrEmailNotConfigured
	}
	normPurpose, ok := subemail.NormalizePayoutVerifyPurpose(purpose)
	if !ok {
		return nil, ErrPayoutVerifyPurposeInvalid
	}
	owner, err := s.loadOwnerUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	hasSecondFactor, _, factorErr := s.ownerHasEnrolledSecondFactor(ctx, owner)
	if factorErr != nil {
		return nil, ErrServiceUnavailable
	}
	if hasSecondFactor {
		return nil, ErrPayoutEmailForbiddenWith2FA
	}
	ownerEmail := strings.TrimSpace(owner.Email)
	if ownerEmail == "" {
		return nil, ErrPayoutEmailUnavailable
	}
	if err := s.emailService.SendPayoutVerifyCode(ctx, normPurpose, owner.ID, ownerEmail, "", locale); err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	return &SubsitePayoutSendVerifyCodeResult{
		CooldownSeconds:  subemail.PayoutVerifyCodeCooldownSeconds,
		ExpiresInSeconds: subemail.PayoutVerifyCodeTTLSeconds,
		MaskedEmail:      logredact.MaskEmail(ownerEmail),
	}, nil
}

func (s *SubsiteConsoleService) UpdateUserPayoutAccount(
	ctx context.Context,
	userID int64,
	sessionKey string,
	input SubsitePayoutAccountUpdateInput,
	host, origin string,
) (*SubsitePayoutAccountView, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	pRepo, err := s.payoutWithdrawalRepo()
	if err != nil {
		return nil, err
	}
	if err := s.ensureNotNonClosedSubsiteOwner(ctx, userID); err != nil {
		return nil, err
	}

	// Step 1: Validate ALL fields BEFORE consuming single-use verification codes.
	hasMutation := input.ClearUSDT || input.ClearAlipayQR ||
		input.USDTNetwork != nil || input.USDTAddress != nil ||
		input.USDTLabel != nil || input.AlipayAccountName != nil
	if !hasMutation {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "at least one payout account field is required")
	}

	patch := SubsitePayoutAccountPatch{
		ClearUSDT:     input.ClearUSDT,
		ClearAlipayQR: input.ClearAlipayQR,
	}

	if input.ClearUSDT {
		if (input.USDTNetwork != nil && strings.TrimSpace(*input.USDTNetwork) != "") ||
			(input.USDTAddress != nil && strings.TrimSpace(*input.USDTAddress) != "") {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "cannot set and clear USDT address in the same request")
		}
	} else if input.USDTNetwork != nil || input.USDTAddress != nil {
		rawNet := ""
		if input.USDTNetwork != nil {
			rawNet = *input.USDTNetwork
		}
		rawAddr := ""
		if input.USDTAddress != nil {
			rawAddr = *input.USDTAddress
		}
		normNet, normErr := NormalizeUSDTNetwork(rawNet)
		if normErr != nil {
			return nil, normErr
		}
		normAddr, addrErr := ValidateAndNormalizeUSDTAddress(normNet, rawAddr)
		if addrErr != nil {
			return nil, addrErr
		}
		patch.SetUSDT = true
		patch.USDTNetwork = normNet
		patch.USDTAddress = normAddr
	}

	if !input.ClearUSDT && input.USDTLabel != nil {
		label, labelErr := SanitizePayoutText(*input.USDTLabel, "usdt_label", PayoutLabelMaxRunes, false)
		if labelErr != nil {
			return nil, labelErr
		}
		patch.SetUSDTLabel = true
		patch.USDTLabel = label
	}

	if input.AlipayAccountName != nil {
		name, nameErr := SanitizePayoutText(*input.AlipayAccountName, "alipay_account_name", AlipayAccountNameMaxRunes, false)
		if nameErr != nil {
			return nil, nameErr
		}
		patch.SetAlipayName = true
		patch.AlipayAccountName = name
	}

	// Step 2: Load user and verify with payout_account purpose isolation.
	owner, err := s.loadOwnerUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	verifiedMethod, err := s.verifyOwnerPayoutMutation(ctx, owner, sessionKey, input.VerifyMethod, input.VerifyCode)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	patch.VerifiedMethod = verifiedMethod
	patch.VerifiedAt = time.Now().UTC()

	// Step 3: Persist to user_payout_accounts.
	acc, err := pRepo.UpsertUserPayoutAccount(ctx, userID, patch)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	return buildPayoutAccountView(acc, s.buildPayoutVerificationInfo(ctx, owner, host, origin)), nil
}

func (s *SubsiteConsoleService) UploadUserPayoutAlipayQR(
	ctx context.Context,
	userID int64,
	sessionKey string,
	input SubsitePayoutAlipayQRUploadInput,
	host, origin string,
) (*SubsitePayoutAccountView, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	pRepo, err := s.payoutWithdrawalRepo()
	if err != nil {
		return nil, err
	}
	if err := s.ensureNotNonClosedSubsiteOwner(ctx, userID); err != nil {
		return nil, err
	}

	// Step 1: Non-consuming owner & verification precheck.
	owner, err := s.loadOwnerUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	method, err := s.precheckOwnerPayoutMutation(ctx, owner, sessionKey, input.VerifyMethod, input.VerifyCode)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}

	// Step 2: Account name & header-only QR config check (DecodeConfig, no pixel buffer)
	// before consuming single-use email/TOTP verification codes.
	var (
		setAlipayName     bool
		cleanedAlipayName string
	)
	if input.AlipayAccountName != nil {
		cleanedName, nameErr := SanitizePayoutText(*input.AlipayAccountName, "alipay_account_name", AlipayAccountNameMaxRunes, false)
		if nameErr != nil {
			return nil, nameErr
		}
		setAlipayName = true
		cleanedAlipayName = cleanedName
	}
	qrHeader, err := validateAlipayQRConfig(input.ImageData)
	if err != nil {
		return nil, err
	}

	// Step 3: Consume verification code (purpose="payout_account") BEFORE full image.Decode.
	verifiedMethod, err := s.consumeOwnerPayoutMutation(ctx, owner, method, input.VerifyCode)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}

	// Step 4: Full raster decode & persist.
	validatedQR, err := decodeValidatedAlipayQR(input.ImageData, qrHeader)
	if err != nil {
		return nil, err
	}
	update := SubsitePayoutAlipayQRUpdate{
		SetAlipayName:     setAlipayName,
		AlipayAccountName: cleanedAlipayName,
		QR:                *validatedQR,
		VerifiedMethod:    verifiedMethod,
		VerifiedAt:        time.Now().UTC(),
	}
	acc, err := pRepo.UpsertUserPayoutAlipayQR(ctx, userID, update)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	return buildPayoutAccountView(acc, s.buildPayoutVerificationInfo(ctx, owner, host, origin)), nil
}

func (s *SubsiteConsoleService) resolveAffiliateWithdrawalEnabled(ctx context.Context) bool {
	if s == nil || s.settingService == nil {
		return AffiliateWithdrawalEnabledDefault
	}
	return s.settingService.IsAffiliateWithdrawalEnabled(ctx)
}

func (s *SubsiteConsoleService) resolveAffiliateWithdrawalAutoApprove(ctx context.Context) bool {
	if s == nil || s.settingService == nil {
		return AffiliateWithdrawalAutoApproveDefault
	}
	return s.settingService.IsAffiliateWithdrawalAutoApprove(ctx)
}

func (s *SubsiteConsoleService) resolveAffiliateMinWithdrawalAmount(ctx context.Context) float64 {
	if s == nil || s.settingService == nil {
		return AffiliateMinWithdrawalAmountDefault
	}
	return s.settingService.GetAffiliateMinWithdrawalAmount(ctx)
}

func (s *SubsiteConsoleService) ListAffiliateWithdrawals(
	ctx context.Context,
	userID int64,
	filter SubsiteWithdrawalFilter,
) (*SubsiteOwnerWithdrawalListResult, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	pRepo, err := s.payoutWithdrawalRepo()
	if err != nil {
		return nil, err
	}
	if aff := s.affiliate(); aff != nil && aff.repo != nil {
		// Best-effort thaw before computing available summary so matured rebates show accurately.
		if _, thawErr := aff.repo.ThawFrozenQuota(ctx, userID); thawErr != nil {
			slog.Warn("affiliate frozen quota thaw failed during withdrawal list", "user_id", userID, "error", thawErr)
		}
	}
	items, pageRes, err := pRepo.ListAffiliateWithdrawals(ctx, userID, filter)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	minAmount := s.resolveAffiliateMinWithdrawalAmount(ctx)
	summary, err := pRepo.GetAffiliateWithdrawalSummary(ctx, userID, minAmount)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	if items == nil {
		items = []SubsiteWithdrawalRequest{}
	}
	if summary == nil {
		summary = &SubsiteOwnerWithdrawalSummary{MinWithdrawalAmount: minAmount}
	}
	return &SubsiteOwnerWithdrawalListResult{
		Items:      items,
		Pagination: pageRes,
		Summary:    *summary,
	}, nil
}

func validateAffiliatePreflightAgainstInput(
	preflight *AffiliateWithdrawalPreflightState,
	amount decimal.Decimal,
	payoutMethod, expectedVersion string,
) error {
	if preflight == nil {
		return nil
	}
	if preflight.HasNonClosedSubsite {
		return ErrAffiliateWalletUnifiedToSubsite
	}
	if preflight.LiveDebtBalance.IsPositive() {
		return ErrWithdrawalDebtExists
	}
	if preflight.EffectiveAvailable.LessThan(amount) {
		return ErrWithdrawalInsufficientBalance
	}
	acc := preflight.PayoutAccount
	if acc == nil {
		return ErrPayoutMethodNotConfigured
	}
	switch payoutMethod {
	case PayoutMethodUSDT:
		if !acc.HasUSDT() {
			return ErrPayoutMethodNotConfigured
		}
		if expectedVersion != "" {
			liveVersion := ComputePayoutVersion(PayoutMethodUSDT, acc.USDTNetwork, acc.USDTAddress, acc.USDTLabel, "", "")
			if liveVersion != expectedVersion {
				return ErrPayoutAccountChanged
			}
		}
	case PayoutMethodAlipay:
		if !acc.HasAlipayQR() {
			return ErrPayoutMethodNotConfigured
		}
		if expectedVersion != "" {
			liveVersion := ComputePayoutVersion(PayoutMethodAlipay, "", "", "", acc.AlipayAccountName, acc.AlipayQRSHA256)
			if liveVersion != expectedVersion {
				return ErrPayoutAccountChanged
			}
		}
	default:
		return ErrPayoutMethodInvalid
	}
	return nil
}

func (s *SubsiteConsoleService) buildAffiliateReplayResult(
	ctx context.Context,
	pRepo PayoutWithdrawalRepository,
	owner *User,
	existing *SubsiteWithdrawalRequest,
) (*CreateAffiliateWithdrawalAtomicResult, error) {
	minAmount := s.resolveAffiliateMinWithdrawalAmount(ctx)
	summary, err := pRepo.GetAffiliateWithdrawalSummary(ctx, owner.ID, minAmount)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	var w *SubsiteWallet
	if summary != nil {
		w = &SubsiteWallet{
			AvailableCommission: summary.AvailableCommission,
			FrozenCommission:    summary.FrozenCommission,
			PendingWithdrawal:   summary.PendingWithdrawal,
			TotalWithdrawn:      summary.TotalWithdrawn,
			PaidWithdrawn:       summary.PaidWithdrawn,
			ClawbackDeducted:    summary.ClawbackDeducted,
			DebtBalance:         summary.DebtBalance,
		}
	}
	return &CreateAffiliateWithdrawalAtomicResult{
		Withdrawal:       existing,
		Wallet:           w,
		OwnerBalance:     owner.Balance,
		IdempotentReplay: true,
	}, nil
}

// CreateAffiliateWithdrawal enforces authentication factor isolation (2FA Step-Up
// vs non-2FA purpose="payout_withdraw" email verify code after idempotency replay
// and non-consuming preflight) and atomically executes Gate A.
func (s *SubsiteConsoleService) CreateAffiliateWithdrawal(
	ctx context.Context,
	userID int64,
	input CreateAffiliateWithdrawalInput,
	stepUpEnforcer func() bool,
) (*CreateAffiliateWithdrawalAtomicResult, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	pRepo, err := s.payoutWithdrawalRepo()
	if err != nil {
		return nil, err
	}

	// Step 1: Validate request parameters (non-consuming).
	method, err := NormalizePayoutMethod(input.PayoutMethod)
	if err != nil {
		return nil, err
	}
	ownerNote, err := SanitizePayoutText(input.OwnerNote, "owner_note", WithdrawalNoteMaxRunes, true)
	if err != nil {
		return nil, err
	}
	idemKey, err := ValidateWithdrawalIdempotencyKey(input.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	amtDec, intErr := ValidateIntegerWithdrawalAmount(input.Amount, ErrWithdrawalAmountInvalid, ErrWithdrawalAmountPrecision)
	legacyDecimalReplayOnly := false
	if intErr != nil {
		if !errors.Is(intErr, ErrWithdrawalAmountPrecision) || idemKey == "" {
			return nil, intErr
		}
		// Allow keyed retries of pre-release 2-decimal withdrawals to reach
		// idempotency replay lookup first; any cache miss is rejected with
		// ErrWithdrawalAmountPrecision before preflight or code consumption.
		amtDec, err = ValidateLegacyCentWithdrawalAmount(input.Amount, ErrWithdrawalAmountInvalid, ErrWithdrawalAmountPrecision)
		if err != nil {
			return nil, err
		}
		legacyDecimalReplayOnly = true
	}
	expectedVersion := strings.TrimSpace(input.ExpectedPayoutVersion)
	if len(expectedVersion) > 64 || containsDisallowedControlChars(expectedVersion, false) {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "invalid expected_payout_version")
	}

	// Step 2: Load user and inspect enrolled 2FA factors (fail-closed on lookup failure).
	owner, err := s.loadOwnerUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	hasSecondFactor, _, factorErr := s.ownerHasEnrolledSecondFactor(ctx, owner)
	if factorErr != nil {
		return nil, ErrServiceUnavailable
	}

	minAmount := s.resolveAffiliateMinWithdrawalAmount(ctx)
	minDec := EffectiveIntegerMinWithdrawalAmount(minAmount)

	verifyMethod := strings.ToLower(strings.TrimSpace(input.VerifyMethod))
	verifyCode := strings.TrimSpace(input.VerifyCode)

	checkIdempotencyReplay := func() (*CreateAffiliateWithdrawalAtomicResult, bool, error) {
		if idemKey == "" {
			return nil, false, nil
		}
		existing, findErr := pRepo.FindAffiliateWithdrawalByIdempotencyKey(ctx, userID, idemKey)
		if findErr != nil {
			if errors.Is(findErr, ErrWithdrawalNotFound) || errors.Is(findErr, ErrSubsiteWithdrawalNotFound) {
				return nil, false, nil
			}
			return nil, false, mapPayoutErrorToNeutral(findErr)
		}
		if existing == nil {
			return nil, false, nil
		}
		existingAmt := decimal.NewFromFloat(existing.Amount).Truncate(8)
		if !existingAmt.Equal(amtDec.Truncate(8)) || existing.PayoutMethod != method {
			return nil, false, ErrWithdrawalIdempotencyConflict
		}
		replay, replayErr := s.buildAffiliateReplayResult(ctx, pRepo, owner, existing)
		if replayErr != nil {
			return nil, false, replayErr
		}
		return replay, true, nil
	}

	if hasSecondFactor {
		// 2FA users are forbidden from using email verification codes.
		if input.EmailCodeProvided || verifyMethod == PayoutVerifyMethodEmailCode {
			return nil, ErrPayoutEmailForbiddenWith2FA
		}
		if verifyMethod == PayoutVerifyMethodTOTP && verifyCode != "" {
			if s.totpService == nil {
				return nil, ErrServiceUnavailable
			}
			if !owner.TotpEnabled {
				return nil, ErrPayoutTOTPNotEnabled
			}
			// Check idempotency replay before consuming a TOTP window.
			if replay, hit, rErr := checkIdempotencyReplay(); rErr != nil {
				return nil, rErr
			} else if hit {
				return replay, nil
			}
			if legacyDecimalReplayOnly {
				return nil, ErrWithdrawalAmountPrecision
			}
			if !s.resolveAffiliateWithdrawalEnabled(ctx) {
				return nil, ErrAffiliateWithdrawalDisabled
			}
			if amtDec.LessThan(minDec) {
				return nil, ErrWithdrawalAmountBelowMin
			}
			if preflight, pErr := pRepo.PreflightAffiliateWithdrawal(ctx, userID); pErr != nil {
				return nil, mapPayoutErrorToNeutral(pErr)
			} else if vErr := validateAffiliatePreflightAgainstInput(preflight, amtDec, method, expectedVersion); vErr != nil {
				return nil, vErr
			}
			if err := s.totpService.VerifyCode(ctx, owner.ID, verifyCode); err != nil {
				return nil, mapPayoutErrorToNeutral(err)
			}
		} else {
			// Standard Step-Up gate (EnforceStepUpAlways semantics: valid TOTP or Passkey grant,
			// otherwise 403 STEP_UP_REQUIRED with StepUpChallengeMetadata).
			if stepUpEnforcer == nil {
				return nil, ErrServiceUnavailable
			}
			if !stepUpEnforcer() {
				return nil, ErrPayoutStepUpAborted
			}
			if replay, hit, rErr := checkIdempotencyReplay(); rErr != nil {
				return nil, rErr
			} else if hit {
				return replay, nil
			}
			if legacyDecimalReplayOnly {
				return nil, ErrWithdrawalAmountPrecision
			}
			if !s.resolveAffiliateWithdrawalEnabled(ctx) {
				return nil, ErrAffiliateWithdrawalDisabled
			}
			if amtDec.LessThan(minDec) {
				return nil, ErrWithdrawalAmountBelowMin
			}
		}
	} else {
		// Non-2FA path:
		// 1. Check idempotency replay FIRST so retries never fail on an already-consumed code.
		if replay, hit, rErr := checkIdempotencyReplay(); rErr != nil {
			return nil, rErr
		} else if hit {
			return replay, nil
		}
		if legacyDecimalReplayOnly {
			return nil, ErrWithdrawalAmountPrecision
		}

		// 2. Enforce feature switch and fail-closed email availability BEFORE verification check.
		if !s.resolveAffiliateWithdrawalEnabled(ctx) {
			return nil, ErrAffiliateWithdrawalDisabled
		}
		ownerEmail := strings.TrimSpace(owner.Email)
		if ownerEmail == "" {
			return nil, ErrPayoutEmailUnavailable
		}
		if s.emailService == nil {
			return nil, subemail.ErrEmailNotConfigured
		}
		switch verifyMethod {
		case "", PayoutVerifyMethodEmailCode:
		case PayoutVerifyMethodTOTP:
			return nil, ErrPayoutTOTPNotEnabled
		case PayoutVerifyMethodPasskey:
			return nil, ErrPayoutPasskeyNotVerified
		default:
			return nil, ErrPayoutVerificationRequired
		}
		if verifyCode == "" {
			return nil, ErrPayoutVerificationRequired
		}

		// 3. Non-consuming parameter/unified-subsite/debt/balance/version preflight
		// so invalid or ineligible requests NEVER burn a single-use payout_withdraw email code.
		if amtDec.LessThan(minDec) {
			return nil, ErrWithdrawalAmountBelowMin
		}
		preflight, pErr := pRepo.PreflightAffiliateWithdrawal(ctx, userID)
		if pErr != nil {
			return nil, mapPayoutErrorToNeutral(pErr)
		}
		if vErr := validateAffiliatePreflightAgainstInput(preflight, amtDec, method, expectedVersion); vErr != nil {
			return nil, vErr
		}

		// 4. Consume purpose-isolated "payout_withdraw" email verify code.
		if err := s.emailService.VerifyPayoutCode(ctx, subemail.PayoutVerifyPurposeWithdraw, owner.ID, ownerEmail, verifyCode); err != nil {
			return nil, mapPayoutErrorToNeutral(err)
		}
	}

	// Ensure user_affiliates row exists before entering atomic withdrawal tx.
	if aff := s.affiliate(); aff != nil {
		if _, err := aff.EnsureUserAffiliate(ctx, userID); err != nil {
			return nil, mapPayoutErrorToNeutral(err)
		}
	}

	if legacyDecimalReplayOnly || !amtDec.Equal(amtDec.Truncate(0)) {
		return nil, ErrWithdrawalAmountPrecision
	}

	reqNo, err := generateAffiliateWithdrawalRequestNo()
	if err != nil {
		return nil, err
	}

	res, err := pRepo.CreateAffiliateWithdrawalRequestAtomic(ctx, CreateAffiliateWithdrawalAtomicInput{
		OwnerUserID:           userID,
		RequestNo:             reqNo,
		IdempotencyKey:        idemKey,
		Amount:                amtDec,
		MinAmount:             minDec,
		PayoutMethod:          method,
		OwnerNote:             ownerNote,
		ExpectedPayoutVersion: expectedVersion,
		AutoApprove:           s.resolveAffiliateWithdrawalAutoApprove(ctx),
	})
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	if s.userRepo != nil && res != nil && res.OwnerBalance == 0 {
		if refreshed, uErr := s.userRepo.GetByID(ctx, userID); uErr == nil && refreshed != nil {
			res.OwnerBalance = refreshed.Balance
		}
	}
	return res, nil
}

// CancelAffiliateWithdrawal cancels a pending main-site affiliate withdrawal.
// Permitted even if the user subsequently became a subsite owner or the global
// affiliate withdrawal toggle was turned off; Gate C handles debt auto-offset
// and unified subsite wallet routing atomically.
func (s *SubsiteConsoleService) CancelAffiliateWithdrawal(
	ctx context.Context,
	userID, withdrawalID int64,
) (*CancelAffiliateWithdrawalAtomicResult, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	if withdrawalID <= 0 {
		return nil, ErrWithdrawalNotFound
	}
	pRepo, err := s.payoutWithdrawalRepo()
	if err != nil {
		return nil, err
	}
	res, err := pRepo.CancelAffiliateWithdrawalRequestAtomic(ctx, userID, withdrawalID)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	if res != nil && res.BalanceOffset > 0 {
		s.syncAffiliateDebtOffsetPostCommit(ctx, userID, "affiliate-withdrawal-cancel-debt-offset", res.BalanceOffset)
	}
	return res, nil
}

func (s *SubsiteConsoleService) GetAffiliateWithdrawalAlipayQR(
	ctx context.Context,
	userID, withdrawalID int64,
) (*SubsitePayoutQRBlob, error) {
	if s == nil || userID <= 0 {
		return nil, ErrServiceUnavailable
	}
	if withdrawalID <= 0 {
		return nil, ErrAlipayQRNotFound
	}
	pRepo, err := s.payoutWithdrawalRepo()
	if err != nil {
		return nil, err
	}
	blob, err := pRepo.GetAffiliateWithdrawalAlipayQRBlob(ctx, withdrawalID, userID)
	if err != nil {
		return nil, mapPayoutErrorToNeutral(err)
	}
	if blob == nil || len(blob.Data) == 0 || !IsAllowedAlipayQRMIME(blob.MIME) {
		return nil, ErrAlipayQRNotFound
	}
	return blob, nil
}

// --- Super-Admin Unified Withdrawal Workbench & Config ---

func (s *SubsiteConsoleService) AdminListWithdrawals(
	ctx context.Context,
	filter SubsiteWithdrawalFilter,
) (*SubsiteAdminWithdrawalListResult, error) {
	normSource, err := NormalizeAdminWithdrawalSourceType(filter.SourceType)
	if err != nil {
		return nil, err
	}
	filter.SourceType = normSource
	return s.AdminListSubsiteWithdrawals(ctx, filter)
}

func (s *SubsiteConsoleService) AdminGetWithdrawalConfig(ctx context.Context) (*AdminWithdrawalConfig, error) {
	if s == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	subsiteMin, err := s.subsiteService.ResolveMinWithdrawalAmountStrict(ctx)
	if err != nil {
		return nil, err
	}
	subsiteAutoApprove, err := s.subsiteService.ResolveWithdrawalAutoApproveStrict(ctx)
	if err != nil {
		return nil, err
	}
	return &AdminWithdrawalConfig{
		AffiliateWithdrawalEnabled:     s.resolveAffiliateWithdrawalEnabled(ctx),
		AffiliateWithdrawalAutoApprove: s.resolveAffiliateWithdrawalAutoApprove(ctx),
		AffiliateMinWithdrawalAmount:   s.resolveAffiliateMinWithdrawalAmount(ctx),
		SubsiteWithdrawalAutoApprove:   subsiteAutoApprove,
		SubsiteMinWithdrawalAmount:     subsiteMin,
	}, nil
}

// ValidateMinWithdrawalAmount validates a minimum withdrawal threshold in [1.0, 100000.0]
// with at most 2 decimal places.
func ValidateMinWithdrawalAmount(val float64, fieldName string) (float64, error) {
	dec, err := validateMinWithdrawalThreshold(val, fieldName)
	if err != nil {
		return 0, err
	}
	out, _ := dec.Float64()
	return out, nil
}

func validateMinWithdrawalThreshold(val float64, fieldName string) (decimal.Decimal, error) {
	if math.IsNaN(val) || math.IsInf(val, 0) ||
		val < AffiliateMinWithdrawalAmountMin || val > AffiliateMinWithdrawalAmountMax {
		return decimal.Zero, infraerrors.BadRequest(
			"INVALID_MIN_WITHDRAWAL_AMOUNT",
			fmt.Sprintf("%s must be between %.0f and %.0f", fieldName, AffiliateMinWithdrawalAmountMin, AffiliateMinWithdrawalAmountMax),
		)
	}
	dec := decimal.NewFromFloat(val)
	if !dec.Equal(dec.Truncate(2)) {
		return decimal.Zero, infraerrors.BadRequest(
			"INVALID_MIN_WITHDRAWAL_AMOUNT",
			fmt.Sprintf("%s supports at most 2 decimal places", fieldName),
		)
	}
	return dec.Truncate(2), nil
}

func (s *SubsiteConsoleService) AdminUpdateWithdrawalConfig(
	ctx context.Context,
	update AdminWithdrawalConfigUpdate,
) (*AdminWithdrawalConfig, error) {
	if s == nil || s.settingService == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	if update.AffiliateWithdrawalEnabled == nil &&
		update.AffiliateWithdrawalAutoApprove == nil &&
		update.AffiliateMinWithdrawalAmount == nil &&
		update.SubsiteWithdrawalAutoApprove == nil &&
		update.SubsiteMinWithdrawalAmount == nil {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "at least one withdrawal config field is required")
	}

	rawUpdates := make(map[string]string, 5)
	if update.AffiliateWithdrawalEnabled != nil {
		rawUpdates[SettingKeyAffiliateWithdrawalEnabled] = strconv.FormatBool(*update.AffiliateWithdrawalEnabled)
	}
	if update.AffiliateWithdrawalAutoApprove != nil {
		rawUpdates[SettingKeyAffiliateWithdrawalAutoApprove] = strconv.FormatBool(*update.AffiliateWithdrawalAutoApprove)
	}
	if update.AffiliateMinWithdrawalAmount != nil {
		dec, err := validateMinWithdrawalThreshold(*update.AffiliateMinWithdrawalAmount, "affiliate_min_withdrawal_amount")
		if err != nil {
			return nil, err
		}
		rawUpdates[SettingKeyAffiliateMinWithdrawalAmount] = dec.String()
	}
	if update.SubsiteWithdrawalAutoApprove != nil {
		rawUpdates[SettingKeySubsiteWithdrawalAutoApprove] = strconv.FormatBool(*update.SubsiteWithdrawalAutoApprove)
	}
	if update.SubsiteMinWithdrawalAmount != nil {
		dec, err := validateMinWithdrawalThreshold(*update.SubsiteMinWithdrawalAmount, "subsite_min_withdrawal_amount")
		if err != nil {
			return nil, err
		}
		rawUpdates[SettingKeySubsiteMinWithdrawalAmount] = dec.String()
	}
	if err := s.settingService.SetRawSettings(ctx, rawUpdates); err != nil {
		return nil, err
	}
	return s.AdminGetWithdrawalConfig(ctx)
}
