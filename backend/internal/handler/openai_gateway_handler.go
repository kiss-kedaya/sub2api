package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

// OpenAIGatewayHandler handles OpenAI API gateway requests
type OpenAIGatewayHandler struct {
	gatewayService             *service.OpenAIGatewayService
	billingCacheService        *service.BillingCacheService
	apiKeyService              *service.APIKeyService
	usageRecordWorkerPool      *service.UsageRecordWorkerPool
	balancePreauthorizer       balancePreauthorizer
	errorPassthroughService    *service.ErrorPassthroughService
	contentModerationService   *service.ContentModerationService
	securityAuditCoordinator   *securityaudit.Coordinator
	grokMediaEligibilityProber grokMediaEligibilityProber
	opsService                 *service.OpsService
	concurrencyHelper          *ConcurrencyHelper
	imageLimiter               *imageConcurrencyLimiter
	alphaSearchLimiter         *alphaSearchLimiter
	maxAccountSwitches         int
	cfg                        *config.Config
}

type openAIWSTurnChannelMappingSnapshot struct {
	turn    int
	mapping service.ChannelMappingResult
}

func advanceOpenAIWSCyberBlockState(blocked, pending, marked bool, turnErr error) (bool, bool) {
	var failoverErr *service.UpstreamFailoverError
	isFailover := errors.As(turnErr, &failoverErr)
	if marked {
		if isFailover {
			return false, true
		}
		return true, false
	}
	if pending && !isFailover {
		return true, false
	}
	return blocked, pending
}

var errOpenAIWSUnsupportedModelSwitch = errors.New("selected account does not support websocket model switch")

func newOpenAIWSUnsupportedModelSwitchError(model string) error {
	cause := fmt.Errorf("%w: model %q", errOpenAIWSUnsupportedModelSwitch, strings.TrimSpace(model))
	return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "model switch requires reconnect", cause)
}

func shouldReportOpenAIWSProxyAccountFailure(err error) bool {
	if err == nil {
		return false
	}
	var fileRouteErr *service.OpenAIFileRoutingError
	if errors.As(err, &fileRouteErr) && fileRouteErr.Status < 500 {
		return false
	}
	return !errors.Is(err, errOpenAIWSUnsupportedModelSwitch) &&
		!service.IsOpenAIInvalidEncryptedContentError(err) &&
		!service.IsOpenAIWSSessionPreemptedError(err) &&
		!service.IsBalanceHoldTopUpError(err) &&
		!errors.Is(err, service.ErrBalanceWithholdingFailed) &&
		!errors.Is(err, service.ErrInsufficientBalance) &&
		!errors.Is(err, service.ErrBalanceDisabled) &&
		!errors.Is(err, service.ErrOpenAIFileNotFound) &&
		!errors.Is(err, service.ErrOpenAIFileInvalidID) &&
		!errors.Is(err, service.ErrOpenAIFileCrossAccountConflict) &&
		!errors.Is(err, service.ErrOpenAIFileMissingServerFileID) &&
		!errors.Is(err, service.ErrOpenAIFileMixedStorageConflict) &&
		!errors.Is(err, service.ErrOpenAIStagedFileUnsupportedEndpoint)
}

// openAIWSIngressEndedByClient reports whether a finished ingress WebSocket turn
// ended the way a healthy client ends one, rather than through an upstream or
// account fault.
//
// Three error shapes describe that same benign outcome and only the first was
// recognised:
//
//   - *service.OpenAIWSClientCloseError carrying 1000 — the gateway closing the
//     socket on its own terms, e.g. the inter-turn idle timeout.
//   - a bare coderws.CloseError{Code: 1000} — what coder/websocket returns when
//     the client closes cleanly. ReadOpenAIWSClientMessage hands conn.Read's
//     error back verbatim, so nothing ever wraps it into the type above and an
//     errors.As against that type cannot see it.
//   - context.Canceled — the client went away mid-turn. That path closes with
//     StatusGoingAway (1001) and carries the cancellation as its cause, so a
//     check for 1000 alone never matched it either.
//
// The last two fell through to shouldReportOpenAIWSProxyAccountFailure, which
// filters only model-switch and session-preemption errors. Everything else
// reaches ObserveOpenAIAPIKeyHealthFailure and scheduler.ReportResult(false), so
// a client that merely disconnected counted against the upstream account's
// health and could trip it out of scheduling.
//
// failoverClientGone already states the rule this restores for the HTTP failover
// path — a cancelled client context "被误报成账号耗尽" is a bug, not a signal —
// and summarizeWSCloseErrorForLog already reads the close code the correct way,
// which is why the resulting WARN printed close_status=1000(StatusNormalClosure)
// for an error that was, in the same breath, being charged to the account.
//
// Deliberately narrow. StatusGoingAway is not matched on its own: the gateway
// emits 1001 when it tears a session down for its own reasons too, and the
// client-cancellation case is already covered by context.Canceled.
// context.DeadlineExceeded is left out as well — the idle-timeout path wraps it
// in a 1000 close error and stays benign through the first check, while any
// other deadline is a genuine stall worth reporting.
func openAIWSIngressEndedByClient(ctx context.Context, c *gin.Context, err error) bool {
	if err == nil {
		return true
	}
	var closeErr *service.OpenAIWSClientCloseError
	if errors.As(err, &closeErr) && closeErr.StatusCode() == coderws.StatusNormalClosure {
		return true
	}
	if coderws.CloseStatus(err) == coderws.StatusNormalClosure {
		return true
	}
	if errors.Is(err, service.ErrOpenAIWSClientDisconnected) {
		return true
	}
	return service.IsClientContextErrorMatch(ctx, c, err)
}

func openAIWSTurnBillingModel(result *service.OpenAIForwardResult, mapping service.ChannelMappingResult, requestedModel, upstreamModel string) string {
	return service.ResolveOpenAIWSTurnBillingModel(result, mapping, requestedModel, upstreamModel)
}

// openAIChannelForwardModel returns the model used for upstream capability
// routing. The client-requested model remains separate for logs, billing, and
// responses.
func openAIChannelForwardModel(mapping service.ChannelMappingResult, requestedModel string) string {
	if mapping.Mapped {
		if mappedModel := strings.TrimSpace(mapping.MappedModel); mappedModel != "" {
			return mappedModel
		}
	}
	return requestedModel
}

type grokMediaEligibilityProber interface {
	ProbeMediaEligibility(ctx context.Context, accountID int64) (bool, string, error)
}

const defaultOpenAIFirstOutputTimeoutMaxSwitches = 1

func openAIForwardSucceededForScheduling(result *service.OpenAIForwardResult) bool {
	return result.SucceededForScheduling()
}

func openAIAccountScheduleModel(c *gin.Context, account *service.Account, forwardModel string, requireCompact bool, result *service.OpenAIForwardResult) string {
	if result != nil {
		if actual := strings.TrimSpace(result.UpstreamModel); actual != "" {
			return actual
		}
	}
	if c != nil {
		if value, ok := c.Get(service.OpsUpstreamModelKey); ok {
			if actual, ok := value.(string); ok && strings.TrimSpace(actual) != "" {
				return strings.TrimSpace(actual)
			}
		}
	}
	return service.ResolveOpenAIAccountUpstreamModelForRequest(account, forwardModel, requireCompact)
}

// stripDeepSeekUnsupportedImages applies only after composite routing has
// resolved the effective target platform. DeepSeek text accounts cannot accept
// image input; removing only known protocol image parts lets the text portion
// continue while leaving other platforms and arbitrary tool arguments intact.
func stripDeepSeekUnsupportedImages(c *gin.Context, apiKey *service.APIKey, model string, body []byte, endpoint string) ([]byte, int) {
	platform := ""
	if c != nil && c.Request != nil {
		if resolved, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok {
			platform = resolved
		}
	}
	if platform == "" && apiKey != nil && apiKey.Group != nil {
		platform = apiKey.Group.Platform
	}
	if !service.ShouldStripDeepSeekImages(platform, model) {
		return body, 0
	}
	if c != nil && c.Request != nil {
		if upstreamModel, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context()); ok && upstreamModel != "" && upstreamModel != model {
			if !service.ShouldStripDeepSeekImages(platform, upstreamModel) {
				return body, 0
			}
		}
	}
	filtered, removed, changed, err := service.StripDeepSeekUnsupportedImageInputs(body, endpoint)
	if err != nil || !changed {
		return body, 0
	}
	return filtered, removed
}

func resolveOpenAIMessagesDispatchMappedModel(c *gin.Context, apiKey *service.APIKey, requestedModel string) string {
	if apiKey == nil || apiKey.Group == nil {
		return ""
	}
	// composite 解析到 grok/CN 目标时调度级映射不适用（Group 级映射的 gpt-5.x
	// 默认值是 openai 专属,发给这些上游必错）,模型改写交给账号级 model_mapping。
	if apiKey.Group.Platform == service.PlatformComposite && c != nil && c.Request != nil {
		if platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok &&
			(platform == service.PlatformGrok || service.IsCNProvider(platform)) {
			return ""
		}
	}
	return strings.TrimSpace(apiKey.Group.ResolveMessagesDispatchModel(requestedModel))
}

type openAIModelBodyReplaceFunc func([]byte, string) []byte

func openAIModelMappedBody(body []byte, mapped bool, mappedModel string, replace openAIModelBodyReplaceFunc) []byte {
	if !mapped || replace == nil {
		return body
	}
	return replace(body, mappedModel)
}

func seedOpenAIForwardImageIntentHint(c *gin.Context, channelMapped bool, imageIntent bool) {
	if channelMapped {
		// 渠道映射改变了规范请求，保持 unknown，由 Forward 按映射后的 model/body 初始化。
		return
	}
	service.SetOpenAIImageIntentHint(c, imageIntent)
}

func newOpenAIModelMappedBodyCache(body []byte, replace openAIModelBodyReplaceFunc) func(bool, string) []byte {
	replacedBodies := make(map[string][]byte)
	return func(mapped bool, mappedModel string) []byte {
		if !mapped {
			return body
		}
		if cachedBody, ok := replacedBodies[mappedModel]; ok {
			return cachedBody
		}
		replacedBody := openAIModelMappedBody(body, true, mappedModel, replace)
		replacedBodies[mappedModel] = replacedBody
		return replacedBody
	}
}

func usageRecordContext(parent context.Context, base context.Context) context.Context {
	if base == nil {
		base = context.Background()
	}
	if parent == nil {
		return base
	}
	// Billing runs after the client response on a detached worker context. Keep
	// the immutable scheduler snapshot contract while deliberately dropping
	// cancellation/deadlines; otherwise token-cache misses and Spark shadow
	// parent resolution can re-enter PostgreSQL once the worker starts.
	base = service.WithSchedulerSnapshotContext(parent, base)
	base = service.WithUserPlatformQuotaContext(parent, base)
	base = service.WithRouteHealthOutcomeContext(parent, base)
	if snap := zerooutputdiag.SnapshotFrom(parent); snap != nil {
		base = zerooutputdiag.WithSnapshot(base, snap)
	} else if cap := zerooutputdiag.CaptureFrom(parent); cap != nil && !cap.IsDiscarded() {
		downstreamBytes, requestWritten := requesttiming.From(parent).CurrentProgress()
		if snap := cap.Snapshot(downstreamBytes, requestWritten); snap != nil {
			base = zerooutputdiag.WithSnapshot(base, snap)
		}
		cap.Discard()
	}
	if snap, ok := service.SubsiteSelfOperatedSnapshotFromContext(parent); ok && snap != nil {
		base = service.WithSubsiteSelfOperatedSnapshot(base, snap)
	}
	if forcePlatform, ok := parent.Value(ctxkey.ForcePlatform).(string); ok && strings.TrimSpace(forcePlatform) != "" {
		base = context.WithValue(base, ctxkey.ForcePlatform, strings.Clone(strings.TrimSpace(forcePlatform)))
	}
	if resolvedPlatform, ok := service.ResolvedTargetPlatformFromContext(parent); ok {
		base = service.WithResolvedTargetPlatform(base, strings.Clone(resolvedPlatform))
	}
	// 计费结算（finalizePostUsageBilling）需要在扣费落地后更新 key 配额的实时用量镜像；
	// 把请求级预留句柄带进 worker context，Release 仍由 wrapUsageRecordTaskContext 的
	// Acquire 引用控制（这里只传值，不改变引用计数）。
	base = service.WithInflightReservation(base, service.InflightReservationFromContext(parent))
	if clientRequestID, _ := parent.Value(ctxkey.ClientRequestID).(string); strings.TrimSpace(clientRequestID) != "" {
		base = context.WithValue(base, ctxkey.ClientRequestID, strings.TrimSpace(clientRequestID))
	}
	if requestID, _ := parent.Value(ctxkey.RequestID).(string); strings.TrimSpace(requestID) != "" {
		base = context.WithValue(base, ctxkey.RequestID, strings.TrimSpace(requestID))
	}
	if responseRequestID, ok := parent.Value(ctxkey.ResponseRequestID).(string); ok {
		base = context.WithValue(base, ctxkey.ResponseRequestID, strings.Clone(strings.TrimSpace(responseRequestID)))
	}
	if saveMsgID, ok := parent.Value(ctxkey.SaveResponseMsgID).(bool); ok {
		base = context.WithValue(base, ctxkey.SaveResponseMsgID, saveMsgID)
	} else if group, ok := parent.Value(ctxkey.Group).(*service.Group); ok && group != nil {
		base = context.WithValue(base, ctxkey.SaveResponseMsgID, group.Platform == service.PlatformAnthropic && group.SaveResponseMsgID)
	}
	// Snapshot the exact X-Request-Id / X-Client-Request-Id response headers written
	// to the client as small owned strings without retaining gin.Context in the queue.
	if ginCtx := service.OpsGinContextFrom(parent); ginCtx != nil && ginCtx.Writer != nil {
		hdr := ginCtx.Writer.Header()
		if _, hasRespID := base.Value(ctxkey.ResponseRequestID).(string); !hasRespID {
			resolvedRespID := ""
			if vals := hdr.Values("X-Request-Id"); len(vals) > 0 {
				for i := len(vals) - 1; i >= 0; i-- {
					if v := strings.TrimSpace(vals[i]); v != "" {
						resolvedRespID = strings.Clone(v)
						break
					}
				}
			}
			// Always bind ctxkey.ResponseRequestID (even "") when ginCtx was inspected,
			// so stripped/force-removed X-Request-Id headers never fall back to raw upstream IDs.
			base = context.WithValue(base, ctxkey.ResponseRequestID, resolvedRespID)
		}
		if _, hasClientID := base.Value(ctxkey.ClientRequestID).(string); !hasClientID {
			if v := strings.TrimSpace(hdr.Get("X-Client-Request-Id")); v != "" {
				base = context.WithValue(base, ctxkey.ClientRequestID, strings.Clone(v))
			}
		}
	}
	return base
}

// wrapUsageRecordTaskContext 包装计费任务：复制请求级 context 值，并接管请求的在途余额预留引用。
// 返回的 abandon 在任务未被执行（被丢弃）时必须调用以归还预留引用；任务执行结束时（含 panic）
// 自动归还，此时余额缓存已在计费路径中同步扣减。
//
// 任务在有界队列里排队的时间可以很长（计费库变慢时是分钟级），所以闭包只能带着
// 「请求级 context 里被复制出来的那几个小值」，不能带着请求 context 本身：请求 context
// 的值里挂着 gin.Context（service.WithOpsGinContext），再往下就是整个请求体、BodyTop
// 索引和上游改写副本，一个排队的计费任务会把一次已经结束的请求的整份内存钉住。
func wrapUsageRecordTaskContext(parent context.Context, task service.UsageRecordTask) (service.UsageRecordTask, func()) {
	if task == nil {
		return nil, func() {}
	}
	done := func() {}
	var detached context.Context
	if parent != nil {
		done = service.InflightReservationFromContext(parent).Acquire()
		// usageRecordContext 只读取下面这几个值；先复制到一个与请求无关的 context 上，
		// 执行时再从它复制到 worker context，结果与直接读 parent 完全一致。
		detached = usageRecordContext(parent, context.Background())
	}
	return func(ctx context.Context) {
		defer done()
		task(usageRecordContext(detached, ctx))
	}, done
}

func openAICompatibleRequestPlatform(ctx context.Context, apiKey *service.APIKey) string {
	if platform, ok := service.ResolvedTargetPlatformFromContext(ctx); ok {
		// 保留 grok 与国产供应商原值，其他归一为 openai（与调度器精确匹配语义一致）。
		return service.NormalizeOpenAICompatiblePlatform(platform)
	}
	if apiKey != nil && apiKey.Group != nil {
		return service.NormalizeOpenAICompatiblePlatform(apiKey.Group.Platform)
	}
	return service.PlatformOpenAI
}

func openAIResponsesRequiredCapability(imageIntent bool, platform string) service.OpenAIEndpointCapability {
	if imageIntent && platform == service.PlatformOpenAI {
		return service.OpenAIEndpointCapabilityResponses
	}
	return service.OpenAIEndpointCapabilityChatCompletions
}

// openAIResponsesRequiredCapabilityForRequest returns the endpoint capability
// required by an image or Responses request. needsResponses includes both the
// legacy /responses/compact endpoint and native remote compaction v2.
func openAIResponsesRequiredCapabilityForRequest(imageIntent bool, needsResponses bool, platform string) service.OpenAIEndpointCapability {
	if needsResponses && platform == service.PlatformOpenAI {
		return service.OpenAIEndpointCapabilityResponses
	}
	return openAIResponsesRequiredCapability(imageIntent, platform)
}

func messagesDispatchExemptPlatform(platform string) bool {
	return platform == service.PlatformGrok || service.IsCNProvider(platform)
}

func resolvedMessagesDispatchPlatform(c *gin.Context) (string, bool) {
	if c == nil || c.Request == nil {
		return "", false
	}
	return service.ResolvedTargetPlatformFromContext(c.Request.Context())
}

func allowOpenAICompatibleMessagesDispatch(c *gin.Context, apiKey *service.APIKey) bool {
	if apiKey == nil || apiKey.Group == nil {
		return true
	}
	// grok/CN 仍豁免。其余分组关掉「允许 messages 分发」就 403。
	if messagesDispatchExemptPlatform(apiKey.Group.Platform) {
		return true
	}
	if apiKey.Group.IsGrokMessagesDispatchGroup() {
		return true
	}
	resolved, resolvedOK := resolvedMessagesDispatchPlatform(c)
	// OpenAI 平台但名叫 Grok 的分组、以及 Claude Code 把模型写成 grok-* 时，
	// 路由已把目标解析成 grok/CN，不能再被 openai 分组的 allow_messages_dispatch 开关拦住。
	if resolvedOK && messagesDispatchExemptPlatform(resolved) {
		return true
	}
	if apiKey.Group.Platform == service.PlatformComposite {
		return apiKey.Group.AllowMessagesDispatch
	}
	if apiKey.UsesRequestTargetPlatform() && resolvedOK {
		switch resolved {
		case service.PlatformOpenAI, service.PlatformGrok,
			service.PlatformKimi, service.PlatformZhipu, service.PlatformDeepseek,
			service.PlatformGemini, service.PlatformCline, service.PlatformCommandCode:
			return true
		}
	}
	return apiKey.Group.AllowMessagesDispatch
}

func openAICompatibleTextTargetAllowed(c *gin.Context, apiKey *service.APIKey, model string) bool {
	return compositeTargetPlatformAllowed(c, apiKey, model,
		service.PlatformOpenAI, service.PlatformGrok,
		service.PlatformKimi, service.PlatformZhipu, service.PlatformDeepseek, service.PlatformMiniMax,
		service.PlatformCline, service.PlatformCommandCode)
}

// isResponsesWebSocketCompositePlatform 限定 composite 分组在 Responses WebSocket
// 上可服务的目标平台。CN 供应商（kimi/zhipu/deepseek）刻意排除：其账号无法通过
// WSv2 ingress 的 transport 过滤，且 WS HTTP 桥没有面向 CN 的 Responses 转换，
// 放行只会把明确的策略拒绝变成误导性的 "no available account"。
func isResponsesWebSocketCompositePlatform(platform string) bool {
	switch platform {
	case service.PlatformOpenAI, service.PlatformGrok:
		return true
	default:
		return false
	}
}

// NewOpenAIGatewayHandler creates a new OpenAIGatewayHandler
func NewOpenAIGatewayHandler(
	gatewayService *service.OpenAIGatewayService,
	concurrencyService *service.ConcurrencyService,
	billingCacheService *service.BillingCacheService,
	apiKeyService *service.APIKeyService,
	usageRecordWorkerPool *service.UsageRecordWorkerPool,
	errorPassthroughService *service.ErrorPassthroughService,
	contentModerationService *service.ContentModerationService,
	opsService *service.OpsService,
	cfg *config.Config,
) *OpenAIGatewayHandler {
	pingInterval := time.Duration(0)
	maxAccountSwitches := 3
	var searchLimiter *alphaSearchLimiter
	// 单个请求的重试硬上限（总尝试次数/总耗时/退避），进程级，见 retry_guard.go。
	ConfigureRetryGuard(cfg)
	// 「没有可用账号」的 503 用断路器的最早恢复时间算 Retry-After（见 retry_after.go）。
	registerCircuitRecoveryHint(gatewayService)
	if cfg != nil {
		searchLimiter = newAlphaSearchLimiter(cfg.Gateway.AlphaSearch)
		pingInterval = time.Duration(cfg.Concurrency.PingInterval) * time.Second
		if cfg.Gateway.MaxAccountSwitches > 0 {
			maxAccountSwitches = cfg.Gateway.MaxAccountSwitches
		}
	}
	concurrencyHelper := NewConcurrencyHelper(concurrencyService, SSEPingFormatComment, pingInterval)
	return &OpenAIGatewayHandler{
		gatewayService:           gatewayService,
		billingCacheService:      billingCacheService,
		apiKeyService:            apiKeyService,
		usageRecordWorkerPool:    usageRecordWorkerPool,
		errorPassthroughService:  errorPassthroughService,
		contentModerationService: contentModerationService,
		opsService:               opsService,
		concurrencyHelper:        concurrencyHelper,
		imageLimiter:             &imageConcurrencyLimiter{},
		alphaSearchLimiter:       searchLimiter,
		maxAccountSwitches:       maxAccountSwitches,
		cfg:                      cfg,
	}
}

// Responses handles OpenAI Responses API endpoint
// POST /openai/v1/responses
func (h *OpenAIGatewayHandler) Responses(c *gin.Context) {
	// 局部兜底：确保该 handler 内部任何 panic 都不会击穿到进程级。
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)
	compactStartedAt := time.Now()
	defer h.logOpenAIRemoteCompactOutcome(c, compactStartedAt)
	setOpenAIClientTransportHTTP(c)

	ingress, body, ok := h.prepareOpenAIIngress(c, openAIIngressOptions{
		component:        "handler.openai_gateway.responses",
		lenientJSON:      true,
		checkDeepSeekMax: true,
		setInitialOpsCtx: true,
		writeErr:         h.errorResponse,
	})
	if !ok {
		return
	}
	requestStart := ingress.requestStart
	apiKey := ingress.apiKey
	subject := ingress.subject
	reqLog := ingress.reqLog
	sessionHashBody := body
	body, ok = h.normalizeOpenAIResponsesCompactRequest(c, reqLog, body)
	if !ok {
		return
	}
	legacyCompact := service.IsOpenAIResponsesCompactPath(c)
	nativeV2 := isBareOpenAIResponsesPath(c) && isOpenAIRemoteCompactionV2Request(c, body)
	if nativeV2 {
		// 原生 v2 压缩出站前补注 x-codex-beta-features: remote_compaction_v2，
		// 与真实 Codex 线型一致（网关链剥头后本级负责恢复，#5586）。
		service.MarkOpenAINativeCompactionV2(c)
	}
	// body-signal compact：上游 unary 等待期间向下游发 SSE 注释行心跳，防止
	// 反向代理空闲超时掐断长压缩连接（#3887）。首拍延迟一个心跳间隔，快速
	// 失败仍走 JSON+状态码链路；未标记客户端流式或间隔为 0 时是 no-op。
	stopCompactKeepalive := service.StartOpenAICompactSSEKeepalive(c, h.openAICompactKeepaliveInterval())
	defer stopCompactKeepalive()

	reqModel, ok := validateOpenAIJSONModel(c, reqLog, body, true, false, h.errorResponse)
	if !ok {
		return
	}
	finishModelResponse := service.InstallRequestedModelResponse(c, "openai", clientRequestedModel(c, reqModel), func() bool {
		return service.ContextShouldReturnRequestedModel(c)
	})
	defer finishModelResponse()
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !openAICompatibleTextTargetAllowed(c, apiKey, reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}
	if filtered, removed := stripDeepSeekUnsupportedImages(c, apiKey, reqModel, body, "responses"); removed > 0 {
		body = filtered
		sessionHashBody = body
		reqLog.Info("openai_responses.deepseek_images_removed", zap.Int("image_parts", removed))
	}
	if cappedBody, changed, err := applyOpenAIReasoningEffortPolicyForRequest(c, apiKey, body); err != nil {
		respondOpenAIReasoningEffortPolicyError(c, err, h.errorResponse)
		return
	} else if changed {
		body = cappedBody
	}
	bootstrap := applyCodexBootstrapNormalizations(c, body)
	body = bootstrap.Body
	bootstrap.Body = nil
	if bootstrap.UntrustedContext {
		reqLog.Info("openai.codex_untrusted_context_normalized",
			zap.String("normalization", "call_output_to_user_message"),
		)
	}
	if bootstrap.Automation {
		reqLog.Info("openai.codex_automation_bootstrap_normalized",
			zap.String("normalization", "call_output_to_user_message"),
		)
	}
	if bootstrap.Delegation {
		reqLog.Info("openai.codex_delegation_bootstrap_normalized",
			zap.String("normalization", "call_output_to_user_message"),
		)
	}

	reqStream, ok := parseOpenAICompatibleStream(c, body)
	if !ok {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	validatedServiceTier, err := service.ValidateOpenAIServiceTierField(c, body)
	if err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if msg, ok := validateOpenAICompatTemperature(reqModel, "", openAICompatibleRequestPlatform(c.Request.Context(), apiKey), body, len(apiKey.CandidateGroupIDs()) <= 1 && service.ContextShouldStrictMessagesValidation(c)); !ok {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", msg)
		return
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))
	previousResponseID := strings.TrimSpace(service.RequestBodyTop(c, body).Get("previous_response_id").String())
	if previousResponseID != "" {
		previousResponseIDKind := service.ClassifyOpenAIPreviousResponseIDKind(previousResponseID)
		reqLog = reqLog.With(
			zap.Bool("has_previous_response_id", true),
			zap.String("previous_response_id_kind", previousResponseIDKind),
			zap.Int("previous_response_id_len", len(previousResponseID)),
		)
		if previousResponseIDKind == service.OpenAIPreviousResponseIDKindMessageID {
			reqLog.Warn("openai.request_validation_failed",
				zap.String("reason", "previous_response_id_looks_like_message_id"),
			)
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "previous_response_id must be a response.id (resp_*), not a message id")
			return
		}
		groupID := int64(0)
		if apiKey.GroupID != nil {
			groupID = *apiKey.GroupID
		}
		owned, ownershipErr := h.gatewayService.ValidateOpenAIHTTPResponseOwner(
			c.Request.Context(),
			groupID,
			previousResponseID,
			subject.UserID,
			apiKey.ID,
		)
		if ownershipErr != nil {
			reqLog.Warn("openai.previous_response_owner_lookup_failed", zap.Error(ownershipErr))
		}
		if !owned {
			reqLog.Warn("openai.request_validation_failed", zap.String("reason", "previous_response_owner_mismatch"))
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "previous_response_id is not available for this user")
			return
		}
	}
	service.SetOpenAIHTTPResponseOwner(c, subject.UserID, apiKey.ID)

	pinnedFile, pinnedFileErr := h.gatewayService.ResolveOpenAIRequestPinnedFile(
		c.Request.Context(), apiKey, subject.UserID, body, false, previousResponseID,
	)
	if pinnedFileErr != nil {
		h.writeOpenAIFileRoutingError(c, pinnedFileErr, streamStarted)
		return
	}

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}

	// 使用 IsExplicitImageGenerationIntent 排除被动 image_gen namespace 声明。
	// Codex 在所有请求中被动声明 image_gen namespace，宽泛检测会导致禁了生图的
	// 分组中所有 Codex 请求被 403（#4447），并误占生图并发槽位。
	imageIntent := service.IsExplicitImageGenerationIntent(c, "/v1/responses", reqModel, body)
	if imageIntent {
		c.Request = c.Request.WithContext(service.WithOpenAIImageGenerationIntent(c.Request.Context()))
	}
	if imageIntent && len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
		h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
		return
	}
	var imageReleaseFunc func()
	if imageIntent {
		var imageAcquired bool
		imageReleaseFunc, imageAcquired = h.acquireImageGenerationSlot(c, streamStarted)
		if !imageAcquired {
			return
		}
		if imageReleaseFunc != nil {
			defer imageReleaseFunc()
		}
	}

	// 解析渠道级模型映射
	channelMapping := resolveChannelMappingPtr(c.Request.Context(), h.gatewayService, apiKey.GroupID, reqModel)
	forwardBody := openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
	seedOpenAIForwardImageIntentHint(c, channelMapping.Mapped, imageIntent)
	forwardModel := openAIChannelForwardModel(channelMapping, reqModel)
	c.Request = c.Request.WithContext(service.WithOpenAIForwardModel(
		c.Request.Context(),
		forwardModel,
		legacyCompact,
	))

	// 提前校验 function_call_output 是否具备可关联上下文，避免上游 400。
	if !h.validateFunctionCallOutputRequest(c, body, reqLog) {
		return
	}

	// 绑定错误透传服务，允许 service 层在非 failover 错误场景复用规则。
	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	// Get subscription info (may be nil)
	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	requestPlatform := openAICompatibleRequestPlatform(c.Request.Context(), apiKey)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	routingStart := time.Now()

	userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, reqLog)
	if !acquired {
		return
	}
	// 确保请求取消时也会释放槽位，避免长连接被动中断造成泄漏
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// 2. Re-check billing eligibility after wait
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai.billing_eligibility_check_failed", zap.Error(err))
		if writeCodexSpendLimitError(c, err, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	responsesPricingKind := service.BillingRequestKindToken
	if imageIntent {
		responsesPricingKind = service.BillingRequestKindImage
	}
	responsesPricingGuard := h.gatewayService.CheckPreRequestPricingGuard(
		c.Request.Context(), apiKey, subscription, channelMapping, nil, reqModel, responsesPricingKind, "", "",
	)
	if responsesPricingGuard.Reject {
		writeOpenAIPricingUnavailableError(h, c, streamStarted)
		return
	}
	deferResponsesPricingGuard := responsesPricingGuard.DeferToPostSelection

	// Pre-selection 4-tier video routing hook (PR-5 unified orchestration):
	// Runs AFTER auth, user concurrency slot, and billing eligibility checks,
	// and BEFORE inflight balance estimation, preauthorization, SSE keepalive,
	// and account selection.
	//   - L1: pinnedFile.IsGatewayStaged == false -> untouched native API-key pin
	//   - L3/L4: gateway_staged + openaivideo.Reference + eligible opted-in API-key
	//     or direct OAuth account -> TryExecuteUpstreamVideoReadBridge
	//   - L2-Agentic: gateway_staged + (mode=="agentic_ffmpeg" || auto && >180s)
	//   - L2-SinglePass: gateway_staged + <=180s PR-3 single-pass FFmpeg bridge
	//   - Client Bridge: execution:"client" bidirectional protocol bridge (no FFmpeg)
	var (
		stagedVideoExpanded             bool
		stagedVideoHasAudio             bool
		stagedVideoFrameCount           int
		stagedVideoGeneratedAudioParts  []service.OpenAIVideoBridgeAudioPartRef
		mediaInputTokenFloor            int
		origBodyBytes                   = len(body)
		upstreamVideoBridgeActive       bool
		stagedUpstreamRecord            *service.OpenAIFileRecord
		agenticVideoSession             *service.OpenAIVideoAgenticSession
		clientVideoBridgeInbound        *service.ClientVideoBridgeInboundResult
		clientVideoBridgeActive         bool
		canonicalPreClientBody          []byte
		videoBridgeAudioFallbackApplied bool
	)
	defer func() {
		if agenticVideoSession != nil {
			_ = agenticVideoSession.Close()
		}
	}()
	if pinnedFile != nil && pinnedFile.IsGatewayStaged {
		tenant := service.ResolveOpenAIFileTenant(apiKey, subject.UserID)
		refID, refMatched, refErr := service.MatchesUpstreamVideoReadReference(body)
		if requestPlatform == service.PlatformOpenAI && !legacyCompact && !nativeV2 &&
			h.gatewayService.UpstreamVideoBridgeAllowed() &&
			refMatched && refErr == nil &&
			pinnedFile.Record != nil && pinnedFile.Record.FileID == refID &&
			h.gatewayService.HasEligibleUpstreamVideoReadAccount(c.Request.Context(), apiKey, reqModel) {
			upstreamVideoBridgeActive = true
			stagedUpstreamRecord = pinnedFile.Record
			pinnedFile = nil
		} else if h.gatewayService.LocalVideoBridgeAllowed() {
			localBridgeCap := openAIResponsesRequiredCapabilityForRequest(imageIntent, true, requestPlatform)
			omitVideoAudio, videoAudioNotice := h.gatewayService.ShouldPreemptivelyDropVideoBridgeAudio(c.Request.Context(), apiKey, reqModel, localBridgeCap)
			plan, handled, planErr := h.gatewayService.PlanStagedVideoLocalRouteWithOptions(c.Request.Context(), tenant, pinnedFile, body, service.OpenAIVideoLocalRouteOptions{
				OmitAudio:       omitVideoAudio,
				AudioOmitNotice: videoAudioNotice,
			})
			if planErr != nil {
				if errors.Is(planErr, context.Canceled) && c.Request.Context().Err() != nil {
					return
				}
				h.writeOpenAIFileRoutingError(c, planErr, streamStarted)
				return
			}
			if !handled || plan == nil || (plan.SinglePass == nil && plan.AgenticSession == nil) {
				h.writeOpenAIFileRoutingError(
					c,
					service.NewOpenAIStagedFileUnsupportedEndpointError("HTTP /v1/responses (video bridge executor not enabled)"),
					streamStarted,
				)
				return
			}
			if plan.AgenticSession != nil {
				agenticVideoSession = plan.AgenticSession
				body = agenticVideoSession.InitialBody
				forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
				pinnedFile = nil
				stagedVideoExpanded = true
				stagedVideoHasAudio = agenticVideoSession.HasAudio
			} else {
				expandRes := plan.SinglePass
				if len(expandRes.ExpandedBody) == 0 {
					h.writeOpenAIFileRoutingError(
						c,
						service.NewOpenAIStagedFileUnsupportedEndpointError("HTTP /v1/responses (video bridge executor not enabled)"),
						streamStarted,
					)
					return
				}
				body = expandRes.ExpandedBody
				forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
				pinnedFile = nil
				stagedVideoExpanded = true
				stagedVideoHasAudio = expandRes.HasAudio
				stagedVideoFrameCount = expandRes.FrameCount
				stagedVideoGeneratedAudioParts = expandRes.GeneratedAudioParts
				mediaInputTokenFloor = expandRes.MediaInputTokenFloor
				if mediaInputTokenFloor > 0 {
					c.Request = c.Request.WithContext(service.WithMediaInputTokenFloor(c.Request.Context(), mediaInputTokenFloor))
				}
			}
		} else if h.gatewayService.UpstreamVideoBridgeAllowed() {
			if !refMatched || refErr != nil {
				msg := "Upstream video_read bridge requires a single non-streaming server video_read request"
				if refErr != nil {
					msg = refErr.Error()
				}
				h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", msg, streamStarted)
				return
			}
			if msg, unsupported := h.gatewayService.OpenAIVideoReadPlanToolUnsupported(c.Request.Context(), apiKey, reqModel); unsupported {
				h.handleStreamingAwareError(c, http.StatusUnprocessableEntity, "invalid_request_error", msg, streamStarted)
				return
			}
			h.handleStreamingAwareError(c, http.StatusUnprocessableEntity, "invalid_request_error", openaivideo.ErrUnsupported.Error(), streamStarted)
			return
		} else {
			h.writeOpenAIFileRoutingError(
				c,
				service.NewOpenAIStagedFileUnsupportedEndpointError("HTTP /v1/responses (video bridge executor not enabled)"),
				streamStarted,
			)
			return
		}
	}

	isClientVideoProtocolReq := pinnedFile == nil &&
		!upstreamVideoBridgeActive &&
		!stagedVideoExpanded &&
		requestPlatform == service.PlatformOpenAI &&
		!legacyCompact && !nativeV2 &&
		service.HasOpenAIClientVideoReadRequest(body)
	hasClientVideoReadOutput := isClientVideoProtocolReq && service.HasOpenAIClientVideoReadOutputItem(body)
	hasClientVideoReq := isClientVideoProtocolReq && h.gatewayService.ClientVideoBridgeAllowed()
	if hasClientVideoReq {
		canonicalPreClientBody = append([]byte(nil), body...)
		clientCap := openAIResponsesRequiredCapabilityForRequest(imageIntent, true, requestPlatform)
		if h.gatewayService.ShouldPreemptivelyBridgeClientVideoRead(c.Request.Context(), apiKey, reqModel, clientCap) {
			omitClientAudio, clientAudioNotice := h.gatewayService.ShouldPreemptivelyDropVideoBridgeAudio(c.Request.Context(), apiKey, reqModel, clientCap)
			inbound, transErr := service.TranslateInboundClientVideoReadRequestWithOptions(body, service.ClientVideoBridgeTranslateOptions{
				OmitAudio:       omitClientAudio,
				AudioOmitNotice: clientAudioNotice,
			})
			if transErr != nil {
				h.writeOpenAIFileRoutingError(c, transErr, streamStarted)
				return
			}
			clientVideoBridgeActive = true
			clientVideoBridgeInbound = inbound
			body = inbound.TranslatedBody
			forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			if inbound.MediaInputTokenFloor > 0 {
				mediaInputTokenFloor = inbound.MediaInputTokenFloor
				c.Request = c.Request.WithContext(service.WithMediaInputTokenFloor(c.Request.Context(), mediaInputTokenFloor))
			}
		}
	}

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightReq := tokenInflightEstimate(c, reqModel, body)
	if upstreamVideoBridgeActive || agenticVideoSession != nil {
		inflightReq.Turns = openaivideo.MaxInferenceTurns
	}
	if (stagedVideoExpanded || clientVideoBridgeActive) && mediaInputTokenFloor > 0 {
		// Combine pre-expansion text bytes with calibrated media input token floor
		// so inflight reservation neither under-counts tiny synthetic frames nor
		// over-inflates multi-megabyte base64 data URIs.
		mediaBytes := mediaInputTokenFloor * service.OpenAIVideoBridgeInflightBytesPerToken
		if mediaBytes > 0 && origBodyBytes <= math.MaxInt-mediaBytes {
			inflightReq.BodyBytes = origBodyBytes + mediaBytes
		}
	}
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, inflightReq)
	if err != nil {
		reqLog.Info("openai.inflight_reservation_rejected", zap.Error(err))
		if writeCodexSpendLimitError(c, err, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightRelease()

	// Generate session hash (header first; fallback to prompt_cache_key)
	sessionHash := h.gatewayService.GenerateSessionHash(c, sessionHashBody)
	if h.rejectIfGrokModerationSessionBlocked(c, apiKey, sessionHashBody) {
		return
	}
	if h.rejectIfCyberSessionBlocked(c, apiKey, sessionHashBody, reqModel, cyberBlockFormatResponses) {
		return
	}
	c.Request = c.Request.WithContext(service.WithOpenAIGuardianParentAffinity(
		c.Request.Context(), c, sessionHashBody, reqModel,
	))
	requireCompact := legacyCompact

	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	firstOutputTimeoutSwitchCount := 0
	profitVetoCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	budget := newFailoverBudgetForBodySize(len(body)) // 单请求重试硬上限：总尝试次数 + 总耗时（>=1 MiB 收敛尝试次数）
	var lastFailoverErr *service.UpstreamFailoverError
	oauth429FailoverState := service.OpenAIOAuth429FailoverState{FillScheduling: true}
	var passthroughFailoverState openAIPassthroughFailoverState
	var filteredSource string
	filteredSelections := 0
	filteredEnabled := h.cfg != nil && len(h.cfg.Gateway.OpenAIRequestFilteredHosts) > 0 &&
		c.Request.URL.Path == EndpointResponses && !imageIntent && !nativeV2 && !legacyCompact &&
		pinnedFile == nil && !stagedVideoExpanded && !upstreamVideoBridgeActive && !clientVideoBridgeActive && agenticVideoSession == nil &&
		requestPlatform == service.PlatformOpenAI && apiKey.GroupID != nil && apiKey.Group != nil &&
		apiKey.Group.Platform == service.PlatformOpenAI && apiKey.Group.ID == *apiKey.GroupID &&
		len(apiKey.RouteGroupIDs) <= 1
	accountSlotBusySeen := false
	// 可重放尝试的已观测用量：重试成功则丢弃，穷尽/中止则补记（issue #456）。
	retainedUsage := &retainedOpenAIUsage{}
	// 生图意图的 /v1/responses 请求必须调度到确实支持 Responses API 的账号，否则
	// 会在 forward 阶段被静默降级为无法生图的 Chat Completions 直转（#4417）。
	// 仅对 OpenAI 平台生效：Grok 生图走独立的 forwardGrokResponses 路径，不应被过滤。
	// 复用前置权限与并发阶段在未修改 body 上确认的显式生图意图，避免大 tools 请求重复扫描。
	// 该判断已排除 Codex 被动 image_gen namespace，避免 CC-only 账号被误过滤（#4476）。
	hasVideoReadOrRef := service.HasOpenAIVideoReadOrVideoReferenceRequest(body)
	hasServerVideoRead := hasVideoReadOrRef && service.HasOpenAIServerVideoReadRequest(body)
	needsResponses := nativeV2 || legacyCompact || hasVideoReadOrRef || stagedVideoExpanded || upstreamVideoBridgeActive || clientVideoBridgeActive
	if stagedVideoExpanded {
		// Locally bridged staged videos have already stripped video_read and
		// expanded input_video_reference; downgrade from FilesResponses to
		// Responses so standard API-key / SIWC accounts can serve them.
		hasServerVideoRead = false
	}
	requiredCapability := openAIResponsesRequiredCapabilityForRequest(imageIntent, needsResponses, requestPlatform)
	if upstreamVideoBridgeActive && requestPlatform == service.PlatformOpenAI {
		requiredCapability = service.OpenAIEndpointCapabilityCodexVideoRead
	} else if hasServerVideoRead && requestPlatform == service.PlatformOpenAI {
		requiredCapability = service.OpenAIEndpointCapabilityFilesResponses
	}
	// 生图尺寸档位分流：把 Responses 生图工具声明的 size 带进选号上下文。
	// 非 OpenAI 平台（Grok 生图走独立 forward 路径）不参与。
	imageSizeRouted := imageIntent && requestPlatform == service.PlatformOpenAI
	imageSize := ""
	if imageSizeRouted {
		imageSize = service.OpenAIResponsesImageRequestSize(body)
		c.Request = c.Request.WithContext(service.WithOpenAIImageSizeRouting(c.Request.Context(), imageSize))
	}

	// 分组利润控制：请求级装配定价上下文——pricingAt 固定本请求的
	// D 与计费高峰因子，选号、槽位终检与全部 failover 重入共用同一门与阈值。
	// 生图意图只影响能力路由与图片计费，不关门：混合 /v1/responses 请求的
	// token 计费部分仍受利润门保护，独立图片/视频端点才在门外。
	requestCtx := c.Request.Context()
	if !requireCompact && !imageIntent {
		requestCtx = h.gatewayService.WithCodexQuotaOverdraftScheduling(requestCtx)
	}
	pricingCtx, pricingAt := h.gatewayService.WithOpenAIRequestPricingContext(requestCtx, apiKey.GroupID)
	c.Request = c.Request.WithContext(pricingCtx)
	balanceGuard, err := preauthorizeTextGatewayRequest(
		pricingCtx, h.balancePreauthorizer, h.gatewayService,
		apiKey, subscription, forwardBody,
		service.BalancePreauthorizationBillingModel(reqModel, channelMapping),
		pricingAt, validatedServiceTier,
	)
	if err != nil {
		if writeCodexSpendLimitError(c, err, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	// Registered after the preauthorization refund defer so it runs first (LIFO):
	// billing hands the hold to the usage task before the refund can release it. It
	// also covers every exit path that does not settle inline.
	defer retainedUsage.settle(nil)
	if balanceGuard != nil {
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
	}
	// Cloudflare's proxied HTTP edge can terminate a request that has not
	// produced any origin bytes for roughly 120s.  The normal stream keepalive
	// starts only after an upstream response header arrives, so a provider that
	// stalls before headers can still cause a 524 while fill scheduling is
	// trying the next account.  For Responses streaming, emit protocol-safe SSE
	// comments during the whole account-selection/failover loop.  The keepalive
	// manager subtracts comment bytes from failover write accounting and turns a
	// post-commit error into response.failed rather than corrupting JSON.
	stopStreamHeaderKeepalive := func() {}
	if reqStream {
		stopStreamHeaderKeepalive = service.StartStreamSSEKeepalive(
			c,
			service.ResolveStreamSSEKeepaliveOptions(h.cfg, service.StreamSSEKeepaliveProtocolOpenAIResponses),
		)
	}
	defer stopStreamHeaderKeepalive()
	siwcCtx := service.WithOpenAISIWCRequiredCapabilities(c.Request.Context(), body)
	if upstreamVideoBridgeActive {
		// Upstream bridges (L3 API-key relay / L4 direct OAuth MCP) handle
		// video_read via CodexVideoRead eligibility rather than SIWC native
		// video_read capability probes.
		siwcCtx = service.WithoutOpenAISIWCCapabilityMask(
			siwcCtx,
			service.OpenAISIWCCapabilityVideoRead|service.OpenAISIWCCapabilityAudioVideo,
		)
	}
	if stagedVideoExpanded {
		// Only strip server-side video_read (already expanded into frames/audio);
		// never unconditionally strip HostedTools (preserves user's other hosted
		// tools such as code_interpreter/file_search/mcp) or VideoReadClient.
		siwcCtx = service.WithoutOpenAISIWCCapabilityMask(
			siwcCtx,
			service.OpenAISIWCCapabilityVideoRead,
		)
		if agenticVideoSession != nil {
			// Round-0 of L2-Agentic only carries text metadata, but Round-1+
			// injects extracted JPEG frames; require Multimodal up front so
			// text-only / multimodal_mode:force_off accounts are never picked.
			siwcCtx = service.WithOpenAISIWCRequiredCapabilityMask(siwcCtx, service.OpenAISIWCCapabilityMultimodal)
		}
		if stagedVideoHasAudio {
			siwcCtx = service.WithOpenAISIWCRequiredCapabilityMask(siwcCtx, service.OpenAISIWCCapabilityAudioVideo)
		}
	}
	if isClientVideoProtocolReq && !clientVideoBridgeActive {
		// Ensure Round-2+ client video continuation turns (which may omit
		// tools:[video_read] while replaying video_metadata_call_output or
		// video_read_call_output) still enforce VideoReadClient routing.
		siwcCtx = service.WithOpenAISIWCRequiredCapabilityMask(siwcCtx, service.OpenAISIWCCapabilityVideoReadClient)
	}
	if clientVideoBridgeActive {
		siwcCtx = service.WithoutOpenAISIWCCapabilityMask(
			siwcCtx,
			service.OpenAISIWCCapabilityVideoReadClient,
		)
		if clientVideoBridgeInbound != nil && clientVideoBridgeInbound.HasFrames {
			siwcCtx = service.WithOpenAISIWCRequiredCapabilityMask(siwcCtx, service.OpenAISIWCCapabilityMultimodal)
		}
		if (clientVideoBridgeInbound != nil && clientVideoBridgeInbound.HasAudio) ||
			service.ExtractOpenAISIWCRequiredCapabilities(body)&service.OpenAISIWCCapabilityAudioVideo != 0 {
			siwcCtx = service.WithOpenAISIWCRequiredCapabilityMask(siwcCtx, service.OpenAISIWCCapabilityAudioVideo)
		} else {
			siwcCtx = service.WithoutOpenAISIWCCapabilityMask(siwcCtx, service.OpenAISIWCCapabilityAudioVideo)
		}
	}
	if legacyCompact || nativeV2 {
		siwcCtx = service.WithOpenAISIWCRequiredCapabilityMask(siwcCtx, service.OpenAISIWCCapabilityNativeCompaction)
	}
	if nativeV2 {
		siwcCtx = service.WithOpenAINativeCompactionRequired(siwcCtx)
	}
	c.Request = c.Request.WithContext(service.WithOpenAIPreferNativeResponses(siwcCtx))

	// Dynamic fallback activator for execution:"client" bidirectional bridge:
	// when native video_read(client) is rejected across the group before any
	// semantic bytes reach the client, rewrite into standard function tools and
	// replay once across the pool without leaking internal __sub2_ names.
	isClientVideoFallbackErr := func(fe *service.UpstreamFailoverError) bool {
		if fe == nil {
			return false
		}
		return service.IsOpenAIUnsupportedVideoReadToolErrorForContext(c.Request.Context(), fe.StatusCode, fe.ResponseBody)
	}
	activateClientVideoBridgeFallback := func() (activated bool, wroteErr bool) {
		// Check semantic output (ignoring pure SSE keepalive comment heartbeats)
		// so streaming cold-start fallback works even after pre-header keepalives.
		if !hasClientVideoReq || clientVideoBridgeActive || len(canonicalPreClientBody) == 0 ||
			service.IsResponseCommitted(c) || service.OpenAICompactKeepaliveAdjustedWrittenSize(c) > 0 {
			return false, false
		}
		omitClientAudio, clientAudioNotice := h.gatewayService.ShouldPreemptivelyDropVideoBridgeAudio(c.Request.Context(), apiKey, reqModel, requiredCapability)
		inbound, transErr := service.TranslateInboundClientVideoReadRequestWithOptions(canonicalPreClientBody, service.ClientVideoBridgeTranslateOptions{
			OmitAudio:       omitClientAudio,
			AudioOmitNotice: clientAudioNotice,
		})
		if transErr != nil {
			h.writeOpenAIFileRoutingError(c, transErr, streamStarted)
			return false, true
		}
		clientVideoBridgeActive = true
		clientVideoBridgeInbound = inbound
		body = inbound.TranslatedBody
		forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
		updatedCtx := service.WithoutOpenAISIWCCapabilityMask(
			c.Request.Context(),
			service.OpenAISIWCCapabilityVideoReadClient,
		)
		if inbound.HasFrames {
			updatedCtx = service.WithOpenAISIWCRequiredCapabilityMask(updatedCtx, service.OpenAISIWCCapabilityMultimodal)
		}
		if inbound.HasAudio || service.ExtractOpenAISIWCRequiredCapabilities(body)&service.OpenAISIWCCapabilityAudioVideo != 0 {
			updatedCtx = service.WithOpenAISIWCRequiredCapabilityMask(updatedCtx, service.OpenAISIWCCapabilityAudioVideo)
		} else {
			updatedCtx = service.WithoutOpenAISIWCCapabilityMask(updatedCtx, service.OpenAISIWCCapabilityAudioVideo)
		}
		mediaInputTokenFloor = inbound.MediaInputTokenFloor
		updatedCtx = service.WithReplacedMediaInputTokenFloor(updatedCtx, mediaInputTokenFloor)
		c.Request = c.Request.WithContext(updatedCtx)
		failedAccountIDs = make(map[int64]struct{})
		sameAccountRetryCount = make(map[int64]int)
		lastFailoverErr = nil
		switchCount = 0
		budget = newFailoverBudgetForBodySize(len(body))
		return true, false
	}

	// Dynamic single-retry frames-only fallback for video bridges carrying
	// bridged input_audio (L2-SinglePass, L2-Agentic pre-Round-0, and Client
	// execution:"client" bridge). Strictly never touches direct non-video audio
	// requests, never crosses groups, and runs at most once per request.
	canVideoBridgeAudioFallback := func() bool {
		if !h.gatewayService.VideoBridgeDropAudioOnUnsupported() || videoBridgeAudioFallbackApplied {
			return false
		}
		if service.IsResponseCommitted(c) || service.OpenAICompactKeepaliveAdjustedWrittenSize(c) > 0 {
			return false
		}
		if stagedVideoExpanded && stagedVideoHasAudio {
			return true
		}
		if clientVideoBridgeActive && clientVideoBridgeInbound != nil && clientVideoBridgeInbound.HasAudio && len(canonicalPreClientBody) > 0 {
			return true
		}
		return false
	}
	activateVideoBridgeAudioFallback := func() (activated bool, wroteErr bool) {
		if !canVideoBridgeAudioFallback() {
			return false, false
		}
		videoBridgeAudioFallbackApplied = true
		switch {
		case stagedVideoExpanded && agenticVideoSession != nil && stagedVideoHasAudio:
			if err := agenticVideoSession.DowngradeToFramesOnly(service.VideoBridgeAudioFallbackNotice); err != nil {
				h.writeOpenAIFileRoutingError(c, err, streamStarted)
				return false, true
			}
			stagedVideoHasAudio = false
			body = agenticVideoSession.InitialBody
			forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
		case stagedVideoExpanded && agenticVideoSession == nil && stagedVideoHasAudio:
			if len(body) == 0 {
				return false, false
			}
			strippedBody, strippedCount, remainingFrames, stripErr := service.StripVideoBridgeInputAudioFromBodyWithRefs(
				body,
				service.VideoBridgeAudioFallbackNotice,
				stagedVideoGeneratedAudioParts,
			)
			if stripErr != nil {
				h.writeOpenAIFileRoutingError(c, stripErr, streamStarted)
				return false, true
			}
			if strippedCount == 0 {
				return false, false
			}
			stagedVideoHasAudio = false
			stagedVideoGeneratedAudioParts = nil
			body = strippedBody
			forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			frameCount := stagedVideoFrameCount
			if frameCount <= 0 {
				frameCount = remainingFrames
			}
			mediaInputTokenFloor = service.ComputeVideoBridgeMediaInputTokenFloor(frameCount, false, 0)
		case clientVideoBridgeActive && clientVideoBridgeInbound != nil && clientVideoBridgeInbound.HasAudio:
			inbound, transErr := service.TranslateInboundClientVideoReadRequestWithOptions(canonicalPreClientBody, service.ClientVideoBridgeTranslateOptions{
				OmitAudio:       true,
				AudioOmitNotice: service.VideoBridgeAudioFallbackNotice,
			})
			if transErr != nil {
				h.writeOpenAIFileRoutingError(c, transErr, streamStarted)
				return false, true
			}
			if !inbound.AudioDropped {
				return false, false
			}
			clientVideoBridgeInbound = inbound
			body = inbound.TranslatedBody
			forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			mediaInputTokenFloor = inbound.MediaInputTokenFloor
		default:
			return false, false
		}

		updatedCtx := c.Request.Context()
		if service.ExtractOpenAISIWCRequiredCapabilities(body)&service.OpenAISIWCCapabilityAudioVideo == 0 {
			updatedCtx = service.WithoutOpenAISIWCCapabilityMask(updatedCtx, service.OpenAISIWCCapabilityAudioVideo)
		} else {
			updatedCtx = service.WithOpenAISIWCRequiredCapabilityMask(updatedCtx, service.OpenAISIWCCapabilityAudioVideo)
		}
		updatedCtx = service.WithReplacedMediaInputTokenFloor(updatedCtx, mediaInputTokenFloor)
		c.Request = c.Request.WithContext(updatedCtx)
		// Pin the single frames-only retry strictly to the current group (never cross-group fallback).
		if apiKey != nil && len(apiKey.RouteGroupIDs) > 0 {
			pinned := *apiKey
			if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
				pinned.RouteGroupIDs = []int64{*apiKey.GroupID}
			} else {
				pinned.RouteGroupIDs = []int64{apiKey.RouteGroupIDs[0]}
			}
			apiKey = &pinned
		}
		failedAccountIDs = make(map[int64]struct{})
		sameAccountRetryCount = make(map[int64]int)
		lastFailoverErr = nil
		// Keep request-wide failover budget (attempts & elapsed) and switchCount
		// intact across the frames-only fallback. Grant one dedicated switch
		// allowance only if switches are already at the cap so the frames-only
		// retry can still try an alternative audio-free account.
		if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
			maxAccountSwitches = fillSchedulingSwitchBudget(maxAccountSwitches) + 1
		}
		reqLog.Info("openai.video_bridge_audio_fallback_activated",
			zap.Bool("staged_video", stagedVideoExpanded),
			zap.Bool("agentic_video", agenticVideoSession != nil),
			zap.Bool("client_video_bridge", clientVideoBridgeActive),
			zap.Int("frames_only_media_floor", mediaInputTokenFloor),
		)
		return true, false
	}

	var precomputedCyberPlan cyberSessionBlockWritePlan
	var precomputedCyberLastUserTurn string
	var hasPrecomputedCyber bool
	var precomputedGrokKeys []string
	var hasPrecomputedGrok bool
	var precomputedRequestPayloadHash string
	hookCtx, releaseHook := service.WithRequestBodyReleaseHook(c.Request.Context(), c, func(acc *service.Account) {
		if len(body) > 0 && precomputedRequestPayloadHash == "" {
			precomputedRequestPayloadHash = service.HashUsageRequestPayload(body)
		}
		if h.gatewayService != nil && apiKey != nil {
			if enabled, _ := h.gatewayService.CyberSessionBlockRuntime(c.Request.Context()); enabled {
				precomputedCyberPlan = buildCyberSessionBlockWritePlan(apiKey.ID, c, sessionHashBody)
				hasPrecomputedCyber = true
			}
		}
		if h.contentModerationService != nil && apiKey != nil && h.contentModerationService.ShouldExtractCyberPolicyLastUserTurn(c.Request.Context(), apiKey.GroupID, reqModel) {
			precomputedCyberLastUserTurn = service.ExtractCyberPolicyLastUserTurn(GetInboundEndpoint(c), body)
		}
		if acc != nil && strings.EqualFold(strings.TrimSpace(acc.Platform), service.PlatformGrok) && len(sessionHashBody) > 0 {
			precomputedGrokKeys = service.PrecomputeGrokModerationTranscriptKeys(apiKey, sessionHashBody)
			hasPrecomputedGrok = true
		}
		body = nil
		sessionHashBody = nil
		forwardBody = nil
	})
	c.Request = c.Request.WithContext(hookCtx)
	defer releaseHook.Clear(c)

	var deferredCyber deferredCyberPolicyAttempt
	defer func() {
		retainedUsage.settle(nil)
		deferredCyber.flush(c, retainedUsage.billed())
	}()

	for {
		// Streaming Forward intentionally detaches the upstream request so usage can
		// be drained after a disconnect. Re-check the client context before every
		// account attempt so a canceled request never starts a failover replay.
		if !openAIRequestAllowsFailoverReplay(c) {
			return
		}
		// Select account supporting the requested model
		if filteredSource != "" {
			// Cap snapshot misses, busy candidates and admission vetoes together.
			if filteredSelections >= maxProfitVetoAttempts {
				retainedUsage.settle(nil)
				h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
				return
			}
			filteredSelections++
		}
		reqLog.Debug("openai.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
		var (
			selection        *service.AccountSelectionResult
			scheduleDecision service.OpenAIAccountScheduleDecision
			routedKey        *service.APIKey
			err              error
		)
		if filteredSource != "" {
			selection, scheduleDecision, err = h.gatewayService.SelectAccountWithSchedulerForCapability(
				c.Request.Context(),
				apiKey.GroupID,
				"",
				"",
				reqModel,
				failedAccountIDs,
				service.OpenAIUpstreamTransportAny,
				requiredCapability,
				false,
				false,
				!imageIntent,
				requestPlatform,
			)
		} else if pinnedFile != nil {
			if _, failed := failedAccountIDs[pinnedFile.AccountID]; failed {
				if lastFailoverErr != nil {
					h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
				} else {
					h.writeOpenAIFileRoutingError(c, service.ErrOpenAIFileAccountUnavailable, streamStarted)
				}
				return
			}
			selection, scheduleDecision, routedKey, err = h.gatewayService.SelectPinnedOpenAIFileAccount(
				c.Request.Context(),
				apiKey,
				pinnedFile,
				reqModel,
				service.OpenAIUpstreamTransportAny,
				requiredCapability,
				requireCompact,
			)
		} else {
			selection, scheduleDecision, routedKey, err = h.gatewayService.SelectAccountWithSchedulerForCapabilityAlongKeyRoutes(
				c.Request.Context(),
				apiKey,
				openAIFailoverSchedulePreviousResponseID(previousResponseID, failedAccountIDs),
				sessionHash,
				reqModel,
				failedAccountIDs,
				service.OpenAIUpstreamTransportAny,
				requiredCapability,
				requireCompact,
				false,
				!imageIntent,
				requestPlatform,
			)
		}
		routeGroupChanged := false
		if err == nil && routedKey != nil {
			changed := keyRouteGroupChanged(apiKey, routedKey)
			routeGroupChanged = changed
			if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
				Previous: apiKey, Selected: routedKey, Subscription: &subscription,
				Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
			}); bindErr != nil {
				releaseRejectedKeyRouteSelection(selection)
				if writeCodexSpendLimitError(c, bindErr, streamStarted) {
					return
				}
				status, code, message, _ := billingErrorDetails(bindErr)
				h.handleStreamingAwareError(c, status, code, message, streamStarted)
				return
			}
			apiKey = routedKey
			if changed {
				forwardModel = openAIChannelForwardModel(channelMapping, reqModel)
				forwardBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
				c.Request = c.Request.WithContext(service.WithOpenAIForwardModel(c.Request.Context(), forwardModel, legacyCompact))
				seedOpenAIForwardImageIntentHint(c, channelMapping.Mapped, imageIntent)
			}
		}
		if err != nil {
			if failoverClientGone(c) {
				reqLog.Info("openai.account_select_aborted_client_disconnected", zap.Error(err))
				return
			}
			reqLog.Warn("openai.account_select_failed",
				zap.Error(openAICompatibleSelectionErrorForLog(err, requestPlatform)),
				zap.Int("excluded_account_count", len(failedAccountIDs)),
			)
			if pinnedFile != nil {
				h.writeOpenAIFileRoutingError(c, err, streamStarted)
				return
			}
			if len(failedAccountIDs) == 0 && lastFailoverErr == nil {
				if legacyCompact && errors.Is(err, service.ErrNoAvailableCompactAccounts) {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "compact_not_supported", "No available accounts support /responses/compact", streamStarted)
					return
				}
				if nativeV2 && errors.Is(err, service.ErrNoAvailableCompactAccounts) {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "compact_not_supported", "No available accounts support remote compaction", streamStarted)
					return
				}
				if errors.Is(err, service.ErrOpenAIVideoReadUnsupported) {
					if activated, wroteErr := activateClientVideoBridgeFallback(); activated {
						continue
					} else if wroteErr {
						return
					}
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					h.handleStreamingAwareErrorWithCode(c, http.StatusBadRequest, "invalid_request_error", "video_read_not_supported", "Unsupported tool type: video_read", streamStarted, false)
					return
				}
				if upstreamVideoBridgeActive {
					if msg, unsupported := h.gatewayService.OpenAIVideoReadPlanToolUnsupported(c.Request.Context(), apiKey, reqModel); unsupported {
						h.handleStreamingAwareError(c, http.StatusUnprocessableEntity, "invalid_request_error", msg, streamStarted)
						return
					}
				}
				if errors.Is(err, service.ErrOpenAIAudioVideoUnsupported) {
					if activated, wroteErr := activateVideoBridgeAudioFallback(); activated {
						continue
					} else if wroteErr {
						return
					}
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					h.handleStreamingAwareErrorWithCode(c, http.StatusBadRequest, "invalid_request_error", "audio_input_not_supported", "Audio or video input is not supported on this route", streamStarted, false)
					return
				}
				if hasServerVideoRead && requestPlatform == service.PlatformOpenAI {
					cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, requestPlatform)
					if cls.ModelNotFound {
						h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
						return
					}
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "video_read_not_supported", "No available OpenAI API-key accounts support server-side video_read", streamStarted)
					return
				}
				if imageSizeRouted {
					if tier, unsupported := h.gatewayService.OpenAIImageSizeTierUnsupported(c.Request.Context(), apiKey.GroupID, forwardModel, imageSize, requiredCapability, ""); unsupported {
						service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
						h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", service.OpenAIImageSizeTierUnsupportedMessage(imageSize, tier), streamStarted)
						return
					}
				}
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, requestPlatform)
				cls = classifySelectionFailureErrorFromGin(c, err, cls)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
				return
			}
			if lastFailoverErr != nil {
				if isClientVideoFallbackErr(lastFailoverErr) {
					if activated, wroteErr := activateClientVideoBridgeFallback(); activated {
						continue
					} else if wroteErr {
						return
					}
				}
				if service.IsOpenAIVideoBridgeUnsupportedAudioError(lastFailoverErr.StatusCode, lastFailoverErr.ResponseBody) {
					if activated, wroteErr := activateVideoBridgeAudioFallback(); activated {
						continue
					} else if wroteErr {
						return
					}
				}
				h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
			} else if errors.Is(err, service.ErrOpenAIVideoReadUnsupported) {
				if activated, wroteErr := activateClientVideoBridgeFallback(); activated {
					continue
				} else if wroteErr {
					return
				}
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
				h.handleStreamingAwareErrorWithCode(c, http.StatusBadRequest, "invalid_request_error", "video_read_not_supported", "Unsupported tool type: video_read", streamStarted, false)
			} else if accountSlotBusySeen {
				h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
			} else if upstreamVideoBridgeActive {
				if msg, unsupported := h.gatewayService.OpenAIVideoReadPlanToolUnsupported(c.Request.Context(), apiKey, reqModel); unsupported {
					h.handleStreamingAwareError(c, http.StatusUnprocessableEntity, "invalid_request_error", msg, streamStarted)
				} else {
					h.handleStreamingAwareError(c, http.StatusUnprocessableEntity, "invalid_request_error", openaivideo.ErrUnsupported.Error(), streamStarted)
				}
			} else {
				h.handleFailoverExhaustedSimple(c, 502, streamStarted)
			}
			return
		}
		if filteredSource != "" {
			// Hydration can change the account since the exclusion snapshot.
			if selection == nil || selection.Account == nil || !selection.Acquired ||
				!validFilteredAlternate(h.gatewayService, selection.Account, filteredSource, failedAccountIDs) {
				releaseRejectedKeyRouteSelection(selection)
				// Skip an ineligible hydrated candidate without waiting for
				// a slot or consuming an upstream attempt.
				if selection != nil && selection.Account != nil {
					id := selection.Account.ID
					if _, skipped := failedAccountIDs[id]; !skipped {
						failedAccountIDs[id] = struct{}{}
						continue
					}
				}
				retainedUsage.settle(nil)
				h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
				return
			}
		}
		if selection == nil || selection.Account == nil {
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
				return
			}
			if accountSlotBusySeen {
				h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
				return
			}
			cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, requestPlatform)
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
			return
		}
		if previousResponseID != "" && selection != nil && selection.Account != nil {
			reqLog.Debug("openai.account_selected_with_previous_response_id", zap.Int64("account_id", selection.Account.ID))
		}
		reqLog.Debug("openai.account_schedule_decision",
			zap.String("layer", scheduleDecision.Layer),
			zap.Bool("sticky_previous_hit", scheduleDecision.StickyPreviousHit),
			zap.Bool("sticky_session_hit", scheduleDecision.StickySessionHit),
			zap.Int("candidate_count", scheduleDecision.CandidateCount),
			zap.Int("top_k", scheduleDecision.TopK),
			zap.Int64("latency_ms", scheduleDecision.LatencyMs),
			zap.Float64("load_skew", scheduleDecision.LoadSkew),
		)
		account := selection.Account
		if len(body) > 0 {
			resolvedModel := openAIChannelForwardModel(channelMapping, reqModel)
			if accountMapped := strings.TrimSpace(account.GetMappedModel(resolvedModel)); accountMapped != "" {
				resolvedModel = accountMapped
			}
			strictServingGroup := apiKey != nil && apiKey.Group != nil && apiKey.Group.StrictMessagesValidation
			if msg, ok := validateOpenAICompatTemperature(reqModel, resolvedModel, account.Platform, body, strictServingGroup); !ok {
				releaseRejectedKeyRouteSelection(selection)
				retainedUsage.settle(nil)
				h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", msg, streamStarted)
				return
			}
		}
		if deferResponsesPricingGuard || routeGroupChanged {
			postGuard := h.gatewayService.CheckPreRequestPricingGuard(
				c.Request.Context(), apiKey, subscription, channelMapping, account, reqModel, responsesPricingKind, imageSize, "",
			)
			if postGuard.Reject {
				releaseRejectedKeyRouteSelection(selection)
				retainedUsage.settle(nil)
				writeOpenAIPricingUnavailableError(h, c, streamStarted)
				return
			}
		}
		if previousResponseID != "" && requestPlatform == service.PlatformOpenAI && !account.IsOpenAIApiKey() {
			// The public Responses HTTP API supports previous_response_id on API-key
			// accounts. OAuth/SetupToken upstreams do not, so keep searching instead
			// of silently deleting continuation state from a mixed account pool.
			failedAccountIDs[account.ID] = struct{}{}
			selection.ReleaseRouteProbe()
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
				selection.ReleaseFunc = nil
			}
			recordLastFailoverErrForContext(c, &lastFailoverErr, &service.UpstreamFailoverError{
				StatusCode:               http.StatusBadRequest,
				Stage:                    service.GatewayFailureStageInference,
				Scope:                    service.GatewayFailureScopeRequest,
				Reason:                   service.OpenAIHTTPContinuationUnsupportedReason,
				ClientStatusCode:         http.StatusBadRequest,
				ClientMessage:            previousResponseIDRequiresAPIKeyMessage,
				LocalSkipWithoutUpstream: true,
			})
			reqLog.Debug("openai.account_skipped_http_continuation_unsupported",
				zap.Int64("account_id", account.ID),
				zap.String("account_type", account.Type),
			)
			continue
		}
		if upstreamVideoBridgeActive {
			if _, eligible := h.gatewayService.ShouldRouteUpstreamVideoReadBridge(c.Request.Context(), apiKey, account, forwardBody); !eligible {
				failedAccountIDs[account.ID] = struct{}{}
				selection.ReleaseRouteProbe()
				if selection.ReleaseFunc != nil {
					selection.ReleaseFunc()
					selection.ReleaseFunc = nil
				}
				continue
			}
		}
		if filteredSource == "" {
			sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		}
		reqLog.Debug("openai.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))
		setOpsSelectedAccountModel(c, account)

		accountReleaseFunc, slotResult := h.acquireResponsesAccountSlotWithFailover(c, apiKey.GroupID, sessionHash, selection, reqStream, &streamStarted, reqLog, lastFailoverErr, nil)
		slotSessionHash := sessionHash
		if selection.PreserveStickyBinding() {
			slotSessionHash = ""
		}
		switch h.openAISlotLoopActionWithFailover(c, slotResult, account.ID, apiKey.GroupID, slotSessionHash, failedAccountIDs, &profitVetoCount, streamStarted, reqLog, &accountSlotBusySeen, lastFailoverErr, nil) {
		case openAISlotLoopStop:
			return
		case openAISlotLoopRotate:
			if pinnedFile != nil {
				h.writeOpenAIFileRoutingError(c, &service.OpenAIFileRoutingError{
					Status:  http.StatusServiceUnavailable,
					Code:    "service_unavailable",
					Message: fmt.Sprintf("The upstream account holding file %q is currently busy; please retry later", pinnedFile.Record.FileID),
					Cause:   service.ErrOpenAIFileAccountUnavailable,
				}, streamStarted)
				return
			}
			continue
		}

		// Forward request
		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		forwardStart := time.Now()
		// 用扣除非语义心跳字节的口径快照：心跳注释不构成语义响应，
		// 不能因心跳字节变化而放弃 failover 换号（#3887）。
		writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
		// 跨 passthrough 边界的 failover：从 Kiro 等透传账号切到 Bedrock 等非透传账号前，
		// 从不可变的 canonical forwardBody 派生本次尝试 body 并整块剔除上游私有的加密
		// reasoning item（含耦合的 id/summary），避免非透传上游 400 拒绝 Kiro reasoning 形态。
		// 粘性会话 / previous_response 归属命中是“目标账号可 hydrate 这些加密项”的唯一
		// 可靠证据；没有该证据的换号 attempt 在发送前剥离账号绑定的加密内容。
		encryptedHistoryOwnerMatched := scheduleDecision.StickySessionHit || scheduleDecision.StickyPreviousHit
		attemptBody := h.deriveOpenAIForwardAttemptBody(reqLog, forwardBody, account, &passthroughFailoverState, encryptedHistoryOwnerMatched)
		if len(failedAccountIDs) > 0 {
			attemptBody = service.RemovePreviousResponseIDFromBody(attemptBody)
		}
		forwardCtx := c.Request.Context()
		if pinnedFile != nil && !account.IsPoolMode() {
			forwardCtx = service.WithPreOutputFailoverDisabled(forwardCtx)
		} else if !account.IsPoolMode() && !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) && (!hasClientVideoReq || clientVideoBridgeActive) && !canVideoBridgeAudioFallback() {
			forwardCtx = service.WithPreOutputFailoverDisabled(forwardCtx)
		}
		service.ClearOpsUpstreamStatusCode(c)
		result, err := func(fwdBody []byte) (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			// A profit refresh can replace the admitted snapshot without
			// rechecking group, privacy or model authorization. Fail closed.
			if filteredSource != "" {
				if streamStarted || c.Writer.Written() || service.IsResponseCommitted(c) || forwardCtx.Err() != nil ||
					!h.gatewayService.CanForwardOpenAIRequestFilteredRetry(forwardCtx, apiKey.Group, account, selection.Account, forwardModel, requiredCapability) {
					return nil, lastFailoverErr
				}
				account = selection.Account
			}
			if filteredEnabled && !streamStarted {
				forwardCtx = service.WithOpenAIRequestFilteredFailover(forwardCtx, filteredSource != "")
			}
			if upstreamVideoBridgeActive {
				tenant := service.ResolveOpenAIFileTenant(apiKey, subject.UserID)
				bridgeRes, handled, bridgeErr := h.gatewayService.TryExecuteUpstreamVideoReadBridge(forwardCtx, service.UpstreamVideoReadBridgeInput{
					GinContext:  c,
					APIKey:      apiKey,
					Tenant:      tenant,
					Account:     account,
					PinnedFile:  stagedUpstreamRecord,
					Body:        fwdBody,
					ClientModel: reqModel,
					StartTime:   forwardStart,
				})
				if handled {
					return bridgeRes, bridgeErr
				}
			}
			if agenticVideoSession != nil {
				return h.gatewayService.ForwardAgenticFFmpegVideoBridge(forwardCtx, c, account, agenticVideoSession, fwdBody)
			}
			if isClientVideoProtocolReq && !clientVideoBridgeActive {
				// Ensure Round-2+ client video continuation turns (which may omit
				// tools:[video_read] while replaying video_metadata_call_output or
				// video_read_call_output) still enforce VideoReadClient routing.
				siwcCtx = service.WithOpenAISIWCRequiredCapabilityMask(siwcCtx, service.OpenAISIWCCapabilityVideoReadClient)
			}
			if clientVideoBridgeActive {
				return h.gatewayService.ForwardWithClientVideoBridge(forwardCtx, c, account, fwdBody, clientVideoBridgeInbound)
			}
			return h.gatewayService.Forward(forwardCtx, c, account, fwdBody)
		}(attemptBody)
		hasCyberMark := service.GetOpsCyberPolicy(c) != nil
		var cyberBlockBodyHTTP []byte
		cyberPayloadHash := precomputedRequestPayloadHash
		if hasCyberMark {
			cyberBlockBodyHTTP = sessionHashBody
			if cyberPayloadHash == "" && len(body) > 0 {
				cyberPayloadHash = service.HashUsageRequestPayload(body)
				precomputedRequestPayloadHash = cyberPayloadHash
			}
			attemptAPIKey := apiKey
			attemptAccount := account
			attemptSub := subscription
			attemptErr := err
			attemptBlockBody := cyberBlockBodyHTTP
			attemptPayloadHash := cyberPayloadHash
			attemptChannelFields := clientRequestedUsageFields(c, channelMapping, reqModel, "").Detached()
			deferredCyber.capture(c, func(hasSettledUsage bool) {
				h.recordCyberPolicyIfMarkedWithPrecomputed(c, attemptAPIKey, attemptAccount, attemptSub, reqModel, shouldRecordStandaloneCyberUsage(attemptErr, hasSettledUsage), attemptBlockBody, precomputedCyberPlan, hasPrecomputedCyber, body, precomputedCyberLastUserTurn, attemptChannelFields, attemptPayloadHash)
			})
		} else if service.GetOpsOpenAISafety(c) != nil {
			if isUpstreamFailoverError(err) {
				service.ClearOpsOpenAISafety(c)
			} else {
				h.recordOpenAISafetyIfMarked(c, apiKey, account, reqModel, sessionHashBody, precomputedCyberLastUserTurn)
			}
		}
		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if err == nil && result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		// #5148 对齐：错误返回携带的部分 result（流中断前上游已计量的 usage）照常
		// 入账。#456 起「上游接受后无终止帧结束」的可重放尝试也会带回估算 result，
		// 由 retainedUsage 在重试成功时丢弃、穷尽时补记，同一逻辑请求只计一次。
		submitResponsesUsage := func(res *service.OpenAIForwardResult) {
			if res == nil {
				return
			}
			stampOpenAIRequestedReasoningEffort(res, c)
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			requestPayloadHash := precomputedRequestPayloadHash
			if requestPayloadHash == "" && len(body) > 0 {
				requestPayloadHash = service.HashUsageRequestPayload(body)
				precomputedRequestPayloadHash = requestPayloadHash
			}
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, res)
			quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
			// Same group object the request context forces tiers from, captured before the async billing task runs.
			tierPolicy := service.OpenAITierBillingPolicyFromRequest(c.Request.Context(), apiKey)
			sessionID := service.ExtractClientSessionID(c)
			cyberBlocked := service.GetOpsCyberPolicy(c) != nil
			// worker 在请求结束后才跑：闭包里不能再带着 gin.Context（它连着整份请求体）。
			channelUsageFields := clientRequestedUsageFields(c, channelMapping, reqModel, res.UpstreamModel).Detached()
			// 计费锚点：本请求实际使用的分组（选路后 apiKey 已替换为路由 key）。
			// recordUsageCore 据此识别「Claude 模型被非 Claude 分组服务」的跨目录错配，
			// 改按 Claude 真价与承载 Claude 的上游分组倍率计费。
			billingGroup := apiKey.Group
			h.submitOpenAIUsageRecordTask(c.Request.Context(), res, func(ctx context.Context) {
				if billingGroup != nil {
					ctx = service.WithClaudePricingAnchor(ctx, billingGroup, false)
				}
				if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
					Result:             res,
					APIKey:             apiKey,
					User:               apiKey.User,
					Account:            account,
					Subscription:       subscription,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					RequestPayloadHash: requestPayloadHash,
					APIKeyService:      h.apiKeyService,
					QuotaPlatform:      quotaPlatform,
					TierPolicy:         tierPolicy,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
					PricingAt:          pricingAt,
					CyberBlocked:       cyberBlocked,
					NativeCompactionV2: nativeV2,
				}); err != nil {
					logger.L().With(
						zap.String("component", "handler.openai_gateway.responses"),
						zap.Int64("user_id", subject.UserID),
						zap.Int64("api_key_id", apiKey.ID),
						zap.Any("group_id", apiKey.GroupID),
						zap.String("model", reqModel),
						zap.Int64("account_id", account.ID),
					).Error("openai.record_usage_failed", zap.Error(err))
				}
			})
		}
		if err != nil {
			if service.IsBalanceHoldTopUpError(err) {
				if !service.IsResponseCommitted(c) && !openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err) && !failoverClientGone(c) {
					if !writeCodexSpendLimitError(c, err, streamStarted || c.Writer.Written()) {
						status, code, message, retryAfter := billingErrorDetails(err)
						if retryAfter > 0 {
							c.Header("Retry-After", strconv.Itoa(retryAfter))
						}
						h.handleStreamingAwareError(c, status, code, message, streamStarted || c.Writer.Written())
					}
				}
				reqLog.Warn("openai.balance_hold_topup_aborted",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
				return
			}
			if h.handleGrokModerationRefusalWithPrecomputedKeys(c, apiKey, account, sessionHashBody, precomputedGrokKeys, hasPrecomputedGrok, reqModel, reqStream, result, err, submitResponsesUsage) {
				retainedUsage.discard()
				return
			}
			h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), c, apiKey.GroupID, sessionHash, account, err)
			if service.IsClientStreamDisconnectError(err) || (result != nil && result.ClientDisconnect) {
				reqLog.Info("openai.client_disconnected",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
				// A client that left before anything was written is classified 499, and
				// a compact heartbeat is stopped, exactly as for a result-less disconnect.
				failoverClientGone(c)
				return
			}
			if failoverClientGone(c) {
				reqLog.Info("openai.client_disconnected",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
				return
			}
			if result != nil && result.ImageCount > 0 {
				reqLog.Warn("openai.forward_partial_error_with_image_result",
					zap.Int64("account_id", account.ID),
					zap.Int("image_count", result.ImageCount),
					zap.Error(err),
				)
			} else {
				var failoverErr *service.UpstreamFailoverError
				if errors.As(err, &failoverErr) {
					if failoverClientGone(c) {
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						reqLog.Info("openai.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if !openAIForwardMayFailover(c, writerSizeBeforeForward, failoverErr) {
						if failoverErr.Reason != service.OpenAIRequestFilteredReason {
							h.gatewayService.ObserveOpenAIAccountHealthFailure(c.Request.Context(), account, err)
						}
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						h.handleFailoverExhausted(c, failoverErr, true)
						return
					}
					// openAIForwardMayFailover 已确认写出的字节不含语义输出，
					// 但重试耗尽时仍须按已提交的 SSE 响应返回流内错误。
					if c.Writer.Written() {
						streamStarted = true
					}
					if videoBridgeAudioFallbackApplied && service.IsOpenAIVideoBridgeUnsupportedAudioError(failoverErr.StatusCode, failoverErr.ResponseBody) {
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					shouldRetryNext := failoverErr.ShouldRetryNextAccount()
					if shouldRetryNext {
						if reason := budget.spend(time.Now()); reason != "" {
							if isClientVideoFallbackErr(failoverErr) {
								if activated, wroteErr := activateClientVideoBridgeFallback(); activated {
									continue
								} else if wroteErr {
									return
								}
							}
							if service.IsOpenAIVideoBridgeUnsupportedAudioError(failoverErr.StatusCode, failoverErr.ResponseBody) {
								if activated, wroteErr := activateVideoBridgeAudioFallback(); activated {
									continue
								} else if wroteErr {
									return
								}
							}
							logFailoverBudgetExhausted(reqLog, reason, account.ID, failoverErr.StatusCode, &budget)
							recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
							markFailoverBudgetExhausted(lastFailoverErr)
							if failoverErr.ShouldReportAccountScheduleFailure() {
								h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, forwardModel, requireCompact, nil), false, nil, err)
							}
							retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
							h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
							return
						}
					}
					if filteredSource != "" {
						// No same-account retry or further rotation, even for a
						// different retryable failure on the alternate.
						if failoverErr.ShouldReportAccountScheduleFailure() {
							h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, forwardModel, requireCompact, nil), false, nil, err)
						}
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					if failoverErr.Reason == service.OpenAIRequestFilteredReason {
						filteredSource = h.gatewayService.OpenAIRequestFilteredHost(account)
						if !shouldRetryNext || switchCount >= maxAccountSwitches || filteredSource == "" || streamStarted ||
							!service.OpenAIRequestFilteredReplaySafe(c, sessionHashBody) ||
							!h.gatewayService.PrepareOpenAIRequestFilteredRetry(c.Request.Context(), apiKey.GroupID, filteredSource, failedAccountIDs) {
							retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
							h.handleFailoverExhausted(c, failoverErr, streamStarted)
							return
						}
					}
					// 池模式：同账号重试
					if shouldRetryNext && failoverErr.RetryableOnSameAccount {
						retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
						if !service.PreferAlternativeUpstream(c.Request.Context()) && sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) && !h.gatewayService.AccountCircuitOpen(account.ID) {
							recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
							sameAccountRetryCount[account.ID]++
							retryDelay := sameAccountRetryWait(failoverErr, sameAccountRetryCount[account.ID])
							retryFields := appendUpstreamRetryAfterField([]zap.Field{
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
								zap.Duration("retry_delay", retryDelay),
							}, failoverErr)
							reqLog.Warn("openai.pool_mode_same_account_retry", retryFields...)
							retainedUsage.retain(openAISettleUsage(result, submitResponsesUsage))
							clearCyberPolicyAttemptState(c, false)
							select {
							case <-c.Request.Context().Done():
								retainedUsage.settle(nil)
								return
							case <-time.After(retryDelay):
							}
							continue
						}
					}
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, forwardModel, requireCompact, nil), false, nil, err)
					}
					if pinnedFile != nil {
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						if service.IsOpenAIUnsupportedVideoReadToolErrorForContext(c.Request.Context(), failoverErr.StatusCode, failoverErr.ResponseBody) {
							h.handleStreamingAwareError(
								c,
								http.StatusBadRequest,
								"invalid_request_error",
								fmt.Sprintf("The upstream account holding file %q does not support server-side video_read; please re-upload the file", pinnedFile.Record.FileID),
								streamStarted,
							)
							return
						}
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					if !shouldRetryNext {
						if isClientVideoFallbackErr(failoverErr) {
							if activated, wroteErr := activateClientVideoBridgeFallback(); activated {
								continue
							} else if wroteErr {
								return
							}
						}
						if service.IsOpenAIVideoBridgeUnsupportedAudioError(failoverErr.StatusCode, failoverErr.ResponseBody) {
							if activated, wroteErr := activateVideoBridgeAudioFallback(); activated {
								continue
							} else if wroteErr {
								return
							}
						}
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					if openAIFirstOutputFailoverExhausted(h.cfg, failoverErr, &firstOutputTimeoutSwitchCount) {
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}

					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					if service.IsOpenAIVideoBridgeUnsupportedAudioError(failoverErr.StatusCode, failoverErr.ResponseBody) && canVideoBridgeAudioFallback() {
						if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) ||
							!h.gatewayService.HasRemainingAudioCapableAccountInGroup(c.Request.Context(), apiKey.GroupID, requestPlatform, forwardModel, requiredCapability, failedAccountIDs) {
							if activated, wroteErr := activateVideoBridgeAudioFallback(); activated {
								continue
							} else if wroteErr {
								return
							}
						}
					}
					if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
						if isClientVideoFallbackErr(failoverErr) {
							if activated, wroteErr := activateClientVideoBridgeFallback(); activated {
								continue
							} else if wroteErr {
								return
							}
						}
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					switchCount++
					if filteredSource != "" {
						// Never read, refresh or replace the caller's sticky binding
						// during alternate selection or post-slot admission.
						sessionHash = ""
						retainedUsage.retain(openAISettleUsage(result, submitResponsesUsage))
						clearCyberPolicyAttemptState(c, false)
						continue
					}
					if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr, switchCount, &oauth429FailoverState) {
						retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					failoverSwitchFields := []zap.Field{
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					}
					if account.Proxy != nil {
						failoverSwitchFields = append(failoverSwitchFields,
							zap.Int64("proxy_id", account.Proxy.ID),
							zap.String("proxy_name", account.Proxy.Name),
							zap.String("proxy_host", account.Proxy.Host),
							zap.Int("proxy_port", account.Proxy.Port),
						)
					} else if account.ProxyID != nil {
						failoverSwitchFields = append(failoverSwitchFields, zap.Int64p("proxy_id", account.ProxyID))
					}
					failoverSwitchFields = appendUpstreamRetryAfterField(failoverSwitchFields, failoverErr)
					reqLog.Warn("openai.upstream_failover_switching", failoverSwitchFields...)
					retainedUsage.retain(openAISettleUsage(result, submitResponsesUsage))
					clearCyberPolicyAttemptState(c, false)
					continue
				}
				if openAIForwardFailureCountsAsAccountFailure(c, err) {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, forwardModel, requireCompact, result), false, nil, err)
				}
				upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				wroteFallback := false
				if !upstreamErrorAlreadyCommunicated {
					wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
				}
				fields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
				}
				retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
				logGatewayForwardFailureWithWarn(reqLog, c, "openai.forward_failed", err, shouldLogOpenAIForwardFailureAsWarn(c, wroteFallback), fields...)
				return
			}
		}
		if !hasCyberMark {
			deferredCyber.clear()
		}
		if result != nil {
			h.gatewayService.SettleRouteGroupForwardResult(c.Request.Context(), c, apiKey, reqModel, result, service.GetOpsCyberPolicy(c) != nil)
			// 排除 spark 影子:其 codex_* 仅由 QueryUsage(/wham/usage bengalfox)更新(外审第7轮 P1)。
			if account.Type == service.AccountTypeOAuth && !account.IsShadow() {
				h.gatewayService.UpdateCodexUsageSnapshotFromHeaders(c.Request.Context(), account.ID, result.ResponseHeaders)
			}
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, forwardModel, requireCompact, result), openAIForwardSucceededForScheduling(result), result.FirstTokenMs)
			if result.EvictStickySession {
				if !selection.PreserveStickyBinding() {
					h.gatewayService.ClearStickySession(c.Request.Context(), apiKey.GroupID, sessionHash)
				}
			} else if openAIForwardSucceededForScheduling(result) {
				h.gatewayService.ObserveCodexQuotaOverdraftScheduleSuccess(c.Request.Context(), account, forwardModel)
				observeCapCtx := c.Request.Context()
				// A plain-text HTTP 200 on an initial/metadata client video_read turn
				// without any video_metadata_call/video_read_call does not prove native
				// client video_read support and must not clear a learned veto.
				if isClientVideoProtocolReq && !clientVideoBridgeActive && !result.ObservedVideoReadToolCall && !hasClientVideoReadOutput {
					observeCapCtx = service.WithoutOpenAISIWCCapabilityMask(observeCapCtx, service.OpenAISIWCCapabilityVideoReadClient)
				}
				h.gatewayService.ObserveOpenAISIWCCapabilitySuccess(observeCapCtx, account)
			}
		} else {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, forwardModel, requireCompact, result), openAIForwardSucceededForScheduling(result), nil)
		}

		// 使用量记录通过有界 worker 池提交，避免请求热路径创建无界 goroutine。
		retainedUsage.settle(openAISettleUsage(result, submitResponsesUsage))
		reqLog.Debug("openai.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func isOpenAILegacyCompactPath(c *gin.Context) bool {
	return service.IsOpenAIResponsesCompactPath(c)
}

func validFilteredAlternate(s *service.OpenAIGatewayService, account *service.Account, source string, excluded map[int64]struct{}) bool {
	if account == nil {
		return false
	}
	_, failed := excluded[account.ID]
	host := s.OpenAIRequestFilteredHost(account)
	return !failed && host != "" && host != source
}

// isBareOpenAIResponsesPath 仅匹配裸 /responses 端点（无 /compact 等子路径），
// body-signal 提升只允许发生在这里，避免误伤 /responses/{id}/... 形态的请求。
func isBareOpenAIResponsesPath(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	normalizedPath := strings.TrimRight(strings.TrimSpace(c.Request.URL.Path), "/")
	switch normalizedPath {
	case EndpointResponses, "/openai/v1/responses", "/responses", "/backend-api/codex/responses":
		return true
	default:
		return false
	}
}

func isOpenAIRemoteCompactionV2Request(c *gin.Context, body []byte) bool {
	stream, valid := parseOpenAICompatibleStream(c, body)
	return valid && stream && service.HasCompactionTriggerInInputCtx(c, body)
}

// normalizeOpenAIResponsesCompactRequest keeps Codex remote compaction v2 on
// its native streaming /responses wire and preserves the legacy body-signal
// promotion for non-streaming requests.
// 返回归一化后的 body；ok=false 表示错误响应已写出，调用方应直接 return。
func (h *OpenAIGatewayHandler) normalizeOpenAIResponsesCompactRequest(c *gin.Context, reqLog *zap.Logger, body []byte) ([]byte, bool) {
	isCompactRequest := isOpenAILegacyCompactPath(c)
	if !isCompactRequest && isBareOpenAIResponsesPath(c) && service.HasCompactionTriggerInInputCtx(c, body) {
		if normalized, changed, err := service.NormalizeCompactionTriggerInputOrderCtx(c, body); err != nil {
			reqLog.Warn("codex.remote_compact.trigger_order_normalization_failed", zap.Error(err))
		} else if changed {
			body = normalized
		}
		if isOpenAIRemoteCompactionV2Request(c, body) {
			return body, true
		}
		c.Request.URL.Path = strings.TrimRight(c.Request.URL.Path, "/") + "/compact"
		isCompactRequest = true
		clientStream := service.RequestBodyTop(c, body).Get("stream").Bool()
		if clientStream {
			service.MarkOpenAICompactClientStream(c)
		}
		reqLog.Info("codex.remote_compact.detected_body_signal", zap.Bool("client_stream", clientStream))
	}
	if !isCompactRequest {
		return body, true
	}
	if compactSeed := strings.TrimSpace(service.RequestBodyTop(c, body).Get("prompt_cache_key").String()); compactSeed != "" {
		c.Set(service.OpenAICompactSessionSeedKeyForTest(), compactSeed)
	}
	normalizedCompactBody, normalizedCompact, compactErr := service.NormalizeOpenAICompactRequestBodyForTest(body)
	if compactErr != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to normalize compact request body")
		return nil, false
	}
	if normalizedCompact {
		body = normalizedCompactBody
	}
	return body, true
}

func (h *OpenAIGatewayHandler) logOpenAIRemoteCompactOutcome(c *gin.Context, startedAt time.Time) {
	if !isOpenAILegacyCompactPath(c) {
		return
	}

	var (
		ctx    = context.Background()
		path   string
		status int
	)
	if c != nil {
		if c.Request != nil {
			ctx = c.Request.Context()
			if c.Request.URL != nil {
				path = strings.TrimSpace(c.Request.URL.Path)
			}
		}
		if c.Writer != nil {
			status = c.Writer.Status()
		}
	}

	outcome := "failed"
	if status >= 200 && status < 300 {
		outcome = "succeeded"
	}
	// compact 心跳提交后失败的 wire 状态码固化为 200，真实结局以流内错误
	// 标记为准（response.failed 降级路径会 MarkOpsStreamError）。
	if outcome == "succeeded" && c != nil {
		if _, hasStreamErr := service.GetOpsStreamError(c); hasStreamErr {
			outcome = "failed"
		}
	}
	latencyMs := time.Since(startedAt).Milliseconds()
	if latencyMs < 0 {
		latencyMs = 0
	}

	fields := []zap.Field{
		zap.String("component", "handler.openai_gateway.responses"),
		zap.Bool("remote_compact", true),
		zap.String("compact_outcome", outcome),
		zap.Int("status_code", status),
		zap.Int64("latency_ms", latencyMs),
		zap.String("path", path),
		zap.Bool("force_codex_cli", h != nil && h.cfg != nil && h.cfg.Gateway.ForceCodexCLI),
	}

	if c != nil {
		if userAgent := strings.TrimSpace(c.GetHeader("User-Agent")); userAgent != "" {
			fields = append(fields, zap.String("request_user_agent", userAgent))
		}
		if v, ok := c.Get(opsModelKey); ok {
			if model, ok := v.(string); ok && strings.TrimSpace(model) != "" {
				fields = append(fields, zap.String("request_model", strings.TrimSpace(model)))
			}
		}
		if v, ok := c.Get(opsAccountIDKey); ok {
			if accountID, ok := v.(int64); ok && accountID > 0 {
				fields = append(fields, zap.Int64("account_id", accountID))
			}
		}
		if c.Writer != nil {
			if upstreamRequestID := strings.TrimSpace(c.Writer.Header().Get("x-request-id")); upstreamRequestID != "" {
				fields = append(fields, zap.String("upstream_request_id", upstreamRequestID))
			} else if upstreamRequestID := strings.TrimSpace(c.Writer.Header().Get("X-Request-Id")); upstreamRequestID != "" {
				fields = append(fields, zap.String("upstream_request_id", upstreamRequestID))
			}
		}
	}

	log := logger.FromContext(ctx).With(fields...)
	if outcome == "succeeded" {
		log.Info("codex.remote_compact.succeeded")
		return
	}
	log.Warn("codex.remote_compact.failed")
}

// Messages handles Anthropic Messages API requests routed to OpenAI platform.
// POST /v1/messages (when group platform is OpenAI)
func (h *OpenAIGatewayHandler) Messages(c *gin.Context) {
	streamStarted := false
	defer h.recoverAnthropicMessagesPanic(c, &streamStarted)

	ingress, body, ok := h.prepareOpenAIIngress(c, openAIIngressOptions{
		component:        "handler.openai_gateway.messages",
		lenientJSON:      true,
		checkDeepSeekMax: true,
		writeErr:         h.anthropicErrorResponse,
		beforeDeps: func(c *gin.Context, apiKey *service.APIKey) bool {
			// 检查分组是否允许 /v1/messages 调度
			if !allowOpenAICompatibleMessagesDispatch(c, apiKey) {
				h.anthropicErrorResponse(c, http.StatusForbidden, "permission_error",
					"This group does not allow /v1/messages dispatch")
				return false
			}
			return true
		},
	})
	if !ok {
		return
	}
	requestStart := ingress.requestStart
	apiKey := ingress.apiKey
	subject := ingress.subject
	reqLog := ingress.reqLog

	reqModel, ok := validateOpenAIJSONModel(c, reqLog, body, true, false, h.anthropicErrorResponse)
	if !ok {
		return
	}
	// Claude Code 的 [1m] 是客户端上下文选择语法，不是真实模型名。这个入口不经过
	// ParseGatewayRequest（那条路已经剥过），所以必须在这里补一次，否则
	// gpt-6-astra[1M] 会以"模型不存在"被拒。原始写法要留给回显。
	clientModel := reqModel
	if normalized := service.NormalizeClaudeCodeLongContextModel(reqModel); normalized != reqModel {
		reqModel = normalized
		replaced, err := sjson.SetBytes(body, "model", reqModel)
		if err != nil {
			h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to normalize model")
			return
		}
		body = replaced
	}
	finishModelResponse := service.InstallRequestedModelResponse(c, "anthropic", clientRequestedModel(c, clientModel), func() bool {
		return service.ContextShouldReturnRequestedModel(c)
	})
	defer finishModelResponse()
	if service.IsChatUnsupportedMediaModel(reqModel) {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "This model is not supported on the Messages endpoint")
		return
	}
	// 与 Anthropic 入口同一口径：opus-5-5 的非法参数直接 400，且必须在默认值
	// 注入之前按客户端原始请求判定。
	if message, ok := ValidateStrictOpusMessagesRequest(reqModel, body); !ok {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", message)
		return
	}
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !openAICompatibleTextTargetAllowed(c, apiKey, reqModel) {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}
	if filtered, removed := stripDeepSeekUnsupportedImages(c, apiKey, reqModel, body, "messages"); removed > 0 {
		body = filtered
		reqLog.Info("openai_messages.deepseek_images_removed", zap.Int("image_parts", removed))
	}
	bindOpenAIReasoningEffortPolicyForMessagesRequest(c, apiKey, body)
	preferredMappedModel := resolveOpenAIMessagesDispatchMappedModel(c, apiKey, reqModel)
	if message, ok := ValidateStrictMessagesRequest(reqModel, preferredMappedModel, body, len(apiKey.CandidateGroupIDs()) <= 1 && service.ContextShouldStrictMessagesValidation(c)); !ok {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", message)
		return
	}
	reqStream := gjson.GetBytes(body, "stream").Bool()

	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolAnthropicMessages, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.anthropicSecurityAuditError(c, decision)
		return
	}

	// 解析渠道级模型映射
	channelMappingMsg := resolveChannelMappingPtr(c.Request.Context(), h.gatewayService, apiKey.GroupID, reqModel)
	mappedBodyForMessages := newOpenAIModelMappedBodyCache(body, h.gatewayService.ReplaceModelInBody)
	// Schedule by the channel-mapped model, matching Responses and Chat Completions.
	routingModel := service.NormalizeOpenAICompatRequestedModel(openAIChannelForwardModel(channelMappingMsg, reqModel))

	// 绑定错误透传服务，允许 service 层在非 failover 错误场景复用规则。
	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	requestPlatform := openAICompatibleRequestPlatform(c.Request.Context(), apiKey)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	routingStart := time.Now()

	userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai_messages.billing_eligibility_check_failed", zap.Error(err))
		if writeCodexSpendLimitError(c, err, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.anthropicStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	msgPricingGuard := h.gatewayService.CheckPreRequestPricingGuardWithDefaultModel(
		c.Request.Context(), apiKey, subscription, channelMappingMsg, nil, reqModel, preferredMappedModel, service.BillingRequestKindToken, "", "",
	)
	if msgPricingGuard.Reject {
		writeOpenAIAnthropicPricingUnavailableError(h, c, streamStarted)
		return
	}
	deferMsgPricingGuard := msgPricingGuard.DeferToPostSelection

	// 余额模式在途预留（与计费同口径估算；计费任务扣减余额缓存后才释放）。
	inflightDone, inflightErr := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(c, reqModel, body))
	if inflightErr != nil {
		if writeCodexSpendLimitError(c, inflightErr, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(inflightErr)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.anthropicStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightDone()

	sessionHash := h.gatewayService.GenerateSessionHash(c, body)
	promptCacheKey := h.gatewayService.ExtractSessionID(c, body)
	sessionHash, promptCacheKey = resolveOpenAIMessagesMetadataSession(c, sessionHash, promptCacheKey, reqModel, body)
	if h.rejectIfGrokModerationSessionBlocked(c, apiKey, body) {
		return
	}
	if h.rejectIfCyberSessionBlocked(c, apiKey, body, reqModel, cyberBlockFormatAnthropic) {
		return
	}

	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	profitVetoCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	budget := newFailoverBudgetForBodySize(len(body)) // 单请求重试硬上限：总尝试次数 + 总耗时（>=1 MiB 收敛尝试次数）
	var lastFailoverErr *service.UpstreamFailoverError
	oauth429FailoverState := service.OpenAIOAuth429FailoverState{FillScheduling: true}
	effectiveMappedModel := preferredMappedModel
	accountSlotBusySeen := false
	// 可重放尝试的已观测用量：重试成功则丢弃，穷尽/中止则补记（issue #456）。
	retainedUsage := &retainedOpenAIUsage{}

	// 分组利润控制：Messages 文本入口同样请求级装门并固定 pricingAt。
	msgPricingCtx := c.Request.Context()
	msgPricingCtx = h.gatewayService.WithCodexQuotaOverdraftScheduling(msgPricingCtx)
	msgPricingCtx, pricingAt := h.gatewayService.WithOpenAIRequestPricingContext(msgPricingCtx, apiKey.GroupID)
	c.Request = c.Request.WithContext(msgPricingCtx)
	balanceGuard, err := func() (*service.BalancePreauthorizationGuard, error) {
		preauthorizationBody := mappedBodyForMessages(channelMappingMsg.Mapped, channelMappingMsg.MappedModel)
		return preauthorizeTextGatewayRequest(
			msgPricingCtx, h.balancePreauthorizer, h.gatewayService,
			apiKey, subscription, preauthorizationBody,
			service.BalancePreauthorizationBillingModel(reqModel, channelMappingMsg),
			pricingAt, gjson.GetBytes(preauthorizationBody, "service_tier").String(),
		)
	}()
	if err != nil {
		if writeCodexSpendLimitError(c, err, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.anthropicStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	// Registered after the preauthorization refund defer so it runs first (LIFO):
	// billing hands the hold to the usage task before the refund can release it. It
	// also covers every exit path that does not settle inline.
	defer retainedUsage.settle(nil)
	if balanceGuard != nil {
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
	}
	// Anthropic-compatible streaming responses can also spend time waiting for
	// an upstream header while the fill scheduler retries accounts.  SSE
	// comments are protocol-safe here and keep a proxied edge connection alive;
	// non-streaming Messages requests remain untouched.
	stopStreamHeaderKeepalive := func() {}
	if reqStream {
		stopStreamHeaderKeepalive = service.StartStreamSSEKeepalive(
			c,
			service.ResolveStreamSSEKeepaliveOptions(h.cfg, service.StreamSSEKeepaliveProtocolAnthropic),
		)
	}
	defer stopStreamHeaderKeepalive()
	c.Request = c.Request.WithContext(service.WithOpenAIMultimodalCapabilitiesFromAnthropicBody(c.Request.Context(), body))

	var currentForwardBody []byte
	var precomputedMsgCyberPlan cyberSessionBlockWritePlan
	var precomputedMsgCyberLastUserTurn string
	var hasPrecomputedMsgCyber bool
	var precomputedMsgGrokKeys []string
	var hasPrecomputedMsgGrok bool
	var precomputedMsgPayloadHash string
	msgHookCtx, msgReleaseHook := service.WithRequestBodyReleaseHook(c.Request.Context(), c, func(acc *service.Account) {
		if len(body) > 0 && precomputedMsgPayloadHash == "" {
			precomputedMsgPayloadHash = service.HashUsageRequestPayload(body)
		}
		if h.gatewayService != nil && apiKey != nil {
			if enabled, _ := h.gatewayService.CyberSessionBlockRuntime(c.Request.Context()); enabled {
				precomputedMsgCyberPlan = buildCyberSessionBlockWritePlan(apiKey.ID, c, body)
				hasPrecomputedMsgCyber = true
			}
		}
		if h.contentModerationService != nil && apiKey != nil && h.contentModerationService.ShouldExtractCyberPolicyLastUserTurn(c.Request.Context(), apiKey.GroupID, reqModel) {
			precomputedMsgCyberLastUserTurn = service.ExtractCyberPolicyLastUserTurn(GetInboundEndpoint(c), body)
		}
		if acc != nil && strings.EqualFold(strings.TrimSpace(acc.Platform), service.PlatformGrok) && len(body) > 0 {
			precomputedMsgGrokKeys = service.PrecomputeGrokModerationTranscriptKeys(apiKey, body)
			hasPrecomputedMsgGrok = true
		}
		body = nil
		mappedBodyForMessages = nil
		currentForwardBody = nil
	})
	c.Request = c.Request.WithContext(msgHookCtx)
	defer msgReleaseHook.Clear(c)

	var deferredCyberMsg deferredCyberPolicyAttempt
	defer func() {
		retainedUsage.settle(nil)
		deferredCyberMsg.flush(c, retainedUsage.billed())
	}()

	for {
		if failoverClientGone(c) {
			return
		}
		currentRoutingModel := routingModel
		if effectiveMappedModel != "" {
			currentRoutingModel = effectiveMappedModel
		}
		reqLog.Debug("openai_messages.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
		selection, scheduleDecision, routedKey, err := h.gatewayService.SelectAccountWithSchedulerForCapabilityAlongKeyRoutes(
			service.WithOpenAIMessagesKeyRoute(c.Request.Context()),
			apiKey,
			"", // no previous_response_id
			sessionHash,
			reqModel,
			failedAccountIDs,
			service.OpenAIUpstreamTransportAny,
			service.OpenAIEndpointCapabilityChatCompletions,
			false,
			false,
			true,
			requestPlatform,
		)
		msgRouteGroupChanged := false
		if err == nil && routedKey != nil {
			changed := keyRouteGroupChanged(apiKey, routedKey)
			msgRouteGroupChanged = changed
			if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
				Previous: apiKey, Selected: routedKey, Subscription: &subscription,
				Mapping: &channelMappingMsg, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
			}); bindErr != nil {
				releaseRejectedKeyRouteSelection(selection)
				if writeCodexSpendLimitError(c, bindErr, streamStarted) {
					return
				}
				status, code, message, _ := billingErrorDetails(bindErr)
				h.anthropicStreamingAwareError(c, status, code, message, streamStarted)
				return
			}
			apiKey = routedKey
			if changed {
				effectiveMappedModel = resolveOpenAIMessagesDispatchMappedModel(c, apiKey, reqModel)
				c.Request = c.Request.WithContext(service.WithOpenAIReasoningEffortPolicy(c.Request.Context(), "", nil, ""))
				bindOpenAIReasoningEffortPolicyForMessagesRequest(c, apiKey, body)
			}
		}
		if err != nil {
			if failoverClientGone(c) {
				reqLog.Info("openai_messages.account_select_aborted_client_disconnected", zap.Error(err))
				return
			}
			reqLog.Warn("openai_messages.account_select_failed",
				zap.Error(openAICompatibleSelectionErrorForLog(err, requestPlatform)),
				zap.Int("excluded_account_count", len(failedAccountIDs)),
			)
			if len(failedAccountIDs) == 0 && lastFailoverErr == nil {
				if err != nil {
					cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, currentRoutingModel, reqModel)
					cls = classifySelectionFailureErrorFromGin(c, err, cls)
					if !cls.ModelNotFound {
						markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					}
					h.anthropicStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
					return
				}
			} else {
				if lastFailoverErr != nil {
					h.handleAnthropicFailoverExhausted(c, lastFailoverErr, streamStarted)
				} else if accountSlotBusySeen {
					h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
				} else {
					h.anthropicStreamingAwareError(c, http.StatusBadGateway, "api_error", "Upstream request failed", streamStarted)
				}
				return
			}
		}
		if selection == nil || selection.Account == nil {
			if lastFailoverErr != nil {
				h.handleAnthropicFailoverExhausted(c, lastFailoverErr, streamStarted)
				return
			}
			if accountSlotBusySeen {
				h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
				return
			}
			cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, currentRoutingModel, reqModel)
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			h.anthropicStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
			return
		}
		account := selection.Account
		if len(body) > 0 {
			resolvedModel := openAIChannelForwardModel(channelMappingMsg, reqModel)
			if strings.TrimSpace(effectiveMappedModel) != "" {
				resolvedModel = strings.TrimSpace(effectiveMappedModel)
			}
			if accountMapped := strings.TrimSpace(account.GetMappedModel(resolvedModel)); accountMapped != "" {
				resolvedModel = accountMapped
			}
			strictServingGroup := apiKey != nil && apiKey.Group != nil && apiKey.Group.StrictMessagesValidation
			if message, ok := ValidateStrictMessagesRequest(reqModel, resolvedModel, body, strictServingGroup); !ok {
				releaseRejectedKeyRouteSelection(selection)
				retainedUsage.settle(nil)
				h.anthropicStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", message, streamStarted)
				return
			}
		}
		if deferMsgPricingGuard || msgRouteGroupChanged {
			postGuard := h.gatewayService.CheckPreRequestPricingGuardWithDefaultModel(
				c.Request.Context(), apiKey, subscription, channelMappingMsg, account, reqModel, strings.TrimSpace(effectiveMappedModel), service.BillingRequestKindToken, "", "",
			)
			if postGuard.Reject {
				releaseRejectedKeyRouteSelection(selection)
				retainedUsage.settle(nil)
				writeOpenAIAnthropicPricingUnavailableError(h, c, streamStarted)
				return
			}
		}
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		reqLog.Debug("openai_messages.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))
		_ = scheduleDecision
		setOpsSelectedAccountModel(c, account)

		onAnthropicFailover := func(fe *service.UpstreamFailoverError) {
			h.handleAnthropicFailoverExhausted(c, fe, streamStarted)
		}
		accountReleaseFunc, slotResult := h.acquireResponsesAccountSlotWithFailover(c, apiKey.GroupID, sessionHash, selection, reqStream, &streamStarted, reqLog, lastFailoverErr, onAnthropicFailover)
		slotSessionHash := sessionHash
		if selection.PreserveStickyBinding() {
			slotSessionHash = ""
		}
		switch h.openAISlotLoopActionWithFailover(c, slotResult, account.ID, apiKey.GroupID, slotSessionHash, failedAccountIDs, &profitVetoCount, streamStarted, reqLog, &accountSlotBusySeen, lastFailoverErr, onAnthropicFailover) {
		case openAISlotLoopStop:
			return
		case openAISlotLoopRotate:
			continue
		}

		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		forwardStart := time.Now()

		defaultMappedModel := strings.TrimSpace(effectiveMappedModel)
		// 应用渠道模型映射到请求体
		currentForwardBody = mappedBodyForMessages(channelMappingMsg.Mapped, channelMappingMsg.MappedModel)
		// Exclude pre-header SSE comments from the semantic-output snapshot;
		// otherwise a stalled account that emitted only keepalives would block
		// the fill-scheduling retry path.
		writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
		forwardCtx := c.Request.Context()
		if !account.IsPoolMode() && !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
			forwardCtx = service.WithPreOutputFailoverDisabled(forwardCtx)
		}
		service.ClearOpsUpstreamStatusCode(c)
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			return h.gatewayService.ForwardAsAnthropic(forwardCtx, c, account, currentForwardBody, promptCacheKey, defaultMappedModel)
		}()
		hasMsgCyberMark := service.GetOpsCyberPolicy(c) != nil
		var cyberBlockBodyMsg []byte
		msgCyberPayloadHash := precomputedMsgPayloadHash
		if hasMsgCyberMark {
			cyberBlockBodyMsg = body
			if msgCyberPayloadHash == "" && len(body) > 0 {
				msgCyberPayloadHash = service.HashUsageRequestPayload(body)
				precomputedMsgPayloadHash = msgCyberPayloadHash
			}
			attemptAPIKey := apiKey
			attemptAccount := account
			attemptSub := subscription
			attemptErr := err
			attemptBlockBody := cyberBlockBodyMsg
			attemptPayloadHash := msgCyberPayloadHash
			attemptChannelFields := clientRequestedUsageFields(c, channelMappingMsg, reqModel, "").Detached()
			deferredCyberMsg.capture(c, func(hasSettledUsage bool) {
				h.recordCyberPolicyIfMarkedWithPrecomputed(c, attemptAPIKey, attemptAccount, attemptSub, reqModel, shouldRecordStandaloneCyberUsage(attemptErr, hasSettledUsage), attemptBlockBody, precomputedMsgCyberPlan, hasPrecomputedMsgCyber, body, precomputedMsgCyberLastUserTurn, attemptChannelFields, attemptPayloadHash)
			})
		} else if service.GetOpsOpenAISafety(c) != nil {
			if isUpstreamFailoverError(err) {
				service.ClearOpsOpenAISafety(c)
			} else {
				h.recordOpenAISafetyIfMarked(c, apiKey, account, reqModel, body, precomputedMsgCyberLastUserTurn)
			}
		}
		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if err == nil && result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		// Forward 与错误一起返回的部分结果：流中断/客户端断开排水前上游已计量的
		// usage 照常入账，避免上游已产生消耗的请求完全漏记（#5148，对齐 anthropic
		// 网关同名修复）。无终止帧结束的可重放尝试同样带回估算 result（#456），由
		// retainedUsage 保证重试成功时丢弃、穷尽时补记，同一逻辑请求只计一次。
		submitMessagesUsage := func(res *service.OpenAIForwardResult) {
			if res == nil {
				return
			}
			stampOpenAIRequestedReasoningEffort(res, c)
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			requestPayloadHash := precomputedMsgPayloadHash
			if requestPayloadHash == "" && len(body) > 0 {
				requestPayloadHash = service.HashUsageRequestPayload(body)
				precomputedMsgPayloadHash = requestPayloadHash
			}
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, res)
			quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
			// Same group object the request context forces tiers from, captured before the async billing task runs.
			tierPolicy := service.OpenAITierBillingPolicyFromRequest(c.Request.Context(), apiKey)
			sessionID := service.ExtractClientSessionID(c)
			cyberBlocked := service.GetOpsCyberPolicy(c) != nil
			// worker 在请求结束后才跑：闭包里不能再带着 gin.Context（它连着整份请求体）。
			channelUsageFields := clientRequestedUsageFields(c, channelMappingMsg, reqModel, res.UpstreamModel).Detached()
			h.submitOpenAIUsageRecordTask(c.Request.Context(), res, func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
					Result:             res,
					APIKey:             apiKey,
					User:               apiKey.User,
					Account:            account,
					Subscription:       subscription,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					RequestPayloadHash: requestPayloadHash,
					APIKeyService:      h.apiKeyService,
					QuotaPlatform:      quotaPlatform,
					TierPolicy:         tierPolicy,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
					PricingAt:          pricingAt,
					CyberBlocked:       cyberBlocked,
				}); err != nil {
					logger.L().With(
						zap.String("component", "handler.openai_gateway.messages"),
						zap.Int64("user_id", subject.UserID),
						zap.Int64("api_key_id", apiKey.ID),
						zap.Any("group_id", apiKey.GroupID),
						zap.String("model", reqModel),
						zap.Int64("account_id", account.ID),
					).Error("openai_messages.record_usage_failed", zap.Error(err))
				}
			})
		}
		if err != nil {
			if service.IsBalanceHoldTopUpError(err) {
				if !service.IsResponseCommitted(c) && !openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err) && !failoverClientGone(c) {
					if !writeCodexSpendLimitError(c, err, streamStarted || c.Writer.Written()) {
						status, code, message, retryAfter := billingErrorDetails(err)
						if retryAfter > 0 {
							c.Header("Retry-After", strconv.Itoa(retryAfter))
						}
						h.anthropicStreamingAwareError(c, status, code, message, streamStarted || c.Writer.Written())
					}
				}
				reqLog.Warn("openai_messages.balance_hold_topup_aborted",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
				return
			}
			if h.handleGrokModerationRefusalWithPrecomputedKeys(c, apiKey, account, body, precomputedMsgGrokKeys, hasPrecomputedMsgGrok, reqModel, reqStream, result, err, submitMessagesUsage) {
				retainedUsage.discard()
				return
			}
			h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), c, apiKey.GroupID, sessionHash, account, err)
			if result != nil && result.ImageCount > 0 {
				reqLog.Warn("openai_messages.forward_partial_error_with_image_result",
					zap.Int64("account_id", account.ID),
					zap.Int("image_count", result.ImageCount),
					zap.Error(err),
				)
			} else {
				var failoverErr *service.UpstreamFailoverError
				if errors.As(err, &failoverErr) {
					if failoverClientGone(c) {
						retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
						reqLog.Info("openai_messages.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward ||
						service.IsOpenAIStreamSSEKeepaliveArmed(c) {
						h.gatewayService.ObserveOpenAIAccountHealthFailure(c.Request.Context(), account, err)
						retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
						h.handleAnthropicFailoverExhausted(c, failoverErr, true)
						return
					}
					shouldRetryNext := failoverErr.ShouldRetryNextAccount()
					if shouldRetryNext {
						if reason := budget.spend(time.Now()); reason != "" {
							logFailoverBudgetExhausted(reqLog, reason, account.ID, failoverErr.StatusCode, &budget)
							recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
							markFailoverBudgetExhausted(lastFailoverErr)
							if failoverErr.ShouldReportAccountScheduleFailure() {
								h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, currentRoutingModel, false, nil), false, nil, err)
							}
							retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
							h.handleAnthropicFailoverExhausted(c, lastFailoverErr, streamStarted)
							return
						}
					}
					// 池模式：同账号重试
					if shouldRetryNext && failoverErr.RetryableOnSameAccount {
						retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
						if !service.PreferAlternativeUpstream(c.Request.Context()) && sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) && !h.gatewayService.AccountCircuitOpen(account.ID) {
							recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
							sameAccountRetryCount[account.ID]++
							retryDelay := sameAccountRetryWait(failoverErr, sameAccountRetryCount[account.ID])
							retryFields := appendUpstreamRetryAfterField([]zap.Field{
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
								zap.Duration("retry_delay", retryDelay),
							}, failoverErr)
							reqLog.Warn("openai_messages.pool_mode_same_account_retry", retryFields...)
							retainedUsage.retain(openAISettleUsage(result, submitMessagesUsage))
							clearCyberPolicyAttemptState(c, false)
							select {
							case <-c.Request.Context().Done():
								retainedUsage.settle(nil)
								return
							case <-time.After(retryDelay):
							}
							continue
						}
					}
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, currentRoutingModel, false, nil), false, nil, err)
					}
					if !shouldRetryNext {
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
						h.handleAnthropicFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}

					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
						retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
						h.handleAnthropicFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					switchCount++
					if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr, switchCount, &oauth429FailoverState) {
						retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
						h.handleAnthropicFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					switchFields := appendUpstreamRetryAfterField([]zap.Field{
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					}, failoverErr)
					reqLog.Warn("openai_messages.upstream_failover_switching", switchFields...)
					retainedUsage.retain(openAISettleUsage(result, submitMessagesUsage))
					clearCyberPolicyAttemptState(c, false)
					continue
				}
				if service.IsClientStreamDisconnectError(err) || (result != nil && result.ClientDisconnect) {
					reqLog.Info("openai_messages.client_disconnected",
						zap.Int64("account_id", account.ID),
						zap.Error(err),
					)
					// 断开排水期间上游已计量的 usage 必须入账（此前直接 return 丢弃，
					// payg 上游照常计费而平台漏记）。
					retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
					failoverClientGone(c)
					return
				}
				if failoverClientGone(c) {
					reqLog.Info("openai_messages.client_disconnected",
						zap.Int64("account_id", account.ID),
						zap.Error(err),
					)
					retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
					return
				}
				if openAIForwardFailureCountsAsAccountFailure(c, err) {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, currentRoutingModel, false, result), false, nil, err)
				}
				wroteFallback := h.ensureAnthropicErrorResponse(c, streamStarted)
				reqLog.Warn("openai_messages.forward_failed",
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Error(err),
				)
				retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
				return
			}
		}
		if !hasMsgCyberMark {
			deferredCyberMsg.clear()
		}
		if result != nil {
			h.gatewayService.SettleRouteGroupForwardResult(c.Request.Context(), c, apiKey, reqModel, result, service.GetOpsCyberPolicy(c) != nil)
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, currentRoutingModel, false, result), true, result.FirstTokenMs)
			h.gatewayService.ObserveCodexQuotaOverdraftScheduleSuccess(c.Request.Context(), account, currentRoutingModel)
			h.gatewayService.ObserveOpenAISIWCCapabilitySuccess(c.Request.Context(), account)
		} else {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, currentRoutingModel, false, result), true, nil)
		}

		retainedUsage.settle(openAISettleUsage(result, submitMessagesUsage))
		reqLog.Debug("openai_messages.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func resolveOpenAIMessagesMetadataSession(c *gin.Context, sessionHash, promptCacheKey, reqModel string, body []byte) (string, string) {
	// Anthropic metadata.user_id 只作为账号粘性信号。上游 GPT/Codex 缓存键
	// 交给 ForwardAsAnthropic 从 cache_control 或完整消息 digest 派生，避免
	// 固定 metadata key 压住后续 turn 的缓存滚动。
	//
	// Claude Code 的 X-Claude-Code-Session-Id 是比 body content fallback 更稳定的
	// 会话边界，但它只用于本地账号粘性；不要把它提升为 prompt_cache_key 或上游
	// session_id，否则会改变现有 Messages→Codex 缓存滚动语义。
	if promptCacheKey == "" {
		if claudeSessionID := service.ClaudeCodeSessionIDFromHeader(c); claudeSessionID != "" {
			return service.DeriveSessionHashFromSeed(claudeSessionID), promptCacheKey
		}
		// 结构化的 Anthropic metadata.user_id（含 JSON session_id 或旧版 user_*_session_*）
		// 优先级高于内容回退哈希，避免多轮对话改工具/裁剪历史时在多账号池里粘性漂移；
		// 非结构化 opaque user_id 仍回落到既有内容哈希保持兼容。
		if userID := strings.TrimSpace(gjson.GetBytes(body, "metadata.user_id").String()); userID != "" {
			if parsedUID := service.ParseMetadataUserID(userID); parsedUID != nil && parsedUID.SessionID != "" {
				return service.DeriveSessionHashFromSeed(reqModel + "-" + parsedUID.SessionID), promptCacheKey
			}
		}
	}
	if sessionHash != "" {
		return sessionHash, promptCacheKey
	}
	if userID := strings.TrimSpace(gjson.GetBytes(body, "metadata.user_id").String()); userID != "" {
		seed := reqModel + "-" + userID
		sessionHash = service.DeriveSessionHashFromSeed(seed)
	}
	return sessionHash, promptCacheKey
}

// anthropicErrorResponse writes an error in Anthropic Messages API format.
func (h *OpenAIGatewayHandler) anthropicErrorResponse(c *gin.Context, status int, errType, message string) {
	h.writeAnthropicStreamingAwareErrorWithCode(c, status, errType, "", message, false)
}

// anthropicStreamingAwareError handles errors that may occur during streaming,
// using Anthropic SSE error format.
func (h *OpenAIGatewayHandler) anthropicStreamingAwareError(c *gin.Context, status int, errType, message string, streamStarted bool) {
	h.anthropicStreamingAwareErrorWithCode(c, status, errType, "", message, streamStarted)
}

func (h *OpenAIGatewayHandler) anthropicStreamingAwareErrorWithCode(c *gin.Context, status int, errType, code, message string, streamStarted bool) {
	// A pre-header SSE heartbeat may already have committed a 200 response.
	// Stop it before taking over the writer and switch to Anthropic's in-stream
	// error envelope instead of appending JSON to the comment stream.
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		streamStarted = true
	}
	if streamStarted {
		service.MarkOpsStreamErrorValue(c, service.OpsStreamError{
			ErrType: errType, Code: code, Message: message, IntendedStatus: status,
		})
	}
	h.writeAnthropicStreamingAwareErrorWithCode(c, status, errType, code, message, streamStarted)
}

func (h *OpenAIGatewayHandler) writeAnthropicStreamingAwareErrorWithCode(c *gin.Context, status int, errType, code, message string, streamStarted bool) {
	detail := gin.H{
		"type":    errType,
		"message": service.ClientUpstreamErrorMessageForContext(c, message),
	}
	if code != "" {
		detail["code"] = code
	}
	payload := gin.H{
		"type":  "error",
		"error": detail,
	}
	if !streamStarted {
		setGatewayRetryAfter(c, status, errType, code, message)
		c.JSON(status, payload)
		return
	}
	data, _ := json.Marshal(payload)
	if _, err := fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", data); err != nil {
		_ = c.Error(err)
	}
	c.Writer.Flush()
}

// handleAnthropicFailoverExhausted maps upstream failover errors to Anthropic format.
func (h *OpenAIGatewayHandler) handleAnthropicFailoverExhausted(c *gin.Context, failoverErr *service.UpstreamFailoverError, streamStarted bool) {
	defer applyFailoverErrorRedaction(c, failoverErr)()
	markUpstreamPassthroughError(c, failoverErr) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）
	if failoverErr != nil && failoverErr.IsUpstreamWaitLimit() && service.IsResponseCommitted(c) {
		return
	}

	if failoverErr != nil {
		defer service.GuardUpstreamFinancialError(c, failoverErr.StatusCode, failoverErr.ResponseBody)()
	}
	if failoverErr != nil {
		copyFailoverRetryAfter(c, failoverErr.ResponseHeaders)
	}
	if failoverErr != nil && failoverErr.Reason == service.OpenAIResponsesToolsUnsupportedReason {
		// The request/account capability mismatch was detected locally before any
		// upstream call, so it must not be recorded as an upstream HTTP failure.
		status := failoverErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusBadRequest
		}
		message := strings.TrimSpace(failoverErr.ClientMessage)
		if message == "" {
			message = "This model requires the Responses API for tool calls; this account only supports Chat Completions"
		}
		h.anthropicStreamingAwareError(c, status, "invalid_request_error", message, streamStarted)
		return
	}
	if failoverErr != nil && failoverErr.Reason == service.OpenAICodexUpstreamRouteUnavailableReason {
		upstreamMsg := service.SanitizeUpstreamErrorMessage(service.ExtractOpenAISIWCUpstreamErrorMessage(failoverErr.ResponseBody))
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, upstreamMsg, "")
		clientMsg := strings.TrimSpace(failoverErr.ClientMessage)
		if clientMsg == "" {
			clientMsg = "Upstream service temporarily unavailable"
		}
		h.anthropicStreamingAwareError(c, http.StatusBadGateway, "api_error", clientMsg, streamStarted)
		return
	}
	if failoverErr != nil && failoverErr.Reason == service.OpenAISubscriptionSharingUnsupportedCapabilityReason {
		message := strings.TrimSpace(failoverErr.ClientMessage)
		if message == "" {
			message = service.SanitizeUpstreamErrorMessage(service.ExtractOpenAISIWCUpstreamErrorMessage(failoverErr.ResponseBody))
		}
		if message == "" {
			message = "Request capability is not supported by upstream account"
		}
		status := failoverErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusBadRequest
		}
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, message, "")
		h.anthropicStreamingAwareError(c, status, "invalid_request_error", message, streamStarted)
		return
	}
	if failoverErr != nil && failoverErr.Reason == service.OpenAISIWCSearchIncompleteReason {
		message := strings.TrimSpace(failoverErr.ClientMessage)
		if message == "" {
			message = service.SanitizeUpstreamErrorMessage(service.ExtractOpenAISIWCUpstreamErrorMessage(failoverErr.ResponseBody))
		}
		if message == "" {
			message = "Upstream search request did not complete"
		}
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, message, "")
		h.anthropicStreamingAwareError(c, http.StatusFailedDependency, "api_error", message, streamStarted)
		return
	}
	if failoverErr == nil {
		h.anthropicStreamingAwareError(c, http.StatusBadGateway, "api_error", "Upstream request failed", streamStarted)
		return
	}
	if service.IsUpstreamCapacityCoolingBody(failoverErr.ResponseBody) {
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, service.ExtractUpstreamErrorMessage(failoverErr.ResponseBody), "")
		c.Header("Retry-After", "30")
		if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
			status, errType, message := capacityShedClientResponse(c, failoverErr, "api_error")
			h.anthropicStreamingAwareError(c, status, errType, message, streamStarted)
			return
		}
		status, errType, message := wrapUpstreamClientError(c, failoverErr.StatusCode, failoverErr.ResponseBody)
		status, errType, message = exhaustedFailoverResponse(status, errType, message)
		h.anthropicStreamingAwareError(c, status, errType, message, streamStarted)
		return
	}
	if failoverErr.IsCredentialFailure() {
		status, message := credentialFailoverClientResponse(failoverErr)
		h.anthropicStreamingAwareError(c, status, "api_error", message, streamStarted)
		return
	}
	if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
		status, errType, message := capacityShedClientResponse(c, failoverErr, "api_error")
		h.anthropicStreamingAwareError(c, status, errType, message, streamStarted)
		return
	}
	service.SetOpsUpstreamError(c, failoverErr.StatusCode, service.ExtractUpstreamErrorMessage(failoverErr.ResponseBody), "")
	status, errType, errMsg := wrapUpstreamClientError(c, failoverErr.StatusCode, failoverErr.ResponseBody)
	status, errType, errMsg = exhaustedFailoverResponse(status, errType, errMsg)
	h.anthropicStreamingAwareError(c, status, errType, errMsg, streamStarted)
}

// ensureAnthropicErrorResponse writes a fallback Anthropic error if no response was written.
func (h *OpenAIGatewayHandler) ensureAnthropicErrorResponse(c *gin.Context, streamStarted bool) bool {
	if c == nil || c.Writer == nil || c.Writer.Written() {
		return false
	}
	h.anthropicStreamingAwareError(c, http.StatusBadGateway, "api_error", "Upstream request failed", streamStarted)
	return true
}

const (
	// functionCallOutputMissingCallIDMessage：HTTP 上无法关联到工具调用的
	// function_call_output。Codex 的已知上下文注入已在
	// normalizeCodexUntrustedContext 里还原成 user 文本，走到这里的是未知条目。
	functionCallOutputMissingCallIDMessage = "function_call_output requires call_id on HTTP requests; unpaired tool outputs are only accepted on Responses WebSocket v2. If this comes from Codex Desktop context, update the client or set [features] untrusted_as_tool_output = false, then retry."
	// functionCallOutputMissingItemReferenceMessage：有 call_id，但没有配套的
	// function_call 上下文或覆盖全部 call_id 的 item_reference。
	functionCallOutputMissingItemReferenceMessage = "function_call_output requires item_reference ids matching each call_id on HTTP requests; otherwise include the matching function_call items or a previous_response_id. Unpaired tool outputs are only accepted on Responses WebSocket v2."
	// previousResponseIDRequiresAPIKeyMessage：HTTP 续传只支持 OpenAI API-key
	// 账号；OAuth/SetupToken 上游无法按 response.id 映射。
	previousResponseIDRequiresAPIKeyMessage = "previous_response_id requires an OpenAI API-key account on HTTP requests; use an API-key account, a Responses WebSocket v2 connection, or resend the full input without previous_response_id"
)

func (h *OpenAIGatewayHandler) validateFunctionCallOutputRequest(c *gin.Context, body []byte, reqLog *zap.Logger) bool {
	hasExactFunctionCallOutput, validation := service.ValidateFunctionCallOutputRequestCtx(c, body)
	if !hasExactFunctionCallOutput || !validation.HasFunctionCallOutput {
		return true
	}

	previousResponseID := strings.TrimSpace(service.RequestBodyTop(c, body).Get("previous_response_id").String())
	if previousResponseID != "" {
		// HTTP 续传对 OpenAI API-key 账号是支持的：保留 previous_response_id，
		// 由上游按 response.id 解析历史。OAuth/SetupToken 账号由选号阶段跳过并
		// 返回明确的 400，不会静默删除续传字段。缺 call_id 的条目原样透传，
		// 但记录告警，避免“静默丢弃/静默接受”。
		if validation.HasFunctionCallOutputMissingCallID {
			reqLog.Warn("openai.request_validation_passthrough",
				zap.String("reason", "function_call_output_missing_call_id_with_previous_response_id"),
			)
		}
		return true
	}
	if validation.HasToolCallContext {
		// 完整历史回放：带 call_id 的工具调用上下文已在 input 内，缺 call_id 的
		// 未识别引导条目继续原样透传，由上游决定是否接受。
		if validation.HasFunctionCallOutputMissingCallID {
			reqLog.Warn("openai.request_validation_passthrough",
				zap.String("reason", "function_call_output_missing_call_id_with_tool_call_context"),
			)
		}
		return true
	}

	if validation.HasFunctionCallOutputMissingCallID {
		reqLog.Warn("openai.request_validation_failed",
			zap.String("reason", "function_call_output_missing_call_id"),
		)
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", functionCallOutputMissingCallIDMessage)
		return false
	}
	if validation.HasItemReferenceForAllCallIDs {
		return true
	}

	reqLog.Warn("openai.request_validation_failed",
		zap.String("reason", "function_call_output_missing_item_reference"),
	)
	h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", functionCallOutputMissingItemReferenceMessage)
	return false
}

func (h *OpenAIGatewayHandler) acquireResponsesUserSlot(
	c *gin.Context,
	userID int64,
	userConcurrency int,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
) (func(), bool) {
	userReleaseFunc, err := h.concurrencyHelper.AcquireUserSlotWithWaitForBilling(c, userID, userConcurrency, reqStream, streamStarted)
	if err != nil {
		reqLog.Warn("openai.user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", *streamStarted)
		return nil, false
	}
	return userReleaseFunc, true
}

func wrapDeferredWSUserRelease(c *gin.Context, release func()) func() {
	if release == nil {
		return nil
	}
	onceRelease := sync.OnceFunc(release)
	if c == nil || c.Request == nil {
		return onceRelease
	}
	leasedCtx, leasedRelease := attachDeferredUserSlotRelease(c.Request.Context(), onceRelease)
	c.Request = c.Request.WithContext(leasedCtx)
	return leasedRelease
}

func setWSRequestContextPreservingSlotLease(c *gin.Context, next context.Context) {
	if c == nil || c.Request == nil {
		return
	}
	c.Request = c.Request.WithContext(preserveDeferredUserSlotRelease(next, c.Request.Context()))
}

// openAISlotAcquireResult 是账号槽位获取的四态结果。
type openAISlotAcquireResult int

const (
	openAISlotAcquireOK openAISlotAcquireResult = iota
	// openAISlotAcquireFailed：错误响应已写出，调用方直接 return。
	openAISlotAcquireFailed
	// openAISlotAcquireProfitVetoed：槽位获取成功后利润终检否决。槽位已释放、
	// 未写任何响应；调用方应经 recordOpenAIProfitVeto 把该账号加入本请求排除集
	// 后重新选号，全池耗尽由下一轮选号返回标准 no available accounts。
	openAISlotAcquireProfitVetoed
	// openAISlotAcquireBusy：本账号本地并发已满，未写下游响应。调用方必须排除
	// 该账号继续选号；全组都忙才把 gateway_concurrency_limit 返回给客户端。
	openAISlotAcquireBusy
)

type openAISlotLoopAction int

const (
	openAISlotLoopProceed openAISlotLoopAction = iota
	openAISlotLoopRotate
	openAISlotLoopStop
)

// openAIWSTurnPricing 持有 WebSocket 连接内「当前 turn」的计费定价时刻。
// 由 BeforeTurn 在每个 turn 开始时冻结，AfterTurn 的用量提交读取它；turn 在
// 连接内串行推进，互斥锁只为跨用量提交 goroutine 的读取安全。
//
// 零值语义（重要）：首轮准入由握手路径完成，不调用 BeforeTurn，因此首轮保持
// 零值并回退到 TurnStarted 记录的首轮开始时刻。后续 turn 在 response.create
// 写入上游前调用 BeforeTurn，按当时的利润门复核并冻结定价。绝不能用建连时刻
// 初始化，否则会把长连接的所有 turn 钉死在建连时的峰谷因子。
type openAIWSTurnPricing struct {
	mu sync.Mutex
	at time.Time
}

func (p *openAIWSTurnPricing) freeze(at time.Time) {
	p.mu.Lock()
	p.at = at
	p.mu.Unlock()
}

func (p *openAIWSTurnPricing) currentOr(fallback time.Time) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.at.IsZero() {
		return p.at
	}
	return fallback
}

// openAIWSAPIKeyLookup 抽象 WS 后续 turn 的实时 API Key 校验查询，方便单元测试注入桩实现。
type openAIWSAPIKeyLookup interface {
	GetByKey(ctx context.Context, key string) (*service.APIKey, error)
}

type openAIWSGroupLookup interface {
	GetGroupByIDLite(ctx context.Context, id int64) (*service.Group, error)
}

var (
	errOpenAIWSAPIKeyDisabled         = errors.New("api key is no longer active")
	errOpenAIWSUserDisabled           = errors.New("user is no longer active")
	errOpenAIWSGroupDisabled          = errors.New("group is no longer active")
	errOpenAIWSGroupUnauthorized      = errors.New("group is no longer authorized")
	errOpenAIWSTeamDisabled           = errors.New("team is no longer active")
	errOpenAIWSTeamMemberInactive     = errors.New("team member is no longer active")
	errOpenAIWSTeamMemberQuotaExhaust = errors.New("team member quota exhausted")
	errOpenAIWSTeamBudgetExhausted    = errors.New("team budget limit exceeded")
	errOpenAIWSTeamSubsiteMismatch    = errors.New("team site mismatch")
)

func openAIWSInt64PtrEqual(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func openAIWSLookupCanQuery(lookup openAIWSAPIKeyLookup) bool {
	if lookup == nil {
		return false
	}
	if svc, ok := lookup.(*service.APIKeyService); ok {
		return svc.HasAuthLookup()
	}
	return true
}

func openAIWSAPIKeyCloseStatusAndReason(err error) (coderws.StatusCode, string) {
	switch {
	case errors.Is(err, service.ErrAPIKeyExpired):
		return coderws.StatusPolicyViolation, "api key expired"
	case errors.Is(err, service.ErrAPIKeyQuotaExhausted):
		return coderws.StatusPolicyViolation, "api key quota exhausted"
	case errors.Is(err, errOpenAIWSUserDisabled):
		return coderws.StatusPolicyViolation, "user is no longer active"
	case errors.Is(err, errOpenAIWSGroupDisabled):
		return coderws.StatusPolicyViolation, "group is no longer active"
	case errors.Is(err, errOpenAIWSGroupUnauthorized):
		return coderws.StatusPolicyViolation, "group is no longer authorized"
	case errors.Is(err, errOpenAIWSTeamDisabled):
		return coderws.StatusPolicyViolation, "team is no longer active"
	case errors.Is(err, errOpenAIWSTeamMemberInactive):
		return coderws.StatusPolicyViolation, "team member is no longer active"
	case errors.Is(err, errOpenAIWSTeamMemberQuotaExhaust):
		return coderws.StatusPolicyViolation, "team member quota exhausted"
	case errors.Is(err, errOpenAIWSTeamBudgetExhausted):
		return coderws.StatusPolicyViolation, "team budget limit exceeded"
	case errors.Is(err, errOpenAIWSTeamSubsiteMismatch):
		return coderws.StatusPolicyViolation, "team site mismatch"
	case errors.Is(err, errOpenAIWSAPIKeyDisabled):
		return coderws.StatusPolicyViolation, "api key disabled"
	case errors.Is(err, service.ErrAPIKeyNotFound):
		return coderws.StatusPolicyViolation, "api key is no longer valid"
	case errors.Is(err, service.ErrBalanceDisabled):
		return coderws.StatusPolicyViolation, "balance is disabled"
	default:
		// Transient DB / cache / overload lookup failures close with 1013 so
		// SDKs reconnect and retry instead of treating it as permanent auth failure.
		return coderws.StatusTryAgainLater, "temporary api key verification failure, please reconnect"
	}
}

func validateOpenAIWSTurnAPIKey(key *service.APIKey, requireExplicitActive bool) error {
	if key == nil {
		return service.ErrAPIKeyNotFound
	}
	if requireExplicitActive {
		if !key.IsActive() {
			switch key.Status {
			case service.StatusAPIKeyExpired:
				return service.ErrAPIKeyExpired
			case service.StatusAPIKeyQuotaExhausted:
				return service.ErrAPIKeyQuotaExhausted
			default:
				return errOpenAIWSAPIKeyDisabled
			}
		}
	} else if key.Status != "" && !key.IsActive() {
		switch key.Status {
		case service.StatusAPIKeyExpired:
			return service.ErrAPIKeyExpired
		case service.StatusAPIKeyQuotaExhausted:
			return service.ErrAPIKeyQuotaExhausted
		default:
			return errOpenAIWSAPIKeyDisabled
		}
	}
	if key.IsExpired() {
		return service.ErrAPIKeyExpired
	}
	if key.IsQuotaExhausted() {
		return service.ErrAPIKeyQuotaExhausted
	}
	if key.User == nil {
		if requireExplicitActive {
			return errOpenAIWSUserDisabled
		}
	} else if requireExplicitActive {
		if !key.User.IsActive() {
			return errOpenAIWSUserDisabled
		}
	} else if key.User.Status != "" && !key.User.IsActive() {
		return errOpenAIWSUserDisabled
	}
	if key.User != nil && key.User.BalanceDisabled && (key.TeamID == nil || *key.TeamID <= 0) && (key.Group == nil || !key.Group.IsSubscriptionType()) {
		return service.ErrBalanceDisabled
	}

	if key.TeamID != nil && *key.TeamID > 0 {
		if key.Team != nil && key.Team.ID > 0 && key.Team.ID != *key.TeamID {
			return errOpenAIWSTeamDisabled
		}
		if requireExplicitActive {
			if key.Team == nil || !key.Team.IsActive() {
				return errOpenAIWSTeamDisabled
			}
			if key.TeamMember == nil || !key.TeamMember.IsActive() {
				return errOpenAIWSTeamMemberInactive
			}
		} else {
			if key.Team != nil && key.Team.Status != "" && !key.Team.IsActive() {
				return errOpenAIWSTeamDisabled
			}
			if key.TeamMember != nil && key.TeamMember.Status != "" && !key.TeamMember.IsActive() {
				return errOpenAIWSTeamMemberInactive
			}
		}
		if key.Team != nil && key.User != nil && !openAIWSInt64PtrEqual(key.Team.SubsiteID, key.User.SubsiteID) {
			return errOpenAIWSTeamSubsiteMismatch
		}
		if key.TeamMember != nil && key.TeamMember.IsQuotaExhausted() {
			return errOpenAIWSTeamMemberQuotaExhaust
		}
		if key.Team != nil && key.Team.IsBudgetExhausted() {
			return errOpenAIWSTeamBudgetExhausted
		}
		if key.Group != nil && (key.Group.IsSubscriptionType() || key.Group.IsSelfOperated()) {
			return errOpenAIWSGroupUnauthorized
		}
	}
	if key.Group != nil && key.Group.IsSubsiteOnly() && key.EffectiveSubsiteID() == nil {
		return errOpenAIWSGroupDisabled
	}
	return nil
}

func openAIWSAPIKeyAuthorizesGroup(key *service.APIKey, groupID int64) bool {
	if key == nil || groupID <= 0 {
		return false
	}
	// CandidateGroupIDs() already treats non-empty RouteGroupIDs as authoritative
	// and falls back to GroupID when RouteGroupIDs is empty.
	for _, id := range key.CandidateGroupIDs() {
		if id == groupID {
			return true
		}
	}
	return false
}

// 长连接只在建连时认证了一次 API Key。后续 turn 必须按实时状态复核 Key/User 有效性、
// 到期时间与配额上限（查询失败或异常一律 fail-closed），同时刷新配额/限流/分组定价快照。
type openAIWSTurnBillingAPIKeys struct {
	mu   sync.Mutex
	keys map[int]*service.APIKey
}

func (k *openAIWSTurnBillingAPIKeys) begin(ctx context.Context, lookup openAIWSAPIKeyLookup, turn int, conn *service.APIKey) (context.Context, *service.APIKey, error) {
	turnKey := conn
	if turn > 1 {
		refreshed, err := refreshOpenAIWSTurnBillingAPIKey(ctx, lookup, conn)
		if err != nil {
			return ctx, nil, err
		}
		turnKey = refreshed
	}
	k.set(turn, turnKey)
	return withOpenAIWSTurnBillingGroup(ctx, turnKey), turnKey, nil
}

func resolveOpenAIWSTurnSelfOperatedContext(ctx, turnBillingCtx context.Context, turnKey *service.APIKey) (context.Context, context.Context, error) {
	return resolveOpenAIWSTurnSelfOperatedContextWithResolver(ctx, turnBillingCtx, turnKey, nil)
}

func resolveOpenAIWSTurnSelfOperatedContextWithResolver(
	ctx, turnBillingCtx context.Context,
	turnKey *service.APIKey,
	resolveSnap func(context.Context, *service.APIKey) *service.SubsiteSelfOperatedSnapshot,
) (context.Context, context.Context, error) {
	if turnKey != nil && turnKey.Group != nil && turnKey.Group.IsSelfOperated() {
		if turnKey.TeamID != nil && *turnKey.TeamID > 0 {
			return ctx, turnBillingCtx, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "team api keys are not supported on this group", service.ErrTeamSelfOperatedNotSupported)
		}
		var snap *service.SubsiteSelfOperatedSnapshot
		if resolveSnap != nil {
			snap = resolveSnap(ctx, turnKey)
		} else {
			snap = service.ResolveSubsiteSelfOperatedSnapshot(turnKey.Group, nil)
		}
		ctx = service.WithSubsiteSelfOperatedSnapshot(ctx, snap)
		turnBillingCtx = service.WithSubsiteSelfOperatedSnapshot(turnBillingCtx, snap)
		return ctx, turnBillingCtx, nil
	}
	ctx = service.ClearSubsiteSelfOperatedSnapshot(ctx)
	turnBillingCtx = service.ClearSubsiteSelfOperatedSnapshot(turnBillingCtx)
	return ctx, turnBillingCtx, nil
}

func (k *openAIWSTurnBillingAPIKeys) set(turn int, key *service.APIKey) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.keys == nil {
		k.keys = make(map[int]*service.APIKey, 2)
	}
	for t := range k.keys {
		if t < turn-1 {
			delete(k.keys, t)
		}
	}
	k.keys[turn] = key
}

func (k *openAIWSTurnBillingAPIKeys) forTurn(turn int, conn *service.APIKey) *service.APIKey {
	k.mu.Lock()
	defer k.mu.Unlock()
	if key := k.keys[turn]; key != nil {
		return key
	}
	return conn
}

func refreshOpenAIWSTurnBillingAPIKey(ctx context.Context, lookup openAIWSAPIKeyLookup, conn *service.APIKey) (*service.APIKey, error) {
	if conn == nil {
		return nil, service.ErrAPIKeyNotFound
	}
	if !openAIWSLookupCanQuery(lookup) {
		if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
			if err := service.EnsureSubsiteAllowsUser(ctx, conn.User); err != nil {
				return nil, service.ErrAPIKeyNotFound
			}
		}
		if err := validateOpenAIWSTurnAPIKey(conn, false); err != nil {
			return nil, err
		}
		return conn, nil
	}
	if strings.TrimSpace(conn.Key) == "" {
		return nil, service.ErrAPIKeyNotFound
	}
	latest, err := lookup.GetByKey(ctx, conn.Key)
	if err != nil {
		return nil, err
	}
	if latest == nil || latest.ID != conn.ID || !openAIWSInt64PtrEqual(conn.TeamID, latest.TeamID) {
		return nil, service.ErrAPIKeyNotFound
	}
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		if err := service.EnsureSubsiteAllowsUser(ctx, latest.User); err != nil {
			return nil, service.ErrAPIKeyNotFound
		}
	}
	if err := validateOpenAIWSTurnAPIKey(latest, true); err != nil {
		return nil, err
	}
	turnKey := *conn
	turnKey.Status = latest.Status
	turnKey.Quota = latest.Quota
	turnKey.QuotaUsed = latest.QuotaUsed
	turnKey.ExpiresAt = latest.ExpiresAt
	turnKey.RateLimit5h = latest.RateLimit5h
	turnKey.RateLimit1d = latest.RateLimit1d
	turnKey.RateLimit7d = latest.RateLimit7d
	turnKey.Usage5h = latest.Usage5h
	turnKey.Usage1d = latest.Usage1d
	turnKey.Usage7d = latest.Usage7d
	turnKey.Window5hStart = latest.Window5hStart
	turnKey.Window1dStart = latest.Window1dStart
	turnKey.Window7dStart = latest.Window7dStart
	turnKey.ConcurrencyLimit = latest.ConcurrencyLimit
	if len(latest.RouteGroupIDs) > 0 {
		turnKey.RouteGroupIDs = append([]int64(nil), latest.RouteGroupIDs...)
	} else {
		turnKey.RouteGroupIDs = nil
	}
	if latest.User != nil {
		turnKey.User = latest.User
	}
	if latest.Team != nil {
		teamCopy := *latest.Team
		if latest.Team.SubsiteID != nil {
			subID := *latest.Team.SubsiteID
			teamCopy.SubsiteID = &subID
		}
		if latest.Team.DailyLimitUSD != nil {
			v := *latest.Team.DailyLimitUSD
			teamCopy.DailyLimitUSD = &v
		}
		if latest.Team.DailyWindowStart != nil {
			t := *latest.Team.DailyWindowStart
			teamCopy.DailyWindowStart = &t
		}
		if latest.Team.MonthlyLimitUSD != nil {
			v := *latest.Team.MonthlyLimitUSD
			teamCopy.MonthlyLimitUSD = &v
		}
		if latest.Team.MonthlyWindowStart != nil {
			t := *latest.Team.MonthlyWindowStart
			teamCopy.MonthlyWindowStart = &t
		}
		turnKey.Team = &teamCopy
	} else {
		turnKey.Team = nil
	}
	if latest.TeamMember != nil {
		memberCopy := *latest.TeamMember
		turnKey.TeamMember = &memberCopy
	} else {
		turnKey.TeamMember = nil
	}
	var boundGroupID int64
	if conn.GroupID != nil && *conn.GroupID > 0 {
		boundGroupID = *conn.GroupID
	} else if conn.Group != nil && conn.Group.ID > 0 {
		boundGroupID = conn.Group.ID
	}
	if boundGroupID > 0 {
		// Fail closed if the live key was moved off or had the connection's
		// bound group removed from its authorized group/route list.
		if !openAIWSAPIKeyAuthorizesGroup(latest, boundGroupID) {
			return nil, errOpenAIWSGroupUnauthorized
		}
		var liveGroup *service.Group
		if latest.GroupID != nil && *latest.GroupID == boundGroupID && latest.Group != nil && latest.Group.ID == boundGroupID {
			liveGroup = latest.Group
		} else if groupLookup, ok := lookup.(openAIWSGroupLookup); ok {
			loadedGroup, err := groupLookup.GetGroupByIDLite(ctx, boundGroupID)
			if err != nil {
				if errors.Is(err, service.ErrGroupNotFound) {
					return nil, errOpenAIWSGroupDisabled
				}
				return nil, err
			}
			liveGroup = loadedGroup
		}
		if liveGroup != nil {
			if (liveGroup.Status != "" && !liveGroup.IsActive()) || (liveGroup.IsSubsiteOnly() && turnKey.EffectiveSubsiteID() == nil) {
				return nil, errOpenAIWSGroupDisabled
			}
			if conn.Group != nil && (liveGroup.Platform != conn.Group.Platform || liveGroup.SubscriptionType != conn.Group.SubscriptionType) {
				return nil, errOpenAIWSGroupUnauthorized
			}
			if turnKey.TeamID != nil && *turnKey.TeamID > 0 && (liveGroup.IsSubscriptionType() || liveGroup.IsSelfOperated()) {
				return nil, errOpenAIWSGroupUnauthorized
			}
			turnKey.Group = liveGroup
		}
		if subsiteConstraint, ok := lookup.(interface {
			ApplySubsiteRuntimeGroupConstraints(context.Context, *service.APIKey)
		}); ok && turnKey.Group != nil {
			subsiteConstraint.ApplySubsiteRuntimeGroupConstraints(ctx, &turnKey)
		}
		checkGroup := liveGroup
		if checkGroup == nil {
			checkGroup = conn.Group
		}
		if checkGroup != nil && !checkGroup.IsSubscriptionType() && turnKey.User != nil {
			checkGroupID := checkGroup.ID
			if checkGroupID <= 0 {
				checkGroupID = boundGroupID
			}
			if !turnKey.User.CanBindGroup(checkGroupID, checkGroup.IsExclusive) {
				return nil, errOpenAIWSGroupUnauthorized
			}
		}
		if subsiteAuth, ok := lookup.(interface {
			IsGroupAllowedForSubsiteAPIKey(context.Context, *service.APIKey, *service.Group) bool
		}); ok && checkGroup != nil && !subsiteAuth.IsGroupAllowedForSubsiteAPIKey(ctx, &turnKey, checkGroup) {
			return nil, errOpenAIWSGroupUnauthorized
		}
	} else if (latest.GroupID != nil && *latest.GroupID > 0) || len(latest.CandidateGroupIDs()) > 0 {
		// Connection started ungrouped, but the key is now bound to specific group(s).
		return nil, errOpenAIWSGroupUnauthorized
	}
	return &turnKey, nil
}

type openAIWSTurnInflightEntry struct {
	ctx  context.Context
	done func()
}

// openAIWSTurnZeroOutputCaptures isolates one zerooutputdiag.Capture per logical
// WebSocket turn (GET /v1/responses skips request_timing.go's HTTP POST capture).
// Concurrent passthrough relay goroutines obtain the active turn's capture safely
// without mutating or reading gin.Context across goroutines.
type openAIWSTurnZeroOutputCaptures struct {
	mu     sync.Mutex
	byTurn map[int]*zerooutputdiag.Capture
}

func newOpenAIWSTurnZeroOutputCaptures() *openAIWSTurnZeroOutputCaptures {
	return &openAIWSTurnZeroOutputCaptures{
		byTurn: make(map[int]*zerooutputdiag.Capture, 4),
	}
}

func (c *openAIWSTurnZeroOutputCaptures) ensure(turn int, account *service.Account) *zerooutputdiag.Capture {
	if c == nil || turn <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing := c.byTurn[turn]; existing != nil && !existing.IsDiscarded() {
		return existing
	}
	cap := zerooutputdiag.NewCapture()
	if account != nil {
		cap.SetRelayKeepaliveEvents(service.AccountRelayKeepaliveEvents(account))
	}
	c.byTurn[turn] = cap
	return cap
}

func (c *openAIWSTurnZeroOutputCaptures) reset(turn int, account *service.Account) *zerooutputdiag.Capture {
	if c == nil || turn <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev := c.byTurn[turn]; prev != nil {
		prev.Discard()
	}
	cap := zerooutputdiag.NewCapture()
	if account != nil {
		cap.SetRelayKeepaliveEvents(service.AccountRelayKeepaliveEvents(account))
	}
	c.byTurn[turn] = cap
	return cap
}

func (c *openAIWSTurnZeroOutputCaptures) take(turn int) *zerooutputdiag.Capture {
	if c == nil || turn <= 0 {
		return nil
	}
	c.mu.Lock()
	cap := c.byTurn[turn]
	delete(c.byTurn, turn)
	c.mu.Unlock()
	return cap
}

func (c *openAIWSTurnZeroOutputCaptures) discardAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	for turn, cap := range c.byTurn {
		if cap != nil {
			cap.Discard()
		}
		delete(c.byTurn, turn)
	}
	c.mu.Unlock()
}

type openAIWSTurnInflight struct {
	mu         sync.Mutex
	turns      map[int]openAIWSTurnInflightEntry
	turn1State *inflightRouteReservationState
}

func newOpenAIWSTurnInflight(c *gin.Context, turn1Done func()) *openAIWSTurnInflight {
	tracker := &openAIWSTurnInflight{
		turns: make(map[int]openAIWSTurnInflightEntry, 2),
	}
	if c != nil {
		if raw, ok := c.Get(inflightRouteReservationStateKey); ok {
			if state, ok := raw.(*inflightRouteReservationState); ok && state != nil {
				tracker.turn1State = state
			}
		}
	}
	if turn1Done != nil {
		var turn1Ctx context.Context
		if c != nil && c.Request != nil {
			turn1Ctx = c.Request.Context()
		}
		tracker.turns[1] = openAIWSTurnInflightEntry{ctx: turn1Ctx, done: turn1Done}
	}
	return tracker
}

func (m *openAIWSTurnInflight) has(turn int) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	_, ok := m.turns[turn]
	m.mu.Unlock()
	return ok
}

func (m *openAIWSTurnInflight) set(turn int, ctx context.Context, done func()) {
	if m == nil {
		if done != nil {
			done()
		}
		return
	}
	var prevDone func()
	m.mu.Lock()
	if prev, ok := m.turns[turn]; ok {
		prevDone = prev.done
	}
	m.turns[turn] = openAIWSTurnInflightEntry{ctx: ctx, done: done}
	m.mu.Unlock()
	if prevDone != nil {
		prevDone()
	}
}

func (m *openAIWSTurnInflight) contextForTurn(turn int, base context.Context) context.Context {
	if m == nil {
		return base
	}
	m.mu.Lock()
	entry, ok := m.turns[turn]
	turn1State := m.turn1State
	m.mu.Unlock()
	if turn == 1 && turn1State != nil {
		if res := turn1State.reservation(); res != nil {
			return service.WithInflightReservation(base, res)
		}
	}
	if ok && entry.ctx != nil {
		if res := service.InflightReservationFromContext(entry.ctx); res != nil {
			return service.WithInflightReservation(base, res)
		}
	}
	return base
}

func (m *openAIWSTurnInflight) release(turn int) {
	if m == nil {
		return
	}
	m.mu.Lock()
	entry, ok := m.turns[turn]
	if ok {
		delete(m.turns, turn)
	}
	if turn == 1 {
		m.turn1State = nil
	}
	m.mu.Unlock()
	if ok && entry.done != nil {
		entry.done()
	}
}

func (m *openAIWSTurnInflight) releaseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	dones := make([]func(), 0, len(m.turns))
	for turn, entry := range m.turns {
		if entry.done != nil {
			dones = append(dones, entry.done)
		}
		delete(m.turns, turn)
	}
	m.turn1State = nil
	m.mu.Unlock()
	for _, done := range dones {
		done()
	}
}

func openAIWSTurnEstimateModel(body []byte, fallbackModel string) string {
	if len(body) > 0 {
		if model := strings.TrimSpace(gjson.GetBytes(body, "model").String()); model != "" {
			return model
		}
	}
	return fallbackModel
}

func withOpenAIWSTurnBillingGroup(ctx context.Context, turnKey *service.APIKey) context.Context {
	if turnKey == nil || turnKey.Group == nil {
		return ctx
	}
	current, ok := ctx.Value(ctxkey.Group).(*service.Group)
	if !ok || current == nil || current == turnKey.Group || current.ID != turnKey.Group.ID {
		return ctx
	}
	return context.WithValue(ctx, ctxkey.Group, turnKey.Group)
}

// recordOpenAIProfitVeto 记录 OpenAI 侧选号循环的一次利润门终检否决：把账号
// 加入本请求排除集并递增否决计数。返回 false 表示否决次数已达
// maxProfitVetoAttempts，调用方必须停止重选并按「无可用账号」终止。
//
// OpenAI 路径用的是各自的 failedAccountIDs map + for 循环（不是 FailoverState），
// 这里用一个独立计数器复用同一上限语义。上限是必需的：WaitPlan 分支先阻塞
// 排队（sticky 45s / fallback 30s）拿到槽位才终检，无上限重选会把单次请求的
// 延迟放大到 N × WaitPlan.Timeout。
func recordOpenAIProfitVeto(failedAccountIDs map[int64]struct{}, accountID int64, vetoCount *int) bool {
	failedAccountIDs[accountID] = struct{}{}
	*vetoCount++
	return *vetoCount < maxProfitVetoAttempts
}

// handleOpenAIProfitVetoExhausted 在利润否决预算耗尽时写出错误响应。
// 与 acquireResponsesAccountSlot 内部的 no-available-accounts 失败分支同形，
// 保证同一调用方在两条路径上拿到一致的响应格式。
func (h *OpenAIGatewayHandler) handleOpenAIProfitVetoExhausted(
	c *gin.Context,
	streamStarted bool,
	reqLog *zap.Logger,
	vetoCount int,
) {
	reqLog.Warn("openai.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", vetoCount))
	markOpsRoutingCapacityLimited(c)
	h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage, streamStarted)
}

func openAIAccountSlotErrorShouldRotate(c *gin.Context, err error) bool {
	if err == nil {
		return true
	}
	if service.IsGinClientContextEnded(c) || service.IsGinClientContextErrorMatch(c, err) {
		return false
	}
	var waitQueueFullErr *WaitQueueFullError
	if errors.As(err, &waitQueueFullErr) {
		return true
	}
	var concurrencyErr *ConcurrencyError
	return errors.As(err, &concurrencyErr)
}

func (h *OpenAIGatewayHandler) handleOpenAIAccountSlotBusyExhausted(c *gin.Context, streamStarted bool, reqLog *zap.Logger) {
	if reqLog == nil {
		reqLog = zap.NewNop()
	}
	reqLog.Warn("openai.account_slot_busy_exhausted")
	markOpsRoutingCapacityLimited(c)
	h.handleStreamingAwareErrorWithCode(
		c,
		http.StatusTooManyRequests,
		"rate_limit_error",
		gatewayConcurrencyLimitCode,
		"Concurrency limit exceeded for account, please retry later",
		streamStarted,
		false,
	)
}

func openAISlotSessionHash(sessionHash string, selection *service.AccountSelectionResult) string {
	if selection.PreserveStickyBinding() {
		return ""
	}
	return sessionHash
}

func (h *OpenAIGatewayHandler) openAISlotLoopActionWithFailover(
	c *gin.Context,
	slotResult openAISlotAcquireResult,
	accountID int64,
	groupID *int64,
	sessionHash string,
	failedAccountIDs map[int64]struct{},
	profitVetoCount *int,
	streamStarted bool,
	reqLog *zap.Logger,
	busySeen *bool,
	lastFailoverErr *service.UpstreamFailoverError,
	onFailover func(*service.UpstreamFailoverError),
) openAISlotLoopAction {
	if reqLog == nil {
		reqLog = zap.NewNop()
	}
	if profitVetoCount == nil {
		zero := 0
		profitVetoCount = &zero
	}
	if failedAccountIDs == nil {
		failedAccountIDs = map[int64]struct{}{}
	}
	emitLastFailover := func() bool {
		if lastFailoverErr == nil {
			return false
		}
		if onFailover != nil {
			onFailover(lastFailoverErr)
		} else {
			h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
		}
		return true
	}
	switch slotResult {
	case openAISlotAcquireOK:
		return openAISlotLoopProceed
	case openAISlotAcquireProfitVetoed:
		if !recordOpenAIProfitVeto(failedAccountIDs, accountID, profitVetoCount) {
			reqLog.Warn("openai.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", *profitVetoCount))
			if emitLastFailover() {
				return openAISlotLoopStop
			}
			h.handleOpenAIProfitVetoExhausted(c, streamStarted, reqLog, *profitVetoCount)
			return openAISlotLoopStop
		}
		return openAISlotLoopRotate
	case openAISlotAcquireBusy:
		if busySeen != nil {
			*busySeen = true
		}
		if _, exists := failedAccountIDs[accountID]; exists {
			if emitLastFailover() {
				return openAISlotLoopStop
			}
			h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
			return openAISlotLoopStop
		}
		failedAccountIDs[accountID] = struct{}{}
		if h.gatewayService != nil {
			h.gatewayService.ClearStickySession(c.Request.Context(), groupID, sessionHash)
		}
		reqLog.Info("openai.account_slot_busy_rotating", zap.Int64("account_id", accountID))
		return openAISlotLoopRotate
	default:
		return openAISlotLoopStop
	}
}

func (h *OpenAIGatewayHandler) acquireResponsesAccountSlotWithFailover(
	c *gin.Context,
	groupID *int64,
	sessionHash string,
	selection *service.AccountSelectionResult,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
	lastFailoverErr *service.UpstreamFailoverError,
	onFailover func(*service.UpstreamFailoverError),
) (func(), openAISlotAcquireResult) {
	return h.acquireOpenAIAccountSlotWithFailover(c, groupID, sessionHash, selection, reqStream, streamStarted, reqLog, nil, lastFailoverErr, onFailover)
}

type openAISlotErrorWriter func(status int, errType, code, message string)

// acquireOpenAIAccountSlotWithFailover centralizes scheduler selection admission.
// The optional error writer lets non-Responses endpoints retain their wire format
// while sharing the same WaitPlan, cancellation, failover, and release semantics.
func (h *OpenAIGatewayHandler) acquireOpenAIAccountSlotWithFailover(
	c *gin.Context,
	groupID *int64,
	sessionHash string,
	selection *service.AccountSelectionResult,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
	writeError openAISlotErrorWriter,
	lastFailoverErr *service.UpstreamFailoverError,
	onFailover func(*service.UpstreamFailoverError),
) (func(), openAISlotAcquireResult) {
	started := false
	if streamStarted != nil {
		started = *streamStarted
	}
	if writeError == nil {
		writeError = func(status int, errType, code, message string) {
			curStarted := started
			if streamStarted != nil {
				curStarted = *streamStarted
			}
			h.handleStreamingAwareErrorWithCode(c, status, errType, code, message, curStarted, false)
		}
	}
	emitLastFailover := func() bool {
		if lastFailoverErr == nil {
			return false
		}
		if onFailover != nil {
			onFailover(lastFailoverErr)
		} else {
			curStarted := started
			if streamStarted != nil {
				curStarted = *streamStarted
			}
			h.handleFailoverExhausted(c, lastFailoverErr, curStarted)
		}
		return true
	}
	if selection == nil || selection.Account == nil {
		if emitLastFailover() {
			return nil, openAISlotAcquireFailed
		}
		markOpsRoutingCapacityLimited(c)
		writeError(http.StatusServiceUnavailable, "api_error", "", "No available accounts")
		return nil, openAISlotAcquireFailed
	}

	// 终检与准入后绑定使用选号结果携带的门：composite 等跨分组调度解析出的
	// 门只存在于调度栈的局部 ctx，必须经选号结果重放到本函数的 ctx 上。
	ctx := service.ContextWithSelectionProfitGate(c.Request.Context(), selection)
	account := selection.Account
	if selection.Acquired {
		latest, vetoed, reason := h.gatewayService.ProfitControlVetoLatest(ctx, account)
		if vetoed {
			selection.ReleaseRouteProbe()
			if selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			reqLog.Debug("openai.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			return nil, openAISlotAcquireProfitVetoed
		}
		account = latest
		selection.Account = latest
		// 调度器已抢槽路径无门时由选号内部完成 eager 绑定；门下选号内部
		// 推迟绑定，这里在终检通过后补准入后绑定。
		if selection.ProfitGateActive() && !selection.PreserveStickyBinding() {
			if err := h.gatewayService.BindStickySessionAfterProfitAdmission(ctx, groupID, sessionHash, account.ID); err != nil {
				reqLog.Warn("openai.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}
		return wrapReleaseOnDone(ctx, selection.ReleaseFunc), openAISlotAcquireOK
	}
	if selection.WaitPlan == nil {
		selection.ReleaseRouteProbe()
		if emitLastFailover() {
			return nil, openAISlotAcquireFailed
		}
		markOpsRoutingCapacityLimited(c)
		writeError(http.StatusServiceUnavailable, "api_error", "", "No available accounts")
		return nil, openAISlotAcquireFailed
	}

	fastReleaseFunc, fastAcquired, err := h.concurrencyHelper.TryAcquireAccountSlot(
		ctx,
		account.ID,
		selection.WaitPlan.MaxConcurrency,
	)
	if err != nil {
		selection.ReleaseRouteProbe()
		if openAIAccountSlotErrorShouldRotate(c, err) {
			reqLog.Info("openai.account_slot_busy", zap.Int64("account_id", account.ID), zap.Error(err))
			return nil, openAISlotAcquireBusy
		}
		reqLog.Warn("openai.account_slot_quick_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
		if !failoverClientGone(c) && !service.IsGinClientContextErrorMatch(c, err) && emitLastFailover() {
			return nil, openAISlotAcquireFailed
		}
		status, errType, code, message := concurrencyErrorResponse(c, err, "account")
		writeError(status, errType, code, message)
		return nil, openAISlotAcquireFailed
	}
	if fastAcquired {
		// 分组利润控制：快速抢槽成功后终检。选号与抢槽之间账号
		// 倍率可能刷新，越线则释放槽位交由调用方排除重选，不绑定粘连。
		latest, vetoed, reason := h.gatewayService.ProfitControlVetoLatest(ctx, account)
		if vetoed {
			selection.ReleaseRouteProbe()
			if fastReleaseFunc != nil {
				fastReleaseFunc()
			}
			reqLog.Debug("openai.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			return nil, openAISlotAcquireProfitVetoed
		}
		account = latest
		selection.Account = latest
		if !selection.PreserveStickyBinding() {
			if err := h.gatewayService.BindStickySessionAfterProfitAdmission(ctx, groupID, sessionHash, account.ID); err != nil {
				reqLog.Warn("openai.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}
		return wrapReleaseOnDone(ctx, fastReleaseFunc), openAISlotAcquireOK
	}

	selection.ReleaseRouteProbe()
	reqLog.Info("openai.account_slot_busy", zap.Int64("account_id", account.ID))
	return nil, openAISlotAcquireBusy
}

// ResponsesWebSocket handles OpenAI Responses API WebSocket ingress endpoint
// GET /openai/v1/responses (Upgrade: websocket)
func (h *OpenAIGatewayHandler) ResponsesWebSocket(c *gin.Context) {
	if !isOpenAIWSUpgradeRequest(c.Request) {
		h.errorResponse(c, http.StatusUpgradeRequired, "invalid_request_error", "WebSocket upgrade required (Upgrade: websocket)")
		return
	}
	setOpenAIClientTransportWS(c)

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}

	reqLog := requestLogger(
		c,
		"handler.openai_gateway.responses_ws",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
		zap.Bool("openai_ws_mode", true),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}
	reqLog.Info("openai.websocket_ingress_started")
	clientIP := ip.GetClientIP(c)
	userAgent := strings.TrimSpace(c.GetHeader("User-Agent"))
	clientLifecycleCtx := c.Request.Context()
	ctx := clientLifecycleCtx
	maxIngressConnections := 0
	if h.cfg != nil {
		maxIngressConnections = h.cfg.Gateway.OpenAIWS.MaxIngressConnectionsPerAPIKey
	}
	ingressLease, ingressLeaseAcquired, ingressLeaseErr := h.concurrencyHelper.AcquireOpenAIWSIngressLease(ctx, apiKey.ID, maxIngressConnections)
	if ingressLeaseErr != nil {
		reqLog.Error("openai.websocket_ingress_lease_acquire_failed", zap.Error(ingressLeaseErr))
		h.errorResponse(c, http.StatusServiceUnavailable, "service_unavailable", "WebSocket ingress capacity is temporarily unavailable")
		return
	}
	if !ingressLeaseAcquired {
		reqLog.Info("openai.websocket_ingress_capacity_rejected", zap.Int("max_ingress_connections_per_api_key", maxIngressConnections))
		c.Header("Retry-After", "30")
		h.errorResponse(c, http.StatusTooManyRequests, "rate_limit_error", "Too many open WebSocket connections, please retry later")
		return
	}
	if ingressLease != nil {
		defer ingressLease.Release()
		ctx = ingressLease.Context()
		c.Request = c.Request.WithContext(ctx)
	}

	if apiKey.Group != nil &&
		(apiKey.Group.Platform == service.PlatformOpenAI || apiKey.Group.Platform == service.PlatformComposite) &&
		!h.gatewayService.IsResponseHeaderForceRemoved("x-models-etag") {
		if modelsETag := h.gatewayService.CachedGroupCodexModelsETag(apiKey.Group); modelsETag != "" {
			c.Header("X-Models-Etag", modelsETag)
		}
	}

	rawWSConn, err := coderws.Accept(c.Writer, c.Request, streamengine.NewWSAcceptOptions())
	if err != nil {
		reqLog.Warn("openai.websocket_accept_failed",
			zap.Error(err),
			zap.String("client_ip", clientIP),
			zap.String("request_user_agent", userAgent),
			zap.String("upgrade_header", strings.TrimSpace(c.GetHeader("Upgrade"))),
			zap.String("connection_header", strings.TrimSpace(c.GetHeader("Connection"))),
			zap.String("sec_websocket_version", strings.TrimSpace(c.GetHeader("Sec-WebSocket-Version"))),
			zap.Bool("has_sec_websocket_key", strings.TrimSpace(c.GetHeader("Sec-WebSocket-Key")) != ""),
		)
		return
	}
	wsConn := service.WrapGatewayIPNoticeWebSocket(c, rawWSConn)
	defer func() {
		_ = wsConn.CloseNow()
	}()
	wsConn.SetReadLimit(service.ResolveOpenAIWSClientReadLimitBytes(h.cfg))

	firstMessageTimeout := service.ResolveOpenAIWSClientFirstMessageTimeout(h.cfg)
	msgType, firstMessage, err := service.ReadOpenAIWSClientMessage(
		ctx,
		wsConn,
		firstMessageTimeout,
		coderws.StatusPolicyViolation,
		"missing first response.create message",
	)
	if err != nil {
		if errors.Is(context.Cause(ctx), service.ErrOpenAIWSIngressLeaseLost) {
			reqLog.Warn("openai.websocket_ingress_lease_lost_before_first_message", zap.Error(err))
			closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "websocket ingress capacity lease lost; please reconnect")
			return
		}
		closeStatus, closeReason := summarizeWSCloseErrorForLog(err)
		reqLog.Warn("openai.websocket_read_first_message_failed",
			zap.Error(err),
			zap.String("client_ip", clientIP),
			zap.String("close_status", closeStatus),
			zap.String("close_reason", closeReason),
			zap.Duration("read_timeout", firstMessageTimeout),
		)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "missing first response.create message")
		return
	}
	firstTurnStartedAt := time.Now()
	if msgType != coderws.MessageText && msgType != coderws.MessageBinary {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "unsupported websocket message type")
		return
	}
	if !service.ValidJSONBytes(firstMessage) {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "invalid JSON payload")
		return
	}
	// WS 帧没有 HTTP 请求体的重复字段准入，model 之外的计费/策略字段
	// （service_tier、speed、reasoning.effort）同样不能重复：网关按 gjson 首个值
	// 计费，帧又以原始字节转发给上游，上游按末值绑定即可分叉。
	if field, conflict := openAIWSConflictingFrameField(firstMessage); conflict {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, duplicateWSFrameFieldMessage(field))
		return
	}
	rawFirstModel := gjson.GetBytes(firstMessage, "model").String()
	reqModel := strings.TrimSpace(rawFirstModel)
	if reqModel == "" {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "model is required in first response.create payload")
		return
	}
	if len(rawFirstModel) > service.MaxGatewayModelNameLength || len(reqModel) > service.MaxGatewayModelNameLength {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, service.ErrModelNameTooLong.Error())
		return
	}
	// 分组级模型白名单：首帧校验客户端模型，不通过则关闭连接并标记运维原因。
	// 必须在 ensureCompositeTargetPlatform（合成路由改写）之前执行。
	// 与 HTTP 准入一致：帧内重复 model 键/大小写变体可能被上游按末值绑定，
	// 全部候选值逐一校验，任一未命中即拒绝。
	if blocked := blockedModelCandidateForIngress(apiKey, requestmodel.FromBodyCandidates("", "application/json", firstMessage)); blocked != "" {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", blocked))
		return
	}
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	ctx = h.gatewayService.PrepareSchedulerRequestContext(c.Request.Context())
	c.Request = c.Request.WithContext(ctx)
	if apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
		platform, ok := service.ResolvedTargetPlatformFromContext(ctx)
		if !ok || !isResponsesWebSocketCompositePlatform(platform) {
			closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "Responses WebSocket API only supports OpenAI-compatible models for composite groups")
			return
		}
	}
	permissions := service.APIKeyQueueRequestPermissions{Models: []string{reqModel}, Capabilities: service.APIKeyQueueCapabilityForbiddenWhenClaudeCodeOnly}
	if service.IsExplicitImageGenerationIntent(nil, "/v1/responses", reqModel, firstMessage) {
		permissions.Capabilities |= service.APIKeyQueueCapabilityImageGeneration
	}
	ctx = service.WithAPIKeyQueueRequestPermissions(ctx, permissions)
	c.Request = c.Request.WithContext(ctx)
	previousResponseID := strings.TrimSpace(gjson.GetBytes(firstMessage, "previous_response_id").String())
	previousResponseIDKind := service.ClassifyOpenAIPreviousResponseIDKind(previousResponseID)
	if previousResponseID != "" && previousResponseIDKind == service.OpenAIPreviousResponseIDKindMessageID {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "previous_response_id must be a response.id (resp_*), not a message id")
		return
	}
	wsPinnedFile, wsPinnedFileErr := h.gatewayService.ResolveOpenAIRequestPinnedFile(
		ctx, apiKey, subject.UserID, firstMessage, false, previousResponseID,
	)
	if wsPinnedFileErr != nil {
		closeStatus := coderws.StatusPolicyViolation
		var fileRouteErr *service.OpenAIFileRoutingError
		if errors.As(wsPinnedFileErr, &fileRouteErr) && fileRouteErr.Status >= 500 {
			closeStatus = coderws.StatusTryAgainLater
		}
		closeOpenAIClientWS(wsConn, closeStatus, wsPinnedFileErr.Error())
		return
	}
	if wsPinnedFile != nil && wsPinnedFile.IsGatewayStaged {
		stagedErr := service.NewOpenAIStagedFileUnsupportedEndpointError("Responses WebSocket API")
		writeOpenAIWSInvalidRequestError(ctx, wsConn, stagedErr.Code, stagedErr.Message)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, stagedErr.Message)
		return
	}
	firstMessageToolCoverage := service.AnalyzeToolCallOutputContextCoverageBytes(firstMessage)
	previousResponseCanMove := !firstMessageToolCoverage.HasFunctionCallOutput || firstMessageToolCoverage.ContextCoversAllCallIDs
	reqLog = reqLog.With(
		zap.Bool("ws_ingress", true),
		zap.String("session_initial_model", reqModel),
		zap.Bool("has_previous_response_id", previousResponseID != ""),
		zap.String("previous_response_id_kind", previousResponseIDKind),
	)
	setOpsRequestContext(c, reqModel, true)
	setOpsEndpointContext(c, "", int16(service.RequestTypeWSV2))

	if decision := h.checkSecurityAuditStage(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, firstMessage, "first_turn"); decision != nil && !decision.AllowNextStage {
		writeSecurityAuditWSError(ctx, wsConn, decision)
		closeOpenAIClientWS(wsConn, securityAuditWSCloseStatus(decision), securityAuditWSCloseReason(decision))
		return
	}

	imageIntent := service.IsExplicitImageGenerationIntent(nil, "/v1/responses", reqModel, firstMessage)
	if imageIntent {
		ctx = service.WithOpenAIImageGenerationIntent(ctx)
		c.Request = c.Request.WithContext(ctx)
	}
	if imageIntent && len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, service.ImageGenerationPermissionMessage())
		return
	}

	// The first response.create frame is available here, so explicit IDs are
	// checked directly and body-derived sessions use the coarse scope gate.
	if h.grokModerationSessionBlocked(c, apiKey, firstMessage) {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, service.GrokModerationRefusalMessage())
		return
	}
	if cyberBlockKey := findBlockedCyberSessionKey(c.Request.Context(), h.gatewayService, apiKey.ID, c, firstMessage); cyberBlockKey != "" {
		writeCyberSessionBlockedWSError(c.Request.Context(), wsConn)
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "session blocked by cyber-security policy")
		h.enqueueCyberSessionBlockedOpsEntry(c, apiKey, reqModel, cyberBlockKey)
		return
	}
	cyberBlockedThisConn := false
	cyberBlockPendingAfterFailover := false
	var cyberTurnBodiesMu sync.Mutex
	cyberTurnBodies := map[int][]byte{1: append([]byte(nil), firstMessage...)}
	resetCyberTurnBodies := func(initialTurn int, firstPayload []byte) {
		if initialTurn <= 0 {
			initialTurn = 1
		}
		cyberTurnBodiesMu.Lock()
		clear(cyberTurnBodies)
		cyberTurnBodies[initialTurn] = append([]byte(nil), firstPayload...)
		cyberTurnBodiesMu.Unlock()
	}
	turnEstimateModels := map[int]string{1: reqModel}
	setCyberTurnBody := func(turn int, payload []byte) {
		cyberTurnBodiesMu.Lock()
		cyberTurnBodies[turn] = append([]byte(nil), payload...)
		cyberTurnBodiesMu.Unlock()
	}
	readCyberTurnBody := func(turn int) []byte {
		cyberTurnBodiesMu.Lock()
		body := append([]byte(nil), cyberTurnBodies[turn]...)
		cyberTurnBodiesMu.Unlock()
		return body
	}
	setTurnEstimateModel := func(turn int, model string) {
		model = strings.TrimSpace(model)
		if model == "" {
			return
		}
		cyberTurnBodiesMu.Lock()
		turnEstimateModels[turn] = model
		cyberTurnBodiesMu.Unlock()
	}
	readTurnEstimateModel := func(turn int, fallback string) string {
		cyberTurnBodiesMu.Lock()
		model := turnEstimateModels[turn]
		cyberTurnBodiesMu.Unlock()
		if model != "" {
			return model
		}
		return fallback
	}
	grokRefusedTurns := make(map[int]bool)
	grokIPBlacklistTurns := make(map[int]bool)
	markGrokIPBlacklistTurn := func(turn int) {
		cyberTurnBodiesMu.Lock()
		grokIPBlacklistTurns[turn] = true
		cyberTurnBodiesMu.Unlock()
	}
	takeGrokIPBlacklistTurn := func(turn int) bool {
		cyberTurnBodiesMu.Lock()
		blocked := grokIPBlacklistTurns[turn]
		delete(grokIPBlacklistTurns, turn)
		cyberTurnBodiesMu.Unlock()
		return blocked
	}
	markGrokRefusedTurn := func(turn int) {
		cyberTurnBodiesMu.Lock()
		grokRefusedTurns[turn] = true
		cyberTurnBodiesMu.Unlock()
	}
	takeGrokRefusedTurn := func(turn int) bool {
		cyberTurnBodiesMu.Lock()
		refused := grokRefusedTurns[turn]
		delete(grokRefusedTurns, turn)
		cyberTurnBodiesMu.Unlock()
		return refused
	}
	takeCyberTurnBody := func(turn int) []byte {
		cyberTurnBodiesMu.Lock()
		body := cyberTurnBodies[turn]
		delete(cyberTurnBodies, turn)
		cyberTurnBodiesMu.Unlock()
		return body
	}

	// 解析渠道级模型映射
	channelMappingWS := resolveChannelMappingPtr(ctx, h.gatewayService, apiKey.GroupID, reqModel)
	wsForwardModel := openAIChannelForwardModel(channelMappingWS, reqModel)

	// Multi-turn WebSocket turns immediately reacquire user/key/account slots in
	// BeforeTurn with zero wait budget; ensure all slot releases on this socket
	// complete synchronously before AfterTurn returns.
	ctx = service.WithSyncSlotRelease(ctx)
	c.Request = c.Request.WithContext(ctx)

	var currentUserRelease func()
	var currentAccountRelease func()
	releaseAccountSlot := func() {
		if currentAccountRelease != nil {
			currentAccountRelease()
			currentAccountRelease = nil
		}
	}
	releaseTurnSlots := func() {
		accountRel := currentAccountRelease
		currentAccountRelease = nil
		userRel := currentUserRelease
		currentUserRelease = nil
		releaseConcurrent(accountRel, userRel)
	}
	// 必须尽早注册，确保任何 early return 都能释放已获取的并发槽位。
	defer releaseTurnSlots()

	userReleaseFunc, userAcquired, err := h.acquireOpenAIWSUserSlot(c, subject, apiKey.ID)
	if err != nil {
		reqLog.Warn("openai.websocket_user_slot_acquire_failed", zap.Error(err))
		closeErr := openAIWSUserSlotAcquireError(err)
		closeOpenAIClientWS(wsConn, closeErr.StatusCode(), closeErr.Reason())
		return
	}
	if !userAcquired {
		closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "too many concurrent requests, please retry later")
		return
	}
	currentUserRelease = wrapDeferredWSUserRelease(c, userReleaseFunc)
	ensureUserSlotHeld := func() bool {
		if currentUserRelease != nil {
			return true
		}
		userReleaseFunc, userAcquired, err := h.acquireOpenAIWSUserSlot(c, subject, apiKey.ID)
		if err != nil {
			reqLog.Warn("openai.websocket_user_slot_reacquire_failed", zap.Error(err))
			closeErr := openAIWSUserSlotAcquireError(err)
			closeOpenAIClientWS(wsConn, closeErr.StatusCode(), closeErr.Reason())
			return false
		}
		if !userAcquired {
			closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "too many concurrent requests, please retry later")
			return false
		}
		currentUserRelease = wrapDeferredWSUserRelease(c, userReleaseFunc)
		return true
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	requestPlatform := openAICompatibleRequestPlatform(ctx, apiKey)
	requiredTransport := service.OpenAIUpstreamTransportResponsesWebsocketV2Ingress
	if requestPlatform == service.PlatformGrok {
		requiredTransport = service.OpenAIUpstreamTransportHTTPSSE
	}
	if err := h.billingCacheService.CheckBillingEligibility(ctx, apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai.websocket_billing_eligibility_check_failed", zap.Error(err))
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "billing check failed")
		return
	}
	wsPricingGuard := h.gatewayService.CheckPreRequestPricingGuard(
		ctx, apiKey, subscription, channelMappingWS, nil, reqModel, service.BillingRequestKindToken, "", "",
	)
	if wsPricingGuard.Reject {
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, service.BillingPricingUnavailableClientMessage)
		return
	}
	deferWSPricingGuard := wsPricingGuard.DeferToPostSelection
	turn1InflightDone, inflightErr := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(c, reqModel, firstMessage))
	if inflightErr != nil {
		reqLog.Info("openai.websocket_inflight_reservation_failed", zap.Error(inflightErr))
		closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "billing check failed")
		return
	}
	turnInflight := newOpenAIWSTurnInflight(c, turn1InflightDone)
	defer turnInflight.releaseAll()

	ctx, wsPricingAt := h.gatewayService.WithOpenAIRequestPricingContext(ctx, apiKey.GroupID)
	setWSRequestContextPreservingSlotLease(c, ctx)
	turnPreauth := newOpenAIWSTurnPreauth("")
	defer turnPreauth.refundAll(reqLog)
	turn1PreauthReqID := turnPreauth.nextRequestID(1)
	turn1PreauthBody := openAIModelMappedBody(firstMessage, channelMappingWS.Mapped, channelMappingWS.MappedModel, h.gatewayService.ReplaceModelInBody)
	turn1Guard, turn1PreauthErr := preauthorizeTextGatewayRequestWithID(
		ctx,
		turn1PreauthReqID,
		h.balancePreauthorizer,
		h.gatewayService,
		apiKey,
		subscription,
		turn1PreauthBody,
		service.BalancePreauthorizationBillingModel(reqModel, channelMappingWS),
		wsPricingAt,
		gjson.GetBytes(turn1PreauthBody, "service_tier").String(),
	)
	if turn1PreauthErr != nil {
		reqLog.Info("openai.websocket_turn1_preauthorization_failed", zap.Error(turn1PreauthErr))
		closeStatus, closeReason := openAIWSPreauthorizationCloseStatusAndReason(turn1PreauthErr)
		closeOpenAIClientWS(wsConn, closeStatus, closeReason)
		return
	}
	if turn1Guard != nil {
		turnPreauth.set(reqLog, 1, turn1Guard)
		c.Request = c.Request.WithContext(turnPreauth.contextForTurn(1, c.Request.Context()))
	}

	sessionHash := h.gatewayService.GenerateSessionHashWithFallback(
		c,
		firstMessage,
		openAIWSIngressFallbackSessionSeed(subject.UserID, apiKey.ID, apiKey.GroupID),
	)
	// GenerateSessionHashWithFallback attaches legacyHash to c.Request.Context();
	// copy it into ctx without pulling turn1Guard's per-turn preauth scope into
	// the connection-wide ctx.
	ctx = service.CopyOpenAILegacySessionHashContext(ctx, c.Request.Context())
	ctx = service.WithOpenAIGuardianParentAffinity(ctx, c, firstMessage, reqModel)
	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	profitVetoCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	budget := newFailoverBudgetForBodySize(len(firstMessage)) // 单请求重试硬上限：总尝试次数 + 总耗时（>=1 MiB 收敛尝试次数）
	var lastFailoverErr *service.UpstreamFailoverError
	oauth429FailoverState := service.OpenAIOAuth429FailoverState{FillScheduling: true}
	accountSlotBusySeen := false
	wsAttemptMessage := append([]byte(nil), firstMessage...)
	var nextInitialTurn atomic.Int64
	nextInitialTurn.Store(1)
	waitForWSSameAccountRetry := func(account *service.Account, failoverErr *service.UpstreamFailoverError) bool {
		if account == nil || failoverErr == nil || !failoverErr.ShouldRetryNextAccount() ||
			!wsSameAccountRetryAllowed(account, failoverErr, sameAccountRetryCount[account.ID]) {
			return false
		}
		if service.PreferAlternativeUpstream(c.Request.Context()) || h.gatewayService.AccountCircuitOpen(account.ID) {
			return false
		}
		if !budget.trySpend(time.Now()) {
			return false
		}
		recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
		sameAccountRetryCount[account.ID]++
		retryDelay := sameAccountRetryWait(failoverErr, sameAccountRetryCount[account.ID])
		wsRetryFields := appendUpstreamRetryAfterField([]zap.Field{
			zap.Int64("account_id", account.ID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.Int("retry_count", sameAccountRetryCount[account.ID]),
			zap.Duration("retry_delay", retryDelay),
		}, failoverErr)
		reqLog.Warn("openai.websocket.same_account_retry", wsRetryFields...)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(retryDelay):
			return true
		}
	}
	handleWSFailover := func(account *service.Account, failoverErr *service.UpstreamFailoverError) bool {
		h.gatewayService.InvalidateUpstreamAffinity(ctx, c, apiKey.GroupID, sessionHash, account, failoverErr)
		if ctx.Err() != nil {
			return false
		}
		if failoverErr.ShouldReportAccountScheduleFailure() {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, wsForwardModel, false, nil), false, nil, failoverErr)
		}
		releaseAccountSlot()
		if wsPinnedFile != nil {
			recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
			closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
			return false
		}
		if !failoverErr.ShouldRetryNextAccount() {
			recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
			closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
			return false
		}
		if ctx.Err() != nil {
			return false
		}
		if reason := budget.spend(time.Now()); reason != "" {
			logFailoverBudgetExhausted(reqLog, reason, account.ID, failoverErr.StatusCode, &budget)
			recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
			markFailoverBudgetExhausted(lastFailoverErr)
			closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
			return false
		}
		h.gatewayService.RecordOpenAIAccountSwitch()
		failedAccountIDs[account.ID] = struct{}{}

		recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
		if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
			closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
			return false
		}
		switchCount++
		if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr, switchCount, &oauth429FailoverState) {
			closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
			return false
		}
		wsSwitchFields := appendUpstreamRetryAfterField([]zap.Field{
			zap.Int64("account_id", account.ID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.Int("switch_count", switchCount),
			zap.Int("max_switches", maxAccountSwitches),
		}, failoverErr)
		reqLog.Warn("openai.websocket_upstream_failover_switching", wsSwitchFields...)
		if ctx.Err() != nil {
			return false
		}
		return ensureUserSlotHeld()
	}

	// 与 HTTP Responses 路径保持一致：生图意图请求要求账号支持 Responses API（#4417）。
	// WSv2 传输本身已隐含 Responses 支持，此处为防御性对齐。
	// 使用 IsExplicitImageGenerationIntent 排除被动 namespace 声明（#4476）。
	wsHasVideoReadOrRef := service.HasOpenAIVideoReadOrVideoReferenceRequest(firstMessage)
	wsHasServerVideoRead := service.HasOpenAIServerVideoReadRequest(firstMessage)
	requiredCapability := service.OpenAIEndpointCapabilityChatCompletions
	if (service.IsExplicitImageGenerationIntent(nil, "/v1/responses", reqModel, firstMessage) || wsHasVideoReadOrRef) && requestPlatform == service.PlatformOpenAI {
		requiredCapability = service.OpenAIEndpointCapabilityResponses
	}
	if wsHasServerVideoRead && requestPlatform == service.PlatformOpenAI {
		requiredCapability = service.OpenAIEndpointCapabilityFilesResponses
	}

	// 分组利润控制：WS 桥按连接装配定价上下文并装门（选号与抢槽共用该
	// ctx）。连接内不重选号，但每个 turn 开始经 BeforeTurn 重新冻结 pricingAt
	// 并按最新门复核当前账号（准入与计费同源），峰前建连保活不能让后续 turn
	// 继续按建连时刻的谷价计费。生图意图只影响能力路由与图片计费，不关门。
	// 建连时刻只用于选号/准入，不作为任何 turn 的计费定价时刻。
	// 连接级 ctx 不持久化 Turn 1 的压缩标记，避免污染后续普通 turn 的重绑或 failover；
	// 压缩要求仅在下方单次选号/准入循环及 BeforeTurn 按当轮报文实时派生。
	ctx = service.WithOpenAIPreferNativeResponses(
		service.WithoutOpenAISIWCCapabilityMask(
			service.WithOpenAISIWCRequiredCapabilities(ctx, firstMessage),
			service.OpenAISIWCCapabilityNativeCompaction,
		),
	)

	for {
		if ctx.Err() != nil {
			return
		}
		reqLog.Debug("openai.websocket_account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
		var (
			selection        *service.AccountSelectionResult
			scheduleDecision service.OpenAIAccountScheduleDecision
			routedKey        *service.APIKey
			err              error
		)
		attemptNativeV2 := service.HasCompactionTriggerInInput(wsAttemptMessage)
		selectCtx := ctx
		selectRequiredCapability := requiredCapability
		if attemptNativeV2 {
			selectCtx = service.WithOpenAINativeCompactionRequired(service.WithOpenAISIWCRequiredCapabilityMask(selectCtx, service.OpenAISIWCCapabilityNativeCompaction))
			if requestPlatform == service.PlatformOpenAI && selectRequiredCapability == service.OpenAIEndpointCapabilityChatCompletions {
				selectRequiredCapability = service.OpenAIEndpointCapabilityResponses
			}
		}
		if wsPinnedFile != nil {
			selection, scheduleDecision, routedKey, err = h.gatewayService.SelectPinnedOpenAIFileAccount(
				selectCtx,
				apiKey,
				wsPinnedFile,
				reqModel,
				requiredTransport,
				selectRequiredCapability,
				false,
			)
		} else {
			selection, scheduleDecision, routedKey, err = h.gatewayService.SelectAccountWithSchedulerForCapabilityAlongKeyRoutes(
				selectCtx,
				apiKey,
				previousResponseID,
				sessionHash,
				reqModel,
				failedAccountIDs,
				requiredTransport,
				selectRequiredCapability,
				false,
				previousResponseCanMove,
				!imageIntent,
				requestPlatform,
			)
		}
		wsRouteGroupChanged := false
		if err == nil && routedKey != nil {
			wsRouteGroupChanged = keyRouteGroupChanged(apiKey, routedKey)
			isTurn1 := nextInitialTurn.Load() == 1
			binding := keyRouteBinding{
				Previous:     apiKey,
				Selected:     routedKey,
				Subscription: &subscription,
				Mapping:      &channelMappingWS,
				Body:         wsAttemptMessage,
				Model:        reqModel,
				PricingAt:    wsPricingAt,
			}
			if isTurn1 {
				binding.Guard = &turn1Guard
				binding.Body = firstMessage
				binding.FixedRequestID = turn1PreauthReqID
			}
			if bindErr := h.bindSelectedKeyRoute(c, binding); bindErr != nil {
				releaseRejectedKeyRouteSelection(selection)
				if errors.Is(bindErr, service.ErrBalanceWithholdingFailed) {
					closeStatus, closeReason := openAIWSPreauthorizationCloseStatusAndReason(bindErr)
					closeOpenAIClientWS(wsConn, closeStatus, closeReason)
				} else {
					closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "selected group billing is unavailable")
				}
				return
			}
			apiKey = routedKey
			if isTurn1 && turn1Guard != nil {
				turnPreauth.set(reqLog, 1, turn1Guard)
			}
			ctx = service.ContextWithAPIKeyRoute(ctx, apiKey)
			wsForwardModel = openAIChannelForwardModel(channelMappingWS, reqModel)
		}
		if err != nil {
			reqLog.Warn("openai.websocket_account_select_failed",
				zap.Error(openAICompatibleSelectionErrorForLog(err, requestPlatform)),
				zap.Int("excluded_account_count", len(failedAccountIDs)),
			)
			if wsPinnedFile != nil {
				closeStatus := coderws.StatusTryAgainLater
				var fileRouteErr *service.OpenAIFileRoutingError
				if errors.As(err, &fileRouteErr) && fileRouteErr.Status < 500 {
					closeStatus = coderws.StatusPolicyViolation
				}
				closeOpenAIClientWS(wsConn, closeStatus, err.Error())
				return
			}
			if lastFailoverErr != nil {
				closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
			} else if errors.Is(err, service.ErrGroupModelNotAllowed) {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
				middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
				closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", reqModel))
			} else if errors.Is(err, service.ErrOpenAIVideoReadUnsupported) {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
				closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "Unsupported tool type: video_read")
			} else if errors.Is(err, service.ErrOpenAIAudioVideoUnsupported) {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
				closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "Audio or video input is not supported on this route")
			} else if accountSlotBusySeen {
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "account is busy, please retry later")
			} else if len(failedAccountIDs) == 0 && attemptNativeV2 && errors.Is(err, service.ErrNoAvailableCompactAccounts) {
				markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "no available accounts support remote compaction")
			} else {
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "no available account")
			}
			return
		}
		if selection == nil || selection.Account == nil {
			if lastFailoverErr != nil {
				closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
			} else if accountSlotBusySeen {
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "account is busy, please retry later")
			} else {
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "no available account")
			}
			return
		}

		account := selection.Account
		if deferWSPricingGuard || wsRouteGroupChanged {
			postGuard := h.gatewayService.CheckPreRequestPricingGuard(
				ctx, apiKey, subscription, channelMappingWS, account, reqModel, service.BillingRequestKindToken, "", "",
			)
			if postGuard.Reject {
				releaseRejectedKeyRouteSelection(selection)
				closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, service.BillingPricingUnavailableClientMessage)
				return
			}
		}
		accountMaxConcurrency := account.Concurrency
		if selection.WaitPlan != nil && selection.WaitPlan.MaxConcurrency > 0 {
			accountMaxConcurrency = selection.WaitPlan.MaxConcurrency
		}
		// 终检、准入后绑定与后续 turn 级复核都使用选号结果携带的门（composite
		// 等跨分组调度的门只存在于调度栈局部 ctx）；准入成功后并入连接 ctx。
		admissionCtx := service.ContextWithSelectionProfitGate(ctx, selection)
		accountReleaseFunc := selection.ReleaseFunc
		if selection.Acquired {
			// 调度器已抢槽路径同样终检：选号与抢槽之间账号倍率可能刷新。
			latest, vetoed, reason := h.gatewayService.ProfitControlVetoLatest(admissionCtx, account)
			if vetoed {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				reqLog.Debug("openai.websocket_account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
				if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
					reqLog.Warn("openai.websocket_profit_veto_attempts_exhausted", zap.Int("profit_veto_count", profitVetoCount))
					if lastFailoverErr != nil {
						closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
						return
					}
					closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "no available account")
					return
				}
				continue
			}
			account = latest
			selection.Account = latest
		}
		if !selection.Acquired {
			rotateBusy := func() bool {
				accountSlotBusySeen = true
				if wsPinnedFile != nil {
					closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "pinned file account is busy, please retry later")
					return false
				}
				if _, exists := failedAccountIDs[account.ID]; exists {
					if lastFailoverErr != nil {
						closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
						return false
					}
					closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "account is busy, please retry later")
					return false
				}
				failedAccountIDs[account.ID] = struct{}{}
				if !selection.PreserveStickyBinding() {
					h.gatewayService.ClearStickySession(ctx, apiKey.GroupID, sessionHash)
				}
				reqLog.Info("openai.websocket_account_slot_busy_rotating", zap.Int64("account_id", account.ID))
				return true
			}
			if selection.WaitPlan == nil {
				if rotateBusy() {
					continue
				}
				return
			}
			fastReleaseFunc, fastAcquired, err := h.concurrencyHelper.TryAcquireAccountSlot(
				ctx,
				account.ID,
				selection.WaitPlan.MaxConcurrency,
			)
			if err != nil {
				if openAIAccountSlotErrorShouldRotate(c, err) {
					reqLog.Info("openai.websocket_account_slot_busy", zap.Int64("account_id", account.ID), zap.Error(err))
					if rotateBusy() {
						continue
					}
					return
				}
				reqLog.Warn("openai.websocket_account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				if !service.IsClientContextEnded(ctx, c) && !service.IsClientContextErrorMatch(ctx, c, err) && lastFailoverErr != nil {
					closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
					return
				}
				closeOpenAIClientWS(wsConn, coderws.StatusInternalError, "failed to acquire account concurrency slot")
				return
			}
			if !fastAcquired {
				if rotateBusy() {
					continue
				}
				return
			}
			// 分组利润控制：WS 快速抢槽成功后终检，越线则释放
			// 槽位、排除该账号重新选号，全池耗尽由下一轮选号关闭连接。
			latest, vetoed, reason := h.gatewayService.ProfitControlVetoLatest(admissionCtx, account)
			if vetoed {
				if fastReleaseFunc != nil {
					fastReleaseFunc()
				}
				reqLog.Debug("openai.websocket_account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
				if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
					reqLog.Warn("openai.websocket_profit_veto_attempts_exhausted", zap.Int("profit_veto_count", profitVetoCount))
					if lastFailoverErr != nil {
						closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
						return
					}
					closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "no available account")
					return
				}
				continue
			}
			account = latest
			selection.Account = latest
			accountReleaseFunc = fastReleaseFunc
		}
		// 准入完成：门并入连接 ctx，turn 级复核与 failover 重选共用。
		ctx = admissionCtx
		setWSRequestContextPreservingSlotLease(c, ctx)
		// Account selection starts a fresh upstream attempt. Clear any model
		// captured by the previous failover account before credential lookup.
		setOpsSelectedAccountModel(c, account)
		currentAccountRelease = wrapReleaseOnDone(ctx, accountReleaseFunc)
		if !selection.PreserveStickyBinding() {
			if selection.ProfitGateActive() {
				bindCtx := ctx
				if attemptNativeV2 {
					bindCtx = service.WithOpenAINativeCompactionRequired(bindCtx)
				}
				if err := h.gatewayService.BindStickySessionAfterProfitAdmission(bindCtx, apiKey.GroupID, sessionHash, account.ID); err != nil {
					reqLog.Warn("openai.websocket_bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			} else {
				replaceable := make([]int64, 0, len(failedAccountIDs))
				for id := range failedAccountIDs {
					replaceable = append(replaceable, id)
				}
				if err := h.gatewayService.BindStickySessionUnlessRebound(ctx, apiKey.GroupID, sessionHash, account.ID, replaceable); err != nil {
					reqLog.Warn("openai.websocket_bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}
		}

		service.ClearOpsUpstreamStatusCode(c)
		token, _, err := h.gatewayService.GetRequestCredential(ctx, c, account)
		if err != nil {
			reqLog.Warn("openai.websocket_get_access_token_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			if ctx.Err() != nil {
				return
			}
			var failoverErr *service.UpstreamFailoverError
			if errors.As(err, &failoverErr) {
				if handleWSFailover(account, failoverErr) {
					continue
				}
				return
			}
			closeOpenAIClientWS(wsConn, coderws.StatusInternalError, "failed to get access token")
			return
		}

		reqLog.Debug("openai.websocket_account_selected",
			zap.Int64("account_id", account.ID),
			zap.String("account_name", account.Name),
			zap.String("schedule_layer", scheduleDecision.Layer),
			zap.Int("candidate_count", scheduleDecision.CandidateCount),
		)

		maxReasoningEffort, reasoningEffortMappings, maxReasoningEffortOverLimit, _ := openAIReasoningEffortPolicyForRequest(c, apiKey)
		var requestPayloadHash string
		var turnStartsMu sync.Mutex
		turnStarts := make(map[int]time.Time, 4)
		recordTurnStart := func(turn int, startedAt time.Time) {
			if turn <= 0 || startedAt.IsZero() {
				return
			}
			turnStartsMu.Lock()
			turnStarts[turn] = startedAt
			turnStartsMu.Unlock()
		}
		getTurnStart := func(turn int) time.Time {
			turnStartsMu.Lock()
			startedAt := turnStarts[turn]
			delete(turnStarts, turn)
			turnStartsMu.Unlock()
			return startedAt
		}
		// Passthrough rejects overlapping response.create frames, so one immutable
		// turn-tagged slot preserves the exact mapping used for the in-flight request.
		var turnChannelMapping atomic.Pointer[openAIWSTurnChannelMappingSnapshot]
		turnChannelMapping.Store(&openAIWSTurnChannelMappingSnapshot{turn: 1, mapping: channelMappingWS})
		// turn 级定价：首轮回退到 TurnStarted 的所属 turn 时刻；后续 turn 由
		// BeforeTurn 重新冻结 pricingAt 并按最新门复核当前账号。
		var turnPricing openAIWSTurnPricing
		var turnBillingAPIKeys openAIWSTurnBillingAPIKeys
		attemptInitialTurn := int(nextInitialTurn.Load())
		turnBilling := newOpenAIWSTurnBillingGuardWithCompleted(openAIWSTurnSettlementTimeout, attemptInitialTurn-1)
		turnZeroOutputCaptures := newOpenAIWSTurnZeroOutputCaptures()
		defer turnZeroOutputCaptures.discardAll()
		hooks := &service.OpenAIWSIngressHooks{
			ClientLifecycleContext:      clientLifecycleCtx,
			InitialRequestModel:         reqModel,
			InitialTurnStartedAt:        firstTurnStartedAt,
			InitialTurnNumber:           attemptInitialTurn,
			MaxReasoningEffort:          maxReasoningEffort,
			MaxReasoningEffortOverLimit: maxReasoningEffortOverLimit,
			ReasoningEffortMappings:     reasoningEffortMappings,
			TurnStarted:                 recordTurnStart,
			TurnZeroOutputCapture: func(turn int) *zerooutputdiag.Capture {
				return turnZeroOutputCaptures.ensure(turn, account)
			},
			PrepareTurnPayload: func(turn int, payload []byte, originalModel string) {
				setCyberTurnBody(turn, payload)
				setTurnEstimateModel(turn, originalModel)
			},
			BeforeRequest: func(turn int, payload []byte, originalModel string) ([]byte, error) {
				turnModels := []string{originalModel}
				if turn > 1 {
					turnModels = append(turnModels, requestmodel.FromBodyCandidates("", "application/json", payload)...)
				}
				turnPermissions := service.APIKeyQueueRequestPermissions{Models: turnModels, Capabilities: service.APIKeyQueueCapabilityForbiddenWhenClaudeCodeOnly}
				if service.IsExplicitImageGenerationIntent(nil, "/v1/responses", originalModel, payload) {
					turnPermissions.Capabilities |= service.APIKeyQueueCapabilityImageGeneration
				}
				ctx = service.WithAPIKeyQueueRequestPermissions(ctx, turnPermissions)
				setWSRequestContextPreservingSlotLease(c, turnPreauth.contextForTurn(turn, ctx))
				if err := h.concurrencyHelper.RevalidateTurnAuth(ctx); err != nil {
					return nil, openAIWSUserSlotAcquireError(err)
				}
				c.Set(securityAuditWSTurnContextKey, turn)
				service.BeginOpsStreamTurn(c, turn)
				setCyberTurnBody(turn, payload)
				setTurnEstimateModel(turn, originalModel)
				if h.grokModerationSessionBlocked(c, apiKey, firstMessage) || h.grokModerationSessionBlocked(c, apiKey, payload) {
					return nil, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, service.GrokModerationRefusalMessage(), nil)
				}
				// 连接级 cyber session gate 也在 BeforeRequest 先执行，使 native 与
				// passthrough ingress 都能在 BeforeTurn 及上游写入前无副作用地拒绝。
				// BeforeTurn 中保留同一检查作为防御式兜底。
				if cyberBlockedThisConn {
					return nil, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, cyberSessionBlockedClientMsg, nil)
				}
				model := strings.TrimSpace(originalModel)
				if model == "" {
					model = strings.TrimSpace(gjson.GetBytes(payload, "model").String())
				}
				if model == "" {
					model = reqModel
				}
				if len(model) > service.MaxGatewayModelNameLength {
					return nil, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, service.ErrModelNameTooLong.Error(), service.ErrModelNameTooLong)
				}
				if turn == 1 {
					return payload, nil
				}
				if !service.ValidJSONBytes(payload) {
					return nil, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "invalid websocket request payload", errors.New("invalid json"))
				}
				if field, conflict := openAIWSConflictingFrameField(payload); conflict {
					wrapped := error(nil)
					if field == "model" {
						wrapped = service.ErrDuplicateModelField
					}
					return nil, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, duplicateWSFrameFieldMessage(field), wrapped)
				}
				turnPrevRespID := strings.TrimSpace(gjson.GetBytes(payload, "previous_response_id").String())
				turnPinnedFile, turnPinnedErr := h.gatewayService.ResolveOpenAIRequestPinnedFile(
					ctx, apiKey, subject.UserID, payload, false, turnPrevRespID,
				)
				if turnPinnedErr != nil {
					closeStatus := coderws.StatusPolicyViolation
					var fileRouteErr *service.OpenAIFileRoutingError
					if errors.As(turnPinnedErr, &fileRouteErr) && fileRouteErr.Status >= 500 {
						closeStatus = coderws.StatusTryAgainLater
					}
					return nil, service.NewOpenAIWSClientCloseError(closeStatus, turnPinnedErr.Error(), turnPinnedErr)
				}
				if turnPinnedFile != nil && turnPinnedFile.IsGatewayStaged {
					stagedErr := service.NewOpenAIStagedFileUnsupportedEndpointError("Responses WebSocket API")
					writeOpenAIWSInvalidRequestError(ctx, wsConn, stagedErr.Code, stagedErr.Message)
					return nil, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, stagedErr.Message, stagedErr)
				}
				if turnPinnedFile != nil && turnPinnedFile.AccountID != account.ID {
					return nil, service.NewOpenAIWSClientCloseError(
						coderws.StatusPolicyViolation,
						"referenced file_id belongs to a different upstream account than this WebSocket session",
						service.ErrOpenAIFileCrossAccountConflict,
					)
				}
				// 分组级模型白名单：后续 turn 同样校验客户端模型（省略 model 时
				// 沿用会话实际生效模型，含 session.update 轮换后的模型），不通过
				// 则关闭整条连接，与推理强度 deny 一致。实际生效模型始终参与校验；
				// 帧内重复 model 键/大小写变体/嵌套 session.model 额外逐一校验，
				// 防止候选集非空时掩盖被轮换掉的禁用模型。
				candidates := append([]string{model}, requestmodel.FromBodyCandidates("", "application/json", payload)...)
				if blocked := blockedModelAllowlistCandidate(apiKey.Group, candidates); blocked != "" {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
					return nil, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", blocked), nil)
				}
				if decision := h.checkSecurityAuditStage(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, model, payload, "subsequent_turn"); decision != nil && !decision.AllowNextStage {
					writeSecurityAuditWSError(ctx, wsConn, decision)
					return nil, service.NewOpenAIWSClientCloseError(securityAuditWSCloseStatus(decision), securityAuditWSCloseReason(decision), nil)
				}
				if service.IsExplicitImageGenerationIntent(nil, "/v1/responses", model, payload) &&
					!service.GroupAllowsImageGenerationLatest(ctx, apiKey.Group) {
					return nil, service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, service.ImageGenerationPermissionMessage(), nil)
				}
				effectiveModel := model
				if snap := turnChannelMapping.Load(); snap != nil && snap.turn == turn && strings.TrimSpace(snap.mapping.MappedModel) != "" {
					effectiveModel = strings.TrimSpace(snap.mapping.MappedModel)
				} else if strings.EqualFold(model, reqModel) && channelMappingWS.Mapped && strings.TrimSpace(channelMappingWS.MappedModel) != "" {
					effectiveModel = strings.TrimSpace(channelMappingWS.MappedModel)
				} else if mapping := resolveChannelMappingPtr(ctx, h.gatewayService, apiKey.GroupID, model); mapping.Mapped && strings.TrimSpace(mapping.MappedModel) != "" {
					effectiveModel = strings.TrimSpace(mapping.MappedModel)
				}
				payload = service.RewriteDeepSeekCallIDsForAccount(account, payload, effectiveModel)
				return payload, nil
			},
			BeforeUpstreamFailure: func(turn int, payload []byte, forwardErr error, _ bool) error {
				turnBody := readCyberTurnBody(turn)
				if len(turnBody) == 0 {
					turnBody = firstMessage
				}
				globalIPBlacklist := service.IsGlobalIPBlacklistResponse(payload) || service.IsGlobalIPBlacklistRejection(forwardErr)
				grokRefusal := service.IsGrokModerationRefusalFailure(account.Platform, payload, forwardErr)
				if globalIPBlacklist && (account.Platform != service.PlatformGrok || grokRefusal) {
					blockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
					defer cancel()
					h.gatewayService.BlockGlobalIPBlacklistSession(blockCtx, c, apiKey, turnBody)
					if grokRefusal {
						markGrokRefusedTurn(turn)
					} else {
						markGrokIPBlacklistTurn(turn)
					}
					return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, service.GlobalIPBlacklistSessionBlockedMessage(), forwardErr)
				}
				if grokRefusal {
					blockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
					defer cancel()
					h.gatewayService.BlockGrokModerationRefusedRequest(blockCtx, c, apiKey, turnBody)
					markGrokRefusedTurn(turn)
					return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, service.GrokModerationRefusalMessage(), forwardErr)
				}
				return nil
			},
			MapRequestModel: func(turn int, originalModel string) (string, error) {
				model := strings.TrimSpace(originalModel)
				if model == "" {
					model = reqModel
				}
				setOpsRequestContext(c, model, true)
				mapping := resolveChannelMappingPtr(ctx, h.gatewayService, apiKey.GroupID, model)
				turnKey := turnBillingAPIKeys.forTurn(turn, apiKey)
				if turnKey != nil && turnKey.Group != nil && strings.TrimSpace(mapping.MappedModel) != "" && turnKey.Group.IsModelDisabledBySubsite(mapping.MappedModel) {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
					return "", service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", model), nil)
				}
				freshAccount, freshOK := h.gatewayService.RefreshSchedulerAccountFreshness(ctx, account, mapping.MappedModel)
				if !freshOK {
					return "", service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "account is no longer schedulable for this model, please reconnect", nil)
				}
				account = freshAccount
				selection.Account = freshAccount
				if freshAccount.Concurrency > 0 {
					accountMaxConcurrency = freshAccount.Concurrency
				}
				mappedModelUnchanged := false
				if previous := turnChannelMapping.Load(); previous != nil && previous.turn < turn {
					mappedModelUnchanged = strings.TrimSpace(previous.mapping.MappedModel) == strings.TrimSpace(mapping.MappedModel)
				}
				if turn > 1 && !mappedModelUnchanged && !account.IsModelSupported(model) && !account.IsModelSupported(mapping.MappedModel) {
					return "", newOpenAIWSUnsupportedModelSwitchError(mapping.MappedModel)
				}
				turnChannelMapping.Store(&openAIWSTurnChannelMappingSnapshot{turn: turn, mapping: mapping})
				return mapping.MappedModel, nil
			},
			BeforeTurn: func(turn int) error {
				return turnBilling.BeforeTurn(ctx, turn, func(turnCtx context.Context) error {
					turnCap := turnZeroOutputCaptures.ensure(turn, account)
					if turn > 1 {
						ctx = h.gatewayService.RefreshSchedulerRequestContext(ctx)
						if turnCap != nil {
							setWSRequestContextPreservingSlotLease(c, zerooutputdiag.WithCapture(ctx, turnCap))
						} else {
							setWSRequestContextPreservingSlotLease(c, ctx)
						}
						turnCtx = ctx
					}
					turnBillingCtx, turnKey, keyErr := turnBillingAPIKeys.begin(turnCtx, h.apiKeyService, turn, apiKey)
					if keyErr != nil {
						reqLog.Info("openai.websocket_turn_api_key_check_failed",
							zap.Int("turn", turn),
							zap.Error(keyErr),
						)
						closeStatus, closeReason := openAIWSAPIKeyCloseStatusAndReason(keyErr)
						return service.NewOpenAIWSClientCloseError(closeStatus, closeReason, keyErr)
					}
					turnUser := turnKey.User
					if turnUser == nil {
						turnUser = apiKey.User
					}
					if turn > 1 {
						var soErr error
						var resolveSnap func(context.Context, *service.APIKey) *service.SubsiteSelfOperatedSnapshot
						if h.apiKeyService != nil {
							resolveSnap = h.apiKeyService.ResolveSelfOperatedSnapshot
						} else if h.gatewayService != nil {
							resolveSnap = func(c context.Context, k *service.APIKey) *service.SubsiteSelfOperatedSnapshot {
								if k == nil {
									return nil
								}
								return h.gatewayService.ResolveSelfOperatedSnapshot(c, k, k.Group)
							}
						}
						ctx, turnBillingCtx, soErr = resolveOpenAIWSTurnSelfOperatedContextWithResolver(ctx, turnBillingCtx, turnKey, resolveSnap)
						if soErr != nil {
							return soErr
						}
						if turnCap != nil {
							setWSRequestContextPreservingSlotLease(c, zerooutputdiag.WithCapture(ctx, turnCap))
						} else {
							setWSRequestContextPreservingSlotLease(c, ctx)
						}
					}
					turnBody := readCyberTurnBody(turn)
					if len(turnBody) == 0 && (turn == 1 || turn == attemptInitialTurn) {
						turnBody = wsAttemptMessage
					}
					turnModel := openAIWSTurnEstimateModel(turnBody, readTurnEstimateModel(turn, reqModel))
					if turnKey != nil && turnKey.Group != nil {
						turnCandidates := append([]string{turnModel}, requestmodel.FromBodyCandidates("", "application/json", turnBody)...)
						if blocked := blockedModelAllowlistCandidate(turnKey.Group, turnCandidates); blocked != "" {
							service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
							middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
							return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", blocked), nil)
						}
						if snap := turnChannelMapping.Load(); snap != nil && snap.turn == turn && snap.mapping.Mapped && strings.TrimSpace(snap.mapping.MappedModel) != "" && turnKey.Group.IsModelDisabledBySubsite(snap.mapping.MappedModel) {
							service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
							middleware2.MarkIngressRejected(c, middleware2.IngressRejectModelNotAllowed)
							return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", turnModel), nil)
						}
					}
					if turn > 1 {
						if permission := service.APIKeyQueueImagePermissionFromContext(ctx); permission != nil && turnKey != nil && turnKey.Group != nil {
							permission.Set(service.GroupAllowsImageGeneration(turnKey.Group))
						}
					}
					turnImageIntent := service.IsExplicitImageGenerationIntent(nil, "/v1/responses", turnModel, turnBody)
					if !turnImageIntent {
						if snap := turnChannelMapping.Load(); snap != nil && snap.turn == turn && snap.mapping.Mapped {
							turnImageIntent = service.IsExplicitImageGenerationIntent(nil, "/v1/responses", snap.mapping.MappedModel, nil)
						}
					}
					if turnImageIntent && !service.GroupAllowsImageGeneration(turnKey.Group) {
						return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, service.ImageGenerationPermissionMessage(), nil)
					}
					var pendingTurnUserRelease func()
					committedTurnUserSlot := false
					defer func() {
						if !committedTurnUserSlot && pendingTurnUserRelease != nil {
							pendingTurnUserRelease()
						}
					}()
					if turn > 1 {
						turnPermissions := service.APIKeyQueueRequestPermissions{Models: []string{turnModel}, Capabilities: service.APIKeyQueueCapabilityForbiddenWhenClaudeCodeOnly}
						if service.IsExplicitImageGenerationIntent(nil, "/v1/responses", turnModel, turnBody) {
							turnPermissions.Capabilities |= service.APIKeyQueueCapabilityImageGeneration
						}
						ctx = service.WithAPIKeyQueueRequestPermissions(ctx, turnPermissions)
						if turnCap != nil {
							setWSRequestContextPreservingSlotLease(c, zerooutputdiag.WithCapture(ctx, turnCap))
						} else {
							setWSRequestContextPreservingSlotLease(c, ctx)
						}
						// 防御式清理：避免异常路径下旧槽位覆盖导致泄漏。
						releaseTurnSlots()
						// Dekker 屏障：非首轮 turn 必须先重新抢占用户并发槽位，再检查余额与互斥栅栏，
						// 避免与并发钱包扣款形成无互斥空窗；若后续任何校验拒绝，defer 会立即归还槽位。
						turnUserConcurrency := subject.Concurrency
						if turnUser != nil && turnUser.Concurrency > 0 {
							turnUserConcurrency = turnUser.Concurrency
						}
						userReleaseFunc, userAcquired, err := h.acquireOpenAIWSUserSlotWithLimit(c, subject.UserID, turnUserConcurrency, turnKey.ID, turnKey.ConcurrencyLimit)
						if err != nil {
							return openAIWSUserSlotAcquireError(err)
						}
						if !userAcquired {
							return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "too many concurrent requests, please retry later", nil)
						}
						if userReleaseFunc != nil {
							pendingTurnUserRelease = sync.OnceFunc(userReleaseFunc)
						}
						if err := h.billingCacheService.CheckBillingEligibility(
							turnBillingCtx,
							turnUser,
							turnKey,
							turnKey.Group,
							subscription,
							service.QuotaPlatform(turnBillingCtx, turnKey),
						); err != nil {
							reqLog.Info("openai.websocket_turn_billing_eligibility_check_failed",
								zap.Int("turn", turn),
								zap.Error(err),
							)
							return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "billing check failed", err)
						}
					}
					turnPricingMapping := channelMappingWS
					if snap := turnChannelMapping.Load(); snap != nil && snap.turn == turn {
						turnPricingMapping = snap.mapping
					} else if turn > 1 && turnKey != nil {
						turnPricingMapping = resolveChannelMappingPtr(turnBillingCtx, h.gatewayService, turnKey.GroupID, turnModel)
					}
					turnPricingKind := service.BillingRequestKindToken
					if turnImageIntent {
						turnPricingKind = service.BillingRequestKindImage
					}
					if turnPricingGuard := h.gatewayService.CheckPreRequestPricingGuard(
						turnBillingCtx, turnKey, subscription, turnPricingMapping, account, turnModel, turnPricingKind, "", "",
					); turnPricingGuard.Reject {
						return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, service.BillingPricingUnavailableClientMessage, nil)
					}
					reservedInflightThisCall := false
					if turn > 1 || !turnInflight.has(turn) {
						inflightCtx, inflightDone, inflightErr := reserveInflightBalanceCtx(
							turnBillingCtx,
							h.billingCacheService,
							h.gatewayService,
							turnKey,
							subscription,
							tokenInflightEstimate(nil, turnModel, turnBody),
						)
						if inflightErr != nil {
							reqLog.Info("openai.websocket_turn_inflight_reservation_failed",
								zap.Int("turn", turn),
								zap.Error(inflightErr),
							)
							return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "billing check failed", inflightErr)
						}
						turnInflight.set(turn, inflightCtx, inflightDone)
						reservedInflightThisCall = true
					}
					reservedPreauthThisCall := false
					releaseReservedOnErr := func() {
						if reservedPreauthThisCall {
							turnPreauth.refund(reqLog, turn)
						}
						if reservedInflightThisCall {
							turnInflight.release(turn)
						}
					}
					if turn > 1 {
						freshAccount, freshOK := h.gatewayService.RefreshSchedulerAccountFreshness(ctx, account, "")
						if !freshOK {
							releaseReservedOnErr()
							return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "account is no longer schedulable, please reconnect", nil)
						}
						account = freshAccount
						selection.Account = freshAccount
						if freshAccount.Concurrency > 0 {
							accountMaxConcurrency = freshAccount.Concurrency
						}
					}
					// turn==1 的会话屏蔽已由握手层检查覆盖；连接内 flag 只拦截后续 turn。
					if cyberBlockedThisConn {
						releaseReservedOnErr()
						return service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, cyberSessionBlockedClientMsg, nil)
					}
					// 长连接跨峰谷/倍率刷新防护：每个 turn 按当前时刻重装门并复核
					// 当前账号，越线即要求客户端重连重选（连接绑定单一上游账号，
					// 无法中途换号）。本 turn 的准入与计费共用同一 pricingAt。
					turnPriceCtx, turnAt := h.gatewayService.WithOpenAITurnPricingContext(turnBillingCtx, turnKey.GroupID)
					if _, vetoed, reason := h.gatewayService.ProfitControlVetoLatest(turnPriceCtx, account); vetoed {
						releaseReservedOnErr()
						reqLog.Info("openai.websocket_turn_profit_vetoed",
							zap.Int("turn", turn),
							zap.Int64("account_id", account.ID),
							zap.String("reason", reason))
						return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "account is no longer eligible for this connection, please reconnect", nil)
					}
					if turn > 1 {
						turnNativeV2 := service.HasCompactionTriggerInInput(turnBody)
						if turnNativeV2 && account.IsOpenAI() && !account.AllowsOpenAICompact() {
							if !selection.PreserveStickyBinding() {
								h.gatewayService.ClearStickySession(turnPriceCtx, turnKey.GroupID, sessionHash)
							}
							releaseReservedOnErr()
							reqLog.Info("openai.websocket_turn_compact_unsupported_reconnect",
								zap.Int("turn", turn),
								zap.Int64("account_id", account.ID),
							)
							return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "account does not support remote compaction, please reconnect", nil)
						}
						turnRequiredCapability := requiredCapability
						if (turnImageIntent || turnNativeV2) && (requestPlatform == service.PlatformOpenAI || account.IsOpenAI()) {
							turnRequiredCapability = service.OpenAIEndpointCapabilityResponses
						}
						rebindCtx := turnPriceCtx
						if turnNativeV2 {
							rebindCtx = service.WithOpenAINativeCompactionRequired(rebindCtx)
						}
						if movedAccountID, shouldReconnect := h.gatewayService.CheckOpenAIWSHTTPBridgeStickyRebind(
							rebindCtx,
							turnKey.GroupID,
							requestPlatform,
							sessionHash,
							account,
							turnModel,
							failedAccountIDs,
							requiredTransport,
							turnRequiredCapability,
						); shouldReconnect {
							releaseReservedOnErr()
							reqLog.Info("openai.websocket_http_bridge_sticky_rebind_reconnect",
								zap.Int("turn", turn),
								zap.Int64("account_id", account.ID),
								zap.Int64("sticky_account_id", movedAccountID),
							)
							return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "sticky session moved to another account, please reconnect", nil)
						}
					}
					turnPricing.freeze(turnAt)
					if turn > 1 || !turnPreauth.has(turn) {
						turnPreauthMapping := resolveChannelMappingPtr(turnBillingCtx, h.gatewayService, turnKey.GroupID, turnModel)
						turnPreauthBody := openAIModelMappedBody(turnBody, turnPreauthMapping.Mapped, turnPreauthMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
						turnPreauthReqID := turnPreauth.nextRequestID(turn)
						turnGuard, preauthErr := preauthorizeTextGatewayRequestWithID(
							withFixedKeyRouteForPreauthorization(turnPriceCtx, turnKey),
							turnPreauthReqID,
							h.balancePreauthorizer,
							h.gatewayService,
							turnKey,
							subscription,
							turnPreauthBody,
							service.BalancePreauthorizationBillingModel(turnModel, turnPreauthMapping),
							turnAt,
							gjson.GetBytes(turnPreauthBody, "service_tier").String(),
						)
						if preauthErr != nil {
							releaseReservedOnErr()
							reqLog.Info("openai.websocket_turn_preauthorization_failed",
								zap.Int("turn", turn),
								zap.Error(preauthErr),
							)
							closeStatus, closeReason := openAIWSPreauthorizationCloseStatusAndReason(preauthErr)
							return service.NewOpenAIWSClientCloseError(closeStatus, closeReason, preauthErr)
						}
						if turnGuard != nil {
							turnPreauth.set(reqLog, turn, turnGuard)
							reservedPreauthThisCall = true
						}
					}
					if turn == 1 {
						c.Request = c.Request.WithContext(turnPreauth.contextForTurn(turn, c.Request.Context()))
						return nil
					}
					c.Request = c.Request.WithContext(turnPreauth.contextForTurn(turn, c.Request.Context()))
					accountReleaseFunc, accountAcquired, err := h.concurrencyHelper.TryAcquireAccountSlot(c.Request.Context(), account.ID, accountMaxConcurrency)
					if err != nil {
						releaseReservedOnErr()
						return service.NewOpenAIWSClientCloseError(coderws.StatusInternalError, "failed to acquire account concurrency slot", err)
					}
					if !accountAcquired {
						releaseReservedOnErr()
						return service.NewOpenAIWSClientCloseError(coderws.StatusTryAgainLater, "account is busy, please retry later", nil)
					}
					currentUserRelease = wrapDeferredWSUserRelease(c, pendingTurnUserRelease)
					committedTurnUserSlot = true
					currentAccountRelease = wrapReleaseOnDone(ctx, accountReleaseFunc)
					return nil
				})
			},
			AfterTurn: func(turn int, result *service.OpenAIForwardResult, turnErr error) {
				turnZOCap := turnZeroOutputCaptures.take(turn)
				var settleTurn func(context.Context) error
				defer func() {
					if err := turnBilling.FinishTurnWithCleanup(ctx, turn, settleTurn, func() {
						if turnZOCap != nil {
							turnZOCap.Discard()
						}
						turnPreauth.refund(reqLog, turn)
						turnInflight.release(turn)
						releaseTurnSlots()
					}); err != nil {
						reqLog.Error("openai.websocket_turn_billing_failed",
							zap.Int("turn", turn),
							zap.Error(err),
						)
					}
				}()
				turnStart := getTurnStart(turn)
				cyberBlockBody := takeCyberTurnBody(turn)
				// 每次 attempt 都清 cyber mark；failover 链结束前保留 recorded guard，
				// 避免同一逻辑 turn 换号后重复落风控。CyberBlocked 必须在 submit 前
				// 同步预捕获（task 闭包由 worker 池异步执行，届时 mark 已清除）。
				defer func() {
					clearCyberPolicyAttemptState(c, !cyberBlockPendingAfterFailover)
				}()
				if takeGrokIPBlacklistTurn(turn) {
					return
				}
				turnRequestedModel := reqModel
				turnUpstreamModel := ""
				if result != nil && turn > 1 {
					if model := strings.TrimSpace(result.Model); model != "" {
						turnRequestedModel = model
					}
				}
				grokRefused := takeGrokRefusedTurn(turn)
				if grokRefused {
					result = service.PrepareGrokModerationRefusalOpenAIResult(
						result, turnRequestedModel, service.GrokModerationRefusalBilledCost(apiKey.Group))
					result.Stream = true
					result.OpenAIWSMode = true
					turnErr = nil
				}
				if result != nil {
					turnUpstreamModel = strings.TrimSpace(result.UpstreamModel)
				}
				var turnMapping service.ChannelMappingResult
				if snapshot := turnChannelMapping.Load(); snapshot != nil && snapshot.turn == turn {
					turnMapping = snapshot.mapping
				} else {
					turnMapping = resolveChannelMappingPtr(ctx, h.gatewayService, apiKey.GroupID, turnRequestedModel)
				}
				if turnUpstreamModel == "" {
					turnUpstreamModel = turnRequestedModel
				}
				turnUsageFields := turnMapping.ToUsageFields(turnRequestedModel, turnUpstreamModel)
				cyberMarked := service.GetOpsCyberPolicy(c) != nil
				h.recordCyberPolicyIfMarked(c, apiKey, account, subscription, turnRequestedModel, shouldRecordStandaloneCyberUsage(turnErr, result != nil), cyberBlockBody, cyberBlockBody, turnUsageFields, requestPayloadHash)
				if !cyberMarked && service.GetOpsOpenAISafety(c) != nil {
					if isUpstreamFailoverError(turnErr) {
						service.ClearOpsOpenAISafety(c)
					} else {
						h.recordOpenAISafetyIfMarked(c, apiKey, account, turnRequestedModel, cyberBlockBody)
					}
				}
				cyberBlockedThisConn, cyberBlockPendingAfterFailover = advanceOpenAIWSCyberBlockState(
					cyberBlockedThisConn,
					cyberBlockPendingAfterFailover,
					cyberMarked,
					turnErr,
				)
				if turnErr != nil {
					balanceHoldAborted := service.IsBalanceHoldTopUpError(turnErr)
					if !balanceHoldAborted {
						h.gatewayService.InvalidateUpstreamAffinity(ctx, c, apiKey.GroupID, sessionHash, account, turnErr)
					}
					clientDisconnectedWithResult := result != nil && result.ClientDisconnect
					balanceAbortedWithResult := result != nil && balanceHoldAborted
					if !clientDisconnectedWithResult && !balanceAbortedWithResult && (result == nil || result.ImageCount <= 0 && !openAIWSTurnSilenceFailure(result, turnErr)) {
						return
					}
					switch {
					case balanceAbortedWithResult:
						reqLog.Warn("openai.websocket_balance_hold_topup_aborted",
							zap.Int64("account_id", account.ID),
							zap.Int("turn", turn),
							zap.Error(turnErr),
						)
					case clientDisconnectedWithResult:
						reqLog.Info("openai.websocket_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Error(turnErr),
						)
					default:
						reqLog.Warn("openai.websocket_partial_error_with_image_result",
							zap.Int64("account_id", account.ID),
							zap.Int("image_count", result.ImageCount),
							zap.Error(turnErr),
						)
					}
				}
				if result == nil {
					return
				}
				if turnErr == nil {
					h.gatewayService.SettleRouteGroupForwardResult(ctx, c, apiKey, turnRequestedModel, result, cyberMarked)
					// Prepare a clean attempt outcome scope for the next turn on this WS connection.
					service.ResetActiveRouteAttemptOutcome(ctx)
					nextTurn := int64(turn + 1)
					for {
						cur := nextInitialTurn.Load()
						if nextTurn <= cur || nextInitialTurn.CompareAndSwap(cur, nextTurn) {
							break
						}
					}
				}
				result.BillingModel = openAIWSTurnBillingModel(result, turnMapping, turnRequestedModel, turnUpstreamModel)
				reqLog.Debug("openai.websocket_turn_billing",
					zap.Int("turn", turn),
					zap.String("turn_requested_model", turnRequestedModel),
					zap.String("turn_upstream_model", turnUpstreamModel),
					zap.String("billing_model", result.BillingModel),
				)
				// 排除 spark 影子:其 codex_* 仅由 QueryUsage(/wham/usage bengalfox)更新(外审第7轮 P1)。
				if account.Type == service.AccountTypeOAuth && !account.IsShadow() {
					h.gatewayService.UpdateCodexUsageSnapshotFromHeaders(ctx, account.ID, result.ResponseHeaders)
				}
				scheduleModel := turnUpstreamModel
				if scheduleModel == "" {
					scheduleModel = turnRequestedModel
				}
				if !openAIWSTurnSilenceFailure(result, turnErr) && !service.IsBalanceHoldTopUpError(turnErr) && (turnErr == nil || !result.ClientDisconnect) {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, scheduleModel, openAIForwardSucceededForScheduling(result), result.FirstTokenMs)
				}
				inboundEndpoint := GetInboundEndpoint(c)
				upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, result)
				quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
				sessionID := service.ExtractClientSessionID(c)
				turnRecordPricingAt := turnPricing.currentOr(turnStart)
				turnBillingAPIKey := turnBillingAPIKeys.forTurn(turn, apiKey)
				turnBillingUser := turnBillingAPIKey.User
				if turnBillingUser == nil {
					turnBillingUser = apiKey.User
				}
				turnInflightCtx := turnInflight.contextForTurn(turn, ctx)
				if turnZOCap != nil {
					if result != nil && result.Usage.OutputTokens > 0 {
						turnZOCap.DiscardBuffers()
					}
					if snap := turnZOCap.Snapshot(0, false); snap != nil {
						turnInflightCtx = zerooutputdiag.WithSnapshot(turnInflightCtx, snap)
					}
					turnZOCap.Discard()
					turnZOCap = nil
				}
				turnPreauthCtx := turnPreauth.contextForTurn(turn, ctx)
				cyberBlocked := service.GetOpsCyberPolicy(c) != nil
				nativeV2 := service.HasCompactionTriggerInInput(cyberBlockBody)
				settleTurn = func(settleCtx context.Context) error {
					var billingErr error
					task := service.UsageRecordTask(func(taskCtx context.Context) {
						billingErr = h.gatewayService.RecordUsage(taskCtx, &service.OpenAIRecordUsageInput{
							Result:             result,
							APIKey:             turnBillingAPIKey,
							User:               turnBillingUser,
							Account:            account,
							Subscription:       subscription,
							InboundEndpoint:    inboundEndpoint,
							UpstreamEndpoint:   upstreamEndpoint,
							UserAgent:          userAgent,
							IPAddress:          clientIP,
							RequestPayloadHash: requestPayloadHash,
							APIKeyService:      h.apiKeyService,
							QuotaPlatform:      quotaPlatform,
							SessionID:          sessionID,
							ChannelUsageFields: turnUsageFields,
							NativeCompactionV2: nativeV2,
							PricingAt:          turnRecordPricingAt,
							CyberBlocked:       cyberBlocked,
						})
						if billingErr == nil && subscription != nil && apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
							billingErr = h.billingCacheService.InvalidateSubscription(taskCtx, turnBillingUser.ID, apiKey.Group.ID)
						}
					})
					var transferred bool
					task, transferred = transferBalancePreauthorizationUsageTask(turnPreauthCtx, task)
					if !transferred {
						return errDuplicateBalancePreauthorizationUsageTask
					}
					task, _ = wrapUsageRecordTaskContext(service.WithRouteHealthOutcomeSkipped(turnInflightCtx), task)
					task(settleCtx)
					return billingErr
				}
			},
		}

		wsFirstMessage := wsAttemptMessage
		firstTurnModel := reqModel
		if channelMappingWS.Mapped && strings.TrimSpace(channelMappingWS.MappedModel) != "" {
			firstTurnModel = strings.TrimSpace(channelMappingWS.MappedModel)
		}
		wsFirstMessage = service.RewriteDeepSeekCallIDsForAccount(account, wsFirstMessage, firstTurnModel)
		// 切组/会话失配防护：previous_response_id 未在当前分组命中粘连账号（StickyPreviousHit=false），
		// 说明该会话链不属于本次调度到的账号，原样转发会触发上游会话链鉴权失败（“鉴权失败，请检查 API Key”）。
		// 故剥离首包里的 previous_response_id，改用首包内 input 重建上下文；带 function_call_output 的
		// 工具续链无法重建，保持原样。仅作用于首轮首包，后续 turn 的续链由 WS 转发层既有逻辑处理。
		if previousResponseID != "" && !scheduleDecision.StickyPreviousHit && previousResponseCanMove {
			wsFirstMessage = service.RemovePreviousResponseIDFromBody(wsFirstMessage)
			reqLog.Debug("openai.websocket_previous_response_id_stripped_cross_group",
				zap.Int64("account_id", account.ID),
				zap.String("schedule_layer", scheduleDecision.Layer),
			)
		}

		// WebSocket 首包可能很大，hash 必须在 hooks 外算成字符串，避免 AfterTurn 闭包保活请求体。
		requestPayloadHash = service.HashUsageRequestPayload(wsFirstMessage)
		if preemptCtx, cleanupPreempt, armed := h.gatewayService.BeginOpenAIWSIngressSessionPreemptionWithClient(ctx, c, account, wsFirstMessage, wsConn); armed {
			ctx = preemptCtx
			defer cleanupPreempt()
		}

		for {
			// Each proxy attempt starts at attemptInitialTurn, and wsFirstMessage may
			// carry a failover continuation payload rather than the initial frame.
			resetCyberTurnBodies(attemptInitialTurn, wsFirstMessage)
			turn1Cap := turnZeroOutputCaptures.reset(attemptInitialTurn, account)
			proxyCallCtx := preserveDeferredUserSlotRelease(
				zerooutputdiag.WithCapture(turnPreauth.contextForTurn(attemptInitialTurn, ctx), turn1Cap),
				c.Request.Context(),
			)
			c.Request = c.Request.WithContext(proxyCallCtx)
			err := h.gatewayService.ProxyResponsesWebSocketFromClient(proxyCallCtx, c, wsConn, account, token, wsFirstMessage, hooks)
			if err == nil {
				reqLog.Info("openai.websocket_ingress_closed", zap.Int64("account_id", account.ID))
				return
			}
			if service.IsOpenAIWSSessionPreemptedError(err) {
				// 关闭帧已由抢占登记在取消前发给本连接，这里只记录并释放。
				reqLog.Info("openai.websocket_ingress_preempted", zap.Int64("account_id", account.ID))
				return
			}
			var failoverErr *service.UpstreamFailoverError
			if errors.As(err, &failoverErr) {
				retryPayload, retryCurrentTurn := service.OpenAIWSCurrentTurnRetryPayload(err)
				nextAttemptMessage, retrySafe := openAIWSNextAttemptMessage(wsAttemptMessage, retryPayload, retryCurrentTurn)
				if !retrySafe {
					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					closeOpenAIWSFailoverExhausted(c, wsConn, lastFailoverErr)
					return
				}
				wsAttemptMessage = nextAttemptMessage
				budget.updateForBodySize(len(wsAttemptMessage))
				if retryCurrentTurn {
					previousResponseID = ""
					if nextInitialTurn.Load() < 2 {
						nextInitialTurn.Store(2)
					}
					reqLog.Warn("openai.websocket_current_turn_failover_retry",
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.Int("retry_payload_bytes", len(retryPayload)),
					)
				}
				replayTurn := int(nextInitialTurn.Load())
				if replayTurn > 1 {
					turnPreauth.refund(reqLog, replayTurn)
					turnInflight.release(replayTurn)
				} else {
					if !turnInflight.has(1) {
						// Preserve Turn 1's inflight reservation across failover (including
						// failover to a passthrough account that does not re-run BeforeTurn(1)).
						inflightCtx, inflightDone, inflightErr := reserveInflightBalanceCtx(
							ctx,
							h.billingCacheService,
							h.gatewayService,
							apiKey,
							subscription,
							tokenInflightEstimate(c, reqModel, wsAttemptMessage),
						)
						if inflightErr != nil {
							reqLog.Info("openai.websocket_turn1_failover_inflight_reservation_failed", zap.Error(inflightErr))
							closeOpenAIClientWS(wsConn, coderws.StatusPolicyViolation, "billing check failed")
							return
						}
						turnInflight.set(1, inflightCtx, inflightDone)
					}
					if !turnPreauth.has(1) {
						replayPreauthReqID := turnPreauth.nextRequestID(1)
						replayPreauthBody := openAIModelMappedBody(wsAttemptMessage, channelMappingWS.Mapped, channelMappingWS.MappedModel, h.gatewayService.ReplaceModelInBody)
						replayGuard, replayPreauthErr := preauthorizeTextGatewayRequestWithID(
							withFixedKeyRouteForPreauthorization(ctx, apiKey),
							replayPreauthReqID,
							h.balancePreauthorizer,
							h.gatewayService,
							apiKey,
							subscription,
							replayPreauthBody,
							service.BalancePreauthorizationBillingModel(reqModel, channelMappingWS),
							wsPricingAt,
							gjson.GetBytes(replayPreauthBody, "service_tier").String(),
						)
						if replayPreauthErr != nil {
							reqLog.Info("openai.websocket_turn1_failover_preauthorization_failed", zap.Error(replayPreauthErr))
							closeStatus, closeReason := openAIWSPreauthorizationCloseStatusAndReason(replayPreauthErr)
							closeOpenAIClientWS(wsConn, closeStatus, closeReason)
							return
						}
						turn1Guard = replayGuard
						turn1PreauthReqID = replayPreauthReqID
						if replayGuard != nil {
							turnPreauth.set(reqLog, 1, replayGuard)
							c.Request = c.Request.WithContext(turnPreauth.contextForTurn(1, c.Request.Context()))
						}
					}
				}
				if waitForWSSameAccountRetry(account, failoverErr) {
					if !ensureUserSlotHeld() {
						return
					}
					if currentAccountRelease == nil {
						accountRelease, acquired, acquireErr := h.concurrencyHelper.TryAcquireAccountSlot(ctx, account.ID, accountMaxConcurrency)
						if acquireErr != nil || !acquired {
							reqLog.Warn("openai.websocket_same_account_retry_slot_unavailable",
								zap.Int64("account_id", account.ID),
								zap.Error(acquireErr),
							)
							closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "account is busy, please retry later")
							return
						}
						currentAccountRelease = wrapReleaseOnDone(ctx, accountRelease)
					}
					attemptInitialTurn = replayTurn
					hooks.InitialTurnNumber = replayTurn
					turnBilling = newOpenAIWSTurnBillingGuardWithCompleted(openAIWSTurnSettlementTimeout, replayTurn-1)
					retryModel := strings.TrimSpace(gjson.GetBytes(wsAttemptMessage, "model").String())
					if retryModel == "" {
						retryModel = reqModel
					}
					if strings.EqualFold(retryModel, reqModel) && channelMappingWS.Mapped && strings.TrimSpace(channelMappingWS.MappedModel) != "" {
						retryModel = strings.TrimSpace(channelMappingWS.MappedModel)
					} else if mapping := resolveChannelMappingPtr(ctx, h.gatewayService, apiKey.GroupID, retryModel); mapping.Mapped && strings.TrimSpace(mapping.MappedModel) != "" {
						retryModel = strings.TrimSpace(mapping.MappedModel)
					}
					wsFirstMessage = service.RewriteDeepSeekCallIDsForAccount(account, wsAttemptMessage, retryModel)
					// Start a fresh route-outcome scope before retrying on the same account
					// so a succeeding retry can clear cooldown instead of inheriting failed=true.
					service.ResetActiveRouteAttemptOutcome(ctx)
					continue
				}
				if handleWSFailover(account, failoverErr) {
					break
				}
				return
			}

			if errors.Is(context.Cause(ctx), service.ErrOpenAIWSIngressLeaseLost) {
				reqLog.Warn("openai.websocket_ingress_lease_lost",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				closeOpenAIClientWS(wsConn, coderws.StatusTryAgainLater, "websocket ingress capacity lease lost; please reconnect")
				return
			}

			var closeErr *service.OpenAIWSClientCloseError
			hasClientCloseErr := errors.As(err, &closeErr)
			if openAIWSIngressEndedByClient(ctx, c, err) {
				closedFields := []zap.Field{zap.Int64("account_id", account.ID)}
				if hasClientCloseErr {
					closedFields = append(closedFields, zap.String("reason", closeErr.Reason()))
				} else {
					closedFields = append(closedFields, zap.Error(err))
				}
				reqLog.Info("openai.websocket_ingress_closed_normally", closedFields...)
				// A bare coderws.CloseError or a plain cancellation carries no
				// gateway-chosen close frame; mirror the client's clean 1000
				// rather than the 1011 the proxy-failure tail would have sent.
				if hasClientCloseErr {
					closeOpenAIClientWS(wsConn, closeErr.StatusCode(), closeErr.Reason())
				} else {
					closeOpenAIClientWS(wsConn, coderws.StatusNormalClosure, "")
				}
				return
			}

			if shouldReportOpenAIWSProxyAccountFailure(err) {
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, wsForwardModel, false, nil), false, nil, err)
			}
			closeStatus, closeReason := summarizeWSCloseErrorForLog(err)
			proxyFailedFields := []zap.Field{
				zap.Int64("account_id", account.ID),
				zap.Error(err),
				zap.String("close_status", closeStatus),
				zap.String("close_reason", closeReason),
			}
			if account.Proxy != nil {
				proxyFailedFields = append(proxyFailedFields,
					zap.Int64("proxy_id", account.Proxy.ID),
					zap.String("proxy_name", account.Proxy.Name),
					zap.String("proxy_host", account.Proxy.Host),
					zap.Int("proxy_port", account.Proxy.Port),
				)
			} else if account.ProxyID != nil {
				proxyFailedFields = append(proxyFailedFields, zap.Int64p("proxy_id", account.ProxyID))
			}
			reqLog.Warn("openai.websocket_proxy_failed", proxyFailedFields...)
			if hasClientCloseErr {
				closeOpenAIClientWS(wsConn, closeErr.StatusCode(), closeErr.Reason())
				return
			}
			if service.IsBalanceHoldTopUpError(err) {
				statusCode, reason := openAIWSBalanceAbortCloseStatusAndReason(err)
				closeOpenAIClientWS(wsConn, statusCode, reason)
				return
			}
			closeOpenAIClientWS(wsConn, coderws.StatusInternalError, "upstream websocket proxy failed")
			return
		}
	}

}

func (h *OpenAIGatewayHandler) recoverResponsesPanic(c *gin.Context, streamStarted *bool) {
	recovered := recover()
	if recovered == nil {
		return
	}

	started := false
	if streamStarted != nil {
		started = *streamStarted
	}
	wroteFallback := h.ensureForwardErrorResponse(c, started)
	requestLogger(c, "handler.openai_gateway.responses").Error(
		"openai.responses_panic_recovered",
		zap.Bool("fallback_error_response_written", wroteFallback),
		zap.Any("panic", recovered),
		zap.ByteString("stack", debug.Stack()),
	)
}

// recoverAnthropicMessagesPanic recovers from panics in the Anthropic Messages
// handler and returns an Anthropic-formatted error response.
func (h *OpenAIGatewayHandler) recoverAnthropicMessagesPanic(c *gin.Context, streamStarted *bool) {
	recovered := recover()
	if recovered == nil {
		return
	}

	started := streamStarted != nil && *streamStarted
	requestLogger(c, "handler.openai_gateway.messages").Error(
		"openai.messages_panic_recovered",
		zap.Bool("stream_started", started),
		zap.Any("panic", recovered),
		zap.ByteString("stack", debug.Stack()),
	)
	if !started {
		h.anthropicErrorResponse(c, http.StatusInternalServerError, "api_error", "Internal server error")
	}
}

func (h *OpenAIGatewayHandler) ensureResponsesDependencies(c *gin.Context, reqLog *zap.Logger) bool {
	missing := h.missingResponsesDependencies()
	if len(missing) == 0 {
		return true
	}

	if reqLog == nil {
		reqLog = requestLogger(c, "handler.openai_gateway.responses")
	}
	reqLog.Error("openai.handler_dependencies_missing", zap.Strings("missing_dependencies", missing))

	if c != nil && c.Writer != nil && !c.Writer.Written() {
		if GetInboundEndpoint(c) == EndpointMessages {
			h.anthropicErrorResponse(c, http.StatusServiceUnavailable, "api_error", "Service temporarily unavailable")
			return false
		}
		setGatewayRetryAfter(c, http.StatusServiceUnavailable, "api_error", "", "Service temporarily unavailable")
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": gin.H{
				"type":    "api_error",
				"message": "Service temporarily unavailable",
			},
		})
	}
	return false
}

func (h *OpenAIGatewayHandler) missingResponsesDependencies() []string {
	missing := make([]string, 0, 5)
	if h == nil {
		return append(missing, "handler")
	}
	if h.gatewayService == nil {
		missing = append(missing, "gatewayService")
	}
	if h.billingCacheService == nil {
		missing = append(missing, "billingCacheService")
	}
	if h.apiKeyService == nil {
		missing = append(missing, "apiKeyService")
	}
	if h.concurrencyHelper == nil || h.concurrencyHelper.concurrencyService == nil {
		missing = append(missing, "concurrencyHelper")
	}
	return missing
}

func getContextInt64(c *gin.Context, key string) (int64, bool) {
	if c == nil || key == "" {
		return 0, false
	}
	v, ok := c.Get(key)
	if !ok {
		return 0, false
	}
	switch t := v.(type) {
	case int64:
		return t, true
	case int:
		return int64(t), true
	case int32:
		return int64(t), true
	case float64:
		return int64(t), true
	default:
		return 0, false
	}
}

func (h *OpenAIGatewayHandler) submitUsageRecordTask(parent context.Context, task service.UsageRecordTask) {
	// All usage records are money-sensitive. Never allow a configured
	// drop/sample overflow policy to lose the post-billing log.
	h.submitMandatoryUsageRecordTask(parent, task)
}

func (h *OpenAIGatewayHandler) submitOpenAIUsageRecordTask(parent context.Context, result *service.OpenAIForwardResult, task service.UsageRecordTask) {
	// Release large zero-output capture payload buffers immediately on normal
	// output_tokens > 0 requests while retaining lightweight scalar diagnostics.
	if result != nil && result.Usage.OutputTokens > 0 {
		zerooutputdiag.DiscardBuffers(parent)
	}
	// 结果里的模型名等字符串可能是请求体的零拷贝子串：任务在队列里排队期间会通过它们钉住整份请求体。
	result.DetachRequestStrings()
	// Money-critical bills never drop on pool overflow: media, search surcharge, voice.
	if result != nil && (result.ImageCount > 0 || result.VideoCount > 0 ||
		result.SearchCount > 0 || result.FetchCount > 0 || result.WebSearchCalls > 0 || result.AudioUsage != nil || result.OCRPages > 0) {
		h.submitMandatoryUsageRecordTask(parent, task)
		return
	}
	h.submitUsageRecordTask(parent, task)
}

func (h *OpenAIGatewayHandler) submitMandatoryUsageRecordTask(parent context.Context, task service.UsageRecordTask) {
	submitMandatoryUsageRecordTaskCommon(parent, h.usageRecordWorkerPool, "handler.openai_gateway.usage", "openai", task)
}

func (h *OpenAIGatewayHandler) acquireImageGenerationSlot(c *gin.Context, streamStarted bool) (func(), bool) {
	if h == nil || h.cfg == nil || h.imageLimiter == nil {
		return nil, true
	}
	imageConcurrency := h.cfg.Gateway.ImageConcurrency
	wait := strings.TrimSpace(imageConcurrency.OverflowMode) == config.ImageConcurrencyOverflowModeWait
	release, acquired := h.imageLimiter.Acquire(
		c.Request.Context(),
		imageConcurrency.Enabled,
		imageConcurrency.MaxConcurrentRequests,
		wait,
		time.Duration(imageConcurrency.WaitTimeoutSeconds)*time.Second,
		imageConcurrency.MaxWaitingRequests,
	)
	if acquired {
		return release, true
	}
	h.handleStreamingAwareErrorWithCode(c, http.StatusTooManyRequests, "rate_limit_error", gatewayConcurrencyLimitCode, "Image generation concurrency limit exceeded, please retry later", streamStarted, false)
	return nil, false
}

// handleConcurrencyError handles concurrency-related acquire errors.

func (h *OpenAIGatewayHandler) handleConcurrencyError(c *gin.Context, err error, slotType string, streamStarted bool) {
	status, errType, code, message := concurrencyErrorResponse(c, err, slotType)
	h.handleStreamingAwareErrorWithCode(c, status, errType, code, message, streamStarted, false)
}

func (h *OpenAIGatewayHandler) handleFailoverExhausted(c *gin.Context, failoverErr *service.UpstreamFailoverError, streamStarted bool) {
	defer applyFailoverErrorRedaction(c, failoverErr)()
	markUpstreamPassthroughError(c, failoverErr) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）
	if failoverErr != nil && failoverErr.IsUpstreamWaitLimit() && service.IsResponseCommitted(c) {
		return
	}

	if failoverErr != nil {
		defer service.GuardUpstreamFinancialError(c, failoverErr.StatusCode, failoverErr.ResponseBody)()
	}
	if c != nil && c.Writer != nil && c.Writer.Written() {
		streamStarted = true
	}
	if failoverErr == nil {
		h.handleFailoverExhaustedSimple(c, http.StatusBadGateway, streamStarted)
		return
	}
	if failoverErr.Reason == service.OpenAIRequestFilteredReason {
		hasSemanticOutput := c != nil && c.Writer != nil &&
			c.Writer.Written() &&
			service.OpenAICompactKeepaliveAdjustedWrittenSize(c) >= 0 &&
			!gatewayStreamHasOnlyHeartbeats(c)
		if !service.IsResponseCommitted(c) && !hasSemanticOutput {
			service.MarkResponseCommitted(c)
			h.handleStreamingAwareErrorWithCode(c, http.StatusBadRequest, "invalid_request_error",
				"request_filtered", "Request filtered by the upstream gateway", streamStarted, false)
		}
		return
	}
	if failoverErr.Reason == service.OpenAIAlphaSearchRejectedReason && !streamStarted {
		h.gatewayService.WriteAlphaSearchResponse(c, failoverErr.StatusCode, failoverErr.ResponseHeaders, failoverErr.ResponseBody)
		return
	}
	if failoverErr.Reason == service.OpenAIResponsesToolsUnsupportedReason {
		// The request/account capability mismatch was detected locally before any
		// upstream call, so it must not be recorded as an upstream HTTP failure.
		status := failoverErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusBadRequest
		}
		message := strings.TrimSpace(failoverErr.ClientMessage)
		if message == "" {
			message = "This model requires the Responses API for tool calls; this account only supports Chat Completions"
		}
		h.handleStreamingAwareError(c, status, "invalid_request_error", message, streamStarted)
		return
	}
	if failoverErr.Reason == service.OpenAIVideoReadToolUnsupportedReason {
		status := failoverErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusUnprocessableEntity
		}
		message := strings.TrimSpace(failoverErr.ClientMessage)
		if message == "" {
			message = service.OpenAIVideoReadToolUnsupportedMessage
		}
		h.handleStreamingAwareError(c, status, "invalid_request_error", message, streamStarted)
		return
	}
	if failoverErr.Reason == service.OpenAICodexUpstreamRouteUnavailableReason {
		upstreamMsg := service.SanitizeUpstreamErrorMessage(service.ExtractOpenAISIWCUpstreamErrorMessage(failoverErr.ResponseBody))
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, upstreamMsg, "")
		clientMsg := strings.TrimSpace(failoverErr.ClientMessage)
		if clientMsg == "" {
			clientMsg = "Upstream service temporarily unavailable"
		}
		h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", clientMsg, streamStarted)
		return
	}
	if failoverErr.Reason == service.OpenAISubscriptionSharingUnsupportedCapabilityReason {
		upstreamMsg := strings.TrimSpace(failoverErr.ClientMessage)
		if upstreamMsg == "" {
			upstreamMsg = service.SanitizeUpstreamErrorMessage(service.ExtractOpenAISIWCUpstreamErrorMessage(failoverErr.ResponseBody))
		}
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, upstreamMsg, "")
		if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
			streamStarted = true
		}
		fallbackCode := "subscription_sharing_unsupported_capability"
		if service.IsOpenAIUnsupportedAudioInputError(failoverErr.StatusCode, failoverErr.ResponseBody) {
			fallbackCode = "audio_input_not_supported"
		} else if service.IsOpenAIUnsupportedVideoReadToolErrorForContext(c.Request.Context(), failoverErr.StatusCode, failoverErr.ResponseBody) {
			fallbackCode = "video_read_not_supported"
		}
		if !streamStarted {
			normalizedBody := service.NormalizeOpenAISIWCClientErrorBody(failoverErr.ResponseBody, fallbackCode, "invalid_request_error")
			service.WriteOpenAIUpstreamClientError(c, failoverErr.StatusCode, normalizedBody, upstreamMsg)
			return
		}
		errCode := service.ExtractOpenAISIWCUpstreamErrorCode(failoverErr.ResponseBody, fallbackCode)
		status := failoverErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusBadRequest
		}
		h.handleStreamingAwareErrorWithCode(c, status, "invalid_request_error", errCode, upstreamMsg, streamStarted, false)
		return
	}
	if failoverErr.Reason == service.OpenAISIWCSearchIncompleteReason {
		upstreamMsg := strings.TrimSpace(failoverErr.ClientMessage)
		if upstreamMsg == "" {
			upstreamMsg = service.SanitizeUpstreamErrorMessage(service.ExtractOpenAISIWCUpstreamErrorMessage(failoverErr.ResponseBody))
		}
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, upstreamMsg, "")
		if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
			streamStarted = true
		}
		if !streamStarted {
			normalizedBody := service.NormalizeOpenAISIWCClientErrorBody(failoverErr.ResponseBody, "siwc_search_incomplete", "upstream_error")
			service.WriteOpenAIUpstreamClientError(c, failoverErr.StatusCode, normalizedBody, upstreamMsg)
			return
		}
		errCode := service.ExtractOpenAISIWCUpstreamErrorCode(failoverErr.ResponseBody, "siwc_search_incomplete")
		h.handleStreamingAwareErrorWithCode(c, http.StatusFailedDependency, "upstream_error", errCode, upstreamMsg, streamStarted, false)
		return
	}
	if failoverErr.Reason == service.GrokImageQualityUnsupportedReason {
		message := service.SanitizeUpstreamErrorMessage(service.ExtractUpstreamErrorMessage(failoverErr.ResponseBody))
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, message, "")
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", message, streamStarted)
		return
	}
	if failoverErr.IsOpenAIRequestBodyTooLarge() {
		service.SetOpsUpstreamError(c, http.StatusRequestEntityTooLarge, service.OpenAIRequestBodyTooLargeClientMessage, "")
		h.handleStreamingAwareError(
			c,
			http.StatusRequestEntityTooLarge,
			"invalid_request_error",
			service.OpenAIRequestBodyTooLargeClientMessage,
			streamStarted,
		)
		return
	}
	if failoverErr.Reason == service.OpenAIHTTPContinuationUnsupportedReason {
		message := strings.TrimSpace(failoverErr.ClientMessage)
		if message == "" {
			message = previousResponseIDRequiresAPIKeyMessage
		}
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", message, streamStarted)
		return
	}
	copyFailoverRetryAfter(c, failoverErr.ResponseHeaders)
	// Some OpenAI-compatible providers report a temporarily exhausted group as
	// HTTP 403/FORBIDDEN. Classify this request-scoped capacity signal before
	// the generic credential-failure branch, otherwise it is exposed as a
	// misleading 502 "access forbidden" response.
	statusCode := failoverErr.StatusCode
	responseBody := failoverErr.ResponseBody
	if service.IsUpstreamCapacityCoolingBody(responseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(responseBody), "")
		c.Header("Retry-After", "30")
		if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
			status, errType, message := capacityShedClientResponse(c, failoverErr, "overloaded_error")
			h.handleStreamingAwareError(c, status, errType, message, streamStarted)
			return
		}
		status, errType, message := wrapUpstreamClientError(c, statusCode, responseBody)
		status, errType, message = exhaustedFailoverResponse(status, errType, message)
		h.handleStreamingAwareError(c, status, errType, message, streamStarted)
		return
	}
	if failoverErr.IsCredentialFailure() {
		status, message := credentialFailoverClientResponse(failoverErr)
		h.handleStreamingAwareError(c, status, "upstream_error", message, streamStarted)
		return
	}
	if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
		status, errType, message := capacityShedClientResponse(c, failoverErr, "server_error")
		h.handleStreamingAwareError(c, status, errType, message, streamStarted)
		return
	}
	if statusCode == http.StatusBadRequest && service.IsOpenAICompatibleModelNotFound400(responseBody) && !streamStarted {
		upstreamMsg := service.SanitizeUpstreamErrorMessage(service.ExtractUpstreamErrorMessage(responseBody))
		service.SetOpsUpstreamError(c, statusCode, upstreamMsg, "")
		service.WriteOpenAIUpstreamClientError(c, statusCode, responseBody, upstreamMsg)
		return
	}
	if service.IsOpenAISilentRefusalErrorBody(responseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.OpenAISilentRefusalClientMessage(), "")
		h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", service.OpenAISilentRefusalClientMessage(), streamStarted)
		return
	}
	if service.IsUpstreamCorruptedGzipRequestBody400(statusCode, responseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(responseBody), "")
		msg := strings.TrimSpace(failoverErr.ClientMessage)
		if msg == "" {
			msg = service.UpstreamCorruptedGzipClientMessage
		}
		h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", msg, streamStarted)
		return
	}

	// 先检查透传规则
	if h.errorPassthroughService != nil && len(responseBody) > 0 {
		if rule := h.errorPassthroughService.MatchRule("openai", statusCode, responseBody); rule != nil {
			// 确定响应状态码
			respCode := statusCode
			if !rule.PassthroughCode && rule.ResponseCode != nil {
				respCode = *rule.ResponseCode
			}

			// 确定响应消息
			msg := service.ExtractUpstreamErrorMessage(responseBody)
			if !rule.PassthroughBody && rule.CustomMessage != nil {
				msg = *rule.CustomMessage
			}

			if rule.SkipMonitoring {
				c.Set(service.OpsSkipPassthroughKey, true)
			}

			defer service.GuardUpstreamFinancialError(c, respCode, []byte(msg))()
			h.handleStreamingAwareError(c, respCode, "upstream_error", msg, streamStarted)
			return
		}
	}

	// 记录原始上游状态码，以便 ops 错误日志捕获真实的上游错误
	upstreamMsg := service.ExtractUpstreamErrorMessage(responseBody)
	service.SetOpsUpstreamError(c, statusCode, upstreamMsg, "")

	// Same client error as ensureOpenAIStreamReadErrorResponse.
	if failoverErr.StreamReadErrorCode != "" {
		h.handleStreamingAwareErrorWithCode(
			c, http.StatusBadGateway, "upstream_error", failoverErr.StreamReadErrorCode, failoverErr.ClientMessage, streamStarted, true,
		)
		return
	}

	// 使用默认的错误映射
	status, errType, errMsg := wrapUpstreamClientError(c, statusCode, responseBody)
	status, errType, errMsg = exhaustedFailoverResponse(status, errType, errMsg)
	h.handleStreamingAwareError(c, status, errType, errMsg, streamStarted)
}

func credentialFailoverClientResponse(failoverErr *service.UpstreamFailoverError) (int, string) {
	if failoverErr != nil && failoverErr.Reason == service.OpenAIUpstreamAccessStateReason && strings.TrimSpace(failoverErr.ClientMessage) != "" {
		status := failoverErr.ClientStatusCode
		if status <= 0 {
			status = http.StatusBadGateway
		}
		return status, failoverErr.ClientMessage
	}
	if failoverErr != nil && failoverErr.Reason == service.AntigravityCredentialRejectedReason {
		return http.StatusBadGateway, service.AntigravityCredentialRejectedClientMessage
	}
	if failoverErr != nil && failoverErr.StatusCode >= http.StatusBadRequest && failoverErr.StatusCode <= 599 {
		status, _, msg := exhaustedFailoverResponse(failoverErr.StatusCode, "upstream_error", "Upstream request failed")
		return status, msg
	}
	return http.StatusServiceUnavailable, service.GrokCredentialUnavailableClientMessage
}

func copyFailoverRetryAfter(c *gin.Context, headers http.Header) {
	if c == nil || headers == nil {
		return
	}
	retryAfter := strings.TrimSpace(headers.Get("Retry-After"))
	if retryAfter == "" || len(retryAfter) > 128 || strings.ContainsAny(retryAfter, "\r\n") || !isSafeRetryAfter(retryAfter) {
		return
	}
	c.Header("Retry-After", retryAfter)
}

func isSafeRetryAfter(value string) bool {
	digitsOnly := true
	for _, char := range value {
		if char < '0' || char > '9' {
			digitsOnly = false
			break
		}
	}
	if digitsOnly {
		seconds, err := strconv.ParseUint(value, 10, 32)
		return err == nil && seconds <= uint64((7*24*time.Hour)/time.Second)
	}
	retryAt, err := http.ParseTime(value)
	if err != nil {
		return false
	}
	return !retryAt.After(time.Now().Add(7 * 24 * time.Hour))
}

// handleFailoverExhaustedSimple 简化版本，用于没有响应体的情况
func (h *OpenAIGatewayHandler) handleFailoverExhaustedSimple(c *gin.Context, statusCode int, streamStarted bool) {
	markUpstreamPassthroughError(c, nil) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）
	status, errType, errMsg := wrapUpstreamClientError(c, statusCode, nil)
	status, errType, errMsg = exhaustedFailoverResponse(status, errType, errMsg)
	service.SetOpsUpstreamError(c, statusCode, errMsg, "")
	h.handleStreamingAwareError(c, status, errType, errMsg, streamStarted)
}

// handleStreamingAwareError handles errors that may occur after streaming has started
func (h *OpenAIGatewayHandler) handleStreamingAwareError(c *gin.Context, status int, errType, message string, streamStarted bool) {
	h.handleStreamingAwareErrorWithCode(c, status, errType, "", message, streamStarted, false)
}

func (h *OpenAIGatewayHandler) handleStreamingAwareErrorWithCode(
	c *gin.Context,
	status int,
	errType string,
	code string,
	message string,
	streamStarted bool,
	countTowardsSLA bool,
) {
	// body-signal compact 心跳可能已把响应头提交为 200：先停心跳（建立
	// happens-before，接管 ResponseWriter），并升级为流内错误处理。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		streamStarted = true
	}
	if streamStarted {
		if countTowardsSLA {
			service.MarkOpsStreamFailure(c, errType, code, message, status)
		} else {
			service.MarkOpsStreamErrorValue(c, service.OpsStreamError{
				ErrType: errType, Code: code, Message: message, IntendedStatus: status,
			})
		}
	}
	// Messages shares admission with Responses, but the error envelope follows the inbound protocol.
	if GetInboundEndpoint(c) == EndpointMessages {
		h.writeAnthropicStreamingAwareErrorWithCode(c, status, errType, code, message, streamStarted)
		return
	}
	if streamStarted {
		// /v1/responses 的严格 SDK（Codex CLI）要求终止事件必须属于
		// response.completed/failed/incomplete/cancelled 集合。
		// 通用 `event: error` 帧不被识别为终止事件，会导致
		// "stream closed before response.completed"。
		if inboundIsResponses(c) {
			if writeResponsesFailedSSE(c, errType, code, message) {
				return
			}
		}
		// Stream already started, send error as SSE event then close
		flusher, ok := c.Writer.(http.Flusher)
		if ok {
			errorObject := gin.H{"type": errType, "message": service.ClientUpstreamErrorMessageForContext(c, message)}
			if code != "" {
				errorObject["code"] = code
			}
			payload, err := json.Marshal(gin.H{"error": errorObject})
			if err != nil {
				payload = []byte(`{"error":{"type":"upstream_error","message":"Upstream request failed"}}`)
			}
			errorEvent := "event: error\ndata: " + string(payload) + "\n\n"
			if _, err := fmt.Fprint(c.Writer, errorEvent); err != nil {
				_ = c.Error(err)
			}
			flusher.Flush()
		}
		return
	}

	// Normal case: return JSON response with proper status code
	if code == "" {
		h.errorResponse(c, status, errType, message)
		return
	}
	setGatewayRetryAfter(c, status, errType, code, message)
	c.JSON(status, gin.H{"error": gin.H{
		"type": errType, "code": code, "message": service.ClientUpstreamErrorMessageForContext(c, message),
	}})
}

func (h *OpenAIGatewayHandler) ensureOpenAIStreamReadErrorResponse(c *gin.Context, err error, streamStarted bool) bool {
	code, message, ok := service.OpenAIUpstreamStreamReadErrorDetails(err)
	if !ok || c == nil || c.Writer == nil || service.IsResponseCommitted(c) {
		return false
	}
	if c.Writer.Written() {
		streamStarted = true
	}
	h.handleStreamingAwareErrorWithCode(
		c, http.StatusBadGateway, "upstream_error", code, message, streamStarted, true,
	)
	return true
}

// ensureForwardErrorResponse 在 Forward 返回错误但尚未写响应时补写统一错误响应。
func (h *OpenAIGatewayHandler) ensureForwardErrorResponse(c *gin.Context, streamStarted bool) bool {
	if c == nil || c.Writer == nil {
		return false
	}
	if failoverClientGone(c) {
		return false
	}
	// 先停 compact 心跳再读 Writer 状态，避免与心跳 goroutine 竞争。
	compactKeepaliveCommitted := service.StopOpenAICompactSSEKeepaliveCommitted(c)
	if compactKeepaliveCommitted {
		streamStarted = true
	}
	imageKeepalivePresent := service.OpenAIImagesJSONKeepalivePresent(c)
	service.StopOpenAIImagesJSONKeepaliveCommitted(c)
	imageKeepalivePaddingOnly := false
	imageKeepaliveResponseWritten := false
	if imageKeepalivePresent {
		adjustedSize := service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
		imageKeepalivePaddingOnly = adjustedSize < 0
		imageKeepaliveResponseWritten = adjustedSize >= 0
	}
	compactKeepaliveHasMeaningfulOutput := compactKeepaliveCommitted && service.OpenAICompactKeepaliveAdjustedWrittenSize(c) > 0
	// Compact keepalive may have committed 200 headers without writing a
	// semantic SSE event. In that case the Responses stream still needs its
	// protocol-correct terminal response.failed event.
	if (service.IsResponseCommitted(c) && (!compactKeepaliveCommitted || compactKeepaliveHasMeaningfulOutput)) || (!compactKeepaliveCommitted && imageKeepaliveResponseWritten) {
		return false
	}
	if c.Writer.Written() && !imageKeepalivePaddingOnly {
		streamStarted = true
	}
	h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", "Upstream request failed", streamStarted)
	return true
}

// openAIForwardFailureCountsAsAccountFailure reports whether a non-failover
// Forward error should be recorded in the account scheduler. Payload-level
// failures (unhydratable replayed encrypted content) describe the request, not
// the selected account: counting them would raise the account error rate and feed
// the sticky-escape loop that produced the failure.
func openAIForwardFailureCountsAsAccountFailure(c *gin.Context, err error) bool {
	return err != nil &&
		!service.IsOpsRequestScopedError(c) &&
		!service.IsGinClientContextErrorMatch(c, err) &&
		!service.IsOpenAIInvalidEncryptedContentError(err) &&
		!service.IsKimiMediaValidationError(err) &&
		!service.IsDeepSeekContentExistsRiskError(err)
}

func shouldLogOpenAIForwardFailureAsWarn(c *gin.Context, wroteFallback bool) bool {
	if wroteFallback {
		return false
	}
	if c == nil || c.Writer == nil {
		return false
	}
	return c.Writer.Written()
}

// openAIForwardErrorAlreadyCommunicated reports whether Forward returned an
// error after it had already written the upstream terminal error response to
// the client.
//
// This matters for Responses streams: upstream may return HTTP 200 with a
// non-retryable `response.failed` event (for example a policy/safety rejection).
// The service layer forwards that terminal event verbatim, then returns an
// error so the caller can log/account for the failed upstream response. The
// handler must not append its generic fallback `response.failed`, otherwise
// strict clients may see the useful upstream message replaced by "Upstream
// request failed" or receive duplicate terminal events.
func openAIForwardErrorAlreadyCommunicated(c *gin.Context, writerSizeBeforeForward int, err error) bool {
	if err == nil || c == nil || c.Writer == nil {
		return false
	}
	// 与快照同口径：排除 compact 心跳字节，避免"仅心跳写出"被误判为
	// 响应已写出（#3887）。
	if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) == writerSizeBeforeForward ||
		service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) == writerSizeBeforeForward {
		return false
	}

	// cyber_policy 命中时上游原始错误体已透传给客户端（非流式 c.Data 写出 400 body，
	// 流式写出 response.failed 事件），不能再让 ensureForwardErrorResponse 追加
	// fallback —— 否则在已写出的完整响应尾部追加 SSE（responses 端点尾随
	// response.failed、chat 端点尾随 event:error），污染响应体。Size 已变化证明响应确已写出。
	if service.GetOpsCyberPolicy(c) != nil {
		return true
	}
	if service.IsOpenAIInvalidResponsesDeltaError(err) {
		return true
	}

	msg := strings.TrimSpace(err.Error())
	for _, prefix := range []string{
		"upstream response failed:",
		"non-streaming openai protocol error:",
	} {
		if strings.HasPrefix(msg, prefix) {
			return true
		}
	}
	return false
}

func openAIForwardMayFailover(c *gin.Context, writerSizeBeforeForward int, failoverErr *service.UpstreamFailoverError) bool {
	if c == nil || c.Writer == nil {
		return false
	}
	// 下游 SSE 响应头一旦提交（上游已返回 200 + SSE），状态码就固定为 200，
	// 换号也无法撤销。此时即便只写了心跳字节、即便 failoverErr 声明
	// SafeToFailoverAfterWrite，也必须禁止换号。
	if service.IsOpenAIStreamSSEKeepaliveArmed(c) {
		return false
	}
	if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) == writerSizeBeforeForward {
		return true
	}
	return failoverErr != nil && failoverErr.SafeToFailoverAfterWrite
}

func openAIFailoverSchedulePreviousResponseID(previousResponseID string, failedAccountIDs map[int64]struct{}) string {
	if len(failedAccountIDs) == 0 {
		return previousResponseID
	}
	return ""
}

func openAIRequestAllowsFailoverReplay(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	return !failoverClientGone(c)
}

func openAIFirstOutputFailoverExhausted(cfg *config.Config, failoverErr *service.UpstreamFailoverError, switchCount *int) bool {
	if failoverErr == nil || !failoverErr.SafeToFailoverAfterWrite || switchCount == nil {
		return false
	}
	maxSwitches := defaultOpenAIFirstOutputTimeoutMaxSwitches
	if cfg != nil && cfg.Gateway.OpenAIFirstOutputTimeoutMaxSwitches > 0 {
		maxSwitches = cfg.Gateway.OpenAIFirstOutputTimeoutMaxSwitches
	}
	if *switchCount >= maxSwitches {
		return true
	}
	*switchCount = *switchCount + 1
	return false
}

// errorResponse returns OpenAI API format error response
func (h *OpenAIGatewayHandler) errorResponse(c *gin.Context, status int, errType, message string) {
	// body-signal compact 心跳可能已把响应头提交为 200：JSON 错误体会与已
	// 提交的 SSE 流交错，必须降级为 response.failed 终止事件（#3887）。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		service.MarkOpsStreamError(c, errType, message, status)
		if writeResponsesFailedSSE(c, errType, "", message) {
			return
		}
	}
	setGatewayRetryAfter(c, status, errType, "", message)
	c.JSON(status, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": service.ClientUpstreamErrorMessageForContext(c, message),
		},
	})
}

// attachTextPricingContext 安装请求级 OpenAI 定价上下文（分组利润门 + 冻结的
// pricingAt）到 c.Request，并返回派生 ctx 与 pricingAt。文本端点（embeddings、
// alpha search）把返回的 ctx 显式传入预扣，使预扣与结算按同一时刻定价；结算路径
// 经 service.OpenAIPricingAtFromContext 从请求 ctx 回读 pricingAt。
func (h *OpenAIGatewayHandler) attachTextPricingContext(c *gin.Context, groupID *int64) (context.Context, time.Time) {
	pricingCtx, pricingAt := h.gatewayService.WithOpenAIRequestPricingContext(c.Request.Context(), groupID)
	c.Request = c.Request.WithContext(pricingCtx)
	return pricingCtx, pricingAt
}

// handlePreauthorizationError 渲染预扣失败响应并返回调用方是否需要 return，集中
// 五个付费端点共享的计费错误 → HTTP 映射（429 insufficient_quota 表示余额不足；429 类限流带 Retry-After），
// 使各调用点保持一致。它只渲染错误响应——成功路径的 guard 装载与兜底退款仍留在调用点。
// err==nil 返回 false，故调用点可写 `if h.handlePreauthorizationError(...) { return }`。
// 分发走 handleStreamingAwareError：预扣时刻无 compact keepalive 提交，streamStarted
// 保持 false 且内部 code=="" 分支，与 errorResponse(c, status, code, message) 逐字节等价；
// 流式端点（images）传入其真实 streamStarted。
func (h *OpenAIGatewayHandler) handlePreauthorizationError(c *gin.Context, err error, streamStarted bool) bool {
	if err == nil {
		return false
	}
	if writeCodexSpendLimitError(c, err, streamStarted) {
		return true
	}
	status, code, message, retryAfter := billingErrorDetails(err)
	if retryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
	}
	h.handleStreamingAwareError(c, status, code, message, streamStarted)
	return true
}

// openAICompactKeepaliveInterval 复用流式 keepalive 配置作为 compact 下游
// 心跳间隔；0 表示禁用（与流式路径语义一致）。
func (h *OpenAIGatewayHandler) openAICompactKeepaliveInterval() time.Duration {
	if h.cfg == nil || h.cfg.Gateway.StreamKeepaliveInterval <= 0 {
		return 0
	}
	return time.Duration(h.cfg.Gateway.StreamKeepaliveInterval) * time.Second
}

func setOpenAIClientTransportHTTP(c *gin.Context) {
	service.SetOpenAIClientTransport(c, service.OpenAIClientTransportHTTP)
}

func setOpenAIClientTransportWS(c *gin.Context) {
	service.SetOpenAIClientTransport(c, service.OpenAIClientTransportWS)
}

func ensureOpenAIPoolModeSessionHash(sessionHash string, account *service.Account) string {
	if sessionHash != "" || account == nil || !account.IsPoolMode() {
		return sessionHash
	}
	// 为当前请求生成一次性粘性会话键，确保同账号重试不会重新负载均衡到其他账号。
	return "openai-pool-retry-" + uuid.NewString()
}

func openAIWSIngressFallbackSessionSeed(userID, apiKeyID int64, groupID *int64) string {
	gid := int64(0)
	if groupID != nil {
		gid = *groupID
	}
	return fmt.Sprintf("openai_ws_ingress:%d:%d:%d", gid, userID, apiKeyID)
}

func isOpenAIWSUpgradeRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(r.Header.Get("Connection"))), "upgrade")
}

func openAIConflictingModels(contentType string, body []byte) bool {
	return requestmodel.ConflictingModelCandidates(requestmodel.FromBodyCandidates("", contentType, body))
}

// openAIWSConflictingFrameField 检查一个 Responses WebSocket 帧：先按既有规则
// 检查重复 model（含大小写变体与 session.model），再检查计费/策略字段
// （service_tier、speed、reasoning.effort、output_config.effort）。返回首个
// 冲突字段路径与是否冲突。
//
// 这些字段在计费/策略侧按 gjson 首个值读取，而帧以原始字节转发（sjson 只改首个），
// 上游解析器按末值绑定，重复即可让计费档位与上游实际档位分叉。
func openAIWSConflictingFrameField(body []byte) (string, bool) {
	if openAIConflictingModels("application/json", body) {
		return "model", true
	}
	return requestmodel.ConflictingWSBillingField(body)
}

// duplicateWSFrameFieldMessage 生成 WS 帧重复字段的关闭原因，字段名来自客户端
// 帧，限制长度后回显，避免把整帧内容带进 close reason。model 沿用既有文案，
// 与 HTTP 入口的 ErrDuplicateModelField 保持一致。
func duplicateWSFrameFieldMessage(field string) string {
	if field == "model" {
		return service.ErrDuplicateModelField.Error()
	}
	return fmt.Sprintf("request payload declares field %.64q more than once", field)
}

// blockedModelAllowlistCandidate 对全部候选模型逐一校验分组白名单及分站黑名单，返回第一个
// 未命中的值（全部命中或未启用限制返回空串）。WS 帧与 HTTP 请求体共用该
// 规则：重复 model 键/大小写变体可能被上游按末值绑定，任一未命中即拒绝。
func blockedModelAllowlistCandidate(group *service.Group, candidates []string) string {
	if group == nil || !group.HasModelRestrictions() {
		return ""
	}
	for _, candidate := range candidates {
		if !group.AllowsModel(candidate) {
			return candidate
		}
	}
	return ""
}

// blockedModelCandidateForIngress checks all candidate model names against
// ingress-level group allowlist and subsite blacklist constraints (handling
// multi-group smart-routing keys by only blocking models disabled on all candidates).
func blockedModelCandidateForIngress(apiKey *service.APIKey, candidates []string) string {
	if apiKey == nil || apiKey.Group == nil || !apiKey.HasModelRestrictionsAtIngress() {
		return ""
	}
	for _, candidate := range candidates {
		if !apiKey.AllowsModelAtIngress(candidate) {
			return candidate
		}
	}
	return ""
}

// openAIWSUserSlotWait bounds how long a WebSocket turn waits for a user
// concurrency slot (below the 5m Codex stream idle timeout).
var openAIWSUserSlotWait = 60 * time.Second

func classifyOpenAIWSUserSlotError(ctx context.Context, err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	var concurrencyErr *ConcurrencyError
	var queueFullErr *WaitQueueFullError
	if (errors.As(err, &concurrencyErr) && concurrencyErr.SlotType == "user") ||
		errors.As(err, &queueFullErr) ||
		(ctx != nil && ctx.Err() != nil) {
		return false, nil
	}
	return false, err
}

func (h *OpenAIGatewayHandler) acquireOpenAIWSUserSlot(c *gin.Context, subject middleware2.AuthSubject, apiKeyID int64) (func(), bool, error) {
	releaseFunc, err := h.concurrencyHelper.AcquireUserSlotForAPIKeyFromGinWithWait(c, subject.UserID, subject.Concurrency, apiKeyID, openAIWSUserSlotWait)
	if err == nil {
		return releaseFunc, true, nil
	}
	var ctx context.Context
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	acquired, outErr := classifyOpenAIWSUserSlotError(ctx, err)
	return nil, acquired, outErr
}

func (h *OpenAIGatewayHandler) acquireOpenAIWSUserSlotWithLimit(c *gin.Context, userID int64, maxConcurrency int, apiKeyID int64, apiKeyLimit int) (func(), bool, error) {
	releaseFunc, err := h.concurrencyHelper.AcquireUserSlotForAPIKeyWithLimitAndWait(c, userID, maxConcurrency, apiKeyID, apiKeyLimit, openAIWSUserSlotWait)
	if err == nil {
		return releaseFunc, true, nil
	}
	var ctx context.Context
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	acquired, outErr := classifyOpenAIWSUserSlotError(ctx, err)
	return nil, acquired, outErr
}

func closeOpenAIClientWS(conn service.GatewayClientWebSocket, status coderws.StatusCode, reason string) {
	streamengine.CloseWS(conn, status, reason)
}

func openAIWSNextAttemptMessage(current, retryPayload []byte, retryCurrentTurn bool) ([]byte, bool) {
	if !retryCurrentTurn {
		return append([]byte(nil), current...), true
	}
	if len(retryPayload) == 0 {
		return nil, false
	}
	return append([]byte(nil), retryPayload...), true
}

func closeOpenAIWSFailoverExhausted(c *gin.Context, conn service.GatewayClientWebSocket, failoverErr *service.UpstreamFailoverError) {
	defer applyFailoverErrorRedaction(c, failoverErr)()
	intendedStatus := http.StatusBadGateway
	errorType := "upstream_error"
	errorCode := "upstream_ws_failover_exhausted"
	message := "upstream websocket proxy failed"
	closeStatus := coderws.StatusInternalError

	if failoverErr != nil {
		if reason := strings.TrimSpace(string(failoverErr.Reason)); reason != "" {
			errorCode = reason
		}
		if service.IsUpstreamCapacityCoolingBody(failoverErr.ResponseBody) {
			if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
				intendedStatus, errorType, message = capacityShedClientResponse(c, failoverErr, "overloaded_error")
			} else {
				wrappedStatus, wrappedType, wrappedMsg := wrapUpstreamClientError(c, failoverErr.StatusCode, failoverErr.ResponseBody)
				intendedStatus, errorType, message = exhaustedFailoverResponse(wrappedStatus, wrappedType, wrappedMsg)
			}
			closeStatus = coderws.StatusTryAgainLater
		} else if failoverErr.Stage == service.GatewayFailureStageAccountAuth {
			intendedStatus, message = credentialFailoverClientResponse(failoverErr)
			errorType = "api_error"
			closeStatus = coderws.StatusTryAgainLater
		} else if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
			intendedStatus, errorType, message = capacityShedClientResponse(c, failoverErr, "server_error")
			closeStatus = coderws.StatusTryAgainLater
		} else {
			switch failoverErr.StatusCode {
			case http.StatusTooManyRequests:
				intendedStatus = http.StatusTooManyRequests
				errorType = "rate_limit_error"
				message = "upstream rate limit exceeded, please retry later"
				closeStatus = coderws.StatusTryAgainLater
			case 529, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				intendedStatus = failoverErr.StatusCode
				message = "upstream service temporarily unavailable"
				closeStatus = coderws.StatusTryAgainLater
			case http.StatusUnauthorized, http.StatusForbidden:
				intendedStatus = failoverErr.StatusCode
				errorType = "authentication_error"
				message = "upstream websocket authentication failed"
				closeStatus = coderws.StatusPolicyViolation
			default:
				if failoverErr.StatusCode >= http.StatusBadRequest && failoverErr.StatusCode <= 599 {
					wrappedStatus, wrappedType, wrappedMsg := wrapUpstreamClientError(c, failoverErr.StatusCode, failoverErr.ResponseBody)
					intendedStatus, errorType, message = exhaustedFailoverResponse(wrappedStatus, wrappedType, wrappedMsg)
					if intendedStatus >= http.StatusInternalServerError || intendedStatus == http.StatusTooManyRequests {
						closeStatus = coderws.StatusTryAgainLater
					}
				}
			}
			if len(failoverErr.ResponseBody) > 0 && failoverErr.StatusCode != http.StatusUnauthorized && failoverErr.StatusCode != http.StatusForbidden {
				if service.IsUpstreamFinancialError(failoverErr.StatusCode, failoverErr.ResponseBody) {
					intendedStatus = http.StatusBadGateway
					errorType = "upstream_error"
					message = service.UpstreamUnavailableMessage
				} else if _, wrappedType, wrappedMsg := wrapUpstreamClientError(c, failoverErr.StatusCode, failoverErr.ResponseBody); strings.TrimSpace(wrappedMsg) != "" {
					if wrappedType != "" {
						errorType = wrappedType
					}
					message = wrappedMsg
				}
			}
		}
	}

	service.MarkOpsStreamFailure(c, errorType, errorCode, message, intendedStatus)
	closeOpenAIClientWS(conn, closeStatus, service.ClientUpstreamErrorMessageForContext(c, message))
}

func writeContentModerationWSError(ctx context.Context, conn service.GatewayClientWebSocket, decision *service.ContentModerationDecision) {
	if conn == nil || decision == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	message := strings.TrimSpace(decision.Message)
	if message == "" {
		message = "content moderation blocked this request"
	}
	payload, err := json.Marshal(gin.H{
		"event_id": "evt_content_moderation_blocked",
		"type":     "error",
		"error": gin.H{
			"type":    "invalid_request_error",
			"code":    contentModerationErrorCode(decision),
			"message": message,
		},
	})
	if err != nil {
		payload = []byte(`{"event_id":"evt_content_moderation_blocked","type":"error","error":{"type":"invalid_request_error","code":"content_policy_violation","message":"content moderation blocked this request"}}`)
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = service.WriteCapturedWSClient(writeCtx, conn, coderws.MessageText, payload)
}

// writeCyberSessionBlockedWSError sends an error frame telling the client this
// session is blocked by the cyber session block (F5a) before closing.
func writeCyberSessionBlockedWSError(ctx context.Context, conn service.GatewayClientWebSocket) {
	if conn == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(gin.H{
		"event_id": "evt_cyber_session_blocked",
		"type":     "error",
		"error": gin.H{
			"type":    "permission_error",
			"code":    "session_blocked_by_cyber_policy",
			"message": cyberSessionBlockedClientMsg,
		},
	})
	if err != nil {
		payload = []byte(`{"event_id":"evt_cyber_session_blocked","type":"error","error":{"type":"permission_error","code":"session_blocked_by_cyber_policy","message":"This session is blocked by cyber-security policy, please start a new session"}}`)
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = service.WriteCapturedWSClient(writeCtx, conn, coderws.MessageText, payload)
}

// writeOpenAIWSInvalidRequestError emits a deterministic 400
// invalid_request_error event frame on Responses WebSocket before closing.
func writeOpenAIWSInvalidRequestError(ctx context.Context, conn service.GatewayClientWebSocket, code, message string) {
	if conn == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	errObj := gin.H{
		"type":    "invalid_request_error",
		"message": message,
	}
	if strings.TrimSpace(code) != "" {
		errObj["code"] = code
	}
	payload, err := json.Marshal(gin.H{
		"type":   "error",
		"status": http.StatusBadRequest,
		"error":  errObj,
	})
	if err != nil {
		payload = []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error","message":"invalid request"}}`)
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = service.WriteCapturedWSClient(writeCtx, conn, coderws.MessageText, payload)
}

// cyberPolicyRecordedKey guards against double-firing recordCyberPolicyIfMarked
// within one request (e.g. in a retry/failover loop).
const (
	cyberPolicyRecordedKey  = "ops_cyber_recorded"
	openAISafetyRecordedKey = "ops_openai_safety_recorded"
)

// cyberPolicyOpsErrorMeta carries request-scoped fields captured outside the
// async goroutine for building the cyber ops_error_logs entry.
type cyberPolicyOpsErrorMeta struct {
	RequestID       string
	ClientRequestID string
	Platform        string
	Model           string
	RequestPath     string
	Stream          bool
	InboundEndpoint string
	UserAgent       string
	APIKeyPrefix    string
	UserID          int64
	UserSubsiteID   *int64
	APIKeyID        int64
	AccountID       int64
	GroupID         *int64
	ClientIP        string
	CreatedAt       time.Time
	SessionBlockKey string
}

// buildCyberPolicyOpsErrorEntry builds the ops_error_logs entry for an upstream
// cyber_policy hit. StatusCode mirrors what the codex client actually received
// (400 non-stream / 200 stream), per F6.
func buildCyberPolicyOpsErrorEntry(meta cyberPolicyOpsErrorMeta, mark *service.CyberPolicyMark) *service.OpsInsertErrorLogInput {
	rt := int16(service.RequestTypeCyberBlocked)
	errType := mark.EffectiveOpsErrorType()
	entry := &service.OpsInsertErrorLogInput{
		RequestID:         meta.RequestID,
		ClientRequestID:   meta.ClientRequestID,
		Platform:          meta.Platform,
		Model:             meta.Model,
		RequestPath:       meta.RequestPath,
		Stream:            meta.Stream,
		InboundEndpoint:   meta.InboundEndpoint,
		RequestType:       &rt,
		UserAgent:         meta.UserAgent,
		APIKeyPrefix:      meta.APIKeyPrefix,
		ErrorPhase:        "request",
		ErrorType:         errType,
		Severity:          "P3",
		StatusCode:        mark.UpstreamStatus,
		IsBusinessLimited: true,
		ErrorMessage:      errType + ": " + mark.Message,
		// 原始 body 直接入队；ops service 落库前统一走 sanitizeErrorBodyForStorage 脱敏与截断。
		ErrorBody:   mark.Body,
		ErrorSource: "upstream_http",
		ErrorOwner:  "provider",
		CreatedAt:   meta.CreatedAt,
	}
	if meta.UserID > 0 {
		entry.UserID = &meta.UserID
	}
	entry.UserSubsiteID = opsPositiveInt64Ptr(meta.UserSubsiteID)
	if meta.APIKeyID > 0 {
		entry.APIKeyID = &meta.APIKeyID
	}
	if meta.AccountID > 0 {
		entry.AccountID = &meta.AccountID
	}
	entry.GroupID = meta.GroupID
	if meta.ClientIP != "" {
		entry.ClientIP = &meta.ClientIP
	}
	return entry
}

// 双语单串：网关客户端面向中英用户，且本错误无 i18n 协商通道。
const cyberSessionBlockedClientMsg = "该会话已被网络安全策略屏蔽，请开启新会话 / This session is blocked by cyber-security policy, please start a new session"

// buildCyberSessionBlockedOpsEntry builds the ops_error_logs entry for a request
// rejected locally by the cyber session block (F5a). Distinct error_type from
// upstream `cyber_policy`; never feeds moderation logs / violation counting
// (the request never reached upstream — see spec).
func buildCyberSessionBlockedOpsEntry(meta cyberPolicyOpsErrorMeta) *service.OpsInsertErrorLogInput {
	rt := int16(service.RequestTypeCyberBlocked)
	entry := &service.OpsInsertErrorLogInput{
		RequestID:         meta.RequestID,
		ClientRequestID:   meta.ClientRequestID,
		Platform:          meta.Platform,
		Model:             meta.Model,
		RequestPath:       meta.RequestPath,
		Stream:            meta.Stream,
		InboundEndpoint:   meta.InboundEndpoint,
		RequestType:       &rt,
		UserAgent:         meta.UserAgent,
		APIKeyPrefix:      meta.APIKeyPrefix,
		ErrorPhase:        "request",
		ErrorType:         "cyber_policy_session_blocked",
		Severity:          "P3",
		StatusCode:        http.StatusForbidden,
		IsBusinessLimited: true,
		ErrorMessage:      "cyber_policy_session_blocked: request rejected locally by session block",
		ErrorSource:       "gateway_local",
		ErrorOwner:        "platform",
		CreatedAt:         meta.CreatedAt,
		// AccountID 有意不设：请求在账号选择前即被拒绝。
	}
	if meta.SessionBlockKey != "" {
		entry.ErrorBody = "session_block_key=" + meta.SessionBlockKey
	}
	if meta.UserID > 0 {
		entry.UserID = &meta.UserID
	}
	entry.UserSubsiteID = opsPositiveInt64Ptr(meta.UserSubsiteID)
	if meta.APIKeyID > 0 {
		entry.APIKeyID = &meta.APIKeyID
	}
	entry.GroupID = meta.GroupID
	if meta.ClientIP != "" {
		entry.ClientIP = &meta.ClientIP
	}
	return entry
}

// cyberSessionBlockFormat selects the per-endpoint error envelope for a locally
// blocked session (用户决策：兼容路径各自格式).
type cyberSessionBlockFormat int

const (
	cyberBlockFormatResponses cyberSessionBlockFormat = iota
	cyberBlockFormatChat
	cyberBlockFormatAnthropic
)

func writeCyberSessionBlockedResponse(c *gin.Context, format cyberSessionBlockFormat) {
	// body-signal compact 心跳可能已把响应头提交为 200（cyber 检查在用户槽位
	// 长等待之后执行）：以 response.failed 终止事件回传；未提交时停拍后照常
	// 写 JSON（#3887）。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		service.MarkOpsStreamError(c, "permission_error", cyberSessionBlockedClientMsg, http.StatusForbidden)
		service.MarkResponseCommitted(c)
		if writeResponsesFailedSSE(c, "permission_error", "", cyberSessionBlockedClientMsg) {
			return
		}
	}
	if c != nil && c.Writer != nil && c.Writer.Written() &&
		strings.HasPrefix(strings.ToLower(c.Writer.Header().Get("Content-Type")), "text/event-stream") {
		service.MarkOpsStreamError(c, "permission_error", cyberSessionBlockedClientMsg, http.StatusForbidden)
		service.MarkResponseCommitted(c)
		switch {
		case format == cyberBlockFormatResponses || inboundIsResponses(c):
			_ = writeResponsesFailedSSE(c, "permission_error", "session_blocked_by_cyber_policy", cyberSessionBlockedClientMsg)
		case format == cyberBlockFormatAnthropic:
			c.SSEvent("error", gin.H{
				"type": "error",
				"error": gin.H{
					"type":    "permission_error",
					"message": cyberSessionBlockedClientMsg,
				},
			})
			c.Writer.Flush()
		default:
			if flusher, ok := c.Writer.(http.Flusher); ok {
				payload, err := json.Marshal(gin.H{
					"error": gin.H{
						"type":    "permission_error",
						"code":    "session_blocked_by_cyber_policy",
						"message": cyberSessionBlockedClientMsg,
					},
				})
				if err == nil {
					_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", payload)
					flusher.Flush()
				}
			}
		}
		return
	}
	switch format {
	case cyberBlockFormatAnthropic:
		c.JSON(http.StatusForbidden, gin.H{"type": "error", "error": gin.H{
			"type":    "permission_error",
			"message": cyberSessionBlockedClientMsg,
		}})
	default: // cyberBlockFormatResponses 与 cyberBlockFormatChat：同构的 OpenAI error envelope
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{
			"type":    "permission_error",
			"code":    "session_blocked_by_cyber_policy",
			"message": cyberSessionBlockedClientMsg,
		}})
	}
}

// rejectIfCyberSessionBlocked checks the session-block table BEFORE account
// selection. Returns true when the request was rejected (response already
// written + ops entry enqueued). Fail-open: disabled switch / empty key /
// store error → false.
func (h *OpenAIGatewayHandler) rejectIfCyberSessionBlocked(c *gin.Context, apiKey *service.APIKey, body []byte, model string, format cyberSessionBlockFormat) bool {
	if h == nil || h.gatewayService == nil || apiKey == nil {
		return false
	}
	// 开关默认关：先走 ~ns 级缓存开关检查，再付出 key 派生(gjson+sha256)成本。
	if enabled, _ := h.gatewayService.CyberSessionBlockRuntime(c.Request.Context()); !enabled {
		return false
	}
	key := findBlockedCyberSessionKey(c.Request.Context(), h.gatewayService, apiKey.ID, c, body)
	if key == "" {
		return false
	}
	writeCyberSessionBlockedResponse(c, format)
	h.enqueueCyberSessionBlockedOpsEntry(c, apiKey, model, key)
	return true
}

type cyberSessionBlockWritePlan struct {
	scopeKey string
	keys     []string
}

func buildCyberSessionBlockWritePlan(apiKeyID int64, c *gin.Context, body []byte) cyberSessionBlockWritePlan {
	plan := cyberSessionBlockWritePlan{}
	if key := service.CyberSessionExplicitBlockKey(apiKeyID, c, body); key != "" {
		plan.keys = append(plan.keys, key)
	}
	transcriptKeys := service.CyberSessionTranscriptBlockKeys(apiKeyID, body)
	for _, key := range transcriptKeys {
		if len(plan.keys) == 0 || key != plan.keys[0] {
			plan.keys = append(plan.keys, key)
		}
	}
	if len(transcriptKeys) > 0 {
		plan.scopeKey = cyberSessionScopeKey(apiKeyID, c)
	}
	return plan
}

func findBlockedCyberSessionKey(ctx context.Context, gatewayService *service.OpenAIGatewayService, apiKeyID int64, c *gin.Context, body []byte) string {
	if gatewayService == nil {
		return ""
	}
	clientIP, userAgent := "", ""
	if c != nil {
		clientIP = strings.TrimSpace(ip.GetClientIP(c))
		userAgent = c.GetHeader("User-Agent")
	}
	return gatewayService.FindCyberSessionBlockedForRequest(ctx, apiKeyID, c, body, clientIP, userAgent)
}

func cyberSessionScopeKey(apiKeyID int64, c *gin.Context) string {
	if c == nil {
		return ""
	}
	return service.CyberSessionScopeKey(apiKeyID, strings.TrimSpace(ip.GetClientIP(c)), c.GetHeader("User-Agent"))
}

// enqueueCyberSessionBlockedOpsEntry captures request meta and enqueues the
// ops_error_logs entry for a locally blocked request.
func (h *OpenAIGatewayHandler) enqueueCyberSessionBlockedOpsEntry(c *gin.Context, apiKey *service.APIKey, model string, sessionBlockKey string) {
	if h.opsService == nil {
		return
	}
	// The dedicated cyber_session_blocked entry owns Ops semantics for this
	// request; suppress the generic middleware record of the same 403 response.
	c.Set(opsDedicatedErrorRecordedKey, true)
	meta := cyberPolicyOpsErrorMeta{Model: model, InboundEndpoint: GetInboundEndpoint(c), CreatedAt: time.Now(), SessionBlockKey: sessionBlockKey}
	meta.RequestID = c.Writer.Header().Get("X-Request-Id")
	if c.Request != nil && c.Request.URL != nil {
		meta.RequestPath = c.Request.URL.Path
	}
	if v, ok := c.Get(opsStreamKey); ok {
		if b, ok := v.(bool); ok {
			meta.Stream = b
		}
	}
	requestCtx := context.Background()
	if c.Request != nil {
		requestCtx = c.Request.Context()
	}
	meta.Platform = resolveOpsPlatform(requestCtx, apiKey, guessPlatformFromPath(meta.RequestPath))
	if c.Request != nil {
		meta.ClientRequestID, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		meta.UserAgent = c.GetHeader("User-Agent")
		meta.ClientIP = strings.TrimSpace(ip.GetClientIP(c))
	}
	meta.APIKeyID = apiKey.ID
	meta.GroupID = apiKey.GroupID
	meta.APIKeyPrefix = apiKeyDisplayPrefix(apiKey)
	if apiKey.User != nil {
		meta.UserID = apiKey.User.ID
		meta.UserSubsiteID = opsPositiveInt64Ptr(apiKey.User.SubsiteID)
	}
	enqueueOpsErrorLog(h.opsService, buildCyberSessionBlockedOpsEntry(meta))
}

// recordCyberPolicyIfMarked 在 gateway forward 返回后检查 cyber 标记，异步写风控日志/邮件，
// 并在 forward 返回错误时写一条 tokens=0 用量行。标记由 gateway 服务层在透传 cyber 后设置；
// 当前请求已发给用户，本方法只做事后记录，不影响响应。只有 forward 失败且没有可供
// 正常 RecordUsage 消费的 result 时，recordStandaloneUsage 才为 true 并补一条用量行；
// partial result 始终由正常任务统一记录和结算，避免同一请求出现两个 money task。
func (h *OpenAIGatewayHandler) recordCyberPolicyIfMarked(c *gin.Context, apiKey *service.APIKey, account *service.Account, subscription *service.UserSubscription, model string, recordStandaloneUsage bool, cyberBlockBody []byte, requestBody []byte, channelFields service.ChannelUsageFields, requestPayloadHash string) {
	h.recordCyberPolicyIfMarkedWithPrecomputed(c, apiKey, account, subscription, model, recordStandaloneUsage, cyberBlockBody, cyberSessionBlockWritePlan{}, false, requestBody, "", channelFields, requestPayloadHash)
}

func (h *OpenAIGatewayHandler) recordCyberPolicyIfMarkedWithPrecomputed(c *gin.Context, apiKey *service.APIKey, account *service.Account, subscription *service.UserSubscription, model string, recordStandaloneUsage bool, cyberBlockBody []byte, precomputedPlan cyberSessionBlockWritePlan, hasPrecomputedPlan bool, requestBody []byte, precomputedLastUserTurn string, channelFields service.ChannelUsageFields, requestPayloadHash string) {
	mark := service.GetOpsCyberPolicy(c)
	if mark == nil {
		return
	}
	if c.GetBool(cyberPolicyRecordedKey) {
		return
	}
	c.Set(cyberPolicyRecordedKey, true)
	model = clientRequestedModel(c, model)

	requestID := c.Writer.Header().Get("X-Request-Id")
	var userID, apiKeyID int64
	var userSubsiteID *int64
	var userEmail, apiKeyName, groupName string
	var groupID *int64
	if apiKey != nil {
		apiKeyID = apiKey.ID
		apiKeyName = apiKey.Name
		groupID = apiKey.GroupID
		if apiKey.User != nil {
			userID = apiKey.User.ID
			userEmail = apiKey.User.Email
			userSubsiteID = opsPositiveInt64Ptr(apiKey.User.SubsiteID)
		}
		if apiKey.Group != nil {
			groupName = apiKey.Group.Name
		}
	}
	inboundEndpoint := GetInboundEndpoint(c)
	upstreamEndpoint := ""
	accountPlatform := ""
	var accountID int64
	if account != nil {
		accountID = account.ID
		accountPlatform = account.Platform
		upstreamEndpoint = resolveOpenAIUpstreamEndpoint(c, account, nil)
	}
	stream := false
	if v, ok := c.Get(opsStreamKey); ok {
		if b, ok := v.(bool); ok {
			stream = b
		}
	}
	cmSvc := h.contentModerationService
	gwSvc := h.gatewayService
	opsSvc := h.opsService
	apiKeySvc := h.apiKeyService
	requestPath := ""
	if c.Request != nil && c.Request.URL != nil {
		requestPath = c.Request.URL.Path
	}
	requestCtx := context.Background()
	if c.Request != nil {
		requestCtx = c.Request.Context()
	}
	platform := resolveOpsPlatform(requestCtx, apiKey, guessPlatformFromPath(requestPath))
	var clientRequestID, userAgent, clientIPStr string
	if c.Request != nil {
		clientRequestID, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		userAgent = c.GetHeader("User-Agent")
		clientIPStr = strings.TrimSpace(ip.GetClientIP(c))
	}
	// 提前拍成标量，避免在下方 goroutine 内访问 gin.Context。
	sessionID := service.ExtractClientSessionID(c)
	nativeCompactionV2 := service.IsOpenAINativeCompactionV2(c)
	apiKeyPrefix := ""
	if apiKey != nil {
		apiKeyPrefix = apiKeyDisplayPrefix(apiKey)
	}
	opsMeta := cyberPolicyOpsErrorMeta{
		RequestID:       requestID,
		ClientRequestID: clientRequestID,
		Platform:        platform,
		Model:           model,
		RequestPath:     requestPath,
		Stream:          stream,
		InboundEndpoint: inboundEndpoint,
		UserAgent:       userAgent,
		APIKeyPrefix:    apiKeyPrefix,
		UserID:          userID,
		UserSubsiteID:   userSubsiteID,
		APIKeyID:        apiKeyID,
		AccountID:       accountID,
		GroupID:         groupID,
		ClientIP:        clientIPStr,
		CreatedAt:       time.Now(),
	}
	if gwSvc != nil && apiKey != nil && shouldBlockCyberSessionForMark(mark) {
		var plan cyberSessionBlockWritePlan
		if hasPrecomputedPlan {
			plan = precomputedPlan
		} else {
			plan = buildCyberSessionBlockWritePlan(apiKey.ID, c, cyberBlockBody)
		}
		if len(plan.keys) > 0 {
			blockCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			gwSvc.MarkCyberSessionBlocked(blockCtx, plan.scopeKey, plan.keys)
			cancel()
		}
	}
	if recordStandaloneUsage && gwSvc != nil {
		// Standalone cyber refusal billing runs before InvalidateUpstreamAffinity
		// and must never mark a route healthy or claim probe state prematurely.
		h.submitMandatoryUsageRecordTask(service.WithRouteHealthOutcomeSkipped(requestCtx), func(ctx context.Context) {
			gwSvc.RecordCyberPolicyUsageLog(ctx, service.CyberPolicyUsageInput{
				APIKey:             apiKey,
				Account:            account,
				Subscription:       subscription,
				RequestID:          requestID,
				Model:              model,
				Stream:             stream,
				InputTokens:        mark.UpstreamInTok,
				OutputTokens:       mark.UpstreamOutTok,
				InboundEndpoint:    inboundEndpoint,
				UpstreamEndpoint:   upstreamEndpoint,
				UserAgent:          userAgent,
				IPAddress:          clientIPStr,
				SessionID:          sessionID,
				RequestPayloadHash: requestPayloadHash,
				APIKeyService:      apiKeySvc,
				NativeCompactionV2: nativeCompactionV2,
				ChannelUsageFields: channelFields,
			})
		})
	}
	promptExcerpt := strings.TrimSpace(precomputedLastUserTurn)
	if promptExcerpt == "" {
		auditBody := requestBody
		if len(auditBody) == 0 {
			auditBody = cyberBlockBody
		}
		if len(auditBody) > 0 {
			promptExcerpt = service.ExtractPostModerationAuditText(
				service.InferContentModerationProtocol(inboundEndpoint, auditBody),
				auditBody,
			)
		}
	}
	recordProvider := mark.EffectiveProvider(accountPlatform)
	recordAction := mark.EffectiveAction()
	recordCategory := mark.EffectiveCategory()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if cmSvc != nil {
			cmSvc.RecordCyberPolicyEvent(ctx, service.CyberPolicyRecordInput{
				RequestID:               requestID,
				UserID:                  userID,
				UserEmail:               userEmail,
				APIKeyID:                apiKeyID,
				APIKeyName:              apiKeyName,
				GroupID:                 groupID,
				GroupName:               groupName,
				Endpoint:                inboundEndpoint,
				Provider:                recordProvider,
				Action:                  recordAction,
				Category:                recordCategory,
				Model:                   model,
				Prompt:                  promptExcerpt,
				RequestBody:             requestBody,
				PrecomputedLastUserTurn: precomputedLastUserTurn,
				UpstreamMessage:         mark.Message,
				UpstreamBody:            mark.Body,
				UpstreamStatus:          mark.UpstreamStatus,
				UpstreamInTok:           mark.UpstreamInTok,
				UpstreamOutTok:          mark.UpstreamOutTok,
			})
		}
		if opsSvc != nil {
			enqueueOpsErrorLog(opsSvc, buildCyberPolicyOpsErrorEntry(opsMeta, mark))
		}
	}()
}

func (h *OpenAIGatewayHandler) recordOpenAISafetyIfMarked(c *gin.Context, apiKey *service.APIKey, account *service.Account, model string, requestBody []byte, precomputedPrompt ...string) {
	if h == nil || c == nil || service.GetOpsCyberPolicy(c) != nil {
		return
	}
	mark := service.GetOpsOpenAISafety(c)
	if mark == nil {
		return
	}
	if c.GetBool(openAISafetyRecordedKey) {
		return
	}
	c.Set(openAISafetyRecordedKey, true)
	cmSvc := h.contentModerationService
	if cmSvc == nil {
		return
	}
	model = clientRequestedModel(c, model)
	requestID := ""
	if c.Request != nil {
		requestID = contentModerationRequestID(c.Request.Context())
	}
	if requestID == "" {
		requestID = c.Writer.Header().Get("X-Request-Id")
	}
	inboundEndpoint := GetInboundEndpoint(c)
	upstreamModel := strings.TrimSpace(c.GetString(service.OpsUpstreamModelKey))
	promptExcerpt := ""
	if len(precomputedPrompt) > 0 {
		promptExcerpt = strings.TrimSpace(precomputedPrompt[0])
	}
	if promptExcerpt == "" && len(requestBody) > 0 {
		promptExcerpt = service.ExtractPostModerationAuditText(
			service.InferContentModerationProtocol(inboundEndpoint, requestBody),
			requestBody,
		)
	}
	in := service.OpenAISafetyRecordInput{
		IsImageModel:      service.IsImageGenerationSafetyModel(model) || service.IsImageGenerationSafetyModel(upstreamModel),
		IsImageGeneration: service.IsExplicitImageGenerationIntent(c, inboundEndpoint, model, requestBody),
		RequestID:         requestID,
		Endpoint:          inboundEndpoint,
		Model:             model,
		Prompt:            promptExcerpt,
		Category:          mark.Category,
		UpstreamStatus:    mark.UpstreamStatus,
		UpstreamType:      mark.ErrorType,
		UpstreamCode:      mark.Code,
		UpstreamMessage:   mark.Message,
		UpstreamBody:      mark.Body,
		UpstreamRequestID: mark.UpstreamRequestID,
	}
	if apiKey != nil {
		in.APIKeyID = apiKey.ID
		in.APIKeyName = apiKey.Name
		in.GroupID = apiKey.GroupID
		if apiKey.User != nil {
			in.UserID = apiKey.User.ID
			in.UserEmail = apiKey.User.Email
		}
		if apiKey.Group != nil {
			in.GroupName = apiKey.Group.Name
		}
	}
	if account != nil {
		in.Provider = account.Platform
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), imageSafetyRecordTimeout)
		defer cancel()
		cmSvc.RecordOpenAISafetyEvent(ctx, in)
	}()
}

// clearCyberPolicyTurnState resets the cyber mark and recorded guard after a
// logical WS turn has finished.
func clearCyberPolicyTurnState(c *gin.Context) {
	clearCyberPolicyAttemptState(c, true)
}

func clearCyberPolicyAttemptState(c *gin.Context, resetRecorded bool) {
	if c == nil {
		return
	}
	service.ClearOpsCyberPolicy(c)
	service.ClearOpsOpenAISafety(c)
	if resetRecorded {
		c.Set(cyberPolicyRecordedKey, false)
		c.Set(openAISafetyRecordedKey, false)
	}
}

func summarizeWSCloseErrorForLog(err error) (string, string) {
	return streamengine.SummarizeWSCloseError(err)
}
