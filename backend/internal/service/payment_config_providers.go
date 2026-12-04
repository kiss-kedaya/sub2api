package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	"github.com/Wei-Shaw/sub2api/ent/paymentproviderinstance"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// validateProviderConfig runs the provider's constructor to surface config-level
// errors at save time (e.g. wxpay missing certSerial), instead of only failing
// when an order is created. Returns the structured ApplicationError from the
// constructor so the frontend i18n layer can localize it.
//
// Only validates enabled instances — a disabled instance may be a half-filled
// draft the admin will complete later.
func (s *PaymentConfigService) validateProviderConfig(providerKey string, config map[string]string) error {
	_, err := provider.CreateProvider(providerKey, "_validate_", config)
	return err
}

// --- Provider Instance CRUD ---

func (s *PaymentConfigService) ListProviderInstances(ctx context.Context) ([]*dbent.PaymentProviderInstance, error) {
	return s.entClient.PaymentProviderInstance.Query().Order(paymentproviderinstance.BySortOrder()).All(ctx)
}

// ProviderInstanceResponse is the API response for a provider instance.
type ProviderInstanceResponse struct {
	ID                        int64             `json:"id"`
	ProviderKey               string            `json:"provider_key"`
	Name                      string            `json:"name"`
	Config                    map[string]string `json:"config"`
	SupportedTypes            []string          `json:"supported_types"`
	Limits                    string            `json:"limits"`
	Enabled                   bool              `json:"enabled"`
	RefundEnabled             bool              `json:"refund_enabled"`
	AllowUserRefund           bool              `json:"allow_user_refund"`
	SortOrder                 int               `json:"sort_order"`
	PaymentMode               string            `json:"payment_mode"`
	RechargeFeeRate           *float64          `json:"recharge_fee_rate"`
	BalanceRechargeMultiplier *float64          `json:"balance_recharge_multiplier"`
}

// ListProviderInstancesWithConfig returns provider instances with decrypted config.
func (s *PaymentConfigService) ListProviderInstancesWithConfig(ctx context.Context) ([]ProviderInstanceResponse, error) {
	// Admin reads double as the lazy upgrade point: a legacy plaintext row is
	// re-encrypted before it is projected back into the UI.
	s.ensureProviderConfigsMigrated(ctx)
	instances, err := s.entClient.PaymentProviderInstance.Query().
		Order(paymentproviderinstance.BySortOrder()).All(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]ProviderInstanceResponse, 0, len(instances))
	for _, inst := range instances {
		resp, responseErr := s.ProviderInstanceResponse(ctx, inst)
		if responseErr != nil {
			return nil, responseErr
		}
		result = append(result, resp)
	}
	return result, nil
}

// ProviderInstanceResponse projects an entity into the safe admin DTO. It is
// also used by create/update handlers so encrypted provider config never leaks.
func (s *PaymentConfigService) ProviderInstanceResponse(_ context.Context, inst *dbent.PaymentProviderInstance) (ProviderInstanceResponse, error) {
	if inst == nil {
		return ProviderInstanceResponse{}, fmt.Errorf("provider instance is nil")
	}
	resp := ProviderInstanceResponse{
		ID: int64(inst.ID), ProviderKey: inst.ProviderKey, Name: inst.Name,
		SupportedTypes: splitTypes(inst.SupportedTypes), Limits: inst.Limits,
		Enabled: inst.Enabled, RefundEnabled: inst.RefundEnabled, AllowUserRefund: inst.AllowUserRefund,
		SortOrder: inst.SortOrder, PaymentMode: inst.PaymentMode,
		RechargeFeeRate: inst.RechargeFeeRate, BalanceRechargeMultiplier: inst.BalanceRechargeMultiplier,
	}
	var err error
	resp.Config, err = s.decryptAndMaskConfig(inst.ProviderKey, inst.Config)
	if err != nil {
		return ProviderInstanceResponse{}, fmt.Errorf("decrypt config for instance %d: %w", inst.ID, err)
	}
	return resp, nil
}

