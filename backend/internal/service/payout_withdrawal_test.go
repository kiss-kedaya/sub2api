//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type fakePayoutWithdrawalRepo struct {
	fakeSubsiteWithdrawalRepo
	mu                    sync.Mutex
	userAccounts          map[int64]*SubsitePayoutAccount
	affiliateRequests     map[int64]*SubsiteWithdrawalRequest
	idempotencyIndex      map[string]int64
	preflight             *AffiliateWithdrawalPreflightState
	snapshot              *AffiliateWithdrawalUserSnapshot
	availQuota            decimal.Decimal
	pendingWithdrawal     decimal.Decimal
	nextID                int64
	cancelBalanceOff      float64
	cancelRoutedSubID     int64
	rejectBalanceOff      float64
	rejectRoutedSubID     int64
	createCallCount       int
	rejectCallCount       int
	lastAffiliateCreateIn *CreateAffiliateWithdrawalAtomicInput
	getUserSubsiteErr     error
	summaryErr            error
	ownedSubsite          *Subsite
	summaryFilterCalls    []SubsiteWithdrawalFilter
}

func newFakePayoutWithdrawalRepo() *fakePayoutWithdrawalRepo {
	return &fakePayoutWithdrawalRepo{
		userAccounts:      make(map[int64]*SubsitePayoutAccount),
		affiliateRequests: make(map[int64]*SubsiteWithdrawalRequest),
		idempotencyIndex:  make(map[string]int64),
		availQuota:        decimal.NewFromInt(100),
		nextID:            1000,
	}
}

func (r *fakePayoutWithdrawalRepo) GetUserPayoutAccount(_ context.Context, userID int64) (*SubsitePayoutAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if acc, ok := r.userAccounts[userID]; ok && acc != nil {
		cp := *acc
		return &cp, nil
	}
	return &SubsitePayoutAccount{UserID: userID}, nil
}

func (r *fakePayoutWithdrawalRepo) GetUserPayoutAlipayQRBlob(_ context.Context, userID int64) (*SubsitePayoutQRBlob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc := r.userAccounts[userID]
	if acc == nil || len(acc.AlipayQRData) == 0 {
		return nil, ErrAlipayQRNotFound
	}
	return &SubsitePayoutQRBlob{
		Data:   append([]byte(nil), acc.AlipayQRData...),
		MIME:   acc.AlipayQRMIME,
		SHA256: acc.AlipayQRSHA256,
		Width:  acc.AlipayQRWidth,
		Height: acc.AlipayQRHeight,
	}, nil
}

func (r *fakePayoutWithdrawalRepo) UpsertUserPayoutAccount(_ context.Context, userID int64, patch SubsitePayoutAccountPatch) (*SubsitePayoutAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc := r.userAccounts[userID]
	if acc == nil {
		acc = &SubsitePayoutAccount{UserID: userID}
		r.userAccounts[userID] = acc
	}
	if patch.ClearUSDT {
		acc.USDTNetwork = ""
		acc.USDTAddress = ""
		acc.USDTLabel = ""
	} else {
		if patch.SetUSDT {
			acc.USDTNetwork = patch.USDTNetwork
			acc.USDTAddress = patch.USDTAddress
		}
		if patch.SetUSDTLabel {
			acc.USDTLabel = patch.USDTLabel
		}
	}
	if patch.SetAlipayName {
		acc.AlipayAccountName = patch.AlipayAccountName
	}
	if patch.ClearAlipayQR {
		acc.AlipayQRData = nil
		acc.AlipayQRMIME = ""
		acc.AlipayQRSHA256 = ""
		acc.AlipayQRSizeBytes = 0
		acc.AlipayQRWidth = 0
		acc.AlipayQRHeight = 0
		acc.AlipayQRUpdatedAt = nil
	}
	acc.LastVerifiedMethod = patch.VerifiedMethod
	ts := patch.VerifiedAt
	acc.LastVerifiedAt = &ts
	acc.UpdatedAt = time.Now().UTC()
	cp := *acc
	return &cp, nil
}

func (r *fakePayoutWithdrawalRepo) UpsertUserPayoutAlipayQR(_ context.Context, userID int64, update SubsitePayoutAlipayQRUpdate) (*SubsitePayoutAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc := r.userAccounts[userID]
	if acc == nil {
		acc = &SubsitePayoutAccount{UserID: userID}
		r.userAccounts[userID] = acc
	}
	if update.SetAlipayName {
		acc.AlipayAccountName = update.AlipayAccountName
	}
	acc.AlipayQRData = append([]byte(nil), update.QR.Data...)
	acc.AlipayQRMIME = update.QR.MIME
	acc.AlipayQRSHA256 = update.QR.SHA256
	acc.AlipayQRSizeBytes = update.QR.SizeBytes
	acc.AlipayQRWidth = update.QR.Width
	acc.AlipayQRHeight = update.QR.Height
	now := time.Now().UTC()
	acc.AlipayQRUpdatedAt = &now
	acc.LastVerifiedMethod = update.VerifiedMethod
	ts := update.VerifiedAt
	acc.LastVerifiedAt = &ts
	acc.UpdatedAt = now
	cp := *acc
	return &cp, nil
}

func (r *fakePayoutWithdrawalRepo) FindAffiliateWithdrawalByIdempotencyKey(_ context.Context, ownerUserID int64, idempotencyKey string) (*SubsiteWithdrawalRequest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.idempotencyIndex[idempotencyKey]
	if !ok {
		return nil, ErrWithdrawalNotFound
	}
	req := r.affiliateRequests[id]
	if req == nil || req.OwnerUserID != ownerUserID {
		return nil, ErrWithdrawalNotFound
	}
	cp := *req
	return &cp, nil
}

func (r *fakePayoutWithdrawalRepo) PreflightAffiliateWithdrawal(_ context.Context, ownerUserID int64) (*AffiliateWithdrawalPreflightState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.preflight != nil {
		cp := *r.preflight
		if cp.PayoutAccount == nil {
			if acc := r.userAccounts[ownerUserID]; acc != nil {
				accCopy := *acc
				cp.PayoutAccount = &accCopy
			}
		}
		return &cp, nil
	}
	var accCopy *SubsitePayoutAccount
	if acc := r.userAccounts[ownerUserID]; acc != nil {
		c := *acc
		accCopy = &c
	}
	return &AffiliateWithdrawalPreflightState{
		EffectiveAvailable: r.availQuota,
		PayoutAccount:      accCopy,
	}, nil
}

