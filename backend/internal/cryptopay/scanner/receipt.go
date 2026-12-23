package scanner

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

var (
	// Only an explicit JSON null means absent. Transport/decode failures are
	// inconclusive and never count towards a missing-transaction alert.
	ErrReceiptNotFound     = errors.New("transaction receipt not found")
	ErrTransactionReverted = errors.New("transaction reverted")
	ErrNonCanonicalBlock   = errors.New("receipt block is not canonical")
	ErrTransferMismatch    = errors.New("receipt does not contain the observed transfer")
)

// ReceiptCheck includes the exact logs, not just the transaction's status:
// success alone says nothing about whether a saved ERC20 transfer survived.
type ReceiptCheck struct {
	Status      uint64
	BlockNumber uint64
	BlockHash   string
	TxHash      string
	Logs        []evmLog
}

// VerifyTransaction returns a receipt plus ErrTransactionReverted for an
// explicitly failed mined transaction. RPC failures are inconclusive.
func VerifyTransaction(ctx context.Context, pool *rpc.Pool, txHash string) (*ReceiptCheck, error) {
	result, err := pool.Call(ctx, "eth_getTransactionReceipt", []any{txHash})
	if err != nil {
		return nil, fmt.Errorf("get receipt: %w", err)
	}
	return decodeReceiptResult(result, txHash)
}

func decodeReceiptResult(result json.RawMessage, txHash string) (*ReceiptCheck, error) {
	if bytes.Equal(bytes.TrimSpace(result), []byte("null")) {
		return nil, ErrReceiptNotFound
	}
	var receipt struct {
		Status      string   `json:"status"`
		BlockNumber string   `json:"blockNumber"`
		BlockHash   string   `json:"blockHash"`
		TxHash      string   `json:"transactionHash"`
		Logs        []evmLog `json:"logs"`
	}
	if err := json.Unmarshal(result, &receipt); err != nil {
		return nil, fmt.Errorf("decode receipt: %w", err)
	}
	status, err := hexQuantity(receipt.Status)
	if err != nil || status > 1 {
		return nil, &rpc.Failure{Kind: "response"}
	}
	block, err := hexQuantity(receipt.BlockNumber)
	if err != nil || !validHash(receipt.BlockHash) || !validHash(receipt.TxHash) || !strings.EqualFold(receipt.TxHash, txHash) {
		return nil, fmt.Errorf("invalid receipt identity or block")
	}
	checked := &ReceiptCheck{Status: status, BlockNumber: block, BlockHash: receipt.BlockHash, TxHash: receipt.TxHash, Logs: receipt.Logs}
	if status == 0 {
		return checked, ErrTransactionReverted
	}
	return checked, nil
}

// reconcileBatchCache caches per-chain finality heights and canonical block
// headers within a single reconcile batch so 200 orders do not repeat identical
// eth_blockNumber and safe/finalized header RPCs. Only successful answers are
// stored; errors and timeouts are never cached. Safe for concurrent workers.
type batchFlight struct {
	done    chan struct{}
	val     any
	err     error
	waiters int
	cancel  context.CancelFunc
}

type reconcileBatchCache struct {
	mu      sync.Mutex
	byChain map[string]*chainReconcileCache
	flights map[string]*batchFlight
}

type chainReconcileCache struct {
	hasHead             bool
	head                uint64
	hasSafe             bool
	safe                uint64
	hasFinalized        bool
	finalized           uint64
	reorgEpoch          uint64
	canonical           map[uint64]string
	canonicalParents    map[uint64]string
	canonicalTimestamps map[uint64]time.Time
}

func (e *chainReconcileCache) resetForReorg() {
	e.canonical = make(map[uint64]string)
	e.canonicalParents = make(map[uint64]string)
	e.canonicalTimestamps = make(map[uint64]time.Time)
	e.hasHead = false
	e.hasSafe = false
	e.hasFinalized = false
	e.reorgEpoch++
}

func newReconcileBatchCache() *reconcileBatchCache {
	return &reconcileBatchCache{
		byChain: make(map[string]*chainReconcileCache),
		flights: make(map[string]*batchFlight),
	}
}

func (c *reconcileBatchCache) doFlight(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if c == nil {
		val, err := fn(ctx)
		return val, false, err
	}
	c.mu.Lock()
	if c.flights == nil {
		c.flights = make(map[string]*batchFlight)
	}
	f, shared := c.flights[key]
	if shared {
		f.waiters++
		c.mu.Unlock()
	} else {
		// Derive an independent bounded flight context so a single nearly-expired
		// leader does not abort the shared RPC for healthy concurrent followers,
		// while still canceling immediately if ALL waiting callers give up.
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reconcileRPCBudget)
		f = &batchFlight{
			done:    make(chan struct{}),
			waiters: 1,
			cancel:  cancel,
		}
		c.flights[key] = f
		c.mu.Unlock()

		go func() {
			defer func() {
				if r := recover(); r != nil {
					f.err = fmt.Errorf("reconcile batch flight panic: %v", r)
				}
				close(f.done)
				cancel()
				c.mu.Lock()
				if c.flights[key] == f {
					delete(c.flights, key)
				}
				c.mu.Unlock()
			}()
			f.val, f.err = fn(flightCtx)
		}()
	}

	select {
	case <-f.done:
		return f.val, shared, f.err
	case <-ctx.Done():
		c.mu.Lock()
		f.waiters--
		shouldCancel := f.waiters <= 0
		cancel := f.cancel
		c.mu.Unlock()
		if shouldCancel && cancel != nil {
			cancel()
		}
		return nil, shared, ctx.Err()
	}
}

func (c *reconcileBatchCache) reorgEpoch(name string) uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.byChain[name]; entry != nil {
		return entry.reorgEpoch
	}
	return 0
}

func (c *reconcileBatchCache) chain(name string) *chainReconcileCache {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chainLocked(name)
}

func (c *reconcileBatchCache) chainLocked(name string) *chainReconcileCache {
	if c == nil {
		return nil
	}
	entry := c.byChain[name]
	if entry == nil {
		entry = &chainReconcileCache{}
		c.byChain[name] = entry
	}
	return entry
}

func (c *reconcileBatchCache) getSafe(chain string) (uint64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.byChain[chain]
	if entry == nil || !entry.hasSafe {
		return 0, false
	}
	return entry.safe, true
}

func (c *reconcileBatchCache) setSafe(chain string, safe uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.chainLocked(chain)
	entry.safe = safe
	entry.hasSafe = true
}

