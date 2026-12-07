package handler

import (
	"math/rand/v2"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
)

// 单个客户端请求的重试硬上限（gateway.retry_guard.*）。
//
// 背景：故障转移循环原本只被「账号切换次数」约束，而填充调度把切换次数下限抬到了 1024，
// 同账号重试之间又是固定间隔、没有总耗时上限。上游整体故障时，一个客户端请求可以把组内所有账号
// 逐个打一遍，客户端自己再重试，放大成风暴。这里给每个请求加三道闸：
//
//  1. 总尝试次数上限（同账号重试与换号都算一次，默认 30：填充调度要求候选账号都试过才把错误还给用户）；
//  2. 总耗时上限（从第一次上游失败起算，默认 120 秒；不含排队等并发槽位和第一次尝试本身的耗时）；
//  3. 同账号重试之间带抖动的指数退避，并且睡眠可被 ctx 取消打断。

const (
	defaultRetryGuardMaxAttempts          = 30
	defaultRetryGuardLargeBodyMaxAttempts = 4
	retryGuardLargeBodyThresholdBytes     = 1 << 20 // 1 MiB
	defaultRetryGuardMaxElapsed           = 120 * time.Second
	defaultRetryGuardBackoffBase          = 100 * time.Millisecond
	defaultRetryGuardBackoffMax           = time.Second
	defaultRetryGuardRetryAfterMinSeconds = 5
	defaultRetryGuardRetryAfterMaxSeconds = 15

	failoverBudgetReasonAttempts = "max_attempts"
	failoverBudgetReasonElapsed  = "max_elapsed"
)

type retryGuardSettings struct {
	maxAttempts          int
	largeBodyMaxAttempts int
	maxElapsed           time.Duration
	backoffBase          time.Duration
	backoffMax           time.Duration
	retryAfterEnabled    bool
	retryAfterMinSeconds int
	retryAfterMaxSeconds int
}

func defaultRetryGuardSettings() retryGuardSettings {
	return retryGuardSettings{
		maxAttempts:          defaultRetryGuardMaxAttempts,
		largeBodyMaxAttempts: defaultRetryGuardLargeBodyMaxAttempts,
		maxElapsed:           defaultRetryGuardMaxElapsed,
		backoffBase:          defaultRetryGuardBackoffBase,
		backoffMax:           defaultRetryGuardBackoffMax,
		retryAfterEnabled:    true,
		retryAfterMinSeconds: defaultRetryGuardRetryAfterMinSeconds,
		retryAfterMaxSeconds: defaultRetryGuardRetryAfterMaxSeconds,
	}
}

// activeRetryGuard 是进程级设置：配置本身就是进程级的，在 handler 构造时设置一次。
// 没有设置过（例如单元测试）时使用默认值。
var activeRetryGuard atomic.Pointer[retryGuardSettings]

func currentRetryGuard() retryGuardSettings {
	if s := activeRetryGuard.Load(); s != nil {
		return *s
	}
	return defaultRetryGuardSettings()
}

// ConfigureRetryGuard 从配置读取重试硬上限。尝试次数/总耗时/退避的非法值（<=0）回落到默认值，
// 不提供「关闭」：硬上限的意义就是不能被一个写错的配置绕开。
//
// Retry-After 有显式开关 retry_after_enabled；区间两个值都写 0 同样表示关闭（不回落到默认区间），
// 负数是非法值、回落到默认区间。整个 retry_guard 段都是零值（例如测试里的裸 Config）时全部用默认值：
// 生产配置经过 viper 默认值，不会是零值。
func ConfigureRetryGuard(cfg *config.Config) {
	s := defaultRetryGuardSettings()
	if cfg != nil {
		if c := cfg.Gateway.RetryGuard; c != (config.GatewayRetryGuardConfig{}) {
			applyRetryGuardConfig(&s, c)
		}
	}
	if s.backoffMax < s.backoffBase {
		s.backoffMax = s.backoffBase
	}
	activeRetryGuard.Store(&s)
}

