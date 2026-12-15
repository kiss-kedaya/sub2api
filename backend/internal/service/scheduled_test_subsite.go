package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/chanshui"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/robfig/cron/v3"
)

var (
	ErrSubsiteScheduledTestQuotaExceeded = infraerrors.BadRequest("SUBSITE_SCHEDULED_TEST_QUOTA_EXCEEDED", "maximum scheduled test plans per subsite reached")
	ErrSubsiteAccountQualityPlanLimit    = infraerrors.BadRequest("SUBSITE_ACCOUNT_QUALITY_PLAN_LIMIT", "maximum quality check plans per account reached")
	ErrSubsiteQualityPlanQuotaExceeded   = infraerrors.BadRequest("SUBSITE_QUALITY_PLAN_QUOTA_EXCEEDED", "maximum enabled quality check plans per subsite reached")
	ErrSubsiteScheduledTestPlanNotFound  = infraerrors.NotFound("PLAN_NOT_FOUND", "plan not found")
)

const (
	SubsiteScheduledTestMaxPlans               = 5
	SubsiteScheduledTestMaxEnabledQualityPlans = 3
	SubsiteScheduledTestMaxQualityPerAccount   = 1
	SubsiteScheduledTestMinQualityInterval     = 30 * time.Minute
	SubsiteScheduledTestMinPlainInterval       = 15 * time.Minute
	SubsiteScheduledTestMinMaxResults          = 1
	SubsiteScheduledTestMaxMaxResults          = 50
	SubsiteScheduledTestDefaultMaxResults      = 20
	SubsiteScheduledTestMinTimeout             = 10
	SubsiteScheduledTestMaxTimeout             = 300
	SubsiteScheduledTestDefaultTimeout         = 180
	SubsiteScheduledTestMaxSections            = 3
	SubsiteScheduledTestAuditCooldown          = 5 * time.Minute
	SubsiteScheduledTestDeferDelay             = 90 * time.Second
	SubsiteScheduledTestDefaultPrompt          = "Reply with OK."
	SubsiteScheduledTestProviderExternal       = "quality_audit"
)

var subsiteAllowedQualitySections = map[string]bool{
	"fingerprint": true,
	"injection":   true,
	"hidden":      true,
	"cache":       true,
	"tools":       true,
	"thinking":    true,
}

var (
	subsiteQualityBrandURLPattern  = regexp.MustCompile(`(?i)https?://[^\s"'<>]*(?:chanshui|kedaya|sub2api)[^\s"'<>]*`)
	subsiteQualityBrandHostPattern = regexp.MustCompile(`(?i)\b(?:[a-z0-9-]+\.)*(?:chanshui\.dev|kedaya\.ai)\b`)
	subsiteQualityBrandWordPattern = regexp.MustCompile(`(?i)\b(?:chanshui|kedaya|sub2api)\b|可达鸭`)
	subsiteQualityAuditURLKeys     = map[string]bool{"base_url": true, "service_url": true, "poll_url": true}
	subsiteQualityChineseReplacer  = strings.NewReplacer(
		"掺水检测", "质量审计",
		"掺水创建", "质量审计提交",
		"掺水轮询", "质量审计轮询",
		"掺水提交", "质量审计提交",
		"掺水", "质量审计",
	)
)

// SubsiteScheduledTestQuota summarizes tenant-wide scheduled probe quota usage.
type SubsiteScheduledTestQuota struct {
	TotalPlans             int `json:"total_plans"`
	MaxPlans               int `json:"max_plans"`
	EnabledQualityPlans    int `json:"enabled_quality_plans"`
	MaxEnabledQualityPlans int `json:"max_enabled_quality_plans"`
	AccountQualityPlans    int `json:"account_quality_plans"`
	MaxAccountQualityPlans int `json:"max_account_quality_plans"`
}

