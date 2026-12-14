package service

import (
	"fmt"
	"strings"
	"time"
)

const (
	BillingTypeBalance      int8 = 0 // 钱包余额
	BillingTypeSubscription int8 = 1 // 订阅套餐
)

// UsageLog.DiagFlags bitmask constants (persisted in usage_logs.diag_flags SMALLINT).
const (
	DiagFlagClientDisconnect     int16 = 1 << 0
	DiagFlagZeroOutputWaived     int16 = 1 << 1
	DiagFlagTokensEstimated      int16 = 1 << 2
	DiagFlagHadFailover          int16 = 1 << 3
	DiagFlagStreamTruncated      int16 = 1 << 4
	DiagFlagCacheWarmGuarded     int16 = 1 << 5
	DiagFlagUpstreamAccepted     int16 = 1 << 6
	DiagFlagPolicyRefusal        int16 = 1 << 7
	DiagFlagCancelGuardTriggered int16 = 1 << 8
	DiagFlagExplicitFree         int16 = 1 << 9  // 512: 显式 $0 定价 / rate_multiplier=0 / 配置免费模型
	DiagFlagPricingMissing       int16 = 1 << 10 // 1024: ErrModelPricingUnavailable 兜底 $0
	DiagFlagBillingFallback      int16 = 1 << 11 // 2048: 主计费模型无价回退到候选/具体模型
	DiagFlagPricingIncomplete    int16 = 1 << 12 // 4096: 计费模式/阶梯缺失或定价计算异常
)

type RequestType int16

const (
	RequestTypeUnknown            RequestType = 0
	RequestTypeSync               RequestType = 1
	RequestTypeStream             RequestType = 2
	RequestTypeWSV2               RequestType = 3
	RequestTypeCyberBlocked       RequestType = 4 // cyber_policy 命中（透传但被上游安全策略拒绝）
	RequestTypeLive               RequestType = 5
	RequestTypeClaudeRefusal      RequestType = 6 // Claude 以 stop_reason=refusal 结束（违规拒答，上游照常收费，只打类型标记）
	RequestTypeUpstreamZeroOutput RequestType = 7 // 上游已受理（存在 upstream_request_id）但最终零输出且非拒答/非客户端断开（照常收费，只打类型标记）
)

func (t RequestType) IsValid() bool {
	switch t {
	case RequestTypeUnknown, RequestTypeSync, RequestTypeStream, RequestTypeWSV2, RequestTypeCyberBlocked, RequestTypeLive, RequestTypeClaudeRefusal, RequestTypeUpstreamZeroOutput:
		return true
	default:
		return false
	}
}

func (t RequestType) Normalize() RequestType {
	if t.IsValid() {
		return t
	}
	return RequestTypeUnknown
}

func (t RequestType) String() string {
	switch t.Normalize() {
	case RequestTypeSync:
		return "sync"
	case RequestTypeStream:
		return "stream"
	case RequestTypeWSV2:
		return "ws_v2"
	case RequestTypeCyberBlocked:
		return "cyber"
	case RequestTypeLive:
		return "live"
	case RequestTypeClaudeRefusal:
		return "claude_refusal"
	case RequestTypeUpstreamZeroOutput:
		return "upstream_zero_output"
	default:
		return "unknown"
	}
}

func RequestTypeFromInt16(v int16) RequestType {
	return RequestType(v).Normalize()
}

func ParseUsageRequestType(value string) (RequestType, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "unknown":
		return RequestTypeUnknown, nil
	case "sync":
		return RequestTypeSync, nil
	case "stream":
		return RequestTypeStream, nil
	case "ws_v2":
		return RequestTypeWSV2, nil
	case "cyber":
		return RequestTypeCyberBlocked, nil
	case "live":
		return RequestTypeLive, nil
	case "claude_refusal":
		return RequestTypeClaudeRefusal, nil
	case "upstream_zero_output":
		return RequestTypeUpstreamZeroOutput, nil
	default:
		return RequestTypeUnknown, fmt.Errorf("invalid request_type, allowed values: unknown, sync, stream, ws_v2, cyber, live, claude_refusal, upstream_zero_output")
	}
}

func RequestTypeFromLegacy(stream bool, openAIWSMode bool) RequestType {
	if openAIWSMode {
		return RequestTypeWSV2
	}
	if stream {
		return RequestTypeStream
	}
	return RequestTypeSync
}

func ApplyLegacyRequestFields(requestType RequestType, fallbackStream bool, fallbackOpenAIWSMode bool) (stream bool, openAIWSMode bool) {
	switch requestType.Normalize() {
	case RequestTypeSync:
		return false, false
	case RequestTypeStream:
		return true, false
	case RequestTypeWSV2:
		return true, true
	default:
		return fallbackStream, fallbackOpenAIWSMode
	}
}

