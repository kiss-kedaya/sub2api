package sweeper

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

type failingBalanceReader struct{ err error }

func (f failingBalanceReader) UnsweptBalances(context.Context, string) ([]AddressBalance, error) {
	return nil, f.err
}

type staticBalanceReader struct{ items map[string][]AddressBalance }

func (s staticBalanceReader) UnsweptBalances(_ context.Context, chain string) ([]AddressBalance, error) {
	return s.items[chain], nil
}

// TestRunConcurrentResumesUnfinishedJobsWhenBuildPlanFails verifies that a
// BuildPlan error in concurrent mode does not skip unfinished jobs; all
// unfinished jobs still resume and the planning error is returned alongside
// their outcomes.
func TestRunConcurrentResumesUnfinishedJobsWhenBuildPlanFails(t *testing.T) {
	c := newTestLocalChain()
	c.mined = true
	c.head = 105
	srv := httptest.NewServer(http.HandlerFunc(c.serve))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = db.Close() })
	m.MatchExpectationsInOrder(false)

	raw := c.signed(EVMSignRequest{Kind: "sweep", ChainID: 56, Token: testToken, To: testDestination, Amount: "10000000", Nonce: 3, GasPrice: "5000000000", GasLimit: transferGasLimit})
	hash := rawHash(raw)
	c.txs[hash] = true

	planBoom := errors.New("ledger read failed")
	cfg := Config{
		Confirmations:    map[string]uint64{"bsc": 2},
		MinPerAddress:    map[string]float64{"bsc": 1},
		GlobalThreshold:  1,
		GasTopUp:         map[string]float64{"bsc": 0.002},
		HotWalletEVM:     testDestination,
		SweepConcurrency: 4,
		MaxInFlightGas:   4,
	}
	e := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, &fixtureWallet{chain: c}, cfg,
		map[string]TokenSpec{"bsc|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6}},
		failingBalanceReader{err: planBoom}, 0)

	j := &sweepJob{
		ID: 1, Version: 1, Revision: 1, Destination: testDestination, Status: "sweep_pending",
		Confirmations: 2, GasConfirmed: true, SweepNonce: "3", SweepRaw: raw, SweepHash: hash,
		PlanEntry: PlanEntry{Chain: "bsc", Address: c.address, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
	}
	expectRunStart(m, j)
	expectWriteID(m, 1, "swept", nil, nil)
	expectUnlock(m)

	summary, runErr := e.Run(t.Context(), false)
	require.ErrorIs(t, runErr, planBoom)
	require.Equal(t, 1, summary.Swept, "unfinished job must still resume and settle even when BuildPlan fails")
	require.NoError(t, m.ExpectationsWereMet())
}

