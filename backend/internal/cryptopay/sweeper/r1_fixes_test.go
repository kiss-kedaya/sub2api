package sweeper

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

func newTestLocalChain() *localChain {
	child, _ := crypto.HexToECDSA(strings.Repeat("0", 63) + "1")
	hot, _ := crypto.HexToECDSA(strings.Repeat("0", 63) + "2")
	return &localChain{
		child: child, hot: hot,
		address:     crypto.PubkeyToAddress(child.PublicKey).Hex(),
		payer:       crypto.PubkeyToAddress(hot.PublicKey).Hex(),
		live:        15_000_000,
		native:      1_000_000_000_000_000,
		payerNative: 1_000_000_000_000_000,
		mined:       true,
		head:        103,
		status:      "0x1",
		canonical:   testBlockHash,
		txs:         map[string]bool{},
		chainID:     "0x38",
	}
}

func TestBlockIsFinalFallsBackToSafeOnNonBSC(t *testing.T) {
	var finalizedHeight, safeHeight atomic.Uint64
	finalizedHeight.Store(90)
	safeHeight.Store(105)

	var chainIDHex atomic.Value
	chainIDHex.Store("0x1") // ethereum

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var res any
		switch req.Method {
		case "eth_chainId":
			idStr, _ := chainIDHex.Load().(string)
			res = idStr
		case "eth_getBlockByNumber":
			var tag string
			_ = json.Unmarshal(req.Params[0], &tag)
			h := uint64(110)
			switch tag {
			case "finalized":
				h = finalizedHeight.Load()
			case "safe":
				h = safeHeight.Load()
			}
			res = map[string]any{"number": fmt.Sprintf("0x%x", h), "hash": testBlockHash}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	// Ethereum: finalized (90) < block (100), falls back to safe (105) >= 100 => final!
	res := blockIsFinal(t.Context(), pool, "ethereum", 100)
	require.True(t, res.Available)
	require.True(t, res.Final)
	require.Equal(t, "safe", res.Tag)
	require.Equal(t, uint64(105), res.Height)

	// Ethereum: safe (95) < block (100) => pending with safe tag.
	safeHeight.Store(95)
	res = blockIsFinal(t.Context(), pool, "ethereum", 100)
	require.True(t, res.Available)
	require.False(t, res.Final)
	require.Equal(t, "safe", res.Tag)
	require.Equal(t, uint64(95), res.Height)

	// BSC: only uses "finalized" tag; never falls back to "safe".
	chainIDHex.Store("0x38")
	safeHeight.Store(120)
	res = blockIsFinal(t.Context(), pool, "bsc", 100)
	require.True(t, res.Available)
	require.False(t, res.Final)
	require.Equal(t, "finalized", res.Tag)
	require.Equal(t, uint64(90), res.Height)
}

func TestExecutorRunCachesForChainPerRun(t *testing.T) {
	c := newTestLocalChain()
	c.mined = true
	c.head = 105
	var chainIDCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		var raw json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&raw)
		_ = json.Unmarshal(raw, &req)
		if req.Method == "eth_chainId" {
			chainIDCalls.Add(1)
		}
		r.Body = nopReadCloser(raw)
		c.serve(w, r)
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	cfg := Config{
		Confirmations:   map[string]uint64{"bsc": 2},
		MinPerAddress:   map[string]float64{"bsc": 1},
		GlobalThreshold: 1,
		GasTopUp:        map[string]float64{"bsc": 0.002},
		HotWalletEVM:    testDestination,
	}
	token2 := "0x3333333333333333333333333333333333333333"
	e := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, &fixtureWallet{chain: c}, cfg,
		map[string]TokenSpec{
			"bsc|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6},
			"bsc|" + strings.ToLower(token2):    {Contract: token2, Decimals: 6},
		},
		&fakeReader{}, 0)

	// Run two unfinished already-gas-confirmed jobs on bsc in one Executor.Run.
	// pool.ForChain during verifiedPool should happen only ONCE for bsc.
	raw1 := c.signed(EVMSignRequest{Kind: "sweep", ChainID: 56, Token: testToken, To: testDestination, Amount: "10000000", Nonce: 3, GasPrice: "5000000000", GasLimit: transferGasLimit})
	hash1 := rawHash(raw1)
	raw2 := c.signed(EVMSignRequest{Kind: "sweep", ChainID: 56, Token: token2, To: testDestination, Amount: "10000000", Nonce: 4, GasPrice: "5000000000", GasLimit: transferGasLimit})
	hash2 := rawHash(raw2)
	c.txs[hash1] = true
	c.txs[hash2] = true

	j1 := &sweepJob{ID: 1, Version: 1, Revision: 1, Destination: testDestination, Status: "sweep_pending", Confirmations: 2, GasConfirmed: true, SweepNonce: "3", SweepRaw: raw1, SweepHash: hash1, PlanEntry: PlanEntry{Chain: "bsc", Address: c.address, DerivationIndex: 0, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6}}
	j2 := &sweepJob{ID: 2, Version: 1, Revision: 1, Destination: testDestination, Status: "sweep_pending", Confirmations: 2, GasConfirmed: true, SweepNonce: "4", SweepRaw: raw2, SweepHash: hash2, PlanEntry: PlanEntry{Chain: "bsc", Address: c.address, DerivationIndex: 0, Token: token2, RawAmount: big.NewInt(10_000_000), Decimals: 6}}
	expectRunStart(m, j1, j2)
	expectWriteID(m, 1, "swept", nil, nil)
	expectWriteID(m, 2, "swept", nil, nil)
	expectUnlock(m)

	summary, err := e.Run(t.Context(), false)
	require.NoError(t, err)
	require.Equal(t, 2, summary.Swept)
	require.Equal(t, int32(1), chainIDCalls.Load(), "Executor.Run must cache verified ForChain pool per chain per run")
	require.NoError(t, m.ExpectationsWereMet())
}

