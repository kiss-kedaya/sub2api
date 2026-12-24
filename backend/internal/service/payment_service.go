package service

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
)

// --- Order Status Constants ---

const (
	OrderStatusPending           = payment.OrderStatusPending
	OrderStatusPaid              = payment.OrderStatusPaid
	OrderStatusRecharging        = payment.OrderStatusRecharging
	OrderStatusCompleted         = payment.OrderStatusCompleted
	OrderStatusExpired           = payment.OrderStatusExpired
	OrderStatusCancelled         = payment.OrderStatusCancelled
	OrderStatusFailed            = payment.OrderStatusFailed
	OrderStatusRefundRequested   = payment.OrderStatusRefundRequested
	OrderStatusRefunding         = payment.OrderStatusRefunding
	OrderStatusRefundPending     = payment.OrderStatusRefundPending
	OrderStatusPartiallyRefunded = payment.OrderStatusPartiallyRefunded
	OrderStatusRefunded          = payment.OrderStatusRefunded
	OrderStatusRefundFailed      = payment.OrderStatusRefundFailed
)

const (
	// defaultMaxPendingOrders and defaultOrderTimeoutMin are defined in
	// payment_config_service.go alongside other payment configuration defaults.
	defaultPageSize    = 20
	maxPageSize        = 100
	topUsersLimit      = 10
	amountToleranceCNY = 0.01

	orderIDPrefix       = "ord_"
	legacyOrderIDPrefix = "sub2_"
)

const paymentResumeSigningKeyEnv = "PAYMENT_RESUME_SIGNING_KEY"

// --- Types ---

// generateOutTradeNo creates a unique external order ID for payment providers.
// Format: ord_20250409aB3kX9mQ (prefix + date + 8-char random)
func generateOutTradeNo() string {
	date := time.Now().Format("20060102")
	rnd := generateRandomString(8)
	return orderIDPrefix + date + rnd
}

func generateRandomString(n int) string {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = charset[rand.IntN(len(charset))]
	}
	return string(b)
}

type CreateOrderRequest struct {
	UserID          int64
	Amount          float64
	PaymentType     string
	OpenID          string
	ClientIP        string
	IsMobile        bool
	IsWeChatBrowser bool
	SrcScheme       string
	SrcHost         string
	SrcURL          string
	ReturnURL       string
	PaymentSource   string
	OrderType       string
	PlanID          int64
	Locale          string
}

type CreateOrderResponse struct {
	OrderID                       int64                           `json:"order_id"`
	Amount                        float64                         `json:"amount"`
	PayAmount                     float64                         `json:"pay_amount"`
	FeeRate                       float64                         `json:"fee_rate"`
	Status                        string                          `json:"status"`
	ResultType                    payment.CreatePaymentResultType `json:"result_type,omitempty"`
	PaymentType                   string                          `json:"payment_type"`
	OutTradeNo                    string                          `json:"out_trade_no,omitempty"`
	PayURL                        string                          `json:"pay_url,omitempty"`
	QRCode                        string                          `json:"qr_code,omitempty"`
	ClientSecret                  string                          `json:"client_secret,omitempty"`
	IntentID                      string                          `json:"intent_id,omitempty"`
	Currency                      string                          `json:"currency,omitempty"`
	CountryCode                   string                          `json:"country_code,omitempty"`
	PaymentEnv                    string                          `json:"payment_env,omitempty"`
	OAuth                         *payment.WechatOAuthInfo        `json:"oauth,omitempty"`
	JSAPI                         *payment.WechatJSAPIPayload     `json:"jsapi,omitempty"`
	JSAPIPayload                  *payment.WechatJSAPIPayload     `json:"jsapi_payload,omitempty"`
	ExpiresAt                     time.Time                       `json:"expires_at"`
	PaymentMode                   string                          `json:"payment_mode,omitempty"`
	ResumeToken                   string                          `json:"resume_token,omitempty"`
	AlipayMobilePrecreateDeepLink bool                            `json:"alipay_mobile_precreate_deep_link,omitempty"`
}

