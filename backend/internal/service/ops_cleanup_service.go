package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"
	"go.uber.org/zap"
)

const (
	opsCleanupJobName = "ops_cleanup"

	opsCleanupLeaderLockKeyDefault = "ops:cleanup:leader"
	opsCleanupLeaderLockTTLDefault = 30 * time.Minute

	opsCleanupScheduleChangedChannel      = "ops:cleanup:schedule:changed"
	defaultOpsCleanupScheduleSyncInterval = 60 * time.Second
	opsCleanupSyncPublishTimeout          = 750 * time.Millisecond
	opsCleanupSubscribeHandshakeTimeout   = 5 * time.Second

	opsTraffic1mMaxRetentionDays = 14
)

var opsCleanupCronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

var opsCleanupReleaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

// OpsCleanupService periodically deletes old ops data to prevent unbounded DB growth.
//
// - Scheduling: 5-field cron spec (minute hour dom month dow).
// - Multi-instance: best-effort Redis leader lock so only one node runs cleanup.
// - Safety: deletes in batches to avoid long transactions.
//
// 附带：在 runCleanupOnce 末尾调用 ChannelMonitorService.RunDailyMaintenance，
// 统一共享 cron schedule + leader lock + heartbeat，避免再引一套调度。
type OpsCleanupService struct {
	opsRepo           OpsRepository
	db                *sql.DB
	redisClient       *redis.Client
	cfg               *config.Config
	channelMonitorSvc *ChannelMonitorService
	settingRepo       SettingRepository

	instanceID string

	// mu 守护 cron 实例切换 + effective 配置切换。
	// 这里不再用 startOnce/stopOnce，是因为 Reload 需要"停旧 cron 重启新 cron"，
	// 而 Once 一旦触发就无法再次执行；改为 started/stopped 布尔配合 mu。
	mu             sync.Mutex
	cron           *cron.Cron
	cronEntryID    cron.EntryID
	activeSchedule string
	activeEnabled  bool
	started        bool
	stopped        bool
	effective      opsCleanupEffectiveConfig

	syncInterval  time.Duration
	syncCancel    context.CancelFunc
	syncWG        sync.WaitGroup
	syncTriggerCh chan struct{}

	warnNoRedisOnce sync.Once
}

type opsCleanupEffectiveConfig struct {
	config.OpsCleanupConfig
	SystemLogRetentionDays int
}

func NewOpsCleanupService(
	opsRepo OpsRepository,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
	channelMonitorSvc *ChannelMonitorService,
	settingRepo SettingRepository,
) *OpsCleanupService {
	return &OpsCleanupService{
		opsRepo:           opsRepo,
		db:                db,
		redisClient:       redisClient,
		cfg:               cfg,
		channelMonitorSvc: channelMonitorSvc,
		settingRepo:       settingRepo,
		instanceID:        uuid.NewString(),
		syncInterval:      defaultOpsCleanupScheduleSyncInterval,
		syncTriggerCh:     make(chan struct{}, 1),
	}
}

// Start 首次启动 cron 调度。Enabled / Schedule 由 effective 配置决定（settings 优先 cfg）。
// 重复调用幂等。
func (s *OpsCleanupService) Start() {
	if s == nil {
		return
	}
	if s.cfg != nil && !s.cfg.Ops.Enabled {
		return
	}
	if s.opsRepo == nil || s.db == nil {
		logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] not started (missing deps)")
		return
	}

	s.mu.Lock()
	if s.started || s.stopped {
		s.mu.Unlock()
		return
	}
	s.started = true
	if err := s.applyScheduleLocked(context.Background()); err != nil {
		logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] not started: %v", err)
	}
	var syncCtx context.Context
	var triggerCh chan struct{}
	var interval time.Duration
	var redisClient *redis.Client
	if !BackgroundJobsDisabled() && s.settingRepo != nil {
		if s.syncTriggerCh == nil {
			s.syncTriggerCh = make(chan struct{}, 1)
		}
		interval = s.syncInterval
		if interval <= 0 {
			interval = defaultOpsCleanupScheduleSyncInterval
		}
		var syncCancel context.CancelFunc
		syncCtx, syncCancel = context.WithCancel(context.Background())
		s.syncCancel = syncCancel
		triggerCh = s.syncTriggerCh
		redisClient = s.redisClient
		s.syncWG.Add(1)
		if redisClient != nil {
			s.syncWG.Add(1)
		}
	}
	s.mu.Unlock()

	if syncCtx == nil {
		return
	}
	go s.runScheduleSyncLoop(syncCtx, interval, triggerCh)
	if redisClient != nil {
		go s.runScheduleNotificationSubscriber(syncCtx, redisClient)
	}
}

