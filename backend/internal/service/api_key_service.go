package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/util/textsanitize"
	"github.com/dgraph-io/ristretto"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

// maxAPIKeyNameRunes 与 api_keys.name VARCHAR(100) 对齐；超长直接截断而不是让
// PostgreSQL 抛 22001（500）。
const maxAPIKeyNameRunes = 100

// normalizeAPIKeyName 把密钥名称清洗成纯文本；用户只提交了标记时给一个可读的
// 兜底名，避免管理面出现空白行。api_keys.name 会进列表、通知和邮件。
func normalizeAPIKeyName(raw string) string {
	name := textsanitize.PlainTextMax(raw, maxAPIKeyNameRunes)
	if name == "" && strings.TrimSpace(raw) != "" {
		return "API Key"
	}
	return name
}

var (
	ErrAPIKeyNotFound  = infraerrors.NotFound("API_KEY_NOT_FOUND", "api key not found")
	ErrGroupNotAllowed = infraerrors.Forbidden("GROUP_NOT_ALLOWED", "user is not allowed to bind this group")
	// ErrAPIKeyGroupRequired 用于「实例里已经有可分配分组，却要建一把无分组 key」。
	// 无分组 key 在网关侧没有路由，等于废 key，因此在创建入口直接拒绝。
	ErrAPIKeyGroupRequired = infraerrors.BadRequest("API_KEY_GROUP_REQUIRED", "an API key must bind an available group")
	// ErrAPIKeyExists is internal only: it may describe a unique-constraint race
	// or an existing key owned by another user. It must never reach API clients,
	// otherwise key creation becomes an API key existence oracle.
	ErrAPIKeyExists = infraerrors.Conflict("API_KEY_EXISTS", "api key already exists")
	// ErrAPIKeyUnavailable is the single client-facing rejection for custom keys.
	// It intentionally does not distinguish a malformed key from a collision with
	// an existing key, so callers cannot probe which keys exist.
	ErrAPIKeyUnavailable    = infraerrors.BadRequest("API_KEY_UNAVAILABLE", "unable to use this key, please choose another")
	ErrAPIKeyTooShort       = infraerrors.BadRequest("API_KEY_TOO_SHORT", "api key must be at least 16 characters")
	ErrAPIKeyTooLong        = infraerrors.BadRequest("API_KEY_TOO_LONG", fmt.Sprintf("api key must be at most %d characters", MaxAPIKeyCredentialBytes))
	ErrAPIKeyTooPredictable = infraerrors.BadRequest("API_KEY_TOO_PREDICTABLE", "API Key 太容易猜到，请留空让系统随机生成，或使用密码管理器随机生成")
	ErrAPIKeyInvalidChars   = infraerrors.BadRequest("API_KEY_INVALID_CHARS", "api key can only contain letters, numbers, underscores, and hyphens")
	ErrAPIKeyRateLimited    = infraerrors.TooManyRequests("API_KEY_RATE_LIMITED", "too many failed attempts, please try again later")
	ErrAPIKeyCreateLimited  = infraerrors.TooManyRequests("API_KEY_CREATE_RATE_LIMITED", "too many api keys created recently, please try again later")
	ErrAPIKeyCountExceeded  = infraerrors.Forbidden("API_KEY_COUNT_EXCEEDED", "api key count limit reached, please delete unused keys first")
	ErrAPIKeyAuthOverloaded = infraerrors.ServiceUnavailable("API_KEY_AUTH_OVERLOADED", "api key authentication is temporarily overloaded")
	ErrInvalidIPPattern     = infraerrors.BadRequest("INVALID_IP_PATTERN", "invalid IP or CIDR pattern")
	// ErrAPIKeyExpired        = infraerrors.Forbidden("API_KEY_EXPIRED", "api key has expired")
	ErrAPIKeyExpired         = infraerrors.Forbidden("API_KEY_EXPIRED", "api key 已过期")
	ErrAPIKeyDisabledByAdmin = infraerrors.Forbidden("API_KEY_DISABLED_BY_ADMIN", "API key was disabled by administrator and cannot be reactivated or regenerated")
	// ErrAPIKeyQuotaExhausted = infraerrors.TooManyRequests("API_KEY_QUOTA_EXHAUSTED", "api key quota exhausted")
	ErrAPIKeyQuotaExhausted = infraerrors.TooManyRequests("API_KEY_QUOTA_EXHAUSTED", "api key 额度已用完")

	// Rate limit errors
	ErrAPIKeyRateLimit5hExceeded = infraerrors.TooManyRequests("API_KEY_RATE_5H_EXCEEDED", "api key 5小时限额已用完")
	ErrAPIKeyRateLimit1dExceeded = infraerrors.TooManyRequests("API_KEY_RATE_1D_EXCEEDED", "api key 日限额已用完")
	ErrAPIKeyRateLimit7dExceeded = infraerrors.TooManyRequests("API_KEY_RATE_7D_EXCEEDED", "api key 7天限额已用完")
)

const (
	MaxAPIKeyCredentialBytes     = 128
	defaultAuthLookupConcurrency = 64
	defaultNegativeAuthCacheSize = 16384
	apiKeyMaxErrorsPerHour       = 20
	apiKeyCreateCountWindow      = time.Hour
	apiKeyLastUsedMinTouch       = 30 * time.Second
	apiKeySortCurrentConcurrency = "current_concurrency"
	// DB 写失败后的短退避，避免请求路径持续同步重试造成写风暴与高延迟。
	apiKeyLastUsedFailBackoff = 5 * time.Second
)

const apiKeyAuthSharedLookupTimeout = 5 * time.Second

// APIKeyUpdateFields 声明 APIKeyRepository.Update 允许写回的列。
//
// 与 UserUpdateFields 同理：api_keys 的用量列由计费热路径原子递增
// （IncrementQuotaUsed / IncrementRateLimitUsage 的 quota_used、usage_5h/1d/7d），
// 若编辑 Key 时无条件整行回写，并发累计的配额与限流计数就会被旧快照覆盖。
// 因此调用方必须显式声明要改的列。
type APIKeyUpdateFields struct {
	ConcurrencyLimit bool
	Name             bool
	Status           bool
	// Key 仅供"轮换密钥"路径声明：重新生成 key 值后写回 key 列。
	Key       bool
	Quota     bool
	GroupID   bool
	TeamID    bool
	ExpiresAt bool
	// QuotaUsed 仅供"重置配额用量"路径声明；常规计费走 IncrementQuotaUsed。
	QuotaUsed bool
	// RateLimits 覆盖 rate_limit_5h / _1d / _7d 三个阈值。
	RateLimits bool
	// RateLimitUsage 覆盖 usage_5h/_1d/_7d 与三个窗口起点，
	// 仅供"重置限流用量"路径声明；常规计费走 IncrementRateLimitUsage。
	RateLimitUsage bool
	// IPRules 覆盖 ip_whitelist 与 ip_blacklist。
	IPRules bool
	// AutoBlockDatacenterIPs 覆盖 auto_block_datacenter_ips 一列。
	AutoBlockDatacenterIPs bool
	// AnthropicCacheTTLMode 覆盖 anthropic_cache_ttl_mode 一列。
	AnthropicCacheTTLMode        bool
	DeepSeekToolInjectionEnabled bool
	// DisableMetadata 覆盖 disabled_by_scope / disabled_by_subsite_id / disable_reason / disabled_at 四列。
	DisableMetadata bool
}

// IsEmpty 报告该次 Update 是否不写任何列。
func (f APIKeyUpdateFields) IsEmpty() bool {
	return f == APIKeyUpdateFields{}
}

type APIKeyRepository interface {
	Create(ctx context.Context, key *APIKey) error
	GetByID(ctx context.Context, id int64) (*APIKey, error)
	// GetKeyHashAndOwnerID 仅获取 API Key 的凭据标识与所有者 ID，用于删除等轻量场景。
	// 凭据标识优先返回 key_hash（新版行为）；尚未回填哈希的历史行回退返回明文，
	// 保证删除时认证缓存仍能即时失效。
	GetKeyHashAndOwnerID(ctx context.Context, id int64) (string, int64, error)
	GetByKey(ctx context.Context, key string) (*APIKey, error)
	// GetByKeyForAuth 认证专用查询，返回最小字段集
	GetByKeyForAuth(ctx context.Context, key string) (*APIKey, error)
	// Update 只写 fields 中显式声明的列，其余列保持库中当前值。
	Update(ctx context.Context, key *APIKey, fields APIKeyUpdateFields) error
	Delete(ctx context.Context, id int64) error
	// DeleteWithAudit keeps the legacy interface name for rolling-upgrade compatibility.
	// Implementations must tombstone the key and soft-delete it atomically without
	// retaining the deleted credential material.
	DeleteWithAudit(ctx context.Context, id int64) error

	ListByUserID(ctx context.Context, userID int64, params pagination.PaginationParams, filters APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error)
	VerifyOwnership(ctx context.Context, userID int64, apiKeyIDs []int64) ([]int64, error)
	CountByUserID(ctx context.Context, userID int64) (int64, error)
	ExistsByKey(ctx context.Context, key string) (bool, error)
	ListByGroupID(ctx context.Context, groupID int64, params pagination.PaginationParams) ([]APIKey, *pagination.PaginationResult, error)
	SearchAPIKeys(ctx context.Context, userID int64, keyword string, limit int) ([]APIKey, error)
	ClearGroupIDByGroupID(ctx context.Context, groupID int64) (int64, error)
	// UpdateGroupIDByUserAndGroup 将用户下绑定 oldGroupID 的所有 Key 迁移到 newGroupID
	UpdateGroupIDByUserAndGroup(ctx context.Context, userID, oldGroupID, newGroupID int64) (int64, error)
	CountByGroupID(ctx context.Context, groupID int64) (int64, error)
	// ListKeyHashesByUserID / ListKeyHashesByGroupID 返回 key_hash（不是明文）。
	// 认证缓存键 = sha256(明文) = key_hash，批量失效缓存只需要哈希。
	ListKeyHashesByUserID(ctx context.Context, userID int64) ([]string, error)
	ListKeyHashesByGroupID(ctx context.Context, groupID int64) ([]string, error)

	// Quota methods
	IncrementQuotaUsed(ctx context.Context, id int64, amount float64) (float64, error)
	UpdateLastUsed(ctx context.Context, id int64, usedAt time.Time) error

	// Rate limit methods
	IncrementRateLimitUsage(ctx context.Context, id int64, cost float64) error
	ResetRateLimitWindows(ctx context.Context, id int64) error
	GetRateLimitData(ctx context.Context, id int64) (*APIKeyRateLimitData, error)
}

type apiKeyAllByUserIDLister interface {
	ListAllByUserID(ctx context.Context, userID int64, filters APIKeyListFilters) ([]APIKey, error)
}

type apiKeyAllByUserIDIncludingTeamsLister interface {
	ListAllByUserIDIncludingTeams(ctx context.Context, userID int64, filters APIKeyListFilters) ([]APIKey, error)
}

type apiKeyGroupRouteStore interface {
	ReplaceGroupRoutes(ctx context.Context, apiKeyID int64, groupIDs []int64) error
	ListGroupRoutes(ctx context.Context, apiKeyIDs []int64) (map[int64][]int64, error)
}

// APIKeyRateLimitData holds rate limit usage and window state for an API key.
type APIKeyRateLimitData struct {
	QuotaUsed     float64
	Usage5h       float64
	Usage1d       float64
	Usage7d       float64
	Window5hStart *time.Time
	Window1dStart *time.Time
	Window7dStart *time.Time
}

// EffectiveUsage5h returns the 5h window usage, or 0 if the window has expired.
func (d *APIKeyRateLimitData) EffectiveUsage5h() float64 {
	if IsWindowExpired(d.Window5hStart, RateLimitWindow5h) {
		return 0
	}
	return d.Usage5h
}

// EffectiveUsage1d returns the 1d window usage, or 0 if the window has expired.
func (d *APIKeyRateLimitData) EffectiveUsage1d() float64 {
	if IsWindowExpired(d.Window1dStart, RateLimitWindow1d) {
		return 0
	}
	return d.Usage1d
}

// EffectiveUsage7d returns the 7d window usage, or 0 if the window has expired.
func (d *APIKeyRateLimitData) EffectiveUsage7d() float64 {
	if IsWindowExpired(d.Window7dStart, RateLimitWindow7d) {
		return 0
	}
	return d.Usage7d
}

// APIKeyQuotaUsageState captures the latest quota fields after an atomic quota update.
// It is intentionally small so repositories can return it from a single SQL statement.
type APIKeyQuotaUsageState struct {
	QuotaUsed float64
	Quota     float64
	// KeyHash 是 sha256 摘要（不是明文）：配额打满后要用它即时失效认证缓存。
	KeyHash string
	Status  string
}

