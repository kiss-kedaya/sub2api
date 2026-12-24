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
			switch i {
			case 0:
				gp = big.NewInt(5000 * weiPerGwei) // extreme rogue outlier
			case 1:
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

// Major #1a: wrong-chain mismatch wraps a CategoryAuthConfig *Failure so the
// endpoint enters 5m hard cooldown, is excluded from eligible() /
// hasAtLeastTwoHealthy() / raceHedgedPair(), and never steals traffic when the
// healthy primary enters a brief transient cooldown.
func TestWrongChainEndpointEntersAuthHardCooldownAndExcludedFromHealthyChecks(t *testing.T) {
	clock := useFakeClock(t)
	good := newQuotaNode(t, "0x38", 5000, 4990, "0x3b9aca00", 0)
	wrong := newQuotaNode(t, "0x1", 5000, 4990, "0x3b9aca00", 0)
	urls := []string{good.srv.URL, wrong.srv.URL}
	pool := NewPoolWithHTTPClient(strings.Join(urls, ","), good.srv.Client())

	verified, err := pool.ForChain(t.Context(), 56)
	if err != nil {
		t.Fatalf("ForChain: %v", err)
	}
	// Trigger lazy verification on wrong-chain backup via direct call.
	wrongErr := verified.ensureEndpointChainVerified(t.Context(), wrong.srv.URL, 0)
	if wrongErr == nil || !strings.Contains(wrongErr.Error(), "chain mismatch") {
		t.Fatalf("expected chain mismatch error, got %v", wrongErr)
	}
	if got := CategoryOf(wrongErr); got != CategoryAuthConfig {
		t.Fatalf("CategoryOf(wrongErr) = %s, want %s", got, CategoryAuthConfig)
	}
	health := pool.healthTracker()
	if !health.isHardCoolingAt(wrong.srv.URL, clock.Now()) {
		t.Fatal("wrong-chain endpoint must enter hard cooldown")
	}
	if health.hasAtLeastTwoHealthy(urls) {
		t.Fatal("hasAtLeastTwoHealthy must exclude wrong-chain endpoint")
	}
	// When good enters short transient 503 cooldown, eligible() must return ONLY
	// good (nonHard) and never resurrect the wrong-chain node!
	health.fail(good.srv.URL, &Failure{Kind: "http", HTTPStatus: http.StatusServiceUnavailable, Host: "good"})
	elig := health.eligible(urls)
	if len(elig) != 1 || elig[0] != good.srv.URL {
		t.Fatalf("eligible with transient primary + wrong-chain backup = %v, want [%s]", elig, good.srv.URL)
	}
	// Within 5m authEndpointCooldown, wrong-chain stays hard-cooling and cached.
	clock.Advance(4 * time.Minute)
	if !health.isHardCoolingAt(wrong.srv.URL, clock.Now()) {
		t.Fatal("wrong-chain endpoint must remain hard-cooling for 5m")
	}
	if _, ok := pool.CachedChainProof("bsc", wrong.srv.URL, clock.Now()); !ok {
		t.Fatal("wrong-chain proof failure must remain cached for authEndpointCooldown (5m)")
	}
}

// Major #1b: when every endpoint is in hard cooldown (401/402), ForChain must
// strictly obey hardCooldownProbeInterval (2m) with 0 HTTP calls instead of
// bypassing eligible() and re-blasting all 401/402 nodes every 10s.
func TestForChainRespectsHardCooldownWithoutFanOut(t *testing.T) {
	clock := useFakeClock(t)
	nodes := make([]*quotaNode, 4)
	urls := make([]string, 4)
	for i := range nodes {
		nodes[i] = newQuotaNode(t, "0x1", 100, 90, "0x3b9aca00", 0)
		nodes[i].failStatus.Store(http.StatusUnauthorized)
		urls[i] = nodes[i].srv.URL
	}
	pool := NewPoolWithHTTPClient(strings.Join(urls, ","), nodes[0].srv.Client())

	// 1. Initial cold ForChain probes each 401 node once and places all 4 into 5m hard cooldown.
	if _, err := pool.ForChain(t.Context(), 1); err == nil {
		t.Fatal("expected all-401 ForChain to fail")
	}
	for i, n := range nodes {
		if n.calls.Load() != 1 {
			t.Fatalf("initial cold probe calls[%d] = %d, want 1", i, n.calls.Load())
		}
	}

	// 2. Past 10s defaultChainProofFailTTL, still inside 2m hardCooldownProbeInterval:
	//    ForChain MUST make 0 HTTP calls!
	clock.Advance(30 * time.Second)
	for attempt := 0; attempt < 5; attempt++ {
		if _, err := pool.ForChain(t.Context(), 1); err == nil {
			t.Fatal("expected hard-cooling ForChain to fail closed")
		}
	}
	for i, n := range nodes {
		if n.calls.Load() != 1 {
			t.Fatalf("hard-cooling node[%d] was re-probed before 2m interval: calls=%d", i, n.calls.Load())
		}
	}

	// 3. Past 2m hardCooldownProbeInterval: at most 1 earliest-expiring probe, NOT all 4!
	clock.Advance(hardCooldownProbeInterval)
	if _, err := pool.ForChain(t.Context(), 1); err == nil {
		t.Fatal("expected still-401 ForChain to fail")
	}
	totalAfter2m := int64(0)
	for _, n := range nodes {
		totalAfter2m += n.calls.Load()
	}
	if totalAfter2m != 5 {
		t.Fatalf("total calls after 2m recovery probe = %d, want 5 (4 initial + 1 probe, no 4x fan-out)", totalAfter2m)
	}
}

// Major #1c: eth_chainId succeeding in probeEndpointChainID must ONLY seed
// latency and NEVER call health.succeed() to wipe an active 15m quota cooldown.
func TestForChainProbeDoesNotClearQuotaCooldown(t *testing.T) {
	clock := useFakeClock(t)
	node := newQuotaNode(t, "0x1", 100, 90, "0x3b9aca00", 0)
	pool := NewPoolWithHTTPClient(node.srv.URL, node.srv.Client())
	health := pool.healthTracker()

	health.fail(node.srv.URL, &Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Quota: true, Host: "ep0"})
	health.mu.Lock()
	beforeUntil := health.states[node.srv.URL].until
	beforeFailures := health.states[node.srv.URL].failures
	health.mu.Unlock()
	if beforeFailures != 1 || !health.isHardCoolingAt(node.srv.URL, clock.Now()) {
		t.Fatalf("expected active quota hard cooldown before probe: failures=%d", beforeFailures)
	}

	// eth_chainId succeeds while real RPC methods remain quota-exhausted.
	if err := pool.probeEndpointChainID(t.Context(), node.srv.URL, "ethereum", 1, 0); err != nil {
		t.Fatalf("probeEndpointChainID failed: %v", err)
	}
	health.mu.Lock()
	after := health.states[node.srv.URL]
	afterUntil := after.until
	afterFailures := after.failures
	afterHard := after.hardCooldown
	health.mu.Unlock()
	if !afterHard || afterFailures != beforeFailures || !afterUntil.Equal(beforeUntil) {
		t.Fatalf("eth_chainId cleared quota cooldown: hard=%t failures=%d->%d until=%v->%v",
			afterHard, beforeFailures, afterFailures, beforeUntil, afterUntil)
	}
}

