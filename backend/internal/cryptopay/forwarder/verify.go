package forwarder

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/common"
)

// ChainCaller is the narrow JSON-RPC surface required for on-chain hub checks.
// *rpc.Pool satisfies this interface directly.
type ChainCaller interface {
	Call(ctx context.Context, method string, params any) (json.RawMessage, error)
}

var (
	ErrCallerUnavailable       = errors.New("forwarder: RPC caller unavailable")
	ErrHubNoCode               = errors.New("forwarder: hub address has no deployed bytecode")
	ErrHubTreasuryMismatch     = errors.New("forwarder: on-chain hub treasury does not match expected treasury")
	ErrHubFactoryMismatch      = errors.New("forwarder: on-chain hub factory() does not match hub address")
	ErrHubPaused               = errors.New("forwarder: on-chain hub is paused")
	ErrHubOperatorUnauthorized = errors.New("forwarder: operator is not authorized on hub")
	ErrHubInitCodeHashMismatch = errors.New("forwarder: on-chain hub initCodeHash does not match expected hash")
	ErrHubPredictionMismatch   = errors.New("forwarder: on-chain predictDepositAddress disagrees with local CREATE2")
)

// HubVerification captures the observed on-chain state of a KedayaDepositHub.
type HubVerification struct {
	Hub                   common.Address
	HasCode               bool
	Treasury              common.Address
	Factory               common.Address
	InitCodeHash          common.Hash
	Paused                bool
	OperatorAuthorized    bool
	EnforceTokenAllowlist bool
	PredictionMatches     bool
}

// InspectHubOnChain queries all public security invariants of hub on-chain
// without short-circuiting on paused or unauthorized operator so admin status
// panels can display exact diagnostics. Returns an error only when RPC calls
// fail or return undecodable data, or when hub has no bytecode.
func InspectHubOnChain(
	ctx context.Context,
	caller ChainCaller,
	hub common.Address,
	expectedOperator common.Address,
) (*HubVerification, error) {
	if caller == nil {
		return nil, ErrCallerUnavailable
	}
	if hub == (common.Address{}) {
		return nil, ErrZeroAddress
	}

	hasCode, err := checkHasCode(ctx, caller, hub)
	if err != nil {
		return nil, err
	}
	res := &HubVerification{Hub: hub, HasCode: hasCode}
	if !hasCode {
		return res, ErrHubNoCode
	}

	treasuryRaw, err := ethCallBytes(ctx, caller, hub, EncodeTreasuryCall())
	if err != nil {
		return res, fmt.Errorf("forwarder: treasury() call failed: %w", err)
	}
	treasury, err := DecodeAddress(treasuryRaw)
	if err != nil {
		return res, fmt.Errorf("forwarder: decode treasury(): %w", err)
	}
	res.Treasury = treasury

	factoryRaw, err := ethCallBytes(ctx, caller, hub, EncodeFactoryCall())
	if err != nil {
		return res, fmt.Errorf("forwarder: factory() call failed: %w", err)
	}
	factory, err := DecodeAddress(factoryRaw)
	if err != nil {
		return res, fmt.Errorf("forwarder: decode factory(): %w", err)
	}
	res.Factory = factory

	pausedRaw, err := ethCallBytes(ctx, caller, hub, EncodePausedCall())
	if err != nil {
		return res, fmt.Errorf("forwarder: paused() call failed: %w", err)
	}
	paused, err := DecodeBool(pausedRaw)
	if err != nil {
		return res, fmt.Errorf("forwarder: decode paused(): %w", err)
	}
	res.Paused = paused

	if expectedOperator != (common.Address{}) {
		opRaw, err := ethCallBytes(ctx, caller, hub, EncodeIsOperatorCall(expectedOperator))
		if err != nil {
			return res, fmt.Errorf("forwarder: isOperator() call failed: %w", err)
		}
		isOp, err := DecodeBool(opRaw)
		if err != nil {
			return res, fmt.Errorf("forwarder: decode isOperator(): %w", err)
		}
		res.OperatorAuthorized = isOp
	}

	allowlistRaw, err := ethCallBytes(ctx, caller, hub, EncodeEnforceTokenAllowlistCall())
	if err != nil {
		return res, fmt.Errorf("forwarder: enforceTokenAllowlist() call failed: %w", err)
	}
	enforceAllowlist, err := DecodeBool(allowlistRaw)
	if err != nil {
		return res, fmt.Errorf("forwarder: decode enforceTokenAllowlist(): %w", err)
	}
	res.EnforceTokenAllowlist = enforceAllowlist

	hashRaw, err := ethCallBytes(ctx, caller, hub, EncodeInitCodeHashCall())
	if err != nil {
		return res, fmt.Errorf("forwarder: initCodeHash() call failed: %w", err)
	}
	initHash, err := DecodeBytes32(hashRaw)
	if err != nil {
		return res, fmt.Errorf("forwarder: decode initCodeHash(): %w", err)
	}
	res.InitCodeHash = initHash

	if initHash != (common.Hash{}) {
		probeSalt := SaltFromIndex(0)
		predRaw, err := ethCallBytes(ctx, caller, hub, EncodePredictDepositAddressCall(probeSalt))
		if err != nil {
			return res, fmt.Errorf("forwarder: predictDepositAddress() call failed: %w", err)
		}
		onChainPred, err := DecodeAddress(predRaw)
		if err != nil {
			return res, fmt.Errorf("forwarder: decode predictDepositAddress(): %w", err)
		}
		localPred := PredictDepositAddress(hub, probeSalt, initHash)
		res.PredictionMatches = onChainPred == localPred
	}

	return res, nil
}

