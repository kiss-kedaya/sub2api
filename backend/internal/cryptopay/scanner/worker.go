package scanner

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"math/rand"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
)

// Shared legacy scanner lock key; distinct from the sweeper's CRYPTOSW key.
// Per-chain workers use scanLockKeyForChain(chain), replayLockKeyForChain(chain),
// and reconcileLockKey so a slow chain never blocks healthy chains.
const scanLockKey int64 = 0x43525950544f5343

// reconcileLockKey serialises pending confirmation retries and credited reorg
// rechecks independently of per-chain forward scans ("CRYPTORC").
const reconcileLockKey int64 = 0x43525950544f5243

func hashLockKey(tag string) int64 {
	sum := sha256.Sum256([]byte(tag))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

// scanLockKeyForChain derives a deterministic PostgreSQL session advisory lock
// key for one chain's forward scan loop, isolating slow/rate-limited chains
// (e.g. Plasma) from healthy chains (BSC/Polygon/Ethereum). BSC retains the
// legacy scanLockKey so rolling upgrades never double-scan BSC while every
// other chain gets its own collision-free per-chain key.
func scanLockKeyForChain(chain string) int64 {
	normalized := strings.ToLower(strings.TrimSpace(chain))
	if normalized == "bsc" {
		return scanLockKey
	}
	return hashLockKey("CRYPTOSC:scan:" + normalized)
}

// replayLockKeyForChain derives a deterministic PostgreSQL session advisory lock
// key for one chain's independent low-priority recent-replay goroutine.
func replayLockKeyForChain(chain string) int64 {
	return hashLockKey("CRYPTOSC:replay:" + strings.ToLower(strings.TrimSpace(chain)))
}

// GuardScanLockKey is the advisory lock of the idle-chain wallet guard scan
// ("CRYPTOSG"). The guard scans only chains that are NOT scanned for deposits,
// with its own cursors and no deposit handler, so it never needs to exclude the
// deposit scan. Sharing one lock made a guard iteration that kept failing on a
// dead chain hold the global lock back to back and starve the deposit scan of
// every chain (pg_locks showed it held 96% of the time).
const GuardScanLockKey int64 = 0x43525950544f5347

// A lagging chain yields between bounded batches so other chains and other
// instances get regular turns. Durable progress always ends at a completed
// batch; the next pass starts at precisely the next unscanned block.
const maxScanBatchesPerChain = 4

// A fixed 30s pass could not finish the head security window plus four batches
// on a chain that was far behind, so every pass timed out before the deposit
// cursor advanced and the chain never caught up (BSC stayed frozen for hours
// while ETH/Polygon, which were only tens of blocks behind, scanned normally).
// The budget is per chain and the pass still yields between batches, so a
// longer ceiling does not starve other chains or other instances.
const maxScanTimePerChain = 90 * time.Second

var ErrScanBusy = errors.New("another payment scan is running")

// ErrInvalidScanChain rejects a scope that includes a chain this worker does not scan.
var ErrInvalidScanChain = errors.New("scan chain must be an enabled EVM chain")

// ChainConfig describes one chain's scan parameters.
type ChainConfig struct {
	Chain         string
	Tokens        []string // contract addresses to watch
	Confirmations uint64
	Decimals      map[string]int // token contract -> decimals
	// MaxRange caps the block span of one eth_getLogs call. Providers differ
	// wildly (public X Layer caps at 100 blocks, others allow thousands), so
	// a chain that needs smaller chunks must be able to say so. 0 = use the
	// worker default.
	MaxRange uint64
	// ScanConcurrency overrides both log-batch and native-block concurrency.
	// Zero retains the automatic per-endpoint limit.
	ScanConcurrency int
	// Native enables mainnet-coin (ETH/BNB) scanning for this chain, which
	// cannot ride the eth_getLogs path: native value transfers exist only in
	// transactions. NativeDecimals is that coin's exponent (18 on both
	// supported chains) and is never guessed.
	Native         bool
	NativeDecimals int
	// NativeSource is how the chain's native coin is discovered. Empty or
	// "blocks" reads every block with full transactions; "txlist" means an
	// address-based poller owns discovery, so this pass must not pay the
	// per-block cost while Native stays on for the allowlist and decimals.
	NativeSource string
	// ScanInterval optionally overrides the worker's periodic scan cadence for
	// this chain. Zero or <= worker interval uses the worker's tick directly.
	ScanInterval time.Duration
	// DisableObserveHead turns off unconfirmed head observation for this chain.
	// False (zero value) keeps observation enabled for backward compatibility.
	DisableObserveHead bool
	// ObserveHeadInterval optionally throttles unconfirmed head observation as a
	// minimum floor across due scan passes. Because observe_head_interval_seconds
	// is global while ScanInterval is per-chain, non-due chains skip head
	// observation too so per-chain ScanInterval overrides still reduce slow-chain
	// RPC load and every instant-credit observation stays paired with that pass's
	// head security window. Zero uses head-change gating on each due tick.
	ObserveHeadInterval time.Duration
	// AddressBatchSize overrides how many addresses go into one eth_getLogs
	// filter (clamped by rpc_limits.max_addresses). Zero keeps the default 200.
	AddressBatchSize int
	// SharedOnly marks a chain scanned solely for shared-address orders (not HD).
	// Head observation is skipped on idle SharedOnly chains when no active orders exist.
	SharedOnly bool
}

// NativeBlockScan reports whether a worker pass must read blocks for native
// value transfers. In txlist mode discovery belongs to the address poller, so
// the expensive per-block read is skipped without disabling native crediting.
func (c ChainConfig) NativeBlockScan() bool {
	return c.Native && c.NativeSource != NativeScanTxList
}

// DepositHandler receives observed transfers (the ledger).
type DepositHandler interface {
	Process(ctx context.Context, t Transfer, decimals int) (bool, error)
	// ProcessPending records a not-yet-confirmed transfer so a later pass
	// can credit it after finality. Must be idempotent.
	ProcessPending(ctx context.Context, t Transfer, decimals int) error
}

// Worker scans all configured EVM chains on an interval.
type Worker struct {
	db        *sql.DB
	pools     map[string]*rpc.Pool
	chains    []ChainConfig
	cursor    *CursorStore
	handler   DepositHandler
	addresses func(ctx context.Context, chain string) ([]string, error)
	interval  time.Duration
	maxRange  uint64
	cancel    context.CancelFunc
	done      chan struct{}
	// onReorg reports a credited deposit whose block was reorged away. The
	// money already moved in our ledger, so a human must reconcile it.
	onReorg func(chain, txHash string)
	// onProvisionalRevoke is tried before onReorg for a credited->reverted
	// transition: an instant credit is clawed back automatically (once), while
	// a confirmation-gated credit still needs manual reconciliation.
	onProvisionalRevoke func(ctx context.Context, chain, txHash string, logIndex int, reason string) (bool, error)
	beforePass          func(context.Context) error
	securityRange       func(context.Context, *EVMScanner, *rpc.Pool, ChainConfig, uint64, uint64) error
	// Live workers replay a bounded recent range to recover late RPC log
	// indexing and recipient assignments racing the ordinary cursor snapshot.
	recentReplay bool
	replayMu     sync.Mutex
	replayedAt   map[string]time.Time
	failureAt    time.Time
	// Per-chain report limiter: one slow chain must not hide another's errors.
	chainFailureAt map[string]time.Time
	// chainPause paces the retries of a chain whose forward scan keeps failing
	// without moving its cursor. Guarded by replayMu.
	chainPause map[string]*chainPause
	// authQuotaPause paces ALL stages (head, outflow security, observeHead,
	// forward, replay) of a chain hitting persistent HTTP 401/403 or quota 429
	// errors up to maxAuthQuotaChainPause (5m). Guarded by replayMu.
	authQuotaPause map[string]*chainPause
	// lockKey is the advisory lock this worker's passes take; zero means the
	// shared scanLockKey. Set before Start and never changed afterwards.
	lockKey int64
	// liveProgress enables the head observation window and the confirmation
	// counter writes. Production workers (positive interval) turn it on.
	liveProgress        bool
	depositScanObserver func(DepositScanObservation)
	// chainScanRound tracks per-chain periodic due-attempt counters (guarded by
	// replayMu) so slower per-chain intervals stay continuous while lock
	// contention or pre-scan failures still break continuity.
	chainScanRound map[string]uint64
	// coverage is the per-pass record of security-scanned blocks. Pending
	// credit is allowed only for blocks this pass proved were security-scanned.
	coverage map[string]*chainCoverage
	// ownWallets returns the operator's own EVM wallet addresses (hot wallet and
	// the gas payer). Native transfers sent from one of them are our own gas
	// top-up, not a user deposit: crediting them would hand a user BNB/ETH for
	// money we moved ourselves, and the deposit list would show a phantom
	// "未入账" row for every sweep we fund.
	ownWallets func(ctx context.Context, chain string) ([]string, error)

	// Configurable replay & recheck tuning (zero values retain legacy defaults).
	recentReplayInterval         time.Duration
	recentReplayWindow           uint64
	recentReplayBatchBlocks      uint64
	recentReplayBudget           time.Duration
	creditedRecheckInterval      time.Duration
	provisionalRecheckInterval   time.Duration
	creditedRecheckWindowMinutes int

	// headGates tracks per-chain head-change gating, observeHead cadence, and
	// per-chain periodic scan cadence. Guarded by replayMu.
	headGates map[string]*chainHeadGate
	// nativeCache caches parsed full-tx blocks for observeHead under NativeScanBlocks.
	nativeCache *nativeBlockCache
	// staleCursorMaxAge skips historical backfill when a chain's persisted
	// cursor has not moved for at least this duration (e.g. a chain disabled
	// for days/weeks and later re-enabled). Zero disables auto fast-forward.
	staleCursorMaxAge time.Duration
	// onCursorFastForward is invoked after the worker fast-forwards a stale
	// cursor so in-process observers (such as node-status speed windows) can
	// discard pre-skip samples.
	onCursorFastForward func(chain string)
	// clock is a test seam; nil falls back to time.Now.
	clock func() time.Time
	// reconcileWakeCh triggers immediate event-driven reconcile passes when
	// head observation, forward discovery, or new block progression occurs.
	reconcileWakeCh chan struct{}
	// securityTips tracks the latest parent-hash-verified continuous head
	// security window per chain so steady-state ticks only scan new delta blocks
	// and immediately fall back to a full-window rescan on any reorg/discontinuity.
	// Guarded by replayMu.
	securityTips map[string]*securityChainTip
	// reconcileErrBackoff backs off individual pending observations ONLY on RPC
	// errors so healthy pending confirmations keep their fast 2s/6s cadence.
	// reconcileChainBackoff backs off an entire failing chain in retryPending so
	// broken chains never monopolize the LIMIT 50 pending page. Guarded by replayMu.
	reconcileErrBackoff   map[string]*reconcileBackoffEntry
	reconcileChainBackoff map[string]*reconcileBackoffEntry
	// chainReplayMu serializes in-process stale-cursor replay cleanup against
	// concurrent runChainRecentReplay on the same chain (M1). Guarded by replayMu.
	chainReplayMu map[string]*sync.Mutex
	// lockSlotMu / activeLocks / lockFreed bound concurrent session advisory
	// locks below db.MaxOpenConnections so Worker.Start never starves business
	// SQL queries on small DB pools (M2).
	lockSlotMu  sync.Mutex
	activeLocks int
	lockFreed   chan struct{}
}

type securityChainTip struct {
	fromBlock uint64
	toBlock   uint64
	toHash    string
	endpoint  string
	checkedAt time.Time
}

type reconcileBackoffEntry struct {
	failures int
	next     time.Time
}

// SetStaleCursorMaxAge configures how old a durable cursor must be before the
// worker skips historical backfill and bootstraps near the confirmed head.
// Zero disables fast-forwarding and keeps legacy catch-up behaviour.
func (w *Worker) SetStaleCursorMaxAge(maxAge time.Duration) {
	if w == nil {
		return
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	w.staleCursorMaxAge = maxAge
}

// SetOnCursorFastForward registers an optional callback invoked after a stale
// cursor fast-forward commits so callers can drop pre-skip rate baselines.
func (w *Worker) SetOnCursorFastForward(fn func(chain string)) {
	if w == nil {
		return
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	w.onCursorFastForward = fn
}

func (w *Worker) notifyCursorFastForward(chain string) {
	if w == nil {
		return
	}
	w.replayMu.Lock()
	fn := w.onCursorFastForward
	w.replayMu.Unlock()
	if fn != nil {
		fn(chain)
	}
}

func (w *Worker) staleCursorAgeLimit() time.Duration {
	if w == nil {
		return 0
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	return w.staleCursorMaxAge
}

func (w *Worker) tracksSecurityGaps() bool {
	return w != nil && w.db != nil && w.handler != nil && w.staleCursorAgeLimit() > 0
}

func (w *Worker) blockInRecordedSecurityGap(chain string, block uint64) bool {
	if block == 0 {
		return false
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.coverage[chain]
	if c == nil || len(c.securityGaps) == 0 {
		return false
	}
	return blockInSecurityGaps(c.securityGaps, block)
}

func (w *Worker) loadSecurityGaps(ctx context.Context, chain string) ([]securityGap, error) {
	if !w.tracksSecurityGaps() || w.securityRange == nil {
		return nil, nil
	}
	gaps, err := w.cursor.loadSecurityGaps(ctx, chain)
	if err == nil {
		w.replayMu.Lock()
		w.chainCoverageLocked(chain).securityGapsLoaded = true
		w.replayMu.Unlock()
	}
	return gaps, err
}

func (w *Worker) recordedSecurityGapsForOverlap(ctx context.Context, chain string, from, to uint64) (bool, []securityGap, error) {
	w.replayMu.Lock()
	var cached []securityGap
	loaded := false
	if c := w.coverage[chain]; c != nil {
		cached = append([]securityGap(nil), c.securityGaps...)
		loaded = c.securityGapsLoaded
	}
	w.replayMu.Unlock()
	if !loaded && w.tracksSecurityGaps() && w.cursor != nil {
		// Cold-start safety (M1): always consult durable security-gaps:<chain>
		// even when securityRange != nil (e.g. inside independent recentReplay).
		dbGaps, err := w.cursor.loadSecurityGaps(ctx, chain)
		if err != nil {
			return false, nil, err
		}
		w.replayMu.Lock()
		c := w.chainCoverageLocked(chain)
		for _, g := range dbGaps {
			c.securityGaps = mergeSecurityGaps(c.securityGaps, g)
		}
		c.securityGapsLoaded = true
		cached = append([]securityGap(nil), c.securityGaps...)
		w.replayMu.Unlock()
	}
	return gapsOverlapRange(cached, from, to), cached, nil
}

func (w *Worker) chainReplaySync(chain string) *sync.Mutex {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if w.chainReplayMu == nil {
		w.chainReplayMu = make(map[string]*sync.Mutex)
	}
	mu := w.chainReplayMu[chain]
	if mu == nil {
		mu = &sync.Mutex{}
		w.chainReplayMu[chain] = mu
	}
	return mu
}

func (w *Worker) hasPendingDeposits(ctx context.Context, chain string) (bool, error) {
	if w == nil || w.db == nil {
		return false, nil
	}
	var has bool
	if err := w.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM deposit_transactions WHERE chain = $1 AND status = 'pending')`,
		chain).Scan(&has); err != nil {
		return false, fmt.Errorf("check pending deposits %s: %w", chain, err)
	}
	return has, nil
}

func (w *Worker) loadCursor(ctx context.Context, chain string, now time.Time) (last uint64, updatedAt time.Time, stale bool, err error) {
	limit := w.staleCursorAgeLimit()
	if limit <= 0 {
		last, err = w.cursor.Load(ctx, chain)
		return last, time.Time{}, false, err
	}
	var found bool
	last, updatedAt, found, err = w.cursor.LoadWithUpdatedAt(ctx, chain)
	if err != nil {
		return 0, time.Time{}, false, err
	}
	if found && last > 0 && !updatedAt.IsZero() && now.Sub(updatedAt) >= limit {
		return last, updatedAt, true, nil
	}
	return last, updatedAt, false, nil
}

const defaultHeadRefreshInterval = 30 * time.Second

type chainHeadGate struct {
	lastObservedHead   uint64
	lastObservedAt     time.Time
	hasObserved        bool
	lastPeriodicScanAt time.Time
}

// SetRecentReplayConfig configures recentReplay cooldown, lookback window and
// per-batch block span. Zero values keep built-in defaults.
func (w *Worker) SetRecentReplayConfig(interval time.Duration, window, batchBlocks uint64) {
	if w == nil {
		return
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	w.recentReplayInterval = interval
	w.recentReplayWindow = window
	w.recentReplayBatchBlocks = batchBlocks
}

// SetRecheckConfig configures recheckCredited minimum intervals (finalized vs
// provisional) and the lookback window in minutes. Zero values keep legacy
// unthrottled/60m defaults.
func (w *Worker) SetRecheckConfig(creditedInterval, provisionalInterval time.Duration, windowMinutes int) {
	if w == nil {
		return
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	w.creditedRecheckInterval = creditedInterval
	w.provisionalRecheckInterval = provisionalInterval
	w.creditedRecheckWindowMinutes = windowMinutes
}

func (w *Worker) now() time.Time {
	if w != nil && w.clock != nil {
		return w.clock()
	}
	return time.Now()
}

func (w *Worker) nativeBlockCache() *nativeBlockCache {
	if w == nil {
		return nil
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if w.nativeCache == nil {
		w.nativeCache = newNativeBlockCache(defaultNativeBlockCacheTTL, defaultNativeBlockCacheMaxEntries, w.clock)
	}
	return w.nativeCache
}

func (w *Worker) headGateLocked(chain string) *chainHeadGate {
	if w.headGates == nil {
		w.headGates = make(map[string]*chainHeadGate)
	}
	g := w.headGates[chain]
	if g == nil {
		g = &chainHeadGate{}
		w.headGates[chain] = g
	}
	return g
}

func (w *Worker) isChainPeriodicDue(chain ChainConfig, now time.Time) bool {
	if chain.ScanInterval <= 0 || chain.ScanInterval <= w.interval {
		return true
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	g := w.headGates[chain.Chain]
	if g == nil || g.lastPeriodicScanAt.IsZero() {
		return true
	}
	return now.Sub(g.lastPeriodicScanAt) >= chain.ScanInterval
}

func (w *Worker) markChainPeriodicScanned(chain string, now time.Time) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	w.headGateLocked(chain).lastPeriodicScanAt = now
}

func (w *Worker) shouldObserveHead(chain ChainConfig, head uint64, now time.Time) (shouldRun, regressed bool) {
	if chain.DisableObserveHead {
		return false, false
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	g := w.headGates[chain.Chain]
	if g == nil || !g.hasObserved {
		return true, false
	}
	if head < g.lastObservedHead {
		return true, true
	}
	minInterval := chain.ObserveHeadInterval
	if minInterval > w.interval && now.Sub(g.lastObservedAt) < minInterval {
		return false, false
	}
	refresh := max(defaultHeadRefreshInterval, minInterval)
	if head == g.lastObservedHead && now.Sub(g.lastObservedAt) < refresh {
		return false, false
	}
	return true, false
}

func (w *Worker) recordHeadObserved(chain string, head uint64, now time.Time) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	g := w.headGateLocked(chain)
	g.hasObserved = true
	g.lastObservedHead = head
	g.lastObservedAt = now
}

type securityCoverageRange struct {
	from uint64
	to   uint64
}

// chainCoverage records, for one chain and one pass, the durable cursor seen
// (every block at or below it already passed securityRange) and the ranges
// whose securityRange call succeeded during this pass.
type chainCoverage struct {
	cursor    uint64
	hasCursor bool
	// securityGaps records exact unscreened block intervals skipped by first-run
	// bootstrap or stale-cursor fast-forward. Blocks inside any recorded gap are
	// never treated as security-covered by cursor position alone, while blocks
	// previously screened outside those gaps retain their coverage.
	securityGaps       []securityGap
	securityGapsLoaded bool
	// startCursor is the first durable cursor this pass saw, so the pass can tell
	// afterwards whether the chain moved forward at all.
	startCursor uint64
	hasStart    bool
	ranges      []securityCoverageRange
	head        uint64
	hasHead     bool
	// observeAuthQuotaFailed records an auth/quota failure from best-effort head
	// observation during this pass so noteChainPass preserves/records the pause
	// even when the forward scan returns nil, without double-counting.
	observeAuthQuotaFailed bool
	// headSecurityAttempted records that scanChainObserved already attempted the
	// head security window during this pass so observeHead does not repeat a
	// failed security scan in the same tick.
	headSecurityAttempted bool
}

type chainHeadSnapshot struct {
	pool    *rpc.Pool
	head    uint64
	hasHead bool
}

func (w *Worker) chainCoverageLocked(chain string) *chainCoverage {
	if w.coverage == nil {
		w.coverage = make(map[string]*chainCoverage)
	}
	c := w.coverage[chain]
	if c == nil {
		c = &chainCoverage{}
		w.coverage[chain] = c
	}
	return c
}

func (w *Worker) markSecurityCovered(chain string, from, to uint64) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.chainCoverageLocked(chain)
	c.ranges = append(c.ranges, securityCoverageRange{from: from, to: to})
}

func (w *Worker) markHeadSecurityAttempted(chain string) {
	w.replayMu.Lock()
	w.chainCoverageLocked(chain).headSecurityAttempted = true
	w.replayMu.Unlock()
}

func (w *Worker) wasHeadSecurityAttempted(chain string) bool {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	return w.coverage[chain] != nil && w.coverage[chain].headSecurityAttempted
}

func (w *Worker) securityRangeCoveredThisPass(chain string, from, to uint64) bool {
	if w.securityRange == nil {
		return true
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.coverage[chain]
	if c == nil {
		return false
	}
	for _, r := range c.ranges {
		if r.from <= from && r.to >= to {
			return true
		}
	}
	return false
}

// resetChainPassCoverage clears per-pass transient coverage for chain only,
// leaving other concurrent chains and durable cursor/security-gap facts intact.
func (w *Worker) resetChainPassCoverage(chain string) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if w.coverage == nil {
		w.coverage = make(map[string]*chainCoverage)
	}
	prev := w.coverage[chain]
	next := &chainCoverage{}
	if prev != nil {
		// Preserve durable cursor & security gaps so concurrent reconcile checks
		// never observe a transient blind spot while this chain starts its pass.
		next.cursor = prev.cursor
		next.hasCursor = prev.hasCursor
		next.securityGaps = append([]securityGap(nil), prev.securityGaps...)
		next.securityGapsLoaded = prev.securityGapsLoaded
		next.head = prev.head
		next.hasHead = prev.hasHead
	}
	w.coverage[chain] = next
}

// wakeReconcile signals the event-driven reconcile loop without blocking.
func (w *Worker) wakeReconcile() {
	if w == nil || w.reconcileWakeCh == nil {
		return
	}
	select {
	case w.reconcileWakeCh <- struct{}{}:
	default:
	}
}

func (w *Worker) noteCursor(chain string, cursor uint64) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.chainCoverageLocked(chain)
	c.cursor, c.hasCursor = cursor, true
	if !c.hasStart {
		c.startCursor, c.hasStart = cursor, true
	}
}

func (w *Worker) noteSecurityGaps(chain string, gaps []securityGap) {
	if len(gaps) == 0 {
		return
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.chainCoverageLocked(chain)
	for _, g := range gaps {
		c.securityGaps = mergeSecurityGaps(c.securityGaps, g)
	}
}

// applySubtractedSecurityGaps removes the newly screened [from, to] range from
// in-memory securityGaps and merges any DB-returned remaining gaps under replayMu
// so concurrent recentReplay fast-forward additions are never clobbered (M1).
func (w *Worker) applySubtractedSecurityGaps(chain string, from, to uint64, remaining []securityGap) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.chainCoverageLocked(chain)
	updated, _ := subtractSecurityGap(c.securityGaps, from, to)
	for _, g := range remaining {
		updated = mergeSecurityGaps(updated, g)
	}
	c.securityGaps = updated
	c.securityGapsLoaded = true
}

func (w *Worker) securityGapsOverlap(chain string, from, to uint64) bool {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.coverage[chain]
	if c == nil || len(c.securityGaps) == 0 {
		return false
	}
	return gapsOverlapRange(c.securityGaps, from, to)
}

func (w *Worker) markObserveAuthQuotaFailed(chain string) {
	w.replayMu.Lock()
	w.chainCoverageLocked(chain).observeAuthQuotaFailed = true
	w.replayMu.Unlock()
}

func (w *Worker) hadObserveAuthQuotaFailure(chain string) bool {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	return w.coverage[chain] != nil && w.coverage[chain].observeAuthQuotaFailed
}

func (w *Worker) noteHead(chain string, head uint64) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.chainCoverageLocked(chain)
	c.head, c.hasHead = head, true
}

func (w *Worker) passHead(chain string) (uint64, bool) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if c := w.coverage[chain]; c != nil && c.hasHead {
		return c.head, true
	}
	return 0, false
}

// securityCovered reports whether block has passed the security range scan:
// it is at or below the durable cursor, or inside a range this pass scanned.
// Head observation records pending rows above the cursor before any security
// scan reached them; those must wait here. Without a security hook nothing is
// gated.
func (w *Worker) securityCovered(chain string, block uint64) bool {
	if w.securityRange == nil {
		return true
	}
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.coverage[chain]
	if c == nil {
		return false
	}
	if c.hasCursor && block <= c.cursor && !blockInSecurityGaps(c.securityGaps, block) {
		return true
	}
	for _, r := range c.ranges {
		if block >= r.from && block <= r.to {
			return true
		}
	}
	return false
}

// confirmationsAt reports blocks built on top of the inclusion block. This
// matches transactionIsFinalForChain, which credits after head-block >= depth.
func confirmationsAt(head, block, required uint64) uint64 {
	if head <= block {
		return 0
	}
	return min(head-block, required)
}

// updatePendingConfirmations only touches a pending row and only when the
// value changed. It is display state: no balance or status depends on it.
func (w *Worker) updatePendingConfirmations(ctx context.Context, chain, txHash string, logIndex int, confirmations uint64) error {
	_, err := w.db.ExecContext(ctx, `UPDATE deposit_transactions SET confirmations = $1
		WHERE chain = $2 AND tx_hash = $3 AND log_index = $4 AND status = 'pending' AND confirmations <> $1`,
		int64(confirmations), chain, strings.ToLower(txHash), logIndex)
	if err != nil {
		return fmt.Errorf("update pending confirmations: %w", err)
	}
	return nil
}

// markCreditedConfirmations writes the chain's requirement once a row is
// credited, so history shows a full counter instead of the stale pending one.
func (w *Worker) markCreditedConfirmations(ctx context.Context, chain ChainConfig, t Transfer) {
	if !w.liveProgress {
		return
	}
	if _, err := w.db.ExecContext(ctx, `UPDATE deposit_transactions SET confirmations = $1
		WHERE chain = $2 AND tx_hash = $3 AND log_index = $4 AND status = 'credited' AND confirmations <> $1`,
		int64(chain.Confirmations), t.Chain, strings.ToLower(t.TxHash), t.LogIndex); err != nil {
		slog.Warn("[cryptopay] credited confirmations not recorded", "chain", t.Chain, "tx", t.TxHash, "cause", rpc.SafeError(err))
	}
}

// scanStageError attributes a per-chain failure to the scan step that produced
// it (security, head, deposit, live or replay). Error() is the unchanged inner
// message, so callers and stored errors see exactly what they saw before.
type scanStageError struct {
	chain    string
	stage    string
	from, to uint64
	err      error
}

func (e *scanStageError) Error() string { return e.err.Error() }
func (e *scanStageError) Unwrap() error { return e.err }

// stageErr tags one error unless an inner step already identified itself.
func stageErr(chain, stage string, from, to uint64, err error) error {
	if err == nil {
		return nil
	}
	var tagged *scanStageError
	if errors.As(err, &tagged) {
		return err
	}
	return &scanStageError{chain: chain, stage: stage, from: from, to: to, err: err}
}

// tagStage labels every untagged leaf of a joined error; tagged parts keep
// their own stage. The rebuilt join has the same message and error chain.
func tagStage(chain, stage string, err error) error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		parts := joined.Unwrap()
		tagged := make([]error, 0, len(parts))
		for _, part := range parts {
			tagged = append(tagged, tagStage(chain, stage, part))
		}
		return errors.Join(tagged...)
	}
	return stageErr(chain, stage, 0, 0, err)
}

// logAttrs exposes only the chain name, block numbers, batch counters and the
// rpc.Failure category with numeric statuses. RPC URLs, node error text and
// keys never reach the log; the cause string is rpc.SafeError.
func (e *scanStageError) logAttrs() []any {
	attrs := []any{"chain", e.chain, "stage", e.stage}
	if e.from != 0 || e.to != 0 {
		attrs = append(attrs, "from", e.from, "to", e.to)
	}
	var logsErr *LogsError
	if errors.As(e.err, &logsErr) {
		attrs = append(attrs, "query_from", logsErr.FromBlock, "query_to", logsErr.ToBlock,
			"batch", logsErr.Batch, "addresses", logsErr.Addresses)
	}
	var failure *rpc.Failure
	switch {
	case errors.As(e.err, &failure):
		attrs = append(attrs, "kind", failure.Kind, "category", failure.Category())
		if failure.HTTPStatus != 0 {
			attrs = append(attrs, "http_status", failure.HTTPStatus)
		}
		if failure.RPCCode != 0 {
			attrs = append(attrs, "rpc_code", failure.RPCCode)
		}
		if failure.Quota {
			attrs = append(attrs, "quota_exhausted", true)
		}
		if failure.Throttled {
			// The 429 is this process's own pacing, not the node's answer.
			attrs = append(attrs, "local_rate_limit", true)
		}
		if failure.SpanLimit != 0 {
			attrs = append(attrs, "span_limit", failure.SpanLimit)
		}
		if failure.TopicLimit != 0 {
			attrs = append(attrs, "topic_limit", failure.TopicLimit)
		}
		if errors.Is(failure, context.DeadlineExceeded) {
			attrs = append(attrs, "timeout", true)
		}
	case errors.Is(e.err, context.DeadlineExceeded):
		attrs = append(attrs, "kind", "timeout", "category", rpc.CategoryTimeout)
	case errors.Is(e.err, context.Canceled):
		attrs = append(attrs, "kind", "canceled", "category", "canceled")
	case errors.Is(e.err, rpc.ErrIndependentEvidence):
		attrs = append(attrs, "kind", "evidence", "category", rpc.CategoryUnknown)
	default:
		attrs = append(attrs, "kind", "other", "category", rpc.CategoryUnknown)
	}
	// The endpoint hostname (never the URL) plus a sanitised node sentence make a
	// transport failure actionable: which node timed out, and what it said.
	if host := rpc.HostOf(e.err); host != "" {
		attrs = append(attrs, "endpoint_host", host)
	}
	if detail := rpc.DetailOf(e.err); detail != "" {
		attrs = append(attrs, "detail", detail)
	}
	// SafeError collapses unknown causes into one generic sentence, which hid a
	// real scan failure for hours. Keep the sanitized sentence for anything that
	// reads it, and carry the underlying text for diagnosis.
	return append(attrs, "cause", rpc.SafeError(e.err), "raw_cause", rawScanCause(e.err))
}

// rawScanCause keeps the underlying error text so a stuck chain can be
// diagnosed. Only endpoint credentials are removed: an RPC key lives in the URL
// path, and journald may travel farther than the machine it was written on.
var scanURLKeyPattern = regexp.MustCompile(`(?i)(/rpc/)[A-Za-z0-9_-]{8,}`)
var scanQueryKeyPattern = regexp.MustCompile(`(?i)(apikey=)[A-Za-z0-9_-]+`)

func rawScanCause(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	text = scanURLKeyPattern.ReplaceAllString(text, "${1}<redacted>")
	text = scanQueryKeyPattern.ReplaceAllString(text, "${1}<redacted>")
	if len(text) > 600 {
		text = text[:600] + "…"
	}
	return text
}

// collectScanFailures splits a pass error into tagged per-chain failures and
// everything else (pending retry, recheck, lock), keeping each subtree whole.
func collectScanFailures(err error, byChain map[string][]*scanStageError, other *[]error) {
	switch e := err.(type) {
	case nil:
		return
	case *scanStageError:
		byChain[e.chain] = append(byChain[e.chain], e)
		return
	case interface{ Unwrap() []error }:
		for _, part := range e.Unwrap() {
			collectScanFailures(part, byChain, other)
		}
		return
	}
	var tagged *scanStageError
	if !errors.As(err, &tagged) {
		*other = append(*other, err)
		return
	}
	collectScanFailures(errors.Unwrap(err), byChain, other)
}

// Security hooks run before every live/backfill range. A wallet-security
// incident still blocks the pass in RunOnce; a transient RPC failure in the
// independent outflow scan must not make an inbound deposit disappear. In the
// latter case the transfer is persisted as pending and only becomes credited
// after the normal pending/recheck path observes the security window.
func (w *Worker) SetSecurityGuards(before func(context.Context) error, scan func(context.Context, *EVMScanner, *rpc.Pool, ChainConfig, uint64, uint64) error) {
	w.beforePass, w.securityRange = before, scan
}

// SetOwnWallets wires the operator's own wallet addresses so a gas top-up we
// send to a deposit address is not read back as that user's deposit. Without it
// every funded sweep leaves a phantom pending deposit in the user's list.
func (w *Worker) SetOwnWallets(fn func(ctx context.Context, chain string) ([]string, error)) {
	if w != nil {
		w.ownWallets = fn
	}
}

// ownAddressSet resolves the operator wallet set once per scanned range. A
// lookup failure is not fatal: the scan still reports what it found, and the
// next pass retries. Treating it as fatal would stall the cursor on a problem
// that has nothing to do with the blocks being read.
func (w *Worker) ownAddressSet(ctx context.Context, chain string) map[string]struct{} {
	if w == nil || w.ownWallets == nil {
		return nil
	}
	addrs, err := w.ownWallets(ctx, chain)
	if err != nil {
		slog.Warn("[cryptopay] own wallet list unavailable; native transfers credited as deposits",
			"chain", chain, "cause", rpc.SafeError(err))
		return nil
	}
	if len(addrs) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(addrs))
	for _, addr := range addrs {
		if trimmed := strings.ToLower(strings.TrimSpace(addr)); trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	return set
}

// isOwnTransfer reports whether a transfer is our own native movement, which is
// the gas top-up funding a sweep rather than a user deposit.
func isOwnTransfer(own map[string]struct{}, transfer Transfer) bool {
	if len(own) == 0 || !transfer.Native {
		return false
	}
	_, self := own[strings.ToLower(transfer.From)]
	return self
}

// SetReorgNotifier wires the alert for reorged credited deposits.
func (w *Worker) SetReorgNotifier(fn func(chain, txHash string)) {
	if w != nil {
		w.onReorg = fn
	}
}

// SetProvisionalRevokeNotifier wires the automatic claw-back performed when an
// instant (0-confirmation) credit is invalidated by a reorg or a failed /
// replaced transaction. The callback is idempotent and owns the only balance
// movement: returning true means the credit was revoked (or already had been)
// and the legacy admin-only alert must not fire again.
func (w *Worker) SetProvisionalRevokeNotifier(fn func(ctx context.Context, chain, txHash string, logIndex int, reason string) (bool, error)) {
	if w != nil {
		w.onProvisionalRevoke = fn
	}
}

// provisionalCreditHandler is implemented by a ledger that supports instant
// credit. A worker without it keeps the confirmation-gated behaviour.
type provisionalCreditHandler interface {
	ProcessProvisional(ctx context.Context, t Transfer, decimals int) (bool, error)
}

// headConfirmingObserver is an optional hook implemented by handlers (such as
// shared-address order matching) that track verified unconfirmed transfers as
// "confirming" without issuing provisional balance credit, refresh confirmation
// progress, sync reorg-reincluded log indices, and release confirming state on revert.
type headConfirmingObserver interface {
	ObserveVerifiedUnconfirmed(ctx context.Context, t Transfer, decimals int, confirmations, required uint64) error
	UpdateConfirmingProgress(ctx context.Context, chain, txHash string, logIndex int, confirmations, required uint64) error
	OnPendingReverted(ctx context.Context, chain, txHash string, logIndex int, reason string) error
	OnPendingReincluded(ctx context.Context, chain, txHash string, oldLogIndex, newLogIndex int, blockNumber uint64, blockHash string, blockTS time.Time) error
	TracksSharedTransfer(ctx context.Context, chain, to string) bool
	ShouldObserveSharedHead(ctx context.Context, chain string) bool
}

// sharedFinalityRequirements is an optional hook allowing shared-address handlers
// to enforce chain-minimum confirmation depth even when HD mode sets confirmations=0
// while shared orders are draining.
type sharedFinalityRequirements interface {
	SharedRequiredConfirmations(chain string) uint64
}

func (w *Worker) effectiveConfirmationsForTransfer(chain ChainConfig, isShared bool) uint64 {
	conf := chain.Confirmations
	if isShared {
		if reqProvider, ok := w.handler.(sharedFinalityRequirements); ok {
			if req := reqProvider.SharedRequiredConfirmations(chain.Chain); req > conf {
				conf = req
			}
		}
	}
	return conf
}

// NewWorker builds the scan loop. addresses returns the watched recipient
// list per chain (cached by the caller).
func NewWorker(
	db *sql.DB,
	pools map[string]*rpc.Pool,
	chains []ChainConfig,
	cursor *CursorStore,
	handler DepositHandler,
	addresses func(ctx context.Context, chain string) ([]string, error),
	interval time.Duration,
	maxRange uint64,
) *Worker {
	recentReplay := interval > 0
	if interval <= 0 {
		interval = 15 * time.Second
	}
	if maxRange == 0 {
		maxRange = 2000
	}
	return &Worker{
		db:    db,
		pools: pools, chains: chains, cursor: cursor, handler: handler,
		addresses: addresses, interval: interval, maxRange: maxRange,
		done:            make(chan struct{}),
		recentReplay:    recentReplay,
		liveProgress:    recentReplay,
		reconcileWakeCh: make(chan struct{}, 1),
	}
}

// decimalToRawUnits converts a NUMERIC string into raw token units.
func decimalToRawUnits(value string, decimals int) (*big.Int, error) {
	value = strings.TrimSpace(value)
	if decimals < 0 || decimals > 255 {
		return nil, fmt.Errorf("invalid token decimals %d", decimals)
	}
	parts := strings.SplitN(value, ".", 2)
	whole := parts[0]
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
	}
	if len(frac) > decimals {
		if strings.Trim(frac[decimals:], "0") != "" {
			return nil, fmt.Errorf("amount %q exceeds token precision", value)
		}
		frac = frac[:decimals]
	}
	for len(frac) < decimals {
		frac += "0"
	}
	raw, ok := new(big.Int).SetString(whole+frac, 10)
	if !ok || raw.Sign() < 0 {
		return nil, fmt.Errorf("invalid decimal %q", value)
	}
	return raw, nil
}

// Start begins the loop in the background.
func (w *Worker) Start() {
	if w == nil || w.cancel != nil || mode.ReadOnly() {
		return
	}
	w.recentReplay = true
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	go w.run(ctx)
}

// Stop halts the loop and waits for it to finish.
func (w *Worker) Stop() {
	if w == nil || w.cancel == nil {
		return
	}
	w.cancel()
	<-w.done
}

func (w *Worker) run(ctx context.Context) {
	defer close(w.done)
	if w.reconcileWakeCh == nil {
		w.reconcileWakeCh = make(chan struct{}, 1)
	}
	var wg sync.WaitGroup
	// Spawn one independent forward-scan goroutine per chain so a slow or
	// rate-limited chain (e.g. Plasma) never stalls healthy chains (BSC/Polygon/ETH).
	for _, chain := range w.chains {
		c := chain
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.runChainLoop(ctx, c)
		}()
		// Separate recentReplay from the forward scan hot path into an
		// independent low-priority background goroutine with its own lock key.
		if w.recentReplay && w.handler != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w.runChainReplayLoop(ctx, c)
			}()
		}
	}
	// Dedicated event-driven reconcile goroutine: wakes in milliseconds via
	// reconcileWakeCh (cap 1) with a periodic fallback ticker.
	if w.handler != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.runReconcileLoop(ctx)
		}()
	}
	wg.Wait()
}

func (w *Worker) runChainLoop(ctx context.Context, chain ChainConfig) {
	interval := w.interval
	if chain.ScanInterval > 0 {
		interval = chain.ScanInterval
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	w.scanSingleChainPeriodic(ctx, chain)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.scanSingleChainPeriodic(ctx, chain)
		}
	}
}

func (w *Worker) runChainReplayLoop(ctx context.Context, chain ChainConfig) {
	interval := w.recentReplayIntervalDuration()
	if interval <= 0 {
		interval = defaultRecentReplayInterval
	}
	// Let the initial forward scan grab the first turn cleanly.
	initialDelay := min(interval, 2*time.Second)
	timer := time.NewTimer(initialDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		passCtx, cancel := context.WithTimeout(ctx, maxScanTimePerChain)
		if err := w.runChainRecentReplay(passCtx, chain); err != nil && !errors.Is(err, ErrScanBusy) && !errors.Is(err, mode.ErrReadOnly) && ctx.Err() == nil {
			w.reportScanFailure(err)
		}
		cancel()
		nextInterval := w.recentReplayIntervalDuration()
		if nextInterval <= 0 {
			nextInterval = defaultRecentReplayInterval
		}
		timer.Reset(nextInterval)
	}
}

func (w *Worker) runReconcileLoop(ctx context.Context) {
	interval := w.interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	runOnce := func() {
		passCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := w.runLockedReconcile(passCtx); err != nil && !errors.Is(err, ErrScanBusy) && !errors.Is(err, mode.ErrReadOnly) && ctx.Err() == nil {
			w.reportScanFailure(err)
		}
	}
	// Wait for either the first chain scan's millisecond wakeReconcile() signal
	// or the periodic fallback ticker so reconcile never races chain startup.
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.reconcileWakeCh:
			runOnce()
		case <-ticker.C:
			runOnce()
		}
	}
}

func (w *Worker) scanSingleChainPeriodic(parent context.Context, chain ChainConfig) {
	if w == nil || parent.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, scanPassDeadline)
	defer cancel()
	ctx = context.WithValue(ctx, periodicPassKey{}, true)
	ctx = context.WithValue(ctx, skipInlineReplayKey{}, true)
	observe := w.depositScanObserver != nil
	if err := w.runSingleChainPass(ctx, chain, 0, observe); err != nil && !errors.Is(err, ErrScanBusy) && !errors.Is(err, mode.ErrReadOnly) && parent.Err() == nil {
		if isRateLimitedScan(err) {
			select {
			case <-parent.Done():
				return
			case <-time.After(scanRateLimitRoundBackoff):
			}
			retryState := &rateLimitRetryState{}
			retryCtx := context.WithValue(ctx, rateLimitRetryKey{}, retryState)
			retried := w.runSingleChainPass(retryCtx, chain, 0, observe)
			if parent.Err() != nil {
				return
			}
			if retried == nil || errors.Is(retried, ErrScanBusy) || errors.Is(retried, mode.ErrReadOnly) {
				return
			}
			err = retried
		}
		w.reportScanFailure(err)
	}
}

// skipInlineReplayKey separates recentReplay from the forward-scan hot path
// when the independent per-chain replay goroutine owns replay execution.
type skipInlineReplayKey struct{}

func shouldSkipInlineReplay(ctx context.Context) bool {
	return ctx != nil && ctx.Value(skipInlineReplayKey{}) != nil
}

// passSecurityCheckedKey marks a pass context after beforePass (or an earlier
// security check in the same pass) already validated wallet.CheckSecurity, so
// per-batch outflow scans do not repeat CheckSecurity redundantly.
type passSecurityCheckedKey struct{}

// WithPassSecurityChecked annotates ctx to indicate wallet.CheckSecurity already
// succeeded during the current scan pass.
func WithPassSecurityChecked(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	return context.WithValue(ctx, passSecurityCheckedKey{}, true)
}

// IsPassSecurityChecked reports whether wallet.CheckSecurity already succeeded
// during the current scan pass.
func IsPassSecurityChecked(ctx context.Context) bool {
	return ctx != nil && ctx.Value(passSecurityCheckedKey{}) != nil
}

// periodicPassKey marks the context of a timer-driven pass. Only those passes
// are paced by a chain's failure backoff: a manual scan or backfill is an
// operator asking to try now, and always runs.
type periodicPassKey struct{}

// rateLimitRetryKey marks scanAll's immediate retry after a 429 rate limit so
// chains with ScanInterval > w.interval are retried once instead of being
// skipped by periodic interval gating, and tracks which chains actually ran on
// the retry pass so errors from skipped chains are never dropped.
type rateLimitRetryKey struct{}

type rateLimitRetryState struct {
	mu             sync.Mutex
	retriedChains  map[string]bool
	ranMaintenance bool
}

func (s *rateLimitRetryState) markRetried(chain string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.retriedChains == nil {
		s.retriedChains = make(map[string]bool)
	}
	s.retriedChains[chain] = true
	s.mu.Unlock()
}

func (s *rateLimitRetryState) wasRetried(chain string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retriedChains[chain]
}

func (s *rateLimitRetryState) markMaintenanceRan() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.ranMaintenance = true
	s.mu.Unlock()
}

func (s *rateLimitRetryState) maintenanceRan() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ranMaintenance
}

func isPeriodicPass(ctx context.Context) bool {
	return ctx != nil && ctx.Value(periodicPassKey{}) != nil
}

func isRateLimitedRetry(ctx context.Context) bool {
	return ctx != nil && ctx.Value(rateLimitRetryKey{}) != nil
}

func rateLimitRetryFromContext(ctx context.Context) *rateLimitRetryState {
	if ctx == nil {
		return nil
	}
	state, ok := ctx.Value(rateLimitRetryKey{}).(*rateLimitRetryState)
	if !ok {
		return nil
	}
	return state
}

// chainPause is the retry gate of one chain after consecutive stalled passes.
type chainPause struct {
	failures int
	next     time.Time
}

// maxChainPause caps how long a stalled chain's forward scan is left alone.
const maxChainPause = time.Minute

// maxAuthQuotaChainPause caps backoff for chains failing with persistent
// CategoryAuthConfig (401/403) or provider quota exhaustion (402/429 quota),
// throttling head, outflow security, observeHead and forward probes together.
const (
	authQuotaPauseBaseDelay = 30 * time.Second
	maxAuthQuotaChainPause  = 5 * time.Minute
)

// isAuthOrQuotaError reports whether err (or any wrapped/joined leaf) is a
// persistent endpoint auth/config refusal (401/403) or exhausted provider quota.
func isAuthOrQuotaError(err error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, inner := range joined.Unwrap() {
			if isAuthOrQuotaError(inner) {
				return true
			}
		}
		return false
	}
	if inner := errors.Unwrap(err); inner != nil && isAuthOrQuotaError(inner) {
		return true
	}
	var failure *rpc.Failure
	if errors.As(err, &failure) {
		return failure.Quota || failure.Category() == rpc.CategoryAuthConfig
	}
	return false
}

// authQuotaPauseDelay backs off persistent auth/quota failures from 30s up to
// maxAuthQuotaChainPause (5m) with +-20% jitter.
func authQuotaPauseDelay(failures int) time.Duration {
	if failures <= 0 {
		return 0
	}
	delay := authQuotaPauseBaseDelay
	for i := 1; i < failures && delay < maxAuthQuotaChainPause; i++ {
		delay *= 2
	}
	if delay > maxAuthQuotaChainPause {
		delay = maxAuthQuotaChainPause
	}
	jitter := time.Duration(rand.Int63n(int64(delay)/5*2+1)) - delay/5
	return delay + jitter
}

type authQuotaPausedError struct {
	failures int
	wait     time.Duration
}

func (e *authQuotaPausedError) Error() string {
	return fmt.Sprintf("chain scan paused after %d consecutive auth/quota failures; next probe in %s", e.failures, e.wait.Round(time.Second))
}

func (w *Worker) authQuotaPauseState(chain string, now time.Time) (*authQuotaPausedError, bool) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	st := w.authQuotaPause[chain]
	if st == nil || !now.Before(st.next) {
		return nil, false
	}
	return &authQuotaPausedError{failures: st.failures, wait: st.next.Sub(now)}, true
}

func (w *Worker) noteAuthQuotaFailure(chain string, now time.Time) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if w.authQuotaPause == nil {
		w.authQuotaPause = make(map[string]*chainPause)
	}
	st := w.authQuotaPause[chain]
	if st == nil {
		st = &chainPause{}
		w.authQuotaPause[chain] = st
	}
	st.failures++
	st.next = now.Add(authQuotaPauseDelay(st.failures))
	if st.failures == 1 || st.failures == 2 || st.failures%10 == 0 {
		slog.Warn("[cryptopay] chain hit auth/quota failure; throttling head/outflow/forward probes",
			"chain", chain, "consecutive_auth_quota_failures", st.failures, "next_probe_in", st.next.Sub(now).Round(time.Second).String())
	}
}

func (w *Worker) clearAuthQuotaPause(chain string) {
	w.replayMu.Lock()
	delete(w.authQuotaPause, chain)
	w.replayMu.Unlock()
}

// chainPauseDelay is how long a chain's forward scan waits before the next
// timer-driven attempt after `failures` consecutive passes that needed to move
// the cursor and did not.
//
// Why it exists: a forward attempt costs a full set of eth_getLogs batches and
// every failing call is tried on the pool's nodes, one tick (5s) after the last.
// Public RPC providers meter daily requests, so a chain that cannot make
// progress retries itself out of every free allowance within hours and then
// stays down until the provider resets the counter - the half-day Polygon
// stalls. Spacing the retries keeps the allowance for the moment the nodes
// recover.
//
// The first failure is not delayed: scanAll already repeats a rate-limited pass
// once after a short wait, and a single blip should cost one retry, not a pause.
func chainPauseDelay(failures int, interval time.Duration) time.Duration {
	if failures <= 1 {
		return 0
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	// failures=2 waits one interval, then 2x, 4x, ... up to the cap.
	delay := interval
	for i := 2; i < failures && delay < maxChainPause; i++ {
		delay *= 2
	}
	if delay > maxChainPause {
		delay = maxChainPause
	}
	// +-20% so chains that failed together do not retry in lockstep.
	jitter := time.Duration(rand.Int63n(int64(delay)/5*2+1)) - delay/5
	return delay + jitter
}

// chainPausedError is what a timer pass reports for the forward stage of a chain
// whose recent attempts all failed: the attempt was skipped on purpose. Only the
// forward range and the replay behind it wait. The head security window, head
// observation and the coverage record still run every pass, so a deposit made
// during the stall is still seen as pending and can still be credited once a
// security scan covers it.
type chainPausedError struct {
	failures int
	wait     time.Duration
}

func (e *chainPausedError) Error() string {
	return fmt.Sprintf("forward scan paused after %d consecutive stalled passes; next attempt in %s", e.failures, e.wait.Round(time.Second))
}

// forwardPause reports whether the forward scan of chain is paused right now.
func (w *Worker) forwardPause(chain string, now time.Time) (*chainPausedError, bool) {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	st := w.chainPause[chain]
	if st == nil || !now.Before(st.next) {
		return nil, false
	}
	return &chainPausedError{failures: st.failures, wait: st.next.Sub(now)}, true
}

// headStageFailed reports whether err contains a failed head lookup: the chain
// could not even learn where it stands.
func headStageFailed(err error) bool {
	byChain := make(map[string][]*scanStageError)
	var other []error
	collectScanFailures(err, byChain, &other)
	for _, failures := range byChain {
		for _, failure := range failures {
			if failure.stage == "head" {
				return true
			}
		}
	}
	return false
}

// forwardStalled reports whether this pass needed to move the durable cursor of
// chain and did not: confirmed blocks were waiting beyond the cursor it started
// from, and it ended where it began. Whatever failed - the deposit batches, a
// batch-level security scan, a timeout - is irrelevant; the cursor is what users'
// deposits wait for.
func (w *Worker) forwardStalled(chain ChainConfig) bool {
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	c := w.coverage[chain.Chain]
	if c == nil || !c.hasStart || !c.hasHead || c.head <= chain.Confirmations {
		return false
	}
	if c.startCursor >= c.head-chain.Confirmations {
		return false // nothing was waiting
	}
	return !c.hasCursor || c.cursor <= c.startCursor
}

// noteChainPass records the outcome of one timer-driven pass of chain. A pass
// that moved the cursor, found nothing to move, or failed in stages that leave
// the cursor free clears the pause; one that needed to move it and could not
// extends the pause. A pass whose forward scan was itself skipped, or that never
// got past the head lookup, is neither.
func (w *Worker) noteChainPass(chain ChainConfig, scanErr error, now time.Time) {
	var authPaused *authQuotaPausedError
	if errors.As(scanErr, &authPaused) {
		return
	}
	if isAuthOrQuotaError(scanErr) || w.hadObserveAuthQuotaFailure(chain.Chain) {
		w.noteAuthQuotaFailure(chain.Chain, now)
		return
	}
	var skipped *chainPausedError
	if errors.As(scanErr, &skipped) {
		return
	}
	// A pass that could not even read the chain head never reached the forward scan,
	// and the head stage is not paced by this gate. It says nothing about the forward
	// scan: counting it as a stall renewed the pause on every rate limited head call
	// (about one a minute on the free Polygon nodes), so the pause never lapsed and the
	// forward scan starved for hours. Leave the pause exactly as it is.
	if scanErr != nil && headStageFailed(scanErr) {
		return
	}
	w.clearAuthQuotaPause(chain.Chain)
	blocked := scanErr != nil && w.forwardStalled(chain)
	w.replayMu.Lock()
	defer w.replayMu.Unlock()
	if !blocked {
		delete(w.chainPause, chain.Chain)
		return
	}
	if w.chainPause == nil {
		w.chainPause = make(map[string]*chainPause)
	}
	st := w.chainPause[chain.Chain]
	if st == nil {
		st = &chainPause{}
		w.chainPause[chain.Chain] = st
	}
	st.failures++
	st.next = now.Add(chainPauseDelay(st.failures, w.interval))
	if st.failures == 2 || st.failures%10 == 0 {
		slog.Warn("[cryptopay] chain forward scan keeps stalling; pacing its retries to spare the RPC allowance",
			"chain", chain.Chain, "consecutive_stalled_passes", st.failures, "next_attempt_in", st.next.Sub(now).Round(time.Second).String())
	}
}

// scanPassDeadline bounds one whole pass. Without it a single hung RPC call
// keeps the pass (and therefore the scan session lock) forever, every later
// tick answers ErrScanBusy, and the chain stops advancing until the process is
// restarted. The budget is deliberately larger than the per-chain allowance so
// a normal backlog still finishes.
const scanPassDeadline = 15 * time.Minute

func (w *Worker) scanAll(parent context.Context) {
	if w == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, scanPassDeadline)
	defer cancel()
	ctx = context.WithValue(ctx, periodicPassKey{}, true)
	if err := w.runPeriodicPass(ctx); err != nil && !errors.Is(err, ErrScanBusy) && !errors.Is(err, mode.ErrReadOnly) && parent.Err() == nil {
		// A node rate limit says nothing about the block range: the same pass
		// succeeds once the burst has drained. Waiting out one backoff keeps the
		// cursor moving inside the tick instead of losing the whole interval —
		// repeated 429s across ticks are what left the BSC cursor parked for
		// hours while the other chains advanced.
		if isRateLimitedScan(err) {
			select {
			case <-parent.Done():
				return
			case <-time.After(scanRateLimitRoundBackoff):
			}
			retryState := &rateLimitRetryState{}
			retryCtx := context.WithValue(ctx, rateLimitRetryKey{}, retryState)
			retried := w.runPeriodicPass(retryCtx)
			if parent.Err() != nil {
				return
			}
			// Retain first-attempt per-chain failures for chains skipped by the
			// immediate retry (for example, a slower ScanInterval chain whose
			// non-429 failure already recorded its scan time). Clear a chain's
			// retained failure only when that chain was actually retried.
			firstByChain := make(map[string][]*scanStageError)
			var firstOther []error
			collectScanFailures(err, firstByChain, &firstOther)
			var retained []error
			retainedChains := make([]string, 0, len(firstByChain))
			for chain := range firstByChain {
				if !retryState.wasRetried(chain) {
					retainedChains = append(retainedChains, chain)
				}
			}
			sort.Strings(retainedChains)
			for _, chain := range retainedChains {
				for _, failure := range firstByChain[chain] {
					retained = append(retained, failure)
				}
			}
			if !retryState.maintenanceRan() {
				retained = append(retained, firstOther...)
			}
			if retried != nil && !errors.Is(retried, ErrScanBusy) && !errors.Is(retried, mode.ErrReadOnly) {
				retained = append(retained, retried)
			}
			if len(retained) == 0 {
				return
			}
			err = errors.Join(retained...)
		}
		w.reportScanFailure(err)
	}
	if ctx.Err() != nil && parent.Err() == nil {
		slog.Error("[cryptopay] scan pass exceeded its deadline; session lock released", "deadline", scanPassDeadline.String())
	}
}

// scanRateLimitRoundBackoff is how long one pass waits before repeating a round
// that a node throttled. Short enough to stay inside the scan interval, long
// enough for a per-second budget to refill. A var so tests do not sleep.
var scanRateLimitRoundBackoff = 3 * time.Second

// isRateLimitedScan reports whether any failure in err is an HTTP/RPC 429.
func isRateLimitedScan(err error) bool {
	if err == nil {
		return false
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, inner := range joined.Unwrap() {
			if isRateLimitedScan(inner) {
				return true
			}
		}
		return false
	}
	var failure *rpc.Failure
	if errors.As(err, &failure) {
		// A refusal by this process's own pacing (Throttled) or an exhausted
		// provider daily/monthly quota (Quota) is not a short burst limit:
		// repeating the whole pass 3s later only burns more refusals, so leave
		// it to the endpoint/chain backoff.
		return !failure.Throttled && !failure.Quota && (failure.HTTPStatus == http.StatusTooManyRequests || failure.RPCCode == 429)
	}
	return false
}

// reportScanFailure keeps failures visible at error-only production logging.
// Each chain has its own one-minute limiter and names the failing stage, so a
// stuck BSC cursor is distinguishable from a healthy ETH pass.
func (w *Worker) reportScanFailure(err error) {
	byChain := make(map[string][]*scanStageError)
	var other []error
	collectScanFailures(err, byChain, &other)
	now := time.Now()
	w.replayMu.Lock()
	if w.chainFailureAt == nil {
		w.chainFailureAt = make(map[string]time.Time)
	}
	reportChains := make([]string, 0, len(byChain))
	for chain := range byChain {
		if now.Sub(w.chainFailureAt[chain]) >= time.Minute {
			w.chainFailureAt[chain] = now
			reportChains = append(reportChains, chain)
		}
	}
	reportOther := len(other) > 0 && now.Sub(w.failureAt) >= time.Minute
	if reportOther {
		w.failureAt = now
	}
	w.replayMu.Unlock()
	sort.Strings(reportChains)
	for _, chain := range reportChains {
		for _, failure := range byChain[chain] {
			slog.Error("[cryptopay] payment scan incomplete; retrying without skipping blocks", failure.logAttrs()...)
		}
	}
	if reportOther {
		slog.Error("[cryptopay] payment scan incomplete; retrying without skipping blocks", "cause", rpc.SafeError(errors.Join(other...)), "raw_cause", rawScanCause(errors.Join(other...)))
	}
}

// DepositScanObservation contains the existing per-chain evidence from one
// periodic, lock-held payment scan. It is an internal observation, not a DTO.
type DepositScanObservation struct {
	Chain           string
	Round           uint64
	At              time.Time
	ConfirmedHead   uint64
	CursorBefore    uint64
	Cursor          uint64
	CanMeasure      bool
	ForwardFailed   bool
	NearHeadScanned bool
	Failed          bool
}

// SetDepositScanObserver installs a nonblocking observer before Start.
func (w *Worker) SetDepositScanObserver(observer func(DepositScanObservation)) {
	w.depositScanObserver = observer
}

func (w *Worker) runPeriodicPass(ctx context.Context) error {
	if w.depositScanObserver == nil {
		return w.RunOnce(ctx)
	}
	return w.runOnceFrom(ctx, 0, true)
}

// RunOnce executes the complete background pass, including pending confirmations
// and reorg checks, under the same shared session lock. Manual callers receive
// failures rather than a false completion response.
func (w *Worker) RunOnce(ctx context.Context) (err error) {
	return w.RunOnceFrom(ctx, 0)
}

// ScanChains resolves an optional allowlist without mutating the live worker.
// Unknown names fail closed, including chains that only have an RPC configured.
func (w *Worker) ScanChains(scope ...string) ([]ChainConfig, error) {
	if w == nil {
		return nil, ErrInvalidScanChain
	}
	if len(scope) == 0 {
		return append([]ChainConfig(nil), w.chains...), nil
	}
	var selected []ChainConfig
	seen := make(map[string]bool, len(scope))
	for _, name := range scope {
		chain, ok := w.chainConfig(name)
		if !ok {
			return nil, ErrInvalidScanChain
		}
		if !seen[name] {
			selected = append(selected, chain)
			seen[name] = true
		}
	}
	return selected, nil
}

// RunOnceFrom permits a bounded, explicitly authorized backfill. An optional
// scope limits discovery and maintenance; a rewind requires exactly one chain.
// Rewinding reuses the ledger's unique transfer identity.
func (w *Worker) RunOnceFrom(ctx context.Context, fromBlock uint64, scope ...string) error {
	return w.runOnceFrom(ctx, fromBlock, false, scope...)
}

func (w *Worker) runOnceFrom(ctx context.Context, fromBlock uint64, observePeriodic bool, scope ...string) (err error) {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	chains, err := w.ScanChains(scope...)
	if err != nil {
		return err
	}
	if fromBlock != 0 && len(chains) != 1 {
		return fmt.Errorf("historical scan requires exactly one configured chain")
	}
	periodic := isPeriodicPass(ctx)
	passNow := w.now()
	dueChains := make([]ChainConfig, 0, len(chains))
	var dueRounds map[string]uint64
	if observePeriodic && fromBlock == 0 && w.handler != nil {
		dueRounds = make(map[string]uint64, len(chains))
	}
	for _, chain := range chains {
		due := !periodic || fromBlock != 0 || w.isChainPeriodicDue(chain, passNow)
		if !due {
			continue
		}
		dueChains = append(dueChains, chain)
		if dueRounds != nil {
			// Advance the chain's periodic attempt counter before lock acquisition
			// so contended or pre-scan-failed ticks break continuity for due chains
			// while intentionally unscheduled chains keep consecutive rounds.
			w.replayMu.Lock()
			if w.chainScanRound == nil {
				w.chainScanRound = make(map[string]uint64, len(chains))
			}
			w.chainScanRound[chain.Chain]++
			dueRounds[chain.Chain] = w.chainScanRound[chain.Chain]
			w.replayMu.Unlock()
		}
	}
	if w != nil && w.beforePass != nil {
		if err := w.beforePass(ctx); err != nil {
			return err
		}
		ctx = WithPassSecurityChecked(ctx)
	}
	// Run due chains concurrently, each under its own per-chain PG advisory lock
	// (scanLockKeyForChain(chain)) so one slow/rate-limited chain never stalls
	// healthy chains. Bound concurrency by DB connection headroom so tiny test
	// pools (MaxOpenConns=2) never deadlock while production runs all chains in parallel.
	chainErrs := make([]error, len(dueChains))
	chainBusy := make([]bool, len(dueChains))
	runChainIdx := func(i int) {
		chain := dueChains[i]
		round := uint64(0)
		if dueRounds != nil {
			round = dueRounds[chain.Chain]
		}
		runErr := w.runLockedChainPass(ctx, chain, fromBlock, passNow, periodic, round)
		if errors.Is(runErr, ErrScanBusy) {
			chainBusy[i] = true
		}
		chainErrs[i] = runErr
	}
	maxConc := len(dueChains)
	if w != nil && w.db != nil {
		if maxOpen := w.db.Stats().MaxOpenConnections; maxOpen > 0 {
			// Each locked chain pins 1 session connection plus needs >=1 query conn.
			maxConc = min(maxConc, max(1, maxOpen-1))
		}
	}
	if maxConc <= 1 {
		for i := range dueChains {
			if ctx.Err() != nil {
				chainErrs[i] = ctx.Err()
				break
			}
			runChainIdx(i)
		}
	} else {
		sem := make(chan struct{}, maxConc)
		var wg sync.WaitGroup
		for i := range dueChains {
			if ctx.Err() != nil {
				chainErrs[i] = ctx.Err()
				continue
			}
			sem <- struct{}{}
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				defer func() { <-sem }()
				runChainIdx(idx)
			}(i)
		}
		wg.Wait()
	}

	allChainsBusy := len(dueChains) > 0
	var errs []error
	for i, cErr := range chainErrs {
		if !chainBusy[i] {
			allChainsBusy = false
		}
		if cErr != nil && !errors.Is(cErr, ErrScanBusy) {
			errs = append(errs, cErr)
		}
	}
	if ctx.Err() != nil && len(errs) == 0 && !allChainsBusy {
		return ctx.Err()
	}

	retryState := rateLimitRetryFromContext(ctx)
	reconcileBusy := false
	if ctx.Err() == nil && !allChainsBusy && (fromBlock == 0 || len(errs) == 0) {
		recErr := w.runLockedReconcile(ctx, scope...)
		if errors.Is(recErr, ErrScanBusy) {
			reconcileBusy = true
		} else {
			retryState.markMaintenanceRan()
			if recErr != nil {
				errs = append(errs, recErr)
			}
		}
	}
	if len(errs) == 0 && (allChainsBusy || (len(dueChains) == 0 && reconcileBusy)) {
		return ErrScanBusy
	}
	return errors.Join(errs...)
}

// runSingleChainPass runs one periodic pass for a single chain in its dedicated
// background goroutine, holding ONLY scanLockKeyForChain(chain).
func (w *Worker) runSingleChainPass(ctx context.Context, chain ChainConfig, fromBlock uint64, observePeriodic bool) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	passNow := w.now()
	periodic := isPeriodicPass(ctx)
	var round uint64
	if observePeriodic && fromBlock == 0 && w.handler != nil {
		w.replayMu.Lock()
		if w.chainScanRound == nil {
			w.chainScanRound = make(map[string]uint64, len(w.chains))
		}
		w.chainScanRound[chain.Chain]++
		round = w.chainScanRound[chain.Chain]
		w.replayMu.Unlock()
	}
	if w != nil && w.beforePass != nil {
		if err := w.beforePass(ctx); err != nil {
			return err
		}
		ctx = WithPassSecurityChecked(ctx)
	}
	return w.runLockedChainPass(ctx, chain, fromBlock, passNow, periodic, round)
}

func (w *Worker) runLockedChainPass(ctx context.Context, chain ChainConfig, fromBlock uint64, passNow time.Time, periodic bool, round uint64) (err error) {
	release, err := w.tryAdvisoryLock(ctx, w.chainScanLockKey(chain.Chain))
	if err != nil {
		return err
	}
	if release == nil {
		return ErrScanBusy
	}
	defer func() { err = errors.Join(err, release()) }()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if fromBlock != 0 {
		if err := w.prepareManualRewindCursor(ctx, chain, fromBlock, passNow); err != nil {
			return err
		}
	}
	w.resetChainPassCoverage(chain.Chain)
	retryState := rateLimitRetryFromContext(ctx)
	retryState.markRetried(chain.Chain)
	var scanErr error
	if round != 0 && w.handler != nil && w.depositScanObserver != nil {
		observation := DepositScanObservation{Chain: chain.Chain, Round: round, At: w.now()}
		scanErr = w.scanChainObserved(ctx, chain, fromBlock, nil, &observation)
		if !errors.Is(ctx.Err(), context.Canceled) {
			observation.Failed = scanErr != nil
			w.depositScanObserver(observation)
		}
	} else {
		scanErr = w.scanChainFromSnapshot(ctx, chain, fromBlock, nil)
	}
	if periodic && fromBlock == 0 && ctx.Err() == nil && (isRateLimitedRetry(ctx) || !isRateLimitedScan(scanErr)) {
		w.markChainPeriodicScanned(chain.Chain, passNow)
	}
	if periodic && fromBlock == 0 {
		w.noteChainPass(chain, scanErr, w.now())
	}
	if scanErr != nil {
		return fmt.Errorf("scan %s: %w", chain.Chain, scanErr)
	}
	return nil
}

func (w *Worker) prepareManualRewindCursor(ctx context.Context, chain ChainConfig, fromBlock uint64, passNow time.Time) error {
	pool := w.pools[chain.Chain]
	if pool == nil {
		return fmt.Errorf("historical scan has no RPC pool")
	}
	pool, verifyErr := verifiedChainPool(ctx, pool, chain.Chain)
	if verifyErr != nil {
		return verifyErr
	}
	head, headErr := pool.BlockNumber(ctx)
	if headErr != nil {
		return headErr
	}
	if head <= chain.Confirmations || fromBlock > head-chain.Confirmations || head-fromBlock > 100000 {
		return fmt.Errorf("historical scan must start within the last 100000 confirmed blocks")
	}
	last, _, stale, loadErr := w.loadCursor(ctx, chain.Chain, passNow)
	if loadErr != nil {
		return loadErr
	}
	target := fromBlock - 1
	if stale && target > last {
		hasPending, pendingErr := w.hasPendingDeposits(ctx, chain.Chain)
		if pendingErr != nil {
			return pendingErr
		}
		if hasPending {
			stale = false
		}
	}
	if last == 0 || stale || target < last {
		recordGap := w.tracksSecurityGaps() && (last == 0 || stale) && target > last
		gap := securityGap{From: last + 1, To: target}
		consumeReset := last == 0
		var clearReplayBefore time.Time
		if w.handler != nil && stale && target > last {
			clearReplayBefore = passNow.Add(-w.staleCursorAgeLimit())
		}
		if _, saveErr := w.cursor.saveCursorWithSecurityGap(ctx, chain.Chain, target, recordGap, gap, consumeReset, clearReplayBefore); saveErr != nil {
			return saveErr
		}
		if stale && target > last {
			w.notifyCursorFastForward(chain.Chain)
		}
	}
	return nil
}

func (w *Worker) reconcileAdvisoryLockKey() int64 {
	if w != nil && w.lockKey != 0 {
		return w.lockKey
	}
	return reconcileLockKey
}

func (w *Worker) runLockedReconcile(ctx context.Context, scope ...string) (err error) {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	release, err := w.tryAdvisoryLock(ctx, w.reconcileAdvisoryLockKey())
	if err != nil {
		return err
	}
	if release == nil {
		return ErrScanBusy
	}
	defer func() { err = errors.Join(err, release()) }()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if pendingErr := w.retryPending(ctx, scope...); pendingErr != nil {
		err = errors.Join(err, fmt.Errorf("pending retry: %w", pendingErr))
	}
	if ctx.Err() == nil {
		if recheckErr := w.recheckCredited(ctx, scope...); recheckErr != nil {
			err = errors.Join(err, fmt.Errorf("credited recheck: %w", recheckErr))
		}
	}
	return err
}

// tryScanLock pins a dedicated session for the entire pass using the worker's
// configured advisoryLockKey (used by RunGuardScan and legacy callers).
func (w *Worker) tryScanLock(ctx context.Context) (func() error, error) {
	if w == nil {
		return nil, fmt.Errorf("scanner database is not configured")
	}
	return w.tryAdvisoryLock(ctx, w.advisoryLockKey())
}

// acquireLockSlot bounds simultaneous pinned advisory-lock sessions below
// db.MaxOpenConnections so Worker.Start (up to 2*N+1 goroutines) always leaves
// free DB connections for business SQL queries even on small pools (M2).
func (w *Worker) acquireLockSlot(ctx context.Context) (func(), error) {
	if w == nil || w.db == nil {
		return func() {}, nil
	}
	maxOpen := w.db.Stats().MaxOpenConnections
	if maxOpen <= 1 {
		return func() {}, nil
	}
	reserve := max(1, maxOpen/4)
	limit := max(1, maxOpen-reserve)
	for {
		w.lockSlotMu.Lock()
		if w.activeLocks < limit {
			w.activeLocks++
			w.lockSlotMu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					w.lockSlotMu.Lock()
					if w.activeLocks > 0 {
						w.activeLocks--
					}
					ch := w.lockFreed
					w.lockFreed = nil
					w.lockSlotMu.Unlock()
					if ch != nil {
						close(ch)
					}
				})
			}, nil
		}
		waitCh := w.lockFreed
		if waitCh == nil {
			waitCh = make(chan struct{})
			w.lockFreed = waitCh
		}
		w.lockSlotMu.Unlock()
		select {
		case <-waitCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// tryAdvisoryLock pins a dedicated session holding key. Business queries still
// use w.db, so a bounded pool must leave at least one other connection.
// A nil release with no error means contention: the caller must skip all work.
func (w *Worker) tryAdvisoryLock(ctx context.Context, key int64) (func() error, error) {
	if w == nil || w.db == nil {
		return nil, fmt.Errorf("scanner database is not configured")
	}
	if w.db.Stats().MaxOpenConnections == 1 {
		return nil, fmt.Errorf("scanner requires at least two database connections (lock and scan queries)")
	}
	releaseSlot, slotErr := w.acquireLockSlot(ctx)
	if slotErr != nil {
		return nil, fmt.Errorf("scanner lock slot: %w", slotErr)
	}
	conn, err := w.db.Conn(ctx)
	if err != nil {
		releaseSlot()
		return nil, fmt.Errorf("scanner lock connection: %w", err)
	}
	// Raw with ErrBadConn closes the physical session rather than pooling it.
	// This also releases a lock acquired before a response was lost or invalid.
	discard := func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil {
		discard()
		releaseSlot()
		return nil, fmt.Errorf("acquire scanner lock: %w", err)
	}
	if !locked {
		closeErr := conn.Close()
		releaseSlot()
		return nil, closeErr
	}
	return func() error {
		defer releaseSlot()
		// Stop cancels the scan context; unlocking must still reach PostgreSQL.
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var unlocked bool
		err := conn.QueryRowContext(cleanup, `SELECT pg_advisory_unlock($1)`, key).Scan(&unlocked)
		if err != nil || !unlocked {
			discard() // Never pool a session whose lock state is uncertain.
			if err == nil {
				err = fmt.Errorf("scanner advisory lock was not held")
			}
			return fmt.Errorf("release scanner lock: %w", err)
		}
		return conn.Close()
	}, nil
}

// chainScanLockKey returns the advisory lock key for scanning one chain.
// Workers with an explicit lockKey override (e.g. GuardScanLockKey) keep it;
// deposit workers isolate each chain with scanLockKeyForChain(chain).
func (w *Worker) chainScanLockKey(chain string) int64 {
	if w != nil && w.lockKey != 0 {
		return w.lockKey
	}
	return scanLockKeyForChain(chain)
}

// SetScanLockKey makes this worker's passes take key instead of the shared
// deposit-scan lock. Only the idle wallet guard uses it (GuardScanLockKey).
func (w *Worker) SetScanLockKey(key int64) { w.lockKey = key }

// LockKey is the advisory lock this worker's passes take.
func (w *Worker) LockKey() int64 { return w.advisoryLockKey() }

func (w *Worker) advisoryLockKey() int64 {
	if w.lockKey != 0 {
		return w.lockKey
	}
	return scanLockKey
}

// effectiveMaxRange clamps the configured span to what the chain's RPC pool
// will actually accept.
//
// Configured ranges come from crypto.config and describe what the chain *can*
// be scanned at; a provider limit describes what one endpoint *will* accept.
// Taking the minimum means a strict node in the rotation no longer forces every
// request to be rejected and bisected: the split happens up front, which is the
// difference between one request per chunk and repeatedly hitting the limit.
// effectiveSpanForPool clamps configured to what the pool's currently eligible
// eth_getLogs endpoints accept. When every eligible node has a learned limit in
// the same tier (e.g. 100 vs 128), it uses the lower bound so all healthy nodes
// share load instead of oscillating or triggering split-budget exhaustion.
func effectiveSpanForPool(pool *rpc.Pool, configured uint64) uint64 {
	if pool == nil || configured == 0 {
		return configured
	}
	minSpan, maxSpan, ok := pool.LearnedSpanRange()
	if !ok || maxSpan == 0 || maxSpan >= configured {
		return configured
	}
	if minSpan > 0 && minSpan*2 >= maxSpan {
		return min(configured, minSpan)
	}
	return min(configured, maxSpan)
}

func (w *Worker) effectiveMaxRange(chain ChainConfig) uint64 {
	maxRange := w.maxRange
	if chain.MaxRange > 0 {
		maxRange = chain.MaxRange
	}
	if maxRange == 0 {
		maxRange = 2000
	}
	if pool := w.pools[chain.Chain]; pool != nil {
		if limits, ok := pool.TightestLimits(); ok && limits.MaxBlocks > 0 && limits.MaxBlocks < maxRange {
			maxRange = limits.MaxBlocks
		}
		maxRange = effectiveSpanForPool(pool, maxRange)
	}
	return maxRange
}

// ScanOnce runs one full pass across all chains concurrently; exposed for tests
// and manual triggering.
func (w *Worker) ScanOnce(ctx context.Context) (err error) {
	if w.beforePass != nil {
		if err := w.beforePass(ctx); err != nil {
			return err
		}
		ctx = WithPassSecurityChecked(ctx)
	}
	// Reset per-pass coverage so long-lived workers (such as cached idle guard
	// workers in RunGuardScan) never accumulate unbounded ranges across passes.
	w.replayMu.Lock()
	w.coverage = make(map[string]*chainCoverage)
	w.replayMu.Unlock()
	if len(w.chains) <= 1 {
		for _, chain := range w.chains {
			if scanErr := w.scanChain(ctx, chain); scanErr != nil {
				err = errors.Join(err, fmt.Errorf("scan %s: %w", chain.Chain, scanErr))
			}
		}
		return err
	}
	chainErrs := make([]error, len(w.chains))
	var wg sync.WaitGroup
	for i, chain := range w.chains {
		wg.Add(1)
		go func(idx int, c ChainConfig) {
			defer wg.Done()
			if scanErr := w.scanChain(ctx, c); scanErr != nil {
				chainErrs[idx] = fmt.Errorf("scan %s: %w", c.Chain, scanErr)
			}
		}(i, chain)
	}
	wg.Wait()
	return errors.Join(chainErrs...)
}

// RunGuardScan reuses the global scanner lock but never retries or credits
// pending deposits. A caller with no recipients and a security range hook can
// keep watching existing wallet funds while the recharge channel is disabled.
func (w *Worker) RunGuardScan(ctx context.Context) (err error) {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if w == nil || w.handler != nil || w.securityRange == nil {
		return errors.New("security scan requires only a security range guard and no deposit handler")
	}
	release, err := w.tryScanLock(ctx)
	if err != nil {
		return err
	}
	if release == nil {
		return ErrScanBusy
	}
	defer func() { err = errors.Join(err, release()) }()
	return w.ScanOnce(ctx)
}

func (w *Worker) scanChain(ctx context.Context, chain ChainConfig) error {
	return w.scanChainFrom(ctx, chain, 0)
}

func (w *Worker) scanChainFrom(ctx context.Context, chain ChainConfig, manualFromBlock uint64) (scanErr error) {
	return w.scanChainFromSnapshot(ctx, chain, manualFromBlock, nil)
}

func (w *Worker) scanChainFromSnapshot(ctx context.Context, chain ChainConfig, manualFromBlock uint64, snapshot *chainHeadSnapshot) error {
	return w.scanChainObserved(ctx, chain, manualFromBlock, snapshot, nil)
}

func (w *Worker) scanChainObserved(ctx context.Context, chain ChainConfig, manualFromBlock uint64, snapshot *chainHeadSnapshot, observation *DepositScanObservation) (scanErr error) {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	// Registered first so it runs last: every failure of this chain carries a
	// stage for the per-chain report; cursor/address steps default to deposit.
	defer func() { scanErr = tagStage(chain.Chain, "deposit", scanErr) }()
	parent := ctx
	if manualFromBlock == 0 && isPeriodicPass(parent) {
		if paused, ok := w.authQuotaPauseState(chain.Chain, w.now()); ok {
			return stageErr(chain.Chain, "head", 0, 0, paused)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, maxScanTimePerChain)
	defer cancel()
	pool := w.pools[chain.Chain]
	if pool == nil {
		slog.Debug("[cryptopay] scan skipped: no pool", "chain", chain.Chain)
		return nil
	}
	var head uint64
	var err error
	if snapshot != nil {
		pool = snapshot.pool
		if snapshot.hasHead {
			head = snapshot.head
		} else {
			head, _, err = pool.BlockNumberEndpoint(ctx)
			if err != nil {
				return stageErr(chain.Chain, "head", 0, 0, err)
			}
		}
	} else {
		pool, err = verifiedChainPool(ctx, pool, chain.Chain)
		if err != nil {
			return stageErr(chain.Chain, "head", 0, 0, err)
		}
		head, _, err = pool.BlockNumberEndpoint(ctx)
		if err != nil {
			return stageErr(chain.Chain, "head", 0, 0, err)
		}
	}
	// Do not share or pre-seed a pass-level syncWitness from pass-start
	// BlockNumberEndpoint: each scanRange constructs its own syncWitness so
	// empty near-tip eth_getLogs results always verify the endpoint live while
	// deep ranges still reuse pool.CachedEndpointHead with a regression margin.
	passScanner := chain.evmScanner(pool)
	now := w.now()
	slog.Info("[cryptopay] scan tick", "chain", chain.Chain, "head", head, "confirmations", chain.Confirmations)
	prevHead, hadPrevHead := w.passHead(chain.Chain)
	w.noteHead(chain.Chain, head)
	if hadPrevHead && head > prevHead {
		w.wakeReconcile()
	}
	// The head security window runs before head observation: instant credit
	// moves the balance from a 0-confirmation block, so the block must first
	// have passed the outflow-security scan. Within a cryptographically
	// continuous parentHash segment (verified via batched block headers), only
	// new delta blocks are re-scanned; any parent-hash discontinuity, reorg,
	// head regression, missing parentHash, or periodic 30s refresh immediately
	// triggers a full-window rescan.
	headAuthQuotaErr := false
	if w.securityRange != nil && head > 0 {
		w.markHeadSecurityAttempted(chain.Chain)
		span := uint64(evmFirstRunLookback)
		if chain.MaxRange > 0 {
			span = min(span, chain.MaxRange)
		} else if w.maxRange > 0 {
			span = min(span, w.maxRange)
		}
		if pool != nil {
			if limits, ok := pool.TightestLimits(); ok && limits.MaxBlocks > 0 {
				span = min(span, limits.MaxBlocks)
			}
			span = effectiveSpanForPool(pool, span)
		}
		span = min(span, head)
		wantFrom := head - span + 1
		if err := w.runHeadSecurityWindow(ctx, passScanner, pool, chain, wantFrom, head, now); err != nil {
			if isAuthOrQuotaError(err) {
				headAuthQuotaErr = true
			}
			// This head window is an early warning only. A slow public node
			// failing it must not freeze deposit discovery: every deposit range
			// below still runs securityRange itself before credit or cursor
			// progress. The failure stays in the result for manual callers.
			headErr := stageErr(chain.Chain, "security", wantFrom, head, err)
			defer func() { scanErr = errors.Join(headErr, scanErr) }()
		}
	}
	if !headAuthQuotaErr && snapshot == nil && w.liveProgress && manualFromBlock == 0 && w.handler != nil {
		// Recording pending deposits does not move the cursor; the security
		// window above already decided whether a fresh observation may be
		// credited instantly.
		if shouldRun, regressed := w.shouldObserveHead(chain, head, now); shouldRun {
			if regressed {
				w.nativeBlockCache().invalidateChain(chain.Chain)
			}
			if err := w.observeHead(ctx, pool, chain, head); err != nil {
				if isPeriodicPass(parent) && isAuthOrQuotaError(err) {
					w.markObserveAuthQuotaFailed(chain.Chain)
				}
				w.reportObserveFailure(&scanStageError{chain: chain.Chain, stage: "observe", to: head, err: err})
			} else {
				w.recordHeadObserved(chain.Chain, head, now)
			}
		}
	}
	if head <= chain.Confirmations {
		return nil
	}
	confirmed := head - chain.Confirmations

	last, cursorUpdatedAt, cursorStale, err := w.loadCursor(ctx, chain.Chain, now)
	if err != nil {
		slog.Warn("[cryptopay] cursor load failed", "chain", chain.Chain, "error", err)
		return err
	}
	securityGaps, gapErr := w.loadSecurityGaps(ctx, chain.Chain)
	if gapErr != nil {
		slog.Warn("[cryptopay] security gaps load failed", "chain", chain.Chain, "error", gapErr)
		return gapErr
	}
	// The durable cursor is the security boundary for pending credit outside
	// any recorded skipped gap: blocks previously screened below an old cursor
	// remain covered, while blocks inside skipped/bootstrapped gaps remain
	// uncovered unless explicitly scanned by securityRange.
	w.noteSecurityGaps(chain.Chain, securityGaps)
	w.noteCursor(chain.Chain, last)
	hadCursor := last != 0
	if observation != nil {
		observation.ConfirmedHead = confirmed
		observation.CursorBefore, observation.Cursor = last, last
		// If an explorer poller owns native deposits this scan alone cannot
		// certify the whole network. A bootstrap cursor is not progress either.
		observation.CanMeasure = hadCursor && (!chain.Native || chain.NativeBlockScan())
		observation.ForwardFailed = true
	}
	if manualFromBlock != 0 {
		// A manual start may rewind the cursor, but must never skip blocks
		// that have not yet been scanned on a non-stale cursor or when pending
		// deposits exist. Keep the earlier durable boundary otherwise.
		prevLast := last
		target := manualFromBlock - 1
		if cursorStale && target > prevLast {
			hasPending, pendingErr := w.hasPendingDeposits(ctx, chain.Chain)
			if pendingErr != nil {
				return pendingErr
			}
			if hasPending {
				cursorStale = false
			}
		}
		if prevLast == 0 || cursorStale || target < prevLast {
			recordGap := w.tracksSecurityGaps() && (prevLast == 0 || cursorStale) && target > prevLast
			gap := securityGap{From: prevLast + 1, To: target}
			consumeReset := prevLast == 0
			var clearReplayBefore time.Time
			if w.handler != nil && cursorStale && target > prevLast {
				clearReplayBefore = now.Add(-w.staleCursorAgeLimit())
			}
			mergedGaps, err := w.cursor.saveCursorWithSecurityGap(ctx, chain.Chain, target, recordGap, gap, consumeReset, clearReplayBefore)
			if err != nil {
				return err
			}
			if recordGap {
				w.noteSecurityGaps(chain.Chain, mergedGaps)
			}
			last = target
			if !cursorStale || target < prevLast {
				w.noteCursor(chain.Chain, last)
			}
			if cursorStale && target > prevLast {
				w.notifyCursorFastForward(chain.Chain)
			}
		}
	} else if last == 0 {
		// First run: start from a small lookback window instead of the exact
		// head. Starting AT the head leaves nothing to scan, so the cursor
		// never advances and deposits landing right after boot are missed.
		// Atomically record the unscreened gap (consuming any reset watermark
		// left by ResetStaleReenabledCursors so previously screened blocks stay
		// covered) alongside the bootstrap cursor.
		if confirmed > evmFirstRunLookback {
			last = confirmed - evmFirstRunLookback
		} else {
			last = 0
		}
		recordGap := w.tracksSecurityGaps() && last > 0
		mergedGaps, err := w.cursor.saveCursorWithSecurityGap(ctx, chain.Chain, last, recordGap, securityGap{From: 1, To: last}, true, time.Time{})
		if err != nil {
			return err
		}
		if recordGap {
			w.noteSecurityGaps(chain.Chain, mergedGaps)
		}
	} else if cursorStale {
		// A chain disabled or idle for days/weeks must not attempt to backfill
		// millions of historical blocks on re-enable when no pending deposits
		// await reconciliation. Atomically persist the exact skipped interval
		// [prevLast+1, bootstrap], clear any stale/completed recent-replay
		// checkpoint, and advance the cursor so previously screened blocks
		// <= prevLast keep coverage while skipped blocks stay gated.
		bootstrap := uint64(0)
		if confirmed > evmFirstRunLookback {
			bootstrap = confirmed - evmFirstRunLookback
		}
		if bootstrap > last {
			hasPending, pendingErr := w.hasPendingDeposits(ctx, chain.Chain)
			if pendingErr != nil {
				return pendingErr
			}
			if hasPending {
				slog.Warn("[cryptopay] keeping stale chain cursor because pending deposits await reconciliation",
					"chain", chain.Chain, "cursor", last, "cursor_age", now.Sub(cursorUpdatedAt).Round(time.Second).String())
			} else {
				prevLast := last
				recordGap := w.tracksSecurityGaps()
				var clearReplayBefore time.Time
				if w.handler != nil {
					clearReplayBefore = now.Add(-w.staleCursorAgeLimit())
				}
				chainMu := w.chainReplaySync(chain.Chain)
				chainMu.Lock()
				mergedGaps, err := w.cursor.saveCursorWithSecurityGap(ctx, chain.Chain, bootstrap, recordGap, securityGap{From: prevLast + 1, To: bootstrap}, false, clearReplayBefore)
				chainMu.Unlock()
				if err != nil {
					return err
				}
				if recordGap {
					w.noteSecurityGaps(chain.Chain, mergedGaps)
				}
				w.notifyCursorFastForward(chain.Chain)
				slog.Warn("[cryptopay] skipped historical backfill for stale chain cursor; fast-forwarded near head",
					"chain", chain.Chain,
					"previous_block", prevLast,
					"new_block", bootstrap,
					"skipped_blocks", bootstrap-prevLast,
					"cursor_age", now.Sub(cursorUpdatedAt).Round(time.Second).String())
				last = bootstrap
				hadCursor = false
				if observation != nil {
					observation.CursorBefore = last
					observation.Cursor = last
					observation.CanMeasure = false
				}
			}
		}
	}
	if last >= confirmed && (!w.recentReplay || shouldSkipInlineReplay(parent) || manualFromBlock != 0 || w.handler == nil) {
		if observation != nil {
			observation.ForwardFailed = false
		}
		return nil
	}

	if last < confirmed && manualFromBlock == 0 && isPeriodicPass(parent) {
		// Forward work is waiting but the last attempts at it all failed: leave it
		// to the next scheduled attempt. Everything above (head window, head
		// observation, coverage) already ran this pass.
		if paused, ok := w.forwardPause(chain.Chain, w.now()); ok {
			return stageErr(chain.Chain, "deposit", last+1, confirmed, paused)
		}
	}

	recipients, err := w.addresses(ctx, chain.Chain)
	if err != nil {
		return err
	}
	if len(recipients) == 0 && w.securityRange == nil {
		// Nothing to watch: advance the cursor so we do not rescan forever.
		if observation != nil {
			observation.CanMeasure = false
		}
		return w.cursor.Save(ctx, chain.Chain, confirmed)
	}

	scanner := passScanner
	// Per-chain cap: public providers enforce very different getLogs spans
	// (X Layer rejects anything over 100 blocks), so the chunk size must be
	// configurable per chain instead of one global constant.
	maxRange := w.effectiveMaxRange(chain)
	if w.recentReplay && manualFromBlock == 0 && hadCursor && w.handler != nil && !shouldSkipInlineReplay(parent) {
		state, err := w.prepareRecentReplay(ctx, chain.Chain, min(last, confirmed), maxRange, recipients)
		if err != nil {
			// The overlap boundary must be durable BEFORE the forward cursor
			// moves. Once saved, failures cannot move that independent boundary.
			return stageErr(chain.Chain, "replay", 0, 0, err)
		}
		if state != nil {
			defer func() {
				// A slow or dense overlap has its own budget and checkpoint. It
				// neither steals the forward budget nor blocks new deposits.
				replayErr := w.replayRecentRange(parent, scanner, pool, chain, state, maxRange, recipients)
				scanErr = errors.Join(scanErr, stageErr(chain.Chain, "replay", state.Next, state.Through, replayErr))
			}()
		}
	}
	var liveErr error
	if last >= confirmed {
		if observation != nil {
			observation.ForwardFailed = false
		}
		return liveErr
	}
	if (confirmed-last-1)/maxRange >= maxScanBatchesPerChain {
		// Do not make a new payment wait behind hours of historical catch-up.
		// This overlapping live window never changes the historical cursor;
		// the ledger's transfer identity handles replay when catch-up arrives.
		span := min(uint64(evmFirstRunLookback), maxRange)
		if err := w.processScanRange(ctx, scanner, pool, chain, confirmed-span+1, confirmed, recipients); err != nil {
			liveErr = errors.Join(liveErr, stageErr(chain.Chain, "live", confirmed-span+1, confirmed,
				fmt.Errorf("live window %s: %w", chain.Chain, err)))
		} else if observation != nil {
			observation.NearHeadScanned = true
		}
	}
	for from, batches := last+1, 0; from <= confirmed && batches < maxScanBatchesPerChain; batches++ {
		to := from + min(maxRange-1, confirmed-from)
		if err := ctx.Err(); err != nil {
			return errors.Join(liveErr, stageErr(chain.Chain, "deposit", from, to, err))
		}
		// The cursor only ever moves to the end of a fully scanned chunk, so a
		// failure here resumes from exactly this chunk on the next pass.
		if err := w.processScanRange(ctx, scanner, pool, chain, from, to, recipients); err != nil {
			return errors.Join(liveErr, stageErr(chain.Chain, "deposit", from, to, err))
		}
		if observation != nil && to == confirmed {
			observation.NearHeadScanned = true
		}
		if w.tracksSecurityGaps() && w.securityRange != nil && w.securityGapsOverlap(chain.Chain, from, to) {
			remaining, err := w.cursor.saveCursorSubtractingSecurityGap(ctx, chain.Chain, to, from, to)
			if err != nil {
				return errors.Join(liveErr, stageErr(chain.Chain, "deposit", from, to, err))
			}
			w.applySubtractedSecurityGaps(chain.Chain, from, to, remaining)
		} else {
			if err := w.cursor.Save(ctx, chain.Chain, to); err != nil {
				return errors.Join(liveErr, stageErr(chain.Chain, "deposit", from, to, err))
			}
		}
		w.noteCursor(chain.Chain, to)
		w.wakeReconcile()
		if observation != nil {
			observation.Cursor = to
		}
		from = to + 1
	}
	if observation != nil {
		observation.ForwardFailed = false
	}
	return liveErr
}

// runHeadSecurityWindow executes the head outflow-security check while
// deduplicating overlapping ranges inside a cryptographically verified
// continuous parentHash segment. Any discontinuity, reorg, head regression,
// missing parentHash, or periodic refresh interval expiry immediately triggers
// a full [wantFrom, head] rescan.
func (w *Worker) runHeadSecurityWindow(
	ctx context.Context,
	passScanner *EVMScanner,
	pool *rpc.Pool,
	chain ChainConfig,
	wantFrom, head uint64,
	now time.Time,
) error {
	w.replayMu.Lock()
	var tipCopy securityChainTip
	hasTip := false
	if w.securityTips != nil {
		if tip := w.securityTips[chain.Chain]; tip != nil {
			tipCopy = *tip
			hasTip = true
		}
	}
	w.replayMu.Unlock()

	tipAge := now.Sub(tipCopy.checkedAt)
	canIncremental := hasTip &&
		validHash(tipCopy.toHash) &&
		tipAge >= 0 && tipAge < defaultHeadRefreshInterval &&
		head >= tipCopy.toBlock &&
		head-tipCopy.toBlock <= unfilteredGetLogsMaxBlocks &&
		tipCopy.fromBlock <= wantFrom

	if canIncremental {
		if head == tipCopy.toBlock {
			queryPool := pool
			if tipCopy.endpoint != "" && len(pool.Endpoints()) > 1 {
				queryPool = pool.WithEndpoints(tipCopy.endpoint)
			}
			hdr, _, err := fetchCanonicalBlockHeaderEndpoint(ctx, queryPool, head)
			if err == nil && strings.EqualFold(hdr.hash, tipCopy.toHash) && validHash(hdr.parentHash) {
				w.markSecurityCovered(chain.Chain, wantFrom, head)
				return nil
			}
			// Hash mismatch, missing parentHash, or RPC error: invalidate tip and run full scan.
			w.invalidateSecurityTip(chain.Chain)
		} else {
			queryPool := pool
			if tipCopy.endpoint != "" && len(pool.Endpoints()) > 1 {
				queryPool = pool.WithEndpoints(tipCopy.endpoint)
			}
			headers, hdrEndpoint, err := fetchBlockHeadersBatchEndpoint(ctx, queryPool, tipCopy.toBlock+1, head)
			if err == nil && len(headers) == int(head-tipCopy.toBlock) {
				continuous := true
				prevHash := tipCopy.toHash
				for _, hdr := range headers {
					if !validHash(hdr.hash) || !validHash(hdr.parentHash) || !strings.EqualFold(hdr.parentHash, prevHash) {
						continuous = false
						break
					}
					prevHash = hdr.hash
				}
				if continuous {
					deltaFrom := tipCopy.toBlock + 1
					// Bind delta security eth_getLogs to the SAME endpoint that proved
					// parentHash continuity (C4) so header + log reads never split forks.
					deltaPool := pool
					deltaScanner := passScanner
					if hdrEndpoint != "" && len(pool.Endpoints()) > 1 {
						deltaPool = pool.WithEndpoints(hdrEndpoint)
						deltaScanner = chain.evmScanner(deltaPool)
					}
					if secErr := w.securityRange(ctx, deltaScanner, deltaPool, chain, deltaFrom, head); secErr == nil {
						w.markSecurityCovered(chain.Chain, wantFrom, head)
						w.replayMu.Lock()
						if w.securityTips == nil {
							w.securityTips = make(map[string]*securityChainTip)
						}
						w.securityTips[chain.Chain] = &securityChainTip{
							fromBlock: tipCopy.fromBlock,
							toBlock:   head,
							toHash:    prevHash,
							endpoint:  hdrEndpoint,
							checkedAt: tipCopy.checkedAt,
						}
						w.replayMu.Unlock()
						return nil
					} else if deltaPool == pool {
						return secErr
					}
					// Pinned endpoint could not serve logs: fall through to full-window rescan.
				}
			}
			// Parent-hash discontinuity (reorg) or header fetch failure: invalidate tip & full rescan.
			w.invalidateSecurityTip(chain.Chain)
		}
	} else if hasTip {
		w.invalidateSecurityTip(chain.Chain)
	}

	// Full-window scan [wantFrom, head]. Bind head header & securityRange to the
	// same endpoint when possible (falling back to full pool if the head endpoint
	// cannot serve logs, in which case we do not cache a cross-endpoint tip).
	headHeader, headEndpoint, headErr := fetchCanonicalBlockHeaderEndpoint(ctx, pool, head)
	sameEndpoint := len(pool.Endpoints()) <= 1
	if headErr == nil && headEndpoint != "" && len(pool.Endpoints()) > 1 {
		pinnedPool := pool.WithEndpoints(headEndpoint)
		pinnedScanner := chain.evmScanner(pinnedPool)
		if secErr := w.securityRange(ctx, pinnedScanner, pinnedPool, chain, wantFrom, head); secErr == nil {
			sameEndpoint = true
		} else {
			if err := w.securityRange(ctx, passScanner, pool, chain, wantFrom, head); err != nil {
				return err
			}
		}
	} else {
		if err := w.securityRange(ctx, passScanner, pool, chain, wantFrom, head); err != nil {
			return err
		}
	}
	w.markSecurityCovered(chain.Chain, wantFrom, head)
	if sameEndpoint && headErr == nil && validHash(headHeader.hash) && validHash(headHeader.parentHash) {
		w.replayMu.Lock()
		if w.securityTips == nil {
			w.securityTips = make(map[string]*securityChainTip)
		}
		w.securityTips[chain.Chain] = &securityChainTip{
			fromBlock: wantFrom,
			toBlock:   head,
			toHash:    headHeader.hash,
			endpoint:  headEndpoint,
			checkedAt: now,
		}
		w.replayMu.Unlock()
	}
	return nil
}

func (w *Worker) invalidateSecurityTip(chain string) {
	w.replayMu.Lock()
	delete(w.securityTips, chain)
	w.replayMu.Unlock()
}

// The live window and historical batches deliberately share every validation
// and persistence check. Only the caller decides whether a successful range
// is contiguous with the durable cursor and can advance it.
func (w *Worker) processScanRange(ctx context.Context, scanner *EVMScanner, pool *rpc.Pool, chain ChainConfig, from, to uint64, recipients []string) error {
	securityUnavailable := false
	var securityFailure error
	// Always screen confirmed heights via securityRange (C4): 0-1 confirmation
	// public RPCs can expose headers before indexing logs, so confirmed blocks
	// must always be re-verified before advancing the durable cursor.
	if w.securityRange != nil {
		if err := w.securityRange(ctx, scanner, pool, chain, from, to); err != nil {
			var rpcFailure *rpc.Failure
			if errors.As(err, &rpcFailure) || errors.Is(err, context.DeadlineExceeded) {
				securityUnavailable = true
				securityFailure = err
				if w.handler == nil {
					slog.Error("[cryptopay] idle wallet outflow security scan unavailable",
						"chain", chain.Chain, "from", from, "to", to, "cause", rpc.SafeError(err))
				} else {
					slog.Error("[cryptopay] outflow security scan unavailable; recording deposits as pending",
						"chain", chain.Chain, "from", from, "to", to, "cause", rpc.SafeError(err))
				}
			} else {
				return stageErr(chain.Chain, "security", from, to, err)
			}
		} else {
			w.markSecurityCovered(chain.Chain, from, to)
		}
	}
	transfers, err := scanner.ScanRange(ctx, chain.Chain, from, to, chain.Tokens, recipients)
	if err != nil {
		return err
	}
	if chain.NativeBlockScan() {
		// Native coin transfers have no logs, so they are read from the blocks
		// themselves. A failure here must fail the range: the cursor may only
		// advance over blocks whose native transfers were actually inspected.
		nativeTransfers, nativeErr := scanner.ScanNativeRange(ctx, chain.Chain, from, to, recipients)
		if nativeErr != nil {
			return nativeErr
		}
		transfers = append(transfers, nativeTransfers...)
	}
	own := w.ownAddressSet(ctx, chain.Chain)
	for _, transfer := range transfers {
		// Ignore out-of-range results even if a faulty endpoint returns them.
		if transfer.BlockNumber < from || transfer.BlockNumber > to {
			continue
		}
		// A native transfer we sent ourselves is the gas top-up that funds a
		// sweep, never a deposit. Token transfers are unaffected: their sender is
		// a user, and a watched address cannot be both a depositor and our wallet.
		if isOwnTransfer(own, transfer) {
			continue
		}
		// Decimals come from the allowlist before either ledger path; a wrong
		// exponent could inflate an 18-decimal token by twelve orders.
		decimals, watched := transferDecimals(chain, transfer.Token)
		if !watched {
			slog.Warn("[cryptopay] ignored transfer for unwatched token",
				"chain", transfer.Chain, "tx", transfer.TxHash, "token", transfer.Token)
			continue
		}
		if securityUnavailable {
			if err := w.handler.ProcessPending(ctx, transfer, decimals); err != nil {
				return fmt.Errorf("persist pending %s/%s/%d: %w", transfer.Chain, transfer.TxHash, transfer.LogIndex, err)
			}
			continue
		}
		if err := w.processTransfer(ctx, pool, chain, transfer, decimals); err != nil {
			return err
		}
	}
	if securityFailure != nil {
		// Pending observations are durable, but this range is not safe to put
		// behind the cursor until outflow verification succeeds.
		return stageErr(chain.Chain, "security", from, to, securityFailure)
	}
	return nil
}

// ProcessObservedTransfer runs one transfer that was observed outside the
// block-range scan (the account-API txlist poller) through the identical
// verification, pending and crediting path as a scanned one.
//
// It is deliberately a thin seam: the receipt/proof/finality checks, the
// watched-token decimals lookup, the pending persistence and the ledger call
// are the same code the block scan uses, so a native deposit discovered by
// txlist can never take a second, differently-validated route into the ledger.
func (w *Worker) ProcessObservedTransfer(ctx context.Context, chain ChainConfig, transfer Transfer) error {
	if w == nil || w.handler == nil {
		return errors.New("scanner has no deposit handler")
	}
	pool := w.pools[chain.Chain]
	if pool == nil {
		return fmt.Errorf("no RPC pool configured for chain %s", chain.Chain)
	}
	decimals, watched := transferDecimals(chain, transfer.Token)
	if !watched {
		return fmt.Errorf("transfer for unwatched token %s", transfer.Token)
	}
	return w.processTransfer(ctx, pool, chain, transfer, decimals)
}

// creditProvisional hands an already-verified, not-yet-final transfer to the
// ledger's instant-credit entry point. handled=false means the deposit handler
// has no instant-credit support and the caller must keep the pending path.
func (w *Worker) creditProvisional(ctx context.Context, chain ChainConfig, transfer Transfer, decimals int) (credited bool, handled bool, err error) {
	handler, ok := w.handler.(provisionalCreditHandler)
	if !ok {
		return false, false, nil
	}
	credited, err = handler.ProcessProvisional(ctx, transfer, decimals)
	return credited, true, err
}

// verifyAndCreditProvisional is the head-observation path: the transfer was
// only just discovered, so it must be proven live on the canonical chain before
// any balance moves or confirming state transitions. A verification failure is
// not evidence against the deposit; the row stays pending and the
// confirmation-gated retry path owns it.
func (w *Worker) verifyAndCreditProvisional(ctx context.Context, pool *rpc.Pool, chain ChainConfig, transfer Transfer, decimals int) (credited bool, handled bool, observed bool, err error) {
	_, supportsProvisional := w.handler.(provisionalCreditHandler)
	obs, supportsConfirming := w.handler.(headConfirmingObserver)
	if !supportsProvisional && !supportsConfirming {
		return false, false, false, nil
	}
	verifyCtx := ctx
	if deadline, ok := ctx.Deadline(); ok {
		// Leave time to persist the trigger state if the RPC is slow.
		var cancel context.CancelFunc
		verifyCtx, cancel = context.WithDeadline(ctx, deadline.Add(-500*time.Millisecond))
		defer cancel()
	}
	requireTS := supportsConfirming && obs.TracksSharedTransfer(ctx, transfer.Chain, transfer.To)
	receipt, receiptErr, blockTime, verifyErr := batchVerifyReceiptAndBlock(verifyCtx, pool, chain.Chain, transfer.TxHash, transfer.BlockNumber, requireTS, nil)
	if receiptErr != nil {
		verifyErr = receiptErr
	}
	if verifyErr == nil {
		transfer.BlockTimestamp = blockTime
		if transfer.Native {
			verifyErr = verifyNativeTransfer(verifyCtx, pool, transfer, receipt)
		} else {
			verifyErr = verifyReceiptTransfer(transfer, receipt)
		}
	}
	if verifyErr != nil {
		return false, supportsProvisional, false, nil
	}
	if supportsConfirming {
		effectiveConf := w.effectiveConfirmationsForTransfer(chain, requireTS)
		var conf uint64
		if head, ok := w.passHead(chain.Chain); ok {
			conf = confirmationsAt(head, transfer.BlockNumber, effectiveConf)
		}
		if obsErr := obs.ObserveVerifiedUnconfirmed(ctx, transfer, decimals, conf, effectiveConf); obsErr != nil {
			slog.Warn("[cryptopay] confirming observation failed",
				"chain", transfer.Chain, "tx", transfer.TxHash, "log_index", transfer.LogIndex, "cause", rpc.SafeError(obsErr))
		} else {
			observed = true
		}
	}
	if !supportsProvisional {
		return false, false, observed, nil
	}
	credited, handled, err = w.creditProvisional(ctx, chain, transfer, decimals)
	return credited, handled, observed, err
}

// finalizeProvisional promotes an instant credit once its transaction reached
// finality. No balance moves: the amount already landed at detection time, so
// only the risk-window recheck stops. Best effort; a failure just means the row
// is rechecked again on a later pass.
func (w *Worker) finalizeProvisional(ctx context.Context, chain ChainConfig, p depositObservation) {
	if _, err := w.db.ExecContext(ctx, `UPDATE deposit_transactions
		SET provisional = FALSE, confirmations = $4
		WHERE chain = $1 AND tx_hash = $2 AND log_index = $3
		  AND status = 'credited' AND provisional`,
		p.chain, p.txHash, p.logIndex, int64(chain.Confirmations)); err != nil {
		slog.Warn("[cryptopay] provisional credit not finalized", "chain", p.chain, "tx", p.txHash, "log_index", p.logIndex, "cause", rpc.SafeError(err))
	}
}

// An already durable observation is handled by the rotating pending/reorg
// queues. Compare its complete identity, including block hash and amount,
// before avoiding repeated network checks in an overlapping range.
type recordedTransferHandler interface {
	HasRecordedTransfer(context.Context, Transfer, int) (bool, error)
}

func (w *Worker) processTransfer(ctx context.Context, pool *rpc.Pool, chain ChainConfig, transfer Transfer, decimals int) error {
	if transfer.Amount == nil || transfer.Amount.Sign() <= 0 {
		// ERC20 permits zero-value events. They cannot create a deposit and
		// must not turn inexpensive dust into repeated receipt/finality RPCs.
		return nil
	}
	if recorded, ok := w.handler.(recordedTransferHandler); ok {
		known, err := recorded.HasRecordedTransfer(ctx, transfer, decimals)
		if err != nil {
			return err
		}
		if known {
			return nil
		}
	}
	verifyCtx := ctx
	if deadline, ok := ctx.Deadline(); ok {
		// Preserve time to durably queue an inconclusive transfer. Expiring
		// the RPC and persistence contexts together cannot make progress.
		var cancel context.CancelFunc
		verifyCtx, cancel = context.WithDeadline(ctx, deadline.Add(-500*time.Millisecond))
		defer cancel()
	}
	obs, hasObs := w.handler.(headConfirmingObserver)
	requireTS := hasObs && obs.TracksSharedTransfer(ctx, transfer.Chain, transfer.To)
	effectiveConf := w.effectiveConfirmationsForTransfer(chain, requireTS)
	receipt, receiptErr, blockTime, final, verifyErr := batchVerifyTransferWithFinality(
		verifyCtx, pool, chain.Chain, transfer.TxHash, transfer.BlockNumber, effectiveConf, requireTS, nil,
	)
	if receiptErr != nil {
		verifyErr = receiptErr
	}
	if verifyErr == nil {
		transfer.BlockTimestamp = blockTime
		if transfer.Native {
			// A native transfer has no log: prove it with the transaction's
			// own to/value instead of a Transfer event.
			verifyErr = verifyNativeTransfer(verifyCtx, pool, transfer, receipt)
		} else {
			verifyErr = verifyReceiptTransfer(transfer, receipt)
		}
	}
	if verifyErr == nil && final {
		// Force a live canonical header check after finality right before crediting
		// so a mid-batch reorg combined with a lagging RPC can never credit a
		// non-canonical block.
		blockTime, verifyErr = verifyCanonicalBlockCachedWithTime(verifyCtx, pool, chain.Chain, receipt, nil, requireTS)
		if verifyErr == nil {
			transfer.BlockTimestamp = blockTime
		}
	}
	if verifyErr == nil && !final {
		if obs, ok := w.handler.(headConfirmingObserver); ok {
			var conf uint64
			if head, hasHead := w.passHead(chain.Chain); hasHead {
				conf = confirmationsAt(head, transfer.BlockNumber, effectiveConf)
			}
			if obsErr := obs.ObserveVerifiedUnconfirmed(ctx, transfer, decimals, conf, effectiveConf); obsErr != nil {
				slog.Warn("[cryptopay] confirming observation failed",
					"chain", transfer.Chain, "tx", transfer.TxHash, "log_index", transfer.LogIndex, "cause", rpc.SafeError(obsErr))
			}
		}
		// Instant credit: the receipt, canonical block and transfer identity
		// above are already proven, so the balance may land now. The ledger
		// decides eligibility (switch + amount floor) and records the row as
		// pending when it is not eligible; either way the observation is durable.
		credited, handled, creditErr := w.creditProvisional(ctx, chain, transfer, decimals)
		if creditErr != nil {
			if errors.Is(creditErr, usdtrate.ErrUnavailable) {
				// Ledger only returns usdtrate.ErrUnavailable after durably inserting
				// the pending deposit row; keep discovering remaining transfers while
				// retryPending settles this row once the rate feed recovers.
				slog.Warn("[cryptopay] provisional credit deferred: credit rate unavailable; deposit queued pending retry",
					"chain", transfer.Chain, "tx", transfer.TxHash, "log_index", transfer.LogIndex)
				return nil
			}
			return fmt.Errorf("instant credit %s/%s/%d: %w", transfer.Chain, transfer.TxHash, transfer.LogIndex, creditErr)
		}
		if handled {
			if credited {
				w.markCreditedConfirmations(ctx, chain, transfer)
			}
			return nil
		}
	}
	if verifyErr != nil || !final {
		if err := w.handler.ProcessPending(ctx, transfer, decimals); err != nil {
			return fmt.Errorf("persist pending %s/%s/%d: %w", transfer.Chain, transfer.TxHash, transfer.LogIndex, err)
		}
		w.wakeReconcile()
		slog.Info("[cryptopay] deferred transfer", "chain", transfer.Chain, "tx", transfer.TxHash, "cause", rpc.SafeError(verifyErr))
		return nil
	}
	processCtx := WithVerifiedFinality(ctx, chain.Chain, transfer.BlockNumber, transfer.BlockHash, effectiveConf)
	credited, err := w.handler.Process(processCtx, transfer, decimals)
	if err != nil {
		if errors.Is(err, usdtrate.ErrUnavailable) {
			// Ledger only returns usdtrate.ErrUnavailable after durably inserting
			// the pending deposit row; allow the range scan and cursor to continue
			// discovering other deposits while retryPending settles this transfer.
			slog.Warn("[cryptopay] deposit queued pending retry: credit rate unavailable",
				"chain", transfer.Chain, "tx", transfer.TxHash, "log_index", transfer.LogIndex)
			return nil
		}
		return fmt.Errorf("persist deposit %s/%s/%d: %w", transfer.Chain, transfer.TxHash, transfer.LogIndex, err)
	}
	if credited {
		w.markCreditedConfirmations(ctx, chain, transfer)
	}
	return nil
}

// reportObserveFailure logs at error level (production keeps only errors),
// at most once per chain per minute, and never joins the pass result: head
// observation is best effort and must not fail the scan.
func (w *Worker) reportObserveFailure(failure *scanStageError) {
	key := failure.chain + "|observe"
	now := time.Now()
	w.replayMu.Lock()
	if w.chainFailureAt == nil {
		w.chainFailureAt = make(map[string]time.Time)
	}
	report := now.Sub(w.chainFailureAt[key]) >= time.Minute
	if report {
		w.chainFailureAt[key] = now
	}
	w.replayMu.Unlock()
	if report {
		slog.Error("[cryptopay] head observation incomplete; cursor scan unaffected", failure.logAttrs()...)
	}
}

// observeHeadCap bounds the unconfirmed window: at most the chain's own
// confirmation depth, 256 blocks and one eth_getLogs span.
func observeHeadCap(confirmations, maxRange uint64) uint64 {
	return min(confirmations, 256, maxRange)
}

// observeHead scans the not-yet-confirmed blocks [max(confirmed+1,
// head-cap+1), head] and records matching transfers as pending only. It never
// moves the cursor and never credits. Rows already recorded only get their
// confirmation counter refreshed.
func (w *Worker) observeHead(ctx context.Context, pool *rpc.Pool, chain ChainConfig, head uint64) error {
	if chain.SharedOnly {
		if obs, ok := w.handler.(headConfirmingObserver); ok && !obs.ShouldObserveSharedHead(ctx, chain.Chain) {
			return nil
		}
	}
	maxRange := w.effectiveMaxRange(chain)
	limit := observeHeadCap(chain.Confirmations, maxRange)
	if limit == 0 || head == 0 {
		return nil
	}
	from := uint64(1)
	if head >= limit {
		from = head - limit + 1
	}
	if head > chain.Confirmations {
		from = max(from, head-chain.Confirmations+1)
	}
	if from > head {
		return nil
	}
	recipients, err := w.addresses(ctx, chain.Chain)
	if err != nil || len(recipients) == 0 {
		return err
	}
	observeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	obsScanner := chain.evmScanner(pool).withNativeCache(w.nativeBlockCache())
	// Bug #1 fix: when observeHead is invoked before scanChainObserved's head
	// security window (e.g. via observeConfiguredHead or directly), perform
	// outflow security screening on [from, head] FIRST using the same obsScanner
	// (so unfiltered eth_getLogs serves BOTH outflow security `from` and deposit
	// discovery `to` in 1 single RPC) and mark securityCovered before calling
	// verifyAndCreditProvisional. Never bypass security checks.
	if w.securityRange != nil && !w.securityRangeCoveredThisPass(chain.Chain, from, head) && !w.wasHeadSecurityAttempted(chain.Chain) {
		if secErr := w.securityRange(observeCtx, obsScanner, pool, chain, from, head); secErr != nil {
			if isPeriodicPass(ctx) && isAuthOrQuotaError(secErr) {
				w.markObserveAuthQuotaFailed(chain.Chain)
			}
			var rpcFailure *rpc.Failure
			if !errors.As(secErr, &rpcFailure) && !errors.Is(secErr, context.DeadlineExceeded) && !errors.Is(secErr, context.Canceled) {
				// Non-RPC error (such as an active wallet security lock / unauthorized outflow):
				// fail closed immediately without crediting.
				return secErr
			}
			// Transient RPC/timeout error leaves securityCovered=false so deposits
			// are recorded as pending only (no 0-conf funds move).
		} else {
			w.markSecurityCovered(chain.Chain, from, head)
		}
	}
	transfers, scanErr := obsScanner.ScanRange(observeCtx, chain.Chain, from, head, chain.Tokens, recipients)
	if scanErr == nil && chain.NativeBlockScan() {
		// The unconfirmed window must count native deposits too, otherwise a
		// user who paid ETH/BNB sees nothing until the cursor reaches the
		// block. A failure here is best effort, like the log scan above.
		var nativeTransfers []Transfer
		nativeTransfers, scanErr = obsScanner.ScanNativeRange(observeCtx, chain.Chain, from, head, recipients)
		transfers = append(transfers, nativeTransfers...)
	}
	if own := w.ownAddressSet(ctx, chain.Chain); len(own) > 0 {
		// The same exclusion the durable pass applies: a gas top-up is our money
		// moving, and the observation window must not turn it into a pending
		// deposit either.
		kept := transfers[:0]
		for _, transfer := range transfers {
			if isOwnTransfer(own, transfer) {
				continue
			}
			kept = append(kept, transfer)
		}
		transfers = kept
	}
	recorded, _ := w.handler.(recordedTransferHandler)
	obs, hasObs := w.handler.(headConfirmingObserver)
	var errs []error
	if scanErr != nil {
		errs = append(errs, scanErr)
	}
	for _, transfer := range transfers {
		if transfer.BlockNumber < from || transfer.BlockNumber > head || transfer.Amount == nil || transfer.Amount.Sign() <= 0 {
			continue
		}
		decimals, watched := transferDecimals(chain, transfer.Token)
		if !watched {
			continue
		}
		known := false
		if recorded != nil {
			if known, err = recorded.HasRecordedTransfer(ctx, transfer, decimals); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		observedThisTick := false
		if !known {
			if err := w.handler.ProcessPending(ctx, transfer, decimals); err != nil {
				errs = append(errs, fmt.Errorf("observe pending %s/%s/%d: %w", transfer.Chain, transfer.TxHash, transfer.LogIndex, err))
				continue
			}
			// Instant credit needs a proven receipt and a security-scanned
			// block. The head security window (or the in-observe security scan
			// above) already ran before this point; a transient security failure
			// leaves coverage false so the row stays pending.
			if w.securityRange == nil || w.securityCovered(chain.Chain, transfer.BlockNumber) {
				var credited bool
				var creditErr error
				credited, _, observedThisTick, creditErr = w.verifyAndCreditProvisional(ctx, pool, chain, transfer, decimals)
				if creditErr != nil {
					w.wakeReconcile()
					errs = append(errs, fmt.Errorf("observe instant credit %s/%s/%d: %w", transfer.Chain, transfer.TxHash, transfer.LogIndex, creditErr))
					continue
				}
				if credited {
					w.markCreditedConfirmations(ctx, chain, transfer)
					continue
				}
			}
			// Only wake reconcile when the row remained pending (m2) so an
			// immediate 0-conf credit does not trigger redundant reconcile probes.
			w.wakeReconcile()
		}
		conf := confirmationsAt(head, transfer.BlockNumber, chain.Confirmations)
		if err := w.updatePendingConfirmations(ctx, transfer.Chain, transfer.TxHash, transfer.LogIndex, conf); err != nil {
			errs = append(errs, err)
		}
		if hasObs && !observedThisTick {
			isShared := obs.TracksSharedTransfer(ctx, transfer.Chain, transfer.To)
			effectiveConf := w.effectiveConfirmationsForTransfer(chain, isShared)
			sharedConf := confirmationsAt(head, transfer.BlockNumber, effectiveConf)
			if err := obs.UpdateConfirmingProgress(ctx, transfer.Chain, transfer.TxHash, transfer.LogIndex, sharedConf, effectiveConf); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}
