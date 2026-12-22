package service

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestResolveSubsiteOverviewTimezone(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		wantTZ string
	}{
		{name: "empty defaults to Asia/Shanghai", input: "", wantTZ: "Asia/Shanghai"},
		{name: "spaces default to Asia/Shanghai", input: "   ", wantTZ: "Asia/Shanghai"},
		{name: "Asia/Shanghai accepted", input: "Asia/Shanghai", wantTZ: "Asia/Shanghai"},
		{name: "UTC accepted", input: "UTC", wantTZ: "UTC"},
		{name: "America/New_York accepted", input: "America/New_York", wantTZ: "America/New_York"},
		{name: "Local rejected to Asia/Shanghai", input: "Local", wantTZ: "Asia/Shanghai"},
		{name: "lowercase local rejected", input: "local", wantTZ: "Asia/Shanghai"},
		{name: "SQL injection rejected", input: "UTC'; DROP TABLE users;--", wantTZ: "Asia/Shanghai"},
		{name: "path traversal rejected", input: "../UTC", wantTZ: "Asia/Shanghai"},
		{name: "leading slash rejected", input: "/UTC", wantTZ: "Asia/Shanghai"},
		{name: "unknown IANA rejected", input: "Mars/Olympus_Mons", wantTZ: "Asia/Shanghai"},
		{name: "oversized rejected", input: strings.Repeat("A", 65), wantTZ: "Asia/Shanghai"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tz, loc := ResolveSubsiteOverviewTimezone(tc.input)
			require.Equal(t, tc.wantTZ, tz)
			require.NotNil(t, loc)
		})
	}
}

type tzHourlyBucketRepoStub struct {
	SubsiteRepository
	hourly []SubsiteUsageHourly
	daily  []SubsiteUsageDaily
}

func (r *tzHourlyBucketRepoStub) EnsureWallet(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	return &SubsiteWallet{SubsiteID: subsiteID}, nil
}

func (r *tzHourlyBucketRepoStub) ListDomainsBySubsiteID(_ context.Context, _ int64) ([]SubsiteDomain, error) {
	return nil, nil
}

func (r *tzHourlyBucketRepoStub) ListEnabledGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *tzHourlyBucketRepoStub) CountOpenSubsiteTickets(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}

func (r *tzHourlyBucketRepoStub) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *tzHourlyBucketRepoStub) minHourlyBucket(subsiteID int64) (time.Time, bool) {
	var minT time.Time
	found := false
	for _, h := range r.hourly {
		if h.SubsiteID != subsiteID {
			continue
		}
		if !found || h.BucketTime.Before(minT) {
			minT = h.BucketTime
			found = true
		}
	}
	return minT, found
}

func (r *tzHourlyBucketRepoStub) cutoffDate(subsiteID int64, loc *time.Location) (string, bool) {
	minT, ok := r.minHourlyBucket(subsiteID)
	if !ok {
		return "", false
	}
	utcDate := minT.UTC().Format("2006-01-02")
	localDate := minT.In(loc).Format("2006-01-02")
	if utcDate < localDate {
		return utcDate, true
	}
	return localDate, true
}

