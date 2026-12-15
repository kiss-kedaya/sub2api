package service

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"golang.org/x/sync/singleflight"
)

// 错误定义
// 注：ErrInsufficientBalance在redeem_service.go中定义
// 注：ErrDailyLimitExceeded/ErrWeeklyLimitExceeded/ErrMonthlyLimitExceeded在subscription_service.go中定义
// errBillingCacheUnavailable 内部哨兵：用于 quota 校验路径在 cache==nil 时
// 与"Redis 故障"走同一条 fail-open + DB 一次性检查的分支。
var errBillingCacheUnavailable = fmt.Errorf("billing cache unavailable")

var (
	ErrSubscriptionInvalid       = infraerrors.Forbidden("SUBSCRIPTION_INVALID", "subscription is invalid or expired")
	ErrBillingServiceUnavailable = infraerrors.ServiceUnavailable("BILLING_SERVICE_ERROR", "Billing service temporarily unavailable. Please retry later.")
	// RPM 超限错误。gateway_handler 负责映射为 HTTP 429。
	ErrGroupRPMExceeded = infraerrors.TooManyRequests("GROUP_RPM_EXCEEDED", "group requests-per-minute limit exceeded")
	ErrUserRPMExceeded  = infraerrors.TooManyRequests("USER_RPM_EXCEEDED", "user requests-per-minute limit exceeded")

	// user × platform quota（HTTP 429 Too Many Requests + Retry-After header）。
	// 选用 429 而非 403：限额耗尽属于"暂时性资源用尽，重试可恢复"的场景（RFC 6585），
	// 大量 SDK（如 OpenAI 兼容客户端）只对 429 触发自动退避并读取 Retry-After，
	// 用 403 会被视为"权限不足，重试无意义"导致客户端直接报错且不退避。
	ErrUserPlatformDailyQuotaExhausted   = infraerrors.TooManyRequests("USER_PLATFORM_DAILY_QUOTA_EXHAUSTED", "Daily usage quota exhausted for this platform.")
	ErrUserPlatformWeeklyQuotaExhausted  = infraerrors.TooManyRequests("USER_PLATFORM_WEEKLY_QUOTA_EXHAUSTED", "Weekly usage quota exhausted for this platform.")
	ErrUserPlatformMonthlyQuotaExhausted = infraerrors.TooManyRequests("USER_PLATFORM_MONTHLY_QUOTA_EXHAUSTED", "Monthly usage quota exhausted for this platform.")

	ErrInsufficientTeamBalance      = infraerrors.TooManyRequests("INSUFFICIENT_TEAM_BALANCE", "Insufficient team balance")
	ErrTeamMemberQuotaExhausted     = infraerrors.TooManyRequests("TEAM_MEMBER_QUOTA_EXHAUSTED", "Team member quota exhausted")
	ErrTeamBudgetExhausted          = infraerrors.TooManyRequests("TEAM_BUDGET_EXHAUSTED", "Team budget limit exceeded")
	ErrTeamSubscriptionDenied       = infraerrors.Forbidden("TEAM_SUBSCRIPTION_NOT_SUPPORTED", "Subscription groups are not supported for team API keys")
	ErrTeamSelfOperatedNotSupported = infraerrors.Forbidden("TEAM_GROUP_NOT_SUPPORTED", "Team API keys are not supported on this group")
	// ErrBalanceDisabled is a neutral white-label error returned when a user's
	// balance spending has been frozen (login, billing views, and tickets stay open).
	ErrBalanceDisabled = infraerrors.Forbidden("BALANCE_DISABLED", "Account balance is disabled")
)

// UserBalanceDisabledCache is an optional extension on BillingCache that stores
// a fast cluster-shared user balance-freeze bit so requests waiting for a user
// concurrency slot observe newly committed balance freezes before admission.
type UserBalanceDisabledCache interface {
	GetUserBalanceDisabled(ctx context.Context, userID int64) (disabled bool, found bool, err error)
	SetUserBalanceDisabled(ctx context.Context, userID int64, disabled bool, ttl time.Duration) error
	DeleteUserBalanceDisabled(ctx context.Context, userID int64) error
}

// UserBalanceDisabledEpochCache extends UserBalanceDisabledCache with an atomic
// invalidation epoch so concurrent cache-miss reloads that started reading DB
// before a balance freeze commit can never publish a stale "false" after DEL.
type UserBalanceDisabledEpochCache interface {
	UserBalanceDisabledCache
	GetUserBalanceDisabledEpoch(ctx context.Context, userID int64) (int64, error)
	SetUserBalanceDisabledIfEpoch(ctx context.Context, userID int64, disabled bool, expectedEpoch int64, ttl time.Duration) (bool, error)
	InvalidateUserBalanceDisabledAtomic(ctx context.Context, userID int64) error
}

const balanceDisabledCacheTTL = 30 * time.Second

// subscriptionCacheData 订阅缓存数据结构（内部使用）
type subscriptionCacheData struct {
	Status       string
	ExpiresAt    time.Time
	DailyUsage   float64
	WeeklyUsage  float64
	MonthlyUsage float64
	Version      int64
}

// 缓存写入任务类型
type cacheWriteKind int

const (
	cacheWriteSetBalance cacheWriteKind = iota
	cacheWriteSetSubscription
	cacheWriteUpdateSubscriptionUsage
	cacheWriteDeductBalance
	cacheWriteUpdateRateLimitUsage
	cacheWriteSetTeamBalance
	cacheWriteDeductTeamBalance
	cacheWriteInvalidateTeamBalance
	cacheWriteSetUserPlatformQuota
)

// 异步缓存写入工作池配置
//
// 性能优化说明：
// 原实现在请求热路径中使用 goroutine 异步更新缓存，存在以下问题：
// 1. 每次请求创建新 goroutine，高并发下产生大量短生命周期 goroutine
// 2. 无法控制并发数量，可能导致 Redis 连接耗尽
// 3. goroutine 创建/销毁带来额外开销
//
// 新实现使用固定大小的工作池：
// 1. 预创建 32 个 worker goroutine，兼顾跨区域 RTT 下的吞吐并避免频繁创建销毁
// 2. 使用带缓冲的 channel（4096）作为任务队列，平滑写入峰值
// 3. 非阻塞写入，队列满时关键任务同步回退，非关键任务丢弃并告警
// 4. 统一超时控制，避免慢操作阻塞工作池
const (
	cacheWriteWorkerCount                = 32                     // 工作协程数量
	cacheWriteBufferSize                 = 4096                   // 任务队列缓冲大小
	cacheWriteTimeout                    = 2 * time.Second        // 单个写入操作超时
	userPlatformQuotaSyncWriteTimeout    = 500 * time.Millisecond // 同步回退写入超时（兼容跨洋 RTT）
	userPlatformQuotaSentinelMaxQueueAge = 5 * time.Second        // 异步 sentinel 最大排队时效（远小于 30s 管理员失效屏障）
	cacheWriteDropLogInterval            = 5 * time.Second        // 丢弃日志节流间隔
	balanceLoadTimeout                   = 3 * time.Second
)

// cacheWriteTask 缓存写入任务
type cacheWriteTask struct {
	kind             cacheWriteKind
	userID           int64
	teamID           int64
	groupID          int64
	apiKeyID         int64
	balance          float64
	amount           float64
	authoritative    bool
	localTeamBalGen  int64
	redisTeamBalGen  int64
	hasRedisTeamGen  bool
	subscriptionData *subscriptionCacheData
	platform         string
	quotaEntry       *UserPlatformQuotaCacheEntry
	quotaTTL         time.Duration
	quotaSentinel    bool
	enqueuedAt       time.Time
}

// BillingEligibilityPrefetchResult carries the pipelined Redis read results for
// balance-mode admission checks (balance + optional user×platform quota +
// optional API key rate-limit hash) obtained in a single round-trip.
type BillingEligibilityPrefetchResult struct {
	Balance              float64
	BalanceErr           error
	BalanceFetched       bool
	InflightFenceActive  bool
	InflightFenceChecked bool
	InflightFenceErr     error
	QuotaEntry           *UserPlatformQuotaCacheEntry
	QuotaFound           bool
	QuotaErr             error
	QuotaFetched         bool
	RateLimit            *APIKeyRateLimitCacheData
	RateLimitErr         error
	RateLimitFetched     bool
}

// billingEligibilityPrefetchCache is an optional capability implemented by the
// Redis billing cache to collapse independent balance-mode admission reads into
// one pipeline round-trip.
type billingEligibilityPrefetchCache interface {
	PrefetchBillingEligibility(ctx context.Context, userID int64, platform string, rateLimitKeyID int64) BillingEligibilityPrefetchResult
}

// UserPlatformQuotaWindowRefresh describes a conditional CAS reset for one or
// more expired daily/weekly/monthly quota windows.
type UserPlatformQuotaWindowRefresh struct {
	ResetDaily           bool
	ExpectedDailyStart   *time.Time
	NewDailyStart        *time.Time
	ResetWeekly          bool
	ExpectedWeeklyStart  *time.Time
	NewWeeklyStart       *time.Time
	ResetMonthly         bool
	ExpectedMonthlyStart *time.Time
	NewMonthlyStart      *time.Time
}

// userPlatformQuotaConditionalCache is an optional capability implemented by
// the Redis billing cache to avoid clobbering concurrent HINCRBYFLOAT usage
// updates or admin mutations during cache backfill and window rollover.
type userPlatformQuotaConditionalCache interface {
	SetUserPlatformQuotaCacheIfAbsent(ctx context.Context, userID int64, platform string, entry *UserPlatformQuotaCacheEntry, ttl time.Duration, isSentinel bool) (bool, error)
	RefreshExpiredUserPlatformQuotaCache(ctx context.Context, userID int64, platform string, req UserPlatformQuotaWindowRefresh, ttl time.Duration) (bool, error)
}

// apiKeyRateLimitLoader defines the interface for loading rate limit data from DB.
type apiKeyRateLimitLoader interface {
	GetRateLimitData(ctx context.Context, keyID int64) (*APIKeyRateLimitData, error)
}

type subscriptionCacheInvalidationPubSub interface {
	PublishSubscriptionCacheInvalidation(ctx context.Context, cacheKey string) error
	SubscribeSubscriptionCacheInvalidation(ctx context.Context, handler func(cacheKey string)) error
}

// BillingCacheService 计费缓存服务
// 负责余额和订阅数据的缓存管理，提供高性能的计费资格检查
type BillingCacheService struct {
	cache                 BillingCache
	userRepo              UserRepository
	teamRepo              TeamRepository
	subRepo               UserSubscriptionRepository
	apiKeyRateLimitLoader apiKeyRateLimitLoader
	userRPMCache          UserRPMCache
	userGroupRateRepo     UserGroupRateRepository
	cfg                   *config.Config
	circuitBreaker        *billingCircuitBreaker
	userPlatformQuotaRepo UserPlatformQuotaRepository
	subsiteBonusRepo      SubsiteBonusRepository
	bonusHoldsMu          sync.Mutex
	bonusHolds            *subsiteBonusHoldStore
	// settingService 可选注入；用于读取设置页里的「预扣费系统运行时开关」。
	// 未注入时这些开关回退部署配置，行为与改动前一致。
	settingService *SettingService

	cacheWriteChan     chan cacheWriteTask
	cacheWriteWg       sync.WaitGroup
	cacheWriteStopOnce sync.Once
	cacheWriteMu       sync.RWMutex
	stopped            atomic.Bool
	teamRetryStopCh    chan struct{}
	teamRetryWakeCh    chan struct{}
	teamRetryMu        sync.Mutex
	teamRetryNextRev   uint64
	teamRetryPending   map[int64]teamBalanceInvalidationRetry
	balanceLoadSF      singleflight.Group
	bonusBalanceLoadSF singleflight.Group
	teamBalanceLoadSF  singleflight.Group
	teamBalanceGen     sync.Map
	rateLimitLoadSF    singleflight.Group
	subscriptionLoadSF singleflight.Group
	quotaLoadSF        singleflight.Group
	// 丢弃日志节流计数器（减少高负载下日志噪音）
	cacheWriteDropFullCount     uint64
	cacheWriteDropFullLastLog   int64
	cacheWriteDropClosedCount   uint64
	cacheWriteDropClosedLastLog int64
}

