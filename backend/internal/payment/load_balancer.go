package payment

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
)

// Strategy represents a load balancing strategy for provider instance selection.
type Strategy string

const (
	StrategyRoundRobin  Strategy = "round-robin"
	StrategyLeastAmount Strategy = "least-amount"
)

// ChannelLimits holds limits for a single payment channel within a provider instance.
type ChannelLimits struct {
	DailyLimit float64 `json:"dailyLimit,omitempty"`
	SingleMin  float64 `json:"singleMin,omitempty"`
	SingleMax  float64 `json:"singleMax,omitempty"`
}

// InstanceLimits holds per-channel limits for a provider instance (JSON).
type InstanceLimits map[string]ChannelLimits

// LoadBalancer selects a provider instance for a given payment type.
type LoadBalancer interface {
	GetInstanceConfig(ctx context.Context, instanceID int64) (map[string]string, error)
	SelectInstance(ctx context.Context, providerKey string, paymentType PaymentType, strategy Strategy, orderAmount float64) (*InstanceSelection, error)
}

// DefaultLoadBalancer implements LoadBalancer using database queries.
type DefaultLoadBalancer struct {
	db            *dbent.Client
	encryptionKey []byte
	counter       atomic.Uint64
}

type contextKey string

const wxpayJSAPIAppIDContextKey contextKey = "payment.wxpay.jsapi_app_id"

// NewDefaultLoadBalancer creates a new load balancer.
func NewDefaultLoadBalancer(db *dbent.Client, encryptionKey []byte) *DefaultLoadBalancer {
	return &DefaultLoadBalancer{db: db, encryptionKey: encryptionKey}
}

func WithWxpayJSAPIAppID(ctx context.Context, appID string) context.Context {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return ctx
	}
	return context.WithValue(ctx, wxpayJSAPIAppIDContextKey, appID)
}

func wxpayJSAPIAppIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	appID, _ := ctx.Value(wxpayJSAPIAppIDContextKey).(string)
	return strings.TrimSpace(appID)
}

type providerInstanceRow struct {
	ID                        int64
	ProviderKey               string
	Name                      string
	Config                    string
	SupportedTypes            string
	Enabled                   bool
	PaymentMode               string
	SortOrder                 int
	Limits                    string
	RefundEnabled             bool
	AllowUserRefund           bool
	RechargeFeeRate           *float64
	BalanceRechargeMultiplier *float64
	decryptedConfig           map[string]string
	hasDecryptedConfig        bool
}

// instanceCandidate pairs an instance with its pre-fetched daily usage.
type instanceCandidate struct {
	inst      *providerInstanceRow
	dailyUsed float64 // includes PENDING orders
}

// SelectInstance picks an enabled instance for the given provider key and payment type.
//
// Flow:
//  1. Query all enabled instances for providerKey, filter by supported paymentType
//  2. Drop instances this process cannot actually charge through: undecryptable
//     config or an apiBase host rejected by PAYMENT_PROVIDER_ALLOWED_HOSTS
//  3. Batch-query daily usage (PENDING + PAID + COMPLETED + RECHARGING) for survivors
//  4. Filter out instances where: single-min/max violated OR daily remaining < orderAmount
//  5. Pick from survivors using the configured strategy (round-robin / least-amount)
//  6. If all filtered out, fall back to full list (let the provider itself reject)
//
// Step 2 must run before selection: ranking an unusable instance first used to
// fail checkout even when another enabled instance was healthy.
func (lb *DefaultLoadBalancer) SelectInstance(
	ctx context.Context,
	providerKey string,
	paymentType PaymentType,
	strategy Strategy,
	orderAmount float64,
) (*InstanceSelection, error) {
	// Step 1: query enabled instances matching payment type.
	instances, err := lb.queryEnabledInstances(ctx, providerKey, paymentType)
	if err != nil {
		return nil, err
	}

	// Step 2: keep only instances this process can actually create a payment with.
	instances = lb.filterSelectableInstances(providerKey, paymentType, instances)

	// Step 3: batch-fetch daily usage for all candidates.
	candidates := lb.attachDailyUsage(ctx, instances)

	// Step 4: filter by limits.
	available := filterByLimits(candidates, paymentType, orderAmount)
	if len(available) == 0 {
		slog.Warn("all instances exceeded limits, using full candidate list",
			"provider", providerKey, "payment_type", paymentType,
			"order_amount", orderAmount, "count", len(candidates))
		available = candidates
	}

	// Step 5: pick by strategy.
	selected := lb.pickByStrategy(available, strategy)
	return lb.buildSelection(selected.inst)
}

