package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
)

// TempUnscheduler 用于 HandleFailoverError 中同账号重试耗尽后的临时封禁。
// GatewayService 隐式实现此接口。
type TempUnscheduler interface {
	TempUnscheduleRetryableError(ctx context.Context, accountID int64, failoverErr *service.UpstreamFailoverError)
}

// FailoverAction 表示 failover 错误处理后的下一步动作
type FailoverAction int

const (
	// FailoverContinue 继续循环（同账号重试或切换账号，调用方统一 continue）
	FailoverContinue FailoverAction = iota
	// FailoverExhausted 切换次数耗尽（调用方应返回错误响应）
	FailoverExhausted
	// FailoverCanceled context 已取消（调用方应直接 return）
	FailoverCanceled
)

const (
	// maxSameAccountRetries 同账号重试次数默认上限（针对 RetryableOnSameAccount 错误）。
	// 生产调用方通常传入账号级配置 account.GetPoolModeRetryCount()，该常量仅作兜底/测试默认值。
	maxSameAccountRetries = 3
	// sameAccountRetryDelay 同账号重试间隔
	sameAccountRetryDelay = 500 * time.Millisecond
	// maxRequestScopedRetryDelay 同账号/瞬时错误指数退避的单次等待上限。
	maxRequestScopedRetryDelay = 30 * time.Second
	// singleAccountBackoffDelay 单账号分组 503 退避重试固定延时。
	// Service 层在 SingleAccountRetry 模式下已做充分原地重试（最多 3 次、总等待 30s），
	// Handler 层只需短暂间隔后重新进入 Service 层即可。
	singleAccountBackoffDelay = 2 * time.Second
	// maxProfitVetoAttempts 单次请求内允许的分组利润门终检否决次数上限。
	// 利润否决不产生上游请求，因此不会推进 SwitchCount；没有独立上限的话，
	// 「选号 → 终检否决 → 重选」在候选池与账号快照短暂不一致时可以空转很久。
	// 取值与 maxAccountSwitches 默认值一致：混合定价的大分组仍有充分重选机会，
	// 同时把整池越线时的无谓选号开销限制在常数级。
	maxProfitVetoAttempts = 10
	// fillSchedulingSafetySwitchLimit is an emergency guard for the production
	// fill-scheduling loops.  The configured max_account_switches value used to
	// be a hard stop, which could return before the scheduler had tried all
	// eligible accounts.  Fill scheduling now ends when the selection query has
	// no candidates left; this high limit only protects against a broken/stale
	// exclusion path causing an infinite loop.
	fillSchedulingSafetySwitchLimit = 1024
)

// fillSchedulingSwitchBudget turns the legacy switch setting into a safety
// floor.  A value of zero still gets a bounded budget, while an explicitly
// larger value remains respected for installations with unusually large pools.
func fillSchedulingSwitchBudget(configured int) int {
	if configured < fillSchedulingSafetySwitchLimit {
		return fillSchedulingSafetySwitchLimit
	}
	return configured
}

// fillSchedulingSwitchAllowed reports whether another account may be tried.
// Candidate exhaustion is the normal termination condition; callers should
// still invoke account selection after this check so the last error can be
// returned with the correct upstream context.
func fillSchedulingSwitchAllowed(switchCount, configured int) bool {
	return switchCount < fillSchedulingSwitchBudget(configured)
}

// NewFillFailoverState creates the production failover state used by fill
// scheduling.  NewFailoverState remains intentionally strict for unit tests
// and callers that explicitly need the legacy bounded behavior.
func NewFillFailoverState(maxSwitches int, hasBoundSession bool) *FailoverState {
	state := NewFailoverState(fillSchedulingSwitchBudget(maxSwitches), hasBoundSession)
	state.fillScheduling = true
	return state
}

// NewFillFailoverStateForBodySize creates the production fill-scheduling
// failover state with a body-size-aware attempt cap for >= 1 MiB payloads.
func NewFillFailoverStateForBodySize(maxSwitches int, hasBoundSession bool, bodyLen int) *FailoverState {
	state := NewFillFailoverState(maxSwitches, hasBoundSession)
	state.budget = newFailoverBudgetForBodySize(bodyLen)
	return state
}

