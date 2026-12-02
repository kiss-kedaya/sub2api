package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

func upsertTeamUsageDailyTx(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand) error {
	if tx == nil || cmd == nil || cmd.TeamID == nil || *cmd.TeamID <= 0 || cmd.UserID <= 0 {
		return nil
	}
	bucketDate := strings.TrimSpace(cmd.TeamUsageBucketDate)
	if bucketDate == "" {
		return nil
	}
	totalCost := decimal.NewFromFloat(cmd.TeamUsageTotalCost).Truncate(8).StringFixed(8)
	actualCost := decimal.NewFromFloat(cmd.TeamUsageActualCost).Truncate(8).StringFixed(8)
	cacheTokens := int64(cmd.CacheCreationTokens + cmd.CacheReadTokens)
	_, err := tx.ExecContext(ctx, `
		INSERT INTO team_usage_daily (
			team_id, user_id, bucket_date,
			requests, input_tokens, output_tokens, cache_tokens,
			total_cost, actual_cost, updated_at
		) VALUES ($1, $2, $3::date, 1, $4, $5, $6, $7, $8, NOW())
		ON CONFLICT (team_id, user_id, bucket_date) DO UPDATE
		SET requests = team_usage_daily.requests + EXCLUDED.requests,
		    input_tokens = team_usage_daily.input_tokens + EXCLUDED.input_tokens,
		    output_tokens = team_usage_daily.output_tokens + EXCLUDED.output_tokens,
		    cache_tokens = team_usage_daily.cache_tokens + EXCLUDED.cache_tokens,
		    total_cost = team_usage_daily.total_cost + EXCLUDED.total_cost,
		    actual_cost = team_usage_daily.actual_cost + EXCLUDED.actual_cost,
		    updated_at = NOW()
	`, *cmd.TeamID, cmd.UserID, bucketDate,
		int64(cmd.InputTokens), int64(cmd.OutputTokens), cacheTokens,
		totalCost, actualCost,
	)
	return err
}

type teamUsageBillingDeductResult struct {
	NewBalance           float64
	Sufficient           bool
	CollectedAmount      float64
	FallbackOwnerUserID  int64
	BudgetExhausted      bool
	MemberQuotaExhausted bool
}

