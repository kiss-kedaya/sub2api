package repository

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	billingTeamBalanceKeyPrefix    = "billing:team_balance:"
	billingTeamBalanceGenKeyPrefix = "billing:team_balance_gen:"
	// teamBalanceGenTTL keeps the generation token well beyond balance cache TTL
	// and request load timeouts; even if evicted/expired, fenced writes fail closed
	// on missing gen keys and new tokens are 52-bit CSPRNG values that never reset to 1.
	teamBalanceGenTTL = 24 * time.Hour
	// maxTeamBalanceGenToken stays within 2^52-1 so Lua 5.1 double arithmetic
	// preserves exact integer precision when bumping on an accidental collision.
	maxTeamBalanceGenToken = (int64(1) << 52) - 1
)

var teamBalanceGenFallbackSeq atomic.Int64

func nextTeamBalanceGenToken() int64 {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		token := int64(binary.BigEndian.Uint64(buf[:]) & uint64(maxTeamBalanceGenToken))
		if token <= 0 {
			token = 1
		}
		return token
	}
	seq := teamBalanceGenFallbackSeq.Add(1)
	token := ((time.Now().UnixNano() ^ (seq << 16)) & maxTeamBalanceGenToken)
	if token <= 0 {
		token = 1
	}
	return token
}

func teamBalanceGenTTLSeconds() int {
	ttl := jitteredTTL() * 2
	if ttl < teamBalanceGenTTL {
		ttl = teamBalanceGenTTL
	}
	return int(ttl.Seconds())
}

var (
	_ service.TeamBalanceCache                 = (*billingCache)(nil)
	_ service.TeamBalanceGenerationCache       = (*billingCache)(nil)
	_ service.TeamBalanceAtMostGenerationCache = (*billingCache)(nil)
)

var getOrInitTeamBalanceGenScript = redis.NewScript(`
local current_gen = redis.call('GET', KEYS[1])
if current_gen == false then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', tonumber(ARGV[2]))
  return ARGV[1]
end
return current_gen
`)

var bumpTeamBalanceGenScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
local next_gen = ARGV[1]
if cur == next_gen then
  next_gen = tostring((tonumber(cur) or 0) + 1)
end
redis.call('SET', KEYS[1], next_gen, 'EX', tonumber(ARGV[2]))
return next_gen
`)

var setTeamBalanceIfAbsentAtGenScript = redis.NewScript(`
local current_gen = redis.call('GET', KEYS[2])
if current_gen == false or current_gen ~= ARGV[3] then
  return 0
end
if redis.call('EXISTS', KEYS[1]) == 1 then
  return 0
end
redis.call('SET', KEYS[1], ARGV[1], 'EX', tonumber(ARGV[2]))
return 1
`)

var setTeamBalanceScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[2])
local next_gen = ARGV[3]
if cur == next_gen then
  next_gen = tostring((tonumber(cur) or 0) + 1)
end
redis.call('SET', KEYS[2], next_gen, 'EX', tonumber(ARGV[4]))
redis.call('SET', KEYS[1], ARGV[1], 'EX', tonumber(ARGV[2]))
return 1
`)

var setTeamBalanceAtMostScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[2])
local next_gen = ARGV[3]
if cur == next_gen then
  next_gen = tostring((tonumber(cur) or 0) + 1)
end
redis.call('SET', KEYS[2], next_gen, 'EX', tonumber(ARGV[4]))
local current = redis.call('GET', KEYS[1])
if not current or tonumber(ARGV[1]) < tonumber(current) then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', tonumber(ARGV[2]))
  return 1
end
return 0
`)

var setTeamBalanceAtMostAtGenScript = redis.NewScript(`
local current_gen = redis.call('GET', KEYS[2])
if current_gen == false or current_gen ~= ARGV[3] then
  return 0
end
local current = redis.call('GET', KEYS[1])
if not current or tonumber(ARGV[1]) < tonumber(current) then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', tonumber(ARGV[2]))
  return 1
end
return 0
`)

var deductTeamBalanceScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[2])
local next_gen = ARGV[3]
if cur == next_gen then
  next_gen = tostring((tonumber(cur) or 0) + 1)
end
redis.call('SET', KEYS[2], next_gen, 'EX', tonumber(ARGV[4]))
local current = redis.call('GET', KEYS[1])
if current == false then
  return 0
end
local newVal = tonumber(current) - tonumber(ARGV[1])
redis.call('SET', KEYS[1], newVal)
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
return 1
`)

var invalidateTeamBalanceScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[2])
local next_gen = ARGV[1]
if cur == next_gen then
  next_gen = tostring((tonumber(cur) or 0) + 1)
