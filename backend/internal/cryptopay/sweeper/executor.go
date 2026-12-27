package sweeper

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
)

var ChainIDs = map[string]int64{
	"ethereum": 1,
	"bsc":      56, "polygon": 137, "plasma": 9745,
	"arbitrum": 42161, "base": 8453, "xlayer": 196,
}

func isZeroAddress(address string) bool {
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(address)), "0x")
	return trimmed != "" && strings.Trim(trimmed, "0") == ""
}

type TokenSpec struct {
	Contract string
	Decimals int
	// Native marks a mainnet coin (ETH/BNB): its sweep is a plain value
	// transfer with no calldata and the intrinsic 21000 gas, not an ERC-20
	// transfer to a token contract.
	Native bool
}

const selBalanceOf = "0x70a08231"
const (
	// legacyTransferGasLimit is the limit used by transactions signed before
	// the 2026-11 incident. Native stablecoin transfers can need roughly
	// 70-80k when the recipient's balance slot is first initialized, so new
	// sweeps sign with more headroom while legacy bytes stay verifiable.
	legacyTransferGasLimit = 65000
	transferGasLimit       = 90000
)

// nativeSweepGasLimit is the exact intrinsic gas of a native value transfer:
// no calldata, no contract call. It is also the fee that a native sweep must
// pay out of the same balance it is emptying.
const nativeSweepGasLimit = 21000

// nativeSweepGasReserveFactor multiplies the intrinsic fee to size the reserve
// a native sweep leaves in the address. Two reasons it is not 1:
//   - the fee is charged at the effective gas price, which can be higher than
//     the quote used to sign (base fee moves every block);
//   - a deposit address usually receives ERC-20 tokens as well, and the token
//     sweep that follows is funded from this same native balance. Sweeping it
//     to zero would force an extra hot-wallet top-up transaction for every
//     address, which is exactly the cost this reserve avoids.
//
// The reserve is dust by design; the credited ledger keeps it as the only
// remainder after the sweep and the planner ignores balances at or below it.
const nativeSweepGasReserveFactor = 2

// nativeSweepGasReserve is the native-coin amount a sweep must leave behind at
// the intrinsic 21,000 gas limit.
func nativeSweepGasReserve(gasPrice *big.Int) *big.Int {
	return nativeSweepGasReserveFor("", gasPrice, nativeSweepGasLimit)
}

// nativeSweepGasReserveFor sizes the native-coin reserve for a sweep signed
// with gasLimit at gasFeeCapWithHeadroom(gasPrice). It guarantees the reserve
// covers at least both nativeSweepGasReserveFactor times the base fee quote
// and the worst-case EIP-1559 maxFeePerGas cost plus any OP-Stack L1 fee.
func nativeSweepGasReserveFor(chain string, gasPrice *big.Int, gasLimit uint64) *big.Int {
	if gasPrice == nil || gasPrice.Sign() <= 0 {
		return new(big.Int)
	}
	if gasLimit < nativeSweepGasLimit {
		gasLimit = nativeSweepGasLimit
	}
	limitBig := new(big.Int).SetUint64(gasLimit)
	reserve := new(big.Int).Mul(gasPrice, limitBig)
	reserve.Mul(reserve, big.NewInt(nativeSweepGasReserveFactor))
	signedMax := new(big.Int).Mul(gasFeeCapWithHeadroom(gasPrice), limitBig)
	if signedMax.Cmp(reserve) > 0 {
		reserve = signedMax
	}
	if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
		reserve.Add(reserve, l1)
	}
	return reserve
}

// maxConsecutiveRevertedTransfers bounds how many confirmed reverted transfers
// may be auto-released for replan on the same (chain, address, token) since its
// last swept record before pausing in manual_review to stop gas-burn loops.
const maxConsecutiveRevertedTransfers = 2

// maxConsecutiveStorageFailures bounds how many persisted-state failures a
// single run tolerates before giving up: one bad row must not abort the run,
// but a broken database must not spin through every address.
const maxConsecutiveStorageFailures = 5

// Executor owns the database lock and the durable transaction state machine.
// Signed bytes are committed before broadcast. Unknown outcomes never cause
// a replacement signature or a fresh gas payment.
type Executor struct {
	db       *sql.DB
	pools    map[string]*rpc.Pool
	wallet   TransactionWallet
	config   Config
	tokens   map[string]TokenSpec
	reader   BalanceReader
	hotIndex uint32 // constructor compatibility; the local wallet supplies its gas index
	store    jobDB  // test injection seam; Run keeps queries on e.db
	// Only an explicitly authorized RunAndWait opts into bounded receipt
	// polling. The nonblocking Run contract remains available to observers.
	confirmationDeadline time.Time
	confirmationTimeout  time.Duration
	confirmationInterval time.Duration
	// chains is an optional allowlist mirrored from the planner. It is checked
	// again per entry right before signing, so a planner bug can never move
	// funds on a chain the operator did not name.
	chains []string
	// gasSequencer coordinates per-chain gas payer nonces across concurrent
	// sweep workers and deposit auto-gas dispatchers.
	gasSequencer *GasSequencer
	// onSolanaSwept notifies the Solana HD scanner to invalidate its cached
	// balance snapshot for address right after a sweep lands so an immediate
	// equal-value redeposit is never skipped.
	onSolanaSwept func(address string)
	// Run-scoped caches (initialized in Run, nil outside Run).
	boundMu                   *sync.Mutex
	boundPools                map[string]*rpc.Pool
	blockCache                *runBlockCache
	verifiedHubMu             *sync.Mutex
	verifiedHubs              map[string]bool
	incidentalNativeSettledMu *sync.Mutex
	incidentalNativeSettled   map[string]bool
	// Optional CREATE2 forwarder runtime (nil = 100% legacy HD EOA + Solana).
	forwarder     *ForwarderRuntime
	forwarderOnly bool
}

// SetGasSequencer attaches a shared per-chain gas payer nonce sequencer.
func (e *Executor) SetGasSequencer(seq *GasSequencer) {
	e.gasSequencer = seq
}

// SetOnSolanaSwept registers a post-sweep callback used by SolanaWorker to
// invalidate balance snapshots immediately after a sweep confirms.
func (e *Executor) SetOnSolanaSwept(fn func(address string)) {
	e.onSolanaSwept = fn
}

// WithChains restricts this executor to the given chains. Empty keeps the
// global behaviour so existing callers are unaffected.
func (e *Executor) WithChains(chains []string) *Executor {
	scoped := *e
	scoped.chains = normalizeChainScope(chains)
	return &scoped
}

func (e *Executor) allowsChain(chain string) bool {
	if len(e.chains) == 0 {
		return true
	}
	for _, allowed := range e.chains {
		if allowed == chain {
			return true
		}
	}
	return false
}

func NewExecutor(db *sql.DB, pools map[string]*rpc.Pool, wallet TransactionWallet,
	config Config, tokens map[string]TokenSpec, reader BalanceReader, hotIndex uint32) *Executor {
	return &Executor{db: db, pools: pools, wallet: wallet, config: config,
		tokens: tokens, reader: reader, hotIndex: hotIndex}
}

type Summary struct {
	DryRun   bool `json:"dry_run"`
	Planned  int  `json:"planned"`
	Swept    int  `json:"swept"`
	Failed   int  `json:"failed"`
	Pending  int  `json:"pending"`
	GasTopUp int  `json:"gas_topups"`
	// Advanced counts the jobs that moved forward in this run: a transaction was
	// signed, the gas top-up confirmed, or the sweep landed. A pass that only
	// retried failures or waited for the chain leaves it at zero, which is what a
	// manual drain uses to tell progress from a stall.
	Advanced int          `json:"advanced"`
	Entries  []SweepEntry `json:"entries"`
	// Failures and FailuresOmitted are filled by the manual drain only: the
	// distinct job failures it went through, even those that later cleared.
	Failures        []SweepFailure `json:"failures,omitempty"`
	FailuresOmitted int            `json:"failures_omitted,omitempty"`
}

