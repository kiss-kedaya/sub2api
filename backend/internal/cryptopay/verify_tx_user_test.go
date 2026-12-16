//go:build unit

package cryptopay

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"github.com/stretchr/testify/require"
)

type stubVerifyAddressStore struct {
	addresses.PoolStore
	byUser map[int64][]addresses.Assignment
}

func (s *stubVerifyAddressStore) ListByUser(_ context.Context, userID int64) ([]addresses.Assignment, error) {
	return s.byUser[userID], nil
}

type fakeVerifyProcessor struct {
	mu               sync.Mutex
	processCalls     int
	provisionalCalls int
	pendingCalls     int
	onProcess        func(ctx context.Context, t scanner.Transfer, decimals int) (bool, error)
	onProcessProv    func(ctx context.Context, t scanner.Transfer, decimals int) (bool, error)
	onProcessPending func(ctx context.Context, t scanner.Transfer, decimals int) error
}

func (f *fakeVerifyProcessor) Process(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	f.mu.Lock()
	f.processCalls++
	fn := f.onProcess
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, t, decimals)
	}
	return true, nil
}

func (f *fakeVerifyProcessor) ProcessProvisional(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	f.mu.Lock()
	f.provisionalCalls++
	fn := f.onProcessProv
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, t, decimals)
	}
	return true, nil
}

func (f *fakeVerifyProcessor) ProcessPending(ctx context.Context, t scanner.Transfer, decimals int) error {
	f.mu.Lock()
	f.pendingCalls++
	fn := f.onProcessPending
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, t, decimals)
	}
	return nil
}

func newVerifyTxTestService(t *testing.T, byUser map[int64][]addresses.Assignment, cfg CryptoConfig) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	addrSvc := addresses.NewService(&stubVerifyAddressStore{byUser: byUser}, nil)
	return &Service{
		db:        db,
		creditor:  &DepositCreditor{},
		addresses: addrSvc,
		pools:     map[string]*rpc.Pool{},
		config:    cfg,
	}, mock
}

func enabledVerifyConfig(instant bool) CryptoConfig {
	cfg := DefaultCryptoConfig()
	cfg.Enabled = true
	cfg.Chains = []string{ChainBSC, ChainPolygon}
	cfg.Confirmations = map[string]int{ChainBSC: 3, ChainPolygon: 5}
	cfg.CreditMinAmount = 1
	cfg.CreditMaxAmount = 10000
	cfg.InstantCreditEnabled = &instant
	return cfg
}

func depositTxRowsColumns() []string {
	return []string{"log_index", "token", "amount", "status", "reason", "confirmations", "provisional", "revoked_at", "amount"}
}

func TestNormalizeUserVerifyTxHash(t *testing.T) {
	upper := "0x" + strings.Repeat("Ab", 32)
	got, ok := normalizeUserVerifyTxHash("  " + upper + "  ")
	require.True(t, ok)
	require.Equal(t, strings.ToLower(upper), got)

	for _, bad := range []string{
		"",
		"0X" + strings.Repeat("ab", 32), // uppercase 0X rejected by ^0x[0-9a-fA-F]{64}$
		strings.Repeat("ab", 32),        // missing 0x
		"0x" + strings.Repeat("ab", 31), // too short
		"0x" + strings.Repeat("ab", 33), // too long
		"0x" + strings.Repeat("zz", 32), // non-hex
		"0x" + strings.Repeat("00", 32), // zero hash
	} {
		_, ok := normalizeUserVerifyTxHash(bad)
		require.False(t, ok, "expected invalid hash: %q", bad)
	}
}

