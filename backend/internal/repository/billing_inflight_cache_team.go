package repository

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	billingTeamInflightKeyPrefix    = "billing:team_inflight:"
	billingTeamInflightAmtKeyPrefix = "billing:team_inflight_amt:"
)

func billingTeamInflightKeys(teamID int64) (string, string) {
	return fmt.Sprintf("%s{%d}", billingTeamInflightKeyPrefix, teamID),
		fmt.Sprintf("%s{%d}", billingTeamInflightAmtKeyPrefix, teamID)
}

func (c *billingCache) ReserveTeamInflightBalance(ctx context.Context, teamID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error) {
	zkey, hkey := billingTeamInflightKeys(teamID)
	now := time.Now().UnixMilli()
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1
	}
	res, err := reserveInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey},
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
	if len(res) < 2 {
		return false, 0, fmt.Errorf("unexpected team inflight reservation reply: %v", res)
	}
	allowed, _ := res[0].(int64)
	var sum float64
	if s, ok := res[1].(string); ok {
		sum, _ = strconv.ParseFloat(s, 64)
	}
	return allowed == 1, sum, nil
}

func (c *billingCache) ReleaseTeamInflightBalance(ctx context.Context, teamID int64, requestID string) error {
	zkey, hkey := billingTeamInflightKeys(teamID)
	return releaseInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, requestID).Err()
}

func (c *billingCache) RenewTeamInflightBalance(ctx context.Context, teamID int64, requestID string, ttl time.Duration) (bool, error) {
	zkey, hkey := billingTeamInflightKeys(teamID)
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1
	}
	now := time.Now().UnixMilli()
	n, err := renewInflightBalanceScript.Run(ctx, c.rdb, []string{zkey, hkey}, requestID, now+ttlMs, ttlMs, now).Int64()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (c *billingCache) HasActiveTeamInflightBalance(ctx context.Context, teamID int64) (bool, error) {
	if c == nil || c.rdb == nil || teamID <= 0 {
		return false, nil
	}
	zkey, hkey := billingTeamInflightKeys(teamID)
	now := time.Now().UnixMilli()
	n, err := activeInflightBalanceCountScript.Run(ctx, c.rdb, []string{zkey, hkey}, now).Int64()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

var (
	_ service.TeamInflightBalanceReservationCache   = (*billingCache)(nil)
	_ service.TeamInflightBalanceReservationRenewer = (*billingCache)(nil)
	_ service.TeamInflightBalanceActivityChecker    = (*billingCache)(nil)
)
