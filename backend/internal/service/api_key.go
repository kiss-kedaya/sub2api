package service

import (
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
)

// API Key status constants
const (
	StatusAPIKeyActive         = "active"
	StatusAPIKeyDisabled       = "disabled"
	StatusAPIKeyQuotaExhausted = "quota_exhausted"
	StatusAPIKeyExpired        = "expired"
	// StatusAPIKeyInactive is the value the key API and the console have always
	// used for "switched off" (the update endpoint accepts active|inactive).
	// The gateway risk control uses the same value so an auto-disabled key is
	// indistinguishable from a manually disabled one in the auth path.
	StatusAPIKeyInactive = "inactive"
)

// APIKeyDisabledByScope* records which authority disabled an API key.
// Legacy rows with empty scope ("") fail closed for subsite-owner restore.
const (
	APIKeyDisabledByScopeNone         = ""
	APIKeyDisabledByScopeSubsiteOwner = "subsite_owner"
	APIKeyDisabledByScopeSuperAdmin   = "super_admin"
	APIKeyDisabledByScopePlatformRisk = "platform_risk"
)

// Rate limit window durations
const (
	RateLimitWindow5h = 5 * time.Hour
	RateLimitWindow1d = 24 * time.Hour
	RateLimitWindow7d = 7 * 24 * time.Hour
)

// IsWindowExpired returns true if the window starting at windowStart has exceeded the given duration.
// A nil windowStart is treated as expired — no initialized window means any accumulated usage is stale.
func IsWindowExpired(windowStart *time.Time, duration time.Duration) bool {
	return windowStart == nil || time.Since(*windowStart) >= duration
}

type APIKey struct {
	ID     int64
	UserID int64
	// Key 是明文凭据，只在两种情况下有值：
	//  1. 刚刚创建 / 轮换出来的内存对象（用于当次回执与缓存失效）；
	//  2. 鉴权命中时把请求里带的那份明文回填（认证路径本来就有明文）。
	// 从数据库普通读取（列表、后台视图、删除查询）不再有明文，Key 为空。
	Key string
	// KeyHash 是落库的 sha256 摘要，鉴权只按它查询；从库里读出来一定带值。
	KeyHash string
	// KeyPrefix 是落库的展示前缀（前 8 位），供列表/日志/脱敏展示使用。
	KeyPrefix  string
	Name       string
	GroupID    *int64
	TeamID     *int64
	Team       *APIKeyTeamContext
	TeamMember *APIKeyTeamMemberContext
	// RouteGroupIDs is the ordered smart-routing candidate list. Empty means
	// fall back to GroupID only. Position 1 is also stored in GroupID.
	RouteGroupIDs []int64
	Status        string
	IPWhitelist   []string
	IPBlacklist   []string
	// AutoBlockDatacenterIPs 打开后，后台定时把本密钥最近使用的
	// 机房/代理 IP 追加进 IPBlacklist（只加不删，判定失败放行）。
	AutoBlockDatacenterIPs bool
	// 预编译的 IP 规则，用于认证热路径避免重复 ParseIP/ParseCIDR。
	CompiledIPWhitelist *ip.CompiledIPRules `json:"-"`
	CompiledIPBlacklist *ip.CompiledIPRules `json:"-"`
	LastUsedAt          *time.Time
	LastUsedIP          *string
	CreatedAt           time.Time
	UpdatedAt           time.Time
	KeyRotatedAt        *time.Time
	User                *User
	Group               *Group
	CurrentConcurrency  int
	ConcurrencyLimit    int

	// Non-persisted runtime subsite model-blacklist projections populated by
	// ApplySubsiteRuntimeGroupConstraints for smart-routing keys.
	SubsiteAllGroupsDisabledModels   []string `json:"-"`
	SubsiteAllGroupsModelsFailClosed bool     `json:"-"`
	SubsiteHasAnyModelRestrictions   bool     `json:"-"`

	// Quota fields
	Quota     float64    // Quota limit in USD (0 = unlimited)
	QuotaUsed float64    // Used quota amount
	ExpiresAt *time.Time // Expiration time (nil = never expires)

	// Rate limit fields
	RateLimit5h   float64    // Rate limit in USD per 5h (0 = unlimited)
	RateLimit1d   float64    // Rate limit in USD per 1d (0 = unlimited)
	RateLimit7d   float64    // Rate limit in USD per 7d (0 = unlimited)
	Usage5h       float64    // Used amount in current 5h window
	Usage1d       float64    // Used amount in current 1d window
	Usage7d       float64    // Used amount in current 7d window
	Window5hStart *time.Time // Start of current 5h window
	Window1dStart *time.Time // Start of current 1d window
	Window7dStart *time.Time // Start of current 7d window

	// AnthropicCacheTTLMode 是本密钥对 Anthropic cache_control TTL 注入的覆盖：
	// inherit（跟随管理员全局设置）/ off（不注入）/ 1h / 5m。
	// 仅在请求最终落在 Anthropic 平台分组（含智能路由解析出的 anthropic 目标）时生效。
	AnthropicCacheTTLMode string
	// nil preserves the enabled behavior of keys and auth snapshots created
	// before the per-key tool-injection setting existed.
	DeepSeekToolInjectionEnabled *bool

	// Disable metadata (migration 520): persists who disabled the key and why
	// so subsite owners can only restore keys they themselves disabled and
	// end-users can see a white-label-sanitized disable reason.
	DisabledByScope     string
	DisabledBySubsiteID *int64
	DisableReason       string
	DisabledAt          *time.Time

	// NeedsRotation / RotationReasons 是读时计算字段，不落库。它们来自与充值/
	// 兑换门禁同一份判定（AssessKeyRotation），供 /keys 列表标出待整改的 Key。
	NeedsRotation   bool
	RotationReasons []string
}

