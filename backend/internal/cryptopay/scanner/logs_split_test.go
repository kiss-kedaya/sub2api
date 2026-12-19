package scanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

const splitToken = "0x1111111111111111111111111111111111111111"

// splitLogsPool imitates a public node that rejects any eth_getLogs spanning
// more than maxBlocks blocks or filtering more than maxAddresses recipients.
// Accepted queries return exactly the logs matching range and recipients.
func splitLogsPool(t *testing.T, maxBlocks uint64, maxAddresses int, logs []evmLog) (*rpc.Pool, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string          `json:"method"`
			Params []getLogsParams `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("undecodable RPC request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Method == "eth_blockNumber" {
			// An empty eth_getLogs result is only trusted after this node proves
			// it has caught up; the fixture is always at the tip.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xffffffff"}`))
			return
		}
		if request.Method != "eth_getLogs" || len(request.Params) != 1 {
			t.Errorf("unexpected RPC request %q", request.Method)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls.Add(1)
		filter := request.Params[0]
		from, to := parseHexUint(filter.FromBlock), parseHexUint(filter.ToBlock)
		var recipients []any
		if len(filter.Topics) > 2 {
			recipients = filter.Topics[2]
		}
		w.Header().Set("Content-Type", "application/json")
		if to-from+1 > maxBlocks || len(recipients) > maxAddresses {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32005,"message":"query exceeds max results 20000"}}`))
			return
		}
		watched := make(map[string]bool, len(recipients))
		for _, topic := range recipients {
			if s, ok := topic.(string); ok {
				watched[s] = true
			}
		}
		matched := []evmLog{}
		for _, log := range logs {
			block := parseHexUint(log.BlockNumber)
			if block >= from && block <= to && watched[log.Topics[2]] {
				matched = append(matched, log)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": matched})
	}))
	t.Cleanup(server.Close)
	return rpc.NewPoolWithHTTPClient(server.URL, server.Client()), &calls
}

func splitRecipients(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("0x%040x", i+1)
	}
	return out
}

func splitLog(i int, block uint64, to string) evmLog {
	return logFor(Transfer{Chain: "bsc", TxHash: fmt.Sprintf("0x%064x", i+1), LogIndex: i,
		From: "0x" + strings.Repeat("22", 20), To: to, Token: splitToken, Amount: big.NewInt(int64(1000 + i)),
		BlockNumber: block, BlockHash: "0x" + strings.Repeat("55", 32)})
}

func TestGetLogsSplitsBlocksThenAddressesAndKeepsEveryTransfer(t *testing.T) {
	recipients := splitRecipients(120)
	logs := []evmLog{
		splitLog(0, 100, recipients[0]),
		splitLog(1, 101, recipients[119]),
		splitLog(2, 102, recipients[59]),
		splitLog(3, 103, recipients[60]),
	}
	// More than 2 blocks or more than 60 addresses is "too many results".
	pool, calls := splitLogsPool(t, 2, 60, logs)
	transfers, err := NewEVMScanner(pool).ScanRange(t.Context(), "bsc", 100, 103, []string{splitToken}, recipients)
	if err != nil {
		t.Fatal("recoverable getLogs rejections were not split", err)
	}
	seen := make(map[string]bool)
	for _, transfer := range transfers {
		key := fmt.Sprintf("%s/%d", transfer.TxHash, transfer.LogIndex)
		if seen[key] {
			t.Fatal("split queries returned a duplicate transfer", key)
		}
		seen[key] = true
	}
	if len(transfers) != len(logs) {
		t.Fatal("split scan lost transfers", len(transfers), transfers)
	}
	// 1 rejected root, then per 2-block half: 1 rejected + per block (1 rejected + 2 accepted).
	if got := calls.Load(); got != 15 {
		t.Fatal("unexpected eth_getLogs request count", got)
	}
}

func TestGetLogsSplitHasRequestBudgetAndReturnsError(t *testing.T) {
	for _, fixture := range []struct {
		name      string
		maxBlocks uint64
		to        uint64
	}{
		{"always_fails", 0, 1100},      // every query rejected
		{"only_single_blocks", 1, 199}, // needs 199 requests, above the budget
	} {
		t.Run(fixture.name, func(t *testing.T) {
			recipients := splitRecipients(1)
			pool, calls := splitLogsPool(t, fixture.maxBlocks, 200, []evmLog{splitLog(0, 150, recipients[0])})
			transfers, err := NewEVMScanner(pool).ScanRange(t.Context(), "bsc", 100, fixture.to, []string{splitToken}, recipients)
			var logsErr *LogsError
			var failure *rpc.Failure
			if err == nil || transfers != nil || !errors.As(err, &logsErr) || !errors.As(err, &failure) || failure.Kind != "remote" {
				t.Fatal("unrecoverable range reported as scanned", transfers, err)
			}
			if got := calls.Load(); got <= 1 || got > 1+maxGetLogsSplitRequests {
				t.Fatal("split request count is not bounded", got)
			}
			if strings.Contains(err.Error(), "max results") || strings.Contains(err.Error(), "127.0.0.1") {
				t.Fatal("node text or endpoint leaked into the scan error", err)
			}
		})
	}
}

func TestGetLogsDoesNotSplitRateLimitedQueriesAndKeepsSuccessfulBatches(t *testing.T) {
	noRetryDelay(t)
	recipients := splitRecipients(batchSize + 1)
	transfer := splitLog(0, 105, recipients[0])
	limitedTopic := padTopic(recipients[batchSize]) // the one address of the second batch
	var (
		mu                  sync.Mutex
		okCalls, limitCalls int
		limitedRanges       = map[string]int{}
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Params []getLogsParams `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Params) != 1 {
			t.Errorf("invalid getLogs request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		filter := request.Params[0]
		if len(filter.Topics) < 3 {
			// Simulate provider rejecting unfiltered logs so sharded batch retry is exercised.
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(filter.Topics) > 2 && len(filter.Topics[2]) > 0 && filter.Topics[2][0] == limitedTopic {
			mu.Lock()
			limitCalls++
			limitedRanges[filter.FromBlock+"-"+filter.ToBlock]++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1,
				"error": map[string]any{"code": 429, "message": "rate limited"}})
			return
		}
		mu.Lock()
		okCalls++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []evmLog{transfer}})
	}))
	t.Cleanup(server.Close)

	transfers, err := NewEVMScanner(rpc.NewPoolWithHTTPClient(server.URL, server.Client())).ScanRange(
		t.Context(), "bsc", 100, 110, []string{splitToken}, recipients)
	mu.Lock()
	defer mu.Unlock()
	if err == nil {
		t.Fatal("a batch that stays rate limited must fail the range")
	}
	// Rate limits are never split: every request for the limited batch asks for the
	// SAME block range. The only extra requests are the bounded whole-batch re-runs.
	if len(limitedRanges) != 1 || limitCalls != 1+maxBatchRetryRounds {
		t.Fatalf("rate limit must be re-run (not split) at most %d times: calls=%d ranges=%v", maxBatchRetryRounds, limitCalls, limitedRanges)
	}
	if okCalls != 1 {
		t.Fatalf("the healthy batch must be asked exactly once, got %d", okCalls)
	}
	if len(transfers) != 1 || transfers[0].TxHash != transfer.TxHash {
		t.Fatalf("successful address batch was lost after another batch was rate limited: %+v", transfers)
	}
}

