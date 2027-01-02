// Package addresses manages the HD-derived deposit address pool and the
// per-user assignment of addresses.
//
// Assignments are stored per chain FAMILY ("evm" | "solana"): one EVM
// address serves bsc/polygon/plasma, one Solana address serves solana.
package addresses

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
)

// Family constants stored in crypto_address_pool.chain_family and
// deposit_addresses.chain.
const (
	FamilyEVM    = "evm"
	FamilySolana = "solana"

	AddressKindHDEOA            = "hd_eoa"
	AddressKindCreate2Forwarder = "create2_forwarder"

	AddressStatusActive   = "active"
	AddressStatusLegacy   = "legacy"
	AddressStatusDisabled = "disabled"
)

// IsCreditableStatus reports whether deposits sent to an assignment row with
// status should automatically credit the owning user. Both current active rows
// and retired Mode 1 legacy rows remain auto-creditable forever; admin-disabled
// rows stay non-creditable and route to manual reconciliation.
func IsCreditableStatus(status string) bool {
	return status == AddressStatusActive || status == AddressStatusLegacy
}

// ForwarderPoolEntry is one precomputed CREATE2 forwarder pool row.
type ForwarderPoolEntry struct {
	Index        int64
	Address      string
	Salt         string
	Hub          string
	InitCodeHash string
}

// ForwarderPoolSpec identifies the active CREATE2 forwarder parameters used
// for newly allocated EVM deposit addresses.
type ForwarderPoolSpec struct {
	Hub              string
	InitCodeHash     string
	AutoRotateLegacy bool
}

// FamilyForChain maps a chain id to its family.
func FamilyForChain(chain string) (string, error) {
	switch chain {
	case "bsc", "ethereum", "polygon", "plasma", "arbitrum", "base", "xlayer":
		return FamilyEVM, nil
	case "solana":
		return FamilySolana, nil
	default:
		return "", fmt.Errorf("unsupported chain %q", chain)
	}
}

// Assignment is one row of deposit_addresses.
type Assignment struct {
	ID                    int64
	UserID                int64
	Family                string
	Address               string
	DerivationIndex       int64
	Status                string
	AddressKind           string
	ForwarderSalt         string
	ForwarderHub          string
	ForwarderInitCodeHash string
}

// Derived is one derived address pair derived by the local wallet.
type Derived struct {
	Index  int64  `json:"index"`
	EVM    string `json:"evm"`
	Solana string `json:"solana"`
}

// Repo provides pool and assignment persistence.
type Repo struct {
	db *sql.DB
}

func NewRepo(db *sql.DB) *Repo {
	return &Repo{db: db}
}

// MaxDerivationIndex returns the highest derivation index in the pool, or -1
// when empty. The next derivation batch starts after it.
func (r *Repo) MaxDerivationIndex(ctx context.Context) (int64, error) {
	var maxIndex sql.NullInt64
	err := r.db.QueryRowContext(ctx,
		`SELECT MAX(derivation_index) FROM crypto_address_pool`).Scan(&maxIndex)
	if err != nil {
		return 0, fmt.Errorf("max derivation index: %w", err)
	}
	if !maxIndex.Valid {
		return -1, nil
	}
	return maxIndex.Int64, nil
}

const insertPoolBatchChunkSize = 500

// InsertPoolBatch inserts derived addresses for one family; existing
// (family, index) rows are skipped so re-running a batch is safe.
func (r *Repo) InsertPoolBatch(ctx context.Context, family string, start int64, addresses []string) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if len(addresses) == 0 {
		return nil
	}
	for offset := 0; offset < len(addresses); offset += insertPoolBatchChunkSize {
		end := offset + insertPoolBatchChunkSize
		if end > len(addresses) {
			end = len(addresses)
		}
		chunk := addresses[offset:end]
		var sb strings.Builder
		_, _ = sb.WriteString("INSERT INTO crypto_address_pool (chain_family, derivation_index, address, status) VALUES ")
		args := make([]any, 0, 1+len(chunk)*2)
		args = append(args, family)
		for i, address := range chunk {
			if i > 0 {
				_ = sb.WriteByte(',')
			}
			idxPos := 2 + i*2
			_, _ = sb.WriteString("($1,$")
			_, _ = sb.WriteString(strconv.Itoa(idxPos))
			_, _ = sb.WriteString(",$")
			_, _ = sb.WriteString(strconv.Itoa(idxPos + 1))
			_, _ = sb.WriteString(",'free')")
			args = append(args, start+int64(offset+i), address)
		}
		_, _ = sb.WriteString(" ON CONFLICT (chain_family, derivation_index) DO NOTHING")
		if _, err := r.db.ExecContext(ctx, sb.String(), args...); err != nil {
			return fmt.Errorf("insert pool batch [%d..%d]: %w", start+int64(offset), start+int64(end-1), err)
		}
	}
	return nil
}