// Major #2a: a persistently lagging primary in MaxBlockNumber must escalate its
// failure streak and exponential backoff (3s -> 6s -> 12s) instead of resetting
// failures=0 via an early health.succeed() call.
func TestMaxBlockNumberPersistentLagEscalatesBackoff(t *testing.T) {
	clock := useFakeClock(t)
	lagging := newQuotaNode(t, "0x1", 900, 880, "0x3b9aca00", 0)
	fresh := newQuotaNode(t, "0x1", 1000, 980, "0x3b9aca00", 0)
	pool := NewPoolWithHTTPClient(lagging.srv.URL+","+fresh.srv.URL, lagging.srv.Client())
	health := pool.healthTracker()

	// Seed lagging as faster so it becomes ordered[0] whenever its cooldown expires,
	// and establish pool high-water mark = 1000 from fresh.
	pool.SeedEndpointLatency(lagging.srv.URL, 5*time.Millisecond)
	pool.SeedEndpointLatency(fresh.srv.URL, 25*time.Millisecond)
	health.observeHeadAndCheckLag(fresh.srv.URL, 1000)

	wantDelays := []time.Duration{
		transientEndpointCooldown,
		2 * transientEndpointCooldown,
		4 * transientEndpointCooldown,
	}
	for round, wantDelay := range wantDelays {
		head, err := pool.MaxBlockNumber(t.Context())
		if err != nil || head != 1000 {
			t.Fatalf("round %d: head=(%d, %v), want 1000", round, head, err)
		}
		health.mu.Lock()
		st := health.states[lagging.srv.URL]
		gotFailures := st.failures
		gotDelay := st.until.Sub(clock.Now())
		health.mu.Unlock()
		if gotFailures != round+1 {
			t.Fatalf("round %d: lagging failures = %d, want %d (must not reset to 0)", round, gotFailures, round+1)
		}
		if gotDelay != wantDelay {
			t.Fatalf("round %d: lagging cooldown = %v, want %v", round, gotDelay, wantDelay)
		}
		clock.Advance(wantDelay + time.Second)
	}
}