// TestDeferJobPreservesFeeRejectionTriggerForGasAndSweep verifies that deferring
// a fee-rejected gas top-up or sweep due to funding constraints preserves the
// forced same-nonce replacement trigger on the next pass, even when the stored
// fee cap already covers the current RPC gas quote.
func TestDeferJobPreservesFeeRejectionTriggerForGasAndSweep(t *testing.T) {
	e, m, c, entry := setupExecutor(t)
	pool := e.pools["bsc"]
	// Quote equals the old signed fee cap so only forceBump=true triggers replacement.
	c.gasPrice = fmt.Sprintf("0x%x", 1_000_000_000)

	// 1) Gas path: fee-rejected gas_pending -> payer underfunded -> deferJob -> fund payer -> next pass MUST bump.
	oldGasRaw := c.signed(EVMSignRequest{Kind: "gas", ChainID: 56, Token: "native", To: entry.Address, Amount: "100000000000000", Nonce: 7, GasPrice: "1000000000", GasLimit: 21000})
	oldGasHash := rawHash(oldGasRaw)
	gasJob := &sweepJob{
		ID: 10, PlanEntry: entry, Version: 1, Revision: 1, Confirmations: 2, Status: "gas_pending",
		GasPayer: c.payer, GasAmount: "100000000000000", GasNonce: "7",
		GasRaw: oldGasRaw, GasHash: oldGasHash,
		Error: "broadcast: RPC node rejected request (code -32000): fee cap below base fee",
	}
	c.payerNative = 0 // underfunded
	require.ErrorIs(t, e.replaceUnderpricedGas(t.Context(), pool, gasJob, 7), errGasPayerUnderfunded)
	m.ExpectExec(`UPDATE sweep_records SET error=\$2, updated_at=NOW\(\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	out, err := e.deferJob(t.Context(), gasJob, atStep(StepGasFund, errGasPayerUnderfunded))
	require.NoError(t, err)
	require.Equal(t, "pending", out.Status)
	require.True(t, isFeeRejectionError(gasJob.Error), "deferJob must retain fee-rejection trigger: %q", gasJob.Error)
	require.Equal(t, gasJob.Error, rpc.SafeRecordedError(gasJob.Error))

	// Fund payer and retry: oldCap == quote, so only preserved trigger forces same-nonce bump.
	c.payerNative = 1_000_000_000_000_000
	expectWriteID(m, 10, "gas_pending", nil, nil)
	require.NoError(t, e.replaceUnderpricedGas(t.Context(), pool, gasJob, 7))
	require.NotEqual(t, oldGasRaw, gasJob.GasRaw, "fee-rejected gas tx must be replaced once payer is funded")
	require.Equal(t, reasonGasBroadcastUnconfirmed, gasJob.Error)
	require.True(t, isGasPipelineBlocker(gasJob.Error))

	// 2) Sweep path: fee-rejected sweep_pending -> child underfunded -> deferJob -> fund child -> next pass MUST bump.
	oldSweepRaw := c.signed(EVMSignRequest{Kind: "sweep", ChainID: 56, Token: testToken, To: testDestination, Amount: entry.RawAmount.String(), Nonce: 3, GasPrice: "1000000000", GasLimit: transferGasLimit})
	oldSweepHash := rawHash(oldSweepRaw)
	sweepJob := &sweepJob{
		ID: 11, PlanEntry: entry, Version: 1, Revision: 2, Confirmations: 2, Destination: testDestination, Status: "sweep_pending",
		GasConfirmed: true, SweepNonce: "3", SweepRaw: oldSweepRaw, SweepHash: oldSweepHash,
		Error: "broadcast: RPC node rejected request (code -32000): transaction underpriced",
	}
	c.native = 0 // child cannot pay bumped fee
	require.ErrorIs(t, e.refreshUnderpricedSweep(t.Context(), pool, sweepJob), errGasBudgetInsufficient)
	m.ExpectExec(`UPDATE sweep_records SET error=\$2, updated_at=NOW\(\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	_, err = e.deferJob(t.Context(), sweepJob, atStep(StepGasFund, errGasBudgetInsufficient))
	require.NoError(t, err)
	require.True(t, isFeeRejectionError(sweepJob.Error), "deferJob must retain fee-rejection trigger on sweep: %q", sweepJob.Error)
	require.Equal(t, sweepJob.Error, rpc.SafeRecordedError(sweepJob.Error))

	c.native = 1_000_000_000_000_000
	expectWriteID(m, 11, "sweep_pending", nil, nil)
	require.NoError(t, e.refreshUnderpricedSweep(t.Context(), pool, sweepJob))
	require.NotEqual(t, oldSweepRaw, sweepJob.SweepRaw, "fee-rejected sweep tx must be replaced once child balance recovers")
	require.Empty(t, sweepJob.Error)
	require.NoError(t, m.ExpectationsWereMet())
}

// TestGasSequencerPersistsBlockingStateBeforeBroadcastAndBlocksOnSaveFailure
// verifies that signed gas bytes are persisted with a blocking sentinel BEFORE
// RPC broadcast, so if RPC rejects AND the follow-up error write fails, OR if
// RPC accepts AND the post-accept clear write fails, later nonces remain blocked.
func TestGasSequencerPersistsBlockingStateBeforeBroadcastAndBlocksOnSaveFailure(t *testing.T) {
	hotKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	hotAddr := crypto.PubkeyToAddress(hotKey.PublicKey).Hex()
	addr1 := "0x0000000000000000000000000000000000000201"
	addr2 := "0x0000000000000000000000000000000000000202"

	var rejectSend atomic.Bool
	rejectSend.Store(true)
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
			res = "0x38"
		case "eth_gasPrice":
			res = "0x3b9aca00"
		case "eth_getBalance":
			res = "0x8ac7230489e80000"
		case "eth_getTransactionCount":
			res = "0x7"
		case "eth_sendRawTransaction":
			if rejectSend.Load() {
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			}
			var raw string
			_ = json.Unmarshal(req.Params[0], &raw)
			res = rawHash(raw)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	wlt := &parallelFixtureWallet{hotAddr: hotAddr, hotKey: hotKey, addrs: []string{addr1, addr2}}
	e := &Executor{
		db: db, pools: map[string]*rpc.Pool{"bsc": pool}, wallet: wlt,
		config: Config{MaxInFlightGas: 4}, gasSequencer: NewGasSequencer(4),
	}

	// Case 1: Pre-broadcast write stores reasonGasBroadcastUnconfirmed; RPC rejects; error write fails.
	var storedFirstError string
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(1), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))
	m.ExpectExec("UPDATE sweep_records SET").WithArgs(
		int64(1), "gas_pending",
		captureArg{func(v driver.Value) bool {
			s, ok := v.(string)
			if ok {
				storedFirstError = s
			}
			return ok && s == reasonGasBroadcastUnconfirmed
		}},
		sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), "7",
		sqlmock.AnyArg(), sqlmock.AnyArg(), false, "", "", "", int64(1),
	).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnError(errors.New("db write lost"))

	j1 := &sweepJob{
		ID: 1, Version: 1, Revision: 1, Destination: testDestination, Status: "planned",
		PlanEntry: PlanEntry{Chain: "bsc", Address: addr1, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
	}
	err = e.prepareAndBroadcastGasSequenced(t.Context(), pool, j1, big.NewInt(1_000_000_000_000_000), big.NewInt(1_000_000_000))
	require.Error(t, err)
	require.Equal(t, reasonGasBroadcastUnconfirmed, storedFirstError)
	require.True(t, isGasPipelineBlocker(storedFirstError), "pre-broadcast sentinel MUST block later nonces")

	// Next worker reads the DB row still carrying storedFirstError -> MUST defer with ErrGasPayerPending.
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(2), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}).
			AddRow(int64(1), "7", j1.GasAmount, j1.GasRaw, storedFirstError))
	j2 := &sweepJob{
		ID: 2, Version: 1, Revision: 1, Destination: testDestination, Status: "planned",
		PlanEntry: PlanEntry{Chain: "bsc", Address: addr2, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
	}
	err = e.prepareAndBroadcastGasSequenced(t.Context(), pool, j2, big.NewInt(1_000_000_000_000_000), big.NewInt(1_000_000_000))
	require.ErrorIs(t, err, ErrGasPayerPending)

	// Case 2: RPC accepts broadcast, but post-accept clear write fails -> returns persistenceError while row stays blocked.
	rejectSend.Store(false)
	var storedCase2Error string
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(2), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))
	m.ExpectExec("UPDATE sweep_records SET").WithArgs(
		int64(2), "gas_pending",
		captureArg{func(v driver.Value) bool {
			s, ok := v.(string)
			if ok {
				storedCase2Error = s
			}
			return ok && s == reasonGasBroadcastUnconfirmed
		}},
		sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), "8",
		sqlmock.AnyArg(), sqlmock.AnyArg(), false, "", "", "", int64(1),
	).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnError(errors.New("clear failed"))

	err = e.prepareAndBroadcastGasSequenced(t.Context(), pool, j2, big.NewInt(1_000_000_000_000_000), big.NewInt(1_000_000_000))
	require.Error(t, err)
	require.True(t, hasStorageFailure(err))
	require.Equal(t, reasonGasBroadcastUnconfirmed, storedCase2Error)
	require.True(t, isGasPipelineBlocker(storedCase2Error), "failed post-accept clear must leave pre-broadcast blocker in DB")
	require.NoError(t, m.ExpectationsWereMet())
}

