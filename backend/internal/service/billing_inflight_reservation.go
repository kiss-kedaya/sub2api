package service

import (
	"context"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

// InflightBalanceReservationCache 余额在途预留的缓存能力（可选）。
// BillingCache 的 Redis 实现同时实现此接口；未实现时在途预留自动关闭（fail-open）。
type InflightBalanceReservationCache interface {
	// ReserveInflightBalance 原子地：清理过期预留；若用户已有在途预留且
	// balance - sum(在途) < amount 则拒绝；否则登记 requestID 的预留（ttl 后自动失效）。
	// 返回是否放行以及登记前的在途合计。
	ReserveInflightBalance(ctx context.Context, userID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error)
	// ReleaseInflightBalance 释放 requestID 的预留（幂等）。
	ReleaseInflightBalance(ctx context.Context, userID int64, requestID string) error
}

// InflightBalanceReservationRenewer 可选：续期仍存活的预留（流式长请求期间防止 TTL 过期）。
type InflightBalanceReservationRenewer interface {
	// RenewInflightBalance 若 requestID 仍存在则把其过期时间推迟到 now+ttl；返回是否仍存在。
	RenewInflightBalance(ctx context.Context, userID int64, requestID string, ttl time.Duration) (bool, error)
}

// InflightBalanceActivityChecker 可选：检查用户是否存在尚未过期的在途余额预留。
type InflightBalanceActivityChecker interface {
	HasActiveInflightBalance(ctx context.Context, userID int64) (bool, error)
}

// InflightBalanceFence 可选：原子校验用户无活跃在途预留并挂起短期互斥栅栏，
// 在钱包扣款事务提交且余额缓存失效前阻断新的 ReserveInflightBalance 准入。
type InflightBalanceFence interface {
	AcquireInflightBalanceFence(ctx context.Context, userID int64, token string, ttl time.Duration) (bool, error)
	ReleaseInflightBalanceFence(ctx context.Context, userID int64, token string) error
}

// InflightBalanceFenceRenewer 可选：按持有者 token 原子续期钱包变更互斥栅栏 TTL，
// 防止长事务或锁等待超过初始 TTL 后提前放行并发网关请求。
type InflightBalanceFenceRenewer interface {
	RenewInflightBalanceFence(ctx context.Context, userID int64, token string, ttl time.Duration) (bool, error)
}

// InflightBalanceFenceChecker 可选：检查用户是否存在活跃的钱包变更互斥栅栏。
// 即使 BILLING_BALANCE_PREAUTHORIZATION_ENABLED=false，网关准入检查也通过该接口
// 在钱包扣款栅栏期间阻断新请求进入，与 AcquireUserSlot 形成无竞态双向互斥。
type InflightBalanceFenceChecker interface {
	HasActiveInflightBalanceFence(ctx context.Context, userID int64) (bool, error)
}

const (
	defaultInflightReservationTTL          = 15 * time.Minute
	defaultInflightDefaultMaxTokens        = 8192
	defaultInflightMultiTurnMaxInputTokens = 200000
	inflightReservationReleaseTimeout      = 2 * time.Second
	inflightReservationReserveTimeout      = 2 * time.Second
	inflightReservationRenewTimeout        = 2 * time.Second
	inflightInputBytesPerTokenEstimate     = 4
	inflightUnpricedLogInterval            = time.Minute
	// inflightDefaultMinInputTokens 输入估算下限的兜底值。
	//
	// 上游 Codex / Responses 渠道会在客户端 body 之外注入固定上下文，实测
	// 99B 的最小请求最终 prompt_tokens≈4387。不设下限时预留只有实际的 1/50，
	// 小额余额并发会被成倍透支。这里取 4096（略低于观测值，覆盖注入量）。
	inflightDefaultMinInputTokens = 4096
)

// InflightReservation 一次请求的在途预留句柄。
//
// 生命周期（引用计数，归零时释放一次）：
//   - 创建时持有 1 个「handler」引用，并启动续期协程（每 ttl/3 续期一次）。
//   - handler 提交计费任务时通过 Acquire 再取一个引用，由计费任务在余额缓存
//     实际扣减之后归还（任务被丢弃时由提交方立即归还）。
//   - handler 返回时调用 HandlerDone：停止续期并归还 handler 引用。
//
// 因此预留会一直保持到「handler 结束 且 所有计费任务已完成扣减」，
// 从而消除「handler 已返回、异步计费尚未落地」窗口内的透支。handler 结束后
// 不再续期，所以最长持有时间受 TTL 约束（计费任务卡死时预留自动过期）。
// 所有方法对 nil 接收者安全。
type InflightReservation struct {
	cache     InflightBalanceReservationCache
	teamCache TeamInflightBalanceReservationCache
	userID    int64
	teamID    int64
	requestID string
	amount    float64
	ttl       time.Duration

	// key 级 USD 配额维度（可选）：与余额在途相互独立，quota>0 的 key 始终预占，
	// 详见 billing_api_key_quota.go。cache/quotaCache 只会有一个或两个同时非空。
	quotaCache APIKeyQuotaReservationCache
	apiKeyID   int64

	// 各维度实际登记到 Redis 的预留金额（用于智能路由切组补差）。
	quotaAmount   float64
	balanceAmount float64

	// extras 挂载由智能路由切组补差或固定扣费增量产生的附加预留，
	// 与主预留共享 HandlerDone（停止续期）与 Release（主引用归零释放）生命周期。
	mu          sync.Mutex
	extras      []*InflightReservation
	handlerDone bool
	released    bool

	refs        atomic.Int64
	releaseOnce sync.Once
	stopOnce    sync.Once
	closeOnce   sync.Once
	stopRenew   chan struct{}
	renewDone   chan struct{}
	// renewers 每个维度一个（余额 / key 配额），全部失效后停止续期。
	renewers []inflightRenewer
}

// inflightRenewer 续期回调；返回 false 表示该维度的预留已不存在，停止续期它。
type inflightRenewer func(ctx context.Context) (bool, error)

// Amount 预留金额。
func (r *InflightReservation) Amount() float64 {
	if r == nil {
		return 0
	}
	return r.amount
}

// QuotaAmount 返回在 key 配额维度实际预占的金额。
func (r *InflightReservation) QuotaAmount() float64 {
	if r == nil {
		return 0
	}
	return r.quotaAmount
}

// BalanceAmount 返回在余额维度实际预占的金额。
func (r *InflightReservation) BalanceAmount() float64 {
	if r == nil {
		return 0
	}
	return r.balanceAmount
}

// Attach 将同请求的增量预留（如智能路由切到更高倍率分组补差）挂到主预留上，
// 共享 HandlerDone（停止续期）与 Release（主预留所有 Acquire 引用释放后统一释放）生命周期。
// 无论 Attach 发生在 Acquire 之前还是之后，extra 都不会在主预留仍有在途引用时提前释放；
// 主预留已释放时立即释放 extra。
func (r *InflightReservation) Attach(extra *InflightReservation) {
	if extra == nil || extra == r {
		return
	}
	if r == nil {
		extra.Release()
		return
	}
	r.mu.Lock()
	if r.released || r.refs.Load() <= 0 {
		r.mu.Unlock()
		extra.Release()
		return
	}
	stopExtraRenewal := r.handlerDone
	r.extras = append(r.extras, extra)
	r.mu.Unlock()
	if stopExtraRenewal {
		extra.stopRenewalTree()
	}
}

func (r *InflightReservation) snapshotExtras() []*InflightReservation {
	r.mu.Lock()
	if len(r.extras) == 0 {
		r.mu.Unlock()
		return nil
	}
	cp := make([]*InflightReservation, len(r.extras))
	copy(cp, r.extras)
	r.mu.Unlock()
	return cp
}

func (r *InflightReservation) stopRenewalTree() {
	if r == nil {
		return
	}
	r.stopRenewal()
	for _, extra := range r.snapshotExtras() {
		extra.stopRenewalTree()
	}
}

// Acquire 为一个异步计费任务增加引用；返回的 done 幂等，必须在任务结束（或被丢弃）时调用。
// 预留已释放时返回 no-op。
func (r *InflightReservation) Acquire() func() {
	if r == nil {
		return noopRelease
	}
	for {
		cur := r.refs.Load()
		if cur <= 0 {
			return noopRelease
		}
		if r.refs.CompareAndSwap(cur, cur+1) {
			break
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			r.decRef()
		})
	}
}

