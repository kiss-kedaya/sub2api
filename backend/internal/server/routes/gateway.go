package routes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	iputil "github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/tidwall/sjson"
)

// RegisterGatewayRoutes 注册 API 网关路由（Claude/OpenAI/Gemini 兼容）
func RegisterGatewayRoutes(
	r *gin.Engine,
	h *handler.Handlers,
	apiKeyAuth middleware.APIKeyAuthMiddleware,
	apiKeyService *service.APIKeyService,
	subscriptionService *service.SubscriptionService,
	opsService *service.OpsService,
	settingService *service.SettingService,
	compositeResolver *service.CompositeRouteResolver,
	cfg *config.Config,
	redisClients ...*redis.Client,
) {
	bodyMemoryBudget := pkghttputil.NewBodyMemoryBudget(cfg.Gateway.RequestBodyMemoryBudgetBytes)
	bodyLimit := middleware.RequestBodyLimit(cfg.Gateway.MaxBodySize, bodyMemoryBudget)
	textBodyLimit := middleware.RequestBodyLimit(cfg.Gateway.TextMaxBodySize, bodyMemoryBudget)
	clientRequestID := middleware.ClientRequestID()
	opsErrorLogger := handler.OpsErrorLoggerMiddleware(opsService)
	endpointNorm := handler.InboundEndpointMiddleware()
	var redisClient *redis.Client
	if len(redisClients) > 0 {
		redisClient = redisClients[0]
	}
	ipNotice := middleware.GatewayIPNotice(settingService, redisClient)
	// Risk markers outlive the process only when a shared store exists; without
	// Redis they stay process-local, matching the detector's own degradation.
	service.ConfigureAPIKeyRiskStore(middleware.NewRedisAPIKeyRiskStore(redisClient))
	// The same event must also leave a durable audit row: production runs the
	// process log at ERROR level, so the structured WARN line written by the
	// detector never reaches the operator. Record only enqueues, so the gateway
	// hot path is unaffected.
	if h != nil && h.Admin != nil && h.Admin.AuditLog != nil {
		service.ConfigureAPIKeyRiskAuditSink(h.Admin.AuditLog.AuditService().Record)
	}
	// Distinct-user IP sharing detection runs before the notice middleware.
	// In production (with Redis + Gateway handler), observations are deduplicated
	// and offloaded asynchronously so cross-region Redis RTTs never stall the
	// gateway hot path.
	ipSharingDetector := middleware.NewIPKeySharingDetector(settingService, redisClient).
		WithObserveDedup(60*time.Second, 65536)
	if cfg != nil && cfg.Server.TrustedProxiesConfigured && len(cfg.Server.TrustedProxies) > 0 {
		ipSharingDetector.WithTrustedProxies(cfg.Server.TrustedProxies)
	}
	if redisClient != nil && h != nil && h.Gateway != nil {
		ipSharingDetector.EnableAsyncObserve(32, 4096)
		h.Gateway.RegisterShutdownHook(func(ctx context.Context) {
			ipSharingDetector.Stop(ctx)
		})
	}
	ipSharing := middleware.GatewayIPSharing(settingService, ipSharingDetector, apiKeyService)
	regional := func(c *gin.Context) { c.Next() }
	if h.Admin != nil && h.Admin.Serverless != nil {
		regional = func(c *gin.Context) {
			key, ok := middleware.GetAPIKeyFromContext(c)
			if !ok || key == nil {
				c.Next()
				return
			}
			h.Admin.Serverless.Engine().Route(c, key.ID, iputil.GetTrustedClientIP(c))
		}
	}
	capture := func(c *gin.Context) { c.Next() }
	if h.Admin != nil && h.Admin.RequestCapture != nil {
		capture = middleware.RequestCapture(h.Admin.RequestCapture.Manager)
	}
	// Composite routing runs before the concrete gateway handler. Install the
	// same request mode here so a route/model-list lookup cannot bypass the
	// scheduler snapshot and synchronously query PostgreSQL on a cold/expired
	// cache. The variadic service argument keeps lightweight route tests and
	// alternate embedders source-compatible.
	compositeTarget := compositeTargetPlatformMiddlewareResolved(compositeResolver, h.Gateway, true)
	compositeGeminiTarget := compositeGeminiTargetPlatformMiddleware(compositeResolver, true)

	// 未分组 Key 拦截中间件（按协议格式区分错误响应）
	requireGroupAnthropic := middleware.RequireGroupAssignment(settingService, middleware.AnthropicErrorWriter)
	requireGroupOpenAI := middleware.RequireGroupAssignment(settingService, middleware.OpenAIErrorWriter)
	requireGroupGoogle := middleware.RequireGroupAssignment(settingService, middleware.GoogleErrorWriter)
	filesMaxUploadBytes := int64(256 * 1024 * 1024)
	if cfg != nil {
		if cfg.Gateway.FilesMaxUploadBytes > 0 {
			filesMaxUploadBytes = cfg.Gateway.FilesMaxUploadBytes
		} else if cfg.Gateway.MaxBodySize > 0 && cfg.Gateway.MaxBodySize < filesMaxUploadBytes {
			filesMaxUploadBytes = cfg.Gateway.MaxBodySize
		}
	}
	filesBodyLimit := middleware.RequestBodyLimit(filesMaxUploadBytes)

	// 分组级模型白名单准入：在 apiKeyAuth 之后、compositeTarget 之前，
	// 保证校验发生在合成路由改写与调度之前，且只看客户端书写的模型名。
	groupModelAllowlist := middleware.GroupModelAllowlist()

	// 请求体同名字段歧义拒绝（GHSA-p3r4-jcm3-2hph）：一次性解析器取第一个 model 计费，
	// 重写路径取最后一个转发，两者分叉就能低价计费、高价调用。紧跟白名单之后、
	// 合成路由改写与调度之前拒绝，所有分组生效。
	rejectConflictingFields := middleware.RejectConflictingRequestFields()
	// count_tokens / input_tokens 提前收紧请求体上限：放在 apiKeyAuth 之后、
	// groupModelAllowlist / rejectConflictingFields 预读请求体之前，避免 Grok 组
	// （2 MiB 本地估算上限）与普通 count_tokens（16 MiB 上限）被上游全局 64 MiB
	// bodyLimit 预读进内存造成 DoS。Anthropic/OpenAI 合法 16 MiB 请求不受影响。
	countTokensBodyLimit := countTokensRouteBodyLimitMiddleware(cfg)

	isOpenAIResponsesCompatibleGatewayPlatform := func(c *gin.Context) bool {
		// 国产 OpenAI 兼容供应商与 openai/grok 一样经 OpenAI 网关转发。
		// 判定集中在 service.IsOpenAIResponsesCompatibleGatewayPlatform，路由与测试
		// 共用同一份平台集合，避免「新增平台只改一处」的漂移。
		return service.IsOpenAIResponsesCompatibleGatewayPlatform(getGroupPlatform(c))
	}
	messagesHandler := func(c *gin.Context) {
		if isOpenAIResponsesCompatibleGatewayPlatform(c) {
			h.OpenAIGateway.Messages(c)
			return
		}
		h.Gateway.Messages(c)
	}
	countTokensHandler := func(c *gin.Context) {
		switch getGroupPlatform(c) {
		case service.PlatformOpenAI, service.PlatformKimi, service.PlatformZhipu, service.PlatformDeepseek, service.PlatformMiniMax, service.PlatformCline, service.PlatformCommandCode:
			h.OpenAIGateway.CountTokens(c)
		case service.PlatformGrok:
			h.OpenAIGateway.GrokCountTokens(c)
		default:
			h.Gateway.CountTokens(c)
		}
	}
	codexModelsHandler := func(c *gin.Context) {
		dispatchCodexModelsGateway(c, h.OpenAIGateway.CodexModels, h.Gateway.CodexModels)
	}
	modelsHandler := func(c *gin.Context) {
		if c.Query("client_version") != "" {
			codexModelsHandler(c)
			return
		}
		h.Gateway.Models(c)
	}
	isOpenAIOnlyEndpointGatewayPlatform := func(c *gin.Context) bool {
		return isOpenAIResponsesCompatibleGatewayPlatform(c)
	}
	imagesHandler := func(c *gin.Context) {
		switch getGroupPlatform(c) {
		case service.PlatformOpenAI:
			h.OpenAIGateway.Images(c)
		case service.PlatformGrok:
			h.OpenAIGateway.GrokImages(c)
		default:
			writeUnsupportedGatewayFeature(c, "Images")
		}
	}
	videoGenerationHandler := func(c *gin.Context) {
		if getGroupPlatform(c) == service.PlatformMiniMax {
			h.OpenAIGateway.MiniMaxH3Videos(c)
			return
		}
		// Video status/content lookups below already allow Composite groups; keep
		// task creation aligned so composite keys that route to Grok accounts can
		// submit video generation jobs.
		if grokVideosAPIAllowed(c) {
			h.OpenAIGateway.GrokVideoGeneration(c)
			return
		}
		writeUnsupportedGatewayFeature(c, "Videos")
	}
	videoStatusHandler := func(c *gin.Context) {
		if getGroupPlatform(c) == service.PlatformMiniMax {
			h.OpenAIGateway.MiniMaxH3Videos(c)
			return
		}
		// Video status requests do not carry a model, so composite groups cannot
		// be resolved by compositeTargetPlatformMiddleware. Route them through
		// the Grok handler and let scheduler/account selection enforce capacity.
		if grokVideosAPIAllowed(c) {
			h.OpenAIGateway.GrokVideoStatus(c)
			return
		}
		writeUnsupportedGatewayFeature(c, "Videos")
	}
	videoContentHandler := func(c *gin.Context) {
		if getGroupPlatform(c) == service.PlatformMiniMax {
			h.OpenAIGateway.MiniMaxH3Videos(c)
			return
		}
		// Video content requests do not carry a model, so composite groups cannot
		// be resolved by compositeTargetPlatformMiddleware. Route them through
		// the Grok handler just like video status lookups.
		if grokVideosAPIAllowed(c) {
			h.OpenAIGateway.GrokVideoContent(c)
			return
		}
		writeUnsupportedGatewayFeature(c, "Videos")
	}
	videoEditHandler := func(c *gin.Context) {
		if grokVideosAPIAllowed(c) {
			h.OpenAIGateway.GrokVideoEdit(c)
			return
		}
		writeUnsupportedGatewayFeature(c, "Videos")
	}
	videoExtensionHandler := func(c *gin.Context) {
		if grokVideosAPIAllowed(c) {
			h.OpenAIGateway.GrokVideoExtension(c)
			return
		}
		writeUnsupportedGatewayFeature(c, "Videos")
	}
	embeddingsHandler := func(c *gin.Context) {
		if !isOpenAIOnlyEndpointGatewayPlatform(c) {
			writeUnsupportedGatewayFeature(c, "Embeddings")
			return
		}
		h.OpenAIGateway.Embeddings(c)
	}
	voiceHandler := func(endpoint string) gin.HandlerFunc {
		return grokOnlyGatewayHandler("Voice", func(c *gin.Context) {
			h.OpenAIGateway.GrokVoice(c, endpoint)
		})
	}
	customVoicePathHandler := grokOnlyGatewayHandler("Voice", func(c *gin.Context) {
		h.OpenAIGateway.GrokVoice(c, grokCustomVoiceEndpoint(c))
	})
	realtimeHandler := grokOnlyGatewayHandler("Realtime", func(c *gin.Context) {
		h.OpenAIGateway.GrokRealtime(c)
	})
	webSearchHandler := grokOnlyGatewayHandler("Web Search", func(c *gin.Context) {
		h.Gateway.WebSearch(c)
	})
	xSearchHandler := grokOnlyGatewayHandler("X Search", func(c *gin.Context) {
		h.Gateway.XSearch(c)
	})
	// /responses/*subpath 的子路径会被转发到上游同名端点之后，因此在入口就拒掉
	// 不可转发的子路径，不让它进入调度与转发流程。可转发的判定见
	// service.IsForwardableOpenAIResponsesRequestPath 及 upstream_path_guard.go。
	guardResponsesSubpath := func(next gin.HandlerFunc) gin.HandlerFunc {
		return func(c *gin.Context) {
			if !service.IsForwardableOpenAIResponsesRequestPath(c) {
				service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
					"error": gin.H{
						"type":    "not_found_error",
						"message": "Unsupported responses subpath",
					},
				})
				return
			}
			if service.IsOpenAIResponsesInputTokensRequestPath(c) && isOpenAIResponsesCompatibleGatewayPlatform(c) {
				h.OpenAIGateway.ResponsesInputTokens(c)
				return
			}
			next(c)
		}
	}

	// Legacy /v1/sub2api/* self-service aliases are main-site-only (active subsites
	// return neutral 404 before API-key auth; subsites use neutral /v1/account/*).
	gatewayLegacySub2API := r.Group("/v1/sub2api")
	gatewayLegacySub2API.Use(middleware.NewMainSiteOnlyMiddleware())
	gatewayLegacySub2API.Use(bodyLimit)
	gatewayLegacySub2API.Use(clientRequestID)
	gatewayLegacySub2API.Use(opsErrorLogger)
	gatewayLegacySub2API.Use(endpointNorm)
	gatewayLegacySub2API.Use(gin.HandlerFunc(apiKeyAuth), regional, capture)
	gatewayLegacySub2API.Use(ipSharing)
	gatewayLegacySub2API.Use(ipNotice)
	gatewayLegacySub2API.GET("/billing", h.Gateway.KeyBillingInfo)
	registerLegacySub2APISelfServiceRoutes(gatewayLegacySub2API, h, redisClient)

	// OpenAI Files API (/v1/files, /files) uses a dedicated streaming-safe
	// middleware chain (skipping full-body pre-read middlewares such as
	// RejectConflictingRequestFields, GroupModelAllowlist, CompositeTarget, and
	// RequestCapture) so large multipart video uploads stream directly to
	// bounded disk spooling with O(1) RAM overhead.
	registerOpenAIFilesRoutes := func(group *gin.RouterGroup) {
		group.Use(filesBodyLimit)
		group.Use(clientRequestID)
		group.Use(opsErrorLogger)
		group.Use(endpointNorm)
		group.Use(gin.HandlerFunc(apiKeyAuth), regional)
		group.Use(ipSharing)
		group.Use(ipNotice)
		group.Use(requireGroupOpenAI)
		group.POST("", h.OpenAIGateway.FilesUpload)
		group.GET("", h.OpenAIGateway.FilesList)
		group.GET("/:id/content", h.OpenAIGateway.FilesContent)
		group.GET("/:id", h.OpenAIGateway.FilesGet)
		group.DELETE("/:id", h.OpenAIGateway.FilesDelete)
	}
	registerOpenAIFilesRoutes(r.Group("/v1/files"))
	registerOpenAIFilesRoutes(r.Group("/files"))

	// API网关（Claude API兼容）
	gateway := r.Group("/v1")
	gateway.Use(bodyLimit)
	gateway.Use(clientRequestID)
	gateway.Use(opsErrorLogger)
	gateway.Use(endpointNorm)
	gateway.Use(gin.HandlerFunc(apiKeyAuth), regional, capture)
	gateway.Use(ipSharing)
	gateway.Use(ipNotice)
	gateway.GET("/account/billing", h.Gateway.KeyBillingInfo)
	gateway.GET("/usage/me", middleware.KeyInfoRateLimit(redisClient, "usage_me"), h.Gateway.CodexUsageMe)
	registerKeySelfServiceRoutes(gateway, h, redisClient)
	gateway.Use(countTokensBodyLimit)
	gateway.Use(groupModelAllowlist)
	gateway.Use(rejectConflictingFields)
	gateway.Use(compositeTarget)
	gateway.Use(requireGroupAnthropic)
	{
		// /v1/messages: auto-route based on group platform
		gateway.POST("/messages", messagesHandler)
		// System One carries only JSON text, so it uses the text body limit.
		gateway.POST("/systemone", textBodyLimit, h.Gateway.SystemOne)
		// /v1/messages/count_tokens: OpenAI bridges upstream, Grok estimates
		// locally, and Anthropic-compatible platforms retain their existing path.
		gateway.POST("/messages/count_tokens", countTokensHandler)
		// Codex CLI / Codex app refresh their model picker from the provider's
		// /models endpoint with a client_version query and expect the ChatGPT
		// Codex manifest format; other clients keep the OpenAI-style list.
		gateway.GET("/models", modelsHandler)
		// Single-model discovery never selects the Codex client_version manifest.
		gateway.GET("/models/:model", h.Gateway.Models)
		gateway.GET("/usage", h.Gateway.Usage)
		gateway.POST("/live", h.OpenAIGateway.Live)
		gateway.GET("/live/:call_id", h.OpenAIGateway.LiveSideband)
		// OpenAI Responses API: auto-route based on group platform
		gateway.POST("/responses", func(c *gin.Context) {
			if isOpenAIResponsesCompatibleGatewayPlatform(c) {
				h.OpenAIGateway.Responses(c)
				return
			}
			h.Gateway.Responses(c)
		})
		gateway.POST("/responses/*subpath", guardResponsesSubpath(func(c *gin.Context) {
			if isOpenAIResponsesCompatibleGatewayPlatform(c) {
				h.OpenAIGateway.Responses(c)
				return
			}
			h.Gateway.Responses(c)
		}))
		gateway.POST("/alpha/search", textBodyLimit, h.OpenAIGateway.AlphaSearch)
		// DeepSeek standalone tools (Search / Fetch)：原始 JSON，透传到 deepseek 账号。
		gateway.POST("/tools/search", h.OpenAIGateway.DeepSeekToolsSearch)
		gateway.POST("/tools/fetch", h.OpenAIGateway.DeepSeekToolsFetch)
		gateway.POST("/tools/asr", h.OpenAIGateway.DeepSeekToolsASR)
		gateway.POST("/tools/tts", h.OpenAIGateway.DeepSeekToolsTTS)
		gateway.POST("/tools/ocr", h.OpenAIGateway.DeepSeekToolsOCR)
		gateway.GET("/responses", func(c *gin.Context) {
			h.OpenAIGateway.ResponsesWebSocket(c)
		})
		// OpenAI Chat Completions API: auto-route based on group platform
		gateway.POST("/chat/completions", func(c *gin.Context) {
			if isOpenAIResponsesCompatibleGatewayPlatform(c) {
				h.OpenAIGateway.ChatCompletions(c)
				return
			}
			h.Gateway.ChatCompletions(c)
		})
		gateway.POST("/embeddings", textBodyLimit, embeddingsHandler)
		gateway.POST("/images/generations", imagesHandler)
		gateway.POST("/images/edits", imagesHandler)
		gateway.POST("/images/generations/async", h.AsyncImage.Submit)
		gateway.POST("/images/edits/async", h.AsyncImage.Submit)
		gateway.GET("/images/tasks/:task_id", h.AsyncImage.Get)
		gateway.POST("/images/batches", h.BatchImage.Submit)
		gateway.GET("/images/batches", h.BatchImage.List)
		gateway.GET("/images/batches/models", h.BatchImage.Models)
		gateway.GET("/images/batches/:id", h.BatchImage.Get)
		gateway.GET("/images/batches/:id/items", h.BatchImage.Items)
		gateway.GET("/images/batches/:id/items/:custom_id/content", h.BatchImage.ItemContent)
		gateway.GET("/images/batches/:id/download", h.BatchImage.Download)
		gateway.POST("/images/batches/:id/cancel", h.BatchImage.Cancel)
		gateway.DELETE("/images/batches/:id", h.BatchImage.DeleteRecord)
		gateway.DELETE("/images/batches/:id/outputs", h.BatchImage.DeleteOutputs)
		// OpenAI-compatible clients may create through /videos; xAI receives the
		// canonical /videos/generations route inside the Grok media forwarder.
		gateway.POST("/videos", videoGenerationHandler)
		gateway.POST("/videos/generations", videoGenerationHandler)
		gateway.POST("/videos/edits", videoEditHandler)
		gateway.POST("/videos/extensions", videoExtensionHandler)
		gateway.GET("/videos/generations/:request_id/content", videoContentHandler)
		gateway.GET("/videos/edits/:request_id/content", videoContentHandler)
		gateway.GET("/videos/extensions/:request_id/content", videoContentHandler)
		gateway.GET("/videos/generations/:request_id", videoStatusHandler)
		gateway.GET("/videos/edits/:request_id", videoStatusHandler)
		gateway.GET("/videos/extensions/:request_id", videoStatusHandler)
		gateway.GET("/videos/:request_id", videoStatusHandler)
		gateway.GET("/videos/:request_id/content", videoContentHandler)

		// xAI Voice APIs (Grok platform only): HTTP TTS/STT + Realtime WS.
		// Not part of the creation-center product surface — gateway relay only.
		gateway.POST("/tts", voiceHandler("tts"))
		gateway.POST("/stt", voiceHandler("stt"))
		gateway.POST("/custom-voices", voiceHandler("custom-voices"))
		gateway.GET("/custom-voices", voiceHandler("custom-voices"))
		gateway.GET("/custom-voices/:voice_id/audio", customVoicePathHandler)
		gateway.GET("/custom-voices/:voice_id", customVoicePathHandler)
		gateway.PATCH("/custom-voices/:voice_id", customVoicePathHandler)
		gateway.DELETE("/custom-voices/:voice_id", customVoicePathHandler)
		gateway.GET("/realtime", realtimeHandler)
		gateway.POST("/web_search", webSearchHandler)
		gateway.POST("/x_search", xSearchHandler)
	}

	// Ark native task management keeps ordinary key authentication and routing.
	ark := r.Group("/api/v3")
	ark.Use(bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth))
	ark.Use(capture, ipSharing, ipNotice, groupModelAllowlist, rejectConflictingFields, compositeTarget)
	ark.POST("/contents/generations/tasks", h.OpenAIGateway.SeedanceTasks)
	ark.GET("/contents/generations/tasks/:task_id", h.OpenAIGateway.SeedanceTasks)
	ark.DELETE("/contents/generations/tasks/:task_id", h.OpenAIGateway.SeedanceTasks)
	ark.GET("/contents/generations/tasks/:task_id/content", h.OpenAIGateway.SeedanceTasks)

	// Gemini 原生 API 兼容层（Gemini SDK/CLI 直连）
	gemini := r.Group("/v1beta")
	gemini.Use(bodyLimit)
	gemini.Use(clientRequestID)
	gemini.Use(opsErrorLogger)
	gemini.Use(endpointNorm)
	gemini.Use(middleware.APIKeyAuthWithSubscriptionGoogle(apiKeyService, subscriptionService, cfg))
	gemini.Use(capture, ipSharing, ipNotice)
	gemini.Use(groupModelAllowlist)
	gemini.Use(rejectConflictingFields)
	gemini.Use(compositeGeminiTarget)
	gemini.Use(requireGroupGoogle)
	gemini.POST("/cachedContents", h.Gateway.GeminiCachedContentsCreate)
	gemini.GET("/cachedContents", h.Gateway.GeminiCachedContentsList)
	gemini.GET("/cachedContents/:cacheID", h.Gateway.GeminiCachedContentsGet)
	gemini.PATCH("/cachedContents/:cacheID", h.Gateway.GeminiCachedContentsPatch)
	gemini.DELETE("/cachedContents/:cacheID", h.Gateway.GeminiCachedContentsDelete)

	{
		gemini.GET("/models", h.Gateway.GeminiV1BetaListModels)
		gemini.GET("/models/:model", h.Gateway.GeminiV1BetaGetModel)
		// Gin treats ":" as a param marker, but Gemini uses "{model}:{action}" in the same segment.
		gemini.POST("/models/*modelAction", h.Gateway.GeminiV1BetaModels)
	}

	// OpenAI Responses API（不带v1前缀的别名）— auto-route based on group platform
	responsesHandler := func(c *gin.Context) {
		if isOpenAIResponsesCompatibleGatewayPlatform(c) {
			h.OpenAIGateway.Responses(c)
			return
		}
		h.Gateway.Responses(c)
	}
	// 根路径别名共用中间件链：白名单准入在 apiKeyAuth 之后、compositeTarget
	// 之前，避免逐条路由手工维护链导致漏挂。
	rootRoute := func(method, path string, limit gin.HandlerFunc, handler gin.HandlerFunc) {
		r.Handle(method, path, limit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), regional, capture, ipSharing, ipNotice, countTokensBodyLimit, groupModelAllowlist, rejectConflictingFields, compositeTarget, requireGroupAnthropic, handler)
	}
	rootRoute(http.MethodPost, "/responses", bodyLimit, responsesHandler)
	rootRoute(http.MethodPost, "/responses/*subpath", bodyLimit, guardResponsesSubpath(responsesHandler))
	rootRoute(http.MethodPost, "/alpha/search", textBodyLimit, h.OpenAIGateway.AlphaSearch)
	rootRoute(http.MethodPost, "/tools/search", bodyLimit, h.OpenAIGateway.DeepSeekToolsSearch)
	rootRoute(http.MethodPost, "/tools/fetch", bodyLimit, h.OpenAIGateway.DeepSeekToolsFetch)
	rootRoute(http.MethodGet, "/responses", bodyLimit, func(c *gin.Context) {
		h.OpenAIGateway.ResponsesWebSocket(c)
	})
	rootRoute(http.MethodGet, "/models", bodyLimit, modelsHandler)
	rootRoute(http.MethodGet, "/models/:model", bodyLimit, h.Gateway.Models)
	// Codex 0.178+ gateway usage endpoint alias (base_url without /v1). Mounted
	// directly with API-key auth + per-key rate limit, leaving SPA /usage untouched.
	r.GET("/usage/me", bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), regional, capture, ipSharing, ipNotice, middleware.KeyInfoRateLimit(redisClient, "usage_me"), h.Gateway.CodexUsageMe)
	rootRoute(http.MethodPost, "/messages", bodyLimit, messagesHandler)
	rootRoute(http.MethodPost, "/messages/count_tokens", bodyLimit, countTokensHandler)
	// Anthropic SDK base_url 兼容前缀（例如 DeepSeek 官方文档 https://<host>/anthropic
	// 发出的 GET /anthropic/v1/models、POST /anthropic/v1/messages 及 /anthropic/messages、count_tokens 别名），
	// 完全复用 /v1 的中间件链与按分组平台分发逻辑。
	anthropicV1 := r.Group("/anthropic/v1")
	anthropicV1.Use(bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), regional, capture, ipSharing, ipNotice, countTokensBodyLimit, groupModelAllowlist, rejectConflictingFields, compositeTarget, requireGroupAnthropic)
	{
		anthropicV1.GET("/models", modelsHandler)
		anthropicV1.GET("/models/:model", h.Gateway.Models)
		anthropicV1.POST("/messages", messagesHandler)
		anthropicV1.POST("/messages/count_tokens", countTokensHandler)
	}
	rootRoute(http.MethodPost, "/anthropic/messages", bodyLimit, messagesHandler)
	rootRoute(http.MethodPost, "/anthropic/messages/count_tokens", bodyLimit, countTokensHandler)
	codexDirect := r.Group("/backend-api/codex")
	codexDirect.Use(bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), regional, capture, ipSharing, ipNotice, countTokensBodyLimit, groupModelAllowlist, rejectConflictingFields, compositeTarget, requireGroupAnthropic)
	{
		codexDirect.POST("/realtime/calls", h.OpenAIGateway.Live)
		codexDirect.GET("/:call_id", h.OpenAIGateway.LiveSideband)
		codexDirect.POST("/responses", responsesHandler)
		codexDirect.POST("/responses/*subpath", guardResponsesSubpath(responsesHandler))
		codexDirect.POST("/alpha/search", textBodyLimit, h.OpenAIGateway.AlphaSearch)
		codexDirect.GET("/responses", func(c *gin.Context) {
			h.OpenAIGateway.ResponsesWebSocket(c)
		})
		codexDirect.GET("/models", codexModelsHandler)
	}
	// OpenAI Chat Completions API（不带v1前缀的别名）— auto-route based on group platform
	rootRoute(http.MethodPost, "/chat/completions", bodyLimit, func(c *gin.Context) {
		if isOpenAIResponsesCompatibleGatewayPlatform(c) {
			h.OpenAIGateway.ChatCompletions(c)
			return
		}
		h.Gateway.ChatCompletions(c)
	})
	rootRoute(http.MethodPost, "/embeddings", textBodyLimit, embeddingsHandler)
	rootRoute(http.MethodPost, "/images/generations", bodyLimit, imagesHandler)
	rootRoute(http.MethodPost, "/images/edits", bodyLimit, imagesHandler)
	rootRoute(http.MethodPost, "/images/generations/async", bodyLimit, h.AsyncImage.Submit)
	rootRoute(http.MethodPost, "/images/edits/async", bodyLimit, h.AsyncImage.Submit)
	rootRoute(http.MethodGet, "/images/tasks/:task_id", bodyLimit, h.AsyncImage.Get)
	rootRoute(http.MethodPost, "/videos", bodyLimit, videoGenerationHandler)
	rootRoute(http.MethodPost, "/videos/generations", bodyLimit, videoGenerationHandler)
	rootRoute(http.MethodPost, "/videos/edits", bodyLimit, videoEditHandler)
	rootRoute(http.MethodPost, "/videos/extensions", bodyLimit, videoExtensionHandler)
	rootRoute(http.MethodGet, "/videos/generations/:request_id/content", bodyLimit, videoContentHandler)
	rootRoute(http.MethodGet, "/videos/edits/:request_id/content", bodyLimit, videoContentHandler)
	rootRoute(http.MethodGet, "/videos/extensions/:request_id/content", bodyLimit, videoContentHandler)
	rootRoute(http.MethodGet, "/videos/generations/:request_id", bodyLimit, videoStatusHandler)
	rootRoute(http.MethodGet, "/videos/edits/:request_id", bodyLimit, videoStatusHandler)
	rootRoute(http.MethodGet, "/videos/extensions/:request_id", bodyLimit, videoStatusHandler)
	rootRoute(http.MethodGet, "/videos/:request_id", bodyLimit, videoStatusHandler)
	rootRoute(http.MethodGet, "/videos/:request_id/content", bodyLimit, videoContentHandler)

	rootRoute(http.MethodPost, "/tts", bodyLimit, voiceHandler("tts"))
	rootRoute(http.MethodPost, "/stt", bodyLimit, voiceHandler("stt"))
	rootRoute(http.MethodPost, "/custom-voices", bodyLimit, voiceHandler("custom-voices"))
	rootRoute(http.MethodGet, "/custom-voices", bodyLimit, voiceHandler("custom-voices"))
	rootRoute(http.MethodGet, "/custom-voices/:voice_id/audio", bodyLimit, customVoicePathHandler)
	rootRoute(http.MethodGet, "/custom-voices/:voice_id", bodyLimit, customVoicePathHandler)
	rootRoute(http.MethodPatch, "/custom-voices/:voice_id", bodyLimit, customVoicePathHandler)
	rootRoute(http.MethodDelete, "/custom-voices/:voice_id", bodyLimit, customVoicePathHandler)
	rootRoute(http.MethodGet, "/realtime", bodyLimit, realtimeHandler)
	rootRoute(http.MethodPost, "/web_search", bodyLimit, webSearchHandler)
	rootRoute(http.MethodPost, "/x_search", bodyLimit, xSearchHandler)

	// Antigravity 模型列表
	r.GET("/antigravity/models", gin.HandlerFunc(apiKeyAuth), regional, capture, ipSharing, ipNotice, requireGroupAnthropic, h.Gateway.AntigravityModels)

	// Antigravity 专用路由（仅使用 antigravity 账户，不混合调度）
	antigravityV1 := r.Group("/antigravity/v1")
	antigravityV1.Use(bodyLimit)
	antigravityV1.Use(clientRequestID)
	antigravityV1.Use(opsErrorLogger)
	antigravityV1.Use(endpointNorm)
	antigravityV1.Use(middleware.ForcePlatform(service.PlatformAntigravity))
	antigravityV1.Use(gin.HandlerFunc(apiKeyAuth), capture)
	antigravityV1.Use(ipSharing)
	antigravityV1.Use(ipNotice)
	antigravityV1.Use(countTokensBodyLimit)
	antigravityV1.Use(groupModelAllowlist)
	antigravityV1.Use(rejectConflictingFields)
	antigravityV1.Use(requireGroupAnthropic)
	{
		antigravityV1.POST("/messages", h.Gateway.Messages)
		antigravityV1.POST("/messages/count_tokens", h.Gateway.CountTokens)
		antigravityV1.GET("/models", h.Gateway.AntigravityModels)
		antigravityV1.GET("/usage", h.Gateway.Usage)
	}

	antigravityV1Beta := r.Group("/antigravity/v1beta")
	antigravityV1Beta.Use(bodyLimit)
	antigravityV1Beta.Use(clientRequestID)
	antigravityV1Beta.Use(opsErrorLogger)
	antigravityV1Beta.Use(endpointNorm)
	antigravityV1Beta.Use(middleware.ForcePlatform(service.PlatformAntigravity))
	antigravityV1Beta.Use(middleware.APIKeyAuthWithSubscriptionGoogle(apiKeyService, subscriptionService, cfg), capture)
	antigravityV1Beta.Use(ipSharing)
	antigravityV1Beta.Use(ipNotice)
	antigravityV1Beta.Use(groupModelAllowlist)
	antigravityV1Beta.Use(rejectConflictingFields)
	antigravityV1Beta.Use(requireGroupGoogle)
	{
		antigravityV1Beta.GET("/models", h.Gateway.GeminiV1BetaListModels)
		antigravityV1Beta.GET("/models/:model", h.Gateway.GeminiV1BetaGetModel)
		antigravityV1Beta.POST("/models/*modelAction", h.Gateway.GeminiV1BetaModels)
	}

}

