package wallet

import (
	"cmp"
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/addresses"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/ethereum/go-ethereum/common"
)

const settingSecurity = "crypto.wallet.security.v1"

// securityRowVersionQuery probes only the heap tuple metadata of
// crypto.wallet.security.v1 without decompressing the ~2.66MB TOAST payload.
const securityRowVersionQuery = `SELECT COALESCE(updated_at::text || ':' || xmin::text, '') FROM settings WHERE key = $1`

// securityRowValueAndVersionQuery atomically fetches both the authenticated
// snapshot payload and its heap tuple version from the same PostgreSQL MVCC
// snapshot so cold-start and locked-state Status() calls can populate
// securityStatusCache without a cross-commit race.
const securityRowValueAndVersionQuery = `SELECT value, COALESCE(updated_at::text || ':' || xmin::text, '') FROM settings WHERE key = $1`

type securityStatusCacheEntry struct {
	version string
	status  SecurityStatus
}

// securityDigestVerifyInterval bounds how long CheckSecurity may rely on the
// lightweight metadata probe before forcing a full canonical SHA-256 digest
// query (catching rare in-place row tampering that keeps COUNT/MAX(id) and
// settings metadata unchanged).
var securityDigestVerifyInterval = 60 * time.Second

// securityFullVerifyInterval bounds how long CheckSecurity may rely on the
// read-first digest fast path before forcing a full FOR UPDATE snapshot scan.
var securityFullVerifyInterval = 5 * time.Minute

type rowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type securityMetadata struct {
	vaultVersion     string
	securityVersion  string
	poolCount        int64
	poolMaxID        int64
	assignmentsCount int64
	assignmentsMaxID int64
}

type securityAddressDigest struct {
	poolSHA256        string
	assignmentsSHA256 string
}

type securityFullDigest struct {
	vaultSHA256    string
	securitySHA256 string
	addresses      securityAddressDigest
}

type securityFastCacheEntry struct {
	metadata         securityMetadata
	digest           securityFullDigest
	status           SecurityStatus
	seedless         bool
	digestVerifiedAt time.Time
	fullVerifiedAt   time.Time
}

// securityMetadataQuery probes lightweight version/cardinality signals without
// reading settings.value (avoiding ~2.66MB TOAST decompression) and without
// scanning/sorting/hashing address rows. settings.xmin catches even raw SQL
// updates that leave updated_at untouched; COUNT/MAX(id) catch inserts and
// deletes immediately. In-place address edits or swaps are still caught by
// securityDigestQuery every securityDigestVerifyInterval.
const securityMetadataQuery = `SELECT
	COALESCE((SELECT updated_at::text || ':' || xmin::text FROM settings WHERE key = $1), ''),
	COALESCE((SELECT updated_at::text || ':' || xmin::text FROM settings WHERE key = $2), ''),
	COALESCE((SELECT COUNT(*)::bigint FROM crypto_address_pool), 0),
	COALESCE((SELECT MAX(id)::bigint FROM crypto_address_pool), 0),
	COALESCE((SELECT COUNT(*)::bigint FROM deposit_addresses), 0),
	COALESCE((SELECT MAX(id)::bigint FROM deposit_addresses), 0)`

// securityDigestQuery computes canonical SHA-256 digests inside PostgreSQL for:
//   - the vault ciphertext setting,
//   - the authenticated security snapshot setting,
//   - every row, identity column, and forwarder metadata column of crypto_address_pool, and
//   - every row and identity column of deposit_addresses.
//
// Each row uses length-prefixed fields in deterministic C-collation order matching
// computeAddressDigest in Go byte-for-byte, so in-place address or forwarder
// metadata tampering (address_kind, forwarder_salt, forwarder_hub,
// forwarder_init_code_hash) or swapping assignments between rows changes the
// digest immediately while still returning only four 64-byte hex strings (zero
// Go row allocations on steady state). This digest is strictly in-memory and is
// never persisted into crypto.wallet.security.v1.
const securityDigestQuery = `SELECT
	COALESCE((SELECT encode(sha256(convert_to(value, 'UTF8')), 'hex') FROM settings WHERE key = $1), ''),
	COALESCE((SELECT encode(sha256(convert_to(value, 'UTF8')), 'hex') FROM settings WHERE key = $2), ''),
	(SELECT encode(sha256(convert_to(COALESCE(string_agg(
		id::text || ':' || derivation_index::text || ':' ||
		octet_length(chain_family)::text || ':' || chain_family || ':' ||
		octet_length(CASE WHEN chain_family = 'evm' THEN lower(address) ELSE address END)::text || ':' ||
		CASE WHEN chain_family = 'evm' THEN lower(address) ELSE address END || ':' ||
		octet_length(COALESCE(address_kind, 'hd_eoa'))::text || ':' || COALESCE(address_kind, 'hd_eoa') || ':' ||
		octet_length(COALESCE(forwarder_salt, ''))::text || ':' || COALESCE(forwarder_salt, '') || ':' ||
		octet_length(COALESCE(forwarder_hub, ''))::text || ':' || COALESCE(forwarder_hub, '') || ':' ||
		octet_length(COALESCE(forwarder_init_code_hash, ''))::text || ':' || COALESCE(forwarder_init_code_hash, ''),
		E'\n' ORDER BY
			id ASC,
			derivation_index ASC,
			chain_family COLLATE "C" ASC,
			(CASE WHEN chain_family = 'evm' THEN lower(address) ELSE address END) COLLATE "C" ASC
	), ''), 'UTF8')), 'hex') FROM crypto_address_pool),
	(SELECT encode(sha256(convert_to(COALESCE(string_agg(
		id::text || ':' || user_id::text || ':' || derivation_index::text || ':' ||
		octet_length(CASE WHEN chain IN ('ethereum','bsc','polygon','plasma','arbitrum','base','xlayer') THEN 'evm' ELSE chain END)::text || ':' ||
		CASE WHEN chain IN ('ethereum','bsc','polygon','plasma','arbitrum','base','xlayer') THEN 'evm' ELSE chain END || ':' ||
		octet_length(CASE WHEN chain IN ('ethereum','bsc','polygon','plasma','arbitrum','base','xlayer') THEN lower(address) ELSE address END)::text || ':' ||
		CASE WHEN chain IN ('ethereum','bsc','polygon','plasma','arbitrum','base','xlayer') THEN lower(address) ELSE address END,
		E'\n' ORDER BY
			id ASC,
			user_id ASC,
			derivation_index ASC,
			(CASE WHEN chain IN ('ethereum','bsc','polygon','plasma','arbitrum','base','xlayer') THEN 'evm' ELSE chain END) COLLATE "C" ASC,
			(CASE WHEN chain IN ('ethereum','bsc','polygon','plasma','arbitrum','base','xlayer') THEN lower(address) ELSE address END) COLLATE "C" ASC
	), ''), 'UTF8')), 'hex') FROM deposit_addresses)`

