package rpc

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
)

type quotaNode struct {
	srv         *httptest.Server
	calls       atomic.Int64
	chainCalls  atomic.Int64
	headCalls   atomic.Int64
	tagCalls    atomic.Int64
	gasCalls    atomic.Int64
	logCalls    atomic.Int64
	failStatus  atomic.Int32
	head        atomic.Uint64
	tagHeight   atomic.Uint64
	tagNull     atomic.Bool
	chainIDHex  atomic.Value
	gasPriceHex atomic.Value
	delay       time.Duration
}

func newQuotaNode(t *testing.T, chainID string, head, tagHeight uint64, gasPrice string, delay time.Duration) *quotaNode {
	t.Helper()
	n := &quotaNode{delay: delay}
	n.head.Store(head)
	n.tagHeight.Store(tagHeight)
	n.chainIDHex.Store(chainID)
	n.gasPriceHex.Store(gasPrice)
	n.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.calls.Add(1)
		if n.delay > 0 {
			select {
			case <-time.After(n.delay):
			case <-r.Context().Done():
				return
			}
		}
		if st := int(n.failStatus.Load()); st != 0 {
			http.Error(w, "forced failure", st)
			return
		}
		var raw json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(raw) > 0 && raw[0] == '[' {
			var reqs []rpcRequest
			_ = json.Unmarshal(raw, &reqs)
			out := make([]map[string]any, len(reqs))
			for i, req := range reqs {
				out[i] = map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": n.answer(req.Method)}
			}
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		var req rpcRequest
		_ = json.Unmarshal(raw, &req)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": n.answer(req.Method)})
	}))
	t.Cleanup(n.srv.Close)
	return n
}

func (n *quotaNode) answer(method string) any {
	switch method {
	case "eth_chainId":
		n.chainCalls.Add(1)
		v, _ := n.chainIDHex.Load().(string)
		return v
	case "eth_blockNumber":
		n.headCalls.Add(1)
		return hexutil.EncodeUint64(n.head.Load())
	case "eth_getBlockByNumber":
		n.tagCalls.Add(1)
		if n.tagNull.Load() {
			return nil
		}
		return map[string]any{"number": hexutil.EncodeUint64(n.tagHeight.Load())}
	case "eth_gasPrice":
		n.gasCalls.Add(1)
		v, _ := n.gasPriceHex.Load().(string)
		return v
	case "eth_getLogs":
		n.logCalls.Add(1)
		return []any{}
	default:
		return "0x1"
	}
}