type balanceCacheSetIfAbsent interface {
	SetUserBalanceIfAbsent(ctx context.Context, userID int64, balance float64) error
}

type balanceCacheSetIfLower interface {
	SetUserBalanceIfLower(ctx context.Context, userID int64, balance float64) error
}

// NewBillingCacheService 创建计费缓存服务
func NewBillingCacheService(
	cache BillingCache,
	userRepo UserRepository,
	subRepo UserSubscriptionRepository,
	apiKeyRepo APIKeyRepository,
	userRPMCache UserRPMCache,
	userGroupRateRepo UserGroupRateRepository,
	cfg *config.Config,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
) *BillingCacheService {
	svc := &BillingCacheService{
		cache:                 cache,
		userRepo:              userRepo,
		subRepo:               subRepo,
		apiKeyRateLimitLoader: apiKeyRepo,
		userRPMCache:          userRPMCache,
		userGroupRateRepo:     userGroupRateRepo,
		cfg:                   cfg,
		userPlatformQuotaRepo: userPlatformQuotaRepo,
		bonusHolds:            newSubsiteBonusHoldStore(),
	}
	svc.circuitBreaker = newBillingCircuitBreaker(cfg.Billing.CircuitBreaker)
	svc.startCacheWriteWorkers()
	return svc
}

// Stop 关闭缓存写入工作池
func (s *BillingCacheService) Stop() {
	s.cacheWriteStopOnce.Do(func() {
		s.stopped.Store(true)

		s.cacheWriteMu.Lock()
		ch := s.cacheWriteChan
		if ch != nil {
			close(ch)
		}
		stopCh := s.teamRetryStopCh
		if stopCh != nil {
			close(stopCh)
			s.teamRetryStopCh = nil
		}
		s.cacheWriteMu.Unlock()

		if ch == nil && stopCh == nil {
			return
		}
		s.cacheWriteWg.Wait()

		s.cacheWriteMu.Lock()
		if s.cacheWriteChan == ch {
			s.cacheWriteChan = nil
		}
		s.cacheWriteMu.Unlock()
	})
}

func (s *BillingCacheService) startCacheWriteWorkers() {
	ch := make(chan cacheWriteTask, cacheWriteBufferSize)
	s.cacheWriteChan = ch
	s.teamRetryStopCh = make(chan struct{})
	s.teamRetryWakeCh = make(chan struct{}, 1)
	s.teamRetryPending = make(map[int64]teamBalanceInvalidationRetry)
	for i := 0; i < cacheWriteWorkerCount; i++ {
		s.cacheWriteWg.Add(1)
		go s.cacheWriteWorker(ch)
	}
	s.cacheWriteWg.Add(1)
	go s.teamBalanceInvalidationReconciler(s.teamRetryStopCh, s.teamRetryWakeCh)
}

// enqueueCacheWrite 尝试将任务入队，队列满时返回 false（并记录告警）。
func (s *BillingCacheService) enqueueCacheWrite(task cacheWriteTask) (enqueued bool) {
	if s.stopped.Load() {
		s.logCacheWriteDrop(task, "closed")
		return false
	}

	s.cacheWriteMu.RLock()
	defer s.cacheWriteMu.RUnlock()

	if s.stopped.Load() || s.cacheWriteChan == nil {
		s.logCacheWriteDrop(task, "closed")
		return false
	}

	select {
	case s.cacheWriteChan <- task:
		return true
	default:
		// 队列满时不阻塞主流程，交由调用方决定是否同步回退。
		s.logCacheWriteDrop(task, "full")
		return false
	}
}

func (s *BillingCacheService) cacheWriteWorker(ch <-chan cacheWriteTask) {
	defer s.cacheWriteWg.Done()
	for task := range ch {
		ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
		switch task.kind {
		case cacheWriteSetBalance:
			if task.authoritative {
				s.setBalanceCacheAtMost(ctx, task.userID, task.balance)
			} else {
				s.setBalanceCacheIfAbsent(ctx, task.userID, task.balance)
			}
		case cacheWriteSetSubscription:
			s.setSubscriptionCache(ctx, task.userID, task.groupID, task.subscriptionData)
		case cacheWriteUpdateSubscriptionUsage:
			if s.cache != nil {
				if err := s.cache.UpdateSubscriptionUsage(ctx, task.userID, task.groupID, task.amount); err != nil {
					logger.LegacyPrintf("service.billing_cache", "Warning: update subscription cache failed for user %d group %d: %v", task.userID, task.groupID, err)
				}
			}
		case cacheWriteDeductBalance:
			if s.cache != nil {
				if err := s.cache.DeductUserBalance(ctx, task.userID, task.amount); err != nil {
					logger.LegacyPrintf("service.billing_cache", "Warning: deduct balance cache failed for user %d: %v", task.userID, err)
				}
			}
		case cacheWriteUpdateRateLimitUsage:
			if s.cache != nil {
				if err := s.cache.UpdateAPIKeyRateLimitUsage(ctx, task.apiKeyID, task.amount); err != nil {
					logger.LegacyPrintf("service.billing_cache", "Warning: update rate limit usage cache failed for api key %d: %v", task.apiKeyID, err)
				}
			}
		case cacheWriteSetTeamBalance:
			if task.authoritative {
				s.setTeamBalanceCacheAtMostFenced(ctx, task.teamID, task.balance, task.localTeamBalGen, task.redisTeamBalGen, task.hasRedisTeamGen)
			} else {
				s.setTeamBalanceCacheIfAbsentAtGeneration(ctx, task.teamID, task.balance, task.localTeamBalGen, task.redisTeamBalGen, task.hasRedisTeamGen)
			}
		case cacheWriteDeductTeamBalance:
			if err := s.DeductTeamBalanceCache(ctx, task.teamID, task.amount); err != nil {
				// DeductTeamBalanceCache is relative: Redis may have applied it before
				// returning an error, so never retry the relative deduction. Schedule
				// reconciliation invalidation from effective DB balance instead.
				logger.LegacyPrintf("service.billing_cache", "Warning: async deduct team balance cache failed for team %d, scheduling reconciliation invalidation: %v", task.teamID, err)
				s.scheduleTeamBalanceReconcileInvalidation(task.teamID)
			}
		case cacheWriteInvalidateTeamBalance:
			if err := s.InvalidateTeamBalance(ctx, task.teamID); err != nil {
				s.markTeamBalanceInvalidationRetry(task.teamID)
			}
		case cacheWriteSetUserPlatformQuota:
			if task.quotaSentinel && !task.enqueuedAt.IsZero() && time.Since(task.enqueuedAt) > userPlatformQuotaSentinelMaxQueueAge {
				cancel()
				continue
			}
			s.writeUserPlatformQuotaCacheDirect(ctx, task.userID, task.platform, task.quotaEntry, task.quotaTTL, task.quotaSentinel, true)
		}
		cancel()
	}
}

func (s *BillingCacheService) writeUserPlatformQuotaCacheDirect(
	ctx context.Context,
	userID int64,
	platform string,
	entry *UserPlatformQuotaCacheEntry,
	ttl time.Duration,
	isSentinel bool,
	ifAbsent bool,
) {
	if s.cache == nil || entry == nil {
		return
	}
	var setErr error
	if ifAbsent {
		if cond, ok := s.cache.(userPlatformQuotaConditionalCache); ok {
			_, setErr = cond.SetUserPlatformQuotaCacheIfAbsent(ctx, userID, platform, entry, ttl, isSentinel)
		} else {
			setErr = s.cache.SetUserPlatformQuotaCache(ctx, userID, platform, entry, ttl)
		}
	} else {
		setErr = s.cache.SetUserPlatformQuotaCache(ctx, userID, platform, entry, ttl)
	}
	if setErr != nil {
		if isSentinel {
			userPlatformQuotaSentinelSetCacheErrorTotal.Add(1)
			logger.LegacyPrintf("service.billing_cache", "Warning: set sentinel quota cache failed user=%d platform=%s: %v", userID, platform, setErr)
			return
		}
		logger.LegacyPrintf("service.billing_cache", "Warning: set user platform quota cache failed user=%d platform=%s: %v", userID, platform, setErr)
	}
}

// writeUserPlatformQuotaSentinelAsync offloads unlimited-user sentinel backfills
// to the bounded cache-write worker pool. Sentinels never participate in Flusher
// usage increments and are guarded by both a 5s queue-age cap and a 30s Redis
// admin-invalidation fence (SetUserPlatformQuotaCacheIfAbsent) so they can never
// clobber or resurrect over a concurrent admin quota creation/invalidation.
func (s *BillingCacheService) writeUserPlatformQuotaSentinelAsync(
	userID int64,
	platform string,
	entry *UserPlatformQuotaCacheEntry,
	ttl time.Duration,
) {
	if s.cache == nil || entry == nil || s.stopped.Load() {
		return
	}
	s.cacheWriteMu.RLock()
	stopped := s.stopped.Load()
	hasWorkers := !stopped && s.cacheWriteChan != nil
	s.cacheWriteMu.RUnlock()
	if stopped {
		return
	}
	if hasWorkers {
		task := cacheWriteTask{
			kind:          cacheWriteSetUserPlatformQuota,
			userID:        userID,
			platform:      platform,
			quotaEntry:    entry,
			quotaTTL:      ttl,
			quotaSentinel: true,
			enqueuedAt:    time.Now(),
		}
		if !s.enqueueCacheWrite(task) {
			s.logCacheWriteDrop(task, "queue_full")
		}
		return
	}
	// Worker pool not started (bare struct in unit tests): write synchronously.
	setCtx, setCancel := context.WithTimeout(context.Background(), userPlatformQuotaSyncWriteTimeout)
	s.writeUserPlatformQuotaCacheDirect(setCtx, userID, platform, entry, ttl, true, true)
	setCancel()
}

// cacheWriteKindName 用于日志中的任务类型标识，便于排查丢弃原因。
func cacheWriteKindName(kind cacheWriteKind) string {
	switch kind {
	case cacheWriteSetBalance:
		return "set_balance"
	case cacheWriteSetSubscription:
		return "set_subscription"
	case cacheWriteUpdateSubscriptionUsage:
		return "update_subscription_usage"
	case cacheWriteDeductBalance:
		return "deduct_balance"
	case cacheWriteUpdateRateLimitUsage:
		return "update_rate_limit_usage"
	case cacheWriteSetTeamBalance:
		return "set_team_balance"
	case cacheWriteDeductTeamBalance:
		return "deduct_team_balance"
	case cacheWriteInvalidateTeamBalance:
		return "invalidate_team_balance"
	case cacheWriteSetUserPlatformQuota:
		return "set_user_platform_quota"
	default:
		return "unknown"
	}
}

