package forwarder

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

// Test key for unit tests only (never used on any network).
const testOperatorKeyHex = "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"

func TestSaltFromIndexMatchesContractVectors(t *testing.T) {
	vectors := []struct {
		index uint64
		want  string
	}{
		{0, "0x5a72258768d4080f11fc611e6c4da5094a4648249450d2ac26f825ad28d70148"},
		{1, "0x03cc62326e253eda6299ec5d47745834c180faf36ddc047679535b73d656109e"},
		{42, "0xb226b80218a67e8c4bec98ab3ebb55d0bcbb1dbddd0267854d3d0ed3123fb9c6"},
		{5566, "0x08b8cf88c2b3d6db5abb311899a401c0ab5480358dfc0adb7ccfd407ed931ba2"},
	}
	for _, v := range vectors {
		got := SaltFromIndex(v.index)
		require.Equal(t, strings.ToLower(v.want), strings.ToLower(got.Hex()), "index=%d", v.index)
	}
	require.NotEqual(t, SaltFromIndex(1), SaltFromIndex(2))
}

func TestSelectorsAndTopicsMatchKeccakSignatures(t *testing.T) {
	selectorCases := []struct {
		sig  string
		want [4]byte
	}{
		{"sweepERC20(bytes32,address)", SelectorSweepERC20},
		{"sweepERC20Batch(bytes32[],address[])", SelectorSweepERC20Batch},
		{"sweepNative(bytes32)", SelectorSweepNative},
		{"sweepNativeBatch(bytes32[])", SelectorSweepNativeBatch},
		{"treasury()", SelectorTreasury},
		{"TREASURY()", SelectorTreasuryConst},
		{"factory()", SelectorFactory},
		{"paused()", SelectorPaused},
		{"isOperator(address)", SelectorIsOperator},
		{"initCodeHash()", SelectorInitCodeHash},
		{"predictDepositAddress(bytes32)", SelectorPredictDepositAddress},
		{"isTokenAllowed(address)", SelectorIsTokenAllowed},
		{"enforceTokenAllowlist()", SelectorEnforceTokenAllowlist},
		{"computeSalt(uint64)", SelectorComputeSalt},
		{"hubVersion()", SelectorHubVersion},
		{"implementation()", SelectorImplementation},
		{"governanceDelay()", SelectorGovernanceDelay},
		{"pendingTreasury()", SelectorPendingTreasury},
		{"treasuryEffectiveAt()", SelectorTreasuryEffectiveAt},
		{"pendingImplementation()", SelectorPendingImplementation},
		{"upgradeEffectiveAt()", SelectorUpgradeEffectiveAt},
		{"governanceDelayPending()", SelectorGovernanceDelayPending},
		{"pendingGovernanceDelay()", SelectorPendingGovernanceDelay},
		{"governanceDelayEffectiveAt()", SelectorGovernanceDelayEffectiveAt},
		{"pendingOwner()", SelectorPendingOwner},
		{"ownershipEffectiveAt()", SelectorOwnershipEffectiveAt},
	}
	for _, tc := range selectorCases {
		h := crypto.Keccak256([]byte(tc.sig))
		var got [4]byte
		copy(got[:], h[:4])
		require.Equal(t, tc.want, got, "selector mismatch for %s", tc.sig)
	}

	topicCases := []struct {
		sig  string
		want common.Hash
	}{
		{"Transfer(address,address,uint256)", TopicERC20Transfer},
		{"DepositSweptERC20(bytes32,address,address,address,uint256)", TopicDepositSweptERC20},
		{"DepositSweptNative(bytes32,address,address,uint256)", TopicDepositSweptNative},
		{"BatchSweepFailed(bytes32,address,bytes)", TopicBatchSweepFailed},
		{"Rescued(bytes32,address,address,address,uint256)", TopicRescued},
	}
	for _, tc := range topicCases {
		require.Equal(t, tc.want, crypto.Keccak256Hash([]byte(tc.sig)), "topic mismatch for %s", tc.sig)
	}
}

func TestPredictDepositAddressDeterminism(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-init-code-fixture"))
	salt1 := SaltFromIndex(1)
	salt2 := SaltFromIndex(2)

	a1 := PredictDepositAddress(hub, salt1, initHash)
	a1Again := PredictDepositAddress(hub, salt1, initHash)
	a2 := PredictDepositAddress(hub, salt2, initHash)
	aOtherHub := PredictDepositAddress(common.HexToAddress("0x2222222222222222222222222222222222222222"), salt1, initHash)
	aOtherInit := PredictDepositAddress(hub, salt1, crypto.Keccak256Hash([]byte("other")))

	require.Equal(t, a1, a1Again)
	require.Equal(t, crypto.CreateAddress2(hub, salt1, initHash.Bytes()), a1)
	require.NotEqual(t, a1, a2)
	require.NotEqual(t, a1, aOtherHub)
	require.NotEqual(t, a1, aOtherInit)
}

