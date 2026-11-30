package cryptopay

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/stretchr/testify/require"
)

func TestScanTuningConfigDefaultsAndLegacyJSONBackcompat(t *testing.T) {
	def := DefaultCryptoConfig()
	require.Equal(t, DefaultScanIntervalSeconds, def.ScanIntervalSeconds)
	require.True(t, def.ObserveHeadOn())
	require.Equal(t, DefaultObserveHeadIntervalSeconds, def.ObserveHeadIntervalSeconds)
	require.Equal(t, DefaultRecentReplayIntervalSeconds, def.RecentReplayIntervalSeconds)
	require.Equal(t, DefaultRecentReplayWindow, def.RecentReplayWindow)
	require.Equal(t, DefaultRecentReplayBatchBlocks, def.RecentReplayBatchBlocks)
	require.Equal(t, DefaultGetLogsAddressBatchSize, def.GetLogsAddressBatchSize)
	require.Equal(t, DefaultCreditedRecheckIntervalSec, def.CreditedRecheckIntervalSeconds)
	require.Equal(t, DefaultProvisionalRecheckIntervalSec, def.ProvisionalRecheckIntervalSeconds)
	require.Equal(t, DefaultCreditedRecheckWindowMinutes, def.CreditedRecheckWindowMinutes)
	require.Equal(t, DefaultIdleGuardIntervalSeconds, def.IdleGuardIntervalSeconds)
	require.Equal(t, DefaultChainProofTTLSeconds, def.ChainProofTTLSeconds)
	require.Equal(t, DefaultNodeStatusTickSeconds, def.NodeStatusTickSeconds)
	require.Equal(t, DefaultNodeStatusCacheTTLSeconds, def.NodeStatusCacheTTLSeconds)

	// Legacy JSON predating Issue #781 unmarshals cleanly and normalizes to safe defaults.
	const legacyJSON = `{"enabled":true,"chains":["bsc","ethereum"],"rpc":{"bsc":"https://bsc.example.test","ethereum":"https://eth.example.test"}}`
	var legacy CryptoConfig
	require.NoError(t, json.Unmarshal([]byte(legacyJSON), &legacy))
	require.Nil(t, legacy.ObserveHeadEnabled)
	require.True(t, legacy.ObserveHeadOn())

	norm, err := NormalizeConfig(legacy)
	require.NoError(t, err)
	require.Equal(t, DefaultScanIntervalSeconds, norm.ScanIntervalSeconds)
	require.True(t, norm.ObserveHeadOn())
	require.Equal(t, DefaultObserveHeadIntervalSeconds, norm.ObserveHeadIntervalSeconds)
	require.Equal(t, DefaultRecentReplayIntervalSeconds, norm.RecentReplayIntervalSeconds)
	require.Equal(t, DefaultRecentReplayWindow, norm.RecentReplayWindow)
	require.Equal(t, DefaultRecentReplayBatchBlocks, norm.RecentReplayBatchBlocks)
	require.Equal(t, DefaultGetLogsAddressBatchSize, norm.GetLogsAddressBatchSize)
	require.Equal(t, DefaultCreditedRecheckIntervalSec, norm.CreditedRecheckIntervalSeconds)
	require.Equal(t, DefaultProvisionalRecheckIntervalSec, norm.ProvisionalRecheckIntervalSeconds)
	require.Equal(t, DefaultCreditedRecheckWindowMinutes, norm.CreditedRecheckWindowMinutes)
	require.Equal(t, DefaultIdleGuardIntervalSeconds, norm.IdleGuardIntervalSeconds)
	require.Equal(t, DefaultChainProofTTLSeconds, norm.ChainProofTTLSeconds)
	require.Equal(t, DefaultNodeStatusTickSeconds, norm.NodeStatusTickSeconds)
	require.Equal(t, DefaultNodeStatusCacheTTLSeconds, norm.NodeStatusCacheTTLSeconds)
	require.NotNil(t, norm.ScanIntervalByChain)
}