// APIKeyCache defines cache operations for API key service
type APIKeyCache interface {
	GetCreateAttemptCount(ctx context.Context, userID int64) (int, error)
	IncrementCreateAttemptCount(ctx context.Context, userID int64) error
	IncrementCreateCount(ctx context.Context, userID int64, window time.Duration) (int64, error)

	IncrementDailyUsage(ctx context.Context, apiKey string) error
	SetDailyUsageExpiry(ctx context.Context, apiKey string, ttl time.Duration) error

	GetAuthCache(ctx context.Context, key string) (*APIKeyAuthCacheEntry, error)
	SetAuthCache(ctx context.Context, key string, entry *APIKeyAuthCacheEntry, ttl time.Duration) error
	DeleteAuthCache(ctx context.Context, key string) error

	// Pub/Sub for L1 cache invalidation across instances
	PublishAuthCacheInvalidation(ctx context.Context, cacheKey string) error
	SubscribeAuthCacheInvalidation(ctx context.Context, handler func(cacheKey string)) error
}

type authCacheSubscriptionReadyKey struct{}

func withAuthCacheSubscriptionReady(ctx context.Context, ready func()) context.Context {
	return context.WithValue(ctx, authCacheSubscriptionReadyKey{}, ready)
}

// NotifyAuthCacheSubscriptionReady lets cache implementations report that the
// server acknowledged the subscription without widening the public cache API.
func NotifyAuthCacheSubscriptionReady(ctx context.Context) {
	if ready, ok := ctx.Value(authCacheSubscriptionReadyKey{}).(func()); ok && ready != nil {
		ready()
	}
}

// APIKeyAuthCacheInvalidator 提供认证缓存失效能力。
//
// 凭据改为只落哈希之后，「手上只有库里读出来的一行 APIKey、没有明文」的调用方
// 必须用 InvalidateAuthCacheForAPIKey：它按 KeyHash（必要时再按明文）失效，
// 不再假设调用方手里有明文。
type APIKeyAuthCacheInvalidator interface {
	InvalidateAuthCacheByKey(ctx context.Context, key string)
	// InvalidateAuthCacheByHash 按落库的 key_hash 失效缓存（批量/无明文场景）。
	InvalidateAuthCacheByHash(ctx context.Context, keyHash string)
	InvalidateAuthCacheForAPIKey(ctx context.Context, apiKey *APIKey)
	InvalidateAuthCacheByUserID(ctx context.Context, userID int64)
	InvalidateAuthCacheByGroupID(ctx context.Context, groupID int64)
}

// CreateAPIKeyRequest 创建API Key请求
type CreateAPIKeyRequest struct {
	ConcurrencyLimit int      `json:"concurrency_limit"`
	Name             string   `json:"name"`
	GroupID          *int64   `json:"group_id"`
	GroupIDs         []int64  `json:"group_ids"`
	CustomKey        *string  `json:"custom_key"`   // 可选的自定义key
	IPWhitelist      []string `json:"ip_whitelist"` // IP 白名单
	IPBlacklist      []string `json:"ip_blacklist"` // IP 黑名单

	// Quota fields
	Quota         float64 `json:"quota"`           // Quota limit in USD (0 = unlimited)
	ExpiresInDays *int    `json:"expires_in_days"` // Days until expiry (nil = never expires)

	// Rate limit fields (0 = unlimited)
	RateLimit5h float64 `json:"rate_limit_5h"`
	RateLimit1d float64 `json:"rate_limit_1d"`
	RateLimit7d float64 `json:"rate_limit_7d"`

	// AnthropicCacheTTLMode 本密钥对 Anthropic cache_control TTL 的覆盖：
	// inherit（跟随管理员全局设置）/ off / 1h / 5m。空值按 inherit 处理。
	AnthropicCacheTTLMode string `json:"anthropic_cache_ttl_mode"`
	// nil means enabled, preserving existing clients that omit this option.
	DeepSeekToolInjectionEnabled *bool `json:"deepseek_tool_injection_enabled"`
	// AutoBlockDatacenterIPs 打开后由后台定时任务把机房/代理 IP 追加进黑名单。
	AutoBlockDatacenterIPs bool `json:"auto_block_datacenter_ips"`
}

// UpdateAPIKeyRequest 更新API Key请求
type UpdateAPIKeyRequest struct {
	ConcurrencyLimit *int      `json:"concurrency_limit"`
	Name             *string   `json:"name"`
	GroupID          *int64    `json:"group_id"`
	GroupIDs         *[]int64  `json:"group_ids"`
	Status           *string   `json:"status"`
	IPWhitelist      *[]string `json:"ip_whitelist"` // IP 白名单（nil 不修改，空数组清空）
	IPBlacklist      *[]string `json:"ip_blacklist"` // IP 黑名单（nil 不修改，空数组清空）

	// Quota fields
	Quota           *float64   `json:"quota"`       // Quota limit in USD (nil = no change, 0 = unlimited)
	ExpiresAt       *time.Time `json:"expires_at"`  // Expiration time (nil = no change)
	ClearExpiration bool       `json:"-"`           // Clear expiration (internal use)
	ResetQuota      *bool      `json:"reset_quota"` // Reset quota_used to 0

	// Rate limit fields (nil = no change, 0 = unlimited)
	RateLimit5h         *float64 `json:"rate_limit_5h"`
	RateLimit1d         *float64 `json:"rate_limit_1d"`
	RateLimit7d         *float64 `json:"rate_limit_7d"`
	ResetRateLimitUsage *bool    `json:"reset_rate_limit_usage"` // Reset all usage counters to 0

	// AnthropicCacheTTLMode 本密钥的 Anthropic cache_control TTL 覆盖
	// （nil = 不修改；合法值 inherit/off/1h/5m）。
	AnthropicCacheTTLMode *string `json:"anthropic_cache_ttl_mode"`
	// nil means no change; false explicitly disables automatic tool injection.
	DeepSeekToolInjectionEnabled *bool `json:"deepseek_tool_injection_enabled"`
	// AutoBlockDatacenterIPs 开关（nil = 不修改）。
	AutoBlockDatacenterIPs *bool `json:"auto_block_datacenter_ips"`
	// RegenerateKey 为 true 时重新生成 key 值（轮换：旧 key 立刻失效），
	// 并把因风控停用的 key 恢复为 active。用于用户端"重置/轮换"按钮。
	RegenerateKey bool `json:"regenerate_key"`
}

// MaxAPIKeyExpiresInDays bounds expires_in_days (100 years) so time.Now().AddDate
// cannot overflow PostgreSQL timestamptz (max year 294276) and cause 500 errors.
const MaxAPIKeyExpiresInDays = 36500

func validateAPIKeyLimit(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return infraerrors.BadRequest("API_KEY_LIMIT_INVALID", "API key limits must be finite and non-negative")
	}
	return nil
}

func validateCreateAPIKeyRequest(req CreateAPIKeyRequest) error {
	if req.ConcurrencyLimit < 0 {
		return infraerrors.BadRequest("API_KEY_CONCURRENCY_INVALID", "API key concurrency limit must be non-negative")
	}
	for _, v := range []float64{req.Quota, req.RateLimit5h, req.RateLimit1d, req.RateLimit7d} {
		if err := validateAPIKeyLimit(v); err != nil {
			return err
		}
	}
	if req.ExpiresInDays != nil && (*req.ExpiresInDays <= 0 || *req.ExpiresInDays > MaxAPIKeyExpiresInDays) {
		return infraerrors.BadRequest("API_KEY_EXPIRY_INVALID", "expires_in_days must be between 1 and 36500")
	}
	return nil
}

func validateUpdateAPIKeyRequest(req UpdateAPIKeyRequest) error {
	if req.ConcurrencyLimit != nil && *req.ConcurrencyLimit < 0 {
		return infraerrors.BadRequest("API_KEY_CONCURRENCY_INVALID", "API key concurrency limit must be non-negative")
	}
	for _, v := range []*float64{req.Quota, req.RateLimit5h, req.RateLimit1d, req.RateLimit7d} {
		if v != nil {
			if err := validateAPIKeyLimit(*v); err != nil {
				return err
			}
		}
	}
	return nil
}

// APIKeyService API Key服务
// RateLimitCacheInvalidator invalidates rate limit cache entries on manual reset.
type RateLimitCacheInvalidator interface {
	InvalidateAPIKeyRateLimit(ctx context.Context, keyID int64) error
}

type APIKeyService struct {
	apiKeyRepo                APIKeyRepository
	userRepo                  UserRepository
	groupRepo                 GroupRepository
	userSubRepo               UserSubscriptionRepository
	userGroupRateRepo         UserGroupRateRepository
	cache                     APIKeyCache
	rateLimitCacheInvalid     RateLimitCacheInvalidator // optional: invalidate Redis rate limit cache
	billingCacheService       *BillingCacheService      // optional: captured from wire rateLimitCacheInvalid
	concurrencyService        *ConcurrencyService
	subsiteService            *SubsiteService
	teamRepo                  TeamRepository
	settingService            *SettingService
	cfg                       *config.Config
	authCacheL1               *ristretto.Cache
	authNegativeCacheL1       *ristretto.Cache
	authCfg                   apiKeyAuthCacheConfig
	authGroup                 singleflight.Group
	authLookupSlots           chan struct{}
	authLookupTotal           atomic.Uint64
	authLookupRejected        atomic.Uint64
	authLookupInFlight        atomic.Int64
	invalidAuthAbuse          *invalidAuthAbuseLimiter
	authInvalidationStart     sync.Once
	authInvalidationStop      sync.Once
	authInvalidationCancel    context.CancelFunc
	authInvalidationWG        sync.WaitGroup
	authInvalidationConnected atomic.Bool
	authInvalidationFailures  atomic.Uint64
	teamAuthLocalGen          sync.Map // teamID(int64) -> *atomic.Int64
	teamAuthMinEpoch          sync.Map // teamID(int64) -> *atomic.Int64
	teamInvalidationSeq       atomic.Int64
	userAuthLocalGen          sync.Map // userID(int64) -> *atomic.Int64
	userAuthMinEpoch          sync.Map // userID(int64) -> *atomic.Int64
	userInvalidationSeq       atomic.Int64
	lastUsedTouchL1           sync.Map // keyID -> nextAllowedAt(time.Time)
	lastUsedTouchL1Ops        atomic.Uint64
	lastUsedTouchL1Mu         sync.Mutex
	lastUsedTouchSF           singleflight.Group
	// lastUsedScheduler is installed by the production wiring after the shared
	// DeferredService is constructed. Keeping it optional preserves the
	// synchronous behavior of lightweight embedders and unit-test stubs.
	lastUsedScheduler func(int64)
	// datacenterClassifier classifies candidate IPs for the datacenter-IP
	// blacklist. nil means ipquality.ClassifyDatacenterIPs; tests inject a
	// deterministic classifier instead of standing up the lookup endpoint.
	datacenterClassifier datacenterIPClassifier
	// Per-key anti-amplification guard for manual BlockDatacenterIPs requests.
	datacenterBlockMu       sync.Mutex
	datacenterBlockInFlight map[int64]struct{}
	datacenterBlockLastAt   map[int64]time.Time
	datacenterBlockCooldown time.Duration
	datacenterBlockNow      func() time.Time
}

type APIKeyAuthLookupMetrics struct {
	Total    uint64 `json:"total"`
	Rejected uint64 `json:"rejected"`
	InFlight int64  `json:"in_flight"`
	Capacity int    `json:"capacity"`
}

func (s *APIKeyService) AuthLookupMetrics() APIKeyAuthLookupMetrics {
	if s == nil {
		return APIKeyAuthLookupMetrics{}
	}
	return APIKeyAuthLookupMetrics{
		Total:    s.authLookupTotal.Load(),
		Rejected: s.authLookupRejected.Load(),
		InFlight: s.authLookupInFlight.Load(),
		Capacity: cap(s.authLookupSlots),
	}
}

// NewAPIKeyService 创建API Key服务实例
func NewAPIKeyService(
	apiKeyRepo APIKeyRepository,
	userRepo UserRepository,
	groupRepo GroupRepository,
	userSubRepo UserSubscriptionRepository,
	userGroupRateRepo UserGroupRateRepository,
	cache APIKeyCache,
	cfg *config.Config,
) *APIKeyService {
	svc := &APIKeyService{
		apiKeyRepo:        apiKeyRepo,
		userRepo:          userRepo,
		groupRepo:         groupRepo,
		userSubRepo:       userSubRepo,
		userGroupRateRepo: userGroupRateRepo,
		cache:             cache,
		cfg:               cfg,
	}
	svc.initAuthCache(cfg)
	lookupConcurrency := defaultAuthLookupConcurrency
	if cfg != nil && cfg.APIKeyAuth.LookupConcurrency > 0 {
		lookupConcurrency = cfg.APIKeyAuth.LookupConcurrency
	}
	svc.authLookupSlots = make(chan struct{}, lookupConcurrency)
	svc.invalidAuthAbuse = newInvalidAuthAbuseLimiter(cfg)
	return svc
}