// decryptAndMaskConfig returns the stored config with sensitive fields omitted.
// Admin UIs display masked placeholders for these; the raw values never leave
// the server. Callers that need the full config (e.g. payment runtime) must
// use decryptConfig directly.
func (s *PaymentConfigService) decryptAndMaskConfig(providerKey, encrypted string) (map[string]string, error) {
	cfg, err := s.decryptConfig(encrypted)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, nil
	}
	masked := make(map[string]string, len(cfg))
	for k, v := range cfg {
		if isSensitiveProviderConfigField(providerKey, k) {
			continue
		}
		masked[k] = v
	}
	return masked, nil
}

// pendingOrderStatuses are order statuses considered "in progress".
var pendingOrderStatuses = []string{
	payment.OrderStatusPending,
	payment.OrderStatusPaid,
	payment.OrderStatusRecharging,
}

// providerSensitiveConfigFields is the authoritative list of config keys that
// are treated as secrets per provider. Must stay in sync with the frontend
// definition at frontend/src/components/payment/providerConfig.ts
// (PROVIDER_CONFIG_FIELDS, fields with sensitive: true).
//
// Key matching is case-insensitive. Non-listed keys (e.g. appId, notifyUrl,
// stripe publishableKey) are returned in plaintext by the admin GET API.
var providerSensitiveConfigFields = map[string]map[string]struct{}{
	payment.TypeEasyPay:   {"pkey": {}},
	payment.TypeAlipay:    {"privatekey": {}, "publickey": {}, "alipaypublickey": {}},
	payment.TypeWxpay:     {"privatekey": {}, "apiv3key": {}, "publickey": {}},
	payment.TypeStripe:    {"secretkey": {}, "webhooksecret": {}},
	payment.TypeAirwallex: {"apikey": {}, "webhooksecret": {}},
	payment.TypeEpusdt:    {"secretkey": {}},
	payment.TypeCrypto:    {},
}

// providerPendingOrderProtectedConfigFields lists config keys that cannot be
// changed while the instance has in-progress orders. This includes secrets plus
// all provider identity fields that are snapshotted into orders or used by
// webhook/refund verification.
var providerPendingOrderProtectedConfigFields = map[string]map[string]struct{}{
	payment.TypeEpusdt:    {"secretkey": {}, "pid": {}, "apibase": {}, "token": {}, "network": {}, "currency": {}, "notifyurl": {}, "returnurl": {}},
	payment.TypeCrypto:    {"currency": {}},
	payment.TypeEasyPay:   {"pkey": {}, "pid": {}},
	payment.TypeAlipay:    {"privatekey": {}, "publickey": {}, "alipaypublickey": {}, "appid": {}},
	payment.TypeWxpay:     {"privatekey": {}, "apiv3key": {}, "publickey": {}, "appid": {}, "mpappid": {}, "mchid": {}, "publickeyid": {}, "certserial": {}},
	payment.TypeStripe:    {"secretkey": {}, "webhooksecret": {}, "currency": {}},
	payment.TypeAirwallex: {"clientid": {}, "apikey": {}, "webhooksecret": {}, "apibase": {}, "accountid": {}, "currency": {}},
}

// providerCanonicalConfigKeys maps lowercase provider config field names to
// their exact canonical casing read by internal/payment/provider constructors.
var providerCanonicalConfigKeys = map[string]string{
	"accountid":       "accountId",
	"alipaypublickey": "alipayPublicKey",
	"apibase":         "apiBase",
	"apikey":          "apiKey",
	"apiv3key":        "apiV3Key",
	"appid":           "appId",
	"certserial":      "certSerial",
	"cid":             "cid",
	"cidalipay":       "cidAlipay",
	"cidwxpay":        "cidWxpay",
	"clientid":        "clientId",
	"countrycode":     "countryCode",
	"currency":        "currency",
	"custommethods":   "customMethods",
	"descriptor":      "descriptor",
	"env":             "env",
	"environment":     "environment",
	"h5appname":       "h5AppName",
	"h5appurl":        "h5AppUrl",
	"issandbox":       "isSandbox",
	"mchid":           "mchId",
	"mode":            "mode",
	"mpappid":         "mpAppId",
	"network":         "network",
	"notifyurl":       "notifyUrl",
	"paymentmode":     "paymentMode",
	"pid":             "pid",
	"pkey":            "pkey",
	"privatekey":      "privateKey",
	"publickey":       "publicKey",
	"publickeyid":     "publicKeyId",
	"publishablekey":  "publishableKey",
	"returnurl":       "returnUrl",
	"sandbox":         "sandbox",
	"secretkey":       "secretKey",
	"token":           "token",
	"webhooksecret":   "webhookSecret",
}

