package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	// UpstreamBalanceAlertDefaultThreshold is the default low-balance alert
	// threshold (in upstream billing units, typically USD) applied when a new
	// probe-eligible API-key account enables balance alerts by default (#1257).
	UpstreamBalanceAlertDefaultThreshold = 10.0

	defaultAPIKeyPoolModeRetryCount = 3
	maxAPIKeyPoolModeRetryCount     = 10
)

// APIKeyAccountCreateDefaults stores the global administrator-configurable
// default settings automatically applied when creating new custom/upstream
// API-key accounts (#1256). When unconfigured in the settings table, values
// fall back to DefaultAPIKeyAccountCreateDefaults() (exact #1257 parity).
type APIKeyAccountCreateDefaults struct {
	PoolModeEnabled                      bool     `json:"pool_mode_enabled"`
	PoolModeRetryCount                   int      `json:"pool_mode_retry_count"`
	UpstreamBillingProbeEnabled          bool     `json:"upstream_billing_probe_enabled"`
	UpstreamBillingRateSyncEnabled       bool     `json:"upstream_billing_rate_sync_enabled"`
	UpstreamBalanceAlertEnabled          bool     `json:"upstream_balance_alert_enabled"`
	UpstreamBalanceAlertThreshold        float64  `json:"upstream_balance_alert_threshold"`
	UpstreamBalanceAlertCooldownMinutes  int      `json:"upstream_balance_alert_cooldown_minutes"`
	UpstreamBalanceAlertNotifyEmail      bool     `json:"upstream_balance_alert_notify_email"`
	UpstreamBalanceAlertNotifyBark       bool     `json:"upstream_balance_alert_notify_bark"`
	UpstreamBalanceAutoPauseEnabled      bool     `json:"upstream_balance_auto_pause_enabled"`
	UpstreamBalanceAutoPauseThreshold    *float64 `json:"upstream_balance_auto_pause_threshold,omitempty"`
	UpstreamBalanceAutoPauseConfirmCount int      `json:"upstream_balance_auto_pause_confirm_count"`
	UpstreamBalanceAutoResumeEnabled     bool     `json:"upstream_balance_auto_resume_enabled"`
	UpstreamRateGuardEnabled             bool     `json:"upstream_rate_guard_enabled"`
	UpstreamRateGuardMode                string   `json:"upstream_rate_guard_mode"`
	UpstreamRateGuardMaxRateMultiplier   *float64 `json:"upstream_rate_guard_max_rate_multiplier,omitempty"`
	UpstreamRateGuardAutoResume          bool     `json:"upstream_rate_guard_auto_resume"`
}

// DefaultAPIKeyAccountCreateDefaults returns the built-in defaults matching #1257.
func DefaultAPIKeyAccountCreateDefaults() *APIKeyAccountCreateDefaults {
	return &APIKeyAccountCreateDefaults{
		PoolModeEnabled:                      true,
		PoolModeRetryCount:                   defaultAPIKeyPoolModeRetryCount,
		UpstreamBillingProbeEnabled:          true,
		UpstreamBillingRateSyncEnabled:       true,
		UpstreamBalanceAlertEnabled:          true,
		UpstreamBalanceAlertThreshold:        UpstreamBalanceAlertDefaultThreshold,
		UpstreamBalanceAlertCooldownMinutes:  upstreamBalanceAlertDefaultCooldownMinutes,
		UpstreamBalanceAlertNotifyEmail:      true,
		UpstreamBalanceAlertNotifyBark:       true,
		UpstreamBalanceAutoPauseEnabled:      false,
		UpstreamBalanceAutoPauseThreshold:    nil,
		UpstreamBalanceAutoPauseConfirmCount: upstreamBalanceAlertDefaultAutoPauseConfirmCount,
		UpstreamBalanceAutoResumeEnabled:     false,
		UpstreamRateGuardEnabled:             false,
		UpstreamRateGuardMode:                UpstreamRateGuardModeSellingPrice,
		UpstreamRateGuardMaxRateMultiplier:   nil,
		UpstreamRateGuardAutoResume:          true,
	}
}

func cloneAPIKeyAccountCreateDefaults(src *APIKeyAccountCreateDefaults) *APIKeyAccountCreateDefaults {
	if src == nil {
		return DefaultAPIKeyAccountCreateDefaults()
	}
	out := *src
	if src.UpstreamBalanceAutoPauseThreshold != nil {
		v := *src.UpstreamBalanceAutoPauseThreshold
		out.UpstreamBalanceAutoPauseThreshold = &v
	}
	if src.UpstreamRateGuardMaxRateMultiplier != nil {
		v := *src.UpstreamRateGuardMaxRateMultiplier
		out.UpstreamRateGuardMaxRateMultiplier = &v
	}
	return &out
}