type SweepEntry struct {
	JobID       int64  `json:"job_id,omitempty"`
	Chain       string `json:"chain"`
	Token       string `json:"token,omitempty"`
	Address     string `json:"address"`
	Amount      string `json:"amount"`
	GasTxHash   string `json:"gas_tx_hash"`
	SweepTxHash string `json:"sweep_tx_hash"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
	// Step and Category are the failure's reason code (see failure.go): where the
	// job stopped and what kind of problem it was. Empty for a job that did not fail.
	Step     string `json:"step,omitempty"`
	Category string `json:"category,omitempty"`
	// UnsignedDeferred marks an unsigned Mode 3 job cleanly released by preflight
	// anti-gas-burn checks (profitability / estimateGas) so sibling tokens on the
	// same deposit address are not blocked in the same run.
	UnsignedDeferred bool `json:"-"`
}

// Add counts one outcome the way Run does. The manual drain uses it to rebuild
// the counters from the final state of every job.
func (s *Summary) Add(out SweepEntry) { s.add(out) }

func (s *Summary) add(out SweepEntry) {
	s.Entries = append(s.Entries, out)
	switch out.Status {
	case "swept":
		s.Swept++
	case "failed", "manual_review":
		s.Failed++
	case "pending":
		s.Pending++
	}
	if out.GasTxHash != "" {
		s.GasTopUp++
	}
}

// Run reconciles unfinished jobs before planning, even below threshold or
// when the balance reader excludes pending addresses. One global lock also
// serializes gas-wallet nonces across instances.
func (e *Executor) Run(ctx context.Context, dryRun bool) (summary *Summary, err error) {
	if !dryRun {
		if err := mode.CheckWritable(); err != nil {
			return nil, err
		}
	}
	summary = &Summary{DryRun: dryRun}
	// A sweep run is otherwise silent: an operator investigating "why did
	// nothing happen" has no record of what was attempted, what was skipped and
	// why. Log the run envelope and every decision that drops a job.
	startedAt := time.Now()
	scoped := e.chains
	if len(scoped) == 0 {
		scoped = []string{"all"}
	}
	slog.Info("[cryptopay] sweep run starting", "dry_run", dryRun, "chains", scoped)
	defer func() {
		slog.Info("[cryptopay] sweep run finished",
			"dry_run", dryRun, "chains", scoped,
			"planned", summary.Planned, "swept", summary.Swept,
			"failed", summary.Failed, "pending", summary.Pending,
			"gas_topups", summary.GasTopUp, "advanced", summary.Advanced,
			"elapsed_ms", time.Since(startedAt).Milliseconds(),
			"error", rpc.SafeError(err))
	}()
	if !dryRun {
		lockConn, release, lockErr := e.lock(ctx)
		if lockErr != nil {
			return summary, lockErr
		}
		// When running concurrently (SweepConcurrency > 1), keep lockConn
		// strictly for the CRYPTOSW advisory lock and run queries on e.db's
		// connection pool so workers never serialize on a single *sql.Conn.
		// Keep the lock session active (well below the 3-minute idle reclaim
		// window in lock()) and abort the run if the lock session drops.
		run := *e
		var stopKeepalive func()
		if run.config.SweepConcurrency > 1 && run.db != nil {
			run.store = nil
			var cancelLock context.CancelFunc
			ctx, cancelLock = context.WithCancel(ctx)
			kaCtx, kaCancel := context.WithCancel(ctx)
			kaDone := make(chan struct{})
			go func() {
				defer close(kaDone)
				ticker := time.NewTicker(time.Minute)
				defer ticker.Stop()
				for {
					select {
					case <-kaCtx.Done():
						return
					case <-ticker.C:
						pingCtx, pingCancel := context.WithTimeout(kaCtx, 5*time.Second)
						_, pingErr := lockConn.ExecContext(pingCtx, `SELECT 1`)
						pingCancel()
						if pingErr != nil && kaCtx.Err() == nil {
							slog.Error("[cryptopay] sweep advisory lock session lost; canceling concurrent run",
								"error", rpc.SafeError(pingErr))
							cancelLock()
							return
						}
					}
				}
			}()
			stopKeepalive = func() {
				kaCancel()
				<-kaDone
				cancelLock()
			}
		} else {
			run.store = lockConn
		}
		defer func() {
			if stopKeepalive != nil {
				stopKeepalive()
			}
			err = joinErrors(err, release())
		}()
		run.boundMu = &sync.Mutex{}
		run.boundPools = make(map[string]*rpc.Pool)
		run.verifiedHubMu = &sync.Mutex{}
		run.verifiedHubs = make(map[string]bool)
		run.incidentalNativeSettledMu = &sync.Mutex{}
		run.incidentalNativeSettled = make(map[string]bool)
		if run.confirmationInterval >= time.Second {
			ttl := run.confirmationInterval
			if ttl > 3*time.Second {
				ttl = 3 * time.Second
			}
			run.blockCache = newRunBlockCache(ttl)
		}
		e = &run
	} else {
		run := *e
		run.boundMu = &sync.Mutex{}
		run.boundPools = make(map[string]*rpc.Pool)
		run.verifiedHubMu = &sync.Mutex{}
		run.verifiedHubs = make(map[string]bool)
		run.incidentalNativeSettledMu = &sync.Mutex{}
		run.incidentalNativeSettled = make(map[string]bool)
		e = &run
	}
	// A stale balance reader must not re-plan the same address/token just
	// reconciled. An unresolved nonce also blocks new work for other tokens
	// at that address, while all previously signed jobs are still observed.
	seen := make(map[string]bool)
	blocked := make(map[string]bool)
	var runErrors error
	storageFailures := 0
	var jobs []*sweepJob
	if !dryRun {
		// Prove already-mined rows first: a record whose transaction is buried
		// behind the configured depth is a chain fact, and writing it costs one
		// read. Doing this before the resume loop keeps such a row away from the
		// stale-release and replacement checks, which are only correct for a
		// transaction that might still be mined. No operator, no manual SQL.
		recovered, recoveryErr := e.recoverMinedSweeps(ctx)
		if recoveryErr != nil {
			slog.Warn("[cryptopay] mined sweep recovery incomplete", "error", rpc.SafeError(recoveryErr))
			runErrors = joinErrors(runErrors, recoveryErr)
		}
		if recovered > 0 {
			slog.Warn("[cryptopay] mined sweep records recovered", "count", recovered)
		}
		var loadErr error
		jobs, loadErr = e.loadUnfinished(ctx)
		if loadErr != nil {
			slog.Error("[cryptopay] sweep could not load unfinished jobs", "error", rpc.SafeError(loadErr))
			return summary, loadErr
		}
		if len(jobs) > 0 {
			slog.Info("[cryptopay] resuming unfinished sweep jobs", "count", len(jobs))
		}
	}
	if e.config.SweepConcurrency > 1 && !dryRun {
		return e.runConcurrent(ctx, summary, jobs, runErrors)
	}
	var preFundDeferred []*sweepJob
	for _, job := range jobs {
		if job.isPreFundGas() && job.SweepRaw == "" && job.SweepHash == "" {
			if !e.allowsChain(job.Chain) {
				// Never promote or sign gas/sweep transactions on chains outside
				// the operator's selected chain scope.
				continue
			}
			if e.config.GlobalThreshold > 0 {
				// Reconcile or promote after BuildPlan confirms whether the
				// scheduled GlobalThreshold is met. Already-signed sweeps
				// (SweepRaw != "") never take this path.
				preFundDeferred = append(preFundDeferred, job)
				continue
			}
			job.promoteFromPreFund()
		}
		key := addressKey(job.Chain, job.Address)
		seen[key+"|"+normalizeSweepToken(job.Chain, job.Token)] = true
		if e.isNativeSweep(job.Chain, job.Token) && job.Status == "planned" && job.SweepRaw == "" && job.GasRaw == "" &&
			e.wasIncidentalNativeSettled(job.Chain, job.Address) {
			slog.Info("[cryptopay] planned native sweep skipped: already settled via mode3 v3 incidental selfdestruct",
				"job_id", job.ID, "chain", job.Chain, "address", job.Address)
			continue
		}
		before := markOf(job)
		out, resumeErr := e.resume(ctx, job)
		if out.Status != "swept" {
			blocked[key] = true
		}
		summary.add(out)
		if !hasStorageFailure(resumeErr) && before.advancedTo(markOf(job)) {
			summary.Advanced++
		}
		if resumeErr != nil {
			runErrors = joinErrors(runErrors, resumeErr)
			var storage *persistenceError
			if errors.As(resumeErr, &storage) {
				// One job whose state could not be persisted must not stop the
				// other chains; it stays reserved and is observed again next run.
				// Only a run of consecutive storage failures means the database
				// itself is unusable.
				storageFailures++
				if storageFailures >= maxConsecutiveStorageFailures {
					return summary, runErrors
				}
				continue
			}
			storageFailures = 0
			if ctx.Err() != nil {
				return summary, runErrors
			}
		} else {
			storageFailures = 0
		}
	}
	planner := NewPlanner(e.db, e.reader, e.config, e.pools).WithChains(e.chains)
	planner.SetForwarder(e.forwarder)
	plan, planErr := planner.BuildPlan(ctx)
	plannedPairs := make(map[string]bool)
	if planErr == nil && plan != nil {
		for _, entry := range plan.Entries {
			plannedPairs[addressKey(entry.Chain, entry.Address)+"|"+normalizeSweepToken(entry.Chain, entry.Token)] = true
		}
	}
	for _, job := range preFundDeferred {
		key := addressKey(job.Chain, job.Address)
		pair := key + "|" + normalizeSweepToken(job.Chain, job.Token)
		seen[pair] = true
		before := markOf(job)
		var (
			out       SweepEntry
			skipped   bool
			resumeErr error
		)
		if planErr == nil && plannedPairs[pair] {
			job.promoteFromPreFund()
			out, resumeErr = e.resume(ctx, job)
		} else {
			out, skipped, resumeErr = e.reconcilePreFundedGas(ctx, job)
		}
		if !skipped {
			if out.Status != "swept" && out.Status != "gas_confirmed" {
				blocked[key] = true
			}
			summary.add(out)
			if !hasStorageFailure(resumeErr) && before.advancedTo(markOf(job)) {
				summary.Advanced++
			}
		}
		if resumeErr != nil {
			runErrors = joinErrors(runErrors, resumeErr)
			var storage *persistenceError
			if errors.As(resumeErr, &storage) {
				storageFailures++
				if storageFailures >= maxConsecutiveStorageFailures {
					return summary, joinErrors(runErrors, planErr)
				}
				continue
			}
			storageFailures = 0
			if ctx.Err() != nil {
				return summary, joinErrors(runErrors, planErr)
			}
		} else {
			storageFailures = 0
		}
	}
	if planErr != nil {
		return summary, joinErrors(runErrors, planErr)
	}
	summary.Planned = len(plan.Entries)
	for _, entry := range plan.Entries {
		key := addressKey(entry.Chain, entry.Address)
		pair := key + "|" + normalizeSweepToken(entry.Chain, entry.Token)
		if seen[pair] || blocked[key] {
			// A silent skip is indistinguishable from a bug when the operator is
			// asking why an address never got swept. Record which of the two it
			// was and the amount involved.
			slog.Info("[cryptopay] sweep entry skipped",
				"chain", entry.Chain, "address", entry.Address,
				"token", entry.Token, "amount", entry.AmountDecimal,
				"reason", map[bool]string{true: "already handled this run", false: "address blocked by an earlier failure"}[seen[pair]])
			continue
		}
		if !dryRun && e.isNativeSweep(entry.Chain, entry.Token) && e.wasIncidentalNativeSettled(entry.Chain, entry.Address) {
			slog.Info("[cryptopay] sweep entry skipped",
				"chain", entry.Chain, "address", entry.Address,
				"token", entry.Token, "amount", entry.AmountDecimal,
				"reason", "already settled via mode3 v3 incidental selfdestruct")
			continue
		}
		seen[pair] = true
		out, sweepErr := e.sweepOne(ctx, entry, dryRun)
		slog.Info("[cryptopay] sweep entry result",
			"chain", out.Chain, "address", out.Address, "job_id", out.JobID,
			"amount", out.Amount, "status", out.Status,
			"gas_tx", out.GasTxHash, "sweep_tx", out.SweepTxHash,
			"error", out.Error)
		if !dryRun && out.Status != "swept" && !out.UnsignedDeferred {
			blocked[key] = true
		}
		summary.add(out)
		// A job created in this pass starts with no transaction, so the first hash
		// (or an immediate sweep) is a forward move.
		if !dryRun && !hasStorageFailure(sweepErr) && (out.Status == "swept" || out.GasTxHash != "" || out.SweepTxHash != "") {
			summary.Advanced++
		}
		if sweepErr != nil {
			runErrors = joinErrors(runErrors, sweepErr)
			var storage *persistenceError
			if errors.As(sweepErr, &storage) {
				storageFailures++
				if storageFailures >= maxConsecutiveStorageFailures {
					return summary, runErrors
				}
				continue
			}
			storageFailures = 0
			if ctx.Err() != nil {
				return summary, runErrors
			}
		} else {
			storageFailures = 0
		}
	}
	return summary, runErrors
}

type sweepWorkItem struct {
	job              *sweepJob
	entry            *PlanEntry
	reconcileGasOnly bool
}

func (e *Executor) runConcurrent(ctx context.Context, summary *Summary, jobs []*sweepJob, runErrors error) (*Summary, error) {
	planner := NewPlanner(e.db, e.reader, e.config, e.pools).WithChains(e.chains)
	planner.SetForwarder(e.forwarder)
	plan, err := planner.BuildPlan(ctx)
	if err != nil {
		// Still resume all unfinished jobs even if planning failed, then return
		// the planning error alongside the resume results.
		runErrors = joinErrors(runErrors, err)
		plan = &Plan{}
	}
	summary.Planned = len(plan.Entries)

	plannedPairs := make(map[string]bool, len(plan.Entries))
	for _, entry := range plan.Entries {
		plannedPairs[addressKey(entry.Chain, entry.Address)+"|"+normalizeSweepToken(entry.Chain, entry.Token)] = true
	}

	seen := make(map[string]bool)
	chainLanes := make(map[string]map[string][]sweepWorkItem)
	chainLaneOrder := make(map[string][]string)
	addItem := func(chain, address string, item sweepWorkItem) {
		lanes := chainLanes[chain]
		if lanes == nil {
			lanes = make(map[string][]sweepWorkItem)
			chainLanes[chain] = lanes
		}
		addrKey := normalizeSweepAddress(chain, address)
		if _, exists := lanes[addrKey]; !exists {
			chainLaneOrder[chain] = append(chainLaneOrder[chain], addrKey)
		}
		lanes[addrKey] = append(lanes[addrKey], item)
	}

	for _, job := range jobs {
		pair := addressKey(job.Chain, job.Address) + "|" + normalizeSweepToken(job.Chain, job.Token)
		seen[pair] = true
		if job.isPreFundGas() && job.SweepRaw == "" && job.SweepHash == "" {
			if !e.allowsChain(job.Chain) {
				// Never promote or sign on chains outside the operator's scope.
				continue
			}
			if e.config.GlobalThreshold > 0 && !plannedPairs[pair] {
				addItem(job.Chain, job.Address, sweepWorkItem{job: job, reconcileGasOnly: true})
				continue
			}
			job.promoteFromPreFund()
		}
		addItem(job.Chain, job.Address, sweepWorkItem{job: job})
	}
	for i := range plan.Entries {
		entry := plan.Entries[i]
		pair := addressKey(entry.Chain, entry.Address) + "|" + normalizeSweepToken(entry.Chain, entry.Token)
		if seen[pair] {
			slog.Info("[cryptopay] sweep entry skipped",
				"chain", entry.Chain, "address", entry.Address,
				"token", entry.Token, "amount", entry.AmountDecimal,
				"reason", "already handled this run")
			continue
		}
		seen[pair] = true
		entryCopy := entry
		addItem(entry.Chain, entry.Address, sweepWorkItem{entry: &entryCopy})
	}

	chains := make([]string, 0, len(chainLanes))
	for chain := range chainLanes {
		chains = append(chains, chain)
	}
	sort.Strings(chains)
	if len(chains) == 0 {
		return summary, runErrors
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	var (
		mu              sync.Mutex
		storageFailures int
		chainWG         sync.WaitGroup
	)
	recordOutcome := func(out SweepEntry, itemErr error, advanced bool) {
		mu.Lock()
		defer mu.Unlock()
		summary.add(out)
		if advanced {
			summary.Advanced++
		}
		if itemErr != nil {
			runErrors = joinErrors(runErrors, itemErr)
			var storage *persistenceError
			if errors.As(itemErr, &storage) {
				storageFailures++
				if storageFailures >= maxConsecutiveStorageFailures {
					cancelRun()
				}
				return
			}
		}
		storageFailures = 0
	}

	workerCount := e.config.EffectiveSweepConcurrency()
	for _, chain := range chains {
		chainWG.Add(1)
		go func(ch string) {
			defer chainWG.Done()
			// Pre-verify RPC pool once per chain before spawning per-address workers.
			if p := e.pools[ch]; p != nil {
				_, _ = e.verifiedPool(runCtx, ch)
			}
			order := chainLaneOrder[ch]
			lanes := chainLanes[ch]
			laneCh := make(chan []sweepWorkItem, len(order))
			for _, addrKey := range order {
				laneCh <- lanes[addrKey]
			}
			close(laneCh)

			nWorkers := min(workerCount, len(order))
			if nWorkers < 1 {
				nWorkers = 1
			}
			var workerWG sync.WaitGroup
			for w := 0; w < nWorkers; w++ {
				workerWG.Add(1)
				go func() {
					defer workerWG.Done()
					for lane := range laneCh {
						if runCtx.Err() != nil {
							return
						}
						addrBlocked := false
						for _, item := range lane {
							if runCtx.Err() != nil {
								return
							}
							if item.job != nil {
								before := markOf(item.job)
								if item.reconcileGasOnly {
									out, skipped, recErr := e.reconcilePreFundedGas(runCtx, item.job)
									if !skipped {
										if out.Status != "swept" && out.Status != "gas_confirmed" {
											addrBlocked = true
										}
										adv := !hasStorageFailure(recErr) && before.advancedTo(markOf(item.job))
										recordOutcome(out, recErr, adv)
									}
									continue
								}
								if e.isNativeSweep(item.job.Chain, item.job.Token) &&
									item.job.Status == "planned" && item.job.SweepRaw == "" && item.job.GasRaw == "" &&
									e.wasIncidentalNativeSettled(item.job.Chain, item.job.Address) {
									slog.Info("[cryptopay] planned native sweep skipped: already settled via mode3 v3 incidental selfdestruct",
										"job_id", item.job.ID, "chain", item.job.Chain, "address", item.job.Address)
									continue
								}
								out, resumeErr := e.resume(runCtx, item.job)
								if out.Status != "swept" {
									addrBlocked = true
								}
								adv := !hasStorageFailure(resumeErr) && before.advancedTo(markOf(item.job))
								recordOutcome(out, resumeErr, adv)
								continue
							}
							entry := *item.entry
							if addrBlocked {
								slog.Info("[cryptopay] sweep entry skipped",
									"chain", entry.Chain, "address", entry.Address,
									"token", entry.Token, "amount", entry.AmountDecimal,
									"reason", "address blocked by an earlier failure")
								continue
							}
							if e.isNativeSweep(entry.Chain, entry.Token) && e.wasIncidentalNativeSettled(entry.Chain, entry.Address) {
								slog.Info("[cryptopay] sweep entry skipped",
									"chain", entry.Chain, "address", entry.Address,
									"token", entry.Token, "amount", entry.AmountDecimal,
									"reason", "already settled via mode3 v3 incidental selfdestruct")
								continue
							}
							out, sweepErr := e.sweepOne(runCtx, entry, false)
							slog.Info("[cryptopay] sweep entry result",
								"chain", out.Chain, "address", out.Address, "job_id", out.JobID,
								"amount", out.Amount, "status", out.Status,
								"gas_tx", out.GasTxHash, "sweep_tx", out.SweepTxHash,
								"error", out.Error)
							if out.Status != "swept" && !out.UnsignedDeferred {
								addrBlocked = true
							}
							adv := !hasStorageFailure(sweepErr) && (out.Status == "swept" || out.GasTxHash != "" || out.SweepTxHash != "")
							recordOutcome(out, sweepErr, adv)
						}
					}
				}()
			}
			workerWG.Wait()
		}(chain)
	}
	chainWG.Wait()
	return summary, runErrors
}

func addressKey(chain, address string) string {
	return strings.ToLower(strings.TrimSpace(chain)) + "|" + normalizeSweepAddress(chain, address)
}

func (e *Executor) validateEntry(entry PlanEntry) (TokenSpec, *rpc.Pool, error) {
	spec, ok := e.tokens[tokenSpecKey(entry.Chain, entry.Token)]
	if !ok || spec.Decimals != entry.Decimals {
		return spec, nil, fmt.Errorf("no matching token/decimals configured for chain/contract")
	}
	if isSolanaChain(entry.Chain) {
		if spec.Native {
			if !isNativeToken(entry.Token) {
				return spec, nil, fmt.Errorf("native asset identifier does not match the configured asset")
			}
		} else if !validSolanaPubkey(spec.Contract) || spec.Contract != strings.TrimSpace(entry.Token) {
			return spec, nil, fmt.Errorf("no matching token/decimals configured for chain/contract")
		}
		if !validSolanaPubkey(entry.Address) ||
			entry.RawAmount == nil || entry.RawAmount.Sign() <= 0 || !entry.RawAmount.IsUint64() ||
			entry.Decimals < 0 || entry.Decimals > 18 {
			return spec, nil, fmt.Errorf("invalid sweep plan")
		}
		pool := e.pools[entry.Chain]
		if pool == nil {
			return spec, nil, fmt.Errorf("no rpc pool for chain")
		}
		return spec, pool, nil
	}
	if spec.Native {
		// The native coin has no contract, so the ERC-20 shape checks below
		// cannot apply; only the asset identifier has to line up.
		if !isNativeToken(entry.Token) {
			return spec, nil, fmt.Errorf("native asset identifier does not match the configured asset")
		}
	} else if !common.IsHexAddress(spec.Contract) || isZeroAddress(spec.Contract) ||
		!strings.EqualFold(spec.Contract, entry.Token) {
		return spec, nil, fmt.Errorf("no matching token/decimals configured for chain/contract")
	}
	if !common.IsHexAddress(entry.Address) || isZeroAddress(entry.Address) ||
		entry.RawAmount == nil || entry.RawAmount.Sign() <= 0 || entry.RawAmount.BitLen() > 256 ||
		entry.Decimals < 0 || entry.Decimals > 18 || ChainIDs[entry.Chain] <= 0 {
		return spec, nil, fmt.Errorf("invalid sweep plan")
	}
	pool := e.pools[entry.Chain]
	if pool == nil {
		return spec, nil, fmt.Errorf("no rpc pool for chain")
	}
	return spec, pool, nil
}

// isNativeSweep reports whether this job sweeps the chain's mainnet coin. The
// asset map is the authority, so a hand-edited token string cannot make a
// signed ERC-20 transfer out of a native one.
func (e *Executor) isNativeSweep(chain, token string) bool {
	spec, ok := e.tokens[tokenSpecKey(chain, token)]
	return ok && spec.Native
}

// sweepGasLimitFor is the gas limit a sweep of this asset signs with: intrinsic
// only for a mainnet coin, the contract-call budget for an ERC-20 transfer.
func (e *Executor) sweepGasLimitFor(chain, token string) uint64 {
	if e.isNativeSweep(chain, token) {
		return nativeSweepGasLimit
	}
	return transferGasLimit
}

func (e *Executor) sweepOne(ctx context.Context, entry PlanEntry, dryRun bool) (SweepEntry, error) {
	out := SweepEntry{Chain: entry.Chain, Token: entry.Token, Address: entry.Address, Status: "failed"}
	// refuse reports an entry that never became a job, with its reason code.
	refuse := func(step string, err error) (SweepEntry, error) {
		out.Error = rpc.SafeError(err)
		out.Step, out.Category = step, FailureCategory(err)
		return out, err
	}
	// Last line of defence: never sign for a chain outside the operator scope.
	if !e.allowsChain(entry.Chain) {
		return refuse(StepValidate, fmt.Errorf("chain %q is outside the requested sweep scope", entry.Chain))
	}
	if entry.RawAmount != nil {
		entry.RawAmount = new(big.Int).Set(entry.RawAmount)
		out.Amount = entry.RawAmount.String()
	}
	_, _, err := e.validateEntry(entry)
	if err != nil {
		return refuse(StepValidate, err)
	}
	if dryRun {
		out.Status = "planned"
		return out, nil
	}
	fwdMeta, isForwarder, fwdErr := e.resolveForwarderMeta(ctx, entry.Chain, entry.DerivationIndex, entry.Address, true, entry.AddressKind)
	if fwdErr != nil {
		return refuse(StepValidate, fwdErr)
	}
	if !isForwarder && e.forwarderOnly {
		// Vault is locked in forwarder-only mode: leave legacy HD EOA / Solana untouched.
		out.Status = "pending"
		out.Error = ReasonLegacySweepDeferred
		return out, nil
	}
	dest := e.destinationForChain(entry.Chain)
	if isForwarder {
		if fwdMeta == nil || fwdMeta.Treasury == (common.Address{}) ||
			strings.EqualFold(fwdMeta.Treasury.Hex(), entry.Address) {
			return refuse(StepValidate, fmt.Errorf("sweep refused: invalid forwarder treasury address"))
		}
		dest = fwdMeta.Treasury.Hex()
		entry.AddressKind = "create2_forwarder"
	} else if isSolanaChain(entry.Chain) {
		dest = strings.TrimSpace(e.config.HotWalletSolana)
		if !validSolanaPubkey(dest) || dest == strings.TrimSpace(entry.Address) {
			return refuse(StepValidate, fmt.Errorf("sweep refused: invalid Solana receiving address"))
		}
	} else if !common.IsHexAddress(e.config.HotWalletEVM) || isZeroAddress(e.config.HotWalletEVM) ||
		strings.EqualFold(e.config.HotWalletEVM, entry.Address) {
		return refuse(StepValidate, fmt.Errorf("sweep refused: invalid receiving address"))
	}
	if e.config.Confirmations[entry.Chain] == 0 {
		return refuse(StepValidate, fmt.Errorf("sweep refused: confirmation depth is not configured for %s", entry.Chain))
	}
	job, err := e.createJobWithDestination(ctx, entry, dest)
	if err != nil {
		if errors.Is(err, errAddressReserved) {
			// A reserved address is back-pressure, not a failed payment and not
			// a database failure. It used to be reported as a persistence error,
			// so five reserved addresses aborted the run and every address after
			// them silently stayed unswept. Leave the entry pending (no alert:
			// the blocking job is already visible in the sweep records) and let
			// the rest of the plan proceed.
			slog.Warn("[cryptopay] sweep entry skipped: address already reserved",
				"chain", entry.Chain, "address", entry.Address, "token", entry.Token)
			out.Status = "pending"
			return out, nil
		}
		return refuse(StepPersist, err)
	}
	if isForwarder {
		job.forwarderMeta = fwdMeta
	}
	return e.resume(ctx, job)
}

func (e *Executor) verifiedPool(ctx context.Context, chain string) (*rpc.Pool, error) {
	base := e.pools[chain]
	if base == nil {
		return nil, fmt.Errorf("no RPC pool for %s", chain)
	}
	if e.boundMu != nil && e.boundPools != nil {
		e.boundMu.Lock()
		cached := e.boundPools[chain]
		e.boundMu.Unlock()
		if cached != nil {
			return cached, nil
		}
	}
	var (
		verified *rpc.Pool
		err      error
	)
	if isSolanaChain(chain) {
		verified, err = verifySolanaPool(ctx, base)
	} else {
		verified, err = base.ForChain(ctx, uint64(ChainIDs[chain]))
	}
	if err != nil {
		return nil, err
	}
	if e.boundMu != nil && e.boundPools != nil {
		e.boundMu.Lock()
		if existing := e.boundPools[chain]; existing != nil {
			verified = existing
		} else {
			e.boundPools[chain] = verified
		}
		e.boundMu.Unlock()
	}
	return verified, nil
}

// reconcilePreFundedGas settles a deposit-triggered gas top-up job without
// signing or broadcasting a token sweep when the scheduled GlobalThreshold is
// not met. Confirmed pre-funded jobs are skipped cleanly until promoted by a
// threshold-meeting plan or an explicit manual sweep.
func (e *Executor) reconcilePreFundedGas(ctx context.Context, job *sweepJob) (SweepEntry, bool, error) {
	if job.GasConfirmed {
		return SweepEntry{}, true, nil
	}
	if job.Status == "manual_review" {
		return job.outcome(), false, nil
	}
	if job.GasRaw == "" || job.GasHash == "" {
		job.Status = "failed"
		job.Error = "stale pending released: empty pre-funded gas job"
		if _, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET status='failed', error=$2, updated_at=NOW() WHERE id=$1`, job.ID, job.Error); err != nil {
			out, perr := pendingError(job, atStep(StepPersist, err))
			return out, false, perr
		}
		out := job.outcome()
		out.Status = "failed"
		out.Error = job.Error
		return out, false, nil
	}
	if e.pools[job.Chain] == nil {
		out, err := e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("unfinished job %d needs an RPC pool for %s", job.ID, job.Chain)))
		return out, false, err
	}
	pool, err := e.verifiedPool(ctx, job.Chain)
	if err != nil {
		if ctx.Err() == nil {
			err = errChainUnverified
		}
		out, jerr := e.jobError(ctx, job, atStep(StepValidate, err))
		return out, false, jerr
	}
	required := e.config.Confirmations[job.Chain]
	if required == 0 {
		_, observeErr := e.checkReceipt(ctx, pool, job.Chain, job.GasHash, 0)
		out, jerr := e.jobError(ctx, job, atStep(StepValidate, joinErrors(fmt.Errorf("confirmation depth is not configured for %s", job.Chain), observeErr)))
		return out, false, jerr
	}
	if required < job.Confirmations {
		required = job.Confirmations
	} else if required > job.Confirmations {
		job.Confirmations = required
		if err := e.saveJob(ctx, job); err != nil {
			out, perr := pendingError(job, err)
			return out, false, perr
		}
	}
	beforeHash := job.GasHash
	if err := e.refreshStuckGas(ctx, pool, job); err != nil {
		if errors.Is(err, errGasQuoteExceedsBudget) || errors.Is(err, errGasPayerUnderfunded) {
			out, derr := e.deferJob(ctx, job, atStep(StepGasFund, err))
			return out, false, derr
		}
		out, perr := pendingError(job, atStep(StepSign, err))
		return out, false, perr
	}
	if job.Status == "failed" {
		// releaseSupersededGas already released this pre-funded job to failed
		// in one atomic durable write.
		out := job.outcome()
		out.Status = "failed"
		out.Error = job.Error
		return out, false, nil
	}
	if job.Status == "gas_pending" && job.GasHash == beforeHash {
		released, err := e.releaseStaleTransaction(ctx, pool, job, true, true)
		if err != nil {
			out, perr := pendingError(job, atStep(StepReceipt, err))
			return out, false, perr
		}
		if released {
			return job.outcome(), false, nil
		}
	}
	confirmed, err := e.settle(ctx, pool, job, true, required)
	if err != nil {
		out, perr := pendingError(job, atStep(StepReceipt, err))
		return out, false, perr
	}
	out := job.outcome()
	if confirmed {
		out.Status = "gas_confirmed"
	}
	return out, false, nil
}

