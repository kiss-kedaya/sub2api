package handler

import (
	"context"
	"strings"
	"time"

	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
)

func prepareVideoProviderCompletionBilling(ctx context.Context, h *OpenAIGatewayHandler, log *zap.Logger, key *service.APIKey, subject middleware.AuthSubject, taskID string, result *service.OpenAIForwardResult, pending *service.GrokVideoPendingBilling, provider string) *service.OpenAIForwardResult {
	if provider == "" {
		return prepareGrokVideoCompletionBilling(ctx, h, log, key, subject, taskID, result, pending)
	}
	if result == nil || result.VideoCount <= 0 || pending == nil || pending.Provider != provider ||
		key.GroupID == nil || *key.GroupID != pending.GroupID {
		return nil
	}
	if provider == service.VideoProviderMiniMaxH3 && pending.MiniMaxH3BaseCost == nil {
		return nil
	}
	if !h.gatewayService.HasDurableMediaBilling() {
		claimed, err := h.gatewayService.ClaimGrokVideoBilling(ctx, taskID, subject.UserID, key.ID)
		if err != nil || !claimed {
			return nil
		}
	}
	merged := *result
	merged.Model, merged.BillingModel = pending.Model, firstNonEmptyString(pending.BillingModel, pending.Model)
	merged.UpstreamModel = firstNonEmptyString(pending.UpstreamModel, result.UpstreamModel)
	merged.RequestID, merged.ResponseID = service.StableGrokVideoBillingRequestID(taskID), taskID
	merged.Duration = service.GrokVideoE2EDuration(pending.CreatedAt, time.Now())
	if pending.VideoWithAudio {
		merged.VideoWithAudio = true
	}
	merged.VideoProvider = pending.Provider
	merged.VideoInputImageCount = pending.VideoInputImageCount
	if pending.VideoInputImageSurcharge != nil {
		v := *pending.VideoInputImageSurcharge
		merged.VideoInputImageSurcharge = &v
	}
	merged.VideoHasInputVideo = pending.HasInputVideo
	if pending.InputVideoUnitPrice != nil {
		v := *pending.InputVideoUnitPrice
		merged.VideoInputUnitPrice = &v
	}
	merged.VideoInputReserveSeconds = pending.InputVideoReserveSeconds
	if pending.VideoTimeMultiplier != nil {
		v := *pending.VideoTimeMultiplier
		merged.VideoTimeMultiplier = &v
	}
	merged.VideoAddonsFrozen = pending.VideoAddonsFrozen
	if strings.TrimSpace(merged.VideoResolution) == "" {
		merged.VideoResolution = pending.VideoResolution
	}
	if provider == service.VideoProviderMiniMaxH3 {
		merged.VideoResolution, merged.VideoDurationSeconds = pending.VideoResolution, pending.VideoDurationSeconds
		merged.MiniMaxH3BaseCost = pending.MiniMaxH3BaseCost
	}
	if provider == service.VideoProviderSeedance {
		// Ark reports completion tokens for every succeeded task, but the tariff
		// decides whether tokens, a fixed per-task price, or a per-second price is
		// the billable unit (#436). This legacy path has no frozen snapshot, so
		// resolve the mode from the same group/channel pricing the charge uses.
		tokenBilled := h.gatewayService.AsyncVideoTokenBilled(ctx, provider,
			firstNonEmptyString(pending.BillingModel, pending.Model), key)
		merged.VideoTokenBilling = tokenBilled
		if !tokenBilled && merged.VideoDurationSeconds <= 0 {
			merged.VideoDurationSeconds = pending.VideoDurationSeconds
		}
	}
	return &merged
}
