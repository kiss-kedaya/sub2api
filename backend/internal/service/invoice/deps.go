package invoice

import (
	"context"
	"math"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Domain-local constants and errors matching shared wire codes across package boundaries.
const (
	OrderStatusCompleted            = payment.OrderStatusCompleted
	RedeemTypeBalance               = domain.RedeemTypeBalance
	StatusUsed                      = domain.StatusUsed
	SettingBalanceRechargeMult      = "BALANCE_RECHARGE_MULTIPLIER"
	SettingSubscriptionUSDToCNYRate = "SUBSCRIPTION_USD_TO_CNY_RATE"

	defaultBalanceRechargeMultiplier = 1.0
)

var (
	ErrServiceUnavailable = infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "service temporarily unavailable")
	ErrSettingNotFound    = infraerrors.NotFound("SETTING_NOT_FOUND", "setting not found")
	ErrUserNotFound       = infraerrors.NotFound("USER_NOT_FOUND", "user not found")
)

// SettingRepository is the narrow settings persistence port required by InvoiceService.
type SettingRepository interface {
	GetValue(ctx context.Context, key string) (string, error)
	GetMultiple(ctx context.Context, keys []string) (map[string]string, error)
	SetMultiple(ctx context.Context, settings map[string]string) error
}

// PaymentRateConfig holds the minimal payment conversion fields used to resolve redeem-code CNY value.
type PaymentRateConfig struct {
	BalanceRechargeMultiplier float64
	SubscriptionUSDToCNYRate  float64
}

// RedeemCodeSnapshot holds the minimal redeem-code fields required for history invoice enrichment.
type RedeemCodeSnapshot struct {
	ID         int64
	SubsiteID  *int64
	Status     string
	Type       string
	Code       string
	CodePrefix string
	SourceRef  string
	Value      float64
}

// RuntimeHooks injects host-level tenant checks, settings invalidation broadcasts,
// and live balance cache / auth cache invalidation so package invoice stays decoupled from package service.
type RuntimeHooks struct {
	SubsiteTenantIDFromContext func(ctx context.Context) int64
	OnSettingsChanged          func(ctx context.Context)
	OnCommittedBalanceChange   func(ctx context.Context, userID int64, prefix string, delta float64)
}

// SetRuntimeHooks attaches optional host runtime hooks to InvoiceService.
func (s *InvoiceService) SetRuntimeHooks(hooks RuntimeHooks) {
	if s == nil {
		return
	}
	s.hooks = hooks
}

func (s *InvoiceService) subsiteTenantID(ctx context.Context) int64 {
	if s != nil && s.hooks.SubsiteTenantIDFromContext != nil {
		if id := s.hooks.SubsiteTenantIDFromContext(ctx); id > 0 {
			return id
		}
	}
	return 0
}

func normalizeBalanceRechargeMultiplier(multiplier float64) float64 {
	if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier <= 0 {
		return defaultBalanceRechargeMultiplier
	}
	return multiplier
}

func normalizeSubscriptionUSDToCNYRate(rate float64) float64 {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
		return 0
	}
	return rate
}

func pcParseFloat(s string, defaultVal float64) float64 {
	if s == "" {
		return defaultVal
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return defaultVal
	}
	return v
}