// Simulates 8 paid Ethereum RPC endpoints (e.g. QuickNode 11ms, GetBlock 16ms,
// BlockPI 86ms, plus 5 backups) and proves steady-state traffic sticks 100% to
// the single fastest healthy primary with ZERO quota spent on backups, failing
// over strictly to #2 then #3 ONLY when primary fails.
func TestEightRPCPoolSticksToFastestPrimaryAndFailsOverSequentially(t *testing.T) {
	shrinkRetryDelays(t)
	nodes := make([]*quotaNode, 8)
	urls := make([]string, 8)
	for i := range nodes {
		nodes[i] = newQuotaNode(t, "0x1", 21_000_000, 20_999_968, hexutil.EncodeBig(big.NewInt(15*weiPerGwei)), 0)
		urls[i] = nodes[i].srv.URL
	}
	pool := NewPoolWithHTTPClient(strings.Join(urls, ","), nodes[0].srv.Client())

	// Seed realistic latencies where index 2 (QuickNode 11ms) is fastest,
	// index 5 (GetBlock 16ms) is #2, index 0 (BlockPI 86ms) is #3, and others are slower.
	pool.SeedEndpointLatency(urls[0], 86*time.Millisecond)
	pool.SeedEndpointLatency(urls[1], 120*time.Millisecond)
	pool.SeedEndpointLatency(urls[2], 11*time.Millisecond) // fastest
	pool.SeedEndpointLatency(urls[3], 200*time.Millisecond)
	pool.SeedEndpointLatency(urls[4], 150*time.Millisecond)
	pool.SeedEndpointLatency(urls[5], 16*time.Millisecond) // #2 (even within old 30ms tie band!)
	pool.SeedEndpointLatency(urls[6], 95*time.Millisecond)
	pool.SeedEndpointLatency(urls[7], 300*time.Millisecond)

	// 1. 50 consecutive calls: 100% go to #2 (QuickNode 11ms), 0 calls to all 7 backups!
	for i := 0; i < 50; i++ {
		_, ep, err := pool.CallEndpoint(t.Context(), "eth_blockNumber", nil)
		if err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
		if ep != urls[2] {
			t.Fatalf("call %d went to %s, want fastest primary %s", i, ep, urls[2])
		}
	}
	for i, n := range nodes {
		if i == 2 {
			if n.calls.Load() != 50 {
				t.Fatalf("fastest primary calls = %d, want 50", n.calls.Load())
			}
		} else if n.calls.Load() != 0 {
			t.Fatalf("idle backup[%d] was billed %d calls while primary was healthy", i, n.calls.Load())
		}
	}

	// 2. Primary (#2) returns 429 -> immediately fails over to #5 (GetBlock 16ms) ONLY!
	nodes[2].failStatus.Store(http.StatusTooManyRequests)
	for i := 0; i < 10; i++ {
		_, ep, err := pool.CallEndpoint(t.Context(), "eth_blockNumber", nil)
		if err != nil {
			t.Fatalf("failover call %d failed: %v", i, err)
		}
		if ep != urls[5] {
			t.Fatalf("failover call %d went to %s, want #2 fastest %s", i, ep, urls[5])
		}
	}
	if nodes[2].calls.Load() != 51 {
		t.Fatalf("cooling primary should only be hit once on failure: got %d", nodes[2].calls.Load())
	}
	if nodes[5].calls.Load() != 10 {
		t.Fatalf("second fastest should serve all 10 failover calls: got %d", nodes[5].calls.Load())
	}
	for i, n := range nodes {
		if i != 2 && i != 5 && n.calls.Load() != 0 {
			t.Fatalf("backup[%d] was touched (%d calls) during failover to #2", i, n.calls.Load())
		}
	}

	// 3. Second fastest (#5) fails 503 -> fails over to #0 (BlockPI 86ms) ONLY!
	nodes[5].failStatus.Store(http.StatusServiceUnavailable)
	_, ep, err := pool.CallEndpoint(t.Context(), "eth_blockNumber", nil)
	if err != nil || ep != urls[0] {
		t.Fatalf("third-tier failover = (%s, %v), want %s", ep, err, urls[0])
	}
	for i, n := range nodes {
		if i != 2 && i != 5 && i != 0 && n.calls.Load() != 0 {
			t.Fatalf("slower backup[%d] was touched (%d calls) before needed", i, n.calls.Load())
		}
	}
}

// Proves production hedge defaults never double-spend quota on normal 300ms-500ms responses.
func TestDefaultHedgeDoesNotDoubleFireOnNormalLatency(t *testing.T) {
	if hedgedRaceDelay < 3*time.Second || hedgedGetLogsRaceDelay < 5*time.Second {
		t.Fatalf("hedge delays too aggressive: fast=%v logs=%v", hedgedRaceDelay, hedgedGetLogsRaceDelay)
	}
	primary := newQuotaNode(t, "0x1", 100, 90, "0x3b9aca00", 300*time.Millisecond)
	backup := newQuotaNode(t, "0x1", 100, 90, "0x3b9aca00", 0)
	pool := NewPoolWithHTTPClient(primary.srv.URL+","+backup.srv.URL, primary.srv.Client())

	_, ep, err := pool.CallEndpoint(t.Context(), "eth_blockNumber", nil)
	if err != nil || ep != primary.srv.URL {
		t.Fatalf("call failed: ep=%s err=%v", ep, err)
	}
	if primary.calls.Load() != 1 || backup.calls.Load() != 0 {
		t.Fatalf("300ms healthy read double-fired backup: primary=%d backup=%d", primary.calls.Load(), backup.calls.Load())
	}
}

