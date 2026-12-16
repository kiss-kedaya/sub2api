package cryptopay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/shopspring/decimal"
)

// SharedOrderMatcher settles ERC-20 transfers arriving at shared receiving addresses
// strictly after finality. It NEVER issues provisional credits and NEVER triggers autoGas.
type SharedOrderMatcher struct {
	svc           *Service
	db            *sql.DB
	cfg           CryptoConfig
	onUnmatched   func(ctx context.Context, t scanner.Transfer, reason string)
	finalityCheck func(ctx context.Context, chain string, blockNumber, required uint64) (final bool, confirmations uint64, err error)
}

const maxSharedTokenDecimals = 36

var errSharedBoundTxMismatch = errors.New("tx/log is already bound to a shared order with mismatched recipient, token, or amount")

func rawUnitsToDecimal(amount *big.Int, decimals int) (decimal.Decimal, bool) {
	if amount == nil || amount.Sign() <= 0 || decimals < 0 || decimals > maxSharedTokenDecimals {
		return decimal.Zero, false
	}
	return decimal.NewFromBigInt(amount, -int32(decimals)), true
}

func newSharedOrderMatcher(svc *Service, cfg CryptoConfig, onUnmatched func(context.Context, scanner.Transfer, string)) *SharedOrderMatcher {
	return &SharedOrderMatcher{svc: svc, db: svc.db, cfg: cfg, onUnmatched: onUnmatched}
}

func (m *SharedOrderMatcher) isTokenAccepted(ctx context.Context, chain, toAddr, tokenContract string) (bool, error) {
	if strings.EqualFold(tokenContract, scanner.NativeToken) {
		return false, nil
	}
	if _, watched := watchedTokenDecimals(chain, tokenContract); !watched {
		return false, nil
	}
	state, err := m.svc.sharedChainState(ctx, m.cfg, chain)
	if err != nil {
		return false, err
	}
	_, ok := state.addrTokens[strings.ToLower(strings.TrimSpace(toAddr))+"|"+strings.ToLower(strings.TrimSpace(tokenContract))]
	return ok, nil
}

func (m *SharedOrderMatcher) shouldProcess(ctx context.Context, t scanner.Transfer) (bool, error) {
	if m == nil || m.svc == nil || m.db == nil || t.Native || strings.EqualFold(t.Token, scanner.NativeToken) || t.Amount == nil || t.Amount.Sign() <= 0 {
		return false, nil
	}
	if accepted, err := m.isTokenAccepted(ctx, t.Chain, t.To, t.Token); err != nil || !accepted {
		return false, err
	}
	if own, err := m.svc.isOwnSharedSender(ctx, t.Chain, t.From, t.To); err != nil || own {
		return false, err
	}
	return true, nil
}

func (m *SharedOrderMatcher) ProcessPending(ctx context.Context, t scanner.Transfer, decimals int) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if ok, err := m.shouldProcess(ctx, t); err != nil || !ok {
		return err
	}
	amountDec, ok := rawUnitsToDecimal(t.Amount, decimals)
	if !ok {
		return fmt.Errorf("record pending shared deposit: invalid amount or decimals %d", decimals)
	}
	amountStr := amountDec.String()
	_, err := m.db.ExecContext(ctx, `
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

func (m *SharedOrderMatcher) updateConfirmingCount(ctx context.Context, chain, txHash string, logIndex int, confirmations, required uint64) (int64, error) {
	res, err := m.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET confirmations = $4,
		       required_confirmations = CASE WHEN $5 > required_confirmations THEN $5 ELSE required_confirmations END,
		       updated_at = NOW()
		 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3
		   AND status = 'confirming' AND (confirmations <> $4 OR $5 > required_confirmations)`,
		chain, strings.ToLower(txHash), logIndex, int(confirmations), int(required))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ObserveVerifiedUnconfirmed marks a matched pending order as "confirming" at 0-conf (NO balance credit).
