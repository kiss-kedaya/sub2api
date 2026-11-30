package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const liveTeamBalanceWalletKeyPrefix = "billing:live_team_wallet:"

var (
	errInvalidLiveBalanceTeamID = errors.New("live balance team id must be positive")
	_                           service.TeamLiveBalanceWallet = (*billingCache)(nil)
)

func liveTeamBalanceWalletKey(teamID int64) string {
	return fmt.Sprintf("%s{%d}", liveTeamBalanceWalletKeyPrefix, teamID)
}

func liveTeamBalanceWatermarkKey(teamID int64) string {
	return fmt.Sprintf("%s{%d}:watermark", liveTeamBalanceWalletKeyPrefix, teamID)
}

func liveTeamBalanceAttemptKey(teamID int64, attemptID string) string {
	digest := sha256.Sum256([]byte(attemptID))
	return fmt.Sprintf("%s{%d}:attempt:%s", liveTeamBalanceWalletKeyPrefix, teamID, hex.EncodeToString(digest[:]))
}

func liveTeamBalanceAdjustmentKey(teamID int64, eventID string) string {
	digest := sha256.Sum256([]byte(eventID))
	return fmt.Sprintf("%s{%d}:adjust:%s", liveTeamBalanceWalletKeyPrefix, teamID, hex.EncodeToString(digest[:]))
}

func validateTeamLiveBalanceIdentity(teamID int64, attemptID string) error {
	if teamID <= 0 {
		return errInvalidLiveBalanceTeamID
	}
	if attemptID == "" {
		return errInvalidLiveBalanceAttemptID
	}
	return nil
}

func (c *billingCache) GetTeamLiveBalance(ctx context.Context, teamID int64) (float64, bool, error) {
	if teamID <= 0 {
		return 0, false, errInvalidLiveBalanceTeamID
	}
	value, err := c.rdb.Get(ctx, liveTeamBalanceWalletKey(teamID)).Result()
	if errors.Is(err, redis.Nil) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("get team live balance: %w", err)
	}
	units, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("parse team live balance: %w", err)
	}
	return liveBalanceUnitsToFloat(units), true, nil
}

func (c *billingCache) AuthorizeTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, fallbackBalance, holdAmount float64) (service.LiveBalanceResult, error) {
	return c.AuthorizeTeamLiveBalanceAtWatermarkIfSafe(ctx, teamID, attemptID, fallbackBalance, 0, holdAmount, true)
}

func (c *billingCache) AuthorizeExistingTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, holdAmount float64) (service.LiveBalanceResult, error) {
	return c.AuthorizeTeamLiveBalanceAtWatermarkIfSafe(ctx, teamID, attemptID, 0, 0, holdAmount, false)
}

func (c *billingCache) AuthorizeTeamLiveBalanceAtWatermarkIfSafe(
	ctx context.Context,
	teamID int64,
	attemptID string,
	fallbackBalance float64,
	fallbackWatermark int64,
	holdAmount float64,
	allowInitialize bool,
) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	if fallbackWatermark < 0 || fallbackWatermark > maxExactLuaInteger {
		return service.LiveBalanceResult{}, errors.New("team live balance initialization watermark is invalid")
	}
	fallbackUnits, err := liveBalanceMoneyToUnits(fallbackBalance, false)
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("fallback balance: %w", err)
	}
	holdUnits, err := liveBalanceMoneyToUnits(holdAmount, true)
	if err != nil || holdAmount < 0 {
		return service.LiveBalanceResult{}, fmt.Errorf("hold amount: %w", errInvalidLiveBalanceMoney)
	}

	raw, err := authorizeLiveBalanceScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAttemptKey(teamID, attemptID),
		liveTeamBalanceWatermarkKey(teamID),
	}, fallbackUnits, holdUnits, fallbackWatermark, boolToRedisFlag(allowInitialize)).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("initialize team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) TopUpTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, targetHoldAmount float64) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	targetUnits, err := liveBalanceMoneyToUnits(targetHoldAmount, true)
	if err != nil || targetHoldAmount < 0 {
		return service.LiveBalanceResult{}, fmt.Errorf("target hold amount: %w", errInvalidLiveBalanceMoney)
	}
	return c.runTeamLiveBalanceScript(ctx, topUpLiveBalanceScript, teamID, attemptID, targetUnits)
}

func (c *billingCache) ReadTeamLiveBalanceAttempt(ctx context.Context, teamID int64, attemptID string) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	return c.runTeamLiveBalanceScript(ctx, readLiveBalanceAttemptScript, teamID, attemptID)
}

func (c *billingCache) FinalizeTeamLiveBalance(ctx context.Context, teamID int64, attemptID string, actualAmount float64) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	actualUnits, err := liveBalanceMoneyToUnits(actualAmount, false)
	if err != nil || actualAmount < 0 {
		return service.LiveBalanceResult{}, fmt.Errorf("actual amount: %w", errInvalidLiveBalanceMoney)
	}
	return c.runTeamLiveBalanceScript(ctx, finalizeLiveBalanceScript, teamID, attemptID, actualUnits, int(liveBalanceTerminalAttemptTTL.Seconds()))
}

func (c *billingCache) RefundTeamLiveBalance(ctx context.Context, teamID int64, attemptID string) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, attemptID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	return c.runTeamLiveBalanceScript(ctx, refundLiveBalanceScript, teamID, attemptID, int(liveBalanceTerminalAttemptTTL.Seconds()))
}

func (c *billingCache) AdjustTeamLiveBalance(ctx context.Context, teamID int64, eventID string, delta float64) (service.LiveBalanceResult, error) {
	if err := validateTeamLiveBalanceIdentity(teamID, eventID); err != nil {
		return service.LiveBalanceResult{}, err
	}
	deltaUnits, err := liveBalanceMoneyToUnits(delta, false)
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("team balance adjustment: %w", err)
	}
	raw, err := adjustLiveBalanceScript.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAdjustmentKey(teamID, eventID),
	}, deltaUnits, int(liveBalanceAdjustmentEventTTL.Seconds())).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("adjust team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}

func (c *billingCache) InvalidateTeamLiveBalance(ctx context.Context, teamID int64) error {
	if teamID <= 0 {
		return errInvalidLiveBalanceTeamID
	}
	return c.rdb.Del(ctx, liveTeamBalanceWalletKey(teamID), liveTeamBalanceWatermarkKey(teamID)).Err()
}

func (c *billingCache) runTeamLiveBalanceScript(ctx context.Context, script *redis.Script, teamID int64, attemptID string, args ...any) (service.LiveBalanceResult, error) {
	raw, err := script.Run(ctx, c.rdb, []string{
		liveTeamBalanceWalletKey(teamID),
		liveTeamBalanceAttemptKey(teamID, attemptID),
	}, args...).Result()
	if err != nil {
		return service.LiveBalanceResult{}, fmt.Errorf("update team live balance: %w", err)
	}
	return parseLiveBalanceResult(raw)
}
