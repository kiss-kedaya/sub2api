package repository

import (
	"context"
	"math"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

const (
	accountOpsSpendKeyPrefix        = "acct_ops:spend:"
	accountOpsSpendCountKeyPrefix   = "acct_ops:spend_cnt:"
	accountOpsSpendTTL              = 90 * time.Minute
	accountOpsSpendWindowMinutes    = 60
	accountOpsSpendMaxFields        = 95
	accountOpsSpendRetentionMinutes = 90
	accountOpsSpendFlushInterval    = 500 * time.Millisecond
	accountOpsSpendPruneIntervalSec = 60
	accountOpsSpendFallbackMinGap   = time.Minute
	accountOpsSpendFallbackMaxIDs   = 200
	accountOpsSpendShutdownBudget   = 2 * time.Second
)

type spendBucketKey struct {
	accountID int64
	epochMin  int64
}

type spendBucketDelta struct {
	micros int64
	count  int64
}

type cachedSpendEntry struct {
	summary   service.AccountOpsSpendSummary
	expiresAt time.Time
}

// accountOpsSpendCache aggregates per-account 1-minute USD spend buckets in Redis
// (acct_ops:spend:{account_id}, TTL 90m, lazy prune <=95 fields, zero SCAN).
type accountOpsSpendCache struct {
	rdb *redis.Client

	mu             sync.Mutex
	pending        map[spendBucketKey]spendBucketDelta
	lastPruned     map[int64]int64
	fallbackCache  map[int64]cachedSpendEntry
	fallbackCursor int
	stopCh         chan struct{}
	exitedCh       chan struct{}
	started        atomic.Bool
	start          sync.Once
	stopOnce       sync.Once

	lastFallbackUnix atomic.Int64
}

func newAccountOpsSpendCache(rdb *redis.Client) *accountOpsSpendCache {
	return &accountOpsSpendCache{
		rdb:           rdb,
		pending:       make(map[spendBucketKey]spendBucketDelta),
		lastPruned:    make(map[int64]int64),
		fallbackCache: make(map[int64]cachedSpendEntry),
		stopCh:        make(chan struct{}),
		exitedCh:      make(chan struct{}),
	}
}

func (c *accountOpsSpendCache) startFlusher() {
	if c == nil || c.rdb == nil {
		return
	}
	c.start.Do(func() {
		c.started.Store(true)
		go func() {
			defer close(c.exitedCh)
			ticker := time.NewTicker(accountOpsSpendFlushInterval)
			defer ticker.Stop()
			for {
				select {
				case <-c.stopCh:
					c.flushOnce(context.Background(), time.Now())
					return
				case now := <-ticker.C:
					c.flushOnce(context.Background(), now)
				}
			}
		}()
	})
}

// Stop flushes any buffered spend deltas and stops the background flusher within a bounded timeout.
func (c *accountOpsSpendCache) Stop() {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() { close(c.stopCh) })
	if !c.started.Load() {
		return
	}
	timer := time.NewTimer(accountOpsSpendShutdownBudget)
	defer timer.Stop()
	select {
	case <-c.exitedCh:
	case <-timer.C:
	}
}

func usageLogAccountSpendUSD(log *service.UsageLog) float64 {
	if log == nil || log.AccountID <= 0 {
		return 0
	}
	base := log.TotalCost
	if log.AccountStatsCost != nil {
		base = *log.AccountStatsCost
	}
	mult := 1.0
	if log.AccountRateMultiplier != nil {
		mult = *log.AccountRateMultiplier
	}
	cost := base * mult
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost <= 0 {
		return 0
	}
	return cost
}

func usdToMicros(usd float64) int64 {
	if math.IsNaN(usd) || math.IsInf(usd, 0) || usd <= 0 {
		return 0
	}
	scaled := math.Round(usd * 1e6)
	if scaled >= float64(math.MaxInt64/4) {
		return math.MaxInt64 / 4
	}
	return int64(scaled)
}

// Record enqueues one non-blocking spend delta into memory; a background flusher
// coalesces deltas and pipelines HINCRBY+EXPIRE to Redis every 500ms.
func (c *accountOpsSpendCache) Record(accountID int64, costUSD float64, ts time.Time) {
	if c == nil || c.rdb == nil || accountID <= 0 || costUSD <= 0 {
		return
	}
	micros := usdToMicros(costUSD)
	if micros <= 0 {
		return
	}
	if ts.IsZero() {
		ts = time.Now()
	}
	c.startFlusher()
	key := spendBucketKey{accountID: accountID, epochMin: ts.Unix() / 60}
	c.mu.Lock()
	delta := c.pending[key]
	delta.micros += micros
	delta.count++
	c.pending[key] = delta
	c.mu.Unlock()
}