func TestABIRoundTripEncodingAndDecoding(t *testing.T) {
	salt1 := SaltFromIndex(1)
	salt2 := SaltFromIndex(2)
	tok1 := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	tok2 := common.HexToAddress("0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d")

	// sweepERC20
	raw, err := EncodeSweepERC20(salt1, tok1)
	require.NoError(t, err)
	gotSalt, gotTok, err := DecodeSweepERC20Calldata(raw)
	require.NoError(t, err)
	require.Equal(t, salt1, gotSalt)
	require.Equal(t, tok1, gotTok)

	_, err = EncodeSweepERC20(salt1, common.Address{})
	require.ErrorIs(t, err, ErrZeroAddress)

	// sweepERC20Batch
	rawBatch, err := EncodeSweepERC20Batch([]common.Hash{salt1, salt2}, []common.Address{tok1, tok2})
	require.NoError(t, err)
	gotSalts, gotToks, err := DecodeSweepERC20BatchCalldata(rawBatch)
	require.NoError(t, err)
	require.Equal(t, []common.Hash{salt1, salt2}, gotSalts)
	require.Equal(t, []common.Address{tok1, tok2}, gotToks)

	_, err = EncodeSweepERC20Batch(nil, nil)
	require.Error(t, err)
	_, err = EncodeSweepERC20Batch([]common.Hash{salt1}, []common.Address{tok1, tok2})
	require.Error(t, err)
	_, err = EncodeSweepERC20Batch([]common.Hash{salt1}, []common.Address{{}})
	require.ErrorIs(t, err, ErrZeroAddress)

	// sweepNative
	rawNative := EncodeSweepNative(salt2)
	gotNativeSalt, err := DecodeSweepNativeCalldata(rawNative)
	require.NoError(t, err)
	require.Equal(t, salt2, gotNativeSalt)

	// sweepNativeBatch
	rawNativeBatch, err := EncodeSweepNativeBatch([]common.Hash{salt1, salt2})
	require.NoError(t, err)
	gotNativeSalts, err := DecodeSweepNativeBatchCalldata(rawNativeBatch)
	require.NoError(t, err)
	require.Equal(t, []common.Hash{salt1, salt2}, gotNativeSalts)

	_, err = EncodeSweepNativeBatch(nil)
	require.Error(t, err)

	// Strict return decoders
	aw := encodeAddressWord(tok1)
	decAddr, err := DecodeAddress(aw[:])
	require.NoError(t, err)
	require.Equal(t, tok1, decAddr)
	awBad := aw
	awBad[0] = 1
	_, err = DecodeAddress(awBad[:])
	require.Error(t, err)

	var trueWord, falseWord, badBoolWord [32]byte
	trueWord[31] = 1
	badBoolWord[31] = 2
	b, err := DecodeBool(trueWord[:])
	require.NoError(t, err)
	require.True(t, b)
	b, err = DecodeBool(falseWord[:])
	require.NoError(t, err)
	require.False(t, b)
	_, err = DecodeBool(badBoolWord[:])
	require.Error(t, err)

	// DecodeUint256Slice round-trip
	retSlice := make([]byte, 0, 128)
	off := encodeUint64Word(32)
	cnt := encodeUint64Word(2)
	v0 := encodeUint64Word(1000)
	v1 := encodeUint64Word(2500)
	retSlice = append(retSlice, off[:]...)
	retSlice = append(retSlice, cnt[:]...)
	retSlice = append(retSlice, v0[:]...)
	retSlice = append(retSlice, v1[:]...)
	vals, err := DecodeUint256Slice(retSlice)
	require.NoError(t, err)
	require.Len(t, vals, 2)
	require.Equal(t, int64(1000), vals[0].Int64())
	require.Equal(t, int64(2500), vals[1].Int64())

	// DecodeUint64 round-trip & strict overflow/length rejection
	u64Word := encodeUint64Word(86400)
	gotU64, err := DecodeUint64(u64Word[:])
	require.NoError(t, err)
	require.Equal(t, uint64(86400), gotU64)

	overflowWord := u64Word
	overflowWord[23] = 1
	_, err = DecodeUint64(overflowWord[:])
	require.ErrorIs(t, err, ErrInvalidABIReturn)
	_, err = DecodeUint64([]byte{0x01, 0x02})
	require.ErrorIs(t, err, ErrInvalidABIReturn)

	// v2 view call encoders emit exact 4-byte selectors
	require.Equal(t, SelectorHubVersion[:], EncodeHubVersionCall())
	require.Equal(t, SelectorImplementation[:], EncodeImplementationCall())
	require.Equal(t, SelectorGovernanceDelay[:], EncodeGovernanceDelayCall())
	require.Equal(t, SelectorPendingTreasury[:], EncodePendingTreasuryCall())
	require.Equal(t, SelectorTreasuryEffectiveAt[:], EncodeTreasuryEffectiveAtCall())
	require.Equal(t, SelectorPendingImplementation[:], EncodePendingImplementationCall())
	require.Equal(t, SelectorUpgradeEffectiveAt[:], EncodeUpgradeEffectiveAtCall())
	require.Equal(t, SelectorGovernanceDelayPending[:], EncodeGovernanceDelayPendingCall())
	require.Equal(t, SelectorPendingGovernanceDelay[:], EncodePendingGovernanceDelayCall())
	require.Equal(t, SelectorGovernanceDelayEffectiveAt[:], EncodeGovernanceDelayEffectiveAtCall())
	require.Equal(t, SelectorPendingOwner[:], EncodePendingOwnerCall())
	require.Equal(t, SelectorOwnershipEffectiveAt[:], EncodeOwnershipEffectiveAtCall())
}

