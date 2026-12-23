package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

const (
	// These values live in accounts.extra so PR2 does not require a schema migration.
	UpstreamBillingProbeExtraKey                       = "upstream_billing_probe"
	UpstreamBillingProbeEnabledExtraKey                = "upstream_billing_probe_enabled"
	UpstreamBillingRateSyncEnabledExtraKey             = "upstream_billing_rate_sync_enabled"
	UpstreamBillingProbeIntervalMinutesExtraKey        = "upstream_billing_probe_interval_minutes"
	UpstreamBillingProbeBalanceIntervalMinutesExtraKey = "upstream_billing_probe_balance_interval_minutes"
	// UpstreamBillingRateSyncRebaselineExtraKey is a server-managed one-shot marker
	// (RFC3339 expiry timestamp) set when an authenticated operator rotates
	// credentials/origin while rate sync is enabled. It lets the first deterministic
	// rate probe within UpstreamBillingRateSyncRebaselineTTL re-baseline from the old
	// key's rate without tripping the relative delta guard (legal (0, 100] bounds
	// still strictly apply), and is atomically cleared on write-back or manual edit.
	UpstreamBillingRateSyncRebaselineExtraKey = "upstream_billing_rate_sync_rebaseline"
	UpstreamBillingRateSyncRebaselineTTL      = 15 * time.Minute

	upstreamBillingProbeDefaultIntervalMinutes  = 30
	upstreamBillingProbeMinIntervalMinutes      = 5
	upstreamBillingProbeMaxIntervalMinutes      = 24 * 60
	upstreamBillingProbeCycleInterval           = time.Minute
	upstreamBillingProbeRequestTimeout          = 10 * time.Second
	upstreamBillingProbeScheduledRequestTimeout = 15 * time.Second
	upstreamBillingProbeSingleflightTimeout     = 45 * time.Second
	upstreamBillingProbeScheduledFlightTimeout  = 120 * time.Second
	upstreamProbeCancelDrainTimeout             = 250 * time.Millisecond
	upstreamBillingProbeMaxBodyBytes            = 64 * 1024
	upstreamBillingProbeMaxPerCycle             = 20
	upstreamBillingProbeConcurrency             = 4
	upstreamBillingProbeMaxDelay                = 24 * time.Hour
	// unsupported 账号与「识别到了但读不到余额」的账号统一按 10 分钟重探：
	// 老板的要求是「识别到了就自动填、10 分钟刷一次」。原先按 interval×8 拉长
	// 到数小时，页面上就看到「旧数据 · 2 小时前」。
	upstreamBillingProbeUnsupportedRetryInterval = 10 * time.Minute
	upstreamBillingProbeAccountRateScale         = 10000.0
	upstreamBillingProbeLeaderLockKey            = "upstream:billing:probe:leader"
	upstreamBillingProbeLeaderLockTTL            = 5 * time.Minute
	upstreamRateGuardLeaderLockKey               = "upstream:rate:guard:leader"
	// upstreamProbeMaxRedirects bounds the manual hop-following done by
	// fetchUpstreamProbeBodyFollowingRedirects. new-api answers a trailing-slash
	// mismatch with one redirect; anything longer is not a usable balance path.
	upstreamProbeMaxRedirects = 3
)

// UpstreamBillingProbeMaxBatchSize limits one manual batch and one runner cycle.
const UpstreamBillingProbeMaxBatchSize = upstreamBillingProbeMaxPerCycle

// upstreamBillingRateSyncMaxMultiplier bounds the value the automatic
// write-back may push into accounts.rate_multiplier.
//
// No other code path bounds that column from above — admins may type any
// non-negative number and the only ceiling is the DECIMAL(10,4) column itself
// (999999.9999). That ceiling is meaningless as a guard: rate_multiplier
// scales the per-request account cost that feeds quota_used, so a single
// declared 999999 would exhaust any account quota on the first request and
// poison cost reporting. 100 is picked as a deliberately generous bound: it is
// two orders of magnitude above the 1.0 default and far above any plausible
// upstream resale markup, so no legitimate declaration is rejected while an
// absurd or hostile one cannot reach the quota control plane unattended.
// It only constrains the automatic path; manual edits keep their old range.
const (
	upstreamBillingRateSyncMaxMultiplier          = 100.0
	upstreamBillingRateSyncMinDeltaRatio          = 0.25
	upstreamBillingRateSyncMaxDeltaRatio          = 3.0
	upstreamBillingRateSyncConfirmTolerance       = 1e-6
	upstreamBillingRateSyncRejectConfirmedChanged = "confirmed_rate_changed"
)

type UpstreamBillingProbeOptions struct {
	ConfirmRateAnomaly     bool
	ExpectedRateMultiplier *float64
}

type upstreamBillingRateSyncConfirmContextKey struct{}

type upstreamBillingRateSyncConfirmation struct {
	confirmed    bool
	expectedRate *float64
}

// WithUpstreamBillingRateSyncConfirmAnomaly marks an explicit manual probe as
// having operator confirmation for expectedRate to bypass the relative delta
// anomaly guard (never bypassing the hard legal (0, 100.0] bounds).
func WithUpstreamBillingRateSyncConfirmAnomaly(ctx context.Context, expectedRate float64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	rate := expectedRate
	return context.WithValue(ctx, upstreamBillingRateSyncConfirmContextKey{}, upstreamBillingRateSyncConfirmation{
		confirmed:    true,
		expectedRate: &rate,
	})
}

func upstreamBillingRateSyncConfirmAnomaly(ctx context.Context) (bool, *float64) {
	if ctx == nil {
		return false, nil
	}
	state, ok := ctx.Value(upstreamBillingRateSyncConfirmContextKey{}).(upstreamBillingRateSyncConfirmation)
	if !ok || !state.confirmed {
		return false, nil
	}
	return true, state.expectedRate
}

var (
	ErrUpstreamBillingProbeUnavailable = infraerrors.ServiceUnavailable(
		"UPSTREAM_BILLING_PROBE_UNAVAILABLE", "upstream billing probe is unavailable",
	)
	ErrUpstreamBillingProbeAccountInvalid = infraerrors.BadRequest(
		"UPSTREAM_BILLING_PROBE_ACCOUNT_INVALID", "account is not an API key account",
	)
	ErrUpstreamBillingProbeIdentityChanged = infraerrors.Conflict(
		"UPSTREAM_BILLING_PROBE_IDENTITY_CHANGED", "account identity changed during upstream billing probe; retry the probe",
	)
	ErrUpstreamBillingRateSyncBulkConflict = infraerrors.Conflict(
		"UPSTREAM_BILLING_RATE_SYNC_BULK_CONFLICT",
		"account rate multiplier cannot be changed in bulk while upstream billing rate sync is enabled",
	)
	ErrUpstreamBillingRateSyncConflict = infraerrors.Conflict(
		"UPSTREAM_BILLING_RATE_SYNC_CONFLICT",
		"account rate multiplier cannot be changed while upstream billing rate sync is enabled",
	)
)

const (
	UpstreamBillingProbeStatusOK          = "ok"
	UpstreamBillingProbeStatusUnsupported = "unsupported"
	UpstreamBillingProbeStatusFailed      = "failed"
	// UpstreamBillingProbeStatusPending marks a balance read that is still being
	// retried for an upstream already recognised as Sub2API / New API. It is
	// deliberately not a failure: the account list keeps the last successful
	// value (see upstream_balance_retry.go).
	UpstreamBillingProbeStatusPending = "pending"
)

// UpstreamBillingProbeSettings controls the periodic probe runner.
type UpstreamBillingProbeSettings struct {
	Enabled                bool `json:"enabled"`
	IntervalMinutes        int  `json:"interval_minutes"`
	BalanceIntervalMinutes int  `json:"balance_interval_minutes"`
}

// UpstreamBillingProbeSnapshot is persisted in accounts.extra. Data is kept as
// a sanitized map so future response fields do not require a database change.
type UpstreamBillingProbeSnapshot struct {
	Status          string         `json:"status"`
	Data            map[string]any `json:"data,omitempty"`
	ReceivedAt      *time.Time     `json:"received_at,omitempty"`
	FreshUntil      *time.Time     `json:"fresh_until,omitempty"`
	LastAttemptAt   time.Time      `json:"last_attempt_at"`
	NextProbeAt     time.Time      `json:"next_probe_at"`
	RateNextProbeAt *time.Time     `json:"rate_next_probe_at,omitempty"`
	FailureCount    int            `json:"failure_count,omitempty"`
	HTTPStatus      int            `json:"http_status,omitempty"`
	LastError       string         `json:"last_error,omitempty"`
	// ErrorCode provides a sanitized, granular failure classification (e.g.
	// invalid_key, ip_forbidden, rate_limited, timeout, blocked_host) while
	// preserving LastError for backward compatibility.
	ErrorCode string `json:"error_code,omitempty"`
	// SyncedRateMultiplier records the value this probe wrote into
	// accounts.rate_multiplier. It is only set when the account opted into rate
	// sync and the declared value passed the write-back range check, so the
	// stored snapshot always answers "did this probe move the account rate, and
	// to what" without a separate history table.
	SyncedRateMultiplier   *float64                 `json:"synced_rate_multiplier,omitempty"`
	RateSyncRejectedReason string                   `json:"rate_sync_rejected_reason,omitempty"`
	RateSyncRejectedValue  *float64                 `json:"rate_sync_rejected_value,omitempty"`
	RateSyncRejectedAt     *time.Time               `json:"rate_sync_rejected_at,omitempty"`
	Balance                *UpstreamBalanceSnapshot `json:"balance,omitempty"`
	// UpstreamKind is what the probe recognised the upstream as (see the
	// UpstreamKind* constants). It is kept across failed probes, because a
	// timeout says nothing about which software the upstream runs.
	UpstreamKind string `json:"upstream_kind,omitempty"`
}

// UpstreamBillingProbeResult is returned by manual probe endpoints.
type UpstreamBillingProbeResult struct {
	AccountID int64                         `json:"account_id"`
	Snapshot  *UpstreamBillingProbeSnapshot `json:"snapshot,omitempty"`
	Error     string                        `json:"error,omitempty"`
}

// UpstreamBillingRateSnapshotItem is the compact representation used by the
// account table's background refresh. It intentionally excludes credentials,
// runtime counters, and usage data from the response.
type UpstreamBillingRateSnapshotItem struct {
	AccountID         int64                         `json:"account_id"`
	Schedulable       *bool                         `json:"schedulable,omitempty"`
	Snapshot          *UpstreamBillingProbeSnapshot `json:"snapshot"`
	BalanceAlertState *UpstreamBalanceAlertState    `json:"balance_alert_state,omitempty"`
	BalancePause      *UpstreamBalancePause         `json:"balance_pause,omitempty"`
	RateGuardPause    *UpstreamRateGuardPause       `json:"rate_guard_pause,omitempty"`
}

// BuildUpstreamBillingRateSnapshotItems projects account rows into the
// read-only payload used by the rate refresh endpoint. Decode snapshots here
// so malformed or legacy extra data is handled consistently with probe logic.
func BuildUpstreamBillingRateSnapshotItems(accounts []Account) []UpstreamBillingRateSnapshotItem {
	items := make([]UpstreamBillingRateSnapshotItem, 0, len(accounts))
	for _, account := range accounts {
		schedulable := account.Schedulable
		var snapshot *UpstreamBillingProbeSnapshot
		var alertState *UpstreamBalanceAlertState
		var balancePause *UpstreamBalancePause
		var rateGuardPause *UpstreamRateGuardPause
		// The billing endpoint is supported by every API-key platform; limiting
		// this projection to OpenAI would make the background refresh erase the
		// other platforms' persisted snapshots from the table.
		if account.Type == AccountTypeAPIKey {
			snapshot = decodeUpstreamBillingProbeSnapshot(account.Extra)
			alertState = UpstreamBalanceAlertStateFromExtra(account.Extra)
			balancePause = UpstreamBalancePauseFromExtra(account.Extra)
			rateGuardPause = UpstreamRateGuardPauseFromExtra(account.Extra)
		}
		items = append(items, UpstreamBillingRateSnapshotItem{
			AccountID:         account.ID,
			Schedulable:       &schedulable,
			Snapshot:          snapshot,
			BalanceAlertState: alertState,
			BalancePause:      balancePause,
			RateGuardPause:    rateGuardPause,
		})
	}
	return items
}

type upstreamBillingProbeResponse struct {
	Object                  string          `json:"object"`
	SchemaVersion           int             `json:"schema_version"`
	BillingScope            string          `json:"billing_scope"`
	GroupRateMultiplier     *float64        `json:"group_rate_multiplier"`
	UserRateMultiplier      *float64        `json:"user_rate_multiplier"`
	ResolvedRateMultiplier  *float64        `json:"resolved_rate_multiplier"`
	PeakRateEnabled         *bool           `json:"peak_rate_enabled"`
	PeakStart               *string         `json:"peak_start"`
	PeakEnd                 *string         `json:"peak_end"`
	PeakRateMultiplier      *float64        `json:"peak_rate_multiplier"`
	AppliedPeakMultiplier   *float64        `json:"applied_peak_multiplier"`
	EffectiveRateMultiplier *float64        `json:"effective_rate_multiplier"`
	Timezone                *string         `json:"timezone"`
	ModelTimePricing        json.RawMessage `json:"model_time_pricing,omitempty"`
	UnscheduledModels       json.RawMessage `json:"unscheduled_time_pricing_models,omitempty"`
	ObservedAt              string          `json:"observed_at"`
}

// GetUpstreamBillingProbeSettings returns defaults when the setting is absent.
func (s *SettingService) GetUpstreamBillingProbeSettings(ctx context.Context) (*UpstreamBillingProbeSettings, error) {
	defaults := defaultUpstreamBillingProbeSettings()
	if s == nil || s.settingRepo == nil {
		return defaults, nil
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyUpstreamBillingProbeSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return defaults, nil
		}
		return nil, fmt.Errorf("get upstream billing probe settings: %w", err)
	}
	if strings.TrimSpace(value) == "" {
		return defaults, nil
	}
	settings := UpstreamBillingProbeSettings{Enabled: defaults.Enabled}
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return nil, fmt.Errorf("parse upstream billing probe settings: %w", err)
	}
	if settings.IntervalMinutes == 0 {
		settings.IntervalMinutes = defaults.IntervalMinutes
	}
	if settings.BalanceIntervalMinutes == 0 {
		settings.BalanceIntervalMinutes = settings.IntervalMinutes
	}
	normalizeUpstreamBillingProbeSettings(&settings)
	return &settings, nil
}

// SetUpstreamBillingProbeSettings validates and persists the runner settings.
func (s *SettingService) SetUpstreamBillingProbeSettings(ctx context.Context, settings *UpstreamBillingProbeSettings) error {
	if s == nil || s.settingRepo == nil {
		return fmt.Errorf("setting repository is unavailable")
	}
	if settings == nil {
		return infraerrors.BadRequest("INVALID_UPSTREAM_BILLING_PROBE_SETTINGS", "settings cannot be nil")
	}
	if settings.IntervalMinutes < upstreamBillingProbeMinIntervalMinutes || settings.IntervalMinutes > upstreamBillingProbeMaxIntervalMinutes {
		return infraerrors.BadRequest(
			"INVALID_UPSTREAM_BILLING_PROBE_INTERVAL",
			fmt.Sprintf("interval_minutes must be between %d and %d", upstreamBillingProbeMinIntervalMinutes, upstreamBillingProbeMaxIntervalMinutes),
		)
	}
	if settings.BalanceIntervalMinutes == 0 {
		settings.BalanceIntervalMinutes = settings.IntervalMinutes
	} else if settings.BalanceIntervalMinutes < upstreamBillingProbeMinIntervalMinutes || settings.BalanceIntervalMinutes > upstreamBillingProbeMaxIntervalMinutes {
		return infraerrors.BadRequest(
			"INVALID_UPSTREAM_BILLING_PROBE_BALANCE_INTERVAL",
			fmt.Sprintf("balance_interval_minutes must be between %d and %d", upstreamBillingProbeMinIntervalMinutes, upstreamBillingProbeMaxIntervalMinutes),
		)
	}
	normalizeUpstreamBillingProbeSettings(settings)
	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal upstream billing probe settings: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyUpstreamBillingProbeSettings, string(data)); err != nil {
		return err
	}
	s.broadcastSettingsChanged(ctx)
	return nil
}

func defaultUpstreamBillingProbeSettings() *UpstreamBillingProbeSettings {
	return &UpstreamBillingProbeSettings{
		Enabled:                true,
		IntervalMinutes:        upstreamBillingProbeDefaultIntervalMinutes,
		BalanceIntervalMinutes: upstreamBillingProbeDefaultIntervalMinutes,
	}
}

func normalizeUpstreamBillingProbeSettings(settings *UpstreamBillingProbeSettings) {
	if settings.IntervalMinutes < upstreamBillingProbeMinIntervalMinutes {
		settings.IntervalMinutes = upstreamBillingProbeMinIntervalMinutes
	}
	if settings.IntervalMinutes > upstreamBillingProbeMaxIntervalMinutes {
		settings.IntervalMinutes = upstreamBillingProbeMaxIntervalMinutes
	}
	if settings.BalanceIntervalMinutes == 0 {
		settings.BalanceIntervalMinutes = settings.IntervalMinutes
	}
	if settings.BalanceIntervalMinutes < upstreamBillingProbeMinIntervalMinutes {
		settings.BalanceIntervalMinutes = upstreamBillingProbeMinIntervalMinutes
	}
	if settings.BalanceIntervalMinutes > upstreamBillingProbeMaxIntervalMinutes {
		settings.BalanceIntervalMinutes = upstreamBillingProbeMaxIntervalMinutes
	}
}

func probeIntervalsFromSettings(settings *UpstreamBillingProbeSettings) (rateMinutes, balanceMinutes int) {
	if settings == nil {
		return upstreamBillingProbeDefaultIntervalMinutes, upstreamBillingProbeDefaultIntervalMinutes
	}
	copySettings := *settings
	if copySettings.IntervalMinutes == 0 {
		copySettings.IntervalMinutes = upstreamBillingProbeDefaultIntervalMinutes
	}
	normalizeUpstreamBillingProbeSettings(&copySettings)
	return copySettings.IntervalMinutes, copySettings.BalanceIntervalMinutes
}

// ValidateUpstreamBillingProbeIntervalMinutes validates an optional per-account
// probe interval override: 0 clears the override (follow global default);
// positive values must fall within [5, 1440] minutes.
func ValidateUpstreamBillingProbeIntervalMinutes(minutes int) error {
	if minutes == 0 {
		return nil
	}
	if minutes < upstreamBillingProbeMinIntervalMinutes || minutes > upstreamBillingProbeMaxIntervalMinutes {
		return infraerrors.BadRequest(
			"INVALID_UPSTREAM_BILLING_PROBE_INTERVAL",
			fmt.Sprintf("interval_minutes must be 0 or between %d and %d", upstreamBillingProbeMinIntervalMinutes, upstreamBillingProbeMaxIntervalMinutes),
		)
	}
	return nil
}

