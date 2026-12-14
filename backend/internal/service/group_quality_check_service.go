package service

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"golang.org/x/sync/singleflight"
)

const (
	defaultGroupQualityCheckIntervalMinutes = 15
	// groupQualityStatusWindow is the recent-results window used to compute a
	// group's degradation status. Degraded probes older than this stop counting.
	groupQualityStatusWindow = 1 * time.Hour
	// groupQualitySuspectRatio is the degraded ratio at or above which a group
	// is reported as "suspect" (疑似降智) to users and admins.
	groupQualitySuspectRatio = 0.5
	// defaultGroupQualityStatusesCacheTTL bounds process-local caching of
	// ListGroupStatuses so hot model-plaza reads do not repeatedly hit PG.
	defaultGroupQualityStatusesCacheTTL    = 30 * time.Second
	defaultGroupQualityStatusesLoadTimeout = 15 * time.Second
)

// GroupQualityStatus is the aggregated degradation state of one group.
type GroupQualityStatus struct {
	GroupID          int64      `json:"group_id"`
	Enabled          bool       `json:"enabled"`
	Status           string     `json:"status"` // unknown | healthy | suspect
	CheckedAccounts  int        `json:"checked_accounts"`
	DegradedAccounts int        `json:"degraded_accounts"`
	LastRunAt        *time.Time `json:"last_run_at"`
}

// GroupQualityBucket is one time bucket of a group's degradation series.
type GroupQualityBucket struct {
	BucketStart time.Time `json:"bucket_start"`
	Checked     int       `json:"checked"`
	Degraded    int       `json:"degraded"`
}

// GroupQualitySeries is a group's degradation history aligned to the caller's
// selected channel-monitor range.
type GroupQualitySeries struct {
	GroupID       int64                `json:"group_id"`
	BucketSeconds int64                `json:"bucket_seconds"`
	Buckets       []GroupQualityBucket `json:"buckets"`
}

// GroupQualityCheckService manages per-group degradation (降智) detection config
// and exposes aggregated status. Probes are produced by the per-account
// scheduled test plans; this service only toggles visibility and aggregates.
type GroupQualityCheckService struct {
	repo        GroupQualityCheckRepository
	accountRepo AccountRepository

	statusCacheMu        sync.RWMutex
	statusCache          map[int64]*GroupQualityStatus
	statusCacheExpiresAt time.Time
	statusCacheTTL       time.Duration
	statusCacheVersion   atomic.Uint64
	statusCacheSF        singleflight.Group
	now                  func() time.Time
}

// NewGroupQualityCheckService creates the service.
func NewGroupQualityCheckService(repo GroupQualityCheckRepository, accountRepo AccountRepository) *GroupQualityCheckService {
	return &GroupQualityCheckService{
		repo:           repo,
		accountRepo:    accountRepo,
		statusCacheTTL: defaultGroupQualityStatusesCacheTTL,
	}
}

func (s *GroupQualityCheckService) clock() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *GroupQualityCheckService) effectiveStatusCacheTTL() time.Duration {
	if s == nil || s.statusCacheTTL < 0 {
		return 0
	}
	if s.statusCacheTTL == 0 {
		return defaultGroupQualityStatusesCacheTTL
	}
	return s.statusCacheTTL
}

// StatusesCacheVersion returns a monotonically increasing version bumped whenever
// group quality-check settings are mutated via SetGroupEnabled or explicit invalidation.
func (s *GroupQualityCheckService) StatusesCacheVersion() uint64 {
	if s == nil {
		return 0
	}
	return s.statusCacheVersion.Load()
}

// InvalidateStatusesCache clears the cached group quality statuses and bumps the version
// so any in-flight singleflight load cannot repopulate stale data.
func (s *GroupQualityCheckService) InvalidateStatusesCache() {
	if s == nil {
		return
	}
	s.statusCacheMu.Lock()
	s.statusCacheVersion.Add(1)
	s.statusCache = nil
	s.statusCacheExpiresAt = time.Time{}
	s.statusCacheMu.Unlock()
}