// SetRateLimitCacheInvalidator sets the optional rate limit cache invalidator.
// Called after construction (e.g. in wire) to avoid circular dependencies.
func (s *APIKeyService) SetRateLimitCacheInvalidator(inv RateLimitCacheInvalidator) {
	s.rateLimitCacheInvalid = inv
	if bcs, ok := inv.(*BillingCacheService); ok {
		s.billingCacheService = bcs
	}
}

// BillingCacheService returns the wired BillingCacheService when available.
func (s *APIKeyService) BillingCacheService() *BillingCacheService {
	if s == nil {
		return nil
	}
	return s.billingCacheService
}

// HasAuthLookup reports whether this APIKeyService instance is backed by a
// repository or auth cache (as opposed to a bare zero-value test stub).
func (s *APIKeyService) HasAuthLookup() bool {
	return s != nil && (s.apiKeyRepo != nil || s.cache != nil)
}

func (s *APIKeyService) SetConcurrencyService(concurrencyService *ConcurrencyService) {
	s.concurrencyService = concurrencyService
}

func (s *APIKeyService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
}

// SetTeamDependencies attaches optional team repository and setting service
// used by team API key management and /v1/sub2api/account team queries.
func (s *APIKeyService) SetTeamDependencies(teamRepo TeamRepository, settingService *SettingService) {
	if s == nil {
		return
	}
	s.teamRepo = teamRepo
	s.settingService = settingService
}

// SubsiteService returns the wired SubsiteService when available.
func (s *APIKeyService) SubsiteService() *SubsiteService {
	if s == nil {
		return nil
	}
	return s.subsiteService
}

// IsGroupAllowedForSubsiteAPIKey enforces runtime subsite group authorization
// on gateway paths using cached subsite snapshots (zero extra PG round trips when warm).
// IsGroupAllowedForSubsiteAPIKey checks subsite visibility & authorization for an API key's group.
// Self-operated groups (group.SubsiteID != nil) use the shared IsSelfOperatedGroupHostAllowed gate
// (strict active host match on subsite domains; matching active subsite user on main host).
func (s *APIKeyService) IsGroupAllowedForSubsiteAPIKey(ctx context.Context, apiKey *APIKey, group *Group) bool {
	if group != nil && group.SubsiteID != nil && *group.SubsiteID > 0 {
		if apiKey == nil || apiKey.User == nil {
			return false
		}
		checkUser := apiKey.User
		if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
			if apiKey.Team == nil || apiKey.Team.SubsiteID == nil || *apiKey.Team.SubsiteID != *group.SubsiteID {
				return false
			}
			cloned := *apiKey.User
			cloned.SubsiteID = cloneInt64Pointer(apiKey.Team.SubsiteID)
			checkUser = &cloned
		}
		var subsiteSvc *SubsiteService
		if s != nil {
			subsiteSvc = s.subsiteService
		}
		return subsiteSvc.IsSelfOperatedGroupHostAllowed(ctx, checkUser.SubsiteID, *group.SubsiteID)
	}
	if group != nil && group.SubsiteOnly {
		effectiveSubsiteID := apiKey.EffectiveSubsiteID()
		if effectiveSubsiteID == nil || *effectiveSubsiteID <= 0 {
			return false
		}
	}
	if s == nil || s.subsiteService == nil || apiKey == nil || apiKey.User == nil || group == nil {
		return true
	}
	if group.IsSubscriptionType() {
		return true
	}
	checkUser := apiKey.User
	if apiKey.TeamID != nil && *apiKey.TeamID > 0 && apiKey.Team != nil {
		cloned := *apiKey.User
		cloned.SubsiteID = cloneInt64Pointer(apiKey.Team.SubsiteID)
		checkUser = &cloned
	}
	return s.subsiteService.IsGroupAllowedForSubsiteUser(ctx, checkUser, group)
}

// ApplySubsiteRuntimeGroupConstraints applies subsite-level image generation
// restrictions onto a cloned copy of apiKey.Group so all downstream runtime
// gates enforce subsite allow_image_generation=false fail-closed.
func (s *APIKeyService) ApplySubsiteRuntimeGroupConstraints(ctx context.Context, apiKey *APIKey) {
	if s == nil {
		return
	}
	applySubsiteRuntimeGroupConstraints(ctx, s.subsiteService, apiKey)
}

// ResolveSelfOperatedSnapshot captures the request-start self-operated snapshot
// for apiKey, honoring L2 per-user subsite_user_group_rates overrides.
func (s *APIKeyService) ResolveSelfOperatedSnapshot(ctx context.Context, apiKey *APIKey) *SubsiteSelfOperatedSnapshot {
	var subsiteSvc *SubsiteService
	if s != nil {
		subsiteSvc = s.subsiteService
	}
	var group *Group
	if apiKey != nil {
		group = apiKey.Group
	}
	return ResolveSubsiteSelfOperatedSnapshotForAPIKey(ctx, subsiteSvc, apiKey, group)
}

// OverlaySubsiteGroupForAPIKey overlays subsite DisplayName, Description, and
// L1 retail RateMultiplier on a cloned Group copy attached to a user-facing APIKey.
func (s *APIKeyService) OverlaySubsiteGroupForAPIKey(ctx context.Context, key *APIKey) {
	if s == nil || key == nil {
		return
	}
	s.overlaySubsiteGroupForUser(ctx, key.User, key)
}

// projectGroupStatusForSubsiteID projects a subsite_only group as StatusInactive
// when rendering an API key for a main-site caller (userSubsiteID == nil or <= 0),
// matching the exact appearance of a delisted/inactive group without mutating shared pointers.
func projectGroupStatusForSubsiteID(userSubsiteID *int64, key *APIKey) {
	if key == nil || key.Group == nil {
		return
	}
	effective := key.Group.EffectiveStatusForSubsiteID(userSubsiteID)
	if effective == key.Group.Status {
		return
	}
	cloned := *key.Group
	cloned.Status = effective
	key.Group = &cloned
}

func (s *APIKeyService) overlaySubsiteGroupForUser(ctx context.Context, user *User, key *APIKey) {
	if key == nil || key.Group == nil {
		return
	}
	if user == nil && key.User != nil {
		user = key.User
	}
	var userID int64
	var subsiteID *int64
	if user != nil {
		userID = user.ID
		subsiteID = user.SubsiteID
		if subsiteID == nil && (user.Email != "" || user.Role != "") {
			projectGroupStatusForSubsiteID(nil, key)
			return
		}
	} else {
		userID = key.UserID
	}
	if s == nil || s.subsiteService == nil {
		projectGroupStatusForSubsiteID(subsiteID, key)
		return
	}
	if userID <= 0 {
		projectGroupStatusForSubsiteID(subsiteID, key)
		return
	}
	if subsiteID == nil {
		resolved, err := s.subsiteService.GetUserSubsiteIDCached(ctx, userID)
		if err != nil || resolved == nil || *resolved <= 0 {
			projectGroupStatusForSubsiteID(nil, key)
			return
		}
		subsiteID = resolved
	}
	proj := s.subsiteService.ProjectSubsiteGroupForUser(ctx, userID, subsiteID, key.Group.ID, key.Group.Name, key.Group.Description, key.Group.RateMultiplier)
	if !proj.Applied && proj.AllowImageGeneration == nil {
		return
	}
	cloned := *key.Group
	if proj.Applied {
		if cloned.OriginalName == "" && proj.DisplayName != cloned.Name {
			cloned.OriginalName = cloned.Name
		}
		cloned.Name = proj.DisplayName
		cloned.Description = proj.Description
		cloned.RateMultiplier = proj.L1Rate
		if proj.CCSPreferredModel != "" {
			cloned.CCSPreferredModel = proj.CCSPreferredModel
		}
	}
	if proj.AllowImageGeneration != nil && !*proj.AllowImageGeneration {
		cloned.AllowImageGeneration = false
		cloned.AllowBatchImageGeneration = false
	}
	if proj.HasCustomImageRate {
		cloned.ImageRateIndependent = true
		cloned.ImageRateMultiplier = proj.EffectiveImageRate
	}
	key.Group = &cloned
}

func (s *APIKeyService) overlaySubsiteGroupsForUser(ctx context.Context, userID int64, keys []APIKey) {
	if s == nil || userID <= 0 || len(keys) == 0 {
		return
	}
	if s.subsiteService == nil {
		for i := range keys {
			projectGroupStatusForSubsiteID(nil, &keys[i])
		}
		return
	}
	subsiteID, err := s.subsiteService.GetUserSubsiteIDCached(ctx, userID)
	if err != nil || subsiteID == nil || *subsiteID <= 0 {
		for i := range keys {
			projectGroupStatusForSubsiteID(nil, &keys[i])
		}
		return
	}
	stubUser := &User{ID: userID, SubsiteID: subsiteID}
	for i := range keys {
		if keys[i].Group != nil {
			s.overlaySubsiteGroupForUser(ctx, stubUser, &keys[i])
		}
	}
}

func filterOutMainSiteHiddenPlazaGroups(groups []PlazaGroup) []PlazaGroup {
	out := make([]PlazaGroup, 0, len(groups))
	for i := range groups {
		if (groups[i].SubsiteID != nil && *groups[i].SubsiteID > 0) || groups[i].SubsiteOnly {
			continue
		}
		out = append(out, groups[i])
	}
	return out
}

func filterPlazaModelsBySubsiteDisabled(models []PlazaModel, disabled []string, failClosed bool) []PlazaModel {
	if failClosed {
		return nil
	}
	if len(disabled) == 0 || len(models) == 0 {
		return models
	}
	out := make([]PlazaModel, 0, len(models))
	for i := range models {
		if SubsiteDisabledModelsContains(disabled, models[i].Name) {
			continue
		}
		out = append(out, models[i])
	}
	return out
}

