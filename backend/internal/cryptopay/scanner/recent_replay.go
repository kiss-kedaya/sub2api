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

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/mode"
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
	if through >= math.MaxInt64 {
		return nil, errors.New("recent replay block is out of range")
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
	window := w.recentReplayWindowBlocks()
	var windowFloor uint64
	if through > window {
		windowFloor = through - window
	}
	// Hysteresis buffer (M1): when lag exceeds recentReplayWindow, fast-forward
	// to through - window/2 + 1 (not right on the windowFloor+1 cliff) so a
	// single tick's chain progress never triggers back-to-back fast-forward jumps.
	fastForwardStart := func() uint64 {
		keep := window / 2
		if keep == 0 {
			keep = 1
		}
		if through <= keep {
			return 1
		}
		s := through - keep + 1
		if windowFloor > 0 && s < windowFloor+1 {
			s = windowFloor + 1
		}
		return s
	}
	if err == nil {
		if json.Unmarshal([]byte(encoded), state) != nil || state.Next == 0 || state.Through == 0 ||
			state.Through >= math.MaxInt64 || state.Next > state.Through+1 || state.After < -1 ||
			(state.After >= 0 && !validHash(state.Hash)) {
			return nil, errors.New("invalid durable recent replay checkpoint")
		}
		if state.Next <= state.Through {
			// If an unfinished replay checkpoint lags the main cursor beyond
			// recentReplayWindow (e.g. Plasma 84k blocks behind where replay can
			// never mathematically catch up), safely fast-forward with hysteresis
			// while durably recording the uncovered outflow interval in security-gaps.
			if windowFloor > 0 && state.Next <= windowFloor {
				newStart := fastForwardStart()
				gap := securityGap{From: state.Next, To: newStart - 1}
				prevNext := state.Next
				state = &recentReplayState{Through: through, Next: newStart, After: -1}
				if err := w.saveFastForwardedReplay(ctx, chain, state, gap); err != nil {
					return nil, err
				}
				slog.Warn("[cryptopay] fast-forwarded severely lagging unfinished recent-replay cursor",
					"chain", chain, "previous_next", prevNext, "new_next", newStart,
					"main_cursor", through, "skipped_blocks", newStart-prevNext)
				return state, nil
			}
			return state, nil // Never replace an in-window unfinished checkpoint.
		}
		if w.now().Sub(updated) < replayInterval {
			return nil, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("load recent replay checkpoint: %w", err)
	}
	span := min(maxRange, window)
	if span == 0 {
		span = window
	}
	// If forward scanning got far ahead while replay recovered, walk the
	// intervening ranges within recentReplayWindow instead of jumping a late
	// deposit out of coverage. When lag exceeds recentReplayWindow, safely
	// fast-forward with hysteresis and record the exact uncovered interval into
	// security-gaps:<chain> so replay never enters a catch-up death loop AND
	// never swallows unrecorded blocks when an older smaller gap overlaps.
	previous := state.Through
	if previous > 0 && previous < through {
		overlapsGap, loadedGaps, gapErr := w.recordedSecurityGapsForOverlap(ctx, chain, previous+1, through)
		if gapErr != nil {
			return nil, gapErr
		}
		if overlapsGap {
			if windowFloor > 0 && previous < windowFloor && !rangeCoveredByGaps(loadedGaps, previous+1, windowFloor) {
				newStart := fastForwardStart()
				gap := securityGap{From: previous + 1, To: newStart - 1}
				state = &recentReplayState{Through: through, Next: newStart, After: -1}
				if err := w.saveFastForwardedReplay(ctx, chain, state, gap); err != nil {
					return nil, err
				}
				slog.Warn("[cryptopay] fast-forwarded severely lagging recent-replay cursor (preserving unrecorded gap)",
					"chain", chain, "previous_through", previous, "new_next", newStart,
					"main_cursor", through, "skipped_blocks", newStart-1-previous)
				return state, nil
			}
			previous = 0
		}
	}
	if previous > 0 && windowFloor > 0 && previous < windowFloor {
		newStart := fastForwardStart()
		gap := securityGap{From: previous + 1, To: newStart - 1}
		state = &recentReplayState{Through: through, Next: newStart, After: -1}
		if err := w.saveFastForwardedReplay(ctx, chain, state, gap); err != nil {
			return nil, err
		}
		slog.Warn("[cryptopay] fast-forwarded severely lagging recent-replay cursor",
			"chain", chain, "previous_through", previous, "new_next", newStart,
			"main_cursor", through, "skipped_blocks", newStart-1-previous)
		return state, nil
	}
	if previous > 0 && previous < through {
		through = min(through, previous+span)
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

func (w *Worker) saveFastForwardedReplay(ctx context.Context, chain string, state *recentReplayState, gap securityGap) error {
	if w.cursor != nil && gap.From > 0 && gap.To >= gap.From {
		merged, err := w.cursor.saveRecentReplayWithSecurityGap(ctx, chain, state, gap)
		if err != nil {
			return err
		}
		w.noteSecurityGaps(chain, merged)
		return nil
	}
	return w.saveRecentReplay(ctx, chain, state)
}

// runChainRecentReplay runs one bounded low-priority recent-replay pass for
// chain under its own replayLockKeyForChain(chain) advisory lock, completely
// decoupled from the forward scan lock and hot path.
func (w *Worker) runChainRecentReplay(ctx context.Context, chain ChainConfig) (err error) {
	if w == nil || !w.recentReplay || w.handler == nil || w.cursor == nil {
		return nil
	}
	if err := mode.CheckWritable(); err != nil {
		return err
	}
	now := w.now()
	if _, paused := w.authQuotaPauseState(chain.Chain, now); paused {
		return nil
	}
	if _, paused := w.forwardPause(chain.Chain, now); paused {
		return nil
	}
	pool := w.pools[chain.Chain]
	if pool == nil {
		return nil
	}
	if w.beforePass != nil {
		if err := w.beforePass(ctx); err != nil {
			return err
		}
		ctx = WithPassSecurityChecked(ctx)
	}
	release, lockErr := w.tryAdvisoryLock(ctx, replayLockKeyForChain(chain.Chain))
	if lockErr != nil {
		return lockErr
	}
	if release == nil {
		return ErrScanBusy
	}
	defer func() { err = errors.Join(err, release()) }()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	chainMu := w.chainReplaySync(chain.Chain)
	chainMu.Lock()
	last, err := w.cursor.Load(ctx, chain.Chain)
	chainMu.Unlock()
	if err != nil || last == 0 {
		return err
	}
	pool, err = verifiedChainPool(ctx, pool, chain.Chain)
	if err != nil {
		return stageErr(chain.Chain, "replay", 0, 0, err)
	}
	head, _, err := pool.BlockNumberEndpoint(ctx)
	if err != nil {
		return stageErr(chain.Chain, "replay", 0, 0, err)
	}
	if head <= chain.Confirmations {
		return nil
	}
	confirmed := head - chain.Confirmations
	recipients, err := w.addresses(ctx, chain.Chain)
	if err != nil || len(recipients) == 0 {
		return err
	}
	maxRange := w.effectiveMaxRange(chain)
	chainMu.Lock()
	state, err := w.prepareRecentReplay(ctx, chain.Chain, min(last, confirmed), maxRange, recipients)
	chainMu.Unlock()
	if err != nil {
		return stageErr(chain.Chain, "replay", 0, 0, err)
	}
	if state == nil {
		return nil
	}
	replayErr := w.replayRecentRange(ctx, chain.evmScanner(pool), pool, chain, state, maxRange, recipients)
	if replayErr != nil {
		return stageErr(chain.Chain, "replay", state.Next, state.Through, replayErr)
	}
	return nil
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
		span := effectiveSpanForPool(pool, w.recentReplayBatchSpan(maxRange))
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
