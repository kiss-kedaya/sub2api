// Package forwarder implements the CREATE2 minimal-proxy deposit forwarder
// protocol matching contracts/evm-forwarder/src/KedayaDepositHub.sol.
//
// It provides deterministic deposit address prediction, strict ABI encoding/
// decoding, fail-closed on-chain hub verification, receipt log auditing, and
// an isolated gas-only OperatorSigner that operates independently of the
// Shamir vault.
package forwarder

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	// AddressKindHDEOA marks legacy BIP-44 HD EOA pool entries.
	AddressKindHDEOA = "hd_eoa"
	// AddressKindCreate2Forwarder marks deterministic CREATE2 forwarder pool entries.
	AddressKindCreate2Forwarder = "create2_forwarder"

	// SaltDomainPrefix is the exact domain separator hashed before uint64 big-endian index:
	// salt = keccak256("kedaya:deposit:v1:" || uint64_be(index)).
	SaltDomainPrefix = "kedaya:deposit:v1:"

	// MaxBatchSize caps batch sweep calldata sizes to prevent accidental gas-limit overflows.
	MaxBatchSize = 256
)

// Exact 4-byte function selectors matching KedayaDepositHub.sol.
var (
	// Allowlisted operator sweep selectors (ONLY these 4 may ever be signed by OperatorSigner).
	SelectorSweepERC20       = [4]byte{0xc1, 0x7b, 0xe7, 0x53} // sweepERC20(bytes32,address)
	SelectorSweepERC20Batch  = [4]byte{0xf3, 0x92, 0x47, 0x8b} // sweepERC20Batch(bytes32[],address[])
	SelectorSweepNative      = [4]byte{0xd7, 0x7b, 0x26, 0x58} // sweepNative(bytes32)
	SelectorSweepNativeBatch = [4]byte{0xde, 0xea, 0xa1, 0x52} // sweepNativeBatch(bytes32[])

	// Read-only view selectors for on-chain hub verification and inspection.
	SelectorTreasury              = [4]byte{0x61, 0xd0, 0x27, 0xb3} // treasury()
	SelectorTreasuryConst         = [4]byte{0x2d, 0x2c, 0x55, 0x65} // TREASURY()
	SelectorFactory               = [4]byte{0xc4, 0x5a, 0x01, 0x55} // factory()
	SelectorPaused                = [4]byte{0x5c, 0x97, 0x5a, 0xbb} // paused()
	SelectorIsOperator            = [4]byte{0x6d, 0x70, 0xf7, 0xae} // isOperator(address)
	SelectorInitCodeHash          = [4]byte{0xdb, 0x4c, 0x54, 0x5e} // initCodeHash()
	SelectorPredictDepositAddress = [4]byte{0xea, 0x87, 0xfb, 0x47} // predictDepositAddress(bytes32)
	SelectorIsTokenAllowed        = [4]byte{0xf9, 0xea, 0xee, 0x0d} // isTokenAllowed(address)
	SelectorEnforceTokenAllowlist = [4]byte{0xb6, 0xab, 0x6a, 0xa8} // enforceTokenAllowlist()
	SelectorComputeSalt           = [4]byte{0x2c, 0xfa, 0xf7, 0x1d} // computeSalt(uint64)

	// Optional v2 UUPS + Timelock view selectors (KedayaDepositHubV2.sol).
	SelectorHubVersion                 = [4]byte{0x22, 0xbc, 0x60, 0x87} // hubVersion()
	SelectorImplementation             = [4]byte{0x5c, 0x60, 0xda, 0x1b} // implementation()
	SelectorGovernanceDelay            = [4]byte{0xbb, 0xa3, 0x29, 0x39} // governanceDelay()
	SelectorPendingTreasury            = [4]byte{0x2e, 0xd6, 0xb7, 0x5d} // pendingTreasury()
	SelectorTreasuryEffectiveAt        = [4]byte{0x4a, 0x1f, 0xbd, 0x12} // treasuryEffectiveAt()
	SelectorPendingImplementation      = [4]byte{0x39, 0x6f, 0x7b, 0x23} // pendingImplementation()
	SelectorUpgradeEffectiveAt         = [4]byte{0xfd, 0x47, 0x28, 0xaf} // upgradeEffectiveAt()
	SelectorGovernanceDelayPending     = [4]byte{0x3a, 0x1c, 0xd8, 0x5d} // governanceDelayPending()
	SelectorPendingGovernanceDelay     = [4]byte{0x37, 0x1f, 0x4f, 0xb6} // pendingGovernanceDelay()
	SelectorGovernanceDelayEffectiveAt = [4]byte{0xd8, 0x03, 0x29, 0xb2} // governanceDelayEffectiveAt()
	SelectorPendingOwner               = [4]byte{0xe3, 0x0c, 0x39, 0x78} // pendingOwner()
	SelectorOwnershipEffectiveAt       = [4]byte{0x41, 0xcd, 0x87, 0xcf} // ownershipEffectiveAt()
)