func (r *tzHourlyBucketRepoStub) QueryUsageDailyByTimezone(
	_ context.Context,
	subsiteID int64,
	startLocalDay, endLocalDay time.Time,
	tzName string,
	loc *time.Location,
) ([]SubsiteUsageDaily, error) {
	_, resolvedLoc := ResolveSubsiteOverviewTimezone(tzName)
	if loc != nil {
		resolvedLoc = loc
	}
	startDay := time.Date(startLocalDay.Year(), startLocalDay.Month(), startLocalDay.Day(), 0, 0, 0, 0, resolvedLoc)
	endDay := time.Date(endLocalDay.Year(), endLocalDay.Month(), endLocalDay.Day(), 0, 0, 0, 0, resolvedLoc)
	rangeStartUTC := startDay.UTC()
	rangeEndUTC := endDay.AddDate(0, 0, 1).UTC()
	startDateStr := startDay.Format("2006-01-02")
	endDateStr := endDay.Format("2006-01-02")

	cutoffStr, hasCutoff := r.cutoffDate(subsiteID, resolvedLoc)
	byDate := map[string]*SubsiteUsageDaily{}
	hasHourlyDate := map[string]bool{}

	for _, h := range r.hourly {
		if h.SubsiteID != subsiteID {
			continue
		}
		if h.BucketTime.Before(rangeStartUTC) || !h.BucketTime.Before(rangeEndUTC) {
			continue
		}
		dayStr := h.BucketTime.In(resolvedLoc).Format("2006-01-02")
		hasHourlyDate[dayStr] = true
		row := byDate[dayStr]
		if row == nil {
			parsed, _ := time.Parse("2006-01-02", dayStr)
			row = &SubsiteUsageDaily{SubsiteID: subsiteID, BucketDate: parsed}
			byDate[dayStr] = row
		}
		row.Requests += h.Requests
		row.Tokens += h.Tokens
		row.BilledAmount += h.BilledAmount
		row.PlatformCost += h.PlatformCost
		row.SpreadAmount += h.SpreadAmount
		row.RechargeAmount += h.RechargeAmount
	}

	for _, d := range r.daily {
		if d.SubsiteID != subsiteID {
			continue
		}
		dayStr := d.BucketDate.UTC().Format("2006-01-02")
		if dayStr < startDateStr || dayStr > endDateStr {
			continue
		}
		if hasHourlyDate[dayStr] {
			byDate[dayStr].NewUsers += d.NewUsers
			continue
		}
		if !hasCutoff || dayStr < cutoffStr {
			parsed, _ := time.Parse("2006-01-02", dayStr)
			cp := d
			cp.BucketDate = parsed
			byDate[dayStr] = &cp
		} else if d.NewUsers > 0 {
			parsed, _ := time.Parse("2006-01-02", dayStr)
			byDate[dayStr] = &SubsiteUsageDaily{
				SubsiteID:  subsiteID,
				BucketDate: parsed,
				NewUsers:   d.NewUsers,
			}
		}
	}

	keys := make([]string, 0, len(byDate))
	for k := range byDate {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]SubsiteUsageDaily, 0, len(keys))
	for _, k := range keys {
		out = append(out, *byDate[k])
	}
	return out, nil
}

func (r *tzHourlyBucketRepoStub) GetDashboardSummaryByTimezone(
	_ context.Context,
	subsiteID int64,
	now time.Time,
	tzName string,
	loc *time.Location,
) (*SubsiteDashboardSummary, error) {
	_, resolvedLoc := ResolveSubsiteOverviewTimezone(tzName)
	if loc != nil {
		resolvedLoc = loc
	}
	nowLocal := now.In(resolvedLoc)
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, resolvedLoc)
	tomorrowStart := todayStart.AddDate(0, 0, 1)
	summary := &SubsiteDashboardSummary{SubsiteID: subsiteID}
	for _, h := range r.hourly {
		if h.SubsiteID != subsiteID {
			continue
		}
		if !h.BucketTime.Before(todayStart.UTC()) && h.BucketTime.Before(tomorrowStart.UTC()) {
			summary.TodayRequests += h.Requests
			summary.TodayTokens += h.Tokens
			summary.TodayBilled += h.BilledAmount
			summary.TodaySpread += h.SpreadAmount
			summary.TodayRecharge += h.RechargeAmount
		}
	}
	return summary, nil
}