// HandlerDone handler 结束：停止续期（含已挂载的增量预留）并归还 handler 引用（幂等）。
// 若仍有 Acquire 持有的在途计费任务引用，主预留与全部 extras 会一并保持到最后一次 done() 归零。
func (r *InflightReservation) HandlerDone() {
	if r == nil {
		return
	}
	r.stopOnce.Do(func() {
		r.stopRenewal()
		r.mu.Lock()
		r.handlerDone = true
		extras := make([]*InflightReservation, len(r.extras))
		copy(extras, r.extras)
		r.mu.Unlock()
		for _, extra := range extras {
			extra.stopRenewalTree()
		}
		r.decRef()
	})
}

// Release 立即释放预留（幂等），不论引用计数。
func (r *InflightReservation) Release() {
	if r == nil {
		return
	}
	r.stopRenewal()
	r.mu.Lock()
	r.released = true
	extras := r.extras
	r.extras = nil
	r.mu.Unlock()
	r.releaseOnce.Do(func() {
		r.refs.Store(0)
		if r.cache != nil {
			relCtx, relCancel := context.WithTimeout(context.Background(), inflightReservationReleaseTimeout)
			if err := r.cache.ReleaseInflightBalance(relCtx, r.userID, r.requestID); err != nil {
				logger.LegacyPrintf("service.billing_cache", "Warning: inflight reservation release failed for user %d (expires by ttl): %v", r.userID, err)
			}
			relCancel()
		}
		if r.teamCache != nil && r.teamID > 0 {
			relCtx, relCancel := context.WithTimeout(context.Background(), inflightReservationReleaseTimeout)
			if err := r.teamCache.ReleaseTeamInflightBalance(relCtx, r.teamID, r.requestID); err != nil {
				logger.LegacyPrintf("service.billing_cache", "Warning: team inflight reservation release failed for team %d (expires by ttl): %v", r.teamID, err)
			}
			relCancel()
		}
		if r.quotaCache != nil {
			relCtx, relCancel := context.WithTimeout(context.Background(), inflightReservationReleaseTimeout)
			if err := r.quotaCache.ReleaseAPIKeyQuota(relCtx, r.apiKeyID, r.requestID); err != nil {
				logger.LegacyPrintf("service.billing_cache", "Warning: api key quota reservation release failed for key %d (expires by ttl): %v", r.apiKeyID, err)
			}
			relCancel()
		}
	})
	for _, extra := range extras {
		extra.Release()
	}
}

func (r *InflightReservation) decRef() {
	if r.refs.Add(-1) <= 0 {
		r.Release()
	}
}

func (r *InflightReservation) stopRenewal() {
	if r.stopRenew == nil {
		return
	}
	r.closeOnce.Do(func() { close(r.stopRenew) })
	<-r.renewDone
}

func (r *InflightReservation) startRenewal() {
	if len(r.renewers) == 0 {
		return
	}
	interval := r.ttl / 3
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	r.stopRenew = make(chan struct{})
	r.renewDone = make(chan struct{})
	renewers := r.renewers
	go func() {
		defer close(r.renewDone)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		alive := make([]bool, len(renewers))
		for i := range alive {
			alive[i] = true
		}
		for {
			select {
			case <-r.stopRenew:
				return
			case <-ticker.C:
				remaining := 0
				for i, renewer := range renewers {
					if !alive[i] {
						continue
					}
					ctx, cancel := context.WithTimeout(context.Background(), inflightReservationRenewTimeout)
					ok, err := renewer(ctx)
					cancel()
					if err != nil {
						logger.LegacyPrintf("service.billing_cache", "Warning: inflight reservation renew failed for request %s: %v", r.requestID, err)
						remaining++
						continue
					}
					if !ok {
						alive[i] = false
						continue
					}
					remaining++
				}
				if remaining == 0 {
					return
				}
			}
		}
	}()
}

type inflightReservationCtxKey struct{}

// WithInflightReservation 把预留句柄挂到 context 上，供计费任务提交时交接。
func WithInflightReservation(ctx context.Context, r *InflightReservation) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, inflightReservationCtxKey{}, r)
}

