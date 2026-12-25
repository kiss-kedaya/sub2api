package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/big"
	"strings"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/textsanitize"
	"github.com/ethereum/go-ethereum/common"
	"github.com/shopspring/decimal"
	_ "golang.org/x/image/webp"
)

const (
	PayoutAlipayQRMaxBytes     = 2 << 20 // 2 MiB
	PayoutAlipayQRMaxDimension = 4096
	PayoutAlipayQRMaxPixels    = 16_777_216

	PayoutLabelMaxRunes          = 80
	AlipayAccountNameMaxRunes    = 80
	WithdrawalNoteMaxRunes       = 500
	WithdrawalReferenceMaxRunes  = 200
	WithdrawalRejectMaxRunes     = 500
	WithdrawalIdempotencyMaxChar = 128

	PayoutMethodUSDT   = SubsitePayoutMethodUSDT
	PayoutMethodAlipay = SubsitePayoutMethodAlipay

	PayoutUSDTNetworkTRC20   = SubsiteUSDTNetworkTRC20
	PayoutUSDTNetworkERC20   = SubsiteUSDTNetworkERC20
	PayoutUSDTNetworkBEP20   = SubsiteUSDTNetworkBEP20
	PayoutUSDTNetworkPolygon = SubsiteUSDTNetworkPolygon
	PayoutUSDTNetworkSolana  = SubsiteUSDTNetworkSolana

	WithdrawalSourceSubsite   = SubsiteWithdrawalSourceSubsite
	WithdrawalSourceAffiliate = SubsiteWithdrawalSourceAffiliate

	WithdrawalStatusPending   = SubsiteWithdrawalStatusPending
	WithdrawalStatusApproved  = SubsiteWithdrawalStatusApproved
	WithdrawalStatusPaid      = SubsiteWithdrawalStatusPaid
	WithdrawalStatusRejected  = SubsiteWithdrawalStatusRejected
	WithdrawalStatusCancelled = SubsiteWithdrawalStatusCancelled

	PayoutVerifyMethodEmailCode = SubsitePayoutVerifyMethodEmailCode
	PayoutVerifyMethodTOTP      = SubsitePayoutVerifyMethodTOTP
	PayoutVerifyMethodPasskey   = SubsitePayoutVerifyMethodPasskey
)