// Proves MaxBlockNumber and MaxBlockTagHeight spend 1 call/tick on an 8-RPC pool,
// fail over on stall/lag/null, and remember tag-unsupported nodes.
func TestMaxBlockNumberAndTagHeightQuotaAndLagFailover(t *testing.T) {
	clock := useFakeClock(t)
	nodes := make([]*quotaNode, 8)
	urls := make([]string, 8)
	for i := range nodes {
		nodes[i] = newQuotaNode(t, "0x1", 1000, 960, "0x3b9aca00", 0)
		urls[i] = nodes[i].srv.URL
	}
	pool := NewPoolWithHTTPClient(strings.Join(urls, ","), nodes[0].srv.Client())

	// 10 steady-state ticks where primary advances: strictly 1 call/tick (10 total, 0 on backups!).
	for tick := uint64(0); tick < 10; tick++ {
		nodes[0].head.Store(1000 + tick)
		head, err := pool.MaxBlockNumber(t.Context())
		if err != nil || head != 1000+tick {
			t.Fatalf("tick %d: head=(%d, %v), want %d", tick, head, err, 1000+tick)
		}
		clock.Advance(5 * time.Second)
	}
	if nodes[0].headCalls.Load() != 10 {
		t.Fatalf("primary headCalls = %d, want 10", nodes[0].headCalls.Load())
	}
	for i := 1; i < 8; i++ {
		if nodes[i].headCalls.Load() != 0 {
			t.Fatalf("backup[%d] was hit %d times during healthy MaxBlockNumber ticks", i, nodes[i].headCalls.Load())
		}
	}

	// Primary stalls at 1009 past headStallFailoverWindow while backup[1] is at 1050.
	nodes[1].head.Store(1050)
	clock.Advance(headStallFailoverWindow + time.Second)
	head, err := pool.MaxBlockNumber(t.Context())
	if err != nil || head != 1050 {
		t.Fatalf("stalled primary failover = (%d, %v), want 1050", head, err)
	}
	// Primary is now cooled down as stale, so the next tick goes straight to backup[1] in 1 call!
	p0Before := nodes[0].headCalls.Load()
	p1Before := nodes[1].headCalls.Load()
	nodes[1].head.Store(1051)
	head, err = pool.MaxBlockNumber(t.Context())
	if err != nil || head != 1051 {
		t.Fatalf("post-failover head = (%d, %v), want 1051", head, err)
	}
	if nodes[0].headCalls.Load() != p0Before || nodes[1].headCalls.Load() != p1Before+1 {
		t.Fatalf("post-failover did not stick to backup[1]: p0=%d->%d p1=%d->%d",
			p0Before, nodes[0].headCalls.Load(), p1Before, nodes[1].headCalls.Load())
	}
	for i := 2; i < 8; i++ {
		if nodes[i].headCalls.Load() != 0 {
			t.Fatalf("unused backup[%d] was hit %d times", i, nodes[i].headCalls.Load())
		}
	}

	// MaxBlockTagHeight: primary returns null -> fails over to next endpoint and
	// remembers tag-unsupported so subsequent checks hit the supporting endpoint in 1 call!
	nodes[1].tagNull.Store(true)
	nodes[2].tagHeight.Store(1020)
	// Ensure nodes[1] is fastest so it is tried first on the initial check.
	pool.RecordEndpointSuccess(urls[1], 5*time.Millisecond)
	pool.RecordEndpointSuccess(urls[2], 20*time.Millisecond)
	h, ok, err := pool.MaxBlockTagHeight(t.Context(), "finalized")
	if err != nil || !ok || h != 1020 {
		t.Fatalf("tag failover = (%d, %t, %v), want (1020, true, nil)", h, ok, err)
	}
	if nodes[1].tagCalls.Load() != 1 || nodes[2].tagCalls.Load() != 1 {
		t.Fatalf("first tag check calls = (%d, %d), want (1, 1)", nodes[1].tagCalls.Load(), nodes[2].tagCalls.Load())
	}
	// Subsequent tag checks skip nodes[1] completely (1 call total on nodes[2])!
	for i := 0; i < 5; i++ {
		h, ok, err = pool.MaxBlockTagHeight(t.Context(), "finalized")
		if err != nil || !ok || h != 1020 {
			t.Fatalf("repeat tag check %d failed: (%d, %t, %v)", i, h, ok, err)
		}
	}
	if nodes[1].tagCalls.Load() != 1 || nodes[2].tagCalls.Load() != 6 {
		t.Fatalf("tag-unsupported endpoint was re-queried: n1=%d n2=%d", nodes[1].tagCalls.Load(), nodes[2].tagCalls.Load())
	}
	for i := 3; i < 8; i++ {
		if nodes[i].tagCalls.Load() != 0 {
			t.Fatalf("unused backup[%d] was hit %d times for tag check", i, nodes[i].tagCalls.Load())
		}
	}
}

