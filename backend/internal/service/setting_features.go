package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
)

// GetConfiguredCustomEndpoints returns the admin-configured custom endpoints.
// Callers must enforce the authenticated business eligibility policy before exposing this value.
// Active subsite domains never inherit main-site custom endpoints (which would leak main-site nodes/domains).
func (s *SettingService) GetConfiguredCustomEndpoints(ctx context.Context) (string, error) {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return "[]", nil
	}
	return s.settingRepo.GetValue(ctx, SettingKeyCustomEndpoints)
}

// IsRegistrationEnabled 检查是否开放注册
func (s *SettingService) IsRegistrationEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyRegistrationEnabled)
	if err != nil {
		// 安全默认：如果设置不存在或查询出错，默认关闭注册
		return false
	}
	return value == "true"
}

// IsEmailVerifyEnabledChecked 检查是否开启邮件验证并返回底层读取错误，
// 便于注册等安全关键路径在存储读取失败时 fail-closed 拒绝绕过。
// 分站域默认关闭注册邮箱验证（不继承主站开关），仅当分站在自身安全配置中显式开启且未禁用发信时生效。
func (s *SettingService) IsEmailVerifyEnabledChecked(ctx context.Context) (bool, error) {
	if s == nil {
		return false, nil
	}
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		if s.subsiteSecurityReader == nil {
			return false, nil
		}
		sec, err := s.subsiteSecurityReader.GetPublicSecurity(ctx, tenant.ID)
		if err != nil {
			return false, err
		}
		if sec == nil {
			return false, nil
		}
		return sec.EmailVerifyEnabled && !sec.SMTPDisabled, nil
	}
	if s.settingRepo == nil {
		return false, nil
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyEmailVerifyEnabled)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return false, nil
		}
		return false, err
	}
	return value == "true", nil
}

// IsEmailVerifyEnabled 检查是否开启邮件验证。
// 当分站安全配置读取出错时 fail-closed（返回 true），避免瞬时故障静默跳过已开启的注册邮箱验证。
func (s *SettingService) IsEmailVerifyEnabled(ctx context.Context) bool {
	if s == nil {
		return false
	}
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		enabled, err := s.IsEmailVerifyEnabledChecked(ctx)
		if err != nil {
			slog.Warn("failed to read subsite email verification policy; failing closed", "subsite_id", tenant.ID, "error", err)
			return true
		}
		return enabled
	}
	if s.settingRepo == nil {
		return false
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyEmailVerifyEnabled)
	if err != nil {
		return false
	}
	return value == "true"
}

// IsRegistrationEmailDomainQuotaEnabled 检查白名单非空时是否放行非白名单域名限量注册。
// 安全默认：设置缺失或查询出错时按关闭处理（保持白名单严格模式）。
func (s *SettingService) IsRegistrationEmailDomainQuotaEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyRegistrationEmailDomainQuotaEnabled)
	if err != nil {
		return false
	}
	return value == "true"
}

// GetRegistrationEmailSuffixWhitelist returns normalized registration email suffix whitelist.
func (s *SettingService) GetRegistrationEmailSuffixWhitelist(ctx context.Context) []string {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyRegistrationEmailSuffixWhitelist)
	if err != nil {
		return []string{}
	}
	return ParseRegistrationEmailSuffixWhitelist(value)
}

// IsPromoCodeEnabled 检查是否启用优惠码功能
func (s *SettingService) IsPromoCodeEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyPromoCodeEnabled)
	if err != nil {
		return true // 默认启用
	}
	return value != "false"
}

// IsInvitationCodeEnabled 检查是否启用邀请码注册功能
func (s *SettingService) IsInvitationCodeEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyInvitationCodeEnabled)
	if err != nil {
		return false // 默认关闭
	}
	return value == "true"
}

// GetCustomMenuItemsRaw returns the raw JSON string of custom_menu_items setting.
func (s *SettingService) GetCustomMenuItemsRaw(ctx context.Context) string {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyCustomMenuItems)
	if err != nil {
		return "[]"
	}
	return value
}

// IsAffiliateEnabled 检查是否启用邀请返利功能（总开关）
func (s *SettingService) IsAffiliateEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateEnabled)
	if err != nil {
		return false // 默认关闭
	}
	return value == "true"
}

// isOptOutFeatureEnabled reads a boolean setting that defaults to defaultVal when unset
// and fails closed with ErrServiceUnavailable on transient storage errors.
func (s *SettingService) isOptOutFeatureEnabled(ctx context.Context, key string, defaultVal bool) (bool, error) {
	if s == nil || s.settingRepo == nil {
		return defaultVal, nil
	}
	value, err := s.settingRepo.GetValue(ctx, key)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return defaultVal, nil
		}
		return false, ErrServiceUnavailable.WithCause(err)
	}
	if strings.TrimSpace(value) == "" {
		return defaultVal, nil
	}
	return !isFalseSettingValue(value), nil
}

// isOptInFeatureEnabled reads a boolean setting that defaults to defaultVal (false)
// when unset/empty and fails closed with ErrServiceUnavailable on transient storage errors.
func (s *SettingService) isOptInFeatureEnabled(ctx context.Context, key string, defaultVal bool) (bool, error) {
	if s == nil || s.settingRepo == nil {
		return defaultVal, nil
	}
	value, err := s.settingRepo.GetValue(ctx, key)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return defaultVal, nil
		}
		return false, ErrServiceUnavailable.WithCause(err)
	}
	if strings.TrimSpace(value) == "" {
		return defaultVal, nil
	}
	return isTrueSettingValue(value), nil
}

// IsTeamsEnabled reports whether the Teams feature is enabled (defaults to true).
func (s *SettingService) IsTeamsEnabled(ctx context.Context) (bool, error) {
	return s.isOptOutFeatureEnabled(ctx, SettingKeyTeamsEnabled, TeamsEnabledDefault)
}

// IsSubsiteEnabled reports whether the Subsite feature is enabled (opt-in, defaults to false).
func (s *SettingService) IsSubsiteEnabled(ctx context.Context) (bool, error) {
	return s.isOptInFeatureEnabled(ctx, SettingKeySubsiteEnabled, SubsiteEnabledDefault)
}

// IsAIToolsEnabled reports whether the AI Tools feature is enabled (defaults to true).
func (s *SettingService) IsAIToolsEnabled(ctx context.Context) (bool, error) {
	return s.isOptOutFeatureEnabled(ctx, SettingKeyAIToolsEnabled, AIToolsEnabledDefault)
}

// IsPersonalAPIKeyEnabled reports whether user personal API keys (uak_) are enabled (defaults to true).
func (s *SettingService) IsPersonalAPIKeyEnabled(ctx context.Context) (bool, error) {
	return s.isOptOutFeatureEnabled(ctx, SettingKeyPersonalAPIKeyEnabled, PersonalAPIKeyEnabledDefault)
}

// IsAPIKeyCreateVerificationEnabled reports whether create/rotate API key identity verification is enabled (defaults to true).
func (s *SettingService) IsAPIKeyCreateVerificationEnabled(ctx context.Context) (bool, error) {
	return s.isOptOutFeatureEnabled(ctx, SettingKeyAPIKeyCreateVerificationEnabled, APIKeyCreateVerificationEnabledDefault)
}

// IsBarkNotifyEnabled reports whether user-facing Bark push notifications are enabled (defaults to true).
func (s *SettingService) IsBarkNotifyEnabled(ctx context.Context) (bool, error) {
	return s.isOptOutFeatureEnabled(ctx, SettingKeyBarkNotifyEnabled, BarkNotifyEnabledDefault)
}

// IsFeishuNotifyEnabled reports whether user-facing Feishu bot notifications are enabled (defaults to true).
func (s *SettingService) IsFeishuNotifyEnabled(ctx context.Context) (bool, error) {
	return s.isOptOutFeatureEnabled(ctx, SettingKeyFeishuNotifyEnabled, FeishuNotifyEnabledDefault)
}

// IsWeComNotifyEnabled reports whether user-facing WeCom bot notifications are enabled (defaults to true).
func (s *SettingService) IsWeComNotifyEnabled(ctx context.Context) (bool, error) {
	return s.isOptOutFeatureEnabled(ctx, SettingKeyWeComNotifyEnabled, WeComNotifyEnabledDefault)
}

// IsAffiliateAdminRechargeEnabled reports whether admin balance
// deposits should participate in the affiliate rebate program (defaults to true).
// Transient storage errors fail closed (false); only ErrSettingNotFound or blank
// values fall back to AdminRechargeRebateEnabledDefault.
func (s *SettingService) IsAffiliateAdminRechargeEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return AdminRechargeRebateEnabledDefault
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateAdminRechargeEnabled)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return AdminRechargeRebateEnabledDefault
		}
		return false
	}
	if strings.TrimSpace(value) == "" {
		return AdminRechargeRebateEnabledDefault
	}
	return !isFalseSettingValue(value)
}