type OrderListParams struct {
	Page        int
	PageSize    int
	Status      string
	OrderType   string
	PaymentType string
	Keyword     string
	StartTime   *time.Time
	EndTime     *time.Time
}

type RefundPlan struct {
	OrderID                  int64
	Order                    *PaymentOrder
	RefundAmount             float64
	PriorRefundedAmount      float64
	RefundEventID            string
	InstallmentID            string
	ReusedUnresolvedAttempt  bool
	ResolvedProviderKey      string
	PendingAuditID           int64
	RequirePendingAuditMatch bool
	ActiveRequestAuditID     int64
	ExpectedRequestAuditID   int64
	RequireRequestAuditMatch bool
	ConsumedRollbackMarker   string
	RetainedBalanceDeducted  float64
	RetainedSubDaysDeducted  int
	HeldBalanceAmount        float64
	HeldBalanceToConsume     float64
	HeldBalanceToRelease     float64
	GatewayAmount            float64
	Reason                   string
	Force                    bool
	DeductBalance            bool
	DeductionType            string
	BalanceToDeduct          float64
	SubDaysToDeduct          int
	SubscriptionID           int64
	SubscriptionRevoked      bool
	// AutoRefund marks an automatic user-initiated refund execution so audit
	// entries attribute operator "auto_refund" + metadata "autoRefund": true,
	// and confirmed provider rejection restores the pre-request order status
	// (COMPLETED / PARTIALLY_REFUNDED) while releasing the freshly created hold.
	AutoRefund bool
	// AuditOperator overrides the default "admin" operator recorded in refund
	// execution audit logs (e.g. "auto_refund").
	AuditOperator string
}

func (p *RefundPlan) auditOperator() string {
	if p != nil {
		if op := strings.TrimSpace(p.AuditOperator); op != "" {
			return op
		}
		if p.AutoRefund {
			return "auto_refund"
		}
	}
	return "admin"
}

func (p *RefundPlan) applyAuditMeta(detail map[string]any) {
	if p != nil && p.AutoRefund && detail != nil {
		detail["autoRefund"] = true
	}
}

type RefundResult struct {
	UserID                  int64   `json:"-"`
	OrderStatus             string  `json:"-"`
	ProviderPending         bool    `json:"-"`
	ConfirmedProviderFailed bool    `json:"-"`
	GatewayError            error   `json:"-"`
	Success                 bool    `json:"success"`
	Warning                 string  `json:"warning,omitempty"`
	RequireForce            bool    `json:"require_force,omitempty"`
	BalanceDeducted         float64 `json:"balance_deducted,omitempty"`
	SubDaysDeducted         int     `json:"subscription_days_deducted,omitempty"`
}

type DashboardStats struct {
	TodayAmount   CurrencyAmounts `json:"today_amount"`
	TotalAmount   CurrencyAmounts `json:"total_amount"`
	TodayCount    int             `json:"today_count"`
	TotalCount    int             `json:"total_count"`
	AvgAmount     CurrencyAmounts `json:"avg_amount"`
	PendingOrders int             `json:"pending_orders"`

	DailySeries    []DailyStats        `json:"daily_series"`
	PaymentMethods []PaymentMethodStat `json:"payment_methods"`
	TopUsers       TopUsersByCurrency  `json:"top_users"`
}

// CurrencyAmounts holds payment amounts keyed by their ISO 4217 currency.
// Amounts in different currencies must never be added together.
type CurrencyAmounts map[string]float64

type DailyStats struct {
	Date   string          `json:"date"`
	Amount CurrencyAmounts `json:"amount"`
	Count  int             `json:"count"`
}

type PaymentMethodStat struct {
	Type   string          `json:"type"`
	Amount CurrencyAmounts `json:"amount"`
	Count  int             `json:"count"`
}

type TopUserStat struct {
	UserID int64   `json:"user_id"`
	Email  string  `json:"email"`
	Amount float64 `json:"amount"`
}

// TopUsersByCurrency contains an independent ranked user list for each
// currency. A single cross-currency leaderboard would be misleading.
type TopUsersByCurrency map[string][]TopUserStat

