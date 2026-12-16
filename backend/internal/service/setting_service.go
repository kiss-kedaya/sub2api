package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"golang.org/x/sync/singleflight"
)

const (
	GrokDefaultBaseURLModeAPI     = "api"
	GrokDefaultBaseURLModeUSEast1 = "us-east-1"
	GrokDefaultBaseURLModeUSWest2 = "us-west-2"
	GrokDefaultBaseURLModeEUWest1 = "eu-west-1"
	GrokDefaultBaseURLModeCLI     = "cli"
)

func normalizeGrokDefaultBaseURLMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case GrokDefaultBaseURLModeAPI:
		return GrokDefaultBaseURLModeAPI
	case GrokDefaultBaseURLModeUSEast1:
		return GrokDefaultBaseURLModeUSEast1
	case GrokDefaultBaseURLModeUSWest2:
		return GrokDefaultBaseURLModeUSWest2
	case GrokDefaultBaseURLModeEUWest1:
		return GrokDefaultBaseURLModeEUWest1
	case GrokDefaultBaseURLModeCLI:
		return GrokDefaultBaseURLModeCLI
	default:
		return GrokDefaultBaseURLModeCLI
	}
}

func GrokBaseURLForMode(mode string) string {
	switch normalizeGrokDefaultBaseURLMode(mode) {
	case GrokDefaultBaseURLModeAPI:
		return xai.DefaultBaseURL
	case GrokDefaultBaseURLModeUSEast1:
		return xai.DefaultUSEast1BaseURL
	case GrokDefaultBaseURLModeUSWest2:
		return xai.DefaultUSWest2BaseURL
	case GrokDefaultBaseURLModeEUWest1:
		return xai.DefaultEUWest1BaseURL
	default:
		return xai.DefaultCLIBaseURL
	}
}

func (s *SettingService) GetGrokDefaultBaseURLMode(ctx context.Context) string {
	if s == nil {
		return GrokDefaultBaseURLModeCLI
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		return s.grokDefaultBaseURLModeSnapshotOnly()
	}
	if s.settingRepo == nil {
		return GrokDefaultBaseURLModeCLI
	}
	mode, err := s.loadGrokDefaultBaseURLModeCached(ctx)
	if err != nil {
		return GrokDefaultBaseURLModeCLI
	}
	return mode
}

// loadGrokDefaultBaseURLMode is the legacy synchronous loader.  Keep it
// separate from the snapshot-only wrapper so background refreshes can bypass
// the request marker without recursively taking the non-blocking branch.
func (s *SettingService) loadGrokDefaultBaseURLMode(ctx context.Context) (string, error) {
	if s == nil || s.settingRepo == nil {
		return GrokDefaultBaseURLModeCLI, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gatewayForwardingDBTimeout)
	defer cancel()
	raw, err := s.settingRepo.GetValue(dbCtx, SettingKeyGrokDefaultBaseURLMode)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return GrokDefaultBaseURLModeCLI, nil
		}
		return GrokDefaultBaseURLModeCLI, err
	}
	return normalizeGrokDefaultBaseURLMode(raw), nil
}

func (s *SettingService) loadGrokDefaultBaseURLModeCached(ctx context.Context) (string, error) {
	if s == nil {
		return GrokDefaultBaseURLModeCLI, nil
	}
	now := time.Now()
	if cached, ok := s.grokDefaultBaseURLModeCache.Load().(*cachedGrokDefaultBaseURLMode); ok && cached != nil && cached.mode != "" && hotSettingCacheFresh(cached.expiresAt, now) {
		return cached.mode, nil
	}
	value, err, _ := s.grokDefaultBaseURLModeSF.Do(hotSettingGrokModeKey, func() (any, error) {
		if cached, ok := s.grokDefaultBaseURLModeCache.Load().(*cachedGrokDefaultBaseURLMode); ok && cached != nil && cached.mode != "" && hotSettingCacheFresh(cached.expiresAt, time.Now()) {
			return cached.mode, nil
		}
		mode, loadErr := s.loadGrokDefaultBaseURLMode(ctx)
		ttl := hotSettingCacheTTL
		if loadErr != nil {
			ttl = settingRefreshBackoffBase
		}
		s.grokDefaultBaseURLModeCache.Store(&cachedGrokDefaultBaseURLMode{mode: mode, expiresAt: time.Now().Add(ttl).UnixNano()})
		return mode, loadErr
	})
	mode, ok := value.(string)
	if !ok || mode == "" {
		mode = GrokDefaultBaseURLModeCLI
	}
	return mode, err
}

