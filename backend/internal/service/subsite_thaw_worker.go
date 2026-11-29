package service

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	subsiteThawLeaderLockKey = "leader:lock:subsite-commission-thaw"
	subsiteThawLeaderLockTTL = 3 * time.Minute
	subsiteThawDefaultTick   = 5 * time.Minute
	subsiteThawBatchLimit    = 200
	subsiteThawMaxBatches    = 20
	subsiteThawBatchTimeout  = 20 * time.Second
)

// SubsiteCommissionThawWorker periodically thaws matured frozen subsite
// commission ledger entries into available_commission (netting debt_balance
// first). Protected by a distributed leader lock (Redis + PG advisory fallback)
// so only one instance sweeps per cycle.
type SubsiteCommissionThawWorker struct {
	repo       SubsiteRepository
	interval   time.Duration
	batchLimit int
	stopCh     chan struct{}
	stopOnce   sync.Once
	wg         sync.WaitGroup

	lockCache  LeaderLockCache
	db         *sql.DB
	instanceID string
}

func NewSubsiteCommissionThawWorker(repo SubsiteRepository, interval time.Duration) *SubsiteCommissionThawWorker {
	if interval <= 0 {
		interval = subsiteThawDefaultTick
	}
	return &SubsiteCommissionThawWorker{
		repo:       repo,
		interval:   interval,
		batchLimit: subsiteThawBatchLimit,
		stopCh:     make(chan struct{}),
		instanceID: uuid.NewString(),
	}
}

// SetLeaderLock injects the distributed leader-lock cache and DB fallback.
func (w *SubsiteCommissionThawWorker) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if w == nil {
		return
	}
	w.lockCache = lockCache
	w.db = db
}

// Start launches the periodic thaw loop until Stop is called.
func (w *SubsiteCommissionThawWorker) Start() {
	if w == nil || w.repo == nil || w.interval <= 0 {
		return
	}
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()

		w.RunOnce(context.Background())
		for {
			select {
			case <-ticker.C:
				w.RunOnce(context.Background())
			case <-w.stopCh:
				return
			}
		}
	}()
}

// Stop signals the thaw loop to exit and waits for any in-flight sweep to finish.
func (w *SubsiteCommissionThawWorker) Stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
	w.wg.Wait()
}

// RunOnce executes one leader-locked thaw cycle, draining up to subsiteThawMaxBatches
// batches of matured frozen commissions. Exported for deterministic unit testing.
func (w *SubsiteCommissionThawWorker) RunOnce(ctx context.Context) *SubsiteThawResult {
	if w == nil || w.repo == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	lockCtx, lockCancel := context.WithTimeout(ctx, 2*time.Second)
	release, ok := tryAcquireSingletonLeaderLock(lockCtx, w.lockCache, w.db, subsiteThawLeaderLockKey, w.instanceID, subsiteThawLeaderLockTTL)
	lockCancel()
	if !ok {
		return nil
	}
	defer release()

	batchLimit := w.batchLimit
	if batchLimit <= 0 {
		batchLimit = subsiteThawBatchLimit
	}

	total := &SubsiteThawResult{}
	for batch := 0; batch < subsiteThawMaxBatches; batch++ {
		if ctx.Err() != nil {
			break
		}
		batchCtx, cancel := context.WithTimeout(ctx, subsiteThawBatchTimeout)
		res, err := w.repo.ThawDueCommissionsAtomic(batchCtx, time.Now().UTC(), batchLimit)
		cancel()
		if err != nil {
			slog.Error("[SubsiteCommissionThaw] thaw batch failed", "batch", batch, "error", err)
			break
		}
		if res == nil || res.ThawedCount == 0 {
			break
		}
		total.ThawedCount += res.ThawedCount
		total.ThawedAmount = total.ThawedAmount.Add(res.ThawedAmount)
		total.DebtOffset = total.DebtOffset.Add(res.DebtOffset)
		if res.ThawedCount < batchLimit {
			break
		}
	}

	if total.ThawedCount > 0 {
		slog.Info("[SubsiteCommissionThaw] thawed matured subsite commissions",
			"count", total.ThawedCount,
			"thawed_amount", total.ThawedAmount.StringFixed(8),
			"debt_offset", total.DebtOffset.StringFixed(8),
		)
	}
	return total
}
