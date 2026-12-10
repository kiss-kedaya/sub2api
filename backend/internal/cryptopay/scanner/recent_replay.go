package scanner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

const (
	recentReplayPrefix            = "recent-replay:"
	recentReplayBudgetBase        = 15 * time.Second
	recentReplayBudgetPerBatch    = 2 * time.Second
	recentReplayBudgetMin         = 20 * time.Second
	recentReplayBudgetMax         = 45 * time.Second
	recentReplayMinYieldRemaining = 2 * time.Second
	recentReplayBatchBlocks       = uint64(50)
	defaultRecentReplayInterval   = 20 * time.Second
	defaultRecentReplayWindow     = uint64(2000)
	recentReplayTransfersPerPass  = 64
)

// recentReplayBudgetForBatches scales the replay pass timeout by the number of
// recipient address batches so large watched address sets (e.g. 3,200+ addresses
// = 17 batches) can finish and persist durable progress instead of timing out at
// a fixed 5s ceiling.
func recentReplayBudgetForBatches(addressBatches int) time.Duration {
	if addressBatches < 0 {
		addressBatches = 0
	}
	budget := recentReplayBudgetBase + time.Duration(addressBatches)*recentReplayBudgetPerBatch
	if budget < recentReplayBudgetMin {
		return recentReplayBudgetMin
	}
	if budget > recentReplayBudgetMax {
		return recentReplayBudgetMax
	}
	return budget
}

// recentReplayMaxBatchesForPass bounds block-range batches executed in a single
// replay pass so large address pools commit checkpoint progress incrementally.
func recentReplayMaxBatchesForPass(addressBatches int) int {
	switch {
	case addressBatches >= 8:
		return 1
	case addressBatches >= 4:
		return 2
	default:
		return maxScanBatchesPerChain
	}
}

func (w *Worker) recentReplayBudgetDuration(addressBatches int) time.Duration {
	if w != nil {
		w.replayMu.Lock()
		override := w.recentReplayBudget
		w.replayMu.Unlock()
		if override > 0 {
			return override
		}
	}
	return recentReplayBudgetForBatches(addressBatches)
}

// SetRecentReplayBudget overrides the adaptive recentReplay per-pass timeout.
// Zero restores the adaptive clamp(15s + 2s*addressBatches, 20s, 45s) policy.
func (w *Worker) SetRecentReplayBudget(budget time.Duration) {
	if w == nil {
		return
	}
	w.replayMu.Lock()
	w.recentReplayBudget = budget
	w.replayMu.Unlock()
}

func (w *Worker) recentReplayIntervalDuration() time.Duration {
	if w != nil {
		w.replayMu.Lock()
		interval := w.recentReplayInterval
		w.replayMu.Unlock()
		if interval > 0 {
			return interval
		}
	}
	return defaultRecentReplayInterval
}

func (w *Worker) recentReplayWindowBlocks() uint64 {
	if w != nil {
		w.replayMu.Lock()
		window := w.recentReplayWindow
		w.replayMu.Unlock()
		if window > 0 {
			return window
		}
	}
	return defaultRecentReplayWindow
}

func (w *Worker) recentReplayBatchSpan(maxRange uint64) uint64 {
	batch := recentReplayBatchBlocks
	if w != nil {
		w.replayMu.Lock()
		configured := w.recentReplayBatchBlocks
		w.replayMu.Unlock()
		if configured > 0 {
			batch = configured
		}
	}
	if maxRange > 0 {
		return min(maxRange, batch)
	}
	return batch
}

// Both the fixed upper boundary and the intra-block checkpoint survive worker
// replacement. Reuse the existing namespaced cursor row; no schema or balance
// changes are needed. Next is the first unfinished block, After its last
// persisted log (-1 means no log completed in that block).
type recentReplayState struct {
	Through uint64 `json:"through"`
	Next    uint64 `json:"next"`
	After   int    `json:"after"`
	Hash    string `json:"hash,omitempty"`
}

