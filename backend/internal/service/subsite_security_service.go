package service

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	gocache "github.com/patrickmn/go-cache"
	"golang.org/x/sync/singleflight"
)

const (
	SubsiteCaptchaProviderDisabled  = "disabled"
	SubsiteCaptchaProviderTurnstile = "turnstile"
	SubsiteCaptchaProviderTencent   = "tencent"
	SubsiteCaptchaProviderAliyun    = "aliyun"

	SubsiteOAuthModeDisabled        = "disabled"
	SubsiteOAuthModeInheritPlatform = "inherit_platform"
	SubsiteOAuthModeCustom          = "custom"

	SubsiteOAuthProviderGitHub   = "github"
	SubsiteOAuthProviderGoogle   = "google"
	SubsiteOAuthProviderLinuxDo  = "linuxdo"
	SubsiteOAuthProviderOIDC     = "oidc"
	SubsiteOAuthProviderWeChat   = "wechat"
	SubsiteOAuthProviderDingTalk = "dingtalk"

	SubsiteSMTPModeInheritPlatform = "inherit_platform"
	SubsiteSMTPModeCustom          = "custom"
	SubsiteSMTPModeDisabled        = "disabled"

	SubsiteSecurityScopeAll     = "all"
	SubsiteSecurityScopeCaptcha = "captcha"
	SubsiteSecurityScopeOAuth   = "oauth"
	SubsiteSecurityScopeSMTP    = "smtp"

	SubsiteSecurityAdminActionReset   = "reset"
	SubsiteSecurityAdminActionDisable = "disable"

	subsiteSecurityCacheTTL = 60 * time.Second
)

var subsiteOAuthProviderOrder = []string{
	SubsiteOAuthProviderGitHub,
	SubsiteOAuthProviderGoogle,
	SubsiteOAuthProviderLinuxDo,
	SubsiteOAuthProviderOIDC,
	SubsiteOAuthProviderWeChat,
	SubsiteOAuthProviderDingTalk,
}

var (
	ErrSubsiteSecurityNotFound             = infraerrors.NotFound("SUBSITE_SECURITY_NOT_FOUND", "subsite security config not found")
	ErrSubsiteSecurityEncryptorUnavailable = infraerrors.ServiceUnavailable("SUBSITE_SECURITY_ENCRYPTOR_UNAVAILABLE", "subsite security encryptor is unavailable")
	ErrSubsiteSecurityAdminDisabled        = infraerrors.Forbidden("SUBSITE_SECURITY_ADMIN_DISABLED", "this security configuration has been disabled by platform administrator")
	ErrSubsiteSMTPPasswordRequired         = infraerrors.BadRequest("SUBSITE_SMTP_PASSWORD_REQUIRED", "smtp password is required")
	ErrSubsiteSMTPProviderInvalid          = infraerrors.BadRequest("SUBSITE_SMTP_PROVIDER_INVALID", "invalid email provider")
	ErrSubsiteCloudflareAccountIDInvalid   = infraerrors.BadRequest("SUBSITE_CLOUDFLARE_ACCOUNT_ID_INVALID", "invalid cloudflare account id")
	ErrSubsiteCloudflareTokenRequired      = infraerrors.BadRequest("SUBSITE_CLOUDFLARE_TOKEN_REQUIRED", "cloudflare api token is required")
	ErrSubsiteSMTPHeaderInjection          = infraerrors.BadRequest("SMTP_HEADER_INJECTION_REJECTED", "smtp field contains disallowed control characters")
	ErrSubsiteSMTPHostInvalid              = infraerrors.BadRequest("SUBSITE_SMTP_HOST_INVALID", "invalid smtp host or port")
	ErrSubsiteCaptchaConfigInvalid         = infraerrors.BadRequest("SUBSITE_CAPTCHA_CONFIG_INVALID", "invalid captcha configuration")
	ErrSubsiteOAuthConfigInvalid           = infraerrors.BadRequest("SUBSITE_OAUTH_CONFIG_INVALID", "invalid oauth configuration")
	ErrSubsiteSecurityInvalidScope         = infraerrors.BadRequest("SUBSITE_SECURITY_INVALID_SCOPE", "invalid security scope or action")
	ErrSubsiteSecurityReasonRequired       = infraerrors.BadRequest("SUBSITE_SECURITY_REASON_REQUIRED", "reason is required")
)

type SubsiteCaptchaPublicConfig struct {
	TurnstileSiteKey string `json:"turnstile_site_key,omitempty"`
	TencentAppID     string `json:"tencent_app_id,omitempty"`
	TencentRegion    string `json:"tencent_region,omitempty"`
	AliyunSceneID    string `json:"aliyun_scene_id,omitempty"`
	AliyunPrefix     string `json:"aliyun_prefix,omitempty"`
	AliyunRegion     string `json:"aliyun_region,omitempty"`
}

type SubsiteCaptchaSecrets struct {
	TurnstileSecretKey    string `json:"turnstile_secret_key,omitempty"`
	TencentAppSecretKey   string `json:"tencent_app_secret_key,omitempty"`
	TencentCloudSecretID  string `json:"tencent_cloud_secret_id,omitempty"`
	TencentCloudSecretKey string `json:"tencent_cloud_secret_key,omitempty"`
	AliyunAccessKeyID     string `json:"aliyun_access_key_id,omitempty"`
	AliyunAccessKeySecret string `json:"aliyun_access_key_secret,omitempty"`
}

func (s SubsiteCaptchaSecrets) IsEmpty() bool {
	return s.TurnstileSecretKey == "" &&
		s.TencentAppSecretKey == "" &&
		s.TencentCloudSecretID == "" &&
		s.TencentCloudSecretKey == "" &&
		s.AliyunAccessKeyID == "" &&
		s.AliyunAccessKeySecret == ""
}

type SubsiteOAuthProviderConfig struct {
	Mode                  string `json:"mode"`
	ClientID              string `json:"client_id,omitempty"`
	Scopes                string `json:"scopes,omitempty"`
	ProviderName          string `json:"provider_name,omitempty"`
	IssuerURL             string `json:"issuer_url,omitempty"`
	DiscoveryURL          string `json:"discovery_url,omitempty"`
	AuthorizeURL          string `json:"authorize_url,omitempty"`
	TokenURL              string `json:"token_url,omitempty"`
	UserInfoURL           string `json:"userinfo_url,omitempty"`
	JWKSURL               string `json:"jwks_url,omitempty"`
	TokenAuthMethod       string `json:"token_auth_method,omitempty"`
	UsePKCE               *bool  `json:"use_pkce,omitempty"`
	ValidateIDToken       *bool  `json:"validate_id_token,omitempty"`
	AllowedSigningAlgs    string `json:"allowed_signing_algs,omitempty"`
	ClockSkewSeconds      int    `json:"clock_skew_seconds,omitempty"`
	RequireEmailVerified  bool   `json:"require_email_verified,omitempty"`
	UserInfoEmailPath     string `json:"userinfo_email_path,omitempty"`
	UserInfoIDPath        string `json:"userinfo_id_path,omitempty"`
	UserInfoUsernamePath  string `json:"userinfo_username_path,omitempty"`
	OpenEnabled           bool   `json:"open_enabled,omitempty"`
	OpenAppID             string `json:"open_app_id,omitempty"`
	MPEnabled             bool   `json:"mp_enabled,omitempty"`
	MPAppID               string `json:"mp_app_id,omitempty"`
	CorpRestrictionPolicy string `json:"corp_restriction_policy,omitempty"`
	InternalCorpID        string `json:"internal_corp_id,omitempty"`
}

type SubsiteOAuthProviderSecret struct {
	ClientSecret  string `json:"client_secret,omitempty"`
	OpenAppSecret string `json:"open_app_secret,omitempty"`
	MPAppSecret   string `json:"mp_app_secret,omitempty"`
}

func (s SubsiteOAuthProviderSecret) IsEmpty() bool {
	return s.ClientSecret == "" && s.OpenAppSecret == "" && s.MPAppSecret == ""
}