// ResetForFallbackGroup resets per-group account selection and switch counters
// when moving to a configured fallback group while preserving the request-scoped
// failover budget (total attempts and elapsed deadline).
func (s *FailoverState) ResetForFallbackGroup() {
	s.SwitchCount = 0
	s.FailedAccountIDs = make(map[int64]struct{})
	s.SameAccountRetryCount = make(map[int64]int)
	s.LastFailoverErr = nil
	s.ForceCacheBilling = false
	s.profitVetoedAccountIDs = make(map[int64]struct{})
	s.profitVetoCount = 0
}

// profitVetoExhaustedMessage 是利润否决次数耗尽时返回给客户端的文案。
// 语义上等同于「无可用账号」：候选账号都不满足分组的利润约束。
const profitVetoExhaustedMessage = "No available accounts: all candidates rejected by group profit control"

func appendUpstreamRetryAfterField(fields []zap.Field, failoverErr *service.UpstreamFailoverError) []zap.Field {
	if failoverErr != nil && failoverErr.UpstreamRetryAfter > 0 {
		return append(fields, zap.Duration("upstream_retry_after", failoverErr.UpstreamRetryAfter))
	}
	return fields
}

// wsSameAccountRetryAllowed preserves the WebSocket retry contract: an OAuth
// 429 deadline or a request-scoped transient failure may use the existing
// retry budget. The caller checks that the current turn can be replayed.
func wsSameAccountRetryAllowed(account *service.Account, failoverErr *service.UpstreamFailoverError, retryCount int) bool {
	if account == nil || failoverErr == nil {
		return false
	}
	if (failoverErr.StatusCode != http.StatusTooManyRequests || failoverErr.SameAccountRetryDeadline.IsZero()) && !failoverErr.RequestScopedTransient {
		return false
	}
	return sameAccountRetryAllowed(failoverErr, retryCount, effectiveSameAccountRetryLimit(failoverErr, account))
}

// sameAccountRetryDelayFor 返回第 retryCount 次同账号重试之前的基础等待时间（不含抖动）：
//   - 错误自带的最小间隔（如 OAuth 429 的 Retry-After）：照用，上限 30s；
//   - 请求级瞬时故障：500ms 起每次翻倍，上限 30s；
//   - 其余（池模式同账号重试）：gateway.retry_guard.backoff_base_ms 起每次翻倍，上限 backoff_max_ms。
//
// 实际等待用 sameAccountRetryWait（在基础值上加抖动）。
func sameAccountRetryDelayFor(failoverErr *service.UpstreamFailoverError, retryCount int) time.Duration {
	if failoverErr == nil {
		return sameAccountRetryDelay
	}
	if failoverErr.SameAccountRetryDelay > 0 {
		if failoverErr.SameAccountRetryDelay > maxRequestScopedRetryDelay {
			return maxRequestScopedRetryDelay
		}
		return failoverErr.SameAccountRetryDelay
	}
	if !failoverErr.RequestScopedTransient {
		return poolRetryBackoff(retryCount)
	}
	if retryCount <= 1 {
		return sameAccountRetryDelay
	}

	delay := sameAccountRetryDelay
	for i := 1; i < retryCount; i++ {
		if delay >= maxRequestScopedRetryDelay/2 {
			return maxRequestScopedRetryDelay
		}
		delay *= 2
	}
	return delay
}

// sameAccountRetryWait 是同账号重试实际要睡的时间：基础值 + 抖动，睡眠本身必须用 sleepWithContext / select ctx.Done()。
// 上游/协议明确给出的最小间隔只向上抖动（不能比它更早重试）；默认退避在 [0.8, 1.2] 倍内抖动并以 backoff_max_ms 封顶。
func sameAccountRetryWait(failoverErr *service.UpstreamFailoverError, retryCount int) time.Duration {
	base := sameAccountRetryDelayFor(failoverErr, retryCount)
	if failoverErr != nil && (failoverErr.SameAccountRetryDelay > 0 || failoverErr.RequestScopedTransient) {
		return jitterDelayUp(base)
	}
	return jitterDelay(base, currentRetryGuard().backoffMax)
}

// accountCircuitGate 由能回答「这个账号刚刚是否被错误率断路器停掉」的服务实现（GatewayService / OpenAIGatewayService）。
type accountCircuitGate interface {
	AccountCircuitOpen(accountID int64) bool
}

