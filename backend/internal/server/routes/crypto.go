// Package routes: crypto deposit channel endpoints.
//
// Everything here is additive and gated by the channel config
// (crypto.config.enabled); disabled deployments expose nothing new.
package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// RegisterCryptoRoutes registers the user-facing crypto deposit endpoints.
func RegisterCryptoRoutes(
	v1 *gin.RouterGroup,
	cryptoHandler *handler.CryptoHandler,
	depositHandler *handler.CryptoDepositHandler,
	jwtAuth middleware.JWTAuthMiddleware,
	keyRotationGate middleware.KeyRotationGateMiddleware,
	settingService *service.SettingService,
	panelRateLimiter *middleware.PanelRateLimiter,
) {
	if cryptoHandler == nil {
		return
	}
	authenticated := v1.Group("/crypto")
	authenticated.Use(gin.HandlerFunc(jwtAuth))
	authenticated.Use(cryptoHandler.CryptoUserAccess)
	authenticated.Use(middleware.BackendModeUserGuard(settingService))
	authenticated.Use(panelRateLimiter.Global())
	// 密钥轮换门禁：仅拦截链上充值地址分配、充值说明与网络状态等发起入口；
	// 历史充值记录（deposit-history）保持只读可查，避免用户账单页空白。
	{
		authenticated.GET("/deposit-addresses", withKeyRotationGate(keyRotationGate, cryptoHandler.GetDepositAddresses)...)
		if depositHandler != nil {
			authenticated.GET("/deposit-info", withKeyRotationGate(keyRotationGate, depositHandler.GetDepositInfo)...)
			authenticated.GET("/credit-rate", depositHandler.GetCreditRate)
			authenticated.GET("/deposit-network-status", withKeyRotationGate(keyRotationGate, depositHandler.GetDepositNetworkStatus)...)
			authenticated.GET("/deposit-history", depositHandler.GetDepositHistory)
			authenticated.POST("/deposits/verify-tx", withKeyRotationGate(keyRotationGate, panelRateLimiter.Heavy(), depositHandler.VerifyDepositTx)...)
			authenticated.POST("/shared-orders", withKeyRotationGate(keyRotationGate, depositHandler.CreateSharedOrder)...)
			authenticated.GET("/shared-orders/active", depositHandler.GetActiveSharedOrders)
			authenticated.GET("/shared-orders", depositHandler.ListUserSharedOrders)
			authenticated.GET("/shared-orders/:id", depositHandler.GetUserSharedOrder)
			authenticated.POST("/shared-orders/:id/cancel", depositHandler.CancelUserSharedOrder)
		}
	}
}

