// Package cryptopay implements the built-in crypto deposit channel:
// per-user HD deposit addresses, on-chain scanning, crediting and sweeps.
//
// Everything in this package is additive and disabled by default; when
// CryptoConfig.Enabled is false the process behaves exactly as before.
package cryptopay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/nativeprice"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/usdtrate"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gagliardetto/solana-go"
	"github.com/shopspring/decimal"
)

// Setting keys live under the "crypto." namespace so fork users who never
// enable the channel are unaffected.
const (
	SettingKeyCryptoConfig = "crypto.config"

	// CreditRateModeCustom settles 1 USDT at the fixed CreditMultiplier.
	CreditRateModeCustom = usdtrate.SourceCustom
	// CreditRateModeOKXC2C settles 1 USDT at the combined Binance + OKX C2C
	// sell-USDT top-5 trimmed average price cached for 10 minutes (keeping the
	// "okx_c2c" identifier for backward compatibility with stored configs).
	CreditRateModeOKXC2C = usdtrate.SourceOKXC2C

	maxCreditMultiplier       = 1000
	maxCreditBonusPercent     = 100
	creditRateDisplayScale    = 6
	creditBonusPrecisionScale = 4
)

// Chain identifiers supported for deposits. EVM chains share one address.
const (
	ChainBSC      = "bsc"
	ChainEthereum = "ethereum"
	ChainPolygon  = "polygon"
	ChainPlasma   = "plasma"
	ChainArbitrum = "arbitrum"
	ChainBase     = "base"
	ChainXLayer   = "xlayer"
	ChainSolana   = "solana"
)

var evmChains = []string{ChainBSC, ChainEthereum, ChainPolygon, ChainPlasma, ChainArbitrum, ChainBase, ChainXLayer}

// IsEVMChain reports whether chain uses the shared EVM address.
func IsEVMChain(chain string) bool {
	for _, c := range evmChains {
		if c == chain {
			return true
		}
	}
	return false
}

// KnownChain reports whether chain is supported at all.
func KnownChain(chain string) bool {
	return IsEVMChain(chain) || chain == ChainSolana
}

// RPC protection bounds. These are deliberately conservative: a typo that
// stalls every call or disables scanning must be rejected, not clamped.
const (
	maxRPCThrottleMs = 10_000
	maxRPCRatePerSec = rpc.MaxRatePerSec
	maxRPCBlocks     = 100_000
	maxRPCAddresses  = 10_000

	// Scanner & RPC tuning defaults and validation bounds.
	DefaultScanIntervalSeconds           = 5
	minScanIntervalSeconds               = 1
	maxScanIntervalSeconds               = 3600
	DefaultObserveHeadIntervalSeconds    = 5
	minObserveHeadIntervalSeconds        = 1
	maxObserveHeadIntervalSeconds        = 3600
	DefaultRecentReplayIntervalSeconds   = 20
	minRecentReplayIntervalSeconds       = 1
	maxRecentReplayIntervalSeconds       = 86400
	DefaultRecentReplayWindow            = 2000
	minRecentReplayWindow                = 1
	maxRecentReplayWindow                = 100_000
	DefaultRecentReplayBatchBlocks       = 500
	minRecentReplayBatchBlocks           = 1
	maxRecentReplayBatchBlocks           = 100_000
	DefaultGetLogsAddressBatchSize       = 200
	minGetLogsAddressBatchSize           = 1
	maxGetLogsAddressBatchSize           = 10_000
	DefaultCreditedRecheckIntervalSec    = 60
	minCreditedRecheckIntervalSec        = 1
	maxCreditedRecheckIntervalSec        = 3600
	DefaultProvisionalRecheckIntervalSec = 10
	minProvisionalRecheckIntervalSec     = 1
	maxProvisionalRecheckIntervalSec     = 3600
	DefaultCreditedRecheckWindowMinutes  = 60
	minCreditedRecheckWindowMinutes      = 1
	maxCreditedRecheckWindowMinutes      = 1440
	DefaultIdleGuardIntervalSeconds      = 5
	minIdleGuardIntervalSeconds          = 1
	maxIdleGuardIntervalSeconds          = 3600
	DefaultChainProofTTLSeconds          = 300
	minChainProofTTLSeconds              = 10
	maxChainProofTTLSeconds              = 86400
	DefaultNodeStatusTickSeconds         = 60
	minNodeStatusTickSeconds             = 5
	maxNodeStatusTickSeconds             = 3600
	DefaultNodeStatusCacheTTLSeconds     = 5
	minNodeStatusCacheTTLSeconds         = 1
	maxNodeStatusCacheTTLSeconds         = 300

	// Embedded Shared-Address (EPUSDT-style) defaults and bounds.
	DefaultSharedMinAmount                = 10.0
	minSharedMinAmount                    = 0.1
	maxSharedMinAmount                    = 100000.0
	DefaultSharedMaxAmount                = 5000.0
	maxSharedMaxAmount                    = 1000000.0
	DefaultSharedOrderTTLMinutes          = 15
	minSharedOrderTTLMinutes              = 5
	maxSharedOrderTTLMinutes              = 120
	DefaultSharedAmountStep               = "0.01"
	DefaultSharedMaxActiveOrdersPerUser   = 1
	minSharedMaxActiveOrdersPerUser       = 1
	maxSharedMaxActiveOrdersPerUser       = 5
	DefaultSharedUserCooldownSeconds      = 60
	minSharedUserCooldownSeconds          = 0
	maxSharedUserCooldownSeconds          = 3600
	DefaultSharedSlotReuseCooldownMinutes = 15
	minSharedSlotReuseCooldownMinutes     = 5
	maxSharedSlotReuseCooldownMinutes     = 120
)

// CryptoConfig is the persisted configuration (JSON in settings).
type CryptoConfig struct {
	Enabled bool     `json:"enabled"`
	Chains  []string `json:"chains"`

	// RPC endpoints per chain; comma-separated list for rotation.
	RPC map[string]string `json:"rpc"`

	// RPCLimits records what each endpoint accepts in one eth_getLogs.
	// Keyed by endpoint URL. Without it the scanner can only discover a limit
	// by being rejected, which costs a request per attempt and lets one strict
	// provider in a rotation throttle the whole chain.
	RPCLimits map[string]RPCEndpointLimits `json:"rpc_limits,omitempty"`

	// RPCThrottleMs paces calls to each endpoint. Public providers rate-limit
	// per endpoint and the scanner is bursty: one pass fires several batches per
	// chain across several chains. Without pacing a burst gets 429 and, because
	// the pool rotates on failure, the next endpoint is burned too. Zero
	// disables pacing and keeps the previous behaviour. Keep it small: a scan pass
	// is hundreds of calls, and every call waits its turn.
	RPCThrottleMs int `json:"rpc_throttle_ms,omitempty"`

	// RPCRatePerSec is the ceiling, in calls per second, of the adaptive pacing
	// every RPC endpoint gets. A healthy endpoint is never held below it; an HTTP
	// 429 halves the rate (and honours Retry-After) and answers without one bring
	// it back. 0 (unset) means the default, 40 calls/second, which a scan pass does
	// not reach: raise it for a paid plan, and to take the ceiling out of the way
	// enter the maximum, 1000 (429 handling still applies). Unlike rpc_throttle_ms
	// this is not a fixed spacing, so it cannot stretch a scan pass the way that did.
	RPCRatePerSec int `json:"rpc_rate_per_sec,omitempty"`

	// Sweep settings.
	SweepGlobalThreshold float64            `json:"sweep_global_threshold"`
	SweepMinPerAddress   map[string]float64 `json:"sweep_min_per_address"`
	GasTopUp             map[string]float64 `json:"gas_topup"`
	HotWalletEVM         string             `json:"hot_wallet_evm"`
	HotWalletSolana      string             `json:"hot_wallet_solana"`

	// Confirmations required before crediting, per chain.
	//
	// With instant credit on these become the FINAL depth: the balance lands on
	// the first verified observation and these confirmations only promote the
	// provisional credit to final (no second balance movement). With instant
	// credit off they gate the credit exactly as before.
	Confirmations map[string]int `json:"confirmations"`

	// InstantCreditEnabled credits a deposit as soon as the first observation
	// is verified on the canonical chain, i.e. at 0 confirmations. A reorg or a
	// failed/replaced transaction then automatically revokes the credited
	// amount. Pointer-typed on purpose: a config stored before this switch
	// existed must default to ON, and a plain bool would read as OFF.
	InstantCreditEnabled *bool `json:"instant_credit_enabled,omitempty"`
	// InstantCreditMinAmount is the credited-amount floor (USD, the same unit
	// as the balance credit) for the instant path. A transfer below it keeps
	// the confirmation-gated path. 0 means every amount is eligible.
	InstantCreditMinAmount float64 `json:"instant_credit_min_amount"`

	// ScanRange caps the block span of one eth_getLogs call per chain.
	// Providers enforce different limits (some public X Layer endpoints cap
	// at 100 blocks); missing key = use the built-in default (2000).
	ScanRange map[string]int `json:"scan_range"`

	// ScanConcurrency overrides the log-batch and native-block worker count per
	// chain. Missing or zero keeps the automatic public-node limit; 1..64 is explicit.
	ScanConcurrency map[string]int `json:"scan_concurrency"`

	// Scanner polling, replay, recheck, guard and node-status cadence tuning.
	// Zero/nil retains the shipped backward-compatible default.
	ScanIntervalSeconds int            `json:"scan_interval_seconds,omitempty"`
	ScanIntervalByChain map[string]int `json:"scan_interval_by_chain"`
	ObserveHeadEnabled  *bool          `json:"observe_head_enabled,omitempty"`
	// ObserveHeadIntervalSeconds is a global minimum interval between
	// unconfirmed head observations on due scan ticks. Because it is global
	// while ScanIntervalByChain is per-chain, each chain's observation cadence
	// remains bounded by its effective ScanInterval (max(ScanInterval,
	// ObserveHeadIntervalSeconds)), preserving per-chain RPC throttling and
	// per-pass head-security coverage before instant credit.
	ObserveHeadIntervalSeconds        int `json:"observe_head_interval_seconds,omitempty"`
	RecentReplayIntervalSeconds       int `json:"recent_replay_interval_seconds,omitempty"`
	RecentReplayWindow                int `json:"recent_replay_window,omitempty"`
	RecentReplayBatchBlocks           int `json:"recent_replay_batch_blocks,omitempty"`
	GetLogsAddressBatchSize           int `json:"get_logs_address_batch_size,omitempty"`
	CreditedRecheckIntervalSeconds    int `json:"credited_recheck_interval_seconds,omitempty"`
	ProvisionalRecheckIntervalSeconds int `json:"provisional_recheck_interval_seconds,omitempty"`
	CreditedRecheckWindowMinutes      int `json:"credited_recheck_window_minutes,omitempty"`
	IdleGuardIntervalSeconds          int `json:"idle_guard_interval_seconds,omitempty"`
	ChainProofTTLSeconds              int `json:"chain_proof_ttl_seconds,omitempty"`
	NodeStatusTickSeconds             int `json:"node_status_tick_seconds,omitempty"`
	NodeStatusCacheTTLSeconds         int `json:"node_status_cache_ttl_seconds,omitempty"`

	// Crediting.
	CreditMinAmount  float64 `json:"credit_min_amount"`
	CreditMaxAmount  float64 `json:"credit_max_amount"`
	CreditMultiplier float64 `json:"credit_multiplier"`
	// CreditBonusPercent adds an optional percentage bonus on top of the resolved
	// USDT/USD credit rate (0 = disabled; e.g. 1 means +1% => base_rate * 1.01).
	// Applies uniformly to both custom fixed rate and OKX C2C modes, as well as
	// both stablecoin and native-coin deposits.
	CreditBonusPercent float64 `json:"credit_bonus_percent"`
	// CreditRateMode selects whether deposits convert 1 USDT / 1 USD notional
	// using the fixed CreditMultiplier ("custom", default) or the combined
	// Binance + OKX C2C sell-USDT top-5 trimmed average cached for 10 minutes ("okx_c2c").
	CreditRateMode string `json:"credit_rate_mode,omitempty"`
	// OKXC2CPriceURL optionally overrides OKX's public C2C order-book URL.
	// Empty uses usdtrate.DefaultOKXC2CURL.
	OKXC2CPriceURL string `json:"okx_c2c_price_url,omitempty"`
	// BinanceC2CPriceURL optionally overrides Binance's public C2C search URL.
	// Empty uses usdtrate.DefaultBinanceC2CURL.
	BinanceC2CPriceURL string `json:"binance_c2c_price_url,omitempty"`

	// NativePriceURL is the market feed that settles native-coin (ETH/BNB)
	// deposits. It is a ticker endpoint: the symbol is passed either as
	// Binance's `?symbol=` query parameter or through a `{symbol}` placeholder
	// in the URL. Empty uses nativeprice.DefaultBaseURL. Native deposits are
	// never credited without a fresh quote from this feed.
	NativePriceURL string `json:"native_price_url"`

	// HotIndex is the HD index of the hot/gas wallet. 0 = the first derived
	// address, which is also the default hot wallet.
	HotIndex uint32 `json:"hot_index"`

	// SweepAuto enables the scheduled sweep run (still manual by default).
	SweepAuto bool `json:"sweep_auto"`
	// AutoGasOnDeposit triggers non-blocking gas pre-top-up when a user deposit
	// credits an address whose unswept token balance reaches the sweep threshold.
	// Pointer-typed so configs stored before this field default to ON.
	AutoGasOnDeposit *bool `json:"auto_gas_on_deposit,omitempty"`
	// SweepConcurrency sets the bounded per-chain worker pool size for sweep runs.
	// Nil/0 defaults to 4; normalized to 1..8.
	SweepConcurrency *int `json:"sweep_concurrency,omitempty"`

	// NativeScan selects how native-coin (ETH/BNB) deposits are discovered.
	// "blocks" (default) keeps the per-block eth_getBlockByNumber scan: one
	// request per block, so the count follows the chain's block rate. "txlist"
	// is the optional account-API path: one request per watched address per
	// poll interval, so the request count scales with addresses × interval
	// instead of with the block rate.
	NativeScan string `json:"native_scan"`
	// NativePollSeconds paces the native poll. Default 10. It is deliberately a
	// wall-clock interval, not a block window: in txlist mode the cost is
	// addresses × (86400 / interval); in blocks mode it paces the hot-wallet
	// native-outflow guard.
	NativePollSeconds int `json:"native_poll_seconds"`
	// ExplorerAPIKey authenticates the account API. When it is empty the
	// txlist scan reports an error and keeps its cursor instead of silently
	// falling back to the block-rate scan, which would exhaust the provider
	// plan.
	ExplorerAPIKey string `json:"explorer_api_key"`
	// ExplorerAPIURL overrides the account-API root per chain (no query
	// string). The v2 endpoints receive chainid from the client.
	ExplorerAPIURL map[string]string `json:"explorer_api_url"`

	// SweepDestinationLock pins the sweep destination that was in force when
	// the browser-held signer shards were created. Without it, an attacker who
	// owns the host can rewrite hot_wallet_evm/hot_wallet_solana in settings and
	// the next sweep sends every deposit to the attacker's address. The lock
	// turns that silent rewrite into a 409; changing it requires the dedicated
	// sweep-destination endpoint with 2FA and the risk phrase.
	SweepDestinationLock *SweepDestinationLock `json:"sweep_destination_lock,omitempty"`

	// Notify delivers a best-effort message for every sensitive wallet action.
	// Optional and disabled by default: channels are operator-managed and never
	// hard-coded in the repository.
	Notify *CryptoNotifyConfig `json:"notify,omitempty"`

	// SharedAddress configures the optional embedded Shared-Address (EPUSDT-style)
	// USDT/USDC payment mode. Nil or Enabled=false leaves existing HD mode unchanged.
	SharedAddress *CryptoSharedAddressConfig `json:"shared_address,omitempty"`

	// EVMForwarder configures the optional CREATE2 minimal-proxy forwarder mode
	// for EVM deposits (24/7 gas-only operator sweeping without Shamir Share B
	// unlocks). Nil or Enabled=false preserves 100% legacy HD EOA behavior.
	// Private keys are NEVER stored here; the operator key comes strictly from
	// the CRYPTO_FORWARDER_OPERATOR_KEY environment variable.
	EVMForwarder *EVMForwarderConfig `json:"evm_forwarder,omitempty"`
}

