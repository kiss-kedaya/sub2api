package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
)

// ZeroOutputClientCancelPolicy defines how a zero-output (output_tokens == 0)
// client cancellation is billed for an upstream account.
type ZeroOutputClientCancelPolicy string

const (
	// ZeroOutputPolicyDefault inherits the global system setting
	// (default: bill_after_accepted).
	ZeroOutputPolicyDefault ZeroOutputClientCancelPolicy = ""
	// ZeroOutputPolicyWaiveAlways waives client-cancel zero-output charges up to
	// "accepted" (before "delivered") and clears account_stats_cost to 0 when
	// waived (suitable for relays like New-API that never bill zero-output).
	ZeroOutputPolicyWaiveAlways ZeroOutputClientCancelPolicy = "waive_always"
	// ZeroOutputPolicyBillAfterAccepted (global default) waives "none" progress
	// (pre-header/keepalive) and clears account_stats_cost to 0, bills user +
	// keeps account_stats_cost on "accepted" + ClientDisconnect, and waives user
	// while keeping account_stats_cost (subsidy tracking) on "accepted" + !ClientDisconnect.
	ZeroOutputPolicyBillAfterAccepted ZeroOutputClientCancelPolicy = "bill_after_accepted"
	// ZeroOutputPolicyBillAlways bills user and keeps account_stats_cost on
	// ClientDisconnect whenever RequestWritten == true (even pre-header / none),
	// while still waiving !RequestWritten or !ClientDisconnect.
	ZeroOutputPolicyBillAlways ZeroOutputClientCancelPolicy = "bill_always"
)

const (
	// Account.Extra keys for reusable per-account zero-output billing profile.
	AccountExtraZeroOutputClientCancelPolicy = "zero_output_client_cancel_policy"
	AccountExtraRelayKeepaliveEvents         = "relay_keepalive_events"
	AccountExtraUpstreamVendorFingerprint    = "upstream_vendor_fingerprint"

	maxRelayKeepaliveEvents           = 20
	maxRelayKeepaliveEventNameBytes   = 64
	maxVendorFingerprintExtraBytes    = 32
	zeroOutputBillingSettingsCacheKey = "zero_output_billing_settings"

	// Global defaults for zero-output billing & 1h high-cancel soft guard.
	DefaultZeroOutputClientCancelPolicy        = ZeroOutputPolicyBillAfterAccepted
	DefaultZeroOutputCancelGuardEnabled        = true
	DefaultZeroOutputCancelGuardHourlyLimit    = 100
	DefaultZeroOutputCancelGuardRatioThreshold = 0.60
	MaxZeroOutputCancelGuardHourlyLimit        = 100000
)

// ZeroOutputBillingSettings holds the runtime global policy and 1h cancel guard
// parameters loaded from system settings with an in-memory TTL cache.
type ZeroOutputBillingSettings struct {
	DefaultPolicy          ZeroOutputClientCancelPolicy
	CancelGuardEnabled     bool
	CancelGuardHourlyLimit int
	CancelGuardRatio       float64
}

type cachedZeroOutputBillingSettings struct {
	settings  ZeroOutputBillingSettings
	expiresAt int64
}

// DefaultZeroOutputBillingSettings returns the safe built-in defaults.
func DefaultZeroOutputBillingSettings() ZeroOutputBillingSettings {
	return ZeroOutputBillingSettings{
		DefaultPolicy:          DefaultZeroOutputClientCancelPolicy,
		CancelGuardEnabled:     DefaultZeroOutputCancelGuardEnabled,
		CancelGuardHourlyLimit: DefaultZeroOutputCancelGuardHourlyLimit,
		CancelGuardRatio:       DefaultZeroOutputCancelGuardRatioThreshold,
	}
}

// NormalizeZeroOutputClientCancelPolicy normalizes a policy string. Empty or
// "default" returns ZeroOutputPolicyDefault. Unknown values return ok=false.
func NormalizeZeroOutputClientCancelPolicy(raw string) (ZeroOutputClientCancelPolicy, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default":
		return ZeroOutputPolicyDefault, true
	case string(ZeroOutputPolicyWaiveAlways):
		return ZeroOutputPolicyWaiveAlways, true
	case string(ZeroOutputPolicyBillAfterAccepted):
		return ZeroOutputPolicyBillAfterAccepted, true
	case string(ZeroOutputPolicyBillAlways):
		return ZeroOutputPolicyBillAlways, true
	default:
		return ZeroOutputPolicyDefault, false
	}
}