func isSensitiveProviderConfigField(providerKey, fieldName string) bool {
	fields, ok := providerSensitiveConfigFields[providerKey]
	if !ok {
		return false
	}
	_, found := fields[strings.ToLower(strings.TrimSpace(fieldName))]
	return found
}

func hasPendingOrderProtectedConfigChange(providerKey string, currentConfig, nextConfig map[string]string) bool {
	fields, ok := providerPendingOrderProtectedConfigFields[providerKey]
	if !ok {
		return false
	}
	for fieldName := range fields {
		if providerConfigFieldValue(currentConfig, fieldName) != providerConfigFieldValue(nextConfig, fieldName) {
			return true
		}
	}
	return false
}

func providerConfigFieldValue(config map[string]string, fieldName string) string {
	target := strings.TrimSpace(fieldName)
	for key, value := range config {
		if strings.EqualFold(strings.TrimSpace(key), target) {
			return value
		}
	}
	return ""
}

func (s *PaymentConfigService) countPendingOrders(ctx context.Context, providerInstanceID int64) (int, error) {
	return s.entClient.PaymentOrder.Query().
		Where(
			paymentorder.ProviderInstanceIDEQ(strconv.FormatInt(providerInstanceID, 10)),
			paymentorder.StatusIn(pendingOrderStatuses...),
		).Count(ctx)
}

func (s *PaymentConfigService) countPendingOrdersByPlan(ctx context.Context, planID int64) (int, error) {
	return s.entClient.PaymentOrder.Query().
		Where(
			paymentorder.PlanIDEQ(planID),
			paymentorder.StatusIn(pendingOrderStatuses...),
		).Count(ctx)
}

var validProviderKeys = map[string]bool{
	payment.TypeEasyPay: true, payment.TypeAlipay: true, payment.TypeWxpay: true, payment.TypeStripe: true, payment.TypeAirwallex: true,
	payment.TypeEpusdt: true, payment.TypeCrypto: true,
}

func (s *PaymentConfigService) CreateProviderInstance(ctx context.Context, req CreateProviderInstanceRequest) (*dbent.PaymentProviderInstance, error) {
	typesStr := joinTypes(req.SupportedTypes)
	if err := validateProviderRequest(req.ProviderKey, req.Name, typesStr); err != nil {
		return nil, err
	}
	if req.ProviderKey == payment.TypeEasyPay {
		if err := validateEasyPayCustomMethods(req.Config, typesStr); err != nil {
			return nil, err
		}
	}
	if err := s.validateVisibleMethodEnablementConflicts(ctx, 0, req.ProviderKey, typesStr, req.Enabled); err != nil {
		return nil, err
	}
	if req.Enabled {
		if err := s.validateProviderConfig(req.ProviderKey, req.Config); err != nil {
			return nil, err
		}
	}
	enc, err := s.encryptConfig(req.Config)
	if err != nil {
		return nil, err
	}
	if err := validateOptionalRechargeFeeRate(req.RechargeFeeRate.Value); err != nil {
		return nil, err
	}
	if err := validateOptionalBalanceRechargeMultiplier(req.BalanceRechargeMultiplier.Value); err != nil {
		return nil, err
	}
	allowUserRefund := req.AllowUserRefund && req.RefundEnabled
	create := s.entClient.PaymentProviderInstance.Create().
		SetProviderKey(req.ProviderKey).SetName(req.Name).SetConfig(enc).
		SetSupportedTypes(typesStr).SetEnabled(req.Enabled).SetPaymentMode(req.PaymentMode).
		SetSortOrder(req.SortOrder).SetLimits(req.Limits).SetRefundEnabled(req.RefundEnabled).
		SetAllowUserRefund(allowUserRefund)
	if req.RechargeFeeRate.Present {
		create.SetNillableRechargeFeeRate(req.RechargeFeeRate.Value)
	}
	if req.BalanceRechargeMultiplier.Present {
		create.SetNillableBalanceRechargeMultiplier(req.BalanceRechargeMultiplier.Value)
	}
	return create.Save(ctx)
}