// ValidateUpstreamBillingProbeBalanceIntervalMinutes validates an optional per-account
// balance probe interval override: 0 clears the override; positive values must be [5, 1440].
func ValidateUpstreamBillingProbeBalanceIntervalMinutes(minutes int) error {
	if minutes == 0 {
		return nil
	}
	if minutes < upstreamBillingProbeMinIntervalMinutes || minutes > upstreamBillingProbeMaxIntervalMinutes {
		return infraerrors.BadRequest(
			"INVALID_UPSTREAM_BILLING_PROBE_BALANCE_INTERVAL",
			fmt.Sprintf("balance_interval_minutes must be 0 or between %d and %d", upstreamBillingProbeMinIntervalMinutes, upstreamBillingProbeMaxIntervalMinutes),
		)
	}
	return nil
}

func parseStrictProbeIntervalExtraValue(raw any, isBalance bool) (int, bool, error) {
	if raw == nil {
		return 0, false, nil
	}
	var parsed int
	switch v := raw.(type) {
	case int:
		parsed = v
	case int32:
		parsed = int(v)
	case int64:
		if v < 0 || v > int64(upstreamBillingProbeMaxIntervalMinutes) {
			return 0, false, probeIntervalValidationErr(isBalance)
		}
		parsed = int(v)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v < 0 || v > float64(upstreamBillingProbeMaxIntervalMinutes) {
			return 0, false, probeIntervalValidationErr(isBalance)
		}
		parsed = int(v)
	case json.Number:
		i, err := v.Int64()
		if err != nil || i < 0 || i > int64(upstreamBillingProbeMaxIntervalMinutes) {
			return 0, false, probeIntervalValidationErr(isBalance)
		}
		parsed = int(i)
	default:
		return 0, false, probeIntervalValidationErr(isBalance)
	}
	if isBalance {
		if err := ValidateUpstreamBillingProbeBalanceIntervalMinutes(parsed); err != nil {
			return 0, false, err
		}
	} else {
		if err := ValidateUpstreamBillingProbeIntervalMinutes(parsed); err != nil {
			return 0, false, err
		}
	}
	if parsed == 0 {
		return 0, false, nil
	}
	return parsed, true, nil
}

func probeIntervalValidationErr(isBalance bool) error {
	if isBalance {
		return infraerrors.BadRequest(
			"INVALID_UPSTREAM_BILLING_PROBE_BALANCE_INTERVAL",
			fmt.Sprintf("balance_interval_minutes must be 0 or an integer between %d and %d", upstreamBillingProbeMinIntervalMinutes, upstreamBillingProbeMaxIntervalMinutes),
		)
	}
	return infraerrors.BadRequest(
		"INVALID_UPSTREAM_BILLING_PROBE_INTERVAL",
		fmt.Sprintf("interval_minutes must be 0 or an integer between %d and %d", upstreamBillingProbeMinIntervalMinutes, upstreamBillingProbeMaxIntervalMinutes),
	)
}

// ValidateAndNormalizeUpstreamBillingProbeIntervalsExtra validates per-account
// interval overrides on any raw extra map write path. Invalid types or out-of-range
// values return 400; nil/0 normalizes cleanly to deleted (follow default).
func ValidateAndNormalizeUpstreamBillingProbeIntervalsExtra(extra map[string]any) error {
	if extra == nil {
		return nil
	}
	if raw, exists := extra[UpstreamBillingProbeIntervalMinutesExtraKey]; exists {
		val, hasVal, err := parseStrictProbeIntervalExtraValue(raw, false)
		if err != nil {
			return err
		}
		if hasVal {
			extra[UpstreamBillingProbeIntervalMinutesExtraKey] = val
		} else {
			delete(extra, UpstreamBillingProbeIntervalMinutesExtraKey)
		}
	}
	if raw, exists := extra[UpstreamBillingProbeBalanceIntervalMinutesExtraKey]; exists {
		val, hasVal, err := parseStrictProbeIntervalExtraValue(raw, true)
		if err != nil {
			return err
		}
		if hasVal {
			extra[UpstreamBillingProbeBalanceIntervalMinutesExtraKey] = val
		} else {
			delete(extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
		}
	}
	return nil
}

// ExtractUpstreamBillingProbeIntervalOverride reads an optional integer override from extra.
// Returns (0, false, nil) when absent/nil/0 or invalid.
func ExtractUpstreamBillingProbeIntervalOverride(extra map[string]any, key string) (int, bool) {
	if extra == nil {
		return 0, false
	}
	raw, exists := extra[key]
	if !exists || raw == nil {
		return 0, false
	}
	val, hasVal, err := parseStrictProbeIntervalExtraValue(raw, key == UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
	if err != nil || !hasVal {
		return 0, false
	}
	return val, true
}

func resolveAccountProbeIntervalsFromBase(account *Account, baseRateMinutes, baseBalanceMinutes int) (rateMinutes, balanceMinutes int) {
	rateMinutes, balanceMinutes = baseRateMinutes, baseBalanceMinutes
	if account == nil || account.Extra == nil {
		return rateMinutes, balanceMinutes
	}
	if accRate, hasRate := ExtractUpstreamBillingProbeIntervalOverride(account.Extra, UpstreamBillingProbeIntervalMinutesExtraKey); hasRate {
		rateMinutes = accRate
	}
	if accBalance, hasBalance := ExtractUpstreamBillingProbeIntervalOverride(account.Extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey); hasBalance {
		balanceMinutes = accBalance
	}
	return rateMinutes, balanceMinutes
}

// ClampUpstreamBillingProbeSnapshotDeadlines tightens future next_probe_at deadlines
// in an existing snapshot when an operator lowers a per-account probe interval so
// the shorter cadence takes effect immediately without altering the due-scan SQL.
// Deadlines belonging to active failure/rate-limit backoff (429 Retry-After,
// exponential retry backoff, or pending retries) are preserved untouched.
func ClampUpstreamBillingProbeSnapshotDeadlines(rawSnapshot any, rateMinutes, balanceMinutes int, now time.Time) (any, bool) {
	if rawSnapshot == nil || (rateMinutes <= 0 && balanceMinutes <= 0) {
		return rawSnapshot, false
	}
	encoded, err := json.Marshal(rawSnapshot)
	if err != nil {
		return rawSnapshot, false
	}
	var snap UpstreamBillingProbeSnapshot
	if err := json.Unmarshal(encoded, &snap); err != nil || snap.Status == "" {
		return rawSnapshot, false
	}
	nowUTC := now.UTC()
	changed := false
	clampDeadline := func(current time.Time, base time.Time, intervalMin int) (time.Time, bool) {
		if intervalMin <= 0 || current.IsZero() {
			return current, false
		}
		if base.IsZero() {
			base = nowUTC
		}
		target := base.Add(time.Duration(intervalMin) * time.Minute)
		if current.After(target) {
			return target, true
		}
		return current, false
	}
	rateInBackoff := snap.Status == UpstreamBillingProbeStatusFailed ||
		snap.FailureCount > 0 ||
		snap.HTTPStatus == http.StatusTooManyRequests ||
		snap.ErrorCode == "rate_limited"
	rateRejectionBlocksBoth := rateInBackoff &&
		(snap.HTTPStatus == http.StatusTooManyRequests ||
			snap.HTTPStatus == http.StatusUnauthorized ||
			snap.HTTPStatus == http.StatusForbidden)
	if rateMinutes > 0 && !rateInBackoff {
		if next, ok := clampDeadline(snap.NextProbeAt, snap.LastAttemptAt, rateMinutes); ok {
			snap.NextProbeAt = next
			changed = true
		}
		if snap.RateNextProbeAt != nil {
			if next, ok := clampDeadline(*snap.RateNextProbeAt, snap.LastAttemptAt, rateMinutes); ok {
				snap.RateNextProbeAt = probeTimePtr(next)
				changed = true
			}
		}
	}
	if balanceMinutes > 0 && !rateRejectionBlocksBoth && snap.Balance != nil && snap.Balance.NextProbeAt != nil {
		balanceInBackoff := snap.Balance.Status == UpstreamBillingProbeStatusFailed ||
			snap.Balance.Status == UpstreamBillingProbeStatusPending ||
			snap.Balance.RetryCount > 0 ||
			snap.Balance.HTTPStatus == http.StatusTooManyRequests
		if !balanceInBackoff {
			base := snap.Balance.LastAttemptAt
			if base.IsZero() {
				base = snap.LastAttemptAt
			}
			if next, ok := clampDeadline(*snap.Balance.NextProbeAt, base, balanceMinutes); ok {
				balCopy := *snap.Balance
				balCopy.NextProbeAt = probeTimePtr(next)
				snap.Balance = &balCopy
				if !rateInBackoff && (snap.NextProbeAt.IsZero() || next.Before(snap.NextProbeAt)) {
					snap.NextProbeAt = next
				}
				changed = true
			}
		}
	}
	if !changed {
		return rawSnapshot, false
	}
	return &snap, true
}

// NewUpstreamBillingRateSyncRebaselineDeadline creates the bounded RFC3339 expiry
// stored under UpstreamBillingRateSyncRebaselineExtraKey when credentials rotate.
func NewUpstreamBillingRateSyncRebaselineDeadline(now time.Time) string {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return now.UTC().Add(UpstreamBillingRateSyncRebaselineTTL).Format(time.RFC3339)
}

// UpstreamBillingRateSyncRebaselinePendingAt returns true only when extra carries
// a valid, unexpired RFC3339 rebaseline deadline relative to now.
func UpstreamBillingRateSyncRebaselinePendingAt(extra map[string]any, now time.Time) bool {
	if extra == nil {
		return false
	}
	raw, ok := extra[UpstreamBillingRateSyncRebaselineExtraKey].(string)
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	deadline, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return now.UTC().Before(deadline)
}

func upstreamBillingRateSyncRebaselinePending(account *Account, now time.Time) bool {
	if account == nil {
		return false
	}
	return UpstreamBillingRateSyncRebaselinePendingAt(account.Extra, now)
}

// UpstreamBillingProbeService discovers a remote Sub2API billing snapshot.
type UpstreamBillingProbeService struct {
	accountOps         *AccountOpsService
	accountRepo        AccountRepository
	groupRepo          GroupRepository
	accountTestService *AccountTestService
	settingService     *SettingService

	parentCtx    context.Context
	parentCancel context.CancelFunc
	wg           sync.WaitGroup
	mu           sync.Mutex
	started      bool
	stopped      bool
	cycleMu      sync.Mutex
	// probeGroup deduplicates public /api/status metadata fetches in upstream_balance_newapi.go.
	probeGroup           singleflight.Group
	probeFlightsMu       sync.Mutex
	probeFlights         map[string]*upstreamProbeFlight
	balanceCache         boundedNewAPIBalanceCache
	statusCache          boundedNewAPIStatusCache
	sharedWalletCache    boundedSharedBalanceCache
	sameKeyBalanceCache  boundedSharedBalanceCache
	siteGates            boundedSiteGatePool
	hostThrottles        boundedHostThrottlePool
	accountInvalidations boundedAccountInvalidationTracker
	probeSlots           chan struct{}
	now                  func() time.Time
	lockCache            LeaderLockCache
	db                   *sql.DB
	instanceID           string

	rateGuardMu       sync.Mutex
	rateGuardCursorID int64

	pushNotifierMu sync.RWMutex
	pushNotifier   PushNotifier
	cooldownMu     sync.RWMutex
	cooldownCache  BalanceNotifyCooldownCache
	emailSenderMu  sync.RWMutex
	emailSender    upstreamBalanceAlertEmailSender
	subsiteRepo    SubsiteRepository
	subsiteService *SubsiteService
	userRepo       UserRepository
}

type upstreamBillingProbeSnapshotWriter interface {
	UpdateUpstreamBillingProbeSnapshot(context.Context, *Account, *UpstreamBillingProbeSnapshot, *float64) error
}

type upstreamBillingProbeDueAccountLister interface {
	ListDueUpstreamBillingProbeAccounts(context.Context, time.Time, int) ([]Account, error)
}

func NewUpstreamBillingProbeService(
	accountRepo AccountRepository,
	accountTestService *AccountTestService,
	settingService *SettingService,
) *UpstreamBillingProbeService {
	ctx, cancel := context.WithCancel(context.Background())
	return &UpstreamBillingProbeService{
		accountRepo:        accountRepo,
		accountTestService: accountTestService,
		settingService:     settingService,
		parentCtx:          ctx,
		parentCancel:       cancel,
		probeSlots:         make(chan struct{}, upstreamBillingProbeConcurrency),
		now:                time.Now,
		instanceID:         uuid.NewString(),
	}
}

func (s *UpstreamBillingProbeService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if s == nil {
		return
	}
	s.lockCache = lockCache
	s.db = db
}

// SetGroupRepository wires optional GroupRepository so the rate-guard evaluator
// can compare upstream multipliers against bound group selling prices.
func (s *UpstreamBillingProbeService) SetGroupRepository(groupRepo GroupRepository) {
	if s == nil {
		return
	}
	s.groupRepo = groupRepo
}

// SetPushNotifier wires the optional Bark push channel for per-account upstream balance alerts.
func (s *UpstreamBillingProbeService) SetPushNotifier(n PushNotifier) {
	if s == nil {
		return
	}
	s.pushNotifierMu.Lock()
	s.pushNotifier = n
	s.pushNotifierMu.Unlock()
}

func (s *UpstreamBillingProbeService) getPushNotifier() PushNotifier {
	if s == nil {
		return nil
	}
	s.pushNotifierMu.RLock()
	n := s.pushNotifier
	s.pushNotifierMu.RUnlock()
	return n
}

// SetCooldownCache wires the cluster Redis cooldown cache used to deduplicate upstream balance alerts.
func (s *UpstreamBillingProbeService) SetCooldownCache(cache BalanceNotifyCooldownCache) {
	if s == nil {
		return
	}
	s.cooldownMu.Lock()
	s.cooldownCache = cache
	s.cooldownMu.Unlock()
}

func (s *UpstreamBillingProbeService) getCooldownCache() BalanceNotifyCooldownCache {
	if s == nil {
		return nil
	}
	s.cooldownMu.RLock()
	cache := s.cooldownCache
	s.cooldownMu.RUnlock()
	return cache
}

// SetEmailService wires the outbound email transport for upstream balance alerts.
func (s *UpstreamBillingProbeService) SetEmailService(emailService *email.EmailService) {
	if s == nil {
		return
	}
	s.emailSenderMu.Lock()
	if emailService == nil {
		s.emailSender = nil
	} else {
		s.emailSender = emailService
	}
	s.emailSenderMu.Unlock()
}

func (s *UpstreamBillingProbeService) getEmailSender() upstreamBalanceAlertEmailSender {
	if s == nil {
		return nil
	}
	s.emailSenderMu.RLock()
	sender := s.emailSender
	s.emailSenderMu.RUnlock()
	return sender
}

// SetSubsiteRepository wires optional SubsiteRepository for strict tenant resolution on subsite accounts.
func (s *UpstreamBillingProbeService) SetSubsiteRepository(repo SubsiteRepository) {
	if s == nil {
		return
	}
	s.subsiteRepo = repo
}

// SetSubsiteService wires optional SubsiteService for active subsite tenant branding lookup.
func (s *UpstreamBillingProbeService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
}

// SetUserRepository wires optional UserRepository for resolving subsite owner / primary admin emails.
func (s *UpstreamBillingProbeService) SetUserRepository(userRepo UserRepository) {
	if s == nil {
		return
	}
	s.userRepo = userRepo
}

// ProvideUpstreamBillingProbeService starts the process-wide periodic runner.
func ProvideUpstreamBillingProbeService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	accountTestService *AccountTestService,
	settingService *SettingService,
	lockCache LeaderLockCache,
	db *sql.DB,
	accountOps *AccountOpsService,
	emailService *email.EmailService,
	subsiteService *SubsiteService,
	userRepo UserRepository,
) *UpstreamBillingProbeService {
	svc := NewUpstreamBillingProbeService(accountRepo, accountTestService, settingService)
	svc.SetGroupRepository(groupRepo)
	svc.SetLeaderLock(lockCache, db)
	svc.SetAccountOpsService(accountOps)
	svc.SetEmailService(emailService)
	svc.SetSubsiteService(subsiteService)
	if subsiteService != nil {
		svc.SetSubsiteRepository(subsiteService.Repository())
	}
	svc.SetUserRepository(userRepo)
	startBackgroundJob(svc.Start)
	return svc
}

func (s *UpstreamBillingProbeService) Start() {
	if BackgroundJobsDisabled() {
		return
	}
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.started || s.stopped {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.wg.Add(1)
	s.mu.Unlock()
	go s.runLoop()
}

func (s *UpstreamBillingProbeService) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	if s.parentCancel != nil {
		s.parentCancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *UpstreamBillingProbeService) runLoop() {
	defer s.wg.Done()
	_ = s.RunDue(s.parentCtx)
	_ = s.EvaluateDueRateGuards(s.parentCtx)
	ticker := time.NewTicker(upstreamBillingProbeCycleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.parentCtx.Done():
			return
		case <-ticker.C:
			if err := s.RunDue(s.parentCtx); err != nil {
				logger.LegacyPrintf("service.upstream_billing_probe", "run_due_failed: err=%v", err)
			}
			if err := s.EvaluateDueRateGuards(s.parentCtx); err != nil {
				logger.LegacyPrintf("service.upstream_billing_probe", "evaluate_rate_guards_failed: err=%v", err)
			}
			if err := s.RunDueMultimodalProbes(s.parentCtx); err != nil {
				logger.LegacyPrintf("service.openai_multimodal_probe", "run_due_multimodal_probes_failed: err=%v", err)
			}
		}
	}
}

// EvaluateDueRateGuards re-evaluates bounded opt-in rate-guarded accounts on a
// periodic cadence so peak/valley transitions (upstream or group selling price)
// and manual rate adjustments are enforced even between HTTP billing probes.
func (s *UpstreamBillingProbeService) EvaluateDueRateGuards(ctx context.Context) error {
	if s == nil || s.accountRepo == nil {
		return nil
	}
	lister, ok := s.accountRepo.(upstreamRateGuardLister)
	if !ok {
		return nil
	}
	guardRepo, ok := s.accountRepo.(upstreamRateGuardRepository)
	if !ok {
		return nil
	}
	release, acquired, err := s.tryAcquireLeaderLock(ctx, upstreamRateGuardLeaderLockKey)
	if err != nil {
		return fmt.Errorf("acquire upstream rate guard leader lock: %w", err)
	}
	if !acquired {
		return nil
	}
	defer release()

	s.rateGuardMu.Lock()
	afterID := s.rateGuardCursorID
	s.rateGuardMu.Unlock()

	now := s.currentTime()
	evaluated := 0
	for evaluated < upstreamRateGuardMaxPerCycle {
		if ctx.Err() != nil {
			s.rateGuardMu.Lock()
			s.rateGuardCursorID = afterID
			s.rateGuardMu.Unlock()
			return ctx.Err()
		}
		batchLimit := upstreamRateGuardCycleLimit
		if remaining := upstreamRateGuardMaxPerCycle - evaluated; remaining < batchLimit {
			batchLimit = remaining
		}
		accounts, err := lister.ListUpstreamRateGuardAccounts(ctx, afterID, batchLimit)
		if err != nil {
			return fmt.Errorf("list upstream rate guard accounts: %w", err)
		}
		if len(accounts) == 0 {
			afterID = 0
			break
		}
		for i := range accounts {
			if ctx.Err() != nil {
				s.rateGuardMu.Lock()
				s.rateGuardCursorID = afterID
				s.rateGuardMu.Unlock()
				return ctx.Err()
			}
			evaluateAndApplyLoadedAccountUpstreamRateGuard(ctx, s.accountRepo, guardRepo, s.groupRepo, &accounts[i], now, true)
			afterID = accounts[i].ID
			evaluated++
		}
		if len(accounts) < batchLimit {
			afterID = 0
			break
		}
	}
	s.rateGuardMu.Lock()
	s.rateGuardCursorID = afterID
	s.rateGuardMu.Unlock()
	return nil
}

// RunDue executes at most one bounded batch of due accounts.
func (s *UpstreamBillingProbeService) RunDue(ctx context.Context) error {
	if s == nil || s.accountRepo == nil {
		return nil
	}
	s.cycleMu.Lock()
	defer s.cycleMu.Unlock()

	settings, err := s.getSettings(ctx)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return nil
	}
	runRelease, acquired, lockErr := s.tryAcquireLeaderLock(ctx, upstreamBillingProbeLeaderLockKey)
	if lockErr != nil {
		return fmt.Errorf("acquire upstream billing probe leader lock: %w", lockErr)
	}
	if !acquired {
		return nil
	}
	defer runRelease()

	lockNow := time.Now()
	cadenceRelease, acquired, lockErr := s.tryAcquireLeaderLock(ctx, upstreamBillingProbeLeaderLockKeyAt(lockNow))
	if lockErr != nil {
		return fmt.Errorf("acquire upstream billing probe cadence lock: %w", lockErr)
	}
	if !acquired {
		return nil
	}
	defer releaseUpstreamBillingProbeLeaderLock(cadenceRelease, lockNow.Truncate(upstreamBillingProbeCycleInterval).Add(upstreamBillingProbeCycleInterval))

	now := s.currentTime()
	s.sweepDedupCaches(now)
	accounts, err := s.listDueAccounts(ctx, now)
	if err != nil {
		return fmt.Errorf("list enabled upstream billing probes: %w", err)
	}
	due := make([]Account, 0, len(accounts))
	for i := range accounts {
		account := accounts[i]
		if !isUpstreamBillingProbeAccount(&account) || !account.IsActive() || !upstreamBillingProbeScheduled(&account) {
			continue
		}
		snapshot := decodeUpstreamBillingProbeSnapshot(account.Extra)
		if upstreamBillingProbeNotDueYet(snapshot, now) {
			continue
		}
		due = append(due, account)
	}
	sort.SliceStable(due, func(i, j int) bool {
		left, leftOK := upstreamBillingProbeEffectiveNextProbeAt(decodeUpstreamBillingProbeSnapshot(due[i].Extra))
		right, rightOK := upstreamBillingProbeEffectiveNextProbeAt(decodeUpstreamBillingProbeSnapshot(due[j].Extra))
		if !leftOK && !rightOK {
			return due[i].ID < due[j].ID
		}
		if !leftOK {
			return true
		}
		if !rightOK {
			return false
		}
		if left.Equal(right) {
			return due[i].ID < due[j].ID
		}
		return left.Before(right)
	})
	if len(due) > upstreamBillingProbeMaxPerCycle {
		due = due[:upstreamBillingProbeMaxPerCycle]
	}

	rateInterval, balanceInterval := probeIntervalsFromSettings(settings)
	maxPerHost := upstreamBillingProbeScheduledHostConcurrency
	if maxPerHost < 1 {
		maxPerHost = 1
	}
	if maxPerHost > upstreamBillingProbeConcurrency {
		maxPerHost = upstreamBillingProbeConcurrency
	}
	// Partition due accounts by normalized upstream hostname so multiple keys
	// targeting the same host (even across subsites, proxies, or ports) are
	// throttled and paced together instead of firing concurrent WAF/429 bursts,
	// while distinct hosts execute concurrently up to upstreamBillingProbeConcurrency.
	hostOrder := make([]string, 0, len(due))
	dueByHost := make(map[string][]Account, len(due))
	for i := range due {
		hostKey := upstreamProbeNormalizedHost(&due[i])
		if _, exists := dueByHost[hostKey]; !exists {
			hostOrder = append(hostOrder, hostKey)
		}
		dueByHost[hostKey] = append(dueByHost[hostKey], due[i])
	}

	collector := newAutoPriorityRateChangeCollector()
	runCtx := withAutoPriorityRateChangeCollector(ctx, collector)

	hostQueues := make(map[string]chan int64, len(hostOrder))
	for _, hostKey := range hostOrder {
		accountsForHost := dueByHost[hostKey]
		q := make(chan int64, len(accountsForHost))
		for i := range accountsForHost {
			q <- accountsForHost[i].ID
		}
		close(q)
		hostQueues[hostKey] = q
	}

	// Launch bounded round-robin workers across distinct hosts so queued
	// accounts never enter singleflight or burn execCtx timeouts while waiting
	// for global probe slots, and a slow host never starves other hosts.
	var group errgroup.Group
	group.SetLimit(upstreamBillingProbeConcurrency)
dispatchLoop:
	for pass := 0; pass < maxPerHost; pass++ {
		for _, hostKey := range hostOrder {
			if runCtx.Err() != nil {
				break dispatchLoop
			}
			if pass >= len(dueByHost[hostKey]) {
				continue
			}
			host := hostKey
			q := hostQueues[host]
			group.Go(func() error {
				for accountID := range q {
					if runCtx.Err() != nil {
						return nil
					}
					releaseHost, acquired := s.acquireHostThrottle(runCtx, host, maxPerHost, upstreamSameHostProbeStaggerDelay)
					if !acquired {
						return nil
					}
					func() {
						madeNet := false
						defer func() { releaseHost(madeNet) }()
						probeCtx, netCalls := withUpstreamProbeNetworkCounter(runCtx)
						_, probeErr := s.probeScheduledAccountWithIntervals(probeCtx, accountID, rateInterval, balanceInterval)
						madeNet = netCalls.Load() > 0
						if probeErr != nil {
							logger.LegacyPrintf("service.upstream_billing_probe", "probe_due_failed: account_id=%d err=%v", accountID, probeErr)
						}
					}()
				}
				return nil
			})
		}
	}
	err = group.Wait()
	if targets := collector.Targets(); len(targets) > 0 && ctx.Err() == nil {
		ReconcileAutoPriorityGroupsForRateChangedAccounts(ctx, s.accountRepo, s.groupRepo, targets, "upstream_billing_probe_scheduled", nil)
	}
	return err
}