// filterSelectableInstances drops candidates whose stored config cannot produce
// a usable provider: unreadable ciphertext/plaintext or an apiBase host outside
// the operator allowlist. Checkout, QueryOrder, and refund all fail closed on
// such rows, so selecting one would only turn a healthy deployment into a
// failed order. When nothing survives, the unfiltered list is returned so the
// caller still gets the specific provider error instead of a generic
// "no instance" answer.
func (lb *DefaultLoadBalancer) filterSelectableInstances(
	providerKey string,
	paymentType PaymentType,
	instances []*providerInstanceRow,
) []*providerInstanceRow {
	if len(instances) == 0 {
		return instances
	}
	allowedHosts, allowlistActive := ParseProviderAllowedHosts()
	selectable := make([]*providerInstanceRow, 0, len(instances))
	for _, inst := range instances {
		if inst == nil {
			continue
		}
		config, err := lb.cachedDecryptConfig(inst)
		if err != nil {
			slog.Warn("skip provider instance with unreadable config during selection",
				"provider", inst.ProviderKey, "instance_id", inst.ID, "error", err)
			continue
		}
		if err := validateProviderAllowedHostsWithSet(config, allowedHosts, allowlistActive); err != nil {
			slog.Warn("skip provider instance blocked by apiBase allowlist during selection",
				"provider", inst.ProviderKey, "instance_id", inst.ID, "error", err)
			continue
		}
		selectable = append(selectable, inst)
	}
	if len(selectable) == 0 {
		slog.Error("no selectable provider instance: every candidate has unreadable config or a disallowed apiBase host",
			"provider", providerKey, "payment_type", paymentType, "count", len(instances))
		return instances
	}
	return selectable
}