// Exact event Topic0 hashes matching KedayaDepositHub.sol and ERC-20 standard.
var (
	// Transfer(address indexed from, address indexed to, uint256 value)
	TopicERC20Transfer = common.HexToHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")
	// DepositSweptERC20(bytes32 indexed salt, address indexed depositAddress, address indexed token, address treasury, uint256 amount)
	TopicDepositSweptERC20 = common.HexToHash("0xc90f329ab6fdf8d6ab927a85dd491fd874517042738ffb7aacd6dd4bb1b6aa4d")
	// DepositSweptNative(bytes32 indexed salt, address indexed depositAddress, address indexed treasury, uint256 amount)
	TopicDepositSweptNative = common.HexToHash("0x35ba31ebe4cb23feddfa05be1bbcb4348241be996b2d42b03aa500f321d3e533")
	// BatchSweepFailed(bytes32 indexed salt, address indexed token, bytes reason)
	TopicBatchSweepFailed = common.HexToHash("0x177d903da8a3798f89a12eb5a1f000494cbf781d91f3b3ef6f35c9b07e43c086")
	// Rescued(bytes32 indexed salt, address indexed from, address indexed token, address treasury, uint256 amount)
	TopicRescued = common.HexToHash("0x4ec41d63efe3a59848bc3edfca3d5614c3189ef0e471a0a565fbeaee873e3919")
)

var (
	ErrInvalidCalldata  = errors.New("forwarder: invalid ABI calldata")
	ErrInvalidABIReturn = errors.New("forwarder: invalid ABI return data")
	ErrZeroAddress      = errors.New("forwarder: zero address not allowed")
)

// SaltFromIndex computes keccak256("kedaya:deposit:v1:" || uint64_big_endian(index)),
// matching KedayaDepositHub.computeSalt(uint64) byte-for-byte.
func SaltFromIndex(index uint64) common.Hash {
	var preimage [len(SaltDomainPrefix) + 8]byte
	copy(preimage[:len(SaltDomainPrefix)], SaltDomainPrefix)
	binary.BigEndian.PutUint64(preimage[len(SaltDomainPrefix):], index)
	return crypto.Keccak256Hash(preimage[:])
}

// PredictDepositAddress computes the deterministic CREATE2 child address for
// (hub, salt, initCodeHash) using EIP-1014 (0xff || hub || salt || initCodeHash).
func PredictDepositAddress(hub common.Address, salt common.Hash, initCodeHash common.Hash) common.Address {
	return crypto.CreateAddress2(hub, salt, initCodeHash.Bytes())
}

// IsAllowlistedSweepSelector reports whether sel is one of the 4 operator sweep selectors.
func IsAllowlistedSweepSelector(sel [4]byte) bool {
	switch sel {
	case SelectorSweepERC20, SelectorSweepERC20Batch, SelectorSweepNative, SelectorSweepNativeBatch:
		return true
	default:
		return false
	}
}

func encodeAddressWord(addr common.Address) [32]byte {
	var word [32]byte
	copy(word[12:], addr.Bytes())
	return word
}

