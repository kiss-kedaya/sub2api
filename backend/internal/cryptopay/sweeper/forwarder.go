package sweeper

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/nativeprice"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

const (
	forwarderDefaultGasLimit            = 300_000
	forwarderMinGasLimit                = 120_000
	forwarderMaxGasLimit                = 1_500_000
	defaultMaxInFlightForwarderPerChain = 8

	// MinForwarderSweepUSD is the hard per-address USD floor for Mode 3
	// CREATE2 forwarder auto-sweeps. Even if an operator lowers
	// sweep_min_per_address below $1, dust below $1.00 is never swept so
	// attackers cannot use sub-$1 deposits to burn operator gas.
	MinForwarderSweepUSD = 1.0

	// MaxForwarderGasCostRatio caps Mode 3 operator gas cost at 25% of the
	// swept USD value (when NativePriceUSD is wired, which production always
	// configures) so high-gas spikes on Ethereum never spend more gas than the
	// deposit is worth.
	MaxForwarderGasCostRatio = 0.25

	// defaultMaxDailyForwarderTxPerChain bounds total operator sweep broadcasts
	// per chain over any rolling 24-hour window as a circuit breaker against
	// unexpected spam or gas-burn loops.
	defaultMaxDailyForwarderTxPerChain = 200

	forwarderFailureBaseCooldown = 5 * time.Minute
	forwarderFailureMaxCooldown  = 6 * time.Hour
	forwarderDailyWindow         = 24 * time.Hour
)

// effectiveForwarderMinUSD returns the enforced minimum USD balance for a Mode 3
// forwarder sweep on chain: never below MinForwarderSweepUSD ($1.00).
func effectiveForwarderMinUSD(cfg Config, chain string) float64 {
	v := cfg.MinPerAddress[chain]
	if math.IsNaN(v) || math.IsInf(v, 0) || v < MinForwarderSweepUSD {
		return MinForwarderSweepUSD
	}
	return v
}

// forwarderBufferedFeeEstimate approximates the Mode 3 execution fee using the
// buffered default gas limit (1.25x) so Planner profitability gating aligns
// with Executor and avoids creating stuck planned jobs during gas spikes.
func forwarderBufferedFeeEstimate(chain string, gasPrice *big.Int) *big.Int {
	if gasPrice == nil || gasPrice.Sign() <= 0 {
		return new(big.Int)
	}
	buffered := uint64(forwarderDefaultGasLimit + forwarderDefaultGasLimit/4)
	need := new(big.Int).Mul(gasPrice, new(big.Int).SetUint64(buffered))
	if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
		need.Add(need, l1)
	}
	return need
}

// forwarderExpectedFeeWei computes the expected execution fee for profitability
// checks (baseFee + tipCap when EIP-1559 baseFee is available, clamped <= feeCap,
// otherwise feeCap) plus any OP-Stack L1 fee reserve. Hard budget & operator
// balance checks still use the full worst-case feeCap.
func forwarderExpectedFeeWei(chain string, quote rpc.EIP1559FeeQuote, gasLimit uint64) *big.Int {
	effectivePrice := quote.FeeCap
	if quote.BaseFee != nil && quote.BaseFee.Sign() > 0 && quote.TipCap != nil {
		expected := new(big.Int).Add(quote.BaseFee, quote.TipCap)
		if effectivePrice == nil || expected.Cmp(effectivePrice) < 0 {
			effectivePrice = expected
		}
	}
	if effectivePrice == nil || effectivePrice.Sign() <= 0 {
		return new(big.Int)
	}
	need := new(big.Int).Mul(effectivePrice, new(big.Int).SetUint64(gasLimit))
	if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
		need.Add(need, l1)
	}
	return need
}

// isNoPublicGasMarketForwarderChain reports whether chain is an explicitly
// recognized low-gas Mode 3 EVM chain whose native gas coin has no reliable
// public Binance USD ticker pair. Only these chains may skip the USD-ratio
// profitability check when NativePriceUSD returns ErrNoMarketForChain; hard
// native gas caps (ForwarderEffectiveGasBudget) and MinForwarderSweepUSD always
// remain strictly enforced.
func isNoPublicGasMarketForwarderChain(chain string) bool {
	switch strings.ToLower(strings.TrimSpace(chain)) {
	case "plasma", "xlayer":
		return true
	}
	return false
}

func canSkipForwarderGasProfitability(chain string, err error) bool {
	return errors.Is(err, nativeprice.ErrNoMarketForChain) && isNoPublicGasMarketForwarderChain(chain)
}

// forwarderFeeProfitable reports whether paying feeWei of chain's native coin
// (priced at nativePriceUSD) is economically justified for sweeping sweepUSD.
func forwarderFeeProfitable(feeWei *big.Int, nativePriceUSD, sweepUSD float64) bool {
	if sweepUSD < MinForwarderSweepUSD || math.IsNaN(sweepUSD) || math.IsInf(sweepUSD, 0) {
		return false
	}
	if nativePriceUSD <= 0 || math.IsNaN(nativePriceUSD) || math.IsInf(nativePriceUSD, 0) {
		return false
	}
	if feeWei == nil || feeWei.Sign() <= 0 {
		return true
	}
	feeUSD := toDecimal(feeWei, 18) * nativePriceUSD
	if math.IsNaN(feeUSD) || math.IsInf(feeUSD, 0) {
		return false
	}
	return feeUSD <= sweepUSD*MaxForwarderGasCostRatio
}

// ForwarderMeta holds the verified CREATE2 forwarder metadata for one EVM deposit address.
type ForwarderMeta struct {
	Salt         common.Hash
	Hub          common.Address
	InitCodeHash common.Hash
	// Treasury is populated when matched against an active or retired Hub spec.
	Treasury common.Address
}

// ForwarderHubSpec pairs one verified Hub deployment (active or retired) with
// its immutable Treasury and receiver initCodeHash.
type ForwarderHubSpec struct {
	Treasury     common.Address
	Hubs         map[string]common.Address // chain -> hub address
	InitCodeHash common.Hash
}

// ForwarderMetaLookup resolves whether an EVM deposit address is 'hd_eoa' or
// 'create2_forwarder' (and returns its stored salt/hub/initCodeHash metadata).
type ForwarderMetaLookup func(ctx context.Context, index uint32, address string) (addressKind string, meta *ForwarderMeta, err error)

// ForwarderRuntime wires the gas-only OperatorSigner and verified CREATE2 Hub
// configuration into Planner and Executor. In production, Service always
// attaches a non-nil ForwarderRuntime (even when Enabled=false or Signer=nil)
// so crypto_address_pool.address_kind is always inspected and create2_forwarder
// rows fail closed rather than falling through to HD EOA.
type ForwarderRuntime struct {
	Enabled       bool
	Signer        *forwarder.OperatorSigner
	Treasury      common.Address
	Hubs          map[string]common.Address   // chain -> active hub address
	InitCodeHash  common.Hash                 // expected active receiver initCodeHash
	RetiredHubs   []ForwarderHubSpec          // optional retired hubs for sweeping historical rows
	AllowedTokens map[string][]common.Address // optional per-chain ERC-20 allowlist
	Lookup        ForwarderMetaLookup         // optional test seam; nil queries crypto_address_pool
	MaxInFlight   int                         // per-chain concurrent unconfirmed forwarder tx cap (default 8)
	// MaxDailyTxPerChain bounds rolling 24h operator broadcasts per chain (default 200).
	MaxDailyTxPerChain int
	// Now overrides time.Now in unit tests for deterministic cooldown/cap checks.
	Now func() time.Time

	nonceMu      sync.Mutex
	chainMu      map[string]*sync.Mutex
	lastNonce    map[string]uint64
	hasLastNonce map[string]bool
	inFlightFees map[string]map[uint64]*big.Int // chain -> nonce -> reserved fee wei
	hydrated     map[string]bool                // chain -> persisted sweep_pending reservations hydrated
	addrCooldown map[string]forwarderAddrCooldown
	dailyTxTimes map[string][]time.Time
}

type forwarderAddrCooldown struct {
	failures int
	until    time.Time
}