// ValidateAndNormalizeAPIKeyAccountCreateDefaults validates and normalizes the
// global API-key account create defaults payload.
func ValidateAndNormalizeAPIKeyAccountCreateDefaults(cfg *APIKeyAccountCreateDefaults) (*APIKeyAccountCreateDefaults, error) {
	if cfg == nil {
		return nil, infraerrors.BadRequest("INVALID_ACCOUNT_CREATE_DEFAULTS", "account create defaults cannot be nil")
	}
	out := cloneAPIKeyAccountCreateDefaults(cfg)

	if out.PoolModeRetryCount < 0 || out.PoolModeRetryCount > maxAPIKeyPoolModeRetryCount {
		return nil, infraerrors.BadRequest(
			"INVALID_ACCOUNT_CREATE_DEFAULTS",
			fmt.Sprintf("pool_mode_retry_count must be between 0 and %d", maxAPIKeyPoolModeRetryCount),
		)
	}
	if out.UpstreamBillingRateSyncEnabled && !out.UpstreamBillingProbeEnabled {
		return nil, infraerrors.BadRequest(
			"UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE",
			"upstream billing rate sync requires upstream billing probe",
		)
	}
	if out.UpstreamBalanceAlertCooldownMinutes == 0 {
		out.UpstreamBalanceAlertCooldownMinutes = upstreamBalanceAlertDefaultCooldownMinutes
	}
	if out.UpstreamBalanceAlertCooldownMinutes < upstreamBalanceAlertMinCooldownMinutes || out.UpstreamBalanceAlertCooldownMinutes > upstreamBalanceAlertMaxCooldownMinutes {
		return nil, infraerrors.BadRequest(
			"INVALID_ACCOUNT_CREATE_DEFAULTS",
			fmt.Sprintf("upstream_balance_alert_cooldown_minutes must be between %d and %d", upstreamBalanceAlertMinCooldownMinutes, upstreamBalanceAlertMaxCooldownMinutes),
		)
	}
	if math.IsNaN(out.UpstreamBalanceAlertThreshold) || math.IsInf(out.UpstreamBalanceAlertThreshold, 0) ||
		out.UpstreamBalanceAlertThreshold < 0 || out.UpstreamBalanceAlertThreshold > upstreamBalanceAlertMaxThreshold {
		return nil, infraerrors.BadRequest(
			"INVALID_ACCOUNT_CREATE_DEFAULTS",
			"upstream_balance_alert_threshold must be between 0 and 10000000",
		)
	}
	if out.UpstreamBalanceAlertEnabled && !out.UpstreamBalanceAlertNotifyEmail && !out.UpstreamBalanceAlertNotifyBark {
		return nil, infraerrors.BadRequest(
			"INVALID_ACCOUNT_CREATE_DEFAULTS",
			"at least one balance alert channel (email or bark) must be enabled",
		)
	}
	if out.UpstreamBalanceAutoPauseConfirmCount == 0 {
		out.UpstreamBalanceAutoPauseConfirmCount = upstreamBalanceAlertDefaultAutoPauseConfirmCount
	}
	if out.UpstreamBalanceAutoPauseConfirmCount < upstreamBalanceAlertMinAutoPauseConfirmCount || out.UpstreamBalanceAutoPauseConfirmCount > upstreamBalanceAlertMaxAutoPauseConfirmCount {
		return nil, infraerrors.BadRequest(
			"INVALID_ACCOUNT_CREATE_DEFAULTS",
			fmt.Sprintf("upstream_balance_auto_pause_confirm_count must be between %d and %d", upstreamBalanceAlertMinAutoPauseConfirmCount, upstreamBalanceAlertMaxAutoPauseConfirmCount),
		)
	}
	if !out.UpstreamBalanceAlertEnabled {
		out.UpstreamBalanceAutoPauseEnabled = false
	}
	if out.UpstreamBalanceAutoPauseThreshold != nil {
		v := *out.UpstreamBalanceAutoPauseThreshold
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > upstreamBalanceAlertMaxThreshold {
			return nil, infraerrors.BadRequest(
				"INVALID_ACCOUNT_CREATE_DEFAULTS",
				"upstream_balance_auto_pause_threshold must be between 0 and 10000000",
			)
		}
	}
	if out.UpstreamBalanceAutoPauseEnabled && out.UpstreamBalanceAutoPauseThreshold == nil {
		return nil, infraerrors.BadRequest(
			"INVALID_ACCOUNT_CREATE_DEFAULTS",
			"upstream_balance_auto_pause_threshold is required when upstream_balance_auto_pause_enabled is true",
		)
	}

	mode := strings.TrimSpace(out.UpstreamRateGuardMode)
	if mode == "" {
		mode = UpstreamRateGuardModeSellingPrice
	}
	switch mode {
	case UpstreamRateGuardModeSellingPrice, UpstreamRateGuardModeCustom, UpstreamRateGuardModeBoth:
		out.UpstreamRateGuardMode = mode
	default:
		return nil, infraerrors.BadRequest(
			"INVALID_ACCOUNT_CREATE_DEFAULTS",
			"upstream_rate_guard_mode must be selling_price, custom, or both",
		)
	}
	if out.UpstreamRateGuardMaxRateMultiplier != nil {
		v := *out.UpstreamRateGuardMaxRateMultiplier
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > upstreamRateGuardMaxThreshold {
			return nil, infraerrors.BadRequest(
				"INVALID_ACCOUNT_CREATE_DEFAULTS",
				fmt.Sprintf("upstream_rate_guard_max_rate_multiplier must be between 0 and %.0f", upstreamRateGuardMaxThreshold),
			)
		}
	}
	if out.UpstreamRateGuardEnabled && (out.UpstreamRateGuardMode == UpstreamRateGuardModeCustom || out.UpstreamRateGuardMode == UpstreamRateGuardModeBoth) {
		if out.UpstreamRateGuardMaxRateMultiplier == nil {
			return nil, infraerrors.BadRequest(
				"INVALID_ACCOUNT_CREATE_DEFAULTS",
				"upstream_rate_guard_max_rate_multiplier is required for custom or both mode",
			)
		}
	}
	return out, nil
}

