package repository

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

// 余额在途预留：
//   - billing:inflight:{uid}        ZSET    member=requestID score=过期时间(ms)
//   - billing:inflight_amt:{uid}    HASH    field=requestID value=预留金额(USD)
//   - billing:inflight_fence:{uid}  STRING  token（钱包提现/转出/解散期间的短期准入栅栏）
//
// 三个 key 使用同一 hash tag，保证 Redis Cluster 下 Lua 可同时访问。
const (
	billingInflightKeyPrefix      = "billing:inflight:"
	billingInflightAmtKeyPrefix   = "billing:inflight_amt:"
	billingInflightFenceKeyPrefix = "billing:inflight_fence:"
)

type billingInflightScope struct {
	keyPrefix      string
	amtKeyPrefix   string
	fenceKeyPrefix string
	replyErrLabel  string
}

func (s billingInflightScope) keys(entityID int64) (string, string) {
	return fmt.Sprintf("%s{%d}", s.keyPrefix, entityID),
		fmt.Sprintf("%s{%d}", s.amtKeyPrefix, entityID)
}

func (s billingInflightScope) fenceKey(entityID int64) string {
	return fmt.Sprintf("%s{%d}", s.fenceKeyPrefix, entityID)
}

var (
	userBillingInflightScope = billingInflightScope{
		keyPrefix:      billingInflightKeyPrefix,
		amtKeyPrefix:   billingInflightAmtKeyPrefix,
		fenceKeyPrefix: billingInflightFenceKeyPrefix,
		replyErrLabel:  "inflight reservation",
	}
	teamBillingInflightScope = billingInflightScope{
		keyPrefix:      billingTeamInflightKeyPrefix,
		amtKeyPrefix:   billingTeamInflightAmtKeyPrefix,
		fenceKeyPrefix: billingTeamInflightFenceKeyPrefix,
		replyErrLabel:  "team inflight reservation",
	}
)

func billingInflightKeys(userID int64) (string, string) {
	return userBillingInflightScope.keys(userID)
}

func clampInflightTTLMs(ttl time.Duration) int64 {
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		return 1
	}
	return ttlMs
}

func parseInflightReserveReply(res []any, label string) (bool, float64, error) {
	if len(res) < 2 {
		return false, 0, fmt.Errorf("unexpected %s reply: %v", label, res)
	}
	allowed, _ := res[0].(int64)
	var sum float64
	if s, ok := res[1].(string); ok {
		sum, _ = strconv.ParseFloat(s, 64)
	}
	return allowed == 1, sum, nil
}

