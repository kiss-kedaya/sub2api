package cryptopay

import (
	"context"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/ethereum/go-ethereum/common"
)

// SweepDestinationLock pins the sweep destination. It is written once the
// browser-held signer shards exist, and from then on every settings save that
// would move the destination must go through the dedicated
// /admin/crypto/signer/sweep-destination endpoint (fresh 2FA + risk phrase).
//
// Threat model: whoever owns the server can edit settings.crypto.config. If they
// can also point hot_wallet_evm/hot_wallet_solana somewhere else, the next sweep
// turns every user deposit into an attacker payout. The lock does not make the
// settings database read-only; it makes the substitution loud and refuse to
// persist through the normal config API.
type SweepDestinationLock struct {
	EVM                        string                `json:"evm,omitempty"`
	Solana                     string                `json:"solana,omitempty"`
	ForwarderEnabled           *bool                 `json:"forwarder_enabled,omitempty"`
	ForwarderTreasury          string                `json:"forwarder_treasury,omitempty"`
	ForwarderHubAddresses      map[string]string     `json:"forwarder_hub_addresses,omitempty"`
	ForwarderInitCodeHash      string                `json:"forwarder_init_code_hash,omitempty"`
	ForwarderRetiredHubs       []RetiredForwarderHub `json:"forwarder_retired_hubs,omitempty"`
	ForwarderRetiredTreasuries []string              `json:"forwarder_retired_treasuries,omitempty"`
	LockedAt                   time.Time             `json:"locked_at"`
	LockedByUserID             int64                 `json:"locked_by_user_id,omitempty"`
}

func (l *SweepDestinationLock) hasForwarderPin() bool {
	if l == nil {
		return false
	}
	return l.ForwarderEnabled != nil ||
		strings.TrimSpace(l.ForwarderTreasury) != "" ||
		len(l.ForwarderHubAddresses) > 0 ||
		strings.TrimSpace(l.ForwarderInitCodeHash) != "" ||
		len(l.ForwarderRetiredHubs) > 0 ||
		len(l.ForwarderRetiredTreasuries) > 0
}

// SweepDestination is the pair of destination addresses currently in force.
type SweepDestination struct {
	EVM    string
	Solana string
}

// Empty reports whether no destination is configured at all.
func (d SweepDestination) Empty() bool {
	return d.EVM == "" && d.Solana == ""
}

// Equal compares destinations the way the sweep actually uses them: EVM
// addresses case-insensitively (hex is case-insensitive; EIP-55 is a checksum,
// not a different address) and Solana addresses verbatim after trimming.
func (d SweepDestination) Equal(other SweepDestination) bool {
	return normalizeSweepEVMAddress(d.EVM) == normalizeSweepEVMAddress(other.EVM) &&
		normalizeSweepSolanaAddress(d.Solana) == normalizeSweepSolanaAddress(other.Solana)
}

// Destination returns the addresses pinned by the lock.
func (l *SweepDestinationLock) Destination() SweepDestination {
	if l == nil {
		return SweepDestination{}
	}
	return SweepDestination{EVM: strings.TrimSpace(l.EVM), Solana: strings.TrimSpace(l.Solana)}
}

// Active reports whether the lock pins anything. A config saved before this
// field existed, or before a destination was set, has no lock.
func (l *SweepDestinationLock) Active() bool {
	return l != nil && (!l.Destination().Empty() || l.hasForwarderPin())
}

// SweepDestination returns the destination currently configured for sweeps.
func (cfg CryptoConfig) SweepDestination() SweepDestination {
	return SweepDestination{
		EVM:    strings.TrimSpace(cfg.HotWalletEVM),
		Solana: strings.TrimSpace(cfg.HotWalletSolana),
	}
}

// ErrSweepDestinationLocked is returned when the generic config API tries to
// move a pinned sweep destination. The operator must use the dedicated
// endpoint, which verifies a fresh authenticator code and the risk phrase.
var ErrSweepDestinationLocked = errors.Conflict(
	"SWEEP_DESTINATION_LOCKED",
	"归集目标地址已锁定，如需变更请走 /api/v1/admin/crypto/signer/sweep-destination 并验证 2FA + 风险短语",
)

// errSweepDestinationRequired rejects an update that would leave no destination.
var errSweepDestinationRequired = errors.BadRequest(
	"SWEEP_DESTINATION_REQUIRED",
	"至少需要提供一个归集目标地址（hot_wallet_evm 或 hot_wallet_solana）",
)