func encodeUint64Word(v uint64) [32]byte {
	var word [32]byte
	binary.BigEndian.PutUint64(word[24:], v)
	return word
}

// EncodeSweepERC20 encodes sweepERC20(bytes32 salt, address token).
func EncodeSweepERC20(salt common.Hash, token common.Address) ([]byte, error) {
	if token == (common.Address{}) {
		return nil, ErrZeroAddress
	}
	out := make([]byte, 4+64)
	copy(out[:4], SelectorSweepERC20[:])
	copy(out[4:36], salt.Bytes())
	addrWord := encodeAddressWord(token)
	copy(out[36:68], addrWord[:])
	return out, nil
}

// EncodeSweepERC20Batch encodes sweepERC20Batch(bytes32[] salts, address[] tokens).
func EncodeSweepERC20Batch(salts []common.Hash, tokens []common.Address) ([]byte, error) {
	n := len(salts)
	if n == 0 || n != len(tokens) || n > MaxBatchSize {
		return nil, fmt.Errorf("%w: invalid batch length (%d salts, %d tokens)", ErrInvalidCalldata, n, len(tokens))
	}
	for _, tok := range tokens {
		if tok == (common.Address{}) {
			return nil, ErrZeroAddress
		}
	}
	// Layout: 4-byte selector + 2 head offset words + (1+n) words for salts + (1+n) words for tokens.
	totalWords := 2 + (1 + n) + (1 + n)
	out := make([]byte, 4+totalWords*32)
	copy(out[:4], SelectorSweepERC20Batch[:])

	saltsOffset := uint64(64)
	tokensOffset := uint64(64 + (1+n)*32)

	w0 := encodeUint64Word(saltsOffset)
	w1 := encodeUint64Word(tokensOffset)
	copy(out[4:36], w0[:])
	copy(out[36:68], w1[:])

	pos := 4 + 64
	lenWord := encodeUint64Word(uint64(n))
	copy(out[pos:pos+32], lenWord[:])
	pos += 32
	for _, s := range salts {
		copy(out[pos:pos+32], s.Bytes())
		pos += 32
	}

	copy(out[pos:pos+32], lenWord[:])
	pos += 32
	for _, tok := range tokens {
		aw := encodeAddressWord(tok)
		copy(out[pos:pos+32], aw[:])
		pos += 32
	}
	return out, nil
}

// EncodeSweepNative encodes sweepNative(bytes32 salt).
func EncodeSweepNative(salt common.Hash) []byte {
	out := make([]byte, 4+32)
	copy(out[:4], SelectorSweepNative[:])
	copy(out[4:36], salt.Bytes())
	return out
}

// EncodeSweepNativeBatch encodes sweepNativeBatch(bytes32[] salts).
func EncodeSweepNativeBatch(salts []common.Hash) ([]byte, error) {
	n := len(salts)
	if n == 0 || n > MaxBatchSize {
		return nil, fmt.Errorf("%w: invalid native batch length %d", ErrInvalidCalldata, n)
	}
	// Layout: 4-byte selector + 1 head offset word + (1+n) words for salts.
	totalWords := 1 + (1 + n)
	out := make([]byte, 4+totalWords*32)
	copy(out[:4], SelectorSweepNativeBatch[:])

	w0 := encodeUint64Word(32)
	copy(out[4:36], w0[:])

	pos := 4 + 32
	lenWord := encodeUint64Word(uint64(n))
	copy(out[pos:pos+32], lenWord[:])
	pos += 32
	for _, s := range salts {
		copy(out[pos:pos+32], s.Bytes())
		pos += 32
	}
	return out, nil
}

// View call encoders.
func EncodeTreasuryCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorTreasury[:])
	return out
}

func EncodeFactoryCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorFactory[:])
	return out
}

func EncodePausedCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorPaused[:])
	return out
}

func EncodeIsOperatorCall(operator common.Address) []byte {
	out := make([]byte, 4+32)
	copy(out[:4], SelectorIsOperator[:])
	aw := encodeAddressWord(operator)
	copy(out[4:36], aw[:])
	return out
}

func EncodeInitCodeHashCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorInitCodeHash[:])
	return out
}

func EncodePredictDepositAddressCall(salt common.Hash) []byte {
	out := make([]byte, 4+32)
	copy(out[:4], SelectorPredictDepositAddress[:])
	copy(out[4:36], salt.Bytes())
	return out
}

func EncodeIsTokenAllowedCall(token common.Address) []byte {
	out := make([]byte, 4+32)
	copy(out[:4], SelectorIsTokenAllowed[:])
	aw := encodeAddressWord(token)
	copy(out[4:36], aw[:])
	return out
}

func EncodeEnforceTokenAllowlistCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorEnforceTokenAllowlist[:])
	return out
}

func EncodeComputeSaltCall(index uint64) []byte {
	out := make([]byte, 4+32)
	copy(out[:4], SelectorComputeSalt[:])
	iw := encodeUint64Word(index)
	copy(out[4:36], iw[:])
	return out
}

// v2 UUPS + Timelock view call encoders.

func EncodeHubVersionCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorHubVersion[:])
	return out
}

func EncodeImplementationCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorImplementation[:])
	return out
}

func EncodeGovernanceDelayCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorGovernanceDelay[:])
	return out
}

func EncodePendingTreasuryCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorPendingTreasury[:])
	return out
}

func EncodeTreasuryEffectiveAtCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorTreasuryEffectiveAt[:])
	return out
}

func EncodePendingImplementationCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorPendingImplementation[:])
	return out
}

func EncodeUpgradeEffectiveAtCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorUpgradeEffectiveAt[:])
	return out
}

func EncodeGovernanceDelayPendingCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorGovernanceDelayPending[:])
	return out
}

func EncodePendingGovernanceDelayCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorPendingGovernanceDelay[:])
	return out
}

func EncodeGovernanceDelayEffectiveAtCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorGovernanceDelayEffectiveAt[:])
	return out
}

func EncodePendingOwnerCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorPendingOwner[:])
	return out
}

func EncodeOwnershipEffectiveAtCall() []byte {
	out := make([]byte, 4)
	copy(out, SelectorOwnershipEffectiveAt[:])
	return out
}

// Strict ABI decoders (reject non-canonical padding or trailing bytes).

func DecodeAddress(raw []byte) (common.Address, error) {
	if len(raw) != 32 {
		return common.Address{}, fmt.Errorf("%w: address expects 32 bytes, got %d", ErrInvalidABIReturn, len(raw))
	}
	for i := 0; i < 12; i++ {
		if raw[i] != 0 {
			return common.Address{}, fmt.Errorf("%w: non-zero address padding", ErrInvalidABIReturn)
		}
	}
	return common.BytesToAddress(raw[12:32]), nil
}

func DecodeBool(raw []byte) (bool, error) {
	if len(raw) != 32 {
		return false, fmt.Errorf("%w: bool expects 32 bytes, got %d", ErrInvalidABIReturn, len(raw))
	}
	for i := 0; i < 31; i++ {
		if raw[i] != 0 {
			return false, fmt.Errorf("%w: non-zero bool padding", ErrInvalidABIReturn)
		}
	}
	switch raw[31] {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, fmt.Errorf("%w: non-boolean value %d", ErrInvalidABIReturn, raw[31])
	}
}

func DecodeBytes32(raw []byte) (common.Hash, error) {
	if len(raw) != 32 {
		return common.Hash{}, fmt.Errorf("%w: bytes32 expects 32 bytes, got %d", ErrInvalidABIReturn, len(raw))
	}
	return common.BytesToHash(raw), nil
}

func DecodeUint256(raw []byte) (*big.Int, error) {
	if len(raw) != 32 {
		return nil, fmt.Errorf("%w: uint256 expects 32 bytes, got %d", ErrInvalidABIReturn, len(raw))
	}
	return new(big.Int).SetBytes(raw), nil
}

// DecodeUint64 decodes a canonical ABI-encoded uint64 word (24 zero bytes + big-endian uint64).
func DecodeUint64(raw []byte) (uint64, error) {
	return decodeUint64Word(raw)
}