func (s *SettingService) publishGrokDefaultBaseURLMode(mode string) {
	if s == nil {
		return
	}
	s.grokDefaultBaseURLModeSF.Forget(hotSettingGrokModeKey)
	s.grokDefaultBaseURLModeCache.Store(&cachedGrokDefaultBaseURLMode{
		mode:      normalizeGrokDefaultBaseURLMode(mode),
		expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano(),
	})
}

func (s *SettingService) GetGrokDefaultBaseURL(ctx context.Context) string {
	return GrokBaseURLForMode(s.GetGrokDefaultBaseURLMode(ctx))
}

func (s *SettingService) ResolveGrokBaseURL(ctx context.Context, account *Account) string {
	def := xai.DefaultCLIBaseURL
	if s != nil {
		def = s.GetGrokDefaultBaseURL(ctx)
	}
	if account == nil {
		return def
	}
	return account.GetGrokBaseURLOr(def)
}

var (
	ErrRegistrationDisabled   = infraerrors.Forbidden("REGISTRATION_DISABLED", "registration is currently disabled")
	ErrSettingNotFound        = infraerrors.NotFound("SETTING_NOT_FOUND", "setting not found")
	ErrDefaultSubGroupInvalid = infraerrors.BadRequest(
		"DEFAULT_SUBSCRIPTION_GROUP_INVALID",
		"default subscription group must exist and be subscription type",
	)
	ErrDefaultSubGroupDuplicate = infraerrors.BadRequest(
		"DEFAULT_SUBSCRIPTION_GROUP_DUPLICATE",
		"default subscription group cannot be duplicated",
	)
)