func (s *OpsCleanupService) runScheduleSyncLoop(syncCtx context.Context, interval time.Duration, triggerCh chan struct{}) {
	defer s.syncWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-syncCtx.Done():
			return
		case <-ticker.C:
		case <-triggerCh:
		}
		pollCtx, pollCancel := context.WithTimeout(syncCtx, 10*time.Second)
		if err := s.syncScheduleFromDB(pollCtx); err != nil && syncCtx.Err() == nil {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] periodic schedule sync failed: %v", err)
		}
		pollCancel()
	}
}

func (s *OpsCleanupService) runScheduleNotificationSubscriber(syncCtx context.Context, rdb *redis.Client) {
	defer s.syncWG.Done()
	backoff := settingsInvalidationRetryMin
	for {
		err := s.subscribeScheduleNotificationsOnce(syncCtx, rdb)
		if syncCtx.Err() != nil {
			return
		}
		if err != nil {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] schedule pubsub stopped; retrying: %v", err)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-syncCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < settingsInvalidationRetryMax {
			backoff *= 2
			if backoff > settingsInvalidationRetryMax {
				backoff = settingsInvalidationRetryMax
			}
		}
	}
}

func (s *OpsCleanupService) subscribeScheduleNotificationsOnce(ctx context.Context, rdb *redis.Client) error {
	pubsub := rdb.Subscribe(ctx, opsCleanupScheduleChangedChannel)
	// Close pubsub proactively when ctx is canceled so ReceiveTimeout cannot stall
	// Stop() if Redis stops answering during the SUBSCRIBE handshake.
	stopClose := context.AfterFunc(ctx, func() {
		_ = pubsub.Close()
	})
	defer func() {
		stopClose()
		_ = pubsub.Close()
	}()

	if _, err := pubsub.ReceiveTimeout(ctx, opsCleanupSubscribeHandshakeTimeout); err != nil {
		return err
	}

	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-ch:
			if !ok {
				return nil
			}
			s.triggerScheduleSync()
		}
	}
}

func (s *OpsCleanupService) triggerScheduleSync() {
	if s == nil {
		return
	}
	s.mu.Lock()
	ch := s.syncTriggerCh
	s.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *OpsCleanupService) publishScheduleChanged(ctx context.Context) {
	if s == nil || s.redisClient == nil {
		return
	}
	publishCtx := context.Background()
	if ctx != nil {
		publishCtx = context.WithoutCancel(ctx)
	}
	publishCtx, cancel := context.WithTimeout(publishCtx, opsCleanupSyncPublishTimeout)
	defer cancel()
	if err := s.redisClient.Publish(publishCtx, opsCleanupScheduleChangedChannel, s.instanceID).Err(); err != nil {
		logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] publish schedule change failed (peers will converge via poll): %v", err)
	}
}

func (s *OpsCleanupService) syncScheduleFromDB(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.stopped {
		return nil
	}
	return s.applyScheduleLocked(ctx)
}

// Stop 关闭 cron 与周期同步协程。幂等。
func (s *OpsCleanupService) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	syncCancel := s.syncCancel
	s.syncCancel = nil
	s.mu.Unlock()

	if syncCancel != nil {
		syncCancel()
	}
	s.syncWG.Wait()

	s.mu.Lock()
	s.stopCronLocked()
	s.mu.Unlock()
}

// stopCronLocked 停掉当前 cron 实例（带 3s 超时）。调用方持锁。
func (s *OpsCleanupService) stopCronLocked() {
	s.cronEntryID = 0
	s.activeSchedule = ""
	s.activeEnabled = false
	if s.cron == nil {
		return
	}
	ctx := s.cron.Stop()
	select {
	case <-ctx.Done():
	case <-time.After(opsCleanupCronStopTimeout):
		logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] cron stop timed out")
	}
	s.cron = nil
}

