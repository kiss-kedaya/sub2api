package scanner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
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

// SecurityGapPrefix namespaces durable unscreened block intervals skipped by
// first-run bootstrap or stale-cursor fast-forward. Blocks inside a recorded
// gap are never treated as security-covered by cursor position alone, while
// blocks previously screened below an old cursor retain their coverage.
const SecurityGapPrefix = "security-gaps:"

// maxStoredSecurityGaps bounds the JSON list size if a chain is repeatedly
// disabled and re-enabled; oldest gaps are merged before dropping anything.
const maxStoredSecurityGaps = 64

type securityGap struct {
	From uint64 `json:"from"`
	To   uint64 `json:"to"`
}

func mergeSecurityGaps(existing []securityGap, add securityGap) []securityGap {
	out := make([]securityGap, 0, len(existing)+1)
	for _, g := range existing {
		if g.From > 0 && g.To >= g.From {
			out = append(out, g)
		}
	}
	if add.From > 0 && add.To >= add.From {
		out = append(out, add)
	}
	if len(out) <= 1 {
		return out
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	merged := out[:1]
	for _, g := range out[1:] {
		last := &merged[len(merged)-1]
		if g.From <= last.To+1 {
			if g.To > last.To {
				last.To = g.To
			}
			continue
		}
		merged = append(merged, g)
	}
	if len(merged) > maxStoredSecurityGaps {
		// Merge oldest adjacent gaps conservatively (covering the union) rather
		// than ever dropping an unscreened interval.
		excess := len(merged) - maxStoredSecurityGaps
		collapsed := securityGap{From: merged[0].From, To: merged[excess].To}
		merged = append([]securityGap{collapsed}, merged[excess+1:]...)
	}
	return merged
}

func blockInSecurityGaps(gaps []securityGap, block uint64) bool {
	for _, g := range gaps {
		if block >= g.From && block <= g.To {
			return true
		}
	}
	return false
}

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

// loadSecurityGaps reads the persisted unscreened block intervals for chain.
func (s *CursorStore) loadSecurityGaps(ctx context.Context, chain string) ([]securityGap, error) {
	key := SecurityGapPrefix + s.prefix + chain
	var raw sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT last_signature FROM crypto_scan_cursors WHERE chain = $1`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || !raw.Valid || raw.String == "" {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load security gaps %s: %w", key, err)
	}
	var gaps []securityGap
	if err := json.Unmarshal([]byte(raw.String), &gaps); err != nil {
		return nil, fmt.Errorf("decode security gaps %s: %w", key, err)
	}
	return mergeSecurityGaps(gaps, securityGap{}), nil
}

// saveCursorWithSecurityGap atomically persists both a skipped security gap
// interval (when recordGap is true and gap is non-empty) and the new cursor
// position in a single database transaction. Either both commit or neither does,
// preventing an orphaned gap/floor update on cursor save failure.
func (s *CursorStore) saveCursorWithSecurityGap(ctx context.Context, chain string, newCursor uint64, recordGap bool, gap securityGap) ([]securityGap, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	if !recordGap || gap.From == 0 || gap.To < gap.From {
		return nil, s.Save(ctx, chain, newCursor)
	}
	cursorKey := s.prefix + chain
	gapKey := SecurityGapPrefix + s.prefix + chain
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin cursor jump tx %s: %w", cursorKey, err)
	}
	defer func() { _ = tx.Rollback() }()

	var raw sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT last_signature FROM crypto_scan_cursors WHERE chain = $1 FOR UPDATE`, gapKey).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("lock security gaps %s: %w", gapKey, err)
	}
	var existing []securityGap
	if raw.Valid && raw.String != "" {
		if err := json.Unmarshal([]byte(raw.String), &existing); err != nil {
			return nil, fmt.Errorf("decode security gaps %s: %w", gapKey, err)
		}
	}
	merged := mergeSecurityGaps(existing, gap)
	encoded, err := json.Marshal(merged)
	if err != nil {
		return nil, fmt.Errorf("encode security gaps %s: %w", gapKey, err)
	}
	maxTo := merged[len(merged)-1].To
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO crypto_scan_cursors (chain, last_block, last_signature, updated_at)
		 VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (chain) DO UPDATE
		 SET last_block = GREATEST(crypto_scan_cursors.last_block, EXCLUDED.last_block),
		     last_signature = EXCLUDED.last_signature,
		     updated_at = NOW()`,
		gapKey, int64(maxTo), string(encoded)); err != nil {
		return nil, fmt.Errorf("save security gaps %s: %w", gapKey, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO crypto_scan_cursors (chain, last_block, updated_at)
		 VALUES ($1, $2, NOW())
		 ON CONFLICT (chain) DO UPDATE SET last_block = EXCLUDED.last_block, updated_at = NOW()`,
		cursorKey, int64(newCursor)); err != nil {
		return nil, fmt.Errorf("save cursor %s: %w", cursorKey, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit cursor jump tx %s: %w", cursorKey, err)
	}
	return merged, nil
}
