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
// for reconciliation. Fresh cursors (<72h), chains with pending deposits,
// idle wallet-security cursors, and native explorer cursors are all preserved.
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

	rows, err := s.db.QueryContext(resetCtx,
		`DELETE FROM crypto_scan_cursors
		 WHERE updated_at < $1
		   AND chain = ANY($2)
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
	defer func() { _ = rows.Close() }()

	resetChains := make(map[string]struct{}, len(validChains))
	for rows.Next() {
		var key string
		var lastBlock sql.NullInt64
		var updatedAt sql.NullTime
		if scanErr := rows.Scan(&key, &lastBlock, &updatedAt); scanErr != nil {
			return fmt.Errorf("scan reset cursor: %w", scanErr)
		}
		staleFor := ""
		if updatedAt.Valid {
			staleFor = now.Sub(updatedAt.Time).Round(time.Second).String()
		}
		slog.Warn("[cryptopay] cleared stale cursor on chain re-enable; scanner will start near head",
			"cursor_key", key,
			"previous_block", max(lastBlock.Int64, 0),
			"stale_for", staleFor)
		if IsEVMChain(key) {
			resetChains[key] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate reset cursors: %w", err)
	}
	for chain := range resetChains {
		s.monitor().clearChain(chain)
	}
	return nil
}