// removeCronEntryLocked 非阻塞地摘除当前 cron 任务（允许在 runScheduled 回调内部安全调用，不会与 cron.Stop 死锁）。调用方持锁。
func (s *OpsCleanupService) removeCronEntryLocked() {
	if s.cron != nil && s.cronEntryID != 0 {
		s.cron.Remove(s.cronEntryID)
	}
	s.cronEntryID = 0
	s.activeSchedule = ""
	s.activeEnabled = false
}

func (s *OpsCleanupService) ensureCronRunningLocked() *time.Location {
	loc := time.Local
	if s.cfg != nil && strings.TrimSpace(s.cfg.Timezone) != "" {
		if parsed, err := time.LoadLocation(strings.TrimSpace(s.cfg.Timezone)); err == nil && parsed != nil {
			loc = parsed
		}
	}
	if s.cron == nil {
		c := cron.New(cron.WithParser(opsCleanupCronParser), cron.WithLocation(loc))
		c.Start()
		s.cron = c
	}
	return loc
}

func (s *OpsCleanupService) replaceCronEntryLocked(schedule string) error {
	s.removeCronEntryLocked()
	loc := s.ensureCronRunningLocked()
	capturedSchedule := schedule
	entryID, err := s.cron.AddFunc(schedule, func() { s.runScheduledForSchedule(capturedSchedule) })
	if err != nil {
		return fmt.Errorf("invalid schedule %q: %w", schedule, err)
	}
	s.cronEntryID = entryID
	s.activeSchedule = schedule
	s.activeEnabled = true
	logger.LegacyPrintf("service.ops_cleanup",
		"[OpsCleanup] scheduled (schedule=%q tz=%s retention_days=err:%d/system:%d/min:%d/hour:%d)",
		schedule, loc.String(),
		s.effective.ErrorLogRetentionDays,
		s.effective.SystemLogRetentionDays,
		s.effective.MinuteMetricsRetentionDays,
		s.effective.HourlyMetricsRetentionDays,
	)
	return nil
}

// applyScheduleLocked 重新计算 effective 配置并按其 schedule 更新 cron。调用方持锁。
// 若 DB 读取失败，返回错误并保持原有 s.effective 与 cron 状态不变（避免瞬时 DB 错误
// 回退 cfg 默认值并误启已被 DB 关闭的清理任务）。
// 若 effective.Enabled=false（用户在 UI 关闭清理），摘除旧任务后直接返回，不创建新任务。
func (s *OpsCleanupService) applyScheduleLocked(ctx context.Context) error {
	if BackgroundJobsDisabled() {
		return nil
	}
	if err := s.computeEffectiveLocked(ctx); err != nil {
		return err
	}

	if !s.effective.Enabled {
		wasEnabled := s.activeEnabled || s.cronEntryID != 0
		s.removeCronEntryLocked()
		if wasEnabled {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] cron disabled by settings")
		}
		return nil
	}

	schedule := strings.TrimSpace(s.effective.Schedule)
	if schedule == "" {
		schedule = opsCleanupDefaultSchedule
	}
	if s.cron != nil && s.cronEntryID != 0 && s.activeEnabled && s.activeSchedule == schedule {
		return nil
	}
	return s.replaceCronEntryLocked(schedule)
}

// Reload 重新读取 ops_advanced_settings.data_retention 并按新配置重建 cron，
// 同时向集群其它节点广播变更通知（best-effort）。
// 若 service 还未 Start 或已 Stop，Reload 不做任何事。
func (s *OpsCleanupService) Reload(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if !s.started || s.stopped {
		s.mu.Unlock()
		return nil
	}
	err := s.applyScheduleLocked(ctx)
	s.mu.Unlock()
	if err == nil {
		s.publishScheduleChanged(ctx)
	}
	return err
}