// GetAffiliateRebateRatePercent 读取并 clamp 全局返利比例。
// 解析失败、缺失或越界都回退到 AffiliateRebateRateDefault — 该比例从不抛错，
// 调用方只关心一个可用的数值。
func (s *SettingService) GetAffiliateRebateRatePercent(ctx context.Context) float64 {
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateRebateRate)
	if err != nil {
		return AffiliateRebateRateDefault
	}
	rate, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return AffiliateRebateRateDefault
	}
	return clampAffiliateRebateRate(rate)
}

// GetAffiliateRebateFreezeHours 返回返利冻结期（小时）。
// 返回 0 表示不冻结（向后兼容）。
func (s *SettingService) GetAffiliateRebateFreezeHours(ctx context.Context) int {
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateRebateFreezeHours)
	if err != nil {
		return AffiliateRebateFreezeHoursDefault
	}
	hours, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || hours < 0 {
		return AffiliateRebateFreezeHoursDefault
	}
	if hours > AffiliateRebateFreezeHoursMax {
		return AffiliateRebateFreezeHoursMax
	}
	return hours
}

// GetAffiliateRebateDurationDays 返回返利有效期（天）。
// 返回 0 表示永久有效。
func (s *SettingService) GetAffiliateRebateDurationDays(ctx context.Context) int {
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateRebateDurationDays)
	if err != nil {
		return AffiliateRebateDurationDaysDefault
	}
	days, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || days < 0 {
		return AffiliateRebateDurationDaysDefault
	}
	if days > AffiliateRebateDurationDaysMax {
		return AffiliateRebateDurationDaysMax
	}
	return days
}

// GetAffiliateRebatePerInviteeCap 返回单人返利上限。
// 返回 0 表示无上限。
func (s *SettingService) GetAffiliateRebatePerInviteeCap(ctx context.Context) float64 {
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateRebatePerInviteeCap)
	if err != nil {
		return AffiliateRebatePerInviteeCapDefault
	}
	cap, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || cap < 0 || math.IsNaN(cap) || math.IsInf(cap, 0) {
		return AffiliateRebatePerInviteeCapDefault
	}
	return cap
}

// IsAffiliateWithdrawalEnabled reports whether main-site affiliate withdrawals
// are enabled (defaults to false; storage errors fail closed).
func (s *SettingService) IsAffiliateWithdrawalEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return AffiliateWithdrawalEnabledDefault
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateWithdrawalEnabled)
	if err != nil {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(value))
	return trimmed == "true" || trimmed == "1"
}

// IsAffiliateWithdrawalAutoApprove reports whether new main-site affiliate
// withdrawals skip manual first-gate review and enter status='approved' directly
// while keeping funds frozen for manual payout (defaults to false; fail-closed).
func (s *SettingService) IsAffiliateWithdrawalAutoApprove(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return AffiliateWithdrawalAutoApproveDefault
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateWithdrawalAutoApprove)
	if err != nil {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(value))
	return trimmed == "true" || trimmed == "1"
}

// GetAffiliateMinWithdrawalAmount returns the configured minimum main-site
// affiliate withdrawal amount, falling back to AffiliateMinWithdrawalAmountDefault (10.0).
func (s *SettingService) GetAffiliateMinWithdrawalAmount(ctx context.Context) float64 {
	if s == nil || s.settingRepo == nil {
		return AffiliateMinWithdrawalAmountDefault
	}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyAffiliateMinWithdrawalAmount)
	if err != nil {
		return AffiliateMinWithdrawalAmountDefault
	}
	amount, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return AffiliateMinWithdrawalAmountDefault
	}
	if amount < AffiliateMinWithdrawalAmountMin {
		return AffiliateMinWithdrawalAmountMin
	}
	if amount > AffiliateMinWithdrawalAmountMax {
		return AffiliateMinWithdrawalAmountMax
	}
	return amount
}

// IsPasswordResetEnabled 检查是否启用密码重置功能。
// 主站要求同时开启邮件验证与密码重置；分站默认关闭注册邮箱验证，只要分站未禁用发信且安全配置可读，
// 当平台已开启密码重置且主站或分站任一开启邮件验证能力时，分站用户仍可找回密码。
func (s *SettingService) IsPasswordResetEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		subsiteVerifyEnabled := false
		if s.subsiteSecurityReader != nil {
			sec, err := s.subsiteSecurityReader.GetPublicSecurity(ctx, tenant.ID)
			if err != nil {
				slog.Warn("failed to read subsite security policy for password reset; failing closed", "subsite_id", tenant.ID, "error", err)
				return false
			}
			if sec != nil {
				if sec.SMTPDisabled {
					return false
				}
				subsiteVerifyEnabled = sec.EmailVerifyEnabled
			}
		}
		if !subsiteVerifyEnabled && !s.IsEmailVerifyEnabled(WithoutSubsiteTenant(ctx)) {
			return false
		}
		value, err := s.settingRepo.GetValue(ctx, SettingKeyPasswordResetEnabled)
		if err != nil {
			return false
		}
		return value == "true"
	}
	// Password reset requires email verification to be enabled on the main site
	if !s.IsEmailVerifyEnabled(ctx) {
		return false
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyPasswordResetEnabled)
	if err != nil {
		return false // 默认关闭
	}
	return value == "true"
}

// IsTotpEnabled 检查是否启用 TOTP 双因素认证功能
func (s *SettingService) IsTotpEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyTotpEnabled)
	if err != nil {
		return false // 默认关闭
	}
	return value == "true"
}

// LoginRequiresTOTP 统一判定"已有账号的这次登录是否必须先过动态码"。
// 密码登录、第三方邮箱 OAuth 登录、passkey/pending OAuth 兑换必须共用同一口径，
// 避免某条登录入口漏掉二次验证。设置读取失败时 fail-closed（要求动态码）。
func (s *SettingService) LoginRequiresTOTP(ctx context.Context, user *User) bool {
	return s != nil && user != nil && user.TotpEnabled && s.LoginTOTPEnabled(ctx)
}

// LoginTOTPEnabled reports whether password login may require an authenticator code.
// On a settings read failure, keep issuing the same challenge for valid and invalid credentials.
func (s *SettingService) LoginTOTPEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return true
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyTotpEnabled)
	if errors.Is(err, ErrSettingNotFound) {
		return false // 默认关闭
	}
	if err != nil {
		return true // 读取失败时不能把二次验证静默关掉
	}
	return value == "true"
}

// LoginShapeDisguiseEnabled 报告登录首步「凭据无效」是否下发按邮箱稳定伪装的二次验证挑战（审计 A-P1-02）。
// 默认关闭；设置缺失或读取失败都按关闭处理（凭据错误直接返回 401 INVALID_CREDENTIALS），不会因为存储抖动改变登录响应。
func (s *SettingService) LoginShapeDisguiseEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyLoginShapeDisguiseEnabled)
	if err != nil {
		return false
	}
	return value == "true"
}

// PasskeyEnabled reports the effective global runtime switch. WebAuthn deployment
// configuration remains the security boundary; the database setting can only
// disable a valid configured relying party, never replace or weaken it.
// Per-request/subsite usability checks belong in PasskeyUsableForRequest so
// LoginRequiredFactors never downgrades platform admins or main-site users on
// untrusted subsite domains.
func (s *SettingService) PasskeyEnabled(ctx context.Context) (bool, error) {
	if !s.passkeyConfigured() {
		return false, nil
	}
	if s.settingRepo == nil {
		return true, nil
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyPasskeyEnabled)
	if errors.Is(err, ErrSettingNotFound) {
		return true, nil // configured deployments default to enabled until the admin persists the switch
	}
	if err != nil {
		return false, fmt.Errorf("read passkey setting: %w", err)
	}
	return value == "true", nil
}

// PasskeyUsableForRequest reports whether Passkeys are enabled globally AND usable
// for the current request environment (active subsite domain, request Host, and
// Origin header against configured WebAuthn RPID / RPOrigins).
// Active subsite domains never expose WebAuthn Passkeys because RPID / RPDisplayName
// are bound to the main deployment and would leak main-site identity.
// Storage read errors are returned so security gates can fail closed.
func (s *SettingService) PasskeyUsableForRequest(ctx context.Context, host, origin string) (bool, error) {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return false, nil
	}
	enabled, err := s.PasskeyEnabled(ctx)
	if err != nil {
		return false, err
	}
	if !enabled {
		return false, nil
	}
	_, rpID, rpOrigins := s.PasskeyConfiguration()
	rpID = strings.ToLower(strings.TrimSpace(rpID))
	if rpID == "" {
		return false, nil
	}
	if trimmedOrigin := strings.TrimSpace(origin); trimmedOrigin != "" {
		if !isWebAuthnOriginAllowed(trimmedOrigin, rpID, rpOrigins) {
			return false, nil
		}
	}
	if strings.TrimSpace(host) != "" {
		reqHost, reqPort := parseWebAuthnHostCandidate(host)
		if reqHost == "" || !isWebAuthnHostAllowed(reqHost, reqPort, rpID, rpOrigins, true) {
			return false, nil
		}
	}
	return true, nil
}