func (c *reconcileBatchCache) getFinalized(chain string) (uint64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.byChain[chain]
	if entry == nil || !entry.hasFinalized {
		return 0, false
	}
	return entry.finalized, true
}

func (c *reconcileBatchCache) setFinalized(chain string, finalized uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.chainLocked(chain)
	entry.finalized = finalized
	entry.hasFinalized = true
}

func (c *reconcileBatchCache) getHeadWithMargin(chain string, blockNumber, confirmations, margin uint64) (uint64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.byChain[chain]
	if entry == nil || !entry.hasHead {
		return 0, false
	}
	if !cachedHeadHasFinalityMargin(entry.head, blockNumber, confirmations, margin) {
		return 0, false
	}
	return entry.head, true
}

func (c *reconcileBatchCache) updateHead(chain string, head uint64) (regressed bool) {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.chainLocked(chain)
	if entry.hasHead && head < entry.head {
		entry.resetForReorg()
		regressed = true
	}
	entry.head = head
	entry.hasHead = true
	return regressed
}

func (c *reconcileBatchCache) lookupCanonical(chain string, blockNumber uint64, blockHash string, requireTS bool) (ts time.Time, hit bool, contested bool) {
	if c == nil {
		return time.Time{}, false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.byChain[chain]
	if entry == nil || entry.canonical == nil {
		return time.Time{}, false, false
	}
	hash, ok := entry.canonical[blockNumber]
	if !ok {
		return time.Time{}, false, false
	}
	if strings.EqualFold(hash, blockHash) {
		if entry.canonicalTimestamps != nil {
			ts = entry.canonicalTimestamps[blockNumber]
		}
		if !requireTS || !ts.IsZero() {
			return ts, true, false
		}
		return time.Time{}, false, false
	}
	return time.Time{}, false, true
}

func (c *reconcileBatchCache) evictCanonical(chain string, blockNumber uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.byChain[chain]
	if entry == nil || entry.canonical == nil {
		return
	}
	delete(entry.canonical, blockNumber)
	delete(entry.canonicalParents, blockNumber)
	delete(entry.canonicalTimestamps, blockNumber)
}

func (c *reconcileBatchCache) recordCanonicalHeader(chain string, header canonicalBlockHeader, requireTS bool) error {
	if c == nil {
		if requireTS && header.timestamp.IsZero() {
			return fmt.Errorf("canonical block timestamp missing")
		}
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.chainLocked(chain)
	sameHeightConflict := false
	if prevHash, hadPrev := entry.canonical[header.number]; hadPrev && !strings.EqualFold(prevHash, header.hash) {
		sameHeightConflict = true
	}
	parentConflict := false
	if header.number > 0 && header.parentHash != "" {
		if parentPrev, ok := entry.canonical[header.number-1]; ok && !strings.EqualFold(parentPrev, header.parentHash) {
			parentConflict = true
		}
	}
	childConflict := false
	if header.number < math.MaxUint64 {
		if childParent, ok := entry.canonicalParents[header.number+1]; ok && validHash(childParent) && !strings.EqualFold(childParent, header.hash) {
			childConflict = true
		}
	}
	if sameHeightConflict || parentConflict || childConflict {
		entry.resetForReorg()
	}
	if requireTS && header.timestamp.IsZero() {
		return fmt.Errorf("canonical block timestamp missing")
	}
	if entry.canonical == nil {
		entry.canonical = make(map[uint64]string)
	}
	entry.canonical[header.number] = header.hash
	if !header.timestamp.IsZero() {
		if entry.canonicalTimestamps == nil {
			entry.canonicalTimestamps = make(map[uint64]time.Time)
		}
		entry.canonicalTimestamps[header.number] = header.timestamp
	}
	if validHash(header.parentHash) {
		if entry.canonicalParents == nil {
			entry.canonicalParents = make(map[uint64]string)
		}
		entry.canonicalParents[header.number] = header.parentHash
	}
	return nil
}

// verifiedFinalityProof carries an in-pass finality proof from scanner into
// DepositHandler.Process so SharedOrderMatcher does not repeat redundant
// uncached VerifiedChainPool + TransactionIsFinalForChain RPCs for a transfer
// the scanner just proved final on the canonical chain.
type verifiedFinalityProof struct {
	chain         string
	blockNumber   uint64
	blockHash     string
	confirmations uint64
}

type verifiedFinalityKey struct{}

// WithVerifiedFinality attaches a verified canonical finality proof bound to
// (chain, blockNumber, blockHash, confirmations) to ctx.
func WithVerifiedFinality(ctx context.Context, chain string, blockNumber uint64, blockHash string, confirmations uint64) context.Context {
	if ctx == nil || chain == "" || blockNumber == 0 || !validHash(blockHash) {
		return ctx
	}
	return context.WithValue(ctx, verifiedFinalityKey{}, verifiedFinalityProof{
		chain:         chain,
		blockNumber:   blockNumber,
		blockHash:     strings.ToLower(blockHash),
		confirmations: confirmations,
	})
}

// HasVerifiedFinality reports whether ctx carries a scanner finality proof for
// the exact (chain, blockNumber, blockHash) with depth >= requiredConfirmations.
func HasVerifiedFinality(ctx context.Context, chain string, blockNumber uint64, blockHash string, requiredConfirmations uint64) bool {
	if ctx == nil || chain == "" || blockNumber == 0 || !validHash(blockHash) {
		return false
	}
	proof, ok := ctx.Value(verifiedFinalityKey{}).(verifiedFinalityProof)
	if !ok {
		return false
	}
	return proof.chain == chain &&
		proof.blockNumber == blockNumber &&
		strings.EqualFold(proof.blockHash, blockHash) &&
		proof.confirmations >= requiredConfirmations
}

func fetchSafeBlockNumber(ctx context.Context, pool *rpc.Pool) (uint64, error) {
	result, err := pool.Call(ctx, "eth_getBlockByNumber", []any{"safe", false})
	if err != nil {
		return 0, err
	}
	var block struct {
		Number string `json:"number"`
	}
	if err := json.Unmarshal(result, &block); err != nil {
		return 0, err
	}
	safe, err := hexQuantity(block.Number)
	if err != nil {
		return 0, fmt.Errorf("safe block unavailable: %w", err)
	}
	return safe, nil
}

func fetchFinalityHead(ctx context.Context, pool *rpc.Pool) (uint64, error) {
	raw, err := pool.Call(ctx, "eth_blockNumber", nil)
	if err != nil {
		return 0, fmt.Errorf("finality head: %w", err)
	}
	var quantity string
	if err := json.Unmarshal(raw, &quantity); err != nil {
		return 0, fmt.Errorf("decode finality head: %w", err)
	}
	head, err := hexQuantity(quantity)
	if err != nil {
		return 0, fmt.Errorf("invalid finality head: %w", err)
	}
	return head, nil
}

// BlockIsFinal checks the safe tag. Callers use transactionIsFinal to also
// enforce confirmation depth and to fall back when safe is unavailable.
func BlockIsFinal(ctx context.Context, pool *rpc.Pool, blockNumber uint64) (bool, error) {
	safe, err := fetchSafeBlockNumber(ctx, pool)
	if err != nil {
		return false, err
	}
	return blockNumber <= safe, nil
}

// finalityHeadCacheMargin requires a cached batch head to exceed
// blockNumber+confirmations by at least this many blocks before skipping a live
// eth_blockNumber fetch. Borderline rows near the confirmation boundary always
// re-read the live tip so mid-batch tip regressions cannot overstate depth.
const finalityHeadCacheMargin uint64 = 64

func cachedHeadHasFinalityMargin(head, blockNumber, confirmations, margin uint64) bool {
	if head < blockNumber {
		return false
	}
	depth := head - blockNumber
	if depth < confirmations {
		return false
	}
	return depth-confirmations >= margin
}

func fetchBSCFinalizedBlockNumber(ctx context.Context, pool *rpc.Pool) (uint64, error) {
	raw, err := pool.Call(ctx, "eth_getBlockByNumber", []any{"finalized", false})
	if err != nil {
		return 0, fmt.Errorf("BSC finalized block: %w", err)
	}
	var block struct {
		Number string `json:"number"`
	}
	if err := json.Unmarshal(raw, &block); err != nil {
		return 0, fmt.Errorf("decode BSC finalized block: %w", err)
	}
	finalized, err := hexQuantity(block.Number)
	if err != nil {
		return 0, fmt.Errorf("BSC finalized block unavailable: %w", err)
	}
	return finalized, nil
}

// transactionIsFinalCached enforces configured depth, and additionally safe when
// available. Only safe-tag errors may fall back to depth; head errors may not.
// Subtraction avoids overflow on blockNumber+confirmations.
func transactionIsFinalCached(ctx context.Context, pool *rpc.Pool, chain string, blockNumber, confirmations uint64, cache *reconcileBatchCache) (bool, error) {
	var (
		safe          uint64
		safeErr       error
		safeFromCache bool
	)
	if cached, ok := cache.getSafe(chain); ok {
		safe = cached
		safeFromCache = true
	} else {
		val, _, err := cache.doFlight(ctx, "safe:"+chain, func(callCtx context.Context) (any, error) {
			if cached, ok := cache.getSafe(chain); ok {
				return cached, nil
			}
			v, err := fetchSafeBlockNumber(callCtx, pool)
			if err == nil {
				cache.setSafe(chain, v)
			}
			return v, err
		})
		safeErr = err
		if safeErr == nil {
			v, ok := val.(uint64)
			if !ok {
				safeErr = fmt.Errorf("unexpected safe block flight result %T", val)
			} else {
				safe = v
			}
		}
	}
	if safeErr != nil && pool.RequiresIndependentVerification() {
		return false, fmt.Errorf("independent safe block: %w", safeErr)
	}
	if safeErr == nil && blockNumber > safe {
		return false, nil
	}
	var head uint64
	if cached, ok := cache.getHeadWithMargin(chain, blockNumber, confirmations, finalityHeadCacheMargin); ok {
		head = cached
	} else {
		var regressed bool
		// Always fetch a live head inside the "head:" flight (never short-circuit
		// on another caller's margin) so every follower receives a fresh tip.
		val, _, headErr := cache.doFlight(ctx, "head:"+chain, func(callCtx context.Context) (any, error) {
			h, err := fetchFinalityHead(callCtx, pool)
			if err != nil {
				return nil, err
			}
			reg := uint64(0)
			if cache.updateHead(chain, h) {
				reg = 1
			}
			return [2]uint64{h, reg}, nil
		})
		if headErr != nil {
			return false, headErr
		}
		pair, ok := val.([2]uint64)
		if !ok {
			return false, fmt.Errorf("unexpected finality head flight result %T", val)
		}
		head, regressed = pair[0], pair[1] != 0
		if (safeFromCache && (regressed || head < safe)) || (!safeFromCache && regressed && safeErr == nil) {
			// Live head regressed or fell below the cached safe height;
			// re-verify safe live before approving finality.
			safe, safeErr = fetchSafeBlockNumber(ctx, pool)
			if safeErr == nil {
				cache.setSafe(chain, safe)
			}
			if safeErr != nil && pool.RequiresIndependentVerification() {
				return false, fmt.Errorf("independent safe block: %w", safeErr)
			}
			if safeErr == nil && blockNumber > safe {
				return false, nil
			}
		}
	}
	return head >= blockNumber && head-blockNumber >= confirmations, nil
}

// BSC's safe tag is only its justified head. Its economic finality is exposed
// by finalized, and an unavailable or malformed tag must never become an
// implicit depth-only approval. Other networks retain their existing policy.
// TransactionIsFinalForChain verifies chain-specific finality (safe/finalized
// tag plus configured confirmation depth).
func TransactionIsFinalForChain(ctx context.Context, pool *rpc.Pool, chain string, blockNumber, confirmations uint64) (bool, error) {
	return transactionIsFinalForChain(ctx, pool, chain, blockNumber, confirmations)
}

func transactionIsFinalForChain(ctx context.Context, pool *rpc.Pool, chain string, blockNumber, confirmations uint64) (bool, error) {
	return transactionIsFinalForChainCached(ctx, pool, chain, blockNumber, confirmations, nil)
}

func transactionIsFinalForChainCached(ctx context.Context, pool *rpc.Pool, chain string, blockNumber, confirmations uint64, cache *reconcileBatchCache) (bool, error) {
	if chain != "bsc" {
		return transactionIsFinalCached(ctx, pool, chain, blockNumber, confirmations, cache)
	}
	var (
		finalized          uint64
		finalizedFromCache bool
	)
	if cached, ok := cache.getFinalized(chain); ok {
		finalized = cached
		finalizedFromCache = true
	} else {
		val, _, finErr := cache.doFlight(ctx, "finalized:"+chain, func(callCtx context.Context) (any, error) {
			if cached, ok := cache.getFinalized(chain); ok {
				return cached, nil
			}
			v, err := fetchBSCFinalizedBlockNumber(callCtx, pool)
			if err == nil {
				cache.setFinalized(chain, v)
			}
			return v, err
		})
		if finErr != nil {
			return false, finErr
		}
		v, ok := val.(uint64)
		if !ok {
			return false, fmt.Errorf("unexpected finalized block flight result %T", val)
		}
		finalized = v
	}
	if finalized < blockNumber {
		return false, nil
	}
	var head uint64
	if cached, ok := cache.getHeadWithMargin(chain, blockNumber, confirmations, finalityHeadCacheMargin); ok {
		head = cached
	} else {
		var regressed bool
		val, _, headErr := cache.doFlight(ctx, "head:"+chain, func(callCtx context.Context) (any, error) {
			h, err := pool.BlockNumber(callCtx)
			if err != nil {
				return nil, fmt.Errorf("BSC finality head: %w", err)
			}
			reg := uint64(0)
			if cache.updateHead(chain, h) {
				reg = 1
			}
			return [2]uint64{h, reg}, nil
		})
		if headErr != nil {
			return false, headErr
		}
		pair, ok := val.([2]uint64)
		if !ok {
			return false, fmt.Errorf("unexpected BSC head flight result %T", val)
		}
		head, regressed = pair[0], pair[1] != 0
		if regressed || (finalizedFromCache && head < finalized) {
			var finErr error
			finalized, finErr = fetchBSCFinalizedBlockNumber(ctx, pool)
			if finErr != nil {
				return false, finErr
			}
			cache.setFinalized(chain, finalized)
			if finalized < blockNumber {
				return false, nil
			}
		}
	}
	return head >= blockNumber && head-blockNumber >= confirmations, nil
}

// Bind a pool to the configured EIP-155 chain. A valid receipt from another
// EVM chain must never resolve a pending deposit.
func verifyChain(ctx context.Context, pool *rpc.Pool, chain string) error {
	var want uint64
	switch chain {
	case "ethereum":
		want = 1
	case "bsc":
		want = 56
	case "polygon":
		want = 137
	case "plasma":
		want = 9745
	case "arbitrum":
		want = 42161
	case "base":
		want = 8453
	case "xlayer":
		want = 196
	default:
		return fmt.Errorf("unsupported scan chain %q", chain)
	}
	raw, err := pool.Call(ctx, "eth_chainId", nil)
	if err != nil {
		return err
	}
	var quantity string
	if err := json.Unmarshal(raw, &quantity); err != nil {
		return err
	}
	got, err := hexQuantity(quantity)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("RPC chain mismatch for %s: got %d, want %d", chain, got, want)
	}
	return nil
}

// An endpoint's proof that it serves the configured chain is remembered for a
// few minutes. verifiedChainPool runs on every scan pass (every five seconds,
// several times per chain), and without this each run probed every configured
// endpoint again: dozens of eth_chainId requests a minute per chain, counted
// against the provider's daily allowance like any other call, for an answer that
// never changes. A failed probe is remembered only briefly, so a node that was
// merely busy is asked again within a pass or two and a dead one is not asked
// on every pass.
const (
	chainProofTTL     = 5 * time.Minute
	chainProofFailTTL = 10 * time.Second
)

var configuredChainProofTTL atomic.Int64 // nanoseconds; 0 uses chainProofTTL

// SetChainProofTTL overrides the cache TTL of successful eth_chainId proofs.
// Zero or negative restores the default (5 minutes).
func SetChainProofTTL(ttl time.Duration) {
	if ttl <= 0 {
		configuredChainProofTTL.Store(0)
		return
	}
	configuredChainProofTTL.Store(int64(ttl))
}

func effectiveChainProofTTL() time.Duration {
	if ns := configuredChainProofTTL.Load(); ns > 0 {
		return time.Duration(ns)
	}
	return chainProofTTL
}

// proofClock is a seam for tests. Guarded by proofClockMu so concurrent
// verifiedChainPool workers and test setup/teardown stay race-free.
var (
	proofClockMu sync.RWMutex
	proofClock   = time.Now
)

func nowProofClock() time.Time {
	proofClockMu.RLock()
	fn := proofClock
	proofClockMu.RUnlock()
	return fn()
}

func setProofClock(fn func() time.Time) func() time.Time {
	proofClockMu.Lock()
	previous := proofClock
	proofClock = fn
	proofClockMu.Unlock()
	return previous
}

type chainProof struct {
	err error // nil: proved to serve the chain
}

// Chain proofs are cached on the rpc.Pool lineage (shared across Snapshot /
// WithEndpoints derivatives, isolated from independent pools) rather than in a
// process-wide map. Production workers keep one long-lived Pool per chain and
// retain full 5m success / 10s failure caching across scan passes, while
// unrelated tests or temporary pools cannot poison each other on reused
// localhost ephemeral ports.
func cachedChainProof(pool *rpc.Pool, chain, endpoint string) (chainProof, bool) {
	err, ok := pool.CachedChainProof(chain, endpoint, nowProofClock())
	if !ok {
		return chainProof{}, false
	}
	return chainProof{err: err}, true
}

func storeChainProof(pool *rpc.Pool, chain, endpoint string, err error) {
	ttl := effectiveChainProofTTL()
	if err != nil {
		ttl = chainProofFailTTL
	}
	pool.StoreChainProof(chain, endpoint, err, nowProofClock(), ttl)
}

// Pool.Call rotates endpoints for every request. Checking chainId on just
// one request cannot authenticate a receipt fetched from another endpoint.
// Build an isolated pool containing only endpoints verified for this chain;
// never mutate the shared configured pool.
func verifiedChainPool(ctx context.Context, pool *rpc.Pool, chain string) (*rpc.Pool, error) {
	pool = pool.Snapshot()
	configured := pool.Endpoints()
	verified := make([]bool, len(configured))
	errs := make([]error, len(configured))
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var checks sync.WaitGroup
	jobs := make(chan int)
	for range min(4, len(configured)) {
		checks.Add(1)
		go func() {
			defer checks.Done()
			for index := range jobs {
				errs[index] = verifyChain(probe, pool.WithEndpoints(configured[index]), chain)
				verified[index] = errs[index] == nil
				if probe.Err() == nil { // an answer cut short by our own deadline proves nothing
					storeChainProof(pool, chain, configured[index], errs[index])
				}
			}
		}()
	}
	for index := range configured {
		if proof, ok := cachedChainProof(pool, chain, configured[index]); ok {
			errs[index] = proof.err
			verified[index] = proof.err == nil
			continue
		}
		select {
		case jobs <- index:
		case <-probe.Done():
			errs[index] = probe.Err()
		}
	}
	close(jobs)
	checks.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var endpoints []string
	for index, endpoint := range configured {
		if verified[index] {
			endpoints = append(endpoints, endpoint)
		}
	}
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("no verified RPC endpoints for %s: %w", chain, errors.Join(append(errs, errors.New("chain verification failed"))...))
	}
	return pool.WithEndpoints(strings.Join(endpoints, ",")), nil
}