// accountCircuitOpen 在重试前重新检查账号：断路器一旦打开，在途请求立刻停止对它的同账号重试，
// 改为把它加入本请求的排除集、直接换号（或结束）。不满足接口的服务（测试替身）按「未熔断」处理。
func accountCircuitOpen(svc any, accountID int64) bool {
	gate, ok := svc.(accountCircuitGate)
	return ok && gate.AccountCircuitOpen(accountID)
}

func sameAccountRetryAllowed(failoverErr *service.UpstreamFailoverError, retryCount, retryLimit int) bool {
	if failoverErr == nil || !failoverErr.RetryableOnSameAccount {
		return false
	}
	// The account setting is the attempt budget. A deadline only shortens the
	// time in which those attempts may start; it must never turn an explicit
	// zero into an unbounded retry loop.
	if retryLimit <= 0 || !sameAccountRetryDeadlineAllows(failoverErr) {
		return false
	}
	// Error-specific caps (Grok capacity/stream-idle) remain hard limits even
	// when the error also carries a freshly reconstructed deadline.
	if failoverErr.SameAccountRetryMax > 0 {
		if failoverErr.SameAccountRetryMax < retryLimit {
			retryLimit = failoverErr.SameAccountRetryMax
		}
	}
	return retryCount < retryLimit
}

// sameAccountRetryDeadlineAllows prevents a retry from starting after the
// service-provided same-account retry window has elapsed.
func sameAccountRetryDeadlineAllows(failoverErr *service.UpstreamFailoverError) bool {
	return failoverErr == nil || failoverErr.SameAccountRetryDeadline.IsZero() || time.Now().Before(failoverErr.SameAccountRetryDeadline)
}

// effectiveSameAccountRetryLimit applies an error-specific cap without
// overriding an explicit account setting of zero (which disables retries).
func effectiveSameAccountRetryLimit(failoverErr *service.UpstreamFailoverError, account *service.Account) int {
	if account == nil {
		return 0
	}
	limit := account.GetPoolModeRetryCount()
	if limit > 0 && failoverErr != nil && failoverErr.SameAccountRetryMax > 0 && failoverErr.SameAccountRetryMax < limit {
		return failoverErr.SameAccountRetryMax
	}
	return limit
}

// poolModeSameAccountRetry returns the next retry number and delay when an
// upstream error is eligible for the account's pool-mode retry budget.  Keeping
// this decision in one helper prevents endpoint-specific loops from silently
// skipping the configured same-account retries.
func poolModeSameAccountRetry(account *service.Account, failoverErr *service.UpstreamFailoverError, retryCount int) (nextCount int, delay time.Duration, ok bool) {
	if failoverErr == nil || !failoverErr.RetryableOnSameAccount {
		return 0, 0, false
	}
	limit := effectiveSameAccountRetryLimit(failoverErr, account)
	if !sameAccountRetryAllowed(failoverErr, retryCount, limit) {
		return 0, 0, false
	}
	nextCount = retryCount + 1
	return nextCount, sameAccountRetryWait(failoverErr, nextCount), true
}

// FailoverState 跨循环迭代共享的 failover 状态
type FailoverState struct {
	SwitchCount           int
	MaxSwitches           int
	FailedAccountIDs      map[int64]struct{}
	SameAccountRetryCount map[int64]int
	LastFailoverErr       *service.UpstreamFailoverError
	ForceCacheBilling     bool
	hasBoundSession       bool
	// boundAccountID 是请求开始时粘性会话绑定的账号（无绑定为 0），
	// 供 ForceCacheBillingFor 判断最终服务账号是否就是原绑定账号。
	boundAccountID int64

	// profitVetoedAccountIDs 记录被分组利润门终检否决的账号，是 FailedAccountIDs
	// 的子集。之所以单独维护：HandleSelectionExhausted 的 503 退避分支会清空
	// FailedAccountIDs，而利润否决在同一请求内的判定不会改变（下游倍率 D 已在
	// 请求开始冻结），被清空的账号会被立即重选并再次否决，形成没有任何上游请求、
	// SwitchCount 也不前进的活锁。清空后必须把它们放回排除集。
	profitVetoedAccountIDs map[int64]struct{}
	// profitVetoCount 本次请求累计的利润否决次数，用于 maxProfitVetoAttempts 上限。
	profitVetoCount int
	fillScheduling  bool

	// budget 是单个请求的重试硬上限（总尝试次数 + 总耗时），见 retry_guard.go。
	budget failoverBudget
}