func (s *UpstreamBillingProbeService) listDueAccounts(ctx context.Context, now time.Time) ([]Account, error) {
	if lister, ok := s.accountRepo.(upstreamBillingProbeDueAccountLister); ok {
		return lister.ListDueUpstreamBillingProbeAccounts(ctx, now, upstreamBillingProbeMaxPerCycle)
	}
	// Non-production repositories and older adapters keep the generic path. The
	// runner still truncates before issuing network requests.
	return s.accountRepo.FindByExtraField(ctx, UpstreamBillingProbeEnabledExtraKey, true)
}

func (s *UpstreamBillingProbeService) getSettings(ctx context.Context) (*UpstreamBillingProbeSettings, error) {
	if s.settingService == nil {
		return defaultUpstreamBillingProbeSettings(), nil
	}
	return s.settingService.GetUpstreamBillingProbeSettings(ctx)
}

func (s *UpstreamBillingProbeService) GetSettings(ctx context.Context) (*UpstreamBillingProbeSettings, error) {
	return s.getSettings(ctx)
}

type upstreamBillingProbeDefaultsApplier interface {
	ApplyUpstreamBillingProbeGlobalIntervals(ctx context.Context, now time.Time, rateMinutes, balanceMinutes int, resetOverrides bool) (int64, error)
}

func (s *UpstreamBillingProbeService) UpdateSettings(ctx context.Context, settings *UpstreamBillingProbeSettings) error {
	if s == nil || s.settingService == nil {
		return ErrUpstreamBillingProbeUnavailable
	}
	if err := s.settingService.SetUpstreamBillingProbeSettings(ctx, settings); err != nil {
		return err
	}
	if applier, ok := s.accountRepo.(upstreamBillingProbeDefaultsApplier); ok && settings != nil {
		rateInterval, balanceInterval := probeIntervalsFromSettings(settings)
		if _, applyErr := applier.ApplyUpstreamBillingProbeGlobalIntervals(ctx, s.currentTime(), rateInterval, balanceInterval, false); applyErr != nil {
			logger.LegacyPrintf("service.upstream_billing_probe", "tighten_global_probe_deadlines_failed: err=%v", applyErr)
		}
	}
	return nil
}

// ApplyGlobalDefaults applies the current global rate/balance probe intervals
// to existing main-site API-key accounts. When resetOverrides is true,
// per-account custom probe intervals are cleared so accounts follow the global
// default intervals; future non-backoff deadlines are clamped in both modes.
func (s *UpstreamBillingProbeService) ApplyGlobalDefaults(ctx context.Context, resetOverrides bool) (int64, error) {
	if s == nil || s.accountRepo == nil {
		return 0, ErrUpstreamBillingProbeUnavailable
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return 0, err
	}
	applier, ok := s.accountRepo.(upstreamBillingProbeDefaultsApplier)
	if !ok {
		return 0, ErrUpstreamBillingProbeUnavailable
	}
	rateInterval, balanceInterval := probeIntervalsFromSettings(settings)
	return applier.ApplyUpstreamBillingProbeGlobalIntervals(ctx, s.currentTime(), rateInterval, balanceInterval, resetOverrides)
}

// ProbeAccount performs one manual or scheduled probe. Manual calls ignore both switches.
func (s *UpstreamBillingProbeService) ProbeAccount(ctx context.Context, accountID int64) (*UpstreamBillingProbeSnapshot, error) {
	if s == nil || s.accountRepo == nil {
		return nil, ErrUpstreamBillingProbeUnavailable
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return nil, err
	}
	rateInterval, balanceInterval := probeIntervalsFromSettings(settings)
	return s.probeAccountWithModeAndIntervals(ctx, accountID, rateInterval, balanceInterval, false)
}

// ProbeAccountWithOptions performs a manual probe with explicit options such as
// anomaly-rate confirmation.
func (s *UpstreamBillingProbeService) ProbeAccountWithOptions(ctx context.Context, accountID int64, opts UpstreamBillingProbeOptions) (*UpstreamBillingProbeSnapshot, error) {
	if opts.ConfirmRateAnomaly {
		if opts.ExpectedRateMultiplier == nil ||
			math.IsNaN(*opts.ExpectedRateMultiplier) ||
			math.IsInf(*opts.ExpectedRateMultiplier, 0) ||
			*opts.ExpectedRateMultiplier <= 0 {
			return nil, infraerrors.BadRequest(
				"EXPECTED_RATE_MULTIPLIER_REQUIRED",
				"expected_rate_multiplier must be a positive number when confirm_rate_anomaly is true",
			)
		}
		ctx = WithUpstreamBillingRateSyncConfirmAnomaly(ctx, *opts.ExpectedRateMultiplier)
	}
	return s.ProbeAccount(ctx, accountID)
}

type upstreamProbeAutomatedContextKey struct{}
type upstreamProbeForceBalanceContextKey struct{}

// withUpstreamProbeAutomated marks automated background probes (periodic runner
// and AccountOps balance refresh) so auth failure exponential backoff keeps
// progressing instead of resetting to 30m like an explicit admin manual refresh.
func withUpstreamProbeAutomated(ctx context.Context) context.Context {
	return context.WithValue(ctx, upstreamProbeAutomatedContextKey{}, true)
}

func withUpstreamProbeForceBalance(ctx context.Context) context.Context {
	return context.WithValue(ctx, upstreamProbeForceBalanceContextKey{}, true)
}

func upstreamProbeForcesBalance(ctx context.Context) bool {
	forced, _ := ctx.Value(upstreamProbeForceBalanceContextKey{}).(bool)
	return forced
}

func upstreamProbeIsAutomated(ctx context.Context) bool {
	automated, _ := ctx.Value(upstreamProbeAutomatedContextKey{}).(bool)
	return automated
}

// probeAutomatedAccount performs one automated background refresh without the
// rate-probe opt-in gate or 1s/3s/9s retry sleeps (used by AccountOps scanner).
func (s *UpstreamBillingProbeService) probeAutomatedAccount(ctx context.Context, accountID int64) (*UpstreamBillingProbeSnapshot, error) {
	return s.ProbeAccount(withUpstreamProbeAutomated(ctx), accountID)
}

// probeAutomatedAccountForceBalance refreshes balance immediately for urgent ETA
// accounts, bypassing the normal balance freshness skip while still honoring error backoffs.
func (s *UpstreamBillingProbeService) probeAutomatedAccountForceBalance(ctx context.Context, accountID int64) (*UpstreamBillingProbeSnapshot, error) {
	return s.ProbeAccount(withUpstreamProbeForceBalance(withUpstreamProbeAutomated(ctx)), accountID)
}

func (s *UpstreamBillingProbeService) probeScheduledAccount(ctx context.Context, accountID int64, intervalMinutes int) (*UpstreamBillingProbeSnapshot, error) {
	return s.probeScheduledAccountWithIntervals(ctx, accountID, intervalMinutes, intervalMinutes)
}

func (s *UpstreamBillingProbeService) probeScheduledAccountWithIntervals(ctx context.Context, accountID int64, rateIntervalMinutes, balanceIntervalMinutes int) (*UpstreamBillingProbeSnapshot, error) {
	// Scheduled rounds are allowed to sleep between balance read attempts.
	// Manual probes (ProbeAccount) run on the admin request path and are not
	// marked, so they never block on a retry.
	return s.probeAccountWithModeAndIntervals(withUpstreamProbeAutomated(withUpstreamBalanceRetry(ctx)), accountID, rateIntervalMinutes, balanceIntervalMinutes, true)
}

func (s *UpstreamBillingProbeService) probeAccountWithMode(ctx context.Context, accountID int64, intervalMinutes int, requireEnabled bool) (*UpstreamBillingProbeSnapshot, error) {
	return s.probeAccountWithModeAndIntervals(ctx, accountID, intervalMinutes, intervalMinutes, requireEnabled)
}

type upstreamProbeFlight struct {
	done      chan struct{}
	cancel    context.CancelFunc
	waiters   int
	canceling bool
	val       *UpstreamBillingProbeSnapshot
	err       error
	panicVal  any
}

func (s *UpstreamBillingProbeService) deriveSingleflightExecContext(callerCtx context.Context) (context.Context, context.CancelFunc) {
	baseCtx := s.parentCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	timeout := upstreamBillingProbeSingleflightTimeout
	if upstreamBalanceRetryAllowed(callerCtx) {
		timeout = upstreamBillingProbeScheduledFlightTimeout
	}
	execCtx, cancel := context.WithTimeout(baseCtx, timeout)
	if upstreamProbeIsAutomated(callerCtx) {
		execCtx = withUpstreamProbeAutomated(execCtx)
	}
	if upstreamProbeForcesBalance(callerCtx) {
		execCtx = withUpstreamProbeForceBalance(execCtx)
	}
	if upstreamBalanceRetryAllowed(callerCtx) {
		execCtx = withUpstreamBalanceRetry(execCtx)
	}
	if batchID := upstreamProbeBatchID(callerCtx); batchID != "" {
		execCtx = withUpstreamProbeBatchDedup(execCtx, batchID)
	}
	if confirmed, expectedRate := upstreamBillingRateSyncConfirmAnomaly(callerCtx); confirmed && expectedRate != nil {
		execCtx = WithUpstreamBillingRateSyncConfirmAnomaly(execCtx, *expectedRate)
	}
	if callerCtx != nil {
		if counter, ok := callerCtx.Value(upstreamProbeNetworkCounterKey{}).(*atomic.Int32); ok && counter != nil {
			execCtx = context.WithValue(execCtx, upstreamProbeNetworkCounterKey{}, counter)
		}
		if collector := autoPriorityRateChangeCollectorFromContext(callerCtx); collector != nil {
			execCtx = withAutoPriorityRateChangeCollector(execCtx, collector)
		}
	}
	return execCtx, cancel
}

