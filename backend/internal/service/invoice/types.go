package invoice

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/shopspring/decimal"
)

// Local + upstream lifecycle statuses for invoice_requests.
const (
	InvoiceStatusPendingReview = "PENDING_REVIEW"
	InvoiceStatusSubmitting    = "SUBMITTING"
	InvoiceStatusQueued        = "QUEUED"
	InvoiceStatusUnknown       = "UNKNOWN"
	InvoiceStatusPending       = "PENDING"
	InvoiceStatusCompleted     = "COMPLETED"
	InvoiceStatusRejected      = "REJECTED"
	InvoiceStatusCancelled     = "CANCELLED"

	InvoiceRedFlushNone      = "NONE"
	InvoiceRedFlushCompleted = "COMPLETED"
)

// Invoice setting keys stored in the settings table.
const (
	SettingKeyInvoiceEnabled                 = "invoice_enabled"
	SettingKeyInvoiceAPIBaseURL              = "invoice_api_base_url"
	SettingKeyInvoiceAPIKey                  = "invoice_api_key"
	SettingKeyInvoiceFeeSurchargePercent     = "invoice_fee_surcharge_percent"
	SettingKeyInvoiceCNYToBalanceRate        = "invoice_cny_to_balance_rate"
	SettingKeyInvoiceDefaultItem             = "invoice_default_item"
	SettingKeyInvoiceMinAmountCNY            = "invoice_min_amount_cny"
	SettingKeyInvoiceAutoApproveEnabled      = "invoice_auto_approve_enabled"
	SettingKeyInvoiceAutoApproveMaxAmountCNY = "invoice_auto_approve_max_amount_cny"
	SettingKeyInvoiceWebhookURL              = "invoice_webhook_url"
	SettingKeyInvoiceWebhookSecret           = "invoice_webhook_secret"
	SettingKeyInvoiceWebhookSyncLease        = "invoice_webhook_sync_lease"
)

const (
	DefaultInvoiceFeeSurchargePercent     = 1.0
	DefaultInvoiceItem                    = "技术服务费"
	DefaultInvoiceMinAmountCNY            = 0.01
	DefaultInvoiceAutoApproveMaxAmountCNY = 0.0
	MaxOrdersPerInvoiceRequest            = 100
)

// InvoiceConfig holds the sanitized administrator-visible invoice configuration.
// Secret values are never serialized in responses.
type InvoiceConfig struct {
	Enabled                 bool    `json:"invoice_enabled"`
	APIBaseURL              string  `json:"invoice_api_base_url"`
	APIKeyConfigured        bool    `json:"invoice_api_key_configured"`
	FeeSurchargePercent     float64 `json:"invoice_fee_surcharge_percent"`
	CNYToBalanceRate        float64 `json:"invoice_cny_to_balance_rate"`
	DefaultItem             string  `json:"invoice_default_item"`
	MinAmountCNY            float64 `json:"invoice_min_amount_cny"`
	AutoApproveEnabled      bool    `json:"invoice_auto_approve_enabled"`
	AutoApproveMaxAmountCNY float64 `json:"invoice_auto_approve_max_amount_cny"`
	WebhookURL              string  `json:"invoice_webhook_url"`
	WebhookSecretConfigured bool    `json:"invoice_webhook_secret_configured"`
}

// invoiceResolvedConfig holds decrypted runtime credentials (internal use only).
type invoiceResolvedConfig struct {
	InvoiceConfig
	APIKey        string
	WebhookSecret string
}

// UpdateInvoiceConfigRequest patches invoice settings from the admin Settings panel.
type UpdateInvoiceConfigRequest struct {
	Enabled                 *bool    `json:"invoice_enabled"`
	APIBaseURL              *string  `json:"invoice_api_base_url"`
	APIKey                  *string  `json:"invoice_api_key"`
	ClearAPIKey             *bool    `json:"invoice_clear_api_key"`
	FeeSurchargePercent     *float64 `json:"invoice_fee_surcharge_percent"`
	CNYToBalanceRate        *float64 `json:"invoice_cny_to_balance_rate"`
	DefaultItem             *string  `json:"invoice_default_item"`
	MinAmountCNY            *float64 `json:"invoice_min_amount_cny"`
	AutoApproveEnabled      *bool    `json:"invoice_auto_approve_enabled"`
	AutoApproveMaxAmountCNY *float64 `json:"invoice_auto_approve_max_amount_cny"`
	WebhookSecret           *string  `json:"invoice_webhook_secret"`
}

// InvoiceRequestOrder records one payment order merged into an invoice request.
type InvoiceRequestOrder struct {
	ID                  int64     `json:"id"`
	InvoiceRequestID    int64     `json:"invoice_request_id"`
	PaymentOrderID      int64     `json:"payment_order_id"`
	UserID              int64     `json:"user_id"`
	OrderOutTradeNo     string    `json:"order_out_trade_no"`
	OrderType           string    `json:"order_type"`
	OrderPayAmountCNY   float64   `json:"order_pay_amount_cny"`
	OrderCreditedAmount float64   `json:"order_credited_amount"`
	Active              bool      `json:"active"`
	CreatedAt           time.Time `json:"created_at"`
}

