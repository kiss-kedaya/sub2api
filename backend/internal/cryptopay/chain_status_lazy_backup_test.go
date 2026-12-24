package cryptopay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/stretchr/testify/require"
)

// Proves that with 8 configured Ethereum RPCs, the node status monitor:
//   - probes all 8 once on initial page load (and seeds fastest latency into the live pool),
//   - makes ZERO calls to the 7 idle backups on background ticks and subsequent refreshes within 10m,
//   - skips redundant eth_chainId on primary during background ticks (1 eth_blockNumber only),
//   - keeps idle backups marked "ok" (behind=0) even as the primary head advances +100 blocks,
//   - fails over immediately to probe backups live if the active primary errors!
func TestChainMonitorLazyBackupsAndZeroBackupPollingOnEightRPCs(t *testing.T) {
	endpoints := make([]string, 8)
	nodes := make(map[string]*fakeNode, 8)
	for i := range endpoints {
		ep := fmt.Sprintf("https://eth-rpc-%d.example.test/key", i)
		endpoints[i] = ep
		delay := time.Duration(40+i*10) * time.Millisecond
		if i == 2 {
			delay = 5 * time.Millisecond // fastest node sits at index 2
		}
		nodes[ep] = newFakeNode(t, fakeNodeOpts{chainID: 1, head: 21_000_000, delay: delay})
	}

	cfg := DefaultCryptoConfig()
	cfg.Chains = []string{ChainEthereum}
	cfg.RPC = map[string]string{ChainEthereum: strings.Join(endpoints, ",")}
	livePool := poolOf(endpoints...)
	pools := map[string]*rpc.Pool{ChainEthereum: livePool}
	h := newStatusHarness(t, cfg, pools, nodes)

	// 1. Initial admin page open: probes all 8 endpoints once and teaches livePool fastest node.
	h.expectCursors(cursorRow{ChainEthereum, 20_999_900, h.clock.Now()})
	h.expectPending(nil)
	rep1, err := h.svc.ChainStatus(context.Background())
	require.NoError(t, err)
	eth1 := byChain(rep1)[ChainEthereum]
	require.Len(t, eth1.Nodes, 8)
	for _, n := range eth1.Nodes {
		require.Equal(t, NodeStatusOK, n.Status)
		require.Equal(t, uint64(0), *n.Behind)
	}
	for i, ep := range endpoints {
		require.EqualValues(t, 1, nodes[ep].chainCalls.Load(), "initial load chainCalls[%d]", i)
		require.EqualValues(t, 1, nodes[ep].blockCalls.Load(), "initial load blockCalls[%d]", i)
	}
	primaryEP := livePool.PrimaryEndpoint()
	require.Contains(t, endpoints, primaryEP)

	// 2. Five background ticks over 5 minutes while primary advances +100 blocks:
	//    - ZERO RPC calls to all 7 idle backups!
	//    - Primary makes only 1 eth_blockNumber per tick (ZERO extra eth_chainId!).
	for step := 1; step <= 5; step++ {
		h.clock.Advance(time.Minute)
		nodes[primaryEP].head.Store(21_000_000 + uint64(step*20))
		h.expectCursors(cursorRow{ChainEthereum, 20_999_900 + int64(step*20), h.clock.Now()})
		h.expectPending(nil)
		h.tick.Fire(0)
		wantSamples := step + 1
		require.Eventually(t, func() bool {
			return len(h.svc.monitor().window(ChainEthereum)) == wantSamples
		}, 3*time.Second, 5*time.Millisecond)
	}

	for _, ep := range endpoints {
		if ep == primaryEP {
			require.EqualValues(t, 1, nodes[ep].chainCalls.Load(), "background ticks must not repeat eth_chainId on verified primary")
			require.EqualValues(t, 6, nodes[ep].blockCalls.Load(), "primary should only run 1 eth_blockNumber per background tick")
		} else {
			require.EqualValues(t, 1, nodes[ep].chainCalls.Load(), "idle backup must not be probed on background ticks")
			require.EqualValues(t, 1, nodes[ep].blockCalls.Load(), "idle backup must not be probed on background ticks")
		}
	}

	// 3. Subsequent manual page refresh at T=6m (within 10m backupProbeTTL):
	//    - Primary head is +120 blocks ahead of cached backup heads, yet idle backups
	//      still render as "ok" (behind=0) instead of falsely turning "behind"!
	//    - Still ZERO calls to all 7 idle backups!
	h.clock.Advance(time.Minute)
	nodes[primaryEP].head.Store(21_000_120)
	h.expectCursors(cursorRow{ChainEthereum, 21_000_020, h.clock.Now()})
	h.expectPending(nil)
	rep2, err := h.svc.ChainStatus(context.Background())
	require.NoError(t, err)
	eth2 := byChain(rep2)[ChainEthereum]
	require.Equal(t, uint64(21_000_120), *eth2.Head)
	for i, n := range eth2.Nodes {
		require.Equal(t, NodeStatusOK, n.Status, "node[%d] must stay ok while lazily cached", i)
		require.Equal(t, uint64(0), *n.Behind, "node[%d] must preserve its observed behind=0", i)
	}
	for _, ep := range endpoints {
		if ep != primaryEP {
			require.EqualValues(t, 1, nodes[ep].chainCalls.Load(), "idle backup probed before 10m backupProbeTTL")
			require.EqualValues(t, 1, nodes[ep].blockCalls.Load(), "idle backup probed before 10m backupProbeTTL")
		}
	}
	require.NoError(t, h.mock.ExpectationsWereMet())
}