// ...and when the second try succeeds, the range completes with every transfer.
func TestGetLogsRateLimitedBatchSucceedsOnReRun(t *testing.T) {
	noRetryDelay(t)
	recipients := splitRecipients(batchSize + 1)
	first := splitLog(0, 105, recipients[0])
	second := splitLog(1, 106, recipients[batchSize])
	limitedTopic := padTopic(recipients[batchSize])
	var limitedCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Params []getLogsParams `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Params) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		filter := request.Params[0]
		if len(filter.Topics) < 3 {
			// Simulate provider rejecting unfiltered logs so sharded batch re-run is exercised.
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(filter.Topics) > 2 && len(filter.Topics[2]) > 0 && filter.Topics[2][0] == limitedTopic {
			if limitedCalls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1,
					"error": map[string]any{"code": 429, "message": "rate limited"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []evmLog{second}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []evmLog{first}})
	}))
	t.Cleanup(server.Close)

	transfers, err := NewEVMScanner(rpc.NewPoolWithHTTPClient(server.URL, server.Client())).ScanRange(
		t.Context(), "bsc", 100, 110, []string{splitToken}, recipients)
	if err != nil {
		t.Fatalf("the re-run succeeded, so the range must complete: %v", err)
	}
	if len(transfers) != 2 || transfers[0].TxHash != first.TxHash || transfers[1].TxHash != second.TxHash {
		t.Fatalf("every batch's transfers must be present, in batch order: %+v", transfers)
	}
}

func TestGetLogsDoesNotSplitHTTPRateLimits(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	_, err := NewEVMScanner(rpc.NewPoolWithHTTPClient(server.URL, server.Client())).ScanRange(
		t.Context(), "bsc", 100, 110, []string{splitToken}, splitRecipients(1))
	if err == nil || calls.Load() != 1 {
		t.Fatalf("HTTP 429 should fail without splitting: calls=%d err=%v", calls.Load(), err)
	}
}

func TestGetLogsDoesNotSplitAfterContextEnds(t *testing.T) {
	pool, calls := splitLogsPool(t, 0, 200, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewEVMScanner(pool).ScanRange(ctx, "bsc", 100, 1100, []string{splitToken}, splitRecipients(1)); err == nil {
		t.Fatal("canceled scan reported success")
	}
	if got := calls.Load(); got > 1 {
		t.Fatal("canceled scan kept splitting", got)
	}
}

func TestHeadSecurityFailureStillScansDeposits(t *testing.T) {
	transfer := testTransfer()
	fixture := newRPCFixture(transfer)
	worker, mock, handler := workerFixture(t, fixture)
	headFailure := &rpc.Failure{Kind: "transport"}
	var windows [][2]uint64
	worker.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		windows = append(windows, [2]uint64{from, to})
		if len(windows) == 1 {
			return headFailure // only the latest mined head window fails
		}
		return nil
	})
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(100))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).WithArgs("bsc", int64(105)).WillReturnResult(sqlmock.NewResult(0, 1))
	err := worker.ScanOnce(t.Context())
	if !errors.Is(err, headFailure) {
		t.Fatal("head security failure was hidden from the caller", err)
	}
	var staged *scanStageError
	if !errors.As(err, &staged) || staged.chain != "bsc" || staged.stage != "security" {
		t.Fatal("head security failure lost its chain and stage", err)
	}
	if len(windows) != 2 || windows[1] != [2]uint64{101, 105} {
		t.Fatal("deposit range skipped its own security check", windows)
	}
	if fixture.callCount("eth_getLogs") == 0 || len(handler.pending)+len(handler.processed) != 1 {
		t.Fatal("deposit scan was blocked by the head security window")
	}
}

func TestScanFailuresAreGroupedPerChainWithSafeAttributes(t *testing.T) {
	logsErr := &LogsError{Chain: "bsc", FromBlock: 10, ToBlock: 10, Batch: 3, Addresses: 25,
		Err: fmt.Errorf("all rpc endpoints failed: %w", &rpc.Failure{Kind: "remote", RPCCode: -32005})}
	err := errors.Join(
		fmt.Errorf("scan bsc: %w", tagStage("bsc", "deposit", errors.Join(stageErr("bsc", "deposit", 1, 20, logsErr)))),
		fmt.Errorf("scan eth: %w", stageErr("eth", "head", 0, 0, &rpc.Failure{Kind: "transport"})),
		errors.New("pending retry: database unavailable"),
	)
	byChain := make(map[string][]*scanStageError)
	var other []error
	collectScanFailures(err, byChain, &other)
	if len(byChain["bsc"]) != 1 || len(byChain["eth"]) != 1 || len(other) != 1 {
		t.Fatal("failures were not grouped per chain", byChain, other)
	}
	attrs := fmt.Sprintln(byChain["bsc"][0].logAttrs()...)
	for _, want := range []string{"stage deposit", "query_from 10", "batch 3", "addresses 25", "kind remote", "rpc_code -32005"} {
		if !strings.Contains(attrs, want) {
			t.Fatal("missing log attribute", want, attrs)
		}
	}
}

func TestGetLogsSplitsAddressesFirstOnTopicLimitWithoutShrinkingBlocks(t *testing.T) {
	senders := splitRecipients(200)
	logs := []evmLog{
		logFor(Transfer{Chain: "ethereum", TxHash: "0x" + strings.Repeat("a", 64), LogIndex: 0,
			From: senders[0], To: "0x" + strings.Repeat("22", 20), Token: splitToken, Amount: big.NewInt(10),
			BlockNumber: 100, BlockHash: "0x" + strings.Repeat("55", 32)}),
		logFor(Transfer{Chain: "ethereum", TxHash: "0x" + strings.Repeat("b", 64), LogIndex: 1,
			From: senders[199], To: "0x" + strings.Repeat("22", 20), Token: splitToken, Amount: big.NewInt(20),
			BlockNumber: 299, BlockHash: "0x" + strings.Repeat("55", 32)}),
	}
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string          `json:"method"`
			Params []getLogsParams `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if request.Method == "eth_blockNumber" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xffffffff"}`))
			return
		}
		filter := request.Params[0]
		if len(filter.Topics) < 2 {
			// Skip unfiltered fast path so sharded outgoing topic splitting is exercised.
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		calls.Add(1)
		from, to := parseHexUint(filter.FromBlock), parseHexUint(filter.ToBlock)
		if from != 100 || to != 299 {
			t.Errorf("topic-limit rejection must not shrink block span, got %d..%d", from, to)
		}
		if len(filter.Topics[1]) > 100 {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"topic list longer than 100"}}`))
			return
		}
		watched := make(map[string]bool, len(filter.Topics[1]))
		for _, topic := range filter.Topics[1] {
			if s, ok := topic.(string); ok {
				watched[s] = true
			}
		}
		matched := []evmLog{}
		for _, l := range logs {
			if watched[l.Topics[1]] {
				matched = append(matched, l)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": matched})
	}))
	t.Cleanup(server.Close)

	sc := NewEVMScanner(rpc.NewPoolWithHTTPClient(server.URL, server.Client()))
	got, err := sc.ScanOutgoingRange(t.Context(), "ethereum", 100, 299, []string{splitToken}, senders)
	if err != nil {
		t.Fatalf("ScanOutgoingRange failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 outflows, got %d", len(got))
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 1 rejected 200-topic call + 2 accepted 100-topic calls = 3, got %d", calls.Load())
	}
	// Next pass clamps effectiveBatchSize() directly to 100 (0 rejections).
	calls.Store(0)
	if got := sc.effectiveBatchSize(); got != 100 {
		t.Fatalf("effectiveBatchSize() = %d, want 100", got)
	}
	got2, err := sc.ScanOutgoingRange(t.Context(), "ethereum", 100, 299, []string{splitToken}, senders)
	if err != nil || len(got2) != 2 || calls.Load() != 2 {
		t.Fatalf("second pass expected 2 calls and 2 outflows, got calls=%d len=%d err=%v", calls.Load(), len(got2), err)
	}
}

func TestGetLogsSplitsDirectlyToStatedSpanLimit(t *testing.T) {
	recipients := splitRecipients(1)
	logs := []evmLog{splitLog(0, 100, recipients[0]), splitLog(1, 500, recipients[0])}
	var spans []uint64
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string          `json:"method"`
			Params []getLogsParams `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "application/json")
		if request.Method == "eth_blockNumber" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xffffffff"}`))
			return
		}
		filter := request.Params[0]
		from, to := parseHexUint(filter.FromBlock), parseHexUint(filter.ToBlock)
		span := to - from + 1
		mu.Lock()
		spans = append(spans, span)
		mu.Unlock()
		if span > 100 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":35,"message":"ranges over 100 blocks are not supported on free plan"}}`))
			return
		}
		matched := []evmLog{}
		for _, l := range logs {
			blk := parseHexUint(l.BlockNumber)
			if blk >= from && blk <= to {
				matched = append(matched, l)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": matched})
	}))
	t.Cleanup(server.Close)

	sc := NewEVMScanner(rpc.NewPoolWithHTTPClient(server.URL, server.Client()))
	got, err := sc.ScanRange(t.Context(), "polygon", 1, 500, []string{splitToken}, recipients)
	if err != nil {
		t.Fatalf("ScanRange failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 transfers, got %d", len(got))
	}
	// 1 rejected 500-block request + 5 exact 100-block leaves (no 250 -> 125 -> 63 halving).
	if len(spans) != 6 {
		t.Fatalf("expected 6 requests (500 + 5x100), got %d: %v", len(spans), spans)
	}
}