// SetGroupEnabled enables/disables degradation detection for a group.
// Disabling also clears quality-check pauses on the group's accounts so they
// are not left permanently unschedulable with no checker to recover them.
func (s *GroupQualityCheckService) SetGroupEnabled(ctx context.Context, groupID int64, enabled bool) (*GroupQualityCheckSettings, error) {
	return s.setGroupEnabledWithScope(ctx, nil, groupID, enabled)
}

// SetSubsiteGroupEnabled enables/disables degradation detection for a
// subsite-owned self-operated group. When disabling, quality pauses are cleared
// ONLY on accounts owned by subsiteID (never main-site or cross-tenant accounts).
func (s *GroupQualityCheckService) SetSubsiteGroupEnabled(ctx context.Context, subsiteID, groupID int64, enabled bool) (*GroupQualityCheckSettings, error) {
	subID := subsiteID
	return s.setGroupEnabledWithScope(ctx, &subID, groupID, enabled)
}

func (s *GroupQualityCheckService) setGroupEnabledWithScope(ctx context.Context, subsiteID *int64, groupID int64, enabled bool) (*GroupQualityCheckSettings, error) {
	settings, err := s.repo.UpsertSettings(ctx, &GroupQualityCheckSettings{
		GroupID:         groupID,
		Enabled:         enabled,
		IntervalMinutes: defaultGroupQualityCheckIntervalMinutes,
	})
	if err != nil {
		return nil, err
	}

	if !enabled {
		s.clearGroupQualityPausesForSubsite(ctx, groupID, subsiteID)
	}
	s.InvalidateStatusesCache()
	return settings, nil
}

func (s *GroupQualityCheckService) clearGroupQualityPausesForSubsite(ctx context.Context, groupID int64, subsiteID *int64) {
	if s.accountRepo == nil {
		return
	}
	accounts, err := s.accountRepo.ListByGroup(ctx, groupID)
	if err != nil {
		logger.LegacyPrintf("service.group_quality_check", "[GroupQualityCheck] group=%d pause cleanup list failed: %v", groupID, err)
		return
	}
	cleared := 0
	releaser, hasReleaser := s.accountRepo.(ScheduledChanshuiPauseReleaser)
	for _, account := range accounts {
		if subsiteID != nil && (account.SubsiteID == nil || *account.SubsiteID != *subsiteID) {
			continue
		}
		accountCleared := false
		hasQualityPause := HasChanshuiQualityPause(&account)
		if strings.HasPrefix(account.TempUnschedulableReason, scheduledQualityReasonPrefix) {
			if err := s.accountRepo.ClearTempUnschedulable(ctx, account.ID); err == nil {
				accountCleared = true
				// The legacy quality pause also flipped the persistent schedulable
				// switch; hand the account back to the scheduler unless current
				// quality-pause ownership cleanup below will recompute it safely.
				if !account.Schedulable && (!hasQualityPause || !hasReleaser) {
					if err := s.accountRepo.SetSchedulable(ctx, account.ID, true); err != nil {
						logger.LegacyPrintf("service.group_quality_check", "[GroupQualityCheck] group=%d account=%d re-enable failed: %v", groupID, account.ID, err)
					}
				}
			}
		}
		if hasQualityPause && hasReleaser {
			changed, err := releaser.ClearChanshuiQualityPausesForAccount(ctx, account.ID, subsiteID)
			if err != nil {
				logger.LegacyPrintf("service.group_quality_check", "[GroupQualityCheck] group=%d account=%d quality pause clear failed: %v", groupID, account.ID, err)
			} else if changed {
				accountCleared = true
			}
		}
		if accountCleared {
			cleared++
		}
	}
	if cleared > 0 {
		logger.LegacyPrintf("service.group_quality_check", "[GroupQualityCheck] group=%d disabled: cleared quality pauses on %d accounts", groupID, cleared)
	}
}

