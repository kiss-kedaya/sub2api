package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// RegisterPaymentRoutes registers all payment-related routes:
// user-facing endpoints, webhook endpoints, and admin endpoints.
func RegisterPaymentRoutes(
	v1 *gin.RouterGroup,
	paymentHandler *handler.PaymentHandler,
	webhookHandler *handler.PaymentWebhookHandler,
	adminPaymentHandler *admin.PaymentHandler,
	jwtAuth middleware.JWTAuthMiddleware,
	adminAuth middleware.AdminAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
	stepUpAuth middleware.StepUpAuthMiddleware,
	keyRotationGate middleware.KeyRotationGateMiddleware,
	settingService *service.SettingService,
	panelRateLimiter *middleware.PanelRateLimiter,
) {
	// --- User-facing payment endpoints (authenticated) ---
	authenticated := v1.Group("/payment")
	authenticated.Use(gin.HandlerFunc(jwtAuth))
	authenticated.Use(middleware.BackendModeUserGuard(settingService))
	// 面板全局按用户限流
	authenticated.Use(panelRateLimiter.Global())
	authenticated.Use(middleware.TablePagination(settingService))
	if auditLog != nil {
		authenticated.Use(gin.HandlerFunc(auditLog))
	}
	{
		authenticated.GET("/config", paymentHandler.GetPaymentConfig)
		authenticated.GET("/checkout-info", paymentHandler.GetCheckoutInfo)
		authenticated.GET("/plans", paymentHandler.GetPlans)
		authenticated.GET("/limits", paymentHandler.GetLimits)

		orders := authenticated.Group("/orders")
		// 密钥轮换门禁：仅拦截下单、核验、取消、退款申请等写操作；
		// 只读历史订单查询保持可用，避免用户账单页显示空白。
		{
			orders.POST("", withKeyRotationGate(keyRotationGate, paymentHandler.CreateOrder)...)
			orders.POST("/verify", withKeyRotationGate(keyRotationGate, paymentHandler.VerifyOrder)...)
			orders.GET("/my", paymentHandler.GetMyOrders)
			orders.GET("/:id", paymentHandler.GetOrder)
			orders.POST("/:id/cancel", withKeyRotationGate(keyRotationGate, paymentHandler.CancelOrder)...)
			orders.POST("/:id/refund-request", withKeyRotationGate(keyRotationGate, paymentHandler.RequestRefund)...)
			orders.GET("/refund-eligible-providers", paymentHandler.GetRefundEligibleProviders)
		}

		invoices := authenticated.Group("/invoices")
		// 密钥轮换门禁：拦截会触发扣费或上游写操作的开票预估/提交/同步；
		// 只读发票列表、详情、配置与已开发票下载保持可用。
		{
			invoices.GET("/options", paymentHandler.GetInvoiceOptions)
			invoices.POST("/preview", withKeyRotationGate(keyRotationGate, paymentHandler.PreviewInvoice)...)
			invoices.POST("", withKeyRotationGate(keyRotationGate, paymentHandler.SubmitInvoice)...)
			invoices.GET("", paymentHandler.ListMyInvoices)
			invoices.GET("/:id", paymentHandler.GetMyInvoice)
			invoices.POST("/:id/sync", withKeyRotationGate(keyRotationGate, panelRateLimiter.Heavy(), paymentHandler.SyncMyInvoice)...)
			invoices.GET("/:id/download", panelRateLimiter.Heavy(), paymentHandler.DownloadMyInvoice)
		}
	}

	// --- Public payment endpoints (no auth) ---
	// Signed resume-token recovery is the preferred public lookup path.
	// The legacy anonymous out_trade_no verify endpoint remains available as a
	// persisted-state compatibility path for staggered upgrades.
	public := v1.Group("/payment/public")
	public.Use(panelRateLimiter.PublicIP())
	{
		public.POST("/orders/verify", paymentHandler.VerifyOrderPublic)
		public.POST("/orders/resolve", paymentHandler.ResolveOrderPublicByResumeToken)
	}

	// --- Webhook endpoints (no auth) ---
	webhook := v1.Group("/payment/webhook")
	webhook.Use(panelRateLimiter.PublicIP())
	{
		// EasyPay sends GET callbacks with query params
		webhook.GET("/easypay", webhookHandler.EasyPayNotify)
		webhook.POST("/easypay", webhookHandler.EasyPayNotify)
		webhook.POST("/alipay", webhookHandler.AlipayNotify)
		webhook.POST("/wxpay", webhookHandler.WxpayNotify)
		webhook.POST("/stripe", webhookHandler.StripeWebhook)
		webhook.POST("/airwallex", webhookHandler.AirwallexWebhook)
		webhook.POST("/epusdt", webhookHandler.EPUSDTWebhook)
		webhook.POST("/invoice", webhookHandler.InvoiceWebhook)
		// Compatibility alias for existing EPUSDT deployments.
		v1.POST("/payments/callback", panelRateLimiter.PublicIP(), webhookHandler.EPUSDTWebhook)
	}

	// --- Admin payment endpoints (admin auth, main-site only) ---
	adminGroup := v1.Group("/admin/payment")
	adminGroup.Use(middleware.NewMainSiteOnlyMiddleware())
	adminGroup.Use(gin.HandlerFunc(adminAuth))
	adminGroup.Use(middleware.TablePagination(settingService))
	adminGroup.Use(panelRateLimiter.Global())
	adminGroup.Use(gin.HandlerFunc(auditLog))
	adminGroup.Use(middleware.AdminComplianceGuard(settingService))
	// 支付管理面同样走集中注册表：/admin/payment 属于敏感资源，任何方法
	// （含只读列表）都要求真人 step-up；机器凭据在 adminAuth 已默认拒绝。
	adminGroup.Use(adminStepUpRouteGuard(stepUpAuth))
	{
		// Dashboard
		adminGroup.GET("/dashboard", adminPaymentHandler.GetDashboard)

		// Config
		adminGroup.GET("/config", adminPaymentHandler.GetConfig)
		// 支付配置包含渠道密钥与回调地址：要求 step-up 二次验证（机器凭据返回 403）。
		adminGroup.PUT("/config", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.UpdateConfig)

		// Orders
		adminOrders := adminGroup.Group("/orders")
		{
			adminOrders.GET("", adminPaymentHandler.ListOrders)
			adminOrders.GET("/:id", adminPaymentHandler.GetOrderDetail)
			adminOrders.POST("/:id/cancel", adminPaymentHandler.CancelOrder)
			adminOrders.POST("/:id/retry", adminPaymentHandler.RetryFulfillment)
			// 退款与退款确认会改变资金状态：要求 step-up 二次验证（机器凭据返回 403）。
			adminOrders.POST("/:id/refund", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.ProcessRefund)
			adminOrders.POST("/:id/refund/query", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.QueryAndFinalizeRefund)
			adminOrders.POST("/:id/refund/reject", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.RejectRefund)
		}

		// Subscription Plans
		plans := adminGroup.Group("/plans")
		{
			plans.GET("", adminPaymentHandler.ListPlans)
			plans.POST("", adminPaymentHandler.CreatePlan)
			plans.PUT("/:id", adminPaymentHandler.UpdatePlan)
			plans.DELETE("/:id", adminPaymentHandler.DeletePlan)
		}

		// Provider Instances
		providers := adminGroup.Group("/providers")
		{
			providers.GET("", adminPaymentHandler.ListProviders)
			// 支付渠道实例包含密钥与生效范围：写操作要求 step-up 二次验证（机器凭据返回 403）。
			providers.POST("", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.CreateProvider)
			providers.PUT("/:id", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.UpdateProvider)
			providers.DELETE("/:id", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.DeleteProvider)
		}

		// Invoices (admin review, upstream submit/cancel/sync, webhook management)
		adminInvoices := adminGroup.Group("/invoices")
		{
			adminInvoices.GET("", adminPaymentHandler.ListInvoices)
			adminInvoices.GET("/upstream/status", adminPaymentHandler.GetInvoiceUpstreamStatus)
			adminInvoices.POST("/upstream/webhook/sync", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.SyncInvoiceWebhook)
			adminInvoices.POST("/upstream/webhook/test", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.TestInvoiceWebhook)
			adminInvoices.GET("/:id", adminPaymentHandler.GetInvoiceDetail)
			adminInvoices.GET("/:id/download", adminPaymentHandler.DownloadInvoice)
			adminInvoices.POST("/:id/approve", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.ApproveInvoice)
			adminInvoices.POST("/:id/reject", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.RejectInvoice)
			adminInvoices.POST("/:id/sync", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.SyncInvoice)
			adminInvoices.POST("/:id/cancel", gin.HandlerFunc(stepUpAuth), adminPaymentHandler.CancelInvoice)
		}
	}
}