// IsDeepSeekToolInjectionEnabled defaults to enabled for existing keys.
func (k *APIKey) IsDeepSeekToolInjectionEnabled() bool {
	return k == nil || k.DeepSeekToolInjectionEnabled == nil || *k.DeepSeekToolInjectionEnabled
}

// AnthropicCacheTTLMode* 是 APIKey.AnthropicCacheTTLMode 的合法取值。
const (
	AnthropicCacheTTLModeInherit = "inherit"
	AnthropicCacheTTLModeOff     = "off"
	AnthropicCacheTTLMode1h      = "1h"
	AnthropicCacheTTLMode5m      = "5m"
)

// NormalizeAnthropicCacheTTLMode 归一化密钥级缓存 TTL 模式，非法值按 inherit 处理。
func NormalizeAnthropicCacheTTLMode(mode string) string {
	switch strings.TrimSpace(strings.ToLower(mode)) {
	case AnthropicCacheTTLModeOff:
		return AnthropicCacheTTLModeOff
	case AnthropicCacheTTLMode1h:
		return AnthropicCacheTTLMode1h
	case AnthropicCacheTTLMode5m:
		return AnthropicCacheTTLMode5m
	default:
		return AnthropicCacheTTLModeInherit
	}
}

// ResolveAnthropicCacheTTLMode 返回本密钥实际生效的 TTL 模式。
// 密钥级设置优先；仅当密钥为 inherit 时才读管理员全局开关。
//
// 设计取舍：密钥级只覆盖「注入与 ttl 取值」，不改写全局开关本身，也不回写设置，
// 因此不会与管理员设置页的全局开关互相污染——两者是覆盖关系而非合并关系。
func (k *APIKey) ResolveAnthropicCacheTTLMode(global1hEnabled bool) string {
	mode := AnthropicCacheTTLModeInherit
	if k != nil {
		mode = NormalizeAnthropicCacheTTLMode(k.AnthropicCacheTTLMode)
	}
	if mode != AnthropicCacheTTLModeInherit {
		return mode
	}
	if global1hEnabled {
		return AnthropicCacheTTLMode1h
	}
	return AnthropicCacheTTLModeOff
}

func (k *APIKey) IsActive() bool {
	return k.Status == StatusActive
}

// EffectiveSubsiteID returns the authoritative subsite ID for this API key's
// caller (Team.SubsiteID for team keys, else User.SubsiteID). Nil means main-site.
func (k *APIKey) EffectiveSubsiteID() *int64 {
	if k == nil {
		return nil
	}
	if k.TeamID != nil && *k.TeamID > 0 {
		if k.Team != nil && k.Team.SubsiteID != nil && *k.Team.SubsiteID > 0 {
			return k.Team.SubsiteID
		}
		return nil
	}
	if k.User != nil && k.User.SubsiteID != nil && *k.User.SubsiteID > 0 {
		return k.User.SubsiteID
	}
	return nil
}

// DisplayPrefix 返回可对外展示的前缀：优先用落库的 key_prefix；内存里只有
// 明文时（创建 / 轮换回执）退化为临时截取。库里没有明文之后，这是列表、
// 后台视图、渠道日志展示「这是哪把 key」的唯一来源。
func (k *APIKey) DisplayPrefix() string {
	if k == nil {
		return ""
	}
	if k.KeyPrefix != "" {
		return k.KeyPrefix
	}
	return APIKeyPrefixFromPlaintext(k.Key)
}

// EnsureKeyHash 在内存对象只有明文时补齐哈希与展示前缀。
// 创建 / 轮换路径必须先调用它，写库时才能保证只落哈希。
func (k *APIKey) EnsureKeyHash() {
	if k == nil || k.Key == "" {
		return
	}
	if k.KeyHash == "" {
		k.KeyHash = HashAPIKeyForScope(k.Key, k.TeamID)
	}
	if k.KeyPrefix == "" {
		k.KeyPrefix = APIKeyPrefixFromPlaintext(k.Key)
	}
}

// HasRateLimits returns true if any rate limit window is configured
func (k *APIKey) HasRateLimits() bool {
	return k.RateLimit5h > 0 || k.RateLimit1d > 0 || k.RateLimit7d > 0
}

