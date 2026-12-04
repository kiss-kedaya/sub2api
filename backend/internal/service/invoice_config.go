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

// ValidateConfigUpdate pre-validates an invoice settings patch without mutating persisted settings.
// Used by the composite system settings endpoint so invalid invoice patches fail before committing
// unrelated general or payment settings.
func (s *InvoiceService) ValidateConfigUpdate(ctx context.Context, req UpdateInvoiceConfigRequest) error {
	if s == nil || s.settingRepo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "setting repository unavailable")
	}
	_, _, err := s.planConfigUpdate(ctx, req)
	return err
}

func (s *InvoiceService) planConfigUpdate(ctx context.Context, req UpdateInvoiceConfigRequest) (map[string]string, *InvoiceConfig, error) {
	current, err := s.getResolvedConfig(ctx, false)
	if err != nil {
		return nil, nil, err
	}

	updates := make(map[string]string)
	nextCfg := current.InvoiceConfig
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
				return nil, nil, infraerrors.BadRequest("INVALID_INVOICE_BASE_URL", normErr.Error())
			}
			if current.APIBaseURL != "" && invoice.BaseURLOrigin(current.APIBaseURL) != invoice.BaseURLOrigin(normalized) {
				originChanged = true
			}
			nextBaseURL = normalized
			updates[SettingKeyInvoiceAPIBaseURL] = normalized
		}
	}
	nextCfg.APIBaseURL = nextBaseURL

	// Credential-origin binding: changing the upstream origin without supplying a new
	// secret clears previously encrypted credentials so they can never be replayed to a new host.
	clearedKey := req.ClearAPIKey != nil && *req.ClearAPIKey
	newAPIKeyProvided := !clearedKey && req.APIKey != nil && strings.TrimSpace(*req.APIKey) != ""

	// Guard against stranding active reservations or double-issuing across accounts:
	// - Changing origin or clearing credentials is blocked whenever any active upstream invoice exists.
	// - Rotating a key on the SAME origin is allowed for QUEUED/PENDING recovery (e.g. revoked key),
	//   but blocked while SUBMITTING/UNKNOWN claims exist to prevent cross-account double-issuance retries.
	if s.repo != nil {
		if originChanged || clearedKey {
			activeCount, countErr := s.repo.CountActiveUpstreamInvoices(ctx)
			if countErr != nil {
				return nil, nil, fmt.Errorf("check active upstream invoices: %w", countErr)
			}
			if activeCount > 0 {
				return nil, nil, infraerrors.Conflict(
					"INVOICE_ACTIVE_UPSTREAM_REQUESTS",
					"cannot change upstream base URL or clear API key while upstream invoice requests are still in progress or unresolved",
				)
			}
		} else if newAPIKeyProvided {
			uncertainCount, countErr := s.repo.CountUncertainUpstreamInvoices(ctx)
			if countErr != nil {
				return nil, nil, fmt.Errorf("check uncertain upstream invoices: %w", countErr)
			}
			if uncertainCount > 0 {
				return nil, nil, infraerrors.Conflict(
					"INVOICE_ACTIVE_UPSTREAM_REQUESTS",
					"cannot rotate upstream API key while invoice submissions are in SUBMITTING or UNKNOWN state",
				)
			}
		}
	}

	if clearedKey {
		updates[SettingKeyInvoiceAPIKey] = ""
	} else if newAPIKeyProvided {
		enc, encErr := s.encryptInvoiceSecret(strings.TrimSpace(*req.APIKey))
		if encErr != nil {
			return nil, nil, encErr
		}
		updates[SettingKeyInvoiceAPIKey] = enc
	} else if originChanged {
		updates[SettingKeyInvoiceAPIKey] = ""
	}

	newWebhookSecretProvided := req.WebhookSecret != nil && strings.TrimSpace(*req.WebhookSecret) != ""
	if newWebhookSecretProvided {
		enc, encErr := s.encryptInvoiceSecret(strings.TrimSpace(*req.WebhookSecret))
		if encErr != nil {
			return nil, nil, encErr
		}
		updates[SettingKeyInvoiceWebhookSecret] = enc
		nextCfg.WebhookSecretConfigured = true
	} else if originChanged {
		updates[SettingKeyInvoiceWebhookSecret] = ""
		updates[SettingKeyInvoiceWebhookURL] = ""
		nextCfg.WebhookSecretConfigured = false
		nextCfg.WebhookURL = ""
	}

	if req.FeeSurchargePercent != nil {
		v := *req.FeeSurchargePercent
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
			return nil, nil, infraerrors.BadRequest("INVALID_INVOICE_SURCHARGE", "invoice surcharge percent must be between 0 and 100")
		}
		d := decimal.NewFromFloat(v)
		if !d.Equal(d.Round(2)) {
			return nil, nil, infraerrors.BadRequest("INVALID_INVOICE_SURCHARGE", "invoice surcharge percent allows at most 2 decimal places")
		}
		updates[SettingKeyInvoiceFeeSurchargePercent] = d.String()
		nextCfg.FeeSurchargePercent, _ = d.Float64()
	}

	if req.CNYToBalanceRate != nil {
		v := *req.CNYToBalanceRate
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, nil, infraerrors.BadRequest("INVALID_INVOICE_CONVERSION_RATE", "cny to balance rate must be 0 (auto) or positive")
		}
		d := decimal.NewFromFloat(v)
		if v > 0 && d.Round(8).LessThanOrEqual(decimal.Zero) {
			return nil, nil, infraerrors.BadRequest("INVALID_INVOICE_CONVERSION_RATE", "cny to balance rate must remain positive at 8 decimal places (or 0 for auto)")
		}
		if d.Round(8).GreaterThanOrEqual(decimal.New(1, 12)) {
			return nil, nil, infraerrors.BadRequest("INVALID_INVOICE_CONVERSION_RATE", "cny to balance rate must be less than 1000000000000")
		}
		updates[SettingKeyInvoiceCNYToBalanceRate] = d.String()
		nextCfg.CNYToBalanceRate, _ = d.Float64()
	}

	if req.DefaultItem != nil {
		item := strings.TrimSpace(*req.DefaultItem)
		if item == "" {
			item = DefaultInvoiceItem
		}
		if len([]rune(item)) > 200 {
			return nil, nil, infraerrors.BadRequest("INVALID_INVOICE_DEFAULT_ITEM", "default invoice item must be at most 200 characters")
		}
		updates[SettingKeyInvoiceDefaultItem] = item
		nextCfg.DefaultItem = item
	}

	if req.MinAmountCNY != nil {
		v := *req.MinAmountCNY
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0.01 {
			return nil, nil, infraerrors.BadRequest("INVALID_INVOICE_MIN_AMOUNT", "minimum invoice amount must be at least 0.01 CNY")
		}
		d := decimal.NewFromFloat(v).Round(2)
		updates[SettingKeyInvoiceMinAmountCNY] = d.StringFixed(2)
		nextCfg.MinAmountCNY, _ = d.Float64()
	}

	hasKeyAfter := !clearedKey && ((current.APIKeyConfigured && !originChanged) || newAPIKeyProvided)
	nextCfg.APIKeyConfigured = hasKeyAfter
	configIncomplete := strings.TrimSpace(nextBaseURL) == "" || !hasKeyAfter
	if req.Enabled != nil {
		if *req.Enabled {
			if configIncomplete {
				return nil, nil, infraerrors.BadRequest("INVOICE_CONFIG_INCOMPLETE", "configure invoice API base URL and API key before enabling invoice feature")
			}
			updates[SettingKeyInvoiceEnabled] = "true"
			nextCfg.Enabled = true
		} else {
			updates[SettingKeyInvoiceEnabled] = "false"
			nextCfg.Enabled = false
		}
	} else if current.Enabled && configIncomplete {
		// Automatically disable invoice entrypoints when origin change or key clearing leaves config incomplete.
		updates[SettingKeyInvoiceEnabled] = "false"
		nextCfg.Enabled = false
	}

	return updates, &nextCfg, nil
}

func (s *InvoiceService) updateConfigLocked(ctx context.Context, req UpdateInvoiceConfigRequest) (*InvoiceConfig, error) {
	updates, nextCfg, err := s.planConfigUpdate(ctx, req)
	if err != nil {
		return nil, err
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

	// Return the committed sanitized config directly so a transient post-write read glitch
	// cannot report an already-committed update as failed.
	return nextCfg, nil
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