// revertedTransferPredicateSQL matches only confirmed on-chain transfer reverts
// (and records released by handleRevertedManualReview), excluding pre-broadcast
// estimateGas failures such as "sweep refused: native gas estimation reverted".
const revertedTransferPredicateSQL = `(
				COALESCE(error,'') LIKE '%confirmed transaction reverted%'
				OR COALESCE(error,'') LIKE '%stale pending released: reverted transfer released for replan%'
			  )`

// handleRevertedManualReview bounds automatic release of confirmed reverted
// transfers so a persistent revert (such as an under-gassed EIP-7702 hot
// wallet) pauses in manual_review instead of replanning and burning gas forever.
// Uses existing sweep_records columns only (no DDL).
func (e *Executor) handleRevertedManualReview(ctx context.Context, job *sweepJob) (SweepEntry, error) {
	var query string
	if isSolanaChain(job.Chain) {
		query = `SELECT COUNT(*) FROM sweep_records
			WHERE chain=$1 AND from_address=$2 AND token=$3
			  AND id <= $4
			  AND id > COALESCE((
				SELECT MAX(id) FROM sweep_records
				WHERE chain=$1 AND from_address=$2 AND token=$3 AND status='swept' AND id < $4
			  ), 0)
			  AND status IN ('failed','manual_review')
			  AND ` + revertedTransferPredicateSQL
	} else {
		query = `SELECT COUNT(*) FROM sweep_records
			WHERE chain=$1 AND lower(from_address)=lower($2) AND lower(token)=lower($3)
			  AND id <= $4
			  AND id > COALESCE((
				SELECT MAX(id) FROM sweep_records
				WHERE chain=$1 AND lower(from_address)=lower($2) AND lower(token)=lower($3) AND status='swept' AND id < $4
			  ), 0)
			  AND status IN ('failed','manual_review')
			  AND ` + revertedTransferPredicateSQL
	}
	var count int
	if err := e.queries().QueryRowContext(ctx, query, job.Chain, job.Address, job.Token, job.ID).Scan(&count); err != nil {
		// Fail closed: never auto-release a reverted transfer when we cannot verify its revert streak.
		return pendingError(job, atStep(StepPersist, err))
	}
	if count >= maxConsecutiveRevertedTransfers {
		pausedErr := fmt.Sprintf("sweep refused: paused after %d consecutive reverted transfers; manual review required before retry", count)
		if _, err := e.queries().ExecContext(ctx,
			`UPDATE sweep_records SET status='manual_review', error=$2, updated_at=NOW() WHERE id=$1 AND status='manual_review'`,
			job.ID, pausedErr); err != nil {
			return pendingError(job, atStep(StepPersist, err))
		}
		job.Status = "manual_review"
		job.Error = pausedErr
		slog.Error("[cryptopay] sweep paused after repeated reverted transfers",
			"job_id", job.ID, "chain", job.Chain, "address", job.Address, "reverted_count", count)
		out := job.outcome()
		out.Status = "manual_review"
		out.Error = pausedErr
		return out, nil
	}
	releasedErr := "stale pending released: reverted transfer released for replan"
	if _, err := e.queries().ExecContext(ctx,
		`UPDATE sweep_records SET status='failed', error=$2, updated_at=NOW() WHERE id=$1 AND status='manual_review'`,
		job.ID, releasedErr); err != nil {
		return pendingError(job, atStep(StepPersist, err))
	}
	job.Status = "failed"
	job.Error = releasedErr
	return job.outcome(), nil
}

