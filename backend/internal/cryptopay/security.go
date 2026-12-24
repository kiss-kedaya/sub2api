package cryptopay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
)

const securityCheckMaxTick = 5 * time.Second

func (s *Service) idleGuardInterval() time.Duration {
	if s == nil {
		return time.Duration(DefaultIdleGuardIntervalSeconds) * time.Second
	}
	if sec := s.Config().IdleGuardIntervalSeconds; sec > 0 {
		return time.Duration(sec) * time.Second
	}
	return time.Duration(DefaultIdleGuardIntervalSeconds) * time.Second
}

// This monitor survives payment disable/reload, so a lock continues to retry
// Bark delivery. It does not run on the explicitly read-only review instance.
func (s *Service) securityMonitor(ctx context.Context) {
	interval := s.idleGuardInterval()
	timer := time.NewTimer(min(securityCheckMaxTick, interval))
	defer timer.Stop()
	var idle idleGuardPacer
	var lastIdleScan time.Time
	var lastAlertPrune time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			interval = s.idleGuardInterval()
			checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := s.checkWalletSecurity(checkCtx)
			if err == nil {
				now := time.Now()
				if lastIdleScan.IsZero() || now.Sub(lastIdleScan) >= interval {
					err = s.scanIdleWalletSecurity(checkCtx, &idle)
					lastIdleScan = now
				}
			}
			cancel()
			if err != nil && !errors.Is(err, wallet.ErrWalletNotConfigured) && !errors.Is(err, wallet.ErrSecurityLocked) {
				slog.Warn("[cryptopay] wallet security check failed")
			}
			// Retry after the security checks, with a separate budget so Bark
			// latency cannot consume the wallet guard's time allowance.
			alertCtx, alertCancel := context.WithTimeout(ctx, 10*time.Second)
			if err := s.deliverSweepFailureAlerts(alertCtx); err != nil {
				slog.Warn("[cryptopay] sweep failure notification pending")
			}
			if now := time.Now(); lastAlertPrune.IsZero() || now.Sub(lastAlertPrune) >= sweepAlertPruneInterval {
				if pruned, err := s.pruneResolvedSweepFailureAlerts(alertCtx, now); err != nil {
					slog.Warn("[cryptopay] sweep failure alert prune failed", "error", err)
				} else {
					lastAlertPrune = now
					if pruned > 0 {
						slog.Info("[cryptopay] pruned resolved sweep failure alerts", "count", pruned)
					}
				}
			}
			alertCancel()
			timer.Reset(min(securityCheckMaxTick, s.idleGuardInterval()))
		}
	}
}

type idleGuardWorkerKey struct {
	db               *sql.DB
	pool             *rpc.Pool
	maxRange         uint64
	scanConcurrency  int
	addressBatchSize int
}

type idleGuardChainCache struct {
	rawRPC     string
	sourcePool *rpc.Pool
	pool       *rpc.Pool
	worker     *scanner.Worker
	workerKey  idleGuardWorkerKey
}

// idleGuardPoolCache retains per-chain *rpc.Pool (and guard worker) instances
// across idle-wallet security ticks, rebuilding a chain's pool only when its
// configured RPC string changes. Preserving the pool keeps endpointHealthTracker
// backoff, learned maxSpan, method refusals and quotaEndpointCooldown intact.
type idleGuardExposureEntry struct {
	hasExposure bool
	checkedAt   time.Time
}

const idleGuardExposureCacheTTL = 5 * time.Minute

type idleGuardPoolCache struct {
	mu           sync.Mutex
	entries      map[string]*idleGuardChainCache
	exposure     map[string]idleGuardExposureEntry
	nativeReport func(chain string, cause error)
}

func (c *idleGuardPoolCache) cachedExposure(chain string, now time.Time) (bool, bool) {
	if c == nil {
		return false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.exposure[chain]
	if !ok || now.Sub(entry.checkedAt) >= idleGuardExposureCacheTTL {
		return false, false
	}
	return entry.hasExposure, true
}

func (c *idleGuardPoolCache) storeExposure(chain string, hasExposure bool, now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exposure == nil {
		c.exposure = make(map[string]idleGuardExposureEntry)
	}
	c.exposure[chain] = idleGuardExposureEntry{hasExposure: hasExposure, checkedAt: now}
}

func (c *idleGuardPoolCache) nativeReportFunc() func(chain string, cause error) {
	if c == nil {
		return nativeFailureReporter()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nativeReport == nil {
		c.nativeReport = nativeFailureReporter()
	}
	return c.nativeReport
}

func (c *idleGuardPoolCache) pruneActive(activeChains map[string]bool) {
	if c == nil || len(activeChains) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for chain := range activeChains {
		delete(c.entries, chain)
	}
}

func (c *idleGuardPoolCache) pruneExcept(keep map[string]bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for chain := range c.entries {
		if !keep[chain] {
			delete(c.entries, chain)
		}
	}
}

func (c *idleGuardPoolCache) poolFor(chain, rawRPC string, chainID uint64, runtimePool *rpc.Pool) *rpc.Pool {
	trimmed := strings.TrimSpace(rawRPC)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*idleGuardChainCache)
	}
	if trimmed == "" {
		if runtimePool == nil {
			delete(c.entries, chain)
			return nil
		}
		liveEndpoints := runtimePool.Endpoints()
		if len(liveEndpoints) == 0 {
			delete(c.entries, chain)
			return nil
		}
		if entry := c.entries[chain]; entry != nil && entry.rawRPC == "" && entry.sourcePool == runtimePool && entry.pool != nil &&
			slices.Equal(entry.pool.Endpoints(), liveEndpoints) {
			return entry.pool
		}
		snap := runtimePool.Snapshot()
		c.entries[chain] = &idleGuardChainCache{sourcePool: runtimePool, pool: snap}
		return snap
	}
	if entry := c.entries[chain]; entry != nil && entry.rawRPC == trimmed && entry.pool != nil {
		return entry.pool
	}
	// The chain id is part of the pool's identity: it selects the gas
	// price floor a sweep may never sign below.
	pool := rpc.NewPool(trimmed).WithChainID(chainID)
	c.entries[chain] = &idleGuardChainCache{rawRPC: trimmed, pool: pool}
	return pool
}