// TestBaseAndXLayerPayerCostIncludesL1FeeWhileBSCStaysExecutionOnly verifies
// that Base and XLayer include the OP-Stack L1 security fee in GasWalletRequirementForChain,
// in-flight gas reservations, and GasSequencer payer affordability checks, while
// non-OP-Stack chains (BSC) keep the execution-only calculation.
func TestBaseAndXLayerPayerCostIncludesL1FeeWhileBSCStaysExecutionOnly(t *testing.T) {
	price := big.NewInt(1_000_000_000) // 1 gwei
	feeCap := gasFeeCapWithHeadroom(price)
	execOnly := new(big.Int).Mul(feeCap, big.NewInt(21000))

	require.Equal(t, execOnly, payerNativeTransferFeeForChain("bsc", feeCap))
	require.Equal(t, new(big.Int).Add(execOnly, big.NewInt(baseL1DataFeeReserveWei)), payerNativeTransferFeeForChain("base", feeCap))
	require.Equal(t, new(big.Int).Add(execOnly, big.NewInt(xlayerL1DataFeeReserveWei)), payerNativeTransferFeeForChain("xlayer", feeCap))

	// GasWalletRequirementForChain on Base includes BOTH child L1 reserve AND payer L1 reserve.
	wantBase := new(big.Int).Add(transferGasBudgetForChain("base", price, 0), payerNativeTransferFeeForChain("base", feeCap))
	require.Equal(t, wantBase, GasWalletRequirementForChain("base", price))
	wantBSC := new(big.Int).Add(transferGasBudgetForChain("bsc", price, 0), execOnly)
	require.Equal(t, wantBSC, GasWalletRequirementForChain("bsc", price))

	// GasSequencer affordability check on Base MUST reject a payer that only covers amount + 21000*feeCap (missing L1 fee).
	hotKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	hotAddr := crypto.PubkeyToAddress(hotKey.PublicKey).Hex()
	amount := big.NewInt(200_000_000_000_000) // 0.0002 ETH
	insufficientBaseBalance := new(big.Int).Add(amount, execOnly)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x2105" // Base 8453
		case "eth_getTransactionCount":
			res = "0x1"
		case "eth_getBalance":
			res = fmt.Sprintf("0x%x", insufficientBaseBalance)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("base", int64(5), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))

	wlt := &parallelFixtureWallet{hotAddr: hotAddr, hotKey: hotKey}
	e := &Executor{
		db: db, pools: map[string]*rpc.Pool{"base": pool}, wallet: wlt,
		config: Config{MaxInFlightGas: 4}, gasSequencer: NewGasSequencer(4),
	}
	j := &sweepJob{
		ID: 5, Version: 1, Revision: 1, Destination: testDestination, Status: "planned",
		PlanEntry: PlanEntry{Chain: "base", Address: "0x0000000000000000000000000000000000000301", Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
	}
	err = e.prepareAndBroadcastGasSequenced(t.Context(), pool, j, amount, price)
	require.ErrorIs(t, err, errGasPayerUnderfunded, "Base payer without L1 security fee must be rejected before signing")
	require.Empty(t, j.GasRaw)
	require.NoError(t, m.ExpectationsWereMet())
}