func (c *accountOpsSpendCache) flushOnce(ctx context.Context, now time.Time) {
	if c == nil || c.rdb == nil {
		return
	}
	c.mu.Lock()
	if len(c.pending) == 0 {
		c.mu.Unlock()
		return
	}
	batch := c.pending
	c.pending = make(map[spendBucketKey]spendBucketDelta)
	c.mu.Unlock()

	flushCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pipe := c.rdb.Pipeline()
	touched := make(map[int64]struct{}, len(batch))
	for k, d := range batch {
		field := strconv.FormatInt(k.epochMin, 10)
		spendKey := accountOpsSpendKeyPrefix + strconv.FormatInt(k.accountID, 10)
		cntKey := accountOpsSpendCountKeyPrefix + strconv.FormatInt(k.accountID, 10)
		pipe.HIncrBy(flushCtx, spendKey, field, d.micros)
		pipe.HIncrBy(flushCtx, cntKey, field, d.count)
		touched[k.accountID] = struct{}{}
	}
	for id := range touched {
		idStr := strconv.FormatInt(id, 10)
		pipe.Expire(flushCtx, accountOpsSpendKeyPrefix+idStr, accountOpsSpendTTL)
		pipe.Expire(flushCtx, accountOpsSpendCountKeyPrefix+idStr, accountOpsSpendTTL)
	}
	_, _ = pipe.Exec(flushCtx)

	// Throttle HLen checks to at most once per minute per account and pipeline them.
	nowUnix := now.Unix()
	var due []int64
	c.mu.Lock()
	for id := range touched {
		if nowUnix-c.lastPruned[id] >= accountOpsSpendPruneIntervalSec {
			c.lastPruned[id] = nowUnix
			due = append(due, id)
		}
	}
	c.mu.Unlock()
	if len(due) == 0 {
		return
	}
	hlenPipe := c.rdb.Pipeline()
	lenCmds := make(map[string]*redis.IntCmd, len(due)*2)
	for _, id := range due {
		idStr := strconv.FormatInt(id, 10)
		sk := accountOpsSpendKeyPrefix + idStr
		ck := accountOpsSpendCountKeyPrefix + idStr
		lenCmds[sk] = hlenPipe.HLen(flushCtx, sk)
		lenCmds[ck] = hlenPipe.HLen(flushCtx, ck)
	}
	_, _ = hlenPipe.Exec(flushCtx)
	cutoff := nowUnix/60 - accountOpsSpendRetentionMinutes
	for key, cmd := range lenCmds {
		if length, err := cmd.Result(); err == nil && length > accountOpsSpendMaxFields {
			c.pruneOversizedKey(flushCtx, key, cutoff)
		}
	}
}

func (c *accountOpsSpendCache) pruneIfOversized(ctx context.Context, key string, cutoffMin int64) {
	length, err := c.rdb.HLen(ctx, key).Result()
	if err != nil || length <= accountOpsSpendMaxFields {
		return
	}
	c.pruneOversizedKey(ctx, key, cutoffMin)
}

func (c *accountOpsSpendCache) pruneOversizedKey(ctx context.Context, key string, cutoffMin int64) {
	fields, err := c.rdb.HKeys(ctx, key).Result()
	if err != nil {
		return
	}
	var stale []string
	var extra []int64
	for _, f := range fields {
		m, parseErr := strconv.ParseInt(f, 10, 64)
		if parseErr != nil || m < cutoffMin {
			stale = append(stale, f)
		} else {
			extra = append(extra, m)
		}
	}
	if len(fields)-len(stale) > accountOpsSpendMaxFields && len(extra) > 0 {
		sort.Slice(extra, func(i, j int) bool { return extra[i] < extra[j] })
		need := len(fields) - len(stale) - accountOpsSpendMaxFields
		if need > len(extra) {
			need = len(extra)
		}
		for i := 0; i < need; i++ {
			stale = append(stale, strconv.FormatInt(extra[i], 10))
		}
	}
	if len(stale) > 0 {
		_ = c.rdb.HDel(ctx, key, stale...).Err()
	}
}

