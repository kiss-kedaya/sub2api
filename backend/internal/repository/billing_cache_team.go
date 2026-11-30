package repository

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	billingTeamBalanceKeyPrefix    = "billing:team_balance:"
	billingTeamBalanceGenKeyPrefix = "billing:team_balance_gen:"
)

var (
	_ service.TeamBalanceCache                 = (*billingCache)(nil)
	_ service.TeamBalanceGenerationCache       = (*billingCache)(nil)
	_ service.TeamBalanceAtMostGenerationCache = (*billingCache)(nil)
)

var setTeamBalanceIfAbsentAtGenScript = redis.NewScript(`
local current_gen = redis.call('GET', KEYS[2])
if current_gen == false then
  current_gen = '0'
end
if current_gen ~= ARGV[3] then
  return 0
end
if redis.call('EXISTS', KEYS[1]) == 1 then
  return 0
end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1
`)

var setTeamBalanceScript = redis.NewScript(`
redis.call('INCR', KEYS[2])
redis.call('EXPIRE', KEYS[2], tonumber(ARGV[2]))
redis.call('SET', KEYS[1], ARGV[1], 'EX', tonumber(ARGV[2]))
return 1
`)

var setTeamBalanceAtMostScript = redis.NewScript(`
redis.call('INCR', KEYS[2])
redis.call('EXPIRE', KEYS[2], tonumber(ARGV[2]))
local current = redis.call('GET', KEYS[1])
if not current or tonumber(ARGV[1]) < tonumber(current) then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', tonumber(ARGV[2]))
  return 1
end
return 0
`)

var setTeamBalanceAtMostAtGenScript = redis.NewScript(`
local current_gen = redis.call('GET', KEYS[2])
if current_gen == false then
  current_gen = '0'
end
if current_gen ~= ARGV[3] then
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
redis.call('INCR', KEYS[2])
redis.call('EXPIRE', KEYS[2], tonumber(ARGV[2]))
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
redis.call('INCR', KEYS[2])
redis.call('EXPIRE', KEYS[2], tonumber(ARGV[1]))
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
	val, err := c.rdb.Get(ctx, billingTeamBalanceGenKey(teamID)).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	return val, err
}

func (c *billingCache) BumpTeamBalanceGeneration(ctx context.Context, teamID int64) error {
	if teamID <= 0 {
		return nil
	}
	genKey := billingTeamBalanceGenKey(teamID)
	pipe := c.rdb.Pipeline()
	pipe.Incr(ctx, genKey)
	pipe.Expire(ctx, genKey, jitteredTTL())
	_, err := pipe.Exec(ctx)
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
		int(jitteredTTL().Seconds()),
	).Result()
	return err
}
