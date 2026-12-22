package sweeper

import (
	"context"
	"database/sql"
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
	"github.com/ethereum/go-ethereum/common"
)

const defaultMaxInFlightGasPerChain = 4

// GasSequencer coordinates per-chain gas payer nonces and in-flight gas
// top-ups across both the deposit-triggered AutoGasDispatcher (R2) and the
// concurrent multi-worker sweep Executor (R3).
type GasSequencer struct {
	maxInFlight int
	mu          sync.Mutex
	chains      map[string]*chainGasSequencer
}

type chainGasSequencer struct {
	mu        sync.Mutex
	hasLast   bool
	lastNonce uint64
}

// NewGasSequencer creates a per-chain gas payer nonce sequencer allowing up to
// maxInFlight unconfirmed gas top-ups per chain (default 4).
func NewGasSequencer(maxInFlight int) *GasSequencer {
	if maxInFlight <= 0 {
		maxInFlight = defaultMaxInFlightGasPerChain
	}
	return &GasSequencer{
		maxInFlight: maxInFlight,
		chains:      make(map[string]*chainGasSequencer),
	}
}

func (g *GasSequencer) chain(name string) *chainGasSequencer {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.chains == nil {
		g.chains = make(map[string]*chainGasSequencer)
	}
	c := g.chains[name]
	if c == nil {
		c = &chainGasSequencer{}
		g.chains[name] = c
	}
	return c
}

// RollbackNonce rolls back or clears the in-memory lastNonce watermark for
// chain under its chain lock when an unbroadcast gas nonce is released on the
// free-nonce path. Only rolls back when lastNonce == releasedNonce so an
// already-broadcast higher nonce is never wiped. When confirmed == 0, hasLast
// is cleared instead of subtracting 1 (avoiding uint64 underflow to MaxUint64).
func (g *GasSequencer) RollbackNonce(chain string, releasedNonce, confirmed uint64) {
	if g == nil {
		return
	}
	chainSeq := g.chain(chain)
	chainSeq.mu.Lock()
	defer chainSeq.mu.Unlock()
	rollbackGasNonceLocked(chainSeq, releasedNonce, confirmed)
}

// ReleaseAndRollbackNonce holds chain's lock across releaseFn (durable DB
// release) and the conditional in-memory lastNonce rollback so concurrent
// workers on the same chain cannot race between DB update and rollback. Lock
// order (chain lock -> DB save) matches prepareAndBroadcastGasSequenced.
// Degrades cleanly to calling releaseFn directly when g is nil.
func (g *GasSequencer) ReleaseAndRollbackNonce(chain string, releasedNonce, confirmed uint64, releaseFn func() error) error {
	if g == nil {
		return releaseFn()
	}
	chainSeq := g.chain(chain)
	chainSeq.mu.Lock()
	defer chainSeq.mu.Unlock()
	if err := releaseFn(); err != nil {
		return err
	}
	rollbackGasNonceLocked(chainSeq, releasedNonce, confirmed)
	return nil
}

func rollbackGasNonceLocked(chainSeq *chainGasSequencer, releasedNonce, confirmed uint64) {
	if !chainSeq.hasLast || chainSeq.lastNonce != releasedNonce {
		return
	}
	if confirmed == 0 {
		chainSeq.hasLast = false
		chainSeq.lastNonce = 0
		return
	}
	target := confirmed - 1
	if target < chainSeq.lastNonce {
		chainSeq.lastNonce = target
	}
}

type gasInFlightRow struct {
	id     int64
	nonce  uint64
	hasN   bool
	cost   *big.Int
	errMsg string
}

