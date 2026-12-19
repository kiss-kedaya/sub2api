// Package scanner watches configured chains for incoming deposits.
package scanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

// Transfer is one observed token transfer.
type Transfer struct {
	Chain    string
	TxHash   string
	LogIndex int
	From     string
	To       string
	Token    string // contract address (lowercase), or NativeToken
	// Native marks a mainnet-coin transfer (ETH/BNB). It carries no ERC-20
	// log, so it is verified against the transaction's to/value instead of a
	// Transfer event; see verifyNativeTransfer.
	Native         bool
	Amount         *big.Int
	Decimals       int
	BlockNumber    uint64
	BlockHash      string
	BlockTimestamp time.Time
}

// ERC20 Transfer(address,address,uint256) topic0.
const transferTopic = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"

// batchSize bounds how many addresses go into one eth_getLogs filter.
const batchSize = 200

// unfilteredGetLogsMaxBlocks caps the block span eligible for the single-call
// unfiltered ERC-20 Transfer eth_getLogs optimization (address=tokens,
// topics=[TransferTopic]) with O(1) in-memory matching for both deposits (to)
// and outflow security (from). Steady-state 1~5s scans fall well inside 32 blocks.
var unfilteredGetLogsMaxBlocks uint64 = 32

// unfilteredGetLogsMaxResults is the conservative silent-truncation guard for
// unfiltered eth_getLogs: some public RPCs silently cap responses at 5,000 or
// 10,000 logs without returning an error. Reaching this threshold immediately
// rejects the unfiltered answer, remembers the endpoint as unfiltered-unsafe,
// and falls back to sharded 200-address filters so zero deposits/outflows drop.
var unfilteredGetLogsMaxResults = 4000

// scanBatchConcurrency bounds how many address batches of one scanRange have an
// eth_getLogs request in flight at once. A pool of thousands of addresses is
// dozens of batches, and issuing them one after another made a single 2000
// block range take most of maxScanTimePerChain. The value is a small ceiling,
// not a throughput target: per-endpoint pacing (rpc.EndpointThrottle) still
// spaces request starts, and a var only so tests can pin it.
var scanBatchConcurrency = 8

// scanBatchesPerEndpoint caps the in-flight requests per node the pool can rotate
// over. A chain served by a single public node must not get eight simultaneous
// getLogs calls: a rate limit there fails the batch, the cursor stays put, and the
// next pass repeats the same burst. Chains with several nodes still run at
// scanBatchConcurrency.
var scanBatchesPerEndpoint = 4

// maxBatchRetryRounds is how many extra rounds one scanRange spends re-running
// ONLY the address batches that failed on a transient error.
//
// A range is complete only when every one of its address batches succeeded, and a
// chain with a few thousand watched addresses has a dozen of them. Public nodes
// answer a burst of simultaneous getLogs calls with 429 for a few of them; with no
// retry one rejected batch failed the whole range, the next pass redid ALL the
// batches in the same burst, and a chain could go hours without finishing a range
// (Polygon on 2026-11-24: success per range = (1-p)^13). Re-running just the
// failed batches after a short wait, with fewer in flight each round, turns that
// into a handful of extra requests.
//
// Retries happen only when part of the range succeeded: that is the evidence the
// pool is answering and merely throttling the burst. A range where every batch
// failed means an outage or an exhausted allowance; waiting inside the call would
// only lengthen the pass (which holds the scan lock) and spend more requests, so
// the next pass and the chain's own backoff handle it.
const maxBatchRetryRounds = 3

// batchRetryDelay is the wait before retry round `round` (0-based): about 0.5s,
// 1s, 2s, jittered. A var so tests do not sleep.
var batchRetryDelay = func(round int) time.Duration {
	delay := (500 * time.Millisecond) << round
	return delay/2 + time.Duration(rand.Int63n(int64(delay/2)+1))
}

// retryableBatchFailure reports whether a failed batch is worth asking again right
// away: a rate limit, a 5xx or a timeout. Anything else (an invalid response, a
// rejected range that splitting could not fix, an exhausted daily quota) would
// fail the same way, so retrying it only spends requests.
func retryableBatchFailure(err error) bool {
	var failure *rpc.Failure
	if !errors.As(err, &failure) || failure.Quota {
		return false
	}
	if failure.IsTransient() {
		return true
	}
	return failure.Kind == "remote" && failure.Reason == "rate limited"
}

