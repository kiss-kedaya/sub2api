//go:build unit

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func testEncodeBase58(data []byte) string {
	leadingZeros := 0
	for leadingZeros < len(data) && data[leadingZeros] == 0 {
		leadingZeros++
	}
	num := new(big.Int).SetBytes(data)
	rem := new(big.Int)
	var chars []byte
	for num.Sign() > 0 {
		num.DivMod(num, base58Radix, rem)
		chars = append(chars, base58Alphabet[rem.Int64()])
	}
	for i := 0; i < leadingZeros; i++ {
		chars = append(chars, '1')
	}
	for i, j := 0, len(chars)-1; i < j; i, j = i+1, j-1 {
		chars[i], chars[j] = chars[j], chars[i]
	}
	return string(chars)
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}))
	return buf.Bytes()
}

func makeTestGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	p := color.Palette{color.Black, color.White}
	img := image.NewPaletted(image.Rect(0, 0, w, h), p)
	var buf bytes.Buffer
	require.NoError(t, gif.Encode(&buf, img, nil))
	return buf.Bytes()
}

func TestValidateAndNormalizeSubsiteUSDTAddress(t *testing.T) {
	// Valid TRC20 (well-known Tron mainnet USDT address)
	trcAddr := "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"
	got, err := ValidateAndNormalizeSubsiteUSDTAddress("TRC20", "  "+trcAddr+"  ")
	require.NoError(t, err)
	require.Equal(t, trcAddr, got)

	// Corrupted TRC20 checksum
	badTRC := trcAddr[:len(trcAddr)-1] + "u"
	_, err = ValidateAndNormalizeSubsiteUSDTAddress("trc20", badTRC)
	require.ErrorIs(t, err, ErrSubsiteUSDTAddressInvalid)

	// TRC20 wrong prefix byte (0x42 instead of 0x41)
	raw25 := make([]byte, 25)
	raw25[0] = 0x42
	raw25[1] = 0x11
	h1 := sha256.Sum256(raw25[:21])
	h2 := sha256.Sum256(h1[:])
	copy(raw25[21:], h2[:4])
	_, err = ValidateAndNormalizeSubsiteUSDTAddress("trc20", testEncodeBase58(raw25))
	require.ErrorIs(t, err, ErrSubsiteUSDTAddressInvalid)

	// Valid EVM lowercase -> normalized EIP-55
	eip55 := "0xdAC17F958D2ee523a2206206994597C13D831ec7"
	for _, net := range []string{"erc20", "bep20", "polygon"} {
		gotLower, err := ValidateAndNormalizeSubsiteUSDTAddress(net, strings.ToLower(eip55))
		require.NoError(t, err)
		require.Equal(t, eip55, gotLower)

		gotUpper, err := ValidateAndNormalizeSubsiteUSDTAddress(net, "0x"+strings.ToUpper(eip55[2:]))
		require.NoError(t, err)
		require.Equal(t, eip55, gotUpper)

		gotMixed, err := ValidateAndNormalizeSubsiteUSDTAddress(net, eip55)
		require.NoError(t, err)
		require.Equal(t, eip55, gotMixed)

		// Bad mixed-case EIP-55
		badMixed := "0xDAC17F958D2ee523a2206206994597C13D831ec7"
		_, err = ValidateAndNormalizeSubsiteUSDTAddress(net, badMixed)
		require.ErrorIs(t, err, ErrSubsiteUSDTAddressInvalid)

		// Zero address rejected
		_, err = ValidateAndNormalizeSubsiteUSDTAddress(net, "0x0000000000000000000000000000000000000000")
		require.ErrorIs(t, err, ErrSubsiteUSDTAddressInvalid)
	}

	// Valid Solana 32-byte Base58
	solAddr := "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB"
	gotSol, err := ValidateAndNormalizeSubsiteUSDTAddress("solana", solAddr)
	require.NoError(t, err)
	require.Equal(t, solAddr, gotSol)

	// Valid Solana with leading zero byte ('1' prefix)
	solLeadingZero := make([]byte, 32)
	solLeadingZero[31] = 0x7f
	solLeadingZeroAddr := testEncodeBase58(solLeadingZero)
	gotSolZero, err := ValidateAndNormalizeSubsiteUSDTAddress("solana", solLeadingZeroAddr)
	require.NoError(t, err)
	require.Equal(t, solLeadingZeroAddr, gotSolZero)

	// All-zero 32-byte Solana rejected
	_, err = ValidateAndNormalizeSubsiteUSDTAddress("solana", strings.Repeat("1", 32))
	require.ErrorIs(t, err, ErrSubsiteUSDTAddressInvalid)

	// 31-byte Solana rejected
	sol31 := make([]byte, 31)
	sol31[0] = 0x99
	_, err = ValidateAndNormalizeSubsiteUSDTAddress("solana", testEncodeBase58(sol31))
	require.ErrorIs(t, err, ErrSubsiteUSDTAddressInvalid)

	// Invalid network
	_, err = ValidateAndNormalizeSubsiteUSDTAddress("arbitrum", eip55)
	require.ErrorIs(t, err, ErrSubsiteUSDTNetworkInvalid)
}

