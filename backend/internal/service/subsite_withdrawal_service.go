package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	"github.com/shopspring/decimal"
)

// --- Subsite Payout Account & Withdrawal Domain Models ---

type SubsitePayoutAccount struct {
	UserID             int64      `json:"user_id,omitempty"`
	SubsiteID          int64      `json:"subsite_id,omitempty"`
	USDTNetwork        string     `json:"usdt_network"`
	USDTAddress        string     `json:"usdt_address"`
	USDTLabel          string     `json:"usdt_label"`
	AlipayAccountName  string     `json:"alipay_account_name"`
	AlipayQRData       []byte     `json:"-"`
	AlipayQRMIME       string     `json:"alipay_qr_mime"`
	AlipayQRSHA256     string     `json:"alipay_qr_sha256"`
	AlipayQRSizeBytes  int        `json:"alipay_qr_size_bytes"`
	AlipayQRWidth      int        `json:"alipay_qr_width"`
	AlipayQRHeight     int        `json:"alipay_qr_height"`
	AlipayQRUpdatedAt  *time.Time `json:"alipay_qr_updated_at"`
	LastVerifiedMethod string     `json:"last_verified_method"`
	LastVerifiedAt     *time.Time `json:"last_verified_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

func (a *SubsitePayoutAccount) HasUSDT() bool {
	return a != nil && strings.TrimSpace(a.USDTNetwork) != "" && strings.TrimSpace(a.USDTAddress) != ""
}

func (a *SubsitePayoutAccount) HasAlipayQR() bool {
	return a != nil && a.AlipayQRSizeBytes > 0 && strings.TrimSpace(a.AlipayQRMIME) != "" && strings.TrimSpace(a.AlipayQRSHA256) != ""
}

type SubsitePayoutAccountVerification struct {
	OwnerEmailMasked string `json:"owner_email_masked"`
	EmailAvailable   bool   `json:"email_available"`
	TOTPEnabled      bool   `json:"totp_enabled"`
	PasskeyEnabled   bool   `json:"passkey_enabled"`
}

type SubsitePayoutAccountView struct {
	USDTConfigured     bool                             `json:"usdt_configured"`
	USDTNetwork        string                           `json:"usdt_network"`
	USDTAddress        string                           `json:"usdt_address"`
	USDTLabel          string                           `json:"usdt_label"`
	USDTVersion        string                           `json:"usdt_version,omitempty"`
	AlipayConfigured   bool                             `json:"alipay_configured"`
	AlipayAccountName  string                           `json:"alipay_account_name"`
	AlipayQRMIME       string                           `json:"alipay_qr_mime"`
	AlipayQRSHA256     string                           `json:"alipay_qr_sha256"`
	AlipayQRWidth      int                              `json:"alipay_qr_width"`
	AlipayQRHeight     int                              `json:"alipay_qr_height"`
	AlipayQRUpdatedAt  *time.Time                       `json:"alipay_qr_updated_at"`
	AlipayVersion      string                           `json:"alipay_version,omitempty"`
	LastVerifiedMethod string                           `json:"last_verified_method"`
	LastVerifiedAt     *time.Time                       `json:"last_verified_at"`
	UpdatedAt          *time.Time                       `json:"updated_at"`
	Verification       SubsitePayoutAccountVerification `json:"verification"`
}

type SubsitePayoutQRBlob struct {
	Data   []byte
	MIME   string
	SHA256 string
	Width  int
	Height int
}

type SubsitePayoutAccountPatch struct {
	SetUSDT           bool
	ClearUSDT         bool
	USDTNetwork       string
	USDTAddress       string
	SetUSDTLabel      bool
	USDTLabel         string
	SetAlipayName     bool
	AlipayAccountName string
	ClearAlipayQR     bool
	VerifiedMethod    string
	VerifiedAt        time.Time
}

type SubsitePayoutAlipayQRUpdate struct {
	SetAlipayName     bool
	AlipayAccountName string
	QR                SubsiteValidatedAlipayQR
	VerifiedMethod    string
	VerifiedAt        time.Time
}

type SubsitePayoutAccountUpdateInput struct {
	USDTNetwork       *string
	USDTAddress       *string
	USDTLabel         *string
	ClearUSDT         bool
	AlipayAccountName *string
	ClearAlipayQR     bool
	VerifyMethod      string
	VerifyCode        string
}

type SubsitePayoutAlipayQRUploadInput struct {
	ImageData         []byte
	AlipayAccountName *string
	VerifyMethod      string
	VerifyCode        string
}

type SubsitePayoutSendVerifyCodeResult struct {
	CooldownSeconds  int    `json:"cooldown_seconds"`
	ExpiresInSeconds int    `json:"expires_in_seconds"`
	MaskedEmail      string `json:"masked_email"`
}

// SubsiteWithdrawalRequest matches the locked SubsiteWithdrawalItem JSON contract.
type SubsiteWithdrawalRequest struct {
	ID                        int64      `json:"id"`
	RequestNo                 string     `json:"request_no"`
	SourceType                string     `json:"source_type,omitempty"`
	SubsiteID                 int64      `json:"subsite_id"`
	SubsiteName               string     `json:"subsite_name"`
	OwnerUserID               int64      `json:"owner_user_id"`
	OwnerEmail                string     `json:"owner_email"`
	OwnerUsername             string     `json:"owner_username"`
	OwnerDebtBalance          float64    `json:"owner_debt_balance"`
	Amount                    float64    `json:"amount"`
	PayoutMethod              string     `json:"payout_method"`
	SnapshotUSDTNetwork       string     `json:"snapshot_usdt_network"`
	SnapshotUSDTAddress       string     `json:"snapshot_usdt_address"`
	SnapshotUSDTLabel         string     `json:"snapshot_usdt_label"`
	SnapshotAlipayAccountName string     `json:"snapshot_alipay_account_name"`
	HasSnapshotAlipayQR       bool       `json:"has_snapshot_alipay_qr"`
	SnapshotAlipayQRMIME      string     `json:"snapshot_alipay_qr_mime"`
	SnapshotAlipayQRSHA256    string     `json:"snapshot_alipay_qr_sha256"`
	OwnerNote                 string     `json:"owner_note"`
	Status                    string     `json:"status"`
	ReviewedBy                *int64     `json:"reviewed_by"`
	ReviewedByEmail           string     `json:"reviewed_by_email"`
	ReviewedAt                *time.Time `json:"reviewed_at"`
	PaidBy                    *int64     `json:"paid_by"`
	PaidByEmail               string     `json:"paid_by_email"`
	PaidAt                    *time.Time `json:"paid_at"`
	PayoutReference           string     `json:"payout_reference"`
	AdminNote                 string     `json:"admin_note"`
	RejectReason              string     `json:"reject_reason"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
}