// errSweepDestinationInvalid rejects a malformed destination before it can be
// persisted. EVM input that mixes letter case must also pass the EIP-55
// checksum: a typo in a sweep destination sends funds to an unrecoverable
// address, and the checksum is the only cheap defense we have.
var errSweepDestinationInvalid = errors.BadRequest(
	"SWEEP_DESTINATION_INVALID",
	"归集目标地址格式无效",
)

// EVMForwarderProtectedFieldsEqual reports whether two EVMForwarderConfig
// snapshots agree on the sweep-destination-critical fields: Enabled, Treasury,
// HubAddresses, InitCodeHash, RetiredHubs, and RetiredTreasuries.
func EVMForwarderProtectedFieldsEqual(a, b *EVMForwarderConfig) bool {
	var aEnabled, bEnabled bool
	var aTreasury, bTreasury string
	var aInitHash, bInitHash string
	var aHubs, bHubs map[string]string
	var aRetired, bRetired []RetiredForwarderHub
	var aRetiredTreasuries, bRetiredTreasuries []string
	if a != nil {
		aEnabled = a.Enabled
		aTreasury = strings.ToLower(strings.TrimSpace(a.Treasury))
		aInitHash = strings.ToLower(strings.TrimSpace(a.InitCodeHash))
		aHubs = a.HubAddresses
		aRetired = a.RetiredHubs
		aRetiredTreasuries = a.RetiredTreasuries
	}
	if b != nil {
		bEnabled = b.Enabled
		bTreasury = strings.ToLower(strings.TrimSpace(b.Treasury))
		bInitHash = strings.ToLower(strings.TrimSpace(b.InitCodeHash))
		bHubs = b.HubAddresses
		bRetired = b.RetiredHubs
		bRetiredTreasuries = b.RetiredTreasuries
	}
	return aEnabled == bEnabled &&
		aTreasury == bTreasury &&
		aInitHash == bInitHash &&
		evmAddressMapEqual(aHubs, bHubs) &&
		retiredForwarderHubsEqual(aRetired, bRetired) &&
		retiredTreasuriesEqual(aRetiredTreasuries, bRetiredTreasuries)
}

func evmAllowedTokensEqual(a, b *EVMForwarderConfig) bool {
	var ma, mb map[string][]string
	if a != nil {
		ma = a.AllowedTokens
	}
	if b != nil {
		mb = b.AllowedTokens
	}
	norm := func(src map[string][]string) map[string]map[string]struct{} {
		out := make(map[string]map[string]struct{}, len(src))
		for k, list := range src {
			chain := strings.ToLower(strings.TrimSpace(k))
			set := make(map[string]struct{}, len(list))
			for _, raw := range list {
				if addr := strings.ToLower(strings.TrimSpace(raw)); addr != "" {
					set[addr] = struct{}{}
				}
			}
			if len(set) > 0 {
				out[chain] = set
			}
		}
		return out
	}
	na, nb := norm(ma), norm(mb)
	if len(na) != len(nb) {
		return false
	}
	for chain, setA := range na {
		setB, ok := nb[chain]
		if !ok || len(setA) != len(setB) {
			return false
		}
		for addr := range setA {
			if _, exists := setB[addr]; !exists {
				return false
			}
		}
	}
	return true
}

// EnforceSweepDestinationLock reports ErrSweepDestinationLocked when cfg would
// not persist the pinned destination (or pinned Mode 3 EVMForwarder fields).
// It is called on the normal config save path and at sweep execution time.
//
// When process-level CRYPTO_FORWARDER_PIN_* env vars are active, the server
// environment is strictly more authoritative than the DB SweepDestinationLock
// for Mode 3 forwarder parameters (Treasury/HubAddresses/InitCodeHash/RetiredHubs),
// so DB lock mismatches on those fields never deadlock env-driven rotation or
// sweeps while Mode 1 hot_wallet_* remains strictly locked.
func (cfg CryptoConfig) EnforceSweepDestinationLock() error {
	lock := cfg.SweepDestinationLock
	if !lock.Active() {
		return nil
	}
	if !lock.Destination().Empty() && !lock.Destination().Equal(cfg.SweepDestination()) {
		return ErrSweepDestinationLocked
	}
	if lock.hasForwarderPin() && !ForwarderEnvPinned() {
		pinned := &EVMForwarderConfig{
			Treasury:          lock.ForwarderTreasury,
			HubAddresses:      lock.ForwarderHubAddresses,
			InitCodeHash:      lock.ForwarderInitCodeHash,
			RetiredHubs:       lock.ForwarderRetiredHubs,
			RetiredTreasuries: lock.ForwarderRetiredTreasuries,
		}
		if lock.ForwarderEnabled != nil {
			pinned.Enabled = *lock.ForwarderEnabled
		}
		if !EVMForwarderProtectedFieldsEqual(pinned, cfg.EVMForwarder) {
			return ErrSweepDestinationLocked
		}
	}
	return nil
}