func TestValidateSubsiteAlipayQRImage(t *testing.T) {
	pngBytes := makeTestPNG(t, 12, 16)
	res, err := ValidateSubsiteAlipayQRImage(pngBytes)
	require.NoError(t, err)
	require.Equal(t, "image/png", res.MIME)
	require.Equal(t, 12, res.Width)
	require.Equal(t, 16, res.Height)
	require.Equal(t, len(pngBytes), res.SizeBytes)
	sum := sha256.Sum256(pngBytes)
	require.Equal(t, hex.EncodeToString(sum[:]), res.SHA256)

	jpegBytes := makeTestJPEG(t, 8, 8)
	resJ, err := ValidateSubsiteAlipayQRImage(jpegBytes)
	require.NoError(t, err)
	require.Equal(t, "image/jpeg", resJ.MIME)

	gifBytes := makeTestGIF(t, 6, 6)
	resG, err := ValidateSubsiteAlipayQRImage(gifBytes)
	require.NoError(t, err)
	require.Equal(t, "image/gif", resG.MIME)

	// Empty rejected
	_, err = ValidateSubsiteAlipayQRImage(nil)
	require.ErrorIs(t, err, ErrSubsiteAlipayQRInvalid)

	// >2 MiB rejected
	oversized := make([]byte, SubsiteAlipayQRMaxBytes+1)
	_, err = ValidateSubsiteAlipayQRImage(oversized)
	require.ErrorIs(t, err, ErrSubsiteAlipayQRTooLarge)

	// SVG rejected
	_, err = ValidateSubsiteAlipayQRImage([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	require.ErrorIs(t, err, ErrSubsiteAlipayQRUnsupported)

	// GIF89a header + HTML polyglot rejected by full decode
	polyglot := append([]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00"), []byte("<html><script>alert(1)</script></html>")...)
	_, err = ValidateSubsiteAlipayQRImage(polyglot)
	require.ErrorIs(t, err, ErrSubsiteAlipayQRInvalid)

	// Truncated PNG rejected by full decode
	_, err = ValidateSubsiteAlipayQRImage(pngBytes[:len(pngBytes)/2])
	require.ErrorIs(t, err, ErrSubsiteAlipayQRInvalid)

	// Dimension/pixel limits: mobile Alipay posters (e.g. 1500x2600) and boundary
	// 4096px sides are allowed, while >4096px returns dedicated ErrSubsiteAlipayQRDimensionsTooLarge.
	require.Equal(t, 4096, SubsiteAlipayQRMaxDimension)
	require.Equal(t, 16_777_216, SubsiteAlipayQRMaxPixels)
	resPoster, err := ValidateSubsiteAlipayQRImage(makeTestPNG(t, 1500, 2600))
	require.NoError(t, err)
	require.Equal(t, 1500, resPoster.Width)
	require.Equal(t, 2600, resPoster.Height)

	resMaxW, err := ValidateSubsiteAlipayQRImage(makeTestPNG(t, 4096, 1))
	require.NoError(t, err)
	require.Equal(t, 4096, resMaxW.Width)
	require.Equal(t, 1, resMaxW.Height)

	_, err = ValidateSubsiteAlipayQRImage(makeTestPNG(t, 4097, 1))
	require.ErrorIs(t, err, ErrSubsiteAlipayQRDimensionsTooLarge)

	_, err = ValidateSubsiteAlipayQRImage(makeTestPNG(t, 1, 4097))
	require.ErrorIs(t, err, ErrSubsiteAlipayQRDimensionsTooLarge)

	// 16-bit PNG color models (NRGBA64, RGBA64, Gray16) rejected at DecodeConfig stage.
	for _, tc := range []struct {
		name string
		img  image.Image
	}{
		{"nrgba64", image.NewNRGBA64(image.Rect(0, 0, 8, 8))},
		{"rgba64", image.NewRGBA64(image.Rect(0, 0, 8, 8))},
		{"gray16", image.NewGray16(image.Rect(0, 0, 8, 8))},
	} {
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, tc.img), tc.name)
		_, cfgErr := validateSubsiteAlipayQRConfig(buf.Bytes())
		require.ErrorIs(t, cfgErr, ErrSubsiteAlipayQRInvalid, "DecodeConfig must reject 16-bit %s", tc.name)
		_, fullErr := ValidateSubsiteAlipayQRImage(buf.Bytes())
		require.ErrorIs(t, fullErr, ErrSubsiteAlipayQRInvalid, "ValidateSubsiteAlipayQRImage must reject 16-bit %s", tc.name)
	}
}

func TestSanitizeSubsiteWithdrawalText(t *testing.T) {
	got, err := SanitizeSubsiteWithdrawalText("  <b>My Wallet</b>  ", "usdt_label", 80, false)
	require.NoError(t, err)
	require.Equal(t, "My Wallet", got)

	// NUL byte rejected
	_, err = SanitizeSubsiteWithdrawalText("abc\x00def", "usdt_label", 80, false)
	require.Error(t, err)

	// Newline rejected for single-line field
	_, err = SanitizeSubsiteWithdrawalText("line1\nline2", "usdt_label", 80, false)
	require.Error(t, err)

	// Newline allowed for multiline note
	note, err := SanitizeSubsiteWithdrawalText("line1\nline2", "owner_note", 500, true)
	require.NoError(t, err)
	require.Equal(t, "line1\nline2", note)

	// Control char rejected even in multiline
	_, err = SanitizeSubsiteWithdrawalText("bad\x1b[31m", "owner_note", 500, true)
	require.Error(t, err)

	// Max rune enforcement
	_, err = SanitizeSubsiteWithdrawalText(strings.Repeat("a", 81), "usdt_label", 80, false)
	require.Error(t, err)
}

func TestValidateSubsiteWithdrawalIdempotencyKey_NoRewrite(t *testing.T) {
	got, err := ValidateSubsiteWithdrawalIdempotencyKey("  wd-2026:abc_123.xyz  ")
	require.NoError(t, err)
	require.Equal(t, "wd-2026:abc_123.xyz", got)

	empty, err := ValidateSubsiteWithdrawalIdempotencyKey("   ")
	require.NoError(t, err)
	require.Equal(t, "", empty)

	// HTML entities and tags must be rejected rather than silently rewritten or emptied.
	for _, bad := range []string{"A&amp;B", "<b>only</b>", "has space", "bad\nline", strings.Repeat("a", SubsiteWithdrawalIdempotencyMaxChar+1)} {
		_, err := ValidateSubsiteWithdrawalIdempotencyKey(bad)
		require.ErrorIs(t, err, ErrSubsiteWithdrawalIdempotencyInvalid, "expected rejection for %q", bad)
	}
}

type testPayoutEmailCache struct {
	mu    sync.Mutex
	codes map[string]*email.VerificationCodeData
}

func newTestPayoutEmailCache() *testPayoutEmailCache {
	return &testPayoutEmailCache{codes: make(map[string]*email.VerificationCodeData)}
}

func (c *testPayoutEmailCache) GetVerificationCode(_ context.Context, key string) (*email.VerificationCodeData, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.codes[strings.ToLower(key)]
	if !ok {
		return nil, email.ErrInvalidVerifyCode
	}
	cp := *d
	return &cp, nil
}

func (c *testPayoutEmailCache) SetVerificationCode(_ context.Context, key string, data *email.VerificationCodeData, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *data
	c.codes[strings.ToLower(key)] = &cp
	return nil
}

func (c *testPayoutEmailCache) DeleteVerificationCode(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.codes, strings.ToLower(key))
	return nil
}