// sleepOrDone waits for d or for ctx, and reports whether the full wait elapsed.
func sleepOrDone(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// scanWorkers is how many address batches of one scanRange may be in flight.
func (s *EVMScanner) scanWorkers() int {
	if s.concurrency != 0 {
		return min(max(s.concurrency, 1), 64)
	}
	workers := scanBatchConcurrency
	if s.pool != nil {
		if nodes := len(s.pool.Endpoints()); nodes > 0 {
			workers = min(workers, nodes*scanBatchesPerEndpoint)
		}
	}
	return max(workers, 1)
}

// evmFirstRunLookback is how far back the first scan reaches so deposits
// landing just before boot are still caught. Bounded: full-history backfill
// is the reconciliation job's concern, not the live scanner's.
const evmFirstRunLookback = 200

type unfilteredLogsEntry struct {
	chain     string
	from      uint64
	to        uint64
	tokensKey string
	logs      []evmLog
}

// unfilteredLogsCache shares the raw Transfer logs fetched by one unfiltered
// eth_getLogs call across security (from) and deposit (to) matching within the
// same scan pass or observation window, cutting 2*26=52 RPCs down to 1.
type unfilteredLogsCache struct {
	mu      sync.Mutex
	entries []unfilteredLogsEntry
}

func normalizeTokensKey(tokens []string) string {
	if len(tokens) == 0 {
		return ""
	}
	lower := make([]string, len(tokens))
	for i, t := range tokens {
		lower[i] = strings.ToLower(strings.TrimSpace(t))
	}
	// Small slice (typically 1-3 stablecoin contracts): insertion sort avoids importing sort.
	for i := 1; i < len(lower); i++ {
		v := lower[i]
		j := i - 1
		for j >= 0 && lower[j] > v {
			lower[j+1] = lower[j]
			j--
		}
		lower[j+1] = v
	}
	return strings.Join(lower, ",")
}

func (c *unfilteredLogsCache) put(chain string, from, to uint64, tokens []string, logs []evmLog) {
	if c == nil || to < from {
		return
	}
	key := normalizeTokensKey(tokens)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= 16 {
		c.entries = c.entries[len(c.entries)-15:]
	}
	c.entries = append(c.entries, unfilteredLogsEntry{
		chain:     chain,
		from:      from,
		to:        to,
		tokensKey: key,
		logs:      logs,
	})
}

func (c *unfilteredLogsCache) lookup(chain string, from, to uint64, tokens []string) ([]evmLog, bool) {
	if c == nil || to < from {
		return nil, false
	}
	key := normalizeTokensKey(tokens)
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.entries) - 1; i >= 0; i-- {
		e := c.entries[i]
		if e.chain == chain && e.tokensKey == key && e.from <= from && e.to >= to {
			return e.logs, true
		}
	}
	return nil, false
}

// EVMScanner scans ERC20 transfers for a set of watched addresses.
type EVMScanner struct {
	pool              *rpc.Pool
	concurrency       int
	addressBatchSize  int
	historicalWitness bool
	nativeCache       *nativeBlockCache
	logsCache         *unfilteredLogsCache
}

// evmScanner carries the same per-chain override into security, observation and
// durable scans, including both logs and native blocks.
func (c ChainConfig) evmScanner(pool *rpc.Pool) *EVMScanner {
	return &EVMScanner{
		pool:             pool,
		concurrency:      c.ScanConcurrency,
		addressBatchSize: c.AddressBatchSize,
		logsCache:        &unfilteredLogsCache{},
	}
}

func NewEVMScanner(pool *rpc.Pool) *EVMScanner {
	return &EVMScanner{pool: pool, logsCache: &unfilteredLogsCache{}}
}

func (s *EVMScanner) withHistoricalWitness() *EVMScanner {
	cp := *s
	cp.historicalWitness = true
	// Historical replay must never reuse forward-pass log cache across reorg/late-index windows.
	cp.logsCache = nil
	return &cp
}

func (s *EVMScanner) withNativeCache(c *nativeBlockCache) *EVMScanner {
	cp := *s
	cp.nativeCache = c
	return &cp
}

func (s *EVMScanner) effectiveBatchSize() int {
	size := s.addressBatchSize
	if size <= 0 {
		size = batchSize
	}
	if s.pool != nil {
		if limits, ok := s.pool.TightestLimits(); ok && limits.MaxAddresses > 0 && limits.MaxAddresses < size {
			size = limits.MaxAddresses
		}
		if topicLimit, ok := s.pool.LearnedTopicLimit(); ok && topicLimit > 0 && topicLimit < size {
			size = topicLimit
		}
	}
	return max(size, 1)
}

type getLogsParams struct {
	FromBlock string   `json:"fromBlock"`
	ToBlock   string   `json:"toBlock"`
	Address   []string `json:"address"` // token contracts
	Topics    [][]any  `json:"topics"`
}

type evmLog struct {
	Address     string   `json:"address"`
	Topics      []string `json:"topics"`
	Data        string   `json:"data"`
	BlockNumber string   `json:"blockNumber"`
	TxHash      string   `json:"transactionHash"`
	LogIndex    string   `json:"logIndex"`
	BlockHash   string   `json:"blockHash"`
	Removed     bool     `json:"removed"`
}

// ScanRange fetches transfers in [fromBlock, toBlock] for the given token
// contracts and watched recipients, batching recipients by the filter limit.
// Batches run concurrently (scanBatchConcurrency) but the result is assembled
// in batch order, so it is identical to a sequential scan.
// On a partial failure it returns transfers from successful batches together
// with the error; cursor callers must not advance, while best-effort observers
// may persist the matches without treating the range as fully scanned.
func (s *EVMScanner) ScanRange(ctx context.Context, chain string, fromBlock, toBlock uint64, tokens []string, recipients []string) ([]Transfer, error) {
	return s.scanRange(ctx, chain, fromBlock, toBlock, tokens, recipients, false)
}

// ScanOutgoingRange watches the sender topic. A to-address-only scan misses
// unauthorized transfers out of deposit and gas wallets entirely.
func (s *EVMScanner) ScanOutgoingRange(ctx context.Context, chain string, fromBlock, toBlock uint64, tokens, senders []string) ([]Transfer, error) {
	return s.scanRange(ctx, chain, fromBlock, toBlock, tokens, senders, true)
}

