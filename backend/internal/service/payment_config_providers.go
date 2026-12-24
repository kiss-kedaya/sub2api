package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// EnvPaymentProviderAllowedHosts restricts outbound payment provider apiBase
// hostnames (comma-separated lowercase hostnames, e.g. "pay.example.com,pay2.example.org").
// When non-empty, both config save and runtime provider construction/checkout
// reject any apiBase whose parsed hostname is not in the allowlist.
const EnvPaymentProviderAllowedHosts = "PAYMENT_PROVIDER_ALLOWED_HOSTS"

func parsePaymentProviderAllowedHosts() (allowed map[string]struct{}, active bool) {
	raw := strings.TrimSpace(os.Getenv(EnvPaymentProviderAllowedHosts))
	if raw == "" {
		return nil, false
	}
	allowed = make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		host := strings.TrimSpace(part)
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
		host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if host == "" {
			continue
		}
		if strings.ContainsAny(host, "/*?@#\\ \t\r\n") {
			continue
		}
		if strings.Contains(host, ":") {
			if addr, err := netip.ParseAddr(host); err != nil {
				continue
			} else {
				host = addr.String()
			}
		}
		allowed[host] = struct{}{}
	}
	return allowed, true
}

func hasControlOrBackslashChar(raw string) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f || raw[i] == '\\' {
			return true
		}
	}
	return false
}

// validateProviderAllowedHosts enforces PAYMENT_PROVIDER_ALLOWED_HOSTS against
// every apiBase entry (case-insensitive) in config. Empty/unset env var keeps
// default behavior; non-empty env var fails closed on disallowed or malformed URLs.
func validateProviderAllowedHosts(_ string, config map[string]string) error {
	allowed, active := parsePaymentProviderAllowedHosts()
	if !active || len(config) == 0 {
		return nil
	}
	for k, rawVal := range config {
		if !strings.EqualFold(strings.TrimSpace(k), "apibase") {
			continue
		}
		trimmed := strings.TrimSpace(rawVal)
		if trimmed == "" {
			continue
		}
		if hasControlOrBackslashChar(trimmed) {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase URL is invalid under %s policy", EnvPaymentProviderAllowedHosts),
			)
		}
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Opaque != "" || parsed.User != nil {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase URL is invalid under %s policy", EnvPaymentProviderAllowedHosts),
			)
		}
		scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
		if scheme != "http" && scheme != "https" {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase scheme must be http or https under %s policy", EnvPaymentProviderAllowedHosts),
			)
		}
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
		if addr, addrErr := netip.ParseAddr(host); addrErr == nil {
			host = addr.String()
		}
		if host == "" {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase host is empty under %s policy", EnvPaymentProviderAllowedHosts),
			)
		}
		if _, ok := allowed[host]; !ok {
			return infraerrors.BadRequest(
				"PAYMENT_PROVIDER_HOST_NOT_ALLOWED",
				fmt.Sprintf("provider apiBase host %q is not in %s allowlist", host, EnvPaymentProviderAllowedHosts),
			)
		}
	}
	return nil
}

// validateProviderConfig runs the provider's constructor to surface config-level
// errors at save time (e.g. wxpay missing certSerial), instead of only failing
// when an order is created. Returns the structured ApplicationError from the
// constructor so the frontend i18n layer can localize it.
//
// Only validates enabled instances — a disabled instance may be a half-filled
// draft the admin will complete later.
func (s *PaymentConfigService) validateProviderConfig(providerKey string, config map[string]string) error {
	if err := validateProviderAllowedHosts(providerKey, config); err != nil {
		return err
	}
	_, err := provider.CreateProvider(providerKey, "_validate_", config)
	return err
}

// --- Provider Instance CRUD ---

