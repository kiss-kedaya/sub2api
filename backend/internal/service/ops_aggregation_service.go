package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	opsAggMinuteJobName = "ops_preaggregation_minute"
	opsAggHourlyJobName = "ops_preaggregation_hourly"
	opsAggDailyJobName  = "ops_preaggregation_daily"

	opsAggMinuteInterval = 30 * time.Second
	opsAggHourlyInterval = 10 * time.Minute
	opsAggDailyInterval  = 1 * time.Hour

	// Keep in sync with ops retention target (vNext default 30d).
	opsAggBackfillWindow       = 1 * time.Hour
	opsAggMinuteBackfillWindow = 12 * time.Hour

	// Recompute overlap to absorb late-arriving rows near boundaries.
	opsAggMinuteOverlap = 3 * time.Minute
	opsAggHourlyOverlap = 2 * time.Hour
	opsAggDailyOverlap  = 48 * time.Hour

	opsAggMinuteChunk = 15 * time.Minute
	opsAggHourlyChunk = 24 * time.Hour
	opsAggDailyChunk  = 7 * 24 * time.Hour

	// Bounded per-tick budget for interior gap self-healing in ops_traffic_metrics_1m.
	// Keeps each 30s minute-aggregation tick predictable while healing holes that
	// would otherwise force GetBillingAnomalySnapshot onto raw usage_logs scans.
	opsAggMinuteGapMaxRanges      = 8
	opsAggMinuteGapBackfillBudget = 60 * time.Minute

	// Delay around boundaries (e.g. 10:00..10:05) to avoid aggregating buckets
	// that may still receive late inserts.
	opsAggMinuteSafeLag = 10 * time.Second
	opsAggSafeDelay     = 5 * time.Minute
	// Must exceed opsAggHourlyInterval (10m) so every ticker phase (:05..:09)
	// gets at least one late-arrival reconciliation pass before skipping.
	opsAggHourlyLateArrivalGrace = 15 * time.Minute

	opsAggMaxQueryTimeout = 5 * time.Second
	opsAggMinuteTimeout   = 60 * time.Second
	opsAggHourlyTimeout   = 5 * time.Minute
	opsAggDailyTimeout    = 2 * time.Minute

	opsAggMinuteLeaderLockKey = "ops:aggregation:minute:leader"
	opsAggHourlyLeaderLockKey = "ops:aggregation:hourly:leader"
	opsAggDailyLeaderLockKey  = "ops:aggregation:daily:leader"

	// Sticky leader lease TTLs must be >= 3x interval and exceed per-run timeout
	// so the active leader renews continuously without releasing between ticks.
	opsAggMinuteLeaderLockTTL = 2 * time.Minute
	opsAggHourlyLeaderLockTTL = 35 * time.Minute
	opsAggDailyLeaderLockTTL  = 3 * time.Hour
)

// OpsMinuteBucketRange represents a half-open [Start, End) minute-aligned gap
// in ops_traffic_metrics_1m.
type OpsMinuteBucketRange struct {
	Start time.Time
	End   time.Time
}

type opsMinuteGapFinder interface {
	FindMissingMinuteBucketRanges(ctx context.Context, start, end time.Time, maxRanges int) ([]OpsMinuteBucketRange, error)
}

// OpsAggregationService periodically backfills ops_metrics_hourly / ops_metrics_daily
// for stable long-window dashboard queries.
//
// It is safe to run in multi-replica deployments when Redis is available (leader lock).
type OpsAggregationService struct {
	opsRepo     OpsRepository
	settingRepo SettingRepository
	cfg         *config.Config

	db          *sql.DB
	redisClient *redis.Client
	instanceID  string

	stopCh    chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once
	wg        sync.WaitGroup

	ctxMu      sync.Mutex
	rootCtx    context.Context
	rootCancel context.CancelFunc

	leaseMu    sync.Mutex
	heldLeases map[string]struct{}

	minuteMu sync.Mutex
	hourlyMu sync.Mutex
	dailyMu  sync.Mutex

	nowFunc func() time.Time

	skipLogMu sync.Mutex
	skipLogAt time.Time
}

