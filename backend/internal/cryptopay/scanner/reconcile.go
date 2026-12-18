package scanner

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/lib/pq"
)

const missingReceiptPrefix = "reorg_missing_receipt:"
const missingReceiptThreshold = 3
const pendingSharedMissingReceiptThreshold = 6
const reconcileRPCBudget = 2 * time.Second
const reconcilePersistenceReserve = 500 * time.Millisecond

// reconcileConcurrency bounds concurrent receipt/finality workers within one
// reconcile pass (4~8 workers). Shared reconcileBatchCache deduplicates chain
// head / finality tags / canonical block headers across workers.
var reconcileConcurrency = 6

// reconcileRPCErrorBackoffBase / Max pace pending retries ONLY when RPC
// verification errors occur; healthy confirmations stay at the fast 2s/6s SQL cadence.
var (
	reconcileRPCErrorBackoffBase = 5 * time.Second
	reconcileRPCErrorBackoffMax  = 60 * time.Second
)

const maxReconcileBackoffEntries = 2048

// A pending observation whose chain or token left the configuration can never
// be verified again: no pool would answer for it and no decimals would make its
// amount meaningful. Rotating its attempt clock forever hides a real deposit
// from operators, so it is moved once to the terminal dead_letter status with a
// durable reason instead of being silently re-queued.
const (
	deadLetterChainRemoved = "dead_letter:chain_no_longer_configured"
	deadLetterTokenRemoved = "dead_letter:token_no_longer_watched"
)

type depositObservation struct {
	chain, txHash, from, to, token, amount, blockHash string
	logIndex                                          int
	blockNumber                                       uint64
	reason, status                                    string
	// provisional marks a credited row that is still inside the 0-confirmation
	// risk window: it is finalized once finality is reached and clawed back if
	// the chain invalidates it.
	provisional bool
	// hasOrderID marks a row already linked to a payment_order (order_id IS NOT NULL).
	// A pending row with a linked order may already have committed balance fulfillment
	// while awaiting finalization, so missing receipts must never revert or detach it.
	hasOrderID bool
}

// Close the result set before RPC/UPDATE work, including with a one-connection
// pool. Rotation uses the persisted check clock and survives restarts.
func readObservations(rows *sql.Rows, status string) ([]depositObservation, error) {
	var out []depositObservation
	for rows.Next() {
		p := depositObservation{status: status}
		if err := rows.Scan(&p.chain, &p.txHash, &p.logIndex, &p.from, &p.to, &p.token,
			&p.amount, &p.blockNumber, &p.blockHash, &p.reason, &p.provisional, &p.hasOrderID); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, nil
}

func (w *Worker) creditedRecheckWindowExpr() string {
	minutes := 60
	if w != nil {
		w.replayMu.Lock()
		configured := w.creditedRecheckWindowMinutes
		w.replayMu.Unlock()
		if configured > 0 {
			minutes = configured
		}
	}
	if minutes == 60 {
		return "INTERVAL '1 hour'"
	}
	return fmt.Sprintf("INTERVAL '%d minutes'", minutes)
}

func (w *Worker) creditedRecheckIntervalClause() string {
	if w == nil {
		return ""
	}
	w.replayMu.Lock()
	credited := w.creditedRecheckInterval
	provisional := w.provisionalRecheckInterval
	w.replayMu.Unlock()
	creditedSec := int(credited / time.Second)
	provisionalSec := int(provisional / time.Second)
	switch {
	case creditedSec <= 0 && provisionalSec <= 0:
		return ""
	case creditedSec > 0 && provisionalSec > 0:
		return fmt.Sprintf(`
		   AND (d.last_attempt_at IS NULL OR d.last_attempt_at < NOW() -
		       CASE
		           WHEN d.provisional OR COALESCE(d.reason, '') LIKE 'reorg_missing_receipt:%%' THEN INTERVAL '%d seconds'
		           ELSE INTERVAL '%d seconds'
		       END)`, provisionalSec, creditedSec)
	case creditedSec > 0:
		return fmt.Sprintf(`
		   AND (d.provisional OR COALESCE(d.reason, '') LIKE 'reorg_missing_receipt:%%'
		        OR d.last_attempt_at IS NULL OR d.last_attempt_at < NOW() - INTERVAL '%d seconds')`, creditedSec)
	default:
		return fmt.Sprintf(`
		   AND (NOT (d.provisional OR COALESCE(d.reason, '') LIKE 'reorg_missing_receipt:%%')
		        OR d.last_attempt_at IS NULL OR d.last_attempt_at < NOW() - INTERVAL '%d seconds')`, provisionalSec)
	}
}

// recheckCredited rotates through the risk window instead of selecting the
// latest 200 forever. Suspected missing receipts stay eligible past the window
// until resolved. The window starts at order completion, since pending can
// last longer than an hour. Legacy rows fall back to observation creation;
// last_attempt_at only rotates the queue and never renews the window.
// These updates never change balances or fulfillment orders.
func (w *Worker) recheckCredited(ctx context.Context, scope ...string) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	filter := ""
	var args []any
	if len(scope) > 0 {
		filter = " AND d.chain = ANY($1)"
		args = append(args, pq.Array(scope))
	}
	windowExpr := w.creditedRecheckWindowExpr()
	intervalClause := w.creditedRecheckIntervalClause()
	rows, err := w.db.QueryContext(ctx, `
		SELECT d.chain, d.tx_hash, d.log_index, d.from_address, d.to_address, d.token,
		       d.amount::text, d.block_number, d.block_hash, d.reason, d.provisional,
		       (d.order_id IS NOT NULL)
		  FROM deposit_transactions d
		  LEFT JOIN payment_orders o ON o.id = d.order_id
		 WHERE d.status = 'credited'
		   AND d.chain <> 'solana'
		   AND (COALESCE(o.completed_at, d.created_at) > NOW() - `+windowExpr+`
		        OR d.reason LIKE 'reorg_missing_receipt:%'
		        OR d.provisional)`+intervalClause+filter+`
		 ORDER BY COALESCE(d.last_attempt_at, d.created_at), d.id
		 LIMIT 200`, args...)
	if err != nil {
		return err
	}
	observations, err := readObservations(rows, "credited")
	if err != nil {
		return err
	}
	return w.reconcile(ctx, observations)
}