// queryEnabledInstances returns enabled instances that support paymentType.
// When providerKey is non-empty, only instances with that provider key are considered.
// When providerKey is empty, instances across all providers are considered,
// enabling cross-provider load balancing (e.g. EasyPay + Alipay direct for "alipay").
func (lb *DefaultLoadBalancer) queryEnabledInstances(
	ctx context.Context,
	providerKey string,
	paymentType PaymentType,
) ([]*providerInstanceRow, error) {
	query := `SELECT id, provider_key, name, config, supported_types, enabled, payment_mode,
		sort_order, limits, refund_enabled, allow_user_refund,
		recharge_fee_rate, balance_recharge_multiplier
		FROM payment_provider_instances
		WHERE enabled = TRUE`
	args := make([]any, 0, 1)
	if providerKey != "" {
		query += ` AND provider_key = $1`
		args = append(args, providerKey)
	}
	query += ` ORDER BY sort_order ASC`

	rows, err := lb.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query provider instances: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var instances []*providerInstanceRow
	for rows.Next() {
		var (
			inst            providerInstanceRow
			rechargeFeeRate sql.NullFloat64
			balanceMult     sql.NullFloat64
		)
		if scanErr := rows.Scan(
			&inst.ID,
			&inst.ProviderKey,
			&inst.Name,
			&inst.Config,
			&inst.SupportedTypes,
			&inst.Enabled,
			&inst.PaymentMode,
			&inst.SortOrder,
			&inst.Limits,
			&inst.RefundEnabled,
			&inst.AllowUserRefund,
			&rechargeFeeRate,
			&balanceMult,
		); scanErr != nil {
			return nil, fmt.Errorf("scan provider instances: %w", scanErr)
		}
		if rechargeFeeRate.Valid {
			v := rechargeFeeRate.Float64
			inst.RechargeFeeRate = &v
		}
		if balanceMult.Valid {
			v := balanceMult.Float64
			inst.BalanceRechargeMultiplier = &v
		}
		instances = append(instances, &inst)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query provider instances: %w", err)
	}

	var matched []*providerInstanceRow
	expectedWxpayJSAPIAppID := wxpayJSAPIAppIDFromContext(ctx)
	for _, inst := range instances {
		// Stripe: match by provider_key because supported_types lists sub-types (card,link,alipay,wxpay),
		// not "stripe" itself. The checkout page aggregates all sub-types under "stripe".
		if paymentType == TypeStripe {
			if inst.ProviderKey == TypeStripe {
				matched = append(matched, inst)
			}
		} else if InstanceSupportsType(inst.SupportedTypes, paymentType) {
			if expectedWxpayJSAPIAppID != "" && normalizeVisibleMethodSupportType(paymentType) == TypeWxpay && inst.ProviderKey == TypeWxpay {
				config, cfgErr := lb.cachedDecryptConfig(inst)
				if cfgErr != nil {
					slog.Warn("skip wxpay instance with unreadable config during jsapi filtering", "instance_id", inst.ID, "error", cfgErr)
					continue
				}
				if resolveWxpayJSAPIAppID(config) != expectedWxpayJSAPIAppID {
					continue
				}
			}
			matched = append(matched, inst)
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("no enabled instance for payment type %s", paymentType)
	}
	return matched, nil
}

// attachDailyUsage queries daily usage for each instance in a single pass.
// Usage includes PENDING orders to avoid over-committing capacity.
func (lb *DefaultLoadBalancer) attachDailyUsage(
	ctx context.Context,
	instances []*providerInstanceRow,
) []instanceCandidate {
	if len(instances) == 0 {
		return nil
	}
	todayStart := startOfDay(time.Now()).UTC()

	// Collect instance IDs and build parameterized placeholders.
	args := make([]any, 0, len(instances)+5)
	idPlaceholders := make([]string, len(instances))
	for i, inst := range instances {
		args = append(args, strconv.FormatInt(inst.ID, 10))
		idPlaceholders[i] = fmt.Sprintf("$%d", len(args))
	}
	statusStart := len(args) + 1
	args = append(args, OrderStatusPending, OrderStatusPaid, OrderStatusCompleted, OrderStatusRecharging, todayStart)

	query := fmt.Sprintf(
		`SELECT provider_instance_id, COALESCE(SUM(pay_amount), 0)
		 FROM payment_orders
		 WHERE provider_instance_id IN (%s)
		   AND status IN ($%d, $%d, $%d, $%d)
		   AND created_at >= $%d
		 GROUP BY provider_instance_id`,
		strings.Join(idPlaceholders, ","),
		statusStart, statusStart+1, statusStart+2, statusStart+3, statusStart+4,
	)

	usageMap := make(map[string]float64, len(instances))
	rows, err := lb.db.QueryContext(ctx, query, args...)
	if err != nil {
		slog.Warn("batch daily usage query failed, treating all as zero", "error", err)
	} else {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				instID sql.NullString
				sum    float64
			)
			if scanErr := rows.Scan(&instID, &sum); scanErr != nil {
				slog.Warn("batch daily usage scan failed, treating remaining as zero", "error", scanErr)
				break
			}
			if instID.Valid {
				usageMap[instID.String] = sum
			}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			slog.Warn("batch daily usage iteration failed", "error", rowsErr)
		}
	}

	candidates := make([]instanceCandidate, len(instances))
	for i, inst := range instances {
		candidates[i] = instanceCandidate{
			inst:      inst,
			dailyUsed: usageMap[strconv.FormatInt(inst.ID, 10)],
		}
	}
	return candidates
}

