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

const billingTeamBalanceKeyPrefix = "billing:team_balance:"

var _ service.TeamBalanceCache = (*billingCache)(nil)

func billingTeamBalanceKey(teamID int64) string {
	return fmt.Sprintf("%s%d", billingTeamBalanceKeyPrefix, teamID)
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
	key := billingTeamBalanceKey(teamID)
	return c.rdb.Set(ctx, key, balance, jitteredTTL()).Err()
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
	key := billingTeamBalanceKey(teamID)
	_, err := setUserBalanceIfLowerScript.Run(ctx, c.rdb, []string{key}, balance, int(jitteredTTL().Seconds())).Result()
	return err
}

func (c *billingCache) DeductTeamBalance(ctx context.Context, teamID int64, amount float64) error {
	if teamID <= 0 {
		return nil
	}
	key := billingTeamBalanceKey(teamID)
	_, err := deductBalanceScript.Run(ctx, c.rdb, []string{key}, amount, int(jitteredTTL().Seconds())).Result()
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
	key := billingTeamBalanceKey(teamID)
	return c.rdb.Del(ctx, key).Err()
}