func queryInFlightGasRows(ctx context.Context, db jobDB, chain string, excludeJobID int64, payer string) ([]gasInFlightRow, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, gas_nonce, gas_amount, gas_raw_tx, error
		FROM sweep_records
		WHERE chain=$1 AND id<>$2
		  AND status NOT IN ('swept','failed','manual_review')
		  AND gas_tx_hash<>'' AND NOT gas_confirmed
		  AND (gas_payer='' OR lower(gas_payer)=lower($3))`, chain, excludeJobID, payer)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []gasInFlightRow
	for rows.Next() {
		var r gasInFlightRow
		var nonceStr, amountStr, rawTx string
		if err := rows.Scan(&r.id, &nonceStr, &amountStr, &rawTx, &r.errMsg); err != nil {
			return nil, err
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(nonceStr), 10, 64); err == nil {
			r.nonce = n
			r.hasN = true
		}
		cost := new(big.Int)
		if amt, ok := new(big.Int).SetString(strings.TrimSpace(amountStr), 10); ok && amt.Sign() > 0 {
			cost.Add(cost, amt)
		}
		if feeCap, ok := feeCapOf(rawTx); ok && feeCap.Sign() > 0 {
			gasLimit := signedGasLimit(rawTx)
			cost.Add(cost, payerNativeTransferFeeForChainWithLimit(chain, feeCap, gasLimit))
		} else if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
			cost.Add(cost, l1)
		}
		r.cost = cost
		out = append(out, r)
	}
	return out, rows.Err()
}

func isGasPipelineBlocker(errMsg string) bool {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(errMsg), preFundGasPrefix))
	return trimmed != "" && trimmed != reasonAwaitingReceipt
}

// prepareAndBroadcastGasSequenced serializes gas signing, durable persistence,
// and broadcast per chain via GasSequencer so sequential nonces (N, N+1, ...)
// are persisted and broadcast in strict nonce order while allowing up to
// maxInFlight concurrent top-ups per chain.
func (e *Executor) prepareAndBroadcastGasSequenced(ctx context.Context, pool *rpc.Pool, j *sweepJob, amount, price *big.Int) error {
	if amount == nil || amount.Sign() <= 0 || price == nil || price.Sign() <= 0 {
		return errGasBudgetInsufficient
	}
	if e.wallet == nil {
		return fmt.Errorf("wallet is not initialized")
	}
	hot, err := e.wallet.HotAddresses(ctx)
	if err != nil {
		return atStep(StepSign, err)
	}
	if !common.IsHexAddress(hot.EVM) || isZeroAddress(hot.EVM) {
		return atStep(StepValidate, fmt.Errorf("wallet returned invalid gas payer"))
	}
	seq := e.gasSequencer
	if seq == nil {
		seq = NewGasSequencer(e.config.MaxInFlightGas)
	}
	maxInFlight := seq.maxInFlight
	if e.config.MaxInFlightGas > 0 {
		maxInFlight = e.config.MaxInFlightGas
	}
	if maxInFlight <= 0 {
		maxInFlight = defaultMaxInFlightGasPerChain
	}

	chainSeq := seq.chain(j.Chain)
	chainSeq.mu.Lock()
	defer chainSeq.mu.Unlock()

	inFlight, err := queryInFlightGasRows(ctx, e.queries(), j.Chain, j.ID, hot.EVM)
	if err != nil {
		return &persistenceError{err}
	}
	if len(inFlight) >= maxInFlight {
		return errGasPayerPending
	}
	reservedCost := new(big.Int)
	maxDBNonce := int64(-1)
	for _, row := range inFlight {
		if isGasPipelineBlocker(row.errMsg) {
			return errGasPayerPending
		}
		if row.cost != nil {
			reservedCost.Add(reservedCost, row.cost)
		}
		if row.hasN && int64(row.nonce) > maxDBNonce {
			maxDBNonce = int64(row.nonce)
		}
	}

	confirmed, err := pool.ConfirmedNonce(ctx, hot.EVM)
	if err != nil {
		return atStep(StepNonce, err)
	}
	pending, err := pool.Nonce(ctx, hot.EVM)
	if err != nil {
		return atStep(StepNonce, err)
	}
	nonce := pending
	if confirmed > nonce {
		nonce = confirmed
	}
	if maxDBNonce >= 0 && uint64(maxDBNonce)+1 > nonce {
		nonce = uint64(maxDBNonce) + 1
	}
	if chainSeq.hasLast && confirmed <= chainSeq.lastNonce && chainSeq.lastNonce+1 > nonce {
		nonce = chainSeq.lastNonce + 1
	}

	feeCap := gasFeeCapWithHeadroom(price)
	gasLimit := e.estimateGasTopUpLimit(ctx, pool, j.Chain, hot.EVM, j.Address, amount)
	balance, err := pool.Balance(ctx, hot.EVM)
	if err != nil {
		return atStep(StepBalanceRead, err)
	}
	thisCost := new(big.Int).Add(amount, payerNativeTransferFeeForChainWithLimit(j.Chain, feeCap, gasLimit))
	totalRequired := new(big.Int).Add(reservedCost, thisCost)
	if balance.Cmp(totalRequired) < 0 {
		slog.Warn("[cryptopay] gas wallet cannot cover the top-up",
			"job_id", j.ID, "chain", j.Chain,
			"shortfall_wei", new(big.Int).Sub(totalRequired, balance).String())
		return errGasPayerUnderfunded
	}

	idx := j.DerivationIndex
	raw, err := e.wallet.SignEVM(ctx, EVMSignRequest{
		Index: hot.Index, Kind: "gas", GasIndex: &idx,
		ChainID: ChainIDs[j.Chain], Token: "native", To: j.Address,
		Amount: amount.String(), Nonce: nonce,
		GasPrice: price.String(), GasFeeCap: feeCap.String(), GasLimit: gasLimit,
	})
	if err != nil {
		return atStep(StepSign, err)
	}
	hash, err := validateSigned(raw, j.Chain, hot.EVM, j.Address, "native", amount, nonce, gasLimit, price)
	if err != nil {
		return atStep(StepSign, err)
	}
	// Persist a blocking sentinel together with the signed bytes BEFORE sending
	// so that if RPC rejects AND the follow-up error write fails (or the process
	// crashes), later workers cannot allocate nonce N+1 ahead of an unaccepted
	// nonce N. Only RPC acceptance or on-chain reconciliation clears this state.
	j.GasPayer, j.GasAmount, j.GasNonce = hot.EVM, amount.String(), strconv.FormatUint(nonce, 10)
	j.GasRaw, j.GasHash, j.Status = raw, hash, "gas_pending"
	j.Error = j.decorateError(reasonGasBroadcastUnconfirmed)
	if err := e.saveJob(ctx, j); err != nil {
		return err
	}
	chainSeq.lastNonce = nonce
	chainSeq.hasLast = true

	// Broadcast in strict nonce order while holding chainSeq.mu so mempools
	// never observe nonce N+1 ahead of nonce N, then release immediately so
	// receipt waiting and sweeps proceed concurrently.
	returned, sendErr := e.broadcastSigned(ctx, pool, raw)
	if rpc.IsAlreadyKnown(sendErr) {
		returned, sendErr = hash, nil
	}
	if sendErr == nil && !strings.EqualFold(returned, hash) {
		sendErr = fmt.Errorf("broadcast returned a different transaction hash; outcome unknown")
	}
	if sendErr != nil {
		wrapped := atStep(StepBroadcast, sendErr)
		j.Error = j.decorateError(rpc.SafeError(wrapped))
		if saveErr := e.saveJob(ctx, j); saveErr != nil {
			return errors.Join(wrapped, saveErr)
		}
		return wrapped
	}
	// RPC accepted the transaction: clear the blocking sentinel so later nonces
	// may pipeline. If this clear fails, keep the durable row blocked so
	// reconciliation verifies it on-chain rather than allocating ahead of it.
	if j.isPreFundGas() {
		j.Error = preFundGasPrefix + reasonAwaitingReceipt
	} else {
		j.Error = ""
	}
	if saveErr := e.saveJob(ctx, j); saveErr != nil {
		return saveErr
	}
	j.gasJustBroadcast = true
	return nil
}

// ReconcilePendingGasTopUps observes on-chain receipts for pending gas top-ups
// independently of token sweeps (including when SweepAuto is false). Confirmed
// top-ups move to gas_confirmed (releasing gas-payer capacity), reverted ones
// move to manual_review, mined-but-unconfirmed rows clear the unconfirmed
// broadcast blocker, and unresolved transactions stay reserved. It signs and
// broadcasts nothing.
func (e *Executor) ReconcilePendingGasTopUps(ctx context.Context, chainFilter string) (int, error) {
	if e == nil || (e.db == nil && e.store == nil) {
		return 0, fmt.Errorf("sweep executor is not initialized")
	}
	if err := mode.CheckWritable(); err != nil {
		return 0, err
	}
	var (
		rows *sql.Rows
		err  error
	)
	chainFilter = strings.ToLower(strings.TrimSpace(chainFilter))
	if chainFilter != "" {
		rows, err = e.queries().QueryContext(ctx, `SELECT `+jobColumns+` FROM sweep_records
			WHERE chain=$1 AND job_version=1 AND status='gas_pending'
			  AND gas_tx_hash<>'' AND NOT gas_confirmed AND sweep_raw_tx=''
			ORDER BY id LIMIT 100`, chainFilter)
	} else {
		rows, err = e.queries().QueryContext(ctx, `SELECT `+jobColumns+` FROM sweep_records
			WHERE job_version=1 AND status='gas_pending'
			  AND gas_tx_hash<>'' AND NOT gas_confirmed AND sweep_raw_tx=''
			ORDER BY id LIMIT 100`)
	}
	if err != nil {
		return 0, err
	}
	var pending []*sweepJob
	for rows.Next() {
		j := &sweepJob{}
		var raw string
		if scanErr := rows.Scan(&j.ID, &j.Chain, &j.Address, &j.Destination, &j.Token, &raw,
			&j.Decimals, &j.DerivationIndex, &j.Status, &j.Error, &j.Version, &j.Revision,
			&j.Confirmations, &j.GasPayer, &j.GasAmount, &j.GasNonce, &j.GasRaw,
			&j.GasHash, &j.GasConfirmed, &j.SweepNonce, &j.SweepRaw, &j.SweepHash); scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		if v, ok := new(big.Int).SetString(raw, 10); ok && v.Sign() > 0 {
			j.RawAmount = v
		}
		j.preFundGas = strings.HasPrefix(strings.TrimSpace(j.Error), preFundGasPrefix)
		pending = append(pending, j)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	reconciled := 0
	bound := make(map[string]*rpc.Pool)
	broken := make(map[string]bool)
	var errs []error
	for _, j := range pending {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if j.GasRaw == "" || j.GasHash == "" || broken[j.Chain] {
			continue
		}
		required := e.config.Confirmations[j.Chain]
		if required < j.Confirmations {
			required = j.Confirmations
		}
		if required == 0 {
			continue
		}
		pool, ok := bound[j.Chain]
		if !ok {
			verified, vErr := e.verifiedPool(ctx, j.Chain)
			if vErr != nil {
				broken[j.Chain] = true
				errs = append(errs, vErr)
				continue
			}
			pool = verified
			bound[j.Chain] = pool
		}
		state, rErr := checkReceipt(ctx, pool, j.Chain, j.GasHash, required)
		if rErr != nil {
			continue
		}
		switch state {
		case receiptConfirmed:
			j.GasConfirmed = true
			j.Status = "gas_confirmed"
			if j.isPreFundGas() {
				j.Error = preFundGasPrefix + reasonPreFundedGasReady
			} else {
				j.Error = ""
			}
			if saveErr := e.saveJob(ctx, j); saveErr == nil {
				reconciled++
			}
		case receiptReverted:
			j.Status = "manual_review"
			j.Error = "confirmed gas top-up reverted; automatic replacement/funding refused"
			if saveErr := e.saveJob(ctx, j); saveErr == nil {
				reconciled++
			}
		case receiptWaiting:
			// Receipt is mined and awaiting confirmation depth: safe to clear
			// the pre-broadcast blocker so subsequent nonces can proceed.
			if strings.TrimPrefix(strings.TrimSpace(j.Error), preFundGasPrefix) == reasonGasBroadcastUnconfirmed {
				j.Error = j.decorateError(reasonAwaitingReceipt)
				if saveErr := e.saveJob(ctx, j); saveErr == nil {
					reconciled++
				}
			}
		}
	}
	return reconciled, errors.Join(errs...)
}

// DispatchGasTopUp creates (or skips if already reserved / funded) a
// sweep_records row and broadcasts a gas top-up using the shared per-chain
// GasSequencer without waiting for receipt confirmation. Used by the deposit
// auto-gas dispatcher (R2).
func (e *Executor) DispatchGasTopUp(ctx context.Context, entry PlanEntry) (bool, error) {
	if e == nil || e.db == nil {
		return false, fmt.Errorf("sweep executor is not initialized")
	}
	if _, _, err := e.validateEntry(entry); err != nil {
		return false, err
	}
	if e.isNativeSweep(entry.Chain, entry.Token) {
		return false, nil
	}
	if !common.IsHexAddress(e.config.HotWalletEVM) || isZeroAddress(e.config.HotWalletEVM) ||
		strings.EqualFold(e.config.HotWalletEVM, entry.Address) {
		return false, fmt.Errorf("sweep refused: invalid receiving address")
	}
	if e.config.Confirmations[entry.Chain] == 0 {
		return false, fmt.Errorf("sweep refused: confirmation depth is not configured for %s", entry.Chain)
	}
	var reserved bool
	if err := e.queries().QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM sweep_records WHERE chain=$1 AND lower(from_address)=lower($2) AND (`+reservedPredicate+`))`,
		entry.Chain, entry.Address).Scan(&reserved); err != nil {
		return false, &persistenceError{err}
	}
	if reserved {
		return false, nil
	}
	budgetCap := configuredGasBudget(e.config, entry.Chain)
	if budgetCap.Sign() <= 0 {
		return false, nil
	}
	if err := GasBudgetCoversGasFloor(e.config, entry.Chain); err != nil {
		return false, err
	}
	pool, err := e.verifiedPool(ctx, entry.Chain)
	if err != nil {
		return false, err
	}
	price, err := pool.GasPrice(ctx)
	if err != nil {
		return false, atStep(StepGasPrice, err)
	}
	gasLimit := e.estimateSweepGasLimit(ctx, pool, &sweepJob{PlanEntry: entry, Destination: e.config.HotWalletEVM})
	requiredBudget := sweepRequiredGasBudgetForChain(entry.Chain, price, gasLimit)
	if requiredBudget.Cmp(budgetCap) > 0 {
		return false, errGasQuoteExceedsBudget
	}
	native, err := pool.Balance(ctx, entry.Address)
	if err != nil {
		return false, atStep(StepBalanceRead, err)
	}
	if native.Cmp(requiredBudget) >= 0 {
		return false, nil
	}
	amount := e.gasTopUpAmount(entry.Chain, requiredBudget, native)
	if amount.Sign() <= 0 {
		return false, errGasBudgetInsufficient
	}
	job, err := e.createPreFundJob(ctx, entry)
	if err != nil {
		if errors.Is(err, errAddressReserved) {
			return false, nil
		}
		return false, err
	}
	if err := e.prepareAndBroadcastGasSequenced(ctx, pool, job, amount, price); err != nil {
		if errors.Is(err, ErrGasPayerPending) {
			if freed, recErr := e.ReconcilePendingGasTopUps(ctx, entry.Chain); recErr == nil && freed > 0 {
				err = e.prepareAndBroadcastGasSequenced(ctx, pool, job, amount, price)
			}
		}
		if err != nil {
			if job.Status == "planned" && job.GasRaw == "" && job.GasHash == "" &&
				job.SweepRaw == "" && job.SweepHash == "" {
				e.deleteEmptyPlannedJob(ctx, job.ID)
			}
			return false, err
		}
	}
	return true, nil
}

func (e *Executor) deleteEmptyPlannedJob(ctx context.Context, jobID int64) {
	if jobID <= 0 {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := e.queries().ExecContext(cleanupCtx,
		`DELETE FROM sweep_records WHERE id=$1 AND job_version=1 AND status='planned' AND gas_raw_tx='' AND gas_tx_hash='' AND sweep_raw_tx='' AND sweep_tx_hash=''`,
		jobID); err != nil {
		slog.Warn("[cryptopay] could not delete aborted empty planned job",
			"job_id", jobID, "error", rpc.SafeError(err))
	}
}