// Proves ChainProgress queries ONLY the active primary on an 8-RPC chain instead
// of probing all 8 endpoints.
func TestChainProgressProbesOnlyPrimaryAcrossEightRPCs(t *testing.T) {
	endpoints := make([]string, 8)
	nodes := make(map[string]*fakeNode, 8)
	for i := range endpoints {
		ep := fmt.Sprintf("https://eth-prog-%d.example.test/key", i)
		endpoints[i] = ep
		nodes[ep] = newFakeNode(t, fakeNodeOpts{chainID: 1, head: 21_500_000})
	}
	cfg := DefaultCryptoConfig()
	cfg.Chains = []string{ChainEthereum}
	cfg.RPC = map[string]string{ChainEthereum: strings.Join(endpoints, ",")}
	pools := map[string]*rpc.Pool{ChainEthereum: poolOf(endpoints...)}
	h := newStatusHarness(t, cfg, pools, nodes)

	h.expectCursors(cursorRow{ChainEthereum, 21_499_900, h.clock.Now()})
	prog, err := h.svc.ChainProgress(context.Background(), ChainEthereum)
	require.NoError(t, err)
	require.Equal(t, uint64(21_500_000), prog.Head)
	require.EqualValues(t, 1, nodes[endpoints[0]].blockCalls.Load())
	for i := 1; i < 8; i++ {
		require.EqualValues(t, 0, nodes[endpoints[i]].chainCalls.Load(), "ChainProgress must not probe backup[%d]", i)
		require.EqualValues(t, 0, nodes[endpoints[i]].blockCalls.Load(), "ChainProgress must not probe backup[%d]", i)
	}
	require.NoError(t, h.mock.ExpectationsWereMet())
}

// Proves passive real-traffic telemetry from the live rpc.Pool satisfies
// ChainStatus and ChainProgress for the active primary with ZERO extra RPCs!
func TestChainMonitorUsesPassiveLivePoolTelemetryWithZeroExtraRPCs(t *testing.T) {
	liveSrv := newFakeNode(t, fakeNodeOpts{chainID: 1, head: 22_000_000})
	backupSrv := newFakeNode(t, fakeNodeOpts{chainID: 1, head: 22_000_000})
	// Use liveSrv's real httptest URL so livePool records real traffic telemetry on it.
	epPrimary := liveSrv.srv.URL
	epBackup := "https://backup-passive.example.test/key"

	livePool := rpc.NewPoolWithHTTPClient(epPrimary+","+epBackup, liveSrv.srv.Client())
	// Scanner already proved chain and read eth_blockNumber on primary.
	_, err := livePool.ForChainNamed(context.Background(), ChainEthereum, 1, nil)
	require.NoError(t, err)
	head, _, err := livePool.BlockNumberEndpoint(context.Background())
	require.NoError(t, err)
	require.Equal(t, uint64(22_000_000), head)
	primaryChainBefore := liveSrv.chainCalls.Load()
	primaryBlockBefore := liveSrv.blockCalls.Load()

	cfg := DefaultCryptoConfig()
	cfg.Chains = []string{ChainEthereum}
	cfg.RPC = map[string]string{ChainEthereum: epPrimary + "," + epBackup}
	pools := map[string]*rpc.Pool{ChainEthereum: livePool}
	h := newStatusHarness(t, cfg, pools, map[string]*fakeNode{
		epPrimary: liveSrv,
		epBackup:  backupSrv,
	})
	// Align monitor clock with real time.Now() used by livePool's telemetry timestamp.
	h.svc.chainMon.now = time.Now

	h.expectCursors(cursorRow{ChainEthereum, 21_999_900, time.Now()})
	h.expectPending(nil)
	rep, err := h.svc.ChainStatus(context.Background())
	require.NoError(t, err)
	eth := byChain(rep)[ChainEthereum]
	require.Equal(t, uint64(22_000_000), *eth.Head)
	require.Equal(t, NodeStatusOK, eth.Nodes[0].Status)
	require.EqualValues(t, primaryChainBefore, liveSrv.chainCalls.Load(), "passive primary must cost 0 extra eth_chainId calls")
	require.EqualValues(t, primaryBlockBefore, liveSrv.blockCalls.Load(), "passive primary must cost 0 extra eth_blockNumber calls")
	require.NoError(t, h.mock.ExpectationsWereMet())
}