func (s *UpstreamBillingProbeService) doProbeSingleflight(
	ctx context.Context,
	key string,
	fn func(execCtx context.Context) (*UpstreamBillingProbeSnapshot, error),
) (*UpstreamBillingProbeSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var flight *upstreamProbeFlight
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		s.probeFlightsMu.Lock()
		if s.probeFlights == nil {
			s.probeFlights = make(map[string]*upstreamProbeFlight)
		}
		existing, exists := s.probeFlights[key]
		if exists {
			if existing.canceling {
				// Wait for the unwinding flight to exit so we never run two
				// concurrent probes for the same account or inherit its cancel error.
				waitDone := existing.done
				s.probeFlightsMu.Unlock()
				select {
				case <-waitDone:
					continue
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			existing.waiters++
			flight = existing
			s.probeFlightsMu.Unlock()
			break
		}

		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			s.probeFlightsMu.Unlock()
			return nil, context.Canceled
		}
		s.wg.Add(1)
		s.mu.Unlock()

		execCtx, cancel := s.deriveSingleflightExecContext(ctx)
		flight = &upstreamProbeFlight{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		s.probeFlights[key] = flight
		s.probeFlightsMu.Unlock()

		go func() {
			defer s.wg.Done()
			defer func() {
				if r := recover(); r != nil {
					flight.panicVal = r
				}
				cancel()
				s.probeFlightsMu.Lock()
				if s.probeFlights[key] == flight {
					delete(s.probeFlights, key)
				}
				s.probeFlightsMu.Unlock()
				close(flight.done)
			}()
			flight.val, flight.err = fn(execCtx)
		}()
		break
	}

	select {
	case <-flight.done:
		if flight.panicVal != nil {
			panic(flight.panicVal)
		}
		return flight.val, flight.err
	case <-ctx.Done():
		s.probeFlightsMu.Lock()
		flight.waiters--
		lastWaiter := flight.waiters <= 0
		if lastWaiter {
			flight.canceling = true
		}
		s.probeFlightsMu.Unlock()
		if lastWaiter {
			flight.cancel()
			// Drain fast cancellations synchronously while bounding caller wait
			// so a slow DB/alert hook never blocks a timed-out HTTP caller.
			if upstreamProbeCancelDrainTimeout > 0 {
				timer := time.NewTimer(upstreamProbeCancelDrainTimeout)
				select {
				case <-flight.done:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
				case <-timer.C:
				}
			}
		}
		return nil, ctx.Err()
	}
}

func (s *UpstreamBillingProbeService) probeAccountWithModeAndIntervals(ctx context.Context, accountID int64, rateIntervalMinutes, balanceIntervalMinutes int, requireEnabled bool) (*UpstreamBillingProbeSnapshot, error) {
	key := strconv.FormatInt(accountID, 10)
	if confirmed, expectedRate := upstreamBillingRateSyncConfirmAnomaly(ctx); confirmed && expectedRate != nil {
		key = fmt.Sprintf("%d:confirm:%.6f", accountID, *expectedRate)
	}
	run := func() (*UpstreamBillingProbeSnapshot, error) {
		return s.doProbeSingleflight(ctx, key, func(execCtx context.Context) (*UpstreamBillingProbeSnapshot, error) {
			account, loadErr := s.accountRepo.GetByID(execCtx, accountID)
			if loadErr != nil {
				return nil, loadErr
			}
			if !isUpstreamBillingProbeAccount(account) {
				return nil, ErrUpstreamBillingProbeAccountInvalid
			}
			if requireEnabled {
				if !account.IsActive() || !upstreamBillingProbeScheduled(account) {
					return nil, nil
				}
				if snapshot := decodeUpstreamBillingProbeSnapshot(account.Extra); upstreamBillingProbeNotDueYet(snapshot, s.currentTime()) {
					return nil, nil
				}
			}
			// Acquire the per-site gate BEFORE waiting for a global probe slot so
			// multiple concurrent single-account probes for the same upstream host
			// cannot consume all global slots and starve probes for other hosts.
			releaseSiteGate, waitedSiteGate, acquiredSiteGate := s.acquireSiteGate(execCtx, upstreamProbeSiteKey(account))
			if !acquiredSiteGate {
				return nil, execCtx.Err()
			}
			defer releaseSiteGate()
			waitedSlot := false
			select {
			case s.probeSlots <- struct{}{}:
				defer func() { <-s.probeSlots }()
			default:
				waitedSlot = true
				select {
				case s.probeSlots <- struct{}{}:
					defer func() { <-s.probeSlots }()
				case <-execCtx.Done():
					return nil, execCtx.Err()
				}
			}
			// Re-load and re-check only when we actually queued on the site gate or
			// global slot so a scheduled probe never runs if the account was
			// disabled or refreshed while waiting, without issuing an extra DB read
			// on the uncontended path.
			if waitedSiteGate || waitedSlot {
				account, loadErr = s.accountRepo.GetByID(execCtx, accountID)
				if loadErr != nil {
					return nil, loadErr
				}
				if !isUpstreamBillingProbeAccount(account) {
					return nil, ErrUpstreamBillingProbeAccountInvalid
				}
				if requireEnabled {
					if !account.IsActive() || !upstreamBillingProbeScheduled(account) {
						return nil, nil
					}
					if snapshot := decodeUpstreamBillingProbeSnapshot(account.Extra); upstreamBillingProbeNotDueYet(snapshot, s.currentTime()) {
						return nil, nil
					}
				}
			}
			effRateInterval, effBalanceInterval := resolveAccountProbeIntervalsFromBase(account, rateIntervalMinutes, balanceIntervalMinutes)
			return s.probeLoadedAccountWithIntervals(execCtx, account, effRateInterval, effBalanceInterval)
		})
	}
	snapshot, err := run()
	if err != nil {
		return nil, err
	}
	if snapshot == nil && !requireEnabled {
		// Coalesced onto a scheduled probe that skipped (disabled or not due yet)
		// without hitting the upstream; run the explicit manual probe now.
		return run()
	}
	return snapshot, nil
}

// ProbeAccounts performs a bounded manual batch with the same concurrency limit as the runner.
// Accounts targeting the same upstream site are serialized within the batch so
// shared wallets are read once and siblings do not fire concurrent requests.
func (s *UpstreamBillingProbeService) ProbeAccounts(ctx context.Context, accountIDs []int64) []UpstreamBillingProbeResult {
	if len(accountIDs) > upstreamBillingProbeMaxPerCycle {
		accountIDs = accountIDs[:upstreamBillingProbeMaxPerCycle]
	}
	results := make([]UpstreamBillingProbeResult, len(accountIDs))
	if s == nil || s.accountRepo == nil {
		for i, accountID := range accountIDs {
			results[i] = UpstreamBillingProbeResult{AccountID: accountID, Error: ErrUpstreamBillingProbeUnavailable.Error()}
		}
		return results
	}
	settings, settingsErr := s.getSettings(ctx)
	if settingsErr != nil {
		for i, accountID := range accountIDs {
			results[i] = UpstreamBillingProbeResult{AccountID: accountID, Error: safeProbeError(settingsErr)}
		}
		return results
	}
	rateInterval, balanceInterval := probeIntervalsFromSettings(settings)
	collector := newAutoPriorityRateChangeCollector()
	batchCtx := withAutoPriorityRateChangeCollector(withUpstreamProbeBatchDedup(ctx, uuid.NewString()), collector)

	type batchItem struct {
		index     int
		accountID int64
	}
	accountsByID := make(map[int64]*Account, len(accountIDs))
	if len(accountIDs) > 0 {
		if loaded, err := s.accountRepo.GetByIDs(batchCtx, accountIDs); err == nil {
			for _, acc := range loaded {
				if acc != nil {
					accountsByID[acc.ID] = acc
				}
			}
		}
	}
	siteOrder := make([]string, 0, len(accountIDs))
	siteBuckets := make(map[string][]batchItem, len(accountIDs))
	for i, accountID := range accountIDs {
		results[i].AccountID = accountID
		siteKey := fmt.Sprintf("account:%d", accountID)
		if acc := accountsByID[accountID]; acc != nil {
			siteKey = upstreamProbeSiteKey(acc)
		}
		if _, exists := siteBuckets[siteKey]; !exists {
			siteOrder = append(siteOrder, siteKey)
		}
		siteBuckets[siteKey] = append(siteBuckets[siteKey], batchItem{index: i, accountID: accountID})
	}

	var group errgroup.Group
	group.SetLimit(upstreamBillingProbeConcurrency)
	for _, siteKey := range siteOrder {
		items := siteBuckets[siteKey]
		if batchCtx.Err() != nil {
			for _, item := range items {
				results[item.index].Error = safeProbeError(batchCtx.Err())
			}
			continue
		}
		group.Go(func() error {
			for _, item := range items {
				if batchCtx.Err() != nil {
					results[item.index].Error = safeProbeError(batchCtx.Err())
					continue
				}
				snapshot, err := s.probeAccountWithModeAndIntervals(batchCtx, item.accountID, rateInterval, balanceInterval, false)
				if err != nil {
					results[item.index].Error = safeProbeError(err)
					continue
				}
				results[item.index].Snapshot = snapshot
			}
			return nil
		})
	}
	_ = group.Wait()
	if targets := collector.Targets(); len(targets) > 0 && ctx.Err() == nil {
		ReconcileAutoPriorityGroupsForRateChangedAccounts(ctx, s.accountRepo, s.groupRepo, targets, "upstream_billing_probe_batch", nil)
	}
	return results
}

func upstreamBillingProbeLeaderLockKeyAt(now time.Time) string {
	return fmt.Sprintf("%s:%d", upstreamBillingProbeLeaderLockKey, now.Unix()/int64(upstreamBillingProbeCycleInterval/time.Second))
}

func (s *UpstreamBillingProbeService) tryAcquireLeaderLock(ctx context.Context, key string) (func(), bool, error) {
	lockCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if s.lockCache != nil {
		acquired, err := s.lockCache.TryAcquireLeaderLock(lockCtx, key, s.instanceID, upstreamBillingProbeLeaderLockTTL)
		if err != nil {
			return nil, false, err
		}
		if !acquired {
			return nil, false, nil
		}
		return func() {
			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer releaseCancel()
			_ = s.lockCache.ReleaseLeaderLock(releaseCtx, key, s.instanceID)
		}, true, nil
	}
	if s.db != nil {
		return tryAcquireDBAdvisoryLockWithError(lockCtx, s.db, hashAdvisoryLockID(key))
	}
	return func() {}, true, nil
}

func releaseUpstreamBillingProbeLeaderLock(release func(), releaseAt time.Time) {
	delay := time.Until(releaseAt)
	if delay <= 0 {
		release()
		return
	}
	time.AfterFunc(delay, release)
}

// ScheduleAccountProbeAsync invalidates cached observations for accountID and
// triggers one bounded asynchronous probe. Concurrent manual probes for the same
// account coalesce onto the same singleflight execution without double-probing.
func (s *UpstreamBillingProbeService) ScheduleAccountProbeAsync(accountID int64) {
	if s == nil || accountID <= 0 || s.accountRepo == nil {
		return
	}
	s.InvalidateAccountCache(accountID)
	if BackgroundJobsDisabled() {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("upstream_billing_probe_async_panic", "account_id", accountID, "recover", r)
			}
		}()
		baseCtx := s.parentCtx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		ctx, cancel := context.WithTimeout(baseCtx, upstreamBillingProbeSingleflightTimeout)
		defer cancel()
		_, err := s.ProbeAccount(ctx, accountID)
		if errors.Is(err, ErrUpstreamBillingProbeIdentityChanged) && ctx.Err() == nil {
			// A prior in-flight singleflight probe for the old credentials finished
			// and failed CAS; invalidate any stale cache entry and run one fresh
			// probe for the newly persisted credentials.
			s.InvalidateAccountCache(accountID)
			_, err = s.ProbeAccount(ctx, accountID)
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			logger.LegacyPrintf("service.upstream_billing_probe", "async_probe_failed: account_id=%d err=%v", accountID, err)
		}
	}()
}

// ShouldAutoProbeAccountAfterUpdate reports whether an account is active, API-key
// eligible, and not explicitly opted out of upstream billing auto-probing.
func ShouldAutoProbeAccountAfterUpdate(account *Account) bool {
	return account != nil && account.IsActive() && isUpstreamBillingProbeAccount(account) && upstreamBillingProbeScheduled(account)
}

func (s *UpstreamBillingProbeService) SetAccountEnabled(ctx context.Context, accountID int64, enabled bool) error {
	return s.SetAccountProbeSettings(ctx, accountID, enabled, nil)
}

func (s *UpstreamBillingProbeService) SetAccountProbeSettings(ctx context.Context, accountID int64, enabled bool, rateSyncEnabled *bool) error {
	return s.SetAccountProbeSettingsWithIntervals(ctx, accountID, enabled, rateSyncEnabled, nil, nil)
}

func (s *UpstreamBillingProbeService) SetAccountProbeSettingsWithIntervals(
	ctx context.Context,
	accountID int64,
	enabled bool,
	rateSyncEnabled *bool,
	intervalMinutes *int,
	balanceIntervalMinutes *int,
) error {
	if s == nil || s.accountRepo == nil {
		return ErrUpstreamBillingProbeUnavailable
	}
	if rateSyncEnabled != nil && *rateSyncEnabled && !enabled {
		return infraerrors.BadRequest(
			"UPSTREAM_BILLING_RATE_SYNC_REQUIRES_PROBE",
			"upstream billing rate sync requires upstream billing probe",
		)
	}
	if intervalMinutes != nil {
		if err := ValidateUpstreamBillingProbeIntervalMinutes(*intervalMinutes); err != nil {
			return err
		}
	}
	if balanceIntervalMinutes != nil {
		if err := ValidateUpstreamBillingProbeBalanceIntervalMinutes(*balanceIntervalMinutes); err != nil {
			return err
		}
	}
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return err
	}
	if !isUpstreamBillingProbeAccount(account) {
		return ErrUpstreamBillingProbeAccountInvalid
	}
	updates := map[string]any{UpstreamBillingProbeEnabledExtraKey: enabled}
	if !enabled {
		updates[UpstreamBillingRateSyncEnabledExtraKey] = false
		updates[UpstreamBillingRateSyncRebaselineExtraKey] = nil
	} else if rateSyncEnabled != nil {
		updates[UpstreamBillingRateSyncEnabledExtraKey] = *rateSyncEnabled
		if !*rateSyncEnabled {
			updates[UpstreamBillingRateSyncRebaselineExtraKey] = nil
		}
	}
	if intervalMinutes != nil {
		if *intervalMinutes == 0 {
			updates[UpstreamBillingProbeIntervalMinutesExtraKey] = nil
		} else {
			updates[UpstreamBillingProbeIntervalMinutesExtraKey] = *intervalMinutes
		}
	}
	if balanceIntervalMinutes != nil {
		if *balanceIntervalMinutes == 0 {
			updates[UpstreamBillingProbeBalanceIntervalMinutesExtraKey] = nil
		} else {
			updates[UpstreamBillingProbeBalanceIntervalMinutesExtraKey] = *balanceIntervalMinutes
		}
	}
	if enabled && account.Extra != nil && (intervalMinutes != nil || balanceIntervalMinutes != nil) {
		effRate := 0
		if intervalMinutes != nil {
			effRate = *intervalMinutes
		} else if existing, ok := ExtractUpstreamBillingProbeIntervalOverride(account.Extra, UpstreamBillingProbeIntervalMinutesExtraKey); ok {
			effRate = existing
		}
		effBal := 0
		if balanceIntervalMinutes != nil {
			effBal = *balanceIntervalMinutes
		} else if existing, ok := ExtractUpstreamBillingProbeIntervalOverride(account.Extra, UpstreamBillingProbeBalanceIntervalMinutesExtraKey); ok {
			effBal = existing
		}
		if rawSnap, ok := account.Extra[UpstreamBillingProbeExtraKey]; ok && rawSnap != nil {
			if clamped, changed := ClampUpstreamBillingProbeSnapshotDeadlines(rawSnap, effRate, effBal, s.currentTime()); changed {
				updates[UpstreamBillingProbeExtraKey] = clamped
			}
		}
	}
	if err := s.accountRepo.UpdateExtra(ctx, accountID, updates); err != nil {
		return err
	}
	s.InvalidateAccountCache(accountID)
	if !enabled {
		// Disabling billing probing must release any active low-balance auto-pause
		// marker (while still respecting manual-off and other automated pauses) so
		// the account is not stranded unschedulable without balance observation.
		reconcileAccountUpstreamBalancePauseOnConfigChange(ctx, s.accountRepo, accountID)
	}
	return nil
}

