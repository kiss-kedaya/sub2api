package middleware

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestUsageInflightSweeperFastPathDirtyEarlyRegisterAndCap(t *testing.T) {
	t.Run("fast_path_skips_scan_until_due_or_dirty_or_earlier_register", func(t *testing.T) {
		sw := newUsageInflightSweeper()
		now := time.Now()
		st := &usageInflightWriteState{
			userID:      1,
			requestID:   "req-1",
			persisted:   true,
			nextFlushAt: now.Add(10 * time.Second),
			sweeper:     sw,
			snap:        service.UsageInflightSnapshot{UserID: 1, RequestID: "req-1", StartedAt: now},
		}
		sw.mu.Lock()
		sw.running = true
		sw.registerLocked(st, st.nextFlushAt)
		sw.mu.Unlock()

		// Initial sweep checks heap root in O(1) and returns st.nextFlushAt.
		toSave, nextWake, shouldExit := sw.collectDueAndCheckExit(now)
		if len(toSave) != 0 || shouldExit || !nextWake.Equal(st.nextFlushAt) {
			t.Fatalf("unexpected initial sweep: toSave=%d nextWake=%v shouldExit=%v", len(toSave), nextWake, shouldExit)
		}

		// Delete wakeup before earliest due time takes O(1) fast path without scanning.
		toSave, nextWake, shouldExit = sw.collectDueAndCheckExit(now.Add(2 * time.Second))
		if len(toSave) != 0 || shouldExit || !nextWake.Equal(st.nextFlushAt) {
			t.Fatalf("unexpected fast-path sweep: toSave=%d nextWake=%v shouldExit=%v", len(toSave), nextWake, shouldExit)
		}

		// First non-padding byte on a persisted state marks dirty and promotes it to heap root immediately.
		st.note(12, http.Header{"Content-Type": {"text/event-stream"}}, false)
		toSave, _, shouldExit = sw.collectDueAndCheckExit(now.Add(3 * time.Second))
		if len(toSave) != 1 || shouldExit || toSave[0].snap.RequestID != "req-1" {
			t.Fatalf("dirty persisted state must flush immediately, got toSave=%d shouldExit=%v", len(toSave), shouldExit)
		}

		// Next sweep peeks heap root (now st.nextFlushAt == now+18s).
		toSave, nextWake, shouldExit = sw.collectDueAndCheckExit(now.Add(4 * time.Second))
		if len(toSave) != 0 || shouldExit || !nextWake.Equal(now.Add(3*time.Second+usageInflightRefreshInterval)) {
			t.Fatalf("unexpected post-dirty sweep: toSave=%d nextWake=%v shouldExit=%v", len(toSave), nextWake, shouldExit)
		}

		// Registering a new state with an earlier nextFlushAt promotes it to the heap root.
		earlierAt := now.Add(5 * time.Second)
		st2 := &usageInflightWriteState{
			userID:      2,
			requestID:   "req-2",
			nextFlushAt: earlierAt,
			sweeper:     sw,
			snap:        service.UsageInflightSnapshot{UserID: 2, RequestID: "req-2", StartedAt: now},
		}
		sw.mu.Lock()
		sw.registerLocked(st2, earlierAt)
		sw.mu.Unlock()

		toSave, _, shouldExit = sw.collectDueAndCheckExit(earlierAt)
		if len(toSave) != 1 || shouldExit || toSave[0].snap.RequestID != "req-2" {
			t.Fatalf("earlier registered state must flush on time, got toSave=%d shouldExit=%v", len(toSave), shouldExit)
		}
	})

	t.Run("high_concurrency_10k_active_visits_only_due_and_bounds_scratch", func(t *testing.T) {
		sw := newUsageInflightSweeper()
		now := time.Now()
		const total = 10000
		const dueCount = 15
		states := make([]*usageInflightWriteState, total)

		sw.mu.Lock()
		sw.running = true
		for i := 0; i < total; i++ {
			dueAt := now.Add(10 * time.Minute)
			if i < dueCount {
				dueAt = now.Add(-time.Duration(dueCount-i) * time.Millisecond)
			}
			st := &usageInflightWriteState{
				userID:      int64(i + 1),
				requestID:   fmt.Sprintf("hc-%d", i),
				nextFlushAt: dueAt,
				sweeper:     sw,
				snap: service.UsageInflightSnapshot{
					UserID:    int64(i + 1),
					RequestID: fmt.Sprintf("hc-%d", i),
					StartedAt: now,
				},
			}
			states[i] = st
			sw.registerLocked(st, dueAt)
		}
		sw.mu.Unlock()

		// Sweep collects ONLY the 15 due entries and leaves scratch bounded to batch size (never 10k).
		toSave, nextWake, shouldExit := sw.collectDueAndCheckExit(now)
		if len(toSave) != dueCount || shouldExit {
			t.Fatalf("expected %d due saves, got toSave=%d shouldExit=%v", dueCount, len(toSave), shouldExit)
		}
		expectedNext := now.Add(usageInflightRefreshInterval)
		if !nextWake.Equal(expectedNext) {
			t.Fatalf("expected nextWake=%v, got %v", expectedNext, nextWake)
		}
		if cap(sw.sweepScratch.states) > usageInflightBatchLimit {
			t.Fatalf("states scratch grew beyond batch limit: cap=%d limit=%d", cap(sw.sweepScratch.states), usageInflightBatchLimit)
		}

		// Marking a single persisted state dirty promotes ONLY that state to root without scanning 10k.
		states[0].note(16, http.Header{"Content-Type": {"text/event-stream"}}, false)
		toSave, _, shouldExit = sw.collectDueAndCheckExit(now.Add(time.Second))
		if len(toSave) != 1 || shouldExit || toSave[0].snap.RequestID != "hc-0" {
			t.Fatalf("dirty state must flush in O(log N) without scanning 10k, got len=%d shouldExit=%v", len(toSave), shouldExit)
		}

		// All 10k due at once: drains in bounded 200-item batches with zero scratch growth past 200.
		allDueNow := now.Add(20 * time.Minute)
		flushed := 0
		batches := 0
		for {
			batch, _, exit := sw.collectDueAndCheckExit(allDueNow)
			if exit {
				t.Fatal("sweeper exited while 10k states remained active")
			}
			if len(batch) == 0 {
				break
			}
			if len(batch) > usageInflightBatchLimit {
				t.Fatalf("batch exceeded limit: %d", len(batch))
			}
			flushed += len(batch)
			batches++
		}
		if flushed != total || batches != total/usageInflightBatchLimit {
			t.Fatalf("expected %d flushed across %d batches, got flushed=%d batches=%d", total, total/usageInflightBatchLimit, flushed, batches)
		}
		if cap(sw.sweepScratch.states) > usageInflightBatchLimit {
			t.Fatalf("states scratch exceeded batch limit after draining 10k: cap=%d", cap(sw.sweepScratch.states))
		}

		// Unregister 9,800 states -> heap backing array shrinks below burst peak.
		sw.mu.Lock()
		peakCap := cap(sw.heap)
		sw.mu.Unlock()
		for i := 0; i < total-200; i++ {
			sw.unregister(states[i], service.UsageInflightKey{}, false)
		}
		sw.mu.Lock()
		shrunkCap := cap(sw.heap)
		remaining := sw.activeCount
		sw.mu.Unlock()
		if remaining != 200 || shrunkCap >= peakCap {
			t.Fatalf("expected heap to shrink after burst drop: remaining=%d peakCap=%d shrunkCap=%d", remaining, peakCap, shrunkCap)
		}

		// Unregister remaining 200 states -> heap and scratch release completely on exit.
		for i := total - 200; i < total; i++ {
			sw.unregister(states[i], service.UsageInflightKey{}, false)
		}
		_, _, shouldExit = sw.collectDueAndCheckExit(allDueNow)
		if !shouldExit {
			t.Fatal("expected clean exit after all states unregistered")
		}
		sw.mu.Lock()
		if sw.heap != nil || sw.activeCount != 0 || sw.sweepScratch.states != nil {
			sw.mu.Unlock()
			t.Fatalf("expected heap and scratch released on exit")
		}
		sw.mu.Unlock()
	})

	t.Run("concurrent_register_note_unregister_and_restart_race_safe", func(t *testing.T) {
		store := &flakyDeleteUsageInflightStore{}
		service.SetUsageInflightStore(store)
		t.Cleanup(func() { service.SetUsageInflightStore(nil) })

		sw := newUsageInflightSweeper()
		for round := 0; round < 2; round++ {
			var wg sync.WaitGroup
			for g := 0; g < 8; g++ {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					for i := 0; i < 40; i++ {
						now := time.Now()
						reqID := fmt.Sprintf("r%d-g%d-i%d", round, id, i)
						st := &usageInflightWriteState{
							requestCtx:  context.Background(),
							userID:      int64(id + 1),
							requestID:   reqID,
							nextFlushAt: now, // due immediately
							sweeper:     sw,
							snap: service.UsageInflightSnapshot{
								UserID:    int64(id + 1),
								RequestID: reqID,
								StartedAt: now,
							},
						}
						sw.register(st, st.nextFlushAt)
						st.note(16, http.Header{"Content-Type": {"text/event-stream"}}, false)
						st.mu.Lock()
						st.closed = true
						persisted := st.persisted
						st.mu.Unlock()
						sw.unregister(st, service.UsageInflightKey{UserID: st.userID, RequestID: reqID}, persisted)
					}
				}(g)
			}
			wg.Wait()
			waitForSweeperIdle(t, sw, 5*time.Second)

			// Idle sweeper must have released heap and all scratch slices.
			sw.mu.Lock()
			hasScratch := sw.heap != nil || sw.sweepScratch.states != nil || sw.sweepScratch.requeue != nil ||
				sw.sweepScratch.toSave != nil || sw.sweepScratch.closedStates != nil ||
				sw.sweepScratch.deleteBatch != nil || sw.sweepScratch.deleteKeys != nil || sw.sweepScratch.snaps != nil
			sw.mu.Unlock()
			if hasScratch {
				t.Fatalf("round %d: idle sweeper retained scratch buffers", round)
			}
		}
	})
}