type poolForwarderMeta struct {
	AddressKind  string
	Salt         string
	Hub          string
	InitCodeHash string
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func computeAddressDigest(assignments, pool map[string]addressSnapshot, poolMeta ...map[string]poolForwarderMeta) securityAddressDigest {
	var metaByKey map[string]poolForwarderMeta
	if len(poolMeta) > 0 {
		metaByKey = poolMeta[0]
	}
	poolRows := make([]addressSnapshot, 0, len(pool))
	for _, row := range pool {
		poolRows = append(poolRows, row)
	}
	slices.SortFunc(poolRows, func(a, b addressSnapshot) int {
		return cmp.Or(
			cmp.Compare(a.ID, b.ID),
			cmp.Compare(a.Index, b.Index),
			cmp.Compare(a.Family, b.Family),
			cmp.Compare(a.Address, b.Address),
		)
	})
	poolHash := sha256.New()
	for i, row := range poolRows {
		if i > 0 {
			_, _ = poolHash.Write([]byte{'\n'})
		}
		meta := metaByKey[poolSnapshotKey(row.Index, row.Family)]
		kind := meta.AddressKind
		if kind == "" {
			kind = addresses.AddressKindHDEOA
		}
		_, _ = fmt.Fprintf(poolHash, "%d:%d:%d:%s:%d:%s:%d:%s:%d:%s:%d:%s:%d:%s",
			row.ID, row.Index,
			len(row.Family), row.Family,
			len(row.Address), row.Address,
			len(kind), kind,
			len(meta.Salt), meta.Salt,
			len(meta.Hub), meta.Hub,
			len(meta.InitCodeHash), meta.InitCodeHash)
	}

	assignRows := make([]addressSnapshot, 0, len(assignments))
	for _, row := range assignments {
		assignRows = append(assignRows, row)
	}
	slices.SortFunc(assignRows, func(a, b addressSnapshot) int {
		return cmp.Or(
			cmp.Compare(a.ID, b.ID),
			cmp.Compare(a.UserID, b.UserID),
			cmp.Compare(a.Index, b.Index),
			cmp.Compare(a.Family, b.Family),
			cmp.Compare(a.Address, b.Address),
		)
	})
	assignHash := sha256.New()
	for i, row := range assignRows {
		if i > 0 {
			_, _ = assignHash.Write([]byte{'\n'})
		}
		_, _ = fmt.Fprintf(assignHash, "%d:%d:%d:%d:%s:%d:%s",
			row.ID, row.UserID, row.Index, len(row.Family), row.Family, len(row.Address), row.Address)
	}

	return securityAddressDigest{
		poolSHA256:        hex.EncodeToString(poolHash.Sum(nil)),
		assignmentsSHA256: hex.EncodeToString(assignHash.Sum(nil)),
	}
}

func addressSnapshotMetadata(assignments, pool map[string]addressSnapshot) (poolCount, poolMaxID, assignmentsCount, assignmentsMaxID int64) {
	poolCount = int64(len(pool))
	for _, row := range pool {
		if row.ID > poolMaxID {
			poolMaxID = row.ID
		}
	}
	assignmentsCount = int64(len(assignments))
	for _, row := range assignments {
		if row.ID > assignmentsMaxID {
			assignmentsMaxID = row.ID
		}
	}
	return poolCount, poolMaxID, assignmentsCount, assignmentsMaxID
}

func querySecurityMetadata(ctx context.Context, q rowQueryer) (securityMetadata, error) {
	var meta securityMetadata
	err := q.QueryRowContext(ctx, securityMetadataQuery, settingVault, settingSecurity).Scan(
		&meta.vaultVersion,
		&meta.securityVersion,
		&meta.poolCount,
		&meta.poolMaxID,
		&meta.assignmentsCount,
		&meta.assignmentsMaxID,
	)
	return meta, err
}

func querySnapshotMetadata(ctx context.Context, q rowQueryer, assignments, pool map[string]addressSnapshot) (securityMetadata, error) {
	meta, err := querySecurityMetadata(ctx, q)
	if err != nil {
		return securityMetadata{}, err
	}
	// Derive address counts/maxima from the verified snapshot rows rather than
	// the separate READ COMMITTED query so concurrent address allocations cannot
	// land in cached metadata without being covered by the cached digest.
	meta.poolCount, meta.poolMaxID, meta.assignmentsCount, meta.assignmentsMaxID = addressSnapshotMetadata(assignments, pool)
	return meta, nil
}

func querySecurityDigest(ctx context.Context, db *sql.DB) (securityFullDigest, error) {
	var d securityFullDigest
	err := db.QueryRowContext(ctx, securityDigestQuery, settingVault, settingSecurity).Scan(
		&d.vaultSHA256,
		&d.securitySHA256,
		&d.addresses.poolSHA256,
		&d.addresses.assignmentsSHA256,
	)
	return d, err
}

func (m *Manager) now() time.Time {
	if m != nil && m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

func (m *Manager) invalidateSecurityCacheLocked() {
	m.securityEpoch++
	m.securityFastCache.Store(nil)
	m.securityStatusCache.Store(nil)
	m.decodedSecurityHash = [32]byte{}
	m.decodedSecurityState = nil
}

func (m *Manager) failClosedIncompatibleLocked() {
	m.invalidateSecurityCacheLocked()
	m.revokeSigningGrants()
	m.localIncompatibleReason = "security_schema_incompatible"
	m.securityStatus = unavailableSecurityStatus("security_schema_incompatible")
}

// ErrSecurityLocked means both signing and new deposit addresses are suspended.
var ErrSecurityLocked = errors.New("wallet security lock is active; operator review is required")

// ErrIncompatibleSecuritySchema means shared PostgreSQL holds a newer security
// snapshot version or address_kind that this binary does not recognize.
// Callers must fail closed locally without poisoning shared PostgreSQL state.
var ErrIncompatibleSecuritySchema = errors.New("wallet security schema or address_kind requires a newer binary")

// SecurityStatus describes the persistent incident gate without revealing keys.
type SecurityStatus struct {
	Enabled        bool   `json:"enabled"`
	Initialized    bool   `json:"initialized"`
	Locked         bool   `json:"locked"`
	DepositsPaused bool   `json:"deposits_paused"`
	Reason         string `json:"reason,omitempty"`
	LockedAt       string `json:"locked_at,omitempty"`
	AlertPending   bool   `json:"alert_pending"`
}

type addressSnapshot struct {
	ID      int64  `json:"id"`
	UserID  int64  `json:"user_id,omitempty"`
	Family  string `json:"family"`
	Index   int64  `json:"index"`
	Address string `json:"address"`
}

type securityIncident struct{ reason, chain, txHash string }

type securityState struct {
	Version       int                              `json:"version"`
	Assignments   map[string]addressSnapshot       `json:"assignments"`
	Pool          map[string]addressSnapshot       `json:"pool"`
	Locked        bool                             `json:"locked"`
	Reason        string                           `json:"reason,omitempty"`
	LockedAt      string                           `json:"locked_at,omitempty"`
	Alerted       bool                             `json:"alerted"`
	IncidentChain string                           `json:"incident_chain,omitempty"`
	IncidentTx    string                           `json:"incident_tx,omitempty"`
	Acknowledged  map[string]bool                  `json:"acknowledged,omitempty"`
	Legacy        map[string]transferAuthorization `json:"legacy,omitempty"`
}

type authenticatedSecurityState struct {
	Payload json.RawMessage `json:"payload"`
	MAC     string          `json:"mac"`
}

func newSecurityKey(masterHex string) []byte {
	master, err := hex.DecodeString(masterHex)
	if err != nil || len(master) != 32 {
		clear(master)
		return nil
	}
	defer clear(master)
	key, err := hkdf.Key(sha256.New, master, nil, "sub2api/crypto-wallet/security-snapshot/v1", 32)
	if err != nil {
		return nil
	}
	return key
}

// EnableSecurityMonitoring activates the production guard. Direct wallet unit
// fixtures may omit it; the production cryptopay facade always enables it.
func (m *Manager) EnableSecurityMonitoring() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.securityEnabled = true
	m.securityStatus.Enabled = true
}

func emptySecurityState() *securityState {
	return &securityState{Version: 1, Assignments: map[string]addressSnapshot{}, Pool: map[string]addressSnapshot{}, Acknowledged: map[string]bool{}, Legacy: map[string]transferAuthorization{}}
}

func (m *Manager) encodeSecurity(state *securityState) (string, error) {
	if len(m.securityKey) != 32 {
		return "", ErrVaultUnavailable
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(payload) > 16<<20 {
		return "", ErrVaultUnavailable
	}
	mac := hmac.New(sha256.New, m.securityKey)
	_, err = mac.Write(payload)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(authenticatedSecurityState{Payload: payload, MAC: hex.EncodeToString(mac.Sum(nil))})
	return string(data), err
}

func (m *Manager) decodeSecurity(raw string) (*securityState, error) {
	if len(m.securityKey) != 32 || len(raw) > 16<<20 {
		return nil, ErrSecurityLocked
	}
	var envelope authenticatedSecurityState
	if json.Unmarshal([]byte(raw), &envelope) != nil {
		return nil, ErrSecurityLocked
	}
	got, err := hex.DecodeString(envelope.MAC)
	if err != nil {
		return nil, ErrSecurityLocked
	}
	mac := hmac.New(sha256.New, m.securityKey)
	_, err = mac.Write(envelope.Payload)
	if err != nil {
		return nil, ErrSecurityLocked
	}
	if !hmac.Equal(got, mac.Sum(nil)) {
		return nil, ErrSecurityLocked
	}
	var state securityState
	if json.Unmarshal(envelope.Payload, &state) != nil {
		return nil, ErrSecurityLocked
	}
	if state.Version > 1 {
		// HMAC already passed with our installation masterKey, so a higher
		// schema version was written by a newer binary rather than tampered.
		return nil, fmt.Errorf("%w: snapshot version %d", ErrIncompatibleSecuritySchema, state.Version)
	}
	if state.Version != 1 || state.Assignments == nil || state.Pool == nil {
		return nil, ErrSecurityLocked
	}
	if state.Acknowledged == nil {
		state.Acknowledged = map[string]bool{}
	}
	if state.Legacy == nil {
		state.Legacy = map[string]transferAuthorization{}
	}
	return &state, nil
}

// decodeSecurityReadOnly verifies and decodes raw, reusing the cached read-only
// securityState when the raw envelope SHA-256 matches. Callers MUST hold m.mu
// and MUST NOT mutate the returned state.
func (m *Manager) decodeSecurityReadOnly(raw string) (*securityState, error) {
	if len(m.securityKey) != 32 || len(raw) > 16<<20 {
		return nil, ErrSecurityLocked
	}
	sum := sha256.Sum256([]byte(raw))
	if m.decodedSecurityState != nil && m.decodedSecurityHash == sum {
		return m.decodedSecurityState, nil
	}
	state, err := m.decodeSecurity(raw)
	if err != nil {
		return nil, err
	}
	m.decodedSecurityHash = sum
	m.decodedSecurityState = state
	return state, nil
}

func (m *Manager) loadSecurityRaw(ctx context.Context, tx *sql.Tx, lock string) (*securityState, string, bool, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1 `+lock, settingSecurity).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, ErrVaultUnavailable
	}
	state, err := m.decodeSecurity(raw)
	return state, raw, true, err
}

func (m *Manager) loadSecurity(ctx context.Context, tx *sql.Tx, lock string) (*securityState, bool, error) {
	state, _, found, err := m.loadSecurityRaw(ctx, tx, lock)
	return state, found, err
}

func (m *Manager) loadSecurityReadOnly(ctx context.Context, tx *sql.Tx, lock string) (*securityState, bool, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1 `+lock, settingSecurity).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, ErrVaultUnavailable
	}
	state, err := m.decodeSecurityReadOnly(raw)
	return state, true, err
}

