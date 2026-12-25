package cryptopay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"log/slog"
	"maps"
	"math"
	"math/big"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/ledger"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/nativeprice"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/notify"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	solrpc "github.com/Wei-Shaw/sub2api/internal/cryptopay/solana"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/sweeper"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/wallet"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// TokenConfig is one watched asset on a chain. Symbol is display-only:
// crediting and sweeping key on Contract, and native coin uses the
// scanner.NativeToken sentinel in that field so it shares one key space with
// the ERC-20 contracts.
type TokenConfig struct {
	Contract string
	Decimals int
	Symbol   string
	// Native marks the chain's mainnet coin (ETH/BNB). It has no contract and
	// no Transfer event: the scanner finds it from transactions, and the
	// sweeper signs a plain value transfer instead of an ERC-20 transfer.
	Native bool
}

// PushNotifier delivers operator alerts. Implemented by the notify adapter;
// the narrow signature keeps this package free of a notify import.
type PushNotifier interface {
	PushToAdmins(ctx context.Context, title, body, group string) error
}

// SetPushNotifier wires operator alerts. Optional: nil stays silent.
func (s *Service) SetPushNotifier(p PushNotifier) {
	if s == nil {
		return
	}
	s.pushMu.Lock()
	s.push = p
	s.pushMu.Unlock()
}

func (s *Service) getPushNotifier() PushNotifier {
	if s == nil {
		return nil
	}
	s.pushMu.RLock()
	p := s.push
	s.pushMu.RUnlock()
	return p
}

// chainDisplayName renders a chain for a human-readable alert.
func chainDisplayName(chain string) string {
	switch chain {
	case ChainBSC:
		return "BSC"
	case ChainEthereum:
		return "Ethereum"
	case ChainPolygon:
		return "Polygon"
	case ChainPlasma:
		return "Plasma"
	case ChainArbitrum:
		return "Arbitrum"
	case ChainBase:
		return "Base"
	case ChainXLayer:
		return "X Layer"
	case ChainSolana:
		return "Solana"
	}
	return chain
}

// shortAddr keeps alerts readable; the full value is in the ledger.
func shortAddr(address string) string {
	if len(address) <= 14 {
		return address
	}
	return address[:8] + "…" + address[len(address)-6:]
}

// trimDecimalZeros renders a NUMERIC column value without the padding zeros
// NUMERIC(38,18) emits: "0.010000000000000000" -> "0.01", "10.000…" -> "10".
func trimDecimalZeros(value string) string {
	if !strings.Contains(value, ".") {
		return value
	}
	trimmed := strings.TrimRight(value, "0")
	return strings.TrimSuffix(trimmed, ".")
}

// toDisplayAmount renders raw units for an alert.
func toDisplayAmount(raw *big.Int, decimals int) string {
	if raw == nil {
		return "0"
	}
	if decimals <= 0 {
		return raw.String()
	}
	digits := raw.String()
	for len(digits) <= decimals {
		digits = "0" + digits
	}
	whole := digits[:len(digits)-decimals]
	frac := strings.TrimRight(digits[len(digits)-decimals:], "0")
	if frac == "" {
		return whole
	}
	return whole + "." + frac
}