// IsExpired checks if the API key has expired
func (k *APIKey) IsExpired() bool {
	if k.ExpiresAt == nil {
		return false
	}
	return time.Now().After(*k.ExpiresAt)
}

// IsQuotaExhausted checks if the API key quota is exhausted
func (k *APIKey) IsQuotaExhausted() bool {
	if k.Quota <= 0 {
		return false // unlimited
	}
	return k.QuotaUsed >= k.Quota
}

// GetQuotaRemaining returns remaining quota (-1 for unlimited)
func (k *APIKey) GetQuotaRemaining() float64 {
	if k.Quota <= 0 {
		return -1 // unlimited
	}
	remaining := k.Quota - k.QuotaUsed
	if remaining < 0 {
		return 0
	}
	return remaining
}

// GetDaysUntilExpiry returns days until expiry (-1 for never expires)
func (k *APIKey) GetDaysUntilExpiry() int {
	if k.ExpiresAt == nil {
		return -1 // never expires
	}
	duration := time.Until(*k.ExpiresAt)
	if duration < 0 {
		return 0
	}
	return int(duration.Hours() / 24)
}

// EffectiveUsage5h returns the 5h window usage, or 0 if the window has expired.
func (k *APIKey) EffectiveUsage5h() float64 {
	if IsWindowExpired(k.Window5hStart, RateLimitWindow5h) {
		return 0
	}
	return k.Usage5h
}

// EffectiveUsage1d returns the 1d window usage, or 0 if the window has expired.
func (k *APIKey) EffectiveUsage1d() float64 {
	if IsWindowExpired(k.Window1dStart, RateLimitWindow1d) {
		return 0
	}
	return k.Usage1d
}

// EffectiveUsage7d returns the 7d window usage, or 0 if the window has expired.
func (k *APIKey) EffectiveUsage7d() float64 {
	if IsWindowExpired(k.Window7dStart, RateLimitWindow7d) {
		return 0
	}
	return k.Usage7d
}

// APIKeyTeamContext carries cached team metadata on a team-scoped API key.
type APIKeyTeamContext struct {
	ID                 int64
	Name               string
	Status             string
	OwnerUserID        int64
	SubsiteID          *int64
	Balance            float64
	DailyLimitUSD      *float64
	DailyUsageUSD      float64
	DailyWindowStart   *time.Time
	MonthlyLimitUSD    *float64
	MonthlyUsageUSD    float64
	MonthlyWindowStart *time.Time
}

// IsActive reports whether the team exists and is active.
func (t *APIKeyTeamContext) IsActive() bool {
	return t != nil && t.ID > 0 && t.Status == TeamStatusActive
}

// EffectiveDailyUsage returns the current 24h team usage, or 0 if expired.
func (t *APIKeyTeamContext) EffectiveDailyUsage() float64 {
	if t == nil || IsWindowExpired(t.DailyWindowStart, RateLimitWindow1d) {
		return 0
	}
	return t.DailyUsageUSD
}

// EffectiveMonthlyUsage returns the current 30d team usage, or 0 if expired.
func (t *APIKeyTeamContext) EffectiveMonthlyUsage() float64 {
	if t == nil || IsWindowExpired(t.MonthlyWindowStart, 30*24*time.Hour) {
		return 0
	}
	return t.MonthlyUsageUSD
}

// IsBudgetExhausted reports whether the team has reached its daily or monthly spend limit.
func (t *APIKeyTeamContext) IsBudgetExhausted() bool {
	if t == nil {
		return false
	}
	if t.DailyLimitUSD != nil && *t.DailyLimitUSD > 0 && t.EffectiveDailyUsage() >= *t.DailyLimitUSD {
		return true
	}
	if t.MonthlyLimitUSD != nil && *t.MonthlyLimitUSD > 0 && t.EffectiveMonthlyUsage() >= *t.MonthlyLimitUSD {
		return true
	}
	return false
}

// APIKeyTeamMemberContext carries cached membership metadata for the creator of a team key.
type APIKeyTeamMemberContext struct {
	ID         int64
	Role       string
	Status     string
	QuotaLimit float64
	QuotaUsed  float64
}

// IsActive reports whether the team membership exists and is active.
func (m *APIKeyTeamMemberContext) IsActive() bool {
	return m != nil && m.ID > 0 && m.Status == TeamMemberStatusActive
}

// IsQuotaExhausted reports whether the member's quota limit (when > 0) is exhausted.
func (m *APIKeyTeamMemberContext) IsQuotaExhausted() bool {
	if m == nil || m.QuotaLimit <= 0 {
		return false
	}
	return m.QuotaUsed >= m.QuotaLimit
}

// APIKeyListFilters holds optional filtering parameters for listing API keys.
type APIKeyListFilters struct {
	Search  string
	Status  string
	GroupID *int64 // nil=不筛选, 0=无分组, >0=指定分组
}