// NewFailoverState 创建 failover 状态
func NewFailoverState(maxSwitches int, hasBoundSession bool) *FailoverState {
	return &FailoverState{
		MaxSwitches:            maxSwitches,
		FailedAccountIDs:       make(map[int64]struct{}),
		SameAccountRetryCount:  make(map[int64]int),
		hasBoundSession:        hasBoundSession,
		profitVetoedAccountIDs: make(map[int64]struct{}),
		budget:                 newFailoverBudget(),
	}
}

// SetBoundAccountID 记录请求开始时粘性会话绑定的账号 ID。
// 仅在 hasBoundSession 为 true 时生效；调用方传入的 ID 必须在 failover
// 循环改写本地绑定变量之前取得。
func (s *FailoverState) SetBoundAccountID(accountID int64) {
	if s.hasBoundSession && accountID > 0 {
		s.boundAccountID = accountID
	}
}

// ForceCacheBillingFor 返回由 accountID 完成本次请求时是否强制缓存计费。
// failover 后最终回到粘性会话原绑定账号时，该账号的上游 usage 已如实反映
// 缓存命中，不再把 input_tokens 转为 cache_read 计费；其余情况沿用
// ForceCacheBilling。
func (s *FailoverState) ForceCacheBillingFor(accountID int64) bool {
	if !s.ForceCacheBilling {
		return false
	}
	return s.boundAccountID == 0 || accountID != s.boundAccountID
}

// RecordProfitVeto 记录一次分组利润门终检否决：把账号加入排除列表（同时登记到
// 利润否决集，使其不被 503 退避分支清掉）并递增否决计数。
//
// 返回 FailoverContinue 表示调用方可以继续重选下一个账号；返回 FailoverExhausted
// 表示本次请求的利润否决次数已达上限，调用方应按「无可用账号」终止，
// 不得继续 continue。
func (s *FailoverState) RecordProfitVeto(accountID int64) FailoverAction {
	s.FailedAccountIDs[accountID] = struct{}{}
	if s.profitVetoedAccountIDs == nil {
		s.profitVetoedAccountIDs = make(map[int64]struct{})
	}
	s.profitVetoedAccountIDs[accountID] = struct{}{}
	s.profitVetoCount++
	if s.profitVetoCount >= maxProfitVetoAttempts {
		return FailoverExhausted
	}
	return FailoverContinue
}

// ProfitVetoCount 返回本次请求累计的利润否决次数（供日志使用）。
func (s *FailoverState) ProfitVetoCount() int { return s.profitVetoCount }

// allExclusionsAreProfitVetoed 判断排除列表是否已全部由利润门否决贡献。
// 此时清空 FailedAccountIDs 会被原样恢复，退避重试不会带来任何新候选。
func (s *FailoverState) allExclusionsAreProfitVetoed() bool {
	if len(s.profitVetoedAccountIDs) == 0 || len(s.FailedAccountIDs) == 0 {
		return false
	}
	for id := range s.FailedAccountIDs {
		if _, ok := s.profitVetoedAccountIDs[id]; !ok {
			return false
		}
	}
	return true
}

// hasMixedProfitVetoExclusions reports the only multi-account case where the
// legacy 503 backoff is still useful: at least one account was rejected by the
// profit gate, while another account was rejected by a real upstream failure.
// Clearing the latter after the cooldown gives it a chance to recover, while a
// pool made entirely of upstream failures remains exhausted and is never
// endlessly reintroduced.
func (s *FailoverState) hasMixedProfitVetoExclusions() bool {
	if s == nil || len(s.FailedAccountIDs) <= 1 || len(s.profitVetoedAccountIDs) == 0 {
		return false
	}
	for id := range s.FailedAccountIDs {
		if _, profitVetoed := s.profitVetoedAccountIDs[id]; !profitVetoed {
			return true
		}
	}
	return false
}

// stampFailoverErrRedaction snapshots the active group's upstream-error
// redaction policy onto err so a subsequent key-route switch to a less strict
// group cannot weaken redaction when rendering the retained error (CWE-209).
func stampFailoverErrRedaction(c *gin.Context, err *service.UpstreamFailoverError) {
	if err == nil || c == nil {
		return
	}
	if service.ContextShouldRedactUpstreamErrors(c) {
		err.RedactUpstreamErrors = true
	}
}