func deductTeamUsageBillingBalance(
	ctx context.Context,
	tx *sql.Tx,
	teamID, userID int64,
	amount float64,
	deductBalance bool,
) (res teamUsageBillingDeductResult, err error) {
	if deductBalance {
		err = tx.QueryRowContext(ctx, `
			UPDATE teams
			SET balance = balance - $1,
				daily_usage_usd = CASE
					WHEN daily_window_start IS NULL OR daily_window_start <= NOW() - INTERVAL '24 hours'
					THEN $1 ELSE daily_usage_usd + $1 END,
				daily_window_start = CASE
					WHEN daily_window_start IS NULL OR daily_window_start <= NOW() - INTERVAL '24 hours'
					THEN NOW() ELSE daily_window_start END,
				monthly_usage_usd = CASE
					WHEN monthly_window_start IS NULL OR monthly_window_start <= NOW() - INTERVAL '30 days'
					THEN $1 ELSE monthly_usage_usd + $1 END,
				monthly_window_start = CASE
					WHEN monthly_window_start IS NULL OR monthly_window_start <= NOW() - INTERVAL '30 days'
					THEN NOW() ELSE monthly_window_start END,
				updated_at = NOW()
			WHERE id = $2 AND deleted_at IS NULL
			RETURNING balance,
				(balance + $1 >= $1),
				(
					(daily_limit_usd IS NOT NULL AND daily_limit_usd > 0 AND daily_usage_usd >= daily_limit_usd)
					OR (monthly_limit_usd IS NOT NULL AND monthly_limit_usd > 0 AND monthly_usage_usd >= monthly_limit_usd)
				)
		`, amount, teamID).Scan(&res.NewBalance, &res.Sufficient, &res.BudgetExhausted)
	} else {
		err = tx.QueryRowContext(ctx, `
			UPDATE teams
			SET daily_usage_usd = CASE
					WHEN daily_window_start IS NULL OR daily_window_start <= NOW() - INTERVAL '24 hours'
					THEN $1 ELSE daily_usage_usd + $1 END,
				daily_window_start = CASE
					WHEN daily_window_start IS NULL OR daily_window_start <= NOW() - INTERVAL '24 hours'
					THEN NOW() ELSE daily_window_start END,
				monthly_usage_usd = CASE
					WHEN monthly_window_start IS NULL OR monthly_window_start <= NOW() - INTERVAL '30 days'
					THEN $1 ELSE monthly_usage_usd + $1 END,
				monthly_window_start = CASE
					WHEN monthly_window_start IS NULL OR monthly_window_start <= NOW() - INTERVAL '30 days'
					THEN NOW() ELSE monthly_window_start END,
				updated_at = NOW()
			WHERE id = $2 AND deleted_at IS NULL
			RETURNING balance,
				TRUE,
				(
					(daily_limit_usd IS NOT NULL AND daily_limit_usd > 0 AND daily_usage_usd >= daily_limit_usd)
					OR (monthly_limit_usd IS NOT NULL AND monthly_limit_usd > 0 AND monthly_usage_usd >= monthly_limit_usd)
				)
		`, amount, teamID).Scan(&res.NewBalance, &res.Sufficient, &res.BudgetExhausted)
	}
	if errors.Is(err, sql.ErrNoRows) {
		if !deductBalance {
			return teamUsageBillingDeductResult{}, service.ErrTeamNotFound
		}
		// Team was dissolved while this request was in flight (PREAUTH=false):
		// fall back to charging the team's owner personal balance atomically so
		// in-flight requests cannot become 100% free via mid-request dissolution.
		var ownerUserID int64
		ownerErr := tx.QueryRowContext(ctx, `
			SELECT owner_user_id
			FROM teams
			WHERE id = $1
		`, teamID).Scan(&ownerUserID)
		if errors.Is(ownerErr, sql.ErrNoRows) || ownerUserID <= 0 {
			return teamUsageBillingDeductResult{}, service.ErrTeamNotFound
		}
		if ownerErr != nil {
			return teamUsageBillingDeductResult{}, ownerErr
		}
		ownerNewBalance, ownerSufficient, deductErr := deductUsageBillingBalance(ctx, tx, ownerUserID, amount)
		if deductErr != nil {
			return teamUsageBillingDeductResult{}, deductErr
		}
		logger.LegacyPrintf(
			"repository.usage_billing",
			"[TeamBilling] team=%d dissolved in-flight; fell back usage charge %.8f to owner_user_id=%d (new_balance=%.8f sufficient=%v)",
			teamID, amount, ownerUserID, ownerNewBalance, ownerSufficient,
		)
		return teamUsageBillingDeductResult{
			NewBalance:          ownerNewBalance,
			Sufficient:          ownerSufficient,
			CollectedAmount:     computeUsageBillingCollectedAmount(amount, ownerNewBalance, ownerSufficient),
			FallbackOwnerUserID: ownerUserID,
		}, nil
	}
	if err != nil {
		return teamUsageBillingDeductResult{}, err
	}
	if deductBalance {
		res.CollectedAmount = computeUsageBillingCollectedAmount(amount, res.NewBalance, res.Sufficient)
	}

	if userID > 0 && amount > 0 {
		err = tx.QueryRowContext(ctx, `
			UPDATE team_members
			SET quota_used = quota_used + $1,
				updated_at = NOW()
			WHERE team_id = $2 AND user_id = $3 AND deleted_at IS NULL
			RETURNING (quota_limit > 0 AND quota_used >= quota_limit)
		`, amount, teamID, userID).Scan(&res.MemberQuotaExhausted)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return teamUsageBillingDeductResult{}, err
		}
	}

	return res, nil
}

