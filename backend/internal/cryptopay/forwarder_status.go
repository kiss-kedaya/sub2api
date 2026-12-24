package cryptopay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/sweeper"
	"github.com/ethereum/go-ethereum/common"
	"golang.org/x/sync/singleflight"
)

const (
	ForwarderModeHDEOA            = "hd_eoa"
	ForwarderModeCreate2Forwarder = "create2_forwarder"

	ForwarderChainStateVerified     = "verified"
	ForwarderChainStateMismatch     = "mismatch"
	ForwarderChainStatePaused       = "paused"
	ForwarderChainStateUnconfigured = "unconfigured"
	ForwarderChainStateRPCError     = "rpc_error"

	forwarderStatusProbeTimeout    = 5 * time.Second
	forwarderStatusFlightTimeout   = 10 * time.Second
	forwarderStatusCacheTTL        = 30 * time.Second
	forwarderStatusCacheMaxEntries = 8
)

// ForwarderChainStatus reports per-EVM-chain on-chain Hub verification state.
// Contains strictly public on-chain contract metadata (zero secrets).
type ForwarderChainStatus struct {
	Chain                         string  `json:"chain"`
	HubAddress                    string  `json:"hub_address"`
	Status                        string  `json:"status"`
	Verified                      bool    `json:"verified"`
	Paused                        bool    `json:"paused"`
	OperatorAuthorized            bool    `json:"operator_authorized"`
	OnChainTreasury               string  `json:"on_chain_treasury,omitempty"`
	OnChainInitCodeHash           string  `json:"on_chain_init_code_hash,omitempty"`
	HubVersion                    int     `json:"hub_version,omitempty"`
	Implementation                string  `json:"implementation,omitempty"`
	GovernanceDelaySeconds        *uint64 `json:"governance_delay_seconds,omitempty"`
	PendingTreasury               string  `json:"pending_treasury,omitempty"`
	TreasuryEffectiveAt           uint64  `json:"treasury_effective_at,omitempty"`
	PendingImplementation         string  `json:"pending_implementation,omitempty"`
	UpgradeEffectiveAt            uint64  `json:"upgrade_effective_at,omitempty"`
	GovernanceDelayPending        bool    `json:"governance_delay_pending,omitempty"`
	PendingGovernanceDelaySeconds *uint64 `json:"pending_governance_delay_seconds,omitempty"`
	GovernanceDelayEffectiveAt    uint64  `json:"governance_delay_effective_at,omitempty"`
	PendingOwner                  string  `json:"pending_owner,omitempty"`
	OwnershipEffectiveAt          uint64  `json:"ownership_effective_at,omitempty"`
	TimelockWarning               string  `json:"timelock_warning,omitempty"`
	Error                         string  `json:"error,omitempty"`
}

// ForwarderStatus is the read-only admin status DTO for CREATE2 forwarder mode.
// Exposes ONLY public contract/operator addresses and counts — NEVER private keys.
type ForwarderStatus struct {
	Enabled            bool                   `json:"enabled"`
	Mode               string                 `json:"mode"`
	Treasury           string                 `json:"treasury"`
	InitCodeHash       string                 `json:"init_code_hash"`
	EnvPinned          bool                   `json:"env_pinned"`
	RetiredHubsCount   int                    `json:"retired_hubs_count"`
	IsCryptoWorker     bool                   `json:"is_crypto_worker"`
	OperatorConfigured bool                   `json:"operator_configured"`
	OperatorAddress    string                 `json:"operator_address"`
	LegacyHDEOACount   int64                  `json:"legacy_hd_eoa_count"`
	ForwarderCount     int64                  `json:"forwarder_count"`
	Chains             []ForwarderChainStatus `json:"chains"`
}