// ScanDualRange scans [fromBlock, toBlock] for BOTH incoming deposits
// (to ∈ recipients) and outgoing security transfers (from ∈ securitySenders).
// When the watched address count exceeds one topic batch and the block span is
// small (<= unfilteredGetLogsMaxBlocks), it performs a single unfiltered
// eth_getLogs(address=tokens, topics=[TransferTopic]) and matches both sets in
// memory in O(1) per log, transparently falling back to sharded address batches
// if the node rejects or truncates the unfiltered query.
func (s *EVMScanner) ScanDualRange(
	ctx context.Context,
	chain string,
	fromBlock, toBlock uint64,
	tokens, recipients, securitySenders []string,
) (deposits []Transfer, outflows []Transfer, err error) {
	if len(tokens) == 0 || toBlock < fromBlock || (len(recipients) == 0 && len(securitySenders) == 0) {
		return nil, nil, nil
	}
	span := toBlock - fromBlock + 1
	size := s.effectiveBatchSize()
	if max(len(recipients), len(securitySenders)) > size && span <= unfilteredGetLogsMaxBlocks {
		witness := newSyncWitness(s.pool)
		logs, unfiltErr := s.getLogsUnfiltered(ctx, fromBlock, toBlock, tokens, witness)
		if unfiltErr == nil {
			s.logsCache.put(chain, fromBlock, toBlock, tokens, logs)
			tokenSet := addressSet(tokens)
			recipientSet := addressSet(recipients)
			senderSet := addressSet(securitySenders)
			deposits, outflows = logsToDualTransfers(chain, logs, fromBlock, toBlock, tokenSet, recipientSet, senderSet)
			return deposits, outflows, nil
		}
		if ctx.Err() != nil {
			return nil, nil, unfiltErr
		}
		// Fail-safe automatic fallback to sharded 200-address topic filtering.
	}
	var outErr, inErr error
	if len(securitySenders) > 0 {
		outflows, outErr = s.scanRangeSharded(ctx, chain, fromBlock, toBlock, tokens, securitySenders, true)
	}
	if len(recipients) > 0 && ctx.Err() == nil {
		deposits, inErr = s.scanRangeSharded(ctx, chain, fromBlock, toBlock, tokens, recipients, false)
	}
	return deposits, outflows, errors.Join(outErr, inErr)
}

func addressSet(addrs []string) map[string]struct{} {
	if len(addrs) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(addrs))
	for _, a := range addrs {
		if trimmed := strings.ToLower(strings.TrimSpace(a)); trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	return set
}

func (s *EVMScanner) scanRange(ctx context.Context, chain string, fromBlock, toBlock uint64, tokens []string, recipients []string, outgoing bool) ([]Transfer, error) {
	if len(recipients) == 0 || len(tokens) == 0 || toBlock < fromBlock {
		return nil, nil
	}
	recipientSet := addressSet(recipients)
	tokenSet := addressSet(tokens)

	// Fast path 1: reuse raw unfiltered Transfer logs already fetched & sync-witnessed
	// for a covering [from, to] range in this same scan pass (e.g. securityRange -> ScanRange).
	if cachedLogs, ok := s.logsCache.lookup(chain, fromBlock, toBlock, tokens); ok {
		return logsToTransfersInRange(chain, cachedLogs, fromBlock, toBlock, tokenSet, recipientSet, outgoing), nil
	}

	// Fast path 2: when watched addresses exceed one filter batch and the block span
	// is small (<= unfilteredGetLogsMaxBlocks), replace N sharded eth_getLogs calls
	// with 1 unfiltered eth_getLogs(address=tokens, topics=[TransferTopic]) + O(1)
	// in-memory filtering. Any rejection/oversize seamlessly falls back to sharded mode.
	size := s.effectiveBatchSize()
	if len(recipients) > size && toBlock-fromBlock+1 <= unfilteredGetLogsMaxBlocks {
		witness := newSyncWitness(s.pool)
		if logs, err := s.getLogsUnfiltered(ctx, fromBlock, toBlock, tokens, witness); err == nil {
			s.logsCache.put(chain, fromBlock, toBlock, tokens, logs)
			return logsToTransfersInRange(chain, logs, fromBlock, toBlock, tokenSet, recipientSet, outgoing), nil
		} else if ctx.Err() != nil {
			return nil, err
		}
	}

	return s.scanRangeSharded(ctx, chain, fromBlock, toBlock, tokens, recipients, outgoing)
}

// maxDeterministicSpanSplitsPerBatch bounds the per-batch sub-requests allowed
// when a node returns an explicit block SpanLimit (e.g. span_limit: 100). It is
// isolated per batch so N address batches never exhaust the shared adaptive
// split budget, while still refusing runaway amplification (e.g. span_limit: 1
// on a wide range).
const maxDeterministicSpanSplitsPerBatch = 64

func (s *EVMScanner) effectiveBlockSpan(span uint64) uint64 {
	if span == 0 || s.pool == nil {
		return span
	}
	if limits, ok := s.pool.TightestLimits(); ok && limits.MaxBlocks > 0 && limits.MaxBlocks < span {
		span = limits.MaxBlocks
	}
	return effectiveSpanForPool(s.pool, span)
}