type fakeHubCaller struct {
	code                  string
	treasury              common.Address
	factory               common.Address
	paused                bool
	operator              common.Address
	operatorAllowed       bool
	enforceTokenAllowlist bool
	initCodeHash          common.Hash
	predictionOffset      common.Address // optional override to simulate mismatch
	callErr               error

	// Optional v2 UUPS + Timelock simulation fields.
	hubVersionSet              bool
	hubVersion                 *big.Int
	hubVersionEmpty            bool
	hubVersionErr              error
	implementation             common.Address
	implErr                    error
	governanceDelay            uint64
	pendingTreasury            common.Address
	treasuryEffectiveAt        uint64
	pendingImplementation      common.Address
	upgradeEffectiveAt         uint64
	governanceDelayPending     bool
	pendingGovernanceDelay     uint64
	governanceDelayEffectiveAt uint64
	pendingOwner               common.Address
	ownershipEffectiveAt       uint64
	ownershipEffectiveAtEmpty  bool
	ownershipEffectiveAtErr    error
}

func (f *fakeHubCaller) Call(_ context.Context, method string, params any) (json.RawMessage, error) {
	if f.callErr != nil {
		return nil, f.callErr
	}
	switch method {
	case "eth_getCode":
		b, _ := json.Marshal(f.code)
		return b, nil
	case "eth_call":
		list, ok := params.([]any)
		if !ok || len(list) == 0 {
			return nil, errors.New("bad params")
		}
		obj, ok := list[0].(map[string]string)
		if !ok {
			return nil, errors.New("bad call object")
		}
		data, err := decodeHexBytes(obj["data"])
		if err != nil || len(data) < 4 {
			return nil, errors.New("bad calldata")
		}
		var sel [4]byte
		copy(sel[:], data[:4])
		var out [32]byte
		switch sel {
		case SelectorTreasury:
			out = encodeAddressWord(f.treasury)
		case SelectorFactory:
			out = encodeAddressWord(f.factory)
		case SelectorPaused:
			if f.paused {
				out[31] = 1
			}
		case SelectorIsOperator:
			addr, _ := DecodeAddress(data[4:36])
			if f.operatorAllowed && addr == f.operator {
				out[31] = 1
			}
		case SelectorEnforceTokenAllowlist:
			if f.enforceTokenAllowlist {
				out[31] = 1
			}
		case SelectorInitCodeHash:
			out = f.initCodeHash
		case SelectorPredictDepositAddress:
			salt := common.BytesToHash(data[4:36])
			pred := PredictDepositAddress(f.factory, salt, f.initCodeHash)
			if f.predictionOffset != (common.Address{}) {
				pred = f.predictionOffset
			}
			out = encodeAddressWord(pred)
		case SelectorHubVersion:
			if f.hubVersionErr != nil {
				return nil, f.hubVersionErr
			}
			if f.hubVersionEmpty {
				b, _ := json.Marshal("0x")
				return b, nil
			}
			if !f.hubVersionSet {
				return nil, fmt.Errorf("execution reverted")
			}
			if f.hubVersion != nil {
				copy(out[:], common.LeftPadBytes(f.hubVersion.Bytes(), 32))
			}
		case SelectorImplementation:
			if f.implErr != nil {
				return nil, f.implErr
			}
			out = encodeAddressWord(f.implementation)
		case SelectorGovernanceDelay:
			out = encodeUint64Word(f.governanceDelay)
		case SelectorPendingTreasury:
			out = encodeAddressWord(f.pendingTreasury)
		case SelectorTreasuryEffectiveAt:
			out = encodeUint64Word(f.treasuryEffectiveAt)
		case SelectorPendingImplementation:
			out = encodeAddressWord(f.pendingImplementation)
		case SelectorUpgradeEffectiveAt:
			out = encodeUint64Word(f.upgradeEffectiveAt)
		case SelectorGovernanceDelayPending:
			if f.governanceDelayPending {
				out[31] = 1
			}
		case SelectorPendingGovernanceDelay:
			out = encodeUint64Word(f.pendingGovernanceDelay)
		case SelectorGovernanceDelayEffectiveAt:
			out = encodeUint64Word(f.governanceDelayEffectiveAt)
		case SelectorPendingOwner:
			out = encodeAddressWord(f.pendingOwner)
		case SelectorOwnershipEffectiveAt:
			if f.ownershipEffectiveAtErr != nil {
				return nil, f.ownershipEffectiveAtErr
			}
			if f.ownershipEffectiveAtEmpty {
				b, _ := json.Marshal("0x")
				return b, nil
			}
			out = encodeUint64Word(f.ownershipEffectiveAt)
		default:
			return nil, fmt.Errorf("unexpected selector %x", sel)
		}
		b, _ := json.Marshal("0x" + hex.EncodeToString(out[:]))
		return b, nil
	default:
		return nil, fmt.Errorf("unexpected method %s", method)
	}
}