type canonicalBlockHeader struct {
	number     uint64
	hash       string
	parentHash string
	timestamp  time.Time
}

func decodeCanonicalBlockHeader(raw json.RawMessage, blockNumber uint64) (canonicalBlockHeader, error) {
	var block struct {
		Number     string `json:"number"`
		Hash       string `json:"hash"`
		ParentHash string `json:"parentHash"`
		Timestamp  string `json:"timestamp"`
	}
	if err := json.Unmarshal(raw, &block); err != nil {
		return canonicalBlockHeader{}, fmt.Errorf("decode canonical block: %w", err)
	}
	number, err := hexQuantity(block.Number)
	if err != nil || number != blockNumber || !validHash(block.Hash) {
		return canonicalBlockHeader{}, fmt.Errorf("canonical block unavailable or malformed")
	}
	var blockTime time.Time
	if strings.TrimSpace(block.Timestamp) != "" {
		ts, tsErr := hexQuantity(block.Timestamp)
		if tsErr != nil || ts == 0 || ts > math.MaxInt64 {
			return canonicalBlockHeader{}, fmt.Errorf("canonical block timestamp malformed")
		}
		blockTime = time.Unix(int64(ts), 0).UTC()
	}
	return canonicalBlockHeader{
		number:     number,
		hash:       block.Hash,
		parentHash: block.ParentHash,
		timestamp:  blockTime,
	}, nil
}