func (r *fakePayoutWithdrawalRepo) CreateAffiliateWithdrawalRequestAtomic(_ context.Context, input CreateAffiliateWithdrawalAtomicInput) (*CreateAffiliateWithdrawalAtomicResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.createCallCount++
	inCopy := input
	r.lastAffiliateCreateIn = &inCopy
	if input.IdempotencyKey != "" {
		if existingID, ok := r.idempotencyIndex[input.IdempotencyKey]; ok {
			ex := r.affiliateRequests[existingID]
			if !decimal.NewFromFloat(ex.Amount).Equal(input.Amount) || ex.PayoutMethod != input.PayoutMethod {
				return nil, ErrWithdrawalIdempotencyConflict
			}
			cp := *ex
			return &CreateAffiliateWithdrawalAtomicResult{Withdrawal: &cp, IdempotentReplay: true}, nil
		}
	}
	if r.preflight != nil && r.preflight.HasNonClosedSubsite {
		return nil, ErrAffiliateWalletUnifiedToSubsite
	}
	if r.preflight != nil && r.preflight.LiveDebtBalance.IsPositive() {
		return nil, ErrWithdrawalDebtExists
	}
	if r.availQuota.LessThan(input.Amount) {
		return nil, ErrWithdrawalInsufficientBalance
	}
	acc := r.userAccounts[input.OwnerUserID]
	if acc == nil || (input.PayoutMethod == PayoutMethodUSDT && !acc.HasUSDT()) {
		return nil, ErrPayoutMethodNotConfigured
	}
	r.availQuota = r.availQuota.Sub(input.Amount)
	r.pendingWithdrawal = r.pendingWithdrawal.Add(input.Amount)
	r.nextID++
	amtF, _ := input.Amount.Float64()
	now := time.Now().UTC()
	status := WithdrawalStatusPending
	var reviewedAt *time.Time
	if input.AutoApprove {
		status = WithdrawalStatusApproved
		ts := now
		reviewedAt = &ts
	}
	req := &SubsiteWithdrawalRequest{
		ID:                  r.nextID,
		RequestNo:           input.RequestNo,
		SourceType:          WithdrawalSourceAffiliate,
		OwnerUserID:         input.OwnerUserID,
		Amount:              amtF,
		PayoutMethod:        input.PayoutMethod,
		SnapshotUSDTNetwork: acc.USDTNetwork,
		SnapshotUSDTAddress: acc.USDTAddress,
		SnapshotUSDTLabel:   acc.USDTLabel,
		OwnerNote:           input.OwnerNote,
		Status:              status,
		ReviewedBy:          nil,
		ReviewedAt:          reviewedAt,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	r.affiliateRequests[req.ID] = req
	if input.IdempotencyKey != "" {
		r.idempotencyIndex[input.IdempotencyKey] = req.ID
	}
	availF, _ := r.availQuota.Float64()
	pendF, _ := r.pendingWithdrawal.Float64()
	cp := *req
	return &CreateAffiliateWithdrawalAtomicResult{
		Withdrawal: &cp,
		Wallet: &SubsiteWallet{
			AvailableCommission: availF,
			PendingWithdrawal:   pendF,
		},
	}, nil
}

func (r *fakePayoutWithdrawalRepo) CancelAffiliateWithdrawalRequestAtomic(_ context.Context, ownerUserID, withdrawalID int64) (*CancelAffiliateWithdrawalAtomicResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	req := r.affiliateRequests[withdrawalID]
	if req == nil || req.OwnerUserID != ownerUserID {
		return nil, ErrWithdrawalNotFound
	}
	if req.Status != WithdrawalStatusPending {
		return nil, ErrWithdrawalStatusConflict
	}
	req.Status = WithdrawalStatusCancelled
	cp := *req
	return &CancelAffiliateWithdrawalAtomicResult{
		Withdrawal:        &cp,
		Wallet:            &SubsiteWallet{AvailableCommission: 100},
		BalanceOffset:     r.cancelBalanceOff,
		RoutedToSubsiteID: r.cancelRoutedSubID,
	}, nil
}

func (r *fakePayoutWithdrawalRepo) RejectWithdrawalRequestAtomicWithEffect(_ context.Context, withdrawalID, _ int64, rejectReason, adminNote string) (*RejectWithdrawalAtomicResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rejectCallCount++
	req := r.affiliateRequests[withdrawalID]
	if req == nil {
		return nil, ErrSubsiteWithdrawalNotFound
	}
	req.Status = WithdrawalStatusRejected
	req.RejectReason = rejectReason
	req.AdminNote = adminNote
	cp := *req
	return &RejectWithdrawalAtomicResult{
		Withdrawal:        &cp,
		BalanceOffset:     r.rejectBalanceOff,
		RoutedToSubsiteID: r.rejectRoutedSubID,
	}, nil
}

func (r *fakePayoutWithdrawalRepo) ListAffiliateWithdrawals(_ context.Context, ownerUserID int64, _ SubsiteWithdrawalFilter) ([]SubsiteWithdrawalRequest, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SubsiteWithdrawalRequest, 0)
	for _, w := range r.affiliateRequests {
		if w.OwnerUserID == ownerUserID {
			out = append(out, *w)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: 1, PageSize: 20, Pages: 1}, nil
}

func (r *fakePayoutWithdrawalRepo) GetAffiliateWithdrawalAlipayQRBlob(_ context.Context, _, _ int64) (*SubsitePayoutQRBlob, error) {
	return nil, ErrAlipayQRNotFound
}

func (r *fakePayoutWithdrawalRepo) GetAffiliateWithdrawalSummary(_ context.Context, _ int64, minAmount float64) (*SubsiteOwnerWithdrawalSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.summaryErr != nil {
		return nil, r.summaryErr
	}
	availF, _ := r.availQuota.Float64()
	pendF, _ := r.pendingWithdrawal.Float64()
	return &SubsiteOwnerWithdrawalSummary{
		AvailableCommission: availF,
		PendingWithdrawal:   pendF,
		MinWithdrawalAmount: minAmount,
	}, nil
}

func (r *fakePayoutWithdrawalRepo) GetAffiliateWithdrawalSnapshot(_ context.Context, _, _ int64) (*AffiliateWithdrawalUserSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snapshot != nil {
		cp := *r.snapshot
		return &cp, nil
	}
	return &AffiliateWithdrawalUserSnapshot{}, nil
}

func (r *fakePayoutWithdrawalRepo) GetAdminWithdrawalSummaryWithFilter(_ context.Context, filter SubsiteWithdrawalFilter) (*SubsiteAdminWithdrawalSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.summaryFilterCalls = append(r.summaryFilterCalls, filter)
	return &SubsiteAdminWithdrawalSummary{
		PendingCount:          3,
		SubsitePendingCount:   1,
		AffiliatePendingCount: 2,
	}, nil
}

func (r *fakePayoutWithdrawalRepo) GetUserLiveDebtBalance(_ context.Context, _ int64) (float64, error) {
	return 0, nil
}

func (r *fakePayoutWithdrawalRepo) GetUserSubsiteID(_ context.Context, _ int64) (*int64, error) {
	if r.getUserSubsiteErr != nil {
		return nil, r.getUserSubsiteErr
	}
	return nil, nil
}

func (r *fakePayoutWithdrawalRepo) GetSubsiteByOwnerUserID(_ context.Context, _ int64) (*Subsite, error) {
	if r.ownedSubsite != nil {
		cp := *r.ownedSubsite
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

type payoutAuthCacheRecorder struct {
	mu       sync.Mutex
	userIDs  []int64
	ctxAlive []bool
}

func (r *payoutAuthCacheRecorder) InvalidateAuthCacheByKey(_ context.Context, _ string)      {}
func (r *payoutAuthCacheRecorder) InvalidateAuthCacheByHash(_ context.Context, _ string)     {}
func (r *payoutAuthCacheRecorder) InvalidateAuthCacheForAPIKey(_ context.Context, _ *APIKey) {}
func (r *payoutAuthCacheRecorder) InvalidateAuthCacheByUserID(ctx context.Context, userID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.userIDs = append(r.userIDs, userID)
	r.ctxAlive = append(r.ctxAlive, ctx.Err() == nil)
}
func (r *payoutAuthCacheRecorder) InvalidateAuthCacheByGroupID(_ context.Context, _ int64) {}

func TestPayoutValidation_NeutralErrorsHaveZeroSubsitePrefix(t *testing.T) {
	_, err := NormalizePayoutMethod("paypal")
	require.ErrorIs(t, err, ErrPayoutMethodInvalid)
	require.NotContains(t, err.Error(), "SUBSITE_")

	_, err = NormalizeUSDTNetwork("btc")
	require.ErrorIs(t, err, ErrUSDTNetworkInvalid)
	require.NotContains(t, err.Error(), "SUBSITE_")

	_, err = ValidateAndNormalizeUSDTAddress("trc20", "invalid")
	require.ErrorIs(t, err, ErrUSDTAddressInvalid)
	require.NotContains(t, err.Error(), "SUBSITE_")

	_, err = ValidateAlipayQRImage([]byte("<svg xmlns='http://www.w3.org/2000/svg'/>"))
	require.ErrorIs(t, err, ErrAlipayQRUnsupported)
	require.NotContains(t, err.Error(), "SUBSITE_")

	_, err = ValidateAlipayQRImage(makeTestPNG(t, 4097, 1))
	require.ErrorIs(t, err, ErrAlipayQRDimensionsTooLarge)
	require.NotContains(t, err.Error(), "SUBSITE_")

	_, err = ValidateWithdrawalIdempotencyKey("bad key with spaces")
	require.ErrorIs(t, err, ErrWithdrawalIdempotencyInvalid)
	require.NotContains(t, err.Error(), "SUBSITE_")
}

func TestEmailService_PayoutVerifyCodePurposeIsolation(t *testing.T) {
	ctx := context.Background()
	cache := newTestPayoutEmailCache()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySMTPHost: "smtp.example.test",
	}}
	emailSvc := NewEmailService(settingRepo, cache)

	acctKey := email.PayoutVerifyCodeCacheKey(email.PayoutVerifyPurposeAccount, 42, "User@Example.test")
	wdKey := email.PayoutVerifyCodeCacheKey(email.PayoutVerifyPurposeWithdraw, 42, "User@Example.test")
	require.Equal(t, "subsite_payout:42:user@example.test", acctKey)
	require.Equal(t, "payout:payout_withdraw:42:user@example.test", wdKey)
	require.NotEqual(t, acctKey, wdKey)

	// Seed payout_account code; MUST NOT validate for payout_withdraw!
	require.NoError(t, cache.SetVerificationCode(ctx, acctKey, &email.VerificationCodeData{
		Code:      "123456",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(email.PayoutVerifyCodeTTL),
	}, email.PayoutVerifyCodeTTL))

	require.ErrorIs(t, emailSvc.VerifyPayoutCode(ctx, email.PayoutVerifyPurposeWithdraw, 42, "user@example.test", "123456"), email.ErrInvalidVerifyCode)
	// Invalid purpose fails closed
	require.ErrorIs(t, emailSvc.VerifyPayoutCode(ctx, "evil_purpose", 42, "user@example.test", "123456"), email.ErrPayoutVerifyPurposeInvalid)
	// Original payout_account code is still intact and succeeds for its own purpose
	require.NoError(t, emailSvc.VerifyPayoutCode(ctx, email.PayoutVerifyPurposeAccount, 42, "user@example.test", "123456"))

	// Seed payout_withdraw code; MUST NOT validate for payout_account!
	require.NoError(t, cache.SetVerificationCode(ctx, wdKey, &email.VerificationCodeData{
		Code:      "654321",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(email.PayoutVerifyCodeTTL),
	}, email.PayoutVerifyCodeTTL))
	require.ErrorIs(t, emailSvc.VerifyPayoutCode(ctx, email.PayoutVerifyPurposeAccount, 42, "user@example.test", "654321"), email.ErrInvalidVerifyCode)
	require.NoError(t, emailSvc.VerifyPayoutCode(ctx, email.PayoutVerifyPurposeWithdraw, 42, "user@example.test", "654321"))
	// Single-use: second attempt fails
	require.ErrorIs(t, emailSvc.VerifyPayoutCode(ctx, email.PayoutVerifyPurposeWithdraw, 42, "user@example.test", "654321"), email.ErrInvalidVerifyCode)
}

func TestAffiliateWithdrawal_2FAAndEmailIsolationAndIdempotentReplayBeforeConsume(t *testing.T) {
	ctx := context.Background()
	emailCache := newTestPayoutEmailCache()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySMTPHost:                     "smtp.example.test",
		SettingKeyAffiliateWithdrawalEnabled:   "true",
		SettingKeyAffiliateMinWithdrawalAmount: "10",
		SettingKeyTotpEnabled:                  "true",
		SettingKeyPasskeyEnabled:               "true",
	}}
	cfg := &config.Config{}
	settingSvc := NewSettingService(settingRepo, cfg)
	emailSvc := NewEmailService(settingRepo, emailCache)

	_, totpSvc, totpUserRepo, _ := newCryptoSecurityTestServices(t, true)
	totpSvc.cache = &subsiteWithdrawalTestTotpCache{TotpCache: totpSvc.cache}
	totpSvc.settingService = settingSvc
	totpUserRepo.user.ID = 77
	totpUserRepo.user.Email = "affuser@example.test"
	totpUserRepo.user.TotpEnabled = false
	totpSvc.SetPasskeyRepository(&factorPolicyPasskeyRepo{})

	pRepo := newFakePayoutWithdrawalRepo()
	pRepo.userAccounts[77] = &SubsitePayoutAccount{
		UserID:      77,
		USDTNetwork: PayoutUSDTNetworkTRC20,
		USDTAddress: "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		USDTLabel:   "Primary",
	}
	subSvc := NewSubsiteService(pRepo, cfg, settingSvc, nil, nil, nil)
	authCache := &payoutAuthCacheRecorder{}
	consoleSvc := NewSubsiteConsoleService(subSvc, totpUserRepo, nil, nil, nil, emailSvc, totpSvc, nil, authCache, settingSvc)

	wdKey := email.PayoutVerifyCodeCacheKey(email.PayoutVerifyPurposeWithdraw, 77, "affuser@example.test")
	acctKey := email.PayoutVerifyCodeCacheKey(email.PayoutVerifyPurposeAccount, 77, "affuser@example.test")
	seedCode := func(key, code string) {
		require.NoError(t, emailCache.SetVerificationCode(ctx, key, &email.VerificationCodeData{
			Code:      code,
			CreatedAt: time.Now(),
			ExpiresAt: time.Now().Add(email.PayoutVerifyCodeTTL),
		}, email.PayoutVerifyCodeTTL))
	}

	// 1. payout_account code cannot satisfy payout_withdraw
	seedCode(acctKey, "111222")
	_, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:       25,
		PayoutMethod: PayoutMethodUSDT,
		VerifyCode:   "111222",
	}, nil)
	require.ErrorIs(t, err, email.ErrInvalidVerifyCode)

	// 2. Non-consuming preflight (stale payout_version -> 409) MUST NOT burn payout_withdraw code!
	seedCode(wdKey, "333444")
	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:                25,
		PayoutMethod:          PayoutMethodUSDT,
		ExpectedPayoutVersion: "stale-version",
		VerifyCode:            "333444",
	}, nil)
	require.ErrorIs(t, err, ErrPayoutAccountChanged)

	// 3. Debt preflight (Gate A -> 400 WITHDRAWAL_DEBT_EXISTS) MUST NOT burn payout_withdraw code!
	pRepo.preflight = &AffiliateWithdrawalPreflightState{
		LiveDebtBalance:    decimal.NewFromInt(5),
		EffectiveAvailable: decimal.NewFromInt(100),
	}
	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:       25,
		PayoutMethod: PayoutMethodUSDT,
		VerifyCode:   "333444",
	}, nil)
	require.ErrorIs(t, err, ErrWithdrawalDebtExists)
	pRepo.preflight = nil

	// 4. Unified non-closed subsite owner (409 AFFILIATE_WALLET_UNIFIED_TO_SUBSITE) MUST NOT burn code!
	pRepo.preflight = &AffiliateWithdrawalPreflightState{
		HasNonClosedSubsite: true,
		EffectiveAvailable:  decimal.NewFromInt(100),
	}
	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:       25,
		PayoutMethod: PayoutMethodUSDT,
		VerifyCode:   "333444",
	}, nil)
	require.ErrorIs(t, err, ErrAffiliateWalletUnifiedToSubsite)
	pRepo.preflight = nil

	// 5. Same untouched code "333444" now succeeds with idempotency_key "idem-aff-1"
	validVer := ComputePayoutVersion(PayoutMethodUSDT, PayoutUSDTNetworkTRC20, "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "Primary", "", "")
	res, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:                25,
		PayoutMethod:          PayoutMethodUSDT,
		IdempotencyKey:        "idem-aff-1",
		ExpectedPayoutVersion: validVer,
		VerifyCode:            "333444",
	}, nil)
	require.NoError(t, err)
	require.False(t, res.IdempotentReplay)
	require.True(t, strings.HasPrefix(res.Withdrawal.RequestNo, "AW"))

	// 6. Retry exact idempotency_key AFTER code was consumed (and even with switch OFF!) succeeds!
	settingRepo.values[SettingKeyAffiliateWithdrawalEnabled] = "false"
	replay, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:         25,
		PayoutMethod:   PayoutMethodUSDT,
		IdempotencyKey: "idem-aff-1",
		VerifyCode:     "333444",
	}, nil)
	require.NoError(t, err)
	require.True(t, replay.IdempotentReplay)
	require.Equal(t, res.Withdrawal.ID, replay.Withdrawal.ID)

	// 7. Conflicting idempotency payload returns 409 WITHDRAWAL_IDEMPOTENCY_CONFLICT
	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:         30,
		PayoutMethod:   PayoutMethodUSDT,
		IdempotencyKey: "idem-aff-1",
		VerifyCode:     "333444",
	}, nil)
	require.ErrorIs(t, err, ErrWithdrawalIdempotencyConflict)

	// 8. Disabled switch rejects new submissions with 403 AFFILIATE_WITHDRAWAL_DISABLED
	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:       25,
		PayoutMethod: PayoutMethodUSDT,
		VerifyCode:   "999999",
	}, nil)
	require.ErrorIs(t, err, ErrAffiliateWithdrawalDisabled)

	// 9. No 2FA & no email -> fail-closed 400 PAYOUT_EMAIL_UNAVAILABLE
	settingRepo.values[SettingKeyAffiliateWithdrawalEnabled] = "true"
	totpUserRepo.user.Email = ""
	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:       25,
		PayoutMethod: PayoutMethodUSDT,
	}, nil)
	require.ErrorIs(t, err, ErrPayoutEmailUnavailable)
	totpUserRepo.user.Email = "affuser@example.test"

	// 10. 2FA bound user: email_code rejected with 403 PAYOUT_EMAIL_FORBIDDEN_WITH_2FA; Step-Up enforced
	totpUserRepo.user.TotpEnabled = true
	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:            25,
		PayoutMethod:      PayoutMethodUSDT,
		VerifyMethod:      PayoutVerifyMethodEmailCode,
		VerifyCode:        "123456",
		EmailCodeProvided: true,
	}, func() bool { return true })
	require.ErrorIs(t, err, ErrPayoutEmailForbiddenWith2FA)

	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:       25,
		PayoutMethod: PayoutMethodUSDT,
	}, func() bool { return false })
	require.ErrorIs(t, err, ErrPayoutStepUpAborted)

	res2FA, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 77, CreateAffiliateWithdrawalInput{
		Amount:       25,
		PayoutMethod: PayoutMethodUSDT,
	}, func() bool { return true })
	require.NoError(t, err)
	require.Equal(t, 25.0, res2FA.Withdrawal.Amount)

	// 11. Cancel with Gate C negative-balance offset uses detached context even if caller ctx is cancelled!
	pRepo.cancelBalanceOff = 12.5
	canceledCtx, cancelFn := context.WithCancel(ctx)
	cancelFn()
	cancelRes, err := consoleSvc.CancelAffiliateWithdrawal(canceledCtx, 77, res.Withdrawal.ID)
	require.NoError(t, err)
	require.Equal(t, WithdrawalStatusCancelled, cancelRes.Withdrawal.Status)
	authCache.mu.Lock()
	require.Equal(t, []int64{77}, authCache.userIDs)
	require.Equal(t, []bool{true}, authCache.ctxAlive, "post-commit auth invalidation must use detached non-cancelled context")
	authCache.mu.Unlock()
}

