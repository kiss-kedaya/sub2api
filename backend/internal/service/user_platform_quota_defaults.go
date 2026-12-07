package service

import (
	"context"

	dbent "github.com/Wei-Shaw/sub2api/ent"
)

// snapshotUserPlatformQuotaDefaults initializes configured platform quota limits
// for a newly created user. Callers treat errors as best-effort (fail-open).
func snapshotUserPlatformQuotaDefaults(ctx context.Context, repo UserPlatformQuotaRepository, userID int64, quotas map[string]*DefaultPlatformQuotaSetting) error {
	if repo == nil || userID <= 0 || len(quotas) == 0 {
		return nil
	}
	// Missing rows mean unlimited; explicit zero is a configured limit.
	records := make([]UserPlatformQuotaRecord, 0, len(quotas))
	for platform, quota := range quotas {
		if !quota.HasAnyLimit() {
			continue
		}
		records = append(records, UserPlatformQuotaRecord{
			UserID:          userID,
			Platform:        platform,
			DailyLimitUSD:   quota.DailyLimitUSD,
			WeeklyLimitUSD:  quota.WeeklyLimitUSD,
			MonthlyLimitUSD: quota.MonthlyLimitUSD,
		})
	}
	if len(records) == 0 {
		return nil
	}
	// Execute outside any active caller transaction so a best-effort quota failure
	// cannot abort user creation or registration.
	return repo.BulkInsertInitial(dbent.WithoutTx(ctx), records)
}