// GetAPIKeyAccountCreateDefaults reads the global API-key account creation
// defaults from settings, returning built-in defaults when absent.
func (s *SettingService) GetAPIKeyAccountCreateDefaults(ctx context.Context) (*APIKeyAccountCreateDefaults, error) {
	defaults := DefaultAPIKeyAccountCreateDefaults()
	if s == nil || s.settingRepo == nil {
		return defaults, nil
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyAPIKeyAccountCreateDefaults)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return defaults, nil
		}
		return nil, fmt.Errorf("get apikey account create defaults: %w", err)
	}
	if strings.TrimSpace(value) == "" {
		return defaults, nil
	}
	parsed := *defaults
	if err := json.Unmarshal([]byte(value), &parsed); err != nil {
		return nil, fmt.Errorf("parse apikey account create defaults: %w", err)
	}
	normalized, err := ValidateAndNormalizeAPIKeyAccountCreateDefaults(&parsed)
	if err != nil {
		return defaults, nil
	}
	return normalized, nil
}

// SetAPIKeyAccountCreateDefaults validates, persists, and broadcasts global
// API-key account creation defaults across replicas via Redis settings:changed.
func (s *SettingService) SetAPIKeyAccountCreateDefaults(ctx context.Context, cfg *APIKeyAccountCreateDefaults) (*APIKeyAccountCreateDefaults, error) {
	if s == nil || s.settingRepo == nil {
		return nil, fmt.Errorf("setting repository is unavailable")
	}
	normalized, err := ValidateAndNormalizeAPIKeyAccountCreateDefaults(cfg)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("marshal apikey account create defaults: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyAPIKeyAccountCreateDefaults, string(data)); err != nil {
		return nil, err
	}
	s.broadcastSettingsChanged(ctx)
	return normalized, nil
}

func defaultCreateUpstreamBalanceAlertExtraFromConfig(cfg *APIKeyAccountCreateDefaults) map[string]any {
	if cfg == nil {
		cfg = DefaultAPIKeyAccountCreateDefaults()
	}
	out := map[string]any{
		"enabled":                  cfg.UpstreamBalanceAlertEnabled,
		"threshold":                cfg.UpstreamBalanceAlertThreshold,
		"cooldown_minutes":         cfg.UpstreamBalanceAlertCooldownMinutes,
		"notify_email":             cfg.UpstreamBalanceAlertNotifyEmail,
		"notify_bark":              cfg.UpstreamBalanceAlertNotifyBark,
		"auto_pause_enabled":       cfg.UpstreamBalanceAlertEnabled && cfg.UpstreamBalanceAutoPauseEnabled,
		"auto_pause_confirm_count": cfg.UpstreamBalanceAutoPauseConfirmCount,
		"auto_resume_enabled":      cfg.UpstreamBalanceAutoResumeEnabled,
	}
	if cfg.UpstreamBalanceAutoPauseThreshold != nil {
		out["auto_pause_threshold"] = *cfg.UpstreamBalanceAutoPauseThreshold
	}
	return out
}

