package middleware

import (
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func BenchmarkPprofHotspot4_UsageInflightSweeperCollectDue(b *testing.B) {
	now := time.Now()

	seed := func(n int, dueAtFn func(i int) time.Time) *usageInflightSweeper {
		sw := newUsageInflightSweeper()
		sw.mu.Lock()
		sw.running = true
		for i := 0; i < n; i++ {
			dueAt := dueAtFn(i)
			st := &usageInflightWriteState{
				userID:      int64(i + 1),
				requestID:   fmt.Sprintf("req-%d", i),
				nextFlushAt: dueAt,
				sweeper:     sw,
				snap: service.UsageInflightSnapshot{
					UserID:    int64(i + 1),
					RequestID: fmt.Sprintf("req-%d", i),
				},
			}
			sw.registerLocked(st, dueAt)
		}
		sw.mu.Unlock()
		return sw
	}

	b.Run("Active2000_NoneDue_DeleteWakeup", func(b *testing.B) {
		sw := seed(2000, func(int) time.Time { return now.Add(10 * time.Second) })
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
		sw := seed(2000, func(int) time.Time { return now.Add(10 * time.Second) })

		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			tick := now.Add(time.Duration(i+1) * 30 * time.Second)
			toSave, _, shouldExit := sw.collectDueAndCheckExit(tick)
			if len(toSave) != usageInflightBatchLimit || shouldExit {
				b.Fatalf("unexpected due batch: toSave=%d shouldExit=%v", len(toSave), shouldExit)
			}
		}
	})

	b.Run("Active10000_NoneDue_DeleteWakeup", func(b *testing.B) {
		sw := seed(10000, func(int) time.Time { return now.Add(10 * time.Minute) })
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

	b.Run("Active10000_200DueBatch", func(b *testing.B) {
		sw := seed(10000, func(int) time.Time { return now.Add(10 * time.Second) })

		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			tick := now.Add(time.Duration(i+1) * 30 * time.Second)
			toSave, _, shouldExit := sw.collectDueAndCheckExit(tick)
			if len(toSave) != usageInflightBatchLimit || shouldExit {
				b.Fatalf("unexpected due batch: toSave=%d shouldExit=%v", len(toSave), shouldExit)
			}
		}
	})
}