// InflightReservationFromContext 读取 context 中的预留句柄（可能为 nil）。
func InflightReservationFromContext(ctx context.Context) *InflightReservation {
	if ctx == nil {
		return nil
	}
	r, _ := ctx.Value(inflightReservationCtxKey{}).(*InflightReservation)
	return r
}

func noopRelease() {}

func (s *BillingCacheService) inflightReservationConfig() (config.InflightReservationConfig, bool) {
	if s == nil || s.cfg == nil {
		return config.InflightReservationConfig{}, false
	}
	cfg := s.cfg.Billing.InflightReservation
	if s.cfg.RunMode == config.RunModeSimple {
		return cfg, false
	}
	// 设置页优先。部署默认关时，后台打开也要登记预留，使用记录才有金额。
	cfg.Enabled = s.BillingPreauthorizationRuntime(context.Background()).InflightReservation
	if !cfg.Enabled {
		return cfg, false
	}
	return cfg, true
}

// InflightReservationEnabled 是否启用余额在途预留。
func (s *BillingCacheService) InflightReservationEnabled() bool {
	_, ok := s.inflightReservationConfig()
	return ok
}

// InflightReservationFailClosedOnUnpriced 无法估算费用时是否拒绝请求（默认 false = fail-open）。
func (s *BillingCacheService) InflightReservationFailClosedOnUnpriced() bool {
	cfg, ok := s.inflightReservationConfig()
	return ok && cfg.FailClosedOnUnpriced
}

// CapInflightBalanceReservation 返回应用单次余额在途预留上限（MaxReservationUSD）后的金额。
func (s *BillingCacheService) CapInflightBalanceReservation(estimate float64) float64 {
	if !validCost(estimate) {
		return 0
	}
	cfg, ok := s.inflightReservationConfig()
	if !ok {
		return 0
	}
	if cfg.MaxReservationUSD > 0 && estimate > cfg.MaxReservationUSD {
		return cfg.MaxReservationUSD
	}
	return estimate
}

// ReserveInflightBalance 简化封装：返回释放函数，不续期、不做计费交接（预留最长存活 TTL）。
func (s *BillingCacheService) ReserveInflightBalance(ctx context.Context, user *User, group *Group, subscription *UserSubscription, estimate float64) (func(), error) {
	r, err := s.reserveInflight(ctx, user, group, subscription, estimate, false)
	if err != nil {
		return noopRelease, err
	}
	if r == nil {
		return noopRelease, nil
	}
	return r.Release, nil
}

// ReserveInflight 在余额模式下为本次请求登记在途预留。
//
// 必须在 CheckBillingEligibility 通过后调用。返回的句柄可能为 nil（未预留）；
// 调用方须在 handler 结束时调用 HandlerDone（nil 安全）。
//
// 以下情况直接放行且不登记预留（fail-open，保持旧行为）：
// 开关关闭 / 简易模式 / 订阅模式 / estimate <= 0 / 缓存不支持 / 余额读取失败 / Redis 执行失败。
// 仅当 Redis 明确判定 缓存余额 - 在途合计 < estimate（且已有在途请求）时返回 ErrInsufficientBalance。
func (s *BillingCacheService) ReserveInflight(ctx context.Context, user *User, group *Group, subscription *UserSubscription, estimate float64) (*InflightReservation, error) {
	return s.reserveInflight(ctx, user, group, subscription, estimate, true)
}

func (s *BillingCacheService) reserveInflight(ctx context.Context, user *User, group *Group, subscription *UserSubscription, estimate float64, renew bool) (*InflightReservation, error) {
	// 余额在途预留的行为保持不变；key 配额维度由 ReserveAdmission 叠加。
	r, err := s.reserveAdmission(ctx, user, nil, group, subscription, estimate, renew)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// ============================================
// 费用估算
// ============================================

// InflightEstimateKind 估算口径。
type InflightEstimateKind int

const (
	// InflightEstimateToken 文本/对话类：输入估算 + 输出上限（按次渠道定价时按次计）。
	InflightEstimateToken InflightEstimateKind = iota
	// InflightEstimateImage 图片生成：按张计（取所有尺寸档最高单价）。
	InflightEstimateImage
	// InflightEstimatePerRequest 按次类（独立搜索等）：仅按渠道/分组按次价与搜索附加费，不做 token 估算。
	InflightEstimatePerRequest
	// InflightEstimateVideo 视频生成：按秒 × 条数（分组/模型视频价）。
	InflightEstimateVideo
	// InflightEstimateAudio 语音（tts/stt/realtime）：按 AudioMode/AudioUnits 计。
	InflightEstimateAudio
)

// InflightEstimateRequest 单请求估算输入。
type InflightEstimateRequest struct {
	Model     string
	BodyBytes int
	MaxTokens int
	Kind      InflightEstimateKind
	// Turns 多轮服务端循环（如 video_read）的最大推理轮次数；<=1 表示普通单轮。
	Turns int
	// ExtraTurnBodyBytes 后续轮次（turn >= 1）附加的帧/工具上下文预算字节数。
	ExtraTurnBodyBytes int
	// ServiceTier 请求声明的服务层级（如 priority / fast / ultrafast），用于多轮预留估算。
	ServiceTier string
	// ReasoningEffort 请求声明的推理强度，用于保守计入等级倍率。
	ReasoningEffort string
	// Units 按次/按张数量（<=0 视为 1）。
	Units int
	// SearchCalls 叠加的搜索次数（按分组 search_price_per_1k 计）。
	SearchCalls int
	// 视频：提供方、分辨率、时长（秒）、音频开关与输入媒体附加费信息。
	VideoProvider        string
	VideoResolution      string
	VideoDurationSeconds int
	VideoWithAudio       bool
	VideoInputImageCount int
	VideoHasInputVideo   bool
	// 音频：模式（tts/stt/realtime）与计量单位（百万字符/小时/分钟）。
	AudioMode  string
	AudioUnits float64
}

// inflightEstimateDeps 两种网关 service 共用的估算依赖。
type inflightEstimateDeps struct {
	cfg              *config.Config
	billing          *BillingService
	resolver         *ModelPricingResolver
	resolveMapping   func(ctx context.Context, groupID int64, model string) ChannelMappingResult
	userGroupRate    func(ctx context.Context, userID, groupID int64, groupDefault float64) float64
	apiKeyRate       func(ctx context.Context, apiKey *APIKey, groupID int64, groupDefault float64) float64
	subsiteImageRate func(ctx context.Context, apiKey *APIKey) (float64, bool)
	// accountMappedModels 返回调度器可选账号对 model 的账号级映射结果（去重，不含 model 本身）。
	// 准入时账号尚未选定，计费侧 billableModelWithFallback 会回退到实际转发模型（UpstreamModel，
	// 即账号映射后的模型），因此这里取所有候选映射模型的最高估算。
	// 仅在首选/渠道候选均无法定价（或 composite 分组）时才调用；实现只读调度器快照，
	// 不在请求路径上直接查库，也不按模型名缓存（内存不随请求模型名增长）。
	accountMappedModels func(ctx context.Context, apiKey *APIKey, model string) []string
}

// inflightSnapshotLister 调度器快照读取（与账号选择同源：Redis 快照，未命中时由快照服务自身回源并回填）。
type inflightSnapshotLister func(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]Account, error)