func applyRetryGuardConfig(s *retryGuardSettings, c config.GatewayRetryGuardConfig) {
	if c.MaxAttempts > 0 {
		s.maxAttempts = c.MaxAttempts
	}
	if c.LargeBodyMaxAttempts > 0 {
		s.largeBodyMaxAttempts = c.LargeBodyMaxAttempts
	}
	if c.MaxElapsedSeconds > 0 {
		s.maxElapsed = time.Duration(c.MaxElapsedSeconds) * time.Second
	}
	if c.BackoffBaseMs > 0 {
		s.backoffBase = time.Duration(c.BackoffBaseMs) * time.Millisecond
	}
	if c.BackoffMaxMs > 0 {
		s.backoffMax = time.Duration(c.BackoffMaxMs) * time.Millisecond
	}
	s.retryAfterEnabled = c.RetryAfterEnabled
	lo, hi := c.RetryAfterMinSeconds, c.RetryAfterMaxSeconds
	switch {
	case lo < 0 || hi < 0:
		// 非法值：保留默认区间。
	case lo == 0 && hi == 0:
		s.retryAfterEnabled = false // 显式写 0：关闭，而不是悄悄回落到 5–15 秒
	default:
		lo = max(lo, 1)
		hi = max(hi, lo)
		s.retryAfterMinSeconds, s.retryAfterMaxSeconds = lo, hi
	}
}

// failoverBudget 是单个客户端请求的重试预算：总尝试次数 + 总耗时。
// 非并发使用（每个请求一份，在请求自己的 goroutine 里推进）。
//
// 总耗时从「第一次上游失败」起算，而不是从请求进来起算：请求可能先排队等并发槽位（最长 120 秒），
// 第一次尝试本身也可能很慢，这些都不该吃掉重试预算——否则一个等了 62 秒才拿到槽位、第一次失败的请求
// 会在「还没重试过一次」的时候就被判定预算用尽。
type failoverBudget struct {
	settings retryGuardSettings
	started  time.Time // 第一次上游失败的时间；零值 = 还没有失败
	attempts int
	// clock 为空时用 time.Now；测试里替换成假时钟。
	clock func() time.Time
}

func newFailoverBudget() failoverBudget {
	return failoverBudget{settings: currentRetryGuard()}
}

// newFailoverBudgetForBodySize 按请求体大小构造单请求重试预算：请求体 >= 1 MiB 时
// 将最大尝试次数收敛到 min(maxAttempts, largeBodyMaxAttempts)，避免大载荷在故障池里
// 反复重传放大尾延迟与上游压力；小请求体与既有行为完全一致。
func newFailoverBudgetForBodySize(bodyLen int) failoverBudget {
	s := currentRetryGuard()
	if bodyLen >= retryGuardLargeBodyThresholdBytes && s.largeBodyMaxAttempts > 0 && s.largeBodyMaxAttempts < s.maxAttempts {
		s.maxAttempts = s.largeBodyMaxAttempts
	}
	return failoverBudget{settings: s}
}

// updateForBodySize recomputes the size-dependent attempt ceiling when the
// active replay payload changes (for example, a later WebSocket turn), while
// preserving consumed attempts and elapsed time.
func (b *failoverBudget) updateForBodySize(bodyLen int) {
	b.ensureInitialized()
	base := currentRetryGuard()
	limit := base.maxAttempts
	if bodyLen >= retryGuardLargeBodyThresholdBytes && base.largeBodyMaxAttempts > 0 && base.largeBodyMaxAttempts < limit {
		limit = base.largeBodyMaxAttempts
	}
	b.settings.maxAttempts = limit
	b.settings.largeBodyMaxAttempts = base.largeBodyMaxAttempts
}

func (b *failoverBudget) now() time.Time {
	if b.clock != nil {
		return b.clock()
	}
	return time.Now()
}

// spend 记录「又有一次上游尝试失败了」，并返回此后是否还允许发起新的尝试：
// 空字符串表示允许；非空是耗尽原因。第 N 次失败且 N 已达上限时耗尽，所以一个请求最多发起 maxAttempts 次尝试。
// 第一次失败同时启动总耗时计时。
func (b *failoverBudget) spend(now time.Time) string {
	b.ensureInitialized()
	if b.started.IsZero() {
		b.started = now
	}
	b.attempts++
	if b.attempts >= b.settings.maxAttempts {
		return failoverBudgetReasonAttempts
	}
	if now.Sub(b.started) >= b.settings.maxElapsed {
		return failoverBudgetReasonElapsed
	}
	return ""
}