// InvoiceRequestRedeemItem records one positive balance redeem record merged into an invoice request.
type InvoiceRequestRedeemItem struct {
	ID                 int64     `json:"id"`
	InvoiceRequestID   int64     `json:"invoice_request_id"`
	RedeemCodeID       int64     `json:"redeem_code_id"`
	UserID             int64     `json:"user_id"`
	CodeDisplay        string    `json:"code_display"`
	RedeemType         string    `json:"redeem_type"`
	ItemPayAmountCNY   float64   `json:"item_pay_amount_cny"`
	ItemCreditedAmount float64   `json:"item_credited_amount"`
	Active             bool      `json:"active"`
	CreatedAt          time.Time `json:"created_at"`
}

// InvoiceRequest represents a user's merged invoice application and its review/upstream lifecycle.
type InvoiceRequest struct {
	ID                  int64                      `json:"id"`
	InvoiceNo           string                     `json:"invoice_no"`
	UserID              int64                      `json:"user_id"`
	UserEmail           string                     `json:"user_email"`
	SubsiteID           int64                      `json:"subsite_id,omitempty"`
	SubsiteName         string                     `json:"subsite_name,omitempty"`
	SubsiteDomain       string                     `json:"subsite_domain,omitempty"`
	IdempotencyKey      string                     `json:"idempotency_key,omitempty"`
	Status              string                     `json:"status"`
	UpstreamInvoiceID   string                     `json:"upstream_invoice_id,omitempty"`
	UpstreamStatus      string                     `json:"upstream_status,omitempty"`
	RedFlushStatus      string                     `json:"red_flush_status"`
	Downloadable        bool                       `json:"downloadable"`
	UpstreamRefunded    bool                       `json:"upstream_refunded"`
	OrderCount          int                        `json:"order_count"`
	BaseAmountCNY       float64                    `json:"base_amount_cny,omitempty"`
	InvoiceAmountCNY    float64                    `json:"invoice_amount_cny"`
	CreditedAmountTotal float64                    `json:"credited_amount_total"`
	IncludeFee          bool                       `json:"include_fee"`
	UpstreamFeeRate     float64                    `json:"upstream_fee_rate"`
	SurchargeFeeRate    float64                    `json:"surcharge_fee_rate"`
	UserFeeRate         float64                    `json:"user_fee_rate"`
	CNYToBalanceRate    float64                    `json:"cny_to_balance_rate"`
	FeeAmountCNY        float64                    `json:"fee_amount_cny"`
	FeeBalanceAmount    float64                    `json:"fee_balance_amount"`
	UpstreamChargeCNY   float64                    `json:"upstream_charge_cny"`
	FeeDeducted         bool                       `json:"fee_deducted"`
	FeeRefunded         bool                       `json:"fee_refunded"`
	FeeRefundedAt       *time.Time                 `json:"fee_refunded_at,omitempty"`
	FeeRefundReason     string                     `json:"fee_refund_reason,omitempty"`
	BuyerName           string                     `json:"buyer_name"`
	BuyerTaxID          string                     `json:"buyer_tax_id,omitempty"`
	Category            string                     `json:"category"`
	Seller              string                     `json:"seller"`
	TaxRate             string                     `json:"tax_rate"`
	ItemName            string                     `json:"item_name"`
	Specification       string                     `json:"specification,omitempty"`
	Unit                string                     `json:"unit,omitempty"`
	Remark              string                     `json:"remark,omitempty"`
	ReviewedBy          *int64                     `json:"reviewed_by,omitempty"`
	ReviewedAt          *time.Time                 `json:"reviewed_at,omitempty"`
	RejectReason        string                     `json:"reject_reason,omitempty"`
	SubmittedAt         *time.Time                 `json:"submitted_at,omitempty"`
	CompletedAt         *time.Time                 `json:"completed_at,omitempty"`
	LastError           string                     `json:"last_error,omitempty"`
	LastSyncedAt        *time.Time                 `json:"last_synced_at,omitempty"`
	LastWebhookSequence int64                      `json:"last_webhook_sequence,omitempty"`
	UpstreamSnapshot    json.RawMessage            `json:"upstream_snapshot,omitempty"`
	Orders              []InvoiceRequestOrder      `json:"orders,omitempty"`
	RedeemItems         []InvoiceRequestRedeemItem `json:"redeem_items,omitempty"`
	CreatedAt           time.Time                  `json:"created_at"`
	UpdatedAt           time.Time                  `json:"updated_at"`
}

// OrderInvoiceSummary is attached to user payment orders so the UI can display
// invoice status badges and prevent selecting already-invoiced orders.
type OrderInvoiceSummary struct {
	InvoiceRequestID int64  `json:"invoice_request_id"`
	InvoiceNo        string `json:"invoice_no"`
	Status           string `json:"status"`
	RedFlushStatus   string `json:"red_flush_status"`
	Downloadable     bool   `json:"downloadable"`
}