func (c *idleGuardPoolCache) workerFor(
	db *sql.DB,
	chain scanner.ChainConfig,
	pool *rpc.Pool,
	before func(context.Context) error,
	scan func(context.Context, *scanner.EVMScanner, *rpc.Pool, scanner.ChainConfig, uint64, uint64) error,
) *scanner.Worker {
	key := idleGuardWorkerKey{
		db:               db,
		pool:             pool,
		maxRange:         chain.MaxRange,
		scanConcurrency:  chain.ScanConcurrency,
		addressBatchSize: chain.AddressBatchSize,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*idleGuardChainCache)
	}
	entry := c.entries[chain.Chain]
	if entry != nil && entry.worker != nil && entry.workerKey == key {
		return entry.worker
	}
	worker := newIdleGuardWorker(db, map[string]*rpc.Pool{chain.Chain: pool}, []scanner.ChainConfig{chain})
	worker.SetSecurityGuards(before, scan)
	if entry == nil {
		entry = &idleGuardChainCache{}
		c.entries[chain.Chain] = entry
	}
	entry.worker = worker
	entry.workerKey = key
	return worker
}

// newIdleGuardWorker builds the worker of the idle-chain guard scan: its own
// "wallet-security:" cursors, no deposit handler and no recipients, and its own
// advisory lock (scanner.GuardScanLockKey), so it can never starve the deposit scan
// of the shared lock.
func newIdleGuardWorker(db *sql.DB, pools map[string]*rpc.Pool, chains []scanner.ChainConfig) *scanner.Worker {
	worker := scanner.NewWorker(db, pools, chains, scanner.NewNamespacedCursorStore(db, "wallet-security:"), nil,
		func(context.Context, string) ([]string, error) { return nil, nil }, 5*time.Second, 2000)
	worker.SetScanLockKey(scanner.GuardScanLockKey)
	return worker
}

// idleGuardPacer spaces the guard scan of EACH idle chain after its own
// consecutive failures.
//
// The guard scans every chain that is not scanned for deposits. One of them (an
// old plasma entry whose three free RPC nodes all answer 403/429) had failed on
// every tick for sixteen days: ~150 requests each, every five seconds, against
// providers that were already refusing us, while holding a database session. A
// failing chain cannot detect anything anyway, so it backs off (5s, 10s, ... up to
// five minutes) and resumes at full cadence on its first success. The state is per
// chain: a healthy idle chain keeps its five second cadence however long another
// one has been dead, because the guard exists to notice an unauthorised outflow
// from a hot wallet and must not be delayed by somebody else's outage. The zero
// value is ready to use; it is only ever touched by the security monitor goroutine.
type idleGuardPacer struct {
	chains map[string]*idleGuardState
}

type idleGuardState struct {
	failures int
	next     time.Time
}

const (
	idleGuardBaseDelay = 5 * time.Second
	idleGuardMaxDelay  = 5 * time.Minute
)

func (p *idleGuardPacer) due(chain string, now time.Time) bool {
	st := p.chains[chain]
	return st == nil || !now.Before(st.next)
}

// dueChains returns the chains whose guard scan is due now, those with the fewest
// consecutive failures first, so a chain that is probably about to fail slowly
// cannot eat the tick's time budget ahead of the healthy ones.
func (p *idleGuardPacer) dueChains(chains []scanner.ChainConfig, now time.Time) []scanner.ChainConfig {
	out := make([]scanner.ChainConfig, 0, len(chains))
	for _, chain := range chains {
		if p.due(chain.Chain, now) {
			out = append(out, chain)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return p.failuresOf(out[i].Chain) < p.failuresOf(out[j].Chain) })
	return out
}

func (p *idleGuardPacer) failuresOf(chain string) int {
	if st := p.chains[chain]; st != nil {
		return st.failures
	}
	return 0
}