func (c *testPayoutEmailCache) GetNotifyVerifyCode(context.Context, string) (*email.VerificationCodeData, error) {
	return nil, email.ErrInvalidVerifyCode
}
func (c *testPayoutEmailCache) SetNotifyVerifyCode(context.Context, string, *email.VerificationCodeData, time.Duration) error {
	return nil
}
func (c *testPayoutEmailCache) DeleteNotifyVerifyCode(context.Context, string) error { return nil }
func (c *testPayoutEmailCache) GetPasswordResetToken(context.Context, string) (*email.PasswordResetTokenData, error) {
	return nil, email.ErrInvalidResetToken
}
func (c *testPayoutEmailCache) SetPasswordResetToken(context.Context, string, *email.PasswordResetTokenData, time.Duration) error {
	return nil
}
func (c *testPayoutEmailCache) DeletePasswordResetToken(context.Context, string) error { return nil }
func (c *testPayoutEmailCache) IsPasswordResetEmailInCooldown(context.Context, string) bool {
	return false
}
func (c *testPayoutEmailCache) SetPasswordResetEmailCooldown(context.Context, string, time.Duration) error {
	return nil
}
func (c *testPayoutEmailCache) IncrNotifyCodeUserRate(context.Context, int64, time.Duration) (int64, error) {
	return 1, nil
}
func (c *testPayoutEmailCache) GetNotifyCodeUserRate(context.Context, int64) (int64, error) {
	return 0, nil
}

type fakeSubsiteWithdrawalRepo struct {
	SubsiteRepository
	mu              sync.Mutex
	account         *SubsitePayoutAccount
	qrBlob          *SubsitePayoutQRBlob
	withdrawals     []SubsiteWithdrawalRequest
	idempotencyRows map[string]SubsiteWithdrawalRequest
	wallet          *SubsiteWallet
	lastCreateInput *CreateSubsiteWithdrawalAtomicInput
	auditLogs       []SubsiteAuditLog
}

func (r *fakeSubsiteWithdrawalRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditLogs = append(r.auditLogs, *log)
	return nil
}

func (r *fakeSubsiteWithdrawalRepo) GetWalletBySubsiteID(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wallet != nil {
		cp := *r.wallet
		return &cp, nil
	}
	return &SubsiteWallet{SubsiteID: subsiteID}, nil
}

func (r *fakeSubsiteWithdrawalRepo) GetPayoutAccount(_ context.Context, subsiteID int64) (*SubsitePayoutAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.account != nil {
		cp := *r.account
		return &cp, nil
	}
	return &SubsitePayoutAccount{SubsiteID: subsiteID}, nil
}

func (r *fakeSubsiteWithdrawalRepo) GetPayoutAlipayQRBlob(_ context.Context, _ int64) (*SubsitePayoutQRBlob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.qrBlob == nil {
		return nil, ErrSubsiteAlipayQRNotFound
	}
	cp := *r.qrBlob
	return &cp, nil
}

func (r *fakeSubsiteWithdrawalRepo) UpsertPayoutAccount(_ context.Context, subsiteID int64, patch SubsitePayoutAccountPatch) (*SubsitePayoutAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.account == nil {
		r.account = &SubsitePayoutAccount{SubsiteID: subsiteID}
	}
	if patch.ClearUSDT {
		r.account.USDTNetwork = ""
		r.account.USDTAddress = ""
		r.account.USDTLabel = ""
	} else {
		if patch.SetUSDT {
			r.account.USDTNetwork = patch.USDTNetwork
			r.account.USDTAddress = patch.USDTAddress
		}
		if patch.SetUSDTLabel {
			r.account.USDTLabel = patch.USDTLabel
		}
	}
	if patch.SetAlipayName {
		r.account.AlipayAccountName = patch.AlipayAccountName
	}
	if patch.ClearAlipayQR {
		r.account.AlipayQRData = nil
		r.account.AlipayQRMIME = ""
		r.account.AlipayQRSHA256 = ""
		r.account.AlipayQRSizeBytes = 0
		r.account.AlipayQRWidth = 0
		r.account.AlipayQRHeight = 0
		r.account.AlipayQRUpdatedAt = nil
		r.qrBlob = nil
	}
	now := time.Now().UTC()
	r.account.LastVerifiedMethod = patch.VerifiedMethod
	r.account.LastVerifiedAt = &now
	r.account.UpdatedAt = now
	cp := *r.account
	return &cp, nil
}

func (r *fakeSubsiteWithdrawalRepo) UpsertPayoutAlipayQR(_ context.Context, subsiteID int64, update SubsitePayoutAlipayQRUpdate) (*SubsitePayoutAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.account == nil {
		r.account = &SubsitePayoutAccount{SubsiteID: subsiteID}
	}
	if update.SetAlipayName {
		r.account.AlipayAccountName = update.AlipayAccountName
	}
	now := time.Now().UTC()
	r.account.AlipayQRData = update.QR.Data
	r.account.AlipayQRMIME = update.QR.MIME
	r.account.AlipayQRSHA256 = update.QR.SHA256
	r.account.AlipayQRSizeBytes = update.QR.SizeBytes
	r.account.AlipayQRWidth = update.QR.Width
	r.account.AlipayQRHeight = update.QR.Height
	r.account.AlipayQRUpdatedAt = &now
	r.account.LastVerifiedMethod = update.VerifiedMethod
	r.account.LastVerifiedAt = &now
	r.account.UpdatedAt = now
	r.qrBlob = &SubsitePayoutQRBlob{
		Data:   update.QR.Data,
		MIME:   update.QR.MIME,
		SHA256: update.QR.SHA256,
		Width:  update.QR.Width,
		Height: update.QR.Height,
	}
	cp := *r.account
	return &cp, nil
}