func TestSubsiteUsageDailyByTimezone_BeijingMidnightBoundary(t *testing.T) {
	// Event occurs at 2026-12-22 16:30 UTC == 2026-12-23 00:30 Asia/Shanghai.
	// UpsertUsageHourlyDelta truncates to 2026-12-22 16:00 UTC.
	// UpsertUsageDailyDelta writes UTC shadow row on 2026-12-22.
	// Plus an older pre-hourly legacy row on 2026-12-10 and new_users on 2026-12-23.
	eventTime := time.Date(2026, 12, 22, 16, 30, 0, 0, time.UTC)
	repo := &tzHourlyBucketRepoStub{
		hourly: []SubsiteUsageHourly{
			{
				SubsiteID:      7,
				BucketTime:     eventTime.Truncate(time.Hour),
				Requests:       4,
				Tokens:         1200,
				BilledAmount:   6.0,
				SpreadAmount:   1.5,
				RechargeAmount: 20.0,
			},
		},
		daily: []SubsiteUsageDaily{
			{
				SubsiteID:    7,
				BucketDate:   time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
				Requests:     9,
				BilledAmount: 18.0,
				SpreadAmount: 3.0,
				NewUsers:     1,
			},
			{
				// UTC shadow row written by UpsertUsageDailyDelta for the 16:30 UTC event
				SubsiteID:      7,
				BucketDate:     time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC),
				Requests:       4,
				Tokens:         1200,
				BilledAmount:   6.0,
				SpreadAmount:   1.5,
				RechargeAmount: 20.0,
			},
			{
				SubsiteID:  7,
				BucketDate: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC),
				NewUsers:   2,
			},
		},
	}

	ctx := context.Background()

	// Asia/Shanghai: 2026-12-22 16:30 UTC lands on 2026-12-23 (NOT 2026-12-22), no double-count!
	shTZ, shLoc := ResolveSubsiteOverviewTimezone("Asia/Shanghai")
	shEnd := time.Date(2026, 12, 23, 0, 0, 0, 0, shLoc)
	shStart := shEnd.AddDate(0, 0, -29)
	shTrend, err := repo.QueryUsageDailyByTimezone(ctx, 7, shStart, shEnd, shTZ, shLoc)
	require.NoError(t, err)
	require.Len(t, shTrend, 2, "UTC shadow row 2026-12-22 must not be double-counted")
	require.Equal(t, "2026-12-10", shTrend[0].BucketDate.UTC().Format("2006-01-02"))
	require.Equal(t, int64(9), shTrend[0].Requests)
	require.Equal(t, "2026-12-23", shTrend[1].BucketDate.UTC().Format("2006-01-02"))
	require.Equal(t, int64(4), shTrend[1].Requests)
	require.InDelta(t, 1.5, shTrend[1].SpreadAmount, 1e-9)
	require.Equal(t, int64(2), shTrend[1].NewUsers)

	shSummary, err := repo.GetDashboardSummaryByTimezone(ctx, 7, eventTime, shTZ, shLoc)
	require.NoError(t, err)
	require.Equal(t, int64(4), shSummary.TodayRequests)
	require.InDelta(t, 1.5, shSummary.TodaySpread, 1e-9)

	// UTC: the exact same 2026-12-22 16:30 UTC event lands on 2026-12-22!
	utcTZ, utcLoc := ResolveSubsiteOverviewTimezone("UTC")
	utcEnd := time.Date(2026, 12, 23, 0, 0, 0, 0, utcLoc)
	utcStart := utcEnd.AddDate(0, 0, -29)
	utcTrend, err := repo.QueryUsageDailyByTimezone(ctx, 7, utcStart, utcEnd, utcTZ, utcLoc)
	require.NoError(t, err)
	require.Len(t, utcTrend, 3)
	require.Equal(t, "2026-12-10", utcTrend[0].BucketDate.UTC().Format("2006-01-02"))
	require.Equal(t, "2026-12-22", utcTrend[1].BucketDate.UTC().Format("2006-01-02"))
	require.Equal(t, int64(4), utcTrend[1].Requests)
	require.InDelta(t, 1.5, utcTrend[1].SpreadAmount, 1e-9)
	require.Equal(t, "2026-12-23", utcTrend[2].BucketDate.UTC().Format("2006-01-02"))
	require.Equal(t, int64(0), utcTrend[2].Requests)
	require.Equal(t, int64(2), utcTrend[2].NewUsers)

	utcSummary, err := repo.GetDashboardSummaryByTimezone(ctx, 7, eventTime, utcTZ, utcLoc)
	require.NoError(t, err)
	require.Equal(t, int64(4), utcSummary.TodayRequests)
	require.InDelta(t, 1.5, utcSummary.TodaySpread, 1e-9)
}

func TestNormalizeCCSPreferredModel(t *testing.T) {
	got, err := NormalizeCCSPreferredModel("  claude-sonnet-5-5  ")
	require.NoError(t, err)
	require.Equal(t, "claude-sonnet-5-5", got)

	got, err = NormalizeCCSPreferredModel("   ")
	require.NoError(t, err)
	require.Equal(t, "", got)

	got, err = NormalizeCCSPreferredModel(strings.Repeat("m", 128))
	require.NoError(t, err)
	require.Len(t, got, 128)

	_, err = NormalizeCCSPreferredModel(strings.Repeat("m", 129))
	require.Error(t, err)

	for _, bad := range []string{"claude\nsonnet", "claude\rsonnet", "claude\tsonnet", "claude\x00sonnet"} {
		_, err = NormalizeCCSPreferredModel(bad)
		require.Error(t, err, "must reject control chars in %q", bad)
	}
}

