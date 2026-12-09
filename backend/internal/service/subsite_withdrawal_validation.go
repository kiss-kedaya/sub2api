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
	"math/big"
	"strings"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/textsanitize"
	"github.com/ethereum/go-ethereum/common"
	_ "golang.org/x/image/webp"
)

const (
	SubsiteAlipayQRMaxBytes     = 2 << 20 // 2 MiB
	SubsiteAlipayQRMaxDimension = 2048
	SubsiteAlipayQRMaxPixels    = 4_000_000

	SubsitePayoutLabelMaxRunes          = 80
	SubsiteAlipayAccountNameMaxRunes    = 80
	SubsiteWithdrawalNoteMaxRunes       = 500
	SubsiteWithdrawalReferenceMaxRunes  = 200
	SubsiteWithdrawalRejectMaxRunes     = 500
	SubsiteWithdrawalIdempotencyMaxChar = 128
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

// SubsiteValidatedAlipayQR holds a validated, fully-decoded Alipay QR image payload.
type SubsiteValidatedAlipayQR struct {
	Data      []byte
	MIME      string
	SHA256    string
	SizeBytes int
	Width     int
	Height    int
}

// NormalizeSubsitePayoutMethod validates and normalizes a payout method ("usdt" or "alipay").
func NormalizeSubsitePayoutMethod(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SubsitePayoutMethodUSDT:
		return SubsitePayoutMethodUSDT, nil
	case SubsitePayoutMethodAlipay:
		return SubsitePayoutMethodAlipay, nil
	default:
		return "", ErrSubsitePayoutMethodInvalid
	}
}

// NormalizeSubsiteUSDTNetwork validates and normalizes a supported USDT network.
func NormalizeSubsiteUSDTNetwork(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SubsiteUSDTNetworkTRC20:
		return SubsiteUSDTNetworkTRC20, nil
	case SubsiteUSDTNetworkERC20:
		return SubsiteUSDTNetworkERC20, nil
	case SubsiteUSDTNetworkBEP20:
		return SubsiteUSDTNetworkBEP20, nil
	case SubsiteUSDTNetworkPolygon:
		return SubsiteUSDTNetworkPolygon, nil
	case SubsiteUSDTNetworkSolana:
		return SubsiteUSDTNetworkSolana, nil
	default:
		return "", ErrSubsiteUSDTNetworkInvalid
	}
}