type SettingRepository interface {
	Get(ctx context.Context, key string) (*Setting, error)
	GetValue(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
	GetMultiple(ctx context.Context, keys []string) (map[string]string, error)
	SetMultiple(ctx context.Context, settings map[string]string) error
	GetAll(ctx context.Context) (map[string]string, error)
	Delete(ctx context.Context, key string) error
}

// SettingPrefixPruner is an optional extension implemented by SettingRepository
// to prune expired high-cardinality runtime ledger rows in bounded batches.
type SettingPrefixPruner interface {
	PruneExpiredByKeyPrefix(ctx context.Context, prefix string, olderThan time.Time, limit int) (int64, error)
}

const (
	cryptoSweepAlertKeyPrefix = "crypto.sweep.alert.v1."
	ticketReplyEmailKeyPrefix = "ticket_reply_email:"
)

// NonConfigSettingKeyPrefixes returns every high-cardinality runtime ledger or
// outbox key prefix stored in the settings table that is never read as system
// configuration via GetAll().
//
// Each prefix ends with a namespace separator (':' or '.') so it cannot match
// sibling configuration keys.
func NonConfigSettingKeyPrefixes() []string {
	emailPrefixes := NotificationEmailRecordKeyPrefixes()
	out := make([]string, 0, len(emailPrefixes)+3)
	out = append(out, emailPrefixes...)
	out = append(out,
		notificationEmailPreferenceKeyPrefix,
		cryptoSweepAlertKeyPrefix,
		ticketReplyEmailKeyPrefix,
	)
	return out
}

// IsNonConfigSettingKey reports whether key belongs to a high-cardinality
// runtime ledger or outbox namespace excluded from GetAll().
func IsNonConfigSettingKey(key string) bool {
	for _, prefix := range NonConfigSettingKeyPrefixes() {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// DefaultSubscriptionGroupReader validates group references used by default subscriptions.
type DefaultSubscriptionGroupReader interface {
	GetByID(ctx context.Context, id int64) (*Group, error)
}

// WebSearchManagerBuilder creates a websearch.Manager from config (injected by infra layer).
// proxyURLs maps proxy ID to resolved URL for provider-level proxy support.
type WebSearchManagerBuilder func(cfg *WebSearchEmulationConfig, proxyURLs map[int64]string)

// SettingService 系统设置服务
type SettingService struct {
	requestCaptureRuntime *captureRuntime
	scopedAdminKeyRepo    ScopedAdminKeyRepository
	settingRepo           SettingRepository
	defaultSubGroupReader DefaultSubscriptionGroupReader
	proxyRepo             ProxyRepository // for resolving websearch provider proxy URLs
	subsiteSecurityReader SubsiteSecurityReader
	cfg                   *config.Config
	// billingPreauthRuntimeCache 缓存「预扣费系统运行时开关」的 SettingsService 视图，
	// 短 TTL，避免计费热路径每请求打 settings 表。
	billingPreauthRuntimeCache atomic.Value // *cachedBillingPreauthorizationRuntime
	// billingPricingGuardCache 缓存「缺失定价守卫与计费回退策略」（5s TTL，无锁读取）。
	billingPricingGuardCache           atomic.Pointer[cachedBillingPricingGuardSettings]
	billingPricingGuardSF              singleflight.Group
	onUpdate                           func() // Callback when settings are updated (for cache invalidation)
	version                            string // Application version
	webSearchManagerBuilder            WebSearchManagerBuilder
	antigravityUAVersionCache          atomic.Value // *cachedAntigravityUserAgentVersion
	antigravityUAVersionSF             singleflight.Group
	antigravityUAVersionRefresh        settingRefreshBackoff
	openAICodexUACache                 atomic.Value // *cachedOpenAICodexUserAgent
	openAICodexUASF                    singleflight.Group
	openAICodexUARefresh               settingRefreshBackoff
	openAICodexVersionCache            atomic.Value // *cachedOpenAICodexClientVersion
	openAICodexVersionSF               singleflight.Group
	openAICodexVersionRefresh          settingRefreshBackoff
	codexRestrictionPolicyCache        atomic.Value // *cachedCodexRestrictionPolicy
	codexRestrictionPolicySF           singleflight.Group
	codexRestrictionPolicyRefresh      settingRefreshBackoff
	openAICodexTicketEnabledCache      atomic.Value // *cachedOpenAICodexTicketEnabled
	openAICodexTicketEnabledSF         singleflight.Group
	openAICodexTicketEnabledRefresh    settingRefreshBackoff
	openAICodexTicketHarvestProxyCache atomic.Value // *cachedOpenAICodexTicketHarvestProxy
	openAICodexTicketHarvestProxySF    singleflight.Group

	cyberSessionBlockRuntimeCache atomic.Value // *cachedCyberSessionBlockRuntime
	cyberSessionBlockRuntimeSF    singleflight.Group
	cyberSessionBlockRefresh      settingRefreshBackoff

	// panelRateLimitCache 面板 API 限流配置进程内缓存（*cachedPanelRateLimitSettings）。
	// 面板每个认证请求都会读取，禁止在热路径上直接访问 DB。
	panelRateLimitCache atomic.Value
	panelRateLimitSF    singleflight.Group
	// adminAuthProbeCache 管理端 401/403 探测告警配置（*cachedAdminAuthProbeSettings）。
	// 鉴权失败路径每请求都会读取，同样禁止直连 DB。
	adminAuthProbeCache  atomic.Value
	adminAuthProbeSF     singleflight.Group
	tablePaginationCache atomic.Pointer[cachedTablePaginationLimits]
	tablePaginationMu    sync.Mutex

	// registrationEmailBlacklistCache 精确邮箱黑名单进程内缓存（*registrationEmailBlacklistIndex，60s TTL）。
	// 公开的注册与发码接口每次请求都会读取，禁止在热路径上直接访问 DB。
	// registrationEmailBlacklistMu 串行化刷新时的「读 DB + 写缓存」与保存后的写缓存，
	// 避免进行中的刷新用旧名单覆盖刚保存的名单。
	registrationEmailBlacklistMu    sync.Mutex
	registrationEmailBlacklistCache atomic.Value
	registrationEmailBlacklistSF    singleflight.Group

	// openAIQuotaAutoPauseSettingsCache holds the most recently observed quota auto-pause
	// settings. GetOpenAIQuotaAutoPauseSettings reads this atomic.Value on the request hot
	// path without ever blocking on the DB; when the cached entry expires, a background
	// goroutine refreshes it via openAIQuotaAutoPauseSettingsSF (stale-while-revalidate).
	// This per-service field also gives tests natural isolation — each SettingService
	// instance owns its own cache, no shared package-level state.
	openAIQuotaAutoPauseSettingsCache atomic.Value // *cachedOpenAIQuotaAutoPauseSettings
	openAIQuotaAutoPauseSettingsSF    singleflight.Group
	openAIAPIKeyHealthBreakerCache    atomic.Value // *cachedOpenAIAPIKeyHealthBreakerSettings
	openAIAPIKeyHealthBreakerSF       singleflight.Group
	openAIAPIKeyHealthBreakerRefresh  settingRefreshBackoff
	ungroupedKeySchedulingCache       atomic.Value // *cachedUngroupedKeyScheduling
	ungroupedKeySchedulingSF          singleflight.Group
	ungroupedKeySchedulingRefresh     settingRefreshBackoff

	// codexQuotaOverdraftRuntimeCache is a short stale-while-revalidate cache
	// for the two admin-controlled Codex overdraft gates.  It avoids a database
	// round trip on every high-volume gateway request while allowing each API
	// replica to observe a panel change within a few seconds.
	codexQuotaOverdraftRuntimeCache      atomic.Value // *cachedCodexQuotaOverdraftRuntime
	codexQuotaOverdraftRuntimeSF         singleflight.Group
	codexQuotaOverdraftRuntimeRefreshing atomic.Bool

	channelMonitorRuntimeListenersMu sync.Mutex
	channelMonitorRuntimeListeners   []func()
	settingsChangeListenersMu        sync.Mutex
	settingsChangeListeners          []func()
	// Package-level forwarding/version caches retain their legacy API. These
	// gates keep snapshot-only callers non-blocking when those caches expire.
	gatewayForwardingRefresh settingRefreshBackoff
	versionBoundsRefresh     settingRefreshBackoff

	// Gateway request settings are read at very high frequency.  Keep a
	// per-service immutable copy so snapshot-authoritative requests can serve a
	// stale value (or the documented safe default) while a single background
	// refresh talks to PostgreSQL.  The backoff state prevents a database outage
	// from turning every request into a new refresh goroutine.
	grokDefaultBaseURLModeCache   atomic.Value // *cachedGrokDefaultBaseURLMode
	grokDefaultBaseURLModeSF      singleflight.Group
	grokDefaultBaseURLModeRefresh settingRefreshBackoff

	betaPolicyCache   atomic.Value // *cachedBetaPolicySettings
	betaPolicySF      singleflight.Group
	betaPolicyRefresh settingRefreshBackoff

	openAIFastPolicyCache   atomic.Value // *cachedOpenAIFastPolicySettings
	openAIFastPolicySF      singleflight.Group
	openAIFastPolicyRefresh settingRefreshBackoff

	rectifierCache   atomic.Value // *cachedRectifierSettings
	rectifierSF      singleflight.Group
	rectifierRefresh settingRefreshBackoff

	gatewayIPNoticeCache      atomic.Pointer[cachedGatewayIPNotice]
	gatewayIPNoticeMu         sync.Mutex
	gatewayIPNoticeRefreshing atomic.Bool

	zeroOutputBillingCache    atomic.Value // *cachedZeroOutputBillingSettings
	zeroOutputBillingSF       singleflight.Group
	zeroOutputCancelGuardOnce sync.Once
	zeroOutputCancelGuard     *ZeroOutputCancelGuard

	maxOutputTokensCapCache atomic.Value // *cachedMaxOutputTokensCapSettings
	maxOutputTokensCapSF    singleflight.Group

	githubReleaseClient          GitHubReleaseClient
	releaseChangelogHistoryCache atomic.Value // *cachedReleaseChangelogHistory
	releaseChangelogHistorySF    singleflight.Group

	// Cross-instance settings invalidation. settingsVersion is bumped on every
	// settings change this process observes (local write or peer broadcast) and
	// keys the embedded frontend server's rendered-HTML cache. The subscriber
	// fields follow the API key auth invalidation pattern: one retrying
	// goroutine, started once, stopped on shutdown.
	settingsInvalidationBusMu  sync.RWMutex
	settingsInvalidationBus    SettingCacheInvalidationBus
	settingsVersion            atomic.Uint64
	settingsInvalidationStart  sync.Once
	settingsInvalidationStop   sync.Once
	settingsInvalidationCancel context.CancelFunc
	settingsInvalidationWG     sync.WaitGroup
}

// settingRefreshBackoff gates stale-while-revalidate attempts.  It is kept
// separate from singleflight: singleflight coalesces callers that arrive at
// the same instant, while this state also suppresses retries after a failed
// refresh for an exponentially increasing interval.
type settingRefreshBackoff struct {
	mu        sync.Mutex
	inFlight  bool
	failures  int
	nextTryAt time.Time
}

type cachedGrokDefaultBaseURLMode struct {
	mode      string
	expiresAt int64
}

type cachedBetaPolicySettings struct {
	settings  *BetaPolicySettings
	expiresAt int64
}

type cachedOpenAIFastPolicySettings struct {
	settings  *OpenAIFastPolicySettings
	expiresAt int64
}

type cachedRectifierSettings struct {
	settings  *RectifierSettings
	expiresAt int64
}

type cachedUngroupedKeyScheduling struct {
	allowed   bool
	expiresAt int64
}

const (
	hotSettingCacheTTL  = 60 * time.Second
	hotSettingDBTimeout = 5 * time.Second
)

func hotSettingCacheFresh(expiresAt int64, now time.Time) bool {
	return expiresAt > now.UnixNano()
}

const (
	settingRefreshBackoffBase = 5 * time.Second
	settingRefreshBackoffMax  = time.Minute
)

func (b *settingRefreshBackoff) tryStart(now time.Time) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.inFlight || (!b.nextTryAt.IsZero() && now.Before(b.nextTryAt)) {
		return false
	}
	b.inFlight = true
	return true
}

func (b *settingRefreshBackoff) finish(err error) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inFlight = false
	if err == nil {
		b.failures = 0
		b.nextTryAt = time.Time{}
		return
	}
	b.failures++
	delay := settingRefreshBackoffBase
	for i := 1; i < b.failures && delay < settingRefreshBackoffMax; i++ {
		delay *= 2
		if delay >= settingRefreshBackoffMax {
			delay = settingRefreshBackoffMax
			break
		}
	}
	b.nextTryAt = time.Now().Add(delay)
}

// DefaultPlatformQuotaSetting 单 platform 三档限额（nil = 沿用上层；0 = 显式禁用；>0 = 上限）
type DefaultPlatformQuotaSetting struct {
	DailyLimitUSD   *float64 `json:"daily"`
	WeeklyLimitUSD  *float64 `json:"weekly"`
	MonthlyLimitUSD *float64 `json:"monthly"`
}

// HasAnyLimit reports whether at least one quota window (daily, weekly, monthly) is configured.
// An explicit zero counts as a configured limit; nil means unlimited.
func (q *DefaultPlatformQuotaSetting) HasAnyLimit() bool {
	return q != nil && (q.DailyLimitUSD != nil || q.WeeklyLimitUSD != nil || q.MonthlyLimitUSD != nil)
}

type ProviderDefaultGrantSettings struct {
	Balance          float64
	Concurrency      int
	Subscriptions    []DefaultSubscriptionSetting
	GrantOnSignup    bool
	GrantOnFirstBind bool
	PlatformQuotas   map[string]*DefaultPlatformQuotaSetting // key = platform name
}

type AuthSourceDefaultSettings struct {
	Email                        ProviderDefaultGrantSettings
	LinuxDo                      ProviderDefaultGrantSettings
	OIDC                         ProviderDefaultGrantSettings
	WeChat                       ProviderDefaultGrantSettings
	GitHub                       ProviderDefaultGrantSettings
	Google                       ProviderDefaultGrantSettings
	DingTalk                     ProviderDefaultGrantSettings
	ForceEmailOnThirdPartySignup bool
}

type authSourceDefaultKeySet struct {
	// source 是 auth source 标识（如 "email"、"github"），仅用于 parse 时
	// slog.Warn 诊断输出，不再参与 key 拼接（platformQuotas 字段已存完整 key）。
	source           string
	balance          string
	concurrency      string
	subscriptions    string
	grantOnSignup    string
	grantOnFirstBind string
	platformQuotas   string // SettingKeyAuthSourcePlatformQuotas(source)
}

var (
	emailAuthSourceDefaultKeys = authSourceDefaultKeySet{
		source:           "email",
		balance:          SettingKeyAuthSourceDefaultEmailBalance,
		concurrency:      SettingKeyAuthSourceDefaultEmailConcurrency,
		subscriptions:    SettingKeyAuthSourceDefaultEmailSubscriptions,
		grantOnSignup:    SettingKeyAuthSourceDefaultEmailGrantOnSignup,
		grantOnFirstBind: SettingKeyAuthSourceDefaultEmailGrantOnFirstBind,
		platformQuotas:   SettingKeyAuthSourcePlatformQuotas("email"),
	}
	linuxDoAuthSourceDefaultKeys = authSourceDefaultKeySet{
		source:           "linuxdo",
		balance:          SettingKeyAuthSourceDefaultLinuxDoBalance,
		concurrency:      SettingKeyAuthSourceDefaultLinuxDoConcurrency,
		subscriptions:    SettingKeyAuthSourceDefaultLinuxDoSubscriptions,
		grantOnSignup:    SettingKeyAuthSourceDefaultLinuxDoGrantOnSignup,
		grantOnFirstBind: SettingKeyAuthSourceDefaultLinuxDoGrantOnFirstBind,
		platformQuotas:   SettingKeyAuthSourcePlatformQuotas("linuxdo"),
	}
	oidcAuthSourceDefaultKeys = authSourceDefaultKeySet{
		source:           "oidc",
		balance:          SettingKeyAuthSourceDefaultOIDCBalance,
		concurrency:      SettingKeyAuthSourceDefaultOIDCConcurrency,
		subscriptions:    SettingKeyAuthSourceDefaultOIDCSubscriptions,
		grantOnSignup:    SettingKeyAuthSourceDefaultOIDCGrantOnSignup,
		grantOnFirstBind: SettingKeyAuthSourceDefaultOIDCGrantOnFirstBind,
		platformQuotas:   SettingKeyAuthSourcePlatformQuotas("oidc"),
	}
	weChatAuthSourceDefaultKeys = authSourceDefaultKeySet{
		source:           "wechat",
		balance:          SettingKeyAuthSourceDefaultWeChatBalance,
		concurrency:      SettingKeyAuthSourceDefaultWeChatConcurrency,
		subscriptions:    SettingKeyAuthSourceDefaultWeChatSubscriptions,
		grantOnSignup:    SettingKeyAuthSourceDefaultWeChatGrantOnSignup,
		grantOnFirstBind: SettingKeyAuthSourceDefaultWeChatGrantOnFirstBind,
		platformQuotas:   SettingKeyAuthSourcePlatformQuotas("wechat"),
	}
	gitHubAuthSourceDefaultKeys = authSourceDefaultKeySet{
		source:           "github",
		balance:          SettingKeyAuthSourceDefaultGitHubBalance,
		concurrency:      SettingKeyAuthSourceDefaultGitHubConcurrency,
		subscriptions:    SettingKeyAuthSourceDefaultGitHubSubscriptions,
		grantOnSignup:    SettingKeyAuthSourceDefaultGitHubGrantOnSignup,
		grantOnFirstBind: SettingKeyAuthSourceDefaultGitHubGrantOnFirstBind,
		platformQuotas:   SettingKeyAuthSourcePlatformQuotas("github"),
	}
	googleAuthSourceDefaultKeys = authSourceDefaultKeySet{
		source:           "google",
		balance:          SettingKeyAuthSourceDefaultGoogleBalance,
		concurrency:      SettingKeyAuthSourceDefaultGoogleConcurrency,
		subscriptions:    SettingKeyAuthSourceDefaultGoogleSubscriptions,
		grantOnSignup:    SettingKeyAuthSourceDefaultGoogleGrantOnSignup,
		grantOnFirstBind: SettingKeyAuthSourceDefaultGoogleGrantOnFirstBind,
		platformQuotas:   SettingKeyAuthSourcePlatformQuotas("google"),
	}
	dingTalkAuthSourceDefaultKeys = authSourceDefaultKeySet{
		source:           "dingtalk",
		balance:          SettingKeyAuthSourceDefaultDingTalkBalance,
		concurrency:      SettingKeyAuthSourceDefaultDingTalkConcurrency,
		subscriptions:    SettingKeyAuthSourceDefaultDingTalkSubscriptions,
		grantOnSignup:    SettingKeyAuthSourceDefaultDingTalkGrantOnSignup,
		grantOnFirstBind: SettingKeyAuthSourceDefaultDingTalkGrantOnFirstBind,
		platformQuotas:   SettingKeyAuthSourcePlatformQuotas("dingtalk"),
	}
)

const (
	defaultAuthSourceBalance     = 0
	defaultAuthSourceConcurrency = 5
	defaultWeChatConnectMode     = "open"
	defaultWeChatConnectScopes   = "snsapi_login"
	defaultWeChatConnectFrontend = "/auth/wechat/callback"
	defaultGitHubOAuthAuthorize  = "https://github.com/login/oauth/authorize"
	defaultGitHubOAuthToken      = "https://github.com/login/oauth/access_token"
	defaultGitHubOAuthUserInfo   = "https://api.github.com/user"
	defaultGitHubOAuthEmails     = "https://api.github.com/user/emails"
	defaultGitHubOAuthScopes     = "read:user user:email"
	defaultGitHubOAuthFrontend   = "/auth/oauth/callback"
	defaultGoogleOAuthAuthorize  = "https://accounts.google.com/o/oauth2/v2/auth"
	defaultGoogleOAuthToken      = "https://oauth2.googleapis.com/token"
	defaultGoogleOAuthUserInfo   = "https://openidconnect.googleapis.com/v1/userinfo"
	defaultGoogleOAuthScopes     = "openid email profile"
	defaultGoogleOAuthFrontend   = "/auth/oauth/callback"
	defaultLoginAgreementMode    = "modal"
	defaultLoginAgreementDate    = "2026-03-31"
)

// NewSettingService 创建系统设置服务实例
func NewSettingService(settingRepo SettingRepository, cfg *config.Config) *SettingService {
	return &SettingService{
		settingRepo: settingRepo,
		cfg:         cfg,
	}
}

// InvalidateBillingPreauthorizationRuntimeCache 使「预扣费系统运行时开关」的
// 进程内缓存立即失效。设置更新路径调用它，管理员改完当期生效而不是等 TTL。
func (s *SettingService) InvalidateBillingPreauthorizationRuntimeCache() {
	if s == nil {
		return
	}
	s.billingPreauthRuntimeCache.Store((*cachedBillingPreauthorizationRuntime)(nil))
}

// SetDefaultSubscriptionGroupReader injects an optional group reader for default subscription validation.
func (s *SettingService) SetDefaultSubscriptionGroupReader(reader DefaultSubscriptionGroupReader) {
	s.defaultSubGroupReader = reader
}

// SetProxyRepository injects a proxy repo for resolving websearch provider proxy URLs.
func (s *SettingService) SetProxyRepository(repo ProxyRepository) {
	s.proxyRepo = repo
}

// SetSubsiteSecurityReader injects the subsite security reader for per-subsite
// captcha/OAuth isolation in public settings and verification gates.
func (s *SettingService) SetSubsiteSecurityReader(reader SubsiteSecurityReader) {
	if s == nil {
		return
	}
	s.subsiteSecurityReader = reader
}

func (s *SettingService) LoadForwardedClientIPSettings(ctx context.Context) error {
	if s == nil || s.cfg == nil || s.settingRepo == nil {
		return nil
	}

	values, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyAPIKeyACLTrustForwardedIP,
		SettingKeyForwardedClientIPHeaders,
		settingKeyForwardedClientIPModeV2,
	})
	if err != nil {
		s.cfg.SetForwardedClientIPSettings(false, nil)
		return fmt.Errorf("get forwarded client ip settings: %w", err)
	}

	enabled := s.cfg.Security.TrustForwardedIPForAPIKeyACL
	headers := s.cfg.ForwardedClientIPSettings().Headers
	storedValue, hasStoredValue := values[SettingKeyAPIKeyACLTrustForwardedIP]
	if hasStoredValue {
		enabled = storedValue == "true"
	}

	var headersErr error
	if storedHeaders, ok := values[SettingKeyForwardedClientIPHeaders]; ok {
		headers, headersErr = parseForwardedClientIPHeadersSetting(storedHeaders)
		if headersErr != nil {
			enabled = false
			headers = []string{}
			headersErr = fmt.Errorf("load forwarded client ip headers: %w", headersErr)
		}
	}

	updates := make(map[string]string)
	if _, hasStoredHeaders := values[SettingKeyForwardedClientIPHeaders]; !hasStoredHeaders {
		headersJSON, marshalErr := json.Marshal(headers)
		if marshalErr != nil {
			headers = []string{}
			headersErr = errors.Join(headersErr, fmt.Errorf("marshal forwarded client ip headers: %w", marshalErr))
			headersJSON = []byte("[]")
		}
		updates[SettingKeyForwardedClientIPHeaders] = string(headersJSON)
	}
	if values[settingKeyForwardedClientIPModeV2] != "true" {
		updates[settingKeyForwardedClientIPModeV2] = "true"
		// Before this migration, new installations persisted false by default.
		// Restore compatibility only when no trusted-proxy policy was configured.
		if headersErr == nil && hasStoredValue && !enabled && !s.cfg.Server.TrustedProxiesConfigured {
			enabled = true
			updates[SettingKeyAPIKeyACLTrustForwardedIP] = "true"
		}
	}
	if len(updates) > 0 {
		if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
			s.cfg.SetForwardedClientIPSettings(enabled, headers)
			return errors.Join(headersErr, fmt.Errorf("migrate forwarded client ip setting: %w", err))
		}
	}

	s.cfg.SetForwardedClientIPSettings(enabled, headers)
	return headersErr
}

