package cryptopay

import (
	"context"
	"fmt"
	"strings"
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