func validateProviderRequest(providerKey, name, supportedTypes string) error {
	if strings.TrimSpace(name) == "" {
		return infraerrors.BadRequest("VALIDATION_ERROR", "provider name is required")
	}
	if !validProviderKeys[providerKey] {
		return infraerrors.BadRequest("VALIDATION_ERROR", fmt.Sprintf("invalid provider key: %s", providerKey))
	}
	// supported_types can be empty (provider accepts no payment types until configured)
	return nil
}

var easyPayCustomMethodCodePattern = regexp.MustCompile(`^[a-z0-9_-]+$`)
var easyPayUpstreamMethodCodePattern = regexp.MustCompile(`^[a-z0-9_.-]+$`)

type easyPayCustomMethodConfig struct {
	Type         string `json:"type"`
	UpstreamType string `json:"upstreamType"`
	DisplayName  string `json:"displayName"`
}

func validateEasyPayCustomMethods(config map[string]string, supportedTypes string) error {
	if config == nil {
		config = map[string]string{}
	}
	raw := strings.TrimSpace(config["customMethods"])
	methods := make([]easyPayCustomMethodConfig, 0)
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &methods); err != nil {
			return infraerrors.BadRequest("VALIDATION_ERROR", "customMethods must be a JSON array")
		}
	}

	customTypes := make(map[string]struct{}, len(methods))
	for _, method := range methods {
		method.Type = strings.TrimSpace(method.Type)
		method.UpstreamType = strings.TrimSpace(method.UpstreamType)
		if method.Type == "" || method.UpstreamType == "" {
			return infraerrors.BadRequest("VALIDATION_ERROR", "customMethods upstreamType is required")
		}
		if !easyPayCustomMethodCodePattern.MatchString(method.Type) {
			return infraerrors.BadRequest("VALIDATION_ERROR", "customMethods type may only contain lowercase letters, digits, underscores, and hyphens")
		}
		if !easyPayUpstreamMethodCodePattern.MatchString(method.UpstreamType) {
			return infraerrors.BadRequest("VALIDATION_ERROR", "customMethods upstreamType may only contain lowercase letters, digits, periods, underscores, and hyphens")
		}
		if easyPayCustomMethodTypeConflictsWithBuiltin(method.Type) {
			return infraerrors.BadRequest("VALIDATION_ERROR", "customMethods type cannot start with alipay or wxpay")
		}
		if _, exists := customTypes[method.Type]; exists {
			return infraerrors.BadRequest("VALIDATION_ERROR", "duplicate customMethods type")
		}
		customTypes[method.Type] = struct{}{}
	}

	for _, supportedType := range splitTypes(supportedTypes) {
		supportedType = strings.TrimSpace(supportedType)
		if supportedType == "" || supportedType == payment.TypeAlipay || supportedType == payment.TypeWxpay {
			continue
		}
		if !easyPayCustomMethodCodePattern.MatchString(supportedType) {
			return infraerrors.BadRequest("VALIDATION_ERROR", fmt.Sprintf("supported EasyPay custom type %s may only contain lowercase letters, digits, underscores, and hyphens", supportedType))
		}
		if _, exists := customTypes[supportedType]; !exists {
			return infraerrors.BadRequest("VALIDATION_ERROR", fmt.Sprintf("supported EasyPay custom type %s has no customMethods mapping", supportedType))
		}
	}
	return nil
}

func easyPayCustomMethodTypeConflictsWithBuiltin(methodType string) bool {
	return strings.HasPrefix(methodType, payment.TypeAlipay) || strings.HasPrefix(methodType, payment.TypeWxpay)
}

