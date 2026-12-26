package invoice

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	upstreaminvoice "github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/singleflight"
)

const invoiceOptionsCacheTTL = 5 * time.Minute

type cachedInvoiceOptions struct {
	rev         uint64
	fingerprint string
	options     *upstreaminvoice.OptionsResponse
	expiresAt   time.Time
}

func invoiceConfigFingerprint(baseURL, apiKey string) string {
	sum := sha256.Sum256([]byte(baseURL + "\x00" + apiKey))
	return hex.EncodeToString(sum[:])
}

// InvoiceService orchestrates user invoice applications, fee calculation & atomic balance
// charging/refunding, admin review, upstream Banknote Hub OpenAPI v2 calls, and webhooks.
type InvoiceService struct {
	repo          InvoiceRepository
	settingRepo   SettingRepository
	encryptionKey []byte
	client        *upstreaminvoice.Client
	hooks         RuntimeHooks

	configMu       sync.Mutex
	optionsRev     atomic.Uint64
	optionsMu      sync.RWMutex
	optionsCache   *cachedInvoiceOptions
	optionsLastKey string
	optionsSF      singleflight.Group

	allowPrivateForTest bool
}

// NewInvoiceService creates a new InvoiceService.
func NewInvoiceService(
	repo InvoiceRepository,
	settingRepo SettingRepository,
	encryptionKey payment.EncryptionKey,
) *InvoiceService {
	return &InvoiceService{
		repo:          repo,
		settingRepo:   settingRepo,
		encryptionKey: []byte(encryptionKey),
		client:        upstreaminvoice.NewClient(),
	}
}

// InvalidateOptionsCache bumps the config revision and clears the cached upstream /api/v1/options snapshot
// so in-flight fetches started under older credentials cannot repopulate the cache.
func (s *InvoiceService) InvalidateOptionsCache() {
	if s == nil {
		return
	}
	s.optionsRev.Add(1)
	s.optionsMu.Lock()
	prevKey := s.optionsLastKey
	s.optionsCache = nil
	s.optionsLastKey = ""
	s.optionsMu.Unlock()
	if prevKey != "" {
		s.optionsSF.Forget(prevKey)
	}
}

func (s *InvoiceService) ensureInvoiceTenantCohesion(ctx context.Context, userSubsiteID int64) error {
	tenantID := s.subsiteTenantID(ctx)
	if tenantID > 0 && normalizeSubsiteID(userSubsiteID) != tenantID {
		// White-label zero-trace isolation: never reveal subsite/main-site terminology to end users.
		return ErrInvoiceDisabled
	}
	return nil
}

func stripInvoiceSubsiteAttribution(req *InvoiceRequest) {
	if req == nil {
		return
	}
	req.SubsiteID = 0
	req.SubsiteName = ""
	req.SubsiteDomain = ""
}

func stripInvoiceSubsiteAttributionSlice(items []InvoiceRequest) {
	for i := range items {
		stripInvoiceSubsiteAttribution(&items[i])
	}
}

func redeemSnapshotSubsiteID(id *int64) int64 {
	if id == nil || *id <= 0 {
		return 0
	}
	return *id
}

func (s *InvoiceService) enrichAdminSubsiteAttribution(ctx context.Context, items ...*InvoiceRequest) {
	if s == nil || s.repo == nil || len(items) == 0 {
		return
	}
	enricher, ok := s.repo.(InvoiceSubsiteMetaEnricher)
	if !ok || enricher == nil {
		return
	}
	if err := enricher.EnrichSubsiteAttribution(ctx, items); err != nil {
		slog.Warn("invoice: failed to enrich admin subsite attribution", "error", logredact.RedactText(err.Error()))
	}
}

func (s *InvoiceService) requireEnabledConfig(ctx context.Context) (*invoiceResolvedConfig, error) {
	cfg, err := s.getResolvedConfig(ctx, true)
	if err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return nil, ErrInvoiceDisabled
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" || strings.TrimSpace(cfg.APIKey) == "" {
		return nil, ErrInvoiceNotConfigured
	}
	return cfg, nil
}

func (s *InvoiceService) requireUpstreamConfig(ctx context.Context) (*invoiceResolvedConfig, error) {
	cfg, err := s.getResolvedConfig(ctx, true)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" || strings.TrimSpace(cfg.APIKey) == "" {
		return nil, ErrInvoiceNotConfigured
	}
	return cfg, nil
}

func (s *InvoiceService) getUpstreamOptionsCached(ctx context.Context, cfg *invoiceResolvedConfig) (*upstreaminvoice.OptionsResponse, error) {
	if s == nil || s.client == nil {
		return nil, ErrInvoiceNotConfigured
	}
	fp := invoiceConfigFingerprint(cfg.APIBaseURL, cfg.APIKey)
	rev := s.optionsRev.Load()
	now := time.Now()
	s.optionsMu.RLock()
	cached := s.optionsCache
	s.optionsMu.RUnlock()
	if cached != nil && cached.fingerprint == fp && cached.options != nil && now.Before(cached.expiresAt) {
		return cached.options, nil
	}

	// Key singleflight strictly by exact (baseURL, apiKey) fingerprint so a paused request holding
	// an old key can never join or overwrite the cache entry for a newly rotated key.
	sfKey := "options:" + fp
	s.optionsMu.Lock()
	s.optionsLastKey = sfKey
	s.optionsMu.Unlock()
	val, err, _ := s.optionsSF.Do(sfKey, func() (any, error) {
		// Detach caller cancellation so one client aborting never cancels shared singleflight waiters.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		opts, fetchErr := s.client.GetOptions(fetchCtx, cfg.APIBaseURL, cfg.APIKey)
		if fetchErr != nil {
			return nil, fetchErr
		}
		// Only publish into cache if no configuration rotation occurred while this fetch was in flight.
		if s.optionsRev.Load() == rev {
			s.optionsMu.Lock()
			if s.optionsRev.Load() == rev {
				s.optionsCache = &cachedInvoiceOptions{
					rev:         rev,
					fingerprint: fp,
					options:     opts,
					expiresAt:   time.Now().Add(invoiceOptionsCacheTTL),
				}
			}
			s.optionsMu.Unlock()
		}
		return opts, nil
	})
	if err != nil {
		return nil, infraerrors.ServiceUnavailable("INVOICE_UPSTREAM_UNAVAILABLE", "failed to load invoice options from upstream").WithCause(err)
	}
	opts, ok := val.(*upstreaminvoice.OptionsResponse)
	if !ok || opts == nil {
		return nil, infraerrors.ServiceUnavailable("INVOICE_UPSTREAM_UNAVAILABLE", "empty invoice options from upstream")
	}
	return opts, nil
}

func filterOptionsByKnownRates(opts *upstreaminvoice.OptionsResponse, surcharge decimal.Decimal) (upstreamRates, userRates map[string]float64, taxRates map[string][]string) {
	upstreamRates = make(map[string]float64, len(opts.Rates))
	userRates = make(map[string]float64, len(opts.Rates))
	for k, v := range opts.Rates {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		upF, _ := v.Round(4).Float64()
		usrF, _ := v.Add(surcharge).Round(4).Float64()
		upstreamRates[key] = upF
		userRates[key] = usrF
	}

	taxRates = make(map[string][]string, len(opts.TaxRates))
	for combo, list := range opts.TaxRates {
		filtered := make([]string, 0, len(list))
		for _, tr := range list {
			tr = strings.TrimSpace(tr)
			if tr == "" {
				continue
			}
			if _, hasRate := opts.Rates[tr]; hasRate {
				filtered = append(filtered, tr)
			}
		}
		taxRates[combo] = filtered
	}
	return upstreamRates, userRates, taxRates
}

func normalizeAndValidateTaxSelection(opts *upstreaminvoice.OptionsResponse, category, seller, taxRate string) (string, string, string, decimal.Decimal, error) {
	category = strings.ToLower(strings.TrimSpace(category))
	if category == "" {
		category = upstreaminvoice.CategoryNormal
	}
	if category != upstreaminvoice.CategoryNormal && category != upstreaminvoice.CategorySpecial {
		return "", "", "", decimal.Zero, infraerrors.BadRequest("INVALID_INVOICE_CATEGORY", "category must be normal or special")
	}

	seller = strings.ToLower(strings.TrimSpace(seller))
	if seller == "" {
		seller = upstreaminvoice.SellerDefault
	}
	if seller != upstreaminvoice.SellerDefault && seller != upstreaminvoice.SellerTech {
		return "", "", "", decimal.Zero, infraerrors.BadRequest("INVALID_INVOICE_SELLER", "seller must be default or tech")
	}

	taxRate = strings.TrimSpace(taxRate)
	if taxRate == "" {
		if category == upstreaminvoice.CategorySpecial {
			return "", "", "", decimal.Zero, infraerrors.BadRequest("TAX_RATE_REQUIRED", "tax rate must be explicitly selected for special invoices")
		}
		taxRate = "EXEMPT"
	}

	comboKey := seller + "_" + category
	allowedList := opts.TaxRates[comboKey]
	allowed := false
	for _, candidate := range allowedList {
		if strings.EqualFold(strings.TrimSpace(candidate), taxRate) {
			taxRate = strings.TrimSpace(candidate)
			allowed = true
			break
		}
	}
	if !allowed {
		return "", "", "", decimal.Zero, infraerrors.BadRequest("TAX_RATE_NOT_ALLOWED", fmt.Sprintf("tax rate %q is not supported for %s", taxRate, comboKey))
	}

	upstreamRate, ok := opts.Rates[taxRate]
	if !ok || upstreamRate.IsNegative() {
		return "", "", "", decimal.Zero, infraerrors.BadRequest("TAX_RATE_UNSUPPORTED", fmt.Sprintf("no upstream fee rate configured for tax rate %q", taxRate))
	}
	return category, seller, taxRate, upstreamRate, nil
}