// EnforceSweepDestinationLockForUpdate enforces the destination lock across a
// config transition (existing -> merged) on the generic AdminUpdateConfig API.
// Even when an existing lock pre-dates Mode 3 forwarder fields, mutating
// EVMForwarder (Enabled, Treasury, HubAddresses, InitCodeHash, RetiredHubs)
// while SweepDestinationLock is active is refused fail-closed UNLESS
// CRYPTO_FORWARDER_PIN_* env pinning is active (in which case ValidateForwarderEnvPinMutation
// already pins Treasury/HubAddresses/InitCodeHash/RetiredHubs at the process
// layer while allowing 2FA-verified enabled/allowed_tokens switches).
func EnforceSweepDestinationLockForUpdate(existing, merged CryptoConfig) error {
	if err := merged.EnforceSweepDestinationLock(); err != nil {
		return err
	}
	if ForwarderEnvPinned() {
		return nil
	}
	if existing.SweepDestinationLock.Active() || merged.SweepDestinationLock.Active() {
		if !EVMForwarderProtectedFieldsEqual(existing.EVMForwarder, merged.EVMForwarder) {
			return ErrSweepDestinationLocked
		}
	}
	return nil
}

// normalizeSweepDestinationLock trims and validates a lock loaded from settings.
// A tampered lock must fail closed: silently dropping it would remove the very
// protection it exists for.
func normalizeSweepDestinationLock(cfg *CryptoConfig) error {
	if cfg == nil || cfg.SweepDestinationLock == nil {
		return nil
	}
	lock := *cfg.SweepDestinationLock
	lock.EVM = strings.TrimSpace(lock.EVM)
	lock.Solana = strings.TrimSpace(lock.Solana)
	lock.ForwarderTreasury = strings.ToLower(strings.TrimSpace(lock.ForwarderTreasury))
	lock.ForwarderInitCodeHash = strings.ToLower(strings.TrimSpace(lock.ForwarderInitCodeHash))
	if lock.ForwarderEnabled != nil {
		lock.ForwarderEnabled = boolPtr(*lock.ForwarderEnabled)
	}
	if len(lock.ForwarderHubAddresses) > 0 {
		hubs := make(map[string]string, len(lock.ForwarderHubAddresses))
		for rawChain, rawAddr := range lock.ForwarderHubAddresses {
			chain := strings.ToLower(strings.TrimSpace(rawChain))
			addr := strings.ToLower(strings.TrimSpace(rawAddr))
			if addr == "" {
				continue
			}
			if !IsEVMChain(chain) || !validEVMAddress(addr) {
				return fmt.Errorf("crypto config: sweep_destination_lock.forwarder_hub_addresses[%q] is invalid", rawChain)
			}
			hubs[chain] = addr
		}
		if len(hubs) == 0 {
			hubs = nil
		}
		lock.ForwarderHubAddresses = hubs
	}
	if len(lock.ForwarderRetiredHubs) > 0 {
		normRetired, err := normalizeRetiredForwarderHubs(lock.ForwarderRetiredHubs, lock.ForwarderHubAddresses)
		if err != nil {
			return fmt.Errorf("crypto config: sweep_destination_lock.forwarder_retired_hubs invalid: %w", err)
		}
		lock.ForwarderRetiredHubs = normRetired
	}
	if len(lock.ForwarderRetiredTreasuries) > 0 {
		normRetiredTreasuries, err := normalizeRetiredTreasuries(lock.ForwarderRetiredTreasuries, lock.ForwarderTreasury, lock.ForwarderHubAddresses)
		if err != nil {
			return fmt.Errorf("crypto config: sweep_destination_lock.forwarder_retired_treasuries invalid: %w", err)
		}
		lock.ForwarderRetiredTreasuries = normRetiredTreasuries
	}
	if lock.EVM == "" && lock.Solana == "" && !lock.hasForwarderPin() {
		return fmt.Errorf("crypto config: sweep_destination_lock must pin at least one destination")
	}
	if lock.EVM != "" && !validEVMAddress(lock.EVM) {
		return fmt.Errorf("crypto config: sweep_destination_lock.evm is not a valid EVM address")
	}
	if lock.Solana != "" && !validSolanaAddress(lock.Solana) {
		return fmt.Errorf("crypto config: sweep_destination_lock.solana is not a valid Solana address")
	}
	if lock.ForwarderTreasury != "" && !validEVMAddress(lock.ForwarderTreasury) {
		return fmt.Errorf("crypto config: sweep_destination_lock.forwarder_treasury is not a valid EVM address")
	}
	if lock.ForwarderInitCodeHash != "" && !validBytes32Hex(lock.ForwarderInitCodeHash) {
		return fmt.Errorf("crypto config: sweep_destination_lock.forwarder_init_code_hash is not a valid 32-byte hex string")
	}
	if lock.LockedAt.IsZero() {
		return fmt.Errorf("crypto config: sweep_destination_lock.locked_at must be set")
	}
	lock.LockedAt = lock.LockedAt.UTC()
	cfg.SweepDestinationLock = &lock
	return nil
}