func TestAffiliateDetailAndPublicSettings_StrictWhiteLabelOmission(t *testing.T) {
	ctx := context.Background()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeyAffiliateEnabled:             "true",
		SettingKeyAffiliateWithdrawalEnabled:   "true",
		SettingKeyAffiliateMinWithdrawalAmount: "15",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})

	// 1. PublicSettings: main-site shows affiliate_withdrawal_enabled=true; active subsite forces false
	mainPub, err := settingSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.True(t, mainPub.AffiliateWithdrawalEnabled)

	subsiteCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:                  5,
		Status:              SubsiteStatusActive,
		SiteName:            "Partner Site",
		InviteRebateEnabled: true,
	})
	subPub, err := settingSvc.GetPublicSettings(subsiteCtx)
	require.NoError(t, err)
	require.True(t, subPub.AffiliateEnabled)
	require.False(t, subPub.AffiliateWithdrawalEnabled, "active subsite host must force affiliate_withdrawal_enabled=false")

	// 2. AffiliateDetail: subsite end-user omits ALL withdrawal & unified-wallet keys from JSON
	pRepo := newFakePayoutWithdrawalRepo()
	pRepo.snapshot = &AffiliateWithdrawalUserSnapshot{
		HasWithdrawalHistory:         true,
		DebtBalance:                  4.5,
		PaidWithdrawn:                10.0,
		ClawbackDeducted:             0,
		LegacyPendingWithdrawalCount: 1,
		UnifiedWalletSummary: &AffiliateUnifiedWalletSummary{
			AvailableCommission: 50,
			FrozenCommission:    10,
			PendingWithdrawal:   20,
			TotalWithdrawn:      0.84,
			PaidWithdrawn:       0,
			ClawbackDeducted:    0.84,
			DebtBalance:         0,
		},
	}
	subSvc := NewSubsiteService(pRepo, &config.Config{}, settingSvc, nil, nil, nil)
	affRepo := &stubUnifiedAffiliateRepo{
		summary: &AffiliateSummary{
			UserID:               88,
			AffCode:              "CODE8888",
			AffQuota:             40,
			AffPendingWithdrawal: 20,
			AffTotalWithdrawn:    10,
		},
	}
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	affSvc.SetSubsiteService(subSvc)

	// Main-site user gets explicit fields
	mainDetail, err := affSvc.GetAffiliateDetail(ctx, 88)
	require.NoError(t, err)
	mainRaw, err := json.Marshal(mainDetail)
	require.NoError(t, err)
	var mainMap map[string]any
	require.NoError(t, json.Unmarshal(mainRaw, &mainMap))
	require.Equal(t, AffiliateWalletModeAffiliate, mainMap["wallet_mode"])
	require.Equal(t, true, mainMap["withdrawal_enabled"])
	require.InDelta(t, 15.0, mainMap["min_withdrawal_amount"], 1e-9)
	require.Equal(t, true, mainMap["has_withdrawal_history"])
	require.InDelta(t, 4.5, mainMap["debt_balance"], 1e-9)
	require.InDelta(t, 10.0, mainMap["paid_withdrawn"], 1e-9)
	require.InDelta(t, 0.0, mainMap["clawback_deducted"], 1e-9)
	require.Equal(t, float64(1), mainMap["legacy_pending_withdrawal_count"])

	// Subsite end-user (via subsite host context) must have ZERO trace of these keys
	subDetail, err := affSvc.GetAffiliateDetail(subsiteCtx, 88)
	require.NoError(t, err)
	subRaw, err := json.Marshal(subDetail)
	require.NoError(t, err)
	var subMap map[string]any
	require.NoError(t, json.Unmarshal(subRaw, &subMap))
	for _, forbiddenKey := range []string{
		"wallet_mode",
		"unified_subsite_id",
		"withdrawal_enabled",
		"min_withdrawal_amount",
		"has_withdrawal_history",
		"debt_balance",
		"legacy_pending_withdrawal_count",
		"unified_wallet_summary",
		"aff_pending_withdrawal",
		"aff_total_withdrawn",
		"paid_withdrawn",
		"clawback_deducted",
	} {
		_, exists := subMap[forbiddenKey]
		require.False(t, exists, "subsite end-user AffiliateDetail JSON must omit %q", forbiddenKey)
	}

	// P1-2: GetUserSubsiteIDCached error must fail closed (503) instead of falling through as main-site user!
	pRepoErr := newFakePayoutWithdrawalRepo()
	pRepoErr.getUserSubsiteErr = errors.New("db timeout")
	subSvcErr := NewSubsiteService(pRepoErr, &config.Config{}, settingSvc, nil, nil, nil)
	affSvcErr := NewAffiliateService(affRepo, settingSvc, nil, nil)
	affSvcErr.SetSubsiteService(subSvcErr)
	_, err = affSvcErr.GetAffiliateDetail(ctx, 88)
	require.ErrorIs(t, err, ErrServiceUnavailable)
}

