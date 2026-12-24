package sweeper

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

type dualHubMockRPC struct {
	mu              sync.Mutex
	hubV1           common.Address
	treasuryV1      common.Address
	initHashV1      common.Hash
	childV1         common.Address
	hubV2           common.Address
	treasuryV2      common.Address
	initHashV2      common.Hash
	implV2          common.Address
	pendingTreasV2  common.Address
	childV2         common.Address
	operator        common.Address
	token           common.Address
	balancesByAddr  map[string]*big.Int
	operatorNative  *big.Int
	gasPriceHex     string
	estimateErrHub  common.Address // optional hub address to fail eth_estimateGas on
	nonce           uint64
	sentTxs         []*types.Transaction
	receiptByTxHash map[string]map[string]any
}

func (m *dualHubMockRPC) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		res, rpcErr := m.handle(req.Method, req.Params)
		w.Header().Set("Content-Type", "application/json")
		if rpcErr != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32000, "message": rpcErr.Error()},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func padWordUint64(v uint64) string {
	var w [32]byte
	binary.BigEndian.PutUint64(w[24:], v)
	return "0x" + hex.EncodeToString(w[:])
}

func (m *dualHubMockRPC) handle(method string, params []json.RawMessage) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	blockHash := "0x" + strings.Repeat("ef", 32)
	gp := m.gasPriceHex
	if gp == "" {
		gp = "0x3b9aca00" // 1 gwei
	}
	switch method {
	case "eth_chainId":
		return "0x38", nil // BSC 56
	case "eth_blockNumber":
		return "0x200", nil
	case "eth_getBlockByNumber":
		var tag string
		_ = json.Unmarshal(params[0], &tag)
		if tag == "finalized" || tag == "safe" {
			return map[string]any{"number": "0x200", "hash": blockHash, "baseFeePerGas": gp}, nil
		}
		return map[string]any{"number": tag, "hash": blockHash, "baseFeePerGas": gp}, nil
	case "eth_gasPrice":
		return gp, nil
	case "eth_maxPriorityFeePerGas":
		return "0x3b9aca00", nil
	case "eth_getCode":
		return "0x6080604052", nil
	case "eth_estimateGas":
		var callObj struct {
			To string `json:"to"`
		}
		_ = json.Unmarshal(params[0], &callObj)
		if m.estimateErrHub != (common.Address{}) && strings.EqualFold(callObj.To, m.estimateErrHub.Hex()) {
			return nil, errors.New("execution reverted")
		}
		return "0x30d40", nil // 200,000 gas
	case "eth_getBalance":
		var addr string
		_ = json.Unmarshal(params[0], &addr)
		if strings.EqualFold(addr, m.operator.Hex()) {
			return "0x" + m.operatorNative.Text(16), nil
		}
		return "0x0", nil
	case "eth_getTransactionCount":
		return fmt.Sprintf("0x%x", m.nonce), nil
	case "eth_getTransactionByHash":
		return map[string]any{"hash": "0x1234"}, nil
	case "eth_call":
		var callObj struct {
			To   string `json:"to"`
			Data string `json:"data"`
		}
		_ = json.Unmarshal(params[0], &callObj)
		dataHex := strings.TrimPrefix(strings.ToLower(callObj.Data), "0x")
		if strings.HasPrefix(dataHex, "70a08231") && len(dataHex) >= 72 {
			addr := common.HexToAddress("0x" + dataHex[32:72])
			bal := m.balancesByAddr[strings.ToLower(addr.Hex())]
			if bal == nil {
				bal = big.NewInt(0)
			}
			return padWordUint(bal), nil
		}
		if len(dataHex) < 8 {
			return nil, errors.New("short call")
		}
		target := common.HexToAddress(callObj.To)
		var treasury common.Address
		var initHash common.Hash
		isV2 := false
		switch target {
		case m.hubV1:
			treasury = m.treasuryV1
			initHash = m.initHashV1
		case m.hubV2:
			treasury = m.treasuryV2
			initHash = m.initHashV2
			isV2 = true
		default:
			return nil, fmt.Errorf("unknown hub %s", target.Hex())
		}
		switch dataHex[:8] {
		case hex.EncodeToString(forwarder.SelectorTreasury[:]):
			return padWordAddr(treasury), nil
		case hex.EncodeToString(forwarder.SelectorFactory[:]):
			return padWordAddr(target), nil
		case hex.EncodeToString(forwarder.SelectorPaused[:]):
			return padWordUint(big.NewInt(0)), nil
		case hex.EncodeToString(forwarder.SelectorIsOperator[:]):
			return padWordUint(big.NewInt(1)), nil
		case hex.EncodeToString(forwarder.SelectorEnforceTokenAllowlist[:]):
			return padWordUint(big.NewInt(1)), nil
		case hex.EncodeToString(forwarder.SelectorInitCodeHash[:]):
			return initHash.Hex(), nil
		case hex.EncodeToString(forwarder.SelectorPredictDepositAddress[:]):
			saltBytes, _ := hex.DecodeString(dataHex[8:72])
			return padWordAddr(forwarder.PredictDepositAddress(target, common.BytesToHash(saltBytes), initHash)), nil
		case hex.EncodeToString(forwarder.SelectorHubVersion[:]):
			if !isV2 {
				// Standard v1 hub reverts on hubVersion().
				return nil, errors.New("execution reverted")
			}
			return padWordUint64(2), nil
		case hex.EncodeToString(forwarder.SelectorImplementation[:]):
			return padWordAddr(m.implV2), nil
		case hex.EncodeToString(forwarder.SelectorGovernanceDelay[:]):
			return padWordUint64(86400), nil
		case hex.EncodeToString(forwarder.SelectorPendingTreasury[:]):
			return padWordAddr(m.pendingTreasV2), nil
		case hex.EncodeToString(forwarder.SelectorTreasuryEffectiveAt[:]):
			if m.pendingTreasV2 != (common.Address{}) {
				return padWordUint64(1800000000), nil
			}
			return padWordUint64(0), nil
		case hex.EncodeToString(forwarder.SelectorPendingImplementation[:]):
			return padWordAddr(common.Address{}), nil
		case hex.EncodeToString(forwarder.SelectorUpgradeEffectiveAt[:]):
			return padWordUint64(0), nil
		case hex.EncodeToString(forwarder.SelectorGovernanceDelayPending[:]):
			return padWordUint64(0), nil
		case hex.EncodeToString(forwarder.SelectorPendingGovernanceDelay[:]):
			return padWordUint64(0), nil
		case hex.EncodeToString(forwarder.SelectorGovernanceDelayEffectiveAt[:]):
			return padWordUint64(0), nil
		case hex.EncodeToString(forwarder.SelectorPendingOwner[:]):
			return padWordAddr(common.Address{}), nil
		case hex.EncodeToString(forwarder.SelectorOwnershipEffectiveAt[:]):
			return padWordUint64(0), nil
		default:
			return nil, fmt.Errorf("unexpected eth_call selector %s", dataHex[:8])
		}
	case "eth_sendRawTransaction":
		var raw string
		_ = json.Unmarshal(params[0], &raw)
		rawBytes, _ := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
		var tx types.Transaction
		if err := tx.UnmarshalBinary(rawBytes); err != nil {
			return nil, err
		}
		m.sentTxs = append(m.sentTxs, &tx)
		m.nonce++

		// Emit realistic ERC-20 Transfer(child -> hub's treasury) receipt log.
		var child, treasury common.Address
		switch *tx.To() {
		case m.hubV1:
			child, treasury = m.childV1, m.treasuryV1
		case m.hubV2:
			child, treasury = m.childV2, m.treasuryV2
		}
		amt := m.balancesByAddr[strings.ToLower(child.Hex())]
		if amt == nil {
			amt = big.NewInt(0)
		}
		if m.receiptByTxHash == nil {
			m.receiptByTxHash = map[string]map[string]any{}
		}
		txHash := strings.ToLower(tx.Hash().Hex())
		m.receiptByTxHash[txHash] = map[string]any{
			"transactionHash": tx.Hash().Hex(),
			"status":          "0x1",
			"blockNumber":     "0x100",
			"blockHash":       blockHash,
			"logs": []map[string]any{{
				"address": m.token.Hex(),
				"topics": []string{
					forwarder.TopicERC20Transfer.Hex(),
					padWordAddr(child),
					padWordAddr(treasury),
				},
				"data":    padWordUint(amt),
				"removed": false,
			}},
		}
		return tx.Hash().Hex(), nil
	case "eth_getTransactionReceipt":
		var hash string
		_ = json.Unmarshal(params[0], &hash)
		if rec, ok := m.receiptByTxHash[strings.ToLower(hash)]; ok {
			return rec, nil
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("unexpected method %s", method)
	}
}

