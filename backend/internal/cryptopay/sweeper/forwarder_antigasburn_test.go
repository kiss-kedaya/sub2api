package sweeper

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

type stubForwarderBalanceReader struct {
	balances []AddressBalance
}

func (s *stubForwarderBalanceReader) UnsweptBalances(context.Context, string) ([]AddressBalance, error) {
	return s.balances, nil
}

func TestForwarderHardOneUSDFoorBlocksSubOneUSDDustInPlanner(t *testing.T) {
	hub := common.HexToAddress("0x5B5EeCC35819521A34958c7E44f36430e86FF774")
	initHash := crypto.Keccak256Hash([]byte("anti-gas-burn-floor"))
	saltDust := forwarder.SaltFromIndex(10)
	addrDust := forwarder.PredictDepositAddress(hub, saltDust, initHash)
	saltOK := forwarder.SaltFromIndex(11)
	addrOK := forwarder.PredictDepositAddress(hub, saltOK, initHash)

	reader := &stubForwarderBalanceReader{
		balances: []AddressBalance{
			{Chain: "bsc", Address: addrDust.Hex(), DerivationIndex: 10, Token: "0x55d398326f99059ff775485246999027b3197955", Raw: big.NewInt(990_000), Decimals: 6}, // $0.99
			{Chain: "bsc", Address: addrOK.Hex(), DerivationIndex: 11, Token: "0x55d398326f99059ff775485246999027b3197955", Raw: big.NewInt(1_000_000), Decimals: 6}, // $1.00
		},
	}

	// Admin misconfigures MinPerAddress below $1 ($0.01): Mode 3 hard floor MUST still block $0.99!
	planner := NewPlanner(nil, reader, Config{
		GlobalThreshold:  0,
		MinPerAddress:    map[string]float64{"bsc": 0.01},
		GasTopUp:         map[string]float64{"bsc": 0.001},
		ForwarderEnabled: true,
	}, nil)
	planner.SetForwarder(&ForwarderRuntime{
		Enabled: true,
		Lookup: func(_ context.Context, index uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{
				Salt:         forwarder.SaltFromIndex(uint64(index)),
				Hub:          hub,
				InitCodeHash: initHash,
			}, nil
		},
	})

	plan, err := planner.BuildManualPlan(context.Background())
	require.NoError(t, err)
	require.Len(t, plan.Entries, 1)
	require.Equal(t, addrOK.Hex(), plan.Entries[0].Address)
	require.InDelta(t, 1.0, plan.Entries[0].AmountDecimal, 1e-6)
}

