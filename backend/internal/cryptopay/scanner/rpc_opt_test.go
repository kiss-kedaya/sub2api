package scanner

import (
	"context"
	"database/sql"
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
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	_ "modernc.org/sqlite"
)

func TestHeadChangeGatingSkipsDuplicateObserveAndSecurityWindow(t *testing.T) {
	hashOf := func(tag string, n uint64) string {
		return fmt.Sprintf("0x%064x", new(big.Int).SetBytes([]byte(fmt.Sprintf("%s-%d", tag, n))))
	}
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.logs = []evmLog{}
	fixture.head = "0x6e" // 110
	fixture.blocks = map[uint64]any{
		109: map[string]any{"number": "0x6d", "hash": hashOf("canon", 109), "parentHash": hashOf("canon", 108)},
		110: map[string]any{"number": "0x6e", "hash": hashOf("canon", 110), "parentHash": hashOf("canon", 109)},
		111: map[string]any{"number": "0x6f", "hash": hashOf("canon", 111), "parentHash": hashOf("canon", 110)},
		112: map[string]any{"number": "0x70", "hash": hashOf("canon", 112), "parentHash": hashOf("canon", 111)},
	}

	w, mock, _ := workerFixture(t, fixture)
	w.liveProgress = true
	w.recentReplay = false
	w.interval = 5 * time.Second
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }

	var secRanges [][2]uint64
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		secRanges = append(secRanges, [2]uint64{from, to})
		return nil
	})

	runPass := func(cursor uint64) {
		t.Helper()
		w.replayMu.Lock()
		w.coverage = make(map[string]*chainCoverage)
		w.replayMu.Unlock()
		mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
			WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(cursor))
		if err := w.scanChain(t.Context(), w.chains[0]); err != nil {
			t.Fatalf("scanChain failed: %v", err)
		}
	}

	// Pass 1 (T0, head=110): runs full head security window [1,110] and observeHead [106,110].
	runPass(105)
	if len(secRanges) != 1 || secRanges[0] != [2]uint64{1, 110} {
		t.Fatalf("pass 1 security ranges = %v, want [[1 110]]", secRanges)
	}
	logsAfterPass1 := fixture.callCount("eth_getLogs")
	if logsAfterPass1 != 1 {
		t.Fatalf("pass 1 eth_getLogs = %d, want 1", logsAfterPass1)
	}

	// Pass 2 (T0+5s, head=110 unchanged): skips both head security window and observeHead,
	// while carrying forward securityCovered for pending credit checks.
	now = now.Add(5 * time.Second)
	runPass(105)
	if len(secRanges) != 1 {
		t.Fatalf("head-unchanged pass re-ran securityRange: %v", secRanges)
	}
	if got := fixture.callCount("eth_getLogs"); got != logsAfterPass1 {
		t.Fatalf("head-unchanged pass issued %d extra eth_getLogs calls (want 0)", got-logsAfterPass1)
	}
	if !w.securityCovered("bsc", 110) {
		t.Fatal("head-unchanged pass did not carry forward securityCovered(110)")
	}

	// Pass 3 (T0+10s, head=112): head advanced by 2 blocks -> incremental security scan [111,112]
	// and observeHead runs for 112.
	now = now.Add(5 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x70" // 112
	fixture.mu.Unlock()
	runPass(107) // cursor already at confirmed=107 so only head security + observeHead run
	if len(secRanges) != 2 || secRanges[1] != [2]uint64{111, 112} {
		t.Fatalf("head-advance pass security ranges = %v, want incremental [111 112]", secRanges)
	}
	if !w.securityCovered("bsc", 110) || !w.securityCovered("bsc", 112) {
		t.Fatal("head-advance pass did not cover both carried and newly scanned blocks")
	}
	logsAfterPass3 := fixture.callCount("eth_getLogs")
	if logsAfterPass3 != logsAfterPass1+1 {
		t.Fatalf("head-advance pass eth_getLogs = %d, want %d", logsAfterPass3, logsAfterPass1+1)
	}

	// Seed native cache to prove head regression invalidates it.
	w.nativeBlockCache().put("bsc", cachedNativeBlock{
		number: 112, hash: "0x" + strings.Repeat("aa", 32), fetchedAt: now,
	})

	// Pass 4 (T0+15s, head=109 regressed): forces full security window [1,109],
	// runs observeHead, and invalidates nativeBlockCache for "bsc".
	now = now.Add(5 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x6d" // 109
	fixture.mu.Unlock()
	runPass(104)
	if len(secRanges) != 3 || secRanges[2] != [2]uint64{1, 109} {
		t.Fatalf("head-regression pass security ranges = %v, want full [1 109]", secRanges)
	}
	if _, ok := w.nativeBlockCache().get("bsc", 112); ok {
		t.Fatal("head regression did not invalidate nativeBlockCache")
	}
	logsAfterPass4 := fixture.callCount("eth_getLogs")
	if logsAfterPass4 != logsAfterPass3+1 {
		t.Fatalf("head-regression pass did not run observeHead: logs=%d", logsAfterPass4)
	}

	// Pass 5 (T0+50s, head=109 unchanged, past defaultHeadRefreshInterval 30s):
	// forced refresh re-scans full head security window and re-observes head.
	now = now.Add(35 * time.Second)
	runPass(104)
	if len(secRanges) != 4 || secRanges[3] != [2]uint64{1, 109} {
		t.Fatalf("forced-refresh pass security ranges = %v, want full [1 109]", secRanges)
	}
	if got := fixture.callCount("eth_getLogs"); got != logsAfterPass4+1 {
		t.Fatalf("forced-refresh pass did not re-observe head: logs=%d", got)
	}
}

func TestObserveHeadDisableAndIntervalControls(t *testing.T) {
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.logs = []evmLog{}
	fixture.head = "0x6e" // 110

	w, mock, _ := workerFixture(t, fixture)
	w.liveProgress = true
	w.recentReplay = false
	w.interval = 5 * time.Second
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }

	// Disabled observeHead never calls eth_getLogs even as head advances.
	disabled := w.chains[0]
	disabled.DisableObserveHead = true
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(105))
	if err := w.scanChain(t.Context(), disabled); err != nil {
		t.Fatal(err)
	}
	if got := fixture.callCount("eth_getLogs"); got != 0 {
		t.Fatalf("DisableObserveHead=true still issued %d eth_getLogs", got)
	}

	// ObserveHeadInterval=20s throttles head advances until 20s elapse,
	// but head regression still observes immediately for reorg safety.
	throttled := w.chains[0]
	throttled.ObserveHeadInterval = 20 * time.Second
	run := func(headHex string, cursor uint64) {
		t.Helper()
		fixture.mu.Lock()
		fixture.head = headHex
		fixture.mu.Unlock()
		mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
			WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(cursor))
		if err := w.scanChain(t.Context(), throttled); err != nil {
			t.Fatal(err)
		}
	}

	run("0x6e", 105) // T0: first run observes
	if got := fixture.callCount("eth_getLogs"); got != 1 {
		t.Fatalf("initial observe expected 1 getLogs, got %d", got)
	}
	now = now.Add(5 * time.Second)
	run("0x70", 107) // T0+5s, head advanced to 112: throttled by 20s interval
	if got := fixture.callCount("eth_getLogs"); got != 1 {
		t.Fatalf("throttled observe expected 1 getLogs, got %d", got)
	}
	now = now.Add(15 * time.Second)
	run("0x73", 110) // T0+20s, head=115: due -> observes
	if got := fixture.callCount("eth_getLogs"); got != 2 {
		t.Fatalf("due observe expected 2 getLogs, got %d", got)
	}
	now = now.Add(5 * time.Second)
	run("0x6f", 106) // T0+25s, head regressed 115->111: immediate observe for reorg safety
	if got := fixture.callCount("eth_getLogs"); got != 3 {
		t.Fatalf("regressed observe expected 3 getLogs, got %d", got)
	}
}

func TestPerChainScanIntervalGatingInPeriodicPasses(t *testing.T) {
	bscFix := newRPCFixture(testTransfer())
	bscFix.logs = []evmLog{}
	bscFix.head = "0x6e" // 110
	bscFix.chainID = "0x38"

	ethTr := testTransfer()
	ethTr.Chain = "ethereum"
	ethFix := newRPCFixture(ethTr)
	ethFix.logs = []evmLog{}
	ethFix.head = "0x6e" // 110
	ethFix.chainID = "0x1"

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(2)

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	w := NewWorker(
		db,
		map[string]*rpc.Pool{"bsc": bscFix.pool(t), "ethereum": ethFix.pool(t)},
		[]ChainConfig{
			{Chain: "bsc", Tokens: []string{ethTr.Token}, Confirmations: 5, Decimals: map[string]int{ethTr.Token: 6}, ScanInterval: 5 * time.Second},
			{Chain: "ethereum", Tokens: []string{ethTr.Token}, Confirmations: 5, Decimals: map[string]int{ethTr.Token: 6}, ScanInterval: 30 * time.Second},
		},
		NewCursorStore(db),
		&recordingHandler{},
		func(context.Context, string) ([]string, error) { return []string{ethTr.To}, nil },
		5*time.Second,
		2000,
	)
	w.recentReplay = false
	w.liveProgress = false
	w.clock = func() time.Time { return now }

	expectPassSQL := func(chains ...string) {
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WithArgs(scanLockKey).
			WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		for _, ch := range chains {
			mock.ExpectQuery(`SELECT last_block`).WithArgs(ch).
				WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(105))
		}
		mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows())
		mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows())
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WithArgs(scanLockKey).
			WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))
	}

	periodicCtx := context.WithValue(t.Context(), periodicPassKey{}, true)

	// Pass 1 (T0): both bsc and ethereum are due.
	expectPassSQL("bsc", "ethereum")
	if err := w.RunOnce(periodicCtx); err != nil {
		t.Fatal(err)
	}
	if bscFix.callCount("eth_blockNumber") != 1 || ethFix.callCount("eth_blockNumber") != 1 {
		t.Fatalf("pass 1 heads: bsc=%d eth=%d, want 1,1", bscFix.callCount("eth_blockNumber"), ethFix.callCount("eth_blockNumber"))
	}

	// Pass 2 (T0+5s, periodic): bsc runs, ethereum (30s) is skipped completely.
	now = now.Add(5 * time.Second)
	expectPassSQL("bsc")
	if err := w.RunOnce(periodicCtx); err != nil {
		t.Fatal(err)
	}
	if bscFix.callCount("eth_blockNumber") != 2 || ethFix.callCount("eth_blockNumber") != 1 {
		t.Fatalf("pass 2 heads: bsc=%d eth=%d, want 2,1", bscFix.callCount("eth_blockNumber"), ethFix.callCount("eth_blockNumber"))
	}

	// Manual pass at T0+6s (no periodicPassKey): ignores per-chain periodic interval and scans both.
	now = now.Add(1 * time.Second)
	expectPassSQL("bsc", "ethereum")
	if err := w.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if bscFix.callCount("eth_blockNumber") != 3 || ethFix.callCount("eth_blockNumber") != 2 {
		t.Fatalf("manual pass heads: bsc=%d eth=%d, want 3,2", bscFix.callCount("eth_blockNumber"), ethFix.callCount("eth_blockNumber"))
	}

	// Pass 3 (T0+30s, periodic): ethereum is due again (30s since T0).
	now = now.Add(24 * time.Second)
	expectPassSQL("bsc", "ethereum")
	if err := w.RunOnce(periodicCtx); err != nil {
		t.Fatal(err)
	}
	if ethFix.callCount("eth_blockNumber") != 3 {
		t.Fatalf("pass 3 eth heads=%d, want 3", ethFix.callCount("eth_blockNumber"))
	}
}

