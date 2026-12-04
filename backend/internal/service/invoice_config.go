package service

import (
	"context"
	"encoding/json"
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
	ErrInvoiceDisabled              = infraerrors.Forbidden("INVOICE_DISABLED", "invoice feature is currently disabled")
	ErrInvoiceNotConfigured         = infraerrors.ServiceUnavailable("INVOICE_NOT_CONFIGURED", "invoice upstream service is not configured")
	ErrInvoiceInvalidOrderRatio     = infraerrors.BadRequest("INVOICE_INVALID_ORDER_RATIO", "unable to determine balance conversion ratio for selected orders")
	ErrInvoiceOrderAlreadyUsed      = infraerrors.Conflict("ORDER_ALREADY_INVOICED", "one or more selected orders are already linked to an active invoice request")
	ErrInvoiceOrderHasActive        = infraerrors.Conflict("ORDER_HAS_ACTIVE_INVOICE", "order is linked to an active invoice request and cannot be refunded")
	ErrInvoiceIdempConflict         = infraerrors.Conflict("INVOICE_IDEMPOTENCY_CONFLICT", "idempotency key already used with different invoice parameters")
	ErrInvoiceKeyAccountMismatch    = infraerrors.Conflict("INVOICE_KEY_ACCOUNT_MISMATCH", "new API key does not have access to active upstream invoice records")
	ErrInvoiceConfigConflict        = infraerrors.Conflict("INVOICE_CONFIG_CONFLICT", "invoice configuration changed concurrently; please retry")
	ErrInvoiceWebhookSyncInProgress = infraerrors.Conflict("INVOICE_WEBHOOK_SYNC_IN_PROGRESS", "another webhook synchronization is currently in progress; please retry shortly")
	ErrInvoiceWebhookPersistFailed  = infraerrors.InternalServer("INVOICE_WEBHOOK_PERSIST_FAILED", "upstream webhook updated but failed to persist webhook secret; please sync webhook again")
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
	return parseResolvedInvoiceConfig(vals, s.encryptionKey, decryptSecrets)
}

func parseResolvedInvoiceConfig(vals map[string]string, encryptionKey []byte, decryptSecrets bool) (*invoiceResolvedConfig, error) {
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
			plain, decErr := payment.DecryptProviderConfig(encAPIKey, encryptionKey)
			if decErr != nil {
				return nil, fmt.Errorf("decrypt invoice api key: %w", decErr)
			}
			res.APIKey = strings.TrimSpace(plain)
		}
		if encWebhookSecret != "" {
			plain, decErr := payment.DecryptProviderConfig(encWebhookSecret, encryptionKey)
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
	_, after, err := s.UpdateConfigWithAuditSnapshot(ctx, req)
	return after, err
}

