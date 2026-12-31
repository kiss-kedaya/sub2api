package handler

import (
	"bytes"
	"context"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// inflightReservationEstimator 估算单请求在途预留金额（USD）；false 表示无法定价。
type inflightReservationEstimator interface {
	EstimateInflightReservation(ctx context.Context, apiKey *service.APIKey, req service.InflightEstimateRequest) (float64, bool)
}

// requestMaxOutputTokens 从请求体中提取输出 token 上限（兼容 Anthropic / OpenAI Chat / Responses / Gemini）。
func requestMaxOutputTokens(c *gin.Context, body []byte) int {
	// Cheap prefilter: a path can only match when its key text appears in the
	// body. Probe fields are scanned one at a time, and each miss used to cost
	// a full body rescan; on Responses traffic only one of these five keys is
	// usually present, so this turns 5 scans into 1.
	//
	// JSON allows the key to be written with escapes ("\u006dax_tokens"), and
	// gjson decodes them before matching. Escaped keys are vanishingly rare in
	// practice but must keep working, so the prefilter only skips the probe
	// when the body contains no backslash at all.
	hasEscape := bytes.IndexByte(body, '\\') >= 0
	// A body that carries any backslash (every Codex body with a newline in it)
	// defeats the prefilter and used to be rescanned once per path; the top-level
	// index answers all five paths from one pass.
	top := service.RequestBodyTop(c, body)
	for _, path := range maxOutputTokenPaths {
		if !hasEscape && !bytes.Contains(body, path.keyBytes) {
			continue
		}
		if v := top.Get(path.path); v.Exists() && v.Type == gjson.Number && v.Int() > 0 {
			return int(v.Int())
		}
	}
	return 0
}

type maxOutputTokenPath struct {
	path     string
	keyBytes []byte
}

// maxOutputTokenPaths 按优先级排列的输出上限字段；(path, key) 一一对应。
var maxOutputTokenPaths = []maxOutputTokenPath{
	{"max_tokens", []byte(`"max_tokens"`)},
	{"max_completion_tokens", []byte(`"max_completion_tokens"`)},
	{"max_output_tokens", []byte(`"max_output_tokens"`)},
	{"generationConfig.maxOutputTokens", []byte(`"maxOutputTokens"`)},
	{"generation_config.max_output_tokens", []byte(`"max_output_tokens"`)},
}

// tokenInflightEstimate 文本类请求的估算输入。
func tokenInflightEstimate(c *gin.Context, model string, body []byte) service.InflightEstimateRequest {
	return service.InflightEstimateRequest{
		Model:     model,
		BodyBytes: len(body),
		MaxTokens: requestMaxOutputTokens(c, body),
		Kind:      service.InflightEstimateToken,
	}
}

func inflightNoop() {}

const inflightRouteReservationStateKey = "gateway.inflight_route_reservation_state"

type inflightRouteReservationState struct {
	mu              sync.Mutex
	req             service.InflightEstimateRequest
	primary         *service.InflightReservation
	reservedQuota   float64
	reservedBalance float64
	done            bool
}

func (s *inflightRouteReservationState) handlerDone() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.done = true
	primary := s.primary
	s.mu.Unlock()
	if primary != nil {
		primary.HandlerDone()
	}
}

func (s *inflightRouteReservationState) reservation() *service.InflightReservation {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	primary := s.primary
	s.mu.Unlock()
	return primary
}