func TestScanTuningConfigValidationBounds(t *testing.T) {
	base := func() CryptoConfig {
		cfg := DefaultCryptoConfig()
		cfg.RPC = map[string]string{ChainBSC: "https://bsc.example.test"}
		return cfg
	}

	invalidCases := []struct {
		name   string
		mutate func(*CryptoConfig)
	}{
		{"scan_interval negative", func(c *CryptoConfig) { c.ScanIntervalSeconds = -1 }},
		{"scan_interval above max", func(c *CryptoConfig) { c.ScanIntervalSeconds = maxScanIntervalSeconds + 1 }},
		{"observe_head_interval negative", func(c *CryptoConfig) { c.ObserveHeadIntervalSeconds = -1 }},
		{"observe_head_interval above max", func(c *CryptoConfig) { c.ObserveHeadIntervalSeconds = maxObserveHeadIntervalSeconds + 1 }},
		{"recent_replay_interval negative", func(c *CryptoConfig) { c.RecentReplayIntervalSeconds = -1 }},
		{"recent_replay_interval above max", func(c *CryptoConfig) { c.RecentReplayIntervalSeconds = maxRecentReplayIntervalSeconds + 1 }},
		{"recent_replay_window negative", func(c *CryptoConfig) { c.RecentReplayWindow = -1 }},
		{"recent_replay_window above max", func(c *CryptoConfig) { c.RecentReplayWindow = maxRecentReplayWindow + 1 }},
		{"recent_replay_batch negative", func(c *CryptoConfig) { c.RecentReplayBatchBlocks = -1 }},
		{"recent_replay_batch above max", func(c *CryptoConfig) { c.RecentReplayBatchBlocks = maxRecentReplayBatchBlocks + 1 }},
		{"get_logs_address_batch negative", func(c *CryptoConfig) { c.GetLogsAddressBatchSize = -1 }},
		{"get_logs_address_batch above max", func(c *CryptoConfig) { c.GetLogsAddressBatchSize = maxGetLogsAddressBatchSize + 1 }},
		{"credited_recheck_interval negative", func(c *CryptoConfig) { c.CreditedRecheckIntervalSeconds = -1 }},
		{"credited_recheck_interval above max", func(c *CryptoConfig) { c.CreditedRecheckIntervalSeconds = maxCreditedRecheckIntervalSec + 1 }},
		{"provisional_recheck_interval negative", func(c *CryptoConfig) { c.ProvisionalRecheckIntervalSeconds = -1 }},
		{"provisional_recheck_interval above max", func(c *CryptoConfig) { c.ProvisionalRecheckIntervalSeconds = maxProvisionalRecheckIntervalSec + 1 }},
		{"credited_recheck_window negative", func(c *CryptoConfig) { c.CreditedRecheckWindowMinutes = -1 }},
		{"credited_recheck_window above max", func(c *CryptoConfig) { c.CreditedRecheckWindowMinutes = maxCreditedRecheckWindowMinutes + 1 }},
		{"idle_guard_interval negative", func(c *CryptoConfig) { c.IdleGuardIntervalSeconds = -1 }},
		{"idle_guard_interval above max", func(c *CryptoConfig) { c.IdleGuardIntervalSeconds = maxIdleGuardIntervalSeconds + 1 }},
		{"chain_proof_ttl below min", func(c *CryptoConfig) { c.ChainProofTTLSeconds = minChainProofTTLSeconds - 1 }},
		{"chain_proof_ttl above max", func(c *CryptoConfig) { c.ChainProofTTLSeconds = maxChainProofTTLSeconds + 1 }},
		{"node_status_tick below min", func(c *CryptoConfig) { c.NodeStatusTickSeconds = minNodeStatusTickSeconds - 1 }},
		{"node_status_tick above max", func(c *CryptoConfig) { c.NodeStatusTickSeconds = maxNodeStatusTickSeconds + 1 }},
		{"node_status_cache_ttl negative", func(c *CryptoConfig) { c.NodeStatusCacheTTLSeconds = -1 }},
		{"node_status_cache_ttl above max", func(c *CryptoConfig) { c.NodeStatusCacheTTLSeconds = maxNodeStatusCacheTTLSeconds + 1 }},
		{"scan_interval_by_chain unsupported chain", func(c *CryptoConfig) { c.ScanIntervalByChain = map[string]int{"solana": 10} }},
		{"scan_interval_by_chain negative", func(c *CryptoConfig) { c.ScanIntervalByChain = map[string]int{ChainBSC: -1} }},
		{"scan_interval_by_chain above max", func(c *CryptoConfig) { c.ScanIntervalByChain = map[string]int{ChainBSC: maxScanIntervalSeconds + 1} }},
		{"credited_recheck_interval equals 1m window", func(c *CryptoConfig) {
			c.CreditedRecheckWindowMinutes = 1
			c.CreditedRecheckIntervalSeconds = 60
		}},
		{"credited_recheck_interval equals 60m window", func(c *CryptoConfig) {
			c.CreditedRecheckWindowMinutes = 60
			c.CreditedRecheckIntervalSeconds = 3600
		}},
		{"credited_recheck_interval exceeds window", func(c *CryptoConfig) {
			c.CreditedRecheckWindowMinutes = 5
			c.CreditedRecheckIntervalSeconds = 600
		}},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			tc.mutate(&cfg)
			_, err := NormalizeConfig(cfg)
			require.Error(t, err)
		})
	}

	validBoundaryCases := []struct {
		name   string
		mutate func(*CryptoConfig)
	}{
		{"credited_recheck_interval just below 1m window", func(c *CryptoConfig) {
			c.CreditedRecheckWindowMinutes = 1
			c.CreditedRecheckIntervalSeconds = 59
		}},
		{"credited_recheck_interval just below 60m window", func(c *CryptoConfig) {
			c.CreditedRecheckWindowMinutes = 60
			c.CreditedRecheckIntervalSeconds = 3599
		}},
		{"provisional_recheck_interval independent of credited window", func(c *CryptoConfig) {
			c.CreditedRecheckWindowMinutes = 1
			c.CreditedRecheckIntervalSeconds = 30
			c.ProvisionalRecheckIntervalSeconds = 120
		}},
	}
	for _, tc := range validBoundaryCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			tc.mutate(&cfg)
			_, err := NormalizeConfig(cfg)
			require.NoError(t, err)
		})
	}
}

