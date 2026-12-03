package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

// RegisterSubsiteAdminRoutes mounts the Subsite Owner Console (`/api/v1/subsite-admin/*`).
//
// Security layers:
//  1. JWTAuthMiddleware: interactive user authentication
//  2. PanelRateLimiter: per-user panel rate limiting
//  3. AuditLogMiddleware: global platform audit trail on mutations
//  4. SubsiteOwnerAuthMiddleware: rejects uak_/machine keys, verifies subsite ownership
//     (403 SUBSITE_NOT_OWNER), and enforces lifecycle write gating (pending/suspended/closed)
//  5. SubsiteOwnerStepUpMiddleware: mandatory 2FA + 5-min step-up grant on Tier-4 & money mutations
func RegisterSubsiteAdminRoutes(
	v1 *gin.RouterGroup,
	h *handler.Handlers,
	jwtAuth middleware.JWTAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
	subsiteOwnerAuth middleware.SubsiteOwnerAuthMiddleware,
	subsiteOwnerStepUp middleware.SubsiteOwnerStepUpMiddleware,
	panelRateLimiter *middleware.PanelRateLimiter,
) {
	if h == nil || h.SubsiteAdmin == nil {
		return
	}

	group := v1.Group("/subsite-admin")
	group.Use(gin.HandlerFunc(jwtAuth))
	if panelRateLimiter != nil {
		group.Use(panelRateLimiter.Global())
	}
	if auditLog != nil {
		group.Use(gin.HandlerFunc(auditLog))
	}
	group.Use(gin.HandlerFunc(subsiteOwnerAuth))

	stepUp := gin.HandlerFunc(func(c *gin.Context) { c.Next() })
	if subsiteOwnerStepUp != nil {
		stepUp = gin.HandlerFunc(subsiteOwnerStepUp)
	}

	// Overview & Branding
	group.GET("/overview", h.SubsiteAdmin.GetOverview)
	group.GET("/brand", h.SubsiteAdmin.GetBrand)
	group.PUT("/brand", h.SubsiteAdmin.UpdateBrand)

	// Custom Domains
	group.GET("/domains", h.SubsiteAdmin.ListDomains)
	group.POST("/domains", h.SubsiteAdmin.AddDomain)
	group.POST("/domains/:id/verify-dns", h.SubsiteAdmin.VerifyDomainDNS)
	group.POST("/domains/:id/check-cname", h.SubsiteAdmin.CheckDomainCNAME)
	group.POST("/domains/:id/check-https", h.SubsiteAdmin.CheckDomainHTTPS)
	group.DELETE("/domains/:id", h.SubsiteAdmin.DeleteDomain)

	// Distributable Groups & L1 Pricing
	group.GET("/groups", h.SubsiteAdmin.ListGroups)
	group.PUT("/groups/batch", h.SubsiteAdmin.BatchUpdateGroups)
	group.PUT("/groups/:group_id", h.SubsiteAdmin.UpdateGroup)

	// Subsite Announcements (strictly scoped to subsite_id)
	group.GET("/announcements", h.SubsiteAdmin.ListAnnouncements)
	group.POST("/announcements", h.SubsiteAdmin.CreateAnnouncement)
	group.PUT("/announcements/:id", h.SubsiteAdmin.UpdateAnnouncement)
	group.DELETE("/announcements/:id", h.SubsiteAdmin.DeleteAnnouncement)

	// Downstream Users, L2 Pricing & Tier-4 Assisted Security
	group.GET("/users", h.SubsiteAdmin.ListUsers)
	group.GET("/users/:id", h.SubsiteAdmin.GetUser)
	group.PUT("/users/:id/status", h.SubsiteAdmin.UpdateUserStatus)
	group.PUT("/users/:id/allowed-groups", h.SubsiteAdmin.UpdateUserAllowedGroups)
	group.PUT("/users/:id/group-rates/:group_id", h.SubsiteAdmin.SetUserGroupRate)
	group.DELETE("/users/:id/group-rates/:group_id", h.SubsiteAdmin.DeleteUserGroupRate)
	group.PUT("/users/:id/affiliate-rate", stepUp, h.SubsiteAdmin.SetUserAffiliateRate)
	group.DELETE("/users/:id/affiliate-rate", stepUp, h.SubsiteAdmin.DeleteUserAffiliateRate)
	group.POST("/users/:id/reset-password", stepUp, h.SubsiteAdmin.ResetUserPassword)
	group.GET("/users/:id/api-keys", h.SubsiteAdmin.ListUserAPIKeys)
	group.POST("/users/:id/api-keys/:key_id/disable", stepUp, h.SubsiteAdmin.DisableUserAPIKey)

	// Subsite Custom Invite Rebate Config & Per-User Rates (R1)
	group.GET("/affiliate-config", h.SubsiteAdmin.GetAffiliateConfig)
	group.PUT("/affiliate-config", stepUp, h.SubsiteAdmin.UpdateAffiliateConfig)
	group.GET("/affiliate-user-rates", h.SubsiteAdmin.ListAffiliateUserRates)

	// Orders, Commission Ledger & Wallet
	group.GET("/orders", h.SubsiteAdmin.ListOrders)
	group.GET("/commission-ledger", h.SubsiteAdmin.ListCommissionLedger)
	group.POST("/commission/transfer-to-balance", stepUp, h.SubsiteAdmin.TransferCommissionToBalance)

	// Subsite-Scoped Redeem Codes & Direct Transfers
	group.GET("/redeem-codes", h.SubsiteAdmin.ListRedeemCodes)
	group.POST("/redeem-codes", stepUp, h.SubsiteAdmin.CreateRedeemCodes)
	group.POST("/redeem-codes/:id/revoke", stepUp, h.SubsiteAdmin.RevokeRedeemCode)
	group.GET("/bonus-redeem-codes", h.SubsiteAdmin.ListBonusRedeemCodes)
	group.POST("/bonus-redeem-codes", stepUp, h.SubsiteAdmin.CreateBonusRedeemCodes)
	group.POST("/bonus-redeem-codes/:id/revoke", stepUp, h.SubsiteAdmin.RevokeBonusRedeemCode)
	group.POST("/balance-transfers", stepUp, h.SubsiteAdmin.CreateBalanceTransfer)

	// Tickets
	group.GET("/tickets", h.SubsiteAdmin.ListTickets)
	group.POST("/tickets", h.SubsiteAdmin.CreateTicket)
	group.POST("/tickets/attachments", h.SubsiteAdmin.UploadTicketAttachment)
	group.DELETE("/tickets/attachments/:attachmentId", h.SubsiteAdmin.DeletePendingTicketAttachment)
	group.GET("/tickets/:id", h.SubsiteAdmin.GetTicket)
	group.GET("/tickets/:id/attachments/:attachmentId", h.SubsiteAdmin.GetTicketAttachment)
	group.POST("/tickets/:id/reply", h.SubsiteAdmin.ReplyTicket)
	group.PUT("/tickets/:id/status", h.SubsiteAdmin.UpdateTicketStatus)

	// Immutable Audit Logs
	group.GET("/audit-logs", h.SubsiteAdmin.ListAuditLogs)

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

	// Self-Operated Upstream Accounts & Groups (R2)
	selfAccounts := group.Group("/self-operated/accounts")
	selfAccounts.GET("", h.SubsiteAdmin.ListSelfOperatedAccounts)
	selfAccounts.GET("/:id", h.SubsiteAdmin.GetSelfOperatedAccount)
	selfAccounts.POST("", stepUp, h.SubsiteAdmin.CreateSelfOperatedAccount)
	selfAccounts.PUT("/:id", stepUp, h.SubsiteAdmin.UpdateSelfOperatedAccount)
	selfAccounts.PATCH("/:id/status", stepUp, h.SubsiteAdmin.ToggleSelfOperatedAccountStatus)
	selfAccounts.PUT("/:id/status", stepUp, h.SubsiteAdmin.ToggleSelfOperatedAccountStatus)
	selfAccounts.DELETE("/:id", stepUp, h.SubsiteAdmin.DeleteSelfOperatedAccount)

	selfGroups := group.Group("/self-operated/groups")
	selfGroups.GET("", h.SubsiteAdmin.ListSelfOperatedGroups)
	selfGroups.GET("/:id", h.SubsiteAdmin.GetSelfOperatedGroup)
	selfGroups.POST("", stepUp, h.SubsiteAdmin.CreateSelfOperatedGroup)
	selfGroups.PUT("/:id", stepUp, h.SubsiteAdmin.UpdateSelfOperatedGroup)
	selfGroups.PATCH("/:id/status", stepUp, h.SubsiteAdmin.ToggleSelfOperatedGroupStatus)
	selfGroups.PUT("/:id/status", stepUp, h.SubsiteAdmin.ToggleSelfOperatedGroupStatus)
	selfGroups.PATCH("/:id/funding-mode", stepUp, h.SubsiteAdmin.SwitchSelfOperatedGroupFundingMode)
	selfGroups.PUT("/:id/funding-mode", stepUp, h.SubsiteAdmin.SwitchSelfOperatedGroupFundingMode)
	selfGroups.PUT("/:id/accounts", stepUp, h.SubsiteAdmin.BindSelfOperatedGroupAccounts)
	selfGroups.DELETE("/:id", stepUp, h.SubsiteAdmin.DeleteSelfOperatedGroup)
}