func decodeUint64Word(word []byte) (uint64, error) {
	if len(word) != 32 {
		return 0, fmt.Errorf("%w: word length %d", ErrInvalidABIReturn, len(word))
	}
	for i := 0; i < 24; i++ {
		if word[i] != 0 {
			return 0, fmt.Errorf("%w: uint64 overflow", ErrInvalidABIReturn)
		}
	}
	return binary.BigEndian.Uint64(word[24:32]), nil
}

// DecodeUint256Slice decodes a Solidity `returns (uint256[])` ABI return payload.
func DecodeUint256Slice(raw []byte) ([]*big.Int, error) {
	if len(raw) < 64 || len(raw)%32 != 0 {
		return nil, fmt.Errorf("%w: uint256[] length %d", ErrInvalidABIReturn, len(raw))
	}
	offset, err := decodeUint64Word(raw[:32])
	if err != nil || offset != 32 {
		return nil, fmt.Errorf("%w: invalid uint256[] offset", ErrInvalidABIReturn)
	}
	count, err := decodeUint64Word(raw[32:64])
	if err != nil || count > MaxBatchSize {
		return nil, fmt.Errorf("%w: invalid uint256[] count", ErrInvalidABIReturn)
	}
	expectedLen := 64 + int(count)*32
	if len(raw) != expectedLen {
		return nil, fmt.Errorf("%w: uint256[] trailing or truncated bytes", ErrInvalidABIReturn)
	}
	out := make([]*big.Int, int(count))
	for i := 0; i < int(count); i++ {
		start := 64 + i*32
		out[i] = new(big.Int).SetBytes(raw[start : start+32])
	}
	return out, nil
}

// Calldata decoders used for round-trip verification and pre-sign validation.

func DecodeSweepERC20Calldata(data []byte) (common.Hash, common.Address, error) {
	if len(data) != 4+64 || !bytes.Equal(data[:4], SelectorSweepERC20[:]) {
		return common.Hash{}, common.Address{}, ErrInvalidCalldata
	}
	salt := common.BytesToHash(data[4:36])
	token, err := DecodeAddress(data[36:68])
	if err != nil || token == (common.Address{}) {
		return common.Hash{}, common.Address{}, ErrInvalidCalldata
	}
	return salt, token, nil
}

func DecodeSweepNativeCalldata(data []byte) (common.Hash, error) {
	if len(data) != 4+32 || !bytes.Equal(data[:4], SelectorSweepNative[:]) {
		return common.Hash{}, ErrInvalidCalldata
	}
	return common.BytesToHash(data[4:36]), nil
}

func DecodeSweepERC20BatchCalldata(data []byte) ([]common.Hash, []common.Address, error) {
	if len(data) < 4+128 || (len(data)-4)%32 != 0 || !bytes.Equal(data[:4], SelectorSweepERC20Batch[:]) {
		return nil, nil, ErrInvalidCalldata
	}
	args := data[4:]
	saltsOff, err := decodeUint64Word(args[0:32])
	if err != nil || saltsOff != 64 {
		return nil, nil, ErrInvalidCalldata
	}
	tokensOff, err := decodeUint64Word(args[32:64])
	if err != nil {
		return nil, nil, ErrInvalidCalldata
	}
	count, err := decodeUint64Word(args[64:96])
	if err != nil || count == 0 || count > MaxBatchSize {
		return nil, nil, ErrInvalidCalldata
	}
	expectedTokensOff := 64 + (1+count)*32
	if tokensOff != expectedTokensOff {
		return nil, nil, ErrInvalidCalldata
	}
	expectedArgsLen := int(expectedTokensOff + (1+count)*32)
	if len(args) != expectedArgsLen {
		return nil, nil, ErrInvalidCalldata
	}
	tokensCount, err := decodeUint64Word(args[tokensOff : tokensOff+32])
	if err != nil || tokensCount != count {
		return nil, nil, ErrInvalidCalldata
	}
	salts := make([]common.Hash, int(count))
	tokens := make([]common.Address, int(count))
	for i := 0; i < int(count); i++ {
		sStart := 96 + i*32
		salts[i] = common.BytesToHash(args[sStart : sStart+32])

		tStart := int(tokensOff) + 32 + i*32
		tok, decErr := DecodeAddress(args[tStart : tStart+32])
		if decErr != nil || tok == (common.Address{}) {
			return nil, nil, ErrInvalidCalldata
		}
		tokens[i] = tok
	}
	return salts, tokens, nil
}