// FreePoolCount counts unassigned legacy HD EOA addresses for a family so
// pre-generated create2_forwarder rows never starve HD EOA pool top-ups.
func (r *Repo) FreePoolCount(ctx context.Context, family string) (int64, error) {
	var count int64
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM crypto_address_pool
		  WHERE chain_family = $1
		    AND status = 'free'
		    AND COALESCE(address_kind, 'hd_eoa') = 'hd_eoa'`,
		family).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("free pool count: %w", err)
	}
	return count, nil
}

// ExistingAssignment returns the user's current assignment for a family, or
// nil when none exists. Rotation keeps the retired rows as disabled history, so
// the active row always wins over any older disabled one.
func (r *Repo) ExistingAssignment(ctx context.Context, userID int64, family string) (*Assignment, error) {
	return lookupAssignment(ctx, r.db, userID, family)
}

func lookupAssignment(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID int64, family string) (*Assignment, error) {
	row := db.QueryRowContext(ctx,
		`SELECT d.id, d.user_id, d.chain, d.address, d.derivation_index, d.status,
		        COALESCE(p.address_kind, 'hd_eoa'),
		        COALESCE(p.forwarder_salt, ''),
		        COALESCE(p.forwarder_hub, ''),
		        COALESCE(p.forwarder_init_code_hash, '')
		   FROM deposit_addresses d
		   LEFT JOIN crypto_address_pool p
		     ON p.chain_family = d.chain AND p.derivation_index = d.derivation_index
		  WHERE d.user_id = $1 AND d.chain = $2
		  ORDER BY (d.status = 'active') DESC, d.id DESC
		  LIMIT 1`,
		userID, family)
	var a Assignment
	err := row.Scan(
		&a.ID, &a.UserID, &a.Family, &a.Address, &a.DerivationIndex, &a.Status,
		&a.AddressKind, &a.ForwarderSalt, &a.ForwarderHub, &a.ForwarderInitCodeHash,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("existing assignment: %w", err)
	}
	return &a, nil
}

// AssignFromPool atomically takes one free address for the family and binds
// it to the user. Returns nil when the pool is empty (caller tops up and
// retries). Safe under concurrent first-requests: a lost race returns the
// winner's row via the unique (user_id, chain) index.
func (r *Repo) AssignFromPool(ctx context.Context, userID int64, family string) (*Assignment, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin assign tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// The partial index only protects active rows. Serialize first assignment
	// per user and family, then check for any row, including disabled ones, so
	// a concurrent request cannot allocate a replacement for a disabled address.
	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('crypto.deposit_assignment:' || $1::bigint::text || ':' || $2::text, 0))`,
		userID, family); err != nil {
		return nil, fmt.Errorf("lock deposit assignment: %w", err)
	}
	if existing, err := lookupAssignment(ctx, tx, userID, family); err != nil || existing != nil {
		return existing, err
	}

	var poolID, index int64
	var address string
	err = tx.QueryRowContext(ctx,
		`SELECT id, derivation_index, address
		   FROM crypto_address_pool
		  WHERE chain_family = $1 AND status = 'free'
		    AND COALESCE(address_kind, 'hd_eoa') = 'hd_eoa'
		  ORDER BY derivation_index
		  FOR UPDATE SKIP LOCKED
		  LIMIT 1`, family).Scan(&poolID, &index, &address)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("select free address: %w", err)
	}

	var assignmentID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO deposit_addresses (user_id, chain, address, derivation_index, status)
		 VALUES ($1, $2, $3, $4, 'active')
		 ON CONFLICT (user_id, chain) WHERE status = 'active' DO NOTHING
		 RETURNING id`, userID, family, address, index).Scan(&assignmentID)
	if errors.Is(err, sql.ErrNoRows) {
		// Lost a concurrent race; return the winner's assignment.
		_ = tx.Rollback()
		return r.ExistingAssignment(ctx, userID, family)
	}
	if err != nil {
		return nil, fmt.Errorf("insert assignment: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE crypto_address_pool
		    SET status = 'assigned', assigned_user_id = $1, assigned_at = NOW()
		  WHERE id = $2`, userID, poolID); err != nil {
		return nil, fmt.Errorf("mark pool assigned: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit assign tx: %w", err)
	}
	return &Assignment{
		ID: assignmentID, UserID: userID, Family: family,
		Address: address, DerivationIndex: index, Status: "active",
		AddressKind: AddressKindHDEOA,
	}, nil
}