func fetchCanonicalBlockHeader(ctx context.Context, pool *rpc.Pool, blockNumber uint64) (canonicalBlockHeader, error) {
	hdr, _, err := fetchCanonicalBlockHeaderEndpoint(ctx, pool, blockNumber)
	return hdr, err
}

func fetchCanonicalBlockHeaderEndpoint(ctx context.Context, pool *rpc.Pool, blockNumber uint64) (canonicalBlockHeader, string, error) {
	raw, endpoint, err := pool.CallEndpoint(ctx, "eth_getBlockByNumber", []any{fmt.Sprintf("0x%x", blockNumber), false})
	if err != nil {
		return canonicalBlockHeader{}, "", fmt.Errorf("canonical block: %w", err)
	}
	hdr, err := decodeCanonicalBlockHeader(raw, blockNumber)
	if err != nil {
		return canonicalBlockHeader{}, "", err
	}
	return hdr, endpoint, nil
}

// fetchBlockHeadersBatchEndpoint retrieves canonical block headers for
// [fromBlock, toBlock] from a single RPC endpoint (using a JSON-RPC batch when
// enabled, or pinning single calls to the first answering endpoint) so parentHash
// linkage checks and subsequent delta security logs stay bound to one fork view.
func fetchBlockHeadersBatchEndpoint(ctx context.Context, pool *rpc.Pool, fromBlock, toBlock uint64) ([]canonicalBlockHeader, string, error) {
	if toBlock < fromBlock {
		return nil, "", nil
	}
	count := int(toBlock - fromBlock + 1)
	if !pool.AutoBatchEnabled() || count == 1 {
		headers := make([]canonicalBlockHeader, count)
		hdr, ep, err := fetchCanonicalBlockHeaderEndpoint(ctx, pool, fromBlock)
		if err != nil {
			return nil, "", err
		}
		headers[0] = hdr
		queryPool := pool
		if ep != "" && len(pool.Endpoints()) > 1 {
			queryPool = pool.WithEndpoints(ep)
		}
		for i := 1; i < count; i++ {
			nextHdr, _, err := fetchCanonicalBlockHeaderEndpoint(ctx, queryPool, fromBlock+uint64(i))
			if err != nil {
				return nil, "", err
			}
			headers[i] = nextHdr
		}
		return headers, ep, nil
	}
	reqs := make([]rpc.BatchRequest, count)
	for i := 0; i < count; i++ {
		reqs[i] = rpc.BatchRequest{
			Method: "eth_getBlockByNumber",
			Params: []any{fmt.Sprintf("0x%x", fromBlock+uint64(i)), false},
		}
	}
	resps, ep, err := pool.CallBatchEndpoint(ctx, reqs)
	if err != nil {
		return nil, "", err
	}
	if len(resps) != count {
		return nil, "", fmt.Errorf("block header batch length mismatch: got %d, want %d", len(resps), count)
	}
	headers := make([]canonicalBlockHeader, count)
	for i, resp := range resps {
		if resp.Error != nil {
			return nil, "", resp.Error
		}
		header, decErr := decodeCanonicalBlockHeader(resp.Result, fromBlock+uint64(i))
		if decErr != nil {
			return nil, "", decErr
		}
		headers[i] = header
	}
	return headers, ep, nil
}

