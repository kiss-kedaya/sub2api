package sweeper

import (
	"context"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
)

const (
	sweepConfirmationWait     = 90 * time.Second
	defaultConfirmPollSpacing = 4 * time.Second
	maxConfirmPollSpacing     = 10 * time.Second
)

// RunManualAndWait uses the current balances even below the automatic trigger.
// Copy the executor so concurrent or later scheduled runs keep their threshold.
func (e *Executor) RunManualAndWait(ctx context.Context, dryRun bool) (*Summary, error) {
	manual := *e
	manual.config.GlobalThreshold = 0
	return manual.RunAndWait(ctx, dryRun)
}

// RunAndWait keeps the same operation, database lock and signing authorization
// alive while its persisted gas/token transactions reach confirmation. A
// pending receipt is a normal stage, not the end of a manual sweep. There is
// no detached worker and no new authority after the caller's context expires.
// Each parallel job gets its own bounded confirmation wait budget; slow chains
// return the durable pending result when the budget expires.
func (e *Executor) RunAndWait(ctx context.Context, dryRun bool) (*Summary, error) {
	if dryRun {
		return e.Run(ctx, true)
	}
	run := *e
	run.confirmationTimeout = sweepConfirmationWait
	run.confirmationInterval = defaultConfirmPollSpacing
	return run.Run(ctx, false)
}

// Polling only observes the existing hash. It never signs, replaces a nonce
// or rebroadcasts. Receipt errors still stop progress, and the same canonical
// block, confirmation depth and revert checks apply to every observation.
func (e *Executor) waitForReceipt(ctx context.Context, pool *rpc.Pool, chain, hash string, required uint64, state receiptState) (receiptState, error) {
	if state != receiptAbsent && state != receiptWaiting {
		return state, nil
	}
	deadline := e.confirmationDeadline
	if deadline.IsZero() {
		if e.confirmationTimeout <= 0 {
			return state, nil
		}
		deadline = time.Now().Add(e.confirmationTimeout)
	}
	interval := e.confirmationInterval
	if interval <= 0 {
		interval = defaultConfirmPollSpacing
	}
	waitCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for attempt := 0; ; attempt++ {
		sleep := interval
		if interval >= time.Second && attempt > 0 {
			// Gentle backoff (4s -> 6s -> 8s -> 10s) cuts RPC polling storms.
			sleep = interval + time.Duration(attempt)*2*time.Second
			if sleep > maxConfirmPollSpacing {
				sleep = maxConfirmPollSpacing
			}
		}
		timer := time.NewTimer(sleep)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return state, ctx.Err()
			}
			return state, nil // wait budget exhausted; funds remain pending
		case <-timer.C:
		}
		observed, err := e.checkReceipt(waitCtx, pool, chain, hash, required)
		if err != nil {
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
				return state, nil
			}
			return state, err
		}
		state = observed
		if state == receiptConfirmed || state == receiptReverted {
			return state, nil
		}
	}
}