func TestVerifyHubOnChainFailClosed(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	operator := common.HexToAddress("0x3333333333333333333333333333333333333333")
	initHash := crypto.Keccak256Hash([]byte("valid-receiver-initcode"))

	base := func() *fakeHubCaller {
		return &fakeHubCaller{
			code:                  "0x6080604052",
			treasury:              treasury,
			factory:               hub,
			paused:                false,
			operator:              operator,
			operatorAllowed:       true,
			enforceTokenAllowlist: true,
			initCodeHash:          initHash,
		}
	}

	// Happy path
	v, err := VerifyHubOnChain(context.Background(), base(), hub, treasury, operator, initHash)
	require.NoError(t, err)
	require.Equal(t, treasury, v.Treasury)
	require.Equal(t, hub, v.Factory)
	require.True(t, v.OperatorAuthorized)
	require.True(t, v.EnforceTokenAllowlist)
	require.False(t, v.Paused)
	require.True(t, v.PredictionMatches)

	// EnforceTokenAllowlist=false reported accurately
	c := base()
	c.enforceTokenAllowlist = false
	v, err = InspectHubOnChain(context.Background(), c, hub, operator)
	require.NoError(t, err)
	require.False(t, v.EnforceTokenAllowlist)

	// Empty bytecode
	c = base()
	c.code = "0x"
	_, err = VerifyHubOnChain(context.Background(), c, hub, treasury, operator, initHash)
	require.ErrorIs(t, err, ErrHubNoCode)

	// Treasury mismatch
	c = base()
	c.treasury = common.HexToAddress("0x9999999999999999999999999999999999999999")
	_, err = VerifyHubOnChain(context.Background(), c, hub, treasury, operator, initHash)
	require.ErrorIs(t, err, ErrHubTreasuryMismatch)

	// Factory mismatch
	c = base()
	c.factory = common.HexToAddress("0x8888888888888888888888888888888888888888")
	_, err = VerifyHubOnChain(context.Background(), c, hub, treasury, operator, initHash)
	require.ErrorIs(t, err, ErrHubFactoryMismatch)

	// Paused
	c = base()
	c.paused = true
	_, err = VerifyHubOnChain(context.Background(), c, hub, treasury, operator, initHash)
	require.ErrorIs(t, err, ErrHubPaused)

	// Unauthorized operator
	c = base()
	c.operatorAllowed = false
	_, err = VerifyHubOnChain(context.Background(), c, hub, treasury, operator, initHash)
	require.ErrorIs(t, err, ErrHubOperatorUnauthorized)

	// InitCodeHash mismatch
	c = base()
	_, err = VerifyHubOnChain(context.Background(), c, hub, treasury, operator, crypto.Keccak256Hash([]byte("different")))
	require.ErrorIs(t, err, ErrHubInitCodeHashMismatch)

	// Prediction mismatch
	c = base()
	c.predictionOffset = common.HexToAddress("0x7777777777777777777777777777777777777777")
	_, err = VerifyHubOnChain(context.Background(), c, hub, treasury, operator, initHash)
	require.ErrorIs(t, err, ErrHubPredictionMismatch)

	// RPC error
	c = base()
	c.callErr = errors.New("rpc timeout")
	_, err = VerifyHubOnChain(context.Background(), c, hub, treasury, operator, initHash)
	require.Error(t, err)
}