func writeUnsupportedGatewayFeature(c *gin.Context, feature string) {
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
	c.JSON(http.StatusNotFound, gin.H{
		"error": gin.H{
			"type":    "not_found_error",
			"message": feature + " API is not supported for this platform",
		},
	})
}

func grokOnlyGatewayHandler(feature string, next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if getGroupPlatform(c) != service.PlatformGrok {
			writeUnsupportedGatewayFeature(c, feature)
			return
		}
		next(c)
	}
}

func dispatchCodexModelsGateway(c *gin.Context, openAIHandler, generatedHandler gin.HandlerFunc) {
	if getGroupPlatform(c) == service.PlatformOpenAI {
		openAIHandler(c)
		return
	}
	generatedHandler(c)
}

// getGroupPlatform extracts the group platform from the API Key stored in context.
func getGroupPlatform(c *gin.Context) string {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey.Group == nil {
		return ""
	}
	if platform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok {
		return platform
	}
	return apiKey.Group.Platform
}

// grokVideosAPIAllowed reports whether this request may use Grok /v1/videos.
// Smart-routing keys bind several groups and resolve grok-imagine-video against
// OpenAI first; the Videos API still has to accept them.
func grokVideosAPIAllowed(c *gin.Context) bool {
	platform := getGroupPlatform(c)
	if platform == service.PlatformGrok || platform == service.PlatformComposite {
		return true
	}
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		return false
	}
	if apiKey.Group != nil && (apiKey.Group.Platform == service.PlatformGrok || apiKey.Group.Platform == service.PlatformComposite) {
		return true
	}
	if !apiKey.UsesRequestTargetPlatform() {
		return false
	}
	if c.Request == nil {
		return false
	}
	if c.Request.Method == http.MethodGet {
		return true
	}
	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		return false
	}
	requestmodel.ResetRequestBody(c.Request, body)
	model := requestmodel.FromBodyForRoute(c.FullPath(), c.GetHeader("Content-Type"), body)
	return xai.IsGrokImagineVideoModel(model)
}

