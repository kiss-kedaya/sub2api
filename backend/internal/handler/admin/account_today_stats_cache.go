package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"golang.org/x/sync/singleflight"
)

const (
	accountPerIDStatsCacheTTL        = 60 * time.Second
	accountPerIDStatsCacheMaxEntries = 4096
	accountPerIDStatsRedisTimeout    = 300 * time.Millisecond
)

var accountTodayStatsLoadSlots = make(chan struct{}, 8)
var accountTodayStatsBatchCache = newNamedSnapshotCacheWithLoadSlots("account-today-stats-batch", accountPerIDStatsCacheTTL, accountTodayStatsLoadSlots)

type accountStatsCacheEntry[T any] struct {
	stats     T
	expiresAt time.Time
}

type accountStatsPerIDCache[T any] struct {
	mu        sync.RWMutex
	entries   map[string]accountStatsCacheEntry[T]
	sf        singleflight.Group
	ttl       time.Duration
	namespace string
	loadSlots chan struct{}
}

func newAccountStatsPerIDCache[T any](namespace string, ttl time.Duration, loadSlots chan struct{}) *accountStatsPerIDCache[T] {
	return &accountStatsPerIDCache[T]{
		entries:   make(map[string]accountStatsCacheEntry[T], 256),
		ttl:       ttl,
		namespace: namespace,
		loadSlots: loadSlots,
	}
}

var (
	accountTodayStatsPerIDCache  = newAccountStatsPerIDCache[service.WindowStats]("acc_today", accountPerIDStatsCacheTTL, accountTodayStatsLoadSlots)
	accountWindowStatsPerIDCache = newAccountStatsPerIDCache[usagestats.AccountStats]("acc_win", accountPerIDStatsCacheTTL, accountTodayStatsLoadSlots)
)

func (c *accountStatsPerIDCache[T]) redisKey(key string) string {
	return fmt.Sprintf("sub2api:admin:%s:v1:%s", c.namespace, key)
}

func (c *accountStatsPerIDCache[T]) getLocalBatch(keys []string, now time.Time) (map[string]T, []string) {
	hits := make(map[string]T, len(keys))
	missed := make([]string, 0, len(keys))
	c.mu.RLock()
	for _, k := range keys {
		if entry, ok := c.entries[k]; ok && now.Before(entry.expiresAt) {
			hits[k] = entry.stats
		} else {
			missed = append(missed, k)
		}
	}
	c.mu.RUnlock()
	return hits, missed
}

func (c *accountStatsPerIDCache[T]) setLocalBatch(values map[string]T, now time.Time) {
	if len(values) == 0 {
		return
	}
	expiresAt := now.Add(c.ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]accountStatsCacheEntry[T], 256)
	}
	if len(c.entries)+len(values) > accountPerIDStatsCacheMaxEntries {
		for k, entry := range c.entries {
			if !now.Before(entry.expiresAt) {
				delete(c.entries, k)
			}
		}
		for len(c.entries)+len(values) > accountPerIDStatsCacheMaxEntries {
			for k := range c.entries {
				delete(c.entries, k)
				break
			}
		}
	}
	for k, stats := range values {
		c.entries[k] = accountStatsCacheEntry[T]{
			stats:     stats,
			expiresAt: expiresAt,
		}
	}
}

func (c *accountStatsPerIDCache[T]) getSharedBatch(keys []string) (map[string]T, []string) {
	hits := make(map[string]T)
	client := reportCacheRedis.Load()
	if client == nil || len(keys) == 0 {
		return hits, keys
	}
	rKeys := make([]string, len(keys))
	for i, k := range keys {
		rKeys[i] = c.redisKey(k)
	}
	opCtx, cancel := context.WithTimeout(context.Background(), accountPerIDStatsRedisTimeout)
	defer cancel()
	vals, err := client.MGet(opCtx, rKeys...).Result()
	if err != nil {
		return hits, keys
	}
	missed := make([]string, 0, len(keys))
	for i, k := range keys {
		if i >= len(vals) || vals[i] == nil {
			missed = append(missed, k)
			continue
		}
		var raw []byte
		switch v := vals[i].(type) {
		case string:
			raw = []byte(v)
		case []byte:
			raw = v
		default:
			missed = append(missed, k)
			continue
		}
		var stats T
		if json.Unmarshal(raw, &stats) != nil {
			missed = append(missed, k)
			continue
		}
		hits[k] = stats
	}
	return hits, missed
}

func (c *accountStatsPerIDCache[T]) setSharedBatch(values map[string]T) {
	client := reportCacheRedis.Load()
	if client == nil || len(values) == 0 {
		return
	}
	opCtx, cancel := context.WithTimeout(context.Background(), accountPerIDStatsRedisTimeout)
	defer cancel()
	pipe := client.Pipeline()
	queued := 0
	for k, stats := range values {
		raw, err := json.Marshal(stats)
		if err != nil {
			continue
		}
		pipe.Set(opCtx, c.redisKey(k), raw, c.ttl)
		queued++
	}
	if queued == 0 {
		return
	}
	_, _ = pipe.Exec(opCtx)
}