func (m *Manager) storeSecurityRaw(ctx context.Context, tx *sql.Tx, state *securityState) (string, error) {
	m.invalidateSecurityCacheLocked()
	raw, err := m.encodeSecurity(state)
	if err != nil {
		return "", ErrVaultUnavailable
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES($1,$2,NOW()) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value,updated_at=NOW()`, settingSecurity, raw)
	if err != nil {
		return "", ErrVaultUnavailable
	}
	return raw, nil
}

func (m *Manager) storeSecurity(ctx context.Context, tx *sql.Tx, state *securityState) error {
	_, err := m.storeSecurityRaw(ctx, tx, state)
	return err
}

func securityView(state *securityState) SecurityStatus {
	return SecurityStatus{Enabled: true, Initialized: true, Locked: state.Locked, DepositsPaused: state.Locked, Reason: state.Reason, LockedAt: state.LockedAt, AlertPending: state.Locked && !state.Alerted}
}

func unavailableSecurityStatus(reason string) SecurityStatus {
	return SecurityStatus{Enabled: true, Locked: true, DepositsPaused: true, Reason: reason, AlertPending: true}
}

func snapshotKey(userID int64, family string) string { return fmt.Sprintf("%d:%s", userID, family) }
func rotatedSnapshotKey(userID int64, family string, id int64) string {
	return fmt.Sprintf("%d:%s:%d", userID, family, id)
}
func poolSnapshotKey(index int64, family string) string { return fmt.Sprintf("%s:%d", family, index) }

func isCanonicalEVMHexAddress(raw string) bool {
	if len(raw) != 42 || (!strings.HasPrefix(raw, "0x") && !strings.HasPrefix(raw, "0X")) {
		return false
	}
	if !common.IsHexAddress(raw) {
		return false
	}
	return common.HexToAddress(raw) != (common.Address{})
}

func isCanonicalBytes32Hex(raw string) bool {
	if len(raw) != 66 || (!strings.HasPrefix(raw, "0x") && !strings.HasPrefix(raw, "0X")) {
		return false
	}
	decoded, err := hex.DecodeString(raw[2:])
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

func (m *Manager) validatePoolForwarderMetadata(row addressSnapshot, meta poolForwarderMeta) error {
	kind := meta.AddressKind
	if kind == "" {
		kind = addresses.AddressKindHDEOA
	}
	switch kind {
	case addresses.AddressKindCreate2Forwarder:
		if row.ID <= 0 || row.Index < 0 || row.Index >= 1<<31 || row.Family != addresses.FamilyEVM {
			return errors.New("deposit_pool_derivation_mismatch")
		}
		if !isCanonicalEVMHexAddress(meta.Hub) || !isCanonicalBytes32Hex(meta.Salt) || !isCanonicalBytes32Hex(meta.InitCodeHash) {
			return errors.New("deposit_pool_derivation_mismatch")
		}
		expectedSalt := forwarder.SaltFromIndex(uint64(row.Index))
		if !strings.EqualFold(meta.Salt, expectedSalt.Hex()) {
			return errors.New("deposit_pool_derivation_mismatch")
		}
		hub := common.HexToAddress(meta.Hub)
		initHash := common.HexToHash(meta.InitCodeHash)
		predicted := forwarder.PredictDepositAddress(hub, expectedSalt, initHash)
		if !strings.EqualFold(predicted.Hex(), row.Address) {
			return errors.New("deposit_pool_derivation_mismatch")
		}
		if m.forwarderAddressValidator == nil || !m.forwarderAddressValidator(row.Index, row.Address) {
			return errors.New("deposit_pool_derivation_mismatch")
		}
		return nil
	case addresses.AddressKindHDEOA:
		if meta.Salt != "" || meta.Hub != "" || meta.InitCodeHash != "" {
			return errors.New("deposit_pool_derivation_mismatch")
		}
		// Catch DB-level address_kind downgrade (create2_forwarder -> hd_eoa)
		// even in seedless locked-vault mode without needing HD seeds.
		if row.Family == addresses.FamilyEVM && row.Index >= 0 &&
			m.forwarderAddressValidator != nil && m.forwarderAddressValidator(row.Index, row.Address) {
			return errors.New("deposit_pool_derivation_mismatch")
		}
		return nil
	default:
		return errors.New("deposit_pool_derivation_mismatch")
	}
}

func (m *Manager) validateForwarderSnapshotAddress(row addressSnapshot) error {
	if row.ID <= 0 || row.Index < 0 || row.Index >= 1<<31 || row.Family != addresses.FamilyEVM {
		return ErrDepositSeedMismatch
	}
	if m.forwarderAddressValidator != nil && m.forwarderAddressValidator(row.Index, row.Address) {
		return nil
	}
	return ErrDepositSeedMismatch
}

func (m *Manager) validateSnapshotAddress(row addressSnapshot, isForwarder bool) error {
	if row.ID <= 0 || row.Index < 0 || row.Index >= 1<<31 {
		return ErrDepositSeedMismatch
	}
	if isForwarder {
		return m.validateForwarderSnapshotAddress(row)
	}
	switch row.Family {
	case addresses.FamilyEVM:
		if m.deposit != nil {
			_, address, err := m.deposit.EVMKey(uint32(row.Index))
			if err == nil && strings.EqualFold(address.Hex(), row.Address) {
				return nil
			}
		}
		return ErrDepositSeedMismatch
	case addresses.FamilySolana:
		if m.deposit == nil {
			return ErrDepositSeedMismatch
		}
		key, address, err := m.deposit.SolanaKey(uint32(row.Index))
		clear(key)
		if err != nil || address.String() != row.Address {
			return ErrDepositSeedMismatch
		}
	default:
		return ErrDepositSeedMismatch
	}
	return nil
}

type loadedAddressSnapshots struct {
	assignments     map[string]addressSnapshot
	pool            map[string]addressSnapshot
	poolMeta        map[string]poolForwarderMeta
	forwarderAssign map[string]bool
	forwarderPool   map[string]bool
}

func loadAddressSnapshots(ctx context.Context, tx *sql.Tx) (*loadedAddressSnapshots, error) {
	rows, err := tx.QueryContext(ctx, `SELECT 'pool', id, 0, chain_family, derivation_index, address,
			COALESCE(address_kind, 'hd_eoa'),
			COALESCE(forwarder_salt, ''),
			COALESCE(forwarder_hub, ''),
			COALESCE(forwarder_init_code_hash, '')
		FROM crypto_address_pool
		UNION ALL SELECT 'assignment', d.id, d.user_id,
			CASE WHEN d.chain IN ('ethereum','bsc','polygon','plasma','arbitrum','base','xlayer') THEN 'evm' ELSE d.chain END,
			d.derivation_index, d.address,
			COALESCE(p.address_kind, 'hd_eoa'),
			COALESCE(p.forwarder_salt, ''),
			COALESCE(p.forwarder_hub, ''),
			COALESCE(p.forwarder_init_code_hash, '')
		FROM deposit_addresses d
		LEFT JOIN crypto_address_pool p
			ON p.chain_family = CASE WHEN d.chain IN ('ethereum','bsc','polygon','plasma','arbitrum','base','xlayer') THEN 'evm' ELSE d.chain END
			AND p.derivation_index = d.derivation_index`)
	if err != nil {
		return nil, ErrVaultUnavailable
	}
	defer func() { _ = rows.Close() }()
	loaded := &loadedAddressSnapshots{
		assignments:     map[string]addressSnapshot{},
		pool:            map[string]addressSnapshot{},
		poolMeta:        map[string]poolForwarderMeta{},
		forwarderAssign: map[string]bool{},
		forwarderPool:   map[string]bool{},
	}
	type rawAssignRow struct {
		row   addressSnapshot
		isFwd bool
	}
	var rawAssigns []rawAssignRow
	for rows.Next() {
		if len(rawAssigns)+len(loaded.pool) > 100000 {
			return nil, ErrVaultUnavailable
		}
		var kind, addressKind, fwdSalt, fwdHub, fwdInitHash string
		var row addressSnapshot
		if rows.Scan(&kind, &row.ID, &row.UserID, &row.Family, &row.Index, &row.Address, &addressKind, &fwdSalt, &fwdHub, &fwdInitHash) != nil {
			return nil, ErrVaultUnavailable
		}
		if addressKind != "" && addressKind != addresses.AddressKindHDEOA && addressKind != addresses.AddressKindCreate2Forwarder {
			return nil, fmt.Errorf("%w: unknown address_kind %q", ErrIncompatibleSecuritySchema, addressKind)
		}
		isFwd := addressKind == addresses.AddressKindCreate2Forwarder
		if row.Family == addresses.FamilyEVM {
			row.Address = strings.ToLower(row.Address)
		}
		if kind == "pool" {
			key := poolSnapshotKey(row.Index, row.Family)
			if _, exists := loaded.pool[key]; exists {
				return nil, ErrDepositSeedMismatch
			}
			loaded.pool[key] = row
			loaded.poolMeta[key] = poolForwarderMeta{
				AddressKind:  addressKind,
				Salt:         fwdSalt,
				Hub:          fwdHub,
				InitCodeHash: fwdInitHash,
			}
			if isFwd {
				loaded.forwarderPool[key] = true
			}
		} else {
			rawAssigns = append(rawAssigns, rawAssignRow{row: row, isFwd: isFwd})
		}
	}
	if rows.Err() != nil {
		return nil, ErrVaultUnavailable
	}
	// Deterministic ordering by row.ID ASC preserves the canonical legacy key
	// ("<userID>:<family>") for each user's earliest row (matching existing
	// production HMAC snapshots byte-for-byte) while giving rotated rows
	// (e.g. Mode 1 -> Mode 3 upgrades) stable "<userID>:<family>:<id>" keys.
	slices.SortFunc(rawAssigns, func(a, b rawAssignRow) int {
		return cmp.Compare(a.row.ID, b.row.ID)
	})
	for _, item := range rawAssigns {
		row := item.row
		key := snapshotKey(row.UserID, row.Family)
		if _, exists := loaded.assignments[key]; exists {
			// Only EVM CREATE2 forwarder rotations (Mode 1 hd_eoa -> Mode 3
			// create2_forwarder, or Hub v1 -> v2 rotation) may add a second
			// row for the same (userID, family). Duplicate hd_eoa rows remain
			// forbidden so forged normalized chain rows can never hide mutation.
			if row.Family != addresses.FamilyEVM || !item.isFwd {
				return nil, ErrDepositSeedMismatch
			}
			key = rotatedSnapshotKey(row.UserID, row.Family, row.ID)
			if _, dup := loaded.assignments[key]; dup {
				return nil, ErrDepositSeedMismatch
			}
		}
		loaded.assignments[key] = row
		if item.isFwd {
			loaded.forwarderAssign[key] = true
		}
	}
	return loaded, nil
}

func (m *Manager) compareAddressSnapshot(state *securityState, loaded *loadedAddressSnapshots, verifyDerivation bool) error {
	assignments, pool := loaded.assignments, loaded.pool
	for key, old := range state.Assignments {
		if now, ok := assignments[key]; !ok || now != old {
			return errors.New("deposit_address_changed")
		}
	}
	for key, old := range state.Pool {
		if now, ok := pool[key]; !ok || now != old {
			return errors.New("deposit_pool_changed")
		}
	}
	owners := map[string]int64{}
	for key, row := range assignments {
		addressKey := row.Family + ":" + row.Address
		if owner, exists := owners[addressKey]; exists && owner != row.UserID {
			return errors.New("deposit_address_changed")
		}
		owners[addressKey] = row.UserID
		if row.UserID <= 0 {
			return errors.New("deposit_address_derivation_mismatch")
		}
		isFwd := loaded.forwarderAssign[key] || loaded.forwarderPool[poolSnapshotKey(row.Index, row.Family)]
		if !isFwd && row.Family == addresses.FamilyEVM && row.Index >= 0 &&
			m.forwarderAddressValidator != nil && m.forwarderAddressValidator(row.Index, row.Address) {
			return errors.New("deposit_address_derivation_mismatch")
		}
		if _, ok := state.Assignments[key]; !ok {
			if isFwd {
				// CREATE2 forwarder verification needs NO Shamir seed — always
				// verify cryptographically even in seedless (locked v3) mode!
				if err := m.validateForwarderSnapshotAddress(row); err != nil {
					return errors.New("deposit_address_derivation_mismatch")
				}
			} else if verifyDerivation {
				if err := m.validateSnapshotAddress(row, false); err != nil {
					return errors.New("deposit_address_derivation_mismatch")
				}
			} else {
				// In seedless (locked v3) mode, a newly assigned hd_eoa row is
				// legitimate ONLY when it came from an already-authenticated
				// pool row in state.Pool; block DB-forged hd_eoa insertions.
				poolRow, inAuthPool := state.Pool[poolSnapshotKey(row.Index, row.Family)]
				if !inAuthPool || poolRow.Family != row.Family || poolRow.Index != row.Index || poolRow.Address != row.Address {
					return errors.New("deposit_address_derivation_mismatch")
				}
			}
		}
	}
	for key, row := range pool {
		// Cryptographically verify forwarder metadata consistency on EVERY pool
		// row (both existing v2.5.39 rows and newly inserted rows), working even
		// in seedless locked-vault mode without modifying persisted JSON!
		if err := m.validatePoolForwarderMetadata(row, loaded.poolMeta[key]); err != nil {
			return err
		}
		if _, ok := state.Pool[key]; !ok {
			isFwd := loaded.forwarderPool[key]
			if isFwd {
				// Already cryptographically verified by validatePoolForwarderMetadata above.
				if err := m.validateForwarderSnapshotAddress(row); err != nil {
					return errors.New("deposit_pool_derivation_mismatch")
				}
			} else if verifyDerivation {
				if err := m.validateSnapshotAddress(row, false); err != nil {
					return errors.New("deposit_pool_derivation_mismatch")
				}
			} else {
				// Locked vault cannot legally derive new hd_eoa pool rows.
				return errors.New("deposit_pool_derivation_mismatch")
			}
		}
	}
	return nil
}

func (m *Manager) persistIncident(ctx context.Context, tx *sql.Tx, state *securityState, reason, chain, txHash string) error {
	m.localIncident(reason, chain, txHash)
	if m.SecurityObserverOnly() {
		return ErrSecurityLocked
	}
	if state == nil {
		state = emptySecurityState()
	}
	if !state.Locked {
		state.Locked = true
		state.Reason = m.securityIncident.reason
		state.LockedAt = m.securityStatus.LockedAt
		state.Alerted = false
		state.IncidentChain = m.securityIncident.chain
		state.IncidentTx = m.securityIncident.txHash
	}
	if err := m.storeSecurity(ctx, tx, state); err != nil {
		return err
	}
	if err := writeAudit(ctx, tx, auditEntry{op: "security_lock", result: "locked", reason: state.Reason}); err != nil {
		return err
	}
	registeredRaw := ""
	if !m.securityRegistered && (m.vaultVersion != 3 || m.dataKeyUsable()) {
		var raw string
		if tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1`, settingVault).Scan(&raw) != nil {
			return ErrVaultUnavailable
		}
		contents, err := m.openContents(raw)
		if err != nil {
			return err
		}
		contents.SecurityVersion = 1
		registeredRaw, err = m.sealVaultContents(*contents)
		contents.Deposit, contents.Hot = "", ""
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE settings SET value=$2,updated_at=NOW() WHERE key=$1`, settingVault, registeredRaw); err != nil {
			return ErrVaultUnavailable
		}
	}
	if err := tx.Commit(); err != nil {
		return ErrVaultUnavailable
	}
	if registeredRaw != "" {
		if err := m.refreshContents(registeredRaw); err != nil {
			return err
		}
	}
	m.securityStatus = securityView(state)
	m.securityIncident = nil
	m.securityEpoch++
	return ErrSecurityLocked
}

func (m *Manager) localIncident(reason, chain, txHash string) {
	m.invalidateSecurityCacheLocked()
	m.revokeSigningGrants()
	if m.securityIncident == nil {
		m.securityIncident = &securityIncident{reason, chain, txHash}
	}
	if !m.securityStatus.Locked {
		m.securityStatus = unavailableSecurityStatus(reason)
		m.securityStatus.LockedAt = time.Now().UTC().Format(time.RFC3339)
	}
}

// ObserveSecurityLock verifies persisted security state and local derivation
// invariants strictly read-only. It never acquires FOR UPDATE locks and never
// writes crypto.wallet.security.v1 or crypto_signer_audit. Any remote lock,
// local derivation mismatch, missing pin, or unrecognized schema/address_kind
// fails closed locally only.
func (m *Manager) ObserveSecurityLock(ctx context.Context) (SecurityStatus, error) {
	m.mu.Lock()
	if !m.securityEnabled {
		m.mu.Unlock()
		return SecurityStatus{}, nil
	}
	if m.db == nil || len(m.securityKey) != 32 {
		m.mu.Unlock()
		return unavailableSecurityStatus("security_unavailable"), ErrVaultUnavailable
	}
	db := m.db
	cached := m.securityFastCache.Load()
	now := m.now()
	currentSeedless := m.vaultVersion == 3 && !m.dataKeyUsable()
	canFastPath := m.securityIncident == nil &&
		m.localIncompatibleReason == "" &&
		!m.securityStatus.Locked &&
		m.securityStatus.Initialized &&
		cached != nil &&
		!cached.status.Locked &&
		cached.seedless == currentSeedless &&
		now.Sub(cached.fullVerifiedAt) < securityFullVerifyInterval
	m.mu.Unlock()

	if canFastPath {
		meta, metaErr := querySecurityMetadata(ctx, db)
		if metaErr != nil {
			m.securityFastCache.CompareAndSwap(cached, nil)
			if ctx.Err() != nil {
				return SecurityStatus{}, ErrVaultUnavailable
			}
		} else if now.Sub(cached.digestVerifiedAt) < securityDigestVerifyInterval &&
			meta == cached.metadata &&
			m.securityFastCache.Load() == cached {
			return cached.status, nil
		} else {
			digest, digestErr := querySecurityDigest(ctx, db)
			if digestErr == nil && digest == cached.digest && m.securityFastCache.Load() == cached {
				next := *cached
				next.metadata = meta
				next.digestVerifiedAt = now
				if m.securityFastCache.CompareAndSwap(cached, &next) {
					if meta.securityVersion != "" {
						m.mu.Lock()
						if m.securityFastCache.Load() == &next {
							m.securityStatusCache.Store(&securityStatusCacheEntry{version: meta.securityVersion, status: next.status})
						}
						m.mu.Unlock()
					}
					return next.status, nil
				}
			} else if digestErr != nil {
				m.securityFastCache.CompareAndSwap(cached, nil)
			}
			if ctx.Err() != nil {
				return SecurityStatus{}, ErrVaultUnavailable
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.securityEnabled {
		return SecurityStatus{}, nil
	}
	if m.db == nil || len(m.securityKey) != 32 {
		return unavailableSecurityStatus("security_unavailable"), ErrVaultUnavailable
	}
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SecurityStatus{}, ErrVaultUnavailable
	}
	defer func() { _ = tx.Rollback() }()
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1`, settingVault).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		m.invalidateSecurityCacheLocked()
		return SecurityStatus{Enabled: true}, ErrWalletNotConfigured
	}
	if err != nil {
		return SecurityStatus{}, ErrVaultUnavailable
	}
	seedless := false
	if err = m.refreshContents(raw); err != nil {
		if !errors.Is(err, ErrSignerShareRequired) {
			m.invalidateSecurityCacheLocked()
			return unavailableSecurityStatus("vault_unavailable"), err
		}
		seedless = true
	}
	state, securityRaw, found, err := m.loadSecurityRaw(ctx, tx, "")
	if err != nil {
		if errors.Is(err, ErrIncompatibleSecuritySchema) {
			m.failClosedIncompatibleLocked()
			return m.securityStatus, err
		}
		if errors.Is(err, ErrSecurityLocked) {
			m.localIncident("security_snapshot_authentication_failed", "", "")
			return m.securityStatus, ErrSecurityLocked
		}
		return SecurityStatus{}, err
	}
	if found && state.Locked {
		m.invalidateSecurityCacheLocked()
		m.revokeSigningGrants()
		m.securityStatus = securityView(state)
		return m.securityStatus, ErrSecurityLocked
	}
	if m.securityIncident != nil {
		return m.securityStatus, ErrSecurityLocked
	}
	if !found {
		if m.securityRegistered {
			m.localIncident("security_snapshot_missing", "", "")
			return m.securityStatus, ErrSecurityLocked
		}
		m.invalidateSecurityCacheLocked()
		return SecurityStatus{Enabled: true}, ErrVaultUnavailable
	}
	loaded, err := loadAddressSnapshots(ctx, tx)
	if err != nil {
		if errors.Is(err, ErrIncompatibleSecuritySchema) {
			m.failClosedIncompatibleLocked()
			return m.securityStatus, err
		}
		if errors.Is(err, ErrDepositSeedMismatch) {
			m.localIncident("deposit_address_derivation_mismatch", "", "")
			return m.securityStatus, ErrSecurityLocked
		}
		return SecurityStatus{}, err
	}
	if cmpErr := m.compareAddressSnapshot(state, loaded, !seedless); cmpErr != nil {
		m.localIncident(cmpErr.Error(), "", "")
		return m.securityStatus, ErrSecurityLocked
	}
	var meta securityMetadata
	if securityRaw != "" {
		var metaErr error
		meta, metaErr = querySnapshotMetadata(ctx, tx, loaded.assignments, loaded.pool)
		if metaErr != nil {
			return SecurityStatus{}, ErrVaultUnavailable
		}
	}
	m.localIncompatibleReason = ""
	m.securityStatus = securityView(state)
	m.securityEpoch++
	if securityRaw != "" {
		verifiedAt := m.now()
		m.decodedSecurityHash = sha256.Sum256([]byte(securityRaw))
		m.decodedSecurityState = state
		m.securityFastCache.Store(&securityFastCacheEntry{
			metadata: meta,
			digest: securityFullDigest{
				vaultSHA256:    sha256Hex(raw),
				securitySHA256: sha256Hex(securityRaw),
				addresses:      computeAddressDigest(loaded.assignments, loaded.pool, loaded.poolMeta),
			},
			status:           m.securityStatus,
			seedless:         seedless,
			digestVerifiedAt: verifiedAt,
			fullVerifiedAt:   verifiedAt,
		})
		if meta.securityVersion != "" {
			m.securityStatusCache.Store(&securityStatusCacheEntry{version: meta.securityVersion, status: m.securityStatus})
		}
	}
	return m.securityStatus, nil
}