// InvoiceEligibleOrder holds the authoritative payment_orders columns used for fee math and locking.
type InvoiceEligibleOrder struct {
	ID                       int64
	UserID                   int64
	OutTradeNo               string
	OrderType                string
	PaymentType              string
	ProviderKey              string
	Status                   string
	Amount                   decimal.Decimal
	PayAmount                decimal.Decimal
	RefundAmount             decimal.Decimal
	OnlineClawedBack         decimal.Decimal
	HasUnresolvedRefundAudit bool
	Currency                 string
	SubsiteID                int64
	ActiveInvoiceID          int64
}

// InvoiceEligibleRedeemCode holds the authoritative redeem_codes columns used for fee math and locking.
type InvoiceEligibleRedeemCode struct {
	ID              int64
	UserID          int64
	HasUsedBy       bool
	Code            string
	CodePrefix      string
	CodeDisplay     string
	Type            string
	Value           decimal.Decimal
	Status          string
	SourceRef       string
	SubsiteID       int64
	ActiveInvoiceID int64
	PaymentShadow   bool
}

// RedeemInvoiceEnrichment holds invoice status and converted CNY face value for redeem history rows.
type RedeemInvoiceEnrichment struct {
	Invoice          *OrderInvoiceSummary
	InvoiceEligible  bool
	InvoiceAmountCNY *float64
}

// IsInvoiceEligiblePaymentChannel returns false for crypto/USDT channels (including EPUSDT whose
// provider_snapshot may omit explicit currency) so non-fiat CNY-incompatible orders are rejected.
func IsInvoiceEligiblePaymentChannel(paymentType, providerKey string) bool {
	pt := strings.ToLower(strings.TrimSpace(paymentType))
	pk := strings.ToLower(strings.TrimSpace(providerKey))
	for _, s := range []string{pt, pk} {
		if s == "" {
			continue
		}
		if s == "crypto" || s == "epusdt" || strings.Contains(s, "usdt") || strings.Contains(s, "crypto") {
			return false
		}
	}
	return true
}

// UserInvoiceOptionsResponse is returned to users before creating an invoice.
type UserInvoiceOptionsResponse struct {
	Enabled          bool                `json:"enabled"`
	UpstreamRates    map[string]float64  `json:"upstream_rates"`
	UserRates        map[string]float64  `json:"user_rates"`
	TaxRates         map[string][]string `json:"tax_rates"`
	SurchargePercent float64             `json:"surcharge_percent"`
	CNYToBalanceRate float64             `json:"cny_to_balance_rate"`
	DefaultItem      string              `json:"default_item"`
	MinAmountCNY     float64             `json:"min_amount_cny"`
	ProcessingDays   string              `json:"processing_days"`
	AvailableBalance float64             `json:"available_balance"`
	UserBalance      float64             `json:"user_balance"`
	UnsettledBalance float64             `json:"unsettled_balance"`
}

// InvoicePreviewRequest is sent to POST /api/v1/payment/invoices/preview.
type InvoicePreviewRequest struct {
	PaymentOrderIDs []int64 `json:"payment_order_ids"`
	RedeemCodeIDs   []int64 `json:"redeem_code_ids"`
	Category        string  `json:"category"`
	Seller          string  `json:"seller"`
	TaxRate         string  `json:"tax_rate"`
	IncludeFee      bool    `json:"include_fee"`
}

// InvoiceFeeCalculation is the exact decimal breakdown produced server-side.
type InvoiceFeeCalculation struct {
	OrderCount          int
	BaseAmountCNY       decimal.Decimal
	InvoiceAmountCNY    decimal.Decimal
	CreditedAmountTotal decimal.Decimal
	UpstreamFeeRate     decimal.Decimal
	SurchargeFeeRate    decimal.Decimal
	UserFeeRate         decimal.Decimal
	CNYToBalanceRate    decimal.Decimal
	FeeAmountCNY        decimal.Decimal
	FeeBalanceAmount    decimal.Decimal
	UsedOverrideRate    bool
	IncludeFee          bool
}

// InvoicePreviewResponse is returned to the user modal for transparent fee preview.
type InvoicePreviewResponse struct {
	OrderCount          int     `json:"order_count"`
	BaseAmountCNY       float64 `json:"base_amount_cny"`
	InvoiceAmountCNY    float64 `json:"invoice_amount_cny"`
	CreditedAmountTotal float64 `json:"credited_amount_total"`
	IncludeFee          bool    `json:"include_fee"`
	UpstreamFeeRate     float64 `json:"upstream_fee_rate"`
	SurchargeFeeRate    float64 `json:"surcharge_fee_rate"`
	UserFeeRate         float64 `json:"user_fee_rate"`
	CNYToBalanceRate    float64 `json:"cny_to_balance_rate"`
	UsedOverrideRate    bool    `json:"used_override_rate"`
	FeeAmountCNY        float64 `json:"fee_amount_cny"`
	FeeBalanceAmount    float64 `json:"fee_balance_amount"`
	UserBalance         float64 `json:"user_balance"`
	UnsettledBalance    float64 `json:"unsettled_balance"`
	AvailableBalance    float64 `json:"available_balance"`
	RemainingBalance    float64 `json:"remaining_balance"`
	SufficientBalance   bool    `json:"sufficient_balance"`
}