// logCacheWriteDrop 使用节流方式记录丢弃情况，并汇总丢弃数量。
func (s *BillingCacheService) logCacheWriteDrop(task cacheWriteTask, reason string) {
	var (
		countPtr *uint64
		lastPtr  *int64
	)
	switch reason {
	case "full":
		countPtr = &s.cacheWriteDropFullCount
		lastPtr = &s.cacheWriteDropFullLastLog
	case "closed":
		countPtr = &s.cacheWriteDropClosedCount
		lastPtr = &s.cacheWriteDropClosedLastLog
	default:
		return
	}

	atomic.AddUint64(countPtr, 1)
	now := time.Now().UnixNano()
	last := atomic.LoadInt64(lastPtr)
	if now-last < int64(cacheWriteDropLogInterval) {
		return
	}
	if !atomic.CompareAndSwapInt64(lastPtr, last, now) {
		return
	}
	dropped := atomic.SwapUint64(countPtr, 0)
	if dropped == 0 {
		return
	}
	logger.LegacyPrintf("service.billing_cache", "Warning: cache write queue %s, dropped %d tasks in last %s (latest kind=%s user %d group %d)",
		reason,
		dropped,
		cacheWriteDropLogInterval,
		cacheWriteKindName(task.kind),
		task.userID,
		task.groupID,
	)
}

// ============================================
// 余额缓存方法
// ============================================

// GetUserBalance returns the persistent live wallet only while request-time
// preauthorization is enabled. With preauthorization disabled, that wallet is
// no longer updated by new requests and must not participate in admission;
// use the normal balance cache and PostgreSQL fallback instead.
func (s *BillingCacheService) GetUserBalance(ctx context.Context, userID int64) (float64, error) {
	if s.cache == nil {
		// Redis不可用，直接查询数据库
		return s.getUserBalanceFromDB(ctx, userID)
	}

	// A nil config is retained as the legacy strict mode for focused tests and
	// lightweight embeddings. Production always supplies cfg, so the feature
	// switch is authoritative there. 开关读取走运行时视图：管理员在设置页改完
	// 当期生效，未配置时回退部署配置。
	useLiveBalance := s.cfg == nil ||
		(s.cfg.RunMode != config.RunModeSimple && s.BalanceHoldEnabled(ctx))
	if useLiveBalance {
		liveBalance, exists, err := s.cache.GetLiveBalance(ctx, userID)
		if err != nil {
			// Falling back to PostgreSQL here would ignore active holds and can
			// authorize spend twice while preauthorization is active.
			return 0, fmt.Errorf("get live user balance: %w", err)
		}
		if exists {
			return liveBalance, nil
		}
	}

	// 尝试从缓存读取
	balance, err := s.cache.GetUserBalance(ctx, userID)
	if err == nil {
		return balance, nil
	}

	return s.loadUserBalanceFromDBSingleflight(userID)
}

func (s *BillingCacheService) loadUserBalanceFromDBSingleflight(userID int64) (float64, error) {
	// 缓存未命中：singleflight 合并同一 userID 的并发回源请求。
	value, err, _ := s.balanceLoadSF.Do(strconv.FormatInt(userID, 10), func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
		defer cancel()

		balance, err := s.getUserBalanceFromDB(loadCtx, userID)
		if err != nil {
			return nil, err
		}

		// 异步建立缓存
		_ = s.enqueueCacheWrite(cacheWriteTask{
			kind:    cacheWriteSetBalance,
			userID:  userID,
			balance: balance,
		})
		return balance, nil
	})
	if err != nil {
		return 0, err
	}
	balance, ok := value.(float64)
	if !ok {
		return 0, fmt.Errorf("unexpected balance type: %T", value)
	}
	return balance, nil
}

// getUserBalanceFromDB 从数据库获取用户余额
func (s *BillingCacheService) getUserBalanceFromDB(ctx context.Context, userID int64) (float64, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("get user balance: %w", err)
	}
	return user.Balance, nil
}

// setBalanceCache 设置余额缓存
func (s *BillingCacheService) setBalanceCache(ctx context.Context, userID int64, balance float64) {
	if s.cache == nil {
		return
	}
	if err := s.cache.SetUserBalance(ctx, userID, balance); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: set balance cache failed for user %d: %v", userID, err)
	}
}

func (s *BillingCacheService) setBalanceCacheIfAbsent(ctx context.Context, userID int64, balance float64) {
	if s.cache == nil {
		return
	}
	if setter, ok := s.cache.(balanceCacheSetIfAbsent); ok {
		if err := setter.SetUserBalanceIfAbsent(ctx, userID, balance); err != nil {
			logger.LegacyPrintf("service.billing_cache", "Warning: set-if-absent balance cache failed for user %d: %v", userID, err)
		}
		return
	}
	s.setBalanceCache(ctx, userID, balance)
}

func (s *BillingCacheService) setBalanceCacheAtMost(ctx context.Context, userID int64, balance float64) {
	if s.cache == nil {
		return
	}
	if setter, ok := s.cache.(balanceCacheSetIfLower); ok {
		if err := setter.SetUserBalanceIfLower(ctx, userID, balance); err != nil {
			logger.LegacyPrintf("service.billing_cache", "Warning: monotonic balance cache update failed for user %d: %v", userID, err)
		}
		return
	}
	s.setBalanceCache(ctx, userID, balance)
}

// QueueSetBalance publishes the authoritative post-billing balance. Unlike a
// relative decrement, an absolute value is safe when cache-fill and billing
// workers complete in either order.
func (s *BillingCacheService) QueueSetBalance(userID int64, balance float64) {
	if s.cache == nil {
		return
	}
	if s.enqueueCacheWrite(cacheWriteTask{kind: cacheWriteSetBalance, userID: userID, balance: balance, authoritative: true}) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	s.setBalanceCacheAtMost(ctx, userID, balance)
}

// DeductBalanceCache 扣减余额缓存（同步调用）
func (s *BillingCacheService) DeductBalanceCache(ctx context.Context, userID int64, amount float64) error {
	if s.cache == nil {
		return nil
	}
	return s.cache.DeductUserBalance(ctx, userID, amount)
}

// SetBalanceCacheAtMost monotonically lowers the legacy short-lived balance
// cache to at most balance (or seeds it if absent), returning any cache error.
func (s *BillingCacheService) SetBalanceCacheAtMost(ctx context.Context, userID int64, balance float64) error {
	if s == nil || s.cache == nil {
		return nil
	}
	if math.IsNaN(balance) || math.IsInf(balance, 0) {
		return nil
	}
	if setter, ok := s.cache.(balanceCacheSetIfLower); ok {
		return setter.SetUserBalanceIfLower(ctx, userID, balance)
	}
	return s.cache.SetUserBalance(ctx, userID, balance)
}

// QueueDeductBalance 异步扣减余额缓存
func (s *BillingCacheService) QueueDeductBalance(userID int64, amount float64) {
	if s.cache == nil {
		return
	}
	// 队列满时同步回退，避免关键扣减被静默丢弃。
	if s.enqueueCacheWrite(cacheWriteTask{
		kind:   cacheWriteDeductBalance,
		userID: userID,
		amount: amount,
	}) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	if err := s.DeductBalanceCache(ctx, userID, amount); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: deduct balance cache fallback failed for user %d: %v", userID, err)
	}
}

// deductBalanceCacheRelative updates the legacy short-lived balance cache by a
// relative decrement instead of invalidating or publishing a lagging DB row.
// When in-flight reservations are enabled, it deducts synchronously first so
// admission immediately sees the post-charge cache before the reservation ends.
func (s *BillingCacheService) deductBalanceCacheRelative(ctx context.Context, userID int64, amount float64, logTag string) {
	if s == nil || amount <= 0 {
		return
	}
	if s.InflightReservationEnabled() {
		if err := s.DeductBalanceCache(ctx, userID, amount); err == nil {
			return
		} else {
			logger.LegacyPrintf(logTag, "Warning: sync deduct balance cache failed for user %d, falling back to queue: %v", userID, err)
		}
	}
	s.QueueDeductBalance(userID, amount)
}

// InvalidateUserBalance 失效用户余额缓存
func (s *BillingCacheService) InvalidateUserBalance(ctx context.Context, userID int64) error {
	if s.cache == nil {
		return nil
	}
	if err := s.cache.InvalidateUserBalance(ctx, userID); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: invalidate balance cache failed for user %d: %v", userID, err)
		return err
	}
	return nil
}

// ============================================
// 订阅缓存方法
// ============================================

// GetSubscriptionStatus 获取订阅状态（优先从缓存读取）
func (s *BillingCacheService) GetSubscriptionStatus(ctx context.Context, userID, groupID int64) (*subscriptionCacheData, error) {
	if s.cache != nil {
		// 尝试从缓存读取
		cacheData, err := s.cache.GetSubscriptionCache(ctx, userID, groupID)
		if err == nil && cacheData != nil {
			return s.convertFromPortsData(cacheData), nil
		}
	}

	return s.loadSubscriptionFromDB(ctx, userID, groupID)
}

func (s *BillingCacheService) loadSubscriptionFromDB(ctx context.Context, userID, groupID int64) (*subscriptionCacheData, error) {
	if s.subRepo == nil {
		return nil, fmt.Errorf("subscription repository unavailable")
	}
	key := fmt.Sprintf("%d:%d", userID, groupID)
	value, err, _ := s.subscriptionLoadSF.Do(key, func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
		defer cancel()

		data, err := s.getSubscriptionFromDB(loadCtx, userID, groupID)
		if err != nil {
			return nil, err
		}
		if s.cache != nil {
			_ = s.enqueueCacheWrite(cacheWriteTask{
				kind:             cacheWriteSetSubscription,
				userID:           userID,
				groupID:          groupID,
				subscriptionData: data,
			})
		}
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	data, ok := value.(*subscriptionCacheData)
	if !ok || data == nil {
		return nil, fmt.Errorf("unexpected subscription cache data type: %T", value)
	}
	return data, nil
}

func (s *BillingCacheService) convertFromPortsData(data *SubscriptionCacheData) *subscriptionCacheData {
	return &subscriptionCacheData{
		Status:       data.Status,
		ExpiresAt:    data.ExpiresAt,
		DailyUsage:   data.DailyUsage,
		WeeklyUsage:  data.WeeklyUsage,
		MonthlyUsage: data.MonthlyUsage,
		Version:      data.Version,
	}
}

func (s *BillingCacheService) convertToPortsData(data *subscriptionCacheData) *SubscriptionCacheData {
	return &SubscriptionCacheData{
		Status:       data.Status,
		ExpiresAt:    data.ExpiresAt,
		DailyUsage:   data.DailyUsage,
		WeeklyUsage:  data.WeeklyUsage,
		MonthlyUsage: data.MonthlyUsage,
		Version:      data.Version,
	}
}

// getSubscriptionFromDB 从数据库获取订阅数据
func (s *BillingCacheService) getSubscriptionFromDB(ctx context.Context, userID, groupID int64) (*subscriptionCacheData, error) {
	sub, err := s.subRepo.GetActiveByUserIDAndGroupID(ctx, userID, groupID)
	if err != nil {
		return nil, fmt.Errorf("get subscription: %w", err)
	}

	return &subscriptionCacheData{
		Status:       sub.Status,
		ExpiresAt:    sub.ExpiresAt,
		DailyUsage:   sub.DailyUsageUSD,
		WeeklyUsage:  sub.WeeklyUsageUSD,
		MonthlyUsage: sub.MonthlyUsageUSD,
		Version:      sub.UpdatedAt.Unix(),
	}, nil
}

// setSubscriptionCache 设置订阅缓存
func (s *BillingCacheService) setSubscriptionCache(ctx context.Context, userID, groupID int64, data *subscriptionCacheData) {
	if s.cache == nil || data == nil {
		return
	}
	if err := s.cache.SetSubscriptionCache(ctx, userID, groupID, s.convertToPortsData(data)); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: set subscription cache failed for user %d group %d: %v", userID, groupID, err)
	}
}

