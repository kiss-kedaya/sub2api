package wallet

import (
	"context"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/ethereum/go-ethereum/common"
	"github.com/gagliardetto/solana-go"
)

// Manager owns seed residency and serializes every operation that uses seeds.
// Callers must not hold the sweep advisory lock when initializing or importing seeds.
// No method re-enters mu, and no DB connection is retained between operations.
type Manager struct {
	db                 *sql.DB
	mu                 sync.Mutex
	deposit, hot       *Deriver
	destination        string
	solanaDestination  string
	forwarderEnabled   bool
	enabled            bool
	vaultFingerprint   [32]byte
	securityKey        []byte
	securityEnabled    bool
	securityRegistered bool
	securityStatus     SecurityStatus
	securityIncident   *securityIncident
	// securityEpoch is a monotonic counter (guarded by m.mu) incremented on
	// every security state mutation or cache invalidation so an unlocked-DB
	// read in Status() that released m.mu can never overwrite a fresher lock
	// or poison securityStatusCache.
	securityEpoch uint64
	// localIncompatibleReason records a process-local schema/address_kind
	// incompatibility (newer canary wrote an unrecognized version/kind). It
	// fails closed locally without ever triggering persistIncident on PG.
	localIncompatibleReason string
	// securityObserverOnly disables all write-side security mutations
	// (persistIncident, FOR UPDATE, DeliverSecurityAlert) on non-worker nodes.
	securityObserverOnly atomic.Bool
	signingAuthority     []byte
	signingGrants        map[[32]byte]bool
	cipher               cipher.AEAD
	configured           bool
	// masterKey is the installation key used to seal server-held shard A and
	// the optional automatic-sweep share. It is never a data key and is
	// zeroed on Close.
	masterKey []byte
	// dataKey is the ephemeral 32-byte vault key reconstructed from shard A
	// plus an operator-supplied share. Nil means the signer is locked: a v3
	// vault cannot be opened and sweep signing/export/import must be denied.
	dataKey         []byte
	dataKeyDeadline time.Time
	// vaultVersion is 2 (installation-key ciphertext) or 3 (data-key
	// ciphertext). Zero means no vault has been read yet.
	vaultVersion int
	// signerOpMu serializes operations that hold a reconstructed data key
	// (setup, unlock, auto unlock, re-split, import/export with a share), so
	// two operators cannot combine different shares at the same time.
	signerOpMu sync.Mutex

	// securityFastCache holds the last full CheckSecurity verification digest so
	// steady-state calls can verify unchanged settings & address summaries with a
	// lock-free read-only query instead of SELECT ... FOR UPDATE + full scan.
	securityFastCache atomic.Pointer[securityFastCacheEntry]

	// securityStatusCache caches the authenticated SecurityStatus keyed by the
	// settings row's updated_at:xmin so Status()/WalletSecurity()/SweepGate()
	// avoid pulling the ~2.66MB TOAST row or stalling m.mu on steady-state reads.
	securityStatusCache atomic.Pointer[securityStatusCacheEntry]

	// decodedSecurityHash/State cache the latest HMAC-verified read-only
	// securityState keyed by SHA-256 of the raw JSON envelope (guarded by mu),
	// avoiding repeated ~1MB JSON unmarshals across read-only security checks.
	decodedSecurityHash  [32]byte
	decodedSecurityState *securityState

	// clock is an optional test seam; nil falls back to time.Now.
	clock func() time.Time

	// forwarderAddressValidator optionally validates deterministic CREATE2
	// forwarder EVM addresses during security snapshot & assignment checks so
	// forwarder rows are cryptographically verified without false-locking HD checks.
	forwarderAddressValidator func(index int64, address string) bool

	// forwarderOutflowAuthorizer optionally verifies whether an observed outgoing
	// token transfer from a create2_forwarder address is an authorized forwarder
	// sweep or rescue to a verified Hub's configured Treasury. Returns
	// (isForwarder, authorized, err) and is ALWAYS invoked AFTER releasing m.mu.
	forwarderOutflowAuthorizer func(ctx context.Context, chainID int64, from, to, token, txHash string) (bool, bool, error)
}