// applyFailoverErrorRedaction enforces the stricter redaction policy between
// the retained error's originating group and the currently bound request group.
func applyFailoverErrorRedaction(c *gin.Context, failoverErr *service.UpstreamFailoverError) func() {
	if c == nil || failoverErr == nil || !failoverErr.RedactUpstreamErrors {
		return func() {}
	}
	prevForce, hadPrevForce := c.Get(service.ForceRedactUpstreamErrorsGinKey)
	prevReq := c.Request
	c.Set(service.ForceRedactUpstreamErrorsGinKey, true)
	if prevReq != nil {
		c.Request = prevReq.WithContext(service.WithForceRedactUpstreamErrors(prevReq.Context()))
	}
	return func() {
		if prevReq != nil {
			c.Request = prevReq
		}
		if hadPrevForce {
			c.Set(service.ForceRedactUpstreamErrorsGinKey, prevForce)
		} else {
			// Never mutate c.Keys directly without gin.Context's unexported mu:
			// usageInflightSweeper concurrently calls c.Get() while requests are
			// active, so an unlocked delete(c.Keys, ...) crashes the process with
			// "fatal error: concurrent map read and map write". Setting false
			// restores fall-through behavior in ContextShouldRedactUpstreamErrors
			// under gin.Context.mu.
			c.Set(service.ForceRedactUpstreamErrorsGinKey, false)
		}
	}
}

// recordLastFailoverErrForContext snapshots the active group's redaction policy
// onto next before recording it as the latest failover error.
func recordLastFailoverErrForContext(c *gin.Context, current **service.UpstreamFailoverError, next *service.UpstreamFailoverError) {
	stampFailoverErrRedaction(c, next)
	recordLastFailoverErr(current, next)
}

// recordLastFailoverErr records the latest failover error while avoiding
// clobbering an observed upstream HTTP failure with a pre-inference local skip
// or local credential-acquisition error (StatusCode == 0).
func recordLastFailoverErr(current **service.UpstreamFailoverError, next *service.UpstreamFailoverError) {
	if current == nil || next == nil {
		return
	}
	if *current != nil && !(*current).LocalSkipWithoutUpstream && (*current).StatusCode >= http.StatusBadRequest &&
		(next.LocalSkipWithoutUpstream || (next.StatusCode == 0 && next.IsCredentialFailure())) {
		return
	}
	*current = next
}