func allowedHubsByChainID(cfg CryptoConfig) map[int64][]common.Address {
	if cfg.EVMForwarder == nil {
		return nil
	}
	out := make(map[int64][]common.Address, len(evmChains))
	addHub := func(chain, rawHub string) {
		if !IsEVMChain(chain) || !validEVMAddress(rawHub) {
			return
		}
		chainID := sweeper.ChainIDs[chain]
		if chainID <= 0 {
			return
		}
		addr := common.HexToAddress(rawHub)
		for _, existing := range out[chainID] {
			if existing == addr {
				return
			}
		}
		out[chainID] = append(out[chainID], addr)
	}
	for _, chain := range evmChains {
		if rawHub := cfg.EVMForwarder.HubAddresses[chain]; rawHub != "" {
			addHub(chain, rawHub)
		}
	}
	for _, rh := range cfg.EVMForwarder.RetiredHubs {
		for _, chain := range evmChains {
			if rawHub := rh.HubAddresses[chain]; rawHub != "" {
				addHub(chain, rawHub)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Service) peekVaultHotEVMAddress(ctx context.Context) (string, error) {
	if s == nil || s.wallet == nil {
		return "", nil
	}
	peekCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addr, err := s.wallet.PeekHotEVMAddress(peekCtx)
	return strings.TrimSpace(addr), err
}

// initForwarderSignerLocked initializes or updates the gas-only OperatorSigner
// from CRYPTO_FORWARDER_OPERATOR_KEY. Fails closed if the operator key reuses
// the Mode 1 vault hot gas wallet address or if the vault hot wallet identity
// cannot be verified. Caller holds s.mu.
func (s *Service) initForwarderSignerLocked(cfg CryptoConfig) {
	allowed := allowedHubsByChainID(cfg)
	hotEVM, peekErr := s.peekVaultHotEVMAddress(context.Background())
	if peekErr != nil {
		slog.Error("[cryptopay] forwarder operator key refused: unable to verify Mode 1 vault hot gas wallet identity",
			"error", peekErr.Error())
		if s.forwarderSigner != nil {
			s.forwarderSigner.Close()
			s.forwarderSigner = nil
		}
		return
	}
	if s.forwarderSigner != nil {
		if hotEVM != "" && strings.EqualFold(s.forwarderSigner.Address().Hex(), hotEVM) {
			slog.Error("[cryptopay] forwarder operator key refused: matches Mode 1 vault hot gas wallet; configure an independent gas-only operator key",
				"address", s.forwarderSigner.Address().Hex())
			s.forwarderSigner.Close()
			s.forwarderSigner = nil
			return
		}
		s.forwarderSigner.SetAllowedHubs(allowed)
		return
	}
	signer, err := forwarder.NewOperatorSignerFromEnv(allowed)
	if err != nil {
		slog.Warn("[cryptopay] forwarder operator key invalid; forwarder sweeping disabled", "error", err.Error())
		return
	}
	if signer == nil {
		return
	}
	if hotEVM != "" && strings.EqualFold(signer.Address().Hex(), hotEVM) {
		slog.Error("[cryptopay] forwarder operator key refused: matches Mode 1 vault hot gas wallet; configure an independent gas-only operator key",
			"address", signer.Address().Hex())
		signer.Close()
		s.forwarderSigner = nil
		return
	}
	s.forwarderSigner = signer
}

type forwarderValidatorEntry struct {
	chainID  int64
	hub      common.Address
	initHash common.Hash
	treasury common.Address
}

// forwarderValidatorSnapshot is an immutable, lock-free view of all configured
// CREATE2 active + retired hubs, initCodeHashes, and treasuries used by
// wallet.Manager callbacks without re-entering Service.Config() / m.mu.
//
// outflowEntries holds historical/retired treasuries paired strictly with the
// active Hub + InitCodeHash so authorizeForwarderOutflow accepts pre-rotation
// sweeps re-observed by recent_replay after a v2 Hub cold-treasury rotation
// (A -> B), while matchHubSpec and VerifyHubOnChain remain 100% bound to the
// active Treasury.
type forwarderValidatorSnapshot struct {
	entries        []forwarderValidatorEntry
	outflowEntries []forwarderValidatorEntry
}

func snapshotForwarderValidator(cfg CryptoConfig) *forwarderValidatorSnapshot {
	if cfg.EVMForwarder == nil {
		return nil
	}
	var entries []forwarderValidatorEntry
	seen := make(map[forwarderValidatorEntry]struct{})
	addSet := func(dst *[]forwarderValidatorEntry, seenMap map[forwarderValidatorEntry]struct{}, hubs map[string]string, initHashHex, treasuryHex string) {
		if !validBytes32Hex(initHashHex) || len(hubs) == 0 {
			return
		}
		initHash := common.HexToHash(initHashHex)
		var treasury common.Address
		if validEVMAddress(treasuryHex) {
			treasury = common.HexToAddress(treasuryHex)
		}
		for _, chain := range evmChains {
			rawHub := strings.TrimSpace(hubs[chain])
			if !validEVMAddress(rawHub) {
				continue
			}
			entry := forwarderValidatorEntry{
				chainID:  sweeper.ChainIDs[chain],
				hub:      common.HexToAddress(rawHub),
				initHash: initHash,
				treasury: treasury,
			}
			if _, dup := seenMap[entry]; dup {
				continue
			}
			seenMap[entry] = struct{}{}
			*dst = append(*dst, entry)
		}
	}
	addSet(&entries, seen, cfg.EVMForwarder.HubAddresses, cfg.EVMForwarder.InitCodeHash, cfg.EVMForwarder.Treasury)
	for _, rh := range cfg.EVMForwarder.RetiredHubs {
		addSet(&entries, seen, rh.HubAddresses, rh.InitCodeHash, rh.Treasury)
	}
	var outflowEntries []forwarderValidatorEntry
	if len(cfg.EVMForwarder.RetiredTreasuries) > 0 {
		seenOutflow := make(map[forwarderValidatorEntry]struct{})
		for _, retiredTreasury := range cfg.EVMForwarder.RetiredTreasuries {
			if !validEVMAddress(retiredTreasury) {
				continue
			}
			addSet(&outflowEntries, seenOutflow, cfg.EVMForwarder.HubAddresses, cfg.EVMForwarder.InitCodeHash, retiredTreasury)
		}
	}
	if len(entries) == 0 && len(outflowEntries) == 0 {
		return nil
	}
	return &forwarderValidatorSnapshot{
		entries:        entries,
		outflowEntries: outflowEntries,
	}
}

// refreshForwarderValidator publishes an immutable CREATE2 validator snapshot
// covering active + retired (including env-pinned) hubs. Safe to call without
// holding s.mu or wallet.Manager.mu.
func (s *Service) refreshForwarderValidator(cfg CryptoConfig) {
	if s == nil {
		return
	}
	s.forwarderValidator.Store(snapshotForwarderValidator(cfg))
}

func (s *Service) buildForwarderRuntimeLocked(cfg CryptoConfig) *sweeper.ForwarderRuntime {
	s.refreshForwarderValidator(cfg)
	rt := &sweeper.ForwarderRuntime{
		Enabled: cfg.EVMForwarderEnabled(),
		Signer:  s.forwarderSigner,
	}
	rt.CopyProtectionStateFrom(s.forwarderRuntime)
	s.forwarderRuntime = rt
	fc := cfg.EVMForwarder
	if fc == nil {
		return rt
	}
	if validEVMAddress(fc.Treasury) {
		rt.Treasury = common.HexToAddress(fc.Treasury)
	}
	if validBytes32Hex(fc.InitCodeHash) {
		rt.InitCodeHash = common.HexToHash(fc.InitCodeHash)
	}
	if len(fc.HubAddresses) > 0 {
		hubs := make(map[string]common.Address, len(fc.HubAddresses))
		for chain, rawHub := range fc.HubAddresses {
			if IsEVMChain(chain) && validEVMAddress(rawHub) {
				hubs[chain] = common.HexToAddress(rawHub)
			}
		}
		if len(hubs) > 0 {
			rt.Hubs = hubs
		}
	}
	if len(fc.RetiredHubs) > 0 {
		retired := make([]sweeper.ForwarderHubSpec, 0, len(fc.RetiredHubs))
		for _, rh := range fc.RetiredHubs {
			if !validEVMAddress(rh.Treasury) || !validBytes32Hex(rh.InitCodeHash) || len(rh.HubAddresses) == 0 {
				continue
			}
			hubs := make(map[string]common.Address, len(rh.HubAddresses))
			for chain, rawHub := range rh.HubAddresses {
				if IsEVMChain(chain) && validEVMAddress(rawHub) {
					hubs[chain] = common.HexToAddress(rawHub)
				}
			}
			if len(hubs) == 0 {
				continue
			}
			retired = append(retired, sweeper.ForwarderHubSpec{
				Treasury:     common.HexToAddress(rh.Treasury),
				Hubs:         hubs,
				InitCodeHash: common.HexToHash(rh.InitCodeHash),
			})
		}
		if len(retired) > 0 {
			rt.RetiredHubs = retired
		}
	}
	if len(fc.AllowedTokens) > 0 {
		allowedTokens := make(map[string][]common.Address, len(fc.AllowedTokens))
		for chain, list := range fc.AllowedTokens {
			if !IsEVMChain(chain) {
				continue
			}
			addrs := make([]common.Address, 0, len(list))
			for _, rawTok := range list {
				if validEVMAddress(rawTok) {
					addrs = append(addrs, common.HexToAddress(rawTok))
				}
			}
			if len(addrs) > 0 {
				allowedTokens[chain] = addrs
			}
		}
		if len(allowedTokens) > 0 {
			rt.AllowedTokens = allowedTokens
		}
	}
	return rt
}

func (s *Service) forwarderSweepAvailable() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	enabled := s.config.EVMForwarderEnabled()
	signer := s.forwarderSigner
	s.mu.RUnlock()
	return enabled && signer != nil
}

// forwarderPoolSpec supplies the active CREATE2 forwarder allocation parameters
// to addresses.Service. Returns (nil, nil) when forwarder mode is disabled.
func (s *Service) forwarderPoolSpec() (*addresses.ForwarderPoolSpec, error) {
	if s == nil {
		return nil, nil
	}
	cfg := s.Config()
	if !cfg.EVMForwarderEnabled() {
		return nil, nil
	}
	hub, err := cfg.ForwarderAllocationHub()
	if err != nil {
		return nil, err
	}
	if !validBytes32Hex(cfg.EVMForwarder.InitCodeHash) {
		return nil, fmt.Errorf("crypto config: evm_forwarder.init_code_hash is invalid")
	}
	return &addresses.ForwarderPoolSpec{
		Hub:              hub,
		InitCodeHash:     cfg.EVMForwarder.InitCodeHash,
		AutoRotateLegacy: cfg.EVMForwarder.AutoRotateLegacyEnabled(),
	}, nil
}

// validateForwarderAddress checks whether an EVM (index, address) pair matches
// the cryptographic CREATE2 prediction for any configured active or retired Hub
// and InitCodeHash. Used by wallet.Manager security snapshot & assignment checks
// so valid forwarder rows never trigger false tampering locks while rogue DB edits
// still fail closed.
func (s *Service) validateForwarderAddress(index int64, address string) bool {
	if s == nil || index < 0 || !common.IsHexAddress(address) {
		return false
	}
	snap := s.forwarderValidator.Load()
	if snap == nil {
		return false
	}
	salt := forwarder.SaltFromIndex(uint64(index))
	want := common.HexToAddress(address)
	type hubInitKey struct {
		hub      common.Address
		initHash common.Hash
	}
	checked := make(map[hubInitKey]struct{}, len(snap.entries))
	for _, entry := range snap.entries {
		key := hubInitKey{hub: entry.hub, initHash: entry.initHash}
		if _, dup := checked[key]; dup {
			continue
		}
		checked[key] = struct{}{}
		if forwarder.PredictDepositAddress(entry.hub, salt, entry.initHash) == want {
			return true
		}
	}
	return false
}

// authorizeForwarderOutflow is the fail-closed wallet.Manager callback invoked
// (after m.mu is released) when an observed EVM token outflow has no Mode 1
// crypto_signer_audit(op='sign_evm') row. It returns true ONLY when:
//  1. `from` is a `create2_forwarder` row in `crypto_address_pool` whose
//     (derivation_index, address, forwarder_hub, forwarder_init_code_hash)
//     cryptographically matches PredictDepositAddress(hub, SaltFromIndex(index), initCodeHash)
//     AND (hub, initCodeHash) matches a configured active or retired Hub for chainID;
//  2. `to` equals that verified Hub's configured Treasury (case-insensitive);
//  3. `from`, `to`, `token`, `txHash` are valid non-empty inputs (and Mode 1
//     hd_eoa rows ALWAYS return false).
//
// recheckForwarderHotWalletConflict re-evaluates the Mode 3 operator signer
// against the Mode 1 hot gas wallet address after runtime wallet initialization
// or hot-seed import, immediately revoking a conflicting signer.
func (s *Service) recheckForwarderHotWalletConflict() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cfg := s.config
	s.initForwarderSignerLocked(cfg)
	fwdRT := s.buildForwarderRuntimeLocked(cfg)
	if s.planner != nil {
		s.planner.SetForwarder(fwdRT)
	}
	if s.executor != nil {
		s.executor.SetForwarder(fwdRT)
	}
	s.forwarderStatus.invalidateForConfig(cfg, s.pools)
	s.mu.Unlock()
}

// syncForwarderValidatorFromStore refreshes s.forwarderValidator from the
// latest persisted/env-pinned config without taking sweepMu or s.mu, so
// multi-node / disabled-background-job / long-sweep paths never inspect
// create2_forwarder rows with a nil or stale validator snapshot.
func (s *Service) syncForwarderValidatorFromStore(ctx context.Context) {
	if s == nil || s.settings == nil {
		return
	}
	cfg, err := LoadConfig(ctx, s.settings)
	if err != nil {
		return
	}
	s.refreshForwarderValidator(cfg)
}

func (s *Service) authorizeForwarderOutflow(ctx context.Context, chainID int64, from, to, token, txHash string) (bool, bool, error) {
	if s == nil || s.db == nil || chainID <= 0 {
		return false, false, nil
	}
	if !validEVMAddress(from) || !validEVMAddress(to) || strings.EqualFold(strings.TrimSpace(from), strings.TrimSpace(to)) {
		return false, false, nil
	}
	if strings.TrimSpace(token) == "" || strings.TrimSpace(txHash) == "" {
		return false, false, nil
	}
	s.syncForwarderValidatorFromStore(ctx)
	var (
		derivationIndex int64
		addressKind     string
		saltHex         string
		hubHex          string
		initHashHex     string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT derivation_index,
		        COALESCE(address_kind, 'hd_eoa'),
		        COALESCE(forwarder_salt, ''),
		        COALESCE(forwarder_hub, ''),
		        COALESCE(forwarder_init_code_hash, '')
		   FROM crypto_address_pool
		  WHERE chain_family = 'evm'
		    AND lower(address) = lower($1)
		  LIMIT 1`,
		strings.TrimSpace(from)).Scan(&derivationIndex, &addressKind, &saltHex, &hubHex, &initHashHex)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	// Mode 1 hd_eoa rows MUST strictly require crypto_signer_audit(op='sign_evm').
	if addressKind != addresses.AddressKindCreate2Forwarder {
		return false, false, nil
	}
	snap := s.forwarderValidator.Load()
	if snap == nil || (len(snap.entries) == 0 && len(snap.outflowEntries) == 0) {
		return true, false, nil
	}
	if derivationIndex < 0 || !validEVMAddress(hubHex) || !validBytes32Hex(initHashHex) {
		return true, false, nil
	}
	salt := forwarder.SaltFromIndex(uint64(derivationIndex))
	if trimmedSalt := strings.TrimSpace(saltHex); trimmedSalt != "" && !strings.EqualFold(trimmedSalt, salt.Hex()) {
		return true, false, nil
	}
	hub := common.HexToAddress(hubHex)
	initHash := common.HexToHash(initHashHex)
	if forwarder.PredictDepositAddress(hub, salt, initHash) != common.HexToAddress(from) {
		return true, false, nil
	}
	toAddr := common.HexToAddress(to)
	for _, entry := range snap.entries {
		if entry.chainID == chainID && entry.hub == hub && entry.initHash == initHash &&
			entry.treasury != (common.Address{}) && entry.treasury == toAddr {
			return true, true, nil
		}
	}
	for _, entry := range snap.outflowEntries {
		if entry.chainID == chainID && entry.hub == hub && entry.initHash == initHash &&
			entry.treasury != (common.Address{}) && entry.treasury == toAddr {
			return true, true, nil
		}
	}
	return true, false, nil
}

type forwarderStatusCacheEntry struct {
	status   *ForwarderStatus
	cachedAt time.Time
}

type forwarderProbePoolEntry struct {
	rawRPC string
	pool   *rpc.Pool
}

type forwarderChainProbeFunc func(
	ctx context.Context,
	chain string,
	hub common.Address,
	pool forwarder.ChainCaller,
	expectedTreasury common.Address,
	expectedInitHash common.Hash,
	operatorAddr common.Address,
	operatorConfigured bool,
	isCryptoWorker bool,
) ForwarderChainStatus

// forwarderStatusCache holds bounded TTL cache, singleflight deduplication, and
// reusable non-worker probe RPC pools for Service.ForwarderStatus. Zero value is
// ready to use.
type forwarderStatusCache struct {
	mu         sync.Mutex
	entries    map[string]forwarderStatusCacheEntry
	generation uint64
	probePools map[string]*forwarderProbePoolEntry
	flights    singleflight.Group

	// Test seams (zero value uses production defaults).
	now          func() time.Time
	probeChainFn forwarderChainProbeFunc
	newPoolFn    func(rawRPC string) *rpc.Pool
}

func (c *forwarderStatusCache) currentTime() time.Time {
	if c == nil {
		return time.Now()
	}
	c.mu.Lock()
	nowFn := c.now
	c.mu.Unlock()
	if nowFn != nil {
		return nowFn()
	}
	return time.Now()
}

func (c *forwarderStatusCache) currentGeneration() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

func (c *forwarderStatusCache) probeFn() forwarderChainProbeFunc {
	if c != nil {
		c.mu.Lock()
		fn := c.probeChainFn
		c.mu.Unlock()
		if fn != nil {
			return fn
		}
	}
	return probeForwarderChainStatus
}

func (c *forwarderStatusCache) get(key string, now time.Time) (*ForwarderStatus, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if now.Sub(entry.cachedAt) >= forwarderStatusCacheTTL {
		delete(c.entries, key)
		return nil, false
	}
	return cloneForwarderStatus(entry.status), true
}

func (c *forwarderStatusCache) put(key string, gen uint64, status *ForwarderStatus, now time.Time) {
	if c == nil || key == "" || hasForwarderStatusRPCError(status) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation != gen {
		return
	}
	if c.entries == nil {
		c.entries = make(map[string]forwarderStatusCacheEntry, forwarderStatusCacheMaxEntries)
	}
	for k, existing := range c.entries {
		if now.Sub(existing.cachedAt) >= forwarderStatusCacheTTL {
			delete(c.entries, k)
		}
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= forwarderStatusCacheMaxEntries {
		var oldestKey string
		var oldestAt time.Time
		first := true
		for k, existing := range c.entries {
			if first || existing.cachedAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = existing.cachedAt
				first = false
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = forwarderStatusCacheEntry{
		status:   cloneForwarderStatus(status),
		cachedAt: now,
	}
}

func (c *forwarderStatusCache) delete(key string) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

func (c *forwarderStatusCache) invalidateForConfig(cfg CryptoConfig, activePools map[string]*rpc.Pool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	clear(c.entries)
	for chain, entry := range c.probePools {
		if entry == nil {
			delete(c.probePools, chain)
			continue
		}
		if activePools != nil && activePools[chain] != nil {
			delete(c.probePools, chain)
			continue
		}
		hubRaw := ""
		if cfg.EVMForwarder != nil {
			hubRaw = strings.TrimSpace(cfg.EVMForwarder.HubAddresses[chain])
		}
		rawRPC := strings.TrimSpace(cfg.RPC[chain])
		if hubRaw == "" || !validEVMAddress(hubRaw) || rawRPC == "" || entry.rawRPC != rawRPC {
			delete(c.probePools, chain)
		}
	}
}

func (c *forwarderStatusCache) probePoolFor(chain, rawRPC string, gen uint64) *rpc.Pool {
	trimmed := strings.TrimSpace(rawRPC)
	if trimmed == "" {
		return nil
	}
	c.mu.Lock()
	if entry := c.probePools[chain]; entry != nil && entry.rawRPC == trimmed && entry.pool != nil {
		pool := entry.pool
		c.mu.Unlock()
		return pool
	}
	newPool := c.newPoolFn
	c.mu.Unlock()

	if newPool == nil {
		newPool = rpc.NewPool
	}
	pool := newPool(trimmed)
	if pool == nil {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation != gen {
		return pool
	}
	if c.probePools == nil {
		c.probePools = make(map[string]*forwarderProbePoolEntry, len(evmChains))
	}
	if entry := c.probePools[chain]; entry != nil && entry.rawRPC == trimmed && entry.pool != nil {
		return entry.pool
	}
	c.probePools[chain] = &forwarderProbePoolEntry{
		rawRPC: trimmed,
		pool:   pool,
	}
	return pool
}

func cloneForwarderStatus(src *ForwarderStatus) *ForwarderStatus {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Chains != nil {
		cp.Chains = make([]ForwarderChainStatus, len(src.Chains))
		copy(cp.Chains, src.Chains)
		for i := range cp.Chains {
			if cp.Chains[i].GovernanceDelaySeconds != nil {
				v := *cp.Chains[i].GovernanceDelaySeconds
				cp.Chains[i].GovernanceDelaySeconds = &v
			}
			if cp.Chains[i].PendingGovernanceDelaySeconds != nil {
				v := *cp.Chains[i].PendingGovernanceDelaySeconds
				cp.Chains[i].PendingGovernanceDelaySeconds = &v
			}
		}
	}
	return &cp
}

func hasForwarderStatusRPCError(st *ForwarderStatus) bool {
	if st == nil {
		return true
	}
	for _, ch := range st.Chains {
		if ch.Status == ForwarderChainStateRPCError {
			return true
		}
	}
	return false
}

// ForwarderStatus returns the read-only CREATE2 forwarder status across all 7
// EVM chains. Results without RPC errors are cached for 30s and concurrent
// callers are coalesced via singleflight. Exposes ONLY public addresses and
// verification booleans (zero private keys).
func (s *Service) ForwarderStatus(ctx context.Context) (*ForwarderStatus, error) {
	return s.ForwarderStatusWithRefresh(ctx, false)
}

// ForwarderStatusWithRefresh returns the read-only CREATE2 forwarder status
// across all 7 EVM chains. When forceRefresh is true, the 30s TTL cache is
// bypassed so manual admin clicks immediately re-probe on-chain Hub state.
func (s *Service) ForwarderStatusWithRefresh(ctx context.Context, forceRefresh bool) (*ForwarderStatus, error) {
	if s == nil {
		return nil, errors.New("crypto service unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cfg := s.Config()
	isCryptoWorker := mode.InstanceEnabled()
	envPinned := ForwarderEnvPinned()

	var operatorAddr common.Address
	var operatorConfigured bool
	s.mu.RLock()
	fp := s.configFingerprint
	signer := s.forwarderSigner
	pools := make(map[string]*rpc.Pool, len(s.pools))
	for k, v := range s.pools {
		pools[k] = v
	}
	addrSvc := s.addresses
	s.mu.RUnlock()

	if fp == "" {
		if computed, fpErr := configFingerprint(cfg); fpErr == nil {
			fp = computed
		}
	}

	hotEVM, peekErr := s.peekVaultHotEVMAddress(ctx)
	if peekErr != nil {
		slog.Error("[cryptopay] forwarder status refused operator key: unable to verify Mode 1 vault hot gas wallet identity",
			"error", peekErr.Error())
	} else if signer != nil {
		addr := signer.Address()
		if hotEVM != "" && strings.EqualFold(addr.Hex(), hotEVM) {
			slog.Error("[cryptopay] forwarder status refused operator key matching Mode 1 vault hot gas wallet",
				"address", addr.Hex())
		} else if addr != (common.Address{}) {
			operatorAddr = addr
			operatorConfigured = true
		}
	} else if probeSigner, err := forwarder.NewOperatorSignerFromEnv(nil); err == nil && probeSigner != nil {
		addr := probeSigner.Address()
		probeSigner.Close()
		if hotEVM != "" && strings.EqualFold(addr.Hex(), hotEVM) {
			slog.Error("[cryptopay] forwarder status refused operator key matching Mode 1 vault hot gas wallet",
				"address", addr.Hex())
		} else if addr != (common.Address{}) {
			operatorAddr = addr
			operatorConfigured = true
		}
	}

	cacheKey := ""
	if fp != "" {
		cacheKey = fmt.Sprintf("%s|%s|%t|%t|%t|%t",
			fp,
			strings.ToLower(operatorAddr.Hex()),
			operatorConfigured,
			isCryptoWorker,
			envPinned,
			cfg.EVMForwarderEnabled(),
		)
	}

	if !forceRefresh && cacheKey != "" {
		if cached, ok := s.forwarderStatus.get(cacheKey, s.forwarderStatus.currentTime()); ok {
			return cached, nil
		}
	}

	flightKey := cacheKey
	if flightKey == "" {
		flightKey = "uncached"
	}
	if forceRefresh {
		flightKey = "refresh|" + flightKey
	}

	resCh := s.forwarderStatus.flights.DoChan(flightKey, func() (any, error) {
		if !forceRefresh && cacheKey != "" {
			if cached, ok := s.forwarderStatus.get(cacheKey, s.forwarderStatus.currentTime()); ok {
				return cached, nil
			}
		}
		gen := s.forwarderStatus.currentGeneration()
		// Decouple from a single caller's cancellation while preserving context
		// values so concurrent waiters sharing this flight are not aborted.
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), forwarderStatusFlightTimeout)
		defer cancel()

		out, countErr := s.buildForwarderStatus(
			flightCtx,
			cfg,
			pools,
			addrSvc,
			operatorAddr,
			operatorConfigured,
			isCryptoWorker,
			envPinned,
			gen,
		)
		if cacheKey != "" {
			if countErr == nil && !hasForwarderStatusRPCError(out) {
				s.forwarderStatus.put(cacheKey, gen, out, s.forwarderStatus.currentTime())
			} else if forceRefresh {
				s.forwarderStatus.delete(cacheKey)
			}
		}
		return out, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-resCh:
		if res.Err != nil {
			return nil, res.Err
		}
		st, _ := res.Val.(*ForwarderStatus)
		return cloneForwarderStatus(st), nil
	}
}

func (s *Service) buildForwarderStatus(
	ctx context.Context,
	cfg CryptoConfig,
	pools map[string]*rpc.Pool,
	addrSvc *addresses.Service,
	operatorAddr common.Address,
	operatorConfigured bool,
	isCryptoWorker bool,
	envPinned bool,
	gen uint64,
) (*ForwarderStatus, error) {
	out := &ForwarderStatus{
		Enabled:            cfg.EVMForwarderEnabled(),
		Mode:               ForwarderModeHDEOA,
		EnvPinned:          envPinned,
		IsCryptoWorker:     isCryptoWorker,
		OperatorConfigured: operatorConfigured,
		Chains:             make([]ForwarderChainStatus, len(evmChains)),
	}
	if operatorConfigured && operatorAddr != (common.Address{}) {
		out.OperatorAddress = operatorAddr.Hex()
	}
	if out.Enabled {
		out.Mode = ForwarderModeCreate2Forwarder
	}
	if cfg.EVMForwarder != nil {
		out.Treasury = cfg.EVMForwarder.Treasury
		out.InitCodeHash = cfg.EVMForwarder.InitCodeHash
		out.RetiredHubsCount = len(cfg.EVMForwarder.RetiredHubs)
	}

	var countErr error
	if addrSvc != nil {
		if hdCount, fwdCount, err := addrSvc.CountEVMByKind(ctx); err == nil {
			out.LegacyHDEOACount = hdCount
			out.ForwarderCount = fwdCount
		} else {
			countErr = err
		}
	}

	var expectedTreasury common.Address
	if validEVMAddress(out.Treasury) {
		expectedTreasury = common.HexToAddress(out.Treasury)
	}
	var expectedInitHash common.Hash
	if validBytes32Hex(out.InitCodeHash) {
		expectedInitHash = common.HexToHash(out.InitCodeHash)
	}

	probeFn := s.forwarderStatus.probeFn()
	var wg sync.WaitGroup
	for i, chain := range evmChains {
		hubRaw := ""
		if cfg.EVMForwarder != nil {
			hubRaw = strings.TrimSpace(cfg.EVMForwarder.HubAddresses[chain])
		}
		if hubRaw == "" || !validEVMAddress(hubRaw) {
			out.Chains[i] = ForwarderChainStatus{
				Chain:  chain,
				Status: ForwarderChainStateUnconfigured,
			}
			continue
		}
		hubAddr := common.HexToAddress(hubRaw)
		pool := pools[chain]
		if pool == nil {
			// Reuse a bounded per-chain probe pool keyed by (chain, rawRPC) so
			// non-worker nodes preserve endpoint health and 429 cooldown state.
			if rawRPC := strings.TrimSpace(cfg.RPC[chain]); rawRPC != "" {
				pool = s.forwarderStatus.probePoolFor(chain, rawRPC, gen)
			}
		}
		if pool == nil {
			out.Chains[i] = ForwarderChainStatus{
				Chain:      chain,
				HubAddress: strings.ToLower(hubAddr.Hex()),
				Status:     ForwarderChainStateRPCError,
				Error:      "no RPC endpoint configured for chain",
			}
			continue
		}

		wg.Add(1)
		go func(idx int, ch string, hub common.Address, p *rpc.Pool) {
			defer wg.Done()
			probeCtx, cancel := context.WithTimeout(ctx, forwarderStatusProbeTimeout)
			defer cancel()
			out.Chains[idx] = probeFn(probeCtx, ch, hub, p, expectedTreasury, expectedInitHash, operatorAddr, out.OperatorConfigured, isCryptoWorker)
		}(i, chain, hubAddr, pool)
	}
	wg.Wait()
	return out, countErr
}

func probeForwarderChainStatus(
	ctx context.Context,
	chain string,
	hub common.Address,
	pool forwarder.ChainCaller,
	expectedTreasury common.Address,
	expectedInitHash common.Hash,
	operatorAddr common.Address,
	operatorConfigured bool,
	isCryptoWorker bool,
) ForwarderChainStatus {
	st := ForwarderChainStatus{
		Chain:      chain,
		HubAddress: strings.ToLower(hub.Hex()),
	}
	info, err := forwarder.InspectHubOnChain(ctx, pool, hub, operatorAddr)
	if err != nil {
		if errors.Is(err, forwarder.ErrHubNoCode) {
			st.Status = ForwarderChainStateMismatch
			st.Error = "no contract bytecode deployed at hub address"
			return st
		}
		st.Status = ForwarderChainStateRPCError
		st.Error = rpc.SafeError(err)
		return st
	}
	if info.Treasury != (common.Address{}) {
		st.OnChainTreasury = strings.ToLower(info.Treasury.Hex())
	}
	if info.InitCodeHash != (common.Hash{}) {
		st.OnChainInitCodeHash = strings.ToLower(info.InitCodeHash.Hex())
	}
	st.HubVersion = info.HubVersion
	if info.HubVersion >= 2 {
		if info.Implementation != (common.Address{}) {
			st.Implementation = strings.ToLower(info.Implementation.Hex())
		}
		delay := info.GovernanceDelaySeconds
		st.GovernanceDelaySeconds = &delay
		var warnings []string
		if info.PendingTreasury != (common.Address{}) {
			st.PendingTreasury = strings.ToLower(info.PendingTreasury.Hex())
			st.TreasuryEffectiveAt = info.TreasuryEffectiveAt
			warnings = append(warnings, fmt.Sprintf("pending treasury change to %s (effective_at=%d)", st.PendingTreasury, st.TreasuryEffectiveAt))
		}
		if info.PendingImplementation != (common.Address{}) {
			st.PendingImplementation = strings.ToLower(info.PendingImplementation.Hex())
			st.UpgradeEffectiveAt = info.UpgradeEffectiveAt
			warnings = append(warnings, fmt.Sprintf("pending UUPS implementation upgrade to %s (effective_at=%d)", st.PendingImplementation, st.UpgradeEffectiveAt))
		}
		if info.GovernanceDelayPending {
			st.GovernanceDelayPending = true
			pendingDelay := info.PendingGovernanceDelaySeconds
			st.PendingGovernanceDelaySeconds = &pendingDelay
			st.GovernanceDelayEffectiveAt = info.GovernanceDelayEffectiveAt
			warnings = append(warnings, fmt.Sprintf("pending governance delay change to %ds (effective_at=%d)", pendingDelay, st.GovernanceDelayEffectiveAt))
		}
		if info.PendingOwner != (common.Address{}) {
			st.PendingOwner = strings.ToLower(info.PendingOwner.Hex())
			st.OwnershipEffectiveAt = info.OwnershipEffectiveAt
			if st.OwnershipEffectiveAt > 0 {
				warnings = append(warnings, fmt.Sprintf("pending ownership transfer to %s (effective_at=%d)", st.PendingOwner, st.OwnershipEffectiveAt))
			} else {
				warnings = append(warnings, fmt.Sprintf("pending ownership transfer to %s", st.PendingOwner))
			}
		}
		if len(warnings) > 0 {
			st.TimelockWarning = strings.Join(warnings, "; ")
		}
	}
	st.Paused = info.Paused
	st.OperatorAuthorized = operatorConfigured && info.OperatorAuthorized

	switch {
	case expectedTreasury == (common.Address{}) || info.Treasury != expectedTreasury:
		st.Status = ForwarderChainStateMismatch
		st.Error = "on-chain treasury does not match configured treasury"
	case info.Factory != hub:
		st.Status = ForwarderChainStateMismatch
		st.Error = "on-chain factory() does not match hub address"
	case info.InitCodeHash == (common.Hash{}) || (expectedInitHash != (common.Hash{}) && info.InitCodeHash != expectedInitHash):
		st.Status = ForwarderChainStateMismatch
		st.Error = "on-chain initCodeHash does not match configured hash"
	case !info.PredictionMatches:
		st.Status = ForwarderChainStateMismatch
		st.Error = "on-chain predictDepositAddress disagrees with local CREATE2"
	case info.Paused:
		st.Status = ForwarderChainStatePaused
		st.Error = "hub contract is paused on chain"
	case !operatorConfigured:
		if !isCryptoWorker {
			// Non-worker web/API gateway does not hold CRYPTO_FORWARDER_OPERATOR_KEY;
			// all public on-chain Hub invariants above have been verified.
			st.Status = ForwarderChainStateVerified
			st.Verified = true
		} else {
			st.Status = ForwarderChainStateMismatch
			st.Error = "operator key is not configured on server"
		}
	case !info.OperatorAuthorized:
		st.Status = ForwarderChainStateMismatch
		st.Error = "configured operator address is not authorized on hub"
	default:
		st.Status = ForwarderChainStateVerified
		st.Verified = true
	}
	return st
}