// note records the outcome of one guard iteration of chain. Another instance
// holding the guard lock is neither a success nor a failure of the chain.
func (p *idleGuardPacer) note(chain string, err error, now time.Time) {
	switch {
	case err == nil:
		delete(p.chains, chain)
	case errors.Is(err, scanner.ErrScanBusy):
		// nothing was attempted; leave the state as it is
	default:
		if p.chains == nil {
			p.chains = make(map[string]*idleGuardState)
		}
		st := p.chains[chain]
		if st == nil {
			st = &idleGuardState{}
			p.chains[chain] = st
		}
		st.failures++
		delay := idleGuardBaseDelay
		for i := 1; i < st.failures && delay < idleGuardMaxDelay; i++ {
			delay *= 2
		}
		delay = min(delay, idleGuardMaxDelay)
		jitter := time.Duration(rand.Int63n(int64(delay)/5*2+1)) - delay/5 // +-20%
		st.next = now.Add(delay + jitter)
	}
}

// idleGuardTargetChains returns the EVM chains that still need idle wallet
// outflow monitoring: all chains configured in cfg.Chains or enabled for
// shared-address scanning (protecting funds when the channel is disabled), plus
// any removed chain with leftover RPC config only if it still has residual
// deposit/sweep exposure in the database.
func (s *Service) idleGuardTargetChains(ctx context.Context, cfg CryptoConfig) []string {
	targets := make(map[string]bool, len(evmChains))
	for _, chain := range cfg.Chains {
		if IsEVMChain(chain) {
			targets[chain] = true
		}
	}
	for _, chain := range cfg.EnabledSharedChains() {
		if IsEVMChain(chain) {
			targets[chain] = true
		}
	}
	now := time.Now()
	for _, chain := range evmChains {
		if targets[chain] || strings.TrimSpace(cfg.RPC[chain]) == "" {
			continue
		}
		if s.hasResidualChainExposure(ctx, chain, now) {
			targets[chain] = true
		}
	}
	out := make([]string, 0, len(targets))
	for _, chain := range evmChains {
		if targets[chain] {
			out = append(out, chain)
		}
	}
	return out
}