func (m *SharedOrderMatcher) ObserveVerifiedUnconfirmed(ctx context.Context, t scanner.Transfer, decimals int, confirmations, required uint64) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if ok, err := m.shouldProcess(ctx, t); err != nil || !ok || t.BlockTimestamp.IsZero() {
		return err
	}
	txHash, from, to, token := strings.ToLower(t.TxHash), strings.ToLower(t.From), strings.ToLower(t.To), strings.ToLower(t.Token)
	// If this transfer was previously marked reverted solely due to missing receipts or
	// non-canonical block reorg (never credited and never linked to a payment_order),
	// reopen it on fresh canonical verification so retryPending can finalize it once confirmed.
	amountDec, ok := rawUnitsToDecimal(t.Amount, decimals)
	if !ok {
		return fmt.Errorf("observe confirming shared deposit: invalid amount or decimals %d", decimals)
	}
	amountStr := amountDec.String()
	if _, err := m.db.ExecContext(ctx, `
		UPDATE deposit_transactions
		   SET status = 'pending', reason = '', from_address = $4, to_address = $5,
		       token = $6, amount = $7, block_number = $8, block_hash = $9, last_attempt_at = NOW()
		 WHERE chain = $1 AND tx_hash = $2 AND log_index = $3
		   AND status = 'reverted' AND reason IN `+sharedReopenableRevertReasonsSQL+`
		   AND order_id IS NULL AND credited_at IS NULL`,
		t.Chain, txHash, t.LogIndex, from, to, token, amountStr, t.BlockNumber, t.BlockHash); err != nil {
		return fmt.Errorf("reopen reverted shared deposit on head observation: %w", err)
	}
	if n, err := m.updateConfirmingCount(ctx, t.Chain, txHash, t.LogIndex, confirmations, required); err != nil {
		return fmt.Errorf("refresh confirming shared order: %w", err)
	} else if n > 0 {
		return nil
	}
	_, err := m.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = 'confirming', tx_hash = $5, log_index = $6, from_address = $7,
		       block_number = $8, block_hash = $9, block_timestamp = $10,
		       confirmations = $11,
		       required_confirmations = CASE WHEN $12 > required_confirmations THEN $12 ELSE required_confirmations END,
		       updated_at = NOW()
		 WHERE id = (
		       SELECT id FROM crypto_shared_orders
		        WHERE chain = $1 AND lower(receive_address) = lower($2) AND lower(token_contract) = lower($3)
		          AND payable_raw_units = $4::numeric AND status = 'pending' AND tx_hash = ''
		          AND $10 >= date_trunc('second', created_at) AND $10 <= expires_at
		        ORDER BY id ASC LIMIT 1 FOR UPDATE SKIP LOCKED
		 )
		   AND NOT EXISTS (
		       SELECT 1 FROM crypto_shared_orders existing
		        WHERE existing.chain = $1 AND lower(existing.tx_hash) = lower($5) AND existing.log_index = $6
		   )`,
		t.Chain, to, token, t.Amount.String(),
		txHash, t.LogIndex, from, t.BlockNumber, t.BlockHash, t.BlockTimestamp.UTC(),
		int(confirmations), int(required))
	if err != nil {
		return fmt.Errorf("mark shared order confirming: %w", err)
	}
	return nil
}

func (m *SharedOrderMatcher) UpdateConfirmingProgress(ctx context.Context, chain, txHash string, logIndex int, confirmations, required uint64) error {
	if m == nil || m.db == nil || mode.ReadOnly() {
		return nil
	}
	_, err := m.updateConfirmingCount(ctx, chain, txHash, logIndex, confirmations, required)
	if err != nil {
		return fmt.Errorf("update confirming shared order progress: %w", err)
	}
	return nil
}

// OnPendingReverted releases a confirming shared order if its 0-conf tx was reverted/RBF-dropped.
func (m *SharedOrderMatcher) OnPendingReverted(ctx context.Context, chain, txHash string, logIndex int, reason string) error {
	if m == nil || m.db == nil || mode.ReadOnly() {
		return nil
	}
	res, err := m.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = CASE WHEN NOW() < expires_at THEN 'pending' ELSE 'expired' END,
		       tx_hash = '', log_index = -1, from_address = '',
		       block_number = 0, block_hash = '', block_timestamp = NULL,
		       confirmations = 0, updated_at = NOW()
		 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3 AND status = 'confirming'`,
		chain, strings.ToLower(txHash), logIndex)
	if err != nil {
		return fmt.Errorf("release reverted confirming shared order: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		m.svc.invalidateSharedAddrCache(chain)
		slog.Warn("[cryptopay] confirming shared order released after unconfirmed tx revert/reorg",
			"chain", chain, "tx", txHash, "log_index", logIndex, "reason", reason)
	}
	return nil
}

