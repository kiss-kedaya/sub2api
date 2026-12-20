package cryptopay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/sweeper"
	"github.com/ethereum/go-ethereum/common"
)

const (
	ForwarderModeHDEOA            = "hd_eoa"
	ForwarderModeCreate2Forwarder = "create2_forwarder"

	ForwarderChainStateVerified     = "verified"
	ForwarderChainStateMismatch     = "mismatch"
	ForwarderChainStatePaused       = "paused"
	ForwarderChainStateUnconfigured = "unconfigured"
	ForwarderChainStateRPCError     = "rpc_error"

	forwarderStatusProbeTimeout = 5 * time.Second
)

// ForwarderChainStatus reports per-EVM-chain on-chain Hub verification state.
// Contains strictly public on-chain contract metadata (zero secrets).
type ForwarderChainStatus struct {
	Chain               string `json:"chain"`
	HubAddress          string `json:"hub_address"`
	Status              string `json:"status"`
	Verified            bool   `json:"verified"`
	Paused              bool   `json:"paused"`
	OperatorAuthorized  bool   `json:"operator_authorized"`
	OnChainTreasury     string `json:"on_chain_treasury,omitempty"`
	OnChainInitCodeHash string `json:"on_chain_init_code_hash,omitempty"`
	Error               string `json:"error,omitempty"`
}

// ForwarderStatus is the read-only admin status DTO for CREATE2 forwarder mode.
// Exposes ONLY public contract/operator addresses and counts — NEVER private keys.
type ForwarderStatus struct {
	Enabled            bool                   `json:"enabled"`
	Mode               string                 `json:"mode"`
	Treasury           string                 `json:"treasury"`
	InitCodeHash       string                 `json:"init_code_hash"`
	OperatorConfigured bool                   `json:"operator_configured"`
	OperatorAddress    string                 `json:"operator_address"`
	LegacyHDEOACount   int64                  `json:"legacy_hd_eoa_count"`
	ForwarderCount     int64                  `json:"forwarder_count"`
	Chains             []ForwarderChainStatus `json:"chains"`
}

func allowedHubsByChainID(cfg CryptoConfig) map[int64]common.Address {
	if cfg.EVMForwarder == nil || len(cfg.EVMForwarder.HubAddresses) == 0 {
		return nil
	}
	out := make(map[int64]common.Address, len(cfg.EVMForwarder.HubAddresses))
	for chain, rawHub := range cfg.EVMForwarder.HubAddresses {
		if !IsEVMChain(chain) || !validEVMAddress(rawHub) {
			continue
		}
		if chainID := sweeper.ChainIDs[chain]; chainID > 0 {
			out[chainID] = common.HexToAddress(rawHub)
		}
	}
	return out
}

// initForwarderSignerLocked initializes or updates the gas-only OperatorSigner
// from CRYPTO_FORWARDER_OPERATOR_KEY. Caller holds s.mu.
func (s *Service) initForwarderSignerLocked(cfg CryptoConfig) {
	allowed := allowedHubsByChainID(cfg)
	if s.forwarderSigner != nil {
		s.forwarderSigner.SetAllowedHubs(allowed)
		return
	}
	signer, err := forwarder.NewOperatorSignerFromEnv(allowed)
	if err != nil {
		slog.Warn("[cryptopay] forwarder operator key invalid; forwarder sweeping disabled", "error", err.Error())
		return
	}
	s.forwarderSigner = signer
}

// buildForwarderRuntimeLocked always returns a non-nil ForwarderRuntime so
// Planner, Executor, Reconcile, Recovery, and SweptAudit ALWAYS inspect
// crypto_address_pool.address_kind and fail closed on create2_forwarder rows
// even when evm_forwarder is disabled or CRYPTO_FORWARDER_OPERATOR_KEY is unset.
// Caller holds s.mu.
// forwarderValidatorSnapshot is an immutable, lock-free view of the configured
// CREATE2 hub addresses and initCodeHash used by wallet.Manager callbacks
// while holding wallet.Manager.mu (calling Service.Config() there would
// re-enter wallet.SecurityLocked() and deadlock on m.mu).
type forwarderValidatorSnapshot struct {
	initHash common.Hash
	hubs     []common.Address
}

func snapshotForwarderValidator(cfg CryptoConfig) *forwarderValidatorSnapshot {
	if cfg.EVMForwarder == nil || !validBytes32Hex(cfg.EVMForwarder.InitCodeHash) {
		return nil
	}
	hubs := make([]common.Address, 0, len(cfg.EVMForwarder.HubAddresses))
	for chain, rawHub := range cfg.EVMForwarder.HubAddresses {
		if !IsEVMChain(chain) || !validEVMAddress(rawHub) {
			continue
		}
		hubs = append(hubs, common.HexToAddress(rawHub))
	}
	if len(hubs) == 0 {
		return nil
	}
	return &forwarderValidatorSnapshot{
		initHash: common.HexToHash(cfg.EVMForwarder.InitCodeHash),
		hubs:     hubs,
	}
}