func TestScanTuningPerChainOverridesAndPatchApply(t *testing.T) {
	cfg := DefaultCryptoConfig()
	cfg.Chains = []string{ChainBSC, ChainEthereum, ChainPolygon}
	cfg.ScanIntervalSeconds = 15
	cfg.ScanIntervalByChain = map[string]int{
		ChainBSC:      5,
		ChainEthereum: 30,
		ChainPolygon:  0,
	}
	norm, err := NormalizeConfig(cfg)
	require.NoError(t, err)
	require.Equal(t, 5, norm.EffectiveScanIntervalSeconds(ChainBSC))
	require.Equal(t, 30, norm.EffectiveScanIntervalSeconds(ChainEthereum))
	require.Equal(t, 15, norm.EffectiveScanIntervalSeconds(ChainPolygon))
	require.Equal(t, 5*time.Second, norm.MinWorkerScanInterval())
	_, hasZeroPolygon := norm.ScanIntervalByChain[ChainPolygon]
	require.False(t, hasZeroPolygon, "0 override must be omitted so canonical config matches empty map")

	// When every enabled EVM chain overrides higher than global scan_interval_seconds,
	// MinWorkerScanInterval uses the minimum enabled chain interval (30s, not 5s).
	slowOnly := DefaultCryptoConfig()
	slowOnly.Chains = []string{ChainEthereum}
	slowOnly.ScanIntervalSeconds = 5
	slowOnly.ScanIntervalByChain = map[string]int{ChainEthereum: 30}
	slowNorm, err := NormalizeConfig(slowOnly)
	require.NoError(t, err)
	require.Equal(t, 30*time.Second, slowNorm.MinWorkerScanInterval())

	// Patch updates explicit fields without clobbering omitted ones or aliasing maps/pointers.
	obsFalse := false
	batch := 1000
	interval := 12
	byChain := map[string]int{ChainEthereum: 45}
	patch := CryptoConfigPatch{
		ScanIntervalSeconds:     &interval,
		ScanIntervalByChain:     &byChain,
		ObserveHeadEnabled:      &obsFalse,
		RecentReplayBatchBlocks: &batch,
	}
	merged := patch.Apply(norm)
	require.Equal(t, 12, merged.ScanIntervalSeconds)
	require.False(t, merged.ObserveHeadOn())
	require.Equal(t, 1000, merged.RecentReplayBatchBlocks)
	require.Equal(t, 45, merged.ScanIntervalByChain[ChainEthereum])
	require.Equal(t, norm.CreditedRecheckIntervalSeconds, merged.CreditedRecheckIntervalSeconds)

	// Mutating patch input after Apply must not alias the merged config.
	obsFalse = true
	byChain[ChainEthereum] = 999
	require.False(t, merged.ObserveHeadOn())
	require.Equal(t, 45, merged.ScanIntervalByChain[ChainEthereum])

	// Empty patch keeps everything intact.
	untouched := CryptoConfigPatch{}.Apply(merged)
	require.Equal(t, 12, untouched.ScanIntervalSeconds)
	require.False(t, untouched.ObserveHeadOn())
	require.Equal(t, 1000, untouched.RecentReplayBatchBlocks)
}