// UpdateSubscriptionUsage 更新订阅用量缓存（同步调用）
func (s *BillingCacheService) UpdateSubscriptionUsage(ctx context.Context, userID, groupID int64, costUSD float64) error {
	if s.cache == nil {
		return nil
	}
	return s.cache.UpdateSubscriptionUsage(ctx, userID, groupID, costUSD)
}

// QueueUpdateSubscriptionUsage 异步更新订阅用量缓存
func (s *BillingCacheService) QueueUpdateSubscriptionUsage(userID, groupID int64, costUSD float64) {
	if s.cache == nil {
		return
	}
	// 队列满时同步回退，确保订阅用量及时更新。
	if s.enqueueCacheWrite(cacheWriteTask{
		kind:    cacheWriteUpdateSubscriptionUsage,
		userID:  userID,
		groupID: groupID,
		amount:  costUSD,
	}) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	if err := s.UpdateSubscriptionUsage(ctx, userID, groupID, costUSD); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: update subscription cache fallback failed for user %d group %d: %v", userID, groupID, err)
	}
}

// InvalidateSubscription 失效指定订阅缓存
func (s *BillingCacheService) InvalidateSubscription(ctx context.Context, userID, groupID int64) error {
	if s.cache == nil {
		return nil
	}
	if err := s.cache.InvalidateSubscriptionCache(ctx, userID, groupID); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: invalidate subscription cache failed for user %d group %d: %v", userID, groupID, err)
		return err
	}
	return nil
}

func (s *BillingCacheService) PublishSubscriptionCacheInvalidation(ctx context.Context, cacheKey string) error {
	if s.cache == nil {
		return nil
	}
	pubsub, ok := s.cache.(subscriptionCacheInvalidationPubSub)
	if !ok {
		return nil
	}
	return pubsub.PublishSubscriptionCacheInvalidation(ctx, cacheKey)
}

func (s *BillingCacheService) SubscribeSubscriptionCacheInvalidation(ctx context.Context, handler func(cacheKey string)) error {
	if s.cache == nil {
		return nil
	}
	pubsub, ok := s.cache.(subscriptionCacheInvalidationPubSub)
	if !ok {
		return nil
	}
	return pubsub.SubscribeSubscriptionCacheInvalidation(ctx, handler)
}

// InvalidateAPIKeyRateLimit invalidates the Redis rate-limit usage cache for an API key.
func (s *BillingCacheService) InvalidateAPIKeyRateLimit(ctx context.Context, keyID int64) error {
	if s.cache == nil {
		return nil
	}
	if err := s.cache.InvalidateAPIKeyRateLimit(ctx, keyID); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: invalidate api key rate limit cache failed for key %d: %v", keyID, err)
		return err
	}
	return nil
}

// ============================================
// API Key 限速缓存方法
// ============================================

// checkAPIKeyRateLimits checks rate limit windows for an API key.
// It loads usage from Redis cache (falling back to DB on cache miss),
// resets expired windows in-memory and triggers async DB reset,
// and returns an error if any window limit is exceeded.
func (s *BillingCacheService) checkAPIKeyRateLimits(ctx context.Context, apiKey *APIKey) error {
	if s.cache == nil {
		// No cache: fall back to reading from DB directly
		if s.apiKeyRateLimitLoader == nil {
			return rateLimitUnavailable(apiKey, nil)
		}
		data, err := s.loadAPIKeyRateLimitFromDB(ctx, apiKey.ID)
		if err != nil {
			return rateLimitUnavailable(apiKey, err)
		}
		return s.evaluateRateLimits(ctx, apiKey, data.Usage5h, data.Usage1d, data.Usage7d,
			data.Window5hStart, data.Window1dStart, data.Window7dStart)
	}

	cacheData, err := s.cache.GetAPIKeyRateLimit(ctx, apiKey.ID)
	return s.evaluateAPIKeyRateLimitCacheResult(ctx, apiKey, cacheData, err)
}

func (s *BillingCacheService) checkAPIKeyRateLimitsWithPrefetch(
	ctx context.Context,
	apiKey *APIKey,
	prefetched *BillingEligibilityPrefetchResult,
) error {
	if prefetched != nil && prefetched.RateLimitFetched && s.cache != nil {
		return s.evaluateAPIKeyRateLimitCacheResult(ctx, apiKey, prefetched.RateLimit, prefetched.RateLimitErr)
	}
	return s.checkAPIKeyRateLimits(ctx, apiKey)
}

func (s *BillingCacheService) evaluateAPIKeyRateLimitCacheResult(
	ctx context.Context,
	apiKey *APIKey,
	cacheData *APIKeyRateLimitCacheData,
	err error,
) error {
	if err != nil || cacheData == nil {
		// Cache miss: load from DB and populate cache
		if s.apiKeyRateLimitLoader == nil {
			return rateLimitUnavailable(apiKey, nil)
		}
		dbData, dbErr := s.loadAPIKeyRateLimitFromDB(ctx, apiKey.ID)
		if dbErr != nil {
			return rateLimitUnavailable(apiKey, dbErr)
		}
		cacheData = apiKeyRateLimitCacheDataFromDB(dbData)
	}

	var w5h, w1d, w7d *time.Time
	if cacheData.Window5h > 0 {
		t := time.Unix(cacheData.Window5h, 0)
		w5h = &t
	}
	if cacheData.Window1d > 0 {
		t := time.Unix(cacheData.Window1d, 0)
		w1d = &t
	}
	if cacheData.Window7d > 0 {
		t := time.Unix(cacheData.Window7d, 0)
		w7d = &t
	}
	return s.evaluateRateLimits(ctx, apiKey, cacheData.Usage5h, cacheData.Usage1d, cacheData.Usage7d, w5h, w1d, w7d)
}

func rateLimitUnavailable(apiKey *APIKey, err error) error {
	if apiKey == nil || !apiKey.HasRateLimits() {
		return nil
	}
	if err == nil {
		return ErrBillingServiceUnavailable
	}
	return ErrBillingServiceUnavailable.WithCause(err)
}
func (s *BillingCacheService) loadAPIKeyRateLimitFromDB(ctx context.Context, keyID int64) (*APIKeyRateLimitData, error) {
	if s.apiKeyRateLimitLoader == nil {
		return nil, fmt.Errorf("api key rate limit loader unavailable")
	}
	value, err, _ := s.rateLimitLoadSF.Do(strconv.FormatInt(keyID, 10), func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
		defer cancel()

		data, err := s.apiKeyRateLimitLoader.GetRateLimitData(loadCtx, keyID)
		if err != nil {
			return nil, err
		}
		if data == nil {
			return nil, fmt.Errorf("api key rate limit data is nil")
		}
		if s.cache != nil {
			_ = s.cache.SetAPIKeyRateLimit(loadCtx, keyID, apiKeyRateLimitCacheDataFromDB(data))
		}
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	data, ok := value.(*APIKeyRateLimitData)
	if !ok || data == nil {
		return nil, fmt.Errorf("unexpected api key rate limit data type: %T", value)
	}
	return data, nil
}

func apiKeyRateLimitCacheDataFromDB(data *APIKeyRateLimitData) *APIKeyRateLimitCacheData {
	if data == nil {
		return nil
	}
	cacheEntry := &APIKeyRateLimitCacheData{
		Usage5h: data.Usage5h,
		Usage1d: data.Usage1d,
		Usage7d: data.Usage7d,
	}
	if data.Window5hStart != nil {
		cacheEntry.Window5h = data.Window5hStart.Unix()
	}
	if data.Window1dStart != nil {
		cacheEntry.Window1d = data.Window1dStart.Unix()
	}
	if data.Window7dStart != nil {
		cacheEntry.Window7d = data.Window7dStart.Unix()
	}
	return cacheEntry
}

// evaluateRateLimits checks usage against limits, triggering async resets for expired windows.
func (s *BillingCacheService) evaluateRateLimits(ctx context.Context, apiKey *APIKey, usage5h, usage1d, usage7d float64, w5h, w1d, w7d *time.Time) error {
	needsReset := false

	// Reset expired windows in-memory for check purposes
	if IsWindowExpired(w5h, RateLimitWindow5h) {
		usage5h = 0
		needsReset = true
	}
	if IsWindowExpired(w1d, RateLimitWindow1d) {
		usage1d = 0
		needsReset = true
	}
	if IsWindowExpired(w7d, RateLimitWindow7d) {
		usage7d = 0
		needsReset = true
	}

	// Trigger async DB reset if any window expired
	if needsReset {
		keyID := apiKey.ID
		go func() {
			resetCtx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
			defer cancel()
			if s.apiKeyRateLimitLoader != nil {
				// Use the repo directly - reset then reload cache
				if loader, ok := s.apiKeyRateLimitLoader.(interface {
					ResetRateLimitWindows(ctx context.Context, id int64) error
				}); ok {
					if err := loader.ResetRateLimitWindows(resetCtx, keyID); err != nil {
						logger.LegacyPrintf("service.billing_cache", "Warning: reset rate limit windows failed for api key %d: %v", keyID, err)
					}
				}
			}
			// Invalidate cache so next request loads fresh data
			if s.cache != nil {
				if err := s.cache.InvalidateAPIKeyRateLimit(resetCtx, keyID); err != nil {
					logger.LegacyPrintf("service.billing_cache", "Warning: invalidate rate limit cache failed for api key %d: %v", keyID, err)
				}
			}
		}()
	}

	// Check limits
	if apiKey.RateLimit5h > 0 && usage5h >= apiKey.RateLimit5h {
		return ErrAPIKeyRateLimit5hExceeded
	}
	if apiKey.RateLimit1d > 0 && usage1d >= apiKey.RateLimit1d {
		return ErrAPIKeyRateLimit1dExceeded
	}
	if apiKey.RateLimit7d > 0 && usage7d >= apiKey.RateLimit7d {
		return ErrAPIKeyRateLimit7dExceeded
	}
	return nil
}

// QueueUpdateAPIKeyRateLimitUsage asynchronously updates rate limit usage in the cache.
func (s *BillingCacheService) QueueUpdateAPIKeyRateLimitUsage(apiKeyID int64, cost float64) {
	if s.cache == nil {
		return
	}
	task := cacheWriteTask{
		kind:     cacheWriteUpdateRateLimitUsage,
		apiKeyID: apiKeyID,
		amount:   cost,
	}
	if s.enqueueCacheWrite(task) {
		return
	}

	// Rate-limit cache updates are a write-through mirror of the durable
	// billing result. Do not silently lose them when the async queue is full:
	// perform one bounded synchronous retry so the next request can observe
	// the latest usage without turning Redis backpressure into an unbounded
	// request stall.
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	if err := s.cache.UpdateAPIKeyRateLimitUsage(ctx, apiKeyID, cost); err != nil {
		logger.LegacyPrintf("service.billing_cache",
			"Warning: synchronous rate limit cache update fallback failed for api key %d: %v",
			apiKeyID, err)
	}
}

// IncrementUserPlatformQuotaUsage 同步累加 user × platform usage 到 Redis 缓存。
//
// 设计：同步写入而非异步入队。同步写确保下次 preflight 立即看到最新 usage，
// 把 TOCTOU 超支窗口限制在并发 in-flight 请求数量内（而非随时间无限累积）。
// 写延迟通常 < 1ms（本地 Redis），换取 quota 视图实时性的取舍合理。
//
// Redis 写失败用 ALERT 级 log；DB 持久化由 caller 单独 goroutine 兜底（gateway_service.go）。
func (s *BillingCacheService) IncrementUserPlatformQuotaUsage(userID int64, platform string, cost float64) {
	if s.cache == nil {
		return
	}
	if platform == "" || cost <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	ttl := time.Duration(s.cfg.Billing.UserPlatformQuotaCacheTTLSeconds) * time.Second
	markDirty := s.cfg.Database.UserPlatformQuotaFlusherEnabled
	if err := s.cache.IncrUserPlatformQuotaUsageCache(ctx, userID, platform, cost, ttl, markDirty); err != nil {
		logger.LegacyPrintf("service.billing_cache",
			"ALERT: incr user platform quota cache failed user=%d platform=%s cost=%f: %v",
			userID, platform, cost, err)
	}
}

// ============================================
// 统一检查方法
// ============================================

// CheckBillingEligibility 检查用户是否有资格发起请求
// 余额模式：检查缓存余额 > 0
// 订阅模式：检查缓存用量未超过限额（Group限额从参数传入）
// platform 为请求的目标平台（如 "anthropic"），传空串 "" 时跳过 user × platform quota 检查。
func (s *BillingCacheService) CheckBillingEligibility(ctx context.Context, user *User, apiKey *APIKey, group *Group, subscription *UserSubscription, platform string) error {
	// 简易模式：跳过所有计费检查
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return nil
	}
	if s.circuitBreaker != nil && !s.circuitBreaker.Allow() {
		return ErrBillingServiceUnavailable
	}

	// 判断计费模式
	isTeamKey := apiKey != nil && apiKey.TeamID != nil && *apiKey.TeamID > 0
	selfOperatedSnap := SubsiteSelfOperatedSnapshotForBilling(ctx, apiKey, nil)
	if selfOperatedSnap == nil && group != nil && group.IsSelfOperated() {
		selfOperatedSnap = ResolveSubsiteSelfOperatedSnapshot(group, nil)
	}
	if selfOperatedSnap != nil && selfOperatedSnap.IsSelfOperated {
		if isTeamKey {
			return ErrTeamSelfOperatedNotSupported
		}
		if IsSelfOperatedBonusOnly(selfOperatedSnap) {
			if err := s.checkUserBalanceNotDisabled(ctx, user); err != nil {
				return err
			}
			if err := s.CheckSubsiteBonusEligibility(ctx, selfOperatedSnap.SubsiteID, user.ID); err != nil {
				return err
			}
			if apiKey != nil && apiKey.HasRateLimits() {
				if err := s.checkAPIKeyRateLimits(ctx, apiKey); err != nil {
					return err
				}
			}
			if err := s.checkRPM(ctx, user, group); err != nil {
				return err
			}
			return nil
		}
		// balance_only: personal users.balance exclusive (ignore bonus wallet)
		return s.checkBalanceModeEligibility(ctx, user, apiKey, group, platform)
	}
	isSubscriptionMode := !isTeamKey && group != nil && group.IsSubscriptionType() && subscription != nil

	if !isTeamKey && !isSubscriptionMode {
		return s.checkBalanceModeEligibility(ctx, user, apiKey, group, platform)
	}

	if isTeamKey {
		if err := s.checkTeamBillingEligibility(ctx, apiKey, group); err != nil {
			return err
		}
	} else {
		if err := s.checkSubscriptionEligibility(ctx, user.ID, group, subscription); err != nil {
			return err
		}
	}

	// Check API Key rate limits (applies to both billing modes)
	if apiKey != nil && apiKey.HasRateLimits() {
		if err := s.checkAPIKeyRateLimits(ctx, apiKey); err != nil {
			return err
		}
	}

	// RPM 限流：级联回落（Override → Group → User），放在最后以避免为注定失败的请求增加计数。
	if err := s.checkRPM(ctx, user, group); err != nil {
		return err
	}

	return nil
}