// UpdateProviderInstance updates a provider instance by ID (patch semantics).
// NOTE: This function exceeds 30 lines due to per-field nil-check patch update
// boilerplate and pending-order safety checks.
func (s *PaymentConfigService) UpdateProviderInstance(ctx context.Context, id int64, req UpdateProviderInstanceRequest) (*dbent.PaymentProviderInstance, error) {
	current, err := s.entClient.PaymentProviderInstance.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load provider instance: %w", err)
	}
	var pendingOrderCount *int
	getPendingOrderCount := func() (int, error) {
		if pendingOrderCount != nil {
			return *pendingOrderCount, nil
		}
		count, err := s.countPendingOrders(ctx, id)
		if err != nil {
			return 0, fmt.Errorf("check pending orders: %w", err)
		}
		pendingOrderCount = &count
		return count, nil
	}
	nextEnabled := current.Enabled
	if req.Enabled != nil {
		nextEnabled = *req.Enabled
	}
	nextSupportedTypes := current.SupportedTypes
	if req.SupportedTypes != nil {
		nextSupportedTypes = joinTypes(req.SupportedTypes)
	}
	if err := s.validateVisibleMethodEnablementConflicts(ctx, id, current.ProviderKey, nextSupportedTypes, nextEnabled); err != nil {
		return nil, err
	}
	var mergedConfig map[string]string
	if req.Config != nil {
		currentConfig, err := s.decryptConfig(current.Config)
		if err != nil {
			return nil, fmt.Errorf("decrypt existing config: %w", err)
		}
		mergedConfig, err = s.mergeConfig(ctx, id, req.Config)
		if err != nil {
			return nil, err
		}
		if hasPendingOrderProtectedConfigChange(current.ProviderKey, currentConfig, mergedConfig) {
			count, err := getPendingOrderCount()
			if err != nil {
				return nil, err
			}
			if count > 0 {
				return nil, infraerrors.Conflict("PENDING_ORDERS", "instance has pending orders").
					WithMetadata(map[string]string{"count": strconv.Itoa(count)})
			}
		}
	}
	if req.Enabled != nil && !*req.Enabled {
		count, err := getPendingOrderCount()
		if err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, infraerrors.Conflict("PENDING_ORDERS", "instance has pending orders").
				WithMetadata(map[string]string{"count": strconv.Itoa(count)})
		}
	}
	configToValidate := mergedConfig
	if configToValidate == nil {
		configToValidate, err = s.decryptConfig(current.Config)
		if err != nil {
			return nil, fmt.Errorf("decrypt existing config: %w", err)
		}
	}
	if current.ProviderKey == payment.TypeEasyPay {
		if err := validateEasyPayCustomMethods(configToValidate, nextSupportedTypes); err != nil {
			return nil, err
		}
	}
	// Validate merged config when the instance will end up enabled.
	// This surfaces provider-level errors (e.g. wxpay missing certSerial) at save time,
	// so admins see them in the dialog instead of only when an order is created.
	finalEnabled := current.Enabled
	if req.Enabled != nil {
		finalEnabled = *req.Enabled
	}
	if finalEnabled {
		if err := s.validateProviderConfig(current.ProviderKey, configToValidate); err != nil {
			return nil, err
		}
	}
	u := s.entClient.PaymentProviderInstance.UpdateOneID(id)
	if req.Name != nil {
		u.SetName(*req.Name)
	}
	if mergedConfig != nil {
		enc, err := s.encryptConfig(mergedConfig)
		if err != nil {
			return nil, err
		}
		u.SetConfig(enc)
	}
	if req.SupportedTypes != nil {
		// Check pending orders before removing payment types
		count, err := getPendingOrderCount()
		if err != nil {
			return nil, err
		}
		if count > 0 {
			// Load current instance to compare types
			oldTypes := strings.Split(current.SupportedTypes, ",")
			newTypes := req.SupportedTypes
			for _, ot := range oldTypes {
				ot = strings.TrimSpace(ot)
				if ot == "" {
					continue
				}
				found := false
				for _, nt := range newTypes {
					if strings.TrimSpace(nt) == ot {
						found = true
						break
					}
				}
				if !found {
					return nil, infraerrors.Conflict("PENDING_ORDERS", "cannot remove payment types while instance has pending orders").
						WithMetadata(map[string]string{"count": strconv.Itoa(count)})
				}
			}
		}
		u.SetSupportedTypes(joinTypes(req.SupportedTypes))
	}
	if req.Enabled != nil {
		u.SetEnabled(*req.Enabled)
	}
	if req.SortOrder != nil {
		u.SetSortOrder(*req.SortOrder)
	}
	if req.Limits != nil {
		u.SetLimits(*req.Limits)
	}
	if req.RefundEnabled != nil {
		u.SetRefundEnabled(*req.RefundEnabled)
		// Cascade: turning off refund_enabled also disables allow_user_refund
		if !*req.RefundEnabled {
			u.SetAllowUserRefund(false)
		}
	}
	if req.AllowUserRefund != nil {
		// Only allow enabling when refund_enabled is (or will be) true
		if *req.AllowUserRefund {
			refundEnabled := false
			if req.RefundEnabled != nil {
				refundEnabled = *req.RefundEnabled
			} else {
				refundEnabled = current.RefundEnabled
			}
			if refundEnabled {
				u.SetAllowUserRefund(true)
			}
		} else {
			u.SetAllowUserRefund(false)
		}
	}
	if req.PaymentMode != nil {
		u.SetPaymentMode(*req.PaymentMode)
	}
	if req.RechargeFeeRate.Present {
		if err := validateOptionalRechargeFeeRate(req.RechargeFeeRate.Value); err != nil {
			return nil, err
		}
		if req.RechargeFeeRate.Value == nil {
			u.ClearRechargeFeeRate()
		} else {
			u.SetRechargeFeeRate(*req.RechargeFeeRate.Value)
		}
	}
	if req.BalanceRechargeMultiplier.Present {
		if err := validateOptionalBalanceRechargeMultiplier(req.BalanceRechargeMultiplier.Value); err != nil {
			return nil, err
		}
		if req.BalanceRechargeMultiplier.Value == nil {
			u.ClearBalanceRechargeMultiplier()
		} else {
			u.SetBalanceRechargeMultiplier(*req.BalanceRechargeMultiplier.Value)
		}
	}
	return u.Save(ctx)
}

