package sweeper

import (
	"context"
	"database/sql/driver"
	"errors"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/forwarder"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/ethereum/go-ethereum/common"
)

// The incident fixture: nonce 2 was consumed by another transaction, no node
// can see the reserved bytes, and the record still holds the address.
func TestStaleSweepReleasesWhenMinedNonceAlreadyConsumed(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.txs = map[string]bool{} // no node ever saw the reserved bytes
	chain.childNonce = "0x4"      // the account mined nonce 3 in the loop
	job := staleJobForTest(entry, 93)

	expectStaleRelease(mock, 93)
	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	if !released || job.Status != "failed" {
		t.Fatalf("a consumed nonce must release the record, got released=%v status=%s", released, job.Status)
	}
	for _, want := range []string{"stale pending released:", "nonce 2 already consumed", "latest nonce 4"} {
		if !strings.Contains(job.Error, want) {
			t.Fatalf("reason %q is missing %q", job.Error, want)
		}
	}
	chain.mu.Lock()
	defer chain.mu.Unlock()
	if len(chain.raws) != 0 {
		t.Fatalf("the consumed-nonce path must not rebroadcast, sent %d", len(chain.raws))
	}
}

// A transaction any endpoint can still see is never released, whatever the
// nonce says: it may confirm at any moment.
func TestStaleSweepKeepsTransactionANodeCanSee(t *testing.T) {
	e, _, chain, entry := setupExecutor(t)
	job := staleJobForTest(entry, 94)
	chain.txs[job.SweepHash] = true
	chain.childNonce = "0x4"

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil || released {
		t.Fatalf("a visible transaction must stay reserved: released=%v err=%v", released, err)
	}
	if job.Status != "sweep_pending" {
		t.Fatalf("status changed to %s", job.Status)
	}
}

// A young job with a free nonce slot is kept: the transaction may still be
// waiting in a mempool until the free-nonce age gate is crossed.
func TestStaleSweepKeepsWhenNonceIsStillFree(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.childNonce, chain.childPending = "0x2", "0x2"
	job := staleJobForTest(entry, 95)
	expectStaleAge(mock, 95, 30)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil || released {
		t.Fatalf("a young free nonce must not be released: released=%v err=%v", released, err)
	}
	if job.Status != "sweep_pending" {
		t.Fatalf("status changed to %s", job.Status)
	}
}

func TestStaleSweepFreeNonceKeepsChildWhenReplaysAccepted(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.childNonce, chain.childPending = "0x2", "0x2"
	job := staleJobForTest(entry, 100)
	e.config.StalePendingAge = 45 * time.Minute
	e.config.StalePendingRebroadcastDelay = time.Nanosecond
	expectStaleAge(mock, 100, 90)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil || released || job.Status != "sweep_pending" {
		t.Fatalf("accepted replays on a rotating RPC pool must keep child reservation: released=%v status=%s err=%v", released, job.Status, err)
	}
	chain.mu.Lock()
	defer chain.mu.Unlock()
	if len(chain.raws) != staleRebroadcasts {
		t.Fatalf("expected %d replays, got %d", staleRebroadcasts, len(chain.raws))
	}
}

func TestStaleSweepFreeNonceReleasesChildWhenAllReplaysRejectedKnown(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.childNonce, chain.childPending = "0x2", "0x2"
	chain.sendError = "intrinsic gas too low"
	job := staleJobForTest(entry, 104)
	e.config.StalePendingAge = 45 * time.Minute
	e.config.StalePendingRebroadcastDelay = time.Nanosecond
	expectStaleAge(mock, 104, 90)
	expectStaleRelease(mock, 104)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil || !released || job.Status != "failed" {
		t.Fatalf("expected rejected-known child free-nonce release, got released=%v status=%s err=%v", released, job.Status, err)
	}
	if got := rpc.SafeRecordedError(job.Error); got != job.Error {
		t.Fatalf("release reason must survive SafeRecordedError: %q -> %q", job.Error, got)
	}
	chain.mu.Lock()
	defer chain.mu.Unlock()
	if len(chain.raws) != staleRebroadcasts {
		t.Fatalf("expected %d replays, got %d", staleRebroadcasts, len(chain.raws))
	}
}

