package cryptopay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/shopspring/decimal"
)

// SharedOrderMatcher processes on-chain ERC-20 transfers arriving at shared receiving
// addresses and settles matching crypto_shared_orders strictly after finality.
// It NEVER issues provisional/0-conf credits and NEVER triggers HD autoGas.
type SharedOrderMatcher struct {
	svc         *Service
	db          *sql.DB
	cfg         CryptoConfig
	onUnmatched func(ctx context.Context, t scanner.Transfer, reason string)
}

func newSharedOrderMatcher(
	svc *Service,
	cfg CryptoConfig,
	onUnmatched func(ctx context.Context, t scanner.Transfer, reason string),
) *SharedOrderMatcher {
	return &SharedOrderMatcher{
		svc:         svc,
		db:          svc.db,
		cfg:         cfg,
		onUnmatched: onUnmatched,
	}
}

func (m *SharedOrderMatcher) isTokenAccepted(ctx context.Context, chain, toAddr, tokenContract string) (bool, error) {
	if strings.EqualFold(tokenContract, scanner.NativeToken) {
		return false, nil
	}
	if _, watched := watchedTokenDecimals(chain, tokenContract); !watched {
		return false, nil
	}
	if m.cfg.SharedAddress != nil {
		if entry, ok := m.cfg.SharedAddress.Chains[chain]; ok && entry.Enabled && strings.EqualFold(entry.ReceiveAddress, toAddr) {
			for _, sym := range entry.Tokens {
				if tok, tokOK := resolveSharedChainToken(chain, sym); tokOK && strings.EqualFold(tok.Contract, tokenContract) {
					return true, nil
				}
			}
		}
	}
	// If admin rotated address or toggled tokens while an order is in flight, still
	// allow settling that exact in-flight order's contract.
	if m.db == nil {
		return false, nil
	}
	var exists bool
	err := m.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM crypto_shared_orders
			 WHERE chain = $1
			   AND lower(receive_address) = lower($2)
			   AND lower(token_contract) = lower($3)
			   AND (status IN ('pending', 'confirming') OR expires_at >= NOW() - INTERVAL '15 minutes')
		)`, chain, toAddr, tokenContract).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

func (m *SharedOrderMatcher) shouldProcess(ctx context.Context, t scanner.Transfer) (bool, error) {
	if m == nil || m.svc == nil || m.db == nil {
		return false, nil
	}
	if t.Native || strings.EqualFold(t.Token, scanner.NativeToken) || t.Amount == nil || t.Amount.Sign() <= 0 {
		return false, nil
	}
	accepted, err := m.isTokenAccepted(ctx, t.Chain, t.To, t.Token)
	if err != nil || !accepted {
		return false, err
	}
	own, err := m.svc.isOwnSharedSender(ctx, t.Chain, t.From, t.To)
	if err != nil || own {
		return false, err
	}
	return true, nil
}

// ProcessPending records an unconfirmed shared-address transfer in deposit_transactions
// so retryPending tracks it to finality.
func (m *SharedOrderMatcher) ProcessPending(ctx context.Context, t scanner.Transfer, decimals int) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	ok, err := m.shouldProcess(ctx, t)
	if err != nil || !ok {
		return err
	}
	amountStr := decimal.NewFromBigInt(t.Amount, -int32(decimals)).String()
	_, err = m.db.ExecContext(ctx, `
		INSERT INTO deposit_transactions
		    (chain, tx_hash, log_index, from_address, to_address, token, amount, block_number, block_hash, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending')
		ON CONFLICT (chain, tx_hash, log_index) DO NOTHING`,
		t.Chain, strings.ToLower(t.TxHash), t.LogIndex,
		strings.ToLower(t.From), strings.ToLower(t.To), strings.ToLower(t.Token),
		amountStr, t.BlockNumber, t.BlockHash)
	if err != nil {
		return fmt.Errorf("record pending shared deposit: %w", err)
	}
	return nil
}

// ObserveVerifiedUnconfirmed marks a matched pending order as "confirming" at 0-conf
// after receipt + canonical block + exact log verification (NO balance credit!).
func (m *SharedOrderMatcher) ObserveVerifiedUnconfirmed(ctx context.Context, t scanner.Transfer, decimals int, confirmations, required uint64) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	ok, err := m.shouldProcess(ctx, t)
	if err != nil || !ok {
		return err
	}
	if t.BlockTimestamp.IsZero() {
		return nil
	}
	txHash := strings.ToLower(t.TxHash)
	from := strings.ToLower(t.From)
	to := strings.ToLower(t.To)
	token := strings.ToLower(t.Token)
	blockTS := t.BlockTimestamp.UTC()

	// Refresh confirmations if this tx is already bound to a confirming order.
	res, err := m.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET confirmations = $4,
		       required_confirmations = CASE WHEN $5 > 0 THEN $5 ELSE required_confirmations END,
		       updated_at = NOW()
		 WHERE chain = $1
		   AND lower(tx_hash) = lower($2)
		   AND log_index = $3
		   AND status = 'confirming'`,
		t.Chain, txHash, t.LogIndex, int(confirmations), int(required))
	if err != nil {
		return fmt.Errorf("refresh confirming shared order: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}

	// Atomically transition one matching pending order within [trunc_sec(created_at), expires_at] to confirming.
	_, err = m.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'confirming',
		       tx_hash = $5,
		       log_index = $6,
		       from_address = $7,
		       block_number = $8,
		       block_hash = $9,
		       block_timestamp = $10,
		       confirmations = $11,
		       required_confirmations = CASE WHEN $12 > 0 THEN $12 ELSE required_confirmations END,
		       updated_at = NOW()
		 WHERE id = (
		       SELECT id FROM crypto_shared_orders
		        WHERE chain = $1
		          AND lower(receive_address) = lower($2)
		          AND lower(token_contract) = lower($3)
		          AND payable_raw_units = $4::numeric
		          AND status = 'pending'
		          AND tx_hash = ''
		          AND $10 >= date_trunc('second', created_at)
		          AND $10 <= expires_at
		        ORDER BY id ASC
		        LIMIT 1
		        FOR UPDATE SKIP LOCKED
		 )
		   AND NOT EXISTS (
		       SELECT 1 FROM crypto_shared_orders existing
		        WHERE existing.chain = $1
		          AND lower(existing.tx_hash) = lower($5)
		          AND existing.log_index = $6
		   )`,
		t.Chain, to, token, t.Amount.String(),
		txHash, t.LogIndex, from, t.BlockNumber, t.BlockHash, blockTS,
		int(confirmations), int(required))
	if err != nil {
		return fmt.Errorf("mark shared order confirming: %w", err)
	}
	return nil
}

// UpdateConfirmingProgress updates confirmations on an already-confirming shared order.
func (m *SharedOrderMatcher) UpdateConfirmingProgress(ctx context.Context, chain, txHash string, logIndex int, confirmations, required uint64) error {
	if m == nil || m.db == nil || mode.ReadOnly() {
		return nil
	}
	_, err := m.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET confirmations = $4,
		       required_confirmations = CASE WHEN $5 > 0 THEN $5 ELSE required_confirmations END,
		       updated_at = NOW()
		 WHERE chain = $1
		   AND lower(tx_hash) = lower($2)
		   AND log_index = $3
		   AND status = 'confirming'
		   AND confirmations <> $4`,
		chain, strings.ToLower(txHash), logIndex, int(confirmations), int(required))
	if err != nil {
		return fmt.Errorf("update confirming shared order progress: %w", err)
	}
	return nil
}