type UsageLog struct {
	ID        int64
	UserID    int64
	TeamID    *int64
	APIKeyID  int64
	AccountID int64
	RequestID string
	// ResponseRequestID records the final X-Request-Id response header returned to the client.
	ResponseRequestID *string
	// ClientRequestID records the X-Client-Request-Id response header returned to the client.
	ClientRequestID *string
	// ResponseMsgID records the Claude/Anthropic response body message id (e.g. msg_...)
	// when the group has save_response_msg_id enabled.
	ResponseMsgID *string
	Model         string
	// RequestedModel is the client-requested model name recorded for stable user/admin display.
	// Empty should be treated as Model for backward compatibility with historical rows.
	RequestedModel string
	// UpstreamModel is the actual model sent to the upstream provider after mapping.
	// Nil means no mapping was applied (requested model was used as-is).
	UpstreamModel *string
	// UpstreamResponseModel is the model declared by the successful upstream
	// response before client-facing model rewrites or protocol conversion.
	UpstreamResponseModel *string
	// UpstreamModelMismatch is nil when no upstream model was observed. Otherwise
	// it compares UpstreamResponseModel with the actual model sent upstream.
	UpstreamModelMismatch *bool
	// ChannelID 渠道 ID
	ChannelID *int64
	// ModelMappingChain 模型映射链，如 "a→b→c"
	ModelMappingChain *string
	// BillingTier 计费层级标签（per_request/image 模式）
	BillingTier *string
	// BillingMode 计费模式：token/image
	BillingMode *string
	// ServiceTier records the billable request tier, e.g. OpenAI "priority" / "flex"
	// or Anthropic "fast".
	ServiceTier *string
	// ServiceTierMultiplier is the multiplier applied to the customer charge of a
	// priority/ultrafast request: the group's override, else the official tier
	// ratio. nil when the row has no premium tier or predates the column.
	ServiceTierMultiplier *float64
	SubsiteID             *int64
	SubsiteFundingMode    *string
	SubsiteBonusDeducted  float64
	// ReasoningEffort is the effective effort recorded for this request after
	// group policy rewriting and model-family remapping (e.g. max -> xhigh).
	// OpenAI: "low" / "medium" / "high" / "xhigh"; Claude: "low" / "medium" / "high" / "max".
	// Nil means not provided / not applicable.
	ReasoningEffort *string
	// RequestedReasoningEffort is the client-requested effort before mapping.
	// Nil means historical rows, or that no explicit/suffix-derived effort was observed.
	RequestedReasoningEffort *string
	// InboundEndpoint is the client-facing API endpoint path, e.g. /v1/chat/completions.
	InboundEndpoint *string
	// UpstreamEndpoint is the normalized upstream endpoint path, e.g. /v1/responses.
	UpstreamEndpoint *string

	GroupID        *int64
	SubscriptionID *int64

	InputTokens         int
	OutputTokens        int
	CacheCreationTokens int
	CacheReadTokens     int

	CacheCreation5mTokens int `gorm:"column:cache_creation_5m_tokens"`
	CacheCreation1hTokens int `gorm:"column:cache_creation_1h_tokens"`

	ImageInputTokens  int
	ImageInputCost    float64
	ImageOutputTokens int
	ImageOutputCost   float64

	InputCost                 float64
	OutputCost                float64
	CacheCreationCost         float64
	CacheReadCost             float64
	TotalCost                 float64
	ActualCost                float64
	RateMultiplier            float64
	LongContextBillingApplied bool
	// AccountRateMultiplier 账号计费倍率快照（nil 表示历史数据，按 1.0 处理）
	AccountRateMultiplier *float64
	// AccountStatsCost 账号统计定价预计算费用（nil = 使用默认公式 total_cost × account_rate_multiplier）
	AccountStatsCost *float64

	BillingType        int8
	RequestType        RequestType
	Stream             bool
	OpenAIWSMode       bool
	NativeCompactionV2 bool
	DurationMs         *int
	FirstTokenMs       *int
	UserAgent          *string
	IPAddress          *string
	// SessionID is the explicit client-provided request correlation identifier
	// (e.g. the session_id / X-Session-Id headers). Nil when the client sent no
	// valid session header. It is never derived from prompt_cache_key or content.
	SessionID *string
	// UpstreamRequestID 是直接上游在响应头中声明的请求标识，只读账户
	// extra.upstream_request_id_header 指定的头；账户未指定头名、WS 轮次
	// 与上游没有该头的路径为 nil。
	UpstreamRequestID *string

	// Cache TTL Override 标记（管理员强制替换了缓存 TTL 计费）
	CacheTTLOverridden bool

	// 图片生成字段
	ImageCount         int
	ImageSize          *string
	ImageInputSize     *string
	ImageOutputSize    *string
	ImageSizeSource    *string
	ImageSizeBreakdown map[string]int
	MediaType          *string

	// 视频生成字段（Grok 视频按秒计费；video_count>0 的行不要求 image_size）
	VideoCount           int
	VideoResolution      *string
	VideoDurationSeconds *int

	// Diagnostic metadata (migration 457)
	DiagFlags          int16
	UpstreamStatusCode *int16
	FailoverAttempts   *int16
	StopReason         *string

	CreatedAt time.Time

	// AssociationsCompact marks association objects as display summaries only.
	// When true, User/APIKey/Group/Subscription carry just the fields needed for
	// list rendering, and the admin DTO emits *_summary fields instead of the
	// full embedded objects.
	AssociationsCompact bool
	AccountNameOnly     bool

	User         *User
	APIKey       *APIKey
	Account      *Account
	Group        *Group
	Subscription *UserSubscription
}