// SetForwarderAddressValidator registers a callback that verifies whether an
// EVM (index, address) pair matches the configured CREATE2 forwarder formula.
func (m *Manager) SetForwarderAddressValidator(fn func(index int64, address string) bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forwarderAddressValidator = fn
}

// SetForwarderOutflowAuthorizer registers a callback used by
// AuthorizedTokenTransfer when no Mode 1 sign_evm audit row exists (or while
// sealed in v3 seedless steady state), verifying whether an outgoing transfer
// from a create2_forwarder receiver went to a verified Hub's configured
// Treasury. Called without holding m.mu.
func (m *Manager) SetForwarderOutflowAuthorizer(fn func(ctx context.Context, chainID int64, from, to, token, txHash string) (bool, bool, error)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forwarderOutflowAuthorizer = fn
}

// PeekHotEVMAddress returns the vault's active or persisted public Mode 1 hot
// gas EVM address without writing an audit record or requiring write mode.
// Returns ("", nil) only when the wallet is genuinely unconfigured; returns a
// non-nil error when the vault or cached hot-address metadata cannot be read
// so callers fail closed instead of assuming no hot wallet exists.
func (m *Manager) PeekHotEVMAddress(ctx context.Context) (string, error) {
	if m == nil {
		return "", ErrVaultUnavailable
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hot != nil {
		_, evm, err := m.hot.EVMKey(0)
		if err != nil {
			return "", err
		}
		if evm == (common.Address{}) {
			return "", ErrVaultUnavailable
		}
		return evm.Hex(), nil
	}
	if m.db == nil {
		return "", ErrVaultUnavailable
	}
	if cached, ok := m.cachedHotAddresses(ctx); ok && strings.TrimSpace(cached.EVM) != "" {
		return strings.TrimSpace(cached.EVM), nil
	}
	raw, err := readVault(ctx, m.db, false)
	if errors.Is(err, ErrWalletNotConfigured) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	if err := m.refreshContents(raw); err != nil {
		return "", err
	}
	if m.hot == nil {
		return "", ErrVaultUnavailable
	}
	_, evm, err := m.hot.EVMKey(0)
	if err != nil {
		return "", err
	}
	if evm == (common.Address{}) {
		return "", ErrVaultUnavailable
	}
	return evm.Hex(), nil
}

// New uses only the supplied persistent installation key. A missing or invalid
// key fails closed; random process-local fallback keys are never generated.
func New(db *sql.DB, masterKey ...string) *Manager {
	m := &Manager{db: db, enabled: true}
	m.initializeSigningAuthority()
	if len(masterKey) == 1 {
		m.cipher = newSeedCipher(masterKey[0])
		m.securityKey = newSecurityKey(masterKey[0])
		if decoded, err := hex.DecodeString(strings.TrimSpace(masterKey[0])); err == nil && len(decoded) == 32 {
			m.masterKey = decoded
		} else {
			clear(decoded)
		}
	}
	return m
}

// SetDestination configures the only ERC20 recipient. Empty clears it; invalid
// input clears it as well so a previous recipient cannot survive bad config.
func (m *Manager) SetDestination(address string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revokeSigningGrants()
	m.destination = ""
	address = strings.TrimSpace(address)
	if address == "" {
		return nil
	}
	if !common.IsHexAddress(address) || common.HexToAddress(address) == (common.Address{}) {
		return errors.New("invalid EVM sweep destination")
	}
	m.destination = common.HexToAddress(address).Hex()
	return nil
}

// SetSolanaDestination configures the sole permitted Solana sweep destination.
// Empty clears it; invalid input clears it as well so a previous recipient can
// never survive bad config. Revokes active signing grants on any change.
func (m *Manager) SetSolanaDestination(address string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revokeSigningGrants()
	m.solanaDestination = ""
	address = strings.TrimSpace(address)
	if address == "" {
		return nil
	}
	pub, err := solana.PublicKeyFromBase58(address)
	if err != nil || pub.IsZero() || pub.String() != address {
		return errors.New("invalid Solana sweep destination")
	}
	m.solanaDestination = pub.String()
	return nil
}

// SolanaDestination returns the currently locked Solana sweep destination
// (empty if unset).
func (m *Manager) SolanaDestination() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.solanaDestination
}