// FilterAndOverlaySubsitePlazaGroups filters Model Plaza groups by subsite
// authorization and overlays subsite DisplayName, Description, and retail rate
// multipliers so subsite users and anonymous subsite visitors never see raw
// platform group names, disallowed groups, or wholesale floor rates.
// Self-operated groups (pg.SubsiteID != nil) are strictly isolated to users
// and visitors on their own active subsite tenant.
func (s *APIKeyService) FilterAndOverlaySubsitePlazaGroups(
	ctx context.Context,
	userID int64,
	tenant *SubsiteTenant,
	groups []PlazaGroup,
	allowedGroups map[int64]struct{},
	userRates map[int64]float64,
) ([]PlazaGroup, map[int64]float64) {
	if s == nil {
		return filterOutMainSiteHiddenPlazaGroups(groups), userRates
	}

	if userID > 0 && s.userRepo != nil {
		user, err := s.userRepo.GetByID(ctx, userID)
		if err != nil || user == nil || user.SubsiteID == nil || *user.SubsiteID <= 0 {
			return filterOutMainSiteHiddenPlazaGroups(groups), userRates
		}
		var subscribedIDs map[int64]bool
		if s.userSubRepo != nil {
			if subs, sErr := s.userSubRepo.ListActiveByUserID(ctx, userID); sErr == nil {
				subscribedIDs = make(map[int64]bool, len(subs))
				for _, sub := range subs {
					subscribedIDs[sub.GroupID] = true
				}
			}
		}
		out := make([]PlazaGroup, 0, len(groups))
		overlaidUserRates := make(map[int64]float64)
		for i := range groups {
			pg := groups[i]
			if pg.SubscriptionType == SubscriptionTypeSubscription {
				if !subscribedIDs[pg.ID] || (pg.SubsiteID != nil && *pg.SubsiteID > 0) {
					continue
				}
				pg.SortOrder = 0
				out = append(out, pg)
				continue
			}
			grp := Group{
				ID:                      pg.ID,
				Name:                    pg.Name,
				Description:             pg.Description,
				SubscriptionType:        pg.SubscriptionType,
				RateMultiplier:          pg.RateMultiplier,
				IsExclusive:             pg.IsExclusive,
				SubsiteOnly:             pg.SubsiteOnly,
				SubsiteID:               pg.SubsiteID,
				SelfOperatedFundingMode: pg.SelfOperatedFundingMode,
			}
			if s.subsiteService != nil {
				if !s.subsiteService.IsGroupAllowedForSubsiteUser(ctx, user, &grp) {
					continue
				}
			} else if pg.SubsiteID != nil && *pg.SubsiteID > 0 {
				if tenant == nil || !tenant.IsActive() || tenant.ID != *pg.SubsiteID || *user.SubsiteID != *pg.SubsiteID {
					continue
				}
			}
			if pg.SubsiteID != nil && *pg.SubsiteID > 0 {
				if s.subsiteService != nil {
					proj := s.subsiteService.ProjectSubsiteGroupForUser(ctx, user.ID, user.SubsiteID, pg.ID, pg.Name, pg.Description, pg.RateMultiplier)
					if proj.Applied && proj.EffectiveRate != pg.RateMultiplier {
						overlaidUserRates[pg.ID] = proj.EffectiveRate
					} else if r, ok := userRates[pg.ID]; ok {
						overlaidUserRates[pg.ID] = r
					}
				} else if r, ok := userRates[pg.ID]; ok {
					overlaidUserRates[pg.ID] = r
				}
				out = append(out, pg)
				continue
			}
			if s.subsiteService != nil {
				proj := s.subsiteService.ProjectSubsiteGroupForUser(ctx, user.ID, user.SubsiteID, pg.ID, pg.Name, pg.Description, pg.RateMultiplier)
				if proj.ModelsFailClosed {
					continue
				}
				if len(proj.DisabledModels) > 0 {
					pg.Models = filterPlazaModelsBySubsiteDisabled(pg.Models, proj.DisabledModels, false)
					if len(pg.Models) == 0 {
						continue
					}
				}
				if proj.HasSortOrder {
					pg.SortOrder = proj.SortOrder
				} else {
					pg.SortOrder = 0
				}
				if proj.Applied {
					pg.Name = proj.DisplayName
					pg.Description = proj.Description
					pg.RateMultiplier = proj.L1Rate
					if proj.CCSPreferredModel != "" {
						pg.CCSPreferredModel = proj.CCSPreferredModel
					}
					if proj.HasCustomImageRate {
						pg.ImageRateIndependent = true
						pg.ImageRateMultiplier = proj.EffectiveImageRate
					}
					if proj.EffectiveRate != proj.L1Rate {
						overlaidUserRates[pg.ID] = proj.EffectiveRate
					}
				} else if r, ok := userRates[pg.ID]; ok {
					overlaidUserRates[pg.ID] = r
				}
			} else {
				pg.SortOrder = 0
				if r, ok := userRates[pg.ID]; ok {
					overlaidUserRates[pg.ID] = r
				}
			}
			out = append(out, pg)
		}
		applySubsitePlazaSort(out)
		return out, overlaidUserRates
	}

	if tenant != nil && tenant.IsActive() {
		out := make([]PlazaGroup, 0, len(groups))
		for i := range groups {
			pg := groups[i]
			if pg.SubscriptionType == SubscriptionTypeSubscription {
				continue
			}
			if s.subsiteService == nil {
				if pg.SubsiteID != nil && *pg.SubsiteID > 0 && *pg.SubsiteID != tenant.ID {
					continue
				}
				out = append(out, pg)
				continue
			}
			overlaid, allowed := s.subsiteService.OverlaySubsiteGroupForTenant(ctx, tenant, Group{
				ID:                      pg.ID,
				Name:                    pg.Name,
				Description:             pg.Description,
				SubscriptionType:        pg.SubscriptionType,
				RateMultiplier:          pg.RateMultiplier,
				IsExclusive:             pg.IsExclusive,
				SubsiteOnly:             pg.SubsiteOnly,
				ImageRateIndependent:    pg.ImageRateIndependent,
				ImageRateMultiplier:     pg.ImageRateMultiplier,
				SubsiteID:               pg.SubsiteID,
				SelfOperatedFundingMode: pg.SelfOperatedFundingMode,
				CCSPreferredModel:       pg.CCSPreferredModel,
				SortOrder:               pg.SortOrder,
			})
			if !allowed {
				continue
			}
			if overlaid.HasSubsiteModelRestrictions() {
				pg.Models = filterPlazaModelsBySubsiteDisabled(pg.Models, overlaid.SubsiteDisabledModels, overlaid.SubsiteModelsFailClosed)
				if len(pg.Models) == 0 {
					continue
				}
			}
			pg.Name = overlaid.Name
			pg.Description = overlaid.Description
			pg.CCSPreferredModel = overlaid.CCSPreferredModel
			pg.RateMultiplier = overlaid.RateMultiplier
			pg.ImageRateIndependent = overlaid.ImageRateIndependent
			pg.ImageRateMultiplier = overlaid.ImageRateMultiplier
			pg.SortOrder = overlaid.SortOrder
			out = append(out, pg)
		}
		applySubsitePlazaSort(out)
		return out, nil
	}

	_ = allowedGroups
	return filterOutMainSiteHiddenPlazaGroups(groups), userRates
}

func applySubsitePlazaSort(out []PlazaGroup) {
	if len(out) == 0 {
		return
	}
	hasCustomSort := false
	for i := range out {
		if out[i].SortOrder != 0 {
			hasCustomSort = true
			break
		}
	}
	if hasCustomSort {
		for i := range out {
			out[i].HasCustomSortOrder = true
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if hasCustomSort && out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		if out[i].RateMultiplier != out[j].RateMultiplier {
			return out[i].RateMultiplier < out[j].RateMultiplier
		}
		return out[i].Name < out[j].Name
	})
}

// ResolveSubsitePlazaDescription returns the active subsite's custom Model Plaza
// Markdown pricing description when applicable:
//   - Authenticated subsite end-users (user.SubsiteID != nil) always resolve
//     against their own subsite so they never see another tenant's copy.
//   - Anonymous visitors and non-subsite users (including a subsite owner previewing
//     their own custom domain) resolve against the active request tenant.
//
// Returns ("", false) when no custom description is configured so callers fall
// back cleanly to the platform description.
func (s *APIKeyService) ResolveSubsitePlazaDescription(
	ctx context.Context,
	userID int64,
	tenant *SubsiteTenant,
) (string, bool) {
	if s == nil {
		if tenant != nil && tenant.IsActive() && strings.TrimSpace(tenant.ModelPlazaDescription) != "" {
			return tenant.ModelPlazaDescription, true
		}
		return "", false
	}

	if userID > 0 && s.userRepo != nil {
		user, err := s.userRepo.GetByID(ctx, userID)
		if err != nil {
			return "", false
		}
		if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
			if s.subsiteService != nil {
				return s.subsiteService.GetModelPlazaDescriptionForSubsite(ctx, *user.SubsiteID)
			}
			if tenant != nil && tenant.IsActive() && tenant.ID == *user.SubsiteID && strings.TrimSpace(tenant.ModelPlazaDescription) != "" {
				return tenant.ModelPlazaDescription, true
			}
			return "", false
		}
	}

	if tenant != nil && tenant.IsActive() {
		if strings.TrimSpace(tenant.ModelPlazaDescription) != "" {
			return tenant.ModelPlazaDescription, true
		}
		if s.subsiteService != nil {
			return s.subsiteService.GetModelPlazaDescriptionForSubsite(ctx, tenant.ID)
		}
	}
	return "", false
}

// IsSubsiteScopedPlazaView reports whether the Model Plaza request belongs to an
// active subsite domain or a subsite-attributed user, in which case main-site
// Model Plaza copy must never leak when the subsite has no custom description.
func (s *APIKeyService) IsSubsiteScopedPlazaView(
	ctx context.Context,
	userID int64,
	tenant *SubsiteTenant,
) bool {
	if tenant != nil && tenant.IsActive() {
		return true
	}
	if s != nil && userID > 0 && s.userRepo != nil {
		if user, err := s.userRepo.GetByID(ctx, userID); err == nil && user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
			return true
		}
	}
	return false
}

// SetLastUsedScheduler routes authentication activity timestamps to the
// process-wide deferred batcher. It is intentionally a narrow callback so the
// API-key service does not depend on the DeferredService concrete type.
func (s *APIKeyService) SetLastUsedScheduler(schedule func(int64)) {
	if s != nil {
		s.lastUsedScheduler = schedule
	}
}

func (s *APIKeyService) compileAPIKeyIPRules(apiKey *APIKey) {
	if apiKey == nil {
		return
	}
	apiKey.CompiledIPWhitelist = ip.CompileIPRules(apiKey.IPWhitelist)
	apiKey.CompiledIPBlacklist = ip.CompileIPRules(apiKey.IPBlacklist)
}

// GenerateKey 生成随机API Key
func (s *APIKeyService) GenerateKey() (string, error) {
	// 生成32字节随机数据
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate random bytes: %w", err)
	}

	// 转换为十六进制字符串并添加前缀
	prefix := s.cfg.Default.APIKeyPrefix
	if prefix == "" {
		prefix = "sk-"
	}

	key := prefix + hex.EncodeToString(bytes)
	return key, nil
}

// regenerateAPIKeyValue generates a fresh key value and makes sure it does not
// already exist. Rotation replaces only the credential: the key row, its group,
// quota and the upstream accounts are untouched.
func (s *APIKeyService) regenerateAPIKeyValue(ctx context.Context) (string, error) {
	for attempt := 0; attempt < 5; attempt++ {
		key, err := s.GenerateKey()
		if err != nil {
			return "", err
		}
		exists, err := s.apiKeyRepo.ExistsByKey(ctx, key)
		if err != nil {
			return "", fmt.Errorf("check regenerated api key: %w", err)
		}
		if !exists {
			return key, nil
		}
	}
	return "", fmt.Errorf("generate regenerated api key: too many collisions")
}

