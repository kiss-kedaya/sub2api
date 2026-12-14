package repository

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

// RPM 计数器缓存常量定义
//
// 设计说明：
// 使用 Redis 简单计数器跟踪每个账号每分钟的请求数：
// - Key: rpm:{accountID}:{minuteTimestamp}
// - Value: 当前分钟内的请求计数
// - TTL: 120 秒（覆盖当前分钟 + 一定冗余）
//
// 使用 TxPipeline（MULTI/EXEC）执行 INCR + EXPIRE，保证原子性且兼容 Redis Cluster。
// 通过 rdb.Time() 获取服务端时间，避免多实例时钟不同步。
//
// 设计决策：
//   - TxPipeline vs Pipeline：Pipeline 仅合并发送但不保证原子，TxPipeline 使用 MULTI/EXEC 事务保证原子执行。
//   - rdb.Time() 单独调用：Pipeline/TxPipeline 中无法引用前一命令的结果，因此 TIME 必须单独调用（2 RTT）。
//     Lua 脚本可以做到 1 RTT，但在 Redis Cluster 中动态拼接 key 存在 CROSSSLOT 风险，选择安全性优先。
const (
	// RPM 计数器键前缀
	// 格式: rpm:{accountID}:{minuteTimestamp}
	rpmKeyPrefix = "rpm:"

	// RPM 计数器 TTL（120 秒，覆盖当前分钟窗口 + 冗余）
	rpmKeyTTL = 120 * time.Second

	rpmTimeRefreshTTL = time.Second
	rpmTimeTimeout    = 2 * time.Second
)

type rpmMinuteCache struct {
	minute    int64
	suffix    string
	expiresAt int64 // unix nanos
}

// RPMCacheImpl RPM 计数器缓存 Redis 实现
type RPMCacheImpl struct {
	rdb *redis.Client

	// Redis TIME is authoritative, but asking for it for every RPM increment
	// adds one network round trip to the /v1 hot path. Cache only the minute
	// suffix for a short interval using a lock-free atomic snapshot and
	// singleflight refresh so concurrent callers never stall behind a mutex.
	minuteCache atomic.Pointer[rpmMinuteCache]
	timeGroup   singleflight.Group

	// disableMGet falls back to per-key Pipeline GET when talking to a Redis
	// Cluster proxy where multi-key MGET raises CROSSSLOT.
	disableMGet atomic.Bool

	// timeFn overrides rdb.Time in unit tests.
	timeFn func(ctx context.Context) (time.Time, error)
}

// NewRPMCache 创建 RPM 计数器缓存
func NewRPMCache(rdb *redis.Client) service.RPMCache {
	return &RPMCacheImpl{rdb: rdb}
}

func formatRPMKey(accountID int64, minuteSuffix string) string {
	var buf [64]byte
	b := append(buf[:0], rpmKeyPrefix...)
	b = strconv.AppendInt(b, accountID, 10)
	b = append(b, ':')
	b = append(b, minuteSuffix...)
	return string(b)
}

// currentMinuteKey 获取当前分钟的完整 Redis key
// 使用 rdb.Time() 获取 Redis 服务端时间，避免多实例时钟偏差
func (c *RPMCacheImpl) currentMinuteKey(ctx context.Context, accountID int64) (string, error) {
	minuteSuffix, err := c.currentMinuteSuffix(ctx)
	if err != nil {
		return "", fmt.Errorf("redis TIME: %w", err)
	}
	return formatRPMKey(accountID, minuteSuffix), nil
}

// currentMinuteSuffix 获取当前分钟时间戳后缀（供批量操作使用）
// 使用 rdb.Time() 获取 Redis 服务端时间
func (c *RPMCacheImpl) currentMinuteSuffix(ctx context.Context) (string, error) {
	nowNano := time.Now().UnixNano()
	if cached := c.minuteCache.Load(); cached != nil && nowNano < cached.expiresAt {
		return cached.suffix, nil
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("redis TIME: %w", err)
	}

	ch := c.timeGroup.DoChan("rpm-time", func() (any, error) {
		// Re-check cache in case a refresh just completed before entering DoChan.
		if cached := c.minuteCache.Load(); cached != nil && time.Now().UnixNano() < cached.expiresAt {
			return cached.suffix, nil
		}

		// Detached bounded timeout so one canceled caller never aborts the shared
		// singleflight refresh for other concurrent waiters.
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rpmTimeTimeout)
		defer cancel()

		var (
			serverTime time.Time
			err        error
		)
		if c.timeFn != nil {
			serverTime, err = c.timeFn(refreshCtx)
		} else {
			serverTime, err = c.rdb.Time(refreshCtx).Result()
		}
		if err != nil {
			return "", fmt.Errorf("redis TIME: %w", err)
		}

		minute := serverTime.Unix() / 60
		suffix := strconv.FormatInt(minute, 10)
		// Start the short cache window after the Redis round trip. Using the
		// timestamp captured before TIME could make a slow refresh expire
		// immediately and turn one miss into a serialized burst of refreshes.
		expiresAt := time.Now().Add(rpmTimeRefreshTTL).UnixNano()

		for {
			prev := c.minuteCache.Load()
			// Keep monotonic int64 minute progression so a skewed Redis clock or
			// racing refresh never moves the cache backwards across a boundary.
			if prev != nil && minute < prev.minute {
				next := &rpmMinuteCache{
					minute:    prev.minute,
					suffix:    prev.suffix,
					expiresAt: expiresAt,
				}
				if c.minuteCache.CompareAndSwap(prev, next) {
					return next.suffix, nil
				}
				continue
			}
			next := &rpmMinuteCache{
				minute:    minute,
				suffix:    suffix,
				expiresAt: expiresAt,
			}
			if c.minuteCache.CompareAndSwap(prev, next) {
				return next.suffix, nil
			}
		}
	})

	select {
	case <-ctx.Done():
		return "", fmt.Errorf("redis TIME: %w", ctx.Err())
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		suffix, _ := res.Val.(string)
		return suffix, nil
	}
}