func NewOpsAggregationService(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsAggregationService {
	return &OpsAggregationService{
		opsRepo:     opsRepo,
		settingRepo: settingRepo,
		cfg:         cfg,
		db:          db,
		redisClient: redisClient,
		instanceID:  uuid.NewString(),
		stopCh:      make(chan struct{}),
		heldLeases:  make(map[string]struct{}),
	}
}

func (s *OpsAggregationService) Start() {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		s.ctxMu.Lock()
		if s.stopCh == nil {
			s.stopCh = make(chan struct{})
		}
		s.rootCtx, s.rootCancel = context.WithCancel(context.Background())
		s.ctxMu.Unlock()
		s.wg.Add(3)
		go s.minuteLoop()
		go s.hourlyLoop()
		go s.dailyLoop()
	})
}

func (s *OpsAggregationService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		s.ctxMu.Lock()
		cancel := s.rootCancel
		s.rootCancel = nil
		s.ctxMu.Unlock()
		if cancel != nil {
			cancel()
		}
		if s.stopCh != nil {
			close(s.stopCh)
		}
	})
	s.wg.Wait()
	s.releaseAllLeaderLeases()
}

func (s *OpsAggregationService) baseContext() context.Context {
	if s == nil {
		return context.Background()
	}
	s.ctxMu.Lock()
	ctx := s.rootCtx
	s.ctxMu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (s *OpsAggregationService) nowUTC() time.Time {
	if s != nil && s.nowFunc != nil {
		return s.nowFunc().UTC()
	}
	return time.Now().UTC()
}

func (s *OpsAggregationService) isStopped() bool {
	if s == nil || s.stopCh == nil {
		return false
	}
	select {
	case <-s.stopCh:
		return true
	default:
		return false
	}
}

func (s *OpsAggregationService) minuteLoop() {
	defer s.wg.Done()
	// First run immediately in the background so startup never stalls.
	s.aggregateMinute()

	ticker := time.NewTicker(opsAggMinuteInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.aggregateMinute()
		case <-s.stopCh:
			return
		}
	}
}