type SubsiteSecurityConfig struct {
	SubsiteID               int64
	CaptchaProvider         string
	CaptchaPublic           SubsiteCaptchaPublicConfig
	CaptchaSecrets          SubsiteCaptchaSecrets
	OAuthConfigs            map[string]SubsiteOAuthProviderConfig
	OAuthSecrets            map[string]SubsiteOAuthProviderSecret
	SMTPMode                string
	SMTPProvider            string
	SMTPCloudflareAccountID string
	SMTPHost                string
	SMTPPort                int
	SMTPUsername            string
	SMTPFromEmail           string
	SMTPFromName            string
	SMTPUseTLS              bool
	SMTPPassword            string
	EmailVerifyEnabled      bool
	AdminDisabledCaptcha    bool
	AdminDisabledOAuth      bool
	AdminDisabledSMTP       bool
	AdminResetReason        string
	AdminUpdatedBy          *int64
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// SubsitePublicSecurity holds public-facing security metadata for a subsite.
type SubsitePublicSecurity struct {
	CaptchaProvider      string
	AdminDisabledCaptcha bool
	TurnstileSiteKey     string
	TencentAppID         string
	TencentRegion        string
	AliyunSceneID        string
	AliyunPrefix         string
	AliyunRegion         string
	AdminDisabledOAuth   bool
	OAuthProviders       map[string]SubsitePublicOAuthProvider
	EmailVerifyEnabled   bool
	SMTPDisabled         bool
}

type SubsitePublicOAuthProvider struct {
	Mode         string
	Ready        bool
	ProviderName string
	OpenEnabled  bool
	MPEnabled    bool
}

type SubsiteResolvedOAuthConfig struct {
	Provider      string
	Mode          string
	AdminDisabled bool
	Config        SubsiteOAuthProviderConfig
	Secret        SubsiteOAuthProviderSecret
}

// SubsiteSecurityConfigDTO is the redacted DTO returned to subsite owners and super-admins.
// It NEVER carries decrypted secrets or passwords.
type SubsiteSecurityConfigDTO struct {
	SubsiteID                       int64                              `json:"subsite_id"`
	CaptchaProvider                 string                             `json:"captcha_provider"`
	TurnstileSiteKey                string                             `json:"turnstile_site_key"`
	TurnstileSecretKeyConfigured    bool                               `json:"turnstile_secret_key_configured"`
	TencentAppID                    string                             `json:"tencent_app_id"`
	TencentRegion                   string                             `json:"tencent_region"`
	TencentAppSecretKeyConfigured   bool                               `json:"tencent_app_secret_key_configured"`
	TencentCloudSecretIDConfigured  bool                               `json:"tencent_cloud_secret_id_configured"`
	TencentCloudSecretKeyConfigured bool                               `json:"tencent_cloud_secret_key_configured"`
	AliyunSceneID                   string                             `json:"aliyun_scene_id"`
	AliyunPrefix                    string                             `json:"aliyun_prefix"`
	AliyunRegion                    string                             `json:"aliyun_region"`
	AliyunAccessKeyIDConfigured     bool                               `json:"aliyun_access_key_id_configured"`
	AliyunAccessKeySecretConfigured bool                               `json:"aliyun_access_key_secret_configured"`
	OAuthProviders                  map[string]SubsiteOAuthProviderDTO `json:"oauth_providers"`
	SMTPMode                        string                             `json:"smtp_mode"`
	SMTPProvider                    string                             `json:"smtp_provider"`
	SMTPCloudflareAccountID         string                             `json:"smtp_cloudflare_account_id"`
	SMTPHost                        string                             `json:"smtp_host"`
	SMTPPort                        int                                `json:"smtp_port"`
	SMTPUsername                    string                             `json:"smtp_username"`
	SMTPFromEmail                   string                             `json:"smtp_from_email"`
	SMTPFromName                    string                             `json:"smtp_from_name"`
	SMTPUseTLS                      bool                               `json:"smtp_use_tls"`
	SMTPPasswordConfigured          bool                               `json:"smtp_password_configured"`
	EmailVerifyEnabled              bool                               `json:"email_verify_enabled"`
	AdminDisabledCaptcha            bool                               `json:"admin_disabled_captcha"`
	AdminDisabledOAuth              bool                               `json:"admin_disabled_oauth"`
	AdminDisabledSMTP               bool                               `json:"admin_disabled_smtp"`
	AdminResetReason                string                             `json:"admin_reset_reason"`
	AdminUpdatedBy                  *int64                             `json:"admin_updated_by,omitempty"`
	UpdatedAt                       *time.Time                         `json:"updated_at,omitempty"`
}

type SubsiteOAuthProviderDTO struct {
	Provider                string `json:"provider"`
	Mode                    string `json:"mode"`
	ClientID                string `json:"client_id"`
	ClientSecretConfigured  bool   `json:"client_secret_configured"`
	Scopes                  string `json:"scopes"`
	CallbackURL             string `json:"callback_url,omitempty"`
	ProviderName            string `json:"provider_name,omitempty"`
	IssuerURL               string `json:"issuer_url,omitempty"`
	DiscoveryURL            string `json:"discovery_url,omitempty"`
	AuthorizeURL            string `json:"authorize_url,omitempty"`
	TokenURL                string `json:"token_url,omitempty"`
	UserInfoURL             string `json:"userinfo_url,omitempty"`
	JWKSURL                 string `json:"jwks_url,omitempty"`
	TokenAuthMethod         string `json:"token_auth_method,omitempty"`
	UsePKCE                 *bool  `json:"use_pkce,omitempty"`
	ValidateIDToken         *bool  `json:"validate_id_token,omitempty"`
	AllowedSigningAlgs      string `json:"allowed_signing_algs,omitempty"`
	ClockSkewSeconds        int    `json:"clock_skew_seconds,omitempty"`
	RequireEmailVerified    bool   `json:"require_email_verified,omitempty"`
	UserInfoEmailPath       string `json:"userinfo_email_path,omitempty"`
	UserInfoIDPath          string `json:"userinfo_id_path,omitempty"`
	UserInfoUsernamePath    string `json:"userinfo_username_path,omitempty"`
	OpenEnabled             bool   `json:"open_enabled,omitempty"`
	OpenAppID               string `json:"open_app_id,omitempty"`
	OpenAppSecretConfigured bool   `json:"open_app_secret_configured,omitempty"`
	MPEnabled               bool   `json:"mp_enabled,omitempty"`
	MPAppID                 string `json:"mp_app_id,omitempty"`
	MPAppSecretConfigured   bool   `json:"mp_app_secret_configured,omitempty"`
	CorpRestrictionPolicy   string `json:"corp_restriction_policy,omitempty"`
	InternalCorpID          string `json:"internal_corp_id,omitempty"`
}

type SubsiteCaptchaUpdateInput struct {
	CaptchaProvider       string `json:"captcha_provider"`
	TurnstileSiteKey      string `json:"turnstile_site_key"`
	TurnstileSecretKey    string `json:"turnstile_secret_key"`
	TencentAppID          string `json:"tencent_app_id"`
	TencentRegion         string `json:"tencent_region"`
	TencentAppSecretKey   string `json:"tencent_app_secret_key"`
	TencentCloudSecretID  string `json:"tencent_cloud_secret_id"`
	TencentCloudSecretKey string `json:"tencent_cloud_secret_key"`
	AliyunSceneID         string `json:"aliyun_scene_id"`
	AliyunPrefix          string `json:"aliyun_prefix"`
	AliyunRegion          string `json:"aliyun_region"`
	AliyunAccessKeyID     string `json:"aliyun_access_key_id"`
	AliyunAccessKeySecret string `json:"aliyun_access_key_secret"`
}

type SubsiteOAuthProviderUpdateInput struct {
	Mode                  string `json:"mode"`
	ClientID              string `json:"client_id"`
	ClientSecret          string `json:"client_secret"`
	Scopes                string `json:"scopes"`
	ProviderName          string `json:"provider_name"`
	IssuerURL             string `json:"issuer_url"`
	DiscoveryURL          string `json:"discovery_url"`
	AuthorizeURL          string `json:"authorize_url"`
	TokenURL              string `json:"token_url"`
	UserInfoURL           string `json:"userinfo_url"`
	JWKSURL               string `json:"jwks_url"`
	TokenAuthMethod       string `json:"token_auth_method"`
	UsePKCE               *bool  `json:"use_pkce"`
	ValidateIDToken       *bool  `json:"validate_id_token"`
	AllowedSigningAlgs    string `json:"allowed_signing_algs"`
	ClockSkewSeconds      int    `json:"clock_skew_seconds"`
	RequireEmailVerified  bool   `json:"require_email_verified"`
	UserInfoEmailPath     string `json:"userinfo_email_path"`
	UserInfoIDPath        string `json:"userinfo_id_path"`
	UserInfoUsernamePath  string `json:"userinfo_username_path"`
	OpenEnabled           bool   `json:"open_enabled"`
	OpenAppID             string `json:"open_app_id"`
	OpenAppSecret         string `json:"open_app_secret"`
	MPEnabled             bool   `json:"mp_enabled"`
	MPAppID               string `json:"mp_app_id"`
	MPAppSecret           string `json:"mp_app_secret"`
	CorpRestrictionPolicy string `json:"corp_restriction_policy"`
	InternalCorpID        string `json:"internal_corp_id"`
}

type SubsiteSMTPUpdateInput struct {
	SMTPMode                string `json:"smtp_mode"`
	SMTPProvider            string `json:"smtp_provider"`
	SMTPCloudflareAccountID string `json:"smtp_cloudflare_account_id"`
	SMTPHost                string `json:"smtp_host"`
	SMTPPort                int    `json:"smtp_port"`
	SMTPUsername            string `json:"smtp_username"`
	SMTPFromEmail           string `json:"smtp_from_email"`
	SMTPFromName            string `json:"smtp_from_name"`
	SMTPUseTLS              bool   `json:"smtp_use_tls"`
	SMTPPassword            string `json:"smtp_password"`
	EmailVerifyEnabled      *bool  `json:"email_verify_enabled,omitempty"`
}

type SubsiteSMTPTestInput struct {
	SMTPProvider            string `json:"smtp_provider"`
	SMTPCloudflareAccountID string `json:"smtp_cloudflare_account_id"`
	SMTPHost                string `json:"smtp_host"`
	SMTPPort                int    `json:"smtp_port"`
	SMTPUsername            string `json:"smtp_username"`
	SMTPFromEmail           string `json:"smtp_from_email"`
	SMTPFromName            string `json:"smtp_from_name"`
	SMTPUseTLS              bool   `json:"smtp_use_tls"`
	SMTPPassword            string `json:"smtp_password"`
	ToEmail                 string `json:"to_email"`
}

type SubsiteSecurityRepository interface {
	GetBySubsiteID(ctx context.Context, subsiteID int64) (*SubsiteSecurityConfig, error)
	Upsert(ctx context.Context, cfg *SubsiteSecurityConfig) error
	AdminResetOrDisable(ctx context.Context, subsiteID, adminUserID int64, scope, mode, reason string) (*SubsiteSecurityConfig, error)
}

type subsiteSecurityScopedSaver interface {
	UpsertScopeAtomic(ctx context.Context, subsiteID int64, mutate func(current *SubsiteSecurityConfig) error) (*SubsiteSecurityConfig, error)
}

type subsiteSecuritySMTPReader interface {
	GetSMTPSettingsBySubsiteID(ctx context.Context, subsiteID int64) (mode string, cfg *email.SMTPConfig, adminDisabled bool, err error)
}

type SubsiteSecurityReader interface {
	GetPublicSecurity(ctx context.Context, subsiteID int64) (*SubsitePublicSecurity, error)
	GetCaptchaConfig(ctx context.Context, subsiteID int64) (CaptchaProviderConfig, error)
	GetOAuthProviderConfig(ctx context.Context, subsiteID int64, provider string) (*SubsiteResolvedOAuthConfig, error)
	GetSMTPConfig(ctx context.Context, subsiteID int64) (mode string, cfg *email.SMTPConfig, adminDisabled bool, err error)
}

// SubsiteSecurityVersionStore tracks cross-instance security config cache versions.
type SubsiteSecurityVersionStore interface {
	GetVersion(ctx context.Context, subsiteID int64) (string, bool)
	BumpVersion(ctx context.Context, subsiteID int64) error
}

type SubsiteSecurityService struct {
	repo                 SubsiteSecurityRepository
	subsiteService       *SubsiteService
	turnstileService     *captcha.TurnstileService
	aliyunCaptchaService *captcha.AliyunCaptchaService
	emailService         *email.EmailService
	versionStore         SubsiteSecurityVersionStore

	cache    *gocache.Cache
	cacheMu  sync.Mutex
	localGen uint64
	sf       singleflight.Group
	writeMu  sync.Mutex
}

type cachedSubsiteSecurityEntry struct {
	cfg     *SubsiteSecurityConfig
	version string
}

func NewSubsiteSecurityService(
	repo SubsiteSecurityRepository,
	subsiteService *SubsiteService,
	turnstileService *captcha.TurnstileService,
	aliyunCaptchaService *captcha.AliyunCaptchaService,
	emailService *email.EmailService,
) *SubsiteSecurityService {
	svc := &SubsiteSecurityService{
		repo:                 repo,
		subsiteService:       subsiteService,
		turnstileService:     turnstileService,
		aliyunCaptchaService: aliyunCaptchaService,
		emailService:         emailService,
		cache:                gocache.New(subsiteSecurityCacheTTL, subsiteCacheCleanupInterval),
	}
	if subsiteService != nil {
		subsiteService.OnInvalidate(svc.InvalidateLocalCache)
	}
	return svc
}

func (s *SubsiteSecurityService) SetVersionStore(store SubsiteSecurityVersionStore) {
	if s == nil {
		return
	}
	s.versionStore = store
}

func (s *SubsiteSecurityService) InvalidateLocalCache() {
	if s == nil {
		return
	}
	s.cacheMu.Lock()
	s.localGen++
	if s.cache != nil {
		s.cache.Flush()
	}
	s.cacheMu.Unlock()
}

func (s *SubsiteSecurityService) currentLocalGen() uint64 {
	if s == nil {
		return 0
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	return s.localGen
}

func (s *SubsiteSecurityService) publishCache(cacheKey string, entry *cachedSubsiteSecurityEntry, startGen uint64) {
	if s == nil || s.cache == nil || entry == nil {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.localGen != startGen {
		return
	}
	s.cache.Set(cacheKey, entry, subsiteSecurityCacheTTL)
}

func (s *SubsiteSecurityService) readVersion(ctx context.Context, subsiteID int64) (string, bool) {
	if s == nil || s.versionStore == nil || subsiteID <= 0 {
		return "", false
	}
	return s.versionStore.GetVersion(ctx, subsiteID)
}

func (s *SubsiteSecurityService) bumpVersion(ctx context.Context, subsiteID int64) {
	if s == nil || s.versionStore == nil || subsiteID <= 0 {
		return
	}
	if err := s.versionStore.BumpVersion(ctx, subsiteID); err != nil {
		slog.Warn("subsite security version bump failed", "subsite_id", subsiteID, "error", err)
	}
}

func (s *SubsiteSecurityService) invalidateSubsite(ctx context.Context, subsiteID int64) {
	if s == nil {
		return
	}
	s.bumpVersion(ctx, subsiteID)
	if s.cache != nil && subsiteID > 0 {
		s.cache.Delete(fmt.Sprintf("sec:%d", subsiteID))
	}
	s.InvalidateLocalCache()
	if s.subsiteService != nil {
		s.subsiteService.InvalidateCaches(ctx)
	}
}

func defaultSubsiteSecurityConfig(subsiteID int64) *SubsiteSecurityConfig {
	return &SubsiteSecurityConfig{
		SubsiteID:       subsiteID,
		CaptchaProvider: SubsiteCaptchaProviderDisabled,
		CaptchaPublic: SubsiteCaptchaPublicConfig{
			TencentRegion: captcha.TencentCaptchaRegionCN,
			AliyunRegion:  captcha.AliyunCaptchaRegionCN,
		},
		OAuthConfigs: make(map[string]SubsiteOAuthProviderConfig),
		OAuthSecrets: make(map[string]SubsiteOAuthProviderSecret),
		SMTPMode:     SubsiteSMTPModeInheritPlatform,
		SMTPProvider: email.EmailRelayProviderSMTP,
		SMTPPort:     587,
		SMTPUseTLS:   true,
	}
}

func CloneSubsiteSecurityConfig(in *SubsiteSecurityConfig) *SubsiteSecurityConfig {
	if in == nil {
		return nil
	}
	cp := *in
	cp.OAuthConfigs = make(map[string]SubsiteOAuthProviderConfig, len(in.OAuthConfigs))
	for k, v := range in.OAuthConfigs {
		item := v
		if v.UsePKCE != nil {
			b := *v.UsePKCE
			item.UsePKCE = &b
		}
		if v.ValidateIDToken != nil {
			b := *v.ValidateIDToken
			item.ValidateIDToken = &b
		}
		cp.OAuthConfigs[k] = item
	}
	cp.OAuthSecrets = make(map[string]SubsiteOAuthProviderSecret, len(in.OAuthSecrets))
	for k, v := range in.OAuthSecrets {
		cp.OAuthSecrets[k] = v
	}
	if in.AdminUpdatedBy != nil {
		v := *in.AdminUpdatedBy
		cp.AdminUpdatedBy = &v
	}
	return &cp
}

func normalizeSubsiteCaptchaProvider(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SubsiteCaptchaProviderTurnstile:
		return SubsiteCaptchaProviderTurnstile
	case SubsiteCaptchaProviderTencent:
		return SubsiteCaptchaProviderTencent
	case SubsiteCaptchaProviderAliyun:
		return SubsiteCaptchaProviderAliyun
	default:
		return SubsiteCaptchaProviderDisabled
	}
}

func normalizeSubsiteOAuthMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SubsiteOAuthModeInheritPlatform:
		return SubsiteOAuthModeInheritPlatform
	case SubsiteOAuthModeCustom:
		return SubsiteOAuthModeCustom
	default:
		return SubsiteOAuthModeDisabled
	}
}