type SubsiteWithdrawalFilter struct {
	SourceType   string
	SubsiteID    *int64
	UserID       *int64
	Status       string
	PayoutMethod string
	Search       string
	pagination.PaginationParams
}

type SubsiteOwnerWithdrawalSummary struct {
	AvailableCommission float64 `json:"available_commission"`
	FrozenCommission    float64 `json:"frozen_commission"`
	PendingWithdrawal   float64 `json:"pending_withdrawal"`
	TotalWithdrawn      float64 `json:"total_withdrawn"`
	PaidWithdrawn       float64 `json:"paid_withdrawn"`
	ClawbackDeducted    float64 `json:"clawback_deducted"`
	DebtBalance         float64 `json:"debt_balance"`
	MinWithdrawalAmount float64 `json:"min_withdrawal_amount"`
	PendingCount        int64   `json:"pending_count"`
}

type SubsiteOwnerWithdrawalListResult struct {
	Items      []SubsiteWithdrawalRequest
	Pagination *pagination.PaginationResult
	Summary    SubsiteOwnerWithdrawalSummary
}

type SubsiteAdminWithdrawalSummary struct {
	PendingCount          int64   `json:"pending_count"`
	ApprovedCount         int64   `json:"approved_count"`
	PendingAmount         float64 `json:"pending_amount"`
	ApprovedAmount        float64 `json:"approved_amount"`
	PaidTotalAmount       float64 `json:"paid_total_amount"`
	SubsitePendingCount   int64   `json:"subsite_pending_count"`
	AffiliatePendingCount int64   `json:"affiliate_pending_count"`
}

type SubsiteAdminWithdrawalListResult struct {
	Items      []SubsiteWithdrawalRequest
	Pagination *pagination.PaginationResult
	Summary    SubsiteAdminWithdrawalSummary
}

type CreateSubsiteWithdrawalInput struct {
	Amount                float64
	PayoutMethod          string
	OwnerNote             string
	IdempotencyKey        string
	ExpectedPayoutVersion string
}

