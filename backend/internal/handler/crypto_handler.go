// Package handler: crypto deposit channel HTTP surface.
//
// User endpoints expose the caller's deposit addresses and deposit history.
// Admin endpoints manage the channel config (including RPC endpoints),
// address status and sweep records.
package handler

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/cryptopayhost"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// CryptoHandler serves the built-in crypto deposit channel.
type CryptoHandler struct {
	addresses          *cryptopay.AddressService
	store              cryptopay.SettingStore
	service            *cryptopay.Service
	security           cryptoAdminSecurityVerifier
	securityConfig     *config.Config
	mnemonicExporter   cryptoMnemonicExporter
	privateKeyExporter cryptoAddressPrivateKeyExporter
	operationNotifier  cryptoWalletOperationNotifier
	depositConfirmer   cryptoDepositConfirmer
	// signer, sweepGate and poolTopUpper are optional test seams for handler
	// contract tests. In production they are backed by cryptopay.Service.
	signer          cryptoSignerService
	sweepGate       cryptoSweepGateReader
	forwarderStatus cryptoForwarderStatusReader
	poolTopUpper    cryptoPoolTopUpper
	// reloader is an optional test seam; production applies config through service.
	reloader                    cryptoConfigReloader
	staleCursorResetter         cryptoStaleCursorResetter
	sharedOrders                cryptoAdminSharedOrderService
	sharedAddressChecker        cryptoSharedAddressCollisionChecker
	sharedActiveOrderRPCChecker cryptoSharedActiveOrderRPCChecker
	sharedConfigSaver           cryptoSharedConfigAtomicSaver
}

func NewCryptoHandler(addressService *cryptopay.AddressService, settings *service.SettingService, cryptoSvc *cryptopay.Service, totpService *service.TotpService, cfg *config.Config) *CryptoHandler {
	var mnemonicExporter cryptoMnemonicExporter
	var privateKeyExporter cryptoAddressPrivateKeyExporter
	var depositConfirmer cryptoDepositConfirmer
	if cryptoSvc != nil {
		mnemonicExporter = cryptoSvc
		privateKeyExporter = cryptoSvc
		depositConfirmer = cryptoSvc
	}
	var sweepGate cryptoSweepGateReader
	if gate, ok := any(cryptoSvc).(cryptoSweepGateReader); ok {
		sweepGate = gate
	}
	return &CryptoHandler{
		addresses:          addressService,
		sweepGate:          sweepGate,
		store:              cryptopayhost.NewSettingStore(settings),
		service:            cryptoSvc,
		security:           service.NewCryptoSecurityService(totpService, cfg),
		securityConfig:     cfg,
		operationNotifier:  cryptoSvc,
		mnemonicExporter:   mnemonicExporter,
		privateKeyExporter: privateKeyExporter,
		depositConfirmer:   depositConfirmer,
	}
}

