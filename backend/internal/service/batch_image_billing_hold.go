package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

const (
	batchImageHoldRequestPrefix    = "batch_image_hold:"
	batchImageCaptureRequestPrefix = "batch_image_capture:"
	batchImageReleaseRequestPrefix = "batch_image_release:"
	batchImageBonusHoldTTL         = 24 * time.Hour
)

func BatchImageHoldRequestID(batchID string) string {
	return batchImageHoldRequestPrefix + strings.TrimSpace(batchID)
}

func BatchImageCaptureRequestID(batchID string) string {
	return batchImageCaptureRequestPrefix + strings.TrimSpace(batchID)
}

func BatchImageReleaseRequestID(batchID string) string {
	return batchImageReleaseRequestPrefix + strings.TrimSpace(batchID)
}

func buildBatchImageHoldCommand(job *BatchImageJob, requestID string, actualAmount float64, payloadHash string) (*BatchImageBalanceHoldCommand, error) {
	if job == nil {
		return nil, ErrBatchImageBillingHoldFailed
	}
	if job.APIKeyID == nil || *job.APIKeyID <= 0 {
		return nil, ErrBatchImageSettlementMissingAPIKeyID
	}
	holdAmount := job.EstimatedCost
	if job.HoldAmount != nil {
		holdAmount = *job.HoldAmount
	}
	if holdAmount < 0 {
		holdAmount = 0
	}
	if actualAmount < 0 {
		actualAmount = 0
	}
	return &BatchImageBalanceHoldCommand{
		RequestID:          requestID,
		APIKeyID:           *job.APIKeyID,
		UserID:             job.UserID,
		TeamID:             cloneInt64Pointer(job.TeamID),
		BatchID:            job.BatchID,
		HoldAmount:         holdAmount,
		ActualAmount:       actualAmount,
		RequestPayloadHash: strings.TrimSpace(payloadHash),
	}, nil
}

func reserveBatchImageBalanceHoldWithPreauth(
	ctx context.Context,
	repo UsageBillingRepository,
	job *BatchImageJob,
	payloadHash string,
	preauthRequestID string,
) (bool, error) {
	if repo == nil {
		return false, ErrBatchImageBillingHoldFailed.WithCause(errors.New("batch image billing repository is not configured"))
	}
	cmd, err := buildBatchImageHoldCommand(job, BatchImageHoldRequestID(job.BatchID), 0, payloadHash)
	if err != nil {
		return false, err
	}
	if cmd.HoldAmount <= 0 {
		return false, nil
	}
	cmd.PreauthRequestID = strings.TrimSpace(preauthRequestID)
	res, err := repo.ReserveBatchImageBalance(ctx, cmd)
	if err != nil {
		if errors.Is(err, ErrBatchImageInsufficientBalance) {
			return false, ErrBatchImageInsufficientBalance
		}
		return false, ErrBatchImageBillingHoldFailed.WithCause(err)
	}
	return res == nil || res.Applied, nil
}

func captureBatchImageBalanceHold(ctx context.Context, repo UsageBillingRepository, job *BatchImageJob, actualAmount float64, payloadHash string) (bool, error) {
	if repo == nil {
		return false, ErrBatchImageSettlementBillingFailed.WithCause(errors.New("batch image billing repository is not configured"))
	}
	cmd, err := buildBatchImageHoldCommand(job, BatchImageCaptureRequestID(job.BatchID), actualAmount, payloadHash)
	if err != nil {
		return false, err
	}
	res, err := repo.CaptureBatchImageBalance(ctx, cmd)
	if err != nil {
		return false, ErrBatchImageSettlementBillingFailed.WithCause(err)
	}
	return res != nil && res.Applied, nil
}

// BatchImageAPIKeyQuotaUpdater abstracts API key quota and rate-limit usage
// persistence when a batch image hold is captured during settlement.
type BatchImageAPIKeyQuotaUpdater interface {
	UpdateQuotaUsed(ctx context.Context, apiKeyID int64, cost float64) error
	UpdateRateLimitUsage(ctx context.Context, apiKeyID int64, cost float64) error
}

type batchImageBillingCacheProvider interface {
	BillingCacheService() *BillingCacheService
}

func resolveBatchImageBillingCache(explicit *BillingCacheService, authCache APIKeyAuthCacheInvalidator) *BillingCacheService {
	if explicit != nil {
		return explicit
	}
	if provider, ok := authCache.(batchImageBillingCacheProvider); ok && provider != nil {
		return provider.BillingCacheService()
	}
	return nil
}

func resolveBatchImageAPIKeyQuotaUpdater(explicit BatchImageAPIKeyQuotaUpdater, authCache APIKeyAuthCacheInvalidator) BatchImageAPIKeyQuotaUpdater {
	if explicit != nil {
		return explicit
	}
	if updater, ok := authCache.(BatchImageAPIKeyQuotaUpdater); ok && updater != nil {
		return updater
	}
	return nil
}