// TestResumeFundsEstimatedMaxFeeBeforeSigningSweep verifies that when
// eth_estimateGas yields a buffered gas limit whose max fee (gasLimit * feeCap)
// exceeds the legacy 1.5x default budget, resume tops up the child to cover
// gasLimit * feeCap BEFORE signing, and defers when that exceeds operator cap.
func TestResumeFundsEstimatedMaxFeeBeforeSigningSweep(t *testing.T) {
	c := newTestLocalChain()
	c.gasPrice = fmt.Sprintf("0x%x", 1_000_000_000) // 1 gwei
	// Default budget on bsc at 1 gwei = 135,000 gwei.
	// Estimate = 90,000 -> buffered gasLimit = 112,500; feeCap = 1.25 gwei -> max fee = 140,625 gwei!
	c.native = 135_000_000_000_000 // exact old budget, which is 5,625 gwei SHORT of 140,625 gwei!
	c.head = 105
	c.mined = true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&raw)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		if req.Method == "eth_estimateGas" {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": fmt.Sprintf("0x%x", 90_000)})
			return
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
	e := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, &fixtureWallet{chain: c}, cfg,
		map[string]TokenSpec{"bsc|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6}},
		&fakeReader{}, 0)

	entry := PlanEntry{Chain: "bsc", Address: c.address, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6}
	job := &sweepJob{ID: 1, PlanEntry: entry, Version: 1, Revision: 1, Destination: testDestination, Status: "planned", Confirmations: 2}

	expectAddressClear(m, entry)
	m.ExpectQuery(`SELECT EXISTS .*gas_payer`).WithArgs("bsc", int64(1), c.payer).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	expectWrite(m, "gas_pending", nil, nil)
	expectWrite(m, "gas_confirmed", nil, nil)
	expectWrite(m, "sweep_pending", nil, nil)
	expectWrite(m, "swept", nil, nil)

	out, err := e.resume(t.Context(), job)
	require.NoError(t, err)
	require.Equal(t, "swept", out.Status)
	require.Len(t, c.signs, 2, "must top up shortfall before signing sweep")
	require.Equal(t, "gas", c.signs[0].Kind)
	require.Equal(t, "5625000000000", c.signs[0].Amount, "shortfall must equal 140625 gwei - 135000 gwei")
	require.Equal(t, "sweep", c.signs[1].Kind)
	require.Equal(t, uint64(112_500), c.signs[1].GasLimit, "signed sweep must use exact estimated gasLimit")
	require.NoError(t, m.ExpectationsWereMet())

	// Also verify operator budget cap deferral when estimated max fee exceeds GasTopUp cap.
	c.signs = nil
	eSmallCap := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, &fixtureWallet{chain: c}, Config{
		Confirmations:   map[string]uint64{"bsc": 2},
		MinPerAddress:   map[string]float64{"bsc": 1},
		GlobalThreshold: 1,
		GasTopUp:        map[string]float64{"bsc": 0.000138}, // covers 135k gwei (and BSC floor) but NOT 140,625 gwei!
		HotWalletEVM:    testDestination,
	}, e.tokens, &fakeReader{}, 0)
	job2 := &sweepJob{ID: 2, PlanEntry: entry, Version: 1, Revision: 1, Destination: testDestination, Status: "planned", Confirmations: 2}
	m.ExpectQuery("SELECT EXISTS").WithArgs("bsc", c.address, int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	m.ExpectExec(`UPDATE sweep_records SET error=\$2, updated_at=NOW\(\)`).WillReturnResult(sqlmock.NewResult(0, 1))
	out2, err2 := eSmallCap.resume(t.Context(), job2)
	require.NoError(t, err2)
	require.Equal(t, "pending", out2.Status)
	require.Contains(t, out2.Error, "exceeds the configured native funding budget")
	require.Empty(t, c.signs, "must defer without signing when estimated max fee exceeds operator budget cap")
	require.NoError(t, m.ExpectationsWereMet())
}