// NormalizeGlobalZeroOutputClientCancelPolicy normalizes the global default
// policy setting (empty or "default" falls back to bill_after_accepted).
func NormalizeGlobalZeroOutputClientCancelPolicy(raw string) (ZeroOutputClientCancelPolicy, bool) {
	p, ok := NormalizeZeroOutputClientCancelPolicy(raw)
	if !ok {
		return DefaultZeroOutputClientCancelPolicy, false
	}
	if p == ZeroOutputPolicyDefault {
		return DefaultZeroOutputClientCancelPolicy, true
	}
	return p, true
}

// AccountZeroOutputClientCancelPolicy extracts the configured per-account policy
// override ("" means inherit global default).
func AccountZeroOutputClientCancelPolicy(account *Account) ZeroOutputClientCancelPolicy {
	if account == nil || len(account.Extra) == 0 {
		return ZeroOutputPolicyDefault
	}
	raw := account.GetExtraString(AccountExtraZeroOutputClientCancelPolicy)
	p, ok := NormalizeZeroOutputClientCancelPolicy(raw)
	if !ok {
		return ZeroOutputPolicyDefault
	}
	return p
}

// ResolveEffectiveZeroOutputCancelPolicy resolves an account's effective policy
// against the global default policy.
func ResolveEffectiveZeroOutputCancelPolicy(account *Account, defaultPolicy ZeroOutputClientCancelPolicy) ZeroOutputClientCancelPolicy {
	if configured := AccountZeroOutputClientCancelPolicy(account); configured != ZeroOutputPolicyDefault {
		return configured
	}
	if normalized, ok := NormalizeGlobalZeroOutputClientCancelPolicy(string(defaultPolicy)); ok {
		return normalized
	}
	return DefaultZeroOutputClientCancelPolicy
}

// AccountRelayKeepaliveEvents extracts normalized lowercase custom relay
// keepalive SSE event names from account.Extra.
func AccountRelayKeepaliveEvents(account *Account) []string {
	if account == nil || len(account.Extra) == 0 {
		return nil
	}
	raw, ok := account.Extra[AccountExtraRelayKeepaliveEvents]
	if !ok || raw == nil {
		return nil
	}
	events, err := normalizeRelayKeepaliveEventsValue(raw)
	if err != nil {
		return nil
	}
	return events
}

// AccountVendorFingerprintOverride returns the optional admin-configured vendor
// fingerprint hint/override stored on account.Extra.
func AccountVendorFingerprintOverride(account *Account) string {
	if account == nil || len(account.Extra) == 0 {
		return ""
	}
	v := strings.ToLower(strings.TrimSpace(account.GetExtraString(AccountExtraUpstreamVendorFingerprint)))
	if len(v) > maxVendorFingerprintExtraBytes {
		return ""
	}
	return v
}