// reserveInflightBalance 在 CheckBillingEligibility 之后为请求登记准入预占。
//
// 两个维度：
//   - key 级 USD 配额（quota>0 时始终生效）：原子预占本次请求的金额上界，
//     并发请求不会再看同一份鉴权快照把 quota 一起花超；
//   - 余额模式在途预留：仅在 billing.inflight_reservation.enabled 开启时生效。
//
// 成功时把预留句柄挂到 c.Request 的 context 上：之后通过 submit*UsageRecordTask 提交的
// 计费任务会接管一个引用，直到计费任务结束（余额缓存扣减 / 结算镜像写入之后）才释放。
// 返回的 done 必须 defer 调用（停止续期并归还 handler 引用；没有提交计费任务时即刻释放）。
// 开关关闭、订阅模式、Redis 故障时返回 no-op（fail-open）；无法定价时默认 fail-open，
// 配置 fail_closed_on_unpriced=true 时返回 ErrInsufficientBalance。
func reserveInflightBalance(
	c *gin.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (func(), error) {
	if c == nil || c.Request == nil {
		return inflightNoop, nil
	}
	res, err := reserveInflightBalanceReservation(c.Request.Context(), billing, estimator, apiKey, subscription, req)
	if err != nil {
		return inflightNoop, err
	}
	state := &inflightRouteReservationState{
		req:     req,
		primary: res,
	}
	if res != nil {
		state.reservedQuota = res.QuotaAmount()
		state.reservedBalance = res.BalanceAmount()
		ctx := service.WithInflightReservation(c.Request.Context(), res)
		c.Request = c.Request.WithContext(ctx)
		c.Set(service.UsageInflightRequestContextKey, ctx)
	}
	c.Set(inflightRouteReservationStateKey, state)
	return state.handlerDone, nil
}

// reserveInflightBalanceCtx 同 reserveInflightBalance，但返回携带预留句柄的新 context
// （供 WebSocket 等自管 context 的路径）。
func reserveInflightBalanceCtx(
	ctx context.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (context.Context, func(), error) {
	res, err := reserveInflightBalanceReservation(ctx, billing, estimator, apiKey, subscription, req)
	if err != nil || res == nil {
		return ctx, inflightNoop, err
	}
	return service.WithInflightReservation(ctx, res), res.HandlerDone, nil
}

func reserveInflightBalanceReservation(
	ctx context.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	req service.InflightEstimateRequest,
) (*service.InflightReservation, error) {
	if billing == nil || estimator == nil || apiKey == nil || apiKey.User == nil {
		return nil, nil
	}
	balanceEnabled := billing.InflightReservationEnabled()
	// key 级配额是硬上限，不受「余额在途预留」开关控制：只要 quota>0 且缓存支持就预占。
	quotaEnabled := apiKey.ID > 0 && apiKey.Quota > 0 && billing.APIKeyQuotaReservationEnabled()
	if !balanceEnabled && !quotaEnabled {
		return nil, nil
	}
	subscriptionBill := apiKey.Group != nil && apiKey.Group.IsSubscriptionType() && subscription != nil
	if subscriptionBill && !quotaEnabled {
		return nil, nil
	}
	estimate, priced := estimator.EstimateInflightReservation(ctx, apiKey, req)
	if !priced {
		if balanceEnabled && !subscriptionBill && billing.InflightReservationFailClosedOnUnpriced() {
			return nil, service.ErrInsufficientBalance
		}
		// 无法定价时 key 配额同样 fail-open（审计风险见 PR 说明）。
		return nil, nil
	}
	if estimate <= 0 {
		return nil, nil
	}
	res, err := billing.ReserveAdmission(ctx, apiKey.User, apiKey, apiKey.Group, subscription, estimate)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// adjustInflightReservationForKeyRoute 在智能路由切换到另一分组时按新分组重新估算费用，
// 若新估算超出已预占额度（如切到更高倍率分组，或从订阅组切到余额组），追加差额预占。
// 返回的 rollback 供后续步骤（如余额预授权）失败时回滚本次增量预占。
func adjustInflightReservationForKeyRoute(
	ctx context.Context,
	c *gin.Context,
	billing *service.BillingCacheService,
	estimator inflightReservationEstimator,
	selected *service.APIKey,
	subscription *service.UserSubscription,
) (context.Context, func(), error) {
	if c == nil || billing == nil || estimator == nil || selected == nil || selected.User == nil {
		return ctx, nil, nil
	}
	raw, exists := c.Get(inflightRouteReservationStateKey)
	if !exists {
		return ctx, nil, nil
	}
	state, ok := raw.(*inflightRouteReservationState)
	if !ok || state == nil {
		return ctx, nil, nil
	}

	balanceEnabled := billing.InflightReservationEnabled()
	quotaEnabled := selected.ID > 0 && selected.Quota > 0 && billing.APIKeyQuotaReservationEnabled()
	if !balanceEnabled && !quotaEnabled {
		return ctx, nil, nil
	}
	subscriptionBill := selected.Group != nil && selected.Group.IsSubscriptionType() && subscription != nil
	if subscriptionBill && !quotaEnabled {
		return ctx, nil, nil
	}

	state.mu.Lock()
	if state.done {
		state.mu.Unlock()
		return ctx, nil, nil
	}
	req := state.req
	prevQuota := state.reservedQuota
	prevBalance := state.reservedBalance
	state.mu.Unlock()

	estimate, priced := estimator.EstimateInflightReservation(ctx, selected, req)
	if !priced {
		if balanceEnabled && !subscriptionBill && billing.InflightReservationFailClosedOnUnpriced() {
			return ctx, nil, service.ErrInsufficientBalance
		}
		return ctx, nil, nil
	}
	if estimate <= 0 {
		return ctx, nil, nil
	}

	const deltaEps = 1e-9
	var quotaDelta float64
	if quotaEnabled && estimate > prevQuota+deltaEps {
		quotaDelta = estimate - prevQuota
	}
	var balanceDelta float64
	if balanceEnabled && !subscriptionBill {
		targetBalance := billing.CapInflightBalanceReservation(estimate)
		if targetBalance > prevBalance+deltaEps {
			balanceDelta = targetBalance - prevBalance
		}
	}
	if quotaDelta <= 0 && balanceDelta <= 0 {
		return ctx, nil, nil
	}

	deltaRes, err := billing.ReserveAdmissionDelta(ctx, selected.User, selected, selected.Group, subscription, quotaDelta, balanceDelta)
	if err != nil {
		return ctx, nil, err
	}
	if deltaRes == nil {
		return ctx, nil, nil
	}

	addedQuota := deltaRes.QuotaAmount()
	addedBalance := deltaRes.BalanceAmount()
	var installedAsPrimary bool

	state.mu.Lock()
	if state.done {
		state.mu.Unlock()
		deltaRes.Release()
		return ctx, nil, nil
	}
	state.reservedQuota += addedQuota
	state.reservedBalance += addedBalance
	if state.primary == nil {
		state.primary = deltaRes
		installedAsPrimary = true
	} else {
		state.primary.Attach(deltaRes)
	}
	state.mu.Unlock()

	if installedAsPrimary {
		ctx = service.WithInflightReservation(ctx, deltaRes)
	}

	rollback := func() {
		deltaRes.Release()
		state.mu.Lock()
		if state.reservedQuota >= addedQuota {
			state.reservedQuota -= addedQuota
		} else {
			state.reservedQuota = 0
		}
		if state.reservedBalance >= addedBalance {
			state.reservedBalance -= addedBalance
		} else {
			state.reservedBalance = 0
		}
		if installedAsPrimary && state.primary == deltaRes {
			state.primary = nil
		}
		state.mu.Unlock()
	}
	return ctx, rollback, nil
}

// grokMediaInflightEstimate 媒体生成请求的估算输入；状态/内容查询返回空模型（不预留：
// 查询会为已生成的媒体计费，不能因余额预留而拦截用户取回已付费结果）。
func grokMediaInflightEstimate(endpoint service.GrokMediaEndpoint, model string, info service.GrokMediaRequestInfo, body []byte) service.InflightEstimateRequest {
	if !endpoint.IsGenerationRequest() {
		return service.InflightEstimateRequest{}
	}
	switch endpoint {
	case service.GrokMediaEndpointImagesGenerations, service.GrokMediaEndpointImagesEdits:
		return service.InflightEstimateRequest{Model: model, BodyBytes: len(body), Kind: service.InflightEstimateImage, Units: info.N}
	default:
		return service.InflightEstimateRequest{
			Model:                model,
			BodyBytes:            len(body),
			Kind:                 service.InflightEstimateVideo,
			Units:                1,
			VideoProvider:        endpoint.VideoProvider(),
			VideoResolution:      info.Resolution,
			VideoDurationSeconds: info.DurationSeconds,
			VideoWithAudio:       info.WithAudio,
			VideoInputImageCount: info.TotalInputImageCount(),
			VideoHasInputVideo:   info.HasInputVideo,
		}
	}
}

// grokVoiceSTTBytesPerSecond STT 时长粗估（~128kbps 压缩音频）。
const grokVoiceSTTBytesPerSecond = 16000

// grokVoiceInflightEstimate 语音 HTTP 接口估算：TTS 按输入字符数（百万字符），STT 按音频字节粗估时长（小时）。
// 其他接口（custom-voices）无音频计量，返回的估算为 0（不预留）。
func grokVoiceInflightEstimate(endpoint string, body []byte) service.InflightEstimateRequest {
	req := service.InflightEstimateRequest{Model: endpoint, Kind: service.InflightEstimateAudio, AudioMode: endpoint}
	switch endpoint {
	case "tts":
		req.AudioUnits = float64(len([]rune(extractGrokTTSInputText(body)))) / 1e6
	case "stt":
		req.AudioUnits = float64(len(body)) / grokVoiceSTTBytesPerSecond / 3600
	}
	return req
}
