package middleware

import (
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func BenchmarkPprofHotspot4_UsageInflightSweeperCollectDue(b *testing.B) {
	now := time.Now()

	b.Run("Active2000_NoneDue_DeleteWakeup", func(b *testing.B) {
		sw := newUsageInflightSweeper()
		sw.mu.Lock()
		sw.running = true
		sw.active = make(map[*usageInflightWriteState]struct{}, 2000)
		for i := 0; i < 2000; i++ {
			st := &usageInflightWriteState{
				userID:      int64(i + 1),
				requestID:   fmt.Sprintf("req-%d", i),
				nextFlushAt: now.Add(10 * time.Second),
				snap: service.UsageInflightSnapshot{
					UserID:    int64(i + 1),
					RequestID: fmt.Sprintf("req-%d", i),
				},
			}
			sw.active[st] = struct{}{}
		}
		sw.mu.Unlock()

		// Prime first sweep so scheduled state reflects steady-state delete wakeups.
		_, _, _ = sw.collectDueAndCheckExit(now)

		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			toSave, _, shouldExit := sw.collectDueAndCheckExit(now)
			if len(toSave) != 0 || shouldExit {
				b.Fatalf("unexpected sweep result: toSave=%d shouldExit=%v", len(toSave), shouldExit)
			}
		}
	})

	b.Run("Active2000_FullScan_200Due", func(b *testing.B) {
		sw := newUsageInflightSweeper()
		sw.mu.Lock()
		sw.running = true
		sw.active = make(map[*usageInflightWriteState]struct{}, 2000)
		for i := 0; i < 2000; i++ {
			st := &usageInflightWriteState{
				userID:      int64(i + 1),
				requestID:   fmt.Sprintf("req-%d", i),
				nextFlushAt: now.Add(10 * time.Second),
				snap: service.UsageInflightSnapshot{
					UserID:    int64(i + 1),
					RequestID: fmt.Sprintf("req-%d", i),
				},
			}
			sw.active[st] = struct{}{}
		}
		sw.mu.Unlock()

		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			// Advance clock past nextFlushAt every iteration so a full 200-item batch is due.
			tick := now.Add(time.Duration(i+1) * 30 * time.Second)
			toSave, _, shouldExit := sw.collectDueAndCheckExit(tick)
			if len(toSave) != usageInflightBatchLimit || shouldExit {
				b.Fatalf("unexpected due batch: toSave=%d shouldExit=%v", len(toSave), shouldExit)
			}
		}
	})
}
