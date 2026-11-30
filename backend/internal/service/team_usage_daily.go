package service

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

// TeamUsageDailyDelta describes one atomic consumption increment for team_usage_daily.
type TeamUsageDailyDelta struct {
	TeamID       int64
	UserID       int64
	BucketDate   string
	Requests     int64
	InputTokens  int64
	OutputTokens int64
	CacheTokens  int64
	TotalCost    float64
	ActualCost   float64
}

// TeamUsageDailyRecorder persists incremental daily team usage rollups.
type TeamUsageDailyRecorder interface {
	UpsertTeamUsageDaily(ctx context.Context, delta TeamUsageDailyDelta) error
}

func teamSubsiteIDFromAPIKey(apiKey *APIKey) *int64 {
	if apiKey == nil || apiKey.Team == nil || apiKey.Team.SubsiteID == nil || *apiKey.Team.SubsiteID <= 0 {
		return nil
	}
	v := *apiKey.Team.SubsiteID
	return &v
}

func teamUsageBucketDate(occurredAt time.Time) string {
	if occurredAt.IsZero() {
		occurredAt = timezone.Now()
	} else if loc := timezone.Location(); loc != nil {
		occurredAt = occurredAt.In(loc)
	}
	return occurredAt.Format("2006-01-02")
}

func recordTeamUsageDailyBestEffort(ctx context.Context, recorder TeamUsageDailyRecorder, usageLog *UsageLog) {
	if recorder == nil || usageLog == nil || usageLog.TeamID == nil || *usageLog.TeamID <= 0 || usageLog.UserID <= 0 {
		return
	}
	delta := TeamUsageDailyDelta{
		TeamID:       *usageLog.TeamID,
		UserID:       usageLog.UserID,
		BucketDate:   teamUsageBucketDate(usageLog.CreatedAt),
		Requests:     1,
		InputTokens:  int64(usageLog.InputTokens),
		OutputTokens: int64(usageLog.OutputTokens),
		CacheTokens:  int64(usageLog.CacheCreationTokens + usageLog.CacheReadTokens),
		TotalCost:    usageLog.TotalCost,
		ActualCost:   usageLog.ActualCost,
	}
	writeCtx, cancel := detachedBillingContext(ctx)
	defer cancel()
	if err := recorder.UpsertTeamUsageDaily(writeCtx, delta); err != nil {
		logger.LegacyPrintf("service.team_usage", "Warning: upsert team_usage_daily failed for team=%d user=%d: %v", delta.TeamID, delta.UserID, err)
	}
}
