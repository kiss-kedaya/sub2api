//go:build unit

package cryptopay

import (
	"context"
	"database/sql"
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

func (s *stubVerifyAddressStore) LookupByFamily(_ context.Context, family, address string) (*addresses.Assignment, error) {
	for _, rows := range s.byUser {
		for i := range rows {
			if rows[i].Family != family {
				continue
			}
			if family == addresses.FamilySolana {
				if rows[i].Address == address {
					cp := rows[i]
					return &cp, nil
				}
			} else if strings.EqualFold(rows[i].Address, address) {
				cp := rows[i]
				return &cp, nil
			}
		}
	}
	return nil, nil
}

type fakeVerifyProcessor struct {
	mu               sync.Mutex
	processCalls     int
	provisionalCalls int
	pendingCalls     int
	processedLogs    []int
	onProcess        func(ctx context.Context, t scanner.Transfer, decimals int) (bool, error)
	onProcessProv    func(ctx context.Context, t scanner.Transfer, decimals int) (bool, error)
	onProcessPending func(ctx context.Context, t scanner.Transfer, decimals int) error
}

func (f *fakeVerifyProcessor) Process(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	f.mu.Lock()
	f.processCalls++
	f.processedLogs = append(f.processedLogs, t.LogIndex)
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
	f.processedLogs = append(f.processedLogs, t.LogIndex)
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
	f.processedLogs = append(f.processedLogs, t.LogIndex)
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
	return []string{
		"log_index", "token", "amount", "status", "reason",
		"confirmations", "provisional", "revoked_at", "credited",
		"block_number", "block_hash", "order_id", "from_address", "to_address",
	}
}

func expectSecurityUnlocked(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs(walletSecuritySettingKey).
		WillReturnError(sql.ErrNoRows)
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

func TestVerifyUserDepositTxValidationRateOrderAndSecurityGates(t *testing.T) {
	validHash := "0x" + strings.Repeat("a1", 32)

	t.Run("rejects invalid tx hash and unsupported chain before consuming rate limit or touching DB", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, nil, enabledVerifyConfig(true))
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: "not-a-hash"})
		require.ErrorIs(t, err, ErrUserTxVerifyInvalidTxHash)
		_, err = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: "tron", TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifyInvalidChain)
		_, err = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainSolana, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifyInvalidTxHash)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("enforces per-user rate limit BEFORE security gate or DB queries", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		cfg := enabledVerifyConfig(true)
		cfg.Enabled = false
		s, mock := newVerifyTxTestService(t, nil, cfg)
		s.userVerify.now = func() time.Time { return now }

		// 1st call reaches security gate and disabled channel check.
		expectSecurityUnlocked(mock)
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifyDisabled)

		// 2nd call within 3s MUST fail with rate limit error WITHOUT querying settings/DB.
		now = now.Add(time.Second)
		_, err = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: validHash})
		var rlErr *UserTxVerifyRateLimitError
		require.ErrorAs(t, err, &rlErr)
		require.Equal(t, 2, rlErr.RetryAfterSeconds)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects unenabled EVM chain and in-memory security pause", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		s, mock := newVerifyTxTestService(t, nil, enabledVerifyConfig(true))
		s.userVerify.now = func() time.Time { return now }

		expectSecurityUnlocked(mock)
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainEthereum, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifyInvalidChain)

		now = now.Add(4 * time.Second)
		s.securityPaused.Store(true)
		_, err = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifySecurityLocked)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("persisted PG crypto.wallet.security.v1 lock fails closed even when wallet is nil or sealed v3", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		s, mock := newVerifyTxTestService(t, nil, enabledVerifyConfig(true))
		s.userVerify.now = func() time.Time { return now }

		// Locked persisted snapshot -> ErrUserTxVerifySecurityLocked.
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
			WithArgs(walletSecuritySettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"payload":{"version":1,"locked":true,"reason":"unauthorized_outflow"},"mac":"deadbeef"}`))
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifySecurityLocked)

		// Corrupt persisted snapshot -> fail closed with ErrUserTxVerifySecurityLocked.
		now = now.Add(4 * time.Second)
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
			WithArgs(walletSecuritySettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`not-valid-json`))
		_, err = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifySecurityLocked)

		// DB read error -> ErrUserTxVerifyUnavailable (fail closed, never continues).
		now = now.Add(4 * time.Second)
		mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
			WithArgs(walletSecuritySettingKey).
			WillReturnError(errors.New("pg connection reset"))
		_, err = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: validHash})
		require.ErrorIs(t, err, ErrUserTxVerifyUnavailable)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyUserDepositTxRateLimitPerUserAndGlobalSemaphore(t *testing.T) {
	t.Run("per-user 3s cooldown and 20/min window", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		st := &userTxVerifyState{now: func() time.Time { return now }}

		ok, _ := st.allowUser(42)
		require.True(t, ok)

		now = now.Add(time.Second)
		ok, retryAfter := st.allowUser(42)
		require.False(t, ok)
		require.Equal(t, 2, retryAfter)

		ok, _ = st.allowUser(99)
		require.True(t, ok)

		base := time.Date(2026, 12, 16, 13, 0, 0, 0, time.UTC)
		st3 := &userTxVerifyState{now: func() time.Time { return base }}
		st3.rates = map[int64]*userTxVerifyRateEntry{
			8: {lastAt: base.Add(-4 * time.Second), timestamps: make([]time.Time, 0, 20)},
		}
		for i := 0; i < 20; i++ {
			st3.rates[8].timestamps = append(st3.rates[8].timestamps, base.Add(-time.Duration(50-i)*time.Second))
		}
		ok, retryAfter = st3.allowUser(8)
		require.False(t, ok)
		require.Equal(t, 10, retryAfter)
	})

	t.Run("bounded global RPC concurrency semaphore fast-fails excess distinct lookups with 429", func(t *testing.T) {
		txA := "0x" + strings.Repeat("11", 32)
		txB := "0x" + strings.Repeat("22", 32)
		addrA := "0x1111111111111111111111111111111111111111"
		addrB := "0x2222222222222222222222222222222222222222"

		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: addrA, Status: "active"}},
			20: {{UserID: 20, Family: addresses.FamilyEVM, Address: addrB, Status: "active"}},
		}, enabledVerifyConfig(true))
		mock.MatchExpectationsInOrder(false)
		s.userVerify.maxInflightRPC = 1

		started := make(chan struct{})
		release := make(chan struct{})
		var rpcCalls atomic.Int32
		s.userVerify.fetchVerifiedTx = func(_ context.Context, _ string, _ scanner.ChainConfig, _ string) (*verifiedTxSnapshot, error) {
			if rpcCalls.Add(1) == 1 {
				close(started)
				<-release
			}
			return &verifiedTxSnapshot{notFound: true}, nil
		}

		expectSecurityUnlocked(mock)
		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txA, int64(10), addrA).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txB, int64(20), addrB).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))

		var wg sync.WaitGroup
		var errA error
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errA = s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txA})
		}()
		<-started

		_, errB := s.VerifyUserDepositTx(t.Context(), 20, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txB})
		var rlErr *UserTxVerifyRateLimitError
		require.ErrorAs(t, errB, &rlErr)
		require.Equal(t, 2, rlErr.RetryAfterSeconds)

		close(release)
		wg.Wait()
		require.NoError(t, errA)
		require.EqualValues(t, 1, rpcCalls.Load(), "saturated global semaphore must not invoke a 2nd upstream RPC")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyDepositPoolDelegatedCaching(t *testing.T) {
	s, _ := newVerifyTxTestService(t, nil, enabledVerifyConfig(true))
	cfg := enabledVerifyConfig(true)
	cfg.RPC[ChainBSC] = "https://rpc-a.example.test"

	pool1, err := s.verifyDepositPool(ChainBSC, cfg)
	require.NoError(t, err)
	require.NotNil(t, pool1)

	pool2, err := s.verifyDepositPool(ChainBSC, cfg)
	require.NoError(t, err)
	require.Same(t, pool1, pool2, "delegated read-only pool must be cached and reused per chain")

	cfg.RPC[ChainBSC] = "https://rpc-b.example.test"
	pool3, err := s.verifyDepositPool(ChainBSC, cfg)
	require.NoError(t, err)
	require.NotNil(t, pool3)
	require.NotSame(t, pool1, pool3, "delegated read-only pool must rebuild when RPC config changes")
}

func TestVerifyUserDepositTxAntiIDORAndTwoSecondNegativeCache(t *testing.T) {
	txHash := "0x" + strings.Repeat("b2", 32)
	userAAddr := "0x1111111111111111111111111111111111111111"
	userBAddr := "0x2222222222222222222222222222222222222222"
	userCAddr := "0x3333333333333333333333333333333333333333"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
		10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAAddr, Status: "active"}},
		20: {{UserID: 20, Family: addresses.FamilyEVM, Address: userBAddr, Status: "active"}},
		30: {{UserID: 30, Family: addresses.FamilyEVM, Address: userCAddr, Status: "active"}},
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

	// User A queries User B's transaction -> neutral not_found_yet (zero IDOR).
	expectSecurityUnlocked(mock)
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

	// Non-existent tx gets cached in 2s negative cache (< 3s user cooldown):
	// at +1s hits 0 RPCs, at +2.5s expires and queries RPC again.
	missingHash := "0x" + strings.Repeat("e5", 32)
	var missingCalls atomic.Int32
	s.userVerify.fetchVerifiedTx = func(_ context.Context, _ string, _ scanner.ChainConfig, _ string) (*verifiedTxSnapshot, error) {
		missingCalls.Add(1)
		return &verifiedTxSnapshot{notFound: true}, nil
	}
	expectSecurityUnlocked(mock)
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, missingHash, int64(20), userBAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	resMissing1, err := s.VerifyUserDepositTx(t.Context(), 20, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: missingHash})
	require.NoError(t, err)
	require.Equal(t, UserTxVerifyStatusNotFoundYet, resMissing1.Status)
	require.EqualValues(t, 1, missingCalls.Load())

	now = now.Add(time.Second)
	expectSecurityUnlocked(mock)
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, missingHash, int64(30), userCAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	resMissing2, err := s.VerifyUserDepositTx(t.Context(), 30, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: missingHash})
	require.NoError(t, err)
	require.Equal(t, UserTxVerifyStatusNotFoundYet, resMissing2.Status)
	require.EqualValues(t, 1, missingCalls.Load(), "2s negative cache must suppress repeat RPC within 2s")

	// After 3s total (past both 2s negCache AND 3s per-user cooldown), user 20 retries fresh.
	now = now.Add(2 * time.Second)
	expectSecurityUnlocked(mock)
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, missingHash, int64(20), userBAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	_, err = s.VerifyUserDepositTx(t.Context(), 20, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: missingHash})
	require.NoError(t, err)
	require.EqualValues(t, 2, missingCalls.Load(), "2s negative cache must expire before 3s user cooldown")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestVerifyUserDepositTxProvisionalRequiresSecurityWindowAndFailCloses(t *testing.T) {
	txHash := "0x" + strings.Repeat("c3", 32)
	userAddr := "0x4444444444444444444444444444444444444444"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"
	blockHash := "0x" + strings.Repeat("d4", 32)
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
				blockNumber: 555, blockHash: blockHash, blockTime: now, head: 556, final: false,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 2,
					From: "0x8888888888888888888888888888888888888888", To: userAddr,
					Token: bscUSDT, Amount: new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18)), BlockNumber: 555, BlockHash: blockHash,
				}},
			}, nil
		}

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(1), ChainBSC, txHash, 2, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 2).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				2, bscUSDT, "10.000000000000000000", "credited", "", int64(1), true, nil, 67.0,
				int64(555), blockHash, nil, "0x8888888888888888888888888888888888888888", userAddr,
			))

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
				blockNumber: 555, blockHash: blockHash, blockTime: now, head: 556, final: false,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 0,
					From: "0x8888888888888888888888888888888888888888", To: userAddr,
					Token: bscUSDT, Amount: big.NewInt(1e18), BlockNumber: 555, BlockHash: blockHash,
				}},
			}, nil
		}

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(1), ChainBSC, txHash, 0, "pending").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 0).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				0, bscUSDT, "1", "pending", "", int64(1), false, nil, 0.0,
				int64(555), blockHash, nil, "0x8888888888888888888888888888888888888888", userAddr,
			))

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
				blockNumber: 555, blockHash: blockHash, blockTime: now, head: 556, final: false,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 0,
					From: "0x8888888888888888888888888888888888888888", To: userAddr,
					Token: bscUSDT, Amount: big.NewInt(1e18), BlockNumber: 555, BlockHash: blockHash,
				}},
			}, nil
		}
		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		_, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.ErrorIs(t, err, ErrUserTxVerifySecurityLocked)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyUserDepositTxPostFinalityCanonicalRecheck(t *testing.T) {
	txHash := "0x" + strings.Repeat("f6", 32)
	userAddr := "0x5555555555555555555555555555555555555555"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"
	blockHash := "0x" + strings.Repeat("19", 32)
	forkBlockHash := "0x" + strings.Repeat("99", 32)
	transferTopic := "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
	fromTopic := "0x0000000000000000000000008888888888888888888888888888888888888888"
	toTopic := "0x000000000000000000000000" + strings.TrimPrefix(userAddr, "0x")
	amountData := "0x0000000000000000000000000000000000000000000000008ac7230489e80000" // 10 USDT

	newRPCServer := func(t *testing.T, onSecondBlockCall func(w http.ResponseWriter, id any) bool) (*httptest.Server, *atomic.Int32) {
		t.Helper()
		var blockNumCalls atomic.Int32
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
				result = "0x38"
			case "eth_getTransactionReceipt":
				result = map[string]any{
					"status": "0x1", "blockNumber": "0x64", "blockHash": blockHash, "transactionHash": txHash,
					"logs": []map[string]any{{
						"address": bscUSDT, "topics": []string{transferTopic, fromTopic, toTopic}, "data": amountData,
						"blockNumber": "0x64", "blockHash": blockHash, "transactionHash": txHash, "logIndex": "0x0", "removed": false,
					}},
				}
			case "eth_getBlockByNumber":
				var tag string
				_ = json.Unmarshal(req.Params[0], &tag)
				if tag == "finalized" {
					result = map[string]any{"number": "0x66", "hash": "0x" + strings.Repeat("20", 32), "timestamp": "0x69410000"}
				} else {
					if blockNumCalls.Add(1) == 2 && onSecondBlockCall != nil {
						if onSecondBlockCall(w, req.ID) {
							return
						}
					}
					result = map[string]any{"number": "0x64", "hash": blockHash, "parentHash": "0x" + strings.Repeat("18", 32), "timestamp": "0x6940ffff"}
				}
			case "eth_blockNumber":
				result = "0x68"
			default:
				t.Fatalf("unexpected RPC method: %s", req.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}))
		t.Cleanup(srv.Close)
		return srv, &blockNumCalls
	}

	t.Run("final credit succeeds only after second canonical block verification passes", func(t *testing.T) {
		srv, blockCalls := newRPCServer(t, nil)
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(false))
		s.pools[ChainBSC] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error { return nil }
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(3), ChainBSC, txHash, 0, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 0).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				0, bscUSDT, "10", "credited", "", int64(3), false, nil, 67.0,
				int64(100), blockHash, nil, "0x8888888888888888888888888888888888888888", userAddr,
			))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: "BSC", TxHash: "0x" + strings.ToUpper(txHash[2:])})
		require.NoError(t, err)
		require.EqualValues(t, 2, blockCalls.Load(), "must run VerifyCanonicalBlockTimestamp both before and after finality")
		require.Equal(t, 1, proc.processCalls)
		require.Equal(t, UserTxVerifyStatusCredited, res.Status)
		require.False(t, res.Provisional)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("orphan block detected on post-finality recheck returns not_found_yet and never credits", func(t *testing.T) {
		srv, blockCalls := newRPCServer(t, func(w http.ResponseWriter, id any) bool {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": id,
				"result": map[string]any{"number": "0x64", "hash": forkBlockHash, "parentHash": "0x" + strings.Repeat("18", 32), "timestamp": "0x6940ffff"},
			})
			return true
		})
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(false))
		s.pools[ChainBSC] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.EqualValues(t, 2, blockCalls.Load())
		require.Equal(t, UserTxVerifyStatusNotFoundYet, res.Status)
		require.Zero(t, proc.processCalls)
		require.Zero(t, proc.provisionalCalls)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("transient RPC error on post-finality recheck downgrades final=false and never permanently credits", func(t *testing.T) {
		srv, blockCalls := newRPCServer(t, func(w http.ResponseWriter, id any) bool {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": id,
				"error": map[string]any{"code": -32000, "message": "temporary upstream timeout"},
			})
			return true
		})
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(false))
		s.pools[ChainBSC] = rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(3), ChainBSC, txHash, 0, "pending").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 0).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				0, bscUSDT, "10", "pending", "", int64(3), false, nil, 0.0,
				int64(100), blockHash, nil, "0x8888888888888888888888888888888888888888", userAddr,
			))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.EqualValues(t, 2, blockCalls.Load())
		require.Zero(t, proc.processCalls, "transient post-finality recheck error must never call final Process")
		require.Equal(t, 1, proc.pendingCalls)
		require.Equal(t, UserTxVerifyStatusPending, res.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyUserDepositTxReorgPendingSyncBeforeCredit(t *testing.T) {
	txHash := "0x" + strings.Repeat("7a", 32)
	userAddr := "0x5555555555555555555555555555555555555555"
	fromAddr := "0x8888888888888888888888888888888888888888"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"
	oldHash := "0x" + strings.Repeat("11", 32)
	newHash := "0x" + strings.Repeat("22", 32)
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	t.Run("CAS-updates same log_index pending row to new canonical block before crediting", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(false))
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error { return nil }
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 101, blockHash: newHash, blockTime: now, head: 105, final: true,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 0,
					From: fromAddr, To: userAddr, Token: bscUSDT,
					Amount: new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18)), BlockNumber: 101, BlockHash: newHash,
				}},
			}, nil
		}

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				0, bscUSDT, "10", "pending", "", int64(0), false, nil, 0.0,
				int64(100), oldHash, nil, fromAddr, userAddr,
			))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET block_number = \$1, block_hash = \$2`).
			WithArgs(int64(101), newHash, ChainBSC, txHash, 0, "", int64(100), oldHash).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(3), ChainBSC, txHash, 0, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 0).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				0, bscUSDT, "10", "credited", "", int64(3), false, nil, 67.0,
				int64(101), newHash, nil, fromAddr, userAddr,
			))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, 1, proc.processCalls)
		require.Equal(t, UserTxVerifyStatusCredited, res.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("relocates shifted log_index pending row when no prior deterministic payment_order exists", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(false))
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error { return nil }
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 101, blockHash: newHash, blockTime: now, head: 105, final: true,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 4,
					From: fromAddr, To: userAddr, Token: bscUSDT,
					Amount: new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18)), BlockNumber: 101, BlockHash: newHash,
				}},
			}, nil
		}
		_, oldTradeNo := ledger.OrderIdentity(ChainBSC, txHash, 1)

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				1, bscUSDT, "10.000000000000000000", "pending", "", int64(0), false, nil, 0.0,
				int64(100), oldHash, nil, fromAddr, userAddr,
			))
		mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM payment_orders WHERE out_trade_no = \$1\)`).
			WithArgs(oldTradeNo).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET log_index = \$1, block_number = \$2, block_hash = \$3`).
			WithArgs(4, int64(101), newHash, ChainBSC, txHash, 1, "", int64(100), oldHash).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(3), ChainBSC, txHash, 4, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 4).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				4, bscUSDT, "10", "credited", "", int64(3), false, nil, 67.0,
				int64(101), newHash, nil, fromAddr, userAddr,
			))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, 1, proc.processCalls)
		require.Equal(t, UserTxVerifyStatusCredited, res.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("refuses to relocate shifted log_index when prior deterministic order already exists", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(false))
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error { return nil }
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 101, blockHash: newHash, blockTime: now, head: 105, final: true,
				transfers: []scanner.Transfer{{
					Chain: chain, TxHash: hash, LogIndex: 4,
					From: fromAddr, To: userAddr, Token: bscUSDT,
					Amount: new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18)), BlockNumber: 101, BlockHash: newHash,
				}},
			}, nil
		}
		_, oldTradeNo := ledger.OrderIdentity(ChainBSC, txHash, 1)

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				1, bscUSDT, "10", "pending", "", int64(0), false, nil, 0.0,
				int64(100), oldHash, nil, fromAddr, userAddr,
			))
		mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM payment_orders WHERE out_trade_no = \$1\)`).
			WithArgs(oldTradeNo).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 4).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Zero(t, proc.processCalls, "must never double-credit when prior deterministic order exists")
		require.Equal(t, UserTxVerifyStatusNotFoundYet, res.Status)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyUserDepositTxMultiLogBatchAndRPCFallback(t *testing.T) {
	txHash := "0x" + strings.Repeat("8b", 32)
	userAddr := "0x5555555555555555555555555555555555555555"
	fromAddr := "0x8888888888888888888888888888888888888888"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"
	blockHash := "0x" + strings.Repeat("44", 32)
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	t.Run("batch tx with one already-credited log still inspects RPC, credits sibling log, and aggregates total amount", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(true))
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error { return nil }
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 200, blockHash: blockHash, blockTime: now, head: 204, final: true,
				transfers: []scanner.Transfer{
					{
						Chain: chain, TxHash: hash, LogIndex: 0,
						From: fromAddr, To: userAddr, Token: bscUSDT,
						Amount: new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18)), BlockNumber: 200, BlockHash: blockHash,
					},
					{
						Chain: chain, TxHash: hash, LogIndex: 1,
						From: fromAddr, To: userAddr, Token: bscUSDT,
						Amount: new(big.Int).Mul(big.NewInt(5), big.NewInt(1e18)), BlockNumber: 200, BlockHash: blockHash,
					},
				},
			}, nil
		}

		expectSecurityUnlocked(mock)
		// DB already has log 0 credited, but NOT log 1 yet.
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				0, bscUSDT, "10", "credited", "", int64(3), false, nil, 67.0,
				int64(200), blockHash, int64(9001), fromAddr, userAddr,
			))
		// Only log 1 should be processed and updated.
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(3), ChainBSC, txHash, 1, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Read-back returns both logs 0 and 1.
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 0, 1).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).
				AddRow(0, bscUSDT, "10", "credited", "", int64(3), false, nil, 67.0, int64(200), blockHash, int64(9001), fromAddr, userAddr).
				AddRow(1, bscUSDT, "5", "credited", "", int64(3), false, nil, 33.5, int64(200), blockHash, int64(9002), fromAddr, userAddr))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, []int{1}, proc.processedLogs, "must skip already-credited log 0 and process unscanned sibling log 1")
		require.Equal(t, UserTxVerifyStatusCredited, res.Status)
		require.Equal(t, "15", res.Amount, "multi-log batch credit must aggregate token amount across credited logs")
		require.InDelta(t, 100.5, res.Credited, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("batch tx with one below_min ignored row does NOT mask valid sibling log", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(true))
		s.userVerify.securityRangeCheck = func(_ context.Context, _ *rpc.Pool, _ scanner.ChainConfig, _ uint64) error { return nil }
		proc := &fakeVerifyProcessor{}
		s.userVerify.newProcessor = func(CryptoConfig) userTxVerifyProcessor { return proc }
		s.userVerify.fetchVerifiedTx = func(_ context.Context, chain string, _ scanner.ChainConfig, hash string) (*verifiedTxSnapshot, error) {
			return &verifiedTxSnapshot{
				blockNumber: 200, blockHash: blockHash, blockTime: now, head: 201, final: false,
				transfers: []scanner.Transfer{
					{
						Chain: chain, TxHash: hash, LogIndex: 0,
						From: fromAddr, To: userAddr, Token: bscUSDT,
						Amount: big.NewInt(1e16), BlockNumber: 200, BlockHash: blockHash, // 0.01 USDT below_min
					},
					{
						Chain: chain, TxHash: hash, LogIndex: 1,
						From: fromAddr, To: userAddr, Token: bscUSDT,
						Amount: new(big.Int).Mul(big.NewInt(20), big.NewInt(1e18)), BlockNumber: 200, BlockHash: blockHash,
					},
				},
			}, nil
		}

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				0, bscUSDT, "0.01", "ignored", ledger.ReasonBelowMin, int64(0), false, nil, 0.0,
				int64(200), blockHash, nil, fromAddr, userAddr,
			))
		mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
			WithArgs(int64(1), ChainBSC, txHash, 1, "credited").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr, 0, 1).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).
				AddRow(0, bscUSDT, "0.01", "ignored", ledger.ReasonBelowMin, int64(0), false, nil, 0.0, int64(200), blockHash, nil, fromAddr, userAddr).
				AddRow(1, bscUSDT, "20", "credited", "", int64(1), true, nil, 134.0, int64(200), blockHash, int64(9003), fromAddr, userAddr))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, []int{1}, proc.processedLogs)
		require.Equal(t, UserTxVerifyStatusProvisional, res.Status)
		require.Equal(t, "20", res.Amount)
		require.InDelta(t, 134.0, res.Credited, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RPC error gracefully falls back to DB already_credited when all existing rows are credited", func(t *testing.T) {
		s, mock := newVerifyTxTestService(t, map[int64][]addresses.Assignment{
			10: {{UserID: 10, Family: addresses.FamilyEVM, Address: userAddr, Status: "active"}},
		}, enabledVerifyConfig(true))
		var notifiedUID int64
		s.SetOnUserCredited(func(uid int64) { notifiedUID = uid })
		s.userVerify.fetchVerifiedTx = func(_ context.Context, _ string, _ scanner.ChainConfig, _ string) (*verifiedTxSnapshot, error) {
			return nil, ErrUserTxVerifyRPCUnavailable
		}

		expectSecurityUnlocked(mock)
		mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), userAddr).
			WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
				0, bscUSDT, "10", "credited", "", int64(3), false, nil, 67.0,
				int64(200), blockHash, int64(9001), fromAddr, userAddr,
			))

		res, err := s.VerifyUserDepositTx(t.Context(), 10, UserDepositTxVerifyRequest{Chain: ChainBSC, TxHash: txHash})
		require.NoError(t, err)
		require.Equal(t, UserTxVerifyStatusAlreadyCredited, res.Status)
		require.InDelta(t, 67.0, res.Credited, 1e-9)
		require.EqualValues(t, 10, notifiedUID)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestVerifyUserDepositTxSingleflightIsolatesOwnershipAcrossUsers(t *testing.T) {
	txHash := "0x" + strings.Repeat("d7", 32)
	ownerAddr := "0x6666666666666666666666666666666666666666"
	otherAddr := "0x7777777777777777777777777777777777777777"
	bscUSDT := "0x55d398326f99059ff775485246999027b3197955"
	blockHash := "0x" + strings.Repeat("aa", 32)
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
			blockNumber: 700, blockHash: blockHash, blockTime: now, head: 701, final: false,
			transfers: []scanner.Transfer{{
				Chain: chain, TxHash: hash, LogIndex: 0,
				From: "0x8888888888888888888888888888888888888888", To: ownerAddr,
				Token: bscUSDT, Amount: new(big.Int).Mul(big.NewInt(5), big.NewInt(1e18)), BlockNumber: 700, BlockHash: blockHash,
			}},
		}, nil
	}

	expectSecurityUnlocked(mock)
	expectSecurityUnlocked(mock)
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), ownerAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(20), otherAddr).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()))
	mock.ExpectExec(`UPDATE deposit_transactions SET confirmations`).
		WithArgs(int64(1), ChainBSC, txHash, 0, "credited").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`FROM deposit_transactions`).WithArgs(ChainBSC, txHash, int64(10), ownerAddr, 0).
		WillReturnRows(sqlmock.NewRows(depositTxRowsColumns()).AddRow(
			0, bscUSDT, "5", "credited", "", int64(1), true, nil, 33.5,
			int64(700), blockHash, nil, "0x8888888888888888888888888888888888888888", ownerAddr,
		))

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

func TestAuthMeCacheInvalidationHooksAcrossCreditAndRevokePaths(t *testing.T) {
	t.Run("lookupDepositUserID resolves owner for provisional revoke cache invalidation", func(t *testing.T) {
		txHash := "0x" + strings.Repeat("e1", 32)
		s, mock := newVerifyTxTestService(t, nil, enabledVerifyConfig(true))
		mock.ExpectQuery(`SELECT COALESCE\(o\.user_id, a\.user_id, 0\)`).
			WithArgs(ChainBSC, txHash, 2).
			WillReturnRows(sqlmock.NewRows([]string{"uid"}).AddRow(int64(4242)))

		uid := s.lookupDepositUserID(t.Context(), ChainBSC, "0x"+strings.ToUpper(txHash[2:]), 2)
		require.EqualValues(t, 4242, uid)

		var invalidated int64
		s.SetOnUserCredited(func(id int64) { invalidated = id })
		s.notifyUserCredited(uid)
		require.EqualValues(t, 4242, invalidated)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("newDepositConfirmer wires SetCreditedNotifier to notifyUserCredited", func(t *testing.T) {
		s, _ := newVerifyTxTestService(t, nil, enabledVerifyConfig(true))
		conf := s.newDepositConfirmer(1, enabledVerifyConfig(true))
		require.NotNil(t, conf)
		require.NotNil(t, conf.processor)
		_, isLedger := conf.processor.(*ledger.Ledger)
		require.True(t, isLedger)
	})
}