func compositeTargetPlatformMiddleware(resolver *service.CompositeRouteResolver, snapshotOnly ...bool) gin.HandlerFunc {
	return compositeTargetPlatformMiddlewareResolved(resolver, nil, snapshotOnly...)
}

func compositeTargetPlatformMiddlewareResolved(resolver *service.CompositeRouteResolver, upstream service.UpstreamPlatformResolver, snapshotOnly ...bool) gin.HandlerFunc {
	if resolver == nil {
		resolver = service.NewCompositeRouteResolver(nil)
	}
	return func(c *gin.Context) {
		if !prepareCompositeTargetPlatform(c, resolver, upstream, snapshotOnly...) {
			return
		}
		c.Next()
	}
}

func prepareCompositeTargetPlatform(c *gin.Context, resolver *service.CompositeRouteResolver, upstream service.UpstreamPlatformResolver, snapshotOnly ...bool) bool {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.Group == nil {
		return true
	}
	if !apiKey.UsesRequestTargetPlatform() && upstream == nil {
		return true
	}
	if c.Request == nil || c.Request.Method == http.MethodGet {
		return true
	}
	if len(snapshotOnly) > 0 && snapshotOnly[0] {
		c.Request = c.Request.WithContext(service.WithSchedulerSnapshotOnly(c.Request.Context()))
	}

	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if middleware.RejectRequestBodyReadError(c, "middleware.composite_route", err) {
			return false
		}
		middleware.AbortWithRequestBodyReadFailure(c, "middleware.composite_route", err)
		return false
	}

	// Live 入口按 session.model 分发并改写（与白名单准入、Live handler 的
	// 解析保持一致），避免顶层 model 别名与 session 模型不一致时改错对象。
	routePath := c.FullPath()
	model := requestmodel.FromBodyForRoute(routePath, c.GetHeader("Content-Type"), body)
	if apiKey.Group.Platform == service.PlatformComposite {
		if model != "" {
			decision, err := resolver.Resolve(c.Request.Context(), apiKey.Group.ID, model, compositeRouteEndpointForPath(c.Request.URL.Path))
			if err != nil {
				status := http.StatusInternalServerError
				if errors.Is(err, service.ErrCompositeRouteCacheNotReady) {
					// A cold immutable projection is a transient readiness condition.
					// Returning 503 lets clients retry after the background refresh,
					// while avoiding accidental detector routing that could bypass an
					// explicit administrator route.
					status = http.StatusServiceUnavailable
					c.Header("Retry-After", "1")
				}
				c.JSON(status, gin.H{"error": gin.H{"type": "server_error", "message": "Failed to resolve composite model route"}})
				c.Abort()
				return false
			}
			if decision.Matched {
				if upstreamModel := strings.TrimSpace(decision.UpstreamModel); upstreamModel != "" && apiKey.IsModelDisabledBySubsiteAtIngress(upstreamModel) {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					middleware.MarkIngressRejected(c, middleware.IngressRejectModelNotAllowed)
					middleware.GroupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, fmt.Sprintf("Model %q is not available for this group", model))
					c.Abort()
					return false
				}
				c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
				if upstreamModel := strings.TrimSpace(decision.UpstreamModel); upstreamModel != "" && upstreamModel != model && service.ValidJSONBytes(body) {
					if _, modelPath := requestmodel.JSONModelPathForRoute(routePath, body); modelPath != "" {
						if rewritten, rewriteErr := sjson.SetBytes(body, modelPath, upstreamModel); rewriteErr == nil {
							body = rewritten
						}
					}
				}
			}
		}
	} else if model != "" {
		if upstream != nil {
			if platform, ok := upstream.UpstreamPlatformForModel(c.Request.Context(), apiKey, model); ok {
				c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), platform))
			}
		} else if platform, ok := service.DetectModelPlatform(model); ok {
			c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), platform))
		}
	}
	requestmodel.ResetRequestBody(c.Request, body)
	return true
}