// retryPending uses the same receipt, canonical-log and finality checks as
// live scanning. Each attempted row rotates even if its RPC remains broken.
func (w *Worker) retryPending(ctx context.Context, scope ...string) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	var clauses []string
	var args []any
	if len(scope) > 0 {
		args = append(args, pq.Array(scope))
		clauses = append(clauses, fmt.Sprintf(" AND chain = ANY($%d)", len(args)))
	}
	now := w.now()
	// Fairness guard (M3): exclude RPC-backed-off chains and individual backed-off
	// observations from the LIMIT 50 page so a failing chain's pending rows can
	// never monopolize the first 50 slots and starve healthy chains.
	if downChains := w.activeBackedOffChains(now); len(downChains) > 0 {
		args = append(args, pq.Array(downChains))
		clauses = append(clauses, fmt.Sprintf(" AND NOT (chain = ANY($%d))", len(args)))
	}
	if backedOffKeys := w.activeBackedOffKeys(now); len(backedOffKeys) > 0 {
		args = append(args, pq.Array(backedOffKeys))
		clauses = append(clauses, fmt.Sprintf(" AND NOT ((chain || '|' || lower(tx_hash) || '|' || log_index::text) = ANY($%d))", len(args)))
	}
	filter := strings.Join(clauses, "")
	rows, err := w.db.QueryContext(ctx, `
		SELECT chain, tx_hash, log_index, from_address, to_address, token,
		       amount::text, block_number, block_hash, reason, provisional,
		       (order_id IS NOT NULL)
		  FROM deposit_transactions
		 WHERE status = 'pending'
		   AND chain <> 'solana'
		   AND (last_attempt_at IS NULL OR last_attempt_at < NOW() -
		       CASE
		           WHEN chain IN ('bsc', 'polygon', 'plasma', 'arbitrum', 'base', 'xlayer') THEN INTERVAL '2 seconds'
		           WHEN chain = 'ethereum' THEN INTERVAL '6 seconds'
		           ELSE INTERVAL '15 seconds'
		       END)`+filter+`
		 ORDER BY COALESCE(last_attempt_at, created_at), id
		 LIMIT 50`, args...)
	if err != nil {
		return err
	}
	observations, err := readObservations(rows, "pending")
	if err != nil {
		return err
	}
	return w.reconcile(ctx, observations)
}

func (w *Worker) chainConfig(chain string) (ChainConfig, bool) {
	for _, c := range w.chains {
		if c.Chain == chain {
			return c, true
		}
	}
	return ChainConfig{}, false
}

func findReincludedTransfer(receipt *ReceiptCheck, observation depositObservation, decimals int) (Transfer, error) {
	if receipt == nil || receipt.Status != 1 || len(receipt.Logs) == 0 {
		return Transfer{}, ErrTransferMismatch
	}
	want, err := observation.transfer(decimals)
	if err != nil {
		return Transfer{}, err
	}
	var match *Transfer
	for _, log := range receipt.Logs {
		if log.Removed || len(log.Topics) != 3 || !strings.EqualFold(log.Address, want.Token) ||
			!strings.EqualFold(log.Topics[0], transferTopic) || !validHex(log.Topics[1], 32) || !validHex(log.Topics[2], 32) ||
			!strings.EqualFold(log.Topics[1], padTopic(want.From)) || !strings.EqualFold(log.Topics[2], padTopic(want.To)) || !validHex(log.Data, 32) {
			continue
		}
		amount, ok := new(big.Int).SetString(log.Data[2:], 16)
		if !ok || amount.Cmp(want.Amount) != 0 {
			continue
		}
		index, indexErr := hexQuantity(log.LogIndex)
		block, blockErr := hexQuantity(log.BlockNumber)
		if indexErr != nil || blockErr != nil || block != receipt.BlockNumber ||
			!strings.EqualFold(log.BlockHash, receipt.BlockHash) || !strings.EqualFold(log.TxHash, receipt.TxHash) {
			continue
		}
		candidate := Transfer{Chain: observation.chain, TxHash: strings.ToLower(receipt.TxHash), LogIndex: int(index),
			From: want.From, To: want.To, Token: want.Token, Amount: new(big.Int).Set(want.Amount),
			BlockNumber: receipt.BlockNumber, BlockHash: receipt.BlockHash}
		if match != nil {
			return Transfer{}, ErrTransferMismatch
		}
		match = &candidate
	}
	if match == nil {
		return Transfer{}, ErrTransferMismatch
	}
	return *match, nil
}