func (s *EVMScanner) scanRangeSharded(ctx context.Context, chain string, fromBlock, toBlock uint64, tokens []string, recipients []string, outgoing bool) ([]Transfer, error) {
	if len(recipients) == 0 || len(tokens) == 0 || toBlock < fromBlock {
		return nil, nil
	}
	recipientSet := addressSet(recipients)

	// One non-deterministic split budget per scanRange, shared by every
	// concurrent batch and chunk: a dense or slow range may be subdivided, but
	// a node failing every request can never turn one pass into a request storm.
	// Each scanRange creates its own syncWitness so near-tip empty logs cannot
	// be validated by a stale pass-start head while deep ranges still reuse
	// pool.CachedEndpointHead with a regression margin.
	budget := newGetLogsBudget(maxGetLogsSplitRequests)
	witness := newSyncWitness(s.pool)
	size := s.effectiveBatchSize()

	var out []Transfer
	var scanErrs []error
	for chunkFrom := fromBlock; ; {
		if ctx.Err() != nil {
			scanErrs = append(scanErrs, unscannedBatchErrorSized(ctx, chain, chunkFrom, toBlock, 0, len(recipients), size))
			break
		}
		remaining := toBlock - chunkFrom
		chunkSpan := remaining
		if remaining < math.MaxUint64 {
			chunkSpan = remaining + 1
		}
		chunkSpan = s.effectiveBlockSpan(chunkSpan)
		chunkTo := toBlock
		if chunkSpan > 0 && chunkSpan <= remaining {
			chunkTo = chunkFrom + chunkSpan - 1
		}
		transfers, chunkErrs := s.scanRangeShardedChunk(ctx, chain, chunkFrom, chunkTo, tokens, recipients, recipientSet, outgoing, size, budget, witness)
		out = append(out, transfers...)
		scanErrs = append(scanErrs, chunkErrs...)
		if chunkTo == toBlock {
			break
		}
		chunkFrom = chunkTo + 1
	}
	return out, errors.Join(scanErrs...)
}

func (s *EVMScanner) scanRangeShardedChunk(ctx context.Context, chain string, fromBlock, toBlock uint64, tokens []string, recipients []string, recipientSet map[string]struct{}, outgoing bool, size int, budget *getLogsBudget, witness *syncWitness) ([]Transfer, []error) {
	results := make([]batchResult, (len(recipients)+size-1)/size)
	scanBatch := func(index int) {
		start := index * size
		end := min(start+size, len(recipients))
		spanBudget := newGetLogsBudget(maxDeterministicSpanSplitsPerBatch)
		result := batchResult{done: true}
		if logs, err := s.getLogsAdaptiveWithSpanBudget(ctx, chain, fromBlock, toBlock, tokens, recipients[start:end], outgoing, index, budget, spanBudget, witness); err != nil {
			result.err = err
		} else {
			result.transfers = logsToTransfers(chain, logs, recipientSet, outgoing)
		}
		results[index] = result
	}
	workers := s.scanWorkers()
	runBatches(ctx, len(results), workers, scanBatch)
	// Re-run only the batches that failed transiently, a little later and with fewer
	// requests in flight each round. A batch that succeeds replaces its failure; a
	// batch that is not re-run keeps its error, so nothing is ever reported scanned
	// that was not. The shared budget above still caps the extra getLogs requests.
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
		runBatches(ctx, len(failed), workers, func(i int) { scanBatch(failed[i]) })
	}

	// Assemble strictly by batch index, so neither the transfer order nor the
	// joined error order depends on which request finished first.
	var out []Transfer
	var scanErrs []error
	unscanned := -1
	for index, result := range results {
		switch {
		case !result.done:
			// Never started because ctx ended first. Skipping it silently would
			// report a partly scanned range as complete.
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
		scanErrs = append(scanErrs, unscannedBatchErrorSized(ctx, chain, fromBlock, toBlock, unscanned, len(recipients), size))
	}
	return out, scanErrs
}

// batchResult is the outcome of one address batch. Each slot is written only by
// the goroutine that ran that batch and read only after every worker returned.
// done stays false for a batch that never started.
type batchResult struct {
	done      bool
	transfers []Transfer
	err       error
}

// runBatches calls run(0) through run(n-1) with at most workers calls active.
// Indexes start in ascending order and none starts once ctx is done, so the
// batches that never ran are always a suffix. A started batch always runs to
// completion: run is expected to return promptly when ctx ends. It returns only
// after every started call has returned, so no goroutine outlives it. A panic in
// run is re-raised here, on the caller's goroutine, with the worker's stack.
func runBatches(ctx context.Context, n, workers int, run func(index int)) {
	workers = min(workers, n)
	if workers <= 1 {
		for index := 0; index < n && ctx.Err() == nil; index++ {
			run(index)
		}
		return
	}
	var (
		next     atomic.Int64
		panicked atomic.Pointer[batchPanic]
		wg       sync.WaitGroup
	)
	for range workers {
		wg.Go(func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					panicked.CompareAndSwap(nil, &batchPanic{value: recovered, stack: debug.Stack()})
				}
			}()
			for panicked.Load() == nil && ctx.Err() == nil {
				index := int(next.Add(1) - 1)
				if index >= n {
					return
				}
				run(index)
			}
		})
	}
	wg.Wait()
	if failure := panicked.Load(); failure != nil {
		panic(failure)
	}
}

// batchPanic carries a worker's panic and its original stack to the goroutine
// that called runBatches, where the stack would otherwise be lost.
type batchPanic struct {
	value any
	stack []byte
}

func (p *batchPanic) Error() string {
	return fmt.Sprintf("panic in getLogs batch worker: %v\n%s", p.value, p.stack)
}

// errBatchNotScanned marks a batch that never ran although ctx reported no
// error. runBatches cannot produce that; it exists so an unscanned batch can
// never be mistaken for a scanned one.
var errBatchNotScanned = errors.New("address batch was not scanned")