func TestStaleSweepFreeNonceReleasesGasWhenAllReplaysRejectedKnown(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.payerNonce = "0x2"
	chain.sendError = "intrinsic gas too low"
	job := staleJobForTest(entry, 101)
	job.Status = "gas_pending"
	job.GasPayer = chain.payer
	job.GasNonce = "2"
	job.GasRaw = "0xfeedface"
	job.GasHash = "0xgashash101"
	e.config.StalePendingAge = 45 * time.Minute
	e.config.StalePendingRebroadcastDelay = time.Nanosecond
	expectStaleAge(mock, 101, 100)
	expectStaleRelease(mock, 101)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, true, true)
	if err != nil || !released || job.Status != "failed" {
		t.Fatalf("expected rejected-known gas release, got released=%v status=%s err=%v", released, job.Status, err)
	}
	if got := rpc.SafeRecordedError(job.Error); got != job.Error {
		t.Fatalf("release reason must survive SafeRecordedError: %q -> %q", job.Error, got)
	}
}

func TestStaleSweepFreeNonceNeverBlindReleasesGasWhenSendSucceeds(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.payerNonce = "0x2"
	job := staleJobForTest(entry, 102)
	job.Status = "gas_pending"
	job.GasPayer = chain.payer
	job.GasNonce = "2"
	job.GasRaw = "0xfeedface"
	job.GasHash = "0xgashash102"
	e.config.StalePendingAge = 45 * time.Minute
	e.config.StalePendingRebroadcastDelay = time.Nanosecond
	expectStaleAge(mock, 102, 180)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, true, true)
	if err != nil || released || job.Status != "gas_pending" {
		t.Fatalf("must never blind-release gas job when sendErr==nil: released=%v status=%s err=%v", released, job.Status, err)
	}
}

func TestStaleSweepFreeNonceKeepsGasWhenAcceptedReplayBumpsPending(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.payerNonce = "0x2"
	// Simulate an initially-free gas job whose accepted replay bumps pending
	// on another RPC node while latest remains 2 and TransactionByHash lags.
	chain.beforeSend = func() {
		chain.payerPending = "0x3"
	}
	job := staleJobForTest(entry, 105)
	job.Status = "gas_pending"
	job.GasPayer = chain.payer
	job.GasNonce = "2"
	job.GasRaw = "0xfeedface"
	job.GasHash = "0xgashash105"
	e.config.StalePendingAge = 45 * time.Minute
	e.config.StalePendingRebroadcastDelay = time.Nanosecond
	expectStaleAge(mock, 105, 180)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, true, true)
	if err != nil || released || job.Status != "gas_pending" {
		t.Fatalf("initially-free gas job whose replay bumps pending must stay reserved: released=%v status=%s err=%v", released, job.Status, err)
	}
}

func TestStaleSweepFreeNonceKeepsJobOnRecoverableRejection(t *testing.T) {
	for _, msg := range []string{
		"txpool is full",
		"mempool is full",
		"transaction pool is full",
		"insufficient funds for gas * price + value",
		"max fee per gas less than block base fee",
		"transaction underpriced",
	} {
		t.Run(msg, func(t *testing.T) {
			e, mock, chain, entry := setupExecutor(t)
			chain.childNonce, chain.childPending = "0x2", "0x2"
			chain.sendError = msg
			job := staleJobForTest(entry, 106)
			e.config.StalePendingAge = 45 * time.Minute
			e.config.StalePendingRebroadcastDelay = time.Nanosecond
			expectStaleAge(mock, 106, 120)

			released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
			if err != nil || released || job.Status != "sweep_pending" {
				t.Fatalf("recoverable rejection %q must keep reservation: released=%v status=%s err=%v", msg, released, job.Status, err)
			}
		})
	}
}

func TestStaleSweepFreeNonceNeverReleasesOnNonceGap(t *testing.T) {
	e, _, chain, entry := setupExecutor(t)
	chain.childNonce, chain.childPending = "0x1", "0x2"
	job := staleJobForTest(entry, 103)
	e.config.StalePendingRebroadcastDelay = time.Nanosecond

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil || released || job.Status != "sweep_pending" {
		t.Fatalf("must never release on nonce gap latest<nonce: released=%v status=%s err=%v", released, job.Status, err)
	}
}

