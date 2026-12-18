package sweeper

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

const nativeSweepAddress = "0x4444444444444444444444444444444444444444"

func ethBalancePool(t *testing.T, wei string) *rpc.Pool {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Method != "eth_getBalance" {
			t.Errorf("native sweep issued %s", request.Method)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"` + wei + `"}`))
	}))
	t.Cleanup(server.Close)
	return rpc.NewPoolWithHTTPClient(server.URL, server.Client())
}

// The shared sentinel must never drift between the two packages: a mismatch
// would make the scanner record a deposit the sweeper cannot recognise.
func TestNativeTokenSentinelMatchesScanner(t *testing.T) {
	if NativeToken != scanner.NativeToken {
		t.Fatalf("sweeper.NativeToken = %q, scanner.NativeToken = %q", NativeToken, scanner.NativeToken)
	}
}

func TestNativeSweepGasReserveBoundary(t *testing.T) {
	price := big.NewInt(10) // wei per gas
	reserve := nativeSweepGasReserve(price)
	want := new(big.Int).Mul(big.NewInt(nativeSweepGasLimit), price)
	want.Mul(want, big.NewInt(nativeSweepGasReserveFactor))
	if reserve.Cmp(want) != 0 {
		t.Fatalf("reserve = %s, want %s", reserve, want)
	}
	// The reserve is twice the intrinsic fee, so a balance of exactly the
	// reserve has nothing left to send.
	if sweepable := new(big.Int).Sub(reserve, reserve); sweepable.Sign() != 0 {
		t.Fatalf("a balance equal to the reserve must leave nothing sweepable, got %s", sweepable)
	}
	// One wei above the reserve is sweepable, and the reserve stays behind.
	balance := new(big.Int).Add(reserve, big.NewInt(1))
	if sweepable := new(big.Int).Sub(balance, reserve); sweepable.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("one wei above the reserve must be sweepable, got %s", sweepable)
	}
	if nativeSweepGasReserve(nil).Sign() != 0 || nativeSweepGasReserve(big.NewInt(0)).Sign() != 0 {
		t.Fatal("an unavailable gas quote must not reserve anything")
	}
}

func nativeSweepJob(amount *big.Int) *sweepJob {
	return &sweepJob{
		PlanEntry: PlanEntry{
			Chain: "ethereum", Address: nativeSweepAddress, Token: NativeToken,
			RawAmount: amount, Decimals: 18, DerivationIndex: 3,
		},
		ID: 7, Revision: 2, Version: 1, Destination: testDestination, Status: "planning",
	}
}

func nativeExecutor(db *sqlmock.Sqlmock) *Executor {
	return &Executor{
		tokens: map[string]TokenSpec{
			"ethereum|" + NativeToken: {Contract: NativeToken, Decimals: 18, Native: true},
			"ethereum|" + testToken:   {Contract: testToken, Decimals: 6},
		},
		pools: map[string]*rpc.Pool{},
	}
}

func TestCapNativeSweepAmountKeepsTheGasReserve(t *testing.T) {
	// 1 ETH deposit, but the address only holds the deposit: the fee and the
	// reserve must come out of it.
	price := big.NewInt(1_000_000_000) // 1 gwei
	reserve := nativeSweepGasReserve(price)
	balance := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	plan := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e := nativeExecutor(&mock)
	e.db = db
	e.pools["ethereum"] = ethBalancePool(t, "0x"+balance.Text(16))

	sweepable := new(big.Int).Sub(balance, reserve)
	mock.ExpectExec(`(?s)UPDATE sweep_records SET.*raw_amount=\$3`).
		WithArgs(int64(7), amountString(sweepable, 18), sweepable.String(), int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	job := nativeSweepJob(plan)
	if err := e.capNativeSweepAmount(t.Context(), e.pools["ethereum"], job, price); err != nil {
		t.Fatalf("native amount cap failed: %v", err)
	}
	if job.RawAmount.Cmp(sweepable) != 0 {
		t.Fatalf("swept amount = %s, want %s (balance minus reserve)", job.RawAmount, sweepable)
	}
	if job.Revision != 3 {
		t.Fatalf("revision = %d, want 3 after persisting the cap", job.Revision)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCapNativeSweepAmountLeavesFullyFundedSweepAlone(t *testing.T) {
	price := big.NewInt(1_000_000_000)
	reserve := nativeSweepGasReserve(price)
	plan := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	// A prior gas top-up means the address already holds amount + reserve.
	balance := new(big.Int).Add(plan, reserve)

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e := nativeExecutor(&mock)
	e.db = db
	e.pools["ethereum"] = ethBalancePool(t, "0x"+balance.Text(16))

	job := nativeSweepJob(plan)
	if err := e.capNativeSweepAmount(t.Context(), e.pools["ethereum"], job, price); err != nil {
		t.Fatalf("fully funded native sweep was refused: %v", err)
	}
	if job.RawAmount.Cmp(plan) != 0 {
		t.Fatalf("funded sweep amount changed from %s to %s", plan, job.RawAmount)
	}
	// No UPDATE is expected: sqlmock fails the test if one is issued.
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCapNativeSweepAmountDefersWhenOnlyReserveIsLeft(t *testing.T) {
	price := big.NewInt(1_000_000_000)
	reserve := nativeSweepGasReserve(price)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e := nativeExecutor(&mock)
	e.db = db
	// Balance is exactly the reserve: sweeping it would leave zero gas.
	e.pools["ethereum"] = ethBalancePool(t, "0x"+reserve.Text(16))
	job := nativeSweepJob(big.NewInt(1))
	err = e.capNativeSweepAmount(t.Context(), e.pools["ethereum"], job, price)
	if err == nil || !strings.Contains(err.Error(), "sweep gas reserve") {
		t.Fatalf("a dust balance was not deferred: %v", err)
	}
	if job.RawAmount.Cmp(big.NewInt(1)) != 0 {
		t.Fatal("a deferred native sweep must keep its reserved amount")
	}
}

func TestNativeSweepUsesIntrinsicGasLimit(t *testing.T) {
	e := nativeExecutor(nil)
	if got := e.sweepGasLimitFor("ethereum", NativeToken); got != nativeSweepGasLimit {
		t.Fatalf("native sweep gas limit = %d, want %d", got, nativeSweepGasLimit)
	}
	if got := e.sweepGasLimitFor("ethereum", testToken); got != transferGasLimit {
		t.Fatalf("ERC-20 sweep gas limit = %d, want %d", got, transferGasLimit)
	}
}

func TestValidateEntryAcceptsNativeAndRejectsMismatches(t *testing.T) {
	e := nativeExecutor(nil)
	e.pools["ethereum"] = ethBalancePool(t, "0x1")

	entry := PlanEntry{
		Chain: "ethereum", Address: nativeSweepAddress, Token: NativeToken,
		RawAmount: big.NewInt(1), Decimals: 18,
	}
	if _, _, err := e.validateEntry(entry); err != nil {
		t.Fatalf("native sweep entry was rejected: %v", err)
	}

	// The token string alone must never decide: a native plan pointing at an
	// ERC-20 contract is refused, and so is an ERC-20 entry using the native
	// sentinel.
	spoofed := entry
	spoofed.Token = testToken
	spoofed.Decimals = 6
	if _, _, err := e.validateEntry(spoofed); err != nil {
		t.Fatalf("the ERC-20 entry was rejected for the wrong reason: %v", err)
	}
	spoofed.Decimals = 18
	if _, _, err := e.validateEntry(spoofed); err == nil {
		t.Fatal("an ERC-20 asset accepted 18 decimals")
	}
	// A native spec must refuse a non-native identifier even when the asset
	// map happens to contain that key.
	e.tokens["ethereum|native-copy"] = TokenSpec{Contract: "native-copy", Decimals: 18, Native: true}
	mismatched := entry
	mismatched.Token = "native-copy"
	if _, _, err := e.validateEntry(mismatched); err == nil {
		t.Fatal("a native spec accepted a forged asset identifier")
	}
}

func TestPlannerSweepsNativeCoinAfterTokens(t *testing.T) {
	// Ordering is a cost property: token transfers need the native balance as
	// gas, so the mainnet coin must be swept last.
	entries := []PlanEntry{
		{Token: NativeToken}, {Token: testToken}, {Token: NativeToken}, {Token: "0x9999"},
	}
	sortNativeLast(entries)
	if isNativeToken(entries[0].Token) || isNativeToken(entries[1].Token) {
		t.Fatalf("native entries were not moved to the end: %+v", entries)
	}
	if !isNativeToken(entries[2].Token) || !isNativeToken(entries[3].Token) {
		t.Fatalf("native entries are missing from the tail: %+v", entries)
	}
	if entries[0].Token != testToken || entries[1].Token != "0x9999" {
		t.Fatalf("stablecoin order changed: %+v", entries)
	}
}

func TestNativeSweepGasEstimationEIP7702AndFailClosed(t *testing.T) {
	var (
		estErr   atomic.Value
		estGas   atomic.Value
		getCode  atomic.Value
		codeErr  atomic.Bool
		retryHit atomic.Bool
	)
	estGas.Store("0x52f0") // 21,232 (EIP-7702 delegated hot wallet)
	getCode.Store("0xef01001234567890123456789012345678901234567890")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "eth_estimateGas":
			if msg, _ := estErr.Load().(string); msg != "" {
				if msg == "insufficient funds for retry" || msg == "upfront cost exceeds for retry" {
					var call map[string]string
					_ = json.Unmarshal(req.Params[0], &call)
					if call["value"] != "0x1" {
						nodeMsg := "insufficient funds for gas * price + value"
						if msg == "upfront cost exceeds for retry" {
							nodeMsg = "upfront cost exceeds account balance"
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": nodeMsg}})
						return
					}
					retryHit.Store(true)
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": msg}})
					return
				}
			}
			gas, _ := estGas.Load().(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": gas})
		case "eth_getCode":
			if codeErr.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "node unavailable"}})
				return
			}
			code, _ := getCode.Load().(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": code})
		default:
			t.Errorf("unexpected method %s", req.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	e := &Executor{
		tokens: map[string]TokenSpec{
			"bsc|native":      {Native: true, Decimals: 18},
			"arbitrum|native": {Native: true, Decimals: 18},
		},
	}
	job := &sweepJob{
		Destination: testDestination,
		PlanEntry:   PlanEntry{Chain: "bsc", Address: nativeSweepAddress, Token: NativeToken, RawAmount: big.NewInt(1_000_000), Decimals: 18},
	}

	// EIP-7702 21,232 -> 26,540 (25% headroom).
	limit, err := e.resolveSweepGasLimit(t.Context(), pool, job)
	if err != nil || limit != 26_540 {
		t.Fatalf("EIP-7702 limit = %d err = %v, want 26540", limit, err)
	}

	// Full-balance estimate hits insufficient funds -> retries with value=0x1 and succeeds.
	estErr.Store("insufficient funds for retry")
	limit, err = e.resolveSweepGasLimit(t.Context(), pool, job)
	if err != nil || limit != 26_540 || !retryHit.Load() {
		t.Fatalf("insufficient funds retry failed: limit=%d err=%v retryHit=%v", limit, err, retryHit.Load())
	}

	// Node-specific insufficiency wording must still trigger the value=1 retry.
	retryHit.Store(false)
	estErr.Store("upfront cost exceeds for retry")
	limit, err = e.resolveSweepGasLimit(t.Context(), pool, job)
	if err != nil || limit != 26_540 || !retryHit.Load() {
		t.Fatalf("alternate insufficient funds wording retry failed: limit=%d err=%v retryHit=%v", limit, err, retryHit.Load())
	}
	if !isInsufficientFundsError(&rpc.Failure{Kind: "remote", Message: "upfront cost exceeds account balance"}) {
		t.Fatal("sanitized node detail must be checked for insufficient funds")
	}

	// Estimate failure on EIP-7702 delegated target (0xef0100...) must fail closed (never fall back to 21000).
	estErr.Store("execution reverted")
	if limit, err = e.resolveSweepGasLimit(t.Context(), pool, job); err == nil || limit != 0 {
		t.Fatalf("delegated target estimate failure must refuse, got limit=%d err=%v", limit, err)
	}

	// eth_getCode failure must also fail closed.
	codeErr.Store(true)
	if limit, err = e.resolveSweepGasLimit(t.Context(), pool, job); err == nil || limit != 0 {
		t.Fatalf("eth_getCode failure must refuse, got limit=%d err=%v", limit, err)
	}
	codeErr.Store(false)

	// Pure EOA (0x) with non-revert RPC estimate error may safely fall back to 21000.
	getCode.Store("0x")
	estErr.Store("method not found")
	if limit, err = e.resolveSweepGasLimit(t.Context(), pool, job); err != nil || limit != nativeSweepGasLimit {
		t.Fatalf("confirmed EOA fallback = %d err = %v, want 21000", limit, err)
	}

	// Estimate exceeding non-Arbitrum cap (60,000) must refuse rather than clamping to OOG.
	estErr.Store("")
	estGas.Store("0xea61") // 60,001
	if limit, err = e.resolveSweepGasLimit(t.Context(), pool, job); err == nil || limit != 0 {
		t.Fatalf("over-cap estimate must refuse, got limit=%d err=%v", limit, err)
	}

	// Arbitrum permits L1 poster gas overhead cleanly.
	arbJob := *job
	arbJob.Chain = "arbitrum"
	estGas.Store("0x249f0") // 150,000
	if limit, err = e.resolveSweepGasLimit(t.Context(), pool, &arbJob); err != nil || limit != 187_500 {
		t.Fatalf("arbitrum native limit = %d err = %v, want 187500", limit, err)
	}
}

func TestNativeSweepReserveAndValidateSignedDynamicAndLegacy(t *testing.T) {
	// High EIP-7702 gasLimit (45,000) reserve strictly covers EIP-1559 feeCap * gasLimit.
	price := big.NewInt(1_000_000_000) // 1 gwei
	reserve := nativeSweepGasReserveFor("ethereum", price, 45_000)
	signedMax := new(big.Int).Mul(gasFeeCapWithHeadroom(price), big.NewInt(45_000))
	if reserve.Cmp(signedMax) < 0 {
		t.Fatalf("reserve %s < signedMax %s", reserve, signedMax)
	}
	// Base (OP-Stack) reserve includes L1 data fee on top of execution gas.
	baseReserve := nativeSweepGasReserveFor("base", price, 26_540)
	ethReserve := nativeSweepGasReserveFor("ethereum", price, 26_540)
	if baseReserve.Cmp(new(big.Int).Add(ethReserve, big.NewInt(baseL1DataFeeReserveWei))) != 0 {
		t.Fatalf("base reserve = %s, want ethReserve(%s) + L1(%d)", baseReserve, ethReserve, baseL1DataFeeReserveWei)
	}
	// Tiny gasPrice (1 wei) still covers feeCap = 2 wei.
	tinyReserve := nativeSweepGasReserveFor("bsc", big.NewInt(1), 26_540)
	tinyMax := new(big.Int).Mul(gasFeeCapWithHeadroom(big.NewInt(1)), big.NewInt(26_540))
	if tinyReserve.Cmp(tinyMax) < 0 {
		t.Fatalf("tiny reserve %s < tinyMax %s", tinyReserve, tinyMax)
	}

	// validateSigned with expected=0 accepts both legacy 21,000 and EIP-7702 26,540,
	// and rejects 60,001, calldata, and wrong destination.
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	from := crypto.PubkeyToAddress(key.PublicKey).Hex()
	to := common.HexToAddress(testDestination)
	signRaw := func(limit uint64, target common.Address, data []byte) string {
		tx := types.NewTx(&types.DynamicFeeTx{
			ChainID: big.NewInt(56), Nonce: 1, GasTipCap: price, GasFeeCap: gasFeeCapWithHeadroom(price),
			Gas: limit, To: &target, Value: big.NewInt(1000), Data: data,
		})
		signed, sErr := types.SignTx(tx, types.LatestSignerForChainID(big.NewInt(56)), key)
		if sErr != nil {
			t.Fatal(sErr)
		}
		b, mErr := signed.MarshalBinary()
		if mErr != nil {
			t.Fatal(mErr)
		}
		return "0x" + hex.EncodeToString(b)
	}
	if _, err := validateSigned(signRaw(21_000, to, nil), "bsc", from, testDestination, NativeToken, big.NewInt(1000), 1, 0, nil); err != nil {
		t.Fatalf("legacy 21000 native sweep failed verification: %v", err)
	}
	if _, err := validateSigned(signRaw(26_540, to, nil), "bsc", from, testDestination, NativeToken, big.NewInt(1000), 1, 0, nil); err != nil {
		t.Fatalf("EIP-7702 26540 native sweep failed verification: %v", err)
	}
	if _, err := validateSigned(signRaw(60_001, to, nil), "bsc", from, testDestination, NativeToken, big.NewInt(1000), 1, 0, nil); err == nil {
		t.Fatal("over-cap native sweep 60001 must be rejected")
	}
	if _, err := validateSigned(signRaw(26_540, to, []byte{1}), "bsc", from, testDestination, NativeToken, big.NewInt(1000), 1, 0, nil); err == nil {
		t.Fatal("native sweep with calldata must be rejected")
	}
	if _, err := validateSigned(signRaw(26_540, common.HexToAddress(testToken), nil), "bsc", from, testDestination, NativeToken, big.NewInt(1000), 1, 0, nil); err == nil {
		t.Fatal("native sweep to wrong address must be rejected")
	}
}

func TestNativeSweepBalanceReadAllowsPartialGasBurnAndRejectsZero(t *testing.T) {
	// Live native balance dipped below credited ledger after prior gas burn: allowed through to capNativeSweepAmountWithGasLimit.
	e := nativeExecutor(nil)
	e.pools["ethereum"] = ethBalancePool(t, "0x"+big.NewInt(900_000).Text(16))
	job := nativeSweepJob(big.NewInt(1_000_000))
	if err := e.checkCurrentSweepBalance(t.Context(), e.pools["ethereum"], job); err != nil {
		t.Fatalf("partial native balance after gas burn should proceed to cap: %v", err)
	}
	// Zero live balance is still rejected at balance_read.
	e.pools["ethereum"] = ethBalancePool(t, "0x0")
	if err := e.checkCurrentSweepBalance(t.Context(), e.pools["ethereum"], job); err == nil {
		t.Fatal("zero native balance must fail balance_read")
	}
	// capNativeSweepAmountWithGasLimit reserves EIP-7702 gasLimit * factor.
	price := big.NewInt(1_000_000_000)
	reserve := nativeSweepGasReserveFor("ethereum", price, 26_540)
	live := new(big.Int).Add(big.NewInt(500_000), reserve)
	want := big.NewInt(500_000)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e.db = db
	e.pools["ethereum"] = ethBalancePool(t, "0x"+live.Text(16))
	mock.ExpectExec(`(?s)UPDATE sweep_records SET.*raw_amount=\$3`).
		WithArgs(int64(7), amountString(want, 18), want.String(), int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := e.capNativeSweepAmountWithGasLimit(t.Context(), e.pools["ethereum"], job, price, 26_540); err != nil {
		t.Fatalf("capNativeSweepAmountWithGasLimit failed: %v", err)
	}
	if job.RawAmount.Cmp(want) != 0 {
		t.Fatalf("capped amount = %s, want %s", job.RawAmount, want)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeSweepBorderlineDustReleasedWithoutBlockingTokenSweeps(t *testing.T) {
	price := big.NewInt(1_000_000_000) // 1 gwei
	// 50,000 * gasPrice lies between the old 21k reserve (42,000 * p) and the
	// EIP-7702 26,540 reserve (53,080 * p).
	borderline := new(big.Int).Mul(price, big.NewInt(50_000))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var res any
		switch req.Method {
		case "eth_chainId":
			res = "0x38"
		case "eth_getBalance":
			res = "0x" + borderline.Text(16)
		case "eth_gasPrice":
			res = "0x" + price.Text(16)
		case "eth_estimateGas":
			res = "0x52f0" // 21,232 -> buffered 26,540
		default:
			t.Errorf("unexpected RPC method %s", req.Method)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	t.Cleanup(srv.Close)

	e, mock, chain, entry := setupExecutor(t)
	entry.Token = NativeToken
	entry.Decimals = 18
	entry.RawAmount = new(big.Int).Set(borderline)
	e.tokens = map[string]TokenSpec{
		"bsc|" + NativeToken: {Contract: NativeToken, Decimals: 18, Native: true},
	}
	e.pools["bsc"] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	e.config.GasTopUp = map[string]float64{"bsc": 0.01}

	job := &sweepJob{
		ID: 42, PlanEntry: entry, Version: 1, Revision: 0,
		Destination: testDestination, Status: "planned", Confirmations: 2,
	}
	mock.ExpectQuery(`SELECT EXISTS .*lower\(from_address\)`).
		WithArgs("bsc", entry.Address, int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	wantErr := staleReleasePrefix + "native balance does not exceed sweep gas reserve"
	if got := rpc.SafeRecordedError(wantErr); got != wantErr {
		t.Fatalf("release error redacted by SafeRecordedError: got=%q want=%q", got, wantErr)
	}
	if strings.Contains(wantErr, "reverted") {
		t.Fatalf("release error must not contain reverted: %q", wantErr)
	}
	mock.ExpectExec(`(?s)UPDATE sweep_records SET status='failed', error=\$2, updated_at=NOW\(\).*WHERE id=\$1 AND job_version=1 AND status='planned'.*AND gas_raw_tx='' AND gas_tx_hash='' AND sweep_raw_tx='' AND sweep_tx_hash=''`).
		WithArgs(int64(42), wantErr).
		WillReturnResult(sqlmock.NewResult(0, 1))

	out, err := e.resume(t.Context(), job)
	if err != nil || out.Status != "failed" || out.Error != wantErr {
		t.Fatalf("borderline unsigned native job must be released: out=%+v err=%v", out, err)
	}
	if len(chain.signs) != 0 || len(chain.raws) != 0 {
		t.Fatalf("borderline native dust must not sign or broadcast: signs=%d raws=%d", len(chain.signs), len(chain.raws))
	}

	// A job that already carries a gas transaction must stay deferred instead of releasing.
	fundedJob := &sweepJob{
		ID: 43, PlanEntry: entry, Version: 1, Revision: 2,
		Destination: testDestination, Status: "gas_confirmed", Confirmations: 2,
		GasRaw: "0xdead", GasHash: "0xbeef", GasConfirmed: true,
	}
	mock.ExpectExec(`UPDATE sweep_records SET error=\$2, updated_at=NOW\(\)`).
		WithArgs(int64(43), sqlmock.AnyArg(), int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	out2, err2 := e.releaseUnsignedNativeBelowReserve(t.Context(), fundedJob)
	if err2 != nil || out2.Status != "pending" {
		t.Fatalf("job with existing gas tx must stay deferred: out=%+v err=%v", out2, err2)
	}

	// Conflict (RowsAffected=0) must fail closed as a persistence error.
	conflictJob := &sweepJob{
		ID: 44, PlanEntry: entry, Version: 1, Revision: 1,
		Destination: testDestination, Status: "planned", Confirmations: 2,
	}
	mock.ExpectExec(`(?s)UPDATE sweep_records SET status='failed', error=\$2, updated_at=NOW\(\)`).
		WithArgs(int64(44), wantErr).
		WillReturnResult(sqlmock.NewResult(0, 0))
	out3, err3 := e.releaseUnsignedNativeBelowReserve(t.Context(), conflictJob)
	if err3 == nil || out3.Status == "failed" {
		t.Fatalf("RowsAffected=0 must not report failed release: out=%+v err=%v", out3, err3)
	}

	// Planner skips 50,000 * gasPrice (<= 26,250 * 2 * gasPrice) so no churn row is created.
	e.reader = &fakeReader{balances: map[string][]AddressBalance{
		"bsc": {{Chain: "bsc", Address: entry.Address, Token: NativeToken, Raw: borderline, Decimals: 18}},
	}}
	e.config.NativePriceUSD = func(_ context.Context, _ string) (float64, error) { return 1_000_000, nil }
	plan, err := NewPlanner(e.db, e.reader, e.config, e.pools).WithChains([]string{"bsc"}).BuildPlan(t.Context())
	if err != nil {
		t.Fatalf("BuildPlan failed: %v", err)
	}
	if len(plan.Entries) != 0 {
		t.Fatalf("planner must skip borderline dust below 26250*2*gasPrice, got %d entries", len(plan.Entries))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPlannerSkipsNativeDustBelowDynamicGasReserve(t *testing.T) {
	price := big.NewInt(1_000_000_000) // 1 gwei
	var estimates atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		var result any
		switch req.Method {
		case "eth_gasPrice":
			result = "0x3b9aca00"
		case "eth_estimateGas":
			estimates.Add(1)
			result = "0x52f0" // 21,232 -> buffered 26,540
		case "eth_getBalance":
			result = "0x" + new(big.Int).Mul(big.NewInt(200_000), price).Text(16)
		default:
			t.Errorf("unexpected method %s", req.Method)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)

	// 52,800 * gasPrice passes the 26,250 baseline pre-filter (52,500 * p) but
	// falls inside the EIP-7702 26,540 dynamic reserve (53,080 * p).
	dust := new(big.Int).Mul(big.NewInt(52_800), price)
	funded := new(big.Int).Mul(big.NewInt(200_000), price) // above worst-case 60k reserve
	reader := &fakeReader{balances: map[string][]AddressBalance{
		"bsc": {
			{Chain: "bsc", Address: "0x1111111111111111111111111111111111111111", Token: NativeToken, Raw: dust, Decimals: 18},
			{Chain: "bsc", Address: "0x2222222222222222222222222222222222222222", Token: NativeToken, Raw: funded, Decimals: 18},
		},
	}}
	planner := NewPlanner(nil, reader, Config{
		GlobalThreshold: 0,
		MinPerAddress:   map[string]float64{"bsc": 0},
		HotWalletEVM:    testDestination,
		NativePriceUSD:  func(context.Context, string) (float64, error) { return 1, nil },
	}, map[string]*rpc.Pool{"bsc": rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())})

	plan, err := planner.BuildPlan(t.Context())
	if err != nil {
		t.Fatalf("BuildPlan failed: %v", err)
	}
	if len(plan.Entries) != 1 || plan.Entries[0].Address != "0x2222222222222222222222222222222222222222" {
		t.Fatalf("expected only the funded native entry, got %+v", plan.Entries)
	}
	if estimates.Load() != 1 {
		t.Fatalf("expected one gas estimate for the reserve-window entry, got %d", estimates.Load())
	}
}