// CheckSecurity validates persistent snapshots. It runs on a five-second
// scanner/background cadence, not on AI request hot paths. New rows are accepted
// only after deterministic derivation; changing/deleting an old row locks.
//
// Steady-state fast path: after a full FOR UPDATE verification succeeds, we
// cache the verified metadata (settings updated_at:xmin + address table
// count/max id) and SHA-256 digests in-process. Within
// securityDigestVerifyInterval, calls run only the lightweight metadata probe
// (no TOAST read, no string_agg/sha256). Metadata changes or periodic
// digest expiry run securityDigestQuery; any digest mismatch, error, local
// incident, or full-interval expiry falls through to the authoritative full
// FOR UPDATE check (fail-closed).
func (m *Manager) CheckSecurity(ctx context.Context) (SecurityStatus, error) {
	if m.SecurityObserverOnly() {
		return m.ObserveSecurityLock(ctx)
	}
	if err := mode.CheckWritable(); err != nil {
		return SecurityStatus{}, err
	}
	m.mu.Lock()
	if !m.securityEnabled {
		m.mu.Unlock()
		return SecurityStatus{}, nil
	}
	if m.db == nil || len(m.securityKey) != 32 {
		m.mu.Unlock()
		return unavailableSecurityStatus("security_unavailable"), ErrVaultUnavailable
	}
	db := m.db
	cached := m.securityFastCache.Load()
	now := m.now()
	currentSeedless := m.vaultVersion == 3 && !m.dataKeyUsable()
	canFastPath := m.securityIncident == nil &&
		m.localIncompatibleReason == "" &&
		!m.securityStatus.Locked &&
		m.securityStatus.Initialized &&
		cached != nil &&
		!cached.status.Locked &&
		cached.seedless == currentSeedless &&
		now.Sub(cached.fullVerifiedAt) < securityFullVerifyInterval
	m.mu.Unlock()

	if canFastPath {
		meta, metaErr := querySecurityMetadata(ctx, db)
		if metaErr != nil {
			m.securityFastCache.CompareAndSwap(cached, nil)
			if ctx.Err() != nil {
				return SecurityStatus{}, ErrVaultUnavailable
			}
		} else if now.Sub(cached.digestVerifiedAt) < securityDigestVerifyInterval &&
			meta == cached.metadata &&
			m.securityFastCache.Load() == cached {
			return cached.status, nil
		} else {
			digest, digestErr := querySecurityDigest(ctx, db)
			if digestErr == nil && digest == cached.digest && m.securityFastCache.Load() == cached {
				next := *cached
				next.metadata = meta
				next.digestVerifiedAt = now
				if m.securityFastCache.CompareAndSwap(cached, &next) {
					if meta.securityVersion != "" {
						m.mu.Lock()
						if m.securityFastCache.Load() == &next {
							m.securityStatusCache.Store(&securityStatusCacheEntry{version: meta.securityVersion, status: next.status})
						}
						m.mu.Unlock()
					}
					return next.status, nil
				}
			} else if digestErr != nil {
				m.securityFastCache.CompareAndSwap(cached, nil)
			}
			if ctx.Err() != nil {
				return SecurityStatus{}, ErrVaultUnavailable
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.securityEnabled {
		return SecurityStatus{}, nil
	}
	if m.db == nil || len(m.securityKey) != 32 {
		return unavailableSecurityStatus("security_unavailable"), ErrVaultUnavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return SecurityStatus{}, ErrVaultUnavailable
	}
	defer func() { _ = tx.Rollback() }()
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1 FOR UPDATE`, settingVault).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		m.invalidateSecurityCacheLocked()
		return SecurityStatus{Enabled: true}, ErrWalletNotConfigured
	}
	if err != nil {
		return SecurityStatus{}, ErrVaultUnavailable
	}
	seedless := false
	if err = m.refreshContents(raw); err != nil {
		if !errors.Is(err, ErrSignerShareRequired) {
			m.invalidateSecurityCacheLocked()
			return unavailableSecurityStatus("vault_unavailable"), err
		}
		// A locked v3 vault cannot derive addresses, but the durable snapshot
		// check must keep running or every deposit assignment would fail.
		seedless = true
	}
	state, securityRaw, found, err := m.loadSecurityRaw(ctx, tx, "FOR UPDATE")
	if err != nil {
		if errors.Is(err, ErrIncompatibleSecuritySchema) {
			m.failClosedIncompatibleLocked()
			return m.securityStatus, err
		}
		if !errors.Is(err, ErrSecurityLocked) {
			return SecurityStatus{}, err
		}
		err = m.persistIncident(ctx, tx, nil, "security_snapshot_authentication_failed", "", "")
		return m.securityStatus, err
	}
	if m.securityIncident != nil {
		i := m.securityIncident
		err = m.persistIncident(ctx, tx, state, i.reason, i.chain, i.txHash)
		return m.securityStatus, err
	}
	if !found {
		if m.securityRegistered {
			err = m.persistIncident(ctx, tx, nil, "security_snapshot_missing", "", "")
			return m.securityStatus, err
		}
		state = emptySecurityState()
	}
	if state.Locked {
		m.invalidateSecurityCacheLocked()
		m.securityStatus = securityView(state)
		return m.securityStatus, ErrSecurityLocked
	}
	loaded, err := loadAddressSnapshots(ctx, tx)
	if err != nil {
		if errors.Is(err, ErrIncompatibleSecuritySchema) {
			m.failClosedIncompatibleLocked()
			return m.securityStatus, err
		}
		if errors.Is(err, ErrDepositSeedMismatch) {
			err = m.persistIncident(ctx, tx, state, "deposit_address_derivation_mismatch", "", "")
			return m.securityStatus, err
		}
		return SecurityStatus{}, err
	}
	if err = m.compareAddressSnapshot(state, loaded, !seedless); err != nil {
		err = m.persistIncident(ctx, tx, state, err.Error(), "", "")
		return m.securityStatus, err
	}
	assignments, pool := loaded.assignments, loaded.pool
	changed := !found || len(assignments) != len(state.Assignments) || len(pool) != len(state.Pool)
	state.Assignments, state.Pool = assignments, pool
	if !found {
		state.Legacy, err = m.captureLegacyAuthorizations(ctx, tx)
		if err != nil {
			return SecurityStatus{}, err
		}
	}
	finalSecurityRaw := securityRaw
	if changed {
		finalSecurityRaw, err = m.storeSecurityRaw(ctx, tx, state)
		if err != nil {
			return SecurityStatus{}, err
		}
	}
	finalVaultRaw := raw
	var meta securityMetadata
	if !m.securityRegistered && !seedless {
		contents, err := m.openContents(raw)
		if err != nil {
			return SecurityStatus{}, err
		}
		contents.SecurityVersion = 1
		sealed, err := m.sealVaultContents(*contents)
		contents.Deposit, contents.Hot = "", ""
		if err != nil {
			return SecurityStatus{}, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE settings SET value=$2,updated_at=NOW() WHERE key=$1`, settingVault, sealed); err != nil {
			return SecurityStatus{}, ErrVaultUnavailable
		}
		if finalSecurityRaw != "" {
			var metaErr error
			meta, metaErr = querySnapshotMetadata(ctx, tx, assignments, pool)
			if metaErr != nil {
				return SecurityStatus{}, ErrVaultUnavailable
			}
		}
		if err = tx.Commit(); err != nil {
			return SecurityStatus{}, ErrVaultUnavailable
		}
		m.securityRegistered = true
		finalVaultRaw = sealed
		if err = m.refreshContents(sealed); err != nil {
			return SecurityStatus{}, err
		}
	} else {
		if finalSecurityRaw != "" {
			var metaErr error
			meta, metaErr = querySnapshotMetadata(ctx, tx, assignments, pool)
			if metaErr != nil {
				return SecurityStatus{}, ErrVaultUnavailable
			}
		}
		if err = tx.Commit(); err != nil {
			return SecurityStatus{}, ErrVaultUnavailable
		}
	}
	m.localIncompatibleReason = ""
	m.securityStatus = securityView(state)
	m.securityEpoch++
	if finalSecurityRaw != "" {
		verifiedAt := m.now()
		m.decodedSecurityHash = sha256.Sum256([]byte(finalSecurityRaw))
		m.decodedSecurityState = state
		m.securityFastCache.Store(&securityFastCacheEntry{
			metadata: meta,
			digest: securityFullDigest{
				vaultSHA256:    sha256Hex(finalVaultRaw),
				securitySHA256: sha256Hex(finalSecurityRaw),
				addresses:      computeAddressDigest(assignments, pool, loaded.poolMeta),
			},
			status:           m.securityStatus,
			seedless:         seedless,
			digestVerifiedAt: verifiedAt,
			fullVerifiedAt:   verifiedAt,
		})
		if meta.securityVersion != "" {
			m.securityStatusCache.Store(&securityStatusCacheEntry{version: meta.securityVersion, status: m.securityStatus})
		}
	}
	return m.securityStatus, nil
}

// checkSecurityInTx is mandatory for every signature. The shared row lock is
// retained through the signature/audit commit; missing state never unlocks it.
func (m *Manager) checkSecurityInTx(ctx context.Context, tx *sql.Tx) error {
	if !m.securityEnabled {
		return nil
	}
	if m.securityIncident != nil {
		return ErrSecurityLocked
	}
	state, found, err := m.loadSecurityReadOnly(ctx, tx, "FOR SHARE")
	if err != nil {
		return err
	}
	if !m.securityRegistered || !found || state.Locked {
		return ErrSecurityLocked
	}
	m.securityStatus = securityView(state)
	m.securityEpoch++
	return nil
}

// SecurityLocked is a cheap local gate. Authoritative DB checks are performed
// by CheckSecurity and by every signing operation.
func (m *Manager) SecurityLocked() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.securityEnabled && (m.securityStatus.Locked || !m.securityStatus.Initialized)
}

