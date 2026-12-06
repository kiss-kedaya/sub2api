package handler

import (
	"html"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// SettingHandler 公开设置处理器（无需认证）
type SettingHandler struct {
	settingService           *service.SettingService
	userService              *service.UserService
	notificationEmailService *service.NotificationEmailService
	version                  string
}

// NewSettingHandler 创建公开设置处理器
func NewSettingHandler(settingService *service.SettingService, version string) *SettingHandler {
	return &SettingHandler{
		settingService: settingService,
		version:        version,
	}
}

// SetUserService attaches the authenticated user reader used by gated settings endpoints.
func (h *SettingHandler) SetUserService(userService *service.UserService) {
	h.userService = userService
}

// SetNotificationEmailService attaches the public notification email service without
// changing the constructor signature used by existing tests.
func (h *SettingHandler) SetNotificationEmailService(notificationEmailService *service.NotificationEmailService) {
	h.notificationEmailService = notificationEmailService
}

// GetPublicSettings 获取公开设置
// GET /api/v1/settings/public
func (h *SettingHandler) GetPublicSettings(c *gin.Context) {
	// The payload is public, read-only, and large (it has crossed 100 KB). A login
	// page that remounts on every redirect used to refetch it several times a
	// second per tab and amplify into a rate-limit storm, so let browsers and any
	// CDN in front of us reuse it for a short window instead.
	c.Header("Cache-Control", "public, max-age=30")
	middleware2.AppendVaryHeader(c, "Host")
	settings, err := h.settingService.GetPublicSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	version := h.version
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

	payload := dto.PublicSettings{
		RegistrationEnabled:                 settings.RegistrationEnabled,
		EmailVerifyEnabled:                  settings.EmailVerifyEnabled,
		ForceEmailOnThirdPartySignup:        settings.ForceEmailOnThirdPartySignup,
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
		LoginAgreementDocuments:             publicLoginAgreementDocumentsToDTO(settings.LoginAgreementDocuments),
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
		CustomMenuItems:                     dto.ParseUserVisibleMenuItems(settings.CustomMenuItems),
		CustomEndpoints:                     dto.ParseCustomEndpoints(settings.CustomEndpoints),
		DingTalkOAuthEnabled:                settings.DingTalkOAuthEnabled,
		LinuxDoOAuthEnabled:                 settings.LinuxDoOAuthEnabled,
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
		ServerTimezone:                      timezone.Name(),
		ServerUTCOffset:                     timezone.UTCOffset(),
		BalanceLowNotifyEnabled:             settings.BalanceLowNotifyEnabled,
		AccountQuotaNotifyEnabled:           settings.AccountQuotaNotifyEnabled,
		BalanceLowNotifyThreshold:           settings.BalanceLowNotifyThreshold,
		BalanceLowNotifyRechargeURL:         settings.BalanceLowNotifyRechargeURL,

		ChannelMonitorEnabled:                settings.ChannelMonitorEnabled,
		ChannelMonitorMode:                   settings.ChannelMonitorMode,
		ChannelMonitorDefaultIntervalSeconds: settings.ChannelMonitorDefaultIntervalSeconds,
		ChannelMonitorHideThroughput:         settings.ChannelMonitorHideThroughput,
		ChannelMonitorShowQuota:              settings.ChannelMonitorShowQuota,
		ChannelMonitorHideUserRanking:        settings.ChannelMonitorHideUserRanking,

		AvailableChannelsEnabled: settings.AvailableChannelsEnabled,

		ModelPlazaEnabled:       settings.ModelPlazaEnabled,
		ModelPlazaRequireAuth:   settings.ModelPlazaRequireAuth,
		PluginManagementEnabled: settings.PluginManagementEnabled,

		AffiliateEnabled: settings.AffiliateEnabled,

		RiskControlEnabled: settings.RiskControlEnabled,

		AllowUserViewErrorRequests: settings.AllowUserViewErrorRequests,
		UsageUserRankingEnabled:    settings.UsageUserRankingEnabled,

		TeamsEnabled: settings.TeamsEnabled,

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
	response.Success(c, payload)
}

// GetCustomEndpoints returns admin-configured extra API endpoints only to users
// whose cumulative successful recharge has reached the configured threshold.
// Subsite domains and subsite-attributed users never receive main-site custom endpoints.
// GET /api/v1/user/custom-endpoints
func (h *SettingHandler) GetCustomEndpoints(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	middleware2.AppendVaryHeader(c, "Host")

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.IsActive() {
		response.Success(c, []dto.CustomEndpoint{})
		return
	}
	if h.userService == nil {
		response.Error(c, http.StatusInternalServerError, "User service unavailable")
		return
	}

	user, err := h.userService.GetByID(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		response.Success(c, []dto.CustomEndpoint{})
		return
	}
	raw, err := h.settingService.GetConfiguredCustomEndpoints(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, filterCustomEndpointsByRecharge(dto.ParseCustomEndpoints(raw), user.TotalRecharged))
}

// filterCustomEndpointsByRecharge keeps only the endpoints whose per-endpoint
// minimum recharge is satisfied by the user's lifetime recharge. Endpoints
// without an explicit value keep the historical global threshold, while an
// explicit 0 makes the endpoint visible to every user.
func filterCustomEndpointsByRecharge(endpoints []dto.CustomEndpoint, totalRecharged float64) []dto.CustomEndpoint {
	visible := make([]dto.CustomEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		threshold := service.CustomEndpointRechargeThreshold
		if endpoint.MinRecharge != nil {
			threshold = *endpoint.MinRecharge
		}
		if totalRecharged >= threshold {
			visible = append(visible, endpoint)
		}
	}
	return visible
}

// UnsubscribeNotificationEmail handles optional notification email opt-outs.
// GET /api/v1/settings/email-unsubscribe?token=...
func (h *SettingHandler) UnsubscribeNotificationEmail(c *gin.Context) {
	if h.notificationEmailService == nil {
		response.InternalError(c, "notification email service is not configured")
		return
	}
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		response.BadRequest(c, "token is required")
		return
	}
	result, err := h.notificationEmailService.Unsubscribe(c.Request.Context(), token)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	body := "<!doctype html><html><head><meta charset=\"utf-8\"><title>Unsubscribed</title></head><body style=\"font-family:-apple-system,BlinkMacSystemFont,Segoe UI,sans-serif;padding:32px;\"><h1>Unsubscribed</h1><p>You have unsubscribed <strong>" + html.EscapeString(result.Email) + "</strong> from <strong>" + html.EscapeString(result.Event) + "</strong> emails.</p></body></html>"
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(body))
}

func publicLoginAgreementDocumentsToDTO(items []service.LoginAgreementDocument) []dto.LoginAgreementDocument {
	result := make([]dto.LoginAgreementDocument, 0, len(items))
	for _, item := range items {
		result = append(result, dto.LoginAgreementDocument{
			ID:        item.ID,
			Title:     item.Title,
			ContentMD: item.ContentMD,
		})
	}
	return result
}