func TestEstimateSweepGasLimitAndOPStackL1Budgets(t *testing.T) {
	var estResult atomic.Value
	var estFail atomic.Bool
	estResult.Store("0x5208") // 21,000

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "eth_estimateGas" && estFail.Load() {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "execution reverted"}})
			return
		}
		res := "0x1"
		if req.Method == "eth_estimateGas" {
			est, _ := estResult.Load().(string)
			res = est
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	e := &Executor{
		tokens: map[string]TokenSpec{
			"arbitrum|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6},
			"bsc|" + strings.ToLower(testToken):      {Contract: testToken, Decimals: 6},
			"bsc|native":                             {Native: true, Decimals: 18},
		},
	}

	// Native sweep uses eth_estimateGas with 25% headroom (21,000 * 1.25 = 26,250;
	// EIP-7702 21,232 * 1.25 = 26,540), capped at 60,000 on non-Arbitrum chains.
	nativeJob := &sweepJob{Destination: testDestination, PlanEntry: PlanEntry{Chain: "bsc", Address: testDestination, Token: "native", RawAmount: big.NewInt(1)}}
	require.Equal(t, uint64(26_250), e.estimateSweepGasLimit(t.Context(), pool, nativeJob))
	estResult.Store(fmt.Sprintf("0x%x", 21_232))
	require.Equal(t, uint64(26_540), e.estimateSweepGasLimit(t.Context(), pool, nativeJob))
	estResult.Store("0x5208")

	// Small estimate 21000 * 1.25 = 26250 -> raised to floor 90000.
	require.Equal(t, uint64(90_000), e.estimateSweepGasLimit(t.Context(), pool, &sweepJob{Destination: testDestination, PlanEntry: PlanEntry{Chain: "bsc", Address: testDestination, Token: testToken, RawAmount: big.NewInt(1000)}}))

	// 320000 * 1.25 = 400000 -> permitted on arbitrum (ceiling 1M), capped to 200k on bsc.
	estResult.Store(fmt.Sprintf("0x%x", 320_000))
	require.Equal(t, uint64(400_000), e.estimateSweepGasLimit(t.Context(), pool, &sweepJob{Destination: testDestination, PlanEntry: PlanEntry{Chain: "arbitrum", Address: testDestination, Token: testToken, RawAmount: big.NewInt(1000)}}))
	require.Equal(t, uint64(200_000), e.estimateSweepGasLimit(t.Context(), pool, &sweepJob{Destination: testDestination, PlanEntry: PlanEntry{Chain: "bsc", Address: testDestination, Token: testToken, RawAmount: big.NewInt(1000)}}))

	// Estimation failure fallback: 300k on arbitrum, 90k elsewhere.
	estFail.Store(true)
	require.Equal(t, uint64(300_000), e.estimateSweepGasLimit(t.Context(), pool, &sweepJob{Destination: testDestination, PlanEntry: PlanEntry{Chain: "arbitrum", Address: testDestination, Token: testToken, RawAmount: big.NewInt(1000)}}))
	require.Equal(t, uint64(90_000), e.estimateSweepGasLimit(t.Context(), pool, &sweepJob{Destination: testDestination, PlanEntry: PlanEntry{Chain: "bsc", Address: testDestination, Token: testToken, RawAmount: big.NewInt(1000)}}))

	// OP-Stack L1 reserves + EIP-1559 25% headroom.
	price := big.NewInt(1_000_000_000) // 1 gwei
	require.Equal(t, big.NewInt(1_250_000_000), gasFeeCapWithHeadroom(price))
	bscBudget := transferGasBudgetForChain("bsc", price, 0)
	baseBudget := transferGasBudgetForChain("base", price, 0)
	xlayerBudget := transferGasBudgetForChain("xlayer", price, 0)
	require.Equal(t, new(big.Int).Add(bscBudget, big.NewInt(baseL1DataFeeReserveWei)), baseBudget)
	require.Equal(t, new(big.Int).Add(bscBudget, big.NewInt(xlayerL1DataFeeReserveWei)), xlayerBudget)
}