// SubmitInvoiceRequestInput is the payload for POST /api/v1/payment/invoices.
type SubmitInvoiceRequestInput struct {
	PaymentOrderIDs []int64 `json:"payment_order_ids"`
	RedeemCodeIDs   []int64 `json:"redeem_code_ids"`
	IdempotencyKey  string  `json:"idempotency_key"`
	BuyerName       string  `json:"buyer_name"`
	BuyerTaxID      string  `json:"buyer_tax_id"`
	Category        string  `json:"category"`
	Seller          string  `json:"seller"`
	TaxRate         string  `json:"tax_rate"`
	ItemName        string  `json:"item_name"`
	Specification   string  `json:"specification"`
	Unit            string  `json:"unit"`
	Remark          string  `json:"remark"`
	IncludeFee      bool    `json:"include_fee"`
}

// InvoiceListParams controls pagination and filtering for user/admin invoice lists.
type InvoiceListParams struct {
	Page               int
	PageSize           int
	Status             string
	Search             string
	UserID             int64
	Source             string
	SubsiteID          int64
	IncludeSubsiteMeta bool
}

// InvoiceListResult holds paginated invoice requests.
type InvoiceListResult struct {
	Items []InvoiceRequest
	Total int64
}

// CreateInvoiceRequestAtomicInput carries validated request fields into the PG transaction.
type CreateInvoiceRequestAtomicInput struct {
	InvoiceNo           string
	UserID              int64
	RequestSubsiteID    int64
	IdempotencyKey      string
	PaymentOrderIDs     []int64
	RedeemCodeIDs       []int64
	RedeemBalancePerCNY decimal.Decimal
	RedeemCNYPerBalance decimal.Decimal
	UpstreamFeeRate     decimal.Decimal
	SurchargeFeeRate    decimal.Decimal
	OverrideCNYRate     decimal.Decimal
	MinAmountCNY        decimal.Decimal
	BuyerName           string
	BuyerTaxID          string
	Category            string
	Seller              string
	TaxRate             string
	ItemName            string
	ItemNameOmitted     bool
	Specification       string
	Unit                string
	Remark              string
	IncludeFee          bool
}

// ApplyUpstreamStateInput describes an atomic upstream state update (from approve, sync, cancel, or webhook).
type ApplyUpstreamStateInput struct {
	RequestID         int64
	InvoiceNo         string
	WebhookEventID    string
	WebhookEventType  string
	WebhookSequence   int64
	UpstreamInvoiceID string
	UpstreamStatus    string
	RedFlushStatus    string
	Downloadable      bool
	UpstreamRefunded  bool
	UpstreamChargeCNY decimal.Decimal
	UpstreamSnapshot  json.RawMessage
	LastError         string
	MarkSubmitted     bool
	RefundReason      string
}

// InvoiceUpstreamStatusResponse summarizes upstream connectivity and merchant quota for Admin Settings.
type InvoiceUpstreamStatusResponse struct {
	Configured     bool               `json:"configured"`
	Connected      bool               `json:"connected"`
	Balance        string             `json:"balance,omitempty"`
	Currency       string             `json:"currency,omitempty"`
	ProcessingDays string             `json:"processing_days,omitempty"`
	Rates          map[string]float64 `json:"rates,omitempty"`
	WebhookURL     string             `json:"webhook_url,omitempty"`
	WebhookEnabled bool               `json:"webhook_enabled"`
	ErrorMessage   string             `json:"error_message,omitempty"`
}

// InvoiceRepository defines atomic persistence for invoice requests, order locks, and webhooks.
type InvoiceRepository interface {
	WithConfigLock(ctx context.Context, fn func(context.Context) error) error
	GetUserBalanceSnapshot(ctx context.Context, userID int64) (balance, unsettled decimal.Decimal, userSubsiteID int64, err error)
	GetOrdersForInvoicePreview(ctx context.Context, userID int64, orderIDs []int64) ([]InvoiceEligibleOrder, error)
	GetRedeemCodesForInvoicePreview(ctx context.Context, userID int64, redeemCodeIDs []int64) ([]InvoiceEligibleRedeemCode, error)
	GetByUserAndIdempotencyKey(ctx context.Context, userID int64, key string) (*InvoiceRequest, error)
	CreateInvoiceRequestAtomic(ctx context.Context, input CreateInvoiceRequestAtomicInput) (req *InvoiceRequest, balanceDelta float64, idempotentReplay bool, err error)
	ClaimForApproveSubmit(ctx context.Context, id, adminID int64, allowRetry bool) (req *InvoiceRequest, fromUnknown bool, err error)
	RevertSubmittingToPendingReview(ctx context.Context, id int64, expectedUpdatedAt time.Time, lastError string) (*InvoiceRequest, error)
	MarkSubmittingUnknown(ctx context.Context, id int64, expectedUpdatedAt *time.Time, lastError string) (*InvoiceRequest, error)
	RejectPendingRequestAtomic(ctx context.Context, id, adminID int64, reason string) (req *InvoiceRequest, refundDelta float64, err error)
	ApplyUpstreamStateAtomic(ctx context.Context, input ApplyUpstreamStateInput) (req *InvoiceRequest, refundDelta float64, skipped bool, err error)
	GetByID(ctx context.Context, id int64) (*InvoiceRequest, error)
	GetByUserAndID(ctx context.Context, userID, id int64) (*InvoiceRequest, error)
	List(ctx context.Context, params InvoiceListParams) (*InvoiceListResult, error)
	GetActiveOrderInvoiceMap(ctx context.Context, userID int64, orderIDs []int64) (map[int64]OrderInvoiceSummary, error)
	GetActiveRedeemInvoiceMap(ctx context.Context, userID int64, redeemCodeIDs []int64) (map[int64]OrderInvoiceSummary, error)
	HasActiveInvoiceForOrder(ctx context.Context, paymentOrderID int64) (bool, error)
	CountActiveUpstreamInvoices(ctx context.Context) (int64, error)
	CountUncertainUpstreamInvoices(ctx context.Context) (int64, error)
}