func (s *Service) buildForwarderRuntimeLocked(cfg CryptoConfig) *sweeper.ForwarderRuntime {
	s.forwarderValidator.Store(snapshotForwarderValidator(cfg))
	rt := &sweeper.ForwarderRuntime{
		Enabled: cfg.EVMForwarderEnabled(),
		Signer:  s.forwarderSigner,
	}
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
		Hub:          hub,
		InitCodeHash: cfg.EVMForwarder.InitCodeHash,
	}, nil
}

// validateForwarderAddress checks whether an EVM (index, address) pair matches
// the cryptographic CREATE2 prediction for any configured Hub and InitCodeHash.
// Used by wallet.Manager security snapshot & assignment checks so valid
// forwarder rows never trigger false tampering locks while rogue DB edits still fail closed.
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
	for _, hub := range snap.hubs {
		if forwarder.PredictDepositAddress(hub, salt, snap.initHash) == want {
			return true
		}
	}
	return false
}

// isForwarderPoolAddress reports whether an EVM address in crypto_address_pool
// has address_kind = 'create2_forwarder' (used by auto_gas to skip per-address gas top-ups).
func (s *Service) isForwarderPoolAddress(ctx context.Context, address string) bool {
	if s == nil || s.db == nil || !common.IsHexAddress(address) {
		return false
	}
	var kind string
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(address_kind, 'hd_eoa')
		   FROM crypto_address_pool
		  WHERE chain_family = 'evm' AND lower(address) = lower($1)
		  LIMIT 1`, address).Scan(&kind)
	return err == nil && kind == forwarder.AddressKindCreate2Forwarder
}

// ForwarderStatus returns the read-only CREATE2 forwarder status across all 7
// EVM chains. Probes configured hubs in parallel with bounded timeouts and
// exposes ONLY public addresses and verification booleans (zero private keys).
func (s *Service) ForwarderStatus(ctx context.Context) (*ForwarderStatus, error) {
	cfg := s.Config()
	out := &ForwarderStatus{
		Enabled: cfg.EVMForwarderEnabled(),
		Mode:    ForwarderModeHDEOA,
		Chains:  make([]ForwarderChainStatus, len(evmChains)),
	}
	if out.Enabled {
		out.Mode = ForwarderModeCreate2Forwarder
	}
	if cfg.EVMForwarder != nil {
		out.Treasury = cfg.EVMForwarder.Treasury
		out.InitCodeHash = cfg.EVMForwarder.InitCodeHash
	}

	var operatorAddr common.Address
	s.mu.RLock()
	signer := s.forwarderSigner
	pools := make(map[string]*rpc.Pool, len(s.pools))
	for k, v := range s.pools {
		pools[k] = v
	}
	addrSvc := s.addresses
	s.mu.RUnlock()

	if signer != nil {
		operatorAddr = signer.Address()
		out.OperatorConfigured = operatorAddr != (common.Address{})
		if out.OperatorConfigured {
			out.OperatorAddress = operatorAddr.Hex()
		}
	} else if probeSigner, err := forwarder.NewOperatorSignerFromEnv(nil); err == nil && probeSigner != nil {
		operatorAddr = probeSigner.Address()
		probeSigner.Close()
		out.OperatorConfigured = operatorAddr != (common.Address{})
		if out.OperatorConfigured {
			out.OperatorAddress = operatorAddr.Hex()
		}
	}

	if addrSvc != nil {
		if hdCount, fwdCount, err := addrSvc.CountEVMByKind(ctx); err == nil {
			out.LegacyHDEOACount = hdCount
			out.ForwarderCount = fwdCount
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
			// Build a temporary probe pool from saved RPC config if the channel/chain is not currently running.
			if rawRPC := strings.TrimSpace(cfg.RPC[chain]); rawRPC != "" {
				pool = rpc.NewPool(rawRPC)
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
			out.Chains[idx] = probeForwarderChainStatus(probeCtx, ch, hub, p, expectedTreasury, expectedInitHash, operatorAddr, out.OperatorConfigured)
		}(i, chain, hubAddr, pool)
	}
	wg.Wait()
	return out, nil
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
		st.Status = ForwarderChainStateMismatch
		st.Error = "operator key is not configured on server"
	case !info.OperatorAuthorized:
		st.Status = ForwarderChainStateMismatch
		st.Error = "configured operator address is not authorized on hub"
	default:
		st.Status = ForwarderChainStateVerified
		st.Verified = true
	}
	return st
}
