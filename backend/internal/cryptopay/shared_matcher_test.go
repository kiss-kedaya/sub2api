package cryptopay

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/payment"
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
	lockDepCols := []string{"id", "status", "reason", "to_address", "token", "amount", "block_number", "block_hash", "order_id", "credited_at", "po_status"}
	expectLockDep := func(mock sqlmock.Sqlmock, id int64, status, reason, amt string, blk uint64, bhash string, orderID, creditedAt any, poStatus string) {
		mock.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(lockDepCols).AddRow(id, status, reason, receiveAddr, tokenAddr, amt, blk, bhash, orderID, creditedAt, poStatus))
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
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending', reason = ''`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET confirmations = \$4,\s+required_confirmations = CASE WHEN \$5 > required_confirmations THEN \$5 ELSE required_confirmations END`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'confirming'[\s\S]+required_confirmations = CASE WHEN \$12 > required_confirmations THEN \$12 ELSE required_confirmations END`).WillReturnResult(sqlmock.NewResult(0, 1))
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
		expectLockDep(mock, 900, "pending", "", "50.02", 120, blockHash, nil, nil, "")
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
		mock.ExpectBegin()
		mock.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(4400)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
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
		expectLockDep(mock, 900, "pending", "", "50.02", 120, blockHash, nil, nil, "")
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
		expectLockDep(mock, 901, "pending", "", "50.02", 120, blockHash, nil, nil, "")
		mock.ExpectQuery(`AND log_index = \$3`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`AND status = 'confirming'[\s\S]+FOR UPDATE$`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`AND status IN \('pending', 'confirming', 'expired'\)[\s\S]+FOR UPDATE$`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT status FROM crypto_shared_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(SharedOrderStatusExpired))
		mock.ExpectExec(`UPDATE deposit_transactions SET status = 'ignored'`).
			WithArgs(int64(901), SharedDepositReasonExpiredLate).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		// Second call: already credited with linked order_id -> finalizes any unpaid shared order without second credit.
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock, 900, "credited", "", "50.020000000000000000", 120, blockHash, int64(4400), now, payment.OrderStatusCompleted)
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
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

	t.Run("HasRecordedTransfer and Process recover uncredited reorg_receipt_missing and reject superseded", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()

		recCols := []string{"from_address", "to_address", "token", "amount", "block_number", "block_hash", "status", "reason", "order_id", "credited_at", "unpaid"}
		// 1. Uncredited unlinked reorg_receipt_missing -> HasRecordedTransfer returns false (recoverable).
		mock.ExpectQuery(`AND o\.tx_hash <> '' AND o\.log_index >= 0[\s\S]+FROM deposit_transactions d`).
			WillReturnRows(sqlmock.NewRows(recCols).AddRow(senderAddr, receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, "reverted", "reorg_receipt_missing", nil, nil, false))
		// 2. Credited row with unpaid linked shared order -> HasRecordedTransfer returns false (replay recovery).
		mock.ExpectQuery(`AND o\.tx_hash <> '' AND o\.log_index >= 0[\s\S]+FROM deposit_transactions d`).
			WillReturnRows(sqlmock.NewRows(recCols).AddRow(senderAddr, receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, "credited", "", int64(4400), now, true))
		// 3. Pending row with order_id (fulfilled awaiting finalization) -> HasRecordedTransfer returns false.
		mock.ExpectQuery(`AND o\.tx_hash <> '' AND o\.log_index >= 0[\s\S]+FROM deposit_transactions d`).
			WillReturnRows(sqlmock.NewRows(recCols).AddRow(senderAddr, receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, "pending", "", int64(4401), nil, true))
		// 4. Superseded reverted row -> HasRecordedTransfer returns true (remains terminal).
		mock.ExpectQuery(`AND o\.tx_hash <> '' AND o\.log_index >= 0[\s\S]+FROM deposit_transactions d`).
			WillReturnRows(sqlmock.NewRows(recCols).AddRow(senderAddr, receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, "reverted", "superseded_by_manual_confirm", nil, nil, false))

		cred := &fakeSharedCreditor{}
		svc := &Service{db: db, config: cfg, creditor: cred}
		matcher := newSharedOrderMatcher(svc, cfg, nil)
		known, err := matcher.HasRecordedTransfer(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, known)
		known, err = matcher.HasRecordedTransfer(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, known)
		known, err = matcher.HasRecordedTransfer(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, known)
		known, err = matcher.HasRecordedTransfer(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.True(t, known)

		// 5. Process reopens uncredited unlinked reorg_receipt_missing and validates bound order amount/token/recipient.
		expectColdCache(mock, 1)
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock, 905, "reverted", "reorg_receipt_missing", "50.02", 120, blockHash, nil, nil, "")
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending', reason = ''`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3\s+AND tx_hash <> '' AND log_index >= 0 FOR UPDATE`).
			WithArgs(ChainBSC, txHash, 3).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`AND status = 'confirming'`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`AND status IN \('pending', 'confirming', 'expired'\)`).WillReturnRows(
			sqlmock.NewRows(testSettlementCols).AddRow(
				int64(66), "CSU66", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "350.14", SharedOrderStatusPending,
				"", -1, 3, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectBegin()
		mock.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(5500)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		credited, err := matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.True(t, credited)
		require.Len(t, cred.calls, 1)

		// 6. Process strictly refuses superseded_by_manual_confirm (no credit).
		expectColdCache(mock, 0)
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock, 906, "reverted", "superseded_by_manual_confirm", "50.02", 120, blockHash, nil, nil, "")
		mock.ExpectCommit()
		credited, err = matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Len(t, cred.calls, 1)

		// 7. Process finalizes fulfilled pending deposit (order_id IS NOT NULL + COMPLETED) in one tx without re-crediting.
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock, 907, "pending", "", "50.02", 120, blockHash, int64(5501), nil, payment.OrderStatusCompleted)
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'credited'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		credited, err = matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Len(t, cred.calls, 1)

		// 8. Process refuses stale credited replay when amount/blockHash mismatches verified transfer (leaves for reconcile).
		expectColdCache(mock, 1)
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock, 908, "credited", "", "99.99", 120, blockHash, int64(5502), now, payment.OrderStatusCompleted)
		mock.ExpectCommit()
		credited, err = matcher.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Len(t, cred.calls, 1)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Major #1 draining ETH order with HD confirmations=0 enforces 64 confs before settling", func(t *testing.T) {
		const (
			ethToken = "0xdac17f958d2ee523a2206206994597c13d831ec7"
			ethBlock = uint64(1000)
		)
		ethAmt := big.NewInt(50_020_000) // 50.02 USDT (6 decimals)
		ethCfg := DefaultCryptoConfig()
		ethCfg.Enabled = true
		ethCfg.Chains = []string{ChainEthereum}
		ethCfg.Confirmations[ChainEthereum] = 0 // HD-only 0-conf enabled while shared drains
		sa := DefaultSharedAddressConfig()
		sa.Enabled = false // draining!
		sa.Chains = map[string]CryptoSharedChainConfig{
			ChainEthereum: {Enabled: true, ReceiveAddress: receiveAddr, Tokens: []string{"USDT"}},
		}
		ethCfg.SharedAddress = &sa

		var rpcMu sync.Mutex
		headNum, safeNum := ethBlock+10, ethBlock+10
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				ID     any               `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			rpcMu.Lock()
			curHead, curSafe := headNum, safeNum
			rpcMu.Unlock()
			var result any
			switch req.Method {
			case "eth_chainId":
				result = "0x1"
			case "eth_getBlockByNumber":
				result = map[string]any{"number": fmt.Sprintf("0x%x", curSafe), "hash": blockHash}
			case "eth_blockNumber":
				result = fmt.Sprintf("0x%x", curHead)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}))
		defer srv.Close()
		ethCfg.RPC[ChainEthereum] = srv.URL
		ethCfg, err := NormalizeConfig(ethCfg)
		require.NoError(t, err)
		require.Equal(t, 0, ethCfg.Confirmations[ChainEthereum])

		ethTransfer := scanner.Transfer{
			Chain: ChainEthereum, TxHash: txHash, LogIndex: 1, From: senderAddr, To: receiveAddr,
			Token: ethToken, Amount: new(big.Int).Set(ethAmt), Decimals: 6,
			BlockNumber: ethBlock, BlockHash: blockHash, BlockTimestamp: now,
		}

		// 1. Fail closed if no RPC pool is wired while confirmations < requiredSharedConfirmations.
		dbNoPool, mockNoPool, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = dbNoPool.Close() }()
		mockNoPool.ExpectQuery(`SELECT lower\(receive_address\), lower\(token_contract\), 1`).
			WillReturnRows(sqlmock.NewRows([]string{"addr", "contract", "active"}).AddRow(receiveAddr, ethToken, 1))
		cred := &fakeSharedCreditor{}
		noPoolMatcher := newSharedOrderMatcher(&Service{db: dbNoPool, config: ethCfg, creditor: cred}, ethCfg, nil)
		ok, err := noPoolMatcher.Process(context.Background(), ethTransfer, 6)
		require.Error(t, err)
		require.False(t, ok)
		require.Empty(t, cred.calls)
		require.NoError(t, mockNoPool.ExpectationsWereMet())

		// 2. With RPC pool at head=block+10 (< 64): records pending + updates confirming progress (10/64), does NOT credit.
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(`SELECT lower\(receive_address\), lower\(token_contract\), 1`).
			WillReturnRows(sqlmock.NewRows([]string{"addr", "contract", "active"}).AddRow(receiveAddr, ethToken, 1))
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending', reason = ''`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET confirmations`).
			WithArgs(ChainEthereum, txHash, 1, 10, 64).WillReturnResult(sqlmock.NewResult(0, 1))

		svc := &Service{
			db: db, config: ethCfg, creditor: cred,
			pools: map[string]*rpc.Pool{ChainEthereum: rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())},
		}
		matcher := newSharedOrderMatcher(svc, ethCfg, nil)
		credited, err := matcher.Process(context.Background(), ethTransfer, 6)
		require.NoError(t, err)
		require.False(t, credited)
		require.Empty(t, cred.calls)

		// 3. Once head reaches block+64 and safe >= block: settles and credits!
		rpcMu.Lock()
		headNum = ethBlock + 64
		safeNum = ethBlock + 32
		rpcMu.Unlock()
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT id, status, COALESCE\(reason, ''\), to_address, token, amount::text`).
			WillReturnRows(sqlmock.NewRows(lockDepCols).AddRow(int64(950), "pending", "", receiveAddr, ethToken, "50.02", ethBlock, blockHash, nil, nil, ""))
		mock.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).
			WithArgs(ChainEthereum, txHash, 1).
			WillReturnRows(sqlmock.NewRows(testSettlementCols).AddRow(
				int64(77), "CSU77", int64(88), ChainEthereum, "USDT", ethToken, 6,
				receiveAddr, "50.02", ethAmt.String(), "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "350.14", SharedOrderStatusConfirming,
				txHash, 1, 64, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectBegin()
		mock.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(6600)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		credited, err = matcher.Process(context.Background(), ethTransfer, 6)
		require.NoError(t, err)
		require.True(t, credited)
		require.Len(t, cred.calls, 1)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Major #3/#4/#5, Arch #1, and Unverified Major: reorg linked pending recovery, replay RowsAffected guard, reorg_noncanonical reopen, and bound tx conflict isolation", func(t *testing.T) {
		const newBlockHash = "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
		trNewBlock := makeTransfer()
		trNewBlock.BlockNumber = 125
		trNewBlock.BlockHash = newBlockHash

		// 1. Linked pending deposit reincluded in new canonical block with COMPLETED payment_order:
		// refreshes canonical block_number/block_hash and finalizes without re-crediting.
		db1, mock1, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db1.Close() }()
		expectColdCache(mock1, 1)
		mock1.ExpectBegin()
		mock1.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock1, 910, "pending", "", "50.02", 120, blockHash, int64(6001), nil, payment.OrderStatusCompleted)
		mock1.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'credited', provisional = FALSE, confirmations = \$2,\s+block_number = \$3, block_hash = \$4`).
			WithArgs(int64(910), 3, uint64(125), newBlockHash).WillReturnResult(sqlmock.NewResult(0, 1))
		mock1.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock1.ExpectCommit()

		cred1 := &fakeSharedCreditor{}
		m1 := newSharedOrderMatcher(&Service{db: db1, config: cfg, creditor: cred1}, cfg, nil)
		credited, err := m1.Process(context.Background(), trNewBlock, 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Empty(t, cred1.calls, "must NOT double-credit COMPLETED payment_order")
		require.NoError(t, mock1.ExpectationsWereMet())

		// 2. Linked pending deposit reincluded in new canonical block with INCOMPLETE payment_order:
		// refreshes canonical block_number/block_hash under lock and resumes fulfillment via CreditDeposit.
		db2, mock2, err := sqlmock.New()
		require.NoError(t, err)
		db2.SetMaxOpenConns(4)
		defer func() { _ = db2.Close() }()
		expectColdCache(mock2, 1)
		mock2.ExpectBegin()
		mock2.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock2, 911, "pending", "", "50.02", 120, blockHash, int64(6002), nil, payment.OrderStatusPaid)
		mock2.ExpectExec(`UPDATE deposit_transactions\s+SET block_number = \$2, block_hash = \$3, last_attempt_at = NOW\(\)\s+WHERE id = \$1 AND status = 'pending' AND order_id IS NOT NULL`).
			WithArgs(int64(911), uint64(125), newBlockHash).WillReturnResult(sqlmock.NewResult(0, 1))
		mock2.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).
			WithArgs(ChainBSC, txHash, 3).
			WillReturnRows(sqlmock.NewRows(testSettlementCols).AddRow(
				int64(61), "CSU61", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "350.14", SharedOrderStatusConfirming,
				txHash, 3, 3, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock2.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock2.ExpectCommit()
		mock2.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock2.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock2.ExpectBegin()
		mock2.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(6002)))
		mock2.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock2.ExpectCommit()
		mock2.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cred2 := &fakeSharedCreditor{}
		m2 := newSharedOrderMatcher(&Service{db: db2, config: cfg, creditor: cred2}, cfg, nil)
		credited, err = m2.Process(context.Background(), trNewBlock, 18)
		require.NoError(t, err)
		require.True(t, credited)
		require.Len(t, cred2.calls, 1)
		require.Equal(t, uint64(125), cred2.calls[0].BlockNum)
		require.Equal(t, newBlockHash, cred2.calls[0].BlockHash)
		require.NoError(t, mock2.ExpectationsWereMet())

		// 3. Major #4: replay finalization with RowsAffected=0 rolls back when order is NOT paid,
		// and commits idempotently when order IS already paid.
		db3, mock3, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db3.Close() }()
		expectColdCache(mock3, 1)
		// 3a. Missing/unpaid binding -> rolls back and returns error.
		mock3.ExpectBegin()
		mock3.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock3, 912, "pending", "", "50.02", 120, blockHash, int64(6003), nil, payment.OrderStatusCompleted)
		mock3.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'credited'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock3.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock3.ExpectQuery(`SELECT EXISTS\s*\(\s*SELECT 1 FROM crypto_shared_orders[\s\S]+AND status = 'paid'`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock3.ExpectRollback()
		// 3b. Already paid idempotent replay -> commits cleanly.
		mock3.ExpectBegin()
		mock3.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock3, 912, "pending", "", "50.02", 120, blockHash, int64(6003), nil, payment.OrderStatusCompleted)
		mock3.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'credited'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock3.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock3.ExpectQuery(`SELECT EXISTS\s*\(\s*SELECT 1 FROM crypto_shared_orders[\s\S]+AND status = 'paid'`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock3.ExpectCommit()

		m3 := newSharedOrderMatcher(&Service{db: db3, config: cfg, creditor: &fakeSharedCreditor{}}, cfg, nil)
		_, err = m3.Process(context.Background(), makeTransfer(), 18)
		require.Error(t, err)
		credited, err = m3.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.NoError(t, mock3.ExpectationsWereMet())

		// 4. Arch #1: HasRecordedTransfer + Process reopen uncredited unlinked reorg_noncanonical_block.
		db4, mock4, err := sqlmock.New()
		require.NoError(t, err)
		db4.SetMaxOpenConns(4)
		defer func() { _ = db4.Close() }()
		recCols := []string{"from_address", "to_address", "token", "amount", "block_number", "block_hash", "status", "reason", "order_id", "credited_at", "unpaid"}
		mock4.ExpectQuery(`FROM deposit_transactions d`).
			WillReturnRows(sqlmock.NewRows(recCols).AddRow(senderAddr, receiveAddr, tokenAddr, "50.02", uint64(120), blockHash, "reverted", "reorg_noncanonical_block", nil, nil, false))
		expectColdCache(mock4, 1)
		mock4.ExpectBegin()
		mock4.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock4, 913, "reverted", "reorg_noncanonical_block", "50.02", 120, blockHash, nil, nil, "")
		mock4.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending', reason = ''[\s\S]+'reorg_noncanonical_block'`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock4.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).WillReturnError(sql.ErrNoRows)
		mock4.ExpectQuery(`AND status = 'confirming'`).WillReturnError(sql.ErrNoRows)
		mock4.ExpectQuery(`AND status IN \('pending', 'confirming', 'expired'\)`).WillReturnRows(
			sqlmock.NewRows(testSettlementCols).AddRow(
				int64(67), "CSU67", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "350.14", SharedOrderStatusPending,
				"", -1, 3, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock4.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock4.ExpectCommit()
		mock4.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock4.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock4.ExpectBegin()
		mock4.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(6004)))
		mock4.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock4.ExpectCommit()
		mock4.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		cred4 := &fakeSharedCreditor{}
		m4 := newSharedOrderMatcher(&Service{db: db4, config: cfg, creditor: cred4}, cfg, nil)
		known, err := m4.HasRecordedTransfer(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, known)
		credited, err = m4.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.True(t, credited)
		require.Len(t, cred4.calls, 1)
		require.NoError(t, mock4.ExpectationsWereMet())

		// 5. Unverified Major: already-bound (chain, tx_hash, log_index) with mismatched amount
		// stops immediately, routes to manual review, and NEVER falls through to unbound orders.
		db5, mock5, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db5.Close() }()
		expectColdCache(mock5, 1)
		mock5.ExpectBegin()
		mock5.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock5, 914, "pending", "", "50.02", 120, blockHash, nil, nil, "")
		// Bound order occupies (bsc, txHash, 3) but expects a different raw amount!
		mock5.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).
			WithArgs(ChainBSC, txHash, 3).
			WillReturnRows(sqlmock.NewRows(testSettlementCols).AddRow(
				int64(68), "CSU68", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "99.99", "99990000000000000000", "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "699.93", SharedOrderStatusConfirming,
				txHash, 3, 3, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock5.ExpectExec(`UPDATE deposit_transactions SET status = 'ignored', reason = \$2`).
			WithArgs(int64(914), SharedDepositReasonBoundTxMismatch).WillReturnResult(sqlmock.NewResult(0, 1))
		mock5.ExpectCommit()

		cred5 := &fakeSharedCreditor{}
		var conflictReason string
		m5 := newSharedOrderMatcher(&Service{db: db5, config: cfg, creditor: cred5}, cfg, func(_ context.Context, _ scanner.Transfer, reason string) {
			conflictReason = reason
		})
		credited, err = m5.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Equal(t, SharedDepositReasonBoundTxMismatch, conflictReason)
		require.Empty(t, cred5.calls)
		require.NoError(t, mock5.ExpectationsWereMet())
	})

	t.Run("Major #3 order frozen required_confirmations enforced even when config lowered", func(t *testing.T) {
		// Config lowered to 3 confirmations while order was created with required_confirmations=12.
		// 1. Even when outer gate was skipped (livePool==nil, SharedAddressEnabled==true, cfg.Confirmations==3),
		//    Process must still fail closed rather than crediting below order.requiredConfirmations.
		dbNoPool, mockNoPool, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = dbNoPool.Close() }()
		expectColdCache(mockNoPool, 1)
		mockNoPool.ExpectBegin()
		mockNoPool.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))
		expectLockDep(mockNoPool, 920, "pending", "", "50.02", 120, blockHash, nil, nil, "")
		mockNoPool.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).
			WillReturnRows(sqlmock.NewRows(testSettlementCols).AddRow(
				int64(81), "CSU81", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "350.14", SharedOrderStatusConfirming,
				txHash, 3, 12, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mockNoPool.ExpectRollback()

		credNoPool := &fakeSharedCreditor{}
		mNoPool := newSharedOrderMatcher(&Service{db: dbNoPool, config: cfg, creditor: credNoPool}, cfg, nil)
		credited, err := mNoPool.Process(context.Background(), makeTransfer(), 18)
		require.Error(t, err)
		require.False(t, credited)
		require.Empty(t, credNoPool.calls)
		require.NoError(t, mockNoPool.ExpectationsWereMet())

		// 2. With finalityCheck: at 5 confs (passes outer 3-conf gate, fails order's 12-conf floor),
		//    Process rolls back claim tx, advances confirming progress (5/12), and does NOT credit.
		//    Once 12 confs reached, Process binds and credits with confirmations=12.
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		db.SetMaxOpenConns(4)
		defer func() { _ = db.Close() }()
		expectColdCache(mock, 1)
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(1, 1))
		expectLockDep(mock, 921, "pending", "", "50.02", 120, blockHash, nil, nil, "")
		mock.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).
			WillReturnRows(sqlmock.NewRows(testSettlementCols).AddRow(
				int64(82), "CSU82", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "350.14", SharedOrderStatusConfirming,
				txHash, 3, 12, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock.ExpectRollback()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = 'pending', reason = ''`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET confirmations = \$4,\s+required_confirmations = CASE WHEN \$5 > required_confirmations THEN \$5 ELSE required_confirmations END`).
			WithArgs(ChainBSC, txHash, 3, 5, 12).WillReturnResult(sqlmock.NewResult(0, 1))

		curDepth := uint64(5)
		cred := &fakeSharedCreditor{}
		m := newSharedOrderMatcher(&Service{db: db, config: cfg, creditor: cred}, cfg, nil)
		m.finalityCheck = func(_ context.Context, _ string, _, required uint64) (bool, uint64, error) {
			if curDepth >= required {
				return true, required, nil
			}
			return false, curDepth, nil
		}

		credited, err = m.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.False(t, credited)
		require.Empty(t, cred.calls)

		// Now depth reaches 12 -> attempt 0 triggers recheck for 12, succeeds, attempt 1 binds and settles!
		curDepth = 12
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock, 921, "pending", "", "50.02", 120, blockHash, nil, nil, "")
		mock.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).
			WillReturnRows(sqlmock.NewRows(testSettlementCols).AddRow(
				int64(82), "CSU82", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "350.14", SharedOrderStatusConfirming,
				txHash, 3, 12, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock.ExpectRollback()
		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO deposit_transactions`).WillReturnResult(sqlmock.NewResult(0, 0))
		expectLockDep(mock, 921, "pending", "", "50.02", 120, blockHash, nil, nil, "")
		mock.ExpectQuery(`WHERE chain = \$1 AND lower\(tx_hash\) = lower\(\$2\) AND log_index = \$3`).
			WillReturnRows(sqlmock.NewRows(testSettlementCols).AddRow(
				int64(82), "CSU82", int64(88), ChainBSC, "USDT", tokenAddr, 18,
				receiveAddr, "50.02", raw5002.String(), "7.0", "7.0", "0", "custom",
				now.Add(-2*time.Minute), "350.14", SharedOrderStatusConfirming,
				txHash, 3, 12, now.Add(5*time.Minute), now.Add(-5*time.Minute)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = CASE`).
			WithArgs(int64(82), txHash, 3, senderAddr, uint64(120), blockHash, now, 12, int64(921)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery(`SELECT EXISTS`).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectBegin()
		mock.ExpectQuery(`UPDATE deposit_transactions\s+SET status = 'credited'`).
			WithArgs(ChainBSC, txHash, 3, 12).
			WillReturnRows(sqlmock.NewRows([]string{"order_id"}).AddRow(int64(7700)))
		mock.ExpectExec(`UPDATE crypto_shared_orders\s+SET status = 'paid'`).
			WithArgs(int64(82), int64(7700), int64(921), 12).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		credited, err = m.Process(context.Background(), makeTransfer(), 18)
		require.NoError(t, err)
		require.True(t, credited)
		require.Len(t, cred.calls, 1)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