end
redis.call('SET', KEYS[2], next_gen, 'EX', tonumber(ARGV[2]))
redis.call('DEL', KEYS[1])
return 1
`)

func billingTeamBalanceKey(teamID int64) string {
	return fmt.Sprintf("%s%d", billingTeamBalanceKeyPrefix, teamID)
}

func billingTeamBalanceGenKey(teamID int64) string {
	return fmt.Sprintf("%s%d", billingTeamBalanceGenKeyPrefix, teamID)
}

func (c *billingCache) GetTeamBalanceGeneration(ctx context.Context, teamID int64) (int64, error) {
	if teamID <= 0 {
		return 0, nil
	}
	raw, err := getOrInitTeamBalanceGenScript.Run(
		ctx,
		c.rdb,
		[]string{billingTeamBalanceGenKey(teamID)},
		strconv.FormatInt(nextTeamBalanceGenToken(), 10),
		teamBalanceGenTTLSeconds(),
	).Text()
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(raw, 10, 64)
}

func (c *billingCache) BumpTeamBalanceGeneration(ctx context.Context, teamID int64) error {
	if teamID <= 0 {
		return nil
	}
	_, err := bumpTeamBalanceGenScript.Run(
		ctx,
		c.rdb,
		[]string{billingTeamBalanceGenKey(teamID)},
		strconv.FormatInt(nextTeamBalanceGenToken(), 10),
		teamBalanceGenTTLSeconds(),
	).Result()
	return err
}

func (c *billingCache) SetTeamBalanceIfAbsentAtGeneration(ctx context.Context, teamID int64, balance float64, expectedGen int64) error {
	if teamID <= 0 {
		return nil
	}
	_, err := setTeamBalanceIfAbsentAtGenScript.Run(
		ctx,
		c.rdb,
		[]string{billingTeamBalanceKey(teamID), billingTeamBalanceGenKey(teamID)},
		balance,
		int(jitteredTTL().Seconds()),
		strconv.FormatInt(expectedGen, 10),
	).Result()
	return err
}

func (c *billingCache) GetTeamBalance(ctx context.Context, teamID int64) (float64, error) {
	if teamID <= 0 {
		return 0, redis.Nil
	}
	key := billingTeamBalanceKey(teamID)
	val, err := c.rdb.Get(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(val, 64)
}

func (c *billingCache) SetTeamBalance(ctx context.Context, teamID int64, balance float64) error {
	if teamID <= 0 {
		return nil
	}
	_, err := setTeamBalanceScript.Run(
		ctx,
		c.rdb,
		[]string{billingTeamBalanceKey(teamID), billingTeamBalanceGenKey(teamID)},
		balance,
		int(jitteredTTL().Seconds()),
		strconv.FormatInt(nextTeamBalanceGenToken(), 10),
		teamBalanceGenTTLSeconds(),
	).Result()
	return err
}

func (c *billingCache) SetTeamBalanceIfAbsent(ctx context.Context, teamID int64, balance float64) error {
	if teamID <= 0 {
		return nil
	}
	key := billingTeamBalanceKey(teamID)
	_, err := c.rdb.SetNX(ctx, key, balance, jitteredTTL()).Result()
	return err
}

func (c *billingCache) SetTeamBalanceAtMost(ctx context.Context, teamID int64, balance float64) error {
	if teamID <= 0 {
		return nil
	}
	_, err := setTeamBalanceAtMostScript.Run(
		ctx,
		c.rdb,
		[]string{billingTeamBalanceKey(teamID), billingTeamBalanceGenKey(teamID)},
		balance,
		int(jitteredTTL().Seconds()),
		strconv.FormatInt(nextTeamBalanceGenToken(), 10),
		teamBalanceGenTTLSeconds(),
	).Result()
	return err
}

func (c *billingCache) SetTeamBalanceAtMostAtGeneration(ctx context.Context, teamID int64, balance float64, expectedGen int64) error {
	if teamID <= 0 {
		return nil
	}
	_, err := setTeamBalanceAtMostAtGenScript.Run(
		ctx,
		c.rdb,
		[]string{billingTeamBalanceKey(teamID), billingTeamBalanceGenKey(teamID)},
		balance,
		int(jitteredTTL().Seconds()),
		strconv.FormatInt(expectedGen, 10),
	).Result()
	return err
}

func (c *billingCache) DeductTeamBalance(ctx context.Context, teamID int64, amount float64) error {
	if teamID <= 0 {
		return nil
	}
	_, err := deductTeamBalanceScript.Run(
		ctx,
		c.rdb,
		[]string{billingTeamBalanceKey(teamID), billingTeamBalanceGenKey(teamID)},
		amount,
		int(jitteredTTL().Seconds()),
		strconv.FormatInt(nextTeamBalanceGenToken(), 10),
		teamBalanceGenTTLSeconds(),
	).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		log.Printf("Warning: deduct team balance cache failed for team %d: %v", teamID, err)
		return err
	}
	return nil
}

func (c *billingCache) InvalidateTeamBalance(ctx context.Context, teamID int64) error {
	if teamID <= 0 {
		return nil
	}
	_, err := invalidateTeamBalanceScript.Run(
		ctx,
		c.rdb,
		[]string{billingTeamBalanceKey(teamID), billingTeamBalanceGenKey(teamID)},
		strconv.FormatInt(nextTeamBalanceGenToken(), 10),
		teamBalanceGenTTLSeconds(),
	).Result()
	return err
}