// PaymentShadowRedeemFinder optionally identifies legacy scrubbed type='balance'
// redeem_codes rows that originated as online payment_orders fulfillment shadows.
type PaymentShadowRedeemFinder interface {
	FindPaymentShadowRedeemCodeIDs(ctx context.Context, userID int64, redeemCodeIDs []int64) (map[int64]bool, error)
}

// InvoiceConfigTxRepository executes invoice settings and approval claim operations
// on a single database transaction owned by InvoiceConfigTxProvider.WithConfigLockTx.
type InvoiceConfigTxRepository interface {
	GetSettingsMapTx(ctx context.Context, keys []string) (map[string]string, error)
	UpsertSettingsMapTx(ctx context.Context, updates map[string]string) error
	CountActiveUpstreamInvoicesTx(ctx context.Context) (int64, error)
	CountUncertainUpstreamInvoicesTx(ctx context.Context) (int64, error)
	GetActiveUpstreamInvoiceSampleTx(ctx context.Context) (*InvoiceRequest, error)
	ClaimForApproveSubmitTx(ctx context.Context, id, operatorUserID int64, allowRetry bool) (req *InvoiceRequest, fromUnknown bool, err error)
}

// InvoiceConfigTxProvider is an optional extension of InvoiceRepository that runs
// config lock operations on a single PostgreSQL connection without nested pool acquisitions.
type InvoiceConfigTxProvider interface {
	WithConfigLockTx(ctx context.Context, fn func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error) error
}

// InvoiceActiveSampleReader is an optional extension of InvoiceRepository for reading
// an active upstream invoice sample outside a transaction.
type InvoiceActiveSampleReader interface {
	GetActiveUpstreamInvoiceSample(ctx context.Context) (*InvoiceRequest, error)
}

// InvoiceUnknownReverter is an optional extension of InvoiceRepository that reverts an
// UNKNOWN request (with no upstream invoice ID) back to PENDING_REVIEW after upstream
// confirms the order does not exist.
type InvoiceUnknownReverter interface {
	RevertUnknownToPendingReview(ctx context.Context, id int64, expectedUpdatedAt time.Time, lastError string) (*InvoiceRequest, error)
}

// InvoiceSubsiteMetaEnricher is an optional extension of InvoiceRepository that attaches
// admin-only subsite attribution (subsite_id, subsite_name, subsite_domain) to invoice requests.
type InvoiceSubsiteMetaEnricher interface {
	EnrichSubsiteAttribution(ctx context.Context, items []*InvoiceRequest) error
}

// SettingCacheInvalidator is an optional extension of SettingRepository that invalidates
// process-local setting caches after out-of-band transactional setting writes commit.
type SettingCacheInvalidator interface {
	InvalidateKeys(keys ...string)
}

// SameInvoiceIdempotencyPayload checks whether an existing request matches the normalized
// order set and invoice fields for idempotency replay validation.
func SameInvoiceIdempotencyPayload(existing *InvoiceRequest, orderIDs []int64, buyerName, buyerTaxID, category, seller, taxRate, itemName string, itemNameOmitted bool, spec, unit, remark string) bool {
	return SameInvoiceIdempotencyPayloadItems(existing, orderIDs, nil, buyerName, buyerTaxID, category, seller, taxRate, itemName, itemNameOmitted, spec, unit, remark)
}

func normalizeSortedUniquePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	sortedIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				sortedIDs = append(sortedIDs, id)
			}
		}
	}
	sort.Slice(sortedIDs, func(i, j int) bool { return sortedIDs[i] < sortedIDs[j] })
	return sortedIDs
}

// BaseAmountCNYDecimal returns the sum of linked orders' and redeem items' CNY pay amounts.
// Returns (sum, true) when linked items are loaded; returns (zero, false) when neither
// Orders nor RedeemItems are populated.
func (r *InvoiceRequest) BaseAmountCNYDecimal() (decimal.Decimal, bool) {
	if r == nil || (len(r.Orders) == 0 && len(r.RedeemItems) == 0) {
		return decimal.Zero, false
	}
	base := decimal.Zero
	for _, o := range r.Orders {
		base = base.Add(decimal.NewFromFloat(o.OrderPayAmountCNY).Round(2))
	}
	for _, rd := range r.RedeemItems {
		base = base.Add(decimal.NewFromFloat(rd.ItemPayAmountCNY).Round(2))
	}
	return base.Round(2), true
}