// GetUserRefundEligibleInstanceIDs returns provider instance IDs that allow user refund.
func (s *PaymentConfigService) GetUserRefundEligibleInstanceIDs(ctx context.Context) ([]string, error) {
	instances, err := s.entClient.PaymentProviderInstance.Query().
		Where(
			paymentproviderinstance.RefundEnabledEQ(true),
			paymentproviderinstance.AllowUserRefundEQ(true),
		).Select(paymentproviderinstance.FieldID).All(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(instances))
	for _, inst := range instances {
		ids = append(ids, strconv.FormatInt(int64(inst.ID), 10))
	}
	return ids, nil
}

func normalizeProviderEndpointOrigin(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", true
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Hostname() == "" {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := parsed.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + host + ":" + port, true
	}
	return scheme + "://" + host, true
}

func providerConfigHasKey(cfg map[string]string, fieldName string) (string, bool) {
	target := strings.TrimSpace(fieldName)
	for k, v := range cfg {
		if strings.EqualFold(strings.TrimSpace(k), target) {
			return v, true
		}
	}
	return "", false
}

func resolveCanonicalProviderConfigKey(existing map[string]string, incomingKey string) string {
	normalized := strings.ToLower(strings.TrimSpace(incomingKey))
	if canonical, ok := providerCanonicalConfigKeys[normalized]; ok {
		return canonical
	}
	var existingMatch string
	for ek := range existing {
		if strings.ToLower(strings.TrimSpace(ek)) != normalized {
			continue
		}
		if existingMatch == "" || ek < existingMatch {
			existingMatch = ek
		}
	}
	if existingMatch != "" {
		return existingMatch
	}
	return incomingKey
}

func providerConfigOriginOrEnvChanged(existing, newConfig map[string]string) bool {
	if newAPIBase, ok := providerConfigHasKey(newConfig, "apiBase"); ok {
		oldAPIBase := providerConfigFieldValue(existing, "apiBase")
		oldOrigin, oldOK := normalizeProviderEndpointOrigin(oldAPIBase)
		newOrigin, newOK := normalizeProviderEndpointOrigin(newAPIBase)
		if !oldOK || !newOK {
			if strings.TrimSpace(oldAPIBase) != strings.TrimSpace(newAPIBase) {
				return true
			}
		} else if oldOrigin != newOrigin {
			return true
		}
	}
	for _, envField := range []string{"env", "environment", "sandbox", "isSandbox", "mode"} {
		if newVal, ok := providerConfigHasKey(newConfig, envField); ok {
			oldVal := providerConfigFieldValue(existing, envField)
			if !strings.EqualFold(strings.TrimSpace(oldVal), strings.TrimSpace(newVal)) {
				return true
			}
		}
	}
	return false
}