// A young record whose nonce is only taken in the pending pool must be given
// time to confirm; nothing is released before the age threshold.
func TestStaleSweepKeepsYoungJobWithPoolConsumedNonce(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.childNonce, chain.childPending = "0x2", "0x3"
	job := staleJobForTest(entry, 96)
	expectStaleAge(mock, 96, 5)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil || released {
		t.Fatalf("a young job must not be released: released=%v err=%v", released, err)
	}
}

// Old record, nonce taken in the pool, exact bytes replayed and still absent:
// only then is the reservation released. The reason has to be readable.
func TestStaleSweepReleasesOldRecordAfterReplayingExactBytes(t *testing.T) {
	e, mock, chain, entry := setupExecutor(t)
	chain.childNonce, chain.childPending = "0x2", "0x3"
	chain.sendError = "nonce too low" // the node refuses the stale nonce every time
	job := staleJobForTest(entry, 97)
	e.config.StalePendingAge = time.Minute
	e.config.StalePendingRebroadcastDelay = time.Nanosecond
	expectStaleAge(mock, 97, 120)
	expectStaleRelease(mock, 97)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	if !released || job.Status != "failed" {
		t.Fatalf("released=%v status=%s", released, job.Status)
	}
	if !strings.Contains(job.Error, "3 replays") || !strings.Contains(job.Error, "pending pool") {
		t.Fatalf("reason does not explain the replays: %q", job.Error)
	}
	chain.mu.Lock()
	defer chain.mu.Unlock()
	if len(chain.raws) != staleRebroadcasts {
		t.Fatalf("replayed %d times, want %d", len(chain.raws), staleRebroadcasts)
	}
	for _, raw := range chain.raws {
		if raw != job.SweepRaw {
			t.Fatalf("replay changed the signed bytes: %q", raw)
		}
	}
}

// An unreadable chain must never be read as "the transaction is gone".
func TestStaleSweepKeepsRecordWhenTheChainIsUnreadable(t *testing.T) {
	e, _, _, entry := setupExecutor(t)
	e.pools["bsc"] = rpc.NewPoolWithHTTPClient("", nil)
	job := staleJobForTest(entry, 98)

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, true)
	if err != nil || released {
		t.Fatalf("an unreadable chain must keep the reservation: released=%v err=%v", released, err)
	}
}

// The operator reconcile view is read-only: it may release a mined-past nonce
// but never rebroadcasts, even for an old record.
func TestStaleSweepReconcilePathNeverRebroadcasts(t *testing.T) {
	e, _, chain, entry := setupExecutor(t)
	chain.childNonce, chain.childPending = "0x2", "0x3"
	job := staleJobForTest(entry, 99)
	e.config.StalePendingAge = time.Minute

	released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], job, false, false)
	if err != nil || released {
		t.Fatalf("read-only reconcile must not release: released=%v err=%v", released, err)
	}
	chain.mu.Lock()
	defer chain.mu.Unlock()
	if len(chain.raws) != 0 {
		t.Fatalf("read-only reconcile broadcast %d times", len(chain.raws))
	}
}

// The release sentence is written by us and must survive the record sanitiser
// unchanged, otherwise the operator sees the generic failure text again.
func TestStaleReleaseReasonSurvivesRecordedErrorSanitising(t *testing.T) {
	reason := staleReleasePrefix + "tx absent on chain; nonce 2 already consumed (latest nonce 3); released"
	if got := rpc.SafeRecordedError(reason); got != reason {
		t.Fatalf("recorded reason was rewritten: %q -> %q", reason, got)
	}
	if !strings.Contains(reservedPredicate, "stale pending released:%") {
		t.Fatal("reservedPredicate must stop treating a released record as a reservation")
	}
}

func staleJobForTest(entry PlanEntry, id int64) *sweepJob {
	return &sweepJob{PlanEntry: entry, ID: id, Version: 1, Revision: 3,
		Status: "sweep_pending", Confirmations: 2,
		SweepNonce: "2", SweepRaw: "0xdeadbeef", SweepHash: "0xhash" + string(rune('a'+id%26))}
}

