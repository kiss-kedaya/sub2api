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
// stored; errors and timeouts are never cached.
type reconcileBatchCache struct {
	byChain map[string]*chainReconcileCache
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
	return &reconcileBatchCache{byChain: make(map[string]*chainReconcileCache)}
}

func (c *reconcileBatchCache) reorgEpoch(name string) uint64 {
	if c == nil {
		return 0
	}
	if entry := c.byChain[name]; entry != nil {
		return entry.reorgEpoch
	}
	return 0
}

func (c *reconcileBatchCache) chain(name string) *chainReconcileCache {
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
	entry := cache.chain(chain)
	var (
		safe          uint64
		safeErr       error
		safeFromCache bool
	)
	if entry != nil && entry.hasSafe {
		safe = entry.safe
		safeFromCache = true
	} else {
		safe, safeErr = fetchSafeBlockNumber(ctx, pool)
		if safeErr == nil && entry != nil {
			entry.safe = safe
			entry.hasSafe = true
		}
	}
	if safeErr != nil && pool.RequiresIndependentVerification() {
		return false, fmt.Errorf("independent safe block: %w", safeErr)
	}
	if safeErr == nil && blockNumber > safe {
		return false, nil
	}
	var (
		head uint64
		err  error
	)
	if entry != nil && entry.hasHead && cachedHeadHasFinalityMargin(entry.head, blockNumber, confirmations, finalityHeadCacheMargin) {
		head = entry.head
	} else {
		head, err = fetchFinalityHead(ctx, pool)
		if err != nil {
			return false, err
		}
		regressed := false
		if entry != nil {
			if entry.hasHead && head < entry.head {
				// Mid-batch tip regression observed: flush cached headers and
				// finality heights so neither this row nor later rows can trust
				// pre-regression state.
				entry.resetForReorg()
				regressed = true
			}
			entry.head = head
			entry.hasHead = true
		}
		if (safeFromCache && (regressed || head < safe)) || (!safeFromCache && regressed && safeErr == nil) {
			// Live head regressed or fell below the cached safe height;
			// re-verify safe live before approving finality.
			safe, safeErr = fetchSafeBlockNumber(ctx, pool)
			if safeErr == nil && entry != nil {
				entry.safe = safe
				entry.hasSafe = true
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
	entry := cache.chain(chain)
	var (
		finalized          uint64
		finalizedFromCache bool
		err                error
	)
	if entry != nil && entry.hasFinalized {
		finalized = entry.finalized
		finalizedFromCache = true
	} else {
		finalized, err = fetchBSCFinalizedBlockNumber(ctx, pool)
		if err != nil {
			return false, err
		}
		if entry != nil {
			entry.finalized = finalized
			entry.hasFinalized = true
		}
	}
	if finalized < blockNumber {
		return false, nil
	}
	var head uint64
	if entry != nil && entry.hasHead && cachedHeadHasFinalityMargin(entry.head, blockNumber, confirmations, finalityHeadCacheMargin) {
		head = entry.head
	} else {
		head, err = pool.BlockNumber(ctx)
		if err != nil {
			return false, fmt.Errorf("BSC finality head: %w", err)
		}
		regressed := false
		if entry != nil {
			if entry.hasHead && head < entry.head {
				entry.resetForReorg()
				regressed = true
			}
			entry.head = head
			entry.hasHead = true
		}
		if regressed || (finalizedFromCache && head < finalized) {
			finalized, err = fetchBSCFinalizedBlockNumber(ctx, pool)
			if err != nil {
				return false, err
			}
			if entry != nil {
				entry.finalized = finalized
				entry.hasFinalized = true
			}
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

// proofClock is a seam for tests.
var proofClock = time.Now

type chainProof struct {
	err   error // nil: proved to serve the chain
	until time.Time
}

var chainProofs = struct {
	sync.Mutex
	byKey map[string]chainProof
}{byKey: make(map[string]chainProof)}

func chainProofKey(chain, endpoint string) string { return chain + "|" + endpoint }

func cachedChainProof(chain, endpoint string) (chainProof, bool) {
	chainProofs.Lock()
	defer chainProofs.Unlock()
	proof, ok := chainProofs.byKey[chainProofKey(chain, endpoint)]
	if !ok || !proofClock().Before(proof.until) {
		return chainProof{}, false
	}
	return proof, true
}

func storeChainProof(chain, endpoint string, err error) {
	ttl := effectiveChainProofTTL()
	if err != nil {
		ttl = chainProofFailTTL
	}
	chainProofs.Lock()
	defer chainProofs.Unlock()
	if len(chainProofs.byKey) > 4096 { // endpoints come from config; this is only a backstop
		chainProofs.byKey = make(map[string]chainProof)
	}
	chainProofs.byKey[chainProofKey(chain, endpoint)] = chainProof{err: err, until: proofClock().Add(ttl)}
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
					storeChainProof(chain, configured[index], errs[index])
				}
			}
		}()
	}
	for index := range configured {
		if proof, ok := cachedChainProof(chain, configured[index]); ok {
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

func fetchCanonicalBlockHeader(ctx context.Context, pool *rpc.Pool, blockNumber uint64) (canonicalBlockHeader, error) {
	raw, err := pool.Call(ctx, "eth_getBlockByNumber", []any{fmt.Sprintf("0x%x", blockNumber), false})
	if err != nil {
		return canonicalBlockHeader{}, fmt.Errorf("canonical block: %w", err)
	}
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
	entry := cache.chain(chain)
	contested := false
	if entry != nil && entry.canonical != nil {
		if hash, ok := entry.canonical[receipt.BlockNumber]; ok {
			if strings.EqualFold(hash, receipt.BlockHash) {
				var ts time.Time
				if entry.canonicalTimestamps != nil {
					ts = entry.canonicalTimestamps[receipt.BlockNumber]
				}
				if !requireTS || !ts.IsZero() {
					return ts, nil
				}
			} else {
				contested = true
			}
		}
	}
	header, err := fetchCanonicalBlockHeader(ctx, pool, receipt.BlockNumber)
	if err != nil {
		if contested && entry != nil && entry.canonical != nil {
			// A cached header conflicted with a live receipt and could not be
			// re-verified; evict the contested entry so later rows must verify live.
			delete(entry.canonical, receipt.BlockNumber)
			delete(entry.canonicalParents, receipt.BlockNumber)
			delete(entry.canonicalTimestamps, receipt.BlockNumber)
		}
		return time.Time{}, err
	}
	if entry != nil {
		sameHeightConflict := false
		if prevHash, hadPrev := entry.canonical[receipt.BlockNumber]; hadPrev && !strings.EqualFold(prevHash, header.hash) {
			sameHeightConflict = true
		}
		parentConflict := false
		if receipt.BlockNumber > 0 && header.parentHash != "" {
			if parentPrev, ok := entry.canonical[receipt.BlockNumber-1]; ok && !strings.EqualFold(parentPrev, header.parentHash) {
				parentConflict = true
			}
		}
		childConflict := false
		if receipt.BlockNumber < math.MaxUint64 {
			if childParent, ok := entry.canonicalParents[receipt.BlockNumber+1]; ok && validHash(childParent) && !strings.EqualFold(childParent, header.hash) {
				childConflict = true
			}
		}
		if sameHeightConflict || parentConflict || childConflict {
			// A mid-batch reorg replaced a previously cached canonical block or
			// contradicted a cached adjacent block: drop stale headers and finality
			// heights for this chain before storing the refreshed header (or
			// rejecting an incomplete header missing its timestamp) so later
			// rows never see pre-reorg state.
			entry.resetForReorg()
		}
		if requireTS && header.timestamp.IsZero() {
			return time.Time{}, fmt.Errorf("canonical block timestamp missing")
		}
		if entry.canonical == nil {
			entry.canonical = make(map[uint64]string)
		}
		entry.canonical[receipt.BlockNumber] = header.hash
		if !header.timestamp.IsZero() {
			if entry.canonicalTimestamps == nil {
				entry.canonicalTimestamps = make(map[uint64]time.Time)
			}
			entry.canonicalTimestamps[receipt.BlockNumber] = header.timestamp
		}
		if validHash(header.parentHash) {
			if entry.canonicalParents == nil {
				entry.canonicalParents = make(map[uint64]string)
			}
			entry.canonicalParents[receipt.BlockNumber] = header.parentHash
		}
	} else if requireTS && header.timestamp.IsZero() {
		return time.Time{}, fmt.Errorf("canonical block timestamp missing")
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

// VerifyObservedTransfer authenticates the exact mined transfer against a
// successful receipt and canonical block, without waiting to stop signing.
func VerifyObservedTransfer(ctx context.Context, pool *rpc.Pool, t Transfer) error {
	receipt, err := VerifyTransaction(ctx, pool, t.TxHash)
	if err != nil {
		return err
	}
	if err := verifyCanonicalBlock(ctx, pool, receipt); err != nil {
		return err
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
