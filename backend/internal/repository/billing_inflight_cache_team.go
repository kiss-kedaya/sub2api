package repository

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	billingTeamInflightKeyPrefix      = "billing:team_inflight:"
	billingTeamInflightAmtKeyPrefix   = "billing:team_inflight_amt:"
	billingTeamInflightFenceKeyPrefix = "billing:team_inflight_fence:"
)

func billingTeamInflightKeys(teamID int64) (string, string) {
	return teamBillingInflightScope.keys(teamID)
}

func billingTeamInflightFenceKey(teamID int64) string {
	return teamBillingInflightScope.fenceKey(teamID)
}

func (c *billingCache) ReserveTeamInflightBalance(ctx context.Context, teamID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error) {
	return c.reserveScopedInflightBalance(ctx, teamBillingInflightScope, teamID, requestID, amount, balance, ttl)
}

func (c *billingCache) ReleaseTeamInflightBalance(ctx context.Context, teamID int64, requestID string) error {
	return c.releaseScopedInflightBalance(ctx, teamBillingInflightScope, teamID, requestID)
}

func (c *billingCache) RenewTeamInflightBalance(ctx context.Context, teamID int64, requestID string, ttl time.Duration) (bool, error) {
	return c.renewScopedInflightBalance(ctx, teamBillingInflightScope, teamID, requestID, ttl)
}

func (c *billingCache) HasActiveTeamInflightBalance(ctx context.Context, teamID int64) (bool, error) {
	return c.hasActiveScopedInflightBalance(ctx, teamBillingInflightScope, teamID)
}

func (c *billingCache) AcquireTeamInflightBalanceFence(ctx context.Context, teamID int64, token string, ttl time.Duration) (bool, error) {
	return c.acquireScopedInflightBalanceFence(ctx, teamBillingInflightScope, teamID, token, ttl)
}

func (c *billingCache) ReleaseTeamInflightBalanceFence(ctx context.Context, teamID int64, token string) error {
	return c.releaseScopedInflightBalanceFence(ctx, teamBillingInflightScope, teamID, token)
}

var (
	_ service.TeamInflightBalanceReservationCache   = (*billingCache)(nil)
	_ service.TeamInflightBalanceReservationRenewer = (*billingCache)(nil)
	_ service.TeamInflightBalanceActivityChecker    = (*billingCache)(nil)
	_ service.TeamInflightBalanceFence              = (*billingCache)(nil)
)
