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

func TestSharedOrderMatcherLifecycleAndDefenses(t *testing.T) {
	const (
		receiveAddr = "0x9999999999999999999999999999999999999999"
		senderAddr  = "0x7777777777777777777777777777777777777777"
		tokenAddr   = "0x55d398326f99059ff775485246999027b3197955" // BSC USDT (18 decimals)
		txHash      = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		blockHash   = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	raw5002, _ := new(big.Int).SetString("50020000000000000000", 10)
	now := time.Date(2026, 12, 5, 12, 5, 0, 0, time.UTC)

	makeCfg := func() CryptoConfig {
		cfg := DefaultCryptoConfig()
		cfg.Enabled = false
		cfg.RPC[ChainBSC] = "https://bsc-dataseed.binance.org"
		sa := DefaultSharedAddressConfig()
		sa.Enabled = true
		sa.Chains = map[string]CryptoSharedChainConfig{
			ChainBSC: {Enabled: true, ReceiveAddress: receiveAddr, Tokens: []string{"USDT"}},
		}
		cfg.SharedAddress = &sa
		out, err := NormalizeConfig(cfg)
		require.NoError(t, err)
		return out
	}

	makeTransfer := func() scanner.Transfer {
		return scanner.Transfer{
			Chain:          ChainBSC,
			TxHash:         txHash,
			LogIndex:       3,
			From:           senderAddr,
			To:             receiveAddr,
			Token:          tokenAddr,
			Amount:         new(big.Int).Set(raw5002),
			Decimals:       18,
			BlockNumber:    120,
			BlockHash:      blockHash,
			BlockTimestamp: now,
		}
	}

	t.Run("ProcessProvisional NEVER credits shared order", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))

		cfg := makeCfg()
		cred := &fakeSharedCreditor{}
		svc := &Service{db: db, config: cfg, creditor: cred}
		matcher := newSharedOrderMatcher(svc, cfg, nil)
		comp := newCompositeDepositHandler(svc, cfg, nil, matcher, false)

		credited, err := comp.ProcessProvisional(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited, "shared-address deposits must NEVER receive provisional/0-conf credit")
		require.Empty(t, cred.calls)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ObserveVerifiedUnconfirmed marks pending order confirming without crediting", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET confirmations`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'confirming'`).WillReturnResult(sqlmock.NewResult(0, 1))

		cfg := makeCfg()
		cred := &fakeSharedCreditor{}
		svc := &Service{db: db, config: cfg, creditor: cred}
		matcher := newSharedOrderMatcher(svc, cfg, nil)

		err = matcher.ObserveVerifiedUnconfirmed(context.Background(), makeTransfer(), 18, 1, 3)
		require.NoError(t, err)
		require.Empty(t, cred.calls)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("OnPendingReverted releases confirming order after unconfirmed reorg/revert", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE WHEN NOW\(\) < expires_at THEN 'pending' ELSE 'expired' END`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		cfg := makeCfg()
		svc := &Service{db: db, config: cfg}
		matcher := newSharedOrderMatcher(svc, cfg, nil)

		err = matcher.OnPendingReverted(context.Background(), ChainBSC, txHash, 3, "reorg_noncanonical_block")
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("skips native transfers and own-wallet senders", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		cfg := makeCfg()
		cfg.HotWalletEVM = senderAddr
		cred := &fakeSharedCreditor{}
		svc := &Service{db: db, config: cfg, creditor: cred}
		matcher := newSharedOrderMatcher(svc, cfg, nil)

		nativeTx := makeTransfer()
		nativeTx.Native = true
		nativeTx.Token = scanner.NativeToken
		credited, err := matcher.Process(context.Background(), nativeTx, 18)
		require.NoError(t, err)
		require.False(t, credited)

		ownTx := makeTransfer()
		credited, err = matcher.Process(context.Background(), ownTx, 18)
		require.NoError(t, err)
		require.False(t, credited)

		require.Empty(t, cred.calls)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fails closed when BlockTimestamp is missing", func(t *testing.T) {
		db, _, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		cfg := makeCfg()
		svc := &Service{db: db, config: cfg, creditor: &fakeSharedCreditor{}}
		matcher := newSharedOrderMatcher(svc, cfg, nil)

		tr := makeTransfer()
		tr.BlockTimestamp = time.Time{}
		credited, err := matcher.Process(context.Background(), tr, 18)
		require.Error(t, err)
		require.False(t, credited)
	})

	t.Run("finalized transfer settles matched order with frozen rate and suppresses autoGas", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`SELECT id, status FROM deposit_transactions`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(900), "pending"))
		mock.ExpectQuery(`SELECT id, order_no, user_id[\s\S]+WHERE chain = \$1 AND lower\(tx_hash\)`).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id, order_no, user_id[\s\S]+WHERE chain = \$1\s+AND lower\(receive_address\)`).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "order_no", "user_id", "chain", "token_symbol", "token_contract", "token_decimals",
				"receive_address", "payable_amount", "payable_raw_units",
				"credit_rate", "credit_base_rate", "credit_bonus_percent",
				"credit_rate_source", "credit_rate_at", "expected_credit", "status",
				"tx_hash", "log_index", "required_confirmations", "expires_at", "created_at",
			}).AddRow(
				int64(55), "CSU55", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(),
				"7.1", "7.0", "1.4286",
				"okx_c2c", now.Add(-2*time.Minute), "355.142", SharedOrderStatusExpired,
				"", -1, 3, now.Add(5*time.Minute), now.Add(-5*time.Minute),
			))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		mock.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(4400)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))

		cfg := makeCfg()
		cred := &fakeSharedCreditor{}
		svc := &Service{db: db, config: cfg, creditor: cred}
		matcher := newSharedOrderMatcher(svc, cfg, nil)

		credited, err := matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.True(t, credited)
		require.Len(t, cred.calls, 1)
		require.Equal(t, int64(88), cred.calls[0].UserID)
		require.InDelta(t, 355.142, cred.calls[0].CreditUSDT, 1e-6)
		require.Equal(t, "7.1", cred.calls[0].CreditRate)
		require.Equal(t, "okx_c2c", cred.calls[0].CreditRateSource)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("late expired arrival marks ignored with shared_order_expired_late and notifies admin", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`SELECT id, status FROM deposit_transactions`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(901), "pending"))
		mock.ExpectQuery(`SELECT id, order_no, user_id[\s\S]+WHERE chain = \$1 AND lower\(tx_hash\)`).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id, order_no, user_id[\s\S]+WHERE chain = \$1\s+AND lower\(receive_address\)`).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT status\s+FROM crypto_shared_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(SharedOrderStatusExpired))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'ignored', reason = \$2`).
			WithArgs(int64(901), SharedDepositReasonExpiredLate).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		cfg := makeCfg()
		cred := &fakeSharedCreditor{}
		svc := &Service{db: db, config: cfg, creditor: cred}
		var notifiedReason string
		matcher := newSharedOrderMatcher(svc, cfg, func(_ context.Context, _ scanner.Transfer, reason string) {
			notifiedReason = reason
		})

		credited, err := matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Empty(t, cred.calls)
		require.Equal(t, SharedDepositReasonExpiredLate, notifiedReason)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("global dedup short-circuits already-credited tx without second credit", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT id, status FROM deposit_transactions`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(900), "credited"))
		mock.ExpectCommit()

		cfg := makeCfg()
		cred := &fakeSharedCreditor{}
		svc := &Service{db: db, config: cfg, creditor: cred}
		matcher := newSharedOrderMatcher(svc, cfg, nil)

		credited, err := matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Empty(t, cred.calls)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