// ValidateZeroOutputBillingProfileExtra validates and normalizes the three
// reusable zero-output billing profile keys in account.Extra on create/update.
func ValidateZeroOutputBillingProfileExtra(extra map[string]any) error {
	if extra == nil {
		return nil
	}

	if raw, ok := extra[AccountExtraZeroOutputClientCancelPolicy]; ok {
		if raw == nil {
			delete(extra, AccountExtraZeroOutputClientCancelPolicy)
		} else {
			str, ok := raw.(string)
			if !ok {
				return infraerrors.BadRequest("INVALID_ZERO_OUTPUT_CANCEL_POLICY",
					"zero_output_client_cancel_policy must be a string")
			}
			policy, valid := NormalizeZeroOutputClientCancelPolicy(str)
			if !valid {
				return infraerrors.BadRequest("INVALID_ZERO_OUTPUT_CANCEL_POLICY",
					"zero_output_client_cancel_policy must be one of: \"\", waive_always, bill_after_accepted, bill_always")
			}
			if policy == ZeroOutputPolicyDefault {
				delete(extra, AccountExtraZeroOutputClientCancelPolicy)
			} else {
				extra[AccountExtraZeroOutputClientCancelPolicy] = string(policy)
			}
		}
	}

	if raw, ok := extra[AccountExtraRelayKeepaliveEvents]; ok {
		if raw == nil {
			delete(extra, AccountExtraRelayKeepaliveEvents)
		} else {
			events, err := normalizeRelayKeepaliveEventsValue(raw)
			if err != nil {
				return err
			}
			if len(events) == 0 {
				delete(extra, AccountExtraRelayKeepaliveEvents)
			} else {
				extra[AccountExtraRelayKeepaliveEvents] = events
			}
		}
	}

	if raw, ok := extra[AccountExtraUpstreamVendorFingerprint]; ok {
		if raw == nil {
			delete(extra, AccountExtraUpstreamVendorFingerprint)
		} else {
			str, ok := raw.(string)
			if !ok {
				return infraerrors.BadRequest("INVALID_UPSTREAM_VENDOR_FINGERPRINT",
					"upstream_vendor_fingerprint must be a string")
			}
			fp := strings.ToLower(strings.TrimSpace(str))
			if fp == "" {
				delete(extra, AccountExtraUpstreamVendorFingerprint)
			} else {
				if len(fp) > maxVendorFingerprintExtraBytes || !isValidVendorFingerprintValue(fp) {
					return infraerrors.BadRequest("INVALID_UPSTREAM_VENDOR_FINGERPRINT",
						"upstream_vendor_fingerprint must contain only [a-z0-9._-] and be at most 32 characters")
				}
				extra[AccountExtraUpstreamVendorFingerprint] = fp
			}
		}
	}

	return nil
}

func normalizeRelayKeepaliveEventsValue(raw any) ([]string, error) {
	var items []string
	switch v := raw.(type) {
	case []string:
		items = v
	case []any:
		items = make([]string, 0, len(v))
		for _, elem := range v {
			str, ok := elem.(string)
			if !ok {
				return nil, infraerrors.BadRequest("INVALID_RELAY_KEEPALIVE_EVENTS",
					"relay_keepalive_events must be an array of strings")
			}
			items = append(items, str)
		}
	default:
		return nil, infraerrors.BadRequest("INVALID_RELAY_KEEPALIVE_EVENTS",
			"relay_keepalive_events must be an array of strings")
	}

	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		norm := strings.ToLower(strings.TrimSpace(item))
		if norm == "" {
			continue
		}
		if len(norm) > maxRelayKeepaliveEventNameBytes || hasControlChars(norm) {
			return nil, infraerrors.BadRequest("INVALID_RELAY_KEEPALIVE_EVENTS",
				"each relay_keepalive_events entry must be at most 64 chars with no control characters")
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
		if len(out) > maxRelayKeepaliveEvents {
			return nil, infraerrors.BadRequest("INVALID_RELAY_KEEPALIVE_EVENTS",
				fmt.Sprintf("relay_keepalive_events supports at most %d items", maxRelayKeepaliveEvents))
		}
	}
	return out, nil
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isValidVendorFingerprintValue(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return len(s) > 0
}

// GetZeroOutputBillingSettings returns the cached global zero-output billing
// policy and 1h cancel guard settings without hitting PostgreSQL on the hot path.
func (s *SettingService) GetZeroOutputBillingSettings(ctx context.Context) ZeroOutputBillingSettings {
	def := DefaultZeroOutputBillingSettings()
	if s == nil {
		return def
	}
	now := time.Now()
	if cached, ok := s.zeroOutputBillingCache.Load().(*cachedZeroOutputBillingSettings); ok && cached != nil && hotSettingCacheFresh(cached.expiresAt, now) {
		return cached.settings
	}
	if s.settingRepo == nil {
		return def
	}
	val, _, _ := s.zeroOutputBillingSF.Do(zeroOutputBillingSettingsCacheKey, func() (any, error) {
		if cached, ok := s.zeroOutputBillingCache.Load().(*cachedZeroOutputBillingSettings); ok && cached != nil && hotSettingCacheFresh(cached.expiresAt, time.Now()) {
			return cached.settings, nil
		}
		loaded, loadErr := s.loadZeroOutputBillingSettings(ctx)
		ttl := hotSettingCacheTTL
		if loadErr != nil {
			ttl = settingRefreshBackoffBase
		}
		s.zeroOutputBillingCache.Store(&cachedZeroOutputBillingSettings{
			settings:  loaded,
			expiresAt: time.Now().Add(ttl).UnixNano(),
		})
		return loaded, loadErr
	})
	if res, ok := val.(ZeroOutputBillingSettings); ok {
		return res
	}
	return def
}

func (s *SettingService) loadZeroOutputBillingSettings(ctx context.Context) (ZeroOutputBillingSettings, error) {
	def := DefaultZeroOutputBillingSettings()
	if s == nil || s.settingRepo == nil {
		return def, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hotSettingDBTimeout)
	defer cancel()
	values, err := s.settingRepo.GetMultiple(dbCtx, []string{
		SettingKeyZeroOutputClientCancelDefaultPolicy,
		SettingKeyZeroOutputCancelGuardEnabled,
		SettingKeyZeroOutputCancelGuardHourlyThreshold,
		SettingKeyZeroOutputCancelGuardRatioThreshold,
	})
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return def, nil
		}
		return def, err
	}
	return parseZeroOutputBillingSettings(values), nil
}