// RegisterCryptoAdminRoutes registers the admin crypto management endpoints,
// including channel configuration (chains, RPC endpoints, thresholds).
func RegisterCryptoAdminRoutes(admin *gin.RouterGroup, cryptoHandler *handler.CryptoHandler) {
	if cryptoHandler == nil {
		return
	}
	crypto := admin.Group("/crypto")
	crypto.Use(cryptoHandler.CryptoAdminSecurity)
	{
		crypto.GET("/security/status", cryptoHandler.AdminCryptoSecurityStatus)
		crypto.POST("/security/verify", cryptoHandler.AdminCryptoSecurityVerify)
		crypto.POST("/security/operation-intent", cryptoHandler.AdminWalletOperationIntent)
		crypto.POST("/security/setup", cryptoHandler.AdminCryptoSecuritySetup)
		crypto.POST("/security/enable", cryptoHandler.AdminCryptoSecurityEnable)
		crypto.GET("/config", cryptoHandler.AdminGetConfig)
		crypto.GET("/config/private", cryptoHandler.AdminGetPrivateConfig)
		crypto.PUT("/config", cryptoHandler.AdminUpdateConfig)
		crypto.GET("/rate", cryptoHandler.AdminGetCreditRate)
		crypto.GET("/addresses", cryptoHandler.AdminListAddresses)
		crypto.GET("/address-owners", cryptoHandler.AdminAddressOwners)
		crypto.POST("/addresses/:id/status", cryptoHandler.AdminSetAddressStatus)
		crypto.POST("/addresses/:id/rotate", cryptoHandler.AdminRotateAddress)
		crypto.POST("/addresses/:id/export-private-key", cryptoHandler.AdminExportAddressPrivateKey)
		crypto.GET("/sweep/plan", cryptoHandler.AdminSweepPlan)
		crypto.GET("/sweep/readiness", cryptoHandler.AdminSweepReadiness)
		crypto.POST("/sweep/run", cryptoHandler.AdminRunSweep)
		crypto.GET("/sweep/runs", cryptoHandler.AdminSweepRuns)
		crypto.GET("/sweep/runs/:id", cryptoHandler.AdminSweepRunStatus)
		crypto.GET("/sweep/records", cryptoHandler.AdminSweepRecords)
		crypto.GET("/sweep/blocked", cryptoHandler.AdminListBlockedSweeps)
		crypto.POST("/sweep/records/:id/reconcile", cryptoHandler.AdminReconcileSweep)
		crypto.GET("/deposits", cryptoHandler.AdminListDeposits)
		crypto.POST("/deposits/confirm", cryptoHandler.AdminConfirmDeposits)
		crypto.GET("/shared-orders", cryptoHandler.AdminListSharedOrders)
		crypto.POST("/shared-orders/:id/confirm", cryptoHandler.AdminConfirmSharedOrder)
		crypto.POST("/shared-orders/:id/cancel", cryptoHandler.AdminCancelSharedOrder)
		crypto.POST("/scan/run", cryptoHandler.AdminRunScan)
		crypto.GET("/scan/runs", cryptoHandler.AdminScanRuns)
		crypto.GET("/scan/runs/:id", cryptoHandler.AdminScanRunStatus)
		crypto.POST("/scan/runs/:id/cancel", cryptoHandler.AdminCancelScanRun)
		crypto.GET("/wallet/status", cryptoHandler.AdminWalletStatus)
		crypto.GET("/wallet/security", cryptoHandler.AdminWalletSecurity)
		crypto.GET("/forwarder/status", cryptoHandler.AdminForwarderStatus)
		crypto.POST("/wallet/security/recover", cryptoHandler.AdminRecoverWalletSecurity)
		crypto.POST("/wallet/initialize", cryptoHandler.AdminInitializeWallet)
		crypto.POST("/wallet/export-mnemonics", cryptoHandler.AdminExportMnemonics)
		crypto.POST("/wallet/hot-mnemonic", cryptoHandler.AdminImportHotMnemonic)
		crypto.GET("/pool", cryptoHandler.AdminPoolStatus)
		crypto.POST("/pool/top-up", cryptoHandler.AdminTopUpPool)
		crypto.GET("/chains/status", cryptoHandler.AdminChainStatus)
		crypto.GET("/hot-wallet", cryptoHandler.AdminHotWalletStatus)
		crypto.GET("/hot-wallet/address", cryptoHandler.AdminHotWalletAddress)
		crypto.GET("/deposits.csv", cryptoHandler.AdminExportDeposits)
		// Signer shard (SLIP-39/Shamir 2-of-3) endpoints. Share B/C never
		// reaches the server: setup/verify only ever receive share A plus the
		// browser-held data key commitment.
		crypto.GET("/signer/status", cryptoHandler.AdminSignerStatus)
		crypto.GET("/signer/risk-notice", cryptoHandler.AdminSignerRiskNotice)
		crypto.POST("/signer/setup", cryptoHandler.AdminSignerSetup)
		crypto.POST("/signer/resplit", cryptoHandler.AdminSignerResplit)
		crypto.POST("/signer/verify-share", cryptoHandler.AdminSignerVerifyShare)
		// Unlocking keeps the data key resident only for the bounded 15-minute
		// lease; it still requires a recovery share plus a freshly typed code.
		crypto.POST("/signer/unlock", cryptoHandler.AdminSignerUnlock)
		crypto.POST("/signer/auto-sweep", cryptoHandler.AdminSignerAutoSweep)
		// Moving a pinned sweep destination is deliberately not part of the
		// generic config save: it needs a fresh code, the risk phrase and an
		// explicit acknowledgement, and it is the only audited destination path.
		crypto.POST("/signer/sweep-destination", cryptoHandler.AdminUpdateSweepDestination)
		crypto.POST("/rpc/test", cryptoHandler.AdminTestRPC)
		crypto.GET("/rpc/candidates", cryptoHandler.AdminChainlistCandidates)
		crypto.POST("/rpc/auto-pick", cryptoHandler.AdminAutoPickRPC)
	}
}
