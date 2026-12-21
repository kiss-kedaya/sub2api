package repository

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	balanceBurnKeyPrefix       = "balance_notify:burn:"
	balanceRunwayKeyPrefix     = "balance_notify:runway:"
	balanceBurnBucketFieldPref = "m:"
	balanceBurnLastSpendField  = "meta:last_spend_ts"
	balanceBurnMaxRetentionMin = 64    // keeps nowMin-64..nowMin (65 buckets) + meta:last_spend_ts = <=66 fields
	balanceBurnKeyTTLSeconds   = 4500  // 75 minutes
	balanceRunwayKeyTTLSeconds = 86400 // 24 hours
	microUSDPerDollarFloat     = 1_000_000.0
)

// balanceBurnRecordScript increments one user's 1-minute micro-USD spend bucket,
// records meta:last_spend_ts, lazily removes buckets older than cutoffMin, and
// refreshes the 75m TTL so bucket counts stay strictly <= 66 fields with zero SCAN.
var balanceBurnRecordScriptSrc = `
local key = KEYS[1]
local bucketField = ARGV[1]
local delta = tonumber(ARGV[2])
local nowSec = tonumber(ARGV[3])
local cutoffMin = tonumber(ARGV[4])
local ttlSec = tonumber(ARGV[5])
local lastField = ARGV[6]

if delta > 0 then
	redis.call("HINCRBY", key, bucketField, delta)
	local prevLast = tonumber(redis.call("HGET", key, lastField) or "0")
	if nowSec > prevLast then
		redis.call("HSET", key, lastField, tostring(nowSec))
	end
end

local fields = redis.call("HKEYS", key)
for _, f in ipairs(fields) do
	if string.sub(f, 1, 2) == "m:" then
		local m = tonumber(string.sub(f, 3))
		if m and m < cutoffMin then
			redis.call("HDEL", key, f)
		end
	end
end

redis.call("EXPIRE", key, ttlSec)
return 1
`

var balanceBurnRecordScript = redis.NewScript(balanceBurnRecordScriptSrc)

// balanceRunwayCASScript atomically updates runway tier state in Redis.
// mode == "claim": succeeds only when cur == 0 or nextTier < cur (exactly-once per tier across replicas).
// mode == "cas":   succeeds only when expectedLastTier < 0 or cur == expectedLastTier.
var balanceRunwayCASScript = redis.NewScript(`
local key = KEYS[1]
local mode = ARGV[1]
local expectedLastTier = tonumber(ARGV[2])
local nextTier = tonumber(ARGV[3])
local lastBalMicro = ARGV[4]
local hasLastBal = ARGV[5]
local lastSentTs = ARGV[6]
local recoverSinceTs = ARGV[7]
local tierSentJSON = ARGV[8]
local ttlSec = tonumber(ARGV[9])

local cur = tonumber(redis.call("HGET", key, "last_tier") or "0")
if mode == "claim" then
	if cur > 0 and nextTier >= cur then
		return 0
	end
elseif expectedLastTier >= 0 and cur ~= expectedLastTier then
	return 0
end

redis.call("HSET", key,
	"last_tier", tostring(nextTier),
	"last_bal_micro", lastBalMicro,
	"has_last_bal", hasLastBal,
	"last_sent_ts", lastSentTs,
	"recover_since_ts", recoverSinceTs,
	"tier_sent_at", tierSentJSON
)
redis.call("EXPIRE", key, ttlSec)
return 1
`)

type redisBalanceBurnRateCache struct {
	rdb *redis.Client
}

// NewBalanceBurnRateCache creates a Redis-backed burn-rate bucket & runway state store
// for BalanceNotifyService. Returns nil when rdb is nil.
func NewBalanceBurnRateCache(rdb *redis.Client) service.BalanceBurnRateCache {
	if rdb == nil {
		return nil
	}
	return &redisBalanceBurnRateCache{rdb: rdb}
}

func (c *redisBalanceBurnRateCache) RecordSpends(ctx context.Context, deltas map[int64]int64, now time.Time) error {
	if c == nil || c.rdb == nil || len(deltas) == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowSec := now.Unix()
	nowMin := nowSec / 60
	cutoffMin := nowMin - balanceBurnMaxRetentionMin
	field := balanceBurnBucketFieldPref + strconv.FormatInt(nowMin, 10)

	runPipeline := func(useEval bool) error {
		pipe := c.rdb.Pipeline()
		queued := 0
		for userID, microUSD := range deltas {
			if userID <= 0 || microUSD <= 0 {
				continue
			}
			key := balanceBurnKeyPrefix + strconv.FormatInt(userID, 10)
			if useEval {
				pipe.Eval(ctx, balanceBurnRecordScriptSrc, []string{key},
					field, microUSD, nowSec, cutoffMin, balanceBurnKeyTTLSeconds, balanceBurnLastSpendField)
			} else {
				pipe.EvalSha(ctx, balanceBurnRecordScript.Hash(), []string{key},
					field, microUSD, nowSec, cutoffMin, balanceBurnKeyTTLSeconds, balanceBurnLastSpendField)
			}
			queued++
		}
		if queued == 0 {
			return nil
		}
		_, err := pipe.Exec(ctx)
		return err
	}
	err := runPipeline(false)
	if err != nil && redis.HasErrorPrefix(err, "NOSCRIPT") {
		if loadErr := balanceBurnRecordScript.Load(ctx, c.rdb).Err(); loadErr == nil {
			return runPipeline(false)
		}
		return runPipeline(true)
	}
	return err
}