// HasIncludedFee reports whether this request's face amount includes the service fee
// (i.e., FeeAmountCNY > 0 and InvoiceAmountCNY > sum of linked orders/redeems CNY amounts).
func (r *InvoiceRequest) HasIncludedFee() bool {
	if r == nil {
		return false
	}
	fee := decimal.NewFromFloat(r.FeeAmountCNY).Round(2)
	if !fee.GreaterThan(decimal.Zero) {
		return false
	}
	base, ok := r.BaseAmountCNYDecimal()
	if !ok {
		if r.BaseAmountCNY > 0 {
			base = decimal.NewFromFloat(r.BaseAmountCNY).Round(2)
		} else {
			return false
		}
	}
	inv := decimal.NewFromFloat(r.InvoiceAmountCNY).Round(2)
	return inv.GreaterThan(base)
}

// PopulateDerivedFeeInclusion sets BaseAmountCNY and IncludeFee from linked items when present.
func (r *InvoiceRequest) PopulateDerivedFeeInclusion() {
	if r == nil {
		return
	}
	if base, ok := r.BaseAmountCNYDecimal(); ok {
		r.BaseAmountCNY, _ = base.Float64()
		r.IncludeFee = r.HasIncludedFee()
		return
	}
	if r.BaseAmountCNY > 0 {
		r.IncludeFee = r.HasIncludedFee()
	}
}

// SameInvoiceIdempotencyPayloadItems checks whether an existing request matches the normalized
// order set, redeem-code set, and invoice fields for idempotency replay validation (default includeFee=false).
func SameInvoiceIdempotencyPayloadItems(existing *InvoiceRequest, orderIDs, redeemCodeIDs []int64, buyerName, buyerTaxID, category, seller, taxRate, itemName string, itemNameOmitted bool, spec, unit, remark string) bool {
	return SameInvoiceIdempotencyPayloadItemsWithOptions(existing, orderIDs, redeemCodeIDs, buyerName, buyerTaxID, category, seller, taxRate, itemName, itemNameOmitted, spec, unit, remark, false)
}

// SameInvoiceIdempotencyPayloadItemsWithOptions checks whether an existing request matches the normalized
// order set, redeem-code set, invoice fields, and includeFee option for idempotency replay validation.
// When itemNameOmitted is true, any stored item name matches so changing the site default
// between an initial commit and an idempotent retry never causes a false conflict.
func SameInvoiceIdempotencyPayloadItemsWithOptions(existing *InvoiceRequest, orderIDs, redeemCodeIDs []int64, buyerName, buyerTaxID, category, seller, taxRate, itemName string, itemNameOmitted bool, spec, unit, remark string, includeFee bool) bool {
	if existing == nil {
		return false
	}
	sortedOrderIDs := normalizeSortedUniquePositiveIDs(orderIDs)
	if len(existing.Orders) != len(sortedOrderIDs) {
		return false
	}
	existingOrderIDs := make([]int64, len(existing.Orders))
	for i, o := range existing.Orders {
		existingOrderIDs[i] = o.PaymentOrderID
	}
	sort.Slice(existingOrderIDs, func(i, j int) bool { return existingOrderIDs[i] < existingOrderIDs[j] })
	for i := range sortedOrderIDs {
		if existingOrderIDs[i] != sortedOrderIDs[i] {
			return false
		}
	}

	sortedRedeemIDs := normalizeSortedUniquePositiveIDs(redeemCodeIDs)
	if len(existing.RedeemItems) != len(sortedRedeemIDs) {
		return false
	}
	existingRedeemIDs := make([]int64, len(existing.RedeemItems))
	for i, r := range existing.RedeemItems {
		existingRedeemIDs[i] = r.RedeemCodeID
	}
	sort.Slice(existingRedeemIDs, func(i, j int) bool { return existingRedeemIDs[i] < existingRedeemIDs[j] })
	for i := range sortedRedeemIDs {
		if existingRedeemIDs[i] != sortedRedeemIDs[i] {
			return false
		}
	}

	fee := decimal.NewFromFloat(existing.FeeAmountCNY).Round(2)
	if fee.GreaterThan(decimal.Zero) && existing.HasIncludedFee() != includeFee {
		return false
	}

	itemMatches := itemNameOmitted || existing.ItemName == itemName
	return existing.BuyerName == buyerName &&
		existing.BuyerTaxID == buyerTaxID &&
		existing.Category == category &&
		existing.Seller == seller &&
		strings.EqualFold(existing.TaxRate, taxRate) &&
		itemMatches &&
		existing.Specification == spec &&
		existing.Unit == unit &&
		existing.Remark == remark
}

// ComputeInvoiceFee computes exact decimal invoice totals, service fee in CNY,
// and user balance deduction without float drift (default includeFee=false).
func ComputeInvoiceFee(
	orders []InvoiceEligibleOrder,
	upstreamRate decimal.Decimal,
	surchargeRate decimal.Decimal,
	overrideCNYToBalanceRate decimal.Decimal,
) (InvoiceFeeCalculation, error) {
	return ComputeInvoiceFeeWithOptions(orders, upstreamRate, surchargeRate, overrideCNYToBalanceRate, false)
}