// checkBalanceModeEligibility runs personal balance-mode admission checks
// (balance, user×platform quota, optional API key rate limits, then RPM).
// When Redis pipelining is available and live-balance preauthorization is off,
// it collapses the independent read-only cache lookups into one round-trip
// while keeping the exact check and error ordering unchanged.
func (s *BillingCacheService) checkBalanceModeEligibility(
	ctx context.Context,
	user *User,
	apiKey *APIKey,
	group *Group,
	platform string,
) error {
	if err := s.checkUserBalanceNotDisabled(ctx, user); err != nil {
		return err
	}
	var prefetched *BillingEligibilityPrefetchResult
	if s.cache != nil {
		useLiveBalance := s.cfg == nil ||
			(s.cfg.RunMode != config.RunModeSimple && s.BalanceHoldEnabled(ctx))
		quotaPlatform := ""
		if platform != "" && s.userPlatformQuotaRepo != nil {
			quotaPlatform = platform
		}
		rateLimitKeyID := int64(0)
		if apiKey != nil && apiKey.HasRateLimits() {
			rateLimitKeyID = apiKey.ID
		}
		if !useLiveBalance {
			if prefetcher, ok := s.cache.(billingEligibilityPrefetchCache); ok {
				res := prefetcher.PrefetchBillingEligibility(ctx, user.ID, quotaPlatform, rateLimitKeyID)
				prefetched = &res
			}
		}
	}

	if prefetched != nil {
		if err := s.checkBalanceEligibilityWithPrefetch(ctx, user.ID, prefetched); err != nil {
			return err
		}
		if err := s.checkUserPlatformQuotaEligibilityWithPrefetch(ctx, user.ID, platform, prefetched); err != nil {
			return err
		}
		if apiKey != nil && apiKey.HasRateLimits() {
			if err := s.checkAPIKeyRateLimitsWithPrefetch(ctx, apiKey, prefetched); err != nil {
				return err
			}
		}
	} else {
		if err := s.checkBalanceEligibility(ctx, user.ID); err != nil {
			return err
		}
		if err := s.checkUserPlatformQuotaEligibility(ctx, user.ID, platform); err != nil {
			return err
		}
		if apiKey != nil && apiKey.HasRateLimits() {
			if err := s.checkAPIKeyRateLimits(ctx, apiKey); err != nil {
				return err
			}
		}
	}
	if err := s.checkRPM(ctx, user, group); err != nil {
		return err
	}
	return nil
}

type apiKeyRouteBalanceEligibilityKey struct{}

// CheckAPIKeyRouteEligibility checks a newly selected group after the initial
// admission check. Call only when the group ID changes; global user RPM was
// already counted at admission, while the target group's RPM is counted here.
func (s *BillingCacheService) CheckAPIKeyRouteEligibility(ctx context.Context, user *User, key *APIKey, group *Group, subscription *UserSubscription, platform string) error {
	if s == nil || user == nil {
		return ErrBillingServiceUnavailable
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return nil
	}
	if key == nil || group == nil || key.GroupID == nil || *key.GroupID != group.ID ||
		key.Group == nil || key.Group.ID != group.ID || balancePreauthorizationAPIKeyUserID(key) != user.ID {
		return ErrSubscriptionInvalid
	}
	if key.IsExpired() {
		return ErrAPIKeyExpired
	}
	if key.IsQuotaExhausted() {
		return ErrAPIKeyQuotaExhausted
	}
	if group.IsSubscriptionType() {
		if !validAPIKeyRouteSubscription(subscription, user.ID, group.ID) {
			return ErrSubscriptionInvalid
		}
	} else {
		subscription = nil
		ctx = context.WithValue(nonNilContext(ctx), apiKeyRouteBalanceEligibilityKey{}, key.ID)
	}
	routeUser := *user
	routeUser.RPMLimit = 0
	routeUser.UserGroupRPMOverride = nil
	routeUser.UserGroupRPMOverrideGroupID = 0
	return s.CheckBillingEligibility(ctx, &routeUser, key, group, subscription, platform)
}

// checkRPM 执行并行 RPM 限流，所有适用的限制同时生效，任一超限即拒绝：
//
//  1. (用户, 分组) rpm_override       — 最细粒度：管理员为特定用户在特定分组设定的专属限额。
//     override=0 表示该用户在该分组免检（绿灯），但 user 级全局上限仍然生效。
//  2. group.rpm_limit                 — 分组级：该分组的统一 RPM 容量（仅当无 override 时生效）。
//  3. user.rpm_limit                  — 用户级全局硬上限：无论 override/group 如何配置，始终生效。
//
// 与旧版"级联互斥"设计不同，新版确保 user.rpm_limit 作为全局天花板不会被 group 或 override 覆盖。
// 配了限额时 Redis 计数失败拒绝请求，避免限额失效。
func (s *BillingCacheService) checkRPM(ctx context.Context, user *User, group *Group) error {
	if s == nil || s.userRPMCache == nil || user == nil {
		return nil
	}

	// ── 第一层：分组级检查（override 或 group.rpm_limit） ──
	if group != nil {
		// 解析 override：优先从 auth cache snapshot；仅当 snapshot 明确归属当前分组时复用，
		// 其余分组（或未确认 GroupID==0）回退 DB 查询，防止跨组串用。
		var override *int
		if group.ID > 0 && user.UserGroupRPMOverrideGroupID == group.ID {
			override = user.UserGroupRPMOverride
		} else if s.userGroupRateRepo != nil {
			dbOverride, err := s.userGroupRateRepo.GetRPMOverrideByUserAndGroup(ctx, user.ID, group.ID)
			if err != nil {
				logger.LegacyPrintf(
					"service.billing_cache",
					"Warning: rpm override lookup failed for user=%d group=%d: %v",
					user.ID, group.ID, err,
				)
			} else {
				override = dbOverride
			}
		}

		if override != nil {
			// override=0 → 该用户在该分组免检（但 user 级仍会在下面检查）。
			if *override > 0 {
				count, incErr := s.userRPMCache.IncrementUserGroupRPM(ctx, user.ID, group.ID)
				if incErr != nil {
					logger.LegacyPrintf(
						"service.billing_cache",
						"Warning: rpm increment (override) failed for user=%d group=%d: %v",
						user.ID, group.ID, incErr,
					)
					return ErrBillingServiceUnavailable.WithCause(incErr)
				} else if count > *override {
					return ErrGroupRPMExceeded
				}
			}
			// override 命中后跳过 group.rpm_limit（override 替代 group），但不 return——继续检查 user 级。
		} else if group.RPMLimit > 0 {
			// 无 override，检查 group.rpm_limit。
			count, err := s.userRPMCache.IncrementUserGroupRPM(ctx, user.ID, group.ID)
			if err != nil {
				logger.LegacyPrintf(
					"service.billing_cache",
					"Warning: rpm increment (group) failed for user=%d group=%d: %v",
					user.ID, group.ID, err,
				)
				return ErrBillingServiceUnavailable.WithCause(err)
			} else if count > group.RPMLimit {
				return ErrGroupRPMExceeded
			}
		}
	}

	// ── 第二层：用户级全局硬上限（始终生效） ──
	if user.RPMLimit > 0 {
		count, err := s.userRPMCache.IncrementUserRPM(ctx, user.ID)
		if err != nil {
			logger.LegacyPrintf(
				"service.billing_cache",
				"Warning: rpm increment (user) failed for user=%d: %v",
				user.ID, err,
			)
			return ErrBillingServiceUnavailable.WithCause(err)
		}
		if count > user.RPMLimit {
			return ErrUserRPMExceeded
		}
	}

	return nil
}