func (s *OpsAggregationService) aggregateMinute() {
	if s == nil || s.opsRepo == nil {
		return
	}
	if s.cfg != nil {
		if !s.cfg.Ops.Enabled || !s.cfg.Ops.Aggregation.Enabled {
			s.releaseLeaderLeaseKey(opsAggMinuteLeaderLockKey)
			return
		}
	}

	ctx, cancel := context.WithTimeout(s.baseContext(), opsAggMinuteTimeout)
	defer cancel()

	if !s.isMonitoringEnabled(ctx) {
		s.releaseLeaderLeaseKey(opsAggMinuteLeaderLockKey)
		return
	}

	// Sticky Redis leader lease (with PG session advisory lock fallback).
	// Strict mutual exclusion across both lock paths is enforced inside each
	// UpsertMinuteTrafficMetrics transaction via pg_advisory_xact_lock.
	release, ok := s.tryAcquireLeaderLock(ctx, opsAggMinuteLeaderLockKey, opsAggMinuteLeaderLockTTL, "[OpsAggregation][minute]")
	if !ok {
		return
	}
	if release != nil {
		defer release()
	}

	s.minuteMu.Lock()
	defer s.minuteMu.Unlock()

	startedAt := s.nowUTC()
	runAt := startedAt

	end := startedAt.Add(-opsAggMinuteSafeLag).Truncate(time.Minute)
	windowStart := end.Add(-opsAggMinuteBackfillWindow)
	start := windowStart

	{
		ctxMax, cancelMax := context.WithTimeout(ctx, opsAggMaxQueryTimeout)
		latest, ok, err := s.opsRepo.GetLatestMinuteBucketStart(ctxMax)
		cancelMax()
		if err != nil {
			logger.LegacyPrintf("service.ops_aggregation", "[OpsAggregation][minute] failed to read latest bucket: %v", err)
		} else if ok {
			candidate := latest.UTC().Truncate(time.Minute).Add(-opsAggMinuteOverlap)
			if candidate.After(start) {
				start = candidate
			}
		}
	}

	start = start.UTC().Truncate(time.Minute)
	if !start.Before(end) {
		return
	}

	var aggErr error
	completedEnd := start
	for cursor := start; cursor.Before(end); cursor = cursor.Add(opsAggMinuteChunk) {
		if s.isStopped() {
			break
		}
		if err := ctx.Err(); err != nil {
			aggErr = err
			break
		}
		chunkEnd := minTime(cursor.Add(opsAggMinuteChunk), end)
		if err := s.opsRepo.UpsertMinuteTrafficMetrics(ctx, cursor, chunkEnd); err != nil {
			aggErr = err
			logger.LegacyPrintf("service.ops_aggregation", "[OpsAggregation][minute] upsert failed (%s..%s): %v", cursor.Format(time.RFC3339), chunkEnd.Format(time.RFC3339), err)
			break
		}
		completedEnd = chunkEnd
	}

	var healedMinutes int64
	if aggErr == nil && windowStart.Before(start) {
		healedMinutes, aggErr = s.healMinuteGaps(ctx, windowStart, start)
	}

	finishedAt := s.nowUTC()
	durationMs := finishedAt.Sub(startedAt).Milliseconds()
	dur := durationMs

	if aggErr != nil {
		msg := truncateString(aggErr.Error(), 2048)
		errAt := finishedAt
		hbCtx, hbCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer hbCancel()
		_ = s.opsRepo.UpsertJobHeartbeat(hbCtx, &OpsUpsertJobHeartbeatInput{
			JobName:        opsAggMinuteJobName,
			LastRunAt:      &runAt,
			LastErrorAt:    &errAt,
			LastError:      &msg,
			LastDurationMs: &dur,
		})
		return
	}

	successAt := finishedAt
	hbCtx, hbCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer hbCancel()
	resultSummary := fmt.Sprintf("window=%s..%s", start.Format(time.RFC3339), completedEnd.Format(time.RFC3339))
	if healedMinutes > 0 {
		resultSummary = fmt.Sprintf("%s gap_healed_m=%d", resultSummary, healedMinutes)
	}
	result := truncateString(resultSummary, 2048)
	_ = s.opsRepo.UpsertJobHeartbeat(hbCtx, &OpsUpsertJobHeartbeatInput{
		JobName:        opsAggMinuteJobName,
		LastRunAt:      &runAt,
		LastSuccessAt:  &successAt,
		LastDurationMs: &dur,
		LastResult:     &result,
	})
}

