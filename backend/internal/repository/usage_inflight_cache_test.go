package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestUsageInflightCacheRoundTrip(t *testing.T) {
	server := miniredis.RunT(t)
	cache := NewUsageInflightCache(redis.NewClient(&redis.Options{Addr: server.Addr()}))
	ctx := context.Background()
	first := 40
	snap := service.UsageInflightSnapshot{
		RequestID: "req-1", UserID: 9, APIKeyID: 3, Model: "deepseek-v4",
		StartedAt: time.Now().Add(-time.Second), FirstTokenMs: &first,
		InputTokens: 12, OutputTokens: 4, ReservedAmount: 1.25, Email: "a@b.c",
	}
	if err := cache.Save(ctx, snap); err != nil {
		t.Fatal(err)
	}
	rows, err := cache.ListUser(ctx, 9)
	if err != nil || len(rows) != 1 || rows[0].ReservedAmount != 1.25 || rows[0].FirstTokenMs == nil || *rows[0].FirstTokenMs != 40 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	all, err := cache.ListAll(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("all=%+v err=%v", all, err)
	}
	if err := cache.Delete(ctx, 9, "req-1"); err != nil {
		t.Fatal(err)
	}
	rows, err = cache.ListUser(ctx, 9)
	if err != nil || len(rows) != 0 {
		t.Fatalf("after delete rows=%+v err=%v", rows, err)
	}
	if err := cache.Save(ctx, snap); err != nil {
		t.Fatal(err)
	}
	rows, _ = cache.ListUser(ctx, 9)
	if len(rows) != 0 {
		t.Fatalf("tombstone should block rewrite, got %+v", rows)
	}
}

func TestUsageInflightCacheBatchSaveAndDelete(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := NewUsageInflightCache(rdb)
	batchStore, ok := store.(service.UsageInflightBatchStore)
	if !ok {
		t.Fatal("usageInflightCache must implement UsageInflightBatchStore")
	}
	ctx := context.Background()

	// Pre-tombstone one request before SaveBatch: MGET must skip it without blocking peers.
	if err := store.Delete(ctx, 1, "req-tombstoned"); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	// Build >200 snapshots across multiple users to cover chunking (>200) and userID deduplication.
	snaps := make([]service.UsageInflightSnapshot, 0, 215)
	snaps = append(snaps, service.UsageInflightSnapshot{
		RequestID: "req-tombstoned", UserID: 1, Model: "claude", StartedAt: now, UpdatedAt: now,
	})
	snaps = append(snaps, service.UsageInflightSnapshot{
		RequestID: "", UserID: 1, Model: "invalid-empty-id", StartedAt: now, UpdatedAt: now,
	})
	snaps = append(snaps, service.UsageInflightSnapshot{
		RequestID: "invalid-user", UserID: 0, Model: "invalid-user", StartedAt: now, UpdatedAt: now,
	})
	for i := 0; i < 210; i++ {
		uid := int64(1 + (i % 5))
		snaps = append(snaps, service.UsageInflightSnapshot{
			RequestID: "req-" + time.Duration(i).String(),
			UserID:    uid,
			APIKeyID:  10 + uid,
			Model:     "gpt-5",
			StartedAt: now,
			UpdatedAt: now,
		})
	}

	if err := batchStore.SaveBatch(ctx, snaps); err != nil {
		t.Fatalf("SaveBatch failed: %v", err)
	}

	// Tombstoned row must NOT exist, while all 210 live rows across 5 users exist.
	all, err := store.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll failed: %v", err)
	}
	if len(all) != 210 {
		t.Fatalf("expected 210 live rows, got %d", len(all))
	}
	for _, row := range all {
		if row.RequestID == "req-tombstoned" {
			t.Fatal("tombstoned row was resurrected by SaveBatch")
		}
	}
	for uid := int64(1); uid <= 5; uid++ {
		if ttl := server.TTL(usageInflightHashKey(uid)); ttl <= 0 {
			t.Fatalf("expected positive TTL on user %d hash, got %v", uid, ttl)
		}
	}

	// Partial DeleteBatch for user 1 (keep some requests alive -> user 1 must stay in users set).
	partialKeys := make([]service.UsageInflightKey, 0, 10)
	for i := 0; i < 5; i++ {
		partialKeys = append(partialKeys, service.UsageInflightKey{
			UserID:    1,
			RequestID: "req-" + time.Duration(i*5).String(),
		})
	}
	// Duplicate key + invalid key should be safely ignored.
	partialKeys = append(partialKeys, partialKeys[0], service.UsageInflightKey{UserID: 0, RequestID: "bad"})
	if err := batchStore.DeleteBatch(ctx, partialKeys); err != nil {
		t.Fatalf("partial DeleteBatch failed: %v", err)
	}
	u1Rows, err := store.ListUser(ctx, 1)
	if err != nil {
		t.Fatalf("ListUser(1) failed: %v", err)
	}
	if len(u1Rows) != 37 { // 42 - 5
		t.Fatalf("expected 37 remaining rows for user 1, got %d", len(u1Rows))
	}
	isMember, err := rdb.SIsMember(ctx, usageInflightUsersKey, "1").Result()
	if err != nil || !isMember {
		t.Fatalf("user 1 should remain in users set while rows remain, isMember=%v err=%v", isMember, err)
	}

	// Delete all remaining 205 rows in one DeleteBatch (>200 chunking) -> users set must become empty.
	allKeys := make([]service.UsageInflightKey, 0, 210)
	for i := 0; i < 210; i++ {
		allKeys = append(allKeys, service.UsageInflightKey{
			UserID:    int64(1 + (i % 5)),
			RequestID: "req-" + time.Duration(i).String(),
		})
	}
	if err := batchStore.DeleteBatch(ctx, allKeys); err != nil {
		t.Fatalf("full DeleteBatch failed: %v", err)
	}
	members, err := rdb.SMembers(ctx, usageInflightUsersKey).Result()
	if err != nil {
		t.Fatalf("SMembers failed: %v", err)
	}
	if len(members) != 0 {
		t.Fatalf("expected empty users set after full DeleteBatch, got %v", members)
	}

	// Re-running SaveBatch on deleted keys must be blocked by tombstones written by DeleteBatch.
	if err := batchStore.SaveBatch(ctx, snaps); err != nil {
		t.Fatalf("post-delete SaveBatch failed: %v", err)
	}
	after, err := store.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll after post-delete SaveBatch failed: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("expected tombstones to block all rewrites, got %d rows", len(after))
	}
}