// --- Service ---

type PaymentService struct {
	providerMu               sync.Mutex
	providersLoaded          bool
	entClient                *dbent.Client
	registry                 *payment.Registry
	loadBalancer             payment.LoadBalancer
	redeemService            *RedeemService
	subscriptionSvc          *SubscriptionService
	configService            *PaymentConfigService
	userRepo                 UserRepository
	groupRepo                GroupRepository
	resumeService            *PaymentResumeService
	affiliateService         *AffiliateService
	notificationEmailService *NotificationEmailService
	subsiteService           *SubsiteService
	cfg                      *config.Config
	// depositAddressResolver supplies the per-user on-chain address for the
	// built-in crypto channel. Nil for deployments without that channel.
	depositAddressResolver DepositAddressResolver
	// invoiceChecker blocks refunds on payment orders locked by an active invoice request.
	invoiceChecker InvoiceOrderChecker
	// concurrencySvc reads live in-flight gateway request counts for the Dekker
	// balance-mutation fence before freezing balance on refund requests.
	concurrencySvc SubsiteUserConcurrencyReader
	// onUserBalanceChanged notifies process-local /api/v1/auth/me caches whenever
	// a refund lifecycle transition mutates users.balance or users.frozen_balance.
	onUserBalanceChangedMu sync.RWMutex
	onUserBalanceChanged   func(userID int64)
	// ledgerService centralizes authoritative balance mutations, live wallet sync,
	// auth cache invalidation, and post-commit settlement steps. Guarded by
	// ledgerMu so struct-literal PaymentService instances in tests lazily initialize safely.
	ledgerMu      sync.RWMutex
	ledgerService *LedgerService
	// orderIDGen overrides random payment order ID generation in tests.
	orderIDGen func() (int64, error)
	// providerFactory optionally overrides per-instance payment provider instantiation (e.g. handler tests).
	providerFactory func(ctx context.Context, inst *PaymentProviderInstance) (payment.Provider, error)
}

// InvoiceOrderChecker checks whether a payment order is linked to an active invoice request.
type InvoiceOrderChecker interface {
	HasActiveInvoiceForOrder(ctx context.Context, paymentOrderID int64) (bool, error)
}

// SetInvoiceChecker attaches the active-invoice guard used during refund validation.
func (s *PaymentService) SetInvoiceChecker(checker InvoiceOrderChecker) {
	if s != nil {
		s.invoiceChecker = checker
	}
}

// SetConcurrencyService attaches the live gateway concurrency reader used for the
// Dekker in-flight balance fence on balance-freezing refund requests.
func (s *PaymentService) SetConcurrencyService(concurrencySvc SubsiteUserConcurrencyReader) {
	if s != nil {
		s.concurrencySvc = concurrencySvc
	}
}

// SetOnUserBalanceChanged registers a non-blocking callback invoked after a
// committed refund balance or frozen_balance mutation so local /api/v1/auth/me
// caches reflect the updated wallet immediately.
func (s *PaymentService) SetOnUserBalanceChanged(fn func(userID int64)) {
	if s == nil {
		return
	}
	s.onUserBalanceChangedMu.Lock()
	s.onUserBalanceChanged = fn
	s.onUserBalanceChangedMu.Unlock()
}

func (s *PaymentService) notifyUserBalanceChanged(userID int64) {
	if s == nil || userID <= 0 {
		return
	}
	s.onUserBalanceChangedMu.RLock()
	fn := s.onUserBalanceChanged
	s.onUserBalanceChangedMu.RUnlock()
	if fn != nil {
		fn(userID)
	}
}

// DepositAddressResolver returns the user's EVM deposit address. Kept as a
// narrow interface so the payment service does not depend on cryptopay.
type DepositAddressResolver interface {
	ResolveDepositAddress(ctx context.Context, userID int64) (string, error)
}

// SetDepositAddressResolver wires the crypto channel's address source.
func (s *PaymentService) SetDepositAddressResolver(resolver DepositAddressResolver) {
	s.depositAddressResolver = resolver
}