// GetAllSettings 获取所有系统设置
func (s *SettingService) GetAllSettings(ctx context.Context) (*SystemSettings, error) {
	settings, err := s.settingRepo.GetAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("get all settings: %w", err)
	}
	relays := email.ParseSMTPRelaysForAdmin(settings[SettingKeySMTPRelays])

	return s.parseSettingsWithRelays(settings, relays), nil
}

// SetOnUpdateCallback sets a callback function to be called when settings are updated
// This is used for cache invalidation (e.g., HTML cache in frontend server)
func (s *SettingService) SetOnUpdateCallback(callback func()) {
	s.onUpdate = callback
}

// GetRawSetting reads one settings value by key. Used by feature packages
// (e.g. cryptopay) that own their own config namespaces.
func (s *SettingService) GetRawSetting(ctx context.Context, key string) (string, error) {
	if s == nil || s.settingRepo == nil {
		return "", nil
	}
	return s.settingRepo.GetValue(ctx, key)
}

// SetRawSetting writes one settings value by key and refreshes caches.
func (s *SettingService) SetRawSetting(ctx context.Context, key, value string) error {
	if s == nil || s.settingRepo == nil {
		return fmt.Errorf("setting service unavailable")
	}
	if err := s.settingRepo.Set(ctx, key, value); err != nil {
		return err
	}
	s.notifySettingsChanged()
	s.broadcastSettingsChanged(ctx)
	return nil
}