func TestForwarderAntiGasBurnProfitabilityEstimateCooldownAndDailyCap(t *testing.T) {
	hub := common.HexToAddress("0x5B5EeCC35819521A34958c7E44f36430e86FF774")
	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{56: {hub}})
	require.NoError(t, err)
	treasury := common.HexToAddress("0xf897D1a233B3854Cd1634aD2Bba9d9b0C0A452C2")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")
	initHash := crypto.Keccak256Hash([]byte("anti-gas-burn-exec"))
	salt := forwarder.SaltFromIndex(55)
	child := forwarder.PredictDepositAddress(hub, salt, initHash)

	var (
		mu          sync.Mutex
		estimateErr error
		gasPriceHex = "0x3b9aca00" // 1 gwei
		sentCount   int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		estErr := estimateErr
		gp := gasPriceHex
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		reply := func(res any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
		}
		fail := func(msg string) {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": msg}})
		}
		switch req.Method {
		case "eth_chainId":
			reply("0x38")
		case "eth_gasPrice":
			reply(gp)
		case "eth_maxPriorityFeePerGas":
			reply("0x3b9aca00")
		case "eth_getBlockByNumber":
			reply(map[string]any{"number": "0x200", "baseFeePerGas": gp})
		case "eth_estimateGas":
			if estErr != nil {
				fail(estErr.Error())
				return
			}
			reply("0x493e0") // 300,000 gas
		case "eth_getTransactionCount":
			reply("0x1")
		case "eth_getBalance":
			reply("0xde0b6b3a7640000") // 1 native coin
		case "eth_sendRawTransaction":
			mu.Lock()
			sentCount++
			mu.Unlock()
			reply("0x" + common.Bytes2Hex(crypto.Keccak256([]byte("tx"))))
		default:
			reply("0x0")
		}
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	rt := &ForwarderRuntime{
		Enabled:            true,
		Signer:             opSigner,
		Treasury:           treasury,
		Hubs:               map[string]common.Address{"bsc": hub},
		InitCodeHash:       initHash,
		MaxDailyTxPerChain: 2,
		Now:                func() time.Time { return now },
	}
	meta := &ForwarderMeta{Salt: salt, Hub: hub, InitCodeHash: initHash, Treasury: treasury}
	calldata, err := forwarder.EncodeSweepERC20(salt, token)
	require.NoError(t, err)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations:    map[string]uint64{"bsc": 1},
		MinPerAddress:    map[string]float64{"bsc": 1},
		GasTopUp:         map[string]float64{"bsc": 0.01},
		ForwarderEnabled: true,
		NativePriceUSD:   func(context.Context, string) (float64, error) { return 3000.0, nil },
	}, map[string]TokenSpec{
		tokenSpecKey("bsc", token.Hex()): {Contract: token.Hex(), Decimals: 6},
	}, nil, 0)
	exec.SetForwarder(rt)

	job := &sweepJob{
		ID:          1,
		Version:     1,
		Status:      "planned",
		Destination: treasury.Hex(),
		PlanEntry: PlanEntry{
			Chain:         "bsc",
			Address:       child.Hex(),
			Token:         token.Hex(),
			RawAmount:     big.NewInt(5_000_000), // $5.00
			AmountDecimal: 5.0,
			Decimals:      6,
			AddressKind:   forwarder.AddressKindCreate2Forwarder,
		},
	}

	// 1) eth_estimateGas revert MUST refuse BEFORE signing (0 broadcasts) AND enter cooldown.
	mu.Lock()
	estimateErr = errors.New("execution reverted: ZeroBalance")
	mu.Unlock()
	_, err = exec.prepareAndBroadcastForwarderSweep(context.Background(), pool, job, meta, opSigner.Address(), calldata)
	require.ErrorIs(t, err, errForwarderEstimateFailed)
	require.Equal(t, CategoryGas, FailureCategory(err))
	require.Equal(t, 0, sentCount)
	require.True(t, rt.inAddressCooldown("bsc", child.Hex()))

	// Advance clock past base cooldown (5m) -> exits cooldown cleanly.
	now = now.Add(6 * time.Minute)
	require.False(t, rt.inAddressCooldown("bsc", child.Hex()))

	// 2) Gas profitability gate: at 20 gwei * 375k gas = 0.0075 native * $3000 = $22.50 >> 25% of $5 ($1.25).
	//    MUST refuse BEFORE signing with errForwarderGasUnprofitable (0 broadcasts).
	mu.Lock()
	estimateErr = nil
	gasPriceHex = "0x4a817c800" // 20 gwei
	mu.Unlock()
	_, err = exec.prepareAndBroadcastForwarderSweep(context.Background(), pool, job, meta, opSigner.Address(), calldata)
	require.ErrorIs(t, err, errForwarderGasUnprofitable)
	require.Equal(t, CategoryGas, FailureCategory(err))
	require.Equal(t, 0, sentCount)

	// 3) Per-chain 24h daily cap circuit breaker: simulate 2 broadcasts -> 3rd deferred until 24h passes.
	rt.recordDailyBroadcast("bsc")
	rt.recordDailyBroadcast("bsc")
	require.True(t, rt.dailyCapReached("bsc"))
	_, err = exec.prepareAndBroadcastForwarderSweep(context.Background(), pool, job, meta, opSigner.Address(), calldata)
	require.ErrorIs(t, err, errForwarderDailyCapReached)
	require.Equal(t, CategoryGas, FailureCategory(err))
	require.Equal(t, 0, sentCount)

	// After 24h window rolls over, daily cap resets.
	now = now.Add(25 * time.Hour)
	require.False(t, rt.dailyCapReached("bsc"))
	_ = mock
}