// unscannedBatchError reports the first batch that never started. The cause is
// shaped like the transport failure an interrupted request would have produced,
// so callers that classify a timeout or cancellation by error type (for example
// the outflow-security fallback) treat both the same way.
func unscannedBatchError(ctx context.Context, chain string, from, to uint64, batch, recipients int) error {
	return unscannedBatchErrorSized(ctx, chain, from, to, batch, recipients, batchSize)
}

func unscannedBatchErrorSized(ctx context.Context, chain string, from, to uint64, batch, recipients, size int) error {
	cause := errBatchNotScanned
	if ctxErr := ctx.Err(); ctxErr != nil {
		cause = rpc.NewTransportFailure(ctxErr)
	}
	if size <= 0 {
		size = batchSize
	}
	return &LogsError{Chain: chain, FromBlock: from, ToBlock: to, Batch: batch,
		Addresses: min(size, recipients-batch*size), Err: cause}
}

// logsToTransfersInRange filters unfiltered logs strictly to [fromBlock, toBlock]
// and tokenSet while matching watchedSet on either to (deposits) or from (outflows).
func logsToTransfersInRange(chain string, logs []evmLog, fromBlock, toBlock uint64, tokenSet, watchedSet map[string]struct{}, outgoing bool) []Transfer {
	var out []Transfer
	for _, log := range logs {
		if log.Removed || len(log.Topics) < 3 {
			continue
		}
		blockNumber := parseHexUint(log.BlockNumber)
		if blockNumber < fromBlock || blockNumber > toBlock {
			continue
		}
		token := strings.ToLower(log.Address)
		if len(tokenSet) > 0 {
			if _, ok := tokenSet[token]; !ok {
				continue
			}
		}
		to := topicToAddress(log.Topics[2])
		from := topicToAddress(log.Topics[1])
		watchedAddress := to
		if outgoing {
			watchedAddress = from
		}
		if _, ok := watchedSet[strings.ToLower(watchedAddress)]; !ok {
			continue
		}
		amount, ok := new(big.Int).SetString(strings.TrimPrefix(log.Data, "0x"), 16)
		if !ok {
			continue
		}
		logIndex := int(parseHexUint(log.LogIndex))
		out = append(out, Transfer{
			Chain:       chain,
			TxHash:      strings.ToLower(log.TxHash),
			LogIndex:    logIndex,
			From:        from,
			To:          to,
			Token:       token,
			Amount:      amount,
			BlockNumber: blockNumber,
			BlockHash:   log.BlockHash,
		})
	}
	return out
}

// logsToDualTransfers matches BOTH incoming deposits (to ∈ recipientSet) and
// outgoing security transfers (from ∈ senderSet) in a single O(N) pass over logs.
func logsToDualTransfers(chain string, logs []evmLog, fromBlock, toBlock uint64, tokenSet, recipientSet, senderSet map[string]struct{}) (deposits []Transfer, outflows []Transfer) {
	for _, log := range logs {
		if log.Removed || len(log.Topics) < 3 {
			continue
		}
		blockNumber := parseHexUint(log.BlockNumber)
		if blockNumber < fromBlock || blockNumber > toBlock {
			continue
		}
		token := strings.ToLower(log.Address)
		if len(tokenSet) > 0 {
			if _, ok := tokenSet[token]; !ok {
				continue
			}
		}
		to := topicToAddress(log.Topics[2])
		from := topicToAddress(log.Topics[1])
		_, matchTo := recipientSet[strings.ToLower(to)]
		_, matchFrom := senderSet[strings.ToLower(from)]
		if !matchTo && !matchFrom {
			continue
		}
		amount, ok := new(big.Int).SetString(strings.TrimPrefix(log.Data, "0x"), 16)
		if !ok {
			continue
		}
		tr := Transfer{
			Chain:       chain,
			TxHash:      strings.ToLower(log.TxHash),
			LogIndex:    int(parseHexUint(log.LogIndex)),
			From:        from,
			To:          to,
			Token:       token,
			Amount:      amount,
			BlockNumber: blockNumber,
			BlockHash:   log.BlockHash,
		}
		if matchTo {
			deposits = append(deposits, tr)
		}
		if matchFrom {
			outflows = append(outflows, tr)
		}
	}
	return deposits, outflows
}

// logsToTransfers turns one batch's logs into transfers, in log order. It keeps
// the filtering the scan always had: removed or malformed logs, logs whose
// watched side is not in the set, and unparsable amounts are dropped.
func logsToTransfers(chain string, logs []evmLog, watchedSet map[string]struct{}, outgoing bool) []Transfer {
	var out []Transfer
	for _, log := range logs {
		if log.Removed || len(log.Topics) < 3 {
			continue
		}
		to := topicToAddress(log.Topics[2])
		from := topicToAddress(log.Topics[1])
		watchedAddress := to
		if outgoing {
			watchedAddress = from
		}
		if _, ok := watchedSet[strings.ToLower(watchedAddress)]; !ok {
			continue
		}
		amount, ok := new(big.Int).SetString(strings.TrimPrefix(log.Data, "0x"), 16)
		if !ok {
			continue
		}
		blockNumber := parseHexUint(log.BlockNumber)
		logIndex := int(parseHexUint(log.LogIndex))
		out = append(out, Transfer{
			Chain:       chain,
			TxHash:      strings.ToLower(log.TxHash),
			LogIndex:    logIndex,
			From:        from,
			To:          to,
			Token:       strings.ToLower(log.Address),
			Amount:      amount,
			BlockNumber: blockNumber,
			BlockHash:   log.BlockHash,
		})
	}
	return out
}