func (w *Worker) updateReincludedObservation(ctx context.Context, old depositObservation, transfer Transfer, beforeMove func() error) (bool, error) {
	if old.logIndex == transfer.LogIndex {
		// Same (chain, tx_hash, log_index) preserves the deterministic payment_order
		// identity (out_trade_no), so a still-pending row may safely refresh its
		// canonical block metadata even when order_id is already linked. CAS on
		// (block_number, block_hash) prevents a stale scan from overwriting a newer
		// concurrent manual-confirm update.
		result, err := w.db.ExecContext(ctx, `UPDATE deposit_transactions SET block_number = $1, block_hash = $2, last_attempt_at = NOW() WHERE chain = $3 AND tx_hash = $4 AND log_index = $5 AND status = 'pending' AND reason = $6 AND block_number = $7 AND block_hash = $8`,
			transfer.BlockNumber, transfer.BlockHash, old.chain, old.txHash, old.logIndex, old.reason, old.blockNumber, old.blockHash)
		if err != nil {
			return false, fmt.Errorf("refresh pending observation at reincluded log: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil || affected <= 0 {
			return false, err
		}
		if beforeMove != nil {
			if err := beforeMove(); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	// Refuse to relocate an unlinked pending deposit when a PAID order for
	// its old deterministic identity already exists. Retrying that order via
	// the generic payment endpoint could otherwise mint the amount twice.
	oldTradeNo := depositOrderNo(old.chain, old.txHash, old.logIndex)
	var oldOrderExists bool
	if err := w.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM payment_orders WHERE out_trade_no = $1)`, oldTradeNo).Scan(&oldOrderExists); err != nil {
		return false, fmt.Errorf("check prior order before moving pending log identity: %w", err)
	}
	if oldOrderExists {
		return false, fmt.Errorf("pending reinclusion has a prior deterministic order; manual reconciliation required")
	}
	if beforeMove != nil {
		if err := beforeMove(); err != nil {
			return false, err
		}
	}
	result, err := w.db.ExecContext(ctx, `UPDATE deposit_transactions SET log_index = $1, block_number = $2, block_hash = $3, last_attempt_at = NOW() WHERE chain = $4 AND tx_hash = $5 AND log_index = $6 AND status = 'pending' AND reason = $7 AND order_id IS NULL AND block_number = $8 AND block_hash = $9`,
		transfer.LogIndex, transfer.BlockNumber, transfer.BlockHash, old.chain, old.txHash, old.logIndex, old.reason, old.blockNumber, old.blockHash)
	if err != nil {
		return false, fmt.Errorf("move pending observation to reincluded log: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func depositOrderNo(chain, txHash string, logIndex int) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", chain, strings.ToLower(txHash), logIndex)))
	return "crypto-" + hex.EncodeToString(digest[:20])
}

func watchedDecimals(chain ChainConfig, token string) (int, bool) {
	watched := false
	for _, contract := range chain.Tokens {
		if strings.EqualFold(contract, token) {
			watched = true
			break
		}
	}
	if !watched {
		return 0, false
	}
	for contract, decimals := range chain.Decimals {
		if strings.EqualFold(contract, token) && decimals >= 0 && decimals <= 255 {
			return decimals, true
		}
	}
	return 0, false
}

// transferDecimals resolves the exponent of any observed transfer. The native
// coin is not in the token contract list (it has no contract), so it is
// answered from the chain's own native settings; a chain that does not scan
// native coin reports it unwatched instead of guessing 18.
func transferDecimals(chain ChainConfig, token string) (int, bool) {
	if strings.EqualFold(token, NativeToken) {
		if !chain.Native || chain.NativeDecimals <= 0 || chain.NativeDecimals > 255 {
			return 0, false
		}
		return chain.NativeDecimals, true
	}
	return watchedDecimals(chain, token)
}

func (p depositObservation) transfer(decimals int) (Transfer, error) {
	raw, err := decimalToRawUnits(p.amount, decimals)
	if err != nil {
		return Transfer{}, err
	}
	return Transfer{Chain: p.chain, TxHash: p.txHash, LogIndex: p.logIndex,
		From: p.from, To: p.to, Token: p.token, Amount: raw,
		Native:      strings.EqualFold(p.token, NativeToken),
		BlockNumber: p.blockNumber, BlockHash: p.blockHash}, nil
}

func reconcileBackoffKey(p depositObservation) string {
	return p.chain + "|" + strings.ToLower(p.txHash) + "|" + strconv.Itoa(p.logIndex)
}

func (w *Worker) inReconcileRPCBackoff(p depositObservation, now time.Time) bool {
	if w == nil || p.status != "pending" || reconcileRPCErrorBackoffBase <= 0 {
		return false
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if w.reconcileErrBackoff == nil {
		return false
	}
	entry := w.reconcileErrBackoff[reconcileBackoffKey(p)]
	return entry != nil && now.Before(entry.next)
}

func (w *Worker) noteReconcileRPCError(p depositObservation, now time.Time) {
	if w == nil || p.status != "pending" || reconcileRPCErrorBackoffBase <= 0 {
		return
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if w.reconcileErrBackoff == nil {
		w.reconcileErrBackoff = make(map[string]*reconcileBackoffEntry)
	}
	if len(w.reconcileErrBackoff) >= maxReconcileBackoffEntries {
		for k, v := range w.reconcileErrBackoff {
			if !now.Before(v.next) {
				delete(w.reconcileErrBackoff, k)
			}
		}
		if len(w.reconcileErrBackoff) >= maxReconcileBackoffEntries {
			w.reconcileErrBackoff = make(map[string]*reconcileBackoffEntry)
		}
	}
	key := reconcileBackoffKey(p)
	entry := w.reconcileErrBackoff[key]
	if entry == nil {
		entry = &reconcileBackoffEntry{}
		w.reconcileErrBackoff[key] = entry
	}
	entry.failures++
	delay := reconcileRPCErrorBackoffBase
	for i := 1; i < entry.failures && delay < reconcileRPCErrorBackoffMax; i++ {
		delay *= 2
	}
	if delay > reconcileRPCErrorBackoffMax {
		delay = reconcileRPCErrorBackoffMax
	}
	entry.next = now.Add(delay)
}

func (w *Worker) clearReconcileRPCError(p depositObservation) {
	if w == nil {
		return
	}
	w.replayMu.Lock()
	if w.reconcileErrBackoff != nil {
		delete(w.reconcileErrBackoff, reconcileBackoffKey(p))
	}
	if w.reconcileChainBackoff != nil {
		delete(w.reconcileChainBackoff, p.chain)
	}
	w.replayMu.Unlock()
}

func (w *Worker) noteReconcileChainRPCError(chain string, now time.Time) {
	if w == nil || chain == "" || reconcileRPCErrorBackoffBase <= 0 {
		return
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if w.reconcileChainBackoff == nil {
		w.reconcileChainBackoff = make(map[string]*reconcileBackoffEntry)
	}
	entry := w.reconcileChainBackoff[chain]
	if entry == nil {
		entry = &reconcileBackoffEntry{}
		w.reconcileChainBackoff[chain] = entry
	}
	entry.failures++
	delay := reconcileRPCErrorBackoffBase
	for i := 1; i < entry.failures && delay < reconcileRPCErrorBackoffMax; i++ {
		delay *= 2
	}
	if delay > reconcileRPCErrorBackoffMax {
		delay = reconcileRPCErrorBackoffMax
	}
	entry.next = now.Add(delay)
}

func (w *Worker) clearReconcileChainRPCError(chain string) {
	if w == nil || chain == "" {
		return
	}
	w.replayMu.Lock()
	if w.reconcileChainBackoff != nil {
		delete(w.reconcileChainBackoff, chain)
	}
	w.replayMu.Unlock()
}

func (w *Worker) activeBackedOffChains(now time.Time) []string {
	if w == nil {
		return nil
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if len(w.reconcileChainBackoff) == 0 {
		return nil
	}
	var out []string
	for ch, entry := range w.reconcileChainBackoff {
		if entry != nil && now.Before(entry.next) {
			out = append(out, ch)
		} else {
			delete(w.reconcileChainBackoff, ch)
		}
	}
	return out
}

func (w *Worker) activeBackedOffKeys(now time.Time) []string {
	if w == nil {
		return nil
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if len(w.reconcileErrBackoff) == 0 {
		return nil
	}
	var out []string
	for key, entry := range w.reconcileErrBackoff {
		if entry != nil && now.Before(entry.next) {
			out = append(out, key)
		} else {
			delete(w.reconcileErrBackoff, key)
		}
	}
	return out
}

type reconcilePoolCheck struct {
	pool *rpc.Pool
	err  error
}

func (w *Worker) reconcile(ctx context.Context, observations []depositObservation) error {
	if len(observations) == 0 {
		return nil
	}
	// A backlog of slow receipt/reorg checks must not monopolize the shared
	// reconcile lock and keep newly mined deposits waiting. Completed attempts
	// rotate durably; the remaining rows get the next bounded pass.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline() // The pass always has a ten-second cap.

	// Pre-resolve verifiedChainPool concurrently ONCE per unique configured chain
	// in this batch so concurrent workers never duplicate eth_chainId probes.
	uniqueChains := make([]string, 0, len(w.chains))
	seenChains := make(map[string]bool, len(w.chains))
	for _, p := range observations {
		if seenChains[p.chain] {
			continue
		}
		chain, configured := w.chainConfig(p.chain)
		_, watched := transferDecimals(chain, p.token)
		if !configured || !watched || w.pools[p.chain] == nil {
			continue
		}
		seenChains[p.chain] = true
		uniqueChains = append(uniqueChains, p.chain)
	}
	verified := make(map[string]reconcilePoolCheck, len(uniqueChains))
	if len(uniqueChains) == 1 {
		ch := uniqueChains[0]
		if time.Until(deadline) > reconcilePersistenceReserve {
			poolCtx, cancelPool := context.WithDeadline(ctx, deadline.Add(-reconcilePersistenceReserve))
			pool, err := verifiedChainPool(poolCtx, w.pools[ch], ch)
			cancelPool()
			if err != nil {
				w.noteReconcileChainRPCError(ch, w.now())
			} else {
				w.clearReconcileChainRPCError(ch)
			}
			verified[ch] = reconcilePoolCheck{pool: pool, err: err}
		}
	} else if len(uniqueChains) > 1 {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, ch := range uniqueChains {
			wg.Add(1)
			go func(chainName string) {
				defer wg.Done()
				if time.Until(deadline) <= reconcilePersistenceReserve {
					return
				}
				poolCtx, cancelPool := context.WithDeadline(ctx, deadline.Add(-reconcilePersistenceReserve))
				pool, err := verifiedChainPool(poolCtx, w.pools[chainName], chainName)
				cancelPool()
				if err != nil {
					w.noteReconcileChainRPCError(chainName, w.now())
				} else {
					w.clearReconcileChainRPCError(chainName)
				}
				mu.Lock()
				verified[chainName] = reconcilePoolCheck{pool: pool, err: err}
				mu.Unlock()
			}(ch)
		}
		wg.Wait()
	}

	batchCache := newReconcileBatchCache()
	rowErrs := make([]error, len(observations))
	workers := min(max(reconcileConcurrency, 1), len(observations))
	if workers <= 1 {
		for idx, p := range observations {
			if err := ctx.Err(); err != nil {
				rowErrs[idx] = err
				break
			}
			rowErrs[idx] = w.reconcileOne(ctx, deadline, p, verified, batchCache)
		}
	} else {
		jobs := make(chan int, len(observations))
		for i := range observations {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					if err := ctx.Err(); err != nil {
						rowErrs[idx] = err
						continue
					}
					rowErrs[idx] = w.reconcileOne(ctx, deadline, observations[idx], verified, batchCache)
				}
			}()
		}
		wg.Wait()
	}
	return errors.Join(rowErrs...)
}

func (w *Worker) reconcileOne(
	ctx context.Context,
	deadline time.Time,
	p depositObservation,
	verified map[string]reconcilePoolCheck,
	batchCache *reconcileBatchCache,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.inReconcileRPCBackoff(p, w.now()) {
		return nil
	}
	// Solana deposits are owned exclusively by SolanaWorker; the EVM reconciler
	// must never inspect or dead-letter them.
	if p.chain == solanaChainName {
		return nil
	}
	pool := w.pools[p.chain]
	chain, configured := w.chainConfig(p.chain)
	decimals, watched := transferDecimals(chain, p.token)
	if !configured || !watched {
		// Disabled chains/tokens can otherwise occupy the first page
		// forever and starve every configured chain behind them.
		if p.status == "pending" {
			reason := deadLetterTokenRemoved
			if !configured {
				reason = deadLetterChainRemoved
			}
			changed, err := w.deadLetterObservation(ctx, p, reason)
			if err != nil {
				return err
			}
			if changed {
				slog.Error("[cryptopay] pending deposit dead-lettered: chain or token no longer configured",
					"chain", p.chain, "tx", p.txHash, "log_index", p.logIndex, "reason", reason)
			}
			return nil
		}
		_, err := w.updateObservation(ctx, p, p.status, p.reason)
		return err
	}
	if pool == nil {
		slog.Warn("[cryptopay] deposit recheck skipped: no RPC pool", "chain", p.chain, "tx", p.txHash)
		_, err := w.updateObservation(ctx, p, p.status, p.reason)
		return err
	}
	// A slow receipt must leave time to persist this row's check clock.
	// Using the same expiring context for RPC and UPDATE otherwise leaves
	// the oldest row first forever, starving every pending row behind it.
	if time.Until(deadline) <= reconcilePersistenceReserve {
		return context.DeadlineExceeded
	}
	reason, status := p.reason, p.status
	progressBlock := p.blockNumber
	reincluded := false
	observedThisTick := false
	obs, hasObs := w.handler.(headConfirmingObserver)
	isShared := hasObs && obs.TracksSharedTransfer(ctx, p.chain, p.to)
	if strings.HasPrefix(reason, missingReceiptPrefix) {
		reason = ""
	}
	check, checked := verified[p.chain]
	if !checked || errors.Is(check.err, context.DeadlineExceeded) || errors.Is(check.err, context.Canceled) {
		poolCtx, cancelPool := context.WithDeadline(ctx, deadline.Add(-reconcilePersistenceReserve))
		check.pool, check.err = verifiedChainPool(poolCtx, pool, p.chain)
		cancelPool()
	}
	budget := min(reconcileRPCBudget, time.Until(deadline)-reconcilePersistenceReserve)
	rpcCtx, cancelObservation := context.WithTimeout(ctx, max(0, budget))
	pool, verifyErr := check.pool, check.err
	if verifyErr == nil {
		var (
			receipt    *ReceiptCheck
			receiptErr error
			blockTime  time.Time
			final      bool
			hasFinal   bool
		)
		effectiveConf := w.effectiveConfirmationsForTransfer(chain, isShared)
		if p.status == "pending" {
			// Batch receipt + canonical block + finality tag + head in 1 RTT!
			receipt, receiptErr, blockTime, final, verifyErr = batchVerifyTransferWithFinality(
				rpcCtx, pool, chain.Chain, p.txHash, p.blockNumber, effectiveConf, isShared, batchCache,
			)
			hasFinal = true
		} else {
			// Batch receipt + canonical block in 1 RTT for credited rows!
			receipt, receiptErr, blockTime, verifyErr = batchVerifyReceiptAndBlock(
				rpcCtx, pool, chain.Chain, p.txHash, p.blockNumber, isShared, batchCache,
			)
		}
		switch {
		case errors.Is(receiptErr, ErrReceiptNotFound):
			verifyErr = nil
			if p.status == "pending" && (!isShared || p.hasOrderID) {
				status, reason = "pending", ""
				break
			}
			threshold := missingReceiptThreshold
			if p.status == "pending" && isShared {
				threshold = pendingSharedMissingReceiptThreshold
			}
			count := 0
			if strings.HasPrefix(p.reason, missingReceiptPrefix) {
				count, _ = strconv.Atoi(strings.TrimPrefix(p.reason, missingReceiptPrefix))
			}
			count++
			if count >= threshold {
				status, reason = "reverted", "reorg_receipt_missing"
			} else {
				reason = missingReceiptPrefix + strconv.Itoa(count)
			}
		case receiptErr != nil && !errors.Is(receiptErr, ErrTransactionReverted):
			verifyErr = receiptErr
		default:
			if errors.Is(verifyErr, ErrNonCanonicalBlock) {
				status, reason, verifyErr = "reverted", "reorg_noncanonical_block", nil
			} else if verifyErr == nil && errors.Is(receiptErr, ErrTransactionReverted) {
				status, reason = "reverted", "reorg_receipt_reverted"
			} else if verifyErr == nil {
				transfer, err := p.transfer(decimals)
				verifyErr = err
				if verifyErr == nil {
					transfer.BlockTimestamp = blockTime
					if transfer.Native {
						verifyErr = verifyNativeTransfer(rpcCtx, pool, transfer, receipt)
					} else {
						verifyErr = verifyReceiptTransfer(transfer, receipt)
					}
				}
				if errors.Is(verifyErr, ErrTransferMismatch) {
					if p.status == "pending" && !transfer.Native {
						transfer, verifyErr = findReincludedTransfer(receipt, p, decimals)
						if errors.Is(verifyErr, ErrTransferMismatch) {
							status, reason, verifyErr = "reverted", "reorg_transfer_changed", nil
						} else if verifyErr == nil {
							transfer.BlockTimestamp = blockTime
							progressBlock = transfer.BlockNumber
							reincluded = true
						}
					} else {
						status, reason, verifyErr = "reverted", "reorg_transfer_changed", nil
					}
				}
				if verifyErr == nil && p.status == "credited" && p.provisional {
					canonicalEpoch := batchCache.reorgEpoch(chain.Chain)
					var finalErr error
					final, finalErr = transactionIsFinalForChainCached(rpcCtx, pool, chain.Chain, receipt.BlockNumber, chain.Confirmations, batchCache)
					if batchCache.reorgEpoch(chain.Chain) != canonicalEpoch {
						recheckErr := verifyCanonicalBlockCached(rpcCtx, pool, chain.Chain, receipt, batchCache)
						if errors.Is(recheckErr, ErrNonCanonicalBlock) {
							status, reason, final = "reverted", "reorg_noncanonical_block", false
						} else if recheckErr != nil {
							verifyErr, final = recheckErr, false
						}
					}
					if verifyErr == nil && status == "credited" && finalErr == nil && final {
						w.finalizeProvisional(ctx, chain, p)
					}
				}
				if verifyErr == nil && p.status == "pending" {
					if !hasFinal {
						canonicalEpoch := batchCache.reorgEpoch(chain.Chain)
						var err error
						final, err = transactionIsFinalForChainCached(rpcCtx, pool, chain.Chain, receipt.BlockNumber, effectiveConf, batchCache)
						verifyErr = err
						if verifyErr == nil && batchCache.reorgEpoch(chain.Chain) != canonicalEpoch {
							recheckTime, recheckErr := verifyCanonicalBlockCachedWithTime(rpcCtx, pool, chain.Chain, receipt, batchCache, isShared)
							if errors.Is(recheckErr, ErrNonCanonicalBlock) {
								status, reason, final = "reverted", "reorg_noncanonical_block", false
							} else if recheckErr != nil {
								verifyErr, final = recheckErr, false
							} else {
								transfer.BlockTimestamp = recheckTime
							}
						}
					}
					if verifyErr == nil && status == "pending" && final && !w.securityCovered(chain.Chain, transfer.BlockNumber) {
						if w.securityRange != nil && w.blockInRecordedSecurityGap(chain.Chain, transfer.BlockNumber) {
							if screenErr := w.securityRange(rpcCtx, chain.evmScanner(pool), pool, chain, transfer.BlockNumber, transfer.BlockNumber); screenErr == nil {
								w.markSecurityCovered(chain.Chain, transfer.BlockNumber, transfer.BlockNumber)
							} else {
								slog.Debug("[cryptopay] pending deposit single-block security screen deferred",
									"chain", chain.Chain, "tx", p.txHash, "block", transfer.BlockNumber, "cause", rpc.SafeError(screenErr))
							}
						}
					}
					if verifyErr == nil && status == "pending" && final && !w.securityCovered(chain.Chain, transfer.BlockNumber) {
						slog.Debug("[cryptopay] pending credit waits for security scan", "chain", chain.Chain, "tx", p.txHash, "block", transfer.BlockNumber)
						final = false
					}
					if verifyErr == nil && status == "pending" && final {
						cancelObservation()
						w.clearReconcileRPCError(p)
						var changed bool
						var err error
						if reincluded {
							var beforeMove func() error
							if hasObs {
								beforeMove = func() error {
									return obs.OnPendingReincluded(ctx, p.chain, p.txHash, p.logIndex, transfer.LogIndex, transfer.BlockNumber, transfer.BlockHash, transfer.BlockTimestamp)
								}
							}
							changed, err = w.updateReincludedObservation(ctx, p, transfer, beforeMove)
						} else {
							changed, err = w.updateObservation(ctx, p, status, reason)
						}
						if err != nil {
							return err
						}
						if !changed {
							return nil
						}
						if !reincluded && status != "pending" {
							return nil
						}
						processCtx := WithVerifiedFinality(ctx, chain.Chain, transfer.BlockNumber, transfer.BlockHash, effectiveConf)
						credited, err := w.handler.Process(processCtx, transfer, decimals)
						if err != nil {
							return err
						}
						if credited {
							w.markCreditedConfirmations(ctx, chain, transfer)
						}
						return nil
					}
					if verifyErr == nil && status == "pending" && !final && !reincluded && hasObs {
						var conf uint64
						if head, hasHead := w.passHead(p.chain); hasHead {
							conf = confirmationsAt(head, transfer.BlockNumber, effectiveConf)
						}
						if obsErr := obs.ObserveVerifiedUnconfirmed(ctx, transfer, decimals, conf, effectiveConf); obsErr != nil {
							slog.Warn("[cryptopay] confirming observation failed during reconcile",
								"chain", p.chain, "tx", p.txHash, "log_index", p.logIndex, "cause", rpc.SafeError(obsErr))
						} else {
							observedThisTick = true
						}
					}
					if verifyErr == nil && status == "pending" && !final && !reincluded && w.securityCovered(chain.Chain, transfer.BlockNumber) {
						cancelObservation()
						w.clearReconcileRPCError(p)
						credited, handled, creditErr := w.creditProvisional(ctx, chain, transfer, decimals)
						if creditErr != nil {
							return fmt.Errorf("provisional credit %s/%s/%d: %w", p.chain, p.txHash, p.logIndex, creditErr)
						}
						if credited {
							w.markCreditedConfirmations(ctx, chain, transfer)
							return nil
						}
						if handled {
							_ = handled
						}
					}
				}
			}
		}
	}
	if verifyErr == nil && p.status == "credited" && p.provisional && status == "reverted" && w.onProvisionalRevoke != nil {
		cancelObservation()
		revoked, revokeErr := w.onProvisionalRevoke(ctx, p.chain, p.txHash, p.logIndex, reason)
		if revokeErr != nil {
			return fmt.Errorf("revoke provisional %s/%s/%d: %w", p.chain, p.txHash, p.logIndex, revokeErr)
		}
		if revoked {
			return nil
		}
	}
	cancelObservation()
	var rowErrs []error
	if verifyErr != nil {
		w.noteReconcileRPCError(p, w.now())
		if strings.HasPrefix(p.reason, missingReceiptPrefix) {
			reason = missingReceiptPrefix + "0"
		}
		rowErrs = append(rowErrs, fmt.Errorf("recheck %s/%s/%d: %w", p.chain, p.txHash, p.logIndex, verifyErr))
	} else {
		w.clearReconcileRPCError(p)
	}
	changed, err := w.updateObservation(ctx, p, status, reason)
	if err != nil {
		return errors.Join(append(rowErrs, err)...)
	}
	if changed && status == "pending" && w.liveProgress {
		if head, ok := w.passHead(p.chain); ok {
			conf := confirmationsAt(head, progressBlock, chain.Confirmations)
			if err := w.updatePendingConfirmations(ctx, p.chain, p.txHash, p.logIndex, conf); err != nil {
				rowErrs = append(rowErrs, err)
			}
			if hasObs && !observedThisTick {
				effectiveConf := w.effectiveConfirmationsForTransfer(chain, isShared)
				sharedConf := confirmationsAt(head, progressBlock, effectiveConf)
				if err := obs.UpdateConfirmingProgress(ctx, p.chain, p.txHash, p.logIndex, sharedConf, effectiveConf); err != nil {
					rowErrs = append(rowErrs, err)
				}
			}
		}
	}
	if changed && p.status == "pending" && status == "reverted" && hasObs {
		if err := obs.OnPendingReverted(ctx, p.chain, p.txHash, p.logIndex, reason); err != nil {
			rowErrs = append(rowErrs, err)
		}
	}
	if changed && p.status == "credited" && status == "reverted" && w.onReorg != nil {
		w.onReorg(p.chain, p.txHash)
	}
	return errors.Join(rowErrs...)
}

func (w *Worker) updateObservation(ctx context.Context, p depositObservation, status, reason string) (bool, error) {
	if p.status == "pending" && status == "reverted" {
		// Only unlinked pending rows may transition to reverted. When order_id is
		// already linked, keep status='pending' intact while still advancing
		// last_attempt_at so the row rotates out of the 50-row retryPending head.
		result, err := w.db.ExecContext(ctx, `UPDATE deposit_transactions
		SET status = $1, reason = $2, last_attempt_at = NOW()
		WHERE chain = $3 AND tx_hash = $4 AND log_index = $5
		  AND status = $6 AND reason = $7 AND order_id IS NULL`,
			status, reason, p.chain, p.txHash, p.logIndex, p.status, p.reason)
		if err != nil {
			return false, fmt.Errorf("persist deposit recheck: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil || affected > 0 {
			return affected > 0, err
		}
		rotRes, rotErr := w.db.ExecContext(ctx, `UPDATE deposit_transactions
		SET last_attempt_at = NOW()
		WHERE chain = $1 AND tx_hash = $2 AND log_index = $3
		  AND status = 'pending' AND order_id IS NOT NULL`,
			p.chain, p.txHash, p.logIndex)
		if rotErr != nil {
			return false, fmt.Errorf("rotate linked pending deposit recheck: %w", rotErr)
		}
		if rotAffected, _ := rotRes.RowsAffected(); rotAffected > 0 {
			slog.Warn("[cryptopay] kept linked pending deposit and rotated retry clock",
				"chain", p.chain, "tx", p.txHash, "log_index", p.logIndex, "attempted_reason", reason)
		}
		return false, nil
	}
	result, err := w.db.ExecContext(ctx, `UPDATE deposit_transactions
		SET status = $1, reason = $2, last_attempt_at = NOW()
		WHERE chain = $3 AND tx_hash = $4 AND log_index = $5
		  AND status = $6 AND reason = $7`,
		status, reason, p.chain, p.txHash, p.logIndex, p.status, p.reason)
	if err != nil {
		return false, fmt.Errorf("persist deposit recheck: %w", err)
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

// deadLetterObservation concludes a pending observation that can no longer be
// verified. The compare-and-set matches updateObservation, so a concurrent
// credit or a newly re-added chain keeps its row and exactly one pass records
// the terminal transition.
func (w *Worker) deadLetterObservation(ctx context.Context, p depositObservation, reason string) (bool, error) {
	result, err := w.db.ExecContext(ctx, `UPDATE deposit_transactions
		SET status = 'dead_letter', reason = $1, last_attempt_at = NOW()
		WHERE chain = $2 AND tx_hash = $3 AND log_index = $4
		  AND status = 'pending' AND reason = $5`,
		reason, p.chain, p.txHash, p.logIndex, p.reason)
	if err != nil {
		return false, fmt.Errorf("dead-letter deposit observation: %w", err)
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}
