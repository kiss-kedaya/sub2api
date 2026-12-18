package service

import (
	"maps"
	"strings"
)

const (
	// UpstreamBalanceAlertDefaultThreshold is the default low-balance alert
	// threshold (in upstream billing units, typically USD) applied when a new
	// probe-eligible API-key account enables balance alerts by default (#1257).
	UpstreamBalanceAlertDefaultThreshold = 10.0
)

func defaultCreateUpstreamBalanceAlertExtra() map[string]any {
	return map[string]any{
		"enabled":                  true,
		"threshold":                UpstreamBalanceAlertDefaultThreshold,
		"cooldown_minutes":         upstreamBalanceAlertDefaultCooldownMinutes,
		"notify_email":             true,
		"notify_bark":              true,
		"auto_pause_enabled":       false,
		"auto_pause_confirm_count": upstreamBalanceAlertDefaultAutoPauseConfirmCount,
		"auto_resume_enabled":      false,
	}
}

// applyAPIKeyAccountCreateDefaults applies the #1257 creation defaults for new
// upstream API-key accounts without mutating caller-owned maps or overriding
// explicit opt-outs:
//   - pool_mode: defaults to true for AccountTypeAPIKey when credentials.pool_mode is omitted/nil.
//   - upstream_billing_probe_enabled: defaults to true for probe-eligible API-key accounts when nil.
//   - upstream_billing_rate_sync_enabled: defaults to true for probe-eligible API-key accounts when nil
//     (unless probe_enabled was explicitly false or a manual rate_multiplier was supplied, in which case
//     rate_sync defaults to false so manual multipliers are not silently overwritten on first probe).
//   - upstream_balance_alert: defaults to enabled=true with threshold=10 (and auto_pause_enabled=false)
//     for probe-eligible API-key accounts when extra.upstream_balance_alert is absent.
//   - upstream_rate_guard & low-balance auto-pause guard: NEVER enabled by default.
func applyAPIKeyAccountCreateDefaults(
	platform, accountType string,
	credentials, extra map[string]any,
	probeEnabled, rateSyncEnabled *bool,
	rateMultiplier *float64,
) (map[string]any, map[string]any, *bool, *bool) {
	trimmedPlatform := strings.TrimSpace(platform)
	trimmedType := strings.TrimSpace(accountType)
	if trimmedType != AccountTypeAPIKey {
		return credentials, extra, probeEnabled, rateSyncEnabled
	}

	outCreds := credentials
	if credentials != nil {
		if raw, exists := credentials["pool_mode"]; !exists || raw == nil {
			outCreds = maps.Clone(credentials)
			outCreds["pool_mode"] = true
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
			enabled := true
			outProbe = &enabled
		}
		if outRateSync == nil {
			enabled := rateMultiplier == nil
			outRateSync = &enabled
		}
	}

	outExtra := extra
	if outExtra == nil {
		outExtra = map[string]any{
			UpstreamBalanceAlertExtraKey: defaultCreateUpstreamBalanceAlertExtra(),
		}
	} else if _, exists := outExtra[UpstreamBalanceAlertExtraKey]; !exists {
		outExtra = maps.Clone(outExtra)
		outExtra[UpstreamBalanceAlertExtraKey] = defaultCreateUpstreamBalanceAlertExtra()
	}

	return outCreds, outExtra, outProbe, outRateSync
}