// SetEnabled controls signing without preventing address queries or exports.
func (m *Manager) SetEnabled(enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabled = enabled
	if !enabled {
		m.revokeSigningGrants()
	}
}

// SetForwarderEnabled records whether Mode 3 CREATE2 forwarder sweeping has a
// valid treasury destination configured. It is strictly separate from Mode 1's
// m.destination so SignEVM never treats a forwarder treasury as a Mode 1 target,
// while pure Mode 3 deployments (empty HotWalletEVM) still report Enabled=true.
func (m *Manager) SetForwarderEnabled(enabled bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forwarderEnabled = enabled
}

// SetSecurityObserverOnly configures whether this Manager runs in read-only
// security observation mode (used by non-worker web gateways where
// !mode.InstanceEnabled()). Observer nodes fail closed locally on incidents or
// verification mismatches without writing crypto.wallet.security.v1 in PG.
func (m *Manager) SetSecurityObserverOnly(observerOnly bool) {
	if m == nil {
		return
	}
	m.securityObserverOnly.Store(observerOnly)
}

// SecurityObserverOnly reports whether write-side security persistence is
// disabled on this Manager.
func (m *Manager) SecurityObserverOnly() bool {
	return m != nil && m.securityObserverOnly.Load()
}

// SecurityMonitoringActive reports whether security monitoring is enabled with
// a valid 32-byte HMAC key (so Status() authoritatively verifies persisted
// crypto.wallet.security.v1 even when a v3 vault is sealed).
func (m *Manager) SecurityMonitoringActive() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.securityEnabled && len(m.securityKey) == 32
}

// Close erases resident key material during service teardown. It is not a
// user-visible wallet lock; subsequent operations reload the persisted seeds.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clearSeeds()
	m.clearDataKey()
	m.invalidateSecurityCacheLocked()
	m.revokeSigningGrants()
	clear(m.signingAuthority)
	m.signingAuthority = nil
	clear(m.masterKey)
	m.masterKey = nil
}

func (m *Manager) clearSeeds() {
	hadSeeds := m.deposit != nil || m.hot != nil || m.vaultFingerprint != [32]byte{}
	if m.deposit != nil {
		clear(m.deposit.seed)
	}
	if m.hot != nil {
		clear(m.hot.seed)
	}
	m.deposit, m.hot = nil, nil
	m.vaultFingerprint = [32]byte{}
	if hadSeeds {
		m.securityFastCache.Store(nil)
	}
}

// clearDataKey 清除内存中的数据密钥。调用方必须持有 m.mu 或独占管理器的
// 操作窗口；密钥字节会被显式清零，不会留在可打印缓冲区里。
func (m *Manager) clearDataKey() {
	clear(m.dataKey)
	m.dataKey = nil
	m.dataKeyDeadline = time.Time{}
}

func (m *Manager) dataKeyUsable() bool {
	return len(m.dataKey) == 32 && time.Now().Before(m.dataKeyDeadline)
}

func (m *Manager) ready() bool { return m.deposit != nil && m.hot != nil }