// computeEffectiveLocked 计算"生效配置"并写入 s.effective。调用方持锁。
//
// 优先级：UI 写入的 settings.ops_advanced_settings.data_retention（权威）覆盖 cfg.Ops.Cleanup 的副本。
//   - Enabled：settings 直接覆盖
//   - Schedule：settings 非空时覆盖，否则保留 cfg
//   - *RetentionDays：settings >=0 时覆盖（包括 0=TRUNCATE），<0 沿用 cfg
//
// System log retention has a separate owner: settings.ops_runtime_log_config.retention_days.
// Missing or invalid settings fall back independently instead of disabling all cleanup overlays.
func (s *OpsCleanupService) computeEffectiveLocked(ctx context.Context) error {
	base := opsCleanupEffectiveConfig{
		SystemLogRetentionDays: defaultOpsRuntimeLogConfig(s.cfg).RetentionDays,
	}
	if s.cfg != nil {
		base.OpsCleanupConfig = s.cfg.Ops.Cleanup
	}

	if s.settingRepo == nil {
		s.effective = base
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	values, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyOpsAdvancedSettings,
		SettingKeyOpsRuntimeLogConfig,
	})
	if err != nil {
		logger.LegacyPrintf("service.ops_cleanup",
			"[OpsCleanup] read cleanup settings failed, preserving previous effective config: %v", err)
		return err
	}
	if raw, ok := values[SettingKeyOpsAdvancedSettings]; ok {
		adv := defaultOpsAdvancedSettingsForConfig(s.cfg)
		if err := json.Unmarshal([]byte(raw), adv); err != nil {
			logger.LegacyPrintf("service.ops_cleanup",
				"[OpsCleanup] parse advanced settings failed, using cfg: %v", err)
		} else {
			dr := adv.DataRetention
			base.Enabled = dr.CleanupEnabled
			if sched := strings.TrimSpace(dr.CleanupSchedule); sched != "" {
				base.Schedule = sched
			}
			if dr.ErrorLogRetentionDays >= 0 {
				base.ErrorLogRetentionDays = dr.ErrorLogRetentionDays
			}
			if dr.MinuteMetricsRetentionDays >= 0 {
				base.MinuteMetricsRetentionDays = dr.MinuteMetricsRetentionDays
			}
			if dr.HourlyMetricsRetentionDays >= 0 {
				base.HourlyMetricsRetentionDays = dr.HourlyMetricsRetentionDays
			}
		}
	}
	if raw, ok := values[SettingKeyOpsRuntimeLogConfig]; ok {
		defaults := defaultOpsRuntimeLogConfig(s.cfg)
		runtimeCfg := *defaults
		if err := json.Unmarshal([]byte(raw), &runtimeCfg); err != nil {
			logger.LegacyPrintf("service.ops_cleanup",
				"[OpsCleanup] parse runtime log config failed, using default system-log retention: %v", err)
		} else {
			normalizeOpsRuntimeLogConfig(&runtimeCfg, defaults)
			if runtimeCfg.RetentionDays >= 1 && runtimeCfg.RetentionDays <= 3650 {
				base.SystemLogRetentionDays = runtimeCfg.RetentionDays
			}
		}
	}
	s.effective = base
	return nil
}

// snapshotEffective 取一份 effective 副本（runCleanupOnce 等读路径使用）。
func (s *OpsCleanupService) snapshotEffective() opsCleanupEffectiveConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.effective
}

// refreshEffectiveBeforeRun 在 cron 触发时刷新 effective，让 retention 改动当次即生效。
func (s *OpsCleanupService) refreshEffectiveBeforeRun(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.computeEffectiveLocked(ctx)
}

