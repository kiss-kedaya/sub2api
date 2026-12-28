package handler

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func isUpstreamFailoverError(err error) bool {
	var failoverErr *service.UpstreamFailoverError
	return errors.As(err, &failoverErr)
}

// shouldBlockCyberSessionForMark reports whether a cyber/safeguard mark should
// write to the local cyber session-block table. Hard upstream blocks (e.g.
// cyber_policy, Claude HTTP 400/403/SSE-error safeguard blocks) and explicit
// cyber-category refusals (refusal:cyber) block the session; ordinary non-cyber
// HTTP 200 model refusals (stop_reason="refusal") must not lock out the session.
func shouldBlockCyberSessionForMark(mark *service.CyberPolicyMark) bool {
	if mark == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(mark.Code), "refusal") {
		return true
	}
	return strings.Contains(strings.ToLower(mark.EffectiveCategory()), "cyber")
}

func (h *GatewayHandler) gatewayContentModerationService() *service.ContentModerationService {
	if h == nil {
		return nil
	}
	return h.contentModerationService
}

// rejectGatewayCyberSessionBlocked checks the cyber/safeguard session-block
// table before account selection on all GatewayHandler entrypoints (/v1/messages,
// /v1/chat/completions, /v1/responses). Fail-open when disabled or unavailable.
func (h *GatewayHandler) rejectGatewayCyberSessionBlocked(c *gin.Context, apiKey *service.APIKey, body []byte, format cyberSessionBlockFormat) bool {
	if h == nil || apiKey == nil || c == nil || h.gatewayService == nil {
		return false
	}
	requestCtx := context.Background()
	if c.Request != nil {
		requestCtx = c.Request.Context()
	}
	if enabled, _ := h.gatewayService.CyberSessionBlockRuntime(requestCtx); !enabled {
		return false
	}
	clientIP := strings.TrimSpace(ip.GetClientIP(c))
	userAgent := c.GetHeader("User-Agent")
	key := h.gatewayService.FindCyberSessionBlockedForRequest(requestCtx, apiKey.ID, c, body, clientIP, userAgent)
	if key == "" {
		return false
	}
	writeCyberSessionBlockedResponse(c, format)
	return true
}

func (h *GatewayHandler) markGatewayCyberSessionBlocked(ctx context.Context, scopeKey string, keys []string) {
	if h == nil || h.gatewayService == nil || len(keys) == 0 {
		return
	}
	h.gatewayService.MarkCyberSessionBlocked(ctx, scopeKey, keys)
}