// TestReconcilePendingGasTopUpsReleasesCapacityWhenSweepAutoOff verifies that
// when 4 gas_pending rows saturate MaxInFlightGas with SweepAuto=false,
// DispatchGasTopUp reconciles confirmed receipts to gas_confirmed (releasing
// capacity) while keeping unconfirmed rows reserved, and immediately dispatches
// the 5th top-up.
func TestReconcilePendingGasTopUpsReleasesCapacityWhenSweepAutoOff(t *testing.T) {
	hotKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	hotAddr := crypto.PubkeyToAddress(hotKey.PublicKey).Hex()
	addr5 := "0x0000000000000000000000000000000000000505"

	wlt := &parallelFixtureWallet{hotAddr: hotAddr, hotKey: hotKey}
	// Create 4 signed gas transactions: 1..3 confirmed on-chain, 4 still absent (unconfirmed).
	raws := make([]string, 4)
	hashes := make([]string, 4)
	confirmedSet := map[string]bool{}
	for i := 0; i < 4; i++ {
		toAddr := fmt.Sprintf("0x%040x", i+100)
		raw, signErr := wlt.SignEVM(t.Context(), EVMSignRequest{
			Kind: "gas", ChainID: 56, Token: "native", To: toAddr, Amount: "135000000000000",
			Nonce: uint64(i + 1), GasPrice: "1000000000", GasFeeCap: "1250000000", GasLimit: 21000,
		})
		require.NoError(t, signErr)
		raws[i] = raw
		hashes[i] = rawHash(raw)
		if i < 3 {
			confirmedSet[hashes[i]] = true
		}
	}

	var mu sync.Mutex
	var broadcastHashes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		param := func(i int) string {
			if i >= len(req.Params) {
				return ""
			}
			var s string
			_ = json.Unmarshal(req.Params[i], &s)
			return s
		}
		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x38"
		case "eth_blockNumber":
			res = "0x69" // 105
		case "eth_gasPrice":
			res = "0x3b9aca00"
		case "eth_getBalance":
			if strings.EqualFold(param(0), hotAddr) {
				res = "0x8ac7230489e80000"
			} else {
				res = "0x0"
			}
		case "eth_getTransactionCount":
			res = "0x5"
		case "eth_getTransactionReceipt":
			h := param(0)
			if confirmedSet[h] {
				res = map[string]any{
					"transactionHash": h, "status": "0x1",
					"blockNumber": "0x64", "blockHash": testBlockHash,
				}
			}
		case "eth_getBlockByNumber":
			res = map[string]any{"number": "0x69", "hash": testBlockHash}
		case "eth_sendRawTransaction":
			h := rawHash(param(0))
			mu.Lock()
			broadcastHashes = append(broadcastHashes, h)
			mu.Unlock()
			res = h
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	cfg := Config{
		Confirmations:   map[string]uint64{"bsc": 2},
		MinPerAddress:   map[string]float64{"bsc": 3},
		GlobalThreshold: 1000,
		GasTopUp:        map[string]float64{"bsc": 0.002},
		HotWalletEVM:    testDestination,
		MaxInFlightGas:  4,
	}
	e := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, wlt, cfg,
		map[string]TokenSpec{"bsc|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6}},
		&fakeReader{}, 0)
	e.SetGasSequencer(NewGasSequencer(4))

	// 1) DispatchGasTopUp checks reservation + creates planned row #5.
	m.ExpectQuery("SELECT EXISTS").WithArgs("bsc", addr5).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	m.ExpectQuery("INSERT INTO sweep_records").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(5)))

	// 2) First prepareAndBroadcastGasSequenced sees all 4 rows in-flight -> returns ErrGasPayerPending.
	fullRows := sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"})
	for i := 0; i < 4; i++ {
		fullRows.AddRow(int64(i+1), strconv.Itoa(i+1), "135000000000000", raws[i], preFundGasPrefix+reasonAwaitingReceipt)
	}
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(5), hotAddr).WillReturnRows(fullRows)

	// 3) ReconcilePendingGasTopUps loads the 4 gas_pending rows; 1..3 confirm -> 3 UPDATEs to gas_confirmed; #4 stays reserved!
	recRows := sqlmock.NewRows(jobColumnNames())
	for i := 0; i < 4; i++ {
		recRows.AddRow(int64(i+1), "bsc", fmt.Sprintf("0x%040x", i+100), testDestination, testToken, "5000000",
			6, uint32(i+1), "gas_pending", preFundGasPrefix+reasonAwaitingReceipt, 1, int64(2),
			uint64(2), hotAddr, "135000000000000", strconv.Itoa(i+1), raws[i], hashes[i], false, "", "", "")
	}
	m.ExpectQuery(`SELECT id, chain, from_address.*status='gas_pending'`).
		WithArgs("bsc").WillReturnRows(recRows)
	for i := 0; i < 3; i++ {
		expectWriteID(m, int64(i+1), "gas_confirmed", nil, nil)
	}

	// 4) Retry prepareAndBroadcastGasSequenced now sees only row #4 in-flight -> succeeds for row #5!
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("bsc", int64(5), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}).
			AddRow(int64(4), "4", "135000000000000", raws[3], preFundGasPrefix+reasonAwaitingReceipt))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnResult(sqlmock.NewResult(0, 1))

	dispatched, err := e.DispatchGasTopUp(t.Context(), PlanEntry{
		Chain: "bsc", Address: addr5, DerivationIndex: 5, Token: testToken, RawAmount: big.NewInt(5_000_000), Decimals: 6,
	})
	require.NoError(t, err)
	require.True(t, dispatched, "5th deposit must dispatch immediately after reconciling confirmed gas top-ups")
	mu.Lock()
	require.Len(t, broadcastHashes, 1)
	mu.Unlock()
	require.NoError(t, m.ExpectationsWereMet())
}