// HandleFailoverError 处理 UpstreamFailoverError，返回下一步动作。
// 包含：缓存计费判断、同账号重试、临时封禁、切换计数、Antigravity 延时。
func (s *FailoverState) HandleFailoverError(
	ctx context.Context,
	gatewayService TempUnscheduler,
	accountID int64,
	platform string,
	retryLimit int,
	failoverErr *service.UpstreamFailoverError,
) FailoverAction {
	// 客户端已断开：failover 只会用已取消的 context 重新选号并必然失败，
	// 不应再被当成账号耗尽处理（误报 502）。
	if ctx != nil && ctx.Err() != nil {
		return FailoverCanceled
	}
	if failoverErr != nil {
		if redact, bound := service.ContextGroupRedactUpstreamErrors(ctx); bound && redact {
			failoverErr.RedactUpstreamErrors = true
		}
	}
	recordLastFailoverErr(&s.LastFailoverErr, failoverErr)
	if failoverErr == nil || !failoverErr.ShouldRetryNextAccount() {
		return FailoverExhausted
	}

	// 重试硬上限：每进入一次这里就是一次上游尝试失败。总尝试次数或总耗时（从第一次失败起算）用尽后
	// 不再发起新的尝试，直接把最后一次上游错误交给调用方返回（客户端自己的重试由 Retry-After 去退避）。
	if reason := s.budget.spend(s.budget.now()); reason != "" {
		logger.FromContext(ctx).Warn("gateway.failover_budget_exhausted",
			zap.String("reason", reason),
			zap.Int64("account_id", accountID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.Int("attempts", s.budget.attempts),
			zap.Int("max_attempts", s.budget.settings.maxAttempts),
			zap.Duration("elapsed", s.budget.elapsed(s.budget.now())),
			zap.Duration("max_elapsed", s.budget.settings.maxElapsed),
		)
		markFailoverBudgetExhausted(s.LastFailoverErr)
		return FailoverExhausted
	}

	// 同账号重试不算切换账号，粘性会话仅在实际切换时强制缓存计费。
	retryCount := s.SameAccountRetryCount[accountID]
	sameAccountRetry := !service.PreferAlternativeUpstream(ctx) && sameAccountRetryAllowed(failoverErr, retryCount, retryLimit)
	// 重试前重新检查账号：它刚被断路器停掉的话，不再对它做同账号重试，直接走换号。
	if sameAccountRetry && accountCircuitOpen(gatewayService, accountID) {
		sameAccountRetry = false
		logger.FromContext(ctx).Warn("gateway.failover_same_account_retry_skipped_circuit_open",
			zap.Int64("account_id", accountID),
			zap.Int("upstream_status", failoverErr.StatusCode),
		)
	}
	if needForceCacheBilling(s.hasBoundSession, failoverErr, sameAccountRetry) {
		s.ForceCacheBilling = true
	}

	// 同账号重试：对 RetryableOnSameAccount 的临时性错误，先在同一账号上重试。
	// 重试次数上限 retryLimit 由调用方传入（账号级 pool_mode_retry_count 配置）。
	if sameAccountRetry {
		s.SameAccountRetryCount[accountID]++
		retryDelay := sameAccountRetryWait(failoverErr, s.SameAccountRetryCount[accountID])
		retryFields := appendUpstreamRetryAfterField([]zap.Field{
			zap.Int64("account_id", accountID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.Int("same_account_retry_count", s.SameAccountRetryCount[accountID]),
			zap.Int("same_account_retry_max", retryLimit),
			zap.Duration("retry_delay", retryDelay),
		}, failoverErr)
		logger.FromContext(ctx).Warn("gateway.failover_same_account_retry", retryFields...)
		if !sleepWithContext(ctx, retryDelay) {
			return FailoverCanceled
		}
		return FailoverContinue
	}

	// 同账号重试用尽，执行临时封禁
	if failoverErr.RetryableOnSameAccount && !service.PreferAlternativeUpstream(ctx) {
		gatewayService.TempUnscheduleRetryableError(ctx, accountID, failoverErr)
	}

	// 加入失败列表
	s.FailedAccountIDs[accountID] = struct{}{}

	// 检查是否耗尽
	if s.SwitchCount >= s.MaxSwitches {
		return FailoverExhausted
	}

	// 递增切换计数
	s.SwitchCount++
	switchFields := appendUpstreamRetryAfterField([]zap.Field{
		zap.Int64("account_id", accountID),
		zap.Int("upstream_status", failoverErr.StatusCode),
		zap.Int("switch_count", s.SwitchCount),
		zap.Int("max_switches", s.MaxSwitches),
	}, failoverErr)
	logger.FromContext(ctx).Warn("gateway.failover_switch_account", switchFields...)

	// Antigravity 平台换号线性递增延时
	if platform == service.PlatformAntigravity {
		delay := time.Duration(s.SwitchCount-1) * time.Second
		if !sleepWithContext(ctx, delay) {
			return FailoverCanceled
		}
	}

	return FailoverContinue
}

// HandleSelectionExhausted 处理选号失败（所有候选账号都在排除列表中）时的退避重试决策。
// 针对 Antigravity 单账号分组的 503 (MODEL_CAPACITY_EXHAUSTED) 场景：
// 清除排除列表、等待退避后重新选号。
//
// 返回 FailoverContinue 时，调用方应设置 SingleAccountRetry context 并 continue。
// 返回 FailoverExhausted 时，调用方应返回错误响应。
// 返回 FailoverCanceled 时，调用方应直接 return。
func (s *FailoverState) HandleSelectionExhausted(ctx context.Context) FailoverAction {
	// 客户端已断开时选号失败是 context canceled 的必然结果，
	// 不代表账号耗尽，直接按取消终止。
	if ctx.Err() != nil {
		return FailoverCanceled
	}
	// Fill scheduling already applies each account's explicit same-account
	// retry budget in HandleFailoverError and keeps failed accounts excluded.
	// Clearing that exclusion set here silently revisits the same account after
	// its configured budget (including an explicit zero) is exhausted. Once the
	// candidate query is empty, the pool has therefore reached its real end.
	if s.fillScheduling {
		return FailoverExhausted
	}

	if s.LastFailoverErr != nil &&
		s.LastFailoverErr.StatusCode == http.StatusServiceUnavailable &&
		s.SwitchCount <= s.MaxSwitches &&
		// A multi-account pool must not clear its exclusion set after every
		// candidate returned 503: doing so revisits already exhausted accounts
		// instead of returning the final upstream error.  The sole multi-account
		// exception is a mixed profit-veto/real-failure set, where clearing the
		// real failure is required to preserve the existing profit-gate recovery
		// behavior.
		(len(s.FailedAccountIDs) <= 1 || s.hasMixedProfitVetoExclusions()) {
		// 重试预算已用尽（尝试次数/总耗时）：不再清空排除集重来。
		if reason := s.budget.exhaustedReason(s.budget.now()); reason != "" {
			logger.FromContext(ctx).Warn("gateway.failover_budget_exhausted",
				zap.String("reason", reason),
				zap.Int("attempts", s.budget.attempts),
				zap.Int("max_attempts", s.budget.settings.maxAttempts),
				zap.Duration("elapsed", s.budget.elapsed(s.budget.now())),
			)
			markFailoverBudgetExhausted(s.LastFailoverErr)
			return FailoverExhausted
		}

		// 排除列表全由利润门否决贡献时，清空后会被原样恢复：退避重试拿不到
		// 任何新候选，而利润否决不推进 SwitchCount，退避条件将永远成立。
		// 这里直接判定耗尽，避免每 2s 空转一轮的活锁。
		if s.allExclusionsAreProfitVetoed() {
			logger.FromContext(ctx).Warn("gateway.failover_selection_exhausted_by_profit_veto",
				zap.Int("profit_veto_count", s.profitVetoCount),
				zap.Int("excluded_accounts", len(s.FailedAccountIDs)),
			)
			return FailoverExhausted
		}

		logger.FromContext(ctx).Warn("gateway.failover_single_account_backoff",
			zap.Duration("backoff_delay", singleAccountBackoffDelay),
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		if !sleepWithContext(ctx, singleAccountBackoffDelay) {
			return FailoverCanceled
		}
		logger.FromContext(ctx).Warn("gateway.failover_single_account_retry",
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		s.FailedAccountIDs = make(map[int64]struct{})
		// 利润门否决的账号不参与退避重试的解除：判定依据（冻结的下游倍率）在
		// 同一请求内不变，放它们回池只会被再次否决。
		for id := range s.profitVetoedAccountIDs {
			s.FailedAccountIDs[id] = struct{}{}
		}
		return FailoverContinue
	}
	return FailoverExhausted
}

// needForceCacheBilling 判断 failover 时是否需要强制缓存计费。
// 粘性会话实际切换账号、或上游明确标记时，将 input_tokens 转为 cache_read 计费。
func needForceCacheBilling(hasBoundSession bool, failoverErr *service.UpstreamFailoverError, sameAccountRetry bool) bool {
	return (hasBoundSession && !sameAccountRetry) || (failoverErr != nil && failoverErr.ForceCacheBilling)
}

// failoverClientGone 判断下游客户端是否已断开（请求 context 已取消）。
// 客户端断开后 failover 必须静默终止：用已取消的 context 重新选号只会得到
// context.Canceled，并被误报成账号耗尽（通用 502）；上游 detach 的在途请求
// 照常完成计费，但不再为无人接收的响应启动新的上游尝试。
// 响应尚未提交时把状态码标记为 499（client closed request），供访问日志归类。
func failoverClientGone(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Context().Err() == nil {
		return false
	}
	// 先停 compact 心跳（接管 ResponseWriter，建立 happens-before），与
	// handleStreamingAwareError/errorResponse 等终结路径对齐，避免心跳
	// goroutine 与下面的状态标记并发触碰同一 writer。心跳已提交 200 时
	// 状态码已固化，不再标 499。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		return true
	}
	if !c.Writer.Written() {
		c.Status(statusClientClosedRequest)
	}
	return true
}

// sleepWithContext 等待指定时长，返回 false 表示 context 已取消。
func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