// Read-only process environment variables for hard-pinning Mode 3 CREATE2
// forwarder contract parameters and disabling embedded shared-address mode.
// When ANY CRYPTO_FORWARDER_PIN_* variable is set (except explicit false on
// CRYPTO_FORWARDER_PIN_ENABLED), TREASURY, HUB, and INIT_CODE_HASH are all
// required and strictly validated fail-closed, and they overlay
// settings.crypto.config on every load/normalize/poll so DB mutations cannot
// redirect sweeps, disable Mode 3, or forge forwarder trust anchors.
const (
	EnvSharedAddressDisabled         = "CRYPTO_SHARED_ADDRESS_DISABLED"
	EnvForwarderPinEnabled           = "CRYPTO_FORWARDER_PIN_ENABLED"
	EnvForwarderPinTreasury          = "CRYPTO_FORWARDER_PIN_TREASURY"
	EnvForwarderPinHub               = "CRYPTO_FORWARDER_PIN_HUB"
	EnvForwarderPinInitCodeHash      = "CRYPTO_FORWARDER_PIN_INIT_CODE_HASH"
	EnvForwarderPinRetiredHubs       = "CRYPTO_FORWARDER_PIN_RETIRED_HUBS"
	EnvForwarderPinRetiredTreasuries = "CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES"
)

// ErrForwarderEnvPinned is returned when the admin config API tries to modify
// CREATE2 forwarder parameters that are hard-pinned by process environment vars.
var ErrForwarderEnvPinned = infraerrors.Conflict(
	"FORWARDER_ENV_PINNED",
	"CREATE2 归集合约参数已通过服务端环境变量锁定（CRYPTO_FORWARDER_PIN_*），禁止通过后台配置修改 enabled / treasury / hub_addresses / init_code_hash / retired_hubs / retired_treasuries",
)

// SharedAddressEnvDisabled reports whether process-level
// CRYPTO_SHARED_ADDRESS_DISABLED disables embedded shared-address deposit mode
// regardless of DB settings. Malformed non-empty values fail closed (disabled).
func SharedAddressEnvDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvSharedAddressDisabled))) {
	case "", "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func parseForwarderPinEnabledEnv() (bool, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvForwarderPinEnabled))) {
	case "", "0", "false", "no", "off":
		return false, nil
	case "1", "true", "yes", "on":
		return true, nil
	default:
		return false, fmt.Errorf("crypto config: %s must be a boolean (true/false/1/0)", EnvForwarderPinEnabled)
	}
}

// ForwarderEnvPinEnabled reports whether CRYPTO_FORWARDER_PIN_ENABLED forces
// Mode 3 CREATE2 forwarder mode to remain enabled (malformed values fail closed).
func ForwarderEnvPinEnabled() bool {
	pinned, err := parseForwarderPinEnabledEnv()
	return err != nil || pinned
}

// ForwarderEnvPinned reports whether any CRYPTO_FORWARDER_PIN_* process
// environment variable is configured.
func ForwarderEnvPinned() bool {
	return ForwarderEnvPinEnabled() ||
		strings.TrimSpace(os.Getenv(EnvForwarderPinTreasury)) != "" ||
		strings.TrimSpace(os.Getenv(EnvForwarderPinHub)) != "" ||
		strings.TrimSpace(os.Getenv(EnvForwarderPinInitCodeHash)) != "" ||
		strings.TrimSpace(os.Getenv(EnvForwarderPinRetiredHubs)) != "" ||
		strings.TrimSpace(os.Getenv(EnvForwarderPinRetiredTreasuries)) != ""
}

// RetiredForwarderHub records a previously deployed KedayaDepositHub + Treasury
// pair kept for sweeping residual deposits and validating historical CREATE2
// forwarder addresses during/after a Hub or Treasury rotation. New deposit
// address allocations strictly use ONLY the active Hub.
type RetiredForwarderHub struct {
	Treasury     string            `json:"treasury"`
	HubAddresses map[string]string `json:"hub_addresses"`
	InitCodeHash string            `json:"init_code_hash"`
}

// EVMForwarderConfig holds non-secret on-chain CREATE2 forwarder settings.
// Only the 7 supported EVM chains are allowed (never Solana, never private keys).
type EVMForwarderConfig struct {
	Enabled           bool                  `json:"enabled"`
	AutoRotateLegacy  *bool                 `json:"auto_rotate_legacy,omitempty"`
	Treasury          string                `json:"treasury"`
	HubAddresses      map[string]string     `json:"hub_addresses,omitempty"`
	InitCodeHash      string                `json:"init_code_hash"`
	AllowedTokens     map[string][]string   `json:"allowed_tokens,omitempty"`
	RetiredHubs       []RetiredForwarderHub `json:"retired_hubs,omitempty"`
	RetiredTreasuries []string              `json:"retired_treasuries,omitempty"`
}

// AutoRotateLegacyEnabled reports whether existing Mode 1 HD EOA deposit
// addresses should lazily rotate to Mode 3 CREATE2 forwarders (with the old
// HD EOA demoted to creditable 'legacy' status).
func (fc *EVMForwarderConfig) AutoRotateLegacyEnabled() bool {
	return fc != nil && fc.AutoRotateLegacy != nil && *fc.AutoRotateLegacy
}

func cloneRetiredForwarderHubs(src []RetiredForwarderHub) []RetiredForwarderHub {
	if len(src) == 0 {
		return nil
	}
	out := make([]RetiredForwarderHub, len(src))
	for i, rh := range src {
		out[i] = RetiredForwarderHub{
			Treasury:     rh.Treasury,
			InitCodeHash: rh.InitCodeHash,
			HubAddresses: maps.Clone(rh.HubAddresses),
		}
	}
	return out
}

func cloneEVMForwarderConfig(src *EVMForwarderConfig) *EVMForwarderConfig {
	if src == nil {
		return nil
	}
	cp := *src
	if src.AutoRotateLegacy != nil {
		v := *src.AutoRotateLegacy
		cp.AutoRotateLegacy = &v
	}
	if src.HubAddresses != nil {
		cp.HubAddresses = maps.Clone(src.HubAddresses)
	}
	if src.AllowedTokens != nil {
		cp.AllowedTokens = make(map[string][]string, len(src.AllowedTokens))
		for chain, tokens := range src.AllowedTokens {
			cp.AllowedTokens[chain] = slices.Clone(tokens)
		}
	}
	cp.RetiredHubs = cloneRetiredForwarderHubs(src.RetiredHubs)
	if len(src.RetiredTreasuries) > 0 {
		cp.RetiredTreasuries = slices.Clone(src.RetiredTreasuries)
	} else {
		cp.RetiredTreasuries = nil
	}
	return &cp
}

// EVMForwarderEnabled reports whether optional CREATE2 EVM forwarder mode is active.
func (cfg CryptoConfig) EVMForwarderEnabled() bool {
	return cfg.EVMForwarder != nil && cfg.EVMForwarder.Enabled
}

// ForwarderHubForChain returns the normalized configured Hub address for an EVM chain.
func (cfg CryptoConfig) ForwarderHubForChain(chain string) (string, bool) {
	if !cfg.EVMForwarderEnabled() || !IsEVMChain(chain) {
		return "", false
	}
	addr := strings.TrimSpace(cfg.EVMForwarder.HubAddresses[chain])
	if !validEVMAddress(addr) {
		return "", false
	}
	return strings.ToLower(addr), true
}

// ForwarderAllocationHub resolves the deterministic Hub address used for newly
// allocated shared EVM deposit addresses. Because all enabled EVM chains share
// one user deposit address, every enabled EVM chain in cfg.Chains must have a
// configured Hub and all configured EVM hubs must agree on a single
// deterministic CREATE2 Hub address; partial or conflicting hubs fail closed.
func (cfg CryptoConfig) ForwarderAllocationHub() (string, error) {
	if !cfg.EVMForwarderEnabled() {
		return "", nil
	}
	var resolved string
	checkHub := func(chain, raw string, required bool) error {
		addr := strings.ToLower(strings.TrimSpace(raw))
		if addr == "" {
			if required {
				return fmt.Errorf("crypto config: evm_forwarder.hub_addresses[%q] is required while %s is enabled", chain, chain)
			}
			return nil
		}
		if !validEVMAddress(addr) {
			return fmt.Errorf("crypto config: evm_forwarder hub_addresses[%q] is invalid", chain)
		}
		if resolved == "" {
			resolved = addr
			return nil
		}
		if !strings.EqualFold(resolved, addr) {
			return fmt.Errorf("crypto config: evm_forwarder hub_addresses must share one deterministic hub address across EVM chains for shared deposit address allocation")
		}
		return nil
	}
	for _, chain := range cfg.Chains {
		if !IsEVMChain(chain) {
			continue
		}
		if err := checkHub(chain, cfg.EVMForwarder.HubAddresses[chain], true); err != nil {
			return "", err
		}
	}
	for _, chain := range evmChains {
		if err := checkHub(chain, cfg.EVMForwarder.HubAddresses[chain], false); err != nil {
			return "", err
		}
	}
	if resolved == "" {
		return "", fmt.Errorf("crypto config: evm_forwarder has no configured EVM hub address")
	}
	return resolved, nil
}

// CryptoSharedChainConfig configures one EVM chain's shared receiving wallet
// and accepted non-native stablecoin symbols.
type CryptoSharedChainConfig struct {
	Enabled        bool     `json:"enabled"`
	ReceiveAddress string   `json:"receive_address"`
	Tokens         []string `json:"tokens"`
}

// CryptoSharedAddressConfig configures embedded Shared-Address (EPUSDT-style)
// payment orders with unique payable-amount suffix matching.
type CryptoSharedAddressConfig struct {
	Enabled                  bool                               `json:"enabled"`
	Chains                   map[string]CryptoSharedChainConfig `json:"chains,omitempty"`
	MinAmount                float64                            `json:"min_amount"`
	MaxAmount                float64                            `json:"max_amount"`
	OrderTTLMinutes          int                                `json:"order_ttl_minutes"`
	AmountStep               string                             `json:"amount_step"`
	MaxActiveOrdersPerUser   int                                `json:"max_active_orders_per_user"`
	UserCooldownSeconds      int                                `json:"user_cooldown_seconds"`
	SlotReuseCooldownMinutes int                                `json:"slot_reuse_cooldown_minutes"`
}

// DefaultSharedAddressConfig returns the disabled default shared-address policy.
func DefaultSharedAddressConfig() CryptoSharedAddressConfig {
	return CryptoSharedAddressConfig{
		Enabled:                  false,
		Chains:                   map[string]CryptoSharedChainConfig{},
		MinAmount:                DefaultSharedMinAmount,
		MaxAmount:                DefaultSharedMaxAmount,
		OrderTTLMinutes:          DefaultSharedOrderTTLMinutes,
		AmountStep:               DefaultSharedAmountStep,
		MaxActiveOrdersPerUser:   DefaultSharedMaxActiveOrdersPerUser,
		UserCooldownSeconds:      DefaultSharedUserCooldownSeconds,
		SlotReuseCooldownMinutes: DefaultSharedSlotReuseCooldownMinutes,
	}
}