func validateNoDuplicateProviderConfigKeys(cfg map[string]string) error {
	seen := make(map[string]string, len(cfg))
	for k := range cfg {
		lower := strings.ToLower(strings.TrimSpace(k))
		if prev, exists := seen[lower]; exists {
			return infraerrors.BadRequest(
				"DUPLICATE_PROVIDER_CONFIG_KEY",
				fmt.Sprintf("duplicate provider config key %q (conflicts with %q)", k, prev),
			)
		}
		seen[lower] = k
	}
	return nil
}

func (s *PaymentConfigService) mergeConfig(ctx context.Context, id int64, newConfig map[string]string) (map[string]string, error) {
	if err := validateNoDuplicateProviderConfigKeys(newConfig); err != nil {
		return nil, err
	}
	inst, err := s.entClient.PaymentProviderInstance.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load existing provider: %w", err)
	}
	existing, err := s.decryptConfig(inst.Config)
	if err != nil {
		return nil, fmt.Errorf("decrypt existing config for instance %d: %w", id, err)
	}
	if existing == nil {
		existing = map[string]string{}
	}
	originOrEnvChanged := providerConfigOriginOrEnvChanged(existing, newConfig)
	if originOrEnvChanged {
		// Credential-origin binding: never carry stored secrets across a changed
		// apiBase origin or environment (e.g., EasyPay/Airwallex/EPUSDT).
		for k, oldVal := range existing {
			if !isSensitiveProviderConfigField(inst.ProviderKey, k) || strings.TrimSpace(oldVal) == "" {
				continue
			}
			newVal, _ := providerConfigHasKey(newConfig, k)
			if strings.TrimSpace(newVal) == "" {
				return nil, infraerrors.BadRequest(
					"PROVIDER_CREDENTIALS_REQUIRED",
					"provider credentials must be re-entered when changing API base origin or environment",
				)
			}
		}
		for k := range existing {
			if isSensitiveProviderConfigField(inst.ProviderKey, k) {
				delete(existing, k)
			}
		}
	}
	for k, v := range newConfig {
		// Preserve existing secrets when the client submits an empty value
		// (admin UI omits the value to indicate "leave unchanged"), as long
		// as the outbound origin/environment did not change.
		if v == "" && !originOrEnvChanged && isSensitiveProviderConfigField(inst.ProviderKey, k) {
			continue
		}
		targetKey := resolveCanonicalProviderConfigKey(existing, k)
		// Remove any non-canonical case aliases in existing so merged config
		// never retains duplicate case-insensitive keys.
		for ek := range existing {
			if ek != targetKey && strings.EqualFold(strings.TrimSpace(ek), strings.TrimSpace(targetKey)) {
				delete(existing, ek)
			}
		}
		existing[targetKey] = v
	}
	return existing, nil
}

// decryptConfig parses a stored provider config.
//
// Accepted inputs are identical to payment.DecryptProviderConfig: current
// "v2:" AES-256-GCM ciphertext, pre-plaintext legacy ciphertext, and
// pre-encryption plaintext JSON (kept readable until lazy migration rewrites
// it). Encrypted rows fail closed when the installation key is missing or the
// authentication tag does not verify; an unreadable row is reported as an error
// instead of being projected as an empty configuration.
func (s *PaymentConfigService) decryptConfig(stored string) (map[string]string, error) {
	if stored == "" {
		return nil, nil
	}
	var cfg map[string]string
	if err := json.Unmarshal([]byte(stored), &cfg); err == nil {
		return cfg, nil
	}
	plaintext, err := payment.DecryptProviderConfig(stored, s.encryptionKey)
	if err != nil {
		return nil, fmt.Errorf("payment provider config is unreadable: %w", err)
	}
	if err := json.Unmarshal([]byte(plaintext), &cfg); err != nil {
		return nil, fmt.Errorf("payment provider config is not a valid JSON object")
	}
	return cfg, nil
}