// ValidateSubsiteScheduledTestCron validates a 5-field cron expression and enforces
// minimum spacing across ALL intra-day firings, midnight wrap-arounds across any
// consecutive active calendar days (including weekday skips and leap years), and an
// 8-day forward firing window so burst schedules (such as "0,1 0 * * *",
// "0,59 0,23 * * 0,1,2,3,4,5", or "0,59 0,23 * * 1,2") cannot bypass the floor.
func ValidateSubsiteScheduledTestCron(cronExpr string, qualityCheckEnabled bool, now time.Time) (time.Time, error) {
	cronExpr = strings.TrimSpace(cronExpr)
	if cronExpr == "" {
		return time.Time{}, infraerrors.BadRequest("INVALID_CRON_EXPRESSION", "cron expression is required")
	}
	upperExpr := strings.ToUpper(cronExpr)
	if strings.HasPrefix(upperExpr, "CRON_TZ=") || strings.HasPrefix(upperExpr, "TZ=") {
		return time.Time{}, infraerrors.BadRequest("INVALID_CRON_EXPRESSION", "timezone prefixes are not allowed in cron expressions")
	}
	sched, err := scheduledTestCronParser.Parse(cronExpr)
	if err != nil {
		return time.Time{}, infraerrors.BadRequest("INVALID_CRON_EXPRESSION", "invalid cron expression")
	}
	minInterval := SubsiteScheduledTestMinPlainInterval
	if qualityCheckEnabled {
		minInterval = SubsiteScheduledTestMinQualityInterval
	}
	tooShortErr := infraerrors.BadRequest(
		"SUBSITE_SCHEDULED_TEST_INTERVAL_TOO_SHORT",
		fmt.Sprintf("minimum interval is %d minutes", int(minInterval/time.Minute)),
	)

	nowUTC := now.UTC()
	if spec, ok := sched.(*cron.SpecSchedule); ok {
		spec.Location = time.UTC
	}
	first := sched.Next(nowUTC)
	if first.IsZero() {
		return time.Time{}, infraerrors.BadRequest("INVALID_CRON_EXPRESSION", "cron expression never fires")
	}

	if spec, ok := sched.(*cron.SpecSchedule); ok {
		minMinutes := int(minInterval / time.Minute)
		dailyMinutes := make([]int, 0, 64)
		for h := 0; h < 24; h++ {
			if (spec.Hour & (1 << uint(h))) == 0 {
				continue
			}
			for m := 0; m < 60; m++ {
				if (spec.Minute & (1 << uint(m))) != 0 {
					dailyMinutes = append(dailyMinutes, h*60+m)
				}
			}
		}
		if len(dailyMinutes) == 0 {
			return time.Time{}, infraerrors.BadRequest("INVALID_CRON_EXPRESSION", "cron expression never fires")
		}
		// 1. Check every intra-day adjacent firing gap.
		for i := 1; i < len(dailyMinutes); i++ {
			if dailyMinutes[i]-dailyMinutes[i-1] < minMinutes {
				return time.Time{}, tooShortErr
			}
		}
		// 2. If the midnight wrap-around (last firing of day D -> first firing of day D+1)
		// is shorter than minInterval, verify whether ANY two consecutive calendar days
		// across a full 8-year leap+weekday alignment cycle can both match the schedule.
		wrapMinutes := 1440 - dailyMinutes[len(dailyMinutes)-1] + dailyMinutes[0]
		if wrapMinutes < minMinutes {
			lastOffset := time.Duration(dailyMinutes[len(dailyMinutes)-1]) * time.Minute
			anchor := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
			limit := anchor.AddDate(8, 0, 1)
			cur := sched.Next(anchor.Add(-time.Minute))
			for !cur.IsZero() && cur.Before(limit) {
				dayStart := time.Date(cur.Year(), cur.Month(), cur.Day(), 0, 0, 0, 0, time.UTC)
				lastOnDay := dayStart.Add(lastOffset)
				nextDayFire := sched.Next(lastOnDay)
				if nextDayFire.IsZero() {
					break
				}
				if nextDayFire.Sub(lastOnDay) < minInterval {
					return time.Time{}, tooShortErr
				}
				cur = nextDayFire
			}
		}
	}

	// 3. Forward firing sample across at least 8 full days from `first`.
	windowEnd := first.Add(8 * 24 * time.Hour)
	prev := first
	for i := 0; i < 2000; i++ {
		next := sched.Next(prev)
		if next.IsZero() {
			break
		}
		if next.Sub(prev) < minInterval {
			return time.Time{}, tooShortErr
		}
		prev = next
		if i >= 2 && !prev.Before(windowEnd) {
			break
		}
	}
	return first, nil
}