func (e *Executor) resume(ctx context.Context, job *sweepJob) (SweepEntry, error) {
	out := job.outcome()
	// A reverted transaction consumed its nonce and moved no funds. Allow at
	// most a bounded streak to release for replan; repeated reverts pause in
	// manual_review with an error string that will not self-release.
	if job.Status == "manual_review" && strings.Contains(job.Error, "confirmed transaction reverted") {
		return e.handleRevertedManualReview(ctx, job)
	}
	if job.Version == 0 || job.Status == "manual_review" {
		out.Status = "manual_review"
		if out.Error == "" {
			out.Error = "legacy or ambiguous transaction; reconcile hashes manually before releasing address"
		}
		return out, nil
	}
	if (job.SweepHash != "" && job.SweepRaw == "") ||
		(job.GasHash != "" && job.GasRaw == "") ||
		(job.Status == "sweep_pending" && job.SweepRaw == "") ||
		(job.Status == "gas_pending" && job.GasRaw == "") {
		job.Status = "manual_review"
		return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("reserved transaction bytes are missing; automatic signing refused")))
	}
	// Existing hashes are observed using persisted metadata, even when the
	// current token/chain/destination configuration no longer permits new work.
	if e.pools[job.Chain] == nil {
		return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("unfinished job %d needs an RPC pool for %s", job.ID, job.Chain)))
	}
	pool, err := e.verifiedPool(ctx, job.Chain)
	if err != nil {
		if ctx.Err() == nil {
			err = errChainUnverified
		}
		return e.jobError(ctx, job, atStep(StepValidate, err))
	}
	if isSolanaChain(job.Chain) {
		if e.forwarderOnly {
			return job.outcome(), nil
		}
		return e.resumeSolana(ctx, pool, job)
	}
	required := e.config.Confirmations[job.Chain]
	if required == 0 {
		var observeErr error
		if job.SweepHash != "" {
			_, observeErr = e.checkReceipt(ctx, pool, job.Chain, job.SweepHash, 0)
		} else if job.GasHash != "" {
			_, observeErr = e.checkReceipt(ctx, pool, job.Chain, job.GasHash, 0)
		}
		return e.jobError(ctx, job, atStep(StepValidate, joinErrors(fmt.Errorf("confirmation depth is not configured for %s", job.Chain), observeErr)))
	}
	if required < job.Confirmations {
		required = job.Confirmations
	} else if required > job.Confirmations {
		job.Confirmations = required
		if err := e.saveJob(ctx, job); err != nil {
			return pendingError(job, err)
		}
	}
	// Route create2_forwarder EVM jobs to the Share-B-free gas-only operator path.
	// Always checked (never bypassed when evm_forwarder is disabled or signer is nil)
	// so forwarder rows fail closed rather than falling through into legacy HD EOA.
	{
		meta := job.forwarderMeta
		isForwarder := meta != nil
		var fwdErr error
		if !isForwarder {
			meta, isForwarder, fwdErr = e.resolveForwarderMeta(ctx, job.Chain, job.DerivationIndex, job.Address, true, job.AddressKind)
		} else if e.forwarder == nil || !e.forwarder.Enabled || e.forwarder.Signer == nil || meta.Treasury == (common.Address{}) {
			_, fwdErr = verifyForwarderMetaForChain(e.forwarder, job.Chain, job.DerivationIndex, job.Address, true, meta)
		}
		if fwdErr != nil {
			return e.jobError(ctx, job, atStep(StepValidate, fwdErr))
		}
		if isForwarder {
			job.AddressKind = "create2_forwarder"
			job.forwarderMeta = meta
			return e.resumeForwarder(ctx, pool, job, meta, required)
		}
	}
	if e.forwarderOnly {
		// Vault is locked in forwarder-only mode: leave legacy HD EOA jobs untouched.
		return job.outcome(), nil
	}
	if job.Revision > 0 && job.SweepRaw == "" && job.SweepHash == "" && job.Status != "swept" && job.Status != "failed" {
		// A newer job for the same chain/address/token already swept. Keeping
		// this duplicate reserves the address forever even though the balance
		// is gone; release it instead of retrying an impossible transfer.
		var superseded bool
		if err := e.queries().QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM sweep_records WHERE id>$1 AND chain=$2
			  AND lower(from_address)=lower($3) AND lower(token)=lower($4) AND status='swept')`,
			job.ID, job.Chain, job.Address, job.Token).Scan(&superseded); err == nil && superseded {
			job.Status = "failed"
			job.Error = "stale pending released: superseded by a swept job for the same address/token"
			if _, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET status='failed', error=$2, updated_at=NOW() WHERE id=$1`, job.ID, job.Error); err != nil {
				return pendingError(job, atStep(StepPersist, err))
			}
			out := job.outcome()
			out.Status = "failed"
			out.Error = job.Error
			return out, nil
		}
	}
	if job.SweepRaw == "" && job.SweepHash == "" {
		// Gas-confirmed rows that have had no activity for over 2 hours with
		// no active retry/deferral reason are stale; do NOT kill gas_confirmed
		// jobs at 30m when they are actively retrying transient errors or
		// deferred for gas price.
		stuckGas := false
		if job.Status == "gas_confirmed" && job.Error == "" {
			var updated time.Time
			if err := e.queries().QueryRowContext(ctx, `SELECT updated_at FROM sweep_records WHERE id=$1`, job.ID).Scan(&updated); err == nil && !updated.IsZero() && time.Since(updated) > 2*time.Hour {
				stuckGas = true
			}
		}
		if stuckGas {
			job.Status = "failed"
			job.Error = "stale pending released: stuck job made no token progress"
			if _, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET status='failed', error=$2, updated_at=NOW() WHERE id=$1`, job.ID, job.Error); err != nil {
				return pendingError(job, atStep(StepPersist, err))
			}
			out := job.outcome()
			out.Status = "failed"
			out.Error = job.Error
			return out, nil
		}
	}
	if job.SweepRaw != "" {
		// A signed transfer that no node can see at an already-consumed nonce
		// can never land. Recover it before replaying the same dead bytes, which
		// would otherwise keep the address reserved forever.
		if job.Status == "sweep_pending" {
			// A sweep signed below today's gas price is dead in a different way:
			// the bytes are valid but no validator will include them, and the
			// nonce they hold keeps the address from moving even after this
			// record is released. Replace the fee at the same nonce first, so
			// the release path only ever sees bytes that can still land.
			if err := e.refreshUnderpricedSweep(ctx, pool, job); err != nil {
				if errors.Is(err, errGasBudgetInsufficient) || errors.Is(err, errGasQuoteExceedsBudget) {
					return e.deferJob(ctx, job, atStep(StepGasFund, err))
				}
				return pendingError(job, atStep(StepSign, err))
			}
			released, err := e.releaseStaleTransaction(ctx, pool, job, false, true)
			if err != nil {
				return pendingError(job, atStep(StepReceipt, err))
			}
			if released {
				return job.outcome(), nil
			}
		}
		return e.finishSweep(ctx, pool, job, required)
	}
	if job.GasRaw != "" && !job.GasConfirmed {
		beforeHash := job.GasHash
		// A top-up signed earlier that can never be mined must not hold the
		// payer for every other address on the chain.
		if err := e.refreshStuckGas(ctx, pool, job); err != nil {
			if errors.Is(err, errGasQuoteExceedsBudget) || errors.Is(err, errGasPayerUnderfunded) {
				return e.deferJob(ctx, job, atStep(StepGasFund, err))
			}
			return pendingError(job, atStep(StepSign, err))
		}
		// refreshStuckGas either re-funds (planned) or signs a replacement at the
		// same nonce. Only a top-up it left untouched may be concluded dead here,
		// so a freshly signed replacement is never released by mistake.
		if job.Status == "gas_pending" && job.GasHash == beforeHash {
			released, err := e.releaseStaleTransaction(ctx, pool, job, true, true)
			if err != nil {
				return pendingError(job, atStep(StepReceipt, err))
			}
			if released {
				return job.outcome(), nil
			}
		}
	}
	if job.GasRaw != "" && !job.GasConfirmed {
		confirmed, err := e.settle(ctx, pool, job, true, required)
		if err != nil {
			return pendingError(job, atStep(StepReceipt, err))
		}
		if !confirmed {
			return job.outcome(), nil
		}
	}
	if _, _, err := e.validateEntry(job.PlanEntry); err != nil {
		return e.jobError(ctx, job, atStep(StepValidate, err))
	}
	if err := e.checkCurrentSweepBalance(ctx, pool, job); err != nil {
		return e.jobError(ctx, job, atStep(StepBalanceRead, err))
	}
	busy, err := e.addressBusy(ctx, job)
	if err != nil {
		return pendingError(job, &stepError{step: StepAddressBusy, err: &persistenceError{err}})
	}
	if busy {
		return e.jobError(ctx, job, atStep(StepAddressBusy, fmt.Errorf("address has another unresolved transaction")))
	}
	price, err := pool.GasPrice(ctx)
	if err != nil {
		return e.jobError(ctx, job, atStep(StepGasPrice, err))
	}
	// GasTopUp is the operator's native-coin budget, not a minimum that an
	// untrusted RPC quote may increase. Bound fees even if the child already
	// has native coin, so a forged gas quote cannot burn that balance either.
	cap := configuredGasBudget(e.config, job.Chain)
	if cap.Sign() <= 0 {
		// Nothing says this payment is wrong: the operator has not sized the
		// funding budget for this chain, or the quote is temporarily too high.
		// Failing a bounded attempt here eventually parked payable sweeps as
		// `failed`; the job stays retryable instead.
		slog.Warn("[cryptopay] sweep deferred: no native gas budget configured",
			"job_id", job.ID, "chain", job.Chain)
		return e.deferJob(ctx, job, atStep(StepGasFund, fmt.Errorf("sweep gas budget is not configured for %s", job.Chain)))
	}
	// A budget below the chain's own minimum is not a market condition: no
	// quote the pool may sign can ever fit, so the job would defer on every run
	// until it was parked as failed. Name the defect instead.
	if err := GasBudgetCoversGasFloor(e.config, job.Chain); err != nil {
		slog.Error("[cryptopay] sweep deferred: gas budget below the chain gas price floor",
			"job_id", job.ID, "chain", job.Chain,
			"floor_wei", chainGasPriceFloor(job.Chain).String(), "budget_wei", cap.String(),
			"error", err.Error())
		return e.deferJob(ctx, job, atStep(StepGasFund, err))
	}
	gasLimit, err := e.resolveSweepGasLimit(ctx, pool, job)
	if err != nil {
		return e.jobError(ctx, job, atStep(StepGasPrice, err))
	}
	requiredBudget := sweepRequiredGasBudgetForChain(job.Chain, price, gasLimit)
	if requiredBudget.Cmp(cap) > 0 {
		slog.Warn("[cryptopay] sweep deferred: gas quote above the configured budget",
			"job_id", job.ID, "chain", job.Chain)
		return e.deferJob(ctx, job, atStep(StepGasPrice, errGasQuoteExceedsBudget))
	}
	native, err := pool.Balance(ctx, job.Address)
	if err != nil {
		return e.jobError(ctx, job, atStep(StepBalanceRead, err))
	}
	if e.isNativeSweep(job.Chain, job.Token) && native.Cmp(nativeSweepGasReserveFor(job.Chain, price, gasLimit)) <= 0 {
		return e.releaseUnsignedNativeBelowReserve(ctx, job)
	}
	if native.Cmp(requiredBudget) < 0 {
		// A confirmed top-up that no longer covers the budget is not a reason to
		// stop. The previous top-up was sized against the gas price at that
		// moment; the price moved. Refusing to fund again left the job retrying
		// the same failing check forever — the record never advanced and the
		// chain silently lost this address. Top up the difference like any other
		// shortfall; prepareGas already caps the amount by the operator budget.
		amount := e.gasTopUpAmount(job.Chain, requiredBudget, native)
		if amount.Sign() <= 0 {
			return e.deferJob(ctx, job, atStep(StepGasFund, errGasBudgetInsufficient))
		}
		if err := e.prepareGas(ctx, pool, job, amount, price); err != nil {
			if errors.Is(err, errGasPayerPending) {
				// Another job still owns the gas nonce. This is a deferral,
				// not a failed transfer, and must not hide partial progress.
				job.Error = reasonAwaitingGasPayer
				if saveErr := e.saveJob(ctx, job); saveErr != nil {
					return pendingError(job, saveErr)
				}
				return job.outcome(), nil
			}
			if errors.Is(err, errGasBudgetInsufficient) || errors.Is(err, errGasPayerUnderfunded) {
				// Funding is a resource wait, not a payment failure: keep the
				// bounded-attempt counter untouched so a starved run never
				// turns this address into a terminal `failed` record.
				slog.Warn("[cryptopay] sweep deferred: gas funding unavailable",
					"job_id", job.ID, "chain", job.Chain,
					"category", rpc.CategoryOf(err), "error", rpc.SafeError(err))
				return e.deferJob(ctx, job, atStep(StepGasFund, err))
			}
			return e.jobError(ctx, job, atStep(StepGasFund, err))
		}
		confirmed, err := e.settle(ctx, pool, job, true, required)
		if err != nil {
			return pendingError(job, atStep(StepReceipt, err))
		}
		if !confirmed {
			return job.outcome(), nil
		}
	}
	// Gas confirmation can take time. Include newly credited deposits before
	// signing the token transaction, while preserving a signed token verbatim.
	if err := e.checkCurrentSweepBalance(ctx, pool, job); err != nil {
		return e.jobError(ctx, job, atStep(StepBalanceRead, err))
	}
	if e.isNativeSweep(job.Chain, job.Token) {
		// A native sweep pays its own fee from the balance it empties, so the
		// signed amount must leave the gas reserve for the actual gasLimit behind.
		if err := e.capNativeSweepAmountWithGasLimit(ctx, pool, job, price, gasLimit); err != nil {
			if errors.Is(err, errNativeSweepBelowGasReserve) {
				// Release unsigned native dust so it never reserves the address
				// and blocks ERC-20 sweeps; jobs with gas/sweep hashes stay deferred.
				return e.releaseUnsignedNativeBelowReserve(ctx, job)
			}
			return e.jobError(ctx, job, atStep(StepBalanceRead, err))
		}
	}
	if err := e.prepareSweepWithGasLimit(ctx, pool, job, price, gasLimit); err != nil {
		return e.jobError(ctx, job, atStep(StepSign, err))
	}
	return e.finishSweep(ctx, pool, job, required)
}

// releaseUnsignedNativeBelowReserve frees an unsigned native sweep job whose
// on-chain balance cannot exceed the dynamic sweep gas reserve so it never
// keeps reserving the address and blocking ERC-20 sweeps on the same address.
// Jobs that already carry any gas or sweep transaction stay deferred instead.
func (e *Executor) releaseUnsignedNativeBelowReserve(ctx context.Context, job *sweepJob) (SweepEntry, error) {
	if job.SweepRaw != "" || job.SweepHash != "" || job.GasRaw != "" || job.GasHash != "" {
		return e.deferJob(ctx, job, atStep(StepBalanceRead, errNativeSweepBelowGasReserve))
	}
	releaseErr := staleReleasePrefix + "native balance does not exceed sweep gas reserve"
	result, err := e.queries().ExecContext(ctx,
		`UPDATE sweep_records SET status='failed', error=$2, updated_at=NOW()
		 WHERE id=$1 AND job_version=1 AND status='planned'
		   AND gas_raw_tx='' AND gas_tx_hash='' AND sweep_raw_tx='' AND sweep_tx_hash=''`,
		job.ID, releaseErr)
	if err == nil {
		var changed int64
		changed, err = result.RowsAffected()
		if err == nil && changed != 1 {
			err = fmt.Errorf("unsigned native sweep job changed before reserve release")
		}
	}
	if err != nil {
		return pendingError(job, atStep(StepPersist, err))
	}
	job.Status = "failed"
	job.Error = releaseErr
	out := job.outcome()
	out.Status = "failed"
	out.Error = releaseErr
	return out, nil
}

func (e *Executor) finishSweep(ctx context.Context, pool *rpc.Pool, job *sweepJob, required uint64) (SweepEntry, error) {
	_, err := e.settle(ctx, pool, job, false, required)
	if err != nil {
		return pendingError(job, atStep(StepReceipt, err))
	}
	return job.outcome(), nil
}

// maxSweepAttempts bounds how many times one job may fail and be retried. Every
// saveJob bumps revision, so it doubles as an attempt counter without a schema
// change. Without a bound a job whose failure is permanent — a token the chain
// refuses, an RPC that always rejects the payload — retries on every pass
// forever, and because reservedPredicate keeps it reserved it also blocks that
// address from ever being planned again. Bounding it moves the row to `failed`
// so it leaves the queue and an operator can see it.
const maxSweepAttempts = 25

func (e *Executor) markIncidentalNativeSettled(chain, address string) {
	if e == nil || e.incidentalNativeSettledMu == nil {
		return
	}
	e.incidentalNativeSettledMu.Lock()
	if e.incidentalNativeSettled == nil {
		e.incidentalNativeSettled = make(map[string]bool)
	}
	e.incidentalNativeSettled[addressKey(chain, address)] = true
	e.incidentalNativeSettledMu.Unlock()
}

func (e *Executor) wasIncidentalNativeSettled(chain, address string) bool {
	if e == nil || e.incidentalNativeSettledMu == nil {
		return false
	}
	e.incidentalNativeSettledMu.Lock()
	settled := e.incidentalNativeSettled[addressKey(chain, address)]
	e.incidentalNativeSettledMu.Unlock()
	return settled
}

func (e *Executor) jobError(ctx context.Context, job *sweepJob, cause error) (SweepEntry, error) {
	if errors.Is(cause, errStaleSweepPlan) {
		// The recorded amount/assignment no longer matches the credited ledger.
		// Retrying cannot fix that; release ONLY an unsigned, non-terminal row so
		// an already-swept (e.g. Mode 3 v3 incidental native) or signed job can
		// never be overwritten back to failed by a stale in-memory snapshot.
		job.Status = "failed"
		job.Error = "stale pending released: " + rpc.SafeRecordedError(cause.Error())
		res, err := e.queries().ExecContext(ctx,
			`UPDATE sweep_records SET status='failed', error=$2, revision=revision+1, updated_at=NOW()
			  WHERE id=$1 AND job_version=1 AND status NOT IN ('swept','failed') AND sweep_raw_tx=''`,
			job.ID, job.Error)
		if err != nil {
			return pendingError(job, atStep(StepPersist, err))
		}
		if n, raErr := res.RowsAffected(); raErr == nil && n == 0 {
			slog.Info("[cryptopay] stale sweep release skipped: record already transitioned",
				"job_id", job.ID, "chain", job.Chain, "address", job.Address)
			return pendingError(job, atStep(StepPersist, fmt.Errorf("stale sweep job %d already transitioned", job.ID)))
		}
		out := job.outcome()
		out.Status = "failed"
		out.Error = job.Error
		return out, nil
	}
	var storage *persistenceError
	if errors.As(cause, &storage) {
		logJobFailure("[cryptopay] sweep job state could not be saved", job, cause)
		return pendingError(job, cause)
	}
	// A transport failure or timeout says nothing about the payment. Persisting
	// it would burn one of the bounded attempts (and could eventually mark a
	// perfectly valid transaction failed), so the durable state stays exactly as
	// it was and the next pass retries. The same holds for a signer that is locked
	// or not authorised: the job is fine, the run is not. What is recorded instead
	// is the reason alone, in a write that touches neither the attempt counter
	// nor updated_at, so an operator can still see where the job stopped; it used
	// to leave nothing at all, and the log line was a Warn that LOG_LEVEL=error
	// drops.
	if rpc.IsTransient(cause) || IsFatalRunError(cause) || errors.Is(cause, errChainUnverified) {
		logJobFailure("[cryptopay] sweep job could not advance", job, cause)
		e.recordFailureReason(ctx, job, cause)
		return pendingError(job, cause)
	}
	// Transport errors may contain endpoint credentials. The same sanitized
	// boundary applies to operator logs and persisted payment records.
	logJobFailure("[cryptopay] sweep job failed", job, cause)
	job.Error = rpc.SafeError(cause)
	if job.Revision >= maxSweepAttempts {
		// Terminal: stop retrying and stop reserving the address.
		job.Status = "failed"
		job.Error = rpc.SafeError(fmt.Errorf("%s (gave up after %d attempts)", job.Error, job.Revision))
	}
	err := e.saveJob(ctx, job)
	return pendingError(job, joinErrors(cause, err))
}

// recordFailureReason stores why a job could not advance without touching its
// state: no revision bump (that is the attempt counter), no updated_at (that is
// how long the job has been stuck) and no status change. It is diagnostics only;
// when the write fails or the row has moved on, nothing about the payment changes.
func (e *Executor) recordFailureReason(ctx context.Context, job *sweepJob, cause error) {
	preserveFeeTrigger := isFeeRejectionError(job.Error)
	reason := rpc.SafeError(cause)
	if step := stepOf(cause); step != "" {
		reason = step + ": " + reason
	}
	if preserveFeeTrigger && !isFeeRejectionError(reason) {
		reason = feeBumpDeferredPrefix + reason
	}
	reason = rpc.SafeRecordedError(job.decorateError(reason))
	if reason == job.Error {
		return
	}
	if _, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET error=$2
		WHERE id=$1 AND job_version=1 AND revision=$3 AND status NOT IN ('swept','failed')`,
		job.ID, reason, job.Revision); err != nil {
		slog.Warn("[cryptopay] could not record sweep failure reason",
			"job_id", job.ID, "error", rpc.SafeError(err))
		return
	}
	job.Error = reason
}

