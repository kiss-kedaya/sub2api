package scanner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/stretchr/testify/require"
)

func expectAtomicGapCursorJump(
	mock sqlmock.Sqlmock,
	chain string,
	resetFrom uint64,
	consumeReset bool,
	existingGaps []securityGap,
	gap securityGap,
	clearReplay bool,
	newCursor uint64,
	cursorErr error,
) {
	mock.ExpectBegin()
	if consumeReset {
		rows := sqlmock.NewRows([]string{"last_block"})
		if resetFrom > 0 {
			rows.AddRow(int64(resetFrom))
		}
		mock.ExpectQuery(`DELETE FROM crypto_scan_cursors WHERE chain = \$1 RETURNING last_block`).
			WithArgs(SecurityResetFromPrefix + chain).
			WillReturnRows(rows)
		if resetFrom >= gap.From {
			gap.From = resetFrom + 1
		}
	}
	if gap.To >= gap.From {
		gapRows := sqlmock.NewRows([]string{"last_signature"})
		if len(existingGaps) > 0 {
			raw, _ := json.Marshal(existingGaps)
			gapRows.AddRow(string(raw))
		}
		mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1 FOR UPDATE`).
			WithArgs(SecurityGapPrefix + chain).
			WillReturnRows(gapRows)
		merged := mergeSecurityGaps(existingGaps, gap)
		encoded, _ := json.Marshal(merged)
		maxTo := merged[len(merged)-1].To
		mock.ExpectExec(`INSERT INTO crypto_scan_cursors .*GREATEST`).
			WithArgs(SecurityGapPrefix+chain, int64(maxTo), string(encoded)).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	if clearReplay {
		mock.ExpectExec(`(?s)DELETE FROM crypto_scan_cursors\s+WHERE chain = \$1\s+AND \(updated_at < \$2`).
			WithArgs(recentReplayPrefix+chain, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	cursorExec := mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs(chain, int64(newCursor))
	if cursorErr != nil {
		cursorExec.WillReturnError(cursorErr)
		mock.ExpectRollback()
		return
	}
	cursorExec.WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
}

func TestLoadSecurityGapsPropagatesQueryErrors(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	queryErr := errors.New("connection reset by peer")
	mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityGapPrefix + "bsc").
		WillReturnError(queryErr)

	store := NewCursorStore(db)
	gaps, err := store.loadSecurityGaps(t.Context(), "bsc")
	require.ErrorIs(t, err, queryErr, "transient query error must never be masked as an empty gap list")
	require.Nil(t, gaps)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkerFastForwardsStaleCursorNearHead(t *testing.T) {
	tr := testTransfer()
	tr.BlockNumber = 39_938_000
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(39_938_037))
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", uint64(39_938_032))}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", uint64(39_938_032))}

	w, mock, handler := workerFixture(t, fixture)
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)

	var fastForwarded []string
	w.SetOnCursorFastForward(func(chain string) { fastForwarded = append(fastForwarded, chain) })

	staleAt := now.Add(-35 * 24 * time.Hour)
	const oldCursor uint64 = 36_943_614
	const confirmed uint64 = 39_938_032
	const bootstrap uint64 = confirmed - evmFirstRunLookback

	var securityRanges [][2]uint64
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		securityRanges = append(securityRanges, [2]uint64{from, to})
		return nil
	})

	mock.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(oldCursor), staleAt))
	mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityGapPrefix + "bsc").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM deposit_transactions WHERE chain = \$1 AND status = 'pending'\)`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	// Atomic jump records exact gap [oldCursor+1, bootstrap], clears stale recent-replay:bsc, and updates bsc cursor.
	expectAtomicGapCursorJump(mock, "bsc", 0, false, nil, securityGap{From: oldCursor + 1, To: bootstrap}, true, bootstrap, nil)
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(confirmed)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	obs := DepositScanObservation{Chain: "bsc", Round: 1, At: now}
	require.NoError(t, w.scanChainObserved(t.Context(), w.chains[0], 0, nil, &obs))
	require.Len(t, handler.processed, 1)
	require.Equal(t, []string{"bsc"}, fastForwarded, "fast-forward must invalidate node-status baselines")
	require.False(t, obs.CanMeasure, "bootstrapped stale cursor must not publish a synthetic backlog measurement")
	require.False(t, obs.ForwardFailed)
	require.Equal(t, bootstrap, obs.CursorBefore)
	require.Equal(t, confirmed, obs.Cursor)

	// Verify no eth_getLogs request ever queried blocks near the 35-day-old cursor.
	fixture.mu.Lock()
	ranges := append([]getLogsParams(nil), fixture.logRanges...)
	fixture.mu.Unlock()
	require.NotEmpty(t, ranges)
	for _, r := range ranges {
		from, err := hexQuantity(r.FromBlock)
		require.NoError(t, err)
		require.GreaterOrEqual(t, from, bootstrap+1, "stale cursor must not backfill old blocks")
	}
	require.NotEmpty(t, securityRanges)

	// Previously screened blocks (<= oldCursor) retain coverage; blocks inside the
	// skipped gap (oldCursor+1 .. bootstrap) stay uncovered; blocks after bootstrap are covered.
	require.True(t, w.securityCovered("bsc", 36_000_000), "previously screened block below oldCursor must keep coverage")
	require.True(t, w.securityCovered("bsc", oldCursor), "oldCursor itself was previously screened")
	require.False(t, w.securityCovered("bsc", oldCursor+1), "first skipped block must not be marked security-covered")
	require.False(t, w.securityCovered("bsc", 38_000_000), "skipped block must not be marked security-covered")
	require.False(t, w.securityCovered("bsc", bootstrap), "bootstrap boundary itself was not security-scanned")
	require.True(t, w.securityCovered("bsc", bootstrap+1), "screened block above gap must be covered")
	require.True(t, w.securityCovered("bsc", confirmed), "confirmed block after scan must be covered")
}

func TestWorkerRewindInsideGapPersistsScreenedSubrange(t *testing.T) {
	tr := testTransfer()
	tr.BlockNumber = 150_050
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(200_005))
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", uint64(200_000))}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", uint64(200_000))}

	w, mock, _ := workerFixture(t, fixture)
	w.maxRange = 2000
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})

	initialGaps := []securityGap{{From: 1, To: 199_800}}
	rawInitial, err := json.Marshal(initialGaps)
	require.NoError(t, err)

	mock.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(200_000), now.Add(-time.Minute)))
	mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityGapPrefix + "bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_signature"}).AddRow(string(rawInitial)))
	// Rewind to 150_000 saves cursor 149_999.
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(149_999)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// 4 batches of 2000 blocks: [150000..151999], [152000..153999], [154000..155999], [156000..157999].
	// Each batch punches its screened range out of [1, 199800] atomically with the cursor advance.
	curGaps := initialGaps
	for batch := uint64(0); batch < maxScanBatchesPerChain; batch++ {
		from := uint64(150_000) + batch*2000
		to := from + 1999
		rawBefore, _ := json.Marshal(curGaps)
		nextGaps, changed := subtractSecurityGap(curGaps, from, to)
		require.True(t, changed)
		rawAfter, _ := json.Marshal(nextGaps)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1 FOR UPDATE`).
			WithArgs(SecurityGapPrefix + "bsc").
			WillReturnRows(sqlmock.NewRows([]string{"last_signature"}).AddRow(string(rawBefore)))
		mock.ExpectExec(`UPDATE crypto_scan_cursors`).
			WithArgs(SecurityGapPrefix+"bsc", int64(nextGaps[len(nextGaps)-1].To), string(rawAfter)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
			WithArgs("bsc", int64(to)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		curGaps = nextGaps
	}

	require.NoError(t, w.scanChainFrom(t.Context(), w.chains[0], 150_000))
	require.Equal(t, []securityGap{{From: 1, To: 149_999}, {From: 158_000, To: 199_800}}, curGaps)
	// On a subsequent pass with transient c.ranges cleared, block 150_050 remains security-covered
	// because [150_000, 157_999] was durably subtracted from security-gaps:bsc.
	w.replayMu.Lock()
	w.coverage["bsc"].ranges = nil
	w.replayMu.Unlock()
	require.False(t, w.securityCovered("bsc", 149_999), "unscreened blocks before rewind remain excluded")
	require.True(t, w.securityCovered("bsc", 150_050), "screened rewind block persists coverage across passes")
	require.False(t, w.securityCovered("bsc", 158_000), "remaining unscreened gap stays excluded")
}

func TestWorkerDoesNotFastForwardWhenPendingDepositsExist(t *testing.T) {
	tr := testTransfer()
	tr.BlockNumber = 100_050
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(500_005))
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", uint64(500_000))}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", uint64(500_000))}

	w, mock, _ := workerFixture(t, fixture)
	w.maxRange = 100
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)
	var fastForwarded []string
	w.SetOnCursorFastForward(func(chain string) { fastForwarded = append(fastForwarded, chain) })

	const oldCursor uint64 = 100_000
	mock.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(oldCursor), now.Add(-35*24*time.Hour)))
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM deposit_transactions WHERE chain = \$1 AND status = 'pending'\)`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	// Continues ordinary forward catch-up batches from oldCursor+1 instead of jumping.
	for batch := uint64(1); batch <= maxScanBatchesPerChain; batch++ {
		mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
			WithArgs("bsc", int64(oldCursor+batch*100)).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}

	require.NoError(t, w.scanChain(t.Context(), w.chains[0]))
	require.Empty(t, fastForwarded, "chain with pending deposits must not fast-forward")
}