var (
	// KEYS: [1]=zset [2]=hash [3]=fence(可选)
	// ARGV: [1]=now_ms [2]=expire_at_ms [3]=member [4]=amount [5]=balance [6]=key_ttl_ms
	// 返回 {allowed, inflight_sum(string), inflight_count}
	// 规则：若存在活跃的钱包变更栅栏则立即拒绝；否则先清理已过期成员；若无在途预留则直接放行（与旧行为一致，外层已校验余额 > 阈值）；
	// 否则要求 balance - sum(在途) >= amount。放行时登记预留。
	reserveInflightBalanceScript = redis.NewScript(`
		if #KEYS >= 3 and redis.call('EXISTS', KEYS[3]) == 1 then
			return {0, '0', -1}
		end
		local now = tonumber(ARGV[1])
		local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
		if #expired > 0 then
			redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
			for i = 1, #expired, 1000 do
				redis.call('HDEL', KEYS[2], unpack(expired, i, math.min(i + 999, #expired)))
			end
		end
		local count = redis.call('ZCARD', KEYS[1])
		local sum = 0
		if count > 0 then
			local vals = redis.call('HVALS', KEYS[2])
			for i = 1, #vals do
				sum = sum + (tonumber(vals[i]) or 0)
			end
		end
		local amount = tonumber(ARGV[4])
		local balance = tonumber(ARGV[5])
		if count > 0 and (balance - sum) < amount then
			return {0, tostring(sum), count}
		end
		redis.call('ZADD', KEYS[1], tonumber(ARGV[2]), ARGV[3])
		redis.call('HSET', KEYS[2], ARGV[3], ARGV[4])
		redis.call('PEXPIRE', KEYS[1], ARGV[6])
		redis.call('PEXPIRE', KEYS[2], ARGV[6])
		return {1, tostring(sum), count}
	`)

	// KEYS: [1]=zset [2]=hash [3]=fence
	// ARGV: [1]=now_ms [2]=token [3]=fence_ttl_ms
	// 返回 1=成功持栅栏；0=存在未过期在途预留；-1=已有并发栅栏占用。
	acquireInflightFenceScript = redis.NewScript(`
		local now = tonumber(ARGV[1])
		local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
		if #expired > 0 then
			redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
			for i = 1, #expired, 1000 do
				redis.call('HDEL', KEYS[2], unpack(expired, i, math.min(i + 999, #expired)))
			end
		end
		if redis.call('ZCARD', KEYS[1]) > 0 then
			return 0
		end
		if redis.call('SET', KEYS[3], ARGV[2], 'PX', tonumber(ARGV[3]), 'NX') then
			return 1
		end
		return -1
	`)

	// KEYS: [1]=fence  ARGV: [1]=token
	// 仅释放属于当前持有者的栅栏，防止慢请求误删后续调用者的新栅栏。
	releaseInflightFenceScript = redis.NewScript(`
		if redis.call('GET', KEYS[1]) == ARGV[1] then
			return redis.call('DEL', KEYS[1])
		end
		return 0
	`)

	// KEYS: [1]=fence  ARGV: [1]=token [2]=fence_ttl_ms
	// 仅续期属于当前持有者的栅栏，绝不触碰他人新持有的同名键。
	renewInflightFenceScript = redis.NewScript(`
		if redis.call('GET', KEYS[1]) == ARGV[1] then
			return redis.call('PEXPIRE', KEYS[1], tonumber(ARGV[2]))
		end
		return 0
	`)

	// KEYS: [1]=zset [2]=hash  ARGV: [1]=member [2]=expire_at_ms [3]=key_ttl_ms [4]=now_ms
	// 仅当成员仍存在且尚未过期（score > now）时续期（XX），并把两个 key 的 TTL 至少延长到 key_ttl_ms。
	// 已过期但尚未被惰性清理的成员不得被复活：顺手清掉并返回 0。
	renewInflightBalanceScript = redis.NewScript(`
		local score = redis.call('ZSCORE', KEYS[1], ARGV[1])
		if not score then
			return 0
		end
		if tonumber(score) <= tonumber(ARGV[4]) then
			redis.call('ZREM', KEYS[1], ARGV[1])
			redis.call('HDEL', KEYS[2], ARGV[1])
			return 0
		end
		redis.call('ZADD', KEYS[1], 'XX', tonumber(ARGV[2]), ARGV[1])
		local ttl = tonumber(ARGV[3])
		if redis.call('PTTL', KEYS[1]) < ttl then
			redis.call('PEXPIRE', KEYS[1], ttl)
		end
		if redis.call('PTTL', KEYS[2]) < ttl then
			redis.call('PEXPIRE', KEYS[2], ttl)
		end
		return 1
	`)

	releaseInflightBalanceScript = redis.NewScript(`
		redis.call('ZREM', KEYS[1], ARGV[1])
		redis.call('HDEL', KEYS[2], ARGV[1])
		return 1
	`)

	// KEYS: [1]=zset [2]=hash  ARGV: [1]=now_ms
	// 先惰性清理已过期成员，再返回当前活跃在途预留条数。
	activeInflightBalanceCountScript = redis.NewScript(`
		local now = tonumber(ARGV[1])
		local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
		if #expired > 0 then
			redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
			for i = 1, #expired, 1000 do
				redis.call('HDEL', KEYS[2], unpack(expired, i, math.min(i + 999, #expired)))
			end
		end
		return redis.call('ZCARD', KEYS[1])
	`)

	// KEYS: [1]=zset [2]=hash
	// ARGV: [1]=now_ms [2]=expire_at_ms [3]=member [4]=amount [5]=balance [6]=key_ttl_ms [7]=allow_first_empty (1=always check balance)
	reserveSubsiteBonusHoldScript = redis.NewScript(`
		local now = tonumber(ARGV[1])
		local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
		if #expired > 0 then
			redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
			for i = 1, #expired, 1000 do
				redis.call('HDEL', KEYS[2], unpack(expired, i, math.min(i + 999, #expired)))
			end
		end
		local otherSum = 0
		if redis.call('HEXISTS', KEYS[2], ARGV[3]) == 1 then
			local pairs = redis.call('HGETALL', KEYS[2])
			for i = 1, #pairs, 2 do
				if pairs[i] ~= ARGV[3] then
					otherSum = otherSum + (tonumber(pairs[i+1]) or 0)
				end
			end
		else
			local vals = redis.call('HVALS', KEYS[2])
			for i = 1, #vals do
				otherSum = otherSum + (tonumber(vals[i]) or 0)
			end
		end
		local amount = tonumber(ARGV[4])
		local balance = tonumber(ARGV[5])
		local avail = balance - otherSum
		if balance <= 0 or avail <= 0 or (avail + 1e-12) < amount then
			return {0, tostring(otherSum)}
		end
		redis.call('ZADD', KEYS[1], tonumber(ARGV[2]), ARGV[3])
		redis.call('HSET', KEYS[2], ARGV[3], ARGV[4])
		local keyTtl = tonumber(ARGV[6])
		local curTtl = tonumber(redis.call('PTTL', KEYS[1])) or -2
		if curTtl < keyTtl then
			redis.call('PEXPIRE', KEYS[1], ARGV[6])
		end
		local curHashTtl = tonumber(redis.call('PTTL', KEYS[2])) or -2
		if curHashTtl < keyTtl then
			redis.call('PEXPIRE', KEYS[2], ARGV[6])
		end
		return {1, tostring(otherSum + amount)}
	`)

	subsiteBonusHeldTotalScript = redis.NewScript(`
		local now = tonumber(ARGV[1])
		local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
		if #expired > 0 then
			redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
			for i = 1, #expired, 1000 do
				redis.call('HDEL', KEYS[2], unpack(expired, i, math.min(i + 999, #expired)))
			end
		end
		local vals = redis.call('HVALS', KEYS[2])
		local sum = 0
		for i = 1, #vals do
			sum = sum + (tonumber(vals[i]) or 0)
		end
		return tostring(sum)
	`)
)