func TestInspectAndVerifyHubOnChainV1FallbackAndV2Timelock(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	operator := common.HexToAddress("0x3333333333333333333333333333333333333333")
	implV2 := common.HexToAddress("0x4444444444444444444444444444444444444444")
	pendingTreas := common.HexToAddress("0x5555555555555555555555555555555555555555")
	pendingImpl := common.HexToAddress("0x6666666666666666666666666666666666666666")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-v2-verify"))

	base := func() *fakeHubCaller {
		return &fakeHubCaller{
			code:                  "0x6080604052",
			treasury:              treasury,
			factory:               hub,
			operator:              operator,
			operatorAllowed:       true,
			enforceTokenAllowlist: true,
			initCodeHash:          initHash,
		}
	}

	// 1. Standard v1 hub: hubVersion() reverts -> gracefully defaults to HubVersion=1.
	v1Revert, err := VerifyHubOnChain(context.Background(), base(), hub, treasury, operator, initHash)
	require.NoError(t, err)
	require.Equal(t, 1, v1Revert.HubVersion)
	require.Equal(t, common.Address{}, v1Revert.Implementation)
	require.Zero(t, v1Revert.GovernanceDelaySeconds)

	// 2. v1 hub returning empty bytes "0x" -> gracefully defaults to HubVersion=1.
	cEmpty := base()
	cEmpty.hubVersionEmpty = true
	v1Empty, err := VerifyHubOnChain(context.Background(), cEmpty, hub, treasury, operator, initHash)
	require.NoError(t, err)
	require.Equal(t, 1, v1Empty.HubVersion)

	// 3. v1 hub returning uint256(0) or uint256(1) -> HubVersion=1 without querying v2 views.
	for _, ver := range []int64{0, 1} {
		cVer := base()
		cVer.hubVersionSet = true
		cVer.hubVersion = big.NewInt(ver)
		cVer.implErr = errors.New("must not be called for v1")
		v, verErr := InspectHubOnChain(context.Background(), cVer, hub, operator)
		require.NoError(t, verErr)
		require.Equal(t, 1, v.HubVersion)
	}

	// 4. Clean v2 UUPS hub (no pending timelocks).
	cV2 := base()
	cV2.hubVersionSet = true
	cV2.hubVersion = big.NewInt(2)
	cV2.implementation = implV2
	cV2.governanceDelay = 86400
	v2Clean, err := VerifyHubOnChain(context.Background(), cV2, hub, treasury, operator, initHash)
	require.NoError(t, err)
	require.Equal(t, 2, v2Clean.HubVersion)
	require.Equal(t, implV2, v2Clean.Implementation)
	require.Equal(t, uint64(86400), v2Clean.GovernanceDelaySeconds)
	require.Equal(t, common.Address{}, v2Clean.PendingTreasury)
	require.Zero(t, v2Clean.TreasuryEffectiveAt)
	require.Equal(t, common.Address{}, v2Clean.PendingImplementation)
	require.Zero(t, v2Clean.UpgradeEffectiveAt)

	// 5. v2 hub with pending treasury rotation + pending implementation upgrade:
	//    VerifyHubOnChain MUST NOT break active sweeps while timelock is pending
	//    as long as active treasury() still matches expectedTreasury!
	cPending := base()
	cPending.hubVersionSet = true
	cPending.hubVersion = big.NewInt(2)
	cPending.implementation = implV2
	cPending.governanceDelay = 86400
	cPending.pendingTreasury = pendingTreas
	cPending.treasuryEffectiveAt = 1800000000
	cPending.pendingImplementation = pendingImpl
	cPending.upgradeEffectiveAt = 1800086400
	v2Pending, err := VerifyHubOnChain(context.Background(), cPending, hub, treasury, operator, initHash)
	require.NoError(t, err)
	require.Equal(t, 2, v2Pending.HubVersion)
	require.Equal(t, pendingTreas, v2Pending.PendingTreasury)
	require.Equal(t, uint64(1800000000), v2Pending.TreasuryEffectiveAt)
	require.Equal(t, pendingImpl, v2Pending.PendingImplementation)
	require.Equal(t, uint64(1800086400), v2Pending.UpgradeEffectiveAt)

	// 6. Once pending treasury takes effect on-chain and mismatches pinned treasury,
	//    VerifyHubOnChain MUST fail closed with ErrHubTreasuryMismatch.
	cPending.treasury = pendingTreas
	_, err = VerifyHubOnChain(context.Background(), cPending, hub, treasury, operator, initHash)
	require.ErrorIs(t, err, ErrHubTreasuryMismatch)

	// 7. v2 hub whose implementation() fails MUST fail closed.
	cBrokenV2 := base()
	cBrokenV2.hubVersionSet = true
	cBrokenV2.hubVersion = big.NewInt(2)
	cBrokenV2.implErr = errors.New("implementation call failed")
	_, err = InspectHubOnChain(context.Background(), cBrokenV2, hub, operator)
	require.Error(t, err)
	require.Contains(t, err.Error(), "implementation()")

	// 8. v2 hub with ALL 4 timelock queues pending (including governanceDelay -> 0s and ownership transfer).
	pendingOwner := common.HexToAddress("0x7777777777777777777777777777777777777777")
	cAll4 := base()
	cAll4.hubVersionSet = true
	cAll4.hubVersion = big.NewInt(2)
	cAll4.implementation = implV2
	cAll4.governanceDelay = 172800
	cAll4.pendingTreasury = pendingTreas
	cAll4.treasuryEffectiveAt = 1800000000
	cAll4.pendingImplementation = pendingImpl
	cAll4.upgradeEffectiveAt = 1800086400
	cAll4.governanceDelayPending = true
	cAll4.pendingGovernanceDelay = 0
	cAll4.governanceDelayEffectiveAt = 1800172800
	cAll4.pendingOwner = pendingOwner
	cAll4.ownershipEffectiveAt = 1800259200
	v2All4, err := InspectHubOnChain(context.Background(), cAll4, hub, operator)
	require.NoError(t, err)
	require.Equal(t, 2, v2All4.HubVersion)
	require.True(t, v2All4.GovernanceDelayPending)
	require.Equal(t, uint64(0), v2All4.PendingGovernanceDelaySeconds)
	require.Equal(t, uint64(1800172800), v2All4.GovernanceDelayEffectiveAt)
	require.Equal(t, pendingOwner, v2All4.PendingOwner)
	require.Equal(t, uint64(1800259200), v2All4.OwnershipEffectiveAt)

	// 9. Older v2 hub lacking ownershipEffectiveAt() (deterministic revert or 0x) succeeds gracefully
	//    with OwnershipEffectiveAt=0 while STILL surfacing PendingOwner; transient RPC error fails closed!
	cOldV2 := base()
	cOldV2.hubVersionSet = true
	cOldV2.hubVersion = big.NewInt(2)
	cOldV2.implementation = implV2
	cOldV2.pendingOwner = pendingOwner
	cOldV2.ownershipEffectiveAtErr = &rpc.Failure{Kind: "remote", RPCCode: 3, Reason: "execution reverted", Message: "execution reverted"}
	v2Old, err := InspectHubOnChain(context.Background(), cOldV2, hub, operator)
	require.NoError(t, err)
	require.Equal(t, 2, v2Old.HubVersion)
	require.Equal(t, pendingOwner, v2Old.PendingOwner)
	require.Zero(t, v2Old.OwnershipEffectiveAt)

	cOldV2Transient := base()
	cOldV2Transient.hubVersionSet = true
	cOldV2Transient.hubVersion = big.NewInt(2)
	cOldV2Transient.implementation = implV2
	cOldV2Transient.pendingOwner = pendingOwner
	cOldV2Transient.ownershipEffectiveAtErr = &rpc.Failure{Kind: "http", HTTPStatus: 429}
	_, err = InspectHubOnChain(context.Background(), cOldV2Transient, hub, operator)
	require.Error(t, err, "transient HTTP 429 on ownershipEffectiveAt() MUST fail closed")
}