func defaultCreateUpstreamRateGuardExtraFromConfig(cfg *APIKeyAccountCreateDefaults) map[string]any {
	out := map[string]any{
		"enabled":     cfg.UpstreamRateGuardEnabled,
		"mode":        cfg.UpstreamRateGuardMode,
		"auto_resume": cfg.UpstreamRateGuardAutoResume,
	}
	if cfg.UpstreamRateGuardMaxRateMultiplier != nil {
		out["max_rate_multiplier"] = *cfg.UpstreamRateGuardMaxRateMultiplier
	}
	return out
}

func defaultCreateUpstreamBalanceAlertExtra() map[string]any {
	return defaultCreateUpstreamBalanceAlertExtraFromConfig(nil)
}

// applyAPIKeyAccountCreateDefaults applies the built-in creation defaults (#1257).
func applyAPIKeyAccountCreateDefaults(
	platform, accountType string,
	credentials, extra map[string]any,
	probeEnabled, rateSyncEnabled *bool,
	rateMultiplier *float64,
) (map[string]any, map[string]any, *bool, *bool) {
	return applyAPIKeyAccountCreateDefaultsWithConfig(
		platform, accountType, credentials, extra, probeEnabled, rateSyncEnabled, rateMultiplier, nil,
	)
}

// applyAPIKeyAccountCreateDefaultsWithConfig applies global (or built-in)
// creation defaults for new upstream API-key accounts without mutating
// caller-owned maps or overriding explicit caller choices (#1256, #1257).
func applyAPIKeyAccountCreateDefaultsWithConfig(
	platform, accountType string,
	credentials, extra map[string]any,
	probeEnabled, rateSyncEnabled *bool,
	rateMultiplier *float64,
	cfg *APIKeyAccountCreateDefaults,
) (map[string]any, map[string]any, *bool, *bool) {
	trimmedPlatform := strings.TrimSpace(platform)
	trimmedType := strings.TrimSpace(accountType)
	if trimmedType != AccountTypeAPIKey {
		return credentials, extra, probeEnabled, rateSyncEnabled
	}
	if cfg == nil {
		cfg = DefaultAPIKeyAccountCreateDefaults()
	}

	outCreds := credentials
	if credentials != nil {
		if raw, exists := credentials["pool_mode"]; !exists || raw == nil {
			if cfg.PoolModeEnabled {
				outCreds = maps.Clone(credentials)
				outCreds["pool_mode"] = true
				if _, hasRetry := outCreds["pool_mode_retry_count"]; !hasRetry && cfg.PoolModeRetryCount != defaultAPIKeyPoolModeRetryCount {
					outCreds["pool_mode_retry_count"] = cfg.PoolModeRetryCount
				}
			}
		} else if enabled, ok := raw.(bool); ok && enabled {
			if _, hasRetry := credentials["pool_mode_retry_count"]; !hasRetry && cfg.PoolModeRetryCount != defaultAPIKeyPoolModeRetryCount {
				outCreds = maps.Clone(credentials)
				outCreds["pool_mode_retry_count"] = cfg.PoolModeRetryCount
			}
		}
	}

	if !IsUpstreamBillingProbeIdentity(trimmedPlatform, trimmedType) {
		return outCreds, extra, probeEnabled, rateSyncEnabled
	}

	outProbe := probeEnabled
	outRateSync := rateSyncEnabled
	if outProbe != nil && !*outProbe {
		// Explicit probe opt-out: preserve conflicting explicit rate_sync=true so
		// downstream validation rejects with UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE;
		// otherwise default rate_sync to false as well.
		if outRateSync == nil {
			disabled := false
			outRateSync = &disabled
		}
	} else {
		if outProbe == nil {
			enabled := cfg.UpstreamBillingProbeEnabled
			outProbe = &enabled
		}
		if outRateSync == nil {
			enabled := *outProbe && cfg.UpstreamBillingRateSyncEnabled && rateMultiplier == nil
			outRateSync = &enabled
		}
	}

	outExtra := extra
	clonedExtra := false
	setExtraIfAbsent := func(key string, value any) {
		if outExtra != nil {
			if _, exists := outExtra[key]; exists {
				return
			}
		}
		if !clonedExtra {
			if outExtra == nil {
				outExtra = map[string]any{}
			} else {
				outExtra = maps.Clone(outExtra)
			}
			clonedExtra = true
		}
		outExtra[key] = value
	}

	if cfg.UpstreamBalanceAlertEnabled {
		setExtraIfAbsent(UpstreamBalanceAlertExtraKey, defaultCreateUpstreamBalanceAlertExtraFromConfig(cfg))
	}
	if cfg.UpstreamRateGuardEnabled {
		setExtraIfAbsent(UpstreamRateGuardExtraKey, defaultCreateUpstreamRateGuardExtraFromConfig(cfg))
	}

	return outCreds, outExtra, outProbe, outRateSync
}