func compositeGeminiTargetPlatformMiddleware(resolver *service.CompositeRouteResolver, snapshotOnly ...bool) gin.HandlerFunc {
	if resolver == nil {
		resolver = service.NewCompositeRouteResolver(nil)
	}
	return func(c *gin.Context) {
		if len(snapshotOnly) > 0 && snapshotOnly[0] && c.Request != nil {
			c.Request = c.Request.WithContext(service.WithSchedulerSnapshotOnly(c.Request.Context()))
		}
		apiKey, ok := middleware.GetAPIKeyFromContext(c)
		if ok && apiKey != nil && apiKey.Group != nil && apiKey.UsesRequestTargetPlatform() {
			if apiKey.Group.Platform == service.PlatformComposite {
				model := compositeGeminiModelFromParams(c)
				if model != "" {
					decision, err := resolver.Resolve(c.Request.Context(), apiKey.Group.ID, model, service.CompositeRouteEndpointGemini)
					if err != nil {
						status := http.StatusInternalServerError
						if errors.Is(err, service.ErrCompositeRouteCacheNotReady) {
							status = http.StatusServiceUnavailable
							c.Header("Retry-After", "1")
						}
						c.JSON(status, gin.H{"error": gin.H{"type": "server_error", "message": "Failed to resolve composite model route"}})
						c.Abort()
						return
					}
					if decision.Matched {
						if upstreamModel := strings.TrimSpace(decision.UpstreamModel); upstreamModel != "" && apiKey.IsModelDisabledBySubsiteAtIngress(upstreamModel) {
							service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
							middleware.MarkIngressRejected(c, middleware.IngressRejectModelNotAllowed)
							middleware.GoogleErrorWriter(c, http.StatusNotFound, fmt.Sprintf("Model %q is not available for this group", model))
							c.Abort()
							return
						}
						c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
					}
				}
			}
			if _, resolved := service.ResolvedTargetPlatformFromContext(c.Request.Context()); !resolved {
				c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), service.PlatformGemini))
			}
		}
		c.Next()
	}
}

