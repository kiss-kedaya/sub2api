package sweeper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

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
			cost.Add(cost, new(big.Int).Mul(feeCap, big.NewInt(21000)))
		}
		r.cost = cost
		out = append(out, r)
	}
	return out, rows.Err()
}

func isGasPipelineBlocker(errMsg string) bool {
	trimmed := strings.TrimSpace(errMsg)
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
	balance, err := pool.Balance(ctx, hot.EVM)
	if err != nil {
		return atStep(StepBalanceRead, err)
	}
	thisCost := new(big.Int).Add(amount, new(big.Int).Mul(feeCap, big.NewInt(21000)))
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
		GasPrice: price.String(), GasFeeCap: feeCap.String(), GasLimit: 21000,
	})
	if err != nil {
		return atStep(StepSign, err)
	}
	hash, err := validateSigned(raw, j.Chain, hot.EVM, j.Address, "native", amount, nonce, 21000, price)
	if err != nil {
		return atStep(StepSign, err)
	}
	j.GasPayer, j.GasAmount, j.GasNonce = hot.EVM, amount.String(), strconv.FormatUint(nonce, 10)
	j.GasRaw, j.GasHash, j.Status, j.Error = raw, hash, "gas_pending", ""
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
		j.Error = rpc.SafeError(wrapped)
		if saveErr := e.saveJob(ctx, j); saveErr != nil {
			return errors.Join(wrapped, saveErr)
		}
		return wrapped
	}
	j.gasJustBroadcast = true
	return nil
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
	requiredBudget := transferGasBudgetForChain(entry.Chain, price, 0)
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
	job, err := e.createJob(ctx, entry)
	if err != nil {
		if errors.Is(err, errAddressReserved) {
			return false, nil
		}
		return false, err
	}
	if err := e.prepareAndBroadcastGasSequenced(ctx, pool, job, amount, price); err != nil {
		if job.Status == "planned" && job.GasRaw == "" && job.GasHash == "" &&
			job.SweepRaw == "" && job.SweepHash == "" {
			e.deleteEmptyPlannedJob(ctx, job.ID)
		}
		return false, err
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