func (s *SettingService) publishZeroOutputBillingSettings(cfg ZeroOutputBillingSettings) {
	if s == nil {
		return
	}
	cfg = sanitizeZeroOutputBillingSettings(cfg)
	s.zeroOutputBillingSF.Forget(zeroOutputBillingSettingsCacheKey)
	s.zeroOutputBillingCache.Store(&cachedZeroOutputBillingSettings{
		settings:  cfg,
		expiresAt: time.Now().Add(hotSettingCacheTTL).UnixNano(),
	})
}

func (s *SettingService) invalidateZeroOutputBillingSettingsCache() {
	if s == nil {
		return
	}
	s.zeroOutputBillingSF.Forget(zeroOutputBillingSettingsCacheKey)
	s.zeroOutputBillingCache.Store((*cachedZeroOutputBillingSettings)(nil))
}

func parseZeroOutputBillingSettings(settings map[string]string) ZeroOutputBillingSettings {
	cfg := DefaultZeroOutputBillingSettings()
	if len(settings) == 0 {
		return cfg
	}
	if raw := strings.TrimSpace(settings[SettingKeyZeroOutputClientCancelDefaultPolicy]); raw != "" {
		if p, ok := NormalizeGlobalZeroOutputClientCancelPolicy(raw); ok {
			cfg.DefaultPolicy = p
		}
	}
	if raw, ok := settings[SettingKeyZeroOutputCancelGuardEnabled]; ok && strings.TrimSpace(raw) != "" {
		cfg.CancelGuardEnabled = !isFalseSettingValue(raw)
	}
	if raw := strings.TrimSpace(settings[SettingKeyZeroOutputCancelGuardHourlyThreshold]); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= MaxZeroOutputCancelGuardHourlyLimit {
			cfg.CancelGuardHourlyLimit = v
		}
	}
	if raw := strings.TrimSpace(settings[SettingKeyZeroOutputCancelGuardRatioThreshold]); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 && v <= 1.0 {
			cfg.CancelGuardRatio = v
		}
	}
	return cfg
}

func sanitizeZeroOutputBillingSettings(cfg ZeroOutputBillingSettings) ZeroOutputBillingSettings {
	def := DefaultZeroOutputBillingSettings()
	if p, ok := NormalizeGlobalZeroOutputClientCancelPolicy(string(cfg.DefaultPolicy)); ok {
		cfg.DefaultPolicy = p
	} else {
		cfg.DefaultPolicy = def.DefaultPolicy
	}
	if cfg.CancelGuardHourlyLimit < 1 || cfg.CancelGuardHourlyLimit > MaxZeroOutputCancelGuardHourlyLimit {
		cfg.CancelGuardHourlyLimit = def.CancelGuardHourlyLimit
	}
	if math.IsNaN(cfg.CancelGuardRatio) || math.IsInf(cfg.CancelGuardRatio, 0) || cfg.CancelGuardRatio <= 0 || cfg.CancelGuardRatio > 1.0 {
		cfg.CancelGuardRatio = def.CancelGuardRatio
	}
	return cfg
}