// normalizeNotifyConfig trims and validates the notification channels. An
// enabled channel set with no channel is a misconfiguration, not "disabled".
func normalizeNotifyConfig(cfg *CryptoConfig, allowLegacyHTTP bool) error {
	if cfg == nil || cfg.Notify == nil {
		return nil
	}
	notifyCfg := *cfg.Notify
	notifyCfg.WebhookURL = strings.Trim(notifyCfg.WebhookURL, " ")
	notifyCfg.Email = strings.TrimSpace(notifyCfg.Email)
	if len(notifyCfg.WebhookURL) > maxNotifyURLBytes {
		return fmt.Errorf("crypto config: notify.webhook_url is too long")
	}
	if notifyCfg.WebhookURL != "" {
		valid := validPublicHTTPSOutboundURL(notifyCfg.WebhookURL)
		if allowLegacyHTTP {
			valid = validPublicOutboundURL(notifyCfg.WebhookURL, false)
		}
		if !valid {
			return fmt.Errorf("crypto config: notify.webhook_url must be a public absolute https URL")
		}
	}
	if notifyCfg.Email != "" && !validNotifyEmail(notifyCfg.Email) {
		return fmt.Errorf("crypto config: notify.email is not a valid address")
	}
	if notifyCfg.Enabled && notifyCfg.WebhookURL == "" && notifyCfg.Email == "" {
		return fmt.Errorf("crypto config: notify.enabled requires a webhook_url or an email")
	}
	if !notifyCfg.Enabled && notifyCfg.WebhookURL == "" && notifyCfg.Email == "" {
		cfg.Notify = nil
		return nil
	}
	cfg.Notify = &notifyCfg
	return nil
}

func validNotifyEmail(value string) bool {
	if len(value) > 254 {
		return false
	}
	parsed, err := mail.ParseAddress(value)
	if err != nil {
		return false
	}
	return parsed.Address == value || strings.EqualFold(parsed.Address, value)
}

// normalizeSweepEVMAddress is the comparison form for EVM destinations:
// trimmed, lowercase hex. EIP-55 casing is display metadata, not identity.
func normalizeSweepEVMAddress(address string) string {
	return strings.ToLower(strings.TrimSpace(address))
}

// normalizeSweepSolanaAddress trims only: base58 is case-sensitive.
func normalizeSweepSolanaAddress(address string) string {
	return strings.TrimSpace(address)
}

// validateSweepEVMInput validates an operator-provided EVM destination. The
// generic config validator accepts any casing (existing rows must keep loading),
// but an explicit destination change requires the EIP-55 checksum when the
// input mixes case, so a typo cannot silently retarget sweeps.
func validateSweepEVMInput(address string) bool {
	trimmed := strings.TrimSpace(address)
	if !validEVMAddress(trimmed) {
		return false
	}
	hexPart := trimmed[2:]
	if hexPart == strings.ToLower(hexPart) || hexPart == strings.ToUpper(hexPart) {
		// Unmixed case carries no checksum; still a valid canonical address.
		return true
	}
	return common.HexToAddress(trimmed).Hex() == trimmed
}