// VerifyCanonicalBlockTimestamp proves receipt's block is on the canonical chain
// and returns the block's non-zero UTC timestamp parsed from the same header response.
func VerifyCanonicalBlockTimestamp(ctx context.Context, pool *rpc.Pool, receipt *ReceiptCheck) (time.Time, error) {
	return verifyCanonicalBlockCachedWithTime(ctx, pool, "", receipt, nil, true)
}

func verifyCanonicalBlock(ctx context.Context, pool *rpc.Pool, receipt *ReceiptCheck) error {
	_, err := verifyCanonicalBlockCachedWithTime(ctx, pool, "", receipt, nil, false)
	return err
}

func verifyCanonicalBlockCached(ctx context.Context, pool *rpc.Pool, chain string, receipt *ReceiptCheck, cache *reconcileBatchCache) error {
	_, err := verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, false)
	return err
}

func verifyCanonicalBlockCachedWithTime(ctx context.Context, pool *rpc.Pool, chain string, receipt *ReceiptCheck, cache *reconcileBatchCache, requireTS bool) (time.Time, error) {
	ts, hit, contested := cache.lookupCanonical(chain, receipt.BlockNumber, receipt.BlockHash, requireTS)
	if hit {
		return ts, nil
	}
	var (
		header canonicalBlockHeader
		err    error
	)
	if cache != nil && !contested {
		flightKey := "blk:" + chain + ":" + strconv.FormatUint(receipt.BlockNumber, 10) + ":" + strconv.FormatBool(requireTS)
		var (
			val    any
			shared bool
		)
		val, shared, err = cache.doFlight(ctx, flightKey, func(callCtx context.Context) (any, error) {
			if cachedTS, ok, isContested := cache.lookupCanonical(chain, receipt.BlockNumber, receipt.BlockHash, requireTS); ok && !isContested {
				return canonicalBlockHeader{
					number:    receipt.BlockNumber,
					hash:      receipt.BlockHash,
					timestamp: cachedTS,
				}, nil
			}
			hdr, fetchErr := fetchCanonicalBlockHeader(callCtx, pool, receipt.BlockNumber)
			if fetchErr != nil {
				return canonicalBlockHeader{}, fetchErr
			}
			if recErr := cache.recordCanonicalHeader(chain, hdr, requireTS); recErr != nil {
				return canonicalBlockHeader{}, recErr
			}
			return hdr, nil
		})
		if err == nil {
			var ok bool
			header, ok = val.(canonicalBlockHeader)
			if !ok {
				return time.Time{}, fmt.Errorf("unexpected canonical header flight result %T", val)
			}
			if shared && !strings.EqualFold(header.hash, receipt.BlockHash) {
				// Coalesced header disagreed with this receipt; re-verify live so a
				// mid-flight reorg never falsely marks a reincluded tx non-canonical.
				contested = true
			} else {
				if !strings.EqualFold(header.hash, receipt.BlockHash) {
					return time.Time{}, ErrNonCanonicalBlock
				}
				return header.timestamp, nil
			}
		} else {
			return time.Time{}, err
		}
	}
	header, err = fetchCanonicalBlockHeader(ctx, pool, receipt.BlockNumber)
	if err != nil {
		if contested {
			// A cached header conflicted with a live receipt and could not be
			// re-verified; evict the contested entry so later rows must verify live.
			cache.evictCanonical(chain, receipt.BlockNumber)
		}
		return time.Time{}, err
	}
	if err := cache.recordCanonicalHeader(chain, header, requireTS); err != nil {
		return time.Time{}, err
	}
	if !strings.EqualFold(header.hash, receipt.BlockHash) {
		return time.Time{}, ErrNonCanonicalBlock
	}
	return header.timestamp, nil
}

