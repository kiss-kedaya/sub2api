package cryptopay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// chainSignature identifies an endpoint list. It is only an in-memory cache key,
// so a changed list (an operator edit, a pool refresh) never reuses an old probe.
func chainSignature(chain string, endpoints []string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(chain))
	for _, endpoint := range endpoints {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(endpoint))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func nodeCacheKey(chain, endpoint string) string {
	return chain + "|" + endpoint
}

func (m *chainMonitor) cached(chain, signature string) ([]nodeProbe, bool) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.cache[chain]
	if !ok || entry.signature != signature {
		return nil, false
	}
	if age := now.Sub(entry.at); age < 0 || age >= m.cacheTTL {
		return nil, false
	}
	return entry.probes, true
}

// probe returns the health of a chain's nodes for explicit manual/on-demand
// status inspection without a live pool context.
func (m *chainMonitor) probe(ctx context.Context, chain string, wantChainID uint64, endpoints []string) ([]nodeProbe, error) {
	return m.probeWithPool(ctx, chain, wantChainID, endpoints, nil, false)
}

// probeWithPool returns the health of a chain's nodes while minimizing RPC
// quota consumption on idle backups:
//   - Results are cached for cacheTTL and deduplicated across concurrent viewers.
//   - Active primary telemetry from real scanner traffic on livePool is reused
//     passively with 0 extra RPCs whenever fresh (< cacheTTL) and chain-proven.
//   - Idle backup endpoints are NEVER polled on every background tick: once
//     probed on initial page load or config edit, backups reuse their cached
//     probe for backupProbeTTL (10m) and are skipped completely on background
//     ticks unless the active primary fails (triggering immediate failover).
func (m *chainMonitor) probeWithPool(
	ctx context.Context,
	chain string,
	wantChainID uint64,
	endpoints []string,
	livePool *rpc.Pool,
	backgroundTick bool,
) ([]nodeProbe, error) {
	m.init()
	if len(endpoints) == 0 {
		return nil, nil
	}
	signature := chainSignature(chain, endpoints)
	if probes, ok := m.cached(chain, signature); ok {
		return probes, nil
	}
	flightKey := chain + "|" + signature
	if backgroundTick {
		flightKey += "|bg"
	}
	waiting := m.flights.DoChan(flightKey, func() (any, error) {
		if probes, ok := m.cached(chain, signature); ok {
			return probes, nil
		}
		probes := m.probeAdaptive(chain, wantChainID, endpoints, livePool, signature, backgroundTick)
		allKnown := true
		for _, p := range probes {
			if !p.Answered && p.ErrorKind == "" && !p.HasHead {
				allKnown = false
				break
			}
		}
		if allKnown {
			at := m.now()
			m.mu.Lock()
			m.cache[chain] = chainProbeEntry{signature: signature, at: at, probes: probes}
			m.mu.Unlock()
		}
		return probes, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-waiting:
		if result.Err != nil {
			return nil, result.Err
		}
		probes, _ := result.Val.([]nodeProbe)
		return probes, nil
	}
}

// probeHeadOnly returns the best usable head using ONLY passive telemetry or
// the fastest healthy primary (failing over sequentially ONLY on error).
// Used by Service.ChainProgress so reading scan progress never blasts backups.
func (m *chainMonitor) probeHeadOnly(
	ctx context.Context,
	chain string,
	wantChainID uint64,
	endpoints []string,
	livePool *rpc.Pool,
) (uint64, bool, error) {
	m.init()
	if len(endpoints) == 0 {
		return 0, false, nil
	}
	signature := chainSignature(chain, endpoints)
	if probes, ok := m.cached(chain, signature); ok {
		head, found := bestProbeHead(probes)
		return head, found, nil
	}
	now := m.now()
	primary := activePrimaryEndpoint(endpoints, livePool)
	if livePool != nil && primary != "" {
		if probe, ok := m.passiveProbeFromPool(chain, primary, wantChainID, livePool, now); ok {
			return probe.Head, true, nil
		}
	}
	ordered := make([]string, 0, len(endpoints))
	if primary != "" {
		ordered = append(ordered, primary)
	}
	for _, ep := range endpoints {
		if ep != primary {
			ordered = append(ordered, ep)
		}
	}
	for _, ep := range ordered {
		if err := ctx.Err(); err != nil {
			return 0, false, err
		}
		skipChainID := false
		if wantChainID != 0 {
			m.mu.Lock()
			entry, ok := m.nodeCache[nodeCacheKey(chain, ep)]
			backupTTL := m.backupProbeTTL
			m.mu.Unlock()
			if ok && entry.chainVerified && now.Sub(entry.chainAt) < backupTTL {
				skipChainID = true
			}
		}
		probe := m.probeNodeForChainOpts(chain, ep, wantChainID, skipChainID)
		if probe.HasHead && !probe.WrongChain {
			if livePool != nil && probe.HasLatency {
				livePool.SeedEndpointLatency(ep, probe.Latency)
			}
			return probe.Head, true, nil
		}
	}
	return 0, false, nil
}

func activePrimaryEndpoint(endpoints []string, livePool *rpc.Pool) string {
	if len(endpoints) == 0 {
		return ""
	}
	if livePool != nil {
		if primary := livePool.PrimaryEndpoint(); primary != "" {
			for _, ep := range endpoints {
				if ep == primary {
					return primary
				}
			}
		}
	}
	return endpoints[0]
}

func (m *chainMonitor) passiveProbeFromPool(chain, endpoint string, wantChainID uint64, livePool *rpc.Pool, now time.Time) (nodeProbe, bool) {
	if livePool == nil || endpoint == "" {
		return nodeProbe{}, false
	}
	tel, ok := livePool.EndpointTelemetry(endpoint)
	if !ok || !tel.HasHead || tel.Cooling {
		return nodeProbe{}, false
	}
	m.mu.Lock()
	cacheTTL := m.cacheTTL
	backupTTL := m.backupProbeTTL
	entry, hasEntry := m.nodeCache[nodeCacheKey(chain, endpoint)]
	m.mu.Unlock()
	if age := now.Sub(tel.HeadAt); age < 0 || age >= cacheTTL {
		return nodeProbe{}, false
	}
	if chain != ChainSolana && wantChainID != 0 {
		chainProven := hasEntry && entry.chainVerified && now.Sub(entry.chainAt) < backupTTL
		if !chainProven {
			if cachedErr, ok := livePool.CachedChainProof(chain, endpoint, now); ok && cachedErr == nil {
				chainProven = true
			}
		}
		if !chainProven {
			return nodeProbe{}, false
		}
	}
	return nodeProbe{
		Answered:   true,
		HasHead:    true,
		Head:       tel.Head,
		HasLatency: tel.HasLatency,
		Latency:    tel.Latency,
	}, true
}

func (m *chainMonitor) probeAdaptive(
	chain string,
	wantChainID uint64,
	endpoints []string,
	livePool *rpc.Pool,
	signature string,
	backgroundTick bool,
) []nodeProbe {
	now := m.now()
	primary := activePrimaryEndpoint(endpoints, livePool)

	m.mu.Lock()
	listChanged := m.lastListSig[chain] != "" && m.lastListSig[chain] != signature
	if !backgroundTick {
		m.lastListSig[chain] = signature
	}
	backupTTL := m.backupProbeTTL
	cachedEntries := make([]nodeProbeCacheEntry, len(endpoints))
	hasCached := make([]bool, len(endpoints))
	for i, ep := range endpoints {
		if entry, ok := m.nodeCache[nodeCacheKey(chain, ep)]; ok {
			cachedEntries[i] = entry
			hasCached[i] = true
		}
	}
	m.mu.Unlock()

	probes := make([]nodeProbe, len(endpoints))
	fresh := make([]bool, len(endpoints))
	chainProbed := make([]bool, len(endpoints))
	needProbe := make([]bool, len(endpoints))
	skipChainID := make([]bool, len(endpoints))

	primaryIdx := 0
	for i, ep := range endpoints {
		if ep == primary {
			primaryIdx = i
			break
		}
	}

	for i, ep := range endpoints {
		isPrimary := i == primaryIdx
		// 1. Passive real-traffic telemetry from the live RPC pool costs 0 RPCs!
		if !listChanged {
			if passive, ok := m.passiveProbeFromPool(chain, ep, wantChainID, livePool, now); ok {
				probes[i] = passive
				fresh[i] = true
				continue
			}
		}
		if isPrimary {
			needProbe[i] = true
			// On background ticks, skip redundant eth_chainId on an already
			// chain-verified primary (1 eth_blockNumber instead of 2 calls).
			if backgroundTick && !listChanged && hasCached[i] && cachedEntries[i].chainVerified &&
				now.Sub(cachedEntries[i].chainAt) < backupTTL {
				skipChainID[i] = true
			}
			continue
		}
		// 2. Idle backup endpoint: NEVER poll on every 15s/60s tick!
		// Reuse cached probe within backupProbeTTL (10m) — and on background
		// ticks always reuse last cached probe unless primary fails.
		if !listChanged && hasCached[i] {
			age := now.Sub(cachedEntries[i].at)
			if backgroundTick || (age >= 0 && age < backupTTL) {
				p := cachedEntries[i].probe
				if p.HasHead && !p.WrongChain {
					p.CachedBehind = true
				}
				probes[i] = p
				continue
			}
		}
		// Never probed yet (initial page load), config changed, or backupProbeTTL elapsed:
		if !backgroundTick {
			needProbe[i] = true
		}
	}

	// Execute all due probes concurrently.
	var wg sync.WaitGroup
	for i, ep := range endpoints {
		if !needProbe[i] {
			continue
		}
		wg.Add(1)
		go func(idx int, endpoint string, skipChain bool) {
			defer wg.Done()
			probes[idx] = m.probeNodeForChainOpts(chain, endpoint, wantChainID, skipChain)
			fresh[idx] = true
			if !skipChain {
				chainProbed[idx] = true
			}
		}(i, ep, skipChainID[i])
	}
	wg.Wait()

	// If the active primary failed (or is wrong-chain), fail over and probe
	// cached/skipped backups live so a real outage is never hidden behind stale
	// backup cache and the chain still gets a fresh head from the next backup.
	if primaryIdx < len(probes) && (!probes[primaryIdx].HasHead || probes[primaryIdx].WrongChain) {
		var failoverWG sync.WaitGroup
		for i, ep := range endpoints {
			if i == primaryIdx || fresh[i] {
				continue
			}
			failoverWG.Add(1)
			go func(idx int, endpoint string) {
				defer failoverWG.Done()
				probes[idx] = m.probeNodeForChainOpts(chain, endpoint, wantChainID, false)
				fresh[idx] = true
				chainProbed[idx] = true
			}(i, ep)
		}
		failoverWG.Wait()
	}

	// Foreground requests: a cached backup probe (up to backupProbeTTL old) may
	// claim a higher head than the live primary. Re-probe those backups live and
	// use the fresh observation instead of letting the stale number either
	// inflate the reported chain head or, once excluded, hide a real backlog.
	if !backgroundTick {
		var liveBest uint64
		haveLiveBest := false
		for i, p := range probes {
			if fresh[i] && !p.CachedBehind && p.HasHead && !p.WrongChain {
				if !haveLiveBest || p.Head > liveBest {
					liveBest, haveLiveBest = p.Head, true
				}
			}
		}
		if haveLiveBest {
			var ahead []int
			for i, p := range probes {
				if !fresh[i] && p.CachedBehind && p.HasHead && !p.WrongChain && p.Head > liveBest {
					ahead = append(ahead, i)
				}
			}
			if len(ahead) > 0 {
				var aheadWG sync.WaitGroup
				for _, idx := range ahead {
					aheadWG.Add(1)
					go func(i int) {
						defer aheadWG.Done()
						probes[i] = m.probeNodeForChainOpts(chain, endpoints[i], wantChainID, false)
						fresh[i] = true
						chainProbed[i] = true
					}(idx)
				}
				aheadWG.Wait()
			}
		}
	}

	// Compute the fresh best head so newly probed nodes record their real
	// ObservedBehind for future lazy-backup reuse.
	var freshBest uint64
	hasFreshBest := false
	for i, p := range probes {
		if fresh[i] && p.HasHead && !p.WrongChain {
			if !hasFreshBest || p.Head > freshBest {
				freshBest, hasFreshBest = p.Head, true
			}
		}
	}

	at := m.now()
	m.mu.Lock()
	for i, ep := range endpoints {
		if !fresh[i] {
			continue
		}
		stored := probes[i]
		if hasFreshBest && stored.HasHead && !stored.WrongChain {
			if freshBest > stored.Head {
				stored.ObservedBehind = freshBest - stored.Head
			} else {
				stored.ObservedBehind = 0
			}
		}
		prev := m.nodeCache[nodeCacheKey(chain, ep)]
		chainVerified := prev.chainVerified
		chainAt := prev.chainAt
		if stored.WrongChain {
			chainVerified = false
			chainAt = time.Time{}
		} else if stored.Answered && chainProbed[i] {
			// Only an actual wire eth_chainId / getSlot probe may renew chainAt;
			// passive telemetry reuse must never infinitely self-renew chainAt.
			chainVerified = true
			chainAt = at
		}
		m.nodeCache[nodeCacheKey(chain, ep)] = nodeProbeCacheEntry{
			probe:         stored,
			at:            at,
			chainVerified: chainVerified,
			chainAt:       chainAt,
		}
	}
	m.mu.Unlock()

	// Seed measured latencies of healthy right-chain nodes into the live pool
	// (only when no fresh real-traffic EWMA exists) so the pool automatically
	// learns which configured endpoint is fastest.
	if livePool != nil {
		for i, ep := range endpoints {
			if fresh[i] && probes[i].HasHead && !probes[i].WrongChain && probes[i].HasLatency {
				livePool.SeedEndpointLatency(ep, probes[i].Latency)
			}
		}
	}

	return probes
}

func (m *chainMonitor) probeNode(endpoint string, wantChainID uint64) nodeProbe {
	return m.probeNodeForChain("", endpoint, wantChainID)
}

// probeNodeForChain asks one node for its chain health through a pool holding only
// that node, so the existing per-endpoint throttle paces it with scanner traffic.
// EVM chains check eth_chainId + eth_blockNumber; Solana checks getSlot (finalized).
func (m *chainMonitor) probeNodeForChain(chain, endpoint string, wantChainID uint64) nodeProbe {
	return m.probeNodeForChainOpts(chain, endpoint, wantChainID, false)
}

func (m *chainMonitor) probeNodeForChainOpts(chain, endpoint string, wantChainID uint64, skipChainID bool) nodeProbe {
	m.init()
	ctx, cancel := context.WithTimeout(context.Background(), m.probeTimeout)
	defer cancel()
	pool := m.newPool(endpoint)
	var out nodeProbe

	if chain == ChainSolana {
		start := time.Now()
		raw, err := pool.Call(ctx, "getSlot", []any{map[string]any{"commitment": "finalized"}})
		elapsed := time.Since(start)
		if err != nil {
			out.ErrorKind = classifyNodeError(err)
			return out
		}
		var slot uint64
		if json.Unmarshal(raw, &slot) != nil {
			out.ErrorKind = NodeErrBadResp
			return out
		}
		out.Answered, out.HasLatency, out.Latency = true, true, elapsed
		out.HasHead, out.Head = true, slot
		return out
	}

	if !skipChainID {
		start := time.Now()
		raw, err := pool.Call(ctx, "eth_chainId", nil)
		first := time.Since(start)
		if err != nil {
			out.ErrorKind = classifyNodeError(err)
			return out
		}
		var chainHex string
		if json.Unmarshal(raw, &chainHex) != nil {
			out.ErrorKind = NodeErrBadResp
			return out
		}
		chainID, err := hexutil.DecodeUint64(chainHex)
		if err != nil {
			out.ErrorKind = NodeErrBadResp
			return out
		}
		out.Answered, out.HasLatency, out.Latency = true, true, first
		if wantChainID != 0 && chainID != wantChainID {
			out.WrongChain = true
			out.ErrorKind = NodeErrWrongChain
			return out
		}
	} else {
		out.Answered = true
	}

	start := time.Now()
	head, err := pool.BlockNumber(ctx)
	second := time.Since(start)
	if err != nil {
		// A node that answered the first call but not the second has no
		// trustworthy round trip to report.
		out.HasLatency, out.Latency = false, 0
		out.ErrorKind = classifyNodeError(err)
		return out
	}
	out.HasHead, out.Head = true, head
	if !out.HasLatency || second > out.Latency {
		out.HasLatency, out.Latency = true, second
	}
	return out
}