func parseWebAuthnHostCandidate(raw string) (host, port string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", ""
		}
		raw = u.Hostname()
		port = u.Port()
	} else if h, p, err := net.SplitHostPort(raw); err == nil {
		raw = h
		port = p
	}
	host = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.Trim(raw, "[]"), ".")))
	port = strings.TrimSpace(port)
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", ""
		}
		port = strconv.Itoa(n)
	}
	return host, port
}

func webAuthnDefaultPortForScheme(scheme string) string {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func isWebAuthnPortCompatible(allowedScheme, allowedPort, reqPort string) bool {
	defaultPort := webAuthnDefaultPortForScheme(allowedScheme)
	effectiveAllowed := strings.TrimSpace(allowedPort)
	if effectiveAllowed == "" {
		effectiveAllowed = defaultPort
	}
	effectiveReq := strings.TrimSpace(reqPort)
	if effectiveReq == "" {
		effectiveReq = defaultPort
	}
	return effectiveAllowed != "" && effectiveAllowed == effectiveReq
}

func hostMatchesWebAuthnRPID(host, rpID string) bool {
	if host == "" || rpID == "" {
		return false
	}
	return host == rpID || strings.HasSuffix(host, "."+rpID)
}

func isWebAuthnHostAllowed(host, port, rpID string, rpOrigins []string, checkPort bool) bool {
	if !hostMatchesWebAuthnRPID(host, rpID) {
		return false
	}
	if len(rpOrigins) == 0 {
		return true
	}
	for _, allowed := range rpOrigins {
		u, err := url.Parse(strings.TrimSpace(allowed))
		if err != nil || u.Hostname() == "" {
			continue
		}
		if strings.ToLower(strings.TrimSuffix(u.Hostname(), ".")) != host {
			continue
		}
		if checkPort && !isWebAuthnPortCompatible(u.Scheme, u.Port(), port) {
			continue
		}
		return true
	}
	return false
}

func isWebAuthnOriginAllowed(rawOrigin, rpID string, rpOrigins []string) bool {
	u, err := url.Parse(strings.TrimSpace(rawOrigin))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	originHost := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !hostMatchesWebAuthnRPID(originHost, rpID) {
		return false
	}
	if scheme != "https" {
		localDevelopment := originHost == "localhost" || originHost == "127.0.0.1" || originHost == "::1"
		if scheme != "http" || !localDevelopment {
			return false
		}
	}
	if len(rpOrigins) == 0 {
		return true
	}
	normalizedOrigin := scheme + "://" + strings.ToLower(u.Host)
	for _, allowed := range rpOrigins {
		au, aerr := url.Parse(strings.TrimSpace(allowed))
		if aerr != nil || au.Scheme == "" || au.Host == "" {
			continue
		}
		if normalizedOrigin == strings.ToLower(au.Scheme)+"://"+strings.ToLower(au.Host) {
			return true
		}
	}
	return false
}

// PasskeyConfiguration returns non-secret relying-party configuration for the
// admin status UI. Enabled configurations have already passed Config.Validate.
func (s *SettingService) PasskeyConfiguration() (configured bool, rpID string, origins []string) {
	if s == nil || s.cfg == nil {
		return false, "", []string{}
	}
	origins = append([]string{}, s.cfg.WebAuthn.RPOrigins...)
	return s.cfg.WebAuthn.Enabled,
		strings.TrimSpace(s.cfg.WebAuthn.RPID),
		origins
}

func (s *SettingService) passkeyConfigured() bool {
	return s != nil && s.cfg != nil && s.cfg.WebAuthn.Enabled
}

// passkeySettingEnabled must stay ANDed with passkeyConfigured: a stale
// "true" row after the WebAuthn config is removed would otherwise make the
// admin update gate reject every settings save while the UI toggle is locked.
func (s *SettingService) passkeySettingEnabled(settings map[string]string) bool {
	if !s.passkeyConfigured() {
		return false
	}
	value, ok := settings[SettingKeyPasskeyEnabled]
	if !ok {
		return true
	}
	return value == "true"
}

// IsTotpEncryptionKeyConfigured reports whether TOTP has a stable installation
// key. Explicit configuration and automatic persistent bootstrap are equivalent.
func (s *SettingService) IsTotpEncryptionKeyConfigured() bool {
	return s != nil && s.cfg != nil && s.cfg.Totp.HasPersistentEncryptionKey()
}

// IsSessionBindingEnabled 检查会话 IP/UA 绑定是否启用（默认开启）。
// 开启时 access token 与登录时的 IP/User-Agent 绑定，指纹变化的请求返回 401；是否同时撤销
// 整个会话家族由 security.session_binding_on_mismatch 决定（默认 rebind：不撤销，前端刷新令牌时重绑）。
// 显式写入 "false" 可关闭；移动网络/多出口 IP 场景可配合
// security.session_binding_mode=loose（默认）放宽到网段级别。
func (s *SettingService) IsSessionBindingEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeySessionBindingEnabled)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return true // 缺省开启；只有管理员显式关闭才失效
		}
		return false
	}
	return value != "false"
}

// SessionBindingMode 返回会话绑定指纹的计算模式（security.session_binding_mode）。
// 配置缺失时按 strict 处理，保证测试与旧部署行为不变；生产默认值由 config 注入为 loose。
func (s *SettingService) SessionBindingMode() string {
	if s == nil || s.cfg == nil {
		return config.SessionBindingModeStrict
	}
	mode := strings.ToLower(strings.TrimSpace(s.cfg.Security.SessionBindingMode))
	switch mode {
	case config.SessionBindingModeOff, config.SessionBindingModeLoose, config.SessionBindingModeStrict:
		return mode
	default:
		return config.SessionBindingModeStrict
	}
}

// SessionBindingHash 按当前配置模式计算会话指纹哈希，供中间件与签发路径复用。
func (s *SettingService) SessionBindingHash(binding *SessionBinding) string {
	if binding == nil {
		return ""
	}
	return binding.HashForMode(s.SessionBindingMode())
}

// SessionBindingMatches 报告请求指纹是否仍与令牌里记录的指纹一致（按当前配置的绑定模式；
// loose 模式下令牌带粗粒度指纹时按粗粒度规则比较，见 SessionBinding.Match）。
func (s *SettingService) SessionBindingMatches(binding *SessionBinding, storedHash, storedCoarse string) bool {
	return s.SessionBindingMatch(binding, storedHash, storedCoarse) != BindingMismatch
}

// SessionBindingMatch 同上，但区分「一致」与「靠忽略 IP 家族才一致」（后者要单独计数）。
func (s *SettingService) SessionBindingMatch(binding *SessionBinding, storedHash, storedCoarse string) BindingMatch {
	return binding.Match(s.SessionBindingMode(), storedHash, storedCoarse)
}

// SessionBindingRevokesOnMismatch 报告指纹不一致时是否撤销整个会话家族
// （security.session_binding_on_mismatch=revoke）；默认 rebind 不撤销。
func (s *SettingService) SessionBindingRevokesOnMismatch() bool {
	return s != nil && s.cfg != nil && s.cfg.SessionBindingRevokeOnMismatch()
}

// IsStepUpEnabled 检查敏感操作 step-up 2FA 门控是否启用（默认关闭）。
// 开启时账号/代理导出、备份创建/下载、S3 配置修改、提升管理员等操作
// 要求当前会话在有效期内完成过 TOTP step-up 验证。
func (s *SettingService) IsStepUpEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyStepUpEnabled)
	if err != nil {
		return false // 默认关闭
	}
	return value == "true"
}

// IsStepUpEnabledStrict 与 IsStepUpEnabled 语义相同，但把存储故障暴露给调用方，
// 供安全门控 fail-closed（缺失键仍按"默认关闭"处理，读取失败返回 error）。
func (s *SettingService) IsStepUpEnabledStrict(ctx context.Context) (bool, error) {
	if s == nil || s.settingRepo == nil {
		return false, fmt.Errorf("step-up setting reader unavailable")
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyStepUpEnabled)
	if errors.Is(err, ErrSettingNotFound) {
		return false, nil // 默认关闭
	}
	if err != nil {
		return false, fmt.Errorf("read step-up setting: %w", err)
	}
	return value == "true", nil
}

// defaultAuditLogRetentionDays 审计日志默认保留天数。
const defaultAuditLogRetentionDays = 180

// GetAuditLogRetentionDays obtains the current cleanup policy without using a
// cached value. A missing setting uses the existing default; a read failure
// leaves the retention policy unknown and must not authorize deletion.
func (s *SettingService) GetAuditLogRetentionDays(ctx context.Context) (int, error) {
	value, err := s.GetRawSettingUncached(ctx, SettingKeyAuditLogRetentionDays)
	if errors.Is(err, ErrSettingNotFound) {
		return defaultAuditLogRetentionDays, nil
	}
	if err != nil {
		return 0, err
	}
	return decodeAuditLogRetentionDays(value)
}

