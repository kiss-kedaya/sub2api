package forwarder

import (
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// EnvOperatorKey is the process environment variable holding the hex-encoded
// 32-byte secp256k1 private key of the gas-only forwarder operator EOA.
// It is completely independent of the Shamir vault and never stored in settings JSON.
const EnvOperatorKey = "CRYPTO_FORWARDER_OPERATOR_KEY"

const (
	minHubCallGasLimit = 21_000
	maxHubCallGasLimit = 5_000_000
)

var (
	ErrOperatorKeyInvalid   = errors.New("forwarder: operator private key is malformed")
	ErrSignerClosed         = errors.New("forwarder: operator signer is not initialized or closed")
	ErrUnsupportedChainID   = errors.New("forwarder: unsupported EVM chain id")
	ErrHubNotAllowed        = errors.New("forwarder: target address is not an allowlisted hub for this chain")
	ErrNonZeroValue         = errors.New("forwarder: operator hub calls must carry zero native value")
	ErrSelectorNotAllowed   = errors.New("forwarder: function selector is not in operator sweep allowlist")
	ErrInvalidGasParameters = errors.New("forwarder: invalid gas limit or fee cap")
)

// SupportedChainID reports whether chainID is one of the 7 supported EVM chains.
func SupportedChainID(chainID int64) bool {
	switch chainID {
	case 1, 56, 137, 9745, 42161, 8453, 196:
		return true
	default:
		return false
	}
}

// HubCallRequest describes a single EIP-1559 hub sweep call to be signed by OperatorSigner.
type HubCallRequest struct {
	ChainID   int64
	To        common.Address
	Value     *big.Int // MUST be nil or 0
	Data      []byte   // MUST start with one of the 4 allowlisted sweep selectors and be valid ABI
	Nonce     uint64
	GasLimit  uint64
	GasTipCap *big.Int
	GasFeeCap *big.Int
}

// OperatorSigner holds an in-memory gas-only ECDSA private key for calling
// allowlisted sweep methods on configured/verified KedayaDepositHub contracts.
// It has zero dependency on Shamir Share B / vault unlock state and never
// logs, formats, or serializes key material.
type OperatorSigner struct {
	mu          sync.RWMutex
	key         *ecdsa.PrivateKey
	address     common.Address
	allowedHubs map[int64][]common.Address
}

// NewOperatorSignerFromEnv loads CRYPTO_FORWARDER_OPERATOR_KEY if set.
// Returns (nil, nil) when the environment variable is unset or whitespace-only.
func NewOperatorSignerFromEnv(allowedHubs map[int64][]common.Address) (*OperatorSigner, error) {
	raw := strings.TrimSpace(os.Getenv(EnvOperatorKey))
	if raw == "" {
		return nil, nil
	}
	return NewOperatorSignerFromHex(raw, allowedHubs)
}

// NewOperatorSignerFromHex constructs an OperatorSigner from a 32-byte hex
// private key (optional 0x prefix). Never echoes input material in errors.
func NewOperatorSignerFromHex(hexKey string, allowedHubs map[int64][]common.Address) (*OperatorSigner, error) {
	trimmed := strings.TrimSpace(hexKey)
	trimmed = strings.TrimPrefix(trimmed, "0x")
	trimmed = strings.TrimPrefix(trimmed, "0X")
	if len(trimmed) != 64 {
		return nil, ErrOperatorKeyInvalid
	}
	rawBytes, err := hex.DecodeString(trimmed)
	if err != nil || len(rawBytes) != 32 {
		clear(rawBytes)
		return nil, ErrOperatorKeyInvalid
	}
	defer clear(rawBytes)

	key, err := crypto.ToECDSA(rawBytes)
	if err != nil {
		return nil, ErrOperatorKeyInvalid
	}
	addr := crypto.PubkeyToAddress(key.PublicKey)
	if addr == (common.Address{}) {
		clearECDSAPrivateKey(key)
		return nil, ErrOperatorKeyInvalid
	}
	s := &OperatorSigner{
		key:         key,
		address:     addr,
		allowedHubs: sanitizeAllowedHubs(allowedHubs),
	}
	return s, nil
}

func sanitizeAllowedHubs(src map[int64][]common.Address) map[int64][]common.Address {
	out := make(map[int64][]common.Address, len(src))
	for chainID, hubs := range src {
		if !SupportedChainID(chainID) || len(hubs) == 0 {
			continue
		}
		seen := make(map[common.Address]struct{}, len(hubs))
		clean := make([]common.Address, 0, len(hubs))
		for _, hub := range hubs {
			if hub == (common.Address{}) {
				continue
			}
			if _, dup := seen[hub]; dup {
				continue
			}
			seen[hub] = struct{}{}
			clean = append(clean, hub)
		}
		if len(clean) > 0 {
			out[chainID] = clean
		}
	}
	return out
}

// Address returns the operator's public EVM address (never key material).
func (s *OperatorSigner) Address() common.Address {
	if s == nil {
		return common.Address{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.address
}

// AllowedHub returns the primary (first) configured allowlisted hub for chainID, if any.
func (s *OperatorSigner) AllowedHub(chainID int64) (common.Address, bool) {
	if s == nil {
		return common.Address{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	hubs := s.allowedHubs[chainID]
	if len(hubs) == 0 || hubs[0] == (common.Address{}) {
		return common.Address{}, false
	}
	return hubs[0], true
}

// AllowedHubs returns a copy of all allowlisted hubs (active + retired) for chainID.
func (s *OperatorSigner) AllowedHubs(chainID int64) []common.Address {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	hubs := s.allowedHubs[chainID]
	if len(hubs) == 0 {
		return nil
	}
	out := make([]common.Address, len(hubs))
	copy(out, hubs)
	return out
}

// IsHubAllowed reports whether hub is in the allowlist for chainID.
func (s *OperatorSigner) IsHubAllowed(chainID int64, hub common.Address) bool {
	if s == nil || hub == (common.Address{}) {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, allowed := range s.allowedHubs[chainID] {
		if allowed == hub {
			return true
		}
	}
	return false
}

// SetAllowedHubs atomically replaces the chainID -> hubs allowlist (active + retired).
func (s *OperatorSigner) SetAllowedHubs(allowedHubs map[int64][]common.Address) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allowedHubs = sanitizeAllowedHubs(allowedHubs)
}

// Close scrubs key material from memory and disables future signing.
func (s *OperatorSigner) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != nil {
		clearECDSAPrivateKey(s.key)
		s.key = nil
	}
}

// String implements fmt.Stringer without ever exposing private key material.
func (s *OperatorSigner) String() string {
	if s == nil {
		return "OperatorSigner{<nil>}"
	}
	return fmt.Sprintf("OperatorSigner{address=%s}", s.Address().Hex())
}

// GoString implements fmt.GoStringer without ever exposing private key material.
func (s *OperatorSigner) GoString() string {
	return s.String()
}

// MarshalJSON exposes only the public address, never the private key.
func (s *OperatorSigner) MarshalJSON() ([]byte, error) {
	if s == nil {
		return []byte("null"), nil
	}
	return json.Marshal(struct {
		Address string `json:"address"`
	}{Address: s.Address().Hex()})
}

// SignHubCall signs an EIP-1559 transaction strictly guarded by:
//  1. Supported EVM chainID.
//  2. Non-zero target address matching the chain's allowlisted Hub.
//  3. Native value == 0.
//  4. 4-byte selector strictly in {sweepERC20, sweepERC20Batch, sweepNative, sweepNativeBatch}
//     AND valid canonical ABI calldata payload.
//  5. Bounded gas limit and valid fee caps.
func (s *OperatorSigner) SignHubCall(req HubCallRequest) (string, common.Hash, error) {
	if s == nil {
		return "", common.Hash{}, ErrSignerClosed
	}
	if !SupportedChainID(req.ChainID) {
		return "", common.Hash{}, ErrUnsupportedChainID
	}
	if req.Value != nil && req.Value.Sign() != 0 {
		return "", common.Hash{}, ErrNonZeroValue
	}
	if _, err := ValidateSweepCalldata(req.Data); err != nil {
		return "", common.Hash{}, err
	}
	if req.GasLimit < minHubCallGasLimit || req.GasLimit > maxHubCallGasLimit {
		return "", common.Hash{}, ErrInvalidGasParameters
	}
	if req.GasTipCap == nil || req.GasTipCap.Sign() <= 0 || req.GasTipCap.BitLen() > 256 ||
		req.GasFeeCap == nil || req.GasFeeCap.Cmp(req.GasTipCap) < 0 || req.GasFeeCap.BitLen() > 256 {
		return "", common.Hash{}, ErrInvalidGasParameters
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.key == nil {
		return "", common.Hash{}, ErrSignerClosed
	}
	hubAllowed := false
	if req.To != (common.Address{}) {
		for _, allowedHub := range s.allowedHubs[req.ChainID] {
			if allowedHub == req.To {
				hubAllowed = true
				break
			}
		}
	}
	if !hubAllowed {
		return "", common.Hash{}, ErrHubNotAllowed
	}

	to := req.To
	dataCopy := append([]byte(nil), req.Data...)
	chainID := big.NewInt(req.ChainID)
	tx := types.NewTx(&types.DynamicFeeTx{
		ChainID:   chainID,
		Nonce:     req.Nonce,
		GasTipCap: new(big.Int).Set(req.GasTipCap),
		GasFeeCap: new(big.Int).Set(req.GasFeeCap),
		Gas:       req.GasLimit,
		To:        &to,
		Value:     new(big.Int), // strictly 0
		Data:      dataCopy,
	})
	signer := types.LatestSignerForChainID(chainID)
	signed, err := types.SignTx(tx, signer, s.key)
	if err != nil {
		return "", common.Hash{}, errors.New("forwarder: transaction signing failed")
	}
	sender, err := types.Sender(signer, signed)
	if err != nil || sender != s.address {
		return "", common.Hash{}, errors.New("forwarder: signed sender verification failed")
	}
	encoded, err := signed.MarshalBinary()
	if err != nil {
		return "", common.Hash{}, errors.New("forwarder: transaction encoding failed")
	}
	return "0x" + hex.EncodeToString(encoded), signed.Hash(), nil
}

//nolint:staticcheck // D is accessed solely to zero discarded private scalar bytes on Close/error.
func clearECDSAPrivateKey(key *ecdsa.PrivateKey) {
	if key == nil || key.D == nil {
		return
	}
	words := key.D.Bits()
	for i := range words {
		words[i] = 0
	}
	key.D.SetInt64(0)
}