// maxGetLogsSplitRequests caps the extra eth_getLogs requests one scanRange may
// spend subdividing failed queries. Public BSC nodes time out or answer "query
// exceeds max results" on dense ranges; halving recovers those, while the cap
// keeps a node that rejects everything from being hammered every pass.
const maxGetLogsSplitRequests = 64

// getLogsBudget is the shared allowance of extra eth_getLogs requests. Batches
// run concurrently, so a plain counter would let two of them both pass the
// check and then both spend, driving it negative and exceeding the cap.
type getLogsBudget struct {
	remaining atomic.Int64
}

func newGetLogsBudget(requests int) *getLogsBudget {
	budget := &getLogsBudget{}
	budget.remaining.Store(int64(requests))
	return budget
}

// reserve takes n requests all at once or none at all, and never lets the
// balance go below zero, however many batches race for it.
func (b *getLogsBudget) reserve(n int64) bool {
	for {
		current := b.remaining.Load()
		if current < n {
			return false
		}
		if b.remaining.CompareAndSwap(current, current-n) {
			return true
		}
	}
}

// minSplitAddresses stops halving the address filter. A single-block query with
// this few topics that still fails is an endpoint problem, not query size.
const minSplitAddresses = 25

// LogsError locates the eth_getLogs query that still failed after adaptive
// splitting. Every field is numeric or a configured chain name and the wrapped
// cause comes from rpc.Pool, so it never adds an endpoint or node-supplied text.
type LogsError struct {
	Chain              string
	FromBlock, ToBlock uint64
	Batch              int // index of the address batch (batchSize each) in the scanned list
	Addresses          int // addresses in the failing, possibly halved, filter
	Err                error
}

func (e *LogsError) Error() string {
	return fmt.Sprintf("getLogs %s %d-%d batch %d (%d addresses): %v", e.Chain, e.FromBlock, e.ToBlock, e.Batch, e.Addresses, e.Err)
}

func (e *LogsError) Unwrap() error { return e.Err }

var (
	// syncWitnessCacheTTL reuses a recent direct eth_blockNumber observation
	// from the same endpoint across nearby stages/passes. A var so tests can
	// verify expiry without sleeping 5 seconds.
	syncWitnessCacheTTL = 5 * time.Second
)

const (
	// syncWitnessFreshRegressionMargin requires cross-pass cached endpoint heads
	// to sit conservatively above the checked height before skipping a live
	// eth_blockNumber proof. Near-tip ranges must verify the endpoint's current
	// head in this pass so a tip reorg or lagging load-balanced replica cannot
	// satisfy an empty eth_getLogs answer with a stale higher cached head.
	syncWitnessFreshRegressionMargin = 64
	// syncWitnessHistoricalCacheTTL allows historical replay ranges clearly
	// behind an endpoint's already-verified head to avoid redundant
	// eth_blockNumber witness probes.
	syncWitnessHistoricalCacheTTL = 60 * time.Second
	syncWitnessHistoricalDepth    = 64
)

type witnessEntry struct {
	head         uint64
	hasHead      bool
	failedHeight uint64 // smallest height that proved stale in this witness; 0 = none
}

// syncWitness proves, once per scanRange, that the node which answered an
// eth_getLogs query had already reached the range's last block. An endpoint
// behind the tip answers only for the blocks it has, and that empty answer is
// indistinguishable from a complete range without transfers. One witness per
// scanRange keeps the proof from repeating eth_blockNumber across address
// batches, while deep ranges reuse pool.CachedEndpointHead with a conservative
// regression margin and any live regression lowers the recorded head at once.
type syncWitness struct {
	pool    *rpc.Pool
	mu      sync.Mutex
	entries map[string]witnessEntry
}

func newSyncWitness(pool *rpc.Pool) *syncWitness {
	return &syncWitness{pool: pool, entries: make(map[string]witnessEntry)}
}

// record stores an observed height directly verified on endpoint during this
// witness (for example, after RequireSyncedTo succeeds).
func (w *syncWitness) record(endpoint string, head uint64) {
	if w == nil || endpoint == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.entries == nil {
		w.entries = make(map[string]witnessEntry)
	}
	entry := w.entries[endpoint]
	if !entry.hasHead || head > entry.head {
		entry.head = head
		entry.hasHead = true
	}
	if entry.failedHeight > 0 && entry.head >= entry.failedHeight {
		entry.failedHeight = 0
	}
	w.entries[endpoint] = entry
}