// CopyProtectionStateFrom copies active per-address cooldowns and rolling 24h
// per-chain broadcast counts from a previous runtime instance so configuration
// reloads never reset anti-gas-burn protection state.
func (r *ForwarderRuntime) CopyProtectionStateFrom(prev *ForwarderRuntime) {
	if r == nil || prev == nil || r == prev {
		return
	}
	now := r.now()
	cutoff := now.Add(-forwarderDailyWindow)
	prev.nonceMu.Lock()
	var copiedCooldown map[string]forwarderAddrCooldown
	for k, st := range prev.addrCooldown {
		if now.Before(st.until) {
			if copiedCooldown == nil {
				copiedCooldown = make(map[string]forwarderAddrCooldown)
			}
			copiedCooldown[k] = st
		}
	}
	var copiedDaily map[string][]time.Time
	for ch, times := range prev.dailyTxTimes {
		var kept []time.Time
		for _, ts := range times {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) > 0 {
			if copiedDaily == nil {
				copiedDaily = make(map[string][]time.Time)
			}
			copiedDaily[ch] = kept
		}
	}
	prev.nonceMu.Unlock()

	if len(copiedCooldown) == 0 && len(copiedDaily) == 0 {
		return
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if len(copiedCooldown) > 0 {
		if r.addrCooldown == nil {
			r.addrCooldown = make(map[string]forwarderAddrCooldown, len(copiedCooldown))
		}
		for k, st := range copiedCooldown {
			r.addrCooldown[k] = st
		}
	}
	if len(copiedDaily) > 0 {
		if r.dailyTxTimes == nil {
			r.dailyTxTimes = make(map[string][]time.Time, len(copiedDaily))
		}
		for ch, times := range copiedDaily {
			r.dailyTxTimes[ch] = times
		}
	}
}

func (r *ForwarderRuntime) now() time.Time {
	if r != nil && r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *ForwarderRuntime) maxDailyTx() int {
	if r != nil && r.MaxDailyTxPerChain > 0 {
		return r.MaxDailyTxPerChain
	}
	return defaultMaxDailyForwarderTxPerChain
}

func forwarderCooldownKey(chain, address string) string {
	return strings.ToLower(strings.TrimSpace(chain)) + "|" + strings.ToLower(strings.TrimSpace(address))
}

func (r *ForwarderRuntime) inAddressCooldown(chain, address string) bool {
	if r == nil {
		return false
	}
	now := r.now()
	key := forwarderCooldownKey(chain, address)
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	st, ok := r.addrCooldown[key]
	return ok && now.Before(st.until)
}

func (r *ForwarderRuntime) recordAddressFailure(chain, address string) {
	if r == nil {
		return
	}
	now := r.now()
	key := forwarderCooldownKey(chain, address)
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if r.addrCooldown == nil {
		r.addrCooldown = make(map[string]forwarderAddrCooldown)
	}
	st := r.addrCooldown[key]
	st.failures++
	delay := forwarderFailureBaseCooldown
	for i := 1; i < st.failures && delay < forwarderFailureMaxCooldown; i++ {
		delay *= 3
		if delay > forwarderFailureMaxCooldown {
			delay = forwarderFailureMaxCooldown
		}
	}
	st.until = now.Add(delay)
	r.addrCooldown[key] = st
}

func (r *ForwarderRuntime) clearAddressFailure(chain, address string) {
	if r == nil {
		return
	}
	key := forwarderCooldownKey(chain, address)
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	delete(r.addrCooldown, key)
}

func (r *ForwarderRuntime) dailyCapReached(chain string) bool {
	if r == nil {
		return false
	}
	cutoff := r.now().Add(-forwarderDailyWindow)
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	times := r.dailyTxTimes[chain]
	if len(times) == 0 {
		return false
	}
	kept := times[:0]
	for _, ts := range times {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	r.dailyTxTimes[chain] = kept
	return len(kept) >= r.maxDailyTx()
}

func (r *ForwarderRuntime) recordDailyBroadcast(chain string) {
	if r == nil {
		return
	}
	now := r.now()
	cutoff := now.Add(-forwarderDailyWindow)
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if r.dailyTxTimes == nil {
		r.dailyTxTimes = make(map[string][]time.Time)
	}
	times := r.dailyTxTimes[chain]
	kept := times[:0]
	for _, ts := range times {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	r.dailyTxTimes[chain] = kept
}

func (r *ForwarderRuntime) isHydrated(chain string) bool {
	if r == nil {
		return true
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	return r.hydrated[chain]
}

func (r *ForwarderRuntime) markHydrated(chain string) {
	if r == nil {
		return
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if r.hydrated == nil {
		r.hydrated = make(map[string]bool)
	}
	r.hydrated[chain] = true
}

func (r *ForwarderRuntime) maxInFlight() int {
	if r != nil && r.MaxInFlight > 0 {
		return r.MaxInFlight
	}
	return defaultMaxInFlightForwarderPerChain
}

// pruneAndCountInFlightLocked removes nonces already mined (< confirmed) and
// returns the remaining in-flight count and total reserved native fee wei for chain.
func (r *ForwarderRuntime) pruneAndCountInFlightLocked(chain string, confirmed uint64) (int, *big.Int) {
	if r == nil {
		return 0, new(big.Int)
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	byNonce := r.inFlightFees[chain]
	if len(byNonce) == 0 {
		return 0, new(big.Int)
	}
	total := new(big.Int)
	for n, fee := range byNonce {
		if n < confirmed {
			delete(byNonce, n)
			continue
		}
		if fee != nil && fee.Sign() > 0 {
			total.Add(total, fee)
		}
	}
	return len(byNonce), total
}

func (r *ForwarderRuntime) reserveInFlightLocked(chain string, nonce uint64, fee *big.Int) {
	if r == nil || fee == nil || fee.Sign() <= 0 {
		return
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if r.inFlightFees == nil {
		r.inFlightFees = make(map[string]map[uint64]*big.Int)
	}
	if r.inFlightFees[chain] == nil {
		r.inFlightFees[chain] = make(map[uint64]*big.Int)
	}
	r.inFlightFees[chain][nonce] = new(big.Int).Set(fee)
}

func (r *ForwarderRuntime) otherReservedFees(chain string, excludeNonce uint64) *big.Int {
	if r == nil {
		return new(big.Int)
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	total := new(big.Int)
	for n, fee := range r.inFlightFees[chain] {
		if n == excludeNonce || fee == nil || fee.Sign() <= 0 {
			continue
		}
		total.Add(total, fee)
	}
	return total
}

func (r *ForwarderRuntime) releaseInFlight(chain string, nonce uint64) {
	if r == nil {
		return
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if byNonce := r.inFlightFees[chain]; byNonce != nil {
		delete(byNonce, nonce)
	}
}

// matchHubSpec finds the configured active or retired Hub specification for
// (chain, meta.Hub, meta.InitCodeHash). Returns (spec, true) only on an exact
// match with a non-zero Treasury.
func (r *ForwarderRuntime) matchHubSpec(chain string, meta *ForwarderMeta) (ForwarderHubSpec, bool) {
	if r == nil || meta == nil || meta.Hub == (common.Address{}) || meta.InitCodeHash == (common.Hash{}) {
		return ForwarderHubSpec{}, false
	}
	if activeHub, ok := r.Hubs[chain]; ok && activeHub != (common.Address{}) && meta.Hub == activeHub {
		if (r.InitCodeHash == (common.Hash{}) || meta.InitCodeHash == r.InitCodeHash) && r.Treasury != (common.Address{}) {
			return ForwarderHubSpec{
				Treasury:     r.Treasury,
				Hubs:         r.Hubs,
				InitCodeHash: meta.InitCodeHash,
			}, true
		}
	}
	for _, rh := range r.RetiredHubs {
		retHub, ok := rh.Hubs[chain]
		if !ok || retHub == (common.Address{}) || meta.Hub != retHub {
			continue
		}
		if rh.InitCodeHash != (common.Hash{}) && meta.InitCodeHash != rh.InitCodeHash {
			continue
		}
		if rh.Treasury == (common.Address{}) {
			continue
		}
		return rh, true
	}
	return ForwarderHubSpec{}, false
}

func (r *ForwarderRuntime) lockChain(chain string) func() {
	r.nonceMu.Lock()
	if r.chainMu == nil {
		r.chainMu = make(map[string]*sync.Mutex)
	}
	mu := r.chainMu[chain]
	if mu == nil {
		mu = &sync.Mutex{}
		r.chainMu[chain] = mu
	}
	r.nonceMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// nextMinNonceLocked returns the minimum next nonce tracked in memory for chain.
// Synchronized with nonceMu so concurrent chains never race on the shared maps.
func (r *ForwarderRuntime) nextMinNonceLocked(chain string) (uint64, bool) {
	if r == nil {
		return 0, false
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if !r.hasLastNonce[chain] {
		return 0, false
	}
	return r.lastNonce[chain] + 1, true
}

// recordNonceLocked advances the monotonic per-chain operator nonce watermark.
// Synchronized with nonceMu so concurrent chains never race on the shared maps.
func (r *ForwarderRuntime) recordNonceLocked(chain string, nonce uint64) {
	if r == nil {
		return
	}
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if r.lastNonce == nil {
		r.lastNonce = make(map[string]uint64)
	}
	if r.hasLastNonce == nil {
		r.hasLastNonce = make(map[string]bool)
	}
	if !r.hasLastNonce[chain] || nonce > r.lastNonce[chain] {
		r.lastNonce[chain] = nonce
		r.hasLastNonce[chain] = true
	}
}

// RollbackNonce rolls back or clears the in-memory operator nonce watermark for
// chain under its chain lock when an unbroadcast forwarder sweep nonce is
// released on the free-nonce path. Only rolls back when lastNonce == releasedNonce
// so an already-broadcast higher nonce is never wiped. When confirmed == 0,
// hasLastNonce is cleared instead of subtracting 1 (avoiding uint64 underflow).
func (r *ForwarderRuntime) RollbackNonce(chain string, releasedNonce, confirmed uint64) {
	if r == nil {
		return
	}
	unlock := r.lockChain(chain)
	defer unlock()
	r.rollbackNonceLocked(chain, releasedNonce, confirmed)
}

// ReleaseAndRollbackNonce holds chain's lock across releaseFn (durable DB
// release) and the conditional in-memory operator nonce rollback so concurrent
// workers on the same chain cannot race between DB update and rollback. Lock
// order (chain lock -> DB save -> nonceMu) matches prepareAndBroadcastForwarderSweep.
// Degrades cleanly to calling releaseFn directly when r is nil.
func (r *ForwarderRuntime) ReleaseAndRollbackNonce(chain string, releasedNonce, confirmed uint64, releaseFn func() error) error {
	if r == nil {
		return releaseFn()
	}
	unlock := r.lockChain(chain)
	defer unlock()
	if err := releaseFn(); err != nil {
		return err
	}
	r.rollbackNonceLocked(chain, releasedNonce, confirmed)
	return nil
}

func (r *ForwarderRuntime) rollbackNonceLocked(chain string, releasedNonce, confirmed uint64) {
	r.nonceMu.Lock()
	defer r.nonceMu.Unlock()
	if byNonce := r.inFlightFees[chain]; byNonce != nil {
		delete(byNonce, releasedNonce)
	}
	if !r.hasLastNonce[chain] || r.lastNonce[chain] != releasedNonce {
		return
	}
	if confirmed == 0 {
		r.hasLastNonce[chain] = false
		delete(r.lastNonce, chain)
		return
	}
	target := confirmed - 1
	if target < r.lastNonce[chain] {
		r.lastNonce[chain] = target
	}
}

func (r *ForwarderRuntime) tokenAllowed(chain string, token common.Address) bool {
	if r == nil || len(r.AllowedTokens) == 0 {
		return true
	}
	list := r.AllowedTokens[chain]
	if len(list) == 0 {
		return true
	}
	for _, allowed := range list {
		if allowed == token {
			return true
		}
	}
	return false
}

// SetForwarder attaches the optional CREATE2 forwarder runtime to Executor.
func (e *Executor) SetForwarder(rt *ForwarderRuntime) {
	e.forwarder = rt
}

// WithForwarderOnly returns a shallow copy of Executor that only executes
// create2_forwarder jobs (leaving legacy hd_eoa and Solana jobs deferred when
// the Shamir vault is locked).
func (e *Executor) WithForwarderOnly() *Executor {
	scoped := *e
	scoped.forwarderOnly = true
	return &scoped
}

// SetForwarder attaches the optional CREATE2 forwarder runtime to Planner so
// forwarder entries skip child-address gas top-up estimation and native gas reserves.
func (p *Planner) SetForwarder(rt *ForwarderRuntime) {
	p.forwarder = rt
}

func lookupForwarderPoolRow(ctx context.Context, q jobDB, index uint32, address string, matchIndex bool) (string, *ForwarderMeta, error) {
	if q == nil {
		return forwarder.AddressKindHDEOA, nil, nil
	}
	var (
		kind, saltHex, hubHex, initHashHex string
		storedIndex                        int64
		err                                error
	)
	if matchIndex {
		err = q.QueryRowContext(ctx,
			`SELECT COALESCE(address_kind, 'hd_eoa'),
			        COALESCE(forwarder_salt, ''),
			        COALESCE(forwarder_hub, ''),
			        COALESCE(forwarder_init_code_hash, ''),
			        derivation_index
			   FROM crypto_address_pool
			  WHERE chain_family = 'evm'
			    AND derivation_index = $1
			    AND lower(address) = lower($2)
			  LIMIT 1`,
			int64(index), address).Scan(&kind, &saltHex, &hubHex, &initHashHex, &storedIndex)
	} else {
		err = q.QueryRowContext(ctx,
			`SELECT COALESCE(address_kind, 'hd_eoa'),
			        COALESCE(forwarder_salt, ''),
			        COALESCE(forwarder_hub, ''),
			        COALESCE(forwarder_init_code_hash, ''),
			        derivation_index
			   FROM crypto_address_pool
			  WHERE chain_family = 'evm'
			    AND lower(address) = lower($1)
			  LIMIT 1`,
			address).Scan(&kind, &saltHex, &hubHex, &initHashHex, &storedIndex)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return forwarder.AddressKindHDEOA, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if kind == "" || kind == forwarder.AddressKindHDEOA {
		return forwarder.AddressKindHDEOA, nil, nil
	}
	meta, parseErr := parseForwarderMeta(saltHex, hubHex, initHashHex)
	if parseErr != nil {
		return kind, nil, parseErr
	}
	if !matchIndex && storedIndex >= 0 {
		expectedSalt := forwarder.SaltFromIndex(uint64(storedIndex))
		if meta.Salt != expectedSalt {
			return kind, nil, fmt.Errorf("forwarder salt does not match pool derivation index")
		}
	}
	return kind, meta, nil
}

func parseForwarderMeta(saltHex, hubHex, initHashHex string) (*ForwarderMeta, error) {
	if !common.IsHexAddress(hubHex) || isZeroAddress(hubHex) {
		return nil, fmt.Errorf("invalid forwarder hub address in pool metadata")
	}
	saltBytes, err := decodeStrict32Hex(saltHex)
	if err != nil {
		return nil, fmt.Errorf("invalid forwarder salt in pool metadata")
	}
	initBytes, err := decodeStrict32Hex(initHashHex)
	if err != nil {
		return nil, fmt.Errorf("invalid forwarder init_code_hash in pool metadata")
	}
	meta := &ForwarderMeta{
		Salt:         common.BytesToHash(saltBytes),
		Hub:          common.HexToAddress(hubHex),
		InitCodeHash: common.BytesToHash(initBytes),
	}
	if meta.InitCodeHash == (common.Hash{}) {
		return nil, fmt.Errorf("zero forwarder init_code_hash in pool metadata")
	}
	return meta, nil
}

func decodeStrict32Hex(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 66 || (!strings.HasPrefix(trimmed, "0x") && !strings.HasPrefix(trimmed, "0X")) {
		return nil, fmt.Errorf("expected 32-byte 0x hex string")
	}
	return hex.DecodeString(trimmed[2:])
}

func verifyForwarderMetaForChain(rt *ForwarderRuntime, chain string, index uint32, address string, checkIndex bool, meta *ForwarderMeta) (common.Address, error) {
	if rt == nil || !rt.Enabled {
		return common.Address{}, fmt.Errorf("forwarder sweep refused: evm_forwarder mode is disabled")
	}
	if rt.Signer == nil {
		return common.Address{}, fmt.Errorf("forwarder sweep refused: operator signer is not configured")
	}
	if meta == nil {
		return common.Address{}, fmt.Errorf("forwarder sweep refused: missing forwarder metadata")
	}
	spec, ok := rt.matchHubSpec(chain, meta)
	if !ok {
		return common.Address{}, fmt.Errorf("forwarder sweep refused: pool hub %s / init_code_hash does not match any active or retired hub for %s", meta.Hub.Hex(), chain)
	}
	if spec.Treasury == (common.Address{}) || spec.Treasury == meta.Hub {
		return common.Address{}, fmt.Errorf("forwarder sweep refused: treasury address is not configured")
	}
	if err := verifyForwarderMetaIdentity(index, address, checkIndex, meta); err != nil {
		return common.Address{}, err
	}
	meta.Treasury = spec.Treasury
	return spec.Treasury, nil
}

func verifyForwarderMetaIdentity(index uint32, address string, checkIndex bool, meta *ForwarderMeta) error {
	if meta == nil {
		return fmt.Errorf("forwarder verification refused: missing forwarder metadata")
	}
	if checkIndex {
		expectedSalt := forwarder.SaltFromIndex(uint64(index))
		if meta.Salt != expectedSalt {
			return fmt.Errorf("forwarder verification refused: pool salt does not match derivation index %d", index)
		}
	}
	if !common.IsHexAddress(address) || isZeroAddress(address) {
		return fmt.Errorf("forwarder verification refused: invalid deposit address")
	}
	predicted := forwarder.PredictDepositAddress(meta.Hub, meta.Salt, meta.InitCodeHash)
	if predicted != common.HexToAddress(address) {
		return fmt.Errorf("forwarder verification refused: CREATE2 prediction does not match deposit address")
	}
	return nil
}

func (e *Executor) resolveForwarderRow(ctx context.Context, chain string, index uint32, address string, matchIndex bool, hintKind string) (string, *ForwarderMeta, error) {
	if isSolanaChain(chain) {
		return forwarder.AddressKindHDEOA, nil, nil
	}
	if e.forwarder == nil {
		if hintKind == forwarder.AddressKindCreate2Forwarder {
			return forwarder.AddressKindCreate2Forwarder, nil, fmt.Errorf("forwarder runtime is not configured")
		}
		return forwarder.AddressKindHDEOA, nil, nil
	}
	if e.forwarder.Lookup != nil {
		return e.forwarder.Lookup(ctx, index, address)
	}
	return lookupForwarderPoolRow(ctx, e.queries(), index, address, matchIndex)
}

// resolveForwarderMeta determines whether (chain, index, address) is a
// create2_forwarder address for sweep execution. Fails closed whenever a row is
// create2_forwarder (even if evm_forwarder is disabled or Signer is nil) so a
// forwarder contract can NEVER fall through into legacy HD EOA gas/signing.
func (e *Executor) resolveForwarderMeta(ctx context.Context, chain string, index uint32, address string, matchIndex bool, hintKind string) (*ForwarderMeta, bool, error) {
	kind, meta, err := e.resolveForwarderRow(ctx, chain, index, address, matchIndex, hintKind)
	if err != nil {
		return nil, true, err
	}
	if kind == "" || kind == forwarder.AddressKindHDEOA {
		return nil, false, nil
	}
	if kind != forwarder.AddressKindCreate2Forwarder {
		return nil, true, fmt.Errorf("unsupported pool address_kind %q", kind)
	}
	if _, err := verifyForwarderMetaForChain(e.forwarder, chain, index, address, matchIndex, meta); err != nil {
		return nil, true, err
	}
	return meta, true, nil
}

// resolveForwarderMetaForVerify resolves and cryptographically validates a
// create2_forwarder row for read-only receipt auditing, reconciliation, mined
// recovery, and stale-tx release — working even when evm_forwarder is disabled
// or the operator signer key is absent.
func (e *Executor) resolveForwarderMetaForVerify(ctx context.Context, chain string, index uint32, address string, matchIndex bool, hintKind string) (*ForwarderMeta, bool, error) {
	kind, meta, err := e.resolveForwarderRow(ctx, chain, index, address, matchIndex, hintKind)
	if err != nil {
		return nil, true, err
	}
	if kind == "" || kind == forwarder.AddressKindHDEOA {
		return nil, false, nil
	}
	if kind != forwarder.AddressKindCreate2Forwarder {
		return nil, true, fmt.Errorf("unsupported pool address_kind %q", kind)
	}
	if err := verifyForwarderMetaIdentity(index, address, matchIndex, meta); err != nil {
		return nil, true, err
	}
	return meta, true, nil
}

func (p *Planner) isForwarderBalance(ctx context.Context, chain string, index uint32, address string) (bool, error) {
	if p == nil || p.forwarder == nil || isSolanaChain(chain) {
		return false, nil
	}
	var (
		kind string
		err  error
	)
	if p.forwarder.Lookup != nil {
		kind, _, err = p.forwarder.Lookup(ctx, index, address)
	} else if p.db != nil {
		kind, _, err = lookupForwarderPoolRow(ctx, p.db, index, address, true)
	}
	if err != nil {
		return false, err
	}
	if kind == "" || kind == forwarder.AddressKindHDEOA {
		return false, nil
	}
	if kind == forwarder.AddressKindCreate2Forwarder {
		return true, nil
	}
	return false, fmt.Errorf("unsupported pool address_kind %q", kind)
}

func (e *Executor) verifyForwarderHubOnce(ctx context.Context, pool *rpc.Pool, chain string, meta *ForwarderMeta) error {
	if e.forwarder == nil || e.forwarder.Signer == nil {
		return fmt.Errorf("forwarder operator signer unavailable")
	}
	if meta == nil || meta.Hub == (common.Address{}) || meta.Treasury == (common.Address{}) {
		return fmt.Errorf("forwarder hub or treasury metadata missing")
	}
	hubKey := chain + ":" +
		strings.ToLower(meta.Hub.Hex()) + ":" +
		strings.ToLower(meta.Treasury.Hex()) + ":" +
		strings.ToLower(meta.InitCodeHash.Hex()) + ":" +
		strings.ToLower(e.forwarder.Signer.Address().Hex())
	if e.verifiedHubMu != nil && e.verifiedHubs != nil {
		e.verifiedHubMu.Lock()
		ok := e.verifiedHubs[hubKey]
		e.verifiedHubMu.Unlock()
		if ok {
			return nil
		}
	}
	if _, err := forwarder.VerifyHubOnChain(ctx, pool, meta.Hub, meta.Treasury, e.forwarder.Signer.Address(), meta.InitCodeHash); err != nil {
		return err
	}
	if e.verifiedHubMu != nil && e.verifiedHubs != nil {
		e.verifiedHubMu.Lock()
		e.verifiedHubs[hubKey] = true
		e.verifiedHubMu.Unlock()
	}
	return nil
}

func (e *Executor) forwarderCalldataForJob(job *sweepJob, meta *ForwarderMeta) ([]byte, error) {
	if e.isNativeSweep(job.Chain, job.Token) {
		return forwarder.EncodeSweepNative(meta.Salt), nil
	}
	if !common.IsHexAddress(job.Token) || isZeroAddress(job.Token) {
		return nil, fmt.Errorf("invalid ERC-20 token address for forwarder sweep")
	}
	return forwarder.EncodeSweepERC20(meta.Salt, common.HexToAddress(job.Token))
}

func (e *Executor) resumeForwarder(ctx context.Context, pool *rpc.Pool, job *sweepJob, meta *ForwarderMeta, required uint64) (SweepEntry, error) {
	if e.forwarder == nil || e.forwarder.Signer == nil {
		return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("forwarder operator signer is not configured")))
	}
	expectedTreasury := meta.Treasury
	if expectedTreasury == (common.Address{}) {
		expectedTreasury = e.forwarder.Treasury
	}
	if expectedTreasury == (common.Address{}) || !strings.EqualFold(job.Destination, expectedTreasury.Hex()) {
		return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("forwarder sweep refused: job destination does not match verified treasury")))
	}
	if job.Revision > 0 && job.SweepRaw == "" && job.SweepHash == "" && job.Status != "swept" && job.Status != "failed" {
		var superseded bool
		if err := e.queries().QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM sweep_records WHERE id>$1 AND chain=$2
			  AND lower(from_address)=lower($3) AND lower(token)=lower($4) AND status='swept')`,
			job.ID, job.Chain, job.Address, job.Token).Scan(&superseded); err == nil && superseded {
			job.Status = "failed"
			job.Error = "stale pending released: superseded by a swept job for the same address/token"
			if _, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET status='failed', error=$2, updated_at=NOW() WHERE id=$1`, job.ID, job.Error); err != nil {
				return pendingError(job, atStep(StepPersist, err))
			}
			out := job.outcome()
			out.Status = "failed"
			out.Error = job.Error
			return out, nil
		}
	}

	// Already-signed forwarder sweep tx: reprice if underpriced, release if provably dead/consumed, else observe & verify logs.
	if job.SweepRaw != "" {
		if job.Status == "sweep_pending" {
			beforeHash := job.SweepHash
			if repriceErr := e.refreshUnderpricedForwarderSweep(ctx, pool, job, meta, e.forwarder.Signer.Address()); repriceErr != nil {
				if errors.Is(repriceErr, errGasPayerUnderfunded) || errors.Is(repriceErr, errGasQuoteExceedsBudget) || errors.Is(repriceErr, errForwarderGasUnprofitable) {
					return e.deferJob(ctx, job, atStep(StepGasFund, repriceErr))
				}
				return pendingError(job, atStep(StepGasPrice, repriceErr))
			}
			// Skip releaseStaleTransaction on the turn a replacement hash was
			// just signed so a freshly bumped tx is broadcast/observed first.
			if job.Status == "sweep_pending" && job.SweepHash == beforeHash {
				staleNonce, hasStaleNonce := uint64(0), false
				if parsed, parseErr := strconv.ParseUint(job.SweepNonce, 10, 64); parseErr == nil {
					staleNonce, hasStaleNonce = parsed, true
				}
				released, err := e.releaseStaleTransaction(ctx, pool, job, false, true)
				if err != nil {
					return pendingError(job, atStep(StepReceipt, err))
				}
				if released {
					if hasStaleNonce {
						e.forwarder.releaseInFlight(job.Chain, staleNonce)
					}
					return job.outcome(), nil
				}
			}
		}
		return e.settleForwarder(ctx, pool, job, meta, required, false)
	}

	if _, _, err := e.validateEntry(job.PlanEntry); err != nil {
		return e.jobError(ctx, job, atStep(StepValidate, err))
	}
	if !e.isNativeSweep(job.Chain, job.Token) {
		if !e.forwarder.tokenAllowed(job.Chain, common.HexToAddress(job.Token)) {
			return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("forwarder sweep refused: token %s is not in allowed_tokens for %s", job.Token, job.Chain)))
		}
	}
	// Fail-closed on-chain hub verification BEFORE signing anything.
	if err := e.verifyForwarderHubOnce(ctx, pool, job.Chain, meta); err != nil {
		return e.jobError(ctx, job, atStep(StepValidate, err))
	}
	// If a Mode 3 v3 ERC-20 sweep already co-swept native funds before the native
	// scanner caught up (zero or partial scan at ERC-20 settle time), live native
	// balance will be below the newly planned native amount. Reconcile confirmed
	// ERC-20 sweep receipts for this address BEFORE failing on live balance so
	// late-scanned deposits settle cleanly without counting ignored dust or
	// masking newer post-sweep deposits.
	if e.isNativeSweep(job.Chain, job.Token) {
		if live, balErr := pool.Balance(ctx, job.Address); balErr == nil && job.RawAmount != nil && live.Cmp(job.RawAmount) < 0 {
			reconciled, recErr := e.reconcileLateIncidentalNativeSweeps(ctx, pool, job)
			if recErr != nil {
				return e.jobError(ctx, job, atStep(StepBalanceRead, recErr))
			}
			if reconciled {
				if reloaded, loadErr := e.loadJob(ctx, job.ID); loadErr == nil && reloaded.Status == "swept" {
					*job = *reloaded
					return job.outcome(), nil
				}
			}
		}
	}
	if err := e.checkCurrentSweepBalance(ctx, pool, job); err != nil {
		return e.jobError(ctx, job, atStep(StepBalanceRead, err))
	}
	// Native forwarder sweep sends full live balance (operator pays gas, so NO child reserve!).
	if e.isNativeSweep(job.Chain, job.Token) {
		if err := e.capForwarderNativeSweepAmount(ctx, pool, job); err != nil {
			return e.jobError(ctx, job, atStep(StepBalanceRead, err))
		}
	}
	// Hard $1.00 USD floor for Mode 3 forwarder sweeps (defense-in-depth even if
	// a job was created before threshold validation or balance dropped).
	sweepUSD, hasSweepUSD, usdErr := e.forwarderJobUSDValue(ctx, job)
	if usdErr != nil {
		return e.releaseUnsignedForwarderDeferred(ctx, job, StepBalanceRead, errForwarderGasUnprofitable)
	}
	if hasSweepUSD && sweepUSD < effectiveForwarderMinUSD(e.config, job.Chain) {
		return e.jobError(ctx, job, atStep(StepValidate, fmt.Errorf("%w: forwarder balance $%.4f is below minimum $%.2f",
			errStaleSweepPlan, sweepUSD, effectiveForwarderMinUSD(e.config, job.Chain))))
	}
	if e.forwarder.inAddressCooldown(job.Chain, job.Address) {
		return e.releaseUnsignedForwarderDeferred(ctx, job, StepGasFund, errForwarderCooldownActive)
	}
	if e.forwarder.dailyCapReached(job.Chain) {
		return e.releaseUnsignedForwarderDeferred(ctx, job, StepGasFund, errForwarderDailyCapReached)
	}
	busy, err := e.addressBusy(ctx, job)
	if err != nil {
		return pendingError(job, &stepError{step: StepAddressBusy, err: &persistenceError{err}})
	}
	if busy {
		return e.jobError(ctx, job, atStep(StepAddressBusy, fmt.Errorf("address has another unresolved transaction")))
	}

	calldata, err := e.forwarderCalldataForJob(job, meta)
	if err != nil {
		return e.jobError(ctx, job, atStep(StepValidate, err))
	}

	opAddr := e.forwarder.Signer.Address()
	justBroadcast, signErr := e.prepareAndBroadcastForwarderSweep(ctx, pool, job, meta, opAddr, calldata)
	if signErr != nil {
		if errors.Is(signErr, errGasPayerPending) {
			job.Error = reasonAwaitingGasPayer
			if saveErr := e.saveJob(ctx, job); saveErr != nil {
				return pendingError(job, saveErr)
			}
			return job.outcome(), nil
		}
		if errors.Is(signErr, errForwarderGasUnprofitable) || errors.Is(signErr, errForwarderEstimateFailed) ||
			errors.Is(signErr, errForwarderCooldownActive) || errors.Is(signErr, errForwarderDailyCapReached) {
			return e.releaseUnsignedForwarderDeferred(ctx, job, StepGasFund, signErr)
		}
		if errors.Is(signErr, errGasPayerUnderfunded) || errors.Is(signErr, errGasQuoteExceedsBudget) {
			return e.deferJob(ctx, job, atStep(StepGasFund, signErr))
		}
		return e.jobError(ctx, job, signErr)
	}
	return e.settleForwarder(ctx, pool, job, meta, required, justBroadcast)
}

// releaseUnsignedForwarderDeferred releases an unsigned Mode 3 job that failed
// preflight anti-gas-burn checks (profitability, estimateGas, cooldown, daily
// cap) so it never remains stuck as an immortal status='planned' reservation
// starving other tokens on the same deposit address. Because zero bytes were
// signed or broadcast, marking status='failed' releases addressBusy while
// keeping the full credited balance eligible in UnsweptBalances for future runs.
func (e *Executor) releaseUnsignedForwarderDeferred(ctx context.Context, job *sweepJob, step string, cause error) (SweepEntry, error) {
	if job.SweepRaw != "" || job.SweepHash != "" {
		return e.deferJob(ctx, job, atStep(step, cause))
	}
	safeErr := rpc.SafeError(cause)
	job.Status = "failed"
	job.Error = safeErr
	if _, err := e.queries().ExecContext(ctx,
		`UPDATE sweep_records SET status='failed', error=$2, updated_at=NOW()
		  WHERE id=$1 AND status IN ('planned','gas_pending','gas_confirmed')
		    AND sweep_raw_tx='' AND sweep_tx_hash=''`,
		job.ID, safeErr); err != nil {
		return pendingError(job, atStep(StepPersist, err))
	}
	out := job.outcome()
	out.Status = "failed"
	out.Error = safeErr
	out.Step = step
	out.Category = FailureCategory(cause)
	out.UnsignedDeferred = !errors.Is(cause, errForwarderCooldownActive) && !errors.Is(cause, errForwarderDailyCapReached)
	return out, nil
}

func (e *Executor) forwarderJobUSDValue(ctx context.Context, job *sweepJob) (float64, bool, error) {
	amountDec := toDecimal(job.RawAmount, job.Decimals)
	if !e.isNativeSweep(job.Chain, job.Token) {
		return amountDec, true, nil
	}
	if e.config.NativePriceUSD == nil {
		return 0, false, nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	price, err := e.config.NativePriceUSD(qCtx, job.Chain)
	if err != nil || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		if err == nil {
			err = fmt.Errorf("invalid native USD price %v for %s", price, job.Chain)
		}
		return 0, false, err
	}
	return amountDec * price, true, nil
}

func (e *Executor) checkForwarderGasProfitability(ctx context.Context, chain string, feeWei *big.Int, sweepUSD float64) error {
	if e.config.NativePriceUSD == nil {
		return nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	nativeUSD, err := e.config.NativePriceUSD(qCtx, chain)
	if err != nil {
		if canSkipForwarderGasProfitability(chain, err) {
			return nil
		}
		slog.Warn("[cryptopay] forwarder sweep deferred: native USD price unavailable for profitability check",
			"chain", chain)
		return errForwarderGasUnprofitable
	}
	if nativeUSD <= 0 || math.IsNaN(nativeUSD) || math.IsInf(nativeUSD, 0) {
		slog.Warn("[cryptopay] forwarder sweep deferred: native USD price unavailable for profitability check",
			"chain", chain)
		return errForwarderGasUnprofitable
	}
	if !forwarderFeeProfitable(feeWei, nativeUSD, sweepUSD) {
		feeUSD := toDecimal(feeWei, 18) * nativeUSD
		slog.Warn("[cryptopay] forwarder sweep deferred: estimated gas cost exceeds profitability ratio",
			"chain", chain, "sweep_usd", sweepUSD, "fee_usd", feeUSD, "max_ratio", MaxForwarderGasCostRatio)
		return errForwarderGasUnprofitable
	}
	return nil
}

func (e *Executor) capForwarderNativeSweepAmount(ctx context.Context, pool *rpc.Pool, job *sweepJob) error {
	live, err := pool.Balance(ctx, job.Address)
	if err != nil {
		return err
	}
	if live.Sign() <= 0 {
		return fmt.Errorf("live native balance is zero for forwarder address")
	}
	if live.Cmp(job.RawAmount) >= 0 {
		return nil
	}
	result, err := e.queries().ExecContext(ctx, `UPDATE sweep_records SET
		amount=$2, raw_amount=$3, revision=revision+1, updated_at=NOW()
		WHERE id=$1 AND job_version=1 AND revision=$4
		AND status IN ('planned','gas_pending','gas_confirmed')
		AND sweep_raw_tx='' AND sweep_tx_hash=''`, job.ID,
		amountString(live, job.Decimals), live.String(), job.Revision)
	if err == nil {
		var changed int64
		changed, err = result.RowsAffected()
		if err == nil && changed != 1 {
			err = fmt.Errorf("unsigned forwarder native job changed before balance cap")
		}
	}
	if err != nil {
		return &persistenceError{err}
	}
	job.RawAmount = new(big.Int).Set(live)
	job.AmountDecimal = toDecimal(job.RawAmount, job.Decimals)
	job.Revision++
	return nil
}

type forwarderEstimateError struct {
	cause error
}

func (e *forwarderEstimateError) Error() string {
	if e == nil || e.cause == nil {
		return errForwarderEstimateFailed.Error()
	}
	return fmt.Sprintf("%s: %s", errForwarderEstimateFailed.Error(), rpc.SafeError(e.cause))
}

func (e *forwarderEstimateError) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.cause == nil {
		return []error{errForwarderEstimateFailed}
	}
	return []error{errForwarderEstimateFailed, e.cause}
}

func (e *Executor) estimateForwarderGasLimit(ctx context.Context, pool *rpc.Pool, operator, hub common.Address, calldata []byte) (uint64, error) {
	if pool == nil {
		return 0, fmt.Errorf("%w: rpc pool unavailable", errForwarderEstimateFailed)
	}
	est, err := pool.EstimateGas(ctx, operator.Hex(), hub.Hex(), calldata, nil)
	if err != nil {
		return 0, &forwarderEstimateError{cause: err}
	}
	if est == 0 {
		return 0, fmt.Errorf("%w: zero gas estimate", errForwarderEstimateFailed)
	}
	if est > forwarderMaxGasLimit {
		return 0, fmt.Errorf("%w: gas estimate %d exceeds max %d", errForwarderEstimateFailed, est, forwarderMaxGasLimit)
	}
	buffered := est + est/4
	if buffered < forwarderMinGasLimit {
		buffered = forwarderMinGasLimit
	}
	if buffered > forwarderMaxGasLimit {
		buffered = forwarderMaxGasLimit
	}
	return buffered, nil
}

func (e *Executor) prepareAndBroadcastForwarderSweep(
	ctx context.Context,
	pool *rpc.Pool,
	job *sweepJob,
	meta *ForwarderMeta,
	opAddr common.Address,
	calldata []byte,
) (bool, error) {
	unlock := e.forwarder.lockChain(job.Chain)
	defer unlock()

	if e.forwarder.dailyCapReached(job.Chain) {
		slog.Warn("[cryptopay] forwarder sweep deferred: per-chain 24h operator tx cap reached",
			"job_id", job.ID, "chain", job.Chain, "cap", e.forwarder.maxDailyTx())
		return false, errForwarderDailyCapReached
	}

	quote, err := pool.EIP1559FeeQuote(ctx)
	if err != nil {
		return false, atStep(StepGasPrice, err)
	}
	tipCap := quote.TipCap
	feeCap := quote.FeeCap
	gasLimit, estErr := e.estimateForwarderGasLimit(ctx, pool, opAddr, meta.Hub, calldata)
	if estErr != nil {
		var rpcFail *rpc.Failure
		isUnderfunded := strings.Contains(strings.ToLower(estErr.Error()), "insufficient funds") ||
			(errors.As(estErr, &rpcFail) && rpcFail != nil && rpcFail.Reason == "insufficient funds for gas")
		if isUnderfunded {
			slog.Warn("[cryptopay] forwarder sweep deferred: operator gas balance insufficient during estimateGas",
				"job_id", job.ID, "chain", job.Chain)
			return false, errGasPayerUnderfunded
		}
		// Only apply exponential per-address cooldown on non-transient failures
		// (e.g. execution reverted); transient RPC 429/timeouts still refuse
		// before signing (0 gas burned) without penalizing a healthy address.
		if !rpc.IsTransient(estErr) {
			e.forwarder.recordAddressFailure(job.Chain, job.Address)
		}
		slog.Warn("[cryptopay] forwarder sweep refused before signing: preflight eth_estimateGas failed",
			"job_id", job.ID, "chain", job.Chain, "address", job.Address, "error", rpc.SafeError(estErr))
		return false, estErr
	}

	feeNeeded := new(big.Int).Mul(feeCap, new(big.Int).SetUint64(gasLimit))
	if l1 := opStackL1FeeReserve(job.Chain); l1.Sign() > 0 {
		feeNeeded.Add(feeNeeded, l1)
	}
	if budget := ForwarderEffectiveGasBudget(e.config, job.Chain); budget.Sign() <= 0 || feeNeeded.Cmp(budget) > 0 {
		slog.Warn("[cryptopay] forwarder sweep refused: gas quote exceeds effective forwarder gas budget",
			"job_id", job.ID, "chain", job.Chain)
		return false, errGasQuoteExceedsBudget
	}
	if e.config.NativePriceUSD != nil {
		sweepUSD, hasSweepUSD, usdErr := e.forwarderJobUSDValue(ctx, job)
		if usdErr != nil {
			return false, errForwarderGasUnprofitable
		}
		if hasSweepUSD {
			expectedFee := forwarderExpectedFeeWei(job.Chain, quote, gasLimit)
			if profErr := e.checkForwarderGasProfitability(ctx, job.Chain, expectedFee, sweepUSD); profErr != nil {
				return false, profErr
			}
		}
	}

	confirmed, err := pool.ConfirmedNonce(ctx, opAddr.Hex())
	if err != nil {
		return false, atStep(StepNonce, err)
	}
	if err := e.hydrateForwarderInFlightLocked(ctx, job.Chain, opAddr, confirmed); err != nil {
		return false, atStep(StepPersist, err)
	}
	inFlightCount, reservedFees := e.forwarder.pruneAndCountInFlightLocked(job.Chain, confirmed)
	if inFlightCount >= e.forwarder.maxInFlight() {
		slog.Info("[cryptopay] forwarder sweep deferred: operator in-flight tx limit reached",
			"job_id", job.ID, "chain", job.Chain, "in_flight", inFlightCount, "max", e.forwarder.maxInFlight())
		return false, errGasPayerPending
	}

	// Check operator EOA native gas balance against reserved in-flight fees +
	// this tx's worst-case fee so concurrent workers never over-commit balance.
	opBal, err := pool.Balance(ctx, opAddr.Hex())
	if err != nil {
		return false, atStep(StepBalanceRead, err)
	}
	totalNeeded := new(big.Int).Add(reservedFees, feeNeeded)
	if opBal.Cmp(totalNeeded) < 0 {
		slog.Warn("[cryptopay] forwarder operator cannot cover sweep gas with in-flight reservations",
			"job_id", job.ID, "chain", job.Chain,
			"shortfall_wei", new(big.Int).Sub(totalNeeded, opBal).String())
		return false, errGasPayerUnderfunded
	}

	nonce, err := e.nextForwarderOperatorNonceLocked(ctx, pool, job.Chain, opAddr)
	if err != nil {
		return false, atStep(StepNonce, err)
	}
	if confirmed > nonce {
		nonce = confirmed
	}
	raw, txHash, err := e.forwarder.Signer.SignHubCall(forwarder.HubCallRequest{
		ChainID:   ChainIDs[job.Chain],
		To:        meta.Hub,
		Value:     nil,
		Data:      calldata,
		Nonce:     nonce,
		GasLimit:  gasLimit,
		GasTipCap: tipCap,
		GasFeeCap: feeCap,
	})
	if err != nil {
		return false, atStep(StepSign, err)
	}
	verifiedHash, err := validateForwarderSigned(raw, job.Chain, opAddr, meta.Hub, calldata, nonce, gasLimit, tipCap, feeCap)
	if err != nil || !strings.EqualFold(verifiedHash, txHash.Hex()) {
		if err == nil {
			err = fmt.Errorf("forwarder signed tx hash mismatch")
		}
		return false, atStep(StepSign, err)
	}

	// Persist signed bytes BEFORE broadcast (durable state machine invariant).
	prevStatus := job.Status
	job.GasPayer = opAddr.Hex()
	job.SweepNonce = strconv.FormatUint(nonce, 10)
	job.SweepRaw = raw
	job.SweepHash = verifiedHash
	job.Status = "sweep_pending"
	job.Error = ""
	job.preFundGas = false
	if err := e.saveJob(ctx, job); err != nil {
		return false, atStep(StepPersist, err)
	}

	// Broadcast under chain operator mutex BEFORE advancing the in-memory nonce
	// watermark: a definite pre-broadcast RPC rejection rolls back cleanly so
	// nonce N+1 is never jammed behind an unbroadcast nonce N.
	returned, sendErr := pool.SendRawTransaction(ctx, raw)
	if rpc.IsAlreadyKnown(sendErr) {
		returned, sendErr = verifiedHash, nil
	}
	if sendErr != nil {
		if rpc.IsRejectedKnown(sendErr) {
			rollbackStatus := prevStatus
			if rollbackStatus == "" || rollbackStatus == "sweep_pending" {
				rollbackStatus = "planned"
			}
			job.Status = rollbackStatus
			job.GasPayer = ""
			job.SweepNonce = ""
			job.SweepRaw = ""
			job.SweepHash = ""
			job.Error = rpc.SafeError(sendErr)
			if rbErr := e.saveJob(ctx, job); rbErr != nil {
				// Rollback could not be persisted; restore in-memory fields to
				// match the durable DB row and conservatively reserve the nonce.
				job.Status = "sweep_pending"
				job.GasPayer = opAddr.Hex()
				job.SweepNonce = strconv.FormatUint(nonce, 10)
				job.SweepRaw = raw
				job.SweepHash = verifiedHash
				job.Error = ""
				e.forwarder.recordNonceLocked(job.Chain, nonce)
				e.forwarder.reserveInFlightLocked(job.Chain, nonce, feeNeeded)
				return false, atStep(StepPersist, rbErr)
			}
			slog.Warn("[cryptopay] forwarder sweep pre-broadcast rejected; rolled back nonce cleanly",
				"job_id", job.ID, "chain", job.Chain, "nonce", nonce, "error", rpc.SafeError(sendErr))
			if strings.Contains(strings.ToLower(sendErr.Error()), "insufficient funds") {
				return false, errGasPayerUnderfunded
			}
			return false, atStep(StepBroadcast, sendErr)
		}
		// Ambiguous/transient transport error: the node may have received the
		// tx, so retain durable bytes and advance the watermark + reservation.
		e.forwarder.recordNonceLocked(job.Chain, nonce)
		e.forwarder.reserveInFlightLocked(job.Chain, nonce, feeNeeded)
		e.forwarder.recordDailyBroadcast(job.Chain)
		slog.Warn("[cryptopay] forwarder sweep initial broadcast deferred",
			"job_id", job.ID, "chain", job.Chain, "error", rpc.SafeError(sendErr))
		return false, nil
	}
	e.forwarder.recordNonceLocked(job.Chain, nonce)
	e.forwarder.reserveInFlightLocked(job.Chain, nonce, feeNeeded)
	e.forwarder.recordDailyBroadcast(job.Chain)
	if !strings.EqualFold(returned, verifiedHash) {
		slog.Warn("[cryptopay] forwarder sweep broadcast returned unexpected hash",
			"job_id", job.ID, "chain", job.Chain)
		return false, nil
	}
	return true, nil
}

func validateForwarderSigned(
	raw, chain string,
	operator, hub common.Address,
	expectedData []byte,
	nonce, gasLimit uint64,
	expectedTipCap, expectedFeeCap *big.Int,
) (string, error) {
	encoded, err := hex.DecodeString(strings.TrimPrefix(raw, "0x"))
	if err != nil {
		return "", fmt.Errorf("invalid forwarder signed tx encoding: %w", err)
	}
	var tx types.Transaction
	if err := tx.UnmarshalBinary(encoded); err != nil {
		return "", fmt.Errorf("invalid forwarder signed tx: %w", err)
	}
	chainID := ChainIDs[chain]
	if chainID <= 0 || tx.ChainId().Cmp(big.NewInt(chainID)) != 0 ||
		tx.Nonce() != nonce || tx.To() == nil || *tx.To() != hub ||
		tx.Value().Sign() != 0 || !bytes.Equal(tx.Data(), expectedData) ||
		tx.Type() != types.DynamicFeeTxType {
		return "", fmt.Errorf("forwarder signed tx does not match hub/nonce/calldata/zero-value")
	}
	if gasLimit > 0 && tx.Gas() != gasLimit {
		return "", fmt.Errorf("forwarder signed tx gas limit mismatch")
	}
	if gasLimit == 0 && (tx.Gas() < minForwarderVerifyGasLimit || tx.Gas() > forwarderMaxGasLimit) {
		return "", fmt.Errorf("forwarder signed tx gas limit out of range")
	}
	sender, err := types.Sender(types.LatestSignerForChainID(big.NewInt(chainID)), &tx)
	if err != nil || sender != operator {
		return "", fmt.Errorf("forwarder signed tx sender does not match operator")
	}
	if tx.GasTipCap().Sign() <= 0 || tx.GasFeeCap().Sign() <= 0 || tx.GasTipCap().Cmp(tx.GasFeeCap()) > 0 {
		return "", fmt.Errorf("forwarder signed tx fee does not match quote")
	}
	if expectedTipCap != nil && tx.GasTipCap().Cmp(expectedTipCap) != 0 {
		return "", fmt.Errorf("forwarder signed tx fee does not match quote")
	}
	if expectedFeeCap != nil && tx.GasFeeCap().Cmp(expectedFeeCap) != 0 {
		return "", fmt.Errorf("forwarder signed tx fee does not match quote")
	}
	return tx.Hash().Hex(), nil
}

func tipCapOf(raw string) (*big.Int, bool) {
	encoded, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(raw), "0x"))
	if err != nil || len(encoded) == 0 {
		return nil, false
	}
	var tx types.Transaction
	if err := tx.UnmarshalBinary(encoded); err != nil {
		return nil, false
	}
	tip := tx.GasTipCap()
	if tip == nil || tip.Sign() <= 0 {
		return nil, false
	}
	return tip, true
}

const minForwarderVerifyGasLimit = 21_000

func (e *Executor) settleForwarder(
	ctx context.Context,
	pool *rpc.Pool,
	j *sweepJob,
	meta *ForwarderMeta,
	required uint64,
	justBroadcast bool,
) (SweepEntry, error) {
	calldata, err := e.forwarderCalldataForJob(j, meta)
	if err != nil {
		j.Status = "manual_review"
		return e.jobError(ctx, j, atStep(StepValidate, err))
	}
	nonce, err := strconv.ParseUint(j.SweepNonce, 10, 64)
	if err == nil {
		var actual string
		actual, err = validateForwarderSigned(j.SweepRaw, j.Chain, e.forwarder.Signer.Address(), meta.Hub, calldata, nonce, 0, nil, nil)
		if err == nil && !strings.EqualFold(j.SweepHash, actual) {
			err = fmt.Errorf("persisted forwarder tx hash does not match signed bytes")
		}
	}
	if err != nil {
		j.Status = "manual_review"
		return e.jobError(ctx, j, atStep(StepValidate, err))
	}

	step := StepReceipt
	state, err := e.checkReceipt(ctx, pool, j.Chain, j.SweepHash, required)
	if err == nil && state == receiptAbsent && !justBroadcast {
		step = StepBroadcast
		// Direct broadcast without Share B / wallet.GuardSweepBroadcast.
		returned, sendErr := pool.SendRawTransaction(ctx, j.SweepRaw)
		if rpc.IsAlreadyKnown(sendErr) {
			returned, sendErr = j.SweepHash, nil
		}
		err = sendErr
		if err == nil && !strings.EqualFold(returned, j.SweepHash) {
			err = fmt.Errorf("broadcast returned a different transaction hash; outcome unknown")
		}
		if err == nil {
			step = StepReceipt
			state, err = e.checkReceipt(ctx, pool, j.Chain, j.SweepHash, required)
		}
	}
	if err == nil {
		state, err = e.waitForReceipt(ctx, pool, j.Chain, j.SweepHash, required, state)
	}
	if err != nil {
		err = atStep(step, err)
		j.Error = rpc.SafeError(err)
		return pendingError(j, joinErrors(err, e.saveJob(ctx, j)))
	}
	if state == receiptReverted {
		e.forwarder.releaseInFlight(j.Chain, nonce)
		e.forwarder.recordAddressFailure(j.Chain, j.Address)
		j.Status = "manual_review"
		j.Error = "confirmed transaction reverted; automatic replacement/funding refused"
		if saveErr := e.saveJob(ctx, j); saveErr != nil {
			return pendingError(j, saveErr)
		}
		return j.outcome(), nil
	}
	if state != receiptConfirmed {
		j.Error = reasonAwaitingReceipt
		if saveErr := e.saveJob(ctx, j); saveErr != nil {
			return pendingError(j, saveErr)
		}
		return j.outcome(), nil
	}

	e.forwarder.releaseInFlight(j.Chain, nonce)

	// MANDATORY RECEIPT LOG VERIFICATION BEFORE MARKING SWEPT:
	// KedayaDepositHub returns 0 without reverting when child balance is 0, so
	// status=0x1 alone is NOT sufficient proof that funds reached treasury.
	sweptAmt, incidentalNativeAmt, boundary, okLogs, logReason, logErr := e.verifyForwarderReceiptLogsWithIncidental(ctx, pool, j, meta)
	if logErr != nil {
		err = atStep(StepReceipt, logErr)
		j.Error = rpc.SafeError(err)
		return pendingError(j, joinErrors(err, e.saveJob(ctx, j)))
	}
	if !okLogs {
		j.Status = "manual_review"
		j.Error = logReason
		if saveErr := e.saveJob(ctx, j); saveErr != nil {
			return pendingError(j, saveErr)
		}
		return j.outcome(), nil
	}

	// Mode 3 v3 (EIP-6780 ephemeral receiver) executes selfdestruct(treasury)
	// inside sweepERC20, atomically sweeping any residual native coin balance
	// alongside the ERC-20 transfer. Record the verified incidental native sweep
	// idempotently BEFORE marking the ERC-20 row swept so crashes never leave
	// phantom unswept native balance.
	if incidentalNativeAmt != nil && incidentalNativeAmt.Sign() > 0 {
		if _, incErr := e.recordIncidentalForwarderNativeSweep(ctx, j, incidentalNativeAmt, boundary); incErr != nil {
			return pendingError(j, incErr)
		}
	}

	applyForwarderSweptAmount(j, sweptAmt)
	e.forwarder.clearAddressFailure(j.Chain, j.Address)
	j.Status = "swept"
	j.Error = ""
	j.preFundGas = false
	if err := e.saveJob(ctx, j); err != nil {
		return pendingError(j, err)
	}
	return j.outcome(), nil
}

// refreshUnderpricedForwarderSweep replaces an unmined, underpriced operator
// sweep transaction at the same nonce, bounded by configuredGasBudget and the
// operator's gas balance. Persists replacement bytes before rebroadcast.
func (e *Executor) refreshUnderpricedForwarderSweep(
	ctx context.Context,
	pool *rpc.Pool,
	j *sweepJob,
	meta *ForwarderMeta,
	opAddr common.Address,
) error {
	if j.SweepRaw == "" || j.SweepHash == "" || j.SweepNonce == "" || e.forwarder == nil || e.forwarder.Signer == nil {
		return nil
	}
	nonce, err := strconv.ParseUint(j.SweepNonce, 10, 64)
	if err != nil {
		return nil
	}
	if state, err := checkReceipt(ctx, pool, j.Chain, j.SweepHash, 1); err != nil || state != receiptAbsent {
		return nil
	}
	unlock := e.forwarder.lockChain(j.Chain)
	defer unlock()
	confirmed, err := pool.ConfirmedNonce(ctx, opAddr.Hex())
	if err != nil || confirmed > nonce {
		return nil
	}
	if err := e.hydrateForwarderInFlightLocked(ctx, j.Chain, opAddr, confirmed); err != nil {
		return err
	}
	e.forwarder.pruneAndCountInFlightLocked(j.Chain, confirmed)
	e.forwarder.recordNonceLocked(j.Chain, nonce)
	if existingFee := signedForwarderMaxFee(j.Chain, j.SweepRaw, ForwarderEffectiveGasBudget(e.config, j.Chain)); existingFee != nil && existingFee.Sign() > 0 {
		e.forwarder.reserveInFlightLocked(j.Chain, nonce, existingFee)
	}
	quote, err := pool.EIP1559FeeQuote(ctx)
	if err != nil {
		return nil
	}
	oldCap, ok := feeCapOf(j.SweepRaw)
	if !ok {
		return nil
	}
	oldTip, hasTip := tipCapOf(j.SweepRaw)
	if !hasTip {
		oldTip = oldCap
	}
	forceBump := isFeeRejectionError(j.Error)
	if !forceBump && oldCap.Cmp(quote.FeeCap) >= 0 && oldTip.Cmp(quote.TipCap) >= 0 {
		return nil
	}
	floor := rpc.GasPriceFloor(uint64(ChainIDs[j.Chain]))
	var tipCap, feeCap *big.Int
	if quote.BaseFee != nil && quote.BaseFee.Sign() > 0 {
		tipCap = replacementPrice(oldTip, quote.TipCap)
		feeCap = replacementPrice(oldCap, quote.FeeCap)
		minFeeForBase := new(big.Int).Add(new(big.Int).Mul(quote.BaseFee, big.NewInt(2)), tipCap)
		if feeCap.Cmp(minFeeForBase) < 0 {
			feeCap = minFeeForBase
		}
		if feeCap.Cmp(floor) < 0 {
			feeCap = new(big.Int).Set(floor)
		}
		if feeCap.Cmp(tipCap) < 0 {
			feeCap = new(big.Int).Set(tipCap)
		}
	} else {
		feeCap = replacementPrice(oldCap, quote.FeeCap)
		if feeCap.Cmp(floor) < 0 {
			feeCap = new(big.Int).Set(floor)
		}
		tipCap = new(big.Int).Set(feeCap)
	}
	gasLimit := signedGasLimit(j.SweepRaw)
	if gasLimit == 0 {
		gasLimit = forwarderDefaultGasLimit
	}
	feeNeeded := new(big.Int).Mul(feeCap, new(big.Int).SetUint64(gasLimit))
	if l1 := opStackL1FeeReserve(j.Chain); l1.Sign() > 0 {
		feeNeeded.Add(feeNeeded, l1)
	}
	if budget := ForwarderEffectiveGasBudget(e.config, j.Chain); budget.Sign() <= 0 || feeNeeded.Cmp(budget) > 0 {
		slog.Warn("[cryptopay] underpriced forwarder sweep not replaced: replacement fee exceeds effective forwarder gas budget",
			"job_id", j.ID, "chain", j.Chain)
		if forceBump {
			return errGasQuoteExceedsBudget
		}
		return nil
	}
	replacementQuote := rpc.EIP1559FeeQuote{
		BaseFee: quote.BaseFee,
		TipCap:  tipCap,
		FeeCap:  feeCap,
	}
	if sweepUSD, hasSweepUSD, usdErr := e.forwarderJobUSDValue(ctx, j); usdErr != nil || (hasSweepUSD && e.checkForwarderGasProfitability(ctx, j.Chain, forwarderExpectedFeeWei(j.Chain, replacementQuote, gasLimit), sweepUSD) != nil) {
		if forceBump {
			return errForwarderGasUnprofitable
		}
		return nil
	}
	if e.forwarder.dailyCapReached(j.Chain) {
		if forceBump {
			return errForwarderDailyCapReached
		}
		return nil
	}
	opBal, err := pool.Balance(ctx, opAddr.Hex())
	if err != nil {
		return nil
	}
	totalNeeded := new(big.Int).Add(feeNeeded, e.forwarder.otherReservedFees(j.Chain, nonce))
	if opBal.Cmp(totalNeeded) < 0 {
		if forceBump {
			return errGasPayerUnderfunded
		}
		return nil
	}
	calldata, err := e.forwarderCalldataForJob(j, meta)
	if err != nil {
		return err
	}
	raw, txHash, err := e.forwarder.Signer.SignHubCall(forwarder.HubCallRequest{
		ChainID:   ChainIDs[j.Chain],
		To:        meta.Hub,
		Value:     nil,
		Data:      calldata,
		Nonce:     nonce,
		GasLimit:  gasLimit,
		GasTipCap: tipCap,
		GasFeeCap: feeCap,
	})
	if err != nil {
		return err
	}
	verifiedHash, err := validateForwarderSigned(raw, j.Chain, opAddr, meta.Hub, calldata, nonce, gasLimit, tipCap, feeCap)
	if err != nil || !strings.EqualFold(verifiedHash, txHash.Hex()) {
		if err == nil {
			err = fmt.Errorf("forwarder replacement tx hash mismatch")
		}
		return err
	}
	oldRaw, oldHash, oldErr := j.SweepRaw, j.SweepHash, j.Error
	j.GasPayer = opAddr.Hex()
	j.SweepRaw, j.SweepHash, j.Error = raw, verifiedHash, ""
	if err := e.saveJob(ctx, j); err != nil {
		j.SweepRaw, j.SweepHash, j.Error = oldRaw, oldHash, oldErr
		return err
	}
	e.forwarder.recordNonceLocked(j.Chain, nonce)
	e.forwarder.reserveInFlightLocked(j.Chain, nonce, feeNeeded)
	e.forwarder.recordDailyBroadcast(j.Chain)
	if _, sendErr := pool.SendRawTransaction(ctx, raw); sendErr != nil && !rpc.IsAlreadyKnown(sendErr) {
		slog.Warn("[cryptopay] forwarder replacement rebroadcast deferred",
			"job_id", j.ID, "chain", j.Chain, "error", rpc.SafeError(sendErr))
	}
	return nil
}

// applyForwarderSweptAmount records the actual full amount swept by
// KedayaDepositHub when additional deposits arrived between signing and mining.
func applyForwarderSweptAmount(j *sweepJob, sweptAmt *big.Int) {
	if j == nil || sweptAmt == nil || sweptAmt.Sign() <= 0 {
		return
	}
	if j.RawAmount == nil || sweptAmt.Cmp(j.RawAmount) > 0 {
		j.RawAmount = new(big.Int).Set(sweptAmt)
		j.AmountDecimal = toDecimal(j.RawAmount, j.Decimals)
	}
}

// forwarderSweepBoundary records the canonical on-chain execution boundary
// of a Mode 3 forwarder sweep transaction so incidental native accounting
// strictly caps against deposits received at or before this transaction
// (excluding later blocks and later transactions in the same block).
type forwarderSweepBoundary struct {
	BlockNumber   uint64
	PriorTxHashes []string
}

// verifyForwarderReceiptLogsWithIncidental verifies the primary sweep transfer
// on the canonical receipt and, for Mode 3 v3 ERC-20 sweeps that atomically
// selfdestruct(treasury), also extracts any verified incidental native sweep
// emitted via DepositSweptNative(salt, child, treasury, amount) on the same tx
// together with its canonical block/transaction execution boundary.
func (e *Executor) verifyForwarderReceiptLogsWithIncidental(
	ctx context.Context,
	pool *rpc.Pool,
	job *sweepJob,
	meta *ForwarderMeta,
) (*big.Int, *big.Int, forwarderSweepBoundary, bool, string, error) {
	result, err := pool.Call(ctx, "eth_getTransactionReceipt", []any{job.SweepHash})
	if err != nil {
		return nil, nil, forwarderSweepBoundary{}, false, "", err
	}
	if len(result) == 0 || string(result) == "null" {
		return nil, nil, forwarderSweepBoundary{}, false, "", fmt.Errorf("confirmed forwarder sweep receipt disappeared")
	}
	var receipt struct {
		Hash        string                 `json:"transactionHash"`
		Status      string                 `json:"status"`
		BlockNumber string                 `json:"blockNumber"`
		BlockHash   string                 `json:"blockHash"`
		Logs        []forwarder.ReceiptLog `json:"logs"`
	}
	if err := json.Unmarshal(result, &receipt); err != nil {
		return nil, nil, forwarderSweepBoundary{}, false, "", err
	}
	if !strings.EqualFold(receipt.Hash, job.SweepHash) || len(receipt.BlockHash) != 66 || receipt.Status != "0x1" {
		return nil, nil, forwarderSweepBoundary{}, false, "confirmed forwarder sweep receipt failed status/hash check", nil
	}
	blockNum, blockErr := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(receipt.BlockNumber)), "0x"), 16, 64)
	if blockErr != nil || blockNum == 0 {
		return nil, nil, forwarderSweepBoundary{}, false, "confirmed forwarder sweep receipt has invalid block number", nil
	}
	canonical, err := pool.Call(ctx, "eth_getBlockByNumber", []any{receipt.BlockNumber, false})
	if err != nil {
		return nil, nil, forwarderSweepBoundary{}, false, "", err
	}
	var header struct {
		Hash         string   `json:"hash"`
		Transactions []string `json:"transactions"`
	}
	if err := json.Unmarshal(canonical, &header); err != nil {
		return nil, nil, forwarderSweepBoundary{}, false, "", err
	}
	if !strings.EqualFold(header.Hash, receipt.BlockHash) {
		return nil, nil, forwarderSweepBoundary{}, false, "", errNotCanonical
	}
	boundary := forwarderSweepBoundary{BlockNumber: blockNum}
	if len(header.Transactions) > 0 {
		prior := make([]string, 0, len(header.Transactions))
		foundSelf := false
		for _, txHash := range header.Transactions {
			if strings.EqualFold(txHash, receipt.Hash) {
				foundSelf = true
				break
			}
			if trimmed := strings.ToLower(strings.TrimSpace(txHash)); trimmed != "" {
				prior = append(prior, trimmed)
			}
		}
		if foundSelf {
			boundary.PriorTxHashes = prior
		}
	}
	isNative := e.isNativeSweep(job.Chain, job.Token)
	amt, ok, reason, verifyErr := e.verifyForwarderParsedLogs(isNative, receipt.Logs, job, meta)
	if !ok || verifyErr != nil {
		return amt, nil, boundary, ok, reason, verifyErr
	}
	var incidentalNative *big.Int
	if !isNative {
		child := common.HexToAddress(job.Address)
		treasury := common.HexToAddress(job.Destination)
		if nativeAmt, hasNative := forwarder.VerifyNativeSweepLogs(receipt.Logs, meta.Hub, child, treasury, meta.Salt, big.NewInt(1)); hasNative && nativeAmt != nil && nativeAmt.Sign() > 0 {
			incidentalNative = nativeAmt
		}
	}
	return amt, incidentalNative, boundary, true, "", nil
}

