package service

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	opsAlertEvaluatorJobName = "ops_alert_evaluator"

	opsAlertEvaluatorTimeout         = 45 * time.Second
	opsAlertEvaluatorLeaderLockKey   = "ops:alert:evaluator:leader"
	opsAlertEvaluatorLeaderLockTTL   = 90 * time.Second
	opsAlertEvaluatorSkipLogInterval = 1 * time.Minute
)

var opsAlertEvaluatorAcquireLeaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  redis.call("PEXPIRE", KEYS[1], ARGV[2])
  return 1
end
if redis.call("SET", KEYS[1], ARGV[1], "NX", "PX", ARGV[2]) then
  return 1
end
return 0
`)

var opsAlertEvaluatorReleaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

type OpsAlertEvaluatorService struct {
	opsService   *OpsService
	opsRepo      OpsRepository
	emailService *email.EmailService
	proxyRepo    ProxyRepository

	redisClient *redis.Client
	cfg         *config.Config
	instanceID  string

	stopCh    chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once
	wg        sync.WaitGroup

	mu            sync.Mutex
	ruleStates    map[int64]*opsAlertRuleState
	leaderLockKey string

	// metricDetails 保存本轮 5xx 分源指标的口径提示（按规则 id），
	// 供告警事件文案使用：区分【网关自身 5xx】与【上游 503 透传】并带
	// error_source 分布。随 ruleStates 一起清理，避免规则删除后泄漏。
	metricDetails map[int64]string

	emailLimiter *slidingWindowLimiter

	skipLogMu sync.Mutex
	skipLogAt time.Time

	warnNoRedisOnce sync.Once

	// deployStatusPathOverride 仅供测试注入状态文件路径；生产恒为空，
	// 此时走默认路径或 SUB2API_DEPLOY_CHECK_STATUS_FILE。
	deployStatusPathOverride string
}

// OpsBillingStockReader 是 OpsRepository 的可选扩展接口，供存量计费指标
// （负余额用户数、卡住的预扣）直接读轻表而无需扫描 usage_logs。
// 未实现该接口的测试桩会自动回退到 GetBillingAnomalySnapshot。
type OpsBillingStockReader interface {
	GetBillingNegativeBalanceUsers(ctx context.Context) (int64, error)
	GetBillingStuckHolds(ctx context.Context) (int64, error)
}

type opsBillingWindowKey struct {
	startUnix int64
	endUnix   int64
}

type opsWindowScopeKey struct {
	startUnixNano int64
	endUnixNano   int64
	platform      string
	hasGroup      bool
	groupID       int64
}

func makeOpsWindowScopeKey(start, end time.Time, platform string, groupID *int64) opsWindowScopeKey {
	k := opsWindowScopeKey{
		startUnixNano: start.UTC().UnixNano(),
		endUnixNano:   end.UTC().UnixNano(),
		platform:      strings.TrimSpace(platform),
	}
	if groupID != nil && *groupID > 0 {
		k.hasGroup = true
		k.groupID = *groupID
	}
	return k
}

type opsLatencyCacheKey struct {
	scope     opsWindowScopeKey
	queryMode OpsQueryMode
}

type opsError5xxCacheKey struct {
	scope         opsWindowScopeKey
	bucketSeconds int
}

type opsDashboardOverviewResult struct {
	overview *OpsDashboardOverview
	err      error
}

type opsLatencyPercentilesResult struct {
	percentiles *OpsLatencyPercentiles
	err         error
}

type opsError5xxBucketsResult struct {
	buckets []*OpsError5xxBucket
	err     error
}

type opsGateway5xxRateResult struct {
	snapshot *OpsGateway5xxRateSnapshot
	err      error
}

type opsBillingSnapshotResult struct {
	snapshot *BillingAnomalySnapshot
	err      error
}

type opsBillingInt64Result struct {
	val int64
	err error
}

// opsEvalRoundCache 在单次 evaluateOnce() 周期内复用同窗计费快照、存量计数、
// DashboardOverview、LatencyPercentiles 与 5xx 分源桶查询，避免多条共享时间窗的
// 告警规则在单轮评估中重复打库。
type opsEvalRoundCache struct {
	snapshots        map[opsBillingWindowKey]opsBillingSnapshotResult
	negBalanceLoaded bool
	negBalance       opsBillingInt64Result
	stuckHoldsLoaded bool
	stuckHolds       opsBillingInt64Result

	overviews       map[opsWindowScopeKey]opsDashboardOverviewResult
	latencies       map[opsLatencyCacheKey]opsLatencyPercentilesResult
	error5xx        map[opsError5xxCacheKey]opsError5xxBucketsResult
	gateway5xxRates map[opsWindowScopeKey]opsGateway5xxRateResult
}

type opsAlertRuleState struct {
	LastEvaluatedAt     time.Time
	ConsecutiveBreaches int
}

func NewOpsAlertEvaluatorService(
	opsService *OpsService,
	opsRepo OpsRepository,
	emailService *email.EmailService,
	redisClient *redis.Client,
	cfg *config.Config,
	proxyRepo ProxyRepository,
) *OpsAlertEvaluatorService {
	return &OpsAlertEvaluatorService{
		opsService:    opsService,
		opsRepo:       opsRepo,
		emailService:  emailService,
		proxyRepo:     proxyRepo,
		redisClient:   redisClient,
		cfg:           cfg,
		instanceID:    uuid.NewString(),
		ruleStates:    map[int64]*opsAlertRuleState{},
		metricDetails: map[int64]string{},
		emailLimiter:  newSlidingWindowLimiter(0, time.Hour),
	}
}

func (s *OpsAlertEvaluatorService) Start() {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		if s.stopCh == nil {
			s.stopCh = make(chan struct{})
		}
		s.wg.Add(1)
		go s.run()
	})
}

func (s *OpsAlertEvaluatorService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		if s.stopCh != nil {
			close(s.stopCh)
		}
	})
	s.wg.Wait()
	s.releaseLeaderLease()
}

func (s *OpsAlertEvaluatorService) run() {
	defer s.wg.Done()

	// Start immediately to produce early feedback in ops dashboard.
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			interval := s.getInterval()
			s.evaluateOnce(interval)
			timer.Reset(interval)
		case <-s.stopCh:
			return
		}
	}
}

func (s *OpsAlertEvaluatorService) getInterval() time.Duration {
	// Default.
	interval := 60 * time.Second

	if s == nil || s.opsService == nil {
		return interval
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	cfg, err := s.opsService.GetOpsAlertRuntimeSettings(ctx)
	if err != nil || cfg == nil {
		return interval
	}
	if cfg.EvaluationIntervalSeconds <= 0 {
		return interval
	}
	if cfg.EvaluationIntervalSeconds < 1 {
		return interval
	}
	if cfg.EvaluationIntervalSeconds > int((24 * time.Hour).Seconds()) {
		return interval
	}
	return time.Duration(cfg.EvaluationIntervalSeconds) * time.Second
}

func (s *OpsAlertEvaluatorService) evaluateOnce(interval time.Duration) {
	if s == nil || s.opsRepo == nil {
		return
	}
	if s.cfg != nil && !s.cfg.Ops.Enabled {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), opsAlertEvaluatorTimeout)
	defer cancel()

	if s.opsService != nil && !s.opsService.IsMonitoringEnabled(ctx) {
		return
	}

	runtimeCfg := defaultOpsAlertRuntimeSettings()
	if s.opsService != nil {
		if loaded, err := s.opsService.GetOpsAlertRuntimeSettings(ctx); err == nil && loaded != nil {
			runtimeCfg = loaded
		}
	}

	if !s.tryAcquireLeaderLease(ctx, runtimeCfg.DistributedLock, interval) {
		return
	}

	startedAt := time.Now().UTC()
	runAt := startedAt

	rules, err := s.opsRepo.ListAlertRules(ctx)
	if err != nil {
		s.releaseLeaderLease()
		s.recordHeartbeatError(runAt, time.Since(startedAt), err)
		logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] list rules failed: %v", err)
		return
	}

	rulesTotal := len(rules)
	rulesEnabled := 0
	rulesEvaluated := 0
	eventsCreated := 0
	eventsResolved := 0
	emailsSent := 0

	now := time.Now().UTC()
	safeEnd := now.Truncate(time.Minute)
	if safeEnd.IsZero() {
		safeEnd = now
	}

	systemMetrics, _ := s.opsRepo.GetLatestSystemMetrics(ctx, 1)

	// Cleanup stale state for removed rules.
	s.pruneRuleStates(rules)

	evalCache := &opsEvalRoundCache{}
	for _, rule := range rules {
		if rule == nil || !rule.Enabled || rule.ID <= 0 {
			continue
		}
		rulesEnabled++

		scopePlatform, scopeGroupID, scopeRegion := parseOpsAlertRuleScope(rule.Filters)

		windowMinutes := rule.WindowMinutes
		if windowMinutes <= 0 {
			windowMinutes = 1
		}
		windowStart := safeEnd.Add(-time.Duration(windowMinutes) * time.Minute)
		windowEnd := safeEnd

		metricValue, ok := s.computeRuleMetric(ctx, rule, systemMetrics, windowStart, windowEnd, scopePlatform, scopeGroupID, evalCache)
		if !ok {
			s.resetRuleState(rule.ID, now)
			continue
		}
		rulesEvaluated++

		breachedNow := compareMetric(metricValue, rule.Operator, rule.Threshold)
		required := requiredSustainedBreaches(rule.SustainedMinutes, interval)
		consecutive := s.updateRuleBreaches(rule.ID, now, interval, breachedNow)

		activeEvent, err := s.opsRepo.GetActiveAlertEvent(ctx, rule.ID)
		if err != nil {
			logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] get active event failed (rule=%d): %v", rule.ID, err)
			continue
		}

		if breachedNow && consecutive >= required {
			if activeEvent != nil {
				continue
			}

			// Scoped silencing: if a matching silence exists, skip creating a firing event.
			if s.opsService != nil {
				platform := strings.TrimSpace(scopePlatform)
				region := scopeRegion
				if platform != "" {
					if ok, err := s.opsService.IsAlertSilenced(ctx, rule.ID, platform, scopeGroupID, region, now); err == nil && ok {
						continue
					}
				}
			}

			latestEvent, err := s.opsRepo.GetLatestAlertEvent(ctx, rule.ID)
			if err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] get latest event failed (rule=%d): %v", rule.ID, err)
				continue
			}
			if latestEvent != nil && rule.CooldownMinutes > 0 {
				cooldown := time.Duration(rule.CooldownMinutes) * time.Minute
				if now.Sub(latestEvent.FiredAt) < cooldown {
					continue
				}
			}

			// Firing-only enrichment: bounded top-3 unpriced (model, group) summary.
			// Never executed on healthy ticks, active alerts, silenced rules, or cooldowns.
			if isBillingZeroCostMetricType(rule.MetricType) {
				s.enrichZeroCostFiringMetricDetail(ctx, rule.ID, windowStart, windowEnd, scopeGroupID)
			}

			firedEvent := &OpsAlertEvent{
				RuleID:         rule.ID,
				Severity:       strings.TrimSpace(rule.Severity),
				Status:         OpsAlertStatusFiring,
				Title:          fmt.Sprintf("%s: %s", strings.TrimSpace(rule.Severity), strings.TrimSpace(rule.Name)),
				Description:    buildOpsAlertDescriptionWithDetail(rule, metricValue, windowMinutes, scopePlatform, scopeGroupID, s.takeMetricDetail(rule.ID)),
				MetricValue:    float64Ptr(metricValue),
				ThresholdValue: float64Ptr(rule.Threshold),
				Dimensions:     buildOpsAlertDimensions(scopePlatform, scopeGroupID),
				FiredAt:        now,
				CreatedAt:      now,
			}

			created, err := s.opsRepo.CreateAlertEvent(ctx, firedEvent)
			if err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] create event failed (rule=%d): %v", rule.ID, err)
				continue
			}

			eventsCreated++
			if created != nil && created.ID > 0 {
				if s.maybeSendAlertEmail(ctx, runtimeCfg, rule, created) {
					emailsSent++
				}
			}
			continue
		}

		// Not breached: resolve active event if present.
		if activeEvent != nil {
			resolvedAt := now
			if err := s.opsRepo.UpdateAlertEventStatus(ctx, activeEvent.ID, OpsAlertStatusResolved, &resolvedAt); err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] resolve event failed (event=%d): %v", activeEvent.ID, err)
			} else {
				eventsResolved++
			}
		}
	}

	result := truncateString(fmt.Sprintf("rules=%d enabled=%d evaluated=%d created=%d resolved=%d emails_sent=%d", rulesTotal, rulesEnabled, rulesEvaluated, eventsCreated, eventsResolved, emailsSent), 2048)
	s.recordHeartbeatSuccess(runAt, time.Since(startedAt), result)
}

func (s *OpsAlertEvaluatorService) pruneRuleStates(rules []*OpsAlertRule) {
	s.mu.Lock()
	defer s.mu.Unlock()

	live := map[int64]struct{}{}
	for _, r := range rules {
		if r != nil && r.ID > 0 {
			live[r.ID] = struct{}{}
		}
	}
	for id := range s.ruleStates {
		if _, ok := live[id]; !ok {
			delete(s.ruleStates, id)
			delete(s.metricDetails, id)
		}
	}
}

func (s *OpsAlertEvaluatorService) setMetricDetail(ruleID int64, detail string) {
	if s == nil || ruleID <= 0 {
		return
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.metricDetails == nil {
		s.metricDetails = map[int64]string{}
	}
	s.metricDetails[ruleID] = detail
}

// takeMetricDetail 取出并清空本轮指标的口径提示，保证只用于当次事件。
func (s *OpsAlertEvaluatorService) takeMetricDetail(ruleID int64) string {
	if s == nil || ruleID <= 0 {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	detail := s.metricDetails[ruleID]
	delete(s.metricDetails, ruleID)
	return detail
}

func (s *OpsAlertEvaluatorService) resetRuleState(ruleID int64, now time.Time) {
	if ruleID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.ruleStates[ruleID]
	if !ok {
		state = &opsAlertRuleState{}
		s.ruleStates[ruleID] = state
	}
	state.LastEvaluatedAt = now
	state.ConsecutiveBreaches = 0
	// 指标不可用（查询失败/窗口非法）时不保留旧口径提示，避免事件文案串味。
	delete(s.metricDetails, ruleID)
}

func (s *OpsAlertEvaluatorService) updateRuleBreaches(ruleID int64, now time.Time, interval time.Duration, breached bool) int {
	if ruleID <= 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	state, ok := s.ruleStates[ruleID]
	if !ok {
		state = &opsAlertRuleState{}
		s.ruleStates[ruleID] = state
	}

	if !state.LastEvaluatedAt.IsZero() && interval > 0 {
		if now.Sub(state.LastEvaluatedAt) > interval*2 {
			state.ConsecutiveBreaches = 0
		}
	}

	state.LastEvaluatedAt = now
	if breached {
		state.ConsecutiveBreaches++
	} else {
		state.ConsecutiveBreaches = 0
	}
	return state.ConsecutiveBreaches
}

func requiredSustainedBreaches(sustainedMinutes int, interval time.Duration) int {
	if sustainedMinutes <= 0 {
		return 1
	}
	if interval <= 0 {
		return sustainedMinutes
	}
	required := int(math.Ceil(float64(sustainedMinutes*60) / interval.Seconds()))
	if required < 1 {
		return 1
	}
	return required
}

func parseOpsAlertRuleScope(filters map[string]any) (platform string, groupID *int64, region *string) {
	if filters == nil {
		return "", nil, nil
	}
	if v, ok := filters["platform"]; ok {
		if s, ok := v.(string); ok {
			platform = strings.TrimSpace(s)
		}
	}
	if v, ok := filters["group_id"]; ok {
		switch t := v.(type) {
		case float64:
			if t > 0 {
				id := int64(t)
				groupID = &id
			}
		case int64:
			if t > 0 {
				id := t
				groupID = &id
			}
		case int:
			if t > 0 {
				id := int64(t)
				groupID = &id
			}
		case string:
			n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
			if err == nil && n > 0 {
				groupID = &n
			}
		}
	}
	if v, ok := filters["region"]; ok {
		if s, ok := v.(string); ok {
			vv := strings.TrimSpace(s)
			if vv != "" {
				region = &vv
			}
		}
	}
	return platform, groupID, region
}

func (s *OpsAlertEvaluatorService) computeRuleMetric(
	ctx context.Context,
	rule *OpsAlertRule,
	systemMetrics *OpsSystemMetricsSnapshot,
	start time.Time,
	end time.Time,
	platform string,
	groupID *int64,
	evalCaches ...*opsEvalRoundCache,
) (float64, bool) {
	var evalCache *opsEvalRoundCache
	if len(evalCaches) > 0 {
		evalCache = evalCaches[0]
	}
	if rule == nil {
		return 0, false
	}
	// 延迟分位数指标：读 usage_logs / 1m rollup 做分位数，窗口封顶并单轮同窗复用。
	switch strings.TrimSpace(rule.MetricType) {
	case OpsMetricP95LatencyMs, OpsMetricP99LatencyMs,
		OpsMetricP95FirstTokenMs, OpsMetricP99FirstTokenMs:
		return s.computeLatencyPercentileMetric(ctx, rule, start, end, platform, groupID, evalCache)
	}

	// 部署一致性指标：读主机层脚本写出的状态文件，同样只读。
	switch strings.TrimSpace(rule.MetricType) {
	case OpsMetricDeployVersionMismatch, OpsMetricDeployCheckAgeSeconds:
		return s.computeDeployCheckMetric(rule)
	}

	// 计费看门狗指标：只读聚合，先于其它分支处理（它们走仓储查询而不是
	// dashboard overview）。
	switch strings.TrimSpace(rule.MetricType) {
	case OpsMetricBillingZeroCostRequests,
		OpsMetricBillingZeroCostRatio,
		OpsMetricBillingNegativeBalanceUsers,
		OpsMetricBillingCostSpikeRatio,
		OpsMetricBillingStuckHolds,
		OpsMetricBillingZeroCostRequestsDelta,
		OpsMetricBillingNegativeBalanceUsersDelta:
		return s.computeBillingAnomalyMetricWithCache(ctx, rule, start, end, evalCache)
	}

	// 5xx 分源计数/比率指标：gateway_5xx / gateway_5xx_rate 只统计网关自产，
	// upstream_5xx 统计上游透传（渠道健康趋势），均复用单轮缓存。
	if isOpsError5xxMetricType(rule.MetricType) {
		return s.computeError5xxMetric(ctx, rule, start, end, platform, groupID, evalCache)
	}

	switch strings.TrimSpace(rule.MetricType) {
	case "cpu_usage_percent":
		if systemMetrics != nil && systemMetrics.CPUUsagePercent != nil {
			return *systemMetrics.CPUUsagePercent, true
		}
		return 0, false
	case "memory_usage_percent":
		if systemMetrics != nil && systemMetrics.MemoryUsagePercent != nil {
			return *systemMetrics.MemoryUsagePercent, true
		}
		return 0, false
	case "concurrency_queue_depth":
		if systemMetrics != nil && systemMetrics.ConcurrencyQueueDepth != nil {
			return float64(*systemMetrics.ConcurrencyQueueDepth), true
		}
		return 0, false
	case "group_available_accounts":
		if groupID == nil || *groupID <= 0 {
			return 0, false
		}
		if s == nil || s.opsService == nil {
			return 0, false
		}
		availability, err := s.opsService.GetAccountAvailability(ctx, platform, groupID)
		if err != nil || availability == nil {
			return 0, false
		}
		if availability.Group == nil {
			return 0, true
		}
		return float64(availability.Group.AvailableCount), true
	case "group_available_ratio":
		if groupID == nil || *groupID <= 0 {
			return 0, false
		}
		if s == nil || s.opsService == nil {
			return 0, false
		}
		availability, err := s.opsService.GetAccountAvailability(ctx, platform, groupID)
		if err != nil || availability == nil {
			return 0, false
		}
		return computeGroupAvailableRatio(availability.Group), true
	case "account_rate_limited_count":
		if s == nil || s.opsService == nil {
			return 0, false
		}
		availability, err := s.opsService.GetAccountAvailability(ctx, platform, groupID)
		if err != nil || availability == nil {
			return 0, false
		}
		return float64(countAccountsByCondition(availability.Accounts, func(acc *AccountAvailability) bool {
			return acc.IsRateLimited
		})), true
	case "account_error_count":
		if s == nil || s.opsService == nil {
			return 0, false
		}
		availability, err := s.opsService.GetAccountAvailability(ctx, platform, groupID)
		if err != nil || availability == nil {
			return 0, false
		}
		return float64(countAccountsByCondition(availability.Accounts, func(acc *AccountAvailability) bool {
			return acc.HasError && acc.TempUnschedulableUntil == nil
		})), true
	case "account_temp_unscheduled_count":
		if s == nil || s.opsService == nil {
			return 0, false
		}
		availability, err := s.opsService.GetAccountAvailability(ctx, platform, groupID)
		if err != nil || availability == nil {
			return 0, false
		}
		now := time.Now().UTC()
		return float64(countAccountsByCondition(availability.Accounts, func(acc *AccountAvailability) bool {
			return acc.TempUnschedulableUntil != nil && now.Before(*acc.TempUnschedulableUntil)
		})), true
	case "group_rate_limit_ratio":
		if groupID == nil || *groupID <= 0 {
			return 0, false
		}
		if s == nil || s.opsService == nil {
			return 0, false
		}
		availability, err := s.opsService.GetAccountAvailability(ctx, platform, groupID)
		if err != nil || availability == nil {
			return 0, false
		}
		if availability.Group == nil || availability.Group.TotalAccounts <= 0 {
			return 0, true
		}
		return (float64(availability.Group.RateLimitCount) / float64(availability.Group.TotalAccounts)) * 100, true
	case "account_error_ratio":
		if s == nil || s.opsService == nil {
			return 0, false
		}
		availability, err := s.opsService.GetAccountAvailability(ctx, platform, groupID)
		if err != nil || availability == nil {
			return 0, false
		}
		total := int64(len(availability.Accounts))
		if total <= 0 {
			return 0, true
		}
		errorCount := countAccountsByCondition(availability.Accounts, func(acc *AccountAvailability) bool {
			return acc.HasError && acc.TempUnschedulableUntil == nil
		})
		return (float64(errorCount) / float64(total)) * 100, true
	case "overload_account_count":
		if s == nil || s.opsService == nil {
			return 0, false
		}
		availability, err := s.opsService.GetAccountAvailability(ctx, platform, groupID)
		if err != nil || availability == nil {
			return 0, false
		}
		return float64(countAccountsByCondition(availability.Accounts, func(acc *AccountAvailability) bool {
			return acc.IsOverloaded
		})), true
	case "proxy_expired_count":
		if s == nil || s.proxyRepo == nil {
			return 0, false
		}
		n, err := s.proxyRepo.CountExpired(ctx)
		if err != nil {
			return 0, false
		}
		return float64(n), true
	case "proxy_expiring_soon_count":
		if s == nil || s.proxyRepo == nil {
			return 0, false
		}
		n, err := s.proxyRepo.CountExpiringSoon(ctx, time.Now())
		if err != nil {
			return 0, false
		}
		return float64(n), true
	}

	overview, err := s.getDashboardOverviewCached(ctx, start, end, platform, groupID, evalCache)
	if err != nil {
		return 0, false
	}
	if overview == nil {
		return 0, false
	}

	switch strings.TrimSpace(rule.MetricType) {
	case "success_rate":
		if overview.RequestCountSLA <= 0 {
			return 0, false
		}
		return overview.SLA * 100, true
	case "error_rate":
		if overview.RequestCountSLA <= 0 {
			return 0, false
		}
		return overview.ErrorRate * 100, true
	case "upstream_error_rate":
		if overview.RequestCountSLA <= 0 {
			return 0, false
		}
		return overview.UpstreamErrorRate * 100, true
	default:
		return 0, false
	}
}

func (s *OpsAlertEvaluatorService) getDashboardOverviewCached(
	ctx context.Context,
	start, end time.Time,
	platform string,
	groupID *int64,
	cache *opsEvalRoundCache,
) (*OpsDashboardOverview, error) {
	if cache != nil {
		key := makeOpsWindowScopeKey(start, end, platform, groupID)
		if cached, ok := cache.overviews[key]; ok {
			return cached.overview, cached.err
		}
		overview, err := s.opsRepo.GetDashboardOverview(ctx, &OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			Platform:  platform,
			GroupID:   groupID,
			QueryMode: OpsQueryModeAuto,
		})
		if cache.overviews == nil {
			cache.overviews = make(map[opsWindowScopeKey]opsDashboardOverviewResult, 4)
		}
		cache.overviews[key] = opsDashboardOverviewResult{overview: overview, err: err}
		return overview, err
	}
	return s.opsRepo.GetDashboardOverview(ctx, &OpsDashboardFilter{
		StartTime: start,
		EndTime:   end,
		Platform:  platform,
		GroupID:   groupID,
		QueryMode: OpsQueryModeAuto,
	})
}

func (s *OpsAlertEvaluatorService) getError5xxBucketsCached(
	ctx context.Context,
	start, end time.Time,
	bucketSeconds int,
	platform string,
	groupID *int64,
	cache *opsEvalRoundCache,
) ([]*OpsError5xxBucket, error) {
	if cache != nil {
		key := opsError5xxCacheKey{
			scope:         makeOpsWindowScopeKey(start, end, platform, groupID),
			bucketSeconds: bucketSeconds,
		}
		if cached, ok := cache.error5xx[key]; ok {
			return cached.buckets, cached.err
		}
		buckets, err := s.opsRepo.CountErrorLogs5xxBySource(ctx, start, end, bucketSeconds, platform, groupID)
		if cache.error5xx == nil {
			cache.error5xx = make(map[opsError5xxCacheKey]opsError5xxBucketsResult, 4)
		}
		cache.error5xx[key] = opsError5xxBucketsResult{buckets: buckets, err: err}
		return buckets, err
	}
	return s.opsRepo.CountErrorLogs5xxBySource(ctx, start, end, bucketSeconds, platform, groupID)
}

func (s *OpsAlertEvaluatorService) getLatencyPercentilesCached(
	ctx context.Context,
	start, end time.Time,
	platform string,
	groupID *int64,
	mode OpsQueryMode,
	cache *opsEvalRoundCache,
) (*OpsLatencyPercentiles, error) {
	if cache != nil {
		key := opsLatencyCacheKey{
			scope:     makeOpsWindowScopeKey(start, end, platform, groupID),
			queryMode: mode,
		}
		if cached, ok := cache.latencies[key]; ok {
			return cached.percentiles, cached.err
		}
		percentiles, err := s.opsRepo.GetLatencyPercentiles(ctx, &OpsDashboardFilter{
			StartTime: start,
			EndTime:   end,
			Platform:  platform,
			GroupID:   groupID,
			QueryMode: mode,
		}, start, end)
		if cache.latencies == nil {
			cache.latencies = make(map[opsLatencyCacheKey]opsLatencyPercentilesResult, 4)
		}
		cache.latencies[key] = opsLatencyPercentilesResult{percentiles: percentiles, err: err}
		return percentiles, err
	}
	return s.opsRepo.GetLatencyPercentiles(ctx, &OpsDashboardFilter{
		StartTime: start,
		EndTime:   end,
		Platform:  platform,
		GroupID:   groupID,
		QueryMode: mode,
	}, start, end)
}

// computeError5xxMetric 计算 5xx 分源指标（只读聚合）。
//
// 指标定义：
//   - gateway_5xx：窗口内 status_code>=500 且 error_source<>upstream_http 的条数；
//   - gateway_5xx_rate：gateway_5xx / (success_count + error_count_sla) * 100（带低样本护栏）；
//   - upstream_5xx：窗口内 status_code>=500 且 error_source=upstream_http 的条数；
//   - upstream_5xx_spike_ratio：当前 5 分钟桶上游 5xx / 前 30 分钟中位数的倍数。
//
// 评估器有 45s 预算，这里对窗口做封顶；桶数上限防止规则被配成超大窗口。
func (s *OpsAlertEvaluatorService) computeError5xxMetric(
	ctx context.Context,
	rule *OpsAlertRule,
	start, end time.Time,
	platform string,
	groupID *int64,
	evalCache *opsEvalRoundCache,
) (float64, bool) {
	if s == nil || s.opsRepo == nil || rule == nil {
		return 0, false
	}
	if !end.After(start) {
		return 0, false
	}

	metricType := strings.TrimSpace(rule.MetricType)
	bucketSeconds := int(end.Sub(start).Seconds())
	bucketCount := 1
	if metricType == OpsMetricUpstream5xxSpike {
		bucketSeconds = opsError5xxSpikeBucketSeconds
		bucketCount = 1 + opsError5xxSpikeBaselineBucket
	} else {
		// 计数/比率指标：整个规则窗口作为一个桶；窗口过大时按上限截断（保留最近一段）。
		if end.Sub(start) > opsError5xxMaxWindow {
			start = end.Add(-opsError5xxMaxWindow)
			bucketSeconds = int(end.Sub(start).Seconds())
		}
	}

	if bucketSeconds < opsError5xxMinBucketSecond {
		return 0, false
	}
	if bucketCount <= 0 {
		return 0, false
	}
	if bucketCount > opsError5xxMaxBuckets {
		bucketCount = opsError5xxMaxBuckets
	}
	rangeStart := end.Add(-time.Duration(bucketCount*bucketSeconds) * time.Second)

	if metricType == OpsMetricGateway5xxRate {
		var (
			samples  int64
			gateway  int64
			upstream int64
		)
		if rateReader, ok := s.opsRepo.(OpsGateway5xxRateReader); ok {
			snap, err := s.getGateway5xxRateSnapshotCached(ctx, rateReader, rangeStart, end, platform, groupID, evalCache)
			if err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator",
					"[OpsAlertEvaluator] gateway_5xx_rate snapshot query failed: %v", err)
				return 0, false
			}
			if snap == nil {
				return 0, false
			}
			samples = snap.RequestCountSLA
			gateway = snap.Gateway5xx
			upstream = snap.Upstream5xx
		} else {
			overview, err := s.getDashboardOverviewCached(ctx, rangeStart, end, platform, groupID, evalCache)
			if err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator",
					"[OpsAlertEvaluator] gateway_5xx_rate overview query failed: %v", err)
				return 0, false
			}
			buckets, err := s.getError5xxBucketsCached(ctx, rangeStart, end, bucketSeconds, platform, groupID, evalCache)
			if err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator",
					"[OpsAlertEvaluator] 5xx source split query failed (metric=%q): %v", metricType, err)
				return 0, false
			}
			for _, bucket := range buckets {
				if bucket != nil {
					gateway += bucket.Gateway5xx
					upstream += bucket.Upstream5xx
				}
			}
			samples = opsOverviewSLASampleCount(overview)
		}
		if samples < opsGateway5xxRateMinSamples {
			// 低样本窗口（< 50）不基于高噪声比例触发告警，但若网关自产 5xx 已归零
			// （如切流止血、故障恢复或夜间低流量）且 0 不会命中上限规则，则返回 0%
			// 使已处于 firing 的告警正常自动恢复，避免永远卡在 firing。
			op := strings.TrimSpace(rule.Operator)
			if gateway == 0 && (op == ">" || op == ">=") && !compareMetric(0, op, rule.Threshold) {
				s.setMetricDetail(rule.ID, opsGateway5xxRateMetricDetailCounts(gateway, upstream, samples, 0))
				return 0, true
			}
			return 0, false
		}
		rate, ok := computeGateway5xxRate(gateway, samples)
		if !ok {
			return 0, false
		}
		s.setMetricDetail(rule.ID, opsGateway5xxRateMetricDetailCounts(gateway, upstream, samples, rate))
		return rate, true
	}

	buckets, err := s.getError5xxBucketsCached(ctx, rangeStart, end, bucketSeconds, platform, groupID, evalCache)
	if err != nil {
		logger.LegacyPrintf("service.ops_alert_evaluator",
			"[OpsAlertEvaluator] 5xx source split query failed (metric=%q): %v", metricType, err)
		return 0, false
	}

	value, ok := opsError5xxMetricValue(metricType, buckets)
	if !ok {
		return 0, false
	}
	// 口径提示随事件文案落库，区分「网关自身 5xx」与「上游 503 透传」。
	s.setMetricDetail(rule.ID, opsError5xxMetricDetail(metricType, buckets))
	return value, true
}

func (s *OpsAlertEvaluatorService) getGateway5xxRateSnapshotCached(
	ctx context.Context,
	reader OpsGateway5xxRateReader,
	start, end time.Time,
	platform string,
	groupID *int64,
	cache *opsEvalRoundCache,
) (*OpsGateway5xxRateSnapshot, error) {
	if cache != nil {
		key := makeOpsWindowScopeKey(start, end, platform, groupID)
		if cached, ok := cache.gateway5xxRates[key]; ok {
			return cached.snapshot, cached.err
		}
		snap, err := reader.GetGateway5xxRateSnapshot(ctx, start, end, platform, groupID)
		if cache.gateway5xxRates == nil {
			cache.gateway5xxRates = make(map[opsWindowScopeKey]opsGateway5xxRateResult, 4)
		}
		cache.gateway5xxRates[key] = opsGateway5xxRateResult{snapshot: snap, err: err}
		return snap, err
	}
	return reader.GetGateway5xxRateSnapshot(ctx, start, end, platform, groupID)
}

// computeBillingAnomalyMetricWithCache 计算计费看门狗指标。
//
// 只读：底层仓储只做 SELECT 聚合，不写余额、不写预扣、不写用量。
// 窗口上限由 opsBillingMetricMaxWindow 兜底，避免规则里配了一个超大 window
// 就把评估器 45s 的预算吃光、连带其它规则一起超时。
func (s *OpsAlertEvaluatorService) computeBillingAnomalyMetricWithCache(
	ctx context.Context,
	rule *OpsAlertRule,
	start, end time.Time,
	billingCache *opsEvalRoundCache,
) (float64, bool) {
	if s == nil || s.opsRepo == nil || rule == nil {
		return 0, false
	}
	if !end.After(start) {
		return 0, false
	}

	metricType := strings.TrimSpace(rule.MetricType)
	// 存量指标不依赖 usage_logs；若仓储支持窄接口，直接查轻表并在本轮内复用。
	if stockReader, ok := s.opsRepo.(OpsBillingStockReader); ok {
		switch metricType {
		case OpsMetricBillingNegativeBalanceUsers:
			negUsers, err := s.getBillingNegativeBalanceUsers(ctx, stockReader, billingCache)
			if err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator",
					"[OpsAlertEvaluator] billing negative balance users failed (metric=%q): %v", rule.MetricType, err)
				return 0, false
			}
			return float64(negUsers), true
		case OpsMetricBillingNegativeBalanceUsersDelta:
			negUsers, err := s.getBillingNegativeBalanceUsers(ctx, stockReader, billingCache)
			if err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator",
					"[OpsAlertEvaluator] billing negative balance users failed (metric=%q): %v", rule.MetricType, err)
				return 0, false
			}
			return s.negativeBalanceUserDelta(ctx, negUsers)
		case OpsMetricBillingStuckHolds:
			stuckHolds, err := s.getBillingStuckHolds(ctx, stockReader, billingCache)
			if err != nil {
				logger.LegacyPrintf("service.ops_alert_evaluator",
					"[OpsAlertEvaluator] billing stuck holds failed (metric=%q): %v", rule.MetricType, err)
				return 0, false
			}
			return float64(stuckHolds), true
		}
	}

	if end.Sub(start) > opsBillingMetricMaxWindow {
		start = end.Add(-opsBillingMetricMaxWindow)
		logger.LegacyPrintf("service.ops_alert_evaluator",
			"[OpsAlertEvaluator] billing metric %q window clamped to %s", rule.MetricType, opsBillingMetricMaxWindow)
	}

	snapshot, err := s.getBillingAnomalySnapshot(ctx, start, end, billingCache)
	if err != nil {
		logger.LegacyPrintf("service.ops_alert_evaluator",
			"[OpsAlertEvaluator] billing anomaly snapshot failed (metric=%q): %v", rule.MetricType, err)
		return 0, false
	}
	if snapshot == nil {
		return 0, false
	}

	switch metricType {
	case OpsMetricBillingZeroCostRequests:
		return float64(snapshot.ZeroCostRequests), true
	case OpsMetricBillingZeroCostRatio:
		// 分母为 0 表示本窗没有任何计费用量，比例无意义，不触发。
		if snapshot.MeteredRequests <= 0 {
			return 0, false
		}
		return snapshot.ZeroCostRatio(), true
	case OpsMetricBillingNegativeBalanceUsers:
		return float64(snapshot.NegativeBalanceUsers), true
	case OpsMetricBillingStuckHolds:
		return float64(snapshot.StuckHolds), true
	case OpsMetricBillingCostSpikeRatio:
		// 上一窗没有基线时不可用，避免把「上一窗恰好没流量」误报成费用暴涨。
		return snapshot.CostSpikeRatio()
	case OpsMetricBillingZeroCostRequestsDelta:
		// 稳态下约为 0。绝对量长期非零（未定价模型），只有突增才值得报警。
		return snapshot.ZeroCostRequestDelta(), true
	case OpsMetricBillingNegativeBalanceUsersDelta:
		return s.negativeBalanceUserDelta(ctx, snapshot.NegativeBalanceUsers)
	}
	return 0, false
}

func isBillingZeroCostMetricType(metricType string) bool {
	switch strings.TrimSpace(metricType) {
	case OpsMetricBillingZeroCostRequests,
		OpsMetricBillingZeroCostRatio,
		OpsMetricBillingZeroCostRequestsDelta:
		return true
	default:
		return false
	}
}

func (s *OpsAlertEvaluatorService) enrichZeroCostFiringMetricDetail(ctx context.Context, ruleID int64, start, end time.Time, groupID *int64) {
	if s == nil || s.opsRepo == nil || ruleID <= 0 {
		return
	}
	reader, ok := s.opsRepo.(OpsBillingZeroCostSummaryReader)
	if !ok || reader == nil {
		return
	}
	if end.Sub(start) > opsBillingMetricMaxWindow {
		start = end.Add(-opsBillingMetricMaxWindow)
	}
	items, err := reader.GetTopZeroCostModels(ctx, start, end, groupID, 3)
	if err != nil {
		logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] top zero-cost summary failed (rule=%d): %v", ruleID, err)
		return
	}
	if len(items) == 0 {
		return
	}
	parts := make([]string, 0, len(items))
	for _, it := range items {
		model := strings.TrimSpace(it.Model)
		if model == "" {
			model = "(unknown)"
		}
		parts = append(parts, fmt.Sprintf("%s(group=%d):%d", model, it.GroupID, it.Count))
	}
	s.setMetricDetail(ruleID, "top_unpriced="+strings.Join(parts, ", "))
}

func (s *OpsAlertEvaluatorService) getBillingAnomalySnapshot(
	ctx context.Context,
	start, end time.Time,
	cache *opsEvalRoundCache,
) (*BillingAnomalySnapshot, error) {
	if cache != nil {
		key := opsBillingWindowKey{startUnix: start.Unix(), endUnix: end.Unix()}
		if cached, ok := cache.snapshots[key]; ok {
			return cached.snapshot, cached.err
		}
		snapshot, err := s.opsRepo.GetBillingAnomalySnapshot(ctx, start, end)
		if cache.snapshots == nil {
			cache.snapshots = make(map[opsBillingWindowKey]opsBillingSnapshotResult, 4)
		}
		cache.snapshots[key] = opsBillingSnapshotResult{snapshot: snapshot, err: err}
		return snapshot, err
	}
	return s.opsRepo.GetBillingAnomalySnapshot(ctx, start, end)
}

func (s *OpsAlertEvaluatorService) getBillingNegativeBalanceUsers(
	ctx context.Context,
	reader OpsBillingStockReader,
	cache *opsEvalRoundCache,
) (int64, error) {
	if cache != nil && cache.negBalanceLoaded {
		return cache.negBalance.val, cache.negBalance.err
	}
	val, err := reader.GetBillingNegativeBalanceUsers(ctx)
	if cache != nil {
		cache.negBalanceLoaded = true
		cache.negBalance = opsBillingInt64Result{val: val, err: err}
	}
	return val, err
}

func (s *OpsAlertEvaluatorService) getBillingStuckHolds(
	ctx context.Context,
	reader OpsBillingStockReader,
	cache *opsEvalRoundCache,
) (int64, error) {
	if cache != nil && cache.stuckHoldsLoaded {
		return cache.stuckHolds.val, cache.stuckHolds.err
	}
	val, err := reader.GetBillingStuckHolds(ctx)
	if cache != nil {
		cache.stuckHoldsLoaded = true
		cache.stuckHolds = opsBillingInt64Result{val: val, err: err}
	}
	return val, err
}

// 负余额用户数是存量指标，没有「上一个窗口」可比，所以把基线放 Redis。
// TTL 到期后自动重置，因此它回答的是「最近一个 TTL 周期内新增了多少」。
const (
	negativeBalanceBaselineKey = "ops:billing:negative_balance_users:baseline"
	negativeBalanceBaselineTTL = time.Hour
)

// negativeBalanceUserDelta 返回负余额用户数相对基线的增量。
//
// 基线不存在时只负责建立基线并返回「不可用」——第一次运行不告警，
// 否则每次 Redis 重启/过期都会立刻误报一次（基数有 1000+）。
func (s *OpsAlertEvaluatorService) negativeBalanceUserDelta(ctx context.Context, current int64) (float64, bool) {
	if s == nil || s.redisClient == nil {
		return 0, false
	}
	created, err := s.redisClient.SetNX(ctx, negativeBalanceBaselineKey,
		strconv.FormatInt(current, 10), negativeBalanceBaselineTTL).Result()
	if err != nil {
		logger.LegacyPrintf("service.ops_alert_evaluator",
			"[OpsAlertEvaluator] negative balance baseline unavailable: %v", err)
		return 0, false
	}
	if created {
		return 0, false
	}
	raw, err := s.redisClient.Get(ctx, negativeBalanceBaselineKey).Result()
	if err != nil {
		return 0, false
	}
	base, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, false
	}
	return float64(current - base), true
}

// computeDeployCheckMetric 计算部署一致性指标。
//
// 数据来自主机层 systemd timer 写出的状态文件（见 ops_deploy_check.go），
// 应用只读不写。为什么不由应用自己检测：进程看不到自己的 systemd 单元名，
// 沙箱也读不到单元文件，而「单元名与实际运行的二进制不符」正是要抓的故障。
func (s *OpsAlertEvaluatorService) computeDeployCheckMetric(rule *OpsAlertRule) (float64, bool) {
	if s == nil || rule == nil {
		return 0, false
	}

	// 路径来自默认值或 SUB2API_DEPLOY_CHECK_STATUS_FILE（见 ops_deploy_check.go）。
	// 该字段仅供测试注入，生产恒为空。
	status, err := ReadDeployCheckStatus(s.deployStatusPathOverride)
	if err != nil {
		// 状态文件缺失/损坏：说明看门狗自己没在跑。此时不能把
		// 「版本不一致」报成 0（那等于看门狗死了却显示健康），
		// 交给 deploy_check_age_seconds 去告警。
		return 0, false
	}

	now := time.Now().UTC()
	switch strings.TrimSpace(rule.MetricType) {
	case OpsMetricDeployVersionMismatch:
		// 状态过旧不可信，不报「健康」也不报「异常」。
		if status.Stale(now) {
			return 0, false
		}
		if status.VersionMismatch {
			return 1, true
		}
		return 0, true
	case OpsMetricDeployCheckAgeSeconds:
		// 过旧也要能算出来——这正是这个指标的用途。
		return status.Age(now).Seconds(), true
	}
	return 0, false
}

// computeLatencyPercentileMetric 计算 p95/p99 延迟指标。
//
// 为什么不用现成的 `GetLatencyHistogram`：它的桶最大一档是无上界的 `2000ms+`，
// 无法判断 p99 是否超过 3000ms（规则 3 的阈值），所以那两条规则此前形同虚设。
// 这里走精确分位数的只读查询，窗口按 opsLatencyPercentileMaxWindow 封顶——
// 分位数需要对窗口内的行排序，而 usage_logs 有 80+ GB。
func (s *OpsAlertEvaluatorService) computeLatencyPercentileMetric(
	ctx context.Context,
	rule *OpsAlertRule,
	start, end time.Time,
	platform string,
	groupID *int64,
	evalCache *opsEvalRoundCache,
) (float64, bool) {
	if s == nil || s.opsRepo == nil || rule == nil {
		return 0, false
	}
	if !end.After(start) {
		return 0, false
	}
	if end.Sub(start) > opsLatencyPercentileMaxWindow {
		start = end.Add(-opsLatencyPercentileMaxWindow)
		logger.LegacyPrintf("service.ops_alert_evaluator",
			"[OpsAlertEvaluator] latency percentile %q window clamped to %s", rule.MetricType, opsLatencyPercentileMaxWindow)
	}

	percentiles, err := s.getLatencyPercentilesCached(ctx, start, end, platform, groupID, OpsQueryModeAuto, evalCache)
	if err != nil {
		logger.LegacyPrintf("service.ops_alert_evaluator",
			"[OpsAlertEvaluator] latency percentiles failed (metric=%q): %v", rule.MetricType, err)
		return 0, false
	}
	if percentiles == nil {
		return 0, false
	}

	value, lower, upper, ok := extractLatencyPercentileWithBounds(rule.MetricType, percentiles)
	if !ok {
		return 0, false
	}

	// Two-phase exact filter: when the rollup histogram bucket interval straddles
	// the rule threshold, fall back to OpsQueryModeRaw so alert decisions match
	// exact PostgreSQL PERCENTILE_CONT with zero false positives/negatives.
	if percentiles.Approximate && percentileBoundsStraddleRule(value, lower, upper, rule.Operator, rule.Threshold) {
		exact, exactErr := s.getLatencyPercentilesCached(ctx, start, end, platform, groupID, OpsQueryModeRaw, evalCache)
		if exactErr != nil {
			logger.LegacyPrintf("service.ops_alert_evaluator",
				"[OpsAlertEvaluator] exact latency percentiles fallback failed (metric=%q): %v", rule.MetricType, exactErr)
			return 0, false
		}
		exactVal, _, _, exactOK := extractLatencyPercentileWithBounds(rule.MetricType, exact)
		if !exactOK {
			return 0, false
		}
		return exactVal, true
	}

	return value, true
}

func extractLatencyPercentileWithBounds(metricType string, p *OpsLatencyPercentiles) (value, lower, upper float64, ok bool) {
	if p == nil {
		return 0, 0, 0, false
	}
	switch strings.TrimSpace(metricType) {
	case OpsMetricP95LatencyMs:
		if p.SampleCount <= 0 {
			return 0, 0, 0, false
		}
		return p.P95Ms, p.P95LowerMs, p.P95UpperMs, true
	case OpsMetricP99LatencyMs:
		if p.SampleCount <= 0 {
			return 0, 0, 0, false
		}
		return p.P99Ms, p.P99LowerMs, p.P99UpperMs, true
	case OpsMetricP95FirstTokenMs:
		if p.FirstTokenSampleCount <= 0 {
			return 0, 0, 0, false
		}
		return p.FirstTokenP95Ms, p.FirstTokenP95LowerMs, p.FirstTokenP95UpperMs, true
	case OpsMetricP99FirstTokenMs:
		if p.FirstTokenSampleCount <= 0 {
			return 0, 0, 0, false
		}
		return p.FirstTokenP99Ms, p.FirstTokenP99LowerMs, p.FirstTokenP99UpperMs, true
	default:
		return 0, 0, 0, false
	}
}

func percentileBoundsStraddleRule(value, lower, upper float64, operator string, threshold float64) bool {
	if math.IsNaN(value) || math.IsNaN(lower) || math.IsNaN(upper) || upper < lower {
		return true
	}
	if value < lower || value > upper {
		return true
	}
	switch strings.TrimSpace(operator) {
	case ">", ">=", "<", "<=":
		return compareMetric(lower, operator, threshold) != compareMetric(upper, operator, threshold)
	case "==", "!=":
		return lower <= threshold && threshold <= upper && lower < upper
	default:
		return false
	}
}

func compareMetric(value float64, operator string, threshold float64) bool {
	switch strings.TrimSpace(operator) {
	case ">":
		return value > threshold
	case ">=":
		return value >= threshold
	case "<":
		return value < threshold
	case "<=":
		return value <= threshold
	case "==":
		return value == threshold
	case "!=":
		return value != threshold
	default:
		return false
	}
}

func buildOpsAlertDimensions(platform string, groupID *int64) map[string]any {
	dims := map[string]any{}
	if strings.TrimSpace(platform) != "" {
		dims["platform"] = strings.TrimSpace(platform)
	}
	if groupID != nil && *groupID > 0 {
		dims["group_id"] = *groupID
	}
	if len(dims) == 0 {
		return nil
	}
	return dims
}

func buildOpsAlertDescription(rule *OpsAlertRule, value float64, windowMinutes int, platform string, groupID *int64) string {
	if rule == nil {
		return ""
	}
	scope := "overall"
	if strings.TrimSpace(platform) != "" {
		scope = fmt.Sprintf("platform=%s", strings.TrimSpace(platform))
	}
	if groupID != nil && *groupID > 0 {
		scope = fmt.Sprintf("%s group_id=%d", scope, *groupID)
	}
	if windowMinutes <= 0 {
		windowMinutes = 1
	}
	return fmt.Sprintf("%s %s %.2f (current %.2f) over last %dm (%s)",
		strings.TrimSpace(rule.MetricType),
		strings.TrimSpace(rule.Operator),
		rule.Threshold,
		value,
		windowMinutes,
		strings.TrimSpace(scope),
	)
}

// buildOpsAlertDescriptionWithDetail 在通用指标描述前拼上口径提示。
//
// 5xx 分源指标的 detail 以【网关自身 5xx】/【上游 503 透传】开头并带
// error_source 分布，值班人员先看到归属再看到数值。
func buildOpsAlertDescriptionWithDetail(rule *OpsAlertRule, value float64, windowMinutes int, platform string, groupID *int64, detail string) string {
	description := buildOpsAlertDescription(rule, value, windowMinutes, platform, groupID)
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return description
	}
	if description == "" {
		return detail
	}
	return detail + "；" + description
}

func (s *OpsAlertEvaluatorService) maybeSendAlertEmail(ctx context.Context, runtimeCfg *OpsAlertRuntimeSettings, rule *OpsAlertRule, event *OpsAlertEvent) bool {
	if s == nil || s.emailService == nil || s.opsService == nil || event == nil || rule == nil {
		return false
	}
	if event.EmailSent {
		return false
	}
	if !rule.NotifyEmail {
		return false
	}

	emailCfg, err := s.opsService.GetEmailNotificationConfig(ctx)
	if err != nil || emailCfg == nil || !emailCfg.Alert.Enabled {
		return false
	}

	if len(emailCfg.Alert.Recipients) == 0 {
		return false
	}
	if !shouldSendOpsAlertEmailByMinSeverity(strings.TrimSpace(emailCfg.Alert.MinSeverity), strings.TrimSpace(rule.Severity)) {
		return false
	}

	if runtimeCfg != nil && runtimeCfg.Silencing.Enabled {
		if isOpsAlertSilenced(time.Now().UTC(), rule, event, runtimeCfg.Silencing) {
			return false
		}
	}

	// Apply/update rate limiter.
	s.emailLimiter.SetLimit(emailCfg.Alert.RateLimitPerHour)

	subject := fmt.Sprintf("[Ops Alert][%s] %s", strings.TrimSpace(rule.Severity), strings.TrimSpace(rule.Name))
	body := buildOpsAlertEmailBody(rule, event)

	anySent := false
	cooldownScope := ""
	if rule != nil {
		if rule.ID > 0 {
			cooldownScope = fmt.Sprintf("rule:%d", rule.ID)
		} else {
			cooldownScope = strings.TrimSpace(rule.Name)
		}
	}
	for _, to := range emailCfg.Alert.Recipients {
		addr := strings.TrimSpace(to)
		if addr == "" {
			continue
		}
		if !s.emailLimiter.Allow(time.Now().UTC()) {
			continue
		}
		sent, err := sendTemplatedOrFallbackEmail(ctx, s.emailService, nil, NotificationEmailSendInput{
			Event:          NotificationEmailEventOpsAlert,
			RecipientEmail: addr,
			RecipientName:  email.EmailRecipientName(addr),
			SourceType:     "ops_alert",
			SourceID:       fmt.Sprintf("%d", event.ID),
			CooldownScope:  cooldownScope,
			Variables:      opsAlertEmailVariables(rule, event),
		}, email.TemplatedEmailFallback{
			LogMsg: "template ops alert email failed; falling back to built-in body",
			Build: func() (string, string) {
				return subject, body
			},
		})
		if err != nil {
			// Ignore per-recipient failures; continue best-effort.
			continue
		}
		if sent {
			anySent = true
		}
	}

	if anySent {
		_ = s.opsRepo.UpdateAlertEventEmailSent(context.Background(), event.ID, true)
	}
	return anySent
}

func opsAlertEmailVariables(rule *OpsAlertRule, event *OpsAlertEvent) map[string]string {
	variables := map[string]string{
		"rule_name":         "-",
		"severity":          "-",
		"alert_status":      "-",
		"metric_type":       "-",
		"operator":          "-",
		"metric_value":      "-",
		"threshold_value":   "-",
		"triggered_at":      time.Now().UTC().Format(time.RFC3339),
		"alert_description": "-",
	}
	if rule != nil {
		variables["rule_name"] = strings.TrimSpace(rule.Name)
		variables["severity"] = strings.TrimSpace(rule.Severity)
		variables["metric_type"] = strings.TrimSpace(rule.MetricType)
		variables["operator"] = strings.TrimSpace(rule.Operator)
		variables["threshold_value"] = fmt.Sprintf("%.2f", rule.Threshold)
		if strings.TrimSpace(rule.Description) != "" {
			variables["alert_description"] = strings.TrimSpace(rule.Description)
		}
	}
	if event != nil {
		variables["alert_status"] = strings.TrimSpace(event.Status)
		if event.MetricValue != nil {
			variables["metric_value"] = fmt.Sprintf("%.2f", *event.MetricValue)
		}
		if event.ThresholdValue != nil {
			variables["threshold_value"] = fmt.Sprintf("%.2f", *event.ThresholdValue)
		}
		if !event.FiredAt.IsZero() {
			variables["triggered_at"] = event.FiredAt.UTC().Format(time.RFC3339)
		}
		if strings.TrimSpace(event.Description) != "" {
			variables["alert_description"] = strings.TrimSpace(event.Description)
		}
	}
	return variables
}

func buildOpsAlertEmailBody(rule *OpsAlertRule, event *OpsAlertEvent) string {
	if rule == nil || event == nil {
		return ""
	}
	metric := strings.TrimSpace(rule.MetricType)
	value := "-"
	threshold := fmt.Sprintf("%.2f", rule.Threshold)
	if event.MetricValue != nil {
		value = fmt.Sprintf("%.2f", *event.MetricValue)
	}
	if event.ThresholdValue != nil {
		threshold = fmt.Sprintf("%.2f", *event.ThresholdValue)
	}
	return fmt.Sprintf(`