func verifyReceiptTransfer(t Transfer, receipt *ReceiptCheck) error {
	if t.Amount == nil || t.LogIndex < 0 || !validHex(t.From, 20) || !validHex(t.To, 20) ||
		t.BlockNumber != receipt.BlockNumber || !strings.EqualFold(t.BlockHash, receipt.BlockHash) || !strings.EqualFold(t.TxHash, receipt.TxHash) {
		return ErrTransferMismatch
	}
	matches := 0
	for _, log := range receipt.Logs {
		index, err := hexQuantity(log.LogIndex)
		if err != nil {
			return fmt.Errorf("invalid receipt log index: %w", err)
		}
		if index != uint64(t.LogIndex) {
			continue
		}
		block, err := hexQuantity(log.BlockNumber)
		if err != nil || block != receipt.BlockNumber || log.Removed ||
			!strings.EqualFold(log.BlockHash, receipt.BlockHash) || !strings.EqualFold(log.TxHash, t.TxHash) ||
			!strings.EqualFold(log.Address, t.Token) || len(log.Topics) != 3 ||
			!strings.EqualFold(log.Topics[0], transferTopic) ||
			!validHex(log.Topics[1], 32) || !validHex(log.Topics[2], 32) ||
			!strings.EqualFold(log.Topics[1], padTopic(t.From)) || !strings.EqualFold(log.Topics[2], padTopic(t.To)) || !validHex(log.Data, 32) {
			return ErrTransferMismatch
		}
		amount, ok := new(big.Int).SetString(log.Data[2:], 16)
		if !ok || amount.Cmp(t.Amount) != 0 {
			return ErrTransferMismatch
		}
		matches++
	}
	if matches != 1 {
		return ErrTransferMismatch
	}
	return nil
}

// ExtractReceiptTransfers parses all valid, non-removed ERC-20 Transfer logs
// from an already-verified successful receipt.
func ExtractReceiptTransfers(chain string, receipt *ReceiptCheck) ([]Transfer, error) {
	if receipt == nil || receipt.Status != 1 {
		return nil, ErrTransferMismatch
	}
	var out []Transfer
	for _, log := range receipt.Logs {
		if log.Removed || len(log.Topics) != 3 || !strings.EqualFold(log.Topics[0], transferTopic) {
			continue
		}
		if !validHex(log.Address, 20) || !validHex(log.Topics[1], 32) || !validHex(log.Topics[2], 32) || !validHex(log.Data, 32) {
			continue
		}
		index, indexErr := hexQuantity(log.LogIndex)
		block, blockErr := hexQuantity(log.BlockNumber)
		if indexErr != nil || blockErr != nil || block != receipt.BlockNumber ||
			!strings.EqualFold(log.BlockHash, receipt.BlockHash) || !strings.EqualFold(log.TxHash, receipt.TxHash) {
			continue
		}
		amount, ok := new(big.Int).SetString(log.Data[2:], 16)
		if !ok || amount.Sign() <= 0 {
			continue
		}
		out = append(out, Transfer{
			Chain:       chain,
			TxHash:      strings.ToLower(receipt.TxHash),
			LogIndex:    int(index),
			From:        strings.ToLower(topicToAddress(log.Topics[1])),
			To:          strings.ToLower(topicToAddress(log.Topics[2])),
			Token:       strings.ToLower(log.Address),
			Amount:      amount,
			BlockNumber: receipt.BlockNumber,
			BlockHash:   receipt.BlockHash,
		})
	}
	return out, nil
}