func TestWorkerFastForwardRollsBackGapAtomicallyOnCursorWriteFailure(t *testing.T) {
	tr := testTransfer()
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(500_005))
	w, mock, _ := workerFixture(t, fixture)
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})
	var fastForwarded []string
	w.SetOnCursorFastForward(func(chain string) { fastForwarded = append(fastForwarded, chain) })

	const oldCursor uint64 = 100_000
	const bootstrap uint64 = 500_000 - evmFirstRunLookback
	writeErr := errors.New("injected cursor write failure")

	mock.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(oldCursor), now.Add(-35*24*time.Hour)))
	mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityGapPrefix + "bsc").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM deposit_transactions WHERE chain = \$1 AND status = 'pending'\)`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	expectAtomicGapCursorJump(mock, "bsc", 0, false, nil, securityGap{From: oldCursor + 1, To: bootstrap}, true, bootstrap, writeErr)

	require.ErrorIs(t, w.scanChain(t.Context(), w.chains[0]), writeErr)
	require.Empty(t, fastForwarded)
	// Existing coverage <= oldCursor must remain intact when the jump TX rolled back.
	require.True(t, w.securityCovered("bsc", 99_000))
}

func TestWorkerSecurityGapsConsumeResetWatermarkAndPersistAcrossRestart(t *testing.T) {
	tr := testTransfer()
	tr.BlockNumber = 39_938_000
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(39_938_037))
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", uint64(39_938_032))}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", uint64(39_938_032))}

	const prevScreened uint64 = 36_943_614
	const confirmed uint64 = 39_938_032
	const bootstrap uint64 = confirmed - evmFirstRunLookback
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)

	// Pass 1: first-run bootstrap right after ResetStaleReenabledCursors handed off prevScreened.
	w1, mock1, _ := workerFixture(t, fixture)
	w1.clock = func() time.Time { return now }
	w1.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)
	w1.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})
	mock1.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnError(sql.ErrNoRows)
	mock1.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityGapPrefix + "bsc").
		WillReturnError(sql.ErrNoRows)
	expectAtomicGapCursorJump(mock1, "bsc", prevScreened, true, nil, securityGap{From: 1, To: bootstrap}, false, bootstrap, nil)
	mock1.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(confirmed)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, w1.scanChain(t.Context(), w1.chains[0]))
	require.True(t, w1.securityCovered("bsc", prevScreened), "previously screened boundary handed off via reset watermark stays covered")
	require.False(t, w1.securityCovered("bsc", prevScreened+1))
	require.False(t, w1.securityCovered("bsc", 38_000_000))
	require.True(t, w1.securityCovered("bsc", confirmed))

	// Pass 2: brand-new worker instance (simulating restart or subsequent tick) loads persisted gaps.
	w2, mock2, _ := workerFixture(t, fixture)
	w2.clock = func() time.Time { return now.Add(10 * time.Second) }
	w2.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)
	w2.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})
	rawGaps, err := json.Marshal([]securityGap{{From: prevScreened + 1, To: bootstrap}})
	require.NoError(t, err)
	mock2.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(confirmed), now))
	mock2.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityGapPrefix + "bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_signature"}).AddRow(string(rawGaps)))
	require.NoError(t, w2.scanChain(t.Context(), w2.chains[0]))
	require.True(t, w2.securityCovered("bsc", prevScreened))
	require.False(t, w2.securityCovered("bsc", 38_000_000), "skipped block must remain uncovered across restarts")
	require.False(t, w2.securityCovered("bsc", bootstrap))
	require.True(t, w2.securityCovered("bsc", bootstrap+1))
	require.True(t, w2.securityCovered("bsc", confirmed))
}

func TestWorkerPreservesFreshLaggingCursorWithoutSkipping(t *testing.T) {
	tr := testTransfer()
	tr.BlockNumber = 100_050
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(101_005))
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", uint64(101_000))}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", uint64(101_000))}

	w, mock, handler := workerFixture(t, fixture)
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)

	// 10h outage (<72h) MUST scan every block starting at oldCursor+1 without skipping.
	recentAt := now.Add(-10 * time.Hour)
	const oldCursor uint64 = 100_000
	const confirmed uint64 = 101_000

	mock.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(oldCursor), recentAt))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(confirmed)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, w.scanChain(t.Context(), w.chains[0]))
	require.Len(t, handler.processed, 1, "deposit during 10h outage must be found and credited")
	fixture.mu.Lock()
	ranges := append([]getLogsParams(nil), fixture.logRanges...)
	fixture.mu.Unlock()
	require.Len(t, ranges, 1)
	from, err := hexQuantity(ranges[0].FromBlock)
	require.NoError(t, err)
	require.Equal(t, oldCursor+1, from)
}

func TestWorkerStaleCursorDoesNotRewindWhenAlreadyWithinLookback(t *testing.T) {
	tr := testTransfer()
	tr.BlockNumber = 10_010
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(10_055))
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", uint64(10_050))}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", uint64(10_050))}

	w, mock, handler := workerFixture(t, fixture)
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)

	// Cursor is 10 days old, but only 50 blocks behind confirmed (< evmFirstRunLookback=200).
	// It must scan forward from 10_001 rather than rewinding backward to 9_850.
	mock.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(10_000), now.Add(-10*24*time.Hour)))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(10_050)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, w.scanChain(t.Context(), w.chains[0]))
	require.Len(t, handler.processed, 1)
	fixture.mu.Lock()
	ranges := append([]getLogsParams(nil), fixture.logRanges...)
	fixture.mu.Unlock()
	require.Len(t, ranges, 1)
	from, err := hexQuantity(ranges[0].FromBlock)
	require.NoError(t, err)
	require.Equal(t, uint64(10_001), from)
}

func TestWorkerManualFromBlockOverridesStaleCursor(t *testing.T) {
	tr := testTransfer()
	tr.BlockNumber = 500_050
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(500_105))
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", uint64(500_100))}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", uint64(500_100))}

	w, mock, handler := workerFixture(t, fixture)
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)
	w.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})
	var fastForwarded []string
	w.SetOnCursorFastForward(func(chain string) { fastForwarded = append(fastForwarded, chain) })

	mock.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(10_000), now.Add(-35*24*time.Hour)))
	mock.ExpectQuery(`SELECT last_signature FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityGapPrefix + "bsc").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM deposit_transactions WHERE chain = \$1 AND status = 'pending'\)`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	expectAtomicGapCursorJump(mock, "bsc", 0, false, nil, securityGap{From: 10_001, To: 500_000 - 1}, true, 500_000-1, nil)
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(500_100)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, w.scanChainFrom(t.Context(), w.chains[0], 500_000))
	require.Len(t, handler.processed, 1)
	require.Equal(t, []string{"bsc"}, fastForwarded)
	require.True(t, w.securityCovered("bsc", 9_000), "previously screened block below oldCursor retains coverage")
	require.False(t, w.securityCovered("bsc", 250_000), "skipped gap before manual start must remain uncovered")
	require.True(t, w.securityCovered("bsc", 500_050))
}

func TestSubtractSecurityGapDoesNotCollapseSplitAtCap(t *testing.T) {
	gaps := make([]securityGap, 0, maxStoredSecurityGaps)
	for i := uint64(0); i < maxStoredSecurityGaps; i++ {
		base := 1 + i*100
		gaps = append(gaps, securityGap{From: base, To: base + 50})
	}
	remaining, changed := subtractSecurityGap(gaps, 20, 30)
	require.True(t, changed)
	require.Len(t, remaining, maxStoredSecurityGaps+1)
	require.False(t, blockInSecurityGaps(remaining, 25), "screened range must never be collapsed back into its gap")
	require.True(t, blockInSecurityGaps(remaining, 19))
	require.True(t, blockInSecurityGaps(remaining, 31))
}

func TestPrepareRecentReplaySkipsWalkAcrossRecordedSecurityGap(t *testing.T) {
	w, mock, _ := workerFixture(t, newRPCFixture(testTransfer()))
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	w.noteSecurityGaps("bsc", []securityGap{{From: 100_001, To: 499_800}})

	prev := recentReplayState{Through: 100_000, Next: 100_001, After: -1}
	encoded, err := json.Marshal(prev)
	require.NoError(t, err)
	mock.ExpectQuery(`SELECT last_signature, updated_at`).
		WithArgs(recentReplayPrefix + "bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_signature", "updated_at"}).
			AddRow(string(encoded), now.Add(-time.Minute)))
	want := recentReplayState{Through: 500_000, Next: 499_901, After: -1}
	expectReplaySave(mock, want).WillReturnResult(sqlmock.NewResult(0, 1))

	state, err := w.prepareRecentReplay(t.Context(), "bsc", 500_000, 100, []string{testTransfer().To})
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, want, *state)
}