// ValidateSubsiteScheduledTestAccountEligibility verifies that a tenant-owned
// self-operated account can host active scheduled test plans.
func ValidateSubsiteScheduledTestAccountEligibility(account *Account) error {
	if account == nil || account.SubsiteID == nil {
		return infraerrors.NotFound("ACCOUNT_NOT_FOUND", "account not found")
	}
	if account.Status != StatusActive {
		return infraerrors.BadRequest("SUBSITE_SCHEDULED_TEST_ACCOUNT_INACTIVE", "account must be active")
	}
	if account.Type != AccountTypeAPIKey || account.IsCredentialShadow() {
		return infraerrors.BadRequest("SUBSITE_SCHEDULED_TEST_ACCOUNT_UNSUPPORTED", "scheduled tests require a directly configured API-key account")
	}
	return nil
}

// NormalizeSubsiteScheduledTestPlan locks platform-controlled fields, clamps numeric
// bounds, maps the external quality provider name, validates the section allowlist,
// and enforces the cron interval floor.
func NormalizeSubsiteScheduledTestPlan(subsiteID int64, plan *ScheduledTestPlan, now time.Time) error {
	if subsiteID <= 0 {
		return infraerrors.Forbidden("SUBSITE_CONTEXT_REQUIRED", "subsite context required")
	}
	if plan == nil {
		return infraerrors.BadRequest("INVALID_PLAN", "scheduled test plan is required")
	}

	subID := subsiteID
	plan.SubsiteID = &subID
	if plan.GroupID != nil && *plan.GroupID <= 0 {
		return infraerrors.BadRequest("INVALID_GROUP_ID", "invalid group_id")
	}
	plan.PromptText = SubsiteScheduledTestDefaultPrompt
	plan.ModelID = strings.TrimSpace(plan.ModelID)
	if plan.ModelID == "" {
		return infraerrors.BadRequest("INVALID_MODEL_ID", "model_id is required")
	}

	if plan.MaxResults <= 0 {
		plan.MaxResults = SubsiteScheduledTestDefaultMaxResults
	} else if plan.MaxResults < SubsiteScheduledTestMinMaxResults {
		plan.MaxResults = SubsiteScheduledTestMinMaxResults
	} else if plan.MaxResults > SubsiteScheduledTestMaxMaxResults {
		plan.MaxResults = SubsiteScheduledTestMaxMaxResults
	}

	provider := strings.ToLower(strings.TrimSpace(plan.QualityProvider))
	switch provider {
	case "", SubsiteScheduledTestProviderExternal, QualityProviderChanshui:
		plan.QualityProvider = QualityProviderChanshui
	default:
		if plan.QualityCheckEnabled {
			return infraerrors.BadRequest("INVALID_QUALITY_PROVIDER", "unsupported quality provider")
		}
		plan.QualityProvider = QualityProviderChanshui
	}

	// Always overwrite BaseURL server-side; never accept tenant-supplied audit URLs.
	plan.QualityConfig.BaseURL = DefaultChanshuiBaseURL
	if strings.TrimSpace(plan.QualityConfig.Protocol) == "" {
		plan.QualityConfig.Protocol = "auto"
	}
	if plan.QualityConfig.Timeout <= 0 {
		plan.QualityConfig.Timeout = SubsiteScheduledTestDefaultTimeout
	} else if plan.QualityConfig.Timeout < SubsiteScheduledTestMinTimeout {
		plan.QualityConfig.Timeout = SubsiteScheduledTestMinTimeout
	} else if plan.QualityConfig.Timeout > SubsiteScheduledTestMaxTimeout {
		plan.QualityConfig.Timeout = SubsiteScheduledTestMaxTimeout
	}

	if plan.QualityCheckEnabled {
		if plan.QualityConfig.Sections == nil {
			plan.QualityConfig.Sections = []string{"fingerprint"}
		} else if len(plan.QualityConfig.Sections) == 0 {
			return infraerrors.BadRequest("INVALID_QUALITY_SECTIONS", "at least 1 audit section must be selected")
		}
		seen := make(map[string]bool, len(plan.QualityConfig.Sections))
		cleaned := make([]string, 0, len(plan.QualityConfig.Sections))
		for _, rawSection := range plan.QualityConfig.Sections {
			sec := strings.ToLower(strings.TrimSpace(rawSection))
			if sec == "" {
				continue
			}
			if !subsiteAllowedQualitySections[sec] {
				return infraerrors.BadRequest("INVALID_QUALITY_SECTIONS", "unsupported audit section")
			}
			if !seen[sec] {
				seen[sec] = true
				cleaned = append(cleaned, sec)
			}
		}
		if len(cleaned) == 0 {
			return infraerrors.BadRequest("INVALID_QUALITY_SECTIONS", "at least 1 audit section must be selected")
		}
		if len(cleaned) > SubsiteScheduledTestMaxSections {
			return infraerrors.BadRequest("INVALID_QUALITY_SECTIONS", fmt.Sprintf("at most %d audit sections are allowed", SubsiteScheduledTestMaxSections))
		}
		plan.QualityConfig.Sections = cleaned
		if err := plan.QualityConfig.Normalize(plan.ModelID); err != nil {
			return infraerrors.BadRequest("INVALID_QUALITY_CONFIG", SanitizeSubsiteQualityMessage(err.Error()))
		}
		// Re-enforce platform default BaseURL after Normalize.
		plan.QualityConfig.BaseURL = DefaultChanshuiBaseURL
	} else {
		plan.QualityConfig.Sections = []string{"fingerprint"}
		plan.QualityConfig.StopCondition = nil
	}

	plan.CronExpression = strings.TrimSpace(plan.CronExpression)
	nextRun, err := ValidateSubsiteScheduledTestCron(plan.CronExpression, plan.QualityCheckEnabled, now)
	if err != nil {
		return err
	}
	plan.NextRunAt = &nextRun
	return nil
}

