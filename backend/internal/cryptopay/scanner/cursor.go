package scanner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
)

// DefaultStaleCursorMaxAge is how old a chain's persisted scan cursor must be
// before the scanner skips historical catch-up and fast-forwards near the
// current confirmed head. Keeping this at 72 hours protects real short-term
// outages and overnight accidental disables (which must still scan every block
// without gaps) while preventing chains disabled for days or weeks from
// attempting multi-million-block historical backfills when re-enabled.
const DefaultStaleCursorMaxAge = 72 * time.Hour

// SecurityFloorPrefix namespaces the highest skipped/bootstrapped block whose
// intervening range was never scanned by securityRange. Blocks at or below this
// durable floor are never considered security-covered by cursor position alone.
const SecurityFloorPrefix = "security-floor:"

// CursorStore persists per-chain scan progress.
type CursorStore struct {
	db     *sql.DB
	prefix string
}

// NewNamespacedCursorStore keeps security-only scans separate from payment
// ingestion without requiring a second table or moving the payment cursor.
func NewNamespacedCursorStore(db *sql.DB, prefix string) *CursorStore {
	return &CursorStore{db: db, prefix: prefix}
}

func NewCursorStore(db *sql.DB) *CursorStore {
	return &CursorStore{db: db}
}

// Load returns the stored last block for a chain (0 when absent).
func (s *CursorStore) Load(ctx context.Context, chain string) (uint64, error) {
	chain = s.prefix + chain
	var last sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT last_block FROM crypto_scan_cursors WHERE chain = $1`, chain).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("load cursor %s: %w", chain, err)
	}
	if !last.Valid || last.Int64 < 0 {
		return 0, nil
	}
	return uint64(last.Int64), nil
}

// LoadWithUpdatedAt returns the stored last block, its last update timestamp,
// and whether a valid cursor row exists for the chain.
func (s *CursorStore) LoadWithUpdatedAt(ctx context.Context, chain string) (uint64, time.Time, bool, error) {
	chain = s.prefix + chain
	var last sql.NullInt64
	var updated sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = $1`, chain).Scan(&last, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, time.Time{}, false, nil
	}
	if err != nil {
		return 0, time.Time{}, false, fmt.Errorf("load cursor %s: %w", chain, err)
	}
	if !last.Valid || last.Int64 < 0 {
		return 0, time.Time{}, false, nil
	}
	var updatedAt time.Time
	if updated.Valid {
		updatedAt = updated.Time
	}
	return uint64(last.Int64), updatedAt, true, nil
}

// Save upserts the cursor after a committed batch.
func (s *CursorStore) Save(ctx context.Context, chain string, lastBlock uint64) error {
	chain = s.prefix + chain
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO crypto_scan_cursors (chain, last_block, updated_at)
		 VALUES ($1, $2, NOW())
		 ON CONFLICT (chain) DO UPDATE SET last_block = EXCLUDED.last_block, updated_at = NOW()`,
		chain, int64(lastBlock))
	if err != nil {
		return fmt.Errorf("save cursor %s: %w", chain, err)
	}
	return nil
}

// SaveMax atomically advances the cursor to at least lastBlock without ever
// lowering an existing higher value. Used for durable security-coverage floors.
func (s *CursorStore) SaveMax(ctx context.Context, chain string, lastBlock uint64) error {
	chain = s.prefix + chain
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO crypto_scan_cursors (chain, last_block, updated_at)
		 VALUES ($1, $2, NOW())
		 ON CONFLICT (chain) DO UPDATE
		 SET last_block = GREATEST(crypto_scan_cursors.last_block, EXCLUDED.last_block),
		     updated_at = NOW()`,
		chain, int64(lastBlock))
	if err != nil {
		return fmt.Errorf("save cursor max %s: %w", chain, err)
	}
	return nil
}