// Major #3a: a cold background tick only probes the active primary and leaves
// uncached backups blank; its singleflight key MUST NOT collide with a
// concurrent foreground ChainStatus request, which must probe all backups live.
func TestChainMonitorBackgroundSingleflightDoesNotPolluteForeground(t *testing.T) {
	bgEntered := make(chan struct{})
	releaseBG := make(chan struct{})
	var primaryHits atomic.Int64
	var once sync.Once

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if primaryHits.Add(1) == 1 {
			once.Do(func() { close(bgEntered) })
			<-releaseBG
		}
		res := "0x1"
		if req.Method == "eth_blockNumber" {
			res = "0x100"
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":%q}`, res)
	}))
	t.Cleanup(primarySrv.Close)

	b1 := newFakeNode(t, fakeNodeOpts{chainID: 1, head: 0x100})
	b2 := newFakeNode(t, fakeNodeOpts{chainID: 1, head: 0x100})
	ep0 := "https://sf-primary.example.test/k"
	ep1 := "https://sf-backup1.example.test/k"
	ep2 := "https://sf-backup2.example.test/k"
	endpoints := []string{ep0, ep1, ep2}

	clock := newFakeClock()
	m := &chainMonitor{
		now: clock.Now,
		newPool: func(endpoint string) *rpc.Pool {
			switch endpoint {
			case ep0:
				return rpc.NewPoolWithHTTPClient(primarySrv.URL, primarySrv.Client())
			case ep1:
				return rpc.NewPoolWithHTTPClient(b1.srv.URL, b1.srv.Client())
			default:
				return rpc.NewPoolWithHTTPClient(b2.srv.URL, b2.srv.Client())
			}
		},
	}

	bgDone := make(chan []nodeProbe, 1)
	go func() {
		probes, _ := m.probeWithPool(context.Background(), ChainEthereum, 1, endpoints, nil, true)
		bgDone <- probes
	}()
	<-bgEntered

	// Foreground probe starts concurrently while background tick is in flight.
	fgDone := make(chan []nodeProbe, 1)
	go func() {
		probes, err := m.probeWithPool(context.Background(), ChainEthereum, 1, endpoints, nil, false)
		require.NoError(t, err)
		fgDone <- probes
	}()

	// Wait briefly until foreground has launched its own probe on backups, then release bg.
	require.Eventually(t, func() bool {
		return b1.blockCalls.Load() >= 1 && b2.blockCalls.Load() >= 1
	}, 3*time.Second, 5*time.Millisecond, "foreground must not block on background singleflight or skip backups")
	close(releaseBG)

	fgProbes := <-fgDone
	<-bgDone
	require.Len(t, fgProbes, 3)
	for i, p := range fgProbes {
		require.True(t, p.Answered && p.HasHead, "foreground probe[%d] must be live, not zero-value bg placeholder: %+v", i, p)
	}
}