func TestForwarderEstimateErrorPreservesTransientAndSanitizes(t *testing.T) {
	transientCause := &rpc.Failure{Kind: "http", HTTPStatus: 429, Host: "secret.rpc.example"}
	wrappedTransient := &forwarderEstimateError{cause: transientCause}
	require.ErrorIs(t, wrappedTransient, errForwarderEstimateFailed)
	require.True(t, rpc.IsTransient(wrappedTransient), "429 estimateGas error must preserve transient classification")
	require.NotContains(t, wrappedTransient.Error(), "secret.rpc.example")

	revertCause := &rpc.Failure{Kind: "rpc", RPCCode: 3, Reason: "execution reverted", Message: "secret node text"}
	wrappedRevert := &forwarderEstimateError{cause: revertCause}
	require.ErrorIs(t, wrappedRevert, errForwarderEstimateFailed)
	require.False(t, rpc.IsTransient(wrappedRevert), "execution reverted must stay non-transient")
	require.NotContains(t, wrappedRevert.Error(), "secret node text")
}

func TestForwarderCopyProtectionStatePreservesCooldownAndDailyCap(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	prev := &ForwarderRuntime{
		MaxDailyTxPerChain: 2,
		Now:                func() time.Time { return now },
	}
	prev.recordAddressFailure("bsc", "0x1111111111111111111111111111111111111111")
	prev.recordDailyBroadcast("bsc")
	prev.recordDailyBroadcast("bsc")
	require.True(t, prev.inAddressCooldown("bsc", "0x1111111111111111111111111111111111111111"))
	require.True(t, prev.dailyCapReached("bsc"))

	next := &ForwarderRuntime{
		MaxDailyTxPerChain: 2,
		Now:                func() time.Time { return now },
	}
	next.CopyProtectionStateFrom(prev)
	require.True(t, next.inAddressCooldown("bsc", "0x1111111111111111111111111111111111111111"))
	require.True(t, next.dailyCapReached("bsc"))
}

func TestPlannerMode3ForwarderBypassesGlobalThresholdWhileMode1RespectsIt(t *testing.T) {
	const (
		fwdAddr = "0x2222222222222222222222222222222222222222"
		eoaAddr = "0x1111111111111111111111111111111111111111"
		usdt    = "0x55d398326f99059ff775485246999027b3197955"
	)
	ten := new(big.Int).Mul(big.NewInt(10), new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	reader := &staticPlannerReader{
		balances: []AddressBalance{
			{Chain: "bsc", Address: fwdAddr, DerivationIndex: 5945, Token: usdt, Raw: ten, Decimals: 18},
			{Chain: "bsc", Address: eoaAddr, DerivationIndex: 10, Token: usdt, Raw: ten, Decimals: 18},
		},
	}
	p := NewPlanner(nil, reader, Config{
		GlobalThreshold:  1000,
		MinPerAddress:    map[string]float64{"bsc": 0.1},
		GasTopUp:         map[string]float64{"bsc": 0.0001},
		ForwarderEnabled: true,
	}, nil)
	p.SetForwarder(&ForwarderRuntime{
		Enabled: true,
		Lookup: func(_ context.Context, _ uint32, address string) (string, *ForwarderMeta, error) {
			if strings.EqualFold(address, fwdAddr) {
				return "create2_forwarder", &ForwarderMeta{}, nil
			}
			return "hd_eoa", nil, nil
		},
	})
	plan, err := p.BuildPlan(context.Background())
	require.NoError(t, err)
	require.Len(t, plan.Entries, 1, "Mode 3 >= $1 entry must survive even when total < GlobalThreshold, while Mode 1 waits")
	require.Equal(t, fwdAddr, plan.Entries[0].Address)
	require.Equal(t, "create2_forwarder", plan.Entries[0].AddressKind)
}