// UpdateConfigWithAuditSnapshot atomically captures the lock-consistent before/after config snapshots
// while ensuring external continuity probes run strictly outside DB transactions.
func (s *InvoiceService) UpdateConfigWithAuditSnapshot(ctx context.Context, req UpdateInvoiceConfigRequest) (*InvoiceConfig, *InvoiceConfig, error) {
	if s == nil || s.settingRepo == nil {
		return nil, nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "setting repository unavailable")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	var (
		before           *InvoiceConfig
		after            *InvoiceConfig
		committedUpdates map[string]string
		needProbe        bool
		probeBaseURL     string
		probeSample      *InvoiceRequest
	)

	err := s.withConfigLockTx(ctx, func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error {
		vals, loadErr := txRepo.GetSettingsMapTx(txCtx, invoiceConfigSettingKeys)
		if loadErr != nil {
			return fmt.Errorf("load invoice config: %w", loadErr)
		}
		current, parseErr := parseResolvedInvoiceConfig(vals, s.encryptionKey, false)
		if parseErr != nil {
			return parseErr
		}
		plan, planErr := s.planConfigUpdateLocked(txCtx, txRepo, current, req)
		if planErr != nil {
			return planErr
		}

		if !plan.originChanged && plan.newAPIKeyProvided {
			sample, sampleErr := txRepo.GetActiveUpstreamInvoiceSampleTx(txCtx)
			if sampleErr != nil {
				return fmt.Errorf("check active upstream invoice sample: %w", sampleErr)
			}
			if sample != nil {
				needProbe = true
				probeBaseURL = plan.nextBaseURL
				probeSample = sample
				return nil
			}
		}

		if len(plan.updates) > 0 {
			if saveErr := txRepo.UpsertSettingsMapTx(txCtx, plan.updates); saveErr != nil {
				return fmt.Errorf("save invoice config: %w", saveErr)
			}
		}
		beforeCopy := current.InvoiceConfig
		before = &beforeCopy
		after = plan.nextCfg
		committedUpdates = plan.updates
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	if needProbe {
		if probeErr := s.verifyKeyContinuityForSample(ctx, probeBaseURL, strings.TrimSpace(*req.APIKey), probeSample); probeErr != nil {
			return nil, nil, probeErr
		}

		err = s.withConfigLockTx(ctx, func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error {
			vals, loadErr := txRepo.GetSettingsMapTx(txCtx, invoiceConfigSettingKeys)
			if loadErr != nil {
				return fmt.Errorf("load invoice config: %w", loadErr)
			}
			current, parseErr := parseResolvedInvoiceConfig(vals, s.encryptionKey, false)
			if parseErr != nil {
				return parseErr
			}
			plan, planErr := s.planConfigUpdateLocked(txCtx, txRepo, current, req)
			if planErr != nil {
				return planErr
			}
			if plan.originChanged || invoice.BaseURLOrigin(plan.nextBaseURL) != invoice.BaseURLOrigin(probeBaseURL) {
				return ErrInvoiceConfigConflict
			}
			sample2, sampleErr := txRepo.GetActiveUpstreamInvoiceSampleTx(txCtx)
			if sampleErr != nil {
				return fmt.Errorf("re-verify active upstream invoice sample: %w", sampleErr)
			}
			if sample2 != nil && (sample2.InvoiceNo != probeSample.InvoiceNo ||
				sample2.UpstreamInvoiceID != probeSample.UpstreamInvoiceID ||
				extractSnapshotUserID(sample2.UpstreamSnapshot) != extractSnapshotUserID(probeSample.UpstreamSnapshot)) {
				return ErrInvoiceConfigConflict
			}

			if len(plan.updates) > 0 {
				if saveErr := txRepo.UpsertSettingsMapTx(txCtx, plan.updates); saveErr != nil {
					return fmt.Errorf("save invoice config: %w", saveErr)
				}
			}
			beforeCopy := current.InvoiceConfig
			before = &beforeCopy
			after = plan.nextCfg
			committedUpdates = plan.updates
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}

	if len(committedUpdates) > 0 {
		s.InvalidateOptionsCache()
		s.invalidateSettingCacheAndNotify(ctx, committedUpdates)
	}
	return before, after, nil
}

type legacyInvoiceConfigTxRepo struct {
	repo        InvoiceRepository
	settingRepo SettingRepository
}

func (r *legacyInvoiceConfigTxRepo) GetSettingsMapTx(ctx context.Context, keys []string) (map[string]string, error) {
	if r == nil || r.settingRepo == nil {
		return map[string]string{}, nil
	}
	return r.settingRepo.GetMultiple(ctx, keys)
}

func (r *legacyInvoiceConfigTxRepo) UpsertSettingsMapTx(ctx context.Context, updates map[string]string) error {
	if r == nil || r.settingRepo == nil || len(updates) == 0 {
		return nil
	}
	return r.settingRepo.SetMultiple(ctx, updates)
}

func (r *legacyInvoiceConfigTxRepo) CountActiveUpstreamInvoicesTx(ctx context.Context) (int64, error) {
	if r == nil || r.repo == nil {
		return 0, nil
	}
	return r.repo.CountActiveUpstreamInvoices(ctx)
}

func (r *legacyInvoiceConfigTxRepo) CountUncertainUpstreamInvoicesTx(ctx context.Context) (int64, error) {
	if r == nil || r.repo == nil {
		return 0, nil
	}
	return r.repo.CountUncertainUpstreamInvoices(ctx)
}

func (r *legacyInvoiceConfigTxRepo) GetActiveUpstreamInvoiceSampleTx(ctx context.Context) (*InvoiceRequest, error) {
	if r == nil || r.repo == nil {
		return nil, nil
	}
	if reader, ok := r.repo.(InvoiceActiveSampleReader); ok && reader != nil {
		return reader.GetActiveUpstreamInvoiceSample(ctx)
	}
	return nil, nil
}

func (r *legacyInvoiceConfigTxRepo) ClaimForApproveSubmitTx(ctx context.Context, id, operatorUserID int64, allowRetry bool) (*InvoiceRequest, bool, error) {
	if r == nil || r.repo == nil {
		return nil, false, ErrServiceUnavailable
	}
	return r.repo.ClaimForApproveSubmit(ctx, id, operatorUserID, allowRetry)
}

func (s *InvoiceService) withConfigLockTx(ctx context.Context, fn func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error) error {
	if s != nil && s.repo != nil {
		if provider, ok := s.repo.(InvoiceConfigTxProvider); ok && provider != nil {
			return provider.WithConfigLockTx(ctx, fn)
		}
		return s.repo.WithConfigLock(ctx, func(lockCtx context.Context) error {
			return fn(lockCtx, &legacyInvoiceConfigTxRepo{
				repo:        s.repo,
				settingRepo: s.settingRepo,
			})
		})
	}
	return fn(ctx, &legacyInvoiceConfigTxRepo{
		settingRepo: s.settingRepo,
	})
}

func (s *InvoiceService) invalidateSettingCacheAndNotify(ctx context.Context, updates map[string]string) {
	if s == nil || len(updates) == 0 {
		return
	}
	if inv, ok := s.settingRepo.(SettingCacheInvalidator); ok && inv != nil {
		keys := make([]string, 0, len(updates))
		for k := range updates {
			keys = append(keys, k)
		}
		inv.InvalidateKeys(keys...)
	}
	if s.settingService != nil {
		s.settingService.notifySettingsChanged()
		s.settingService.broadcastSettingsChanged(ctx)
	}
}

func extractSnapshotUserID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj struct {
		UserID string `json:"user_id"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	return strings.TrimSpace(obj.UserID)
}

func (s *InvoiceService) verifyKeyContinuityForSample(ctx context.Context, baseURL, newAPIKey string, sample *InvoiceRequest) error {
	if sample == nil || strings.TrimSpace(sample.InvoiceNo) == "" {
		return nil
	}
	if s == nil || s.client == nil || strings.TrimSpace(baseURL) == "" {
		return ErrInvoiceKeyAccountMismatch
	}
	snap, err := s.client.GetInvoice(ctx, baseURL, newAPIKey, sample.InvoiceNo)
	if err != nil || snap == nil {
		if err != nil {
			return ErrInvoiceKeyAccountMismatch.WithCause(err)
		}
		return ErrInvoiceKeyAccountMismatch
	}
	if orderID := strings.TrimSpace(snap.Request.OrderID); orderID != "" && orderID != strings.TrimSpace(sample.InvoiceNo) {
		return ErrInvoiceKeyAccountMismatch
	}
	if upID := strings.TrimSpace(sample.UpstreamInvoiceID); upID != "" && strings.TrimSpace(snap.ID) != upID {
		return ErrInvoiceKeyAccountMismatch
	}
	if storedUserID := extractSnapshotUserID(sample.UpstreamSnapshot); storedUserID != "" {
		if strings.TrimSpace(snap.UserID) == "" || strings.TrimSpace(snap.UserID) != storedUserID {
			return ErrInvoiceKeyAccountMismatch
		}
	}
	return nil
}

// ValidateConfigUpdate pre-validates an invoice settings patch without mutating persisted settings.
// Used by the composite system settings endpoint so invalid invoice patches fail before committing
// unrelated general or payment settings.
func (s *InvoiceService) ValidateConfigUpdate(ctx context.Context, req UpdateInvoiceConfigRequest) error {
	if s == nil || s.settingRepo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "setting repository unavailable")
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	var (
		needProbe    bool
		probeBaseURL string
		probeSample  *InvoiceRequest
	)
	err := s.withConfigLockTx(ctx, func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error {
		vals, loadErr := txRepo.GetSettingsMapTx(txCtx, invoiceConfigSettingKeys)
		if loadErr != nil {
			return fmt.Errorf("load invoice config: %w", loadErr)
		}
		current, parseErr := parseResolvedInvoiceConfig(vals, s.encryptionKey, false)
		if parseErr != nil {
			return parseErr
		}
		plan, planErr := s.planConfigUpdateLocked(txCtx, txRepo, current, req)
		if planErr != nil {
			return planErr
		}
		if !plan.originChanged && plan.newAPIKeyProvided {
			sample, sampleErr := txRepo.GetActiveUpstreamInvoiceSampleTx(txCtx)
			if sampleErr != nil {
				return fmt.Errorf("check active upstream invoice sample: %w", sampleErr)
			}
			if sample != nil {
				needProbe = true
				probeBaseURL = plan.nextBaseURL
				probeSample = sample
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	if needProbe {
		return s.verifyKeyContinuityForSample(ctx, probeBaseURL, strings.TrimSpace(*req.APIKey), probeSample)
	}
	return nil
}

type invoiceConfigPlan struct {
	updates           map[string]string
	nextCfg           *InvoiceConfig
	nextBaseURL       string
	originChanged     bool
	newAPIKeyProvided bool
}

func (s *InvoiceService) planConfigUpdateLocked(
	ctx context.Context,
	txRepo InvoiceConfigTxRepository,
	current *invoiceResolvedConfig,
	req UpdateInvoiceConfigRequest,
) (*invoiceConfigPlan, error) {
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
				return nil, infraerrors.BadRequest("INVALID_INVOICE_BASE_URL", normErr.Error())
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
	if txRepo != nil {
		if originChanged || clearedKey {
			activeCount, countErr := txRepo.CountActiveUpstreamInvoicesTx(ctx)
			if countErr != nil {
				return nil, fmt.Errorf("check active upstream invoices: %w", countErr)
			}
			if activeCount > 0 {
				return nil, infraerrors.Conflict(
					"INVOICE_ACTIVE_UPSTREAM_REQUESTS",
					"cannot change upstream base URL or clear API key while upstream invoice requests are still in progress or unresolved",
				)
			}
		} else if newAPIKeyProvided {
			uncertainCount, countErr := txRepo.CountUncertainUpstreamInvoicesTx(ctx)
			if countErr != nil {
				return nil, fmt.Errorf("check uncertain upstream invoices: %w", countErr)
			}
			if uncertainCount > 0 {
				return nil, infraerrors.Conflict(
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
		updates[SettingKeyInvoiceWebhookSyncLease] = ""
		nextCfg.WebhookSecretConfigured = true
	} else if originChanged {
		updates[SettingKeyInvoiceWebhookSecret] = ""
		updates[SettingKeyInvoiceWebhookURL] = ""
		updates[SettingKeyInvoiceWebhookSyncLease] = ""
		nextCfg.WebhookSecretConfigured = false
		nextCfg.WebhookURL = ""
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
		nextCfg.FeeSurchargePercent, _ = d.Float64()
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
		if d.Round(8).GreaterThanOrEqual(decimal.New(1, 12)) {
			return nil, infraerrors.BadRequest("INVALID_INVOICE_CONVERSION_RATE", "cny to balance rate must be less than 1000000000000")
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
			return nil, infraerrors.BadRequest("INVALID_INVOICE_DEFAULT_ITEM", "default invoice item must be at most 200 characters")
		}
		updates[SettingKeyInvoiceDefaultItem] = item
		nextCfg.DefaultItem = item
	}

	if req.MinAmountCNY != nil {
		v := *req.MinAmountCNY
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0.01 {
			return nil, infraerrors.BadRequest("INVALID_INVOICE_MIN_AMOUNT", "minimum invoice amount must be at least 0.01 CNY")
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
				return nil, infraerrors.BadRequest("INVOICE_CONFIG_INCOMPLETE", "configure invoice API base URL and API key before enabling invoice feature")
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

	return &invoiceConfigPlan{
		updates:           updates,
		nextCfg:           &nextCfg,
		nextBaseURL:       nextBaseURL,
		originChanged:     originChanged,
		newAPIKeyProvided: newAPIKeyProvided,
	}, nil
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