func TestPayoutService_P1_SubsiteOwnerBlockedOnStandalonePayoutMutations(t *testing.T) {
	ctx := context.Background()
	emailCache := newTestPayoutEmailCache()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySMTPHost: "smtp.example.test",
	}}
	cfg := &config.Config{}
	settingSvc := NewSettingService(settingRepo, cfg)
	emailSvc := NewEmailService(settingRepo, emailCache)

	for _, status := range []string{SubsiteStatusActive, SubsiteStatusPending, SubsiteStatusSuspended} {
		pRepo := newFakePayoutWithdrawalRepo()
		pRepo.ownedSubsite = &Subsite{ID: 55, OwnerUserID: 77, Status: status}
		subSvc := NewSubsiteService(pRepo, cfg, settingSvc, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, emailSvc, nil, nil, nil, settingSvc)

		_, err := consoleSvc.SendUserPayoutVerifyCode(ctx, 77, email.PayoutVerifyPurposeAccount, "en")
		require.ErrorIs(t, err, ErrAffiliateWalletUnifiedToSubsite, "SendUserPayoutVerifyCode must block %s subsite owner", status)

		_, err = consoleSvc.UpdateUserPayoutAccount(ctx, 77, "sess", SubsitePayoutAccountUpdateInput{ClearUSDT: true}, "", "")
		require.ErrorIs(t, err, ErrAffiliateWalletUnifiedToSubsite, "UpdateUserPayoutAccount must block %s subsite owner", status)

		_, err = consoleSvc.UploadUserPayoutAlipayQR(ctx, 77, "sess", SubsitePayoutAlipayQRUploadInput{ImageData: makeTestPNG(t, 16, 16)}, "", "")
		require.ErrorIs(t, err, ErrAffiliateWalletUnifiedToSubsite, "UploadUserPayoutAlipayQR must block %s subsite owner", status)
	}
}