type CreateSubsiteWithdrawalAtomicInput struct {
	SubsiteID             int64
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

type CreateSubsiteWithdrawalAtomicResult struct {
	Withdrawal       *SubsiteWithdrawalRequest
	Wallet           *SubsiteWallet
	OwnerBalance     float64
	IdempotentReplay bool
}

type CancelSubsiteWithdrawalAtomicResult struct {
	Withdrawal    *SubsiteWithdrawalRequest
	Wallet        *SubsiteWallet
	OwnerBalance  float64
	BalanceOffset float64
}

// SubsiteWithdrawalRepository is an optional SubsiteRepository extension for
// subsite payout account management and atomic commission withdrawals.
type SubsiteWithdrawalRepository interface {
	GetPayoutAccount(ctx context.Context, subsiteID int64) (*SubsitePayoutAccount, error)
	GetPayoutAlipayQRBlob(ctx context.Context, subsiteID int64) (*SubsitePayoutQRBlob, error)
	UpsertPayoutAccount(ctx context.Context, subsiteID int64, patch SubsitePayoutAccountPatch) (*SubsitePayoutAccount, error)
	UpsertPayoutAlipayQR(ctx context.Context, subsiteID int64, update SubsitePayoutAlipayQRUpdate) (*SubsitePayoutAccount, error)

	CreateWithdrawalRequestAtomic(ctx context.Context, input CreateSubsiteWithdrawalAtomicInput) (*CreateSubsiteWithdrawalAtomicResult, error)
	CancelWithdrawalRequestAtomic(ctx context.Context, subsiteID, ownerUserID, withdrawalID int64) (*CancelSubsiteWithdrawalAtomicResult, error)
	ApproveWithdrawalRequestAtomic(ctx context.Context, withdrawalID, adminUserID int64, markPaid bool, payoutReference, adminNote string) (*SubsiteWithdrawalRequest, error)
	MarkWithdrawalRequestPaidAtomic(ctx context.Context, withdrawalID, adminUserID int64, payoutReference, adminNote string) (*SubsiteWithdrawalRequest, error)
	RejectWithdrawalRequestAtomic(ctx context.Context, withdrawalID, adminUserID int64, rejectReason, adminNote string) (*SubsiteWithdrawalRequest, error)

	ListWithdrawalRequests(ctx context.Context, subsiteID *int64, filter SubsiteWithdrawalFilter) ([]SubsiteWithdrawalRequest, *pagination.PaginationResult, error)
	GetWithdrawalAlipayQRBlob(ctx context.Context, withdrawalID int64, expectedSubsiteID *int64) (*SubsitePayoutQRBlob, error)
	CountPendingWithdrawalsBySubsiteID(ctx context.Context, subsiteID int64) (int64, error)
	GetAdminWithdrawalSummary(ctx context.Context, subsiteID *int64) (*SubsiteAdminWithdrawalSummary, error)
}

func (s *SubsiteConsoleService) withdrawalRepo() (SubsiteWithdrawalRepository, error) {
	repo, ok := s.repo().(SubsiteWithdrawalRepository)
	if !ok || repo == nil {
		return nil, ErrServiceUnavailable
	}
	return repo, nil
}

func (s *SubsiteConsoleService) loadOwnerUser(ctx context.Context, ownerUserID int64) (*User, error) {
	if s == nil || s.userRepo == nil || ownerUserID <= 0 {
		return nil, ErrServiceUnavailable
	}
	owner, err := s.userRepo.GetByID(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}
	if owner == nil {
		return nil, ErrUserNotFound
	}
	return owner, nil
}

func (s *SubsiteConsoleService) ownerHasEnrolledSecondFactor(ctx context.Context, owner *User) (bool, []Factor, error) {
	if owner == nil {
		return false, nil, ErrUserNotFound
	}
	if owner.TotpEnabled {
		if s.totpService == nil {
			return true, []Factor{FactorTOTP}, nil
		}
		factors, err := s.totpService.RequiredFactorsForUser(ctx, owner)
		if err != nil {
			return true, []Factor{FactorTOTP}, nil
		}
		return true, factors, nil
	}
	if s.totpService == nil {
		return false, nil, ErrServiceUnavailable
	}
	factors, err := s.totpService.RequiredFactorsForUser(ctx, owner)
	if err != nil {
		return false, nil, err
	}
	hasSecondFactor := HasFactor(factors, FactorTOTP) || HasFactor(factors, FactorPasskey)
	return hasSecondFactor, factors, nil
}

func (s *SubsiteConsoleService) buildPayoutVerificationInfo(ctx context.Context, owner *User, host, origin string) SubsitePayoutAccountVerification {
	if owner == nil {
		return SubsitePayoutAccountVerification{}
	}
	email := strings.TrimSpace(owner.Email)
	hasSecondFactor, factors, factorErr := s.ownerHasEnrolledSecondFactor(ctx, owner)
	passkeyEnabled := false
	if factorErr == nil && s.totpService != nil && HasFactor(factors, FactorPasskey) {
		usable, uErr := s.totpService.PasskeyUsableForRequest(ctx, host, origin)
		if uErr == nil && usable {
			passkeyEnabled = true
		}
	}
	// Fail closed: email verification is only offered when factor lookup succeeds
	// AND the owner has no enrolled 2FA factor (TOTP or Passkey).
	emailAvail := factorErr == nil && !hasSecondFactor &&
		email != "" && s.emailService != nil && s.emailService.IsPlatformEmailDeliveryConfigured(ctx)
	return SubsitePayoutAccountVerification{
		OwnerEmailMasked: logredact.MaskEmail(email),
		EmailAvailable:   emailAvail,
		TOTPEnabled:      owner.TotpEnabled,
		PasskeyEnabled:   passkeyEnabled,
	}
}

func buildPayoutAccountView(acc *SubsitePayoutAccount, verification SubsitePayoutAccountVerification) *SubsitePayoutAccountView {
	view := &SubsitePayoutAccountView{
		Verification: verification,
	}
	if acc == nil {
		return view
	}
	view.USDTConfigured = acc.HasUSDT()
	view.USDTNetwork = acc.USDTNetwork
	view.USDTAddress = acc.USDTAddress
	view.USDTLabel = acc.USDTLabel
	if view.USDTConfigured {
		view.USDTVersion = ComputeSubsitePayoutVersion(
			SubsitePayoutMethodUSDT, acc.USDTNetwork, acc.USDTAddress, acc.USDTLabel, "", "",
		)
	}
	view.AlipayConfigured = acc.HasAlipayQR()
	view.AlipayAccountName = acc.AlipayAccountName
	view.AlipayQRMIME = acc.AlipayQRMIME
	view.AlipayQRSHA256 = acc.AlipayQRSHA256
	view.AlipayQRWidth = acc.AlipayQRWidth
	view.AlipayQRHeight = acc.AlipayQRHeight
	view.AlipayQRUpdatedAt = acc.AlipayQRUpdatedAt
	if view.AlipayConfigured {
		view.AlipayVersion = ComputeSubsitePayoutVersion(
			SubsitePayoutMethodAlipay, "", "", "", acc.AlipayAccountName, acc.AlipayQRSHA256,
		)
	}
	view.LastVerifiedMethod = acc.LastVerifiedMethod
	view.LastVerifiedAt = acc.LastVerifiedAt
	if !acc.UpdatedAt.IsZero() {
		ts := acc.UpdatedAt
		view.UpdatedAt = &ts
	}
	return view
}

// precheckOwnerPayoutMutation validates all non-consuming verification prerequisites
// (method, factor eligibility, non-empty code, or passkey step-up grant) without
// burning single-use email codes or TOTP replay windows.
func (s *SubsiteConsoleService) precheckOwnerPayoutMutation(
	ctx context.Context,
	owner *User,
	sessionKey, verifyMethod, verifyCode string,
) (string, error) {
	if owner == nil {
		return "", ErrUserNotFound
	}
	method := strings.ToLower(strings.TrimSpace(verifyMethod))
	code := strings.TrimSpace(verifyCode)

	switch method {
	case SubsitePayoutVerifyMethodEmailCode:
		hasSecondFactor, _, factorErr := s.ownerHasEnrolledSecondFactor(ctx, owner)
		if factorErr != nil {
			return "", ErrServiceUnavailable
		}
		if hasSecondFactor {
			return "", ErrSubsitePayoutEmailForbiddenWith2FA
		}
		if s.emailService == nil {
			return "", subemail.ErrEmailNotConfigured
		}
		if strings.TrimSpace(owner.Email) == "" {
			return "", ErrSubsitePayoutEmailUnavailable
		}
		if code == "" {
			return "", ErrSubsitePayoutVerificationRequired
		}
		return SubsitePayoutVerifyMethodEmailCode, nil

	case SubsitePayoutVerifyMethodTOTP:
		if s.totpService == nil {
			return "", ErrServiceUnavailable
		}
		if !owner.TotpEnabled {
			return "", ErrSubsitePayoutTOTPNotEnabled
		}
		if code == "" {
			return "", ErrSubsitePayoutVerificationRequired
		}
		return SubsitePayoutVerifyMethodTOTP, nil

	case SubsitePayoutVerifyMethodPasskey:
		if s.totpService == nil {
			return "", ErrServiceUnavailable
		}
		factors, err := s.totpService.RequiredFactorsForUser(ctx, owner)
		if err != nil {
			return "", ErrServiceUnavailable
		}
		if !HasFactor(factors, FactorPasskey) || strings.TrimSpace(sessionKey) == "" {
			return "", ErrSubsitePayoutPasskeyNotVerified
		}
		granted, err := s.totpService.HasStepUpGrant(ctx, owner.ID, sessionKey, FactorPasskey)
		if err != nil {
			return "", ErrServiceUnavailable
		}
		if !granted {
			return "", ErrSubsitePayoutPasskeyNotVerified
		}
		return SubsitePayoutVerifyMethodPasskey, nil

	default:
		return "", ErrSubsitePayoutVerificationRequired
	}
}

func (s *SubsiteConsoleService) consumeOwnerPayoutMutation(
	ctx context.Context,
	owner *User,
	method, verifyCode string,
) (string, error) {
	code := strings.TrimSpace(verifyCode)
	switch method {
	case SubsitePayoutVerifyMethodEmailCode:
		if err := s.emailService.VerifySubsitePayoutCode(ctx, owner.ID, owner.Email, code); err != nil {
			return "", err
		}
		return SubsitePayoutVerifyMethodEmailCode, nil
	case SubsitePayoutVerifyMethodTOTP:
		if err := s.totpService.VerifyCode(ctx, owner.ID, code); err != nil {
			return "", err
		}
		return SubsitePayoutVerifyMethodTOTP, nil
	case SubsitePayoutVerifyMethodPasskey:
		return SubsitePayoutVerifyMethodPasskey, nil
	default:
		return "", ErrSubsitePayoutVerificationRequired
	}
}

// verifyOwnerPayoutMutation verifies Email Code (only for owners without 2FA) OR TOTP OR Passkey
// step-up grant before mutating payout destination settings. Must only be called AFTER all input
// validation has succeeded so malformed requests never burn a single-use verify code.
func (s *SubsiteConsoleService) verifyOwnerPayoutMutation(
	ctx context.Context,
	owner *User,
	sessionKey, verifyMethod, verifyCode string,
) (string, error) {
	method, err := s.precheckOwnerPayoutMutation(ctx, owner, sessionKey, verifyMethod, verifyCode)
	if err != nil {
		return "", err
	}
	return s.consumeOwnerPayoutMutation(ctx, owner, method, verifyCode)
}

// GetOwnerPayoutAccount returns the owner's configured payout methods and available
// security verification channels.
func (s *SubsiteConsoleService) GetOwnerPayoutAccount(ctx context.Context, subsite *Subsite, host, origin string) (*SubsitePayoutAccountView, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	acc, err := wRepo.GetPayoutAccount(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	owner, err := s.loadOwnerUser(ctx, subsite.OwnerUserID)
	if err != nil {
		return nil, err
	}
	return buildPayoutAccountView(acc, s.buildPayoutVerificationInfo(ctx, owner, host, origin)), nil
}

// GetOwnerPayoutAlipayQR returns the owner's current Alipay QR image bytes.
func (s *SubsiteConsoleService) GetOwnerPayoutAlipayQR(ctx context.Context, subsite *Subsite) (*SubsitePayoutQRBlob, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	blob, err := wRepo.GetPayoutAlipayQRBlob(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	if blob == nil || len(blob.Data) == 0 || !IsAllowedSubsiteAlipayQRMIME(blob.MIME) {
		return nil, ErrSubsiteAlipayQRNotFound
	}
	return blob, nil
}

// SendOwnerPayoutVerifyCode sends a purpose-isolated 6-digit verification code to
// the owner's bound users.email address (never caller-supplied).
func (s *SubsiteConsoleService) SendOwnerPayoutVerifyCode(ctx context.Context, subsite *Subsite, locale string) (*SubsitePayoutSendVerifyCodeResult, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if s.emailService == nil {
		return nil, subemail.ErrEmailNotConfigured
	}
	owner, err := s.loadOwnerUser(ctx, subsite.OwnerUserID)
	if err != nil {
		return nil, err
	}
	hasSecondFactor, _, factorErr := s.ownerHasEnrolledSecondFactor(ctx, owner)
	if factorErr != nil {
		return nil, ErrServiceUnavailable
	}
	if hasSecondFactor {
		return nil, ErrSubsitePayoutEmailForbiddenWith2FA
	}
	ownerEmail := strings.TrimSpace(owner.Email)
	if ownerEmail == "" {
		return nil, ErrSubsitePayoutEmailUnavailable
	}
	if err := s.emailService.SendSubsitePayoutVerifyCode(ctx, owner.ID, ownerEmail, "", locale); err != nil {
		return nil, err
	}
	return &SubsitePayoutSendVerifyCodeResult{
		CooldownSeconds:  subemail.SubsitePayoutVerifyCodeCooldownSeconds,
		ExpiresInSeconds: subemail.SubsitePayoutVerifyCodeTTLSeconds,
		MaskedEmail:      logredact.MaskEmail(ownerEmail),
	}, nil
}

// UpdateOwnerPayoutAccount validates all input fields first, then verifies Email Code / TOTP / Passkey,
// then atomically updates subsite_payout_accounts.
func (s *SubsiteConsoleService) UpdateOwnerPayoutAccount(
	ctx context.Context,
	subsite *Subsite,
	sessionKey string,
	input SubsitePayoutAccountUpdateInput,
	host, origin string,
) (*SubsitePayoutAccountView, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}

	// Step 1: Validate ALL fields BEFORE verifying/consuming single-use verify codes.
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
		normNet, normErr := NormalizeSubsiteUSDTNetwork(rawNet)
		if normErr != nil {
			return nil, normErr
		}
		normAddr, addrErr := ValidateAndNormalizeSubsiteUSDTAddress(normNet, rawAddr)
		if addrErr != nil {
			return nil, addrErr
		}
		patch.SetUSDT = true
		patch.USDTNetwork = normNet
		patch.USDTAddress = normAddr
	}

	if !input.ClearUSDT && input.USDTLabel != nil {
		label, labelErr := SanitizeSubsiteWithdrawalText(*input.USDTLabel, "usdt_label", SubsitePayoutLabelMaxRunes, false)
		if labelErr != nil {
			return nil, labelErr
		}
		patch.SetUSDTLabel = true
		patch.USDTLabel = label
	}

	if input.AlipayAccountName != nil {
		name, nameErr := SanitizeSubsiteWithdrawalText(*input.AlipayAccountName, "alipay_account_name", SubsiteAlipayAccountNameMaxRunes, false)
		if nameErr != nil {
			return nil, nameErr
		}
		patch.SetAlipayName = true
		patch.AlipayAccountName = name
	}

	// Step 2: Load owner and execute verification gate (Email Code OR TOTP OR Passkey).
	owner, err := s.loadOwnerUser(ctx, subsite.OwnerUserID)
	if err != nil {
		return nil, err
	}
	verifiedMethod, err := s.verifyOwnerPayoutMutation(ctx, owner, sessionKey, input.VerifyMethod, input.VerifyCode)
	if err != nil {
		return nil, err
	}
	patch.VerifiedMethod = verifiedMethod
	patch.VerifiedAt = time.Now().UTC()

	// Step 3: Persist.
	acc, err := wRepo.UpsertPayoutAccount(ctx, subsite.ID, patch)
	if err != nil {
		return nil, err
	}
	return buildPayoutAccountView(acc, s.buildPayoutVerificationInfo(ctx, owner, host, origin)), nil
}

// UploadOwnerPayoutAlipayQR enforces subsite/owner/verification prechecks and header-only
// QR config validation (DecodeConfig) before consuming verification codes, then completes
// verification BEFORE full raster image.Decode, and finally persists the QR blob.
func (s *SubsiteConsoleService) UploadOwnerPayoutAlipayQR(
	ctx context.Context,
	subsite *Subsite,
	sessionKey string,
	input SubsitePayoutAlipayQRUploadInput,
	host, origin string,
) (*SubsitePayoutAccountView, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if subsite.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}

	// Step 1: Lightweight pre-auth, owner & verification-method prechecks (non-consuming, zero image decoding).
	owner, err := s.loadOwnerUser(ctx, subsite.OwnerUserID)
	if err != nil {
		return nil, err
	}
	method, err := s.precheckOwnerPayoutMutation(ctx, owner, sessionKey, input.VerifyMethod, input.VerifyCode)
	if err != nil {
		return nil, err
	}

	// Step 2: Lightweight account-name & header-only QR config validation (DecodeConfig only, no pixel decode)
	// before consuming single-use email/TOTP verification codes.
	var (
		setAlipayName     bool
		cleanedAlipayName string
	)
	if input.AlipayAccountName != nil {
		cleanedName, nameErr := SanitizeSubsiteWithdrawalText(*input.AlipayAccountName, "alipay_account_name", SubsiteAlipayAccountNameMaxRunes, false)
		if nameErr != nil {
			return nil, nameErr
		}
		setAlipayName = true
		cleanedAlipayName = cleanedName
	}
	qrHeader, err := validateSubsiteAlipayQRConfig(input.ImageData)
	if err != nil {
		return nil, err
	}

	// Step 3: Execute verification gate BEFORE full image.Decode so unverified requests never allocate pixel buffers.
	verifiedMethod, err := s.consumeOwnerPayoutMutation(ctx, owner, method, input.VerifyCode)
	if err != nil {
		return nil, err
	}

	// Step 4: Full raster decode & persist.
	validatedQR, err := decodeValidatedSubsiteAlipayQR(input.ImageData, qrHeader)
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
	acc, err := wRepo.UpsertPayoutAlipayQR(ctx, subsite.ID, update)
	if err != nil {
		return nil, err
	}
	return buildPayoutAccountView(acc, s.buildPayoutVerificationInfo(ctx, owner, host, origin)), nil
}