func TestFeeRejectedGasAndSweepReSignAtSameNonce(t *testing.T) {
	e, m, c, entry := setupExecutor(t)
	pool := e.pools["bsc"]
	c.gasPrice = fmt.Sprintf("0x%x", 5_000_000_000)

	// 1) Gas job rejected with "fee cap below base fee" must re-sign at the same
	// nonce with bumped GasPrice + GasFeeCap and clear j.Error.
	oldGasPrice := big.NewInt(1_000_000_000)
	oldGasRaw := c.signed(EVMSignRequest{Kind: "gas", ChainID: 56, Token: "native", To: entry.Address, Amount: "100000000000000", Nonce: 7, GasPrice: oldGasPrice.String(), GasLimit: 21000})
	oldGasHash := rawHash(oldGasRaw)
	gasJob := &sweepJob{
		ID: 10, PlanEntry: entry, Version: 1, Revision: 1, Confirmations: 2, Status: "gas_pending",
		GasPayer: c.payer, GasAmount: "100000000000000", GasNonce: "7",
		GasRaw: oldGasRaw, GasHash: oldGasHash,
		Error: "step=broadcast category=fee: fee cap below base fee: maxFeePerGas 100 < baseFee 200",
	}
	expectWriteID(m, 10, "gas_pending", nil, nil)
	require.NoError(t, e.replaceUnderpricedGas(t.Context(), pool, gasJob, 7))
	require.NotEqual(t, oldGasRaw, gasJob.GasRaw)
	require.NotEqual(t, oldGasHash, gasJob.GasHash)
	require.Equal(t, reasonGasBroadcastUnconfirmed, gasJob.Error)
	require.True(t, isGasPipelineBlocker(gasJob.Error), "replacement gas tx must block later nonces until RPC accepts it")
	var gasTx types.Transaction
	require.NoError(t, gasTx.UnmarshalBinary(common.FromHex(gasJob.GasRaw)))
	require.Equal(t, uint64(7), gasTx.Nonce())
	require.True(t, gasTx.GasTipCap().Cmp(oldGasPrice) > 0)
	require.Len(t, c.signs, 1)
	require.Equal(t, gasFeeCapWithHeadroom(gasTx.GasTipCap()).String(), c.signs[0].GasFeeCap,
		"re-signed gas tx must pass EIP-1559 fee cap headroom to SignEVM")

	// 2) Sweep job rejected with "transaction underpriced" must re-sign at the
	// same nonce with bumped fees and clear j.Error.
	oldSweepRaw := c.signed(EVMSignRequest{Kind: "sweep", ChainID: 56, Token: testToken, To: testDestination, Amount: entry.RawAmount.String(), Nonce: 3, GasPrice: oldGasPrice.String(), GasLimit: transferGasLimit})
	oldSweepHash := rawHash(oldSweepRaw)
	sweepJob := &sweepJob{
		ID: 11, PlanEntry: entry, Version: 1, Revision: 2, Confirmations: 2, Destination: testDestination, Status: "sweep_pending",
		GasConfirmed: true, SweepNonce: "3", SweepRaw: oldSweepRaw, SweepHash: oldSweepHash,
		Error: "step=broadcast category=fee: transaction underpriced",
	}
	expectWriteID(m, 11, "sweep_pending", nil, nil)
	require.NoError(t, e.refreshUnderpricedSweep(t.Context(), pool, sweepJob))
	require.NotEqual(t, oldSweepRaw, sweepJob.SweepRaw)
	require.NotEqual(t, oldSweepHash, sweepJob.SweepHash)
	require.Empty(t, sweepJob.Error)
	var sweepTx types.Transaction
	require.NoError(t, sweepTx.UnmarshalBinary(common.FromHex(sweepJob.SweepRaw)))
	require.Equal(t, uint64(3), sweepTx.Nonce())
	require.True(t, sweepTx.GasTipCap().Cmp(oldGasPrice) > 0)
	require.Len(t, c.signs, 2)
	require.Equal(t, gasFeeCapWithHeadroom(sweepTx.GasTipCap()).String(), c.signs[1].GasFeeCap,
		"re-signed sweep tx must pass EIP-1559 fee cap headroom to SignEVM")
	require.NoError(t, m.ExpectationsWereMet())
}