func DecodeSweepNativeBatchCalldata(data []byte) ([]common.Hash, error) {
	if len(data) < 4+64 || (len(data)-4)%32 != 0 || !bytes.Equal(data[:4], SelectorSweepNativeBatch[:]) {
		return nil, ErrInvalidCalldata
	}
	args := data[4:]
	off, err := decodeUint64Word(args[0:32])
	if err != nil || off != 32 {
		return nil, ErrInvalidCalldata
	}
	count, err := decodeUint64Word(args[32:64])
	if err != nil || count == 0 || count > MaxBatchSize {
		return nil, ErrInvalidCalldata
	}
	if len(args) != int(64+count*32) {
		return nil, ErrInvalidCalldata
	}
	salts := make([]common.Hash, int(count))
	for i := 0; i < int(count); i++ {
		start := 64 + i*32
		salts[i] = common.BytesToHash(args[start : start+32])
	}
	return salts, nil
}

// ValidateSweepCalldata enforces that data begins with one of the 4 allowlisted
// sweep selectors and strictly matches its canonical ABI structure.
func ValidateSweepCalldata(data []byte) ([4]byte, error) {
	var sel [4]byte
	if len(data) < 4 {
		return sel, ErrInvalidCalldata
	}
	copy(sel[:], data[:4])
	switch sel {
	case SelectorSweepERC20:
		if _, _, err := DecodeSweepERC20Calldata(data); err != nil {
			return sel, err
		}
		return sel, nil
	case SelectorSweepERC20Batch:
		if _, _, err := DecodeSweepERC20BatchCalldata(data); err != nil {
			return sel, err
		}
		return sel, nil
	case SelectorSweepNative:
		if _, err := DecodeSweepNativeCalldata(data); err != nil {
			return sel, err
		}
		return sel, nil
	case SelectorSweepNativeBatch:
		if _, err := DecodeSweepNativeBatchCalldata(data); err != nil {
			return sel, err
		}
		return sel, nil
	default:
		return sel, ErrSelectorNotAllowed
	}
}

// ReceiptLog mirrors an Ethereum JSON-RPC transaction receipt log entry.
type ReceiptLog struct {
	Address string   `json:"address"`
	Topics  []string `json:"topics"`
	Data    string   `json:"data"`
	Removed bool     `json:"removed"`
}

func decodeHexBytes(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "0x") && !strings.HasPrefix(trimmed, "0X") {
		return nil, ErrInvalidABIReturn
	}
	body := trimmed[2:]
	if len(body)%2 != 0 {
		return nil, ErrInvalidABIReturn
	}
	return hex.DecodeString(body)
}

func topicMatchesHash(topic string, want common.Hash) bool {
	raw, err := decodeHexBytes(topic)
	if err != nil || len(raw) != 32 {
		return false
	}
	return common.BytesToHash(raw) == want
}

func topicMatchesAddress(topic string, want common.Address) bool {
	raw, err := decodeHexBytes(topic)
	if err != nil || len(raw) != 32 {
		return false
	}
	addr, err := DecodeAddress(raw)
	return err == nil && addr == want
}

