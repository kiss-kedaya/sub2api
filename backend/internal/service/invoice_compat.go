package service

import (
	"context"

	upstreaminvoice "github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	subinvoice "github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/shopspring/decimal"
)

// Vertical subpackage compatibility aliases: all invoice domain logic lives in
// internal/service/invoice while preserving 100% source compatibility for
// existing callers in handler, repository, wire, and sibling services.
const (
	InvoiceStatusPendingReview = subinvoice.InvoiceStatusPendingReview
	InvoiceStatusSubmitting    = subinvoice.InvoiceStatusSubmitting
	InvoiceStatusQueued        = subinvoice.InvoiceStatusQueued
	InvoiceStatusUnknown       = subinvoice.InvoiceStatusUnknown
	InvoiceStatusPending       = subinvoice.InvoiceStatusPending
	InvoiceStatusCompleted     = subinvoice.InvoiceStatusCompleted
	InvoiceStatusRejected      = subinvoice.InvoiceStatusRejected
	InvoiceStatusCancelled     = subinvoice.InvoiceStatusCancelled

	InvoiceRedFlushNone      = subinvoice.InvoiceRedFlushNone
	InvoiceRedFlushCompleted = subinvoice.InvoiceRedFlushCompleted

	SettingKeyInvoiceEnabled             = subinvoice.SettingKeyInvoiceEnabled
	SettingKeyInvoiceAPIBaseURL          = subinvoice.SettingKeyInvoiceAPIBaseURL
	SettingKeyInvoiceAPIKey              = subinvoice.SettingKeyInvoiceAPIKey
	SettingKeyInvoiceFeeSurchargePercent = subinvoice.SettingKeyInvoiceFeeSurchargePercent
	SettingKeyInvoiceCNYToBalanceRate    = subinvoice.SettingKeyInvoiceCNYToBalanceRate
	SettingKeyInvoiceDefaultItem         = subinvoice.SettingKeyInvoiceDefaultItem
	SettingKeyInvoiceMinAmountCNY        = subinvoice.SettingKeyInvoiceMinAmountCNY
	SettingKeyInvoiceWebhookURL          = subinvoice.SettingKeyInvoiceWebhookURL
	SettingKeyInvoiceWebhookSecret       = subinvoice.SettingKeyInvoiceWebhookSecret
	SettingKeyInvoiceWebhookSyncLease    = subinvoice.SettingKeyInvoiceWebhookSyncLease

	DefaultInvoiceFeeSurchargePercent = subinvoice.DefaultInvoiceFeeSurchargePercent
	DefaultInvoiceItem                = subinvoice.DefaultInvoiceItem
	DefaultInvoiceMinAmountCNY        = subinvoice.DefaultInvoiceMinAmountCNY
	MaxOrdersPerInvoiceRequest        = subinvoice.MaxOrdersPerInvoiceRequest
)

var (
	ErrInvoiceDisabled              = subinvoice.ErrInvoiceDisabled
	ErrInvoiceNotConfigured         = subinvoice.ErrInvoiceNotConfigured
	ErrInvoiceInvalidOrderRatio     = subinvoice.ErrInvoiceInvalidOrderRatio
	ErrInvoiceOrderAlreadyUsed      = subinvoice.ErrInvoiceOrderAlreadyUsed
	ErrInvoiceOrderHasActive        = subinvoice.ErrInvoiceOrderHasActive
	ErrInvoiceIdempConflict         = subinvoice.ErrInvoiceIdempConflict
	ErrInvoiceKeyAccountMismatch    = subinvoice.ErrInvoiceKeyAccountMismatch
	ErrInvoiceConfigConflict        = subinvoice.ErrInvoiceConfigConflict
	ErrInvoiceWebhookSyncInProgress = subinvoice.ErrInvoiceWebhookSyncInProgress
	ErrInvoiceWebhookPersistFailed  = subinvoice.ErrInvoiceWebhookPersistFailed
	ErrRedeemTypeUnsupported        = subinvoice.ErrRedeemTypeUnsupported
)