// filterByLimits removes instances that cannot accommodate the order:
//   - orderAmount outside single-transaction [min, max]
//   - daily remaining capacity (limit - used) < orderAmount
func filterByLimits(candidates []instanceCandidate, paymentType PaymentType, orderAmount float64) []instanceCandidate {
	var result []instanceCandidate
	for _, c := range candidates {
		cl := getInstanceChannelLimits(c.inst, paymentType)

		if cl.SingleMin > 0 && orderAmount < cl.SingleMin {
			slog.Info("order below instance single min, skipping",
				"instance_id", c.inst.ID, "order", orderAmount, "min", cl.SingleMin)
			continue
		}
		if cl.SingleMax > 0 && orderAmount > cl.SingleMax {
			slog.Info("order above instance single max, skipping",
				"instance_id", c.inst.ID, "order", orderAmount, "max", cl.SingleMax)
			continue
		}
		if cl.DailyLimit > 0 && c.dailyUsed+orderAmount > cl.DailyLimit {
			slog.Info("instance daily remaining insufficient, skipping",
				"instance_id", c.inst.ID, "used", c.dailyUsed,
				"order", orderAmount, "limit", cl.DailyLimit)
			continue
		}

		result = append(result, c)
	}
	return result
}

// getInstanceChannelLimits returns the channel limits for a specific payment type.
func getInstanceChannelLimits(inst *providerInstanceRow, paymentType PaymentType) ChannelLimits {
	if inst.Limits == "" {
		return ChannelLimits{}
	}
	var limits InstanceLimits
	if err := json.Unmarshal([]byte(inst.Limits), &limits); err != nil {
		return ChannelLimits{}
	}
	// For Stripe, limits are stored under the provider key "stripe".
	lookupKey := paymentType
	if inst.ProviderKey == "stripe" {
		lookupKey = "stripe"
	}
	if cl, ok := limits[lookupKey]; ok {
		return cl
	}
	if aliasKey := legacyVisibleMethodAlias(lookupKey); aliasKey != "" {
		if cl, ok := limits[aliasKey]; ok {
			return cl
		}
	}
	return ChannelLimits{}
}

// pickByStrategy selects one instance from the available candidates.
func (lb *DefaultLoadBalancer) pickByStrategy(candidates []instanceCandidate, strategy Strategy) instanceCandidate {
	if strategy == StrategyLeastAmount && len(candidates) > 1 {
		return pickLeastAmount(candidates)
	}
	// Default: round-robin.
	idx := lb.counter.Add(1) % uint64(len(candidates))
	return candidates[idx]
}

// pickLeastAmount selects the instance with the lowest daily usage.
// No extra DB queries — usage was pre-fetched in attachDailyUsage.
func pickLeastAmount(candidates []instanceCandidate) instanceCandidate {
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.dailyUsed < best.dailyUsed {
			best = c
		}
	}
	return best
}

func (lb *DefaultLoadBalancer) cachedDecryptConfig(inst *providerInstanceRow) (map[string]string, error) {
	if inst.hasDecryptedConfig {
		return inst.decryptedConfig, nil
	}
	config, err := lb.decryptConfig(inst.Config)
	if err != nil {
		return nil, err
	}
	inst.decryptedConfig = config
	inst.hasDecryptedConfig = true
	return config, nil
}

func (lb *DefaultLoadBalancer) buildSelection(selected *providerInstanceRow) (*InstanceSelection, error) {
	cached, err := lb.cachedDecryptConfig(selected)
	if err != nil {
		return nil, fmt.Errorf("decrypt instance %d config: %w", selected.ID, err)
	}
	config := maps.Clone(cached)
	if config == nil {
		config = map[string]string{}
	}

	if selected.PaymentMode != "" {
		config["paymentMode"] = selected.PaymentMode
	}

	return &InstanceSelection{
		InstanceID:                fmt.Sprintf("%d", selected.ID),
		ProviderKey:               selected.ProviderKey,
		Config:                    config,
		SupportedTypes:            selected.SupportedTypes,
		PaymentMode:               selected.PaymentMode,
		RechargeFeeRate:           selected.RechargeFeeRate,
		BalanceRechargeMultiplier: selected.BalanceRechargeMultiplier,
	}, nil
}

