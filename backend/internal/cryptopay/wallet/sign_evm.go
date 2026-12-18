package wallet

import (
	"context"
	"encoding/hex"
	"errors"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

var erc20TransferSelector = []byte{0xa9, 0x05, 0x9c, 0xbb}

// SignEVM signs an EIP-1559 transaction offline. Gas is always funded by hot
// index zero to a verified deposit child; a deposit child may send either an
// ERC-20 token or its own mainnet coin (ETH/BNB) to the configured
// destination, never to any other address. It never makes an RPC or HTTP
// request.
func (m *Manager) SignEVM(ctx context.Context, req EVMSignRequest) (string, error) {
	if err := mode.CheckWritable(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	const op = "sign_evm"
	deny := func(err error) (string, error) { return "", m.denied(ctx, op, err) }
	if err := ctx.Err(); err != nil {
		return deny(err)
	}
	if !m.enabled {
		return deny(ErrSigningDisabled)
	}
	amount, price, err := validateEVMRequest(req)
	if err != nil {
		return deny(err)
	}
	// Query the durable version on EVERY signature. An import in another
	// gateway instance invalidates the cached seed before any cached key is used.
	// Keep a shared row lock through signing and the durable audit, closing
	// the version-check/import race. No sweep advisory lock is taken here:
	// the caller may already own that lock on a separate reserved connection.
	storeTx, err := m.currentVaultTx(ctx)
	if err != nil {
		return deny(err)
	}
	defer func() { _ = storeTx.Rollback() }()
	// Roll back BEFORE recording a denial via db. This also works with a
	// one-connection pool, avoiding pool starvation and self-deadlocks.
	deny = func(err error) (string, error) { _ = storeTx.Rollback(); return "", m.denied(ctx, op, err) }
	if err := m.checkSecurityInTx(ctx, storeTx); err != nil {
		return deny(err)
	}
	if m.securityEnabled {
		var enabled bool
		if err := storeTx.QueryRowContext(ctx, `SELECT COALESCE((value::jsonb->>'enabled')::boolean,false) FROM settings WHERE key=$1 FOR SHARE`, "crypto.config").Scan(&enabled); err != nil || !enabled {
			return deny(ErrSigningDisabled)
		}
		if !m.validSigningGrant(ctx) {
			return deny(ErrSigningAuthorizationRequired)
		}
	}
	deriver := m.deposit
	if req.Kind == "gas" {
		if !isEVMNative(req.Token) || req.GasIndex == nil || *req.GasIndex >= 1<<31 {
			return deny(errors.New("gas requires native payment to our derived gas_index"))
		}
		_, target, err := m.deposit.EVMKey(*req.GasIndex)
		if err != nil {
			return deny(errors.New("gas target derivation failed"))
		}
		if !strings.EqualFold(target.Hex(), req.To) {
			return deny(errors.New("gas target is not our deposit address"))
		}
		deriver = m.hot
		req.Index = 0
	} else {
		// A native coin sweep is a plain value transfer to the very same
		// configured destination, so it gets the identical destination check as
		// an ERC-20 sweep. The amount is capped by the executor to leave the gas
		// reserve behind; the signer never adds or moves funds by itself.
		if m.destination == "" || !strings.EqualFold(m.destination, req.To) {
			return deny(errors.New("sweep destination is not configured or does not match"))
		}
	}
	key, _, err := deriver.EVMKey(req.Index)
	if err != nil {
		return deny(errors.New("signing key derivation failed"))
	}
	to := common.HexToAddress(req.To)
	value := new(big.Int)
	var data []byte
	if isEVMNative(req.Token) {
		value = amount
	} else {
		to = common.HexToAddress(req.Token)
		data = append(data, erc20TransferSelector...)
		data = append(data, common.LeftPadBytes(common.HexToAddress(req.To).Bytes(), 32)...)
		data = append(data, common.LeftPadBytes(amount.Bytes(), 32)...)
	}
	feeCap, err := evmFeeCap(req, price)
	if err != nil {
		return deny(err)
	}
	tx := types.NewTx(&types.DynamicFeeTx{ChainID: big.NewInt(req.ChainID), Nonce: req.Nonce,
		GasTipCap: price, GasFeeCap: feeCap, Gas: req.GasLimit, To: &to, Value: value, Data: data})
	signed, err := types.SignTx(tx, types.LatestSignerForChainID(big.NewInt(req.ChainID)), key)
	if err != nil {
		return deny(errors.New("wallet signing failed"))
	}
	encoded, err := signed.MarshalBinary()
	if err != nil {
		return deny(errors.New("wallet transaction encoding failed"))
	}
	authorization := ""
	if m.securityEnabled {
		authorization = m.signatureAuthorizationReason(req.ChainID, signed.Hash().Hex())
	}
	if err := writeAudit(ctx, storeTx, auditEntry{op: op, kind: req.Kind, index: req.Index, chainID: req.ChainID,
		to: req.To, token: req.Token, amount: req.Amount, result: "ok", reason: authorization}); err != nil {
		return "", err
	}
	if err := storeTx.Commit(); err != nil {
		return "", ErrAuditUnavailable
	}
	return "0x" + hex.EncodeToString(encoded), nil
}

func isEVMNative(token string) bool { return token == "" || strings.EqualFold(token, "native") }

func positiveUint(raw string) (*big.Int, error) {
	if len(raw) == 0 || len(raw) > 78 {
		return nil, errors.New("invalid positive uint256")
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return nil, errors.New("invalid positive uint256")
		}
	}
	v, ok := new(big.Int).SetString(raw, 10)
	if !ok || v.Sign() <= 0 || v.BitLen() > 256 {
		return nil, errors.New("invalid positive uint256")
	}
	return v, nil
}

func evmFeeCap(req EVMSignRequest, tipPrice *big.Int) (*big.Int, error) {
	if strings.TrimSpace(req.GasFeeCap) == "" {
		return tipPrice, nil
	}
	feeCap, err := positiveUint(req.GasFeeCap)
	if err != nil {
		return nil, errors.New("invalid uint256 gas fee cap")
	}
	if feeCap.Cmp(tipPrice) < 0 {
		return nil, errors.New("gas fee cap below gas price")
	}
	return feeCap, nil
}

// These are the old signer's basic transaction checks, without its policy or
// local SQLite budgets. Fee caps serialized below are exactly those checked.
func validateEVMRequest(req EVMSignRequest) (*big.Int, *big.Int, error) {
	if req.ChainID <= 0 || req.Index >= 1<<31 {
		return nil, nil, errors.New("invalid chain id or derivation index")
	}
	// Match the six networks supported by the deposit/sweep catalog. This
	// is a transaction invariant, not the removed independent approval policy.
	switch req.ChainID {
	case 1, 56, 137, 9745, 42161, 8453, 196:
	default:
		return nil, nil, errors.New("unsupported EVM chain id")
	}
	if req.Kind != "" && req.Kind != "sweep" && req.Kind != "gas" {
		return nil, nil, errors.New("invalid transaction kind")
	}
	if !common.IsHexAddress(req.To) || common.HexToAddress(req.To) == (common.Address{}) ||
		(!isEVMNative(req.Token) && (!common.IsHexAddress(req.Token) || common.HexToAddress(req.Token) == (common.Address{}))) {
		return nil, nil, errors.New("invalid EVM target or token")
	}
	amount, err := positiveUint(req.Amount)
	if err != nil {
		return nil, nil, errors.New("invalid uint256 amount")
	}
	price, err := positiveUint(req.GasPrice)
	if err != nil {
		return nil, nil, errors.New("invalid uint256 gas price")
	}
	feeCap, err := evmFeeCap(req, price)
	if err != nil {
		return nil, nil, err
	}
	if req.GasLimit < 21_000 || req.GasLimit > 1_000_000 {
		return nil, nil, errors.New("invalid gas limit")
	}
	// Gas top-ups target our own derived deposit EOAs, so they keep the exact
	// 21,000 intrinsic limit on standard chains. Native sweeps target the
	// configured hot wallet, which may carry an EIP-7702 delegation designator
	// (0xef0100...) requiring slightly above 21,000 gas (e.g. 21,232 + headroom),
	// so non-Arbitrum native sweeps permit [21,000, 60,000] while staying
	// strictly below the 65,000 ERC-20 floor. Arbitrum charges L1 calldata /
	// poster costs in L2 gas units even for plain ETH transfers, so ChainID
	// 42161 permits up to 1,000,000 gas for native transfers and ERC-20 sweeps.
	const maxNativeSweepGas = uint64(60_000)
	maxERC20Gas := uint64(200_000)
	if req.ChainID == 42161 {
		maxERC20Gas = 1_000_000
	}
	switch {
	case req.Kind == "gas":
		if req.ChainID == 42161 {
			if req.GasLimit < 21_000 || req.GasLimit > maxERC20Gas {
				return nil, nil, errors.New("gas limit does not match wallet transaction kind")
			}
		} else if req.GasLimit != 21_000 {
			return nil, nil, errors.New("gas limit does not match wallet transaction kind")
		}
	case isEVMNative(req.Token) && req.Kind == "sweep":
		maxNative := maxNativeSweepGas
		if req.ChainID == 42161 {
			maxNative = maxERC20Gas
		}
		if req.GasLimit < 21_000 || req.GasLimit > maxNative {
			return nil, nil, errors.New("gas limit does not match wallet transaction kind")
		}
	case req.GasLimit < 65_000 || req.GasLimit > maxERC20Gas:
		return nil, nil, errors.New("gas limit does not match wallet transaction kind")
	}
	fee := new(big.Int).Mul(new(big.Int).SetUint64(req.GasLimit), feeCap)
	if fee.BitLen() > 256 {
		return nil, nil, errors.New("uint256 fee overflow")
	}
	if isEVMNative(req.Token) && new(big.Int).Add(fee, amount).BitLen() > 256 {
		return nil, nil, errors.New("uint256 total cost overflow")
	}
	return amount, price, nil
}
