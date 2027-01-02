package service

import (
	"context"
	"database/sql"
	"github.com/Wei-Shaw/sub2api/internal/iprisk"
	"os"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/serverless"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	subbackup "github.com/Wei-Shaw/sub2api/internal/service/backup"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	subinvoice "github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/google/wire"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// Shared online database and existing authentication/billing remain the sole
// authority. No offline grants, balance ledger, auth replica or billing replay.
func NewServerlessRouting(settings *SettingService, db *sql.DB, cache *redis.Client, cfg *config.Config) (*serverless.Manager, error) {
	r := serverless.Runtime{ID: strings.TrimSpace(os.Getenv("SUB2API_SERVERLESS_NODE_ID")), Endpoint: strings.TrimRight(strings.TrimSpace(os.Getenv("SUB2API_SERVERLESS_ENDPOINT")), "/"), Region: strings.TrimSpace(os.Getenv("SUB2API_SERVERLESS_REGION")), Secret: os.Getenv("SUB2API_SERVERLESS_CLUSTER_SECRET"), Version: settings.version}
	r.Gateway = r.ID != ""
	for _, v := range strings.Split(os.Getenv("SUB2API_SERVERLESS_TRUSTED_PRIVATE_CIDRS"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			r.TrustedPrivateCIDRs = append(r.TrustedPrivateCIDRs, v)
		}
	}
	if cfg != nil {
		r.MaxBodyBytes = cfg.Gateway.MaxBodySize
	}
	return serverless.New(r, cache, serverlessStore{settings: settings.settingRepo, db: db})
}

func ProvideGrokOAuthService(proxyRepo ProxyRepository, oauthClient GrokOAuthClient, cfg *config.Config, redisClient *redis.Client) *GrokOAuthService {
	svc := NewGrokOAuthService(proxyRepo, oauthClient, cfg)
	// wire.go is depguard-exempt for redis; construct the Redis session store here.
	if redisClient != nil {
		svc = svc.WithSessionStore(xai.NewRedisSessionStore(redisClient))
	}
	return svc
}

// BuildInfo contains build information
type BuildInfo struct {
	Version   string
	BuildType string
}

// ProvidePricingService creates and initializes PricingService
func ProvidePricingService(cfg *config.Config, remoteClient PricingRemoteClient) (*PricingService, error) {
	svc := NewPricingService(cfg, remoteClient)
	if err := svc.Initialize(); err != nil {
		// Pricing service initialization failure should not block startup, use fallback prices
		println("[Service] Warning: Pricing service initialization failed:", err.Error())
	}
	SetDefaultOutputCapPricingService(svc)
	return svc, nil
}

// ProvideUpdateService creates UpdateService with BuildInfo
func ProvideUpdateService(cache UpdateCache, githubClient GitHubReleaseClient, buildInfo BuildInfo, cfg *config.Config, backupDatabase UpdateBackupDumper) *UpdateService {
	svc := NewUpdateService(cache, githubClient, buildInfo.Version, buildInfo.BuildType)
	svc.migrationMode = cfg.Database.MigrationMode
	svc.databaseConfig = cfg.Database
	svc.databaseConfigConfigured = true
	svc.loadDatabaseConfig = config.LoadCurrentDatabaseConfig
	svc.backupDatabase = backupDatabase
	svc.backupConfig = cfg.Backup
	return svc
}

// ProvideEmailQueueService creates EmailQueueService with default worker count
func ProvideEmailQueueService(emailService *subemail.EmailService, subsiteService *SubsiteService) *subemail.EmailQueueService {
	svc := NewEmailQueueService(emailService, 3)
	WireEmailQueueSubsiteService(svc, subsiteService)
	if emailService != nil {
		WireEmailSubsiteService(emailService, subsiteService)
	}
	return svc
}

// ProvideAuthService wires the optional captcha providers into AuthService while
// keeping NewAuthService's public constructor compatible with existing tests.
func ProvideAuthService(
	entClient *dbent.Client,
	userRepo UserRepository,
	redeemRepo RedeemCodeRepository,
	refreshTokenCache RefreshTokenCache,
	cfg *config.Config,
	settingService *SettingService,
	emailService *subemail.EmailService,
	turnstileService *captcha.TurnstileService,
	tencentCaptchaService *captcha.TencentCaptchaService,
	aliyunCaptchaService *captcha.AliyunCaptchaService,
	emailQueueService *subemail.EmailQueueService,
	promoService *PromoService,
	defaultSubAssigner DefaultSubscriptionAssigner,
	affiliateService *AffiliateService,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
	billingCacheService *BillingCacheService,
	personalAPIKeyService *UserPersonalAPIKeyService,
	subsiteService *SubsiteService,
) *AuthService {
	svc := NewAuthService(
		entClient,
		userRepo,
		redeemRepo,
		refreshTokenCache,
		cfg,
		settingService,
		emailService,
		turnstileService,
		emailQueueService,
		promoService,
		defaultSubAssigner,
		affiliateService,
		userPlatformQuotaRepo,
	)
	svc.SetTencentCaptchaService(tencentCaptchaService)
	svc.SetAliyunCaptchaService(aliyunCaptchaService)
	svc.SetBillingCacheService(billingCacheService)
	svc.SetPersonalAPIKeyRevoker(personalAPIKeyService)
	svc.SetSubsiteService(subsiteService)
	return svc
}

// ProvideOAuthRefreshAPI creates OAuthRefreshAPI with the default lock TTL.
func ProvideOAuthRefreshAPI(accountRepo AccountRepository, tokenCache GeminiTokenCache) *OAuthRefreshAPI {
	return NewOAuthRefreshAPI(accountRepo, tokenCache)
}

func ProvideBatchImageModelPricingResolver(
	resolver *ModelPricingResolver,
	apiKeyRepo APIKeyRepository,
	groupRepo GroupRepository,
) *BatchImageModelPricingResolver {
	return &BatchImageModelPricingResolver{
		Resolver:   resolver,
		APIKeyRepo: apiKeyRepo,
		GroupRepo:  groupRepo,
	}
}

func ProvideBatchImagePublicService(
	repo BatchImageRepository,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	userGroupRateRepo UserGroupRateRepository,
	queue BatchImageQueue,
	pricing *BatchImageModelPricingResolver,
	billingRepo UsageBillingRepository,
	authCache APIKeyAuthCacheInvalidator,
	balancePreauthorization *BalancePreauthorizationService,
	subsiteService *SubsiteService,
	cfg *config.Config,
) *BatchImagePublicService {
	svc := NewBatchImagePublicService(repo, accountRepo, groupRepo, userGroupRateRepo, queue, pricing, billingRepo, authCache, cfg)
	svc.BalancePreauthorization = balancePreauthorization
	svc.SubsiteService = subsiteService
	return svc
}

func ProvideOpenAIGatewayService(
	accountRepo AccountRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache GatewayCache,
	cfg *config.Config,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	rateLimitService *RateLimitService,
	billingCacheService *BillingCacheService,
	httpUpstream HTTPUpstream,
	deferredService *DeferredService,
	openAITokenProvider *OpenAITokenProvider,
	grokTokenProvider *GrokTokenProvider,
	resolver *ModelPricingResolver,
	channelService *ChannelService,
	balanceNotifyService *BalanceNotifyService,
	settingService *SettingService,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
	balancePreauthorization *BalancePreauthorizationService,
	subsiteService *SubsiteService,
	teamRepo TeamRepository,
	videoStageStore OpenAIVideoStageStore,
) *OpenAIGatewayService {
	svc := NewOpenAIGatewayService(
		accountRepo,
		usageLogRepo,
		usageBillingRepo,
		userRepo,
		userSubRepo,
		userGroupRateRepo,
		cache,
		cfg,
		schedulerSnapshot,
		concurrencyService,
		billingService,
		rateLimitService,
		billingCacheService,
		httpUpstream,
		deferredService,
		openAITokenProvider,
		grokTokenProvider,
		resolver,
		channelService,
		balanceNotifyService,
		settingService,
		userPlatformQuotaRepo,
	)
	svc.SetBalancePreauthorizationService(balancePreauthorization)
	svc.SetSubsiteService(subsiteService)
	svc.SetVideoStageStore(videoStageStore)
	if expander := NewLocalFFmpegVideoBridgeExpander(cfg, videoStageStore); expander != nil {
		svc.SetVideoBridgeExpander(expander)
	}
	if rec, ok := any(teamRepo).(TeamUsageDailyRecorder); ok {
		svc.SetTeamUsageDailyRecorder(rec)
	}
	svc.EnableAsyncResponseBinding()
	svc.EnableAsyncSessionWrites()
	return svc
}

// ProvideGatewayService wraps NewGatewayService and wires SubsiteService for
// multi-tenant rate resolution and consumption spread settlement.
func ProvideGatewayService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	usageLogRepo UsageLogRepository,
	usageBillingRepo UsageBillingRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache GatewayCache,
	cfg *config.Config,
	schedulerSnapshot *SchedulerSnapshotService,
	concurrencyService *ConcurrencyService,
	billingService *BillingService,
	rateLimitService *RateLimitService,
	billingCacheService *BillingCacheService,
	identityService *IdentityService,
	httpUpstream HTTPUpstream,
	deferredService *DeferredService,
	claudeTokenProvider *ClaudeTokenProvider,
	sessionLimitCache SessionLimitCache,
	rpmCache RPMCache,
	digestStore *DigestSessionStore,
	settingService *SettingService,
	tlsFPProfileService *TLSFingerprintProfileService,
	channelService *ChannelService,
	resolver *ModelPricingResolver,
	compositeResolver *CompositeRouteResolver,
	balanceNotifyService *BalanceNotifyService,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
	subsiteService *SubsiteService,
	teamRepo TeamRepository,
) *GatewayService {
	svc := NewGatewayService(
		accountRepo,
		groupRepo,
		usageLogRepo,
		usageBillingRepo,
		userRepo,
		userSubRepo,
		userGroupRateRepo,
		cache,
		cfg,
		schedulerSnapshot,
		concurrencyService,
		billingService,
		rateLimitService,
		billingCacheService,
		identityService,
		httpUpstream,
		deferredService,
		claudeTokenProvider,
		sessionLimitCache,
		rpmCache,
		digestStore,
		settingService,
		tlsFPProfileService,
		channelService,
		resolver,
		compositeResolver,
		balanceNotifyService,
		userPlatformQuotaRepo,
	)
	svc.SetSubsiteService(subsiteService)
	if rec, ok := any(teamRepo).(TeamUsageDailyRecorder); ok {
		svc.SetTeamUsageDailyRecorder(rec)
	}
	svc.EnableAsyncSessionWrites()
	return svc
}