type ccsPreferredModelSubsiteRepoStub struct {
	SubsiteRepository
	subsite      *Subsite
	groupConfigs []SubsiteGroupConfig
	distGroups   []SubsiteDistributableGroup
}

func (r *ccsPreferredModelSubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if r.subsite != nil && r.subsite.ID == id {
		cp := *r.subsite
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *ccsPreferredModelSubsiteRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return append([]SubsiteGroupConfig(nil), r.groupConfigs...), nil
}

func (r *ccsPreferredModelSubsiteRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *ccsPreferredModelSubsiteRepoStub) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func TestSubsiteCCSPreferredModelOverlayResolution(t *testing.T) {
	subID := int64(88)
	repo := &ccsPreferredModelSubsiteRepoStub{
		subsite: &Subsite{
			ID:          subID,
			OwnerUserID: 500,
			Status:      SubsiteStatusActive,
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 101, Name: "Claude Dist", Platform: PlatformAnthropic, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 102, Name: "OpenAI Dist", Platform: PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: []SubsiteGroupConfig{
			{SubsiteID: subID, GroupID: 101, Enabled: true, RateMultiplier: 1.2, CCSPreferredModel: "claude-opus-5-5"},
			{SubsiteID: subID, GroupID: 102, Enabled: true, RateMultiplier: 1.2, CCSPreferredModel: ""},
		},
	}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	ctx := context.Background()
	user := &User{ID: 901, SubsiteID: &subID}
	tenant := &SubsiteTenant{ID: subID, Status: SubsiteStatusActive}

	// 1. Distributed group: subsite_group_configs.ccs_preferred_model overrides groups.ccs_preferred_model
	distOverride := Group{ID: 101, Name: "Claude Dist", Platform: PlatformAnthropic, RateMultiplier: 1.0, CCSPreferredModel: "claude-sonnet-5-5", SubsiteDistributable: true}
	overlaidUser := svc.OverlaySubsiteGroupForUser(ctx, user, distOverride)
	require.Equal(t, "claude-opus-5-5", overlaidUser.CCSPreferredModel)
	overlaidTenant, allowed := svc.OverlaySubsiteGroupForTenant(ctx, tenant, distOverride)
	require.True(t, allowed)
	require.Equal(t, "claude-opus-5-5", overlaidTenant.CCSPreferredModel)
	proj := svc.ProjectSubsiteGroupForUser(ctx, user.ID, &subID, 101, "Claude Dist", "", 1.0)
	require.Equal(t, "claude-opus-5-5", proj.CCSPreferredModel)

	// 2. Distributed group: empty subsite config falls back to groups.ccs_preferred_model
	distFallback := Group{ID: 102, Name: "OpenAI Dist", Platform: PlatformOpenAI, RateMultiplier: 1.0, CCSPreferredModel: "gpt-6.2-sol", SubsiteDistributable: true}
	overlaidFallback := svc.OverlaySubsiteGroupForUser(ctx, user, distFallback)
	require.Equal(t, "gpt-6.2-sol", overlaidFallback.CCSPreferredModel)
	overlaidTenantFallback, allowedFallback := svc.OverlaySubsiteGroupForTenant(ctx, tenant, distFallback)
	require.True(t, allowedFallback)
	require.Equal(t, "gpt-6.2-sol", overlaidTenantFallback.CCSPreferredModel)
	projFallback := svc.ProjectSubsiteGroupForUser(ctx, user.ID, &subID, 102, "OpenAI Dist", "", 1.0)
	require.Equal(t, "", projFallback.CCSPreferredModel)

	// 3. Self-operated group: keeps groups.ccs_preferred_model directly
	selfOp := Group{ID: 201, Name: "Self Claude", Platform: PlatformAnthropic, RateMultiplier: 1.5, SubsiteID: &subID, CCSPreferredModel: "claude-haiku-4-5"}
	overlaidSelf := svc.OverlaySubsiteGroupForUser(ctx, user, selfOp)
	require.Equal(t, "claude-haiku-4-5", overlaidSelf.CCSPreferredModel)
	overlaidSelfTenant, allowedSelf := svc.OverlaySubsiteGroupForTenant(ctx, tenant, selfOp)
	require.True(t, allowedSelf)
	require.Equal(t, "claude-haiku-4-5", overlaidSelfTenant.CCSPreferredModel)
}
