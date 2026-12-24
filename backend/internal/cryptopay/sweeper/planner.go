// Package sweeper plans and (later) executes address sweeps.
//
// Phase 4 scope: threshold evaluation and plan generation. Execution and
// gas top-up are handled by the durable executor.
package sweeper

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

const (
	defaultSweepConcurrency = 4
	minSweepConcurrency     = 1
	maxSweepConcurrency     = 8
)

// Config carries the sweep thresholds (admin-configurable).
type Config struct {
	GlobalThreshold float64            // total USD-equivalent to trigger a run
	MinPerAddress   map[string]float64 // chain -> min amount per address
	GasTopUp        map[string]float64 // chain -> native gas amount per top-up
	HotWalletEVM    string
	HotWalletSolana string
	// Confirmations is the required block depth (head - receipt block), per chain.
	// Execution fails closed when a chain is missing or zero. Wire from the
	// same confirmation configuration used by the deposit scanner.
	Confirmations map[string]uint64
	// SweepConcurrency bounds per-chain parallel sweep workers (1..8, default 4
	// when wired by Service; 0 keeps legacy single-threaded ordering in unit tests).
	SweepConcurrency int
	// MaxInFlightGas bounds unconfirmed gas top-up transactions pipelined per chain.
	MaxInFlightGas int
	// StalePendingAge and StalePendingRebroadcastDelay tune the recovery of a
	// signed transaction that no node can see. Zero values use the production
	// defaults (45 minutes, 2 seconds); tests set them explicitly.
	StalePendingAge              time.Duration
	StalePendingRebroadcastDelay time.Duration
	// NativePriceUSD resolves the live/cached USD price of a chain's native coin
	// (SOL/ETH/BNB/POL/XPL/OKB) so min_per_address and plan.TotalUSD evaluate
	// native balances in USD instead of 1 coin == $1. Fails closed when absent.
	NativePriceUSD NativePriceLookup
	// ForwarderEnabled reports whether Mode 3 CREATE2 forwarder sweeping is active,
	// allowing GasBudgetCoversGasFloor and Mode 3 gas budget sizing to account for
	// CREATE2 hub deployment + sweep gas costs.
	ForwarderEnabled bool
}

// NativePriceLookup returns the USD price of chain's native coin.
type NativePriceLookup func(ctx context.Context, chain string) (float64, error)

// EffectiveSweepConcurrency returns the clamped worker count (1..8, default 4).
func (c Config) EffectiveSweepConcurrency() int {
	if c.SweepConcurrency <= 0 {
		return defaultSweepConcurrency
	}
	if c.SweepConcurrency < minSweepConcurrency {
		return minSweepConcurrency
	}
	if c.SweepConcurrency > maxSweepConcurrency {
		return maxSweepConcurrency
	}
	return c.SweepConcurrency
}

// PlanEntry is one address to sweep.
type PlanEntry struct {
	Chain           string
	Address         string
	DerivationIndex uint32 // wallet derivation index that owns Address
	Token           string
	RawAmount       *big.Int
	AmountDecimal   float64
	Decimals        int
	NeedsGasTopUp   bool
	GasTopUpAmount  *big.Int
	// nativeBelowReserve is set during gas estimation when the balance cannot
	// cover the dynamically resolved native sweep gas reserve.
	nativeBelowReserve bool
	// AddressKind is "hd_eoa" (default/empty) or "create2_forwarder".
	AddressKind string
}

// Plan is the full sweep plan for one run.
type Plan struct {
	Entries  []PlanEntry
	TotalUSD float64
	DryRun   bool
}

// NativeToken is the asset identifier for a chain's mainnet coin (ETH/BNB).
// It mirrors scanner.NativeToken; the two packages are kept independent (the
// sweeper never imports the scanner) so a test asserts they stay equal.
const NativeToken = "native"

// isNativeToken reports whether an asset identifier names the mainnet coin.
func isNativeToken(token string) bool { return strings.EqualFold(token, NativeToken) }

// sortNativeLast moves mainnet-coin entries to the end of a plan, keeping every
// other entry in its original order. A native sweep pays its own fee out of the
// balance it empties, so doing it first would starve the token transfers that
// share the address of the gas they need in the same run.
func sortNativeLast(entries []PlanEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		return !isNativeToken(entries[i].Token) && isNativeToken(entries[j].Token)
	})
}

// AddressBalance is one (address, token) balance snapshot.
type AddressBalance struct {
	Chain           string
	Address         string
	DerivationIndex uint32
	Token           string
	Raw             *big.Int
	Decimals        int
}

// BalanceReader returns un-swept balances per chain. Implemented over the
// deposit ledger (credited-but-unswept totals); tests substitute a fake.
type BalanceReader interface {
	// UnsweptBalances returns (address, token, raw) balances that have been
	// credited but not yet swept, for one chain.
	UnsweptBalances(ctx context.Context, chain string) ([]AddressBalance, error)
}