// ComputeInvoiceFeeWithOptions computes exact decimal invoice totals, service fee in CNY,
// and user balance deduction without float drift.
//
// When includeFee is true and userRate > 0, the face value is grossed up via the tax-inclusive
// formula I = B / (1 - userRate/100), F = I - B, enforcing F >= I * upstreamRate / 100 so
// upstream fees charged on the larger face value never produce a merchant loss.
//
// When overrideCNYToBalanceRate == 0, each balance order converts its own fee share at its own
// credited ratio (Amount / PayAmount), while any bundled subscription order uses the highest
// balance-order ratio in the selection to prevent diluting subscription fees via low-rate orders.
func ComputeInvoiceFeeWithOptions(
	orders []InvoiceEligibleOrder,
	upstreamRate decimal.Decimal,
	surchargeRate decimal.Decimal,
	overrideCNYToBalanceRate decimal.Decimal,
	includeFee bool,
) (InvoiceFeeCalculation, error) {
	if len(orders) == 0 {
		return InvoiceFeeCalculation{}, nil
	}
	baseAmountCNY := decimal.Zero
	creditedTotal := decimal.Zero
	ratePayAmountCNY := decimal.Zero
	rateCreditedTotal := decimal.Zero
	subPayAmountCNY := decimal.Zero
	var (
		hasMaxBalRate bool
		maxBalAmt     decimal.Decimal
		maxBalPay     decimal.Decimal
	)
	for _, o := range orders {
		payCNY := o.PayAmount.Round(2)
		baseAmountCNY = baseAmountCNY.Add(payCNY)
		creditedTotal = creditedTotal.Add(o.Amount)
		// Only balance top-up orders (or legacy fixtures without OrderType) carry
		// a balance-unit Amount vs CNY PayAmount ratio. Subscription orders with
		// default SubscriptionUSDToCNYRate=0 store CNY in both Amount and PayAmount,
		// so mixing them into the auto rate inflates balance fees by ~7.15x.
		orderType := strings.TrimSpace(o.OrderType)
		if orderType == payment.OrderTypeBalance || orderType == "" {
			if overrideCNYToBalanceRate.LessThanOrEqual(decimal.Zero) &&
				(!payCNY.GreaterThan(decimal.Zero) || !o.Amount.GreaterThan(decimal.Zero)) {
				return InvoiceFeeCalculation{}, ErrInvoiceInvalidOrderRatio
			}
			ratePayAmountCNY = ratePayAmountCNY.Add(payCNY)
			rateCreditedTotal = rateCreditedTotal.Add(o.Amount)
			if payCNY.GreaterThan(decimal.Zero) && o.Amount.GreaterThan(decimal.Zero) {
				if !hasMaxBalRate || o.Amount.Mul(maxBalPay).GreaterThan(maxBalAmt.Mul(payCNY)) {
					maxBalAmt = o.Amount
					maxBalPay = payCNY
					hasMaxBalRate = true
				}
			}
		} else {
			subPayAmountCNY = subPayAmountCNY.Add(payCNY)
		}
	}
	userRate := upstreamRate.Add(surchargeRate)
	if userRate.IsNegative() {
		userRate = decimal.Zero
	}
	hundred := decimal.NewFromInt(100)

	var (
		invoiceAmountCNY    decimal.Decimal
		feeAmountCNY        decimal.Decimal
		effectiveIncludeFee bool
	)
	if includeFee && userRate.GreaterThan(decimal.Zero) {
		denom := hundred.Sub(userRate)
		if denom.LessThanOrEqual(decimal.Zero) {
			return InvoiceFeeCalculation{}, ErrInvoiceInvalidFeeRate
		}
		exactInvoice := baseAmountCNY.Mul(hundred).Div(denom)
		invoiceAmountCNY = exactInvoice.Round(2)
		feeAmountCNY = invoiceAmountCNY.Sub(baseAmountCNY).Round(2)
		// Zero-loss invariant: fee collected from user MUST cover upstream's fee on the grossed-up face value.
		if feeAmountCNY.LessThan(invoiceAmountCNY.Mul(upstreamRate).Div(hundred)) {
			invoiceAmountCNY = exactInvoice.RoundCeil(2)
			feeAmountCNY = invoiceAmountCNY.Sub(baseAmountCNY).Round(2)
		}
		effectiveIncludeFee = feeAmountCNY.GreaterThan(decimal.Zero)
		if !effectiveIncludeFee {
			invoiceAmountCNY = baseAmountCNY
		}
	} else {
		feeAmountCNY = baseAmountCNY.Mul(userRate).Div(hundred).Round(2)
		invoiceAmountCNY = baseAmountCNY
		effectiveIncludeFee = false
	}

	var (
		cnyToBalanceRate decimal.Decimal
		feeBalanceAmount decimal.Decimal
		usedOverride     bool
	)
	if overrideCNYToBalanceRate.GreaterThan(decimal.Zero) {
		usedOverride = true
		cnyToBalanceRate = overrideCNYToBalanceRate.Round(8)
		if cnyToBalanceRate.LessThanOrEqual(decimal.Zero) {
			return InvoiceFeeCalculation{}, ErrInvoiceInvalidOrderRatio
		}
		feeBalanceAmount = feeAmountCNY.Mul(overrideCNYToBalanceRate).Round(8)
	} else {
		if baseAmountCNY.LessThanOrEqual(decimal.Zero) || !hasMaxBalRate || ratePayAmountCNY.LessThanOrEqual(decimal.Zero) || rateCreditedTotal.LessThanOrEqual(decimal.Zero) {
			return InvoiceFeeCalculation{}, ErrInvoiceInvalidOrderRatio
		}
		// Balance orders convert at their exact per-order credited ratio:
		//   sum_i(feeCNY * (p_i / B) * (a_i / p_i)) = feeCNY * rateCreditedTotal / B.
		// Subscription orders (no balance-unit Amount ratio of their own) use the highest
		// balance-order ratio (maxBalAmt / maxBalPay) instead of a diluted weighted average.
		// Keeping exact integer/decimal numerator & denominator avoids intermediate division drift:
		//   effectiveNumerator = rateCreditedTotal * maxBalPay + subPayAmountCNY * maxBalAmt
		//   effectiveDenom     = baseAmountCNY * maxBalPay
		effectiveNumerator := rateCreditedTotal.Mul(maxBalPay).Add(subPayAmountCNY.Mul(maxBalAmt))
		effectiveDenom := baseAmountCNY.Mul(maxBalPay)
		if effectiveDenom.LessThanOrEqual(decimal.Zero) || effectiveNumerator.LessThanOrEqual(decimal.Zero) {
			return InvoiceFeeCalculation{}, ErrInvoiceInvalidOrderRatio
		}
		cnyToBalanceRate = effectiveNumerator.Div(effectiveDenom).Round(8)
		if cnyToBalanceRate.LessThanOrEqual(decimal.Zero) {
			return InvoiceFeeCalculation{}, ErrInvoiceInvalidOrderRatio
		}
		// Multiply before dividing so proportional ratios like 10 / 71.50 yield exact decimals.
		feeBalanceAmount = feeAmountCNY.Mul(effectiveNumerator).Div(effectiveDenom).Round(8)
	}
	if feeBalanceAmount.IsNegative() {
		feeBalanceAmount = decimal.Zero
	}

	return InvoiceFeeCalculation{
		OrderCount:          len(orders),
		BaseAmountCNY:       baseAmountCNY,
		InvoiceAmountCNY:    invoiceAmountCNY,
		CreditedAmountTotal: creditedTotal.Round(8),
		UpstreamFeeRate:     upstreamRate.Round(4),
		SurchargeFeeRate:    surchargeRate.Round(4),
		UserFeeRate:         userRate.Round(4),
		CNYToBalanceRate:    cnyToBalanceRate,
		FeeAmountCNY:        feeAmountCNY,
		FeeBalanceAmount:    feeBalanceAmount,
		UsedOverrideRate:    usedOverride,
		IncludeFee:          effectiveIncludeFee,
	}, nil
}