// ValidateSweepDestinationInput validates a destination pair submitted to the
// dedicated endpoint: at least one address, each non-empty address well formed.
func ValidateSweepDestinationInput(destination SweepDestination) error {
	evm := strings.TrimSpace(destination.EVM)
	solana := strings.TrimSpace(destination.Solana)
	if evm == "" && solana == "" {
		return errSweepDestinationRequired
	}
	if evm != "" && !validateSweepEVMInput(evm) {
		return errSweepDestinationInvalid
	}
	if solana != "" && !validSolanaAddress(solana) {
		return errSweepDestinationInvalid
	}
	return nil
}

// SweepDestinationUpdate is one verified operator request to change (or confirm)
// the sweep destination (and optionally Mode 3 EVMForwarder parameters). A nil
// field keeps the currently stored value.
type SweepDestinationUpdate struct {
	HotWalletEVM    *string
	HotWalletSolana *string
	EVMForwarder    *EVMForwarderConfig
	ActorUserID     int64
	Now             time.Time
}

// SweepDestinationChange is the outcome of SweepDestinationUpdate.
type SweepDestinationChange struct {
	// Changed reports whether the hot-wallet settings row changed.
	Changed bool
	// Locked reports whether the lock timestamp/owner was (re)written.
	Locked bool
	// LockCreated reports whether this call created the lock for the first time.
	LockCreated bool
	Previous    SweepDestination
	Current     SweepDestination
	Lock        *SweepDestinationLock
}

type sweepDestinationChangeJSON struct {
	Saved       bool                  `json:"saved"`
	Applied     bool                  `json:"applied"`
	Changed     bool                  `json:"changed"`
	Locked      bool                  `json:"locked"`
	LockCreated bool                  `json:"lock_created"`
	Previous    sweepDestinationJSON  `json:"previous"`
	Current     sweepDestinationJSON  `json:"current"`
	Lock        *SweepDestinationLock `json:"sweep_destination_lock,omitempty"`
}

type sweepDestinationJSON struct {
	HotWalletEVM    string `json:"hot_wallet_evm"`
	HotWalletSolana string `json:"hot_wallet_solana"`
}

// JSON renders the admin response body. Callers wrap it under "data". applied
// says whether the running service already uses the saved destination: false
// while a sweep or scan delays the apply (it finishes on its own).
func (c SweepDestinationChange) JSON(applied bool) any {
	current := sweepDestinationJSON{HotWalletEVM: c.Current.EVM, HotWalletSolana: c.Current.Solana}
	previous := sweepDestinationJSON{HotWalletEVM: c.Previous.EVM, HotWalletSolana: c.Previous.Solana}
	return sweepDestinationChangeJSON{
		Saved:       true,
		Applied:     applied,
		Changed:     c.Changed,
		Locked:      c.Locked,
		LockCreated: c.LockCreated,
		Previous:    previous,
		Current:     current,
		Lock:        c.Lock,
	}
}