func TestUsageInflightCacheBatchIsolatesCorruptKeyErrors(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := NewUsageInflightCache(rdb)
	batchStore, ok := store.(service.UsageInflightBatchStore)
	if !ok {
		t.Fatal("usageInflightCache must implement UsageInflightBatchStore")
	}
	ctx := context.Background()

	// Corrupt user 999's inflight hash key to trigger WRONGTYPE inside batch pipelines.
	if err := rdb.Set(ctx, usageInflightHashKey(999), "wrong-type", 0).Err(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Build >200 snapshots with user 999 in chunk 0 and healthy users in both chunk 0 and chunk 1.
	snaps := make([]service.UsageInflightSnapshot, 0, 210)
	snaps = append(snaps, service.UsageInflightSnapshot{
		RequestID: "corrupt-req", UserID: 999, Model: "claude", StartedAt: now, UpdatedAt: now,
	})
	for i := 0; i < 205; i++ {
		uid := int64(1 + (i % 4))
		snaps = append(snaps, service.UsageInflightSnapshot{
			RequestID: "healthy-" + time.Duration(i).String(), UserID: uid, Model: "gpt-5", StartedAt: now, UpdatedAt: now,
		})
	}
	if err := batchStore.SaveBatch(ctx, snaps); err == nil {
		t.Fatal("expected SaveBatch to report WRONGTYPE error for corrupt user key")
	}
	// Healthy users in BOTH chunk 0 and chunk 1 must still have been saved.
	totalSaved := 0
	for uid := int64(1); uid <= 4; uid++ {
		rows, err := store.ListUser(ctx, uid)
		if err != nil {
			t.Fatalf("ListUser(%d) failed: %v", uid, err)
		}
		totalSaved += len(rows)
	}
	if totalSaved != 205 {
		t.Fatalf("expected all 205 healthy rows across chunks to be saved despite one corrupt key, got %d", totalSaved)
	}

	// DeleteBatch with corrupt user 999 + all 205 healthy keys (>200 -> 2 chunks):
	// healthy users must still be removed from usage:inflight:users and chunk 1 must still run.
	delKeys := make([]service.UsageInflightKey, 0, 206)
	delKeys = append(delKeys, service.UsageInflightKey{UserID: 999, RequestID: "corrupt-req"})
	for i := 0; i < 205; i++ {
		delKeys = append(delKeys, service.UsageInflightKey{
			UserID:    int64(1 + (i % 4)),
			RequestID: "healthy-" + time.Duration(i).String(),
		})
	}
	if err := batchStore.DeleteBatch(ctx, delKeys); err == nil {
		t.Fatal("expected DeleteBatch to report WRONGTYPE error for corrupt user key")
	}
	for uid := int64(1); uid <= 4; uid++ {
		isMember, err := rdb.SIsMember(ctx, usageInflightUsersKey, string(rune('0'+uid))).Result()
		if err != nil {
			t.Fatal(err)
		}
		if isMember {
			t.Fatalf("healthy user %d remained orphaned in usage:inflight:users after DeleteBatch with one corrupt key", uid)
		}
		rows, err := store.ListUser(ctx, uid)
		if err != nil {
			t.Fatalf("ListUser(%d) after DeleteBatch failed: %v", uid, err)
		}
		if len(rows) != 0 {
			t.Fatalf("expected all healthy rows for user %d deleted across all chunks, got %d", uid, len(rows))
		}
	}
}

func TestUsageInflightCacheAtomicRemoveEmptyUsersPreservesConcurrentSave(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &usageInflightCache{rdb: rdb}
	ctx := context.Background()

	now := time.Now()
	// User 1 has an active inflight row (simulating a concurrent Save between HLEN==0 and SREM).
	if err := cache.Save(ctx, service.UsageInflightSnapshot{
		RequestID: "concurrent-new", UserID: 1, Model: "gpt-5", StartedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	// User 2 has an empty hash (stale member in usage:inflight:users).
	if err := rdb.SAdd(ctx, usageInflightUsersKey, "2").Err(); err != nil {
		t.Fatal(err)
	}

	if err := cache.removeEmptyUsers(ctx, []int64{1, 2}); err != nil {
		t.Fatalf("removeEmptyUsers failed: %v", err)
	}
	u1Member, err := rdb.SIsMember(ctx, usageInflightUsersKey, "1").Result()
	if err != nil || !u1Member {
		t.Fatalf("user 1 with active hash must NOT be evicted from usage:inflight:users, isMember=%v err=%v", u1Member, err)
	}
	u2Member, err := rdb.SIsMember(ctx, usageInflightUsersKey, "2").Result()
	if err != nil || u2Member {
		t.Fatalf("user 2 with empty hash must be removed from usage:inflight:users, isMember=%v err=%v", u2Member, err)
	}
}
