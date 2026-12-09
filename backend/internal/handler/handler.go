package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
)

// AdminHandlers contains all admin-related HTTP handlers
type AdminHandlers struct {
	Serverless             *admin.ServerlessHandler
	ExcelGrant             *admin.ExcelGrantHandler
	OpsAutomation          *admin.OpsAutomationHandler
	CredentialGuard        *admin.CredentialGuardHandler
	AccountOps             *admin.AccountOpsHandler
	UpstreamMonitor        *admin.UpstreamMonitorHandler
	UpstreamChannel        *admin.UpstreamChannelHandler
	Mihomo                 *admin.MihomoHandler
	IPRisk                 *admin.IPRiskHandler
	RequestCapture         *admin.RequestCaptureHandler
	Dashboard              *admin.DashboardHandler
	User                   *admin.UserHandler
	Group                  *admin.GroupHandler
	Account                *admin.AccountHandler
	DebugDump              *admin.DebugDumpHandler
	Announcement           *admin.AnnouncementHandler
	DataManagement         *admin.DataManagementHandler
	Backup                 *admin.BackupHandler
	OAuth                  *admin.OAuthHandler
	OpenAIOAuth            *admin.OpenAIOAuthHandler
	GeminiOAuth            *admin.GeminiOAuthHandler
	AntigravityOAuth       *admin.AntigravityOAuthHandler
	GrokOAuth              *admin.GrokOAuthHandler
	CNProvider             *admin.CNProviderHandler
	Proxy                  *admin.ProxyHandler
	Redeem                 *admin.RedeemHandler
	Promo                  *admin.PromoHandler
	Setting                *admin.SettingHandler
	Ops                    *admin.OpsHandler
	System                 *admin.SystemHandler
	Subscription           *admin.SubscriptionHandler
	Usage                  *admin.UsageHandler
	UserAttribute          *admin.UserAttributeHandler
	ErrorPassthrough       *admin.ErrorPassthroughHandler
	TLSFingerprintProfile  *admin.TLSFingerprintProfileHandler
	Plugin                 *admin.PluginHandler
	APIKey                 *admin.AdminAPIKeyHandler
	ScheduledTest          *admin.ScheduledTestHandler
	Channel                *admin.ChannelHandler
	ChannelMonitor         *admin.ChannelMonitorHandler
	ChannelMonitorTemplate *admin.ChannelMonitorRequestTemplateHandler
	ContentModeration      *admin.ContentModerationHandler
	PromptAudit            *securityaudit.PromptAdminHandler
	Payment                *admin.PaymentHandler
	Affiliate              *admin.AffiliateHandler
	Compliance             *admin.ComplianceHandler
	AuditLog               *admin.AuditLogHandler
	GroupQualityCheck      *admin.GroupQualityCheckHandler
	Subsite                *admin.SubsiteHandler
	Team                   *admin.TeamHandler
}

// Handlers contains all HTTP handlers
type Handlers struct {
	Auth              *AuthHandler
	User              *UserHandler
	APIKey            *APIKeyHandler
	Usage             *UsageHandler
	Redeem            *RedeemHandler
	Subscription      *SubscriptionHandler
	Announcement      *AnnouncementHandler
	Ticket            *TicketHandler
	ChannelMonitor    *ChannelMonitorUserHandler
	ChannelMonitorV2  *ChannelMonitorV2Handler
	VendorStatus      *VendorStatusHandler
	GroupWatch        *GroupWatchHandler
	Admin             *AdminHandlers
	Gateway           *GatewayHandler
	OpenAIGateway     *OpenAIGatewayHandler
	Setting           *SettingHandler
	Totp              *TotpHandler
	Passkey           *PasskeyHandler
	Payment           *PaymentHandler
	PaymentWebhook    *PaymentWebhookHandler
	AvailableChannel  *AvailableChannelHandler
	ModelPlaza        *ModelPlazaHandler
	AsyncImage        *AsyncImageHandler
	BatchImage        *BatchImageHandler
	Crypto            *CryptoHandler
	CryptoDeposit     *CryptoDepositHandler
	Bark              *UserBarkHandler
	WebhookNotify     *UserWebhookNotifyHandler
	KeyRotation       *KeyRotationHandler
	IPWhitelistAssist *IPWhitelistAssistHandler
	Subsite           *SubsiteHandler
	SubsiteAdmin      *SubsiteAdminHandler
	Team              *TeamHandler
	TeamAPIKey        *TeamAPIKeyHandler
}

// BuildInfo contains build-time information
type BuildInfo struct {
	Version   string
	BuildType string // "source" for manual builds, "release" for CI builds
}