// VerifyHubOnChain enforces fail-closed on-chain verification of hub before
// enabling or executing forwarder sweeps. Refuses if:
//   - hub bytecode is empty,
//   - treasury() != expectedTreasury (or zero),
//   - factory() != hub,
//   - paused() == true,
//   - isOperator(expectedOperator) == false,
//   - initCodeHash() is zero or (when provided) != expectedInitCodeHash,
//   - predictDepositAddress(SaltFromIndex(0)) != local PredictDepositAddress.
func VerifyHubOnChain(
	ctx context.Context,
	caller ChainCaller,
	hub common.Address,
	expectedTreasury common.Address,
	expectedOperator common.Address,
	expectedInitCodeHash ...common.Hash,
) (*HubVerification, error) {
	if hub == (common.Address{}) || expectedTreasury == (common.Address{}) || expectedOperator == (common.Address{}) {
		return nil, ErrZeroAddress
	}
	if hub == expectedTreasury {
		return nil, ErrHubTreasuryMismatch
	}
	res, err := InspectHubOnChain(ctx, caller, hub, expectedOperator)
	if err != nil {
		return res, err
	}
	if res.Treasury == (common.Address{}) || res.Treasury != expectedTreasury {
		return res, ErrHubTreasuryMismatch
	}
	if res.Factory != hub {
		return res, ErrHubFactoryMismatch
	}
	if res.Paused {
		return res, ErrHubPaused
	}
	if !res.OperatorAuthorized {
		return res, ErrHubOperatorUnauthorized
	}
	if res.InitCodeHash == (common.Hash{}) {
		return res, ErrHubInitCodeHashMismatch
	}
	if len(expectedInitCodeHash) > 0 && expectedInitCodeHash[0] != (common.Hash{}) && res.InitCodeHash != expectedInitCodeHash[0] {
		return res, ErrHubInitCodeHashMismatch
	}
	if !res.PredictionMatches {
		return res, ErrHubPredictionMismatch
	}
	return res, nil
}

func checkHasCode(ctx context.Context, caller ChainCaller, addr common.Address) (bool, error) {
	raw, err := caller.Call(ctx, "eth_getCode", []any{addr.Hex(), "latest"})
	if err != nil {
		return false, err
	}
	var code string
	if err := json.Unmarshal(raw, &code); err != nil {
		return false, fmt.Errorf("forwarder: decode eth_getCode: %w", err)
	}
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(code)), "0x")
	if trimmed == "" {
		return false, nil
	}
	if len(trimmed)%2 != 0 {
		return false, fmt.Errorf("forwarder: malformed bytecode hex")
	}
	if _, err := hex.DecodeString(trimmed); err != nil {
		return false, fmt.Errorf("forwarder: invalid bytecode hex")
	}
	return true, nil
}

func ethCallBytes(ctx context.Context, caller ChainCaller, to common.Address, data []byte) ([]byte, error) {
	raw, err := caller.Call(ctx, "eth_call", []any{
		map[string]string{
			"to":   to.Hex(),
			"data": "0x" + hex.EncodeToString(data),
		},
		"latest",
	})
	if err != nil {
		return nil, err
	}
	var hexOut string
	if err := json.Unmarshal(raw, &hexOut); err != nil {
		return nil, fmt.Errorf("forwarder: decode eth_call response: %w", err)
	}
	return decodeHexBytes(hexOut)
}