func (s *UpstreamBillingProbeService) probeLoadedAccountWithIntervals(ctx context.Context, account *Account, rateIntervalMinutes, balanceIntervalMinutes int) (*UpstreamBillingProbeSnapshot, error) {
	probeStartSeq := s.accountInvalidations.SnapshotSeq()
	now := s.currentTime().UTC()
	if s.accountTestService == nil || s.accountTestService.httpUpstream == nil {
		return s.persistProbeFailure(ctx, account, rateIntervalMinutes, now, 0, "transport_unavailable", 0)
	}
	// 平台放宽后取数直读 credentials：所有 API-key 平台的密钥与自定义上游
	// 统一存放在 credentials.api_key / credentials.base_url。
	apiKey := account.GetCredential("api_key")
	if apiKey == "" {
		return s.persistProbeFailure(ctx, account, rateIntervalMinutes, now, 0, "missing_api_key", 0)
	}
	baseURL := account.GetCredential("base_url")
	if account.IsCNProvider() && account.IsAdaptiveAPIProtocol() {
		baseURL = account.GetCNProtocolBaseURL(APIProtocolChatCompletions)
	}
	if account.Platform == PlatformOpenAI {
		if baseURL == "" {
			// 保持官方语义：OpenAI 账号无自定义 base 时探官方域（404 → unsupported）。
			baseURL = "https://api.openai.com"
		}
	} else if upstreamBillingProbeTargetIsOfficialAPI(baseURL) {
		// 其他平台 base_url 为空或指向官方 API 根域（前端创建时会把空值
		// 填成官方默认域，且提供 us-east-1.api.x.ai 等官方区域预设）⇒
		// 必无 /v1/sub2api/billing；不发请求，直接记 unsupported，避免
		// 拿账号 Key 周期性请求官方域的不存在路径。
		snapshot := upstreamBillingProbeFailureSnapshot(account, rateIntervalMinutes, now, 0, "unsupported", 0)
		snapshot.UpstreamKind = UpstreamKindOfficial
		alignStaleBalanceNextProbeAt(snapshot, now)
		if err := s.updateSnapshot(ctx, account, snapshot, nil); err != nil {
			return nil, err
		}
		return snapshot, nil
	}
	normalizedBaseURL, err := s.accountTestService.validateUpstreamBaseURLForAccount(account, baseURL)
	if err != nil {
		return s.persistProbeFailure(ctx, account, rateIntervalMinutes, now, 0, "invalid_base_url", 0)
	}
	proxyURL := ""
	if account.ProxyID != nil {
		if account.Proxy == nil {
			return s.persistProbeFailure(ctx, account, rateIntervalMinutes, now, 0, "proxy_unavailable", 0)
		}
		if account.Proxy.ID != *account.ProxyID {
			return nil, ErrUpstreamBillingProbeIdentityChanged
		}
		proxyURL = account.Proxy.URL()
	}

	target := upstreamBillingProbeTarget{apiKey: apiKey, proxyURL: proxyURL}
	rateResult := upstreamBillingProbeHTTPResult{statusCode: http.StatusNotFound}
	previous := decodeUpstreamBillingProbeSnapshot(account.Extra)
	automated := upstreamProbeIsAutomated(ctx)
	previousRate := account.BillingRateMultiplier()

	skipRateAsNewAPI := previous != nil && previous.UpstreamKind == UpstreamKindNewAPI
	rateDeadlineNotDue := automated &&
		!skipRateAsNewAPI &&
		previous != nil &&
		previous.RateNextProbeAt != nil &&
		now.Before(*previous.RateNextProbeAt)
	skipRateFresh := rateDeadlineNotDue &&
		previous.Status == UpstreamBillingProbeStatusOK &&
		previous.Data != nil
	skipRateBackoff := rateDeadlineNotDue && !skipRateFresh
	skipRate := skipRateFresh || skipRateBackoff

	var (
		snapshot     *UpstreamBillingProbeSnapshot
		syncRate     *float64
		rateProbedOK bool
	)
	if skipRate {
		lastAttemptAt := now
		if skipRateBackoff && !previous.LastAttemptAt.IsZero() {
			lastAttemptAt = previous.LastAttemptAt
		}
		snapshot = &UpstreamBillingProbeSnapshot{
			Status:                 previous.Status,
			Data:                   cloneBalanceData(previous.Data),
			ReceivedAt:             previous.ReceivedAt,
			FreshUntil:             previous.FreshUntil,
			LastAttemptAt:          lastAttemptAt,
			NextProbeAt:            *previous.RateNextProbeAt,
			RateNextProbeAt:        probeTimePtr(*previous.RateNextProbeAt),
			FailureCount:           previous.FailureCount,
			HTTPStatus:             previous.HTTPStatus,
			LastError:              previous.LastError,
			ErrorCode:              previous.ErrorCode,
			SyncedRateMultiplier:   previous.SyncedRateMultiplier,
			RateSyncRejectedReason: previous.RateSyncRejectedReason,
			RateSyncRejectedValue:  previous.RateSyncRejectedValue,
			RateSyncRejectedAt:     previous.RateSyncRejectedAt,
			Balance:                previous.Balance,
			UpstreamKind:           normalizeUpstreamKind(previous.UpstreamKind),
		}
	} else {
		if !skipRateAsNewAPI {
			rateURL := buildOpenAIEndpointURL(normalizedBaseURL, "/v1/sub2api/billing")
			rateResult = upstreamProbeFetchWithTransientRetry(ctx, s.currentTime, func() upstreamBillingProbeHTTPResult {
				return s.fetchUpstreamProbeBody(ctx, account, target, rateURL, upstreamBillingProbeMaxBodyBytes)
			})
		}
		allowAnomalyOverride, expectedRate := upstreamBillingRateSyncConfirmAnomaly(ctx)
		snapshot, syncRate = upstreamBillingRateSnapshotFromResultWithOptionsAndMode(
			account, rateIntervalMinutes, now, rateResult, previousRate, allowAnomalyOverride, expectedRate, automated,
		)
		if previous != nil {
			snapshot.UpstreamKind = normalizeUpstreamKind(previous.UpstreamKind)
		}
		if snapshot.Status == UpstreamBillingProbeStatusOK {
			snapshot.UpstreamKind = UpstreamKindSub2API
			snapshot.RateNextProbeAt = probeTimePtr(snapshot.NextProbeAt)
			rateProbedOK = true
		} else if !skipRateAsNewAPI && snapshot.Status == UpstreamBillingProbeStatusFailed {
			// Preserve the failed rate probe's retry deadline so a longer balance
			// interval (or shared-wallet reuse) never postpones rate recovery.
			snapshot.RateNextProbeAt = probeTimePtr(snapshot.NextProbeAt)
		}
	}

	rateAuthRejected := !skipRate && !skipRateAsNewAPI &&
		(rateResult.statusCode == http.StatusUnauthorized || rateResult.statusCode == http.StatusForbidden)
	if rateAuthRejected {
		s.evictSharedBalanceOnAuthFailure(account, target, normalizedBaseURL)
	}

	balanceAllowed := upstreamBalanceProbeAllowedForSnapshot(normalizedBaseURL, rateResult, previous)
	if skipRate {
		// Honor an active upstream rejection backoff (401/403/429) on a known
		// Sub2API account across both rate and balance reads until the backoff
		// deadline elapses; otherwise allow the balance-only wake to proceed.
		priorRateBlockedBoth := skipRateBackoff &&
			previous != nil &&
			upstreamSnapshotIsKnownSub2API(previous) &&
			(previous.HTTPStatus == http.StatusUnauthorized ||
				previous.HTTPStatus == http.StatusForbidden ||
				previous.HTTPStatus == http.StatusTooManyRequests)
		balanceAllowed = !priorRateBlockedBoth && !upstreamBillingProbeTargetIsOfficialAPI(normalizedBaseURL)
	}
	skipBalanceFresh := automated &&
		!upstreamProbeForcesBalance(ctx) &&
		previous != nil &&
		previous.Balance != nil &&
		previous.Balance.Status == UpstreamBillingProbeStatusOK &&
		previous.Balance.LastError == "" &&
		previous.Balance.RetryCount == 0 &&
		upstreamBalanceSnapshotNotDueYet(previous.Balance, now)

	observedNewBalance := false
	if balanceAllowed && !skipBalanceFresh {
		if !rateAuthRejected && s.tryReuseSharedBalance(ctx, account, target, normalizedBaseURL, balanceIntervalMinutes, now, previous, snapshot) {
			if !rateFailureBlocksStatusPromotion(snapshot, now) {
				promoteSnapshotStatusForHealthyBalance(snapshot)
			}
			if snapshot.Balance != nil && snapshot.Balance.NextProbeAt != nil {
				snapshot.NextProbeAt = *snapshot.Balance.NextProbeAt
			}
		} else {
			observedNewBalance = s.identifyUpstreamAndReadBalance(ctx, account, target, normalizedBaseURL, balanceIntervalMinutes, now, rateResult, previous, snapshot)
			if snapshot.Balance != nil && (snapshot.Balance.LastError == "invalid_key" || snapshot.Balance.LastError == "ip_forbidden") {
				s.evictSharedBalanceOnAuthFailure(account, target, normalizedBaseURL)
			}
		}
	} else if !balanceAllowed && !skipRate && upstreamProbeRejectedKey(rateResult) {
		snapshot.Balance = upstreamBalanceSnapshotFromResult(rateResult, snapshot.Balance, balanceIntervalMinutes, now)
		if !snapshot.NextProbeAt.IsZero() {
			snapshot.Balance.NextProbeAt = probeTimePtr(snapshot.NextProbeAt)
		}
	} else if !balanceAllowed && !skipRate && rateResult.failure != "" &&
		snapshot.Balance != nil && snapshot.Balance.Status != UpstreamBillingProbeStatusUnsupported {
		// Propagate rate-probe transport failures (timeout/connection error/SSRF
		// block) onto the retained balance snapshot so last_attempt_at, last_error,
		// retry_count, and next_probe_at stay accurate instead of showing an
		// unexplained multi-day stale timestamp. Preserve explicit unsupported
		// verdicts so custom relays do not flip to pending/failed on rate blips.
		snapshot.Balance = upstreamBalanceRetryPendingSnapshot(snapshot.Balance, now, 0, rateResult.failure)
		if !snapshot.NextProbeAt.IsZero() {
			snapshot.Balance.NextProbeAt = probeTimePtr(snapshot.NextProbeAt)
		}
	}

	// Only align balance & rate deadlines when THIS probe performed a live
	// balance read; reused observations keep their donor-based deadline.
	balanceLiveOK := observedNewBalance &&
		snapshot.Balance != nil &&
		snapshot.Balance.Status == UpstreamBillingProbeStatusOK &&
		snapshot.Balance.LastError == "" &&
		snapshot.Balance.RetryCount == 0

	reconcileUpstreamBillingProbeSchedule(
		snapshot,
		now,
		rateIntervalMinutes,
		balanceIntervalMinutes,
		rateProbedOK,
		balanceLiveOK,
		retryAfter(rateResult.header, now),
	)

	if err := s.updateSnapshot(ctx, account, snapshot, syncRate); err != nil {
		return nil, err
	}
	if balanceLiveOK {
		// Publish into shared dedup caches only AFTER the donor snapshot has
		// been persisted successfully, guarded by the per-account invalidation
		// generation captured before the probe started.
		s.publishSharedBalanceIfCurrent(ctx, account, target, normalizedBaseURL, snapshot, probeStartSeq)
	}
	rateChanged := syncRate != nil && !equalBillingMultiplier(previousRate, *syncRate)
	if rateChanged {
		// 写回是后台任务的裸 SQL，不经过管理端路由，因此不会产生 audit_logs 行。
		// old_rate_multiplier 是本次探测开始时读到的值，并已纳入写回 SQL 的 CAS 校验。
		slog.Info("upstream_billing_rate_sync_applied",
			"source", "upstream_billing_probe",
			"account_id", account.ID,
			"old_rate_multiplier", previousRate,
			"new_rate_multiplier", *syncRate,
		)
	}
	evaluateAndApplyAccountUpstreamRateGuard(ctx, s.accountRepo, s.groupRepo, account.ID, now)
	if rateChanged {
		target := autoPriorityTargetFromAccount(account)
		if collector := autoPriorityRateChangeCollectorFromContext(ctx); collector != nil {
			collector.Record(target)
		} else {
			ReconcileAutoPriorityGroupsForRateChangedAccounts(
				ctx,
				s.accountRepo,
				s.groupRepo,
				[]autoPriorityRateChangeTarget{target},
				"upstream_billing_probe",
				nil,
			)
		}
	}
	s.evaluateUpstreamBalanceAlert(ctx, account, snapshot, s.currentTime().UTC())
	return snapshot, nil
}

// reconcileUpstreamBillingProbeSchedule keeps snapshot.NextProbeAt equal to
// the earliest next wake-up needed by either the rate probe or the balance
// probe, while aligning both when they share the same interval and ran in the
// same round so they never drift into double wakes.
func reconcileUpstreamBillingProbeSchedule(
	snapshot *UpstreamBillingProbeSnapshot,
	now time.Time,
	rateIntervalMinutes int,
	balanceIntervalMinutes int,
	rateProbedOK bool,
	balanceOK bool,
	rateRetryAfter time.Duration,
) {
	if snapshot == nil {
		return
	}
	if snapshot.UpstreamKind == UpstreamKindNewAPI {
		snapshot.RateNextProbeAt = nil
		alignStaleBalanceNextProbeAt(snapshot, now)
		return
	}
	if rateProbedOK && balanceOK &&
		rateIntervalMinutes == balanceIntervalMinutes &&
		rateRetryAfter == 0 &&
		snapshot.RateNextProbeAt != nil &&
		snapshot.Balance != nil {
		aligned := *snapshot.RateNextProbeAt
		snapshot.Balance.NextProbeAt = probeTimePtr(aligned)
		snapshot.NextProbeAt = aligned
		return
	}
	earliest := snapshot.NextProbeAt
	consider := func(candidate *time.Time) {
		if candidate == nil || candidate.IsZero() || !candidate.After(now) {
			return
		}
		if earliest.IsZero() || candidate.Before(earliest) {
			earliest = *candidate
		}
	}
	consider(snapshot.RateNextProbeAt)
	if snapshot.Balance != nil &&
		snapshot.Balance.Status == UpstreamBillingProbeStatusOK &&
		snapshot.Balance.LastError == "" &&
		snapshot.Balance.RetryCount == 0 {
		consider(snapshot.Balance.NextProbeAt)
	}
	if !earliest.IsZero() {
		snapshot.NextProbeAt = earliest
	}
	alignStaleBalanceNextProbeAt(snapshot, now)
}

// alignStaleBalanceNextProbeAt prevents any skip/fallback/failure path from
// persisting a past (or legacy 9999 sentinel) balance.next_probe_at alongside a
// future top-level next_probe_at, which would otherwise cause the due-scan SQL
// to repeatedly pull the same row to the front of the bounded queue.
func alignStaleBalanceNextProbeAt(snapshot *UpstreamBillingProbeSnapshot, now time.Time) {
	if snapshot == nil || snapshot.Balance == nil || snapshot.Balance.NextProbeAt == nil ||
		snapshot.NextProbeAt.IsZero() || !snapshot.NextProbeAt.After(now) {
		return
	}
	balNext := *snapshot.Balance.NextProbeAt
	if balNext.IsZero() || !balNext.After(now) || balNext.Year() >= 9999 {
		preserved := *snapshot.Balance
		preserved.NextProbeAt = probeTimePtr(snapshot.NextProbeAt)
		snapshot.Balance = &preserved
	}
}