// ListOwnerWithdrawals returns paginated withdrawal history plus live wallet & threshold summary.
func (s *SubsiteConsoleService) ListOwnerWithdrawals(
	ctx context.Context,
	subsite *Subsite,
	filter SubsiteWithdrawalFilter,
) (*SubsiteOwnerWithdrawalListResult, error) {
	if s == nil || subsite == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	s.mergeOwnerAffiliateWalletBestEffort(ctx, subsite.OwnerUserID)
	s.thawSubsiteCommissionsBestEffort(ctx, subsite.ID)
	subID := subsite.ID
	items, pageRes, err := wRepo.ListWithdrawalRequests(ctx, &subID, filter)
	if err != nil {
		return nil, err
	}
	wallet, err := s.repo().GetWalletBySubsiteID(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	if wallet == nil {
		wallet = &SubsiteWallet{SubsiteID: subsite.ID}
	}
	pendingCount, err := wRepo.CountPendingWithdrawalsBySubsiteID(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	minAmount, err := s.subsiteService.ResolveMinWithdrawalAmountStrict(ctx)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []SubsiteWithdrawalRequest{}
	}
	return &SubsiteOwnerWithdrawalListResult{
		Items:      items,
		Pagination: pageRes,
		Summary: SubsiteOwnerWithdrawalSummary{
			AvailableCommission: wallet.AvailableCommission,
			FrozenCommission:    wallet.FrozenCommission,
			PendingWithdrawal:   wallet.PendingWithdrawal,
			TotalWithdrawn:      wallet.TotalWithdrawn,
			PaidWithdrawn:       wallet.PaidWithdrawn,
			ClawbackDeducted:    wallet.ClawbackDeducted,
			DebtBalance:         wallet.DebtBalance,
			MinWithdrawalAmount: minAmount,
			PendingCount:        pendingCount,
		},
	}, nil
}

func generateSubsiteWithdrawalRequestNo() (string, error) {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate withdrawal request no: %w", err)
	}
	return "SW" + time.Now().UTC().Format("20060102150405") + strings.ToUpper(hex.EncodeToString(buf[:])), nil
}

