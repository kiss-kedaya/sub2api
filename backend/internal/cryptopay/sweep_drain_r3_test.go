package cryptopay

import (
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/sweeper"
	"github.com/stretchr/testify/require"
)

func TestDrainManualSweepWithProgressAndWaitStallAllowance(t *testing.T) {
	// With defaultSweepDrain-style waitStallRounds=6, one transient RPC error
	// while active transactions are confirming must NOT abort the drain at 3 rounds.
	r := &scriptedRunner{script: func(call int) (*sweeper.Summary, error) {
		switch {
		case call <= 4:
			s := &sweeper.Summary{Planned: 2}
			s.Add(sweeper.SweepEntry{JobID: 1, Chain: "bsc", Status: "pending", Error: "awaiting canonical receipt and required confirmations"})
			if call == 1 || call == 3 {
				s.Add(sweeper.SweepEntry{JobID: 2, Chain: "polygon", Status: "pending", Error: "RPC connection failed",
					Step: sweeper.StepNonce})
				return s, transientRPC()
			}
			s.Add(sweeper.SweepEntry{JobID: 2, Chain: "polygon", Status: "pending", Error: "awaiting canonical receipt and required confirmations"})
			return s, nil
		default:
			s := &sweeper.Summary{Advanced: 2}
			s.Add(sweeper.SweepEntry{JobID: 1, Chain: "bsc", Status: "swept", Amount: "5"})
			s.Add(sweeper.SweepEntry{JobID: 2, Chain: "polygon", Status: "swept", Amount: "6"})
			return s, nil
		}
	}}

	cfg := noPause()
	cfg.waitStallRounds = defaultSweepDrain.waitStallRounds
	var mu sync.Mutex
	var progress []SweepRunProgress
	summary, err := drainSweepWithProgress(t.Context(), r, cfg, func(p SweepRunProgress) {
		mu.Lock()
		progress = append(progress, p)
		mu.Unlock()
	})
	require.NoError(t, err)
	require.Equal(t, 2, summary.Swept)
	require.Equal(t, 5, r.calls)
	mu.Lock()
	require.Len(t, progress, 5)
	require.Equal(t, 1, progress[0].Round)
	require.Equal(t, 5, progress[4].Round)
	require.Equal(t, 2, progress[4].Swept)
	mu.Unlock()
}

func TestDrainProgressSnapshotExcludesFailedAndManualReviewFromPending(t *testing.T) {
	d := newSweepDrain()
	d.put(sweeper.SweepEntry{JobID: 1, Chain: "bsc", Status: "swept"})
	d.put(sweeper.SweepEntry{JobID: 2, Chain: "bsc", Status: "pending", Error: "awaiting canonical receipt and required confirmations"})
	d.put(sweeper.SweepEntry{JobID: 3, Chain: "bsc", Status: "failed", Step: sweeper.StepSign, Category: "other"})
	d.put(sweeper.SweepEntry{JobID: 4, Chain: "bsc", Status: "manual_review", Step: sweeper.StepReceipt, Category: "other"})

	snap := d.progressSnapshot(1, 10, &sweeper.Summary{Planned: 4, GasTopUp: 1})
	require.Equal(t, 1, snap.Swept)
	require.Equal(t, 1, snap.Pending, "failed and manual_review entries must not inflate Pending")
	require.Equal(t, 4, snap.Planned)
	require.Equal(t, 1, snap.GasTopUps)
}

func TestScheduledSweepDrainRunsMultiRoundWithoutReset(t *testing.T) {
	q := newFakeQueue(bscJobs(4, 1)...)
	cfg := scheduledSweepDrain
	cfg.pause = 0
	summary, err := drainManualSweep(t.Context(), q, cfg)
	require.NoError(t, err)
	require.Equal(t, 4, summary.Swept)
	require.Zero(t, q.resets, "scheduled drain must never auto-reset retryable failures")
	require.Greater(t, q.passes, 1, "scheduled drain must advance across multiple rounds")
	q.assertNothingSentTwice(t)
}