// identifyUpstreamAndReadBalance works out which software the upstream runs
// and reads its balance, updating snapshot.UpstreamKind and snapshot.Balance.
//
// Endpoints are tried in a fixed order and the first whose own schema parses
// wins; a 200 alone proves nothing, because relays commonly answer unknown
// paths with an HTML page or a generic JSON envelope.
//
//  1. /v1/usage                           -> sub2api
//  2. /api/usage/token/                   -> new-api
//  3. new-api fingerprints                -> new-api
//  4. /v1/dashboard/billing/subscription  -> OpenAI-compatible
//
// Step 3 exists because new-api answers the legacy OpenAI billing endpoints on
// purpose, for clients that only know them. "Billing answered" therefore
// cannot mean "OpenAI-billing relay" while a new-api fingerprint is present,
// and the fingerprints outrank the payload: x-new-api-version and
// x-oneapi-request-id response headers, the {"type":"new_api_error"} error
// envelope, and the /api/status document new-api and one-api share. Only when
// none of them holds does step 4 decide.
//
// A stored UpstreamKindOpenAICompatible verdict is not a cache: it is
// re-identified from the top on every probe, so an account classified before
// the fingerprints existed is corrected on its next probe instead of staying
// wrong forever.
//
// Once another kind is known, later probes go straight to that kind's endpoint,
// so a recognised upstream costs one balance request per cycle and only an
// unrecognised one is asked about every path. A recognised upstream whose
// endpoint stops parsing is re-identified from the top.
//
// The sequence stops as soon as the upstream rejects the key or asks for
// back-off (401/403/429): repeating a rejected key against more paths is how a
// relay ends up rate-limiting or banning the caller's IP.
func (s *UpstreamBillingProbeService) identifyUpstreamAndReadBalance(
	ctx context.Context,
	account *Account,
	target upstreamBillingProbeTarget,
	baseURL string,
	intervalMinutes int,
	now time.Time,
	rateResult upstreamBillingProbeHTTPResult,
	previous *UpstreamBillingProbeSnapshot,
	snapshot *UpstreamBillingProbeSnapshot,
) (observedNewBalance bool) {
	previousBalance := snapshot.Balance
	manualProbe := !upstreamProbeIsAutomated(ctx)
	// Status of the first balance endpoint asked, kept for the "custom" verdict.
	lastStatusCode := 0
	fresh := func(data map[string]any, source string, statusCode int) *UpstreamBalanceSnapshot {
		return &UpstreamBalanceSnapshot{
			Status:        UpstreamBillingProbeStatusOK,
			Data:          data,
			ReceivedAt:    probeTimePtr(now),
			FreshUntil:    probeTimePtr(now.Add(2 * time.Duration(intervalMinutes) * time.Minute)),
			LastAttemptAt: now,
			HTTPStatus:    statusCode,
			Source:        source,
		}
	}
	fetch := func(path string, maxBytes int) upstreamBillingProbeHTTPResult {
		endpointURL := buildOpenAIEndpointURL(baseURL, path)
		return upstreamProbeFetchWithTransientRetry(ctx, s.currentTime, func() upstreamBillingProbeHTTPResult {
			return s.fetchUpstreamProbeBody(ctx, account, target, endpointURL, maxBytes)
		})
	}
	// readable keeps a recognised upstream on the normal interval. The stretched
	// "unsupported" delay is for upstreams that return nothing useful; applying
	// it to one with a readable balance would leave that balance stale.
	readable := func() {
		observedNewBalance = true
		// Reading a balance is proof the upstream answers balance queries, so the
		// snapshot must not stay "unsupported" or clobbered by a non-Sub2API /
		// partial rate endpoint. Preserve genuine Sub2API rate failure backoffs
		// while keeping healthy balance status cleanly separated.
		if !rateFailureBlocksStatusPromotion(snapshot, now) {
			promoteSnapshotStatusForHealthyBalance(snapshot)
		}
		nextAt := now.Add(nextProbeDelay(intervalMinutes, retryAfter(rateResult.header, now)))
		if snapshot.Balance != nil {
			snapshot.Balance.NextProbeAt = probeTimePtr(nextAt)
		}
		snapshot.NextProbeAt = nextAt
	}
	// deferNewAPILocalPacing handles the in-process 61s per-site pacing lock:
	// never overwrite a healthy balance snapshot with failed/rate_limited or
	// mislabel an unidentified site as unsupported/balance_unavailable.
	deferNewAPILocalPacing := func(kind string) {
		if kind != "" {
			snapshot.UpstreamKind = kind
		}
		if previous != nil {
			snapshot.Status = previous.Status
			snapshot.LastError = previous.LastError
			snapshot.ErrorCode = previous.ErrorCode
			snapshot.FailureCount = previous.FailureCount
			snapshot.HTTPStatus = previous.HTTPStatus
		}
		deferredUntil := now.Add(upstreamNewAPILocalDeferralDelay)
		if previousBalance != nil {
			preserved := *previousBalance
			preserved.LastAttemptAt = now
			preserved.NextProbeAt = probeTimePtr(deferredUntil)
			snapshot.Balance = &preserved
			if previousBalance.Status == UpstreamBillingProbeStatusOK {
				snapshot.Status = UpstreamBillingProbeStatusOK
				snapshot.LastError = ""
				snapshot.ErrorCode = ""
				snapshot.FailureCount = 0
			}
		} else {
			snapshot.Balance = &UpstreamBalanceSnapshot{
				Status:        UpstreamBillingProbeStatusPending,
				LastAttemptAt: now,
			}
		}
		snapshot.NextProbeAt = deferredUntil
	}
	// applyNewAPIAuthFailure schedules bounded exponential backoff (30m -> 2h ->
	// 6h -> 24h) on 401/403 instead of parking at 9999-12-31, preserving the
	// failure reason for the UI and resetting to 30m on manual refresh.
	applyNewAPIAuthFailure := func(result upstreamBillingProbeHTTPResult) {
		reason := upstreamBalanceFailureStatus(result)
		retryCount := 1
		if !manualProbe && previousBalance != nil && previousBalance.RetryCount > 0 &&
			(previousBalance.LastError == "invalid_key" || previousBalance.LastError == "ip_forbidden") {
			retryCount = previousBalance.RetryCount + 1
		}
		balance := upstreamBalanceSnapshotFromResult(result, previousBalance, intervalMinutes, now)
		balance.Status = UpstreamBillingProbeStatusFailed
		balance.LastError = reason
		balance.RetryCount = retryCount
		snapshot.Balance = balance
		backoff := upstreamNewAPIAuthFailureBackoff(retryCount)
		if requested := retryAfter(result.header, now); requested > backoff {
			backoff = requested
		}
		snapshot.NextProbeAt = now.Add(backoff)
	}

	// newAPISignal is the first new-api fingerprint this probe saw. It outranks
	// a billing answer: new-api serves the legacy OpenAI billing endpoints for
	// compatibility, so "billing answered" cannot mean "OpenAI-billing relay"
	// once the upstream proved it is new-api.
	newAPISignal := ""
	noteResponse := func(result upstreamBillingProbeHTTPResult) {
		if newAPISignal != "" {
			return
		}
		if signal, ok := upstreamNewAPIHeaderEvidence(result.header); ok {
			newAPISignal = signal
			return
		}
		if signal, ok := upstreamNewAPIErrorEvidence(result.body); ok {
			newAPISignal = signal
		}
	}
	// The rate probe is evidence too: a new-api site answers /v1/sub2api/billing
	// with the same version header as every other path, so the fingerprint is
	// usually already known before the balance paths are asked.
	noteResponse(rateResult)

	// newAPIUsageResult caches /api/usage/token/ so fingerprinting and the
	// balance read share one request: an evidenced upstream that still serves
	// the usage payload shows a real balance in the same probe.
	var newAPIUsageResult upstreamBillingProbeHTTPResult
	newAPIUsageFetched := false
	fetchNewAPIUsage := func() upstreamBillingProbeHTTPResult {
		if newAPIUsageFetched {
			return newAPIUsageResult
		}
		newAPIUsageFetched = true
		newAPIUsageResult = s.fetchNewAPIBalance(ctx, account, target, baseURL)
		noteResponse(newAPIUsageResult)
		return newAPIUsageResult
	}

	parseNewAPI := func(body []byte) (map[string]any, error) {
		return s.parseNewAPIBalance(ctx, account, target, baseURL, body)
	}

	// adoptNewAPIFromEvidence records new-api from a fingerprint rather than
	// from the usage payload. The balance still has to come from
	// /api/usage/token/: borrowing the billing numbers is what used to render a
	// new-api site as "unlimited" with a five-figure spend.
	//
	// When that endpoint cannot answer, the operator-configured extractor is
	// consulted next (the same source the account page's custom usage column
	// uses). Only when both are unavailable does the balance become "not
	// provided": the legacy billing endpoint's spend is real and is kept as
	// "used", but its 1e8 limit is a marker and is never shown as a limit.
	adoptNewAPIFromEvidence := func(legacyUsageBody []byte) {
		usage := fetchNewAPIUsage()
		snapshot.UpstreamKind = UpstreamKindNewAPI
		if upstreamNewAPIIsLocalDeferral(usage) {
			deferNewAPILocalPacing(UpstreamKindNewAPI)
			return
		}
		if upstreamProbeAnswered(usage) {
			if data, err := parseNewAPI(usage.body); err == nil {
				snapshot.Balance = fresh(data, UpstreamBalanceSourceNewAPITokenUsage, usage.statusCode)
				upstreamNewAPIObservedTime(snapshot.Balance, usage, intervalMinutes)
				readable()
				return
			}
		}
		if upstreamProbeRejectedKey(usage) {
			if usage.statusCode == http.StatusUnauthorized || usage.statusCode == http.StatusForbidden {
				applyNewAPIAuthFailure(usage)
			} else {
				snapshot.Balance = upstreamBalanceSnapshotFromResult(usage, previousBalance, intervalMinutes, now)
				delay := upstreamNewAPIMinInterval
				if requested := retryAfter(usage.header, now); requested > delay {
					delay = requested
				}
				snapshot.NextProbeAt = now.Add(delay)
			}
			return
		}
		if custom, ok := s.customUsageBalanceSnapshot(ctx, account, intervalMinutes, now); ok {
			snapshot.Balance = custom
			readable()
			return
		}
		// Identified, but no balance endpoint answered with its schema. Show the
		// spend the upstream did report instead of a fabricated limit, and keep
		// probing on the ten-minute cadence rather than the old multi-hour delay.
		data := map[string]any{"is_valid": true, "unit": "USD", "balance_unavailable": true}
		if previousBalance != nil && previousBalance.Data != nil {
			if planName, ok := previousBalance.Data["plan_name"].(string); ok && strings.TrimSpace(planName) != "" {
				data["plan_name"] = planName
			}
		}
		if used, ok := upstreamLegacyBillingUsedUSD(legacyUsageBody); ok {
			data["quota_used"] = used
		}
		snapshot.Balance = &UpstreamBalanceSnapshot{
			Status:        UpstreamBillingProbeStatusUnsupported,
			Data:          data,
			LastAttemptAt: now,
			HTTPStatus:    usage.statusCode,
			LastError:     "unsupported",
		}
		snapshot.NextProbeAt = now.Add(unsupportedProbeDelay(retryAfter(usage.header, now)))
	}

	// checkNewAPIStatus is the last fingerprint look before a billing payload
	// decides. /api/status needs no key, so it cannot cost a rejected-key
	// penalty, and it is only asked when no cheaper signal answered.
	checkNewAPIStatus := func() bool {
		if newAPISignal != "" {
			return true
		}
		result := s.newAPIStatus(ctx, account, target, baseURL)
		noteResponse(result)
		if newAPISignal == "" && upstreamProbeAnswered(result) {
			if signal, ok := upstreamNewAPIStatusEvidence(result.body); ok {
				newAPISignal = signal
			}
		}
		return newAPISignal != ""
	}

	// readRecognisedBalance reads the balance of an upstream that was already
	// identified as Sub2API / New API. Those two never report a read failure to
	// the account list: a background round retries the read (1s/3s/9s), the last
	// successful value stays on screen, and the next scheduled round keeps
	// retrying until the upstream answers.
	readRecognisedBalance := func(kind, source string, fetch func() upstreamBillingProbeHTTPResult, parse func([]byte) (map[string]any, error)) {
		attempts := 1
		if kind != UpstreamKindNewAPI && upstreamBalanceRetryAllowed(ctx) {
			attempts = upstreamBalanceRetryAttempts
		}
		result, data, ok := upstreamBalanceReadWithClock(ctx, attempts, s.currentTime, fetch, parse)
		if ok {
			snapshot.UpstreamKind = kind
			snapshot.Balance = fresh(data, source, result.statusCode)
			if kind == UpstreamKindNewAPI {
				upstreamNewAPIObservedTime(snapshot.Balance, result, intervalMinutes)
			}
			readable()
			return
		}
		if kind == UpstreamKindNewAPI && upstreamNewAPIIsLocalDeferral(result) {
			deferNewAPILocalPacing(UpstreamKindNewAPI)
			return
		}
		snapshot.UpstreamKind = kind
		reason := upstreamBalanceFailureStatus(result)
		if kind == UpstreamKindNewAPI && (reason == "invalid_key" || reason == "ip_forbidden") {
			applyNewAPIAuthFailure(result)
			return
		}
		snapshot.Balance = upstreamBalanceRetryPendingSnapshot(previousBalance, now, result.statusCode, reason)
		if kind == UpstreamKindNewAPI {
			snapshot.Balance.Status = UpstreamBillingProbeStatusFailed
		}
		if (reason == "unsupported" || reason == "invalid_response") &&
			(previousBalance == nil || previousBalance.Status != UpstreamBillingProbeStatusOK) {
			// There is no earlier successful balance to keep and the endpoint is
			// not merely flaky: report "not provided" now (the spend carried in
			// the data stays visible) instead of a read that never ends.
			snapshot.Balance.Status = UpstreamBillingProbeStatusUnsupported
		}
		switch reason {
		case "unsupported", "invalid_response":
			// The endpoint no longer serves its own schema: the software behind
			// the domain may have changed. Drop the kind so the next round
			// identifies the upstream again (the failure is still not shown).
			snapshot.UpstreamKind = ""
		}
		// A missing or unparseable endpoint is not a transient read failure, so
		// it retries on the ten-minute cadence instead of the 1s/3s/9s recovery
		// loop. That loop is for transport errors and rejected keys.
		retryForDelay := previousBalance
		if manualProbe && retryForDelay != nil {
			// Manual refresh resets long sustained backoff to the initial tier so
			// operators are not stuck waiting 1h/24h after clicking retry.
			retryForDelay = nil
		}
		delay := upstreamBalanceRetryNextDelay(retryForDelay, upstreamProbeRejectedKey(result))
		if kind == UpstreamKindNewAPI {
			delay = upstreamNewAPIMinInterval
			if !manualProbe {
				for i := 1; i < snapshot.Balance.RetryCount && delay < 20*time.Minute; i++ {
					delay *= 2
				}
			}
			if requested := retryAfter(result.header, now); requested > delay {
				delay = requested
			}
		}
		switch reason {
		case "unsupported", "invalid_response":
			delay = unsupportedProbeDelay(retryAfter(result.header, now))
		}
		if kind == UpstreamKindNewAPI {
			// New API probes skip /v1/sub2api/billing, so snapshot.NextProbeAt
			// only held the synthetic 404 unsupported delay; honour the full
			// New API backoff and any explicit upstream Retry-After.
			snapshot.NextProbeAt = now.Add(delay)
		} else if retryAt := now.Add(delay); snapshot.NextProbeAt.IsZero() || retryAt.Before(snapshot.NextProbeAt) {
			snapshot.NextProbeAt = retryAt
		}
	}

	var rejectedSub2APIResult *upstreamBillingProbeHTTPResult
	if upstreamProbeRejectedKey(rateResult) {
		r := rateResult
		rejectedSub2APIResult = &r
	}
	newAPILocallyDeferred := false

	trySub2API := func() (done bool) {
		fetchBalance := func() upstreamBillingProbeHTTPResult {
			return s.fetchUpstreamProbeBody(ctx, account, target, upstreamBalanceProbeURL(baseURL, now), upstreamBalanceProbeMaxBodyBytes)
		}
		parseSub2APIBalance := func(body []byte) (map[string]any, error) {
			data, err := parseUpstreamBalanceResponse(body)
			if err == nil {
				stampUpstreamWalletMetadata(account, target, baseURL, data)
			}
			return data, err
		}
		if snapshot.UpstreamKind == UpstreamKindSub2API {
			readRecognisedBalance(UpstreamKindSub2API, UpstreamBalanceSourceSub2APIUsage, fetchBalance, parseSub2APIBalance)
			return true
		}
		if rejectedSub2APIResult != nil {
			// /v1/sub2api/billing already returned 401/403/429 on this
			// unidentified site: skip /v1/usage and let New API identification run.
			return false
		}
		result := upstreamProbeFetchWithTransientRetry(ctx, s.currentTime, fetchBalance)
		noteResponse(result)
		lastStatusCode = result.statusCode
		if upstreamProbeAnswered(result) {
			if data, err := parseSub2APIBalance(result.body); err == nil {
				snapshot.UpstreamKind = UpstreamKindSub2API
				snapshot.Balance = fresh(data, UpstreamBalanceSourceSub2APIUsage, result.statusCode)
				readable()
				return true
			}
		}
		if upstreamProbeRejectedKey(result) {
			// Do not block an unidentified account from trying New API when
			// /v1/usage rejects with 401/403/429 (common on New API relays/WAFs).
			r := result
			rejectedSub2APIResult = &r
			return false
		}
		return false
	}
	tryNewAPI := func() (done bool) {
		// Site root, not the model base path: see upstreamSiteRootURL.
		fetchBalance := fetchNewAPIUsage
		if snapshot.UpstreamKind == UpstreamKindNewAPI {
			readRecognisedBalance(UpstreamKindNewAPI, UpstreamBalanceSourceNewAPITokenUsage, fetchBalance, parseNewAPI)
			return true
		}
		result := fetchBalance()
		if upstreamNewAPIIsLocalDeferral(result) {
			newAPILocallyDeferred = true
			return false
		}
		if upstreamProbeAnswered(result) {
			if data, err := parseNewAPI(result.body); err == nil {
				snapshot.UpstreamKind = UpstreamKindNewAPI
				snapshot.Balance = fresh(data, UpstreamBalanceSourceNewAPITokenUsage, result.statusCode)
				upstreamNewAPIObservedTime(snapshot.Balance, result, intervalMinutes)
				readable()
				return true
			}
		}
		if upstreamProbeRejectedKey(result) {
			if newAPISignal != "" || checkNewAPIStatus() {
				snapshot.UpstreamKind = UpstreamKindNewAPI
				if result.statusCode == http.StatusUnauthorized || result.statusCode == http.StatusForbidden {
					applyNewAPIAuthFailure(result)
				} else {
					snapshot.Balance = upstreamBalanceSnapshotFromResult(result, previousBalance, intervalMinutes, now)
					delay := upstreamNewAPIMinInterval
					if requested := retryAfter(result.header, now); requested > delay {
						delay = requested
					}
					snapshot.NextProbeAt = now.Add(delay)
				}
				return true
			}
			snapshot.Balance = upstreamBalanceSnapshotFromResult(result, previousBalance, intervalMinutes, now)
			return true
		}
		return false
	}
	tryLegacy := func() (done bool) {
		subscription := fetch(upstreamLegacySubscriptionPath, upstreamKindProbeMaxBodyBytes)
		noteResponse(subscription)
		if upstreamProbeRejectedKey(subscription) {
			// The key was rejected: record the attempt and stop asking. A kind
			// is not inferred from an answer the upstream refused to give.
			snapshot.Balance = upstreamBalanceSnapshotFromResult(subscription, previousBalance, intervalMinutes, now)
			return true
		}
		// new-api's 1e8 unlimited sentinel is a fingerprint in its own right: it
		// identifies the software even when /api/status is 404 and the responses
		// carry no new-api header (production account #34747). The payload is not
		// an OpenAI balance, so it must outrank the billing fallback.
		if newAPISignal == "" && upstreamProbeAnswered(subscription) && upstreamLegacyBillingIsNewAPISentinel(subscription.body) {
			newAPISignal = "billing:newapi_unlimited_sentinel"
		}
		// new-api answers these billing endpoints for compatibility. Its
		// fingerprint outranks the payload: adopt New API instead of reading a
		// billing snapshot that was never OpenAI's. The status document is the
		// last signal consulted, and only when no cheaper one matched.
		if newAPISignal != "" || checkNewAPIStatus() {
			// The legacy usage endpoint reports the real spend in cents, which
			// stays meaningful even though the subscription limit does not.
			var legacyUsageBody []byte
			if upstreamProbeAnswered(subscription) {
				if usage := fetch(upstreamLegacyUsagePath, upstreamKindProbeMaxBodyBytes); upstreamProbeAnswered(usage) {
					legacyUsageBody = usage.body
				}
			}
			adoptNewAPIFromEvidence(legacyUsageBody)
			return true
		}
		if upstreamProbeAnswered(subscription) {
			// hard_limit_usd is the granted total, so the usage endpoint is needed
			// for what is left. It is only requested once the subscription parsed.
			if _, err := parseUpstreamLegacySubscriptionResponse(subscription.body, nil); err == nil {
				var usageBody []byte
				if usage := fetch(upstreamLegacyUsagePath, upstreamKindProbeMaxBodyBytes); upstreamProbeAnswered(usage) {
					usageBody = usage.body
				}
				if data, err := parseUpstreamLegacySubscriptionResponse(subscription.body, usageBody); err == nil {
					snapshot.UpstreamKind = UpstreamKindOpenAICompatible
					snapshot.Balance = fresh(data, UpstreamBalanceSourceLegacySubscription, subscription.statusCode)
					readable()
					return true
				}
			}
		}
		return false
	}

	// A recognised upstream is asked only about its own endpoint. If that
	// endpoint no longer parses, the kind is dropped and identification restarts
	// on the next probe rather than in this one, to keep one probe bounded.
	//
	// UpstreamKindOpenAICompatible is deliberately absent: that verdict was
	// reachable while a billing answer alone decided, so it is re-identified
	// from the top on every probe. A misclassified account is corrected on its
	// next probe instead of being trusted because a kind is already stored.
	switch snapshot.UpstreamKind {
	case UpstreamKindSub2API:
		trySub2API()
		if snapshot.Balance != nil && snapshot.Balance.Status == UpstreamBillingProbeStatusPending && snapshot.UpstreamKind != "" {
			// Identified upstream whose read is still being retried: keep the kind
			// so the next round asks the same endpoint instead of re-identifying.
			return
		}
		if snapshot.Balance == nil || snapshot.Balance.Status != UpstreamBillingProbeStatusOK {
			if snapshot.UpstreamKind != "" && snapshot.Status != UpstreamBillingProbeStatusOK && (snapshot.Balance == nil || snapshot.Balance.LastError == "unsupported" || snapshot.Balance.LastError == "invalid_response") {
				snapshot.UpstreamKind = ""
			}
		}
		return
	case UpstreamKindNewAPI:
		tryNewAPI()
		if snapshot.Balance != nil && snapshot.Balance.Status == UpstreamBillingProbeStatusPending {
			return
		}
		if snapshot.Balance == nil || (snapshot.Balance.Status != UpstreamBillingProbeStatusOK &&
			(snapshot.Balance.LastError == "unsupported" || snapshot.Balance.LastError == "invalid_response")) {
			snapshot.UpstreamKind = ""
		}
		return
	}

	if trySub2API() || tryNewAPI() {
		return
	}
	if newAPISignal != "" {
		// A fingerprint proved new-api before the billing endpoints were even
		// asked: read the balance from new-api, never from the billing payload.
		// No subscription was fetched on this path, so there is no spend to keep.
		adoptNewAPIFromEvidence(nil)
		return
	}
	if rejectedSub2APIResult != nil {
		// /v1/sub2api/billing or /v1/usage returned 401/403/429 and
		// /api/usage/token/ did not answer with New API schema. Check the
		// unauthenticated /api/status fingerprint before persisting rejection.
		if checkNewAPIStatus() {
			adoptNewAPIFromEvidence(nil)
			return
		}
		if newAPILocallyDeferred {
			deferNewAPILocalPacing("")
			return
		}
		snapshot.Balance = upstreamBalanceSnapshotFromResult(*rejectedSub2APIResult, previousBalance, intervalMinutes, now)
		return
	}
	if tryLegacy() {
		return
	}
	if newAPILocallyDeferred {
		// /api/usage/token/ was skipped due to the local 61s site pacing budget,
		// so defer instead of mislabeling the site as custom/unsupported.
		deferNewAPILocalPacing("")
		return
	}
	// Reached the upstream, the key was not rejected, and no known endpoint
	// answered with its schema. HTTPStatus is what the first balance endpoint
	// answered, which is what an operator looking at "unsupported" wants to see.
	snapshot.UpstreamKind = UpstreamKindCustom
	snapshot.Balance = &UpstreamBalanceSnapshot{
		Status:        UpstreamBillingProbeStatusUnsupported,
		LastAttemptAt: now,
		HTTPStatus:    lastStatusCode,
		LastError:     "unsupported",
	}
	return false
}

// upstreamBillingProbeTarget is the credential and route one probe uses for
// both of its upstream requests.
type upstreamBillingProbeTarget struct {
	apiKey              string
	proxyURL            string
	skipHeaderOverrides bool
}

// upstreamBillingProbeHTTPResult is one upstream GET. failure is set when no
// complete body was read; statusCode and header are kept whenever the
// upstream answered at all.
type upstreamBillingProbeHTTPResult struct {
	statusCode int
	header     http.Header
	body       []byte
	observedAt time.Time
	failure    string
}

func (s *UpstreamBillingProbeService) fetchUpstreamProbeBody(
	ctx context.Context,
	account *Account,
	target upstreamBillingProbeTarget,
	requestURL string,
	maxBodyBytes int,
) upstreamBillingProbeHTTPResult {
	reqTimeout := upstreamBillingProbeRequestTimeout
	if upstreamBalanceRetryAllowed(ctx) && upstreamBillingProbeScheduledRequestTimeout > reqTimeout {
		reqTimeout = upstreamBillingProbeScheduledRequestTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, reqTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, requestURL, bytes.NewReader(nil))
	if err != nil {
		return upstreamBillingProbeHTTPResult{failure: "request_build_failed"}
	}
	// OpenAI 账号保持官方 openai 传输画像；其他平台探测走默认画像。
	profile := HTTPUpstreamProfileDefault
	if account.Platform == PlatformOpenAI {
		profile = HTTPUpstreamProfileOpenAI
	}
	reqCtx := WithHTTPUpstreamProfile(req.Context(), profile)
	req = req.WithContext(WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(reqCtx)))
	req.Header.Set("Accept", "application/json")
	if target.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+target.apiKey)
	}
	if !target.skipHeaderOverrides {
		account.ApplyHeaderOverrides(req.Context(), req.Header)
	}
	if target.apiKey == "" {
		req.Header.Del("Authorization")
	}
	var tlsProfile *tlsfingerprint.Profile
	if s.accountTestService.tlsFPProfileService != nil {
		tlsProfile = s.accountTestService.tlsFPProfileService.ResolveTLSProfile(account)
	}
	recordUpstreamProbeNetworkCall(ctx)
	resp, err := s.accountTestService.httpUpstream.DoWithTLS(req, target.proxyURL, account.ID, account.Concurrency, tlsProfile)
	if err != nil {
		return upstreamBillingProbeHTTPResult{failure: classifyUpstreamProbeTransportError(ctx, err)}
	}
	if resp == nil || resp.Body == nil {
		return upstreamBillingProbeHTTPResult{failure: "empty_response"}
	}
	defer func() { _ = resp.Body.Close() }()
	result := upstreamBillingProbeHTTPResult{statusCode: resp.StatusCode, header: resp.Header}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(maxBodyBytes)+1))
	if readErr != nil {
		result.failure = "response_read_failed"
		return result
	}
	if len(body) > maxBodyBytes {
		result.failure = "response_too_large"
		return result
	}
	result.body = body
	return result
}