func (w *Worker) prepareRecentReplay(ctx context.Context, chain string, through, maxRange uint64, recipients []string) (*recentReplayState, error) {
	if through == 0 || len(recipients) == 0 {
		return nil, nil
	}
	replayInterval := w.recentReplayIntervalDuration()
	w.replayMu.Lock()
	throttled := !w.replayedAt[chain].IsZero() && w.now().Sub(w.replayedAt[chain]) < replayInterval
	w.replayMu.Unlock()
	if throttled {
		return nil, nil
	}
	var encoded string
	var updated time.Time
	err := w.db.QueryRowContext(ctx,
		`SELECT last_signature, updated_at FROM crypto_scan_cursors WHERE chain = $1`, recentReplayPrefix+chain).Scan(&encoded, &updated)
	state := &recentReplayState{}
	now := w.now()
	staleLimit := w.staleCursorAgeLimit()
	if err == nil {
		if staleLimit > 0 && !updated.IsZero() && now.Sub(updated) >= staleLimit {
			// A replay checkpoint left behind by a long-disabled chain must not
			// walk thousands of historical ranges after the forward cursor
			// fast-forwarded near head. Reset it cleanly to the current window.
			slog.Warn("[cryptopay] discarded stale recent replay checkpoint; resetting near forward cursor",
				"chain", chain, "cursor_age", now.Sub(updated).Round(time.Second).String())
		} else {
			if json.Unmarshal([]byte(encoded), state) != nil || state.Next == 0 || state.Through == 0 ||
				state.Through >= math.MaxInt64 || state.Next > state.Through+1 || state.After < -1 ||
				(state.After >= 0 && !validHash(state.Hash)) {
				return nil, errors.New("invalid durable recent replay checkpoint")
			}
			if state.Next <= state.Through {
				return state, nil // Never replace an unfinished window with a later one.
			}
			if now.Sub(updated) < replayInterval {
				return nil, nil
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("load recent replay checkpoint: %w", err)
	}
	window := w.recentReplayWindowBlocks()
	span := min(maxRange, window)
	if span == 0 {
		span = window
	}
	// If forward scanning got far ahead while replay recovered, walk the
	// intervening ranges instead of jumping a late deposit out of coverage.
	previous := state.Through
	if previous > 0 && previous < through {
		through = min(through, previous+span)
	}
	if through >= math.MaxInt64 {
		return nil, errors.New("recent replay block is out of range")
	}
	start := through - min(through, span) + 1
	if previous > 0 && previous < through {
		start = previous - min(previous, span) + 1
	}
	state = &recentReplayState{Through: through, Next: start, After: -1}
	if err := w.saveRecentReplay(ctx, chain, state); err != nil {
		return nil, err
	}
	return state, nil
}

func (w *Worker) saveRecentReplay(ctx context.Context, chain string, state *recentReplayState) error {
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = w.db.ExecContext(ctx,
		`INSERT INTO crypto_scan_cursors (chain, last_block, last_signature, updated_at)
		 VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (chain) DO UPDATE SET last_block = EXCLUDED.last_block,
		 last_signature = EXCLUDED.last_signature, updated_at = NOW()`,
		recentReplayPrefix+chain, int64(state.Next-1), string(encoded))
	if err != nil {
		return fmt.Errorf("save recent replay checkpoint: %w", err)
	}
	return nil
}

// replayRecentRange always resumes the saved window, independently of the
// forward cursor and its deadline. Checkpoint each persisted transfer, including
// within a dense single block, so every bounded pass makes cumulative progress.
func (w *Worker) replayRecentRange(ctx context.Context, scanner *EVMScanner, pool *rpc.Pool, chain ChainConfig, state *recentReplayState, maxRange uint64, recipients []string) error {
	replayScanner := scanner.withHistoricalWitness()
	addrBatchSize := replayScanner.effectiveBatchSize()
	addressBatches := 1
	if len(recipients) > 0 {
		addressBatches = (len(recipients) + addrBatchSize - 1) / addrBatchSize
	}
	ctx, cancel := context.WithTimeout(ctx, w.recentReplayBudgetDuration(addressBatches))
	defer cancel()
	if state.After >= 0 {
		err := verifyCanonicalBlock(ctx, pool, &ReceiptCheck{BlockNumber: state.Next, BlockHash: state.Hash})
		if errors.Is(err, ErrNonCanonicalBlock) {
			state.After, state.Hash = -1, "" // A replacement block must replay all logs.
			if err := w.saveRecentReplay(ctx, chain.Chain, state); err != nil {
				return err
			}
		} else if err != nil {
			return fmt.Errorf("recent replay resume block: %w", err)
		}
	}
	completed := 0
	maxBatches := recentReplayMaxBatchesForPass(addressBatches)
	batchCtx := ctx
	for batch := 0; batch < maxBatches && state.Next <= state.Through; batch++ {
		if batch > 0 {
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < recentReplayMinYieldRemaining {
				return nil // Durable yield after prior batch progress; resume next tick.
			}
		}
		span := w.recentReplayBatchSpan(maxRange)
		to := state.Next + min(span-1, state.Through-state.Next)
		if w.securityRange != nil {
			// Always re-run outflow security screening for each replay batch:
			// neither the durable cursor nor height-only same-pass coverage can
			// prove that an RPC provider did not index a late outgoing log or
			// reorg onto replacement blocks since the earlier scan.
			if err := w.securityRange(batchCtx, replayScanner, pool, chain, state.Next, to); err != nil {
				return err
			}
			// Avoid redundant wallet.CheckSecurity across subsequent batches in
			// this same replay pass once the first check succeeded.
			if !IsPassSecurityChecked(batchCtx) {
				batchCtx = WithPassSecurityChecked(batchCtx)
			}
			w.markSecurityCovered(chain.Chain, state.Next, to)
		}
		transfers, err := replayScanner.ScanRange(ctx, chain.Chain, state.Next, to, chain.Tokens, recipients)
		if err != nil {
			return fmt.Errorf("recent replay logs: %w", err)
		}
		// Native coin deposits are deliberately not replayed here. This window
		// exists to recover late eth_getLogs indexing and recipient races; a
		// native transfer is read straight from the block, which a node cannot
		// answer lazily, so replaying it would only spend the same tight budget
		// on blocks the forward scan already covered.
		sort.Slice(transfers, func(i, j int) bool {
			if transfers[i].BlockNumber != transfers[j].BlockNumber {
				return transfers[i].BlockNumber < transfers[j].BlockNumber
			}
			return transfers[i].LogIndex < transfers[j].LogIndex
		})
		for _, transfer := range transfers {
			if transfer.BlockNumber < state.Next || transfer.BlockNumber > to {
				continue
			}
			if transfer.BlockNumber == state.Next && transfer.LogIndex <= state.After && strings.EqualFold(transfer.BlockHash, state.Hash) {
				continue
			}
			decimals, watched := transferDecimals(chain, transfer.Token)
			if !watched {
				continue
			}
			if transfer.LogIndex < 0 || !validHash(transfer.BlockHash) {
				return &rpc.Failure{Kind: "response"}
			}
			if err := w.processTransfer(ctx, pool, chain, transfer, decimals); err != nil {
				return fmt.Errorf("recent replay transfer: %w", err)
			}
			state.Next, state.After, state.Hash = transfer.BlockNumber, transfer.LogIndex, transfer.BlockHash
			if err := w.saveRecentReplay(ctx, chain.Chain, state); err != nil {
				return err
			}
			completed++
			if completed >= recentReplayTransfersPerPass {
				return nil // A durable yield, not a completed window or an error.
			}
		}
		state.Next, state.After, state.Hash = to+1, -1, ""
		if err := w.saveRecentReplay(ctx, chain.Chain, state); err != nil {
			return err
		}
	}
	if state.Next > state.Through {
		w.replayMu.Lock()
		if w.replayedAt == nil {
			w.replayedAt = make(map[string]time.Time)
		}
		w.replayedAt[chain.Chain] = w.now()
		w.replayMu.Unlock()
	}
	return nil
}