func cloneSharedAddressConfig(src *CryptoSharedAddressConfig) *CryptoSharedAddressConfig {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Chains != nil {
		cp.Chains = make(map[string]CryptoSharedChainConfig, len(src.Chains))
		for chain, entry := range src.Chains {
			cp.Chains[chain] = CryptoSharedChainConfig{
				Enabled:        entry.Enabled,
				ReceiveAddress: entry.ReceiveAddress,
				Tokens:         slices.Clone(entry.Tokens),
			}
		}
	}
	return &cp
}

// SharedAddressEnabled reports whether embedded shared-address mode is enabled.
func (cfg CryptoConfig) SharedAddressEnabled() bool {
	if SharedAddressEnvDisabled() {
		return false
	}
	return cfg.SharedAddress != nil && cfg.SharedAddress.Enabled
}

// requiredSharedConfirmations returns the mandatory final-confirmation depth
// for shared-address orders on chain, never below the chain's built-in minimum
// (e.g., 64 on Ethereum, 3 on BSC, 5 on Polygon/Base/Arbitrum/Plasma/XLayer)
// even when HD-only mode configures confirmations=0 while shared orders drain.
func requiredSharedConfirmations(chain string, cfg CryptoConfig) int {
	minDef := DefaultCryptoConfig().Confirmations[chain]
	if minDef < 1 {
		minDef = 1
	}
	if conf := cfg.Confirmations[chain]; conf > minDef {
		return conf
	}
	return minDef
}

// EnabledSharedChains returns enabled EVM chains in deterministic evmChains order.
func (cfg CryptoConfig) EnabledSharedChains() []string {
	if !cfg.SharedAddressEnabled() {
		return nil
	}
	out := make([]string, 0, len(cfg.SharedAddress.Chains))
	for _, chain := range evmChains {
		entry, ok := cfg.SharedAddress.Chains[chain]
		if ok && entry.Enabled && validEVMAddress(entry.ReceiveAddress) && len(entry.Tokens) > 0 {
			out = append(out, chain)
		}
	}
	return out
}

// EffectiveScanChains returns the union of chains that need on-chain scanning
// (HD chains when cfg.Enabled, plus enabled shared-address chains when SharedAddress.Enabled).
func (cfg CryptoConfig) EffectiveScanChains() []string {
	seen := make(map[string]bool, len(evmChains)+1)
	var out []string
	if cfg.Enabled {
		for _, chain := range cfg.Chains {
			if KnownChain(chain) && !seen[chain] {
				seen[chain] = true
				out = append(out, chain)
			}
		}
	}
	if cfg.SharedAddressEnabled() {
		for _, chain := range cfg.EnabledSharedChains() {
			if !seen[chain] {
				seen[chain] = true
				out = append(out, chain)
			}
		}
	}
	return out
}

// CryptoNotifyConfig is the operator-managed notification channel set.
type CryptoNotifyConfig struct {
	Enabled bool `json:"enabled"`
	// WebhookURL receives one HTTP POST with a JSON body. A Bark device URL
	// (https://api.day.app/<device-key>) works because the payload also carries
	// the title/body fields Bark expects.
	WebhookURL string `json:"webhook_url,omitempty"`
	// Email reuses the gateway's existing SMTP configuration. Empty disables
	// the email channel.
	Email string `json:"email,omitempty"`
}

// maxNotifyURLBytes bounds the webhook URL so a mistyped config cannot push a
// megabytes-long value into the settings row.
const maxNotifyURLBytes = 2048

// DefaultCryptoConfig returns the disabled default with sane thresholds.
func DefaultCryptoConfig() CryptoConfig {
	return CryptoConfig{
		Enabled:              false,
		Chains:               []string{ChainBSC},
		RPC:                  map[string]string{},
		SweepGlobalThreshold: 1000,
		SweepMinPerAddress: map[string]float64{
			ChainBSC: 3, ChainEthereum: 3, ChainPolygon: 3, ChainPlasma: 3,
			ChainArbitrum: 3, ChainBase: 3, ChainXLayer: 3,
			ChainSolana: 1,
		},
		GasTopUp: map[string]float64{
			ChainBSC: 0.002, ChainEthereum: 0.008, ChainPolygon: 0.5, ChainPlasma: 0.005,
			ChainArbitrum: 0.0008, ChainBase: 0.0008, ChainXLayer: 0.002,
		},
		AutoGasOnDeposit: boolPtr(true),
		SweepConcurrency: intPtr(defaultSweepConcurrency),
		Confirmations: map[string]int{
			ChainBSC: 3, ChainEthereum: 64, ChainPolygon: 5, ChainPlasma: 5,
			ChainArbitrum: 5, ChainBase: 5, ChainXLayer: 5,
			ChainSolana: 1,
		},
		// Instant credit is the shipped default (the whole point of the
		// feature); the switch exists so an operator can fall back to the old
		// confirmation-gated behaviour with one config write. 0 = no floor.
		InstantCreditEnabled:   boolPtr(true),
		InstantCreditMinAmount: 0,
		// Conservative spans that every known public endpoint accepts:
		// X Layer's public RPC rejects anything over 100 blocks.
		ScanRange: map[string]int{
			ChainBSC: 2000, ChainEthereum: 2000, ChainPolygon: 2000, ChainPlasma: 2000,
			ChainArbitrum: 2000, ChainBase: 2000, ChainXLayer: 100,
			ChainSolana: 100,
		},
		ScanConcurrency:                   map[string]int{},
		ScanIntervalSeconds:               DefaultScanIntervalSeconds,
		ScanIntervalByChain:               map[string]int{},
		ObserveHeadEnabled:                boolPtr(true),
		ObserveHeadIntervalSeconds:        DefaultObserveHeadIntervalSeconds,
		RecentReplayIntervalSeconds:       DefaultRecentReplayIntervalSeconds,
		RecentReplayWindow:                DefaultRecentReplayWindow,
		RecentReplayBatchBlocks:           DefaultRecentReplayBatchBlocks,
		GetLogsAddressBatchSize:           DefaultGetLogsAddressBatchSize,
		CreditedRecheckIntervalSeconds:    DefaultCreditedRecheckIntervalSec,
		ProvisionalRecheckIntervalSeconds: DefaultProvisionalRecheckIntervalSec,
		CreditedRecheckWindowMinutes:      DefaultCreditedRecheckWindowMinutes,
		IdleGuardIntervalSeconds:          DefaultIdleGuardIntervalSeconds,
		ChainProofTTLSeconds:              DefaultChainProofTTLSeconds,
		NodeStatusTickSeconds:             DefaultNodeStatusTickSeconds,
		NodeStatusCacheTTLSeconds:         DefaultNodeStatusCacheTTLSeconds,
		// 0.001 keeps probe deposits creditable; 10000 caps one transfer so a
		// fat-fingered amount cannot mint an absurd balance in one go.
		CreditMinAmount: 0.001,
		CreditMaxAmount: 10000,
		// 1 USDT credits 6.7 balance units (operator-confirmed 2026-10-12).
		CreditMultiplier:   6.7,
		CreditRateMode:     CreditRateModeCustom,
		OKXC2CPriceURL:     usdtrate.DefaultOKXC2CURL,
		BinanceC2CPriceURL: usdtrate.DefaultBinanceC2CURL,
		NativePriceURL:     nativeprice.DefaultBaseURL,
		// The block scan is the default native source. The address poll is an
		// operator choice: it costs one request per address per interval
		// instead of one request per block, but needs an explorer key.
		NativeScan:        NativeScanBlocks,
		NativePollSeconds: DefaultNativePollSeconds,
		ExplorerAPIURL:    DefaultExplorerAPIURLs(),
	}
}

const (
	defaultSweepConcurrency = 4
	minSweepConcurrency     = 1
	maxSweepConcurrency     = 8
)

// boolPtr returns a pointer to v; used for tri-state config switches whose
// zero value must be distinguishable from "not configured".
func boolPtr(v bool) *bool { return &v }

func intPtr(v int) *int { return &v }

// InstantCreditOn reports whether deposits are credited before finality. A
// config that predates the switch (nil) reads as ON, matching the default.
func (cfg CryptoConfig) InstantCreditOn() bool {
	return cfg.InstantCreditEnabled == nil || *cfg.InstantCreditEnabled
}

// AutoGasOnDepositOn reports whether deposit credits enqueue non-blocking gas
// pre-top-ups. A nil pointer (pre-feature stored config) reads as ON.
func (cfg CryptoConfig) AutoGasOnDepositOn() bool {
	return cfg.AutoGasOnDeposit == nil || *cfg.AutoGasOnDeposit
}

// ObserveHeadOn reports whether unconfirmed head observation is enabled.
// A nil pointer (pre-feature stored config) reads as ON.
func (cfg CryptoConfig) ObserveHeadOn() bool {
	return cfg.ObserveHeadEnabled == nil || *cfg.ObserveHeadEnabled
}

// EffectiveCreditRateMode returns the normalized USDT credit rate mode
// ("custom" or "okx_c2c"), defaulting to "custom" for legacy configs.
func (cfg CryptoConfig) EffectiveCreditRateMode() string {
	if strings.EqualFold(strings.TrimSpace(cfg.CreditRateMode), CreditRateModeOKXC2C) {
		return CreditRateModeOKXC2C
	}
	return CreditRateModeCustom
}

// EffectiveCreditBonusPercent returns the sanitized deposit bonus percentage
// in [0, maxCreditBonusPercent] rounded to creditBonusPrecisionScale. Non-finite,
// out-of-range, or sub-display-precision values resolve to 0 so an unvalidated
// in-memory struct can never mint unbounded bonus credit or render as "+0%".
func (cfg CryptoConfig) EffectiveCreditBonusPercent() float64 {
	if math.IsNaN(cfg.CreditBonusPercent) || math.IsInf(cfg.CreditBonusPercent, 0) ||
		cfg.CreditBonusPercent <= 0 || cfg.CreditBonusPercent > maxCreditBonusPercent {
		return 0
	}
	rounded, _ := decimal.NewFromFloat(cfg.CreditBonusPercent).Round(creditBonusPrecisionScale).Float64()
	if rounded <= 0 {
		return 0
	}
	return rounded
}

// ApplyCreditBonus returns baseRate * (1 + bonusPercent/100) using exact decimal
// arithmetic (base-10 shift, unaffected by DivisionPrecision). When bonusPercent
// is non-positive, sub-precision, or out of range, baseRate is returned unchanged.
func ApplyCreditBonus(baseRate decimal.Decimal, bonusPercent float64) decimal.Decimal {
	if baseRate.Sign() <= 0 || math.IsNaN(bonusPercent) || math.IsInf(bonusPercent, 0) ||
		bonusPercent <= 0 || bonusPercent > maxCreditBonusPercent {
		return baseRate
	}
	bonusDec := decimal.NewFromFloat(bonusPercent).Round(creditBonusPrecisionScale)
	if bonusDec.Sign() <= 0 {
		return baseRate
	}
	factor := decimal.NewFromInt(1).Add(bonusDec.Shift(-2))
	return baseRate.Mul(factor)
}

// roundDisplayRate rounds a positive rate to creditRateDisplayScale for clean
// preview/API display, while preserving the unrounded positive value if
// rounding would collapse a tiny valid rate (such as 0.0000002) to zero.
func roundDisplayRate(d decimal.Decimal) float64 {
	if d.Sign() <= 0 {
		return 0
	}
	if rounded := d.Round(creditRateDisplayScale); rounded.Sign() > 0 {
		v, _ := rounded.Float64()
		return v
	}
	v, _ := d.Float64()
	return v
}

// ApplyCreditBonusFloat applies bonusPercent to a positive float64 base rate
// with decimal arithmetic rounded to creditRateDisplayScale so preview/display
// values stay consistent with ledger settlement without binary float noise.
func ApplyCreditBonusFloat(baseRate, bonusPercent float64) float64 {
	if math.IsNaN(baseRate) || math.IsInf(baseRate, 0) || baseRate <= 0 {
		return baseRate
	}
	if math.IsNaN(bonusPercent) || math.IsInf(bonusPercent, 0) || bonusPercent <= 0 || bonusPercent > maxCreditBonusPercent {
		return baseRate
	}
	return roundDisplayRate(ApplyCreditBonus(decimal.NewFromFloat(baseRate), bonusPercent))
}

// EffectiveScanIntervalSeconds returns the periodic scan interval for chain,
// honouring a per-chain override when positive and falling back to the global
// scan_interval_seconds (or DefaultScanIntervalSeconds).
func (cfg CryptoConfig) EffectiveScanIntervalSeconds(chain string) int {
	if v := cfg.ScanIntervalByChain[chain]; v > 0 {
		return v
	}
	if cfg.ScanIntervalSeconds > 0 {
		return cfg.ScanIntervalSeconds
	}
	return DefaultScanIntervalSeconds
}

// MinWorkerScanInterval returns the base ticker interval needed to satisfy
// every enabled EVM chain's effective scan interval (falling back to the global
// scan_interval_seconds when no EVM chain is enabled).
func (cfg CryptoConfig) MinWorkerScanInterval() time.Duration {
	best := 0
	chains := cfg.EffectiveScanChains()
	if len(chains) == 0 {
		chains = cfg.Chains
	}
	for _, chain := range chains {
		if !KnownChain(chain) {
			continue
		}
		if sec := cfg.EffectiveScanIntervalSeconds(chain); sec > 0 && (best == 0 || sec < best) {
			best = sec
		}
	}
	if best <= 0 {
		best = cfg.ScanIntervalSeconds
	}
	if best <= 0 {
		best = DefaultScanIntervalSeconds
	}
	return time.Duration(best) * time.Second
}

// EffectiveSweepConcurrency returns the bounded per-chain worker pool size
// (default 4, clamped to 1..8).
func (cfg CryptoConfig) EffectiveSweepConcurrency() int {
	if cfg.SweepConcurrency == nil || *cfg.SweepConcurrency <= 0 {
		return defaultSweepConcurrency
	}
	return clampInt(*cfg.SweepConcurrency, minSweepConcurrency, maxSweepConcurrency)
}