func (u *UsageLog) TotalTokens() int {
	return u.InputTokens + u.OutputTokens + u.CacheCreationTokens + u.CacheReadTokens
}

func (u *UsageLog) EffectiveRequestType() RequestType {
	if u == nil {
		return RequestTypeUnknown
	}
	if normalized := u.RequestType.Normalize(); normalized != RequestTypeUnknown {
		return normalized
	}
	return RequestTypeFromLegacy(u.Stream, u.OpenAIWSMode)
}

func (u *UsageLog) SyncRequestTypeAndLegacyFields() {
	if u == nil {
		return
	}
	requestType := u.EffectiveRequestType()
	u.RequestType = requestType
	u.Stream, u.OpenAIWSMode = ApplyLegacyRequestFields(requestType, u.Stream, u.OpenAIWSMode)
}

// usageLogRequestTypeInput 汇总落库前判定 usage_logs.request_type 所需的全部信号。
// 统一由 resolveUsageLogRequestType 判定，避免在多条网关计费路径里分散拷贝 if 判断。
type usageLogRequestTypeInput struct {
	CurrentType              RequestType
	Stream                   bool
	OpenAIWSMode             bool
	ClaudeRefusal            bool
	PolicyRefusalBilled      bool
	ClientDisconnect         bool
	NonBillableUpstreamError bool
	OutputTokens             int
	UpstreamRequestID        string
	// HasNonTokenOutput 标记本次请求属于天然无文本 output_tokens 的非文本/非生成类调用
	// （如图片/视频/音频/OCR/独立工具/向量嵌入/显式缓存存储/countTokens），不归类为上游零输出。
	HasNonTokenOutput bool
}

// resolveUsageLogRequestType 在计费落库前统一判定 usageLog.RequestType：
//  1. 已显式归类为 CyberBlocked(4) / Live(5) / WSV2(3) 时保持不变；
//  2. 合规/安全策略拒答（Claude 拒答、Gemini promptFeedback.blockReason、DeepSeek/OpenAI 安全拒答，type=6）
//     优先于上游零输出（type=7），避免策略拒答被误标为上游零输出；
//  3. 仅当有效类型为 Sync(1) 或 Stream(2)，且上游已受理（upstream_request_id 非空）、
//     output_tokens==0、非拒答、非客户端断开、非免扣上游错误且非天然无文本输出类型时，
//     归类为 RequestTypeUpstreamZeroOutput(7)；
//  4. 其余场景保持 CurrentType 原值（正常 Sync/Stream 继续在落库时由 legacy 字段推导，
//     保证既有用量行语义不变）。
func resolveUsageLogRequestType(in usageLogRequestTypeInput) RequestType {
	current := in.CurrentType.Normalize()
	if current == RequestTypeCyberBlocked || current == RequestTypeLive || current == RequestTypeWSV2 {
		return current
	}
	if in.ClaudeRefusal || in.PolicyRefusalBilled || current == RequestTypeClaudeRefusal {
		return RequestTypeClaudeRefusal
	}
	effective := current
	if effective == RequestTypeUnknown {
		effective = RequestTypeFromLegacy(in.Stream, in.OpenAIWSMode)
	}
	if (effective == RequestTypeSync || effective == RequestTypeStream) &&
		in.OutputTokens == 0 &&
		!in.ClientDisconnect &&
		!in.NonBillableUpstreamError &&
		!in.HasNonTokenOutput &&
		strings.TrimSpace(in.UpstreamRequestID) != "" {
		return RequestTypeUpstreamZeroOutput
	}
	return in.CurrentType
}

func usageLogUpstreamRequestIDValue(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return strings.TrimSpace(*ptr)
}

func isZeroOutputByDesignEndpoint(inboundEndpoint, upstreamEndpoint string) bool {
	for _, raw := range []string{inboundEndpoint, upstreamEndpoint} {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower == "" {
			continue
		}
		if strings.Contains(lower, "/embeddings") ||
			strings.Contains(lower, ":counttokens") ||
			strings.Contains(lower, ":embedcontent") ||
			strings.Contains(lower, ":batchembedcontents") ||
			strings.Contains(lower, "/cachedcontents") {
			return true
		}
	}
	return false
}