func (s *BillingCacheService) minimumBalanceReserve() float64 {
	if s == nil || s.cfg == nil || s.cfg.Billing.MinimumBalanceReserve <= 0 {
		return 0
	}
	return s.cfg.Billing.MinimumBalanceReserve
}

func (s *BillingCacheService) balanceBelowEligibilityThreshold(balance float64) bool {
	if balance <= 0 {
		return true
	}
	minimumReserve := s.minimumBalanceReserve()
	return minimumReserve > 0 && balance < minimumReserve
}

// checkBalanceEligibility 检查余额模式资格
func (s *BillingCacheService) checkBalanceEligibility(ctx context.Context, userID int64) error {
	return s.checkBalanceEligibilityWithPrefetch(ctx, userID, nil)
}

func (s *BillingCacheService) checkUserInflightBalanceFence(
	ctx context.Context,
	userID int64,
	prefetched *BillingEligibilityPrefetchResult,
) error {
	if s == nil || s.cache == nil || userID <= 0 {
		return nil
	}
	if prefetched != nil && prefetched.InflightFenceChecked {
		if prefetched.InflightFenceErr != nil {
			logger.LegacyPrintf("service.billing_cache", "Warning: inflight balance fence check failed for user %d: %v", userID, prefetched.InflightFenceErr)
			if s.cfg != nil && s.cfg.Billing.InflightReservation.FailClosedOnReserveError {
				return ErrInsufficientBalance
			}
			return nil
		}
		if prefetched.InflightFenceActive {
			return ErrInsufficientBalance
		}
		return nil
	}
	checker, ok := s.cache.(InflightBalanceFenceChecker)
	if !ok || checker == nil {
		return nil
	}
	fenced, err := checker.HasActiveInflightBalanceFence(nonNilContext(ctx), userID)
	if err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: inflight balance fence check failed for user %d: %v", userID, err)
		if s.cfg != nil && s.cfg.Billing.InflightReservation.FailClosedOnReserveError {
			return ErrInsufficientBalance
		}
		return nil
	}
	if fenced {
		return ErrInsufficientBalance
	}
	return nil
}

func (s *BillingCacheService) checkBalanceEligibilityWithPrefetch(
	ctx context.Context,
	userID int64,
	prefetched *BillingEligibilityPrefetchResult,
) error {
	if err := s.checkUserInflightBalanceFence(ctx, userID, prefetched); err != nil {
		return err
	}
	var ownHold float64
	if ctx != nil && (s.cfg == nil || s.BalanceHoldEnabled(ctx)) {
		if keyID, ok := ctx.Value(apiKeyRouteBalanceEligibilityKey{}).(int64); ok {
			if guard, exists := BalancePreauthorizationGuardFromContext(ctx); exists && guard.core != nil {
				guard.core.mu.Lock()
				if guard.core.apiKeyID == keyID && guard.core.userID == userID &&
					guard.core.ownerToken == guard.ownerToken && guard.core.terminalState == balancePreauthorizationGuardActive {
					// Read the wallet and our hold under the same ownership lock so
					// concurrent top-up/refund cannot count the same money twice.
					defer guard.core.mu.Unlock()
					ownHold = guard.core.holdAmount
				} else {
					guard.core.mu.Unlock()
				}
			}
		}
	}
	var (
		balance float64
		err     error
	)
	if prefetched != nil && prefetched.BalanceFetched {
		if prefetched.BalanceErr == nil {
			balance = prefetched.Balance
		} else {
			balance, err = s.loadUserBalanceFromDBSingleflight(userID)
		}
	} else {
		balance, err = s.GetUserBalance(ctx, userID)
	}
	if err != nil {
		if s.circuitBreaker != nil {
			s.circuitBreaker.OnFailure(err)
		}
		logger.LegacyPrintf("service.billing_cache", "ALERT: billing balance check failed for user %d: %v", userID, err)
		return ErrBillingServiceUnavailable.WithCause(err)
	}
	if s.circuitBreaker != nil {
		s.circuitBreaker.OnSuccess()
	}

	if ownHold > 0 {
		balance = QuantizeUsageBillingAmount(balance + ownHold)
	}
	if s.balanceBelowEligibilityThreshold(balance) {
		return ErrInsufficientBalance
	}

	return nil
}

// InvalidateUserBalanceDisabled advances the per-user freeze invalidation epoch
// and evicts the cached freeze bit from Redis (retrying transient Redis errors).
// Using atomic INCR+DEL prevents both out-of-order delayed freeze overwrites and
// stale cache-miss fills from re-publishing "false" after a freeze commit.
func (s *BillingCacheService) InvalidateUserBalanceDisabled(ctx context.Context, userID int64) error {
	if s == nil || s.cache == nil || userID <= 0 {
		return nil
	}
	bdCache, ok := s.cache.(UserBalanceDisabledCache)
	if !ok {
		return nil
	}
	epochCache, hasEpoch := bdCache.(UserBalanceDisabledEpochCache)
	baseCtx := context.WithoutCancel(nonNilContext(ctx))
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
		}
		writeCtx, cancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		if hasEpoch {
			lastErr = epochCache.InvalidateUserBalanceDisabledAtomic(writeCtx, userID)
		} else {
			lastErr = bdCache.DeleteUserBalanceDisabled(writeCtx, userID)
		}
		cancel()
		if lastErr == nil {
			return nil
		}
	}
	logger.LegacyPrintf("service.billing_cache", "Warning: InvalidateUserBalanceDisabled failed after retries for user %d: %v", userID, lastErr)
	return lastErr
}

// SubsiteBonusHeldTotal returns the sum of active inflight bonus wallet holds
// for a user on a subsite, falling back to the local in-process hold store when
// no Redis bonus inflight cache is configured.
func (s *BillingCacheService) SubsiteBonusHeldTotal(ctx context.Context, subsiteID, userID int64) (float64, error) {
	if s == nil || subsiteID <= 0 || userID <= 0 {
		return 0, nil
	}
	hc, ok := s.cache.(SubsiteBonusInflightCache)
	if !ok {
		if s.bonusHolds == nil {
			return 0, nil
		}
		return s.bonusHolds.HeldTotal(subsiteID, userID), nil
	}
	return hc.SubsiteBonusHeldTotal(nonNilContext(ctx), subsiteID, userID)
}

func (s *BillingCacheService) checkUserBalanceNotDisabled(ctx context.Context, user *User) error {
	if user == nil {
		return nil
	}
	if user.BalanceDisabled {
		return ErrBalanceDisabled
	}
	if s == nil || user.ID <= 0 {
		return nil
	}
	bdCache, hasCache := s.cache.(UserBalanceDisabledCache)
	if !hasCache {
		return nil
	}
	disabled, found, err := bdCache.GetUserBalanceDisabled(nonNilContext(ctx), user.ID)
	if err == nil && found {
		if disabled {
			if s.circuitBreaker != nil {
				s.circuitBreaker.OnSuccess()
			}
			return ErrBalanceDisabled
		}
		return nil
	}
	if s.userRepo != nil {
		epochCache, hasEpoch := bdCache.(UserBalanceDisabledEpochCache)
		key := fmt.Sprintf("balance_disabled:%d", user.ID)
		val, sfErr, _ := s.balanceLoadSF.Do(key, func() (any, error) {
			dbCtx, cancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
			defer cancel()
			var epochBefore int64
			canCache := true
			if hasEpoch {
				ep, epErr := epochCache.GetUserBalanceDisabledEpoch(dbCtx, user.ID)
				if epErr != nil {
					canCache = false
				} else {
					epochBefore = ep
				}
			}
			fresh, err := s.userRepo.GetByID(dbCtx, user.ID)
			if err != nil {
				return false, err
			}
			if fresh == nil {
				return false, nil
			}
			if canCache {
				if hasEpoch {
					_, _ = epochCache.SetUserBalanceDisabledIfEpoch(dbCtx, user.ID, fresh.BalanceDisabled, epochBefore, balanceDisabledCacheTTL)
				} else {
					_ = bdCache.SetUserBalanceDisabled(dbCtx, user.ID, fresh.BalanceDisabled, balanceDisabledCacheTTL)
				}
			}
			return fresh.BalanceDisabled, nil
		})
		if sfErr != nil {
			if s.circuitBreaker != nil {
				s.circuitBreaker.OnFailure(sfErr)
			}
			// Fail closed: do not allow a request to bypass a newly committed freeze
			// if the required post-invalidation DB reload fails.
			return ErrBillingServiceUnavailable.WithCause(sfErr)
		}
		if disabled, ok := val.(bool); ok && disabled {
			if s.circuitBreaker != nil {
				s.circuitBreaker.OnSuccess()
			}
			return ErrBalanceDisabled
		}
	}
	return nil
}

// SetSubsiteBonusRepository attaches the subsite bonus repository for R4 admission & hold checks.
func (s *BillingCacheService) SetSubsiteBonusRepository(repo SubsiteBonusRepository) {
	if s == nil {
		return
	}
	s.subsiteBonusRepo = repo
}

// SubsiteBonusRepository returns the wired SubsiteBonusRepository, if any.
func (s *BillingCacheService) SubsiteBonusRepository() SubsiteBonusRepository {
	if s == nil {
		return nil
	}
	return s.subsiteBonusRepo
}

// CheckSubsiteBonusEligibility verifies the user has positive spendable bonus balance
// (after subtracting inflight bonus holds) for self-operated bonus_only groups.
func (s *BillingCacheService) CheckSubsiteBonusEligibility(ctx context.Context, subsiteID, userID int64) error {
	if s == nil || s.subsiteBonusRepo == nil || subsiteID <= 0 || userID <= 0 {
		return ErrSubsiteBonusInsufficient
	}
	balDec, err := s.GetSubsiteBonusBalance(ctx, subsiteID, userID)
	if err != nil {
		logger.LegacyPrintf("service.billing_cache", "ALERT: subsite bonus balance check failed subsite=%d user=%d: %v", subsiteID, userID, err)
		return ErrBillingServiceUnavailable.WithCause(err)
	}
	bal, _ := balDec.Float64()
	if bal <= 0 {
		return ErrSubsiteBonusInsufficient
	}
	held := 0.0
	if rc, ok := s.cache.(SubsiteBonusInflightCache); ok && rc != nil {
		if v, hErr := rc.SubsiteBonusHeldTotal(ctx, subsiteID, userID); hErr == nil {
			held = v
		}
	} else if s.bonusHolds != nil {
		held = s.bonusHolds.HeldTotal(subsiteID, userID)
	}
	if bal-held <= 0 {
		return ErrSubsiteBonusInsufficient
	}
	return nil
}