// fetchUpstreamProbeBodyFollowingRedirects asks one probe URL and follows a
// bounded number of same-origin redirects. It exists for new-api's
// /api/usage/token/ endpoint, which some deployments answer with a 302 instead
// of the document (production account #34760).
//
// Only same-origin hops are followed, so the account key is never carried to a
// different host, and a redirect that lands on a login/sign-in page is treated
// as "not available" rather than followed. Anything else keeps the redirect
// response, which the callers already read as "no schema answered".
func (s *UpstreamBillingProbeService) fetchUpstreamProbeBodyFollowingRedirects(
	ctx context.Context,
	account *Account,
	target upstreamBillingProbeTarget,
	requestURL string,
	maxBodyBytes int,
) upstreamBillingProbeHTTPResult {
	current, err := url.Parse(requestURL)
	if err != nil {
		return s.fetchUpstreamProbeBody(ctx, account, target, requestURL, maxBodyBytes)
	}
	var result upstreamBillingProbeHTTPResult
	for hop := 0; hop <= upstreamProbeMaxRedirects; hop++ {
		result = s.fetchUpstreamProbeBody(ctx, account, target, current.String(), maxBodyBytes)
		next, ok := upstreamProbeRedirectTarget(current, result)
		if !ok {
			return result
		}
		current = next
	}
	return result
}

// upstreamProbeRedirectTarget resolves one redirect hop. It refuses cross-origin
// targets and login pages, because neither can answer with a key-scoped balance
// document and the first would leak the credential-bearing request.
func upstreamProbeRedirectTarget(current *url.URL, result upstreamBillingProbeHTTPResult) (*url.URL, bool) {
	if current == nil || result.failure != "" || result.statusCode < 300 || result.statusCode >= 400 {
		return nil, false
	}
	location := strings.Trim(result.header.Get("Location"), " ")
	if location == "" || containsControlOrBackslash(location) {
		return nil, false
	}
	next, err := current.Parse(location)
	if err != nil || next.Host == "" || next.User != nil {
		return nil, false
	}
	if !strings.EqualFold(next.Scheme, current.Scheme) || !strings.EqualFold(next.Host, current.Host) {
		return nil, false
	}
	path := strings.ToLower(next.Path)
	if strings.Contains(path, "login") || strings.Contains(path, "signin") || strings.Contains(path, "sign-in") || strings.Contains(path, "sign_in") {
		return nil, false
	}
	return next, true
}

// customUsageBalanceSnapshot reads the operator-configured balance extractor
// when the probe's own new-api endpoint could not answer. It is the same source
// the account page's custom usage column reads, and it is only consulted after
// /api/usage/token/ failed, so a configured extractor never overrides a balance
// the upstream reported through its own schema.
func (s *UpstreamBillingProbeService) customUsageBalanceSnapshot(
	ctx context.Context,
	account *Account,
	intervalMinutes int,
	now time.Time,
) (*UpstreamBalanceSnapshot, bool) {
	if s == nil || s.accountOps == nil || account == nil || !opsConfiguredCustomUsage(account) {
		return nil, false
	}
	if !customUsageExplicitlyConfigured(account) {
		// The default prefill points at /v1/usage, which the probe already asked
		// as the Sub2API endpoint. Only an operator-saved extractor can point at
		// a different source, so only that one is worth a second request.
		return nil, false
	}
	if !upstreamBalanceRetryAllowed(ctx) {
		// A manual probe runs on the admin request path: record the state now and
		// let the next scheduled round fill the extractor balance. Waiting for a
		// second upstream here would block the request for its whole timeout.
		return nil, false
	}
	usage := s.accountOps.CustomUsageService()
	if usage == nil {
		return nil, false
	}
	result, err := usage.Query(ctx, account.ID, false, nil)
	if err != nil || !result.Configured || !result.Enabled || result.Error != "" {
		return nil, false
	}
	data, ok := customUsageBalanceData(result)
	if !ok {
		return nil, false
	}
	received := now
	if result.UpdatedAt != nil && !result.UpdatedAt.IsZero() {
		received = result.UpdatedAt.UTC()
	}
	return &UpstreamBalanceSnapshot{
		Status:        UpstreamBillingProbeStatusOK,
		Data:          data,
		ReceivedAt:    probeTimePtr(received),
		FreshUntil:    probeTimePtr(received.Add(2 * time.Duration(intervalMinutes) * time.Minute)),
		LastAttemptAt: now,
		Source:        UpstreamBalanceSourceCustomUsage,
	}, true
}

// customUsageBalanceData maps an extractor result into the normalised balance
// fields. Remaining is the only field that can be the headline; used/total and
// the unit are carried along for the details panel without inventing a value.
func customUsageBalanceData(result CustomUsageResult) (map[string]any, bool) {
	data := map[string]any{"is_valid": true}
	usable := false
	if remaining, ok := finiteUpstreamBalanceNumber(result.Remaining); ok {
		data["remaining"] = remaining
		usable = true
	}
	if used, ok := finiteUpstreamBalanceNumber(result.Used); ok {
		data["quota_used"] = used
	}
	if total, ok := finiteUpstreamBalanceNumber(result.Total); ok {
		data["quota_limit"] = total
	}
	if unit := strings.TrimSpace(result.Unit); unit != "" {
		data["unit"] = unit
	}
	if plan := strings.TrimSpace(result.PlanName); plan != "" {
		data["plan_name"] = plan
	}
	applyUpstreamBalanceScope(data)
	return data, usable
}

func classifyUpstreamProbeTransportError(parentCtx context.Context, err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, urlvalidator.ErrOutboundTargetNotAllowed) && !errors.Is(err, urlvalidator.ErrOutboundDNSLookupFailed) {
		return "blocked_host"
	}
	if parentCtx == nil || parentCtx.Err() == nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "timeout"
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "timeout"
		}
	}
	return "request_failed"
}

func upstreamBillingRateErrorCode(statusCode int, reason string) string {
	if reason == "unsupported" || reason == "timeout" || reason == "blocked_host" {
		return reason
	}
	switch statusCode {
	case http.StatusUnauthorized:
		return "invalid_key"
	case http.StatusForbidden:
		return "ip_forbidden"
	case http.StatusTooManyRequests:
		return "rate_limited"
	default:
		return reason
	}
}

// upstreamBillingRateSnapshotFromResultWithOptions turns one /v1/sub2api/billing response
// into the snapshot to store, plus the rate to write back when the account
// opted into rate sync. The previous balance is carried over; the caller
// replaces it when the same probe also reads the balance.
func upstreamBillingRateSnapshotFromResultWithOptions(
	account *Account,
	intervalMinutes int,
	now time.Time,
	result upstreamBillingProbeHTTPResult,
	previousRate float64,
	allowAnomalyOverride bool,
	expectedRateMultiplier *float64,
) (*UpstreamBillingProbeSnapshot, *float64) {
	return upstreamBillingRateSnapshotFromResultWithOptionsAndMode(
		account, intervalMinutes, now, result, previousRate, allowAnomalyOverride, expectedRateMultiplier, false,
	)
}