func (c *accountStatsPerIDCache[T]) loadBatch(
	ctx context.Context,
	ids []int64,
	keyForID func(int64) string,
	loader func(ctx context.Context, missedIDs []int64) (map[int64]*T, error),
) (map[int64]*T, bool, error) {
	result := make(map[int64]*T, len(ids))
	if len(ids) == 0 {
		return result, true, nil
	}
	now := time.Now()
	keys := make([]string, len(ids))
	keyToID := make(map[string]int64, len(ids))
	for i, id := range ids {
		k := keyForID(id)
		keys[i] = k
		keyToID[k] = id
	}
	localHits, missedKeys := c.getLocalBatch(keys, now)
	for k, stats := range localHits {
		val := stats
		result[keyToID[k]] = &val
	}
	if len(missedKeys) == 0 {
		return result, true, nil
	}

	sharedHits, stillMissedKeys := c.getSharedBatch(missedKeys)
	if len(sharedHits) > 0 {
		c.setLocalBatch(sharedHits, now)
		for k, stats := range sharedHits {
			val := stats
			result[keyToID[k]] = &val
		}
	}
	if len(stillMissedKeys) == 0 {
		return result, true, nil
	}

	sort.Strings(stillMissedKeys)
	sfKey := strings.Join(stillMissedKeys, ",")
	ch := c.sf.DoChan(sfKey, func() (any, error) {
		now := time.Now()
		reLocal, remKeys := c.getLocalBatch(stillMissedKeys, now)
		if len(remKeys) == 0 {
			return reLocal, nil
		}
		reShared, dbKeys := c.getSharedBatch(remKeys)
		if len(reShared) > 0 {
			c.setLocalBatch(reShared, now)
			for k, stats := range reShared {
				reLocal[k] = stats
			}
		}
		if len(dbKeys) == 0 {
			return reLocal, nil
		}

		slots := c.loadSlots
		if slots == nil {
			slots = accountTodayStatsLoadSlots
		}
		loadCtx, cancel := reportCacheLoadContext(ctx)
		defer cancel()
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-loadCtx.Done():
			return nil, loadCtx.Err()
		}

		missedIDs := make([]int64, 0, len(dbKeys))
		for _, k := range dbKeys {
			missedIDs = append(missedIDs, keyToID[k])
		}
		sort.Slice(missedIDs, func(i, j int) bool { return missedIDs[i] < missedIDs[j] })
		loaded, err := loader(loadCtx, missedIDs)
		if err != nil {
			return nil, err
		}
		toStore := make(map[string]T, len(missedIDs))
		for _, id := range missedIDs {
			k := keyForID(id)
			var stats T
			if item := loaded[id]; item != nil {
				stats = *item
			}
			toStore[k] = stats
			reLocal[k] = stats
		}
		c.setLocalBatch(toStore, time.Now())
		c.setSharedBatch(toStore)
		return reLocal, nil
	})
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, false, res.Err
		}
		loaded, ok := res.Val.(map[string]T)
		if !ok {
			return nil, false, errors.New("account per-id stats cache: unexpected payload type")
		}
		for _, k := range stillMissedKeys {
			val := loaded[k]
			result[keyToID[k]] = &val
		}
		return result, false, nil
	}
}

func loadAccountTodayStatsPerID(
	ctx context.Context,
	accountIDs []int64,
	loader func(ctx context.Context, missedIDs []int64) (map[int64]*service.WindowStats, error),
) (map[int64]*service.WindowStats, bool, error) {
	day := timezone.Today().Format("2006-01-02")
	return accountTodayStatsPerIDCache.loadBatch(ctx, accountIDs, func(id int64) string {
		return day + ":" + strconv.FormatInt(id, 10)
	}, loader)
}

func loadAccountWindowStatsByStartPerID(
	ctx context.Context,
	starts map[int64]time.Time,
	loader func(ctx context.Context, missedStarts map[int64]time.Time) (map[int64]*usagestats.AccountStats, error),
) (map[int64]*usagestats.AccountStats, bool, error) {
	ids := make([]int64, 0, len(starts))
	for id := range starts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return accountWindowStatsPerIDCache.loadBatch(ctx, ids, func(id int64) string {
		return strconv.FormatInt(id, 10) + ":" + starts[id].UTC().Truncate(time.Minute).Format(time.RFC3339)
	}, func(loadCtx context.Context, missedIDs []int64) (map[int64]*usagestats.AccountStats, error) {
		missedStarts := make(map[int64]time.Time, len(missedIDs))
		for _, id := range missedIDs {
			missedStarts[id] = starts[id]
		}
		return loader(loadCtx, missedStarts)
	})
}

func buildAccountTodayStatsBatchCacheKey(accountIDs []int64) string {
	if len(accountIDs) == 0 {
		return "accounts_today_stats_empty"
	}
	sorted := slices.Clone(accountIDs)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	var b strings.Builder
	b.Grow(len(sorted) * 6)
	_, _ = b.WriteString("accounts_today_stats:")
	for i, id := range sorted {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		_, _ = b.WriteString(strconv.FormatInt(id, 10))
	}
	return b.String()
}