// IncrementRPM 原子递增并返回当前分钟的计数
// 使用 TxPipeline (MULTI/EXEC) 执行 INCR + EXPIRE，保证原子性且兼容 Redis Cluster
func (c *RPMCacheImpl) IncrementRPM(ctx context.Context, accountID int64) (int, error) {
	key, err := c.currentMinuteKey(ctx, accountID)
	if err != nil {
		return 0, fmt.Errorf("rpm increment: %w", err)
	}

	// 使用 TxPipeline (MULTI/EXEC) 保证 INCR + EXPIRE 原子执行
	// EXPIRE 幂等，每次都设置不影响正确性
	pipe := c.rdb.TxPipeline()
	incrCmd := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, rpmKeyTTL)

	if _, err := pipe.Exec(ctx); err != nil {
		return 0, fmt.Errorf("rpm increment: %w", err)
	}

	return int(incrCmd.Val()), nil
}

// GetRPM 获取当前分钟的 RPM 计数
func (c *RPMCacheImpl) GetRPM(ctx context.Context, accountID int64) (int, error) {
	key, err := c.currentMinuteKey(ctx, accountID)
	if err != nil {
		return 0, fmt.Errorf("rpm get: %w", err)
	}

	val, err := c.rdb.Get(ctx, key).Int()
	if errors.Is(err, redis.Nil) {
		return 0, nil // 当前分钟无记录
	}
	if err != nil {
		return 0, fmt.Errorf("rpm get: %w", err)
	}
	return val, nil
}

// GetRPMBatch 批量获取多个账号的 RPM 计数（单机优先 MGET，Cluster CROSSSLOT 自动回退 Pipeline）
func (c *RPMCacheImpl) GetRPMBatch(ctx context.Context, accountIDs []int64) (map[int64]int, error) {
	if len(accountIDs) == 0 {
		return map[int64]int{}, nil
	}

	// 获取当前分钟后缀
	minuteSuffix, err := c.currentMinuteSuffix(ctx)
	if err != nil {
		return nil, fmt.Errorf("rpm batch get: %w", err)
	}

	if !c.disableMGet.Load() {
		keys := make([]string, len(accountIDs))
		for i, id := range accountIDs {
			keys[i] = formatRPMKey(id, minuteSuffix)
		}
		vals, err := c.rdb.MGet(ctx, keys...).Result()
		if err == nil {
			result := make(map[int64]int, len(accountIDs))
			for i, id := range accountIDs {
				if i < len(vals) {
					result[id] = parseRPMBatchValue(vals[i])
				} else {
					result[id] = 0
				}
			}
			return result, nil
		}
		if !isRedisCrossSlotErr(err) {
			return nil, fmt.Errorf("rpm batch get: %w", err)
		}
		c.disableMGet.Store(true)
	}

	return c.getRPMBatchPipeline(ctx, accountIDs, minuteSuffix)
}

func (c *RPMCacheImpl) getRPMBatchPipeline(ctx context.Context, accountIDs []int64, minuteSuffix string) (map[int64]int, error) {
	pipe := c.rdb.Pipeline()
	cmds := make(map[int64]*redis.StringCmd, len(accountIDs))
	for _, id := range accountIDs {
		key := formatRPMKey(id, minuteSuffix)
		cmds[id] = pipe.Get(ctx, key)
	}

	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("rpm batch get: %w", err)
	}

	result := make(map[int64]int, len(accountIDs))
	for id, cmd := range cmds {
		if val, err := cmd.Int(); err == nil {
			result[id] = val
		} else {
			result[id] = 0
		}
	}
	return result, nil
}

func parseRPMBatchValue(raw any) int {
	switch v := raw.(type) {
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	case []byte:
		if n, err := strconv.Atoi(string(v)); err == nil {
			return n
		}
	case int64:
		return int(v)
	}
	return 0
}

func isRedisCrossSlotErr(err error) bool {
	return err != nil && strings.Contains(strings.ToUpper(err.Error()), "CROSSSLOT")
}