// Major #2b: when both ordered[0] and ordered[1] return 0 or lag behind
// bestHead, MaxBlockNumber continues corroboration to ordered[2], returns the
// caught-up height, cools BOTH lagging nodes, and leaves ordered[3] untouched.
func TestMaxBlockNumberContinuesCorroborationPastSecondLaggingPeer(t *testing.T) {
	useFakeClock(t)
	n0 := newQuotaNode(t, "0x1", 0, 0, "0x3b9aca00", 0)
	n1 := newQuotaNode(t, "0x1", 900, 0, "0x3b9aca00", 0)
	n2 := newQuotaNode(t, "0x1", 1050, 0, "0x3b9aca00", 0)
	n3 := newQuotaNode(t, "0x1", 1050, 0, "0x3b9aca00", 0)
	urls := []string{n0.srv.URL, n1.srv.URL, n2.srv.URL, n3.srv.URL}
	pool := NewPoolWithHTTPClient(strings.Join(urls, ","), n0.srv.Client())
	pool.healthTracker().observeHeadAndCheckLag(n2.srv.URL, 1050)

	head, err := pool.MaxBlockNumber(t.Context())
	if err != nil || head != 1050 {
		t.Fatalf("MaxBlockNumber = (%d, %v), want 1050", head, err)
	}
	if n0.headCalls.Load() != 1 || n1.headCalls.Load() != 1 || n2.headCalls.Load() != 1 {
		t.Fatalf("expected sequential corroboration 1/1/1, got %d/%d/%d",
			n0.headCalls.Load(), n1.headCalls.Load(), n2.headCalls.Load())
	}
	if n3.headCalls.Load() != 0 {
		t.Fatalf("unused backup[3] was hit %d times", n3.headCalls.Load())
	}
	elig := pool.healthTracker().eligible(urls)
	for _, ep := range elig {
		if ep == n0.srv.URL || ep == n1.srv.URL {
			t.Fatalf("lagging/zero endpoint %s should be cooling after corroboration; eligible=%v", ep, elig)
		}
	}
}

// Major #2c: on a chain where all 8 RPCs return JSON null for a finality tag,
// MaxBlockTagHeight marks all 8 unsupported on the first check and then returns
// (0, false, nil) with ZERO RPC calls until tagUnsupportedTTL expires.
func TestMaxBlockTagHeightAllUnsupportedShortCircuitsWithZeroCalls(t *testing.T) {
	clock := useFakeClock(t)
	nodes := make([]*quotaNode, 8)
	urls := make([]string, 8)
	for i := range nodes {
		nodes[i] = newQuotaNode(t, "0x38", 1000, 0, "0x3b9aca00", 0)
		nodes[i].tagNull.Store(true)
		urls[i] = nodes[i].srv.URL
	}
	pool := NewPoolWithHTTPClient(strings.Join(urls, ","), nodes[0].srv.Client())

	// 1. Initial check discovers all 8 return null and remembers them.
	h, ok, err := pool.MaxBlockTagHeight(t.Context(), "finalized")
	if err != nil || ok || h != 0 {
		t.Fatalf("initial all-null tag = (%d, %t, %v), want (0, false, nil)", h, ok, err)
	}
	for i, n := range nodes {
		if n.tagCalls.Load() != 1 {
			t.Fatalf("initial probe tagCalls[%d] = %d, want 1", i, n.tagCalls.Load())
		}
	}

	// 2. Subsequent checks within tagUnsupportedTTL cost ZERO RPC calls (no 8x fan-out)!
	for round := 0; round < 10; round++ {
		clock.Advance(30 * time.Second)
		h, ok, err = pool.MaxBlockTagHeight(t.Context(), "finalized")
		if err != nil || ok || h != 0 {
			t.Fatalf("cached all-null round %d = (%d, %t, %v), want (0, false, nil)", round, h, ok, err)
		}
	}
	for i, n := range nodes {
		if n.tagCalls.Load() != 1 {
			t.Fatalf("node[%d] was re-probed during tagUnsupportedTTL: tagCalls=%d", i, n.tagCalls.Load())
		}
	}

	// 3. After tagUnsupportedTTL expires, probes resume cleanly.
	clock.Advance(tagUnsupportedTTL)
	nodes[0].tagNull.Store(false)
	nodes[0].tagHeight.Store(990)
	h, ok, err = pool.MaxBlockTagHeight(t.Context(), "finalized")
	if err != nil || !ok || h != 990 {
		t.Fatalf("post-TTL recovery = (%d, %t, %v), want (990, true, nil)", h, ok, err)
	}
	if nodes[0].tagCalls.Load() != 2 {
		t.Fatalf("recovered primary tagCalls = %d, want 2", nodes[0].tagCalls.Load())
	}
	for i := 1; i < 8; i++ {
		if nodes[i].tagCalls.Load() != 1 {
			t.Fatalf("recovered primary should stop without fanning out to backup[%d]: tagCalls=%d", i, nodes[i].tagCalls.Load())
		}
	}
}