// batchVerifyReceiptAndBlock compresses eth_getTransactionReceipt +
// eth_getBlockByNumber (and optionally finality tag + eth_blockNumber) into a
// single JSON-RPC batch HTTP round-trip, cutting 3~5 serial RTTs down to 1 RTT
// while preserving exact canonical-block, timestamp, and chain-finality rules.
func batchVerifyReceiptAndBlock(
	ctx context.Context,
	pool *rpc.Pool,
	chain string,
	txHash string,
	expectedBlock uint64,
	requireTS bool,
	cache *reconcileBatchCache,
) (receipt *ReceiptCheck, receiptErr error, blockTime time.Time, canonicalErr error) {
	if expectedBlock == 0 || pool == nil || !pool.AutoBatchEnabled() || pool.RequiresIndependentVerification() {
		receipt, receiptErr = VerifyTransaction(ctx, pool, txHash)
		if receiptErr != nil && !errors.Is(receiptErr, ErrTransactionReverted) {
			return receipt, receiptErr, time.Time{}, nil
		}
		blockTime, canonicalErr = verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
		return receipt, receiptErr, blockTime, canonicalErr
	}
	// If the canonical block header is already cached and doesn't need a refresh,
	// we only need the receipt RPC.
	reqs := []rpc.BatchRequest{
		{Method: "eth_getTransactionReceipt", Params: []any{txHash}},
		{Method: "eth_getBlockByNumber", Params: []any{fmt.Sprintf("0x%x", expectedBlock), false}},
	}
	resps, batchErr := pool.CallBatch(ctx, reqs)
	if len(resps) != len(reqs) {
		return nil, fmt.Errorf("get receipt: %w", batchErr), time.Time{}, nil
	}
	if resps[0].Error != nil {
		return nil, fmt.Errorf("get receipt: %w", resps[0].Error), time.Time{}, nil
	}
	receipt, receiptErr = decodeReceiptResult(resps[0].Result, txHash)
	if receiptErr != nil && !errors.Is(receiptErr, ErrTransactionReverted) {
		return receipt, receiptErr, time.Time{}, nil
	}
	if receipt.BlockNumber == expectedBlock && resps[1].Error == nil {
		header, decErr := decodeCanonicalBlockHeader(resps[1].Result, expectedBlock)
		if decErr == nil {
			if recErr := cache.recordCanonicalHeader(chain, header, requireTS); recErr != nil {
				return receipt, receiptErr, time.Time{}, recErr
			}
			if !strings.EqualFold(header.hash, receipt.BlockHash) {
				return receipt, receiptErr, time.Time{}, ErrNonCanonicalBlock
			}
			return receipt, receiptErr, header.timestamp, nil
		}
	}
	// Reorg moved tx to a different block or block header failed in batch: verify live.
	blockTime, canonicalErr = verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
	return receipt, receiptErr, blockTime, canonicalErr
}