func (s *PaymentConfigService) ListProviderInstances(ctx context.Context) ([]*PaymentProviderInstance, error) {
	return queryPaymentProviderInstanceRows(
		ctx, s.entClient,
		`SELECT `+paymentProviderInstanceColumns+` FROM payment_provider_instances ORDER BY sort_order ASC`,
	)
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
	instances, err := s.ListProviderInstances(ctx)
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
func (s *PaymentConfigService) ProviderInstanceResponse(_ context.Context, inst *PaymentProviderInstance) (ProviderInstanceResponse, error) {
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
	payment.TypeEasyPay:   {"pkey": {}, "pid": {}, "apibase": {}},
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
	args := make([]any, 0, 1+len(pendingOrderStatuses))
	args = append(args, strconv.FormatInt(providerInstanceID, 10))
	for _, st := range pendingOrderStatuses {
		args = append(args, st)
	}
	query := fmt.Sprintf(
		`SELECT COUNT(*) FROM payment_orders WHERE provider_instance_id = $1 AND status IN (%s)`,
		paymentSQLPlaceholders(2, len(pendingOrderStatuses)),
	)
	return paymentQueryCount(ctx, s.entClient, query, args...)
}

func (s *PaymentConfigService) countPendingOrdersByPlan(ctx context.Context, planID int64) (int, error) {
	args := make([]any, 0, 1+len(pendingOrderStatuses))
	args = append(args, planID)
	for _, st := range pendingOrderStatuses {
		args = append(args, st)
	}
	query := fmt.Sprintf(
		`SELECT COUNT(*) FROM payment_orders WHERE plan_id = $1 AND status IN (%s)`,
		paymentSQLPlaceholders(2, len(pendingOrderStatuses)),
	)
	return paymentQueryCount(ctx, s.entClient, query, args...)
}

var validProviderKeys = map[string]bool{
	payment.TypeEasyPay: true, payment.TypeAlipay: true, payment.TypeWxpay: true, payment.TypeStripe: true, payment.TypeAirwallex: true,
	payment.TypeEpusdt: true, payment.TypeCrypto: true,
}

func (s *PaymentConfigService) CreateProviderInstance(ctx context.Context, req CreateProviderInstanceRequest) (*PaymentProviderInstance, error) {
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
	if err := validateProviderAllowedHosts(req.ProviderKey, req.Config); err != nil {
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
	inst := &PaymentProviderInstance{
		ProviderKey:     req.ProviderKey,
		Name:            req.Name,
		Config:          enc,
		SupportedTypes:  typesStr,
		Enabled:         req.Enabled,
		PaymentMode:     req.PaymentMode,
		SortOrder:       req.SortOrder,
		Limits:          req.Limits,
		RefundEnabled:   req.RefundEnabled,
		AllowUserRefund: allowUserRefund,
	}
	if req.RechargeFeeRate.Present {
		inst.RechargeFeeRate = req.RechargeFeeRate.Value
	}
	if req.BalanceRechargeMultiplier.Present {
		inst.BalanceRechargeMultiplier = req.BalanceRechargeMultiplier.Value
	}
	return CreatePaymentProviderInstance(ctx, s.entClient, inst)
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
func (s *PaymentConfigService) UpdateProviderInstance(ctx context.Context, id int64, req UpdateProviderInstanceRequest) (*PaymentProviderInstance, error) {
	current, err := GetPaymentProviderInstanceByID(ctx, s.entClient, id)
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
	if req.Config != nil || finalEnabled {
		if err := validateProviderAllowedHosts(current.ProviderKey, configToValidate); err != nil {
			return nil, err
		}
	}
	if finalEnabled {
		if err := s.validateProviderConfig(current.ProviderKey, configToValidate); err != nil {
			return nil, err
		}
	}
	setClauses := make([]string, 0, 12)
	args := make([]any, 0, 13)
	addField := func(column string, value any) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	if req.Name != nil {
		addField("name", *req.Name)
	}
	if mergedConfig != nil {
		enc, err := s.encryptConfig(mergedConfig)
		if err != nil {
			return nil, err
		}
		addField("config", enc)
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
		addField("supported_types", joinTypes(req.SupportedTypes))
	}
	if req.Enabled != nil {
		addField("enabled", *req.Enabled)
	}
	if req.SortOrder != nil {
		addField("sort_order", *req.SortOrder)
	}
	if req.Limits != nil {
		addField("limits", *req.Limits)
	}
	var allowUserRefundUpdate *bool
	if req.RefundEnabled != nil {
		addField("refund_enabled", *req.RefundEnabled)
		// Cascade: turning off refund_enabled also disables allow_user_refund
		if !*req.RefundEnabled {
			v := false
			allowUserRefundUpdate = &v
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
				v := true
				allowUserRefundUpdate = &v
			}
		} else {
			v := false
			allowUserRefundUpdate = &v
		}
	}
	if allowUserRefundUpdate != nil {
		addField("allow_user_refund", *allowUserRefundUpdate)
	}
	if req.PaymentMode != nil {
		addField("payment_mode", *req.PaymentMode)
	}
	if req.RechargeFeeRate.Present {
		if err := validateOptionalRechargeFeeRate(req.RechargeFeeRate.Value); err != nil {
			return nil, err
		}
		if req.RechargeFeeRate.Value == nil {
			setClauses = append(setClauses, "recharge_fee_rate = NULL")
		} else {
			addField("recharge_fee_rate", *req.RechargeFeeRate.Value)
		}
	}
	if req.BalanceRechargeMultiplier.Present {
		if err := validateOptionalBalanceRechargeMultiplier(req.BalanceRechargeMultiplier.Value); err != nil {
			return nil, err
		}
		if req.BalanceRechargeMultiplier.Value == nil {
			setClauses = append(setClauses, "balance_recharge_multiplier = NULL")
		} else {
			addField("balance_recharge_multiplier", *req.BalanceRechargeMultiplier.Value)
		}
	}
	addField("updated_at", time.Now().UTC())
	args = append(args, id)
	query := fmt.Sprintf(
		`UPDATE payment_provider_instances SET %s WHERE id = $%d RETURNING %s`,
		strings.Join(setClauses, ", "),
		len(args),
		paymentProviderInstanceColumns,
	)
	return querySinglePaymentProviderInstance(ctx, s.entClient, query, args...)
}

// GetUserRefundEligibleInstanceIDs returns provider instance IDs that allow user refund.
func (s *PaymentConfigService) GetUserRefundEligibleInstanceIDs(ctx context.Context) (ids []string, err error) {
	rows, err := s.entClient.QueryContext(
		ctx,
		`SELECT id FROM payment_provider_instances WHERE refund_enabled = TRUE AND allow_user_refund = TRUE`,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	ids = make([]string, 0)
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		ids = append(ids, strconv.FormatInt(id, 10))
	}
	if err = rows.Err(); err != nil {
		return nil, err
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
	inst, err := GetPaymentProviderInstanceByID(ctx, s.entClient, id)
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
// By default (PAYMENT_CONFIG_ALLOW_PLAINTEXT_FALLBACK unset/false), only
// encrypted rows ("v2:" AES-256-GCM ciphertext or legacy iv:authTag:ciphertext)
// are accepted and plaintext JSON fails closed. When
// PAYMENT_CONFIG_ALLOW_PLAINTEXT_FALLBACK=true is explicitly set for a legacy
// upgrade, pre-encryption plaintext JSON remains readable for lazy migration.
// Encrypted rows always fail closed when the installation key is missing or the
// authentication tag does not verify.
func (s *PaymentConfigService) decryptConfig(stored string) (map[string]string, error) {
	if stored == "" {
		return nil, nil
	}
	var cfg map[string]string
	if !payment.IsEncryptedProviderConfig(stored) {
		if !payment.PaymentConfigAllowPlaintextFallback() {
			return nil, fmt.Errorf("payment provider config is unreadable: %w", payment.ErrProviderConfigPlaintextDisallowed)
		}
		if err := json.Unmarshal([]byte(stored), &cfg); err == nil {
			return cfg, nil
		}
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

// parseLegacyPlaintextProviderConfig parses a pre-encryption plaintext JSON row
// ONLY during explicit one-time migration (MigrateLegacyProviderConfigs).
func parseLegacyPlaintextProviderConfig(stored string) (map[string]string, bool) {
	if stored == "" || payment.IsEncryptedProviderConfig(stored) {
		return nil, false
	}
	var cfg map[string]string
	if err := json.Unmarshal([]byte(stored), &cfg); err != nil {
		return nil, false
	}
	return cfg, true
}

// ensureProviderConfigsMigrated runs the plaintext→encrypted migration at most
// once per process when PAYMENT_CONFIG_ALLOW_PLAINTEXT_FALLBACK=true is enabled.
// When plaintext fallback is disabled (the default), lazy auto-migration is
// skipped so attacker-injected plaintext DB rows can never be automatically
// sealed with the installation encryption key.
func (s *PaymentConfigService) ensureProviderConfigsMigrated(ctx context.Context) {
	if !payment.PaymentConfigAllowPlaintextFallback() {
		return
	}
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
// and no secret material is ever logged. Runtime callers invoke it lazily only
// when PAYMENT_CONFIG_ALLOW_PLAINTEXT_FALLBACK=true; operators can also invoke
// it directly during one-time legacy migrations.
func (s *PaymentConfigService) MigrateLegacyProviderConfigs(ctx context.Context) {
	if s == nil || s.entClient == nil || len(s.encryptionKey) != payment.AES256KeySize {
		return
	}
	instances, err := queryPaymentProviderInstanceRows(
		ctx, s.entClient,
		`SELECT `+paymentProviderInstanceColumns+` FROM payment_provider_instances`,
	)
	if err != nil {
		slog.Warn("[PaymentConfigService] legacy config migration query failed", "error", err)
		return
	}
	migrated := 0
	for _, inst := range instances {
		if inst == nil {
			continue
		}
		cfg, ok := parseLegacyPlaintextProviderConfig(inst.Config)
		if !ok {
			continue
		}
		encrypted, err := s.encryptConfig(cfg)
		if err != nil {
			slog.Warn("[PaymentConfigService] legacy config migration encrypt failed", "instance_id", inst.ID, "error", err)
			continue
		}
		if _, err := s.entClient.ExecContext(
			ctx,
			`UPDATE payment_provider_instances SET config = $1, updated_at = $2 WHERE id = $3`,
			encrypted, time.Now().UTC(), inst.ID,
		); err != nil {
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
	affected, err := paymentExecRowsAffected(ctx, s.entClient, `DELETE FROM payment_provider_instances WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if affected == 0 {
		return infraerrors.NotFound("PROVIDER_INSTANCE_NOT_FOUND", "payment provider instance not found")
	}
	return nil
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
