package routes

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// RegisterSubsiteAdminRoutes mounts the Subsite Owner Console (`/api/v1/subsite-admin/*`).
// Preserves the 7-argument signature for unit tests; production callers pass settingService
// via RegisterSubsiteAdminRoutesWithSettings.
func RegisterSubsiteAdminRoutes(
	v1 *gin.RouterGroup,
	h *handler.Handlers,
	jwtAuth middleware.JWTAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
	subsiteOwnerAuth middleware.SubsiteOwnerAuthMiddleware,
	subsiteOwnerStepUp middleware.SubsiteOwnerStepUpMiddleware,
	panelRateLimiter *middleware.PanelRateLimiter,
) {
	var settingService *service.SettingService
	if h != nil && h.SubsiteAdmin != nil {
		settingService = h.SubsiteAdmin.SettingService()
	}
	RegisterSubsiteAdminRoutesWithSettings(v1, h, jwtAuth, auditLog, subsiteOwnerAuth, subsiteOwnerStepUp, panelRateLimiter, settingService)
}

// RegisterSubsiteAdminRoutesWithSettings mounts the Subsite Owner Console (`/api/v1/subsite-admin/*`).
//
// Security layers:
//  1. JWTAuthMiddleware: interactive user authentication
//  2. BackendModeUserGuard: blocks non-admin users when backend mode is active
//  3. PanelRateLimiter: per-user panel rate limiting
//  4. AuditLogMiddleware: global platform audit trail on mutations
//  5. SubsiteOwnerAuthMiddleware: rejects uak_/machine keys, verifies subsite ownership
//     (403 SUBSITE_NOT_OWNER), and enforces lifecycle write gating (pending/suspended/closed)
//  6. SubsiteOwnerStepUpMiddleware: mandatory 2FA + 5-min step-up grant on Tier-4 & money mutations
func RegisterSubsiteAdminRoutesWithSettings(
	v1 *gin.RouterGroup,
	h *handler.Handlers,
	jwtAuth middleware.JWTAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
	subsiteOwnerAuth middleware.SubsiteOwnerAuthMiddleware,
	subsiteOwnerStepUp middleware.SubsiteOwnerStepUpMiddleware,
	panelRateLimiter *middleware.PanelRateLimiter,
	settingService *service.SettingService,
) {
	if h == nil || h.SubsiteAdmin == nil {
		return
	}

	group := v1.Group("/subsite-admin")
	group.Use(middleware.NewMainSiteOnlyMiddleware())
	group.Use(gin.HandlerFunc(jwtAuth))
	group.Use(middleware.BackendModeUserGuard(settingService))
	if panelRateLimiter != nil {
		group.Use(panelRateLimiter.Global())
	}
	if auditLog != nil {
		group.Use(gin.HandlerFunc(auditLog))
	}
	group.Use(gin.HandlerFunc(subsiteOwnerAuth))

	stepUp := gin.HandlerFunc(func(c *gin.Context) {
		// 装配缺失时 fail-closed，绝不因漏注入中间件放行敏感写操作或资金变更。
		middleware.AbortWithError(c, http.StatusServiceUnavailable, "STEP_UP_UNAVAILABLE", "Step-up verification service unavailable")
	})
	if subsiteOwnerStepUp != nil {
		stepUp = gin.HandlerFunc(subsiteOwnerStepUp)
	}

	heavy := gin.HandlerFunc(func(c *gin.Context) { c.Next() })
	if panelRateLimiter != nil {
		heavy = panelRateLimiter.Heavy()
	}

	// Overview & Branding
	group.GET("/overview", h.SubsiteAdmin.GetOverview)
	group.GET("/brand", h.SubsiteAdmin.GetBrand)
	group.PUT("/brand", h.SubsiteAdmin.UpdateBrand)
	group.GET("/display-preferences", h.SubsiteAdmin.GetDisplayPreferences)
	group.PUT("/display-preferences", h.SubsiteAdmin.UpdateDisplayPreferences)

	// Custom & Wildcard Domains
	group.GET("/domains", h.SubsiteAdmin.ListDomains)
	group.POST("/domains", h.SubsiteAdmin.AddDomain)
	group.POST("/domains/wildcard", heavy, h.SubsiteAdmin.ClaimWildcardDomain)
	group.POST("/domains/:id/primary", h.SubsiteAdmin.SetPrimaryDomain)
	group.POST("/domains/:id/verify-dns", heavy, h.SubsiteAdmin.VerifyDomainDNS)
	group.POST("/domains/:id/check-cname", heavy, h.SubsiteAdmin.CheckDomainCNAME)
	group.POST("/domains/:id/check-https", heavy, h.SubsiteAdmin.CheckDomainHTTPS)
	group.DELETE("/domains/:id", heavy, h.SubsiteAdmin.DeleteDomain)

	// Distributable Groups & L1 Pricing
	group.GET("/groups", h.SubsiteAdmin.ListGroups)
	group.GET("/groups/toggle-history", heavy, h.SubsiteAdmin.ListGroupToggleHistory)
	group.GET("/groups/auto-sync-rule", h.SubsiteAdmin.GetGroupAutoSyncRule)
	group.PUT("/groups/auto-sync-rule", stepUp, h.SubsiteAdmin.UpdateGroupAutoSyncRule)
	group.GET("/assignable-groups", h.SubsiteAdmin.ListAssignableGroups)
	group.PUT("/groups/batch", h.SubsiteAdmin.BatchUpdateGroups)
	group.PUT("/groups/sort-order", h.SubsiteAdmin.UpdateGroupSortOrders)
	group.GET("/groups/:group_id/models", h.SubsiteAdmin.ListGroupModels)
	group.PUT("/groups/:group_id", h.SubsiteAdmin.UpdateGroup)

	// Subsite Announcements (strictly scoped to subsite_id)
	group.GET("/announcements", h.SubsiteAdmin.ListAnnouncements)
	group.POST("/announcements", h.SubsiteAdmin.CreateAnnouncement)
	group.POST("/announcements/batch", h.SubsiteAdmin.BatchAnnouncements)
	group.PUT("/announcements/:id", h.SubsiteAdmin.UpdateAnnouncement)
	group.DELETE("/announcements/:id", h.SubsiteAdmin.DeleteAnnouncement)

	// Downstream Users, L2 Pricing & Tier-4 Assisted Security
	group.GET("/users", h.SubsiteAdmin.ListUsers)
	group.POST("/users", stepUp, heavy, h.SubsiteAdmin.CreateUser)
	group.POST("/users/batch", stepUp, h.SubsiteAdmin.BatchUsers)
	group.GET("/users/:id", h.SubsiteAdmin.GetUser)
	group.DELETE("/users/:id", stepUp, heavy, h.SubsiteAdmin.SoftDeleteUser)
	group.GET("/users/:id/clawback-preview", h.SubsiteAdmin.GetUserClawbackPreview)
	group.POST("/users/:id/bonus-clawback", stepUp, h.SubsiteAdmin.ClawbackUserBonus)
	group.POST("/users/:id/balance-clawback", stepUp, h.SubsiteAdmin.ClawbackUserBalance)
	group.PUT("/users/:id/status", h.SubsiteAdmin.UpdateUserStatus)
	group.PUT("/users/:id/balance-disabled", stepUp, h.SubsiteAdmin.UpdateUserBalanceDisabled)
	group.POST("/users/:id/disable-and-reclaim", stepUp, h.SubsiteAdmin.DisableUserAndReclaim)
	group.PUT("/users/:id/allowed-groups", h.SubsiteAdmin.UpdateUserAllowedGroups)
	group.PUT("/users/:id/note", h.SubsiteAdmin.UpdateUserNote)
	group.PUT("/users/:id/group-rates/:group_id", h.SubsiteAdmin.SetUserGroupRate)
	group.DELETE("/users/:id/group-rates/:group_id", h.SubsiteAdmin.DeleteUserGroupRate)
	group.PUT("/users/:id/affiliate-rate", stepUp, h.SubsiteAdmin.SetUserAffiliateRate)
	group.DELETE("/users/:id/affiliate-rate", stepUp, h.SubsiteAdmin.DeleteUserAffiliateRate)
	group.POST("/users/:id/reset-password", stepUp, h.SubsiteAdmin.ResetUserPassword)
	group.GET("/users/:id/api-keys", h.SubsiteAdmin.ListUserAPIKeys)
	group.POST("/users/:id/api-keys/:key_id/disable", stepUp, h.SubsiteAdmin.DisableUserAPIKey)
	group.POST("/users/:id/api-keys/:key_id/restore", stepUp, h.SubsiteAdmin.RestoreUserAPIKey)

	// Subsite Custom Invite Rebate Config & Per-User Rates (R1)
	group.GET("/affiliate-config", h.SubsiteAdmin.GetAffiliateConfig)
	group.PUT("/affiliate-config", stepUp, h.SubsiteAdmin.UpdateAffiliateConfig)
	group.GET("/affiliate-user-rates", h.SubsiteAdmin.ListAffiliateUserRates)
	group.POST("/affiliate-user-rates/batch", stepUp, h.SubsiteAdmin.BatchAffiliateUserRates)
	group.GET("/affiliate-records", heavy, h.SubsiteAdmin.ListAffiliateRecords)

	// Customer Usage Logs, Stats, Charts, Filter Helpers & CSV Export (R1 / Wave C)
	usage := group.Group("/usage")
	usage.Use(heavy)
	usage.GET("", h.SubsiteAdmin.ListUsage)
	usage.GET("/stats", h.SubsiteAdmin.GetUsageStats)
	usage.GET("/dashboard/trend", h.SubsiteAdmin.GetUsageTrend)
	usage.GET("/dashboard/models", h.SubsiteAdmin.GetUsageModels)
	usage.GET("/dashboard/user-breakdown", h.SubsiteAdmin.GetUsageUserBreakdown)
	usage.GET("/export", stepUp, h.SubsiteAdmin.ExportUsage)
	usage.GET("/users", h.SubsiteAdmin.SearchUsageUsers)
	usage.GET("/api-keys", h.SubsiteAdmin.SearchUsageAPIKeys)
	usage.GET("/groups", h.SubsiteAdmin.ListUsageGroups)
	usage.GET("/errors", h.SubsiteAdmin.ListUsageErrors)
	usage.GET("/errors/:id", h.SubsiteAdmin.GetUsageErrorDetail)

	// Orders, Commission Ledger & Wallet
	group.GET("/orders", heavy, h.SubsiteAdmin.ListOrders)
	group.GET("/orders/:id", h.SubsiteAdmin.GetOrderDetail)
	group.POST("/orders/:id/refund-request", stepUp, h.SubsiteAdmin.SubmitOrderRefundRequest)
	group.GET("/commission-ledger", heavy, h.SubsiteAdmin.ListCommissionLedger)
	group.POST("/commission/transfer-to-balance", stepUp, h.SubsiteAdmin.TransferCommissionToBalance)

	// Payout Account & Commission Withdrawals
	// Payout-account routes intentionally omit SubsiteOwnerStepUpMiddleware so owners
	// without 2FA can verify edits via purpose-isolated Email Code inside the service gate.
	group.GET("/payout-account", h.SubsiteAdmin.GetPayoutAccount)
	group.GET("/payout-account/alipay-qr", h.SubsiteAdmin.GetPayoutAlipayQR)
	group.POST("/payout-account/send-verify-code", heavy, h.SubsiteAdmin.SendPayoutVerifyCode)
	group.PUT("/payout-account", heavy, h.SubsiteAdmin.UpdatePayoutAccount)
	group.POST("/payout-account/alipay-qr", heavy, h.SubsiteAdmin.UploadPayoutAlipayQR)
	group.GET("/withdrawals", heavy, h.SubsiteAdmin.ListWithdrawals)
	group.POST("/withdrawals", stepUp, h.SubsiteAdmin.CreateWithdrawal)
	group.POST("/withdrawals/:id/cancel", h.SubsiteAdmin.CancelWithdrawal)
	group.GET("/withdrawals/:id/alipay-qr", h.SubsiteAdmin.GetWithdrawalAlipayQR)

	// Subsite-Scoped Redeem Codes & Direct Transfers
	group.GET("/redeem-codes", h.SubsiteAdmin.ListRedeemCodes)
	if panelRateLimiter != nil {
		group.POST("/redeem-codes/lookup", panelRateLimiter.SubsiteRedeemLookup(), h.SubsiteAdmin.LookupRedeemCode)
	} else {
		group.POST("/redeem-codes/lookup", h.SubsiteAdmin.LookupRedeemCode)
	}
	group.POST("/redeem-codes", stepUp, h.SubsiteAdmin.CreateRedeemCodes)
	group.POST("/redeem-codes/batch-revoke", stepUp, h.SubsiteAdmin.BatchRevokeRedeemCodes)
	group.POST("/redeem-codes/:id/revoke", stepUp, h.SubsiteAdmin.RevokeRedeemCode)
	group.GET("/bonus-redeem-codes", h.SubsiteAdmin.ListBonusRedeemCodes)
	group.POST("/bonus-redeem-codes", stepUp, h.SubsiteAdmin.CreateBonusRedeemCodes)
	group.POST("/bonus-redeem-codes/batch-revoke", stepUp, h.SubsiteAdmin.BatchRevokeBonusRedeemCodes)
	group.POST("/bonus-redeem-codes/:id/revoke", stepUp, h.SubsiteAdmin.RevokeBonusRedeemCode)
	group.POST("/balance-transfers", stepUp, h.SubsiteAdmin.CreateBalanceTransfer)

	// Tickets
	group.GET("/tickets", h.SubsiteAdmin.ListTickets)
	group.GET("/tickets/settings", h.SubsiteAdmin.GetTicketSettings)
	group.PUT("/tickets/settings", h.SubsiteAdmin.UpdateTicketSettings)
	group.POST("/tickets", h.SubsiteAdmin.CreateTicket)
	group.POST("/tickets/batch", h.SubsiteAdmin.BatchTickets)
	group.POST("/tickets/attachments", h.SubsiteAdmin.UploadTicketAttachment)
	group.DELETE("/tickets/attachments/:attachmentId", h.SubsiteAdmin.DeletePendingTicketAttachment)
	group.GET("/tickets/:id", h.SubsiteAdmin.GetTicket)
	group.GET("/tickets/:id/attachments/:attachmentId", h.SubsiteAdmin.GetTicketAttachment)
	group.POST("/tickets/:id/reply", h.SubsiteAdmin.ReplyTicket)
	group.PUT("/tickets/:id/status", h.SubsiteAdmin.UpdateTicketStatus)

	// Immutable Audit Logs
	group.GET("/audit-logs", heavy, h.SubsiteAdmin.ListAuditLogs)

	// Security Isolation (Captcha, OAuth, SMTP)
	group.GET("/security", h.SubsiteAdmin.GetSecurity)
	group.PUT("/security/captcha", stepUp, h.SubsiteAdmin.UpdateSecurityCaptcha)
	group.PUT("/security/oauth", stepUp, h.SubsiteAdmin.UpdateSecurityOAuth)
	group.PUT("/security/smtp", stepUp, h.SubsiteAdmin.UpdateSecuritySMTP)
	if panelRateLimiter != nil {
		group.POST("/security/smtp/test", stepUp, panelRateLimiter.SubsiteSMTPTest(), h.SubsiteAdmin.TestSecuritySMTP)
	} else {
		group.POST("/security/smtp/test", stepUp, h.SubsiteAdmin.TestSecuritySMTP)
	}

	// Self-Operated Upstream Accounts & Groups (R2/R3/R4)
	selfAccounts := group.Group("/self-operated/accounts")
	selfAccounts.GET("", h.SubsiteAdmin.ListSelfOperatedAccounts)
	selfAccounts.GET("/upstream-billing-rates", h.SubsiteAdmin.GetSelfOperatedAccountUpstreamBillingRates)
	selfAccounts.POST("", stepUp, h.SubsiteAdmin.CreateSelfOperatedAccount)
	selfAccounts.POST("/batch", stepUp, h.SubsiteAdmin.BatchSelfOperatedAccounts)
	selfAccounts.POST("/models/sync-upstream-preview", stepUp, heavy, h.SubsiteAdmin.SyncSelfOperatedAccountUpstreamModelsPreview)
	selfAccounts.POST("/upstream-request-id-header/detect-preview", stepUp, heavy, h.SubsiteAdmin.DetectSelfOperatedAccountUpstreamRequestIDHeaderPreview)
	selfAccounts.POST("/upstream-billing-probe/batch", heavy, h.SubsiteAdmin.ProbeSelfOperatedAccountsUpstreamBillingBatch)
	selfAccounts.GET("/:id", h.SubsiteAdmin.GetSelfOperatedAccount)
	selfAccounts.POST("/:id/duplicate", stepUp, h.SubsiteAdmin.DuplicateSelfOperatedAccount)
	selfAccounts.PUT("/:id", stepUp, h.SubsiteAdmin.UpdateSelfOperatedAccount)
	selfAccounts.PATCH("/:id/status", stepUp, h.SubsiteAdmin.ToggleSelfOperatedAccountStatus)
	selfAccounts.PUT("/:id/status", stepUp, h.SubsiteAdmin.ToggleSelfOperatedAccountStatus)
	selfAccounts.DELETE("/:id", stepUp, h.SubsiteAdmin.DeleteSelfOperatedAccount)
	selfAccounts.POST("/:id/test", heavy, h.SubsiteAdmin.TestSelfOperatedAccount)
	selfAccounts.GET("/:id/models", h.SubsiteAdmin.GetSelfOperatedAccountModels)
	selfAccounts.POST("/:id/models/sync-upstream", heavy, stepUp, h.SubsiteAdmin.SyncSelfOperatedAccountUpstreamModels)
	selfAccounts.POST("/:id/upstream-request-id-header/detect", stepUp, heavy, h.SubsiteAdmin.DetectSelfOperatedAccountUpstreamRequestIDHeader)
	selfAccounts.POST("/:id/upstream-billing-probe", heavy, h.SubsiteAdmin.ProbeSelfOperatedAccountUpstreamBilling)
	selfAccounts.PUT("/:id/upstream-billing-probe", stepUp, h.SubsiteAdmin.SetSelfOperatedAccountUpstreamBillingProbeEnabled)
	selfAccounts.GET("/:id/scheduled-test-plans", h.SubsiteAdmin.ListSelfOperatedScheduledTestPlans)

	selfScheduled := group.Group("/self-operated/scheduled-test-plans")
	selfScheduled.POST("", stepUp, heavy, h.SubsiteAdmin.CreateSelfOperatedScheduledTestPlan)
	selfScheduled.PUT("/:id", stepUp, heavy, h.SubsiteAdmin.UpdateSelfOperatedScheduledTestPlan)
	selfScheduled.DELETE("/:id", stepUp, h.SubsiteAdmin.DeleteSelfOperatedScheduledTestPlan)
	selfScheduled.GET("/:id/results", heavy, h.SubsiteAdmin.ListSelfOperatedScheduledTestResults)

	selfGroups := group.Group("/self-operated/groups")
	selfGroups.GET("", h.SubsiteAdmin.ListSelfOperatedGroups)
	selfGroups.GET("/:id", h.SubsiteAdmin.GetSelfOperatedGroup)
	selfGroups.POST("", stepUp, h.SubsiteAdmin.CreateSelfOperatedGroup)
	selfGroups.POST("/batch", stepUp, h.SubsiteAdmin.BatchSelfOperatedGroups)
	selfGroups.POST("/:id/duplicate", stepUp, h.SubsiteAdmin.DuplicateSelfOperatedGroup)
	selfGroups.PUT("/:id", stepUp, h.SubsiteAdmin.UpdateSelfOperatedGroup)
	selfGroups.PATCH("/:id/status", stepUp, h.SubsiteAdmin.ToggleSelfOperatedGroupStatus)
	selfGroups.PUT("/:id/status", stepUp, h.SubsiteAdmin.ToggleSelfOperatedGroupStatus)
	selfGroups.PATCH("/:id/funding-mode", stepUp, h.SubsiteAdmin.SwitchSelfOperatedGroupFundingMode)
	selfGroups.PUT("/:id/funding-mode", stepUp, h.SubsiteAdmin.SwitchSelfOperatedGroupFundingMode)
	selfGroups.PUT("/:id/accounts", stepUp, h.SubsiteAdmin.BindSelfOperatedGroupAccounts)
	selfGroups.GET("/:id/auto-priority/preview", h.SubsiteAdmin.PreviewSelfOperatedGroupAutoPriority)
	selfGroups.POST("/:id/auto-priority", stepUp, h.SubsiteAdmin.AutoConfigureSelfOperatedGroupPriority)
	selfGroups.GET("/:id/quality-check", h.SubsiteAdmin.GetSelfOperatedGroupQualityCheck)
	selfGroups.PUT("/:id/quality-check", stepUp, h.SubsiteAdmin.SetSelfOperatedGroupQualityCheck)
	selfGroups.DELETE("/:id", stepUp, h.SubsiteAdmin.DeleteSelfOperatedGroup)

	// Self-Operated Channel Pricing + Peak/Valley (R5 Part A)
	selfChannels := group.Group("/self-operated/channels")
	selfChannels.GET("", h.SubsiteAdmin.ListSelfOperatedChannels)
	selfChannels.GET("/model-pricing", h.SubsiteAdmin.GetSelfOperatedChannelModelDefaultPricing)
	selfChannels.GET("/pricing/sync-models", h.SubsiteAdmin.SyncSelfOperatedChannelPricingModels)
	selfChannels.POST("/pricing/sync-upstream-time-pricing", heavy, h.SubsiteAdmin.SyncSelfOperatedChannelUpstreamTimePricing)
	selfChannels.POST("/domestic-pricing-batch", heavy, h.SubsiteAdmin.DomesticPricingBatchSelfOperatedChannel)
	selfChannels.GET("/:id", h.SubsiteAdmin.GetSelfOperatedChannel)
	selfChannels.POST("", stepUp, h.SubsiteAdmin.CreateSelfOperatedChannel)
	selfChannels.POST("/batch", stepUp, h.SubsiteAdmin.BatchSelfOperatedChannels)
	selfChannels.POST("/:id/duplicate", stepUp, h.SubsiteAdmin.DuplicateSelfOperatedChannel)
	selfChannels.PUT("/:id", stepUp, h.SubsiteAdmin.UpdateSelfOperatedChannel)
	selfChannels.DELETE("/:id", stepUp, h.SubsiteAdmin.DeleteSelfOperatedChannel)

	// Self-Operated Channel Monitoring V2 (R5 Part B)
	// Decoupled from main-site channel_monitor_mode / global enabled toggle:
	// subsite self-operated monitoring runs purely on tenant-owned self-operated groups.
	selfMonitorV2 := group.Group("/self-operated/channel-monitor-v2")
	if panelRateLimiter != nil {
		selfMonitorV2.Use(panelRateLimiter.Heavy())
	}
	selfMonitorV2.GET("/dimensions", h.SubsiteAdmin.GetSelfOperatedChannelMonitorDimensions)
	selfMonitorV2.GET("/snapshot", h.SubsiteAdmin.GetSelfOperatedChannelMonitorSnapshot)
	selfMonitorV2.GET("/models", h.SubsiteAdmin.GetSelfOperatedChannelMonitorModels)
	selfMonitorV2.GET("/matrix", h.SubsiteAdmin.GetSelfOperatedChannelMonitorMatrix)
	selfMonitorV2.GET("/errors", h.SubsiteAdmin.GetSelfOperatedChannelMonitorErrors)
	selfMonitorV2.GET("/users", h.SubsiteAdmin.GetSelfOperatedChannelMonitorUsers)
	selfMonitorV2.GET("/quality-events", h.SubsiteAdmin.GetSelfOperatedChannelMonitorQualityEvents)
	selfMonitorV2.GET("/quality-events/:id/artwork", h.SubsiteAdmin.GetSelfOperatedChannelMonitorQualityArtwork)

	// Self-Operated Static Proxy Pool (HTTP/HTTPS/SOCKS5/SOCKS5H only)
	selfProxies := group.Group("/self-operated/proxies")
	selfProxies.GET("", h.SubsiteAdmin.ListSelfOperatedProxies)
	selfProxies.GET("/all", h.SubsiteAdmin.ListAllActiveSelfOperatedProxies)
	selfProxies.POST("", stepUp, h.SubsiteAdmin.CreateSelfOperatedProxy)
	selfProxies.POST("/test-preview", stepUp, heavy, h.SubsiteAdmin.TestSelfOperatedProxyPreview)
	selfProxies.PUT("/:id", stepUp, h.SubsiteAdmin.UpdateSelfOperatedProxy)
	selfProxies.DELETE("/:id", stepUp, h.SubsiteAdmin.DeleteSelfOperatedProxy)
	selfProxies.POST("/:id/test", stepUp, heavy, h.SubsiteAdmin.TestSelfOperatedProxy)
}