// watchedTokens maps chain -> token contracts with decimals. Kept in code
// (not settings) because a wrong contract would credit the wrong asset;
// changing it should require a code review. Every contract below was
// EVM contracts are lowercase. Native
// USDC addresses follow developers.circle.com/stablecoins/usdc-contract-addresses.
// The previously accepted X Layer bridge remains explicit as USDC.e.
var watchedTokens = map[string][]TokenConfig{
	ChainEthereum: {
		// ETH is the chain's mainnet coin: no contract, 18 decimals, and it
		// arrives as a transaction value transfer rather than a Transfer log.
		{Contract: scanner.NativeToken, Decimals: 18, Symbol: "ETH", Native: true},
		{Contract: "0xdac17f958d2ee523a2206206994597c13d831ec7", Decimals: 6, Symbol: "USDT"},
		{Contract: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", Decimals: 6, Symbol: "USDC"},
	},
	ChainBSC: {
		// BNB is the chain's mainnet coin; USDT/USDC on BSC are 18-decimal
		// BEP-20 tokens whose contracts are unrelated to the native coin.
		{Contract: scanner.NativeToken, Decimals: 18, Symbol: "BNB", Native: true},
		{Contract: "0x55d398326f99059ff775485246999027b3197955", Decimals: 18, Symbol: "USDT"}, // BSC-USD (Tether)
		{Contract: "0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d", Decimals: 18, Symbol: "USDC"}, // USD Coin (Circle)
	},
	ChainPolygon: {
		{Contract: "0xc2132d05d31c914a87c6611c10748aeb04b58e8f", Decimals: 6, Symbol: "USDT"},   // Tether USD (PoS)
		{Contract: "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359", Decimals: 6, Symbol: "USDC"},   // USD Coin (native)
		{Contract: "0x2791bca1f2de4661ed88a30c99a7a9449aa84174", Decimals: 6, Symbol: "USDC.e"}, // Bridged USDC stays accepted: exchanges and bridges still send it, and ignoring it silently drops real deposits.
	},
	ChainPlasma: {
		{Contract: "0xb8ce59fc3717ada4c02eadf9682a9e934f625ebb", Decimals: 6, Symbol: "USDT"}, // USDT0 on Plasma
		{Contract: "0x2d661c89d812261039af9764eceaaee884f5f67f", Decimals: 6, Symbol: "USDC"}, // Circle-issued native USDC
	},
	ChainArbitrum: {
		{Contract: "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9", Decimals: 6, Symbol: "USDT"}, // Tether USD (Arbitrum One)
		{Contract: "0xaf88d065e77c8cc2239327c5edb3a432268e5831", Decimals: 6, Symbol: "USDC"}, // USD Coin (native)
	},
	ChainBase: {
		{Contract: "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", Decimals: 6, Symbol: "USDC"}, // USD Coin (Base)
	},
	ChainXLayer: {
		{Contract: "0x779ded0c9e1022225f8e0630b35a9b54be713736", Decimals: 6, Symbol: "USDT"},   // USDT0 on X Layer
		{Contract: "0xb6ceceab302e2e4948951ee7843fc24e92933061", Decimals: 6, Symbol: "USDC"},   // Circle-issued native USDC
		{Contract: "0x74b7f16337b8972027f6196a17a631ac6de26d22", Decimals: 6, Symbol: "USDC.e"}, // Existing bridged token remains accepted
	},
	ChainSolana: {
		{Contract: scanner.NativeToken, Decimals: 9, Symbol: "SOL", Native: true},
		{Contract: solrpc.USDTMint, Decimals: 6, Symbol: "USDT"}, // Tether USD (SPL)
		{Contract: solrpc.USDCMint, Decimals: 6, Symbol: "USDC"}, // USD Coin (SPL)
	},
}

func cryptoWorkersAllowed() bool {
	return !mode.BackgroundJobsDisabled() && !mode.ReadOnly()
}

// tokenDecimals resolves a token contract's decimals for a chain, falling
// back to the stablecoin default (6) for unknown contracts.
func tokenDecimals(chain, contract string) int {
	for _, t := range watchedTokens[chain] {
		if EqualToken(chain, t.Contract, contract) {
			return t.Decimals
		}
	}
	return 6
}

// tokenSymbol resolves a token contract's display symbol for a chain.
func tokenSymbol(chain, contract string) string {
	for _, t := range watchedTokens[chain] {
		if EqualToken(chain, t.Contract, contract) {
			if t.Symbol != "" {
				return t.Symbol
			}
		}
	}
	return "USDT"
}

// nativeToken returns the chain's native-coin entry when that chain watches a
// mainnet coin. Chains without one keep their previous behaviour exactly.
func nativeToken(chain string) (TokenConfig, bool) {
	for _, t := range watchedTokens[chain] {
		if t.Native {
			return t, true
		}
	}
	return TokenConfig{}, false
}

// chainScanConfig renders one chain's scanner configuration from the watched
// asset table.
//
// The native coin is the fragile part: it must set Native/NativeDecimals (the
// block-level scan is the only way to see it) while staying out of Tokens,
// which is the eth_getLogs address filter and cannot contain a non-address
// sentinel. ok is false for a chain with nothing to watch.
func chainScanConfig(chain string, confirmations, maxRange, concurrency int) (scanner.ChainConfig, bool) {
	tokens := watchedTokens[chain]
	if len(tokens) == 0 {
		return scanner.ChainConfig{}, false
	}
	contracts := make([]string, 0, len(tokens))
	decimals := make(map[string]int, len(tokens))
	config := scanner.ChainConfig{Chain: chain, MaxRange: uint64(maxRange), ScanConcurrency: concurrency}
	for _, token := range tokens {
		decimals[token.Contract] = token.Decimals
		if token.Native {
			config.Native = true
			config.NativeDecimals = token.Decimals
			continue
		}
		contracts = append(contracts, token.Contract)
	}
	if len(contracts) == 0 && !config.Native {
		return scanner.ChainConfig{}, false
	}
	config.Tokens = contracts
	config.Confirmations = uint64(confirmations)
	config.Decimals = decimals
	return config, true
}

// sweepDecimalsByAsset maps chain|contract -> decimals for the balance reader.
// Native coin is included under its sentinel key, so a stored native row is
// rebuilt with 18 decimals instead of the stablecoin fallback of 6 (which would
// shift the amount by twelve orders of magnitude).
func sweepDecimalsByAsset() map[string]int {
	decimals := map[string]int{}
	for chain, tokens := range watchedTokens {
		for _, token := range tokens {
			decimals[tokenDecimalsKey(chain, token.Contract)] = token.Decimals
		}
	}
	return decimals
}

// sweepTokenSpecs renders the watched asset table into the executor's
// (chain|contract) -> TokenSpec map.
//
// The Native flag is load-bearing: the executor decides there whether a sweep
// is a plain value transfer (21000 gas, no calldata) or an ERC-20 transfer to
// a token contract. Dropping it here would make every native sweep fail
// validation as a malformed contract address.
func sweepTokenSpecs() map[string]sweeper.TokenSpec {
	specs := map[string]sweeper.TokenSpec{}
	for chain, tokens := range watchedTokens {
		for _, token := range tokens {
			if token.Contract == "" {
				continue
			}
			specs[tokenDecimalsKey(chain, token.Contract)] = sweeper.TokenSpec{
				Contract: token.Contract, Decimals: token.Decimals, Native: token.Native,
			}
		}
	}
	return specs
}

// evmContracts returns only the ERC-20 contract addresses watched on a chain.
// The native coin has no contract: scanner.NativeToken is not a hex address, so
// it must never reach an eth_getLogs address filter, a balanceOf call or a
// signed ERC-20 transfer.
func evmContracts(chain string) []string {
	tokens := watchedTokens[chain]
	out := make([]string, 0, len(tokens))
	for _, t := range tokens {
		if t.Native || t.Contract == "" {
			continue
		}
		out = append(out, t.Contract)
	}
	return out
}

// Service is the cryptopay facade: owns config snapshots, the RPC pools,
// the scanner worker, the ledger and the sweeper.
type Service struct {
	db       *sql.DB
	settings SettingStore
	creditor ledger.Creditor

	mu                sync.RWMutex
	config            CryptoConfig
	configFingerprint string // Stored config, before the local wallet guard.
	reloadFailed      bool   // Retry transient load/guard failures without a config change.
	pools             map[string]*rpc.Pool
	worker            *scanner.Worker
	solanaWorker      *scanner.SolanaWorker
	planner           *sweeper.Planner
	wallet            *wallet.Manager
	executor          *sweeper.Executor
	addresses         *addresses.Service
	// nativePrice is the process-wide market feed. It is rebuilt only when the
	// configured endpoint changes, so its 60s cache survives scan passes and
	// manual confirmations share the same observations.
	nativePrice *nativeprice.Provider
	// usdtRate caches the Binance + OKX C2C USDT/CNY average for 10 minutes.
	// Reused across config reloads unless okx_c2c_price_url or
	// binance_c2c_price_url changes.
	usdtRate *usdtrate.Provider

	// configCancel/configDone own the independent config watcher across reloads.
	configCancel context.CancelFunc
	configDone   chan struct{}
	closed       bool
	// maintCancel stops the pool top-up / scheduled sweep loop.
	maintCancel     context.CancelFunc
	maintDone       chan struct{}
	securityCancel  context.CancelFunc
	discoveryCancel context.CancelFunc
	discoveryDone   chan struct{}
	// nativeCancel/nativeDone own the address-based native-coin poller. It is separate
	// from the block worker loop because its cadence is a per-address polling
	// interval, not the chain scan interval.
	nativeCancel context.CancelFunc
	nativeDone   chan struct{}
	// hotResolver caches the derived gas-wallet address across reloads so the
	// hot-wallet poll does not audit a derivation row per tick.
	hotResolver *hotAddressResolver
	// nativeGuardAt throttles the disabled-channel native outflow guard.
	nativeGuardMu      sync.Mutex
	nativeGuardAt      time.Time
	securityPaused     atomic.Bool
	forwarderValidator atomic.Pointer[forwarderValidatorSnapshot]
	// push delivers operator alerts (unmatched deposits). Optional.
	// Keep notification delivery independent of configuration publication.
	pushMu sync.RWMutex
	push   PushNotifier
	// events delivers best-effort "someone touched the wallet" messages to the
	// operator's webhook/email. Optional and never blocks an operation.
	eventsMu sync.RWMutex
	events   notify.Notifier
	// sweepMu serialises sweep runs: the manual admin trigger and the
	// scheduler must never send the same funds twice.
	sweepMu sync.Mutex
	// reloadQ coalesces the config applies queued by ReloadWithin.
	reloadQ reloadQueue
	// chainMon backs the admin node-status page (probe cache, sample window,
	// on-demand ticker). Read-only; the zero value is ready to use.
	chainMon             chainMonitor
	idleGuardPools       idleGuardPoolCache
	depositNetworkStatus *depositNetworkMonitor
	gasSequencer         *sweeper.GasSequencer
	autoGas              *autoGasDispatcher
	sharedDrainChains    []string
	sharedAddrCache      sharedChainAddrCache
	configCheckedAt      time.Time
	// userVerify holds per-user throttling, negative cache and singleflight
	// state for self-service txHash verification. Zero value is ready to use.
	userVerify userTxVerifyState
	// onUserCredited notifies process-local caches (e.g. /api/v1/auth/me) the
	// instant a deposit credits so balance reads never wait for a TTL expiry.
	onUserCreditedMu sync.RWMutex
	onUserCredited   func(userID int64)
	// forwarderSigner holds the optional gas-only CREATE2 operator ECDSA signer
	// loaded strictly from CRYPTO_FORWARDER_OPERATOR_KEY (independent of Shamir vault).
	forwarderSigner    *forwarder.OperatorSigner
	forwarderRuntime   *sweeper.ForwarderRuntime
	forwarderStatus    forwarderStatusCache
	forwarderSweepOnce sync.Once
	forwarderSweepCh   chan struct{}
}

const (
	forwarderAutoSweepDebounce = 10 * time.Second
	forwarderAutoSweepInterval = 2 * time.Minute
)

func (s *Service) forwarderSweepSignal() chan struct{} {
	s.forwarderSweepOnce.Do(func() {
		s.forwarderSweepCh = make(chan struct{}, 1)
	})
	return s.forwarderSweepCh
}

// triggerForwarderSweepIfEligible schedules a debounced, non-blocking Mode 3
// forwarder-only auto-sweep after a credited EVM deposit.
func (s *Service) triggerForwarderSweepIfEligible() {
	if s == nil {
		return
	}
	cfg := s.Config()
	if !cfg.Enabled || !cfg.SweepAuto || !s.forwarderSweepAvailable() {
		return
	}
	select {
	case s.forwarderSweepSignal() <- struct{}{}:
	default:
	}
}

// SetOnUserCredited registers an optional non-blocking hook fired whenever a
// user's deposit credits (provisional or final) so local profile/balance caches
// can invalidate immediately.
func (s *Service) SetOnUserCredited(fn func(userID int64)) {
	if s == nil {
		return
	}
	s.onUserCreditedMu.Lock()
	s.onUserCredited = fn
	s.onUserCreditedMu.Unlock()
}

func (s *Service) notifyUserCredited(userID int64) {
	if s == nil || userID <= 0 {
		return
	}
	s.onUserCreditedMu.RLock()
	fn := s.onUserCredited
	s.onUserCreditedMu.RUnlock()
	if fn != nil {
		fn(userID)
	}
}

func (s *Service) lookupDepositUserID(ctx context.Context, chain, txHash string, logIndex int) int64 {
	if s == nil || s.db == nil {
		return 0
	}
	var uid int64
	if err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(o.user_id, a.user_id, 0)
		  FROM deposit_transactions d
		  LEFT JOIN payment_orders o ON o.id = d.order_id
		  LEFT JOIN deposit_addresses a
		    ON ((a.chain IN ('evm', d.chain) AND d.chain <> 'solana' AND lower(a.address) = lower(d.to_address))
		        OR (a.chain = 'solana' AND d.chain = 'solana' AND a.address = d.to_address))
		 WHERE d.chain = $1 AND d.tx_hash = $2 AND d.log_index = $3
		 LIMIT 1`, chain, NormalizeTxHash(chain, txHash), logIndex).Scan(&uid); err != nil {
		return 0
	}
	return uid
}

// NewService builds the facade and starts the scan worker when enabled.
func NewService(
	db *sql.DB,
	settings SettingStore,
	creditor Creditor,
	addressSvc *AddressService,
	opts ...ServiceOptions,
) *Service {
	var opt ServiceOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	masterKey := strings.TrimSpace(opt.MasterKey)
	s := &Service{
		db:           db,
		settings:     settings,
		creditor:     creditor,
		pools:        map[string]*rpc.Pool{},
		wallet:       wallet.New(db, masterKey),
		addresses:    addressSvc,
		gasSequencer: sweeper.NewGasSequencer(4),
	}
	if opt.StatusRedis != nil {
		s.depositNetworkStatus = newDepositNetworkMonitor(redisNetworkStatusStore{rdb: opt.StatusRedis.WithTimeout(depositNetworkIOTimeout)}, time.Now)
	}
	s.wallet.EnableSecurityMonitoring()
	s.wallet.SetSecurityObserverOnly(!mode.InstanceEnabled())
	s.wallet.SetForwarderAddressValidator(s.validateForwarderAddress)
	s.wallet.SetForwarderOutflowAuthorizer(s.authorizeForwarderOutflow)
	s.hotResolver = &hotAddressResolver{svc: s}
	if addressSvc != nil {
		addressSvc.SetSecurityGuards(s.checkWalletActivity, s.validateWalletAssignment)
		addressSvc.SetAfterPoolTopUp(s.checkWalletSecurity)
		addressSvc.SetForwarderProvider(s.forwarderPoolSpec)
	}
	s.reload(context.Background())
	s.startConfigPoller(context.Background(), 15*time.Second)
	if masterKey != "" && cryptoWorkersAllowed() && mode.InstanceEnabled() {
		securityCtx, cancel := context.WithCancel(context.Background())
		s.securityCancel = cancel
		go s.securityMonitor(securityCtx)
	}
	return s
}

// Reload re-reads config and (re)builds pools and the worker. Called at
// startup. It waits for sweepMu without a limit, so an HTTP handler must use
// ReloadWithin instead: a running sweep would otherwise hang the request.
func (s *Service) Reload(ctx context.Context) { s.reload(ctx) }

// applyRPCThrottle publishes the configured pacing so every endpoint waits its
// turn instead of firing together. Zero (unset) clears it: no pacing.
//
// Deliberately NOT paced by default. A scan pass is hundreds of eth_getLogs calls
// (address batches x stages x chains); a 150ms spacing per endpoint made a single
// stage over 13 batches take 2.4s instead of 5ms, stretched the idle wallet guard
// scan - which holds the global scan lock - past its 5s tick, and starved the
// deposit scan of the lock: BSC, Ethereum and Polygon all stopped advancing
// (2026-11-24, reverted within 14 minutes). Opt in per deployment with a small
// rpc_throttle_ms if a provider needs it.
func applyRPCThrottle(cfg CryptoConfig) {
	ms := cfg.RPCThrottleMs
	if ms < 0 {
		ms = 0
	}
	rpc.SetEndpointThrottleInterval(time.Duration(ms) * time.Millisecond)
	// The adaptive pacing (429 handling) is always on; only its ceiling is configured.
	rpc.SetEndpointRateCeiling(cfg.RPCRatePerSec)
}

func (s *Service) reload(ctx context.Context) {
	// Serialize config checks with admin reloads, retaining sweepMu -> mu order.
	s.sweepMu.Lock()
	defer s.sweepMu.Unlock()
	_ = s.reloadLocked(ctx) // Reload failures are logged before returning.
}

// reloadLocked is called with sweepMu held, never with mu held.
func (s *Service) reloadLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return context.Canceled
	}
	cfg, err := LoadConfig(ctx, s.settings)
	var fingerprint string
	if err == nil {
		fingerprint, err = configFingerprint(cfg)
	}
	if err != nil {
		s.mu.Lock()
		s.reloadFailed = true
		s.mu.Unlock()
		slog.Error("[cryptopay] config load failed", "error", rpc.SanitizeNodeMessage(err.Error()))
		return err
	}
	return s.applyConfigLocked(ctx, cfg, fingerprint)
}

// applyConfigLocked applies the already normalized snapshot with sweepMu held,
// never mu. Stop still completes before the replacement config is published.
func (s *Service) applyConfigLocked(ctx context.Context, cfg CryptoConfig, fingerprint string) error {
	// Populate the lock-free CREATE2 validator snapshot UNCONDITIONALLY BEFORE
	// startup checkWalletSecurity and BEFORE any !scanEnabled / !hdEnabled early
	// returns so non-worker web gateways, disabled startups, and vault recovery
	// always recognize active + retired + env-pinned create2_forwarder rows.
	s.refreshForwarderValidator(cfg)
	var guardErr error
	// Two independent decisions share one stored row:
	//   channelEnabled - the admin switch customers see and the user API serves.
	//   scanEnabled    - whether THIS host runs the scanner, maintenance and
	//                    sweep loops. CRYPTO_INSTANCE_ENABLED only removes that
	//                    local work so a shared database is not scanned twice.
	// A host that delegates scanning still answers deposit-address and history
	// requests, so the deployment gate must not be folded into cfg.Enabled.
	if s.wallet != nil {
		s.wallet.SetSecurityObserverOnly(!mode.InstanceEnabled())
	}
	hdEnabled := cfg.Enabled
	if hdEnabled && !mode.ReadOnly() {
		guardCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		guardErr = s.checkWalletSecurity(guardCtx)
		cancel()
		if guardErr != nil {
			hdEnabled = false
			slog.Error("[cryptopay] channel paused by wallet security guard",
				"observer_only", s.isSecurityObserverOnly(),
				"error", rpc.SanitizeNodeMessage(guardErr.Error()))
		}
	}
	cfg.Enabled = hdEnabled
	sharedEnabled := cfg.SharedAddressEnabled()
	var drainChains []string
	if mode.InstanceEnabled() && cfg.SharedAddress != nil && s.db != nil {
		drainCtx, cancelDrain := context.WithTimeout(ctx, 5*time.Second)
		activeChains, err := s.activeSharedOrderChains(drainCtx, cfg)
		cancelDrain()
		if err != nil {
			s.mu.Lock()
			s.reloadFailed = true
			s.mu.Unlock()
			slog.Warn("[cryptopay] failed to query active shared order chains; preserving existing worker for retry", "error", err)
			return err
		}
		configured := cfg.EffectiveScanChains()
		for _, c := range activeChains {
			if !slices.Contains(configured, c) {
				drainChains = append(drainChains, c)
			}
		}
	}
	hdScanEnabled := hdEnabled && mode.InstanceEnabled()
	scanEnabled := (hdEnabled || sharedEnabled || len(drainChains) > 0) && mode.InstanceEnabled()

	// A queued run must not retain an executor built from obsolete config.
	// The feed is cheap to build; its quote cache lives inside the provider.
	priceProvider := nativeprice.New(cfg.NativePriceURL)
	s.mu.RLock()
	existingUSDTRate := s.usdtRate
	s.mu.RUnlock()
	okxEndpoint := strings.TrimSpace(cfg.OKXC2CPriceURL)
	if okxEndpoint == "" || okxEndpoint == usdtrate.LegacyDefaultOKXC2CURL {
		okxEndpoint = usdtrate.DefaultOKXC2CURL
	}
	binanceEndpoint := strings.TrimSpace(cfg.BinanceC2CPriceURL)
	if binanceEndpoint == "" {
		binanceEndpoint = usdtrate.DefaultBinanceC2CURL
	}
	usdtRateProvider := existingUSDTRate
	if usdtRateProvider == nil || usdtRateProvider.Endpoint() != okxEndpoint || usdtRateProvider.BinanceEndpoint() != binanceEndpoint {
		usdtRateProvider = usdtrate.NewDual(okxEndpoint, binanceEndpoint)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	// Retire the old runtime before publishing new configuration. Its final
	// own-wallet callback still reads Config/HotAddresses, so Stop must never
	// wait with mu held. sweepMu continues to serialize reloads and sweeps.
	oldWorker := s.worker
	s.worker = nil
	oldSolanaWorker := s.solanaWorker
	s.solanaWorker = nil
	oldAutoGas := s.autoGas
	s.autoGas = nil
	discoveryCancel, discoveryDone := s.discoveryCancel, s.discoveryDone
	nativeCancel, nativeDone := s.nativeCancel, s.nativeDone
	maintCancel, maintDone := s.maintCancel, s.maintDone
	s.discoveryCancel, s.discoveryDone = nil, nil
	s.nativeCancel, s.nativeDone = nil, nil
	s.maintCancel, s.maintDone = nil, nil
	s.reloadFailed = true // An interrupted replacement must retry the same config.
	s.mu.Unlock()
	for _, cancel := range []context.CancelFunc{discoveryCancel, nativeCancel, maintCancel} {
		if cancel != nil {
			cancel()
		}
	}
	for _, done := range []chan struct{}{discoveryDone, nativeDone, maintDone} {
		if done != nil {
			<-done
		}
	}
	if oldWorker != nil {
		oldWorker.Stop()
	}
	if oldSolanaWorker != nil {
		oldSolanaWorker.Stop()
	}
	if oldAutoGas != nil {
		oldAutoGas.Stop()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.config = cfg
	s.configFingerprint = fingerprint
	s.configCheckedAt = time.Now()
	s.initForwarderSignerLocked(cfg)
	s.sharedDrainChains = drainChains
	s.invalidateSharedAddrCache("")
	// Only a proven security lock suppresses retries; an unavailable or
	// uninitialized guard must be checked again even if it paused the channel.
	s.reloadFailed = guardErr != nil && !errors.Is(guardErr, wallet.ErrSecurityLocked)
	s.nativePrice = priceProvider
	s.usdtRate = usdtRateProvider
	// An imported hot mnemonic changes the gas wallet address; the next poll
	// must derive it again instead of trusting the cached one.
	if s.hotResolver != nil {
		s.hotResolver.reset()
	}
	if cfg.Enabled {
		s.securityPaused.Store(false)
	}
	// Vault administration must remain available while deposits are paused.
	// The same in-process wallet survives configuration reloads. Persisted seeds load automatically when used.
	if s.wallet != nil {
		if err := s.wallet.SetDestination(cfg.HotWalletEVM); err != nil {
			slog.Error("[cryptopay] invalid wallet destination", "error", err)
		}
		if err := s.wallet.SetSolanaDestination(cfg.HotWalletSolana); err != nil {
			slog.Error("[cryptopay] invalid solana wallet destination", "error", err)
		}
		s.wallet.SetForwarderEnabled(cfg.EVMForwarderEnabled() && validEVMAddress(cfg.EVMForwarder.Treasury))
		// Disabling proactive jobs must not disable an authenticated manual sweep.
		// Read-only deployments still refuse both signing and wallet mutations.
		s.wallet.SetEnabled(hdScanEnabled && !mode.ReadOnly())
	}
	if s.addresses != nil {
		s.addresses.SetDeriver(s.wallet)
	}
	// Keep the selected chains' RPC pools available for the independent
	// outflow guard even while new deposits and sweeps are disabled.
	applyRPCLimits(cfg)
	applyRPCThrottle(cfg)
	scanner.SetChainProofTTL(time.Duration(cfg.ChainProofTTLSeconds) * time.Second)
	s.monitor().configure(
		time.Duration(cfg.NodeStatusTickSeconds)*time.Second,
		time.Duration(cfg.NodeStatusCacheTTLSeconds)*time.Second,
	)
	if mode.InstanceEnabled() {
		s.pools = poolsForConfig(cfg, s.pools)
		s.startRPCDiscoveryLocked()
	} else {
		s.pools = map[string]*rpc.Pool{}
	}
	s.forwarderStatus.invalidateForConfig(cfg, s.pools)

	if !scanEnabled {
		s.executor = nil
		s.planner = nil
		return guardErr
	}

	// The map is immutable per worker; only each Pool's synchronized endpoint
	// list can change when verified automatic candidates become available.
	pools := s.pools

	// EVM networks use the same ledger and shared scan lock.
	scanChains := s.effectiveScanChainsLocked()
	var chainConfigs []scanner.ChainConfig
	for _, chain := range scanChains {
		if !IsEVMChain(chain) {
			continue
		}
		confDepth, okConf := cfg.Confirmations[chain]
		sharedChain := (cfg.SharedAddressEnabled() && cfg.SharedAddress.Chains[chain].Enabled) || !hdEnabled || !slices.Contains(cfg.Chains, chain)
		if !okConf || (confDepth <= 0 && sharedChain) {
			confDepth = DefaultCryptoConfig().Confirmations[chain]
		}
		scanSpan, okSpan := cfg.ScanRange[chain]
		if !okSpan || scanSpan <= 0 {
			scanSpan = DefaultCryptoConfig().ScanRange[chain]
		}
		chainConfig, ok := chainScanConfig(chain, confDepth, scanSpan, cfg.ScanConcurrency[chain])
		if !ok {
			continue
		}
		// Shared-address mode accepts ERC-20 stablecoins only; skip full-block
		// native scanning and idle tip observation on chains not active in HD mode.
		if !hdEnabled || !slices.Contains(cfg.Chains, chain) {
			chainConfig.Native = false
			chainConfig.NativeDecimals = 0
			chainConfig.SharedOnly = true
		}
		// The native source decides which loop owns discovery, so the block
		// pass only reads blocks for the mainnet coin in fallback mode.
		chainConfig.NativeSource = cfg.NativeScan
		chainConfig.ScanInterval = time.Duration(cfg.EffectiveScanIntervalSeconds(chain)) * time.Second
		chainConfig.DisableObserveHead = !cfg.ObserveHeadOn()
		chainConfig.ObserveHeadInterval = time.Duration(cfg.ObserveHeadIntervalSeconds) * time.Second
		chainConfig.AddressBatchSize = cfg.GetLogsAddressBatchSize
		chainConfigs = append(chainConfigs, chainConfig)
	}

	cursor := scanner.NewCursorStore(s.db)
	led := ledger.New(s.db, s.creditor, newAddressResolver(s.addresses),
		cfg.CreditMinAmount, cfg.CreditMaxAmount, cfg.CreditMultiplier)
	led.SetNativePricer(priceProvider)
	led.SetCreditRateProvider(newLedgerCreditRateProvider(cfg, usdtRateProvider))
	// Instant credit: the first verified observation lands the balance and a
	// reorg/failed transaction revokes exactly that credit. Disabled = the
	// previous confirmation-gated behaviour, unchanged.
	led.SetInstantCredit(cfg.InstantCreditOn(), cfg.InstantCreditMinAmount)
	// Funds that arrived but could not be credited are usually a mistyped
	// deposit or a probe: tell the operator instead of leaving it in a table.
	unmatchedNotifier := s.notifyUnmatchedDeposit
	led.SetUnmatchedNotifier(unmatchedNotifier)
	led.SetCreditedNotifier(func(_ context.Context, t scanner.Transfer, decimals int, userID int64, _ float64, _ bool) {
		s.notifyUserCredited(userID)
		s.mu.RLock()
		disp := s.autoGas
		s.mu.RUnlock()
		disp.Enqueue(t, decimals, userID)
		if IsEVMChain(strings.ToLower(strings.TrimSpace(t.Chain))) {
			s.triggerForwarderSweepIfEligible()
		}
	})

	var depositHandler scanner.DepositHandler = led
	if sharedEnabled || cfg.SharedAddress != nil {
		matcher := newSharedOrderMatcher(s, cfg, unmatchedNotifier)
		depositHandler = newCompositeDepositHandler(s, cfg, led, matcher, hdEnabled)
	}
	addressLister := s.buildAddressLister(cfg, hdEnabled, sharedEnabled)

	// Poll interval defaults to 5s and honours global/per-chain overrides.
	// Finality is decided by the chain's safe/finalized tag, so a wider
	// interval trades detection latency for lower RPC usage without lowering safety.
	s.worker = scanner.NewWorker(s.db, pools, chainConfigs, cursor, depositHandler, addressLister, cfg.MinWorkerScanInterval(), 2000)
	s.worker.SetStaleCursorMaxAge(scanner.DefaultStaleCursorMaxAge)
	s.worker.SetOnCursorFastForward(func(chain string) { s.monitor().clearChain(chain) })
	s.worker.SetRecentReplayConfig(
		time.Duration(cfg.RecentReplayIntervalSeconds)*time.Second,
		uint64(cfg.RecentReplayWindow),
		uint64(cfg.RecentReplayBatchBlocks),
	)
	s.worker.SetRecheckConfig(
		time.Duration(cfg.CreditedRecheckIntervalSeconds)*time.Second,
		time.Duration(cfg.ProvisionalRecheckIntervalSeconds)*time.Second,
		cfg.CreditedRecheckWindowMinutes,
	)
	if hdEnabled {
		s.worker.SetSecurityGuards(s.checkWalletActivity, s.scanWalletOutflows)
	}
	s.worker.SetDepositScanObserver(s.depositNetworkStatus.observer(fingerprint))
	// A gas top-up we send to a deposit address is our own money moving, not a
	// user deposit. Excluding our wallets here keeps the user's deposit list
	// free of the phantom pending rows every funded sweep used to create.
	s.worker.SetOwnWallets(func(ctx context.Context, chain string) ([]string, error) {
		if !IsEVMChain(chain) {
			return nil, nil
		}
		var own []string
		if hot := strings.TrimSpace(s.Config().HotWalletEVM); validEVMAddress(hot) {
			own = append(own, hot)
		}
		addr, err := s.HotAddresses(ctx)
		if err != nil {
			// The configured hot wallet is still worth excluding even when the
			// gas payer cannot be resolved right now.
			return own, nil
		}
		if gas := strings.TrimSpace(addr.EVM); validEVMAddress(gas) {
			own = append(own, gas)
		}
		return own, nil
	})
	// A reorged credited deposit means we paid out on a block that no longer
	// exists: the operator must reconcile it by hand.
	s.worker.SetReorgNotifier(func(chain, txHash string) {
		slog.Error("[cryptopay] credited deposit reorged, manual reconciliation needed",
			"chain", chain, "tx", txHash)
		push := s.getPushNotifier()
		if push == nil {
			return
		}
		if err := push.PushToAdmins(context.Background(), "链上重组：已入账交易被回滚",
			fmt.Sprintf("%s 的交易 %s 已被重组，此前已入账，请人工核对",
				chainDisplayName(chain), shortAddr(txHash)),
			"deposit"); err != nil {
			slog.Warn("[cryptopay] reorg push failed", "error", err)
		}
	})
	// Instant credits are clawed back automatically when the chain invalidates
	// them (reorg, revert, replacement, missing receipt). A confirmation-gated
	// credit keeps the manual-reconciliation alert above. Errors are returned to
	// the scanner so the row stays credited and the claw-back is retried on the
	// next pass instead of being silently skipped.
	s.worker.SetProvisionalRevokeNotifier(func(ctx context.Context, chain, txHash string, logIndex int, reason string) (bool, error) {
		revoker, ok := s.creditor.(interface {
			RevokeProvisionalDeposit(ctx context.Context, chain, txHash string, logIndex int, reason string) (bool, error)
		})
		if !ok {
			return false, nil
		}
		revoked, err := revoker.RevokeProvisionalDeposit(ctx, chain, txHash, logIndex, reason)
		if err != nil {
			slog.Error("[cryptopay] provisional credit revoke failed; will retry",
				"chain", chain, "tx", txHash, "log_index", logIndex, "reason", reason, "cause", err)
			return false, err
		}
		if !revoked {
			return false, nil
		}
		if uid := s.lookupDepositUserID(ctx, chain, txHash, logIndex); uid > 0 {
			s.notifyUserCredited(uid)
		}
		slog.Warn("[cryptopay] instant deposit credit revoked",
			"chain", chain, "tx", txHash, "log_index", logIndex, "reason", reason)
		push := s.getPushNotifier()
		if push == nil {
			return true, nil
		}
		if err := push.PushToAdmins(ctx, "链上回滚：即时入账已扣回",
			fmt.Sprintf("%s 的交易 %s 未最终确认（%s），已自动扣回临时入账，请核对",
				chainDisplayName(chain), shortAddr(txHash), reason),
			"deposit"); err != nil {
			slog.Warn("[cryptopay] provisional revoke push failed", "error", err)
		}
		return true, nil
	})
	if cryptoWorkersAllowed() {
		s.worker.Start()
	}
	if hdEnabled && slices.Contains(cfg.Chains, ChainSolana) && pools[ChainSolana] != nil {
		solInterval := time.Duration(cfg.EffectiveScanIntervalSeconds(ChainSolana)) * time.Second
		solWorker := scanner.NewSolanaWorker(s.db, pools[ChainSolana], cursor, depositHandler, addressLister, solInterval)
		solWorker.SetOwnWallets(func(ctx context.Context, _ string) ([]string, error) {
			return s.ownSolanaWalletAddressesStrict(ctx)
		})
		solWorker.SetSecurityGuards(s.checkWalletActivity, s.handleSolanaOutflow)
		solWorker.SetDepositScanObserver(s.depositNetworkStatus.observer(fingerprint))
		s.solanaWorker = solWorker
		if cryptoWorkersAllowed() {
			s.solanaWorker.Start()
		}
	}

	if cryptoWorkersAllowed() {
		maintCtx, maintCancel := context.WithCancel(context.Background())
		maintDone := make(chan struct{})
		s.maintCancel = maintCancel
		s.maintDone = maintDone
		go func() {
			defer close(maintDone)
			s.maintenance(maintCtx)
		}()
	}
	if !hdEnabled {
		s.planner = nil
		s.executor = nil
		s.autoGas = nil
		slog.Info("[cryptopay] started", "chains", scanChains, "hd_enabled", false, "shared_address_enabled", sharedEnabled)
		return nil
	}
	if client, err := newExplorerClient(cfg); err != nil {
		slog.Error("[cryptopay] native txlist client unavailable: native outflow alerting is off",
			"cause", err, "native_scan", cfg.NativeScan)
	} else {
		poll := s.newNativePoll(cfg, chainConfigs, s.worker, client, addressLister)
		if cryptoWorkersAllowed() {
			s.startNativePoller(context.Background(), time.Duration(cfg.NativePollSeconds)*time.Second, poll)
		}
	}
	sweepDecimals := sweepDecimalsByAsset()
	sweepMin := make(map[string]float64, len(cfg.Chains))
	sweepConfirmations := make(map[string]uint64, len(pools))
	for _, chain := range cfg.Chains {
		sweepMin[chain] = cfg.SweepMinPerAddress[chain]
	}
	for chain := range pools {
		depth, exists := cfg.Confirmations[chain]
		if !exists {
			depth = DefaultCryptoConfig().Confirmations[chain]
		}
		sweepConfirmations[chain] = uint64(depth)
	}
	sweepConc := cfg.EffectiveSweepConcurrency()
	var nativePriceLookup sweeper.NativePriceLookup
	if priceProvider != nil {
		nativePriceLookup = func(ctx context.Context, chain string) (float64, error) {
			q, qErr := priceProvider.QuoteGas(ctx, chain)
			if qErr != nil {
				return 0, qErr
			}
			usd, _ := q.USD.Float64()
			if usd <= 0 {
				return 0, fmt.Errorf("non-positive native price for %s", chain)
			}
			return usd, nil
		}
	}
	s.planner = sweeper.NewPlanner(s.db, newBalanceReader(s.db, sweepDecimals), sweeper.Config{
		GlobalThreshold:  cfg.SweepGlobalThreshold,
		MinPerAddress:    sweepMin,
		GasTopUp:         cfg.GasTopUp,
		HotWalletEVM:     cfg.HotWalletEVM,
		HotWalletSolana:  cfg.HotWalletSolana,
		SweepConcurrency: sweepConc,
		MaxInFlightGas:   4,
		NativePriceUSD:   nativePriceLookup,
		ForwarderEnabled: cfg.EVMForwarderEnabled(),
	}, pools)
	sweepTokens := sweepTokenSpecs()
	s.executor = sweeper.NewExecutor(s.db, pools, s.wallet, sweeper.Config{
		Confirmations:    sweepConfirmations,
		GlobalThreshold:  cfg.SweepGlobalThreshold,
		MinPerAddress:    sweepMin,
		GasTopUp:         cfg.GasTopUp,
		HotWalletEVM:     cfg.HotWalletEVM,
		HotWalletSolana:  cfg.HotWalletSolana,
		SweepConcurrency: sweepConc,
		MaxInFlightGas:   4,
		NativePriceUSD:   nativePriceLookup,
		ForwarderEnabled: cfg.EVMForwarderEnabled(),
	}, sweepTokens, newBalanceReader(s.db, sweepDecimals), cfg.HotIndex)
	if s.gasSequencer == nil {
		s.gasSequencer = sweeper.NewGasSequencer(4)
	}
	s.executor.SetGasSequencer(s.gasSequencer)
	s.executor.SetOnSolanaSwept(func(address string) {
		s.invalidateSolanaAddressSnapshot(address)
	})
	fwdRT := s.buildForwarderRuntimeLocked(cfg)
	s.planner.SetForwarder(fwdRT)
	s.executor.SetForwarder(fwdRT)
	if cryptoWorkersAllowed() && cfg.AutoGasOnDepositOn() {
		disp := newAutoGasDispatcher(s, autoGasWorkerCount)
		disp.Start(context.Background())
		s.autoGas = disp
	}
	slog.Info("[cryptopay] started", "chains", scanChains, "hd_enabled", hdEnabled, "shared_address_enabled", sharedEnabled)
	return nil
}

func (s *Service) canScanLocked() bool {
	return s.config.Enabled || s.config.SharedAddressEnabled() || len(s.sharedDrainChains) > 0
}

func (s *Service) effectiveScanChainsLocked() []string {
	chains := s.config.EffectiveScanChains()
	if len(s.sharedDrainChains) == 0 {
		return chains
	}
	for _, chain := range s.sharedDrainChains {
		if IsEVMChain(chain) && !slices.Contains(chains, chain) {
			chains = append(chains, chain)
		}
	}
	return chains
}

func (s *Service) hasDrainingSharedOrders() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sharedDrainChains) > 0
}

func (s *Service) buildAddressLister(cfg CryptoConfig, hdEnabled, sharedEnabled bool) func(context.Context, string) ([]string, error) {
	if cfg.SharedAddress == nil && hdEnabled {
		return func(ctx context.Context, chain string) ([]string, error) {
			family, err := addresses.FamilyForChain(chain)
			if err != nil {
				return nil, err
			}
			return s.addresses.ActiveAddresses(ctx, family)
		}
	}
	return func(ctx context.Context, chain string) ([]string, error) {
		seen := make(map[string]struct{})
		var out []string
		add := func(addr string) {
			if norm := NormalizeAddress(chain, addr); norm != "" {
				if _, exists := seen[norm]; !exists {
					seen[norm] = struct{}{}
					out = append(out, norm)
				}
			}
		}
		if hdEnabled && s.addresses != nil && slices.Contains(cfg.Chains, chain) {
			family, err := addresses.FamilyForChain(chain)
			if err != nil {
				return nil, err
			}
			hdAddrs, err := s.addresses.ActiveAddresses(ctx, family)
			if err != nil {
				return nil, err
			}
			for _, addr := range hdAddrs {
				add(addr)
			}
		}
		if sharedEnabled {
			if entry, ok := cfg.SharedAddress.Chains[chain]; ok && entry.Enabled && validEVMAddress(entry.ReceiveAddress) {
				add(entry.ReceiveAddress)
			}
		}
		if cfg.SharedAddress != nil && s.db != nil {
			state, err := s.sharedChainState(ctx, cfg, chain)
			if err != nil {
				return nil, err
			}
			for addr := range state.addrs {
				add(addr)
			}
		}
		return out, nil
	}
}

// freshConfig ensures delegated gateways (CRYPTO_INSTANCE_ENABLED=false) reflect
// emergency shared-address rotations or disables within 5s even when background
// jobs are disabled, while keeping zero overhead on active scanner hosts.
func (s *Service) freshConfig(ctx context.Context) CryptoConfig {
	if s != nil && s.settings != nil && !mode.InstanceEnabled() {
		s.mu.RLock()
		stale := time.Since(s.configCheckedAt) >= 5*time.Second
		s.mu.RUnlock()
		if stale {
			checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			_, _ = s.reloadIfConfigChanged(checkCtx)
			cancel()
		}
	}
	return s.Config()
}

// maintenance keeps the address pool topped up, expires overdue shared-address
// orders, and when sweep_auto is on runs the sweep on a timer.
func (s *Service) maintenance(ctx context.Context) {
	sharedExpireTicker := time.NewTicker(30 * time.Second)
	defer sharedExpireTicker.Stop()
	poolTicker := time.NewTicker(10 * time.Minute)
	defer poolTicker.Stop()
	// Reconcile pending gas top-up receipts independently of SweepAuto so
	// gas-payer capacity is released once top-ups confirm even when scheduled
	// sweeps are disabled.
	gasReconcileTicker := time.NewTicker(time.Minute)
	defer gasReconcileTicker.Stop()
	// Sweeps move money: check rarely and only on the hour, so a fork that
	// enables it never sees more than one automatic run per sweep cycle.
	sweepTicker := time.NewTicker(time.Hour)
	defer sweepTicker.Stop()
	// Run Mode 3 forwarder auto-sweeps in a dedicated lifecycle-managed worker
	// so confirmation waits (up to 90s–5m) never block shared-order expiry,
	// gas top-up reconciliation, or pool maintenance tickers.
	var fwdWG sync.WaitGroup
	fwdWG.Add(1)
	go func() {
		defer fwdWG.Done()
		s.forwarderSweepLoop(ctx)
	}()
	defer fwdWG.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sharedExpireTicker.C:
			if s.Config().SharedAddressEnabled() || s.hasDrainingSharedOrders() {
				expireCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				if _, err := s.ExpireOverdueSharedOrders(expireCtx); err != nil {
					slog.Warn("[cryptopay] expire overdue shared orders failed", "error", err)
				}
				cancel()
			}
		case <-gasReconcileTicker.C:
			if !s.Config().Enabled {
				continue
			}
			s.reconcilePendingGasTopUps(ctx)
		case <-poolTicker.C:
			if !s.Config().Enabled || s.addresses == nil {
				continue
			}
			if err := s.addresses.EnsurePool(ctx); err != nil {
				slog.Warn("[cryptopay] pool top-up failed", "error", err)
			}
		case <-sweepTicker.C:
			if !s.Config().Enabled {
				continue
			}
			// A swept record is a claim about the chain, not the chain itself.
			// Re-read the recent window even when automatic sweeps are off: a
			// manual run's rollback is just as real, and this is the only place
			// that would notice it.
			s.auditRecentSweeps(ctx)
			s.reconcilePendingGasTopUps(ctx)
			if !s.Config().SweepAuto {
				continue
			}
			maintCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
			summary, err, paused := s.runScheduledSweep(maintCtx)
			cancel()
			if paused {
				continue
			}
			if err != nil {
				slog.Warn("[cryptopay] scheduled sweep failed", "error", err)
				continue
			}
			if summary.Swept > 0 || summary.Failed > 0 {
				slog.Info("[cryptopay] scheduled sweep done",
					"swept", summary.Swept, "failed", summary.Failed)
			}
		}
	}
}

func (s *Service) runScheduledSweep(ctx context.Context) (summary *sweeper.Summary, err error, paused bool) {
	s.sweepMu.Lock()
	defer s.sweepMu.Unlock()
	// A data-key vault only sweeps legacy HD EOA / Solana automatically when the
	// operator explicitly stored the sealed automatic-sweep share. When CREATE2
	// forwarder mode is active with a configured operator key, forwarder sweeps
	// still run 24/7 even while Shamir Share B remains locked.
	forwarderOnly := false
	if s.wallet != nil {
		if locked, lockErr := s.wallet.SignerLocked(ctx); lockErr == nil && locked {
			if unsealErr := s.wallet.UnlockAutoSigner(ctx); unsealErr != nil {
				if !s.forwarderSweepAvailable() {
					slog.Warn("[cryptopay] scheduled sweep paused: signer locked and no automatic share", "error", unsealErr)
					return nil, nil, true
				}
				forwarderOnly = true
				slog.Info("[cryptopay] scheduled sweep running in forwarder-only mode (Shamir signer locked)")
			} else {
				defer s.wallet.LockSigner()
			}
		} else {
			defer s.wallet.LockSigner()
		}
	}
	summary, err = s.runSweepLockedWithMode(ctx, false, false, nil, "", forwarderOnly, nil)
	if err == nil {
		s.topUpAddressPoolIfUnlocked(ctx)
	}
	return summary, err, false
}

// forwarderSweepLoop handles Mode 3 CREATE2 forwarder auto-sweeps outside the
// maintenance select loop. Deposits trigger a debounced run shortly after credit,
// and a 2-minute reconciler catches missed signals or retryable jobs with a
// zero-RPC DB pre-check when idle.
func (s *Service) forwarderSweepLoop(ctx context.Context) {
	forwarderSweepTicker := time.NewTicker(forwarderAutoSweepInterval)
	defer forwarderSweepTicker.Stop()
	var forwarderDebounceTimer *time.Timer
	var forwarderDebounceCh <-chan time.Time
	forwarderSigCh := s.forwarderSweepSignal()
	defer func() {
		if forwarderDebounceTimer != nil {
			forwarderDebounceTimer.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-forwarderSigCh:
			if forwarderDebounceTimer == nil {
				forwarderDebounceTimer = time.NewTimer(forwarderAutoSweepDebounce)
				forwarderDebounceCh = forwarderDebounceTimer.C
			}
		case <-forwarderDebounceCh:
			forwarderDebounceTimer = nil
			forwarderDebounceCh = nil
			s.maybeRunForwarderAutoSweep(ctx)
		case <-forwarderSweepTicker.C:
			s.maybeRunForwarderAutoSweep(ctx)
		}
	}
}

// hasPendingForwarderSweepWork performs a fast DB-only pre-check so idle Mode 3
// sweep ticks issue zero RPC requests and never acquire sweepMu unnecessarily.
func (s *Service) hasPendingForwarderSweepWork(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var hasWork bool
	err := s.db.QueryRowContext(checkCtx, `
		SELECT EXISTS (
			SELECT 1
			  FROM sweep_records sr
			  JOIN crypto_address_pool p
			    ON p.chain_family = 'evm'
			   AND lower(p.address) = lower(sr.from_address)
			   AND p.address_kind = 'create2_forwarder'
			 WHERE sr.job_version = 1
			   AND (sr.status NOT IN ('swept', 'failed', 'manual_review')
			        OR (sr.status = 'manual_review' AND sr.error LIKE '%confirmed transaction reverted%'))
		) OR EXISTS (
			SELECT 1
			  FROM (
				SELECT d.chain, lower(d.to_address) AS addr_l, lower(d.token) AS tok_l, SUM(d.amount) AS credited
				  FROM deposit_transactions d
				  JOIN crypto_address_pool p
				    ON p.chain_family = 'evm'
				   AND lower(p.address) = lower(d.to_address)
				   AND p.address_kind = 'create2_forwarder'
				 WHERE d.status = 'credited'
				   AND d.chain <> 'solana'
				 GROUP BY d.chain, lower(d.to_address), lower(d.token)
			  ) dep
			  LEFT JOIN (
				SELECT s2.chain, lower(s2.from_address) AS addr_l, lower(s2.token) AS tok_l, SUM(s2.amount) AS swept
				  FROM sweep_records s2
				 WHERE s2.status = 'swept'
				   AND s2.amount > 0
				 GROUP BY s2.chain, lower(s2.from_address), lower(s2.token)
			  ) swp ON swp.chain = dep.chain AND swp.addr_l = dep.addr_l AND swp.tok_l = dep.tok_l
			 WHERE dep.credited - COALESCE(swp.swept, 0) > 0
			   AND NOT EXISTS (
				SELECT 1
				  FROM sweep_records pending
				 WHERE pending.chain = dep.chain
				   AND lower(pending.from_address) = dep.addr_l
				   AND lower(pending.token) = dep.tok_l
				   AND ((pending.job_version = 1 AND pending.status NOT IN ('swept', 'failed')
				         AND (pending.sweep_raw_tx <> '' OR pending.sweep_tx_hash <> ''
				              OR pending.status = 'manual_review'))
				        OR (pending.job_version = 0 AND pending.status <> 'swept'
				            AND (pending.status IN ('manual_review', 'gas_sent')
				                 OR pending.gas_tx_hash <> '' OR pending.sweep_tx_hash <> '')))
			   )
		)`).Scan(&hasWork)
	if err != nil {
		slog.Warn("[cryptopay] forwarder sweep pre-check failed", "error", rpc.SafeError(err))
		return false
	}
	return hasWork
}

// maybeRunForwarderAutoSweep runs a non-blocking, forwarder-only sweep pass
// without touching Shamir Share B or blocking maintenance behind a manual sweep.
func (s *Service) maybeRunForwarderAutoSweep(ctx context.Context) {
	if s == nil {
		return
	}
	cfg := s.Config()
	if !cfg.Enabled || !cfg.SweepAuto || !s.forwarderSweepAvailable() {
		return
	}
	if !s.hasPendingForwarderSweepWork(ctx) {
		return
	}
	if !s.sweepMu.TryLock() {
		return
	}
	defer s.sweepMu.Unlock()
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	summary, err := s.runSweepLockedWithMode(runCtx, false, false, nil, "", true, nil)
	if err != nil {
		slog.Warn("[cryptopay] forwarder auto-sweep failed", "error", rpc.SafeError(err))
		return
	}
	if summary != nil && (summary.Swept > 0 || summary.Failed > 0) {
		slog.Info("[cryptopay] forwarder auto-sweep done",
			"swept", summary.Swept, "failed", summary.Failed, "pending", summary.Pending)
	}
}

// auditRecentSweeps re-reads the receipts of recently swept jobs against the
// canonical chain. A proven rollback turns the record into failed so the
// address can be planned again; an unreadable chain changes nothing.
func (s *Service) auditRecentSweeps(ctx context.Context) {
	s.mu.RLock()
	exec := s.executor
	s.mu.RUnlock()
	if exec == nil {
		return
	}
	auditCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	audited, rolledBack, err := exec.AuditSweptRecent(auditCtx)
	if err != nil {
		slog.Warn("[cryptopay] swept audit incomplete", "audited", audited,
			"rolled_back", rolledBack, "error", rpc.SafeError(err))
		return
	}
	if rolledBack > 0 {
		slog.Error("[cryptopay] swept audit found rolled back jobs", "audited", audited,
			"rolled_back", rolledBack)
	}
}

func (s *Service) reconcilePendingGasTopUps(ctx context.Context) {
	s.mu.RLock()
	exec := s.executor
	s.mu.RUnlock()
	if exec == nil {
		return
	}
	recCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	reconciled, err := exec.ReconcilePendingGasTopUps(recCtx, "")
	if err != nil {
		slog.Warn("[cryptopay] pending gas top-up reconciliation incomplete",
			"reconciled", reconciled, "error", rpc.SafeError(err))
		return
	}
	if reconciled > 0 {
		slog.Info("[cryptopay] reconciled pending gas top-ups", "reconciled", reconciled)
	}
}

// Config returns the current config snapshot.
func (s *Service) Config() CryptoConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.config
	if s.securityPaused.Load() {
		cfg.Enabled = false
	}
	if s.wallet != nil && s.wallet.SecurityLocked() {
		cfg.Enabled = false
	}
	cfg.Chains = slices.Clone(cfg.Chains)
	cfg.RPC = maps.Clone(cfg.RPC)
	cfg.Confirmations = maps.Clone(cfg.Confirmations)
	cfg.ScanRange = maps.Clone(cfg.ScanRange)
	cfg.ScanConcurrency = maps.Clone(cfg.ScanConcurrency)
	cfg.ScanIntervalByChain = maps.Clone(cfg.ScanIntervalByChain)
	cfg.SweepMinPerAddress = maps.Clone(cfg.SweepMinPerAddress)
	cfg.GasTopUp = maps.Clone(cfg.GasTopUp)
	cfg.SharedAddress = cloneSharedAddressConfig(cfg.SharedAddress)
	cfg.EVMForwarder = cloneEVMForwarderConfig(cfg.EVMForwarder)
	return cfg
}

// ResolveDepositAddress implements the payment service's resolver: it
// returns the user's EVM deposit address (assigning one on first use) so
// the crypto channel can hand it to the checkout flow.
func (s *Service) ResolveDepositAddress(ctx context.Context, userID int64) (string, error) {
	if !s.Config().Enabled {
		return "", fmt.Errorf("crypto channel is disabled")
	}
	assigned, err := s.addresses.GetOrAssign(ctx, userID, addresses.FamilyEVM)
	if err != nil {
		return "", err
	}
	address := assigned[addresses.FamilyEVM]
	if strings.TrimSpace(address) == "" {
		return "", fmt.Errorf("no EVM deposit address available")
	}
	return address, nil
}

// BuildSweepPlan returns the current plan (dry-run: never executes).
func (s *Service) BuildSweepPlan(ctx context.Context) (*sweeper.Plan, error) {
	s.mu.RLock()
	planner := s.planner
	s.mu.RUnlock()
	if planner == nil {
		return nil, fmt.Errorf("cryptopay is disabled")
	}
	return planner.BuildManualPlan(ctx)
}

// SweepReadiness reports whether a real sweep has everything it needs.
func (s *Service) SweepReadiness() error {
	return s.Config().ValidateSweepReady()
}

// WalletStatus reports managed wallet configuration and readiness.
func (s *Service) WalletStatus(ctx context.Context) (*wallet.Status, error) {
	s.mu.RLock()
	wallet := s.wallet
	s.mu.RUnlock()
	if wallet == nil {
		return nil, fmt.Errorf("cryptopay is disabled")
	}
	return wallet.Status(ctx)
}

// HotAddresses returns the Gas wallet's public addresses. The console uses
// them for Gas funding and can explicitly choose one as a sweep destination.
func (s *Service) HotAddresses(ctx context.Context) (*sweeper.HotAddress, error) {
	s.mu.RLock()
	wallet := s.wallet
	s.mu.RUnlock()
	if wallet == nil {
		return nil, fmt.Errorf("cryptopay is disabled")
	}
	return wallet.HotAddresses(ctx)
}

// HotWalletStatus is the gas readiness of the sweep hot wallet per chain.
// A hot wallet without native coin cannot pay for sweeps, and the failure
// would otherwise only show up as failed sweep records.
type HotWalletStatus struct {
	// Address is the GAS PAYER: the wallet's Gas-seed address. This is the
	// wallet the operator must fund with native coin, which is not
	// necessarily the sweep receiving address.
	Address string `json:"address"`
	// Receiving is the configured sweep destination (where swept USDT
	// lands). It needs no gas.
	Receiving string `json:"receiving,omitempty"`
	Chain     string `json:"chain"`
	Balance   string `json:"balance"` // native coin, decimal
	Symbol    string `json:"symbol"`
	Enough    bool   `json:"enough"`
	Error     string `json:"error,omitempty"`
	RPCSource string `json:"rpc_source"`
	RPCReady  bool   `json:"rpc_ready"`
	ErrorCode string `json:"error_code,omitempty"`
}

// nativeSymbol is the gas coin of each supported chain.
func nativeSymbol(chain string) string {
	switch chain {
	case ChainBSC:
		return "BNB"
	case ChainEthereum:
		return "ETH"
	case ChainPolygon:
		return "POL"
	case ChainPlasma:
		return "XPL"
	case ChainArbitrum:
		return "ETH"
	case ChainBase:
		return "ETH"
	case ChainXLayer:
		return "OKB"
	case ChainSolana:
		return "SOL"
	}
	return "native"
}

// HotWalletStatuses reads the hot wallet balance on each enabled EVM chain.
// Readiness uses the estimated cost to fund one child, rather than requiring
// the full configured per-address funding limit to be held in this wallet.
func (s *Service) HotWalletStatuses(ctx context.Context) ([]HotWalletStatus, error) {
	cfg := s.Config()
	receiving := strings.TrimSpace(cfg.HotWalletEVM)
	addr, err := s.HotAddresses(ctx)
	if err != nil {
		return nil, fmt.Errorf("cannot determine gas wallet: %w", err)
	}
	gasWallet := strings.TrimSpace(addr.EVM)
	if !validEVMAddress(gasWallet) {
		return nil, fmt.Errorf("wallet returned an invalid gas wallet")
	}
	s.mu.RLock()
	pools := s.pools
	s.mu.RUnlock()
	var out []HotWalletStatus
	for _, chain := range cfg.Chains {
		if chain == ChainSolana {
			pool := pools[chain]
			solWallet := strings.TrimSpace(addr.Solana)
			st := HotWalletStatus{
				Address: solWallet, Receiving: strings.TrimSpace(cfg.HotWalletSolana),
				Chain: chain, Symbol: nativeSymbol(chain),
				RPCSource: "configured",
			}
			if !validSolanaAddress(solWallet) {
				st.Error = "Solana gas wallet address is not available"
				st.ErrorCode = "WALLET_UNAVAILABLE"
				out = append(out, st)
				continue
			}
			if pool == nil || len(pool.Endpoints()) == 0 {
				st.Error = "Solana RPC endpoints are not configured"
				st.ErrorCode = "RPC_NOT_CONFIGURED"
				out = append(out, st)
				continue
			}
			lamports, balErr := solrpc.NewClient(pool).GetBalance(ctx, solWallet, solrpc.DefaultCommitment)
			if balErr != nil {
				st.Error = "RPC request failed; check endpoint configuration and server logs"
				st.ErrorCode = "RPC_UNAVAILABLE"
				out = append(out, st)
				continue
			}
			st.Balance = toDisplayAmount(new(big.Int).SetUint64(lamports), 9)
			st.RPCReady = true
			// 0.01 SOL comfortably covers hundreds of sweep tx fees and several ATA creations.
			st.Enough = lamports >= 10_000_000
			out = append(out, st)
			continue
		}
		if !IsEVMChain(chain) {
			continue
		}
		pool := pools[chain]
		st := HotWalletStatus{
			Address: gasWallet, Receiving: receiving,
			Chain: chain, Symbol: nativeSymbol(chain),
			RPCSource: "configured",
		}
		if strings.TrimSpace(cfg.RPC[chain]) == "" {
			st.RPCSource = "chainlist"
		}
		if pool == nil || len(pool.Endpoints()) == 0 {
			st.Error = "RPC endpoints are being discovered from Chainlist"
			st.ErrorCode = "RPC_DISCOVERY_PENDING"
			out = append(out, st)
			continue
		}
		raw, err := pool.Balance(ctx, gasWallet)
		if err != nil {
			st.Error = "RPC request failed; check endpoint configuration and server logs"
			st.ErrorCode = "RPC_UNAVAILABLE"
			out = append(out, st)
			continue
		}
		// Native coins on these chains are 18-decimal.
		st.Balance = toDisplayAmount(raw, 18)
		price, err := pool.GasPrice(ctx)
		if err != nil {
			st.Error = "RPC request failed; check endpoint configuration and server logs"
			st.ErrorCode = "RPC_UNAVAILABLE"
			out = append(out, st)
			continue
		}
		st.RPCReady = true
		st.Enough = raw.Cmp(sweeper.GasWalletRequirementForChain(chain, price)) >= 0
		out = append(out, st)
	}
	return out, nil
}

// InitializeWallet imports two independent seeds exactly once.
func (s *Service) InitializeWallet(ctx context.Context, depositMnemonic, hotMnemonic string) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	s.mu.RLock()
	wallet := s.wallet
	s.mu.RUnlock()
	if wallet == nil {
		return fmt.Errorf("cryptopay is disabled")
	}
	defer s.recheckForwarderHotWalletConflict()
	if err := wallet.Initialize(ctx, depositMnemonic, hotMnemonic); err != nil {
		return err
	}
	return s.checkWalletSecurity(ctx)
}

// RunSweep executes the sweep (or a dry-run) and returns the summary.
// Serialised by the caller via the admin route; sweeps are operator-driven.
func (s *Service) RunSweep(ctx context.Context, dryRun bool) (summary *sweeper.Summary, err error) {
	return s.runSweep(ctx, dryRun, true, nil, "")
}

// RunSweepChains is RunSweep restricted to the named chains. An empty list
// keeps the global behaviour, so existing callers are unaffected.
func (s *Service) RunSweepChains(ctx context.Context, dryRun bool, chains []string) (summary *sweeper.Summary, err error) {
	return s.runSweep(ctx, dryRun, true, chains, "")
}

// RunSweepChainsWithShare is the operator path for a vault sealed with a data
// key: the recovery share unlocks the signer for this run only.
func (s *Service) RunSweepChainsWithShare(ctx context.Context, dryRun bool, chains []string, share string) (summary *sweeper.Summary, err error) {
	return s.runSweep(ctx, dryRun, true, chains, share)
}

func (s *Service) runSweep(ctx context.Context, dryRun, manual bool, chains []string, share string) (summary *sweeper.Summary, err error) {
	s.sweepMu.Lock()
	defer s.sweepMu.Unlock()
	return s.runSweepLocked(ctx, dryRun, manual, chains, share)
}

// runSweepLocked is shared by synchronous and asynchronous runs. Its caller
// owns sweepMu; acquiring it again would deadlock every asynchronous run.
func (s *Service) runSweepLocked(ctx context.Context, dryRun, manual bool, chains []string, share string) (summary *sweeper.Summary, err error) {
	return s.runSweepLockedWithProgress(ctx, dryRun, manual, chains, share, nil)
}

func (s *Service) runSweepLockedWithProgress(ctx context.Context, dryRun, manual bool, chains []string, share string, onProgress func(SweepRunProgress)) (summary *sweeper.Summary, err error) {
	return s.runSweepLockedWithMode(ctx, dryRun, manual, chains, share, false, onProgress)
}

func (s *Service) runSweepLockedWithMode(ctx context.Context, dryRun, manual bool, chains []string, share string, forceForwarderOnly bool, onProgress func(SweepRunProgress)) (summary *sweeper.Summary, err error) {
	if !dryRun {
		// Notify on the common result path: manual runs, scheduled sweeps and
		// resumption of already-signed jobs must report the same failures.
		// Notification errors never replace the actual transaction outcome.
		defer func() {
			s.reportSweepFailure(ctx, summary, err)
			s.reportSweepExecuted(ctx, summary, err)
		}()
	}
	if !dryRun {
		if err := mode.CheckWritable(); err != nil {
			return nil, err
		}
		// The config API already refuses to move a pinned destination; this is
		// the runtime counterpart for a settings row edited directly (the threat
		// model is a host compromise). A mismatch stops the run before a single
		// transaction is signed, and the existing failure notifier tells the
		// operator.
		if err := s.Config().EnforceSweepDestinationLock(); err != nil {
			return nil, err
		}
		if s.wallet != nil {
			if err := s.checkWalletActivity(ctx); err != nil {
				return nil, err
			}
		}
	}
	// A data-key vault stays sealed until a recovery share is presented. The
	// cleanup clears the reconstructed key and cached seeds when the run ends.
	// When CREATE2 forwarder mode is active and no recovery share is supplied,
	// forwarder sweeps proceed in forwarder-only mode without touching Share B.
	forwarderOnly := forceForwarderOnly
	if !dryRun && s.wallet != nil && !forwarderOnly {
		cleanup, unsealErr := s.unsealForRun(ctx, manual, share)
		if unsealErr != nil {
			if errors.Is(unsealErr, wallet.ErrSignerShareRequired) && strings.TrimSpace(share) == "" && s.forwarderSweepAvailable() {
				forwarderOnly = true
			} else {
				return nil, unsealErr
			}
		}
		if cleanup != nil {
			defer cleanup()
		}
	}
	s.mu.RLock()
	exec := s.executor
	s.mu.RUnlock()
	if exec == nil {
		return nil, fmt.Errorf("cryptopay is disabled")
	}
	if forwarderOnly {
		exec = exec.WithForwarderOnly()
	}
	// One run at a time: the manual trigger and the scheduler would
	// otherwise both read the same balances and double-send.
	if !dryRun && s.wallet != nil && !forwarderOnly {
		authorized, revoke, err := s.wallet.AuthorizeSweep(ctx)
		if err != nil {
			return nil, err
		}
		defer revoke()
		ctx = authorized
	}
	if len(chains) > 0 {
		exec = exec.WithChains(chains)
	}
	if manual && !dryRun {
		// A single click must clear the whole queue, and one failing job must not
		// keep the rest of it waiting (see drainManualSweep).
		return drainSweepWithProgress(ctx, exec, defaultSweepDrain, func(p SweepRunProgress) {
			if s.wallet != nil && !forwarderOnly {
				s.wallet.ExtendSignerLease()
			}
			if onProgress != nil {
				onProgress(p)
			}
		})
	}
	if manual {
		return exec.RunManualAndWait(ctx, dryRun)
	}
	if !dryRun {
		return drainSweepWithProgress(ctx, scheduledPassRunner{exec: exec}, scheduledSweepDrain, func(_ SweepRunProgress) {
			if s.wallet != nil && !forwarderOnly {
				s.wallet.ExtendSignerLease()
			}
		})
	}
	return exec.RunAndWait(ctx, dryRun)
}

// SweepRunState is the in-memory record of one asynchronous sweep.
//
// The run itself already outlives the HTTP request (see the handler), but the
// operator still needs to know it is running and what it produced without
// holding a connection open for minutes. The state lives in memory on purpose:
// it describes one process's current work, not durable history — the durable
// record is sweep_records, which every job writes as it goes.
type SweepRunState struct {
	ID        string            `json:"id"`
	DryRun    bool              `json:"dry_run"`
	Chains    []string          `json:"chains"`
	StartedAt time.Time         `json:"started_at"`
	Finished  bool              `json:"finished"`
	Error     string            `json:"error,omitempty"`
	Summary   *sweeper.Summary  `json:"summary,omitempty"`
	Progress  *SweepRunProgress `json:"progress,omitempty"`
}

var (
	sweepRunsMu sync.Mutex
	sweepRuns   = map[string]*SweepRunState{}
)

// sweepRunRetention bounds how many finished runs stay queryable, so a process
// that has been up for weeks does not accumulate them.
const sweepRunRetention = 20

// StartSweepAsync launches a sweep and returns immediately with a run id the
// caller can poll. Refuses when a run is already active: two concurrent sweeps
// would read the same balances and could double-send.
func (s *Service) StartSweepAsync(dryRun bool, chains []string) (*SweepRunState, error) {
	return s.startSweepAsync(dryRun, chains, "")
}

// StartSweepAsyncWithShare is the data-key variant: it unseals the signer in
// the request (so a wrong share fails immediately) and keeps it unlocked only
// for the worker.
func (s *Service) StartSweepAsyncWithShare(dryRun bool, chains []string, share string) (*SweepRunState, error) {
	return s.startSweepAsync(dryRun, chains, share)
}

func (s *Service) startSweepAsync(dryRun bool, chains []string, share string) (*SweepRunState, error) {
	if !s.sweepMu.TryLock() {
		return nil, ErrScanBusy
	}
	cleanup := func() {}
	// Run the cheap preflight in the request so a disabled wallet/security lock
	// is returned to the operator now instead of a 202 followed by an in-memory
	// error they can never see. The worker repeats it while holding the sweep.
	if !dryRun {
		preflightCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		preErr := func() error {
			if err := mode.CheckWritable(); err != nil {
				return err
			}
			if err := s.checkWalletActivity(preflightCtx); err != nil {
				return err
			}
			if s.wallet != nil {
				unsealCleanup, unsealErr := s.unsealForRun(preflightCtx, true, share)
				if unsealErr != nil {
					if errors.Is(unsealErr, wallet.ErrSignerShareRequired) && strings.TrimSpace(share) == "" && s.forwarderSweepAvailable() {
						return nil
					}
					return unsealErr
				}
				cleanup = unsealCleanup
				_, revoke, err := s.wallet.AuthorizeSweep(preflightCtx)
				if err != nil {
					return err
				}
				revoke()
			}
			return nil
		}()
		cancel()
		if preErr != nil {
			cleanup()
			s.sweepMu.Unlock()
			return nil, preErr
		}
	}
	state := &SweepRunState{
		ID:        "sweep-" + uuid.NewString(),
		DryRun:    dryRun,
		Chains:    append([]string(nil), chains...),
		StartedAt: time.Now().UTC(),
	}
	sweepRunsMu.Lock()
	sweepRuns[state.ID] = state
	for id, run := range sweepRuns {
		if run.Finished && len(sweepRuns) > sweepRunRetention {
			delete(sweepRuns, id)
		}
	}
	sweepRunsMu.Unlock()
	// Do not expose the object the worker will update to the JSON encoder.
	initial := *state
	initial.Chains = slices.Clone(state.Chains)

	go func() {
		defer s.sweepMu.Unlock()
		defer cleanup()
		// Detached from any request: a browser leaving must not cancel the run.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		summary, err := s.runSweepLockedWithProgress(ctx, dryRun, true, state.Chains, "", func(p SweepRunProgress) {
			sweepRunsMu.Lock()
			cp := p
			state.Progress = &cp
			sweepRunsMu.Unlock()
		})
		sweepRunsMu.Lock()
		state.Finished = true
		state.Summary = summary
		if err != nil {
			state.Error = rpc.SafeError(err)
			// The async route returns 202 before the preflight runs, so without
			// this line the operator sees "failed" with no server-side evidence.
			slog.Error("cryptopay.sweep.async_failed", "run_id", state.ID,
				"chains", state.Chains, "error", rpc.SafeError(err))
		}
		sweepRunsMu.Unlock()
	}()
	return &initial, nil
}

// SweepRun returns the current state of an asynchronous run, or nil.
func (s *Service) SweepRun(id string) *SweepRunState {
	sweepRunsMu.Lock()
	defer sweepRunsMu.Unlock()
	run, ok := sweepRuns[id]
	if !ok {
		return nil
	}
	snapshot := *run
	snapshot.Chains = slices.Clone(run.Chains)
	if run.Progress != nil {
		cp := *run.Progress
		snapshot.Progress = &cp
	}
	return &snapshot
}

// SweepRuns lists known runs, newest first.
func (s *Service) SweepRuns() []*SweepRunState {
	sweepRunsMu.Lock()
	defer sweepRunsMu.Unlock()
	out := make([]*SweepRunState, 0, len(sweepRuns))
	for _, run := range sweepRuns {
		snapshot := *run
		snapshot.Chains = slices.Clone(run.Chains)
		if run.Progress != nil {
			cp := *run.Progress
			snapshot.Progress = &cp
		}
		out = append(out, &snapshot)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// SweepRecord is one sweep_records row for the admin UI.
type SweepRecord struct {
	ID          int64  `json:"id"`
	Chain       string `json:"chain"`
	FromAddress string `json:"from_address"`
	ToAddress   string `json:"to_address"`
	Token       string `json:"token"`
	Amount      string `json:"amount"`
	GasTxHash   string `json:"gas_tx_hash"`
	SweepTxHash string `json:"sweep_tx_hash"`
	Status      string `json:"status"`
	Error       string `json:"error"`
	CreatedAt   string `json:"created_at"`
	// JobVersion separates current-format jobs from legacy or hand-handled rows.
	// The admin console hides 0 by default so old records never mix with work.
	JobVersion int `json:"job_version"`
	// TokenSymbol and UpdatedAt are filled by ListSweepRecordsPage only.
	TokenSymbol string `json:"token_symbol"`
	UpdatedAt   string `json:"updated_at"`
}

// ReconcileSweep checks one stuck job against the chain without signing,
// broadcasting, or releasing an address based only on a missing receipt.
func (s *Service) ReconcileSweep(ctx context.Context, jobID int64) (*sweeper.ReconcileResult, error) {
	if jobID <= 0 {
		return nil, fmt.Errorf("invalid sweep job id")
	}
	// A sweep run holds sweepMu for its whole length (tens of seconds). Waiting
	// here left the admin's request hanging until the browser gave up; say so at once.
	if !s.sweepMu.TryLock() {
		return nil, ErrScanBusy
	}
	defer s.sweepMu.Unlock()
	s.mu.RLock()
	exec := s.executor
	s.mu.RUnlock()
	if exec == nil {
		return nil, fmt.Errorf("cryptopay is disabled")
	}
	return exec.Reconcile(ctx, jobID)
}

// ListBlockedSweeps returns unfinished jobs holding a reserved transaction.
func (s *Service) ListBlockedSweeps(ctx context.Context, limit int) ([]sweeper.BlockedJob, error) {
	s.mu.RLock()
	exec := s.executor
	s.mu.RUnlock()
	if exec == nil {
		return nil, nil
	}
	return exec.ListBlocked(ctx, limit)
}

// ListSweepRecords returns recent sweep records, optionally filtered.
func (s *Service) ListSweepRecords(ctx context.Context, chain string, limit int) ([]SweepRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	query := `SELECT id, chain, from_address, to_address, token, amount::text,
	                 gas_tx_hash, sweep_tx_hash, status, error, created_at, job_version
	            FROM sweep_records`
	args := []any{}
	if chain != "" {
		query += ` WHERE chain = $1`
		args = append(args, chain)
	}
	query += ` ORDER BY id DESC LIMIT ` + fmt.Sprintf("%d", limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list sweep records: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []SweepRecord
	for rows.Next() {
		var r SweepRecord
		var created time.Time
		if err := rows.Scan(&r.ID, &r.Chain, &r.FromAddress, &r.ToAddress, &r.Token,
			&r.Amount, &r.GasTxHash, &r.SweepTxHash, &r.Status, &r.Error, &created, &r.JobVersion); err != nil {
			return nil, err
		}
		r.Amount = trimDecimalZeros(r.Amount)
		r.Error = rpc.SafeRecordedError(r.Error)
		r.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, r)
	}
	return out, rows.Err()
}

// DepositRecord is one deposit_transactions row for reconciliation.
type DepositRecord struct {
	ID          int64  `json:"id"`
	Chain       string `json:"chain"`
	TxHash      string `json:"tx_hash"`
	LogIndex    int    `json:"log_index"`
	FromAddress string `json:"from_address"`
	ToAddress   string `json:"to_address"`
	Token       string `json:"token"`
	TokenSymbol string `json:"token_symbol"`
	Amount      string `json:"amount"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
	CreatedAt   string `json:"created_at"`
	// NativePriceUSD/At/Source answer "which price, observed when" for a
	// native-coin deposit. Empty for stablecoins, whose amount is already USD.
	NativePriceUSD    string `json:"native_price_usd,omitempty"`
	NativePriceAt     string `json:"native_price_at,omitempty"`
	NativePriceSource string `json:"native_price_source,omitempty"`
	// Instant-credit reconciliation state. provisional=true with revoked_at
	// empty means the balance was credited at 0 confirmations and is still
	// inside the risk window; revoked_at non-empty means it was clawed back and
	// revoke_reason says why. ProvisionalAmount is the frozen credited amount
	// from the linked payment order.
	Provisional       bool    `json:"provisional"`
	ProvisionalAmount float64 `json:"provisional_amount,omitempty"`
	CreditedAt        string  `json:"credited_at,omitempty"`
	RevokedAt         string  `json:"revoked_at,omitempty"`
	RevokeReason      string  `json:"revoke_reason,omitempty"`
}

// scanDepositPrice fills the native settlement fields from nullable columns.
// Kept in one place so the three list/export queries cannot drift.
func (r *DepositRecord) scanDepositPrice(priceUSD sql.NullString, priceAt sql.NullTime, source sql.NullString) {
	r.NativePriceUSD = trimDecimalZeros(priceUSD.String)
	if priceAt.Valid {
		r.NativePriceAt = priceAt.Time.UTC().Format(time.RFC3339)
	}
	r.NativePriceSource = source.String
}

// scanDepositRecord reads one admin deposit row. The column list is shared by
// the paged list, the unpaged list and the CSV export, so the instant-credit
// reconciliation fields cannot appear in one surface but not another.
func scanDepositRecord(rows *sql.Rows) (DepositRecord, error) {
	var r DepositRecord
	var created time.Time
	var priceUSD, source sql.NullString
	var priceAt, creditedAt, revokedAt sql.NullTime
	var revokeReason string
	if err := rows.Scan(&r.ID, &r.Chain, &r.TxHash, &r.LogIndex, &r.FromAddress,
		&r.ToAddress, &r.Token, &r.Amount, &r.Status, &r.Reason, &created,
		&priceUSD, &priceAt, &source, &r.Provisional, &r.ProvisionalAmount,
		&creditedAt, &revokedAt, &revokeReason); err != nil {
		return r, err
	}
	r.TokenSymbol = tokenSymbol(r.Chain, r.Token)
	r.Amount = trimDecimalZeros(r.Amount)
	r.CreatedAt = created.UTC().Format(time.RFC3339)
	r.scanDepositPrice(priceUSD, priceAt, source)
	if creditedAt.Valid {
		r.CreditedAt = creditedAt.Time.UTC().Format(time.RFC3339)
	}
	if revokedAt.Valid {
		r.RevokedAt = revokedAt.Time.UTC().Format(time.RFC3339)
	}
	r.RevokeReason = revokeReason
	return r, nil
}

// hideBelowMinIgnoredSQL excludes sub-minimum dust rows (including
// address-poisoning probes) from listings while keeping the rows in
// deposit_transactions for scanner idempotency and replay guards.
const (
	hideBelowMinIgnoredSQL        = "NOT (status = 'ignored' AND COALESCE(reason, '') = '" + ledger.ReasonBelowMin + "')"
	hideBelowMinIgnoredAliasedSQL = "NOT (d.status = 'ignored' AND COALESCE(d.reason, '') = '" + ledger.ReasonBelowMin + "')"
)

func (s *Service) notifyUnmatchedDeposit(ctx context.Context, t scanner.Transfer, reason string) {
	if ledger.IsBelowMinReason(reason) {
		return
	}
	slog.Warn("[cryptopay] unmatched deposit",
		"chain", t.Chain, "tx", t.TxHash, "to", t.To, "reason", reason)
	push := s.getPushNotifier()
	if push == nil {
		return
	}
	amount := toDisplayAmount(t.Amount, tokenDecimals(t.Chain, t.Token))
	if err := push.PushToAdmins(ctx, "未匹配到账",
		fmt.Sprintf("%s 收到 %s（%s），未入账：%s",
			chainDisplayName(t.Chain), amount, shortAddr(t.To), reason),
		"deposit"); err != nil {
		slog.Warn("[cryptopay] unmatched deposit push failed", "error", err)
	}
}

// DepositSummary totals the deposit ledger for the console header.
type DepositSummary struct {
	Total    int64   `json:"total"`
	Credited int64   `json:"credited"`
	Pending  int64   `json:"pending"`
	Ignored  int64   `json:"ignored"`
	Amount   float64 `json:"amount"`
	// Provisional counts instant credits still inside the 0-confirmation risk
	// window; Revoked counts credits that were clawed back (a subset of the
	// reverted rows). Operators watch both when investigating a chain incident.
	Provisional int64 `json:"provisional"`
	Revoked     int64 `json:"revoked"`
}

// ListDepositsPaged returns a page plus whole-set counters. The console needs
// both: the rows to inspect and the totals that must not move when paging.
func (s *Service) ListDepositsPaged(ctx context.Context, chain, status string, limit, offset int) ([]DepositRecord, *DepositSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := " WHERE " + hideBelowMinIgnoredSQL
	args := []any{}
	if chain != "" {
		args = append(args, chain)
		where += fmt.Sprintf(" AND chain = $%d", len(args))
	}
	if status != "" {
		args = append(args, status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}

	var summary DepositSummary
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE status = 'credited'),
		       COUNT(*) FILTER (WHERE status = 'pending'),
		       COUNT(*) FILTER (WHERE status = 'ignored'),
		       COALESCE(SUM(amount) FILTER (WHERE status = 'credited'), 0),
		       COUNT(*) FILTER (WHERE status = 'credited' AND provisional),
		       COUNT(*) FILTER (WHERE revoked_at IS NOT NULL)
		  FROM deposit_transactions`+where, args...).
		Scan(&summary.Total, &summary.Credited, &summary.Pending, &summary.Ignored, &summary.Amount,
			&summary.Provisional, &summary.Revoked)
	if err != nil {
		return nil, nil, fmt.Errorf("deposit summary: %w", err)
	}

	query := `SELECT id, chain, tx_hash, log_index, from_address, to_address,
	                 token, amount::text, status, reason, created_at,
	                 COALESCE(CAST(native_price_usd AS TEXT), ''), native_price_at, COALESCE(native_price_source, ''),
	                 provisional,
	                 COALESCE((SELECT o.amount FROM payment_orders o WHERE o.id = deposit_transactions.order_id), 0) AS provisional_amount,
	                 credited_at, revoked_at, COALESCE(revoke_reason, '')
	            FROM deposit_transactions` + where +
		fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, nil, fmt.Errorf("list deposits: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []DepositRecord
	for rows.Next() {
		r, err := scanDepositRecord(rows)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, r)
	}
	return out, &summary, rows.Err()
}

// ListDepositsExportPage uses a descending primary-key cursor and deliberately
// skips the whole-ledger summary query. CSV export only needs rows; recomputing
// COUNT/SUM for every page repeats an increasingly expensive full table scan.
func (s *Service) ListDepositsExportPage(ctx context.Context, chain, status string, beforeID int64, limit int) ([]DepositRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	// Zero marks the first page; applying id < 0 would silently export no rows.
	where := " WHERE " + hideBelowMinIgnoredSQL
	var args []any
	if beforeID > 0 {
		where = " WHERE id < $1 AND " + hideBelowMinIgnoredSQL
		args = append(args, beforeID)
	}
	if chain != "" {
		args = append(args, chain)
		where += fmt.Sprintf(" AND chain = $%d", len(args))
	}
	if status != "" {
		args = append(args, status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	args = append(args, limit)
	query := `SELECT id, chain, tx_hash, log_index, from_address, to_address,
	                 token, amount::text, status, reason, created_at,
	                 COALESCE(CAST(native_price_usd AS TEXT), ''), native_price_at, COALESCE(native_price_source, ''),
	                 provisional,
	                 COALESCE((SELECT o.amount FROM payment_orders o WHERE o.id = deposit_transactions.order_id), 0) AS provisional_amount,
	                 credited_at, revoked_at, COALESCE(revoke_reason, '')
	            FROM deposit_transactions` + where +
		fmt.Sprintf(" ORDER BY id DESC LIMIT $%d", len(args))
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("export deposits: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []DepositRecord
	for rows.Next() {
		r, err := scanDepositRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DepositInfo is everything the standalone deposit page needs.
//
// There is deliberately no response-wide rate. A rate is a property of the
// asset being sent, not of the account: since native deposits settle at the
// market price observed when they are credited (PR #306), the old top-level
// `rate` told every client that 1 ETH was worth the stablecoin multiplier.
// Clients must read DepositAsset.Rate / MarketPriced instead.
type DepositInfo struct {
	Enabled   bool           `json:"enabled"`
	HDEnabled bool           `json:"hd_enabled"`
	Chains    []DepositChain `json:"chains"`
	// MinAmount / MaxAmount are the credit thresholds. A stablecoin is
	// compared by its token amount (already USD-denominated); a market-priced
	// asset is compared by USD notional (amount × price at credit time), so a
	// client must label them as USD for that asset, never as a coin amount.
	MinAmount float64 `json:"min_amount"`
	MaxAmount float64 `json:"max_amount"`
	// RateSource reports whether stablecoin deposits settle at the operator's
	// fixed custom rate ("custom") or OKX's C2C lowest-10 average ("okx_c2c").
	RateSource string `json:"rate_source,omitempty"`
	// RateUpdatedAt is the RFC3339 observation timestamp for the cached OKX
	// C2C rate when RateSource == "okx_c2c".
	RateUpdatedAt string `json:"rate_updated_at,omitempty"`
	// BonusPercent is the optional extra bonus percentage (e.g. 1 => +1%)
	// applied on top of the base USDT/USD conversion rate. Omitted when 0.
	BonusPercent float64 `json:"bonus_percent,omitempty"`
	// SharedAddress exposes embedded Shared-Address (EPUSDT-style) checkout
	// metadata when enabled. Omitted when disabled for backward compatibility.
	SharedAddress *SharedAddressDepositInfo `json:"shared_address,omitempty"`
}

// SharedAddressDepositInfo is the public checkout descriptor for embedded
// shared-address orders. Receive addresses are issued only upon order creation.
type SharedAddressDepositInfo struct {
	Enabled                bool                     `json:"enabled"`
	MinAmount              float64                  `json:"min_amount"`
	MaxAmount              float64                  `json:"max_amount"`
	OrderTTLMinutes        int                      `json:"order_ttl_minutes"`
	AmountStep             string                   `json:"amount_step"`
	MaxActiveOrdersPerUser int                      `json:"max_active_orders_per_user"`
	RateSource             string                   `json:"rate_source,omitempty"`
	Rate                   *float64                 `json:"rate,omitempty"`
	BonusPercent           float64                  `json:"bonus_percent,omitempty"`
	RateUpdatedAt          string                   `json:"rate_updated_at,omitempty"`
	Chains                 []SharedDepositChainInfo `json:"chains"`
}

// SharedDepositChainInfo describes one enabled chain in shared-address checkout.
type SharedDepositChainInfo struct {
	Chain         string   `json:"chain"`
	Tokens        []string `json:"tokens"`
	Confirmations int      `json:"confirmations"`
	EtaSeconds    *int64   `json:"eta_seconds"`
}

// OKXC2CRateCacheTTLSeconds exposes the 10-minute OKX C2C cache TTL in seconds.
const OKXC2CRateCacheTTLSeconds = int(usdtrate.CacheTTL / time.Second)

// SanitizeRateError scrubs URLs, credential pairs, and long hex strings from
// rate diagnostic messages so handlers outside internal/cryptopay can expose
// safe errors without importing internal/cryptopay/rpc directly.
func SanitizeRateError(message string) string {
	return rpc.SanitizeNodeMessage(message)
}

// CreditRatePreview summarizes the active or previewed USDT conversion rate
// for the admin panel.
type CreditRatePreview struct {
	Mode               string   `json:"mode"`
	ConfiguredMode     string   `json:"configured_mode"`
	CustomRate         float64  `json:"custom_rate"`
	BonusPercent       float64  `json:"bonus_percent"`
	BaseRate           *float64 `json:"base_rate,omitempty"`
	EffectiveRate      *float64 `json:"effective_rate,omitempty"`
	OKXRate            *float64 `json:"okx_rate,omitempty"`
	BinanceRate        *float64 `json:"binance_rate,omitempty"`
	OKXSampleCount     int      `json:"okx_sample_count,omitempty"`
	BinanceSampleCount int      `json:"binance_sample_count,omitempty"`
	Source             string   `json:"source,omitempty"`
	Cached             bool     `json:"cached"`
	CacheTTLSeconds    int      `json:"cache_ttl_seconds"`
	ObservedAt         string   `json:"observed_at,omitempty"`
	ExpiresAt          string   `json:"expires_at,omitempty"`
	SampleCount        int      `json:"sample_count,omitempty"`
	TotalOrders        int      `json:"total_orders,omitempty"`
	SamplePrices       []string `json:"sample_prices,omitempty"`
	Error              string   `json:"error,omitempty"`
}

type ledgerCreditRateAdapter struct {
	mode         string
	multiplier   float64
	bonusPercent float64
	provider     *usdtrate.Provider
}

func (a ledgerCreditRateAdapter) Quote(ctx context.Context) (ledger.CreditRateQuote, error) {
	bonus := a.bonusPercent
	if bonus <= 0 || bonus > maxCreditBonusPercent || math.IsNaN(bonus) || math.IsInf(bonus, 0) {
		bonus = 0
	}
	if a.mode == CreditRateModeOKXC2C {
		if a.provider == nil {
			return ledger.CreditRateQuote{}, fmt.Errorf("%w: okx c2c provider unavailable", usdtrate.ErrUnavailable)
		}
		q, err := a.provider.Quote(ctx)
		if err != nil {
			return ledger.CreditRateQuote{}, err
		}
		return ledger.CreditRateQuote{
			Rate:         ApplyCreditBonus(q.Rate, bonus),
			BaseRate:     q.Rate,
			BonusPercent: bonus,
			At:           q.At,
			Source:       q.Source,
		}, nil
	}
	if math.IsNaN(a.multiplier) || math.IsInf(a.multiplier, 0) || a.multiplier <= 0 {
		return ledger.CreditRateQuote{}, fmt.Errorf("credit multiplier must be positive")
	}
	baseRate := decimal.NewFromFloat(a.multiplier)
	return ledger.CreditRateQuote{
		Rate:         ApplyCreditBonus(baseRate, bonus),
		BaseRate:     baseRate,
		BonusPercent: bonus,
		Source:       CreditRateModeCustom,
	}, nil
}

func newLedgerCreditRateProvider(cfg CryptoConfig, provider *usdtrate.Provider) ledger.CreditRateProvider {
	return ledgerCreditRateAdapter{
		mode:         cfg.EffectiveCreditRateMode(),
		multiplier:   cfg.CreditMultiplier,
		bonusPercent: cfg.EffectiveCreditBonusPercent(),
		provider:     provider,
	}
}

func (s *Service) liveUSDTRateProvider(cfg CryptoConfig) *usdtrate.Provider {
	if s == nil {
		return nil
	}
	okxEndpoint := strings.TrimSpace(cfg.OKXC2CPriceURL)
	if okxEndpoint == "" || okxEndpoint == usdtrate.LegacyDefaultOKXC2CURL {
		okxEndpoint = usdtrate.DefaultOKXC2CURL
	}
	binanceEndpoint := strings.TrimSpace(cfg.BinanceC2CPriceURL)
	if binanceEndpoint == "" {
		binanceEndpoint = usdtrate.DefaultBinanceC2CURL
	}
	s.mu.RLock()
	p := s.usdtRate
	s.mu.RUnlock()
	if p != nil && p.Endpoint() == okxEndpoint && p.BinanceEndpoint() == binanceEndpoint {
		return p
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usdtRate != nil && s.usdtRate.Endpoint() == okxEndpoint && s.usdtRate.BinanceEndpoint() == binanceEndpoint {
		return s.usdtRate
	}
	currentOKX := strings.TrimSpace(s.config.OKXC2CPriceURL)
	if currentOKX == "" || currentOKX == usdtrate.LegacyDefaultOKXC2CURL {
		currentOKX = usdtrate.DefaultOKXC2CURL
	}
	currentBinance := strings.TrimSpace(s.config.BinanceC2CPriceURL)
	if currentBinance == "" {
		currentBinance = usdtrate.DefaultBinanceC2CURL
	}
	provider := usdtrate.NewDual(okxEndpoint, binanceEndpoint)
	if okxEndpoint == currentOKX && binanceEndpoint == currentBinance {
		s.usdtRate = provider
	}
	return provider
}

func (s *Service) liveCreditRateProvider(cfg CryptoConfig) ledger.CreditRateProvider {
	return newLedgerCreditRateProvider(cfg, s.liveUSDTRateProvider(cfg))
}

const (
	usdtRateDisplayTimeout = 3 * time.Second
	usdtRatePreviewTimeout = 10 * time.Second
)

// CreditRatePreview computes the effective USDT credit rate for the admin UI,
// optionally overriding the mode or forcing a live refresh of the OKX C2C cache.
func (s *Service) CreditRatePreview(parent context.Context, modeOverride string, refresh bool) CreditRatePreview {
	cfg := DefaultCryptoConfig()
	if s != nil {
		cfg = s.Config()
		if math.IsNaN(cfg.CreditMultiplier) || math.IsInf(cfg.CreditMultiplier, 0) || cfg.CreditMultiplier <= 0 {
			cfg.CreditMultiplier = DefaultCryptoConfig().CreditMultiplier
		}
	}
	configuredMode := cfg.EffectiveCreditRateMode()
	effectiveMode := configuredMode
	switch strings.ToLower(strings.TrimSpace(modeOverride)) {
	case CreditRateModeCustom:
		effectiveMode = CreditRateModeCustom
	case CreditRateModeOKXC2C:
		effectiveMode = CreditRateModeOKXC2C
	}
	bonusPercent := cfg.EffectiveCreditBonusPercent()
	preview := CreditRatePreview{
		Mode:            effectiveMode,
		ConfiguredMode:  configuredMode,
		CustomRate:      cfg.CreditMultiplier,
		BonusPercent:    bonusPercent,
		CacheTTLSeconds: OKXC2CRateCacheTTLSeconds,
	}
	if effectiveMode == CreditRateModeCustom {
		baseRate := cfg.CreditMultiplier
		effectiveRate := ApplyCreditBonusFloat(baseRate, bonusPercent)
		preview.BaseRate = &baseRate
		preview.EffectiveRate = &effectiveRate
		preview.Source = CreditRateModeCustom
		return preview
	}
	provider := s.liveUSDTRateProvider(cfg)
	if provider == nil {
		preview.Source = CreditRateModeOKXC2C
		preview.Error = usdtrate.ErrUnavailable.Error()
		return preview
	}
	ctx, cancel := context.WithTimeout(parent, usdtRatePreviewTimeout)
	defer cancel()
	var (
		quote usdtrate.Quote
		err   error
	)
	if refresh {
		quote, err = provider.Refresh(ctx)
	} else {
		quote, err = provider.Quote(ctx)
	}
	preview.Source = CreditRateModeOKXC2C
	if err != nil {
		preview.Error = rpc.SanitizeNodeMessage(err.Error())
		return preview
	}
	baseVal, _ := quote.Rate.Float64()
	if baseVal > 0 {
		preview.BaseRate = &baseVal
		effectiveVal := baseVal
		if bonusPercent > 0 {
			effectiveVal = roundDisplayRate(ApplyCreditBonus(quote.Rate, bonusPercent))
		}
		if effectiveVal > 0 {
			preview.EffectiveRate = &effectiveVal
		}
	}
	if quote.OKXRate != nil {
		if v := roundDisplayRate(*quote.OKXRate); v > 0 {
			preview.OKXRate = &v
		}
	}
	if quote.BinanceRate != nil {
		if v := roundDisplayRate(*quote.BinanceRate); v > 0 {
			preview.BinanceRate = &v
		}
	}
	preview.OKXSampleCount = quote.OKXSampleCount
	preview.BinanceSampleCount = quote.BinanceSampleCount
	preview.Cached = quote.Cached
	if !quote.At.IsZero() {
		preview.ObservedAt = quote.At.UTC().Format(time.RFC3339)
	}
	if !quote.ExpiresAt.IsZero() {
		preview.ExpiresAt = quote.ExpiresAt.UTC().Format(time.RFC3339)
	}
	preview.SampleCount = quote.SampleCount
	preview.TotalOrders = quote.TotalOrders
	preview.SamplePrices = slices.Clone(quote.SamplePrices)
	return preview
}

// DepositAsset is one asset a user can send to a chain's deposit address.
// Native distinguishes ETH/BNB from the ERC-20 tokens so the UI can label the
// asset correctly: the address and QR code are the same for both.
type DepositAsset struct {
	Symbol string `json:"symbol"`
	Native bool   `json:"native"`
	// MarketPriced marks an asset that is settled at the market price
	// observed when the deposit is credited (ETH, BNB). A fixed rate must
	// never be rendered for it: Rate is null.
	MarketPriced bool `json:"market_priced"`
	// Rate is how many balance units one whole asset is worth under the fixed
	// rate. It is set for stablecoins and null for market-priced assets,
	// where a constant number would misstate what the user receives.
	Rate *float64 `json:"rate"`
	// ReferencePriceUSD is a display-only quote for a market-priced asset
	// ("about $3,210 per ETH"). It is best-effort: absent whenever the feed is
	// unavailable, and it is never used to compute a credit.
	ReferencePriceUSD *string `json:"reference_price_usd,omitempty"`
}

// DepositChain is one chain's deposit address.
type DepositChain struct {
	Chain   string   `json:"chain"`
	Address string   `json:"address"`
	Tokens  []string `json:"tokens"` // supported symbols on this chain, e.g. ["USDT","USDC"]
	// Assets is Tokens with the native-coin flag, in the same order. Kept
	// alongside Tokens so an older client that only reads Tokens still shows
	// every accepted symbol.
	Assets []DepositAsset `json:"assets"`
	// EtaSeconds is the normal-path time to credit on this network, from the
	// same live measurement the network-status endpoint publishes. Null when
	// there is no fresh measurement; clients must render an unknown rather than
	// substitute a guess.
	EtaSeconds *int64 `json:"eta_seconds"`
	// InstantCredit reports whether this network credits on first detection
	// (0 confirmations) instead of waiting for the configured final depth.
	InstantCredit bool `json:"instant_credit"`
}

// nativeReferencePriceTimeout caps the whole "about $X" decoration pass, so a
// hung ticker can delay the deposit page by seconds but never fail it. The
// price is a courtesy for the user, not part of the credit calculation.
const nativeReferencePriceTimeout = 2 * time.Second

// DepositInfo resolves (assigning on first use when HD mode is enabled)
// the user's deposit options, including HD exclusive addresses and/or embedded
// Shared-Address checkout metadata.
func (s *Service) DepositInfo(ctx context.Context, userID int64) (*DepositInfo, error) {
	cfg := s.freshConfig(ctx)
	hdEnabled := cfg.Enabled
	sharedEnabled := !SharedAddressEnvDisabled() && cfg.SharedAddressEnabled()
	if !hdEnabled && !sharedEnabled {
		return &DepositInfo{Enabled: false, HDEnabled: false, Chains: []DepositChain{}}, nil
	}
	var assigned map[string]string
	if hdEnabled {
		var err error
		if s.addresses == nil {
			err = errors.New("hd deposit address pool unavailable")
		} else {
			families := make([]string, 0, 2)
			for _, chain := range cfg.Chains {
				if chain == ChainSolana {
					if strings.TrimSpace(cfg.RPC[ChainSolana]) != "" {
						families = append(families, addresses.FamilySolana)
					}
					continue
				}
				if IsEVMChain(chain) {
					families = append(families, addresses.FamilyEVM)
				}
			}
			assigned, err = s.addresses.GetOrAssign(ctx, userID, families...)
		}
		if err != nil {
			return nil, err
		}
	}
	info := buildDepositInfo(cfg, assigned)
	if solAddr := strings.TrimSpace(assigned[addresses.FamilySolana]); solAddr != "" && slices.Contains(cfg.Chains, ChainSolana) {
		s.MarkSolanaAddressHot(solAddr)
	}
	s.attachCreditRate(ctx, cfg, info)
	s.attachNativeReferencePrices(ctx, info)
	// ETA decoration is best effort: a missing measurement leaves the field
	// null, and the page must render without it.
	s.attachDepositETAs(ctx, info)
	return info, nil
}

// attachCreditRate populates stablecoin rates when okx_c2c mode is enabled.
// Failures are silent by design so an OKX blip never blocks users from viewing
// their deposit addresses; the UI falls back to settlement-time rate wording.
func (s *Service) attachCreditRate(parent context.Context, cfg CryptoConfig, info *DepositInfo) {
	if s == nil || info == nil || cfg.EffectiveCreditRateMode() != CreditRateModeOKXC2C {
		return
	}
	provider := s.liveUSDTRateProvider(cfg)
	if provider == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, usdtRateDisplayTimeout)
	defer cancel()
	quote, err := provider.Quote(ctx)
	if err != nil || quote.Rate.Sign() <= 0 {
		return
	}
	bonusPercent := cfg.EffectiveCreditBonusPercent()
	rateDec := quote.Rate
	if bonusPercent > 0 {
		rateDec = ApplyCreditBonus(quote.Rate, bonusPercent)
	}
	rateVal := roundDisplayRate(rateDec)
	if rateVal <= 0 {
		return
	}
	var updatedAt string
	if !quote.At.IsZero() {
		updatedAt = quote.At.UTC().Format(time.RFC3339)
		info.RateUpdatedAt = updatedAt
	}
	for ci := range info.Chains {
		for ai := range info.Chains[ci].Assets {
			asset := &info.Chains[ci].Assets[ai]
			if asset.MarketPriced {
				continue
			}
			v := rateVal
			asset.Rate = &v
		}
	}
	if info.SharedAddress != nil && info.SharedAddress.Enabled {
		v := rateVal
		info.SharedAddress.Rate = &v
		if updatedAt != "" {
			info.SharedAddress.RateUpdatedAt = updatedAt
		}
	}
}

// attachDepositETAs decorates the deposit page with the same normal-path ETA
// the network-status endpoint computes, so both surfaces tell one story.
func (s *Service) attachDepositETAs(ctx context.Context, info *DepositInfo) {
	if s == nil || info == nil || (len(info.Chains) == 0 && (info.SharedAddress == nil || len(info.SharedAddress.Chains) == 0)) {
		return
	}
	report := s.DepositNetworkStatus(ctx)
	byChain := make(map[string]DepositNetworkStatusRow, len(report.Networks))
	for _, row := range report.Networks {
		byChain[row.Chain] = row
	}
	for i := range info.Chains {
		if row, ok := byChain[info.Chains[i].Chain]; ok && row.EtaSeconds != nil {
			value := *row.EtaSeconds
			info.Chains[i].EtaSeconds = &value
		}
	}
	if info.SharedAddress != nil {
		for i := range info.SharedAddress.Chains {
			ch := &info.SharedAddress.Chains[i]
			row, ok := byChain[ch.Chain]
			if !ok || row.BacklogSeconds == nil {
				continue
			}
			// Shared-address mode NEVER uses instant credit; compute final-depth ETA.
			if eta := depositETA(ch.Chain, int64(ch.Confirmations), false, row.BacklogSeconds); eta != nil {
				ch.EtaSeconds = eta
			}
		}
	}
}

// buildDepositInfo renders the public deposit page from config alone. Kept
// pure so the pricing contract can be tested without a database: every asset
// declares how it is priced, and only fixed-rate assets carry a rate directly.
func buildDepositInfo(cfg CryptoConfig, assigned map[string]string) *DepositInfo {
	rateMode := cfg.EffectiveCreditRateMode()
	bonusPercent := cfg.EffectiveCreditBonusPercent()
	var rate float64
	if rateMode == CreditRateModeCustom {
		base := cfg.CreditMultiplier
		if math.IsNaN(base) || math.IsInf(base, 0) || base <= 0 {
			base = DefaultCryptoConfig().CreditMultiplier
		}
		rate = ApplyCreditBonusFloat(base, bonusPercent)
	}
	hdEnabled := cfg.Enabled
	sharedEnabled := cfg.SharedAddressEnabled()
	info := &DepositInfo{
		Enabled:      hdEnabled || sharedEnabled,
		HDEnabled:    hdEnabled,
		Chains:       []DepositChain{},
		MinAmount:    cfg.CreditMinAmount,
		MaxAmount:    cfg.CreditMaxAmount,
		RateSource:   rateMode,
		BonusPercent: bonusPercent,
	}
	if hdEnabled {
		for _, chain := range cfg.Chains {
			family := addresses.FamilyEVM
			if chain == ChainSolana {
				if !hasConfiguredRPCEndpoint(cfg.RPC[ChainSolana]) {
					continue
				}
				family = addresses.FamilySolana
			}
			address := assigned[family]
			if address == "" {
				continue
			}
			symbols := make([]string, 0, len(watchedTokens[chain]))
			assets := make([]DepositAsset, 0, len(watchedTokens[chain]))
			for _, token := range watchedTokens[chain] {
				if token.Symbol == "" {
					continue
				}
				symbols = append(symbols, token.Symbol)
				asset := DepositAsset{Symbol: token.Symbol, Native: token.Native}
				if token.Native {
					// Native coin: settled at the market price at credit time, so
					// no fixed rate is exposed at all.
					asset.MarketPriced = true
				} else if rateMode == CreditRateModeCustom {
					// Stablecoin: under custom mode, the configured fixed multiplier
					// applies directly. Under okx_c2c mode, attachCreditRate fills the
					// live cached lowest-10 average (or leaves nil if unavailable).
					fixed := rate
					asset.Rate = &fixed
				}
				assets = append(assets, asset)
			}
			if len(symbols) == 0 {
				continue
			}
			info.Chains = append(info.Chains, DepositChain{
				Chain:         chain,
				Address:       address,
				Tokens:        symbols,
				Assets:        assets,
				InstantCredit: cfg.InstantCreditOn(),
			})
		}
	}
	if sharedEnabled {
		sa := cfg.SharedAddress
		sharedInfo := &SharedAddressDepositInfo{
			Enabled:                true,
			MinAmount:              sa.MinAmount,
			MaxAmount:              sa.MaxAmount,
			OrderTTLMinutes:        sa.OrderTTLMinutes,
			AmountStep:             sa.AmountStep,
			MaxActiveOrdersPerUser: sa.MaxActiveOrdersPerUser,
			RateSource:             rateMode,
			BonusPercent:           bonusPercent,
			Chains:                 []SharedDepositChainInfo{},
		}
		if rateMode == CreditRateModeCustom && rate > 0 {
			fixed := rate
			sharedInfo.Rate = &fixed
		}
		for _, chain := range cfg.EnabledSharedChains() {
			entry := sa.Chains[chain]
			sharedInfo.Chains = append(sharedInfo.Chains, SharedDepositChainInfo{
				Chain:         chain,
				Tokens:        slices.Clone(entry.Tokens),
				Confirmations: requiredSharedConfirmations(chain, cfg),
			})
		}
		info.SharedAddress = sharedInfo
	}
	return info
}

// attachNativeReferencePrices fills ReferencePriceUSD for market-priced assets.
// Every failure path is silent by design: no quote, stale quote, unmapped
// chain, no configured feed or an exhausted time budget all leave the field
// absent. The deposit page must render with or without a market quote.
func (s *Service) attachNativeReferencePrices(parent context.Context, info *DepositInfo) {
	pricer := s.liveNativePricer()
	if info == nil || pricer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, nativeReferencePriceTimeout)
	defer cancel()
	for ci := range info.Chains {
		chain := info.Chains[ci].Chain
		for ai := range info.Chains[ci].Assets {
			asset := &info.Chains[ci].Assets[ai]
			if !asset.MarketPriced || asset.ReferencePriceUSD != nil {
				continue
			}
			if ctx.Err() != nil {
				// The budget is spent: leave the remaining assets unquoted
				// rather than making the page wait for another exchange call.
				return
			}
			quote, err := pricer.Quote(ctx, chain)
			if err != nil || !quote.Usable(time.Now()) {
				continue
			}
			price := trimDecimalZeros(quote.USD.String())
			asset.ReferencePriceUSD = &price
		}
	}
}

// UserDepositRecord is one deposit row for the user's own history.
type UserDepositRecord struct {
	Chain     string  `json:"chain"`
	TxHash    string  `json:"tx_hash"`
	Token     string  `json:"token"`
	Amount    string  `json:"amount"`
	Status    string  `json:"status"`
	Reason    string  `json:"reason,omitempty"` // human text for non-credited rows
	CreatedAt string  `json:"created_at"`
	Credited  float64 `json:"credited"`
	// CreditedKnown distinguishes a resolved settlement amount from legacy
	// credited rows whose payment order can no longer be resolved. A numeric
	// zero must not be presented as a confirmed zero-credit result.
	CreditedKnown *bool `json:"credited_known,omitempty"`
	// BlockNumber, Confirmations and RequiredConfirmations drive the
	// "confirming n/m" progress for pending deposits.
	BlockNumber           uint64 `json:"block_number"`
	Confirmations         int    `json:"confirmations"`
	RequiredConfirmations int    `json:"required_confirmations"`
	// Instant-credit reconciliation state. Provisional marks a credit that was
	// added at 0 confirmations and is still inside the risk window; RevokedAt
	// marks one the chain later invalidated and that was automatically clawed
	// back. Status is rewritten to "provisional" / "revoked" so clients do not
	// have to re-derive the user-facing wording from internal ledger columns.
	Provisional  bool   `json:"provisional"`
	CreditedAt   string `json:"credited_at,omitempty"`
	RevokedAt    string `json:"revoked_at,omitempty"`
	RevokeReason string `json:"revoke_reason,omitempty"`
}

// User-facing deposit statuses derived from the instant-credit flags. The raw
// ledger keeps status='credited' + provisional and status='reverted' +
// revoked_at; users only need to know "临时入账" and "已回滚".
const (
	userDepositStatusProvisional = "provisional"
	userDepositStatusRevoked     = "revoked"
)

// MarkSolanaAddressHot promotes a user's Solana deposit address to the 5s hot
// polling tier for the next 30 minutes. Safe to call when Solana is disabled.
func (s *Service) MarkSolanaAddressHot(address string) {
	if s == nil {
		return
	}
	s.mu.RLock()
	sw := s.solanaWorker
	s.mu.RUnlock()
	if sw != nil {
		sw.MarkHot(address)
	}
}

func (s *Service) invalidateSolanaAddressSnapshot(address string) {
	if s == nil {
		return
	}
	s.mu.RLock()
	sw := s.solanaWorker
	s.mu.RUnlock()
	if sw != nil {
		sw.InvalidateAddressSnapshot(address)
	}
}

// ownSolanaWalletAddressesStrict returns the operator's Solana wallet addresses
// (HotWalletSolana + cached Vault Hot Solana pubkey via hotResolver) preserving
// exact Base58 casing. Fails closed when a configured wallet cannot resolve its
// Solana fee-payer pubkey so hot-wallet transfers are never miscredited as deposits.
func (s *Service) ownSolanaWalletAddressesStrict(ctx context.Context) ([]string, error) {
	var out []string
	if hot := strings.TrimSpace(s.Config().HotWalletSolana); validSolanaAddress(hot) {
		out = append(out, hot)
	}
	s.mu.RLock()
	hasWallet := s.wallet != nil
	s.mu.RUnlock()
	if !hasWallet {
		return out, nil
	}
	gas, err := s.hotSolanaAddress(ctx)
	if err != nil {
		return nil, err
	}
	if validSolanaAddress(gas) && (len(out) == 0 || out[0] != gas) {
		out = append(out, gas)
	}
	return out, nil
}

// ownSolanaWalletAddresses is the best-effort wrapper for read-only deposit
// history display; scanning and verify-tx paths use ownSolanaWalletAddressesStrict.
func (s *Service) ownSolanaWalletAddresses(ctx context.Context) []string {
	out, err := s.ownSolanaWalletAddressesStrict(ctx)
	if err == nil {
		return out
	}
	if hot := strings.TrimSpace(s.Config().HotWalletSolana); validSolanaAddress(hot) {
		return []string{hot}
	}
	return nil
}

// ownWalletAddresses returns the operator's wallet addresses lowercased for
// comparison. A lookup failure is reported as an empty list: the deposit list
// must still render when the wallet service is having a bad minute.
func (s *Service) ownWalletAddresses(ctx context.Context) []string {
	var out []string
	if hot := strings.TrimSpace(s.Config().HotWalletEVM); validEVMAddress(hot) {
		out = append(out, strings.ToLower(hot))
	}
	addr, err := s.HotAddresses(ctx)
	if err != nil {
		return out
	}
	if gas := strings.TrimSpace(addr.EVM); validEVMAddress(gas) {
		lowered := strings.ToLower(gas)
		if len(out) == 0 || out[0] != lowered {
			out = append(out, lowered)
		}
	}
	return out
}

// UserDepositHistory lists the caller's deposits against their addresses.
func (s *Service) UserDepositHistory(ctx context.Context, userID int64, limit int) ([]UserDepositRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// A gas top-up we send to fund a sweep is our own money moving, so it is not
	// a deposit the user should see — least of all as an uncredited row. Rows
	// recorded before the scanner learned to skip them are filtered here.
	query := `
		SELECT d.chain, d.tx_hash, d.token, d.amount::text, d.status, d.reason, d.created_at,
		       COALESCE(o.amount, 0), d.log_index, d.order_id, d.block_number, d.confirmations,
		       d.provisional, d.credited_at, d.revoked_at, COALESCE(d.revoke_reason, '')
		  FROM deposit_transactions d
		  JOIN deposit_addresses a ON
		       (a.chain = 'evm' AND d.chain <> 'solana' AND lower(a.address) = lower(d.to_address))
		       OR (a.chain = 'solana' AND d.chain = 'solana' AND a.address = d.to_address)
		  LEFT JOIN payment_orders o ON o.id = d.order_id AND o.user_id = a.user_id
		 WHERE a.user_id = $1 AND ` + hideBelowMinIgnoredAliasedSQL
	args := []any{userID}
	if own := s.ownWalletAddresses(ctx); len(own) > 0 {
		placeholders := make([]string, 0, len(own))
		for _, addr := range own {
			args = append(args, addr)
			placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
		}
		query += fmt.Sprintf(" AND NOT (d.chain <> 'solana' AND d.token = 'native' AND lower(d.from_address) IN (%s))",
			strings.Join(placeholders, ", "))
	}
	if ownSol := s.ownSolanaWalletAddresses(ctx); len(ownSol) > 0 {
		placeholders := make([]string, 0, len(ownSol))
		for _, addr := range ownSol {
			args = append(args, addr)
			placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
		}
		query += fmt.Sprintf(" AND NOT (d.chain = 'solana' AND d.token = 'native' AND d.from_address IN (%s))",
			strings.Join(placeholders, ", "))
	}
	args = append(args, limit)
	query += fmt.Sprintf(" ORDER BY d.id DESC LIMIT $%d", len(args))
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("user deposit history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	required := s.Config().Confirmations
	var out []UserDepositRecord
	legacy := map[string][]int{}
	for rows.Next() {
		var r UserDepositRecord
		var created time.Time
		var logIndex int
		var orderID sql.NullInt64
		var creditedAt, revokedAt sql.NullTime
		var provisional bool
		var revokeReason string
		if err := rows.Scan(&r.Chain, &r.TxHash, &r.Token, &r.Amount, &r.Status, &r.Reason, &created, &r.Credited, &logIndex, &orderID,
			&r.BlockNumber, &r.Confirmations, &provisional, &creditedAt, &revokedAt, &revokeReason); err != nil {
			return nil, err
		}
		r.Provisional = provisional
		r.RevokeReason = revokeReason
		if creditedAt.Valid {
			r.CreditedAt = creditedAt.Time.UTC().Format(time.RFC3339)
		}
		r.RequiredConfirmations = required[r.Chain]
		if r.Status == "credited" && r.Confirmations < r.RequiredConfirmations {
			// Rows credited before the counter existed stored 0. Credit already
			// required full depth, so show the requirement instead of 0/n.
			r.Confirmations = r.RequiredConfirmations
		}
		if r.Status == "credited" {
			known := orderID.Valid
			r.CreditedKnown = &known
		}
		// The user sees the symbol; the raw contract stays internal.
		r.Token = tokenSymbol(r.Chain, r.Token)
		r.Amount = trimDecimalZeros(r.Amount)
		// Rejected transfers must say why: a bare "ignored" badge reads as a
		// random failure and invites support tickets. The machine code goes
		// out as-is; the UI localizes it with the current thresholds.
		r.CreatedAt = created.UTC().Format(time.RFC3339)
		if r.Status != "credited" {
			r.Credited = 0
		} else if !orderID.Valid {
			_, identity := depositOrderIdentity(r.Chain, r.TxHash, logIndex)
			legacy[identity] = append(legacy[identity], len(out))
		}
		// Derive the user-facing state after the raw ledger status has been used
		// above: a revoked credit is no longer "credited" to the user, and a
		// provisional one already moved the balance but is not final yet.
		if revokedAt.Valid {
			r.RevokedAt = revokedAt.Time.UTC().Format(time.RFC3339)
			r.Status = userDepositStatusRevoked
		} else if r.Status == "credited" && r.Provisional {
			r.Status = userDepositStatusProvisional
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// Old credited rows predate order_id linking. Resolve all deterministic
	// identities in one indexed batch, without repricing or per-row queries.
	if len(legacy) > 0 {
		args := []any{userID}
		params := make([]string, 0, len(legacy))
		for identity := range legacy {
			args = append(args, identity)
			params = append(params, fmt.Sprintf("$%d", len(args)))
		}
		orders, err := s.db.QueryContext(ctx, `SELECT out_trade_no, amount FROM payment_orders
			WHERE user_id = $1 AND payment_type = 'crypto' AND status = 'COMPLETED'
			AND out_trade_no IN (`+strings.Join(params, ",")+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("load historical credit amounts: %w", err)
		}
		defer func() { _ = orders.Close() }()
		for orders.Next() {
			var identity string
			var amount float64
			if err := orders.Scan(&identity, &amount); err != nil {
				return nil, err
			}
			for _, index := range legacy[identity] {
				out[index].Credited = amount
				known := true
				out[index].CreditedKnown = &known
			}
		}
		if err := orders.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// applyRPCLimits publishes the operator-declared per-endpoint capabilities so
// the scanner can size an eth_getLogs before sending it. Replacing the whole
// registry means removing an entry takes effect on reload, and an empty map
// restores the previous "learn the limit by rejection" behaviour.
func applyRPCLimits(cfg CryptoConfig) {
	limits := make(map[string]rpc.EndpointLimits, len(cfg.RPCLimits))
	for endpoint, declared := range cfg.RPCLimits {
		limits[endpoint] = rpc.EndpointLimits{
			MaxBlocks:    declared.MaxBlocks,
			MaxAddresses: declared.MaxAddresses,
		}
	}
	rpc.ReplaceEndpointLimits(limits)
}

// startConfigPoller watches config even when this instance delegates scanning
// or the initial load failed. Its lifetime is independent of worker reloads.
func (s *Service) startConfigPoller(parent context.Context, interval time.Duration) {
	if !cryptoWorkersAllowed() {
		return
	}
	if interval <= 0 {
		interval = time.Minute
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.configCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	s.configCancel, s.configDone = cancel, done
	go func() {
		defer close(done)
		defer cancel()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkCtx, checkCancel := context.WithTimeout(ctx, 30*time.Second)
				reloaded, err := s.reloadIfConfigChanged(checkCtx)
				checkCancel()
				if err != nil && ctx.Err() == nil {
					slog.Error("[cryptopay] config reload check failed", "error", rpc.SanitizeNodeMessage(err.Error()))
				} else if reloaded {
					slog.Info("[cryptopay] stored config applied")
				}
			}
		}
	}()
}

// reloadIfConfigChanged compares with the last stored config processed, not the
// locally paused snapshot. Failed loads and transient guard errors retry; an
// unchanged config with a real security incident never rebuilds workers.
func (s *Service) reloadIfConfigChanged(ctx context.Context) (bool, error) {
	// A long manual sweep may own this lock. Skip this tick rather than
	// blocking the independent watcher (and its cancellation) behind it.
	if !s.sweepMu.TryLock() {
		return false, nil
	}
	defer s.sweepMu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.mu.RLock()
	last, retry, closed := s.configFingerprint, s.reloadFailed, s.closed
	s.mu.RUnlock()
	if closed {
		return false, context.Canceled
	}
	stored, err := LoadConfig(ctx, s.settings)
	var fingerprint string
	if err == nil {
		fingerprint, err = configFingerprint(stored)
	}
	if err != nil {
		s.mu.Lock()
		s.reloadFailed = true
		s.mu.Unlock()
		return false, err
	}
	if fingerprint == last && !retry {
		s.mu.Lock()
		s.configCheckedAt = time.Now()
		s.mu.Unlock()
		return false, nil
	}
	if err := s.applyConfigLocked(ctx, stored, fingerprint); err != nil {
		return false, err
	}
	return true, nil
}