func TestInspectHubOnChainHubVersionTransientErrorsFailClosed(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	operator := common.HexToAddress("0x3333333333333333333333333333333333333333")
	initHash := crypto.Keccak256Hash([]byte("kedaya-hubversion-m1"))

	base := func() *fakeHubCaller {
		return &fakeHubCaller{
			code:                  "0x6080604052",
			treasury:              treasury,
			factory:               hub,
			operator:              operator,
			operatorAllowed:       true,
			enforceTokenAllowlist: true,
			initCodeHash:          initHash,
		}
	}

	// Deterministic EVM reverts gracefully identify v1 hubs.
	revertCases := []struct {
		name string
		err  error
	}{
		{"rpc.Failure execution reverted", &rpc.Failure{Kind: "remote", RPCCode: 3, Reason: "execution reverted", Message: "execution reverted"}},
		{"rpc.Failure wrapped execution reverted", fmt.Errorf("all rpc endpoints failed: %w", &rpc.Failure{Kind: "remote", RPCCode: -32000, Reason: "execution reverted", Message: "execution reverted"})},
		{"rpc.Failure EIP-1474 code 3", &rpc.Failure{Kind: "remote", RPCCode: 3, Message: "revert"}},
		{"rpc.Failure VM execution error reverted", &rpc.Failure{Kind: "remote", RPCCode: -32015, Message: "VM execution error. Reverted 0x"}},
		{"plain execution reverted", errors.New("execution reverted")},
	}
	for _, tc := range revertCases {
		t.Run("revert/"+tc.name, func(t *testing.T) {
			c := base()
			c.hubVersionErr = tc.err
			v, err := InspectHubOnChain(context.Background(), c, hub, operator)
			require.NoError(t, err)
			require.Equal(t, 1, v.HubVersion)
		})
	}

	// Transient / HTTP / EOF / timeout / auth / rate-limit RPC errors MUST fail closed (never downgrade v2 -> v1!).
	failClosedCases := []struct {
		name string
		err  error
	}{
		{"http 429", &rpc.Failure{Kind: "http", HTTPStatus: 429}},
		{"http 502", &rpc.Failure{Kind: "http", HTTPStatus: 502}},
		{"http 503", &rpc.Failure{Kind: "http", HTTPStatus: 503}},
		{"http 401 auth", &rpc.Failure{Kind: "http", HTTPStatus: 401}},
		{"transport EOF", rpc.NewTransportFailure(io.EOF)},
		{"transport timeout", rpc.NewTransportFailure(context.DeadlineExceeded)},
		{"wrapped http 429", fmt.Errorf("all rpc endpoints failed: %w", &rpc.Failure{Kind: "http", HTTPStatus: 429})},
		{"remote rate limit", &rpc.Failure{Kind: "remote", RPCCode: -32005, Reason: "rate limited", Message: "too many requests"}},
		{"remote invalid api key", &rpc.Failure{Kind: "remote", RPCCode: -32000, Reason: "invalid API key", Message: "invalid api key"}},
		{"invalid response", &rpc.Failure{Kind: "response"}},
		{"stale endpoint", &rpc.Failure{Kind: "stale"}},
		{"ambiguous revert", &rpc.AmbiguousError{Err: &rpc.Failure{Kind: "remote", RPCCode: 3, Reason: "execution reverted"}}},
		{"raw io.EOF", io.EOF},
		{"raw timeout", errors.New("i/o timeout")},
	}
	for _, tc := range failClosedCases {
		t.Run("fail_closed/"+tc.name, func(t *testing.T) {
			c := base()
			c.hubVersionErr = tc.err
			_, err := InspectHubOnChain(context.Background(), c, hub, operator)
			require.Error(t, err, "must NOT silently downgrade to HubVersion=1 on %s", tc.name)
			require.Contains(t, err.Error(), "hubVersion()")
		})
	}
}