// hasResidualChainExposure checks whether a chain removed from crypto.config.chains
// still has pending, non-dust ignored or dead-lettered deposits, non-terminal
// sweeps, or unswept credited balances. Non-dust ignored/dead-lettered deposits
// (such as above_max or address_unassigned) remain on-chain even though they
// were not credited, so they still need outflow monitoring; below_min dust rows
// are excluded so removed chains do not poll idle guards forever.
// Results are cached for idleGuardExposureCacheTTL; DB errors fail safe to true
// so a transient outage never drops outflow monitoring for an exposed chain.
func (s *Service) hasResidualChainExposure(ctx context.Context, chain string, now time.Time) bool {
	if s == nil || s.db == nil {
		return false
	}
	if cached, ok := s.idleGuardPools.cachedExposure(chain, now); ok {
		return cached
	}
	var exposed bool
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM deposit_transactions
			 WHERE chain = $1 AND status = 'pending'
		) OR EXISTS (
			SELECT 1 FROM deposit_transactions
			 WHERE chain = $1 AND status IN ('ignored', 'dead_letter') AND `+hideBelowMinIgnoredSQL+`
		) OR EXISTS (
			SELECT 1 FROM sweep_records
			 WHERE chain = $1 AND status NOT IN ('swept', 'failed')
		) OR EXISTS (
			SELECT 1
			  FROM (
			        SELECT lower(to_address) AS addr, lower(token) AS token, SUM(amount) AS credited
			          FROM deposit_transactions
			         WHERE chain = $1 AND status = 'credited'
			         GROUP BY lower(to_address), lower(token)
			       ) d
			  LEFT JOIN (
			        SELECT lower(from_address) AS addr, lower(token) AS token, SUM(amount) AS swept
			          FROM sweep_records
			         WHERE chain = $1 AND status = 'swept' AND amount > 0
			         GROUP BY lower(from_address), lower(token)
			       ) sw ON sw.addr = d.addr AND sw.token = d.token
			 WHERE d.credited - COALESCE(sw.swept, 0) > 0
		)`, chain).Scan(&exposed)
	if err != nil {
		slog.Warn("[cryptopay] residual chain exposure check failed; keeping idle guard active",
			"chain", chain, "error", rpc.SafeError(err))
		return true
	}
	s.idleGuardPools.storeExposure(chain, exposed, now)
	return exposed
}

// activeGuardChains returns the chains already protected by s.worker's security
// guards. When HD scanning is disabled (s.config.Enabled == false), s.worker may
// still exist for shared-address orders without SetSecurityGuards attached, so
// idle-wallet outflow scanning must keep covering those chains.
func (s *Service) activeGuardChains() map[string]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	activeChains := map[string]bool{}
	if s.worker != nil && s.config.Enabled && !s.securityPaused.Load() {
		for _, chain := range s.config.EffectiveScanChains() {
			activeChains[chain] = true
		}
	}
	return activeChains
}

// activeNativeGuardChains returns the chains whose native hot-wallet outflow is
// already polled by the main worker's native poll. Shared-only chains are built
// with Native=false there, so they must stay in the idle native poll.
func (s *Service) activeNativeGuardChains() map[string]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	activeChains := map[string]bool{}
	if s.worker != nil && s.config.Enabled && !s.securityPaused.Load() {
		for _, chain := range s.config.Chains {
			if IsEVMChain(chain) {
				activeChains[chain] = true
			}
		}
	}
	return activeChains
}

// Existing wallet balances remain protected after recharge is turned off.
// Reuse the scanner's batching, canonical verification and global lock, while
// keeping an independent cursor and no deposit handler/recipient list.
func (s *Service) scanIdleWalletSecurity(ctx context.Context, pacer *idleGuardPacer) error {
	s.mu.RLock()
	runtimePools := maps.Clone(s.pools)
	s.mu.RUnlock()
	activeChains := s.activeGuardChains()
	nativeActiveChains := s.activeNativeGuardChains()
	if s.settings == nil {
		return nil
	}
	cfg, err := LoadConfig(ctx, s.settings)
	if err != nil {
		return err
	}
	s.refreshForwarderValidator(cfg)
	targetChains := s.idleGuardTargetChains(ctx, cfg)
	idleSet := make(map[string]bool, len(targetChains))
	nativeIdleSet := make(map[string]bool, len(targetChains))
	keepPools := make(map[string]bool, len(targetChains))
	for _, chain := range targetChains {
		if !activeChains[chain] {
			idleSet[chain] = true
		}
		if !nativeActiveChains[chain] {
			nativeIdleSet[chain] = true
		}
		if idleSet[chain] || nativeIdleSet[chain] {
			keepPools[chain] = true
		}
	}
	s.idleGuardPools.pruneExcept(keepPools)
	if pacer != nil {
		for chain := range pacer.chains {
			if !idleSet[chain] {
				delete(pacer.chains, chain)
			}
		}
	}
	pools := map[string]*rpc.Pool{}
	nativePools := map[string]*rpc.Pool{}
	var chains []scanner.ChainConfig
	for _, chain := range targetChains {
		if !idleSet[chain] && !nativeIdleSet[chain] {
			continue
		}
		pool := s.idleGuardPools.poolFor(chain, cfg.RPC[chain], uint64(chainlistIDs[chain]), runtimePools[chain])
		if pool == nil {
			continue
		}
		if nativeIdleSet[chain] {
			nativePools[chain] = pool
		}
		if !idleSet[chain] {
			continue
		}
		pools[chain] = pool
		tokens := evmContracts(chain)
		chains = append(chains, scanner.ChainConfig{
			Chain:            chain,
			Tokens:           tokens,
			MaxRange:         uint64(cfg.ScanRange[chain]),
			ScanConcurrency:  cfg.ScanConcurrency[chain],
			AddressBatchSize: cfg.GetLogsAddressBatchSize,
		})
	}
	// One guard worker per chain that is due: a chain whose nodes keep refusing us
	// is backed off on its own and must not delay the others (see idleGuardPacer).
	// Each runs under the guard lock in turn, healthiest chain first.
	var guardErrs []error
	if len(chains) > 0 {
		guardErrs = runIdleGuardChains(ctx, pacer, chains, func(ctx context.Context, chain scanner.ChainConfig) error {
			worker := s.idleGuardPools.workerFor(s.db, chain, pools[chain.Chain], s.scanWalletSecurityGuard, s.scanWalletOutflows)
			return worker.RunGuardScan(ctx)
		})
	}
	// ERC-20 outflows are covered by the block guards above; a native spend has
	// no log, so the same idle window must poll the hot wallet through the
	// address API or a drained ETH/BNB balance stays silent. It paces itself
	// (NativePollSeconds) and is independent of a chain's log-scan backoff: it
	// reads the explorer's address API, so a chain whose log scan is backed off
	// must not also lose its native check for the rest of the interval.
	nativeErr := s.pollNativeOutflowsIdle(ctx, cfg, nativePools)
	return errors.Join(append(guardErrs, nativeErr)...)
}

// idleGuardChainBudget is the slice of one security tick a single idle chain may use.
// The tick as a whole is bounded (15s); without a per-chain bound a chain that hangs
// takes all of it, the chains behind it run on an expired context and look failed.
var idleGuardChainBudget = 10 * time.Second

// runIdleGuardChains runs scan for every idle chain whose backoff has elapsed and
// feeds the outcome back to the pacer. A chain gets its own deadline, so one that
// hangs is cut off and backed off by itself. When the tick's own context has expired
// the outcome says nothing about the chain (it may simply have been starved), so it
// is not recorded and the chains not yet reached wait for the next tick.
func runIdleGuardChains(ctx context.Context, pacer *idleGuardPacer, chains []scanner.ChainConfig, scan func(context.Context, scanner.ChainConfig) error) []error {
	var errs []error
	for _, chain := range pacer.dueChains(chains, time.Now()) {
		if ctx.Err() != nil {
			break
		}
		chainCtx, cancel := context.WithTimeout(ctx, idleGuardChainBudget)
		err := scan(chainCtx, chain)
		cancel()
		if ctx.Err() == nil {
			pacer.note(chain.Chain, err, time.Now())
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// SettingKeySecurityPauseMarker stores the lock episode that already applied
// the automatic channel pause. The security monitor observes a persistent lock
// on every tick (5s), so without this marker each observation rewrites
// crypto.config.enabled=false and silently undoes an operator's explicit
// re-enable within seconds — even after the lock was the only thing stopping
// the channel.
const SettingKeySecurityPauseMarker = "crypto.security.pause.v1"

// Atomic field update avoids overwriting a concurrent admin RPC/chain change.
// Config() and the signer separately fail closed even if this write fails.
// This is the forced variant: recovery must prove the channel is off before it
// clears the lock, so it always runs.
func (s *Service) pauseCryptoForSecurity(ctx context.Context) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if s.db == nil {
		return wallet.ErrVaultUnavailable
	}
	_, err := s.db.ExecContext(ctx, `UPDATE settings SET value=jsonb_set(value::jsonb,'{enabled}','false'::jsonb)::text,updated_at=NOW()
		WHERE key=$1 AND COALESCE((value::jsonb->>'enabled')::boolean,false)=true`, SettingKeyCryptoConfig)
	if err != nil {
		return wallet.ErrVaultUnavailable
	}
	return nil
}

// securityLockEpisode identifies one persistent lock. A later incident gets a
// new LockedAt, so it pauses the channel again; the same episode never does.
func securityLockEpisode(status wallet.SecurityStatus) string {
	if episode := strings.TrimSpace(status.LockedAt); episode != "" {
		return episode
	}
	if reason := strings.TrimSpace(status.Reason); reason != "" {
		return reason
	}
	return "locked"
}

// pauseCryptoForSecurityOnce disables the customer-facing channel at most once
// per lock episode. The marker and the config write commit together, so
// concurrent instances cannot double-write the row and an operator re-enable
// made after the pause stands until a genuinely new incident.
//
// Signing and deposit-address issuance stay hard-blocked by the wallet lock
// itself (checkSecurityInTx / ValidateAssignment), so this does not reopen fund
// movement when an operator re-enables the channel control plane.
// isSecurityObserverOnly reports whether this service instance must observe
// security locks strictly read-only without mutating shared PostgreSQL
// crypto.wallet.security.v1 or crypto.config.enabled.
func (s *Service) isSecurityObserverOnly() bool {
	if !mode.InstanceEnabled() {
		return true
	}
	return s != nil && s.wallet != nil && s.wallet.SecurityObserverOnly()
}

func (s *Service) pauseCryptoForSecurityOnce(ctx context.Context, status wallet.SecurityStatus) error {
	if s.isSecurityObserverOnly() {
		return nil
	}
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if s.db == nil {
		return wallet.ErrVaultUnavailable
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return wallet.ErrVaultUnavailable
	}
	defer func() { _ = tx.Rollback() }()

	// Claim the episode with one conditional upsert: a second observation of
	// the same lock, or another instance, gets no row and skips the write.
	var claimed int
	err = tx.QueryRowContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES($1,$2,NOW())
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value,updated_at=NOW()
		WHERE settings.value IS DISTINCT FROM EXCLUDED.value
		RETURNING 1`, SettingKeySecurityPauseMarker, securityLockEpisode(status)).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return tx.Commit()
	}
	if err != nil {
		return wallet.ErrVaultUnavailable
	}
	if _, err = tx.ExecContext(ctx, `UPDATE settings SET value=jsonb_set(value::jsonb,'{enabled}','false'::jsonb)::text,updated_at=NOW()
		WHERE key=$1 AND COALESCE((value::jsonb->>'enabled')::boolean,false)=true`, SettingKeyCryptoConfig); err != nil {
		return wallet.ErrVaultUnavailable
	}
	return tx.Commit()
}