// InsertForwarderPoolBatch inserts deterministic CREATE2 forwarder EVM deposit
// addresses into crypto_address_pool; existing (evm, derivation_index) rows are skipped.
func (r *Repo) InsertForwarderPoolBatch(ctx context.Context, entries []ForwarderPoolEntry) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	for offset := 0; offset < len(entries); offset += insertPoolBatchChunkSize {
		end := offset + insertPoolBatchChunkSize
		if end > len(entries) {
			end = len(entries)
		}
		chunk := entries[offset:end]
		var sb strings.Builder
		_, _ = sb.WriteString("INSERT INTO crypto_address_pool (chain_family, derivation_index, address, status, address_kind, forwarder_salt, forwarder_hub, forwarder_init_code_hash) VALUES ")
		args := make([]any, 0, len(chunk)*5)
		for i, entry := range chunk {
			if i > 0 {
				_ = sb.WriteByte(',')
			}
			base := i*5 + 1
			_, _ = sb.WriteString("('evm',$")
			_, _ = sb.WriteString(strconv.Itoa(base))
			_, _ = sb.WriteString(",$")
			_, _ = sb.WriteString(strconv.Itoa(base + 1))
			_, _ = sb.WriteString(",'free','create2_forwarder',$")
			_, _ = sb.WriteString(strconv.Itoa(base + 2))
			_, _ = sb.WriteString(",$")
			_, _ = sb.WriteString(strconv.Itoa(base + 3))
			_, _ = sb.WriteString(",$")
			_, _ = sb.WriteString(strconv.Itoa(base + 4))
			_ = sb.WriteByte(')')
			args = append(args, entry.Index, entry.Address, entry.Salt, entry.Hub, entry.InitCodeHash)
		}
		_, _ = sb.WriteString(" ON CONFLICT (chain_family, derivation_index) DO NOTHING")
		if _, err := r.db.ExecContext(ctx, sb.String(), args...); err != nil {
			return fmt.Errorf("insert forwarder pool batch [%d..%d]: %w", chunk[0].Index, chunk[len(chunk)-1].Index, err)
		}
	}
	return nil
}

