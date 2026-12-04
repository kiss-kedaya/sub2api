package service

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

var (
	ErrInvoiceDisabled          = infraerrors.Forbidden("INVOICE_DISABLED", "invoice feature is currently disabled")
	ErrInvoiceNotConfigured     = infraerrors.ServiceUnavailable("INVOICE_NOT_CONFIGURED", "invoice upstream service is not configured")
	ErrInvoiceInvalidOrderRatio = infraerrors.BadRequest("INVOICE_INVALID_ORDER_RATIO", "unable to determine balance conversion ratio for selected orders")
	ErrInvoiceOrderAlreadyUsed  = infraerrors.Conflict("ORDER_ALREADY_INVOICED", "one or more selected orders are already linked to an active invoice request")
	ErrInvoiceOrderHasActive    = infraerrors.Conflict("ORDER_HAS_ACTIVE_INVOICE", "order is linked to an active invoice request and cannot be refunded")
	ErrInvoiceIdempConflict     = infraerrors.Conflict("INVOICE_IDEMPOTENCY_CONFLICT", "idempotency key already used with different invoice parameters")
)

var invoiceConfigSettingKeys = []string{
	SettingKeyInvoiceEnabled,
	SettingKeyInvoiceAPIBaseURL,
	SettingKeyInvoiceAPIKey,
	SettingKeyInvoiceFeeSurchargePercent,
	SettingKeyInvoiceCNYToBalanceRate,
	SettingKeyInvoiceDefaultItem,
	SettingKeyInvoiceMinAmountCNY,
	SettingKeyInvoiceWebhookURL,
	SettingKeyInvoiceWebhookSecret,
}

// IsEnabled reports whether invoice feature is currently enabled in settings.
func (s *InvoiceService) IsEnabled(ctx context.Context) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	v, err := s.settingRepo.GetValue(ctx, SettingKeyInvoiceEnabled)
	if err != nil {
		return false
	}
	return strings.TrimSpace(v) == "true"
}

// GetConfig returns the sanitized invoice configuration for the admin Settings UI.
func (s *InvoiceService) GetConfig(ctx context.Context) (*InvoiceConfig, error) {
	resolved, err := s.getResolvedConfig(ctx, false)
	if err != nil {
		return nil, err
	}
	cfg := resolved.InvoiceConfig
	return &cfg, nil
}

func (s *InvoiceService) getResolvedConfig(ctx context.Context, decryptSecrets bool) (*invoiceResolvedConfig, error) {
	if s == nil || s.settingRepo == nil {
		return &invoiceResolvedConfig{
			InvoiceConfig: InvoiceConfig{
				FeeSurchargePercent: DefaultInvoiceFeeSurchargePercent,
				DefaultItem:         DefaultInvoiceItem,
				MinAmountCNY:        DefaultInvoiceMinAmountCNY,
			},
		}, nil
	}

	vals, err := s.settingRepo.GetMultiple(ctx, invoiceConfigSettingKeys)
	if err != nil {
		return nil, fmt.Errorf("load invoice config: %w", err)
	}

	surcharge := DefaultInvoiceFeeSurchargePercent
	if raw := strings.TrimSpace(vals[SettingKeyInvoiceFeeSurchargePercent]); raw != "" {
		if parsed, pErr := strconv.ParseFloat(raw, 64); pErr == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed >= 0 && parsed <= 100 {
			surcharge = parsed
		}
	}

	cnyToBalanceRate := 0.0
	if raw := strings.TrimSpace(vals[SettingKeyInvoiceCNYToBalanceRate]); raw != "" {
		if parsed, pErr := strconv.ParseFloat(raw, 64); pErr == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed >= 0 {
			cnyToBalanceRate = parsed
		}
	}

	defaultItem := strings.TrimSpace(vals[SettingKeyInvoiceDefaultItem])
	if defaultItem == "" {
		defaultItem = DefaultInvoiceItem
	}

	minAmountCNY := DefaultInvoiceMinAmountCNY
	if raw := strings.TrimSpace(vals[SettingKeyInvoiceMinAmountCNY]); raw != "" {
		if parsed, pErr := strconv.ParseFloat(raw, 64); pErr == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed >= 0.01 {
			minAmountCNY = parsed
		}
	}

	encAPIKey := strings.TrimSpace(vals[SettingKeyInvoiceAPIKey])
	encWebhookSecret := strings.TrimSpace(vals[SettingKeyInvoiceWebhookSecret])

	res := &invoiceResolvedConfig{
		InvoiceConfig: InvoiceConfig{
			Enabled:                 vals[SettingKeyInvoiceEnabled] == "true",
			APIBaseURL:              strings.TrimSpace(vals[SettingKeyInvoiceAPIBaseURL]),
			APIKeyConfigured:        encAPIKey != "",
			FeeSurchargePercent:     surcharge,
			CNYToBalanceRate:        cnyToBalanceRate,
			DefaultItem:             defaultItem,
			MinAmountCNY:            minAmountCNY,
			WebhookURL:              strings.TrimSpace(vals[SettingKeyInvoiceWebhookURL]),
			WebhookSecretConfigured: encWebhookSecret != "",
		},
	}

	if decryptSecrets {
		if encAPIKey != "" {
			plain, decErr := payment.DecryptProviderConfig(encAPIKey, s.encryptionKey)
			if decErr != nil {
				return nil, fmt.Errorf("decrypt invoice api key: %w", decErr)
			}
			res.APIKey = strings.TrimSpace(plain)
		}
		if encWebhookSecret != "" {
			plain, decErr := payment.DecryptProviderConfig(encWebhookSecret, s.encryptionKey)
			if decErr != nil {
				return nil, fmt.Errorf("decrypt invoice webhook secret: %w", decErr)
			}
			res.WebhookSecret = strings.TrimSpace(plain)
		}
	}

	return res, nil
}

