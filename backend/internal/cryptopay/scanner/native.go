package scanner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

// NativeToken is the pseudo-contract that identifies a chain's native mainnet
// coin: ETH on Ethereum, BNB on BSC. It is deliberately not a hex address.
//
// The whole deposit pipeline keys on one opaque token string: the scanner's
// allowlist (ChainConfig.Native + Decimals), the ledger identity
// (chain, tx_hash, log_index), the sweep token map and the balance reader's
// "chain|token" lookup. Reusing that string as the native asset identifier is
// what lets native-coin deposits share the existing idempotency, confirmation
// and crediting path instead of growing a second ledger.
const NativeToken = "native"

// NativeLogIndex is the synthetic log index persisted for a native-coin
// deposit. A native transfer emits no log, so there is no log index to reuse,
// yet uq_deposit_tx_chain_hash_log is (chain, tx_hash, log_index) and the row
// needs an identity. A transaction carries at most one native value transfer
// (one `to`/`value` pair), and no real log index reaches this value, so a
// native deposit and a token deposit mined in the same transaction stay
// distinct rows.
const NativeLogIndex = 2_000_000_000

// Native discovery sources. TxList polls an Etherscan-compatible account API
// once per watched address per interval; Blocks reads every block with full
// transactions (one request per block: 28800/day on BSC). Blocks is the default
// and the zero value, so an unset source keeps the existing block behaviour;
// TxList is an explicit operator choice.
const (
	NativeScanTxList = "txlist"
	NativeScanBlocks = "blocks"
)

// ErrTransactionNotFound means the node answered null for a transaction hash
// whose receipt it already served. That is a lagging endpoint, not a reorg, so
// callers keep the observation retryable instead of concluding anything.
var ErrTransactionNotFound = errors.New("transaction not found")

// nativeTxJSON decodes `to` as a pointer because contract creation carries
// JSON null. A null recipient is never a deposit to us.
type nativeTxJSON struct {
	Hash  string  `json:"hash"`
	From  string  `json:"from"`
	To    *string `json:"to"`
	Value string  `json:"value"`
}

type nativeBlock struct {
	Number       string         `json:"number"`
	Hash         string         `json:"hash"`
	ParentHash   string         `json:"parentHash"`
	Transactions []nativeTxJSON `json:"transactions"`
}

const (
	defaultNativeBlockCacheTTL        = 30 * time.Second
	defaultNativeBlockCacheMaxEntries = 512
)

type nativeBlockKey struct {
	chain string
	block uint64
}

type cachedNativeTx struct {
	hash  string
	from  string
	to    string
	value *big.Int
}

type cachedNativeBlock struct {
	number     uint64
	hash       string
	parentHash string
	txs        []cachedNativeTx
	fetchedAt  time.Time
}

// nativeBlockCache caches parsed positive-value native transactions per
// (chain, blockNumber) with a short TTL and bounded capacity for observeHead
// under NativeScanBlocks. Caching parsed transactions (rather than recipient-
// filtered transfers) ensures newly assigned deposit addresses are never missed
// while avoiding repeated eth_getBlockByNumber(block, true) fetches across ticks.
// Forward durable scans bypass this cache so confirmed cursor advancement always
// reads canonical blocks directly from RPC.
type nativeBlockCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	clock      func() time.Time
	entries    map[nativeBlockKey]cachedNativeBlock
}

func newNativeBlockCache(ttl time.Duration, maxEntries int, clock func() time.Time) *nativeBlockCache {
	if ttl <= 0 {
		ttl = defaultNativeBlockCacheTTL
	}
	if maxEntries <= 0 {
		maxEntries = defaultNativeBlockCacheMaxEntries
	}
	if clock == nil {
		clock = time.Now
	}
	return &nativeBlockCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		clock:      clock,
		entries:    make(map[nativeBlockKey]cachedNativeBlock),
	}
}