func TestVerifyUserDepositTxValidationAndGates(t *testing.T) {
	validHash := "0x" + strings.Repeat("a1", 32)

	t.Run("rejects invalid tx hash before touching DB", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, nil, enabledVerifyConfig(true))
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: "not-a-hash"})
		require.ErrorIs(t, err, ErrUserTxVerifyInvalidTxHash)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects disabled channel and unenabled or non-EVM chain", func(t *testing.T) {
		cfg := enabledVerifyConfig(true)
		cfg.Enabled = false
		s, mock := newVerifyTxTestService(t, nil, cfg)
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifyDisabled)

		s.config = enabledVerifyConfig(true)
		_, err = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainEthereum, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifyInvalidChain)
		_, err = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainSolana, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifyInvalidChain)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("refuses when security pause is active", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, nil, enabledVerifyConfig(true))
		s.securityPaused.Store(true)
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifySecurityLocked)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyUserDepositTxRateLimitPerUser(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	st := &userTxVerifyState{now: func() time.Time { return now }}

	ok, _ := st.allowUser(42)
	require.True(t, ok)

	// Within 3s -> rejected with retry_after.
	now = now.Add(time.Second)
	ok, retryAfter := st.allowUser(42)
	require.False(t, ok)
	require.Equal(t, 2, retryAfter)

	// Different user is independent.
	ok, _ = st.allowUser(99)
	require.True(t, ok)

	// Advance 3s per call until 20 calls within 1 minute are consumed.
	for i := 1; i < userTxVerifyMaxPerWindow; i++ {
		now = now.Add(3 * time.Second)
		ok, _ = st.allowUser(42)
		require.True(t, ok, "call %d should succeed", i+1)
	}
	// 21st call inside the 1m window (only 58s since 1st call) must be denied.
	// Note: 19 * 3s + 1s = 58s elapsed since first call at t=0.
	now = now.Add(3 * time.Second) // t=61s? Wait: keep inside 60s window!
	st2 := &userTxVerifyState{now: func() time.Time { return now }}
	now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	for i := 0; i < userTxVerifyMaxPerWindow; i++ {
		ok, _ = st2.allowUser(7)
		require.True(t, ok, "burst call %d", i)
		now = now.Add(3 * time.Second)
	}
	// At t=60s exactly, the first timestamp at t=0 is NOT after cutoff (t=0), so 21st succeeds;
	// verify 20 calls within 59s by testing window boundary directly.
	st3 := &userTxVerifyState{now: func() time.Time { return now }}
	base := time.Date(2026, 12, 16, 13, 0, 0, 0, time.UTC)
	st3.rates = map[int64]*userTxVerifyRateEntry{
		8: {lastAt: base.Add(-4 * time.Second), timestamps: make([]time.Time, 0, 20)},
	}
	for i := 0; i < 20; i++ {
		st3.rates[8].timestamps = append(st3.rates[8].timestamps, base.Add(-time.Duration(50-i)*time.Second))
	}
	now = base
	ok, retryAfter = st3.allowUser(8)
	require.False(t, ok)
	require.Equal(t, 10, retryAfter)
}