// Status reads current ciphertext and automatically refreshes resident seeds.
// Polling never writes or performs blockchain operations.
func (m *Manager) Status(ctx context.Context) (*Status, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	hasDestination := m.destination != "" || m.solanaDestination != "" || m.forwarderEnabled
	st := &Status{OK: m.db != nil && m.cipher != nil, Enabled: m.enabled && hasDestination}
	db := m.db
	if db == nil {
		m.mu.Unlock()
		return st, nil
	}
	raw, err := readVault(ctx, db, false)
	if err != nil {
		m.clearSeeds()
		m.securityFastCache.Store(nil)
		m.mu.Unlock()
		return nil, err
	}
	m.configured = raw != ""
	st.Configured = m.configured
	if raw != "" {
		m.vaultVersion = vaultVersion(raw)
		if m.vaultVersion == 3 && !m.dataKeyUsable() {
			// A locked v3 vault is a supported steady state: reporting Ready
			// false lets the admin UI prompt for a recovery share instead of
			// surfacing an opaque vault error.
			m.clearSeeds()
			st.Locked = true
			if shardStatus, shardErr := m.shardStatusLocked(ctx); shardErr == nil {
				st.Shards = shardStatus
			}
		} else if err := m.refreshContents(raw); err == nil {
			st.Ready = true
		} else if errors.Is(err, ErrSignerShareRequired) {
			st.Locked = true
		}
	} else {
		m.clearSeeds()
		m.securityFastCache.Store(nil)
		m.vaultVersion = 0
	}
	if !m.securityEnabled {
		m.mu.Unlock()
		return st, nil
	}
	status := m.securityStatus
	hasIncident := m.securityIncident != nil
	canReadPersisted := len(m.securityKey) == 32 && (st.Ready || st.Locked || raw == "")
	if raw != "" && !st.Ready && !st.Locked {
		status = unavailableSecurityStatus("vault_unavailable")
	}
	var cachedVer string
	var cachedStatus SecurityStatus
	startEpoch := m.securityEpoch
	if canReadPersisted && !hasIncident {
		if entry := m.securityStatusCache.Load(); entry != nil && entry.version != "" {
			cachedVer, cachedStatus = entry.version, entry.status
		} else if fast := m.securityFastCache.Load(); fast != nil && fast.metadata.securityVersion != "" {
			cachedVer, cachedStatus = fast.metadata.securityVersion, fast.status
		}
	}
	m.mu.Unlock()

	if canReadPersisted && !hasIncident {
		var (
			persistedRead bool
			rowMissing    bool
			rowVer        string
		)
		if cachedVer != "" {
			var ver string
			verErr := db.QueryRowContext(ctx, securityRowVersionQuery, settingSecurity).Scan(&ver)
			switch {
			case verErr == nil && ver != "" && ver == cachedVer:
				status = cachedStatus
				persistedRead = true
				rowVer = ver
			case errors.Is(verErr, sql.ErrNoRows):
				rowMissing = true
			}
		}
		if !persistedRead && !rowMissing {
			var securityRaw string
			readErr := db.QueryRowContext(ctx, securityRowValueAndVersionQuery, settingSecurity).Scan(&securityRaw, &rowVer)
			switch {
			case readErr == nil:
				m.mu.Lock()
				state, decErr := m.decodeSecurityReadOnly(securityRaw)
				m.mu.Unlock()
				switch {
				case decErr == nil:
					status = securityView(state)
					persistedRead = true
				case errors.Is(decErr, ErrIncompatibleSecuritySchema):
					status = unavailableSecurityStatus("security_schema_incompatible")
				default:
					status = unavailableSecurityStatus("security_snapshot_authentication_failed")
				}
			case errors.Is(readErr, sql.ErrNoRows):
				rowMissing = true
			default:
				status = unavailableSecurityStatus("security_unavailable")
			}
		}

		m.mu.Lock()
		if rowMissing {
			if st.Ready || m.securityRegistered || m.securityStatus.Initialized {
				status = unavailableSecurityStatus("security_snapshot_missing")
			} else {
				// Brand-new empty DB or uninitialized v3 sealed vault before
				// the first worker CheckSecurity writes crypto.wallet.security.v1.
				status = SecurityStatus{Enabled: true}
			}
		}
		if m.securityEpoch != startEpoch {
			// Another goroutine updated or invalidated security state while
			// Status() queried PG; never overwrite m.securityStatus or
			// securityStatusCache with a stale snapshot.
			if m.securityIncident != nil || m.securityStatus.Locked {
				status = m.securityStatus
			} else if !status.Locked && m.localIncompatibleReason != "" {
				status = unavailableSecurityStatus(m.localIncompatibleReason)
			} else if !status.Locked && m.securityStatus.Initialized {
				status = m.securityStatus
			}
		} else {
			if m.securityIncident != nil {
				status = m.securityStatus
			} else if !status.Locked && m.localIncompatibleReason != "" {
				status = unavailableSecurityStatus(m.localIncompatibleReason)
			} else if persistedRead {
				m.securityStatus = status
				m.securityEpoch++
				if rowVer != "" {
					m.securityStatusCache.Store(&securityStatusCacheEntry{version: rowVer, status: status})
				}
			} else {
				m.securityStatusCache.Store(nil)
			}
		}
		baseEnabled := m.enabled && (m.destination != "" || m.solanaDestination != "" || m.forwarderEnabled)
		st.Security = &status
		st.Enabled = baseEnabled && status.Initialized && !status.Locked
		m.mu.Unlock()
		return st, nil
	}

	m.mu.Lock()
	if m.securityIncident != nil {
		status = m.securityStatus
	} else if !status.Locked && m.localIncompatibleReason != "" {
		status = unavailableSecurityStatus(m.localIncompatibleReason)
	}
	baseEnabled := m.enabled && (m.destination != "" || m.solanaDestination != "" || m.forwarderEnabled)
	st.Security = &status
	st.Enabled = baseEnabled && status.Initialized && !status.Locked
	m.mu.Unlock()
	return st, nil
}