func NewPaymentService(entClient *dbent.Client, registry *payment.Registry, loadBalancer payment.LoadBalancer, redeemService *RedeemService, subscriptionSvc *SubscriptionService, configService *PaymentConfigService, userRepo UserRepository, groupRepo GroupRepository, affiliateService *AffiliateService) *PaymentService {
	svc := &PaymentService{entClient: entClient, registry: registry, loadBalancer: newVisibleMethodLoadBalancer(loadBalancer, configService), redeemService: redeemService, subscriptionSvc: subscriptionSvc, configService: configService, userRepo: userRepo, groupRepo: groupRepo, affiliateService: affiliateService}
	svc.resumeService = psNewPaymentResumeService(configService)
	svc.ledgerService = svc.newDefaultLedgerService()
	return svc
}

// SetLedgerService overrides the authoritative LedgerService used by payment
// refund, rollback, and finalizer flows.
func (s *PaymentService) SetLedgerService(ledger *LedgerService) {
	if s == nil {
		return
	}
	s.ledgerMu.Lock()
	s.ledgerService = ledger
	s.ledgerMu.Unlock()
}

// Ledger returns the authoritative LedgerService for this PaymentService,
// lazily initializing a default instance backed by PaymentService's dynamic
// collaborators when PaymentService was constructed as a struct literal.
func (s *PaymentService) Ledger() *LedgerService {
	return s.ledger()
}

func (s *PaymentService) ledger() *LedgerService {
	if s == nil {
		return &LedgerService{}
	}
	s.ledgerMu.RLock()
	l := s.ledgerService
	s.ledgerMu.RUnlock()
	if l != nil {
		return l
	}
	s.ledgerMu.Lock()
	defer s.ledgerMu.Unlock()
	if s.ledgerService == nil {
		s.ledgerService = s.newDefaultLedgerService()
	}
	return s.ledgerService
}

func (s *PaymentService) newDefaultLedgerService() *LedgerService {
	return NewLedgerServiceWithOptions(LedgerServiceOptions{
		UserRepoResolver:     func() UserRepository { return s.userRepo },
		BillingCacheResolver: s.provisionalRevokeBillingCache,
		AuthCacheResolver:    s.provisionalRevokeAuthCacheInvalidator,
	})
}

func (s *PaymentService) SetNotificationEmailService(notificationEmailService *NotificationEmailService) {
	s.notificationEmailService = notificationEmailService
}

func (s *PaymentService) SetConfig(cfg *config.Config) {
	s.cfg = cfg
}

func (s *PaymentService) SetSubsiteService(subsiteService *SubsiteService) {
	s.subsiteService = subsiteService
}

// SetProviderFactory injects a custom per-instance provider constructor.
func (s *PaymentService) SetProviderFactory(fn func(ctx context.Context, inst *PaymentProviderInstance) (payment.Provider, error)) {
	if s != nil {
		s.providerFactory = fn
	}
}

func (s *PaymentService) SubsiteService() *SubsiteService {
	if s == nil {
		return nil
	}
	return s.subsiteService
}

// --- Provider Registry ---

// EnsureProviders lazily initializes the provider registry on first call.
func (s *PaymentService) EnsureProviders(ctx context.Context) {
	s.providerMu.Lock()
	defer s.providerMu.Unlock()
	if !s.providersLoaded {
		s.loadProviders(ctx)
		s.providersLoaded = true
	}
}

// RefreshProviders clears and re-registers all providers from the database.
func (s *PaymentService) RefreshProviders(ctx context.Context) {
	s.providerMu.Lock()
	defer s.providerMu.Unlock()
	s.registry.Clear()
	s.loadProviders(ctx)
	s.providersLoaded = true
}