func TestEffectiveSpanForPoolPreventsOscillation(t *testing.T) {
	// Same-tier limits (100 vs 128) clamp to 100 so both healthy nodes share load cleanly.
	var hits100, hits128 atomic.Int32
	mkLimited := func(limit uint64, hits *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"error":{"code":35,"message":"ranges over %d blocks are not supported"}}`, limit)
		}))
	}
	s100 := mkLimited(100, &hits100)
	defer s100.Close()
	s128 := mkLimited(128, &hits128)
	defer s128.Close()

	pool := rpc.NewPoolWithHTTPClient(s100.URL+","+s128.URL, s100.Client())
	_, _, _ = pool.CallEndpoint(t.Context(), "eth_getLogs", []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x1f4"}})
	if got := effectiveSpanForPool(pool, 500); got != 100 {
		t.Fatalf("same-tier [100,128] effectiveSpanForPool = %d, want 100", got)
	}

	// Wide tier gap (10 vs 1000) keeps 1000 instead of crippling the 1000-block node.
	var h10, h1000 atomic.Int32
	s10 := mkLimited(10, &h10)
	defer s10.Close()
	s1000 := mkLimited(1000, &h1000)
	defer s1000.Close()
	poolGap := rpc.NewPoolWithHTTPClient(s10.URL+","+s1000.URL, s10.Client())
	_, _, _ = poolGap.CallEndpoint(t.Context(), "eth_getLogs", []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x7d0"}})
	if got := effectiveSpanForPool(poolGap, 2000); got != 1000 {
		t.Fatalf("wide-tier [10,1000] effectiveSpanForPool = %d, want 1000", got)
	}
}

func TestGetLogsDisjointSpanAndTopicLimitsPicksCheaperBlockSplit(t *testing.T) {
	recipients := splitRecipients(200)
	logs := []evmLog{
		splitLog(0, 100, recipients[0]),
		splitLog(1, 299, recipients[199]),
	}
	var spanNodeCalls, topicNodeCalls atomic.Int64
	makeNode := func(maxSpan uint64, maxTopics int, counter *atomic.Int64) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Method string          `json:"method"`
				Params []getLogsParams `json:"params"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			if req.Method == "eth_blockNumber" {
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xffffffff"}`))
				return
			}
			filter := req.Params[0]
			if len(filter.Topics) < 3 {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			counter.Add(1)
			from, to := parseHexUint(filter.FromBlock), parseHexUint(filter.ToBlock)
			span := to - from + 1
			if span > maxSpan {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"error":{"code":35,"message":"ranges over %d blocks are not supported"}}`, maxSpan)
				return
			}
			if len(filter.Topics[2]) > maxTopics {
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"topic list longer than %d"}}`, maxTopics)
				return
			}
			watched := make(map[string]bool, len(filter.Topics[2]))
			for _, topic := range filter.Topics[2] {
				if s, ok := topic.(string); ok {
					watched[s] = true
				}
			}
			matched := []evmLog{}
			for _, l := range logs {
				blk := parseHexUint(l.BlockNumber)
				if blk >= from && blk <= to && watched[l.Topics[2]] {
					matched = append(matched, l)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": matched})
		}))
	}
	// A accepts 100 blocks x 200 topics (2 calls for 200x200).
	// B accepts 200 blocks x 5 topics (40 calls for 200x200).
	nodeA := makeNode(100, 200, &spanNodeCalls)
	defer nodeA.Close()
	nodeB := makeNode(200, 5, &topicNodeCalls)
	defer nodeB.Close()

	sc := NewEVMScanner(rpc.NewPoolWithHTTPClient(nodeA.URL+","+nodeB.URL, nodeA.Client()))
	got, err := sc.ScanRange(t.Context(), "polygon", 100, 299, []string{splitToken}, recipients)
	if err != nil {
		t.Fatalf("ScanRange disjoint limits failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 transfers, got %d", len(got))
	}
	if topicNodeCalls.Load() > 2 || spanNodeCalls.Load() < 2 {
		t.Fatalf("expected block split onto span-limited node A, got nodeA=%d nodeB=%d", spanNodeCalls.Load(), topicNodeCalls.Load())
	}
}