// TestPreFundedGasRespectsGlobalThresholdAndManualPromotes verifies that a
// gas_prefund job below GlobalThreshold reconciles its gas receipt WITHOUT
// signing a token transfer during scheduled runs, promotes to a token sweep on
// manual runs or when GlobalThreshold is met, and never interferes with
// already-signed sweep_pending recovery.
func TestPreFundedGasRespectsGlobalThresholdAndManualPromotes(t *testing.T) {
	c := newTestLocalChain()
	c.mined = true
	c.head = 105
	c.live = 5_000_000 // 5 USDT (< GlobalThreshold 1000)
	srv := httptest.NewServer(http.HandlerFunc(c.serve))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = db.Close() })
	m.MatchExpectationsInOrder(false)

	gasRaw := c.signed(EVMSignRequest{Kind: "gas", ChainID: 56, Token: "native", To: c.address, Amount: "135000000000000", Nonce: 7, GasPrice: "5000000000", GasLimit: 21000})
	gasHash := rawHash(gasRaw)
	c.txs[gasHash] = true
	c.signs = nil

	cfg := Config{
		Confirmations:    map[string]uint64{"bsc": 2},
		MinPerAddress:    map[string]float64{"bsc": 3},
		GlobalThreshold:  1000,
		GasTopUp:         map[string]float64{"bsc": 0.002},
		HotWalletEVM:     testDestination,
		SweepConcurrency: 4,
		MaxInFlightGas:   4,
	}
	reader := staticBalanceReader{items: map[string][]AddressBalance{
		"bsc": {{Chain: "bsc", Address: c.address, DerivationIndex: 0, Token: testToken, Raw: big.NewInt(5_000_000), Decimals: 6}},
	}}
	e := NewExecutor(db, map[string]*rpc.Pool{"bsc": pool}, &fixtureWallet{chain: c}, cfg,
		map[string]TokenSpec{"bsc|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6}},
		reader, 0)

	// 1) Scheduled run (5 USDT < 1000 USDT): reconciles gas_pending -> gas_confirmed, signs ZERO token transfers!
	preFundJob := &sweepJob{
		ID: 1, Version: 1, Revision: 1, Destination: testDestination, Status: "gas_pending",
		Confirmations: 2, GasPayer: c.payer, GasAmount: "135000000000000", GasNonce: "7",
		GasRaw: gasRaw, GasHash: gasHash, GasConfirmed: false,
		Error:     preFundGasPrefix + reasonAwaitingReceipt,
		PlanEntry: PlanEntry{Chain: "bsc", Address: c.address, Token: testToken, RawAmount: big.NewInt(5_000_000), Decimals: 6},
	}
	expectRunStart(m, preFundJob)
	expectWriteID(m, 1, "gas_confirmed", nil, nil)
	expectUnlock(m)

	summary, err := e.Run(t.Context(), false)
	require.NoError(t, err)
	require.Equal(t, 0, summary.Swept, "scheduled run below GlobalThreshold must NOT sweep pre-funded deposit")
	require.Equal(t, 0, summary.Pending, "confirmed pre-funded gas must not stall drain as pending")
	require.Equal(t, 1, summary.Advanced)
	require.Empty(t, c.signs, "no token sweep transaction may be signed below GlobalThreshold")
	require.NoError(t, m.ExpectationsWereMet())

	// 2) Manual run (GlobalThreshold=0): promotes the gas_confirmed pre-funded job and sweeps the 5 USDT!
	preFundConfirmed := &sweepJob{
		ID: 1, Version: 1, Revision: 2, Destination: testDestination, Status: "gas_confirmed",
		Confirmations: 2, GasPayer: c.payer, GasAmount: "135000000000000", GasNonce: "7",
		GasRaw: gasRaw, GasHash: gasHash, GasConfirmed: true,
		Error:     preFundGasPrefix + reasonPreFundedGasReady,
		PlanEntry: PlanEntry{Chain: "bsc", Address: c.address, Token: testToken, RawAmount: big.NewInt(5_000_000), Decimals: 6},
	}
	expectRunStart(m, preFundConfirmed)
	m.ExpectQuery("SELECT EXISTS").WithArgs("bsc", c.address, int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	expectWriteID(m, 1, "sweep_pending", nil, nil)
	expectWriteID(m, 1, "swept", nil, nil)
	expectUnlock(m)

	manualSummary, err := e.RunManualAndWait(t.Context(), false)
	require.NoError(t, err)
	require.Equal(t, 1, manualSummary.Swept, "manual sweep must promote and sweep gas_prefund job")
	require.Len(t, c.signs, 1)
	require.Equal(t, "sweep", c.signs[0].Kind)
	require.NoError(t, m.ExpectationsWereMet())
}

// TestNewErrorReasonsSurviveSafeRecordedError pins the new error sentinels and
// prefixes against rpc.SafeRecordedError and ensures secrets never leak through.
func TestNewErrorReasonsSurviveSafeRecordedError(t *testing.T) {
	cases := []string{
		reasonGasBroadcastUnconfirmed,
		reasonPreFundedGasReady,
		preFundGasPrefix + reasonGasBroadcastUnconfirmed,
		preFundGasPrefix + reasonAwaitingReceipt,
		preFundGasPrefix + reasonPreFundedGasReady,
		feeBumpDeferredPrefix + errGasPayerUnderfunded.Error(),
		feeBumpDeferredPrefix + errGasQuoteExceedsBudget.Error(),
		feeBumpDeferredPrefix + errGasBudgetInsufficient.Error(),
		preFundGasPrefix + feeBumpDeferredPrefix + errGasPayerUnderfunded.Error(),
	}
	for _, msg := range cases {
		require.Equal(t, msg, rpc.SafeRecordedError(msg), "must survive SafeRecordedError verbatim: %q", msg)
	}
	// Secrets behind prefixes must still be redacted.
	leaked := preFundGasPrefix + feeBumpDeferredPrefix + "https://node.example/secret-token"
	require.NotContains(t, rpc.SafeRecordedError(leaked), "secret-token")
}

func jobColumnNames() []string {
	return []string{
		"id", "chain", "from_address", "to_address", "token", "raw_amount",
		"token_decimals", "derivation_index", "status", "error", "job_version", "revision",
		"confirmations_required", "gas_payer", "gas_amount", "gas_nonce", "gas_raw_tx",
		"gas_tx_hash", "gas_confirmed", "sweep_nonce", "sweep_raw_tx", "sweep_tx_hash",
	}
}

// TestChainScopedManualRunDoesNotPromoteOutOfScopePreFundedJob verifies that a
// manual run scoped via WithChains(["bsc"]) never promotes or signs an unsigned
// pre-funded job on another chain (e.g. ethereum).
func TestChainScopedManualRunDoesNotPromoteOutOfScopePreFundedJob(t *testing.T) {
	c := newTestLocalChain()
	c.chainID = "0x1"
	c.mined = true
	c.head = 105
	srv := httptest.NewServer(http.HandlerFunc(c.serve))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = db.Close() })

	gasRaw := c.signed(EVMSignRequest{Kind: "gas", ChainID: 1, Token: "native", To: c.address, Amount: "135000000000000", Nonce: 7, GasPrice: "5000000000", GasLimit: 21000})
	gasHash := rawHash(gasRaw)
	c.signs = nil

	cfg := Config{
		Confirmations:    map[string]uint64{"bsc": 2, "ethereum": 2},
		MinPerAddress:    map[string]float64{"bsc": 3, "ethereum": 3},
		GlobalThreshold:  1000,
		GasTopUp:         map[string]float64{"bsc": 0.002, "ethereum": 0.008},
		HotWalletEVM:     testDestination,
		SweepConcurrency: 4,
		MaxInFlightGas:   4,
	}
	e := NewExecutor(db, map[string]*rpc.Pool{"ethereum": pool}, &fixtureWallet{chain: c}, cfg,
		map[string]TokenSpec{"ethereum|" + strings.ToLower(testToken): {Contract: testToken, Decimals: 6}},
		&fakeReader{}, 0).WithChains([]string{"bsc"})

	ethPreFund := &sweepJob{
		ID: 1, Version: 1, Revision: 2, Destination: testDestination, Status: "gas_confirmed",
		Confirmations: 2, GasPayer: c.payer, GasAmount: "135000000000000", GasNonce: "7",
		GasRaw: gasRaw, GasHash: gasHash, GasConfirmed: true,
		Error:     preFundGasPrefix + reasonPreFundedGasReady,
		PlanEntry: PlanEntry{Chain: "ethereum", Address: c.address, Token: testToken, RawAmount: big.NewInt(5_000_000), Decimals: 6},
	}
	expectRunStart(m, ethPreFund)
	expectUnlock(m)

	summary, err := e.RunManualAndWait(t.Context(), false)
	require.NoError(t, err)
	require.Equal(t, 0, summary.Swept)
	require.Empty(t, c.signs, "bsc-scoped manual run must NEVER sign an ethereum pre-funded job")
	require.NoError(t, m.ExpectationsWereMet())
}