// Neutral white-label payout & withdrawal errors (ZERO "SUBSITE_" prefix).
var (
	ErrPayoutVerificationRequired  = ErrSubsitePayoutVerificationRequired
	ErrPayoutEmailUnavailable      = ErrSubsitePayoutEmailUnavailable
	ErrPayoutEmailForbiddenWith2FA = ErrSubsitePayoutEmailForbiddenWith2FA
	ErrPayoutTOTPNotEnabled        = ErrSubsitePayoutTOTPNotEnabled
	ErrPayoutPasskeyNotVerified    = ErrSubsitePayoutPasskeyNotVerified
	ErrPayoutVerifyPurposeInvalid  = infraerrors.BadRequest("PAYOUT_VERIFY_PURPOSE_INVALID", "invalid payout verification purpose")

	ErrPayoutMethodInvalid       = infraerrors.BadRequest("PAYOUT_METHOD_INVALID", "invalid payout method")
	ErrPayoutMethodNotConfigured = infraerrors.BadRequest("PAYOUT_METHOD_NOT_CONFIGURED", "selected payout method is not configured")
	ErrPayoutAccountChanged      = infraerrors.Conflict("PAYOUT_ACCOUNT_CHANGED", "payout destination changed since preview; please reload and confirm again")
	ErrUSDTNetworkInvalid        = infraerrors.BadRequest("PAYOUT_USDT_NETWORK_INVALID", "invalid USDT network")
	ErrUSDTAddressInvalid        = infraerrors.BadRequest("PAYOUT_USDT_ADDRESS_INVALID", "invalid USDT wallet address")

	ErrAlipayQRTooLarge           = infraerrors.BadRequest("ALIPAY_QR_TOO_LARGE", "Alipay QR image must be 2MB or smaller")
	ErrAlipayQRDimensionsTooLarge = infraerrors.BadRequest("ALIPAY_QR_DIMENSIONS_TOO_LARGE", "Alipay QR image dimensions must be 4096x4096 or smaller")
	ErrAlipayQRUnsupported        = infraerrors.BadRequest("ALIPAY_QR_UNSUPPORTED", "only PNG, JPEG, WebP, or GIF images are supported")
	ErrAlipayQRInvalid            = infraerrors.BadRequest("ALIPAY_QR_INVALID", "invalid or corrupted Alipay QR image")
	ErrAlipayQRNotFound           = infraerrors.NotFound("ALIPAY_QR_NOT_FOUND", "Alipay QR image not found")

	ErrWithdrawalNotFound             = infraerrors.NotFound("WITHDRAWAL_NOT_FOUND", "withdrawal request not found")
	ErrWithdrawalStatusConflict       = infraerrors.Conflict("WITHDRAWAL_STATUS_CONFLICT", "withdrawal request cannot transition from its current status")
	ErrWithdrawalApproveFirstRequired = infraerrors.Conflict("WITHDRAWAL_APPROVE_FIRST", "withdrawal request must be approved and locked before marking as paid")
	ErrWithdrawalClaimedByOther       = infraerrors.Conflict("WITHDRAWAL_CLAIMED_BY_OTHER", "withdrawal request is claimed for payout by another administrator")
	ErrWithdrawalDebtExists           = infraerrors.BadRequest("WITHDRAWAL_DEBT_EXISTS", "cannot withdraw while account has outstanding debt")
	ErrWithdrawalApproveDebtExists    = infraerrors.Conflict("WITHDRAWAL_DEBT_EXISTS", "cannot approve withdrawal while account has outstanding debt")
	ErrWithdrawalAmountBelowMin       = infraerrors.BadRequest("WITHDRAWAL_AMOUNT_BELOW_MIN", "withdrawal amount is below minimum threshold")
	ErrWithdrawalAmountInvalid        = infraerrors.BadRequest("WITHDRAWAL_AMOUNT_INVALID", "invalid withdrawal amount")
	ErrWithdrawalAmountPrecision      = infraerrors.BadRequest("WITHDRAWAL_AMOUNT_PRECISION", "withdrawal amount must be a whole integer")
	ErrWithdrawalInsufficientBalance  = infraerrors.BadRequest("WITHDRAWAL_INSUFFICIENT_BALANCE", "insufficient available balance")
	ErrWithdrawalRejectReasonRequired = infraerrors.BadRequest("WITHDRAWAL_REJECT_REASON_REQUIRED", "reject reason is required")
	ErrWithdrawalIdempotencyInvalid   = infraerrors.BadRequest("WITHDRAWAL_IDEMPOTENCY_INVALID", "idempotency key contains unsupported characters or exceeds max length")
	ErrWithdrawalIdempotencyConflict  = infraerrors.Conflict("WITHDRAWAL_IDEMPOTENCY_CONFLICT", "idempotency key already used with different withdrawal parameters")
	ErrAffiliateWithdrawalDisabled    = infraerrors.Forbidden("AFFILIATE_WITHDRAWAL_DISABLED", "affiliate withdrawal is currently disabled")
)

var (
	base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	base58IndexMap = func() [256]int8 {
		var m [256]int8
		for i := range m {
			m[i] = -1
		}
		for i := 0; i < len(base58Alphabet); i++ {
			m[base58Alphabet[i]] = int8(i)
		}
		return m
	}()
	base58Radix = big.NewInt(58)
)

// ValidatedAlipayQR holds a validated, fully-decoded Alipay QR image payload.
type ValidatedAlipayQR struct {
	Data      []byte
	MIME      string
	SHA256    string
	SizeBytes int
	Width     int
	Height    int
}

// NormalizePayoutMethod validates and normalizes a payout method ("usdt" or "alipay").
func NormalizePayoutMethod(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PayoutMethodUSDT:
		return PayoutMethodUSDT, nil
	case PayoutMethodAlipay:
		return PayoutMethodAlipay, nil
	default:
		return "", ErrPayoutMethodInvalid
	}
}

