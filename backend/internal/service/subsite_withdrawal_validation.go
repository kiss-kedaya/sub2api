package service

import "errors"

// Backward-compatible aliases delegating 100% of logic to payout_validation.go
// so subsite callers and existing tests preserve legacy SUBSITE_* error codes
// with zero duplicated validation code.
const (
	SubsiteAlipayQRMaxBytes     = PayoutAlipayQRMaxBytes
	SubsiteAlipayQRMaxDimension = PayoutAlipayQRMaxDimension
	SubsiteAlipayQRMaxPixels    = PayoutAlipayQRMaxPixels

	SubsitePayoutLabelMaxRunes          = PayoutLabelMaxRunes
	SubsiteAlipayAccountNameMaxRunes    = AlipayAccountNameMaxRunes
	SubsiteWithdrawalNoteMaxRunes       = WithdrawalNoteMaxRunes
	SubsiteWithdrawalReferenceMaxRunes  = WithdrawalReferenceMaxRunes
	SubsiteWithdrawalRejectMaxRunes     = WithdrawalRejectMaxRunes
	SubsiteWithdrawalIdempotencyMaxChar = WithdrawalIdempotencyMaxChar
)

// SubsiteValidatedAlipayQR is a type alias for ValidatedAlipayQR.
type SubsiteValidatedAlipayQR = ValidatedAlipayQR

func mapPayoutValidationErrToSubsite(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrPayoutMethodInvalid):
		return ErrSubsitePayoutMethodInvalid
	case errors.Is(err, ErrUSDTNetworkInvalid):
		return ErrSubsiteUSDTNetworkInvalid
	case errors.Is(err, ErrUSDTAddressInvalid):
		return ErrSubsiteUSDTAddressInvalid
	case errors.Is(err, ErrAlipayQRTooLarge):
		return ErrSubsiteAlipayQRTooLarge
	case errors.Is(err, ErrAlipayQRDimensionsTooLarge):
		return ErrSubsiteAlipayQRDimensionsTooLarge
	case errors.Is(err, ErrAlipayQRUnsupported):
		return ErrSubsiteAlipayQRUnsupported
	case errors.Is(err, ErrAlipayQRInvalid):
		return ErrSubsiteAlipayQRInvalid
	case errors.Is(err, ErrWithdrawalIdempotencyInvalid):
		return ErrSubsiteWithdrawalIdempotencyInvalid
	default:
		return err
	}
}

// NormalizeSubsitePayoutMethod delegates to NormalizePayoutMethod.
func NormalizeSubsitePayoutMethod(raw string) (string, error) {
	v, err := NormalizePayoutMethod(raw)
	return v, mapPayoutValidationErrToSubsite(err)
}

// NormalizeSubsiteUSDTNetwork delegates to NormalizeUSDTNetwork.
func NormalizeSubsiteUSDTNetwork(raw string) (string, error) {
	v, err := NormalizeUSDTNetwork(raw)
	return v, mapPayoutValidationErrToSubsite(err)
}

// ValidateAndNormalizeSubsiteUSDTAddress delegates to ValidateAndNormalizeUSDTAddress.
func ValidateAndNormalizeSubsiteUSDTAddress(network, address string) (string, error) {
	v, err := ValidateAndNormalizeUSDTAddress(network, address)
	return v, mapPayoutValidationErrToSubsite(err)
}

// IsAllowedSubsiteAlipayQRMIME delegates to IsAllowedAlipayQRMIME.
func IsAllowedSubsiteAlipayQRMIME(mime string) bool {
	return IsAllowedAlipayQRMIME(mime)
}

// SubsiteAlipayQRExtForMIME delegates to AlipayQRExtForMIME.
func SubsiteAlipayQRExtForMIME(mime string) string {
	return AlipayQRExtForMIME(mime)
}

func validateSubsiteAlipayQRConfig(raw []byte) (*alipayQRConfig, error) {
	cfg, err := validateAlipayQRConfig(raw)
	return cfg, mapPayoutValidationErrToSubsite(err)
}

func decodeValidatedSubsiteAlipayQR(raw []byte, header *alipayQRConfig) (*SubsiteValidatedAlipayQR, error) {
	qr, err := decodeValidatedAlipayQR(raw, header)
	return qr, mapPayoutValidationErrToSubsite(err)
}

// ValidateSubsiteAlipayQRImage delegates to ValidateAlipayQRImage.
func ValidateSubsiteAlipayQRImage(raw []byte) (*SubsiteValidatedAlipayQR, error) {
	qr, err := ValidateAlipayQRImage(raw)
	return qr, mapPayoutValidationErrToSubsite(err)
}

// SanitizeSubsiteWithdrawalText delegates to SanitizePayoutText.
func SanitizeSubsiteWithdrawalText(raw, fieldName string, maxRunes int, allowMultiline bool) (string, error) {
	return SanitizePayoutText(raw, fieldName, maxRunes, allowMultiline)
}

// ValidateSubsiteWithdrawalIdempotencyKey delegates to ValidateWithdrawalIdempotencyKey.
func ValidateSubsiteWithdrawalIdempotencyKey(raw string) (string, error) {
	v, err := ValidateWithdrawalIdempotencyKey(raw)
	return v, mapPayoutValidationErrToSubsite(err)
}

// ComputeSubsitePayoutVersion delegates to ComputePayoutVersion.
func ComputeSubsitePayoutVersion(method, usdtNet, usdtAddr, usdtLabel, alipayName, alipaySHA string) string {
	return ComputePayoutVersion(method, usdtNet, usdtAddr, usdtLabel, alipayName, alipaySHA)
}