// CreateOwnerWithdrawal validates inputs against the live minimum threshold and
// atomically deducts available_commission -> pending_withdrawal with an immutable payout snapshot.
func (s *SubsiteConsoleService) CreateOwnerWithdrawal(
	ctx context.Context,
	subsite *Subsite,
	input CreateSubsiteWithdrawalInput,
) (*CreateSubsiteWithdrawalAtomicResult, error) {
	if s == nil || subsite == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	s.mergeOwnerAffiliateWalletBestEffort(ctx, subsite.OwnerUserID)
	s.thawSubsiteCommissionsBestEffort(ctx, subsite.ID)

	method, err := NormalizeSubsitePayoutMethod(input.PayoutMethod)
	if err != nil {
		return nil, err
	}
	ownerNote, err := SanitizeSubsiteWithdrawalText(input.OwnerNote, "owner_note", SubsiteWithdrawalNoteMaxRunes, true)
	if err != nil {
		return nil, err
	}
	idemKey, err := ValidateSubsiteWithdrawalIdempotencyKey(input.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	amtDec, intErr := ValidateIntegerWithdrawalAmount(input.Amount, ErrSubsiteWithdrawalAmountInvalid, ErrSubsiteWithdrawalAmountPrecision)
	if intErr != nil {
		if !errors.Is(intErr, ErrSubsiteWithdrawalAmountPrecision) || idemKey == "" {
			return nil, intErr
		}
		// Keyed retry of a pre-release 2-decimal withdrawal: defer precision
		// rejection until CreateWithdrawalRequestAtomic checks the existing
		// idempotency row so exact historical replays still succeed.
		amtDec, err = ValidateLegacyCentWithdrawalAmount(input.Amount, ErrSubsiteWithdrawalAmountInvalid, ErrSubsiteWithdrawalAmountPrecision)
		if err != nil {
			return nil, err
		}
	}
	minAmount, err := s.subsiteService.ResolveMinWithdrawalAmountStrict(ctx)
	if err != nil {
		return nil, err
	}
	minDec := EffectiveIntegerMinWithdrawalAmount(minAmount)
	autoApprove, err := s.subsiteService.ResolveWithdrawalAutoApproveStrict(ctx)
	if err != nil {
		return nil, err
	}
	// Only fail early on minimum amount when there is no idempotency key; keyed replays
	// must check existing withdrawals inside the transaction first in case min_withdrawal_amount
	// was raised after the original submission committed.
	if idemKey == "" && amtDec.LessThan(minDec) {
		return nil, ErrSubsiteWithdrawalAmountTooLow
	}
	expectedVersion := strings.TrimSpace(input.ExpectedPayoutVersion)
	if len(expectedVersion) > 64 || containsDisallowedControlChars(expectedVersion, false) {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "invalid expected_payout_version")
	}
	reqNo, err := generateSubsiteWithdrawalRequestNo()
	if err != nil {
		return nil, err
	}

	res, err := wRepo.CreateWithdrawalRequestAtomic(ctx, CreateSubsiteWithdrawalAtomicInput{
		SubsiteID:             subsite.ID,
		OwnerUserID:           subsite.OwnerUserID,
		RequestNo:             reqNo,
		IdempotencyKey:        idemKey,
		Amount:                amtDec,
		MinAmount:             minDec,
		PayoutMethod:          method,
		OwnerNote:             ownerNote,
		ExpectedPayoutVersion: expectedVersion,
		AutoApprove:           autoApprove,
	})
	if err != nil {
		return nil, err
	}
	if res != nil && res.Wallet != nil {
		if refreshed, wErr := s.repo().GetWalletBySubsiteID(ctx, subsite.ID); wErr == nil && refreshed != nil {
			res.Wallet.PaidWithdrawn = refreshed.PaidWithdrawn
			res.Wallet.ClawbackDeducted = refreshed.ClawbackDeducted
		}
	}
	if s.userRepo != nil {
		if owner, ownerErr := s.userRepo.GetByID(ctx, subsite.OwnerUserID); ownerErr == nil && owner != nil {
			res.OwnerBalance = owner.Balance
		}
	}
	return res, nil
}

