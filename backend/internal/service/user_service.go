package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	"image"
	"image/color"
	stddraw "image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"log/slog"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"golang.org/x/sync/singleflight"
)

var (
	ErrUserNotFound              = infraerrors.NotFound("USER_NOT_FOUND", "user not found")
	ErrPasswordIncorrect         = infraerrors.BadRequest("PASSWORD_INCORRECT", "current password is incorrect")
	ErrPasswordChangeRateLimited = infraerrors.TooManyRequests("PASSWORD_CHANGE_RATE_LIMITED", "too many password verification attempts, please try again later")
	ErrPasswordVerifyUnavailable = infraerrors.ServiceUnavailable("PASSWORD_VERIFY_UNAVAILABLE", "password verification is temporarily unavailable, please try again later")
	ErrBalanceNegative           = infraerrors.BadRequest("BALANCE_NEGATIVE", "balance cannot be negative")
	ErrInsufficientPerms         = infraerrors.Forbidden("INSUFFICIENT_PERMISSIONS", "insufficient permissions")
	ErrUserSecurityStateChanged  = infraerrors.Conflict("USER_SECURITY_STATE_CHANGED", "user security state changed; refresh and retry")
	ErrNotifyCodeUserRateLimit   = infraerrors.TooManyRequests("NOTIFY_CODE_USER_RATE_LIMIT", "too many verification codes requested, please try again later")
	ErrAvatarInvalid             = infraerrors.BadRequest("AVATAR_INVALID", "avatar must be a valid image data URL or http(s) URL")
	ErrAvatarTooLarge            = infraerrors.BadRequest("AVATAR_TOO_LARGE", "avatar image must be 100KB or smaller")
	ErrAvatarNotImage            = infraerrors.BadRequest("AVATAR_NOT_IMAGE", "avatar content must be an image")
	ErrAvatarUnsupportedType     = infraerrors.BadRequest("AVATAR_UNSUPPORTED_TYPE", "avatar must be a PNG, JPEG or WebP image")
	ErrIdentityProviderInvalid   = infraerrors.BadRequest("IDENTITY_PROVIDER_INVALID", "identity provider is invalid")
	ErrIdentityRedirectInvalid   = infraerrors.BadRequest("IDENTITY_REDIRECT_INVALID", "identity redirect path is invalid")
	ErrIdentityUnbindLastMethod  = infraerrors.Conflict(
		"IDENTITY_UNBIND_LAST_METHOD",
		"bind another sign-in method before unbinding this provider",
	)
)

const (
	maxNotifyEmails          = 3 // Maximum number of notification emails per user
	maxInlineAvatarBytes     = 100 * 1024
	targetAvatarBytes        = 20 * 1024
	maxInlineAvatarDimension = 4096
	maxInlineAvatarPixels    = 16_000_000

	// User-level rate limiting for notify email verification codes
	notifyCodeUserRateLimit  = 5
	notifyCodeUserRateWindow = 10 * time.Minute

	defaultUserIdentityRedirect = "/settings/profile"
	userLastActiveMinTouch      = 10 * time.Minute
	userLastActiveFailBackoff   = 30 * time.Second
)

var (
	avatarScaleSteps   = []float64{1, 0.92, 0.84, 0.76, 0.68, 0.6, 0.52, 0.44, 0.36}
	avatarQualitySteps = []int{88, 80, 72, 64, 56, 48, 40, 32}
)

// allowedUserAvatarContentTypes 是 user_avatars 唯一允许落库的图片类型。
// 明确排除 image/svg+xml：SVG 可以内嵌 <script>/onload，一旦被当图片内联渲染
// 或以后改成 v-html/object/iframe 展示，就是存储型 XSS。GIF/BMP 等同样不收，
// 统一要求 PNG/JPEG/WebP。
var allowedUserAvatarContentTypes = map[string]struct{}{
	"image/png":  {},
	"image/jpeg": {},
	"image/webp": {},
}

// normalizeAvatarContentType 取 MIME 主体并转小写：`Image/SVG+XML; charset=utf-8`
// 与 `image/svg+xml` 必须判定为同一类型，不能靠前缀 image/ 放行。
func normalizeAvatarContentType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if i := strings.IndexByte(value, ';'); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	return value
}

func isAllowedUserAvatarContentType(value string) bool {
	_, ok := allowedUserAvatarContentTypes[normalizeAvatarContentType(value)]
	return ok
}

func avatarMIMEForImageFormat(format string) (string, bool) {
	switch format {
	case "png":
		return "image/png", true
	case "jpeg":
		return "image/jpeg", true
	case "webp":
		return "image/webp", true
	default:
		return "", false
	}
}

// detectUserAvatarImageMIME 用真实字节判断图片类型，防止声明 image/png 但内容
// 是 SVG/HTML 的伪造上传，并在真正解码像素前拦截超大宽高/总像素解压炸弹。
// 只返回白名单内的 MIME。
func detectUserAvatarImageMIME(decoded []byte) (string, error) {
	if len(decoded) == 0 {
		return "", ErrAvatarNotImage
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(decoded))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return "", ErrAvatarNotImage
	}
	contentType, ok := avatarMIMEForImageFormat(format)
	if !ok {
		return "", ErrAvatarUnsupportedType
	}
	if cfg.Width > maxInlineAvatarDimension || cfg.Height > maxInlineAvatarDimension ||
		int64(cfg.Width)*int64(cfg.Height) > maxInlineAvatarPixels {
		return "", ErrAvatarTooLarge
	}
	return contentType, nil
}

// decodeValidatedInlineAvatar 先通过 DecodeConfig 校验白名单格式与像素上限，
// 再做完整 image.Decode 验证，拒绝畸形/截断或头部伪造载荷。
func decodeValidatedInlineAvatar(decoded []byte) (image.Image, string, error) {
	contentType, err := detectUserAvatarImageMIME(decoded)
	if err != nil {
		return nil, "", err
	}
	src, decodedFormat, err := image.Decode(bytes.NewReader(decoded))
	if err != nil || src == nil {
		return nil, "", ErrAvatarInvalid
	}
	decodedMIME, ok := avatarMIMEForImageFormat(decodedFormat)
	if !ok || decodedMIME != contentType {
		return nil, "", ErrAvatarInvalid
	}
	srcBounds := src.Bounds()
	if srcBounds.Empty() || srcBounds.Dx() <= 0 || srcBounds.Dy() <= 0 {
		return nil, "", ErrAvatarInvalid
	}
	if srcBounds.Dx() > maxInlineAvatarDimension || srcBounds.Dy() > maxInlineAvatarDimension ||
		int64(srcBounds.Dx())*int64(srcBounds.Dy()) > maxInlineAvatarPixels {
		return nil, "", ErrAvatarTooLarge
	}
	return src, contentType, nil
}

// isSupportedStoredUserAvatar 判断库里读出的头像还能不能回给前端。
// 存量行可能是 image/svg+xml 的 data URL，读取时降级为默认头像而不是 500。
func isSupportedStoredUserAvatar(avatar *UserAvatar) bool {
	if avatar == nil {
		return false
	}
	rawURL := strings.TrimSpace(avatar.URL)
	if rawURL == "" {
		return false
	}
	contentType := normalizeAvatarContentType(avatar.ContentType)
	if contentType != "" && !isAllowedUserAvatarContentType(contentType) {
		return false
	}
	lowerURL := strings.ToLower(rawURL)
	if strings.HasPrefix(lowerURL, "data:") {
		media, _, ok := strings.Cut(strings.TrimPrefix(lowerURL, "data:"), ",")
		if !ok {
			return false
		}
		mime := normalizeAvatarContentType(media)
		if !isAllowedUserAvatarContentType(mime) {
			return false
		}
		return contentType == "" || contentType == mime
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed == nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return false
	}
	// 远端头像即使不给 MIME，*.svg 也按 SVG 处理（SVG 能内嵌脚本）。
	path := strings.ToLower(strings.TrimSpace(parsed.Path))
	return !strings.HasSuffix(path, ".svg") && !strings.HasSuffix(path, ".svgz")
}

// UserListFilters contains all filter options for listing users
type UserListFilters struct {
	Status          string // User status filter
	ExcludeDisabled bool   // Exclude disabled users (users.status <> 'disabled')
	Role            string // User role filter
	Search          string // Search in email, username
	GroupName       string // Filter by allowed group name (fuzzy match)
	// APIKeyGroupID filters users who own at least one non-soft-deleted API key
	// bound to this group (api_keys.group_id). 0 = no filter. Covers all three
	// group types since it matches the key's group directly, not allowed_groups.
	APIKeyGroupID int64
	Attributes    map[int64]string // Custom attribute filters: attributeID -> value
	// IncludeSubscriptions controls whether ListWithFilters should load active subscriptions.
	// For large datasets this can be expensive; admin list pages should enable it on demand.
	// nil means not specified (default: load subscriptions for backward compatibility).
	IncludeSubscriptions *bool
	// IncludeAllowedGroups controls loading the user_allowed_groups association.
	// Admin list pages that hide the group column can skip this per-page query.
	IncludeAllowedGroups *bool
	// IncludeLastUsedAt controls the per-page MAX(usage_logs.created_at) lookup.
	// nil keeps the historical behaviour (load it); admin list pages hide the
	// column by default and can skip this indexed-but-still-extra query.
	IncludeLastUsedAt *bool
	// IncludeDeleted 为 true 时绕过软删除过滤，返回含已删除（deleted_at 非空）的用户。
	// 仅供 /admin/usage 的 SearchUsers 端点使用，其他列表调用方不要设置。
	IncludeDeleted bool
}