func TestVerifyUserDepositTxAntiIDORAndNegativeCache(t *testing.T) {
	txHash := "0x" + strings.Repeat("b2", 32)
	userAAddr := "0x1111111111111111111111111111111111111111"
	userBAddr := "0x2222222222222222222222222222222222222222"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
		10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAAddr, Status: "active"}},
		20: {{UserID: 20, Family: addresses.FamilyEVM, Address: userBAddr, Status: "active"}},
	}, enabledVerifyConfig(true))
	s.userVerify.now = func() time.Time { return now }

	var rpcCalls atomic.Int32
	s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
		rpcCalls.Add(1)
		return &verifiedTxSnapshot{
			blockNumber: 100,
			blockHash:   "0x" + strings.Repeat("cc", 32),
			blockTime:   now,
			head:        101,
			final:       false,
			transfers: []scanner.Transfer{{
				Chain: chain, TxHash: hash, LogIndex: 0,
				From: "0x9999999999999999999999999999999999999999", To: userBAddr,
				Token: bscUSDT, Amount: big.NewInt(1e18), BlockNumber: 100,
			}},
		}, nil
	}

	// User A queries User B's transaction -> must return neutral not_found_yet (no IDOR).
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	resA, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
	require.NoError(t, err)
	require.Equal(t, UserTxVerifyStatusNotFoundYet, resA.Status)
	require.Empty(t, resA.Token)
	require.Empty(t, resA.Amount)
	require.Zero(t, resA.Credited)
	require.EqualValues(t, 1, rpcCalls.Load())
	require.NoError(t, mock.ExpectationsWereMet())

	// Non-existent tx gets cached in 3s negative cache; second user within 3s hits 0 RPCs.
	missingHash := "0x" + strings.Repeat("e5", 32)
	var missingCalls atomic.Int32
	s.userVerify.fetchVerifiedTx = func(_ context.Context, _ string, _ scanner.ChainConfig, _ string) (*verifiedTxSnapshot, error) {
		missingCalls.Add(1)
		return &verifiedTxSnapshot{notFound: true}, nil
	}
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, missingHash, int64(20), userBAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	resMissing1, err := s.VerifyUserDepositTx(t.Context(), 20, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: missingHash})
	require.NoError(t, err)
	require.Equal(t, UserTxVerifyStatusNotFoundYet, resMissing1.Status)
	require.EqualValues(t, 1, missingCalls.Load())

	now = now.Add(2 * time.Second)
	// Advance User A past its 3s cooldown? User A called at t=0, now t=2s -> use a 3rd user at t=2s.
	s.addresses = addresses.NewService(&stubVerifyAddressStore{byUser: map[int64][]addresses.Assignment{
		30: {{UserID: 30, Family: addresses.FamilyEVM, Address: "0x3333333333333333333333333333333333333333", Status: "active"}},
	}}, nil)
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, missingHash, int64(30), "0x3333333333333333333333333333333333333333").
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	resMissing2, err := s.VerifyUserDepositTx(t.Context(), 30, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: missingHash})
	require.NoError(t, err)
	require.Equal(t, UserTxVerifyStatusNotFoundYet, resMissing2.Status)
	require.EqualValues(t, 1, missingCalls.Load(), "3s negative cache must suppress repeat RPC calls")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestVerifyUserDepositTxProvisionalRequiresSecurityWindowAndFailCloses(t *testing.T) {
	txHash := "0x" + strings.Repeat("c3", 32)
	userAddr := "0x4444444444444444444444444444444444444444"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	t.Run("0-conf provisional credit passes [block,block] security check and notifies cache invalidation", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(true))
		s.userVerify.now = func() time.Time { return now }

		var notifiedUID int64
		s.SetOnUserCredited(func(uid int64) { notifiedUID = uid })

		var secCheckedBlock uint64
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, block uint64) error {
			secCheckedBlock = block
			return nil
		}
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 555,
				blockHash:   "0x" + strings.Repeat("d4", 32),
				blockTime:   now,
				head:        556,
				final:       false,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 2,
					From: "0x8888888888888888888888888888888888888888", To: userAddr,
					Token: bscUSDT, Amount: new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18)), BlockNumber: 555,
				}},
			}, nil
		}

		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(1), ChainBSC, txHash, 2, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 2).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(2, bscUSDT, "10.000000000000000000", "credited", "", int64(1), true, nil, 67.0))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.EqualValues(t, 555, secCheckedBlock)
		require.Equal(t, 1, proc.provisionalCalls)
		require.Equal(t, 0, proc.processCalls)
		require.Equal(t, UserTxVerifyStatusProvisional, res.Status)
		require.True(t, res.Provisional)
		require.Equal(t, "USDT", res.Token)
		require.Equal(t, "10", res.Amount)
		require.InDelta(t, 67.0, res.Credited, 1e-9)
		require.EqualValues(t, 1, res.Confirmations)
		require.EqualValues(t, 3, res.RequiredConfirmations)
		require.EqualValues(t, 10, notifiedUID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("transient security check failure fails closed to pending without crediting", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(true))
		s.userVerify.now = func() time.Time { return now }
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error {
			return errors.New("rpc timeout on outflow scan")
		}
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 555, blockHash: "0x" + strings.Repeat("d4", 32), blockTime: now, head: 556, final: false,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 0,
					From: "0x8888888888888888888888888888888888888888", To: userAddr,
					Token: bscUSDT, Amount: big.NewInt(1e18), BlockNumber: 555,
				}},
			}, nil
		}

		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(1), ChainBSC, txHash, 0, "pending").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 0).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(0, bscUSDT, "1", "pending", "", int64(1), false, nil, 0.0))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, 0, proc.provisionalCalls)
		require.Equal(t, 1, proc.pendingCalls)
		require.Equal(t, UserTxVerifyStatusPending, res.Status)
		require.EqualValues(t, 1, res.Confirmations)
		require.EqualValues(t, 3, res.RequiredConfirmations)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("wallet security lock during single-block outflow check aborts", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(true))
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error {
			return wallet.ErrSecurityLocked
		}
		s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 555, blockHash: "0x" + strings.Repeat("d4", 32), blockTime: now, head: 556, final: false,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 0,
					From: "0x8888888888888888888888888888888888888888", To: userAddr,
					Token: bscUSDT, Amount: big.NewInt(1e18), BlockNumber: 555,
				}},
			}, nil
		}
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.ErrorIs(t, err, ErrUserTxVerifySecurityLocked)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyUserDepositTxDBShortCircuitsAndRealRPCEndToEnd(t *testing.T) {
	txHash := "0x" + strings.Repeat("f6", 32)
	userAddr := "0x5555555555555555555555555555555555555555"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"

	t.Run("already_credited and below_min short-circuit without RPC", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(true))
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		s.userVerify.now = func() time.Time { return now }
		s.userVerify.fetchVerifiedTx = func(_ context.Context, _ string, _ scanner.ChainConfig, _ string) (*verifiedTxSnapshot, error) {
			t.Fatal("RPC must not be called for already-resolved DB rows")
			return nil, nil
		}

		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(0, bscUSDT, "10", "credited", "", int64(3), false, nil, 67.0))
		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, UserTxVerifyStatusAlreadyCredited, res.Status)
		require.InDelta(t, 67.0, res.Credited, 1e-9)

		now = now.Add(4 * time.Second)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(0, bscUSDT, "0.01", "ignored", ledger.ReasonBelowMin, int64(0), false, nil, 0.0))
		res2, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, UserTxVerifyStatusBelowMin, res2.Status)
		require.Equal(t, 1.0, res2.MinAmount)

		now = now.Add(4 * time.Second)
		revokedAt := now.Add(-time.Minute)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(0, bscUSDT, "10", "reverted", "reorg_noncanonical_block", int64(0), true, revokedAt, 0.0))
		res3, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, UserTxVerifyStatusNotFoundYet, res3.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("real JSON-RPC receipt verification, canonical block timestamp, and final credit", func(t *testing.T) {
		blockHash := "0x" + strings.Repeat("19", 32)
		transferTopic := "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
		fromTopic := "0x0000000000000000000000008888888888888888888888888888888888888888"
		toTopic := "0x000000000000000000000000" + strings.TrimPrefix(userAddr, "0x")
		// 10 USDT (18 decimals on BSC) = 0x8ac7230489e80000
		amountData := "0x0000000000000000000000000000000000000000000000008ac7230489e80000"

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     any               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			var result any
			switch req.Method {
			case "eth_chainId":
				result = "0x38" // BSC 56
			case "eth_getTransactionReceipt":
				result = map[string]any{
					"status":          "0x1",
					"blockNumber":     "0x64", // 100
					"blockHash":       blockHash,
					"transactionHash": txHash,
					"logs": []map[string]any{{
						"address":         bscUSDT,
						"topics":          []string{transferTopic, fromTopic, toTopic},
						"data":            amountData,
						"blockNumber":     "0x64",
						"blockHash":       blockHash,
						"transactionHash": txHash,
						"logIndex":        "0x0",
						"removed":         false,
					}},
				}
			case "eth_getBlockByNumber":
				var tag string
				_ = json.Unmarshal(req.Params[0], &tag)
				if tag == "finalized" {
					result = map[string]any{"number": "0x66", "hash": "0x" + strings.Repeat("20", 32), "timestamp": "0x69410000"}
				} else {
					result = map[string]any{"number": "0x64", "hash": blockHash, "parentHash": "0x" + strings.Repeat("18", 32), "timestamp": "0x6940ffff"}
				}
			case "eth_blockNumber":
				result = "0x68" // 104 -> 4 confs >= 3
			default:
				t.Fatalf("unexpected RPC method: %s", req.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}))
		t.Cleanup(srv.Close)

		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(false))
		s.pools[ChainBSC] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error { return nil }
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }

		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(3), ChainBSC, txHash, 0, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 0).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(0, bscUSDT, "10", "credited", "", int64(3), false, nil, 67.0))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: "BSC", TxHash: "0x" + strings.ToUpper(txHash[2:])})
		require.NoError(t, err)
		require.Equal(t, 1, proc.processCalls)
		require.Equal(t, UserTxVerifyStatusCredited, res.Status)
		require.False(t, res.Provisional)
		require.Equal(t, "USDT", res.Token)
		require.Equal(t, "10", res.Amount)
		require.InDelta(t, 67.0, res.Credited, 1e-9)
		require.EqualValues(t, 3, res.Confirmations)
		require.EqualValues(t, 3, res.RequiredConfirmations)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyUserDepositTxSingleflightIsolatesOwnershipAcrossUsers(t *testing.T) {
	txHash := "0x" + strings.Repeat("d7", 32)
	ownerAddr := "0x6666666666666666666666666666666666666666"
	otherAddr := "0x7777777777777777777777777777777777777777"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
		10: {{UserID: 10, Family: addresses.FamilyEVM, Address: ownerAddr, Status: "active"}},
		20: {{UserID: 20, Family: addresses.FamilyEVM, Address: otherAddr, Status: "active"}},
	}, enabledVerifyConfig(true))
	mock.MatchExpectationsInOrder(false)
	s.userVerify.now = func() time.Time { return now }
	s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error { return nil }
	proc := &fakeVerifyProcessor{}
	s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }

	started := make(chan struct{})
	release := make(chan struct{})
	var rpcCalls atomic.Int32
	s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
		if rpcCalls.Add(1) == 1 {
			close(started)
			<-release
		}
		return &verifiedTxSnapshot{
			blockNumber: 700,
			blockHash:   "0x" + strings.Repeat("aa", 32),
			blockTime:   now,
			head:        701,
			final:       false,
			transfers: []scanner.Transfer{{
				Chain: chain, TxHash: hash, LogIndex: 0,
				From: "0x8888888888888888888888888888888888888888", To: ownerAddr,
				Token: bscUSDT, Amount: new(big.Int).Mul(big.NewInt(5), big.NewInt(1e18)), BlockNumber: 700,
			}},
		}, nil
	}

	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), ownerAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(20), otherAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
		WithArgs(int64(1), ChainBSC, txHash, 0, "credited").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), ownerAddr, 0).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(0, bscUSDT, "5", "credited", "", int64(1), true, nil, 33.5))

	var wg sync.WaitGroup
	var ownerRes, otherRes *UserDepositTxVerifyResult
	var ownerErr, otherErr error

	wg.Add(1)
	go func() {
		defer wg.Done()
		ownerRes, ownerErr = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
	}()
	<-started

	wg.Add(1)
	go func() {
		defer wg.Done()
		otherRes, otherErr = s.VerifyUserDepositTx(t.Context(), 20, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
	}()
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	require.NoError(t, ownerErr)
	require.NoError(t, otherErr)
	require.EqualValues(t, 1, rpcCalls.Load(), "singleflight must coalesce concurrent lookups for same (chain, tx_hash)")
	require.Equal(t, UserTxVerifyStatusProvisional, ownerRes.Status)
	require.InDelta(t, 33.5, ownerRes.Credited, 1e-9)
	require.Equal(t, UserTxVerifyStatusNotFoundYet, otherRes.Status)
	require.Empty(t, otherRes.Token)
	require.Zero(t, otherRes.Credited)
	require.NoError(t, mock.ExpectationsWereMet())
}