// parseAuditLogRetentionDays preserves the default shown in settings when the
// stored value is absent or invalid. Cleanup must use the strict decoder.
func parseAuditLogRetentionDays(value string) int {
	days, err := decodeAuditLogRetentionDays(value)
	if err != nil {
		return defaultAuditLogRetentionDays
	}
	return days
}

func decodeAuditLogRetentionDays(value string) (int, error) {
	days, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, errors.New("invalid stored audit log retention policy")
	}
	return max(days, 0), nil
}

// GetSiteName 获取网站名称（分站上下文下返回活跃分站站名或域名，绝不回退主站名称）
func (s *SettingService) GetSiteName(ctx context.Context) string {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		if name := strings.TrimSpace(tenant.SiteName); name != "" {
			return name
		}
		if domain := strings.TrimSpace(tenant.Domain); domain != "" {
			return domain
		}
		return defaultSiteName
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeySiteName)
	if err != nil || value == "" {
		return defaultSiteName
	}
	return value
}

// GetDefaultConcurrency 获取默认并发量（0 = 不限）。未设置或非法/负数时回退配置默认值。
func (s *SettingService) GetDefaultConcurrency(ctx context.Context) int {
	fallback := s.defaultConfigUserConcurrency()
	if s == nil || s.settingRepo == nil {
		return fallback
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyDefaultConcurrency)
	if err != nil {
		return fallback
	}
	return parseDefaultConcurrencySetting(value, fallback)
}

// GetDefaultBalance 获取默认余额
func (s *SettingService) GetDefaultBalance(ctx context.Context) float64 {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyDefaultBalance)
	if err != nil {
		return s.cfg.Default.UserBalance
	}
	if v, err := strconv.ParseFloat(value, 64); err == nil && v >= 0 {
		return v
	}
	return s.cfg.Default.UserBalance
}

// GetDefaultUserRPMLimit 获取新用户默认 RPM 限制（0 = 不限制）。未配置则返回 0。
func (s *SettingService) GetDefaultUserRPMLimit(ctx context.Context) int {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyDefaultUserRPMLimit)
	if err != nil || value == "" {
		return 0
	}
	if v, err := strconv.Atoi(value); err == nil && v >= 0 {
		return v
	}
	return 0
}

// GetDefaultSubscriptions 获取新用户默认订阅配置列表。
func (s *SettingService) GetDefaultSubscriptions(ctx context.Context) []DefaultSubscriptionSetting {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyDefaultSubscriptions)
	if err != nil {
		return nil
	}
	return parseDefaultSubscriptions(value)
}

func (s *SettingService) GetAuthSourceDefaultSettings(ctx context.Context) (*AuthSourceDefaultSettings, error) {
	keys := []string{
		SettingKeyAuthSourceDefaultEmailBalance,
		SettingKeyAuthSourceDefaultEmailConcurrency,
		SettingKeyAuthSourceDefaultEmailSubscriptions,
		SettingKeyAuthSourceDefaultEmailGrantOnSignup,
		SettingKeyAuthSourceDefaultEmailGrantOnFirstBind,
		SettingKeyAuthSourceDefaultLinuxDoBalance,
		SettingKeyAuthSourceDefaultLinuxDoConcurrency,
		SettingKeyAuthSourceDefaultLinuxDoSubscriptions,
		SettingKeyAuthSourceDefaultLinuxDoGrantOnSignup,
		SettingKeyAuthSourceDefaultLinuxDoGrantOnFirstBind,
		SettingKeyAuthSourceDefaultOIDCBalance,
		SettingKeyAuthSourceDefaultOIDCConcurrency,
		SettingKeyAuthSourceDefaultOIDCSubscriptions,
		SettingKeyAuthSourceDefaultOIDCGrantOnSignup,
		SettingKeyAuthSourceDefaultOIDCGrantOnFirstBind,
		SettingKeyAuthSourceDefaultWeChatBalance,
		SettingKeyAuthSourceDefaultWeChatConcurrency,
		SettingKeyAuthSourceDefaultWeChatSubscriptions,
		SettingKeyAuthSourceDefaultWeChatGrantOnSignup,
		SettingKeyAuthSourceDefaultWeChatGrantOnFirstBind,
		SettingKeyAuthSourceDefaultGitHubBalance,
		SettingKeyAuthSourceDefaultGitHubConcurrency,
		SettingKeyAuthSourceDefaultGitHubSubscriptions,
		SettingKeyAuthSourceDefaultGitHubGrantOnSignup,
		SettingKeyAuthSourceDefaultGitHubGrantOnFirstBind,
		SettingKeyAuthSourceDefaultGoogleBalance,
		SettingKeyAuthSourceDefaultGoogleConcurrency,
		SettingKeyAuthSourceDefaultGoogleSubscriptions,
		SettingKeyAuthSourceDefaultGoogleGrantOnSignup,
		SettingKeyAuthSourceDefaultGoogleGrantOnFirstBind,
		SettingKeyAuthSourceDefaultDingTalkBalance,
		SettingKeyAuthSourceDefaultDingTalkConcurrency,
		SettingKeyAuthSourceDefaultDingTalkSubscriptions,
		SettingKeyAuthSourceDefaultDingTalkGrantOnSignup,
		SettingKeyAuthSourceDefaultDingTalkGrantOnFirstBind,
		SettingKeyAuthSourcePlatformQuotas("email"),
		SettingKeyAuthSourcePlatformQuotas("linuxdo"),
		SettingKeyAuthSourcePlatformQuotas("oidc"),
		SettingKeyAuthSourcePlatformQuotas("wechat"),
		SettingKeyAuthSourcePlatformQuotas("github"),
		SettingKeyAuthSourcePlatformQuotas("google"),
		SettingKeyAuthSourcePlatformQuotas("dingtalk"),
		SettingKeyForceEmailOnThirdPartySignup,
	}

	settings, err := s.settingRepo.GetMultiple(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("get auth source default settings: %w", err)
	}

	return &AuthSourceDefaultSettings{
		Email:                        parseProviderDefaultGrantSettings(settings, emailAuthSourceDefaultKeys),
		LinuxDo:                      parseProviderDefaultGrantSettings(settings, linuxDoAuthSourceDefaultKeys),
		OIDC:                         parseProviderDefaultGrantSettings(settings, oidcAuthSourceDefaultKeys),
		WeChat:                       parseProviderDefaultGrantSettings(settings, weChatAuthSourceDefaultKeys),
		GitHub:                       parseProviderDefaultGrantSettings(settings, gitHubAuthSourceDefaultKeys),
		Google:                       parseProviderDefaultGrantSettings(settings, googleAuthSourceDefaultKeys),
		DingTalk:                     parseProviderDefaultGrantSettings(settings, dingTalkAuthSourceDefaultKeys),
		ForceEmailOnThirdPartySignup: settings[SettingKeyForceEmailOnThirdPartySignup] == "true",
	}, nil
}

func (s *SettingService) ResolveAuthSourceGrantSettings(ctx context.Context, signupSource string, firstBind bool) (ProviderDefaultGrantSettings, bool, error) {
	result := ProviderDefaultGrantSettings{
		Balance:       s.GetDefaultBalance(ctx),
		Concurrency:   s.GetDefaultConcurrency(ctx),
		Subscriptions: s.GetDefaultSubscriptions(ctx),
	}

	defaults, err := s.GetAuthSourceDefaultSettings(ctx)
	if err != nil {
		return result, false, err
	}

	providerDefaults, ok := authSourceSignupSettings(defaults, signupSource)
	if !ok {
		return result, false, nil
	}

	enabled := providerDefaults.GrantOnSignup
	if firstBind {
		enabled = providerDefaults.GrantOnFirstBind
	}
	if !enabled {
		return result, false, nil
	}

	return mergeProviderDefaultGrantSettings(result, providerDefaults), true, nil
}

func (s *SettingService) UpdateAuthSourceDefaultSettings(ctx context.Context, settings *AuthSourceDefaultSettings) error {
	updates, err := s.buildAuthSourceDefaultUpdates(ctx, settings)
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		return nil
	}

	if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
		return fmt.Errorf("update auth source default settings: %w", err)
	}
	return nil
}

// IsTurnstileEnabled 检查是否启用 Turnstile 验证
func (s *SettingService) IsTurnstileEnabled(ctx context.Context) bool {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		cfg, err := s.GetCaptchaProviderConfig(ctx)
		return err == nil && cfg.TurnstileEnabled
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyTurnstileEnabled)
	if err != nil {
		return false
	}
	return value == "true"
}

// GetTurnstileSecretKey 获取 Turnstile Secret Key
func (s *SettingService) GetTurnstileSecretKey(ctx context.Context) string {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		cfg, err := s.GetCaptchaProviderConfig(ctx)
		if err != nil || !cfg.TurnstileEnabled {
			return ""
		}
		return cfg.TurnstileSecretKey
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyTurnstileSecretKey)
	if err != nil {
		return ""
	}
	return value
}