// UpdateConfig validates and persists invoice settings with encryption, cluster-wide config locking,
// active-upstream protection, and credential-origin binding.
func (s *InvoiceService) UpdateConfig(ctx context.Context, req UpdateInvoiceConfigRequest) (*InvoiceConfig, error) {
	if s == nil || s.settingRepo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "setting repository unavailable")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	var result *InvoiceConfig
	err := s.withConfigLock(ctx, func(lockCtx context.Context) error {
		cfg, innerErr := s.updateConfigLocked(lockCtx, req)
		if innerErr != nil {
			return innerErr
		}
		result = cfg
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *InvoiceService) withConfigLock(ctx context.Context, fn func(context.Context) error) error {
	if s != nil && s.repo != nil {
		return s.repo.WithConfigLock(ctx, fn)
	}
	return fn(ctx)
}

func (s *InvoiceService) updateConfigLocked(ctx context.Context, req UpdateInvoiceConfigRequest) (*InvoiceConfig, error) {
	current, err := s.getResolvedConfig(ctx, false)
	if err != nil {
		return nil, err
	}

	updates := make(map[string]string)
	nextBaseURL := current.APIBaseURL
	originChanged := false

	if req.APIBaseURL != nil {
		raw := strings.TrimSpace(*req.APIBaseURL)
		if raw == "" {
			nextBaseURL = ""
			updates[SettingKeyInvoiceAPIBaseURL] = ""
			if current.APIBaseURL != "" {
				originChanged = true
			}
		} else {
			normalized, normErr := invoice.NormalizeBaseURL(raw, s.allowPrivateForTest)
			if normErr != nil {
				return nil, infraerrors.BadRequest("INVALID_INVOICE_BASE_URL", normErr.Error())
			}
			if current.APIBaseURL != "" && invoice.BaseURLOrigin(current.APIBaseURL) != invoice.BaseURLOrigin(normalized) {
				originChanged = true
			}
			nextBaseURL = normalized
			updates[SettingKeyInvoiceAPIBaseURL] = normalized
		}
	}

	// Credential-origin binding: changing the upstream origin without supplying a new
	// secret clears previously encrypted credentials so they can never be replayed to a new host.
	clearedKey := req.ClearAPIKey != nil && *req.ClearAPIKey
	newAPIKeyProvided := !clearedKey && req.APIKey != nil && strings.TrimSpace(*req.APIKey) != ""

	// Guard against changing upstream origin or rotating/clearing credentials while in-flight
	// or unresolved upstream requests exist, preventing stranded reservations or cross-account double issuance.
	if (originChanged || clearedKey || newAPIKeyProvided) && s.repo != nil {
		activeCount, countErr := s.repo.CountActiveUpstreamInvoices(ctx)
		if countErr != nil {
			return nil, fmt.Errorf("check active upstream invoices: %w", countErr)
		}
		if activeCount > 0 {
			return nil, infraerrors.Conflict(
				"INVOICE_ACTIVE_UPSTREAM_REQUESTS",
				"cannot change upstream base URL or API key while upstream invoice requests are still in progress or unresolved",
			)
		}
	}

	if clearedKey {
		updates[SettingKeyInvoiceAPIKey] = ""
	} else if newAPIKeyProvided {
		enc, encErr := s.encryptInvoiceSecret(strings.TrimSpace(*req.APIKey))
		if encErr != nil {
			return nil, encErr
		}
		updates[SettingKeyInvoiceAPIKey] = enc
	} else if originChanged {
		updates[SettingKeyInvoiceAPIKey] = ""
	}

	newWebhookSecretProvided := req.WebhookSecret != nil && strings.TrimSpace(*req.WebhookSecret) != ""
	if newWebhookSecretProvided {
		enc, encErr := s.encryptInvoiceSecret(strings.TrimSpace(*req.WebhookSecret))
		if encErr != nil {
			return nil, encErr
		}
		updates[SettingKeyInvoiceWebhookSecret] = enc
	} else if originChanged {
		updates[SettingKeyInvoiceWebhookSecret] = ""
		updates[SettingKeyInvoiceWebhookURL] = ""
	}

	if req.FeeSurchargePercent != nil {
		v := *req.FeeSurchargePercent
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
			return nil, infraerrors.BadRequest("INVALID_INVOICE_SURCHARGE", "invoice surcharge percent must be between 0 and 100")
		}
		d := decimal.NewFromFloat(v)
		if !d.Equal(d.Round(2)) {
			return nil, infraerrors.BadRequest("INVALID_INVOICE_SURCHARGE", "invoice surcharge percent allows at most 2 decimal places")
		}
		updates[SettingKeyInvoiceFeeSurchargePercent] = d.String()
	}

	if req.CNYToBalanceRate != nil {
		v := *req.CNYToBalanceRate
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, infraerrors.BadRequest("INVALID_INVOICE_CONVERSION_RATE", "cny to balance rate must be 0 (auto) or positive")
		}
		d := decimal.NewFromFloat(v)
		if v > 0 && d.Round(8).LessThanOrEqual(decimal.Zero) {
			return nil, infraerrors.BadRequest("INVALID_INVOICE_CONVERSION_RATE", "cny to balance rate must remain positive at 8 decimal places (or 0 for auto)")
		}
		updates[SettingKeyInvoiceCNYToBalanceRate] = d.String()
	}

	if req.DefaultItem != nil {
		item := strings.TrimSpace(*req.DefaultItem)
		if item == "" {
			item = DefaultInvoiceItem
		}
		if len([]rune(item)) > 200 {
			return nil, infraerrors.BadRequest("INVALID_INVOICE_DEFAULT_ITEM", "default invoice item must be at most 200 characters")
		}
		updates[SettingKeyInvoiceDefaultItem] = item
	}

	if req.MinAmountCNY != nil {
		v := *req.MinAmountCNY
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0.01 {
			return nil, infraerrors.BadRequest("INVALID_INVOICE_MIN_AMOUNT", "minimum invoice amount must be at least 0.01 CNY")
		}
		updates[SettingKeyInvoiceMinAmountCNY] = decimal.NewFromFloat(v).Round(2).StringFixed(2)
	}

	hasKeyAfter := !clearedKey && ((current.APIKeyConfigured && !originChanged) || newAPIKeyProvided)
	configIncomplete := strings.TrimSpace(nextBaseURL) == "" || !hasKeyAfter
	if req.Enabled != nil {
		if *req.Enabled {
			if configIncomplete {
				return nil, infraerrors.BadRequest("INVOICE_CONFIG_INCOMPLETE", "configure invoice API base URL and API key before enabling invoice feature")
			}
			updates[SettingKeyInvoiceEnabled] = "true"
		} else {
			updates[SettingKeyInvoiceEnabled] = "false"
		}
	} else if current.Enabled && configIncomplete {
		// Automatically disable invoice entrypoints when origin change or key clearing leaves config incomplete.
		updates[SettingKeyInvoiceEnabled] = "false"
	}

	if len(updates) > 0 {
		if err := s.settingRepo.SetMultiple(ctx, updates); err != nil {
			return nil, fmt.Errorf("save invoice config: %w", err)
		}
		s.InvalidateOptionsCache()
		if s.settingService != nil {
			s.settingService.notifySettingsChanged()
			s.settingService.broadcastSettingsChanged(ctx)
		}
	}

	return s.GetConfig(ctx)
}

func (s *InvoiceService) encryptInvoiceSecret(plaintext string) (string, error) {
	if len(s.encryptionKey) != payment.AES256KeySize {
		return "", infraerrors.InternalServer("ENCRYPTION_KEY_UNAVAILABLE", "persistent encryption key is not configured; cannot store invoice secrets")
	}
	encrypted, err := payment.EncryptProviderConfig(plaintext, s.encryptionKey)
	if err != nil {
		return "", infraerrors.InternalServer("SECRET_ENCRYPTION_FAILED", "failed to encrypt invoice secret").WithCause(err)
	}
	return encrypted, nil
}