// verifyScheduleAfterRefresh verifies the refreshed effective settings before a
// scheduled execution, aborting and removing the local cron entry when cleanup
// has been disabled, and hot-reloading + skipping stale firings when the DB
// schedule expression or callback closure drifted from this instance's installed cron.
func (s *OpsCleanupService) verifyScheduleAfterRefresh(capturedSchedule string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.effective.Enabled {
		s.removeCronEntryLocked()
		logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] scheduled run skipped: disabled by settings")
		return false
	}
	desiredSchedule := strings.TrimSpace(s.effective.Schedule)
	if desiredSchedule == "" {
		desiredSchedule = opsCleanupDefaultSchedule
	}
	if capturedSchedule != "" && (s.activeSchedule != capturedSchedule || desiredSchedule != capturedSchedule) {
		logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] scheduled run skipped: stale callback (captured=%q active=%q db=%q)", capturedSchedule, s.activeSchedule, desiredSchedule)
		if s.activeSchedule != desiredSchedule {
			if err := s.replaceCronEntryLocked(desiredSchedule); err != nil {
				logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] reload schedule failed: %v", err)
			}
		}
		return false
	}
	if s.activeSchedule != "" && desiredSchedule != s.activeSchedule {
		logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] scheduled run skipped: schedule changed (%q -> %q), reloading local cron", s.activeSchedule, desiredSchedule)
		if err := s.replaceCronEntryLocked(desiredSchedule); err != nil {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] reload schedule failed: %v", err)
		}
		return false
	}
	return true
}

func (s *OpsCleanupService) runScheduledForSchedule(capturedSchedule string) {
	if s == nil || s.db == nil || s.opsRepo == nil {
		return
	}
	if capturedSchedule != "" {
		s.mu.Lock()
		stale := !s.activeEnabled || s.activeSchedule != capturedSchedule
		s.mu.Unlock()
		if stale {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] scheduled run skipped: stale callback %q", capturedSchedule)
			return
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), opsCleanupRunTimeout)
	defer cancel()

	// 触发前先刷新 DB 配置；DB 读取失败时宁可跳过本次清理也不使用过期或回退配置；
	// 若已关闭清理或 cron 表达式已漂移，热重载并立即跳过本次过期触发。
	if err := s.refreshEffectiveBeforeRun(ctx); err != nil {
		return
	}
	if !s.verifyScheduleAfterRefresh(capturedSchedule) {
		return
	}

	release, ok := s.tryAcquireLeaderLock(ctx)
	if !ok {
		return
	}
	if release != nil {
		defer release()
	}

	startedAt := time.Now().UTC()
	runAt := startedAt

	counts, err := s.runCleanupOnce(ctx)
	if err != nil {
		s.recordHeartbeatError(runAt, time.Since(startedAt), err)
		logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] cleanup failed (deleted_counts=%s): %v", counts.String(), err)
		return
	}
	s.recordHeartbeatSuccess(runAt, time.Since(startedAt), counts)
	logger.L().Info("[OpsCleanup] cleanup complete",
		zap.String("component", "service.ops_cleanup"),
		zap.String("deleted_counts", counts.String()),
	)
}

func (s *OpsCleanupService) runCleanupOnce(ctx context.Context) (opsCleanupDeletedCounts, error) {
	out := opsCleanupDeletedCounts{}
	if s == nil || s.db == nil || s.cfg == nil {
		return out, nil
	}

	effective := s.snapshotEffective()
	now := time.Now().UTC()

	var traffic1mDeleted int64
	targets := []opsCleanupTarget{
		{effective.ErrorLogRetentionDays, "ops_error_logs", "created_at", false, &out.errorLogs},
		{effective.ErrorLogRetentionDays, "ops_ingress_reject_aggregates", "bucket_start", false, &out.ingressRejects},
		{effective.ErrorLogRetentionDays, "ops_alert_events", "created_at", false, &out.alertEvents},
		{effective.SystemLogRetentionDays, "ops_system_logs", "created_at", false, &out.systemLogs},
		{effective.SystemLogRetentionDays, "ops_system_log_cleanup_audits", "created_at", false, &out.logAudits},
		{effective.MinuteMetricsRetentionDays, "ops_system_metrics", "created_at", false, &out.systemMetrics},
		{minPositive(effective.MinuteMetricsRetentionDays, opsTraffic1mMaxRetentionDays), "ops_traffic_metrics_1m", "bucket_start", false, &traffic1mDeleted},
		{effective.HourlyMetricsRetentionDays, "ops_metrics_hourly", "bucket_start", false, &out.hourlyPreagg},
		{effective.HourlyMetricsRetentionDays, "ops_metrics_daily", "bucket_date", true, &out.dailyPreagg},
	}

	// Per-table fault isolation: one table failing (e.g. heavy ops_error_logs
	// timing out) must not skip the remaining Ops tables or channel monitor
	// daily maintenance. Record each error, keep going, and aggregate at end.
	var errs []error
	for _, t := range targets {
		cutoff, truncate, ok := opsCleanupPlan(now, t.retentionDays)
		if !ok {
			continue
		}
		n, err := opsCleanupRunOne(ctx, s.db, truncate, cutoff, t.table, t.timeCol, t.castDate, opsCleanupBatchSize)
		*t.counter = n
		if err != nil {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] table %s cleanup failed (deleted=%d): %v", t.table, n, err)
			errs = append(errs, fmt.Errorf("%s: %w", t.table, err))
		}
	}

	// Channel monitor 每日维护（聚合昨日明细 + 软删过期明细/聚合）。
	// 失败只记日志，不影响 ops 清理的成功状态（与 ops 各步骤风格一致）；
	// 维护本身已经把每步错误打到 slog，heartbeat result 不再分项记录。
	if s.channelMonitorSvc != nil {
		if err := s.channelMonitorSvc.RunDailyMaintenance(ctx); err != nil {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] channel monitor maintenance failed: %v", err)
		}
	}

	return out, errors.Join(errs...)
}