func ProvideGeminiMessagesCompatService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	cache GatewayCache,
	schedulerSnapshot *SchedulerSnapshotService,
	tokenProvider *GeminiTokenProvider,
	rateLimitService *RateLimitService,
	httpUpstream HTTPUpstream,
	antigravityGatewayService *AntigravityGatewayService,
	cfg *config.Config,
) *GeminiMessagesCompatService {
	svc := NewGeminiMessagesCompatService(
		accountRepo,
		groupRepo,
		cache,
		schedulerSnapshot,
		tokenProvider,
		rateLimitService,
		httpUpstream,
		antigravityGatewayService,
		cfg,
	)
	svc.EnableAsyncSessionWrites()
	return svc
}

func ProvideBatchImageCleanupService(repo BatchImageRepository, accountRepo AccountRepository, cfg *config.Config) *BatchImageCleanupService {
	svc := NewBatchImageCleanupService(repo, accountRepo, cfg)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideOpenAIOAuthService creates OpenAIOAuthService with privacy/account enrichment support.
func ProvideOpenAIOAuthService(
	proxyRepo ProxyRepository,
	oauthClient OpenAIOAuthClient,
	privacyClientFactory PrivacyClientFactory,
) *OpenAIOAuthService {
	svc := NewOpenAIOAuthService(proxyRepo, oauthClient)
	svc.SetPrivacyClientFactory(privacyClientFactory)
	return svc
}

// ProvideTokenRefreshService creates and starts TokenRefreshService
func ProvideTokenRefreshService(
	accountRepo AccountRepository,
	oauthService *OAuthService,
	openaiOAuthService *OpenAIOAuthService,
	geminiOAuthService *GeminiOAuthService,
	antigravityOAuthService *AntigravityOAuthService,
	grokOAuthService *GrokOAuthService,
	cacheInvalidator TokenCacheInvalidator,
	schedulerCache SchedulerCache,
	cfg *config.Config,
	tempUnschedCache TempUnschedCache,
	privacyClientFactory PrivacyClientFactory,
	proxyRepo ProxyRepository,
	refreshAPI *OAuthRefreshAPI,
	runtimeBlocker AccountRuntimeBlocker,
) *TokenRefreshService {
	svc := NewTokenRefreshService(accountRepo, oauthService, openaiOAuthService, geminiOAuthService, antigravityOAuthService, cacheInvalidator, schedulerCache, cfg, tempUnschedCache, grokOAuthService)
	// 注入 OpenAI privacy opt-out 依赖
	svc.SetPrivacyDeps(privacyClientFactory, proxyRepo)
	// 注入统一 OAuth 刷新 API（消除 TokenRefreshService 与 TokenProvider 之间的竞争条件）
	svc.SetRefreshAPI(refreshAPI)
	// 调用侧显式注入后台刷新策略，避免策略漂移
	svc.SetRefreshPolicy(DefaultBackgroundRefreshPolicy())
	svc.SetAccountRuntimeBlocker(runtimeBlocker)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideClaudeTokenProvider creates ClaudeTokenProvider with OAuthRefreshAPI injection
func ProvideClaudeTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	oauthService *OAuthService,
	refreshAPI *OAuthRefreshAPI,
) *ClaudeTokenProvider {
	p := NewClaudeTokenProvider(accountRepo, tokenCache, oauthService)
	executor := NewClaudeTokenRefresher(oauthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(ClaudeProviderRefreshPolicy())
	return p
}

// ProvideOpenAITokenProvider creates OpenAITokenProvider with OAuthRefreshAPI injection
func ProvideOpenAITokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	openaiOAuthService *OpenAIOAuthService,
	refreshAPI *OAuthRefreshAPI,
) *OpenAITokenProvider {
	p := NewOpenAITokenProvider(accountRepo, tokenCache, openaiOAuthService)
	executor := NewOpenAITokenRefresher(openaiOAuthService, accountRepo)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(OpenAIProviderRefreshPolicy())
	return p
}

// ProvideOpenAIQuotaService wires the OpenAI quota query/reset service.
// It depends on the OpenAI token provider for refreshed access tokens and the
// privacy client factory for the impersonated upstream HTTP client.
func ProvideOpenAIQuotaService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	tokenProvider *OpenAITokenProvider,
	privacyClientFactory PrivacyClientFactory,
	openAIGatewayService *OpenAIGatewayService,
) *OpenAIQuotaService {
	service := NewOpenAIQuotaService(accountRepo, proxyRepo, tokenProvider, privacyClientFactory)
	service.agentIdentityWS = openAIGatewayService
	return service
}

// ProvideOpenAIQuotaAutoResetService 启动账号级自动用卡队列与补偿扫描。
func ProvideOpenAIQuotaAutoResetService(
	accountRepo AccountRepository,
	quotaService *OpenAIQuotaService,
	rateLimitService *RateLimitService,
	idempotency *IdempotencyCoordinator,
	audit *AuditLogService,
	settingService *SettingService,
	leaderLock LeaderLockCache,
) *OpenAIQuotaAutoResetService {
	service := NewOpenAIQuotaAutoResetService(
		accountRepo,
		quotaService,
		rateLimitService,
		idempotency,
		audit,
		settingService,
		leaderLock,
	)
	startBackgroundJob(service.Start)
	return service
}

func ProvideAccountUsageService(
	accountRepo AccountRepository,
	usageLogRepo UsageLogRepository,
	usageFetcher ClaudeUsageFetcher,
	geminiQuotaService *GeminiQuotaService,
	antigravityQuotaFetcher *AntigravityQuotaFetcher,
	grokQuotaFetcher *GrokQuotaFetcher,
	grokQuotaService *GrokQuotaService,
	openAIQuotaService *OpenAIQuotaService,
	cache *UsageCache,
	identityCache IdentityCache,
	tlsFPProfileService *TLSFingerprintProfileService,
	openAIGatewayService *OpenAIGatewayService,
	cfg *config.Config,
) *AccountUsageService {
	service := NewAccountUsageService(
		accountRepo,
		usageLogRepo,
		usageFetcher,
		geminiQuotaService,
		antigravityQuotaFetcher,
		grokQuotaFetcher,
		grokQuotaService,
		openAIQuotaService,
		cache,
		identityCache,
		tlsFPProfileService,
	)
	service.SetConfig(cfg)
	service.agentIdentityWS = openAIGatewayService
	if openAIGatewayService != nil {
		service.SetCodexQuotaOverdraftCoordinator(openAIGatewayService.codexQuotaOverdraftCoordinator(tlsFPProfileService))
	}
	return service
}

func ProvideAccountTestService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	geminiTokenProvider *GeminiTokenProvider,
	claudeTokenProvider *ClaudeTokenProvider,
	grokTokenProvider *GrokTokenProvider,
	antigravityGatewayService *AntigravityGatewayService,
	httpUpstream HTTPUpstream,
	cfg *config.Config,
	tlsFPProfileService *TLSFingerprintProfileService,
	openAIGatewayService *OpenAIGatewayService,
	settingService *SettingService,
) *AccountTestService {
	service := NewAccountTestService(
		accountRepo,
		geminiTokenProvider,
		claudeTokenProvider,
		grokTokenProvider,
		antigravityGatewayService,
		httpUpstream,
		cfg,
		tlsFPProfileService,
	)
	service.SetGroupRepository(groupRepo)
	service.agentIdentityWS = openAIGatewayService
	service.SetOpenAIGatewayService(openAIGatewayService)
	service.SetSettingService(settingService)
	if openAIGatewayService != nil {
		service.SetCodexQuotaOverdraftCoordinator(openAIGatewayService.codexQuotaOverdraftCoordinator(tlsFPProfileService))
	}
	return service
}

func ProvideGrokQuotaService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	tokenProvider *GrokTokenProvider,
	httpUpstream HTTPUpstream,
	cfg *config.Config,
	usageLogRepo UsageLogRepository,
	settingService *SettingService,
) *GrokQuotaService {
	service := NewGrokQuotaService(accountRepo, proxyRepo, tokenProvider, httpUpstream, cfg, usageLogRepo)
	service.SetSettingService(settingService)
	return service
}

// ProvideCNProviderQuotaService 构造国产供应商 Coding Plan 额度探测服务。
func ProvideCNProviderQuotaService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	httpUpstream HTTPUpstream,
	cfg *config.Config,
) *CNProviderQuotaService {
	return NewCNProviderQuotaService(accountRepo, proxyRepo, httpUpstream, cfg)
}