// checkSubscriptionEligibility 检查订阅模式资格
func (s *BillingCacheService) checkSubscriptionEligibility(ctx context.Context, userID int64, group *Group, subscription *UserSubscription) error {
	// 获取订阅缓存数据
	subData, err := s.GetSubscriptionStatus(ctx, userID, group.ID)
	if err != nil {
		if s.circuitBreaker != nil {
			s.circuitBreaker.OnFailure(err)
		}
		logger.LegacyPrintf("service.billing_cache", "ALERT: billing subscription check failed for user %d group %d: %v", userID, group.ID, err)
		return ErrBillingServiceUnavailable.WithCause(err)
	}
	if s.circuitBreaker != nil {
		s.circuitBreaker.OnSuccess()
	}

	// 检查订阅状态
	if subData.Status != SubscriptionStatusActive {
		return ErrSubscriptionInvalid
	}

	// 检查是否过期
	if time.Now().After(subData.ExpiresAt) {
		return ErrSubscriptionInvalid
	}

	// 检查限额（使用传入的Group限额配置）
	if group.HasDailyLimit() && subData.DailyUsage >= *group.DailyLimitUSD {
		return ErrDailyLimitExceeded
	}

	if group.HasWeeklyLimit() && subData.WeeklyUsage >= *group.WeeklyLimitUSD {
		return ErrWeeklyLimitExceeded
	}

	if group.HasMonthlyLimit() && subData.MonthlyUsage >= *group.MonthlyLimitUSD {
		return ErrMonthlyLimitExceeded
	}

	return nil
}

type billingCircuitBreakerState int

const (
	billingCircuitClosed billingCircuitBreakerState = iota
	billingCircuitOpen
	billingCircuitHalfOpen
)

type billingCircuitBreaker struct {
	mu                sync.Mutex
	state             billingCircuitBreakerState
	failures          int
	openedAt          time.Time
	failureThreshold  int
	resetTimeout      time.Duration
	halfOpenRequests  int
	halfOpenRemaining int
}

func newBillingCircuitBreaker(cfg config.CircuitBreakerConfig) *billingCircuitBreaker {
	if !cfg.Enabled {
		return nil
	}
	resetTimeout := time.Duration(cfg.ResetTimeoutSeconds) * time.Second
	if resetTimeout <= 0 {
		resetTimeout = 30 * time.Second
	}
	halfOpen := cfg.HalfOpenRequests
	if halfOpen <= 0 {
		halfOpen = 1
	}
	threshold := cfg.FailureThreshold
	if threshold <= 0 {
		threshold = 5
	}
	return &billingCircuitBreaker{
		state:            billingCircuitClosed,
		failureThreshold: threshold,
		resetTimeout:     resetTimeout,
		halfOpenRequests: halfOpen,
	}
}

func (b *billingCircuitBreaker) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case billingCircuitClosed:
		return true
	case billingCircuitOpen:
		if time.Since(b.openedAt) < b.resetTimeout {
			return false
		}
		b.state = billingCircuitHalfOpen
		b.halfOpenRemaining = b.halfOpenRequests
		logger.LegacyPrintf("service.billing_cache", "ALERT: billing circuit breaker entering half-open state")
		fallthrough
	case billingCircuitHalfOpen:
		if b.halfOpenRemaining <= 0 {
			return false
		}
		b.halfOpenRemaining--
		return true
	default:
		return false
	}
}

func (b *billingCircuitBreaker) OnFailure(err error) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case billingCircuitOpen:
		return
	case billingCircuitHalfOpen:
		b.state = billingCircuitOpen
		b.openedAt = time.Now()
		b.halfOpenRemaining = 0
		logger.LegacyPrintf("service.billing_cache", "ALERT: billing circuit breaker opened after half-open failure: %v", err)
		return
	default:
		b.failures++
		if b.failures >= b.failureThreshold {
			b.state = billingCircuitOpen
			b.openedAt = time.Now()
			b.halfOpenRemaining = 0
			logger.LegacyPrintf("service.billing_cache", "ALERT: billing circuit breaker opened after %d failures: %v", b.failures, err)
		}
	}
}

func (b *billingCircuitBreaker) OnSuccess() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	previousState := b.state
	previousFailures := b.failures

	b.state = billingCircuitClosed
	b.failures = 0
	b.halfOpenRemaining = 0

	// 只有状态真正发生变化时才记录日志
	if previousState != billingCircuitClosed {
		logger.LegacyPrintf("service.billing_cache", "ALERT: billing circuit breaker closed (was %s)", circuitStateString(previousState))
	} else if previousFailures > 0 {
		logger.LegacyPrintf("service.billing_cache", "INFO: billing circuit breaker failures reset from %d", previousFailures)
	}
}