// recordIncidentalForwarderNativeSweep idempotently persists (or upgrades when
// late-scanned deposits catch up) a verified native sweep carried inside a
// Mode 3 v3 ERC-20 sweep transaction (`selfdestruct(treasury)`).
//
// Accounting invariants (zero DDL):
//  1. Deposits after the sweep transaction's canonical boundary (higher block or
//     same block after `sweep_tx_hash`) are strictly excluded from the cap so a
//     delayed settlement never masks newer deposits still sitting on-chain.
//  2. Uncredited dust / ignored native transfers are excluded because the cap
//     only sums tracked `deposit_transactions` (`status IN ('credited','pending')`).
//  3. When a native deposit at or before `boundary` is scanned AFTER the ERC-20
//     row settles (starting from 0 or a partial balance), re-invoking this method
//     via `reconcileLateIncidentalNativeSweeps` or `Reconcile` inserts or upgrades
//     the sibling native `swept` row up to `min(nativeAmt, cap)`.
func (e *Executor) recordIncidentalForwarderNativeSweep(
	ctx context.Context,
	erc20Job *sweepJob,
	nativeAmt *big.Int,
	boundary forwarderSweepBoundary,
) (bool, error) {
	if e == nil || e.queries() == nil || erc20Job == nil || nativeAmt == nil || nativeAmt.Sign() <= 0 {
		return false, nil
	}
	if e.isNativeSweep(erc20Job.Chain, erc20Job.Token) {
		return false, nil
	}
	if !e.isNativeSweep(erc20Job.Chain, NativeToken) {
		slog.Info("[cryptopay] mode3 v3 incidental native swept to treasury (native token not tracked on chain)",
			"chain", erc20Job.Chain, "address", erc20Job.Address,
			"sweep_tx_hash", erc20Job.SweepHash, "raw_amount", nativeAmt.String())
		return false, nil
	}
	if erc20Job.SweepRaw == "" || erc20Job.SweepHash == "" || erc20Job.SweepNonce == "" {
		return false, nil
	}
	decimals := 18
	if spec, ok := e.tokens[tokenSpecKey(erc20Job.Chain, NativeToken)]; ok && spec.Decimals > 0 && spec.Decimals <= 18 {
		decimals = spec.Decimals
	}
	priorCSV := ","
	if len(boundary.PriorTxHashes) > 0 {
		priorCSV = "," + strings.Join(boundary.PriorTxHashes, ",") + ","
	}
	var trackedStr, existingStr, totalUnsweptStr string
	if err := e.queries().QueryRowContext(ctx, `SELECT
		GREATEST(
			LEAST(
				COALESCE((SELECT SUM(d.amount) FROM deposit_transactions d
				           WHERE d.chain = $1
				             AND lower(d.to_address) = lower($2)
				             AND lower(d.token) = $3
				             AND d.status IN ('credited', 'pending')
				             AND ($4 <= 0
				                  OR d.block_number < $4
				                  OR (d.block_number = $4
				                      AND $5 <> ','
				                      AND strpos($5, ',' || lower(d.tx_hash) || ',') > 0))), 0)
				- COALESCE((SELECT SUM(s.amount) FROM sweep_records s
				             WHERE s.chain = $1
				               AND lower(s.from_address) = lower($2)
				               AND lower(s.token) = $3
				               AND s.status = 'swept'
				               AND s.amount > 0
				               AND lower(s.sweep_tx_hash) <> lower($6)
				               AND ($7 <= 0
				                    OR COALESCE((SELECT MIN(e.id) FROM sweep_records e
				                                  WHERE e.chain = s.chain
				                                    AND lower(e.from_address) = lower(s.from_address)
				                                    AND e.sweep_tx_hash <> ''
				                                    AND lower(e.sweep_tx_hash) = lower(s.sweep_tx_hash)), s.id) < $7)), 0),
				COALESCE((SELECT SUM(d.amount) FROM deposit_transactions d
				           WHERE d.chain = $1
				             AND lower(d.to_address) = lower($2)
				             AND lower(d.token) = $3
				             AND d.status IN ('credited', 'pending')), 0)
				- COALESCE((SELECT SUM(s.amount) FROM sweep_records s
				             WHERE s.chain = $1
				               AND lower(s.from_address) = lower($2)
				               AND lower(s.token) = $3
				               AND s.status = 'swept'
				               AND s.amount > 0
				               AND lower(s.sweep_tx_hash) <> lower($6)), 0)
			),
			0
		)::text,
		COALESCE((SELECT SUM(s.amount) FROM sweep_records s
		           WHERE s.chain = $1
		             AND lower(s.from_address) = lower($2)
		             AND lower(s.token) = $3
		             AND s.status = 'swept'
		             AND s.amount > 0
		             AND lower(s.sweep_tx_hash) = lower($6)), 0)::text,
		GREATEST(
			COALESCE((SELECT SUM(d.amount) FROM deposit_transactions d
			           WHERE d.chain = $1
			             AND lower(d.to_address) = lower($2)
			             AND lower(d.token) = $3
			             AND d.status IN ('credited', 'pending')), 0)
			- COALESCE((SELECT SUM(s.amount) FROM sweep_records s
			             WHERE s.chain = $1
			               AND lower(s.from_address) = lower($2)
			               AND lower(s.token) = $3
			               AND s.status = 'swept'
			               AND s.amount > 0
			               AND lower(s.sweep_tx_hash) <> lower($6)), 0),
			0
		)::text`,
		erc20Job.Chain, erc20Job.Address, NativeToken,
		int64(boundary.BlockNumber), priorCSV, erc20Job.SweepHash, erc20Job.ID,
	).Scan(&trackedStr, &existingStr, &totalUnsweptStr); err != nil {
		return false, &persistenceError{err}
	}
	trackedRaw, parseErr := parseDecimalUnitsToRaw(trackedStr, decimals)
	if parseErr != nil {
		return false, &persistenceError{parseErr}
	}
	existingRaw, parseErr := parseDecimalUnitsToRaw(existingStr, decimals)
	if parseErr != nil {
		return false, &persistenceError{parseErr}
	}
	totalUnsweptRaw, parseErr := parseDecimalUnitsToRaw(totalUnsweptStr, decimals)
	if parseErr != nil {
		return false, &persistenceError{parseErr}
	}
	recordAmt := nativeAmt
	if trackedRaw.Cmp(recordAmt) < 0 {
		recordAmt = trackedRaw
	}
	if recordAmt.Sign() <= 0 || recordAmt.Cmp(existingRaw) <= 0 {
		if existingRaw.Sign() == 0 {
			e.markIncidentalNativeSettled(erc20Job.Chain, erc20Job.Address)
			slog.Info("[cryptopay] mode3 v3 incidental native swept to treasury (no tracked credited/pending native balance at sweep boundary)",
				"chain", erc20Job.Chain, "address", erc20Job.Address,
				"sweep_tx_hash", erc20Job.SweepHash, "block_number", boundary.BlockNumber,
				"onchain_raw_amount", nativeAmt.String())
		}
		return false, nil
	}
	confirmations := erc20Job.Confirmations
	if confirmations == 0 {
		confirmations = e.config.Confirmations[erc20Job.Chain]
	}
	if confirmations == 0 {
		confirmations = 1
	}
	amtStr := amountString(recordAmt, decimals)
	rawStr := recordAmt.String()
	confStr := strconv.FormatUint(confirmations, 10)

	// If a partial native swept row already exists for this exact sweep_tx_hash
	// (e.g., native scanner caught up with additional deposits at/before boundary),
	// upgrade its recorded amount in place rather than inserting a duplicate row.
	if existingRaw.Sign() > 0 {
		res, err := e.queries().ExecContext(ctx, `UPDATE sweep_records
			   SET amount = $1,
			       raw_amount = $2,
			       revision = revision + 1,
			       updated_at = NOW()
			 WHERE chain = $3
			   AND lower(from_address) = lower($4)
			   AND lower(token) = $5
			   AND status = 'swept'
			   AND lower(sweep_tx_hash) = lower($6)
			   AND amount < $1::numeric`,
			amtStr, rawStr, erc20Job.Chain, erc20Job.Address, NativeToken, erc20Job.SweepHash)
		if err != nil {
			return false, &persistenceError{err}
		}
		n, raErr := res.RowsAffected()
		if raErr == nil && n > 0 {
			e.markIncidentalNativeSettled(erc20Job.Chain, erc20Job.Address)
			slog.Info("[cryptopay] upgraded partial mode3 v3 incidental native sweep after late deposit scan",
				"chain", erc20Job.Chain, "address", erc20Job.Address,
				"sweep_tx_hash", erc20Job.SweepHash, "previous_raw", existingRaw.String(), "amount", amtStr)
			return true, nil
		}
		return false, nil
	}

	// Settle an existing unsigned planned native row in place ONLY when this
	// incidental sweep accounts for the entire unswept native balance. If a newer
	// post-sweep deposit remains unswept on-chain, preserve the planned row so it
	// can sweep the remaining post-sweep balance and insert a dedicated swept row
	// for this historical tx hash instead.
	if totalUnsweptRaw.Cmp(recordAmt) <= 0 {
		res, err := e.queries().ExecContext(ctx, `UPDATE sweep_records
			   SET to_address = $1,
			       amount = $2,
			       raw_amount = $3,
			       token_decimals = $4,
			       status = 'swept',
			       error = '',
			       confirmations_required = $5,
			       gas_payer = $6,
			       sweep_nonce = $7,
			       sweep_raw_tx = $8,
			       sweep_tx_hash = $9,
			       revision = revision + 1,
			       updated_at = NOW()
			 WHERE chain = $10
			   AND lower(from_address) = lower($11)
			   AND lower(token) = $12
			   AND job_version = 1
			   AND status = 'planned'
			   AND gas_raw_tx = ''
			   AND sweep_raw_tx = ''
			   AND NOT EXISTS (
			       SELECT 1 FROM sweep_records s2
			        WHERE s2.chain = $10
			          AND lower(s2.from_address) = lower($11)
			          AND lower(s2.token) = $12
			          AND s2.status = 'swept'
			          AND lower(s2.sweep_tx_hash) = lower($9)
			   )`,
			erc20Job.Destination, amtStr, rawStr, decimals, confStr,
			erc20Job.GasPayer, erc20Job.SweepNonce, erc20Job.SweepRaw, erc20Job.SweepHash,
			erc20Job.Chain, erc20Job.Address, NativeToken)
		if err != nil {
			return false, &persistenceError{err}
		}
		if n, raErr := res.RowsAffected(); raErr == nil && n > 0 {
			e.markIncidentalNativeSettled(erc20Job.Chain, erc20Job.Address)
			slog.Info("[cryptopay] settled planned native sweep via mode3 v3 incidental selfdestruct",
				"chain", erc20Job.Chain, "address", erc20Job.Address,
				"sweep_tx_hash", erc20Job.SweepHash, "amount", amtStr)
			return true, nil
		}
	}

	// Otherwise insert an idempotent status='swept' native record keyed by sweep_tx_hash.
	res, err := e.queries().ExecContext(ctx, `INSERT INTO sweep_records
		(chain, from_address, to_address, token, amount, raw_amount, token_decimals,
		 derivation_index, status, error, job_version, confirmations_required,
		 gas_payer, sweep_nonce, sweep_raw_tx, sweep_tx_hash)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, 'swept', '', 1, $9, $10, $11, $12, $13
		 WHERE NOT EXISTS (
		     SELECT 1 FROM sweep_records s2
		      WHERE s2.chain = $1
		        AND lower(s2.from_address) = lower($2)
		        AND lower(s2.token) = $4
		        AND s2.status = 'swept'
		        AND lower(s2.sweep_tx_hash) = lower($13)
		 )`,
		erc20Job.Chain, erc20Job.Address, erc20Job.Destination, NativeToken,
		amtStr, rawStr, decimals, int64(erc20Job.DerivationIndex),
		confStr, erc20Job.GasPayer, erc20Job.SweepNonce, erc20Job.SweepRaw, erc20Job.SweepHash)
	if err != nil {
		return false, &persistenceError{err}
	}
	e.markIncidentalNativeSettled(erc20Job.Chain, erc20Job.Address)
	slog.Info("[cryptopay] recorded mode3 v3 incidental native sweep",
		"chain", erc20Job.Chain, "address", erc20Job.Address,
		"sweep_tx_hash", erc20Job.SweepHash, "amount", amtStr)
	n, raErr := res.RowsAffected()
	return raErr == nil && n > 0, nil
}