// ensureProviderConfigsMigrated runs the plaintext→encrypted migration at most
// once per process. It is safe to call from hot read paths: without a usable
// installation key it is a no-op, and the detached context keeps a client
// disconnect from interrupting a partially applied migration.
func (s *PaymentConfigService) ensureProviderConfigsMigrated(ctx context.Context) {
	if s == nil || s.entClient == nil || len(s.encryptionKey) != payment.AES256KeySize {
		return
	}
	s.legacyMigrateOnce.Do(func() {
		migrateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		s.MigrateLegacyProviderConfigs(migrateCtx)
	})
}

// MigrateLegacyProviderConfigs re-encrypts provider-instance configs that are
// still stored as pre-encryption plaintext. It is idempotent and best-effort:
// rows that cannot be parsed are left untouched for an administrator to re-save,
// and no secret material is ever logged. Runtime callers invoke it lazily on the
// first payment read; disabled instances are migrated too, so enabling one later
// cannot reintroduce plaintext storage.
func (s *PaymentConfigService) MigrateLegacyProviderConfigs(ctx context.Context) {
	if s == nil || s.entClient == nil || len(s.encryptionKey) != payment.AES256KeySize {
		return
	}
	instances, err := s.entClient.PaymentProviderInstance.Query().All(ctx)
	if err != nil {
		slog.Warn("[PaymentConfigService] legacy config migration query failed", "error", err)
		return
	}
	migrated := 0
	for _, inst := range instances {
		if inst == nil || inst.Config == "" || payment.IsEncryptedProviderConfig(inst.Config) {
			continue
		}
		var cfg map[string]string
		if err := json.Unmarshal([]byte(inst.Config), &cfg); err != nil {
			continue
		}
		encrypted, err := s.encryptConfig(cfg)
		if err != nil {
			slog.Warn("[PaymentConfigService] legacy config migration encrypt failed", "instance_id", inst.ID, "error", err)
			continue
		}
		if _, err := s.entClient.PaymentProviderInstance.UpdateOneID(inst.ID).SetConfig(encrypted).Save(ctx); err != nil {
			slog.Warn("[PaymentConfigService] legacy config migration update failed", "instance_id", inst.ID, "error", err)
			continue
		}
		migrated++
	}
	if migrated > 0 {
		slog.Info("[PaymentConfigService] provider configs migrated to encrypted storage", "count", migrated)
	}
}

func (s *PaymentConfigService) DeleteProviderInstance(ctx context.Context, id int64) error {
	count, err := s.countPendingOrders(ctx, id)
	if err != nil {
		return fmt.Errorf("check pending orders: %w", err)
	}
	if count > 0 {
		return infraerrors.Conflict("PENDING_ORDERS",
			fmt.Sprintf("this instance has %d in-progress orders and cannot be deleted — wait for orders to complete or disable the instance first", count))
	}
	return s.entClient.PaymentProviderInstance.DeleteOneID(id).Exec(ctx)
}

// encryptConfig serialises a provider config for storage using AES-256-GCM
// keyed by the installation encryption key (the same durable key that protects
// TOTP secrets). Merchant credentials therefore never reach the database as
// plaintext. Missing key material fails closed: the write is rejected instead of
// silently persisting plaintext.
func (s *PaymentConfigService) encryptConfig(cfg map[string]string) (string, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("marshal payment provider config: %w", err)
	}
	if len(s.encryptionKey) != payment.AES256KeySize {
		return "", infraerrors.ServiceUnavailable(
			"PAYMENT_ENCRYPTION_KEY_UNAVAILABLE",
			"payment config encryption key is unavailable; configure or restore TOTP_ENCRYPTION_KEY before saving payment providers",
		)
	}
	encrypted, err := payment.EncryptProviderConfig(string(data), s.encryptionKey)
	if err != nil {
		return "", fmt.Errorf("encrypt payment provider config: %w", err)
	}
	return encrypted, nil
}
