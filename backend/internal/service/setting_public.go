package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
)

// SettingCacheVersionProvider is an optional extension implemented by SettingRepository
// to expose a monotonically increasing mutation version for downstream snapshot caches.
type SettingCacheVersionProvider interface {
	CacheVersion() uint64
}

type cachedLoginAgreement struct {
	rawDocs   string
	updatedAt string
	docs      []LoginAgreementDocument
	revision  string
}

var lastLoginAgreementCache atomic.Pointer[cachedLoginAgreement]

func parseLoginAgreementDocumentsAndRevision(rawDocs, updatedAt string) ([]LoginAgreementDocument, string) {
	trimmedUpdatedAt := strings.TrimSpace(updatedAt)
	if cached := lastLoginAgreementCache.Load(); cached != nil &&
		cached.rawDocs == rawDocs &&
		cached.updatedAt == trimmedUpdatedAt {
		return append([]LoginAgreementDocument(nil), cached.docs...), cached.revision
	}
	docs := parseLoginAgreementDocuments(rawDocs)
	revision := buildLoginAgreementRevisionNormalized(trimmedUpdatedAt, docs)
	lastLoginAgreementCache.Store(&cachedLoginAgreement{
		rawDocs:   rawDocs,
		updatedAt: trimmedUpdatedAt,
		docs:      docs,
		revision:  revision,
	})
	return append([]LoginAgreementDocument(nil), docs...), revision
}

// PublicSettingsCacheToken returns a composite cache token for the current request
// context: (repoVersion, subsiteSecToken, cacheable).
//   - cacheable is true only when settingRepo implements SettingCacheVersionProvider,
//     ensuring unit-test stubs mutated in place are never shadowed by stale snapshots.
//   - On active subsite tenants, subsiteSecToken incorporates SubsiteSecurityService's
//     local generation (and distributed versionStore version when configured) so subsite
//     OAuth/Captcha/SMTP changes invalidate immediately.
func (s *SettingService) PublicSettingsCacheToken(ctx context.Context) (repoVersion uint64, subsiteSecToken string, cacheable bool) {
	if s == nil || s.settingRepo == nil {
		return 0, "", false
	}
	vp, ok := s.settingRepo.(SettingCacheVersionProvider)
	if !ok || vp == nil {
		return 0, "", false
	}
	repoVersion = vp.CacheVersion() + s.SettingsInjectionVersion()

	if tenant, hasTenant := SubsiteTenantFromContext(ctx); hasTenant && tenant != nil && tenant.IsActive() {
		if secSvc, ok := s.subsiteSecurityReader.(*SubsiteSecurityService); ok && secSvc != nil {
			localGen := strconv.FormatUint(secSvc.currentLocalGen(), 10)
			if secSvc.versionStore != nil {
				distVer, hasDist := secSvc.versionStore.GetVersion(ctx, tenant.ID)
				if !hasDist || distVer == "" {
					// Fail closed when Redis versionStore is unavailable so cross-instance
					// subsite security mutations cannot be masked by stale local snapshots.
					return repoVersion, "", false
				}
				subsiteSecToken = localGen + ":" + distVer
			} else {
				subsiteSecToken = localGen
			}
		} else if s.subsiteSecurityReader != nil {
			// Unversioned custom SubsiteSecurityReader (e.g., unit test stub):
			// avoid caching across unknown external security mutations.
			return repoVersion, "", false
		}
	}
	return repoVersion, subsiteSecToken, true
}

// buildSubsiteAPIBaseURL constructs a subsite's public API base URL using the
// subsite's own domain while preserving the main site's configured path suffix
// (such as "/v1") so subsite users get the exact same base URL convention as the main site.
func buildSubsiteAPIBaseURL(domain, mainAPIBaseURL string) string {
	cleanDomain := strings.TrimSpace(domain)
	if cleanDomain == "" {
		return ""
	}
	return "https://" + cleanDomain + extractSafeAPIBasePathSuffix(mainAPIBaseURL)
}

func extractSafeAPIBasePathSuffix(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil {
		return ""
	}
	p := strings.TrimRight(strings.TrimSpace(parsed.Path), "/")
	if p == "" || !strings.HasPrefix(p, "/") {
		return ""
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f || p[i] == '\\' {
			return ""
		}
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return ""
		}
	}
	return p
}

func normalizeLoginAgreementMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "checkbox":
		return "checkbox"
	default:
		return defaultLoginAgreementMode
	}
}

func defaultLoginAgreementDocuments() []LoginAgreementDocument {
	return []LoginAgreementDocument{
		{
			ID:        "terms",
			Title:     "服务条款",
			ContentMD: "",
		},
		{
			ID:        "usage-policy",
			Title:     "使用政策",
			ContentMD: "",
		},
		{
			ID:        "supported-regions",
			Title:     "支持的国家和地区",
			ContentMD: "",
		},
		{
			ID:        "service-specific-terms",
			Title:     "服务特定条款",
			ContentMD: "",
		},
	}
}

func normalizeLoginAgreementDocumentID(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	lastSeparator := false
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			_, _ = b.WriteRune(r)
			lastSeparator = false
			continue
		}
		if r == '-' || r == '_' || r == ' ' || r == '.' || r == '/' {
			if !lastSeparator && b.Len() > 0 {
				if r == '_' {
					_, _ = b.WriteRune('_')
				} else {
					_, _ = b.WriteRune('-')
				}
				lastSeparator = true
			}
		}
	}
	return strings.Trim(b.String(), "-_")
}

func normalizeLoginAgreementDocuments(docs []LoginAgreementDocument) []LoginAgreementDocument {
	normalized := make([]LoginAgreementDocument, 0, len(docs))
	seen := make(map[string]int, len(docs))
	for i, doc := range docs {
		title := strings.TrimSpace(doc.Title)
		content := strings.TrimSpace(doc.ContentMD)
		if title == "" && content == "" {
			continue
		}
		id := normalizeLoginAgreementDocumentID(doc.ID)
		if id == "" {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%s", i, title, content)))
			id = hex.EncodeToString(sum[:])[:12]
		}
		baseID := id
		for suffix := 2; seen[id] > 0; suffix++ {
			id = fmt.Sprintf("%s-%d", baseID, suffix)
		}
		seen[id]++
		normalized = append(normalized, LoginAgreementDocument{
			ID:        id,
			Title:     title,
			ContentMD: content,
		})
	}
	return normalized
}

func parseLoginAgreementDocuments(raw string) []LoginAgreementDocument {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultLoginAgreementDocuments()
	}
	var docs []LoginAgreementDocument
	if err := json.Unmarshal([]byte(raw), &docs); err != nil {
		return defaultLoginAgreementDocuments()
	}
	docs = normalizeLoginAgreementDocuments(docs)
	if len(docs) == 0 {
		return defaultLoginAgreementDocuments()
	}
	return docs
}

func marshalLoginAgreementDocuments(docs []LoginAgreementDocument) (string, error) {
	normalized := normalizeLoginAgreementDocuments(docs)
	if len(normalized) == 0 {
		normalized = defaultLoginAgreementDocuments()
	}
	b, err := json.Marshal(normalized)
	if err != nil {
		return "", fmt.Errorf("marshal login agreement documents: %w", err)
	}
	return string(b), nil
}

func buildLoginAgreementRevisionNormalized(trimmedUpdatedAt string, normalized []LoginAgreementDocument) string {
	payload, err := json.Marshal(struct {
		UpdatedAt string                   `json:"updated_at"`
		Documents []LoginAgreementDocument `json:"documents"`
	}{
		UpdatedAt: trimmedUpdatedAt,
		Documents: normalized,
	})
	if err != nil {
		payload = []byte(trimmedUpdatedAt)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])[:16]
}