func normalizeSubsiteOAuthProvider(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SubsiteOAuthProviderGitHub:
		return SubsiteOAuthProviderGitHub, true
	case SubsiteOAuthProviderGoogle:
		return SubsiteOAuthProviderGoogle, true
	case SubsiteOAuthProviderLinuxDo:
		return SubsiteOAuthProviderLinuxDo, true
	case SubsiteOAuthProviderOIDC:
		return SubsiteOAuthProviderOIDC, true
	case SubsiteOAuthProviderWeChat:
		return SubsiteOAuthProviderWeChat, true
	case SubsiteOAuthProviderDingTalk:
		return SubsiteOAuthProviderDingTalk, true
	default:
		return "", false
	}
}

func normalizeSubsiteSMTPMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SubsiteSMTPModeCustom:
		return SubsiteSMTPModeCustom
	case SubsiteSMTPModeDisabled:
		return SubsiteSMTPModeDisabled
	default:
		return SubsiteSMTPModeInheritPlatform
	}
}

func (s *SubsiteSecurityService) loadConfig(ctx context.Context, subsiteID int64) (*SubsiteSecurityConfig, error) {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return defaultSubsiteSecurityConfig(subsiteID), nil
	}
	cacheKey := fmt.Sprintf("sec:%d", subsiteID)
	redisVer, hasRedisVer := s.readVersion(ctx, subsiteID)
	if s.cache != nil {
		if cached, hit := s.cache.Get(cacheKey); hit {
			if entry, ok := cached.(*cachedSubsiteSecurityEntry); ok && entry != nil && entry.cfg != nil {
				if !hasRedisVer || entry.version == redisVer {
					return CloneSubsiteSecurityConfig(entry.cfg), nil
				}
				s.cache.Delete(cacheKey)
			}
		}
	}

	startGen := s.currentLocalGen()
	sfKey := fmt.Sprintf("%s:g:%d", cacheKey, startGen)
	if hasRedisVer {
		sfKey = fmt.Sprintf("%s:v:%s:g:%d", cacheKey, redisVer, startGen)
	}
	val, err, _ := s.sf.Do(sfKey, func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		fetchVer, fetchHasVer := s.readVersion(sfCtx, subsiteID)
		if !fetchHasVer {
			fetchVer = redisVer
		}
		cfg, repoErr := s.repo.GetBySubsiteID(sfCtx, subsiteID)
		if repoErr != nil {
			if errors.Is(repoErr, ErrSubsiteSecurityNotFound) {
				def := defaultSubsiteSecurityConfig(subsiteID)
				s.publishCache(cacheKey, &cachedSubsiteSecurityEntry{
					cfg:     CloneSubsiteSecurityConfig(def),
					version: fetchVer,
				}, startGen)
				return def, nil
			}
			return nil, repoErr
		}
		if cfg == nil {
			def := defaultSubsiteSecurityConfig(subsiteID)
			s.publishCache(cacheKey, &cachedSubsiteSecurityEntry{
				cfg:     CloneSubsiteSecurityConfig(def),
				version: fetchVer,
			}, startGen)
			return def, nil
		}
		normalizeLoadedSubsiteSecurityConfig(cfg)
		s.publishCache(cacheKey, &cachedSubsiteSecurityEntry{
			cfg:     CloneSubsiteSecurityConfig(cfg),
			version: fetchVer,
		}, startGen)
		return cfg, nil
	})
	if err != nil {
		return nil, err
	}
	cfg, ok := val.(*SubsiteSecurityConfig)
	if !ok || cfg == nil {
		return defaultSubsiteSecurityConfig(subsiteID), nil
	}
	return CloneSubsiteSecurityConfig(cfg), nil
}

func effectiveSubsiteSMTPProvider(cfg *SubsiteSecurityConfig) string {
	if cfg == nil {
		return email.EmailRelayProviderSMTP
	}
	provider := email.NormalizeEmailRelayProvider(cfg.SMTPProvider)
	// Mixed-version safety: new Cloudflare writers always clear SMTPHost; a non-empty
	// SMTPHost means a pre-upgrade SMTP writer replaced smtp_password_enc with an SMTP
	// password while leaving smtp_provider='cloudflare' untouched, so treat it as SMTP.
	if provider == email.EmailRelayProviderCloudflare && strings.TrimSpace(cfg.SMTPHost) != "" {
		return email.EmailRelayProviderSMTP
	}
	return provider
}

func normalizeLoadedSubsiteSecurityConfig(cfg *SubsiteSecurityConfig) {
	if cfg == nil {
		return
	}
	cfg.CaptchaProvider = normalizeSubsiteCaptchaProvider(cfg.CaptchaProvider)
	cfg.CaptchaPublic.TencentRegion = captcha.NormalizeTencentCaptchaRegion(cfg.CaptchaPublic.TencentRegion)
	cfg.CaptchaPublic.AliyunRegion = captcha.NormalizeAliyunCaptchaRegion(cfg.CaptchaPublic.AliyunRegion)
	if cfg.OAuthConfigs == nil {
		cfg.OAuthConfigs = make(map[string]SubsiteOAuthProviderConfig)
	}
	if cfg.OAuthSecrets == nil {
		cfg.OAuthSecrets = make(map[string]SubsiteOAuthProviderSecret)
	}
	cfg.SMTPMode = normalizeSubsiteSMTPMode(cfg.SMTPMode)
	cfg.SMTPProvider = email.NormalizeEmailRelayProvider(cfg.SMTPProvider)
	cfg.SMTPCloudflareAccountID = strings.ToLower(strings.TrimSpace(cfg.SMTPCloudflareAccountID))
	if cfg.SMTPPort <= 0 || cfg.SMTPPort > 65535 {
		cfg.SMTPPort = 587
	}
}

func (s *SubsiteSecurityService) mutateConfig(ctx context.Context, subsiteID int64, mutate func(cfg *SubsiteSecurityConfig) error) (*SubsiteSecurityConfig, error) {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return nil, ErrServiceUnavailable
	}
	if atomicSaver, ok := s.repo.(subsiteSecurityScopedSaver); ok {
		updated, err := atomicSaver.UpsertScopeAtomic(ctx, subsiteID, func(cur *SubsiteSecurityConfig) error {
			normalizeLoadedSubsiteSecurityConfig(cur)
			return mutate(cur)
		})
		if err != nil {
			return nil, err
		}
		normalizeLoadedSubsiteSecurityConfig(updated)
		s.invalidateSubsite(ctx, subsiteID)
		return CloneSubsiteSecurityConfig(updated), nil
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	cur, err := s.repo.GetBySubsiteID(ctx, subsiteID)
	if err != nil {
		if errors.Is(err, ErrSubsiteSecurityNotFound) {
			cur = defaultSubsiteSecurityConfig(subsiteID)
		} else {
			return nil, err
		}
	}
	if cur == nil {
		cur = defaultSubsiteSecurityConfig(subsiteID)
	}
	normalizeLoadedSubsiteSecurityConfig(cur)
	if err := mutate(cur); err != nil {
		return nil, err
	}
	if err := s.repo.Upsert(ctx, cur); err != nil {
		return nil, err
	}
	s.invalidateSubsite(ctx, subsiteID)
	return CloneSubsiteSecurityConfig(cur), nil
}

func (s *SubsiteSecurityService) primaryDomainHint(ctx context.Context, subsiteID int64) string {
	if s == nil || s.subsiteService == nil || subsiteID <= 0 {
		return ""
	}
	if tenant, ok := s.subsiteService.GetActiveTenantByID(ctx, subsiteID); ok && tenant != nil {
		if dom := strings.TrimSpace(tenant.Domain); dom != "" {
			return dom
		}
	}
	if s.subsiteService.Repository() != nil {
		if dom, err := s.subsiteService.Repository().GetPrimaryActiveDomain(ctx, subsiteID); err == nil {
			return strings.TrimSpace(dom)
		}
	}
	return ""
}