// require reports a stale-endpoint failure unless endpoint is known to have
// reached height. The first check of an endpoint costs one eth_blockNumber on
// that exact node; later checks in the same pass reuse the observed head.
func (w *syncWitness) require(ctx context.Context, endpoint string, height uint64, historical bool) error {
	w.mu.Lock()
	entry := w.entries[endpoint]
	w.mu.Unlock()
	if entry.hasHead && entry.head >= height {
		return nil
	}
	if entry.failedHeight > 0 && height >= entry.failedHeight {
		return &rpc.Failure{Kind: "stale"}
	}
	if w.pool != nil {
		if cached, ok := w.pool.CachedEndpointHead(endpoint, syncWitnessCacheTTL); ok && cached >= height && cached-height >= syncWitnessFreshRegressionMargin {
			// Do not promote cross-pass cached heads into w.entries: near-tip
			// checks in this pass must still confirm the endpoint's live head.
			return nil
		}
		if historical {
			if cached, ok := w.pool.CachedEndpointHead(endpoint, syncWitnessHistoricalCacheTTL); ok && cached >= height && cached-height >= syncWitnessHistoricalDepth {
				// Do not promote an up-to-60s-old historical head into w.entries:
				// near-tip non-historical checks in the same pass must still require
				// fresh proof within syncWitnessCacheTTL.
				return nil
			}
		}
	}
	observed, err := w.pool.RequireSyncedTo(ctx, endpoint, height)
	if err != nil {
		var failure *rpc.Failure
		if errors.As(err, &failure) && failure.Kind == "stale" {
			w.mu.Lock()
			if w.entries == nil {
				w.entries = make(map[string]witnessEntry)
			}
			cur := w.entries[endpoint]
			// Always overwrite cur.head with the fresher live observation: if an
			// endpoint regressed mid-pass, leaving a stale higher head would let
			// later near-tip checks in this pass bypass re-verification.
			cur.head = observed
			cur.hasHead = true
			if cur.failedHeight == 0 || height < cur.failedHeight {
				cur.failedHeight = height
			}
			w.entries[endpoint] = cur
			w.mu.Unlock()
		}
		return err
	}
	w.record(endpoint, observed)
	return nil
}

// getLogsAdaptive returns logs only when the complete [from,to] x addresses
// space was covered. Recoverable remote query rejections are retried as two
// halves: the block range, then the address filter. Rate limits are not split.
// Splits are disjoint, so no log repeats. The halves of one batch run one after
// the other; only the budget is shared with the batches running beside it.
func (s *EVMScanner) getLogsAdaptive(ctx context.Context, chain string, from, to uint64, tokens, addresses []string, outgoing bool, batch int, budget *getLogsBudget, witness *syncWitness) ([]evmLog, error) {
	return s.getLogsAdaptiveWithSpanBudget(ctx, chain, from, to, tokens, addresses, outgoing, batch, budget, newGetLogsBudget(maxDeterministicSpanSplitsPerBatch), witness)
}

func (s *EVMScanner) getLogsAdaptiveWithSpanBudget(ctx context.Context, chain string, from, to uint64, tokens, addresses []string, outgoing bool, batch int, budget, spanBudget *getLogsBudget, witness *syncWitness) ([]evmLog, error) {
	logs, err := s.getLogs(ctx, from, to, tokens, addresses, outgoing, witness)
	if err == nil {
		return logs, nil
	}
	var failure *rpc.Failure
	canSplitFailure := errors.As(err, &failure) &&
		(failure.Kind == "response" || (failure.Kind == "remote" && failure.RPCCode != 429 && failure.Reason != "rate limited"))
	isTopicLimit := failure != nil && (failure.TopicLimit > 0 || failure.Reason == rpc.ReasonTopicLimit)
	isSpanLimit := !isTopicLimit && failure != nil && to > from && failure.SpanLimit > 0 && to-from >= failure.SpanLimit
	if isSpanLimit {
		if ctx.Err() == nil && canSplitFailure && spanBudget != nil {
			chunkSize := failure.SpanLimit
			chunks := (to-from)/chunkSize + 1
			if chunks <= uint64(maxDeterministicSpanSplitsPerBatch) && spanBudget.reserve(int64(chunks)) {
				var out []evmLog
				for cur := from; ; {
					if ctx.Err() != nil {
						return nil, &LogsError{Chain: chain, FromBlock: cur, ToBlock: to, Batch: batch, Addresses: len(addresses), Err: rpc.NewTransportFailure(ctx.Err())}
					}
					end := to
					if to-cur >= chunkSize {
						end = cur + chunkSize - 1
					}
					sub, subErr := s.getLogsAdaptiveWithSpanBudget(ctx, chain, cur, end, tokens, addresses, outgoing, batch, budget, spanBudget, witness)
					if subErr != nil {
						return nil, subErr
					}
					out = append(out, sub...)
					if end == to {
						return out, nil
					}
					cur = end + 1
				}
			}
		}
		return nil, &LogsError{Chain: chain, FromBlock: from, ToBlock: to, Batch: batch, Addresses: len(addresses), Err: err}
	}
	canSplitSize := (to > from || len(addresses) > minSplitAddresses)
	if isTopicLimit {
		// Topic-count limits depend only on the address list; shrinking blocks
		// wastes the entire split budget without reducing the topic list.
		canSplitSize = len(addresses) > 1
	}
	// reserve is last: it is the only condition with a side effect, so it must
	// run only once every other reason to split already holds. It takes both
	// halves before either can spend more.
	canSplit := ctx.Err() == nil && canSplitFailure && canSplitSize && budget.reserve(2)
	if !canSplit {
		return nil, &LogsError{Chain: chain, FromBlock: from, ToBlock: to, Batch: batch, Addresses: len(addresses), Err: err}
	}
	if isTopicLimit {
		cut := len(addresses) / 2
		if failure.TopicLimit > 0 && failure.TopicLimit < len(addresses) {
			cut = failure.TopicLimit
		}
		left, leftErr := s.getLogsAdaptiveWithSpanBudget(ctx, chain, from, to, tokens, addresses[:cut], outgoing, batch, budget, spanBudget, witness)
		if leftErr != nil {
			return nil, leftErr
		}
		right, rightErr := s.getLogsAdaptiveWithSpanBudget(ctx, chain, from, to, tokens, addresses[cut:], outgoing, batch, budget, spanBudget, witness)
		if rightErr != nil {
			return nil, rightErr
		}
		return append(left, right...), nil
	}
	if to > from {
		mid := from + (to-from)/2
		left, leftErr := s.getLogsAdaptiveWithSpanBudget(ctx, chain, from, mid, tokens, addresses, outgoing, batch, budget, spanBudget, witness)
		if leftErr != nil {
			return nil, leftErr
		}
		right, rightErr := s.getLogsAdaptiveWithSpanBudget(ctx, chain, mid+1, to, tokens, addresses, outgoing, batch, budget, spanBudget, witness)
		if rightErr != nil {
			return nil, rightErr
		}
		return append(left, right...), nil
	}
	half := len(addresses) / 2
	left, leftErr := s.getLogsAdaptiveWithSpanBudget(ctx, chain, from, to, tokens, addresses[:half], outgoing, batch, budget, spanBudget, witness)
	if leftErr != nil {
		return nil, leftErr
	}
	right, rightErr := s.getLogsAdaptiveWithSpanBudget(ctx, chain, from, to, tokens, addresses[half:], outgoing, batch, budget, spanBudget, witness)
	if rightErr != nil {
		return nil, rightErr
	}
	return append(left, right...), nil
}