// inflightAccountMappedModelsFromSnapshot 基于调度器快照在内存中匹配账号级映射（支持通配规则）。
// resolvePlatform 返回与调度器一致的平台；无分组 API Key 使用调度器的未分组账号池（groupID=nil）。
func inflightAccountMappedModelsFromSnapshot(list inflightSnapshotLister, resolvePlatform func(ctx context.Context, apiKey *APIKey, model string) (string, bool, bool)) func(ctx context.Context, apiKey *APIKey, model string) []string {
	if list == nil || resolvePlatform == nil {
		return nil
	}
	return func(ctx context.Context, apiKey *APIKey, model string) []string {
		model = strings.TrimSpace(model)
		if apiKey == nil || model == "" {
			return nil
		}
		platform, forced, ok := resolvePlatform(ctx, apiKey, model)
		if !ok || platform == "" {
			return nil
		}
		accounts, err := list(ctx, apiKey.GroupID, platform, forced)
		if err != nil {
			return nil
		}
		return accountMappedModelsFrom(accounts, model)
	}
}

func accountMappedModelsFrom(accounts []Account, model string) []string {
	var seen map[string]struct{}
	var out []string
	for i := range accounts {
		if accounts[i].IsOpenAIPassthroughModelFilterEnabled() {
			continue
		}
		mapped, matched := accounts[i].ResolveMappedModel(model)
		mapped = strings.TrimSpace(mapped)
		if !matched || mapped == "" || mapped == model {
			continue
		}
		if seen == nil {
			seen = map[string]struct{}{}
		}
		if _, dup := seen[mapped]; dup {
			continue
		}
		seen[mapped] = struct{}{}
		out = append(out, mapped)
	}
	return out
}

var inflightUnpricedLastLog atomic.Int64

func logInflightUnpriced(model string, groupID *int64) {
	now := time.Now().UnixNano()
	last := inflightUnpricedLastLog.Load()
	if now-last < int64(inflightUnpricedLogInterval) || !inflightUnpricedLastLog.CompareAndSwap(last, now) {
		return
	}
	var gid int64
	if groupID != nil {
		gid = *groupID
	}
	logger.LegacyPrintf("service.billing_cache", "Warning: inflight reservation cannot price model=%q group=%d; request admitted without reservation (fail-open, throttled log)", model, gid)
}

// inflightBillingModelCandidates 与计费路径一致地挑选计费模型：
// 返回 primary（计费侧首选的计费模型）与 fallbacks（计费侧 billableModelWithFallback
// 在首选模型查无价时回退到的实际转发模型：渠道映射模型 → 账号级映射模型）。
//   - channel_mapped（默认）→ 映射后模型（同时估算请求模型，取较高者）；
//   - requested → 请求模型；
//   - upstream / response_model 在准入时未知 → 取请求模型与映射模型两者较高估算。
func inflightBillingModelCandidates(ctx context.Context, deps inflightEstimateDeps, apiKey *APIKey, model string) (primary, fallbacks []string, upstreamInput string) {
	upstreamInput = model
	primary = []string{model}
	if apiKey == nil || apiKey.GroupID == nil {
		return primary, nil, upstreamInput
	}
	if deps.resolveMapping != nil {
		m := deps.resolveMapping(ctx, *apiKey.GroupID, model)
		resolvedPrimary := ResolveBillingModelForPreauth(model, m)
		if mapped := strings.TrimSpace(m.MappedModel); mapped != "" && mapped != model {
			upstreamInput = mapped
			if m.BillingModelSource == BillingModelSourceRequested {
				primary = []string{resolvedPrimary}
				fallbacks = append(fallbacks, mapped)
			} else {
				primary = []string{mapped, model}
			}
		} else if resolvedPrimary != "" && resolvedPrimary != model {
			primary = []string{resolvedPrimary, model}
		}
	}
	return primary, fallbacks, upstreamInput
}

func (d inflightEstimateDeps) baseRate(ctx context.Context, apiKey *APIKey) float64 {
	rate := 1.0
	if d.cfg != nil && d.cfg.Default.RateMultiplier > 0 {
		rate = d.cfg.Default.RateMultiplier
	}
	if apiKey != nil && apiKey.GroupID != nil && apiKey.Group != nil {
		rate = apiKey.Group.RateMultiplier
		if d.apiKeyRate != nil {
			rate = d.apiKeyRate(ctx, apiKey, *apiKey.GroupID, rate)
		} else if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
			return rate
		} else if d.userGroupRate != nil && apiKey.User != nil {
			rate = d.userGroupRate(ctx, apiKey.User.ID, *apiKey.GroupID, rate)
		}
	}
	return rate
}

func (d inflightEstimateDeps) rates(ctx context.Context, apiKey *APIKey) (text, image float64) {
	text, image = computePeakAwareMultipliers(apiKey, d.baseRate(ctx, apiKey), timezone.Now())
	if d.subsiteImageRate != nil {
		if customImageRate, ok := d.subsiteImageRate(ctx, apiKey); ok {
			image = customImageRate
		}
	}
	return text, image
}