// ValidateCustomKey validates a new user-supplied credential without changing its value.
func (s *APIKeyService) ValidateCustomKey(key string) error {
	// 检查长度
	if len(key) < 16 {
		return ErrAPIKeyTooShort
	}
	if len(key) > MaxAPIKeyCredentialBytes {
		return ErrAPIKeyTooLong
	}

	// 检查字符：只允许字母、数字、下划线、连字符
	for _, c := range key {
		if (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '-' {
			continue
		}
		return ErrAPIKeyInvalidChars
	}

	prefix := ""
	if s != nil && s.cfg != nil {
		prefix = s.cfg.Default.APIKeyPrefix
	}
	if hasPredictableCustomKeyPattern(key, prefix) {
		return ErrAPIKeyTooPredictable
	}
	return nil
}

// checkAPIKeyRateLimit 检查用户创建自定义Key的错误次数是否超限
func (s *APIKeyService) checkAPIKeyRateLimit(ctx context.Context, userID int64) error {
	if s.cache == nil {
		return nil
	}

	count, err := s.cache.GetCreateAttemptCount(ctx, userID)
	if err != nil {
		// Redis 出错时不阻止用户操作
		return nil
	}

	if count >= apiKeyMaxErrorsPerHour {
		return ErrAPIKeyRateLimited
	}

	return nil
}

// checkAPIKeyCreateLimits 校验创建 API Key 的防滥用限制（对自定义与自动生成的 Key 一视同仁）。
// 数量上限按未删除的 Key 计；创建次数按固定窗口累计，删除 Key 不返还次数，
// 以阻断"删除后反复新建"的循环。配了每小时上限时 Redis 出错就拒绝创建。
func (s *APIKeyService) checkAPIKeyCreateLimits(ctx context.Context, userID int64) error {
	if s.cfg == nil {
		return nil
	}
	if maxActive := s.cfg.APIKeyCreate.MaxActivePerUser; maxActive > 0 {
		count, err := s.apiKeyRepo.CountByUserID(ctx, userID)
		if err != nil {
			return fmt.Errorf("count api keys: %w", err)
		}
		if count >= int64(maxActive) {
			return ErrAPIKeyCountExceeded
		}
	}
	if maxPerHour := s.cfg.APIKeyCreate.MaxPerUserPerHour; maxPerHour > 0 && s.cache != nil {
		count, err := s.cache.IncrementCreateCount(ctx, userID, apiKeyCreateCountWindow)
		if err != nil {
			return ErrBillingServiceUnavailable.WithCause(err)
		}
		if count > int64(maxPerHour) {
			return ErrAPIKeyCreateLimited
		}
	}
	return nil
}

// incrementAPIKeyErrorCount 增加用户创建自定义Key的错误计数
func (s *APIKeyService) incrementAPIKeyErrorCount(ctx context.Context, userID int64) {
	if s.cache == nil {
		return
	}

	_ = s.cache.IncrementCreateAttemptCount(ctx, userID)
}

// canUserBindGroup 检查用户是否可以绑定指定分组
// 对于订阅类型分组：检查用户是否有有效订阅
// 对于标准类型分组：使用原有的 AllowedGroups 和 IsExclusive 逻辑，
// 并对分站归属用户强制叠加 subsite_distributable + subsite_group_configs.enabled 约束。
func (s *APIKeyService) canUserBindGroup(ctx context.Context, user *User, group *Group) bool {
	if group == nil || user == nil {
		return false
	}
	if !group.IsActiveForUser(user) {
		if group.Status != "" || group.SubsiteOnly {
			return false
		}
	}
	if group.SubsiteID != nil && *group.SubsiteID > 0 {
		if !s.subsiteService.IsSelfOperatedGroupHostAllowed(ctx, user.SubsiteID, *group.SubsiteID) {
			return false
		}
		if group.IsSubscriptionType() {
			return false
		}
		return user.CanBindGroup(group.ID, group.IsExclusive)
	}
	// 订阅类型分组：需要有效订阅
	if group.IsSubscriptionType() {
		_, err := s.userSubRepo.GetActiveByUserIDAndGroupID(ctx, user.ID, group.ID)
		return err == nil // 有有效订阅则允许
	}
	if !user.CanBindGroup(group.ID, group.IsExclusive) {
		return false
	}
	if s.subsiteService != nil {
		return s.subsiteService.IsGroupAllowedForSubsiteUser(ctx, user, group)
	}
	return true
}

// Create 创建API Key
func (s *APIKeyService) Create(ctx context.Context, userID int64, req CreateAPIKeyRequest) (*APIKey, error) {
	if err := validateCreateAPIKeyRequest(req); err != nil {
		return nil, err
	}
	// 验证用户存在
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}

	// 验证 IP 白名单格式
	if len(req.IPWhitelist) > 0 {
		if invalid := ip.ValidateIPPatterns(req.IPWhitelist); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
		}
	}

	// 验证 IP 黑名单格式
	if len(req.IPBlacklist) > 0 {
		if invalid := ip.ValidateIPPatterns(req.IPBlacklist); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
		}
	}

	routeIDs, primaryGroupID, primaryGroup, err := s.validateAPIKeyGroupRoutes(ctx, user, req.GroupID, req.GroupIDs)
	if err != nil {
		return nil, err
	}
	// 无分组 key 在网关侧没有可用路由（列表里显示「未分组」、使用向导也会卡住），
	// 相当于一把废 key。实例里只要还有可分配的分组就拒绝创建；只有在全新实例
	// （一个活跃分组都没有）时才放行，避免初始化阶段完全建不了 key。
	if len(routeIDs) == 0 {
		hasGroups, err := s.instanceHasActiveGroups(ctx)
		if err != nil {
			return nil, err
		}
		if hasGroups {
			return nil, ErrAPIKeyGroupRequired
		}
	}
	req.GroupID = primaryGroupID

	var key string
	isCustomKey := req.CustomKey != nil && *req.CustomKey != ""

	// 判断是否使用自定义Key
	if isCustomKey {
		// 检查限流（仅对自定义key进行限流）
		if err := s.checkAPIKeyRateLimit(ctx, userID); err != nil {
			return nil, err
		}

		// 验证自定义Key格式。具体的失败原因只写入服务端日志：
		// 客户端错误必须与"Key 已被占用"完全一致，否则创建接口会变成
		// API Key 存在性探测器。
		if err := s.ValidateCustomKey(*req.CustomKey); err != nil {
			slog.Info("custom_api_key_rejected", "user_id", userID, "reason", "invalid_format", "detail", err)
			return nil, ErrAPIKeyUnavailable
		}

		// 检查Key是否已存在
		exists, err := s.apiKeyRepo.ExistsByKey(ctx, *req.CustomKey)
		if err != nil {
			return nil, fmt.Errorf("check key exists: %w", err)
		}
		if exists {
			// Key已存在，增加错误计数；响应与格式错误保持一致，不暴露存在性。
			s.incrementAPIKeyErrorCount(ctx, userID)
			slog.Warn("custom_api_key_rejected", "user_id", userID, "reason", "already_exists")
			return nil, ErrAPIKeyUnavailable
		}

		key = *req.CustomKey
	} else {
		// 生成随机API Key
		var err error
		key, err = s.GenerateKey()
		if err != nil {
			return nil, fmt.Errorf("generate key: %w", err)
		}
	}

	if err := s.checkAPIKeyCreateLimits(ctx, userID); err != nil {
		return nil, err
	}

	// 创建API Key记录
	apiKey := &APIKey{
		UserID:           userID,
		Key:              key,
		Name:             normalizeAPIKeyName(req.Name),
		GroupID:          req.GroupID,
		Status:           StatusActive,
		IPWhitelist:      req.IPWhitelist,
		IPBlacklist:      req.IPBlacklist,
		Quota:            req.Quota,
		ConcurrencyLimit: req.ConcurrencyLimit,
		QuotaUsed:        0,
		RateLimit5h:      req.RateLimit5h,
		RateLimit1d:      req.RateLimit1d,
		RateLimit7d:      req.RateLimit7d,

		AnthropicCacheTTLMode:        NormalizeAnthropicCacheTTLMode(req.AnthropicCacheTTLMode),
		DeepSeekToolInjectionEnabled: req.DeepSeekToolInjectionEnabled,
		AutoBlockDatacenterIPs:       req.AutoBlockDatacenterIPs,
	}

	// Set expiration time if specified
	if req.ExpiresInDays != nil && *req.ExpiresInDays > 0 {
		expiresAt := time.Now().AddDate(0, 0, *req.ExpiresInDays)
		apiKey.ExpiresAt = &expiresAt
	}

	// 写库前补哈希/前缀：仓库层也会补一次（兜底其它调用方），但服务层先补齐
	// 能保证「交给仓库的对象一定带哈希」，也方便断言创建路径不依赖明文落库。
	apiKey.EnsureKeyHash()
	if err := s.apiKeyRepo.Create(ctx, apiKey); err != nil {
		// 并发创建可能在校验之后抢到同一个 Key（唯一约束冲突），
		// 对外仍返回同一个通用错误，避免泄露存在性。
		if isCustomKey && errors.Is(err, ErrAPIKeyExists) {
			s.incrementAPIKeyErrorCount(ctx, userID)
			slog.Warn("custom_api_key_rejected", "user_id", userID, "reason", "already_exists")
			return nil, ErrAPIKeyUnavailable
		}
		return nil, fmt.Errorf("create api key: %w", err)
	}
	if err := s.replaceAPIKeyGroupRoutes(ctx, apiKey.ID, routeIDs); err != nil {
		if delErr := s.apiKeyRepo.DeleteWithAudit(ctx, apiKey.ID); delErr != nil {
			return nil, fmt.Errorf("%w (also failed to roll back created api key: %v)", err, delErr)
		}
		return nil, err
	}
	apiKey.RouteGroupIDs = persistedRouteGroupIDs(routeIDs)
	if primaryGroup != nil {
		// 回执与列表行保持同构：列表接口用 WithGroup 预加载分组，创建回执缺 group 时，
		// 前端乐观插入的行在「立即使用密钥」里会被误判成「尚未分配分组」。
		apiKey.Group = primaryGroup
	}

	s.InvalidateAuthCacheByKey(ctx, apiKey.Key)
	s.compileAPIKeyIPRules(apiKey)
	s.overlaySubsiteGroupForUser(ctx, user, apiKey)

	return apiKey, nil
}

// instanceHasActiveGroups 报告实例里是否已经存在可分配的分组。
// 创建无分组 key 之前用它判断：有分组就拒绝，全新实例才放行。
func (s *APIKeyService) instanceHasActiveGroups(ctx context.Context) (bool, error) {
	if s == nil || s.groupRepo == nil {
		// 裁剪装配/单测里没有分组仓储时保持旧行为，不在创建入口阻断。
		return false, nil
	}
	groups, err := listActiveGroupsLite(ctx, s.groupRepo)
	if err != nil {
		return false, fmt.Errorf("list active groups: %w", err)
	}
	return len(groups) > 0, nil
}

// ListActiveGroups 返回全部启用中的分组（只读，不按用户过滤）。Key 自助查询接口用它把 Key 绑定的
// 备用分组解析成名称与状态；调用方负责缓存，不要在请求热路径上逐次调用。
func (s *APIKeyService) ListActiveGroups(ctx context.Context) ([]Group, error) {
	if s == nil || s.groupRepo == nil {
		return nil, nil
	}
	groups, err := listActiveGroupsLite(ctx, s.groupRepo)
	if err != nil {
		return nil, fmt.Errorf("list active groups: %w", err)
	}
	return groups, nil
}

// List 获取用户的API Key列表
func (s *APIKeyService) List(ctx context.Context, userID int64, params pagination.PaginationParams, filters APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error) {
	if normalizedAPIKeySortBy(params.SortBy) == apiKeySortCurrentConcurrency {
		return s.listByCurrentConcurrency(ctx, userID, params, filters)
	}

	keys, pagination, err := s.apiKeyRepo.ListByUserID(ctx, userID, params, filters)
	if err != nil {
		return nil, nil, fmt.Errorf("list api keys: %w", err)
	}
	if len(keys) > 0 && s.concurrencyService != nil && s.subsiteService != nil {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			s.fillCurrentConcurrency(ctx, keys)
		}()
		go func() {
			defer wg.Done()
			s.overlaySubsiteGroupsForUser(ctx, userID, keys)
		}()
		wg.Wait()
	} else {
		s.fillCurrentConcurrency(ctx, keys)
		s.overlaySubsiteGroupsForUser(ctx, userID, keys)
	}
	return keys, pagination, nil
}

// ListActiveKeysByUser returns every active API key of one user without
// pagination (including team-scoped keys when supported by the repository).
// It backs the key-rotation gate, which must see all enabled keys
// (a paginated read or personal-only query could miss old, possibly leaked credentials).
func (s *APIKeyService) ListActiveKeysByUser(ctx context.Context, userID int64) ([]APIKey, error) {
	return s.ListActiveKeysByUserIncludingTeams(ctx, userID)
}

// ListActiveKeysByUserIncludingTeams returns all active personal and remediable
// team API keys owned by userID without pagination.
func (s *APIKeyService) ListActiveKeysByUserIncludingTeams(ctx context.Context, userID int64) ([]APIKey, error) {
	if s == nil || s.apiKeyRepo == nil {
		return nil, nil
	}
	includeTeams := true
	if s.settingService != nil {
		if enabled, err := s.settingService.IsTeamsEnabled(ctx); err == nil && !enabled {
			includeTeams = false
		}
	}
	if includeTeams {
		if repo, ok := s.apiKeyRepo.(apiKeyAllByUserIDIncludingTeamsLister); ok {
			keys, err := repo.ListAllByUserIDIncludingTeams(ctx, userID, APIKeyListFilters{Status: StatusAPIKeyActive})
			if err != nil {
				return nil, fmt.Errorf("list active api keys: %w", err)
			}
			return keys, nil
		}
	}
	repo, ok := s.apiKeyRepo.(apiKeyAllByUserIDLister)
	if !ok {
		return nil, fmt.Errorf("list active api keys: repository does not support unpaginated api key listing")
	}
	keys, err := repo.ListAllByUserID(ctx, userID, APIKeyListFilters{Status: StatusAPIKeyActive})
	if err != nil {
		return nil, fmt.Errorf("list active api keys: %w", err)
	}
	return keys, nil
}

// AnnotateKeyRotation fills the read-time NeedsRotation / RotationReasons
// fields from the same predicate the recharge gate uses (gate switch + cutoff +
// creation/rotation time + IP allowlist, active keys only). Every key response
// shown to the user must go through it so the /keys badges and the gate card
// can never disagree.
func (s *APIKeyService) AnnotateKeyRotation(key *APIKey) {
	if s == nil || key == nil || s.cfg == nil {
		return
	}
	enabled, cutoff := s.cfg.KeyRotationGateSettings()
	assessment := AssessKeyRotation(*key, enabled, cutoff)
	key.NeedsRotation = assessment.NeedsRotation
	key.RotationReasons = assessment.Reasons
}

// AnnotateKeyRotations is the slice form of AnnotateKeyRotation.
func (s *APIKeyService) AnnotateKeyRotations(keys []APIKey) {
	for i := range keys {
		s.AnnotateKeyRotation(&keys[i])
	}
}

func (s *APIKeyService) listByCurrentConcurrency(ctx context.Context, userID int64, params pagination.PaginationParams, filters APIKeyListFilters) ([]APIKey, *pagination.PaginationResult, error) {
	repo, ok := s.apiKeyRepo.(apiKeyAllByUserIDLister)
	if !ok {
		return nil, nil, fmt.Errorf("list api keys by current concurrency: repository does not support unpaginated API key listing")
	}

	keys, err := repo.ListAllByUserID(ctx, userID, filters)
	if err != nil {
		return nil, nil, fmt.Errorf("list api keys: %w", err)
	}
	s.fillCurrentConcurrency(ctx, keys)
	sortAPIKeysByCurrentConcurrency(keys, params.NormalizedSortOrder(pagination.SortOrderDesc))
	paged := paginateAPIKeys(keys, params)
	s.overlaySubsiteGroupsForUser(ctx, userID, paged)
	return paged, apiKeyPaginationResult(int64(len(keys)), params), nil
}