// TencentCaptchaConfig aliases captcha.TencentCaptchaConfig so SettingService
// directly satisfies captcha.TencentCaptchaSettings without adapter boilerplate.
type TencentCaptchaConfig = captcha.TencentCaptchaConfig

// AliyunCaptchaConfig aliases captcha.AliyunCaptchaConfig.
type AliyunCaptchaConfig = captcha.AliyunCaptchaConfig

// CaptchaProviderConfig aliases captcha.CaptchaProviderConfig.
type CaptchaProviderConfig = captcha.CaptchaProviderConfig

func (s *SettingService) GetCaptchaProviderConfig(ctx context.Context) (CaptchaProviderConfig, error) {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		if s == nil || s.subsiteSecurityReader == nil {
			return CaptchaProviderConfig{}, nil
		}
		return s.subsiteSecurityReader.GetCaptchaConfig(ctx, tenant.ID)
	}
	values, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyTurnstileEnabled,
		SettingKeyTurnstileSecretKey,
		SettingKeyTencentCaptchaEnabled,
		SettingKeyTencentCaptchaAppID,
		SettingKeyTencentCaptchaAppSecretKey,
		SettingKeyTencentCaptchaCloudSecretID,
		SettingKeyTencentCaptchaCloudSecretKey,
		SettingKeyTencentCaptchaRegion,
		SettingKeyAliyunCaptchaEnabled,
		SettingKeyAliyunCaptchaAccessKeyID,
		SettingKeyAliyunCaptchaAccessKeySecret,
		SettingKeyAliyunCaptchaSceneID,
		SettingKeyAliyunCaptchaRegion,
	})
	if err != nil {
		return CaptchaProviderConfig{}, fmt.Errorf("read captcha provider settings: %w", err)
	}
	return CaptchaProviderConfig{
		TurnstileEnabled:   values[SettingKeyTurnstileEnabled] == "true",
		TurnstileSecretKey: values[SettingKeyTurnstileSecretKey],
		Tencent: TencentCaptchaConfig{
			Enabled:        values[SettingKeyTencentCaptchaEnabled] == "true",
			AppID:          values[SettingKeyTencentCaptchaAppID],
			AppSecretKey:   values[SettingKeyTencentCaptchaAppSecretKey],
			CloudSecretID:  values[SettingKeyTencentCaptchaCloudSecretID],
			CloudSecretKey: values[SettingKeyTencentCaptchaCloudSecretKey],
			Region:         captcha.NormalizeTencentCaptchaRegion(values[SettingKeyTencentCaptchaRegion]),
		},
		Aliyun: AliyunCaptchaConfig{
			Enabled:         values[SettingKeyAliyunCaptchaEnabled] == "true",
			AccessKeyID:     values[SettingKeyAliyunCaptchaAccessKeyID],
			AccessKeySecret: values[SettingKeyAliyunCaptchaAccessKeySecret],
			SceneID:         values[SettingKeyAliyunCaptchaSceneID],
			Region:          captcha.NormalizeAliyunCaptchaRegion(values[SettingKeyAliyunCaptchaRegion]),
		},
	}, nil
}

func (s *SettingService) IsTencentCaptchaEnabled(ctx context.Context) bool {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		cfg, err := s.GetCaptchaProviderConfig(ctx)
		return err == nil && cfg.Tencent.Enabled
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyTencentCaptchaEnabled)
	return err == nil && value == "true"
}

func (s *SettingService) GetTencentCaptchaConfig(ctx context.Context) TencentCaptchaConfig {
	config, err := s.GetCaptchaProviderConfig(ctx)
	if err != nil {
		return TencentCaptchaConfig{}
	}
	return config.Tencent
}

// IsIdentityPatchEnabled 检查是否启用身份补丁（Claude -> Gemini systemInstruction 注入）
func (s *SettingService) IsIdentityPatchEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyEnableIdentityPatch)
	if err != nil {
		// 默认开启，保持兼容
		return true
	}
	return value == "true"
}

// GetIdentityPatchPrompt 获取自定义身份补丁提示词（为空表示使用内置默认模板）
func (s *SettingService) GetIdentityPatchPrompt(ctx context.Context) string {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyIdentityPatchPrompt)
	if err != nil {
		return ""
	}
	return value
}

// GetAdminAPIKeyStatus 获取旧版管理员 API Key 状态。
//
// 哈希化改造后只能返回展示前缀（hint），绝不返回 key 中段/后段；明文只在
// 生成时返回一次。历史明文行在迁移前仍可据此判定 exists。
func (s *SettingService) GetAdminAPIKeyStatus(ctx context.Context) (maskedKey string, exists bool, err error) {
	hint, err := s.settingRepo.GetValue(ctx, SettingKeyAdminAPIKeyHint)
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		return "", false, err
	}
	if hash, hashErr := s.settingRepo.GetValue(ctx, SettingKeyAdminAPIKeyHash); hashErr == nil && strings.TrimSpace(hash) != "" {
		return maskAdminAPIKeyHint(strings.TrimSpace(hint)), true, nil
	} else if hashErr != nil && !errors.Is(hashErr, ErrSettingNotFound) {
		return "", false, hashErr
	}
	legacy, legacyErr := s.settingRepo.GetValue(ctx, SettingKeyAdminAPIKey)
	if legacyErr != nil {
		if errors.Is(legacyErr, ErrSettingNotFound) {
			return "", false, nil
		}
		return "", false, legacyErr
	}
	if strings.TrimSpace(legacy) == "" {
		return "", false, nil
	}
	return maskAdminAPIKeyHint(AdminAPIKeyHint(legacy)), true, nil
}

// maskAdminAPIKeyHint 只展示可识别前缀，任何情况下都不回显 key 中后段。
func maskAdminAPIKeyHint(hint string) string {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return ""
	}
	return hint + "..."
}

// DeleteAdminAPIKey 删除旧版管理员 API Key 的全部存储形态。
func (s *SettingService) DeleteAdminAPIKey(ctx context.Context) error {
	return s.DeleteAdminAPIKeyStorage(ctx)
}

// IsModelFallbackEnabled 检查是否启用模型兜底机制
func (s *SettingService) IsModelFallbackEnabled(ctx context.Context) bool {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyEnableModelFallback)
	if err != nil {
		return false // Default: disabled
	}
	return value == "true"
}

// GetFallbackModel 获取指定平台的兜底模型
func (s *SettingService) GetFallbackModel(ctx context.Context, platform string) string {
	var key string
	var defaultModel string

	switch platform {
	case PlatformAnthropic:
		key = SettingKeyFallbackModelAnthropic
		defaultModel = "claude-3-5-sonnet-20241022"
	case PlatformOpenAI:
		key = SettingKeyFallbackModelOpenAI
		defaultModel = "gpt-4o"
	case PlatformGemini:
		key = SettingKeyFallbackModelGemini
		defaultModel = "gemini-2.5-pro"
	case PlatformAntigravity:
		key = SettingKeyFallbackModelAntigravity
		defaultModel = "gemini-2.5-pro"
	default:
		return ""
	}

	value, err := s.settingRepo.GetValue(ctx, key)
	if err != nil || value == "" {
		return defaultModel
	}
	return value
}

// GetOverloadCooldownSettings 获取529过载冷却配置
func (s *SettingService) GetOverloadCooldownSettings(ctx context.Context) (*OverloadCooldownSettings, error) {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyOverloadCooldownSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return DefaultOverloadCooldownSettings(), nil
		}
		return nil, fmt.Errorf("get overload cooldown settings: %w", err)
	}
	if value == "" {
		return DefaultOverloadCooldownSettings(), nil
	}

	var settings OverloadCooldownSettings
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return DefaultOverloadCooldownSettings(), nil
	}

	// 修正配置值范围
	if settings.CooldownMinutes < 1 {
		settings.CooldownMinutes = 1
	}
	if settings.CooldownMinutes > 120 {
		settings.CooldownMinutes = 120
	}

	return &settings, nil
}

// SetOverloadCooldownSettings 设置529过载冷却配置
func (s *SettingService) SetOverloadCooldownSettings(ctx context.Context, settings *OverloadCooldownSettings) error {
	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}

	// 禁用时修正为合法值即可，不拒绝请求
	if settings.CooldownMinutes < 1 || settings.CooldownMinutes > 120 {
		if settings.Enabled {
			return fmt.Errorf("cooldown_minutes must be between 1-120")
		}
		settings.CooldownMinutes = 10 // 禁用状态下归一化为默认值
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal overload cooldown settings: %w", err)
	}

	return s.settingRepo.Set(ctx, SettingKeyOverloadCooldownSettings, string(data))
}