func (r *fakeSubsiteWithdrawalRepo) CreateWithdrawalRequestAtomic(_ context.Context, input CreateSubsiteWithdrawalAtomicInput) (*CreateSubsiteWithdrawalAtomicResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cpIn := input
	r.lastCreateInput = &cpIn
	if input.IdempotencyKey != "" && r.idempotencyRows != nil {
		if existing, ok := r.idempotencyRows[input.IdempotencyKey]; ok {
			existingAmt := decimal.NewFromFloat(existing.Amount).Truncate(8)
			if !existingAmt.Equal(input.Amount.Truncate(8)) || existing.PayoutMethod != input.PayoutMethod {
				return nil, ErrSubsiteWithdrawalIdempotencyConflict
			}
			cp := existing
			w := &SubsiteWallet{
				SubsiteID:           input.SubsiteID,
				AvailableCommission: 50,
				PendingWithdrawal:   existing.Amount,
			}
			return &CreateSubsiteWithdrawalAtomicResult{
				Withdrawal:       &cp,
				Wallet:           w,
				IdempotentReplay: true,
			}, nil
		}
	}
	if !input.Amount.Equal(input.Amount.Truncate(0)) {
		return nil, ErrSubsiteWithdrawalAmountPrecision
	}
	amtF, _ := input.Amount.Float64()
	item := &SubsiteWithdrawalRequest{
		ID:           101,
		RequestNo:    input.RequestNo,
		SubsiteID:    input.SubsiteID,
		OwnerUserID:  input.OwnerUserID,
		Amount:       amtF,
		PayoutMethod: input.PayoutMethod,
		OwnerNote:    input.OwnerNote,
		Status:       SubsiteWithdrawalStatusPending,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
	w := &SubsiteWallet{
		SubsiteID:           input.SubsiteID,
		AvailableCommission: 50,
		PendingWithdrawal:   amtF,
	}
	return &CreateSubsiteWithdrawalAtomicResult{Withdrawal: item, Wallet: w}, nil
}

func (r *fakeSubsiteWithdrawalRepo) CancelWithdrawalRequestAtomic(_ context.Context, subsiteID, ownerUserID, withdrawalID int64) (*CancelSubsiteWithdrawalAtomicResult, error) {
	return &CancelSubsiteWithdrawalAtomicResult{
		Withdrawal: &SubsiteWithdrawalRequest{ID: withdrawalID, SubsiteID: subsiteID, OwnerUserID: ownerUserID, Status: SubsiteWithdrawalStatusCancelled},
		Wallet:     &SubsiteWallet{SubsiteID: subsiteID, AvailableCommission: 100, PendingWithdrawal: 0},
	}, nil
}

func (r *fakeSubsiteWithdrawalRepo) ApproveWithdrawalRequestAtomic(_ context.Context, withdrawalID, adminUserID int64, markPaid bool, payoutReference, adminNote string) (*SubsiteWithdrawalRequest, error) {
	status := SubsiteWithdrawalStatusApproved
	if markPaid {
		status = SubsiteWithdrawalStatusPaid
	}
	return &SubsiteWithdrawalRequest{
		ID:              withdrawalID,
		SubsiteID:       1,
		Status:          status,
		ReviewedBy:      &adminUserID,
		PayoutReference: payoutReference,
		AdminNote:       adminNote,
	}, nil
}

func (r *fakeSubsiteWithdrawalRepo) MarkWithdrawalRequestPaidAtomic(_ context.Context, withdrawalID, adminUserID int64, payoutReference, adminNote string) (*SubsiteWithdrawalRequest, error) {
	return &SubsiteWithdrawalRequest{
		ID:              withdrawalID,
		SubsiteID:       1,
		Status:          SubsiteWithdrawalStatusPaid,
		PaidBy:          &adminUserID,
		PayoutReference: payoutReference,
		AdminNote:       adminNote,
	}, nil
}

func (r *fakeSubsiteWithdrawalRepo) RejectWithdrawalRequestAtomic(_ context.Context, withdrawalID, adminUserID int64, rejectReason, adminNote string) (*SubsiteWithdrawalRequest, error) {
	return &SubsiteWithdrawalRequest{
		ID:           withdrawalID,
		SubsiteID:    1,
		Status:       SubsiteWithdrawalStatusRejected,
		ReviewedBy:   &adminUserID,
		RejectReason: rejectReason,
		AdminNote:    adminNote,
	}, nil
}

func (r *fakeSubsiteWithdrawalRepo) ListWithdrawalRequests(_ context.Context, _ *int64, filter SubsiteWithdrawalFilter) ([]SubsiteWithdrawalRequest, *pagination.PaginationResult, error) {
	return r.withdrawals, &pagination.PaginationResult{Total: int64(len(r.withdrawals)), Page: filter.Page, PageSize: filter.PageSize, Pages: 1}, nil
}

func (r *fakeSubsiteWithdrawalRepo) GetWithdrawalAlipayQRBlob(_ context.Context, _ int64, expectedSubsiteID *int64) (*SubsitePayoutQRBlob, error) {
	if expectedSubsiteID != nil && *expectedSubsiteID != 1 {
		return nil, ErrSubsiteAlipayQRNotFound
	}
	if r.qrBlob == nil {
		return nil, ErrSubsiteAlipayQRNotFound
	}
	cp := *r.qrBlob
	return &cp, nil
}

func (r *fakeSubsiteWithdrawalRepo) CountPendingWithdrawalsBySubsiteID(_ context.Context, _ int64) (int64, error) {
	return 1, nil
}

func (r *fakeSubsiteWithdrawalRepo) GetAdminWithdrawalSummary(_ context.Context, _ *int64) (*SubsiteAdminWithdrawalSummary, error) {
	return &SubsiteAdminWithdrawalSummary{PendingCount: 2, ApprovedCount: 1, PendingAmount: 50, ApprovedAmount: 25, PaidTotalAmount: 100}, nil
}

func TestEmailService_SubsitePayoutCodePurposeIsolationAndAttempts(t *testing.T) {
	ctx := context.Background()
	cache := newTestPayoutEmailCache()
	emailSvc := NewEmailService(nil, cache)

	// Seed a regular registration/login code for the same email; it MUST NOT satisfy payout verify.
	require.NoError(t, cache.SetVerificationCode(ctx, "owner@example.com", &email.VerificationCodeData{
		Code:      "111111",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(15 * time.Minute),
	}, 15*time.Minute))
	require.ErrorIs(t, emailSvc.VerifySubsitePayoutCode(ctx, 42, "owner@example.com", "111111"), email.ErrInvalidVerifyCode)

	// Seed payout code for user 42
	key42 := email.SubsitePayoutVerifyCodeCacheKey(42, "owner@example.com")
	require.Equal(t, "subsite_payout:42:owner@example.com", key42)
	require.NoError(t, cache.SetVerificationCode(ctx, key42, &email.VerificationCodeData{
		Code:      "654321",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(email.SubsitePayoutVerifyCodeTTL),
	}, email.SubsitePayoutVerifyCodeTTL))

	// Cross-user isolation: user 43 cannot consume user 42's code
	require.ErrorIs(t, emailSvc.VerifySubsitePayoutCode(ctx, 43, "owner@example.com", "654321"), email.ErrInvalidVerifyCode)

	// Regular login VerifyCode cannot consume payout code
	require.ErrorIs(t, emailSvc.VerifyCode(ctx, "owner@example.com", "654321"), email.ErrInvalidVerifyCode)

	// Valid consume succeeds once and deletes key (single-use)
	require.NoError(t, emailSvc.VerifySubsitePayoutCode(ctx, 42, "OWNER@example.com", "654321"))
	require.ErrorIs(t, emailSvc.VerifySubsitePayoutCode(ctx, 42, "owner@example.com", "654321"), email.ErrInvalidVerifyCode)

	// 5 failed attempts hit ErrVerifyCodeMaxAttempts
	require.NoError(t, cache.SetVerificationCode(ctx, key42, &email.VerificationCodeData{
		Code:      "999999",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(email.SubsitePayoutVerifyCodeTTL),
	}, email.SubsitePayoutVerifyCodeTTL))
	for i := 0; i < 4; i++ {
		require.ErrorIs(t, emailSvc.VerifySubsitePayoutCode(ctx, 42, "owner@example.com", "000000"), email.ErrInvalidVerifyCode)
	}
	require.ErrorIs(t, emailSvc.VerifySubsitePayoutCode(ctx, 42, "owner@example.com", "000000"), email.ErrVerifyCodeMaxAttempts)
	require.ErrorIs(t, emailSvc.VerifySubsitePayoutCode(ctx, 42, "owner@example.com", "999999"), email.ErrVerifyCodeMaxAttempts)
}

type subsiteWithdrawalTestTotpCache struct {
	TotpCache
	mu     sync.Mutex
	grants map[string]time.Time
}

func (c *subsiteWithdrawalTestTotpCache) grantKey(userID int64, sessionKey string, factor Factor) string {
	return sessionKey + ":" + string(factor) + ":" + hex.EncodeToString([]byte{byte(userID)})
}

func (c *subsiteWithdrawalTestTotpCache) SetStepUpGrant(_ context.Context, userID int64, sessionKey string, factor Factor, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grants == nil {
		c.grants = make(map[string]time.Time)
	}
	c.grants[c.grantKey(userID, sessionKey, factor)] = time.Now().Add(ttl)
	return nil
}

func (c *subsiteWithdrawalTestTotpCache) HasStepUpGrant(_ context.Context, userID int64, sessionKey string, factor Factor) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, ok := c.grants[c.grantKey(userID, sessionKey, factor)]
	return ok && time.Now().Before(exp), nil
}