func expectStaleAge(mock sqlmock.Sqlmock, id, minutes int64) {
	mock.ExpectQuery(`SELECT GREATEST\(0, EXTRACT\(EPOCH FROM \(NOW\(\)-created_at\)\)/60\)::bigint`).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"age"}).AddRow(minutes))
}

func expectStaleRelease(mock sqlmock.Sqlmock, id int64) {
	args := []driver.Value{id, "failed"}
	for i := 0; i < 12; i++ {
		args = append(args, sqlmock.AnyArg())
	}
	mock.ExpectExec(`UPDATE sweep_records SET`).
		WithArgs(args...).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func TestGasSequencerAndForwarderRollbackNonce(t *testing.T) {
	t.Run("confirmed == 0 clears hasLast without uint64 underflow", func(t *testing.T) {
		seq := NewGasSequencer(4)
		c := seq.chain("bsc")
		c.hasLast = true
		c.lastNonce = 0

		seq.RollbackNonce("bsc", 0, 0)
		if c.hasLast || c.lastNonce != 0 {
			t.Fatalf("expected hasLast=false lastNonce=0 (no MaxUint64 underflow) after confirmed==0 rollback, got hasLast=%v lastNonce=%d", c.hasLast, c.lastNonce)
		}

		rt := &ForwarderRuntime{}
		rt.recordNonceLocked("bsc", 0)
		rt.RollbackNonce("bsc", 0, 0)
		if next, ok := rt.nextMinNonceLocked("bsc"); ok || next != 0 {
			t.Fatalf("expected forwarder hasLastNonce=false after confirmed==0 rollback, got next=%d ok=%v", next, ok)
		}
	})

	t.Run("sequential release rolls back lastNonce and never moves upward", func(t *testing.T) {
		seq := NewGasSequencer(4)
		c := seq.chain("polygon")
		c.hasLast = true
		c.lastNonce = 5

		seq.RollbackNonce("polygon", 5, 5)
		if !c.hasLast || c.lastNonce != 4 {
			t.Fatalf("got hasLast=%v lastNonce=%d, want true/4", c.hasLast, c.lastNonce)
		}
		// Releasing a higher nonce than tracked must be a no-op (never advance upward).
		seq.RollbackNonce("polygon", 7, 7)
		if !c.hasLast || c.lastNonce != 4 {
			t.Fatalf("rollback must not advance lastNonce upward: hasLast=%v lastNonce=%d", c.hasLast, c.lastNonce)
		}
		// Re-allocate 5, release 5 again -> 4; then advance to 6 and release 6 -> 5.
		c.lastNonce = 5
		seq.RollbackNonce("polygon", 5, 5)
		if !c.hasLast || c.lastNonce != 4 {
			t.Fatalf("repeat rollback failed: hasLast=%v lastNonce=%d, want true/4", c.hasLast, c.lastNonce)
		}
		c.lastNonce = 6
		seq.RollbackNonce("polygon", 6, 6)
		if !c.hasLast || c.lastNonce != 5 {
			t.Fatalf("sequential rollback failed: hasLast=%v lastNonce=%d, want true/5", c.hasLast, c.lastNonce)
		}
		// Higher nonce already broadcast (lastNonce > releasedNonce): MUST NOT roll back!
		c.lastNonce = 7
		seq.RollbackNonce("polygon", 5, 5)
		if !c.hasLast || c.lastNonce != 7 {
			t.Fatalf("lastNonce > releasedNonce must NOT roll back: hasLast=%v lastNonce=%d, want true/7", c.hasLast, c.lastNonce)
		}

		rt := &ForwarderRuntime{}
		rt.recordNonceLocked("polygon", 5)
		rt.RollbackNonce("polygon", 5, 5)
		if next, ok := rt.nextMinNonceLocked("polygon"); !ok || next != 5 {
			t.Fatalf("forwarder nextMinNonceLocked = (%d, %v), want (5, true)", next, ok)
		}
		rt.recordNonceLocked("polygon", 6)
		rt.RollbackNonce("polygon", 6, 6)
		if next, ok := rt.nextMinNonceLocked("polygon"); !ok || next != 6 {
			t.Fatalf("forwarder sequential rollback = (%d, %v), want (6, true)", next, ok)
		}
		// Higher nonce already broadcast (lastNonce > releasedNonce): MUST NOT roll back!
		rt.recordNonceLocked("polygon", 7)
		rt.RollbackNonce("polygon", 5, 5)
		if next, ok := rt.nextMinNonceLocked("polygon"); !ok || next != 8 {
			t.Fatalf("forwarder lastNonce > releasedNonce must NOT roll back: got (%d, %v), want (8, true)", next, ok)
		}
	})

	t.Run("ReleaseAndRollbackNonce serializes DB release and rollback under chain lock and degrades on nil", func(t *testing.T) {
		var nilSeq *GasSequencer
		called := false
		if err := nilSeq.ReleaseAndRollbackNonce("bsc", 1, 1, func() error { called = true; return nil }); err != nil || !called {
			t.Fatalf("nil GasSequencer must degrade directly to releaseFn: err=%v called=%v", err, called)
		}
		var nilRT *ForwarderRuntime
		called = false
		if err := nilRT.ReleaseAndRollbackNonce("bsc", 1, 1, func() error { called = true; return nil }); err != nil || !called {
			t.Fatalf("nil ForwarderRuntime must degrade directly to releaseFn: err=%v called=%v", err, called)
		}

		// Verify GasSequencer holds chainSeq.mu across releaseFn + rollback so a
		// concurrent allocator cannot observe the window between DB update and rollback.
		seq := NewGasSequencer(4)
		cs := seq.chain("arbitrum")
		cs.hasLast = true
		cs.lastNonce = 4

		inRelease := make(chan struct{})
		proceedRelease := make(chan struct{})
		allocatorDone := make(chan uint64, 1)

		go func() {
			<-inRelease
			cs.mu.Lock()
			got := cs.lastNonce
			cs.mu.Unlock()
			allocatorDone <- got
		}()

		err := seq.ReleaseAndRollbackNonce("arbitrum", 4, 4, func() error {
			close(inRelease)
			time.Sleep(15 * time.Millisecond)
			close(proceedRelease)
			return nil
		})
		if err != nil {
			t.Fatalf("ReleaseAndRollbackNonce failed: %v", err)
		}
		<-proceedRelease
		if got := <-allocatorDone; got != 3 {
			t.Fatalf("concurrent waiter saw lastNonce=%d instead of rolled-back 3", got)
		}

		// Same atomicity check for ForwarderRuntime.
		rt := &ForwarderRuntime{}
		rt.recordNonceLocked("arbitrum", 4)
		inFwd := make(chan struct{})
		fwdDone := make(chan uint64, 1)
		go func() {
			<-inFwd
			unlock := rt.lockChain("arbitrum")
			next, _ := rt.nextMinNonceLocked("arbitrum")
			unlock()
			fwdDone <- next
		}()
		err = rt.ReleaseAndRollbackNonce("arbitrum", 4, 4, func() error {
			close(inFwd)
			time.Sleep(15 * time.Millisecond)
			return nil
		})
		if err != nil {
			t.Fatalf("ForwarderRuntime.ReleaseAndRollbackNonce failed: %v", err)
		}
		if got := <-fwdDone; got != 4 {
			t.Fatalf("concurrent forwarder waiter saw nextMinNonce=%d instead of rolled-back 4", got)
		}
	})

	t.Run("freeNoncePath release rolls back GasSequencer and ForwarderRuntime end-to-end", func(t *testing.T) {
		// 1) Gas job at nonce 0 (confirmed == 0).
		e, mock, chain, entry := setupExecutor(t)
		seq := NewGasSequencer(4)
		e.SetGasSequencer(seq)
		seq.chain("bsc").hasLast = true
		seq.chain("bsc").lastNonce = 0
		chain.payerNonce = "0x0"
		chain.payerPending = "0x0"
		chain.sendError = "intrinsic gas too low"
		gasJob := staleJobForTest(entry, 201)
		gasJob.Status = "gas_pending"
		gasJob.GasPayer = chain.payer
		gasJob.GasNonce = "0"
		gasJob.GasRaw = "0xfeedface"
		gasJob.GasHash = "0xgashash201"
		e.config.StalePendingAge = 45 * time.Minute
		e.config.StalePendingRebroadcastDelay = time.Nanosecond
		expectStaleAge(mock, 201, 100)
		expectStaleRelease(mock, 201)

		released, err := e.releaseStaleTransaction(t.Context(), e.pools["bsc"], gasJob, true, true)
		if err != nil || !released || gasJob.Status != "failed" {
			t.Fatalf("gas freeNoncePath release failed: released=%v status=%s err=%v", released, gasJob.Status, err)
		}
		if seq.chain("bsc").hasLast {
			t.Fatalf("expected GasSequencer hasLast=false after releasing confirmed==0 nonce, got lastNonce=%d", seq.chain("bsc").lastNonce)
		}

		// 2) Forwarder sweep job at nonce 2 (confirmed == 2).
		e2, mock2, chain2, entry2 := setupExecutor(t)
		rt := &ForwarderRuntime{Enabled: true, Treasury: common.HexToAddress(testDestination)}
		rt.recordNonceLocked("bsc", 2)
		e2.SetForwarder(rt)
		chain2.payerNonce = "0x2"
		chain2.payerPending = "0x2"
		chain2.sendError = "intrinsic gas too low"
		fwdJob := staleJobForTest(entry2, 202)
		fwdJob.AddressKind = forwarder.AddressKindCreate2Forwarder
		fwdJob.GasPayer = chain2.payer
		fwdJob.SweepNonce = "2"
		e2.config.StalePendingAge = 45 * time.Minute
		e2.config.StalePendingRebroadcastDelay = time.Nanosecond
		expectStaleAge(mock2, 202, 100)
		expectStaleRelease(mock2, 202)

		released, err = e2.releaseStaleTransaction(t.Context(), e2.pools["bsc"], fwdJob, false, true)
		if err != nil || !released || fwdJob.Status != "failed" {
			t.Fatalf("forwarder freeNoncePath release failed: released=%v status=%s err=%v", released, fwdJob.Status, err)
		}
		if next, ok := rt.nextMinNonceLocked("bsc"); !ok || next != 2 {
			t.Fatalf("forwarder nextMinNonceLocked after releasing nonce 2 = (%d, %v), want (2, true)", next, ok)
		}

		// 3) If markStaleReleased fails to persist, lastNonce MUST NOT roll back.
		e3, mock3, chain3, entry3 := setupExecutor(t)
		seq3 := NewGasSequencer(4)
		e3.SetGasSequencer(seq3)
		seq3.chain("bsc").hasLast = true
		seq3.chain("bsc").lastNonce = 2
		chain3.payerNonce = "0x2"
		chain3.payerPending = "0x2"
		chain3.sendError = "intrinsic gas too low"
		failJob := staleJobForTest(entry3, 203)
		failJob.Status = "gas_pending"
		failJob.GasPayer = chain3.payer
		failJob.GasNonce = "2"
		failJob.GasRaw = "0xfeedface"
		failJob.GasHash = "0xgashash203"
		e3.config.StalePendingAge = 45 * time.Minute
		e3.config.StalePendingRebroadcastDelay = time.Nanosecond
		expectStaleAge(mock3, 203, 100)
		mock3.ExpectExec(`UPDATE sweep_records SET`).WillReturnError(errors.New("db write failure"))

		released, err = e3.releaseStaleTransaction(t.Context(), e3.pools["bsc"], failJob, true, true)
		if err == nil || released || failJob.Status != "gas_pending" {
			t.Fatalf("failed persistence must not release job: released=%v status=%s err=%v", released, failJob.Status, err)
		}
		if !seq3.chain("bsc").hasLast || seq3.chain("bsc").lastNonce != 2 {
			t.Fatalf("failed persistence must not roll back lastNonce: hasLast=%v lastNonce=%d", seq3.chain("bsc").hasLast, seq3.chain("bsc").lastNonce)
		}
	})

	t.Run("concurrent rollback and nonce updates are race-free", func(t *testing.T) {
		seq := NewGasSequencer(4)
		rt := &ForwarderRuntime{}
		chains := []string{"bsc", "ethereum", "polygon"}
		var wg sync.WaitGroup
		for i := 0; i < 24; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				ch := chains[id%len(chains)]
				for step := uint64(0); step < 40; step++ {
					cs := seq.chain(ch)
					cs.mu.Lock()
					cs.lastNonce = step
					cs.hasLast = true
					cs.mu.Unlock()
					if step%3 == 0 {
						_ = seq.ReleaseAndRollbackNonce(ch, step, 0, func() error { return nil })
					} else {
						_ = seq.ReleaseAndRollbackNonce(ch, step, step, func() error { return nil })
					}

					unlock := rt.lockChain(ch)
					rt.recordNonceLocked(ch, step)
					_, _ = rt.nextMinNonceLocked(ch)
					unlock()
					if step%3 == 0 {
						_ = rt.ReleaseAndRollbackNonce(ch, step, 0, func() error { return nil })
					} else {
						_ = rt.ReleaseAndRollbackNonce(ch, step, step, func() error { return nil })
					}
				}
			}(i)
		}
		wg.Wait()
	})
}