func (c *accountOpsSpendCache) readFromRedis(ctx context.Context, accountIDs []int64, now time.Time) (map[int64]service.AccountOpsSpendSummary, []int64) {
	out := make(map[int64]service.AccountOpsSpendSummary, len(accountIDs))
	if c == nil || c.rdb == nil || len(accountIDs) == 0 {
		return out, accountIDs
	}
	pipe := c.rdb.Pipeline()
	spendCmds := make(map[int64]*redis.MapStringStringCmd, len(accountIDs))
	cntCmds := make(map[int64]*redis.MapStringStringCmd, len(accountIDs))
	for _, id := range accountIDs {
		idStr := strconv.FormatInt(id, 10)
		spendCmds[id] = pipe.HGetAll(ctx, accountOpsSpendKeyPrefix+idStr)
		cntCmds[id] = pipe.HGetAll(ctx, accountOpsSpendCountKeyPrefix+idStr)
	}
	_, _ = pipe.Exec(ctx)

	nowMin := now.Unix() / 60
	var missing []int64
	for _, id := range accountIDs {
		sMap, sErr := spendCmds[id].Result()
		cMap, _ := cntCmds[id].Result()
		if sErr != nil || len(sMap) == 0 {
			missing = append(missing, id)
			continue
		}
		sum := aggregateMinuteBuckets(sMap, cMap, nowMin, "redis")
		out[id] = sum
	}
	return out, missing
}

func aggregateMinuteBuckets(spendMap, countMap map[string]string, nowMin int64, source string) service.AccountOpsSpendSummary {
	sum := service.AccountOpsSpendSummary{
		MinuteMicros: make(map[int64]int64, len(spendMap)),
		Source:       source,
	}
	min60 := nowMin - (accountOpsSpendWindowMinutes - 1)
	min15 := nowMin - 14
	min5 := nowMin - 4
	var earliest int64

	for field, raw := range spendMap {
		bucketMin, err := strconv.ParseInt(field, 10, 64)
		if err != nil || bucketMin < min60 || bucketMin > nowMin+1 {
			continue
		}
		micros, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || micros <= 0 {
			continue
		}
		sum.MinuteMicros[bucketMin] += micros
		usd := float64(micros) / 1e6
		sum.Spend60m += usd
		if bucketMin >= min15 {
			sum.Spend15m += usd
		}
		if bucketMin >= min5 {
			sum.Spend5m += usd
		}
		if earliest == 0 || bucketMin < earliest {
			earliest = bucketMin
		}
	}
	for field, raw := range countMap {
		bucketMin, err := strconv.ParseInt(field, 10, 64)
		if err != nil || bucketMin < min60 || bucketMin > nowMin+1 {
			continue
		}
		cnt, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || cnt <= 0 {
			continue
		}
		sum.Requests60m += cnt
		if bucketMin >= min15 {
			sum.Requests15m += cnt
		}
		if bucketMin >= min5 {
			sum.Requests5m += cnt
		}
		if earliest == 0 || bucketMin < earliest {
			earliest = bucketMin
		}
	}
	if earliest > 0 {
		obs := int(nowMin - earliest + 1)
		if obs < 1 {
			obs = 1
		}
		if obs > accountOpsSpendWindowMinutes {
			obs = accountOpsSpendWindowMinutes
		}
		sum.ObservedMinutes = obs
	}
	return sum
}

func (c *accountOpsSpendCache) allowDBFallback(now time.Time) bool {
	if c == nil {
		return true
	}
	nowUnix := now.Unix()
	prev := c.lastFallbackUnix.Load()
	if prev != 0 && nowUnix-prev < int64(accountOpsSpendFallbackMinGap/time.Second) {
		return false
	}
	return c.lastFallbackUnix.CompareAndSwap(prev, nowUnix)
}

func (r *usageLogRepository) recordAccountOpsSpend(log *service.UsageLog) {
	if r == nil || r.accountOpsSpend == nil || log == nil {
		return
	}
	cost := usageLogAccountSpendUSD(log)
	if cost <= 0 {
		return
	}
	r.accountOpsSpend.Record(log.AccountID, cost, log.CreatedAt)
}