func TestNativeBlockCacheReducesRPCsAndInvalidatesOnTTLAndReorg(t *testing.T) {
	hashOf := func(tag string, n uint64) string {
		return fmt.Sprintf("0x%064x", new(big.Int).SetBytes([]byte(fmt.Sprintf("%s-%d", tag, n))))
	}
	type mockBlock struct {
		hash       string
		parentHash string
		txs        []map[string]any
	}
	var mu sync.Mutex
	blocks := make(map[uint64]mockBlock)
	var blockCalls atomic.Int64

	recipient1 := "0x1111111111111111111111111111111111111111"
	recipient2 := "0x2222222222222222222222222222222222222222"
	sender := "0x3333333333333333333333333333333333333333"
	txOld164 := "0x" + strings.Repeat("a1", 32)
	txNew164 := "0x" + strings.Repeat("b2", 32)
	txRecip2 := "0x" + strings.Repeat("c3", 32)

	for n := uint64(100); n <= 164; n++ {
		var txs []map[string]any
		if n == 105 {
			txs = append(txs, nativeTxEntry(txRecip2, sender, recipient2, false, big.NewInt(700)))
		}
		if n == 164 {
			txs = append(txs, nativeTxEntry(txOld164, sender, recipient1, false, big.NewInt(500)))
		}
		blocks[n] = mockBlock{
			hash:       hashOf("canon-a", n),
			parentHash: hashOf("canon-a", n-1),
			txs:        txs,
		}
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Method != "eth_getBlockByNumber" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var tag string
		_ = json.Unmarshal(req.Params[0], &tag)
		num, err := hexQuantity(tag)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		blockCalls.Add(1)
		mu.Lock()
		blk, ok := blocks[num]
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result": map[string]any{
				"number":       fmt.Sprintf("0x%x", num),
				"hash":         blk.hash,
				"parentHash":   blk.parentHash,
				"transactions": blk.txs,
			},
		})
	}))
	t.Cleanup(server.Close)

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	cache := newNativeBlockCache(30*time.Second, 512, func() time.Time { return now })
	pool := rpc.NewPoolWithHTTPClient(server.URL, server.Client())
	sc := NewEVMScanner(pool).withNativeCache(cache)

	// Scan 1: 64-block window [100, 163] populates cache -> 64 RPCs.
	transfers, err := sc.ScanNativeRange(t.Context(), "ethereum", 100, 163, []string{recipient1})
	if err != nil {
		t.Fatal(err)
	}
	if len(transfers) != 0 {
		t.Fatalf("unexpected transfers in scan 1: %v", transfers)
	}
	if got := blockCalls.Load(); got != 64 {
		t.Fatalf("scan 1 block calls = %d, want 64", got)
	}

	// Scan 2 (T0+5s): window slides by 1 block [101, 164] AND recipient2 is newly added.
	// Only block 164 is fetched from RPC (1 call vs 64 = 98.4% reduction), yet block 105's
	// cached transactions still match the newly added recipient2!
	now = now.Add(5 * time.Second)
	blockCalls.Store(0)
	transfers, err = sc.ScanNativeRange(t.Context(), "ethereum", 101, 164, []string{recipient1, recipient2})
	if err != nil {
		t.Fatal(err)
	}
	if got := blockCalls.Load(); got != 1 {
		t.Fatalf("sliding-window scan 2 issued %d block RPCs, want 1 (98.4%% reduction)", got)
	}
	if len(transfers) != 2 || transfers[0].TxHash != txRecip2 || transfers[1].TxHash != txOld164 {
		t.Fatalf("scan 2 transfers = %+v, want [txRecip2, txOld164]", transfers)
	}

	// Reorg: replace block 164 and append block 165 whose parentHash points to the new 164.
	mu.Lock()
	blocks[164] = mockBlock{
		hash:       hashOf("canon-b", 164),
		parentHash: hashOf("canon-a", 163),
		txs:        []map[string]any{nativeTxEntry(txNew164, sender, recipient1, false, big.NewInt(900))},
	}
	blocks[165] = mockBlock{
		hash:       hashOf("canon-b", 165),
		parentHash: hashOf("canon-b", 164),
		txs:        nil,
	}
	mu.Unlock()

	now = now.Add(5 * time.Second)
	blockCalls.Store(0)
	transfers, err = sc.ScanNativeRange(t.Context(), "ethereum", 163, 165, []string{recipient1})
	if err != nil {
		t.Fatal(err)
	}
	if len(transfers) != 1 || transfers[0].TxHash != txNew164 || transfers[0].BlockHash != hashOf("canon-b", 164) {
		t.Fatalf("reorg did not re-fetch replaced block 164: got %+v", transfers)
	}
	if blockCalls.Load() < 3 {
		t.Fatalf("reorg should have re-fetched cached predecessors, got only %d RPCs", blockCalls.Load())
	}

	// Forward-link reorg check: putting block N whose hash != cached (N+1).parentHash evicts chain.
	fwdCache := newNativeBlockCache(30*time.Second, 16, func() time.Time { return now })
	fwdCache.put("ethereum", cachedNativeBlock{number: 201, hash: hashOf("x", 201), parentHash: hashOf("old", 200), fetchedAt: now})
	if !fwdCache.put("ethereum", cachedNativeBlock{number: 200, hash: hashOf("new", 200), parentHash: hashOf("old", 199), fetchedAt: now}) {
		t.Fatal("forward-link parentHash mismatch did not signal reorg")
	}
	if _, ok := fwdCache.get("ethereum", 201); ok {
		t.Fatal("forward-link reorg did not evict stale successor 201")
	}

	// TTL expiry re-fetches blocks after 30s.
	now = now.Add(31 * time.Second)
	blockCalls.Store(0)
	if _, err := sc.ScanNativeRange(t.Context(), "ethereum", 164, 165, []string{recipient1}); err != nil {
		t.Fatal(err)
	}
	if got := blockCalls.Load(); got != 2 {
		t.Fatalf("post-TTL scan expected 2 RPCs, got %d", got)
	}

	// Bounded capacity evicts the oldest entry.
	bounded := newNativeBlockCache(30*time.Second, 3, func() time.Time { return now })
	for i := uint64(1); i <= 4; i++ {
		now = now.Add(time.Second)
		bounded.put("bsc", cachedNativeBlock{number: i, hash: hashOf("b", i), parentHash: hashOf("b", i-1), fetchedAt: now})
	}
	if _, ok := bounded.get("bsc", 1); ok {
		t.Fatal("bounded cache did not evict oldest entry")
	}
	if _, ok := bounded.get("bsc", 4); !ok {
		t.Fatal("bounded cache lost newest entry")
	}
}