func TestSubsiteConsole_PayoutVerificationGate_ValidationBeforeCodeConsumeAndAllMethods(t *testing.T) {
	ctx := context.Background()
	emailCache := newTestPayoutEmailCache()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySMTPHost:       "smtp.example.test",
		SettingKeyPasskeyEnabled: "true",
		SettingKeyTotpEnabled:    "true",
	}}
	cfg := &config.Config{
		WebAuthn: config.WebAuthnConfig{
			Enabled:   true,
			RPID:      "main.example.test",
			RPOrigins: []string{"https://main.example.test"},
		},
	}
	settingSvc := NewSettingService(settingRepo, cfg)
	emailSvc := NewEmailService(settingRepo, emailCache)

	_, totpSvc, totpUserRepo, _ := newCryptoSecurityTestServices(t, true)
	totpSvc.cache = &subsiteWithdrawalTestTotpCache{TotpCache: totpSvc.cache}
	totpSvc.settingService = settingSvc
	totpUserRepo.user.ID = 7
	totpUserRepo.user.Email = "owner@example.test"
	totpUserRepo.user.TotpEnabled = false // Start WITHOUT 2FA to prove email_code works without 2FA

	passkeyRepo := &factorPolicyPasskeyRepo{}
	totpSvc.SetPasskeyRepository(passkeyRepo)

	wRepo := &fakeSubsiteWithdrawalRepo{}
	subSvc := NewSubsiteService(wRepo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, totpUserRepo, nil, nil, nil, emailSvc, totpSvc, nil, nil, settingSvc)
	subsite := &Subsite{ID: 1, OwnerUserID: 7, Status: SubsiteStatusActive}

	// Seed single-use email verify code
	codeKey := email.SubsitePayoutVerifyCodeCacheKey(7, "owner@example.test")
	require.NoError(t, emailCache.SetVerificationCode(ctx, codeKey, &email.VerificationCodeData{
		Code:      "246810",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}, 10*time.Minute))

	// 1. Invalid USDT address MUST fail BEFORE burning the single-use email verify code!
	badNet := "trc20"
	badAddr := "not-a-tron-addr"
	_, err := consoleSvc.UpdateOwnerPayoutAccount(ctx, subsite, "sess-1", SubsitePayoutAccountUpdateInput{
		USDTNetwork:  &badNet,
		USDTAddress:  &badAddr,
		VerifyMethod: SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:   "246810",
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsiteUSDTAddressInvalid)

	// 2. Invalid QR SVG MUST fail BEFORE burning the single-use email verify code!
	_, err = consoleSvc.UploadOwnerPayoutAlipayQR(ctx, subsite, "sess-1", SubsitePayoutAlipayQRUploadInput{
		ImageData:    []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		VerifyMethod: SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:   "246810",
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsiteAlipayQRUnsupported)

	// 3. Now submit valid EVM USDT address with the EXACT SAME code — proves code was NOT burned!
	evmNet := "erc20"
	evmLower := "0xdac17f958d2ee523a2206206994597c13d831ec7"
	label := "<b>Main USDT</b>"
	view, err := consoleSvc.UpdateOwnerPayoutAccount(ctx, subsite, "sess-1", SubsitePayoutAccountUpdateInput{
		USDTNetwork:  &evmNet,
		USDTAddress:  &evmLower,
		USDTLabel:    &label,
		VerifyMethod: SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:   "246810",
	}, "main.example.test", "https://main.example.test")
	require.NoError(t, err)
	require.True(t, view.USDTConfigured)
	require.NotEmpty(t, view.USDTVersion)
	require.Equal(t, "erc20", view.USDTNetwork)
	require.Equal(t, "0xdAC17F958D2ee523a2206206994597C13D831ec7", view.USDTAddress)
	require.Equal(t, "Main USDT", view.USDTLabel)
	require.Equal(t, SubsitePayoutVerifyMethodEmailCode, view.LastVerifiedMethod)
	require.True(t, view.Verification.EmailAvailable)
	require.Equal(t, "o***@example.test", view.Verification.OwnerEmailMasked)

	// 4. Missing/unknown verify_method -> 400 PAYOUT_VERIFICATION_REQUIRED
	newName := "Alice"
	_, err = consoleSvc.UpdateOwnerPayoutAccount(ctx, subsite, "sess-1", SubsitePayoutAccountUpdateInput{
		AlipayAccountName: &newName,
		VerifyMethod:      "",
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsitePayoutVerificationRequired)

	// 5. TOTP rejected when disabled, accepted when enabled with fresh 6-digit code
	_, err = consoleSvc.UpdateOwnerPayoutAccount(ctx, subsite, "sess-1", SubsitePayoutAccountUpdateInput{
		AlipayAccountName: &newName,
		VerifyMethod:      SubsitePayoutVerifyMethodTOTP,
		VerifyCode:        cryptoSecurityTestCode(t, cryptoSecurityTestSecret),
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsitePayoutTOTPNotEnabled)

	totpUserRepo.user.TotpEnabled = true
	// Once TOTP is enrolled, email verification MUST be blocked (CWE-287).
	require.NoError(t, emailCache.SetVerificationCode(ctx, codeKey, &email.VerificationCodeData{
		Code:      "998877",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}, 10*time.Minute))
	_, err = consoleSvc.SendOwnerPayoutVerifyCode(ctx, subsite, "zh")
	require.ErrorIs(t, err, ErrSubsitePayoutEmailForbiddenWith2FA)
	_, err = consoleSvc.UpdateOwnerPayoutAccount(ctx, subsite, "sess-1", SubsitePayoutAccountUpdateInput{
		AlipayAccountName: &newName,
		VerifyMethod:      SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:        "998877",
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsitePayoutEmailForbiddenWith2FA)

	view, err = consoleSvc.UploadOwnerPayoutAlipayQR(ctx, subsite, "sess-1", SubsitePayoutAlipayQRUploadInput{
		ImageData:         makeTestPNG(t, 10, 10),
		AlipayAccountName: &newName,
		VerifyMethod:      SubsitePayoutVerifyMethodTOTP,
		VerifyCode:        cryptoSecurityTestCode(t, cryptoSecurityTestSecret),
	}, "main.example.test", "https://main.example.test")
	require.NoError(t, err)
	require.True(t, view.AlipayConfigured)
	require.NotEmpty(t, view.AlipayVersion)
	require.Equal(t, "Alice", view.AlipayAccountName)
	require.Equal(t, SubsitePayoutVerifyMethodTOTP, view.LastVerifiedMethod)
	require.False(t, view.Verification.EmailAvailable)

	// 6. Passkey-only owner also cannot downgrade to email_code
	totpUserRepo.user.TotpEnabled = false
	passkeyRepo.records = []PasskeyCredentialRecord{{ID: 1, UserID: 7, Name: "YubiKey"}}
	_, err = consoleSvc.UpdateOwnerPayoutAccount(ctx, subsite, "sess-pk", SubsitePayoutAccountUpdateInput{
		ClearAlipayQR: true,
		VerifyMethod:  SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:    "998877",
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsitePayoutEmailForbiddenWith2FA)
	_, err = consoleSvc.UpdateOwnerPayoutAccount(ctx, subsite, "sess-pk", SubsitePayoutAccountUpdateInput{
		ClearAlipayQR: true,
		VerifyMethod:  SubsitePayoutVerifyMethodPasskey,
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsitePayoutPasskeyNotVerified)

	_, err = totpSvc.GrantStepUpForFactor(ctx, 7, "sess-pk", FactorPasskey)
	require.NoError(t, err)
	view, err = consoleSvc.UpdateOwnerPayoutAccount(ctx, subsite, "sess-pk", SubsitePayoutAccountUpdateInput{
		ClearAlipayQR: true,
		VerifyMethod:  SubsitePayoutVerifyMethodPasskey,
	}, "main.example.test", "https://main.example.test")
	require.NoError(t, err)
	require.False(t, view.AlipayConfigured)
	require.Equal(t, SubsitePayoutVerifyMethodPasskey, view.LastVerifiedMethod)
	require.True(t, view.Verification.PasskeyEnabled)
	require.False(t, view.Verification.EmailAvailable)

	// 7. Audit scrubbing MUST strip verify_code, email_code, and admin_note
	scrubbed := sanitizeSubsiteAuditDetail(map[string]any{
		"verify_code": "123456",
		"email_code":  "654321",
		"admin_note":  "internal finance memo",
		"method":      "email_code",
	})
	require.NotContains(t, scrubbed, "verify_code")
	require.NotContains(t, scrubbed, "email_code")
	require.NotContains(t, scrubbed, "admin_note")
	require.Equal(t, "email_code", scrubbed["method"])
}

func TestSubsiteConsole_MinWithdrawalAmountConfigAndThresholdEnforcement(t *testing.T) {
	ctx := context.Background()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	wRepo := &fakeSubsiteWithdrawalRepo{}
	subSvc := NewSubsiteService(wRepo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)

	// Default is 10.0
	minAmt, err := subSvc.ResolveMinWithdrawalAmountStrict(ctx)
	require.NoError(t, err)
	require.InDelta(t, 10.0, minAmt, 1e-9)

	// Invalid range or sub-cent precision rejected (<1, >100000, >2 decimals, NaN, Inf)
	for _, bad := range []float64{0, 0.99, -5, 10.005, 100000.01, math.NaN(), math.Inf(1)} {
		v := bad
		_, err := subSvc.UpdateAdminSubsiteConfig(ctx, nil, SubsiteSelfApplyConfigUpdate{MinWithdrawalAmount: &v})
		require.Error(t, err)
	}

	// Update to 50.0
	fifty := 50.0
	resCfg, err := subSvc.UpdateAdminSubsiteConfig(ctx, nil, SubsiteSelfApplyConfigUpdate{MinWithdrawalAmount: &fifty})
	require.NoError(t, err)
	require.InDelta(t, 50.0, resCfg.SelfApplyConfig.MinWithdrawalAmount, 1e-9)

	// Fractional withdrawal amounts (cents, sub-cents, <1) are strictly rejected with integer-only error
	subsite := &Subsite{ID: 1, OwnerUserID: 7, Status: SubsiteStatusActive}
	for _, frac := range []float64{50.004, 50.5, 49.99, 10.01, 0.5} {
		_, err = consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
			Amount:       frac,
			PayoutMethod: SubsitePayoutMethodUSDT,
		})
		require.ErrorIs(t, err, ErrSubsiteWithdrawalAmountPrecision)
		require.Contains(t, err.Error(), "withdrawal amount must be a whole integer")
	}

	// Non-positive or non-finite amounts rejected as invalid
	for _, bad := range []float64{0, -10, math.NaN(), math.Inf(1)} {
		_, err = consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
			Amount:       bad,
			PayoutMethod: SubsitePayoutMethodUSDT,
		})
		require.ErrorIs(t, err, ErrSubsiteWithdrawalAmountInvalid)
	}

	// Unkeyed integer withdrawal below 50 rejected early
	_, err = consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:       49,
		PayoutMethod: SubsitePayoutMethodUSDT,
	})
	require.ErrorIs(t, err, ErrSubsiteWithdrawalAmountTooLow)

	// Approve with markPaid=true rejected (must approve/lock first before manual payout)
	_, err = consoleSvc.AdminApproveSubsiteWithdrawal(ctx, 1, 99, true, "tx-1", "")
	require.ErrorIs(t, err, ErrSubsiteWithdrawalApproveFirstRequired)

	// Withdrawal >= 50 accepted
	created, err := consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:         50.0,
		PayoutMethod:   SubsitePayoutMethodUSDT,
		OwnerNote:      "monthly settlement",
		IdempotencyKey: "idem-001",
	})
	require.NoError(t, err)
	require.NotNil(t, created.Withdrawal)
	require.NotNil(t, wRepo.lastCreateInput)
	require.True(t, wRepo.lastCreateInput.Amount.Equal(decimal.NewFromInt(50)))
	require.True(t, wRepo.lastCreateInput.MinAmount.Equal(decimal.NewFromInt(50)))

	// Fractional min_withdrawal_amount (e.g. 12.5) remains configurable for backward compatibility
	// and enforces effective integer minimum ceil(12.5) = 13.
	twelveHalf := 12.5
	_, err = subSvc.UpdateAdminSubsiteConfig(ctx, nil, SubsiteSelfApplyConfigUpdate{MinWithdrawalAmount: &twelveHalf})
	require.NoError(t, err)
	_, err = consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:       12,
		PayoutMethod: SubsitePayoutMethodUSDT,
	})
	require.ErrorIs(t, err, ErrSubsiteWithdrawalAmountTooLow)
	created13, err := consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:       13,
		PayoutMethod: SubsitePayoutMethodUSDT,
	})
	require.NoError(t, err)
	require.NotNil(t, created13.Withdrawal)
	require.True(t, wRepo.lastCreateInput.Amount.Equal(decimal.NewFromInt(13)))
	require.True(t, wRepo.lastCreateInput.MinAmount.Equal(decimal.NewFromInt(13)))

	// Keyed idempotency replay of a pre-release 2-decimal withdrawal (19.21) succeeds,
	// whereas a keyed miss (new 2-decimal submission) or 3-decimal request is rejected.
	wRepo.idempotencyRows = map[string]SubsiteWithdrawalRequest{
		"idem-legacy-decimal": {
			ID:           505,
			RequestNo:    "SW-LEGACY-505",
			SubsiteID:    subsite.ID,
			OwnerUserID:  subsite.OwnerUserID,
			Amount:       19.21,
			PayoutMethod: SubsitePayoutMethodUSDT,
			Status:       SubsiteWithdrawalStatusPending,
		},
	}
	replayedLegacy, err := consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:         19.21,
		PayoutMethod:   SubsitePayoutMethodUSDT,
		IdempotencyKey: "idem-legacy-decimal",
	})
	require.NoError(t, err)
	require.True(t, replayedLegacy.IdempotentReplay)
	require.Equal(t, int64(505), replayedLegacy.Withdrawal.ID)
	require.InDelta(t, 19.21, replayedLegacy.Withdrawal.Amount, 1e-9)

	_, err = consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:         19.21,
		PayoutMethod:   SubsitePayoutMethodUSDT,
		IdempotencyKey: "idem-new-decimal-miss",
	})
	require.ErrorIs(t, err, ErrSubsiteWithdrawalAmountPrecision)

	_, err = consoleSvc.CreateOwnerWithdrawal(ctx, subsite, CreateSubsiteWithdrawalInput{
		Amount:         19.215,
		PayoutMethod:   SubsitePayoutMethodUSDT,
		IdempotencyKey: "idem-legacy-decimal",
	})
	require.ErrorIs(t, err, ErrSubsiteWithdrawalAmountPrecision)
}