func (s *Service) handleSecurityIncident(ctx context.Context, status wallet.SecurityStatus) error {
	if !status.Locked {
		return nil
	}
	s.securityPaused.Store(true)
	s.wallet.SetEnabled(false)
	if s.isSecurityObserverOnly() {
		return nil
	}
	pauseErr := s.pauseCryptoForSecurityOnce(ctx, status)
	if push := s.getPushNotifier(); push != nil && status.AlertPending {
		if err := s.wallet.DeliverSecurityAlert(ctx, func(current wallet.SecurityStatus) error {
			return push.PushToAdmins(ctx, "高危：充值钱包已安全锁定",
				fmt.Sprintf("原因：%s\n钱包签名和充值地址发放已暂停。请核查后台安全状态，修复后使用 2FA 确认恢复。", current.Reason), "crypto-security")
		}); err != nil {
			slog.Warn("[cryptopay] wallet security alert pending")
		}
	}
	return pauseErr
}

func (s *Service) checkWalletSecurity(ctx context.Context) error {
	if s == nil || s.wallet == nil {
		return wallet.ErrVaultUnavailable
	}
	s.syncForwarderValidatorFromStore(ctx)
	if s.isSecurityObserverOnly() {
		status, err := s.wallet.ObserveSecurityLock(ctx)
		if status.Locked {
			s.securityPaused.Store(true)
			s.wallet.SetEnabled(false)
			if err != nil {
				return err
			}
			return wallet.ErrSecurityLocked
		}
		return err
	}
	status, err := s.wallet.CheckSecurity(ctx)
	if errors.Is(err, wallet.ErrIncompatibleSecuritySchema) {
		s.securityPaused.Store(true)
		s.wallet.SetEnabled(false)
		return err
	}
	if status.Locked {
		if handleErr := s.handleSecurityIncident(ctx, status); handleErr != nil {
			return errors.Join(err, handleErr)
		}
		return wallet.ErrSecurityLocked
	}
	return err
}