func TestRecentReplayConfigWindowBatchIntervalAndSecuritySkip(t *testing.T) {
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.logs = []evmLog{}
	fixture.head = "0xbc2" // 3010 (confirmed=3005)

	w, mock, _ := workerFixture(t, fixture)
	w.recentReplay = true
	w.liveProgress = false
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.SetRecentReplayConfig(60*time.Second, 2000, 500)

	if got := w.recentReplayBatchSpan(100); got != 100 {
		t.Fatalf("recentReplayBatchSpan(100) = %d, want clamped 100", got)
	}
	if got := w.recentReplayBatchSpan(2000); got != 500 {
		t.Fatalf("recentReplayBatchSpan(2000) = %d, want 500", got)
	}

	replaySecurityCalls := 0
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		if to <= 3005 {
			replaySecurityCalls++
		}
		return nil
	})

	// Pass 1: cursor=3005 (caught up to confirmed=3005), replay window [1006, 3005] (2000 blocks)
	// finishes in 4 eth_getLogs batches (500 blocks each vs 40 batches with legacy 50-block span).
	// The durable cursor alone MUST NOT skip replay's securityRange outflow checks because an RPC
	// provider can index an outgoing log after forward scanning already advanced the cursor; only
	// fresh current-pass coverage may skip duplicate securityRange calls.
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(3005))
	expectReplayLoad(t, mock, nil, time.Time{})
	expectReplaySave(mock, recentReplayState{Through: 3005, Next: 1006, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	expectReplaySave(mock, recentReplayState{Through: 3005, Next: 1506, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	expectReplaySave(mock, recentReplayState{Through: 3005, Next: 2006, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	expectReplaySave(mock, recentReplayState{Through: 3005, Next: 2506, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	expectReplaySave(mock, recentReplayState{Through: 3005, Next: 3006, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))

	if err := w.scanChain(t.Context(), w.chains[0]); err != nil {
		t.Fatal(err)
	}
	if got := fixture.callCount("eth_getLogs"); got != 4 {
		t.Fatalf("2000-block replay with batch=500 expected 4 eth_getLogs calls (10x reduction vs 40), got %d", got)
	}
	if replaySecurityCalls != 4 {
		t.Fatalf("replay expected 4 securityRange calls across [1006,3005] (cursor alone must not skip), got %d", replaySecurityCalls)
	}

	// Pass 2 at T0+30s (< configured 60s interval): replay is skipped (no DB query or RPC).
	now = now.Add(30 * time.Second)
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(3005))
	if err := w.scanChain(t.Context(), w.chains[0]); err != nil {
		t.Fatal(err)
	}
	if got := fixture.callCount("eth_getLogs"); got != 4 {
		t.Fatalf("replay ran before 60s cooldown elapsed: getLogs=%d", got)
	}

	// Direct replayRecentRange coverage checks:
	// (a) Durable cursor alone MUST still run securityRange.
	w.replayMu.Lock()
	w.coverage = make(map[string]*chainCoverage)
	w.replayMu.Unlock()
	w.noteCursor("bsc", 500)
	cursorOnlySecurity := 0
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		cursorOnlySecurity++
		return nil
	})
	expectReplaySave(mock, recentReplayState{Through: 500, Next: 501, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := w.replayRecentRange(t.Context(), w.chains[0].evmScanner(w.pools["bsc"]), w.pools["bsc"], w.chains[0], &recentReplayState{Through: 500, Next: 1, After: -1}, 2000, []string{tr.To}); err != nil {
		t.Fatal(err)
	}
	if cursorOnlySecurity != 1 {
		t.Fatalf("replay with durable cursor alone expected 1 securityRange call, got %d", cursorOnlySecurity)
	}

	// (b) Carried-forward prior-pass coverage MUST still run securityRange.
	w.replayMu.Lock()
	w.coverage = make(map[string]*chainCoverage)
	w.replayMu.Unlock()
	w.markCarriedSecurityCovered("bsc", 1, 500)
	carriedSecurity := 0
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		carriedSecurity++
		return nil
	})
	expectReplaySave(mock, recentReplayState{Through: 500, Next: 501, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := w.replayRecentRange(t.Context(), w.chains[0].evmScanner(w.pools["bsc"]), w.pools["bsc"], w.chains[0], &recentReplayState{Through: 500, Next: 1, After: -1}, 2000, []string{tr.To}); err != nil {
		t.Fatal(err)
	}
	if carriedSecurity != 1 {
		t.Fatalf("replay with carried prior-pass coverage expected 1 securityRange call, got %d", carriedSecurity)
	}

	// (c) Fresh current-pass coverage DOES skip duplicate securityRange.
	w.replayMu.Lock()
	w.coverage = make(map[string]*chainCoverage)
	w.replayMu.Unlock()
	w.markSecurityCovered("bsc", 1, 500)
	freshSecurity := 0
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		freshSecurity++
		return nil
	})
	expectReplaySave(mock, recentReplayState{Through: 500, Next: 501, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := w.replayRecentRange(t.Context(), w.chains[0].evmScanner(w.pools["bsc"]), w.pools["bsc"], w.chains[0], &recentReplayState{Through: 500, Next: 1, After: -1}, 2000, []string{tr.To}); err != nil {
		t.Fatal(err)
	}
	if freshSecurity != 0 {
		t.Fatalf("replay with fresh current-pass coverage expected 0 duplicate securityRange calls, got %d", freshSecurity)
	}
}

func TestRecheckCreditedIntervalsAndBatchHeaderCache(t *testing.T) {
	// Part A: verify SQLite evaluation of custom credited/provisional intervals & window.
	var capturedSQL string
	sqlDB, sqlMock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(_, actual string) error {
		capturedSQL = actual
		return nil
	})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlMock.ExpectQuery("capture").WillReturnRows(observationRows())
	captureWorker := &Worker{db: sqlDB}
	captureWorker.SetRecheckConfig(60*time.Second, 10*time.Second, 30)
	if err := captureWorker.recheckCredited(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(capturedSQL, "INTERVAL '30 minutes'") ||
		!strings.Contains(capturedSQL, "INTERVAL '10 seconds'") ||
		!strings.Contains(capturedSQL, "INTERVAL '60 seconds'") {
		t.Fatalf("unexpected recheck SQL:\n%s", capturedSQL)
	}

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	stamp := func(v time.Time) string { return v.Format("2006-01-02 15:04:05") }
	sqliteQuery := strings.NewReplacer(
		"d.amount::text", "CAST(d.amount AS TEXT)",
		"NOW() - INTERVAL '30 minutes'", fmt.Sprintf("'%s'", stamp(now.Add(-30*time.Minute))),
		"NOW() -\n\t\t       CASE\n\t\t           WHEN d.provisional OR COALESCE(d.reason, '') LIKE 'reorg_missing_receipt:%' THEN INTERVAL '10 seconds'\n\t\t           ELSE INTERVAL '60 seconds'\n\t\t       END",
		fmt.Sprintf("CASE WHEN d.provisional OR COALESCE(d.reason, '') LIKE 'reorg_missing_receipt:%%' THEN '%s' ELSE '%s' END",
			stamp(now.Add(-10*time.Second)), stamp(now.Add(-60*time.Second))),
	).Replace(capturedSQL)

	sqliteDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqliteDB.Close() })
	sqliteDB.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TABLE payment_orders (id INTEGER PRIMARY KEY, completed_at TEXT, created_at TEXT)`,
		`CREATE TABLE deposit_transactions (
			id INTEGER PRIMARY KEY, chain TEXT DEFAULT 'bsc', tx_hash TEXT, log_index INTEGER DEFAULT 0,
			from_address TEXT DEFAULT 'f', to_address TEXT DEFAULT 't', token TEXT DEFAULT 'tok',
			amount TEXT DEFAULT '1', block_number INTEGER DEFAULT 101, block_hash TEXT DEFAULT 'bh',
			reason TEXT DEFAULT '', status TEXT DEFAULT 'credited', created_at TEXT, last_attempt_at TEXT,
			order_id INTEGER, provisional INTEGER NOT NULL DEFAULT 0)`,
	} {
		if _, err := sqliteDB.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		txHash      string
		provisional int
		reason      string
		completedAt time.Time
		lastAttempt *time.Time
		want        bool
	}{
		{"finalized_fresh_30s", 0, "", now.Add(-5 * time.Minute), timePtr(now.Add(-30 * time.Second)), false},
		{"finalized_due_65s", 0, "", now.Add(-5 * time.Minute), timePtr(now.Add(-65 * time.Second)), true},
		{"finalized_never_checked", 0, "", now.Add(-5 * time.Minute), nil, true},
		{"provisional_fresh_5s", 1, "", now.Add(-5 * time.Minute), timePtr(now.Add(-5 * time.Second)), false},
		{"provisional_due_15s", 1, "", now.Add(-5 * time.Minute), timePtr(now.Add(-15 * time.Second)), true},
		{"missing_receipt_due_15s", 0, "reorg_missing_receipt:1", now.Add(-2 * time.Hour), timePtr(now.Add(-15 * time.Second)), true},
		{"expired_40m_window_30m", 0, "", now.Add(-40 * time.Minute), timePtr(now.Add(-2 * time.Minute)), false},
	}
	for i, tc := range cases {
		oid := i + 1
		if _, err := sqliteDB.ExecContext(t.Context(), `INSERT INTO payment_orders(id, completed_at, created_at) VALUES(?,?,?)`,
			oid, stamp(tc.completedAt), stamp(tc.completedAt)); err != nil {
			t.Fatal(err)
		}
		var attempt any
		if tc.lastAttempt != nil {
			attempt = stamp(*tc.lastAttempt)
		}
		if _, err := sqliteDB.ExecContext(t.Context(),
			`INSERT INTO deposit_transactions(id, tx_hash, reason, status, created_at, last_attempt_at, order_id, provisional) VALUES(?,?,?,'credited',?,?,?,?)`,
			oid, tc.txHash, tc.reason, stamp(tc.completedAt), attempt, oid, tc.provisional); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := sqliteDB.QueryContext(t.Context(), sqliteQuery)
	if err != nil {
		t.Fatalf("sqlite recheck query failed: %v\nSQL:\n%s", err, sqliteQuery)
	}
	selected, err := readObservations(rows, "credited")
	if err != nil {
		t.Fatal(err)
	}
	gotSet := make(map[string]bool, len(selected))
	for _, obs := range selected {
		gotSet[obs.txHash] = true
	}
	for _, tc := range cases {
		if gotSet[tc.txHash] != tc.want {
			t.Fatalf("case %s: selected=%v, want %v (all=%v)", tc.txHash, gotSet[tc.txHash], tc.want, gotSet)
		}
	}

	// Part B: intra-batch header cache deduplicates eth_blockNumber, safe/finalized,
	// and canonical block header lookups across multiple orders in one reconcile batch.
	type chainCounters struct {
		headCalls      atomic.Int64
		safeCalls      atomic.Int64
		finalizedCalls atomic.Int64
		canonicalCalls atomic.Int64
		receiptCalls   atomic.Int64
		failFirstSafe  atomic.Bool
	}
	token := "0x" + strings.Repeat("11", 20)
	fromAddr := "0x" + strings.Repeat("22", 20)
	toAddr := "0x" + strings.Repeat("33", 20)
	makeChainServer := func(chainIDHex string, blockHashes map[uint64]string, receipts map[string]map[string]any, ctr *chainCounters) *rpc.Pool {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			var result any
			switch req.Method {
			case "eth_chainId":
				result = chainIDHex
			case "eth_blockNumber":
				ctr.headCalls.Add(1)
				result = "0x3e8" // 1000
			case "eth_getTransactionReceipt":
				ctr.receiptCalls.Add(1)
				var txHash string
				_ = json.Unmarshal(req.Params[0], &txHash)
				result = receipts[strings.ToLower(txHash)]
			case "eth_getBlockByNumber":
				var tag string
				_ = json.Unmarshal(req.Params[0], &tag)
				switch tag {
				case "safe":
					ctr.safeCalls.Add(1)
					if ctr.failFirstSafe.CompareAndSwap(true, false) {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"jsonrpc": "2.0", "id": 1,
							"error": map[string]any{"code": -32000, "message": "temporary safe error"},
						})
						return
					}
					result = map[string]any{"number": "0x3e8"}
				case "finalized":
					ctr.finalizedCalls.Add(1)
					result = map[string]any{"number": "0x3e8"}
				default:
					ctr.canonicalCalls.Add(1)
					num, _ := hexQuantity(tag)
					result = map[string]any{"number": tag, "hash": blockHashes[num]}
				}
			default:
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		}))
		t.Cleanup(srv.Close)
		return rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	}

	ethHashes := map[uint64]string{
		101: "0x" + strings.Repeat("51", 32),
		102: "0x" + strings.Repeat("52", 32),
	}
	bscHashes := map[uint64]string{
		201: "0x" + strings.Repeat("61", 32),
	}
	ethReceipts := map[string]map[string]any{}
	bscReceipts := map[string]map[string]any{}
	var observations []depositObservation

	reconcileDB, reconcileMock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reconcileDB.Close() })
	t.Cleanup(func() {
		if err := reconcileMock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	// 10 provisional ethereum observations (6 in block 101, 4 in block 102)
	for i := 0; i < 10; i++ {
		blk := uint64(101)
		if i >= 6 {
			blk = 102
		}
		txHash := fmt.Sprintf("0x%064x", 0x1000+i)
		tr := Transfer{
			Chain: "ethereum", TxHash: txHash, LogIndex: 0,
			From: fromAddr, To: toAddr, Token: token, Amount: big.NewInt(1_000_000),
			BlockNumber: blk, BlockHash: ethHashes[blk],
		}
		ethReceipts[txHash] = map[string]any{
			"status": "0x1", "blockNumber": fmt.Sprintf("0x%x", blk),
			"blockHash": ethHashes[blk], "transactionHash": txHash, "logs": []evmLog{logFor(tr)},
		}
		observations = append(observations, depositObservation{
			chain: "ethereum", txHash: txHash, logIndex: 0, from: fromAddr, to: toAddr, token: token,
			amount: "1", blockNumber: blk, blockHash: ethHashes[blk], status: "credited", provisional: true,
		})
		reconcileMock.ExpectExec(`UPDATE deposit_transactions\s+SET provisional = FALSE`).
			WithArgs("ethereum", txHash, 0, int64(64)).WillReturnResult(sqlmock.NewResult(0, 1))
		reconcileMock.ExpectExec(`UPDATE deposit_transactions\s+SET status = \$1, reason = \$2, last_attempt_at = NOW\(\)`).
			WithArgs("credited", "", "ethereum", txHash, 0, "credited", "").WillReturnResult(sqlmock.NewResult(0, 1))
	}
	// 5 provisional bsc observations (all in block 201)
	for i := 0; i < 5; i++ {
		txHash := fmt.Sprintf("0x%064x", 0x2000+i)
		tr := Transfer{
			Chain: "bsc", TxHash: txHash, LogIndex: 0,
			From: fromAddr, To: toAddr, Token: token, Amount: big.NewInt(1_000_000),
			BlockNumber: 201, BlockHash: bscHashes[201],
		}
		bscReceipts[txHash] = map[string]any{
			"status": "0x1", "blockNumber": "0xc9",
			"blockHash": bscHashes[201], "transactionHash": txHash, "logs": []evmLog{logFor(tr)},
		}
		observations = append(observations, depositObservation{
			chain: "bsc", txHash: txHash, logIndex: 0, from: fromAddr, to: toAddr, token: token,
			amount: "1", blockNumber: 201, blockHash: bscHashes[201], status: "credited", provisional: true,
		})
		reconcileMock.ExpectExec(`UPDATE deposit_transactions\s+SET provisional = FALSE`).
			WithArgs("bsc", txHash, 0, int64(3)).WillReturnResult(sqlmock.NewResult(0, 1))
		reconcileMock.ExpectExec(`UPDATE deposit_transactions\s+SET status = \$1, reason = \$2, last_attempt_at = NOW\(\)`).
			WithArgs("credited", "", "bsc", txHash, 0, "credited", "").WillReturnResult(sqlmock.NewResult(0, 1))
	}

	ethCtr := &chainCounters{}
	bscCtr := &chainCounters{}
	ethPool := makeChainServer("0x1", ethHashes, ethReceipts, ethCtr)
	bscPool := makeChainServer("0x38", bscHashes, bscReceipts, bscCtr)

	rw := &Worker{
		db:    reconcileDB,
		pools: map[string]*rpc.Pool{"ethereum": ethPool, "bsc": bscPool},
		chains: []ChainConfig{
			{Chain: "ethereum", Tokens: []string{token}, Confirmations: 64, Decimals: map[string]int{token: 6}},
			{Chain: "bsc", Tokens: []string{token}, Confirmations: 3, Decimals: map[string]int{token: 6}},
		},
	}
	if err := rw.reconcile(t.Context(), observations); err != nil {
		t.Fatal(err)
	}
	// 10 ethereum + 5 bsc rows -> 1 head + 1 safe (eth), 1 head + 1 finalized (bsc),
	// 2 canonical blocks (eth: 101 & 102), 1 canonical block (bsc: 201).
	if ethCtr.headCalls.Load() != 1 || ethCtr.safeCalls.Load() != 1 || ethCtr.canonicalCalls.Load() != 2 {
		t.Fatalf("eth batch cache counts: head=%d safe=%d canonical=%d, want 1,1,2",
			ethCtr.headCalls.Load(), ethCtr.safeCalls.Load(), ethCtr.canonicalCalls.Load())
	}
	if bscCtr.headCalls.Load() != 1 || bscCtr.finalizedCalls.Load() != 1 || bscCtr.canonicalCalls.Load() != 1 {
		t.Fatalf("bsc batch cache counts: head=%d finalized=%d canonical=%d, want 1,1,1",
			bscCtr.headCalls.Load(), bscCtr.finalizedCalls.Load(), bscCtr.canonicalCalls.Load())
	}

	// Verify errors are NOT cached in reconcileBatchCache: first safe fails, second succeeds.
	errCtr := &chainCounters{}
	errCtr.failFirstSafe.Store(true)
	errPool := makeChainServer("0x1", ethHashes, ethReceipts, errCtr)
	bc := newReconcileBatchCache()
	final1, err1 := transactionIsFinalForChainCached(t.Context(), errPool, "ethereum", 101, 64, bc)
	if err1 != nil || !final1 {
		// Safe failure falls back to depth check on non-independent pool without caching safe.
		t.Fatalf("fallback finality failed: final=%v err=%v", final1, err1)
	}
	final2, err2 := transactionIsFinalForChainCached(t.Context(), errPool, "ethereum", 101, 64, bc)
	if err2 != nil || !final2 {
		t.Fatalf("second finality check failed: final=%v err=%v", final2, err2)
	}
	if errCtr.safeCalls.Load() != 2 {
		t.Fatalf("safe error was cached instead of retried: safeCalls=%d, want 2", errCtr.safeCalls.Load())
	}
}

func timePtr(v time.Time) *time.Time { return &v }

func TestPassLevelSyncWitnessReusesObservedHeadAndHistoricalCache(t *testing.T) {
	// Single-node full pass with Head security + observeHead + forward scan + recentReplay,
	// all returning empty logs -> exactly 1 eth_blockNumber call for the entire pass!
	node := newSyncNode(t, 500, nil)
	pool := nodePool(node)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})

	tr := testTransfer()
	w := NewWorker(
		db,
		map[string]*rpc.Pool{"bsc": pool},
		[]ChainConfig{{Chain: "bsc", Tokens: []string{tr.Token}, Confirmations: 5, Decimals: map[string]int{tr.Token: 6}}},
		NewCursorStore(db),
		&recordingHandler{},
		func(context.Context, string) ([]string, error) { return []string{tr.To}, nil },
		5*time.Second,
		2000,
	)
	w.liveProgress = true
	w.recentReplay = true
	w.SetRecentReplayConfig(20*time.Second, 200, 500)
	w.SetSecurityGuards(nil, func(ctx context.Context, sc *EVMScanner, _ *rpc.Pool, chain ChainConfig, from, to uint64) error {
		_, err := sc.ScanOutgoingRange(ctx, chain.Chain, from, to, chain.Tokens, []string{tr.From})
		return err
	})

	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(490))
	expectReplayLoad(t, mock, nil, time.Time{})
	expectReplaySave(mock, recentReplayState{Through: 490, Next: 291, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).WithArgs("bsc", int64(495)).WillReturnResult(sqlmock.NewResult(0, 1))
	expectReplaySave(mock, recentReplayState{Through: 490, Next: 491, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))

	if err := w.scanChain(t.Context(), w.chains[0]); err != nil {
		t.Fatal(err)
	}
	// Phases that ran eth_getLogs returning []:
	// 1. Head security [301..500]
	// 2. observeHead [496..500]
	// 3. Forward security [491..495]
	// 4. Forward deposits [491..495]
	// 5. Recent replay security [291..490] (blocks 291..300 not freshly scanned in this pass)
	// 6. Recent replay deposits [291..490]
	if got := node.logCalls.Load(); got != 6 {
		t.Fatalf("expected 6 empty eth_getLogs phases, got %d", got)
	}
	if got := node.headCalls.Load(); got != 1 {
		t.Fatalf("pass-level syncWitness issued %d eth_blockNumber calls across 6 empty-log phases, want 1", got)
	}

	// Safety check: a behind peer endpoint NOT seeded by BlockNumberEndpoint is still rejected.
	synced := newSyncNode(t, 500, nil)
	behind := newSyncNode(t, 100, nil)
	twoPool := nodePool(synced, behind)
	witness := newSyncWitness(twoPool)
	head, ep, err := twoPool.BlockNumberEndpoint(t.Context())
	if err != nil || head != 500 || ep != synced.server.URL {
		t.Fatalf("unexpected seed: head=%d ep=%q err=%v", head, ep, err)
	}
	witness.record(ep, head)
	// Next eth_getLogs rotates to behind (index 1); witness must probe behind and reject it!
	if _, err := NewEVMScanner(twoPool).withWitness(witness).ScanRange(t.Context(), "bsc", 490, 500, []string{splitToken}, syncRecipients(1)); err == nil {
		t.Fatal("pass witness failed to reject a behind peer endpoint")
	}
	if behind.headCalls.Load() != 1 {
		t.Fatalf("behind peer expected 1 witness probe, got %d", behind.headCalls.Load())
	}
}

func TestGetLogsAddressBatchSizeAndRPCLimitsClamp(t *testing.T) {
	node := newSyncNode(t, 0xffffffff, nil)
	pool := nodePool(node)
	recipients := splitRecipients(500)

	// Default batchSize=200 -> 3 eth_getLogs calls.
	if _, err := NewEVMScanner(pool).ScanRange(t.Context(), "bsc", 100, 110, []string{splitToken}, recipients); err != nil {
		t.Fatal(err)
	}
	if got := node.logCalls.Load(); got != 3 {
		t.Fatalf("default batch=200 for 500 addrs expected 3 getLogs, got %d", got)
	}

	// Configured AddressBatchSize=500 -> 1 eth_getLogs call (66.7% reduction).
	node.logCalls.Store(0)
	cfg := ChainConfig{Chain: "bsc", AddressBatchSize: 500}
	if _, err := cfg.evmScanner(pool).ScanRange(t.Context(), "bsc", 100, 110, []string{splitToken}, recipients); err != nil {
		t.Fatal(err)
	}
	if got := node.logCalls.Load(); got != 1 {
		t.Fatalf("batch=500 for 500 addrs expected 1 getLogs, got %d", got)
	}

	// Clamped by rpc_limits.max_addresses=100 -> 5 eth_getLogs calls.
	rpc.ReplaceEndpointLimits(map[string]rpc.EndpointLimits{
		node.server.URL: {MaxAddresses: 100},
	})
	t.Cleanup(func() { rpc.ReplaceEndpointLimits(nil) })
	node.logCalls.Store(0)
	if _, err := cfg.evmScanner(pool).ScanRange(t.Context(), "bsc", 100, 110, []string{splitToken}, recipients); err != nil {
		t.Fatal(err)
	}
	if got := node.logCalls.Load(); got != 5 {
		t.Fatalf("clamped max_addresses=100 for 500 addrs expected 5 getLogs, got %d", got)
	}
}

func TestSetChainProofTTLCustomDuration(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	withProofClock(t, func() time.Time { return now })
	SetChainProofTTL(20 * time.Minute)
	t.Cleanup(func() { SetChainProofTTL(0) })

	fixture := newRPCFixture(testTransfer())
	fixture.chainID = "0x38"
	pool := fixture.pool(t)

	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
		t.Fatal(err)
	}
	first := fixture.callCount("eth_chainId")
	now = now.Add(10 * time.Minute) // past default 5m, within custom 20m
	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
		t.Fatal(err)
	}
	if got := fixture.callCount("eth_chainId"); got != first {
		t.Fatalf("custom 20m chain proof expired early at 10m: %d -> %d", first, got)
	}
	now = now.Add(11 * time.Minute) // 21m total -> expired
	if _, err := verifiedChainPool(t.Context(), pool, "bsc"); err != nil {
		t.Fatal(err)
	}
	if got := fixture.callCount("eth_chainId"); got <= first {
		t.Fatal("custom 20m chain proof did not expire at 21m")
	}
}

func TestPerChainScanIntervalKeepsDepositScanRoundContinuousAndBreaksOnContention(t *testing.T) {
	bscFix := newRPCFixture(testTransfer())
	bscFix.logs = []evmLog{}
	bscFix.head = "0x6e" // 110
	bscFix.chainID = "0x38"

	ethTr := testTransfer()
	ethTr.Chain = "ethereum"
	ethFix := newRPCFixture(ethTr)
	ethFix.logs = []evmLog{}
	ethFix.head = "0x6e" // 110
	ethFix.chainID = "0x1"

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(2)

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	w := NewWorker(
		db,
		map[string]*rpc.Pool{"bsc": bscFix.pool(t), "ethereum": ethFix.pool(t)},
		[]ChainConfig{
			{Chain: "bsc", Tokens: []string{ethTr.Token}, Confirmations: 5, Decimals: map[string]int{ethTr.Token: 6}, ScanInterval: 5 * time.Second},
			{Chain: "ethereum", Tokens: []string{ethTr.Token}, Confirmations: 5, Decimals: map[string]int{ethTr.Token: 6}, ScanInterval: 15 * time.Second},
		},
		NewCursorStore(db),
		&recordingHandler{},
		func(context.Context, string) ([]string, error) { return []string{ethTr.To}, nil },
		5*time.Second,
		2000,
	)
	w.recentReplay = false
	w.liveProgress = false
	w.clock = func() time.Time { return now }

	roundsByChain := map[string][]uint64{}
	w.SetDepositScanObserver(func(o DepositScanObservation) {
		roundsByChain[o.Chain] = append(roundsByChain[o.Chain], o.Round)
	})

	expectLockedPass := func(chains ...string) {
		mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WithArgs(scanLockKey).
			WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		for _, ch := range chains {
			mock.ExpectQuery(`SELECT last_block`).WithArgs(ch).
				WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(105))
		}
		mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows())
		mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows())
		mock.ExpectQuery(`SELECT pg_advisory_unlock`).WithArgs(scanLockKey).
			WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))
	}
	periodicCtx := context.WithValue(t.Context(), periodicPassKey{}, true)

	// T=0s: both bsc and ethereum due -> Round 1 for both.
	expectLockedPass("bsc", "ethereum")
	if err := w.runPeriodicPass(periodicCtx); err != nil {
		t.Fatal(err)
	}
	// T=5s, T=10s: only bsc due -> bsc rounds 2, 3; ethereum skipped (stays at 1).
	now = now.Add(5 * time.Second)
	expectLockedPass("bsc")
	if err := w.runPeriodicPass(periodicCtx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	expectLockedPass("bsc")
	if err := w.runPeriodicPass(periodicCtx); err != nil {
		t.Fatal(err)
	}
	// T=15s: both due -> bsc gets Round 4, ethereum gets Round 2 (CONSECUTIVE!).
	now = now.Add(5 * time.Second)
	expectLockedPass("bsc", "ethereum")
	if err := w.runPeriodicPass(periodicCtx); err != nil {
		t.Fatal(err)
	}
	// T=20s: lock contended while only bsc is due -> bsc round advances without emit.
	now = now.Add(5 * time.Second)
	mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WithArgs(scanLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(false))
	if err := w.runPeriodicPass(periodicCtx); !errors.Is(err, ErrScanBusy) {
		t.Fatalf("expected ErrScanBusy on contended pass, got %v", err)
	}
	// T=25s: bsc recovers with Round 6 (gap 4->6 breaks continuity because T=20s was contended).
	now = now.Add(5 * time.Second)
	expectLockedPass("bsc")
	if err := w.runPeriodicPass(periodicCtx); err != nil {
		t.Fatal(err)
	}
	// T=30s: ethereum due again -> Round 3 (unaffected by T=20s contention when eth wasn't due!).
	now = now.Add(5 * time.Second)
	expectLockedPass("bsc", "ethereum")
	if err := w.runPeriodicPass(periodicCtx); err != nil {
		t.Fatal(err)
	}

	wantBSC := []uint64{1, 2, 3, 4, 6, 7}
	wantETH := []uint64{1, 2, 3}
	if fmt.Sprint(roundsByChain["bsc"]) != fmt.Sprint(wantBSC) {
		t.Fatalf("bsc rounds = %v, want %v", roundsByChain["bsc"], wantBSC)
	}
	if fmt.Sprint(roundsByChain["ethereum"]) != fmt.Sprint(wantETH) {
		t.Fatalf("ethereum rounds = %v, want %v", roundsByChain["ethereum"], wantETH)
	}
}

func TestScanAllRateLimitRetryDoesNotSkipSlowerPerChainInterval(t *testing.T) {
	prevBackoff := scanRateLimitRoundBackoff
	scanRateLimitRoundBackoff = time.Millisecond
	t.Cleanup(func() { scanRateLimitRoundBackoff = prevBackoff })

	var ethHeadCalls atomic.Int32
	ethSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_chainId":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`))
		case "eth_blockNumber":
			if ethHeadCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x6e"}`)) // 110
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[]}`))
		}
	}))
	t.Cleanup(ethSrv.Close)

	bscFix := newRPCFixture(testTransfer())
	bscFix.logs = []evmLog{}
	bscFix.head = "0x6e"
	bscFix.chainID = "0x38"

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(2)

	tr := testTransfer()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	w := NewWorker(
		db,
		map[string]*rpc.Pool{
			"bsc":      bscFix.pool(t),
			"ethereum": rpc.NewPoolWithHTTPClient(ethSrv.URL, ethSrv.Client()),
		},
		[]ChainConfig{
			{Chain: "bsc", Tokens: []string{tr.Token}, Confirmations: 5, Decimals: map[string]int{tr.Token: 6}, ScanInterval: 5 * time.Second},
			{Chain: "ethereum", Tokens: []string{tr.Token}, Confirmations: 5, Decimals: map[string]int{tr.Token: 6}, ScanInterval: 30 * time.Second},
		},
		NewCursorStore(db),
		&recordingHandler{},
		func(context.Context, string) ([]string, error) { return []string{tr.To}, nil },
		5*time.Second,
		2000,
	)
	w.recentReplay = false
	w.liveProgress = false
	w.clock = func() time.Time { return now }

	// Pass 1: bsc succeeds, ethereum gets HTTP 429 on eth_blockNumber.
	mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WithArgs(scanLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(105))
	mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows())
	mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows())
	mock.ExpectQuery(`SELECT pg_advisory_unlock`).WithArgs(scanLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

	// Immediate 429 retry inside scanAll: ethereum MUST be retried (not skipped by 30s ScanInterval!).
	mock.ExpectQuery(`SELECT pg_try_advisory_lock`).WithArgs(scanLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(105))
	mock.ExpectQuery(`SELECT last_block`).WithArgs("ethereum").
		WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(105))
	mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows())
	mock.ExpectQuery(`FROM deposit_transactions`).WillReturnRows(observationRows())
	mock.ExpectQuery(`SELECT pg_advisory_unlock`).WithArgs(scanLockKey).
		WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

	w.scanAll(t.Context())
	if got := ethHeadCalls.Load(); got < 2 {
		t.Fatalf("ethereum was skipped on scanAll 429 retry: eth_blockNumber calls=%d, want >=2", got)
	}
	// After the retry succeeded, ethereum IS marked scanned and skipped at T+5s.
	now = now.Add(5 * time.Second)
	if w.isChainPeriodicDue(w.chains[1], now) {
		t.Fatal("ethereum should not be due at T+5s after completing 429 retry")
	}
}

func TestScanOnceResetsCoverageAcrossRepeatedGuardPasses(t *testing.T) {
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.logs = []evmLog{}
	fixture.head = "0x6e" // 110

	w, mock, _ := workerFixture(t, fixture)
	w.handler = nil
	w.liveProgress = false
	w.recentReplay = false
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})

	for i := 0; i < 5; i++ {
		mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
			WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(105))
		if err := w.ScanOnce(t.Context()); err != nil {
			t.Fatalf("pass %d failed: %v", i, err)
		}
		w.replayMu.Lock()
		cov := w.coverage["bsc"]
		n := 0
		if cov != nil {
			n = len(cov.ranges)
		}
		w.replayMu.Unlock()
		if n != 1 {
			t.Fatalf("pass %d accumulated %d coverage ranges in reused guard worker, want 1", i, n)
		}
	}
}

func TestHeadSecurityWindowPlanFailureCarryPrefixAndObserveIntervalIsolation(t *testing.T) {
	hashOf := func(tag string, n uint64) string {
		return fmt.Sprintf("0x%064x", new(big.Int).SetBytes([]byte(fmt.Sprintf("%s-%d", tag, n))))
	}
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.logs = []evmLog{}
	fixture.head = "0x6e" // 110
	fixture.blocks = map[uint64]any{
		110: map[string]any{"number": "0x6e", "hash": hashOf("canon", 110), "parentHash": hashOf("canon", 109)},
		111: map[string]any{"number": "0x6f", "hash": hashOf("canon", 111), "parentHash": hashOf("canon", 110)},
		112: map[string]any{"number": "0x70", "hash": hashOf("canon", 112), "parentHash": hashOf("canon", 111)},
	}

	w, mock, _ := workerFixture(t, fixture)
	w.liveProgress = false
	w.recentReplay = false
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }

	failSec := false
	var secRanges [][2]uint64
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		secRanges = append(secRanges, [2]uint64{from, to})
		if failSec {
			return &rpc.Failure{Kind: "transport"}
		}
		return nil
	})

	// Chain with a long ObserveHeadInterval (1 hour) must NOT stretch head security refresh past 30s.
	chain := w.chains[0]
	chain.MaxRange = 50
	chain.ObserveHeadInterval = time.Hour

	runPass := func(cursor uint64, wantErr bool) {
		t.Helper()
		w.replayMu.Lock()
		w.coverage = make(map[string]*chainCoverage)
		w.replayMu.Unlock()
		mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
			WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(cursor))
		err := w.scanChain(t.Context(), chain)
		if wantErr && err == nil {
			t.Fatal("expected security error, got nil")
		}
		if !wantErr && err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	// Pass 1 (T0, head=110, MaxRange=50 -> [61,110]).
	runPass(105, false)
	if len(secRanges) != 1 || secRanges[0] != [2]uint64{61, 110} {
		t.Fatalf("pass 1 secRanges = %v, want [[61 110]]", secRanges)
	}

	// Pass 2 (T0+5s, head=112): incremental security [111,112] fails transiently.
	// Failed head security pass MUST NOT carry forward stale [61,110] coverage.
	now = now.Add(5 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x70" // 112
	fixture.mu.Unlock()
	failSec = true
	runPass(107, true)
	if w.securityCovered("bsc", 110) || w.securityCovered("bsc", 112) {
		t.Fatal("failed head security pass carried forward unconfirmed securityCovered")
	}

	// Pass 3 (T0+10s, head=112, MaxRange grew to 200 -> wantFrom=1 < lastSecurityFrom=61):
	// MUST trigger full refresh [1,112] instead of marking unscanned [1,60] covered.
	now = now.Add(5 * time.Second)
	failSec = false
	chain.MaxRange = 200
	runPass(107, false)
	if got := secRanges[len(secRanges)-1]; got != [2]uint64{1, 112} {
		t.Fatalf("expanded window secRange = %v, want full [1 112]", got)
	}

	// Pass 4 (T0+45s, head=112 unchanged, >30s defaultHeadRefreshInterval despite 1h ObserveHeadInterval):
	// MUST force full refresh [1,112].
	now = now.Add(35 * time.Second)
	runPass(107, false)
	if got := secRanges[len(secRanges)-1]; got != [2]uint64{1, 112} {
		t.Fatalf("30s security refresh was stretched by ObserveHeadInterval: secRanges=%v", secRanges)
	}
}

func TestNativeBlockCacheReorgDetectedDuringRetryRoundRefetchesCachedBlocks(t *testing.T) {
	prevDelay := batchRetryDelay
	batchRetryDelay = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { batchRetryDelay = prevDelay })

	hashOf := func(tag string, n uint64) string {
		return fmt.Sprintf("0x%064x", new(big.Int).SetBytes([]byte(fmt.Sprintf("%s-%d", tag, n))))
	}
	recipient := "0x1111111111111111111111111111111111111111"
	sender := "0x3333333333333333333333333333333333333333"
	txOld164 := "0x" + strings.Repeat("a1", 32)
	txNew164 := "0x" + strings.Repeat("b2", 32)

	var fail165Once atomic.Bool
	fail165Once.Store(true)
	blocks := map[uint64]map[string]any{
		163: {"number": "0xa3", "hash": hashOf("canon-a", 163), "parentHash": hashOf("canon-a", 162), "transactions": []any{}},
		164: {
			"number": "0xa4", "hash": hashOf("canon-b", 164), "parentHash": hashOf("canon-a", 163),
			"transactions": []any{nativeTxEntry(txNew164, sender, recipient, false, big.NewInt(900))},
		},
		165: {"number": "0xa5", "hash": hashOf("canon-b", 165), "parentHash": hashOf("canon-b", 164), "transactions": []any{}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var tag string
		_ = json.Unmarshal(req.Params[0], &tag)
		num, _ := hexQuantity(tag)
		if num == 165 && fail165Once.CompareAndSwap(true, false) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": blocks[num]})
	}))
	t.Cleanup(srv.Close)

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	cache := newNativeBlockCache(30*time.Second, 64, func() time.Time { return now })
	// Pre-populate cache with pre-reorg blocks 163 and 164 (canon-a).
	cache.put("ethereum", cachedNativeBlock{number: 163, hash: hashOf("canon-a", 163), parentHash: hashOf("canon-a", 162), fetchedAt: now})
	cache.put("ethereum", cachedNativeBlock{
		number: 164, hash: hashOf("canon-a", 164), parentHash: hashOf("canon-a", 163), fetchedAt: now,
		txs: []cachedNativeTx{{hash: txOld164, from: sender, to: recipient, value: big.NewInt(500)}},
	})

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	sc := NewEVMScanner(pool).withNativeCache(cache)
	transfers, err := sc.ScanNativeRange(t.Context(), "ethereum", 163, 165, []string{recipient})
	if err != nil {
		t.Fatal(err)
	}
	if len(transfers) != 1 || transfers[0].TxHash != txNew164 || transfers[0].BlockHash != hashOf("canon-b", 164) {
		t.Fatalf("reorg detected during retry round did not re-fetch cached block 164: got %+v", transfers)
	}
}

func TestSyncWitnessHistoricalCacheDoesNotPromoteStaleHeadToNearTip(t *testing.T) {
	prevTTL := syncWitnessCacheTTL
	syncWitnessCacheTTL = 10 * time.Millisecond
	t.Cleanup(func() { syncWitnessCacheTTL = prevTTL })

	node := newSyncNode(t, 500, nil)
	pool := nodePool(node)

	head, ep, err := pool.BlockNumberEndpoint(t.Context())
	if err != nil || head != 500 {
		t.Fatalf("seed failed: head=%d err=%v", head, err)
	}
	// Let the short fresh TTL expire while the 60s historical window remains valid.
	time.Sleep(25 * time.Millisecond)

	witness := newSyncWitness(pool)
	// Historical check at height 400 (500-400=100 >= 64) MUST succeed via the 60s
	// historical cache with zero extra eth_blockNumber RPCs.
	if err := witness.require(t.Context(), ep, 400, true); err != nil {
		t.Fatalf("historical witness check failed: %v", err)
	}
	if got := node.headCalls.Load(); got != 1 {
		t.Fatalf("historical check issued unexpected eth_blockNumber: calls=%d, want 1", got)
	}

	// A subsequent near-tip check (historical=false) at height 500 MUST NOT
	// reuse the expired head via witness.entries: it must re-probe eth_blockNumber!
	if err := witness.require(t.Context(), ep, 500, false); err != nil {
		t.Fatalf("near-tip witness check failed: %v", err)
	}
	if got := node.headCalls.Load(); got != 2 {
		t.Fatalf("historical hit promoted stale head into near-tip witness: calls=%d, want 2", got)
	}
}

func TestRecheckCreditedIntervalClauseHandlesNullReason(t *testing.T) {
	var capturedSQL string
	sqlDB, sqlMock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(_, actual string) error {
		capturedSQL = actual
		return nil
	})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlMock.ExpectQuery("capture").WillReturnRows(observationRows())

	// Only provisional interval set (credited=0, provisional=10s) exercises the NOT (...) branch.
	w := &Worker{db: sqlDB}
	w.SetRecheckConfig(0, 10*time.Second, 60)
	if err := w.recheckCredited(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(capturedSQL, "COALESCE(d.reason, '')") {
		t.Fatalf("expected NULL-safe COALESCE(d.reason, '') in SQL:\n%s", capturedSQL)
	}

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	stamp := func(v time.Time) string { return v.Format("2006-01-02 15:04:05") }
	sqliteQuery := strings.NewReplacer(
		"d.amount::text", "CAST(d.amount AS TEXT)",
		"NOW() - INTERVAL '1 hour'", fmt.Sprintf("'%s'", stamp(now.Add(-time.Hour))),
		"NOW() - INTERVAL '10 seconds'", fmt.Sprintf("'%s'", stamp(now.Add(-10*time.Second))),
	).Replace(capturedSQL)

	sqliteDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqliteDB.Close() })
	sqliteDB.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TABLE payment_orders (id INTEGER PRIMARY KEY, completed_at TEXT, created_at TEXT)`,
		`CREATE TABLE deposit_transactions (
			id INTEGER PRIMARY KEY, chain TEXT DEFAULT 'bsc', tx_hash TEXT, log_index INTEGER DEFAULT 0,
			from_address TEXT DEFAULT 'f', to_address TEXT DEFAULT 't', token TEXT DEFAULT 'tok',
			amount TEXT DEFAULT '1', block_number INTEGER DEFAULT 101, block_hash TEXT DEFAULT 'bh',
			reason TEXT, status TEXT DEFAULT 'credited', created_at TEXT, last_attempt_at TEXT,
			order_id INTEGER, provisional INTEGER NOT NULL DEFAULT 0)`,
	} {
		if _, err := sqliteDB.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sqliteDB.ExecContext(t.Context(),
		`INSERT INTO payment_orders(id, completed_at, created_at) VALUES(1, ?, ?)`,
		stamp(now.Add(-5*time.Minute)), stamp(now.Add(-5*time.Minute))); err != nil {
		t.Fatal(err)
	}
	// Finalized row with reason = NULL and recent last_attempt_at = now-2s MUST still be selected when credited=0.
	if _, err := sqliteDB.ExecContext(t.Context(),
		`INSERT INTO deposit_transactions(id, tx_hash, reason, status, created_at, last_attempt_at, order_id, provisional) VALUES(1, 'null_reason_finalized', NULL, 'credited', ?, ?, 1, 0)`,
		stamp(now.Add(-5*time.Minute)), stamp(now.Add(-2*time.Second))); err != nil {
		t.Fatal(err)
	}
	// Wait: readObservations scans reason into Go string (not sql.NullString), so query COALESCE for scan check.
	var txHash string
	if err := sqliteDB.QueryRowContext(t.Context(), strings.Replace(sqliteQuery, "d.reason,", "COALESCE(d.reason, ''),", 1)).Scan(
		new(string), &txHash, new(int), new(string), new(string), new(string),
		new(string), new(uint64), new(string), new(string), new(bool)); err != nil {
		t.Fatalf("finalized row with NULL reason was filtered out: %v\nSQL:\n%s", err, sqliteQuery)
	}
	if txHash != "null_reason_finalized" {
		t.Fatalf("got %q, want null_reason_finalized", txHash)
	}
}

func TestSyncWitnessRejectsRegressedEndpointWithinFreshTTL(t *testing.T) {
	var head atomic.Uint64
	var headCalls atomic.Int64
	head.Store(100)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_blockNumber":
			headCalls.Add(1)
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":"0x%x"}`, head.Load())
		case "eth_getLogs":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":[]}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	// Pass 1 observes head=100, populating CachedEndpointHead within the 5s fresh TTL.
	gotHead, ep, err := pool.BlockNumberEndpoint(t.Context())
	if err != nil || gotHead != 100 || ep != srv.URL {
		t.Fatalf("seed BlockNumberEndpoint = (%d, %q, %v), want (100, %q, nil)", gotHead, ep, err, srv.URL)
	}
	if cached, ok := pool.CachedEndpointHead(ep, syncWitnessCacheTTL); !ok || cached != 100 {
		t.Fatalf("CachedEndpointHead = (%d, %v), want (100, true)", cached, ok)
	}

	// Endpoint immediately regresses to 99 within the fresh TTL (e.g. reorg or LB flip).
	head.Store(99)

	// Pass 2 (fresh syncWitness): empty eth_getLogs for [95,100] MUST NOT be satisfied by
	// the stale cross-pass cached head=100; it must probe eth_blockNumber and reject as stale.
	if _, err := NewEVMScanner(pool).ScanRange(t.Context(), "bsc", 95, 100, []string{splitToken}, syncRecipients(1)); err == nil {
		t.Fatal("regressed endpoint satisfied near-tip empty getLogs using cross-pass CachedEndpointHead")
	} else {
		var failure *rpc.Failure
		if !errors.As(err, &failure) || failure.Kind != "stale" {
			t.Fatalf("expected stale failure for regressed endpoint, got %v", err)
		}
	}
	if headCalls.Load() != 2 {
		t.Fatalf("expected live witness probe after regression, headCalls=%d want 2", headCalls.Load())
	}

	// Intra-pass reuse: a syncWitness seeded in the current pass reuses its head without re-probing.
	head.Store(200)
	if _, _, err := pool.BlockNumberEndpoint(t.Context()); err != nil {
		t.Fatal(err)
	}
	samePass := newSyncWitness(pool)
	samePass.record(ep, 200)
	callsBefore := headCalls.Load()
	if err := samePass.require(t.Context(), ep, 200, false); err != nil {
		t.Fatalf("intra-pass witness reuse failed: %v", err)
	}
	if headCalls.Load() != callsBefore {
		t.Fatalf("intra-pass witness issued unexpected probe: %d -> %d", callsBefore, headCalls.Load())
	}

	// Cross-pass fresh cache still skips re-probing when conservatively deep behind cached head
	// (cached - height >= syncWitnessFreshRegressionMargin), without promoting cached head for near-tip checks.
	nextPass := newSyncWitness(pool)
	deepHeight := uint64(200 - syncWitnessFreshRegressionMargin)
	if err := nextPass.require(t.Context(), ep, deepHeight, false); err != nil {
		t.Fatalf("deep cross-pass fresh witness failed: %v", err)
	}
	if headCalls.Load() != callsBefore {
		t.Fatalf("deep cross-pass fresh witness issued unexpected probe: %d -> %d", callsBefore, headCalls.Load())
	}
	// Near-tip check on the same nextPass witness must STILL probe live head (not promoted).
	head.Store(199)
	if err := nextPass.require(t.Context(), ep, 200, false); err == nil {
		t.Fatal("deep cross-pass fresh cache hit promoted stale head into near-tip witness")
	}
	if headCalls.Load() != callsBefore+1 {
		t.Fatalf("near-tip check after deep hit expected 1 live probe, got %d", headCalls.Load()-callsBefore)
	}
}

func TestNativeBlockCacheReorgInvalidatesCachedSlotsOnCancel(t *testing.T) {
	hashOf := func(tag string, n uint64) string {
		return fmt.Sprintf("0x%064x", new(big.Int).SetBytes([]byte(fmt.Sprintf("%s-%d", tag, n))))
	}
	recipient := "0x1111111111111111111111111111111111111111"
	sender := "0x3333333333333333333333333333333333333333"
	txOld164 := "0x" + strings.Repeat("a1", 32)
	txNew164 := "0x" + strings.Repeat("b2", 32)

	for _, cancelMode := range []string{"before_refetch", "mid_refetch"} {
		t.Run(cancelMode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)

			blocks := map[uint64]map[string]any{
				163: {"number": "0xa3", "hash": hashOf("canon-a", 163), "parentHash": hashOf("canon-a", 162), "transactions": []any{}},
				164: {
					"number": "0xa4", "hash": hashOf("canon-b", 164), "parentHash": hashOf("canon-a", 163),
					"transactions": []any{nativeTxEntry(txNew164, sender, recipient, false, big.NewInt(900))},
				},
				165: {"number": "0xa5", "hash": hashOf("canon-b", 165), "parentHash": hashOf("canon-b", 164), "transactions": []any{}},
				166: {"number": "0xa6", "hash": hashOf("canon-b", 166), "parentHash": hashOf("canon-b", 165), "transactions": []any{}},
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Params []json.RawMessage `json:"params"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var tag string
				_ = json.Unmarshal(req.Params[0], &tag)
				num, _ := hexQuantity(tag)
				// In before_refetch: block 165 completes and triggers reorgDetected, then
				// block 166 cancels ctx before refetchCachedOnReorg starts.
				if cancelMode == "before_refetch" && num == 166 {
					cancel()
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				// In mid_refetch: block 165 triggers reorgDetected, re-fetch starts with
				// block 163 succeeding, then block 164 cancels ctx mid-refetch.
				if cancelMode == "mid_refetch" && num == 164 {
					cancel()
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": blocks[num]})
			}))
			t.Cleanup(srv.Close)

			now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
			cache := newNativeBlockCache(30*time.Second, 64, func() time.Time { return now })
			cache.put("ethereum", cachedNativeBlock{number: 163, hash: hashOf("canon-a", 163), parentHash: hashOf("canon-a", 162), fetchedAt: now})
			cache.put("ethereum", cachedNativeBlock{
				number: 164, hash: hashOf("canon-a", 164), parentHash: hashOf("canon-a", 163), fetchedAt: now,
				txs: []cachedNativeTx{{hash: txOld164, from: sender, to: recipient, value: big.NewInt(500)}},
			})

			pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
			sc := (&EVMScanner{pool: pool, concurrency: 1}).withNativeCache(cache)
			toBlock := uint64(165)
			if cancelMode == "before_refetch" {
				toBlock = 166
			}
			transfers, err := sc.ScanNativeRange(ctx, "ethereum", 163, toBlock, []string{recipient})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled error after reorg+cancel (%s), got err=%v transfers=%+v", cancelMode, err, transfers)
			}
			for _, tr := range transfers {
				if strings.EqualFold(tr.TxHash, txOld164) {
					t.Fatalf("returned stale pre-reorg cached transfer %s on cancel (%s): %+v", txOld164, cancelMode, transfers)
				}
			}
		})
	}
}

func TestTransactionIsFinalCachedRefetchesLiveHeadNearBoundaryWithoutSafeTag(t *testing.T) {
	var tip atomic.Uint64
	var headCalls atomic.Int64
	tip.Store(102)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "eth_getBlockByNumber":
			// Simulate a chain/provider that does not support the "safe" tag.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": 1,
				"error": map[string]any{"code": -32602, "message": "safe tag unsupported"},
			})
		case "eth_blockNumber":
			headCalls.Add(1)
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":"0x%x"}`, tip.Load())
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())
	cache := newReconcileBatchCache()

	// Deep row 1 (block 10, conf=2, head=102): populates batch head cache.
	final1, err := transactionIsFinalCached(t.Context(), pool, "polygon", 10, 2, cache)
	if err != nil || !final1 {
		t.Fatalf("deep row 1 = (%v, %v), want (true, nil)", final1, err)
	}
	if headCalls.Load() != 1 {
		t.Fatalf("deep row 1 headCalls = %d, want 1", headCalls.Load())
	}

	// Deep row 2 (block 20, conf=2, depth-conf = 80 >= 64): reuses cached head with 0 extra RPCs.
	final2, err := transactionIsFinalCached(t.Context(), pool, "polygon", 20, 2, cache)
	if err != nil || !final2 {
		t.Fatalf("deep row 2 = (%v, %v), want (true, nil)", final2, err)
	}
	if headCalls.Load() != 1 {
		t.Fatalf("deep row 2 did not reuse cached head: headCalls = %d, want 1", headCalls.Load())
	}

	// Canonical tip regresses mid-batch from 102 to 101!
	tip.Store(101)

	// Borderline row 3 (block 100, conf=2): cached head=102 would overstate depth (102-100=2),
	// so it MUST re-fetch live eth_blockNumber (101) and return final=false.
	final3, err := transactionIsFinalCached(t.Context(), pool, "polygon", 100, 2, cache)
	if err != nil || final3 {
		t.Fatalf("borderline row 3 after tip regression = (%v, %v), want (false, nil)", final3, err)
	}
	if headCalls.Load() != 2 {
		t.Fatalf("borderline row 3 expected live head refetch: headCalls = %d, want 2", headCalls.Load())
	}
}

func TestVerifyCanonicalBlockCachedRefreshesHeaderOnMidBatchReorgConflict(t *testing.T) {
	hashA := "0x" + strings.Repeat("aa", 32)
	hashB := "0x" + strings.Repeat("bb", 32)
	var mu sync.Mutex
	canonicalHash := hashA
	var canonicalCalls atomic.Int64

	token := "0x" + strings.Repeat("11", 20)
	fromAddr := "0x" + strings.Repeat("22", 20)
	toAddr := "0x" + strings.Repeat("33", 20)
	tx1 := "0x" + strings.Repeat("41", 32)
	tx2 := "0x" + strings.Repeat("42", 32)

	tr1 := Transfer{Chain: "ethereum", TxHash: tx1, LogIndex: 0, From: fromAddr, To: toAddr, Token: token, Amount: big.NewInt(1_000_000), BlockNumber: 101, BlockHash: hashA}
	tr2Old := Transfer{Chain: "ethereum", TxHash: tx2, LogIndex: 0, From: fromAddr, To: toAddr, Token: token, Amount: big.NewInt(1_000_000), BlockNumber: 101, BlockHash: hashA}
	tr2New := Transfer{Chain: "ethereum", TxHash: tx2, LogIndex: 0, From: fromAddr, To: toAddr, Token: token, Amount: big.NewInt(1_000_000), BlockNumber: 101, BlockHash: hashB}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch req.Method {
		case "eth_chainId":
			result = "0x1"
		case "eth_blockNumber":
			result = "0x3e8" // 1000
		case "eth_getTransactionReceipt":
			var txHash string
			_ = json.Unmarshal(req.Params[0], &txHash)
			if strings.EqualFold(txHash, tx1) {
				result = map[string]any{"status": "0x1", "blockNumber": "0x65", "blockHash": hashA, "transactionHash": tx1, "logs": []evmLog{logFor(tr1)}}
			} else {
				// Simulate reorg happening between Row 1 and Row 2 in the same reconcile batch.
				mu.Lock()
				canonicalHash = hashB
				mu.Unlock()
				result = map[string]any{"status": "0x1", "blockNumber": "0x65", "blockHash": hashB, "transactionHash": tx2, "logs": []evmLog{logFor(tr2New)}}
			}
		case "eth_getBlockByNumber":
			var tag string
			_ = json.Unmarshal(req.Params[0], &tag)
			switch tag {
			case "safe":
				result = map[string]any{"number": "0x3e8"}
			default:
				canonicalCalls.Add(1)
				mu.Lock()
				h := canonicalHash
				mu.Unlock()
				result = map[string]any{"number": tag, "hash": h}
			}
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}))
	t.Cleanup(srv.Close)

	pool := rpc.NewPoolWithHTTPClient(srv.URL, srv.Client())

	// Direct unit check on verifyCanonicalBlockCached:
	cache := newReconcileBatchCache()
	if err := verifyCanonicalBlockCached(t.Context(), pool, "ethereum", &ReceiptCheck{BlockNumber: 101, BlockHash: hashA}, cache); err != nil {
		t.Fatalf("row 1 canonical check failed: %v", err)
	}
	if canonicalCalls.Load() != 1 {
		t.Fatalf("expected 1 canonical call, got %d", canonicalCalls.Load())
	}
	// Matching hash hits cache (0 extra RPCs).
	if err := verifyCanonicalBlockCached(t.Context(), pool, "ethereum", &ReceiptCheck{BlockNumber: 101, BlockHash: hashA}, cache); err != nil {
		t.Fatalf("row 1b cached canonical check failed: %v", err)
	}
	if canonicalCalls.Load() != 1 {
		t.Fatalf("matching cached hash should not re-fetch: calls=%d", canonicalCalls.Load())
	}
	// Mid-batch reorg replaces block 101 with hashB; conflicting receipt MUST re-fetch and succeed.
	mu.Lock()
	canonicalHash = hashB
	mu.Unlock()
	if err := verifyCanonicalBlockCached(t.Context(), pool, "ethereum", &ReceiptCheck{BlockNumber: 101, BlockHash: hashB}, cache); err != nil {
		t.Fatalf("reorg-reincluded block hashB was falsely rejected: %v", err)
	}
	if canonicalCalls.Load() != 2 {
		t.Fatalf("conflicting hash must re-fetch live header: calls=%d, want 2", canonicalCalls.Load())
	}
	// Stale hashA now fails after live verification against refreshed hashB.
	if err := verifyCanonicalBlockCached(t.Context(), pool, "ethereum", &ReceiptCheck{BlockNumber: 101, BlockHash: hashA}, cache); !errors.Is(err, ErrNonCanonicalBlock) {
		t.Fatalf("stale hashA expected ErrNonCanonicalBlock, got %v", err)
	}

	// End-to-end reconcile check: Row 1 caches hashA, reorg happens before Row 2, and pending
	// Row 2 (reincluded in canonical block 101 hashB) is credited instead of marked reverted!
	mu.Lock()
	canonicalHash = hashA
	mu.Unlock()

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	handler := &recordingHandler{}
	w := &Worker{
		db:      db,
		pools:   map[string]*rpc.Pool{"ethereum": pool},
		chains:  []ChainConfig{{Chain: "ethereum", Tokens: []string{token}, Confirmations: 64, Decimals: map[string]int{token: 6}}},
		handler: handler,
	}
	// Row 1 updates pending attempt and credits; Row 2 refreshes reincluded block_hash=hashB and credits!
	mock.ExpectExec(`UPDATE deposit_transactions\s+SET status = \$1, reason = \$2, last_attempt_at = NOW\(\)`).
		WithArgs("pending", "", "ethereum", tx1, 0, "pending", "").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE deposit_transactions SET block_number = \$1, block_hash = \$2, last_attempt_at = NOW\(\)`).
		WithArgs(uint64(101), hashB, "ethereum", tx2, 0, "").WillReturnResult(sqlmock.NewResult(0, 1))

	observations := []depositObservation{
		{chain: "ethereum", txHash: tx1, logIndex: 0, from: fromAddr, to: toAddr, token: token, amount: "1", blockNumber: 101, blockHash: hashA, status: "pending"},
		{chain: "ethereum", txHash: tx2, logIndex: 0, from: fromAddr, to: toAddr, token: token, amount: "1", blockNumber: tr2Old.BlockNumber, blockHash: tr2Old.BlockHash, status: "pending"},
	}
	if err := w.reconcile(t.Context(), observations); err != nil {
		t.Fatalf("reconcile failed on mid-batch reorg reinclusion: %v", err)
	}
	if len(handler.processed) != 2 || !strings.EqualFold(handler.processed[1].BlockHash, hashB) {
		t.Fatalf("reincluded pending deposit was not credited with refreshed hashB: processed=%+v", handler.processed)
	}
}

func TestHeadSecurityIncrementalCarryVerifiesCanonicalHashAndRescansOnReorg(t *testing.T) {
	hashOf := func(tag string, n uint64) string {
		return fmt.Sprintf("0x%064x", new(big.Int).SetBytes([]byte(fmt.Sprintf("%s-%d", tag, n))))
	}
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.logs = []evmLog{}
	fixture.head = "0x6e" // 110
	fixture.blocks = map[uint64]any{
		110: map[string]any{"number": "0x6e", "hash": hashOf("a", 110), "parentHash": hashOf("a", 109)},
	}

	w, mock, _ := workerFixture(t, fixture)
	w.liveProgress = true
	w.recentReplay = false
	w.interval = 5 * time.Second
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }

	var secRanges [][2]uint64
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		secRanges = append(secRanges, [2]uint64{from, to})
		return nil
	})

	runPass := func(cursor uint64) {
		t.Helper()
		w.replayMu.Lock()
		w.coverage = make(map[string]*chainCoverage)
		w.replayMu.Unlock()
		mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").
			WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(cursor))
		if err := w.scanChain(t.Context(), w.chains[0]); err != nil {
			t.Fatalf("scanChain failed: %v", err)
		}
	}

	// Pass 1 (head=110, hash a-110): full head security scan [1,110].
	runPass(105)
	if len(secRanges) != 1 || secRanges[0] != [2]uint64{1, 110} {
		t.Fatalf("pass 1 secRanges = %v, want [[1 110]]", secRanges)
	}
	logsAfterPass1 := fixture.callCount("eth_getLogs")

	// Pass 2 (T+5s, head=110, hash a-110 unchanged): verifies canonical hash and skips scan.
	now = now.Add(5 * time.Second)
	runPass(105)
	if len(secRanges) != 1 {
		t.Fatalf("pass 2 unchanged hash re-ran securityRange: %v", secRanges)
	}

	// Pass 3 (T+10s, head=110 SAME HEIGHT REORG: block 110 replaced by b-110!):
	// MUST detect hash mismatch, invalidate native cache, re-scan FULL [1,110], and re-observe head.
	w.nativeBlockCache().put("bsc", cachedNativeBlock{number: 110, hash: hashOf("a", 110), fetchedAt: now})
	now = now.Add(5 * time.Second)
	fixture.mu.Lock()
	fixture.blocks[110] = map[string]any{"number": "0x6e", "hash": hashOf("b", 110), "parentHash": hashOf("a", 109)}
	fixture.mu.Unlock()
	runPass(105)
	if len(secRanges) != 2 || secRanges[1] != [2]uint64{1, 110} {
		t.Fatalf("same-height reorg did not force full head security rescan: %v", secRanges)
	}
	if _, ok := w.nativeBlockCache().get("bsc", 110); ok {
		t.Fatal("same-height reorg did not invalidate nativeBlockCache")
	}
	if fixture.callCount("eth_getLogs") <= logsAfterPass1 {
		t.Fatal("same-height reorg did not trigger observeHead")
	}

	// Pass 4 (T+15s, head=111, +1 advance with parentHash == b-110): incremental scan [111,111].
	now = now.Add(5 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x6f" // 111
	fixture.blocks[111] = map[string]any{"number": "0x6f", "hash": hashOf("b", 111), "parentHash": hashOf("b", 110)}
	fixture.mu.Unlock()
	runPass(106)
	if len(secRanges) != 3 || secRanges[2] != [2]uint64{111, 111} {
		t.Fatalf("+1 valid parentHash expected incremental [111,111], got %v", secRanges)
	}

	// Pass 5 (T+20s, head=112, +1 advance REORG: block 112 parentHash points to c-111 != b-111):
	// MUST force full head security scan [1,112].
	now = now.Add(5 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x70" // 112
	fixture.blocks[111] = map[string]any{"number": "0x6f", "hash": hashOf("c", 111), "parentHash": hashOf("b", 110)}
	fixture.blocks[112] = map[string]any{"number": "0x70", "hash": hashOf("c", 112), "parentHash": hashOf("c", 111)}
	fixture.mu.Unlock()
	runPass(107)
	if len(secRanges) != 4 || secRanges[3] != [2]uint64{1, 112} {
		t.Fatalf("+1 parentHash mismatch did not force full scan [1,112]: %v", secRanges)
	}

	// Pass 6 (T+25s, head=114, multi-block advance REORG: block 112 hash changed c-112 -> d-112):
	// MUST force full head security scan [1,114].
	now = now.Add(5 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x72" // 114
	fixture.blocks[112] = map[string]any{"number": "0x70", "hash": hashOf("d", 112), "parentHash": hashOf("c", 111)}
	fixture.blocks[114] = map[string]any{"number": "0x72", "hash": hashOf("d", 114), "parentHash": hashOf("d", 113)}
	fixture.mu.Unlock()
	runPass(109)
	if len(secRanges) != 5 || secRanges[4] != [2]uint64{1, 114} {
		t.Fatalf("multi-block advance reorg did not force full scan [1,114]: %v", secRanges)
	}

	// Pass 7 (T+30s, head=115, canonical header lookup fails):
	// Cannot verify lastSecurityHead -> MUST fall back to full head security scan [1,115].
	now = now.Add(5 * time.Second)
	fixture.mu.Lock()
	fixture.head = "0x73" // 115
	fixture.fail = "canonical"
	fixture.mu.Unlock()
	runPass(110)
	if len(secRanges) != 6 || secRanges[5] != [2]uint64{1, 115} {
		t.Fatalf("unverifiable canonical header did not force full scan [1,115]: %v", secRanges)
	}
}