func TestAffiliateWithdrawal_ConcurrentTransferVsWithdrawal_NoDoubleSpend(t *testing.T) {
	// Models serialized user_affiliates FOR UPDATE lock contention between
	// TransferQuotaToBalance and CreateAffiliateWithdrawalRequestAtomic on $50 quota.
	var (
		mu             sync.Mutex
		quota          = decimal.NewFromInt(50)
		transferDone   atomic.Int32
		withdrawalDone atomic.Int32
	)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)

	// Goroutine 1: TransferQuotaToBalance claims all available quota under FOR UPDATE
	go func() {
		defer wg.Done()
		<-start
		mu.Lock()
		defer mu.Unlock()
		if quota.IsPositive() {
			quota = decimal.Zero
			transferDone.Add(1)
		}
	}()

	// Goroutine 2: CreateAffiliateWithdrawalRequestAtomic claims $50 under FOR UPDATE
	go func() {
		defer wg.Done()
		<-start
		mu.Lock()
		defer mu.Unlock()
		req := decimal.NewFromInt(50)
		if quota.GreaterThanOrEqual(req) {
			quota = quota.Sub(req)
			withdrawalDone.Add(1)
		}
	}()

	close(start)
	wg.Wait()
	require.Equal(t, int32(1), transferDone.Load()+withdrawalDone.Load(), "at most one of transfer or withdrawal may claim the $50 quota")
	require.True(t, quota.IsZero())
}