// groupQualityBatchResultsReader is an optional batch extension implemented by
// the PostgreSQL repository so ListGroupStatuses resolves all enabled groups in
// one query instead of issuing 1 + 2N round trips.
type groupQualityBatchResultsReader interface {
	ListRecentResultsByGroupIDs(ctx context.Context, groupIDs []int64, since time.Time, perGroupLimit int) (map[int64][]*GroupQualityCheckResult, error)
}

func computeGroupQualityStatus(settings *GroupQualityCheckSettings, results []*GroupQualityCheckResult) *GroupQualityStatus {
	status := &GroupQualityStatus{
		GroupID:   settings.GroupID,
		Enabled:   settings.Enabled,
		Status:    "unknown",
		LastRunAt: settings.LastRunAt,
	}
	if !settings.Enabled || len(results) == 0 {
		return status
	}

	newest := results[0].CreatedAt
	for _, result := range results {
		if result.Status == "success" || result.Status == "degraded" || result.Status == "audit_pass" || result.Status == "audit_fail" {
			status.CheckedAccounts++
		}
		if result.Status == "degraded" || result.Status == "audit_fail" {
			status.DegradedAccounts++
		}
		if result.CreatedAt.After(newest) {
			newest = result.CreatedAt
		}
	}
	status.LastRunAt = &newest
	if status.CheckedAccounts == 0 {
		return status
	}

	if status.DegradedAccounts == 0 {
		status.Status = "healthy"
	} else if float64(status.DegradedAccounts)/float64(status.CheckedAccounts) >= groupQualitySuspectRatio {
		status.Status = "suspect"
	} else {
		status.Status = "healthy"
	}
	return status
}

// GetGroupStatus returns the aggregated degradation status for one group.
// Groups that never enabled detection report Enabled=false/Status=unknown.
func (s *GroupQualityCheckService) GetGroupStatus(ctx context.Context, groupID int64) (*GroupQualityStatus, error) {
	settings, err := s.repo.GetSettings(ctx, groupID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrGroupQualitySettingsNotFound) {
			// No row: detection was never enabled for this group.
			return &GroupQualityStatus{GroupID: groupID, Enabled: false, Status: "unknown"}, nil
		}
		return nil, err
	}
	if settings == nil {
		return &GroupQualityStatus{GroupID: groupID, Enabled: false, Status: "unknown"}, nil
	}
	if !settings.Enabled {
		return computeGroupQualityStatus(settings, nil), nil
	}

	results, err := s.repo.ListRecentResults(ctx, groupID, time.Now().Add(-groupQualityStatusWindow), 200)
	if err != nil {
		return nil, err
	}
	return computeGroupQualityStatus(settings, results), nil
}

// ListRecentResults returns the most recent probe results for a group.
func (s *GroupQualityCheckService) ListRecentResults(ctx context.Context, groupID int64, limit int) ([]*GroupQualityCheckResult, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.repo.ListRecentResults(ctx, groupID, time.Now().Add(-24*time.Hour), limit)
}

// ListGroupEvents returns one group's verdict-bearing probe history for the
// user-facing channel page. Only success/degraded runs are exposed; groups
// without detection enabled report an empty history.
func (s *GroupQualityCheckService) ListGroupEvents(ctx context.Context, groupID int64, limit int) ([]*GroupQualityEvent, error) {
	settings, err := s.repo.GetSettings(ctx, groupID)
	if err != nil || settings == nil || !settings.Enabled {
		return []*GroupQualityEvent{}, nil
	}
	return s.repo.ListGroupEvents(ctx, groupID, limit)
}

// GetGroupEventArtwork returns one probe's stored artwork, scoped to its group
// and to verdict-bearing runs only.
func (s *GroupQualityCheckService) GetGroupEventArtwork(ctx context.Context, groupID, resultID int64) (string, error) {
	settings, err := s.repo.GetSettings(ctx, groupID)
	if err != nil || settings == nil || !settings.Enabled {
		return "", ErrGroupQualityEventNotFound
	}
	return s.repo.GetGroupEventArtwork(ctx, groupID, resultID)
}