// GetDepositAddresses returns (or lazily assigns) the caller's addresses.
// GET /api/v1/crypto/deposit-addresses
func (h *CryptoHandler) GetDepositAddresses(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	cfg, err := cryptopay.LoadConfig(c.Request.Context(), h.store)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if !cfg.Enabled {
		response.ErrorFrom(c, errCryptoDisabled)
		return
	}
	activeChains := make([]string, 0, len(cfg.Chains))
	for _, chain := range cfg.Chains {
		if chain == cryptopay.ChainSolana && strings.TrimSpace(cfg.RPC[cryptopay.ChainSolana]) == "" {
			continue
		}
		activeChains = append(activeChains, chain)
	}
	families := make([]string, 0, 2)
	for _, chain := range activeChains {
		if chain == cryptopay.ChainSolana {
			families = append(families, cryptopay.FamilySolana)
			continue
		}
		if cryptopay.IsEVMChain(chain) {
			families = append(families, cryptopay.FamilyEVM)
		}
	}
	assigned, err := h.addresses.GetOrAssign(c.Request.Context(), subject.UserID, families...)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if h.service != nil {
		if solAddr := strings.TrimSpace(assigned[cryptopay.FamilySolana]); solAddr != "" {
			h.service.MarkSolanaAddressHot(solAddr)
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": buildDepositAddressResponse(activeChains, assigned)})
}

func buildDepositAddressResponse(chains []string, assigned map[string]string) gin.H {
	out := make([]gin.H, 0, len(chains))
	solanaEnabled := false
	for _, chain := range chains {
		family := cryptopay.FamilyEVM
		if chain == cryptopay.ChainSolana {
			family = cryptopay.FamilySolana
			solanaEnabled = true
		}
		out = append(out, gin.H{
			"chain":   chain,
			"address": assigned[family],
		})
	}
	data := gin.H{
		"evm":    assigned[cryptopay.FamilyEVM],
		"chains": out,
	}
	if solanaEnabled {
		data["solana"] = assigned[cryptopay.FamilySolana]
	}
	return data
}

// AdminGetConfig returns non-secret channel settings. RPC credentials are
// available only from /config/private after fresh backend verification.
// GET /api/v1/admin/crypto/config
func (h *CryptoHandler) AdminGetConfig(c *gin.Context) {
	cfg, err := cryptopay.LoadConfig(c.Request.Context(), h.store)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	configured := make([]string, 0, len(cfg.RPC))
	for chain, endpoints := range cfg.RPC {
		if cryptopay.KnownChain(chain) && strings.TrimSpace(endpoints) != "" {
			configured = append(configured, chain)
		}
	}
	sort.Strings(configured)
	cfg.RPC = map[string]string{}
	// RPCLimits is keyed by the full endpoint URL, which may embed provider
	// credentials. Only the fresh-2FA private view may return it.
	cfg.RPCLimits = nil
	// The market feed may be a private mirror carrying credentials in its URL.
	// Like RPC endpoints, the public settings view hides it; the fresh-2FA
	// private view returns it. A blank value on save keeps the stored one
	// because the console saves a diff, not the whole object.
	cfg.NativePriceURL = ""
	cfg.OKXC2CPriceURL = ""
	cfg.BinanceC2CPriceURL = ""
	// The explorer key authenticates paid account-API quota: like RPC
	// credentials it is returned only from the fresh-2FA private view. The
	// endpoints themselves may embed a provider key in the path, so they are
	// withheld from the public view too.
	cfg.ExplorerAPIKey = ""
	cfg.ExplorerAPIURL = nil
	// The notification webhook URL embeds the receiver's bearer key (for Bark
	// it is the device key in the path). The public settings view returns it
	// blank and keeps only the non-secret channel switches; the fresh-2FA
	// private view returns the real value. The console saves a diff, so a blank
	// webhook_url in a save payload clears the channel only when explicitly
	// intended.
	if cfg.Notify != nil && cfg.Notify.WebhookURL != "" {
		masked := *cfg.Notify
		masked.WebhookURL = ""
		cfg.Notify = &masked
	}
	cryptoNoStore(c)
	c.JSON(http.StatusOK, gin.H{"data": struct {
		cryptopay.CryptoConfig
		RPCConfigured []string `json:"rpc_configured"`
	}{CryptoConfig: cfg, RPCConfigured: configured}})
}

// AdminGetPrivateConfig is guarded by CryptoAdminSecurity's fresh-code check.
// GET /api/v1/admin/crypto/config/private
func (h *CryptoHandler) AdminGetPrivateConfig(c *gin.Context) {
	cryptoNoStore(c)
	cfg, err := cryptopay.LoadConfig(c.Request.Context(), h.store)
	if response.ErrorFrom(c, err) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": cfg})
}

// AdminGetCreditRate returns the effective USDT/balance conversion rate and,
// in C2C mode ("okx_c2c"), the sampled Binance + OKX sell-USDT top-5 trimmed
// order prices, per-exchange breakdown, and 10-minute cache metadata. Supports
// ?mode=custom|okx_c2c and ?refresh=1 without mutating config.
// GET /api/v1/admin/crypto/rate
func (h *CryptoHandler) AdminGetCreditRate(c *gin.Context) {
	cryptoNoStore(c)
	mode := strings.ToLower(strings.TrimSpace(c.Query("mode")))
	if mode != "" && mode != cryptopay.CreditRateModeCustom && mode != cryptopay.CreditRateModeOKXC2C {
		response.BadRequest(c, "Invalid credit_rate_mode")
		return
	}
	refresh := strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "1") ||
		strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true")
	if h.service != nil {
		preview := h.service.CreditRatePreview(c.Request.Context(), mode, refresh)
		c.JSON(http.StatusOK, gin.H{"data": preview})
		return
	}
	cfg, err := cryptopay.LoadConfig(c.Request.Context(), h.store)
	if response.ErrorFrom(c, err) {
		return
	}
	effectiveMode := cfg.EffectiveCreditRateMode()
	if mode != "" {
		effectiveMode = mode
	}
	preview := cryptopay.CreditRatePreview{
		Mode:            effectiveMode,
		ConfiguredMode:  cfg.EffectiveCreditRateMode(),
		CustomRate:      cfg.CreditMultiplier,
		BonusPercent:    cfg.EffectiveCreditBonusPercent(),
		CacheTTLSeconds: cryptopay.OKXC2CRateCacheTTLSeconds,
	}
	if effectiveMode == cryptopay.CreditRateModeCustom {
		baseRate := cfg.CreditMultiplier
		effectiveRate := cryptopay.ApplyCreditBonusFloat(baseRate, preview.BonusPercent)
		preview.BaseRate = &baseRate
		preview.EffectiveRate = &effectiveRate
		preview.Source = cryptopay.CreditRateModeCustom
	} else {
		preview.Error = "crypto rate service unavailable"
	}
	c.JSON(http.StatusOK, gin.H{"data": preview})
}

// AdminUpdateConfig validates and persists the channel config (admin).
// PUT /api/v1/admin/crypto/config
func (h *CryptoHandler) AdminUpdateConfig(c *gin.Context) {
	// Merge over the stored config: a payload that omits keys (an older
	// console, a scripted PUT) must not silently wipe them to zero values.
	existing, expected, err := cryptopay.LoadConfigForUpdate(c.Request.Context(), h.store)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var patch cryptopay.CryptoConfigPatch
	if !decodeCryptoRequest(c, &patch, 256<<10, "Invalid config payload") {
		return
	}
	merged := patch.Apply(existing)
	if merged.HotIndex != 0 {
		response.BadRequest(c, "Gas 钱包固定使用索引 0，不能通过配置改动钱包地址")
		return
	}
	// Reject explicit mutations of env-pinned CREATE2 parameters BEFORE
	// NormalizeConfig overlays the process env vars back onto merged.
	if patch.EVMForwarder != nil {
		if err := cryptopay.ValidateForwarderEnvPinMutation(existing.EVMForwarder, patch.EVMForwarder, merged.Chains); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	merged, err = cryptopay.NormalizeConfig(merged)
	if err != nil {
		response.BadRequest(c, cryptopay.SanitizeConfigError(err))
		return
	}
	// The sweep destination is pinned once the signer shards exist. A host
	// compromise that rewrites settings.crypto.config must not be able to move
	// it (or alter Mode 3 EVMForwarder parameters) through this ordinary save
	// path: it has to pass the dedicated endpoint, which demands a fresh
	// authenticator code and the risk phrase. This check runs before the step-up
	// gate so the rejection is a clearly coded 409 rather than a generic prompt.
	if err := cryptopay.EnforceSweepDestinationLockForUpdate(existing, merged); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// A locked wallet must be recovered before the channel is switched back on.
	// Accepting the save and letting the security monitor flip it back seconds
	// later is exactly the silent revert this guard exists to prevent; signing
	// and address issuance stay locked even if an operator writes the row by
	// hand, so advertising the channel would show a page that cannot deliver.
	if cryptoEnableNeedsUnlockedWallet(existing, merged) {
		if locked, reason, lockedAt := h.walletSecurityLock(c); locked {
			response.ErrorWithDetails(c, http.StatusConflict,
				"充值钱包仍处于安全锁定状态，请先在安全面板完成 2FA 恢复后再开启充值通道",
				"CRYPTO_WALLET_SECURITY_LOCKED",
				map[string]string{"reason": reason, "locked_at": lockedAt, "recover_path": "/api/v1/admin/crypto/wallet/security/recover"})
			return
		}
	}
	// The handler checks the actual persisted change, after applying defaults.
	// Client-side field lists and already-established step-up grants do not
	// authorize RPC, destination, enablement, or other sensitive changes.
	if cryptoConfigRequiresRisk(existing, merged) && !h.requireCryptoRisk(c) {
		return
	}
	if merged.SharedAddress != nil {
		if err := h.checkSharedAddressCollisions(c.Request.Context(), merged.SharedAddress); err != nil {
			if errors.Is(err, cryptopay.ErrSharedAddressCollision) {
				response.ErrorWithDetails(c, http.StatusBadRequest,
					"共享收款地址不能与 HD 地址池、用户专属地址或 Gas 钱包地址冲突",
					"CRYPTO_SHARED_ADDRESS_COLLISION", nil)
				return
			}
			response.ErrorFrom(c, err)
			return
		}
	}
	if existing.SharedAddress != nil || merged.SharedAddress != nil || cryptoRPCEndpointsRemoved(existing.RPC, merged.RPC) {
		if err := h.checkSharedActiveOrderRPCs(c.Request.Context(), merged); err != nil {
			if errors.Is(err, cryptopay.ErrSharedActiveOrdersNeedRPC) {
				response.ErrorWithDetails(c, http.StatusBadRequest,
					"存在进行中的共享地址订单，请保留对应链的 RPC 节点直至订单结束",
					"CRYPTO_SHARED_ACTIVE_ORDERS_NEED_RPC", nil)
				return
			}
			response.ErrorFrom(c, err)
			return
		}
	}
	if (!strings.EqualFold(strings.TrimSpace(existing.HotWalletEVM), strings.TrimSpace(merged.HotWalletEVM)) ||
		strings.TrimSpace(existing.HotWalletSolana) != strings.TrimSpace(merged.HotWalletSolana)) &&
		!h.notifyWalletAction(c, "destination_change", "verified") {
		return
	}
	if sharedAddressConfigChanged(existing.SharedAddress, merged.SharedAddress) &&
		!h.notifyWalletAction(c, "shared_address_change", "verified") {
		return
	}
	forwarderChanged := evmForwarderConfigChanged(existing.EVMForwarder, merged.EVMForwarder)
	if forwarderChanged &&
		!h.notifyWalletAction(c, "forwarder_config_change", "verified") {
		return
	}
	if err := h.saveCryptoConfigWithSharedAdmission(c.Request.Context(), existing, merged, expected); err != nil {
		if errors.Is(err, cryptopay.ErrSharedActiveOrdersNeedRPC) {
			response.ErrorWithDetails(c, http.StatusBadRequest,
				"存在进行中的共享地址订单，请保留对应链的 RPC 节点直至订单结束",
				"CRYPTO_SHARED_ACTIVE_ORDERS_NEED_RPC", nil)
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	if forwarderChanged && h.service != nil {
		var enabled bool
		var retiredCount int
		if merged.EVMForwarder != nil {
			enabled = merged.EVMForwarder.Enabled
			retiredCount = len(merged.EVMForwarder.RetiredHubs)
		}
		h.service.NotifyEvent(c.Request.Context(), cryptopay.EventForwarderConfigChanged, map[string]any{
			"enabled":            enabled,
			"env_pinned":         cryptopay.ForwarderEnvPinned(),
			"retired_hubs_count": retiredCount,
		})
	}
	if newlyEnabled := cryptopay.NewlyEnabledScanChains(existing, merged); len(newlyEnabled) > 0 {
		if err := h.resetStaleReenabledCursors(c.Request.Context(), newlyEnabled); err != nil {
			slog.Warn("[cryptopay] failed to reset stale cursors on chain re-enable; scanner will fast-forward on next pass",
				"chains", newlyEnabled, "error", err)
		}
	}
	// The save is durable now; applied only says whether the running service
	// already uses it. A sweep or scan in progress delays the apply, and the
	// admin must not be held behind it (see reloadCryptoConfig).
	applied := h.reloadCryptoConfig(c)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"saved": true, "applied": applied}})
}

// cryptoConfigApplyWait is how long a config save waits for the running service
// to pick the new config up. Well under the browser's request timeout. A var so
// tests can shorten it.
var cryptoConfigApplyWait = 3 * time.Second

// cryptoConfigReloader applies the stored crypto config to the running service.
type cryptoConfigReloader interface {
	ReloadWithin(ctx context.Context, wait time.Duration) bool
}

// cryptoStaleCursorResetter clears stale scan cursors for long-disabled chains
// right after they are re-enabled so neither the status UI nor the scanner
// tries to backfill days/weeks of historical blocks.
type cryptoStaleCursorResetter interface {
	ResetStaleReenabledCursors(ctx context.Context, chains []string) error
}

func (h *CryptoHandler) resetStaleReenabledCursors(ctx context.Context, chains []string) error {
	if h.staleCursorResetter != nil {
		return h.staleCursorResetter.ResetStaleReenabledCursors(ctx, chains)
	}
	if h.service != nil {
		return h.service.ResetStaleReenabledCursors(ctx, chains)
	}
	return nil
}

func (h *CryptoHandler) configReloader() cryptoConfigReloader {
	if h.reloader != nil {
		return h.reloader
	}
	if h.service != nil {
		return h.service
	}
	return nil
}

// reloadCryptoConfig applies the config that was just saved: rebuild pools and
// restart the scan worker. The apply needs the service's sweep lock, which a
// manual sweep holds for up to 30 minutes, so the request only waits a few
// seconds. It then reports applied=false and the apply finishes in the
// background (even if the admin has already disconnected), instead of hanging
// until the browser gives up with a network error.
func (h *CryptoHandler) reloadCryptoConfig(c *gin.Context) (applied bool) {
	reloader := h.configReloader()
	if reloader == nil {
		return true // no running service: nothing to apply
	}
	return reloader.ReloadWithin(c.Request.Context(), cryptoConfigApplyWait)
}

func evmForwarderConfigChanged(before, after *cryptopay.EVMForwarderConfig) bool {
	if !cryptopay.EVMForwarderProtectedFieldsEqual(before, after) {
		return true
	}
	normTokens := func(fc *cryptopay.EVMForwarderConfig) map[string][]string {
		if fc == nil || len(fc.AllowedTokens) == 0 {
			return nil
		}
		out := make(map[string][]string, len(fc.AllowedTokens))
		for rawChain, list := range fc.AllowedTokens {
			chain := strings.ToLower(strings.TrimSpace(rawChain))
			if chain == "" {
				continue
			}
			clean := make([]string, 0, len(list))
			for _, tok := range list {
				if t := strings.ToLower(strings.TrimSpace(tok)); t != "" {
					clean = append(clean, t)
				}
			}
			sort.Strings(clean)
			if len(clean) > 0 {
				out[chain] = clean
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return !reflect.DeepEqual(normTokens(before), normTokens(after))
}

func cryptoConfigRequiresRisk(before, after cryptopay.CryptoConfig) bool {
	// This explicit exemption keeps every future configuration field protected
	// by default. Only these operational thresholds need no fresh code.
	after.SweepGlobalThreshold = before.SweepGlobalThreshold
	after.SweepMinPerAddress = before.SweepMinPerAddress
	after.ScanRange = before.ScanRange
	after.ScanConcurrency = before.ScanConcurrency
	after.CreditMinAmount = before.CreditMinAmount
	after.CreditMaxAmount = before.CreditMaxAmount
	before.HotWalletEVM = strings.ToLower(strings.TrimSpace(before.HotWalletEVM))
	after.HotWalletEVM = strings.ToLower(strings.TrimSpace(after.HotWalletEVM))
	before.HotWalletSolana = strings.TrimSpace(before.HotWalletSolana)
	after.HotWalletSolana = strings.TrimSpace(after.HotWalletSolana)
	return !reflect.DeepEqual(before, after)
}

// cryptoEnableNeedsUnlockedWallet reports whether this save turns a disabled
// channel on. Saving unrelated fields while a wallet lock is active stays
// allowed: only the enable transition has to wait for recovery.
func cryptoEnableNeedsUnlockedWallet(before, after cryptopay.CryptoConfig) bool {
	return !before.Enabled && after.Enabled
}

// walletSecurityLock reports the persistent wallet lock without revealing key
// material. A status read error fails open: a brand-new deployment has no
// wallet yet, and the durable security monitor still fails the channel closed
// whenever it can observe the lock.
func (h *CryptoHandler) walletSecurityLock(c *gin.Context) (locked bool, reason, lockedAt string) {
	if h.service == nil {
		return false, "", ""
	}
	status, err := h.service.WalletSecurity(c.Request.Context())
	if err != nil {
		return false, "", ""
	}
	return status.Locked, status.Reason, status.LockedAt
}

// AdminWalletStatus reports managed seed configuration and readiness.
// GET /api/v1/admin/crypto/wallet/status
func (h *CryptoHandler) AdminWalletStatus(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	st, err := h.service.WalletStatus(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": st})
}

// AdminInitializeWallet imports the initial independent seeds after fresh 2FA.
func (h *CryptoHandler) AdminInitializeWallet(c *gin.Context) {
	cryptoVaultHeaders(c)
	var body struct {
		DepositMnemonic string `json:"deposit_mnemonic"`
		HotMnemonic     string `json:"hot_mnemonic"`
	}
	if !decodeCryptoVaultRequest(c, &body) {
		return
	}
	defer func() { body.DepositMnemonic, body.HotMnemonic = "", "" }()
	if strings.TrimSpace(body.DepositMnemonic) == "" || strings.TrimSpace(body.HotMnemonic) == "" || len(body.DepositMnemonic) > 1024 || len(body.HotMnemonic) > 1024 {
		response.BadRequest(c, "Two valid independent wallet mnemonics are required (maximum 1024 bytes each)")
		return
	}
	if h.service == nil {
		response.Error(c, http.StatusServiceUnavailable, "Wallet unavailable")
		return
	}
	if err := h.service.InitializeWallet(cryptoAuditContext(c), body.DepositMnemonic, body.HotMnemonic); err != nil {
		response.BadRequest(c, "Wallet initialization refused; check seed validity and whether a wallet already exists")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"saved": true}})
}

type cryptoPoolTopUpper interface {
	TopUpAddressPool(context.Context, int) (*cryptopay.PoolStatus, error)
}

func (h *CryptoHandler) poolTopUpService() (cryptoPoolTopUpper, bool) {
	if h.poolTopUpper != nil {
		return h.poolTopUpper, true
	}
	svc, ok := any(h.service).(cryptoPoolTopUpper)
	return svc, ok && h.service != nil
}

// AdminPoolStatus reports remaining unassigned addresses per family.
// GET /api/v1/admin/crypto/pool
func (h *CryptoHandler) AdminPoolStatus(c *gin.Context) {
	if h.addresses == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	st, err := h.addresses.PoolStatus(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": st})
}

// AdminTopUpPool derives a batch of new deposit addresses (default/max 500)
// while the wallet vault is unlocked and returns the updated free pool counts.
// POST /api/v1/admin/crypto/pool/top-up
func (h *CryptoHandler) AdminTopUpPool(c *gin.Context) {
	cryptoVaultHeaders(c)
	svc, ok := h.poolTopUpService()
	if !ok {
		response.Error(c, http.StatusServiceUnavailable, "crypto channel unavailable")
		return
	}
	var req struct {
		Count int `json:"count"`
	}
	if !decodeCryptoRequest(c, &req, 4<<10, "invalid pool top-up request") {
		return
	}
	if req.Count == 0 {
		req.Count = cryptopay.SignerPoolTarget
	}
	if req.Count < 1 || req.Count > cryptopay.SignerPoolTarget {
		response.BadRequest(c, "count must be between 1 and 500")
		return
	}
	middleware2.SetAuditExtra(c, map[string]any{"requested_count": req.Count})
	st, err := svc.TopUpAddressPool(cryptoAuditContext(c), req.Count)
	if writeCryptoSignerError(c, err) {
		return
	}
	if response.ErrorFrom(c, err) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": st})
}

// AdminHotWalletStatus reports gas readiness per chain.
// GET /api/v1/admin/crypto/hot-wallet
func (h *CryptoHandler) AdminHotWalletStatus(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	st, err := h.service.HotWalletStatuses(c.Request.Context())
	if err != nil {
		response.BadRequest(c, "Gas wallet status unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": st})
}

// AdminHotWalletAddress returns the address the hot wallet actually derives
// to, so the operator can paste it into the sweep destination fields instead
// of guessing (a wrong destination sends swept funds into the void).
// GET /api/v1/admin/crypto/hot-wallet/address
func (h *CryptoHandler) AdminHotWalletAddress(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	st, err := h.service.HotAddresses(c.Request.Context())
	if err != nil {
		response.BadRequest(c, "Gas wallet address unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": st})
}

// csvCell neutralises spreadsheet formula injection: a wallet-controlled
// address starting with = + - @ would otherwise execute on open.
func csvCell(value string) string {
	return admin.SanitizeCSVCell(value)
}

// AdminExportDeposits prepares the ledger before sending the attachment. A
// failed database page must not produce a successful, truncated CSV download.
// GET /api/v1/admin/crypto/deposits.csv
func (h *CryptoHandler) AdminExportDeposits(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	file, err := os.CreateTemp("", "sub2api-crypto-export-*.csv")
	if err != nil {
		response.Error(c, http.StatusServiceUnavailable, "Deposit export unavailable")
		return
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	err = writeCryptoDepositCSV(c.Request.Context(), file, func(ctx context.Context, beforeID int64, limit int) ([]cryptopay.DepositRecord, error) {
		return h.service.ListDepositsExportPage(ctx, c.Query("chain"), c.Query("status"), beforeID, limit)
	})
	if err != nil {
		response.Error(c, http.StatusServiceUnavailable, "Deposit export failed; retry the download")
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		response.Error(c, http.StatusServiceUnavailable, "Deposit export unavailable")
		return
	}
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="crypto-deposits.csv"`)
	c.Header("X-Content-Type-Options", "nosniff")
	http.ServeContent(c.Writer, c.Request, "crypto-deposits.csv", time.Time{}, file)
}

func writeCryptoDepositCSV(ctx context.Context, output io.Writer, fetch func(context.Context, int64, int) ([]cryptopay.DepositRecord, error)) error {
	// Excel decides charset by BOM; without it Chinese and quotes mojibake.
	if _, err := output.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	w := csv.NewWriter(output)
	if err := w.Write([]string{"id", "chain", "tx_hash", "log_index", "from", "to", "token", "amount", "status", "created_at",
		"provisional", "provisional_amount", "credited_at", "revoked_at", "revoke_reason"}); err != nil {
		return err
	}
	const pageSize = 200
	var beforeID int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		records, err := fetch(ctx, beforeID, pageSize)
		if err != nil {
			return err
		}
		previousID := beforeID
		for _, r := range records {
			if r.ID <= 0 || (previousID > 0 && r.ID >= previousID) {
				return errors.New("deposit export cursor did not advance")
			}
			previousID = r.ID
			if err := w.Write([]string{
				csvCell(strconv.FormatInt(r.ID, 10)), csvCell(r.Chain), csvCell(r.TxHash),
				strconv.Itoa(r.LogIndex), csvCell(r.FromAddress), csvCell(r.ToAddress),
				csvCell(r.Token), csvCell(r.Amount), csvCell(r.Status), csvCell(r.CreatedAt),
				strconv.FormatBool(r.Provisional), csvCell(strconv.FormatFloat(r.ProvisionalAmount, 'f', -1, 64)),
				csvCell(r.CreditedAt), csvCell(r.RevokedAt), csvCell(r.RevokeReason),
			}); err != nil {
				return err
			}
		}
		if len(records) == 0 {
			break
		}
		beforeID = records[len(records)-1].ID
		if len(records) < pageSize {
			break
		}
	}
	w.Flush()
	return w.Error()
}

// AdminSweepPlan returns the current dry-run sweep plan.
// GET /api/v1/admin/crypto/sweep/plan
func (h *CryptoHandler) AdminSweepPlan(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	plan, err := h.service.BuildSweepPlan(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": plan})
}

// AdminRunSweep executes the sweep. ?dry_run=0 moves funds; the default is
// a dry run so a stray click can never move money.
// POST /api/v1/admin/crypto/sweep/run
// manualSweepDeadline bounds an operator-triggered sweep. It is deliberately
// generous: the run is bounded per chain anyway, and cutting it short leaves
// jobs half-done rather than failed-and-retryable.
const manualSweepDeadline = 30 * time.Minute

func (h *CryptoHandler) AdminRunSweep(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	var runRequest struct {
		Share string `json:"share"`
	}
	if c.Request.ContentLength > 0 {
		if !decodeCryptoRequest(c, &runRequest, 8<<10, "invalid sweep request") {
			return
		}
	}
	defer func() { runRequest.Share = "" }()
	dryRun := c.DefaultQuery("dry_run", "1") != "0"
	// A real sweep without a configured destination is operator error, not a
	// server fault: say what is missing instead of surfacing a 500.
	if !dryRun {
		if err := h.service.SweepReadiness(); err != nil {
			response.BadRequest(c, err.Error())
			return
		}
	}
	// ?chain=bsc (repeatable, comma-separated) restricts the run to those chains.
	// Absent means every configured chain, which is the historical behaviour.
	chains := parseChainScope(c.QueryArray("chain"))
	// A sweep outlives the HTTP request. Tying it to c.Request.Context() meant
	// that as soon as the browser gave up — 60 addresses take minutes, far
	// longer than a page waits — every in-flight job was cancelled with
	// context.Canceled and the whole queue failed without a single transaction
	// being sent. The run is already serialized by sweepMu and bounded by its
	// own per-chain budget, so detaching it from the request is safe; the admin
	// still gets the completed summary when it finishes within the deadline.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), manualSweepDeadline)
	defer cancel()
	// New clients explicitly opt into asynchronous execution. Preserve the
	// summary response for existing clients and already-open browser tabs.
	if c.Query("async") == "1" {
		state, startErr := h.service.StartSweepAsyncWithShare(dryRun, chains, runRequest.Share)
		if writeCryptoSignerError(c, startErr) {
			return
		}
		if startErr != nil {
			response.ErrorFrom(c, startErr)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"data": state})
		return
	}
	summary, err := h.service.RunSweepChainsWithShare(ctx, dryRun, chains, runRequest.Share)
	if writeCryptoSignerError(c, err) {
		return
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": summary})
}

// AdminSweepRecords lists sweep history.
// GET /api/v1/admin/crypto/sweep/records
func (h *CryptoHandler) AdminSweepRecords(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	serveSweepRecords(c, h.service)
}

// AdminReconcileSweep checks one stuck sweep job against the chain without
// releasing a reservation based only on a missing receipt.
// POST /api/v1/admin/crypto/sweep/records/:id/reconcile
// It never signs or broadcasts a transaction.
func (h *CryptoHandler) AdminReconcileSweep(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid sweep record id")
		return
	}
	result, err := h.service.ReconcileSweep(c.Request.Context(), id)
	if err != nil {
		if status, message, ok := reconcileRefusal(err); ok {
			response.Error(c, status, message)
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// reconcileRefusal maps the two expected "not now / not here" answers of a
// reconcile to a 409 with a fixed message, instead of a bare 500.
func reconcileRefusal(err error) (int, string, bool) {
	switch {
	case errors.Is(err, cryptopay.ErrScanBusy):
		return http.StatusConflict, "A sweep is running; reconcile after it finishes", true
	case errors.Is(err, cryptopay.ErrLegacySweepRecord):
		return http.StatusConflict, "This is an old record handled by hand and cannot be reconciled here", true
	}
	return 0, "", false
}

// AdminListBlockedSweeps lists jobs that hold a reserved transaction and are
// therefore stopping the chain from sweeping further addresses.
// GET /api/v1/admin/crypto/sweep/blocked
func (h *CryptoHandler) AdminListBlockedSweeps(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	list, err := h.service.ListBlockedSweeps(c.Request.Context(), limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if list == nil {
		list = []cryptopay.BlockedJob{}
	}
	c.JSON(http.StatusOK, gin.H{"data": list})
}

// AdminListDeposits lists observed deposits for reconciliation.
// GET /api/v1/admin/crypto/deposits
func (h *CryptoHandler) AdminListDeposits(c *gin.Context) {
	if h.service == nil {
		response.BadRequest(c, "crypto channel unavailable")
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}
	deposits, summary, err := h.service.ListDepositsPaged(c.Request.Context(),
		c.Query("chain"), c.Query("status"), pageSize, (page-1)*pageSize)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"items": deposits, "summary": summary}})
}

// AdminListAddresses lists assignments with optional family/status filters.
// GET /api/v1/admin/crypto/addresses
func (h *CryptoHandler) AdminListAddresses(c *gin.Context) {
	// user_id is optional now: without it the console shows every address
	// with aggregated credited/swept totals (the operator's main view).
	var userID int64
	if raw := c.Query("user_id"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			response.BadRequest(c, "invalid user_id")
			return
		}
		userID = parsed
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}
	family := c.Query("family")
	list, total, err := h.addresses.AdminList(c.Request.Context(), userID, family, pageSize, (page-1)*pageSize,
		c.Query("sort_by"), c.Query("sort_dir"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// Summary covers the whole filtered set; a page-only total would
	// misreport once the operator pages past the first screen.
	summary, err := h.addresses.AdminSummary(c.Request.Context(), userID, family)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"items": list, "total": total, "summary": summary}})
}

// AdminSetAddressStatus enables/disables an assignment.
// POST /api/v1/admin/crypto/addresses/:id/status
func (h *CryptoHandler) AdminSetAddressStatus(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid id")
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if !decodeCryptoRequest(c, &body, 4<<10, "Invalid status payload") {
		return
	}
	if err := h.addresses.SetStatus(c.Request.Context(), id, body.Status); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"updated": true}})
}

var errCryptoDisabled = &cryptoDisabledError{}

type cryptoDisabledError struct{}

func (e *cryptoDisabledError) Error() string { return "crypto deposit channel is disabled" }

// AdminTestRPC probes one RPC endpoint: it must answer eth_chainId (and the
// chain's block number) within a short timeout. The console uses this to
// validate endpoints before saving them into a chain's rotation list.
// POST /api/v1/admin/crypto/rpc/test
func (h *CryptoHandler) AdminTestRPC(c *gin.Context) {
	var body struct {
		Chain    string `json:"chain"`
		Endpoint string `json:"endpoint"`
	}
	if !decodeCryptoRequest(c, &body, 16<<10, "Invalid test payload") {
		return
	}
	result := cryptopay.ProbeRPCEndpoint(c.Request.Context(), body.Chain, body.Endpoint)
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// AdminChainlistCandidates fetches candidate RPC endpoints for a chain from
// the public chainlist.org registry. The console shows them for one-click
// adoption; saving still goes through the normal config PUT.
// GET /api/v1/admin/crypto/rpc/candidates?chain=bsc
func (h *CryptoHandler) AdminChainlistCandidates(c *gin.Context) {
	chain := c.Query("chain")
	if strings.TrimSpace(chain) == "" {
		response.BadRequest(c, "chain is required")
		return
	}
	result, err := cryptopay.FetchChainlistCandidates(c.Request.Context(), chain)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// AdminAutoPickRPC fetches the chain's public endpoints, probes them in
// parallel and returns the fastest healthy ones, skipping endpoints already
// configured. The console writes the returned list straight into the form.
// POST /api/v1/admin/crypto/rpc/auto-pick
func (h *CryptoHandler) AdminAutoPickRPC(c *gin.Context) {
	var body struct {
		Chain   string   `json:"chain"`
		Want    int      `json:"want"`
		Exclude []string `json:"exclude"`
	}
	if !decodeCryptoRequest(c, &body, 64<<10, "Invalid auto-pick payload") {
		return
	}
	if strings.TrimSpace(body.Chain) == "" {
		response.BadRequest(c, "chain is required")
		return
	}
	// Probing dozens of public endpoints takes a while; give it room without
	// letting a hung endpoint pin the request forever.
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	candidates, err := cryptopay.FetchChainlistCandidates(ctx, body.Chain)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	picked := cryptopay.ProbeBestRPCEndpoints(ctx, body.Chain, candidates, body.Exclude, body.Want)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"picked": picked, "probed": len(candidates)}})
}

// parseChainScope flattens ?chain=a&chain=b and ?chain=a,b into a lowercase
// allowlist. It never validates against a hard-coded set: the sweeper already
// rejects chains it has no plan for, and an unknown name must not silently
// widen scope to "all chains".
func parseChainScope(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			chain := strings.ToLower(strings.TrimSpace(part))
			if chain != "" {
				out = append(out, chain)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
