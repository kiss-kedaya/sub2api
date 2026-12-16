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

// SecurityResetFromPrefix hands off a chain's previously screened block height
// when config re-enable clears a stale cursor row before the next scan tick,
// so first-run bootstrap records only (resetFrom, bootstrap] as uncovered.
const SecurityResetFromPrefix = "security-reset-from:"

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

// subtractSecurityGap removes the screened range [from, to] from gaps and
// reports whether any gap was narrowed, split, or removed.
func subtractSecurityGap(existing []securityGap, from, to uint64) ([]securityGap, bool) {
	if len(existing) == 0 || from == 0 || to < from {
		return existing, false
	}
	out := make([]securityGap, 0, len(existing)+1)
	changed := false
	for _, g := range existing {
		if g.From == 0 || g.To < g.From {
			continue
		}
		if to < g.From || from > g.To {
			out = append(out, g)
			continue
		}
		changed = true
		if from > g.From {
			out = append(out, securityGap{From: g.From, To: from - 1})
		}
		if to < g.To {
			out = append(out, securityGap{From: to + 1, To: g.To})
		}
	}
	if !changed {
		return existing, false
	}
	return out, true
}

func gapsOverlapRange(gaps []securityGap, from, to uint64) bool {
	if from == 0 || to < from {
		return false
	}
	for _, g := range gaps {
		if g.From > 0 && g.To >= g.From && from <= g.To && to >= g.From {
			return true
		}
	}
	return false
}

// rangeCoveredByGaps reports whether every block in [from, to] is already
// covered by the union of gaps (which may be unsorted or overlapping).
func rangeCoveredByGaps(gaps []securityGap, from, to uint64) bool {
	if from == 0 || to < from {
		return true
	}
	if len(gaps) == 0 {
		return false
	}
	sorted := make([]securityGap, 0, len(gaps))
	for _, g := range gaps {
		if g.From > 0 && g.To >= g.From && g.From <= to && g.To >= from {
			sorted = append(sorted, g)
		}
	}
	if len(sorted) == 0 {
		return false
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].From != sorted[j].From {
			return sorted[i].From < sorted[j].From
		}
		return sorted[i].To < sorted[j].To
	})
	covered := from
	for _, g := range sorted {
		if g.From > covered {
			return false
		}
		if g.To >= to {
			return true
		}
		if g.To+1 > covered {
			covered = g.To + 1
		}
	}
	return false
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
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load security gaps %s: %w", key, err)
	}
	if !raw.Valid || raw.String == "" {
		return nil, nil
	}
	var gaps []securityGap
	if err := json.Unmarshal([]byte(raw.String), &gaps); err != nil {
		return nil, fmt.Errorf("decode security gaps %s: %w", key, err)
	}
	return mergeSecurityGaps(gaps, securityGap{}), nil
}