// cryptoConfigEnabled reads the enabled flag out of the crypto channel's
// stored JSON config. Anything unreadable counts as disabled: the channel is
// opt-in, and a corrupt row must not expose the deposit page.
//
// The process-level CRYPTO_SHARED_ADDRESS_DISABLED switch overrides the stored
// shared_address.enabled flag here too. The raw row still carries the operator's
// original intent (the loader keeps the block so drainable orders stay
// discoverable), so reading it verbatim would advertise a shared-only deposit
// page that DepositInfo and CreateSharedOrder both refuse.
func cryptoConfigEnabled(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	var cfg struct {
		Enabled       bool `json:"enabled"`
		SharedAddress *struct {
			Enabled bool `json:"enabled"`
		} `json:"shared_address"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return false
	}
	if cfg.Enabled {
		return true
	}
	if cfg.SharedAddress == nil || !cfg.SharedAddress.Enabled {
		return false
	}
	return !cryptopay.SharedAddressEnvDisabled()
}

// GetFrontendURL 获取前端基础URL（数据库优先，fallback 到配置文件）
func (s *SettingService) GetFrontendURL(ctx context.Context) string {
	val, _ := s.GetFrontendURLWithError(ctx)
	return val
}

// GetFrontendURLWithError resolves frontend_url (DB preferred, config fallback)
// and returns any transient DB error (non-ErrSettingNotFound) alongside the
// config fallback so callers such as SEO response caching can avoid serving
// public max-age headers for degraded reads.
func (s *SettingService) GetFrontendURLWithError(ctx context.Context) (string, error) {
	if s == nil {
		return "", nil
	}
	var readErr error
	if s.settingRepo != nil {
		val, err := s.settingRepo.GetValue(ctx, SettingKeyFrontendURL)
		if err == nil {
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				return trimmed, nil
			}
		} else if !errors.Is(err, ErrSettingNotFound) {
			readErr = err
		}
	}
	if s.cfg != nil {
		return s.cfg.Server.FrontendURL, readErr
	}
	return "", readErr
}

// GetAPIBaseURL returns the configured platform API base URL (empty if unset or unreadable).
func (s *SettingService) GetAPIBaseURL(ctx context.Context) string {
	if s == nil || s.settingRepo == nil {
		return ""
	}
	val, err := s.settingRepo.GetValue(ctx, SettingKeyAPIBaseURL)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

// GetPublicSettings 获取公开设置（无需登录）
func (s *SettingService) GetPublicSettings(ctx context.Context) (*PublicSettings, error) {
	pub, _, err := s.GetPublicSettingsWithMeta(ctx)
	return pub, err
}

// GetPublicSettingsWithMeta 获取公开设置并返回是否因辅助依赖故障触发降级。
// degraded 为 true 时（例如分站安全配置瞬时查库失败触发 fail-closed），调用方不得
// 写入本地快照缓存，也不应下发 public max-age 缓存头。
func (s *SettingService) GetPublicSettingsWithMeta(ctx context.Context) (*PublicSettings, bool, error) {
	degraded := false
	keys := []string{
		SettingKeyRegistrationEnabled,
		SettingKeyEmailVerifyEnabled,
		SettingKeyForceEmailOnThirdPartySignup,
		SettingKeyRegistrationEmailSuffixWhitelist,
		SettingKeyRegistrationEmailDomainQuotaEnabled,
		SettingKeyRegistrationEmailAliasBlockEnabled,
		SettingKeyPromoCodeEnabled,
		SettingKeyPasswordResetEnabled,
		SettingKeyInvitationCodeEnabled,
		SettingKeyTotpEnabled,
		SettingKeyPasskeyEnabled,
		SettingKeyLoginAgreementEnabled,
		SettingKeyLoginAgreementMode,
		SettingKeyLoginAgreementUpdatedAt,
		SettingKeyLoginAgreementDocuments,
		SettingKeyTurnstileEnabled,
		SettingKeyTurnstileSiteKey,
		SettingKeyTencentCaptchaEnabled,
		SettingKeyTencentCaptchaAppID,
		SettingKeyTencentCaptchaRegion,
		SettingKeyAliyunCaptchaEnabled,
		SettingKeyAliyunCaptchaSceneID,
		SettingKeyAliyunCaptchaPrefix,
		SettingKeyAliyunCaptchaRegion,
		SettingKeyAPIKeyACLTrustForwardedIP,
		SettingKeySiteName,
		SettingKeySiteLogo,
		SettingKeySiteSubtitle,
		SettingKeyFrontendURL,
		SettingKeyAPIBaseURL,
		SettingKeyContactInfo,
		SettingKeyDocURL,
		SettingKeyHomeContent,
		SettingKeyCompactHomeEnabled,
		SettingKeyHideCcsImportButton,
		SettingKeyPurchaseSubscriptionEnabled,
		SettingKeyPurchaseSubscriptionURL,
		SettingKeyTableDefaultPageSize,
		SettingKeyTablePageSizeOptions,
		SettingKeyCustomMenuItems,
		SettingKeyLinuxDoConnectEnabled,
		SettingKeyDingTalkConnectEnabled,
		SettingKeyWeChatConnectEnabled,
		SettingKeyWeChatConnectAppID,
		SettingKeyWeChatConnectAppSecret,
		SettingKeyWeChatConnectOpenAppID,
		SettingKeyWeChatConnectOpenAppSecret,
		SettingKeyWeChatConnectMPAppID,
		SettingKeyWeChatConnectMPAppSecret,
		SettingKeyWeChatConnectMobileAppID,
		SettingKeyWeChatConnectMobileAppSecret,
		SettingKeyWeChatConnectOpenEnabled,
		SettingKeyWeChatConnectMPEnabled,
		SettingKeyWeChatConnectMobileEnabled,
		SettingKeyWeChatConnectMode,
		SettingKeyWeChatConnectScopes,
		SettingKeyWeChatConnectRedirectURL,
		SettingKeyWeChatConnectFrontendRedirectURL,
		SettingKeyBackendModeEnabled,
		SettingPaymentEnabled,
		invoice.SettingKeyInvoiceEnabled,
		SettingKeyOIDCConnectEnabled,
		SettingKeyOIDCConnectProviderName,
		SettingKeyGitHubOAuthEnabled,
		SettingKeyGitHubOAuthClientID,
		SettingKeyGitHubOAuthClientSecret,
		SettingKeyGoogleOAuthEnabled,
		SettingKeyGoogleOAuthClientID,
		SettingKeyGoogleOAuthClientSecret,
		SettingKeyBalanceLowNotifyEnabled,
		SettingKeyBalanceLowNotifyThreshold,
		SettingKeyBalanceLowNotifyRechargeURL,
		SettingKeyBalanceLowNotifyCooldownMinutes,
		SettingKeyBalanceLowNotifyRunwayEnabled,
		SettingKeyBalanceLowNotifyRunwayTiers,
		SettingKeyAccountQuotaNotifyEnabled,
		SettingKeyChannelMonitorEnabled,
		SettingKeyChannelMonitorHideThroughput,
		SettingKeyChannelMonitorHideUserRanking,
		SettingKeyAvailableChannelsEnabled,
		SettingKeyModelPlazaEnabled,
		SettingKeyModelPlazaRequireAuth,
		SettingKeyAffiliateEnabled,
		SettingKeyAffiliateWithdrawalEnabled,
		SettingKeyRiskControlEnabled,
		SettingKeyAllowUserViewErrorRequests,
		SettingKeyUsageUserRankingEnabled,
		SettingKeyTeamsEnabled,
		SettingKeySubsiteEnabled,
		SettingKeyAIToolsEnabled,
		SettingKeyPersonalAPIKeyEnabled,
		SettingKeyAPIKeyCreateVerificationEnabled,
		SettingKeyBarkNotifyEnabled,
		SettingKeyFeishuNotifyEnabled,
		SettingKeyWeComNotifyEnabled,
		SettingKeyCryptoConfig,
		SettingKeySubsiteSelfApplyEnabled,
	}
	keys = append(keys, siteThemeSettingKeys()...)

	settings, err := s.settingRepo.GetMultiple(ctx, keys)
	if err != nil {
		return nil, false, fmt.Errorf("get public settings: %w", err)
	}

	linuxDoEnabled := false
	if raw, ok := settings[SettingKeyLinuxDoConnectEnabled]; ok {
		linuxDoEnabled = raw == "true"
	} else {
		linuxDoEnabled = s.cfg != nil && s.cfg.LinuxDo.Enabled
	}
	dingTalkEnabled := false
	if raw, ok := settings[SettingKeyDingTalkConnectEnabled]; ok {
		dingTalkEnabled = raw == "true"
	} else {
		dingTalkEnabled = s.cfg != nil && s.cfg.DingTalk.Enabled
	}
	oidcEnabled := false
	if raw, ok := settings[SettingKeyOIDCConnectEnabled]; ok {
		oidcEnabled = raw == "true"
	} else {
		oidcEnabled = s.cfg != nil && s.cfg.OIDC.Enabled
	}
	oidcProviderName := strings.TrimSpace(settings[SettingKeyOIDCConnectProviderName])
	if oidcProviderName == "" && s.cfg != nil {
		oidcProviderName = strings.TrimSpace(s.cfg.OIDC.ProviderName)
	}
	if oidcProviderName == "" {
		oidcProviderName = "OIDC"
	}
	gitHubEnabled := s.emailOAuthPublicEnabled(settings, "github")
	googleEnabled := s.emailOAuthPublicEnabled(settings, "google")
	weChatEnabled, weChatOpenEnabled, weChatMPEnabled, weChatMobileEnabled := s.weChatOAuthCapabilitiesFromSettings(settings)

	// Password reset requires email verification to be enabled
	emailVerifyEnabled := settings[SettingKeyEmailVerifyEnabled] == "true"
	passwordResetEnabled := emailVerifyEnabled && settings[SettingKeyPasswordResetEnabled] == "true"
	registrationEmailSuffixWhitelist := ParseRegistrationEmailSuffixWhitelist(
		settings[SettingKeyRegistrationEmailSuffixWhitelist],
	)
	tableDefaultPageSize, tablePageSizeOptions := parseTablePreferences(
		settings[SettingKeyTableDefaultPageSize],
		settings[SettingKeyTablePageSizeOptions],
	)
	tenant, hasTenant := SubsiteTenantFromContext(ctx)
	activeSubsite := hasTenant && tenant != nil && tenant.IsActive()

	var (
		loginAgreementDocuments []LoginAgreementDocument
		loginAgreementUpdatedAt string
		loginAgreementRevision  string
	)
	if !activeSubsite {
		loginAgreementUpdatedAt = strings.TrimSpace(settings[SettingKeyLoginAgreementUpdatedAt])
		if loginAgreementUpdatedAt == "" {
			loginAgreementUpdatedAt = defaultLoginAgreementDate
		}
		loginAgreementDocuments, loginAgreementRevision = parseLoginAgreementDocumentsAndRevision(
			settings[SettingKeyLoginAgreementDocuments],
			loginAgreementUpdatedAt,
		)
	}

	var balanceLowNotifyThreshold float64
	if v, err := strconv.ParseFloat(settings[SettingKeyBalanceLowNotifyThreshold], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
		balanceLowNotifyThreshold = v
	}
	balanceLowNotifyCooldownMinutes := DefaultBalanceLowCooldownMinutes
	if rawCooldown := strings.TrimSpace(settings[SettingKeyBalanceLowNotifyCooldownMinutes]); rawCooldown != "" {
		if parsed, err := strconv.Atoi(rawCooldown); err == nil {
			balanceLowNotifyCooldownMinutes = ClampBalanceLowCooldownMinutes(parsed)
		}
	}
	balanceLowNotifyRunwayEnabled := !isFalseSettingValue(settings[SettingKeyBalanceLowNotifyRunwayEnabled])
	balanceLowNotifyRunwayTiers := FormatRunwayTiersCSV(ParseRunwayTiersCSV(settings[SettingKeyBalanceLowNotifyRunwayTiers]))

	pub := &PublicSettings{
		RegistrationEnabled:                 settings[SettingKeyRegistrationEnabled] == "true",
		EmailVerifyEnabled:                  emailVerifyEnabled,
		ForceEmailOnThirdPartySignup:        settings[SettingKeyForceEmailOnThirdPartySignup] == "true",
		RegistrationEmailSuffixWhitelist:    registrationEmailSuffixWhitelist,
		RegistrationEmailDomainQuotaEnabled: settings[SettingKeyRegistrationEmailDomainQuotaEnabled] == "true",
		RegistrationEmailAliasBlockEnabled:  settings[SettingKeyRegistrationEmailAliasBlockEnabled] == "true",
		PromoCodeEnabled:                    settings[SettingKeyPromoCodeEnabled] != "false", // 默认启用
		PasswordResetEnabled:                passwordResetEnabled,
		InvitationCodeEnabled:               settings[SettingKeyInvitationCodeEnabled] == "true",
		TotpEnabled:                         settings[SettingKeyTotpEnabled] == "true",
		PasskeyEnabled:                      s.passkeyConfigured() && s.passkeySettingEnabled(settings),
		LoginAgreementEnabled:               settings[SettingKeyLoginAgreementEnabled] == "true" && len(loginAgreementDocuments) > 0,
		LoginAgreementMode:                  normalizeLoginAgreementMode(settings[SettingKeyLoginAgreementMode]),
		LoginAgreementUpdatedAt:             loginAgreementUpdatedAt,
		LoginAgreementRevision:              loginAgreementRevision,
		LoginAgreementDocuments:             loginAgreementDocuments,
		TurnstileEnabled:                    settings[SettingKeyTurnstileEnabled] == "true",
		TurnstileSiteKey:                    settings[SettingKeyTurnstileSiteKey],
		TencentCaptchaEnabled:               settings[SettingKeyTencentCaptchaEnabled] == "true",
		TencentCaptchaAppID:                 settings[SettingKeyTencentCaptchaAppID],
		TencentCaptchaRegion:                captcha.NormalizeTencentCaptchaRegion(settings[SettingKeyTencentCaptchaRegion]),
		AliyunCaptchaEnabled:                settings[SettingKeyAliyunCaptchaEnabled] == "true",
		AliyunCaptchaSceneID:                settings[SettingKeyAliyunCaptchaSceneID],
		AliyunCaptchaPrefix:                 settings[SettingKeyAliyunCaptchaPrefix],
		AliyunCaptchaRegion:                 captcha.NormalizeAliyunCaptchaRegion(settings[SettingKeyAliyunCaptchaRegion]),
		SiteName:                            s.getStringOrDefault(settings, SettingKeySiteName, defaultSiteName),
		SiteLogo:                            settings[SettingKeySiteLogo],
		SiteSubtitle:                        s.getStringOrDefault(settings, SettingKeySiteSubtitle, "Subscription to API Conversion Platform"),
		APIBaseURL:                          settings[SettingKeyAPIBaseURL],
		ContactInfo:                         settings[SettingKeyContactInfo],
		DocURL:                              settings[SettingKeyDocURL],
		HomeContent:                         settings[SettingKeyHomeContent],
		CompactHomeEnabled:                  settings[SettingKeyCompactHomeEnabled] == "true",
		HideCcsImportButton:                 settings[SettingKeyHideCcsImportButton] == "true",
		PurchaseSubscriptionEnabled:         settings[SettingKeyPurchaseSubscriptionEnabled] == "true",
		PurchaseSubscriptionURL:             strings.TrimSpace(settings[SettingKeyPurchaseSubscriptionURL]),
		TableDefaultPageSize:                tableDefaultPageSize,
		TablePageSizeOptions:                tablePageSizeOptions,
		CustomMenuItems:                     settings[SettingKeyCustomMenuItems],
		// Custom endpoints are returned only by the authenticated, recharge-gated endpoint.
		CustomEndpoints:          "[]",
		LinuxDoOAuthEnabled:      linuxDoEnabled,
		DingTalkOAuthEnabled:     dingTalkEnabled,
		WeChatOAuthEnabled:       weChatEnabled,
		WeChatOAuthOpenEnabled:   weChatOpenEnabled,
		WeChatOAuthMPEnabled:     weChatMPEnabled,
		WeChatOAuthMobileEnabled: weChatMobileEnabled,
		BackendModeEnabled:       settings[SettingKeyBackendModeEnabled] == "true",
		PaymentEnabled:           settings[SettingPaymentEnabled] == "true" && (s.cfg == nil || !s.cfg.Server.DelegatePayments),
		InvoiceEnabled:           settings[invoice.SettingKeyInvoiceEnabled] == "true" && (s.cfg == nil || !s.cfg.Server.DelegatePayments),
		// The crypto channel ships disabled; the sidebar entry must follow the
		// shared admin switch plus this process's ability to serve the API. The
		// scan-delegation switch (CRYPTO_INSTANCE_ENABLED) deliberately stays
		// out of this expression: a frontend that does not scan must still show
		// a channel that is enabled and locally serviceable.
		CryptoEnabled:                   cryptoConfigEnabled(settings[SettingKeyCryptoConfig]) && CryptoUserAPIReady(s.cfg),
		OIDCOAuthEnabled:                oidcEnabled,
		OIDCOAuthProviderName:           oidcProviderName,
		GitHubOAuthEnabled:              gitHubEnabled,
		GoogleOAuthEnabled:              googleEnabled,
		BalanceLowNotifyEnabled:         settings[SettingKeyBalanceLowNotifyEnabled] == "true",
		AccountQuotaNotifyEnabled:       settings[SettingKeyAccountQuotaNotifyEnabled] == "true",
		BalanceLowNotifyThreshold:       balanceLowNotifyThreshold,
		BalanceLowNotifyRechargeURL:     settings[SettingKeyBalanceLowNotifyRechargeURL],
		BalanceLowNotifyCooldownMinutes: balanceLowNotifyCooldownMinutes,
		BalanceLowNotifyRunwayEnabled:   balanceLowNotifyRunwayEnabled,
		BalanceLowNotifyRunwayTiers:     balanceLowNotifyRunwayTiers,

		ChannelMonitorEnabled:         !isFalseSettingValue(settings[SettingKeyChannelMonitorEnabled]),
		ChannelMonitorHideThroughput:  !isFalseSettingValue(settings[SettingKeyChannelMonitorHideThroughput]),
		ChannelMonitorHideUserRanking: isTrueSettingValue(settings[SettingKeyChannelMonitorHideUserRanking]),

		AvailableChannelsEnabled: settings[SettingKeyAvailableChannelsEnabled] == "true",

		ModelPlazaEnabled:     settings[SettingKeyModelPlazaEnabled] == "true",
		ModelPlazaRequireAuth: settings[SettingKeyModelPlazaRequireAuth] == "true",

		AffiliateEnabled:           settings[SettingKeyAffiliateEnabled] == "true",
		AffiliateWithdrawalEnabled: settings[SettingKeyAffiliateWithdrawalEnabled] == "true" || settings[SettingKeyAffiliateWithdrawalEnabled] == "1",

		RiskControlEnabled: settings[SettingKeyRiskControlEnabled] == "true",

		AllowUserViewErrorRequests: settings[SettingKeyAllowUserViewErrorRequests] == "true",
		UsageUserRankingEnabled:    settings[SettingKeyUsageUserRankingEnabled] == "true",

		TeamsEnabled:                    !isFalseSettingValue(settings[SettingKeyTeamsEnabled]),
		AIToolsEnabled:                  !isFalseSettingValue(settings[SettingKeyAIToolsEnabled]),
		PersonalAPIKeyEnabled:           !isFalseSettingValue(settings[SettingKeyPersonalAPIKeyEnabled]),
		APIKeyCreateVerificationEnabled: !isFalseSettingValue(settings[SettingKeyAPIKeyCreateVerificationEnabled]),
		BarkNotifyEnabled:               !isFalseSettingValue(settings[SettingKeyBarkNotifyEnabled]),
		FeishuNotifyEnabled:             !isFalseSettingValue(settings[SettingKeyFeishuNotifyEnabled]),
		WeComNotifyEnabled:              !isFalseSettingValue(settings[SettingKeyWeComNotifyEnabled]),

		SubsiteEnabled:          isTrueSettingValue(settings[SettingKeySubsiteEnabled]),
		SubsiteSelfApplyEnabled: isTrueSettingValue(settings[SettingKeySubsiteEnabled]) && isTrueSettingValue(settings[SettingKeySubsiteSelfApplyEnabled]),

		SiteTheme: parseSiteThemeSettings(settings),
	}

	if activeSubsite {
		// Project neutral white-label tenant fields and keep all subsite_* /
		// oauth_custom_providers / version fields stripped from subsite payloads.
		pub.TenantIsolated = true
		pub.SiteFooterText = tenant.FooterText
		pub.SiteContactURL = tenant.ContactURL
		pub.SubsiteID = nil
		pub.SubsiteDomain = ""
		pub.SubsiteFooterText = ""
		pub.SubsiteContactURL = ""
		pub.OAuthCustomProviders = nil
		pub.Version = ""
		// H-7: WebAuthn Passkey RPID is bound to the main domain; disable Passkey UI on custom subsite domains.
		pub.PasskeyEnabled = false
		// V-02: Promo codes are main-site-only; disable promo UI on active subsite hosts.
		pub.PromoCodeEnabled = false
		// Isolate main-site legal agreements from subsites (they contain main-site brand/entity/URLs).
		pub.LoginAgreementEnabled = false
		pub.LoginAgreementDocuments = []LoginAgreementDocument{}
		pub.LoginAgreementUpdatedAt = ""
		// Project subsite's own masked usage ranking toggle instead of main-site's.
		pub.UsageUserRankingEnabled = tenant.ShouldEnableUsageRankingPublic()
		// Project subsite's display & onboarding preferences under zero-trace neutral keys.
		pub.APIKeyPlatformOrder = NormalizeSubsiteAPIKeyPlatformOrderForRead(tenant.APIKeyPlatformOrder)
		pub.DefaultSmartRoutingEnabled = tenant.DefaultSmartRoutingEnabled
		pub.LoginAgreementRevision = ""
		// B-6: Clear main-site branding/link fallbacks on subsite domains; subsite invite rebate
		// requires both the platform affiliate switch and the subsite's invite_rebate_enabled toggle.
		pub.AffiliateEnabled = pub.AffiliateEnabled && tenant.InviteRebateEnabled
		pub.AffiliateWithdrawalEnabled = false
		pub.SubsiteEnabled = false
		pub.SubsiteSelfApplyEnabled = false
		pub.DocURL = ""
		pub.HomeContent = ""
		pub.CustomMenuItems = ""
		pub.PurchaseSubscriptionEnabled = false
		pub.PurchaseSubscriptionURL = ""
		pub.BalanceLowNotifyRechargeURL = ""
		pub.OAuthBrokerOrigin = ""
		if name := strings.TrimSpace(tenant.SiteName); name != "" {
			pub.SiteName = name
		} else if domain := strings.TrimSpace(tenant.Domain); domain != "" {
			pub.SiteName = domain
		} else {
			pub.SiteName = defaultSiteName
		}
		pub.SiteSubtitle = strings.TrimSpace(tenant.SiteSubtitle)
		var cfgFrontendURL string
		if s.cfg != nil {
			cfgFrontendURL = s.cfg.Server.FrontendURL
		}
		pub.SiteLogo = SanitizeSubsiteLogoURL(
			tenant.LogoURL,
			settings[SettingKeyFrontendURL],
			cfgFrontendURL,
			settings[SettingKeyAPIBaseURL],
		)
		pub.ContactInfo = strings.TrimSpace(tenant.ContactURL)
		pub.APIBaseURL = buildSubsiteAPIBaseURL(tenant.Domain, settings[SettingKeyAPIBaseURL])

		// Subsite registration email verification isolation: always default to false
		// (never inherit main-site email_verify_enabled). Subsites may opt in via
		// subsite_security_configs; password reset remains available on subsites when
		// platform password_reset_enabled is on, either the platform or the subsite
		// has email verification enabled, and subsite email delivery is not disabled.
		platformEmailVerifyEnabled := emailVerifyEnabled
		platformPasswordResetSetting := settings[SettingKeyPasswordResetEnabled] == "true"
		pub.EmailVerifyEnabled = false
		pub.PasswordResetEnabled = platformEmailVerifyEnabled && platformPasswordResetSetting

		// Subsite captcha isolation: always zero platform captcha keys first so
		// subsites default to captcha-off and never inherit main-site Turnstile keys.
		pub.TurnstileEnabled = false
		pub.TurnstileSiteKey = ""
		pub.TencentCaptchaEnabled = false
		pub.TencentCaptchaAppID = ""
		pub.TencentCaptchaRegion = captcha.TencentCaptchaRegionCN
		pub.AliyunCaptchaEnabled = false
		pub.AliyunCaptchaSceneID = ""
		pub.AliyunCaptchaPrefix = ""
		pub.AliyunCaptchaRegion = captcha.AliyunCaptchaRegionCN

		clearSubsiteOAuth := func() {
			pub.GitHubOAuthEnabled = false
			pub.GoogleOAuthEnabled = false
			pub.LinuxDoOAuthEnabled = false
			pub.OIDCOAuthEnabled = false
			pub.OIDCOAuthProviderName = ""
			pub.WeChatOAuthEnabled = false
			pub.WeChatOAuthOpenEnabled = false
			pub.WeChatOAuthMPEnabled = false
			pub.WeChatOAuthMobileEnabled = false
			pub.DingTalkOAuthEnabled = false
			pub.OAuthBrokerOrigin = ""
			pub.OAuthCustomProviders = nil
			pub.OAuthProviders = nil
		}

		if s.subsiteSecurityReader != nil {
			sec, secErr := s.subsiteSecurityReader.GetPublicSecurity(ctx, tenant.ID)
			if secErr != nil || sec == nil {
				degraded = true
				if secErr != nil {
					slog.Warn("failed to load subsite public security settings", "subsite_id", tenant.ID, "error", secErr)
					pub.PasswordResetEnabled = false
				}
				// Fail-closed on OAuth when subsite security config is missing or cannot be loaded
				// (covers both secErr != nil and the sec == nil edge case).
				clearSubsiteOAuth()
			} else {
				pub.EmailVerifyEnabled = sec.EmailVerifyEnabled && !sec.SMTPDisabled
				if sec.SMTPDisabled {
					pub.PasswordResetEnabled = false
				} else {
					pub.PasswordResetEnabled = platformPasswordResetSetting && (pub.EmailVerifyEnabled || platformEmailVerifyEnabled)
				}
				if !sec.AdminDisabledCaptcha {
					switch sec.CaptchaProvider {
					case SubsiteCaptchaProviderTurnstile:
						if strings.TrimSpace(sec.TurnstileSiteKey) != "" {
							pub.TurnstileEnabled = true
							pub.TurnstileSiteKey = strings.TrimSpace(sec.TurnstileSiteKey)
						}
					case SubsiteCaptchaProviderTencent:
						if strings.TrimSpace(sec.TencentAppID) != "" {
							pub.TencentCaptchaEnabled = true
							pub.TencentCaptchaAppID = strings.TrimSpace(sec.TencentAppID)
							pub.TencentCaptchaRegion = captcha.NormalizeTencentCaptchaRegion(sec.TencentRegion)
						}
					case SubsiteCaptchaProviderAliyun:
						if strings.TrimSpace(sec.AliyunSceneID) != "" && strings.TrimSpace(sec.AliyunPrefix) != "" {
							pub.AliyunCaptchaEnabled = true
							pub.AliyunCaptchaSceneID = strings.TrimSpace(sec.AliyunSceneID)
							pub.AliyunCaptchaPrefix = strings.TrimSpace(sec.AliyunPrefix)
							pub.AliyunCaptchaRegion = captcha.NormalizeAliyunCaptchaRegion(sec.AliyunRegion)
						}
					}
				}

				if sec.AdminDisabledOAuth {
					clearSubsiteOAuth()
				} else {
					var customProviders []string
					hasInheritProvider := false
					for _, provider := range subsiteOAuthProviderOrder {
						po, exists := sec.OAuthProviders[provider]
						mode := SubsiteOAuthModeDisabled
						if exists {
							mode = normalizeSubsiteOAuthMode(po.Mode)
						}
						switch mode {
						case SubsiteOAuthModeDisabled:
							switch provider {
							case SubsiteOAuthProviderGitHub:
								pub.GitHubOAuthEnabled = false
							case SubsiteOAuthProviderGoogle:
								pub.GoogleOAuthEnabled = false
							case SubsiteOAuthProviderLinuxDo:
								pub.LinuxDoOAuthEnabled = false
							case SubsiteOAuthProviderOIDC:
								pub.OIDCOAuthEnabled = false
							case SubsiteOAuthProviderWeChat:
								pub.WeChatOAuthEnabled = false
								pub.WeChatOAuthOpenEnabled = false
								pub.WeChatOAuthMPEnabled = false
								pub.WeChatOAuthMobileEnabled = false
							case SubsiteOAuthProviderDingTalk:
								pub.DingTalkOAuthEnabled = false
							}
						case SubsiteOAuthModeInheritPlatform:
							switch provider {
							case SubsiteOAuthProviderGitHub:
								if pub.GitHubOAuthEnabled {
									hasInheritProvider = true
								}
							case SubsiteOAuthProviderGoogle:
								if pub.GoogleOAuthEnabled {
									hasInheritProvider = true
								}
							case SubsiteOAuthProviderLinuxDo:
								if pub.LinuxDoOAuthEnabled {
									hasInheritProvider = true
								}
							case SubsiteOAuthProviderOIDC:
								if pub.OIDCOAuthEnabled {
									hasInheritProvider = true
								}
							case SubsiteOAuthProviderWeChat:
								if pub.WeChatOAuthEnabled {
									hasInheritProvider = true
								}
							case SubsiteOAuthProviderDingTalk:
								if pub.DingTalkOAuthEnabled {
									hasInheritProvider = true
								}
							}
						case SubsiteOAuthModeCustom:
							if po.Ready {
								customProviders = append(customProviders, provider)
							}
							switch provider {
							case SubsiteOAuthProviderGitHub:
								pub.GitHubOAuthEnabled = po.Ready
							case SubsiteOAuthProviderGoogle:
								pub.GoogleOAuthEnabled = po.Ready
							case SubsiteOAuthProviderLinuxDo:
								pub.LinuxDoOAuthEnabled = po.Ready
							case SubsiteOAuthProviderOIDC:
								pub.OIDCOAuthEnabled = po.Ready
								if name := strings.TrimSpace(po.ProviderName); name != "" {
									pub.OIDCOAuthProviderName = name
								} else {
									pub.OIDCOAuthProviderName = "OIDC"
								}
							case SubsiteOAuthProviderWeChat:
								pub.WeChatOAuthOpenEnabled = po.Ready && po.OpenEnabled
								pub.WeChatOAuthMPEnabled = po.Ready && po.MPEnabled
								pub.WeChatOAuthMobileEnabled = false
								pub.WeChatOAuthEnabled = pub.WeChatOAuthOpenEnabled || pub.WeChatOAuthMPEnabled
							case SubsiteOAuthProviderDingTalk:
								pub.DingTalkOAuthEnabled = po.Ready
							}
						}
					}
					pub.OAuthProviders = customProviders
					if hasInheritProvider {
						pub.OAuthBrokerOrigin = extractOriginFromURL(s.GetFrontendURL(ctx))
					} else {
						pub.OAuthBrokerOrigin = ""
					}
				}
			}
		} else {
			// Default subsite OAuth posture is disabled (never inherit platform OAuth by default).
			clearSubsiteOAuth()
		}
		if !pub.OIDCOAuthEnabled {
			pub.OIDCOAuthProviderName = ""
		}
	}

	return pub, degraded, nil
}

// channelMonitorIntervalMin / channelMonitorIntervalMax bound the default interval
// ChannelMonitorRuntime is the lightweight view of the channel monitor feature
// consumed by the V2 aggregator and user-facing handlers.
type ChannelMonitorRuntime struct {
	Enabled bool
	// HideThroughput: when true, user-facing V2 APIs omit RPM/TPM scale signals.
	HideThroughput bool
	// HideUserRanking: when true, user-facing V2 views hide the user ranking tab
	// and the /users payload. Parsed fail-open (only literal "true" hides it).
	HideUserRanking bool
}

// PassiveAggregationAllowed reports whether V2 passive aggregation may run.
func (r ChannelMonitorRuntime) PassiveAggregationAllowed() bool {
	return r.Enabled
}

// GetChannelMonitorRuntime reads the channel monitor feature flags directly from
// the settings store. Fail-open: on error returns Enabled=true, HideThroughput=true.
func (s *SettingService) GetChannelMonitorRuntime(ctx context.Context) ChannelMonitorRuntime {
	if s == nil || s.settingRepo == nil {
		return ChannelMonitorRuntime{
			Enabled:        true,
			HideThroughput: true,
		}
	}
	vals, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyChannelMonitorEnabled,
		SettingKeyChannelMonitorHideThroughput,
		SettingKeyChannelMonitorHideUserRanking,
	})
	if err != nil {
		return ChannelMonitorRuntime{
			Enabled:        true,
			HideThroughput: true,
		}
	}
	return ChannelMonitorRuntime{
		Enabled:         !isFalseSettingValue(vals[SettingKeyChannelMonitorEnabled]),
		HideThroughput:  !isFalseSettingValue(vals[SettingKeyChannelMonitorHideThroughput]),
		HideUserRanking: isTrueSettingValue(vals[SettingKeyChannelMonitorHideUserRanking]),
	}
}

// AvailableChannelsRuntime is the lightweight view of the available-channels feature
// switch consumed by the user-facing handler.
type AvailableChannelsRuntime struct {
	Enabled bool
}

// GetAvailableChannelsRuntime reads the available-channels feature switch directly
// from the settings store. Fail-closed: on error returns Enabled=false, matching
// the opt-in default (unknown ↔ disabled).
func (s *SettingService) GetAvailableChannelsRuntime(ctx context.Context) AvailableChannelsRuntime {
	vals, err := s.settingRepo.GetMultiple(ctx, []string{SettingKeyAvailableChannelsEnabled})
	if err != nil {
		return AvailableChannelsRuntime{Enabled: false}
	}
	return AvailableChannelsRuntime{
		Enabled: vals[SettingKeyAvailableChannelsEnabled] == "true",
	}
}

// ModelPlazaRuntime is the lightweight view of the model-plaza feature consumed
// by the public plaza handler.
type ModelPlazaRuntime struct {
	Enabled     bool
	RequireAuth bool
	Description string
}

// GetModelPlazaRuntime reads the model-plaza feature switches directly from the
// settings store. Fail-closed: on error returns Enabled=false, matching the
// opt-in default (unknown ↔ disabled).
func (s *SettingService) GetModelPlazaRuntime(ctx context.Context) ModelPlazaRuntime {
	vals, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyModelPlazaEnabled,
		SettingKeyModelPlazaRequireAuth,
		SettingKeyModelPlazaDescription,
	})
	if err != nil {
		return ModelPlazaRuntime{Enabled: false}
	}
	return ModelPlazaRuntime{
		Enabled:     vals[SettingKeyModelPlazaEnabled] == "true",
		RequireAuth: vals[SettingKeyModelPlazaRequireAuth] == "true",
		Description: vals[SettingKeyModelPlazaDescription],
	}
}

// IsUserErrorViewAllowed reads the user-facing error-requests visibility switch
// directly from the settings store. Fail-closed: on error returns false (opt-in default).
func (s *SettingService) IsUserErrorViewAllowed(ctx context.Context) bool {
	vals, err := s.settingRepo.GetMultiple(ctx, []string{SettingKeyAllowUserViewErrorRequests})
	if err != nil {
		slog.Warn("failed to get allow_user_view_error_requests setting, defaulting to false", "error", err)
		return false
	}
	return vals[SettingKeyAllowUserViewErrorRequests] == "true"
}

// IsUsageUserRankingEnabled reads the main-site customer masked usage ranking switch
// directly from the settings store. Fail-closed: on error returns false.
func (s *SettingService) IsUsageUserRankingEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	vals, err := s.settingRepo.GetMultiple(ctx, []string{SettingKeyUsageUserRankingEnabled})
	if err != nil {
		slog.Warn("failed to get usage_user_ranking_enabled setting, defaulting to false", "error", err)
		return false
	}
	return vals[SettingKeyUsageUserRankingEnabled] == "true"
}

// PublicSettingsInjectionPayload is the JSON shape embedded into HTML as
// `window.__APP_CONFIG__` so the frontend can hydrate feature flags & site
// config before the first XHR finishes.
//
// INVARIANT: every `json` tag here MUST also exist on handler/dto.PublicSettings.
// If you forget a feature-flag field here, the frontend's
// `cachedPublicSettings.xxx_enabled` will be `undefined` on refresh until the
// async `/api/v1/settings/public` call returns — which causes opt-in menus
// (strict `=== true`) to flicker off/on. See
// frontend/src/utils/featureFlags.ts for the matching registry.
//
// A unit test diffs this struct's JSON keys against dto.PublicSettings to catch
// drift automatically (see setting_service_injection_test.go).
type PublicSettingsInjectionPayload struct {
	RegistrationEnabled                 bool                     `json:"registration_enabled"`
	EmailVerifyEnabled                  bool                     `json:"email_verify_enabled"`
	RegistrationEmailSuffixWhitelist    []string                 `json:"registration_email_suffix_whitelist"`
	RegistrationEmailDomainQuotaEnabled bool                     `json:"registration_email_domain_quota_enabled"`
	RegistrationEmailAliasBlockEnabled  bool                     `json:"registration_email_alias_block_enabled"`
	PromoCodeEnabled                    bool                     `json:"promo_code_enabled"`
	PasswordResetEnabled                bool                     `json:"password_reset_enabled"`
	InvitationCodeEnabled               bool                     `json:"invitation_code_enabled"`
	TotpEnabled                         bool                     `json:"totp_enabled"`
	PasskeyEnabled                      bool                     `json:"passkey_enabled"`
	LoginAgreementEnabled               bool                     `json:"login_agreement_enabled"`
	LoginAgreementMode                  string                   `json:"login_agreement_mode"`
	LoginAgreementUpdatedAt             string                   `json:"login_agreement_updated_at"`
	LoginAgreementRevision              string                   `json:"login_agreement_revision"`
	LoginAgreementDocuments             []LoginAgreementDocument `json:"login_agreement_documents"`
	TurnstileEnabled                    bool                     `json:"turnstile_enabled"`
	TurnstileSiteKey                    string                   `json:"turnstile_site_key"`
	TencentCaptchaEnabled               bool                     `json:"tencent_captcha_enabled"`
	TencentCaptchaAppID                 string                   `json:"tencent_captcha_app_id"`
	TencentCaptchaRegion                string                   `json:"tencent_captcha_region"`
	AliyunCaptchaEnabled                bool                     `json:"aliyun_captcha_enabled"`
	AliyunCaptchaSceneID                string                   `json:"aliyun_captcha_scene_id"`
	AliyunCaptchaPrefix                 string                   `json:"aliyun_captcha_prefix"`
	AliyunCaptchaRegion                 string                   `json:"aliyun_captcha_region"`
	SiteName                            string                   `json:"site_name"`
	SiteLogo                            string                   `json:"site_logo"`
	SiteSubtitle                        string                   `json:"site_subtitle"`
	APIBaseURL                          string                   `json:"api_base_url"`
	ContactInfo                         string                   `json:"contact_info"`
	DocURL                              string                   `json:"doc_url"`
	HomeContent                         string                   `json:"home_content"`
	CompactHomeEnabled                  bool                     `json:"compact_home_enabled"`
	HideCcsImportButton                 bool                     `json:"hide_ccs_import_button"`
	PurchaseSubscriptionEnabled         bool                     `json:"purchase_subscription_enabled"`
	PurchaseSubscriptionURL             string                   `json:"purchase_subscription_url"`
	TableDefaultPageSize                int                      `json:"table_default_page_size"`
	TablePageSizeOptions                []int                    `json:"table_page_size_options"`
	CustomMenuItems                     json.RawMessage          `json:"custom_menu_items"`
	CustomEndpoints                     json.RawMessage          `json:"custom_endpoints"`
	LinuxDoOAuthEnabled                 bool                     `json:"linuxdo_oauth_enabled"`
	DingTalkOAuthEnabled                bool                     `json:"dingtalk_oauth_enabled"`
	WeChatOAuthEnabled                  bool                     `json:"wechat_oauth_enabled"`
	WeChatOAuthOpenEnabled              bool                     `json:"wechat_oauth_open_enabled"`
	WeChatOAuthMPEnabled                bool                     `json:"wechat_oauth_mp_enabled"`
	WeChatOAuthMobileEnabled            bool                     `json:"wechat_oauth_mobile_enabled"`
	OIDCOAuthEnabled                    bool                     `json:"oidc_oauth_enabled"`
	OIDCOAuthProviderName               string                   `json:"oidc_oauth_provider_name"`
	GitHubOAuthEnabled                  bool                     `json:"github_oauth_enabled"`
	GoogleOAuthEnabled                  bool                     `json:"google_oauth_enabled"`
	BackendModeEnabled                  bool                     `json:"backend_mode_enabled"`
	PaymentEnabled                      bool                     `json:"payment_enabled"`
	InvoiceEnabled                      bool                     `json:"invoice_enabled"`
	CryptoEnabled                       bool                     `json:"crypto_enabled"`
	Version                             string                   `json:"version,omitempty"`
	CodexClientVersion                  string                   `json:"codex_client_version"`
	// 服务器全局时区（IANA 名称与当前 UTC 偏移），高峰时段等服务端本地时间窗口的展示标注用
	ServerTimezone                  string  `json:"server_timezone"`
	ServerUTCOffset                 string  `json:"server_utc_offset"`
	BalanceLowNotifyEnabled         bool    `json:"balance_low_notify_enabled"`
	AccountQuotaNotifyEnabled       bool    `json:"account_quota_notify_enabled"`
	BalanceLowNotifyThreshold       float64 `json:"balance_low_notify_threshold"`
	BalanceLowNotifyRechargeURL     string  `json:"balance_low_notify_recharge_url"`
	BalanceLowNotifyCooldownMinutes int     `json:"balance_low_notify_cooldown_minutes"`
	BalanceLowNotifyRunwayEnabled   bool    `json:"balance_low_notify_runway_enabled"`
	BalanceLowNotifyRunwayTiers     string  `json:"balance_low_notify_runway_tiers"`

	// Feature flags — MUST match the opt-in/opt-out registry in
	// frontend/src/utils/featureFlags.ts. Missing a field here is the bug
	// that hid the "可用渠道" menu on page refresh.
	ChannelMonitorEnabled bool `json:"channel_monitor_enabled"`
	// ChannelMonitorHideThroughput is public so the user UI can hide RPM/TPM
	// without waiting for API redaction alone (defense in depth).
	ChannelMonitorHideThroughput bool `json:"channel_monitor_hide_throughput"`
	// ChannelMonitorHideUserRanking hides the user ranking tab and /users payload
	// from non-admin channel-monitor v2 viewers; default false (visible).
	ChannelMonitorHideUserRanking   bool     `json:"channel_monitor_hide_user_ranking"`
	AvailableChannelsEnabled        bool     `json:"available_channels_enabled"`
	ModelPlazaEnabled               bool     `json:"model_plaza_enabled"`
	ModelPlazaRequireAuth           bool     `json:"model_plaza_require_auth"`
	AffiliateEnabled                bool     `json:"affiliate_enabled"`
	AffiliateWithdrawalEnabled      bool     `json:"affiliate_withdrawal_enabled"`
	RiskControlEnabled              bool     `json:"risk_control_enabled"`
	AllowUserViewErrorRequests      bool     `json:"allow_user_view_error_requests"`
	UsageUserRankingEnabled         bool     `json:"usage_user_ranking_enabled"`
	TeamsEnabled                    bool     `json:"teams_enabled"`
	AIToolsEnabled                  bool     `json:"ai_tools_enabled"`
	PersonalAPIKeyEnabled           bool     `json:"personal_api_key_enabled"`
	APIKeyCreateVerificationEnabled bool     `json:"api_key_create_verification_enabled"`
	APIKeyPlatformOrder             []string `json:"api_key_platform_order,omitempty"`
	DefaultSmartRoutingEnabled      bool     `json:"default_smart_routing_enabled"`
	BarkNotifyEnabled               bool     `json:"bark_notify_enabled"`
	FeishuNotifyEnabled             bool     `json:"feishu_notify_enabled"`
	WeComNotifyEnabled              bool     `json:"wecom_notify_enabled"`

	// Site theme: allowlisted names only; the frontend maps them to built-in palettes.
	ThemePrimary     string  `json:"theme_primary"`
	ThemeNeutral     string  `json:"theme_neutral"`
	ThemeRadius      float64 `json:"theme_radius"`
	ThemeFont        string  `json:"theme_font"`
	ThemeDefaultMode string  `json:"theme_default_mode"`

	TenantIsolated bool     `json:"tenant_isolated,omitempty"`
	SiteFooterText string   `json:"site_footer_text,omitempty"`
	SiteContactURL string   `json:"site_contact_url,omitempty"`
	OAuthProviders []string `json:"oauth_providers,omitempty"`

	SubsiteID               *int64   `json:"subsite_id,omitempty"`
	SubsiteDomain           string   `json:"subsite_domain,omitempty"`
	OAuthBrokerOrigin       string   `json:"oauth_broker_origin,omitempty"`
	OAuthCustomProviders    []string `json:"oauth_custom_providers,omitempty"`
	SubsiteFooterText       string   `json:"subsite_footer_text,omitempty"`
	SubsiteContactURL       string   `json:"subsite_contact_url,omitempty"`
	SubsiteEnabled          *bool    `json:"subsite_enabled,omitempty"`
	SubsiteSelfApplyEnabled *bool    `json:"subsite_self_apply_enabled,omitempty"`
}

// GetPublicSettingsForInjection returns public settings in a format suitable for HTML injection.
// This implements the web.PublicSettingsProvider interface.
func (s *SettingService) GetPublicSettingsForInjection(ctx context.Context) (any, error) {
	settings, err := s.GetPublicSettings(ctx)
	if err != nil {
		return nil, err
	}

	version := s.version
	var subsiteEnabled *bool
	var subsiteSelfApply *bool
	if settings.TenantIsolated {
		version = ""
	} else {
		e := settings.SubsiteEnabled
		subsiteEnabled = &e
		v := settings.SubsiteSelfApplyEnabled
		subsiteSelfApply = &v
	}

	payload := &PublicSettingsInjectionPayload{
		RegistrationEnabled:                 settings.RegistrationEnabled,
		EmailVerifyEnabled:                  settings.EmailVerifyEnabled,
		RegistrationEmailSuffixWhitelist:    settings.RegistrationEmailSuffixWhitelist,
		RegistrationEmailDomainQuotaEnabled: settings.RegistrationEmailDomainQuotaEnabled,
		RegistrationEmailAliasBlockEnabled:  settings.RegistrationEmailAliasBlockEnabled,
		PromoCodeEnabled:                    settings.PromoCodeEnabled,
		PasswordResetEnabled:                settings.PasswordResetEnabled,
		InvitationCodeEnabled:               settings.InvitationCodeEnabled,
		TotpEnabled:                         settings.TotpEnabled,
		PasskeyEnabled:                      settings.PasskeyEnabled,
		LoginAgreementEnabled:               settings.LoginAgreementEnabled,
		LoginAgreementMode:                  settings.LoginAgreementMode,
		LoginAgreementUpdatedAt:             settings.LoginAgreementUpdatedAt,
		LoginAgreementRevision:              settings.LoginAgreementRevision,
		LoginAgreementDocuments:             settings.LoginAgreementDocuments,
		TurnstileEnabled:                    settings.TurnstileEnabled,
		TurnstileSiteKey:                    settings.TurnstileSiteKey,
		TencentCaptchaEnabled:               settings.TencentCaptchaEnabled,
		TencentCaptchaAppID:                 settings.TencentCaptchaAppID,
		TencentCaptchaRegion:                settings.TencentCaptchaRegion,
		AliyunCaptchaEnabled:                settings.AliyunCaptchaEnabled,
		AliyunCaptchaSceneID:                settings.AliyunCaptchaSceneID,
		AliyunCaptchaPrefix:                 settings.AliyunCaptchaPrefix,
		AliyunCaptchaRegion:                 settings.AliyunCaptchaRegion,
		SiteName:                            settings.SiteName,
		SiteLogo:                            settings.SiteLogo,
		SiteSubtitle:                        settings.SiteSubtitle,
		APIBaseURL:                          settings.APIBaseURL,
		ContactInfo:                         settings.ContactInfo,
		DocURL:                              settings.DocURL,
		HomeContent:                         settings.HomeContent,
		CompactHomeEnabled:                  settings.CompactHomeEnabled,
		HideCcsImportButton:                 settings.HideCcsImportButton,
		PurchaseSubscriptionEnabled:         settings.PurchaseSubscriptionEnabled,
		PurchaseSubscriptionURL:             settings.PurchaseSubscriptionURL,
		TableDefaultPageSize:                settings.TableDefaultPageSize,
		TablePageSizeOptions:                settings.TablePageSizeOptions,
		CustomMenuItems:                     filterUserVisibleMenuItems(settings.CustomMenuItems),
		CustomEndpoints:                     safeRawJSONArray(settings.CustomEndpoints),
		LinuxDoOAuthEnabled:                 settings.LinuxDoOAuthEnabled,
		DingTalkOAuthEnabled:                settings.DingTalkOAuthEnabled,
		WeChatOAuthEnabled:                  settings.WeChatOAuthEnabled,
		WeChatOAuthOpenEnabled:              settings.WeChatOAuthOpenEnabled,
		WeChatOAuthMPEnabled:                settings.WeChatOAuthMPEnabled,
		WeChatOAuthMobileEnabled:            settings.WeChatOAuthMobileEnabled,
		OIDCOAuthEnabled:                    settings.OIDCOAuthEnabled,
		OIDCOAuthProviderName:               settings.OIDCOAuthProviderName,
		GitHubOAuthEnabled:                  settings.GitHubOAuthEnabled,
		GoogleOAuthEnabled:                  settings.GoogleOAuthEnabled,
		BackendModeEnabled:                  settings.BackendModeEnabled,
		PaymentEnabled:                      settings.PaymentEnabled,
		InvoiceEnabled:                      settings.InvoiceEnabled,
		CryptoEnabled:                       settings.CryptoEnabled,
		Version:                             version,
		CodexClientVersion:                  CodexCanonicalClientVersion(),
		ServerTimezone:                      timezone.Name(),
		ServerUTCOffset:                     timezone.UTCOffset(),
		BalanceLowNotifyEnabled:             settings.BalanceLowNotifyEnabled,
		AccountQuotaNotifyEnabled:           settings.AccountQuotaNotifyEnabled,
		BalanceLowNotifyThreshold:           settings.BalanceLowNotifyThreshold,
		BalanceLowNotifyRechargeURL:         settings.BalanceLowNotifyRechargeURL,
		BalanceLowNotifyCooldownMinutes:     settings.BalanceLowNotifyCooldownMinutes,
		BalanceLowNotifyRunwayEnabled:       settings.BalanceLowNotifyRunwayEnabled,
		BalanceLowNotifyRunwayTiers:         settings.BalanceLowNotifyRunwayTiers,

		ChannelMonitorEnabled:           settings.ChannelMonitorEnabled,
		ChannelMonitorHideThroughput:    settings.ChannelMonitorHideThroughput,
		ChannelMonitorHideUserRanking:   settings.ChannelMonitorHideUserRanking,
		AvailableChannelsEnabled:        settings.AvailableChannelsEnabled,
		ModelPlazaEnabled:               settings.ModelPlazaEnabled,
		ModelPlazaRequireAuth:           settings.ModelPlazaRequireAuth,
		AffiliateEnabled:                settings.AffiliateEnabled,
		AffiliateWithdrawalEnabled:      settings.AffiliateWithdrawalEnabled,
		RiskControlEnabled:              settings.RiskControlEnabled,
		AllowUserViewErrorRequests:      settings.AllowUserViewErrorRequests,
		UsageUserRankingEnabled:         settings.UsageUserRankingEnabled,
		TeamsEnabled:                    settings.TeamsEnabled,
		AIToolsEnabled:                  settings.AIToolsEnabled,
		PersonalAPIKeyEnabled:           settings.PersonalAPIKeyEnabled,
		APIKeyCreateVerificationEnabled: settings.APIKeyCreateVerificationEnabled,
		APIKeyPlatformOrder:             NormalizeSubsiteAPIKeyPlatformOrderForRead(settings.APIKeyPlatformOrder),
		DefaultSmartRoutingEnabled:      settings.DefaultSmartRoutingEnabled,
		BarkNotifyEnabled:               settings.BarkNotifyEnabled,
		FeishuNotifyEnabled:             settings.FeishuNotifyEnabled,
		WeComNotifyEnabled:              settings.WeComNotifyEnabled,

		ThemePrimary:     settings.SiteTheme.Primary,
		ThemeNeutral:     settings.SiteTheme.Neutral,
		ThemeRadius:      settings.SiteTheme.Radius,
		ThemeFont:        settings.SiteTheme.Font,
		ThemeDefaultMode: settings.SiteTheme.DefaultMode,

		TenantIsolated:          settings.TenantIsolated,
		SiteFooterText:          settings.SiteFooterText,
		SiteContactURL:          settings.SiteContactURL,
		OAuthProviders:          append([]string(nil), settings.OAuthProviders...),
		OAuthBrokerOrigin:       settings.OAuthBrokerOrigin,
		SubsiteEnabled:          subsiteEnabled,
		SubsiteSelfApplyEnabled: subsiteSelfApply,
	}
	if !settings.TenantIsolated {
		payload.SubsiteID = settings.SubsiteID
		payload.SubsiteDomain = settings.SubsiteDomain
		payload.OAuthCustomProviders = append([]string(nil), settings.OAuthCustomProviders...)
		payload.SubsiteFooterText = settings.SubsiteFooterText
		payload.SubsiteContactURL = settings.SubsiteContactURL
	}
	return payload, nil
}

// filterUserVisibleMenuItems filters out admin-only menu items from a raw JSON
// array string, returning only items with visibility != "admin".
func filterUserVisibleMenuItems(raw string) json.RawMessage {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return json.RawMessage("[]")
	}
	var items []struct {
		Visibility string `json:"visibility"`
	}
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return json.RawMessage("[]")
	}

	// Parse full items to preserve all fields
	var fullItems []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fullItems); err != nil {
		return json.RawMessage("[]")
	}

	var filtered []json.RawMessage
	for i, item := range items {
		if item.Visibility != "admin" {
			filtered = append(filtered, fullItems[i])
		}
	}
	if len(filtered) == 0 {
		return json.RawMessage("[]")
	}
	result, err := json.Marshal(filtered)
	if err != nil {
		return json.RawMessage("[]")
	}
	return result
}

// safeRawJSONArray returns raw as json.RawMessage if it's valid JSON, otherwise "[]".
func safeRawJSONArray(raw string) json.RawMessage {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return json.RawMessage("[]")
	}
	if json.Valid([]byte(raw)) {
		return json.RawMessage(raw)
	}
	return json.RawMessage("[]")
}

// CSPAllowedFrameOriginsEnv is an optional comma-separated env allowlist
// constraining which DB-configured origins may enter CSP frame-src.
// Set to "none" to forbid all DB-driven frame-src origins.
const CSPAllowedFrameOriginsEnv = "CSP_ALLOWED_FRAME_ORIGINS"

// GetFrameSrcOrigins returns deduplicated http(s) origins from home_content URL,
// purchase_subscription_url, and all custom_menu_items URLs. Used by the router layer for CSP frame-src injection.
// When CSP_ALLOWED_FRAME_ORIGINS is configured, only origins matching that env allowlist are returned
// (and "none" / invalid-only lists return no DB origins).
func (s *SettingService) GetFrameSrcOrigins(ctx context.Context) ([]string, error) {
	allowedOrigins, allowlistConfigured := parseAllowedFrameSrcOrigins(os.Getenv(CSPAllowedFrameOriginsEnv))
	if allowlistConfigured && len(allowedOrigins) == 0 {
		return nil, nil
	}

	settings, err := s.GetPublicSettings(ctx)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	var origins []string

	addOrigin := func(rawURL string) {
		if origin := extractOriginFromURL(rawURL); origin != "" {
			if allowlistConfigured {
				canonical := canonicalizeFrameSrcOrigin(origin)
				if canonical == "" {
					return
				}
				if _, ok := allowedOrigins[canonical]; !ok {
					return
				}
			}
			if _, ok := seen[origin]; !ok {
				seen[origin] = struct{}{}
				origins = append(origins, origin)
			}
		}
	}

	// home content URL (when home_content is set to a URL for iframe embedding)
	addOrigin(settings.HomeContent)

	// purchase subscription URL
	if settings.PurchaseSubscriptionEnabled {
		addOrigin(settings.PurchaseSubscriptionURL)
	}

	// all custom menu items (including admin-only, since CSP must allow all iframes)
	for _, item := range parseCustomMenuItemURLs(settings.CustomMenuItems) {
		addOrigin(item)
	}

	return origins, nil
}

// parseAllowedFrameSrcOrigins parses CSP_ALLOWED_FRAME_ORIGINS.
// Empty/unset returns (nil, false) for backward compatibility.
// Any non-empty value enters strict allowlist mode (configured=true): "none"
// (or "'none'") or entries with no valid http(s) origins fail closed with an empty set.
func parseAllowedFrameSrcOrigins(raw string) (map[string]struct{}, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	allowed := make(map[string]struct{})
	for _, token := range strings.Split(trimmed, ",") {
		entry := strings.TrimSpace(token)
		if entry == "" {
			continue
		}
		lower := strings.ToLower(entry)
		if lower == "none" || lower == "'none'" {
			return map[string]struct{}{}, true
		}
		if canonical := canonicalizeFrameSrcOrigin(entry); canonical != "" {
			allowed[canonical] = struct{}{}
		}
	}
	return allowed, true
}

// canonicalizeFrameSrcOrigin validates and normalizes an http(s) origin for
// CSP frame-src allowlist matching. Wildcards, userinfo, and CSP separators
// are rejected so no crafted entry can widen CSP directives.
func canonicalizeFrameSrcOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n;,*") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}

// extractOriginFromURL returns the scheme+host origin from rawURL.
// Only http and https schemes are accepted.
func extractOriginFromURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// MainSiteURLs returns configured main-site URLs (DB frontend_url, config FrontendURL,
// and DB api_base_url) so downstream white-label sanitizers can strip main-site references.
func (s *SettingService) MainSiteURLs(ctx context.Context) []string {
	if s == nil {
		return nil
	}
	urls := make([]string, 0, 3)
	if s.settingRepo != nil {
		if vals, err := s.settingRepo.GetMultiple(ctx, []string{SettingKeyFrontendURL, SettingKeyAPIBaseURL}); err == nil {
			if v := strings.TrimSpace(vals[SettingKeyFrontendURL]); v != "" {
				urls = append(urls, v)
			}
			if v := strings.TrimSpace(vals[SettingKeyAPIBaseURL]); v != "" {
				urls = append(urls, v)
			}
		}
	}
	if s.cfg != nil {
		if v := strings.TrimSpace(s.cfg.Server.FrontendURL); v != "" {
			urls = append(urls, v)
		}
	}
	return urls
}

// SanitizeSubsiteLogoURL trims logoURL and strips it to "" when it is an http(s) URL
// pointing to any configured main-site host (or subdomain thereof), preventing legacy
// or misconfigured subsite logo URLs from leaking main-site origins in HTML/API output.
func SanitizeSubsiteLogoURL(logoURL string, mainSiteURLs ...string) string {
	trimmed := strings.TrimSpace(logoURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return trimmed
	}
	logoHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if logoHost == "" {
		return trimmed
	}
	for _, rawMain := range mainSiteURLs {
		mainHost := extractNormalizedHostname(rawMain)
		if mainHost == "" {
			continue
		}
		if logoHost == mainHost || (strings.Contains(mainHost, ".") && strings.HasSuffix(logoHost, "."+mainHost)) {
			return ""
		}
	}
	return trimmed
}

func extractNormalizedHostname(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil {
			return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
		}
		return ""
	}
	if u, err := url.Parse("https://" + trimmed); err == nil {
		return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	}
	return ""
}

// parseCustomMenuItemURLs extracts URLs from a raw JSON array of custom menu items.
func parseCustomMenuItemURLs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var items []struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	urls := make([]string, 0, len(items))
	for _, item := range items {
		if item.URL != "" {
			urls = append(urls, item.URL)
		}
	}
	return urls
}