// UserUpdateFields 声明 UserRepository.Update 允许写回的列。
//
// 未声明的列保持数据库当前值，不会被调用方手里的快照覆盖。用户行上有多条
// 不经过 Update 的原子写入路径（DeductBalance/UpdateBalance 扣加余额、
// UpdateConcurrency、BatchUpdateLimits、UpdateUserLastActiveAt 等），
// status/role 也可能被其他流程并发改写。若 Update 无条件整行回写，
// 一次"读-改-写"就会静默回滚这些并发结果（lost update），
// 因此每个调用方必须显式声明它真正要改的列。
//
// 注意这里没有 balance / total_recharged：余额只能经由 AdjustBalance、
// SetBalance、UpdateBalance、DeductBalance 等原子接口修改，Update 永远不碰它们。
type UserUpdateFields struct {
	Email        bool
	Username     bool
	Notes        bool
	PasswordHash bool
	Role         bool
	Status       bool
	Concurrency  bool
	RPMLimit     bool
	SignupSource bool
	LastLoginAt  bool
	LastActiveAt bool
	// BalanceNotifySettings 覆盖 balance_notify_enabled / _threshold_type / _threshold。
	BalanceNotifySettings bool
	// BalanceNotifyExtraEmails 与上一项分开，避免"改通知阈值"覆盖并发的"加通知邮箱"。
	BalanceNotifyExtraEmails bool
	// BalanceNotifyPrimaryEmailDisabled controls the account-bound notification email.
	BalanceNotifyPrimaryEmailDisabled bool
	// AllowedGroups 为 true 时才同步 user_allowed_groups 关联表。
	AllowedGroups bool
	// RestrictPublicGroups 覆盖 restrict_public_groups 列。
	RestrictPublicGroups bool
	// ExpectedRole is an atomic write precondition, not a persisted field.
	ExpectedRole string
}

// TotpRoleConditionalDisabler binds the write to both the verified role and
// secret, preventing delayed verification from disabling a new authenticator.
type TotpRoleConditionalDisabler interface {
	DisableTotpWithExpectedRole(ctx context.Context, userID int64, expectedRole string, expectedSecret *string) error
}

// TotpAtomicBinder commits the secret and enabled state together, only while
// the account is active, not deleted, and has no enabled authenticator.
type TotpAtomicBinder interface {
	BindTotpIfDisabled(ctx context.Context, userID int64, encryptedSecret string) error
}

// BalanceChange 记录一次余额变更前后的值。
type BalanceChange struct {
	Old float64
	New float64
}

// IsEmpty 报告该次 Update 是否不写任何列（此时仓储直接返回，不产生写操作）。
func (f UserUpdateFields) IsEmpty() bool {
	f.ExpectedRole = ""
	return f == UserUpdateFields{}
}

type UserRepository interface {
	Create(ctx context.Context, user *User) error
	// CreateWithEmailAliasGuard 创建用户，并在邮箱唯一性锁内复查"收件箱身份"是否已被占用
	// （+别名 / Gmail 点号 / FQDN 根点变体，见 NormalizeEmailForAliasDedup），
	// 冲突时返回 ErrEmailExists。仅注册路径使用：同一收件箱的多个别名变体并发注册时，
	// 服务层的前置查重会同时通过，必须由这里串行化兜底。管理员建号仍走 Create，不受限制。
	CreateWithEmailAliasGuard(ctx context.Context, user *User) error
	GetByID(ctx context.Context, id int64) (*User, error)
	// GetByIDIncludeDeleted 绕过软删除过滤按 ID 取用户（含已删）。仅供管理员审计/usage 点击使用。
	GetByIDIncludeDeleted(ctx context.Context, id int64) (*User, error)
	GetByEmail(ctx context.Context, email string) (*User, error)
	GetFirstAdmin(ctx context.Context) (*User, error)
	// Update 只写 fields 中显式声明的列，其余列保持库中当前值。
	Update(ctx context.Context, user *User, fields UserUpdateFields) error
	Delete(ctx context.Context, id int64) error
	GetUserAvatar(ctx context.Context, userID int64) (*UserAvatar, error)
	UpsertUserAvatar(ctx context.Context, userID int64, input UpsertUserAvatarInput) (*UserAvatar, error)
	DeleteUserAvatar(ctx context.Context, userID int64) error

	List(ctx context.Context, params pagination.PaginationParams) ([]User, *pagination.PaginationResult, error)
	ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters UserListFilters) ([]User, *pagination.PaginationResult, error)
	GetLatestUsedAtByUserIDs(ctx context.Context, userIDs []int64) (map[int64]*time.Time, error)
	GetLatestUsedAtByUserID(ctx context.Context, userID int64) (*time.Time, error)
	UpdateUserLastActiveAt(ctx context.Context, userID int64, activeAt time.Time) error

	UpdateBalance(ctx context.Context, id int64, amount float64) error
	DeductBalance(ctx context.Context, id int64, amount float64) error
	// AdjustBalance 原子地把 delta 累加到余额上，并返回变更前后的值。结果为负时
	// 拒绝写入并返回 ErrBalanceNegative。管理员的加/扣款必须走这里而不是
	// "读余额→算新值→整行写回"，否则并发的计费扣款会被旧快照抹掉。
	AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error)
	// SetBalance 原子地把余额置为 value（value 必须 >= 0），返回变更前后的值。
	SetBalance(ctx context.Context, id int64, value float64) (BalanceChange, error)
	UpdateConcurrency(ctx context.Context, id int64, amount int) error
	BatchSetConcurrency(ctx context.Context, userIDs []int64, value int) (int, error)
	BatchAddConcurrency(ctx context.Context, userIDs []int64, delta int) (int, error)
	BatchUpdateLimits(ctx context.Context, userIDs []int64, concurrency, rpmLimit *int) (int, error)
	ExistsByEmail(ctx context.Context, email string) (bool, error)
	// ExistsByEmailAlias 判断是否已有账号与该邮箱指向同一收件箱（+别名 / Gmail 点号 /
	// FQDN 根点变体，见 NormalizeEmailForAliasDedup）。用于注册与发送验证码前的查重。
	ExistsByEmailAlias(ctx context.Context, email string) (bool, error)
	RemoveGroupFromAllowedGroups(ctx context.Context, groupID int64) (int64, error)
	// AddGroupToAllowedGroups 将指定分组增量添加到用户的 allowed_groups（幂等，冲突忽略）
	AddGroupToAllowedGroups(ctx context.Context, userID int64, groupID int64) error
	// RemoveGroupFromUserAllowedGroups 移除单个用户的指定分组权限
	RemoveGroupFromUserAllowedGroups(ctx context.Context, userID int64, groupID int64) error
	ListUserAuthIdentities(ctx context.Context, userID int64) ([]UserAuthIdentityRecord, error)
	UnbindUserAuthProvider(ctx context.Context, userID int64, provider string) error

	// TOTP 双因素认证
	UpdateTotpSecret(ctx context.Context, userID int64, encryptedSecret *string) error
	EnableTotp(ctx context.Context, userID int64) error
	DisableTotp(ctx context.Context, userID int64) error
}

// RegistrationEmailDomainRepository 是生产用户仓储为非白名单域名单账户兜底策略提供的可选能力。
// 它独立于 UserRepository，避免无关测试桩和服务消费者实现注册专用方法。
type RegistrationEmailDomainRepository interface {
	CountUsersByEmailDomain(ctx context.Context, domain string) (int, error)
	CreateWithEmailAliasGuardAndDomainLimit(ctx context.Context, user *User, domain string) error
}

// RedeemUserAdjustmentRepository provides the atomic, floor-at-zero updates
// used by negative-value redeem codes. It is intentionally narrower than
// UserRepository because normal usage billing is allowed to overdraw.
type RedeemUserAdjustmentRepository interface {
	ApplyRedeemBalanceAdjustment(ctx context.Context, id int64, delta float64) error
	ApplyRedeemConcurrencyAdjustment(ctx context.Context, id int64, delta int) error
}