func (c *redisBalanceBurnRateCache) GetSpendBuckets(ctx context.Context, userID int64) (map[int64]int64, time.Time, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return nil, time.Time{}, nil
	}
	key := balanceBurnKeyPrefix + strconv.FormatInt(userID, 10)
	raw, err := c.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(raw) == 0 {
		return nil, time.Time{}, nil
	}
	buckets := make(map[int64]int64, len(raw))
	var lastSpendAt time.Time
	for field, val := range raw {
		if field == balanceBurnLastSpendField {
			if ts, parseErr := strconv.ParseInt(val, 10, 64); parseErr == nil && ts > 0 {
				lastSpendAt = time.Unix(ts, 0).UTC()
			}
			continue
		}
		if !strings.HasPrefix(field, balanceBurnBucketFieldPref) {
			continue
		}
		minute, mErr := strconv.ParseInt(strings.TrimPrefix(field, balanceBurnBucketFieldPref), 10, 64)
		if mErr != nil {
			continue
		}
		microUSD, vErr := strconv.ParseInt(val, 10, 64)
		if vErr != nil || microUSD <= 0 {
			continue
		}
		buckets[minute] = microUSD
	}
	return buckets, lastSpendAt, nil
}

func (c *redisBalanceBurnRateCache) GetRunwayState(ctx context.Context, userID int64) (service.RunwayTierState, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return service.RunwayTierState{}, nil
	}
	key := balanceRunwayKeyPrefix + strconv.FormatInt(userID, 10)
	raw, err := c.rdb.HGetAll(ctx, key).Result()
	if err != nil {
		return service.RunwayTierState{}, err
	}
	if len(raw) == 0 {
		return service.RunwayTierState{}, nil
	}
	var state service.RunwayTierState
	if v, err := strconv.Atoi(raw["last_tier"]); err == nil && v >= 0 {
		state.LastTier = v
	}
	if raw["has_last_bal"] == "1" {
		if micro, err := strconv.ParseInt(raw["last_bal_micro"], 10, 64); err == nil {
			state.LastBalance = float64(micro) / microUSDPerDollarFloat
			state.HasLastBalance = true
		}
	}
	if ts, err := strconv.ParseInt(raw["last_sent_ts"], 10, 64); err == nil && ts > 0 {
		state.LastSentAt = time.Unix(ts, 0).UTC()
	}
	if ts, err := strconv.ParseInt(raw["recover_since_ts"], 10, 64); err == nil && ts > 0 {
		state.RecoverSince = time.Unix(ts, 0).UTC()
	}
	if encoded := strings.TrimSpace(raw["tier_sent_at"]); encoded != "" {
		var tsMap map[string]int64
		if err := json.Unmarshal([]byte(encoded), &tsMap); err == nil && len(tsMap) > 0 {
			state.TierSentAt = make(map[int]time.Time, len(tsMap))
			for k, ts := range tsMap {
				tier, kErr := strconv.Atoi(k)
				if kErr == nil && tier > 0 && ts > 0 {
					state.TierSentAt[tier] = time.Unix(ts, 0).UTC()
				}
			}
		}
	}
	return state, nil
}

func (c *redisBalanceBurnRateCache) CompareAndSetRunwayState(
	ctx context.Context,
	userID int64,
	expectedLastTier int,
	state service.RunwayTierState,
	claimTighter bool,
) (bool, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return true, nil
	}
	mode := "cas"
	if claimTighter {
		mode = "claim"
	}
	lastBalMicro := strconv.FormatInt(int64(math.Round(state.LastBalance*microUSDPerDollarFloat)), 10)
	hasLastBal := "0"
	if state.HasLastBalance {
		hasLastBal = "1"
	}
	lastSentTs := "0"
	if !state.LastSentAt.IsZero() {
		lastSentTs = strconv.FormatInt(state.LastSentAt.Unix(), 10)
	}
	recoverSinceTs := "0"
	if !state.RecoverSince.IsZero() {
		recoverSinceTs = strconv.FormatInt(state.RecoverSince.Unix(), 10)
	}
	tierSentJSON := "{}"
	if len(state.TierSentAt) > 0 {
		encoded := make(map[string]int64, len(state.TierSentAt))
		for tier, at := range state.TierSentAt {
			if tier > 0 && !at.IsZero() {
				encoded[strconv.Itoa(tier)] = at.Unix()
			}
		}
		if b, err := json.Marshal(encoded); err == nil {
			tierSentJSON = string(b)
		}
	}
	key := balanceRunwayKeyPrefix + strconv.FormatInt(userID, 10)
	res, err := balanceRunwayCASScript.Run(ctx, c.rdb, []string{key},
		mode, expectedLastTier, state.LastTier, lastBalMicro, hasLastBal,
		lastSentTs, recoverSinceTs, tierSentJSON, balanceRunwayKeyTTLSeconds,
	).Int64()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}