func isDomesticCNYChannelToken(token string) bool {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case payment.TypeAlipay, payment.TypeAlipayDirect, payment.TypeWxpay, payment.TypeWxpayDirect, payment.TypeEasyPay:
		return true
	default:
		return false
	}
}

// IsDomesticCNYPaymentChannel reports whether the payment channel is a domestic CNY-only channel
// (alipay/wxpay/easypay) for which a missing legacy provider_snapshot.currency safely implies CNY.
// Foreign/multi-currency providers (stripe, airwallex, etc.) or unknown channels return false
// so missing currency fails closed.
func IsDomesticCNYPaymentChannel(paymentType, providerKey string) bool {
	if !IsInvoiceEligiblePaymentChannel(paymentType, providerKey) {
		return false
	}
	pt := strings.ToLower(strings.TrimSpace(paymentType))
	pk := strings.ToLower(strings.TrimSpace(providerKey))
	if pt == "" && pk == "" {
		return false
	}
	if pk != "" && !isDomesticCNYChannelToken(pk) {
		return false
	}
	if pt != "" && !isDomesticCNYChannelToken(pt) {
		return false
	}
	return true
}

// InvoiceCurrencyFromSnapshotJSONForChannel extracts the payment currency from
// payment_orders.provider_snapshot. When currency is absent, it falls back to "CNY"
// strictly for domestic CNY channels (alipay/wxpay/easypay) and returns "" (fail-closed)
// for foreign or unknown channels.
func InvoiceCurrencyFromSnapshotJSONForChannel(raw []byte, paymentType, providerKey string) string {
	if len(raw) > 0 {
		var obj struct {
			Currency string `json:"currency"`
		}
		if json.Unmarshal(raw, &obj) == nil {
			cur := strings.ToUpper(strings.TrimSpace(obj.Currency))
			if cur != "" {
				return cur
			}
		}
	}
	if IsDomesticCNYPaymentChannel(paymentType, providerKey) {
		return payment.DefaultPaymentCurrency
	}
	return ""
}

// InvoiceCurrencyFromSnapshotJSON extracts an explicit payment currency from
// payment_orders.provider_snapshot without assuming CNY when channel context is unknown.
func InvoiceCurrencyFromSnapshotJSON(raw []byte) string {
	return InvoiceCurrencyFromSnapshotJSONForChannel(raw, "", "")
}