// reconcileLateIncidentalNativeSweeps inspects confirmed Mode 3 non-native swept
// records on the same (chain, address) when a planned native sweep sees live
// on-chain balance below its planned amount. If an earlier Mode 3 v3 ERC-20
// sweep co-swept native funds before the native deposit scanner inserted those
// rows (zero or partial scan at settle time), this durably reconciles them from
// the canonical on-chain receipt without counting ignored dust or post-sweep deposits.
func (e *Executor) reconcileLateIncidentalNativeSweeps(
	ctx context.Context,
	pool *rpc.Pool,
	nativeJob *sweepJob,
) (bool, error) {
	if e == nil || e.queries() == nil || nativeJob == nil || !e.isNativeSweep(nativeJob.Chain, nativeJob.Token) || isSolanaChain(nativeJob.Chain) {
		return false, nil
	}
	rows, err := e.queries().QueryContext(ctx, `SELECT `+jobColumns+`
		  FROM sweep_records
		 WHERE chain = $1
		   AND lower(from_address) = lower($2)
		   AND lower(token) <> $3
		   AND job_version = 1
		   AND status = 'swept'
		   AND sweep_tx_hash <> ''
		   AND gas_raw_tx = ''
		 ORDER BY id ASC
		 LIMIT 20`,
		nativeJob.Chain, nativeJob.Address, NativeToken)
	if err != nil {
		return false, &persistenceError{err}
	}
	var candidates []*sweepJob
	for rows.Next() {
		j := &sweepJob{}
		var raw string
		if scanErr := rows.Scan(&j.ID, &j.Chain, &j.Address, &j.Destination, &j.Token, &raw,
			&j.Decimals, &j.DerivationIndex, &j.Status, &j.Error, &j.Version, &j.Revision,
			&j.Confirmations, &j.GasPayer, &j.GasAmount, &j.GasNonce, &j.GasRaw,
			&j.GasHash, &j.GasConfirmed, &j.SweepNonce, &j.SweepRaw, &j.SweepHash); scanErr != nil {
			_ = rows.Close()
			return false, &persistenceError{scanErr}
		}
		if amt, ok := new(big.Int).SetString(raw, 10); ok && amt.Sign() > 0 {
			j.RawAmount = amt
			candidates = append(candidates, j)
		}
	}
	if rowErr := rows.Err(); rowErr != nil {
		_ = rows.Close()
		return false, &persistenceError{rowErr}
	}
	_ = rows.Close()

	reconciled := false
	for _, erc20Row := range candidates {
		meta, isForwarder, metaErr := e.resolveForwarderMetaForVerify(ctx, erc20Row.Chain, erc20Row.DerivationIndex, erc20Row.Address, true, erc20Row.AddressKind)
		if metaErr != nil {
			return reconciled, metaErr
		}
		if !isForwarder {
			continue
		}
		_, incidentalNativeAmt, boundary, okLogs, _, logErr := e.verifyForwarderReceiptLogsWithIncidental(ctx, pool, erc20Row, meta)
		if logErr != nil {
			return reconciled, logErr
		}
		if !okLogs || incidentalNativeAmt == nil || incidentalNativeAmt.Sign() <= 0 {
			continue
		}
		didRecord, incErr := e.recordIncidentalForwarderNativeSweep(ctx, erc20Row, incidentalNativeAmt, boundary)
		if incErr != nil {
			return reconciled, incErr
		}
		if didRecord {
			reconciled = true
		}
	}
	return reconciled, nil
}

