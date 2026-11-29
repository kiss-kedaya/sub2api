package cryptopay

import (
	"context"
	"crypto/ecdsa"
	"database/sql/driver"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/sweeper"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet/shards"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

const testUSDTBSC = "0x55d398326f99059ff775485246999027b3197955"

func TestAutoGasDispatcherQueueDeduplicationAndNonBlocking(t *testing.T) {
	d := newAutoGasDispatcher(nil, 1)
	d.cancel = func() {} // enable Enqueue without starting worker

	// Native token and zero userID are ignored.
	require.False(t, d.Enqueue(scanner.Transfer{Chain: ChainBSC, To: "0x0000000000000000000000000000000000000011", Token: scanner.NativeToken}, 18, 42))
	require.False(t, d.Enqueue(scanner.Transfer{Chain: ChainBSC, To: "0x0000000000000000000000000000000000000011", Token: testUSDTBSC}, 6, 0))

	// Case-insensitive deduplication on (chain, address, token).
	tr1 := scanner.Transfer{Chain: ChainBSC, To: "0xAaBbCcDdEeFf0011223344556677889900112233", Token: strings.ToUpper(testUSDTBSC)}
	tr2 := scanner.Transfer{Chain: "BSC", To: "0xaabbccddeeff0011223344556677889900112233", Token: strings.ToLower(testUSDTBSC)}
	require.True(t, d.Enqueue(tr1, 6, 42))
	require.False(t, d.Enqueue(tr2, 6, 42))

	// Saturate queue up to autoGasQueueCapacity; next Enqueue must return false
	// immediately without blocking.
	for i := 0; i < autoGasQueueCapacity-1; i++ {
		addr := fmt.Sprintf("0x%040x", i+100)
		require.True(t, d.Enqueue(scanner.Transfer{Chain: ChainBSC, To: addr, Token: testUSDTBSC}, 6, 42))
	}
	done := make(chan bool, 1)
	go func() {
		done <- d.Enqueue(scanner.Transfer{Chain: ChainBSC, To: "0x0000000000000000000000000000000000009999", Token: testUSDTBSC}, 6, 42)
	}()
	select {
	case ok := <-done:
		require.False(t, ok, "full queue must drop without blocking scanner")
	case <-time.After(time.Second):
		t.Fatal("Enqueue blocked on full queue")
	}
}

func TestAutoGasIntegrationWithLedgerAndSequencer(t *testing.T) {
	hotKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	hotAddr := crypto.PubkeyToAddress(hotKey.PublicKey).Hex()
	depositAddr := "0x0000000000000000000000000000000000000abc"
	destAddr := "0x2222222222222222222222222222222222222222"

	var broadcasts atomic.Int32
	var lastRaw atomic.Value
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
		case "eth_gasPrice":
			res = "0x3b9aca00" // 1 gwei
		case "eth_getBalance":
			if strings.EqualFold(param(0), hotAddr) {
				res = "0x8ac7230489e80000" // 10 BNB
			} else {
				res = "0x0" // deposit address has zero gas
			}
		case "eth_getTransactionCount":
			res = "0x5"
		case "eth_sendRawTransaction":
			broadcasts.Add(1)
			raw := param(0)
			lastRaw.Store(raw)
			var tx types.Transaction
			_ = tx.UnmarshalBinary(common.FromHex(raw))
			res = tx.Hash().Hex()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)

	addrStore := &autoGasAddrStore{
		assigns: map[string]*addresses.Assignment{
			"evm|" + strings.ToLower(depositAddr): {ID: 1, UserID: 42, Family: addresses.FamilyEVM, Address: depositAddr, DerivationIndex: 3, Status: "active"},
		},
	}
	addrSvc := addresses.NewService(addrStore, nil)

	cfg := DefaultCryptoConfig()
	cfg.Enabled = true
	cfg.Chains = []string{ChainBSC}
	cfg.HotWalletEVM = destAddr
	cfg.SweepMinPerAddress = map[string]float64{ChainBSC: 3}
	cfg.GasTopUp = map[string]float64{ChainBSC: 0.002}
	cfg.Confirmations = map[string]int{ChainBSC: 3}

	seq := sweeper.NewGasSequencer(4)
	wlt := &autoGasTestWallet{hotAddr: hotAddr, hotKey: hotKey}
	exec := sweeper.NewExecutor(db, map[string]*rpc.Pool{ChainBSC: pool}, wlt, sweeper.Config{
		Confirmations:    map[string]uint64{ChainBSC: 3},
		MinPerAddress:    map[string]float64{ChainBSC: 3},
		GlobalThreshold:  1000,
		GasTopUp:         cfg.GasTopUp,
		HotWalletEVM:     destAddr,
		SweepConcurrency: 4,
		MaxInFlightGas:   4,
	}, sweepTokenSpecs(), newBalanceReader(db, sweepDecimalsByAsset()), 0)
	exec.SetGasSequencer(seq)

	svc := &Service{
		db:           db,
		config:       cfg,
		pools:        map[string]*rpc.Pool{ChainBSC: pool},
		addresses:    addrSvc,
		executor:     exec,
		gasSequencer: seq,
	}
	disp := newAutoGasDispatcher(svc, 1)
	disp.Start(t.Context())
	defer disp.Stop()
	svc.autoGas = disp

	// Expectations for Ledger.Process -> CurrentBalance -> DispatchGasTopUp -> GasSequencer.
	tr := scanner.Transfer{
		Chain:       ChainBSC,
		TxHash:      "0x1111111111111111111111111111111111111111111111111111111111111111",
		LogIndex:    0,
		From:        "0x9999999999999999999999999999999999999999",
		To:          depositAddr,
		Token:       testUSDTBSC,
		Amount:      big.NewInt(5_000_000_000_000_000_000), // 5 USDT (18 decimals on BSC)
		BlockNumber: 100,
		BlockHash:   "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}

	mock.ExpectQuery(`SELECT d\.status, COALESCE\(d\.order_id, o\.id\)`).
		WithArgs(tr.Chain, tr.TxHash, tr.LogIndex, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"status", "order_id", "user_id", "amount", "native_price_usd", "native_price_at", "native_price_source"}))
	mock.ExpectExec(`INSERT INTO deposit_transactions`).
		WithArgs(tr.Chain, tr.TxHash, tr.LogIndex, tr.From, tr.To, tr.Token, "5", tr.BlockNumber, tr.BlockHash).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`(?s)UPDATE deposit_transactions\s+SET status = 'credited'.*AND status = 'pending'`).
		WithArgs(tr.Chain, tr.TxHash, tr.LogIndex, false).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// CurrentBalance in autoGasDispatcher
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT SUM\(d\.amount\)`).
		WithArgs(ChainBSC, depositAddr, testUSDTBSC).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "derivation_index"}).AddRow("5", int64(3)))
	// Active job check in DispatchGasTopUp
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM sweep_records`).
		WithArgs(ChainBSC, depositAddr).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	// createJob
	mock.ExpectQuery(`INSERT INTO sweep_records`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(77)))
	// queryInFlightGasRows inside GasSequencer
	mock.ExpectQuery(`SELECT id, gas_nonce, gas_amount, gas_raw_tx, error`).
		WithArgs(ChainBSC, int64(77), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))
	// saveJob gas_pending (pre-broadcast blocker) + post-RPC-accept clear.
	mock.ExpectExec(`UPDATE sweep_records SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	led := ledger.New(db, noopAutoGasCreditor{}, newAddressResolver(addrSvc), 0.001, 10000, 6.7)
	led.SetCreditedNotifier(func(_ context.Context, tr scanner.Transfer, decimals int, userID int64, _ float64, _ bool) {
		svc.autoGas.Enqueue(tr, decimals, userID)
	})

	credited, err := led.Process(t.Context(), tr, 18)
	require.NoError(t, err)
	require.True(t, credited)

	require.Eventually(t, func() bool {
		return broadcasts.Load() == 1 && mock.ExpectationsWereMet() == nil
	}, 3*time.Second, 10*time.Millisecond, "autoGasDispatcher should broadcast gas top-up and persist post-RPC state")

	rawBroadcast, ok := lastRaw.Load().(string)
	require.True(t, ok)
	var tx types.Transaction
	require.NoError(t, tx.UnmarshalBinary(common.FromHex(rawBroadcast)))
	require.Equal(t, uint64(5), tx.Nonce())
	require.Equal(t, strings.ToLower(depositAddr), strings.ToLower(tx.To().Hex()))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAutoGasSkipsBelowThresholdAndDisabledAndLockedV3(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)

	depositAddr := "0x0000000000000000000000000000000000000abc"
	addrStore := &autoGasAddrStore{
		assigns: map[string]*addresses.Assignment{
			"evm|" + strings.ToLower(depositAddr): {ID: 1, UserID: 42, Family: addresses.FamilyEVM, Address: depositAddr, DerivationIndex: 3, Status: "active"},
		},
	}
	addrSvc := addresses.NewService(addrStore, nil)

	// 1) AutoGasOnDeposit = false -> skips immediately with zero DB/RPC calls.
	cfgOff := DefaultCryptoConfig()
	cfgOff.Enabled = true
	cfgOff.Chains = []string{ChainBSC}
	cfgOff.HotWalletEVM = "0x2222222222222222222222222222222222222222"
	cfgOff.AutoGasOnDeposit = boolPtr(false)
	svcOff := &Service{db: db, config: cfgOff, addresses: addrSvc, executor: &sweeper.Executor{}}
	dOff := newAutoGasDispatcher(svcOff, 1)
	dOff.processItem(t.Context(), autoGasItem{Chain: ChainBSC, Address: depositAddr, Token: testUSDTBSC, Decimals: 18})

	// 2) Below SweepMinPerAddress (1.5 < 3) -> reads balance, returns cleanly without touching sweep_records.
	cfgOn := cfgOff
	cfgOn.AutoGasOnDeposit = boolPtr(true)
	cfgOn.SweepMinPerAddress = map[string]float64{ChainBSC: 3}
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT SUM\(d\.amount\)`).
		WithArgs(ChainBSC, depositAddr, testUSDTBSC).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "derivation_index"}).AddRow("1.5", int64(3)))
	svcOn := &Service{db: db, config: cfgOn, addresses: addrSvc, executor: &sweeper.Executor{}}
	dOn := newAutoGasDispatcher(svcOn, 1)
	dOn.processItem(t.Context(), autoGasItem{Chain: ChainBSC, Address: depositAddr, Token: testUSDTBSC, Decimals: 18})

	// 3) Locked v3 vault without auto-share -> fails closed quietly after unsealForRun's SignerLocked / UnlockAutoSigner.
	v3Mgr := wallet.New(db, masterKeyForTest)
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT SUM\(d\.amount\)`).
		WithArgs(ChainBSC, depositAddr, testUSDTBSC).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "derivation_index"}).AddRow("5", int64(3)))
	mock.ExpectQuery("SELECT value FROM settings").
		WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("sub2api-wallet:v3:deadbeef"))
	mock.ExpectQuery("SELECT value FROM settings").
		WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{}`))
	svcV3 := &Service{db: db, config: cfgOn, addresses: addrSvc, wallet: v3Mgr, executor: &sweeper.Executor{}}
	dV3 := newAutoGasDispatcher(svcV3, 1)
	dV3.processItem(t.Context(), autoGasItem{Chain: ChainBSC, Address: depositAddr, Token: testUSDTBSC, Decimals: 18})

	require.NoError(t, mock.ExpectationsWereMet())
}