// scanWalletSecurityGuard is the security guard for the deposit scan path only.
//
// It differs from checkWalletSecurity in exactly one case: a v3 vault sealed
// behind recovery shards (ErrSignerShareRequired). That is a supported steady
// state, not an incident — the watch list and the deposit assignments are read
// from the authenticated DB snapshot, so scanning an inbound range needs no key
// material at all. Treating it as a security failure re-froze the deposit
// cursor: the scan pass failed in the security stage on the very first block
// range after the cursor, so the cursor could never advance and the chain fell
// permanently behind (production BSC sat at one block for hours while the chain
// grew ~133 blocks/min).
//
// A real security incident (status.Locked) still blocks the range, and the
// signing path independently refuses to broadcast with no data key, so nothing
// unsafe becomes reachable here.
func (s *Service) scanWalletSecurityGuard(ctx context.Context) error {
	return forgiveSealedVault(s.checkWalletSecurity(ctx))
}

// forgiveSealedVault maps the sealed-vault steady state to success and passes
// every other result through unchanged. Kept separate from the DB-backed guard
// so the rule is testable without fabricating the whole security snapshot load.
func forgiveSealedVault(err error) error {
	if isSealedVaultSteadyState(err) {
		return nil
	}
	return err
}

// isSealedVaultSteadyState reports whether err is the one condition the deposit
// scan may ignore. It is deliberately narrow: every other error — a real
// security incident included — keeps blocking the scan.
func isSealedVaultSteadyState(err error) bool {
	return err != nil && errors.Is(err, wallet.ErrSignerShareRequired)
}

func (s *Service) checkWalletActivity(ctx context.Context) error {
	if err := s.checkWalletSecurity(ctx); err != nil {
		if errors.Is(err, wallet.ErrSignerShareRequired) {
			// Same steady state as scanWalletOutflows: no key means no outflow
			// guard, but deposits must keep crediting.
			return nil
		}
		return err
	}
	if s.securityPaused.Load() {
		return wallet.ErrSecurityLocked
	}
	if s.settings != nil {
		cfg, err := LoadConfig(ctx, s.settings)
		if err != nil {
			return err
		}
		if !cfg.Enabled {
			return wallet.ErrSigningDisabled
		}
	}
	return nil
}

func (s *Service) validateWalletAssignment(ctx context.Context, row addresses.Assignment) error {
	s.syncForwarderValidatorFromStore(ctx)
	err := s.wallet.ValidateAssignment(ctx, row)
	if err != nil {
		if errors.Is(err, wallet.ErrIncompatibleSecuritySchema) {
			s.securityPaused.Store(true)
			s.wallet.SetEnabled(false)
			return err
		}
		if s.wallet.SecurityLocked() {
			if s.isSecurityObserverOnly() {
				s.securityPaused.Store(true)
				s.wallet.SetEnabled(false)
			} else {
				status, _ := s.WalletSecurity(ctx)
				_ = s.handleSecurityIncident(ctx, status)
			}
		}
	}
	return err
}

// scanWalletOutflows is shared by live windows, contiguous catch-up and manual
// backfills. RPC errors stop cursor advancement; they never prove an incident.
func (s *Service) scanWalletOutflows(ctx context.Context, evm *scanner.EVMScanner, pool *rpc.Pool, chain scanner.ChainConfig, from, to uint64) error {
	if s == nil || s.wallet == nil {
		return wallet.ErrVaultUnavailable
	}
	// A sealed v3 vault must not fail the range; see scanWalletSecurityGuard.
	// Skip redundant per-batch CheckSecurity when this pass already verified it
	// and no local security lock has been raised.
	if !scanner.IsPassSecurityChecked(ctx) || s.wallet.SecurityLocked() {
		if err := s.scanWalletSecurityGuard(ctx); err != nil {
			return err
		}
	}
	watch, err := s.wallet.SecurityWatchEVMAddresses(ctx)
	if err != nil {
		if errors.Is(err, wallet.ErrSignerShareRequired) {
			// A v3 vault sealed behind recovery shards is a supported steady
			// state: the watch list needs derived addresses and therefore a
			// data key, but the chain still has to be scanned. Failing the range
			// here froze the deposit cursor for hours after the first shard
			// migration. Skip the outflow guard until the operator unlocks; the
			// signing path independently refuses to broadcast with no key.
			return nil
		}
		return err
	}
	transfers, err := evm.ScanOutgoingRange(ctx, chain.Chain, from, to, chain.Tokens, watch)
	if err != nil {
		return err
	}
	chainID := cryptoSecurityChainID(chain.Chain)
	for _, transfer := range transfers {
		if transfer.BlockNumber < from || transfer.BlockNumber > to || transfer.Amount == nil || transfer.Amount.Sign() <= 0 {
			continue
		}
		watched := false
		for _, token := range chain.Tokens {
			if strings.EqualFold(token, transfer.Token) {
				watched = true
				break
			}
		}
		if !watched {
			continue
		}
		if err := scanner.VerifyObservedTransfer(ctx, pool, transfer); err != nil {
			return err
		}
		authorized, err := s.wallet.AuthorizedTokenTransfer(ctx, chain.Chain, chainID, transfer.TxHash, transfer.From, transfer.To, transfer.Token, transfer.Amount.String())
		if err != nil {
			if isSealedVaultSteadyState(err) {
				// Verifying one observed outflow needs the signer audit table and
				// therefore an open vault. A sealed v3 vault cannot answer it, and
				// letting that abort the range froze the deposit cursor exactly as
				// the guard above used to: one outflow in the scanned range was
				// enough to stop every later deposit from crediting. Skip the
				// verdict for this transfer instead of failing the block range; the
				// outflow stays on-chain and is re-judged once the operator
				// unlocks, and signing still refuses to broadcast with no key.
				continue
			}
			return err
		}
		if authorized {
			continue
		}
		return s.lockOnOutflow(ctx, chain.Chain, transfer.TxHash)
	}
	return nil
}