func normalizedAPIKeySortBy(sortBy string) string {
	return strings.ToLower(strings.TrimSpace(sortBy))
}

func sortAPIKeysByCurrentConcurrency(keys []APIKey, sortOrder string) {
	desc := sortOrder != pagination.SortOrderAsc
	sort.SliceStable(keys, func(i, j int) bool {
		if keys[i].CurrentConcurrency == keys[j].CurrentConcurrency {
			if desc {
				return keys[i].ID > keys[j].ID
			}
			return keys[i].ID < keys[j].ID
		}
		if desc {
			return keys[i].CurrentConcurrency > keys[j].CurrentConcurrency
		}
		return keys[i].CurrentConcurrency < keys[j].CurrentConcurrency
	})
}

func paginateAPIKeys(keys []APIKey, params pagination.PaginationParams) []APIKey {
	if len(keys) == 0 {
		return []APIKey{}
	}
	limit := params.Limit()
	offset := params.Offset()
	if offset >= len(keys) {
		return []APIKey{}
	}
	end := offset + limit
	if end > len(keys) {
		end = len(keys)
	}
	return keys[offset:end]
}

func apiKeyPaginationResult(total int64, params pagination.PaginationParams) *pagination.PaginationResult {
	limit := params.Limit()
	pages := int(total) / limit
	if int(total)%limit > 0 {
		pages++
	}
	return &pagination.PaginationResult{
		Total:    total,
		Page:     params.Page,
		PageSize: limit,
		Pages:    pages,
	}
}

func (s *APIKeyService) fillCurrentConcurrency(ctx context.Context, keys []APIKey) {
	if s == nil || s.concurrencyService == nil || len(keys) == 0 {
		return
	}
	ids := make([]int64, 0, len(keys))
	for i := range keys {
		if keys[i].ID > 0 {
			ids = append(ids, keys[i].ID)
		}
	}
	counts, err := s.concurrencyService.GetAPIKeyConcurrencyBatch(ctx, ids)
	if err != nil {
		return
	}
	for i := range keys {
		keys[i].CurrentConcurrency = counts[keys[i].ID]
	}
}

func (s *APIKeyService) currentConcurrencyForAPIKey(ctx context.Context, apiKeyID int64) int {
	if s == nil || s.concurrencyService == nil || apiKeyID <= 0 {
		return 0
	}
	counts, err := s.concurrencyService.GetAPIKeyConcurrencyBatch(ctx, []int64{apiKeyID})
	if err != nil {
		return 0
	}
	return counts[apiKeyID]
}

func (s *APIKeyService) VerifyOwnership(ctx context.Context, userID int64, apiKeyIDs []int64) ([]int64, error) {
	if len(apiKeyIDs) == 0 {
		return []int64{}, nil
	}

	validIDs, err := s.apiKeyRepo.VerifyOwnership(ctx, userID, apiKeyIDs)
	if err != nil {
		return nil, fmt.Errorf("verify api key ownership: %w", err)
	}
	return validIDs, nil
}

// GetByID 根据ID获取API Key
func (s *APIKeyService) GetByID(ctx context.Context, id int64) (*APIKey, error) {
	apiKey, err := s.apiKeyRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get api key: %w", err)
	}
	s.compileAPIKeyIPRules(apiKey)
	if apiKey != nil {
		apiKey.CurrentConcurrency = s.currentConcurrencyForAPIKey(ctx, apiKey.ID)
	}
	return apiKey, nil
}

// GetByKey 根据Key字符串获取API Key（用于认证）
func (s *APIKeyService) GetByKey(ctx context.Context, key string) (*APIKey, error) {
	// 非 UTF-8 的 key 不可能存在（生成和自定义的 key 都是 ASCII），且 Postgres 会以
	// invalid byte sequence 拒绝该参数；直接按不存在处理，避免返回 500。
	if len(key) == 0 || len(key) > MaxAPIKeyCredentialBytes || !utf8.ValidString(key) {
		return nil, ErrAPIKeyNotFound
	}
	cacheKey := s.authCacheKey(key)

	if entry, resolvedKey, ok := s.getAuthCacheEntryL1ForPlaintext(key, cacheKey); ok {
		if apiKey, used, err := s.applyAuthCacheEntry(key, entry, resolvedKey); used {
			if err != nil {
				return nil, fmt.Errorf("get api key: %w", err)
			}
			return apiKey, nil
		}
	}

	if s.authCfg.singleflight {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		type authLookupResult struct {
			entry       *APIKeyAuthCacheEntry
			resolvedKey string
		}
		resultCh := s.authGroup.DoChan(cacheKey, func() (any, error) {
			if entry, resolvedKey, ok := s.getAuthCacheEntryL1ForPlaintext(key, cacheKey); ok {
				return authLookupResult{entry: entry, resolvedKey: resolvedKey}, nil
			}
			// No caller owns the shared lookup; bound its lifetime independently.
			lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), apiKeyAuthSharedLookupTimeout)
			defer cancel()
			if entry, resolvedKey, ok := s.getAuthCacheEntryL2ForPlaintext(lookupCtx, key, cacheKey); ok {
				return authLookupResult{entry: entry, resolvedKey: resolvedKey}, nil
			}
			entry, err := s.loadAuthCacheEntry(lookupCtx, key, cacheKey)
			if err != nil {
				return nil, err
			}
			resolvedKey := cacheKey
			if entry != nil && entry.Snapshot != nil && entry.Snapshot.TeamID != nil && *entry.Snapshot.TeamID > 0 {
				resolvedKey = s.authTeamCacheKey(key)
			}
			return authLookupResult{entry: entry, resolvedKey: resolvedKey}, nil
		})
		var (
			entry       *APIKeyAuthCacheEntry
			resolvedKey string
		)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case result := <-resultCh:
			if result.Err != nil {
				return nil, result.Err
			}
			if res, ok := result.Val.(authLookupResult); ok {
				entry = res.entry
				resolvedKey = res.resolvedKey
			} else if rawEntry, ok := result.Val.(*APIKeyAuthCacheEntry); ok {
				entry = rawEntry
				if entry != nil && entry.Snapshot != nil && (entry.Snapshot.TeamID == nil || *entry.Snapshot.TeamID <= 0) {
					resolvedKey = cacheKey
				}
			}
		}
		if apiKey, used, err := s.applyAuthCacheEntry(key, entry, resolvedKey); used {
			if err != nil {
				return nil, fmt.Errorf("get api key: %w", err)
			}
			return apiKey, nil
		}
	} else {
		if entry, resolvedKey, ok := s.getAuthCacheEntryL2ForPlaintext(ctx, key, cacheKey); ok {
			if apiKey, used, err := s.applyAuthCacheEntry(key, entry, resolvedKey); used {
				if err != nil {
					return nil, fmt.Errorf("get api key: %w", err)
				}
				return apiKey, nil
			}
		}
		entry, err := s.loadAuthCacheEntry(ctx, key, cacheKey)
		if err != nil {
			return nil, err
		}
		var resolvedKey string
		if entry != nil && entry.Snapshot != nil && (entry.Snapshot.TeamID == nil || *entry.Snapshot.TeamID <= 0) {
			resolvedKey = cacheKey
		}
		if apiKey, used, err := s.applyAuthCacheEntry(key, entry, resolvedKey); used {
			if err != nil {
				return nil, fmt.Errorf("get api key: %w", err)
			}
			return apiKey, nil
		}
	}

	apiKey, err := s.lookupAPIKeyForAuth(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("get api key: %w", err)
	}
	// 认证路径本来就有明文：回填给下游（日志/前缀/缓存失效），并保证哈希可用。
	// 回退命中的历史行库里 key_hash 为空，这里按明文补算。
	apiKey.Key = key
	if apiKey.TeamID == nil || *apiKey.TeamID <= 0 {
		apiKey.KeyHash = cacheKey
	} else {
		apiKey.EnsureKeyHash()
	}
	s.compileAPIKeyIPRules(apiKey)
	return apiKey, nil
}