// parseDecimalUnitsToRaw parses a non-negative base-10 decimal string (from PG NUMERIC)
// into exact base units without float64 precision loss, truncating beyond decimals.
func parseDecimalUnitsToRaw(s string, decimals int) (*big.Int, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || trimmed == "0" {
		return new(big.Int), nil
	}
	if strings.HasPrefix(trimmed, "-") {
		return new(big.Int), nil
	}
	parts := strings.SplitN(trimmed, ".", 2)
	whole := parts[0]
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
	}
	if len(frac) > decimals {
		frac = frac[:decimals]
	}
	if len(frac) < decimals {
		frac += strings.Repeat("0", decimals-len(frac))
	}
	combined := strings.TrimLeft(whole+frac, "0")
	if combined == "" {
		return new(big.Int), nil
	}
	val, ok := new(big.Int).SetString(combined, 10)
	if !ok || val.Sign() < 0 {
		return nil, fmt.Errorf("invalid tracked native balance %q", s)
	}
	return val, nil
}

// signedForwarderMaxFee computes the worst-case native fee wei (feeCap * gasLimit + L1 reserve)
// encoded in a persisted signed forwarder transaction, falling back conservatively when unreadable.
func signedForwarderMaxFee(chain, raw string, fallback *big.Int) *big.Int {
	encoded, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(raw), "0x"))
	if err == nil && len(encoded) > 0 {
		var tx types.Transaction
		if err := tx.UnmarshalBinary(encoded); err == nil && tx.Gas() > 0 && tx.GasFeeCap() != nil && tx.GasFeeCap().Sign() > 0 {
			fee := new(big.Int).Mul(tx.GasFeeCap(), new(big.Int).SetUint64(tx.Gas()))
			if l1 := opStackL1FeeReserve(chain); l1.Sign() > 0 {
				fee.Add(fee, l1)
			}
			return fee
		}
	}
	if fallback != nil && fallback.Sign() > 0 {
		return new(big.Int).Set(fallback)
	}
	return new(big.Int)
}