func TestOperatorSignerAllowlistAndZeroKeyLeak(t *testing.T) {
	hubBSC := common.HexToAddress("0x1111111111111111111111111111111111111111")
	hubETH := common.HexToAddress("0x2222222222222222222222222222222222222222")
	attacker := common.HexToAddress("0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")

	t.Setenv(EnvOperatorKey, "0x"+testOperatorKeyHex)
	signer, err := NewOperatorSignerFromEnv(map[int64][]common.Address{
		56: {hubBSC},
		1:  {hubETH},
	})
	require.NoError(t, err)
	require.NotNil(t, signer)

	// Zero key leak across formatting and JSON serialization.
	strOut := fmt.Sprint(signer)
	vOut := fmt.Sprintf("%+v", signer)
	goOut := fmt.Sprintf("%#v", signer)
	jsonOut, err := json.Marshal(signer)
	require.NoError(t, err)
	for _, s := range []string{strOut, vOut, goOut, string(jsonOut)} {
		require.NotContains(t, strings.ToLower(s), testOperatorKeyHex)
		require.NotContains(t, strings.ToLower(s), testOperatorKeyHex[:16])
	}
	require.Contains(t, string(jsonOut), signer.Address().Hex())

	// Malformed env key error must never echo secret material.
	secretGarbage := "abcdef0123456789supersecretkeymaterial"
	_, badErr := NewOperatorSignerFromHex(secretGarbage, nil)
	require.ErrorIs(t, badErr, ErrOperatorKeyInvalid)
	require.NotContains(t, badErr.Error(), secretGarbage)

	// Valid sweepERC20 call signs and recovers operator address cleanly.
	erc20Data, err := EncodeSweepERC20(SaltFromIndex(7), token)
	require.NoError(t, err)
	rawHex, txHash, err := signer.SignHubCall(HubCallRequest{
		ChainID:   56,
		To:        hubBSC,
		Value:     nil,
		Data:      erc20Data,
		Nonce:     3,
		GasLimit:  250_000,
		GasTipCap: big.NewInt(1_000_000_000),
		GasFeeCap: big.NewInt(2_000_000_000),
	})
	require.NoError(t, err)
	rawBytes, err := hex.DecodeString(strings.TrimPrefix(rawHex, "0x"))
	require.NoError(t, err)
	var decoded types.Transaction
	require.NoError(t, decoded.UnmarshalBinary(rawBytes))
	require.Equal(t, txHash, decoded.Hash())
	require.Equal(t, hubBSC, *decoded.To())
	require.Zero(t, decoded.Value().Sign())
	require.Equal(t, erc20Data, decoded.Data())
	sender, err := types.Sender(types.LatestSignerForChainID(big.NewInt(56)), &decoded)
	require.NoError(t, err)
	require.Equal(t, signer.Address(), sender)

	// Valid sweepNative, sweepERC20Batch, sweepNativeBatch also sign.
	nativeData := EncodeSweepNative(SaltFromIndex(8))
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 56, To: hubBSC, Data: nativeData, Nonce: 4,
		GasLimit: 200_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.NoError(t, err)

	erc20BatchData, err := EncodeSweepERC20Batch([]common.Hash{SaltFromIndex(1)}, []common.Address{token})
	require.NoError(t, err)
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 56, To: hubBSC, Data: erc20BatchData, Nonce: 5,
		GasLimit: 300_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.NoError(t, err)

	nativeBatchData, err := EncodeSweepNativeBatch([]common.Hash{SaltFromIndex(1)})
	require.NoError(t, err)
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 56, To: hubBSC, Data: nativeBatchData, Nonce: 6,
		GasLimit: 300_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.NoError(t, err)

	// Reject non-allowlisted target address (and cross-chain hub confusion).
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 56, To: attacker, Data: erc20Data, Nonce: 7,
		GasLimit: 200_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.ErrorIs(t, err, ErrHubNotAllowed)

	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 56, To: hubETH, Data: erc20Data, Nonce: 7,
		GasLimit: 200_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.ErrorIs(t, err, ErrHubNotAllowed)

	// Reject non-zero value (positive or negative).
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 56, To: hubBSC, Value: big.NewInt(1), Data: erc20Data, Nonce: 7,
		GasLimit: 200_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.ErrorIs(t, err, ErrNonZeroValue)

	// Reject non-allowlisted selectors (ERC20 transfer, setOperator, rescueERC20, pause, empty).
	badSelectors := [][]byte{
		nil,
		{0xa9, 0x05, 0x9c, 0xbb}, // ERC-20 transfer(address,uint256)
		crypto.Keccak256([]byte("setOperator(address,bool)"))[:4],
		crypto.Keccak256([]byte("rescueERC20(bytes32,address)"))[:4],
		crypto.Keccak256([]byte("pause()"))[:4],
		append(append([]byte(nil), SelectorSweepERC20[:]...), 0x01), // truncated calldata
	}
	for _, badData := range badSelectors {
		_, _, err = signer.SignHubCall(HubCallRequest{
			ChainID: 56, To: hubBSC, Data: badData, Nonce: 7,
			GasLimit: 200_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
		})
		require.Error(t, err, "expected rejection for calldata %x", badData)
	}

	// Reject unsupported chain ID.
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 999999, To: hubBSC, Data: erc20Data, Nonce: 7,
		GasLimit: 200_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.ErrorIs(t, err, ErrUnsupportedChainID)

	// Close scrubs key and refuses subsequent signing.
	signer.Close()
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 56, To: hubBSC, Data: erc20Data, Nonce: 7,
		GasLimit: 200_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.ErrorIs(t, err, ErrSignerClosed)
}