// normalizeInvoiceTaxID strips control characters and all Unicode/ASCII whitespace
// (e.g. spaces inserted while copying a tax ID), uppercases, and bounds to 64 runes.
func normalizeInvoiceTaxID(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	count := 0
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			continue
		}
		if count >= 64 {
			break
		}
		_, _ = b.WriteRune(r)
		count++
	}
	return strings.ToUpper(b.String())
}

// isValidInvoiceTaxID enforces statutory Chinese taxpayer identification lengths
// (15, 18, or 20 uppercase ASCII letters/digits), closing the UTF-8 byte-length bypass.
func isValidInvoiceTaxID(taxID string) bool {
	n := len(taxID)
	if n != 15 && n != 18 && n != 20 {
		return false
	}
	for i := 0; i < n; i++ {
		c := taxID[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

func isInvoiceAutoApproveEligible(cfg *invoiceResolvedConfig, req *InvoiceRequest, itemName string) bool {
	if cfg == nil || !cfg.Enabled || !cfg.AutoApproveEnabled {
		return false
	}
	if req == nil || req.Status != InvoiceStatusPendingReview {
		return false
	}
	// Critical-1 guardrail: ONLY real online CNY payment orders are eligible for auto-approval.
	// Any request containing redeem codes must go through manual admin verification.
	if len(req.RedeemItems) > 0 || len(req.Orders) == 0 {
		return false
	}
	// Tax & item safety guardrails: allow normal and special VAT e-invoices using the
	// configured default item name (special VAT requires a valid buyer tax ID); unknown
	// categories and custom items fall back to manual review.
	if req.Category != upstreaminvoice.CategoryNormal && req.Category != upstreaminvoice.CategorySpecial {
		return false
	}
	if req.Category == upstreaminvoice.CategorySpecial && strings.TrimSpace(req.BuyerTaxID) == "" {
		return false
	}
	if strings.TrimSpace(itemName) != strings.TrimSpace(cfg.DefaultItem) {
		return false
	}
	if req.BuyerTaxID != "" && !isValidInvoiceTaxID(req.BuyerTaxID) {
		return false
	}
	// Optional single-request face-value ceiling (0 = no extra limit).
	if cfg.AutoApproveMaxAmountCNY > 0 {
		maxAmt := decimal.NewFromFloat(cfg.AutoApproveMaxAmountCNY).Round(2)
		invAmt := decimal.NewFromFloat(req.InvoiceAmountCNY).Round(2)
		if invAmt.GreaterThan(maxAmt) {
			return false
		}
	}
	return true
}

func sanitizeInvoicePlainText(raw string, maxRunes int) string {
	var b strings.Builder
	trimmed := strings.TrimSpace(raw)
	b.Grow(len(trimmed))
	count := 0
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			continue
		}
		if count >= maxRunes {
			break
		}
		_, _ = b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func generateInvoiceNo() string {
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("INV%s%s", time.Now().UTC().Format("20060102150405"), strings.ToUpper(hex.EncodeToString(buf)))
}

// GetUserOptions returns invoice options, augmented user fee rates (+surcharge%), and available balance.
func (s *InvoiceService) GetUserOptions(ctx context.Context, userID int64) (*UserInvoiceOptionsResponse, error) {
	cfg, err := s.requireEnabledConfig(ctx)
	if err != nil {
		return nil, err
	}
	if s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	userBal, unsettled, userSubsiteID, err := s.repo.GetUserBalanceSnapshot(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureInvoiceTenantCohesion(ctx, userSubsiteID); err != nil {
		return nil, err
	}

	opts, err := s.getUpstreamOptionsCached(ctx, cfg)
	if err != nil {
		return nil, err
	}
	surchargeDec := decimal.NewFromFloat(cfg.FeeSurchargePercent)
	upRates, usrRates, taxRates := filterOptionsByKnownRates(opts, surchargeDec)

	avail := userBal.Sub(unsettled).Truncate(8)
	if avail.IsNegative() {
		avail = decimal.Zero
	}
	availF, _ := avail.Float64()
	userBalF, _ := userBal.Float64()
	unsettledF, _ := unsettled.Float64()

	return &UserInvoiceOptionsResponse{
		Enabled:          true,
		UpstreamRates:    upRates,
		UserRates:        usrRates,
		TaxRates:         taxRates,
		SurchargePercent: cfg.FeeSurchargePercent,
		CNYToBalanceRate: cfg.CNYToBalanceRate,
		DefaultItem:      cfg.DefaultItem,
		MinAmountCNY:     cfg.MinAmountCNY,
		ProcessingDays:   opts.ProcessingDays,
		AvailableBalance: availF,
		UserBalance:      userBalF,
		UnsettledBalance: unsettledF,
	}, nil
}

// PreviewInvoice computes the exact server-side merged invoice amount and balance fee deduction.
func (s *InvoiceService) PreviewInvoice(ctx context.Context, userID int64, req InvoicePreviewRequest) (*InvoicePreviewResponse, error) {
	cfg, err := s.requireEnabledConfig(ctx)
	if err != nil {
		return nil, err
	}
	if s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	orderIDs, redeemIDs, err := normalizeValidatedInvoiceSelection(req.PaymentOrderIDs, req.RedeemCodeIDs)
	if err != nil {
		return nil, err
	}

	userBal, unsettled, userSubsiteID, err := s.repo.GetUserBalanceSnapshot(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureInvoiceTenantCohesion(ctx, userSubsiteID); err != nil {
		return nil, err
	}

	opts, err := s.getUpstreamOptionsCached(ctx, cfg)
	if err != nil {
		return nil, err
	}
	_, _, _, upstreamRate, err := normalizeAndValidateTaxSelection(opts, req.Category, req.Seller, req.TaxRate)
	if err != nil {
		return nil, err
	}

	var orders []InvoiceEligibleOrder
	if len(orderIDs) > 0 {
		orders, err = s.repo.GetOrdersForInvoicePreview(ctx, userID, orderIDs)
		if err != nil {
			return nil, err
		}
		if len(orders) != len(orderIDs) {
			return nil, infraerrors.BadRequest("ORDER_NOT_FOUND", "one or more selected orders do not exist")
		}
	}

	minOneCent := decimal.RequireFromString("0.01")
	normUserSubsiteID := normalizeSubsiteID(userSubsiteID)
	for _, o := range orders {
		if normalizeSubsiteID(o.SubsiteID) != normUserSubsiteID {
			return nil, ErrInvoiceDisabled
		}
		if o.ActiveInvoiceID > 0 {
			return nil, ErrInvoiceOrderAlreadyUsed
		}
		if o.Status != OrderStatusCompleted {
			return nil, infraerrors.BadRequest("ORDER_NOT_COMPLETED", "only completed orders are eligible for invoicing")
		}
		if !o.RefundAmount.IsZero() || o.OnlineClawedBack.IsPositive() {
			return nil, infraerrors.BadRequest("ORDER_REFUNDED", "refunded orders are not eligible for invoicing")
		}
		if o.HasUnresolvedRefundAudit {
			return nil, infraerrors.Conflict("ORDER_REFUND_PENDING", "order has an unresolved refund and is not eligible for invoicing")
		}
		if o.OrderType != payment.OrderTypeBalance && o.OrderType != payment.OrderTypeSubscription {
			return nil, infraerrors.BadRequest("ORDER_TYPE_UNSUPPORTED", "selected order type is not eligible for invoicing")
		}
		if o.Currency != payment.DefaultPaymentCurrency || !IsInvoiceEligiblePaymentChannel(o.PaymentType, o.ProviderKey) {
			return nil, infraerrors.BadRequest("ORDER_CURRENCY_UNSUPPORTED", "only CNY payment orders are eligible for invoicing")
		}
		if o.PayAmount.Round(2).LessThan(minOneCent) {
			return nil, infraerrors.BadRequest("ORDER_AMOUNT_TOO_SMALL", "order payment amount must be at least 0.01 CNY")
		}
	}

	var redeemOrders []InvoiceEligibleOrder
	if len(redeemIDs) > 0 {
		redeemCodes, rErr := s.repo.GetRedeemCodesForInvoicePreview(ctx, userID, redeemIDs)
		if rErr != nil {
			return nil, rErr
		}
		if len(redeemCodes) != len(redeemIDs) {
			return nil, infraerrors.BadRequest("ORDER_NOT_FOUND", "one or more selected recharge records do not exist")
		}
		rate, rateErr := s.resolveRedeemBalanceRate(ctx, &cfg.InvoiceConfig)
		if rateErr != nil {
			return nil, rateErr
		}
		redeemOrders = make([]InvoiceEligibleOrder, 0, len(redeemCodes))
		for _, rc := range redeemCodes {
			payCNY, vErr := ValidateRedeemCodeForInvoice(userID, normUserSubsiteID, rc, rate, true)
			if vErr != nil {
				return nil, vErr
			}
			redeemOrders = append(redeemOrders, InvoiceEligibleOrder{
				ID:         rc.ID,
				UserID:     rc.UserID,
				OutTradeNo: rc.CodeDisplay,
				OrderType:  payment.OrderTypeBalance,
				Amount:     rc.Value,
				PayAmount:  payCNY,
			})
		}
	}

	allItems := make([]InvoiceEligibleOrder, 0, len(orders)+len(redeemOrders))
	allItems = append(allItems, orders...)
	allItems = append(allItems, redeemOrders...)

	calc, err := ComputeInvoiceFeeWithOptions(
		allItems,
		upstreamRate,
		decimal.NewFromFloat(cfg.FeeSurchargePercent),
		decimal.NewFromFloat(cfg.CNYToBalanceRate),
		req.IncludeFee,
	)
	if err != nil {
		return nil, err
	}
	minAmount := decimal.NewFromFloat(cfg.MinAmountCNY)
	if minAmount.LessThan(minOneCent) {
		minAmount = minOneCent
	}
	if calc.InvoiceAmountCNY.LessThan(minAmount) {
		return nil, infraerrors.BadRequest("INVOICE_AMOUNT_BELOW_MIN", fmt.Sprintf("merged invoice amount must be at least %s CNY", minAmount.StringFixed(2)))
	}
	maxAmount := decimal.RequireFromString("9999999999.99")
	if calc.InvoiceAmountCNY.GreaterThan(maxAmount) {
		return nil, infraerrors.BadRequest("INVOICE_AMOUNT_EXCEEDS_MAX", "merged invoice amount exceeds maximum allowed limit")
	}

	avail := userBal.Sub(unsettled).Truncate(8)
	if avail.IsNegative() {
		avail = decimal.Zero
	}
	remaining := avail.Sub(calc.FeeBalanceAmount).Truncate(8)
	sufficient := !avail.LessThan(calc.FeeBalanceAmount) && !userBal.LessThan(calc.FeeBalanceAmount)

	baseAmtF, _ := calc.BaseAmountCNY.Float64()
	invAmtF, _ := calc.InvoiceAmountCNY.Float64()
	credTotF, _ := calc.CreditedAmountTotal.Float64()
	upRateF, _ := calc.UpstreamFeeRate.Float64()
	surRateF, _ := calc.SurchargeFeeRate.Float64()
	usrRateF, _ := calc.UserFeeRate.Float64()
	convRateF, _ := calc.CNYToBalanceRate.Float64()
	feeCNYF, _ := calc.FeeAmountCNY.Float64()
	feeBalF, _ := calc.FeeBalanceAmount.Float64()
	userBalF, _ := userBal.Float64()
	unsettledF, _ := unsettled.Float64()
	availF, _ := avail.Float64()
	remainingF, _ := remaining.Float64()

	return &InvoicePreviewResponse{
		OrderCount:          calc.OrderCount,
		BaseAmountCNY:       baseAmtF,
		InvoiceAmountCNY:    invAmtF,
		CreditedAmountTotal: credTotF,
		IncludeFee:          calc.IncludeFee,
		UpstreamFeeRate:     upRateF,
		SurchargeFeeRate:    surRateF,
		UserFeeRate:         usrRateF,
		CNYToBalanceRate:    convRateF,
		UsedOverrideRate:    calc.UsedOverrideRate,
		FeeAmountCNY:        feeCNYF,
		FeeBalanceAmount:    feeBalF,
		UserBalance:         userBalF,
		UnsettledBalance:    unsettledF,
		AvailableBalance:    availF,
		RemainingBalance:    remainingF,
		SufficientBalance:   sufficient,
	}, nil
}

func normalizeValidatedIDList(ids []int64, errMsg string) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, infraerrors.BadRequest("INVALID_ORDER_SELECTION", errMsg)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func normalizeValidatedInvoiceSelection(paymentOrderIDs, redeemCodeIDs []int64) ([]int64, []int64, error) {
	orderIDs, err := normalizeValidatedIDList(paymentOrderIDs, "order IDs must be positive integers")
	if err != nil {
		return nil, nil, err
	}
	redeemIDs, err := normalizeValidatedIDList(redeemCodeIDs, "redeem code IDs must be positive integers")
	if err != nil {
		return nil, nil, err
	}
	total := len(orderIDs) + len(redeemIDs)
	if total == 0 || total > MaxOrdersPerInvoiceRequest {
		return nil, nil, infraerrors.BadRequest("INVALID_ORDER_SELECTION", "select between 1 and 100 orders or recharge records")
	}
	return orderIDs, redeemIDs, nil
}

func detachInvoicePersistContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return context.WithTimeout(context.WithoutCancel(ctx), timeout)
}

// SubmitInvoiceRequest validates the application, atomically locks orders/redeem records & deducts balance fee,
// and persists the request in PENDING_REVIEW awaiting administrator approval.
func (s *InvoiceService) SubmitInvoiceRequest(ctx context.Context, userID int64, input SubmitInvoiceRequestInput) (*InvoiceRequest, bool, error) {
	cfg, err := s.requireEnabledConfig(ctx)
	if err != nil {
		return nil, false, err
	}
	if s.repo == nil {
		return nil, false, ErrServiceUnavailable
	}
	orderIDs, redeemIDs, err := normalizeValidatedInvoiceSelection(input.PaymentOrderIDs, input.RedeemCodeIDs)
	if err != nil {
		return nil, false, err
	}
	input.PaymentOrderIDs = orderIDs
	input.RedeemCodeIDs = redeemIDs

	buyerName := sanitizeInvoicePlainText(input.BuyerName, 200)
	if buyerName == "" {
		return nil, false, infraerrors.BadRequest("BUYER_NAME_REQUIRED", "buyer name is required")
	}
	buyerTaxID := normalizeInvoiceTaxID(input.BuyerTaxID)
	itemName := sanitizeInvoicePlainText(input.ItemName, 200)
	itemNameOmitted := itemName == ""
	if itemNameOmitted {
		itemName = cfg.DefaultItem
	}
	spec := sanitizeInvoicePlainText(input.Specification, 200)
	unit := sanitizeInvoicePlainText(input.Unit, 64)
	remark := sanitizeInvoicePlainText(input.Remark, 500)
	idempKey := sanitizeInvoicePlainText(input.IdempotencyKey, 128)

	// Enforce tenant cohesion before exposing any stored request or fetching upstream /options.
	_, _, userSubsiteID, snapErr := s.repo.GetUserBalanceSnapshot(ctx, userID)
	if snapErr != nil {
		return nil, false, snapErr
	}
	if err := s.ensureInvoiceTenantCohesion(ctx, userSubsiteID); err != nil {
		return nil, false, err
	}

	// Fast-path idempotent replay lookup BEFORE fetching upstream /options so retries succeed
	// even if upstream is momentarily unreachable after the original commit.
	if idempKey != "" {
		existing, idempErr := s.repo.GetByUserAndIdempotencyKey(ctx, userID, idempKey)
		if idempErr != nil {
			return nil, false, idempErr
		}
		if existing != nil {
			normCat := strings.ToLower(strings.TrimSpace(input.Category))
			if normCat == "" {
				normCat = upstreaminvoice.CategoryNormal
			}
			normSeller := strings.ToLower(strings.TrimSpace(input.Seller))
			if normSeller == "" {
				normSeller = upstreaminvoice.SellerDefault
			}
			normTaxRate := strings.TrimSpace(input.TaxRate)
			if normTaxRate == "" && normCat == upstreaminvoice.CategoryNormal {
				normTaxRate = "EXEMPT"
			}
			if !SameInvoiceIdempotencyPayloadItemsWithOptions(existing, orderIDs, redeemIDs, buyerName, buyerTaxID, normCat, normSeller, normTaxRate, itemName, itemNameOmitted, spec, unit, remark, input.IncludeFee) {
				return nil, false, ErrInvoiceIdempConflict
			}
			existing.PopulateDerivedFeeInclusion()
			stripInvoiceSubsiteAttribution(existing)
			return existing, true, nil
		}
	}

	opts, err := s.getUpstreamOptionsCached(ctx, cfg)
	if err != nil {
		return nil, false, err
	}
	category, seller, taxRate, upstreamRate, err := normalizeAndValidateTaxSelection(opts, input.Category, input.Seller, input.TaxRate)
	if err != nil {
		return nil, false, err
	}
	if category == upstreaminvoice.CategorySpecial && buyerTaxID == "" {
		return nil, false, infraerrors.BadRequest("BUYER_TAX_ID_REQUIRED", "buyer tax ID is required for special VAT invoices")
	}
	if buyerTaxID != "" && !isValidInvoiceTaxID(buyerTaxID) {
		return nil, false, infraerrors.BadRequest("BUYER_TAX_ID_INVALID", "buyer tax ID must be 15, 18, or 20 uppercase ASCII letters or digits")
	}

	var redeemRate RedeemInvoiceBalanceRate
	if len(input.RedeemCodeIDs) > 0 {
		redeemRate, err = s.resolveRedeemBalanceRate(ctx, &cfg.InvoiceConfig)
		if err != nil {
			return nil, false, err
		}
	}

	req, balanceDelta, replay, err := s.repo.CreateInvoiceRequestAtomic(ctx, CreateInvoiceRequestAtomicInput{
		InvoiceNo:           generateInvoiceNo(),
		UserID:              userID,
		RequestSubsiteID:    s.subsiteTenantID(ctx),
		IdempotencyKey:      idempKey,
		PaymentOrderIDs:     input.PaymentOrderIDs,
		RedeemCodeIDs:       input.RedeemCodeIDs,
		RedeemBalancePerCNY: redeemRate.BalancePerCNY,
		RedeemCNYPerBalance: redeemRate.CNYPerBalance,
		UpstreamFeeRate:     upstreamRate,
		SurchargeFeeRate:    decimal.NewFromFloat(cfg.FeeSurchargePercent),
		OverrideCNYRate:     decimal.NewFromFloat(cfg.CNYToBalanceRate),
		MinAmountCNY:        decimal.NewFromFloat(cfg.MinAmountCNY),
		BuyerName:           buyerName,
		BuyerTaxID:          buyerTaxID,
		Category:            category,
		Seller:              seller,
		TaxRate:             taxRate,
		ItemName:            itemName,
		ItemNameOmitted:     itemNameOmitted,
		Specification:       spec,
		Unit:                unit,
		Remark:              remark,
		IncludeFee:          input.IncludeFee,
	})
	if err != nil {
		return nil, false, err
	}

	if !replay && balanceDelta != 0 {
		s.notifyCommittedBalanceChange(ctx, userID, "invoice-fee", balanceDelta)
	}

	// Auto-approve strictly AFTER the creation transaction commits (never perform HTTP inside PG tx),
	// only for newly created requests (never idempotent replays) when all risk guardrails pass.
	if !replay && len(input.RedeemCodeIDs) == 0 && isInvoiceAutoApproveEligible(cfg, req, itemName) {
		req = s.tryAutoApproveSubmittedInvoice(ctx, req)
	}

	req.PopulateDerivedFeeInclusion()
	stripInvoiceSubsiteAttribution(req)
	return req, replay, nil
}

func (s *InvoiceService) notifyCommittedBalanceChange(ctx context.Context, userID int64, prefix string, delta float64) {
	if s == nil || userID <= 0 || delta == 0 {
		return
	}
	if s.hooks.OnCommittedBalanceChange != nil {
		s.hooks.OnCommittedBalanceChange(ctx, userID, prefix, delta)
	}
}

// ListMyInvoices returns paginated invoice requests for the authenticated user.
func (s *InvoiceService) ListMyInvoices(ctx context.Context, userID int64, params InvoiceListParams) (*InvoiceListResult, error) {
	if _, err := s.requireEnabledConfig(ctx); err != nil {
		return nil, err
	}
	if s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	_, _, userSubsiteID, err := s.repo.GetUserBalanceSnapshot(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureInvoiceTenantCohesion(ctx, userSubsiteID); err != nil {
		return nil, err
	}
	params.UserID = userID
	params.Source = ""
	params.SubsiteID = 0
	params.IncludeSubsiteMeta = false
	res, err := s.repo.List(ctx, params)
	if err != nil {
		return nil, err
	}
	if res != nil {
		stripInvoiceSubsiteAttributionSlice(res.Items)
	}
	return res, nil
}

// GetMyInvoice returns a single invoice request owned by the authenticated user.
func (s *InvoiceService) GetMyInvoice(ctx context.Context, userID, id int64) (*InvoiceRequest, error) {
	if _, err := s.requireEnabledConfig(ctx); err != nil {
		return nil, err
	}
	if s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	_, _, userSubsiteID, err := s.repo.GetUserBalanceSnapshot(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureInvoiceTenantCohesion(ctx, userSubsiteID); err != nil {
		return nil, err
	}
	req, err := s.repo.GetByUserAndID(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	stripInvoiceSubsiteAttribution(req)
	return req, nil
}

// SyncMyInvoice lets the owning user refresh the upstream status of a submitted invoice.
func (s *InvoiceService) SyncMyInvoice(ctx context.Context, userID, id int64) (*InvoiceRequest, error) {
	cfg, err := s.requireEnabledConfig(ctx)
	if err != nil {
		return nil, err
	}
	if s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	_, _, userSubsiteID, err := s.repo.GetUserBalanceSnapshot(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureInvoiceTenantCohesion(ctx, userSubsiteID); err != nil {
		return nil, err
	}
	req, err := s.repo.GetByUserAndID(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if req.Status == InvoiceStatusPendingReview {
		stripInvoiceSubsiteAttribution(req)
		return req, nil
	}
	updated, err := s.syncInvoiceWithConfig(ctx, cfg, req)
	if err != nil {
		return nil, err
	}
	stripInvoiceSubsiteAttribution(updated)
	return updated, nil
}

// DownloadInvoice proxies the invoice PDF or original attachment from upstream without exposing credentials.
func (s *InvoiceService) DownloadInvoice(ctx context.Context, userID int64, isAdmin bool, id int64, format string) (*upstreaminvoice.DownloadResult, *InvoiceRequest, error) {
	var (
		cfg *invoiceResolvedConfig
		req *InvoiceRequest
		err error
	)
	if isAdmin {
		cfg, err = s.requireUpstreamConfig(ctx)
		if err != nil {
			return nil, nil, err
		}
		req, err = s.repo.GetByID(ctx, id)
	} else {
		cfg, err = s.requireEnabledConfig(ctx)
		if err != nil {
			return nil, nil, err
		}
		if s.repo == nil {
			return nil, nil, ErrServiceUnavailable
		}
		_, _, userSubsiteID, uErr := s.repo.GetUserBalanceSnapshot(ctx, userID)
		if uErr != nil {
			return nil, nil, uErr
		}
		if cErr := s.ensureInvoiceTenantCohesion(ctx, userSubsiteID); cErr != nil {
			return nil, nil, cErr
		}
		req, err = s.repo.GetByUserAndID(ctx, userID, id)
		if err == nil {
			stripInvoiceSubsiteAttribution(req)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	if req.Status != InvoiceStatusCompleted || !req.Downloadable || req.RedFlushStatus == InvoiceRedFlushCompleted {
		return nil, nil, infraerrors.Conflict("INVOICE_NOT_DOWNLOADABLE", "invoice file is not currently downloadable")
	}
	dl, err := s.client.DownloadInvoice(ctx, cfg.APIBaseURL, cfg.APIKey, req.InvoiceNo, format)
	if err != nil {
		var ue *upstreaminvoice.UpstreamError
		if errors.As(err, &ue) && ue.Code == "pdf_unavailable" {
			return nil, nil, infraerrors.Conflict("PDF_UNAVAILABLE", "PDF is currently unavailable; try downloading the original file")
		}
		return nil, nil, infraerrors.ServiceUnavailable("INVOICE_DOWNLOAD_FAILED", "failed to download invoice file from upstream").WithCause(err)
	}
	return dl, req, nil
}

// ListAdminInvoices lists all invoice requests (main-site and subsite) for super-admin review.
func (s *InvoiceService) ListAdminInvoices(ctx context.Context, params InvoiceListParams) (*InvoiceListResult, error) {
	params.IncludeSubsiteMeta = true
	return s.repo.List(ctx, params)
}

// GetAdminInvoice fetches a single invoice request with linked orders and subsite attribution for admin inspection.
func (s *InvoiceService) GetAdminInvoice(ctx context.Context, id int64) (*InvoiceRequest, error) {
	req, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	s.enrichAdminSubsiteAttribution(ctx, req)
	return req, nil
}

var errAutoApproveSkipped = errors.New("invoice auto-approve skipped")

func buildUpstreamCreateInvoiceRequest(claimed *InvoiceRequest) upstreaminvoice.CreateInvoiceRequest {
	return upstreaminvoice.CreateInvoiceRequest{
		OrderID: claimed.InvoiceNo,
		Buyer: upstreaminvoice.Buyer{
			Name:  claimed.BuyerName,
			TaxID: normalizeInvoiceTaxID(claimed.BuyerTaxID),
		},
		Amount:        decimal.NewFromFloat(claimed.InvoiceAmountCNY).Round(2).StringFixed(2),
		Item:          claimed.ItemName,
		Category:      claimed.Category,
		Seller:        claimed.Seller,
		TaxRate:       claimed.TaxRate,
		Specification: claimed.Specification,
		Unit:          claimed.Unit,
		Remark:        claimed.Remark,
	}
}

// tryAutoApproveSubmittedInvoice attempts to claim and submit a newly created invoice request
// to the upstream Banknote Hub with reviewed_by=NULL strictly outside the creation DB transaction.
// It NEVER returns an error to the caller: deterministic rejections revert to PENDING_REVIEW,
// uncertain/timeout errors transition to UNKNOWN, and the persisted request is returned with HTTP 200
// so clients never blindly retry after balance deduction and order locking have committed.
func (s *InvoiceService) tryAutoApproveSubmittedInvoice(ctx context.Context, created *InvoiceRequest) *InvoiceRequest {
	if s == nil || s.repo == nil || s.client == nil || created == nil {
		return created
	}
	var (
		cfg     *invoiceResolvedConfig
		claimed *InvoiceRequest
	)
	s.configMu.Lock()
	claimErr := s.withConfigLockTx(ctx, func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error {
		vals, err := txRepo.GetSettingsMapTx(txCtx, invoiceConfigSettingKeys)
		if err != nil {
			return fmt.Errorf("load invoice config: %w", err)
		}
		resolved, err := parseResolvedInvoiceConfig(vals, s.encryptionKey, true)
		if err != nil {
			return err
		}
		if strings.TrimSpace(resolved.APIBaseURL) == "" || strings.TrimSpace(resolved.APIKey) == "" {
			return errAutoApproveSkipped
		}
		// Re-check all guardrails against lock-consistent settings to close any TOCTOU window.
		if !isInvoiceAutoApproveEligible(resolved, created, created.ItemName) {
			return errAutoApproveSkipped
		}
		cfg = resolved
		var claimErr error
		claimed, _, claimErr = txRepo.ClaimForApproveSubmitTx(txCtx, created.ID, 0, false)
		return claimErr
	})
	s.configMu.Unlock()
	if claimErr != nil {
		if !errors.Is(claimErr, errAutoApproveSkipped) {
			slog.Warn("invoice: auto-approve claim skipped; keeping request in PENDING_REVIEW",
				"audit", true,
				"auto_approved", false,
				"invoice_id", created.ID,
				"invoice_no", created.InvoiceNo,
				"user_id", created.UserID,
				"error", logredact.RedactText(claimErr.Error()),
			)
		}
		return created
	}

	snap, err := s.client.CreateInvoice(ctx, cfg.APIBaseURL, cfg.APIKey, buildUpstreamCreateInvoiceRequest(claimed))
	persistCtx, cancelPersist := detachInvoicePersistContext(ctx, 15*time.Second)
	defer cancelPersist()
	if err != nil {
		var ue *upstreaminvoice.UpstreamError
		if errors.As(err, &ue) && ue.IsDefiniteRejection() {
			reverted, revErr := s.repo.RevertSubmittingToPendingReview(persistCtx, claimed.ID, claimed.UpdatedAt, ue.Error())
			if revErr != nil {
				slog.Error("invoice: auto-approve revert submitting to pending review failed",
					"invoice_id", claimed.ID,
					"invoice_no", claimed.InvoiceNo,
					"error", logredact.RedactText(revErr.Error()),
				)
			}
			slog.Warn("invoice: auto-approve deterministically rejected by upstream; reverted to PENDING_REVIEW",
				"audit", true,
				"auto_approved", false,
				"invoice_id", claimed.ID,
				"invoice_no", claimed.InvoiceNo,
				"user_id", claimed.UserID,
				"upstream_code", ue.Code,
				"status_code", ue.StatusCode,
			)
			if reverted != nil {
				return reverted
			}
			if reloaded, gErr := s.repo.GetByUserAndID(persistCtx, claimed.UserID, claimed.ID); gErr == nil && reloaded != nil {
				return reloaded
			}
			return claimed
		}

		unk, unkErr := s.repo.MarkSubmittingUnknown(persistCtx, claimed.ID, &claimed.UpdatedAt, err.Error())
		if unkErr != nil {
			slog.Error("invoice: auto-approve mark submitting unknown failed",
				"invoice_id", claimed.ID,
				"invoice_no", claimed.InvoiceNo,
				"error", logredact.RedactText(unkErr.Error()),
			)
		}
		slog.Warn("invoice: auto-approve upstream outcome uncertain; marked UNKNOWN",
			"audit", true,
			"auto_approved", true,
			"invoice_id", claimed.ID,
			"invoice_no", claimed.InvoiceNo,
			"user_id", claimed.UserID,
			"error", logredact.RedactText(err.Error()),
		)
		if unk != nil {
			return unk
		}
		if reloaded, gErr := s.repo.GetByUserAndID(persistCtx, claimed.UserID, claimed.ID); gErr == nil && reloaded != nil {
			return reloaded
		}
		return claimed
	}

	updated, applyErr := s.applyUpstreamSnapshot(persistCtx, claimed.ID, claimed.InvoiceNo, snap, true, "", "", 0, "")
	if applyErr != nil {
		slog.Error("invoice: auto-approve upstream accepted but snapshot persistence failed",
			"audit", true,
			"auto_approved", true,
			"invoice_id", claimed.ID,
			"invoice_no", claimed.InvoiceNo,
			"user_id", claimed.UserID,
			"error", logredact.RedactText(applyErr.Error()),
		)
		if reloaded, gErr := s.repo.GetByUserAndID(persistCtx, claimed.UserID, claimed.ID); gErr == nil && reloaded != nil {
			return reloaded
		}
		return claimed
	}

	slog.Info("invoice request auto-approved and submitted upstream",
		"audit", true,
		"auto_approved", true,
		"invoice_id", updated.ID,
		"invoice_no", updated.InvoiceNo,
		"user_id", updated.UserID,
		"invoice_amount_cny", updated.InvoiceAmountCNY,
		"status", updated.Status,
		"upstream_invoice_id", updated.UpstreamInvoiceID,
	)
	return updated
}

// ApproveInvoiceRequest atomically transitions PENDING_REVIEW (or UNKNOWN retry) -> SUBMITTING
// and submits the invoice request to the upstream OpenAPI v2 service using the persisted InvoiceNo.
func (s *InvoiceService) ApproveInvoiceRequest(ctx context.Context, adminID, id int64) (*InvoiceRequest, error) {
	var (
		cfg         *invoiceResolvedConfig
		claimed     *InvoiceRequest
		fromUnknown bool
	)
	// Serialize upstream config read + SUBMITTING claim with UpdateConfig so a concurrent
	// credential/origin change can never slip between config load and claim commit.
	// Use a single DB transaction (WithConfigLockTx) to avoid nested pool connections.
	s.configMu.Lock()
	claimErr := s.withConfigLockTx(ctx, func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error {
		vals, err := txRepo.GetSettingsMapTx(txCtx, invoiceConfigSettingKeys)
		if err != nil {
			return fmt.Errorf("load invoice config: %w", err)
		}
		resolved, err := parseResolvedInvoiceConfig(vals, s.encryptionKey, true)
		if err != nil {
			return err
		}
		if strings.TrimSpace(resolved.APIBaseURL) == "" || strings.TrimSpace(resolved.APIKey) == "" {
			return ErrInvoiceNotConfigured
		}
		cfg = resolved
		claimed, fromUnknown, err = txRepo.ClaimForApproveSubmitTx(txCtx, id, adminID, true)
		return err
	})
	s.configMu.Unlock()
	if claimErr != nil {
		return nil, claimErr
	}

	snap, err := s.client.CreateInvoice(ctx, cfg.APIBaseURL, cfg.APIKey, buildUpstreamCreateInvoiceRequest(claimed))
	persistCtx, cancelPersist := detachInvoicePersistContext(ctx, 15*time.Second)
	defer cancelPersist()
	if err != nil {
		var ue *upstreaminvoice.UpstreamError
		// Only revert to PENDING_REVIEW if this was the very first submission attempt (never UNKNOWN before).
		// Retrying an UNKNOWN request that hits a rejection must stay UNKNOWN because the earlier attempt
		// could already have been accepted upstream and must be reconciled via Sync, never locally refunded.
		// Pass claimed.UpdatedAt so a delayed rejection can never revert a newer claim.
		if !fromUnknown && errors.As(err, &ue) && ue.IsDefiniteRejection() {
			if _, revErr := s.repo.RevertSubmittingToPendingReview(persistCtx, claimed.ID, claimed.UpdatedAt, ue.Error()); revErr != nil {
				slog.Error("invoice: revert submitting to pending review failed", "id", claimed.ID, "error", revErr)
			}
			return nil, infraerrors.Conflict("INVOICE_UPSTREAM_REJECTED", ue.Message).WithCause(ue)
		}
		if _, unkErr := s.repo.MarkSubmittingUnknown(persistCtx, claimed.ID, &claimed.UpdatedAt, err.Error()); unkErr != nil {
			slog.Error("invoice: mark submitting unknown failed", "id", claimed.ID, "error", unkErr)
		}
		return nil, infraerrors.ServiceUnavailable("INVOICE_UPSTREAM_UNCERTAIN", "upstream submission outcome is uncertain; use Sync before retrying").WithCause(err)
	}

	updated, err := s.applyUpstreamSnapshot(persistCtx, claimed.ID, claimed.InvoiceNo, snap, true, "", "", 0, "")
	if err != nil {
		return nil, err
	}
	s.enrichAdminSubsiteAttribution(persistCtx, updated)
	return updated, nil
}

// RejectInvoiceRequest rejects a PENDING_REVIEW request, refunds the user's balance fee atomically,
// and releases the linked orders so the user can re-apply.
func (s *InvoiceService) RejectInvoiceRequest(ctx context.Context, adminID, id int64, reason string) (*InvoiceRequest, error) {
	sanitized := sanitizeInvoicePlainText(reason, 500)
	req, refundDelta, err := s.repo.RejectPendingRequestAtomic(ctx, id, adminID, sanitized)
	if err != nil {
		return nil, err
	}
	if refundDelta > 0 {
		s.notifyCommittedBalanceChange(ctx, req.UserID, "invoice-fee-refund", refundDelta)
	}
	s.enrichAdminSubsiteAttribution(ctx, req)
	return req, nil
}

// SyncAdminInvoice actively refreshes an upstream-submitted invoice request.
func (s *InvoiceService) SyncAdminInvoice(ctx context.Context, id int64) (*InvoiceRequest, error) {
	cfg, err := s.requireUpstreamConfig(ctx)
	if err != nil {
		return nil, err
	}
	req, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if req.Status == InvoiceStatusPendingReview {
		s.enrichAdminSubsiteAttribution(ctx, req)
		return req, nil
	}
	updated, err := s.syncInvoiceWithConfig(ctx, cfg, req)
	if err != nil {
		return nil, err
	}
	s.enrichAdminSubsiteAttribution(ctx, updated)
	return updated, nil
}

func (s *InvoiceService) syncInvoiceWithConfig(ctx context.Context, cfg *invoiceResolvedConfig, req *InvoiceRequest) (*InvoiceRequest, error) {
	snap, err := s.client.SyncInvoice(ctx, cfg.APIBaseURL, cfg.APIKey, req.InvoiceNo)
	if err != nil {
		var ue *upstreaminvoice.UpstreamError
		if errors.As(err, &ue) && ue.StatusCode == http.StatusConflict {
			// Per OpenAPI v2: QUEUED or actively processing invoices return 409 on /sync; fall back to GET snapshot.
			snap, err = s.client.GetInvoice(ctx, cfg.APIBaseURL, cfg.APIKey, req.InvoiceNo)
		}
	}
	if err != nil {
		var ue *upstreaminvoice.UpstreamError
		// Recovery path for an UNKNOWN request with no upstream_invoice_id:
		// double-verify via GET /invoices/{order_id} that upstream truly has no record (404),
		// then atomically revert UNKNOWN -> PENDING_REVIEW (CAS on updated_at) so operators
		// can retry later or reject & refund without getting deadlocked.
		// Only revert after a grace window: the original create request may still be in flight
		// upstream, so an immediate 404 must not unlock a retry or refund that could double-issue.
		if req.Status == InvoiceStatusUnknown &&
			strings.TrimSpace(req.UpstreamInvoiceID) == "" &&
			time.Since(req.UpdatedAt) >= 30*time.Second &&
			errors.As(err, &ue) && ue.StatusCode == http.StatusNotFound {
			getSnap, getErr := s.client.GetInvoice(ctx, cfg.APIBaseURL, cfg.APIKey, req.InvoiceNo)
			if getErr == nil && getSnap != nil {
				persistCtx, cancelPersist := detachInvoicePersistContext(ctx, 15*time.Second)
				defer cancelPersist()
				return s.applyUpstreamSnapshot(persistCtx, req.ID, req.InvoiceNo, getSnap, false, "", "", 0, "")
			}
			var getUE *upstreaminvoice.UpstreamError
			if errors.As(getErr, &getUE) && getUE.StatusCode == http.StatusNotFound {
				if reverter, ok := s.repo.(InvoiceUnknownReverter); ok && reverter != nil {
					lastErr := strings.TrimSpace(req.LastError)
					if lastErr == "" {
						lastErr = "upstream invoice not found on sync; reverted to pending review"
					}
					persistCtx, cancelPersist := detachInvoicePersistContext(ctx, 15*time.Second)
					defer cancelPersist()
					recovered, recErr := reverter.RevertUnknownToPendingReview(persistCtx, req.ID, req.UpdatedAt, lastErr)
					if recErr != nil {
						slog.Error("invoice: revert unknown to pending review failed",
							"invoice_id", req.ID,
							"invoice_no", req.InvoiceNo,
							"error", logredact.RedactText(recErr.Error()),
						)
					}
					if recErr == nil && recovered != nil {
						return recovered, nil
					}
				}
			}
		}
		// Recovery path for a request stuck in SUBMITTING after an abrupt process crash or disconnect:
		// if upstream confirms 404 and the claim is older than 30s, transition to UNKNOWN only if the row's
		// updated_at still matches the exact claim observed before Sync (preventing races with newer approvals).
		if req.Status == InvoiceStatusSubmitting && errors.As(err, &ue) && ue.StatusCode == http.StatusNotFound && time.Since(req.UpdatedAt) >= 30*time.Second {
			persistCtx, cancelPersist := detachInvoicePersistContext(ctx, 15*time.Second)
			defer cancelPersist()
			if recovered, recErr := s.repo.MarkSubmittingUnknown(persistCtx, req.ID, &req.UpdatedAt, "upstream invoice not found after submit interruption; retry approval"); recErr == nil && recovered != nil {
				return recovered, nil
			}
		}
		return nil, infraerrors.ServiceUnavailable("INVOICE_SYNC_FAILED", "failed to sync invoice state from upstream").WithCause(err)
	}
	persistCtx, cancelPersist := detachInvoicePersistContext(ctx, 15*time.Second)
	defer cancelPersist()
	return s.applyUpstreamSnapshot(persistCtx, req.ID, req.InvoiceNo, snap, false, "", "", 0, "")
}

// CancelInvoiceRequest cancels a pending or queued invoice request and atomically refunds the user's balance fee.
func (s *InvoiceService) CancelInvoiceRequest(ctx context.Context, adminID, id int64, reason string) (*InvoiceRequest, error) {
	req, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if req.Status == InvoiceStatusPendingReview {
		r := sanitizeInvoicePlainText(reason, 500)
		if r == "" {
			r = "管理员取消"
		}
		return s.RejectInvoiceRequest(ctx, adminID, id, r)
	}
	switch req.Status {
	case InvoiceStatusQueued, InvoiceStatusPending, InvoiceStatusSubmitting, InvoiceStatusUnknown:
	default:
		return nil, infraerrors.Conflict("INVOICE_CANNOT_CANCEL", "invoice request cannot be cancelled in its current state")
	}

	cfg, err := s.requireUpstreamConfig(ctx)
	if err != nil {
		return nil, err
	}
	snap, err := s.client.CancelInvoice(ctx, cfg.APIBaseURL, cfg.APIKey, req.InvoiceNo)
	if err != nil {
		return nil, infraerrors.Conflict("INVOICE_UPSTREAM_CANCEL_FAILED", "upstream refused to cancel this invoice").WithCause(err)
	}
	refundReason := "管理员取消开票"
	if cleaned := sanitizeInvoicePlainText(reason, 200); cleaned != "" {
		refundReason = "管理员取消开票：" + cleaned
	}
	persistCtx, cancelPersist := detachInvoicePersistContext(ctx, 15*time.Second)
	defer cancelPersist()
	updated, err := s.applyUpstreamSnapshot(persistCtx, req.ID, req.InvoiceNo, snap, false, "", "", 0, refundReason)
	if err != nil {
		return nil, err
	}
	s.enrichAdminSubsiteAttribution(persistCtx, updated)
	return updated, nil
}

func (s *InvoiceService) applyUpstreamSnapshot(
	ctx context.Context,
	reqID int64,
	invoiceNo string,
	snap *upstreaminvoice.InvoiceSnapshot,
	markSubmitted bool,
	webhookEventID string,
	webhookEventType string,
	webhookSequence int64,
	refundReason string,
) (*InvoiceRequest, error) {
	chargeDec := decimal.Zero
	if rawCharge := strings.TrimSpace(snap.Charge); rawCharge != "" {
		if parsed, err := decimal.NewFromString(rawCharge); err == nil && !parsed.IsNegative() {
			chargeDec = parsed
		}
	}
	updated, refundDelta, _, err := s.repo.ApplyUpstreamStateAtomic(ctx, ApplyUpstreamStateInput{
		RequestID:         reqID,
		InvoiceNo:         invoiceNo,
		WebhookEventID:    webhookEventID,
		WebhookEventType:  webhookEventType,
		WebhookSequence:   webhookSequence,
		UpstreamInvoiceID: snap.ID,
		UpstreamStatus:    snap.Status,
		RedFlushStatus:    snap.RedFlushStatus,
		Downloadable:      snap.Downloadable,
		UpstreamRefunded:  snap.Refunded,
		UpstreamChargeCNY: chargeDec,
		UpstreamSnapshot:  snap.RawJSON,
		MarkSubmitted:     markSubmitted,
		RefundReason:      refundReason,
	})
	if err != nil {
		return nil, err
	}
	if updated != nil && refundDelta > 0 {
		s.notifyCommittedBalanceChange(ctx, updated.UserID, "invoice-fee-refund", refundDelta)
	}
	return updated, nil
}

// HandleWebhook verifies HMAC signature & replay window, deduplicates event IDs, enforces monotonic sequence,
// and atomically updates status + triggers fee refund/order release if cancelled, rejected, or red-flushed.
func (s *InvoiceService) HandleWebhook(ctx context.Context, headers http.Header, rawBody []byte) error {
	cfg, err := s.getResolvedConfig(ctx, true)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.WebhookSecret) == "" {
		return infraerrors.Unauthorized("INVOICE_WEBHOOK_UNCONFIGURED", "invoice webhook secret is not configured")
	}

	evt, err := upstreaminvoice.VerifyWebhook(headers, rawBody, cfg.WebhookSecret, time.Now())
	if err != nil {
		return infraerrors.Unauthorized("INVALID_WEBHOOK_SIGNATURE", err.Error())
	}

	switch evt.Type {
	case upstreaminvoice.EventWebhookTest:
		return nil
	case upstreaminvoice.EventInvoiceAccepted, upstreaminvoice.EventInvoiceUpdated:
		var snap upstreaminvoice.InvoiceSnapshot
		if err := json.Unmarshal(evt.Data, &snap); err != nil {
			return infraerrors.BadRequest("INVALID_WEBHOOK_DATA", "invalid invoice snapshot in webhook payload")
		}
		snap.RawJSON = append(json.RawMessage(nil), evt.Data...)
		invoiceNo := strings.TrimSpace(snap.Request.OrderID)
		if invoiceNo == "" {
			return infraerrors.BadRequest("INVALID_WEBHOOK_DATA", "missing request.order_id in webhook payload")
		}
		_, err := s.applyUpstreamSnapshot(
			ctx,
			0,
			invoiceNo,
			&snap,
			evt.Type == upstreaminvoice.EventInvoiceAccepted,
			evt.ID,
			evt.Type,
			evt.Sequence,
			"",
		)
		return err
	default:
		return nil
	}
}

// GetUpstreamStatus checks connectivity, merchant fee balance, rates, and webhook config for Admin Settings.
func (s *InvoiceService) GetUpstreamStatus(ctx context.Context) (*InvoiceUpstreamStatusResponse, error) {
	cfg, err := s.getResolvedConfig(ctx, true)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" || strings.TrimSpace(cfg.APIKey) == "" {
		return &InvoiceUpstreamStatusResponse{
			Configured: false,
			Connected:  false,
		}, nil
	}

	resp := &InvoiceUpstreamStatusResponse{
		Configured: true,
		WebhookURL: cfg.WebhookURL,
	}
	bal, err := s.client.GetBalance(ctx, cfg.APIBaseURL, cfg.APIKey)
	if err != nil {
		resp.Connected = false
		resp.ErrorMessage = err.Error()
		return resp, nil
	}
	resp.Connected = true
	resp.Balance = bal.Balance
	resp.Currency = bal.Currency

	if opts, oErr := s.client.GetOptions(ctx, cfg.APIBaseURL, cfg.APIKey); oErr == nil && opts != nil {
		resp.ProcessingDays = opts.ProcessingDays
		upRates, _, _ := filterOptionsByKnownRates(opts, decimal.Zero)
		resp.Rates = upRates
	}
	if wh, wErr := s.client.GetWebhook(ctx, cfg.APIBaseURL, cfg.APIKey); wErr == nil && wh != nil {
		resp.WebhookURL = wh.URL
		resp.WebhookEnabled = wh.Enabled
	}
	return resp, nil
}

const (
	invoiceWebhookSyncLeaseTTL    = 45 * time.Second
	invoiceWebhookSyncHTTPTimeout = 25 * time.Second
)

type invoiceWebhookSyncLease struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expires_at"`
}

func parseInvoiceWebhookSyncLease(raw string) *invoiceWebhookSyncLease {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var lease invoiceWebhookSyncLease
	if err := json.Unmarshal([]byte(trimmed), &lease); err != nil {
		return nil
	}
	lease.Token = strings.TrimSpace(lease.Token)
	if lease.Token == "" || lease.ExpiresAt <= 0 {
		return nil
	}
	return &lease
}

func newInvoiceWebhookSyncLeaseToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate webhook sync lease token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func (s *InvoiceService) releaseWebhookSyncLeaseBestEffort(ctx context.Context, leaseToken string) {
	if s == nil || leaseToken == "" {
		return
	}
	relCtx, cancel := detachInvoicePersistContext(ctx, 3*time.Second)
	defer cancel()
	_ = s.withConfigLockTx(relCtx, func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error {
		vals, err := txRepo.GetSettingsMapTx(txCtx, []string{SettingKeyInvoiceWebhookSyncLease})
		if err != nil {
			return err
		}
		cur := parseInvoiceWebhookSyncLease(vals[SettingKeyInvoiceWebhookSyncLease])
		if cur == nil || cur.Token != leaseToken {
			return nil
		}
		return txRepo.UpsertSettingsMapTx(txCtx, map[string]string{
			SettingKeyInvoiceWebhookSyncLease: "",
		})
	})
}

// SyncUpstreamWebhook registers or rotates the webhook on upstream and atomically encrypts & saves the one-time secret.
func (s *InvoiceService) SyncUpstreamWebhook(ctx context.Context, webhookURL string, enabled bool) (*upstreaminvoice.WebhookConfigResponse, error) {
	if s == nil || s.settingRepo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "setting repository unavailable")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	urlClean := strings.TrimSpace(webhookURL)
	if urlClean == "" {
		return nil, infraerrors.BadRequest("WEBHOOK_URL_REQUIRED", "webhook callback URL is required")
	}
	if !s.allowPrivateForTest {
		if vErr := validateInvoiceWebhookCallbackURL(urlClean); vErr != nil {
			return nil, infraerrors.BadRequest("INVALID_WEBHOOK_URL", vErr.Error())
		}
	}
	if len(s.encryptionKey) != payment.AES256KeySize {
		return nil, infraerrors.InternalServer("ENCRYPTION_KEY_UNAVAILABLE", "persistent encryption key is not configured; cannot store invoice webhook secret")
	}
	if s.client == nil {
		return nil, ErrInvoiceNotConfigured
	}

	leaseToken, err := newInvoiceWebhookSyncLeaseToken()
	if err != nil {
		return nil, infraerrors.InternalServer("INVOICE_WEBHOOK_SYNC_FAILED", err.Error())
	}

	// Phase 1: short config lock transaction to load config and claim a cross-replica
	// DB-backed lease without holding any DB transaction or pool connection across HTTP.
	phase1Keys := make([]string, 0, len(invoiceConfigSettingKeys)+1)
	phase1Keys = append(phase1Keys, invoiceConfigSettingKeys...)
	phase1Keys = append(phase1Keys, SettingKeyInvoiceWebhookSyncLease)

	var cfg *invoiceResolvedConfig
	if err := s.withConfigLockTx(ctx, func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error {
		vals, loadErr := txRepo.GetSettingsMapTx(txCtx, phase1Keys)
		if loadErr != nil {
			return fmt.Errorf("load invoice config: %w", loadErr)
		}
		resolved, parseErr := parseResolvedInvoiceConfig(vals, s.encryptionKey, true)
		if parseErr != nil {
			return parseErr
		}
		if strings.TrimSpace(resolved.APIBaseURL) == "" || strings.TrimSpace(resolved.APIKey) == "" {
			return ErrInvoiceNotConfigured
		}
		now := time.Now().UTC()
		if existing := parseInvoiceWebhookSyncLease(vals[SettingKeyInvoiceWebhookSyncLease]); existing != nil && existing.ExpiresAt > now.UnixNano() {
			return ErrInvoiceWebhookSyncInProgress
		}
		leaseJSON, marshalErr := json.Marshal(invoiceWebhookSyncLease{
			Token:     leaseToken,
			ExpiresAt: now.Add(invoiceWebhookSyncLeaseTTL).UnixNano(),
		})
		if marshalErr != nil {
			return fmt.Errorf("encode webhook sync lease: %w", marshalErr)
		}
		if saveLeaseErr := txRepo.UpsertSettingsMapTx(txCtx, map[string]string{
			SettingKeyInvoiceWebhookSyncLease: string(leaseJSON),
		}); saveLeaseErr != nil {
			return fmt.Errorf("acquire webhook sync lease: %w", saveLeaseErr)
		}
		cfg = resolved
		return nil
	}); err != nil {
		return nil, err
	}
	phase1Origin := upstreaminvoice.BaseURLOrigin(cfg.APIBaseURL)

	// Phase 2: external SaveWebhook call with zero DB transactions or pool connections held.
	// Bound the HTTP call strictly below invoiceWebhookSyncLeaseTTL so Phase 3 runs well before expiry.
	httpCtx, cancelHTTP := context.WithTimeout(ctx, invoiceWebhookSyncHTTPTimeout)
	resp, saveErr := s.client.SaveWebhook(httpCtx, cfg.APIBaseURL, cfg.APIKey, upstreaminvoice.SaveWebhookRequest{
		URL:     urlClean,
		Enabled: enabled,
	})
	cancelHTTP()
	if saveErr != nil {
		s.releaseWebhookSyncLeaseBestEffort(ctx, leaseToken)
		return nil, infraerrors.ServiceUnavailable("INVOICE_WEBHOOK_SYNC_FAILED", "failed to save webhook configuration on upstream").WithCause(saveErr)
	}

	updates := map[string]string{
		SettingKeyInvoiceWebhookURL:       resp.URL,
		SettingKeyInvoiceWebhookSyncLease: "",
	}
	if strings.TrimSpace(resp.Secret) != "" {
		enc, encErr := s.encryptInvoiceSecret(strings.TrimSpace(resp.Secret))
		if encErr != nil {
			s.releaseWebhookSyncLeaseBestEffort(ctx, leaseToken)
			return nil, encErr
		}
		updates[SettingKeyInvoiceWebhookSecret] = enc
	}

	// Phase 3: detached persistence context with bounded retries so caller disconnects
	// after SaveWebhook rotates the one-time secret do not lose the secret.
	// Fencing on both origin and our lease token guarantees an expired/slow replica
	// can never overwrite a newer replica's rotated secret or an origin change.
	persistCtx, cancelPersist := detachInvoicePersistContext(ctx, 10*time.Second)
	defer cancelPersist()

	var persistErr error
	for attempt := 0; attempt < 3; attempt++ {
		if persistCtx.Err() != nil {
			persistErr = persistCtx.Err()
			break
		}
		persistErr = s.withConfigLockTx(persistCtx, func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error {
			vals, loadErr := txRepo.GetSettingsMapTx(txCtx, []string{
				SettingKeyInvoiceAPIBaseURL,
				SettingKeyInvoiceWebhookSyncLease,
			})
			if loadErr != nil {
				return fmt.Errorf("verify invoice origin and lease before webhook persist: %w", loadErr)
			}
			curLease := parseInvoiceWebhookSyncLease(vals[SettingKeyInvoiceWebhookSyncLease])
			if curLease == nil || curLease.Token != leaseToken {
				return ErrInvoiceConfigConflict
			}
			currentOrigin := upstreaminvoice.BaseURLOrigin(strings.TrimSpace(vals[SettingKeyInvoiceAPIBaseURL]))
			if currentOrigin != phase1Origin {
				return ErrInvoiceConfigConflict
			}
			return txRepo.UpsertSettingsMapTx(txCtx, updates)
		})
		if persistErr == nil || errors.Is(persistErr, ErrInvoiceConfigConflict) {
			break
		}
		if attempt < 2 && persistCtx.Err() == nil {
			timer := time.NewTimer(50 * time.Millisecond)
			select {
			case <-persistCtx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
	}
	if persistErr != nil {
		s.releaseWebhookSyncLeaseBestEffort(ctx, leaseToken)
		if errors.Is(persistErr, ErrInvoiceConfigConflict) {
			return nil, ErrInvoiceConfigConflict
		}
		slog.Error(
			"invoice: failed to persist rotated upstream webhook configuration",
			"webhook_url", logredact.RedactText(resp.URL),
			"error", logredact.RedactText(persistErr.Error()),
		)
		return nil, ErrInvoiceWebhookPersistFailed.WithCause(persistErr)
	}

	s.invalidateSettingCacheAndNotify(persistCtx, updates)

	// Never echo plaintext webhook secret back to admin UI responses.
	cp := *resp
	cp.Secret = ""
	return &cp, nil
}

func validateInvoiceWebhookCallbackURL(raw string) error {
	if strings.ContainsAny(raw, "\r\n\t\\") {
		return errors.New("webhook URL contains invalid characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return errors.New("invalid webhook URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.New("webhook URL must use https")
	}
	if u.Port() != "" && u.Port() != "443" {
		return errors.New("webhook URL must use standard HTTPS port 443")
	}
	if u.User != nil || u.Fragment != "" {
		return errors.New("webhook URL must not contain credentials or fragment")
	}
	if err := urlvalidator.ValidateHTTPSOrigin("https://" + u.Host); err != nil {
		return fmt.Errorf("webhook URL host rejected: %w", err)
	}
	return nil
}

// TestUpstreamWebhook triggers a test webhook event from upstream.
func (s *InvoiceService) TestUpstreamWebhook(ctx context.Context) (*upstreaminvoice.WebhookTestResponse, error) {
	cfg, err := s.requireUpstreamConfig(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.TestWebhook(ctx, cfg.APIBaseURL, cfg.APIKey)
	if err != nil {
		return nil, infraerrors.ServiceUnavailable("INVOICE_WEBHOOK_TEST_FAILED", "failed to queue upstream webhook test").WithCause(err)
	}
	return resp, nil
}

// GetActiveOrderInvoiceMap returns active invoice summaries keyed by payment_order_id for user orders list.
func (s *InvoiceService) GetActiveOrderInvoiceMap(ctx context.Context, userID int64, orderIDs []int64) (map[int64]OrderInvoiceSummary, error) {
	if s == nil || s.repo == nil || len(orderIDs) == 0 {
		return nil, nil
	}
	if tenantID := s.subsiteTenantID(ctx); tenantID > 0 {
		_, _, userSubsiteID, err := s.repo.GetUserBalanceSnapshot(ctx, userID)
		if err != nil || normalizeSubsiteID(userSubsiteID) != tenantID {
			return nil, nil
		}
	}
	return s.repo.GetActiveOrderInvoiceMap(ctx, userID, orderIDs)
}

// HasActiveInvoiceForOrder reports whether a payment order is locked by an active invoice request.
func (s *InvoiceService) HasActiveInvoiceForOrder(ctx context.Context, paymentOrderID int64) (bool, error) {
	if s == nil || s.repo == nil || paymentOrderID <= 0 {
		return false, nil
	}
	return s.repo.HasActiveInvoiceForOrder(ctx, paymentOrderID)
}

// EnrichRedeemHistoryForUser resolves invoice status, eligibility, and CNY face value for a user's
// redeem history records while enforcing strict tenant cohesion between host, user, and redeem codes.
func (s *InvoiceService) EnrichRedeemHistoryForUser(ctx context.Context, userID int64, codes []RedeemCodeSnapshot) (map[int64]RedeemInvoiceEnrichment, error) {
	if s == nil || s.repo == nil || userID <= 0 || len(codes) == 0 {
		return nil, nil
	}
	if !s.IsEnabled(ctx) {
		return nil, nil
	}
	_, _, userSubsiteID, err := s.repo.GetUserBalanceSnapshot(ctx, userID)
	if err != nil {
		return nil, nil
	}
	if s.ensureInvoiceTenantCohesion(ctx, userSubsiteID) != nil {
		return nil, nil
	}
	normUserSubsiteID := normalizeSubsiteID(userSubsiteID)

	candidateIDs := make([]int64, 0, len(codes))
	scrubbedCandidateIDs := make([]int64, 0)
	for i := range codes {
		rc := &codes[i]
		if rc.ID <= 0 || redeemSnapshotSubsiteID(rc.SubsiteID) > 0 || redeemSnapshotSubsiteID(rc.SubsiteID) != normUserSubsiteID || rc.Status != StatusUsed || !IsInvoiceEligibleRedeemType(rc.Type) {
			continue
		}
		if IsPaymentOrCryptoShadowRedeemCode(rc.Code, rc.CodePrefix, rc.SourceRef) {
			continue
		}
		if !decimal.NewFromFloat(rc.Value).GreaterThan(decimal.Zero) {
			continue
		}
		candidateIDs = append(candidateIDs, rc.ID)
		if IsScrubbedPaymentShadowCandidate(rc.Code, rc.CodePrefix, rc.SourceRef) {
			scrubbedCandidateIDs = append(scrubbedCandidateIDs, rc.ID)
		}
	}
	if len(candidateIDs) == 0 {
		return nil, nil
	}

	activeInvMap, err := s.repo.GetActiveRedeemInvoiceMap(ctx, userID, candidateIDs)
	if err != nil {
		return nil, err
	}
	var paymentShadowMap map[int64]bool
	if len(scrubbedCandidateIDs) > 0 {
		if finder, ok := s.repo.(PaymentShadowRedeemFinder); ok {
			paymentShadowMap, err = finder.FindPaymentShadowRedeemCodeIDs(ctx, userID, scrubbedCandidateIDs)
			if err != nil {
				return nil, err
			}
		}
	}
	cfg, err := s.getResolvedConfig(ctx, false)
	if err != nil {
		return nil, err
	}
	rate, err := s.resolveRedeemBalanceRate(ctx, &cfg.InvoiceConfig)
	if err != nil {
		return nil, err
	}
	minOneCent := decimal.RequireFromString("0.01")
	maxAmount := decimal.RequireFromString("9999999999.99")

	out := make(map[int64]RedeemInvoiceEnrichment, len(candidateIDs))
	for i := range codes {
		rc := &codes[i]
		if rc.ID <= 0 || redeemSnapshotSubsiteID(rc.SubsiteID) > 0 || redeemSnapshotSubsiteID(rc.SubsiteID) != normUserSubsiteID || rc.Status != StatusUsed || !IsInvoiceEligibleRedeemType(rc.Type) {
			continue
		}
		if IsPaymentOrCryptoShadowRedeemCode(rc.Code, rc.CodePrefix, rc.SourceRef) {
			continue
		}
		valDec := decimal.NewFromFloat(rc.Value)
		if !valDec.GreaterThan(decimal.Zero) {
			continue
		}
		if summary, hasActive := activeInvMap[rc.ID]; hasActive {
			copied := summary
			out[rc.ID] = RedeemInvoiceEnrichment{
				Invoice:         &copied,
				InvoiceEligible: false,
			}
			continue
		}
		if paymentShadowMap[rc.ID] {
			continue
		}
		payCNY := ResolveRedeemItemPayAmountCNY(valDec, rc.SourceRef, rate)
		roundedCNY := payCNY.Round(2)
		if roundedCNY.LessThan(minOneCent) || roundedCNY.GreaterThan(maxAmount) {
			continue
		}
		amtF, _ := roundedCNY.Float64()
		out[rc.ID] = RedeemInvoiceEnrichment{
			InvoiceEligible:  true,
			InvoiceAmountCNY: &amtF,
		}
	}
	return out, nil
}