// Update 更新API Key
func (s *APIKeyService) Update(ctx context.Context, id int64, userID int64, req UpdateAPIKeyRequest) (*APIKey, error) {
	if err := validateUpdateAPIKeyRequest(req); err != nil {
		return nil, err
	}
	apiKey, err := s.apiKeyRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get api key: %w", err)
	}

	if apiKey == nil || apiKey.TeamID != nil {
		return nil, ErrAPIKeyNotFound
	}

	// 验证所有权
	if apiKey.UserID != userID {
		return nil, ErrInsufficientPerms
	}

	// 验证 IP 白名单格式
	if req.IPWhitelist != nil && len(*req.IPWhitelist) > 0 {
		if invalid := ip.ValidateIPPatterns(*req.IPWhitelist); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
		}
	}

	// 验证 IP 黑名单格式
	if req.IPBlacklist != nil && len(*req.IPBlacklist) > 0 {
		if invalid := ip.ValidateIPPatterns(*req.IPBlacklist); len(invalid) > 0 {
			return nil, fmt.Errorf("%w: %v", ErrInvalidIPPattern, invalid)
		}
	}

	// fields 只登记本次请求真正要改的列。quota_used 与 usage_5h/1d/7d 由计费热路径
	// 原子递增，除非用户显式点了"重置"，否则这里不用快照把它们写回去。
	var fields APIKeyUpdateFields
	// 下面若干分支会顺带把 Status 改回 active（配额扩容、清除过期等），
	// 所以用原始值比对来决定是否写 status，而不是只看 req.Status。
	originalStatus := apiKey.Status

	// N-5 & B-4: Keys disabled by platform admin or subsite owner (StatusAPIKeyDisabled)
	// cannot be self-reactivated or rotated by regular users. User-paused and
	// risk-auto-disabled keys use StatusAPIKeyInactive and remain self-serviceable.
	if originalStatus == StatusAPIKeyDisabled {
		if req.RegenerateKey {
			return nil, ErrAPIKeyDisabledByAdmin
		}
		if req.Status != nil && *req.Status != StatusAPIKeyDisabled {
			return nil, ErrAPIKeyDisabledByAdmin
		}
	}

	// 轮换密钥：只换凭据值，旧 key 立刻失效；key 行、分组、配额和上游账号
	// 都不动。因风控被停用的 key 轮换后恢复可用——用户已经用新密钥自救。
	rotatedFrom := ""
	rotatedFromHash := ""
	shouldClearRiskDisabled := false
	if req.RegenerateKey {
		next, err := s.regenerateAPIKeyValue(ctx)
		if err != nil {
			return nil, err
		}
		// 旧凭据的两份标识都记下来：明文（历史行）与哈希（已回填/新版行）。
		rotatedFrom = apiKey.Key
		rotatedFromHash = apiKey.KeyHash
		apiKey.Key = next
		// 轮换后必须重算哈希/前缀，并让写库路径清空明文列。
		apiKey.KeyHash = ""
		apiKey.KeyPrefix = ""
		apiKey.EnsureKeyHash()
		fields.Key = true
		if apiKey.Status == StatusAPIKeyInactive {
			apiKey.Status = StatusActive
		}
		shouldClearRiskDisabled = true
	}
	if req.ConcurrencyLimit != nil {
		apiKey.ConcurrencyLimit = *req.ConcurrencyLimit
		fields.ConcurrencyLimit = true
	}

	// 更新字段
	if req.Name != nil {
		apiKey.Name = normalizeAPIKeyName(*req.Name)
		fields.Name = true
	}

	replaceRoutes := false
	var pendingRouteIDs []int64
	if req.GroupID != nil || req.GroupIDs != nil {
		user, err := s.userRepo.GetByID(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("get user: %w", err)
		}
		if req.GroupIDs == nil && len(apiKey.RouteGroupIDs) > 1 {
			return nil, infraerrors.BadRequest("API_KEY_SMART_ROUTES_REQUIRE_GROUP_IDS", "smart-routing keys require group_ids to change groups")
		}
		incomingIDs := []int64(nil)
		if req.GroupIDs != nil {
			incomingIDs = *req.GroupIDs
		}
		routeIDs, primaryGroupID, primaryGroup, err := s.validateAPIKeyGroupRoutes(ctx, user, req.GroupID, incomingIDs)
		if err != nil {
			return nil, err
		}
		if primaryGroupID != nil {
			apiKey.GroupID = primaryGroupID
			fields.GroupID = true
		}
		replaceRoutes = true
		pendingRouteIDs = persistedRouteGroupIDs(routeIDs)
		apiKey.RouteGroupIDs = pendingRouteIDs
		if primaryGroup != nil {
			// 轮换/编辑回执也要带分组，前端才会用新分组渲染「使用密钥」向导。
			apiKey.Group = primaryGroup
		}
	}

	if req.Status != nil {
		apiKey.Status = *req.Status
		fields.Status = true
		if *req.Status == StatusActive {
			// 手动重新启用后，用户端的"被盗用风险"提示在 DB 提交成功后一起消失。
			shouldClearRiskDisabled = true
		}
	}

	// Update quota fields
	if req.Quota != nil {
		apiKey.Quota = *req.Quota
		fields.Quota = true
		// If quota now has room, or is changed to unlimited, reactivate exhausted keys.
		if apiKey.Status == StatusAPIKeyQuotaExhausted && (*req.Quota <= 0 || *req.Quota > apiKey.QuotaUsed) {
			apiKey.Status = StatusActive
		}
	}
	if req.ResetQuota != nil && *req.ResetQuota {
		apiKey.QuotaUsed = 0
		fields.QuotaUsed = true
		// If resetting quota and status was quota_exhausted, reactivate
		if apiKey.Status == StatusAPIKeyQuotaExhausted {
			apiKey.Status = StatusActive
		}
	}
	if req.ClearExpiration {
		apiKey.ExpiresAt = nil
		fields.ExpiresAt = true
		// If clearing expiry and status was expired, reactivate
		if apiKey.Status == StatusAPIKeyExpired {
			apiKey.Status = StatusActive
		}
	} else if req.ExpiresAt != nil {
		apiKey.ExpiresAt = req.ExpiresAt
		fields.ExpiresAt = true
		// If extending expiry and status was expired, reactivate
		if apiKey.Status == StatusAPIKeyExpired && time.Now().Before(*req.ExpiresAt) {
			apiKey.Status = StatusActive
		}
	}

	// 更新 IP 限制（nil 不修改，空数组清空设置）
	if req.IPWhitelist != nil {
		apiKey.IPWhitelist = *req.IPWhitelist
		fields.IPRules = true
	}
	if req.IPBlacklist != nil {
		apiKey.IPBlacklist = *req.IPBlacklist
		fields.IPRules = true
	}

	// Update rate limit configuration
	if req.RateLimit5h != nil {
		apiKey.RateLimit5h = *req.RateLimit5h
		fields.RateLimits = true
	}
	if req.RateLimit1d != nil {
		apiKey.RateLimit1d = *req.RateLimit1d
		fields.RateLimits = true
	}
	if req.RateLimit7d != nil {
		apiKey.RateLimit7d = *req.RateLimit7d
		fields.RateLimits = true
	}
	if req.AnthropicCacheTTLMode != nil {
		apiKey.AnthropicCacheTTLMode = NormalizeAnthropicCacheTTLMode(*req.AnthropicCacheTTLMode)
		fields.AnthropicCacheTTLMode = true
	}
	if req.DeepSeekToolInjectionEnabled != nil {
		apiKey.DeepSeekToolInjectionEnabled = req.DeepSeekToolInjectionEnabled
		fields.DeepSeekToolInjectionEnabled = true
	}
	if req.AutoBlockDatacenterIPs != nil {
		apiKey.AutoBlockDatacenterIPs = *req.AutoBlockDatacenterIPs
		fields.AutoBlockDatacenterIPs = true
	}
	resetRateLimit := req.ResetRateLimitUsage != nil && *req.ResetRateLimitUsage
	if resetRateLimit {
		apiKey.Usage5h = 0
		apiKey.Usage1d = 0
		apiKey.Usage7d = 0
		apiKey.Window5hStart = nil
		apiKey.Window1dStart = nil
		apiKey.Window7dStart = nil
		fields.RateLimitUsage = true
	}

	// 上面的自动复活分支可能改了 status，这里统一登记。
	if apiKey.Status != originalStatus {
		fields.Status = true
	}
	if shouldClearRiskDisabled && (apiKey.DisabledByScope != APIKeyDisabledByScopeNone || apiKey.DisabledBySubsiteID != nil || apiKey.DisableReason != "" || apiKey.DisabledAt != nil) {
		apiKey.DisabledByScope = APIKeyDisabledByScopeNone
		apiKey.DisabledBySubsiteID = nil
		apiKey.DisableReason = ""
		apiKey.DisabledAt = nil
		fields.DisableMetadata = true
	}

	if replaceRoutes {
		if atomicUpdater, ok := s.apiKeyRepo.(interface {
			UpdateWithGroupRoutes(ctx context.Context, key *APIKey, fields APIKeyUpdateFields, groupIDs []int64) error
		}); ok {
			if err := atomicUpdater.UpdateWithGroupRoutes(ctx, apiKey, fields, pendingRouteIDs); err != nil {
				s.InvalidateAuthCacheByKey(ctx, apiKey.Key)
				return nil, fmt.Errorf("update api key: %w", err)
			}
		} else {
			if err := s.apiKeyRepo.Update(ctx, apiKey, fields); err != nil {
				s.InvalidateAuthCacheByKey(ctx, apiKey.Key)
				return nil, fmt.Errorf("update api key: %w", err)
			}
			if err := s.replaceAPIKeyGroupRoutes(ctx, apiKey.ID, pendingRouteIDs); err != nil {
				s.InvalidateAuthCacheByKey(ctx, apiKey.Key)
				return nil, fmt.Errorf("update api key routes: %w", err)
			}
		}
	} else if err := s.apiKeyRepo.Update(ctx, apiKey, fields); err != nil {
		s.InvalidateAuthCacheByKey(ctx, apiKey.Key)
		return nil, fmt.Errorf("update api key: %w", err)
	}

	if shouldClearRiskDisabled {
		clearAPIKeyRiskDisabled(apiKey.ID)
	}

	s.InvalidateAuthCacheForAPIKey(ctx, apiKey)
	if rotatedFrom != "" && rotatedFrom != apiKey.Key {
		// The old credential must stop authenticating immediately, so its
		// cached auth entry is dropped as well.
		s.InvalidateAuthCacheByKey(ctx, rotatedFrom)
	}
	if rotatedFromHash != "" && rotatedFromHash != apiKey.KeyHash {
		s.InvalidateAuthCacheByHash(ctx, rotatedFromHash)
	}
	s.compileAPIKeyIPRules(apiKey)

	// 配额被重置/调整后，丢弃 key 配额的实时用量镜像，下一次准入从数据库重新播种；
	// 否则镜像里残留的旧用量会把这把 key 继续挡在门外（最多一个镜像 TTL）。
	if (fields.QuotaUsed || fields.Quota) && s.rateLimitCacheInvalid != nil {
		type apiKeyQuotaUsageInvalidator interface {
			InvalidateAPIKeyQuotaUsage(ctx context.Context, keyID int64) error
		}
		if invalidator, ok := s.rateLimitCacheInvalid.(apiKeyQuotaUsageInvalidator); ok && invalidator != nil {
			_ = invalidator.InvalidateAPIKeyQuotaUsage(ctx, apiKey.ID)
		}
	}

	// Invalidate Redis rate limit cache so reset takes effect immediately
	if resetRateLimit && s.rateLimitCacheInvalid != nil {
		_ = s.rateLimitCacheInvalid.InvalidateAPIKeyRateLimit(ctx, apiKey.ID)
	}

	s.overlaySubsiteGroupForUser(ctx, nil, apiKey)

	return apiKey, nil
}

// MaxBatchRotateAPIKeys 是单次批量轮换允许的最大条数。上限同时限制
// 单次请求的数据库事务数与响应体大小（每条都要回一次明文）。
const MaxBatchRotateAPIKeys = 50

// BatchRotateAPIKeyItem 是批量轮换中单条 Key 的结果。
// 成功时 Key 携带本次轮换产生的新明文（唯一一次）；失败时 Err 说明原因。
type BatchRotateAPIKeyItem struct {
	ID  int64
	Key string
	Err error
}

// BatchRotate 批量轮换当前用户自己名下的 API Key。
//
// 安全边界：
//   - 只轮换 userID 本人、未删除的 Key。任一 id 不属于本人/不存在时整批
//     返回 ErrAPIKeyNotFound（404），不产生任何副作用——既避免越权，也避免
//     “部分 id 猜中”变成可枚举的信号。
//   - 单次上限 MaxBatchRotateAPIKeys，去重后计算。
//   - 每条复用 Update(RegenerateKey) 的既有原子路径：新哈希、api_key_hashes、
//     key_prefix、清空明文列、删除封存密文都在同一个数据库事务里完成。
//   - 每条各自一个事务、单独失败：一条失败不影响其他条，结果逐条返回状态；
//     调用方（handler）据此写审计并保证明文只出现在响应里一次。
func (s *APIKeyService) BatchRotate(ctx context.Context, userID int64, ids []int64) ([]BatchRotateAPIKeyItem, error) {
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, infraerrors.BadRequest("API_KEY_BATCH_ROTATE_INVALID_ID", "api key ids must be positive")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return nil, infraerrors.BadRequest("API_KEY_BATCH_ROTATE_EMPTY", "ids is required")
	}
	if len(unique) > MaxBatchRotateAPIKeys {
		return nil, infraerrors.BadRequest(
			"API_KEY_BATCH_ROTATE_TOO_MANY",
			fmt.Sprintf("at most %d api keys can be rotated per request", MaxBatchRotateAPIKeys),
		)
	}
	owned, err := s.VerifyOwnership(ctx, userID, unique)
	if err != nil {
		return nil, err
	}
	if len(owned) != len(unique) {
		return nil, ErrAPIKeyNotFound
	}

	results := make([]BatchRotateAPIKeyItem, 0, len(unique))
	for _, id := range unique {
		item := BatchRotateAPIKeyItem{ID: id}
		key, err := s.Update(ctx, id, userID, UpdateAPIKeyRequest{RegenerateKey: true})
		if err != nil {
			item.Err = err
		} else {
			item.Key = key.Key
		}
		results = append(results, item)
	}
	return results, nil
}

// Delete 删除API Key（仅允许删除个人密钥，底层拒绝团队密钥）
func (s *APIKeyService) Delete(ctx context.Context, id int64, userID int64) error {
	apiKey, err := s.apiKeyRepo.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("get api key: %w", err)
	}
	if apiKey == nil || apiKey.TeamID != nil {
		return ErrAPIKeyNotFound
	}

	// 验证当前用户是否为该 API Key 的所有者
	if apiKey.UserID != userID {
		return ErrInsufficientPerms
	}

	// 事务内:写审计 + 软删除(tombstone)。
	if err := s.apiKeyRepo.DeleteWithAudit(ctx, id); err != nil {
		return fmt.Errorf("delete api key: %w", err)
	}

	// 删除成功后再清理缓存,避免"缓存已清但删除失败"的竞态。
	// 注意:不清零创建相关计数,否则"删除后反复新建"即可绕过创建限流。
	// credential 可能是 key_hash（新版行）或明文（尚未回填哈希的历史行），
	// 两种形态都要能失效对应的认证缓存。
	credential := apiKey.KeyHash
	if credential == "" {
		credential = apiKey.Key
	}
	s.InvalidateAuthCacheByCredential(ctx, credential)
	s.lastUsedTouchL1.Delete(id)

	return nil
}

const apiKeyLastUsedTouchL1MaxEntries = 32768

func (s *APIKeyService) storeLastUsedTouchL1(keyID int64, nextAllowedAt, now time.Time) {
	s.lastUsedTouchL1.Store(keyID, nextAllowedAt)
	if s.lastUsedTouchL1Ops.Add(1)&1023 == 0 {
		s.pruneLastUsedTouchL1(now)
	}
}

func (s *APIKeyService) pruneLastUsedTouchL1(now time.Time) {
	if !s.lastUsedTouchL1Mu.TryLock() {
		return
	}
	defer s.lastUsedTouchL1Mu.Unlock()
	kept := 0
	s.lastUsedTouchL1.Range(func(k, v any) bool {
		exp, ok := v.(time.Time)
		if !ok || !now.Before(exp) {
			s.lastUsedTouchL1.Delete(k)
			return true
		}
		kept++
		if kept > apiKeyLastUsedTouchL1MaxEntries {
			s.lastUsedTouchL1.Delete(k)
		}
		return true
	})
}