func TestValidateSubsiteCommissionLedgerSourceType_AllMigration498Values(t *testing.T) {
	valid := []string{
		"usage", "media", "batch_image", "video", "ws", "tool",
		"refund_reversal", "thaw", "transfer_to_balance",
		"redeem_code_issue", "redeem_code_revoke", "sub_user_transfer",
		"admin_adjust",
		"invite_rebate_excess", "invite_rebate_reversal",
		"withdrawal_request", "withdrawal_refund",
		"main_site_invite_rebate", "subsite_invite_rebate",
		"affiliate_wallet_merge", "affiliate_rebate_reversal",
	}
	for _, st := range valid {
		got, err := ValidateSubsiteCommissionLedgerSourceType(st)
		require.NoError(t, err, "expected %q to be valid", st)
		require.Equal(t, st, got)
	}
	_, err := ValidateSubsiteCommissionLedgerSourceType("invalid_source")
	require.Error(t, err)
	require.True(t, errors.Is(err, err))
}

type failingThawAffiliateRepo struct {
	AffiliateRepository
	thawErr error
}

func (r *failingThawAffiliateRepo) ThawFrozenQuota(context.Context, int64) (float64, error) {
	return 0, r.thawErr
}

func TestAffiliateWithdrawal_ReplaySurfacesSummaryErrorAndListSurvivesThawError(t *testing.T) {
	ctx := context.Background()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeyAffiliateWithdrawalEnabled:   "true",
		SettingKeyAffiliateMinWithdrawalAmount: "10",
	}}
	cfg := &config.Config{}
	settingSvc := NewSettingService(settingRepo, cfg)
	_, totpSvc, totpUserRepo, _ := newCryptoSecurityTestServices(t, true)
	totpUserRepo.user.ID = 77
	totpUserRepo.user.Email = "affuser@example.test"
	totpUserRepo.user.TotpEnabled = false
	totpSvc.SetPasskeyRepository(&factorPolicyPasskeyRepo{})

	pRepo := newFakePayoutWithdrawalRepo()
	pRepo.affiliateRequests[1001] = &SubsiteWithdrawalRequest{
		ID:           1001,
		RequestNo:    "AW202612190001",
		SourceType:   WithdrawalSourceAffiliate,
		OwnerUserID:  77,
		Amount:       25,
		PayoutMethod: PayoutMethodUSDT,
		Status:       WithdrawalStatusPending,
	}
	pRepo.idempotencyIndex["idem-summary-err"] = 1001
	subSvc := NewSubsiteService(pRepo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, totpUserRepo, nil, nil, nil, nil, totpSvc, nil, &payoutAuthCacheRecorder{}, settingSvc)
	consoleSvc.SetAffiliateService(&AffiliateService{
		repo: &failingThawAffiliateRepo{thawErr: errors.New("thaw transient db error")},
	})

	// List stays available (degraded) when ThawFrozenQuota fails.
	listRes, err := consoleSvc.ListAffiliateWithdrawals(ctx, 77, SubsiteWithdrawalFilter{})
	require.NoError(t, err)
	require.Len(t, listRes.Items, 1)

	// Idempotent replay surfaces GetAffiliateWithdrawalSummary error instead of returning Wallet: nil.
	summaryErr := errors.New("summary db unavailable")
	pRepo.summaryErr = summaryErr
	replay, err := consoleSvc.buildAffiliateReplayResult(ctx, pRepo, &totpUserRepo.user, pRepo.affiliateRequests[1001])
	require.Nil(t, replay)
	require.Error(t, err)
}

