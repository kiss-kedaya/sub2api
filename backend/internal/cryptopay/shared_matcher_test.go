package cryptopay

import (
	"context"
	"database/sql"
	"math/big"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/stretchr/testify/require"
)

func TestSharedOrderMatcherLifecycleCacheAndH1(t *testing.T) {
	const (
		receiveAddr = "0x9999999999999999999999999999999999999999"
		senderAddr  = "0x7777777777777777777777777777777777777777"
		tokenAddr   = "0x55d398326f99059ff775485246999027b3197955"
		txHash      = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		blockHash   = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	raw5002, _ := new(big.Int).SetString("50020000000000000000", 10)
	now := time.Date(2026, 12, 5, 12, 5, 0, 0, time.UTC)
	cfg := makeSharedTestCfg(t, receiveAddr)

	makeTransfer := func() scanner.Transfer {
		return scanner.Transfer{
			Chain: ChainBSC, TxHash: txHash, LogIndex: 3, From: senderAddr, To: receiveAddr,
			Token: tokenAddr, Amount: new(big.Int).Set(raw5002), Decimals: 18,
			BlockNumber: 120, BlockHash: blockHash, BlockTimestamp: now,
		}
	}
	expectColdCache := func(mock sqlmock.Sqlmock, active int) {
		rows := sqlmock.NewRows([]string{"addr", "contract", "active"})
		if active > 0 {
			rows.AddRow(receiveAddr, tokenAddr, active)
		}
		mock.ExpectQuery(`SELECT lower\(receive_address\), lower\(token_contract\), 1`).WillReturnRows(rows)
	}

	t.Run("ProcessProvisional never credits and sharedAddrCache avoids repeated PG scans", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		expectColdCache(mock, 1)
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))

		cred := &fakeSharedCreditor{}
		svc := &Service{db: db, config: cfg, creditor: cred}
		comp := newCompositeDepositHandler(svc, cfg, nil, newSharedOrderMatcher(svc, cfg, nil), false)

		credited, err := comp.ProcessProvisional(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Empty(t, cred.calls)
		// Second lookups hit O(1) memory cache with zero additional SQL queries!
		require.True(t, comp.TracksSharedTransfer(context.Background(), ChainBSC, receiveAddr))
		require.True(t, comp.ShouldObserveSharedHead(context.Background(), ChainBSC))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ObserveVerifiedUnconfirmed, OnPendingReincluded (H1), and OnPendingReverted", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		expectColdCache(mock, 1)
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET confirmations`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'confirming'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET log_index = \$4`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE WHEN NOW\(\) < expires_at`).WillReturnResult(sqlmock.NewResult(0, 1))

		svc := &Service{db: db, config: cfg}
		matcher := newSharedOrderMatcher(svc, cfg, nil)
		require.NoError(t, matcher.ObserveVerifiedUnconfirmed(context.Background(), makeTransfer(), 18, 1, 3))
		require.NoError(t, matcher.OnPendingReincluded(context.Background(), ChainBSC, txHash, 3, 5, 121, blockHash, now))
		require.NoError(t, matcher.OnPendingReverted(context.Background(), ChainBSC, txHash, 5, "reorg_receipt_missing"))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("skips native/own sender and fails closed on zero BlockTimestamp", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		expectColdCache(mock, 1)

		c := cfg
		c.HotWalletEVM = senderAddr
		cred := &fakeSharedCreditor{}
		matcher := newSharedOrderMatcher(&Service{db: db, config: c, creditor: cred}, c, nil)

		nativeTx := makeTransfer()
		nativeTx.Native, nativeTx.Token = true, scanner.NativeToken
		ok, err := matcher.Process(context.Background(), nativeTx, 18)
		require.NoError(t, err)
		require.False(t, ok)

		ok, err = matcher.Process(context.Background(), makeTransfer(), 18) // own sender
		require.NoError(t, err)
		require.False(t, ok)

		noTS := makeTransfer()
		noTS.From = "0x8888888888888888888888888888888888888888"
		noTS.BlockTimestamp = time.Time{}
		ok, err = matcher.Process(context.Background(), noTS, 18)
		require.Error(t, err)
		require.False(t, ok)
		require.Empty(t, cred.calls)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("finalized transfer settles matched order under R2-H1 confirm lock (and H1 reincluded fallback)", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()
		expectColdCache(mock, 1)
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`SELECT id, status FROM deposit_transactions`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(900), "pending"))
		mock.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).WillReturnError(sql.ErrNoRows)
		// H1 fallback matches confirming order with same tx_hash at new log_index!
		mock.ExpectQuery(`AND status = 'confirming'`).WillReturnRows(
			sqlmock.NewRows(testSettlementCols).AddRow(
				int64(55), "CSU55", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.1", "7.0", "1.4286", "okx_c2c",
				now.Add(-2*time.Minute), "355.142", SharedOrderStatusConfirming,
				txHash, 2, 3, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(4400)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cred := &fakeSharedCreditor{}
		matcher := newSharedOrderMatcher(&Service{db: db, config: cfg, creditor: cred}, cfg, nil)
		credited, err := matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.True(t, credited)
		require.Len(t, cred.calls, 1)
		require.InDelta(t, 355.142, cred.calls[0].CreditUSDT, 1e-6)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("R2-H1 aborts credit without double-credit if superseded before confirm lock", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()
		expectColdCache(mock, 1)
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`SELECT id, status FROM deposit_transactions`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(900), "pending"))
		mock.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).WillReturnRows(
			sqlmock.NewRows(testSettlementCols).AddRow(
				int64(55), "CSU55", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.1", "7.0", "1.4286", "okx_c2c",
				now.Add(-2*time.Minute), "355.142", SharedOrderStatusConfirming,
				txHash, 3, 3, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cred := &fakeSharedCreditor{}
		matcher := newSharedOrderMatcher(&Service{db: db, config: cfg, creditor: cred}, cfg, nil)
		credited, err := matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Empty(t, cred.calls)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("late expired arrival marks ignored and dedup skips already-credited", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		expectColdCache(mock, 0)
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`SELECT id, status FROM deposit_transactions`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(901), "pending"))
		mock.ExpectQuery(`AND log_index = \$3`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`AND status = 'confirming'`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`AND status IN \('pending', 'confirming', 'expired'\)`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT status FROM crypto_shared_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(SharedOrderStatusExpired))
		mock.ExpectExec(`UPDATE deposit_transactions SET status = 'ignored'`).
			WithArgs(int64(901), SharedDepositReasonExpiredLate).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		// Second call: already credited -> short-circuit without second credit.
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT id, status FROM deposit_transactions`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(900), "credited"))
		mock.ExpectCommit()

		cred := &fakeSharedCreditor{}
		var notified string
		matcher := newSharedOrderMatcher(&Service{db: db, config: cfg, creditor: cred}, cfg, func(_ context.Context, _ scanner.Transfer, reason string) {
			notified = reason
		})
		credited, err := matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Equal(t, SharedDepositReasonExpiredLate, notified)

		credited, err = matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Empty(t, cred.calls)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