// hydrateForwarderInFlightLocked restores unconfirmed operator sweep_pending
// nonces and fee reservations from sweep_records after a restart or config
// reload so MaxInFlight and operator balance guards stay accurate immediately.
// Caller must hold e.forwarder.lockChain(chain).
func (e *Executor) hydrateForwarderInFlightLocked(ctx context.Context, chain string, opAddr common.Address, confirmed uint64) error {
	if e == nil || e.forwarder == nil || e.forwarder.isHydrated(chain) {
		return nil
	}
	if q := e.queries(); q != nil {
		rows, err := q.QueryContext(ctx,
			`SELECT sweep_nonce, COALESCE(sweep_raw_tx, '')
			   FROM sweep_records
			  WHERE chain = $1
			    AND job_version = 1
			    AND status = 'sweep_pending'
			    AND lower(gas_payer) = lower($2)
			    AND sweep_nonce ~ '^[0-9]+$'`,
			chain, opAddr.Hex())
		if err != nil {
			return &persistenceError{err}
		}
		defer func() { _ = rows.Close() }()
		fallbackFee := ForwarderEffectiveGasBudget(e.config, chain)
		for rows.Next() {
			var nonceStr, rawTx string
			if err := rows.Scan(&nonceStr, &rawTx); err != nil {
				return &persistenceError{err}
			}
			nonce, err := strconv.ParseUint(nonceStr, 10, 64)
			if err != nil || nonce < confirmed {
				continue
			}
			e.forwarder.recordNonceLocked(chain, nonce)
			fee := signedForwarderMaxFee(chain, rawTx, fallbackFee)
			if fee.Sign() > 0 {
				e.forwarder.reserveInFlightLocked(chain, nonce, fee)
			}
		}
		if err := rows.Err(); err != nil {
			return &persistenceError{err}
		}
		// Hydrate rolling 24h operator broadcasts from durable sweep_records so
		// service restarts never reset the per-chain daily tx cap. Skip when the
		// chain already has in-memory timestamps preserved across a config reload.
		e.forwarder.nonceMu.Lock()
		hasExistingDaily := len(e.forwarder.dailyTxTimes[chain]) > 0
		e.forwarder.nonceMu.Unlock()
		if !hasExistingDaily {
			cutoff := e.forwarder.now().Add(-forwarderDailyWindow)
			dailyRows, dailyErr := q.QueryContext(ctx,
				`SELECT MAX(updated_at)
				   FROM sweep_records
				  WHERE chain = $1
				    AND job_version = 1
				    AND sweep_raw_tx <> ''
				    AND lower(gas_payer) = lower($2)
				    AND updated_at >= $3
				  GROUP BY CASE WHEN sweep_tx_hash <> '' THEN lower(sweep_tx_hash) ELSE id::text END`,
				chain, opAddr.Hex(), cutoff)
			if dailyErr == nil {
				var hydratedTimes []time.Time
				for dailyRows.Next() {
					var ts time.Time
					if scanErr := dailyRows.Scan(&ts); scanErr == nil && ts.After(cutoff) {
						hydratedTimes = append(hydratedTimes, ts)
					}
				}
				_ = dailyRows.Close()
				if len(hydratedTimes) > 0 {
					e.forwarder.nonceMu.Lock()
					if e.forwarder.dailyTxTimes == nil {
						e.forwarder.dailyTxTimes = make(map[string][]time.Time)
					}
					if len(e.forwarder.dailyTxTimes[chain]) == 0 {
						e.forwarder.dailyTxTimes[chain] = hydratedTimes
					}
					e.forwarder.nonceMu.Unlock()
				}
			}
		}
	}
	e.forwarder.markHydrated(chain)
	return nil
}