// ProvideCNProviderBalanceService 构造国产供应商余额探测服务。
func ProvideCNProviderBalanceService(
	accountRepo AccountRepository,
	proxyRepo ProxyRepository,
	httpUpstream HTTPUpstream,
	cfg *config.Config,
) *CNProviderBalanceService {
	return NewCNProviderBalanceService(accountRepo, proxyRepo, httpUpstream, cfg)
}

// ProvideCNProviderBalanceCheckService 构造并启动周期余额/额度检测任务。
// payg 账号探余额（低余额停调）；coding plan 账号探 5h/weekly 滚动窗口
// （落 extra 快照供调度阈值评估自动停调）。
// 间隔取自 gateway.cn_providers.balance_check_interval_minutes；<=0 或关闭时不启动。
func ProvideCNProviderBalanceCheckService(
	accountRepo AccountRepository,
	balanceService *CNProviderBalanceService,
	quotaService *CNProviderQuotaService,
	cfg *config.Config,
) *CNProviderBalanceCheckService {
	minutes := 10
	if cfg != nil && cfg.Gateway.CNProviders.BalanceCheckIntervalMinutes > 0 {
		minutes = cfg.Gateway.CNProviders.BalanceCheckIntervalMinutes
	}
	svc := NewCNProviderBalanceCheckService(accountRepo, balanceService, quotaService, cfg, time.Duration(minutes)*time.Minute)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideGeminiTokenProvider creates GeminiTokenProvider with OAuthRefreshAPI injection
func ProvideGeminiTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	geminiOAuthService *GeminiOAuthService,
	refreshAPI *OAuthRefreshAPI,
) *GeminiTokenProvider {
	p := NewGeminiTokenProvider(accountRepo, tokenCache, geminiOAuthService)
	executor := NewGeminiTokenRefresher(geminiOAuthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(GeminiProviderRefreshPolicy())
	return p
}

// ProvideAntigravityTokenProvider creates AntigravityTokenProvider with OAuthRefreshAPI injection
func ProvideAntigravityTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	antigravityOAuthService *AntigravityOAuthService,
	refreshAPI *OAuthRefreshAPI,
	tempUnschedCache TempUnschedCache,
) *AntigravityTokenProvider {
	p := NewAntigravityTokenProvider(accountRepo, tokenCache, antigravityOAuthService)
	executor := NewAntigravityTokenRefresher(antigravityOAuthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(AntigravityProviderRefreshPolicy())
	p.SetTempUnschedCache(tempUnschedCache)
	return p
}

// ProvideGrokTokenProvider creates GrokTokenProvider with OAuthRefreshAPI injection.
func ProvideGrokTokenProvider(
	accountRepo AccountRepository,
	tokenCache GeminiTokenCache,
	grokOAuthService *GrokOAuthService,
	refreshAPI *OAuthRefreshAPI,
	tempUnschedCache TempUnschedCache,
) *GrokTokenProvider {
	p := NewGrokTokenProvider(accountRepo, tokenCache)
	executor := NewGrokTokenRefresher(grokOAuthService)
	p.SetRefreshAPI(refreshAPI, executor)
	p.SetRefreshPolicy(GrokProviderRefreshPolicy())
	p.SetTempUnschedCache(tempUnschedCache)
	return p
}

// ProvideDashboardAggregationService 创建并启动仪表盘聚合服务
func ProvideDashboardAggregationService(repo DashboardAggregationRepository, timingWheel *TimingWheelService, lockCache LeaderLockCache, db *sql.DB, cfg *config.Config) *DashboardAggregationService {
	svc := NewDashboardAggregationService(repo, timingWheel, cfg)
	svc.SetLeaderLock(lockCache, db)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideUsageCleanupService 创建并启动使用记录清理任务服务
func ProvideUsageCleanupService(repo UsageCleanupRepository, timingWheel *TimingWheelService, dashboardAgg *DashboardAggregationService, cfg *config.Config) *UsageCleanupService {
	svc := NewUsageCleanupService(repo, timingWheel, dashboardAgg, cfg)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideUsageExportService 创建并启动异步使用记录导出服务
func ProvideUsageExportService(repo UsageExportRepository, usageService *UsageService, timingWheel *TimingWheelService, teamService *TeamService) *UsageExportService {
	svc := NewUsageExportService(repo, usageService, timingWheel)
	svc.SetTeamAuthorizer(teamService)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideAccountExpiryService creates and starts AccountExpiryService.
func ProvideAccountExpiryService(accountRepo AccountRepository) *AccountExpiryService {
	svc := NewAccountExpiryService(accountRepo, time.Minute)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideOpenAICodexVersionSyncService creates and starts OpenAICodexVersionSyncService.
// 出站 Codex 身份的版本号靠它跟随官方发布，无需为了跟版本而发新版本；面板可关闭。
func ProvideOpenAICodexVersionSyncService(
	settingRepo SettingRepository,
	settingService *SettingService,
	githubClient GitHubReleaseClient,
) *OpenAICodexVersionSyncService {
	svc := NewOpenAICodexVersionSyncService(settingRepo, settingService, githubClient, openAICodexVersionSyncInterval)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideProxyExpiryService creates and starts ProxyExpiryService.
func ProvideProxyExpiryService(proxyRepo ProxyRepository) *ProxyExpiryService {
	svc := NewProxyExpiryService(proxyRepo, time.Minute)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideSubscriptionExpiryService creates and starts SubscriptionExpiryService.
func ProvideSubscriptionExpiryService(userSubRepo UserSubscriptionRepository, settingRepo SettingRepository, notificationEmailService *NotificationEmailService, lockCache LeaderLockCache, db *sql.DB) *SubscriptionExpiryService {
	svc := NewSubscriptionExpiryService(userSubRepo, time.Minute)
	svc.SetSettingRepository(settingRepo)
	svc.SetNotificationEmailService(notificationEmailService)
	svc.SetLeaderLock(lockCache, db)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideTimingWheelService creates and starts TimingWheelService
// The timing wheel is process-local infrastructure for request-triggered work.
func ProvideTimingWheelService() (*TimingWheelService, error) {
	svc, err := NewTimingWheelService()
	if err != nil {
		return nil, err
	}
	svc.Start() // Process-local infrastructure for request-triggered work.
	return svc, nil
}

// ProvideDeferredService creates and starts DeferredService
func ProvideDeferredService(accountRepo AccountRepository, apiKeyRepo APIKeyRepository, timingWheel *TimingWheelService) *DeferredService {
	svc := NewDeferredService(accountRepo, timingWheel, 10*time.Second)
	svc.SetAPIKeyRepository(apiKeyRepo)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideConcurrencyService creates ConcurrencyService and starts slot cleanup worker.
func ProvideConcurrencyService(cache ConcurrencyCache, accountRepo AccountRepository, cfg *config.Config) *ConcurrencyService {
	svc := NewConcurrencyService(cache)
	svc.EnableAsyncSlotRelease()
	if cfg != nil {
		svc.SetAPIKeyQueuePolicy(APIKeyQueuePolicy{MaxWaiting: cfg.Gateway.APIKeyQueue.MaxWaiting, Timeout: time.Duration(cfg.Gateway.APIKeyQueue.TimeoutSeconds) * time.Second})
		svc.SetAccountLoadBatchCacheTTL(time.Duration(cfg.Gateway.Scheduling.LoadBatchCacheTTLMS) * time.Millisecond)
	}
	startBackgroundJob(func() {
		if err := svc.CleanupStaleProcessSlots(context.Background()); err != nil {
			logger.LegacyPrintf("service.concurrency", "Warning: startup cleanup stale process slots failed: %v", err)
		}
		if cfg != nil {
			svc.StartSlotCleanupWorker(accountRepo, cfg.Gateway.Scheduling.SlotCleanupInterval)
		}
	})
	return svc
}

// ProvideUserMessageQueueService 创建用户消息串行队列服务并启动清理 worker
func ProvideUserMessageQueueService(cache UserMsgQueueCache, rpmCache RPMCache, cfg *config.Config) *UserMessageQueueService {
	svc := NewUserMessageQueueService(cache, rpmCache, &cfg.Gateway.UserMessageQueue)
	if cfg.Gateway.UserMessageQueue.CleanupIntervalSeconds > 0 {
		startBackgroundJob(func() {
			svc.StartCleanupWorker(time.Duration(cfg.Gateway.UserMessageQueue.CleanupIntervalSeconds) * time.Second)
		})
	}
	return svc
}

// ProvideCompositeRouteResolver creates CompositeRouteResolver and pre-warms
// all active composite groups within a single bounded startup deadline before
// the HTTP server starts accepting traffic.
func ProvideCompositeRouteResolver(
	repo CompositeModelRouteRepository,
	groupRepo GroupRepository,
) *CompositeRouteResolver {
	resolver := NewCompositeRouteResolver(repo)
	if repo != nil && groupRepo != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := resolver.WarmActiveCompositeGroups(ctx, groupRepo); err != nil {
			logger.LegacyPrintf("service.composite", "[CompositeRouteResolver] Startup warmup failed: %v", err)
		}
	}
	return resolver
}

// ProvideSchedulerSnapshotService creates and starts SchedulerSnapshotService.
func ProvideSchedulerSnapshotService(
	cache SchedulerCache,
	outboxRepo SchedulerOutboxRepository,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	cfg *config.Config,
) *SchedulerSnapshotService {
	svc := NewSchedulerSnapshotService(cache, outboxRepo, accountRepo, groupRepo, cfg)
	svc.EnableAccountSnapshotLocalCache(defaultAccountSnapshotLocalCacheTTL)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideRateLimitService creates RateLimitService with optional dependencies.
func ProvideRateLimitService(
	accountRepo AccountRepository,
	usageRepo UsageLogRepository,
	cfg *config.Config,
	geminiQuotaService *GeminiQuotaService,
	tempUnschedCache TempUnschedCache,
	timeoutCounterCache TimeoutCounterCache,
	openAI403CounterCache OpenAI403CounterCache,
	settingService *SettingService,
	tokenCacheInvalidator TokenCacheInvalidator,
	accountOps *AccountOpsService,
	httpUpstream HTTPUpstream,
) *RateLimitService {
	svc := NewRateLimitService(accountRepo, usageRepo, cfg, geminiQuotaService, tempUnschedCache)
	if healthCache, ok := tempUnschedCache.(OpenAIAPIKeyHealthCache); ok {
		svc.SetOpenAIAPIKeyHealthCache(healthCache)
	}
	svc.SetTimeoutCounterCache(timeoutCounterCache)
	svc.SetOpenAI403CounterCache(openAI403CounterCache)
	svc.SetSettingService(settingService)
	svc.SetTokenCacheInvalidator(tokenCacheInvalidator)
	svc.SetAccountOpsService(accountOps)
	attachAccountCircuitBreaker(svc, cfg, httpUpstream)
	svc.EnableAsync403Reset()
	return svc
}

// attachAccountCircuitBreaker 创建账号错误率断路器，挂到 RateLimitService（供重试循环查询），
// 并把它注册为真实上游传输层的尝试观察者（每次上游 HTTP 尝试结束时记一笔）。
// 配置里 gateway.account_circuit_breaker.enabled=false 时什么都不做。
func attachAccountCircuitBreaker(svc *RateLimitService, cfg *config.Config, upstream HTTPUpstream) {
	settings := AccountCircuitBreakerSettingsFromConfig(cfg)
	if svc == nil || !settings.Enabled {
		return
	}
	breaker := NewAccountCircuitBreaker(settings, svc.persistAccountCircuitTrip)
	if refresher, ok := svc.accountRepo.(SchedulerAccountRefresher); ok {
		breaker.SetRecoveryRefresher(refresher.RefreshSchedulerAccount)
	}
	svc.SetAccountCircuitBreaker(breaker)
	if observable, ok := upstream.(UpstreamAttemptObservable); ok {
		observable.SetUpstreamAttemptObserver(breaker)
	}
}

// ProvideOpsMetricsCollector creates and starts OpsMetricsCollector.
func ProvideOpsMetricsCollector(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	accountRepo AccountRepository,
	concurrencyService *ConcurrencyService,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsMetricsCollector {
	collector := NewOpsMetricsCollector(opsRepo, settingRepo, accountRepo, concurrencyService, db, redisClient, cfg)
	startBackgroundJob(collector.Start)
	return collector
}

// ProvideOpsAggregationService creates and starts OpsAggregationService (hourly/daily pre-aggregation).
func ProvideOpsAggregationService(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsAggregationService {
	svc := NewOpsAggregationService(opsRepo, settingRepo, db, redisClient, cfg)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideOpsAlertEvaluatorService creates and starts OpsAlertEvaluatorService.
func ProvideOpsAlertEvaluatorService(
	opsService *OpsService,
	opsRepo OpsRepository,
	emailService *subemail.EmailService,
	redisClient *redis.Client,
	cfg *config.Config,
	proxyRepo ProxyRepository,
) *OpsAlertEvaluatorService {
	svc := NewOpsAlertEvaluatorService(opsService, opsRepo, emailService, redisClient, cfg, proxyRepo)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideOpsCleanupService creates and starts OpsCleanupService (cron scheduled).
// settingRepo 让 cleanup service 自己读 ops_advanced_settings.data_retention 覆盖 cfg；
// opsService 用来反向注入 cleanup hook，以便 UI 改清理设置时能 Reload cron。
func ProvideOpsCleanupService(
	opsRepo OpsRepository,
	db *sql.DB,
	redisClient *redis.Client,
	cfg *config.Config,
	settingRepo SettingRepository,
	opsService *OpsService,
) *OpsCleanupService {
	svc := NewOpsCleanupService(opsRepo, db, redisClient, cfg, settingRepo)
	startBackgroundJob(svc.Start)
	if opsService != nil {
		opsService.SetCleanupReloader(svc)
	}
	return svc
}

func ProvideOpsSystemLogSink(opsRepo OpsRepository) *OpsSystemLogSink {
	if CryptoAdminTestMode() {
		return nil
	}
	sink := NewOpsSystemLogSink(opsRepo)
	sink.Start()
	logger.SetSink(sink)
	return sink
}

// ProvideAuditLogService 创建操作审计日志服务并启动异步写入与保留期清理协程。
// 停止逻辑挂在 cmd/server 的 provideCleanup。
func ProvideAuditLogService(repo AuditLogRepository, settingService *SettingService) *AuditLogService {
	svc := NewAuditLogService(repo, settingService)
	if !CryptoAdminTestReadOnly() {
		svc.Start() // Keep request audit delivery; Start separately gates retention.
	}
	return svc
}

func buildIdempotencyConfig(cfg *config.Config) IdempotencyConfig {
	idempotencyCfg := DefaultIdempotencyConfig()
	if cfg != nil {
		if cfg.Idempotency.DefaultTTLSeconds > 0 {
			idempotencyCfg.DefaultTTL = time.Duration(cfg.Idempotency.DefaultTTLSeconds) * time.Second
		}
		if cfg.Idempotency.SystemOperationTTLSeconds > 0 {
			idempotencyCfg.SystemOperationTTL = time.Duration(cfg.Idempotency.SystemOperationTTLSeconds) * time.Second
		}
		if cfg.Idempotency.ProcessingTimeoutSeconds > 0 {
			idempotencyCfg.ProcessingTimeout = time.Duration(cfg.Idempotency.ProcessingTimeoutSeconds) * time.Second
		}
		if cfg.Idempotency.FailedRetryBackoffSeconds > 0 {
			idempotencyCfg.FailedRetryBackoff = time.Duration(cfg.Idempotency.FailedRetryBackoffSeconds) * time.Second
		}
		if cfg.Idempotency.MaxStoredResponseLen > 0 {
			idempotencyCfg.MaxStoredResponseLen = cfg.Idempotency.MaxStoredResponseLen
		}
		idempotencyCfg.ObserveOnly = cfg.Idempotency.ObserveOnly
	}
	return idempotencyCfg
}

func ProvideIdempotencyCoordinator(repo IdempotencyRepository, cfg *config.Config, encryptor SecretEncryptor) *IdempotencyCoordinator {
	coordinator := NewIdempotencyCoordinator(repo, buildIdempotencyConfig(cfg))
	// Stored idempotent responses can contain one-time secrets (for example the
	// initial redemption-code generation payload). Seal them at rest so a database
	// dump or a read-only replica cannot replay still-redeemable values.
	coordinator.SetStoredResponseEncryptor(encryptor)
	SetDefaultIdempotencyCoordinator(coordinator)
	return coordinator
}

func ProvideSystemOperationLockService(repo IdempotencyRepository, cfg *config.Config) *SystemOperationLockService {
	return NewSystemOperationLockService(repo, buildIdempotencyConfig(cfg))
}

func ProvideIdempotencyCleanupService(repo IdempotencyRepository, cfg *config.Config) *IdempotencyCleanupService {
	svc := NewIdempotencyCleanupService(repo, cfg)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideScheduledTestService creates ScheduledTestService.
func ProvideScheduledTestService(
	planRepo ScheduledTestPlanRepository,
	resultRepo ScheduledTestResultRepository,
	accountRepo AccountRepository,
) *ScheduledTestService {
	svc := NewScheduledTestService(planRepo, resultRepo)
	if releaser, ok := accountRepo.(ScheduledChanshuiPauseReleaser); ok {
		svc.SetChanshuiPauseReleaser(releaser)
	}
	return svc
}

// ProvideScheduledTestRunnerService creates and starts ScheduledTestRunnerService.
func ProvideScheduledTestRunnerService(
	planRepo ScheduledTestPlanRepository,
	scheduledSvc *ScheduledTestService,
	accountTestSvc *AccountTestService,
	rateLimitSvc *RateLimitService,
	subsiteRepo SubsiteRepository,
	cfg *config.Config,
	lockCache LeaderLockCache,
	db *sql.DB,
) *ScheduledTestRunnerService {
	svc := NewScheduledTestRunnerService(planRepo, scheduledSvc, accountTestSvc, rateLimitSvc, cfg)
	svc.SetSubsiteRepo(subsiteRepo)
	svc.SetLeaderLock(lockCache, db)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideOpsScheduledReportService creates and starts OpsScheduledReportService.
func ProvideOpsScheduledReportService(
	opsService *OpsService,
	userService *UserService,
	emailService *subemail.EmailService,
	redisClient *redis.Client,
	cfg *config.Config,
) *OpsScheduledReportService {
	svc := NewOpsScheduledReportService(opsService, userService, emailService, redisClient, cfg)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideAPIKeyAuthCacheInvalidator 提供 API Key 认证缓存失效能力
func ProvideAPIKeyAuthCacheInvalidator(apiKeyService *APIKeyService) APIKeyAuthCacheInvalidator {
	// Start Pub/Sub subscriber for L1 cache invalidation across instances
	apiKeyService.StartAuthCacheInvalidationSubscriber(context.Background())
	return apiKeyService
}

// ProvideImageStorageSettingService 构造异步生图对象存储的后台设置服务。
//
// config.yaml 里的 image_storage 作为回落：后台从未保存过设置时沿用它，
// 使升级前已通过配置文件开启该功能的部署不被打断。
func ProvideImageStorageSettingService(
	settingRepo SettingRepository,
	encryptor SecretEncryptor,
	backup *subbackup.BackupService,
	factory ImageStorageFactory,
	cfg *config.Config,
) *ImageStorageSettingService {
	if cfg.ImageStorage.Enabled && !cfg.ImageStorage.Active() {
		// 列出具体缺失的键。若这些键其实已在环境变量里设过，说明它们没被读进来，
		// 请确认 setDefaults 中已为其注册默认值（见 config.setEnvReachableDefaults）。
		logger.L().Warn("image_storage.enabled is true in config but object storage is not fully configured; configure it in the admin UI or complete the config file",
			zap.Strings("missing_keys", cfg.ImageStorage.MissingCredentialKeys()))
	}
	return NewImageStorageSettingService(settingRepo, encryptor, backup, factory, cfg.ImageStorage)
}

// ProvideImageTaskService 构造异步图片任务服务。
//
// 对象存储是异步图片任务的启用前提：仅当开关打开且凭证齐全时功能才可用，否则整体禁用
// （handler 返回 404，不创建任务、不写 Redis），从而避免大 base64 结果撑爆 Redis。
// 启用状态由 settings 服务在运行时解析，因此后台改开关后无需重启即可生效。
func ProvideImageTaskService(store ImageTaskStore, settings *ImageStorageSettingService) *ImageTaskService {
	return NewImageTaskServiceWithResolver(store, settings.Resolver(), defaultImageTaskTTL, defaultImageTaskExecutionTimeout)
}

// ProvideBackupService creates and starts BackupService
func ProvideBackupService(
	settingRepo SettingRepository,
	cfg *config.Config,
	encryptor SecretEncryptor,
	storeFactory subbackup.BackupObjectStoreFactory,
	dumper subbackup.DBDumper,
	lockCache LeaderLockCache,
	db *sql.DB,
	settingsInvalidationBus SettingCacheInvalidationBus,
) *subbackup.BackupService {
	svc := NewBackupService(settingRepo, cfg, encryptor, storeFactory, dumper)
	svc.SetLeaderLock(lockCache, db)
	svc.SetSettingsInvalidationBus(settingsInvalidationBus)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideOpsService constructs OpsService and wires the SettingService-backed quota
// auto-pause cache sink. Mirrors the SetCleanupReloader pattern: OpsService doesn't
// hold a *SettingService reference, but wire injects a tiny callback so writes to
// ops_advanced_settings immediately propagate into the scheduler hot-path cache.
func ProvideOpsService(
	opsRepo OpsRepository,
	settingRepo SettingRepository,
	cfg *config.Config,
	accountRepo AccountRepository,
	userRepo UserRepository,
	concurrencyService *ConcurrencyService,
	gatewayService *GatewayService,
	openAIGatewayService *OpenAIGatewayService,
	geminiCompatService *GeminiMessagesCompatService,
	antigravityGatewayService *AntigravityGatewayService,
	systemLogSink *OpsSystemLogSink,
	settingService *SettingService,
	authCacheInvalidationWorker *AuthCacheInvalidationWorker,
	liveBalanceOutboxWorker *LiveBalanceAdjustmentOutboxWorker,
	balanceSettlementWorker *UsageBalanceSettlementWorker,
	apiKeyService *APIKeyService,
) *OpsService {
	svc := NewOpsService(
		opsRepo,
		settingRepo,
		cfg,
		accountRepo,
		userRepo,
		concurrencyService,
		gatewayService,
		openAIGatewayService,
		geminiCompatService,
		antigravityGatewayService,
		systemLogSink,
	)
	if settingService != nil {
		svc.SetOpenAIQuotaAutoPauseSettingsSink(settingService.SetOpenAIQuotaAutoPauseSettings)
		// Optional warm-up so the first scheduled request after process start observes
		// a populated cache rather than zero defaults. Best-effort, sync-bounded.
		settingService.WarmOpenAIQuotaAutoPauseSettings(context.Background())
	}
	svc.authCacheInvalidationWorker = authCacheInvalidationWorker
	svc.liveBalanceOutboxWorker = liveBalanceOutboxWorker
	svc.balanceSettlementWorker = balanceSettlementWorker
	svc.apiKeyService = apiKeyService
	startBackgroundJob(func() { svc.StartRuntimeSettingsRefresh(context.Background()) })
	return svc
}

// ProvideOpsIngressRejectAggregator starts the bounded security aggregation
// runtime and attaches it to OpsService, which is the middleware recorder.
func ProvideOpsIngressRejectAggregator(opsRepo OpsRepository, opsService *OpsService) *OpsIngressRejectAggregator {
	repo, ok := opsRepo.(OpsIngressRejectRepository)
	if !ok {
		return nil
	}
	aggregator := NewOpsIngressRejectAggregator(repo)
	startBackgroundJob(aggregator.Start)
	opsService.SetIngressRejectAggregator(aggregator)
	return aggregator
}

// ProvideSettingService wires SettingService with group reader, proxy repo, and GitHub release client.
func ProvideSettingService(scopedKeys ScopedAdminKeyRepository, settingRepo SettingRepository, groupRepo GroupRepository, proxyRepo ProxyRepository, cfg *config.Config, settingsInvalidationBus SettingCacheInvalidationBus, githubClient GitHubReleaseClient) *SettingService {
	svc := NewSettingService(settingRepo, cfg)
	svc.scopedAdminKeyRepo = scopedKeys
	svc.SetDefaultSubscriptionGroupReader(groupRepo)
	svc.SetProxyRepository(proxyRepo)
	svc.SetGitHubReleaseClient(githubClient)
	// Keep every replica's public-settings / injected-HTML caches in step with
	// writes made on any other replica. Without this, a settings change only
	// refreshed the process that handled the request.
	svc.SetSettingsCacheInvalidationBus(settingsInvalidationBus)
	svc.StartSettingsCacheInvalidationSubscriber(context.Background())
	if !CryptoAdminTestMode() {
		if err := svc.LoadForwardedClientIPSettings(context.Background()); err != nil {
			logger.LegacyPrintf("service.setting", "Warning: load forwarded client IP settings failed: %v", err)
		}
		if err := svc.MigrateOpenAIAllowClaudeCodeCodexPluginSetting(context.Background()); err != nil {
			logger.LegacyPrintf("service.setting", "Warning: migrate openai allow Claude Code Codex plugin setting failed: %v", err)
		}
		if err := svc.MigrateCodexBodyFingerprintToSignals(context.Background()); err != nil {
			logger.LegacyPrintf("service.setting", "Warning: migrate codex body fingerprint to signals failed: %v", err)
		}
		if err := svc.MigrateGrokDefaultTextModel(context.Background()); err != nil {
			logger.LegacyPrintf("service.setting", "Warning: migrate Grok default text model failed: %v", err)
		}
	}
	antigravity.SetUserAgentVersionResolver(svc.GetAntigravityUserAgentVersion)
	// enforceCodexIdentityHeaders 是所有 Codex 出站路径共用的纯函数收口点，拿不到 ctx，
	// 故注入无参解析器；解析器内部自带 60s TTL 缓存，热路径不触库。
	SetCodexCanonicalUserAgentResolver(func() string {
		return svc.GetOpenAICodexCanonicalUserAgent(context.Background())
	})
	return svc
}

// ProvideBillingCacheService wires BillingCacheService with its RPM dependencies
// and injects the settings service so the two preauthorization systems can read
// the admin-managed runtime switches from the settings page.
func ProvideBillingCacheService(
	cache BillingCache,
	userRepo UserRepository,
	subRepo UserSubscriptionRepository,
	apiKeyRepo APIKeyRepository,
	rpmCache UserRPMCache,
	rateRepo UserGroupRateRepository,
	cfg *config.Config,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
	settingService *SettingService,
	teamRepo TeamRepository,
	subsiteBonusRepo SubsiteBonusRepository,
) *BillingCacheService {
	svc := NewBillingCacheService(cache, userRepo, subRepo, apiKeyRepo, rpmCache, rateRepo, cfg, userPlatformQuotaRepo)
	svc.SetSettingServiceForBilling(settingService)
	svc.SetTeamRepository(teamRepo)
	svc.SetSubsiteBonusRepository(subsiteBonusRepo)
	return svc
}

// ProvideAPIKeyService wires APIKeyService and connects rate-limit cache invalidation.
func ProvideAPIKeyService(
	apiKeyRepo APIKeyRepository,
	userRepo UserRepository,
	groupRepo GroupRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache APIKeyCache,
	cfg *config.Config,
	billingCacheService *BillingCacheService,
	concurrencyService *ConcurrencyService,
	deferredService *DeferredService,
	teamRepo TeamRepository,
	settingService *SettingService,
) *APIKeyService {
	svc := NewAPIKeyService(apiKeyRepo, userRepo, groupRepo, userSubRepo, userGroupRateRepo, cache, cfg)
	svc.SetRateLimitCacheInvalidator(billingCacheService)
	svc.SetConcurrencyService(concurrencyService)
	svc.SetTeamDependencies(teamRepo, settingService)
	if deferredService != nil {
		svc.SetLastUsedScheduler(deferredService.ScheduleAPIKeyLastUsed)
	}
	return svc
}

// ProvideTeamService wires TeamService with M2-A platform hooks for transactional
// team key deactivation and auth/balance cache invalidation.
func ProvideTeamService(
	teamRepo TeamRepository,
	billingCache *BillingCacheService,
	authCache APIKeyAuthCacheInvalidator,
	settingService *SettingService,
	apiKeyService *APIKeyService,
) *TeamService {
	svc := NewTeamService(teamRepo, billingCache, authCache, settingService)
	svc.SetPlatformHooks(NewTeamPlatformHooks(apiKeyService, billingCache))
	return svc
}

// ProviderSet is the Wire provider set for all services
// ProvideAdmin2FAResetService 装配管理端破玻璃重置 2FA 服务。
//
// 用 Provide 而不是把三个依赖塞进 TotpService：破玻璃只需要「清 TOTP 字段、
// 撤销授权、发通知、写审计」，让 TotpService 去依赖审计仓库与通知邮件服务会
// 把用户自助 2FA 流程也一起绑死在这两个重量级依赖上。
//
// RefreshTokenCache 用来枚举目标用户已知的会话（会话族 ID），step-up 授权键
// 由 RefreshTokenCache + repository.NewTotpCache 同一 Redis 上的
// RevokeStepUpGrantsForUser 删除。这里的 stepUpGrantRevoker 用类型断言从
// TotpCache 取：生产装配下 TotpCache 一定是 *repository.TotpCache。
func ProvideAdmin2FAResetService(
	userRepo UserRepository,
	totpService *TotpService,
	refreshTokenCache RefreshTokenCache,
	notificationEmailService *NotificationEmailService,
	auditLogService *AuditLogService,
) *Admin2FAResetService {
	var stepUp StepUpGrantRevoker
	if revoker, ok := any(totpService.cache).(StepUpGrantRevoker); ok {
		stepUp = revoker
	}
	return NewAdmin2FAResetService(Admin2FAResetDeps{
		UserRepo:      userRepo,
		Totp:          totpService,
		RefreshCache:  refreshTokenCache,
		StepUp:        stepUp,
		Notifications: notificationEmailService,
		Audit:         auditLogService,
	})
}

// ProvideTotpService 在原有构造之后注入 Passkey 凭据仓库：双因子因子策略
// （RequiredFactors）需要判断用户是否绑定了 Passkey。NewTotpService 的签名
// 保持不变，避免大量既有测试构造点改动。
func ProvideTotpService(
	userRepo UserRepository,
	encryptor SecretEncryptor,
	cache TotpCache,
	settingService *SettingService,
	emailService *subemail.EmailService,
	emailQueueService *subemail.EmailQueueService,
	passkeys PasskeyRepository,
) *TotpService {
	svc := NewTotpService(userRepo, encryptor, cache, settingService, emailService, emailQueueService)
	svc.SetPasskeyRepository(passkeys)
	return svc
}

// ProvideAPIKeyVerificationService 在原有构造之后注入「创建 API Key 时是否需要验证身份」的用户开关存储。
// NewAPIKeyVerificationService 的签名保持不变，避免大量既有测试构造点改动；不注入时所有账号按 auto
// （改造前的规则）处理。
func ProvideAPIKeyVerificationService(
	userRepo UserRepository,
	apiKeyRepo APIKeyRepository,
	secretRepo APIKeySecretRepository,
	totp *TotpService,
	passkeys *PasskeyService,
	cache TotpCache,
	createPrefs UserSecurityPreferenceRepository,
) *APIKeyVerificationService {
	svc := NewAPIKeyVerificationService(userRepo, apiKeyRepo, secretRepo, totp, passkeys, cache)
	svc.SetCreateVerificationPreferences(createPrefs)
	return svc
}

// ProvideUserService creates UserService with asynchronous last-active touch
// enabled for production routes so cross-region DB writes do not stall /auth/me.
func ProvideUserService(
	userRepo UserRepository,
	settingRepo SettingRepository,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	billingCache BillingCache,
) *UserService {
	svc := NewUserService(userRepo, settingRepo, authCacheInvalidator, billingCache)
	svc.EnableAsyncLastActiveTouch()
	return svc
}

var ProviderSet = wire.NewSet(
	NewExcelGrantService,
	NewExcelBPSChannel,
	ProvideOpsAutomationService,
	ProvideCredentialGuardService,
	ProvideAccountOpsService,
	// Core services
	ProvideAuthService,
	NewPasskeyService,
	ProvideUserService,
	ProvideAPIKeyService,
	NewAPIKeySecretService,
	ProvideAPIKeyVerificationService,
	NewKeyRotationGateService,
	NewKeyRotationRiskAckService,
	NewIPWhitelistAssistService,
	wire.Bind(new(KeyRotationActiveKeyLister), new(*APIKeyService)),
	wire.Bind(new(KeyRotationRiskAckSettingsProvider), new(*SettingService)),
	ProvideAPIKeyAuthCacheInvalidator,
	ProvideAuthCacheInvalidationWorker,
	ProvideCompositeRouteResolver,
	ProvideRedeemService,
	NewPromoService,
	NewUsageService,
	NewDashboardService,
	ProvidePricingService,
	NewBillingService,
	ProvideBillingCacheService,
	ProvideAnnouncementService,
	ProvideTicketService,
	ProvideAdminService,
	ProvideGatewayService,
	ProvideOpenAIGatewayService,
	ProvideImageStorageSettingService,
	ProvideImageTaskService,
	ProvideBatchImageModelPricingResolver,
	ProvideBatchImagePublicService,
	NewBatchImageDownloadService,
	ProvideBatchImageCleanupService,
	ProvideBatchImageWorkerRuntime,
	wire.Bind(new(AccountRuntimeBlocker), new(*OpenAIGatewayService)),
	NewOAuthService,
	ProvideClaudeResetCreditService,
	ProvideOpenAIOAuthService,
	ProvideGrokOAuthService,
	wire.Bind(new(GrokOAuthTokenService), new(*GrokOAuthService)),
	NewGeminiOAuthService,
	NewGeminiQuotaService,
	NewCompositeTokenCacheInvalidator,
	wire.Bind(new(TokenCacheInvalidator), new(*CompositeTokenCacheInvalidator)),
	NewAntigravityOAuthService,
	ProvideOAuthRefreshAPI,
	ProvideGeminiTokenProvider,
	ProvideGeminiMessagesCompatService,
	ProvideAntigravityTokenProvider,
	ProvideGrokTokenProvider,
	ProvideOpenAITokenProvider,
	ProvideOpenAIQuotaService,
	ProvideOpenAIQuotaAutoResetService,
	ProvideGrokQuotaService,
	ProvideCNProviderQuotaService,
	ProvideCNProviderBalanceService,
	ProvideCNProviderBalanceCheckService,
	ProvideClaudeTokenProvider,
	NewAntigravityGatewayService,
	ProvideRateLimitService,
	ProvideAccountUsageService,
	ProvideAccountTestService,
	ProvideUpstreamBillingProbeService,
	NewPricingIntegrityService,
	ProvideModelWhitelistAutoSyncService,
	ProvideOllamaCloudUsageService,
	ProvideSettingService,
	ProvideBackupService,
	ProvideOpsSystemLogSink,
	ProvideOpsService,
	ProvideOpsIngressRejectAggregator,
	ProvideAuditLogService,
	ProvideOpsMetricsCollector,
	ProvideOpsAggregationService,
	ProvideOpsAlertEvaluatorService,
	ProvideOpsCleanupService,
	ProvideOpsScheduledReportService,
	NewEmailService,
	ProvideNotificationEmailService,
	ProvideEmailQueueService,
	ProvideTurnstileService,
	NewTencentCaptchaService,
	NewAliyunCaptchaService,
	ProvideSubsiteService,
	ProvideSubsiteSecurityService,
	ProvideSubsiteConsoleService,
	ProvideSubsiteCommissionThawWorker,
	NewSubsiteOAuthBrokerService,
	ProvideTeamService,
	NewSubscriptionService,
	wire.Bind(new(DefaultSubscriptionAssigner), new(*SubscriptionService)),
	ProvideConcurrencyService,
	ProvideUserMessageQueueService,
	NewUsageRecordWorkerPool,
	NewBalancePreauthorizationService,
	NewBalancePreauthorizationRecoveryWorker,
	ProvideUsageBalanceSettlementWorker,
	ProvideLiveBalanceAdjustmentOutboxWorker,
	ProvideSchedulerSnapshotService,
	NewIdentityService,
	NewCRSSyncService,
	ProvideUpdateService,
	ProvideTokenRefreshService,
	wire.Bind(new(GrokOAuthReconciler), new(*TokenRefreshService)),
	ProvideAccountExpiryService,
	ProvideOpenAICodexVersionSyncService,
	ProvideProxyExpiryService,
	ProvideSubscriptionExpiryService,
	ProvideTimingWheelService,
	ProvideDashboardAggregationService,
	ProvideUsageCleanupService,
	ProvideUsageExportService,
	ProvideDeferredService,
	NewAntigravityQuotaFetcher,
	NewGrokQuotaFetcher,
	NewUserAttributeService,
	NewUsageCache,
	ProvideTotpService,
	ProvideAdmin2FAResetService,
	NewErrorPassthroughService,
	NewTLSFingerprintProfileService,
	NewDigestSessionStore,
	ProvideIdempotencyCoordinator,
	ProvideSystemOperationLockService,
	ProvideIdempotencyCleanupService,
	ProvideScheduledTestService,
	ProvideScheduledTestRunnerService,
	NewGroupQualityCheckService,
	ProvideGroupCapacityService,
	ProvideChannelService,
	wire.Bind(new(ChannelCacheInvalidator), new(*ChannelService)),
	NewModelPricingResolver,
	ProvideModelPlazaService,
	ProvideSecurityPenaltyService,
	ProvideContentModerationWithPenalties,
	NewAffiliateService,
	ProvidePaymentConfigService,
	NewInvoiceService,
	ProvidePaymentService,
	ProvideAPIKeyDatacenterAutoBlockService,
	ProvideBalanceNotifyService,
	ProvideChannelMonitorV2Service,
	ProvideGroupWatchService,
	ProvideChannelMonitorV2Aggregator,
	ProvideVendorStatusService,
	ProvideUserPlatformQuotaUsageFlusher,
	NewUserPersonalAPIKeyService,
)

// ProvideUserPlatformQuotaUsageFlusher 创建并启动 UserPlatformQuotaUsageFlusher。
func ProvideUserPlatformQuotaUsageFlusher(cfg *config.Config, cache BillingCache, quotaRepo UserPlatformQuotaRepository, tw *TimingWheelService) *UserPlatformQuotaUsageFlusher {
	svc := NewUserPlatformQuotaUsageFlusher(cfg, cache, quotaRepo, tw)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvidePaymentConfigService wraps NewPaymentConfigService to accept the named
// payment.EncryptionKey type instead of raw []byte, avoiding Wire ambiguity.
func ProvidePaymentConfigService(entClient *dbent.Client, settingRepo SettingRepository, key payment.EncryptionKey) *PaymentConfigService {
	return NewPaymentConfigService(entClient, settingRepo, []byte(key))
}

// ProvideBalanceNotifyService creates BalanceNotifyService
func ProvideBalanceNotifyService(emailService *subemail.EmailService, settingRepo SettingRepository, accountRepo AccountRepository, notificationEmailService *NotificationEmailService, userRepo UserRepository) *BalanceNotifyService {
	svc := NewBalanceNotifyService(emailService, settingRepo, accountRepo)
	svc.SetNotificationEmailService(notificationEmailService)
	svc.SetUserReader(userRepo)
	return svc
}

// ProvideUsageBalanceSettlementWorker builds the balance settlement worker. The
// backlog guard and the low-balance observer are only armed while
// billing.balance_merge_settlement_enabled is true; with the switch off the worker
// is the plain legacy one.
func ProvideUsageBalanceSettlementWorker(repo UsageBalanceSettlementRepository, cfg *config.Config, notify *BalanceNotifyService) *UsageBalanceSettlementWorker {
	opts := UsageBalanceSettlementWorkerOptions{}
	if cfg != nil && cfg.Billing.BalanceMergeSettlementEnabled {
		opts.MergeEnabled = true
		opts.MaxBacklog = int64(cfg.Billing.BalanceMergeSettlementMaxBacklog)
		opts.MaxAge = time.Duration(cfg.Billing.BalanceMergeSettlementMaxAgeSeconds) * time.Second
		if notify != nil {
			opts.Observer = notify
		}
	}
	return NewUsageBalanceSettlementWorkerWithOptions(repo, opts)
}

// ProvideSubsiteService builds SubsiteService and starts its Redis Pub/Sub cache invalidation subscriber.
func ProvideSubsiteService(
	repo SubsiteRepository,
	bonusRepo SubsiteBonusRepository,
	cfg *config.Config,
	settingService *SettingService,
	cacheBus SubsiteCacheBus,
	tlsRateLimiter SubsiteTLSRateLimiter,
	affiliateService *AffiliateService,
	apiKeyService *APIKeyService,
) *SubsiteService {
	svc := NewSubsiteService(repo, cfg, settingService, cacheBus, tlsRateLimiter, affiliateService)
	svc.SetBonusRepository(bonusRepo)
	if affiliateService != nil {
		// Wire back-reference without creating a Wire dependency cycle so
		// recharge affiliate rebates enforce subsite rebate_mode anti-arbitrage.
		affiliateService.SetSubsiteService(svc)
	}
	if apiKeyService != nil {
		// Wire back-reference without creating a Wire dependency cycle so
		// group visibility/overlays respect subsite distribution & pricing.
		apiKeyService.SetSubsiteService(svc)
		svc.SetAuthCacheInvalidator(apiKeyService)
		if bc := apiKeyService.BillingCacheService(); bc != nil {
			svc.SetBillingCacheService(bc)
		}
	}
	startBackgroundJob(svc.StartInvalidationSubscriber)
	return svc
}

// ProvideRedeemService wraps NewRedeemService and attaches SubsiteBonusRepository
// for isolated subsite bonus code redemptions.
func ProvideRedeemService(
	redeemRepo RedeemCodeRepository,
	userRepo UserRepository,
	subscriptionService *SubscriptionService,
	cache RedeemCache,
	billingCacheService *BillingCacheService,
	entClient *dbent.Client,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	affiliateService *AffiliateService,
	subsiteBonusRepo SubsiteBonusRepository,
) *RedeemService {
	svc := NewRedeemService(redeemRepo, userRepo, subscriptionService, cache, billingCacheService, entClient, authCacheInvalidator, affiliateService)
	svc.SetSubsiteBonusRepository(subsiteBonusRepo)
	return svc
}

// ProvideSubsiteSecurityService wires SubsiteSecurityService into SettingService,
// EmailService, and Redis cross-instance cache invalidation.
func ProvideSubsiteSecurityService(
	repo SubsiteSecurityRepository,
	subsiteService *SubsiteService,
	settingService *SettingService,
	userService *UserService,
	emailService *subemail.EmailService,
	turnstileService *captcha.TurnstileService,
	aliyunCaptchaService *captcha.AliyunCaptchaService,
	versionStore SubsiteSecurityVersionStore,
) *SubsiteSecurityService {
	svc := NewSubsiteSecurityService(repo, subsiteService, turnstileService, aliyunCaptchaService, emailService)
	svc.SetVersionStore(versionStore)
	if settingService != nil {
		settingService.SetSubsiteSecurityReader(svc)
	}
	if userService != nil {
		userService.SetSubsiteSecurityReader(svc)
	}
	if emailService != nil {
		emailService.SetSubsiteSecurityReader(svc)
		if settingService != nil {
			settingService.SubscribeSettingsChange(emailService.InvalidateConfigCache)
		}
	}
	return svc
}

// ProvideChannelService creates ChannelService and attaches AccountRepository
// while preserving the 5-arg NewChannelService constructor used by unit tests.
func ProvideChannelService(
	repo ChannelRepository,
	groupRepo GroupRepository,
	accountRepo AccountRepository,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	pricingService *PricingService,
	billingService *BillingService,
	cachePubSub ChannelCachePubSub,
) *ChannelService {
	svc := NewChannelService(repo, groupRepo, authCacheInvalidator, pricingService, cachePubSub)
	svc.SetAccountRepository(accountRepo)
	svc.SetBillingService(billingService)
	return svc
}

// ProvideSubsiteConsoleService wraps NewSubsiteConsoleService and attaches
// SubsiteSecurityService, GroupWatch subsite price-change notifications,
// and self-operated account/group repositories + scheduler snapshot cache.
func ProvideSubsiteConsoleService(
	subsiteService *SubsiteService,
	userRepo UserRepository,
	apiKeyRepo APIKeyRepository,
	announcementSvc *announcement.AnnouncementService,
	authService *AuthService,
	emailService *subemail.EmailService,
	totpService *TotpService,
	billingCache *BillingCacheService,
	authCache APIKeyAuthCacheInvalidator,
	settingService *SettingService,
	securityService *SubsiteSecurityService,
	groupWatchService *GroupWatchService,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	schedulerSnapshot *SchedulerSnapshotService,
	accountTestSvc *AccountTestService,
	upstreamBillingProbeSvc *UpstreamBillingProbeService,
	rateLimitSvc *RateLimitService,
	paymentService *PaymentService,
	concurrencyService *ConcurrencyService,
	proxyRepo ProxyRepository,
	proxyProber ProxyExitInfoProber,
) *SubsiteConsoleService {
	svc := NewSubsiteConsoleService(subsiteService, userRepo, apiKeyRepo, announcementSvc, authService, emailService, totpService, billingCache, authCache, settingService)
	svc.SetSecurityService(securityService)
	if totpService != nil && subsiteService != nil {
		totpService.SetSubsiteService(subsiteService)
	}
	if groupWatchService != nil {
		if subsiteService != nil {
			groupWatchService.SetSubsiteService(subsiteService)
		}
		svc.SetGroupPriceChangeNotifier(groupWatchService)
	}
	svc.SetSelfOperatedDeps(accountRepo, groupRepo, schedulerSnapshot)
	svc.SetSelfOperatedR4Deps(accountTestSvc, upstreamBillingProbeSvc, rateLimitSvc)
	svc.SetPaymentService(paymentService)
	svc.SetConcurrencyService(concurrencyService)
	svc.SetSelfOperatedProxyDeps(proxyRepo, proxyProber)
	if subsiteService != nil {
		svc.SetAffiliateService(subsiteService.AffiliateService())
	}
	return svc
}

// ProvideSubsiteCommissionThawWorker builds and starts the leader-locked worker
// that periodically thaws matured frozen subsite commissions.
func ProvideSubsiteCommissionThawWorker(
	repo SubsiteRepository,
	lockCache LeaderLockCache,
	db *sql.DB,
) *SubsiteCommissionThawWorker {
	worker := NewSubsiteCommissionThawWorker(repo, 0)
	worker.SetLeaderLock(lockCache, db)
	startBackgroundJob(worker.Start)
	return worker
}

// ProvideAnnouncementService creates AnnouncementService and attaches SubsiteService
// so per-subsite show_main_announcements preferences are honored across all entrypoints.
func ProvideAnnouncementService(
	announcementRepo announcement.AnnouncementRepository,
	readRepo announcement.AnnouncementReadRepository,
	userRepo UserRepository,
	userSubRepo UserSubscriptionRepository,
	subsiteService *SubsiteService,
) *announcement.AnnouncementService {
	svc := NewAnnouncementService(announcementRepo, readRepo, userRepo, userSubRepo)
	svc.SetSubsiteVisibilityChecker(subsiteService)
	return svc
}

// ProvideTurnstileService attaches active-subsite domain verification to TurnstileService.
func ProvideTurnstileService(settingService *SettingService, verifier captcha.TurnstileVerifier, subsiteService *SubsiteService) *captcha.TurnstileService {
	svc := NewTurnstileService(settingService, verifier)
	svc.SetSubsiteDomainChecker(subsiteService)
	return svc
}

// ProvideNotificationEmailService attaches active-subsite branding/origin resolution to notification emails.
func ProvideNotificationEmailService(settingRepo SettingRepository, emailService *subemail.EmailService, subsiteService *SubsiteService) *NotificationEmailService {
	svc := NewNotificationEmailService(settingRepo, emailService)
	svc.SetSubsiteService(subsiteService)
	if emailService != nil && subsiteService != nil {
		WireEmailSubsiteService(emailService, subsiteService)
	}
	return svc
}

// ProvidePaymentService creates PaymentService and attaches notification email delivery.
func ProvidePaymentService(entClient *dbent.Client, registry *payment.Registry, loadBalancer payment.LoadBalancer, redeemService *RedeemService, subscriptionSvc *SubscriptionService, configService *PaymentConfigService, userRepo UserRepository, groupRepo GroupRepository, affiliateService *AffiliateService, notificationEmailService *NotificationEmailService, subsiteService *SubsiteService, invoiceService *subinvoice.InvoiceService, concurrencySvc *ConcurrencyService, cfg *config.Config) *PaymentService {
	svc := NewPaymentService(entClient, registry, loadBalancer, redeemService, subscriptionSvc, configService, userRepo, groupRepo, affiliateService)
	svc.SetNotificationEmailService(notificationEmailService)
	svc.SetSubsiteService(subsiteService)
	svc.SetInvoiceChecker(invoiceService)
	svc.SetConcurrencyService(concurrencySvc)
	svc.SetConfig(cfg)
	return svc
}

// ProvidePaymentOrderExpiryService creates and starts PaymentOrderExpiryService.
func ProvidePaymentOrderExpiryService(paymentSvc *PaymentService, lockCache LeaderLockCache, db *sql.DB) *PaymentOrderExpiryService {
	svc := NewPaymentOrderExpiryService(paymentSvc, 60*time.Second)
	svc.SetLeaderLock(lockCache, db)
	startBackgroundJob(svc.Start)
	return svc
}

// ProvideChannelMonitorV2Service wires settings for user-facing privacy flags
// (e.g. hide RPM/TPM throughput).
func ProvideChannelMonitorV2Service(repo ChannelMonitorV2Repository, settingService *SettingService, quality *GroupQualityCheckService) *ChannelMonitorV2Service {
	svc := NewChannelMonitorV2Service(repo)
	svc.SetRuntimeReader(settingService)
	svc.SetGroupQualityCheckService(quality)
	// Smart routing consumes this cache when several groups can serve the same
	// model; the monitor remains the single source of truth for the signals.
	SetDefaultGroupRouteQualityCache(NewGroupRouteQualityCache(NewChannelMonitorRouteQualitySource(svc)))
	return svc
}

// ProvideAdminService wraps NewAdminService and wires SubsiteService so platform
// admin updates to user allowed_groups or group exclusivity immediately sync
// subsite exclusive-group permissions and caches.
func ProvideAdminService(
	cfg *config.Config,
	userRepo UserRepository,
	groupRepo AdminGroupRepository,
	accountRepo AdminAccountRepository,
	proxyRepo ProxyRepository,
	apiKeyRepo APIKeyRepository,
	redeemCodeRepo RedeemCodeRepository,
	userGroupRateRepo UserGroupRateRepository,
	userRPMCache UserRPMCache,
	billingCacheService *BillingCacheService,
	proxyProber ProxyExitInfoProber,
	proxyLatencyCache ProxyLatencyCache,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	entClient *dbent.Client,
	settingService *SettingService,
	defaultSubAssigner DefaultSubscriptionAssigner,
	userSubRepo UserSubscriptionRepository,
	privacyClientFactory PrivacyClientFactory,
	runtimeBlocker AccountRuntimeBlocker,
	affiliateService *AffiliateService,
	compositeRouteRepo CompositeModelRouteRepository,
	compositeResolver *CompositeRouteResolver,
	channelCacheInvalidator ChannelCacheInvalidator,
	subsiteService *SubsiteService,
	teamRepo TeamRepository,
	userPlatformQuotaRepo UserPlatformQuotaRepository,
) AdminService {
	svc := NewAdminService(
		cfg,
		userRepo,
		groupRepo,
		accountRepo,
		proxyRepo,
		apiKeyRepo,
		redeemCodeRepo,
		userGroupRateRepo,
		userRPMCache,
		billingCacheService,
		proxyProber,
		proxyLatencyCache,
		authCacheInvalidator,
		entClient,
		settingService,
		defaultSubAssigner,
		userSubRepo,
		privacyClientFactory,
		runtimeBlocker,
		affiliateService,
		compositeRouteRepo,
		compositeResolver,
		channelCacheInvalidator,
	)
	if setter, ok := svc.(interface {
		SetSubsiteService(*SubsiteService)
	}); ok {
		setter.SetSubsiteService(subsiteService)
	}
	if setter, ok := svc.(interface {
		SetTeamRepository(TeamRepository)
	}); ok {
		setter.SetTeamRepository(teamRepo)
	}
	if setter, ok := svc.(interface {
		SetUserPlatformQuotaRepository(UserPlatformQuotaRepository)
	}); ok {
		setter.SetUserPlatformQuotaRepository(userPlatformQuotaRepo)
	}
	return svc
}

// ProvideGroupWatchService wires group-watch subscriptions, status transition
// notifications, and admin group price-change callbacks.
func ProvideGroupWatchService(
	repo GroupWatchRepository,
	monitorRepo ChannelMonitorV2Repository,
	apiKeyService *APIKeyService,
	settingRepo SettingRepository,
	notificationEmailService *NotificationEmailService,
	adminService AdminService,
) *GroupWatchService {
	svc := NewGroupWatchService(repo, monitorRepo, apiKeyService, settingRepo, notificationEmailService)
	if setter, ok := adminService.(interface {
		SetGroupPriceChangeNotifier(GroupPriceChangeNotifier)
	}); ok {
		setter.SetGroupPriceChangeNotifier(svc)
	}
	return svc
}

// ProvideChannelMonitorV2Aggregator starts the passive minute-rollup worker.
// Aggregation only runs when channel_monitor_enabled=true and mode=v2 (and V2 config enabled).
// Set CHANNEL_MONITOR_V2_DISABLE_AGGREGATOR=1 to skip this worker independently
// of SUB2API_DISABLE_BACKGROUND_JOBS.
func ProvideChannelMonitorV2Aggregator(repo ChannelMonitorV2Repository, db *sql.DB, settingService *SettingService, lockCache LeaderLockCache, groupWatch *GroupWatchService) *ChannelMonitorV2Aggregator {
	aggregator := NewChannelMonitorV2Aggregator(repo, db, settingService)
	aggregator.SetLeaderLock(lockCache, db)
	aggregator.SetGroupWatchEvaluator(groupWatch)
	if os.Getenv("CHANNEL_MONITOR_V2_DISABLE_AGGREGATOR") == "1" {
		return aggregator
	}
	startBackgroundJob(aggregator.Start)
	return aggregator
}

// ProvideClaudeResetCreditService wires the Claude reset query and, with the
// idempotency store and Redis leases, manual redemption.
func ProvideClaudeResetCreditService(accounts AccountRepository, tokens *ClaudeTokenProvider, proxies ProxyRepository, settings *SettingService, idem *IdempotencyCoordinator, locks LeaderLockCache) *ClaudeResetCreditService {
	s := NewClaudeResetCreditService(accounts, tokens, proxies, settings)
	s.ConfigureRedemption(idem, locks)
	return s
}

// NewIPRiskManager shares the existing Redis infrastructure; policy defaults
// remain disabled until explicitly configured by the primary administrator.
func NewIPRiskManager(settings *SettingService, client *redis.Client) *iprisk.Manager {
	return iprisk.New(settings.IPRiskStore(), client, iprisk.NewGeoJSResolver(client), false)
}

type redisVendorStatusCache struct {
	client *redis.Client
}

func (c *redisVendorStatusCache) Get(ctx context.Context, key string) ([]byte, error) {
	return c.client.Get(ctx, key).Bytes()
}

func (c *redisVendorStatusCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return c.client.Set(ctx, key, value, ttl).Err()
}

// ProvideVendorStatusService constructs VendorStatusService with optional Redis shared cache.
func ProvideVendorStatusService(rdb *redis.Client) *VendorStatusService {
	var cache VendorStatusSnapshotCache
	if rdb != nil {
		cache = &redisVendorStatusCache{client: rdb}
	}
	return NewVendorStatusService(cache)
}