func (s *SubsiteSecurityService) toDTO(ctx context.Context, cfg *SubsiteSecurityConfig) *SubsiteSecurityConfigDTO {
	if cfg == nil {
		cfg = defaultSubsiteSecurityConfig(0)
	}
	normalizeLoadedSubsiteSecurityConfig(cfg)
	primaryDomain := s.primaryDomainHint(ctx, cfg.SubsiteID)

	oauthDTOs := make(map[string]SubsiteOAuthProviderDTO, len(subsiteOAuthProviderOrder))
	for _, p := range subsiteOAuthProviderOrder {
		pc := cfg.OAuthConfigs[p]
		ps := cfg.OAuthSecrets[p]
		mode := normalizeSubsiteOAuthMode(pc.Mode)
		dtoItem := SubsiteOAuthProviderDTO{
			Provider:                p,
			Mode:                    mode,
			ClientID:                pc.ClientID,
			ClientSecretConfigured:  strings.TrimSpace(ps.ClientSecret) != "",
			Scopes:                  pc.Scopes,
			ProviderName:            pc.ProviderName,
			IssuerURL:               pc.IssuerURL,
			DiscoveryURL:            pc.DiscoveryURL,
			AuthorizeURL:            pc.AuthorizeURL,
			TokenURL:                pc.TokenURL,
			UserInfoURL:             pc.UserInfoURL,
			JWKSURL:                 pc.JWKSURL,
			TokenAuthMethod:         pc.TokenAuthMethod,
			UsePKCE:                 pc.UsePKCE,
			ValidateIDToken:         pc.ValidateIDToken,
			AllowedSigningAlgs:      pc.AllowedSigningAlgs,
			ClockSkewSeconds:        pc.ClockSkewSeconds,
			RequireEmailVerified:    pc.RequireEmailVerified,
			UserInfoEmailPath:       pc.UserInfoEmailPath,
			UserInfoIDPath:          pc.UserInfoIDPath,
			UserInfoUsernamePath:    pc.UserInfoUsernamePath,
			OpenEnabled:             pc.OpenEnabled,
			OpenAppID:               pc.OpenAppID,
			OpenAppSecretConfigured: strings.TrimSpace(ps.OpenAppSecret) != "",
			MPEnabled:               pc.MPEnabled,
			MPAppID:                 pc.MPAppID,
			MPAppSecretConfigured:   strings.TrimSpace(ps.MPAppSecret) != "",
			CorpRestrictionPolicy:   pc.CorpRestrictionPolicy,
			InternalCorpID:          pc.InternalCorpID,
		}
		if primaryDomain != "" {
			dtoItem.CallbackURL = "https://" + primaryDomain + "/api/v1/auth/oauth/" + p + "/callback"
		}
		oauthDTOs[p] = dtoItem
	}

	var updatedAt *time.Time
	if !cfg.UpdatedAt.IsZero() {
		t := cfg.UpdatedAt
		updatedAt = &t
	}

	return &SubsiteSecurityConfigDTO{
		SubsiteID:                       cfg.SubsiteID,
		CaptchaProvider:                 cfg.CaptchaProvider,
		TurnstileSiteKey:                cfg.CaptchaPublic.TurnstileSiteKey,
		TurnstileSecretKeyConfigured:    strings.TrimSpace(cfg.CaptchaSecrets.TurnstileSecretKey) != "",
		TencentAppID:                    cfg.CaptchaPublic.TencentAppID,
		TencentRegion:                   captcha.NormalizeTencentCaptchaRegion(cfg.CaptchaPublic.TencentRegion),
		TencentAppSecretKeyConfigured:   strings.TrimSpace(cfg.CaptchaSecrets.TencentAppSecretKey) != "",
		TencentCloudSecretIDConfigured:  strings.TrimSpace(cfg.CaptchaSecrets.TencentCloudSecretID) != "",
		TencentCloudSecretKeyConfigured: strings.TrimSpace(cfg.CaptchaSecrets.TencentCloudSecretKey) != "",
		AliyunSceneID:                   cfg.CaptchaPublic.AliyunSceneID,
		AliyunPrefix:                    cfg.CaptchaPublic.AliyunPrefix,
		AliyunRegion:                    captcha.NormalizeAliyunCaptchaRegion(cfg.CaptchaPublic.AliyunRegion),
		AliyunAccessKeyIDConfigured:     strings.TrimSpace(cfg.CaptchaSecrets.AliyunAccessKeyID) != "",
		AliyunAccessKeySecretConfigured: strings.TrimSpace(cfg.CaptchaSecrets.AliyunAccessKeySecret) != "",
		OAuthProviders:                  oauthDTOs,
		SMTPMode:                        cfg.SMTPMode,
		SMTPProvider:                    effectiveSubsiteSMTPProvider(cfg),
		SMTPCloudflareAccountID:         strings.ToLower(strings.TrimSpace(cfg.SMTPCloudflareAccountID)),
		SMTPHost:                        cfg.SMTPHost,
		SMTPPort:                        cfg.SMTPPort,
		SMTPUsername:                    cfg.SMTPUsername,
		SMTPFromEmail:                   cfg.SMTPFromEmail,
		SMTPFromName:                    cfg.SMTPFromName,
		SMTPUseTLS:                      cfg.SMTPUseTLS,
		SMTPPasswordConfigured:          strings.TrimSpace(cfg.SMTPPassword) != "",
		EmailVerifyEnabled:              cfg.EmailVerifyEnabled,
		AdminDisabledCaptcha:            cfg.AdminDisabledCaptcha,
		AdminDisabledOAuth:              cfg.AdminDisabledOAuth,
		AdminDisabledSMTP:               cfg.AdminDisabledSMTP,
		AdminResetReason:                cfg.AdminResetReason,
		AdminUpdatedBy:                  cfg.AdminUpdatedBy,
		UpdatedAt:                       updatedAt,
	}
}