func tokenCounts(cfg config.InflightReservationConfig, bodyBytes, maxTokens int) (int, int) {
	inputTokens := 0
	if bodyBytes > 0 {
		inputTokens = bodyBytes / inflightInputBytesPerTokenEstimate
	}
	// 输入下限：把上游注入的上下文计入预留，否则估算会系统性偏低（见常量注释）。
	// 负数表示显式关闭下限（仅测试/回滚用）；0 表示用默认下限。
	minInput := cfg.MinInputTokens
	if minInput <= 0 {
		if minInput < 0 {
			minInput = 0
		} else {
			minInput = inflightDefaultMinInputTokens
		}
	}
	if inputTokens < minInput {
		inputTokens = minInput
	}
	if cfg.MaxInputTokens > 0 && inputTokens > cfg.MaxInputTokens {
		inputTokens = cfg.MaxInputTokens
	}
	outputTokens := maxTokens
	if outputTokens <= 0 {
		outputTokens = cfg.DefaultMaxTokens
		if outputTokens <= 0 {
			outputTokens = defaultInflightDefaultMaxTokens
		}
	}
	if cfg.MaxOutputTokens > 0 && outputTokens > cfg.MaxOutputTokens {
		outputTokens = cfg.MaxOutputTokens
	}
	return inputTokens, outputTokens
}

func maxPerRequestPrice(resolved *ResolvedPricing) float64 {
	if resolved == nil {
		return 0
	}
	p := resolved.DefaultPerRequestPrice
	for _, tier := range resolved.RequestTiers {
		if tier.PerRequestPrice != nil && *tier.PerRequestPrice > p {
			p = *tier.PerRequestPrice
		}
	}
	return p
}

func satAddInt(a, b int) int {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

func satMulInt(a, b int) int {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a > math.MaxInt/b {
		return math.MaxInt
	}
	return a * b
}

func inflightPricingAt(ctx context.Context) time.Time {
	if ts := GatewayTokenRequestPricingAtFromContext(ctx); !ts.IsZero() {
		return ts
	}
	return timezone.Now()
}

func validCost(v float64) bool { return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) }

