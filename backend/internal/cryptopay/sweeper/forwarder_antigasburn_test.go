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
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/nativeprice"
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

func TestMode3GasProfitabilityAcrossAllEVMChains(t *testing.T) {
	hub := common.HexToAddress("0x5B5EeCC35819521A34958c7E44f36430e86FF774")
	initHash := crypto.Keccak256Hash([]byte("cp1-multichain-forwarder"))
	salt := forwarder.SaltFromIndex(77)
	child := forwarder.PredictDepositAddress(hub, salt, initHash)
	usdt := "0xb8ce59fc3717ada4c02eadf9682a9e934f625ebb"

	newGasPool := func(t *testing.T, gasPriceHex string) *rpc.Pool {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			reply := func(res any) {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
			}
			switch req.Method {
			case "eth_gasPrice":
				reply(gasPriceHex)
			case "eth_estimateGas":
				reply("0x493e0") // 300,000
			default:
				reply("0x1")
			}
		}))
		t.Cleanup(srv.Close)
		return rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	}

	lookupForwarder := &ForwarderRuntime{
		Enabled: true,
		Lookup: func(_ context.Context, index uint32, _ string) (string, *ForwarderMeta, error) {
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{
				Salt:         forwarder.SaltFromIndex(uint64(index)),
				Hub:          hub,
				InitCodeHash: initHash,
			}, nil
		},
	}

	t.Run("plasma $6000 and xlayer Mode 3 sweeps succeed with ErrNoMarketForChain while enforcing gas budget cap", func(t *testing.T) {
		for _, tc := range []struct {
			chain  string
			amount int64 // 6-decimal USDT
		}{
			{chain: "plasma", amount: 6_000_000_000}, // $6,000
			{chain: "xlayer", amount: 50_000_000},    // $50
		} {
			t.Run(tc.chain, func(t *testing.T) {
				normalPool := newGasPool(t, "0x3b9aca00") // 1 gwei -> 375k * 1e9 = 0.000375 native <= default cap
				reader := &stubForwarderBalanceReader{
					balances: []AddressBalance{{
						Chain: tc.chain, Address: child.Hex(), DerivationIndex: 77,
						Token: usdt, Raw: big.NewInt(tc.amount), Decimals: 6,
					}},
				}
				p := NewPlanner(nil, reader, Config{
					GlobalThreshold:  10000,
					MinPerAddress:    map[string]float64{tc.chain: 1},
					ForwarderEnabled: true,
					NativePriceUSD: func(_ context.Context, ch string) (float64, error) {
						return 0, nativeprice.ErrNoMarketForChain
					},
				}, map[string]*rpc.Pool{tc.chain: normalPool})
				p.SetForwarder(lookupForwarder)

				plan, err := p.BuildPlan(context.Background())
				require.NoError(t, err)
				require.Len(t, plan.Entries, 1, "%s Mode 3 stablecoin sweep must plan even without Binance ticker", tc.chain)
				require.Equal(t, tc.chain, plan.Entries[0].Chain)

				// Executor profitability check also passes for ErrNoMarketForChain on plasma/xlayer.
				exec := NewExecutor(nil, nil, lockedWalletPanicStub{}, Config{
					ForwarderEnabled: true,
					NativePriceUSD: func(context.Context, string) (float64, error) {
						return 0, nativeprice.ErrNoMarketForChain
					},
				}, nil, nil, 0)
				feeWei := forwarderBufferedFeeEstimate(tc.chain, big.NewInt(1_000_000_000))
				require.NoError(t, exec.checkForwarderGasProfitability(context.Background(), tc.chain, feeWei, float64(tc.amount)/1e6))

				// Huge gas price exceeding ForwarderEffectiveGasBudget MUST still be rejected!
				extremePool := newGasPool(t, "0x746a528800") // 500 gwei -> 0.1875 native > max cap (0.1 XPL / 0.05 OKB)
				pHighGas := NewPlanner(nil, reader, Config{
					GlobalThreshold:  0,
					MinPerAddress:    map[string]float64{tc.chain: 1},
					ForwarderEnabled: true,
					NativePriceUSD: func(context.Context, string) (float64, error) {
						return 0, nativeprice.ErrNoMarketForChain
					},
				}, map[string]*rpc.Pool{tc.chain: extremePool})
				pHighGas.SetForwarder(lookupForwarder)

				blockedPlan, err := pHighGas.BuildPlan(context.Background())
				require.NoError(t, err)
				require.Empty(t, blockedPlan.Entries, "%s sweep exceeding ForwarderEffectiveGasBudget must be rejected", tc.chain)

				// Hypothetical native balance on plasma/xlayer still fails closed (never valued at $1).
				nativeReader := &stubForwarderBalanceReader{
					balances: []AddressBalance{{
						Chain: tc.chain, Address: child.Hex(), DerivationIndex: 77,
						Token: "native", Raw: new(big.Int).Mul(big.NewInt(100), big.NewInt(1e18)), Decimals: 18,
					}},
				}
				pNative := NewPlanner(nil, nativeReader, Config{
					GlobalThreshold:  0,
					MinPerAddress:    map[string]float64{tc.chain: 1},
					ForwarderEnabled: true,
					NativePriceUSD: func(context.Context, string) (float64, error) {
						return 0, nativeprice.ErrNoMarketForChain
					},
				}, map[string]*rpc.Pool{tc.chain: normalPool})
				pNative.SetForwarder(lookupForwarder)
				nativePlan, err := pNative.BuildPlan(context.Background())
				require.NoError(t, err)
				require.Empty(t, nativePlan.Entries, "%s native balance without USD market must stay fail-closed", tc.chain)
			})
		}
	})

	t.Run("polygon arbitrum base succeed with live quotes and fail closed on transient ErrUnavailable", func(t *testing.T) {
		prices := map[string]float64{
			"ethereum": 3000.0,
			"bsc":      600.0,
			"polygon":  0.45,
			"arbitrum": 3000.0,
			"base":     3000.0,
		}
		for chain, price := range prices {
			t.Run(chain, func(t *testing.T) {
				pool := newGasPool(t, "0x3b9aca00") // 1 gwei
				reader := &stubForwarderBalanceReader{
					balances: []AddressBalance{{
						Chain: chain, Address: child.Hex(), DerivationIndex: 77,
						Token: usdt, Raw: big.NewInt(100_000_000), Decimals: 6, // $100
					}},
				}
				pOK := NewPlanner(nil, reader, Config{
					GlobalThreshold:  0,
					MinPerAddress:    map[string]float64{chain: 1},
					ForwarderEnabled: true,
					NativePriceUSD: func(_ context.Context, ch string) (float64, error) {
						require.Equal(t, chain, ch)
						return price, nil
					},
				}, map[string]*rpc.Pool{chain: pool})
				pOK.SetForwarder(lookupForwarder)
				planOK, err := pOK.BuildPlan(context.Background())
				require.NoError(t, err)
				require.Len(t, planOK.Entries, 1, "%s should plan with live quote", chain)

				// Transient ErrUnavailable MUST fail closed in both Planner and Executor!
				pFail := NewPlanner(nil, reader, Config{
					GlobalThreshold:  0,
					MinPerAddress:    map[string]float64{chain: 1},
					ForwarderEnabled: true,
					NativePriceUSD: func(context.Context, string) (float64, error) {
						return 0, nativeprice.ErrUnavailable
					},
				}, map[string]*rpc.Pool{chain: pool})
				pFail.SetForwarder(lookupForwarder)
				planFail, err := pFail.BuildPlan(context.Background())
				require.NoError(t, err)
				require.Empty(t, planFail.Entries, "%s must fail closed on ErrUnavailable", chain)

				execFail := NewExecutor(nil, nil, lockedWalletPanicStub{}, Config{
					ForwarderEnabled: true,
					NativePriceUSD: func(context.Context, string) (float64, error) {
						return 0, nativeprice.ErrUnavailable
					},
				}, nil, nil, 0)
				feeWei := forwarderBufferedFeeEstimate(chain, big.NewInt(1_000_000_000))
				require.ErrorIs(t, execFail.checkForwarderGasProfitability(context.Background(), chain, feeWei, 100), errForwarderGasUnprofitable)

				// Even ErrNoMarketForChain on a priced chain MUST still fail closed!
				execNoMarket := NewExecutor(nil, nil, lockedWalletPanicStub{}, Config{
					ForwarderEnabled: true,
					NativePriceUSD: func(context.Context, string) (float64, error) {
						return 0, nativeprice.ErrNoMarketForChain
					},
				}, nil, nil, 0)
				require.ErrorIs(t, execNoMarket.checkForwarderGasProfitability(context.Background(), chain, feeWei, 100), errForwarderGasUnprofitable)
			})
		}
	})
}