type captureStringArg struct {
	out *string
}

func (c captureStringArg) Match(v driver.Value) bool {
	if s, ok := v.(string); ok {
		*c.out = s
		return true
	}
	return false
}

// TestAutoGasV3LockSignerCoordinationUnderSweepMu reproduces Challenger Bug 2
// and proves under -race that:
//  1. autoGasDispatcher acquires sweepMu unconditionally when wlt != nil, so
//     a concurrent LockSigner() under sweepMu cannot wipe dataKey between
//     AuthorizeSweep and SignEVM even when the v3 vault started unlocked.
//  2. When sweepMu is already held (e.g., by runScheduledSweep), autoGas
//     skips cleanly instead of bypassing sweepMu while SignerLocked == false.
//  3. runScheduledSweep holds sweepMu across UnlockAutoSigner -> LockSigner().
func TestAutoGasV3LockSignerCoordinationUnderSweepMu(t *testing.T) {
	const (
		depositMnemonic = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
		hotMnemonic     = "legal winner thank year wave sausage worth useful legal winner thank yellow"
	)
	setupDB, setupMock, err := sqlmock.New()
	require.NoError(t, err)
	setupDB.SetMaxOpenConns(1)
	defer func() { _ = setupDB.Close() }()

	setupMgr := wallet.New(setupDB, masterKeyForTest)
	var vaultV2, vaultV3, shardsJSON string
	// Initialize v2 vault.
	setupMock.ExpectBegin()
	setupMock.ExpectQuery("pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR UPDATE`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	setupMock.ExpectQuery(`SELECT chain_family, derivation_index, address FROM crypto_address_pool`).
		WillReturnRows(sqlmock.NewRows([]string{"chain_family", "derivation_index", "address"}))
	setupMock.ExpectExec(`INSERT INTO settings`).WithArgs(settingVaultForTest, captureStringArg{&vaultV2}).
		WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectExec(`INSERT INTO crypto_signer_audit`).WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectCommit()
	require.NoError(t, setupMgr.Initialize(t.Context(), depositMnemonic, hotMnemonic))

	// Derive real deposit address at index 3 so SignEVM's gas-target verification passes.
	setupMock.ExpectBegin()
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR SHARE`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV2))
	setupMock.ExpectExec(`INSERT INTO crypto_signer_audit`).WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectCommit()
	derivedAddrs, err := setupMgr.Derive(t.Context(), 3, 1)
	require.NoError(t, err)
	require.Len(t, derivedAddrs, 1)
	depositAddr := derivedAddrs[0].EVM

	// Migrate to real v3 vault via SetupShards.
	dataKey := make([]byte, 32)
	for i := range dataKey {
		dataKey[i] = byte(i + 7)
	}
	split, err := shards.Split(dataKey, shards.DefaultThreshold, shards.DefaultTotal)
	require.NoError(t, err)
	commitment := shards.Commitment(dataKey)
	commitmentB64 := base64.StdEncoding.EncodeToString(commitment[:])

	setupMock.ExpectBegin()
	setupMock.ExpectQuery("pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR UPDATE`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV2))
	setupMock.ExpectQuery(`SELECT chain_family, derivation_index, address FROM crypto_address_pool`).
		WillReturnRows(sqlmock.NewRows([]string{"chain_family", "derivation_index", "address"}))
	setupMock.ExpectExec(`UPDATE settings SET value = \$2`).WithArgs(settingVaultForTest, captureStringArg{&vaultV3}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	setupMock.ExpectExec(`INSERT INTO settings`).WithArgs("crypto.signer.vault.shards", captureStringArg{&shardsJSON}).
		WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectExec(`INSERT INTO settings`).WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectExec(`INSERT INTO crypto_signer_audit`).WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectCommit()
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsJSON))
	_, err = setupMgr.SetupShards(t.Context(), wallet.ShardSetupRequest{
		DataKey:          dataKey,
		ShareA:           split[0].String(),
		ConfirmShare:     split[1].String(),
		Commitment:       commitmentB64,
		RiskAcknowledged: true,
	})
	require.NoError(t, err)
	require.NoError(t, setupMock.ExpectationsWereMet())

	// Enable auto-sweep share for subtest 3.
	var shardsAutoJSON string
	setupMock.ExpectQuery(`SELECT COUNT\(\*\) FROM crypto_signer_audit`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsJSON))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	setupMock.ExpectBegin()
	setupMock.ExpectQuery("pg_try_advisory_xact_lock").WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsJSON))
	setupMock.ExpectExec(`INSERT INTO settings`).WithArgs("crypto.signer.vault.shards", captureStringArg{&shardsAutoJSON}).
		WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectExec(`INSERT INTO crypto_signer_audit`).WillReturnResult(sqlmock.NewResult(1, 1))
	setupMock.ExpectCommit()
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	setupMock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsAutoJSON))
	_, err = setupMgr.EnableAutoSweep(t.Context(), split[2].String())
	require.NoError(t, err)
	require.NoError(t, setupMock.ExpectationsWereMet())

	// Run DB + RPC server for live coordination test.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)

	v3Mgr := wallet.New(db, masterKeyForTest)
	destAddr := "0x2222222222222222222222222222222222222222"
	require.NoError(t, v3Mgr.SetDestination(destAddr))

	// Unlock v3Mgr initially so SignerLocked(ctx) == false (the exact precondition of Bug 2).
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM crypto_signer_audit`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsAutoJSON))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	require.NoError(t, v3Mgr.UnlockSigner(t.Context(), split[1].String()))

	expectVaultTx := func() {
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1 FOR SHARE`).WithArgs(settingVaultForTest).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
		mock.ExpectExec(`INSERT INTO crypto_signer_audit`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
	}
	expectVaultTx()
	hot, err := v3Mgr.HotAddresses(t.Context())
	require.NoError(t, err)

	addrStore := &autoGasAddrStore{
		assigns: map[string]*addresses.Assignment{
			"evm|" + strings.ToLower(depositAddr): {ID: 1, UserID: 42, Family: addresses.FamilyEVM, Address: depositAddr, DerivationIndex: 3, Status: "active"},
		},
	}
	addrSvc := addresses.NewService(addrStore, nil)

	inFlightEntered := make(chan struct{})
	releaseNonceRead := make(chan struct{})
	var enteredOnce sync.Once
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseNonceRead) }) }
	var broadcasts atomic.Int32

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
		case "eth_gasPrice":
			res = "0x3b9aca00"
		case "eth_getBalance":
			if strings.EqualFold(param(0), hot.EVM) {
				res = "0x8ac7230489e80000"
			} else {
				res = "0x0"
			}
		case "eth_getTransactionCount":
			enteredOnce.Do(func() { close(inFlightEntered) })
			<-releaseNonceRead
			res = "0x5"
		case "eth_sendRawTransaction":
			broadcasts.Add(1)
			raw := param(0)
			var tx types.Transaction
			_ = tx.UnmarshalBinary(common.FromHex(raw))
			res = tx.Hash().Hex()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()
	// LIFO: release runs BEFORE srv.Close() on every exit path so a failed test
	// never leaves the HTTP handler blocked on releaseNonceRead.
	defer release()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	cfg := DefaultCryptoConfig()
	cfg.Enabled = true
	cfg.Chains = []string{ChainBSC}
	cfg.HotWalletEVM = destAddr
	cfg.SweepMinPerAddress = map[string]float64{ChainBSC: 3}
	cfg.GasTopUp = map[string]float64{ChainBSC: 0.002}
	cfg.Confirmations = map[string]int{ChainBSC: 3}

	seq := sweeper.NewGasSequencer(4)
	exec := sweeper.NewExecutor(db, map[string]*rpc.Pool{ChainBSC: pool}, v3Mgr, sweeper.Config{
		Confirmations:    map[string]uint64{ChainBSC: 3},
		MinPerAddress:    map[string]float64{ChainBSC: 3},
		GlobalThreshold:  1000,
		GasTopUp:         cfg.GasTopUp,
		HotWalletEVM:     destAddr,
		SweepConcurrency: 4,
		MaxInFlightGas:   4,
	}, sweepTokenSpecs(), newBalanceReader(db, sweepDecimalsByAsset()), 0)
	exec.SetGasSequencer(seq)

	svc := &Service{
		db:           db,
		config:       cfg,
		pools:        map[string]*rpc.Pool{ChainBSC: pool},
		addresses:    addrSvc,
		wallet:       v3Mgr,
		executor:     exec,
		gasSequencer: seq,
	}
	disp := newAutoGasDispatcher(svc, 2)

	// DB expectations for autoGasDispatcher.processItem -> DispatchGasTopUp -> SignEVM.
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT SUM\(d\.amount\)`).
		WithArgs(ChainBSC, depositAddr, testUSDTBSC).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "derivation_index"}).AddRow("5", int64(3)))
	// SignerLocked (plain read) + HotAddresses (currentVaultTx) + SignEVM (currentVaultTx)
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	expectVaultTx()
	expectVaultTx()
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM sweep_records`).
		WithArgs(ChainBSC, depositAddr).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`INSERT INTO sweep_records`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectQuery(`SELECT id, gas_nonce, gas_amount, gas_raw_tx, error`).
		WithArgs(ChainBSC, int64(99), hot.EVM).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))
	// Pre-broadcast blocking persist + post-RPC-accept clear.
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	// Capture manual lease deadline before autoGas runs: autoGas MUST NOT extend it (CWE-613).
	leaseBefore, leaseOK := v3Mgr.SignerLeaseDeadline()
	require.True(t, leaseOK)
	time.Sleep(15 * time.Millisecond)

	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		disp.processItem(t.Context(), autoGasItem{Chain: ChainBSC, Address: depositAddr, Token: testUSDTBSC, Decimals: 18})
	}()
	defer func() {
		release()
		<-workerDone
	}()

	select {
	case <-inFlightEntered:
	case <-workerDone:
		t.Fatal("processItem exited before reaching eth_getTransactionCount")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for processItem to reach eth_getTransactionCount")
	}

	leaseDuring, leaseDuringOK := v3Mgr.SignerLeaseDeadline()
	require.True(t, leaseDuringOK)
	require.True(t, leaseDuring.Equal(leaseBefore),
		"auto-gas deposit check must NEVER extend an operator's manual v3 signer lease (before=%v after=%v)", leaseBefore, leaseDuring)

	// Subtest 1: Concurrent caller wanting LockSigner() under sweepMu MUST block
	// until processItem finishes SignEVM and releases sweepMu.
	lockDone := make(chan struct{})
	go func() {
		svc.sweepMu.Lock()
		v3Mgr.LockSigner()
		svc.sweepMu.Unlock()
		close(lockDone)
	}()

	select {
	case <-lockDone:
		t.Fatal("LockSigner() ran concurrently while autoGasDispatcher was mid-flight")
	case <-time.After(40 * time.Millisecond):
	}

	// Subtest 2: A second autoGas worker arriving while sweepMu is held MUST skip
	// quietly (TryLock == false) even though SignerLocked would be false.
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT SUM\(d\.amount\)`).
		WithArgs(ChainBSC, depositAddr, testUSDTBSC).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "derivation_index"}).AddRow("5", int64(3)))
	disp.processItem(t.Context(), autoGasItem{Chain: ChainBSC, Address: depositAddr, Token: testUSDTBSC, Decimals: 18})

	release()
	<-workerDone
	select {
	case <-lockDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for LockSigner goroutine to complete")
	}
	require.Equal(t, int32(1), broadcasts.Load(), "in-flight auto-gas must sign and broadcast before LockSigner runs")

	// Subtest 3: runScheduledSweep holds sweepMu across UnlockAutoSigner -> LockSigner,
	// leaving the signer locked when it finishes.
	// SignerLocked
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	// UnlockAutoSigner -> loadShardRecord + recoverDataKey (audit count + loadShardRecord + readVault)
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsAutoJSON))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM crypto_signer_audit`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs("crypto.signer.vault.shards").
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(shardsAutoJSON))
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	// runSweepLocked -> unsealForRun -> SignerLocked (false because UnlockAutoSigner just ran under sweepMu)
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))

	// Nil out executor so runSweepLocked aborts safely right after unsealForRun
	// without needing full Executor SQL mocks, then verify LockSigner ran.
	svc.mu.Lock()
	svc.executor = nil
	svc.mu.Unlock()
	_, sweepErr, paused := svc.runScheduledSweep(t.Context())
	require.False(t, paused)
	require.ErrorContains(t, sweepErr, "cryptopay is disabled")

	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).WithArgs(settingVaultForTest).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(vaultV3))
	lockedAfter, err := v3Mgr.SignerLocked(t.Context())
	require.NoError(t, err)
	require.True(t, lockedAfter, "runScheduledSweep must lock the v3 signer before releasing sweepMu")
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAutoGasRetriesWhenGasPayerAtCap verifies that when a deposit check hits
// ErrGasPayerPending (all in-flight gas slots still unconfirmed), the
// autoGasDispatcher retries with bounded backoff and dispatches once a slot
// clears.
func TestAutoGasRetriesWhenGasPayerAtCap(t *testing.T) {
	hotKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	hotAddr := crypto.PubkeyToAddress(hotKey.PublicKey).Hex()
	depositAddr := "0x0000000000000000000000000000000000000def"
	destAddr := "0x2222222222222222222222222222222222222222"

	var broadcasts atomic.Int32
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
		case "eth_sendRawTransaction":
			broadcasts.Add(1)
			raw := param(0)
			var tx types.Transaction
			_ = tx.UnmarshalBinary(common.FromHex(raw))
			res = tx.Hash().Hex()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	defer srv.Close()

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	db.SetMaxOpenConns(8)
	t.Cleanup(func() { _ = db.Close() })

	addrStore := &autoGasAddrStore{
		assigns: map[string]*addresses.Assignment{
			"evm|" + strings.ToLower(depositAddr): {ID: 1, UserID: 42, Family: addresses.FamilyEVM, Address: depositAddr, DerivationIndex: 3, Status: "active"},
		},
	}
	addrSvc := addresses.NewService(addrStore, nil)

	cfg := DefaultCryptoConfig()
	cfg.Enabled = true
	cfg.Chains = []string{ChainBSC}
	cfg.HotWalletEVM = destAddr
	cfg.SweepMinPerAddress = map[string]float64{ChainBSC: 3}
	cfg.GasTopUp = map[string]float64{ChainBSC: 0.002}
	cfg.Confirmations = map[string]int{ChainBSC: 3}

	seq := sweeper.NewGasSequencer(1)
	wlt := &autoGasTestWallet{hotAddr: hotAddr, hotKey: hotKey}
	exec := sweeper.NewExecutor(db, map[string]*rpc.Pool{ChainBSC: pool}, wlt, sweeper.Config{
		Confirmations:    map[string]uint64{ChainBSC: 3},
		MinPerAddress:    map[string]float64{ChainBSC: 3},
		GlobalThreshold:  1000,
		GasTopUp:         cfg.GasTopUp,
		HotWalletEVM:     destAddr,
		SweepConcurrency: 4,
		MaxInFlightGas:   1,
	}, sweepTokenSpecs(), newBalanceReader(db, sweepDecimalsByAsset()), 0)
	exec.SetGasSequencer(seq)

	svc := &Service{
		db:           db,
		config:       cfg,
		pools:        map[string]*rpc.Pool{ChainBSC: pool},
		addresses:    addrSvc,
		executor:     exec,
		gasSequencer: seq,
	}
	disp := newAutoGasDispatcher(svc, 1)
	disp.retryBaseDelay = 20 * time.Millisecond
	disp.Start(t.Context())
	defer disp.Stop()

	// Attempt 1: cap (1) is full and reconciliation finds nothing confirmed -> deletes planned row and schedules retry.
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT SUM\(d\.amount\)`).
		WithArgs(ChainBSC, depositAddr, testUSDTBSC).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "derivation_index"}).AddRow("5", int64(3)))
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM sweep_records`).
		WithArgs(ChainBSC, depositAddr).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`INSERT INTO sweep_records`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(81)))
	mock.ExpectQuery(`SELECT id, gas_nonce, gas_amount, gas_raw_tx, error`).
		WithArgs(ChainBSC, int64(81), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}).
			AddRow(int64(1), "4", "135000000000000", "", "gas_prefund: awaiting canonical receipt and required confirmations"))
	mock.ExpectQuery(`SELECT id, chain, from_address.*status='gas_pending'`).
		WithArgs(ChainBSC).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "chain", "from_address", "to_address", "token", "raw_amount",
			"token_decimals", "derivation_index", "status", "error", "job_version", "revision",
			"confirmations_required", "gas_payer", "gas_amount", "gas_nonce", "gas_raw_tx",
			"gas_tx_hash", "gas_confirmed", "sweep_nonce", "sweep_raw_tx", "sweep_tx_hash",
		}))
	mock.ExpectExec(`DELETE FROM sweep_records WHERE id=\$1`).
		WithArgs(int64(81)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// Attempt 2 (automatic retry after 20ms): slot cleared -> dispatches top-up!
	mock.ExpectQuery(`SELECT\s+COALESCE\(\(SELECT SUM\(d\.amount\)`).
		WithArgs(ChainBSC, depositAddr, testUSDTBSC).
		WillReturnRows(sqlmock.NewRows([]string{"amount", "derivation_index"}).AddRow("5", int64(3)))
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM sweep_records`).
		WithArgs(ChainBSC, depositAddr).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectQuery(`INSERT INTO sweep_records`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(82)))
	mock.ExpectQuery(`SELECT id, gas_nonce, gas_amount, gas_raw_tx, error`).
		WithArgs(ChainBSC, int64(82), hotAddr).
		WillReturnRows(sqlmock.NewRows([]string{"id", "gas_nonce", "gas_amount", "gas_raw_tx", "error"}))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	require.True(t, disp.Enqueue(scanner.Transfer{Chain: ChainBSC, To: depositAddr, Token: testUSDTBSC}, 18, 42))
	require.Eventually(t, func() bool {
		return broadcasts.Load() == 1 && mock.ExpectationsWereMet() == nil
	}, 3*time.Second, 10*time.Millisecond, "autoGasDispatcher must retry deferred ErrGasPayerPending items and persist post-RPC state")
	require.NoError(t, mock.ExpectationsWereMet())
}

type noopAutoGasCreditor struct{}

func (noopAutoGasCreditor) CreditDeposit(context.Context, ledger.CreditRequest) error {
	return nil
}

type autoGasAddrStore struct {
	mu      sync.Mutex
	assigns map[string]*addresses.Assignment
}

func (s *autoGasAddrStore) MaxDerivationIndex(context.Context) (int64, error) { return 3, nil }
func (s *autoGasAddrStore) InsertPoolBatch(context.Context, string, int64, []string) error {
	return nil
}
func (s *autoGasAddrStore) FreePoolCount(context.Context, string) (int64, error) { return 10, nil }
func (s *autoGasAddrStore) ExistingAssignment(context.Context, int64, string) (*addresses.Assignment, error) {
	return nil, nil
}
func (s *autoGasAddrStore) AssignFromPool(context.Context, int64, string) (*addresses.Assignment, error) {
	return nil, nil
}
func (s *autoGasAddrStore) ListByUser(context.Context, int64) ([]addresses.Assignment, error) {
	return nil, nil
}
func (s *autoGasAddrStore) SetStatus(context.Context, int64, string) error { return nil }
func (s *autoGasAddrStore) ActiveAddresses(context.Context, string) ([]string, error) {
	return nil, nil
}
func (s *autoGasAddrStore) LookupByFamily(_ context.Context, family, address string) (*addresses.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.assigns[family+"|"+strings.ToLower(address)], nil
}
func (s *autoGasAddrStore) AdminList(context.Context, int64, string, int, int, string, string) ([]addresses.AdminRow, int64, error) {
	return nil, 0, nil
}
func (s *autoGasAddrStore) AdminSummary(context.Context, int64, string) (*addresses.AdminSummary, error) {
	return &addresses.AdminSummary{}, nil
}

type autoGasTestWallet struct {
	hotAddr string
	hotKey  *ecdsa.PrivateKey
}

func (w *autoGasTestWallet) HotAddresses(context.Context) (*sweeper.HotAddress, error) {
	return &sweeper.HotAddress{Index: 0, EVM: w.hotAddr}, nil
}

func (w *autoGasTestWallet) SignEVM(_ context.Context, req sweeper.EVMSignRequest) (string, error) {
	to := common.HexToAddress(req.To)
	amount, _ := new(big.Int).SetString(req.Amount, 10)
	tip, _ := new(big.Int).SetString(req.GasPrice, 10)
	feeCap := tip
	if req.GasFeeCap != "" {
		feeCap, _ = new(big.Int).SetString(req.GasFeeCap, 10)
	}
	tx := types.NewTx(&types.DynamicFeeTx{
		ChainID:   big.NewInt(req.ChainID),
		Nonce:     req.Nonce,
		GasTipCap: tip,
		GasFeeCap: feeCap,
		Gas:       req.GasLimit,
		To:        &to,
		Value:     amount,
	})
	signed, err := types.SignTx(tx, types.LatestSignerForChainID(big.NewInt(req.ChainID)), w.hotKey)
	if err != nil {
		return "", err
	}
	raw, err := signed.MarshalBinary()
	if err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(raw), nil
}