// VerifyERC20SweepLogs checks that receipt logs contain a non-removed ERC-20
// Transfer(child -> treasury, amount) emitted by token with amount > 0 and
// amount >= minAmount. Returns the verified transferred amount and true on match.
func VerifyERC20SweepLogs(logs []ReceiptLog, token, child, treasury common.Address, minAmount *big.Int) (*big.Int, bool) {
	if token == (common.Address{}) || child == (common.Address{}) || treasury == (common.Address{}) {
		return nil, false
	}
	if minAmount == nil || minAmount.Sign() <= 0 {
		return nil, false
	}
	for _, entry := range logs {
		if entry.Removed || len(entry.Topics) != 3 {
			continue
		}
		if !common.IsHexAddress(entry.Address) || common.HexToAddress(entry.Address) != token {
			continue
		}
		if !topicMatchesHash(entry.Topics[0], TopicERC20Transfer) ||
			!topicMatchesAddress(entry.Topics[1], child) ||
			!topicMatchesAddress(entry.Topics[2], treasury) {
			continue
		}
		rawData, err := decodeHexBytes(entry.Data)
		if err != nil {
			continue
		}
		amount, err := DecodeUint256(rawData)
		if err != nil || amount.Sign() <= 0 || amount.Cmp(minAmount) < 0 {
			continue
		}
		return amount, true
	}
	return nil, false
}

// VerifyNativeSweepLogs checks that receipt logs contain a non-removed
// DepositSweptNative(salt, child, treasury, amount) emitted by hub with
// amount > 0 and amount >= minAmount.
func VerifyNativeSweepLogs(logs []ReceiptLog, hub, child, treasury common.Address, expectedSalt common.Hash, minAmount *big.Int) (*big.Int, bool) {
	if hub == (common.Address{}) || child == (common.Address{}) || treasury == (common.Address{}) {
		return nil, false
	}
	if minAmount == nil || minAmount.Sign() <= 0 {
		return nil, false
	}
	for _, entry := range logs {
		if entry.Removed || len(entry.Topics) != 4 {
			continue
		}
		if !common.IsHexAddress(entry.Address) || common.HexToAddress(entry.Address) != hub {
			continue
		}
		if !topicMatchesHash(entry.Topics[0], TopicDepositSweptNative) ||
			!topicMatchesHash(entry.Topics[1], expectedSalt) ||
			!topicMatchesAddress(entry.Topics[2], child) ||
			!topicMatchesAddress(entry.Topics[3], treasury) {
			continue
		}
		rawData, err := decodeHexBytes(entry.Data)
		if err != nil {
			continue
		}
		amount, err := DecodeUint256(rawData)
		if err != nil || amount.Sign() <= 0 || amount.Cmp(minAmount) < 0 {
			continue
		}
		return amount, true
	}
	return nil, false
}

// VerifyERC20HubEventLogs checks that receipt logs contain a non-removed
// DepositSweptERC20(salt, child, token, treasury, amount) emitted by hub.
func VerifyERC20HubEventLogs(logs []ReceiptLog, hub, token, child, treasury common.Address, expectedSalt common.Hash, minAmount *big.Int) (*big.Int, bool) {
	if hub == (common.Address{}) || token == (common.Address{}) || child == (common.Address{}) || treasury == (common.Address{}) {
		return nil, false
	}
	if minAmount == nil || minAmount.Sign() <= 0 {
		return nil, false
	}
	for _, entry := range logs {
		if entry.Removed || len(entry.Topics) != 4 {
			continue
		}
		if !common.IsHexAddress(entry.Address) || common.HexToAddress(entry.Address) != hub {
			continue
		}
		if !topicMatchesHash(entry.Topics[0], TopicDepositSweptERC20) ||
			!topicMatchesHash(entry.Topics[1], expectedSalt) ||
			!topicMatchesAddress(entry.Topics[2], child) ||
			!topicMatchesAddress(entry.Topics[3], token) {
			continue
		}
		rawData, err := decodeHexBytes(entry.Data)
		if err != nil || len(rawData) != 64 {
			continue
		}
		evTreasury, err := DecodeAddress(rawData[:32])
		if err != nil || evTreasury != treasury {
			continue
		}
		amount, err := DecodeUint256(rawData[32:64])
		if err != nil || amount.Sign() <= 0 || amount.Cmp(minAmount) < 0 {
			continue
		}
		return amount, true
	}
	return nil, false
}