// UpdateSweepDestination applies a verified destination change.
//
// The caller (the admin handler) has already verified the fresh authenticator
// code, the risk phrase and the acknowledgement flag. This function owns the
// persistence rules only:
//   - idempotent: re-submitting the addresses that are already pinned succeeds
//     without touching the lock timestamp;
//   - a real change rewrites the destination and re-pins the lock to it;
//   - a CAS conflict is returned to the caller (no silent retry), because
//     retrying could persist a destination the operator never approved.
func UpdateSweepDestination(ctx context.Context, store SettingStore, update SweepDestinationUpdate) (*SweepDestinationChange, error) {
	if store == nil {
		return nil, fmt.Errorf("crypto config store is unavailable")
	}
	if update.HotWalletEVM == nil && update.HotWalletSolana == nil && update.EVMForwarder == nil {
		return nil, errSweepDestinationRequired
	}
	if update.Now.IsZero() {
		update.Now = time.Now()
	}

	existing, expected, err := LoadConfigForUpdate(ctx, store)
	if err != nil {
		return nil, err
	}
	next := existing
	if update.HotWalletEVM != nil {
		next.HotWalletEVM = strings.TrimSpace(*update.HotWalletEVM)
	}
	if update.HotWalletSolana != nil {
		next.HotWalletSolana = strings.TrimSpace(*update.HotWalletSolana)
	}
	if update.EVMForwarder != nil {
		if err := ValidateForwarderEnvPinMutation(existing.EVMForwarder, update.EVMForwarder, existing.Chains); err != nil {
			return nil, err
		}
		fwd := cloneEVMForwarderConfig(update.EVMForwarder)
		if fwd.AllowedTokens == nil && existing.EVMForwarder != nil && len(existing.EVMForwarder.AllowedTokens) > 0 {
			fwd.AllowedTokens = cloneEVMForwarderConfig(existing.EVMForwarder).AllowedTokens
		}
		if fwd.AutoRotateLegacy == nil && existing.EVMForwarder != nil && existing.EVMForwarder.AutoRotateLegacy != nil {
			v := *existing.EVMForwarder.AutoRotateLegacy
			fwd.AutoRotateLegacy = &v
		}
		next.EVMForwarder = fwd
		next, err = NormalizeConfig(next)
		if err != nil {
			return nil, errors.BadRequest("CRYPTO_CONFIG_INVALID", SanitizeConfigError(err))
		}
	}
	current := next.SweepDestination()
	if update.HotWalletEVM != nil || update.HotWalletSolana != nil || !current.Empty() {
		if err := ValidateSweepDestinationInput(current); err != nil {
			return nil, err
		}
	}
	previous := existing.SweepDestination()
	lock := existing.SweepDestinationLock
	destMatchesLock := lock.Active() && lock.Destination().Equal(current)
	fwdChanged := !EVMForwarderProtectedFieldsEqual(existing.EVMForwarder, next.EVMForwarder)
	fwdTokensChanged := !evmAllowedTokensEqual(existing.EVMForwarder, next.EVMForwarder)
	anyChanged := !previous.Equal(current) || fwdChanged || fwdTokensChanged
	fwdMatchesLock := true
	if update.EVMForwarder != nil {
		if lock == nil || !lock.hasForwarderPin() {
			fwdMatchesLock = false
		} else {
			pinned := &EVMForwarderConfig{
				Treasury:          lock.ForwarderTreasury,
				HubAddresses:      lock.ForwarderHubAddresses,
				InitCodeHash:      lock.ForwarderInitCodeHash,
				RetiredHubs:       lock.ForwarderRetiredHubs,
				RetiredTreasuries: lock.ForwarderRetiredTreasuries,
			}
			if lock.ForwarderEnabled != nil {
				pinned.Enabled = *lock.ForwarderEnabled
			}
			fwdMatchesLock = EVMForwarderProtectedFieldsEqual(pinned, next.EVMForwarder)
		}
	}
	lockMatches := destMatchesLock && fwdMatchesLock

	// Re-submitting the currently pinned destination/forwarder must be a no-op:
	// console retries and double-clicks must not move the audit timestamp.
	if lockMatches && !anyChanged {
		return &SweepDestinationChange{Previous: previous, Current: current, Lock: lock}, nil
	}

	// Protected fields still match the lock (e.g. token-only update or repairing
	// a DB drift): persist the row without moving the lock timestamp/owner.
	if lockMatches {
		next.SweepDestinationLock = lock
		if err := SaveConfigIfUnchanged(ctx, store, next, expected); err != nil {
			return nil, err
		}
		return &SweepDestinationChange{
			Changed: anyChanged, Previous: previous, Current: current, Lock: lock,
		}, nil
	}

	newLock := &SweepDestinationLock{
		EVM:            current.EVM,
		Solana:         current.Solana,
		LockedAt:       update.Now.UTC(),
		LockedByUserID: update.ActorUserID,
	}
	if update.EVMForwarder != nil && next.EVMForwarder != nil {
		newLock.ForwarderEnabled = boolPtr(next.EVMForwarder.Enabled)
		newLock.ForwarderTreasury = next.EVMForwarder.Treasury
		newLock.ForwarderHubAddresses = cloneEVMForwarderConfig(next.EVMForwarder).HubAddresses
		newLock.ForwarderInitCodeHash = next.EVMForwarder.InitCodeHash
		newLock.ForwarderRetiredHubs = cloneRetiredForwarderHubs(next.EVMForwarder.RetiredHubs)
		if len(next.EVMForwarder.RetiredTreasuries) > 0 {
			newLock.ForwarderRetiredTreasuries = slices.Clone(next.EVMForwarder.RetiredTreasuries)
		}
	} else if lock != nil && lock.hasForwarderPin() {
		if lock.ForwarderEnabled != nil {
			newLock.ForwarderEnabled = boolPtr(*lock.ForwarderEnabled)
		}
		newLock.ForwarderTreasury = lock.ForwarderTreasury
		newLock.ForwarderHubAddresses = cloneEVMForwarderConfig(&EVMForwarderConfig{HubAddresses: lock.ForwarderHubAddresses}).HubAddresses
		newLock.ForwarderInitCodeHash = lock.ForwarderInitCodeHash
		newLock.ForwarderRetiredHubs = cloneRetiredForwarderHubs(lock.ForwarderRetiredHubs)
		if len(lock.ForwarderRetiredTreasuries) > 0 {
			newLock.ForwarderRetiredTreasuries = slices.Clone(lock.ForwarderRetiredTreasuries)
		}
	}
	next.SweepDestinationLock = newLock
	if err := SaveConfigIfUnchanged(ctx, store, next, expected); err != nil {
		return nil, err
	}
	return &SweepDestinationChange{
		Changed:     anyChanged,
		Locked:      true,
		LockCreated: !lock.Active(),
		Previous:    previous,
		Current:     current,
		Lock:        newLock,
	}, nil
}