// OnPendingReincluded syncs a bound unpaid shared order when a short reorg relocates
// the same tx_hash to a new log_index/block (confirming) or refreshes the canonical
// block metadata at the same log_index (any unpaid bound order, including linked pending).
func (m *SharedOrderMatcher) OnPendingReincluded(ctx context.Context, chain, txHash string, oldLogIndex, newLogIndex int, blockNumber uint64, blockHash string, blockTS time.Time) error {
	if m == nil || m.db == nil || mode.ReadOnly() {
		return nil
	}
	_, err := m.db.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET log_index = $4, block_number = $5, block_hash = $6,
		       block_timestamp = COALESCE($7, block_timestamp), updated_at = NOW()
		 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3
		   AND tx_hash <> '' AND log_index >= 0
		   AND (status = 'confirming' OR ($3 = $4 AND status <> 'paid'))
		   AND NOT EXISTS (
		       SELECT 1 FROM crypto_shared_orders e
		        WHERE e.chain = $1 AND lower(e.tx_hash) = lower($2) AND e.log_index = $4
		          AND e.id <> crypto_shared_orders.id
		   )`,
		chain, strings.ToLower(txHash), oldLogIndex, newLogIndex, blockNumber, blockHash, nullUTC(blockTS))
	if err != nil {
		return fmt.Errorf("sync reincluded confirming shared order: %w", err)
	}
	return nil
}

func sharedDepositMatchesTransferIdentity(
	depTo, depToken, depAmount string, transfer scanner.Transfer, decimals int,
) bool {
	if strings.TrimSpace(transfer.BlockHash) == "" {
		return false
	}
	expected, ok := rawUnitsToDecimal(transfer.Amount, decimals)
	if !ok {
		return false
	}
	recorded, err := decimal.NewFromString(strings.TrimSpace(depAmount))
	if err != nil {
		return false
	}
	return recorded.Equal(expected) &&
		strings.EqualFold(strings.TrimSpace(depTo), strings.TrimSpace(transfer.To)) &&
		strings.EqualFold(strings.TrimSpace(depToken), strings.TrimSpace(transfer.Token))
}

func sharedDepositMatchesTransfer(
	depTo, depToken, depAmount string, depBlockNum uint64, depBlockHash string, transfer scanner.Transfer, decimals int,
) bool {
	return sharedDepositMatchesTransferIdentity(depTo, depToken, depAmount, transfer, decimals) &&
		depBlockNum == transfer.BlockNumber &&
		strings.EqualFold(strings.TrimSpace(depBlockHash), strings.TrimSpace(transfer.BlockHash))
}

func (m *SharedOrderMatcher) verifySharedFinality(ctx context.Context, chain string, blockNumber, required uint64) (bool, uint64, error) {
	if m.finalityCheck != nil {
		return m.finalityCheck(ctx, chain, blockNumber, required)
	}
	pool := m.svc.livePool(chain)
	if pool == nil {
		return false, 0, fmt.Errorf("shared order finality pool unavailable for %s", chain)
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	verifiedPool, err := scanner.VerifiedChainPool(verifyCtx, pool, chain)
	if err != nil {
		return false, 0, err
	}
	final, err := scanner.TransactionIsFinalForChain(verifyCtx, verifiedPool, chain, blockNumber, required)
	if err != nil {
		return false, 0, err
	}
	if final {
		return true, required, nil
	}
	var conf uint64
	if head, headErr := verifiedPool.BlockNumber(verifyCtx); headErr == nil && head > blockNumber {
		conf = head - blockNumber
		if required > 0 && conf >= required {
			conf = required - 1
		}
	}
	return false, conf, nil
}

func nullUTC(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC()
}

// Process settles a FINALIZED shared-address ERC-20 transfer via DepositCreditor.CreditDeposit.
func (m *SharedOrderMatcher) Process(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	if err := mode.CheckWritable(); err != nil {
		return false, err
	}
	if ok, err := m.shouldProcess(ctx, t); err != nil || !ok {
		return false, err
	}
	if t.BlockTimestamp.IsZero() {
		return false, fmt.Errorf("shared order settlement requires canonical block timestamp for %s/%s/%d", t.Chain, t.TxHash, t.LogIndex)
	}
	txHash, from, to, token := strings.ToLower(t.TxHash), strings.ToLower(t.From), strings.ToLower(t.To), strings.ToLower(t.Token)
	blockTS := t.BlockTimestamp.UTC()
	amountDec, amountOK := rawUnitsToDecimal(t.Amount, decimals)
	if !amountOK {
		return false, fmt.Errorf("shared order settlement invalid amount or decimals %d for %s/%s/%d", decimals, t.Chain, t.TxHash, t.LogIndex)
	}
	amountStr := amountDec.String()
	requiredConf := requiredSharedConfirmations(t.Chain, m.cfg)
	verifiedConf := 0

	// Enforce mandatory shared-order finality before auto-crediting, including draining
	// orders when shared_address.enabled=false and HD mode uses confirmations=0 (e.g. ETH).
	// When scanner already proved canonical finality for this exact (chain, blockNumber,
	// blockHash) at depth >= requiredConf in the same call chain, reuse that proof instead
	// of repeating uncached VerifiedChainPool + TransactionIsFinalForChain RPCs.
	if m.finalityCheck == nil && scanner.HasVerifiedFinality(ctx, t.Chain, t.BlockNumber, t.BlockHash, uint64(requiredConf)) {
		verifiedConf = requiredConf
	} else if m.finalityCheck != nil || m.cfg.Confirmations[t.Chain] < requiredConf || !m.cfg.SharedAddressEnabled() || m.svc.livePool(t.Chain) != nil {
		final, conf, finErr := m.verifySharedFinality(ctx, t.Chain, t.BlockNumber, uint64(requiredConf))
		if finErr != nil {
			return false, fmt.Errorf("verify shared order finality for %s/%s/%d: %w", t.Chain, txHash, t.LogIndex, finErr)
		}
		if !final {
			if err := m.ProcessPending(ctx, t, decimals); err != nil {
				return false, err
			}
			if err := m.ObserveVerifiedUnconfirmed(ctx, t, decimals, conf, uint64(requiredConf)); err != nil {
				return false, err
			}
			return false, nil
		}
		verifiedConf = requiredConf
	}

	var (
		order             sharedOrderSettlementRow
		depositTxID       int64
		effectiveRequired int
	)
	for attempt := 0; attempt < 2; attempt++ {
		var (
			done            bool
			recheckRequired int
			stepErr         error
		)
		order, depositTxID, effectiveRequired, recheckRequired, done, stepErr = m.claimOrderForSettlementTx(
			ctx, t, decimals, txHash, from, to, token, amountStr, blockTS, requiredConf, verifiedConf,
		)
		if stepErr != nil {
			return false, stepErr
		}
		if done {
			return false, nil
		}
		if recheckRequired == 0 {
			break
		}
		if attempt == 1 {
			return false, fmt.Errorf("shared order finality requirement increased concurrently for %s/%s/%d", t.Chain, txHash, t.LogIndex)
		}
		if m.finalityCheck == nil && scanner.HasVerifiedFinality(ctx, t.Chain, t.BlockNumber, t.BlockHash, uint64(recheckRequired)) {
			verifiedConf = recheckRequired
			continue
		}
		final, conf, finErr := m.verifySharedFinality(ctx, t.Chain, t.BlockNumber, uint64(recheckRequired))
		if finErr != nil {
			return false, fmt.Errorf("verify shared order finality for %s/%s/%d: %w", t.Chain, txHash, t.LogIndex, finErr)
		}
		if !final {
			if err := m.ProcessPending(ctx, t, decimals); err != nil {
				return false, err
			}
			if err := m.ObserveVerifiedUnconfirmed(ctx, t, decimals, conf, uint64(recheckRequired)); err != nil {
				return false, err
			}
			return false, nil
		}
		verifiedConf = recheckRequired
	}

	// Serialize settlement against concurrent AdminConfirmSharedOrder on the same order_id (R2-H1).
	release, err := m.svc.trySharedOrderConfirmLock(ctx, order.id)
	if err != nil {
		return false, err
	}
	if release == nil {
		return false, ErrSharedConfirmBusy
	}
	defer func() {
		if relErr := release(); relErr != nil {
			slog.Warn("[cryptopay] shared order confirm lock release failed", "order_id", order.id, "error", relErr)
		}
	}()
	var stillBound bool
	if err := m.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM crypto_shared_orders
			 WHERE id = $1 AND status <> 'paid' AND lower(tx_hash) = lower($2) AND log_index = $3
		)`, order.id, txHash, t.LogIndex).Scan(&stillBound); err != nil {
		return false, fmt.Errorf("recheck bound shared order %d: %w", order.id, err)
	}
	if !stillBound {
		return false, nil
	}

	if err := m.svc.creditBoundSharedOrder(ctx, order, t, depositTxID, effectiveRequired); err != nil {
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

func (m *SharedOrderMatcher) claimOrderForSettlementTx(
	ctx context.Context, t scanner.Transfer, decimals int,
	txHash, from, to, token, amountStr string, blockTS time.Time,
	requiredConf, verifiedConf int,
) (order sharedOrderSettlementRow, depositTxID int64, effectiveRequired int, recheckRequired int, done bool, err error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return order, 0, 0, 0, false, fmt.Errorf("begin shared match tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO deposit_transactions
		    (chain, tx_hash, log_index, from_address, to_address, token, amount, block_number, block_hash, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending')
		ON CONFLICT (chain, tx_hash, log_index) DO NOTHING`,
		t.Chain, txHash, t.LogIndex, from, to, token, amountStr, t.BlockNumber, t.BlockHash); err != nil {
		return order, 0, 0, 0, false, fmt.Errorf("insert shared deposit_transactions: %w", err)
	}

	var depStatus, depReason, depTo, depToken, depAmount, depBlockHash, paymentOrderStatus string
	var depBlockNum uint64
	var depOrderID sql.NullInt64
	var depCreditedAt sql.NullTime
	if err := tx.QueryRowContext(ctx, `
		SELECT id, status, COALESCE(reason, ''), to_address, token, amount::text,
		       block_number, block_hash, order_id, credited_at,
		       COALESCE((SELECT po.status FROM payment_orders po WHERE po.id = deposit_transactions.order_id), '')
		  FROM deposit_transactions
		 WHERE chain = $1 AND tx_hash = $2 AND log_index = $3 FOR UPDATE`, t.Chain, txHash, t.LogIndex).
		Scan(&depositTxID, &depStatus, &depReason, &depTo, &depToken, &depAmount,
			&depBlockNum, &depBlockHash, &depOrderID, &depCreditedAt, &paymentOrderStatus); err != nil {
		return order, 0, 0, 0, false, fmt.Errorf("lock shared deposit_transactions: %w", err)
	}
	// Reopen an uncredited, unlinked shared deposit that only reverted due to
	// transient missing receipts or non-canonical block reorg, refreshing it with
	// freshly verified canonical metadata.
	if depStatus == "reverted" && isReopenableSharedRevertReason(depReason) && !depOrderID.Valid && !depCreditedAt.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE deposit_transactions
			   SET status = 'pending', reason = '', from_address = $2, to_address = $3,
			       token = $4, amount = $5, block_number = $6, block_hash = $7,
			       last_attempt_at = NOW()
			 WHERE id = $1 AND status = 'reverted' AND reason IN `+sharedReopenableRevertReasonsSQL+`
			   AND order_id IS NULL AND credited_at IS NULL`,
			depositTxID, from, to, token, amountStr, t.BlockNumber, t.BlockHash); err != nil {
			return order, 0, 0, 0, false, fmt.Errorf("reopen reverted shared deposit: %w", err)
		}
		depStatus = "pending"
	}
	// Replay recovery: if a prior settlement already linked/fulfilled a payment_order:
	//   - 'credited' rows enforce strict block consistency (block_number + block_hash);
	//   - 'pending' linked rows whose transfer identity stayed intact may refresh their
	//     canonical block_number/block_hash under the row lock and either finalize
	//     without re-crediting (if payment_order is COMPLETED) or resume fulfillment.
	if (depStatus == "credited" || depStatus == "pending") && depOrderID.Valid {
		if depStatus == "credited" {
			if !sharedDepositMatchesTransfer(depTo, depToken, depAmount, depBlockNum, depBlockHash, t, decimals) {
				slog.Warn("[cryptopay] skipping shared order finalization for mismatched credited deposit",
					"chain", t.Chain, "tx", txHash, "log_index", t.LogIndex, "status", depStatus)
				return order, 0, 0, 0, true, tx.Commit()
			}
		} else {
			if !sharedDepositMatchesTransferIdentity(depTo, depToken, depAmount, t, decimals) {
				slog.Warn("[cryptopay] skipping shared order recovery for mismatched pending linked deposit",
					"chain", t.Chain, "tx", txHash, "log_index", t.LogIndex, "status", depStatus)
				return order, 0, 0, 0, true, tx.Commit()
			}
		}
		if depStatus == "credited" || paymentOrderStatus == BalanceOrderStatusCompleted {
			if depStatus == "pending" {
				if _, err := tx.ExecContext(ctx, `
					UPDATE deposit_transactions
					   SET status = 'credited', provisional = FALSE, confirmations = $2,
					       block_number = $3, block_hash = $4,
					       credited_at = COALESCE(credited_at, CURRENT_TIMESTAMP),
					       last_attempt_at = NOW()
					 WHERE id = $1 AND status = 'pending' AND order_id IS NOT NULL`,
					depositTxID, requiredConf, t.BlockNumber, t.BlockHash); err != nil {
					return order, 0, 0, 0, false, fmt.Errorf("finalize already-fulfilled shared deposit: %w", err)
				}
			}
			res, err := tx.ExecContext(ctx, `
				UPDATE crypto_shared_orders
				   SET status = 'paid',
				       payment_order_id = COALESCE($4, payment_order_id),
				       deposit_tx_id = CASE WHEN $5 > 0 THEN $5 ELSE deposit_tx_id END,
				       confirmations = CASE WHEN $6 > confirmations THEN $6 ELSE confirmations END,
				       block_number = CASE WHEN $10 > 0 THEN $10 ELSE block_number END,
				       block_hash = CASE WHEN $11 <> '' THEN $11 ELSE block_hash END,
				       block_timestamp = COALESCE($12, block_timestamp),
				       paid_at = COALESCE(paid_at, NOW()),
				       updated_at = NOW()
				 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3
				   AND tx_hash <> '' AND log_index >= 0
				   AND lower(receive_address) = lower($7) AND lower(token_contract) = lower($8)
				   AND payable_raw_units = $9::numeric
				   AND status <> 'paid'`,
				t.Chain, txHash, t.LogIndex, depOrderID, depositTxID, requiredConf,
				to, token, t.Amount.String(), t.BlockNumber, t.BlockHash, blockTS)
			if err != nil {
				return order, 0, 0, 0, false, fmt.Errorf("finalize already-credited shared order: %w", err)
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return order, 0, 0, 0, false, fmt.Errorf("check finalized shared order rows affected: %w", err)
			}
			if affected == 0 {
				var alreadyPaid bool
				if err := tx.QueryRowContext(ctx, `
					SELECT EXISTS (
						SELECT 1 FROM crypto_shared_orders
						 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3
						   AND tx_hash <> '' AND log_index >= 0
						   AND lower(receive_address) = lower($4) AND lower(token_contract) = lower($5)
						   AND payable_raw_units = $6::numeric
						   AND status = 'paid'
					)`, t.Chain, txHash, t.LogIndex, to, token, t.Amount.String()).Scan(&alreadyPaid); err != nil {
					return order, 0, 0, 0, false, fmt.Errorf("verify already-paid shared order %s/%s/%d: %w", t.Chain, txHash, t.LogIndex, err)
				}
				if !alreadyPaid {
					return order, 0, 0, 0, false, fmt.Errorf("shared order replay finalization missing or mismatched binding for %s/%s/%d", t.Chain, txHash, t.LogIndex)
				}
			}
			if err := tx.Commit(); err != nil {
				return order, 0, 0, 0, false, err
			}
			if affected > 0 {
				m.svc.invalidateSharedAddrCache(t.Chain)
			}
			return order, 0, 0, 0, true, nil
		}
		if depBlockNum != t.BlockNumber || !strings.EqualFold(strings.TrimSpace(depBlockHash), strings.TrimSpace(t.BlockHash)) {
			if _, err := tx.ExecContext(ctx, `
				UPDATE deposit_transactions
				   SET block_number = $2, block_hash = $3, last_attempt_at = NOW()
				 WHERE id = $1 AND status = 'pending' AND order_id IS NOT NULL`,
				depositTxID, t.BlockNumber, t.BlockHash); err != nil {
				return order, 0, 0, 0, false, fmt.Errorf("refresh reorged linked shared deposit block metadata: %w", err)
			}
		}
	}
	if depStatus != "pending" {
		return order, 0, 0, 0, true, tx.Commit()
	}

	var found bool
	order, found, err = findOrderForFinalizedTransferTx(ctx, tx, t.Chain, to, token, t.Amount, txHash, t.LogIndex, blockTS)
	if err != nil {
		if errors.Is(err, errSharedBoundTxMismatch) {
			slog.Warn("[cryptopay] shared transfer conflicts with existing bound order; routing to manual review",
				"chain", t.Chain, "tx", txHash, "log_index", t.LogIndex, "error", err)
			if !depOrderID.Valid {
				if _, upErr := tx.ExecContext(ctx, `
					UPDATE deposit_transactions SET status = 'ignored', reason = $2, last_attempt_at = NOW()
					 WHERE id = $1 AND status = 'pending' AND order_id IS NULL`,
					depositTxID, SharedDepositReasonBoundTxMismatch); upErr != nil {
					return order, 0, 0, 0, false, fmt.Errorf("mark conflicting shared deposit ignored: %w", upErr)
				}
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return order, 0, 0, 0, false, commitErr
			}
			if m.onUnmatched != nil {
				m.onUnmatched(ctx, t, SharedDepositReasonBoundTxMismatch)
			}
			return order, 0, 0, 0, true, nil
		}
		return order, 0, 0, 0, false, err
	}
	if !found {
		ignoreReason := classifyUnmatchedSharedTransferTx(ctx, tx, t.Chain, to, token, t.Amount, blockTS)
		if _, err := tx.ExecContext(ctx, `
			UPDATE deposit_transactions SET status = 'ignored', reason = $2, last_attempt_at = NOW()
			 WHERE id = $1 AND status = 'pending'`, depositTxID, ignoreReason); err != nil {
			return order, 0, 0, 0, false, fmt.Errorf("mark unmatched shared deposit ignored: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return order, 0, 0, 0, false, err
		}
		if m.onUnmatched != nil {
			m.onUnmatched(ctx, t, ignoreReason)
		}
		return order, 0, 0, 0, true, nil
	}
	effectiveRequired = max(order.requiredConfirmations, requiredConf)
	if order.status == SharedOrderStatusPaid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE deposit_transactions
			   SET status = 'credited', provisional = FALSE, confirmations = $2,
			       credited_at = COALESCE(credited_at, CURRENT_TIMESTAMP)
			 WHERE id = $1 AND status = 'pending'`, depositTxID, effectiveRequired); err != nil {
			return order, 0, 0, 0, false, err
		}
		return order, 0, 0, 0, true, tx.Commit()
	}

	// Enforce the order's frozen confirmation floor even if chain confirmations
	// were lowered after order creation (or when the outer gate skipped RPC verification).
	if effectiveRequired > verifiedConf &&
		(effectiveRequired > requiredConf || m.finalityCheck != nil || m.cfg.Confirmations[t.Chain] < effectiveRequired || !m.cfg.SharedAddressEnabled() || m.svc.livePool(t.Chain) != nil) {
		return order, 0, 0, effectiveRequired, false, nil
	}

	// Keep 'expired' status intact during bind to avoid colliding with uq_crypto_shared_orders_active_slot.
	if _, err := tx.ExecContext(ctx, `
		UPDATE crypto_shared_orders
		   SET status = CASE WHEN status = 'pending' THEN 'confirming' ELSE status END,
		       tx_hash = $2, log_index = $3, from_address = $4,
		       block_number = $5, block_hash = $6, block_timestamp = $7,
		       confirmations = $8,
		       required_confirmations = CASE WHEN $8 > required_confirmations THEN $8 ELSE required_confirmations END,
		       deposit_tx_id = $9, updated_at = NOW()
		 WHERE id = $1 AND status <> 'paid'`,
		order.id, txHash, t.LogIndex, from, t.BlockNumber, t.BlockHash, blockTS, effectiveRequired, depositTxID); err != nil {
		return order, 0, 0, 0, false, fmt.Errorf("bind matched shared order %d: %w", order.id, err)
	}
	if err := tx.Commit(); err != nil {
		return order, 0, 0, 0, false, fmt.Errorf("commit shared order match claim: %w", err)
	}
	return order, depositTxID, effectiveRequired, 0, false, nil
}

func findOrderForFinalizedTransferTx(
	ctx context.Context, tx *sql.Tx, chain, to, token string, rawAmount *big.Int, txHash string, logIndex int, blockTS time.Time,
) (sharedOrderSettlementRow, bool, error) {
	// 1a. Lookup any order already bound to (chain, tx_hash, log_index) FIRST without
	// filtering recipient/token/amount in SQL. If a bound row exists with mismatched
	// fields, fail explicitly instead of falling through to another unbound order
	// and colliding with uq_crypto_shared_orders_tx_log.
	bound, err := scanSettlementRow(tx.QueryRowContext(ctx, `
		SELECT `+sharedOrderSettlementColumns+` FROM crypto_shared_orders
		 WHERE chain = $1 AND lower(tx_hash) = lower($2) AND log_index = $3
		   AND tx_hash <> '' AND log_index >= 0 FOR UPDATE`,
		chain, txHash, logIndex))
	if err == nil {
		wantRaw, ok := new(big.Int).SetString(strings.TrimSpace(bound.payableRawUnits), 10)
		if !ok ||
			!strings.EqualFold(strings.TrimSpace(bound.receiveAddress), strings.TrimSpace(to)) ||
			!strings.EqualFold(strings.TrimSpace(bound.tokenContract), strings.TrimSpace(token)) ||
			wantRaw.Cmp(rawAmount) != 0 {
			return sharedOrderSettlementRow{}, false, fmt.Errorf(
				"%w: order %d", errSharedBoundTxMismatch, bound.id)
		}
		return bound, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sharedOrderSettlementRow{}, false, fmt.Errorf("lookup bound shared order: %w", err)
	}

	// 1b. Reincluded same tx_hash at a new log_index on a confirming order (defense-in-depth for H1).
	reincluded, err := scanSettlementRow(tx.QueryRowContext(ctx, `
		SELECT `+sharedOrderSettlementColumns+` FROM crypto_shared_orders
		 WHERE chain = $1 AND lower(tx_hash) = lower($2)
		   AND lower(receive_address) = lower($3) AND lower(token_contract) = lower($4)
		   AND payable_raw_units = $5::numeric AND status = 'confirming'
		   AND NOT EXISTS (
		       SELECT 1 FROM crypto_shared_orders e
		        WHERE e.chain = $1 AND lower(e.tx_hash) = lower($2) AND e.log_index = $6
		   )
		 ORDER BY id ASC LIMIT 1 FOR UPDATE`,
		chain, txHash, to, token, rawAmount.String(), logIndex))
	if err == nil {
		return reincluded, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sharedOrderSettlementRow{}, false, fmt.Errorf("lookup reincluded shared order: %w", err)
	}

	// 2. Eligible unbound order with block_ts inside [date_trunc('second', created_at), expires_at].
	matched, err := scanSettlementRow(tx.QueryRowContext(ctx, `
		SELECT `+sharedOrderSettlementColumns+` FROM crypto_shared_orders
		 WHERE chain = $1 AND lower(receive_address) = lower($2) AND lower(token_contract) = lower($3)
		   AND payable_raw_units = $4::numeric
		   AND status IN ('pending', 'confirming', 'expired') AND tx_hash = ''
		   AND $5 >= date_trunc('second', created_at) AND $5 <= expires_at
		 ORDER BY CASE status WHEN 'confirming' THEN 0 WHEN 'pending' THEN 1 ELSE 2 END, id ASC
		 LIMIT 1 FOR UPDATE`,
		chain, to, token, rawAmount.String(), blockTS))
	if errors.Is(err, sql.ErrNoRows) {
		return sharedOrderSettlementRow{}, false, nil
	}
	if err != nil {
		return sharedOrderSettlementRow{}, false, fmt.Errorf("match shared order: %w", err)
	}
	return matched, true, nil
}

func classifyUnmatchedSharedTransferTx(ctx context.Context, tx *sql.Tx, chain, to, token string, rawAmount *big.Int, blockTS time.Time) string {
	var recentStatus string
	err := tx.QueryRowContext(ctx, `
		SELECT status FROM crypto_shared_orders
		 WHERE chain = $1 AND lower(receive_address) = lower($2) AND lower(token_contract) = lower($3)
		   AND payable_raw_units = $4::numeric AND status IN ('expired', 'cancelled')
		   AND $5 >= date_trunc('second', created_at)
		 ORDER BY id DESC LIMIT 1`, chain, to, token, rawAmount.String(), blockTS).Scan(&recentStatus)
	if err == nil {
		if recentStatus == SharedOrderStatusCancelled {
			return SharedDepositReasonCancelled
		}
		if recentStatus == SharedOrderStatusExpired {
			return SharedDepositReasonExpiredLate
		}
	}
	return SharedDepositReasonUnmatched
}

// compositeDepositHandler dispatches shared-address transfers to SharedOrderMatcher
// while keeping HD deposits on the existing Ledger path completely untouched.
type compositeDepositHandler struct {
	svc    *Service
	cfg    CryptoConfig
	hd     *ledger.Ledger
	shared *SharedOrderMatcher
	hdOn   bool
}

func newCompositeDepositHandler(svc *Service, cfg CryptoConfig, hd *ledger.Ledger, shared *SharedOrderMatcher, hdEnabled bool) *compositeDepositHandler {
	return &compositeDepositHandler{svc: svc, cfg: cfg, hd: hd, shared: shared, hdOn: hdEnabled}
}

func (h *compositeDepositHandler) isSharedTransfer(ctx context.Context, chain, to string) (bool, error) {
	if h == nil || h.shared == nil || h.svc == nil {
		return false, nil
	}
	state, err := h.svc.sharedChainState(ctx, h.cfg, chain)
	if err != nil {
		return false, err
	}
	_, ok := state.addrs[strings.ToLower(strings.TrimSpace(to))]
	return ok, nil
}

func (h *compositeDepositHandler) TracksSharedTransfer(ctx context.Context, chain, to string) bool {
	ok, err := h.isSharedTransfer(ctx, chain, to)
	return err == nil && ok
}

func (h *compositeDepositHandler) ShouldObserveSharedHead(ctx context.Context, chain string) bool {
	if h == nil || h.shared == nil || h.svc == nil {
		return false
	}
	state, err := h.svc.sharedChainState(ctx, h.cfg, chain)
	return err != nil || state.activeCount > 0
}

func (h *compositeDepositHandler) SharedRequiredConfirmations(chain string) uint64 {
	if h == nil {
		return 0
	}
	return uint64(requiredSharedConfirmations(chain, h.cfg))
}

func (h *compositeDepositHandler) Process(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	if isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To); err != nil || isShared {
		if err != nil {
			return false, err
		}
		return h.shared.Process(ctx, t, decimals)
	}
	if h.hdOn && h.hd != nil {
		return h.hd.Process(ctx, t, decimals)
	}
	return false, nil
}

func (h *compositeDepositHandler) ProcessPending(ctx context.Context, t scanner.Transfer, decimals int) error {
	if isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To); err != nil || isShared {
		if err != nil {
			return err
		}
		return h.shared.ProcessPending(ctx, t, decimals)
	}
	if h.hdOn && h.hd != nil {
		return h.hd.ProcessPending(ctx, t, decimals)
	}
	return nil
}

// ProcessProvisional NEVER issues provisional balance credits for shared-address transfers.
func (h *compositeDepositHandler) ProcessProvisional(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	if isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To); err != nil || isShared {
		if err != nil {
			return false, err
		}
		return false, h.shared.ProcessPending(ctx, t, decimals)
	}
	if h.hdOn && h.hd != nil {
		return h.hd.ProcessProvisional(ctx, t, decimals)
	}
	return false, nil
}

// HasRecordedTransfer reports whether a shared transfer is already durably handled.
// Uncredited, unlinked missing-receipt/non-canonical reverts and credited rows whose
// linked shared order is still unpaid return false so discovery/replay can recover them.
func (m *SharedOrderMatcher) HasRecordedTransfer(ctx context.Context, transfer scanner.Transfer, decimals int) (bool, error) {
	expected, amountOK := rawUnitsToDecimal(transfer.Amount, decimals)
	if m == nil || m.db == nil || !amountOK || transfer.BlockHash == "" {
		return false, nil
	}
	var from, to, token, amount, blockHash, status, reason string
	var block uint64
	var orderID sql.NullInt64
	var creditedAt sql.NullTime
	var hasUnpaidSharedOrder bool
	err := m.db.QueryRowContext(ctx, `
		SELECT d.from_address, d.to_address, d.token, d.amount, d.block_number, d.block_hash,
		       d.status, COALESCE(d.reason, ''), d.order_id, d.credited_at,
		       EXISTS (
		           SELECT 1 FROM crypto_shared_orders o
		            WHERE o.chain = d.chain AND lower(o.tx_hash) = lower(d.tx_hash) AND o.log_index = d.log_index
		              AND o.tx_hash <> '' AND o.log_index >= 0
		              AND o.status <> 'paid'
		       )
		  FROM deposit_transactions d
		 WHERE d.chain = $1 AND d.tx_hash = $2 AND d.log_index = $3`,
		transfer.Chain, strings.ToLower(transfer.TxHash), transfer.LogIndex).
		Scan(&from, &to, &token, &amount, &block, &blockHash, &status, &reason, &orderID, &creditedAt, &hasUnpaidSharedOrder)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read recorded shared transfer identity: %w", err)
	}
	if status == "reverted" && isReopenableSharedRevertReason(reason) && !orderID.Valid && !creditedAt.Valid {
		return false, nil
	}
	if (status == "pending" || (status == "credited" && hasUnpaidSharedOrder)) && orderID.Valid {
		return false, nil
	}
	value, err := decimal.NewFromString(amount)
	if err != nil {
		return false, fmt.Errorf("invalid recorded shared transfer amount")
	}
	known := status == "pending" || status == "credited" || status == "ignored" ||
		status == "reverted" || status == "dead_letter"
	return known && block == transfer.BlockNumber && strings.EqualFold(blockHash, transfer.BlockHash) &&
		strings.EqualFold(from, transfer.From) && strings.EqualFold(to, transfer.To) && strings.EqualFold(token, transfer.Token) &&
		value.Equal(expected), nil
}

func (h *compositeDepositHandler) HasRecordedTransfer(ctx context.Context, t scanner.Transfer, decimals int) (bool, error) {
	if isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To); err != nil || isShared {
		if err != nil {
			return false, err
		}
		return h.shared.HasRecordedTransfer(ctx, t, decimals)
	}
	if h.hd != nil {
		return h.hd.HasRecordedTransfer(ctx, t, decimals)
	}
	return false, nil
}

func (h *compositeDepositHandler) ObserveVerifiedUnconfirmed(ctx context.Context, t scanner.Transfer, decimals int, confirmations, required uint64) error {
	if isShared, err := h.isSharedTransfer(ctx, t.Chain, t.To); err != nil || !isShared {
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

func (h *compositeDepositHandler) OnPendingReincluded(ctx context.Context, chain, txHash string, oldLogIndex, newLogIndex int, blockNumber uint64, blockHash string, blockTS time.Time) error {
	if h == nil || h.shared == nil {
		return nil
	}
	return h.shared.OnPendingReincluded(ctx, chain, txHash, oldLogIndex, newLogIndex, blockNumber, blockHash, blockTS)
}