// estimateOne 估算单个候选计费模型（未乘倍率的 token 部分与按次部分分开返回，便于套用不同倍率）。
func (d inflightEstimateDeps) estimateOne(ctx context.Context, apiKey *APIKey, model string, req InflightEstimateRequest, textRate, imageRate float64) float64 {
	cfg := inflightReservationCfg(d.cfg)
	units := req.Units
	if units <= 0 {
		units = 1
	}
	var resolved *ResolvedPricing
	if d.resolver != nil {
		in := PricingInput{Model: model}
		if apiKey != nil {
			in.GroupID = apiKey.GroupID
			in.Group = apiKey.Group
		}
		resolved = d.resolver.Resolve(ctx, in)
	}

	inputTokens, outputTokens := tokenCounts(cfg, req.BodyBytes, req.MaxTokens)
	effectiveTier := ""
	switch normalizeBillingServiceTier(req.ServiceTier) {
	case "ultrafast":
		effectiveTier = "ultrafast"
	case "priority", "fast":
		if apiKey == nil || apiKey.Group == nil || !apiKey.Group.FreeOpenAIFast {
			effectiveTier = "priority"
		}
	}
	if (req.Turns > 1 || req.ExtraTurnBodyBytes > 0) && apiKey != nil && apiKey.Group != nil {
		if effectiveTier == "" && apiKey.Group.ForceOpenAIFast && !apiKey.Group.FreeOpenAIFast {
			effectiveTier = "priority"
		}
	}
	useUnifiedTurnPricing := req.Turns > 1 || req.ExtraTurnBodyBytes > 0 || effectiveTier != "" || req.ReasoningEffort != ""
	pricingAt := inflightPricingAt(ctx)
	tokenCostForTurn := func(inTok, outTok int) float64 {
		var baseCost float64
		var pricing *ModelPricing
		if resolved != nil && (resolved.Mode == BillingModeToken || resolved.Mode == "") && d.resolver != nil {
			pricing = d.resolver.GetIntervalPricing(resolved, inTok)
		}
		if pricing == nil && d.billing != nil {
			pricing, _ = d.billing.GetModelPricing(model)
		}
		if pricing != nil {
			baseCost = (float64(inTok)*pricing.InputPricePerToken + float64(outTok)*pricing.OutputPricePerToken) * textRate * resolvedChannelTimeMultiplier(resolved, pricingAt)
		}
		if useUnifiedTurnPricing && d.billing != nil {
			best := baseCost
			evalEffort := func(effort string) {
				costInput := CostInput{
					Ctx:             ctx,
					Model:           model,
					Tokens:          UsageTokens{InputTokens: inTok, OutputTokens: outTok},
					RequestCount:    1,
					RateMultiplier:  textRate,
					PricingAt:       pricingAt,
					ServiceTier:     effectiveTier,
					ReasoningEffort: effort,
					Resolver:        d.resolver,
					Resolved:        resolved,
				}
				if apiKey != nil && apiKey.Group != nil {
					costInput.GroupID = &apiKey.Group.ID
					costInput.Group = apiKey.Group
				}
				if b, err := d.billing.CalculateCostUnified(costInput); err == nil && b != nil && validCost(b.ActualCost) && b.ActualCost > best {
					best = b.ActualCost
				}
			}
			evalEffort(req.ReasoningEffort)
			if strings.EqualFold(req.ReasoningEffort, "max") {
				evalEffort("xhigh")
			}
			return best
		}
		return baseCost
	}
	tokenCost := func() float64 {
		if req.Turns <= 1 && req.ExtraTurnBodyBytes <= 0 {
			return tokenCostForTurn(inputTokens, outputTokens)
		}
		turns := req.Turns
		if turns <= 1 {
			turns = 1
		}
		extra := req.ExtraTurnBodyBytes
		if extra < 0 {
			extra = 0
		}
		extraTokens := min(extra/inflightInputBytesPerTokenEstimate, defaultInflightMultiTurnMaxInputTokens)
		var sum float64
		for turn := 0; turn < turns; turn++ {
			if turn > 0 {
				replayTokens := satMulInt(turn, outputTokens)
				tIn := satAddInt(inputTokens, satAddInt(extraTokens, replayTokens))
				sum += tokenCostForTurn(tIn, outputTokens)
				continue
			}
			sum += tokenCostForTurn(inputTokens, outputTokens)
		}
		return sum
	}

	var cost float64
	perRequestMode := resolved != nil && (resolved.Mode == BillingModePerRequest || resolved.Mode == BillingModeImage || resolved.Mode == BillingModeVideo)
	switch req.Kind {
	case InflightEstimateImage:
		if perRequestMode {
			cost = maxPerRequestPrice(resolved) * float64(units) * imageRate
		}
		if d.billing != nil {
			cfgImg := imagePriceConfigFromAPIKey(apiKey)
			for _, tier := range []string{ImageBillingSize1K, ImageBillingSize2K, ImageBillingSize4K} {
				if b := d.billing.CalculateImageCost(model, tier, units, cfgImg, imageRate); b != nil && b.ActualCost > cost {
					cost = b.ActualCost
				}
			}
		}
		if cost <= 0 {
			cost = tokenCost()
		}
	case InflightEstimateVideo:
		videoRate := math.Max(textRate, resolveVideoRateMultiplier(apiKey, d.baseRate(ctx, apiKey)))
		seedanceTokenCost := func() float64 {
			var pricing *ModelPricing
			if resolved != nil && (resolved.Mode == BillingModeToken || resolved.Mode == "") && d.resolver != nil {
				pricing = d.resolver.GetIntervalPricing(resolved, 0)
			}
			if pricing == nil && d.billing != nil {
				pricing, _ = d.billing.GetModelPricing(model)
			}
			if pricing != nil && pricing.OutputPricePerToken > 0 {
				estTokens := seedanceTokenBillingReserveTokens(req.VideoResolution, req.VideoDurationSeconds)
				return estTokens * pricing.OutputPricePerToken * float64(units) * videoRate
			}
			return 0
		}
		if perRequestMode {
			if resolved.Mode == BillingModeVideo && d.billing != nil && resolved.channelPricing != nil &&
				resolved.channelPricing.VideoPricing != nil && !resolved.channelPricing.VideoPricing.IsEmpty() {
				dur := NormalizeVideoBillingDurationSecondsForProvider(req.VideoProvider, req.VideoDurationSeconds)
				if b, err := d.billing.CalculateCostUnified(CostInput{
					Ctx:                  ctx,
					Model:                model,
					GroupID:              apiKey.GroupID,
					Group:                apiKey.Group,
					RequestCount:         units,
					UsageUnits:           float64(units * dur),
					SizeTier:             NormalizeVideoBillingResolutionForProvider(req.VideoProvider, model, req.VideoResolution),
					VideoProvider:        req.VideoProvider,
					VideoDurationSeconds: dur,
					VideoWithAudio:       req.VideoWithAudio,
					VideoInputImageCount: req.VideoInputImageCount,
					VideoHasInputVideo:   req.VideoHasInputVideo,
					RateMultiplier:       videoRate,
					Resolver:             d.resolver,
					Resolved:             resolved,
				}); err == nil && b != nil && b.ActualCost > cost {
					cost = b.ActualCost
				}
			} else {
				cost = maxPerRequestPrice(resolved) * float64(units) * videoRate
			}
		}
		if req.VideoProvider == VideoProviderMiniMaxH3 && apiKey != nil && apiKey.Group != nil {
			if quote, qErr := QuoteMiniMaxH3Video(apiKey.Group.VideoModelPrices, req.VideoDurationSeconds, req.VideoResolution); qErr == nil && quote >= 0 {
				mmTotal := quote
				addonResolved := resolved
				if (addonResolved == nil || addonResolved.Mode != BillingModeVideo || addonResolved.channelPricing == nil || addonResolved.channelPricing.VideoPricing == nil) &&
					d.resolver != nil && !strings.EqualFold(strings.TrimSpace(model), MiniMaxH3PriceFamily) {
					cand := d.resolver.Resolve(ctx, PricingInput{
						Model:   MiniMaxH3PriceFamily,
						GroupID: apiKey.GroupID,
						Group:   apiKey.Group,
					})
					if cand != nil && (cand.Source == PricingSourceGroup || cand.Source == PricingSourceChannel) &&
						cand.Mode == BillingModeVideo && cand.channelPricing != nil && cand.channelPricing.VideoPricing != nil {
						addonResolved = cand
					}
				}
				if addonResolved != nil && addonResolved.Mode == BillingModeVideo && addonResolved.channelPricing != nil && addonResolved.channelPricing.VideoPricing != nil {
					vp := addonResolved.channelPricing.VideoPricing
					tm := 1.0
					if channelVideoPricingHasInputMediaAddons(vp) {
						if resolvedTM := resolvedChannelTimeMultiplier(addonResolved, time.Now()); resolvedTM > 0 {
							tm = resolvedTM
						}
					}
					inputVideoEst := 0.0
					if req.VideoHasInputVideo && vp.InputVideoReserveSeconds != nil && *vp.InputVideoReserveSeconds > 0 {
						if unitPrice, configured, matched := LookupInputVideoUnitPrice(vp, VideoProviderMiniMaxH3, model, req.VideoResolution); configured && matched && unitPrice > 0 {
							inputVideoEst = unitPrice * float64(*vp.InputVideoReserveSeconds)
						}
					}
					imgEst := CalculateVideoInputImageSurcharge(vp, req.VideoInputImageCount).InexactFloat64()
					mmTotal = (mmTotal+inputVideoEst)*tm + imgEst
				}
				if mmActual := mmTotal * videoRate; mmActual > cost {
					cost = mmActual
				}
			}
		}
		// Token-billed Seedance requests use conservative completion-token reserve
		// BEFORE generic CalculateVideoCost so unrelated group video prices cannot
		// mask token billing.
		isTokenBilledSeedance := req.VideoProvider == VideoProviderSeedance && !perRequestMode
		if isTokenBilledSeedance {
			if tc := seedanceTokenCost(); tc > cost {
				cost = tc
			}
		}
		if (!isTokenBilledSeedance || cost <= 0) && d.billing != nil {
			if b := d.billing.CalculateVideoCostForProvider(req.VideoProvider, model, req.VideoResolution, units, req.VideoDurationSeconds, videoPriceConfigFromAPIKey(apiKey), videoRate); b != nil {
				candidateCost := b.ActualCost
				if req.VideoProvider != VideoProviderMiniMaxH3 && resolved != nil && resolved.Mode == BillingModeVideo && resolved.channelPricing != nil && resolved.channelPricing.VideoPricing != nil {
					vp := resolved.channelPricing.VideoPricing
					tm := resolvedChannelTimeMultiplier(resolved, time.Now())
					if tm <= 0 {
						tm = 1
					}
					inputVideoEst := 0.0
					if req.VideoHasInputVideo && vp.InputVideoReserveSeconds != nil && *vp.InputVideoReserveSeconds > 0 {
						if unitPrice, configured, matched := LookupInputVideoUnitPrice(vp, req.VideoProvider, model, req.VideoResolution); configured && matched && unitPrice > 0 {
							inputVideoEst = unitPrice * float64(*vp.InputVideoReserveSeconds)
						}
					}
					imgEst := CalculateVideoInputImageSurcharge(vp, req.VideoInputImageCount).InexactFloat64()
					if addonActual := (inputVideoEst*tm + imgEst) * videoRate; addonActual > 0 {
						candidateCost += addonActual
					}
				}
				if candidateCost > cost {
					cost = candidateCost
				}
			}
		}
		if cost <= 0 {
			cost = seedanceTokenCost()
		}
	case InflightEstimateAudio:
		if perRequestMode && resolved.Mode == BillingModePerRequest {
			u := req.AudioUnits
			if u <= 0 {
				u = 1
			}
			cost = maxPerRequestPrice(resolved) * u * textRate
		}
		if d.billing != nil && req.AudioUnits > 0 {
			if b := d.billing.CalculateAudioCost(req.AudioMode, req.AudioUnits, groupAudioPriceConfigFromAPIKey(apiKey), textRate); b != nil && b.ActualCost > cost {
				cost = b.ActualCost
			}
		}
	default:
		if perRequestMode {
			rate := textRate
			if resolved.Mode == BillingModeImage {
				rate = imageRate
			}
			cost = maxPerRequestPrice(resolved) * float64(units) * rate
		} else if req.Kind != InflightEstimatePerRequest {
			cost = tokenCost()
		}
	}
	if req.SearchCalls > 0 {
		if apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform == PlatformDeepseek {
			toolRate := resolveToolRateMultiplier(apiKey, d.baseRate(ctx, apiKey))
			if b := CalculateDeepSeekToolCost(ctx, d.resolver, apiKey.Group, DeepSeekToolsLabelSearch, float64(req.SearchCalls), toolRate); b != nil && b.ActualCost > 0 {
				cost += b.ActualCost
			}
		} else if d.billing != nil {
			if b := d.billing.CalculateSearchCost(req.SearchCalls, groupSearchPricePer1kFromAPIKey(apiKey), textRate); b != nil && b.ActualCost > 0 {
				cost += b.ActualCost
			}
		}
	}
	if !validCost(cost) {
		return 0
	}
	return cost
}