// grokCustomVoiceEndpoint derives the upstream Voice endpoint for the
// /custom-voices/:voice_id[/audio] routes.
//
// The /audio suffix must be decided from the matched route template, not from
// the raw URL path: a voice literally named "audio" makes GET
// /custom-voices/audio match /custom-voices/:voice_id, and a raw-path suffix
// check would rewrite it to custom-voices/audio/audio — turning a profile
// lookup into an audio download.
func grokCustomVoiceEndpoint(c *gin.Context) string {
	endpoint := "custom-voices/" + c.Param("voice_id")
	if strings.HasSuffix(c.FullPath(), "/:voice_id/audio") {
		endpoint += "/audio"
	}
	return endpoint
}

func compositeGeminiModelFromParams(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if model := strings.TrimSpace(c.Param("model")); model != "" {
		return model
	}
	modelAction := strings.TrimPrefix(strings.TrimSpace(c.Param("modelAction")), "/")
	if modelAction == "" {
		return ""
	}
	if idx := strings.LastIndex(modelAction, ":"); idx >= 0 {
		return strings.TrimSpace(modelAction[:idx])
	}
	return modelAction
}

func compositeRouteEndpointForPath(path string) string {
	switch {
	case strings.Contains(path, "/messages/count_tokens"):
		return service.CompositeRouteEndpointCountTokens
	case strings.Contains(path, "/messages"):
		return service.CompositeRouteEndpointMessages
	case strings.Contains(path, "/responses"),
		strings.Contains(path, "/alpha/search"),
		strings.Contains(path, "/realtime/calls"),
		strings.HasSuffix(strings.TrimRight(path, "/"), "/live"):
		return service.CompositeRouteEndpointResponses
	case strings.Contains(path, "/chat/completions"):
		return service.CompositeRouteEndpointChatCompletions
	case strings.Contains(path, "/embeddings"):
		return service.CompositeRouteEndpointEmbeddings
	case strings.Contains(path, "/images/"):
		return service.CompositeRouteEndpointImages
	case strings.Contains(path, "/v1beta/"):
		return service.CompositeRouteEndpointGemini
	default:
		return service.CompositeRouteEndpointAny
	}
}

