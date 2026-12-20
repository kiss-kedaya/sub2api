package cryptopay

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

const statusTestOpKey = "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"

type stubChainCaller struct {
	code            string
	treasury        common.Address
	factory         common.Address
	paused          bool
	operator        common.Address
	operatorAllowed bool
	initHash        common.Hash
	err             error
}

func (s *stubChainCaller) Call(_ context.Context, method string, params any) (json.RawMessage, error) {
	if s.err != nil {
		return nil, s.err
	}
	if method == "eth_getCode" {
		b, _ := json.Marshal(s.code)
		return b, nil
	}
	list := params.([]any)
	obj := list[0].(map[string]string)
	raw, _ := hex.DecodeString(strings.TrimPrefix(obj["data"], "0x"))
	var sel [4]byte
	copy(sel[:], raw[:4])
	var word [32]byte
	switch sel {
	case forwarder.SelectorTreasury:
		copy(word[12:], s.treasury.Bytes())
	case forwarder.SelectorFactory:
		copy(word[12:], s.factory.Bytes())
	case forwarder.SelectorPaused:
		if s.paused {
			word[31] = 1
		}
	case forwarder.SelectorIsOperator:
		if s.operatorAllowed && common.BytesToAddress(raw[16:36]) == s.operator {
			word[31] = 1
		}
	case forwarder.SelectorInitCodeHash:
		word = s.initHash
	case forwarder.SelectorPredictDepositAddress:
		pred := forwarder.PredictDepositAddress(s.factory, common.BytesToHash(raw[4:36]), s.initHash)
		copy(word[12:], pred.Bytes())
	}
	b, _ := json.Marshal("0x" + hex.EncodeToString(word[:]))
	return b, nil
}

func TestProbeForwarderChainStatusMatrix(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasury := common.HexToAddress("0x2222222222222222222222222222222222222222")
	op := common.HexToAddress("0x3333333333333333333333333333333333333333")
	initHash := crypto.Keccak256Hash([]byte("kedaya-init-v1"))

	okStub := func() *stubChainCaller {
		return &stubChainCaller{
			code: "0x60806040", treasury: treasury, factory: hub,
			operator: op, operatorAllowed: true, initHash: initHash,
		}
	}

	// Verified
	st := probeForwarderChainStatus(context.Background(), ChainBSC, hub, okStub(), treasury, initHash, op, true)
	require.Equal(t, ForwarderChainStateVerified, st.Status)
	require.True(t, st.Verified)
	require.False(t, st.Paused)
	require.True(t, st.OperatorAuthorized)
	require.Equal(t, strings.ToLower(treasury.Hex()), st.OnChainTreasury)

	// Paused
	c := okStub()
	c.paused = true
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true)
	require.Equal(t, ForwarderChainStatePaused, st.Status)
	require.False(t, st.Verified)
	require.True(t, st.Paused)

	// Treasury mismatch
	c = okStub()
	c.treasury = common.HexToAddress("0x9999999999999999999999999999999999999999")
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true)
	require.Equal(t, ForwarderChainStateMismatch, st.Status)
	require.False(t, st.Verified)

	// Operator unauthorized
	c = okStub()
	c.operatorAllowed = false
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true)
	require.Equal(t, ForwarderChainStateMismatch, st.Status)
	require.False(t, st.Verified)
	require.False(t, st.OperatorAuthorized)

	// Empty bytecode
	c = okStub()
	c.code = "0x"
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true)
	require.Equal(t, ForwarderChainStateMismatch, st.Status)
	require.False(t, st.Verified)

	// RPC failure
	c = okStub()
	c.err = errors.New("dial timeout")
	st = probeForwarderChainStatus(context.Background(), ChainBSC, hub, c, treasury, initHash, op, true)
	require.Equal(t, ForwarderChainStateRPCError, st.Status)
	require.False(t, st.Verified)
}

func TestServiceForwarderStatusNeverLeaksOperatorPrivateKey(t *testing.T) {
	t.Setenv(forwarder.EnvOperatorKey, statusTestOpKey)
	signer, err := forwarder.NewOperatorSignerFromEnv(nil)
	require.NoError(t, err)
	defer signer.Close()

	svc := &Service{
		config:          DefaultCryptoConfig(),
		forwarderSigner: signer,
	}
	st, err := svc.ForwarderStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, ForwarderModeHDEOA, st.Mode)
	require.False(t, st.Enabled)
	require.True(t, st.OperatorConfigured)
	require.Equal(t, signer.Address().Hex(), st.OperatorAddress)
	require.Len(t, st.Chains, 7)

	raw, err := json.Marshal(st)
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(raw)), statusTestOpKey)
	require.NotContains(t, strings.ToLower(string(raw)), statusTestOpKey[:16])
}

func TestValidateForwarderAddressRejectsForgedAddress(t *testing.T) {
	hub := common.HexToAddress("0x1111111111111111111111111111111111111111")
	initHash := crypto.Keccak256Hash([]byte("kedaya-init-v1"))
	svc := &Service{
		config: CryptoConfig{
			EVMForwarder: &EVMForwarderConfig{
				Enabled:      true,
				Treasury:     "0x2222222222222222222222222222222222222222",
				InitCodeHash: initHash.Hex(),
				HubAddresses: map[string]string{ChainBSC: hub.Hex()},
			},
		},
	}
	validAddr := forwarder.PredictDepositAddress(hub, forwarder.SaltFromIndex(7), initHash)
	require.True(t, svc.validateForwarderAddress(7, validAddr.Hex()))
	require.False(t, svc.validateForwarderAddress(8, validAddr.Hex()))
	require.False(t, svc.validateForwarderAddress(7, "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"))
}