func TestScanRangeShardedMultiBatchSpanLimitDoesNotExhaustBudget(t *testing.T) {
	// 16 batches x 200 addresses = 3,200 addresses over 500 blocks with span_limit=100.
	// Previously, 16 batches shared one 64-unit budget and peeled 100 blocks at a time
	// (6-8 budget units per batch), failing batches 8..15 outright.
	const batches = 16
	recipients := splitRecipients(batches * batchSize)
	wantLogs := []evmLog{
		splitLog(0, 1, recipients[0]),
		splitLog(1, 250, recipients[len(recipients)/2]),
		splitLog(2, 500, recipients[len(recipients)-1]),
	}
	var rejectedCalls, acceptedCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string          `json:"method"`
			Params []getLogsParams `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "eth_blockNumber" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xffffffff"}`))
			return
		}
		filter := req.Params[0]
		from, to := parseHexUint(filter.FromBlock), parseHexUint(filter.ToBlock)
		if to-from+1 > 100 {
			rejectedCalls.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":35,"message":"ranges over 100 blocks are not supported"}}`))
			return
		}
		acceptedCalls.Add(1)
		watched := make(map[string]bool, len(filter.Topics[2]))
		for _, topic := range filter.Topics[2] {
			if s, ok := topic.(string); ok {
				watched[s] = true
			}
		}
		matched := []evmLog{}
		for _, l := range wantLogs {
			blk := parseHexUint(l.BlockNumber)
			if blk >= from && blk <= to && watched[l.Topics[2]] {
				matched = append(matched, l)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": matched})
	}))
	t.Cleanup(server.Close)

	pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
	sc := NewEVMScanner(pool)

	// Pass 1 (cold pool): deterministic per-batch SpanLimit loop completes all 16 batches.
	got1, err := sc.scanRangeSharded(t.Context(), "polygon", 1, 500, []string{splitToken}, recipients, false)
	if err != nil {
		t.Fatalf("cold multi-batch scanRangeSharded failed: %v", err)
	}
	if len(got1) != len(wantLogs) {
		t.Fatalf("cold pass transfers = %d, want %d", len(got1), len(wantLogs))
	}
	if acceptedCalls.Load() != batches*5 {
		t.Fatalf("cold pass accepted calls = %d, want %d (16 batches x 5 chunks)", acceptedCalls.Load(), batches*5)
	}

	// Pass 2 (warm pool with learned span_limit=100): scanRangeSharded pre-slices up front
	// with zero rejected 500-block requests.
	rejectedCalls.Store(0)
	acceptedCalls.Store(0)
	got2, err := sc.scanRangeSharded(t.Context(), "polygon", 1, 500, []string{splitToken}, recipients, false)
	if err != nil {
		t.Fatalf("warm multi-batch scanRangeSharded failed: %v", err)
	}
	if len(got2) != len(wantLogs) {
		t.Fatalf("warm pass transfers = %d, want %d", len(got2), len(wantLogs))
	}
	if rejectedCalls.Load() != 0 || acceptedCalls.Load() != batches*5 {
		t.Fatalf("warm pass rejected=%d accepted=%d, want rejected=0 accepted=%d", rejectedCalls.Load(), acceptedCalls.Load(), batches*5)
	}
}

