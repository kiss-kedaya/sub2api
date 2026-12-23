package server

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/web"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const frameSrcRefreshTimeout = 5 * time.Second

// upstreamMonitorStarted guards the sampler against repeated router setup in tests.
var upstreamMonitorStarted atomic.Bool

// upstreamChannelStarted guards the announcement sync loop against repeated
// router setup in tests.
var upstreamChannelStarted atomic.Bool

var (
	routerFallbackShutdownMu    sync.Mutex
	routerFallbackShutdownHooks []func(context.Context)
)

// registerRouterShutdownHook wires a router-owned background task stop hook into
// GatewayHandler's graceful shutdown registry (invoked by app.Cleanup before
// Redis/PostgreSQL close). When GatewayHandler is absent (e.g. lightweight setup),
// hooks are retained in a package fallback list drained by ShutdownRouterTasks.
func registerRouterShutdownHook(handlers *handler.Handlers, fn func(context.Context)) {
	if fn == nil {
		return
	}
	var once sync.Once
	wrapped := func(ctx context.Context) {
		once.Do(func() {
			fn(ctx)
		})
	}
	if handlers != nil && handlers.Gateway != nil {
		handlers.Gateway.RegisterShutdownHook(wrapped)
		return
	}
	routerFallbackShutdownMu.Lock()
	routerFallbackShutdownHooks = append(routerFallbackShutdownHooks, wrapped)
	routerFallbackShutdownMu.Unlock()
}

// ShutdownRouterTasks drains any router-owned fallback shutdown hooks.
// Production servers also invoke GatewayHandler-registered hooks during
// app.Cleanup(); calling ShutdownRouterTasks on shutdown ensures background
// router goroutines stop cleanly even if GatewayHandler was nil.
func ShutdownRouterTasks(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	routerFallbackShutdownMu.Lock()
	hooks := routerFallbackShutdownHooks
	routerFallbackShutdownHooks = nil
	routerFallbackShutdownMu.Unlock()

	var wg sync.WaitGroup
	for _, fn := range hooks {
		if fn == nil {
			continue
		}
		hook := fn
		wg.Add(1)
		go func() {
			defer wg.Done()
			hook(ctx)
		}()
	}
	wg.Wait()
}

func startRouterLoopWithShutdown(handlers *handler.Handlers, started *atomic.Bool, start func(context.Context)) {
	if started != nil && started.Swap(true) {
		return
	}
	loopCtx, cancelLoop := context.WithCancel(context.Background())
	start(loopCtx)
	registerRouterShutdownHook(handlers, func(context.Context) {
		cancelLoop()
		if started != nil {
			started.Store(false)
		}
	})
}

func startLegacyAdminAPIKeyNoticeWithShutdown(handlers *handler.Handlers, settingService *service.SettingService, run func(context.Context, *service.SettingService)) {
	if settingService == nil || run == nil {
		return
	}
	noticeCtx, cancelNotice := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(noticeCtx, settingService)
	}()
	registerRouterShutdownHook(handlers, func(shutdownCtx context.Context) {
		cancelNotice()
		if shutdownCtx == nil {
			<-done
			return
		}
		select {
		case <-done:
		case <-shutdownCtx.Done():
		}
	})
}

// configureAccountVerificationBudgets 装配账号维度的校验失败预算（Redis 滑动窗口，60 秒内
// 最多 5 次，成功清零，按用户 ID 而不是 IP）：
//   - 2FA 桶：/auth/login/2fa、/user/totp/step-up、/user/totp/enable、/user/totp/disable、
//     Passkey step-up；
//   - API Key 登录密码因子的独立桶：创建 / 轮换 / 封存 / 二次查看里的密码校验。
//
// 抽成函数是为了能单测「装配没漏接」；redisClient 为 nil（单机 / 单测）时什么都不装配。
func configureAccountVerificationBudgets(handlers *handler.Handlers, redisClient *redis.Client) {
	if redisClient == nil || handlers == nil {
		return
	}
	twoFactorLimiter := middleware2.NewTwoFactorRateLimiter(redisClient)
	if handlers.Auth != nil {
		handlers.Auth.SetTwoFactorRateLimiter(twoFactorLimiter)
	}
	if handlers.Totp != nil {
		handlers.Totp.SetTwoFactorRateLimiter(twoFactorLimiter)
		handlers.Totp.SetPasswordAttemptLimiter(middleware2.NewTotpSetupPasswordRateLimiter(redisClient))
	}
	if handlers.User != nil {
		handlers.User.SetPasswordAttemptLimiter(middleware2.NewPasswordChangeRateLimiter(redisClient))
	}
	if handlers.Passkey != nil {
		handlers.Passkey.SetTwoFactorRateLimiter(twoFactorLimiter)
		handlers.Passkey.SetPasswordAttemptLimiter(middleware2.NewAPIKeyPasswordRateLimiter(redisClient))
	}
	if handlers.APIKey != nil {
		handlers.APIKey.SetPasswordAttemptLimiter(middleware2.NewAPIKeyPasswordRateLimiter(redisClient))
	}
	if handlers.Team != nil {
		handlers.Team.SetPasswordAttemptLimiter(middleware2.NewAPIKeyPasswordRateLimiter(redisClient))
	}
	if handlers.TeamAPIKey != nil {
		handlers.TeamAPIKey.SetPasswordAttemptLimiter(middleware2.NewAPIKeyPasswordRateLimiter(redisClient))
	}
}