func (s *SubsiteSecurityService) recordAudit(ctx context.Context, subsiteID, actorUserID int64, action, targetID string, detail map[string]any, ipAddr string) {
	if s == nil || s.subsiteService == nil || s.subsiteService.Repository() == nil || subsiteID <= 0 || actorUserID <= 0 {
		return
	}
	cleaned := sanitizeSubsiteAuditDetail(detail)
	if cleaned == nil {
		cleaned = map[string]any{}
	}
	entry := &SubsiteAuditLog{
		SubsiteID:   subsiteID,
		ActorUserID: actorUserID,
		Action:      SanitizeSubsitePlainText(action, 100),
		TargetType:  "security_config",
		TargetID:    SanitizeSubsitePlainText(targetID, 128),
		DetailJSON:  cleaned,
		IP:          SanitizeSubsitePlainText(ipAddr, 64),
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = s.subsiteService.Repository().CreateAuditLog(auditCtx, entry)
}

func (s *SubsiteSecurityService) GetSecurityConfigDTO(ctx context.Context, subsiteID int64) (*SubsiteSecurityConfigDTO, error) {
	if subsiteID <= 0 {
		return nil, ErrSubsiteNotFound
	}
	cfg, err := s.loadConfig(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	return s.toDTO(ctx, cfg), nil
}

// --- SubsiteSecurityReader implementation ---

func isSubsiteOAuthCustomReady(provider string, pc SubsiteOAuthProviderConfig, ps SubsiteOAuthProviderSecret) bool {
	if normalizeSubsiteOAuthMode(pc.Mode) != SubsiteOAuthModeCustom {
		return false
	}
	switch provider {
	case SubsiteOAuthProviderGitHub, SubsiteOAuthProviderGoogle, SubsiteOAuthProviderDingTalk:
		return strings.TrimSpace(pc.ClientID) != "" && strings.TrimSpace(ps.ClientSecret) != ""
	case SubsiteOAuthProviderLinuxDo:
		if strings.TrimSpace(pc.ClientID) == "" {
			return false
		}
		if strings.ToLower(strings.TrimSpace(pc.TokenAuthMethod)) == "none" {
			return true
		}
		return strings.TrimSpace(ps.ClientSecret) != ""
	case SubsiteOAuthProviderOIDC:
		if strings.TrimSpace(pc.ClientID) == "" || strings.TrimSpace(pc.IssuerURL) == "" {
			return false
		}
		if strings.ToLower(strings.TrimSpace(pc.TokenAuthMethod)) == "none" {
			return true
		}
		return strings.TrimSpace(ps.ClientSecret) != ""
	case SubsiteOAuthProviderWeChat:
		openReady := pc.OpenEnabled && strings.TrimSpace(pc.OpenAppID) != "" && strings.TrimSpace(ps.OpenAppSecret) != ""
		mpReady := pc.MPEnabled && strings.TrimSpace(pc.MPAppID) != "" && strings.TrimSpace(ps.MPAppSecret) != ""
		return openReady || mpReady
	default:
		return false
	}
}

func (s *SubsiteSecurityService) GetPublicSecurity(ctx context.Context, subsiteID int64) (*SubsitePublicSecurity, error) {
	cfg, err := s.loadConfig(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	smtpDisabled := !cfg.AdminDisabledSMTP && normalizeSubsiteSMTPMode(cfg.SMTPMode) == SubsiteSMTPModeDisabled
	out := &SubsitePublicSecurity{
		CaptchaProvider:      cfg.CaptchaProvider,
		AdminDisabledCaptcha: cfg.AdminDisabledCaptcha,
		TurnstileSiteKey:     cfg.CaptchaPublic.TurnstileSiteKey,
		TencentAppID:         cfg.CaptchaPublic.TencentAppID,
		TencentRegion:        captcha.NormalizeTencentCaptchaRegion(cfg.CaptchaPublic.TencentRegion),
		AliyunSceneID:        cfg.CaptchaPublic.AliyunSceneID,
		AliyunPrefix:         cfg.CaptchaPublic.AliyunPrefix,
		AliyunRegion:         captcha.NormalizeAliyunCaptchaRegion(cfg.CaptchaPublic.AliyunRegion),
		AdminDisabledOAuth:   cfg.AdminDisabledOAuth,
		OAuthProviders:       make(map[string]SubsitePublicOAuthProvider, len(subsiteOAuthProviderOrder)),
		EmailVerifyEnabled:   cfg.EmailVerifyEnabled && !smtpDisabled && !cfg.AdminDisabledSMTP,
		SMTPDisabled:         smtpDisabled,
	}
	for _, p := range subsiteOAuthProviderOrder {
		pc := cfg.OAuthConfigs[p]
		ps := cfg.OAuthSecrets[p]
		mode := normalizeSubsiteOAuthMode(pc.Mode)
		if cfg.AdminDisabledOAuth {
			mode = SubsiteOAuthModeDisabled
		}
		item := SubsitePublicOAuthProvider{
			Mode:         mode,
			ProviderName: pc.ProviderName,
		}
		if mode == SubsiteOAuthModeCustom {
			item.Ready = isSubsiteOAuthCustomReady(p, pc, ps)
			if p == SubsiteOAuthProviderWeChat {
				item.OpenEnabled = pc.OpenEnabled && strings.TrimSpace(pc.OpenAppID) != "" && strings.TrimSpace(ps.OpenAppSecret) != ""
				item.MPEnabled = pc.MPEnabled && strings.TrimSpace(pc.MPAppID) != "" && strings.TrimSpace(ps.MPAppSecret) != ""
			}
		}
		out.OAuthProviders[p] = item
	}
	return out, nil
}

func (s *SubsiteSecurityService) GetCaptchaConfig(ctx context.Context, subsiteID int64) (CaptchaProviderConfig, error) {
	cfg, err := s.loadConfig(ctx, subsiteID)
	if err != nil {
		return CaptchaProviderConfig{}, err
	}
	if cfg.AdminDisabledCaptcha || cfg.CaptchaProvider == SubsiteCaptchaProviderDisabled {
		return CaptchaProviderConfig{}, nil
	}
	switch cfg.CaptchaProvider {
	case SubsiteCaptchaProviderTurnstile:
		return CaptchaProviderConfig{
			TurnstileEnabled:   true,
			TurnstileSecretKey: cfg.CaptchaSecrets.TurnstileSecretKey,
		}, nil
	case SubsiteCaptchaProviderTencent:
		return CaptchaProviderConfig{
			Tencent: TencentCaptchaConfig{
				Enabled:        true,
				AppID:          cfg.CaptchaPublic.TencentAppID,
				AppSecretKey:   cfg.CaptchaSecrets.TencentAppSecretKey,
				CloudSecretID:  cfg.CaptchaSecrets.TencentCloudSecretID,
				CloudSecretKey: cfg.CaptchaSecrets.TencentCloudSecretKey,
				Region:         captcha.NormalizeTencentCaptchaRegion(cfg.CaptchaPublic.TencentRegion),
			},
		}, nil
	case SubsiteCaptchaProviderAliyun:
		return CaptchaProviderConfig{
			Aliyun: AliyunCaptchaConfig{
				Enabled:         true,
				AccessKeyID:     cfg.CaptchaSecrets.AliyunAccessKeyID,
				AccessKeySecret: cfg.CaptchaSecrets.AliyunAccessKeySecret,
				SceneID:         cfg.CaptchaPublic.AliyunSceneID,
				Region:          captcha.NormalizeAliyunCaptchaRegion(cfg.CaptchaPublic.AliyunRegion),
			},
		}, nil
	default:
		return CaptchaProviderConfig{}, nil
	}
}

func (s *SubsiteSecurityService) GetOAuthProviderConfig(ctx context.Context, subsiteID int64, provider string) (*SubsiteResolvedOAuthConfig, error) {
	normProvider, ok := normalizeSubsiteOAuthProvider(provider)
	if !ok {
		return nil, ErrSubsiteOAuthConfigInvalid
	}
	cfg, err := s.loadConfig(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	pc := cfg.OAuthConfigs[normProvider]
	ps := cfg.OAuthSecrets[normProvider]
	mode := normalizeSubsiteOAuthMode(pc.Mode)
	if cfg.AdminDisabledOAuth {
		mode = SubsiteOAuthModeDisabled
	}
	return &SubsiteResolvedOAuthConfig{
		Provider:      normProvider,
		Mode:          mode,
		AdminDisabled: cfg.AdminDisabledOAuth,
		Config:        pc,
		Secret:        ps,
	}, nil
}

func resolveSMTPConfigFromSecurityConfig(cfg *SubsiteSecurityConfig) (string, *email.SMTPConfig, bool, error) {
	if cfg == nil {
		return SubsiteSMTPModeInheritPlatform, nil, false, nil
	}
	normalizeLoadedSubsiteSecurityConfig(cfg)
	if cfg.AdminDisabledSMTP {
		return SubsiteSMTPModeInheritPlatform, nil, true, nil
	}
	mode := normalizeSubsiteSMTPMode(cfg.SMTPMode)
	if mode != SubsiteSMTPModeCustom {
		return mode, nil, false, nil
	}
	if effectiveSubsiteSMTPProvider(cfg) == email.EmailRelayProviderCloudflare {
		accountID := strings.ToLower(strings.TrimSpace(cfg.SMTPCloudflareAccountID))
		if !email.IsValidCloudflareAccountID(accountID) || strings.TrimSpace(cfg.SMTPPassword) == "" || strings.TrimSpace(cfg.SMTPFromEmail) == "" {
			return SubsiteSMTPModeInheritPlatform, nil, false, nil
		}
		return SubsiteSMTPModeCustom, &email.SMTPConfig{
			Provider:  email.EmailRelayProviderCloudflare,
			AccountID: accountID,
			Password:  cfg.SMTPPassword,
			From:      cfg.SMTPFromEmail,
			FromName:  cfg.SMTPFromName,
		}, false, nil
	}
	if strings.TrimSpace(cfg.SMTPHost) == "" {
		return SubsiteSMTPModeInheritPlatform, nil, false, nil
	}
	return SubsiteSMTPModeCustom, &email.SMTPConfig{
		Provider: email.EmailRelayProviderSMTP,
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		Username: cfg.SMTPUsername,
		Password: cfg.SMTPPassword,
		From:     cfg.SMTPFromEmail,
		FromName: cfg.SMTPFromName,
		UseTLS:   cfg.SMTPUseTLS,
	}, false, nil
}

func (s *SubsiteSecurityService) GetSMTPConfig(ctx context.Context, subsiteID int64) (string, *email.SMTPConfig, bool, error) {
	cfg, err := s.loadConfig(ctx, subsiteID)
	if err != nil {
		if smtpReader, ok := s.repo.(subsiteSecuritySMTPReader); ok {
			return smtpReader.GetSMTPSettingsBySubsiteID(ctx, subsiteID)
		}
		return "", nil, false, err
	}
	return resolveSMTPConfigFromSecurityConfig(cfg)
}

// GetFreshSMTPConfig bypasses local in-memory caching and loads the authoritative
// SMTP configuration directly from the backing repository. Used by high-risk custom
// recipient alert delivery so an unreadable Redis version store can never serve a
// stale custom SMTP config after revocation. Fails closed on missing repo or errors.
func (s *SubsiteSecurityService) GetFreshSMTPConfig(ctx context.Context, subsiteID int64) (string, *email.SMTPConfig, bool, error) {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return "", nil, false, ErrServiceUnavailable
	}
	cfg, err := s.repo.GetBySubsiteID(ctx, subsiteID)
	if err != nil {
		if errors.Is(err, ErrSubsiteSecurityNotFound) {
			return SubsiteSMTPModeInheritPlatform, nil, false, nil
		}
		if smtpReader, ok := s.repo.(subsiteSecuritySMTPReader); ok {
			return smtpReader.GetSMTPSettingsBySubsiteID(ctx, subsiteID)
		}
		return "", nil, false, err
	}
	return resolveSMTPConfigFromSecurityConfig(CloneSubsiteSecurityConfig(cfg))
}

// --- Owner Updates & Admin Governance ---

func (s *SubsiteSecurityService) UpdateCaptchaConfig(
	ctx context.Context,
	subsiteID, actorUserID int64,
	input SubsiteCaptchaUpdateInput,
	ipAddr string,
) (*SubsiteSecurityConfigDTO, error) {
	rawProv := strings.ToLower(strings.TrimSpace(input.CaptchaProvider))
	if rawProv == "" {
		rawProv = SubsiteCaptchaProviderDisabled
	}
	switch rawProv {
	case SubsiteCaptchaProviderDisabled, SubsiteCaptchaProviderTurnstile, SubsiteCaptchaProviderTencent, SubsiteCaptchaProviderAliyun:
	default:
		return nil, ErrSubsiteCaptchaConfigInvalid
	}

	// Pre-validate external Captcha credentials OUTSIDE UpsertScopeAtomic's FOR UPDATE
	// DB transaction so outbound HTTPS latency never holds PostgreSQL row locks.
	var validatedTurnstileSecret string
	var validatedAliyunAK, validatedAliyunSK string
	switch rawProv {
	case SubsiteCaptchaProviderTurnstile:
		siteKey := strings.TrimSpace(input.TurnstileSiteKey)
		newSecret := strings.TrimSpace(input.TurnstileSecretKey)
		if hasUnsafeSubsiteChars(siteKey) || hasUnsafeSubsiteChars(newSecret) || siteKey == "" {
			return nil, ErrSubsiteCaptchaConfigInvalid
		}
		if newSecret != "" {
			curCfg, loadErr := s.loadConfig(ctx, subsiteID)
			if loadErr != nil {
				return nil, loadErr
			}
			if curCfg != nil && curCfg.AdminDisabledCaptcha {
				return nil, ErrSubsiteSecurityAdminDisabled
			}
			if s.turnstileService.HasVerifier() {
				if err := s.turnstileService.ValidateSecretKey(ctx, newSecret); err != nil {
					return nil, err
				}
			}
			validatedTurnstileSecret = newSecret
		}

	case SubsiteCaptchaProviderAliyun:
		sceneID := strings.TrimSpace(input.AliyunSceneID)
		prefix := strings.TrimSpace(input.AliyunPrefix)
		rawRegion := strings.TrimSpace(input.AliyunRegion)
		if rawRegion != "" && rawRegion != captcha.AliyunCaptchaRegionCN && rawRegion != captcha.AliyunCaptchaRegionSGP {
			return nil, ErrSubsiteCaptchaConfigInvalid
		}
		region := captcha.NormalizeAliyunCaptchaRegion(rawRegion)
		newAK := strings.TrimSpace(input.AliyunAccessKeyID)
		newSK := strings.TrimSpace(input.AliyunAccessKeySecret)
		if hasUnsafeSubsiteChars(sceneID) || hasUnsafeSubsiteChars(prefix) || hasUnsafeSubsiteChars(newAK) || hasUnsafeSubsiteChars(newSK) {
			return nil, ErrSubsiteCaptchaConfigInvalid
		}
		if sceneID == "" || prefix == "" {
			return nil, ErrSubsiteCaptchaConfigInvalid
		}
		curCfg, loadErr := s.loadConfig(ctx, subsiteID)
		if loadErr != nil {
			return nil, loadErr
		}
		if curCfg == nil {
			curCfg = defaultSubsiteSecurityConfig(subsiteID)
		}
		if curCfg.AdminDisabledCaptcha {
			return nil, ErrSubsiteSecurityAdminDisabled
		}
		prevProv := normalizeSubsiteCaptchaProvider(curCfg.CaptchaProvider)
		sceneOrRegionChanged := prevProv != SubsiteCaptchaProviderAliyun ||
			sceneID != strings.TrimSpace(curCfg.CaptchaPublic.AliyunSceneID) ||
			region != captcha.NormalizeAliyunCaptchaRegion(curCfg.CaptchaPublic.AliyunRegion)
		prefixChanged := prefix != strings.TrimSpace(curCfg.CaptchaPublic.AliyunPrefix)

		ak := ""
		if !sceneOrRegionChanged {
			ak = strings.TrimSpace(curCfg.CaptchaSecrets.AliyunAccessKeyID)
		}
		if newAK != "" {
			ak = newAK
		}
		akChanged := ak != strings.TrimSpace(curCfg.CaptchaSecrets.AliyunAccessKeyID)

		sk := ""
		if !sceneOrRegionChanged && !prefixChanged && !akChanged {
			sk = strings.TrimSpace(curCfg.CaptchaSecrets.AliyunAccessKeySecret)
		}
		if newSK != "" {
			sk = newSK
		}
		if ak == "" || sk == "" {
			return nil, ErrSubsiteCaptchaConfigInvalid
		}
		if s.aliyunCaptchaService.HasVerifier() {
			if err := s.aliyunCaptchaService.ValidateCredentials(ctx, ak, sk, sceneID, region); err != nil {
				return nil, err
			}
		}
		validatedAliyunAK = ak
		validatedAliyunSK = sk
	}

	updated, err := s.mutateConfig(ctx, subsiteID, func(cfg *SubsiteSecurityConfig) error {
		if cfg.AdminDisabledCaptcha {
			return ErrSubsiteSecurityAdminDisabled
		}
		prevProv := normalizeSubsiteCaptchaProvider(cfg.CaptchaProvider)
		providerChanged := rawProv != prevProv

		switch rawProv {
		case SubsiteCaptchaProviderDisabled:
			cfg.CaptchaProvider = SubsiteCaptchaProviderDisabled
			cfg.CaptchaPublic = SubsiteCaptchaPublicConfig{
				TencentRegion: captcha.TencentCaptchaRegionCN,
				AliyunRegion:  captcha.AliyunCaptchaRegionCN,
			}
			cfg.CaptchaSecrets = SubsiteCaptchaSecrets{}
			return nil

		case SubsiteCaptchaProviderTurnstile:
			siteKey := strings.TrimSpace(input.TurnstileSiteKey)
			newSecret := strings.TrimSpace(input.TurnstileSecretKey)
			if hasUnsafeSubsiteChars(siteKey) || hasUnsafeSubsiteChars(newSecret) || siteKey == "" {
				return ErrSubsiteCaptchaConfigInvalid
			}
			secret := ""
			if !providerChanged && siteKey == strings.TrimSpace(cfg.CaptchaPublic.TurnstileSiteKey) {
				secret = strings.TrimSpace(cfg.CaptchaSecrets.TurnstileSecretKey)
			}
			if newSecret != "" {
				secret = validatedTurnstileSecret
				if secret == "" {
					secret = newSecret
				}
			}
			if secret == "" {
				return ErrSubsiteCaptchaConfigInvalid
			}
			cfg.CaptchaProvider = SubsiteCaptchaProviderTurnstile
			cfg.CaptchaPublic = SubsiteCaptchaPublicConfig{
				TurnstileSiteKey: siteKey,
				TencentRegion:    captcha.TencentCaptchaRegionCN,
				AliyunRegion:     captcha.AliyunCaptchaRegionCN,
			}
			cfg.CaptchaSecrets = SubsiteCaptchaSecrets{
				TurnstileSecretKey: secret,
			}
			return nil

		case SubsiteCaptchaProviderTencent:
			appID := strings.TrimSpace(input.TencentAppID)
			rawRegion := strings.TrimSpace(input.TencentRegion)
			if rawRegion != "" && rawRegion != captcha.TencentCaptchaRegionCN && rawRegion != captcha.TencentCaptchaRegionINTL {
				return ErrSubsiteCaptchaConfigInvalid
			}
			region := captcha.NormalizeTencentCaptchaRegion(rawRegion)
			newAppSecret := strings.TrimSpace(input.TencentAppSecretKey)
			newCloudID := strings.TrimSpace(input.TencentCloudSecretID)
			newCloudKey := strings.TrimSpace(input.TencentCloudSecretKey)
			if hasUnsafeSubsiteChars(appID) || hasUnsafeSubsiteChars(newAppSecret) || hasUnsafeSubsiteChars(newCloudID) || hasUnsafeSubsiteChars(newCloudKey) {
				return ErrSubsiteCaptchaConfigInvalid
			}

			originChanged := providerChanged ||
				appID != strings.TrimSpace(cfg.CaptchaPublic.TencentAppID) ||
				region != captcha.NormalizeTencentCaptchaRegion(cfg.CaptchaPublic.TencentRegion)

			appSecret := ""
			cloudID := ""
			cloudKey := ""
			if !originChanged {
				appSecret = strings.TrimSpace(cfg.CaptchaSecrets.TencentAppSecretKey)
				cloudID = strings.TrimSpace(cfg.CaptchaSecrets.TencentCloudSecretID)
				cloudKey = strings.TrimSpace(cfg.CaptchaSecrets.TencentCloudSecretKey)
			}
			if newAppSecret != "" {
				appSecret = newAppSecret
			}
			if newCloudID != "" {
				if newCloudID != strings.TrimSpace(cfg.CaptchaSecrets.TencentCloudSecretID) && newCloudKey == "" {
					cloudKey = ""
				}
				cloudID = newCloudID
			}
			if newCloudKey != "" {
				cloudKey = newCloudKey
			}

			if _, ok := captcha.ParseTencentCaptchaCredentials(TencentCaptchaConfig{
				Enabled:        true,
				AppID:          appID,
				AppSecretKey:   appSecret,
				CloudSecretID:  cloudID,
				CloudSecretKey: cloudKey,
				Region:         region,
			}); !ok {
				return ErrSubsiteCaptchaConfigInvalid
			}

			cfg.CaptchaProvider = SubsiteCaptchaProviderTencent
			cfg.CaptchaPublic = SubsiteCaptchaPublicConfig{
				TencentAppID:  appID,
				TencentRegion: region,
				AliyunRegion:  captcha.AliyunCaptchaRegionCN,
			}
			cfg.CaptchaSecrets = SubsiteCaptchaSecrets{
				TencentAppSecretKey:   appSecret,
				TencentCloudSecretID:  cloudID,
				TencentCloudSecretKey: cloudKey,
			}
			return nil

		case SubsiteCaptchaProviderAliyun:
			sceneID := strings.TrimSpace(input.AliyunSceneID)
			prefix := strings.TrimSpace(input.AliyunPrefix)
			rawRegion := strings.TrimSpace(input.AliyunRegion)
			if rawRegion != "" && rawRegion != captcha.AliyunCaptchaRegionCN && rawRegion != captcha.AliyunCaptchaRegionSGP {
				return ErrSubsiteCaptchaConfigInvalid
			}
			region := captcha.NormalizeAliyunCaptchaRegion(rawRegion)
			newAK := strings.TrimSpace(input.AliyunAccessKeyID)
			newSK := strings.TrimSpace(input.AliyunAccessKeySecret)
			if hasUnsafeSubsiteChars(sceneID) || hasUnsafeSubsiteChars(prefix) || hasUnsafeSubsiteChars(newAK) || hasUnsafeSubsiteChars(newSK) {
				return ErrSubsiteCaptchaConfigInvalid
			}
			if sceneID == "" || prefix == "" {
				return ErrSubsiteCaptchaConfigInvalid
			}

			sceneOrRegionChanged := providerChanged ||
				sceneID != strings.TrimSpace(cfg.CaptchaPublic.AliyunSceneID) ||
				region != captcha.NormalizeAliyunCaptchaRegion(cfg.CaptchaPublic.AliyunRegion)
			prefixChanged := prefix != strings.TrimSpace(cfg.CaptchaPublic.AliyunPrefix)

			ak := ""
			if !sceneOrRegionChanged {
				ak = strings.TrimSpace(cfg.CaptchaSecrets.AliyunAccessKeyID)
			}
			if newAK != "" {
				ak = newAK
			}
			akChanged := ak != strings.TrimSpace(cfg.CaptchaSecrets.AliyunAccessKeyID)

			sk := ""
			if !sceneOrRegionChanged && !prefixChanged && !akChanged {
				sk = strings.TrimSpace(cfg.CaptchaSecrets.AliyunAccessKeySecret)
			}
			if newSK != "" {
				sk = newSK
			}
			if ak == "" || sk == "" {
				return ErrSubsiteCaptchaConfigInvalid
			}
			// Guard against a concurrent rotation between pre-read validation and FOR UPDATE lock.
			if s.aliyunCaptchaService.HasVerifier() {
				if ak != validatedAliyunAK || sk != validatedAliyunSK {
					return ErrSubsiteCaptchaConfigInvalid
				}
			}

			cfg.CaptchaProvider = SubsiteCaptchaProviderAliyun
			cfg.CaptchaPublic = SubsiteCaptchaPublicConfig{
				TencentRegion: captcha.TencentCaptchaRegionCN,
				AliyunSceneID: sceneID,
				AliyunPrefix:  prefix,
				AliyunRegion:  region,
			}
			cfg.CaptchaSecrets = SubsiteCaptchaSecrets{
				AliyunAccessKeyID:     ak,
				AliyunAccessKeySecret: sk,
			}
			return nil
		}
		return ErrSubsiteCaptchaConfigInvalid
	})
	if err != nil {
		return nil, err
	}

	dto := s.toDTO(ctx, updated)
	s.recordAudit(ctx, subsiteID, actorUserID, "subsite.security.captcha.update", strconv.FormatInt(subsiteID, 10), map[string]any{
		"captcha_provider":                dto.CaptchaProvider,
		"turnstile_secret_key_configured": dto.TurnstileSecretKeyConfigured,
		"tencent_app_id":                  dto.TencentAppID,
		"tencent_region":                  dto.TencentRegion,
		"aliyun_scene_id":                 dto.AliyunSceneID,
		"aliyun_region":                   dto.AliyunRegion,
	}, ipAddr)
	return dto, nil
}

func (s *SubsiteSecurityService) UpdateOAuthConfig(
	ctx context.Context,
	subsiteID, actorUserID int64,
	providers map[string]SubsiteOAuthProviderUpdateInput,
	ipAddr string,
) (*SubsiteSecurityConfigDTO, error) {
	if len(providers) == 0 {
		return nil, ErrSubsiteOAuthConfigInvalid
	}

	normalizedInput := make(map[string]SubsiteOAuthProviderUpdateInput, len(providers))
	for rawName, in := range providers {
		p, ok := normalizeSubsiteOAuthProvider(rawName)
		if !ok {
			return nil, ErrSubsiteOAuthConfigInvalid
		}
		mode := strings.ToLower(strings.TrimSpace(in.Mode))
		if mode != SubsiteOAuthModeDisabled && mode != SubsiteOAuthModeInheritPlatform && mode != SubsiteOAuthModeCustom {
			return nil, ErrSubsiteOAuthConfigInvalid
		}
		in.Mode = mode
		normalizedInput[p] = in
	}

	updated, err := s.mutateConfig(ctx, subsiteID, func(cfg *SubsiteSecurityConfig) error {
		if cfg.AdminDisabledOAuth {
			return ErrSubsiteSecurityAdminDisabled
		}
		for p, in := range normalizedInput {
			prevCfg := cfg.OAuthConfigs[p]
			prevSecret := cfg.OAuthSecrets[p]
			prevMode := normalizeSubsiteOAuthMode(prevCfg.Mode)

			if in.Mode != SubsiteOAuthModeCustom {
				cfg.OAuthConfigs[p] = SubsiteOAuthProviderConfig{Mode: in.Mode}
				delete(cfg.OAuthSecrets, p)
				continue
			}

			switch p {
			case SubsiteOAuthProviderGitHub, SubsiteOAuthProviderGoogle, SubsiteOAuthProviderLinuxDo, SubsiteOAuthProviderDingTalk:
				clientID := strings.TrimSpace(in.ClientID)
				newSecret := strings.TrimSpace(in.ClientSecret)
				scopes := strings.TrimSpace(in.Scopes)
				if hasUnsafeSubsiteChars(clientID) || hasUnsafeSubsiteChars(newSecret) || hasUnsafeSubsiteChars(scopes) || clientID == "" {
					return ErrSubsiteOAuthConfigInvalid
				}
				secret := ""
				if prevMode == SubsiteOAuthModeCustom && clientID == strings.TrimSpace(prevCfg.ClientID) {
					secret = strings.TrimSpace(prevSecret.ClientSecret)
				}
				if newSecret != "" {
					secret = newSecret
				}
				tokenAuthMethod := strings.ToLower(strings.TrimSpace(in.TokenAuthMethod))
				if p == SubsiteOAuthProviderLinuxDo && tokenAuthMethod == "none" {
					// PKCE / public client without secret allowed if explicitly "none"; wipe any stale secret.
					secret = ""
				} else {
					tokenAuthMethod = ""
					if secret == "" {
						return ErrSubsiteOAuthConfigInvalid
					}
				}
				nextCfg := SubsiteOAuthProviderConfig{
					Mode:            SubsiteOAuthModeCustom,
					ClientID:        clientID,
					Scopes:          scopes,
					TokenAuthMethod: tokenAuthMethod,
				}
				if p == SubsiteOAuthProviderDingTalk {
					policy := CoerceDingTalkCorpPolicyForWrite(strings.TrimSpace(in.CorpRestrictionPolicy))
					if policy == "" {
						policy = "none"
					}
					if policy != "none" && policy != "internal_only" {
						return ErrSubsiteOAuthConfigInvalid
					}
					internalCorpID := strings.TrimSpace(in.InternalCorpID)
					if hasUnsafeSubsiteChars(internalCorpID) {
						return ErrSubsiteOAuthConfigInvalid
					}
					if policy == "internal_only" && internalCorpID == "" {
						return ErrSubsiteOAuthConfigInvalid
					}
					if policy != "internal_only" {
						internalCorpID = ""
					}
					nextCfg.CorpRestrictionPolicy = policy
					nextCfg.InternalCorpID = internalCorpID
				}
				cfg.OAuthConfigs[p] = nextCfg
				cfg.OAuthSecrets[p] = SubsiteOAuthProviderSecret{ClientSecret: secret}

			case SubsiteOAuthProviderOIDC:
				clientID := strings.TrimSpace(in.ClientID)
				providerName := SanitizeSubsitePlainText(in.ProviderName, 80)
				if providerName == "" {
					providerName = "OIDC"
				}
				issuerURL := strings.TrimSpace(in.IssuerURL)
				discoveryURL := strings.TrimSpace(in.DiscoveryURL)
				authorizeURL := strings.TrimSpace(in.AuthorizeURL)
				tokenURL := strings.TrimSpace(in.TokenURL)
				userInfoURL := strings.TrimSpace(in.UserInfoURL)
				jwksURL := strings.TrimSpace(in.JWKSURL)
				scopes := strings.TrimSpace(in.Scopes)
				if scopes == "" {
					scopes = "openid profile email"
				}
				newSecret := strings.TrimSpace(in.ClientSecret)
				tokenAuthMethod := strings.ToLower(strings.TrimSpace(in.TokenAuthMethod))
				if tokenAuthMethod == "" {
					tokenAuthMethod = "client_secret_post"
				}
				switch tokenAuthMethod {
				case "client_secret_post", "client_secret_basic", "none":
				default:
					return ErrSubsiteOAuthConfigInvalid
				}
				if clientID == "" || issuerURL == "" || !scopesContainOpenID(scopes) {
					return ErrSubsiteOAuthConfigInvalid
				}
				if in.ClockSkewSeconds < 0 || in.ClockSkewSeconds > 600 {
					return ErrSubsiteOAuthConfigInvalid
				}
				for _, sVal := range []string{clientID, issuerURL, discoveryURL, authorizeURL, tokenURL, userInfoURL, jwksURL, scopes, newSecret, in.AllowedSigningAlgs, in.UserInfoEmailPath, in.UserInfoIDPath, in.UserInfoUsernamePath} {
					if hasUnsafeSubsiteChars(sVal) {
						return ErrSubsiteOAuthConfigInvalid
					}
				}
				if _, err := ValidateOIDCOutboundURL(ctx, issuerURL); err != nil {
					return fmt.Errorf("%w: %v", ErrSubsiteOAuthConfigInvalid, err)
				}
				for _, endpointURL := range []string{discoveryURL, tokenURL, userInfoURL, jwksURL} {
					if endpointURL == "" {
						continue
					}
					if _, err := ValidateOIDCOutboundURL(ctx, endpointURL); err != nil {
						return fmt.Errorf("%w: %v", ErrSubsiteOAuthConfigInvalid, err)
					}
				}
				if authorizeURL != "" {
					if err := config.ValidateAbsoluteHTTPURL(authorizeURL); err != nil {
						return ErrSubsiteOAuthConfigInvalid
					}
				}

				originChanged := prevMode != SubsiteOAuthModeCustom ||
					clientID != strings.TrimSpace(prevCfg.ClientID) ||
					issuerURL != strings.TrimSpace(prevCfg.IssuerURL) ||
					discoveryURL != strings.TrimSpace(prevCfg.DiscoveryURL) ||
					authorizeURL != strings.TrimSpace(prevCfg.AuthorizeURL) ||
					tokenURL != strings.TrimSpace(prevCfg.TokenURL) ||
					userInfoURL != strings.TrimSpace(prevCfg.UserInfoURL) ||
					jwksURL != strings.TrimSpace(prevCfg.JWKSURL)

				secret := ""
				if tokenAuthMethod != "none" {
					if !originChanged {
						secret = strings.TrimSpace(prevSecret.ClientSecret)
					}
					if newSecret != "" {
						secret = newSecret
					}
					if secret == "" {
						return ErrSubsiteOAuthConfigInvalid
					}
				}

				var usePKCE *bool
				if in.UsePKCE != nil {
					b := *in.UsePKCE
					usePKCE = &b
				}
				var validateIDToken *bool
				if in.ValidateIDToken != nil {
					b := *in.ValidateIDToken
					validateIDToken = &b
				}

				cfg.OAuthConfigs[p] = SubsiteOAuthProviderConfig{
					Mode:                 SubsiteOAuthModeCustom,
					ClientID:             clientID,
					Scopes:               scopes,
					ProviderName:         providerName,
					IssuerURL:            issuerURL,
					DiscoveryURL:         discoveryURL,
					AuthorizeURL:         authorizeURL,
					TokenURL:             tokenURL,
					UserInfoURL:          userInfoURL,
					JWKSURL:              jwksURL,
					TokenAuthMethod:      tokenAuthMethod,
					UsePKCE:              usePKCE,
					ValidateIDToken:      validateIDToken,
					AllowedSigningAlgs:   strings.TrimSpace(in.AllowedSigningAlgs),
					ClockSkewSeconds:     in.ClockSkewSeconds,
					RequireEmailVerified: in.RequireEmailVerified,
					UserInfoEmailPath:    strings.TrimSpace(in.UserInfoEmailPath),
					UserInfoIDPath:       strings.TrimSpace(in.UserInfoIDPath),
					UserInfoUsernamePath: strings.TrimSpace(in.UserInfoUsernamePath),
				}
				cfg.OAuthSecrets[p] = SubsiteOAuthProviderSecret{ClientSecret: secret}

			case SubsiteOAuthProviderWeChat:
				if !in.OpenEnabled && !in.MPEnabled {
					return ErrSubsiteOAuthConfigInvalid
				}
				openAppID := strings.TrimSpace(in.OpenAppID)
				newOpenSecret := strings.TrimSpace(in.OpenAppSecret)
				mpAppID := strings.TrimSpace(in.MPAppID)
				newMPSecret := strings.TrimSpace(in.MPAppSecret)
				if hasUnsafeSubsiteChars(openAppID) || hasUnsafeSubsiteChars(newOpenSecret) || hasUnsafeSubsiteChars(mpAppID) || hasUnsafeSubsiteChars(newMPSecret) {
					return ErrSubsiteOAuthConfigInvalid
				}

				openSecret := ""
				if in.OpenEnabled {
					if prevMode == SubsiteOAuthModeCustom && prevCfg.OpenEnabled && openAppID == strings.TrimSpace(prevCfg.OpenAppID) {
						openSecret = strings.TrimSpace(prevSecret.OpenAppSecret)
					}
					if newOpenSecret != "" {
						openSecret = newOpenSecret
					}
					if openAppID == "" || openSecret == "" {
						return ErrSubsiteOAuthConfigInvalid
					}
				} else {
					openAppID = ""
				}

				mpSecret := ""
				if in.MPEnabled {
					if prevMode == SubsiteOAuthModeCustom && prevCfg.MPEnabled && mpAppID == strings.TrimSpace(prevCfg.MPAppID) {
						mpSecret = strings.TrimSpace(prevSecret.MPAppSecret)
					}
					if newMPSecret != "" {
						mpSecret = newMPSecret
					}
					if mpAppID == "" || mpSecret == "" {
						return ErrSubsiteOAuthConfigInvalid
					}
				} else {
					mpAppID = ""
				}

				cfg.OAuthConfigs[p] = SubsiteOAuthProviderConfig{
					Mode:        SubsiteOAuthModeCustom,
					OpenEnabled: in.OpenEnabled,
					OpenAppID:   openAppID,
					MPEnabled:   in.MPEnabled,
					MPAppID:     mpAppID,
					Scopes:      strings.TrimSpace(in.Scopes),
				}
				cfg.OAuthSecrets[p] = SubsiteOAuthProviderSecret{
					OpenAppSecret: openSecret,
					MPAppSecret:   mpSecret,
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	dto := s.toDTO(ctx, updated)
	auditSummary := make(map[string]any, len(normalizedInput))
	for p := range normalizedInput {
		if pdto, ok := dto.OAuthProviders[p]; ok {
			auditSummary[p] = map[string]any{
				"mode":                     pdto.Mode,
				"client_id":                pdto.ClientID,
				"client_secret_configured": pdto.ClientSecretConfigured,
			}
		}
	}
	s.recordAudit(ctx, subsiteID, actorUserID, "subsite.security.oauth.update", strconv.FormatInt(subsiteID, 10), map[string]any{
		"providers": auditSummary,
	}, ipAddr)
	return dto, nil
}

func validateSubsiteSMTPHost(rawHost string) (string, error) {
	if email.ContainsSMTPUnsafeChars(rawHost) || hasUnsafeSubsiteChars(rawHost) {
		return "", ErrSubsiteSMTPHeaderInjection
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "" || len(host) > 255 {
		return "", ErrSubsiteSMTPHostInvalid
	}
	if strings.ContainsAny(host, " \t:/?#@*[]%") {
		return "", ErrSubsiteSMTPHostInvalid
	}
	if urlvalidator.IsNonCanonicalIPv4Host(host) {
		return "", ErrSubsiteSMTPHostInvalid
	}
	if !email.SMTPAllowPrivateTargetsFlag.Load() {
		if urlvalidator.IsBlockedHost(host) {
			return "", email.ErrSMTPTargetBlocked
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			if !urlvalidator.IsPublicResolvedIP(ip) {
				return "", email.ErrSMTPTargetBlocked
			}
		}
	}
	return host, nil
}

func (s *SubsiteSecurityService) UpdateSMTPConfig(
	ctx context.Context,
	subsiteID, actorUserID int64,
	input SubsiteSMTPUpdateInput,
	ipAddr string,
) (*SubsiteSecurityConfigDTO, error) {
	mode := strings.ToLower(strings.TrimSpace(input.SMTPMode))
	switch mode {
	case SubsiteSMTPModeInheritPlatform, SubsiteSMTPModeCustom, SubsiteSMTPModeDisabled:
	default:
		return nil, ErrSubsiteSMTPHostInvalid
	}

	provider := email.EmailRelayProviderSMTP
	if mode == SubsiteSMTPModeCustom {
		if strings.TrimSpace(input.SMTPProvider) != "" && !email.IsValidEmailRelayProvider(input.SMTPProvider) {
			return nil, ErrSubsiteSMTPProviderInvalid
		}
		provider = email.NormalizeEmailRelayProvider(input.SMTPProvider)
		if err := email.ValidateSMTPNoCRLF(input.SMTPHost, input.SMTPUsername, input.SMTPFromEmail, input.SMTPFromName, input.SMTPCloudflareAccountID, ""); err != nil {
			return nil, err
		}
		if email.ContainsSMTPUnsafeChars(input.SMTPPassword) {
			return nil, ErrSubsiteSMTPHeaderInjection
		}
	}

	updated, err := s.mutateConfig(ctx, subsiteID, func(cfg *SubsiteSecurityConfig) error {
		if cfg.AdminDisabledSMTP {
			return ErrSubsiteSecurityAdminDisabled
		}
		if mode != SubsiteSMTPModeCustom {
			cfg.SMTPMode = mode
			cfg.SMTPProvider = email.EmailRelayProviderSMTP
			cfg.SMTPCloudflareAccountID = ""
			cfg.SMTPHost = ""
			cfg.SMTPPort = 587
			cfg.SMTPUsername = ""
			cfg.SMTPFromEmail = ""
			cfg.SMTPFromName = ""
			cfg.SMTPUseTLS = true
			cfg.SMTPPassword = ""
			if mode == SubsiteSMTPModeDisabled {
				cfg.EmailVerifyEnabled = false
			} else if input.EmailVerifyEnabled != nil {
				cfg.EmailVerifyEnabled = *input.EmailVerifyEnabled
			}
			return nil
		}

		fromEmail := strings.TrimSpace(input.SMTPFromEmail)
		if _, err := email.ParseSMTPAddress(fromEmail, "from"); err != nil {
			return ErrSubsiteSMTPHostInvalid
		}
		fromName := SanitizeSubsitePlainText(input.SMTPFromName, 120)

		if provider == email.EmailRelayProviderCloudflare {
			accountID := strings.ToLower(strings.TrimSpace(input.SMTPCloudflareAccountID))
			if !email.IsValidCloudflareAccountID(accountID) {
				return ErrSubsiteCloudflareAccountIDInvalid
			}

			prevAccountID := strings.ToLower(strings.TrimSpace(cfg.SMTPCloudflareAccountID))
			originChanged := normalizeSubsiteSMTPMode(cfg.SMTPMode) != SubsiteSMTPModeCustom ||
				effectiveSubsiteSMTPProvider(cfg) != email.EmailRelayProviderCloudflare ||
				accountID != prevAccountID

			token := ""
			if !originChanged {
				token = cfg.SMTPPassword
			}
			if strings.TrimSpace(input.SMTPPassword) != "" {
				token = strings.TrimSpace(input.SMTPPassword)
			}
			if strings.TrimSpace(token) == "" {
				return ErrSubsiteCloudflareTokenRequired
			}

			cfg.SMTPMode = SubsiteSMTPModeCustom
			cfg.SMTPProvider = email.EmailRelayProviderCloudflare
			cfg.SMTPCloudflareAccountID = accountID
			cfg.SMTPHost = ""
			cfg.SMTPPort = 587
			cfg.SMTPUsername = ""
			cfg.SMTPFromEmail = fromEmail
			cfg.SMTPFromName = fromName
			cfg.SMTPUseTLS = true
			cfg.SMTPPassword = token
			if input.EmailVerifyEnabled != nil {
				cfg.EmailVerifyEnabled = *input.EmailVerifyEnabled
			}
			return nil
		}

		host, hostErr := validateSubsiteSMTPHost(input.SMTPHost)
		if hostErr != nil {
			return hostErr
		}
		if input.SMTPPort < 1 || input.SMTPPort > 65535 {
			return ErrSubsiteSMTPHostInvalid
		}
		username := strings.TrimSpace(input.SMTPUsername)

		prevHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(cfg.SMTPHost), "."))
		originChanged := normalizeSubsiteSMTPMode(cfg.SMTPMode) != SubsiteSMTPModeCustom ||
			effectiveSubsiteSMTPProvider(cfg) != email.EmailRelayProviderSMTP ||
			host != prevHost ||
			input.SMTPPort != cfg.SMTPPort ||
			username != strings.TrimSpace(cfg.SMTPUsername) ||
			input.SMTPUseTLS != cfg.SMTPUseTLS

		password := ""
		if !originChanged {
			password = cfg.SMTPPassword
		}
		if strings.TrimSpace(input.SMTPPassword) != "" {
			password = input.SMTPPassword
		}
		if strings.TrimSpace(password) == "" {
			return ErrSubsiteSMTPPasswordRequired
		}

		cfg.SMTPMode = SubsiteSMTPModeCustom
		cfg.SMTPProvider = email.EmailRelayProviderSMTP
		cfg.SMTPCloudflareAccountID = ""
		cfg.SMTPHost = host
		cfg.SMTPPort = input.SMTPPort
		cfg.SMTPUsername = username
		cfg.SMTPFromEmail = fromEmail
		cfg.SMTPFromName = fromName
		cfg.SMTPUseTLS = input.SMTPUseTLS
		cfg.SMTPPassword = password
		if input.EmailVerifyEnabled != nil {
			cfg.EmailVerifyEnabled = *input.EmailVerifyEnabled
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	dto := s.toDTO(ctx, updated)
	s.recordAudit(ctx, subsiteID, actorUserID, "subsite.security.smtp.update", strconv.FormatInt(subsiteID, 10), map[string]any{
		"smtp_mode":                  dto.SMTPMode,
		"smtp_provider":              dto.SMTPProvider,
		"smtp_cloudflare_account_id": dto.SMTPCloudflareAccountID,
		"smtp_host":                  dto.SMTPHost,
		"smtp_port":                  dto.SMTPPort,
		"smtp_use_tls":               dto.SMTPUseTLS,
		"smtp_password_configured":   dto.SMTPPasswordConfigured,
		"email_verify_enabled":       dto.EmailVerifyEnabled,
	}, ipAddr)
	return dto, nil
}

func (s *SubsiteSecurityService) TestSMTPConfig(ctx context.Context, subsiteID int64, input SubsiteSMTPTestInput) error {
	if s == nil || s.emailService == nil {
		return ErrServiceUnavailable
	}
	if err := email.ValidateSMTPNoCRLF(input.SMTPHost, input.SMTPUsername, input.SMTPFromEmail, input.SMTPFromName, input.ToEmail, input.SMTPCloudflareAccountID); err != nil {
		return err
	}
	if email.ContainsSMTPUnsafeChars(input.SMTPPassword) {
		return ErrSubsiteSMTPHeaderInjection
	}

	cfg, err := s.loadConfig(ctx, subsiteID)
	if err != nil {
		return err
	}
	if cfg.AdminDisabledSMTP {
		return ErrSubsiteSecurityAdminDisabled
	}

	toEmail := strings.TrimSpace(input.ToEmail)
	if toEmail != "" {
		if _, err := email.ParseSMTPAddress(toEmail, "recipient"); err != nil {
			return ErrSubsiteSMTPHostInvalid
		}
	}

	isEmptyPayload := strings.TrimSpace(input.SMTPProvider) == "" &&
		strings.TrimSpace(input.SMTPCloudflareAccountID) == "" &&
		strings.TrimSpace(input.SMTPHost) == "" &&
		input.SMTPPort == 0 &&
		strings.TrimSpace(input.SMTPFromEmail) == "" &&
		strings.TrimSpace(input.SMTPUsername) == "" &&
		strings.TrimSpace(input.SMTPPassword) == ""

	var smtpCfg *email.SMTPConfig
	if isEmptyPayload {
		if normalizeSubsiteSMTPMode(cfg.SMTPMode) != SubsiteSMTPModeCustom {
			return ErrSubsiteSMTPHostInvalid
		}
		savedProvider := effectiveSubsiteSMTPProvider(cfg)
		if err := email.ValidateSMTPNoCRLF(cfg.SMTPHost, cfg.SMTPUsername, cfg.SMTPFromEmail, cfg.SMTPFromName, toEmail, cfg.SMTPCloudflareAccountID); err != nil {
			return err
		}
		if email.ContainsSMTPUnsafeChars(cfg.SMTPPassword) {
			return ErrSubsiteSMTPHeaderInjection
		}
		fromEmail := strings.TrimSpace(cfg.SMTPFromEmail)
		if _, err := email.ParseSMTPAddress(fromEmail, "from"); err != nil {
			return ErrSubsiteSMTPHostInvalid
		}
		if savedProvider == email.EmailRelayProviderCloudflare {
			accountID := strings.ToLower(strings.TrimSpace(cfg.SMTPCloudflareAccountID))
			if !email.IsValidCloudflareAccountID(accountID) {
				return ErrSubsiteCloudflareAccountIDInvalid
			}
			if strings.TrimSpace(cfg.SMTPPassword) == "" {
				return ErrSubsiteCloudflareTokenRequired
			}
			smtpCfg = &email.SMTPConfig{
				Provider:  email.EmailRelayProviderCloudflare,
				AccountID: accountID,
				Password:  cfg.SMTPPassword,
				From:      fromEmail,
				FromName:  SanitizeSubsitePlainText(cfg.SMTPFromName, 120),
			}
		} else {
			host, hostErr := validateSubsiteSMTPHost(cfg.SMTPHost)
			if hostErr != nil {
				return hostErr
			}
			if cfg.SMTPPort < 1 || cfg.SMTPPort > 65535 {
				return ErrSubsiteSMTPHostInvalid
			}
			if strings.TrimSpace(cfg.SMTPPassword) == "" {
				return ErrSubsiteSMTPPasswordRequired
			}
			smtpCfg = &email.SMTPConfig{
				Provider: email.EmailRelayProviderSMTP,
				Host:     host,
				Port:     cfg.SMTPPort,
				Username: strings.TrimSpace(cfg.SMTPUsername),
				Password: cfg.SMTPPassword,
				From:     fromEmail,
				FromName: SanitizeSubsitePlainText(cfg.SMTPFromName, 120),
				UseTLS:   cfg.SMTPUseTLS,
			}
		}
	} else {
		if strings.TrimSpace(input.SMTPProvider) != "" && !email.IsValidEmailRelayProvider(input.SMTPProvider) {
			return ErrSubsiteSMTPProviderInvalid
		}
		provider := email.NormalizeEmailRelayProvider(input.SMTPProvider)
		if provider == email.EmailRelayProviderCloudflare {
			accountID := strings.ToLower(strings.TrimSpace(input.SMTPCloudflareAccountID))
			if !email.IsValidCloudflareAccountID(accountID) {
				return ErrSubsiteCloudflareAccountIDInvalid
			}
			fromEmail := strings.TrimSpace(input.SMTPFromEmail)
			if toEmail != "" || fromEmail != "" {
				if _, err := email.ParseSMTPAddress(fromEmail, "from"); err != nil {
					return ErrSubsiteSMTPHostInvalid
				}
			}
			fromName := SanitizeSubsitePlainText(input.SMTPFromName, 120)

			token := strings.TrimSpace(input.SMTPPassword)
			if token == "" {
				savedAccountID := strings.ToLower(strings.TrimSpace(cfg.SMTPCloudflareAccountID))
				canReuseSaved := normalizeSubsiteSMTPMode(cfg.SMTPMode) == SubsiteSMTPModeCustom &&
					effectiveSubsiteSMTPProvider(cfg) == email.EmailRelayProviderCloudflare &&
					accountID == savedAccountID &&
					strings.TrimSpace(cfg.SMTPPassword) != ""
				if !canReuseSaved {
					return ErrSubsiteCloudflareTokenRequired
				}
				token = cfg.SMTPPassword
			}
			smtpCfg = &email.SMTPConfig{
				Provider:  email.EmailRelayProviderCloudflare,
				AccountID: accountID,
				Password:  token,
				From:      fromEmail,
				FromName:  fromName,
			}
		} else {
			host, hostErr := validateSubsiteSMTPHost(input.SMTPHost)
			if hostErr != nil {
				return hostErr
			}
			if input.SMTPPort < 1 || input.SMTPPort > 65535 {
				return ErrSubsiteSMTPHostInvalid
			}
			fromEmail := strings.TrimSpace(input.SMTPFromEmail)
			if _, err := email.ParseSMTPAddress(fromEmail, "from"); err != nil {
				return ErrSubsiteSMTPHostInvalid
			}
			username := strings.TrimSpace(input.SMTPUsername)
			fromName := SanitizeSubsitePlainText(input.SMTPFromName, 120)

			password := input.SMTPPassword
			if strings.TrimSpace(password) == "" {
				savedHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(cfg.SMTPHost), "."))
				canReuseSaved := normalizeSubsiteSMTPMode(cfg.SMTPMode) == SubsiteSMTPModeCustom &&
					effectiveSubsiteSMTPProvider(cfg) == email.EmailRelayProviderSMTP &&
					host == savedHost &&
					input.SMTPPort == cfg.SMTPPort &&
					username == strings.TrimSpace(cfg.SMTPUsername) &&
					input.SMTPUseTLS == cfg.SMTPUseTLS &&
					strings.TrimSpace(cfg.SMTPPassword) != ""
				if !canReuseSaved {
					return ErrSubsiteSMTPPasswordRequired
				}
				password = cfg.SMTPPassword
			}

			smtpCfg = &email.SMTPConfig{
				Provider: email.EmailRelayProviderSMTP,
				Host:     host,
				Port:     input.SMTPPort,
				Username: username,
				Password: password,
				From:     fromEmail,
				FromName: fromName,
				UseTLS:   input.SMTPUseTLS,
			}
		}
	}

	if toEmail != "" {
		err = s.emailService.SendEmailWithConfigContext(ctx, smtpCfg, toEmail, "Email Configuration Test", "<p>Email configuration test succeeded.</p>")
	} else {
		err = s.emailService.TestSMTPConnectionWithConfigContext(ctx, smtpCfg)
	}
	if err != nil {
		if email.IsSMTPSecurityRejection(err) {
			return email.ErrSMTPTargetBlocked
		}
		if smtpCfg.Provider == email.EmailRelayProviderCloudflare {
			return infraerrors.BadRequest("SUBSITE_EMAIL_TEST_FAILED", email.CloudflareEmailPublicTestMessage(err))
		}
		return sanitizeSubsiteSMTPTestError(err)
	}
	return nil
}

func sanitizeSubsiteSMTPTestError(err error) error {
	if err == nil {
		return nil
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return infraerrors.BadRequest("SUBSITE_SMTP_TEST_FAILED", "SMTP connection timed out")
	}
	var unknownAuthErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var certInvalidErr x509.CertificateInvalidError
	if errors.As(err, &unknownAuthErr) || errors.As(err, &hostErr) || errors.As(err, &certInvalidErr) {
		return infraerrors.BadRequest("SUBSITE_SMTP_TEST_FAILED", "SMTP TLS certificate verification failed")
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "tls") || strings.Contains(lower, "x509") || strings.Contains(lower, "certificate") || strings.Contains(lower, "handshake"):
		return infraerrors.BadRequest("SUBSITE_SMTP_TEST_FAILED", "SMTP TLS handshake or certificate verification failed")
	case strings.Contains(lower, "535") || strings.Contains(lower, "auth") || strings.Contains(lower, "username and password not accepted"):
		return infraerrors.BadRequest("SUBSITE_SMTP_TEST_FAILED", "SMTP authentication failed")
	default:
		return infraerrors.BadRequest("SUBSITE_SMTP_TEST_FAILED", "SMTP connection or delivery test failed")
	}
}

func (s *SubsiteSecurityService) AdminResetOrDisableSecurity(
	ctx context.Context,
	subsiteID, adminUserID int64,
	scope, mode, reason, ipAddr string,
) (*SubsiteSecurityConfigDTO, error) {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return nil, ErrServiceUnavailable
	}
	normScope := strings.ToLower(strings.TrimSpace(scope))
	switch normScope {
	case SubsiteSecurityScopeAll, SubsiteSecurityScopeCaptcha, SubsiteSecurityScopeOAuth, SubsiteSecurityScopeSMTP:
	default:
		return nil, ErrSubsiteSecurityInvalidScope
	}
	normMode := strings.ToLower(strings.TrimSpace(mode))
	switch normMode {
	case SubsiteSecurityAdminActionReset, SubsiteSecurityAdminActionDisable:
	default:
		return nil, ErrSubsiteSecurityInvalidScope
	}
	cleanReason := SanitizeSubsitePlainText(reason, 500)
	if cleanReason == "" {
		return nil, ErrSubsiteSecurityReasonRequired
	}

	updated, err := s.repo.AdminResetOrDisable(ctx, subsiteID, adminUserID, normScope, normMode, cleanReason)
	if err != nil {
		return nil, err
	}
	s.invalidateSubsite(ctx, subsiteID)

	dto := s.toDTO(ctx, updated)
	s.recordAudit(ctx, subsiteID, adminUserID, "admin.subsite.security."+normMode, strconv.FormatInt(subsiteID, 10), map[string]any{
		"scope":                  normScope,
		"mode":                   normMode,
		"reason":                 cleanReason,
		"admin_disabled_captcha": dto.AdminDisabledCaptcha,
		"admin_disabled_oauth":   dto.AdminDisabledOAuth,
		"admin_disabled_smtp":    dto.AdminDisabledSMTP,
	}, ipAddr)
	return dto, nil
}