// ValidateAndNormalizeSubsiteUSDTAddress validates a USDT wallet address for the given network
// and returns its canonical representation (EIP-55 checksummed for EVM chains).
func ValidateAndNormalizeSubsiteUSDTAddress(network, address string) (string, error) {
	normNet, err := NormalizeSubsiteUSDTNetwork(network)
	if err != nil {
		return "", err
	}
	addr := strings.TrimSpace(address)
	if addr == "" || !utf8.ValidString(addr) || containsDisallowedControlChars(addr, false) {
		return "", ErrSubsiteUSDTAddressInvalid
	}

	switch normNet {
	case SubsiteUSDTNetworkTRC20:
		if len(addr) != 34 || addr[0] != 'T' {
			return "", ErrSubsiteUSDTAddressInvalid
		}
		decoded, ok := decodeBase58(addr)
		if !ok || len(decoded) != 25 || decoded[0] != 0x41 {
			return "", ErrSubsiteUSDTAddressInvalid
		}
		h1 := sha256.Sum256(decoded[:21])
		h2 := sha256.Sum256(h1[:])
		if !bytes.Equal(decoded[21:25], h2[:4]) {
			return "", ErrSubsiteUSDTAddressInvalid
		}
		return addr, nil

	case SubsiteUSDTNetworkERC20, SubsiteUSDTNetworkBEP20, SubsiteUSDTNetworkPolygon:
		if len(addr) != 42 || !strings.HasPrefix(addr, "0x") {
			return "", ErrSubsiteUSDTAddressInvalid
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
				return "", ErrSubsiteUSDTAddressInvalid
			}
		}
		if allZero {
			return "", ErrSubsiteUSDTAddressInvalid
		}
		canonical := common.HexToAddress(addr).Hex()
		if hasLower && hasUpper && canonical != addr {
			return "", ErrSubsiteUSDTAddressInvalid
		}
		return canonical, nil

	case SubsiteUSDTNetworkSolana:
		if len(addr) < 32 || len(addr) > 44 {
			return "", ErrSubsiteUSDTAddressInvalid
		}
		decoded, ok := decodeBase58(addr)
		if !ok || len(decoded) != 32 || isAllZeroBytes(decoded) {
			return "", ErrSubsiteUSDTAddressInvalid
		}
		return addr, nil

	default:
		return "", ErrSubsiteUSDTNetworkInvalid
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

// IsAllowedSubsiteAlipayQRMIME reports whether mime is one of the allowed raster image MIME types.
func IsAllowedSubsiteAlipayQRMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

// SubsiteAlipayQRExtForMIME returns the safe filename extension for an allowed QR MIME type.
func SubsiteAlipayQRExtForMIME(mime string) string {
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

type subsiteAlipayQRConfig struct {
	format string
	mime   string
	width  int
	height int
}

func isDisallowedSubsiteAlipayQRColorModel(model color.Model) bool {
	switch model {
	case color.NRGBA64Model, color.RGBA64Model, color.Gray16Model:
		return true
	default:
		return false
	}
}

// validateSubsiteAlipayQRConfig inspects only the image header (via image.DecodeConfig)
// to enforce byte size, format, dimension, pixel count, and 8-bit color-depth caps
// without allocating a full decoded pixel buffer.
func validateSubsiteAlipayQRConfig(raw []byte) (*subsiteAlipayQRConfig, error) {
	if len(raw) == 0 {
		return nil, ErrSubsiteAlipayQRInvalid
	}
	if len(raw) > SubsiteAlipayQRMaxBytes {
		return nil, ErrSubsiteAlipayQRTooLarge
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrSubsiteAlipayQRUnsupported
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
		return nil, ErrSubsiteAlipayQRUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > SubsiteAlipayQRMaxDimension || cfg.Height > SubsiteAlipayQRMaxDimension ||
		int64(cfg.Width)*int64(cfg.Height) > SubsiteAlipayQRMaxPixels {
		return nil, ErrSubsiteAlipayQRInvalid
	}
	if isDisallowedSubsiteAlipayQRColorModel(cfg.ColorModel) {
		return nil, ErrSubsiteAlipayQRInvalid
	}
	return &subsiteAlipayQRConfig{
		format: format,
		mime:   mime,
		width:  cfg.Width,
		height: cfg.Height,
	}, nil
}

// decodeValidatedSubsiteAlipayQR runs full raster decoding after header guards and
// verification gates have succeeded, rejecting truncated images and header-only polyglots.
func decodeValidatedSubsiteAlipayQR(raw []byte, header *subsiteAlipayQRConfig) (*SubsiteValidatedAlipayQR, error) {
	if header == nil {
		var err error
		header, err = validateSubsiteAlipayQRConfig(raw)
		if err != nil {
			return nil, err
		}
	}
	img, decodedFormat, err := image.Decode(bytes.NewReader(raw))
	if err != nil || img == nil || decodedFormat != header.format || img.Bounds().Empty() {
		return nil, ErrSubsiteAlipayQRInvalid
	}

	sum := sha256.Sum256(raw)
	copied := make([]byte, len(raw))
	copy(copied, raw)
	return &SubsiteValidatedAlipayQR{
		Data:      copied,
		MIME:      header.mime,
		SHA256:    hex.EncodeToString(sum[:]),
		SizeBytes: len(copied),
		Width:     header.width,
		Height:    header.height,
	}, nil
}

// ValidateSubsiteAlipayQRImage enforces size, pixel/dimension/bit-depth bounds, and full raster image
// decoding (PNG/JPEG/WebP/GIF only; strictly rejects SVG, HTML, 16-bit depth, polyglots, and truncated payloads).
func ValidateSubsiteAlipayQRImage(raw []byte) (*SubsiteValidatedAlipayQR, error) {
	header, err := validateSubsiteAlipayQRConfig(raw)
	if err != nil {
		return nil, err
	}
	return decodeValidatedSubsiteAlipayQR(raw, header)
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

// SanitizeSubsiteWithdrawalText validates UTF-8, rejects NUL/control characters,
// strips HTML/dangerous schemes via textsanitize.PlainText, and enforces maxRunes.
func SanitizeSubsiteWithdrawalText(raw, fieldName string, maxRunes int, allowMultiline bool) (string, error) {
	if !utf8.ValidString(raw) || containsDisallowedControlChars(raw, allowMultiline) {
		return "", infraerrors.BadRequest("INVALID_REQUEST", fmt.Sprintf("%s contains invalid or control characters", fieldName))
	}
	cleaned := strings.TrimSpace(textsanitize.PlainText(raw))
	if maxRunes > 0 && utf8.RuneCountInString(cleaned) > maxRunes {
		return "", infraerrors.BadRequest("INVALID_REQUEST", fmt.Sprintf("%s must be %d characters or fewer", fieldName, maxRunes))
	}
	return cleaned, nil
}

// ValidateSubsiteWithdrawalIdempotencyKey validates an optional idempotency key
// strictly without rewriting it (preventing HTML entity decoding collisions or
// silent emptying into unkeyed submissions). Allowed characters: [A-Za-z0-9._:-].
func ValidateSubsiteWithdrawalIdempotencyKey(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrSubsiteWithdrawalIdempotencyInvalid
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > SubsiteWithdrawalIdempotencyMaxChar {
		return "", ErrSubsiteWithdrawalIdempotencyInvalid
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' && c != '.' && c != ':' {
			return "", ErrSubsiteWithdrawalIdempotencyInvalid
		}
	}
	return trimmed, nil
}

// ComputeSubsitePayoutVersion computes a deterministic short SHA-256 fingerprint
// for the active payout destination fields of a given payout method so withdrawal
// submission can bind atomically to the exact destination reviewed by the owner.
func ComputeSubsitePayoutVersion(method, usdtNet, usdtAddr, usdtLabel, alipayName, alipaySHA string) string {
	switch method {
	case SubsitePayoutMethodUSDT:
		net := strings.TrimSpace(usdtNet)
		addr := strings.TrimSpace(usdtAddr)
		if net == "" || addr == "" {
			return ""
		}
		sum := sha256.Sum256([]byte("usdt\x00" + net + "\x00" + addr + "\x00" + strings.TrimSpace(usdtLabel)))
		return hex.EncodeToString(sum[:8])
	case SubsitePayoutMethodAlipay:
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