// GetRateLimit429CooldownSettings 获取429默认回避配置
func (s *SettingService) GetRateLimit429CooldownSettings(ctx context.Context) (*RateLimit429CooldownSettings, error) {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyRateLimit429CooldownSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return DefaultRateLimit429CooldownSettings(), nil
		}
		return nil, fmt.Errorf("get 429 cooldown settings: %w", err)
	}
	if value == "" {
		return DefaultRateLimit429CooldownSettings(), nil
	}

	var settings RateLimit429CooldownSettings
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return DefaultRateLimit429CooldownSettings(), nil
	}

	if settings.CooldownSeconds < 1 {
		settings.CooldownSeconds = 1
	}
	if settings.CooldownSeconds > 7200 {
		settings.CooldownSeconds = 7200
	}

	return &settings, nil
}

// SetRateLimit429CooldownSettings 设置429默认回避配置
func (s *SettingService) SetRateLimit429CooldownSettings(ctx context.Context, settings *RateLimit429CooldownSettings) error {
	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}

	if settings.CooldownSeconds < 1 || settings.CooldownSeconds > 7200 {
		if settings.Enabled {
			return fmt.Errorf("cooldown_seconds must be between 1-7200")
		}
		settings.CooldownSeconds = 5
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal 429 cooldown settings: %w", err)
	}

	return s.settingRepo.Set(ctx, SettingKeyRateLimit429CooldownSettings, string(data))
}

func (s *SettingService) GetOpenAIImagesOAuthUnavailableCooldownSettings(ctx context.Context) (*OpenAIImagesOAuthUnavailableCooldownSettings, error) {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAIImagesOAuthUnavailableCooldownSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return DefaultOpenAIImagesOAuthUnavailableCooldownSettings(), nil
		}
		return nil, fmt.Errorf("get OpenAI images OAuth unavailable cooldown settings: %w", err)
	}
	if value == "" {
		return DefaultOpenAIImagesOAuthUnavailableCooldownSettings(), nil
	}

	var settings OpenAIImagesOAuthUnavailableCooldownSettings
	if err := json.Unmarshal([]byte(value), &settings); err != nil ||
		settings.CooldownMinutes <= 0 || settings.CooldownMinutes > openAIImagesOAuthUnavailableMaxCooldownMinutes {
		return DefaultOpenAIImagesOAuthUnavailableCooldownSettings(), nil
	}
	return &settings, nil
}

func (s *SettingService) SetOpenAIImagesOAuthUnavailableCooldownSettings(ctx context.Context, settings *OpenAIImagesOAuthUnavailableCooldownSettings) error {
	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}
	if settings.CooldownMinutes <= 0 || settings.CooldownMinutes > openAIImagesOAuthUnavailableMaxCooldownMinutes {
		return fmt.Errorf("cooldown_minutes must be between 1-%d", openAIImagesOAuthUnavailableMaxCooldownMinutes)
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal OpenAI images OAuth unavailable cooldown settings: %w", err)
	}
	return s.settingRepo.Set(ctx, SettingKeyOpenAIImagesOAuthUnavailableCooldownSettings, string(data))
}

// GetStreamTimeoutSettings 获取流超时处理配置
func (s *SettingService) GetStreamTimeoutSettings(ctx context.Context) (*StreamTimeoutSettings, error) {
	value, err := s.settingRepo.GetValue(ctx, SettingKeyStreamTimeoutSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return DefaultStreamTimeoutSettings(), nil
		}
		return nil, fmt.Errorf("get stream timeout settings: %w", err)
	}
	if value == "" {
		return DefaultStreamTimeoutSettings(), nil
	}

	var settings StreamTimeoutSettings
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return DefaultStreamTimeoutSettings(), nil
	}

	// 验证并修正配置值
	if settings.TempUnschedMinutes < 1 {
		settings.TempUnschedMinutes = 1
	}
	if settings.TempUnschedMinutes > 60 {
		settings.TempUnschedMinutes = 60
	}
	if settings.ThresholdCount < 1 {
		settings.ThresholdCount = 1
	}
	if settings.ThresholdCount > 10 {
		settings.ThresholdCount = 10
	}
	if settings.ThresholdWindowMinutes < 1 {
		settings.ThresholdWindowMinutes = 1
	}
	if settings.ThresholdWindowMinutes > 60 {
		settings.ThresholdWindowMinutes = 60
	}

	// 验证 action
	switch settings.Action {
	case StreamTimeoutActionTempUnsched, StreamTimeoutActionError, StreamTimeoutActionNone:
		// valid
	default:
		settings.Action = StreamTimeoutActionTempUnsched
	}

	return &settings, nil
}

// IsUngroupedKeySchedulingAllowed 查询是否允许未分组 Key 调度
func (s *SettingService) IsUngroupedKeySchedulingAllowed(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if cached, ok := s.ungroupedKeySchedulingCache.Load().(*cachedUngroupedKeyScheduling); ok && cached != nil {
		if hotSettingCacheFresh(cached.expiresAt, time.Now()) {
			return cached.allowed
		}
		if schedulerSnapshotOnlyFromContext(ctx) {
			s.refreshUngroupedKeySchedulingAsync()
			return cached.allowed
		}
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		s.refreshUngroupedKeySchedulingAsync()
		return false
	}
	value, _, _ := s.ungroupedKeySchedulingSF.Do(SettingKeyAllowUngroupedKeyScheduling, func() (any, error) {
		return s.loadUngroupedKeyScheduling(ctx)
	})
	allowed, _ := value.(bool)
	return allowed
}

func (s *SettingService) loadUngroupedKeyScheduling(ctx context.Context) (bool, error) {
	if s == nil || s.settingRepo == nil {
		return false, nil
	}
	if cached, ok := s.ungroupedKeySchedulingCache.Load().(*cachedUngroupedKeyScheduling); ok && cached != nil && hotSettingCacheFresh(cached.expiresAt, time.Now()) {
		return cached.allowed, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hotSettingDBTimeout)
	defer cancel()
	raw, err := s.settingRepo.GetValue(loadCtx, SettingKeyAllowUngroupedKeyScheduling)
	allowed := err == nil && strings.EqualFold(strings.TrimSpace(raw), "true")
	ttl := hotSettingCacheTTL
	if err != nil && !errors.Is(err, ErrSettingNotFound) {
		ttl = settingRefreshBackoffBase
	}
	s.ungroupedKeySchedulingCache.Store(&cachedUngroupedKeyScheduling{allowed: allowed, expiresAt: time.Now().Add(ttl).UnixNano()})
	if errors.Is(err, ErrSettingNotFound) {
		return false, nil
	}
	return allowed, err
}

func (s *SettingService) refreshUngroupedKeySchedulingAsync() {
	if s == nil || s.settingRepo == nil || !s.ungroupedKeySchedulingRefresh.tryStart(time.Now()) {
		return
	}
	resultCh := s.ungroupedKeySchedulingSF.DoChan(SettingKeyAllowUngroupedKeyScheduling, func() (any, error) {
		return s.loadUngroupedKeyScheduling(context.Background())
	})
	go func() {
		result := <-resultCh
		s.ungroupedKeySchedulingRefresh.finish(result.Err)
	}()
}

// GetRectifierSettings 获取请求整流器配置
func (s *SettingService) GetRectifierSettings(ctx context.Context) (*RectifierSettings, error) {
	if schedulerSnapshotOnlyFromContext(ctx) {
		return s.rectifierSettingsSnapshotOnly(), nil
	}
	settings, err := s.loadRectifierSettings(ctx)
	if s != nil && err == nil && settings != nil {
		s.rectifierCache.Store(&cachedRectifierSettings{
			settings:  cloneRectifierSettings(settings),
			expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano(),
		})
	}
	return settings, err
}

// loadRectifierSettings preserves the historical synchronous repository
// semantics for admin/recovery callers. Snapshot-only gateway requests use
// rectifierSettingsSnapshotOnly above and never enter this function inline.
func (s *SettingService) loadRectifierSettings(ctx context.Context) (*RectifierSettings, error) {
	if s == nil || s.settingRepo == nil {
		return DefaultRectifierSettings(), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyRectifierSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return DefaultRectifierSettings(), nil
		}
		return nil, fmt.Errorf("get rectifier settings: %w", err)
	}
	if value == "" {
		return DefaultRectifierSettings(), nil
	}

	var settings RectifierSettings
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return DefaultRectifierSettings(), nil
	}

	return &settings, nil
}

// SetRectifierSettings 设置请求整流器配置
func (s *SettingService) SetRectifierSettings(ctx context.Context, settings *RectifierSettings) error {
	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal rectifier settings: %w", err)
	}

	if err := s.settingRepo.Set(ctx, SettingKeyRectifierSettings, string(data)); err != nil {
		return err
	}
	s.rectifierSF.Forget(hotSettingRectifierKey)
	s.rectifierCache.Store(&cachedRectifierSettings{settings: cloneRectifierSettings(settings), expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano()})
	return nil
}