// PinSweepDestinationLock is the internal path used by the signer shard
// lifecycle. It pins whatever destination is configured right now:
//   - no active lock: create it from the current hot wallets (skipped when both
//     are empty, because there is nothing to protect yet);
//   - active lock: only refresh locked_at/locked_by, never the addresses, so a
//     re-split can never silently retarget sweeps.
//
// A CAS conflict is retried: the only concurrent writers here are other config
// saves, and pinning the current value is exactly what this call means.
// created reports a first-time lock; active reports whether a lock is in force
// afterwards.
func PinSweepDestinationLock(ctx context.Context, store SettingStore, actorUserID int64, now time.Time) (created bool, active bool, err error) {
	if store == nil {
		return false, false, fmt.Errorf("crypto config store is unavailable")
	}
	if now.IsZero() {
		now = time.Now()
	}
	for attempt := 0; attempt < 3; attempt++ {
		cfg, expected, loadErr := LoadConfigForUpdate(ctx, store)
		if loadErr != nil {
			return false, false, loadErr
		}
		destination := cfg.SweepDestination()
		var nextLock *SweepDestinationLock
		if lock := cfg.SweepDestinationLock; lock.Active() {
			copied := *lock
			copied.LockedAt = now.UTC()
			if actorUserID > 0 {
				copied.LockedByUserID = actorUserID
			}
			nextLock = &copied
		} else {
			if destination.Empty() && cfg.EVMForwarder == nil {
				return false, false, nil
			}
			nextLock = &SweepDestinationLock{
				EVM:            destination.EVM,
				Solana:         destination.Solana,
				LockedAt:       now.UTC(),
				LockedByUserID: actorUserID,
			}
			if fc := cfg.EVMForwarder; fc != nil && (fc.Enabled || fc.Treasury != "" || len(fc.HubAddresses) > 0 || fc.InitCodeHash != "" || len(fc.RetiredHubs) > 0 || len(fc.RetiredTreasuries) > 0) {
				nextLock.ForwarderEnabled = boolPtr(fc.Enabled)
				nextLock.ForwarderTreasury = fc.Treasury
				nextLock.ForwarderHubAddresses = cloneEVMForwarderConfig(fc).HubAddresses
				nextLock.ForwarderInitCodeHash = fc.InitCodeHash
				nextLock.ForwarderRetiredHubs = cloneRetiredForwarderHubs(fc.RetiredHubs)
				if len(fc.RetiredTreasuries) > 0 {
					nextLock.ForwarderRetiredTreasuries = slices.Clone(fc.RetiredTreasuries)
				}
			} else if destination.Empty() {
				return false, false, nil
			}
			created = true
		}
		cfg.SweepDestinationLock = nextLock
		if saveErr := SaveConfigIfUnchanged(ctx, store, cfg, expected); saveErr != nil {
			if saveErr == ErrConfigConflict {
				continue
			}
			return false, false, saveErr
		}
		return created, true, nil
	}
	return false, false, ErrConfigConflict
}