// healMinuteGaps probes [windowStart, probeEnd) for interior gaps in
// ops_traffic_metrics_1m and backfills them newest-first within a bounded
// per-tick minute budget so invalidated/missed buckets self-heal without
// spiking database load.
func (s *OpsAggregationService) healMinuteGaps(ctx context.Context, windowStart, probeEnd time.Time) (int64, error) {
	gapFinder, ok := s.opsRepo.(opsMinuteGapFinder)
	if !ok || !windowStart.Before(probeEnd) || s.isStopped() {
		return 0, nil
	}
	ctxGap, cancelGap := context.WithTimeout(ctx, opsAggMaxQueryTimeout)
	gaps, err := gapFinder.FindMissingMinuteBucketRanges(ctxGap, windowStart, probeEnd, opsAggMinuteGapMaxRanges)
	cancelGap()
	if err != nil {
		logger.LegacyPrintf("service.ops_aggregation", "[OpsAggregation][minute] gap probe failed: %v", err)
		return 0, nil
	}
	if len(gaps) == 0 {
		return 0, nil
	}

	remaining := opsAggMinuteGapBackfillBudget
	var healedMinutes int64
	for _, gap := range gaps {
		if remaining <= 0 || s.isStopped() {
			break
		}
		gapStart := gap.Start.UTC().Truncate(time.Minute)
		gapEnd := gap.End.UTC().Truncate(time.Minute)
		if gapStart.Before(windowStart) {
			gapStart = windowStart
		}
		if gapEnd.After(probeEnd) {
			gapEnd = probeEnd
		}
		if !gapStart.Before(gapEnd) {
			continue
		}
		// Backfill newest minutes of the gap first so recent billing/dashboard
		// windows recover rollup coverage on the first tick.
		for cursorEnd := gapEnd; cursorEnd.After(gapStart) && remaining > 0; {
			if s.isStopped() {
				break
			}
			if err := ctx.Err(); err != nil {
				return healedMinutes, err
			}
			step := opsAggMinuteChunk
			if remaining < step {
				step = remaining
			}
			chunkStart := cursorEnd.Add(-step)
			if chunkStart.Before(gapStart) {
				chunkStart = gapStart
			}
			if err := s.opsRepo.UpsertMinuteTrafficMetrics(ctx, chunkStart, cursorEnd); err != nil {
				logger.LegacyPrintf("service.ops_aggregation", "[OpsAggregation][minute] gap backfill failed (%s..%s): %v", chunkStart.Format(time.RFC3339), cursorEnd.Format(time.RFC3339), err)
				return healedMinutes, err
			}
			span := cursorEnd.Sub(chunkStart)
			remaining -= span
			healedMinutes += int64(span / time.Minute)
			cursorEnd = chunkStart
		}
	}
	return healedMinutes, nil
}

func (s *OpsAggregationService) hourlyLoop() {
	defer s.wg.Done()
	// First run immediately.
	s.aggregateHourly()

	ticker := time.NewTicker(opsAggHourlyInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.aggregateHourly()
		case <-s.stopCh:
			return
		}
	}
}

func (s *OpsAggregationService) dailyLoop() {
	defer s.wg.Done()
	// First run immediately.
	s.aggregateDaily()

	ticker := time.NewTicker(opsAggDailyInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.aggregateDaily()
		case <-s.stopCh:
			return
		}
	}
}