type (
	InvoiceConfig                   = subinvoice.InvoiceConfig
	UpdateInvoiceConfigRequest      = subinvoice.UpdateInvoiceConfigRequest
	InvoiceRequestOrder             = subinvoice.InvoiceRequestOrder
	InvoiceRequestRedeemItem        = subinvoice.InvoiceRequestRedeemItem
	InvoiceRequest                  = subinvoice.InvoiceRequest
	OrderInvoiceSummary             = subinvoice.OrderInvoiceSummary
	InvoiceEligibleOrder            = subinvoice.InvoiceEligibleOrder
	InvoiceEligibleRedeemCode       = subinvoice.InvoiceEligibleRedeemCode
	RedeemInvoiceEnrichment         = subinvoice.RedeemInvoiceEnrichment
	UserInvoiceOptionsResponse      = subinvoice.UserInvoiceOptionsResponse
	InvoicePreviewRequest           = subinvoice.InvoicePreviewRequest
	InvoiceFeeCalculation           = subinvoice.InvoiceFeeCalculation
	InvoicePreviewResponse          = subinvoice.InvoicePreviewResponse
	SubmitInvoiceRequestInput       = subinvoice.SubmitInvoiceRequestInput
	InvoiceListParams               = subinvoice.InvoiceListParams
	InvoiceListResult               = subinvoice.InvoiceListResult
	CreateInvoiceRequestAtomicInput = subinvoice.CreateInvoiceRequestAtomicInput
	ApplyUpstreamStateInput         = subinvoice.ApplyUpstreamStateInput
	InvoiceUpstreamStatusResponse   = subinvoice.InvoiceUpstreamStatusResponse
	InvoiceRepository               = subinvoice.InvoiceRepository
	InvoiceConfigTxRepository       = subinvoice.InvoiceConfigTxRepository
	InvoiceConfigTxProvider         = subinvoice.InvoiceConfigTxProvider
	InvoiceActiveSampleReader       = subinvoice.InvoiceActiveSampleReader
	InvoiceSubsiteMetaEnricher      = subinvoice.InvoiceSubsiteMetaEnricher
	SettingCacheInvalidator         = subinvoice.SettingCacheInvalidator
	RedeemInvoiceBalanceRate        = subinvoice.RedeemInvoiceBalanceRate
)

// IsInvoiceEligiblePaymentChannel delegates to invoice.IsInvoiceEligiblePaymentChannel.
func IsInvoiceEligiblePaymentChannel(paymentType, providerKey string) bool {
	return subinvoice.IsInvoiceEligiblePaymentChannel(paymentType, providerKey)
}

// SameInvoiceIdempotencyPayload delegates to invoice.SameInvoiceIdempotencyPayload.
func SameInvoiceIdempotencyPayload(existing *InvoiceRequest, orderIDs []int64, buyerName, buyerTaxID, category, seller, taxRate, itemName string, itemNameOmitted bool, spec, unit, remark string) bool {
	return subinvoice.SameInvoiceIdempotencyPayload(existing, orderIDs, buyerName, buyerTaxID, category, seller, taxRate, itemName, itemNameOmitted, spec, unit, remark)
}

// SameInvoiceIdempotencyPayloadItems delegates to invoice.SameInvoiceIdempotencyPayloadItems.
func SameInvoiceIdempotencyPayloadItems(existing *InvoiceRequest, orderIDs, redeemCodeIDs []int64, buyerName, buyerTaxID, category, seller, taxRate, itemName string, itemNameOmitted bool, spec, unit, remark string) bool {
	return subinvoice.SameInvoiceIdempotencyPayloadItems(existing, orderIDs, redeemCodeIDs, buyerName, buyerTaxID, category, seller, taxRate, itemName, itemNameOmitted, spec, unit, remark)
}

// ComputeInvoiceFee delegates to invoice.ComputeInvoiceFee.
func ComputeInvoiceFee(
	orders []InvoiceEligibleOrder,
	upstreamRate decimal.Decimal,
	surchargeRate decimal.Decimal,
	overrideCNYToBalanceRate decimal.Decimal,
) (InvoiceFeeCalculation, error) {
	return subinvoice.ComputeInvoiceFee(orders, upstreamRate, surchargeRate, overrideCNYToBalanceRate)
}

// InvoiceCurrencyFromSnapshotJSON delegates to invoice.InvoiceCurrencyFromSnapshotJSON.
func InvoiceCurrencyFromSnapshotJSON(raw []byte) string {
	return subinvoice.InvoiceCurrencyFromSnapshotJSON(raw)
}

// ResolveRedeemInvoiceBalanceRate delegates to invoice.ResolveRedeemInvoiceBalanceRate.
func ResolveRedeemInvoiceBalanceRate(invoiceCfg *InvoiceConfig, paymentCfg *PaymentConfig) RedeemInvoiceBalanceRate {
	var rateCfg *subinvoice.PaymentRateConfig
	if paymentCfg != nil {
		rateCfg = &subinvoice.PaymentRateConfig{
			BalanceRechargeMultiplier: paymentCfg.BalanceRechargeMultiplier,
			SubscriptionUSDToCNYRate:  paymentCfg.SubscriptionUSDToCNYRate,
		}
	}
	return subinvoice.ResolveRedeemInvoiceBalanceRate(invoiceCfg, rateCfg)
}