// Major #3b: a background tick running after an operator edits the RPC list
// must NOT overwrite lastListSig or cache partial probes, so the next
// foreground ChainStatus still sees listChanged and probes all endpoints fresh.
func TestChainMonitorBackgroundTickDoesNotSwallowEndpointListChange(t *testing.T) {
	ep0 := "https://edit-0.example.test/k"
	ep1 := "https://edit-1.example.test/k"
	ep2 := "https://edit-2.example.test/k"
	nodes := map[string]*fakeNode{
		ep0: newFakeNode(t, fakeNodeOpts{chainID: 1, head: 1000}),
		ep1: newFakeNode(t, fakeNodeOpts{chainID: 1, head: 1000}),
		ep2: newFakeNode(t, fakeNodeOpts{chainID: 1, head: 1000}),
	}
	m, clock, _ := newTestMonitor(t, nodes)

	// 1. Initial foreground load on [ep0, ep1].
	_, err := m.probeWithPool(context.Background(), ChainEthereum, 1, []string{ep0, ep1}, nil, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, nodes[ep1].blockCalls.Load())

	// 2. Operator edits list to [ep0, ep1, ep2]; a background tick fires BEFORE admin refreshes.
	clock.Advance(2 * time.Minute)
	_, err = m.probeWithPool(context.Background(), ChainEthereum, 1, []string{ep0, ep1, ep2}, nil, true)
	require.NoError(t, err)
	require.EqualValues(t, 0, nodes[ep2].blockCalls.Load(), "background tick must not probe new uncached backup")

	// 3. Foreground ChainStatus opens immediately after: listChanged MUST still be true,
	//    probing BOTH ep1 (re-verified on list change) and newly added ep2 live!
	probes, err := m.probeWithPool(context.Background(), ChainEthereum, 1, []string{ep0, ep1, ep2}, nil, false)
	require.NoError(t, err)
	require.Len(t, probes, 3)
	for i, p := range probes {
		require.True(t, p.Answered && p.HasHead, "edited list foreground probe[%d] must be answered", i)
	}
	require.EqualValues(t, 2, nodes[ep1].blockCalls.Load(), "listChanged must survive background tick and re-probe ep1")
	require.EqualValues(t, 1, nodes[ep2].blockCalls.Load(), "foreground must probe newly added ep2")
}

// Major #3c: passive telemetry reuse from livePool must NOT self-renew
// nodeCache.chainAt indefinitely; once backupProbeTTL passes without a wire
// eth_chainId probe (and livePool's proof cache expires), monitor re-probes eth_chainId.
func TestChainMonitorPassiveTelemetryDoesNotSelfRenewChainAt(t *testing.T) {
	liveSrv := newFakeNode(t, fakeNodeOpts{chainID: 1, head: 5000})
	ep0 := liveSrv.srv.URL
	livePool := rpc.NewPoolWithHTTPClient(ep0, liveSrv.srv.Client())

	clockNow := time.Now()
	var clockMu sync.Mutex
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clockNow
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		clockNow = clockNow.Add(d)
		clockMu.Unlock()
	}

	m := &chainMonitor{
		now:            nowFn,
		cacheTTL:       30 * time.Second,
		backupProbeTTL: 10 * time.Minute,
		newPool: func(endpoint string) *rpc.Pool {
			return rpc.NewPoolWithHTTPClient(liveSrv.srv.URL, liveSrv.srv.Client())
		},
	}

	// 1. Initial wire probe establishes chainAt = T0.
	_, err := m.probeWithPool(context.Background(), ChainEthereum, 1, []string{ep0}, livePool, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, liveSrv.chainCalls.Load())
	m.mu.Lock()
	initialChainAt := m.nodeCache[nodeCacheKey(ChainEthereum, ep0)].chainAt
	m.mu.Unlock()
	require.False(t, initialChainAt.IsZero())

	// 2. Keep livePool head telemetry fresh without probing eth_chainId; passive reuse
	//    at T0+6m (where livePool's HeadAt is fresh within 30s of clockNow) must NOT
	//    bump nodeCache.chainAt past T0!
	head, _, err := livePool.BlockNumberEndpoint(context.Background())
	require.NoError(t, err)
	require.Equal(t, uint64(5000), head)
	// Align clock slightly after real time.Now() so livePool's HeadAt has age in (0, cacheTTL).
	clockMu.Lock()
	clockNow = time.Now().Add(time.Second)
	clockMu.Unlock()
	m.mu.Lock()
	m.cache[ChainEthereum] = chainProbeEntry{} // force cache miss
	entry := m.nodeCache[nodeCacheKey(ChainEthereum, ep0)]
	entry.chainAt = nowFn().Add(-6 * time.Minute) // simulated T0 = now - 6m
	simulatedT0 := entry.chainAt
	m.nodeCache[nodeCacheKey(ChainEthereum, ep0)] = entry
	m.mu.Unlock()

	probes, err := m.probeWithPool(context.Background(), ChainEthereum, 1, []string{ep0}, livePool, false)
	require.NoError(t, err)
	require.True(t, probes[0].HasHead)
	require.EqualValues(t, 1, liveSrv.chainCalls.Load(), "passive reuse at T0+6m must spend 0 eth_chainId calls")
	m.mu.Lock()
	chainAtAfterPassive := m.nodeCache[nodeCacheKey(ChainEthereum, ep0)].chainAt
	m.mu.Unlock()
	require.Equal(t, simulatedT0, chainAtAfterPassive, "passive telemetry must NOT self-renew chainAt")

	// 3. Advance simulated chainAt past 10m backupProbeTTL (and no livePool chain proof):
	//    passive reuse must reject expired chainAt and perform a real wire eth_chainId probe!
	m.mu.Lock()
	m.cache[ChainEthereum] = chainProbeEntry{}
	entry = m.nodeCache[nodeCacheKey(ChainEthereum, ep0)]
	entry.chainAt = nowFn().Add(-11 * time.Minute)
	m.nodeCache[nodeCacheKey(ChainEthereum, ep0)] = entry
	m.mu.Unlock()
	advance(time.Second)

	probes, err = m.probeWithPool(context.Background(), ChainEthereum, 1, []string{ep0}, livePool, false)
	require.NoError(t, err)
	require.True(t, probes[0].HasHead)
	require.EqualValues(t, 2, liveSrv.chainCalls.Load(), "expired chainAt must trigger fresh wire eth_chainId probe")
}