// FreeForwarderPoolCount counts unassigned CREATE2 forwarder EVM addresses matching
// the active hub and initCodeHash.
func (r *Repo) FreeForwarderPoolCount(ctx context.Context, hub, initCodeHash string) (int64, error) {
	var count int64
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*)
		   FROM crypto_address_pool
		  WHERE chain_family = 'evm'
		    AND status = 'free'
		    AND address_kind = 'create2_forwarder'
		    AND lower(forwarder_hub) = lower($1)
		    AND lower(forwarder_init_code_hash) = lower($2)`,
		hub, initCodeHash).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("free forwarder pool count: %w", err)
	}
	return count, nil
}

// LookupAddressKind returns the stored crypto_address_pool.address_kind for
// (family, address), or "" if absent. Solana always returns hd_eoa.
func (r *Repo) LookupAddressKind(ctx context.Context, family, address string) (string, error) {
	if family == FamilySolana {
		return AddressKindHDEOA, nil
	}
	var kind string
	err := r.db.QueryRowContext(ctx,
		`SELECT COALESCE(address_kind, 'hd_eoa')
		   FROM crypto_address_pool
		  WHERE chain_family = $1 AND lower(address) = lower($2)
		  LIMIT 1`, family, address).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lookup address kind: %w", err)
	}
	return kind, nil
}

// CountEVMByKind returns the total EVM pool counts partitioned by hd_eoa vs create2_forwarder.
func (r *Repo) CountEVMByKind(ctx context.Context) (hdEOA int64, forwarderCount int64, err error) {
	err = r.db.QueryRowContext(ctx,
		`SELECT
		     COUNT(*) FILTER (WHERE COALESCE(address_kind, 'hd_eoa') = 'hd_eoa'),
		     COUNT(*) FILTER (WHERE address_kind = 'create2_forwarder')
		   FROM crypto_address_pool
		  WHERE chain_family = 'evm'`).Scan(&hdEOA, &forwarderCount)
	if err != nil {
		return 0, 0, fmt.Errorf("count evm pool by kind: %w", err)
	}
	return hdEOA, forwarderCount, nil
}

// AssignForwarderFromPool atomically assigns one free CREATE2 forwarder EVM
// address matching (hub, initCodeHash) to userID. Existing assignments (including
// legacy hd_eoa or disabled rows) are returned verbatim and never overwritten.
func (r *Repo) AssignForwarderFromPool(ctx context.Context, userID int64, hub, initCodeHash string) (*Assignment, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin assign forwarder tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('crypto.deposit_assignment:' || $1::bigint::text || ':' || $2::text, 0))`,
		userID, FamilyEVM); err != nil {
		return nil, fmt.Errorf("lock deposit assignment: %w", err)
	}
	if existing, err := lookupAssignment(ctx, tx, userID, FamilyEVM); err != nil || existing != nil {
		return existing, err
	}

	var poolID, index int64
	var address, salt, storedHub, storedInitHash string
	err = tx.QueryRowContext(ctx,
		`SELECT id, derivation_index, address, forwarder_salt, forwarder_hub, forwarder_init_code_hash
		   FROM crypto_address_pool
		  WHERE chain_family = 'evm'
		    AND status = 'free'
		    AND address_kind = 'create2_forwarder'
		    AND lower(forwarder_hub) = lower($1)
		    AND lower(forwarder_init_code_hash) = lower($2)
		  ORDER BY derivation_index
		  FOR UPDATE SKIP LOCKED
		  LIMIT 1`, hub, initCodeHash).Scan(&poolID, &index, &address, &salt, &storedHub, &storedInitHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("select free forwarder address: %w", err)
	}

	var assignmentID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO deposit_addresses (user_id, chain, address, derivation_index, status)
		 VALUES ($1, $2, $3, $4, 'active')
		 ON CONFLICT (user_id, chain) WHERE status = 'active' DO NOTHING
		 RETURNING id`, userID, FamilyEVM, address, index).Scan(&assignmentID)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return r.ExistingAssignment(ctx, userID, FamilyEVM)
	}
	if err != nil {
		return nil, fmt.Errorf("insert forwarder assignment: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE crypto_address_pool
		    SET status = 'assigned', assigned_user_id = $1, assigned_at = NOW()
		  WHERE id = $2`, userID, poolID); err != nil {
		return nil, fmt.Errorf("mark forwarder pool assigned: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit assign forwarder tx: %w", err)
	}
	return &Assignment{
		ID:                    assignmentID,
		UserID:                userID,
		Family:                FamilyEVM,
		Address:               address,
		DerivationIndex:       index,
		Status:                "active",
		AddressKind:           AddressKindCreate2Forwarder,
		ForwarderSalt:         salt,
		ForwarderHub:          storedHub,
		ForwarderInitCodeHash: storedInitHash,
	}, nil
}

// assignmentMatchesForwarder reports whether a is already an active or historical
// create2_forwarder assignment bound to the exact target (hub, initCodeHash).
func assignmentMatchesForwarder(a *Assignment, hub, initCodeHash string) bool {
	if a == nil || a.AddressKind != AddressKindCreate2Forwarder {
		return false
	}
	wantHub := strings.TrimSpace(hub)
	wantHash := strings.TrimSpace(initCodeHash)
	if wantHub == "" || wantHash == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(a.ForwarderHub), wantHub) &&
		strings.EqualFold(strings.TrimSpace(a.ForwarderInitCodeHash), wantHash)
}