func (s *OpsAggregationService) aggregateHourly() {
	if s == nil || s.opsRepo == nil {
		return
	}
	if s.cfg != nil {
		if !s.cfg.Ops.Enabled || !s.cfg.Ops.Aggregation.Enabled {
			s.releaseLeaderLeaseKey(opsAggHourlyLeaderLockKey)
			return
		}
	}

	ctx, cancel := context.WithTimeout(s.baseContext(), opsAggHourlyTimeout)
	defer cancel()

	if !s.isMonitoringEnabled(ctx) {
		s.releaseLeaderLeaseKey(opsAggHourlyLeaderLockKey)
		return
	}

	release, ok := s.tryAcquireLeaderLock(ctx, opsAggHourlyLeaderLockKey, opsAggHourlyLeaderLockTTL, "[OpsAggregation][hourly]")
	if !ok {
		return
	}
	if release != nil {
		defer release()
	}

	s.hourlyMu.Lock()
	defer s.hourlyMu.Unlock()

	startedAt := s.nowUTC()
	runAt := startedAt

	// Aggregate stable full hours only.
	end := utcFloorToHour(startedAt.Add(-opsAggSafeDelay))
	start := end.Add(-opsAggBackfillWindow)

	// Resume from the latest bucket with overlap, skipping already-sealed hours
	// whose late-arrival grace window has elapsed.
	{
		ctxMax, cancelMax := context.WithTimeout(ctx, opsAggMaxQueryTimeout)
		latest, ok, err := s.opsRepo.GetLatestHourlyBucketStart(ctxMax)
		cancelMax()
		if err != nil {
			logger.LegacyPrintf("service.ops_aggregation", "[OpsAggregation][hourly] failed to read latest bucket: %v", err)
		} else if ok {
			latestHour := utcFloorToHour(latest)
			if !latestHour.Before(end.Add(-time.Hour)) && !startedAt.Before(end.Add(opsAggSafeDelay+opsAggHourlyLateArrivalGrace)) {
				// Record a lightweight success heartbeat so Ops infra health
				// scoring (>15m staleness threshold) and prior-error recovery
				// stay green while avoiding redundant hourly recomputation.
				finishedAt := s.nowUTC()
				dur := finishedAt.Sub(startedAt).Milliseconds()
				successAt := finishedAt
				result := truncateString(fmt.Sprintf("skipped=sealed_hour latest=%s end=%s", latestHour.Format(time.RFC3339), end.Format(time.RFC3339)), 2048)
				hbCtx, hbCancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = s.opsRepo.UpsertJobHeartbeat(hbCtx, &OpsUpsertJobHeartbeatInput{
					JobName:        opsAggHourlyJobName,
					LastRunAt:      &runAt,
					LastSuccessAt:  &successAt,
					LastDurationMs: &dur,
					LastResult:     &result,
				})
				hbCancel()
				return
			}
			candidate := latest.Add(-opsAggHourlyOverlap)
			if candidate.After(start) {
				start = candidate
			}
		}
	}

	start = utcFloorToHour(start)
	if !start.Before(end) {
		return
	}

	var aggErr error
	for cursor := start; cursor.Before(end); cursor = cursor.Add(opsAggHourlyChunk) {
		if s.isStopped() {
			break
		}
		if err := ctx.Err(); err != nil {
			aggErr = err
			break
		}
		chunkEnd := minTime(cursor.Add(opsAggHourlyChunk), end)
		if err := s.opsRepo.UpsertHourlyMetrics(ctx, cursor, chunkEnd); err != nil {
			aggErr = err
			logger.LegacyPrintf("service.ops_aggregation", "[OpsAggregation][hourly] upsert failed (%s..%s): %v", cursor.Format(time.RFC3339), chunkEnd.Format(time.RFC3339), err)
			break
		}
	}

	finishedAt := s.nowUTC()
	durationMs := finishedAt.Sub(startedAt).Milliseconds()
	dur := durationMs

	if aggErr != nil {
		msg := truncateString(aggErr.Error(), 2048)
		errAt := finishedAt
		hbCtx, hbCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer hbCancel()
		_ = s.opsRepo.UpsertJobHeartbeat(hbCtx, &OpsUpsertJobHeartbeatInput{
			JobName:        opsAggHourlyJobName,
			LastRunAt:      &runAt,
			LastErrorAt:    &errAt,
			LastError:      &msg,
			LastDurationMs: &dur,
		})
		return
	}

	successAt := finishedAt
	hbCtx, hbCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer hbCancel()
	result := truncateString(fmt.Sprintf("window=%s..%s", start.Format(time.RFC3339), end.Format(time.RFC3339)), 2048)
	_ = s.opsRepo.UpsertJobHeartbeat(hbCtx, &OpsUpsertJobHeartbeatInput{
		JobName:        opsAggHourlyJobName,
		LastRunAt:      &runAt,
		LastSuccessAt:  &successAt,
		LastDurationMs: &dur,
		LastResult:     &result,
	})
}