const (
	routeCountTokensMaxBodySize     int64 = 16 << 20 // 16 MiB (preserves Anthropic/OpenAI count_tokens)
	routeGrokCountTokensMaxBodySize int64 = 2 << 20  // 2 MiB strict early cap for local-tiktoken Grok routes
)

// countTokensRouteBodyLimitMiddleware tightens request body limits for
// count_tokens / responses input_tokens routes after apiKeyAuth (when the
// group's platform is known) and BEFORE groupModelAllowlist /
// rejectConflictingFields / compositeTarget pre-read the request body.
func countTokensRouteBodyLimitMiddleware(cfg *config.Config) gin.HandlerFunc {
	cfgLimit := int64(0)
	if cfg != nil && cfg.Gateway.MaxBodySize > 0 {
		cfgLimit = cfg.Gateway.MaxBodySize
	}
	effectiveLimit := func(hard int64) int64 {
		if cfgLimit > 0 && cfgLimit < hard {
			return cfgLimit
		}
		return hard
	}
	return func(c *gin.Context) {
		if c == nil || c.Request == nil || c.Request.Method != http.MethodPost {
			c.Next()
			return
		}
		path := ""
		if c.Request.URL != nil {
			path = strings.TrimRight(c.Request.URL.Path, "/")
		}
		var (
			limit     int64
			anthropic bool
		)
		switch {
		case path == "/v1/messages/count_tokens" ||
			path == "/messages/count_tokens" ||
			path == "/anthropic/v1/messages/count_tokens" ||
			path == "/anthropic/messages/count_tokens" ||
			path == "/antigravity/v1/messages/count_tokens":
			anthropic = true
			if getGroupPlatform(c) == service.PlatformGrok {
				limit = effectiveLimit(routeGrokCountTokensMaxBodySize)
			} else {
				limit = effectiveLimit(routeCountTokensMaxBodySize)
			}
		case service.IsOpenAIResponsesInputTokensRequestPath(c):
			limit = effectiveLimit(routeCountTokensMaxBodySize)
		default:
			c.Next()
			return
		}
		if limit <= 0 {
			c.Next()
			return
		}
		// Enforce the route limit on decompressed bytes as well so gzip/deflate/zstd
		// bombs cannot expand past limit inside groupModelAllowlist or
		// rejectConflictingFields before reaching the handler.
		c.Request = c.Request.WithContext(pkghttputil.WithRequestDecompressedBodyLimit(c.Request.Context(), limit))
		if c.Request.ContentLength > limit {
			abortCountTokensBodyTooLarge(c, limit, anthropic)
			return
		}
		if c.Request.Body != nil {
			if preread, ok := c.Request.Body.(*pkghttputil.PrereadBody); ok {
				if int64(len(preread.Bytes())) > limit {
					abortCountTokensBodyTooLarge(c, limit, anthropic)
					return
				}
			} else {
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
			}
		}
		c.Next()
	}
}

func abortCountTokensBodyTooLarge(c *gin.Context, limit int64, anthropic bool) {
	msg := "Request body too large"
	if limit >= 1<<20 {
		msg = "Request body too large, limit is " + stringInt64(limit/(1<<20)) + "MB"
	}
	if anthropic {
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": msg,
			},
		})
		return
	}
	c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{
		"error": gin.H{
			"type":    "invalid_request_error",
			"message": msg,
		},
	})
}

func stringInt64(n int64) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