func upstreamBillingBodyLooksLikeSub2APIBilling(body []byte) bool {
	var envelope struct {
		Object string `json:"object"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return false
	}
	return envelope.Object == "sub2api.key_billing"
}

// rateFailureBlocksStatusPromotion reports whether a failed top-level rate
// probe should keep snapshot.Status="failed" when the balance probe succeeds.
// Only Sub2API relays actually serve /v1/sub2api/billing; non-Sub2API relays
// (New API, OpenAI-compatible) and relays without prior rate data that returned
// HTTP 200 non-JSON / invalid_response must never clobber a healthy balance
// probe into a red failure.
func rateFailureBlocksStatusPromotion(snapshot *UpstreamBillingProbeSnapshot, now time.Time) bool {
	if snapshot == nil || snapshot.Status != UpstreamBillingProbeStatusFailed {
		return false
	}
	if snapshot.UpstreamKind != UpstreamKindSub2API {
		return false
	}
	if snapshot.LastError == "invalid_response" && len(snapshot.Data) == 0 {
		return false
	}
	return snapshot.RateNextProbeAt != nil && now.Before(*snapshot.RateNextProbeAt)
}

func promoteSnapshotStatusForHealthyBalance(snapshot *UpstreamBillingProbeSnapshot) {
	if snapshot == nil || snapshot.Status == UpstreamBillingProbeStatusOK {
		return
	}
	snapshot.Status = UpstreamBillingProbeStatusOK
	snapshot.LastError = ""
	snapshot.ErrorCode = ""
	snapshot.FailureCount = 0
	if len(snapshot.Data) == 0 {
		snapshot.HTTPStatus = 0
		snapshot.RateNextProbeAt = nil
	}
}

func upstreamBillingRateSnapshotFromResultWithOptionsAndMode(
	account *Account,
	intervalMinutes int,
	now time.Time,
	result upstreamBillingProbeHTTPResult,
	previousRate float64,
	allowAnomalyOverride bool,
	expectedRateMultiplier *float64,
	automated bool,
) (*UpstreamBillingProbeSnapshot, *float64) {
	previous := decodeUpstreamBillingProbeSnapshot(account.Extra)
	hasPriorRateData := previous != nil && len(previous.Data) > 0
	reason := result.failure
	if reason == "" {
		switch {
		case result.statusCode == http.StatusNotFound || result.statusCode == http.StatusMethodNotAllowed:
			reason = "unsupported"
		case result.statusCode >= 300 && result.statusCode < 400 && !hasPriorRateData:
			// Relays without /v1/sub2api/billing commonly redirect unknown paths
			// to /login or the panel root; treat as unsupported instead of red failure.
			reason = "unsupported"
		case result.statusCode < 200 || result.statusCode >= 300:
			reason = "http_error"
		}
	}
	var data map[string]any
	if reason == "" {
		var err error
		if data, err = parseUpstreamBillingProbeResponse(result.body); err != nil {
			// HTTP 200 HTML SPA fallback or non-Sub2API JSON on an account that
			// has never served sub2api.key_billing means the rate endpoint is
			// unsupported rather than a hard sync failure.
			if !hasPriorRateData && !upstreamBillingBodyLooksLikeSub2APIBilling(result.body) {
				reason = "unsupported"
			} else {
				reason = "invalid_response"
			}
		}
	}
	if reason != "" {
		return upstreamBillingProbeFailureSnapshotWithMode(account, intervalMinutes, now, result.statusCode, reason, retryAfter(result.header, now), automated), nil
	}
	snapshot := &UpstreamBillingProbeSnapshot{
		Status:        UpstreamBillingProbeStatusOK,
		Data:          data,
		ReceivedAt:    probeTimePtr(now),
		FreshUntil:    probeTimePtr(now.Add(2 * time.Duration(intervalMinutes) * time.Minute)),
		LastAttemptAt: now,
		NextProbeAt:   now.Add(nextProbeDelay(intervalMinutes, 0)),
		HTTPStatus:    result.statusCode,
	}
	if previous := decodeUpstreamBillingProbeSnapshot(account.Extra); previous != nil {
		snapshot.Balance = previous.Balance
	}
	// 账号级值域与精度只在真要写回时才有影响：只观察上游声明、未开启同步的
	// 账号不因声明值不适配 accounts.rate_multiplier 而被记成探测失败并进入
	// 指数退避——探测本身成功了，原始声明照常存进快照供展示。
	var syncRate *float64
	if upstreamBillingRateSyncEnabled(account) {
		allowRebaseline := upstreamBillingRateSyncRebaselinePending(account, now)
		if value, rejectReason, declaredRounded, valid := validateUpstreamBillingProbeSyncRateWithRebaseline(data, previousRate, allowAnomalyOverride, allowRebaseline, expectedRateMultiplier); valid {
			syncRate = &value
			snapshot.SyncedRateMultiplier = &value
		} else {
			snapshot.RateSyncRejectedReason = rejectReason
			if declaredRounded != nil && !math.IsNaN(*declaredRounded) && !math.IsInf(*declaredRounded, 0) {
				snapshot.RateSyncRejectedValue = declaredRounded
			}
			snapshot.RateSyncRejectedAt = probeTimePtr(now)
			var declaredLog float64
			if snapshot.RateSyncRejectedValue != nil {
				declaredLog = *snapshot.RateSyncRejectedValue
			}
			var subsiteID int64
			if account.SubsiteID != nil {
				subsiteID = *account.SubsiteID
			}
			slog.Warn("upstream_billing_rate_sync_rejected",
				"source", "upstream_billing_probe",
				"account_id", account.ID,
				"subsite_id", subsiteID,
				"reason", rejectReason,
				"declared_resolved_rate_multiplier", declaredLog,
				"max_rate_multiplier", upstreamBillingRateSyncMaxMultiplier,
				"current_rate_multiplier", previousRate,
			)
		}
	}
	return snapshot, syncRate
}

func (s *UpstreamBillingProbeService) persistProbeFailure(
	ctx context.Context,
	account *Account,
	intervalMinutes int,
	now time.Time,
	statusCode int,
	reason string,
	retryAfterDuration time.Duration,
) (*UpstreamBillingProbeSnapshot, error) {
	snapshot := upstreamBillingProbeFailureSnapshot(account, intervalMinutes, now, statusCode, reason, retryAfterDuration)
	alignStaleBalanceNextProbeAt(snapshot, now)
	if err := s.updateSnapshot(ctx, account, snapshot, nil); err != nil {
		return nil, err
	}
	return snapshot, nil
}

func upstreamBillingProbeFailureSnapshot(
	account *Account,
	intervalMinutes int,
	now time.Time,
	statusCode int,
	reason string,
	retryAfterDuration time.Duration,
) *UpstreamBillingProbeSnapshot {
	return upstreamBillingProbeFailureSnapshotWithMode(account, intervalMinutes, now, statusCode, reason, retryAfterDuration, false)
}

func upstreamBillingProbeFailureSnapshotWithMode(
	account *Account,
	intervalMinutes int,
	now time.Time,
	statusCode int,
	reason string,
	retryAfterDuration time.Duration,
	automated bool,
) *UpstreamBillingProbeSnapshot {
	previous := decodeUpstreamBillingProbeSnapshot(account.Extra)
	failureCount := 1
	if previous != nil {
		failureCount = previous.FailureCount + 1
	}
	status := UpstreamBillingProbeStatusFailed
	delay := nextProbeDelay(intervalMinutes, retryAfterDuration)
	if reason == "unsupported" {
		status = UpstreamBillingProbeStatusUnsupported
		delay = unsupportedProbeDelay(retryAfterDuration)
	} else if automated {
		if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
			// Apply bounded exponential backoff (30m -> 2h -> 6h -> 24h) on
			// repeated automated 401/403 rejections so Sub2API relays do not
			// IP-ban our egress; manual probes reset to the base interval.
			authAttempt := 1
			if previous != nil && (previous.HTTPStatus == http.StatusUnauthorized || previous.HTTPStatus == http.StatusForbidden) {
				authAttempt = failureCount
			}
			if backoff := upstreamNewAPIAuthFailureBackoff(authAttempt); backoff > delay {
				delay = backoff
			}
			if retryAfterDuration > delay {
				delay = retryAfterDuration
			}
		} else if failureCount >= 4 {
			// Mildly stretch prolonged automated transport/5xx failures up to 2h
			// so dead upstreams do not waste probe slots every 30m.
			sustained := time.Hour
			if failureCount >= 6 {
				sustained = 2 * time.Hour
			}
			if sustained > delay {
				delay = sustained
			}
			if retryAfterDuration > delay {
				delay = retryAfterDuration
			}
		}
	}
	snapshot := &UpstreamBillingProbeSnapshot{
		Status:        status,
		LastAttemptAt: now,
		NextProbeAt:   now.Add(delay),
		FailureCount:  failureCount,
		HTTPStatus:    statusCode,
		LastError:     reason,
		ErrorCode:     upstreamBillingRateErrorCode(statusCode, reason),
	}
	if previous != nil {
		snapshot.Data = previous.Data
		snapshot.ReceivedAt = previous.ReceivedAt
		snapshot.FreshUntil = previous.FreshUntil
		if snapshot.FreshUntil == nil && previous.Status == UpstreamBillingProbeStatusOK && previous.ReceivedAt != nil {
			snapshot.FreshUntil = probeTimePtr(previous.ReceivedAt.Add(2 * time.Duration(intervalMinutes) * time.Minute))
		}
		snapshot.Balance = previous.Balance
		snapshot.UpstreamKind = normalizeUpstreamKind(previous.UpstreamKind)
	}
	return snapshot
}

func (s *UpstreamBillingProbeService) updateSnapshot(
	ctx context.Context,
	account *Account,
	snapshot *UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
) error {
	writer, ok := s.accountRepo.(upstreamBillingProbeSnapshotWriter)
	if !ok {
		return ErrUpstreamBillingProbeUnavailable
	}
	return writer.UpdateUpstreamBillingProbeSnapshot(ctx, account, snapshot, rateMultiplier)
}

func parseUpstreamBillingProbeResponse(body []byte) (map[string]any, error) {
	var response upstreamBillingProbeResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}
	if response.Object != "sub2api.key_billing" || response.SchemaVersion != 1 || response.BillingScope != "token" {
		return nil, fmt.Errorf("unexpected billing response schema")
	}
	if response.GroupRateMultiplier == nil || response.ResolvedRateMultiplier == nil ||
		response.PeakRateEnabled == nil || response.EffectiveRateMultiplier == nil {
		return nil, fmt.Errorf("incomplete billing response")
	}
	for _, value := range []float64{
		*response.GroupRateMultiplier,
		*response.ResolvedRateMultiplier,
		*response.EffectiveRateMultiplier,
	} {
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("invalid billing multiplier")
		}
	}
	if response.UserRateMultiplier != nil && (*response.UserRateMultiplier < 0 || math.IsNaN(*response.UserRateMultiplier) || math.IsInf(*response.UserRateMultiplier, 0)) {
		return nil, fmt.Errorf("invalid user billing multiplier")
	}
	expectedResolved := *response.GroupRateMultiplier
	if response.UserRateMultiplier != nil {
		expectedResolved = *response.UserRateMultiplier
	}
	if !equalBillingMultiplier(*response.ResolvedRateMultiplier, expectedResolved) {
		return nil, fmt.Errorf("inconsistent resolved billing multiplier")
	}
	observedAt, err := time.Parse(time.RFC3339Nano, response.ObservedAt)
	if err != nil || observedAt.IsZero() {
		return nil, fmt.Errorf("invalid observed_at")
	}
	data := map[string]any{
		"object":                    response.Object,
		"schema_version":            response.SchemaVersion,
		"billing_scope":             response.BillingScope,
		"group_rate_multiplier":     *response.GroupRateMultiplier,
		"resolved_rate_multiplier":  *response.ResolvedRateMultiplier,
		"peak_rate_enabled":         *response.PeakRateEnabled,
		"effective_rate_multiplier": *response.EffectiveRateMultiplier,
		"observed_at":               observedAt.UTC().Format(time.RFC3339Nano),
	}
	if response.UserRateMultiplier != nil {
		data["user_rate_multiplier"] = *response.UserRateMultiplier
	}
	if *response.PeakRateEnabled {
		if response.PeakStart == nil || response.PeakEnd == nil || response.Timezone == nil ||
			response.PeakRateMultiplier == nil || response.AppliedPeakMultiplier == nil ||
			*response.PeakStart == "" || *response.PeakEnd == "" || *response.Timezone == "" ||
			*response.PeakRateMultiplier < 0 || *response.AppliedPeakMultiplier < 0 ||
			math.IsNaN(*response.PeakRateMultiplier) || math.IsInf(*response.PeakRateMultiplier, 0) ||
			math.IsNaN(*response.AppliedPeakMultiplier) || math.IsInf(*response.AppliedPeakMultiplier, 0) {
			return nil, fmt.Errorf("incomplete peak billing response")
		}
		data["peak_start"] = *response.PeakStart
		data["peak_end"] = *response.PeakEnd
		data["peak_rate_multiplier"] = *response.PeakRateMultiplier
		data["applied_peak_multiplier"] = *response.AppliedPeakMultiplier
		data["timezone"] = *response.Timezone
	}
	appliedPeak, ok := upstreamBillingPeakMultiplierAt(data, observedAt)
	if !ok {
		return nil, fmt.Errorf("invalid peak billing response")
	}
	if response.PeakRateEnabled != nil && *response.PeakRateEnabled {
		if !equalBillingMultiplier(*response.AppliedPeakMultiplier, appliedPeak) {
			return nil, fmt.Errorf("inconsistent applied peak multiplier")
		}
	} else if response.AppliedPeakMultiplier != nil && !equalBillingMultiplier(*response.AppliedPeakMultiplier, 1) {
		return nil, fmt.Errorf("inconsistent applied peak multiplier")
	}
	if !equalBillingMultiplier(*response.EffectiveRateMultiplier, *response.ResolvedRateMultiplier*appliedPeak) {
		return nil, fmt.Errorf("inconsistent effective billing multiplier")
	}
	sanitizedTP, ambiguousTP := sanitizeUpstreamModelTimePricingRawWithConflicts(response.ModelTimePricing)
	if len(sanitizedTP) > 0 {
		data["model_time_pricing"] = sanitizedTP
	}
	if len(ambiguousTP) > 0 {
		data["ambiguous_time_pricing_models"] = ambiguousTP
	}
	if unscheduled := sanitizeUpstreamUnscheduledModelsRaw(response.UnscheduledModels); len(unscheduled) > 0 {
		data["unscheduled_time_pricing_models"] = unscheduled
	}
	return data, nil
}

func upstreamBillingRateAt(data map[string]any, now time.Time) (float64, bool) {
	if scope, _ := data["billing_scope"].(string); scope != "token" {
		return 0, false
	}
	base, ok := resolveAccountExtraNumber(data, "resolved_rate_multiplier")
	if !ok || base < 0 || math.IsNaN(base) || math.IsInf(base, 0) {
		return 0, false
	}
	appliedPeak, ok := upstreamBillingPeakMultiplierAt(data, now)
	if !ok {
		return 0, false
	}
	base *= appliedPeak
	if math.IsNaN(base) || math.IsInf(base, 0) {
		return 0, false
	}
	return base, true
}

// upstreamBillingProbeSyncRate converts the declared multiplier into the value
// the automatic write-back may store in accounts.rate_multiplier, at the
// precision that column supports (DECIMAL(10,4)).
//
// It reads resolved_rate_multiplier, not effective_rate_multiplier: the
// effective value folds in the peak coefficient that happened to apply at the
// instant of the probe, so writing it would freeze one probe cycle's peak (or
// off-peak) factor into a static column, while display and scheduling
// recompute the peak factor for the current time through upstreamBillingRateAt.
//
// The accepted range is deliberately narrower than the column:
//   - 0 is rejected. accountCost multiplies the request cost by this value, so
//     an upstream-declared 0 would stop quota_used from ever growing and every
//     admin-configured account quota and cost alert would silently stop
//     working. Admins may still set 0 by hand; only the automatic path refuses.
//   - anything above upstreamBillingRateSyncMaxMultiplier is rejected.
//
// A rejected declaration leaves the current multiplier untouched; the probe
// still records an OK snapshot carrying the raw declaration for display.
func upstreamBillingProbeSyncRate(data map[string]any) (float64, bool) {
	value, ok := resolveAccountExtraNumber(data, "resolved_rate_multiplier")
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	rounded := math.Round(value*upstreamBillingProbeAccountRateScale) / upstreamBillingProbeAccountRateScale
	if math.IsNaN(rounded) || math.IsInf(rounded, 0) || rounded <= 0 || rounded > upstreamBillingRateSyncMaxMultiplier {
		return 0, false
	}
	return rounded, true
}

func validateUpstreamBillingProbeSyncRate(
	data map[string]any,
	previousRate float64,
	allowAnomalyOverride bool,
	expectedRateMultiplier *float64,
) (float64, string, *float64, bool) {
	return validateUpstreamBillingProbeSyncRateWithRebaseline(data, previousRate, allowAnomalyOverride, false, expectedRateMultiplier)
}

func validateUpstreamBillingProbeSyncRateWithRebaseline(
	data map[string]any,
	previousRate float64,
	allowAnomalyOverride bool,
	allowRebaseline bool,
	expectedRateMultiplier *float64,
) (float64, string, *float64, bool) {
	value, ok := resolveAccountExtraNumber(data, "resolved_rate_multiplier")
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, "invalid_value", nil, false
	}
	rounded := math.Round(value*upstreamBillingProbeAccountRateScale) / upstreamBillingProbeAccountRateScale
	if math.IsNaN(rounded) || math.IsInf(rounded, 0) {
		declared := value
		return 0, "out_of_range", &declared, false
	}
	declared := rounded
	if rounded <= 0 || rounded > upstreamBillingRateSyncMaxMultiplier {
		return 0, "out_of_range", &declared, false
	}
	if allowAnomalyOverride {
		if expectedRateMultiplier == nil ||
			math.IsNaN(*expectedRateMultiplier) ||
			math.IsInf(*expectedRateMultiplier, 0) ||
			*expectedRateMultiplier <= 0 ||
			math.Abs(rounded-*expectedRateMultiplier) > upstreamBillingRateSyncConfirmTolerance {
			return 0, upstreamBillingRateSyncRejectConfirmedChanged, &declared, false
		}
		return rounded, "", &declared, true
	}
	if allowRebaseline {
		return rounded, "", &declared, true
	}
	baseline := previousRate
	if baseline <= 0 {
		baseline = 1.0
	}
	if rounded > baseline*upstreamBillingRateSyncMaxDeltaRatio+1e-9 {
		return 0, "spike_too_high", &declared, false
	}
	if rounded < baseline*upstreamBillingRateSyncMinDeltaRatio-1e-9 {
		return 0, "drop_too_steep", &declared, false
	}
	return rounded, "", &declared, true
}

func upstreamBillingPeakMultiplierAt(data map[string]any, now time.Time) (float64, bool) {
	peakEnabled, ok := data["peak_rate_enabled"].(bool)
	if !ok {
		return 0, false
	}
	if !peakEnabled {
		return 1, true
	}

	start, startOK := data["peak_start"].(string)
	end, endOK := data["peak_end"].(string)
	timezoneName, timezoneOK := data["timezone"].(string)
	peakMultiplier, multiplierOK := resolveAccountExtraNumber(data, "peak_rate_multiplier")
	startMinute, validStart := parseMinutes(start)
	endMinute, validEnd := parseMinutes(end)
	if !startOK || !endOK || !timezoneOK || !multiplierOK || !validStart || !validEnd ||
		startMinute >= endMinute || peakMultiplier < 0 || math.IsNaN(peakMultiplier) || math.IsInf(peakMultiplier, 0) {
		return 0, false
	}
	location, err := time.LoadLocation(timezoneName)
	if err != nil {
		return 0, false
	}

	local := now.In(location)
	minute := local.Hour()*60 + local.Minute()
	if minute >= startMinute && minute < endMinute {
		return peakMultiplier, true
	}
	return 1, true
}

func equalBillingMultiplier(left, right float64) bool {
	if math.IsNaN(left) || math.IsNaN(right) || math.IsInf(left, 0) || math.IsInf(right, 0) {
		return false
	}
	scale := math.Max(1, math.Max(math.Abs(left), math.Abs(right)))
	return math.Abs(left-right) <= 1e-9*scale
}

func decodeUpstreamBillingProbeSnapshot(extra map[string]any) *UpstreamBillingProbeSnapshot {
	if extra == nil {
		return nil
	}
	value, ok := extra[UpstreamBillingProbeExtraKey]
	if !ok {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var snapshot UpstreamBillingProbeSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot.Status == "" {
		return nil
	}
	if snapshot.Status != UpstreamBillingProbeStatusOK &&
		snapshot.Status != UpstreamBillingProbeStatusUnsupported &&
		snapshot.Status != UpstreamBillingProbeStatusFailed &&
		snapshot.Status != UpstreamBillingProbeStatusPending {
		return nil
	}
	if snapshot.Balance != nil && snapshot.Balance.Status != UpstreamBillingProbeStatusOK &&
		snapshot.Balance.Status != UpstreamBillingProbeStatusUnsupported &&
		snapshot.Balance.Status != UpstreamBillingProbeStatusFailed &&
		snapshot.Balance.Status != UpstreamBillingProbeStatusPending {
		snapshot.Balance = nil
	}
	return &snapshot
}

// IsUpstreamBillingProbeIdentity reports whether an account identity may opt
// in to the upstream billing probe. `/v1/sub2api/billing` is a key-scoped
// sub2api convention shared by the supported API-key platforms (including the
// CN providers, whose official-domain accounts are short-circuited to
// "unsupported" by upstreamBillingProbeTargetIsOfficialAPI).
// Non-sub2api upstreams return 404 and the snapshot records "unsupported".
// Only AccountTypeAPIKey is in scope. OAuth/Bedrock hold no static API key to
// present at all; AccountTypeUpstream (antigravity relay accounts) does carry
// a base_url plus a static api_key, but it is deliberately left out of the
// current supported set. New antigravity relay accounts are created with
// type=apikey by the admin form, so only pre-existing type=upstream rows
// cannot turn the probe on.
func IsUpstreamBillingProbeIdentity(platform, accountType string) bool {
	if accountType != AccountTypeAPIKey {
		return false
	}
	switch platform {
	case PlatformOpenAI, PlatformAnthropic, PlatformGemini, PlatformAntigravity, PlatformGrok,
		PlatformKimi, PlatformZhipu, PlatformDeepseek, PlatformMiniMax:
		return true
	default:
		return false
	}
}

func isUpstreamBillingProbeAccount(account *Account) bool {
	return account != nil && IsUpstreamBillingProbeIdentity(account.Platform, account.Type)
}

// upstreamBillingProbeOfficialAPIDomains lists the root domains of official
// provider APIs. The create form fills empty base_url values with official
// defaults (and offers official regional presets like us-east-1.api.x.ai),
// so probing them would send the account key to an official API path that
// cannot exist. Matching is by registrable root domain — exact host or any
// subdomain, after stripping the port and a trailing DNS dot — because no
// third-party sub2api relay can live under these domains, while custom
// relays (the only targets that can answer /v1/sub2api/billing) always do
// probe. OpenAI-platform accounts never reach this check: they keep the
// upstream-official behavior of probing api.openai.com.
// ollama.com is a first-class configuration here (Ollama Cloud accounts are
// platform openai/anthropic with base_url https://ollama.com/v1), and it is
// an official provider API just like the rest, so it belongs on this list.
// CN provider domains (moonshot.cn / kimi.com / bigmodel.cn / deepseek.com)
// serve the same role: official APIs that can never host /v1/sub2api/billing,
// so their accounts short-circuit to "unsupported" without a request.
var upstreamBillingProbeOfficialAPIDomains = []string{
	"anthropic.com",
	"googleapis.com",
	"x.ai",
	"grok.com",
	"openai.com",
	"ollama.com",
	"moonshot.cn",
	"kimi.com",
	"bigmodel.cn",
	"deepseek.com",
}

func upstreamBillingProbeTargetIsOfficialAPI(baseURL string) bool {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return true
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" {
		return true
	}
	for _, domain := range upstreamBillingProbeOfficialAPIDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func upstreamBillingProbeEnabled(account *Account) bool {
	if account == nil || account.Extra == nil {
		return false
	}
	enabled, ok := account.Extra[UpstreamBillingProbeEnabledExtraKey].(bool)
	return ok && enabled
}

// upstreamBillingProbeAutoEligible reports whether the scheduled runner may
// probe an account nobody configured. The enabled flag has three states: true
// (on), false (an admin turned it off) and absent (never decided). Only the
// absent state is auto-eligible, so an explicit "off" is never overridden and
// existing rows need no backfill.
//
// Auto-eligible probes only identify the upstream and read its balance. They
// never write a rate back: rate sync still requires both switches to be true.
func upstreamBillingProbeAutoEligible(account *Account) bool {
	if !isUpstreamBillingProbeAccount(account) {
		return false
	}
	if account.Extra != nil {
		if _, decided := account.Extra[UpstreamBillingProbeEnabledExtraKey]; decided {
			return false
		}
	}
	return true
}

// upstreamBillingProbeScheduled is what the runner checks: explicitly enabled,
// or never decided.
func upstreamBillingProbeScheduled(account *Account) bool {
	return upstreamBillingProbeEnabled(account) || upstreamBillingProbeAutoEligible(account)
}

// upstreamBillingRateSyncEnabled is the probe-side pre-filter deciding whether
// a rate is even proposed for write-back. It is a necessary condition, not the
// authority: the repository CAS re-checks both switches against the row it
// updates, so a switch flipped between load and write can never sneak a rate in.
func upstreamBillingRateSyncEnabled(account *Account) bool {
	if account == nil || account.Extra == nil {
		return false
	}
	enabled, ok := account.Extra[UpstreamBillingRateSyncEnabledExtraKey].(bool)
	return ok && enabled && upstreamBillingProbeEnabled(account)
}

func (s *UpstreamBillingProbeService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

// upstreamBillingProbeEffectiveNextProbeAt returns the earliest scheduled
// wake-up deadline between snapshot.NextProbeAt and snapshot.Balance.NextProbeAt,
// mirroring the LEAST(...) ordering in ListDueUpstreamBillingProbeAccounts.
func upstreamBillingProbeEffectiveNextProbeAt(snapshot *UpstreamBillingProbeSnapshot) (time.Time, bool) {
	if snapshot == nil || snapshot.NextProbeAt.IsZero() {
		return time.Time{}, false
	}
	earliest := snapshot.NextProbeAt
	if snapshot.Balance != nil && snapshot.Balance.NextProbeAt != nil && !snapshot.Balance.NextProbeAt.IsZero() {
		if snapshot.Balance.NextProbeAt.Before(earliest) {
			earliest = *snapshot.Balance.NextProbeAt
		}
	}
	return earliest, true
}

// upstreamBillingProbeNotDueYet reports whether both snapshot.NextProbeAt and
// (when set) snapshot.Balance.NextProbeAt are still in the future. Legacy
// builds parked New API 401/403 rejections at year 9999; treat that sentinel
// as immediately due so upgraded instances recover.
func upstreamBillingProbeNotDueYet(snapshot *UpstreamBillingProbeSnapshot, now time.Time) bool {
	if snapshot == nil || snapshot.NextProbeAt.IsZero() {
		return false
	}
	if snapshot.NextProbeAt.Year() >= 9999 {
		return false
	}
	if snapshot.Balance != nil && snapshot.Balance.NextProbeAt != nil && !snapshot.Balance.NextProbeAt.IsZero() {
		if snapshot.Balance.NextProbeAt.Year() >= 9999 || !now.Before(*snapshot.Balance.NextProbeAt) {
			return false
		}
	}
	return now.Before(snapshot.NextProbeAt)
}

func nextProbeDelay(intervalMinutes int, retryAfterDuration time.Duration) time.Duration {
	interval := time.Duration(intervalMinutes) * time.Minute
	if interval < upstreamBillingProbeMinIntervalMinutes*time.Minute {
		interval = upstreamBillingProbeMinIntervalMinutes * time.Minute
	}
	if interval > upstreamBillingProbeMaxDelay {
		interval = upstreamBillingProbeMaxDelay
	}
	jitterRange := interval / 5
	if jitterRange > 5*time.Minute {
		jitterRange = 5 * time.Minute
	}
	if jitterRange > 0 {
		interval += time.Duration(rand.Int64N(int64(jitterRange)*2+1)) - jitterRange
	}
	if retryAfterDuration > interval {
		// Retry-After is an explicit upstream instruction; do not shorten it
		// with the local maximum delay.
		return retryAfterDuration
	}
	if interval > upstreamBillingProbeMaxDelay {
		return upstreamBillingProbeMaxDelay
	}
	return interval
}

// unsupportedProbeDelay keeps an unsupported (or identified-but-balanceless)
// account on a ten-minute retry cadence. The operator asked for "recognise it,
// fill it in automatically, refresh every ten minutes"; the previous
// interval×8 stretch put the next attempt hours away and the account list showed
// "old data · 2 hours ago". A longer Retry-After from the upstream is still
// honoured, because that is an explicit instruction to back off.
func unsupportedProbeDelay(retryAfterDuration time.Duration) time.Duration {
	if retryAfterDuration > upstreamBillingProbeUnsupportedRetryInterval {
		return retryAfterDuration
	}
	return upstreamBillingProbeUnsupportedRetryInterval
}

const upstreamBillingProbeMaxRetryAfter = 15 * time.Minute

func retryAfter(header http.Header, now time.Time) time.Duration {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds > 0 {
		maxSeconds := int64(upstreamBillingProbeMaxRetryAfter / time.Second)
		if seconds >= maxSeconds {
			return upstreamBillingProbeMaxRetryAfter
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		if delay := at.Sub(now); delay > 0 {
			if delay > upstreamBillingProbeMaxRetryAfter {
				return upstreamBillingProbeMaxRetryAfter
			}
			return delay
		}
	}
	return 0
}

func probeTimePtr(value time.Time) *time.Time {
	return &value
}

func safeProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrUpstreamBillingProbeAccountInvalid) {
		return ErrUpstreamBillingProbeAccountInvalid.Error()
	}
	if errors.Is(err, ErrUpstreamBillingProbeUnavailable) {
		return ErrUpstreamBillingProbeUnavailable.Error()
	}
	return "probe_failed"
}