func (s *OpsAggregationService) aggregateDaily() {
	if s == nil || s.opsRepo == nil {
		return
	}
	if s.cfg != nil {
		if !s.cfg.Ops.Enabled || !s.cfg.Ops.Aggregation.Enabled {
			s.releaseLeaderLeaseKey(opsAggDailyLeaderLockKey)
			return
		}
	}

	ctx, cancel := context.WithTimeout(s.baseContext(), opsAggDailyTimeout)
	defer cancel()

	if !s.isMonitoringEnabled(ctx) {
		s.releaseLeaderLeaseKey(opsAggDailyLeaderLockKey)
		return
	}

	release, ok := s.tryAcquireLeaderLock(ctx, opsAggDailyLeaderLockKey, opsAggDailyLeaderLockTTL, "[OpsAggregation][daily]")
	if !ok {
		return
	}
	if release != nil {
		defer release()
	}

	s.dailyMu.Lock()
	defer s.dailyMu.Unlock()

	startedAt := s.nowUTC()
	runAt := startedAt

	end := utcFloorToDay(startedAt)
	start := end.Add(-opsAggBackfillWindow)

	{
		ctxMax, cancelMax := context.WithTimeout(ctx, opsAggMaxQueryTimeout)
		latest, ok, err := s.opsRepo.GetLatestDailyBucketDate(ctxMax)
		cancelMax()
		if err != nil {
			logger.LegacyPrintf("service.ops_aggregation", "[OpsAggregation][daily] failed to read latest bucket: %v", err)
		} else if ok {
			candidate := latest.Add(-opsAggDailyOverlap)
			if candidate.After(start) {
				start = candidate
			}
		}
	}

	start = utcFloorToDay(start)
	if !start.Before(end) {
		return
	}

	var aggErr error
	for cursor := start; cursor.Before(end); cursor = cursor.Add(opsAggDailyChunk) {
		if s.isStopped() {
			break
		}
		if err := ctx.Err(); err != nil {
			aggErr = err
			break
		}
		chunkEnd := minTime(cursor.Add(opsAggDailyChunk), end)
		if err := s.opsRepo.UpsertDailyMetrics(ctx, cursor, chunkEnd); err != nil {
			aggErr = err
			logger.LegacyPrintf("service.ops_aggregation", "[OpsAggregation][daily] upsert failed (%s..%s): %v", cursor.Format("2006-01-02"), chunkEnd.Format("2006-01-02"), err)
			break
		}
	}

	finishedAt := s.nowUTC()
	durationMs := finishedAt.Sub(startedAt).Milliseconds()
	dur := durationMs

	if aggErr != nil {
		msg := truncateString(aggErr.Error(), 2048)
		errAt := finishedAt
		hbCtx, hbCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer hbCancel()
		_ = s.opsRepo.UpsertJobHeartbeat(hbCtx, &OpsUpsertJobHeartbeatInput{
			JobName:        opsAggDailyJobName,
			LastRunAt:      &runAt,
			LastErrorAt:    &errAt,
			LastError:      &msg,
			LastDurationMs: &dur,
		})
		return
	}

	successAt := finishedAt
	hbCtx, hbCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer hbCancel()
	result := truncateString(fmt.Sprintf("window=%s..%s", start.Format(time.RFC3339), end.Format(time.RFC3339)), 2048)
	_ = s.opsRepo.UpsertJobHeartbeat(hbCtx, &OpsUpsertJobHeartbeatInput{
		JobName:        opsAggDailyJobName,
		LastRunAt:      &runAt,
		LastSuccessAt:  &successAt,
		LastDurationMs: &dur,
		LastResult:     &result,
	})
}

func (s *OpsAggregationService) isMonitoringEnabled(ctx context.Context) bool {
	if s == nil {
		return false
	}
	if s.cfg != nil && !s.cfg.Ops.Enabled {
		return false
	}
	if s.settingRepo == nil {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}

	value, err := s.settingRepo.GetValue(ctx, SettingKeyOpsMonitoringEnabled)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return true
		}
		return true
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "false", "0", "off", "disabled":
		return false
	default:
		return true
	}
}

var opsAggAcquireLeaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  redis.call("PEXPIRE", KEYS[1], ARGV[2])
  return 1
