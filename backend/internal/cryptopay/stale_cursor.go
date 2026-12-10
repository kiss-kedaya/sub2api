package cryptopay

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/lib/pq"
)

// StaleReenabledCursorAge is the minimum cursor staleness required before
// re-enabling a previously disabled chain clears its old cursors so the
// scanner starts near head instead of backfilling days or weeks of blocks.
const StaleReenabledCursorAge = scanner.DefaultStaleCursorMaxAge

const resetStaleCursorsTimeout = 5 * time.Second

// NewlyEnabledScanChains returns EVM chains that become actively scanned in
// after when they were not actively scanned in before (covering per-chain
// toggles, whole-channel re-enable, and shared-address chain re-enable).
func NewlyEnabledScanChains(before, after CryptoConfig) []string {
	prev := before.EffectiveScanChains()
	next := after.EffectiveScanChains()
	if len(next) == 0 {
		return nil
	}
	var added []string
	for _, chain := range next {
		if IsEVMChain(chain) && !slices.Contains(prev, chain) && !slices.Contains(added, chain) {
			added = append(added, chain)
		}
	}
	return added
}

// ResetStaleReenabledCursors deletes stale deposit-scan cursor rows for chains
// that were just re-enabled after being disabled for at least
// StaleReenabledCursorAge, provided the chain has no pending deposits waiting
// for reconciliation. For each reset primary cursor it hands off the previous
// screened block height via security-reset-from:<chain> in the same transaction
// so first-run bootstrap excludes only the skipped gap above that height.
func (s *Service) ResetStaleReenabledCursors(ctx context.Context, chains []string) error {
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	if s == nil || s.db == nil || len(chains) == 0 {
		return nil
	}
	exactKeys := make([]string, 0, len(chains)*2)
	validChains := make([]string, 0, len(chains))
	seen := make(map[string]struct{}, len(chains))
	for _, raw := range chains {
		chain := strings.ToLower(strings.TrimSpace(raw))
		if !IsEVMChain(chain) {
			continue
		}
		if _, dup := seen[chain]; dup {
			continue
		}
		seen[chain] = struct{}{}
		validChains = append(validChains, chain)
		// Only clear inbound block-scan cursors (never wallet-security:,
		// native-txlist:*, or security-gaps:).
		exactKeys = append(exactKeys,
			chain,
			"recent-replay:"+chain,
		)
	}
	if len(validChains) == 0 {
		return nil
	}

	now := time.Now()
	cutoff := now.Add(-StaleReenabledCursorAge)
	resetCtx, cancel := context.WithTimeout(ctx, resetStaleCursorsTimeout)
	defer cancel()

	tx, err := s.db.BeginTx(resetCtx, nil)
	if err != nil {
		return fmt.Errorf("begin reset stale cursors tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(resetCtx,
		`DELETE FROM crypto_scan_cursors
		 WHERE chain = ANY($2)
		   AND (updated_at < $1
		        OR (chain LIKE 'recent-replay:%'
		            AND COALESCE(last_signature, '') <> ''
		            AND COALESCE((last_signature::jsonb->>'next')::bigint, 0) > COALESCE((last_signature::jsonb->>'through')::bigint, 0)
		            AND EXISTS (
		                SELECT 1 FROM crypto_scan_cursors primary_cur
		                WHERE primary_cur.chain = substring(crypto_scan_cursors.chain FROM length('recent-replay:') + 1)
		                  AND primary_cur.updated_at < $1
		            )))
		   AND NOT EXISTS (
		       SELECT 1 FROM deposit_transactions dt
		       WHERE dt.status = 'pending'
		         AND (crypto_scan_cursors.chain = dt.chain OR crypto_scan_cursors.chain = 'recent-replay:' || dt.chain)
		   )
		 RETURNING chain, last_block, updated_at`,
		cutoff, pq.Array(exactKeys))
	if err != nil {
		return fmt.Errorf("reset stale cursors: %w", err)
	}

	type deletedCursor struct {
		key       string
		lastBlock int64
		staleFor  string
	}
	var deleted []deletedCursor
	for rows.Next() {
		var key string
		var lastBlock sql.NullInt64
		var updatedAt sql.NullTime
		if scanErr := rows.Scan(&key, &lastBlock, &updatedAt); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan reset cursor: %w", scanErr)
		}
		staleFor := ""
		if updatedAt.Valid {
			staleFor = now.Sub(updatedAt.Time).Round(time.Second).String()
		}
		deleted = append(deleted, deletedCursor{
			key:       key,
			lastBlock: max(lastBlock.Int64, 0),
			staleFor:  staleFor,
		})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate reset cursors: %w", err)
	}
	_ = rows.Close()

	resetChains := make(map[string]struct{}, len(validChains))
	for _, item := range deleted {
		if IsEVMChain(item.key) {
			resetChains[item.key] = struct{}{}
			if item.lastBlock > 0 {
				if _, err := tx.ExecContext(resetCtx,
					`INSERT INTO crypto_scan_cursors (chain, last_block, updated_at)
					 VALUES ($1, $2, NOW())
					 ON CONFLICT (chain) DO UPDATE
					 SET last_block = GREATEST(crypto_scan_cursors.last_block, EXCLUDED.last_block),
					     updated_at = NOW()`,
					scanner.SecurityResetFromPrefix+item.key, item.lastBlock); err != nil {
					return fmt.Errorf("save security reset watermark %s: %w", item.key, err)
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reset stale cursors tx: %w", err)
	}

	for _, item := range deleted {
		slog.Warn("[cryptopay] cleared stale cursor on chain re-enable; scanner will start near head",
			"cursor_key", item.key,
			"previous_block", item.lastBlock,
			"stale_for", item.staleFor)
	}
	for chain := range resetChains {
		s.monitor().clearChain(chain)
	}
	return nil
}