func TestDualHubRetiredV1AndActiveV2AutoSweepAndUniformAntiGasBurnGuards(t *testing.T) {
	hubV1 := common.HexToAddress("0x1111111111111111111111111111111111111111")
	treasuryV1 := common.HexToAddress("0x2222222222222222222222222222222222222222")
	initHashV1 := crypto.Keccak256Hash([]byte("kedaya-dual-v1"))

	hubV2 := common.HexToAddress("0x3333333333333333333333333333333333333333")
	treasuryV2 := common.HexToAddress("0x4444444444444444444444444444444444444444")
	initHashV2 := crypto.Keccak256Hash([]byte("kedaya-dual-v2"))
	implV2 := common.HexToAddress("0x5555555555555555555555555555555555555555")
	pendingTreasV2 := common.HexToAddress("0x6666666666666666666666666666666666666666")
	token := common.HexToAddress("0x55d398326f99059ff775485246999027b3197955")

	const (
		idxV1     uint32 = 101
		idxV2     uint32 = 201
		idxDustV1 uint32 = 102
		idxDustV2 uint32 = 202
	)
	saltV1 := forwarder.SaltFromIndex(uint64(idxV1))
	childV1 := forwarder.PredictDepositAddress(hubV1, saltV1, initHashV1)
	saltV2 := forwarder.SaltFromIndex(uint64(idxV2))
	childV2 := forwarder.PredictDepositAddress(hubV2, saltV2, initHashV2)
	saltDustV1 := forwarder.SaltFromIndex(uint64(idxDustV1))
	childDustV1 := forwarder.PredictDepositAddress(hubV1, saltDustV1, initHashV1)
	saltDustV2 := forwarder.SaltFromIndex(uint64(idxDustV2))
	childDustV2 := forwarder.PredictDepositAddress(hubV2, saltDustV2, initHashV2)

	opSigner, err := forwarder.NewOperatorSignerFromHex(fwdTestOperatorKey, map[int64][]common.Address{
		56: {hubV2, hubV1},
	})
	require.NoError(t, err)
	defer opSigner.Close()

	unit18 := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	amt15 := new(big.Int).Mul(big.NewInt(15), unit18)
	amt20 := new(big.Int).Mul(big.NewInt(20), unit18)
	amtHalf := new(big.Int).Div(unit18, big.NewInt(2)) // $0.50 dust

	rpcMock := &dualHubMockRPC{
		hubV1:          hubV1,
		treasuryV1:     treasuryV1,
		initHashV1:     initHashV1,
		childV1:        childV1,
		hubV2:          hubV2,
		treasuryV2:     treasuryV2,
		initHashV2:     initHashV2,
		implV2:         implV2,
		pendingTreasV2: pendingTreasV2, // pending timelock on v2 MUST NOT break active sweeps!
		childV2:        childV2,
		operator:       opSigner.Address(),
		token:          token,
		balancesByAddr: map[string]*big.Int{
			strings.ToLower(childV1.Hex()):     amt15,
			strings.ToLower(childV2.Hex()):     amt20,
			strings.ToLower(childDustV1.Hex()): amtHalf,
			strings.ToLower(childDustV2.Hex()): amtHalf,
		},
		operatorNative: new(big.Int).Mul(big.NewInt(5), unit18),
		nonce:          10,
	}
	srv := rpcMock.server(t)
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client()).WithChainID(56)

	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	lookup := func(_ context.Context, idx uint32, _ string) (string, *ForwarderMeta, error) {
		switch idx {
		case idxV1:
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: saltV1, Hub: hubV1, InitCodeHash: initHashV1}, nil
		case idxV2:
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: saltV2, Hub: hubV2, InitCodeHash: initHashV2}, nil
		case idxDustV1:
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: saltDustV1, Hub: hubV1, InitCodeHash: initHashV1}, nil
		case idxDustV2:
			return forwarder.AddressKindCreate2Forwarder, &ForwarderMeta{Salt: saltDustV2, Hub: hubV2, InitCodeHash: initHashV2}, nil
		default:
			return forwarder.AddressKindHDEOA, nil, nil
		}
	}

	rt := &ForwarderRuntime{
		Enabled:      true,
		Signer:       opSigner,
		Treasury:     treasuryV2,
		Hubs:         map[string]common.Address{"bsc": hubV2},
		InitCodeHash: initHashV2,
		RetiredHubs: []ForwarderHubSpec{{
			Treasury:     treasuryV1,
			Hubs:         map[string]common.Address{"bsc": hubV1},
			InitCodeHash: initHashV1,
		}},
		Lookup:             lookup,
		MaxDailyTxPerChain: 2,
		Now:                func() time.Time { return now },
	}
	priceFn := func(_ context.Context, _ string) (float64, error) {
		return 600.0, nil // BNB = $600
	}

	// 1. Planner enforces hard $1.00 anti-gas-burn floor uniformly on BOTH retired v1 and active v2,
	//    while planning both $15 v1 and $20 v2 deposits.
	reader := &stubForwarderBalanceReader{
		balances: []AddressBalance{
			{Chain: "bsc", Address: childDustV1.Hex(), DerivationIndex: idxDustV1, Token: strings.ToLower(token.Hex()), Raw: amtHalf, Decimals: 18},
			{Chain: "bsc", Address: childDustV2.Hex(), DerivationIndex: idxDustV2, Token: strings.ToLower(token.Hex()), Raw: amtHalf, Decimals: 18},
			{Chain: "bsc", Address: childV1.Hex(), DerivationIndex: idxV1, Token: strings.ToLower(token.Hex()), Raw: amt15, Decimals: 18},
			{Chain: "bsc", Address: childV2.Hex(), DerivationIndex: idxV2, Token: strings.ToLower(token.Hex()), Raw: amt20, Decimals: 18},
		},
	}
	planner := NewPlanner(nil, reader, Config{
		GlobalThreshold:  0,
		MinPerAddress:    map[string]float64{"bsc": 0.05}, // misconfigured below $1; hard floor still wins
		GasTopUp:         map[string]float64{"bsc": 0.01},
		ForwarderEnabled: true,
	}, nil)
	planner.SetForwarder(rt)

	plan, err := planner.BuildManualPlan(t.Context())
	require.NoError(t, err)
	require.Len(t, plan.Entries, 2, "only $15 v1 and $20 v2 should pass $1 hard floor; both $0.50 dusts must be blocked")

	// 2. Executor sweeps BOTH retired v1 (v1 hub reverts on hubVersion()) AND active v2
	//    (v2 hub reports hubVersion=2 with pending timelock) without touching Shamir Share B!
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	tokens := map[string]TokenSpec{
		tokenSpecKey("bsc", strings.ToLower(token.Hex())): {Contract: strings.ToLower(token.Hex()), Decimals: 18},
	}
	exec := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, lockedWalletPanicStub{}, Config{
		Confirmations:    map[string]uint64{"bsc": 3},
		MinPerAddress:    map[string]float64{"bsc": 1.0},
		GasTopUp:         map[string]float64{"bsc": 0.01},
		ForwarderEnabled: true,
		NativePriceUSD:   priceFn,
	}, tokens, nil, 0)
	exec.SetForwarder(rt)
	exec.store = db

	expectSweepDB := func(jobID int64, prevMaxNonce any) {
		mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(jobID))
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(prevMaxNonce))
		mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	}

	// First sweep hydrates pending nonces once.
	mock.ExpectQuery(`INSERT INTO sweep_records`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(701)))
	mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`SELECT sweep_nonce, COALESCE\(sweep_raw_tx, ''\)`).WillReturnRows(sqlmock.NewRows([]string{"sweep_nonce", "sweep_raw_tx"}))
	mock.ExpectQuery(`SELECT MAX\(sweep_nonce::bigint\)`).WillReturnRows(sqlmock.NewRows([]string{"max"}).AddRow(nil))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	resV1, err := exec.sweepOne(t.Context(), PlanEntry{
		Chain: "bsc", Address: childV1.Hex(), DerivationIndex: idxV1,
		Token: strings.ToLower(token.Hex()), RawAmount: amt15, AmountDecimal: 15, Decimals: 18,
	}, false)
	require.NoError(t, err)
	require.Equal(t, "swept", resV1.Status, "retired Mode 3 v1 child must auto-sweep cleanly to hubV1/treasuryV1")

	expectSweepDB(702, int64(10))
	resV2, err := exec.sweepOne(t.Context(), PlanEntry{
		Chain: "bsc", Address: childV2.Hex(), DerivationIndex: idxV2,
		Token: strings.ToLower(token.Hex()), RawAmount: amt20, AmountDecimal: 20, Decimals: 18,
	}, false)
	require.NoError(t, err)
	require.Equal(t, "swept", resV2.Status, "active Mode 3 v2 child must auto-sweep cleanly to hubV2/treasuryV2 even with pending timelock")

	require.Len(t, rpcMock.sentTxs, 2)
	require.Equal(t, hubV1, *rpcMock.sentTxs[0].To())
	require.Equal(t, hubV2, *rpcMock.sentTxs[1].To())

	// 3. Anti-gas-burn 24h daily cap (MaxDailyTxPerChain=2) now blocks BOTH retired v1 and active v2 uniformly!
	for _, tc := range []struct {
		name  string
		child common.Address
		idx   uint32
		salt  common.Hash
		hub   common.Address
		initH common.Hash
		treas common.Address
	}{
		{"retired v1 daily cap", childV1, idxV1, saltV1, hubV1, initHashV1, treasuryV1},
		{"active v2 daily cap", childV2, idxV2, saltV2, hubV2, initHashV2, treasuryV2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cd, encErr := forwarder.EncodeSweepERC20(tc.salt, token)
			require.NoError(t, encErr)
			job := &sweepJob{
				PlanEntry: PlanEntry{Chain: "bsc", Address: tc.child.Hex(), DerivationIndex: tc.idx, Token: strings.ToLower(token.Hex()), RawAmount: amt15, AmountDecimal: 15, Decimals: 18},
				ID:        801, Version: 1, Status: "planned", Destination: tc.treas.Hex(), Confirmations: 3,
			}
			_, prepErr := exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job, &ForwarderMeta{
				Salt: tc.salt, Hub: tc.hub, InitCodeHash: tc.initH, Treasury: tc.treas,
			}, opSigner.Address(), cd)
			require.ErrorIs(t, prepErr, errForwarderDailyCapReached)
		})
	}

	// 4. Advance clock past 24h window and verify eth_estimateGas failure -> cooldown AND 25% profitability cap
	//    apply uniformly to BOTH retired v1 and active v2 hubs!
	now = now.Add(25 * time.Hour)
	for _, tc := range []struct {
		name  string
		child common.Address
		idx   uint32
		salt  common.Hash
		hub   common.Address
		initH common.Hash
		treas common.Address
	}{
		{"retired v1 guards", childV1, idxV1, saltV1, hubV1, initHashV1, treasuryV1},
		{"active v2 guards", childV2, idxV2, saltV2, hubV2, initHashV2, treasuryV2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cd, encErr := forwarder.EncodeSweepERC20(tc.salt, token)
			require.NoError(t, encErr)
			meta := &ForwarderMeta{Salt: tc.salt, Hub: tc.hub, InitCodeHash: tc.initH, Treasury: tc.treas}
			job := &sweepJob{
				PlanEntry: PlanEntry{Chain: "bsc", Address: tc.child.Hex(), DerivationIndex: tc.idx, Token: strings.ToLower(token.Hex()), RawAmount: amt15, AmountDecimal: 15, Decimals: 18},
				ID:        901, Version: 1, Status: "planned", Destination: tc.treas.Hex(), Confirmations: 3,
			}

			// 4a. eth_estimateGas revert -> refuses before signing and engages cooldown!
			rpcMock.mu.Lock()
			rpcMock.estimateErrHub = tc.hub
			rpcMock.gasPriceHex = "0x3b9aca00"
			rpcMock.mu.Unlock()
			_, prepErr := exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job, meta, opSigner.Address(), cd)
			require.Error(t, prepErr)
			require.ErrorIs(t, prepErr, errForwarderEstimateFailed)
			require.True(t, rt.inAddressCooldown("bsc", tc.child.Hex()), "failed estimateGas must engage per-address cooldown")

			// 4b. Advance past cooldown, simulate gas spike (30 gwei -> 250k * 30 gwei = 0.0075 BNB = $4.50 > 25% of $15 [$3.75], while staying under hard 0.04 BNB budget).
			now = now.Add(10 * time.Minute)
			require.False(t, rt.inAddressCooldown("bsc", tc.child.Hex()))
			rpcMock.mu.Lock()
			rpcMock.estimateErrHub = common.Address{}
			rpcMock.gasPriceHex = "0x6fc23ac00" // 30 gwei
			rpcMock.mu.Unlock()
			_, prepErr = exec.prepareAndBroadcastForwarderSweep(t.Context(), pool, job, meta, opSigner.Address(), cd)
			require.ErrorIs(t, prepErr, errForwarderGasUnprofitable)
		})
	}

	require.NoError(t, mock.ExpectationsWereMet())
}