// Proves ForChain verifies ONLY the fastest healthy primary (1 eth_chainId cold,
// 0 warm) while still enforcing fail-closed lazy eth_chainId verification on
// every backup before any real RPC or batch can ever reach a wrong-chain backup!
func TestForChainLazyVerificationSavesBackupQuotaAndBlocksWrongChainFailover(t *testing.T) {
	shrinkRetryDelays(t)
	nodes := make([]*quotaNode, 8)
	urls := make([]string, 8)
	for i := range nodes {
		cid := "0x38" // BSC
		if i == 1 {
			cid = "0x1" // Rogue wrong-chain backup sitting at index 1!
		}
		nodes[i] = newQuotaNode(t, cid, 5000, 4990, hexutil.EncodeBig(big.NewInt(1*weiPerGwei)), 0)
		urls[i] = nodes[i].srv.URL
	}
	pool := NewPoolWithHTTPClient(strings.Join(urls, ","), nodes[0].srv.Client())

	// 1. Cold ForChain: probes ONLY primary (1 eth_chainId call total across 8 nodes!).
	verified, err := pool.ForChain(t.Context(), 56)
	if err != nil {
		t.Fatalf("ForChain failed: %v", err)
	}
	if nodes[0].chainCalls.Load() != 1 {
		t.Fatalf("primary eth_chainId calls = %d, want 1", nodes[0].chainCalls.Load())
	}
	for i := 1; i < 8; i++ {
		if nodes[i].chainCalls.Load() != 0 {
			t.Fatalf("ForChain eagerly probed idle backup[%d] (%d calls)", i, nodes[i].chainCalls.Load())
		}
	}

	// 2. Warm ForChain within TTL: 0 eth_chainId calls!
	verified2, err := pool.ForChain(t.Context(), 56)
	if err != nil {
		t.Fatalf("warm ForChain failed: %v", err)
	}
	if nodes[0].chainCalls.Load() != 1 {
		t.Fatalf("warm ForChain re-probed primary: %d", nodes[0].chainCalls.Load())
	}

	// 3. Primary fails -> failover hits rogue backup[1] (wrong chain 0x1).
	// Lazy enforcedChainID MUST verify eth_chainId FIRST, reject backup[1] with
	// ZERO eth_getLogs / CallBatch calls reaching it, and land safely on backup[2]!
	nodes[0].failStatus.Store(http.StatusServiceUnavailable)
	_, ep, err := verified2.CallEndpoint(t.Context(), "eth_getLogs", []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x2"}})
	if err != nil {
		t.Fatalf("failover past wrong-chain backup failed: %v", err)
	}
	if ep != urls[2] {
		t.Fatalf("expected failover to verified backup[2], got %s", ep)
	}
	if nodes[1].chainCalls.Load() != 1 {
		t.Fatalf("wrong-chain backup[1] should have been probed once on failover: got %d", nodes[1].chainCalls.Load())
	}
	if nodes[1].logCalls.Load() != 0 {
		t.Fatalf("SECURITY VIOLATION: wrong-chain backup[1] received %d eth_getLogs calls!", nodes[1].logCalls.Load())
	}
	if nodes[2].chainCalls.Load() != 1 || nodes[2].logCalls.Load() != 1 {
		t.Fatalf("backup[2] expected 1 chainId + 1 getLogs, got (%d, %d)", nodes[2].chainCalls.Load(), nodes[2].logCalls.Load())
	}
	for i := 3; i < 8; i++ {
		if nodes[i].calls.Load() != 0 {
			t.Fatalf("unused backup[%d] received %d calls", i, nodes[i].calls.Load())
		}
	}

	// 4. CallBatch on a wrong-chain-only enforced snapshot is also blocked before sending batch.
	wrongOnly := verified.WithEndpoints(urls[1])
	if _, err := wrongOnly.CallBatch(t.Context(), []BatchRequest{
		{Method: "eth_blockNumber"},
		{Method: "eth_gasPrice"},
	}); err == nil {
		t.Fatal("CallBatch must reject wrong-chain endpoint under enforcedChainID")
	}
	if nodes[1].headCalls.Load() != 0 || nodes[1].gasCalls.Load() != 0 {
		t.Fatalf("SECURITY VIOLATION: CallBatch reached wrong-chain endpoint: head=%d gas=%d",
			nodes[1].headCalls.Load(), nodes[1].gasCalls.Load())
	}
}

// Proves GasPrice on an 8-RPC pool uses 1 call for normal quotes and caps
// outlier corroboration at 3 calls (never blasting all 8 endpoints).
func TestGasPriceSingleCallOnNormalQuoteAndBoundedCorroborationOnOutlier(t *testing.T) {
	ctx := t.Context()

	t.Run("normal primary uses 1 call across 8 RPCs", func(t *testing.T) {
		nodes := make([]*quotaNode, 8)
		urls := make([]string, 8)
		for i := range nodes {
			nodes[i] = newQuotaNode(t, "0x1", 100, 90, hexutil.EncodeBig(big.NewInt(int64(15+i)*weiPerGwei)), 0)
			urls[i] = nodes[i].srv.URL
		}
		pool := NewPoolWithHTTPClient(strings.Join(urls, ","), nodes[0].srv.Client()).WithChainID(1)
		price, err := pool.GasPrice(ctx)
		if err != nil {
			t.Fatalf("GasPrice: %v", err)
		}
		if want := big.NewInt(15 * weiPerGwei); price.Cmp(want) != 0 {
			t.Fatalf("price = %s, want %s", price, want)
		}
		if nodes[0].gasCalls.Load() != 1 {
			t.Fatalf("primary gasCalls = %d, want 1", nodes[0].gasCalls.Load())
		}
		for i := 1; i < 8; i++ {
			if nodes[i].gasCalls.Load() != 0 {
				t.Fatalf("backup[%d] was billed %d eth_gasPrice calls on normal primary quote", i, nodes[i].gasCalls.Load())
			}
		}
	})

	t.Run("outlier primary corroborates max 3 endpoints across 8 RPCs", func(t *testing.T) {
		nodes := make([]*quotaNode, 8)
		urls := make([]string, 8)
		for i := range nodes {
			gp := big.NewInt(25 * weiPerGwei)
			if i == 0 {
				gp = big.NewInt(5000 * weiPerGwei) // extreme rogue outlier
			} else if i == 1 {
				gp = big.NewInt(20 * weiPerGwei)
			}
			nodes[i] = newQuotaNode(t, "0x1", 100, 90, hexutil.EncodeBig(gp), 0)
			urls[i] = nodes[i].srv.URL
		}
		pool := NewPoolWithHTTPClient(strings.Join(urls, ","), nodes[0].srv.Client()).WithChainID(1)
		price, err := pool.GasPrice(ctx)
		if err != nil {
			t.Fatalf("GasPrice: %v", err)
		}
		if want := big.NewInt(25 * weiPerGwei); price.Cmp(want) != 0 {
			t.Fatalf("outlier median = %s, want %s", price, want)
		}
		total := int64(0)
		for i, n := range nodes {
			total += n.gasCalls.Load()
			if i >= 3 && n.gasCalls.Load() != 0 {
				t.Fatalf("backup[%d] beyond corroboration cap was hit %d times", i, n.gasCalls.Load())
			}
		}
		if total != 3 {
			t.Fatalf("total outlier corroboration calls = %d, want 3 (not 8)", total)
		}
	})

	t.Run("sub-floor primary corroborates against peers instead of underpricing", func(t *testing.T) {
		nodes := make([]*quotaNode, 5)
		urls := make([]string, 5)
		for i := range nodes {
			gp := big.NewInt(3 * weiPerGwei)
			if i == 0 {
				gp = big.NewInt(1) // 1 wei BSC incident shape
			}
			nodes[i] = newQuotaNode(t, "0x38", 100, 90, hexutil.EncodeBig(gp), 0)
			urls[i] = nodes[i].srv.URL
		}
		pool := NewPoolWithHTTPClient(strings.Join(urls, ","), nodes[0].srv.Client()).WithChainID(56)
		price, err := pool.GasPrice(ctx)
		if err != nil {
			t.Fatalf("GasPrice: %v", err)
		}
		if want := big.NewInt(3 * weiPerGwei); price.Cmp(want) != 0 {
			t.Fatalf("sub-floor median = %s, want %s", price, want)
		}
		for i := 3; i < 5; i++ {
			if nodes[i].gasCalls.Load() != 0 {
				t.Fatalf("backup[%d] beyond corroboration cap was hit", i)
			}
		}
	})
}

func TestOrderedEndpointsNeverRoundRobinsEqualSpeedPeers(t *testing.T) {
	urls := make([]string, 8)
	for i := range urls {
		urls[i] = fmt.Sprintf("https://rpc-%d.example.test", i)
	}
	pool := NewPoolWithHTTPClient(strings.Join(urls, ","), http.DefaultClient)
	for i := 0; i < 20; i++ {
		ordered, err := pool.OrderedEndpoints()
		if err != nil {
			t.Fatal(err)
		}
		if ordered[0] != urls[0] {
			t.Fatalf("call %d rotated primary to %s, want deterministic %s", i, ordered[0], urls[0])
		}
	}
}