// deferJob records a wait-for-resources outcome without consuming a sweep
// attempt. revision doubles as the bounded-attempt counter (see jobError), so a
// job that is merely waiting for gas must not advance it: doing so pushed a
// starved address towards `failed` once per run and finally parked a payment
// that was never wrong. Only the readable reason is updated; the durable
// transaction state is left exactly as it was.
func (e *Executor) deferJob(ctx context.Context, job *sweepJob, cause error) (SweepEntry, error) {
	preserveFeeTrigger := isFeeRejectionError(job.Error)
	reason := rpc.SafeError(cause)
	if preserveFeeTrigger && !isFeeRejectionError(reason) {
		reason = feeBumpDeferredPrefix + reason
	}
	job.Error = rpc.SafeRecordedError(job.decorateError(reason))
	if _, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET error=$2, updated_at=NOW()
		WHERE id=$1 AND job_version=1 AND revision=$3`, job.ID, job.Error, job.Revision); err != nil {
		// The reason is diagnostics; the payment state is untouched either way.
		slog.Warn("[cryptopay] could not record sweep deferral",
			"job_id", job.ID, "error", rpc.SafeError(err))
	}
	out := job.outcome()
	out.Status = "pending"
	out.Error = job.Error
	// Every deferral is a wait for gas: budget, quote, payer funds or reserve.
	out.Step, out.Category = stepOf(cause), CategoryGas
	return out, nil
}

func pendingError(job *sweepJob, err error) (SweepEntry, error) {
	// Every job-level failure of a pass comes out through here, whichever step it
	// came from: log it once per window at ERROR, unless the call that produced it
	// already did (the limiter keys on job, step and category, not on the message).
	logJobFailure("[cryptopay] sweep job could not advance", job, err)
	out := job.outcome()
	if out.Status == "swept" || (out.Status == "failed" && (hasStorageFailure(err) || stepOf(err) == StepPersist)) {
		// Persistence of a terminal transition may have failed; keep the entry
		// pending so callers do not assume the transition was durably saved.
		out.Status = "pending"
	}
	out.Error = rpc.SafeError(err)
	out.Step, out.Category = stepOf(err), FailureCategory(err)
	return out, err
}

func (e *Executor) tokenBalance(ctx context.Context, pool *rpc.Pool, contract, address string) (*big.Int, error) {
	data := selBalanceOf + strings.Repeat("0", 24) + strings.TrimPrefix(strings.ToLower(address), "0x")
	result, err := pool.Call(ctx, "eth_call", []any{map[string]string{"to": contract, "data": data}, "latest"})
	if err != nil {
		return nil, err
	}
	var hexStr string
	if err := json.Unmarshal(result, &hexStr); err != nil {
		return nil, err
	}
	value, ok := new(big.Int).SetString(strings.TrimPrefix(hexStr, "0x"), 16)
	if !ok || value.Sign() < 0 || value.BitLen() > 256 {
		return nil, fmt.Errorf("invalid balanceOf result")
	}
	return value, nil
}

func (e *Executor) gasTopUpAmount(chain string, gasBudget, native *big.Int) *big.Int {
	return gasTopUpAmount(e.config, chain, gasBudget, native)
}

func transferGasBudget(gasPrice *big.Int) *big.Int {
	budget := new(big.Int).Mul(gasPrice, big.NewInt(transferGasLimit))
	return budget.Div(budget.Mul(budget, big.NewInt(3)), big.NewInt(2))
}

// GasWalletRequirement estimates one unfunded child's buffered token fee
// plus the gas wallet's own native transfer fee. The configured funding cap
// is not a minimum balance requirement.
func GasWalletRequirement(gasPrice *big.Int) *big.Int {
	return new(big.Int).Add(transferGasBudget(gasPrice), new(big.Int).Mul(gasPrice, big.NewInt(21000)))
}

func gasTopUpAmount(config Config, chain string, gasBudget, native *big.Int) *big.Int {
	need := new(big.Int).Sub(gasBudget, native)
	configured := configuredGasBudget(config, chain)
	if need.Sign() <= 0 || configured.Sign() <= 0 || need.Cmp(configured) > 0 {
		return new(big.Int) // no automatic funding above the configured budget
	}
	// GasTopUp is a ceiling, not a fixed payment. The budget already includes
	// the transfer's 50% fee margin; subtract native coin left from prior runs.
	return need
}

func configuredGasBudget(config Config, chain string) *big.Int {
	amount := config.GasTopUp[chain]
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return new(big.Int)
	}
	return decimalToRawUnits(amount, 18)
}

func decimalToRawUnits(value float64, decimals int) *big.Int {
	scaled := new(big.Float).SetFloat64(value)
	scaled.Mul(scaled, new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)))
	raw, _ := scaled.Int(nil)
	if raw == nil {
		return big.NewInt(0)
	}
	return raw
}

func amountString(raw *big.Int, decimals int) string {
	if raw == nil {
		return "0"
	}
	if decimals <= 0 {
		return raw.String()
	}
	digits := raw.String()
	for len(digits) <= decimals {
		digits = "0" + digits
	}
	whole := digits[:len(digits)-decimals]
	frac := strings.TrimRight(digits[len(digits)-decimals:], "0")
	if frac == "" {
		return whole
	}
	return whole + "." + frac
}