// configureProfileFeatureGates 装配用户端个人设置与推送相关的系统功能开关依赖。
func configureProfileFeatureGates(handlers *handler.Handlers, settingService *service.SettingService) {
	if handlers == nil || settingService == nil {
		return
	}
	if handlers.APIKey != nil {
		handlers.APIKey.SetVerificationSettingService(settingService)
	}
	if handlers.Bark != nil {
		handlers.Bark.SetSettingService(settingService)
	}
	if handlers.WebhookNotify != nil {
		handlers.WebhookNotify.SetSettingService(settingService)
	}
}

// SetupRouter 配置路由器中间件和路由
func SetupRouter(
	r *gin.Engine,
	handlers *handler.Handlers,
	jwtAuth middleware2.JWTAuthMiddleware,
	optionalJWTAuth middleware2.OptionalJWTAuthMiddleware,
	adminAuth middleware2.AdminAuthMiddleware,
	apiKeyAuth middleware2.APIKeyAuthMiddleware,
	auditLog middleware2.AuditLogMiddleware,
	stepUpAuth middleware2.StepUpAuthMiddleware,
	keyRotationGate middleware2.KeyRotationGateMiddleware,
	subsiteOwnerAuth middleware2.SubsiteOwnerAuthMiddleware,
	subsiteOwnerStepUp middleware2.SubsiteOwnerStepUpMiddleware,
	apiKeyService *service.APIKeyService,
	subscriptionService *service.SubscriptionService,
	opsService *service.OpsService,
	settingService *service.SettingService,
	compositeResolver *service.CompositeRouteResolver,
	cfg *config.Config,
	redisClient *redis.Client,
	db *sql.DB,
) *gin.Engine {
	if cfg.Server.DelegatePayments {
		// Reject misrouted payments before ingress, CORS preflight, or frontend handling.
		r.Use(middleware2.DelegatedPaymentRoutesGuard())
	}
	adminhandler.ConfigureReportCacheRedis(redisClient)
	if handlers != nil && handlers.Admin != nil && handlers.Admin.Dashboard != nil {
		adminhandler.ConfigureDashboardStatsInvalidator(handlers.Admin.Dashboard.InvalidateStatsCache)
	} else {
		adminhandler.ConfigureDashboardStatsInvalidator(nil)
	}
	configureAccountVerificationBudgets(handlers, redisClient)
	configureProfileFeatureGates(handlers, settingService)
	if handlers.Admin != nil && handlers.Admin.Setting != nil && settingService != nil {
		regional, err := service.NewServerlessRouting(settingService, db, redisClient, cfg)
		if err != nil {
			log.Printf("Warning: regional gateway routing unavailable")
		} else {
			handlers.Admin.Serverless = handlers.Admin.Setting.ServerlessHandler(regional)
			regional.Start(func(ctx context.Context) error {
				if db == nil || redisClient == nil {
					return fmt.Errorf("readiness unavailable")
				}
				if err := db.PingContext(ctx); err != nil {
					return err
				}
				return redisClient.Ping(ctx).Err()
			})
			r.Use(regional.Ingress())
		}
	}
	if handlers.Admin != nil && handlers.Admin.OpsAutomation != nil {
		r.Use(handler.OpsAutomationObserver(handlers.Admin.OpsAutomation.Engine()))
	}
	if handlers.Gateway != nil && db != nil {
		handlers.Gateway.ConfigureGeminiExplicitCache(repository.NewGeminiCachedContentRepository(db), cfg)
	}
	ipRisk := service.NewIPRiskManager(settingService, redisClient)
	ipRisk.Start()
	handlers.Admin.IPRisk = adminhandler.NewIPRiskHandler(ipRisk, settingService, nil)
	handlers.Admin.IPRisk.UseAuditHandler(handlers.Admin.AuditLog)
	r.Use(ipRisk.Middleware())
	if db != nil && handlers.Admin != nil && handlers.Admin.UpstreamMonitor == nil {
		monitorService := service.NewUpstreamMonitorService(repository.NewUpstreamMonitorRepository(db))
		if redisClient != nil {
			monitorService.SetLeaderLock(repository.NewLeaderLockCache(redisClient), db)
		} else {
			monitorService.SetLeaderLock(nil, db)
		}
		monitorService.SetNotificationHub(service.DefaultNotificationHub())
		if handlers.Admin.Account != nil {
			if probeService := handlers.Admin.Account.UpstreamBillingProbeService(); probeService != nil {
				monitorService.SetProbeService(probeService)
			}
		}
		handlers.Admin.UpstreamMonitor = adminhandler.NewUpstreamMonitorHandler(monitorService)
		if gin.Mode() != gin.TestMode {
			startRouterLoopWithShutdown(handlers, &upstreamMonitorStarted, monitorService.Start)
		}
	}
	if db != nil && handlers.Admin != nil && handlers.Admin.UpstreamChannel == nil && cfg != nil {
		encryptor, encErr := repository.NewAESEncryptor(cfg)
		if encErr != nil {
			log.Printf("Warning: upstream channel credentials unavailable: %v", encErr)
		} else {
			channelService := service.NewUpstreamChannelService(repository.NewUpstreamChannelRepository(db), encryptor)
			if redisClient != nil {
				channelService.SetLeaderLock(repository.NewLeaderLockCache(redisClient), db)
			} else {
				channelService.SetLeaderLock(nil, db)
			}
			channelService.SetNotificationHub(service.DefaultNotificationHub())
			channelService.SetOutboundURLPolicy(cfg)
			handlers.Admin.UpstreamChannel = adminhandler.NewUpstreamChannelHandler(channelService)
			if gin.Mode() != gin.TestMode {
				startRouterLoopWithShutdown(handlers, &upstreamChannelStarted, channelService.Start)
			}
		}
	}
	if handlers.Admin != nil && handlers.Admin.Usage != nil {
		if _, err := handlers.Admin.Usage.ConfigureTrafficDelivery(func() string {
			dir := os.Getenv("DATA_DIR")
			if dir == "" {
				dir = "./data"
			}
			return filepath.Join(dir, "user-traffic-pending")
		}); err != nil {
			log.Printf("Warning: traffic diagnostics unavailable")
		}
		r.Use(middleware2.RequestTiming(handlers.Admin.Usage))
		r.Use(middleware2.UserTraffic(handlers.Admin.Usage))
	}
	manager, captureErr := settingService.InitializeRequestCapture(db)
	if captureErr != nil {
		log.Printf("Warning: request capture unavailable")
	}
	if handlers.Admin != nil && handlers.Admin.Account != nil {
		handlers.Admin.RequestCapture = handlers.Admin.Account.CaptureHandler(manager, settingService)
		handlers.Admin.Setting.ConfigureCaptureStepUp(handlers.Admin.RequestCapture)
	}

	middleware2.SetIngressRejectRecorder(opsService)
	service.SetUsageInflightStore(repository.NewUsageInflightCache(redisClient))
	// 缓存 iframe 页面的 origin 列表，用于动态注入 CSP frame-src
	var cachedFrameOrigins atomic.Pointer[[]string]
	emptyOrigins := []string{}
	cachedFrameOrigins.Store(&emptyOrigins)

	refreshFrameOrigins := func() {
		ctx, cancel := context.WithTimeout(context.Background(), frameSrcRefreshTimeout)
		defer cancel()
		origins, err := settingService.GetFrameSrcOrigins(ctx)
		if err != nil {
			// 获取失败时保留已有缓存，避免 frame-src 被意外清空
			return
		}
		cachedFrameOrigins.Store(&origins)
	}
	refreshFrameOrigins() // 启动时初始化

	// 应用中间件
	r.Use(middleware2.CryptoAdminTestModeGuard())
	r.Use(middleware2.RequestLogger())
	// 将客户端 IP + UA 注入 request context，供 token 签发/会话绑定/审计日志统一读取。
	// 解析模式按请求快照：兼容开关开启时信任原始转发头，关闭时使用 server.trusted_proxies。
	r.Use(middleware2.SessionBindingContext(cfg))
	r.Use(middleware2.Logger())
	var subsiteService *service.SubsiteService
	if handlers != nil && handlers.Subsite != nil {
		subsiteService = handlers.Subsite.SubsiteService()
	}
	if subsiteService != nil {
		r.Use(middleware2.SubsiteTenant(subsiteService, cfg))
		r.Use(middleware2.CORSWithDynamicOriginValidator(cfg.CORS, middleware2.SubsiteCORSOriginValidator(subsiteService)))
	} else {
		r.Use(middleware2.CORS(cfg.CORS))
	}
	isAIToolsEnabled := func(ctx context.Context) bool {
		if settingService == nil {
			return true
		}
		enabled, err := settingService.IsAIToolsEnabled(ctx)
		if err != nil {
			return false
		}
		return enabled
	}
	r.Use(middleware2.SecurityHeaders(cfg.Security.CSP, func() []string {
		if p := cachedFrameOrigins.Load(); p != nil {
			return *p
		}
		return nil
	}, middleware2.WithAIToolsEnabledCheck(isAIToolsEnabled)))
	r.Use(middleware2.ServerTiming(cfg.Server.EnableServerTiming))
	r.Use(middleware2.Honeypot(redisClient, cfg.Security.HoneypotExemptNets...))
	var canvasOpts []web.InfiniteCanvasOption
	if settingService != nil {
		canvasOpts = append(canvasOpts, web.WithAIToolsEnabledProvider(settingService))
	}
	r.Use(web.InfiniteCanvasHandler(canvasOpts...))

	// Serve embedded frontend with settings injection if available
	if web.HasEmbeddedFrontend() {
		frontendServer, err := web.NewFrontendServer(settingService) //nolint:staticcheck // SA4023: the !embed stub always errors; embed builds can return nil
		if err != nil {                                              //nolint:staticcheck // SA4023: see above
			log.Printf("Warning: Failed to create frontend server with settings injection: %v, using legacy mode", err)
			r.Use(web.ServeEmbeddedFrontend())
			settingService.SetOnUpdateCallback(refreshFrameOrigins)
		} else {
			// Register combined callback: invalidate HTML cache + refresh frame origins
			settingService.SetOnUpdateCallback(func() {
				frontendServer.InvalidateCache()
				refreshFrameOrigins()
			})
			if subsiteService != nil {
				subsiteService.OnInvalidate(frontendServer.InvalidateCache)
			}
			r.Use(frontendServer.Middleware())
		}
	} else {
		settingService.SetOnUpdateCallback(refreshFrameOrigins)
	}

	// 注册路由
	registerRoutes(r, handlers, jwtAuth, optionalJWTAuth, adminAuth, apiKeyAuth, auditLog, stepUpAuth, keyRotationGate, subsiteOwnerAuth, subsiteOwnerStepUp, apiKeyService, subscriptionService, opsService, settingService, compositeResolver, cfg, redisClient, db)

	return r
}