// SetRawSettings atomically persists multiple settings keys in one repository
// call and notifies local/distributed caches once after commit.
func (s *SettingService) SetRawSettings(ctx context.Context, updates map[string]string) error {
	if s == nil || s.settingRepo == nil {
		return fmt.Errorf("setting service unavailable")
	}
	if len(updates) == 0 {
		return nil
	}
	if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
		return err
	}
	s.notifySettingsChanged()
	s.broadcastSettingsChanged(ctx)
	return nil
}

// SubscribeChannelMonitorRuntime registers a listener that is invoked after
// settings are successfully persisted (and process caches refreshed).
// Used by ChannelMonitorRunner / ChannelMonitorV2Aggregator for immediate
// mode flips without waiting for poll intervals.
func (s *SettingService) SubscribeChannelMonitorRuntime(listener func()) (unsubscribe func()) {
	if s == nil || listener == nil {
		return func() {}
	}
	s.channelMonitorRuntimeListenersMu.Lock()
	s.channelMonitorRuntimeListeners = append(s.channelMonitorRuntimeListeners, listener)
	idx := len(s.channelMonitorRuntimeListeners) - 1
	s.channelMonitorRuntimeListenersMu.Unlock()
	return func() {
		s.channelMonitorRuntimeListenersMu.Lock()
		defer s.channelMonitorRuntimeListenersMu.Unlock()
		if idx < 0 || idx >= len(s.channelMonitorRuntimeListeners) {
			return
		}
		s.channelMonitorRuntimeListeners[idx] = nil
	}
}