func TestGetLogsAdaptiveDeterministicSpanLimitHardCap(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		// span=10 satisfies rpc.minLearnedSpan so the failure is parsed as
		// Kind="remote" / ReasonRangeLimit / SpanLimit=10, requiring 100 chunks
		// over [1, 1000] (> maxDeterministicSpanSplitsPerBatch=64).
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":35,"message":"ranges over 10 blocks are not supported"}}`))
	}))
	t.Cleanup(server.Close)

	pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
	sc := NewEVMScanner(pool)
	budget := newGetLogsBudget(maxGetLogsSplitRequests)
	_, err := sc.getLogsAdaptive(t.Context(), "polygon", 1, 1000, []string{splitToken}, splitRecipients(1), false, 0, budget, newSyncWitness(pool))
	var logsErr *LogsError
	var failure *rpc.Failure
	if err == nil || !errors.As(err, &logsErr) || !errors.As(err, &failure) {
		t.Fatalf("expected LogsError wrapping rpc.Failure when span_limit=10 exceeds per-batch cap, got %v", err)
	}
	if failure.Kind != "remote" || failure.Reason != rpc.ReasonRangeLimit || rpc.SpanLimitOf(err) != 10 {
		t.Fatalf("failure did not hit parsed SpanLimit path: kind=%q reason=%q spanLimit=%d err=%v",
			failure.Kind, failure.Reason, rpc.SpanLimitOf(err), err)
	}
	if calls.Load() != 1 || budget.remaining.Load() != maxGetLogsSplitRequests {
		t.Fatalf("calls=%d remaining=%d, want calls=1 remaining=%d", calls.Load(), budget.remaining.Load(), maxGetLogsSplitRequests)
	}
}