// ValidateAssignment protects the exact address returned by the customer API.
// It reads only one authenticated setting and checks the requested assignment;
// full deletion/change detection remains in the periodic snapshot pass.
func (m *Manager) ValidateAssignment(ctx context.Context, row addresses.Assignment) error {
	if row.AddressKind != "" && row.AddressKind != addresses.AddressKindHDEOA && row.AddressKind != addresses.AddressKindCreate2Forwarder {
		m.mu.Lock()
		if m.securityEnabled {
			m.failClosedIncompatibleLocked()
		}
		m.mu.Unlock()
		return fmt.Errorf("%w: unknown address_kind %q", ErrIncompatibleSecuritySchema, row.AddressKind)
	}
	if _, err := m.CheckSecurity(ctx); err != nil {
		return err
	}
	observerOnly := m.SecurityObserverOnly()
	m.mu.Lock()
	if !m.securityEnabled {
		m.mu.Unlock()
		return nil
	}
	var (
		tx     *sql.Tx
		err    error
		locked bool
	)
	if observerOnly {
		locked = m.vaultVersion == 3 && !m.dataKeyUsable()
		tx, err = m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	} else {
		tx, err = m.currentVaultTx(ctx)
		locked = errors.Is(err, ErrSignerShareRequired)
		if locked {
			// The vault is sealed with a data key that is not resident. Keep the
			// durable snapshot check (which needs no seed) so deposits continue,
			// but skip seed re-derivation until the next unlocked operation.
			tx, err = m.db.BeginTx(ctx, nil)
		}
	}
	if err != nil {
		m.mu.Unlock()
		return err
	}
	lockClause := "FOR SHARE"
	if observerOnly {
		lockClause = ""
	}
	state, found, err := m.loadSecurityReadOnly(ctx, tx, lockClause)
	if errors.Is(err, ErrIncompatibleSecuritySchema) {
		m.failClosedIncompatibleLocked()
		_ = tx.Rollback()
		m.mu.Unlock()
		return err
	}
	reason := ""
	if err == nil && found && !state.Locked && m.securityIncident == nil {
		address := row.Address
		if row.Family == addresses.FamilyEVM {
			address = strings.ToLower(address)
		}
		actual := addressSnapshot{ID: row.ID, UserID: row.UserID, Family: row.Family, Index: row.DerivationIndex, Address: address}
		previous, ok := state.Assignments[rotatedSnapshotKey(row.UserID, row.Family, row.ID)]
		if !ok {
			previous, ok = state.Assignments[snapshotKey(row.UserID, row.Family)]
		}
		isForwarder := row.AddressKind == addresses.AddressKindCreate2Forwarder
		if ok {
			if previous != actual {
				if observerOnly && previous.ID != actual.ID && row.Family == addresses.FamilyEVM && isForwarder {
					// Observer node rotated an EVM user to a fresh Mode 3
					// create2_forwarder row before the worker's periodic
					// CheckSecurity signs the rotated key into PG.
					ok = false
				} else {
					reason = "deposit_address_changed"
				}
			}
		} else if !observerOnly {
			reason = "deposit_address_changed"
		}
		if reason == "" && !ok && observerOnly {
			// Observer node allocated a fresh deposit_addresses row without
			// writing shared crypto.wallet.security.v1. Enforce owner
			// uniqueness and cryptographic / authenticated-pool provenance
			// matching compareAddressSnapshot before serving to the customer.
			for _, existing := range state.Assignments {
				if existing.Family == actual.Family && existing.Address == actual.Address && existing.UserID != actual.UserID {
					reason = "deposit_address_changed"
					break
				}
			}
			if reason == "" {
				if isForwarder {
					if m.validateForwarderSnapshotAddress(actual) != nil {
						reason = "deposit_address_derivation_mismatch"
					} else if row.ForwarderSalt != "" || row.ForwarderHub != "" || row.ForwarderInitCodeHash != "" {
						if m.validatePoolForwarderMetadata(actual, poolForwarderMeta{
							AddressKind:  addresses.AddressKindCreate2Forwarder,
							Salt:         row.ForwarderSalt,
							Hub:          row.ForwarderHub,
							InitCodeHash: row.ForwarderInitCodeHash,
						}) != nil {
							reason = "deposit_address_derivation_mismatch"
						}
					}
				} else if row.ForwarderSalt != "" || row.ForwarderHub != "" || row.ForwarderInitCodeHash != "" {
					reason = "deposit_address_derivation_mismatch"
				} else if actual.Family == addresses.FamilyEVM && actual.Index >= 0 &&
					m.forwarderAddressValidator != nil && m.forwarderAddressValidator(actual.Index, actual.Address) {
					reason = "deposit_address_derivation_mismatch"
				} else if !locked {
					if m.validateSnapshotAddress(actual, false) != nil {
						reason = "deposit_address_derivation_mismatch"
					}
				} else {
					poolRow, inAuthPool := state.Pool[poolSnapshotKey(actual.Index, actual.Family)]
					if !inAuthPool || poolRow.Family != actual.Family || poolRow.Index != actual.Index || poolRow.Address != actual.Address {
						reason = "deposit_address_derivation_mismatch"
					}
				}
			}
		}
		if reason == "" && ok {
			if isForwarder {
				if m.validateForwarderSnapshotAddress(actual) != nil {
					reason = "deposit_address_derivation_mismatch"
				} else if row.ForwarderSalt != "" || row.ForwarderHub != "" || row.ForwarderInitCodeHash != "" {
					if m.validatePoolForwarderMetadata(actual, poolForwarderMeta{
						AddressKind:  addresses.AddressKindCreate2Forwarder,
						Salt:         row.ForwarderSalt,
						Hub:          row.ForwarderHub,
						InitCodeHash: row.ForwarderInitCodeHash,
					}) != nil {
						reason = "deposit_address_derivation_mismatch"
					}
				}
			} else {
				if row.ForwarderSalt != "" || row.ForwarderHub != "" || row.ForwarderInitCodeHash != "" {
					reason = "deposit_address_derivation_mismatch"
				} else if actual.Family == addresses.FamilyEVM && actual.Index >= 0 &&
					m.forwarderAddressValidator != nil && m.forwarderAddressValidator(actual.Index, actual.Address) {
					reason = "deposit_address_derivation_mismatch"
				} else if !locked && m.validateSnapshotAddress(actual, false) != nil {
					reason = "deposit_address_derivation_mismatch"
				}
			}
		}
	} else if err == nil {
		err = ErrSecurityLocked
	}
	_ = tx.Rollback()
	m.mu.Unlock()
	if reason != "" {
		return m.LockSecurity(ctx, reason, "", "")
	}
	return err
}