// getLogsUnfiltered issues a single ERC-20 Transfer eth_getLogs query filtered
// only by contract address and Transfer topic0 (no topic1/topic2 address filter).
// Unlike address-filtered queries, active stablecoin contracts almost always
// return non-empty logs even from a lagging node missing the top blocks of
// [from, to]. Therefore we ALWAYS verify syncWitness against the answering
// endpoint (head >= to) regardless of len(logs), AND guard against silent RPC
// result truncation by falling back to sharded batches when len(logs) reaches
// unfilteredGetLogsMaxResults.
func (s *EVMScanner) getLogsUnfiltered(ctx context.Context, from, to uint64, tokens []string, witness *syncWitness) ([]evmLog, error) {
	params := getLogsParams{
		FromBlock: fmt.Sprintf("0x%x", from),
		ToBlock:   fmt.Sprintf("0x%x", to),
		Address:   tokens,
		Topics:    [][]any{{transferTopic}},
	}
	raw, endpoint, err := s.pool.CallUnfilteredLogs(ctx, []any{params})
	if err != nil {
		return nil, err
	}
	var logs []evmLog
	if err := json.Unmarshal(raw, &logs); err != nil {
		return nil, fmt.Errorf("getLogs decode: %w", err)
	}
	if logs == nil {
		return nil, &rpc.Failure{Kind: "response"}
	}
	if len(logs) >= unfilteredGetLogsMaxResults {
		s.pool.NoteUnfilteredUnsupported(endpoint)
		return nil, &rpc.Failure{Kind: "response", Reason: "unfiltered getLogs truncation guard"}
	}
	if err := witness.require(ctx, endpoint, to, s.historicalWitness); err != nil {
		return nil, err
	}
	return logs, nil
}

// getLogs issues exactly one eth_getLogs filter for the given addresses.
func (s *EVMScanner) getLogs(ctx context.Context, from, to uint64, tokens, addresses []string, outgoing bool, witness *syncWitness) ([]evmLog, error) {
	// topic0 = Transfer, topic2 = to (any of the watched addresses); outflows
	// filter topic1 = from instead.
	topic := make([]any, 0, len(addresses))
	for _, addr := range addresses {
		topic = append(topic, padTopic(addr))
	}
	params := getLogsParams{
		FromBlock: fmt.Sprintf("0x%x", from),
		ToBlock:   fmt.Sprintf("0x%x", to),
		Address:   tokens,
		Topics:    [][]any{{transferTopic}, nil, topic},
	}
	if outgoing {
		params.Topics = [][]any{{transferTopic}, topic}
	}
	raw, endpoint, err := s.pool.CallEndpoint(ctx, "eth_getLogs", []any{params})
	if err != nil {
		return nil, err
	}
	var logs []evmLog
	if err := json.Unmarshal(raw, &logs); err != nil {
		return nil, fmt.Errorf("getLogs decode: %w", err)
	}
	if logs == nil {
		return nil, &rpc.Failure{Kind: "response"}
	}
	// An empty array is the only answer that cannot be told apart from a node
	// that has not reached toBlock yet: it would report the blocks it knows and
	// drop the rest. A caught-up node proving its head first turns that silent
	// skip into an error, so the range is retried instead of being written down
	// as scanned. A non-empty answer names real logs at their real heights and
	// needs no extra request.
	if len(logs) == 0 {
		if err := witness.require(ctx, endpoint, to, s.historicalWitness); err != nil {
			return nil, err
		}
	}
	return logs, nil
}

// padTopic left-pads a 20-byte address to a 32-byte topic.
func padTopic(address string) string {
	trimmed := strings.TrimPrefix(strings.ToLower(address), "0x")
	return "0x" + strings.Repeat("0", 64-len(trimmed)) + trimmed
}

// topicToAddress extracts a 20-byte address from a 32-byte topic.
func topicToAddress(topic string) string {
	trimmed := strings.TrimPrefix(topic, "0x")
	if len(trimmed) < 40 {
		return "0x" + trimmed
	}
	return "0x" + trimmed[len(trimmed)-40:]
}

func parseHexUint(hex string) uint64 {
	hex = strings.TrimPrefix(hex, "0x")
	if hex == "" {
		return 0
	}
	var value uint64
	_, _ = fmt.Sscanf(hex, "%x", &value)
	return value
}