// estimate 返回保守的单请求费用（USD，已乘倍率）；无法定价返回 (0,false)。
func (d inflightEstimateDeps) estimate(ctx context.Context, apiKey *APIKey, req InflightEstimateRequest) (float64, bool) {
	if apiKey == nil || apiKey.User == nil {
		return 0, false
	}
	if req.Model == "" || (req.Kind == InflightEstimateAudio && req.AudioUnits <= 0) {
		// 非计量请求（媒体状态查询、custom-voices 等）：无需预留，也不算「无法定价」。
		return 0, true
	}
	if apiKey.Group != nil && apiKey.Group.Platform == PlatformDeepseek && IsDeepSeekToolLabel(req.Model) {
		toolRate := resolveToolRateMultiplier(apiKey, d.baseRate(ctx, apiKey))
		if toolRate <= 0 {
			return 0, true
		}
		var units float64
		switch strings.ToLower(strings.TrimSpace(req.Model)) {
		case DeepSeekToolsLabelSearch, DeepSeekToolsLabelFetch:
			calls := req.SearchCalls
			if req.Units > calls {
				calls = req.Units
			}
			if calls <= 0 {
				calls = 1
			}
			units = float64(calls)
		case DeepSeekToolsLabelOCR:
			units = float64(clampDeepSeekOCRPages(req.Units))
		case DeepSeekToolsLabelASR, DeepSeekToolsLabelTTS:
			units = req.AudioUnits
		}
		return CalculateDeepSeekToolCost(ctx, d.resolver, apiKey.Group, req.Model, units, toolRate).ActualCost, true
	}
	textRate, imageRate := d.rates(ctx, apiKey)
	hasPositiveDeepSeekHostedToolRate := req.SearchCalls > 0 &&
		apiKey.Group != nil &&
		apiKey.Group.Platform == PlatformDeepseek &&
		resolveToolRateMultiplier(apiKey, d.baseRate(ctx, apiKey)) > 0
	hasPositiveVideoRate := req.Kind == InflightEstimateVideo &&
		resolveVideoRateMultiplier(apiKey, d.baseRate(ctx, apiKey)) > 0
	if textRate <= 0 && imageRate <= 0 && !hasPositiveDeepSeekHostedToolRate && !hasPositiveVideoRate {
		// 免费分组：不计费，也无需预留。
		return 0, true
	}
	primary, fallbacks, upstreamInput := inflightBillingModelCandidates(ctx, d, apiKey, req.Model)
	bestOf := func(models []string) float64 {
		best := 0.0
		for _, m := range models {
			if c := d.estimateOne(ctx, apiKey, m, req, textRate, imageRate); c > best {
				best = c
			}
		}
		return best
	}
	best := bestOf(primary)
	// composite 分组：计费侧除非别名有显式渠道价，否则按实际转发的具体模型计费；
	// 别名本身可能命中家族模糊价（低估），因此与候选具体模型一起取最高。
	composite := apiKey.Group != nil && apiKey.Group.Platform == PlatformComposite
	if best <= 0 || composite {
		// 与 billableModelWithFallback 同口径：首选模型无价时回退到实际转发模型。
		if c := bestOf(fallbacks); c > best {
			best = c
		}
		// 账号级映射候选（读调度器快照）仅在仍无法定价或 composite 时才查，已定价模型不触发。
		if (best <= 0 || composite) && d.accountMappedModels != nil {
			if c := bestOf(d.accountMappedModels(ctx, apiKey, upstreamInput)); c > best {
				best = c
			}
		}
	}
	if best <= 0 {
		logInflightUnpriced(req.Model, apiKey.GroupID)
		return 0, false
	}
	return best, true
}