// ListGroupStatuses returns statuses for all groups that have a settings row.
// Backed by a 30s process-local TTL cache with singleflight deduplication;
// SetGroupEnabled invalidates the cache immediately. Returns a defensive copy.
func (s *GroupQualityCheckService) ListGroupStatuses(ctx context.Context) (map[int64]*GroupQualityStatus, error) {
	snapshot, err := s.ListGroupStatusesReadOnly(ctx)
	if err != nil {
		return nil, err
	}
	return cloneGroupQualityStatuses(snapshot), nil
}

// ListGroupStatusesReadOnly returns the cached read-only group quality status map
// without cloning. Callers MUST NOT mutate the returned map or its entries.
func (s *GroupQualityCheckService) ListGroupStatusesReadOnly(ctx context.Context) (map[int64]*GroupQualityStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ttl := s.effectiveStatusCacheTTL()
	if ttl <= 0 {
		return s.listGroupStatusesUncached(ctx)
	}
	if cached, ok := s.getCachedGroupStatuses(s.clock()); ok {
		return cached, nil
	}

	flightVersion := s.statusCacheVersion.Load()
	flightKey := "list_group_statuses:" + strconv.FormatUint(flightVersion, 10)
	ch := s.statusCacheSF.DoChan(flightKey, func() (any, error) {
		if cached, ok := s.getCachedGroupStatuses(s.clock()); ok {
			return cached, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultGroupQualityStatusesLoadTimeout)
		defer cancel()
		loaded, err := s.listGroupStatusesUncached(loadCtx)
		if err != nil {
			return nil, err
		}
		s.setCachedGroupStatusesIfVersion(loaded, s.clock(), ttl, flightVersion)
		return loaded, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		statuses, ok := res.Val.(map[int64]*GroupQualityStatus)
		if !ok {
			return map[int64]*GroupQualityStatus{}, nil
		}
		return statuses, nil
	}
}

func (s *GroupQualityCheckService) getCachedGroupStatuses(now time.Time) (map[int64]*GroupQualityStatus, bool) {
	s.statusCacheMu.RLock()
	defer s.statusCacheMu.RUnlock()
	if s.statusCache == nil || !now.Before(s.statusCacheExpiresAt) {
		return nil, false
	}
	return s.statusCache, true
}

func (s *GroupQualityCheckService) setCachedGroupStatusesIfVersion(
	statuses map[int64]*GroupQualityStatus,
	now time.Time,
	ttl time.Duration,
	version uint64,
) {
	if ttl <= 0 {
		return
	}
	s.statusCacheMu.Lock()
	defer s.statusCacheMu.Unlock()
	if s.statusCacheVersion.Load() != version {
		return
	}
	s.statusCache = statuses
	s.statusCacheExpiresAt = now.Add(ttl)
}

func cloneGroupQualityStatuses(in map[int64]*GroupQualityStatus) map[int64]*GroupQualityStatus {
	if in == nil {
		return nil
	}
	out := make(map[int64]*GroupQualityStatus, len(in))
	for id, st := range in {
		if st == nil {
			out[id] = nil
			continue
		}
		cp := *st
		if st.LastRunAt != nil {
			t := *st.LastRunAt
			cp.LastRunAt = &t
		}
		out[id] = &cp
	}
	return out
}

func (s *GroupQualityCheckService) listGroupStatusesUncached(ctx context.Context) (map[int64]*GroupQualityStatus, error) {
	settings, err := s.repo.ListAllSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*GroupQualityStatus, len(settings))
	enabledSettings := make([]*GroupQualityCheckSettings, 0, len(settings))
	enabledGroupIDs := make([]int64, 0, len(settings))
	for _, setting := range settings {
		if setting == nil {
			continue
		}
		if !setting.Enabled {
			out[setting.GroupID] = computeGroupQualityStatus(setting, nil)
			continue
		}
		enabledSettings = append(enabledSettings, setting)
		enabledGroupIDs = append(enabledGroupIDs, setting.GroupID)
	}
	if len(enabledGroupIDs) == 0 {
		return out, nil
	}

	since := s.clock().Add(-groupQualityStatusWindow)
	if batchRepo, ok := s.repo.(groupQualityBatchResultsReader); ok {
		byGroup, err := batchRepo.ListRecentResultsByGroupIDs(ctx, enabledGroupIDs, since, 200)
		if err != nil {
			return nil, err
		}
		for _, setting := range enabledSettings {
			out[setting.GroupID] = computeGroupQualityStatus(setting, byGroup[setting.GroupID])
		}
		return out, nil
	}

	for _, setting := range enabledSettings {
		results, err := s.repo.ListRecentResults(ctx, setting.GroupID, since, 200)
		if err != nil {
			return nil, err
		}
		out[setting.GroupID] = computeGroupQualityStatus(setting, results)
	}
	return out, nil
}