func (s *SettingService) notifyChannelMonitorRuntimeListeners() {
	if s == nil {
		return
	}
	s.channelMonitorRuntimeListenersMu.Lock()
	listeners := make([]func(), 0, len(s.channelMonitorRuntimeListeners))
	for _, l := range s.channelMonitorRuntimeListeners {
		if l != nil {
			listeners = append(listeners, l)
		}
	}
	s.channelMonitorRuntimeListenersMu.Unlock()
	for _, l := range listeners {
		func(fn func()) {
			defer func() {
				if recovered := recover(); recovered != nil {
					_ = recovered // keep settings path healthy
				}
			}()
			fn()
		}(l)
	}
}

// SubscribeSettingsChange registers a listener invoked whenever settings change
// locally or via cross-instance Redis pub/sub invalidation (used e.g. by EmailService).
func (s *SettingService) SubscribeSettingsChange(listener func()) {
	if s == nil || listener == nil {
		return
	}
	s.settingsChangeListenersMu.Lock()
	s.settingsChangeListeners = append(s.settingsChangeListeners, listener)
	s.settingsChangeListenersMu.Unlock()
}

func (s *SettingService) notifySettingsChangeListeners() {
	if s == nil {
		return
	}
	s.settingsChangeListenersMu.Lock()
	listeners := append([]func(){}, s.settingsChangeListeners...)
	s.settingsChangeListenersMu.Unlock()
	for _, l := range listeners {
		if l == nil {
			continue
		}
		func(fn func()) {
			defer func() {
				if recovered := recover(); recovered != nil {
					_ = recovered
				}
			}()
			fn()
		}(l)
	}
}

// SetVersion sets the application version for injection into public settings
func (s *SettingService) SetVersion(version string) {
	s.version = version
}

// getStringOrDefault 获取字符串值或默认值
func (s *SettingService) getStringOrDefault(settings map[string]string, key, defaultValue string) string {
	if value, ok := settings[key]; ok && value != "" {
		return value
	}
	return defaultValue
}