// CurrentBalanceReader supplies a fresh credited-minus-swept ledger balance,
// including an address reserved by an unfinished job. It never treats extra
// on-chain funds as authorization to sweep uncredited deposits.
type CurrentBalanceReader interface {
	CurrentBalance(ctx context.Context, chain, address, token string) (*AddressBalance, error)
}

// Planner builds sweep plans from balances and thresholds.
type Planner struct {
	db     *sql.DB
	reader BalanceReader
	config Config
	pools  map[string]nodeReader
	// chains is an optional allowlist. Empty means every configured chain, so
	// existing callers keep the global behaviour. An operator sweeping one chain
	// sets it: a bug there must not be able to move funds on another chain.
	chains    []string
	forwarder *ForwarderRuntime
}

// WithChains restricts this planner to the given chains. Unknown or empty
// entries are ignored; an empty result restores the global behaviour.
func (p *Planner) WithChains(chains []string) *Planner {
	scoped := *p
	scoped.chains = normalizeChainScope(chains)
	return &scoped
}

func normalizeChainScope(chains []string) []string {
	if len(chains) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(chains))
	out := make([]string, 0, len(chains))
	for _, raw := range chains {
		chain := strings.ToLower(strings.TrimSpace(raw))
		if chain == "" {
			continue
		}
		if _, dup := seen[chain]; dup {
			continue
		}
		seen[chain] = struct{}{}
		out = append(out, chain)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (p *Planner) allowsChain(chain string) bool {
	if len(p.chains) == 0 {
		return true
	}
	for _, allowed := range p.chains {
		if allowed == chain {
			return true
		}
	}
	return false
}

func NewPlanner(db *sql.DB, reader BalanceReader, config Config, pools map[string]*rpc.Pool) *Planner {
	readers := make(map[string]nodeReader, len(pools))
	for chain, pool := range pools {
		readers[chain] = pool
	}
	return &Planner{db: db, reader: reader, config: config, pools: readers}
}

// BuildManualPlan previews an operator-requested sweep. The global threshold
// controls automatic scheduling; per-address minimums still apply.
func (p *Planner) BuildManualPlan(ctx context.Context) (*Plan, error) {
	manual := *p
	manual.config.GlobalThreshold = 0
	return manual.BuildPlan(ctx)
}

// BuildPlan evaluates thresholds and returns the sweep plan for one run.
// Chains are planned concurrently and each chain's gas estimates run in a
// bounded worker pool. Nothing is executed here; dry-run is implicit.
func (p *Planner) BuildPlan(ctx context.Context) (*Plan, error) {
	plan := &Plan{DryRun: true}
	var chains []string
	for chain := range p.config.MinPerAddress {
		if !p.allowsChain(chain) {
			continue
		}
		// Planning a job here could only produce a record that defers on every
		// run: the operator's native budget cannot pay for one transfer at the
		// chain's minimum gas price. That is a configuration fact, not a quote
		// that moves, so report it once and leave the balances pending.
		if !isSolanaChain(chain) {
			if err := GasBudgetCoversGasFloor(p.config, chain); err != nil {
				slog.Error("[cryptopay] sweep planning skipped: chain cannot fund a transfer at the gas price floor",
					"chain", chain, "error", err.Error())
				continue
			}
		}
		chains = append(chains, chain)
	}
	sort.Strings(chains)
	if len(chains) == 0 {
		return plan, nil
	}

	type chainPlanResult struct {
		entries  []PlanEntry
		totalUSD float64
		err      error
	}
	results := make([]chainPlanResult, len(chains))
	var wg sync.WaitGroup
	for idx, chain := range chains {
		wg.Add(1)
		go func(i int, ch string) {
			defer wg.Done()
			entries, totalUSD, err := p.buildChainPlan(ctx, ch, p.config.MinPerAddress[ch])
			results[i] = chainPlanResult{entries: entries, totalUSD: totalUSD, err: err}
		}(idx, chain)
	}
	wg.Wait()

	for _, res := range results {
		if res.err != nil {
			return nil, res.err
		}
		plan.Entries = append(plan.Entries, res.entries...)
		plan.TotalUSD += res.totalUSD
	}
	// Sweep the mainnet coin last: its balance is the gas that pays for the
	// token transfers at the same address, and only the remainder (minus the
	// gas reserve) may be swept.
	sortNativeLast(plan.Entries)
	if plan.TotalUSD < p.config.GlobalThreshold {
		// Mode 1 HD EOA sweeps wait for the global trigger to amortize gas top-ups,
		// while Mode 3 CREATE2 forwarder entries are independently gated by their
		// per-address >= $1.00 floor, 25% gas profitability cap, cooldown, and 24h cap.
		kept := plan.Entries[:0]
		for _, entry := range plan.Entries {
			if entry.AddressKind == "create2_forwarder" {
				kept = append(kept, entry)
			}
		}
		if len(kept) == 0 {
			plan.Entries = nil
		} else {
			plan.Entries = kept
		}
	}
	return plan, nil
}

func (p *Planner) buildChainPlan(ctx context.Context, chain string, minAmount float64) ([]PlanEntry, float64, error) {
	balances, err := p.reader.UnsweptBalances(ctx, chain)
	if err != nil {
		return nil, 0, fmt.Errorf("unswept balances %s: %w", chain, err)
	}
	// One gas quote per chain per run: asking the node once per address
	// burns the public RPC budget and is what made whole runs fail with
	// "all rpc endpoints failed". A failed quote is not retried per address.
	var gasPrice *big.Int
	if !isSolanaChain(chain) {
		if pool := p.pools[chain]; pool != nil {
			if quote, err := pool.GasPrice(ctx); err == nil {
				gasPrice = quote
			}
		}
	}
	var entries []PlanEntry
	var totalUSD float64
	var nativePriceUSD float64
	var nativePriceChecked bool
	var nativePriceErr error
	lookupNativeUSD := func() (float64, error) {
		if nativePriceChecked {
			return nativePriceUSD, nativePriceErr
		}
		nativePriceChecked = true
		if p.config.NativePriceUSD == nil {
			nativePriceErr = fmt.Errorf("native USD price lookup unavailable for %s", chain)
			return 0, nativePriceErr
		}
		qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		price, qErr := p.config.NativePriceUSD(qCtx, chain)
		if qErr != nil || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
			if qErr == nil {
				qErr = fmt.Errorf("invalid native USD price %v for %s", price, chain)
			}
			nativePriceErr = qErr
			return 0, nativePriceErr
		}
		nativePriceUSD = price
		return nativePriceUSD, nil
	}
	for _, balance := range balances {
		if balance.Raw == nil || balance.Raw.Sign() <= 0 {
			continue
		}
		amountDecimal := toDecimal(balance.Raw, balance.Decimals)
		usdValue := amountDecimal // stablecoins ~= $1
		if isNativeToken(balance.Token) {
			price, priceErr := lookupNativeUSD()
			if priceErr != nil {
				// Fail closed: never treat 1 SOL / 1 ETH / 1 BNB as $1 when
				// market price is unavailable.
				slog.Warn("[cryptopay] sweep planning skipped native balance: USD price unavailable",
					"chain", chain, "address", balance.Address, "error", rpc.SafeError(priceErr))
				continue
			}
			usdValue = amountDecimal * price
		}
		if usdValue < minAmount {
			continue
		}
		isFwd, fwdErr := p.isForwarderBalance(ctx, chain, balance.DerivationIndex, balance.Address)
		if fwdErr != nil {
			return nil, 0, fmt.Errorf("resolve forwarder address kind %s/%s: %w", chain, balance.Address, fwdErr)
		}
		if isFwd {
			if usdValue < effectiveForwarderMinUSD(p.config, chain) {
				continue
			}
			if p.forwarder != nil {
				if p.forwarder.inAddressCooldown(chain, balance.Address) || p.forwarder.dailyCapReached(chain) {
					continue
				}
			}
			if gasPrice != nil {
				// Use the same 1.25x buffered gas limit the executor uses so the
				// planner does not create planned jobs that execution immediately defers.
				estFee := forwarderBufferedFeeEstimate(chain, gasPrice)
				budgetCfg := p.config
				if p.forwarder != nil && p.forwarder.Enabled {
					budgetCfg.ForwarderEnabled = true
				}
				if budget := ForwarderEffectiveGasBudget(budgetCfg, chain); budget.Sign() <= 0 || estFee.Cmp(budget) > 0 {
					continue
				}
				if p.config.NativePriceUSD != nil {
					nativeUSD, priceErr := lookupNativeUSD()
					if priceErr != nil {
						if !canSkipForwarderGasProfitability(chain, priceErr) {
							continue
						}
					} else if !forwarderFeeProfitable(estFee, nativeUSD, usdValue) {
						continue
					}
				}
			}
		}
		if isNativeToken(balance.Token) && !isSolanaChain(chain) && !isFwd {
			// A native EVM sweep must leave the fee behind, so anything at or
			// below that reserve cannot be swept at all. Solana uses Vault Hot
			// Wallet as feePayer so native SOL sweeps cleanly to 0 lamports.
			// CREATE2 forwarder sweeps pay gas from the operator EOA so native
			// balances sweep cleanly to 0 without leaving a child gas reserve.
			// Match the executor's minimum buffered gas limit (21k * 1.25 = 26,250)
			// so borderline dust is skipped at plan time instead of churning rows.
			minBufferedGas := uint64(nativeSweepGasLimit + nativeSweepGasLimit/4)
			if gasPrice != nil && balance.Raw.Cmp(nativeSweepGasReserveFor(chain, gasPrice, minBufferedGas)) <= 0 {
				continue
			}
		}
		entry := PlanEntry{
			Chain:           chain,
			Address:         balance.Address,
			DerivationIndex: balance.DerivationIndex,
			Token:           balance.Token,
			RawAmount:       new(big.Int).Set(balance.Raw),
			AmountDecimal:   amountDecimal,
			Decimals:        balance.Decimals,
		}
		if isFwd {
			entry.AddressKind = "create2_forwarder"
		}
		entries = append(entries, entry)
		totalUSD += usdValue
	}
	if len(entries) > 0 && p.pools[chain] != nil && gasPrice != nil {
		workers := min(p.config.EffectiveSweepConcurrency(), len(entries))
		if workers <= 1 {
			for i := range entries {
				p.estimateGas(ctx, chain, &entries[i], gasPrice)
			}
		} else {
			jobs := make(chan int, len(entries))
			for i := range entries {
				jobs <- i
			}
			close(jobs)
			var wg sync.WaitGroup
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for i := range jobs {
						if ctx.Err() != nil {
							return
						}
						p.estimateGas(ctx, chain, &entries[i], gasPrice)
					}
				}()
			}
			wg.Wait()
		}
		kept := entries[:0]
		removed := false
		for _, entry := range entries {
			if entry.nativeBelowReserve {
				removed = true
				continue
			}
			kept = append(kept, entry)
		}
		entries = kept
		if removed {
			totalUSD = 0
			for _, entry := range entries {
				usd := entry.AmountDecimal
				if isNativeToken(entry.Token) {
					if price, priceErr := lookupNativeUSD(); priceErr == nil {
						usd *= price
					}
				}
				totalUSD += usd
			}
		}
	}
	return entries, totalUSD, nil
}