func TestIdleGuardPoolCacheReusesPoolsAcrossTicksAndRebuildsOnConfigChange(t *testing.T) {
	var cache idleGuardPoolCache

	// Same RPC string across ticks returns the EXACT same *rpc.Pool pointer,
	// preserving endpointHealthTracker backoff, maxSpan and quota cooldown.
	p1 := cache.poolFor(ChainBSC, "https://bsc-a.example.test", 56, nil)
	require.NotNil(t, p1)
	p2 := cache.poolFor(ChainBSC, " https://bsc-a.example.test ", 56, nil)
	require.Same(t, p1, p2, "unchanged RPC config must reuse the cached *rpc.Pool")

	// Guard worker is also reused when chain scan parameters stay identical.
	chainCfg := scanner.ChainConfig{Chain: ChainBSC, MaxRange: 2000, AddressBatchSize: 200}
	noopBefore := func(context.Context) error { return nil }
	noopScan := func(context.Context, *scanner.EVMScanner, *rpc.Pool, scanner.ChainConfig, uint64, uint64) error {
		return nil
	}
	w1 := cache.workerFor(nil, chainCfg, p1, noopBefore, noopScan)
	w2 := cache.workerFor(nil, chainCfg, p2, noopBefore, noopScan)
	require.Same(t, w1, w2, "unchanged guard chain params must reuse the cached *scanner.Worker")

	// Changing AddressBatchSize rebuilds the worker without rebuilding the pool.
	chainCfg2 := chainCfg
	chainCfg2.AddressBatchSize = 500
	w3 := cache.workerFor(nil, chainCfg2, p2, noopBefore, noopScan)
	require.NotSame(t, w2, w3, "changed AddressBatchSize must rebuild guard worker")

	// Unrelated chain keeps its own independent cached pool.
	ethPool := cache.poolFor(ChainEthereum, "https://eth-a.example.test", 1, nil)
	require.NotNil(t, ethPool)

	// Changing BSC RPC string rebuilds ONLY BSC's pool, leaving Ethereum untouched.
	p3 := cache.poolFor(ChainBSC, "https://bsc-b.example.test", 56, nil)
	require.NotSame(t, p1, p3, "changed RPC string must rebuild *rpc.Pool")
	require.Same(t, ethPool, cache.poolFor(ChainEthereum, "https://eth-a.example.test", 1, nil))

	// Fallback to runtimePool snapshot when rawRPC is empty reuses snapshot while endpoints match.
	runtimePool := rpc.NewPool("https://poly-a.example.test").WithChainID(137)
	poly1 := cache.poolFor(ChainPolygon, "", 137, runtimePool)
	poly2 := cache.poolFor(ChainPolygon, "", 137, runtimePool)
	require.NotNil(t, poly1)
	require.Same(t, poly1, poly2)
	runtimePool.SetEndpoints("https://poly-b.example.test")
	poly3 := cache.poolFor(ChainPolygon, "", 137, runtimePool)
	require.NotSame(t, poly1, poly3, "endpoint mutation on runtimePool must refresh snapshot")

	// Active chains are pruned so stale idle pools are released when deposits re-enable.
	cache.pruneActive(map[string]bool{ChainBSC: true})
	p4 := cache.poolFor(ChainBSC, "https://bsc-b.example.test", 56, nil)
	require.NotSame(t, p3, p4, "pruned active chain must allocate fresh pool if it becomes idle again")

	// Service.idleGuardInterval honours configured value and falls back to default.
	svc := &Service{config: CryptoConfig{IdleGuardIntervalSeconds: 25}}
	require.Equal(t, 25*time.Second, svc.idleGuardInterval())
	svc.config.IdleGuardIntervalSeconds = 0
	require.Equal(t, time.Duration(DefaultIdleGuardIntervalSeconds)*time.Second, svc.idleGuardInterval())
}

func TestChainMonitorConfigureUpdatesTickAndCacheTTL(t *testing.T) {
	var m chainMonitor
	var tickDurations []time.Duration
	m.newTicker = func(d time.Duration) (<-chan time.Time, func()) {
		tickDurations = append(tickDurations, d)
		ch := make(chan time.Time)
		return ch, func() {}
	}
	m.configure(30*time.Second, 12*time.Second)
	m.mu.Lock()
	require.Equal(t, 30*time.Second, m.tickEvery)
	require.Equal(t, 12*time.Second, m.cacheTTL)
	m.mu.Unlock()

	m.touch(func(context.Context) {})
	require.Equal(t, []time.Duration{30 * time.Second}, tickDurations)

	// Reconfiguring tick interval cancels the active loop so the next touch uses the new interval.
	m.configure(45*time.Second, 20*time.Second)
	m.touch(func(context.Context) {})
	require.Equal(t, []time.Duration{30 * time.Second, 45 * time.Second}, tickDurations)
	m.stop()
}