// TouchLastUsed 通过防抖更新 api_keys.last_used_at，减少高频写放大。
// 该操作为尽力而为，不应阻塞主请求链路。
func (s *APIKeyService) TouchLastUsed(ctx context.Context, keyID int64) error {
	if s == nil || keyID <= 0 {
		return nil
	}
	now := time.Now()
	if v, ok := s.lastUsedTouchL1.Load(keyID); ok {
		if nextAllowedAt, ok := v.(time.Time); ok && now.Before(nextAllowedAt) {
			return nil
		}
	}
	if s.lastUsedScheduler != nil {
		// last_used_at is metadata only. Keep the existing per-key debounce, but
		// enqueue the timestamp instead of making a successful authenticated
		// request wait for PostgreSQL. DeferredService coalesces keys and flushes
		// them with one bounded batch UPDATE.
		_, err, _ := s.lastUsedTouchSF.Do(strconv.FormatInt(keyID, 10), func() (any, error) {
			latest := time.Now()
			if v, ok := s.lastUsedTouchL1.Load(keyID); ok {
				if nextAllowedAt, ok := v.(time.Time); ok && latest.Before(nextAllowedAt) {
					return nil, nil
				}
			}
			s.storeLastUsedTouchL1(keyID, latest.Add(apiKeyLastUsedMinTouch), latest)
			s.lastUsedScheduler(keyID)
			return nil, nil
		})
		return err
	}

	_, err, _ := s.lastUsedTouchSF.Do(strconv.FormatInt(keyID, 10), func() (any, error) {
		latest := time.Now()
		if v, ok := s.lastUsedTouchL1.Load(keyID); ok {
			if nextAllowedAt, ok := v.(time.Time); ok && latest.Before(nextAllowedAt) {
				return nil, nil
			}
		}

		if err := s.apiKeyRepo.UpdateLastUsed(ctx, keyID, latest); err != nil {
			s.storeLastUsedTouchL1(keyID, latest.Add(apiKeyLastUsedFailBackoff), latest)
			return nil, fmt.Errorf("touch api key last used: %w", err)
		}
		s.storeLastUsedTouchL1(keyID, latest.Add(apiKeyLastUsedMinTouch), latest)
		return nil, nil
	})
	return err
}

// IncrementUsage 增加API Key使用次数（可选：用于统计）
func (s *APIKeyService) IncrementUsage(ctx context.Context, keyID int64) error {
	// 使用Redis计数器
	if s.cache != nil {
		cacheKey := fmt.Sprintf("apikey:usage:%d:%s", keyID, timezone.Now().Format("2006-01-02"))
		if err := s.cache.IncrementDailyUsage(ctx, cacheKey); err != nil {
			return fmt.Errorf("increment usage: %w", err)
		}
		// 设置24小时过期
		_ = s.cache.SetDailyUsageExpiry(ctx, cacheKey, 24*time.Hour)
	}
	return nil
}

// GetAvailableGroups 获取用户有权限绑定的分组列表
// 返回用户可以选择的分组：
// - 标准类型分组：公开的（非专属）或用户被明确允许的
// - 订阅类型分组：用户有有效订阅的
func (s *APIKeyService) GetAvailableGroups(ctx context.Context, userID int64) ([]Group, error) {
	if s == nil || s.userRepo == nil || s.groupRepo == nil || s.userSubRepo == nil {
		return nil, fmt.Errorf("api key service repositories unavailable")
	}
	var (
		user                *User
		allGroups           []Group
		activeSubscriptions []UserSubscription
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		u, err := s.userRepo.GetByID(gctx, userID)
		if err != nil {
			return fmt.Errorf("get user: %w", err)
		}
		user = u
		return nil
	})
	g.Go(func() error {
		groups, err := listActiveGroupsLite(gctx, s.groupRepo)
		if err != nil {
			return fmt.Errorf("list active groups: %w", err)
		}
		allGroups = groups
		return nil
	})
	g.Go(func() error {
		subs, err := s.userSubRepo.ListActiveByUserID(gctx, userID)
		if err != nil {
			return fmt.Errorf("list active subscriptions: %w", err)
		}
		activeSubscriptions = subs
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	// 构建订阅分组 ID 集合
	subscribedGroupIDs := make(map[int64]bool, len(activeSubscriptions))
	for _, sub := range activeSubscriptions {
		subscribedGroupIDs[sub.GroupID] = true
	}

	// 过滤出用户有权限的分组
	availableGroups := make([]Group, 0, len(allGroups))
	for _, group := range allGroups {
		if !group.IsActiveForUser(user) {
			continue
		}
		if s.canUserBindGroupInternal(user, &group, subscribedGroupIDs) {
			if group.SubsiteID != nil && *group.SubsiteID > 0 {
				if !s.subsiteService.IsSelfOperatedGroupHostAllowed(ctx, user.SubsiteID, *group.SubsiteID) {
					continue
				}
			}
			if !group.IsSubscriptionType() && s.subsiteService != nil && !s.subsiteService.IsGroupAllowedForSubsiteUser(ctx, user, &group) {
				continue
			}
			if s.subsiteService != nil && user.SubsiteID != nil {
				group = s.subsiteService.OverlaySubsiteGroupForUser(ctx, user, group)
			}
			availableGroups = append(availableGroups, group)
		}
	}
	if user.SubsiteID != nil && *user.SubsiteID > 0 && len(availableGroups) > 1 {
		sort.SliceStable(availableGroups, func(i, j int) bool {
			if availableGroups[i].SortOrder != availableGroups[j].SortOrder {
				return availableGroups[i].SortOrder < availableGroups[j].SortOrder
			}
			return availableGroups[i].ID < availableGroups[j].ID
		})
	}

	return availableGroups, nil
}

// canUserBindGroupInternal 内部方法，检查用户是否可以绑定分组（使用预加载的订阅数据）
func (s *APIKeyService) canUserBindGroupInternal(user *User, group *Group, subscribedGroupIDs map[int64]bool) bool {
	// 订阅类型分组：需要有效订阅
	if group.IsSubscriptionType() {
		return subscribedGroupIDs[group.ID]
	}
	// 标准类型分组：使用原有逻辑
	return user.CanBindGroup(group.ID, group.IsExclusive)
}

func (s *APIKeyService) SearchAPIKeys(ctx context.Context, userID int64, keyword string, limit int) ([]APIKey, error) {
	keys, err := s.apiKeyRepo.SearchAPIKeys(ctx, userID, keyword, limit)
	if err != nil {
		return nil, fmt.Errorf("search api keys: %w", err)
	}
	s.overlaySubsiteGroupsForUser(ctx, userID, keys)
	return keys, nil
}

// GetUserGroupVisibility 返回 user_allowed_groups 授权及有效订阅的分组 ID 集合，
// 以及该用户是否开启了公开分组限制。开启时公开分组的可见性也要落在该集合内。
//
// 与 GetAvailableGroups 的区别：这里保留普通授权分组的「橱窗」语义，不检查
// 分组是否活跃；有效订阅也授予对应分组的可见性。返回值恒非 nil。
func (s *APIKeyService) GetUserGroupVisibility(ctx context.Context, userID int64) (map[int64]struct{}, bool, error) {
	if s == nil || s.userRepo == nil || s.userSubRepo == nil {
		return nil, false, fmt.Errorf("api key service repositories unavailable")
	}
	var (
		user          *User
		subscriptions []UserSubscription
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		u, err := s.userRepo.GetByID(gctx, userID)
		if err != nil {
			return fmt.Errorf("get user: %w", err)
		}
		user = u
		return nil
	})
	g.Go(func() error {
		subs, err := s.userSubRepo.ListActiveByUserID(gctx, userID)
		if err != nil {
			return fmt.Errorf("list active subscriptions: %w", err)
		}
		subscriptions = subs
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, false, err
	}
	allowed := make(map[int64]struct{}, len(user.AllowedGroups)+len(subscriptions))
	for _, id := range user.AllowedGroups {
		allowed[id] = struct{}{}
	}
	for _, sub := range subscriptions {
		allowed[sub.GroupID] = struct{}{}
	}
	return allowed, user.RestrictPublicGroups, nil
}

// GetUserGroupRates 获取用户的专属分组倍率配置
// 返回 map[groupID]rateMultiplier
func (s *APIKeyService) GetUserGroupRates(ctx context.Context, userID int64) (map[int64]float64, error) {
	if s.subsiteService != nil && s.userRepo != nil && s.groupRepo != nil {
		if user, err := s.userRepo.GetByID(ctx, userID); err == nil && user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
			if groups, gErr := listActiveGroupsLite(ctx, s.groupRepo); gErr == nil {
				// Non-nil map means the user belongs to a non-closed subsite: return
				// strictly the authorized subsite retail rates (even when empty) and
				// never fall back to platform-side userGroupRateRepo overrides.
				if subRates := s.subsiteService.ResolveUserSubsiteGroupRates(ctx, user, groups); subRates != nil {
					return subRates, nil
				}
			}
		}
	}
	if s.userGroupRateRepo == nil {
		return nil, nil
	}
	rates, err := s.userGroupRateRepo.GetByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user group rates: %w", err)
	}
	return rates, nil
}

// CheckAPIKeyQuotaAndExpiry checks if the API key is valid for use (not expired, quota not exhausted)
// Returns nil if valid, error if invalid
func (s *APIKeyService) CheckAPIKeyQuotaAndExpiry(apiKey *APIKey) error {
	// Check expiration
	if apiKey.IsExpired() {
		return ErrAPIKeyExpired
	}

	// Check quota
	if apiKey.IsQuotaExhausted() {
		return ErrAPIKeyQuotaExhausted
	}

	return nil
}

// UpdateQuotaUsed updates the quota_used field after a request
// Also checks if quota is exhausted and updates status accordingly
func (s *APIKeyService) UpdateQuotaUsed(ctx context.Context, apiKeyID int64, cost float64) error {
	if cost <= 0 {
		return nil
	}

	type quotaStateReader interface {
		IncrementQuotaUsedAndGetState(ctx context.Context, id int64, amount float64) (*APIKeyQuotaUsageState, error)
	}

	if repo, ok := s.apiKeyRepo.(quotaStateReader); ok {
		state, err := repo.IncrementQuotaUsedAndGetState(ctx, apiKeyID, cost)
		if err != nil {
			return fmt.Errorf("increment quota used: %w", err)
		}
		if state != nil && state.Status == StatusAPIKeyQuotaExhausted {
			s.InvalidateAuthCacheByHash(ctx, state.KeyHash)
		}
		return nil
	}

	// Use repository to atomically increment quota_used
	newQuotaUsed, err := s.apiKeyRepo.IncrementQuotaUsed(ctx, apiKeyID, cost)
	if err != nil {
		return fmt.Errorf("increment quota used: %w", err)
	}

	// Check if quota is now exhausted and update status if needed
	apiKey, err := s.apiKeyRepo.GetByID(ctx, apiKeyID)
	if err != nil {
		return nil // Don't fail the request, just log
	}

	// If quota is set and now exhausted, update status
	if apiKey.Quota > 0 && newQuotaUsed >= apiKey.Quota {
		apiKey.Status = StatusAPIKeyQuotaExhausted
		// 只写 status：这条位于计费热路径，若整行回写会把刚刚原子递增的
		// quota_used 与限流用量按快照覆盖掉。
		if err := s.apiKeyRepo.Update(ctx, apiKey, APIKeyUpdateFields{Status: true}); err != nil {
			return nil // Don't fail the request
		}
		// Invalidate cache so next request sees the new status
		s.InvalidateAuthCacheForAPIKey(ctx, apiKey)
	}

	return nil
}

// GetRateLimitData returns rate limit usage and window state for an API key.
func (s *APIKeyService) GetRateLimitData(ctx context.Context, id int64) (*APIKeyRateLimitData, error) {
	return s.apiKeyRepo.GetRateLimitData(ctx, id)
}

// UpdateRateLimitUsage atomically increments rate limit usage counters in the DB.
func (s *APIKeyService) UpdateRateLimitUsage(ctx context.Context, apiKeyID int64, cost float64) error {
	if cost <= 0 {
		return nil
	}
	return s.apiKeyRepo.IncrementRateLimitUsage(ctx, apiKeyID, cost)
}

// GetByKeyUncached is used for persistent connection turn admission. HTTP queue
// polls reuse the existing invalidated auth cache; WS gets a fresh DB snapshot.
func (s *APIKeyService) GetByKeyUncached(ctx context.Context, key string) (*APIKey, error) {
	if len(key) == 0 || len(key) > MaxAPIKeyCredentialBytes || !utf8.ValidString(key) {
		return nil, ErrAPIKeyNotFound
	}
	loaded, err := s.lookupAPIKeyForAuth(ctx, key)
	if err != nil {
		return nil, err
	}
	loaded.Key = key
	loaded.EnsureKeyHash()
	s.compileAPIKeyIPRules(loaded)
	return loaded, nil
}

// GetGroupByIDLite loads live lightweight group metadata (status, platform,
// subscription type, multipliers) for persistent connection turn admission
// when the connection is bound to a secondary route group.
func (s *APIKeyService) GetGroupByIDLite(ctx context.Context, id int64) (*Group, error) {
	if s == nil || s.groupRepo == nil || id <= 0 {
		return nil, nil
	}
	return s.groupRepo.GetByIDLite(ctx, id)
}