// IsSignatureRectifierEnabled 判断签名整流是否启用（总开关 && 签名子开关）
func (s *SettingService) IsSignatureRectifierEnabled(ctx context.Context) bool {
	settings, err := s.GetRectifierSettings(ctx)
	if err != nil {
		return true // fail-open: 查询失败时默认启用
	}
	return settings.Enabled && settings.ThinkingSignatureEnabled
}

// IsBudgetRectifierEnabled 判断 Budget 整流是否启用（总开关 && Budget 子开关）
func (s *SettingService) IsBudgetRectifierEnabled(ctx context.Context) bool {
	settings, err := s.GetRectifierSettings(ctx)
	if err != nil {
		return true // fail-open: 查询失败时默认启用
	}
	return settings.Enabled && settings.ThinkingBudgetEnabled
}

// IsAnthropicThinkingRewriteEnabled 判断 Anthropic thinking 改写是否启用。
//
// 只看本子开关，不叠加其它开关：产品口径是「默认 false = 全部 Claude 请求原样透传」，
// 只有显式打开才恢复兼容改写，不引入额外限制。
//
// 与上面两个子开关不同，这里必须 fail-closed：查询失败、配置缺失或反序列化失败时
// 一律返回 false，保证请求体 thinking 原样透传——原样透传是安全默认，
// 改写只是可选的兼容层。
func (s *SettingService) IsAnthropicThinkingRewriteEnabled(ctx context.Context) bool {
	settings, err := s.GetRectifierSettings(ctx)
	if err != nil || settings == nil {
		return false // fail-closed: 不能因为读配置失败就偷偷改写请求体
	}
	return settings.AnthropicThinkingRewriteEnabled
}

// GetBetaPolicySettings 获取 Beta 策略配置
func (s *SettingService) GetBetaPolicySettings(ctx context.Context) (*BetaPolicySettings, error) {
	if schedulerSnapshotOnlyFromContext(ctx) {
		return s.betaPolicySettingsSnapshotOnly(), nil
	}
	settings, err := s.loadBetaPolicySettings(ctx)
	if s != nil && err == nil && settings != nil {
		s.betaPolicyCache.Store(&cachedBetaPolicySettings{
			settings:  cloneBetaPolicySettings(settings),
			expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano(),
		})
	}
	return settings, err
}

// loadBetaPolicySettings is the synchronous repository loader used by
// non-gateway callers and by the asynchronous snapshot refresh worker.
func (s *SettingService) loadBetaPolicySettings(ctx context.Context) (*BetaPolicySettings, error) {
	if s == nil || s.settingRepo == nil {
		return DefaultBetaPolicySettings(), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyBetaPolicySettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return DefaultBetaPolicySettings(), nil
		}
		return nil, fmt.Errorf("get beta policy settings: %w", err)
	}
	if value == "" {
		return DefaultBetaPolicySettings(), nil
	}

	var settings BetaPolicySettings
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return DefaultBetaPolicySettings(), nil
	}

	return &settings, nil
}

// SetBetaPolicySettings 设置 Beta 策略配置
func (s *SettingService) SetBetaPolicySettings(ctx context.Context, settings *BetaPolicySettings) error {
	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}

	validActions := map[string]bool{
		BetaPolicyActionPass: true, BetaPolicyActionFilter: true, BetaPolicyActionBlock: true,
	}
	validScopes := map[string]bool{
		BetaPolicyScopeAll: true, BetaPolicyScopeOAuth: true, BetaPolicyScopeAPIKey: true, BetaPolicyScopeBedrock: true,
	}

	for i, rule := range settings.Rules {
		if rule.BetaToken == "" {
			return fmt.Errorf("rule[%d]: beta_token cannot be empty", i)
		}
		if !validActions[rule.Action] {
			return fmt.Errorf("rule[%d]: invalid action %q", i, rule.Action)
		}
		if !validScopes[rule.Scope] {
			return fmt.Errorf("rule[%d]: invalid scope %q", i, rule.Scope)
		}
		// Validate model_whitelist patterns
		for j, pattern := range rule.ModelWhitelist {
			trimmed := strings.TrimSpace(pattern)
			if trimmed == "" {
				return fmt.Errorf("rule[%d]: model_whitelist[%d] cannot be empty", i, j)
			}
			settings.Rules[i].ModelWhitelist[j] = trimmed
		}
		// Validate fallback_action
		if rule.FallbackAction != "" && !validActions[rule.FallbackAction] {
			return fmt.Errorf("rule[%d]: invalid fallback_action %q", i, rule.FallbackAction)
		}
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal beta policy settings: %w", err)
	}

	if err := s.settingRepo.Set(ctx, SettingKeyBetaPolicySettings, string(data)); err != nil {
		return err
	}
	s.betaPolicySF.Forget(hotSettingBetaPolicyKey)
	s.betaPolicyCache.Store(&cachedBetaPolicySettings{settings: cloneBetaPolicySettings(settings), expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano()})
	return nil
}

// GetOpenAIFastPolicySettings 获取 OpenAI fast 策略配置
func (s *SettingService) GetOpenAIFastPolicySettings(ctx context.Context) (*OpenAIFastPolicySettings, error) {
	if schedulerSnapshotOnlyFromContext(ctx) {
		return s.openAIFastPolicySettingsSnapshotOnly(), nil
	}
	settings, err := s.loadOpenAIFastPolicySettings(ctx)
	if s != nil && err == nil && settings != nil {
		s.openAIFastPolicyCache.Store(&cachedOpenAIFastPolicySettings{
			settings:  cloneOpenAIFastPolicySettings(settings),
			expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano(),
		})
	}
	return settings, err
}

// loadOpenAIFastPolicySettings is the synchronous repository loader used by
// non-gateway callers and by the asynchronous snapshot refresh worker.
func (s *SettingService) loadOpenAIFastPolicySettings(ctx context.Context) (*OpenAIFastPolicySettings, error) {
	if s == nil || s.settingRepo == nil {
		return DefaultOpenAIFastPolicySettings(), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyOpenAIFastPolicySettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return DefaultOpenAIFastPolicySettings(), nil
		}
		return nil, fmt.Errorf("get openai fast policy settings: %w", err)
	}
	if value == "" {
		return DefaultOpenAIFastPolicySettings(), nil
	}

	var settings OpenAIFastPolicySettings
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		// JSON 损坏时静默 fallback 到默认配置会让策略意外失效（管理员配
		// 置的 block/filter 规则被忽略）。记录 Warn 让运维能在出现异常
		// 行为时定位到 settings 表里的脏数据。
		slog.Warn("failed to unmarshal openai fast policy settings, falling back to defaults",
			"error", err,
			"key", SettingKeyOpenAIFastPolicySettings)
		return DefaultOpenAIFastPolicySettings(), nil
	}

	return &settings, nil
}

// SetOpenAIFastPolicySettings 设置 OpenAI fast 策略配置
func (s *SettingService) SetOpenAIFastPolicySettings(ctx context.Context, settings *OpenAIFastPolicySettings) error {
	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}

	validActions := map[string]bool{
		BetaPolicyActionPass: true, BetaPolicyActionFilter: true, BetaPolicyActionBlock: true,
		OpenAIFastPolicyActionForcePriority: true,
	}
	validScopes := map[string]bool{
		BetaPolicyScopeAll: true, BetaPolicyScopeOAuth: true, BetaPolicyScopeAPIKey: true, BetaPolicyScopeBedrock: true,
	}
	validTiers := map[string]bool{
		OpenAIFastTierAny: true, OpenAIFastTierPriority: true, OpenAIFastTierUltrafast: true, OpenAIFastTierFlex: true,
		OpenAIFastTierMissing: true,
	}

	for i, rule := range settings.Rules {
		tier := strings.ToLower(strings.TrimSpace(rule.ServiceTier))
		if tier == "" {
			tier = OpenAIFastTierAny
		}
		if !validTiers[tier] {
			return fmt.Errorf("rule[%d]: invalid service_tier %q", i, rule.ServiceTier)
		}
		settings.Rules[i].ServiceTier = tier
		if !validActions[rule.Action] {
			return fmt.Errorf("rule[%d]: invalid action %q", i, rule.Action)
		}
		if !validScopes[rule.Scope] {
			return fmt.Errorf("rule[%d]: invalid scope %q", i, rule.Scope)
		}
		seenUserIDs := make(map[int64]struct{}, len(rule.UserIDs))
		for j, userID := range rule.UserIDs {
			if userID <= 0 {
				return fmt.Errorf("rule[%d]: user_ids[%d] must be positive", i, j)
			}
			if _, exists := seenUserIDs[userID]; exists {
				return fmt.Errorf("rule[%d]: user_ids[%d] duplicates user_id %d", i, j, userID)
			}
			seenUserIDs[userID] = struct{}{}
		}
		for j, pattern := range rule.ModelWhitelist {
			trimmed := strings.TrimSpace(pattern)
			if trimmed == "" {
				return fmt.Errorf("rule[%d]: model_whitelist[%d] cannot be empty", i, j)
			}
			settings.Rules[i].ModelWhitelist[j] = trimmed
		}
		if rule.FallbackAction != "" && !validActions[rule.FallbackAction] {
			return fmt.Errorf("rule[%d]: invalid fallback_action %q", i, rule.FallbackAction)
		}
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal openai fast policy settings: %w", err)
	}

	if err := s.settingRepo.Set(ctx, SettingKeyOpenAIFastPolicySettings, string(data)); err != nil {
		return err
	}
	s.openAIFastPolicySF.Forget(hotSettingOpenAIFastPolicyKey)
	s.openAIFastPolicyCache.Store(&cachedOpenAIFastPolicySettings{settings: cloneOpenAIFastPolicySettings(settings), expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano()})
	return nil
}