// nextForwarderOperatorNonceLocked computes the collision-free operator nonce as
// max(pool.Nonce, maxInFlightSweepPendingNonce+1, inMemoryLastNonce+1).
// Caller must hold e.forwarder.lockChain(chain).
func (e *Executor) nextForwarderOperatorNonceLocked(ctx context.Context, pool *rpc.Pool, chain string, opAddr common.Address) (uint64, error) {
	nonce, err := pool.Nonce(ctx, opAddr.Hex())
	if err != nil {
		return 0, err
	}
	if q := e.queries(); q != nil {
		var maxInFlight sql.NullInt64
		if err := q.QueryRowContext(ctx,
			`SELECT MAX(sweep_nonce::bigint)
			   FROM sweep_records
			  WHERE chain = $1
			    AND job_version = 1
			    AND status = 'sweep_pending'
			    AND lower(gas_payer) = lower($2)
			    AND sweep_nonce ~ '^[0-9]+$'`,
			chain, opAddr.Hex()).Scan(&maxInFlight); err != nil {
			return 0, &persistenceError{err}
		}
		if maxInFlight.Valid && maxInFlight.Int64 >= 0 {
			if candidate := uint64(maxInFlight.Int64) + 1; candidate > nonce {
				nonce = candidate
			}
		}
	}
	if minMem, ok := e.forwarder.nextMinNonceLocked(chain); ok && minMem > nonce {
		nonce = minMem
	}
	return nonce, nil
}