// ParseRedeemSourceRefCNY delegates to invoice.ParseRedeemSourceRefCNY.
func ParseRedeemSourceRefCNY(sourceRef string) (decimal.Decimal, bool) {
	return subinvoice.ParseRedeemSourceRefCNY(sourceRef)
}

// ResolveRedeemItemPayAmountCNY delegates to invoice.ResolveRedeemItemPayAmountCNY.
func ResolveRedeemItemPayAmountCNY(credited decimal.Decimal, sourceRef string, rate RedeemInvoiceBalanceRate) decimal.Decimal {
	return subinvoice.ResolveRedeemItemPayAmountCNY(credited, sourceRef, rate)
}

// IsInvoiceEligibleRedeemType delegates to invoice.IsInvoiceEligibleRedeemType.
func IsInvoiceEligibleRedeemType(codeType string) bool {
	return subinvoice.IsInvoiceEligibleRedeemType(codeType)
}

// IsPaymentOrCryptoShadowRedeemCode delegates to invoice.IsPaymentOrCryptoShadowRedeemCode.
func IsPaymentOrCryptoShadowRedeemCode(code, codePrefix, sourceRef string) bool {
	return subinvoice.IsPaymentOrCryptoShadowRedeemCode(code, codePrefix, sourceRef)
}

// ValidateRedeemCodeForInvoice delegates to invoice.ValidateRedeemCodeForInvoice.
func ValidateRedeemCodeForInvoice(userID, userSubsiteID int64, rc InvoiceEligibleRedeemCode, rate RedeemInvoiceBalanceRate, checkOwnership bool) (decimal.Decimal, error) {
	return subinvoice.ValidateRedeemCodeForInvoice(userID, userSubsiteID, rc, rate, checkOwnership)
}

// InvoiceService wraps invoice.InvoiceService while keeping package-level source
// compatibility for existing callers (including []service.RedeemCode enrichment).
type InvoiceService struct {
	*subinvoice.InvoiceService
}

// NewInvoiceService creates a new InvoiceService backed by internal/service/invoice.
func NewInvoiceService(
	repo InvoiceRepository,
	settingRepo SettingRepository,
	settingService *SettingService,
	billingCacheService *BillingCacheService,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	encryptionKey payment.EncryptionKey,
) *InvoiceService {
	inner := subinvoice.NewInvoiceService(repo, settingRepo, encryptionKey)
	inner.SetRuntimeHooks(subinvoice.RuntimeHooks{
		SubsiteTenantIDFromContext: func(ctx context.Context) int64 {
			tenant, ok := SubsiteTenantFromContext(ctx)
			if ok && tenant != nil && tenant.IsActive() && tenant.ID > 0 {
				return tenant.ID
			}
			return 0
		},
		OnSettingsChanged: func(ctx context.Context) {
			if settingService != nil {
				settingService.notifySettingsChanged()
				settingService.broadcastSettingsChanged(ctx)
			}
		},
		OnCommittedBalanceChange: func(ctx context.Context, userID int64, prefix string, delta float64) {
			syncCommittedLiveBalanceAdjustment(
				billingCacheService,
				userID,
				newLiveBalanceAdjustmentEventID(prefix),
				delta,
			)
			if authCacheInvalidator != nil {
				authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
			}
		},
	})
	return &InvoiceService{InvoiceService: inner}
}

// IsEnabled delegates to invoice.InvoiceService.IsEnabled with nil-receiver safety.
func (s *InvoiceService) IsEnabled(ctx context.Context) bool {
	if s == nil || s.InvoiceService == nil {
		return false
	}
	return s.InvoiceService.IsEnabled(ctx)
}

// InvalidateOptionsCache delegates to invoice.InvoiceService.InvalidateOptionsCache with nil-receiver safety.
func (s *InvoiceService) InvalidateOptionsCache() {
	if s == nil || s.InvoiceService == nil {
		return
	}
	s.InvoiceService.InvalidateOptionsCache()
}

// GetConfig delegates to invoice.InvoiceService.GetConfig with nil-receiver safety.
func (s *InvoiceService) GetConfig(ctx context.Context) (*InvoiceConfig, error) {
	if s == nil || s.InvoiceService == nil {
		var nilInner *subinvoice.InvoiceService
		return nilInner.GetConfig(ctx)
	}
	return s.InvoiceService.GetConfig(ctx)
}