// NormalizeUSDTNetwork validates and normalizes a supported USDT network.
func NormalizeUSDTNetwork(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PayoutUSDTNetworkTRC20:
		return PayoutUSDTNetworkTRC20, nil
	case PayoutUSDTNetworkERC20:
		return PayoutUSDTNetworkERC20, nil
	case PayoutUSDTNetworkBEP20:
		return PayoutUSDTNetworkBEP20, nil
	case PayoutUSDTNetworkPolygon:
		return PayoutUSDTNetworkPolygon, nil
	case PayoutUSDTNetworkSolana:
		return PayoutUSDTNetworkSolana, nil
	default:
		return "", ErrUSDTNetworkInvalid
	}
}

// ValidateAndNormalizeUSDTAddress validates a USDT wallet address for the given network
// and returns its canonical representation (EIP-55 checksummed for EVM chains).
func ValidateAndNormalizeUSDTAddress(network, address string) (string, error) {
	normNet, err := NormalizeUSDTNetwork(network)
	if err != nil {
		return "", err
	}
	addr := strings.TrimSpace(address)
	if addr == "" || !utf8.ValidString(addr) || containsDisallowedControlChars(addr, false) {
		return "", ErrUSDTAddressInvalid
	}

	switch normNet {
	case PayoutUSDTNetworkTRC20:
		if len(addr) != 34 || addr[0] != 'T' {
			return "", ErrUSDTAddressInvalid
		}
		decoded, ok := decodeBase58(addr)
		if !ok || len(decoded) != 25 || decoded[0] != 0x41 {
			return "", ErrUSDTAddressInvalid
		}
		h1 := sha256.Sum256(decoded[:21])
		h2 := sha256.Sum256(h1[:])
		if !bytes.Equal(decoded[21:25], h2[:4]) {
			return "", ErrUSDTAddressInvalid
		}
		return addr, nil

	case PayoutUSDTNetworkERC20, PayoutUSDTNetworkBEP20, PayoutUSDTNetworkPolygon:
		if len(addr) != 42 || !strings.HasPrefix(addr, "0x") {
			return "", ErrUSDTAddressInvalid
		}
		hexPart := addr[2:]
		hasLower := false
		hasUpper := false
		allZero := true
		for i := 0; i < len(hexPart); i++ {
			c := hexPart[i]
			switch {
			case c >= '0' && c <= '9':
				if c != '0' {
					allZero = false
				}
			case c >= 'a' && c <= 'f':
				hasLower = true
				allZero = false
			case c >= 'A' && c <= 'F':
				hasUpper = true
				allZero = false
			default:
				return "", ErrUSDTAddressInvalid
			}
		}
		if allZero {
			return "", ErrUSDTAddressInvalid
		}
		canonical := common.HexToAddress(addr).Hex()
		if hasLower && hasUpper && canonical != addr {
			return "", ErrUSDTAddressInvalid
		}
		return canonical, nil

	case PayoutUSDTNetworkSolana:
		if len(addr) < 32 || len(addr) > 44 {
			return "", ErrUSDTAddressInvalid
		}
		decoded, ok := decodeBase58(addr)
		if !ok || len(decoded) != 32 || isAllZeroBytes(decoded) {
			return "", ErrUSDTAddressInvalid
		}
		return addr, nil

	default:
		return "", ErrUSDTNetworkInvalid
	}
}

func decodeBase58(input string) ([]byte, bool) {
	if input == "" {
		return nil, false
	}
	leadingZeros := 0
	for leadingZeros < len(input) && input[leadingZeros] == '1' {
		leadingZeros++
	}
	num := new(big.Int)
	digit := new(big.Int)
	for i := 0; i < len(input); i++ {
		c := input[i]
		val := base58IndexMap[c]
		if val < 0 {
			return nil, false
		}
		num.Mul(num, base58Radix)
		digit.SetInt64(int64(val))
		num.Add(num, digit)
	}
	raw := num.Bytes()
	out := make([]byte, leadingZeros+len(raw))
	copy(out[leadingZeros:], raw)
	return out, true
}

func isAllZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// IsAllowedAlipayQRMIME reports whether mime is one of the allowed raster image MIME types.
func IsAllowedAlipayQRMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