// scanNativeOutflow applies the same protection as scanWalletOutflows to a
// native-coin (ETH/BNB) transfer out of a watched address.
//
// It is fed by the address-based txlist poll (from == hot wallet && value > 0)
// rather than by the block-range log scan, because a native spend has no log.
// The decision rule is deliberately the existing one, not a second threshold:
// a positive native amount that the signer did not authorise is an incident,
// exactly like an unauthorised ERC-20 transfer. A spend to one of our own
// addresses is the gas top-up the sweeper signs from the hot wallet, so it is
// internal movement, not theft.
func (s *Service) scanNativeOutflow(ctx context.Context, chain scanner.ChainConfig, transfer scanner.Transfer) error {
	// A sealed v3 vault must not abort the address poll that feeds deposits.
	if err := s.scanWalletSecurityGuard(ctx); err != nil {
		return err
	}
	if transfer.Amount == nil || transfer.Amount.Sign() <= 0 || !transfer.Native {
		return nil
	}
	watch, err := s.wallet.SecurityWatchEVMAddresses(ctx)
	if err != nil {
		if isSealedVaultSteadyState(err) {
			return nil
		}
		return err
	}
	chainID := cryptoSecurityChainID(chain.Chain)
	authorized, err := s.wallet.AuthorizedTokenTransfer(ctx, chain.Chain, chainID, transfer.TxHash,
		transfer.From, transfer.To, scanner.NativeToken, transfer.Amount.String())
	if err != nil {
		if isSealedVaultSteadyState(err) {
			return nil
		}
		return err
	}
	if !nativeOutflowVerdict(transfer, watch, authorized) {
		return nil
	}
	slog.Warn("[cryptopay] unauthorised native-coin outflow",
		"chain", chain.Chain, "tx", transfer.TxHash, "to", transfer.To)
	return s.lockOnOutflow(ctx, chain.Chain, transfer.TxHash)
}

// nativeOutflowVerdict is the native-coin rule, expressed once so the policy
// is testable without a wallet vault: a positive native spend that our signer
// did not authorise, to an address we do not own, is an incident. A spend to
// one of our own watch addresses is the gas top-up the sweeper signs from the
// hot wallet, so it is internal movement, not theft.
func nativeOutflowVerdict(transfer scanner.Transfer, watch []string, authorized bool) bool {
	if transfer.Amount == nil || transfer.Amount.Sign() <= 0 || !transfer.Native {
		return false
	}
	for _, own := range watch {
		if strings.EqualFold(own, transfer.To) {
			return false
		}
	}
	return !authorized
}

// lockOnOutflow is the single incident path for both asset classes: the stored
// reason, the wallet security lock, the pause of the recharge channel and the
// admin alert are shared, so a native outflow cannot alert differently.
func (s *Service) lockOnOutflow(ctx context.Context, chain, txHash string) error {
	lockErr := s.wallet.LockSecurity(ctx, "unauthorized_token_outflow", chain, txHash)
	status, _ := s.WalletSecurity(ctx)
	_ = s.handleSecurityIncident(ctx, status)
	return errors.Join(wallet.ErrSecurityLocked, lockErr)
}

func cryptoSecurityChainID(chain string) int64 {
	switch chain {
	case ChainEthereum:
		return 1
	case ChainBSC:
		return 56
	case ChainPolygon:
		return 137
	case ChainPlasma:
		return 9745
	case ChainArbitrum:
		return 42161
	case ChainBase:
		return 8453
	case ChainXLayer:
		return 196
	case ChainSolana:
		return 501
	}
	return 0
}

