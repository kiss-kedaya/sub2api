package scanner

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

func TestRecentReplayBudgetScalesAndClampsByAddressBatches(t *testing.T) {
	cases := []struct {
		batches int
		want    time.Duration
	}{
		{batches: -1, want: 20 * time.Second},
		{batches: 0, want: 20 * time.Second},
		{batches: 1, want: 20 * time.Second},
		{batches: 2, want: 20 * time.Second},
		{batches: 3, want: 21 * time.Second},
		{batches: 5, want: 25 * time.Second},
		{batches: 10, want: 35 * time.Second},
		{batches: 15, want: 45 * time.Second},
		{batches: 17, want: 45 * time.Second},
		{batches: 50, want: 45 * time.Second},
	}
	for _, tc := range cases {
		if got := recentReplayBudgetForBatches(tc.batches); got != tc.want {
			t.Fatalf("batches=%d: got %v, want %v", tc.batches, got, tc.want)
		}
	}

	w := &Worker{}
	if got := w.recentReplayBudgetDuration(17); got != 45*time.Second {
		t.Fatalf("default adaptive budget(17) = %v, want 45s", got)
	}
	w.SetRecentReplayBudget(30 * time.Second)
	if got := w.recentReplayBudgetDuration(17); got != 30*time.Second {
		t.Fatalf("override budget = %v, want 30s", got)
	}
	w.SetRecentReplayBudget(0)
	if got := w.recentReplayBudgetDuration(1); got != 20*time.Second {
		t.Fatalf("restored adaptive budget(1) = %v, want 20s", got)
	}
}

func TestRecentReplayMaxBatchesForPassCapsLargeAddressPools(t *testing.T) {
	if got := recentReplayMaxBatchesForPass(1); got != maxScanBatchesPerChain {
		t.Fatalf("1 addr batch: got %d, want %d", got, maxScanBatchesPerChain)
	}
	if got := recentReplayMaxBatchesForPass(4); got != 2 {
		t.Fatalf("4 addr batches: got %d, want 2", got)
	}
	if got := recentReplayMaxBatchesForPass(17); got != 1 {
		t.Fatalf("17 addr batches (3200+ addrs): got %d, want 1", got)
	}
}

func TestRecentReplayLargeAddressPoolCapsBlockBatchesAndCommitsProgress(t *testing.T) {
	fixture := newRPCFixture(testTransfer())
	fixture.logs = nil // empty logs so we purely measure block-batch capping & budget
	worker, mock, _ := workerFixture(t, fixture)

	// 1,650 recipients => 9 address batches at batchSize=200 => capped to 1 block batch per pass.
	recipients := make([]string, 1650)
	for i := range recipients {
		recipients[i] = fmt.Sprintf("0x%040x", i+1)
	}

	var observedDeadline time.Time
	var securityCalls int
	worker.SetSecurityGuards(nil, func(ctx context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		securityCalls++
		observedDeadline, _ = ctx.Deadline()
		return nil
	})

	state := &recentReplayState{Through: 200, Next: 1, After: -1}
	// Only 1 block batch [1..50] should execute and commit Next=51.
	expectReplaySave(mock, recentReplayState{Through: 200, Next: 51, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))

	start := time.Now()
	pool := worker.pools["bsc"]
	if err := worker.replayRecentRange(t.Context(), NewEVMScanner(pool), pool, worker.chains[0], state, 200, recipients); err != nil {
		t.Fatalf("replayRecentRange: %v", err)
	}
	if state.Next != 51 {
		t.Fatalf("state.Next = %d, want 51 (exactly 1 block batch committed)", state.Next)
	}
	if securityCalls != 1 {
		t.Fatalf("securityCalls = %d, want 1", securityCalls)
	}
	if remaining := observedDeadline.Sub(start); remaining < 30*time.Second || remaining > 46*time.Second {
		t.Fatalf("adaptive budget for 9 batches = %v, want ~33s", remaining)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestRecentReplayMarksPassSecurityCheckedAcrossBatches(t *testing.T) {
	fixture := newRPCFixture(testTransfer())
	fixture.logs = nil
	worker, mock, _ := workerFixture(t, fixture)

	var seenChecked []bool
	worker.SetSecurityGuards(nil, func(ctx context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, from, to uint64) error {
		seenChecked = append(seenChecked, IsPassSecurityChecked(ctx))
		return nil
	})

	state := &recentReplayState{Through: 100, Next: 1, After: -1}
	expectReplaySave(mock, recentReplayState{Through: 100, Next: 51, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))
	expectReplaySave(mock, recentReplayState{Through: 100, Next: 101, After: -1}).WillReturnResult(sqlmock.NewResult(0, 1))

	pool := worker.pools["bsc"]
	if err := worker.replayRecentRange(t.Context(), NewEVMScanner(pool), pool, worker.chains[0], state, 100, []string{testTransfer().To}); err != nil {
		t.Fatalf("replayRecentRange: %v", err)
	}
	if len(seenChecked) != 2 || seenChecked[0] || !seenChecked[1] {
		t.Fatalf("expected [false, true] for IsPassSecurityChecked across replay batches, got %v", seenChecked)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestScanOncePropagatesPassSecurityCheckedAfterBeforePass(t *testing.T) {
	fixture := newRPCFixture(testTransfer())
	fixture.logs = nil
	worker, mock, _ := workerFixture(t, fixture)
	mock.ExpectQuery(`SELECT last_block`).WithArgs("bsc").WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).WithArgs("bsc", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO crypto_scan_cursors`).WithArgs("bsc", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 1))

	beforeCalls := 0
	var rangeChecked []bool
	worker.SetSecurityGuards(
		func(ctx context.Context) error {
			beforeCalls++
			return nil
		},
		func(ctx context.Context, _ *EVMScanner, _ *rpc.Pool, _ ChainConfig, _, _ uint64) error {
			rangeChecked = append(rangeChecked, IsPassSecurityChecked(ctx))
			return nil
		},
	)

	if err := worker.ScanOnce(t.Context()); err != nil {
		t.Fatalf("ScanOnce: %v", err)
	}
	if beforeCalls != 1 {
		t.Fatalf("beforeCalls = %d, want 1", beforeCalls)
	}
	if len(rangeChecked) == 0 {
		t.Fatal("expected at least one securityRange call")
	}
	for i, checked := range rangeChecked {
		if !checked {
			t.Fatalf("rangeChecked[%d] = false, want true after beforePass succeeded", i)
		}
	}
}