func TestOutcomePreservesFailedAndPendingErrorProtectsPersistFailure(t *testing.T) {
	t.Run("outcome maps failed to failed rather than pending", func(t *testing.T) {
		j := &sweepJob{
			PlanEntry: PlanEntry{Chain: "bsc", Address: testDestination, Token: testToken, RawAmount: big.NewInt(100)},
			ID:        301,
			Status:    "failed",
			Error:     staleReleasePrefix + "tx absent on chain; nonce 2 already consumed (latest nonce 4); released",
		}
		out := j.outcome()
		if out.Status != "failed" {
			t.Fatalf("outcome().Status = %q, want %q", out.Status, "failed")
		}
	})

	t.Run("pendingError downgrades failed to pending when persistence failed", func(t *testing.T) {
		resetFailureLog(t, time.Now)
		j := &sweepJob{
			PlanEntry: PlanEntry{Chain: "bsc", Address: testDestination, Token: testToken, RawAmount: big.NewInt(100)},
			ID:        302,
			Status:    "failed",
		}
		out1, _ := pendingError(j, &persistenceError{cause: errors.New("db down")})
		if out1.Status != "pending" {
			t.Fatalf("persistenceError must downgrade failed -> pending, got %q", out1.Status)
		}
		out2, _ := pendingError(j, atStep(StepPersist, errors.New("update failed")))
		if out2.Status != "pending" {
			t.Fatalf("StepPersist error must downgrade failed -> pending, got %q", out2.Status)
		}
		out3, _ := pendingError(j, atStep(StepValidate, errors.New("invalid sweep plan")))
		if out3.Status != "failed" {
			t.Fatalf("non-persistence error on durably failed job must keep status=failed, got %q", out3.Status)
		}
	})

	t.Run("resume after stale release reports failed with zero pending so drain can exit", func(t *testing.T) {
		e, mock, chain, entry := setupExecutor(t)
		chain.txs = map[string]bool{}
		chain.childNonce = "0x4"
		job := staleJobForTest(entry, 303)
		expectStaleRelease(mock, 303)

		out, err := e.resume(context.Background(), job)
		if err != nil {
			t.Fatalf("resume failed: %v", err)
		}
		if out.Status != "failed" {
			t.Fatalf("stale release outcome status = %q, want failed", out.Status)
		}
		var summary Summary
		summary.add(out)
		if summary.Pending != 0 || summary.Failed != 1 {
			t.Fatalf("summary counters wrong after stale release: pending=%d failed=%d", summary.Pending, summary.Failed)
		}
	})

	t.Run("jobError at maxSweepAttempts downgrades to pending when saveJob fails", func(t *testing.T) {
		resetFailureLog(t, time.Now)
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		mock.ExpectExec(`UPDATE sweep_records SET`).WillReturnError(errors.New("connection reset"))

		e := &Executor{store: db}
		job := &sweepJob{
			PlanEntry: PlanEntry{Chain: "bsc", Address: testDestination, Token: testToken, RawAmount: big.NewInt(100)},
			ID:        304,
			Version:   1,
			Revision:  maxSweepAttempts,
			Status:    "planned",
		}
		out, err := e.jobError(context.Background(), job, atStep(StepValidate, errors.New("invalid sweep plan")))
		if err == nil {
			t.Fatal("expected error when saveJob fails")
		}
		if out.Status != "pending" {
			t.Fatalf("failed saveJob at maxSweepAttempts must report pending, got %q", out.Status)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	})
}