func TestSubsiteConsole_UploadAlipayQR_VerificationGateRunsBeforeFullImageDecode(t *testing.T) {
	ctx := context.Background()
	emailCache := newTestPayoutEmailCache()
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{
		SettingKeySMTPHost: "smtp.example.test",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	emailSvc := NewEmailService(settingRepo, emailCache)

	_, totpSvc, totpUserRepo, _ := newCryptoSecurityTestServices(t, true)
	totpSvc.cache = &subsiteWithdrawalTestTotpCache{TotpCache: totpSvc.cache}
	totpSvc.settingService = settingSvc
	totpUserRepo.user.ID = 7
	totpUserRepo.user.Email = "owner@example.test"
	totpUserRepo.user.TotpEnabled = false
	totpSvc.SetPasskeyRepository(&factorPolicyPasskeyRepo{})

	wRepo := &fakeSubsiteWithdrawalRepo{}
	subSvc := NewSubsiteService(wRepo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, totpUserRepo, nil, nil, nil, emailSvc, totpSvc, nil, nil, settingSvc)

	activeSubsite := &Subsite{ID: 1, OwnerUserID: 7, Status: SubsiteStatusActive}
	suspendedSubsite := &Subsite{ID: 1, OwnerUserID: 7, Status: SubsiteStatusSuspended}

	// Build a truncated PNG whose IHDR header passes image.DecodeConfig,
	// so image.Decode would return ErrSubsiteAlipayQRInvalid if reached prematurely.
	fullPNG := makeTestPNG(t, 16, 16)
	truncatedPNG := fullPNG[:len(fullPNG)/2]
	_, headerErr := validateSubsiteAlipayQRConfig(truncatedPNG)
	require.NoError(t, headerErr, "test fixture must pass DecodeConfig")
	_, fullDecodeErr := ValidateSubsiteAlipayQRImage(truncatedPNG)
	require.ErrorIs(t, fullDecodeErr, ErrSubsiteAlipayQRInvalid, "test fixture must fail full image.Decode")

	// 1. Non-active subsite fails before any image inspection.
	_, err := consoleSvc.UploadOwnerPayoutAlipayQR(ctx, suspendedSubsite, "sess-1", SubsitePayoutAlipayQRUploadInput{
		ImageData:    truncatedPNG,
		VerifyMethod: SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:   "123456",
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsiteInactive)

	// 2. Missing verify_method fails before any image inspection.
	_, err = consoleSvc.UploadOwnerPayoutAlipayQR(ctx, activeSubsite, "sess-1", SubsitePayoutAlipayQRUploadInput{
		ImageData: []byte("<svg></svg>"),
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsitePayoutVerificationRequired)

	// 3. Seed single-use email verify code; 16-bit PNG rejected at DecodeConfig BEFORE burning code.
	codeKey := email.SubsitePayoutVerifyCodeCacheKey(7, "owner@example.test")
	require.NoError(t, emailCache.SetVerificationCode(ctx, codeKey, &email.VerificationCodeData{
		Code:      "334455",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}, 10*time.Minute))
	var png16Buf bytes.Buffer
	require.NoError(t, png.Encode(&png16Buf, image.NewNRGBA64(image.Rect(0, 0, 8, 8))))
	_, err = consoleSvc.UploadOwnerPayoutAlipayQR(ctx, activeSubsite, "sess-1", SubsitePayoutAlipayQRUploadInput{
		ImageData:    png16Buf.Bytes(),
		VerifyMethod: SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:   "334455",
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, ErrSubsiteAlipayQRInvalid)

	// 4. Wrong verify_code with truncated PNG MUST fail with ErrInvalidVerifyCode (NOT ErrSubsiteAlipayQRInvalid),
	// proving full image.Decode never runs before the verification gate passes.
	_, err = consoleSvc.UploadOwnerPayoutAlipayQR(ctx, activeSubsite, "sess-1", SubsitePayoutAlipayQRUploadInput{
		ImageData:    truncatedPNG,
		VerifyMethod: SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:   "000000",
	}, "main.example.test", "https://main.example.test")
	require.ErrorIs(t, err, email.ErrInvalidVerifyCode)

	// 5. Valid code still works (was not burned by step 3's 16-bit rejection).
	view, err := consoleSvc.UploadOwnerPayoutAlipayQR(ctx, activeSubsite, "sess-1", SubsitePayoutAlipayQRUploadInput{
		ImageData:    fullPNG,
		VerifyMethod: SubsitePayoutVerifyMethodEmailCode,
		VerifyCode:   "334455",
	}, "main.example.test", "https://main.example.test")
	require.NoError(t, err)
	require.True(t, view.AlipayConfigured)
}