// trySpend consumes one retry attempt only when another attempt is still within
// budget; when the next attempt would exhaust the budget, it leaves budget
// untouched so the caller's fallback exhaustion path records and logs the final
// attempt exactly once.
func (b *failoverBudget) trySpend(now time.Time) bool {
	b.ensureInitialized()
	if b.attempts+1 >= b.settings.maxAttempts {
		return false
	}
	if !b.started.IsZero() && now.Sub(b.started) >= b.settings.maxElapsed {
		return false
	}
	return b.spend(now) == ""
}

// exhaustedReason 不消耗尝试，只检查预算（选号失败后的退避循环用）。还没有失败过时耗时为 0。
func (b *failoverBudget) exhaustedReason(now time.Time) string {
	b.ensureInitialized()
	if b.attempts >= b.settings.maxAttempts {
		return failoverBudgetReasonAttempts
	}
	if !b.started.IsZero() && now.Sub(b.started) >= b.settings.maxElapsed {
		return failoverBudgetReasonElapsed
	}
	return ""
}

// elapsed 是第一次失败以来的耗时（还没有失败过时为 0）。
func (b *failoverBudget) elapsed(now time.Time) time.Duration {
	if b.started.IsZero() {
		return 0
	}
	return now.Sub(b.started)
}

// ensureInitialized 兜底零值：不经 newFailoverBudget 构造的 FailoverState（结构体字面量）也要按默认上限工作，
// 而不是因为 maxAttempts==0 在第一次失败就判定「预算用尽」。
func (b *failoverBudget) ensureInitialized() {
	if b.settings.maxAttempts <= 0 {
		b.settings = currentRetryGuard()
	}
}

// poolRetryBackoff 是同账号重试（池模式等）的默认退避：base、2*base、4*base…，上限 backoffMax。
func poolRetryBackoff(retryCount int) time.Duration {
	s := currentRetryGuard()
	delay := s.backoffBase
	for i := 1; i < retryCount; i++ {
		if delay >= s.backoffMax/2 {
			return s.backoffMax
		}
		delay *= 2
	}
	if delay > s.backoffMax {
		return s.backoffMax
	}
	return delay
}

// jitterDelay 在 [0.8d, 1.2d] 内取随机值并以 limit 封顶（limit<=0 不封顶）。
// 抖动让同一时刻失败的一批请求不会在同一毫秒一起重试。
func jitterDelay(d, limit time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	out := time.Duration(float64(d) * (0.8 + 0.4*rand.Float64())) //nolint:gosec // G404: 退避抖动不需要密码学随机
	if limit > 0 && out > limit {
		return limit
	}
	return out
}

// jitterDelayUp 只向上抖动 [d, 1.2d]：用于上游/协议明确要求的最小重试间隔，不能比它更早重试。
func jitterDelayUp(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return time.Duration(float64(d) * (1 + 0.2*rand.Float64())) //nolint:gosec // G404: 退避抖动不需要密码学随机
}

// logFailoverBudgetExhausted 记录一次「重试预算用尽」：请求不再发起新的上游尝试，把最后一次上游错误返回给客户端。
func logFailoverBudgetExhausted(log *zap.Logger, reason string, accountID int64, upstreamStatus int, b *failoverBudget) {
	if log == nil {
		return
	}
	log.Warn("gateway.failover_budget_exhausted",
		zap.String("reason", reason),
		zap.Int64("account_id", accountID),
		zap.Int("upstream_status", upstreamStatus),
		zap.Int("attempts", b.attempts),
		zap.Int("max_attempts", b.settings.maxAttempts),
		zap.Duration("elapsed", b.elapsed(b.now())),
		zap.Duration("max_elapsed", b.settings.maxElapsed),
	)
}

// markFailoverBudgetExhausted 标记这次错误是「重试预算用尽」后返回给客户端的（不是候选账号自然耗尽）。
// 透传上游 5xx 的 handler 据此补一个 5–10 秒的 Retry-After（见 retry_after.go）。
func markFailoverBudgetExhausted(err *service.UpstreamFailoverError) {
	if err != nil {
		err.BudgetExhausted = true
	}
}
