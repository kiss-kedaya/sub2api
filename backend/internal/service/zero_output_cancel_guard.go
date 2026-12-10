package service

import (
	"context"
	"sync"
	"time"
)

const (
	cancelGuardShardCount        = 64
	cancelGuardSlotDuration      = 5 * time.Minute
	cancelGuardSlotCount         = 12 // 12 * 5m = 60m rolling 1h window
	cancelGuardMaxUsersPerShard  = 4096
	cancelGuardStaleUserIdleTime = 2 * time.Hour
)

// ZeroOutputCancelGuardStore is an optional distributed store (e.g. Redis)
// backing per-user 1h zero-output client-cancel counters across replicas.
// When nil or failing, ZeroOutputCancelGuard falls back seamlessly to its
// sharded in-memory 12x5m sliding-window ring buffer.
type ZeroOutputCancelGuardStore interface {
	Observe1h(ctx context.Context, userID int64, isWaivedCancel bool, now time.Time) (waived int64, total int64, err error)
	Read1h(ctx context.Context, userID int64, now time.Time) (waived int64, total int64, err error)
}

type cancelGuardSlot struct {
	slotID        int64
	total         uint32
	waivedCancels uint32
}

type cancelGuardUserBucket struct {
	slots      [cancelGuardSlotCount]cancelGuardSlot
	lastSlotID int64
}

type cancelGuardShard struct {
	mu    sync.Mutex
	users map[int64]*cancelGuardUserBucket
}

// ZeroOutputCancelGuard tracks per-user 1h request & waived client-cancel
// counts in a lightweight sharded sliding bucket to protect against scripted
// free-cancel abuse without blocking normal users.
type ZeroOutputCancelGuard struct {
	store  ZeroOutputCancelGuardStore
	shards [cancelGuardShardCount]cancelGuardShard
}

// NewZeroOutputCancelGuard creates a new in-memory (optionally store-backed)
// 1h high-cancel soft guard.
func NewZeroOutputCancelGuard(store ZeroOutputCancelGuardStore) *ZeroOutputCancelGuard {
	g := &ZeroOutputCancelGuard{store: store}
	for i := range g.shards {
		g.shards[i].users = make(map[int64]*cancelGuardUserBucket)
	}
	return g
}

// ObserveRequest records a completed request for userID in the 1h sliding window.
// When isWaivedCancel is true, it increments both total and waivedCancels.
func (g *ZeroOutputCancelGuard) ObserveRequest(ctx context.Context, userID int64, isWaivedCancel bool, now time.Time) {
	if g == nil || userID <= 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	if g.store != nil {
		if _, _, err := g.store.Observe1h(ctx, userID, isWaivedCancel, now); err == nil {
			return
		}
	}
	g.observeMemory(userID, isWaivedCancel, now)
}

// ShouldSkipNoneWaiver reports whether userID has reached or exceeded the 1h
// waived client-cancel threshold AND cancel ratio threshold, meaning the soft
// guard should skip waiving a "none"-progress ClientDisconnect.
func (g *ZeroOutputCancelGuard) ShouldSkipNoneWaiver(ctx context.Context, userID int64, now time.Time, cfg ZeroOutputBillingSettings) (blocked bool, waived int64, total int64) {
	if g == nil || !cfg.CancelGuardEnabled || userID <= 0 || cfg.CancelGuardHourlyLimit <= 0 {
		return false, 0, 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	if g.store != nil {
		if w, t, err := g.store.Read1h(ctx, userID, now); err == nil {
			waived, total = w, t
		} else {
			waived, total = g.readMemory(userID, now)
		}
	} else {
		waived, total = g.readMemory(userID, now)
	}
	if waived < int64(cfg.CancelGuardHourlyLimit) {
		return false, waived, total
	}
	if total <= 0 {
		return false, waived, total
	}
	ratio := float64(waived) / float64(total)
	return ratio >= cfg.CancelGuardRatio, waived, total
}

func cancelGuardSlotID(now time.Time) int64 {
	return now.Unix() / int64(cancelGuardSlotDuration/time.Second)
}

func (g *ZeroOutputCancelGuard) shardFor(userID int64) *cancelGuardShard {
	idx := uint64(userID) % cancelGuardShardCount
	return &g.shards[idx]
}

func (g *ZeroOutputCancelGuard) observeMemory(userID int64, isWaivedCancel bool, now time.Time) {
	shard := g.shardFor(userID)
	slotID := cancelGuardSlotID(now)
	slotIdx := int(slotID % cancelGuardSlotCount)
	if slotIdx < 0 {
		slotIdx += cancelGuardSlotCount
	}

	shard.mu.Lock()
	defer shard.mu.Unlock()

	if shard.users == nil {
		shard.users = make(map[int64]*cancelGuardUserBucket)
	}
	b, ok := shard.users[userID]
	if !ok {
		if len(shard.users) >= cancelGuardMaxUsersPerShard {
			staleCutoff := slotID - int64(cancelGuardStaleUserIdleTime/cancelGuardSlotDuration)
			for uid, existing := range shard.users {
				if existing.lastSlotID < staleCutoff {
					delete(shard.users, uid)
				}
			}
			// If still full after pruning stale entries, avoid unbounded map growth.
			if len(shard.users) >= cancelGuardMaxUsersPerShard {
				return
			}
		}
		b = &cancelGuardUserBucket{}
		shard.users[userID] = b
	}

	slot := &b.slots[slotIdx]
	if slot.slotID != slotID {
		slot.slotID = slotID
		slot.total = 0
		slot.waivedCancels = 0
	}
	slot.total++
	if isWaivedCancel {
		slot.waivedCancels++
	}
	b.lastSlotID = slotID
}

func (g *ZeroOutputCancelGuard) readMemory(userID int64, now time.Time) (waived int64, total int64) {
	shard := g.shardFor(userID)
	nowSlot := cancelGuardSlotID(now)
	minSlot := nowSlot - (cancelGuardSlotCount - 1)

	shard.mu.Lock()
	defer shard.mu.Unlock()

	b, ok := shard.users[userID]
	if !ok || b == nil {
		return 0, 0
	}
	for i := range b.slots {
		if b.slots[i].slotID >= minSlot && b.slots[i].slotID <= nowSlot {
			total += int64(b.slots[i].total)
			waived += int64(b.slots[i].waivedCancels)
		}
	}
	return waived, total
}

// ZeroOutputCancelGuard returns the process-shared 1h high-cancel soft guard
// attached to this SettingService (nil when s == nil so isolated unit tests
// without a SettingService never share mutable state).
func (s *SettingService) ZeroOutputCancelGuard() *ZeroOutputCancelGuard {
	if s == nil {
		return nil
	}
	s.zeroOutputCancelGuardOnce.Do(func() {
		if s.zeroOutputCancelGuard == nil {
			s.zeroOutputCancelGuard = NewZeroOutputCancelGuard(nil)
		}
	})
	return s.zeroOutputCancelGuard
}

// SetZeroOutputCancelGuard overrides the cancel guard instance on SettingService
// (used for Redis-backed wiring or deterministic unit tests).
func (s *SettingService) SetZeroOutputCancelGuard(guard *ZeroOutputCancelGuard) {
	if s == nil {
		return
	}
	s.zeroOutputCancelGuardOnce.Do(func() {})
	s.zeroOutputCancelGuard = guard
}