func TestHeadSecurityWindowClampsToEffectiveSpanForPool(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_chainId":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x38"}`))
		case "eth_blockNumber":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x3e8"}`)) // 1000
		case "eth_getLogs":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":35,"message":"ranges over 100 blocks are not supported"}}`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`))
		}
	}))
	t.Cleanup(server.Close)

	pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
	// Teach the pool a 100-block span limit.
	_, _, _ = pool.CallEndpoint(t.Context(), "eth_getLogs", []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x1f4"}})
	if minSpan, maxSpan, ok := pool.LearnedSpanRange(); !ok || minSpan != 100 || maxSpan != 100 {
		t.Fatalf("expected learned span (100,100,true), got (%d,%d,%v)", minSpan, maxSpan, ok)
	}

	fixture := newRPCFixture(testTransfer())
	w, mock, _ := workerFixture(t, fixture)
	w.pools["bsc"] = pool
	w.chains[0].MaxRange = 500
	w.liveProgress = false
	w.recentReplay = false

	var secRanges [][2]uint64
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		secRanges = append(secRanges, [2]uint64{from, to})
		return nil
	})
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(995))

	if err := w.scanChain(t.Context(), w.chains[0]); err != nil {
		t.Fatalf("scanChain failed: %v", err)
	}
	if len(secRanges) == 0 || secRanges[0] != [2]uint64{901, 1000} {
		t.Fatalf("head security window = %v, want first window [901, 1000] (clamped to learned span 100)", secRanges)
	}
}