// OnPendingReverted releases a confirming shared order if its unconfirmed tx was reverted or reorged away.
func (m *SharedOrderMatcher) OnPendingReverted(ctx context.Context, chain, txHash string, logIndex int, reason string) error {
	if m == nil || m.db == nil || mode.ReadOnly() {
		return nil
	}
	res, err := m.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = CASE WHEN NOW() < expires_at THEN 'pending' ELSE 'expired' END,
		       tx_hash = '',
		       log_index = -1,
		       from_address = '',
		       block_number = 0,
		       block_hash = '',
		       block_timestamp = NULL,
		       confirmations = 0,
		       updated_at = NOW()
		 WHERE chain = $1
		   AND lower(tx_hash) = lower($2)
		   AND log_index = $3
		   AND status = 'confirming'`,
		chain, strings.ToLower(txHash), logIndex)
	if err != nil {
		return fmt.Errorf("release reverted confirming shared order: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		slog.Warn("[cryptopay] confirming shared order released after unconfirmed tx revert/reorg",
			"chain", chain, "tx", txHash, "log_index", logIndex, "reason", reason)
	}
	return nil
}

// Process handles a FINALIZED on-chain transfer to a shared receiving address.
// Strictly enforces: finalized-only (never provisional), exact raw uint256 equality,
// block_timestamp inside [date_trunc('second', created_at), expires_at], global
// (chain, tx_hash, log_index) dedup, frozen rate crediting via DepositCreditor, and
// zero autoGas invocation.
func (m *SharedOrderMatcher) Process(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	if err := mode.CheckWritable(); err != nil {
		return false, err
	}
	ok, err := m.shouldProcess(ctx, t)
	if err != nil || !ok {
		return false, err
	}
	if t.BlockTimestamp.IsZero() {
		return false, fmt.Errorf("shared order settlement requires canonical block timestamp for %s/%s/%d", t.Chain, t.TxHash, t.LogIndex)
	}
	txHash := strings.ToLower(t.TxHash)
	from := strings.ToLower(t.From)
	to := strings.ToLower(t.To)
	token := strings.ToLower(t.Token)
	blockTS := t.BlockTimestamp.UTC()
	amountStr := decimal.NewFromBigInt(t.Amount, -int32(decimals)).String()

	requiredConf := m.cfg.Confirmations[t.Chain]
	if requiredConf <= 0 {
		requiredConf = DefaultCryptoConfig().Confirmations[t.Chain]
	}

	// Step 1: Atomic dedup in deposit_transactions + atomic order match/claim inside one PG transaction.
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin shared match tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO deposit_transactions
		    (chain, tx_hash, log_index, from_address, to_address, token, amount, block_number, block_hash, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending')
		ON CONFLICT (chain, tx_hash, log_index) DO NOTHING`,
		t.Chain, txHash, t.LogIndex, from, to, token, amountStr, t.BlockNumber, t.BlockHash); err != nil {
		return false, fmt.Errorf("insert shared deposit_transactions: %w", err)
	}

	var depositTxID int64
	var depStatus string
	if err := tx.QueryRowContext(ctx, `
		SELECT id, status FROM deposit_transactions
		 WHERE chain = $1 AND tx_hash = $2 AND log_index = $3
		 FOR UPDATE`, t.Chain, txHash, t.LogIndex).Scan(&depositTxID, &depStatus); err != nil {
		return false, fmt.Errorf("lock shared deposit_transactions: %w", err)
	}
	if depStatus != "pending" {
		// Already credited, ignored, reverted, or dead_letter.
		_ = tx.Commit()
		return false, nil
	}

	// Check if an order is already bound to this exact (chain, tx_hash, log_index) (e.g. from observeHead or crashed retry).
	order, found, err := findOrderForFinalizedTransferTx(ctx, tx, t.Chain, to, token, t.Amount, txHash, t.LogIndex, blockTS)
	if err != nil {
		return false, err
	}
	if !found {
		ignoreReason := classifyUnmatchedSharedTransferTx(ctx, tx, t.Chain, to, token, t.Amount, blockTS)
		if _, err := tx.ExecContext(ctx, `
			UPDATE deposit_transactions
			   SET status = 'ignored', reason = $2, last_attempt_at = NOW()
			 WHERE id = $1 AND status = 'pending'`, depositTxID, ignoreReason); err != nil {
			return false, fmt.Errorf("mark unmatched shared deposit ignored: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		if m.onUnmatched != nil {
			m.onUnmatched(ctx, t, ignoreReason)
		}
		return false, nil
	}
	if order.status == SharedOrderStatusPaid {
		// Previously settled order whose deposit_transactions row didn't finish updating.
		if _, err := tx.ExecContext(ctx, `
			UPDATE deposit_transactions
			   SET status = 'credited', provisional = FALSE, confirmations = $2,
			       credited_at = COALESCE(credited_at, CURRENT_TIMESTAMP)
			 WHERE id = $1 AND status = 'pending'`, depositTxID, requiredConf); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}

	// Bind tx onto the matched order without changing 'expired' status to 'confirming'
	// (avoids any active-slot uniqueness conflict if another pending order holds the slot).
	if _, err := tx.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = CASE WHEN status = 'pending' THEN 'confirming' ELSE status END,
		       tx_hash = $2,
		       log_index = $3,
		       from_address = $4,
		       block_number = $5,
		       block_hash = $6,
		       block_timestamp = $7,
		       confirmations = $8,
		       required_confirmations = CASE WHEN $8 > required_confirmations THEN $8 ELSE required_confirmations END,
		       deposit_tx_id = $9,
		       updated_at = NOW()
		 WHERE id = $1 AND status <> 'paid'`,
		order.id, txHash, t.LogIndex, from, t.BlockNumber, t.BlockHash, blockTS, requiredConf, depositTxID); err != nil {
		return false, fmt.Errorf("bind matched shared order %d: %w", order.id, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit shared order match claim: %w", err)
	}

	// Step 2: Credit via DepositCreditor.CreditDeposit (outside claim tx; resumable & idempotent).
	if err := m.svc.creditBoundSharedOrder(ctx, order, t, depositTxID, requiredConf); err != nil {
		if errors.Is(err, ledger.ErrReorgedDuplicateTransfer) {
			const reason = "reorg_duplicate_credit_manual_review"
			_, _ = m.db.ExecContext(ctx, `
				UPDATE deposit_transactions SET status = 'reverted', reason = $2, last_attempt_at = NOW()
				 WHERE id = $1 AND status = 'pending'`, depositTxID, reason)
			if m.onUnmatched != nil {
				m.onUnmatched(ctx, t, reason)
			}
			return false, nil
		}
		return false, err
	}
	slog.Info("[cryptopay] shared order settled",
		"order_id", order.id, "order_no", order.orderNo, "user_id", order.userID,
		"chain", t.Chain, "token", order.tokenSymbol, "payable_amount", order.payableAmount,
		"expected_credit", order.expectedCredit, "tx", txHash, "log_index", t.LogIndex)
	return true, nil
}

func findOrderForFinalizedTransferTx(
	ctx context.Context,
	tx *sql.Tx,
	chain, to, token string,
	rawAmount *big.Int,
	txHash string,
	logIndex int,
	blockTS interface{},
) (sharedOrderSettlementRow, bool, error) {
	// 1. Resume an order already explicitly bound to this exact (chain, tx_hash, log_index).
	var bound sharedOrderSettlementRow
	err := tx.QueryRowContext(ctx, `
		SELECT id, order_no, user_id, chain, token_symbol, token_contract, token_decimals,
		       receive_address, payable_amount::text, payable_raw_units::text,
		       credit_rate::text, credit_base_rate::text, credit_bonus_percent::text,
		       credit_rate_source, credit_rate_at, expected_credit::text, status,
		       tx_hash, log_index, required_confirmations, expires_at, created_at
		  FROM crypto_shared_orders
		 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3
		 FOR UPDATE`, chain, txHash, logIndex).Scan(
		&bound.id, &bound.orderNo, &bound.userID, &bound.chain, &bound.tokenSymbol, &bound.tokenContract, &bound.tokenDecimals,
		&bound.receiveAddress, &bound.payableAmount, &bound.payableRawUnits,
		&bound.creditRate, &bound.creditBaseRate, &bound.creditBonusPercent,
		&bound.creditRateSource, &bound.creditRateAt, &bound.expectedCredit, &bound.status,
		&bound.txHash, &bound.logIndex, &bound.requiredConfirmations, &bound.expiresAt, &bound.createdAt,
	)
	if err == nil {
		return bound, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sharedOrderSettlementRow{}, false, fmt.Errorf("lookup bound shared order: %w", err)
	}

	// 2. Match eligible unbound order by exact (chain, receive_address, token_contract, payable_raw_units)
	// with block timestamp strictly inside [date_trunc('second', created_at), expires_at].
	// Allows status='expired' ONLY when block_ts <= expires_at (user paid on time before scanner caught up).
	var matched sharedOrderSettlementRow
	err = tx.QueryRowContext(ctx, `
		SELECT id, order_no, user_id, chain, token_symbol, token_contract, token_decimals,
		       receive_address, payable_amount::text, payable_raw_units::text,
		       credit_rate::text, credit_base_rate::text, credit_bonus_percent::text,
		       credit_rate_source, credit_rate_at, expected_credit::text, status,
		       tx_hash, log_index, required_confirmations, expires_at, created_at
		  FROM crypto_shared_orders
		 WHERE chain = $1
		   AND lower(receive_address) = lower($2)
		   AND lower(token_contract) = lower($3)
		   AND payable_raw_units = $4::numeric
		   AND status IN ('pending', 'confirming', 'expired')
		   AND tx_hash = ''
		   AND $5 >= date_trunc('second', created_at)
		   AND $5 <= expires_at
		 ORDER BY CASE status WHEN 'confirming' THEN 0 WHEN 'pending' THEN 1 ELSE 2 END, id ASC
		 LIMIT 1
		 FOR UPDATE SKIP LOCKED`,
		chain, to, token, rawAmount.String(), blockTS).Scan(
		&matched.id, &matched.orderNo, &matched.userID, &matched.chain, &matched.tokenSymbol, &matched.tokenContract, &matched.tokenDecimals,
		&matched.receiveAddress, &matched.payableAmount, &matched.payableRawUnits,
		&matched.creditRate, &matched.creditBaseRate, &matched.creditBonusPercent,
		&matched.creditRateSource, &matched.creditRateAt, &matched.expectedCredit, &matched.status,
		&matched.txHash, &matched.logIndex, &matched.requiredConfirmations, &matched.expiresAt, &matched.createdAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return sharedOrderSettlementRow{}, false, nil
	}
	if err != nil {
		return sharedOrderSettlementRow{}, false, fmt.Errorf("match shared order: %w", err)
	}
	return matched, true, nil
}

func classifyUnmatchedSharedTransferTx(
	ctx context.Context,
	tx *sql.Tx,
	chain, to, token string,
	rawAmount *big.Int,
	blockTS interface{},
) string {
	var recentStatus string
	err := tx.QueryRowContext(ctx, `
		SELECT status
		  FROM crypto_shared_orders
		 WHERE chain = $1
		   AND lower(receive_address) = lower($2)
		   AND lower(token_contract) = lower($3)
		   AND payable_raw_units = $4::numeric
		   AND status IN ('expired', 'cancelled')
		   AND $5 >= date_trunc('second', created_at)
		 ORDER BY id DESC
		 LIMIT 1`,
		chain, to, token, rawAmount.String(), blockTS).Scan(&recentStatus)
	if err == nil {
		switch recentStatus {
		case SharedOrderStatusCancelled:
			return SharedDepositReasonCancelled
		case SharedOrderStatusExpired:
			return SharedDepositReasonExpiredLate
		}
	}
	return SharedDepositReasonUnmatched
}

// compositeDepositHandler dispatches shared-address transfers to SharedOrderMatcher
// while leaving HD deposits on the existing Ledger path completely untouched.
type compositeDepositHandler struct {
	svc    *Service
	cfg    CryptoConfig
	hd     *ledger.Ledger
	shared *SharedOrderMatcher
	hdOn   bool
}

func newCompositeDepositHandler(svc *Service, cfg CryptoConfig, hd *ledger.Ledger, shared *SharedOrderMatcher, hdEnabled bool) *compositeDepositHandler {
	return &compositeDepositHandler{
		svc:    svc,
		cfg:    cfg,
		hd:     hd,
		shared: shared,
		hdOn:   hdEnabled,
	}
}

func (h *compositeDepositHandler) isSharedTransfer(ctx context.Context, chain, to string) (bool, error) {
	if h == nil || h.shared == nil || h.svc == nil {
		return false, nil
	}
	return h.svc.isSharedOrderReceiveAddress(ctx, h.cfg, chain, to)
}

func (h *compositeDepositHandler) Process(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To)
	if err != nil {
		return false, err
	}
	if isShared {
		return h.shared.Process(ctx, t, decimals)
	}
	if h.hdOn && h.hd != nil {
		return h.hd.Process(ctx, t, decimals)
	}
	return false, nil
}

func (h *compositeDepositHandler) ProcessPending(ctx context.Context, t scanner.Transfer, decimals int) error {
	isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To)
	if err != nil {
		return err
	}
	if isShared {
		return h.shared.ProcessPending(ctx, t, decimals)
	}
	if h.hdOn && h.hd != nil {
		return h.hd.ProcessPending(ctx, t, decimals)
	}
	return nil
}

// ProcessProvisional NEVER issues provisional balance credits for shared-address transfers.
func (h *compositeDepositHandler) ProcessProvisional(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To)
	if err != nil {
		return false, err
	}
	if isShared {
		return false, h.shared.ProcessPending(ctx, t, decimals)
	}
	if h.hdOn && h.hd != nil {
		return h.hd.ProcessProvisional(ctx, t, decimals)
	}
	return false, nil
}

func (h *compositeDepositHandler) HasRecordedTransfer(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	if h.hd != nil {
		return h.hd.HasRecordedTransfer(ctx, t, decimals)
	}
	return false, nil
}

func (h *compositeDepositHandler) ObserveVerifiedUnconfirmed(ctx context.Context, t scanner.Transfer, decimals int, confirmations, required uint64) error {
	isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To)
	if err != nil || !isShared {
		return err
	}
	return h.shared.ObserveVerifiedUnconfirmed(ctx, t, decimals, confirmations, required)
}

func (h *compositeDepositHandler) UpdateConfirmingProgress(ctx context.Context, chain, txHash string, logIndex int, confirmations, required uint64) error {
	if h == nil || h.shared == nil {
		return nil
	}
	return h.shared.UpdateConfirmingProgress(ctx, chain, txHash, logIndex, confirmations, required)
}

func (h *compositeDepositHandler) OnPendingReverted(ctx context.Context, chain, txHash string, logIndex int, reason string) error {
	if h == nil || h.shared == nil {
		return nil
	}
	return h.shared.OnPendingReverted(ctx, chain, txHash, logIndex, reason)
}