// decryptConfig parses a stored provider config.
// Stored rows must be encrypted ("v2:" AES-256-GCM or legacy iv:authTag:ciphertext)
// unless PAYMENT_CONFIG_ALLOW_PLAINTEXT_FALLBACK=true is explicitly set for a
// one-time legacy upgrade. Unreadable or disallowed plaintext rows fail closed.
func (lb *DefaultLoadBalancer) decryptConfig(stored string) (map[string]string, error) {
	if stored == "" {
		return nil, nil
	}
	var config map[string]string
	if !IsEncryptedProviderConfig(stored) {
		if !PaymentConfigAllowPlaintextFallback() {
			return nil, fmt.Errorf("payment provider config is unreadable: %w", ErrProviderConfigPlaintextDisallowed)
		}
		if err := json.Unmarshal([]byte(stored), &config); err == nil {
			return config, nil
		}
	}
	plaintext, err := DecryptProviderConfig(stored, lb.encryptionKey)
	if err != nil {
		// Fail closed: never treat undecryptable merchant credentials as an
		// empty configuration, which would silently disable or misconfigure
		// the payment provider.
		return nil, fmt.Errorf("payment provider config is unreadable: %w", err)
	}
	if err := json.Unmarshal([]byte(plaintext), &config); err != nil {
		return nil, fmt.Errorf("payment provider config is not a valid JSON object")
	}
	return config, nil
}

// GetInstanceDailyAmount returns the total completed order amount for an instance today.
func (lb *DefaultLoadBalancer) GetInstanceDailyAmount(ctx context.Context, instanceID string) (float64, error) {
	todayStart := startOfDay(time.Now()).UTC()

	rows, err := lb.db.QueryContext(
		ctx,
		`SELECT COALESCE(SUM(pay_amount), 0)
		 FROM payment_orders
		 WHERE provider_instance_id = $1
		   AND status IN ($2, $3, $4)
		   AND paid_at >= $5`,
		instanceID, OrderStatusCompleted, OrderStatusPaid, OrderStatusRecharging, todayStart,
	)
	if err != nil {
		return 0, fmt.Errorf("query daily amount: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("query daily amount: %w", err)
		}
		return 0, nil
	}
	var sum float64
	if err := rows.Scan(&sum); err != nil {
		return 0, fmt.Errorf("query daily amount: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("query daily amount: %w", err)
	}
	return sum, nil
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// InstanceSupportsType checks if the given supported types string includes the target type.
// An empty supportedTypes string means all types are supported.
func InstanceSupportsType(supportedTypes string, target PaymentType) bool {
	if supportedTypes == "" {
		return true
	}
	normalizedTarget := normalizeVisibleMethodSupportType(target)
	for _, t := range strings.Split(supportedTypes, ",") {
		supported := strings.TrimSpace(t)
		if supported == target || normalizeVisibleMethodSupportType(supported) == normalizedTarget {
			return true
		}
	}
	return false
}

func normalizeVisibleMethodSupportType(paymentType PaymentType) PaymentType {
	switch strings.TrimSpace(paymentType) {
	case TypeAlipay, TypeAlipayDirect:
		return TypeAlipay
	case TypeWxpay, TypeWxpayDirect:
		return TypeWxpay
	default:
		return strings.TrimSpace(paymentType)
	}
}

func legacyVisibleMethodAlias(paymentType PaymentType) PaymentType {
	switch normalizeVisibleMethodSupportType(paymentType) {
	case TypeAlipay:
		return TypeAlipayDirect
	case TypeWxpay:
		return TypeWxpayDirect
	default:
		return ""
	}
}

func resolveWxpayJSAPIAppID(config map[string]string) string {
	if appID := strings.TrimSpace(config["mpAppId"]); appID != "" {
		return appID
	}
	return strings.TrimSpace(config["appId"])
}

// GetInstanceConfig decrypts and returns the configuration for a provider instance by ID.
func (lb *DefaultLoadBalancer) GetInstanceConfig(ctx context.Context, instanceID int64) (map[string]string, error) {
	rows, err := lb.db.QueryContext(ctx, `SELECT config FROM payment_provider_instances WHERE id = $1`, instanceID)
	if err != nil {
		return nil, fmt.Errorf("get instance %d: %w", instanceID, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("get instance %d: %w", instanceID, err)
		}
		return nil, fmt.Errorf("get instance %d: %w", instanceID, sql.ErrNoRows)
	}
	var configStr string
	if err := rows.Scan(&configStr); err != nil {
		return nil, fmt.Errorf("get instance %d: %w", instanceID, err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("get instance %d: %w", instanceID, err)
	}
	return lb.decryptConfig(configStr)
}
