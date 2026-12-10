package scanner

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/stretchr/testify/require"
)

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
	mock.ExpectQuery(`SELECT last_block FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityFloorPrefix + "bsc").
		WillReturnError(sql.ErrNoRows)
	// Security floor MUST be persisted before the fast-forwarded cursor so skipped blocks
	// can never satisfy securityCovered on this pass or after a restart.
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors .*GREATEST`).
		WithArgs(SecurityFloorPrefix+"bsc", int64(bootstrap)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(bootstrap)).
		WillReturnResult(sqlmock.NewResult(0, 1))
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

	// Blocks inside the skipped gap (<= bootstrap) must NOT count as security-covered
	// even after the forward batch advances the cursor to confirmed.
	require.False(t, w.securityCovered("bsc", 38_000_000), "skipped block must not be marked security-covered")
	require.False(t, w.securityCovered("bsc", bootstrap), "bootstrap boundary itself was not security-scanned")
	require.True(t, w.securityCovered("bsc", bootstrap+1), "screened block above floor must be covered")
	require.True(t, w.securityCovered("bsc", confirmed), "confirmed block after scan must be covered")
}

func TestWorkerSecurityFloorPersistsAcrossFirstRunBootstrapAndRestart(t *testing.T) {
	tr := testTransfer()
	tr.BlockNumber = 39_938_000
	fixture := newRPCFixture(tr)
	fixture.head = fmt.Sprintf("0x%x", uint64(39_938_037))
	fixture.safe = map[string]any{"number": fmt.Sprintf("0x%x", uint64(39_938_032))}
	fixture.finalized = map[string]any{"number": fmt.Sprintf("0x%x", uint64(39_938_032))}

	const confirmed uint64 = 39_938_032
	const bootstrap uint64 = confirmed - evmFirstRunLookback
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)

	// Pass 1: first-run bootstrap (e.g. right after ResetStaleReenabledCursors deleted the stale row).
	w1, mock1, _ := workerFixture(t, fixture)
	w1.clock = func() time.Time { return now }
	w1.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)
	w1.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})
	mock1.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnError(sql.ErrNoRows)
	mock1.ExpectQuery(`SELECT last_block FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityFloorPrefix + "bsc").
		WillReturnError(sql.ErrNoRows)
	mock1.ExpectExec(`INSERT INTO crypto_scan_cursors .*GREATEST`).
		WithArgs(SecurityFloorPrefix+"bsc", int64(bootstrap)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock1.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(bootstrap)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock1.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(confirmed)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, w1.scanChain(t.Context(), w1.chains[0]))
	require.False(t, w1.securityCovered("bsc", 38_000_000))
	require.True(t, w1.securityCovered("bsc", confirmed))

	// Pass 2: brand-new worker instance (simulating restart or subsequent tick) loads the persisted floor.
	w2, mock2, _ := workerFixture(t, fixture)
	w2.clock = func() time.Time { return now.Add(10 * time.Second) }
	w2.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)
	w2.SetSecurityGuards(nil, func(_ context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
		return nil
	})
	mock2.ExpectQuery(`SELECT last_block, updated_at FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs("bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block", "updated_at"}).AddRow(int64(confirmed), now))
	mock2.ExpectQuery(`SELECT last_block FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityFloorPrefix + "bsc").
		WillReturnRows(sqlmock.NewRows([]string{"last_block"}).AddRow(int64(bootstrap)))
	require.NoError(t, w2.scanChain(t.Context(), w2.chains[0]))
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
	mock.ExpectQuery(`SELECT last_block FROM crypto_scan_cursors WHERE chain = \$1`).
		WithArgs(SecurityFloorPrefix + "bsc").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors .*GREATEST`).
		WithArgs(SecurityFloorPrefix+"bsc", int64(500_000-1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(500_000-1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).
		WithArgs("bsc", int64(500_100)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, w.scanChainFrom(t.Context(), w.chains[0], 500_000))
	require.Len(t, handler.processed, 1)
	require.Equal(t, []string{"bsc"}, fastForwarded)
	require.False(t, w.securityCovered("bsc", 250_000), "skipped gap before manual start must remain uncovered")
	require.True(t, w.securityCovered("bsc", 500_050))
}

func TestRecentReplayDiscardsStaleCheckpoint(t *testing.T) {
	now := time.Date(2026, 12, 10, 22, 45, 0, 0, time.UTC)

	for _, tc := range []struct {
		name     string
		previous recentReplayState
	}{
		{
			name:     "completed 35-day-old replay checkpoint resets near forward cursor",
			previous: recentReplayState{Through: 36_887_506, Next: 36_887_507, After: -1},
		},
		{
			name:     "unfinished 35-day-old replay checkpoint is discarded",
			previous: recentReplayState{Through: 36_887_506, Next: 36_887_450, After: -1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, mock, _ := workerFixture(t, newRPCFixture(testTransfer()))
			w.clock = func() time.Time { return now }
			w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)

			encoded, err := json.Marshal(tc.previous)
			require.NoError(t, err)
			mock.ExpectQuery(`SELECT last_signature, updated_at`).
				WithArgs(recentReplayPrefix + "bsc").
				WillReturnRows(sqlmock.NewRows([]string{"last_signature", "updated_at"}).
					AddRow(string(encoded), now.Add(-35*24*time.Hour)))
			want := recentReplayState{Through: 39_938_032, Next: 39_937_933, After: -1}
			expectReplaySave(mock, want).WillReturnResult(sqlmock.NewResult(0, 1))

			state, err := w.prepareRecentReplay(t.Context(), "bsc", 39_938_032, 100, []string{testTransfer().To})
			require.NoError(t, err)
			require.NotNil(t, state)
			require.Equal(t, want, *state)
		})
	}

	t.Run("fresh 1h replay checkpoint still walks intervening gap", func(t *testing.T) {
		w, mock, _ := workerFixture(t, newRPCFixture(testTransfer()))
		w.clock = func() time.Time { return now }
		w.SetStaleCursorMaxAge(DefaultStaleCursorMaxAge)

		prev := recentReplayState{Through: 100, Next: 101, After: -1}
		encoded, err := json.Marshal(prev)
		require.NoError(t, err)
		mock.ExpectQuery(`SELECT last_signature, updated_at`).
			WithArgs(recentReplayPrefix + "bsc").
			WillReturnRows(sqlmock.NewRows([]string{"last_signature", "updated_at"}).
				AddRow(string(encoded), now.Add(-time.Hour)))
		want := recentReplayState{Through: 200, Next: 1, After: -1}
		expectReplaySave(mock, want).WillReturnResult(sqlmock.NewResult(0, 1))

		state, err := w.prepareRecentReplay(t.Context(), "bsc", 10_000, 100, []string{testTransfer().To})
		require.NoError(t, err)
		require.NotNil(t, state)
		require.Equal(t, want, *state)
	})
}