func reserveTeamBatchImageBalance(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	if cmd.HoldAmount <= 0 || cmd.TeamID == nil || *cmd.TeamID <= 0 {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	if preauthID := strings.TrimSpace(cmd.PreauthRequestID); preauthID != "" {
		if err := advanceDirectPGHoldToFinalizationPending(ctx, tx, preauthID, cmd.APIKeyID, cmd.HoldAmount); err != nil {
			return nil, err
		}
	}
	var balance, frozen float64
	err := tx.QueryRowContext(ctx, `
		UPDATE teams
		SET balance = balance - $1,
			frozen_balance = COALESCE(frozen_balance, 0) + $1,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL AND balance >= $1
		RETURNING balance, frozen_balance
	`, cmd.HoldAmount, *cmd.TeamID).Scan(&balance, &frozen)
	if err == nil {
		return &service.BatchImageBalanceHoldResult{NewBalance: &balance, FrozenBalance: &frozen}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if exists, existsErr := teamExistsForBilling(ctx, tx, *cmd.TeamID); existsErr != nil {
		return nil, existsErr
	} else if !exists {
		return nil, service.ErrTeamNotFound
	}
	return nil, service.ErrBatchImageInsufficientBalance
}

func captureTeamBatchImageBalance(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	if (cmd.HoldAmount <= 0 && cmd.ActualAmount <= 0) || cmd.TeamID == nil || *cmd.TeamID <= 0 {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	if cmd.ActualAmount-cmd.HoldAmount > 0.00000001 {
		return nil, service.ErrBatchImageSettlementCostExceedsHold
	}
	var balance, frozen float64
	err := tx.QueryRowContext(ctx, `
		UPDATE teams
		SET balance = balance
				+ CASE WHEN $1 > $2 THEN $1 - $2 ELSE 0 END
				- CASE WHEN $2 > $1 THEN $2 - $1 ELSE 0 END,
			frozen_balance = COALESCE(frozen_balance, 0) - $1,
			updated_at = NOW()
		WHERE id = $3 AND deleted_at IS NULL AND COALESCE(frozen_balance, 0) >= $1
		RETURNING balance, frozen_balance
	`, cmd.HoldAmount, cmd.ActualAmount, *cmd.TeamID).Scan(&balance, &frozen)
	if err == nil {
		if cmd.ActualAmount > 0 {
			if _, budgetErr := deductTeamUsageBillingBalance(ctx, tx, *cmd.TeamID, cmd.UserID, cmd.ActualAmount, false); budgetErr != nil {
				return nil, budgetErr
			}
		}
		return &service.BatchImageBalanceHoldResult{NewBalance: &balance, FrozenBalance: &frozen}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if exists, existsErr := teamExistsForBilling(ctx, tx, *cmd.TeamID); existsErr != nil {
		return nil, existsErr
	} else if !exists {
		return nil, service.ErrTeamNotFound
	}
	return nil, errors.New("batch image team frozen balance is insufficient")
}

func releaseTeamBatchImageBalance(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	if cmd.HoldAmount <= 0 || cmd.TeamID == nil || *cmd.TeamID <= 0 {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	held, heldErr := batchImageHoldClaimExists(ctx, tx, service.BatchImageHoldRequestID(cmd.BatchID), cmd.APIKeyID)
	if heldErr != nil {
		return nil, heldErr
	}
	if !held {
		logger.LegacyPrintf("repository.usage_billing", "[BatchImage] team release skipped, hold was never reserved: batch=%s", cmd.BatchID)
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	var balance, frozen float64
	err := tx.QueryRowContext(ctx, `
		UPDATE teams
		SET balance = balance + $1,
			frozen_balance = COALESCE(frozen_balance, 0) - $1,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL AND COALESCE(frozen_balance, 0) >= $1
		RETURNING balance, frozen_balance
	`, cmd.HoldAmount, *cmd.TeamID).Scan(&balance, &frozen)
	if err == nil {
		return &service.BatchImageBalanceHoldResult{NewBalance: &balance, FrozenBalance: &frozen}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if exists, existsErr := teamExistsForBilling(ctx, tx, *cmd.TeamID); existsErr != nil {
		return nil, existsErr
	} else if !exists {
		return nil, service.ErrTeamNotFound
	}
	return nil, errors.New("batch image team frozen balance is insufficient")
}

func teamExistsForBilling(ctx context.Context, tx *sql.Tx, teamID int64) (bool, error) {
	var exists int
	err := tx.QueryRowContext(ctx, `
		SELECT 1
		FROM teams
		WHERE id = $1 AND deleted_at IS NULL
	`, teamID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