// DefaultExplorerAPIURLs returns the Etherscan v2 account-API roots. Both
// Etherscan and BscScan v2 answer module=account&action=txlist; the client
// appends the chainid the v2 API requires.
func DefaultExplorerAPIURLs() map[string]string {
	return map[string]string{
		ChainEthereum: "https://api.etherscan.io/v2/api",
		ChainBSC:      "https://api.bscscan.com/v2/api",
	}
}

// explorerChainIDs maps a chain to the chainid parameter of its account API.
func explorerChainIDs() map[string]int64 {
	return map[string]int64{
		ChainEthereum: 1,
		ChainBSC:      56,
	}
}

// normalizeRPCLimits validates operator-declared eth_getLogs limits. The map
// is keyed by the full endpoint URL, which may contain credentials, so callers
// must never expose it without fresh 2FA. A key must either match an endpoint
// currently in the rotation or be an absolute http(s) URL, which lets an
// operator pre-declare a provider before adding it to rpc.
func normalizeRPCLimits(cfg *CryptoConfig) error {
	if len(cfg.RPCLimits) == 0 {
		cfg.RPCLimits = nil
		return nil
	}
	configured := configuredRPCEndpoints(cfg.RPC)
	limits := make(map[string]RPCEndpointLimits, len(cfg.RPCLimits))
	for endpoint, value := range cfg.RPCLimits {
		key := strings.TrimSpace(endpoint)
		if key == "" {
			return fmt.Errorf("crypto config: rpc_limits endpoint must not be empty")
		}
		if value.MaxBlocks > maxRPCBlocks {
			return fmt.Errorf("crypto config: rpc_limits max_blocks must be <= %d", maxRPCBlocks)
		}
		if value.MaxAddresses < 0 || value.MaxAddresses > maxRPCAddresses {
			return fmt.Errorf("crypto config: rpc_limits max_addresses must be between 0 and %d", maxRPCAddresses)
		}
		if _, ok := configured[rpcEndpointKey(key)]; !ok && !validRPCURL(key) {
			return fmt.Errorf("crypto config: rpc_limits endpoint must match a configured RPC endpoint or be an absolute http(s) URL")
		}
		limits[key] = value
	}
	cfg.RPCLimits = limits
	return nil
}

// normalizeNativeScan validates the address-based native scan settings. It
// refuses values that would make the poller useless (a typo'd mode, a poll
// interval that drains the provider plan) instead of clamping them silently.
func normalizeNativeScan(cfg *CryptoConfig, def CryptoConfig, allowLegacyHTTP bool) error {
	switch strings.ToLower(strings.TrimSpace(cfg.NativeScan)) {
	case "":
		cfg.NativeScan = def.NativeScan
	case NativeScanTxList:
		cfg.NativeScan = NativeScanTxList
	case NativeScanBlocks:
		cfg.NativeScan = NativeScanBlocks
	default:
		return fmt.Errorf("crypto config: native_scan must be %q or %q", NativeScanTxList, NativeScanBlocks)
	}
	if cfg.NativePollSeconds == 0 {
		cfg.NativePollSeconds = def.NativePollSeconds
	}
	if cfg.NativePollSeconds < 10 || cfg.NativePollSeconds > 3600 {
		return fmt.Errorf("crypto config: native_poll_seconds must be between 10 and 3600")
	}
	cfg.ExplorerAPIKey = strings.TrimSpace(cfg.ExplorerAPIKey)
	urls := make(map[string]string, len(def.ExplorerAPIURL))
	for chain, root := range def.ExplorerAPIURL {
		urls[chain] = root
	}
	for chain, root := range cfg.ExplorerAPIURL {
		key := strings.ToLower(strings.TrimSpace(chain))
		root = strings.Trim(root, " ")
		if _, ok := explorerChainIDs()[key]; !ok {
			continue
		}
		if root == "" {
			continue // keep the built-in default for this chain
		}
		if !validPublicExplorerURL(root, allowLegacyHTTP) {
			return fmt.Errorf("crypto config: explorer_api_url for chain %q must be a public absolute https URL without query string", chain)
		}
		urls[key] = strings.TrimSuffix(root, "/")
	}
	cfg.ExplorerAPIURL = urls
	return nil
}

func validateBoundedInt(name string, value *int, defVal, low, high int) error {
	if *value == 0 {
		*value = defVal
		return nil
	}
	if *value < low || *value > high {
		return fmt.Errorf("crypto config: %s must be between %d and %d", name, low, high)
	}
	return nil
}

func normalizeScanTuning(cfg *CryptoConfig, def CryptoConfig) error {
	checks := []struct {
		name      string
		target    *int
		defVal    int
		low, high int
	}{
		{"scan_interval_seconds", &cfg.ScanIntervalSeconds, def.ScanIntervalSeconds, minScanIntervalSeconds, maxScanIntervalSeconds},
		{"observe_head_interval_seconds", &cfg.ObserveHeadIntervalSeconds, def.ObserveHeadIntervalSeconds, minObserveHeadIntervalSeconds, maxObserveHeadIntervalSeconds},
		{"recent_replay_interval_seconds", &cfg.RecentReplayIntervalSeconds, def.RecentReplayIntervalSeconds, minRecentReplayIntervalSeconds, maxRecentReplayIntervalSeconds},
		{"recent_replay_window", &cfg.RecentReplayWindow, def.RecentReplayWindow, minRecentReplayWindow, maxRecentReplayWindow},
		{"recent_replay_batch_blocks", &cfg.RecentReplayBatchBlocks, def.RecentReplayBatchBlocks, minRecentReplayBatchBlocks, maxRecentReplayBatchBlocks},
		{"get_logs_address_batch_size", &cfg.GetLogsAddressBatchSize, def.GetLogsAddressBatchSize, minGetLogsAddressBatchSize, maxGetLogsAddressBatchSize},
		{"credited_recheck_interval_seconds", &cfg.CreditedRecheckIntervalSeconds, def.CreditedRecheckIntervalSeconds, minCreditedRecheckIntervalSec, maxCreditedRecheckIntervalSec},
		{"provisional_recheck_interval_seconds", &cfg.ProvisionalRecheckIntervalSeconds, def.ProvisionalRecheckIntervalSeconds, minProvisionalRecheckIntervalSec, maxProvisionalRecheckIntervalSec},
		{"credited_recheck_window_minutes", &cfg.CreditedRecheckWindowMinutes, def.CreditedRecheckWindowMinutes, minCreditedRecheckWindowMinutes, maxCreditedRecheckWindowMinutes},
		{"idle_guard_interval_seconds", &cfg.IdleGuardIntervalSeconds, def.IdleGuardIntervalSeconds, minIdleGuardIntervalSeconds, maxIdleGuardIntervalSeconds},
		{"chain_proof_ttl_seconds", &cfg.ChainProofTTLSeconds, def.ChainProofTTLSeconds, minChainProofTTLSeconds, maxChainProofTTLSeconds},
		{"node_status_tick_seconds", &cfg.NodeStatusTickSeconds, def.NodeStatusTickSeconds, minNodeStatusTickSeconds, maxNodeStatusTickSeconds},
		{"node_status_cache_ttl_seconds", &cfg.NodeStatusCacheTTLSeconds, def.NodeStatusCacheTTLSeconds, minNodeStatusCacheTTLSeconds, maxNodeStatusCacheTTLSeconds},
	}
	for _, check := range checks {
		if err := validateBoundedInt(check.name, check.target, check.defVal, check.low, check.high); err != nil {
			return err
		}
	}
	if cfg.CreditedRecheckIntervalSeconds > 0 && cfg.CreditedRecheckIntervalSeconds >= cfg.CreditedRecheckWindowMinutes*60 {
		return fmt.Errorf("crypto config: credited_recheck_interval_seconds (%d) must be less than credited_recheck_window_minutes*60 (%d)",
			cfg.CreditedRecheckIntervalSeconds, cfg.CreditedRecheckWindowMinutes*60)
	}
	if cfg.ObserveHeadEnabled == nil {
		cfg.ObserveHeadEnabled = boolPtr(true)
	} else {
		cfg.ObserveHeadEnabled = boolPtr(*cfg.ObserveHeadEnabled)
	}
	byChain := make(map[string]int, len(cfg.ScanIntervalByChain))
	for chain, sec := range cfg.ScanIntervalByChain {
		key := strings.ToLower(strings.TrimSpace(chain))
		if !KnownChain(key) {
			return fmt.Errorf("crypto config: scan_interval_by_chain has unsupported chain %q", chain)
		}
		if sec < 0 || sec > maxScanIntervalSeconds {
			return fmt.Errorf("crypto config: scan_interval_by_chain for chain %q must be between 0 and %d", key, maxScanIntervalSeconds)
		}
		if sec == 0 {
			continue
		}
		byChain[key] = sec
	}
	cfg.ScanIntervalByChain = byChain
	return nil
}

func configuredRPCEndpoints(rpc map[string]string) map[string]struct{} {
	out := make(map[string]struct{}, len(rpc))
	for _, list := range rpc {
		for _, endpoint := range strings.Split(list, ",") {
			if key := rpcEndpointKey(endpoint); key != "" {
				out[key] = struct{}{}
			}
		}
	}
	return out
}

// rpcEndpointKey matches the registry's URL normalisation so a trailing slash
// or a case difference does not make an explicitly configured limit inert.
func rpcEndpointKey(endpoint string) string {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(trimmed), "/")
}

// allowPrivateNativePriceForTest is toggled only by scoped Reload tests using
// local httptest feeds; production always stays false.
var allowPrivateNativePriceForTest atomic.Bool

func validPublicOutboundURL(endpoint string, allowPrivate bool) bool {
	if urlvalidator.HasControlOrBackslash(endpoint) {
		return false
	}
	trimmed := strings.Trim(endpoint, " ")
	if trimmed == "" {
		return false
	}
	validated, err := urlvalidator.ValidateHTTPURL(trimmed, true, urlvalidator.ValidationOptions{
		AllowPrivate: allowPrivate,
	})
	if err != nil {
		return false
	}
	parsed, err := url.Parse(validated)
	if err != nil || parsed.Hostname() == "" || parsed.Opaque != "" || parsed.Fragment != "" {
		return false
	}
	if !allowPrivate {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
		if urlvalidator.IsBlockedHost(host) || host == "metadata.google.internal" || host == "metadata.goog" || host == "instance-data" {
			return false
		}
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
			if !urlvalidator.IsPublicResolvedIP(ip) {
				return false
			}
		} else if urlvalidator.IsNonCanonicalIPv4Host(host) {
			return false
		}
	}
	return true
}

// validPublicHTTPSOutboundURL validates a credential-bearing public outbound
// URL (explorer API endpoints carrying apikey, notify/Bark webhook URLs
// carrying bearer device keys) and strictly enforces HTTPS transport without
// altering validPublicOutboundURL for other callers.
func validPublicHTTPSOutboundURL(endpoint string) bool {
	if !validPublicOutboundURL(endpoint, false) {
		return false
	}
	parsed, err := url.Parse(strings.Trim(endpoint, " "))
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	return true
}