func (e *Executor) verifyForwarderParsedLogs(isNative bool, logs []forwarder.ReceiptLog, job *sweepJob, meta *ForwarderMeta) (*big.Int, bool, string, error) {
	if !common.IsHexAddress(job.Destination) || isZeroAddress(job.Destination) {
		return nil, false, "forwarder sweep destination address is invalid", nil
	}
	// Historical receipts verify against the destination recorded on the job
	// itself so rotating treasury config (A -> B) or disabling Mode 3 never
	// falsely marks prior canonical sweeps to A as rolled back. The current
	// treasury check is enforced on the unsigned execution path before signing.
	child := common.HexToAddress(job.Address)
	treasury := common.HexToAddress(job.Destination)
	if isNative {
		amt, ok := forwarder.VerifyNativeSweepLogs(logs, meta.Hub, child, treasury, meta.Salt, job.RawAmount)
		if !ok {
			return nil, false, "confirmed forwarder sweep receipt missing verified native transfer to treasury", nil
		}
		return amt, true, "", nil
	}
	token := common.HexToAddress(job.Token)
	amt, ok := forwarder.VerifyERC20SweepLogs(logs, token, child, treasury, job.RawAmount)
	if !ok {
		return nil, false, "confirmed forwarder sweep receipt missing verified ERC-20 transfer to treasury", nil
	}
	return amt, true, "", nil
}

func toForwarderReceiptLogs(logs []sweptLog) []forwarder.ReceiptLog {
	out := make([]forwarder.ReceiptLog, len(logs))
	for i, l := range logs {
		out[i] = forwarder.ReceiptLog{
			Address: l.Address,
			Topics:  l.Topics,
			Data:    l.Data,
			Removed: l.Removed,
		}
	}
	return out
}