func invalidateBatchImageBalanceAndAuthCache(ctx context.Context, billingCache *BillingCacheService, authCache APIKeyAuthCacheInvalidator, userID int64, teamID *int64) {
	if userID <= 0 && (teamID == nil || *teamID <= 0) {
		return
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	if bc := resolveBatchImageBillingCache(billingCache, authCache); bc != nil {
		invCtx, cancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		if teamID != nil && *teamID > 0 {
			_ = bc.InvalidateTeamBalance(invCtx, *teamID)
		} else if userID > 0 {
			_ = bc.InvalidateUserBalance(invCtx, userID)
		}
		cancel()
	}
	if authCache != nil {
		invCtx, cancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		if teamID != nil && *teamID > 0 {
			if teamInv, ok := authCache.(interface {
				InvalidateAuthCacheByTeamAndUserID(context.Context, int64, int64)
			}); ok && userID > 0 {
				teamInv.InvalidateAuthCacheByTeamAndUserID(invCtx, *teamID, userID)
			} else if teamInv, ok := authCache.(interface {
				InvalidateAuthCacheByTeamID(context.Context, int64)
			}); ok {
				teamInv.InvalidateAuthCacheByTeamID(invCtx, *teamID)
			} else if userID > 0 {
				authCache.InvalidateAuthCacheByUserID(invCtx, userID)
			}
		} else if userID > 0 {
			authCache.InvalidateAuthCacheByUserID(invCtx, userID)
		}
		cancel()
	}
}

func releaseBatchImageBalanceHold(ctx context.Context, repo UsageBillingRepository, job *BatchImageJob, payloadHash string) error {
	if repo == nil || job == nil {
		return nil
	}
	if isBatchImageJobBonusOnly(job) {
		return nil
	}
	cmd, err := buildBatchImageHoldCommand(job, BatchImageReleaseRequestID(job.BatchID), 0, payloadHash)
	if err != nil {
		return err
	}
	if cmd.HoldAmount <= 0 {
		return nil
	}
	if _, err := repo.ReleaseBatchImageBalance(ctx, cmd); err != nil {
		// 同一 release request id 出现指纹冲突，说明此前已有一次携带不同
		// payloadHash 的释放成功提交（资金已归还）。视为幂等成功，
		// 避免历史指纹不一致的 job 永远卡在释放失败的毒消息循环里。
		if errors.Is(err, ErrUsageBillingRequestConflict) {
			logger.L().Warn("batch_image.release_fingerprint_conflict_treated_as_released",
				zap.String("batch_id", job.BatchID),
			)
			return nil
		}
		return ErrBatchImageBillingHoldFailed.WithCause(err)
	}
	return nil
}

func isBatchImageJobBonusOnly(job *BatchImageJob) bool {
	return job != nil && job.SubsiteSelfOperated &&
		job.SubsiteFundingMode != nil && *job.SubsiteFundingMode == SubsiteFundingModeBonusOnly
}

func reserveBatchImageBonusHold(
	ctx context.Context,
	billingCache *BillingCacheService,
	preauth *BalancePreauthorizationService,
	fallbackStore *subsiteBonusHoldStore,
	subsiteID, userID int64,
	batchID string,
	bonusBalance, holdAmount float64,
) error {
	if holdAmount <= 0 {
		return nil
	}
	if subsiteID <= 0 || userID <= 0 || strings.TrimSpace(batchID) == "" {
		return ErrBatchImageBillingHoldFailed
	}
	requestID := BatchImageHoldRequestID(batchID)
	if billingCache != nil {
		return billingCache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, requestID, bonusBalance, holdAmount, batchImageBonusHoldTTL)
	}
	if preauth != nil {
		if bonusBalance <= 0 || bonusBalance+1e-12 < holdAmount {
			return ErrSubsiteBonusInsufficient
		}
		if rc := preauth.bonusHoldCache(); rc != nil {
			allowed, _, err := rc.ReserveSubsiteBonusHold(ctx, subsiteID, userID, requestID, holdAmount, bonusBalance, batchImageBonusHoldTTL)
			if err != nil {
				return ErrBillingServiceUnavailable.WithCause(err)
			}
			if !allowed {
				return ErrSubsiteBonusInsufficient
			}
			return nil
		}
		if store := preauth.resolveBonusHoldStore(); store != nil {
			if allowed, _ := store.Reserve(subsiteID, userID, requestID, bonusBalance, holdAmount, batchImageBonusHoldTTL); !allowed {
				return ErrSubsiteBonusInsufficient
			}
			return nil
		}
	}
	if fallbackStore != nil {
		if allowed, _ := fallbackStore.Reserve(subsiteID, userID, requestID, bonusBalance, holdAmount, batchImageBonusHoldTTL); !allowed {
			return ErrSubsiteBonusInsufficient
		}
		return nil
	}
	return ErrBatchImageBillingHoldFailed
}

func releaseBatchImageBonusHold(
	ctx context.Context,
	billingCache *BillingCacheService,
	preauth *BalancePreauthorizationService,
	fallbackStore *subsiteBonusHoldStore,
	job *BatchImageJob,
) {
	if !isBatchImageJobBonusOnly(job) || job.SubsiteID == nil || *job.SubsiteID <= 0 || job.UserID <= 0 || strings.TrimSpace(job.BatchID) == "" {
		return
	}
	requestID := BatchImageHoldRequestID(job.BatchID)
	releaseCtx := context.Background()
	if ctx != nil {
		releaseCtx = context.WithoutCancel(ctx)
	}
	releaseCtx, cancel := context.WithTimeout(releaseCtx, 5*time.Second)
	defer cancel()

	if billingCache != nil {
		billingCache.ReleaseSubsiteBonusHold(releaseCtx, *job.SubsiteID, job.UserID, requestID)
		return
	}
	if preauth != nil {
		preauth.releaseSubsiteBonusHold(releaseCtx, *job.SubsiteID, job.UserID, requestID)
		return
	}
	if fallbackStore != nil {
		fallbackStore.Release(*job.SubsiteID, job.UserID, requestID)
	}
}