func (c *nativeBlockCache) now() time.Time {
	if c == nil || c.clock == nil {
		return time.Now()
	}
	return c.clock()
}

func (c *nativeBlockCache) get(chain string, block uint64) (cachedNativeBlock, bool) {
	if c == nil {
		return cachedNativeBlock{}, false
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	key := nativeBlockKey{chain: chain, block: block}
	entry, ok := c.entries[key]
	if !ok {
		return cachedNativeBlock{}, false
	}
	age := now.Sub(entry.fetchedAt)
	if age < 0 || age >= c.ttl {
		delete(c.entries, key)
		return cachedNativeBlock{}, false
	}
	return entry, true
}

// put stores blk and checks whether its parentHash contradicts a cached
// predecessor for the same chain. On mismatch (reorg), all older cached blocks
// for chain are evicted and reorgDetected is returned as true.
func (c *nativeBlockCache) put(chain string, blk cachedNativeBlock) (reorgDetected bool) {
	if c == nil {
		return false
	}
	now := c.now()
	if blk.fetchedAt.IsZero() {
		blk.fetchedAt = now
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[nativeBlockKey]cachedNativeBlock)
	}
	if blk.number > 0 && validHash(blk.parentHash) {
		if prev, ok := c.entries[nativeBlockKey{chain: chain, block: blk.number - 1}]; ok && !strings.EqualFold(prev.hash, blk.parentHash) {
			reorgDetected = true
		}
	}
	if !reorgDetected && validHash(blk.hash) {
		if next, ok := c.entries[nativeBlockKey{chain: chain, block: blk.number + 1}]; ok && validHash(next.parentHash) && !strings.EqualFold(next.parentHash, blk.hash) {
			reorgDetected = true
		}
	}
	if reorgDetected {
		for k := range c.entries {
			if k.chain == chain {
				delete(c.entries, k)
			}
		}
	}
	key := nativeBlockKey{chain: chain, block: blk.number}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		// Evict expired entries first; if still full, evict the oldest entry.
		for k, v := range c.entries {
			if age := now.Sub(v.fetchedAt); age < 0 || age >= c.ttl {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= c.maxEntries {
			var oldestKey nativeBlockKey
			var oldestAt time.Time
			first := true
			for k, v := range c.entries {
				if first || v.fetchedAt.Before(oldestAt) {
					oldestKey = k
					oldestAt = v.fetchedAt
					first = false
				}
			}
			if !first {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[key] = blk
	return reorgDetected
}

func (c *nativeBlockCache) invalidateChain(chain string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if k.chain == chain {
			delete(c.entries, k)
		}
	}
}

func filterCachedNativeTransfers(chain string, blk cachedNativeBlock, recipients map[string]struct{}) []Transfer {
	var out []Transfer
	for _, tx := range blk.txs {
		if _, ok := recipients[tx.to]; !ok {
			continue
		}
		out = append(out, Transfer{
			Chain:       chain,
			TxHash:      tx.hash,
			LogIndex:    NativeLogIndex,
			From:        tx.from,
			To:          tx.to,
			Token:       NativeToken,
			Amount:      new(big.Int).Set(tx.value),
			Native:      true,
			BlockNumber: blk.number,
			BlockHash:   blk.hash,
		})
	}
	return out
}

// ScanNativeRange finds native-coin deposits in [fromBlock, toBlock].
//
// EVM exposes native value transfers only in transactions, never in logs, so
// this cannot reuse the ERC-20 eth_getLogs path: it reads each block with full
// transactions and matches `to == a watched recipient && value > 0`. Blocks are
// read concurrently through the same pool and the same bounded worker count as
// the log scan, and the result is assembled in block order so it is identical
// to a sequential scan.
//
// A token transfer is never reported here: its transaction `to` is the token
// contract, not our deposit address.
func (s *EVMScanner) ScanNativeRange(ctx context.Context, chain string, fromBlock, toBlock uint64, recipients []string) ([]Transfer, error) {
	if len(recipients) == 0 || toBlock < fromBlock {
		return nil, nil
	}
	// A range wider than this cannot come from the configured scan span and
	// would be turned into an absurd allocation below.
	if toBlock-fromBlock >= 1<<31 {
		return nil, fmt.Errorf("native scan range %d-%d is too wide", fromBlock, toBlock)
	}
	recipientSet := make(map[string]struct{}, len(recipients))
	for _, r := range recipients {
		recipientSet[strings.ToLower(r)] = struct{}{}
	}

	blocks := int(toBlock - fromBlock + 1)
	results := make([]batchResult, blocks)
	fromCache := make([]bool, blocks)
	blockHashes := make([]string, blocks)
	parentHashes := make([]string, blocks)
	var reorgDetected atomic.Bool
	scanBlock := func(index int) {
		block := fromBlock + uint64(index)
		transfers, cached, reorg, hash, parentHash, err := s.nativeBlockTransfers(ctx, chain, block, recipientSet)
		fromCache[index] = cached
		blockHashes[index] = hash
		parentHashes[index] = parentHash
		if reorg {
			reorgDetected.Store(true)
		}
		results[index] = batchResult{done: true, transfers: transfers, err: err}
	}
	workers := s.scanWorkers()
	refetchCachedOnReorg := func(w int) {
		// If a freshly fetched block revealed a parentHash mismatch against a cached
		// block (or against an adjacent block fetched in this same window), clear
		// the chain cache and invalidate every affected slot BEFORE checking
		// ctx.Err() or starting re-fetch so cancellation, timeout, or repeated
		// fork splits can never return stale pre-reorg transfers as done with nil err.
		for attempt := 0; ; attempt++ {
			reorg := reorgDetected.Swap(false)
			invalidate := make([]bool, blocks)
			hasMismatch := false
			if reorg {
				for index, wasCached := range fromCache {
					if wasCached {
						invalidate[index] = true
					}
				}
			}
			for i := 0; i+1 < blocks; i++ {
				if !results[i].done || results[i].err != nil || !results[i+1].done || results[i+1].err != nil {
					continue
				}
				if !validHash(blockHashes[i]) || !validHash(parentHashes[i+1]) {
					continue
				}
				if !strings.EqualFold(blockHashes[i], parentHashes[i+1]) {
					hasMismatch = true
					break
				}
			}
			if hasMismatch {
				// Any adjacent parentHash mismatch inside the window leaves the fork
				// identity of every completed block in this window unproven (whether
				// it came from cache or RPC). Invalidate all completed slots and
				// rebuild from scratch (or return an incomplete-range error once the
				// recovery bound is exhausted).
				for j := 0; j < blocks; j++ {
					if results[j].done && results[j].err == nil {
						invalidate[j] = true
					}
				}
			}
			if !reorg && !hasMismatch {
				return
			}
			var refetchIndices []int
			for index, marked := range invalidate {
				if marked {
					fromCache[index] = false
					blockHashes[index] = ""
					parentHashes[index] = ""
					results[index] = batchResult{}
					refetchIndices = append(refetchIndices, index)
				}
			}
			// Evict the chain cache before re-fetching so an out-of-order stale
			// put() during a concurrent reorg cannot poison the re-fetch.
			s.nativeCache.invalidateChain(chain)
			if len(refetchIndices) == 0 || ctx.Err() != nil || attempt >= 2 {
				return
			}
			runBatches(ctx, len(refetchIndices), w, func(i int) { scanBlock(refetchIndices[i]) })
		}
	}
	runBatches(ctx, blocks, workers, scanBlock)
	refetchCachedOnReorg(workers)
	// Re-run only the blocks that failed transiently, a little later and with fewer
	// requests in flight each round, exactly as scanRange does for address batches.
	//
	// A window is complete only when EVERY block answered, and a window is hundreds
	// of blocks of ~160 KB each. A public node answers a burst of block reads with
	// 429 for a few of them; without this one rejected block failed the window and
	// the next pass downloaded all of it again (BSC, 2026-11-26: ~1 call per block,
	// ~2.2 blocks/s, the cursor falling behind). The blocks that answered keep their
	// result, so a 429 costs one block's retry, not the window. A block that is not
	// re-run keeps its error, so nothing is ever reported scanned that was not.
	// Retries happen only when part of the window answered (the node is up and
	// throttling the burst); an outage or an exhausted quota is left to the next pass.
	for round := 0; round < maxBatchRetryRounds && ctx.Err() == nil; round++ {
		var failed []int
		answered := false
		for index, result := range results {
			switch {
			case !result.done:
			case result.err == nil:
				answered = true
			case retryableBatchFailure(result.err):
				failed = append(failed, index)
			}
		}
		if !answered || len(failed) == 0 || !sleepOrDone(ctx, batchRetryDelay(round)) {
			break
		}
		workers = max(workers/2, 1)
		runBatches(ctx, len(failed), workers, func(i int) { scanBlock(failed[i]) })
		refetchCachedOnReorg(workers)
	}

	// Assemble strictly by block index: neither the transfer order nor the
	// joined error order depends on which request finished first.
	var out []Transfer
	var scanErrs []error
	unscanned := -1
	for index, result := range results {
		switch {
		case !result.done:
			// Never started because ctx ended first. Skipping it silently
			// would report a partly scanned range as complete.
			if unscanned < 0 {
				unscanned = index
			}
		case result.err != nil:
			scanErrs = append(scanErrs, result.err)
		default:
			out = append(out, result.transfers...)
		}
	}
	if unscanned >= 0 {
		cause := errors.New("native block was not scanned")
		if ctxErr := ctx.Err(); ctxErr != nil {
			cause = rpc.NewTransportFailure(ctxErr)
		}
		scanErrs = append(scanErrs, fmt.Errorf("native block %d of %d-%d: %w",
			fromBlock+uint64(unscanned), fromBlock, toBlock, cause))
	}
	return out, errors.Join(scanErrs...)
}

// nativeBlockTransfers reads one block with full transactions and returns the
// native transfers that paid a watched recipient.
func (s *EVMScanner) nativeBlockTransfers(ctx context.Context, chain string, block uint64, recipients map[string]struct{}) (transfers []Transfer, fromCache bool, reorgDetected bool, blockHash string, parentHash string, err error) {
	if s.nativeCache != nil {
		if cached, ok := s.nativeCache.get(chain, block); ok {
			return filterCachedNativeTransfers(chain, cached, recipients), true, false, cached.hash, cached.parentHash, nil
		}
	}
	raw, _, err := s.pool.CallEndpoint(ctx, "eth_getBlockByNumber", []any{fmt.Sprintf("0x%x", block), true})
	if err != nil {
		return nil, false, false, "", "", err
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		// A node that cannot answer for this height would otherwise be
		// indistinguishable from a block with no deposits.
		return nil, false, false, "", "", &rpc.Failure{Kind: "response"}
	}
	var decoded nativeBlock
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, false, false, "", "", fmt.Errorf("getBlock decode: %w", err)
	}
	// The answer must be the block that was asked for. A lagging or faulty
	// endpoint must not be able to shift a deposit onto another height.
	number, err := hexQuantity(decoded.Number)
	if err != nil || number != block || !validHash(decoded.Hash) {
		return nil, false, false, "", "", &rpc.Failure{Kind: "response"}
	}
	var parsed []cachedNativeTx
	if s.nativeCache != nil {
		parsed = make([]cachedNativeTx, 0, len(decoded.Transactions))
	}
	var out []Transfer
	for _, tx := range decoded.Transactions {
		if tx.To == nil || !validHex(tx.Hash, 32) || !validHex(*tx.To, 20) || !validHex(tx.From, 20) {
			continue
		}
		// `value` is a hex quantity with an 0x prefix; the scan needs the full
		// 256-bit range, so it cannot use hexQuantity's uint64 decoder.
		value, ok := new(big.Int).SetString(strings.TrimPrefix(tx.Value, "0x"), 16)
		if !ok || value.Sign() <= 0 {
			// value == 0 pays nothing: a plain contract call, not a deposit.
			continue
		}
		to := strings.ToLower(*tx.To)
		from := strings.ToLower(tx.From)
		hash := strings.ToLower(tx.Hash)
		if s.nativeCache != nil {
			parsed = append(parsed, cachedNativeTx{
				hash:  hash,
				from:  from,
				to:    to,
				value: new(big.Int).Set(value),
			})
		}
		if _, watched := recipients[to]; !watched {
			continue
		}
		out = append(out, Transfer{
			Chain:       chain,
			TxHash:      hash,
			LogIndex:    NativeLogIndex,
			From:        from,
			To:          to,
			Token:       NativeToken,
			Amount:      value,
			Native:      true,
			BlockNumber: block,
			BlockHash:   decoded.Hash,
		})
	}
	if s.nativeCache != nil {
		reorgDetected = s.nativeCache.put(chain, cachedNativeBlock{
			number:     block,
			hash:       decoded.Hash,
			parentHash: decoded.ParentHash,
			txs:        parsed,
			fetchedAt:  s.nativeCache.now(),
		})
	}
	return out, false, reorgDetected, decoded.Hash, decoded.ParentHash, nil
}

// fetchNativeTransaction loads the mined transaction a native deposit claims
// to be. Transport and decode failures are inconclusive: the caller keeps the
// observation retryable.
func fetchNativeTransaction(ctx context.Context, pool *rpc.Pool, txHash string) (nativeTxJSON, error) {
	raw, err := pool.Call(ctx, "eth_getTransactionByHash", []any{txHash})
	if err != nil {
		return nativeTxJSON{}, err
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nativeTxJSON{}, ErrTransactionNotFound
	}
	var decoded nativeTxJSON
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nativeTxJSON{}, fmt.Errorf("decode native transaction: %w", err)
	}
	return decoded, nil
}

// verifyNativeTransfer authenticates a native-coin deposit against the mined
// transaction itself: the receipt proves the transaction succeeded and is
// canonical, and to/value/from prove it paid the address that was observed.
//
// A token transfer can never satisfy this: its transaction `to` is the token
// contract, so it does not match the watched deposit address.
func verifyNativeTransfer(ctx context.Context, pool *rpc.Pool, t Transfer, receipt *ReceiptCheck) error {
	if t.Amount == nil || t.Amount.Sign() <= 0 || !t.Native ||
		!validHex(t.From, 20) || !validHex(t.To, 20) ||
		t.BlockNumber != receipt.BlockNumber ||
		// The txlist scan path has no block hash to compare (an account API
		// answers transactions, not blocks). The receipt below still proves the
		// canonical block for this exact transaction hash, and the height must
		// match what was reported. An observed block hash is always enforced.
		(t.BlockHash != "" && !strings.EqualFold(t.BlockHash, receipt.BlockHash)) ||
		!strings.EqualFold(t.TxHash, receipt.TxHash) {
		return ErrTransferMismatch
	}
	tx, err := fetchNativeTransaction(ctx, pool, t.TxHash)
	if err != nil {
		return err
	}
	if tx.To == nil ||
		!strings.EqualFold(tx.Hash, t.TxHash) ||
		!strings.EqualFold(*tx.To, t.To) || !strings.EqualFold(tx.From, t.From) {
		return ErrTransferMismatch
	}
	value, ok := new(big.Int).SetString(strings.TrimPrefix(tx.Value, "0x"), 16)
	if !ok || value.Sign() <= 0 || value.Cmp(t.Amount) != 0 {
		return ErrTransferMismatch
	}
	return nil
}