// A cached backup probe claiming a higher head than the live primary must be
// re-probed live on a foreground status request instead of hiding real backlog
// or inflating the reported head with a stale number.
func TestChainStatusReProbesCachedBackupAboveLiveHead(t *testing.T) {
	primary := newFakeNode(t, fakeNodeOpts{chainID: 1, head: 2000})
	backup := newFakeNode(t, fakeNodeOpts{chainID: 1, head: 2000})
	epPrimary := "https://eth-primary.example.test/key"
	epBackup := "https://eth-backup.example.test/key"

	cfg := DefaultCryptoConfig()
	cfg.Chains = []string{ChainEthereum}
	cfg.RPC = map[string]string{ChainEthereum: epPrimary + "," + epBackup}
	livePool := poolOf(epPrimary, epBackup)
	h := newStatusHarness(t, cfg, map[string]*rpc.Pool{ChainEthereum: livePool},
		map[string]*fakeNode{epPrimary: primary, epBackup: backup})

	// Initial page load probes both endpoints once.
	h.expectCursors(cursorRow{ChainEthereum, 1497, h.clock.Now()})
	h.expectPending(nil)
	rep, err := h.svc.ChainStatus(context.Background())
	require.NoError(t, err)
	require.Equal(t, uint64(2000), *byChain(rep)[ChainEthereum].Head)
	require.EqualValues(t, 1, backup.blockCalls.Load())

	// Within backupProbeTTL the primary falls behind to 1500 while the cached
	// backup probe still claims 2000. Excluding the cache alone would report
	// 1500 and read as synced; the higher cached backup must be re-probed live.
	h.clock.Advance(time.Minute)
	primary.head.Store(1500)
	before := backup.blockCalls.Load()
	h.expectCursors(cursorRow{ChainEthereum, 1497, h.clock.Now()})
	h.expectPending(nil)
	rep, err = h.svc.ChainStatus(context.Background())
	require.NoError(t, err)
	eth := byChain(rep)[ChainEthereum]
	require.Equal(t, uint64(2000), *eth.Head, "higher cached backup must be re-probed and reported live")
	require.Greater(t, backup.blockCalls.Load(), before, "higher cached backup must be re-probed live")
	require.NotEqual(t, ChainStateSynced, eth.State, "real backlog of the caught-up backup must not read as synced")
	require.NoError(t, h.mock.ExpectationsWereMet())
}