// RotateHDEOAAssignmentToForwarder atomically upgrades an existing active EVM
// assignment — either Mode 1 (hd_eoa) or a retired Mode 3 create2_forwarder
// bound to a different (hub, initCodeHash) — to a fresh active Mode 3
// (create2_forwarder) assignment matching (hub, initCodeHash). The previous
// active row is demoted to status='legacy' (NEVER 'disabled') so deposits sent
// to historical Mode 1 and Mode 3 v1 addresses continue to be scanned,
// automatically credited, and auto-swept forever. Admin-disabled rows are never
// re-enabled or replaced; active forwarder rows already matching (hub,
// initCodeHash) are returned untouched (idempotent). Returns (nil, nil) when no
// free forwarder pool row matches (hub, initCodeHash) so the caller can top up
// and retry.
func (r *Repo) RotateHDEOAAssignmentToForwarder(ctx context.Context, userID int64, hub, initCodeHash string) (*Assignment, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	hub = strings.TrimSpace(hub)
	initCodeHash = strings.TrimSpace(initCodeHash)
	if hub == "" || initCodeHash == "" {
		return nil, fmt.Errorf("rotate forwarder assignment: hub and init_code_hash are required")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin rotate forwarder tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('crypto.deposit_assignment:' || $1::bigint::text || ':' || $2::text, 0))`,
		userID, FamilyEVM); err != nil {
		return nil, fmt.Errorf("lock deposit assignment: %w", err)
	}
	existing, err := lookupAssignment(ctx, tx, userID, FamilyEVM)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if existing.Status != AddressStatusActive || assignmentMatchesForwarder(existing, hub, initCodeHash) {
			return existing, nil
		}
	}

	var poolID, index int64
	var address, salt, storedHub, storedInitHash string
	err = tx.QueryRowContext(ctx,
		`SELECT id, derivation_index, address, forwarder_salt, forwarder_hub, forwarder_init_code_hash
		   FROM crypto_address_pool
		  WHERE chain_family = 'evm'
		    AND status = 'free'
		    AND address_kind = 'create2_forwarder'
		    AND lower(forwarder_hub) = lower($1)
		    AND lower(forwarder_init_code_hash) = lower($2)
		  ORDER BY derivation_index
		  FOR UPDATE SKIP LOCKED
		  LIMIT 1`, hub, initCodeHash).Scan(&poolID, &index, &address, &salt, &storedHub, &storedInitHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("select free forwarder address for rotation: %w", err)
	}

	if existing != nil {
		res, err := tx.ExecContext(ctx,
			`UPDATE deposit_addresses
			    SET status = $1
			  WHERE id = $2 AND status = $3`,
			AddressStatusLegacy, existing.ID, AddressStatusActive)
		if err != nil {
			return nil, fmt.Errorf("mark legacy evm assignment: %w", err)
		}
		changed, err := res.RowsAffected()
		if err != nil || changed != 1 {
			return nil, fmt.Errorf("mark legacy evm assignment: unexpected rows affected %d", changed)
		}
	}

	var assignmentID int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO deposit_addresses (user_id, chain, address, derivation_index, status)
		 VALUES ($1, $2, $3, $4, 'active')
		 ON CONFLICT (user_id, chain) WHERE status = 'active' DO NOTHING
		 RETURNING id`, userID, FamilyEVM, address, index).Scan(&assignmentID)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return r.ExistingAssignment(ctx, userID, FamilyEVM)
	}
	if err != nil {
		return nil, fmt.Errorf("insert rotated forwarder assignment: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE crypto_address_pool
		    SET status = 'assigned', assigned_user_id = $1, assigned_at = NOW()
		  WHERE id = $2`, userID, poolID); err != nil {
		return nil, fmt.Errorf("mark rotated forwarder pool assigned: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit rotate forwarder tx: %w", err)
	}
	return &Assignment{
		ID:                    assignmentID,
		UserID:                userID,
		Family:                FamilyEVM,
		Address:               address,
		DerivationIndex:       index,
		Status:                AddressStatusActive,
		AddressKind:           AddressKindCreate2Forwarder,
		ForwarderSalt:         salt,
		ForwarderHub:          storedHub,
		ForwarderInitCodeHash: storedInitHash,
	}, nil
}

// ListByUser returns all assignments for a user.
func (r *Repo) ListByUser(ctx context.Context, userID int64) ([]Assignment, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, user_id, chain, address, derivation_index, status
		   FROM deposit_addresses WHERE user_id = $1 ORDER BY chain`, userID)
	if err != nil {
		return nil, fmt.Errorf("list assignments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Assignment
	for rows.Next() {
		var a Assignment
		if err := rows.Scan(&a.ID, &a.UserID, &a.Family, &a.Address, &a.DerivationIndex, &a.Status); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// LookupByAddress maps an on-chain address back to its owner. chain selects
// the family; EVM comparisons are case-insensitive while Solana Base58 is exact.
func (r *Repo) LookupByAddress(ctx context.Context, chain, address string) (*Assignment, error) {
	family, err := FamilyForChain(chain)
	if err != nil {
		return nil, err
	}
	var row *sql.Row
	if family == FamilySolana {
		row = r.db.QueryRowContext(ctx,
			`SELECT id, user_id, chain, address, derivation_index, status
			   FROM deposit_addresses
			  WHERE chain = $1 AND address = $2`, family, strings.TrimSpace(address))
	} else {
		row = r.db.QueryRowContext(ctx,
			`SELECT id, user_id, chain, address, derivation_index, status
			   FROM deposit_addresses
			  WHERE chain = $1 AND lower(address) = lower($2)`, family, address)
	}
	var a Assignment
	err = row.Scan(&a.ID, &a.UserID, &a.Family, &a.Address, &a.DerivationIndex, &a.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("address lookup: %w", err)
	}
	return &a, nil
}

// ActiveAddresses is the historical scanner API. Keep watching disabled
// assignments too: users may have saved an address before it was disabled.
// The ledger decides whether to credit or record for manual reconciliation.
func (r *Repo) ActiveAddresses(ctx context.Context, family string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT address FROM deposit_addresses WHERE chain = $1 AND status IN ('active', 'legacy', 'disabled')`, family)
	if err != nil {
		return nil, fmt.Errorf("list active addresses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return nil, err
		}
		out = append(out, addr)
	}
	return out, rows.Err()
}

// SetStatus updates an assignment's status (active/legacy/disabled).
func (r *Repo) SetStatus(ctx context.Context, id int64, status string) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if status != AddressStatusActive && status != AddressStatusLegacy && status != AddressStatusDisabled {
		return fmt.Errorf("invalid status %q", status)
	}
	_, err := r.db.ExecContext(ctx,
		`UPDATE deposit_addresses SET status = $1 WHERE id = $2`, status, id)
	if err != nil {
		if status == AddressStatusActive && strings.Contains(err.Error(), "uq_deposit_addr_user_chain_active") {
			return fmt.Errorf("another active deposit address already exists for this user; restore as 'legacy' to resume crediting")
		}
		return fmt.Errorf("set assignment status: %w", err)
	}
	return nil
}

// CountAssignments returns totals for the admin dashboard.
func (r *Repo) CountAssignments(ctx context.Context) (total, active int64, err error) {
	err = r.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 'active')
		   FROM deposit_addresses`).Scan(&total, &active)
	if err != nil {
		return 0, 0, fmt.Errorf("count assignments: %w", err)
	}
	return total, active, nil
}

// LookupByFamily resolves an address in any state: an assignment (active or
// disabled) first, then the unassigned pool. Returns nil when the address
// does not belong to us.
func (r *Repo) LookupByFamily(ctx context.Context, family, address string) (*Assignment, error) {
	var row *sql.Row
	if family == FamilySolana {
		row = r.db.QueryRowContext(ctx,
			`SELECT id, user_id, chain, address, derivation_index, status
			   FROM deposit_addresses
			  WHERE chain = $1 AND address = $2`, family, strings.TrimSpace(address))
	} else {
		row = r.db.QueryRowContext(ctx,
			`SELECT id, user_id, chain, address, derivation_index, status
			   FROM deposit_addresses
			  WHERE chain = $1 AND lower(address) = lower($2)`, family, address)
	}
	var a Assignment
	err := row.Scan(&a.ID, &a.UserID, &a.Family, &a.Address, &a.DerivationIndex, &a.Status)
	if err == nil {
		return &a, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("lookup assignment: %w", err)
	}
	// Unassigned pool address: ours, no owner yet.
	var poolID int64
	var poolStatus string
	if family == FamilySolana {
		err = r.db.QueryRowContext(ctx,
			`SELECT id, status FROM crypto_address_pool
			  WHERE chain_family = $1 AND address = $2`, family, strings.TrimSpace(address)).Scan(&poolID, &poolStatus)
	} else {
		err = r.db.QueryRowContext(ctx,
			`SELECT id, status FROM crypto_address_pool
			  WHERE chain_family = $1 AND lower(address) = lower($2)`, family, address).Scan(&poolID, &poolStatus)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lookup pool address: %w", err)
	}
	return &Assignment{
		ID: poolID, UserID: 0, Family: family,
		Address: address, Status: "pool",
	}, nil
}

// AdminRow is one address with its aggregated activity, for the admin list.
type AdminRow struct {
	ID               int64   `json:"id"`
	UserID           int64   `json:"user_id"`
	Family           string  `json:"family"`
	Address          string  `json:"address"`
	Status           string  `json:"status"`
	AddressKind      string  `json:"address_kind,omitempty"`
	ForwarderHub     string  `json:"forwarder_hub,omitempty"`
	HasActiveSibling bool    `json:"has_active_sibling,omitempty"`
	CreditedTotal    float64 `json:"credited_total"`
	SweptTotal       float64 `json:"swept_total"`
	DepositCount     int64   `json:"deposit_count"`
}

// AdminList returns a page of addresses with aggregated credited/swept
// totals. Filters are optional; totals come from the ledger tables so the
// list never touches the chain.
// adminSortColumns whitelists ORDER BY targets: sortBy reaches SQL, so it
// must never be interpolated from raw user input.
var adminSortColumns = map[string]string{
	"id":             "a.id",
	"user_id":        "a.user_id",
	"credited_total": "COALESCE(d.credited, 0)",
	"swept_total":    "COALESCE(s.swept, 0)",
	"deposit_count":  "COALESCE(d.cnt, 0)",
}

// AdminSummary aggregates the whole filtered set, not just the current page.
type AdminSummary struct {
	AddressCount  int64   `json:"address_count"`
	DepositCount  int64   `json:"deposit_count"`
	CreditedTotal float64 `json:"credited_total"`
	SweptTotal    float64 `json:"swept_total"`
}

func (r *Repo) AdminList(ctx context.Context, userID int64, family string, limit, offset int, sortBy, sortDir string) ([]AdminRow, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	where := " WHERE 1=1"
	args := []any{}
	if userID > 0 {
		args = append(args, userID)
		where += fmt.Sprintf(" AND a.user_id = $%d", len(args))
	}
	if family != "" {
		args = append(args, family)
		where += fmt.Sprintf(" AND a.chain = $%d", len(args))
	}

	var total int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM deposit_addresses a`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count addresses: %w", err)
	}

	// deposit_addresses.chain holds the FAMILY (evm/solana) while the ledger
	// tables hold concrete chains. Project both sides to a single (family, norm_addr)
	// equi-join key so PostgreSQL uses O(N+M) Hash Left Join instead of an O(N*M)
	// nested-loop OR filter, and folds mixed-case EVM addresses cleanly.
	query := `
		SELECT a.id, a.user_id, a.chain, a.address, a.status,
		       COALESCE(p.address_kind, 'hd_eoa'),
		       LOWER(COALESCE(p.forwarder_hub, '')),
		       EXISTS (
		         SELECT 1 FROM deposit_addresses a2
		          WHERE a2.user_id = a.user_id
		            AND a2.chain = a.chain
		            AND a2.status = 'active'
		            AND a2.id <> a.id
		       ) AS has_active_sibling,
		       COALESCE(d.credited, 0), COALESCE(s.swept, 0), COALESCE(d.cnt, 0)
		  FROM deposit_addresses a
		  LEFT JOIN crypto_address_pool p
		    ON p.chain_family = a.chain AND p.derivation_index = a.derivation_index
		  LEFT JOIN (
		        SELECT CASE WHEN chain = 'solana' THEN 'solana' ELSE 'evm' END AS family,
		               CASE WHEN chain = 'solana' THEN to_address ELSE lower(to_address) END AS norm_addr,
		               SUM(amount) AS credited, COUNT(*) AS cnt
		          FROM deposit_transactions WHERE status = 'credited'
		         GROUP BY 1, 2
		  ) d ON d.family = a.chain
		     AND d.norm_addr = (CASE WHEN a.chain = 'solana' THEN a.address ELSE lower(a.address) END)
		  LEFT JOIN (
		        SELECT CASE WHEN chain = 'solana' THEN 'solana' ELSE 'evm' END AS family,
		               CASE WHEN chain = 'solana' THEN from_address ELSE lower(from_address) END AS norm_addr,
		               SUM(amount) AS swept
		          FROM sweep_records WHERE status = 'swept'
		         GROUP BY 1, 2
		  ) s ON s.family = a.chain
		     AND s.norm_addr = (CASE WHEN a.chain = 'solana' THEN a.address ELSE lower(a.address) END)` + where +
		orderByClause(sortBy, sortDir) +
		fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	args = append(args, limit, offset)

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list addresses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []AdminRow
	for rows.Next() {
		var row AdminRow
		if err := rows.Scan(&row.ID, &row.UserID, &row.Family, &row.Address,
			&row.Status, &row.AddressKind, &row.ForwarderHub,
			&row.HasActiveSibling, &row.CreditedTotal, &row.SweptTotal, &row.DepositCount); err != nil {
			return nil, 0, err
		}
		out = append(out, row)
	}
	return out, total, rows.Err()
}

// orderByClause builds the ORDER BY from the whitelist. Unknown columns fall
// back to the stable default so no caller can inject SQL through sortBy.
func orderByClause(sortBy, sortDir string) string {
	column, ok := adminSortColumns[sortBy]
	if !ok {
		column = "a.id"
	}
	direction := "DESC"
	if sortDir == "asc" {
		direction = "ASC"
	}
	return " ORDER BY " + column + " " + direction + ", a.id DESC"
}

// AdminSummary totals the filtered set. Kept as its own query so the header
// shows whole-set figures regardless of the current page.
func (r *Repo) AdminSummary(ctx context.Context, userID int64, family string) (*AdminSummary, error) {
	where := " WHERE 1=1"
	args := []any{}
	if userID > 0 {
		args = append(args, userID)
		where += fmt.Sprintf(" AND a.user_id = $%d", len(args))
	}
	if family != "" {
		args = append(args, family)
		where += fmt.Sprintf(" AND a.chain = $%d", len(args))
	}
	var out AdminSummary
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(COALESCE(d.cnt, 0)), 0),
		       COALESCE(SUM(COALESCE(d.credited, 0)), 0),
		       COALESCE(SUM(COALESCE(s.swept, 0)), 0)
		  FROM deposit_addresses a
		  LEFT JOIN (
		        SELECT CASE WHEN chain = 'solana' THEN 'solana' ELSE 'evm' END AS family,
		               CASE WHEN chain = 'solana' THEN to_address ELSE lower(to_address) END AS norm_addr,
		               SUM(amount) AS credited, COUNT(*) AS cnt
		          FROM deposit_transactions WHERE status = 'credited'
		         GROUP BY 1, 2
		  ) d ON d.family = a.chain
		     AND d.norm_addr = (CASE WHEN a.chain = 'solana' THEN a.address ELSE lower(a.address) END)
		  LEFT JOIN (
		        SELECT CASE WHEN chain = 'solana' THEN 'solana' ELSE 'evm' END AS family,
		               CASE WHEN chain = 'solana' THEN from_address ELSE lower(from_address) END AS norm_addr,
		               SUM(amount) AS swept
		          FROM sweep_records WHERE status = 'swept'
		         GROUP BY 1, 2
		  ) s ON s.family = a.chain
		     AND s.norm_addr = (CASE WHEN a.chain = 'solana' THEN a.address ELSE lower(a.address) END)`+where, args...).
		Scan(&out.AddressCount, &out.DepositCount, &out.CreditedTotal, &out.SweptTotal)
	if err != nil {
		return nil, fmt.Errorf("address summary: %w", err)
	}
	return &out, nil
}