// EstimateInflightReservationCost 仅用基础定价的简化估算（保留给无 resolver 的调用方/测试）。
//
//	input_tokens  = min(bodyBytes / 4, max_input_tokens)
//	output_tokens = min(max_tokens 或 default_max_tokens, max_output_tokens)
//	cost = (input_tokens × 输入单价 + output_tokens × 输出单价) × rateMultiplier
//
// 无法取得定价时返回 (0, false)，调用方应 fail-open。
func EstimateInflightReservationCost(billing *BillingService, cfg config.InflightReservationConfig, model string, bodyBytes, maxTokens int, rateMultiplier float64) (float64, bool) {
	if billing == nil || model == "" || rateMultiplier <= 0 {
		return 0, false
	}
	pricing, err := billing.GetModelPricing(model)
	if err != nil || pricing == nil {
		return 0, false
	}
	inputTokens, outputTokens := tokenCounts(cfg, bodyBytes, maxTokens)
	cost := (float64(inputTokens)*pricing.InputPricePerToken + float64(outputTokens)*pricing.OutputPricePerToken) * rateMultiplier
	if !validCost(cost) {
		return 0, false
	}
	return cost, true
}

func inflightReservationCfg(cfg *config.Config) config.InflightReservationConfig {
	if cfg == nil {
		return config.InflightReservationConfig{}
	}
	return cfg.Billing.InflightReservation
}

func (s *GatewayService) inflightEstimateDeps() inflightEstimateDeps {
	d := inflightEstimateDeps{cfg: s.cfg, billing: s.billingService, resolver: s.resolver}
	if s.channelService != nil {
		d.resolveMapping = s.channelService.ResolveChannelMapping
	}
	d.userGroupRate = s.getUserGroupRateMultiplier
	d.apiKeyRate = s.resolveAPIKeyRateMultiplier
	if s.subsiteService != nil {
		subSvc := s.subsiteService
		d.subsiteImageRate = func(ctx context.Context, apiKey *APIKey) (float64, bool) {
			if apiKey == nil || apiKey.Group == nil {
				return 0, false
			}
			imgRes := resolveAPIKeyImageConfigWithSubsite(ctx, subSvc, apiKey, apiKey.User, apiKey.Group)
			if imgRes.HasCustomImageRate {
				return imgRes.EffectiveImageRate, true
			}
			return 0, false
		}
	}
	if s.schedulerSnapshot != nil {
		snap := s.schedulerSnapshot
		d.accountMappedModels = inflightAccountMappedModelsFromSnapshot(
			func(ctx context.Context, groupID *int64, platform string, forced bool) ([]Account, error) {
				accounts, _, err := snap.listSchedulableAccountsForRequest(ctx, groupID, platform, forced)
				return accounts, err
			},
			func(ctx context.Context, apiKey *APIKey, model string) (string, bool, bool) {
				platform, forced, err := s.resolvePlatform(ctx, apiKey.GroupID, apiKey.Group, model)
				return platform, forced, err == nil
			},
		)
	}
	return d
}

// EstimateInflightReservation 与计费路径同口径（计费模型 / ModelPricingResolver / 倍率）估算在途预留金额。
// 第二个返回值为 false 表示无法定价（调用方 fail-open 或按配置 fail-closed）。
func (s *GatewayService) EstimateInflightReservation(ctx context.Context, apiKey *APIKey, req InflightEstimateRequest) (float64, bool) {
	if s == nil {
		return 0, false
	}
	return s.inflightEstimateDeps().estimate(ctx, apiKey, req)
}

func (s *OpenAIGatewayService) inflightEstimateDeps() inflightEstimateDeps {
	d := inflightEstimateDeps{cfg: s.cfg, billing: s.billingService, resolver: s.resolver}
	if s.channelService != nil {
		d.resolveMapping = s.channelService.ResolveChannelMapping
	}
	d.userGroupRate = s.ResolveUserGroupRateMultiplier
	d.apiKeyRate = s.resolveAPIKeyRateMultiplier
	if s.subsiteService != nil {
		subSvc := s.subsiteService
		d.subsiteImageRate = func(ctx context.Context, apiKey *APIKey) (float64, bool) {
			if apiKey == nil || apiKey.Group == nil {
				return 0, false
			}
			imgRes := resolveAPIKeyImageConfigWithSubsite(ctx, subSvc, apiKey, apiKey.User, apiKey.Group)
			if imgRes.HasCustomImageRate {
				return imgRes.EffectiveImageRate, true
			}
			return 0, false
		}
	}
	if s.schedulerSnapshot != nil {
		snap := s.schedulerSnapshot
		d.accountMappedModels = inflightAccountMappedModelsFromSnapshot(
			func(ctx context.Context, groupID *int64, platform string, forced bool) ([]Account, error) {
				accounts, _, err := snap.listSchedulableAccountsForRequest(ctx, groupID, platform, forced)
				return accounts, err
			},
			func(ctx context.Context, apiKey *APIKey, model string) (string, bool, bool) {
				platform := PlatformOpenAI
				if apiKey.Group != nil && apiKey.Group.Platform != "" && apiKey.Group.Platform != PlatformComposite {
					platform = apiKey.Group.Platform
				}
				return NormalizeOpenAICompatiblePlatform(platform), false, true
			},
		)
	}
	return d
}

// EstimateInflightReservation 同 GatewayService.EstimateInflightReservation（OpenAI 网关倍率口径）。
func (s *OpenAIGatewayService) EstimateInflightReservation(ctx context.Context, apiKey *APIKey, req InflightEstimateRequest) (float64, bool) {
	if s == nil {
		return 0, false
	}
	return s.inflightEstimateDeps().estimate(ctx, apiKey, req)
}