func TestResumePreservesGasConfirmedWithErrorAt45Minutes(t *testing.T) {
	e, m, c, entry := setupExecutor(t)
	job := &sweepJob{
		ID: 1, PlanEntry: entry, Version: 1, Revision: 2, Destination: testDestination,
		Status: "gas_confirmed", GasConfirmed: true,
		Error: "step=gas_price category=fee: RPC gas quote exceeds the configured native funding budget",
	}
	// Note: because job.Error != "", resume must NOT run the stale updated_at
	// killer query or mark the job failed; instead it proceeds to balance/gas checks.
	c.live = 0 // makes checkCurrentSweepBalance fail with a predictable error without touching stale kill
	expectWrite(m, "gas_confirmed", nil, nil)
	out, err := e.resume(t.Context(), job)
	require.Error(t, err)
	require.NotContains(t, out.Error, "stale pending released",
		"gas_confirmed job with active deferral/retry error must never be killed by stale check")
}

func nopReadCloser(b []byte) *nopRC { return &nopRC{b: b} }

type nopRC struct {
	b   []byte
	off int
}

func (n *nopRC) Read(p []byte) (int, error) {
	if n.off >= len(n.b) {
		return 0, fmt.Errorf("EOF")
	}
	k := copy(p, n.b[n.off:])
	n.off += k
	return k, nil
}
func (n *nopRC) Close() error { return nil }