// EnabledGroupIDs returns the group ids that currently have detection enabled.
func (s *GroupQualityCheckService) EnabledGroupIDs(ctx context.Context) ([]int64, error) {
	settings, err := s.repo.ListAllSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(settings))
	for _, setting := range settings {
		if setting.Enabled {
			out = append(out, setting.GroupID)
		}
	}
	return out, nil
}

// ListGroupSeries returns each requested group's degradation buckets over the
// given window, bucketed by bucketSeconds. Only groups with detection enabled
// are returned; callers restrict groupIDs to what the viewer may see.
func (s *GroupQualityCheckService) ListGroupSeries(
	ctx context.Context,
	groupIDs []int64,
	since time.Time,
	bucketSeconds int64,
) (map[int64]*GroupQualitySeries, error) {
	if len(groupIDs) == 0 || bucketSeconds <= 0 {
		return map[int64]*GroupQualitySeries{}, nil
	}
	enabled, err := s.EnabledGroupIDs(ctx)
	if err != nil {
		return nil, err
	}
	if len(enabled) == 0 {
		return map[int64]*GroupQualitySeries{}, nil
	}
	wanted := make([]int64, 0, len(enabled))
	enabledSet := make(map[int64]struct{}, len(enabled))
	for _, id := range enabled {
		enabledSet[id] = struct{}{}
	}
	for _, id := range groupIDs {
		if _, ok := enabledSet[id]; ok {
			wanted = append(wanted, id)
		}
	}
	if len(wanted) == 0 {
		return map[int64]*GroupQualitySeries{}, nil
	}
	return s.listGroupSeriesForWanted(ctx, wanted, since, bucketSeconds)
}

// ListAllEnabledGroupSeries returns degradation buckets for every group with
// detection enabled so callers can query quality series in parallel with
// matrix aggregation before matrix rows are materialized.
func (s *GroupQualityCheckService) ListAllEnabledGroupSeries(
	ctx context.Context,
	since time.Time,
	bucketSeconds int64,
) (map[int64]*GroupQualitySeries, error) {
	if s == nil || bucketSeconds <= 0 {
		return map[int64]*GroupQualitySeries{}, nil
	}
	enabled, err := s.EnabledGroupIDs(ctx)
	if err != nil {
		return nil, err
	}
	if len(enabled) == 0 {
		return map[int64]*GroupQualitySeries{}, nil
	}
	return s.listGroupSeriesForWanted(ctx, enabled, since, bucketSeconds)
}

func (s *GroupQualityCheckService) listGroupSeriesForWanted(
	ctx context.Context,
	wanted []int64,
	since time.Time,
	bucketSeconds int64,
) (map[int64]*GroupQualitySeries, error) {
	buckets, err := s.repo.ListGroupBuckets(ctx, wanted, since, bucketSeconds)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*GroupQualitySeries, len(wanted))
	for _, id := range wanted {
		out[id] = &GroupQualitySeries{GroupID: id, BucketSeconds: bucketSeconds, Buckets: []GroupQualityBucket{}}
	}
	for _, bucket := range buckets {
		series, ok := out[bucket.GroupID]
		if !ok {
			continue
		}
		series.Buckets = append(series.Buckets, GroupQualityBucket{
			BucketStart: bucket.BucketStart,
			Checked:     bucket.Checked,
			Degraded:    bucket.Degraded,
		})
	}
	return out, nil
}