// estimateGas fills NeedsGasTopUp/GasTopUpAmount without moving funds: it
// asks the chain for the child's native balance and the current gas price,
// then uses the same budget rule as the executor. A chain that cannot be
// read leaves the fields at their zero values; the executor re-checks at
// execution time (the live balance may have changed).
func (p *Planner) estimateGas(ctx context.Context, chain string, entry *PlanEntry, gasPrice *big.Int) {
	if entry != nil && entry.AddressKind == "create2_forwarder" {
		// Operator EOA pays hub sweep gas; child forwarder addresses never need gas top-ups.
		return
	}
	pool := p.pools[chain]
	if pool == nil || gasPrice == nil {
		return
	}
	if isNativeToken(entry.Token) && !isSolanaChain(chain) && entry.RawAmount != nil {
		// Only balances inside the dynamic reserve window need a gas estimate;
		// anything above the worst-case reserve is sweepable without one.
		if entry.RawAmount.Cmp(nativeSweepGasReserveFor(chain, gasPrice, maxNativeSweepGasLimitForChain(chain))) <= 0 {
			gasLimit := uint64(nativeSweepGasLimit)
			if q := p.nativeGasEstimator(chain); q != nil {
				if limit, err := estimateNativeSweepGasLimitFor(ctx, q, chain, entry.Address, p.config.HotWalletEVM, entry.RawAmount); err == nil && limit > 0 {
					gasLimit = limit
				}
			}
			if entry.RawAmount.Cmp(nativeSweepGasReserveFor(chain, gasPrice, gasLimit)) <= 0 {
				entry.nativeBelowReserve = true
				return
			}
		}
	}
	budget := transferGasBudgetForChain(chain, gasPrice, 0)
	native, err := pool.Balance(ctx, entry.Address)
	if err != nil {
		return
	}
	if native.Cmp(budget) >= 0 {
		return
	}
	entry.NeedsGasTopUp = true
	entry.GasTopUpAmount = gasTopUpAmount(p.config, chain, budget, native)
}

func (p *Planner) nativeGasEstimator(chain string) nativeSweepGasEstimator {
	switch pool := p.pools[chain].(type) {
	case *rpc.Pool:
		if pool == nil {
			return nil
		}
		return pool
	case nativeSweepGasEstimator:
		return pool
	default:
		return nil
	}
}

// toDecimal converts raw units to a float with the token's decimals.
func toDecimal(raw *big.Int, decimals int) float64 {
	value := new(big.Float).SetInt(raw)
	divisor := new(big.Float).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil))
	value.Quo(value, divisor)
	out, _ := value.Float64()
	return out
}