// AccountZeroOutputProfileBucket summarizes one (progress, phase) bucket of
// zero-output diagnostics for an account along with copyable sample IDs.
type AccountZeroOutputProfileBucket struct {
	Progress                 string   `json:"progress"`
	Phase                    string   `json:"phase"`
	Count                    int64    `json:"count"`
	TotalPreWaiveCost        float64  `json:"total_pre_waive_cost"`
	SampleUpstreamRequestIDs []string `json:"sample_upstream_request_ids"`
}

// AccountZeroOutputProfileAggregate is returned by the repository aggregation
// over usage_zero_output_diagnostics for one account in a lookback window.
type AccountZeroOutputProfileAggregate struct {
	DetectedVendorFingerprint string
	Buckets                   []AccountZeroOutputProfileBucket
}

// AccountZeroOutputProfile is the Admin API response for
// GET /api/v1/admin/accounts/:id/zero-output-profile.
type AccountZeroOutputProfile struct {
	AccountID                int64                            `json:"account_id"`
	EffectivePolicy          string                           `json:"effective_policy"`
	ConfiguredPolicy         string                           `json:"configured_policy"`
	DefaultPolicy            string                           `json:"default_policy"`
	VendorFingerprint        string                           `json:"vendor_fingerprint"`
	RelayKeepaliveEvents     []string                         `json:"relay_keepalive_events"`
	Buckets                  []AccountZeroOutputProfileBucket `json:"buckets"`
	Recommendation           string                           `json:"recommendation"`
	RecommendationReason     string                           `json:"recommendation_reason"`
	RecommendationReasonCode string                           `json:"recommendation_reason_code,omitempty"`
}

type accountZeroOutputProfileReader interface {
	GetAccountZeroOutputProfileAggregates(ctx context.Context, accountID int64, since time.Time) (*AccountZeroOutputProfileAggregate, error)
}

// GetAccountZeroOutputProfile builds the reusable upstream zero-output billing
// profile and policy recommendation for an account over the past `hours` window.
func (s *AccountUsageService) GetAccountZeroOutputProfile(
	ctx context.Context,
	account *Account,
	defaultPolicy ZeroOutputClientCancelPolicy,
	hours int,
) (*AccountZeroOutputProfile, error) {
	if account == nil || account.ID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_ACCOUNT", "account is required")
	}
	if hours <= 0 {
		hours = 24
	}
	if hours > 72 {
		hours = 72
	}
	if normalizedDef, ok := NormalizeGlobalZeroOutputClientCancelPolicy(string(defaultPolicy)); ok {
		defaultPolicy = normalizedDef
	} else {
		defaultPolicy = DefaultZeroOutputClientCancelPolicy
	}

	var agg *AccountZeroOutputProfileAggregate
	if s != nil && s.usageLogRepo != nil {
		if reader, ok := s.usageLogRepo.(accountZeroOutputProfileReader); ok {
			since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour)
			var err error
			agg, err = reader.GetAccountZeroOutputProfileAggregates(ctx, account.ID, since)
			if err != nil {
				return nil, err
			}
		}
	}
	return BuildAccountZeroOutputProfile(account, defaultPolicy, agg), nil
}