func validPublicExplorerURL(endpoint string, allowLegacyHTTP bool) bool {
	if allowLegacyHTTP {
		if !validPublicOutboundURL(endpoint, false) {
			return false
		}
	} else if !validPublicHTTPSOutboundURL(endpoint) {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.RawQuery != "" || parsed.User != nil {
		return false
	}
	return true
}

func validRPCURL(endpoint string) bool {
	return validPublicOutboundURL(endpoint, false)
}

// SanitizeConfigError formats a NormalizeConfig / LoadConfig validation error
// into a safe, actionable operator message without ever echoing URLs, API keys,
// credentials, or raw hex secrets.
func SanitizeConfigError(err error) string {
	if err == nil {
		return "Invalid crypto configuration"
	}
	msg := strings.TrimSpace(err.Error())
	rest, ok := strings.CutPrefix(msg, "crypto config:")
	if !ok {
		return "Invalid crypto configuration"
	}
	sanitized := rpc.SanitizeNodeMessage(strings.TrimSpace(rest))
	if sanitized == "" {
		return "Invalid crypto configuration"
	}
	return "Invalid crypto configuration: " + sanitized
}

// NormalizeConfig fills defaults for zero values and strictly validates
// configuration for writes (enforcing HTTPS-only explorer and notify URLs).
func NormalizeConfig(cfg CryptoConfig) (CryptoConfig, error) {
	return normalizeConfig(cfg, false)
}

// normalizeConfig validates and fills defaults. allowLegacyHTTP is enabled only
// on read paths (LoadConfig / LoadConfigForUpdate) so a deployment upgrading
// from a previously saved public http:// explorer or notify URL can still boot
// and patch it to https:// via Admin API while runtime clients enforce HTTPS.
func normalizeConfig(cfg CryptoConfig, allowLegacyHTTP bool) (CryptoConfig, error) {
	if cfg.HotIndex != 0 {
		return cfg, fmt.Errorf("crypto config: Gas wallet index must be zero")
	}
	cfg.Chains = slices.Clone(cfg.Chains)
	cfg.RPC = maps.Clone(cfg.RPC)
	cfg.RPCLimits = maps.Clone(cfg.RPCLimits)
	cfg.Confirmations = maps.Clone(cfg.Confirmations)
	cfg.ScanRange = maps.Clone(cfg.ScanRange)
	cfg.ScanConcurrency = maps.Clone(cfg.ScanConcurrency)
	cfg.ScanIntervalByChain = maps.Clone(cfg.ScanIntervalByChain)
	cfg.SweepMinPerAddress = maps.Clone(cfg.SweepMinPerAddress)
	cfg.GasTopUp = maps.Clone(cfg.GasTopUp)
	def := DefaultCryptoConfig()
	if cfg.Chains == nil {
		cfg.Chains = def.Chains
	}
	// A config saved before RPC keys existed deserializes rpc as nil; the
	// admin console indexes it directly, so backfill an empty map.
	if cfg.RPC == nil {
		cfg.RPC = map[string]string{}
	}
	if cfg.RPCThrottleMs < 0 || cfg.RPCThrottleMs > maxRPCThrottleMs {
		return cfg, fmt.Errorf("crypto config: rpc_throttle_ms must be between 0 and %d", maxRPCThrottleMs)
	}
	if cfg.RPCRatePerSec < 0 || cfg.RPCRatePerSec > maxRPCRatePerSec {
		return cfg, fmt.Errorf("crypto config: rpc_rate_per_sec must be between 0 and %d", maxRPCRatePerSec)
	}
	if err := normalizeRPCLimits(&cfg); err != nil {
		return cfg, err
	}
	if err := normalizeNativeScan(&cfg, def, allowLegacyHTTP); err != nil {
		return cfg, err
	}
	if err := normalizeScanTuning(&cfg, def); err != nil {
		return cfg, err
	}
	seen := make(map[string]bool, len(cfg.Chains))
	chains := make([]string, 0, len(cfg.Chains))
	for _, chain := range cfg.Chains {
		if !KnownChain(chain) {
			return cfg, fmt.Errorf("crypto config: deposits are not implemented for chain %q", chain)
		}
		if !seen[chain] {
			chains = append(chains, chain)
			seen[chain] = true
		}
	}
	cfg.Chains = chains
	if cfg.SweepGlobalThreshold <= 0 {
		cfg.SweepGlobalThreshold = def.SweepGlobalThreshold
	}
	if cfg.SweepMinPerAddress == nil {
		cfg.SweepMinPerAddress = def.SweepMinPerAddress
	}
	if cfg.GasTopUp == nil {
		cfg.GasTopUp = def.GasTopUp
	}
	if cfg.Confirmations == nil {
		cfg.Confirmations = def.Confirmations
	}
	if cfg.ScanRange == nil {
		cfg.ScanRange = def.ScanRange
	}
	if cfg.ScanConcurrency == nil {
		cfg.ScanConcurrency = def.ScanConcurrency
	}
	for _, chain := range cfg.Chains {
		if _, ok := cfg.SweepMinPerAddress[chain]; !ok {
			cfg.SweepMinPerAddress[chain] = def.SweepMinPerAddress[chain]
		}
		if _, ok := cfg.GasTopUp[chain]; !ok && IsEVMChain(chain) {
			cfg.GasTopUp[chain] = def.GasTopUp[chain]
		}
		if _, ok := cfg.Confirmations[chain]; !ok {
			cfg.Confirmations[chain] = def.Confirmations[chain]
		}
		if _, ok := cfg.ScanRange[chain]; !ok {
			cfg.ScanRange[chain] = def.ScanRange[chain]
		}
	}
	if cfg.CreditMinAmount <= 0 {
		cfg.CreditMinAmount = def.CreditMinAmount
	}
	if cfg.CreditMaxAmount <= 0 {
		cfg.CreditMaxAmount = def.CreditMaxAmount
	}
	if math.IsNaN(cfg.CreditMultiplier) || math.IsInf(cfg.CreditMultiplier, 0) || cfg.CreditMultiplier < 0 || cfg.CreditMultiplier > maxCreditMultiplier {
		return cfg, fmt.Errorf("crypto config: credit_multiplier must be between 0 and %d", maxCreditMultiplier)
	}
	if cfg.CreditMultiplier == 0 {
		cfg.CreditMultiplier = def.CreditMultiplier
	}
	if math.IsNaN(cfg.CreditBonusPercent) || math.IsInf(cfg.CreditBonusPercent, 0) || cfg.CreditBonusPercent < 0 || cfg.CreditBonusPercent > maxCreditBonusPercent {
		return cfg, fmt.Errorf("crypto config: credit_bonus_percent must be between 0 and %d", maxCreditBonusPercent)
	}
	roundedBonus, _ := decimal.NewFromFloat(cfg.CreditBonusPercent).Round(creditBonusPrecisionScale).Float64()
	if roundedBonus <= 0 {
		cfg.CreditBonusPercent = 0
	} else {
		cfg.CreditBonusPercent = roundedBonus
	}
	switch strings.ToLower(strings.TrimSpace(cfg.CreditRateMode)) {
	case "", CreditRateModeCustom:
		cfg.CreditRateMode = CreditRateModeCustom
	case CreditRateModeOKXC2C:
		cfg.CreditRateMode = CreditRateModeOKXC2C
	default:
		return cfg, fmt.Errorf("crypto config: credit_rate_mode must be %q or %q", CreditRateModeCustom, CreditRateModeOKXC2C)
	}
	if trimmedOKXURL := strings.TrimSpace(cfg.OKXC2CPriceURL); trimmedOKXURL == "" || trimmedOKXURL == usdtrate.LegacyDefaultOKXC2CURL {
		cfg.OKXC2CPriceURL = def.OKXC2CPriceURL
	}
	normalizedOKXURL, err := usdtrate.NormalizeURL(cfg.OKXC2CPriceURL)
	if err != nil {
		return cfg, fmt.Errorf("crypto config: %w", err)
	}
	cfg.OKXC2CPriceURL = normalizedOKXURL
	if strings.TrimSpace(cfg.BinanceC2CPriceURL) == "" {
		cfg.BinanceC2CPriceURL = def.BinanceC2CPriceURL
	}
	normalizedBinanceURL, err := usdtrate.NormalizeURL(cfg.BinanceC2CPriceURL)
	if err != nil {
		return cfg, fmt.Errorf("crypto config: %w", err)
	}
	cfg.BinanceC2CPriceURL = normalizedBinanceURL
	// A stored config from before the instant-credit switch has no key; JSON
	// leaves the pointer nil, which must mean "the shipped default", never OFF.
	if cfg.InstantCreditEnabled == nil {
		cfg.InstantCreditEnabled = def.InstantCreditEnabled
	}
	if cfg.AutoGasOnDeposit == nil {
		cfg.AutoGasOnDeposit = boolPtr(true)
	} else {
		cfg.AutoGasOnDeposit = boolPtr(*cfg.AutoGasOnDeposit)
	}
	if cfg.SweepConcurrency == nil || *cfg.SweepConcurrency <= 0 {
		cfg.SweepConcurrency = intPtr(defaultSweepConcurrency)
	} else {
		cfg.SweepConcurrency = intPtr(clampInt(*cfg.SweepConcurrency, minSweepConcurrency, maxSweepConcurrency))
	}
	if cfg.InstantCreditMinAmount < 0 || math.IsNaN(cfg.InstantCreditMinAmount) || math.IsInf(cfg.InstantCreditMinAmount, 0) {
		// A negative / non-finite floor is a typo, not "credit nothing": it
		// would otherwise block every deposit and stall the whole channel.
		cfg.InstantCreditMinAmount = 0
	}
	// The native price feed is the only external dependency of crediting. An
	// empty value means "use the public default"; anything else must be an
	// absolute http(s) endpoint so a typo fails at config load, not silently
	// at every native deposit.
	cfg.NativePriceURL = strings.Trim(cfg.NativePriceURL, " ")
	if cfg.NativePriceURL == "" {
		cfg.NativePriceURL = def.NativePriceURL
	}
	if err := validateNativePriceURL(cfg.NativePriceURL); err != nil {
		return cfg, err
	}
	// Hot wallets may stay empty: deposits, scanning and crediting all work
	// without them. Only the sweep path needs a destination, and it refuses
	// to run until one is configured (see ValidateSweepReady). When set,
	// they must be well-formed: common.HexToAddress silently pads or
	// truncates, so "0x" would otherwise become the zero address.
	if v := strings.TrimSpace(cfg.HotWalletEVM); v != "" && !validEVMAddress(v) {
		return cfg, fmt.Errorf("crypto config: hot_wallet_evm is not a valid EVM address")
	}
	if v := strings.TrimSpace(cfg.HotWalletSolana); v != "" && !validSolanaAddress(v) {
		return cfg, fmt.Errorf("crypto config: hot_wallet_solana is not a valid Solana address")
	}
	for chain, value := range cfg.Confirmations {
		cfg.Confirmations[chain] = clampInt(value, 0, 1000)
	}
	for chain, value := range cfg.ScanRange {
		cfg.ScanRange[chain] = clampInt(value, 1, 100000)
	}
	for chain, value := range cfg.ScanConcurrency {
		if value != 0 {
			cfg.ScanConcurrency[chain] = clampInt(value, 1, 64)
		}
	}
	for chain, value := range cfg.SweepMinPerAddress {
		if value < 0 {
			cfg.SweepMinPerAddress[chain] = 0
		}
	}
	for chain, value := range cfg.GasTopUp {
		if value < 0 {
			cfg.GasTopUp[chain] = 0
		}
	}
	if err := normalizeSweepDestinationLock(&cfg); err != nil {
		return cfg, err
	}
	if err := normalizeNotifyConfig(&cfg, allowLegacyHTTP); err != nil {
		return cfg, err
	}
	if err := normalizeSharedAddressConfig(&cfg, def, allowLegacyHTTP); err != nil {
		return cfg, err
	}
	if err := normalizeEVMForwarderConfig(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func validBytes32Hex(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 66 || (!strings.HasPrefix(trimmed, "0x") && !strings.HasPrefix(trimmed, "0X")) {
		return false
	}
	decoded, err := hex.DecodeString(trimmed[2:])
	if err != nil || len(decoded) != 32 {
		return false
	}
	for _, b := range decoded {
		if b != 0 {
			return true
		}
	}
	return false
}

type forwarderEnvPin struct {
	ForceEnabled      bool
	Treasury          string
	Hub               string
	InitCodeHash      string
	RetiredHubs       []RetiredForwarderHub
	RetiredTreasuries []string
}

func loadForwarderEnvPin() (*forwarderEnvPin, error) {
	forceEnabled, enabledErr := parseForwarderPinEnabledEnv()
	if enabledErr != nil {
		return nil, enabledErr
	}
	treasuryRaw := strings.TrimSpace(os.Getenv(EnvForwarderPinTreasury))
	hubRaw := strings.TrimSpace(os.Getenv(EnvForwarderPinHub))
	initHashRaw := strings.TrimSpace(os.Getenv(EnvForwarderPinInitCodeHash))
	retiredRaw := strings.TrimSpace(os.Getenv(EnvForwarderPinRetiredHubs))
	retiredTreasuriesRaw := strings.TrimSpace(os.Getenv(EnvForwarderPinRetiredTreasuries))
	if !forceEnabled && treasuryRaw == "" && hubRaw == "" && initHashRaw == "" && retiredRaw == "" && retiredTreasuriesRaw == "" {
		return nil, nil
	}
	treasury := strings.ToLower(treasuryRaw)
	if !validEVMAddress(treasury) {
		return nil, fmt.Errorf("crypto config: %s must be a valid non-zero EVM address when forwarder env pinning is set", EnvForwarderPinTreasury)
	}
	hub := strings.ToLower(hubRaw)
	if !validEVMAddress(hub) {
		return nil, fmt.Errorf("crypto config: %s must be a valid non-zero EVM address when forwarder env pinning is set", EnvForwarderPinHub)
	}
	if strings.EqualFold(hub, treasury) {
		return nil, fmt.Errorf("crypto config: %s must not equal %s", EnvForwarderPinHub, EnvForwarderPinTreasury)
	}
	initHash := strings.ToLower(initHashRaw)
	if !validBytes32Hex(initHash) {
		return nil, fmt.Errorf("crypto config: %s must be a valid non-zero 32-byte 0x hex string when forwarder env pinning is set", EnvForwarderPinInitCodeHash)
	}
	activeByChain := make(map[string]string, len(evmChains))
	for _, chain := range evmChains {
		activeByChain[chain] = hub
	}
	var retired []RetiredForwarderHub
	if retiredRaw != "" {
		dec := json.NewDecoder(strings.NewReader(retiredRaw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&retired); err != nil {
			return nil, fmt.Errorf("crypto config: %s must be a valid JSON array of retired hubs", EnvForwarderPinRetiredHubs)
		}
		var trailing any
		if err := dec.Decode(&trailing); err != io.EOF {
			return nil, fmt.Errorf("crypto config: %s must contain a single JSON array", EnvForwarderPinRetiredHubs)
		}
		var err error
		retired, err = normalizeRetiredForwarderHubs(retired, activeByChain)
		if err != nil {
			return nil, err
		}
	}
	var retiredTreasuries []string
	if retiredTreasuriesRaw != "" {
		parts := strings.Split(retiredTreasuriesRaw, ",")
		rawList := make([]string, 0, len(parts))
		for _, part := range parts {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			rawList = append(rawList, trimmed)
		}
		if len(rawList) == 0 {
			return nil, fmt.Errorf("crypto config: %s must contain at least one valid non-zero EVM address when set", EnvForwarderPinRetiredTreasuries)
		}
		var err error
		retiredTreasuries, err = normalizeRetiredTreasuries(rawList, treasury, activeByChain)
		if err != nil {
			return nil, err
		}
	}
	return &forwarderEnvPin{
		ForceEnabled:      forceEnabled,
		Treasury:          treasury,
		Hub:               hub,
		InitCodeHash:      initHash,
		RetiredHubs:       retired,
		RetiredTreasuries: retiredTreasuries,
	}, nil
}

// normalizeRetiredTreasuries validates and deduplicates historical/retired cold
// treasury addresses for outflow-only authorization during/after a v2 Hub
// cold-treasury rotation (A -> B). Rejects invalid/zero addresses and any
// collision with the active Treasury or an active Hub address.
func normalizeRetiredTreasuries(raw []string, activeTreasury string, activeHubs map[string]string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	activeTreasuryLower := strings.ToLower(strings.TrimSpace(activeTreasury))
	hubSet := make(map[string]struct{}, len(activeHubs))
	for _, addr := range activeHubs {
		if normalized := strings.ToLower(strings.TrimSpace(addr)); normalized != "" {
			hubSet[normalized] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for i, rawAddr := range raw {
		addr := strings.ToLower(strings.TrimSpace(rawAddr))
		if addr == "" {
			continue
		}
		if !validEVMAddress(addr) {
			return nil, fmt.Errorf("crypto config: evm_forwarder.retired_treasuries[%d] must be a valid non-zero EVM address", i)
		}
		if activeTreasuryLower != "" && addr == activeTreasuryLower {
			return nil, fmt.Errorf("crypto config: evm_forwarder.retired_treasuries[%d] must not equal active treasury", i)
		}
		if _, isHub := hubSet[addr]; isHub {
			return nil, fmt.Errorf("crypto config: evm_forwarder.retired_treasuries[%d] must not equal hub address", i)
		}
		if _, dup := seen[addr]; dup {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func retiredTreasuriesEqual(a, b []string) bool {
	toSet := func(src []string) map[string]struct{} {
		out := make(map[string]struct{}, len(src))
		for _, raw := range src {
			if addr := strings.ToLower(strings.TrimSpace(raw)); addr != "" {
				out[addr] = struct{}{}
			}
		}
		return out
	}
	return maps.Equal(toSet(a), toSet(b))
}

func normalizeRetiredForwarderHubs(raw []RetiredForwarderHub, activeHubs map[string]string) ([]RetiredForwarderHub, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seenChainHub := make(map[string]struct{}, len(activeHubs)+len(raw)*2)
	for chain, addr := range activeHubs {
		if addr != "" {
			seenChainHub[chain+":"+strings.ToLower(addr)] = struct{}{}
		}
	}
	out := make([]RetiredForwarderHub, 0, len(raw))
	for i, rh := range raw {
		treasury := strings.ToLower(strings.TrimSpace(rh.Treasury))
		if !validEVMAddress(treasury) {
			return nil, fmt.Errorf("crypto config: evm_forwarder.retired_hubs[%d].treasury must be a valid non-zero EVM address", i)
		}
		initHash := strings.ToLower(strings.TrimSpace(rh.InitCodeHash))
		if !validBytes32Hex(initHash) {
			return nil, fmt.Errorf("crypto config: evm_forwarder.retired_hubs[%d].init_code_hash must be a valid non-zero 32-byte 0x hex string", i)
		}
		if len(rh.HubAddresses) == 0 {
			return nil, fmt.Errorf("crypto config: evm_forwarder.retired_hubs[%d].hub_addresses requires at least one EVM chain", i)
		}
		keys := make([]string, 0, len(rh.HubAddresses))
		for chain := range rh.HubAddresses {
			keys = append(keys, chain)
		}
		slices.Sort(keys)
		normHubs := make(map[string]string, len(rh.HubAddresses))
		for _, rawChain := range keys {
			chain := strings.ToLower(strings.TrimSpace(rawChain))
			if !IsEVMChain(chain) {
				return nil, fmt.Errorf("crypto config: evm_forwarder.retired_hubs[%d].hub_addresses chain %q is not a supported EVM chain", i, rawChain)
			}
			if _, dup := normHubs[chain]; dup {
				return nil, fmt.Errorf("crypto config: evm_forwarder.retired_hubs[%d].hub_addresses duplicate chain %q", i, chain)
			}
			addr := strings.ToLower(strings.TrimSpace(rh.HubAddresses[rawChain]))
			if addr == "" {
				continue
			}
			if !validEVMAddress(addr) {
				return nil, fmt.Errorf("crypto config: evm_forwarder.retired_hubs[%d].hub_addresses[%q] must be a valid non-zero EVM address", i, chain)
			}
			if strings.EqualFold(addr, treasury) {
				return nil, fmt.Errorf("crypto config: evm_forwarder.retired_hubs[%d].hub_addresses[%q] must not equal treasury", i, chain)
			}
			chainHubKey := chain + ":" + addr
			if _, dup := seenChainHub[chainHubKey]; dup {
				return nil, fmt.Errorf("crypto config: evm_forwarder duplicate hub on chain %q across active and retired hubs", chain)
			}
			seenChainHub[chainHubKey] = struct{}{}
			normHubs[chain] = addr
		}
		if len(normHubs) == 0 {
			return nil, fmt.Errorf("crypto config: evm_forwarder.retired_hubs[%d].hub_addresses requires at least one EVM chain", i)
		}
		out = append(out, RetiredForwarderHub{
			Treasury:     treasury,
			HubAddresses: normHubs,
			InitCodeHash: initHash,
		})
	}
	return out, nil
}

func retiredForwarderHubsEqual(a, b []RetiredForwarderHub) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(strings.TrimSpace(a[i].Treasury), strings.TrimSpace(b[i].Treasury)) ||
			!strings.EqualFold(strings.TrimSpace(a[i].InitCodeHash), strings.TrimSpace(b[i].InitCodeHash)) ||
			!evmAddressMapEqual(a[i].HubAddresses, b[i].HubAddresses) {
			return false
		}
	}
	return true
}

func evmAddressMapEqual(a, b map[string]string) bool {
	norm := func(src map[string]string) map[string]string {
		out := make(map[string]string, len(src))
		for k, v := range src {
			ck := strings.ToLower(strings.TrimSpace(k))
			cv := strings.ToLower(strings.TrimSpace(v))
			if ck != "" && cv != "" {
				out[ck] = cv
			}
		}
		return out
	}
	return maps.Equal(norm(a), norm(b))
}

// ValidateForwarderEnvPinMutation rejects admin config mutations that try to
// alter treasury, hub_addresses, init_code_hash, retired_hubs, or
// retired_treasuries while CRYPTO_FORWARDER_PIN_* is active, and also rejects
// attempts to disable EVMForwarder while CRYPTO_FORWARDER_PIN_ENABLED is set.
// Toggling enabled (when not pinned enabled) or editing allowed_tokens remains
// allowed unless blocked by SweepDestinationLock.
func ValidateForwarderEnvPinMutation(existing, requested *EVMForwarderConfig, chains []string) error {
	if !ForwarderEnvPinned() {
		return nil
	}
	pin, err := loadForwarderEnvPin()
	if err != nil {
		return err
	}
	if pin == nil {
		return nil
	}
	if requested == nil {
		if pin.ForceEnabled {
			return ErrForwarderEnvPinned
		}
		return nil
	}
	if pin.ForceEnabled && !requested.Enabled {
		return ErrForwarderEnvPinned
	}
	if !strings.EqualFold(strings.TrimSpace(requested.Treasury), pin.Treasury) {
		return ErrForwarderEnvPinned
	}
	if !strings.EqualFold(strings.TrimSpace(requested.InitCodeHash), pin.InitCodeHash) {
		return ErrForwarderEnvPinned
	}
	reqHubs := make(map[string]string, len(requested.HubAddresses))
	for rawChain, rawAddr := range requested.HubAddresses {
		chain := strings.ToLower(strings.TrimSpace(rawChain))
		addr := strings.ToLower(strings.TrimSpace(rawAddr))
		if addr == "" {
			continue
		}
		if !IsEVMChain(chain) || addr != pin.Hub {
			return ErrForwarderEnvPinned
		}
		reqHubs[chain] = addr
	}
	if existing != nil {
		for rawChain, rawAddr := range existing.HubAddresses {
			chain := strings.ToLower(strings.TrimSpace(rawChain))
			if strings.TrimSpace(rawAddr) == "" || !IsEVMChain(chain) {
				continue
			}
			if slices.Contains(chains, chain) && reqHubs[chain] != pin.Hub {
				return ErrForwarderEnvPinned
			}
		}
	}
	activeByChain := make(map[string]string, len(evmChains))
	for _, chain := range evmChains {
		activeByChain[chain] = pin.Hub
	}
	normRetired, err := normalizeRetiredForwarderHubs(requested.RetiredHubs, activeByChain)
	if err != nil {
		return ErrForwarderEnvPinned
	}
	if !retiredForwarderHubsEqual(normRetired, pin.RetiredHubs) {
		return ErrForwarderEnvPinned
	}
	normRetiredTreasuries, err := normalizeRetiredTreasuries(requested.RetiredTreasuries, pin.Treasury, activeByChain)
	if err != nil {
		return ErrForwarderEnvPinned
	}
	if !retiredTreasuriesEqual(normRetiredTreasuries, pin.RetiredTreasuries) {
		return ErrForwarderEnvPinned
	}
	return nil
}

func applyForwarderEnvPin(cfg *CryptoConfig) error {
	pin, err := loadForwarderEnvPin()
	if err != nil {
		return err
	}
	if pin == nil {
		return nil
	}
	var fc *EVMForwarderConfig
	if cfg.EVMForwarder != nil {
		fc = cloneEVMForwarderConfig(cfg.EVMForwarder)
	} else {
		fc = &EVMForwarderConfig{}
	}
	if pin.ForceEnabled {
		fc.Enabled = true
	}
	fc.Treasury = pin.Treasury
	fc.InitCodeHash = pin.InitCodeHash
	pinnedHubs := make(map[string]string, len(evmChains))
	for _, chain := range cfg.Chains {
		if IsEVMChain(chain) {
			pinnedHubs[chain] = pin.Hub
		}
	}
	for rawChain, rawAddr := range fc.HubAddresses {
		chain := strings.ToLower(strings.TrimSpace(rawChain))
		if IsEVMChain(chain) && strings.TrimSpace(rawAddr) != "" {
			pinnedHubs[chain] = pin.Hub
		}
	}
	if len(pinnedHubs) == 0 {
		fc.HubAddresses = nil
	} else {
		fc.HubAddresses = pinnedHubs
	}
	fc.RetiredHubs = cloneRetiredForwarderHubs(pin.RetiredHubs)
	if len(pin.RetiredTreasuries) > 0 {
		fc.RetiredTreasuries = slices.Clone(pin.RetiredTreasuries)
	} else {
		fc.RetiredTreasuries = nil
	}
	cfg.EVMForwarder = fc
	return nil
}

func normalizeEVMForwarderConfig(cfg *CryptoConfig) error {
	if err := applyForwarderEnvPin(cfg); err != nil {
		return err
	}
	if cfg.EVMForwarder == nil {
		return nil
	}
	fc := cloneEVMForwarderConfig(cfg.EVMForwarder)
	fc.Treasury = strings.ToLower(strings.TrimSpace(fc.Treasury))
	if fc.Treasury != "" && !validEVMAddress(fc.Treasury) {
		return fmt.Errorf("crypto config: evm_forwarder.treasury must be a valid non-zero EVM address")
	}
	fc.InitCodeHash = strings.ToLower(strings.TrimSpace(fc.InitCodeHash))
	if fc.InitCodeHash != "" && !validBytes32Hex(fc.InitCodeHash) {
		return fmt.Errorf("crypto config: evm_forwarder.init_code_hash must be a valid non-zero 32-byte 0x hex string")
	}

	var normalizedHubs map[string]string
	if len(fc.HubAddresses) > 0 {
		keys := make([]string, 0, len(fc.HubAddresses))
		for chain := range fc.HubAddresses {
			keys = append(keys, chain)
		}
		slices.Sort(keys)
		normalizedHubs = make(map[string]string, len(fc.HubAddresses))
		for _, rawChain := range keys {
			chain := strings.ToLower(strings.TrimSpace(rawChain))
			if !IsEVMChain(chain) {
				return fmt.Errorf("crypto config: evm_forwarder.hub_addresses chain %q is not a supported EVM chain", rawChain)
			}
			if _, dup := normalizedHubs[chain]; dup {
				return fmt.Errorf("crypto config: evm_forwarder.hub_addresses duplicate chain %q", chain)
			}
			addr := strings.ToLower(strings.TrimSpace(fc.HubAddresses[rawChain]))
			if addr == "" {
				continue
			}
			if !validEVMAddress(addr) {
				return fmt.Errorf("crypto config: evm_forwarder.hub_addresses[%q] must be a valid non-zero EVM address", chain)
			}
			if fc.Treasury != "" && strings.EqualFold(addr, fc.Treasury) {
				return fmt.Errorf("crypto config: evm_forwarder.hub_addresses[%q] must not equal treasury", chain)
			}
			normalizedHubs[chain] = addr
		}
		if len(normalizedHubs) == 0 {
			normalizedHubs = nil
		}
	}
	fc.HubAddresses = normalizedHubs

	var err error
	fc.RetiredHubs, err = normalizeRetiredForwarderHubs(fc.RetiredHubs, fc.HubAddresses)
	if err != nil {
		return err
	}
	fc.RetiredTreasuries, err = normalizeRetiredTreasuries(fc.RetiredTreasuries, fc.Treasury, fc.HubAddresses)
	if err != nil {
		return err
	}

	var normalizedAllowed map[string][]string
	if len(fc.AllowedTokens) > 0 {
		keys := make([]string, 0, len(fc.AllowedTokens))
		for chain := range fc.AllowedTokens {
			keys = append(keys, chain)
		}
		slices.Sort(keys)
		normalizedAllowed = make(map[string][]string, len(fc.AllowedTokens))
		for _, rawChain := range keys {
			chain := strings.ToLower(strings.TrimSpace(rawChain))
			if !IsEVMChain(chain) {
				return fmt.Errorf("crypto config: evm_forwarder.allowed_tokens chain %q is not a supported EVM chain", rawChain)
			}
			if _, dup := normalizedAllowed[chain]; dup {
				return fmt.Errorf("crypto config: evm_forwarder.allowed_tokens duplicate chain %q", chain)
			}
			rawTokens := fc.AllowedTokens[rawChain]
			seen := make(map[string]struct{}, len(rawTokens))
			out := make([]string, 0, len(rawTokens))
			for _, rawTok := range rawTokens {
				tok := strings.ToLower(strings.TrimSpace(rawTok))
				if tok == "" {
					continue
				}
				if !validEVMAddress(tok) {
					return fmt.Errorf("crypto config: evm_forwarder.allowed_tokens[%q] contains invalid EVM token address", chain)
				}
				if _, dup := seen[tok]; dup {
					continue
				}
				seen[tok] = struct{}{}
				out = append(out, tok)
			}
			if len(out) > 0 {
				normalizedAllowed[chain] = out
			}
		}
		if len(normalizedAllowed) == 0 {
			normalizedAllowed = nil
		}
	}
	fc.AllowedTokens = normalizedAllowed

	if fc.Enabled {
		if fc.Treasury == "" {
			return fmt.Errorf("crypto config: evm_forwarder.treasury is required when enabled")
		}
		if fc.InitCodeHash == "" {
			return fmt.Errorf("crypto config: evm_forwarder.init_code_hash is required when enabled")
		}
		if len(fc.HubAddresses) == 0 {
			return fmt.Errorf("crypto config: evm_forwarder.hub_addresses requires at least one EVM chain when enabled")
		}
		var canonicalHub string
		for _, chain := range evmChains {
			addr := fc.HubAddresses[chain]
			if addr == "" {
				continue
			}
			if canonicalHub == "" {
				canonicalHub = addr
			} else if !strings.EqualFold(canonicalHub, addr) {
				return fmt.Errorf("crypto config: evm_forwarder.hub_addresses must use one deterministic hub address across EVM chains when enabled")
			}
		}
		for _, chain := range cfg.Chains {
			if !IsEVMChain(chain) {
				continue
			}
			if fc.HubAddresses[chain] == "" {
				return fmt.Errorf("crypto config: evm_forwarder.hub_addresses[%q] is required when %s is enabled in chains", chain, chain)
			}
		}
	}

	cfg.EVMForwarder = fc
	return nil
}

func hasConfiguredRPCEndpoint(raw string) bool {
	for _, endpoint := range strings.Split(raw, ",") {
		if strings.TrimSpace(endpoint) != "" {
			return true
		}
	}
	return false
}

func resolveSharedChainToken(chain, symbol string) (TokenConfig, bool) {
	want := strings.TrimSpace(symbol)
	if want == "" {
		return TokenConfig{}, false
	}
	for _, token := range watchedTokens[chain] {
		if token.Native || token.Contract == "" || token.Symbol == "" {
			continue
		}
		if strings.EqualFold(token.Symbol, want) {
			return token, true
		}
	}
	return TokenConfig{}, false
}

func normalizeSharedAddressConfig(cfg *CryptoConfig, def CryptoConfig, forRead bool) error {
	if SharedAddressEnvDisabled() {
		if !forRead && cfg.SharedAddress != nil && cfg.SharedAddress.Enabled {
			return fmt.Errorf("crypto config: shared_address is disabled by %s", EnvSharedAddressDisabled)
		}
		// Keep the stored block and only force the switch off. Dropping it made
		// every read path (and therefore every save path that round-trips the
		// loaded snapshot) lose the configured receiving addresses, so shared
		// orders that still needed draining lost their discovery, matcher and
		// chain-state tracking while the env switch was set. The enabled flag
		// stays authoritative for customers: SharedAddressEnabled() already
		// reports false under the env switch, so nothing new can be created.
		if cfg.SharedAddress == nil {
			return nil
		}
		sa := cloneSharedAddressConfig(cfg.SharedAddress)
		sa.Enabled = false
		cfg.SharedAddress = sa
		if forRead {
			return nil
		}
		// A write under the switch must still validate the retained block:
		// otherwise an admin request could persist values that every later
		// read rejects once the switch is removed, with no way to repair the
		// row through the normal admin endpoint.
	} else if cfg.SharedAddress == nil {
		return nil
	}
	sa := cloneSharedAddressConfig(cfg.SharedAddress)
	if math.IsNaN(sa.MinAmount) || math.IsInf(sa.MinAmount, 0) {
		return fmt.Errorf("crypto config: shared_address min_amount must be a valid number")
	}
	if sa.MinAmount == 0 {
		sa.MinAmount = DefaultSharedMinAmount
	}
	if sa.MinAmount < minSharedMinAmount || sa.MinAmount > maxSharedMinAmount {
		return fmt.Errorf("crypto config: shared_address min_amount must be between %g and %g", minSharedMinAmount, maxSharedMinAmount)
	}
	if math.IsNaN(sa.MaxAmount) || math.IsInf(sa.MaxAmount, 0) {
		return fmt.Errorf("crypto config: shared_address max_amount must be a valid number")
	}
	if sa.MaxAmount == 0 {
		sa.MaxAmount = DefaultSharedMaxAmount
	}
	if sa.MaxAmount < sa.MinAmount || sa.MaxAmount > maxSharedMaxAmount {
		return fmt.Errorf("crypto config: shared_address max_amount must be between min_amount (%g) and %g", sa.MinAmount, maxSharedMaxAmount)
	}
	if err := validateBoundedInt("shared_address.order_ttl_minutes", &sa.OrderTTLMinutes, DefaultSharedOrderTTLMinutes, minSharedOrderTTLMinutes, maxSharedOrderTTLMinutes); err != nil {
		return err
	}
	step := strings.TrimSpace(sa.AmountStep)
	if step == "" {
		step = DefaultSharedAmountStep
	}
	switch step {
	case "0.01", "0.001", "0.0001":
		sa.AmountStep = step
	default:
		return fmt.Errorf("crypto config: shared_address amount_step must be \"0.01\", \"0.001\", or \"0.0001\"")
	}
	if err := validateBoundedInt("shared_address.max_active_orders_per_user", &sa.MaxActiveOrdersPerUser, DefaultSharedMaxActiveOrdersPerUser, minSharedMaxActiveOrdersPerUser, maxSharedMaxActiveOrdersPerUser); err != nil {
		return err
	}
	if sa.UserCooldownSeconds < minSharedUserCooldownSeconds || sa.UserCooldownSeconds > maxSharedUserCooldownSeconds {
		return fmt.Errorf("crypto config: shared_address.user_cooldown_seconds must be between %d and %d", minSharedUserCooldownSeconds, maxSharedUserCooldownSeconds)
	}
	if err := validateBoundedInt("shared_address.slot_reuse_cooldown_minutes", &sa.SlotReuseCooldownMinutes, DefaultSharedSlotReuseCooldownMinutes, minSharedSlotReuseCooldownMinutes, maxSharedSlotReuseCooldownMinutes); err != nil {
		return err
	}

	keys := make([]string, 0, len(sa.Chains))
	for chain := range sa.Chains {
		keys = append(keys, chain)
	}
	slices.Sort(keys)
	normalizedChains := make(map[string]CryptoSharedChainConfig, len(sa.Chains))
	enabledChains := 0
	for _, rawChain := range keys {
		entry := sa.Chains[rawChain]
		chain := strings.ToLower(strings.TrimSpace(rawChain))
		if !IsEVMChain(chain) {
			return fmt.Errorf("crypto config: shared_address chain %q is not supported", rawChain)
		}
		if _, dup := normalizedChains[chain]; dup {
			return fmt.Errorf("crypto config: shared_address duplicate chain %q", chain)
		}
		addr := strings.ToLower(strings.TrimSpace(entry.ReceiveAddress))
		if addr != "" && !validEVMAddress(addr) {
			return fmt.Errorf("crypto config: shared_address receive_address for chain %q must be a valid non-zero EVM address", chain)
		}
		seenTokens := make(map[string]bool, len(entry.Tokens))
		tokens := make([]string, 0, len(entry.Tokens))
		for _, sym := range entry.Tokens {
			tok, ok := resolveSharedChainToken(chain, sym)
			if !ok {
				return fmt.Errorf("crypto config: shared_address token %q is not supported on chain %q", sym, chain)
			}
			if !seenTokens[tok.Symbol] {
				seenTokens[tok.Symbol] = true
				tokens = append(tokens, tok.Symbol)
			}
		}
		if entry.Enabled {
			enabledChains++
			if addr == "" {
				return fmt.Errorf("crypto config: shared_address enabled chain %q requires a valid receive_address", chain)
			}
			if len(tokens) == 0 {
				return fmt.Errorf("crypto config: shared_address enabled chain %q requires at least one token", chain)
			}
			if sa.Enabled && !hasConfiguredRPCEndpoint(cfg.RPC[chain]) {
				return fmt.Errorf("crypto config: shared_address enabled chain %q requires configured RPC endpoints", chain)
			}
			if conf, ok := cfg.Confirmations[chain]; ok {
				if sa.Enabled && conf <= 0 {
					return fmt.Errorf("crypto config: shared_address enabled chain %q requires confirmations >= 1", chain)
				}
			} else {
				cfg.Confirmations[chain] = def.Confirmations[chain]
			}
			if _, ok := cfg.ScanRange[chain]; !ok {
				cfg.ScanRange[chain] = def.ScanRange[chain]
			}
		}
		normalizedChains[chain] = CryptoSharedChainConfig{
			Enabled:        entry.Enabled,
			ReceiveAddress: addr,
			Tokens:         tokens,
		}
	}
	if sa.Enabled && enabledChains == 0 {
		return fmt.Errorf("crypto config: shared_address requires at least one enabled chain when enabled")
	}
	sa.Chains = normalizedChains
	cfg.SharedAddress = sa
	return nil
}

// ValidateSweepReady reports why a real sweep cannot run yet. Empty is the
// expected first-run state; the message tells the operator what to set.
//
// The returned sentinels are used by the admin readiness endpoint to map the
// block to a stable reason code; the console never re-derives this by itself.
func (cfg CryptoConfig) ValidateSweepReady() error {
	// A settings row that no longer matches the pinned destination means either
	// a direct database edit or a rollback that bypassed the dedicated endpoint.
	// Sweeping is exactly how that difference turns into stolen deposits, so it
	// must refuse instead of "just using the new address".
	if err := cfg.EnforceSweepDestinationLock(); err != nil {
		return fmt.Errorf("sweep disabled: %w", err)
	}
	hasEVM, hasSolana := false, false
	for _, chain := range cfg.Chains {
		if IsEVMChain(chain) {
			hasEVM = true
		} else if chain == ChainSolana {
			hasSolana = true
		}
	}
	if !hasEVM && hasSolana {
		hotSol := strings.TrimSpace(cfg.HotWalletSolana)
		if hotSol == "" {
			return errSweepReadySolanaDestinationMissing
		}
		if !validSolanaAddress(hotSol) {
			return errSweepReadySolanaDestinationInvalid
		}
		return nil
	}
	hot := strings.TrimSpace(cfg.HotWalletEVM)
	if hot == "" {
		if cfg.EVMForwarderEnabled() && validEVMAddress(cfg.EVMForwarder.Treasury) {
			if hasSolana {
				if hotSol := strings.TrimSpace(cfg.HotWalletSolana); hotSol != "" && !validSolanaAddress(hotSol) {
					return errSweepReadySolanaDestinationInvalid
				}
			}
			return nil
		}
		return errSweepReadyDestinationMissing
	}
	if !validEVMAddress(hot) {
		return errSweepReadyDestinationInvalid
	}
	if hasSolana {
		if hotSol := strings.TrimSpace(cfg.HotWalletSolana); hotSol != "" && !validSolanaAddress(hotSol) {
			return errSweepReadySolanaDestinationInvalid
		}
	}
	return nil
}

// errSweepReadyDestinationMissing / errSweepReadyDestinationInvalid let the
// readiness endpoint classify a blocked sweep without matching on message text.
var (
	errSweepReadyDestinationMissing       = errors.New("sweep disabled: set the EVM hot wallet (receiving address) first")
	errSweepReadyDestinationInvalid       = errors.New("sweep disabled: the EVM hot wallet is not a valid 0x-prefixed 20-byte address")
	errSweepReadySolanaDestinationMissing = errors.New("sweep disabled: set the Solana hot wallet (receiving address) first")
	errSweepReadySolanaDestinationInvalid = errors.New("sweep disabled: the Solana hot wallet is not a valid 32-byte Base58 public key")
)

// isZeroAddress catches the all-zero placeholder: sending funds there burns
// them, and an unset field often round-trips as 0x000…0 rather than "".
func isZeroAddress(address string) bool {
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(address)), "0x")
	if trimmed == "" {
		return false
	}
	return strings.Trim(trimmed, "0") == ""
}

// validateNativePriceURL accepts a public absolute http(s) ticker endpoint or a
// template carrying {symbol}. It runs at config load so a typo or SSRF target
// fails immediately instead of silently at every native deposit.
func validateNativePriceURL(raw string) error {
	candidate := strings.Trim(raw, " ")
	if strings.Contains(candidate, "{symbol}") {
		candidate = strings.ReplaceAll(candidate, "{symbol}", "ETHUSDT")
	}
	if !validPublicOutboundURL(candidate, allowPrivateNativePriceForTest.Load()) {
		return fmt.Errorf("crypto config: native_price_url must be a public absolute http(s) URL")
	}
	return nil
}

// validEVMAddress accepts only the canonical 0x-prefixed 20-byte hex form.// common.HexToAddress pads or truncates anything else without an error, so
// "0x" or a short string would silently become a different destination.
func validEVMAddress(address string) bool {
	trimmed := strings.TrimSpace(address)
	if len(trimmed) != 42 || !strings.HasPrefix(trimmed, "0x") {
		return false
	}
	if _, err := hex.DecodeString(trimmed[2:]); err != nil {
		return false
	}
	return !isZeroAddress(trimmed)
}

// validSolanaAddress validates a canonical 32-byte non-zero Base58 Solana public key.
func validSolanaAddress(address string) bool {
	trimmed := strings.TrimSpace(address)
	if len(trimmed) < 32 || len(trimmed) > 44 {
		return false
	}
	pub, err := solana.PublicKeyFromBase58(trimmed)
	if err != nil || pub.IsZero() {
		return false
	}
	return pub.String() == trimmed
}

// clampInt bounds a configured integer so a negative or absurd value cannot
// wrap when cast to uint64 by the scanner.
func clampInt(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// SettingStore is the narrow persistence surface the config needs: read and
// write one settings key. *SettingService-backed adapters implement it.
type SettingStore interface {
	GetCryptoSetting(ctx context.Context, key string) (string, error)
	SetCryptoSetting(ctx context.Context, key, value string) error
}

// LoadConfig reads and normalizes the config from settings.
func LoadConfig(ctx context.Context, store SettingStore) (CryptoConfig, error) {
	if store == nil {
		if ForwarderEnvPinned() {
			return normalizeConfig(DefaultCryptoConfig(), true)
		}
		return DefaultCryptoConfig(), nil
	}
	raw, err := store.GetCryptoSetting(ctx, SettingKeyCryptoConfig)
	if err != nil {
		// A never-saved key is the normal first-run state: return defaults
		// (still enforcing CRYPTO_FORWARDER_PIN_* when configured).
		if errors.Is(err, ErrSettingNotFound) {
			if ForwarderEnvPinned() {
				return normalizeConfig(DefaultCryptoConfig(), true)
			}
			return DefaultCryptoConfig(), nil
		}
		return DefaultCryptoConfig(), err
	}
	cfg := DefaultCryptoConfig()
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return DefaultCryptoConfig(), fmt.Errorf("crypto config: invalid JSON: %w", err)
		}
	}
	return normalizeConfig(cfg, true)
}

// SaveConfig validates and persists the config.
func SaveConfig(ctx context.Context, store SettingStore, cfg CryptoConfig) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if store == nil {
		return errors.New("setting store unavailable")
	}
	normalized, err := NormalizeConfig(cfg)
	if err != nil {
		return err
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	return store.SetCryptoSetting(ctx, SettingKeyCryptoConfig, string(data))
}

// CryptoConfigPatch is a partial update. Pointer fields distinguish "not
// sent" (keep the stored value) from "sent as empty" (clear it), so a client
// that omits keys can never zero the configuration by accident.
type CryptoConfigPatch struct {
	Enabled                           *bool                         `json:"enabled"`
	Chains                            *[]string                     `json:"chains"`
	RPC                               *map[string]string            `json:"rpc"`
	RPCLimits                         *map[string]RPCEndpointLimits `json:"rpc_limits"`
	RPCThrottleMs                     *int                          `json:"rpc_throttle_ms"`
	RPCRatePerSec                     *int                          `json:"rpc_rate_per_sec"`
	SweepGlobalThreshold              *float64                      `json:"sweep_global_threshold"`
	SweepMinPerAddress                *map[string]float64           `json:"sweep_min_per_address"`
	GasTopUp                          *map[string]float64           `json:"gas_topup"`
	HotWalletEVM                      *string                       `json:"hot_wallet_evm"`
	HotWalletSolana                   *string                       `json:"hot_wallet_solana"`
	Confirmations                     *map[string]int               `json:"confirmations"`
	InstantCreditEnabled              *bool                         `json:"instant_credit_enabled"`
	InstantCreditMinAmount            *float64                      `json:"instant_credit_min_amount"`
	ScanRange                         *map[string]int               `json:"scan_range"`
	ScanConcurrency                   *map[string]int               `json:"scan_concurrency"`
	ScanIntervalSeconds               *int                          `json:"scan_interval_seconds"`
	ScanIntervalByChain               *map[string]int               `json:"scan_interval_by_chain"`
	ObserveHeadEnabled                *bool                         `json:"observe_head_enabled"`
	ObserveHeadIntervalSeconds        *int                          `json:"observe_head_interval_seconds"`
	RecentReplayIntervalSeconds       *int                          `json:"recent_replay_interval_seconds"`
	RecentReplayWindow                *int                          `json:"recent_replay_window"`
	RecentReplayBatchBlocks           *int                          `json:"recent_replay_batch_blocks"`
	GetLogsAddressBatchSize           *int                          `json:"get_logs_address_batch_size"`
	CreditedRecheckIntervalSeconds    *int                          `json:"credited_recheck_interval_seconds"`
	ProvisionalRecheckIntervalSeconds *int                          `json:"provisional_recheck_interval_seconds"`
	CreditedRecheckWindowMinutes      *int                          `json:"credited_recheck_window_minutes"`
	IdleGuardIntervalSeconds          *int                          `json:"idle_guard_interval_seconds"`
	ChainProofTTLSeconds              *int                          `json:"chain_proof_ttl_seconds"`
	NodeStatusTickSeconds             *int                          `json:"node_status_tick_seconds"`
	NodeStatusCacheTTLSeconds         *int                          `json:"node_status_cache_ttl_seconds"`
	CreditMinAmount                   *float64                      `json:"credit_min_amount"`
	CreditMaxAmount                   *float64                      `json:"credit_max_amount"`
	CreditMultiplier                  *float64                      `json:"credit_multiplier"`
	CreditBonusPercent                *float64                      `json:"credit_bonus_percent"`
	CreditRateMode                    *string                       `json:"credit_rate_mode"`
	OKXC2CPriceURL                    *string                       `json:"okx_c2c_price_url"`
	BinanceC2CPriceURL                *string                       `json:"binance_c2c_price_url"`
	NativePriceURL                    *string                       `json:"native_price_url"`
	HotIndex                          *uint32                       `json:"hot_index"`
	SweepAuto                         *bool                         `json:"sweep_auto"`
	AutoGasOnDeposit                  *bool                         `json:"auto_gas_on_deposit"`
	SweepConcurrency                  *int                          `json:"sweep_concurrency"`
	NativeScan                        *string                       `json:"native_scan"`
	NativePollSeconds                 *int                          `json:"native_poll_seconds"`
	ExplorerAPIKey                    *string                       `json:"explorer_api_key"`
	ExplorerAPIURL                    *map[string]string            `json:"explorer_api_url"`
	// Notify replaces the whole notification channel set when present. The
	// webhook URL is a bearer secret (it embeds the Bark device key), so the
	// public config view returns it blank; the console must send only changed
	// fields, otherwise an empty string disables the webhook.
	Notify *CryptoNotifyConfig `json:"notify"`
	// SharedAddress replaces the embedded shared-address payment config when present.
	SharedAddress *CryptoSharedAddressConfig `json:"shared_address"`
	// EVMForwarder replaces the optional CREATE2 forwarder config when present.
	EVMForwarder *EVMForwarderConfig `json:"evm_forwarder"`
	// SweepDestinationLock is deliberately absent: callers must not be able to
	// write the lock through the generic config endpoint.
}

// Apply overlays the patch onto base, leaving omitted fields untouched.
func (p CryptoConfigPatch) Apply(base CryptoConfig) CryptoConfig {
	out := base
	if p.Enabled != nil {
		out.Enabled = *p.Enabled
	}
	if p.Chains != nil {
		out.Chains = *p.Chains
	}
	if p.RPC != nil {
		out.RPC = *p.RPC
	}
	if p.RPCLimits != nil {
		out.RPCLimits = *p.RPCLimits
	}
	if p.RPCThrottleMs != nil {
		out.RPCThrottleMs = *p.RPCThrottleMs
	}
	if p.RPCRatePerSec != nil {
		out.RPCRatePerSec = *p.RPCRatePerSec
	}
	if p.SweepGlobalThreshold != nil {
		out.SweepGlobalThreshold = *p.SweepGlobalThreshold
	}
	if p.SweepMinPerAddress != nil {
		out.SweepMinPerAddress = *p.SweepMinPerAddress
	}
	if p.GasTopUp != nil {
		out.GasTopUp = *p.GasTopUp
	}
	if p.HotWalletEVM != nil {
		out.HotWalletEVM = *p.HotWalletEVM
	}
	if p.HotWalletSolana != nil {
		out.HotWalletSolana = *p.HotWalletSolana
	}
	if p.Confirmations != nil {
		out.Confirmations = *p.Confirmations
	}
	if p.InstantCreditEnabled != nil {
		// Copy the value: the patch struct may be reused by the caller.
		out.InstantCreditEnabled = boolPtr(*p.InstantCreditEnabled)
	}
	if p.InstantCreditMinAmount != nil {
		out.InstantCreditMinAmount = *p.InstantCreditMinAmount
	}
	if p.ScanRange != nil {
		out.ScanRange = *p.ScanRange
	}
	if p.ScanConcurrency != nil {
		out.ScanConcurrency = *p.ScanConcurrency
	}
	if p.ScanIntervalSeconds != nil {
		out.ScanIntervalSeconds = *p.ScanIntervalSeconds
	}
	if p.ScanIntervalByChain != nil {
		out.ScanIntervalByChain = maps.Clone(*p.ScanIntervalByChain)
	}
	if p.ObserveHeadEnabled != nil {
		out.ObserveHeadEnabled = boolPtr(*p.ObserveHeadEnabled)
	}
	if p.ObserveHeadIntervalSeconds != nil {
		out.ObserveHeadIntervalSeconds = *p.ObserveHeadIntervalSeconds
	}
	if p.RecentReplayIntervalSeconds != nil {
		out.RecentReplayIntervalSeconds = *p.RecentReplayIntervalSeconds
	}
	if p.RecentReplayWindow != nil {
		out.RecentReplayWindow = *p.RecentReplayWindow
	}
	if p.RecentReplayBatchBlocks != nil {
		out.RecentReplayBatchBlocks = *p.RecentReplayBatchBlocks
	}
	if p.GetLogsAddressBatchSize != nil {
		out.GetLogsAddressBatchSize = *p.GetLogsAddressBatchSize
	}
	if p.CreditedRecheckIntervalSeconds != nil {
		out.CreditedRecheckIntervalSeconds = *p.CreditedRecheckIntervalSeconds
	}
	if p.ProvisionalRecheckIntervalSeconds != nil {
		out.ProvisionalRecheckIntervalSeconds = *p.ProvisionalRecheckIntervalSeconds
	}
	if p.CreditedRecheckWindowMinutes != nil {
		out.CreditedRecheckWindowMinutes = *p.CreditedRecheckWindowMinutes
	}
	if p.IdleGuardIntervalSeconds != nil {
		out.IdleGuardIntervalSeconds = *p.IdleGuardIntervalSeconds
	}
	if p.ChainProofTTLSeconds != nil {
		out.ChainProofTTLSeconds = *p.ChainProofTTLSeconds
	}
	if p.NodeStatusTickSeconds != nil {
		out.NodeStatusTickSeconds = *p.NodeStatusTickSeconds
	}
	if p.NodeStatusCacheTTLSeconds != nil {
		out.NodeStatusCacheTTLSeconds = *p.NodeStatusCacheTTLSeconds
	}
	if p.CreditMinAmount != nil {
		out.CreditMinAmount = *p.CreditMinAmount
	}
	if p.CreditMaxAmount != nil {
		out.CreditMaxAmount = *p.CreditMaxAmount
	}
	if p.CreditMultiplier != nil {
		out.CreditMultiplier = *p.CreditMultiplier
	}
	if p.CreditBonusPercent != nil {
		out.CreditBonusPercent = *p.CreditBonusPercent
	}
	if p.CreditRateMode != nil {
		out.CreditRateMode = *p.CreditRateMode
	}
	if p.OKXC2CPriceURL != nil {
		out.OKXC2CPriceURL = *p.OKXC2CPriceURL
	}
	if p.BinanceC2CPriceURL != nil {
		out.BinanceC2CPriceURL = *p.BinanceC2CPriceURL
	}
	if p.NativePriceURL != nil {
		out.NativePriceURL = *p.NativePriceURL
	}
	if p.HotIndex != nil {
		out.HotIndex = *p.HotIndex
	}
	if p.SweepAuto != nil {
		out.SweepAuto = *p.SweepAuto
	}
	if p.AutoGasOnDeposit != nil {
		out.AutoGasOnDeposit = boolPtr(*p.AutoGasOnDeposit)
	}
	if p.SweepConcurrency != nil {
		out.SweepConcurrency = intPtr(*p.SweepConcurrency)
	}
	if p.NativeScan != nil {
		out.NativeScan = *p.NativeScan
	}
	if p.NativePollSeconds != nil {
		out.NativePollSeconds = *p.NativePollSeconds
	}
	if p.ExplorerAPIKey != nil {
		out.ExplorerAPIKey = *p.ExplorerAPIKey
	}
	if p.ExplorerAPIURL != nil {
		out.ExplorerAPIURL = *p.ExplorerAPIURL
	}
	if p.Notify != nil {
		out.Notify = p.Notify
	}
	if p.SharedAddress != nil {
		out.SharedAddress = cloneSharedAddressConfig(p.SharedAddress)
	}
	if p.EVMForwarder != nil {
		fwd := cloneEVMForwarderConfig(p.EVMForwarder)
		if fwd.AutoRotateLegacy == nil && base.EVMForwarder != nil && base.EVMForwarder.AutoRotateLegacy != nil {
			v := *base.EVMForwarder.AutoRotateLegacy
			fwd.AutoRotateLegacy = &v
		}
		out.EVMForwarder = fwd
	}
	return out
}

// configFingerprint hashes the entire normalized persisted snapshot. Every
// CryptoConfig field affects runtime configuration; none is a timestamp, nonce
// or display-only value. JSON sorts map keys, so identical snapshots stay stable
// and new persisted fields are covered automatically. Never log it or the JSON.
func configFingerprint(cfg CryptoConfig) (string, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return "", errors.New("crypto config: cannot serialize configuration fingerprint")
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// RPCEndpointLimits is the per-endpoint eth_getLogs capability an operator can
// declare so the scanner sizes each query correctly instead of discovering the
// limit by rejection.
type RPCEndpointLimits struct {
	// MaxBlocks caps the block span of one eth_getLogs. 0 = unknown.
	MaxBlocks uint64 `json:"max_blocks,omitempty"`
	// MaxAddresses caps how many addresses may appear in the topic filter.
	MaxAddresses int `json:"max_addresses,omitempty"`
}