// UpdateConfig delegates to invoice.InvoiceService.UpdateConfig with nil-receiver safety.
func (s *InvoiceService) UpdateConfig(ctx context.Context, req UpdateInvoiceConfigRequest) (*InvoiceConfig, error) {
	if s == nil || s.InvoiceService == nil {
		var nilInner *subinvoice.InvoiceService
		return nilInner.UpdateConfig(ctx, req)
	}
	return s.InvoiceService.UpdateConfig(ctx, req)
}

// UpdateConfigWithAuditSnapshot delegates to invoice.InvoiceService.UpdateConfigWithAuditSnapshot with nil-receiver safety.
func (s *InvoiceService) UpdateConfigWithAuditSnapshot(ctx context.Context, req UpdateInvoiceConfigRequest) (*InvoiceConfig, *InvoiceConfig, error) {
	if s == nil || s.InvoiceService == nil {
		var nilInner *subinvoice.InvoiceService
		return nilInner.UpdateConfigWithAuditSnapshot(ctx, req)
	}
	return s.InvoiceService.UpdateConfigWithAuditSnapshot(ctx, req)
}

// ValidateConfigUpdate delegates to invoice.InvoiceService.ValidateConfigUpdate with nil-receiver safety.
func (s *InvoiceService) ValidateConfigUpdate(ctx context.Context, req UpdateInvoiceConfigRequest) error {
	if s == nil || s.InvoiceService == nil {
		var nilInner *subinvoice.InvoiceService
		return nilInner.ValidateConfigUpdate(ctx, req)
	}
	return s.InvoiceService.ValidateConfigUpdate(ctx, req)
}

// SyncUpstreamWebhook delegates to invoice.InvoiceService.SyncUpstreamWebhook with nil-receiver safety.
func (s *InvoiceService) SyncUpstreamWebhook(ctx context.Context, webhookURL string, enabled bool) (*upstreaminvoice.WebhookConfigResponse, error) {
	if s == nil || s.InvoiceService == nil {
		var nilInner *subinvoice.InvoiceService
		return nilInner.SyncUpstreamWebhook(ctx, webhookURL, enabled)
	}
	return s.InvoiceService.SyncUpstreamWebhook(ctx, webhookURL, enabled)
}

// GetActiveOrderInvoiceMap delegates to invoice.InvoiceService.GetActiveOrderInvoiceMap with nil-receiver safety.
func (s *InvoiceService) GetActiveOrderInvoiceMap(ctx context.Context, userID int64, orderIDs []int64) (map[int64]OrderInvoiceSummary, error) {
	if s == nil || s.InvoiceService == nil {
		return nil, nil
	}
	return s.InvoiceService.GetActiveOrderInvoiceMap(ctx, userID, orderIDs)
}

// HasActiveInvoiceForOrder delegates to invoice.InvoiceService.HasActiveInvoiceForOrder with nil-receiver safety.
func (s *InvoiceService) HasActiveInvoiceForOrder(ctx context.Context, paymentOrderID int64) (bool, error) {
	if s == nil || s.InvoiceService == nil {
		return false, nil
	}
	return s.InvoiceService.HasActiveInvoiceForOrder(ctx, paymentOrderID)
}

// EnrichRedeemHistoryForUser adapts []service.RedeemCode to invoice.RedeemCodeSnapshot
// and delegates to invoice.InvoiceService.EnrichRedeemHistoryForUser.
func (s *InvoiceService) EnrichRedeemHistoryForUser(ctx context.Context, userID int64, codes []RedeemCode) (map[int64]RedeemInvoiceEnrichment, error) {
	if s == nil || s.InvoiceService == nil || len(codes) == 0 {
		return nil, nil
	}
	snaps := make([]subinvoice.RedeemCodeSnapshot, len(codes))
	for i := range codes {
		snaps[i] = subinvoice.RedeemCodeSnapshot{
			ID:         codes[i].ID,
			SubsiteID:  codes[i].SubsiteID,
			Status:     codes[i].Status,
			Type:       codes[i].Type,
			Code:       codes[i].Code,
			CodePrefix: codes[i].CodePrefix,
			SourceRef:  codes[i].SourceRef,
			Value:      codes[i].Value,
		}
	}
	return s.InvoiceService.EnrichRedeemHistoryForUser(ctx, userID, snaps)
}