// LockSecurity persists an observed incident before the caller alerts anyone.
// In observer-only mode, it fails closed locally without touching PostgreSQL.
func (m *Manager) LockSecurity(ctx context.Context, reason, chain, txHash string) error {
	if m.SecurityObserverOnly() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.securityEnabled {
			return ErrSecurityLocked
		}
		m.localIncident(reason, chain, txHash)
		return ErrSecurityLocked
	}
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.securityEnabled {
		return ErrSecurityLocked
	}
	m.localIncident(reason, chain, txHash)
	if m.db == nil {
		return ErrVaultUnavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return ErrVaultUnavailable
	}
	defer func() { _ = tx.Rollback() }()
	var raw string
	if tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1 FOR UPDATE`, settingVault).Scan(&raw) != nil {
		return ErrVaultUnavailable
	}
	state, _, loadErr := m.loadSecurity(ctx, tx, "FOR UPDATE")
	if loadErr != nil && !errors.Is(loadErr, ErrSecurityLocked) {
		return loadErr
	}
	return m.persistIncident(ctx, tx, state, reason, chain, txHash)
}

// DeliverSecurityAlert serializes operator notification across instances using
// the incident row. Delivery failure leaves the durable pending flag intact.
// The callback must not call back into Manager.
func (m *Manager) DeliverSecurityAlert(ctx context.Context, deliver func(SecurityStatus) error) error {
	if m.SecurityObserverOnly() {
		return nil
	}
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.db == nil {
		return ErrVaultUnavailable
	}
	if m.securityIncident != nil {
		return ErrSecurityLocked
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return ErrVaultUnavailable
	}
	defer func() { _ = tx.Rollback() }()
	state, found, err := m.loadSecurity(ctx, tx, "FOR UPDATE")
	if err != nil {
		return err
	}
	if !found || !state.Locked || state.Alerted {
		return nil
	}
	if err = deliver(securityView(state)); err != nil {
		return err
	}
	state.Alerted = true
	if err = m.storeSecurity(ctx, tx, state); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return ErrVaultUnavailable
	}
	m.securityStatus = securityView(state)
	m.securityEpoch++
	return nil
}

// RecoverSecurity requires a fresh operator-2FA HTTP boundary. It never changes
// seeds or balances; every current address must still derive from the vault.
func (m *Manager) RecoverSecurity(ctx context.Context) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.db == nil {
		return ErrVaultUnavailable
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return ErrVaultUnavailable
	}
	defer func() { _ = tx.Rollback() }()
	var raw string
	if tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1 FOR UPDATE`, settingVault).Scan(&raw) != nil {
		return ErrVaultUnavailable
	}
	if err = m.refreshContents(raw); err != nil {
		return err
	}
	old, found, err := m.loadSecurity(ctx, tx, "FOR UPDATE")
	if err != nil {
		return err
	}
	if !found || !old.Locked {
		return errors.New("wallet has no persistent incident to recover")
	}
	loaded, err := loadAddressSnapshots(ctx, tx)
	if err != nil {
		return err
	}
	next := emptySecurityState()
	if err = m.compareAddressSnapshot(next, loaded, true); err != nil {
		return err
	}
	next.Assignments, next.Pool = loaded.assignments, loaded.pool
	next.Acknowledged = old.Acknowledged
	next.Legacy = old.Legacy
	if old.IncidentChain != "" && old.IncidentTx != "" {
		incidentTx := old.IncidentTx
		if !strings.EqualFold(old.IncidentChain, "solana") {
			incidentTx = strings.ToLower(incidentTx)
		}
		next.Acknowledged[old.IncidentChain+":"+incidentTx] = true
	}
	if err = m.storeSecurity(ctx, tx, next); err != nil {
		return err
	}
	if err = writeAudit(ctx, tx, auditEntry{op: "security_recover", result: "ok"}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return ErrVaultUnavailable
	}
	m.invalidateSecurityCacheLocked()
	m.localIncompatibleReason = ""
	m.securityStatus = securityView(next)
	m.securityIncident = nil
	m.securityEpoch++
	return nil
}