// CancelOwnerWithdrawal cancels a pending withdrawal owned by subsite and refunds
// pending_withdrawal (offsetting debt_balance first, remainder to available_commission).
func (s *SubsiteConsoleService) CancelOwnerWithdrawal(
	ctx context.Context,
	subsite *Subsite,
	withdrawalID int64,
) (*CancelSubsiteWithdrawalAtomicResult, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if withdrawalID <= 0 {
		return nil, ErrSubsiteWithdrawalNotFound
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	res, err := wRepo.CancelWithdrawalRequestAtomic(ctx, subsite.ID, subsite.OwnerUserID, withdrawalID)
	if err != nil {
		return nil, err
	}
	if res != nil && res.BalanceOffset > 0 {
		s.syncAffiliateDebtOffsetPostCommit(ctx, subsite.OwnerUserID, "subsite-withdrawal-cancel-debt-offset", res.BalanceOffset)
	}
	if res != nil && res.Wallet != nil {
		if refreshed, wErr := s.repo().GetWalletBySubsiteID(ctx, subsite.ID); wErr == nil && refreshed != nil {
			res.Wallet.PaidWithdrawn = refreshed.PaidWithdrawn
			res.Wallet.ClawbackDeducted = refreshed.ClawbackDeducted
		}
	}
	if s.userRepo != nil {
		if owner, ownerErr := s.userRepo.GetByID(ctx, subsite.OwnerUserID); ownerErr == nil && owner != nil {
			res.OwnerBalance = owner.Balance
		}
	}
	return res, nil
}

// GetOwnerWithdrawalAlipayQR returns the immutable Alipay QR snapshot for a withdrawal
// strictly belonging to the requesting subsite owner (404 on mismatch).
func (s *SubsiteConsoleService) GetOwnerWithdrawalAlipayQR(
	ctx context.Context,
	subsite *Subsite,
	withdrawalID int64,
) (*SubsitePayoutQRBlob, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if withdrawalID <= 0 {
		return nil, ErrSubsiteAlipayQRNotFound
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	subID := subsite.ID
	blob, err := wRepo.GetWithdrawalAlipayQRBlob(ctx, withdrawalID, &subID)
	if err != nil {
		return nil, err
	}
	if blob == nil || len(blob.Data) == 0 || !IsAllowedSubsiteAlipayQRMIME(blob.MIME) {
		return nil, ErrSubsiteAlipayQRNotFound
	}
	return blob, nil
}

// --- Super-Admin Withdrawal Review & Settlement ---

func (s *SubsiteConsoleService) AdminListSubsiteWithdrawals(
	ctx context.Context,
	filter SubsiteWithdrawalFilter,
) (*SubsiteAdminWithdrawalListResult, error) {
	if s == nil {
		return nil, ErrServiceUnavailable
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	items, pageRes, err := wRepo.ListWithdrawalRequests(ctx, nil, filter)
	if err != nil {
		return nil, err
	}
	var summary *SubsiteAdminWithdrawalSummary
	if pRepo, ok := wRepo.(PayoutWithdrawalRepository); ok && pRepo != nil {
		summary, err = pRepo.GetAdminWithdrawalSummaryWithFilter(ctx, filter)
	} else {
		summary, err = wRepo.GetAdminWithdrawalSummary(ctx, filter.SubsiteID)
	}
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []SubsiteWithdrawalRequest{}
	}
	if summary == nil {
		summary = &SubsiteAdminWithdrawalSummary{}
	}
	return &SubsiteAdminWithdrawalListResult{
		Items:      items,
		Pagination: pageRes,
		Summary:    *summary,
	}, nil
}

func (s *SubsiteConsoleService) AdminGetSubsiteWithdrawalAlipayQR(
	ctx context.Context,
	withdrawalID int64,
) (*SubsitePayoutQRBlob, error) {
	if s == nil {
		return nil, ErrServiceUnavailable
	}
	if withdrawalID <= 0 {
		return nil, ErrSubsiteAlipayQRNotFound
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	blob, err := wRepo.GetWithdrawalAlipayQRBlob(ctx, withdrawalID, nil)
	if err != nil {
		return nil, err
	}
	if blob == nil || len(blob.Data) == 0 || !IsAllowedSubsiteAlipayQRMIME(blob.MIME) {
		return nil, ErrSubsiteAlipayQRNotFound
	}
	return blob, nil
}

func (s *SubsiteConsoleService) AdminApproveSubsiteWithdrawal(
	ctx context.Context,
	withdrawalID, adminUserID int64,
	markPaid bool,
	payoutReference, adminNote string,
) (*SubsiteWithdrawalRequest, error) {
	if s == nil {
		return nil, ErrServiceUnavailable
	}
	if withdrawalID <= 0 {
		return nil, ErrSubsiteWithdrawalNotFound
	}
	if markPaid {
		// Require an explicit approve-and-lock step (pending -> approved) before sending funds
		// externally so owners cannot cancel and receive a refund while finance is transferring.
		return nil, ErrSubsiteWithdrawalApproveFirstRequired
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	cleanNote, err := SanitizeSubsiteWithdrawalText(adminNote, "admin_note", SubsiteWithdrawalNoteMaxRunes, true)
	if err != nil {
		return nil, err
	}
	return wRepo.ApproveWithdrawalRequestAtomic(ctx, withdrawalID, adminUserID, false, "", cleanNote)
}

func (s *SubsiteConsoleService) AdminMarkSubsiteWithdrawalPaid(
	ctx context.Context,
	withdrawalID, adminUserID int64,
	payoutReference, adminNote string,
) (*SubsiteWithdrawalRequest, error) {
	if s == nil {
		return nil, ErrServiceUnavailable
	}
	if withdrawalID <= 0 {
		return nil, ErrSubsiteWithdrawalNotFound
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	cleanRef, err := SanitizeSubsiteWithdrawalText(payoutReference, "payout_reference", SubsiteWithdrawalReferenceMaxRunes, false)
	if err != nil {
		return nil, err
	}
	cleanNote, err := SanitizeSubsiteWithdrawalText(adminNote, "admin_note", SubsiteWithdrawalNoteMaxRunes, true)
	if err != nil {
		return nil, err
	}
	return wRepo.MarkWithdrawalRequestPaidAtomic(ctx, withdrawalID, adminUserID, cleanRef, cleanNote)
}

func (s *SubsiteConsoleService) AdminRejectSubsiteWithdrawal(
	ctx context.Context,
	withdrawalID, adminUserID int64,
	rejectReason, adminNote string,
) (*SubsiteWithdrawalRequest, error) {
	if s == nil {
		return nil, ErrServiceUnavailable
	}
	if withdrawalID <= 0 {
		return nil, ErrSubsiteWithdrawalNotFound
	}
	wRepo, err := s.withdrawalRepo()
	if err != nil {
		return nil, err
	}
	cleanReason, err := SanitizeSubsiteWithdrawalText(rejectReason, "reject_reason", SubsiteWithdrawalRejectMaxRunes, true)
	if err != nil {
		return nil, err
	}
	if cleanReason == "" {
		return nil, ErrSubsiteWithdrawalRejectReasonRequired
	}
	cleanNote, err := SanitizeSubsiteWithdrawalText(adminNote, "admin_note", SubsiteWithdrawalNoteMaxRunes, true)
	if err != nil {
		return nil, err
	}
	if pRepo, ok := wRepo.(PayoutWithdrawalRepository); ok && pRepo != nil {
		res, err := pRepo.RejectWithdrawalRequestAtomicWithEffect(ctx, withdrawalID, adminUserID, cleanReason, cleanNote)
		if err != nil {
			return nil, err
		}
		if res != nil && res.Withdrawal != nil && res.BalanceOffset > 0 {
			s.syncAffiliateDebtOffsetPostCommit(ctx, res.Withdrawal.OwnerUserID, "withdrawal-reject-debt-offset", res.BalanceOffset)
		}
		if res == nil {
			return nil, ErrSubsiteWithdrawalNotFound
		}
		return res.Withdrawal, nil
	}
	return wRepo.RejectWithdrawalRequestAtomic(ctx, withdrawalID, adminUserID, cleanReason, cleanNote)
}