// TestSupersededPreFundedGasReleasedAtomicallyToFailed verifies that when a
// pre-funded gas top-up's nonce is superseded, releaseSupersededGas writes
// status='failed' directly in ONE durable save rather than transitioning
// through an ordinary 'planned' row.
func TestSupersededPreFundedGasReleasedAtomicallyToFailed(t *testing.T) {
	e, m, c, entry := setupExecutor(t)
	j := signedJob(c, entry, true)
	j.preFundGas = true
	j.Error = preFundGasPrefix + reasonAwaitingReceipt

	expectWriteID(m, j.ID, "failed", nil, nil)
	require.NoError(t, e.releaseSupersededGas(t.Context(), j))
	require.Equal(t, "failed", j.Status)
	require.Empty(t, j.GasRaw)
	require.Contains(t, j.Error, "stale pending released:")
	require.NoError(t, m.ExpectationsWereMet())
}

// TestCreatePreFundJobPersistsMarkerOnInsert verifies that DispatchGasTopUp's
// planned row persists preFundGasPrefix on the initial INSERT itself.
func TestCreatePreFundJobPersistsMarkerOnInsert(t *testing.T) {
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	e := &Executor{
		db:     db,
		config: Config{HotWalletEVM: testDestination, Confirmations: map[string]uint64{"bsc": 2}},
	}
	entry := PlanEntry{
		Chain: "bsc", Address: "0x0000000000000000000000000000000000000777",
		DerivationIndex: 9, Token: testToken, RawAmount: big.NewInt(5_000_000), Decimals: 6,
	}
	var insertedErr string
	m.ExpectQuery(`INSERT INTO sweep_records`).WithArgs(
		"bsc", entry.Address, testDestination, testToken, "5", "5000000", 6, int64(9),
		captureArg{func(v driver.Value) bool {
			s, ok := v.(string)
			if ok {
				insertedErr = s
			}
			return ok && strings.HasPrefix(s, preFundGasPrefix)
		}},
		"2",
	).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))

	job, err := e.createPreFundJob(t.Context(), entry)
	require.NoError(t, err)
	require.Equal(t, int64(42), job.ID)
	require.True(t, job.isPreFundGas())
	require.Equal(t, preFundGasPrefix+reasonGasBroadcastUnconfirmed, insertedErr)
	require.NoError(t, m.ExpectationsWereMet())
}