end
if redis.call("SET", KEYS[1], ARGV[1], "NX", "PX", ARGV[2]) then
  return 1
end
return 0
`)

var opsAggReleaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

// tryAcquireLeaderLock acquires or renews a sticky Redis leader lease so one
// replica runs each aggregation loop continuously across intervals instead of
// releasing between ticks. When Redis is used, the returned release func is nil
// and the lease is retained until Stop() or TTL expiry. When falling back to a
// PG session advisory lock, release is non-nil and releases the session lock on
// tick completion.
func (s *OpsAggregationService) tryAcquireLeaderLock(ctx context.Context, key string, ttl time.Duration, logPrefix string) (func(), bool) {
	if s == nil {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Prefer sticky Redis leader lease when available (multi-instance), falling
	// back to a DB advisory lock if Redis is unavailable or errors.
	if s.redisClient != nil {
		ttlMs := ttl.Milliseconds()
		if ttlMs <= 0 {
			ttlMs = opsAggMinuteLeaderLockTTL.Milliseconds()
		}
		acquired, err := opsAggAcquireLeaseScript.Run(ctx, s.redisClient, []string{key}, s.instanceID, ttlMs).Int64()
		if err == nil {
			if acquired != 1 {
				s.leaseMu.Lock()
				delete(s.heldLeases, key)
				s.leaseMu.Unlock()
				s.maybeLogSkip(logPrefix)
				return nil, false
			}
			s.leaseMu.Lock()
			if s.heldLeases == nil {
				s.heldLeases = make(map[string]struct{})
			}
			s.heldLeases[key] = struct{}{}
			s.leaseMu.Unlock()
			if s.isStopped() {
				s.releaseLeaderLeaseKey(key)
				return nil, false
			}
			return nil, true
		}
		// Redis error: fall through to DB advisory lock.
	}

	release, ok := tryAcquireDBAdvisoryLock(ctx, s.db, hashAdvisoryLockID(key))
	if !ok {
		s.maybeLogSkip(logPrefix)
		return nil, false
	}
	return release, true
}

func (s *OpsAggregationService) releaseLeaderLeaseKey(key string) {
	if s == nil || key == "" {
		return
	}
	s.leaseMu.Lock()
	_, held := s.heldLeases[key]
	delete(s.heldLeases, key)
	s.leaseMu.Unlock()
	if !held || s.redisClient == nil {
		return
	}
	ctx2, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = opsAggReleaseScript.Run(ctx2, s.redisClient, []string{key}, s.instanceID).Result()
}

func (s *OpsAggregationService) releaseAllLeaderLeases() {
	if s == nil || s.redisClient == nil {
		return
	}
	s.leaseMu.Lock()
	if len(s.heldLeases) == 0 {
		s.leaseMu.Unlock()
		return
	}
	keys := make([]string, 0, len(s.heldLeases))
	for k := range s.heldLeases {
		keys = append(keys, k)
	}
	clear(s.heldLeases)
	s.leaseMu.Unlock()

	for _, key := range keys {
		ctx2, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = opsAggReleaseScript.Run(ctx2, s.redisClient, []string{key}, s.instanceID).Result()
		cancel()
	}
}

func (s *OpsAggregationService) maybeLogSkip(prefix string) {
	s.skipLogMu.Lock()
	defer s.skipLogMu.Unlock()

	now := time.Now()
	if !s.skipLogAt.IsZero() && now.Sub(s.skipLogAt) < time.Minute {
		return
	}
	s.skipLogAt = now
	if prefix == "" {
		prefix = "[OpsAggregation]"
	}
	logger.LegacyPrintf("service.ops_aggregation", "%s leader lock held by another instance; skipping", prefix)
}

func utcFloorToHour(t time.Time) time.Time {
	return t.UTC().Truncate(time.Hour)
}

func utcFloorToDay(t time.Time) time.Time {
	u := t.UTC()
	y, m, d := u.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