func circuitStateString(state billingCircuitBreakerState) string {
	switch state {
	case billingCircuitClosed:
		return "closed"
	case billingCircuitOpen:
		return "open"
	case billingCircuitHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

// checkUserPlatformQuotaEligibility 在 standard 模式下检查 user × platform 日/周/月 quota。
// 返回 nil = 允许；返回 ErrUserPlatform{Daily/Weekly/Monthly}QuotaExhausted = 拒绝（带 window_resets_at metadata）。
// checkUserPlatformQuotaEligibility 检查用户在指定平台的 USD 配额。
//
// 流程（Redis-first / DB-fallback）：
//  1. 先读 Redis cache；若命中且 SchemaVersion==1，直接用 entry 中的 limits 和 window_start 做校验，
//     免除 DB 查询。
//  2. cache MISS 或旧版 entry（SchemaVersion==0）→ 查 DB 回填完整 entry（含 limits/window_start）。
//  3. Redis 故障（err != nil）→ fail-open，查 DB 做一次性检查，不回填。
func (s *BillingCacheService) checkUserPlatformQuotaEligibility(
	ctx context.Context,
	userID int64,
	platform string,
) error {
	return s.checkUserPlatformQuotaEligibilityWithPrefetch(ctx, userID, platform, nil)
}

func (s *BillingCacheService) checkUserPlatformQuotaEligibilityWithPrefetch(
	ctx context.Context,
	userID int64,
	platform string,
	prefetched *BillingEligibilityPrefetchResult,
) error {
	if platform == "" || s.userPlatformQuotaRepo == nil {
		return nil
	}
	rememberLimit := func(hasLimit bool) {
		if state := userPlatformQuotaRequestStateFromContext(ctx); state != nil {
			state.rememberLimit(userID, platform, hasLimit)
		}
	}

	// cache 未配置（如简化部署 / 单测路径）→ 直接走 DB 查询，避免 nil panic。
	// 其他 check* 方法（balance/subscription/rate-limit）也有类似守卫。
	var (
		entry    *UserPlatformQuotaCacheEntry
		ok       bool
		cacheErr error
	)
	if prefetched != nil && prefetched.QuotaFetched {
		entry, ok, cacheErr = prefetched.QuotaEntry, prefetched.QuotaFound, prefetched.QuotaErr
	} else if s.cache != nil {
		entry, ok, cacheErr = s.cache.GetUserPlatformQuotaCache(ctx, userID, platform)
	} else {
		// 标记为"cache 故障"分支：跳过 HIT 路径、不回填、走 DB 一次性检查
		cacheErr = errBillingCacheUnavailable
	}

	// --- cache HIT with current schema → 直接用 entry，不查 DB ---
	if cacheErr == nil && ok && entry != nil && entry.SchemaVersion == UserPlatformQuotaCacheSchemaV1 {
		rememberLimit(entry.DailyLimitUSD != nil || entry.WeeklyLimitUSD != nil || entry.MonthlyLimitUSD != nil)
		now := time.Now()
		dailyUsage := entry.DailyUsageUSD
		weeklyUsage := entry.WeeklyUsageUSD
		monthlyUsage := entry.MonthlyUsageUSD
		// 若窗口已更新（DB 已重置但 cache 尚未失效）,将对应 usage 清零再做比较,
		// 同时记录新窗口起点用于后续刷新 cache entry。
		// 本次请求用本地清零值继续判断;DB 层 IncrementUsageWithReset 已有窗口自愈能力,
		// 持久化数据始终正确。
		windowExpired := false
		resetDaily := false
		resetWeekly := false
		resetMonthly := false
		newDailyStart := entry.DailyWindowStart
		newWeeklyStart := entry.WeeklyWindowStart
		newMonthlyStart := entry.MonthlyWindowStart
		if quotaWindowExpired(entry.DailyWindowStart, timezone.StartOfDay(now)) {
			dailyUsage = 0
			windowExpired = true
			resetDaily = true
			dayStart := timezone.StartOfDay(now)
			newDailyStart = &dayStart
		}
		if quotaWindowExpired(entry.WeeklyWindowStart, timezone.StartOfWeek(now)) {
			weeklyUsage = 0
			windowExpired = true
			resetWeekly = true
			weekStart := timezone.StartOfWeek(now)
			newWeeklyStart = &weekStart
		}
		if monthlyQuotaWindowExpired(entry.MonthlyWindowStart, now) {
			monthlyUsage = 0
			windowExpired = true
			resetMonthly = true
			monthStart := now
			newMonthlyStart = &monthStart
		}
		// 检测到任意窗口过期：用条件 CAS 刷新过期窗口字段（而非 Delete 或无条件 HSET）。
		// 1) 同步执行（500ms 超时兼容跨区域 RTT），保证本次请求后续 Flusher 增量写在新窗口上；
		// 2) 条件 Lua 仅重置 window_start 仍匹配旧过期值的维度，不覆写未过期维度的并发增量与管理员限额变更。
		// isSentinel 判定「该 entry 无任何 limit」,涵盖两类,跨窗口命中时都跳过 refresh:
		//   1) A3 回填的 sentinel(DB 无行,短 TTL):refresh 会把短 TTL 误升级为 86400s,有害;
		//   2) DB 有行但三 limit 全未配置的用户(TTL 86400s):refresh 纯属无意义(TTL 升级本身无害)。
		// 两类的 enforcement(下方 limit!=nil 比较)都因 limit 全 nil 永远放行,跳过 refresh 均正确。
		isSentinel := entry.DailyLimitUSD == nil && entry.WeeklyLimitUSD == nil && entry.MonthlyLimitUSD == nil
		if windowExpired && s.cache != nil && !isSentinel {
			ttl := time.Duration(s.cfg.Billing.UserPlatformQuotaCacheTTLSeconds) * time.Second
			setCtx, setCancel := context.WithTimeout(context.Background(), userPlatformQuotaSyncWriteTimeout)
			if cond, ok := s.cache.(userPlatformQuotaConditionalCache); ok {
				if _, refreshErr := cond.RefreshExpiredUserPlatformQuotaCache(setCtx, userID, platform, UserPlatformQuotaWindowRefresh{
					ResetDaily:           resetDaily,
					ExpectedDailyStart:   entry.DailyWindowStart,
					NewDailyStart:        newDailyStart,
					ResetWeekly:          resetWeekly,
					ExpectedWeeklyStart:  entry.WeeklyWindowStart,
					NewWeeklyStart:       newWeeklyStart,
					ResetMonthly:         resetMonthly,
					ExpectedMonthlyStart: entry.MonthlyWindowStart,
					NewMonthlyStart:      newMonthlyStart,
				}, ttl); refreshErr != nil {
					logger.LegacyPrintf("service.billing_cache", "Warning: refresh expired user platform quota cache failed user=%d platform=%s: %v", userID, platform, refreshErr)
				}
			} else {
				refreshed := &UserPlatformQuotaCacheEntry{
					DailyUsageUSD:      dailyUsage,
					WeeklyUsageUSD:     weeklyUsage,
					MonthlyUsageUSD:    monthlyUsage,
					SchemaVersion:      UserPlatformQuotaCacheSchemaV1,
					DailyLimitUSD:      entry.DailyLimitUSD,
					WeeklyLimitUSD:     entry.WeeklyLimitUSD,
					MonthlyLimitUSD:    entry.MonthlyLimitUSD,
					DailyWindowStart:   newDailyStart,
					WeeklyWindowStart:  newWeeklyStart,
					MonthlyWindowStart: newMonthlyStart,
				}
				s.writeUserPlatformQuotaCacheDirect(setCtx, userID, platform, refreshed, ttl, false, false)
			}
			setCancel()
		}
		if entry.DailyLimitUSD != nil && dailyUsage >= *entry.DailyLimitUSD {
			return withWindowResetsMetadata(ErrUserPlatformDailyQuotaExhausted, nextDailyReset(now))
		}
		if entry.WeeklyLimitUSD != nil && weeklyUsage >= *entry.WeeklyLimitUSD {
			return withWindowResetsMetadata(ErrUserPlatformWeeklyQuotaExhausted, nextWeeklyReset(now))
		}
		if entry.MonthlyLimitUSD != nil && monthlyUsage >= *entry.MonthlyLimitUSD {
			return withWindowResetsMetadata(ErrUserPlatformMonthlyQuotaExhausted, nextMonthlyResetFrom(entry.MonthlyWindowStart, now))
		}
		return nil
	}

	// --- cache MISS、旧版 entry 或 Redis 故障 → 查 DB（singleflight 合并并发回源）---
	// 使用 DoChan 而非 Do：avoid sharing the first caller's ctx among all dedupe followers.
	// 若第一个 caller 的 ctx 被取消（客户端断连），后续 caller 不受影响，仍由各自 ctx 控制超时。
	sfKey := strconv.FormatInt(userID, 10) + ":" + platform
	ch := s.quotaLoadSF.DoChan(sfKey, func() (any, error) {
		// 子查询用 detached context + 短超时，独立于任何 caller 的请求 ctx，
		// 防止"第一个 caller ctx 取消"使所有 follower 一起 fail。
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer bgCancel()
		return s.userPlatformQuotaRepo.GetByUserPlatform(bgCtx, userID, platform)
	})
	var (
		v     any
		dbErr error
	)
	select {
	case res := <-ch:
		v, dbErr = res.Val, res.Err
	case <-ctx.Done():
		// 当前 caller 的 ctx 被取消：fail-open，不阻断 (此请求已无意义)。
		logger.LegacyPrintf("service.billing_cache", "Warning: user platform quota check ctx cancelled user=%d platform=%s: %v (fail-open)", userID, platform, ctx.Err())
		rememberLimit(true)
		return nil
	}
	if dbErr != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: load user platform quota failed user=%d platform=%s: %v (fail-open)", userID, platform, dbErr)
		rememberLimit(true)
		return nil
	}
	rec, _ := v.(*UserPlatformQuotaRecord)
	if rec == nil {
		// 仅在 cache 可用且本次 GET 未出错时回填 sentinel:Redis GET 故障(cacheErr!=nil)
		// 时不回填,与下方 line ~1201 "Redis 故障时 fail-open:不回填" 保持一致,
		// 避免在 Redis 异常期做一次注定失败的 SET。
		if s.cache != nil && cacheErr == nil {
			now := time.Now()
			startOfDay := timezone.StartOfDay(now)
			startOfWeek := timezone.StartOfWeek(now)
			sentinel := &UserPlatformQuotaCacheEntry{
				SchemaVersion:      UserPlatformQuotaCacheSchemaV1,
				DailyWindowStart:   &startOfDay,
				WeeklyWindowStart:  &startOfWeek,
				MonthlyWindowStart: &now,
				// limits 全 nil, usage 全 0(零值)
			}
			sentinelTTL := time.Duration(s.cfg.Billing.UserPlatformQuotaSentinelTTLSeconds) * time.Second
			if sentinelTTL <= 0 {
				// 防御:TTL<=0 时 Redis EXPIRE 会立即删除整个 key(见 billing_cache.go 的 pipe.Expire),
				// sentinel 不持久化 → 每请求击穿 DB。配置缺失/误配为 0 时 fallback 到 1h。
				sentinelTTL = time.Hour
			}
			s.writeUserPlatformQuotaSentinelAsync(userID, platform, sentinel, sentinelTTL)
		}
		rememberLimit(cacheErr != nil)
		return nil
	}

	now := time.Now()
	dailyUsage := rec.DailyUsageUSD
	weeklyUsage := rec.WeeklyUsageUSD
	monthlyUsage := rec.MonthlyUsageUSD
	if quotaWindowExpired(rec.DailyWindowStart, timezone.StartOfDay(now)) {
		dailyUsage = 0
	}
	if quotaWindowExpired(rec.WeeklyWindowStart, timezone.StartOfWeek(now)) {
		weeklyUsage = 0
	}
	if monthlyQuotaWindowExpired(rec.MonthlyWindowStart, now) {
		monthlyUsage = 0
	}

	// Redis 故障时 fail-open：不回填，直接用 DB 数据做一次性检查
	if cacheErr != nil {
		rememberLimit(true)
		if rec.DailyLimitUSD != nil && dailyUsage >= *rec.DailyLimitUSD {
			return withWindowResetsMetadata(ErrUserPlatformDailyQuotaExhausted, nextDailyReset(now))
		}
		if rec.WeeklyLimitUSD != nil && weeklyUsage >= *rec.WeeklyLimitUSD {
			return withWindowResetsMetadata(ErrUserPlatformWeeklyQuotaExhausted, nextWeeklyReset(now))
		}
		if rec.MonthlyLimitUSD != nil && monthlyUsage >= *rec.MonthlyLimitUSD {
			return withWindowResetsMetadata(ErrUserPlatformMonthlyQuotaExhausted, nextMonthlyResetFrom(rec.MonthlyWindowStart, now))
		}
		return nil
	}

	// cache MISS 或旧版 entry → 同步条件回填完整 entry（含 limits 和 window_start）。
	// 必须同步完成，确保 Flusher 开启时紧随其后的 IncrUserPlatformQuotaUsageCache 看到 EXISTS=1；
	// 同时使用 IfAbsentOrOldSchema 防止并发回填覆盖已发生的 HINCRBYFLOAT 累加。
	newEntry := &UserPlatformQuotaCacheEntry{
		DailyUsageUSD:      dailyUsage,
		WeeklyUsageUSD:     weeklyUsage,
		MonthlyUsageUSD:    monthlyUsage,
		SchemaVersion:      UserPlatformQuotaCacheSchemaV1,
		DailyLimitUSD:      rec.DailyLimitUSD,
		WeeklyLimitUSD:     rec.WeeklyLimitUSD,
		MonthlyLimitUSD:    rec.MonthlyLimitUSD,
		DailyWindowStart:   rec.DailyWindowStart,
		WeeklyWindowStart:  rec.WeeklyWindowStart,
		MonthlyWindowStart: rec.MonthlyWindowStart,
	}
	if s.cache != nil {
		ttl := time.Duration(s.cfg.Billing.UserPlatformQuotaCacheTTLSeconds) * time.Second
		setCtx, setCancel := context.WithTimeout(context.Background(), userPlatformQuotaSyncWriteTimeout)
		s.writeUserPlatformQuotaCacheDirect(setCtx, userID, platform, newEntry, ttl, false, true)
		setCancel()
	}
	rememberLimit(rec.DailyLimitUSD != nil || rec.WeeklyLimitUSD != nil || rec.MonthlyLimitUSD != nil)

	if rec.DailyLimitUSD != nil && dailyUsage >= *rec.DailyLimitUSD {
		return withWindowResetsMetadata(ErrUserPlatformDailyQuotaExhausted, nextDailyReset(now))
	}
	if rec.WeeklyLimitUSD != nil && weeklyUsage >= *rec.WeeklyLimitUSD {
		return withWindowResetsMetadata(ErrUserPlatformWeeklyQuotaExhausted, nextWeeklyReset(now))
	}
	if rec.MonthlyLimitUSD != nil && monthlyUsage >= *rec.MonthlyLimitUSD {
		return withWindowResetsMetadata(ErrUserPlatformMonthlyQuotaExhausted, nextMonthlyResetFrom(rec.MonthlyWindowStart, now))
	}
	return nil
}

// withWindowResetsMetadata 给 quota error 附加 window_resets_at metadata（RFC3339）。
func withWindowResetsMetadata(err error, resetAt time.Time) error {
	appErr, ok := err.(*infraerrors.ApplicationError)
	if !ok || appErr == nil {
		return err
	}
	return appErr.WithMetadata(map[string]string{
		"window_resets_at": resetAt.Format(time.RFC3339),
	})
}

// nextDailyReset 计算下一个日窗口起点（次日全局时区 0 点）。
// 必须与 timezone.StartOfDay 同口径，否则 Retry-After 会偏差。
func nextDailyReset(now time.Time) time.Time {
	return timezone.StartOfDay(now).AddDate(0, 0, 1)
}

// nextWeeklyReset 计算下一个周窗口起点（下周一全局时区 0 点）。
// 必须与 timezone.StartOfWeek 同口径，否则 Retry-After 会偏差。
func nextWeeklyReset(now time.Time) time.Time {
	return timezone.StartOfWeek(now).AddDate(0, 0, 7)
}

// nextMonthlyResetFrom 返回 30 天滚动窗口的下次重置时间（start + 30d）。
// start 为 nil（未初始化）或已过期（now-start >= 30d，与 monthlyQuotaWindowExpired 同口径）时
// 退化为 now+30d：过期窗口会在下次 increment 时重置为 now，下次重置即 now+30d；
// 否则按 start 计算会得到一个过去的时间，使 Retry-After 落回 fallback 并触发客户端紧凑重试。
func nextMonthlyResetFrom(start *time.Time, now time.Time) time.Time {
	if start == nil || now.Sub(*start) >= 30*24*time.Hour {
		return now.Add(30 * 24 * time.Hour)
	}
	return start.Add(30 * 24 * time.Hour)
}

// quotaWindowExpired 判断窗口是否已过期：start 为 nil（未初始化）或在 currWindowStart 之前视为已过期。
func quotaWindowExpired(start *time.Time, currWindowStart time.Time) bool {
	if start == nil {
		return true
	}
	return start.Before(currWindowStart)
}

// monthlyQuotaWindowExpired 判断 30 天滚动月度窗口是否已过期。
// 过期条件：now - start >= 30×24h（与订阅模式 NeedsMonthlyReset 语义一致）。
// start 为 nil 时视为已过期（未初始化窗口）。
func monthlyQuotaWindowExpired(start *time.Time, now time.Time) bool {
	if start == nil {
		return true
	}
	return now.Sub(*start) >= 30*24*time.Hour
}

// HasUserPlatformQuotaLimit 判断该 user×platform 是否设了任一非 nil limit。
// 写入点守卫:无 limit 直接跳过 Redis 写 + 脏集标记,消除无谓写入。
// fail-safe:任何不确定(simple 模式除外)都返回 true 维持写入。
func (s *BillingCacheService) HasUserPlatformQuotaLimit(ctx context.Context, userID int64, platform string) bool {
	if s.cfg.RunMode == config.RunModeSimple {
		return false
	}
	if s.cache == nil {
		return true
	}
	if state := userPlatformQuotaRequestStateFromContext(ctx); state != nil {
		if hasLimit, ok := state.limit(userID, platform); ok {
			return hasLimit
		}
	}
	entry, ok, err := s.cache.GetUserPlatformQuotaCache(ctx, userID, platform)
	if err != nil || !ok || entry == nil {
		return true
	}
	return entry.DailyLimitUSD != nil || entry.WeeklyLimitUSD != nil || entry.MonthlyLimitUSD != nil
}