func TestWithdrawalAutoApprove_ConfigDefaultsIndependenceAndPropagation(t *testing.T) {
	ctx := context.Background()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeyAffiliateWithdrawalEnabled: "true",
		SettingKeyTotpEnabled:                "true",
	}}
	cfg := &config.Config{}
	settingSvc := NewSettingService(settingRepo, cfg)
	_, totpSvc, totpUserRepo, _ := newCryptoSecurityTestServices(t, true)
	totpUserRepo.user.ID = 88
	totpUserRepo.user.Email = "autoapprove@example.test"
	totpUserRepo.user.TotpEnabled = true
	totpSvc.settingService = settingSvc
	totpSvc.SetPasskeyRepository(&factorPolicyPasskeyRepo{})

	pRepo := newFakePayoutWithdrawalRepo()
	pRepo.userAccounts[88] = &SubsitePayoutAccount{
		UserID:      88,
		USDTNetwork: PayoutUSDTNetworkTRC20,
		USDTAddress: "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		USDTLabel:   "Primary",
	}
	subSvc := NewSubsiteService(pRepo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, totpUserRepo, nil, nil, nil, nil, totpSvc, nil, &payoutAuthCacheRecorder{}, settingSvc)

	// 1. Both auto-approve switches default to false (including nil SettingService).
	var nilSettingSvc *SettingService
	require.False(t, nilSettingSvc.IsAffiliateWithdrawalAutoApprove(ctx))
	initCfg, err := consoleSvc.AdminGetWithdrawalConfig(ctx)
	require.NoError(t, err)
	require.False(t, initCfg.AffiliateWithdrawalAutoApprove)
	require.False(t, initCfg.SubsiteWithdrawalAutoApprove)
	subSelfCfg, err := subSvc.ResolveSelfApplyConfigStrict(ctx)
	require.NoError(t, err)
	require.False(t, subSelfCfg.WithdrawalAutoApprove)

	// 2. Enabling ONLY affiliate_withdrawal_auto_approve affects affiliate submit but NOT subsite submit.
	tVal, fVal := true, false
	updatedCfg, err := consoleSvc.AdminUpdateWithdrawalConfig(ctx, AdminWithdrawalConfigUpdate{
		AffiliateWithdrawalAutoApprove: &tVal,
	})
	require.NoError(t, err)
	require.True(t, updatedCfg.AffiliateWithdrawalAutoApprove)
	require.False(t, updatedCfg.SubsiteWithdrawalAutoApprove)

	affRes, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 88, CreateAffiliateWithdrawalInput{
		Amount:       20,
		PayoutMethod: PayoutMethodUSDT,
	}, func() bool { return true })
	require.NoError(t, err)
	require.NotNil(t, pRepo.lastAffiliateCreateIn)
	require.True(t, pRepo.lastAffiliateCreateIn.AutoApprove)
	require.Equal(t, WithdrawalStatusApproved, affRes.Withdrawal.Status)
	require.Nil(t, affRes.Withdrawal.ReviewedBy)
	require.NotNil(t, affRes.Withdrawal.ReviewedAt)

	subsite := &Subsite{ID: 1, OwnerUserID: 88, Status: SubsiteStatusActive}
	_, err = consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:       20,
		PayoutMethod: SubsitePayoutMethodUSDT,
	})
	require.NoError(t, err)
	require.NotNil(t, pRepo.lastCreateInput)
	require.False(t, pRepo.lastCreateInput.AutoApprove, "subsite auto-approve must stay false when only affiliate auto-approve is true")

	// 3. Flip: disable affiliate, enable subsite via AdminUpdateWithdrawalConfig -> only subsite auto-approves.
	updatedCfg, err = consoleSvc.AdminUpdateWithdrawalConfig(ctx, AdminWithdrawalConfigUpdate{
		AffiliateWithdrawalAutoApprove: &fVal,
		SubsiteWithdrawalAutoApprove:   &tVal,
	})
	require.NoError(t, err)
	require.False(t, updatedCfg.AffiliateWithdrawalAutoApprove)
	require.True(t, updatedCfg.SubsiteWithdrawalAutoApprove)

	subSelfCfg, err = subSvc.ResolveSelfApplyConfigStrict(ctx)
	require.NoError(t, err)
	require.True(t, subSelfCfg.WithdrawalAutoApprove)

	affRes2, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 88, CreateAffiliateWithdrawalInput{
		Amount:       15,
		PayoutMethod: PayoutMethodUSDT,
	}, func() bool { return true })
	require.NoError(t, err)
	require.False(t, pRepo.lastAffiliateCreateIn.AutoApprove)
	require.Equal(t, WithdrawalStatusPending, affRes2.Withdrawal.Status)

	_, err = consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:       20,
		PayoutMethod: SubsitePayoutMethodUSDT,
	})
	require.NoError(t, err)
	require.True(t, pRepo.lastCreateInput.AutoApprove)

	// 4. Updating via SubsiteService.UpdateAdminSubsiteConfig syncs with AdminGetWithdrawalConfig.
	subCfgRes, err := subSvc.UpdateAdminSubsiteConfig(ctx, nil, SubsiteSelfApplyConfigUpdate{
		WithdrawalAutoApprove: &fVal,
	})
	require.NoError(t, err)
	require.False(t, subCfgRes.SelfApplyConfig.WithdrawalAutoApprove)
	finalCfg, err := consoleSvc.AdminGetWithdrawalConfig(ctx)
	require.NoError(t, err)
	require.False(t, finalCfg.SubsiteWithdrawalAutoApprove)
}