func (s *Service) WalletSecurity(ctx context.Context) (wallet.SecurityStatus, error) {
	if s == nil || s.wallet == nil {
		return wallet.SecurityStatus{}, wallet.ErrVaultUnavailable
	}
	status, err := s.wallet.Status(ctx)
	if err != nil {
		return wallet.SecurityStatus{}, err
	}
	if status.Security == nil {
		return wallet.SecurityStatus{}, wallet.ErrVaultUnavailable
	}
	return *status.Security, nil
}

func (s *Service) RecoverWalletSecurity(ctx context.Context) (wallet.SecurityStatus, error) {
	if s == nil || s.wallet == nil {
		return wallet.SecurityStatus{}, wallet.ErrVaultUnavailable
	}
	// Refresh the lock-free CREATE2 validator snapshot BEFORE wallet.RecoverSecurity
	// runs compareAddressSnapshot across all pool & assignment rows, preventing a
	// permanent recovery deadlock when the process started in locked/disabled state.
	if s.settings != nil {
		cfg, err := LoadConfig(ctx, s.settings)
		if err != nil {
			return wallet.SecurityStatus{}, err
		}
		s.refreshForwarderValidator(cfg)
	} else {
		s.mu.RLock()
		cfg := s.config
		s.mu.RUnlock()
		s.refreshForwarderValidator(cfg)
	}
	if err := s.pauseCryptoForSecurity(ctx); err != nil {
		return wallet.SecurityStatus{}, err
	}
	if err := s.wallet.RecoverSecurity(ctx); err != nil {
		return wallet.SecurityStatus{}, err
	}
	return s.WalletSecurity(ctx)
}

// handleSolanaOutflow checks whether an observed Solana deposit-address balance
// decrease was produced by an authorized sweep signed by our wallet (HMAC-verified
// crypto_signer_audit or admin-acknowledged incident). Unsigned DB rows such as
// sweep_records are NEVER trusted. Unknown outflows lock the wallet security guard
// and invoke handleSecurityIncident (disabling crypto.config.enabled) matching EVM.
func (s *Service) handleSolanaOutflow(ctx context.Context, outflow scanner.SolanaOutflow) error {
	if s == nil || s.wallet == nil || outflow.Amount == nil || outflow.Amount.Sign() <= 0 {
		return nil
	}
	authorized, err := s.wallet.AuthorizedSolanaTransfer(
		ctx, outflow.Signature, outflow.From, outflow.To, outflow.Token, outflow.Amount.String(),
	)
	if err == nil && authorized {
		return nil
	}
	if err != nil && !errors.Is(err, wallet.ErrSecurityLocked) && !errors.Is(err, wallet.ErrWalletNotConfigured) {
		slog.Warn("[cryptopay] solana outflow authorization check error", "sig", outflow.Signature, "error", rpc.SafeError(err))
		return err
	}
	slog.Error("[cryptopay] unauthorized solana deposit outflow detected; locking wallet security",
		"sig", outflow.Signature, "from", outflow.From, "to", outflow.To, "token", outflow.Token, "amount", outflow.Amount.String())
	return s.lockOnOutflow(ctx, ChainSolana, outflow.Signature)
}

// Close stops this facade's loops; it never clears a persistent security lock.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	if s.configCancel != nil {
		s.configCancel()
	}
	configDone := s.configDone
	s.mu.Unlock()
	// Never wait while holding mu: the watcher may be inside reload.
	if configDone != nil {
		<-configDone
	}
	s.mu.Lock()
	discoveryCancel := s.discoveryCancel
	s.discoveryCancel = nil
	discoveryDone := s.discoveryDone
	s.discoveryDone = nil
	if discoveryCancel != nil {
		discoveryCancel()
	}
	if s.securityCancel != nil {
		s.securityCancel()
		s.securityCancel = nil
	}
	nativeDone := s.stopNativePollerLocked()
	maintCancel := s.maintCancel
	s.maintCancel = nil
	maintDone := s.maintDone
	s.maintDone = nil
	if maintCancel != nil {
		maintCancel()
	}
	w := s.worker
	s.worker = nil
	sw := s.solanaWorker
	s.solanaWorker = nil
	autoGas := s.autoGas
	s.autoGas = nil
	fwdSigner := s.forwarderSigner
	s.forwarderSigner = nil
	s.mu.Unlock()
	// Wait for background loops only after releasing s.mu so loops that take
	// s.mu.RLock (e.g. refreshAutomaticRPC) cannot deadlock shutdown.
	for _, done := range []chan struct{}{discoveryDone, nativeDone, maintDone} {
		if done != nil {
			<-done
		}
	}
	if fwdSigner != nil {
		fwdSigner.Close()
	}
	if autoGas != nil {
		autoGas.Stop()
	}
	if w != nil {
		w.Stop()
	}
	if sw != nil {
		sw.Stop()
	}
	if closer, ok := s.creditor.(interface{ Close() }); ok {
		closer.Close()
	}
	if s.wallet != nil {
		s.wallet.Close()
	}
	// The notification dispatcher owns a background worker; close it so the
	// process can exit promptly. Closing twice is safe.
	s.eventsMu.RLock()
	notifier := s.events
	s.eventsMu.RUnlock()
	if closer, ok := notifier.(interface{ Close() }); ok {
		closer.Close()
	}
}