// AlipayQRExtForMIME returns the safe filename extension for an allowed QR MIME type.
func AlipayQRExtForMIME(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	default:
		return "png"
	}
}

type alipayQRConfig struct {
	format string
	mime   string
	width  int
	height int
}

func isDisallowedAlipayQRColorModel(model color.Model) bool {
	switch model {
	case color.NRGBA64Model, color.RGBA64Model, color.Gray16Model:
		return true
	default:
		return false
	}
}

// validateAlipayQRConfig inspects only the image header (via image.DecodeConfig)
// to enforce byte size, format, dimension, pixel count, and 8-bit color-depth caps
// without allocating a full decoded pixel buffer.
func validateAlipayQRConfig(raw []byte) (*alipayQRConfig, error) {
	if len(raw) == 0 {
		return nil, ErrAlipayQRInvalid
	}
	if len(raw) > PayoutAlipayQRMaxBytes {
		return nil, ErrAlipayQRTooLarge
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrAlipayQRUnsupported
	}
	var mime string
	switch format {
	case "png":
		mime = "image/png"
	case "jpeg":
		mime = "image/jpeg"
	case "webp":
		mime = "image/webp"
	case "gif":
		mime = "image/gif"
	default:
		return nil, ErrAlipayQRUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrAlipayQRInvalid
	}
	if cfg.Width > PayoutAlipayQRMaxDimension || cfg.Height > PayoutAlipayQRMaxDimension ||
		int64(cfg.Width)*int64(cfg.Height) > PayoutAlipayQRMaxPixels {
		return nil, ErrAlipayQRDimensionsTooLarge
	}
	if isDisallowedAlipayQRColorModel(cfg.ColorModel) {
		return nil, ErrAlipayQRInvalid
	}
	return &alipayQRConfig{
		format: format,
		mime:   mime,
		width:  cfg.Width,
		height: cfg.Height,
	}, nil
}

// decodeValidatedAlipayQR runs full raster decoding after header guards and
// verification gates have succeeded, rejecting truncated images and header-only polyglots.
func decodeValidatedAlipayQR(raw []byte, header *alipayQRConfig) (*ValidatedAlipayQR, error) {
	if header == nil {
		var err error
		header, err = validateAlipayQRConfig(raw)
		if err != nil {
			return nil, err
		}
	}
	img, decodedFormat, err := image.Decode(bytes.NewReader(raw))
	if err != nil || img == nil || decodedFormat != header.format || img.Bounds().Empty() {
		return nil, ErrAlipayQRInvalid
	}

	sum := sha256.Sum256(raw)
	copied := make([]byte, len(raw))
	copy(copied, raw)
	return &ValidatedAlipayQR{
		Data:      copied,
		MIME:      header.mime,
		SHA256:    hex.EncodeToString(sum[:]),
		SizeBytes: len(copied),
		Width:     header.width,
		Height:    header.height,
	}, nil
}

// ValidateAlipayQRImage enforces size, pixel/dimension/bit-depth bounds, and full raster image
// decoding (PNG/JPEG/WebP/GIF only; strictly rejects SVG, HTML, 16-bit depth, polyglots, and truncated payloads).
func ValidateAlipayQRImage(raw []byte) (*ValidatedAlipayQR, error) {
	header, err := validateAlipayQRConfig(raw)
	if err != nil {
		return nil, err
	}
	return decodeValidatedAlipayQR(raw, header)
}

