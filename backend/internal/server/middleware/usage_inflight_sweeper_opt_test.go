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
		sw.active = map[*usageInflightWriteState]struct{}{st: {}}
		sw.mu.Unlock()

		// Initial sweep populates nextActiveFlushAt.
		toSave, nextWake, shouldExit := sw.collectDueAndCheckExit(now)
		if len(toSave) != 0 || shouldExit || !nextWake.Equal(st.nextFlushAt) {
			t.Fatalf("unexpected initial sweep: toSave=%d nextWake=%v shouldExit=%v", len(toSave), nextWake, shouldExit)
		}

		// Delete wakeup before nextActiveFlushAt takes O(1) fast path without scanning.
		toSave, nextWake, shouldExit = sw.collectDueAndCheckExit(now.Add(2 * time.Second))
		if len(toSave) != 0 || shouldExit || !nextWake.Equal(st.nextFlushAt) {
			t.Fatalf("unexpected fast-path sweep: toSave=%d nextWake=%v shouldExit=%v", len(toSave), nextWake, shouldExit)
		}

		// First non-padding byte on a persisted state marks dirty and bypasses fast path immediately.
		st.note(12, http.Header{"Content-Type": {"text/event-stream"}}, false)
		toSave, _, shouldExit = sw.collectDueAndCheckExit(now.Add(3 * time.Second))
		if len(toSave) != 1 || shouldExit || toSave[0].snap.RequestID != "req-1" {
			t.Fatalf("dirty persisted state must flush immediately, got toSave=%d shouldExit=%v", len(toSave), shouldExit)
		}

		// Re-prime nextActiveFlushAt after dirty flush (now st.nextFlushAt == now+18s).
		toSave, nextWake, shouldExit = sw.collectDueAndCheckExit(now.Add(4 * time.Second))
		if len(toSave) != 0 || shouldExit || !nextWake.Equal(now.Add(3*time.Second+usageInflightRefreshInterval)) {
			t.Fatalf("unexpected post-dirty sweep: toSave=%d nextWake=%v shouldExit=%v", len(toSave), nextWake, shouldExit)
		}

		// Registering a new state with an earlier nextFlushAt tightens nextActiveFlushAt.
		earlierAt := now.Add(5 * time.Second)
		st2 := &usageInflightWriteState{
			userID:      2,
			requestID:   "req-2",
			nextFlushAt: earlierAt,
			sweeper:     sw,
			snap:        service.UsageInflightSnapshot{UserID: 2, RequestID: "req-2", StartedAt: now},
		}
		sw.mu.Lock()
		sw.active[st2] = struct{}{}
		sw.activeGen++
		if !sw.nextActiveFlushAt.IsZero() && earlierAt.Before(sw.nextActiveFlushAt) {
			sw.nextActiveFlushAt = earlierAt
		}
		sw.mu.Unlock()

		toSave, _, shouldExit = sw.collectDueAndCheckExit(earlierAt)
		if len(toSave) != 1 || shouldExit || toSave[0].snap.RequestID != "req-2" {
			t.Fatalf("earlier registered state must flush on time, got toSave=%d shouldExit=%v", len(toSave), shouldExit)
		}
	})

	t.Run("burst_above_retain_cap_drops_oversized_states_scratch", func(t *testing.T) {
		sw := newUsageInflightSweeper()
		now := time.Now()
		n := usageInflightStatesScratchRetainCap + 512
		sw.mu.Lock()
		sw.running = true
		sw.active = make(map[*usageInflightWriteState]struct{}, n)
		for i := 0; i < n; i++ {
			st := &usageInflightWriteState{
				userID:      int64(i + 1),
				requestID:   fmt.Sprintf("burst-%d", i),
				nextFlushAt: now.Add(time.Minute),
			}
			sw.active[st] = struct{}{}
		}
		sw.mu.Unlock()

		toSave, _, shouldExit := sw.collectDueAndCheckExit(now)
		if len(toSave) != 0 || shouldExit {
			t.Fatalf("unexpected burst sweep: toSave=%d shouldExit=%v", len(toSave), shouldExit)
		}
		if sw.sweepScratch.states != nil {
			t.Fatalf("oversized states scratch must be released, got cap=%d", cap(sw.sweepScratch.states))
		}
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

			// Idle sweeper must have released all scratch slices.
			sw.mu.Lock()
			hasScratch := sw.sweepScratch.states != nil || sw.sweepScratch.toSave != nil || sw.sweepScratch.closedStates != nil ||
				sw.sweepScratch.deleteBatch != nil || sw.sweepScratch.deleteKeys != nil || sw.sweepScratch.snaps != nil
			sw.mu.Unlock()
			if hasScratch {
				t.Fatalf("round %d: idle sweeper retained scratch buffers", round)
			}
		}
	})
}