type UserAuthIdentityRecord struct {
	ProviderType    string
	ProviderKey     string
	ProviderSubject string
	// ProviderSubjectPrefix 是落库的展示前缀；过渡期明文列仍在时可用于兼容，
	// 明文列清空后它是唯一的可展示线索。
	ProviderSubjectPrefix string
	VerifiedAt            *time.Time
	Issuer                *string
	Metadata              map[string]any
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

type UserIdentitySummary struct {
	Provider      string     `json:"provider"`
	Bound         bool       `json:"bound"`
	BoundCount    int        `json:"bound_count"`
	DisplayName   string     `json:"display_name,omitempty"`
	AvatarURL     string     `json:"-"`
	SubjectHint   string     `json:"subject_hint,omitempty"`
	ProviderKey   string     `json:"provider_key,omitempty"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	BindStartPath string     `json:"bind_start_path,omitempty"`
	CanBind       bool       `json:"can_bind"`
	CanUnbind     bool       `json:"can_unbind"`
	NoteKey       string     `json:"note_key,omitempty"`
	Note          string     `json:"note,omitempty"`
}

type UserIdentitySummarySet struct {
	Email    UserIdentitySummary `json:"email"`
	GitHub   UserIdentitySummary `json:"github"`
	Google   UserIdentitySummary `json:"google"`
	LinuxDo  UserIdentitySummary `json:"linuxdo"`
	OIDC     UserIdentitySummary `json:"oidc"`
	WeChat   UserIdentitySummary `json:"wechat"`
	DingTalk UserIdentitySummary `json:"dingtalk"`
}

type StartUserIdentityBindingRequest struct {
	Provider   string
	RedirectTo string
}

type StartUserIdentityBindingResult struct {
	Provider           string `json:"provider"`
	AuthorizeURL       string `json:"authorize_url"`
	Method             string `json:"method"`
	UseBrowserRedirect bool   `json:"use_browser_redirect"`
}

const (
	userIdentityNoteEmailManagedFromProfile = "profile.authBindings.notes.emailManagedFromProfile"
	userIdentityNoteCanUnbind               = "profile.authBindings.notes.canUnbind"
	userIdentityNoteBindAnotherBeforeUnbind = "profile.authBindings.notes.bindAnotherBeforeUnbind"
)

// UpdateProfileRequest 更新用户资料请求
type UpdateProfileRequest struct {
	Email                      *string  `json:"email"`
	Username                   *string  `json:"username"`
	AvatarURL                  *string  `json:"avatar_url"`
	Concurrency                *int     `json:"concurrency"`
	BalanceNotifyEnabled       *bool    `json:"balance_notify_enabled"`
	BalanceNotifyThreshold     *float64 `json:"balance_notify_threshold"`
	BalanceNotifyThresholdType *string  `json:"balance_notify_threshold_type"`
}

type UserAvatar struct {
	StorageProvider string
	StorageKey      string
	URL             string
	ContentType     string
	ByteSize        int
	SHA256          string
}

type UpsertUserAvatarInput struct {
	StorageProvider string
	StorageKey      string
	URL             string
	ContentType     string
	ByteSize        int
	SHA256          string
}

type userProfileIdentityTxRunner interface {
	WithUserProfileIdentityTx(ctx context.Context, fn func(txCtx context.Context) error) error
}

// ChangePasswordRequest 修改密码请求
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// BalanceNotifyNoEmailCacheInvalidator clears a user's process-local negative
// email-recipient cache entry in BalanceNotifyService when notification emails
// are added, verified, toggled, or updated.
type BalanceNotifyNoEmailCacheInvalidator interface {
	InvalidateUserNoEmailCache(userID int64)
}

const userLastActiveTouchL1MaxEntries = 16384

// UserService 用户服务
type UserService struct {
	userRepo                UserRepository
	settingRepo             SettingRepository
	subsiteSecurityReader   SubsiteSecurityReader
	authCacheInvalidator    APIKeyAuthCacheInvalidator
	billingCache            BillingCache
	noEmailCacheInvalidator BalanceNotifyNoEmailCacheInvalidator
	passwordLimiter         APIKeyPasswordAttemptLimiter
	lastActiveTouchL1       sync.Map
	lastActiveTouchL1Ops    atomic.Uint64
	lastActiveTouchL1Mu     sync.Mutex
	lastActiveTouchSF       singleflight.Group
	asyncLastActiveTouch    gatewayAsyncWritePool
}

func (s *UserService) storeLastActiveTouchL1(userID int64, nextAllowedAt, now time.Time) {
	s.lastActiveTouchL1.Store(userID, nextAllowedAt)
	if s.lastActiveTouchL1Ops.Add(1)&1023 == 0 {
		s.pruneLastActiveTouchL1(now)
	}
}

func (s *UserService) pruneLastActiveTouchL1(now time.Time) {
	if !s.lastActiveTouchL1Mu.TryLock() {
		return
	}
	defer s.lastActiveTouchL1Mu.Unlock()
	kept := 0
	s.lastActiveTouchL1.Range(func(k, v any) bool {
		exp, ok := v.(time.Time)
		if !ok || !now.Before(exp) {
			s.lastActiveTouchL1.Delete(k)
			return true
		}
		kept++
		if kept > userLastActiveTouchL1MaxEntries {
			s.lastActiveTouchL1.Delete(k)
		}
		return true
	})
}

// SetBalanceNotifyNoEmailCacheInvalidator attaches the negative email-recipient
// cache invalidator so newly added, verified, or re-enabled notification emails
// take effect immediately on this instance.
func (s *UserService) SetBalanceNotifyNoEmailCacheInvalidator(inv BalanceNotifyNoEmailCacheInvalidator) {
	if s == nil {
		return
	}
	s.noEmailCacheInvalidator = inv
}

// SetSubsiteSecurityReader attaches the authoritative subsite security config
// reader so identity binding summaries respect tenant-scoped OAuth settings.
func (s *UserService) SetSubsiteSecurityReader(reader SubsiteSecurityReader) {
	if s == nil {
		return
	}
	s.subsiteSecurityReader = reader
}

// SetPasswordAttemptLimiter attaches an isolated per-user password-change attempt
// limiter (password_change:verify:user:) for current-password verification.
func (s *UserService) SetPasswordAttemptLimiter(limiter APIKeyPasswordAttemptLimiter) {
	if s == nil {
		return
	}
	s.passwordLimiter = limiter
}

// verifyPasswordWithAttemptBudget enforces per-user password verification rate
// limiting with fail-closed semantics when the backing limiter store is unavailable.
func verifyPasswordWithAttemptBudget(
	ctx context.Context,
	limiter APIKeyPasswordAttemptLimiter,
	userID int64,
	password string,
	verify func() bool,
) error {
	if password == "" {
		return ErrPasswordIncorrect
	}
	if limiter != nil {
		allowed, retryAfter, err := limiter.Check(ctx, userID)
		if err != nil {
			return ErrPasswordVerifyUnavailable
		}
		if !allowed {
			if retryAfter <= 0 {
				retryAfter = time.Minute
			}
			seconds := int64(retryAfter / time.Second)
			if retryAfter%time.Second > 0 {
				seconds++
			}
			return ErrPasswordChangeRateLimited.WithMetadata(map[string]string{"retry_after": strconv.FormatInt(seconds, 10)})
		}
	}
	if !verify() {
		return ErrPasswordIncorrect
	}
	if limiter != nil {
		limiter.Reset(ctx, userID)
	}
	return nil
}

// EnableAsyncLastActiveTouch offloads best-effort users.last_active_at updates
// onto a bounded worker pool so cross-region PostgreSQL RTTs do not stall
// authenticated console API requests.
func (s *UserService) EnableAsyncLastActiveTouch() {
	if s == nil {
		return
	}
	s.asyncLastActiveTouch.Enable(16, 2048)
}

// StopAsyncLastActiveTouch drains queued last_active_at updates on shutdown.
func (s *UserService) StopAsyncLastActiveTouch(ctx context.Context) {
	if s == nil {
		return
	}
	s.asyncLastActiveTouch.Stop(ctx)
}

// NewUserService 创建用户服务实例
func NewUserService(userRepo UserRepository, settingRepo SettingRepository, authCacheInvalidator APIKeyAuthCacheInvalidator, billingCache BillingCache) *UserService {
	return &UserService{
		userRepo:             userRepo,
		settingRepo:          settingRepo,
		authCacheInvalidator: authCacheInvalidator,
		billingCache:         billingCache,
	}
}

// GetFirstAdmin 获取首个管理员用户（用于 Admin API Key 认证）
func (s *UserService) GetFirstAdmin(ctx context.Context) (*User, error) {
	admin, err := s.userRepo.GetFirstAdmin(ctx)
	if err != nil {
		return nil, fmt.Errorf("get first admin: %w", err)
	}
	return admin, nil
}

// GetProfile 获取用户资料
func (s *UserService) GetProfile(ctx context.Context, userID int64) (*User, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	normalizeLoadedUserTokenVersion(user)
	if err := s.hydrateUserAvatar(ctx, user); err != nil {
		return nil, fmt.Errorf("get user avatar: %w", err)
	}
	return user, nil
}

func (s *UserService) GetProfileIdentitySummaries(ctx context.Context, userID int64, user *User) (UserIdentitySummarySet, error) {
	if user == nil {
		var err error
		user, err = s.userRepo.GetByID(ctx, userID)
		if err != nil {
			return UserIdentitySummarySet{}, fmt.Errorf("get user: %w", err)
		}
	}

	records, err := s.listUserAuthIdentities(ctx, userID)
	if err != nil {
		return UserIdentitySummarySet{}, err
	}

	summaries := UserIdentitySummarySet{
		Email:    s.buildEmailIdentitySummary(user, records),
		GitHub:   s.buildProviderIdentitySummary("github", user, records),
		Google:   s.buildProviderIdentitySummary("google", user, records),
		LinuxDo:  s.buildProviderIdentitySummary("linuxdo", user, records),
		OIDC:     s.buildProviderIdentitySummary("oidc", user, records),
		WeChat:   s.buildProviderIdentitySummary("wechat", user, records),
		DingTalk: s.buildProviderIdentitySummary("dingtalk", user, records),
	}

	s.applyExplicitProviderAvailability(ctx, &summaries)
	return summaries, nil
}

func (s *UserService) applyExplicitProviderAvailability(ctx context.Context, summaries *UserIdentitySummarySet) {
	if s == nil || summaries == nil {
		return
	}

	if tenant, hasTenant := SubsiteTenantFromContext(ctx); hasTenant && tenant != nil && tenant.IsActive() {
		s.applySubsiteProviderAvailability(ctx, tenant.ID, summaries)
		return
	}

	if s.settingRepo == nil {
		return
	}

	settings, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyLinuxDoConnectEnabled,
		SettingKeyOIDCConnectEnabled,
		SettingKeyWeChatConnectEnabled,
		SettingKeyWeChatConnectOpenEnabled,
		SettingKeyWeChatConnectMPEnabled,
		SettingKeyWeChatConnectMobileEnabled,
		SettingKeyWeChatConnectMode,
		SettingKeyDingTalkConnectEnabled,
		SettingKeyGitHubOAuthEnabled,
		SettingKeyGoogleOAuthEnabled,
	})
	if err != nil {
		return
	}

	if raw, ok := settings[SettingKeyGitHubOAuthEnabled]; ok && strings.TrimSpace(raw) != "" && raw != "true" {
		disableIdentityBindAction(&summaries.GitHub)
	}
	if raw, ok := settings[SettingKeyGoogleOAuthEnabled]; ok && strings.TrimSpace(raw) != "" && raw != "true" {
		disableIdentityBindAction(&summaries.Google)
	}
	if raw, ok := settings[SettingKeyLinuxDoConnectEnabled]; ok && strings.TrimSpace(raw) != "" && raw != "true" {
		disableIdentityBindAction(&summaries.LinuxDo)
	}
	if raw, ok := settings[SettingKeyDingTalkConnectEnabled]; ok && strings.TrimSpace(raw) != "" && raw != "true" {
		disableIdentityBindAction(&summaries.DingTalk)
	}
	if raw, ok := settings[SettingKeyOIDCConnectEnabled]; ok && strings.TrimSpace(raw) != "" && raw != "true" {
		disableIdentityBindAction(&summaries.OIDC)
	}
	if raw, ok := settings[SettingKeyWeChatConnectEnabled]; ok && strings.TrimSpace(raw) != "" {
		if raw != "true" {
			disableIdentityBindAction(&summaries.WeChat)
			return
		}
		openEnabled, mpEnabled, _ := parseWeChatConnectCapabilitySettings(settings, true, settings[SettingKeyWeChatConnectMode])
		if !openEnabled && !mpEnabled {
			disableIdentityBindAction(&summaries.WeChat)
		}
	}
}

func (s *UserService) applySubsiteProviderAvailability(ctx context.Context, subsiteID int64, summaries *UserIdentitySummarySet) {
	disableAll := func() {
		disableIdentityBindAction(&summaries.GitHub)
		disableIdentityBindAction(&summaries.Google)
		disableIdentityBindAction(&summaries.LinuxDo)
		disableIdentityBindAction(&summaries.DingTalk)
		disableIdentityBindAction(&summaries.OIDC)
		disableIdentityBindAction(&summaries.WeChat)
	}
	if s.subsiteSecurityReader == nil || subsiteID <= 0 {
		disableAll()
		return
	}
	sec, err := s.subsiteSecurityReader.GetPublicSecurity(ctx, subsiteID)
	if err != nil || sec == nil || sec.AdminDisabledOAuth {
		disableAll()
		return
	}

	var platformSettings map[string]string
	platformLoaded := false
	loadPlatformSettings := func() map[string]string {
		if platformLoaded {
			return platformSettings
		}
		platformLoaded = true
		if s.settingRepo == nil {
			return nil
		}
		loaded, loadErr := s.settingRepo.GetMultiple(ctx, []string{
			SettingKeyLinuxDoConnectEnabled,
			SettingKeyOIDCConnectEnabled,
			SettingKeyWeChatConnectEnabled,
			SettingKeyWeChatConnectOpenEnabled,
			SettingKeyWeChatConnectMPEnabled,
			SettingKeyWeChatConnectMobileEnabled,
			SettingKeyWeChatConnectMode,
			SettingKeyDingTalkConnectEnabled,
			SettingKeyGitHubOAuthEnabled,
			SettingKeyGoogleOAuthEnabled,
		})
		if loadErr != nil {
			return nil
		}
		platformSettings = loaded
		return platformSettings
	}
	isPlatformExplicitlyDisabled := func(provider string) bool {
		settings := loadPlatformSettings()
		if settings == nil {
			return false
		}
		switch provider {
		case SubsiteOAuthProviderGitHub:
			raw, ok := settings[SettingKeyGitHubOAuthEnabled]
			return ok && strings.TrimSpace(raw) != "" && raw != "true"
		case SubsiteOAuthProviderGoogle:
			raw, ok := settings[SettingKeyGoogleOAuthEnabled]
			return ok && strings.TrimSpace(raw) != "" && raw != "true"
		case SubsiteOAuthProviderLinuxDo:
			raw, ok := settings[SettingKeyLinuxDoConnectEnabled]
			return ok && strings.TrimSpace(raw) != "" && raw != "true"
		case SubsiteOAuthProviderDingTalk:
			raw, ok := settings[SettingKeyDingTalkConnectEnabled]
			return ok && strings.TrimSpace(raw) != "" && raw != "true"
		case SubsiteOAuthProviderOIDC:
			raw, ok := settings[SettingKeyOIDCConnectEnabled]
			return ok && strings.TrimSpace(raw) != "" && raw != "true"
		case SubsiteOAuthProviderWeChat:
			raw, ok := settings[SettingKeyWeChatConnectEnabled]
			if !ok || strings.TrimSpace(raw) == "" {
				return false
			}
			if raw != "true" {
				return true
			}
			openEnabled, mpEnabled, _ := parseWeChatConnectCapabilitySettings(settings, true, settings[SettingKeyWeChatConnectMode])
			return !openEnabled && !mpEnabled
		default:
			return true
		}
	}

	providers := []struct {
		key     string
		summary *UserIdentitySummary
	}{
		{SubsiteOAuthProviderGitHub, &summaries.GitHub},
		{SubsiteOAuthProviderGoogle, &summaries.Google},
		{SubsiteOAuthProviderLinuxDo, &summaries.LinuxDo},
		{SubsiteOAuthProviderDingTalk, &summaries.DingTalk},
		{SubsiteOAuthProviderOIDC, &summaries.OIDC},
		{SubsiteOAuthProviderWeChat, &summaries.WeChat},
	}
	for _, entry := range providers {
		po, exists := sec.OAuthProviders[entry.key]
		if !exists {
			disableIdentityBindAction(entry.summary)
			continue
		}
		switch normalizeSubsiteOAuthMode(po.Mode) {
		case SubsiteOAuthModeCustom:
			ready := po.Ready
			if entry.key == SubsiteOAuthProviderWeChat {
				ready = po.Ready && (po.OpenEnabled || po.MPEnabled)
			}
			if !ready {
				disableIdentityBindAction(entry.summary)
			}
		case SubsiteOAuthModeInheritPlatform:
			if isPlatformExplicitlyDisabled(entry.key) {
				disableIdentityBindAction(entry.summary)
			}
		default:
			disableIdentityBindAction(entry.summary)
		}
	}
}

func disableIdentityBindAction(summary *UserIdentitySummary) {
	if summary == nil || summary.Bound {
		return
	}
	summary.CanBind = false
	summary.BindStartPath = ""
}

func (s *UserService) PrepareIdentityBindingStart(_ context.Context, req StartUserIdentityBindingRequest) (*StartUserIdentityBindingResult, error) {
	provider := normalizeUserIdentityProvider(req.Provider)
	if provider == "" {
		return nil, ErrIdentityProviderInvalid
	}

	authorizeURL, err := buildUserIdentityBindAuthorizeURL(provider, req.RedirectTo)
	if err != nil {
		return nil, err
	}

	return &StartUserIdentityBindingResult{
		Provider:           provider,
		AuthorizeURL:       authorizeURL,
		Method:             "GET",
		UseBrowserRedirect: true,
	}, nil
}

func (s *UserService) UnbindUserAuthProvider(ctx context.Context, userID int64, provider string) (*User, error) {
	user, _, err := s.UnbindUserAuthProviderWithResult(ctx, userID, provider)
	return user, err
}

func (s *UserService) UnbindUserAuthProviderWithResult(ctx context.Context, userID int64, provider string) (*User, bool, error) {
	provider = normalizeUserIdentityProvider(provider)
	if provider == "" || provider == "email" {
		return nil, false, ErrIdentityProviderInvalid
	}

	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, false, fmt.Errorf("get user: %w", err)
	}

	records, err := s.listUserAuthIdentities(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	if len(filterUserAuthIdentities(records, provider)) == 0 {
		return user, false, nil
	}
	if !s.canUnbindProvider(provider, user, records) {
		return nil, false, ErrIdentityUnbindLastMethod
	}

	if err := s.userRepo.UnbindUserAuthProvider(ctx, userID, provider); err != nil {
		return nil, false, err
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}

	updatedUser, err := s.GetProfile(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	return updatedUser, true, nil
}

// UpdateProfile 更新用户资料
func (s *UserService) UpdateProfile(ctx context.Context, userID int64, req UpdateProfileRequest) (*User, error) {
	if txRunner, ok := s.userRepo.(userProfileIdentityTxRunner); ok {
		var (
			updated             *User
			invalidateAuthCache bool
		)
		if err := txRunner.WithUserProfileIdentityTx(ctx, func(txCtx context.Context) error {
			var err error
			updated, invalidateAuthCache, err = s.updateProfile(txCtx, userID, req)
			return err
		}); err != nil {
			return nil, err
		}
		if s.authCacheInvalidator != nil && updated != nil && invalidateAuthCache {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
		}
		if req.Email != nil && s.noEmailCacheInvalidator != nil {
			s.noEmailCacheInvalidator.InvalidateUserNoEmailCache(userID)
		}
		return updated, nil
	}

	updated, invalidateAuthCache, err := s.updateProfile(ctx, userID, req)
	if err != nil {
		return nil, err
	}
	if s.authCacheInvalidator != nil && invalidateAuthCache {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	if req.Email != nil && s.noEmailCacheInvalidator != nil {
		s.noEmailCacheInvalidator.InvalidateUserNoEmailCache(userID)
	}
	return updated, nil
}

func (s *UserService) updateProfile(ctx context.Context, userID int64, req UpdateProfileRequest) (*User, bool, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, false, fmt.Errorf("get user: %w", err)
	}
	oldConcurrency := user.Concurrency

	// fields 只登记本次请求真正带上的字段。余额、状态等列不由这里回写，
	// 否则并发的扣费与状态变更会被这份快照回滚。
	var fields UserUpdateFields

	// 更新字段
	if req.Email != nil {
		email := strings.TrimSpace(*req.Email)
		// 邮箱变更同样受注册邮箱结构约束，防止绕开注册校验写入超长/特殊字符地址。
		if err := ValidateRegistrationEmailFormat(email); err != nil {
			return nil, false, err
		}
		// 检查新邮箱是否已被使用
		exists, err := s.userRepo.ExistsByEmail(ctx, email)
		if err != nil {
			return nil, false, fmt.Errorf("check email exists: %w", err)
		}
		if exists && email != user.Email {
			return nil, false, ErrEmailExists
		}
		user.Email = email
		fields.Email = true
	}

	if req.Username != nil {
		// 用户名是首个存储型 XSS 的入口（PUT /api/v1/user）：非登录字段，入库前先按
		// 统一规则清洗成纯文本，再收紧字符集并限长；与当前值相同（存量脏数据回填）
		// 或清空时不校验，避免历史用户被卡住，但清洗后的值仍会覆盖脏数据。
		username, err := sanitizeUsernameInput(*req.Username, user.Username)
		if err != nil {
			return nil, false, err
		}
		if username != "" && username != user.Username {
			if err := ValidateUsername(username); err != nil {
				return nil, false, err
			}
		}
		user.Username = username
		fields.Username = true
	}

	if req.AvatarURL != nil {
		avatar, err := s.SetAvatar(ctx, userID, *req.AvatarURL)
		if err != nil {
			return nil, false, err
		}
		applyUserAvatar(user, avatar)
	}

	if req.Concurrency != nil {
		user.Concurrency = *req.Concurrency
		fields.Concurrency = true
	}

	if req.BalanceNotifyEnabled != nil {
		user.BalanceNotifyEnabled = *req.BalanceNotifyEnabled
		fields.BalanceNotifySettings = true
	}
	if req.BalanceNotifyThresholdType != nil {
		normalized := strings.ToLower(strings.TrimSpace(*req.BalanceNotifyThresholdType))
		if normalized == "" {
			normalized = thresholdTypeFixed
		}
		if normalized != thresholdTypeFixed && normalized != thresholdTypePercentage {
			return nil, false, infraerrors.BadRequest("INVALID_BALANCE_THRESHOLD_TYPE", "Balance notify threshold type must be 'fixed' or 'percentage'")
		}
		user.BalanceNotifyThresholdType = normalized
		fields.BalanceNotifySettings = true
	}
	if req.BalanceNotifyThreshold != nil {
		if err := ValidateBalanceLowNotifyThreshold(*req.BalanceNotifyThreshold); err != nil {
			return nil, false, err
		}
		if *req.BalanceNotifyThreshold == 0 {
			user.BalanceNotifyThreshold = nil // clear to system default
		} else {
			v := *req.BalanceNotifyThreshold
			user.BalanceNotifyThreshold = &v
		}
		fields.BalanceNotifySettings = true
	}
	if fields.BalanceNotifySettings && normalizeUserThresholdType(user.BalanceNotifyThresholdType) == thresholdTypePercentage &&
		user.BalanceNotifyThreshold != nil && *user.BalanceNotifyThreshold > 100 {
		return nil, false, infraerrors.BadRequest("INVALID_BALANCE_THRESHOLD", "Percentage balance notify threshold must be between 0 and 100")
	}

	if err := s.userRepo.Update(ctx, user, fields); err != nil {
		return nil, false, fmt.Errorf("update user: %w", err)
	}

	invalidateAuthCache := user.Concurrency != oldConcurrency || fields.BalanceNotifySettings
	return user, invalidateAuthCache, nil
}

func (s *UserService) SetAvatar(ctx context.Context, userID int64, raw string) (*UserAvatar, error) {
	avatarValue := strings.TrimSpace(raw)
	if avatarValue == "" {
		if err := s.userRepo.DeleteUserAvatar(ctx, userID); err != nil {
			return nil, fmt.Errorf("delete avatar: %w", err)
		}
		return nil, nil
	}

	avatarInput, err := normalizeUserAvatarInput(avatarValue)
	if err != nil {
		return nil, err
	}

	avatar, err := s.userRepo.UpsertUserAvatar(ctx, userID, avatarInput)
	if err != nil {
		return nil, fmt.Errorf("upsert avatar: %w", err)
	}
	return avatar, nil
}

func applyUserAvatar(user *User, avatar *UserAvatar) {
	if user == nil {
		return
	}
	if avatar == nil {
		user.AvatarURL = ""
		user.AvatarSource = ""
		user.AvatarMIME = ""
		user.AvatarByteSize = 0
		user.AvatarSHA256 = ""
		return
	}

	user.AvatarURL = avatar.URL
	user.AvatarSource = avatar.StorageProvider
	user.AvatarMIME = avatar.ContentType
	user.AvatarByteSize = avatar.ByteSize
	user.AvatarSHA256 = avatar.SHA256
}

func normalizeUserAvatarInput(raw string) (UpsertUserAvatarInput, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return UpsertUserAvatarInput{}, ErrAvatarInvalid
	}
	if strings.HasPrefix(raw, "data:") {
		return normalizeInlineUserAvatarInput(raw)
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return UpsertUserAvatarInput{}, ErrAvatarInvalid
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return UpsertUserAvatarInput{}, ErrAvatarInvalid
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return UpsertUserAvatarInput{}, ErrAvatarInvalid
	}
	// 远端 URL 无法预知服务器返回的 MIME，但 *.svg 明确是 SVG，直接拒绝。
	path := strings.ToLower(strings.TrimSpace(parsed.Path))
	if strings.HasSuffix(path, ".svg") || strings.HasSuffix(path, ".svgz") {
		return UpsertUserAvatarInput{}, ErrAvatarUnsupportedType
	}

	return UpsertUserAvatarInput{
		StorageProvider: "remote_url",
		URL:             raw,
	}, nil
}

func ValidateUserAvatar(raw string) error {
	_, err := normalizeUserAvatarInput(raw)
	return err
}

func normalizeInlineUserAvatarInput(raw string) (UpsertUserAvatarInput, error) {
	body := strings.TrimPrefix(raw, "data:")
	meta, encoded, ok := strings.Cut(body, ",")
	if !ok {
		return UpsertUserAvatarInput{}, ErrAvatarInvalid
	}
	meta = strings.TrimSpace(meta)
	encoded = strings.TrimSpace(encoded)
	if !strings.HasSuffix(strings.ToLower(meta), ";base64") {
		return UpsertUserAvatarInput{}, ErrAvatarInvalid
	}

	contentType := meta[:len(meta)-len(";base64")]
	declaredType := normalizeAvatarContentType(contentType)
	if declaredType == "" {
		return UpsertUserAvatarInput{}, ErrAvatarNotImage
	}
	if !isAllowedUserAvatarContentType(declaredType) {
		// 显式拒绝 image/svg+xml 等类型，并把可选项写进错误信息。
		return UpsertUserAvatarInput{}, ErrAvatarUnsupportedType
	}

	if len(encoded) > base64.StdEncoding.EncodedLen(maxInlineAvatarBytes) {
		return UpsertUserAvatarInput{}, ErrAvatarTooLarge
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return UpsertUserAvatarInput{}, ErrAvatarInvalid
	}
	if len(decoded) > maxInlineAvatarBytes {
		return UpsertUserAvatarInput{}, ErrAvatarTooLarge
	}

	// 以真实字节为准覆盖声明类型，并对所有内联头像（包括 <= targetAvatarBytes）
	// 执行受像素边界保护的完整 image.Decode 验证，防止解压炸弹 OOM 或畸形载荷落库。
	src, contentType, err := decodeValidatedInlineAvatar(decoded)
	if err != nil {
		return UpsertUserAvatarInput{}, err
	}

	if len(decoded) > targetAvatarBytes {
		decoded, contentType, err = compressDecodedInlineAvatar(src)
		if err != nil {
			return UpsertUserAvatarInput{}, err
		}
	}
	raw = "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(decoded)

	sum := sha256.Sum256(decoded)
	return UpsertUserAvatarInput{
		StorageProvider: "inline",
		URL:             raw,
		ContentType:     contentType,
		ByteSize:        len(decoded),
		SHA256:          hex.EncodeToString(sum[:]),
	}, nil
}

func compressDecodedInlineAvatar(src image.Image) ([]byte, string, error) {
	if src == nil {
		return nil, "", ErrAvatarInvalid
	}
	srcBounds := src.Bounds()
	if srcBounds.Empty() {
		return nil, "", ErrAvatarInvalid
	}

	for _, scale := range avatarScaleSteps {
		width := max(1, int(float64(srcBounds.Dx())*scale))
		height := max(1, int(float64(srcBounds.Dy())*scale))
		dst := image.NewRGBA(image.Rect(0, 0, width, height))
		stddraw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.White}, image.Point{}, stddraw.Src)
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, srcBounds, stddraw.Over, nil)

		for _, quality := range avatarQualitySteps {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
				return nil, "", ErrAvatarInvalid
			}
			if buf.Len() <= targetAvatarBytes {
				return buf.Bytes(), "image/jpeg", nil
			}
		}
	}

	return nil, "", ErrAvatarTooLarge
}

func (s *UserService) buildEmailIdentitySummary(user *User, records []UserAuthIdentityRecord) UserIdentitySummary {
	summary := UserIdentitySummary{
		Provider:  "email",
		CanBind:   false,
		CanUnbind: false,
		NoteKey:   userIdentityNoteEmailManagedFromProfile,
		Note:      "Primary account email is managed from the profile form.",
	}
	if user == nil {
		return summary
	}

	filtered := filterUserAuthIdentities(records, "email")
	if len(filtered) > 0 {
		primary := selectPrimaryUserAuthIdentity(filtered)
		// 不再回退到 provider_subject 明文：auth_identities 的 subject 只保留
		// 哈希与展示前缀，邮箱展示一律走 metadata / users.email / provider_key。
		email := strings.TrimSpace(firstStringIdentityValue(primary.Metadata, "email"))
		if email == "" || isReservedEmail(email) {
			email = strings.TrimSpace(user.Email)
		}
		if email == "" || isReservedEmail(email) {
			email = strings.TrimSpace(primary.ProviderKey)
		}

		summary.Bound = true
		summary.BoundCount = len(filtered)
		summary.DisplayName = email
		summary.SubjectHint = maskEmailIdentity(email)
		summary.ProviderKey = strings.TrimSpace(primary.ProviderKey)
		summary.VerifiedAt = primary.VerifiedAt
		return summary
	}

	// Compatibility fallback for legacy normal-email users that predate auth_identities backfill.
	email := strings.TrimSpace(user.Email)
	if email == "" || isReservedEmail(email) {
		return summary
	}
	summary.Bound = true
	summary.BoundCount = 1
	summary.DisplayName = email
	summary.SubjectHint = maskEmailIdentity(email)
	summary.ProviderKey = "email"
	return summary
}

func (s *UserService) buildProviderIdentitySummary(provider string, user *User, records []UserAuthIdentityRecord) UserIdentitySummary {
	summary := UserIdentitySummary{
		Provider:  provider,
		CanUnbind: false,
	}
	filtered := filterUserAuthIdentities(records, provider)
	if len(filtered) == 0 {
		summary.CanBind = true
		bindStartPath, err := buildUserIdentityBindAuthorizeURL(provider, "")
		if err == nil {
			summary.BindStartPath = bindStartPath
		}
		return summary
	}

	primary := selectPrimaryUserAuthIdentity(filtered)
	summary.Bound = true
	summary.BoundCount = len(filtered)
	summary.DisplayName = userAuthIdentityDisplayName(primary)
	summary.AvatarURL = strings.TrimSpace(firstStringIdentityValue(primary.Metadata, "avatar_url", "suggested_avatar_url", "headimgurl"))
	summary.SubjectHint = userAuthIdentitySubjectHint(primary)
	summary.ProviderKey = sanitizeProviderKeyForUser(primary.ProviderKey)
	summary.VerifiedAt = primary.VerifiedAt
	summary.CanUnbind = s.canUnbindProvider(provider, user, records)
	if summary.CanUnbind {
		summary.NoteKey = userIdentityNoteCanUnbind
		summary.Note = "You can unbind this sign-in method."
	} else {
		summary.NoteKey = userIdentityNoteBindAnotherBeforeUnbind
		summary.Note = "Bind another sign-in method before unbinding."
	}
	return summary
}

// sanitizeProviderKeyForUser removes internal ":subsite:<id>" tenant namespace
// segments from OAuth provider keys (e.g. "github:subsite:77" -> "github",
// "oidc:subsite:77:https://issuer" -> "oidc:https://issuer") so user identity
// listings never expose subsite tenancy or internal subsite IDs.
func sanitizeProviderKeyForUser(raw string) string {
	trimmed := strings.TrimSpace(raw)
	const marker = ":subsite:"
	idx := strings.Index(trimmed, marker)
	if idx < 0 {
		return trimmed
	}
	rest := trimmed[idx+len(marker):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return trimmed
	}
	prefix := trimmed[:idx]
	suffix := rest[end:]
	if suffix == "" {
		return prefix
	}
	if strings.HasPrefix(suffix, ":") {
		return prefix + suffix
	}
	return prefix + ":" + suffix
}

func (s *UserService) canUnbindProvider(provider string, user *User, records []UserAuthIdentityRecord) bool {
	if provider == "" || provider == "email" || len(filterUserAuthIdentities(records, provider)) == 0 {
		return false
	}

	if s.canUseEmailAsSignInMethod(user, records) {
		return true
	}

	for _, candidate := range []string{"github", "google", "linuxdo", "oidc", "wechat", "dingtalk"} {
		if candidate == provider {
			continue
		}
		if len(filterUserAuthIdentities(records, candidate)) > 0 {
			return true
		}
	}

	return false
}

func (s *UserService) canUseEmailAsSignInMethod(user *User, records []UserAuthIdentityRecord) bool {
	if user == nil {
		return false
	}

	email := strings.ToLower(strings.TrimSpace(user.Email))
	if email == "" || isReservedEmail(email) {
		return false
	}

	if emailSignupSourceAllowsLogin(user.SignupSource) {
		return true
	}

	for _, record := range filterUserAuthIdentities(records, "email") {
		if emailIdentitySupportsSignIn(record) {
			return true
		}
	}

	return false
}

func emailSignupSourceAllowsLogin(signupSource string) bool {
	signupSource = strings.ToLower(strings.TrimSpace(signupSource))
	return signupSource == "" || signupSource == "email"
}

func emailIdentitySupportsSignIn(record UserAuthIdentityRecord) bool {
	source := strings.TrimSpace(firstStringIdentityValue(record.Metadata, "source"))
	switch source {
	case "auth_service_email_bind", "auth_service_login_backfill", "auth_service_dual_write":
		return true
	default:
		return false
	}
}

func (s *UserService) listUserAuthIdentities(ctx context.Context, userID int64) ([]UserAuthIdentityRecord, error) {
	if userID <= 0 || s == nil || s.userRepo == nil {
		return nil, nil
	}
	return s.userRepo.ListUserAuthIdentities(ctx, userID)
}

func buildUserIdentityBindAuthorizeURL(provider, redirectTo string) (string, error) {
	provider = normalizeUserIdentityProvider(provider)
	if provider == "" || provider == "email" {
		return "", ErrIdentityProviderInvalid
	}

	redirectTo, err := normalizeUserIdentityRedirect(redirectTo)
	if err != nil {
		return "", err
	}

	path := ""
	switch provider {
	case "linuxdo":
		path = "/api/v1/auth/oauth/linuxdo/bind/start"
	case "oidc":
		path = "/api/v1/auth/oauth/oidc/bind/start"
	case "wechat":
		path = "/api/v1/auth/oauth/wechat/bind/start"
	case "dingtalk":
		path = "/api/v1/auth/oauth/dingtalk/bind/start"
	case "github":
		path = "/api/v1/auth/oauth/github/bind/start"
	case "google":
		path = "/api/v1/auth/oauth/google/bind/start"
	default:
		return "", ErrIdentityProviderInvalid
	}

	query := url.Values{}
	query.Set("redirect", redirectTo)
	query.Set("intent", "bind_current_user")
	return path + "?" + query.Encode(), nil
}

func normalizeUserIdentityProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "linuxdo":
		return "linuxdo"
	case "oidc":
		return "oidc"
	case "wechat":
		return "wechat"
	case "dingtalk":
		return "dingtalk"
	case "github":
		return "github"
	case "google":
		return "google"
	case "email":
		return "email"
	default:
		return ""
	}
}

func normalizeUserIdentityRedirect(raw string) (string, error) {
	redirect := strings.TrimSpace(raw)
	if redirect == "" {
		return defaultUserIdentityRedirect, nil
	}
	if len(redirect) > 2048 || !strings.HasPrefix(redirect, "/") || strings.HasPrefix(redirect, "//") {
		return "", ErrIdentityRedirectInvalid
	}
	return redirect, nil
}

func filterUserAuthIdentities(records []UserAuthIdentityRecord, provider string) []UserAuthIdentityRecord {
	if len(records) == 0 {
		return nil
	}
	filtered := make([]UserAuthIdentityRecord, 0, len(records))
	for _, record := range records {
		if strings.EqualFold(strings.TrimSpace(record.ProviderType), provider) {
			filtered = append(filtered, record)
		}
	}
	return filtered
}

func selectPrimaryUserAuthIdentity(records []UserAuthIdentityRecord) UserAuthIdentityRecord {
	if len(records) == 0 {
		return UserAuthIdentityRecord{}
	}
	sort.SliceStable(records, func(i, j int) bool {
		left := userAuthIdentitySortTime(records[i])
		right := userAuthIdentitySortTime(records[j])
		if !left.Equal(right) {
			return left.After(right)
		}
		return records[i].ProviderKey < records[j].ProviderKey
	})
	return records[0]
}

func userAuthIdentitySortTime(record UserAuthIdentityRecord) time.Time {
	if record.VerifiedAt != nil && !record.VerifiedAt.IsZero() {
		return record.VerifiedAt.UTC()
	}
	if !record.UpdatedAt.IsZero() {
		return record.UpdatedAt.UTC()
	}
	if !record.CreatedAt.IsZero() {
		return record.CreatedAt.UTC()
	}
	return time.Time{}
}

func userAuthIdentityDisplayName(record UserAuthIdentityRecord) string {
	if displayName := firstStringIdentityValue(record.Metadata,
		"display_name",
		"suggested_display_name",
		"username",
		"name",
		"nickname",
		"email",
	); displayName != "" {
		return displayName
	}
	// 不再回退到完整 subject：只保留掩码提示（由 SubjectHint 展示），
	// 让 UI 回退到 provider 名称标签而不是把身份 ID 打出来。
	return ""
}

// userAuthIdentitySubjectHint 返回身份的可展示掩码：
//   - 回填后的行直接使用 provider_subject_prefix；
//   - 过渡期未回填的行用明文 subject 现算前缀（只输出掩码，不回显原文）。
func userAuthIdentitySubjectHint(record UserAuthIdentityRecord) string {
	if prefix := strings.TrimSpace(record.ProviderSubjectPrefix); prefix != "" {
		return MaskAuthSubjectPrefix(prefix)
	}
	if subject := strings.TrimSpace(record.ProviderSubject); subject != "" {
		// 过渡期明文行现算 keyed hash 再取 hash 前缀，绝不展示 subject 首尾。
		return MaskAuthSubjectHash(HashAuthIdentitySubject(record.ProviderType, subject))
	}
	return ""
}

func firstStringIdentityValue(values map[string]any, keys ...string) string {
	for _, key := range keys {
		raw, ok := values[key]
		if !ok {
			continue
		}
		switch value := raw.(type) {
		case string:
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return trimmed
			}
		case fmt.Stringer:
			if trimmed := strings.TrimSpace(value.String()); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func maskEmailIdentity(email string) string {
	local, domain, ok := strings.Cut(strings.TrimSpace(email), "@")
	if !ok || local == "" || domain == "" {
		return maskOpaqueIdentity(email)
	}
	runes := []rune(local)
	if len(runes) == 1 {
		return string(runes[0]) + "***@" + domain
	}
	return string(runes[0]) + "***" + string(runes[len(runes)-1]) + "@" + domain
}

func maskOpaqueIdentity(value string) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	switch {
	case len(runes) == 0:
		return ""
	case len(runes) <= 4:
		return string(runes[0]) + "***"
	case len(runes) <= 8:
		return string(runes[:2]) + "***" + string(runes[len(runes)-1:])
	default:
		return string(runes[:3]) + "***" + string(runes[len(runes)-3:])
	}
}

// ChangePassword 修改密码
// Security: Increments TokenVersion to invalidate all existing JWT tokens
func (s *UserService) ChangePassword(ctx context.Context, userID int64, req ChangePasswordRequest) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}

	// 验证当前密码（先走按用户独立失败预算再做 bcrypt，Redis 异常时 fail-closed，成功清零）
	if err := verifyPasswordWithAttemptBudget(ctx, s.passwordLimiter, user.ID, req.CurrentPassword, func() bool {
		return user.CheckPassword(req.CurrentPassword)
	}); err != nil {
		return err
	}

	if err := user.SetPassword(req.NewPassword); err != nil {
		return fmt.Errorf("set password: %w", err)
	}

	// Increment TokenVersion to invalidate all existing tokens
	// This ensures that any tokens issued before the password change become invalid
	user.TokenVersion++

	// TokenVersion 没有对应的数据库列（见 resolvedTokenVersion：它由 email+password_hash
	// 指纹推导），改密写回 password_hash 即可让旧 token 失效。
	if err := s.userRepo.Update(ctx, user, UserUpdateFields{PasswordHash: true}); err != nil {
		return fmt.Errorf("update user: %w", err)
	}

	return nil
}

// GetByID 根据ID获取用户（管理员功能）
func (s *UserService) GetByID(ctx context.Context, id int64) (*User, error) {
	user, err := s.GetByIDForAuth(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.hydrateUserAvatar(ctx, user); err != nil {
		return nil, fmt.Errorf("get user avatar: %w", err)
	}
	return user, nil
}

// GetByIDForAuth loads the core user record and resolves TokenVersion for
// authentication and step-up middleware without querying user_avatars.
func (s *UserService) GetByIDForAuth(ctx context.Context, id int64) (*User, error) {
	user, err := s.userRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	normalizeLoadedUserTokenVersion(user)
	return user, nil
}

func normalizeLoadedUserTokenVersion(user *User) {
	if user == nil || user.TokenVersionResolved {
		return
	}
	user.TokenVersion = resolvedTokenVersion(user)
	user.TokenVersionResolved = true
}

// TouchLastActive 通过防抖更新 users.last_active_at，减少鉴权热路径写放大。
// 该操作为尽力而为，不应中断正常请求。
func (s *UserService) TouchLastActive(ctx context.Context, userID int64) {
	if s == nil || s.userRepo == nil || userID <= 0 {
		return
	}

	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		slog.Debug("skip touch user last active after load failure", "user_id", userID, "error", err)
		return
	}
	s.TouchLastActiveForUser(ctx, user)
}

// TouchLastActiveForUser 使用已加载的用户信息更新 last_active_at，避免重复读取数据库。
func (s *UserService) TouchLastActiveForUser(ctx context.Context, user *User) {
	if s == nil || s.userRepo == nil || user == nil || user.ID <= 0 {
		return
	}

	now := time.Now()
	if userLastActiveFresh(user.LastActiveAt, now) {
		return
	}
	if v, ok := s.lastActiveTouchL1.Load(user.ID); ok {
		if nextAllowedAt, ok := v.(time.Time); ok && now.Before(nextAllowedAt) {
			return
		}
	}

	userID := user.ID
	var lastActiveCopy *time.Time
	if user.LastActiveAt != nil {
		t := *user.LastActiveAt
		lastActiveCopy = &t
	}
	_ = s.asyncLastActiveTouch.DispatchOrSync(ctx, "touch_user_last_active", func(writeCtx context.Context) error {
		_, err, _ := s.lastActiveTouchSF.Do(strconv.FormatInt(userID, 10), func() (any, error) {
			latest := time.Now()
			if v, ok := s.lastActiveTouchL1.Load(userID); ok {
				if nextAllowedAt, ok := v.(time.Time); ok && latest.Before(nextAllowedAt) {
					return nil, nil
				}
			}
			if userLastActiveFresh(lastActiveCopy, latest) {
				return nil, nil
			}
			if err := s.userRepo.UpdateUserLastActiveAt(writeCtx, userID, latest); err != nil {
				s.storeLastActiveTouchL1(userID, latest.Add(userLastActiveFailBackoff), latest)
				return nil, fmt.Errorf("touch user last active: %w", err)
			}
			s.storeLastActiveTouchL1(userID, latest.Add(userLastActiveMinTouch), latest)
			return nil, nil
		})
		if err != nil {
			slog.Warn("touch user last active failed", "user_id", userID, "error", err)
		}
		return nil
	})
}

func userLastActiveFresh(lastActiveAt *time.Time, now time.Time) bool {
	if lastActiveAt == nil {
		return false
	}
	return now.Before(lastActiveAt.Add(userLastActiveMinTouch))
}

func (s *UserService) hydrateUserAvatar(ctx context.Context, user *User) error {
	if s == nil || s.userRepo == nil || user == nil || user.ID == 0 {
		return nil
	}

	avatar, err := s.userRepo.GetUserAvatar(ctx, user.ID)
	if err != nil {
		return err
	}
	if avatar != nil && !isSupportedStoredUserAvatar(avatar) {
		// 存量脏头像（例如 image/svg+xml 的 data URL）降级为默认头像：
		// 不回前端、也不因为一行历史数据把资料接口打成 500。
		slog.Warn("ignoring unsupported stored user avatar",
			"user_id", user.ID,
			"content_type", avatar.ContentType)
		avatar = nil
	}
	applyUserAvatar(user, avatar)
	return nil
}

// List 获取用户列表（管理员功能）
func (s *UserService) List(ctx context.Context, params pagination.PaginationParams) ([]User, *pagination.PaginationResult, error) {
	users, pagination, err := s.userRepo.List(ctx, params)
	if err != nil {
		return nil, nil, fmt.Errorf("list users: %w", err)
	}
	return users, pagination, nil
}

// UpdateBalance 更新用户余额（管理员功能）
func (s *UserService) UpdateBalance(ctx context.Context, userID int64, amount float64) error {
	if err := s.userRepo.UpdateBalance(ctx, userID, amount); err != nil {
		return fmt.Errorf("update balance: %w", err)
	}
	syncCommittedRawLiveBalanceAdjustment(
		s.billingCache,
		userID,
		newLiveBalanceAdjustmentEventID("user-service-balance"),
		amount,
	)
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	return nil
}

// UpdateConcurrency 更新用户并发数（管理员功能）
func (s *UserService) UpdateConcurrency(ctx context.Context, userID int64, concurrency int) error {
	if err := s.userRepo.UpdateConcurrency(ctx, userID, concurrency); err != nil {
		return fmt.Errorf("update concurrency: %w", err)
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	return nil
}

// UpdateStatus 更新用户状态（管理员功能）
func (s *UserService) UpdateStatus(ctx context.Context, userID int64, status string) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}

	user.Status = status

	if err := s.userRepo.Update(ctx, user, UserUpdateFields{Status: true}); err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}

	return nil
}

// Delete 删除用户（管理员功能）
func (s *UserService) Delete(ctx context.Context, userID int64) error {
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	if err := s.userRepo.Delete(ctx, userID); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return nil
}

// SendNotifyEmailCode sends a verification code to the extra notification email.
func (s *UserService) SendNotifyEmailCode(ctx context.Context, userID int64, email string, emailService *subemail.EmailService, cache subemail.EmailCache, locale ...string) error {
	if err := checkNotifyCodeRateLimit(ctx, cache, userID, email); err != nil {
		return err
	}

	code, err := emailService.GenerateVerifyCode()
	if err != nil {
		return fmt.Errorf("generate code: %w", err)
	}

	// Send email first — if SMTP fails, don't write cache or increment counters,
	// so the user is not locked out by cooldown/rate-limit for a code they never received.
	if err := s.sendNotifyVerifyEmail(ctx, emailService, userID, email, code, subemail.FirstEmailLocale(locale)); err != nil {
		return err
	}

	if err := saveNotifyVerifyCode(ctx, cache, email, code); err != nil {
		return err
	}

	// Increment user-level counter after successful save
	if _, err := cache.IncrNotifyCodeUserRate(ctx, userID, notifyCodeUserRateWindow); err != nil {
		slog.Error("failed to increment notify code user rate", "user_id", userID, "error", err)
	}

	return nil
}

// checkNotifyCodeRateLimit checks both email cooldown and user-level rate limit.
func checkNotifyCodeRateLimit(ctx context.Context, cache subemail.EmailCache, userID int64, email string) error {
	existing, err := cache.GetNotifyVerifyCode(ctx, email)
	if err == nil && existing != nil {
		if time.Since(existing.CreatedAt) < subemail.VerifyCodeCooldown {
			return subemail.ErrVerifyCodeTooFrequent
		}
	}
	count, err := cache.GetNotifyCodeUserRate(ctx, userID)
	if err == nil && count >= notifyCodeUserRateLimit {
		return ErrNotifyCodeUserRateLimit
	}
	return nil
}

// saveNotifyVerifyCode saves the verification code to cache.
func saveNotifyVerifyCode(ctx context.Context, cache subemail.EmailCache, email, code string) error {
	data := &subemail.VerificationCodeData{
		Code:      code,
		Attempts:  0,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(subemail.VerifyCodeTTL),
	}
	if err := cache.SetNotifyVerifyCode(ctx, email, data, subemail.VerifyCodeTTL); err != nil {
		return fmt.Errorf("save verify code: %w", err)
	}
	return nil
}

// sendNotifyVerifyEmail builds and sends the verification email.
func (s *UserService) sendNotifyVerifyEmail(ctx context.Context, emailService *subemail.EmailService, userID int64, email, code, locale string) error {
	siteName := emailService.ResolveSiteNameForUser(ctx, userID, s.settingRepo)
	_, err := sendTemplatedOrFallbackEmail(ctx, emailService, nil, NotificationEmailSendInput{
		Event:          NotificationEmailEventNotificationEmailVerifyCode,
		Locale:         locale,
		RecipientEmail: email,
		RecipientName:  subemail.EmailRecipientName(email),
		UserID:         userID,
		Variables: map[string]string{
			"verification_code":  code,
			"expires_in_minutes": strconv.Itoa(int(subemail.VerifyCodeTTL / time.Minute)),
		},
	}, subemail.TemplatedEmailFallback{
		LogMsg: "template notification email verification failed; falling back to built-in body",
		Build: func() (string, string) {
			return fmt.Sprintf("[%s] 通知邮箱验证码 / Notification Email Verification", sanitizeEmailHeader(siteName)), buildNotifyVerifyEmailBody(code, siteName)
		},
	})
	return err
}

// VerifyAndAddNotifyEmail verifies the code and adds the email to user's extra emails.
func (s *UserService) VerifyAndAddNotifyEmail(ctx context.Context, userID int64, email, code string, cache subemail.EmailCache) error {
	if err := verifyNotifyCode(ctx, cache, email, code); err != nil {
		return err
	}
	_ = cache.DeleteNotifyVerifyCode(ctx, email)
	return s.addOrVerifyNotifyEmail(ctx, userID, email)
}

// verifyNotifyCode validates the verification code against the cached data.
func verifyNotifyCode(ctx context.Context, cache subemail.EmailCache, email, code string) error {
	data, err := cache.GetNotifyVerifyCode(ctx, email)
	if err != nil || data == nil {
		return subemail.ErrInvalidVerifyCode
	}
	if data.Attempts >= subemail.MaxVerifyCodeAttempts {
		return subemail.ErrVerifyCodeMaxAttempts
	}
	if subtle.ConstantTimeCompare([]byte(data.Code), []byte(code)) != 1 {
		data.Attempts++
		remaining := time.Until(data.ExpiresAt)
		if remaining <= 0 {
			return subemail.ErrInvalidVerifyCode
		}
		if err := cache.SetNotifyVerifyCode(ctx, email, data, remaining); err != nil {
			slog.Error("failed to update notify verify code attempts", "email", logredact.MaskEmail(email), "error", err)
		}
		if data.Attempts >= subemail.MaxVerifyCodeAttempts {
			return subemail.ErrVerifyCodeMaxAttempts
		}
		return subemail.ErrInvalidVerifyCode
	}
	return nil
}

// addOrVerifyNotifyEmail adds the email to user's extra notification emails or marks it as verified.
// Note: concurrent calls for the same user could race on the read-modify-write of
// BalanceNotifyExtraEmails. The window is small (requires two verify flows completing
// simultaneously), and the worst case is a duplicate entry which is harmless.
func (s *UserService) addOrVerifyNotifyEmail(ctx context.Context, userID int64, email string) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	if IsValidNotifyEmail(user.Email) && strings.EqualFold(user.Email, email) {
		return infraerrors.BadRequest("EMAIL_IS_PRIMARY", "the account-bound email is already the primary notification email")
	}
	for i, e := range user.BalanceNotifyExtraEmails {
		if strings.EqualFold(e.Email, email) {
			if !e.Verified {
				user.BalanceNotifyExtraEmails[i].Verified = true
				if err := s.userRepo.Update(ctx, user, UserUpdateFields{BalanceNotifyExtraEmails: true}); err != nil {
					return err
				}
				s.invalidateNotifyEmailAuthCache(ctx, userID)
				return nil
			}
			return nil // Already verified
		}
	}
	if len(user.BalanceNotifyExtraEmails) >= maxNotifyEmails {
		return infraerrors.BadRequest("TOO_MANY_NOTIFY_EMAILS", fmt.Sprintf("maximum %d notification emails allowed", maxNotifyEmails))
	}
	user.BalanceNotifyExtraEmails = append(user.BalanceNotifyExtraEmails, NotifyEmailEntry{
		Email:    email,
		Disabled: false,
		Verified: true,
	})
	if err := s.userRepo.Update(ctx, user, UserUpdateFields{BalanceNotifyExtraEmails: true}); err != nil {
		return err
	}
	s.invalidateNotifyEmailAuthCache(ctx, userID)
	return nil
}

// RemoveNotifyEmail removes an email from user's extra notification emails.
func (s *UserService) RemoveNotifyEmail(ctx context.Context, userID int64, email string) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return err
	}

	if IsValidNotifyEmail(user.Email) && strings.EqualFold(user.Email, email) {
		return infraerrors.BadRequest("PRIMARY_EMAIL_NOT_REMOVABLE", "the account-bound email cannot be removed; disable it instead")
	}

	filtered := make([]NotifyEmailEntry, 0, len(user.BalanceNotifyExtraEmails))
	found := false
	for _, e := range user.BalanceNotifyExtraEmails {
		if strings.EqualFold(e.Email, email) {
			found = true
		} else {
			filtered = append(filtered, e)
		}
	}
	if !found {
		return infraerrors.BadRequest("EMAIL_NOT_FOUND", "notification email not found")
	}
	user.BalanceNotifyExtraEmails = filtered
	if err := s.userRepo.Update(ctx, user, UserUpdateFields{BalanceNotifyExtraEmails: true}); err != nil {
		return err
	}
	s.invalidateNotifyEmailAuthCache(ctx, userID)
	return nil
}

// ToggleNotifyEmail toggles the disabled state of a notification email entry.
func (s *UserService) ToggleNotifyEmail(ctx context.Context, userID int64, email string, disabled bool) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return err
	}

	if IsValidNotifyEmail(user.Email) && strings.EqualFold(user.Email, email) {
		user.BalanceNotifyPrimaryEmailDisabled = disabled
		if err := s.userRepo.Update(ctx, user, UserUpdateFields{BalanceNotifyPrimaryEmailDisabled: true}); err != nil {
			return err
		}
		s.invalidateNotifyEmailAuthCache(ctx, userID)
		return nil
	}

	found := false
	for i, e := range user.BalanceNotifyExtraEmails {
		if strings.EqualFold(e.Email, email) {
			user.BalanceNotifyExtraEmails[i].Disabled = disabled
			found = true
			break
		}
	}
	if !found {
		return infraerrors.BadRequest("EMAIL_NOT_FOUND", "notification email not found")
	}

	if err := s.userRepo.Update(ctx, user, UserUpdateFields{BalanceNotifyExtraEmails: true}); err != nil {
		return err
	}
	s.invalidateNotifyEmailAuthCache(ctx, userID)
	return nil
}

func (s *UserService) invalidateNotifyEmailAuthCache(ctx context.Context, userID int64) {
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	if s.noEmailCacheInvalidator != nil {
		s.noEmailCacheInvalidator.InvalidateUserNoEmailCache(userID)
	}
}

// notifyVerifyEmailTemplate is the HTML template for notify email verification.
// Format args: siteName, code.
const notifyVerifyEmailTemplate = `<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Oxygen, Ubuntu, sans-serif; background-color: #f5f5f5; margin: 0; padding: 20px; }
        .container { max-width: 600px; margin: 0 auto; background-color: #ffffff; border-radius: 8px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.1); }
        .header { background: linear-gradient(135deg, #667eea 0%%, #764ba2 100%%); color: white; padding: 30px; text-align: center; }
        .header h1 { margin: 0; font-size: 24px; }
        .content { padding: 40px 30px; text-align: center; }
        .code { font-size: 36px; font-weight: bold; letter-spacing: 8px; color: #333; background-color: #f8f9fa; padding: 20px 30px; border-radius: 8px; display: inline-block; margin: 20px 0; font-family: monospace; }
        .info { color: #666; font-size: 14px; line-height: 1.6; margin-top: 20px; }
        .footer { background-color: #f8f9fa; padding: 20px; text-align: center; color: #999; font-size: 12px; }
    </style>
</head>
<body>
    <div class="container">
        <div class="header">
            <h1>%s</h1>
        </div>
        <div class="content">
            <p style="font-size: 18px; color: #333;">通知邮箱验证码 / Notification Email Verification</p>
            <div class="code">%s</div>
            <div class="info">
                <p>您正在添加额外的通知邮箱，请输入此验证码完成验证。</p>
                <p>You are adding an extra notification email. Please enter this code to verify.</p>
                <p>此验证码将在 <strong>15 分钟</strong>后失效。</p>
                <p>This code will expire in <strong>15 minutes</strong>.</p>
                <p>如果您没有请求此验证码，请忽略此邮件。</p>
                <p>If you did not request this code, please ignore this email.</p>
            </div>
        </div>
        <div class="footer">
            <p>此邮件由系统自动发送，请勿回复。/ This is an automated message, please do not reply.</p>
        </div>
    </div>
</body>
</html>`

// buildNotifyVerifyEmailBody builds the HTML email body for notify email verification.
func buildNotifyVerifyEmailBody(code, siteName string) string {
	return fmt.Sprintf(notifyVerifyEmailTemplate, siteName, code)
}