// registerRoutes 注册所有 HTTP 路由
func registerRoutes(
	r *gin.Engine,
	h *handler.Handlers,
	jwtAuth middleware2.JWTAuthMiddleware,
	optionalJWTAuth middleware2.OptionalJWTAuthMiddleware,
	adminAuth middleware2.AdminAuthMiddleware,
	apiKeyAuth middleware2.APIKeyAuthMiddleware,
	auditLog middleware2.AuditLogMiddleware,
	stepUpAuth middleware2.StepUpAuthMiddleware,
	keyRotationGate middleware2.KeyRotationGateMiddleware,
	subsiteOwnerAuth middleware2.SubsiteOwnerAuthMiddleware,
	subsiteOwnerStepUp middleware2.SubsiteOwnerStepUpMiddleware,
	apiKeyService *service.APIKeyService,
	subscriptionService *service.SubscriptionService,
	opsService *service.OpsService,
	settingService *service.SettingService,
	compositeResolver *service.CompositeRouteResolver,
	cfg *config.Config,
	redisClient *redis.Client,
	db *sql.DB,
) {
	// 通用路由（健康检查、状态等）
	routes.RegisterCommonRoutes(r, func(ctx context.Context) error {
		if db == nil || redisClient == nil {
			return fmt.Errorf("readiness dependencies are unavailable")
		}
		if err := db.PingContext(ctx); err != nil {
			return err
		}
		return redisClient.Ping(ctx).Err()
	})

	// API v1
	v1 := r.Group("/api/v1")
	v1.Use(middleware2.PanelRequestBodyLimit(
		middleware2.DefaultPanelRequestBodyLimit,
		middleware2.DefaultPanelRequestBodyLimitOverrides(),
	))

	// 面板 API 限流器：认证接口按用户 ID、公开接口按安全客户端 IP，
	// 防止高频刷管理面接口打爆数据库（阈值可在系统设置中调整）。
	panelRateLimiter := middleware2.NewPanelRateLimiter(redisClient, settingService)

	// 公开 AI Agent 接入指引（按 Host 分租户动态渲染，零主站品牌泄漏）
	agentSetupPrompt := handler.NewAgentSetupPromptHandler(settingService)
	r.GET("/agent-setup/prompt.md", panelRateLimiter.PublicIP(), agentSetupPrompt.Get)
	r.HEAD("/agent-setup/prompt.md", panelRateLimiter.PublicIP(), agentSetupPrompt.Get)

	// 注册各模块路由
	if h.Admin != nil && h.Admin.Serverless != nil {
		r.GET("/internal/serverless/probe", h.Admin.Serverless.Engine().ProbeHandler)
	}
	if h.Subsite != nil {
		r.GET("/internal/subsites/tls-ask", h.Subsite.TLSAsk)
	}
	routes.RegisterAuthRoutes(v1, h, jwtAuth, auditLog, redisClient, settingService, panelRateLimiter)
	routes.RegisterUserRoutes(v1, h, jwtAuth, auditLog, keyRotationGate, settingService, panelRateLimiter)
	routes.RegisterTeamRoutes(v1, h, jwtAuth, optionalJWTAuth, auditLog, settingService, panelRateLimiter)
	routes.RegisterSubsiteAdminRoutesWithSettings(v1, h, jwtAuth, auditLog, subsiteOwnerAuth, subsiteOwnerStepUp, panelRateLimiter, settingService)
	routes.RegisterModelPlazaRoutes(v1, h, optionalJWTAuth, settingService, panelRateLimiter)
	// 管理端 401/403 探测告警：Redis 轻量计数 + 复用 ops_alert 事件/审计日志。
	// 依赖不齐（无 Redis / 无设置服务）时保持 nil，鉴权路径完全不受影响。
	var adminAuthProbe *service.AdminAuthProbeMonitor
	if redisClient != nil && settingService != nil {
		var auditRecorder service.AdminAuthProbeAuditRecorder
		if h != nil && h.Admin != nil && h.Admin.AuditLog != nil {
			if auditService := h.Admin.AuditLog.AuditService(); auditService != nil {
				auditRecorder = auditService
			}
		}
		var alertWriter service.AdminAuthProbeAlertWriter
		if opsService != nil {
			alertWriter = opsService
		}
		adminAuthProbe = service.NewAdminAuthProbeMonitor(redisClient, settingService, alertWriter, auditRecorder)
	}
	routes.RegisterAdminRoutes(v1, h, adminAuth, auditLog, stepUpAuth, settingService, panelRateLimiter, adminAuthProbe)
	// 旧版全权管理员 API Key 只保留读取与使用；启动时提示迁移，避免遗忘。
	startLegacyAdminAPIKeyNoticeWithShutdown(h, settingService, routes.MigrateAndWarnLegacyAdminAPIKeyContext)
	routes.RegisterGatewayRoutes(r, h, apiKeyAuth, apiKeyService, subscriptionService, opsService, settingService, compositeResolver, cfg, redisClient)
	routes.RegisterPaymentRoutes(v1, h.Payment, h.PaymentWebhook, h.Admin.Payment, jwtAuth, adminAuth, auditLog, stepUpAuth, keyRotationGate, settingService, panelRateLimiter)
	routes.RegisterCryptoRoutes(v1, h.Crypto, h.CryptoDeposit, jwtAuth, keyRotationGate, settingService, panelRateLimiter)

	handler.RegisterPageRoutes(v1, cfg.Pricing.DataDir, gin.HandlerFunc(jwtAuth), gin.HandlerFunc(adminAuth), settingService, panelRateLimiter)
}