func (c *billingCache) reserveScopedInflightBalance(ctx context.Context, scope billingInflightScope, entityID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error) {
	zkey, hkey := scope.keys(entityID)
	fkey := scope.fenceKey(entityID)
	now := time.Now().UnixMilli()
	ttlMs := clampInflightTTLMs(ttl)
	res, err := reserveInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey, fkey},
		now,
		now+ttlMs,
		requestID,
		strconv.FormatFloat(amount, 'f', -1, 64),
		strconv.FormatFloat(balance, 'f', -1, 64),
		ttlMs,
	).Slice()
	if err != nil {
		return false, 0, err
	}
	return parseInflightReserveReply(res, scope.replyErrLabel)
}

func (c *billingCache) releaseScopedInflightBalance(ctx context.Context, scope billingInflightScope, entityID int64, requestID string) error {
	zkey, hkey := scope.keys(entityID)
	return releaseInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, requestID).Err()
}

func (c *billingCache) renewScopedInflightBalance(ctx context.Context, scope billingInflightScope, entityID int64, requestID string, ttl time.Duration) (bool, error) {
	zkey, hkey := scope.keys(entityID)
	ttlMs := clampInflightTTLMs(ttl)
	now := time.Now().UnixMilli()
	n, err := renewInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, requestID, now+ttlMs, ttlMs, now).Int64()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (c *billingCache) hasActiveScopedInflightBalance(ctx context.Context, scope billingInflightScope, entityID int64) (bool, error) {
	if c == nil || c.rdb == nil || entityID <= 0 {
		return false, nil
	}
	zkey, hkey := scope.keys(entityID)
	now := time.Now().UnixMilli()
	n, err := activeInflightBalanceCountScript.Run(ctx, c.rdb, []string{zkey, hkey}, now).Int64()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (c *billingCache) acquireScopedInflightBalanceFence(ctx context.Context, scope billingInflightScope, entityID int64, token string, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil || entityID <= 0 {
		return true, nil
	}
	zkey, hkey := scope.keys(entityID)
	fkey := scope.fenceKey(entityID)
	now := time.Now().UnixMilli()
	ttlMs := clampInflightTTLMs(ttl)
	n, err := acquireInflightFenceScript.Run(ctx, c.rdb, []string{zkey, hkey, fkey}, now, token, ttlMs).Int64()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (c *billingCache) releaseScopedInflightBalanceFence(ctx context.Context, scope billingInflightScope, entityID int64, token string) error {
	if c == nil || c.rdb == nil || entityID <= 0 || token == "" {
		return nil
	}
	fkey := scope.fenceKey(entityID)
	return releaseInflightFenceScript.Run(ctx, c.rdb, []string{fkey}, token).Err()
}

func (c *billingCache) renewScopedInflightBalanceFence(ctx context.Context, scope billingInflightScope, entityID int64, token string, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil || entityID <= 0 || token == "" {
		return false, nil
	}
	fkey := scope.fenceKey(entityID)
	ttlMs := clampInflightTTLMs(ttl)
	n, err := renewInflightFenceScript.Run(ctx, c.rdb, []string{fkey}, token, ttlMs).Int64()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ReserveInflightBalance 实现 service.InflightBalanceReservationCache。
func (c *billingCache) ReserveInflightBalance(ctx context.Context, userID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error) {
	return c.reserveScopedInflightBalance(ctx, userBillingInflightScope, userID, requestID, amount, balance, ttl)
}

// ReleaseInflightBalance 实现 service.InflightBalanceReservationCache。
func (c *billingCache) ReleaseInflightBalance(ctx context.Context, userID int64, requestID string) error {
	return c.releaseScopedInflightBalance(ctx, userBillingInflightScope, userID, requestID)
}

// RenewInflightBalance 实现 service.InflightBalanceReservationRenewer。
func (c *billingCache) RenewInflightBalance(ctx context.Context, userID int64, requestID string, ttl time.Duration) (bool, error) {
	return c.renewScopedInflightBalance(ctx, userBillingInflightScope, userID, requestID, ttl)
}

// HasActiveInflightBalance 实现 service.InflightBalanceActivityChecker。
func (c *billingCache) HasActiveInflightBalance(ctx context.Context, userID int64) (bool, error) {
	return c.hasActiveScopedInflightBalance(ctx, userBillingInflightScope, userID)
}

// AcquireInflightBalanceFence 实现 service.InflightBalanceFence。
func (c *billingCache) AcquireInflightBalanceFence(ctx context.Context, userID int64, token string, ttl time.Duration) (bool, error) {
	return c.acquireScopedInflightBalanceFence(ctx, userBillingInflightScope, userID, token, ttl)
}

// ReleaseInflightBalanceFence 实现 service.InflightBalanceFence。
func (c *billingCache) ReleaseInflightBalanceFence(ctx context.Context, userID int64, token string) error {
	return c.releaseScopedInflightBalanceFence(ctx, userBillingInflightScope, userID, token)
}

// RenewInflightBalanceFence 实现 service.InflightBalanceFenceRenewer。
func (c *billingCache) RenewInflightBalanceFence(ctx context.Context, userID int64, token string, ttl time.Duration) (bool, error) {
	return c.renewScopedInflightBalanceFence(ctx, userBillingInflightScope, userID, token, ttl)
}

// HasActiveInflightBalanceFence 实现 service.InflightBalanceFenceChecker。
func (c *billingCache) HasActiveInflightBalanceFence(ctx context.Context, userID int64) (bool, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return false, nil
	}
	n, err := c.rdb.Exists(ctx, userBillingInflightScope.fenceKey(userID)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

var (
	_ service.InflightBalanceReservationCache   = (*billingCache)(nil)
	_ service.InflightBalanceReservationRenewer = (*billingCache)(nil)
	_ service.InflightBalanceActivityChecker    = (*billingCache)(nil)
	_ service.InflightBalanceFence              = (*billingCache)(nil)
	_ service.InflightBalanceFenceRenewer       = (*billingCache)(nil)
	_ service.InflightBalanceFenceChecker       = (*billingCache)(nil)
	_ service.SubsiteBonusInflightCache         = (*billingCache)(nil)
)

func subsiteBonusInflightKeys(subsiteID, userID int64) (string, string) {
	return fmt.Sprintf("subsite_bonus:inflight:{%d:%d}", subsiteID, userID),
		fmt.Sprintf("subsite_bonus:inflight_amt:{%d:%d}", subsiteID, userID)
}

func (c *billingCache) ReserveSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error) {
	zkey, hkey := subsiteBonusInflightKeys(subsiteID, userID)
	now := time.Now().UnixMilli()
	ttlMs := clampInflightTTLMs(ttl)
	res, err := reserveSubsiteBonusHoldScript.Run(ctx, c.rdb, []string{zkey, hkey},
		now,
		now+ttlMs,
		requestID,
		strconv.FormatFloat(amount, 'f', -1, 64),
		strconv.FormatFloat(balance, 'f', -1, 64),
		ttlMs,
	).Slice()
	if err != nil {
		return false, 0, err
	}
	return parseInflightReserveReply(res, "subsite bonus hold")
}

func (c *billingCache) TopUpSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, requestID string, targetAmount, balance float64, ttl time.Duration) (bool, error) {
	allowed, _, err := c.ReserveSubsiteBonusHold(ctx, subsiteID, userID, requestID, targetAmount, balance, ttl)
	return allowed, err
}

func (c *billingCache) ReleaseSubsiteBonusHold(ctx context.Context, subsiteID, userID int64, requestID string) error {
	zkey, hkey := subsiteBonusInflightKeys(subsiteID, userID)
	return releaseInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, requestID).Err()
}

func (c *billingCache) SubsiteBonusHeldTotal(ctx context.Context, subsiteID, userID int64) (float64, error) {
	zkey, hkey := subsiteBonusInflightKeys(subsiteID, userID)
	now := time.Now().UnixMilli()
	raw, err := subsiteBonusHeldTotalScript.Run(ctx, c.rdb, []string{zkey, hkey}, now).Text()
	if err != nil {
		return 0, err
	}
	val, _ := strconv.ParseFloat(raw, 64)
	return val, nil
}