func (s *PaymentService) loadProviders(ctx context.Context) {
	// First payment read also migrates provider configs that predate encryption.
	// Best-effort and idempotent: a failure never blocks provider loading.
	if s.configService != nil {
		s.configService.ensureProviderConfigsMigrated(ctx)
	}
	instances, err := queryPaymentProviderInstanceRows(
		ctx, s.entClient,
		`SELECT `+paymentProviderInstanceColumns+` FROM payment_provider_instances WHERE enabled = TRUE`,
	)
	if err != nil {
		slog.Error("[PaymentService] failed to query provider instances", "error", err)
		return
	}
	for _, inst := range instances {
		cfg, err := s.loadBalancer.GetInstanceConfig(ctx, int64(inst.ID))
		if err != nil {
			slog.Warn("[PaymentService] failed to decrypt config for instance", "instanceID", inst.ID, "error", err)
			continue
		}
		if inst.PaymentMode != "" {
			cfg["paymentMode"] = inst.PaymentMode
		}
		if err := validateProviderAllowedHosts(inst.ProviderKey, cfg); err != nil {
			slog.Warn("[PaymentService] provider host blocked by allowlist", "instanceID", inst.ID, "key", inst.ProviderKey, "error", err)
			continue
		}
		instID := fmt.Sprintf("%d", inst.ID)
		p, err := provider.CreateProvider(inst.ProviderKey, instID, cfg)
		if err != nil {
			slog.Warn("[PaymentService] failed to create provider for instance", "instanceID", inst.ID, "key", inst.ProviderKey, "error", err)
			continue
		}
		s.registry.Register(p)
	}
}

// --- Helpers ---

func psIsRefundStatus(s string) bool {
	switch s {
	case OrderStatusRefundRequested, OrderStatusRefunding, OrderStatusRefundPending, OrderStatusPartiallyRefunded, OrderStatusRefunded, OrderStatusRefundFailed:
		return true
	}
	return false
}

func psErrMsg(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func psNilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *PaymentService) paymentResume() *PaymentResumeService {
	if s.resumeService != nil {
		return s.resumeService
	}
	return psNewPaymentResumeService(s.configService)
}

func NewLegacyAwarePaymentResumeService(legacyKey []byte) *PaymentResumeService {
	return newLegacyAwarePaymentResumeService(legacyKey)
}

func psNewPaymentResumeService(configService *PaymentConfigService) *PaymentResumeService {
	return newLegacyAwarePaymentResumeService(psResumeLegacyVerificationKey(configService))
}

func newLegacyAwarePaymentResumeService(legacyKey []byte) *PaymentResumeService {
	signingKey, verifyFallbacks := resolvePaymentResumeSigningKeys(legacyKey)
	return NewPaymentResumeService(signingKey, verifyFallbacks...)
}

func psResumeLegacyVerificationKey(configService *PaymentConfigService) []byte {
	if configService == nil {
		return nil
	}
	return configService.encryptionKey
}

func resolvePaymentResumeSigningKeys(legacyKey []byte) ([]byte, [][]byte) {
	signingKey := parsePaymentResumeSigningKey(os.Getenv(paymentResumeSigningKeyEnv))
	if len(signingKey) == 0 {
		if len(legacyKey) == 0 {
			return nil, nil
		}
		return legacyKey, nil
	}
	if len(legacyKey) == 0 || bytes.Equal(legacyKey, signingKey) {
		return signingKey, nil
	}
	return signingKey, [][]byte{legacyKey}
}

func parsePaymentResumeSigningKey(raw string) []byte {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if len(raw) >= 64 && len(raw)%2 == 0 {
		if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) > 0 {
			return decoded
		}
	}
	return []byte(raw)
}

func psSliceContains(sl []string, s string) bool {
	for _, v := range sl {
		if v == s {
			return true
		}
	}
	return false
}

// Subscription validity period unit constants.
const (
	validityUnitWeek   = "week"
	validityUnitWeeks  = "weeks"
	validityUnitMonth  = "month"
	validityUnitMonths = "months"
)

func psComputeValidityDays(days int, unit string) int {
	switch unit {
	case validityUnitWeek, validityUnitWeeks:
		return days * 7
	case validityUnitMonth, validityUnitMonths:
		return days * 30
	default:
		return days
	}
}

func psStartOfDayUTC(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func applyPagination(pageSize, page int) (size, pg int) {
	size = pageSize
	if size <= 0 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	pg = page
	if pg < 1 {
		pg = 1
	}
	return size, pg
}