// SetStreamTimeoutSettings 设置流超时处理配置
func (s *SettingService) SetStreamTimeoutSettings(ctx context.Context, settings *StreamTimeoutSettings) error {
	if settings == nil {
		return fmt.Errorf("settings cannot be nil")
	}

	// 验证配置值
	if settings.TempUnschedMinutes < 1 || settings.TempUnschedMinutes > 60 {
		return fmt.Errorf("temp_unsched_minutes must be between 1-60")
	}
	if settings.ThresholdCount < 1 || settings.ThresholdCount > 10 {
		return fmt.Errorf("threshold_count must be between 1-10")
	}
	if settings.ThresholdWindowMinutes < 1 || settings.ThresholdWindowMinutes > 60 {
		return fmt.Errorf("threshold_window_minutes must be between 1-60")
	}

	switch settings.Action {
	case StreamTimeoutActionTempUnsched, StreamTimeoutActionError, StreamTimeoutActionNone:
		// valid
	default:
		return fmt.Errorf("invalid action: %s", settings.Action)
	}

	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal stream timeout settings: %w", err)
	}

	return s.settingRepo.Set(ctx, SettingKeyStreamTimeoutSettings, string(data))
}

// GetDefaultPlatformQuotas 读取系统全局 platform quota JSON key，返回全部允许平台 x 3 window 的设置。
// 永远返回包含全部允许 platform key 的 map（值可能为零值/nil 字段，表示"上层未配置 = 不限制"）。
//
// 使用单个 JSON key（default_platform_quotas），一次 DB roundtrip，消除旧 12-KV 格式的 N+1 问题。
// 容错语义：取值失败或 unmarshal 失败 → 返回补齐全部允许平台 key 的空 map（fail-open，注册不被阻断）。
func (s *SettingService) GetDefaultPlatformQuotas(ctx context.Context) (map[string]*DefaultPlatformQuotaSetting, error) {
	out := make(map[string]*DefaultPlatformQuotaSetting, len(AllowedQuotaPlatforms))
	for _, platform := range AllowedQuotaPlatforms {
		out[platform] = &DefaultPlatformQuotaSetting{}
	}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyDefaultPlatformQuotas)
	if err != nil || raw == "" {
		return out, nil // 无配置 = 全部不限制
	}
	parsed := map[string]*DefaultPlatformQuotaSetting{}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		slog.Warn("[Setting] unmarshal default_platform_quotas failed (fail-open)", "error", err)
		return out, nil
	}
	for _, platform := range AllowedQuotaPlatforms {
		if v := parsed[platform]; v != nil {
			out[platform] = v
		}
	}
	return out, nil // 补齐全部允许 platform key，保持与旧实现一致的下游契约
}

// GetAccountSchedulingThresholds returns per-platform auto-pause thresholds (1..100).
// 100 disables the threshold for that platform. Hot-path cached with singleflight.
func (s *SettingService) GetAccountSchedulingThresholds(ctx context.Context) map[string]int {
	if s == nil || s.settingRepo == nil {
		return defaultAccountSchedulingThresholds()
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		// Thresholds are control-plane settings. Serve the last known value (or
		// conservative defaults) and refresh asynchronously; a model request must
		// never block on this settings query.
		if cached, ok := accountSchedulingThresholdsCache.Load().(*cachedAccountSchedulingThresholds); ok && cached != nil && len(cached.thresholds) > 0 {
			if time.Now().UnixNano() >= cached.expiresAt {
				refreshAccountSchedulingThresholdsAsync(s)
			}
			return cloneAccountSchedulingThresholds(cached.thresholds)
		}
		refreshAccountSchedulingThresholdsAsync(s)
		return defaultAccountSchedulingThresholds()
	}
	if cached, ok := accountSchedulingThresholdsCache.Load().(*cachedAccountSchedulingThresholds); ok {
		if cached != nil && len(cached.thresholds) > 0 && time.Now().UnixNano() < cached.expiresAt {
			return cloneAccountSchedulingThresholds(cached.thresholds)
		}
	}

	result, err, _ := accountSchedulingThresholdsSF.Do(SettingKeyAccountSchedulingThresholds, func() (any, error) {
		if cached, ok := accountSchedulingThresholdsCache.Load().(*cachedAccountSchedulingThresholds); ok {
			if cached != nil && len(cached.thresholds) > 0 && time.Now().UnixNano() < cached.expiresAt {
				return cloneAccountSchedulingThresholds(cached.thresholds), nil
			}
		}

		thresholds := defaultAccountSchedulingThresholds()
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountSchedulingThresholdsDBTimeout)
		defer cancel()

		raw, err := s.settingRepo.GetValue(dbCtx, SettingKeyAccountSchedulingThresholds)
		if err != nil {
			if errors.Is(err, ErrSettingNotFound) {
				accountSchedulingThresholdsCache.Store(&cachedAccountSchedulingThresholds{
					thresholds: cloneAccountSchedulingThresholds(thresholds),
					expiresAt:  time.Now().Add(accountSchedulingThresholdsCacheTTL).UnixNano(),
				})
				return cloneAccountSchedulingThresholds(thresholds), nil
			}
			slog.Warn("failed to get account scheduling thresholds, falling back to defaults", "error", err)
			accountSchedulingThresholdsCache.Store(&cachedAccountSchedulingThresholds{
				thresholds: cloneAccountSchedulingThresholds(thresholds),
				expiresAt:  time.Now().Add(accountSchedulingThresholdsErrorTTL).UnixNano(),
			})
			return cloneAccountSchedulingThresholds(thresholds), nil
		}

		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			if parsed, err := parseAccountSchedulingThresholdsSetting(trimmed); err != nil {
				slog.Warn("failed to parse account scheduling thresholds, falling back to defaults", "error", err)
			} else {
				thresholds = parsed
			}
		}

		accountSchedulingThresholdsCache.Store(&cachedAccountSchedulingThresholds{
			thresholds: cloneAccountSchedulingThresholds(thresholds),
			expiresAt:  time.Now().Add(accountSchedulingThresholdsCacheTTL).UnixNano(),
		})
		return cloneAccountSchedulingThresholds(thresholds), nil
	})
	if err != nil {
		return defaultAccountSchedulingThresholds()
	}
	if thresholds, ok := result.(map[string]int); ok {
		return cloneAccountSchedulingThresholds(thresholds)
	}
	return defaultAccountSchedulingThresholds()
}

func refreshAccountSchedulingThresholdsAsync(s *SettingService) {
	if s == nil || s.settingRepo == nil {
		return
	}
	// Use a separate singleflight key so the refresh can safely call the normal
	// synchronous loader without recursively joining the same flight.
	accountSchedulingThresholdsSF.DoChan(SettingKeyAccountSchedulingThresholds+":refresh", func() (any, error) {
		return s.GetAccountSchedulingThresholds(context.Background()), nil
	})
}

// GetAuthSourcePlatformQuotas 读取指定 auth source 的 platform quota 覆盖（仅返回有配置的平台，override 语义）。
func (s *SettingService) GetAuthSourcePlatformQuotas(ctx context.Context, source string) map[string]*DefaultPlatformQuotaSetting {
	out := map[string]*DefaultPlatformQuotaSetting{}
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyAuthSourcePlatformQuotas(source))
	if err != nil || raw == "" {
		return out // 无 override
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		slog.Warn("[Setting] unmarshal auth source platform quotas failed (fail-open)", "source", source, "error", err)
		return map[string]*DefaultPlatformQuotaSetting{}
	}
	return out // 仅含已配置平台，保持 override 语义
}

// mergePlatformQuotaDefaults 按字段级 patch：src 中非 nil 字段覆盖 dst。
// 区分 nil（"未配置"，保留 dst）vs &0.0（"显式禁用"，覆盖 dst 为 0）
func mergePlatformQuotaDefaults(dst, src *DefaultPlatformQuotaSetting) {
	if src == nil || dst == nil {
		return
	}
	if src.DailyLimitUSD != nil {
		dst.DailyLimitUSD = src.DailyLimitUSD
	}
	if src.WeeklyLimitUSD != nil {
		dst.WeeklyLimitUSD = src.WeeklyLimitUSD
	}
	if src.MonthlyLimitUSD != nil {
		dst.MonthlyLimitUSD = src.MonthlyLimitUSD
	}
}