// recordGatewayCyberPolicyIfMarked records Claude Safeguard / refusal (and any
// non-delegated cyber_policy mark) with full parity to OpenAI recordCyberPolicyIfMarked:
// session blocking, risk-control log + violation counting + notice/ban emails,
// and request_type=cyber usage row when Forward returned an error without result.
func (h *GatewayHandler) recordGatewayCyberPolicyIfMarked(
	c *gin.Context,
	apiKey *service.APIKey,
	account *service.Account,
	subscription *service.UserSubscription,
	model string,
	forwardErrored bool,
	requestBody []byte,
	precomputedPrompt string,
	quotaPlatform string,
	pricingAt time.Time,
	channelFields service.ChannelUsageFields,
) {
	if h == nil || c == nil {
		return
	}
	mark := service.GetOpsCyberPolicy(c)
	if mark == nil {
		return
	}
	if c.GetBool(cyberPolicyRecordedKey) {
		return
	}
	c.Set(cyberPolicyRecordedKey, true)
	model = clientRequestedModel(c, model)

	requestID := ""
	if c.Request != nil {
		requestID = contentModerationRequestID(c.Request.Context())
	}
	if requestID == "" {
		requestID = c.Writer.Header().Get("X-Request-Id")
	}

	var userID, apiKeyID int64
	var userEmail, apiKeyName, groupName string
	var groupID *int64
	if apiKey != nil {
		apiKeyID = apiKey.ID
		apiKeyName = apiKey.Name
		groupID = apiKey.GroupID
		if apiKey.User != nil {
			userID = apiKey.User.ID
			userEmail = apiKey.User.Email
		}
		if apiKey.Group != nil {
			groupName = apiKey.Group.Name
		}
	}

	inboundEndpoint := GetInboundEndpoint(c)
	upstreamEndpoint := ""
	accountPlatform := ""
	if account != nil {
		accountPlatform = account.Platform
		upstreamEndpoint = GetUpstreamEndpoint(c, account.Platform)
	}
	stream := false
	if v, ok := c.Get(opsStreamKey); ok {
		if b, ok := v.(bool); ok {
			stream = b
		}
	}

	requestCtx := context.Background()
	if c.Request != nil {
		requestCtx = c.Request.Context()
	}
	if strings.TrimSpace(quotaPlatform) == "" {
		quotaPlatform = service.QuotaPlatform(requestCtx, apiKey)
	}

	var userAgent, clientIPStr string
	if c.Request != nil {
		userAgent = c.GetHeader("User-Agent")
		clientIPStr = strings.TrimSpace(ip.GetClientIP(c))
	}
	sessionID := service.ExtractClientSessionID(c)
	upstreamModel := strings.TrimSpace(c.GetString(service.OpsUpstreamModelKey))
	requestPayloadHash := service.HashUsageRequestPayload(requestBody)

	if apiKey != nil && shouldBlockCyberSessionForMark(mark) {
		plan := buildCyberSessionBlockWritePlan(apiKey.ID, c, requestBody)
		if len(plan.keys) > 0 {
			blockCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			h.markGatewayCyberSessionBlocked(blockCtx, plan.scopeKey, plan.keys)
			cancel()
		}
	}

	cmSvc := h.gatewayContentModerationService()
	gwSvc := h.gatewayService
	apiKeySvc := h.apiKeyService

	promptExcerpt := strings.TrimSpace(precomputedPrompt)
	if promptExcerpt == "" && len(requestBody) > 0 {
		promptExcerpt = service.ExtractPostModerationAuditText(
			service.InferContentModerationProtocol(inboundEndpoint, requestBody),
			requestBody,
		)
	}
	recordProvider := mark.EffectiveProvider(accountPlatform)
	recordAction := mark.EffectiveAction()
	recordCategory := mark.EffectiveCategory()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if cmSvc != nil {
			cmSvc.RecordCyberPolicyEvent(ctx, service.CyberPolicyRecordInput{
				RequestID:       requestID,
				UserID:          userID,
				UserEmail:       userEmail,
				APIKeyID:        apiKeyID,
				APIKeyName:      apiKeyName,
				GroupID:         groupID,
				GroupName:       groupName,
				Endpoint:        inboundEndpoint,
				Provider:        recordProvider,
				Action:          recordAction,
				Category:        recordCategory,
				Model:           model,
				Prompt:          promptExcerpt,
				UpstreamMessage: mark.Message,
				UpstreamBody:    mark.Body,
				UpstreamStatus:  mark.UpstreamStatus,
				UpstreamInTok:   mark.UpstreamInTok,
				UpstreamOutTok:  mark.UpstreamOutTok,
			})
		}
		if forwardErrored && gwSvc != nil {
			gwSvc.RecordCyberPolicyUsageLog(ctx, service.GatewayCyberPolicyUsageInput{
				APIKey:             apiKey,
				Account:            account,
				Subscription:       subscription,
				QuotaPlatform:      quotaPlatform,
				RequestID:          requestID,
				Model:              model,
				UpstreamModel:      upstreamModel,
				PricingAt:          pricingAt,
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
				ChannelUsageFields: channelFields,
			})
		}
	}()
}

// recordGatewayOpenAISafetyIfMarked records non-Claude / compatible-provider
// upstream safety rejections or refusals observed on GatewayHandler paths.
func (h *GatewayHandler) recordGatewayOpenAISafetyIfMarked(
	c *gin.Context,
	apiKey *service.APIKey,
	account *service.Account,
	model string,
	requestBody []byte,
	precomputedPrompt ...string,
) {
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
	cmSvc := h.gatewayContentModerationService()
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