func TestReceiptLogVerification(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	child := common.HexToAddress("0x4444444444444444444444444444444444444444")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	attacker := common.HexToAddress("0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	salt := SaltFromIndex(42)

	padAddr := func(a common.Address) string {
		w := encodeAddressWord(a)
		return "0x" + hex.EncodeToString(w[:])
	}
	padUint := func(v *big.Int) string {
		return "0x" + hex.EncodeToString(common.LeftPadBytes(v.Bytes(), 32))
	}

	erc20Logs := []ReceiptLog{
		{
			Address: token.Hex(),
			Topics:  []string{TopicERC20Transfer.Hex(), padAddr(child), padAddr(treasury)},
			Data:    padUint(big.NewInt(1500)),
		},
	}
	amt, ok := VerifyERC20SweepLogs(erc20Logs, token, child, treasury, big.NewInt(1000))
	require.True(t, ok)
	require.Equal(t, int64(1500), amt.Int64())

	// Insufficient amount rejected
	_, ok = VerifyERC20SweepLogs(erc20Logs, token, child, treasury, big.NewInt(2000))
	require.False(t, ok)

	// Wrong destination rejected
	_, ok = VerifyERC20SweepLogs(erc20Logs, token, child, attacker, big.NewInt(1000))
	require.False(t, ok)

	// Removed log rejected
	removedLogs := []ReceiptLog{{
		Address: token.Hex(),
		Topics:  []string{TopicERC20Transfer.Hex(), padAddr(child), padAddr(treasury)},
		Data:    padUint(big.NewInt(1500)),
		Removed: true,
	}}
	_, ok = VerifyERC20SweepLogs(removedLogs, token, child, treasury, big.NewInt(1000))
	require.False(t, ok)

	// Native sweep event verification
	nativeLogs := []ReceiptLog{
		{
			Address: hub.Hex(),
			Topics:  []string{TopicDepositSweptNative.Hex(), salt.Hex(), padAddr(child), padAddr(treasury)},
			Data:    padUint(big.NewInt(5_000_000)),
		},
	}
	nAmt, ok := VerifyNativeSweepLogs(nativeLogs, hub, child, treasury, salt, big.NewInt(5_000_000))
	require.True(t, ok)
	require.Equal(t, int64(5_000_000), nAmt.Int64())

	// Wrong hub or wrong salt rejected
	_, ok = VerifyNativeSweepLogs(nativeLogs, attacker, child, treasury, salt, big.NewInt(1))
	require.False(t, ok)
	_, ok = VerifyNativeSweepLogs(nativeLogs, hub, child, treasury, SaltFromIndex(99), big.NewInt(1))
	require.False(t, ok)
}

func TestOperatorSignerSupportsActiveAndRetiredHubsPerChain(t *testing.T) {
	hubV2 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	hubV1 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	unknown := common.HexToAddress("0x9999999999999999999999999999999999999999")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")

	signer, err := NewOperatorSignerFromHex(testOperatorKeyHex, map[int64][]common.Address{
		56: {hubV2, hubV1, hubV2}, // duplicate deduplicated
	})
	require.NoError(t, err)
	defer signer.Close()

	primary, ok := signer.AllowedHub(56)
	require.True(t, ok)
	require.Equal(t, hubV2, primary)
	require.Equal(t, []common.Address{hubV2, hubV1}, signer.AllowedHubs(56))
	require.True(t, signer.IsHubAllowed(56, hubV2))
	require.True(t, signer.IsHubAllowed(56, hubV1))
	require.False(t, signer.IsHubAllowed(56, unknown))
	require.False(t, signer.IsHubAllowed(1, hubV2))

	data, err := EncodeSweepERC20(SaltFromIndex(3), token)
	require.NoError(t, err)

	// Both active HubV2 and retired HubV1 sign cleanly on chain 56.
	for i, target := range []common.Address{hubV2, hubV1} {
		raw, _, signErr := signer.SignHubCall(HubCallRequest{
			ChainID:   56,
			To:        target,
			Data:      data,
			Nonce:     uint64(i + 1),
			GasLimit:  250_000,
			GasTipCap: big.NewInt(1e9),
			GasFeeCap: big.NewInt(2e9),
		})
		require.NoError(t, signErr)
		require.NotEmpty(t, raw)
	}

	// Unknown hub or wrong chain still fail closed.
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 56, To: unknown, Data: data, Nonce: 10,
		GasLimit: 250_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.ErrorIs(t, err, ErrHubNotAllowed)
	_, _, err = signer.SignHubCall(HubCallRequest{
		ChainID: 1, To: hubV1, Data: data, Nonce: 10,
		GasLimit: 250_000, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(2e9),
	})
	require.ErrorIs(t, err, ErrHubNotAllowed)
}

func TestInspectHubOnChainV3Ephemeral(t *testing.T) {
	hub := common.HexToAddress("0x3333333333333333333333333333333333333333")
	impl := common.HexToAddress("0x3030303030303030303030303030303030303030")
	treasury := common.HexToAddress("0xCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC")
	op := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHash := crypto.Keccak256Hash([]byte("kedaya-receiver-v3-ephemeral"))

	stub := &fakeHubCaller{
		code:                  "0x6080604052",
		treasury:              treasury,
		factory:               hub,
		operator:              op,
		operatorAllowed:       true,
		enforceTokenAllowlist: true,
		initCodeHash:          initHash,
		hubVersionSet:         true,
		hubVersion:            big.NewInt(3),
		implementation:        impl,
		governanceDelay:       172800,
	}

	info, err := VerifyHubOnChain(context.Background(), stub, hub, treasury, op, initHash)
	require.NoError(t, err)
	require.Equal(t, 3, info.HubVersion)
	require.Equal(t, impl, info.Implementation)
	require.Equal(t, uint64(172800), info.GovernanceDelaySeconds)
	require.Equal(t, initHash, info.InitCodeHash)
	require.True(t, info.PredictionMatches)
	require.True(t, info.OperatorAuthorized)
}