// saveCursorWithSecurityGap atomically persists a cursor jump alongside:
//   - the skipped security-gap interval (honoring any security-reset-from
//     handoff watermark when bootstrapping from last==0), and
//   - optional deletion of recent-replay:<chain> (only when clearReplay is true
//     for an actual stale fast-forward, never on normal fresh ticks).
//
// Either every mutation commits together or the transaction rolls back.
func (s *CursorStore) saveCursorWithSecurityGap(
	ctx context.Context,
	chain string,
	newCursor uint64,
	recordGap bool,
	gap securityGap,
	consumeResetFrom bool,
	clearReplayBefore time.Time,
) ([]securityGap, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	needsGap := recordGap && gap.From > 0 && gap.To >= gap.From
	clearReplay := !clearReplayBefore.IsZero()
	if !needsGap && !clearReplay {
		return nil, s.Save(ctx, chain, newCursor)
	}
	cursorKey := s.prefix + chain
	gapKey := SecurityGapPrefix + s.prefix + chain
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin cursor jump tx %s: %w", cursorKey, err)
	}
	defer func() { _ = tx.Rollback() }()

	var merged []securityGap
	if needsGap {
		if consumeResetFrom {
			resetKey := SecurityResetFromPrefix + s.prefix + chain
			var resetFrom sql.NullInt64
			err = tx.QueryRowContext(ctx,
				`DELETE FROM crypto_scan_cursors WHERE chain = $1 RETURNING last_block`, resetKey).Scan(&resetFrom)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("consume security reset watermark %s: %w", resetKey, err)
			}
			if resetFrom.Valid && resetFrom.Int64 > 0 && uint64(resetFrom.Int64) >= gap.From {
				gap.From = uint64(resetFrom.Int64) + 1
			}
		}
		if gap.To >= gap.From {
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
			merged = mergeSecurityGaps(existing, gap)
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
		}
	}
	if clearReplay {
		// Delete recent-replay:<chain> only when the replay checkpoint itself
		// is stale or already completed (next > through), preserving any fresh
		// unfinished replay window.
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM crypto_scan_cursors
			 WHERE chain = $1
			   AND (updated_at < $2
			        OR (COALESCE(last_signature, '') <> ''
			            AND COALESCE((last_signature::jsonb->>'next')::bigint, 0) > COALESCE((last_signature::jsonb->>'through')::bigint, 0)))`,
			recentReplayPrefix+cursorKey, clearReplayBefore); err != nil {
			return nil, fmt.Errorf("clear stale recent replay %s: %w", cursorKey, err)
		}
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

// saveCursorSubtractingSecurityGap atomically persists a newly screened batch
// cursor while punching [screenedFrom, screenedTo] out of security-gaps:<chain>,
// so deposits discovered during a permitted rewind that stay pending (e.g.
// after a transient pricing error) remain security-covered on later passes.
func (s *CursorStore) saveCursorSubtractingSecurityGap(
	ctx context.Context,
	chain string,
	newCursor uint64,
	screenedFrom, screenedTo uint64,
) ([]securityGap, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	cursorKey := s.prefix + chain
	gapKey := SecurityGapPrefix + s.prefix + chain
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin gap subtract tx %s: %w", cursorKey, err)
	}
	defer func() { _ = tx.Rollback() }()

	var raw sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT last_signature FROM crypto_scan_cursors WHERE chain = $1 FOR UPDATE`, gapKey).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("lock security gaps %s: %w", gapKey, err)
	}
	var remaining []securityGap
	if raw.Valid && raw.String != "" {
		var existing []securityGap
		if err := json.Unmarshal([]byte(raw.String), &existing); err != nil {
			return nil, fmt.Errorf("decode security gaps %s: %w", gapKey, err)
		}
		var changed bool
		remaining, changed = subtractSecurityGap(existing, screenedFrom, screenedTo)
		if changed {
			if len(remaining) == 0 {
				if _, err := tx.ExecContext(ctx,
					`DELETE FROM crypto_scan_cursors WHERE chain = $1`, gapKey); err != nil {
					return nil, fmt.Errorf("delete cleared security gaps %s: %w", gapKey, err)
				}
			} else {
				encoded, err := json.Marshal(remaining)
				if err != nil {
					return nil, fmt.Errorf("encode security gaps %s: %w", gapKey, err)
				}
				maxTo := remaining[len(remaining)-1].To
				if _, err := tx.ExecContext(ctx,
					`UPDATE crypto_scan_cursors
					 SET last_block = $2, last_signature = $3, updated_at = NOW()
					 WHERE chain = $1`,
					gapKey, int64(maxTo), string(encoded)); err != nil {
					return nil, fmt.Errorf("update security gaps %s: %w", gapKey, err)
				}
			}
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO crypto_scan_cursors (chain, last_block, updated_at)
		 VALUES ($1, $2, NOW())
		 ON CONFLICT (chain) DO UPDATE SET last_block = EXCLUDED.last_block, updated_at = NOW()`,
		cursorKey, int64(newCursor)); err != nil {
		return nil, fmt.Errorf("save cursor %s: %w", cursorKey, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit gap subtract tx %s: %w", cursorKey, err)
	}
	return remaining, nil
}

// saveRecentReplayWithSecurityGap atomically fast-forwards a severely lagging
// recent-replay checkpoint alongside persisting the skipped outflow-audit gap
// into security-gaps:<chain> in one DB transaction.
func (s *CursorStore) saveRecentReplayWithSecurityGap(
	ctx context.Context,
	chain string,
	state *recentReplayState,
	gap securityGap,
) ([]securityGap, error) {
	if err := mode.CheckWritable(); err != nil {
		return nil, err
	}
	encodedState, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	replayKey := recentReplayPrefix + s.prefix + chain
	gapKey := SecurityGapPrefix + s.prefix + chain
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin replay fast-forward tx %s: %w", chain, err)
	}
	defer func() { _ = tx.Rollback() }()

	var merged []securityGap
	if gap.From > 0 && gap.To >= gap.From {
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
		merged = mergeSecurityGaps(existing, gap)
		encodedGaps, err := json.Marshal(merged)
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
			gapKey, int64(maxTo), string(encodedGaps)); err != nil {
			return nil, fmt.Errorf("save security gaps %s: %w", gapKey, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO crypto_scan_cursors (chain, last_block, last_signature, updated_at)
		 VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (chain) DO UPDATE SET last_block = EXCLUDED.last_block,
		 last_signature = EXCLUDED.last_signature, updated_at = NOW()`,
		replayKey, int64(state.Next-1), string(encodedState)); err != nil {
		return nil, fmt.Errorf("save recent replay checkpoint %s: %w", chain, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit replay fast-forward tx %s: %w", chain, err)
	}
	return merged, nil
}