// Initialize installs two independent seeds exactly once. Existing ciphertext,
// including the legacy format, is never replaced through initialization.
func (m *Manager) Initialize(ctx context.Context, depositMnemonic, hotMnemonic string) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	err := m.initialize(ctx, depositMnemonic, hotMnemonic)
	if err != nil {
		return m.denied(ctx, "wallet_init", err)
	}
	return nil
}

func (m *Manager) initialize(ctx context.Context, depositMnemonic, hotMnemonic string) error {
	if m.cipher == nil {
		return ErrVaultUnavailable
	}
	tx, err := m.beginVaultTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	raw, err := readVault(ctx, tx, true)
	if err != nil {
		return err
	}
	if raw != "" {
		return ErrSeedReplacement
	}
	contents := &vaultContents{Deposit: normalizeMnemonic(depositMnemonic), Hot: normalizeMnemonic(hotMnemonic)}
	defer func() { contents.Deposit, contents.Hot = "", "" }()
	deposit, hot, err := contentsDerivers(contents)
	if err != nil {
		return err
	}
	defer clear(deposit.seed)
	defer clear(hot.seed)
	if err := validateDepositAddresses(ctx, tx, deposit); err != nil {
		return err
	}
	if m.vaultVersion == 3 {
		// Public gas-wallet addresses let admin status pages keep working while
		// the vault is locked; a v2 vault does not need them yet.
		if err := m.persistHotAddresses(ctx, tx, hot); err != nil {
			return err
		}
	}
	sealed, err := m.sealContents(contents.Deposit, contents.Hot)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
        ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, settingVault, sealed); err != nil {
		return ErrVaultUnavailable
	}
	if err := writeAudit(ctx, tx, auditEntry{op: "wallet_init", result: "ok"}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		m.clearSeeds()
		return ErrVaultUnavailable
	}
	m.configured = true
	return m.refreshContents(sealed)
}

// Derive returns deposit addresses using the former signer's BIP44 paths.
func (m *Manager) Derive(ctx context.Context, start, count uint32) ([]addresses.Derived, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if count == 0 || count > 500 || start >= 1<<31 || uint64(start)+uint64(count) > 1<<31 {
		return nil, m.denied(ctx, "derive", errors.New("derivation count must be 1-500 within nonhardened index range"))
	}
	storeTx, err := m.currentVaultTx(ctx)
	if err != nil {
		return nil, m.denied(ctx, "derive", err)
	}
	defer func() { _ = storeTx.Rollback() }()
	if err := m.checkSecurityInTx(ctx, storeTx); err != nil {
		_ = storeTx.Rollback()
		return nil, m.denied(ctx, "derive", err)
	}
	out := make([]addresses.Derived, 0, count)
	for i := uint32(0); i < count; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		index := start + i
		_, evm, err := m.deposit.EVMKey(index)
		if err != nil {
			return nil, errors.New("deposit address derivation failed")
		}
		solKey, sol, err := m.deposit.SolanaKey(index)
		clear(solKey)
		if err != nil {
			return nil, errors.New("deposit address derivation failed")
		}
		out = append(out, addresses.Derived{Index: int64(index), EVM: evm.Hex(), Solana: sol.String()})
	}
	if err := writeAudit(ctx, storeTx, auditEntry{op: "derive", index: start, amount: strconv.FormatUint(uint64(count), 10), result: "ok"}); err != nil {
		return nil, err
	}
	if err := storeTx.Commit(); err != nil {
		return nil, ErrAuditUnavailable
	}
	return out, nil
}