<h2>Ops Alert</h2>
<p><b>Rule</b>: %s</p>
<p><b>Severity</b>: %s</p>
<p><b>Status</b>: %s</p>
<p><b>Metric</b>: %s %s %s</p>
<p><b>Fired at</b>: %s</p>
<p><b>Description</b>: %s</p>
`,
		htmlEscape(rule.Name),
		htmlEscape(rule.Severity),
		htmlEscape(event.Status),
		htmlEscape(metric),
		htmlEscape(rule.Operator),
		htmlEscape(fmt.Sprintf("%s (threshold %s)", value, threshold)),
		event.FiredAt.Format(time.RFC3339),
		htmlEscape(event.Description),
	)
}

func shouldSendOpsAlertEmailByMinSeverity(minSeverity string, ruleSeverity string) bool {
	minSeverity = strings.ToLower(strings.TrimSpace(minSeverity))
	if minSeverity == "" {
		return true
	}

	eventLevel := opsEmailSeverityForOps(ruleSeverity)
	minLevel := strings.ToLower(minSeverity)

	rank := func(level string) int {
		switch level {
		case "critical":
			return 3
		case "warning":
			return 2
		case "info":
			return 1
		default:
			return 0
		}
	}
	return rank(eventLevel) >= rank(minLevel)
}

func opsEmailSeverityForOps(severity string) string {
	switch strings.ToUpper(strings.TrimSpace(severity)) {
	case "P0":
		return "critical"
	case "P1":
		return "warning"
	default:
		return "info"
	}
}

func isOpsAlertSilenced(now time.Time, rule *OpsAlertRule, event *OpsAlertEvent, silencing OpsAlertSilencingSettings) bool {
	if !silencing.Enabled {
		return false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.TrimSpace(silencing.GlobalUntilRFC3339) != "" {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(silencing.GlobalUntilRFC3339)); err == nil {
			if now.Before(t) {
				return true
			}
		}
	}

	for _, entry := range silencing.Entries {
		untilRaw := strings.TrimSpace(entry.UntilRFC3339)
		if untilRaw == "" {
			continue
		}
		until, err := time.Parse(time.RFC3339, untilRaw)
		if err != nil {
			continue
		}
		if now.After(until) {
			continue
		}
		if entry.RuleID != nil && rule != nil && rule.ID > 0 && *entry.RuleID != rule.ID {
			continue
		}
		if len(entry.Severities) > 0 {
			match := false
			for _, s := range entry.Severities {
				if strings.EqualFold(strings.TrimSpace(s), strings.TrimSpace(event.Severity)) || strings.EqualFold(strings.TrimSpace(s), strings.TrimSpace(rule.Severity)) {
					match = true
					break
				}
			}
			if !match {
				continue
			}
		}
		return true
	}

	return false
}

func opsAlertEvaluatorLockKey(lock OpsDistributedLockSettings) string {
	key := strings.TrimSpace(lock.Key)
	if key == "" {
		return opsAlertEvaluatorLeaderLockKey
	}
	return key
}

func opsAlertEvaluatorLeaseTTL(lock OpsDistributedLockSettings, interval time.Duration) time.Duration {
	ttl := time.Duration(lock.TTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = opsAlertEvaluatorLeaderLockTTL
	}
	if minByInterval := interval * 3; minByInterval > ttl {
		ttl = minByInterval
	}
	if minByTimeout := opsAlertEvaluatorTimeout + 15*time.Second; minByTimeout > ttl {
		ttl = minByTimeout
	}
	return ttl
}

// tryAcquireLeaderLease acquires or renews a sticky Redis leader lease so one
// replica runs alert evaluation continuously across intervals. Retaining the
// lease between ticks (instead of releasing on every exit) prevents staggered
// replicas from re-evaluating every few seconds AND preserves in-memory
// sustained-breach counters (`ruleStates`) on the active leader. The lease is
// released promptly on Stop() or expires automatically if the leader crashes.
func (s *OpsAlertEvaluatorService) tryAcquireLeaderLease(
	ctx context.Context,
	lock OpsDistributedLockSettings,
	interval time.Duration,
) bool {
	if !lock.Enabled {
		s.releaseLeaderLease()
		return true
	}
	if s.redisClient == nil {
		s.warnNoRedisOnce.Do(func() {
			logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] redis not configured; running without distributed lock")
		})
		return true
	}
	key := opsAlertEvaluatorLockKey(lock)
	ttl := opsAlertEvaluatorLeaseTTL(lock, interval)
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = opsAlertEvaluatorLeaderLockTTL.Milliseconds()
	}

	acquired, err := opsAlertEvaluatorAcquireLeaseScript.Run(ctx, s.redisClient, []string{key}, s.instanceID, ttlMs).Int64()
	if err != nil {
		// Prefer fail-closed to avoid duplicate evaluators stampeding the DB when Redis is flaky.
		// Single-node deployments can disable the distributed lock via runtime settings.
		s.warnNoRedisOnce.Do(func() {
			logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] leader lease acquire failed; skipping this cycle: %v", err)
		})
		return false
	}
	if acquired != 1 {
		s.mu.Lock()
		if s.leaderLockKey == key {
			s.leaderLockKey = ""
		}
		s.mu.Unlock()
		s.maybeLogSkip(key)
		return false
	}

	s.mu.Lock()
	prevKey := s.leaderLockKey
	s.leaderLockKey = key
	s.mu.Unlock()
	if prevKey != "" && prevKey != key {
		s.releaseLeaderLeaseKey(prevKey)
	}
	return true
}

func (s *OpsAlertEvaluatorService) releaseLeaderLease() {
	if s == nil {
		return
	}
	s.mu.Lock()
	key := s.leaderLockKey
	s.leaderLockKey = ""
	s.mu.Unlock()
	if key != "" {
		s.releaseLeaderLeaseKey(key)
	}
}

func (s *OpsAlertEvaluatorService) releaseLeaderLeaseKey(key string) {
	if s == nil || s.redisClient == nil || key == "" {
		return
	}
	releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer releaseCancel()
	_, _ = opsAlertEvaluatorReleaseScript.Run(releaseCtx, s.redisClient, []string{key}, s.instanceID).Result()
}

func (s *OpsAlertEvaluatorService) maybeLogSkip(key string) {
	s.skipLogMu.Lock()
	defer s.skipLogMu.Unlock()

	now := time.Now()
	if !s.skipLogAt.IsZero() && now.Sub(s.skipLogAt) < opsAlertEvaluatorSkipLogInterval {
		return
	}
	s.skipLogAt = now
	logger.LegacyPrintf("service.ops_alert_evaluator", "[OpsAlertEvaluator] leader lock held by another instance; skipping (key=%q)", key)
}

func (s *OpsAlertEvaluatorService) recordHeartbeatSuccess(runAt time.Time, duration time.Duration, result string) {
	if s == nil || s.opsRepo == nil {
		return
	}
	now := time.Now().UTC()
	durMs := duration.Milliseconds()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	msg := strings.TrimSpace(result)
	if msg == "" {
		msg = "ok"
	}
	msg = truncateString(msg, 2048)
	_ = s.opsRepo.UpsertJobHeartbeat(ctx, &OpsUpsertJobHeartbeatInput{
		JobName:        opsAlertEvaluatorJobName,
		LastRunAt:      &runAt,
		LastSuccessAt:  &now,
		LastDurationMs: &durMs,
		LastResult:     &msg,
	})
}

func (s *OpsAlertEvaluatorService) recordHeartbeatError(runAt time.Time, duration time.Duration, err error) {
	if s == nil || s.opsRepo == nil || err == nil {
		return
	}
	now := time.Now().UTC()
	durMs := duration.Milliseconds()
	msg := truncateString(err.Error(), 2048)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.opsRepo.UpsertJobHeartbeat(ctx, &OpsUpsertJobHeartbeatInput{
		JobName:        opsAlertEvaluatorJobName,
		LastRunAt:      &runAt,
		LastErrorAt:    &now,
		LastError:      &msg,
		LastDurationMs: &durMs,
	})
}

func htmlEscape(s string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&#39;",
	)
	return replacer.Replace(s)
}

type slidingWindowLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	sent   []time.Time
}

func newSlidingWindowLimiter(limit int, window time.Duration) *slidingWindowLimiter {
	if window <= 0 {
		window = time.Hour
	}
	return &slidingWindowLimiter{
		limit:  limit,
		window: window,
		sent:   []time.Time{},
	}
}

func (l *slidingWindowLimiter) SetLimit(limit int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.limit = limit
}

func (l *slidingWindowLimiter) Allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.limit <= 0 {
		return true
	}
	cutoff := now.Add(-l.window)
	keep := l.sent[:0]
	for _, t := range l.sent {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	l.sent = keep
	if len(l.sent) >= l.limit {
		return false
	}
	l.sent = append(l.sent, now)
	return true
}

// computeGroupAvailableRatio returns the available percentage for a group.
// Formula: (AvailableCount / TotalAccounts) * 100.
// Returns 0 when TotalAccounts is 0.
func computeGroupAvailableRatio(group *GroupAvailability) float64 {
	if group == nil || group.TotalAccounts <= 0 {
		return 0
	}
	return (float64(group.AvailableCount) / float64(group.TotalAccounts)) * 100
}

// countAccountsByCondition counts accounts that satisfy the given condition.
func countAccountsByCondition(accounts map[int64]*AccountAvailability, condition func(*AccountAvailability) bool) int64 {
	if len(accounts) == 0 || condition == nil {
		return 0
	}
	var count int64
	for _, account := range accounts {
		if account != nil && condition(account) {
			count++
		}
	}
	return count
}