// ReadAccountOpsSpend returns 5m/15m/60m spend summaries from Redis buckets and falls back
// at most once per minute to a bounded indexed query on idx_usage_logs_account_created_at.
func (r *usageLogRepository) ReadAccountOpsSpend(ctx context.Context, accountIDs []int64, now time.Time) (map[int64]service.AccountOpsSpendSummary, error) {
	if len(accountIDs) == 0 {
		return map[int64]service.AccountOpsSpendSummary{}, nil
	}
	unique := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, id := range accountIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return map[int64]service.AccountOpsSpendSummary{}, nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	out, missing := r.accountOpsSpend.readFromRedis(ctx, unique, now)
	if len(missing) == 0 {
		return out, nil
	}
	// Populate any missing entries from the short-TTL fallback cache first to prevent ETA flicker during cooldown.
	var stillMissing []int64
	if r.accountOpsSpend != nil {
		r.accountOpsSpend.mu.Lock()
		for _, id := range missing {
			if entry, ok := r.accountOpsSpend.fallbackCache[id]; ok && now.Before(entry.expiresAt) {
				out[id] = entry.summary
			} else {
				stillMissing = append(stillMissing, id)
			}
		}
		r.accountOpsSpend.mu.Unlock()
	} else {
		stillMissing = missing
	}
	if len(stillMissing) == 0 || r.sql == nil || !r.accountOpsSpend.allowDBFallback(now) {
		return out, nil
	}
	// Rotate cursor when missing exceeds batch limit so accounts 201+ are never starved.
	sort.Slice(stillMissing, func(i, j int) bool { return stillMissing[i] < stillMissing[j] })
	batch := stillMissing
	if len(stillMissing) > accountOpsSpendFallbackMaxIDs {
		batch = make([]int64, 0, accountOpsSpendFallbackMaxIDs)
		startIdx := 0
		if r.accountOpsSpend != nil {
			r.accountOpsSpend.mu.Lock()
			startIdx = r.accountOpsSpend.fallbackCursor % len(stillMissing)
			r.accountOpsSpend.fallbackCursor = (startIdx + accountOpsSpendFallbackMaxIDs) % len(stillMissing)
			r.accountOpsSpend.mu.Unlock()
		}
		for i := 0; i < accountOpsSpendFallbackMaxIDs; i++ {
			batch = append(batch, stillMissing[(startIdx+i)%len(stillMissing)])
		}
	}

	since := now.UTC().Add(-accountOpsSpendWindowMinutes * time.Minute)
	const query = `
		SELECT account_id,
		       (FLOOR(EXTRACT(EPOCH FROM created_at) / 60))::bigint AS epoch_min,
		       COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) AS cost,
		       COUNT(*) AS reqs
		FROM usage_logs
		WHERE account_id = ANY($1) AND created_at >= $2
		GROUP BY account_id, epoch_min
	`
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(batch), since)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()

	spendByAcct := make(map[int64]map[string]string, len(batch))
	cntByAcct := make(map[int64]map[string]string, len(batch))
	for rows.Next() {
		var acctID, epochMin, reqs int64
		var cost float64
		if scanErr := rows.Scan(&acctID, &epochMin, &cost, &reqs); scanErr != nil {
			return out, scanErr
		}
		micros := usdToMicros(cost)
		if micros <= 0 && reqs <= 0 {
			continue
		}
		field := strconv.FormatInt(epochMin, 10)
		if spendByAcct[acctID] == nil {
			spendByAcct[acctID] = make(map[string]string)
			cntByAcct[acctID] = make(map[string]string)
		}
		if micros > 0 {
			spendByAcct[acctID][field] = strconv.FormatInt(micros, 10)
		}
		if reqs > 0 {
			cntByAcct[acctID][field] = strconv.FormatInt(reqs, 10)
		}
	}
	if err = rows.Err(); err != nil {
		return out, err
	}

	nowMin := now.Unix() / 60
	expiresAt := now.Add(accountOpsSpendFallbackMinGap)
	if r.accountOpsSpend != nil {
		r.accountOpsSpend.mu.Lock()
	}
	for _, acctID := range batch {
		var sum service.AccountOpsSpendSummary
		if sMap, ok := spendByAcct[acctID]; ok {
			sum = aggregateMinuteBuckets(sMap, cntByAcct[acctID], nowMin, "usage_logs")
			out[acctID] = sum
		} else {
			sum = service.AccountOpsSpendSummary{Source: "usage_logs"}
		}
		if r.accountOpsSpend != nil {
			r.accountOpsSpend.fallbackCache[acctID] = cachedSpendEntry{summary: sum, expiresAt: expiresAt}
		}
	}
	if r.accountOpsSpend != nil {
		if len(r.accountOpsSpend.fallbackCache) > 2000 {
			for id, entry := range r.accountOpsSpend.fallbackCache {
				if !now.Before(entry.expiresAt) {
					delete(r.accountOpsSpend.fallbackCache, id)
				}
			}
		}
		r.accountOpsSpend.mu.Unlock()
	}
	return out, nil
}