func minPositive(a, b int) int {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	case a < b:
		return a
	default:
		return b
	}
}

func (s *OpsCleanupService) tryAcquireLeaderLock(ctx context.Context) (func(), bool) {
	if s == nil {
		return nil, false
	}
	// In simple run mode, assume single instance.
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return nil, true
	}

	key := opsCleanupLeaderLockKeyDefault
	ttl := opsCleanupLeaderLockTTLDefault

	// Prefer Redis leader lock when available, but avoid stampeding the DB when Redis is flaky by
	// falling back to a DB advisory lock.
	if s.redisClient != nil {
		ok, err := s.redisClient.SetNX(ctx, key, s.instanceID, ttl).Result()
		if err == nil {
			if !ok {
				return nil, false
			}
			return func() {
				_, _ = opsCleanupReleaseScript.Run(ctx, s.redisClient, []string{key}, s.instanceID).Result()
			}, true
		}
		// Redis error: fall back to DB advisory lock.
		s.warnNoRedisOnce.Do(func() {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] leader lock SetNX failed; falling back to DB advisory lock: %v", err)
		})
	} else {
		s.warnNoRedisOnce.Do(func() {
			logger.LegacyPrintf("service.ops_cleanup", "[OpsCleanup] redis not configured; using DB advisory lock")
		})
	}

	release, ok := tryAcquireDBAdvisoryLock(ctx, s.db, hashAdvisoryLockID(key))
	if !ok {
		return nil, false
	}
	return release, true
}

func (s *OpsCleanupService) recordHeartbeatSuccess(runAt time.Time, duration time.Duration, counts opsCleanupDeletedCounts) {
	if s == nil || s.opsRepo == nil {
		return
	}
	now := time.Now().UTC()
	durMs := duration.Milliseconds()
	result := truncateString(counts.String(), 2048)
	ctx, cancel := context.WithTimeout(context.Background(), opsCleanupHeartbeatTimeout)
	defer cancel()
	_ = s.opsRepo.UpsertJobHeartbeat(ctx, &OpsUpsertJobHeartbeatInput{
		JobName:        opsCleanupJobName,
		LastRunAt:      &runAt,
		LastSuccessAt:  &now,
		LastDurationMs: &durMs,
		LastResult:     &result,
	})
}

func (s *OpsCleanupService) recordHeartbeatError(runAt time.Time, duration time.Duration, err error) {
	if s == nil || s.opsRepo == nil || err == nil {
		return
	}
	now := time.Now().UTC()
	durMs := duration.Milliseconds()
	msg := truncateString(err.Error(), 2048)
	ctx, cancel := context.WithTimeout(context.Background(), opsCleanupHeartbeatTimeout)
	defer cancel()
	_ = s.opsRepo.UpsertJobHeartbeat(ctx, &OpsUpsertJobHeartbeatInput{
		JobName:        opsCleanupJobName,
		LastRunAt:      &runAt,
		LastErrorAt:    &now,
		LastError:      &msg,
		LastDurationMs: &durMs,
	})
}