// TestArbitrumNativeTopUpUsesArbitrumGasLimit verifies that Arbitrum native
// gas top-ups use the Arbitrum L1-in-L2 gas limit (>= 100,000, or 1.25x
// eth_estimateGas) across GasWalletRequirementForChain, signing, and settle
// validation.
func TestArbitrumNativeTopUpUsesArbitrumGasLimit(t *testing.T) {
	price := big.NewInt(100_000_000) // 0.1 gwei
	feeCap := gasFeeCapWithHeadroom(price)
	require.Equal(t, arbitrumNativeTopUpGasLimit, nativeTopUpGasLimitForChain("arbitrum"))
	require.Equal(t, new(big.Int).Mul(feeCap, big.NewInt(int64(arbitrumNativeTopUpGasLimit))), payerNativeTransferFeeForChain("arbitrum", feeCap))
	require.Equal(t, new(big.Int).Mul(feeCap, big.NewInt(21000)), payerNativeTransferFeeForChain("bsc", feeCap))

	hotKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	hotAddr := crypto.PubkeyToAddress(hotKey.PublicKey).Hex()
	childAddr := "0x0000000000000000000000000000000000000888"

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
			res = "0xa4b1" // 42161
		case "eth_estimateGas":
			res = fmt.Sprintf("0x%x", 120_000) // 1.25x -> 150,000
		case "eth_getTransactionCount":
			res = "0x2"
		case "eth_getBalance":
			res = "0x8ac7230489e80000"
		case "eth_sendRawTransaction":
			var raw string
			_ = json.Unmarshal(req.Params[0], &raw)
			res = rawHash(raw)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	wlt := &parallelFixtureWallet{hotAddr: hotAddr, hotKey: hotKey}
	e := &Executor{
		db: db, pools: map[string]*rpc.Pool{"arbitrum": pool}, wallet: wlt,
		config: Config{MaxInFlightGas: 4}, gasSequencer: NewGasSequencer(4),
	}
	m.ExpectQuery("SELECT id, gas_nonce, gas_amount, gas_raw_tx, error").
		WithArgs("arbitrum", int64(9), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE sweep_records SET").WillReturnResult(sqlmock.NewResult(0, 1))

	j := &sweepJob{
		ID: 9, Version: 1, Revision: 1, Destination: testDestination, Status: "planned",
		PlanEntry: PlanEntry{Chain: "arbitrum", Address: childAddr, Token: testToken, RawAmount: big.NewInt(10_000_000), Decimals: 6},
	}
	require.NoError(t, e.prepareAndBroadcastGasSequenced(t.Context(), pool, j, big.NewInt(100_000_000_000_000), price))
	require.Equal(t, uint64(150_000), signedGasLimit(j.GasRaw), "Arbitrum gas top-up must sign with buffered estimated gas limit")

	// Settle validation (limit=0 for arbitrum native gas) must accept the signed 150k gas tx.
	_, valErr := validateSigned(j.GasRaw, "arbitrum", hotAddr, childAddr, "native", big.NewInt(100_000_000_000_000), 2, 0, nil)
	require.NoError(t, valErr)
	require.NoError(t, m.ExpectationsWereMet())
}

// TestRefreshUnderpricedSweepRespectsConfiguredGasBudget verifies that a sweep
// replacement whose fee exceeds configuredGasBudget is not signed even if the
// child address holds enough native balance, and defers with errGasQuoteExceedsBudget
// when forceBump is active.
func TestRefreshUnderpricedSweepRespectsConfiguredGasBudget(t *testing.T) {
	e, _, c, entry := setupExecutor(t)
	pool := e.pools["bsc"]
	// Quote = 30 gwei -> feeCap = 37.5 gwei -> 90k * 37.5 gwei = 0.003375 BNB > 0.002 BNB budget!
	c.gasPrice = "0x6fc23ac00"
	c.native = 10_000_000_000_000_000 // 0.01 BNB on child (enough balance, but over operator budget)

	oldRaw := c.signed(EVMSignRequest{Kind: "sweep", ChainID: 56, Token: testToken, To: testDestination, Amount: entry.RawAmount.String(), Nonce: 3, GasPrice: "1000000000", GasLimit: transferGasLimit})
	c.signs = nil

	// 1) With forceBump (fee rejection): returns errGasQuoteExceedsBudget without signing.
	forcedJob := &sweepJob{
		ID: 12, PlanEntry: entry, Version: 1, Revision: 2, Confirmations: 2, Destination: testDestination, Status: "sweep_pending",
		GasConfirmed: true, SweepNonce: "3", SweepRaw: oldRaw, SweepHash: rawHash(oldRaw),
		Error: "broadcast: RPC node rejected request (code -32000): transaction underpriced",
	}
	err := e.refreshUnderpricedSweep(t.Context(), pool, forcedJob)
	require.ErrorIs(t, err, errGasQuoteExceedsBudget)
	require.Empty(t, c.signs)

	// 2) Without forceBump: returns nil without signing over budget.
	normalJob := *forcedJob
	normalJob.Error = ""
	require.NoError(t, e.refreshUnderpricedSweep(t.Context(), pool, &normalJob))
	require.Empty(t, c.signs)
}