func containsDisallowedControlChars(raw string, allowMultiline bool) bool {
	for _, r := range raw {
		if r == 0 {
			return true
		}
		if allowMultiline && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

// SanitizePayoutText validates UTF-8, rejects NUL/control characters,
// strips HTML/dangerous schemes via textsanitize.PlainText, and enforces maxRunes.
func SanitizePayoutText(raw, fieldName string, maxRunes int, allowMultiline bool) (string, error) {
	if !utf8.ValidString(raw) || containsDisallowedControlChars(raw, allowMultiline) {
		return "", infraerrors.BadRequest("INVALID_REQUEST", fmt.Sprintf("%s contains invalid or control characters", fieldName))
	}
	cleaned := strings.TrimSpace(textsanitize.PlainText(raw))
	if maxRunes > 0 && utf8.RuneCountInString(cleaned) > maxRunes {
		return "", infraerrors.BadRequest("INVALID_REQUEST", fmt.Sprintf("%s must be %d characters or fewer", fieldName, maxRunes))
	}
	return cleaned, nil
}

// ValidateWithdrawalIdempotencyKey validates an optional idempotency key
// strictly without rewriting it (preventing HTML entity decoding collisions or
// silent emptying into unkeyed submissions). Allowed characters: [A-Za-z0-9._:-].
func ValidateWithdrawalIdempotencyKey(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrWithdrawalIdempotencyInvalid
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > WithdrawalIdempotencyMaxChar {
		return "", ErrWithdrawalIdempotencyInvalid
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' && c != '.' && c != ':' {
			return "", ErrWithdrawalIdempotencyInvalid
		}
	}
	return trimmed, nil
}

// ComputePayoutVersion computes a deterministic short SHA-256 fingerprint
// for the active payout destination fields of a given payout method so withdrawal
// submission can bind atomically to the exact destination reviewed by the user.
func ComputePayoutVersion(method, usdtNet, usdtAddr, usdtLabel, alipayName, alipaySHA string) string {
	switch method {
	case PayoutMethodUSDT:
		net := strings.TrimSpace(usdtNet)
		addr := strings.TrimSpace(usdtAddr)
		if net == "" || addr == "" {
			return ""
		}
		sum := sha256.Sum256([]byte("usdt\x00" + net + "\x00" + addr + "\x00" + strings.TrimSpace(usdtLabel)))
		return hex.EncodeToString(sum[:8])
	case PayoutMethodAlipay:
		sha := strings.TrimSpace(alipaySHA)
		if sha == "" {
			return ""
		}
		sum := sha256.Sum256([]byte("alipay\x00" + sha + "\x00" + strings.TrimSpace(alipayName)))
		return hex.EncodeToString(sum[:8])
	default:
		return ""
	}
}

// ValidateIntegerWithdrawalAmount validates that amount is a finite positive
// whole integer within [1, SubsiteMaxMonetaryAmount]. Fractional values are
// rejected with precisionErr; non-finite, non-positive, or out-of-range values
// are rejected with invalidErr.
func ValidateIntegerWithdrawalAmount(amount float64, invalidErr, precisionErr error) (decimal.Decimal, error) {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 || amount > SubsiteMaxMonetaryAmount {
		return decimal.Zero, invalidErr
	}
	raw := decimal.NewFromFloat(amount)
	if !raw.Equal(raw.Truncate(0)) {
		return decimal.Zero, precisionErr
	}
	amtDec := raw.Truncate(0)
	if !amtDec.IsPositive() {
		return decimal.Zero, invalidErr
	}
	return amtDec, nil
}

// ValidateLegacyCentWithdrawalAmount validates a positive 2-decimal withdrawal
// amount solely to allow keyed idempotency replays of pre-release decimal
// withdrawals without permitting brand-new fractional submissions.
func ValidateLegacyCentWithdrawalAmount(amount float64, invalidErr, precisionErr error) (decimal.Decimal, error) {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 || amount > SubsiteMaxMonetaryAmount {
		return decimal.Zero, invalidErr
	}
	raw := decimal.NewFromFloat(amount)
	if !raw.Equal(raw.Truncate(2)) {
		return decimal.Zero, precisionErr
	}
	amtDec := raw.Truncate(2)
	if !amtDec.IsPositive() {
		return decimal.Zero, invalidErr
	}
	return amtDec, nil
}

// EffectiveIntegerMinWithdrawalAmount returns the smallest whole integer that
// satisfies a configured (possibly fractional) minimum withdrawal threshold.
func EffectiveIntegerMinWithdrawalAmount(minAmount float64) decimal.Decimal {
	if math.IsNaN(minAmount) || math.IsInf(minAmount, 0) || minAmount <= 0 {
		return decimal.Zero
	}
	return decimal.NewFromFloat(minAmount).Truncate(2).Ceil()
}