// batchVerifyTransferWithFinality verifies receipt + canonical block + finality
// tag + head blockNumber in 1 JSON-RPC batch RTT for live processTransfer and
// pending reconciliation (compressing 5 serial RTTs -> 1 RTT).
func batchVerifyTransferWithFinality(
	ctx context.Context,
	pool *rpc.Pool,
	chain string,
	txHash string,
	expectedBlock uint64,
	confirmations uint64,
	requireTS bool,
	cache *reconcileBatchCache,
) (receipt *ReceiptCheck, receiptErr error, blockTime time.Time, final bool, verifyErr error) {
	if expectedBlock == 0 || pool == nil || !pool.AutoBatchEnabled() || pool.RequiresIndependentVerification() {
		receipt, receiptErr = VerifyTransaction(ctx, pool, txHash)
		if receiptErr != nil && !errors.Is(receiptErr, ErrTransactionReverted) {
			return receipt, receiptErr, time.Time{}, false, nil
		}
		blockTime, verifyErr = verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
		if verifyErr != nil || errors.Is(receiptErr, ErrTransactionReverted) {
			return receipt, receiptErr, blockTime, false, verifyErr
		}
		canonicalEpoch := cache.reorgEpoch(chain)
		final, verifyErr = transactionIsFinalForChainCached(ctx, pool, chain, receipt.BlockNumber, confirmations, cache)
		if verifyErr == nil && cache.reorgEpoch(chain) != canonicalEpoch {
			recheckTS, recheckErr := verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
			if recheckErr != nil {
				return receipt, receiptErr, time.Time{}, false, recheckErr
			}
			blockTime = recheckTS
		}
		return receipt, receiptErr, blockTime, final, verifyErr
	}

	// Sample reorgEpoch BEFORE reading any shared batchCache state (C3) so any
	// concurrent mid-batch reorg invalidates pre-reorg CallBatch results and
	// forces live canonical + finality re-verification without poisoning cache.
	canonicalEpochBefore := cache.reorgEpoch(chain)

	tag := "safe"
	if chain == "bsc" {
		tag = "finalized"
	}

	reqs := make([]rpc.BatchRequest, 0, 4)
	reqs = append(reqs, rpc.BatchRequest{Method: "eth_getTransactionReceipt", Params: []any{txHash}})
	reqs = append(reqs, rpc.BatchRequest{Method: "eth_getBlockByNumber", Params: []any{fmt.Sprintf("0x%x", expectedBlock), false}})

	tagIdx := -1
	var cachedTag uint64
	var hasCachedTag bool
	if chain == "bsc" {
		cachedTag, hasCachedTag = cache.getFinalized(chain)
	} else {
		cachedTag, hasCachedTag = cache.getSafe(chain)
	}
	if !hasCachedTag {
		tagIdx = len(reqs)
		reqs = append(reqs, rpc.BatchRequest{Method: "eth_getBlockByNumber", Params: []any{tag, false}})
	}

	headIdx := -1
	cachedHead, hasCachedHead := cache.getHeadWithMargin(chain, expectedBlock, confirmations, finalityHeadCacheMargin)
	if !hasCachedHead {
		headIdx = len(reqs)
		reqs = append(reqs, rpc.BatchRequest{Method: "eth_blockNumber"})
	}

	resps, batchErr := pool.CallBatch(ctx, reqs)
	if len(resps) != len(reqs) {
		return nil, fmt.Errorf("get receipt: %w", batchErr), time.Time{}, false, nil
	}
	if resps[0].Error != nil {
		return nil, fmt.Errorf("get receipt: %w", resps[0].Error), time.Time{}, false, nil
	}
	receipt, receiptErr = decodeReceiptResult(resps[0].Result, txHash)
	if receiptErr != nil && !errors.Is(receiptErr, ErrTransactionReverted) {
		return receipt, receiptErr, time.Time{}, false, nil
	}

	// If a concurrent worker detected a reorg while CallBatch was in flight, do
	// NOT write pre-reorg header/tag/head values into batchCache; re-verify live.
	if cache.reorgEpoch(chain) != canonicalEpochBefore {
		blockTime, verifyErr = verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
		if verifyErr != nil || errors.Is(receiptErr, ErrTransactionReverted) {
			return receipt, receiptErr, blockTime, false, verifyErr
		}
		liveEpoch := cache.reorgEpoch(chain)
		final, verifyErr = transactionIsFinalForChainCached(ctx, pool, chain, receipt.BlockNumber, confirmations, cache)
		if verifyErr == nil && final && cache.reorgEpoch(chain) != liveEpoch {
			recheckTS, recheckErr := verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
			if recheckErr != nil {
				return receipt, receiptErr, time.Time{}, false, recheckErr
			}
			blockTime = recheckTS
		}
		return receipt, receiptErr, blockTime, final, verifyErr
	}

	if receipt.BlockNumber == expectedBlock && resps[1].Error == nil {
		header, decErr := decodeCanonicalBlockHeader(resps[1].Result, expectedBlock)
		if decErr == nil {
			if recErr := cache.recordCanonicalHeader(chain, header, requireTS); recErr != nil {
				return receipt, receiptErr, time.Time{}, false, recErr
			}
			if !strings.EqualFold(header.hash, receipt.BlockHash) {
				return receipt, receiptErr, time.Time{}, false, ErrNonCanonicalBlock
			}
			blockTime = header.timestamp
		} else {
			blockTime, verifyErr = verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
			if verifyErr != nil {
				return receipt, receiptErr, time.Time{}, false, verifyErr
			}
		}
	} else {
		blockTime, verifyErr = verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
		if verifyErr != nil {
			return receipt, receiptErr, time.Time{}, false, verifyErr
		}
	}

	if errors.Is(receiptErr, ErrTransactionReverted) {
		return receipt, receiptErr, blockTime, false, nil
	}

	// Evaluate finality from the same batch responses (zero extra RTTs in steady state!).
	var tagVal uint64
	var tagErr error
	if tagIdx >= 0 {
		if resps[tagIdx].Error != nil {
			tagErr = resps[tagIdx].Error
		} else {
			var block struct {
				Number string `json:"number"`
			}
			if err := json.Unmarshal(resps[tagIdx].Result, &block); err != nil {
				tagErr = err
			} else if n, err := hexQuantity(block.Number); err != nil {
				tagErr = fmt.Errorf("%s block unavailable: %w", tag, err)
			} else {
				tagVal = n
				if cache.reorgEpoch(chain) == canonicalEpochBefore {
					if chain == "bsc" {
						cache.setFinalized(chain, tagVal)
					} else {
						cache.setSafe(chain, tagVal)
					}
				}
			}
		}
	} else {
		tagVal = cachedTag
	}

	if chain == "bsc" {
		if tagErr != nil {
			return receipt, receiptErr, blockTime, false, fmt.Errorf("BSC finalized block: %w", tagErr)
		}
		if tagVal < receipt.BlockNumber {
			return receipt, receiptErr, blockTime, false, nil
		}
	} else if tagErr == nil && receipt.BlockNumber > tagVal {
		return receipt, receiptErr, blockTime, false, nil
	}

	var head uint64
	if headIdx >= 0 {
		if resps[headIdx].Error != nil {
			return receipt, receiptErr, blockTime, false, fmt.Errorf("finality head: %w", resps[headIdx].Error)
		}
		var quantity string
		if err := json.Unmarshal(resps[headIdx].Result, &quantity); err != nil {
			return receipt, receiptErr, blockTime, false, fmt.Errorf("decode finality head: %w", err)
		}
		n, err := hexQuantity(quantity)
		if err != nil {
			return receipt, receiptErr, blockTime, false, fmt.Errorf("invalid finality head: %w", err)
		}
		head = n
		regressed := cache.updateHead(chain, head)
		if regressed || (tagErr == nil && head < tagVal) {
			// Mid-batch tip regression or head fell below finality tag:
			// fall back to live finality + canonical re-verification.
			final, verifyErr = transactionIsFinalForChainCached(ctx, pool, chain, receipt.BlockNumber, confirmations, cache)
			if verifyErr != nil {
				return receipt, receiptErr, blockTime, false, verifyErr
			}
			if final && cache.reorgEpoch(chain) != canonicalEpochBefore {
				recheckTS, recheckErr := verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
				if recheckErr != nil {
					return receipt, receiptErr, time.Time{}, false, recheckErr
				}
				blockTime = recheckTS
			}
			return receipt, receiptErr, blockTime, final, nil
		}
		final = head >= receipt.BlockNumber && head-receipt.BlockNumber >= confirmations
	} else if receipt.BlockNumber == expectedBlock {
		head = cachedHead
		final = head >= receipt.BlockNumber && head-receipt.BlockNumber >= confirmations
	} else {
		// Reinclusion moved block number: check finality live for the new height
		// and fall through to the post-finality canonical epoch recheck below.
		final, verifyErr = transactionIsFinalForChainCached(ctx, pool, chain, receipt.BlockNumber, confirmations, cache)
		if verifyErr != nil {
			return receipt, receiptErr, blockTime, false, verifyErr
		}
	}

	if final && cache.reorgEpoch(chain) != canonicalEpochBefore {
		recheckTS, recheckErr := verifyCanonicalBlockCachedWithTime(ctx, pool, chain, receipt, cache, requireTS)
		if recheckErr != nil {
			return receipt, receiptErr, time.Time{}, false, recheckErr
		}
		blockTime = recheckTS
	}
	return receipt, receiptErr, blockTime, final, nil
}

// VerifyObservedTransfer authenticates the exact mined transfer against a
// successful receipt and canonical block, without waiting to stop signing.
// Batches receipt + canonical block header into 1 HTTP RTT when supported.
func VerifyObservedTransfer(ctx context.Context, pool *rpc.Pool, t Transfer) error {
	receipt, receiptErr, _, canonicalErr := batchVerifyReceiptAndBlock(ctx, pool, t.Chain, t.TxHash, t.BlockNumber, false, nil)
	if receiptErr != nil {
		return receiptErr
	}
	if canonicalErr != nil {
		return canonicalErr
	}
	if t.Native {
		return verifyNativeTransfer(ctx, pool, t, receipt)
	}
	return verifyReceiptTransfer(t, receipt)
}

func hexQuantity(value string) (uint64, error) {
	if !strings.HasPrefix(value, "0x") || len(value) <= 2 {
		return 0, &rpc.Failure{Kind: "response"}
	}
	quantity, err := strconv.ParseUint(value[2:], 16, 64)
	if err != nil {
		return 0, &rpc.Failure{Kind: "response"}
	}
	return quantity, nil
}

func validHex(value string, size int) bool {
	if !strings.HasPrefix(value, "0x") || len(value) != 2+size*2 {
		return false
	}
	_, err := hex.DecodeString(value[2:])
	return err == nil
}

func validHash(hash string) bool { return validHex(hash, 32) && !IsZeroHash(hash) }

// IsZeroHash reports whether a hash is absent (used to reject unmined txs).
func IsZeroHash(hash string) bool {
	trimmed := strings.TrimPrefix(strings.ToLower(hash), "0x")
	return trimmed == "" || strings.Trim(trimmed, "0") == ""
}