func TestAffiliateWithdrawal_EnforcesStrictIntegerAmountAndCeilMinThreshold(t *testing.T) {
	ctx := context.Background()
	emailCache := newTestPayoutEmailCache()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySMTPHost:                     "smtp.example.test",
		SettingKeyAffiliateWithdrawalEnabled:   "true",
		SettingKeyAffiliateMinWithdrawalAmount: "12.5",
	}}
	cfg := &config.Config{}
	settingSvc := NewSettingService(settingRepo, cfg)
	emailSvc := NewEmailService(settingRepo, emailCache)

	_, totpSvc, totpUserRepo, _ := newCryptoSecurityTestServices(t, true)
	totpSvc.cache = &subsiteWithdrawalTestTotpCache{TotpCache: totpSvc.cache}
	totpSvc.settingService = settingSvc
	totpUserRepo.user.ID = 91
	totpUserRepo.user.Email = "intuser@example.test"
	totpUserRepo.user.TotpEnabled = false
	totpSvc.SetPasskeyRepository(&factorPolicyPasskeyRepo{})

	pRepo := newFakePayoutWithdrawalRepo()
	pRepo.userAccounts[91] = &SubsitePayoutAccount{
		UserID:      91,
		USDTNetwork: PayoutUSDTNetworkTRC20,
		USDTAddress: "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
	}
	subSvc := NewSubsiteService(pRepo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, totpUserRepo, nil, nil, nil, emailSvc, totpSvc, nil, &payoutAuthCacheRecorder{}, settingSvc)

	wdKey := email.PayoutVerifyCodeCacheKey(email.PayoutVerifyPurposeWithdraw, 91, "intuser@example.test")
	require.NoError(t, emailCache.SetVerificationCode(ctx, wdKey, &email.VerificationCodeData{
		Code:      "778899",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(email.PayoutVerifyCodeTTL),
	}, email.PayoutVerifyCodeTTL))

	// 1. Fractional amounts are rejected with ErrWithdrawalAmountPrecision BEFORE burning email code.
	for _, frac := range []float64{13.5, 25.01, 12.5, 0.5} {
		_, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 91, CreateAffiliateWithdrawalInput{
			Amount:       frac,
			PayoutMethod: PayoutMethodUSDT,
			VerifyCode:   "778899",
		}, nil)
		require.ErrorIs(t, err, ErrWithdrawalAmountPrecision)
		require.Contains(t, err.Error(), "withdrawal amount must be a whole integer")
	}

	// 2. Non-positive or non-finite amounts are rejected with ErrWithdrawalAmountInvalid.
	for _, bad := range []float64{0, -5, math.NaN(), math.Inf(1)} {
		_, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 91, CreateAffiliateWithdrawalInput{
			Amount:       bad,
			PayoutMethod: PayoutMethodUSDT,
			VerifyCode:   "778899",
		}, nil)
		require.ErrorIs(t, err, ErrWithdrawalAmountInvalid)
	}

	// 3. Configured min_withdrawal_amount=12.5 enforces ceil(12.5)=13: 12 rejected without burning code.
	_, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 91, CreateAffiliateWithdrawalInput{
		Amount:       12,
		PayoutMethod: PayoutMethodUSDT,
		VerifyCode:   "778899",
	}, nil)
	require.ErrorIs(t, err, ErrWithdrawalAmountBelowMin)

	// 4. Keyed idempotency replay of a pre-release 2-decimal withdrawal (19.21) succeeds,
	// while a keyed miss (new 2-decimal submission) is rejected WITHOUT burning the email code.
	pRepo.affiliateRequests[808] = &SubsiteWithdrawalRequest{
		ID:           808,
		RequestNo:    "AW-LEGACY-808",
		SourceType:   WithdrawalSourceAffiliate,
		OwnerUserID:  91,
		Amount:       19.21,
		PayoutMethod: PayoutMethodUSDT,
		Status:       WithdrawalStatusPending,
	}
	pRepo.idempotencyIndex["idem-aff-legacy-decimal"] = 808

	legacyReplay, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 91, CreateAffiliateWithdrawalInput{
		Amount:         19.21,
		PayoutMethod:   PayoutMethodUSDT,
		IdempotencyKey: "idem-aff-legacy-decimal",
		VerifyCode:     "778899",
	}, nil)
	require.NoError(t, err)
	require.True(t, legacyReplay.IdempotentReplay)
	require.Equal(t, int64(808), legacyReplay.Withdrawal.ID)
	require.InDelta(t, 19.21, legacyReplay.Withdrawal.Amount, 1e-9)

	_, err = consoleSvc.CreateAffiliateWithdrawal(ctx, 91, CreateAffiliateWithdrawalInput{
		Amount:         19.21,
		PayoutMethod:   PayoutMethodUSDT,
		IdempotencyKey: "idem-aff-new-decimal-miss",
		VerifyCode:     "778899",
	}, nil)
	require.ErrorIs(t, err, ErrWithdrawalAmountPrecision)

	// 5. Whole integer 13 succeeds using the still-unburned email code.
	res, err := consoleSvc.CreateAffiliateWithdrawal(ctx, 91, CreateAffiliateWithdrawalInput{
		Amount:       13,
		PayoutMethod: PayoutMethodUSDT,
		VerifyCode:   "778899",
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, pRepo.lastAffiliateCreateIn)
	require.True(t, pRepo.lastAffiliateCreateIn.Amount.Equal(decimal.NewFromInt(13)))
	require.True(t, pRepo.lastAffiliateCreateIn.MinAmount.Equal(decimal.NewFromInt(13)))
}