// BuildAccountZeroOutputProfile assembles the profile payload and policy
// recommendation from account configuration and aggregated diagnostics.
func BuildAccountZeroOutputProfile(
	account *Account,
	defaultPolicy ZeroOutputClientCancelPolicy,
	agg *AccountZeroOutputProfileAggregate,
) *AccountZeroOutputProfile {
	if normalizedDef, ok := NormalizeGlobalZeroOutputClientCancelPolicy(string(defaultPolicy)); ok {
		defaultPolicy = normalizedDef
	} else {
		defaultPolicy = DefaultZeroOutputClientCancelPolicy
	}
	configured := AccountZeroOutputClientCancelPolicy(account)
	effective := ResolveEffectiveZeroOutputCancelPolicy(account, defaultPolicy)
	keepalives := AccountRelayKeepaliveEvents(account)
	if keepalives == nil {
		keepalives = []string{}
	}

	vendorFP := AccountVendorFingerprintOverride(account)
	buckets := []AccountZeroOutputProfileBucket{}
	if agg != nil {
		if vendorFP == "" {
			vendorFP = strings.ToLower(strings.TrimSpace(agg.DetectedVendorFingerprint))
		}
		if len(agg.Buckets) > 0 {
			buckets = make([]AccountZeroOutputProfileBucket, 0, len(agg.Buckets))
			for _, b := range agg.Buckets {
				ids := b.SampleUpstreamRequestIDs
				if ids == nil {
					ids = []string{}
				}
				progress := strings.TrimSpace(b.Progress)
				if progress == "" {
					progress = zerooutputdiag.UpstreamProgressNone
				}
				buckets = append(buckets, AccountZeroOutputProfileBucket{
					Progress:                 progress,
					Phase:                    b.Phase,
					Count:                    b.Count,
					TotalPreWaiveCost:        b.TotalPreWaiveCost,
					SampleUpstreamRequestIDs: ids,
				})
			}
		}
	}

	rec, reasonCode, reason := recommendZeroOutputCancelPolicy(vendorFP, defaultPolicy, buckets)
	var accountID int64
	if account != nil {
		accountID = account.ID
	}
	return &AccountZeroOutputProfile{
		AccountID:                accountID,
		EffectivePolicy:          string(effective),
		ConfiguredPolicy:         string(configured),
		DefaultPolicy:            string(defaultPolicy),
		VendorFingerprint:        vendorFP,
		RelayKeepaliveEvents:     keepalives,
		Buckets:                  buckets,
		Recommendation:           string(rec),
		RecommendationReason:     reason,
		RecommendationReasonCode: reasonCode,
	}
}

func recommendZeroOutputCancelPolicy(
	vendorFP string,
	defaultPolicy ZeroOutputClientCancelPolicy,
	buckets []AccountZeroOutputProfileBucket,
) (ZeroOutputClientCancelPolicy, string, string) {
	var totalCount, noneCount, acceptedCount, acceptedCancelCount int64
	for _, b := range buckets {
		totalCount += b.Count
		switch b.Progress {
		case zerooutputdiag.UpstreamProgressNone:
			noneCount += b.Count
		case zerooutputdiag.UpstreamProgressAccepted:
			acceptedCount += b.Count
			if b.Phase == ZeroOutputPhasePostHeaderClientCancel || b.Phase == ZeroOutputPhasePreHeaderClientCancel {
				acceptedCancelCount += b.Count
			}
		}
	}

	switch vendorFP {
	case zerooutputdiag.VendorFingerprintNewAPI:
		return ZeroOutputPolicyWaiveAlways,
			"vendor_new_api",
			"Detected New-API/One-API upstream headers (typically does not bill zero-output client cancellations); verify sample upstream_request_ids on upstream billing before applying."
	case zerooutputdiag.VendorFingerprintSub2API:
		return ZeroOutputPolicyBillAfterAccepted,
			"vendor_sub2api",
			"Detected Sub2API relay upstream headers; bill_after_accepted waives pre-accepted keepalive cancels while charging post-accepted client cancellations."
	case zerooutputdiag.VendorFingerprintOpenAIOfficial, zerooutputdiag.VendorFingerprintAnthropicOfficial:
		return ZeroOutputPolicyBillAfterAccepted,
			"vendor_official",
			"Detected official provider headers; bill_after_accepted waives pre-accepted disconnects and bills once model execution is accepted."
	}

	if totalCount == 0 {
		return defaultPolicy, "no_samples", "No zero-output diagnostic samples observed in the selected window; inherit the global default policy."
	}
	if acceptedCancelCount > 0 {
		return ZeroOutputPolicyBillAfterAccepted,
			"observed_accepted_cancels",
			fmt.Sprintf("Observed %d post-accepted client-cancel samples (%d accepted / %d total); verify sample upstream_request_ids against upstream bills to confirm bill_after_accepted vs waive_always.",
				acceptedCancelCount, acceptedCount, totalCount)
	}
	if noneCount > 0 && acceptedCount == 0 {
		return ZeroOutputPolicyBillAfterAccepted,
			"observed_none_only",
			fmt.Sprintf("Observed %d pre-accepted (none) zero-output samples; verify one sample upstream_request_id on upstream to decide between bill_after_accepted (default) and bill_always.",
				noneCount)
	}
	return defaultPolicy, "default_verify", "Keep default bill_after_accepted policy and verify sample upstream_request_ids on upstream ledger if billing diverges."
}