// GetSubsiteQuota loads tenant-wide and per-account scheduled test plan counts.
func (s *ScheduledTestService) GetSubsiteQuota(ctx context.Context, subsiteID, accountID int64) (*SubsiteScheduledTestQuota, error) {
	quota := &SubsiteScheduledTestQuota{
		MaxPlans:               SubsiteScheduledTestMaxPlans,
		MaxEnabledQualityPlans: SubsiteScheduledTestMaxEnabledQualityPlans,
		MaxAccountQualityPlans: SubsiteScheduledTestMaxQualityPerAccount,
	}
	subRepo, ok := s.planRepo.(ScheduledTestPlanSubsiteRepository)
	if !ok {
		return quota, nil
	}
	total, err := subRepo.CountBySubsite(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	enabledQuality, err := subRepo.CountEnabledQualityBySubsite(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	quota.TotalPlans = total
	quota.EnabledQualityPlans = enabledQuality
	if accountID > 0 {
		acctQuality, err := subRepo.CountQualityByAccount(ctx, accountID)
		if err != nil {
			return nil, err
		}
		quota.AccountQualityPlans = acctQuality
	}
	return quota, nil
}

// CreateSubsitePlan validates ownership, eligibility, hard quotas, cron floor, and locked fields before persisting.
func (s *ScheduledTestService) CreateSubsitePlan(
	ctx context.Context,
	subsiteID int64,
	account *Account,
	plan *ScheduledTestPlan,
) (*ScheduledTestPlan, error) {
	if account == nil || account.SubsiteID == nil || *account.SubsiteID != subsiteID {
		return nil, infraerrors.NotFound("ACCOUNT_NOT_FOUND", "account not found")
	}
	if err := ValidateSubsiteScheduledTestAccountEligibility(account); err != nil {
		return nil, err
	}
	plan.AccountID = account.ID
	if err := NormalizeSubsiteScheduledTestPlan(subsiteID, plan, time.Now()); err != nil {
		return nil, err
	}
	if txRepo, ok := s.planRepo.(ScheduledTestPlanSubsiteTxRepository); ok {
		return txRepo.CreateSubsitePlanWithQuota(ctx, subsiteID, plan, ScheduledTestSubsiteQuotaLimits{
			MaxPlans:               SubsiteScheduledTestMaxPlans,
			MaxEnabledQualityPlans: SubsiteScheduledTestMaxEnabledQualityPlans,
			MaxQualityPerAccount:   SubsiteScheduledTestMaxQualityPerAccount,
		})
	}
	subRepo, ok := s.planRepo.(ScheduledTestPlanSubsiteRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}
	total, err := subRepo.CountBySubsite(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	if total >= SubsiteScheduledTestMaxPlans {
		return nil, ErrSubsiteScheduledTestQuotaExceeded
	}
	if plan.QualityCheckEnabled {
		acctQuality, err := subRepo.CountQualityByAccount(ctx, account.ID)
		if err != nil {
			return nil, err
		}
		if acctQuality >= SubsiteScheduledTestMaxQualityPerAccount {
			return nil, ErrSubsiteAccountQualityPlanLimit
		}
		if plan.Enabled {
			enabledQuality, err := subRepo.CountEnabledQualityBySubsite(ctx, subsiteID)
			if err != nil {
				return nil, err
			}
			if enabledQuality >= SubsiteScheduledTestMaxEnabledQualityPlans {
				return nil, ErrSubsiteQualityPlanQuotaExceeded
			}
		}
	}
	return s.planRepo.Create(ctx, plan)
}

// UpdateSubsitePlan enforces tenant ownership, delta quotas, cron floor, and locked fields on update.
func (s *ScheduledTestService) UpdateSubsitePlan(
	ctx context.Context,
	subsiteID int64,
	account *Account,
	existing *ScheduledTestPlan,
	updated *ScheduledTestPlan,
) (*ScheduledTestPlan, error) {
	if existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsiteID {
		return nil, ErrSubsiteScheduledTestPlanNotFound
	}
	if account == nil || account.SubsiteID == nil || *account.SubsiteID != subsiteID || existing.AccountID != account.ID {
		return nil, ErrSubsiteScheduledTestPlanNotFound
	}
	updated.ID = existing.ID
	updated.AccountID = existing.AccountID
	if updated.Enabled {
		if err := ValidateSubsiteScheduledTestAccountEligibility(account); err != nil {
			return nil, err
		}
	}
	if err := NormalizeSubsiteScheduledTestPlan(subsiteID, updated, time.Now()); err != nil {
		return nil, err
	}
	var (
		saved *ScheduledTestPlan
		err   error
	)
	if txRepo, ok := s.planRepo.(ScheduledTestPlanSubsiteTxRepository); ok {
		saved, err = txRepo.UpdateSubsitePlanWithQuota(ctx, subsiteID, updated, ScheduledTestSubsiteQuotaLimits{
			MaxPlans:               SubsiteScheduledTestMaxPlans,
			MaxEnabledQualityPlans: SubsiteScheduledTestMaxEnabledQualityPlans,
			MaxQualityPerAccount:   SubsiteScheduledTestMaxQualityPerAccount,
		})
	} else {
		subRepo, ok := s.planRepo.(ScheduledTestPlanSubsiteRepository)
		if !ok {
			return nil, ErrServiceUnavailable
		}
		if !existing.QualityCheckEnabled && updated.QualityCheckEnabled {
			acctQuality, countErr := subRepo.CountQualityByAccount(ctx, existing.AccountID)
			if countErr != nil {
				return nil, countErr
			}
			if acctQuality >= SubsiteScheduledTestMaxQualityPerAccount {
				return nil, ErrSubsiteAccountQualityPlanLimit
			}
		}
		if updated.Enabled && updated.QualityCheckEnabled && (!existing.Enabled || !existing.QualityCheckEnabled) {
			enabledQuality, countErr := subRepo.CountEnabledQualityBySubsite(ctx, subsiteID)
			if countErr != nil {
				return nil, countErr
			}
			if enabledQuality >= SubsiteScheduledTestMaxEnabledQualityPlans {
				return nil, ErrSubsiteQualityPlanQuotaExceeded
			}
		}
		saved, err = s.planRepo.Update(ctx, updated)
	}
	if err != nil {
		return nil, err
	}
	if existing.QualityCheckEnabled && (!saved.Enabled || !saved.QualityCheckEnabled) {
		s.releasePlanQualityPause(ctx, existing.AccountID, existing.ID)
	}
	return saved, nil
}

// DeleteSubsitePlan deletes a tenant-owned plan and releases any quality-pause
// ownership marker held by the plan so its account is never left permanently unschedulable.
func (s *ScheduledTestService) DeleteSubsitePlan(ctx context.Context, subsiteID int64, existing *ScheduledTestPlan) error {
	if existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsiteID {
		return ErrSubsiteScheduledTestPlanNotFound
	}
	if err := s.planRepo.Delete(ctx, existing.ID); err != nil {
		return err
	}
	if existing.QualityCheckEnabled {
		s.releasePlanQualityPause(ctx, existing.AccountID, existing.ID)
	}
	return nil
}

// ListSubsiteResults returns bounded results (limit 1..50) for a tenant-owned plan.
func (s *ScheduledTestService) ListSubsiteResults(ctx context.Context, planID int64, limit int, afterID int64) ([]*ScheduledTestResult, error) {
	if limit <= 0 {
		limit = SubsiteScheduledTestDefaultMaxResults
	} else if limit > SubsiteScheduledTestMaxMaxResults {
		limit = SubsiteScheduledTestMaxMaxResults
	}
	return s.ListResultsAfter(ctx, planID, limit, afterID)
}

// MapSubsiteQualityProviderExternal translates internal provider IDs to white-label API names.
func MapSubsiteQualityProviderExternal(internal string) string {
	switch strings.ToLower(strings.TrimSpace(internal)) {
	case "", QualityProviderChanshui, SubsiteScheduledTestProviderExternal:
		return SubsiteScheduledTestProviderExternal
	default:
		return internal
	}
}

// SanitizeSubsiteQualityMessage scrubs secrets, sister-brand names, and internal audit
// hostnames so subsite owner APIs remain strictly white-label.
func SanitizeSubsiteQualityMessage(raw string) string {
	if raw == "" {
		return ""
	}
	if redacted, ok := chanshui.Redact(raw, "", "").(string); ok {
		raw = redacted
	}
	raw = subsiteQualityChineseReplacer.Replace(raw)
	raw = subsiteQualityBrandURLPattern.ReplaceAllString(raw, "[redacted]")
	raw = subsiteQualityBrandHostPattern.ReplaceAllString(raw, "[redacted]")
	raw = subsiteQualityBrandWordPattern.ReplaceAllString(raw, SubsiteScheduledTestProviderExternal)
	return raw
}

// SanitizeSubsiteQualityResponseText redacts credentials, strips audit URLs, maps
// provider "chanshui" -> "quality_audit", and scrubs brand traces in JSON or plain text.
func SanitizeSubsiteQualityResponseText(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err == nil && obj != nil {
		if prov, ok := obj["provider"].(string); ok && strings.EqualFold(strings.TrimSpace(prov), QualityProviderChanshui) {
			obj["provider"] = SubsiteScheduledTestProviderExternal
		}
		redacted := chanshui.Redact(obj, "", "")
		cleaned := sanitizeSubsiteQualityJSONValue(redacted)
		if encoded, err := json.Marshal(cleaned); err == nil {
			return string(encoded)
		}
	}
	return SanitizeSubsiteQualityMessage(raw)
}

func sanitizeSubsiteQualityJSONValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			lower := strings.ToLower(strings.TrimSpace(k))
			if subsiteQualityAuditURLKeys[lower] {
				continue
			}
			if lower == "provider" {
				if s, ok := x.(string); ok && strings.EqualFold(strings.TrimSpace(s), QualityProviderChanshui) {
					out[k] = SubsiteScheduledTestProviderExternal
					continue
				}
			}
			out[k] = sanitizeSubsiteQualityJSONValue(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = sanitizeSubsiteQualityJSONValue(x)
		}
		return out
	case string:
		return SanitizeSubsiteQualityMessage(v)
	default:
		return value
	}
}