// HotAddresses returns public addresses at index zero from the independent seed.
func (m *Manager) HotAddresses(ctx context.Context) (*HotAddress, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	storeTx, err := m.currentVaultTx(ctx)
	if err != nil {
		if errors.Is(err, ErrSignerShareRequired) {
			if cached, ok := m.cachedHotAddresses(ctx); ok {
				return cached, nil
			}
		}
		return nil, m.denied(ctx, "hot_address", err)
	}
	defer func() { _ = storeTx.Rollback() }()
	_, evm, err := m.hot.EVMKey(0)
	if err != nil {
		return nil, errors.New("hot address derivation failed")
	}
	solKey, sol, err := m.hot.SolanaKey(0)
	clear(solKey)
	if err != nil {
		return nil, errors.New("hot address derivation failed")
	}
	if err := writeAudit(ctx, storeTx, auditEntry{op: "hot_address", result: "ok"}); err != nil {
		return nil, err
	}
	if err := storeTx.Commit(); err != nil {
		return nil, ErrAuditUnavailable
	}
	return &HotAddress{EVM: evm.Hex(), Solana: sol.String()}, nil
}

// Called only with mu held. The shared row lock prevents a concurrent import
// from committing between the fingerprint check and the returned address/signature.
// On failure rollback completes before the caller requests a separate audit.
func (m *Manager) currentVaultTx(ctx context.Context) (*sql.Tx, error) {
	if m.db == nil {
		return nil, ErrVaultUnavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, ErrVaultUnavailable
	}
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1 FOR SHARE`, settingVault).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		m.clearSeeds()
		err = ErrWalletNotConfigured
	} else if err != nil {
		err = ErrVaultUnavailable
	} else {
		err = m.refreshContents(raw)
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

// Called with mu held and (for signing/derivation) the ciphertext row locked.
// A concurrent managed-seed update is loaded before any key is used.
func (m *Manager) refreshContents(raw string) error {
	if raw == "" {
		m.clearSeeds()
		m.vaultVersion = 0
		return ErrWalletNotConfigured
	}
	version := vaultVersion(raw)
	if version == 0 {
		m.clearSeeds()
		return ErrVaultUnavailable
	}
	m.vaultVersion = version
	if version == 3 && !m.dataKeyUsable() {
		m.clearSeeds()
		return ErrSignerShareRequired
	}
	if m.ready() && sha256.Sum256([]byte(raw)) == m.vaultFingerprint {
		return nil
	}
	m.clearSeeds()
	contents, err := m.openContents(raw)
	if err != nil {
		return err
	}
	defer func() { contents.Deposit, contents.Hot = "", "" }()
	deposit, hot, err := contentsDerivers(contents)
	if err != nil {
		return err
	}
	m.deposit, m.hot = deposit, hot
	m.vaultFingerprint = sha256.Sum256([]byte(raw))
	m.configured = true
	m.securityRegistered = contents.SecurityVersion >= 1
	return nil
}

func normalizeMnemonic(mnemonic string) string { return strings.Join(strings.Fields(mnemonic), " ") }

func contentsDerivers(c *vaultContents) (*Deriver, *Deriver, error) {
	deposit, err := NewDeriver(c.Deposit)
	if err != nil {
		return nil, nil, errors.New("encrypted vault must contain two valid independent mnemonics")
	}
	hot, err := NewDeriver(c.Hot)
	if err != nil {
		clear(deposit.seed)
		return nil, nil, errors.New("encrypted vault must contain two valid independent mnemonics")
	}
	if string(deposit.seed) == string(hot.seed) {
		clear(deposit.seed)
		clear(hot.seed)
		return nil, nil, errors.New("hot seed must differ from deposit seed")
	}
	return deposit, hot, nil
}
