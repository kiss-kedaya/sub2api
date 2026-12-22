package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math"
	"net/mail"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
)

const (
	// UpstreamBalanceAlertExtraKey stores the opt-in per-account custom low-balance
	// alert config in accounts.extra (default OFF so existing accounts are unchanged).
	UpstreamBalanceAlertExtraKey = "upstream_balance_alert"

	// UpstreamBalanceAlertStateExtraKey stores the server-owned runtime alerting state
	// in accounts.extra and is never writable directly by clients.
	UpstreamBalanceAlertStateExtraKey = "upstream_balance_alert_state"

	// UpstreamBalancePauseExtraKey is the server-owned runtime marker recorded when
	// consecutive confirmed low-balance probes automatically pause scheduling (#1040).
	UpstreamBalancePauseExtraKey = accounttimer.BalancePauseExtraKey

	// UpstreamBalancePauseReasonLowBalance identifies a low-balance auto-pause marker.
	UpstreamBalancePauseReasonLowBalance = "low_balance"

	upstreamBalanceAlertDefaultCooldownMinutes            = DefaultBalanceLowCooldownMinutes
	upstreamBalanceAlertMinCooldownMinutes                = MinBalanceLowCooldownMinutes
	upstreamBalanceAlertMaxCooldownMinutes                = MaxBalanceLowCooldownMinutes
	upstreamBalanceAlertDefaultAutoPauseConfirmCount      = 2
	upstreamBalanceAlertMinAutoPauseConfirmCount          = 1
	upstreamBalanceAlertMaxAutoPauseConfirmCount          = 10
	upstreamBalanceAlertMaxThreshold                      = 10000000.0
	upstreamBalanceAlertPrecision                         = 10000.0
	upstreamBalanceAlertMaxCustomEmails                   = 5
	upstreamBalanceAlertMaxEmailLen                       = 254
	upstreamBalanceAlertMaxLastErrorRunes                 = 200
	upstreamBalanceAlertCooldownKeyPrefix                 = "upstream_bal_alert:cd:"
	upstreamBalanceAlertLeaseKeyPrefix                    = "upstream_bal_alert:lease:"
	upstreamBalanceAlertRecoveryKeyPrefix                 = "upstream_bal_alert:rec:"
	upstreamBalanceAlertUpstreamCooldownKeyPrefix         = "upstream_bal_alert:up_cd:"
	upstreamBalanceAlertUpstreamLeaseKeyPrefix            = "upstream_bal_alert:up_lease:"
	upstreamBalanceAlertUpstreamRecoveryKeyPrefix         = "upstream_bal_alert:up_rec:"
	upstreamBalanceAlertSubsiteRecipientCooldownKeyPrefix = "upstream_bal_alert:subsite_rcpt:"
	upstreamBalanceAlertSubsiteRecipientLeaseKeyPrefix    = "upstream_bal_alert:subsite_rcpt_lease:"
	upstreamBalanceAlertDeliveryLeaseTTL                  = 30 * time.Second
	upstreamBalanceAlertRecoveryDedupeTTL                 = 5 * time.Minute
	upstreamBalanceAlertCooldownTimeout                   = 2 * time.Second
	upstreamBalanceAlertDeliveryTimeout                   = 15 * time.Second
	upstreamBalanceAlertPushGroup                         = "upstream-balance"
	upstreamBalanceAlertMaxPeerLookup                     = 200
	upstreamBalanceAlertMaxPeerSampleNames                = 4
)

var (
	errUpstreamBalanceAlertInvalid = infraerrors.BadRequest(
		"UPSTREAM_BALANCE_ALERT_INVALID",
		"upstream_balance_alert must be an object {enabled: bool, threshold?: 0-10000000, cooldown_minutes?: 30-1440, notify_email?: bool, notify_bark?: bool, custom_emails?: string[]}",
	)
	errUpstreamBalanceAlertThresholdRequired = infraerrors.BadRequest(
		"UPSTREAM_BALANCE_ALERT_THRESHOLD_REQUIRED",
		"threshold is required when upstream_balance_alert is enabled",
	)
	errUpstreamBalanceAutoPauseThresholdRequired = infraerrors.BadRequest(
		"UPSTREAM_BALANCE_AUTO_PAUSE_THRESHOLD_REQUIRED",
		"auto_pause_threshold is required when auto_pause_enabled is true",
	)
	errUpstreamBalanceAlertChannelRequired = infraerrors.BadRequest(
		"UPSTREAM_BALANCE_ALERT_CHANNEL_REQUIRED",
		"at least one notification channel (notify_email or notify_bark) must be enabled",
	)
	errUpstreamBalanceAlertTooManyEmails = infraerrors.BadRequest(
		"UPSTREAM_BALANCE_ALERT_TOO_MANY_EMAILS",
		"custom_emails supports at most 5 email addresses",
	)
	errUpstreamBalanceAlertInvalidEmail = infraerrors.BadRequest(
		"UPSTREAM_BALANCE_ALERT_INVALID_EMAIL",
		"custom_emails contains an invalid email address",
	)
	ErrUpstreamBalanceAlertCustomEmailsRequireCustomSMTP = infraerrors.BadRequest(
		"UPSTREAM_BALANCE_ALERT_CUSTOM_EMAILS_REQUIRE_CUSTOM_SMTP",
		"custom_emails requires custom subsite SMTP to be configured and enabled",
	)
)

// UpstreamBalanceAlertConfig is the operator/subsite-owner per-account low-balance
// alert and optional auto-pause configuration persisted in accounts.extra.upstream_balance_alert.
type UpstreamBalanceAlertConfig struct {
	Enabled               bool     `json:"enabled"`
	Threshold             *float64 `json:"threshold,omitempty"`
	CooldownMinutes       int      `json:"cooldown_minutes"`
	NotifyEmail           bool     `json:"notify_email"`
	NotifyBark            bool     `json:"notify_bark"`
	CustomEmails          []string `json:"custom_emails,omitempty"`
	DeduplicateByUpstream *bool    `json:"deduplicate_by_upstream,omitempty"`
	AutoPauseEnabled      bool     `json:"auto_pause_enabled"`
	AutoPauseThreshold    *float64 `json:"auto_pause_threshold,omitempty"`
	AutoPauseConfirmCount int      `json:"auto_pause_confirm_count"`
	AutoResumeEnabled     bool     `json:"auto_resume_enabled"`
}

// ShouldDeduplicateByUpstream reports whether low-balance and recovery notifications
// should be deduplicated once per upstream wallet/site (default true, #1365).
func (c UpstreamBalanceAlertConfig) ShouldDeduplicateByUpstream() bool {
	return c.DeduplicateByUpstream == nil || *c.DeduplicateByUpstream
}

type upstreamBalanceAlertPeerReader interface {
	ListUpstreamAlertPeers(ctx context.Context, subsiteID *int64, upstreamHost string, limit int) ([]Account, error)
}

type upstreamBalanceAlertPeerSummary struct {
	UpstreamHost  string
	AffectedCount int
	SampleNames   []string
}

// UpstreamBalanceAlertState is the server-owned runtime alert state persisted in
// accounts.extra.upstream_balance_alert_state.
type UpstreamBalanceAlertState struct {
	Alerting            bool     `json:"alerting"`
	RecoveryPending     bool     `json:"recovery_pending,omitempty"`
	LastNotifiedAt      string   `json:"last_notified_at,omitempty"`
	LastBalance         *float64 `json:"last_balance,omitempty"`
	Unit                string   `json:"unit,omitempty"`
	ObservedAt          string   `json:"observed_at,omitempty"`
	LastRecoveredAt     string   `json:"last_recovered_at,omitempty"`
	LastError           string   `json:"last_error,omitempty"`
	ConsecutiveLowCount int      `json:"consecutive_low_count,omitempty"`
	LastLowObservedAt   string   `json:"last_low_observed_at,omitempty"`
	AutoPausedAt        string   `json:"auto_paused_at,omitempty"`
}

// UpstreamBalancePause is the server-owned runtime scheduling pause marker persisted
// in accounts.extra.upstream_balance_pause when consecutive low-balance probes
// automatically stop scheduling an active account (#1040).
type UpstreamBalancePause struct {
	At                  string  `json:"at,omitempty"`
	Reason              string  `json:"reason"`
	Balance             float64 `json:"balance"`
	Unit                string  `json:"unit,omitempty"`
	Threshold           float64 `json:"threshold"`
	ConsecutiveLowCount int     `json:"consecutive_low_count,omitempty"`
	ObservedAt          string  `json:"observed_at,omitempty"`
}

func (p *UpstreamBalancePause) toExtraMap() map[string]any {
	if p == nil {
		return nil
	}
	out := map[string]any{
		"reason":    p.Reason,
		"balance":   roundUpstreamBalanceAlertValue(p.Balance),
		"threshold": roundUpstreamBalanceAlertValue(p.Threshold),
	}
	if strings.TrimSpace(p.At) != "" {
		out["at"] = strings.TrimSpace(p.At)
	}
	if strings.TrimSpace(p.Unit) != "" {
		out["unit"] = strings.TrimSpace(p.Unit)
	}
	if p.ConsecutiveLowCount > 0 {
		out["consecutive_low_count"] = p.ConsecutiveLowCount
	}
	if strings.TrimSpace(p.ObservedAt) != "" {
		out["observed_at"] = strings.TrimSpace(p.ObservedAt)
	}
	return out
}

// UpstreamBalancePauseFromExtra decodes the server-owned low-balance pause marker if present.
func UpstreamBalancePauseFromExtra(extra map[string]any) *UpstreamBalancePause {
	if extra == nil {
		return nil
	}
	raw, ok := extra[UpstreamBalancePauseExtraKey].(map[string]any)
	if !ok {
		return nil
	}
	pause := &UpstreamBalancePause{}
	pause.At, _ = raw["at"].(string)
	pause.Reason, _ = raw["reason"].(string)
	pause.Unit, _ = raw["unit"].(string)
	pause.ObservedAt, _ = raw["observed_at"].(string)
	if v, ok := balanceAlertFloat(raw["balance"]); ok {
		pause.Balance = roundUpstreamBalanceAlertValue(v)
	}
	if v, ok := balanceAlertFloat(raw["threshold"]); ok {
		pause.Threshold = roundUpstreamBalanceAlertValue(v)
	}
	if v, ok := balanceAlertInt(raw["consecutive_low_count"]); ok && v > 0 {
		pause.ConsecutiveLowCount = v
	}
	return pause
}

type upstreamBalancePauseRepository interface {
	ApplyUpstreamBalancePause(ctx context.Context, account *Account, pause map[string]any, expectedUpdatedAt time.Time) (bool, error)
	ClearUpstreamBalancePause(ctx context.Context, accountID int64, autoResume bool, expectedUpdatedAt time.Time) (bool, error)
}

func clampUpstreamBalanceAutoPauseConfirmCount(count int) int {
	if count <= 0 {
		return upstreamBalanceAlertDefaultAutoPauseConfirmCount
	}
	if count < upstreamBalanceAlertMinAutoPauseConfirmCount {
		return upstreamBalanceAlertMinAutoPauseConfirmCount
	}
	if count > upstreamBalanceAlertMaxAutoPauseConfirmCount {
		return upstreamBalanceAlertMaxAutoPauseConfirmCount
	}
	return count
}

// balanceNotifyCooldownChecker optionally inspects whether a cooldown key is already
// active without acquiring or extending it (implemented by redisBalanceNotifyCooldownCache).
type balanceNotifyCooldownChecker interface {
	HasCooldown(ctx context.Context, key string) (bool, error)
}

// balanceNotifyCooldownReleaser optionally deletes a short-lived reservation key when
// delivery fails or is skipped before send (implemented by redisBalanceNotifyCooldownCache).
type balanceNotifyCooldownReleaser interface {
	ReleaseCooldown(ctx context.Context, key string) error
}

// subsiteFreshSMTPConfigReader optionally bypasses local cache for authoritative SMTP checks.
type subsiteFreshSMTPConfigReader interface {
	GetFreshSMTPConfig(ctx context.Context, subsiteID int64) (mode string, cfg *email.SMTPConfig, adminDisabled bool, err error)
}

// upstreamBalanceAlertStateWriter atomically updates only upstream_balance_alert_state
// under credential + enabled CAS fencing without clobbering concurrent probe snapshots.
type upstreamBalanceAlertStateWriter interface {
	UpdateUpstreamBalanceAlertState(ctx context.Context, account *Account, state *UpstreamBalanceAlertState) error
}

// upstreamBalanceAlertEmailSender narrows EmailService for outbound alert delivery.
type upstreamBalanceAlertEmailSender interface {
	SendEmail(ctx context.Context, to, subject, body string) error
}

// upstreamBalanceAlertSecurityReaderProvider optionally exposes SubsiteSecurityReader
// from a custom email sender implementation (e.g. unit-test spies).
type upstreamBalanceAlertSecurityReaderProvider interface {
	SubsiteSecurityReader() SubsiteSecurityReader
}

// upstreamBalanceAlertRateGuardProvider optionally exposes an *email.RateGuard + EmailCache
// from a custom email sender implementation (e.g. unit-test spies).
type upstreamBalanceAlertRateGuardProvider interface {
	AlertEmailRateGuard() (*email.RateGuard, email.EmailCache)
}

// PreserveUpstreamBalanceAlertCooldownOnlyState returns a sanitized alert state map
// retaining only last_notified_at (with alerting=false) so rotating api_key or origin
// clears stale balance/alerting snapshots without wiping or bypassing cooldown.
// Returns nil when extra has no valid last_notified_at timestamp.
func PreserveUpstreamBalanceAlertCooldownOnlyState(extra map[string]any) map[string]any {
	state := UpstreamBalanceAlertStateFromExtra(extra)
	if state == nil || strings.TrimSpace(state.LastNotifiedAt) == "" {
		return nil
	}
	if _, err := parseUpstreamBalanceAlertTime(state.LastNotifiedAt); err != nil {
		return nil
	}
	return (&UpstreamBalanceAlertState{
		Alerting:       false,
		LastNotifiedAt: strings.TrimSpace(state.LastNotifiedAt),
	}).toExtraMap()
}

func resetUpstreamBalanceAlertStatePreservingCooldown(extra map[string]any) {
	if extra == nil {
		return
	}
	if preserved := PreserveUpstreamBalanceAlertCooldownOnlyState(extra); preserved != nil {
		extra[UpstreamBalanceAlertStateExtraKey] = preserved
		return
	}
	delete(extra, UpstreamBalanceAlertStateExtraKey)
}

// readAuthoritativeSubsiteSMTPConfig reads the freshest available SMTP configuration
// for subsiteID (bypassing local cache when supported by the reader). Fails closed
// when reader is nil or returns an error.
func readAuthoritativeSubsiteSMTPConfig(ctx context.Context, reader SubsiteSecurityReader, subsiteID int64) (string, *email.SMTPConfig, bool, error) {
	if reader == nil || subsiteID <= 0 {
		return "", nil, false, ErrServiceUnavailable
	}
	if freshReader, ok := reader.(subsiteFreshSMTPConfigReader); ok {
		return freshReader.GetFreshSMTPConfig(ctx, subsiteID)
	}
	return reader.GetSMTPConfig(ctx, subsiteID)
}

// subsiteHasActiveCustomSMTP reports whether subsiteID has custom SMTP explicitly
// enabled, configured, and not admin-disabled. Uses authoritative fresh reads when
// supported and fails closed on any missing reader or error.
func subsiteHasActiveCustomSMTP(ctx context.Context, reader SubsiteSecurityReader, subsiteID int64) bool {
	mode, subCfg, adminDisabled, err := readAuthoritativeSubsiteSMTPConfig(ctx, reader, subsiteID)
	if err != nil || adminDisabled {
		return false
	}
	return mode == SubsiteSMTPModeCustom && subCfg != nil && subCfg.IsConfigured()
}

func roundUpstreamBalanceAlertValue(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	rounded := math.Round(v*upstreamBalanceAlertPrecision) / upstreamBalanceAlertPrecision
	if rounded == 0 {
		return 0
	}
	return rounded
}

func clampUpstreamBalanceAlertCooldown(minutes int) int {
	if minutes == 0 {
		return upstreamBalanceAlertDefaultCooldownMinutes
	}
	if minutes < upstreamBalanceAlertMinCooldownMinutes {
		return upstreamBalanceAlertMinCooldownMinutes
	}
	if minutes > upstreamBalanceAlertMaxCooldownMinutes {
		return upstreamBalanceAlertMaxCooldownMinutes
	}
	return minutes
}

func sanitizeUpstreamBalanceAlertError(raw string) string {
	cleaned := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(raw))
	if cleaned == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		if r < 0x20 || r == 0x7f {
			continue
		}
		_, _ = b.WriteRune(r)
	}
	cleaned = strings.TrimSpace(b.String())
	if utf8.RuneCountInString(cleaned) <= upstreamBalanceAlertMaxLastErrorRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	return string(runes[:upstreamBalanceAlertMaxLastErrorRunes])
}

func (s *UpstreamBalanceAlertState) toExtraMap() map[string]any {
	if s == nil {
		return nil
	}
	out := map[string]any{
		"alerting": s.Alerting,
	}
	if s.RecoveryPending {
		out["recovery_pending"] = true
	}
	if strings.TrimSpace(s.LastNotifiedAt) != "" {
		out["last_notified_at"] = strings.TrimSpace(s.LastNotifiedAt)
	}
	if s.LastBalance != nil && !math.IsNaN(*s.LastBalance) && !math.IsInf(*s.LastBalance, 0) {
		out["last_balance"] = roundUpstreamBalanceAlertValue(*s.LastBalance)
	}
	if strings.TrimSpace(s.Unit) != "" {
		out["unit"] = strings.TrimSpace(s.Unit)
	}
	if strings.TrimSpace(s.ObservedAt) != "" {
		out["observed_at"] = strings.TrimSpace(s.ObservedAt)
	}
	if strings.TrimSpace(s.LastRecoveredAt) != "" {
		out["last_recovered_at"] = strings.TrimSpace(s.LastRecoveredAt)
	}
	if errMsg := sanitizeUpstreamBalanceAlertError(s.LastError); errMsg != "" {
		out["last_error"] = errMsg
	}
	if s.ConsecutiveLowCount > 0 {
		out["consecutive_low_count"] = s.ConsecutiveLowCount
	}
	if strings.TrimSpace(s.LastLowObservedAt) != "" {
		out["last_low_observed_at"] = strings.TrimSpace(s.LastLowObservedAt)
	}
	if strings.TrimSpace(s.AutoPausedAt) != "" {
		out["auto_paused_at"] = strings.TrimSpace(s.AutoPausedAt)
	}
	return out
}

func parseUpstreamBalanceAlertEmail(raw string) (string, error) {
	if strings.ContainsAny(raw, "\r\n") {
		return "", errUpstreamBalanceAlertInvalidEmail
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return "", errUpstreamBalanceAlertInvalidEmail
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > upstreamBalanceAlertMaxEmailLen || strings.ContainsAny(trimmed, " \t\\") {
		return "", errUpstreamBalanceAlertInvalidEmail
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || parsed == nil || parsed.Address != trimmed {
		return "", errUpstreamBalanceAlertInvalidEmail
	}
	at := strings.LastIndex(parsed.Address, "@")
	if at <= 0 || at >= len(parsed.Address)-1 {
		return "", errUpstreamBalanceAlertInvalidEmail
	}
	domain := parsed.Address[at+1:]
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", errUpstreamBalanceAlertInvalidEmail
	}
	return strings.ToLower(parsed.Address), nil
}

func balanceAlertFloat(value any) (float64, bool) {
	if v, ok := rateGuardFloat(value); ok {
		return v, true
	}
	if num, ok := value.(json.Number); ok {
		parsed, err := num.Float64()
		if err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func balanceAlertInt(value any) (int, bool) {
	if v, ok := rateGuardInt64(value); ok {
		if v < math.MinInt32 || v > math.MaxInt32 {
			return 0, false
		}
		return int(v), true
	}
	if num, ok := value.(json.Number); ok {
		if i, err := num.Int64(); err == nil {
			if i < math.MinInt32 || i > math.MaxInt32 {
				return 0, false
			}
			return int(i), true
		}
		if f, err := num.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f == math.Trunc(f) && f >= math.MinInt32 && f <= math.MaxInt32 {
			return int(f), true
		}
	}
	return 0, false
}

// ValidateUpstreamBalanceAlertExtra validates and normalizes accounts.extra.upstream_balance_alert
// in place. A nil value normalizes to an explicit disabled object so UpdateAccount,
// UpdateAccountExtra, BulkUpdateAccounts, and subsite self-operated edits all persist
// disablement and clear alerting state instead of being silently ignored; an absent key is a no-op.
func ValidateUpstreamBalanceAlertExtra(extra map[string]any) error {
	if extra == nil {
		return nil
	}
	raw, exists := extra[UpstreamBalanceAlertExtraKey]
	if !exists {
		return nil
	}
	if raw == nil {
		extra[UpstreamBalanceAlertExtraKey] = map[string]any{
			"enabled":                  false,
			"cooldown_minutes":         upstreamBalanceAlertDefaultCooldownMinutes,
			"notify_email":             true,
			"notify_bark":              true,
			"auto_pause_enabled":       false,
			"auto_pause_confirm_count": upstreamBalanceAlertDefaultAutoPauseConfirmCount,
			"auto_resume_enabled":      false,
		}
		return nil
	}
	config, ok := raw.(map[string]any)
	if !ok {
		return errUpstreamBalanceAlertInvalid
	}

	enabled := false
	if value, present := config["enabled"]; present && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return errUpstreamBalanceAlertInvalid
		}
		enabled = flag
	}

	var threshold *float64
	if value, present := config["threshold"]; present && value != nil {
		parsed, valid := balanceAlertFloat(value)
		if !valid || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > upstreamBalanceAlertMaxThreshold {
			return errUpstreamBalanceAlertInvalid
		}
		rounded := roundUpstreamBalanceAlertValue(parsed)
		threshold = &rounded
	}

	cooldownMinutes := upstreamBalanceAlertDefaultCooldownMinutes
	if value, present := config["cooldown_minutes"]; present && value != nil {
		parsed, valid := balanceAlertInt(value)
		if !valid || parsed < 0 || (parsed != 0 && (parsed < upstreamBalanceAlertMinCooldownMinutes || parsed > upstreamBalanceAlertMaxCooldownMinutes)) {
			return errUpstreamBalanceAlertInvalid
		}
		cooldownMinutes = clampUpstreamBalanceAlertCooldown(parsed)
	}

	notifyEmail := true
	if value, present := config["notify_email"]; present && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return errUpstreamBalanceAlertInvalid
		}
		notifyEmail = flag
	}

	notifyBark := true
	if value, present := config["notify_bark"]; present && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return errUpstreamBalanceAlertInvalid
		}
		notifyBark = flag
	}

	var customEmails []string
	if value, present := config["custom_emails"]; present && value != nil {
		var rawList []string
		switch typed := value.(type) {
		case []string:
			rawList = typed
		case []any:
			rawList = make([]string, 0, len(typed))
			for _, item := range typed {
				str, isStr := item.(string)
				if !isStr {
					return errUpstreamBalanceAlertInvalidEmail
				}
				rawList = append(rawList, str)
			}
		default:
			return errUpstreamBalanceAlertInvalid
		}
		seen := make(map[string]struct{}, len(rawList))
		for _, entry := range rawList {
			parsed, err := parseUpstreamBalanceAlertEmail(entry)
			if err != nil {
				return err
			}
			if _, dup := seen[parsed]; dup {
				continue
			}
			seen[parsed] = struct{}{}
			customEmails = append(customEmails, parsed)
			if len(customEmails) > upstreamBalanceAlertMaxCustomEmails {
				return errUpstreamBalanceAlertTooManyEmails
			}
		}
	}

	autoPauseEnabled := false
	if value, present := config["auto_pause_enabled"]; present && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return errUpstreamBalanceAlertInvalid
		}
		autoPauseEnabled = flag
	}

	var autoPauseThreshold *float64
	if value, present := config["auto_pause_threshold"]; present && value != nil {
		parsed, valid := balanceAlertFloat(value)
		if !valid || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > upstreamBalanceAlertMaxThreshold {
			return errUpstreamBalanceAlertInvalid
		}
		rounded := roundUpstreamBalanceAlertValue(parsed)
		autoPauseThreshold = &rounded
	}

	autoPauseConfirmCount := upstreamBalanceAlertDefaultAutoPauseConfirmCount
	if value, present := config["auto_pause_confirm_count"]; present && value != nil {
		parsed, valid := balanceAlertInt(value)
		if !valid || parsed < upstreamBalanceAlertMinAutoPauseConfirmCount || parsed > upstreamBalanceAlertMaxAutoPauseConfirmCount {
			return errUpstreamBalanceAlertInvalid
		}
		autoPauseConfirmCount = parsed
	}

	autoResumeEnabled := false
	if value, present := config["auto_resume_enabled"]; present && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return errUpstreamBalanceAlertInvalid
		}
		autoResumeEnabled = flag
	}

	var deduplicateByUpstream *bool
	if value, present := config["deduplicate_by_upstream"]; present && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return errUpstreamBalanceAlertInvalid
		}
		deduplicateByUpstream = &flag
	}

	if enabled {
		if threshold == nil {
			return errUpstreamBalanceAlertThresholdRequired
		}
		if !notifyEmail && !notifyBark {
			return errUpstreamBalanceAlertChannelRequired
		}
	}
	if autoPauseEnabled && autoPauseThreshold == nil {
		return errUpstreamBalanceAutoPauseThresholdRequired
	}

	normalized := map[string]any{
		"enabled":                  enabled,
		"cooldown_minutes":         cooldownMinutes,
		"notify_email":             notifyEmail,
		"notify_bark":              notifyBark,
		"auto_pause_enabled":       autoPauseEnabled,
		"auto_pause_confirm_count": autoPauseConfirmCount,
		"auto_resume_enabled":      autoResumeEnabled,
	}
	if threshold != nil {
		normalized["threshold"] = *threshold
	}
	if autoPauseThreshold != nil {
		normalized["auto_pause_threshold"] = *autoPauseThreshold
	}
	if len(customEmails) > 0 {
		normalized["custom_emails"] = customEmails
	}
	if deduplicateByUpstream != nil {
		normalized["deduplicate_by_upstream"] = *deduplicateByUpstream
	}
	extra[UpstreamBalanceAlertExtraKey] = normalized
	return nil
}

// UpstreamBalanceAlertConfigFromExtra decodes the stored config with safe defaults.
// ok=false means the account has no valid alert config (treated as disabled).
func UpstreamBalanceAlertConfigFromExtra(extra map[string]any) (UpstreamBalanceAlertConfig, bool) {
	cfg := UpstreamBalanceAlertConfig{
		CooldownMinutes:       upstreamBalanceAlertDefaultCooldownMinutes,
		NotifyEmail:           true,
		NotifyBark:            true,
		AutoPauseConfirmCount: upstreamBalanceAlertDefaultAutoPauseConfirmCount,
	}
	if extra == nil {
		return cfg, false
	}
	raw, exists := extra[UpstreamBalanceAlertExtraKey]
	if !exists || raw == nil {
		return cfg, false
	}
	config, ok := raw.(map[string]any)
	if !ok {
		return cfg, false
	}
	if value, isBool := config["enabled"].(bool); isBool {
		cfg.Enabled = value
	}
	if value, present := config["threshold"]; present && value != nil {
		if parsed, valid := balanceAlertFloat(value); valid && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed >= 0 && parsed <= upstreamBalanceAlertMaxThreshold {
			rounded := roundUpstreamBalanceAlertValue(parsed)
			cfg.Threshold = &rounded
		}
	}
	if value, present := config["cooldown_minutes"]; present && value != nil {
		if parsed, valid := balanceAlertInt(value); valid && parsed >= 0 {
			cfg.CooldownMinutes = clampUpstreamBalanceAlertCooldown(parsed)
		}
	}
	if value, isBool := config["notify_email"].(bool); isBool {
		cfg.NotifyEmail = value
	}
	if value, isBool := config["notify_bark"].(bool); isBool {
		cfg.NotifyBark = value
	}
	if value, present := config["custom_emails"]; present && value != nil {
		var rawList []string
		switch typed := value.(type) {
		case []string:
			rawList = typed
		case []any:
			for _, item := range typed {
				if s, ok := item.(string); ok {
					rawList = append(rawList, s)
				}
			}
		}
		seen := make(map[string]struct{}, len(rawList))
		for _, entry := range rawList {
			parsed, err := parseUpstreamBalanceAlertEmail(entry)
			if err != nil {
				continue
			}
			if _, dup := seen[parsed]; dup {
				continue
			}
			seen[parsed] = struct{}{}
			cfg.CustomEmails = append(cfg.CustomEmails, parsed)
			if len(cfg.CustomEmails) >= upstreamBalanceAlertMaxCustomEmails {
				break
			}
		}
	}
	if value, isBool := config["auto_pause_enabled"].(bool); isBool {
		cfg.AutoPauseEnabled = value
	}
	if value, present := config["auto_pause_threshold"]; present && value != nil {
		if parsed, valid := balanceAlertFloat(value); valid && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed >= 0 && parsed <= upstreamBalanceAlertMaxThreshold {
			rounded := roundUpstreamBalanceAlertValue(parsed)
			cfg.AutoPauseThreshold = &rounded
		}
	}
	if value, present := config["auto_pause_confirm_count"]; present && value != nil {
		if parsed, valid := balanceAlertInt(value); valid && parsed >= upstreamBalanceAlertMinAutoPauseConfirmCount && parsed <= upstreamBalanceAlertMaxAutoPauseConfirmCount {
			cfg.AutoPauseConfirmCount = parsed
		}
	}
	if value, isBool := config["auto_resume_enabled"].(bool); isBool {
		cfg.AutoResumeEnabled = value
	}
	if value, isBool := config["deduplicate_by_upstream"].(bool); isBool {
		v := value
		cfg.DeduplicateByUpstream = &v
	}
	return cfg, true
}

// UpstreamBalanceAlertExplicitlyDisabled reports whether an extra patch explicitly
// disables or clears both upstream_balance_alert notifications and auto-pause.
func UpstreamBalanceAlertExplicitlyDisabled(extra map[string]any) bool {
	if extra == nil {
		return false
	}
	raw, exists := extra[UpstreamBalanceAlertExtraKey]
	if !exists {
		return false
	}
	if raw == nil {
		return true
	}
	cfg, ok := UpstreamBalanceAlertConfigFromExtra(extra)
	return ok && !cfg.Enabled && !cfg.AutoPauseEnabled
}

// UpstreamBalanceAlertStateFromExtra decodes the server-owned alert runtime state if present.
func UpstreamBalanceAlertStateFromExtra(extra map[string]any) *UpstreamBalanceAlertState {
	if extra == nil {
		return nil
	}
	raw, ok := extra[UpstreamBalanceAlertStateExtraKey].(map[string]any)
	if !ok {
		return nil
	}
	state := &UpstreamBalanceAlertState{}
	state.Alerting, _ = raw["alerting"].(bool)
	state.RecoveryPending, _ = raw["recovery_pending"].(bool)
	state.LastNotifiedAt, _ = raw["last_notified_at"].(string)
	state.Unit, _ = raw["unit"].(string)
	state.ObservedAt, _ = raw["observed_at"].(string)
	state.LastRecoveredAt, _ = raw["last_recovered_at"].(string)
	state.LastError, _ = raw["last_error"].(string)
	if value, present := raw["last_balance"]; present && value != nil {
		if parsed, valid := balanceAlertFloat(value); valid && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
			rounded := roundUpstreamBalanceAlertValue(parsed)
			state.LastBalance = &rounded
		}
	}
	if value, present := raw["consecutive_low_count"]; present && value != nil {
		if parsed, valid := balanceAlertInt(value); valid && parsed > 0 {
			state.ConsecutiveLowCount = parsed
		}
	}
	state.LastLowObservedAt, _ = raw["last_low_observed_at"].(string)
	state.AutoPausedAt, _ = raw["auto_paused_at"].(string)
	return state
}

// extractUpstreamBalanceAlertSample extracts the effective numeric balance and unit
// from a fresh probe snapshot identically to opsBalanceAccount:
//   - only API-key accounts with balance.status == "ok" and fresh timestamps
//   - for New API upstreams, prefer finite wallet_balance even when key is unlimited
//   - ignore failed/unsupported/pending/stale/forbidden/unlimited-without-wallet
func extractUpstreamBalanceAlertSample(account *Account, snapshot *UpstreamBillingProbeSnapshot, now time.Time) (float64, string, bool) {
	if account == nil || account.Type != AccountTypeAPIKey || snapshot == nil || snapshot.Balance == nil {
		return 0, "", false
	}
	b := snapshot.Balance
	if b.Status != UpstreamBillingProbeStatusOK {
		return 0, "", false
	}
	// Never trigger alerts or increment auto-pause confirmation counters from a
	// failed probe that merely retained an older "ok" balance during transient retry.
	if b.LastError != "" || b.RetryCount > 0 {
		return 0, "", false
	}
	if !opsFresh(b.ReceivedAt, b.FreshUntil, now) {
		return 0, "", false
	}
	unit := "USD"
	if u, ok := b.Data["unit"].(string); ok && strings.TrimSpace(u) != "" {
		unit = strings.TrimSpace(u)
	}
	keyUnlimited, _ := b.Data["unlimited"].(bool)
	if snapshot.UpstreamKind == UpstreamKindNewAPI {
		if walletBalance, ok := opsNumber(b.Data["wallet_balance"]); ok {
			return walletBalance, unit, true
		}
		if walletStatus, _ := b.Data["wallet_status"].(string); walletStatus == "forbidden" {
			return 0, "", false
		}
		if keyUnlimited {
			return 0, "", false
		}
	}
	if keyUnlimited {
		return 0, "", false
	}
	remaining, ok := opsNumber(b.Data["remaining"])
	if !ok {
		return 0, "", false
	}
	return remaining, unit, true
}

func shouldTriggerUpstreamBalanceAlert(cfg UpstreamBalanceAlertConfig, balance float64) bool {
	if !cfg.Enabled || cfg.Threshold == nil || math.IsNaN(balance) || math.IsInf(balance, 0) {
		return false
	}
	return balance <= 0 || (*cfg.Threshold > 0 && balance <= *cfg.Threshold)
}

func shouldRecoverUpstreamBalanceAlert(cfg UpstreamBalanceAlertConfig, state *UpstreamBalanceAlertState, balance float64) bool {
	if state == nil || (!state.Alerting && !state.RecoveryPending) || math.IsNaN(balance) || math.IsInf(balance, 0) {
		return false
	}
	if balance <= 0 {
		return false
	}
	return cfg.Threshold == nil || balance > *cfg.Threshold
}

type upstreamBalanceAlertAudience struct {
	isSubsite         bool
	subsiteID         int64
	subsiteTenant     *SubsiteTenant
	barkOwnerUserID   int64
	brandName         string
	emailRecipients   []string
	usingCustomEmails bool
}

func (s *UpstreamBillingProbeService) resolveSubsiteSecurityReader() SubsiteSecurityReader {
	if s == nil {
		return nil
	}
	sender := s.getEmailSender()
	if emailSvc, ok := sender.(*email.EmailService); ok && emailSvc != nil {
		if reader, ok := emailSvc.SubsiteSecurityReader().(SubsiteSecurityReader); ok && reader != nil {
			return reader
		}
	}
	if provider, ok := sender.(upstreamBalanceAlertSecurityReaderProvider); ok && provider != nil {
		if reader := provider.SubsiteSecurityReader(); reader != nil {
			return reader
		}
	}
	if s.settingService != nil && s.settingService.subsiteSecurityReader != nil {
		return s.settingService.subsiteSecurityReader
	}
	return nil
}

func (s *UpstreamBillingProbeService) resolveAlertEmailRateGuard() (*email.RateGuard, email.EmailCache) {
	if s == nil {
		return nil, nil
	}
	sender := s.getEmailSender()
	if emailSvc, ok := sender.(*email.EmailService); ok && emailSvc != nil {
		return emailSvc.EnsureRateGuard(), emailSvc.Cache()
	}
	if provider, ok := sender.(upstreamBalanceAlertRateGuardProvider); ok && provider != nil {
		return provider.AlertEmailRateGuard()
	}
	return nil, nil
}

func (s *UpstreamBillingProbeService) resolveUpstreamBalanceAlertSubsiteRepo() SubsiteRepository {
	if s == nil {
		return nil
	}
	if s.subsiteRepo != nil {
		return s.subsiteRepo
	}
	if s.subsiteService != nil {
		return s.subsiteService.Repository()
	}
	return nil
}

// resolveOwnerAlertEmailRecipients returns deduplicated, routable alert email
// recipients for a platform admin or subsite owner: primary account email (unless
// explicitly disabled in profile notification settings or synthetic/unroutable)
// plus OTP-verified, non-disabled, routable BalanceNotifyExtraEmails.
func resolveOwnerAlertEmailRecipients(owner *User) []string {
	if owner == nil || !owner.IsActive() || owner.DeletedAt != nil {
		return nil
	}
	recipients := make([]string, 0, 1+len(owner.BalanceNotifyExtraEmails))
	seen := make(map[string]struct{}, 1+len(owner.BalanceNotifyExtraEmails))
	addRoutable := func(raw string) {
		if len(recipients) >= upstreamBalanceAlertMaxCustomEmails {
			return
		}
		parsed, err := parseUpstreamBalanceAlertEmail(raw)
		if err != nil || email.IsUnroutableSyntheticEmailDomain(parsed) {
			return
		}
		if _, dup := seen[parsed]; dup {
			return
		}
		seen[parsed] = struct{}{}
		recipients = append(recipients, parsed)
	}
	if !owner.BalanceNotifyPrimaryEmailDisabled {
		addRoutable(owner.Email)
	}
	for _, entry := range owner.BalanceNotifyExtraEmails {
		if !entry.Verified || entry.Disabled {
			continue
		}
		addRoutable(entry.Email)
	}
	if len(recipients) == 0 && !owner.BalanceNotifyPrimaryEmailDisabled {
		if parsed, err := parseUpstreamBalanceAlertEmail(owner.Email); err == nil {
			recipients = append(recipients, parsed)
		}
	}
	return recipients
}

func (s *UpstreamBillingProbeService) sendSubsiteOwnerAlertEmail(
	sendCtx context.Context,
	emailSvc *email.EmailService,
	subsiteID int64,
	to, subject, htmlBody string,
) error {
	reader := s.resolveSubsiteSecurityReader()
	if reader != nil && subsiteID > 0 {
		mode, subCfg, adminDisabled, cfgErr := reader.GetSMTPConfig(sendCtx, subsiteID)
		if cfgErr == nil && !adminDisabled {
			switch mode {
			case SubsiteSMTPModeCustom:
				if subCfg != nil && subCfg.IsConfigured() {
					err := emailSvc.SendEmailWithConfigContext(sendCtx, applySubsiteSMTPFromName(sendCtx, subCfg, false), to, subject, htmlBody)
					if err == nil || sendCtx.Err() != nil || email.IsAmbiguousSMTPSubmissionError(err) {
						return err
					}
					slog.Warn("upstream_balance_alert_subsite_owner_custom_smtp_fallback",
						"subsite_id", subsiteID,
						"recipient_hash", notificationEmailHash(to),
						"error", err,
					)
					if fallbackErr := emailSvc.SendViaPlatformPool(sendCtx, to, subject, htmlBody); fallbackErr != nil {
						if errors.Is(fallbackErr, email.ErrEmailNotConfigured) {
							return err
						}
						return fallbackErr
					}
					return nil
				}
			case SubsiteSMTPModeDisabled:
				// End-user SMTP is disabled on this subsite, but operational alerts
				// to the subsite owner's own verified email still route via the
				// platform relay pool (preserving subsite FromName via sendCtx).
				return emailSvc.SendViaPlatformPool(sendCtx, to, subject, htmlBody)
			}
		} else if cfgErr != nil {
			slog.Warn("upstream_balance_alert_subsite_owner_smtp_read_fallback",
				"subsite_id", subsiteID,
				"error", cfgErr,
			)
		}
	}
	return emailSvc.SendViaPlatformPool(sendCtx, to, subject, htmlBody)
}

func (s *UpstreamBillingProbeService) resolveUpstreamBalanceAlertAudience(
	ctx context.Context,
	account *Account,
	cfg UpstreamBalanceAlertConfig,
) (*upstreamBalanceAlertAudience, bool) {
	if account == nil {
		return nil, false
	}
	// Subsite self-operated account: strict tenant isolation, fail-closed if subsite inactive/missing.
	if account.SubsiteID != nil && *account.SubsiteID > 0 {
		subsiteID := *account.SubsiteID
		repo := s.resolveUpstreamBalanceAlertSubsiteRepo()
		if repo == nil {
			slog.Warn("upstream_balance_alert_subsite_repo_unavailable",
				"account_id", account.ID, "subsite_id", subsiteID)
			return nil, false
		}
		sub, err := repo.GetSubsiteByID(ctx, subsiteID)
		if err != nil || sub == nil || sub.Status != SubsiteStatusActive || sub.OwnerUserID <= 0 {
			slog.Info("upstream_balance_alert_subsite_skipped",
				"account_id", account.ID, "subsite_id", subsiteID, "err", err)
			return nil, false
		}

		var tenant *SubsiteTenant
		if s.subsiteService != nil {
			if activeTenant, ok := s.subsiteService.GetActiveTenantByID(ctx, sub.ID); ok && activeTenant != nil && activeTenant.IsActive() {
				tenant = activeTenant
			}
		}
		if tenant == nil {
			primaryDomain := ""
			if dom, domErr := repo.GetPrimaryActiveDomain(ctx, sub.ID); domErr == nil {
				primaryDomain = strings.TrimSpace(dom)
			}
			domainStatus := ""
			if primaryDomain != "" {
				domainStatus = SubsiteDomainStatusActive
			}
			tenant = sub.ToTenant(primaryDomain, domainStatus)
		}

		brandName := ""
		if tenant != nil {
			brandName = strings.TrimSpace(tenant.DisplayName())
		}
		if brandName == "" {
			brandName = strings.TrimSpace(sub.SiteName)
		}
		if brandName == "" {
			brandName = defaultSiteName
		}

		canUseCustomSMTP := subsiteHasActiveCustomSMTP(ctx, s.resolveSubsiteSecurityReader(), sub.ID)
		var (
			recipients        []string
			usingCustomEmails bool
		)
		if cfg.NotifyEmail {
			if len(cfg.CustomEmails) > 0 && canUseCustomSMTP {
				recipients = append([]string(nil), cfg.CustomEmails...)
				usingCustomEmails = true
			} else {
				if len(cfg.CustomEmails) > 0 && !canUseCustomSMTP {
					slog.Warn("upstream_balance_alert_subsite_custom_emails_dropped",
						"account_id", account.ID, "subsite_id", sub.ID)
				}
				if s.userRepo != nil {
					owner, uErr := s.userRepo.GetByID(ctx, sub.OwnerUserID)
					if uErr == nil && owner != nil {
						recipients = resolveOwnerAlertEmailRecipients(owner)
					}
				} else if parsed, pErr := parseUpstreamBalanceAlertEmail(sub.OwnerEmail); pErr == nil {
					recipients = []string{parsed}
				}
			}
		}

		return &upstreamBalanceAlertAudience{
			isSubsite:         true,
			subsiteID:         sub.ID,
			subsiteTenant:     tenant,
			barkOwnerUserID:   sub.OwnerUserID,
			brandName:         brandName,
			emailRecipients:   recipients,
			usingCustomEmails: usingCustomEmails,
		}, true
	}

	// Platform account: notify platform admins only.
	brandName := defaultSiteName
	if s.settingService != nil {
		if siteName := strings.TrimSpace(s.settingService.GetSiteName(WithoutSubsiteTenant(ctx))); siteName != "" {
			brandName = siteName
		}
	}
	var recipients []string
	if cfg.NotifyEmail {
		if len(cfg.CustomEmails) > 0 {
			recipients = append([]string(nil), cfg.CustomEmails...)
		} else if s.userRepo != nil {
			admin, uErr := s.userRepo.GetByID(ctx, 1)
			if uErr == nil && admin != nil && admin.ID == 1 && admin.IsAdmin() {
				recipients = resolveOwnerAlertEmailRecipients(admin)
			}
		}
	}
	return &upstreamBalanceAlertAudience{
		isSubsite:       false,
		brandName:       brandName,
		emailRecipients: recipients,
	}, true
}

func isWithinUpstreamBalanceAlertCooldown(state *UpstreamBalanceAlertState, now time.Time, cooldown time.Duration) bool {
	if state == nil || strings.TrimSpace(state.LastNotifiedAt) == "" {
		return false
	}
	lastAt, err := parseUpstreamBalanceAlertTime(state.LastNotifiedAt)
	if err != nil {
		return false
	}
	elapsed := now.Sub(lastAt)
	return elapsed >= 0 && elapsed < cooldown
}

func upstreamBalanceAlertObservedAt(snapshot *UpstreamBillingProbeSnapshot, now time.Time) time.Time {
	if snapshot != nil && snapshot.Balance != nil && snapshot.Balance.ReceivedAt != nil && !snapshot.Balance.ReceivedAt.IsZero() {
		return snapshot.Balance.ReceivedAt.UTC()
	}
	return now.UTC()
}

// upstreamBalanceAlertAccountRedisKey scopes alert cooldown/lease/recovery keys strictly
// to account_id — never api_key or credential fingerprints — so rotating api_key cannot bypass cooldown.
func upstreamBalanceAlertAccountRedisKey(prefix string, accountID int64) string {
	return prefix + strconv.FormatInt(accountID, 10)
}

// upstreamBalanceAlertSubsiteRecipientCooldownKey scopes subsite recipient cooldown to
// (subsite_id, normalized_recipient_email) so rotating api_key or creating new accounts
// under the same subsite cannot spam the same recipient.
func upstreamBalanceAlertSubsiteRecipientCooldownKey(subsiteID int64, normalizedEmail string) string {
	rcptHash := notificationEmailHash(normalizedEmail)
	if subsiteID <= 0 || rcptHash == "" {
		return ""
	}
	return upstreamBalanceAlertSubsiteRecipientCooldownKeyPrefix + strconv.FormatInt(subsiteID, 10) + ":" + rcptHash
}

func upstreamBalanceAlertSubsiteRecipientLeaseKey(subsiteID int64, normalizedEmail string) string {
	rcptHash := notificationEmailHash(normalizedEmail)
	if subsiteID <= 0 || rcptHash == "" {
		return ""
	}
	return upstreamBalanceAlertSubsiteRecipientLeaseKeyPrefix + strconv.FormatInt(subsiteID, 10) + ":" + rcptHash
}

func sameUpstreamBalancePause(prev *UpstreamBalancePause, balance float64, unit string, threshold float64) bool {
	if prev == nil {
		return false
	}
	return prev.Reason == UpstreamBalancePauseReasonLowBalance &&
		roundUpstreamBalanceAlertValue(prev.Balance) == roundUpstreamBalanceAlertValue(balance) &&
		strings.TrimSpace(prev.Unit) == strings.TrimSpace(unit) &&
		roundUpstreamBalanceAlertValue(prev.Threshold) == roundUpstreamBalanceAlertValue(threshold)
}

// reconcileAccountUpstreamBalancePauseOnConfigChange releases an active
// upstream_balance_pause marker when an operator disables auto-pause or billing
// probing on the account (still respecting manual-off, rate-guard, quality, and
// expiry pauses in SQL).
func reconcileAccountUpstreamBalancePauseOnConfigChange(
	ctx context.Context,
	accountRepo AccountRepository,
	accountID int64,
) {
	if accountRepo == nil || accountID <= 0 {
		return
	}
	pauseRepo, ok := accountRepo.(upstreamBalancePauseRepository)
	if !ok {
		return
	}
	account, err := accountRepo.GetByID(ctx, accountID)
	if err != nil || account == nil {
		return
	}
	if UpstreamBalancePauseFromExtra(account.Extra) == nil {
		return
	}
	cfg, hasConfig := UpstreamBalanceAlertConfigFromExtra(account.Extra)
	probeDisabled := false
	if account.Extra != nil {
		if enabled, ok := account.Extra[UpstreamBillingProbeEnabledExtraKey].(bool); ok && !enabled {
			probeDisabled = true
		}
	}
	if hasConfig && cfg.AutoPauseEnabled && cfg.AutoPauseThreshold != nil && isUpstreamBillingProbeAccount(account) && !probeDisabled {
		return
	}
	changed, err := pauseRepo.ClearUpstreamBalancePause(ctx, account.ID, true, account.UpdatedAt)
	if err != nil {
		slog.Warn("upstream_balance_auto_pause_clear_failed", "account_id", account.ID, "error", err)
		return
	}
	if changed {
		slog.Info("upstream_balance_auto_pause_cleared_on_config_change", "account_id", account.ID)
	}
}

func (s *UpstreamBillingProbeService) evaluateUpstreamBalanceAlert(
	ctx context.Context,
	account *Account,
	snapshot *UpstreamBillingProbeSnapshot,
	now time.Time,
) {
	if s == nil || account == nil || !account.IsActive() {
		return
	}
	cfg, hasConfig := UpstreamBalanceAlertConfigFromExtra(account.Extra)
	existingPause := UpstreamBalancePauseFromExtra(account.Extra)
	if (!hasConfig || (!cfg.Enabled && !cfg.AutoPauseEnabled)) && existingPause == nil {
		return
	}
	balance, unit, ok := extractUpstreamBalanceAlertSample(account, snapshot, now)
	if !ok {
		// Network errors, 429s, parse errors, stale/unsupported/unlimited samples
		// must NEVER increment consecutive_low_count or trigger auto-pause.
		if existingPause != nil && (!hasConfig || !cfg.AutoPauseEnabled || cfg.AutoPauseThreshold == nil) {
			reconcileAccountUpstreamBalancePauseOnConfigChange(ctx, s.accountRepo, account.ID)
		}
		return
	}

	roundedBalance := roundUpstreamBalanceAlertValue(balance)
	observedAtTime := upstreamBalanceAlertObservedAt(snapshot, now)
	observedAt := observedAtTime.Format(time.RFC3339Nano)
	state := UpstreamBalanceAlertStateFromExtra(account.Extra)
	if state == nil {
		state = &UpstreamBalanceAlertState{}
	}

	alertTrigger := cfg.Enabled && shouldTriggerUpstreamBalanceAlert(cfg, balance)
	alertRecover := cfg.Enabled && !alertTrigger && shouldRecoverUpstreamBalanceAlert(cfg, state, balance)
	autoPauseActive := cfg.AutoPauseEnabled && cfg.AutoPauseThreshold != nil
	needsAutoPauseEval := autoPauseActive || existingPause != nil || state.ConsecutiveLowCount > 0 || state.LastLowObservedAt != "" || state.AutoPausedAt != ""

	if !alertTrigger && !alertRecover && !needsAutoPauseEval {
		return
	}

	cooldown := time.Duration(clampUpstreamBalanceAlertCooldown(cfg.CooldownMinutes)) * time.Minute
	// Fast-path skip only when auto-pause evaluation is not needed and alert is
	// already alerting inside persisted cooldown.
	if !needsAutoPauseEval && alertTrigger && state.Alerting && !state.RecoveryPending && isWithinUpstreamBalanceAlertCooldown(state, now, cooldown) {
		return
	}

	// Reload fresh account state right before delivery/pause so a concurrent config
	// disable or credential/origin swap cannot act on a stale snapshot.
	evalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamBalanceAlertDeliveryTimeout)
	defer cancel()

	currentAccount := account
	if s.accountRepo != nil {
		fresh, err := s.accountRepo.GetByID(evalCtx, account.ID)
		if err != nil || fresh == nil {
			slog.Warn("upstream_balance_alert_reload_failed",
				"account_id", account.ID, "error", err)
			return
		}
		if !fresh.IsActive() {
			return
		}
		// Guard against evaluating a probe snapshot captured before credentials/origin changed.
		if !reflect.DeepEqual(upstreamBillingProbeIdentity(fresh), upstreamBillingProbeIdentity(account)) ||
			UpstreamExtraOriginsChanged(account.Extra, fresh.Extra) {
			return
		}
		freshCfg, freshHasCfg := UpstreamBalanceAlertConfigFromExtra(fresh.Extra)
		freshPause := UpstreamBalancePauseFromExtra(fresh.Extra)
		if (!freshHasCfg || (!freshCfg.Enabled && !freshCfg.AutoPauseEnabled)) && freshPause == nil {
			return
		}
		cfg = freshCfg
		existingPause = freshPause
		currentAccount = fresh
		freshState := UpstreamBalanceAlertStateFromExtra(fresh.Extra)
		if freshState == nil {
			freshState = &UpstreamBalanceAlertState{}
		}
		state = freshState
		if state.ObservedAt != "" {
			if existingObs, err := parseUpstreamBalanceAlertTime(state.ObservedAt); err == nil && existingObs.After(observedAtTime) {
				return
			}
		}
		if freshSnap := decodeUpstreamBillingProbeSnapshot(fresh.Extra); freshSnap != nil && freshSnap.Balance != nil && freshSnap.Balance.ReceivedAt != nil && freshSnap.Balance.ReceivedAt.After(observedAtTime) {
			return
		}
		cooldown = time.Duration(clampUpstreamBalanceAlertCooldown(cfg.CooldownMinutes)) * time.Minute
	}

	nextState := *state
	stateDirty := false
	autoPausedNow := false
	autoResumedNow := false

	// Evaluate low-balance auto-pause / auto-resume with consecutive distinct-sample confirmation.
	if cfg.AutoPauseEnabled && cfg.AutoPauseThreshold != nil {
		pauseThreshold := *cfg.AutoPauseThreshold
		if balance <= pauseThreshold {
			prevLowAt, prevErr := parseUpstreamBalanceAlertTime(nextState.LastLowObservedAt)
			if prevErr != nil || observedAtTime.After(prevLowAt) {
				nextState.ConsecutiveLowCount++
				nextState.LastLowObservedAt = observedAt
				stateDirty = true
			}
			confirmCount := clampUpstreamBalanceAutoPauseConfirmCount(cfg.AutoPauseConfirmCount)
			if nextState.ConsecutiveLowCount >= confirmCount {
				if !accounttimer.HasManualOff(currentAccount.Extra) &&
					(currentAccount.Schedulable || hasAutomatedPauseOwnershipForRateGuard(currentAccount.Extra)) {
					if pauseRepo, ok := s.accountRepo.(upstreamBalancePauseRepository); ok {
						if currentAccount.Schedulable || existingPause == nil || !sameUpstreamBalancePause(existingPause, roundedBalance, unit, pauseThreshold) {
							pauseMap := (&UpstreamBalancePause{
								At:                  now.UTC().Format(time.RFC3339),
								Reason:              UpstreamBalancePauseReasonLowBalance,
								Balance:             roundedBalance,
								Unit:                unit,
								Threshold:           pauseThreshold,
								ConsecutiveLowCount: nextState.ConsecutiveLowCount,
								ObservedAt:          observedAt,
							}).toExtraMap()
							changed, err := pauseRepo.ApplyUpstreamBalancePause(evalCtx, currentAccount, pauseMap, currentAccount.UpdatedAt)
							if err != nil {
								slog.Warn("upstream_balance_auto_pause_failed",
									"account_id", currentAccount.ID, "error", err)
							} else if changed {
								wasPaused := existingPause != nil && !currentAccount.Schedulable
								if !wasPaused {
									autoPausedNow = true
									nextState.AutoPausedAt = now.UTC().Format(time.RFC3339)
									stateDirty = true
								}
								slog.Warn("upstream_balance_auto_paused",
									"account_id", currentAccount.ID,
									"balance", roundedBalance,
									"unit", unit,
									"threshold", pauseThreshold,
									"consecutive_low_count", nextState.ConsecutiveLowCount,
									"observed_at", observedAt,
								)
							}
						}
					}
				}
			}
		} else {
			if nextState.ConsecutiveLowCount > 0 || nextState.LastLowObservedAt != "" {
				nextState.ConsecutiveLowCount = 0
				nextState.LastLowObservedAt = ""
				stateDirty = true
			}
			if existingPause != nil && cfg.AutoResumeEnabled {
				if pauseRepo, ok := s.accountRepo.(upstreamBalancePauseRepository); ok {
					changed, err := pauseRepo.ClearUpstreamBalancePause(evalCtx, currentAccount.ID, true, currentAccount.UpdatedAt)
					if err != nil {
						slog.Warn("upstream_balance_auto_resume_failed",
							"account_id", currentAccount.ID, "error", err)
					} else if changed {
						autoResumedNow = true
						nextState.AutoPausedAt = ""
						stateDirty = true
						slog.Info("upstream_balance_auto_resumed",
							"account_id", currentAccount.ID,
							"balance", roundedBalance,
							"unit", unit,
							"threshold", pauseThreshold,
							"observed_at", observedAt,
						)
					}
				}
			}
		}
	} else {
		if existingPause != nil {
			if pauseRepo, ok := s.accountRepo.(upstreamBalancePauseRepository); ok {
				changed, err := pauseRepo.ClearUpstreamBalancePause(evalCtx, currentAccount.ID, true, currentAccount.UpdatedAt)
				if err != nil {
					slog.Warn("upstream_balance_auto_pause_clear_failed",
						"account_id", currentAccount.ID, "error", err)
				} else if changed {
					slog.Info("upstream_balance_auto_pause_cleared_disabled", "account_id", currentAccount.ID)
				}
			}
		}
		if nextState.ConsecutiveLowCount > 0 || nextState.LastLowObservedAt != "" || nextState.AutoPausedAt != "" {
			nextState.ConsecutiveLowCount = 0
			nextState.LastLowObservedAt = ""
			nextState.AutoPausedAt = ""
			stateDirty = true
		}
	}

	persistDirtyState := func() {
		if !stateDirty {
			return
		}
		balCopy := roundedBalance
		nextState.LastBalance = &balCopy
		nextState.Unit = unit
		nextState.ObservedAt = observedAt
		if err := s.persistUpstreamBalanceAlertState(evalCtx, currentAccount, &nextState); err != nil {
			slog.Warn("upstream_balance_alert_state_persist_failed",
				"account_id", currentAccount.ID, "alerting", nextState.Alerting, "error", err)
		}
	}

	trigger := cfg.Enabled && (shouldTriggerUpstreamBalanceAlert(cfg, balance) || autoPausedNow)
	recover := cfg.Enabled && !trigger && (shouldRecoverUpstreamBalanceAlert(cfg, &nextState, balance) || (autoResumedNow && (nextState.Alerting || nextState.RecoveryPending)))
	if !trigger && !recover {
		persistDirtyState()
		return
	}

	var (
		upIdentity upstreamAlertIdentity
		upCdKey    string
		upLeaseKey string
		upRecKey   string
	)
	if cfg.ShouldDeduplicateByUpstream() {
		upIdentity = resolveUpstreamAlertIdentity(currentAccount, snapshot)
		if upIdentity.Key != "" {
			upCdKey = upstreamBalanceAlertUpstreamCooldownKeyPrefix + upIdentity.Key
			upLeaseKey = upstreamBalanceAlertUpstreamLeaseKeyPrefix + upIdentity.Key
			upRecKey = upstreamBalanceAlertUpstreamRecoveryKeyPrefix + upIdentity.Key
		}
	}

	if trigger {
		cdKey := upstreamBalanceAlertAccountRedisKey(upstreamBalanceAlertCooldownKeyPrefix, currentAccount.ID)
		suppressed := isWithinUpstreamBalanceAlertCooldown(&nextState, now, cooldown) ||
			s.hasUpstreamBalanceAlertCooldown(evalCtx, cdKey, currentAccount.ID) ||
			(upCdKey != "" && s.hasUpstreamBalanceAlertUpstreamKey(evalCtx, upCdKey, currentAccount.ID, now))
		if suppressed {
			if !nextState.Alerting || nextState.RecoveryPending || stateDirty {
				balCopy := roundedBalance
				nextState.Alerting = true
				nextState.RecoveryPending = false
				nextState.LastBalance = &balCopy
				nextState.Unit = unit
				nextState.ObservedAt = observedAt
				if err := s.persistUpstreamBalanceAlertState(evalCtx, currentAccount, &nextState); err != nil {
					slog.Warn("upstream_balance_alert_state_persist_failed",
						"account_id", currentAccount.ID, "alerting", nextState.Alerting, "error", err)
				}
			}
			return
		}

		audience, allowed := s.resolveUpstreamBalanceAlertAudience(evalCtx, currentAccount, cfg)
		if !allowed || audience == nil {
			persistDirtyState()
			return
		}

		leaseKey := upstreamBalanceAlertAccountRedisKey(upstreamBalanceAlertLeaseKeyPrefix, currentAccount.ID)
		if !s.acquireUpstreamBalanceAlertCooldown(evalCtx, leaseKey, currentAccount.ID, upstreamBalanceAlertDeliveryLeaseTTL) {
			persistDirtyState()
			return
		}
		if upLeaseKey != "" {
			if !s.acquireUpstreamBalanceAlertUpstreamLease(evalCtx, upLeaseKey, currentAccount.ID, upstreamBalanceAlertDeliveryLeaseTTL, now) {
				if !nextState.Alerting || nextState.RecoveryPending || stateDirty {
					balCopy := roundedBalance
					nextState.Alerting = true
					nextState.RecoveryPending = false
					nextState.LastBalance = &balCopy
					nextState.Unit = unit
					nextState.ObservedAt = observedAt
					_ = s.persistUpstreamBalanceAlertState(evalCtx, currentAccount, &nextState)
				}
				return
			}
		}
		if s.hasUpstreamBalanceAlertCooldown(evalCtx, cdKey, currentAccount.ID) ||
			(upCdKey != "" && s.hasUpstreamBalanceAlertUpstreamKey(evalCtx, upCdKey, currentAccount.ID, now)) {
			s.releaseUpstreamBalanceAlertUpstreamKey(evalCtx, upLeaseKey, currentAccount.ID)
			if upCdKey != "" && (!nextState.Alerting || nextState.RecoveryPending || stateDirty) {
				balCopy := roundedBalance
				nextState.Alerting = true
				nextState.RecoveryPending = false
				nextState.LastBalance = &balCopy
				nextState.Unit = unit
				nextState.ObservedAt = observedAt
				_ = s.persistUpstreamBalanceAlertState(evalCtx, currentAccount, &nextState)
			} else {
				persistDirtyState()
			}
			return
		}

		peerSummary := s.collectUpstreamAlertPeerSummary(evalCtx, currentAccount, upIdentity)
		deliveredAny, deliveryErr := s.deliverUpstreamBalanceAlertWithSummary(evalCtx, currentAccount, cfg, audience, roundedBalance, unit, cooldown, false, peerSummary)
		if deliveredAny {
			s.commitUpstreamBalanceAlertCooldown(evalCtx, cdKey, currentAccount.ID, cooldown)
			if upCdKey != "" {
				s.commitUpstreamBalanceAlertUpstreamKey(evalCtx, upCdKey, currentAccount.ID, cooldown, now)
				s.releaseUpstreamBalanceAlertUpstreamKey(evalCtx, upRecKey, currentAccount.ID)
			}
		}
		s.releaseUpstreamBalanceAlertUpstreamKey(evalCtx, upLeaseKey, currentAccount.ID)

		balCopy := roundedBalance
		nextState.LastBalance = &balCopy
		nextState.Unit = unit
		nextState.ObservedAt = observedAt
		nextState.Alerting = true
		nextState.RecoveryPending = false
		if deliveredAny {
			nextState.LastNotifiedAt = now.UTC().Format(time.RFC3339)
		}
		if deliveryErr != nil {
			nextState.LastError = sanitizeUpstreamBalanceAlertError(deliveryErr.Error())
		} else {
			nextState.LastError = ""
		}

		if err := s.persistUpstreamBalanceAlertState(evalCtx, currentAccount, &nextState); err != nil {
			slog.Warn("upstream_balance_alert_state_persist_failed",
				"account_id", currentAccount.ID, "alerting", nextState.Alerting, "error", err)
		}
		return
	}

	if recover {
		audience, allowed := s.resolveUpstreamBalanceAlertAudience(evalCtx, currentAccount, cfg)
		if !allowed || audience == nil {
			persistDirtyState()
			return
		}

		recKey := upstreamBalanceAlertAccountRedisKey(upstreamBalanceAlertRecoveryKeyPrefix, currentAccount.ID)
		if episode := strings.TrimSpace(nextState.LastNotifiedAt); episode != "" {
			recKey += ":" + episode
		}
		if s.hasUpstreamBalanceAlertCooldown(evalCtx, recKey, currentAccount.ID) ||
			(upRecKey != "" && s.hasUpstreamBalanceAlertUpstreamKey(evalCtx, upRecKey, currentAccount.ID, now)) {
			if nextState.Alerting || nextState.RecoveryPending || stateDirty {
				balCopy := roundedBalance
				nextState.Alerting = false
				nextState.RecoveryPending = false
				if strings.TrimSpace(nextState.LastRecoveredAt) == "" {
					nextState.LastRecoveredAt = now.UTC().Format(time.RFC3339)
				}
				nextState.LastBalance = &balCopy
				nextState.Unit = unit
				nextState.ObservedAt = observedAt
				if err := s.persistUpstreamBalanceAlertState(evalCtx, currentAccount, &nextState); err != nil {
					slog.Warn("upstream_balance_alert_state_persist_failed",
						"account_id", currentAccount.ID, "alerting", nextState.Alerting, "error", err)
				}
			}
			return
		}

		recLeaseKey := upstreamBalanceAlertAccountRedisKey(upstreamBalanceAlertLeaseKeyPrefix, currentAccount.ID) + ":rec"
		if !s.acquireUpstreamBalanceAlertCooldown(evalCtx, recLeaseKey, currentAccount.ID, upstreamBalanceAlertDeliveryLeaseTTL) {
			persistDirtyState()
			return
		}
		upRecLeaseKey := ""
		if upLeaseKey != "" {
			upRecLeaseKey = upLeaseKey + ":rec"
			if !s.acquireUpstreamBalanceAlertUpstreamLease(evalCtx, upRecLeaseKey, currentAccount.ID, upstreamBalanceAlertDeliveryLeaseTTL, now) {
				persistDirtyState()
				return
			}
		}
		if s.hasUpstreamBalanceAlertCooldown(evalCtx, recKey, currentAccount.ID) ||
			(upRecKey != "" && s.hasUpstreamBalanceAlertUpstreamKey(evalCtx, upRecKey, currentAccount.ID, now)) {
			s.releaseUpstreamBalanceAlertUpstreamKey(evalCtx, upRecLeaseKey, currentAccount.ID)
			if upRecKey != "" && (nextState.Alerting || nextState.RecoveryPending || stateDirty) {
				balCopy := roundedBalance
				nextState.Alerting = false
				nextState.RecoveryPending = false
				if strings.TrimSpace(nextState.LastRecoveredAt) == "" {
					nextState.LastRecoveredAt = now.UTC().Format(time.RFC3339)
				}
				nextState.LastBalance = &balCopy
				nextState.Unit = unit
				nextState.ObservedAt = observedAt
				_ = s.persistUpstreamBalanceAlertState(evalCtx, currentAccount, &nextState)
			} else {
				persistDirtyState()
			}
			return
		}

		peerSummary := s.collectUpstreamAlertPeerSummary(evalCtx, currentAccount, upIdentity)
		deliveredAny, deliveryErr := s.deliverUpstreamBalanceAlertWithSummary(evalCtx, currentAccount, cfg, audience, roundedBalance, unit, cooldown, true, peerSummary)
		if deliveredAny {
			s.commitUpstreamBalanceAlertCooldown(evalCtx, recKey, currentAccount.ID, upstreamBalanceAlertRecoveryDedupeTTL)
			if upRecKey != "" {
				recTTL := cooldown
				if recTTL < upstreamBalanceAlertRecoveryDedupeTTL {
					recTTL = upstreamBalanceAlertRecoveryDedupeTTL
				}
				s.commitUpstreamBalanceAlertUpstreamKey(evalCtx, upRecKey, currentAccount.ID, recTTL, now)
			}
		}
		s.releaseUpstreamBalanceAlertUpstreamKey(evalCtx, upRecLeaseKey, currentAccount.ID)

		balCopy := roundedBalance
		nextState.LastBalance = &balCopy
		nextState.Unit = unit
		nextState.ObservedAt = observedAt
		nextState.Alerting = false
		if deliveredAny {
			nextState.RecoveryPending = false
			nextState.LastRecoveredAt = now.UTC().Format(time.RFC3339)
		} else {
			nextState.RecoveryPending = true
		}
		if deliveryErr != nil {
			nextState.LastError = sanitizeUpstreamBalanceAlertError(deliveryErr.Error())
		} else {
			nextState.LastError = ""
		}

		if err := s.persistUpstreamBalanceAlertState(evalCtx, currentAccount, &nextState); err != nil {
			slog.Warn("upstream_balance_alert_state_persist_failed",
				"account_id", currentAccount.ID, "alerting", nextState.Alerting, "error", err)
		}
	}
}

func parseUpstreamBalanceAlertTime(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, trimmed)
}

func (s *UpstreamBillingProbeService) hasUpstreamBalanceAlertCooldown(ctx context.Context, key string, accountID int64) bool {
	if key == "" {
		return false
	}
	cache := s.getCooldownCache()
	if cache != nil {
		if checker, ok := cache.(balanceNotifyCooldownChecker); ok {
			cdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamBalanceAlertCooldownTimeout)
			defer cancel()
			active, err := checker.HasCooldown(cdCtx, key)
			if err == nil && active {
				return true
			}
			if err != nil {
				slog.Warn("upstream_balance_alert_cooldown_check_failed",
					"account_id", accountID, "error", err)
			}
		}
	}
	if guard, _ := s.resolveAlertEmailRateGuard(); guard != nil {
		return guard.HasLocalCooldown(key)
	}
	return false
}

func (s *UpstreamBillingProbeService) acquireUpstreamBalanceAlertCooldown(ctx context.Context, key string, accountID int64, cooldown time.Duration) bool {
	cache := s.getCooldownCache()
	if cache == nil {
		return true
	}
	cdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamBalanceAlertCooldownTimeout)
	defer cancel()
	acquired, _, err := cache.AcquireCooldown(cdCtx, key, cooldown)
	if err != nil {
		slog.Warn("upstream_balance_alert_cooldown_cache_unavailable",
			"account_id", accountID, "error", err)
		return true
	}
	return acquired
}

func (s *UpstreamBillingProbeService) acquireUpstreamBalanceAlertSubsiteRecipientLease(ctx context.Context, leaseKey string, accountID int64, ttl time.Duration) bool {
	if leaseKey == "" || ttl <= 0 {
		return true
	}
	guard, _ := s.resolveAlertEmailRateGuard()
	if guard != nil && !guard.AcquireLocalCooldown(leaseKey, ttl) {
		return false
	}
	cache := s.getCooldownCache()
	if cache != nil {
		cdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamBalanceAlertCooldownTimeout)
		defer cancel()
		acquired, _, err := cache.AcquireCooldown(cdCtx, leaseKey, ttl)
		if err != nil {
			slog.Warn("upstream_balance_alert_subsite_recipient_lease_cache_unavailable",
				"account_id", accountID, "error", err)
			return true
		}
		if !acquired {
			if guard != nil {
				guard.ReleaseLocalCooldown(leaseKey)
			}
			return false
		}
	}
	return true
}

func (s *UpstreamBillingProbeService) releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx context.Context, leaseKey string, accountID int64) {
	if leaseKey == "" {
		return
	}
	if guard, _ := s.resolveAlertEmailRateGuard(); guard != nil {
		guard.ReleaseLocalCooldown(leaseKey)
	}
	cache := s.getCooldownCache()
	if cache == nil {
		return
	}
	if releaser, ok := cache.(balanceNotifyCooldownReleaser); ok {
		cdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamBalanceAlertCooldownTimeout)
		defer cancel()
		if err := releaser.ReleaseCooldown(cdCtx, leaseKey); err != nil {
			slog.Warn("upstream_balance_alert_subsite_recipient_lease_release_failed",
				"account_id", accountID, "error", err)
		}
	}
}

func (s *UpstreamBillingProbeService) commitUpstreamBalanceAlertCooldown(ctx context.Context, key string, accountID int64, cooldown time.Duration) {
	if key == "" || cooldown <= 0 {
		return
	}
	s.acquireUpstreamBalanceAlertCooldown(ctx, key, accountID, cooldown)
	if guard, _ := s.resolveAlertEmailRateGuard(); guard != nil {
		guard.SetLocalCooldown(key, cooldown)
	}
}

// upstreamAlertLocalStore provides a bounded, service-scoped fallback store for
// upstream-level alert cooldowns and leases when Redis/RateGuard is absent or
// temporarily unreachable. Keyed by *UpstreamBillingProbeService so isolated
// service instances in tests never interfere with each other.
var upstreamAlertLocalStore = struct {
	mu      sync.Mutex
	buckets map[*UpstreamBillingProbeService]map[string]time.Time
}{
	buckets: make(map[*UpstreamBillingProbeService]map[string]time.Time),
}

func pruneUpstreamAlertLocalBucketLocked(bucket map[string]time.Time, now time.Time) {
	for k, exp := range bucket {
		if !now.Before(exp) {
			delete(bucket, k)
		}
	}
}

func upstreamAlertLocalBucketLocked(s *UpstreamBillingProbeService, now time.Time, create bool) map[string]time.Time {
	if s == nil {
		return nil
	}
	bucket, ok := upstreamAlertLocalStore.buckets[s]
	if ok {
		pruneUpstreamAlertLocalBucketLocked(bucket, now)
		return bucket
	}
	if !create {
		return nil
	}
	if len(upstreamAlertLocalStore.buckets) >= 256 {
		for svcKey, b := range upstreamAlertLocalStore.buckets {
			pruneUpstreamAlertLocalBucketLocked(b, now)
			if len(b) == 0 {
				delete(upstreamAlertLocalStore.buckets, svcKey)
			}
		}
		for svcKey := range upstreamAlertLocalStore.buckets {
			if len(upstreamAlertLocalStore.buckets) < 256 {
				break
			}
			delete(upstreamAlertLocalStore.buckets, svcKey)
		}
	}
	bucket = make(map[string]time.Time)
	upstreamAlertLocalStore.buckets[s] = bucket
	return bucket
}

func (s *UpstreamBillingProbeService) hasUpstreamBalanceAlertUpstreamKey(ctx context.Context, key string, accountID int64, now time.Time) bool {
	if key == "" {
		return false
	}
	if s.hasUpstreamBalanceAlertCooldown(ctx, key, accountID) {
		return true
	}
	upstreamAlertLocalStore.mu.Lock()
	defer upstreamAlertLocalStore.mu.Unlock()
	bucket := upstreamAlertLocalBucketLocked(s, now, false)
	if bucket == nil {
		return false
	}
	exp, ok := bucket[key]
	return ok && now.Before(exp)
}

func (s *UpstreamBillingProbeService) acquireUpstreamBalanceAlertUpstreamLease(ctx context.Context, leaseKey string, accountID int64, ttl time.Duration, now time.Time) bool {
	if leaseKey == "" || ttl <= 0 {
		return true
	}
	upstreamAlertLocalStore.mu.Lock()
	bucket := upstreamAlertLocalBucketLocked(s, now, true)
	if exp, ok := bucket[leaseKey]; ok && now.Before(exp) {
		upstreamAlertLocalStore.mu.Unlock()
		return false
	}
	if len(bucket) >= defaultUpstreamBalanceSharedCacheMaxEntries {
		for k := range bucket {
			delete(bucket, k)
			break
		}
	}
	bucket[leaseKey] = now.Add(ttl)
	upstreamAlertLocalStore.mu.Unlock()

	if !s.acquireUpstreamBalanceAlertCooldown(ctx, leaseKey, accountID, ttl) {
		upstreamAlertLocalStore.mu.Lock()
		if b := upstreamAlertLocalStore.buckets[s]; b != nil {
			delete(b, leaseKey)
		}
		upstreamAlertLocalStore.mu.Unlock()
		return false
	}
	return true
}

func (s *UpstreamBillingProbeService) commitUpstreamBalanceAlertUpstreamKey(ctx context.Context, key string, accountID int64, ttl time.Duration, now time.Time) {
	if key == "" || ttl <= 0 {
		return
	}
	upstreamAlertLocalStore.mu.Lock()
	bucket := upstreamAlertLocalBucketLocked(s, now, true)
	if len(bucket) >= defaultUpstreamBalanceSharedCacheMaxEntries {
		for k := range bucket {
			delete(bucket, k)
			break
		}
	}
	bucket[key] = now.Add(ttl)
	upstreamAlertLocalStore.mu.Unlock()

	s.commitUpstreamBalanceAlertCooldown(ctx, key, accountID, ttl)
}

func (s *UpstreamBillingProbeService) releaseUpstreamBalanceAlertUpstreamKey(ctx context.Context, key string, accountID int64) {
	if key == "" {
		return
	}
	upstreamAlertLocalStore.mu.Lock()
	if b := upstreamAlertLocalStore.buckets[s]; b != nil {
		delete(b, key)
	}
	upstreamAlertLocalStore.mu.Unlock()

	if guard, _ := s.resolveAlertEmailRateGuard(); guard != nil {
		guard.ReleaseLocalCooldown(key)
	}
	cache := s.getCooldownCache()
	if cache == nil {
		return
	}
	if releaser, ok := cache.(balanceNotifyCooldownReleaser); ok {
		cdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamBalanceAlertCooldownTimeout)
		defer cancel()
		if err := releaser.ReleaseCooldown(cdCtx, key); err != nil {
			slog.Warn("upstream_balance_alert_upstream_key_release_failed",
				"account_id", accountID, "error", err)
		}
	}
}

func (s *UpstreamBillingProbeService) collectUpstreamAlertPeerSummary(
	ctx context.Context,
	account *Account,
	identity upstreamAlertIdentity,
) *upstreamBalanceAlertPeerSummary {
	if s == nil || account == nil || identity.Key == "" || identity.DisplayHost == "" || s.accountRepo == nil {
		return nil
	}
	peerReader, ok := s.accountRepo.(upstreamBalanceAlertPeerReader)
	if !ok {
		return nil
	}
	peerCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	peers, err := peerReader.ListUpstreamAlertPeers(peerCtx, account.SubsiteID, identity.DisplayHost, upstreamBalanceAlertMaxPeerLookup)
	if err != nil || len(peers) == 0 {
		return nil
	}
	matching := make([]Account, 0, len(peers))
	seen := make(map[int64]bool, len(peers)+1)
	seen[account.ID] = true
	for i := range peers {
		p := peers[i]
		if seen[p.ID] {
			continue
		}
		if resolveUpstreamAlertIdentity(&p, nil).Key != identity.Key {
			continue
		}
		seen[p.ID] = true
		matching = append(matching, p)
	}
	if len(matching) == 0 {
		return nil
	}
	sort.Slice(matching, func(i, j int) bool { return matching[i].ID < matching[j].ID })
	names := make([]string, 0, upstreamBalanceAlertMaxPeerSampleNames)
	primaryName := strings.TrimSpace(account.Name)
	if primaryName == "" {
		primaryName = fmt.Sprintf("#%d", account.ID)
	}
	names = append(names, primaryName)
	for _, p := range matching {
		if len(names) >= upstreamBalanceAlertMaxPeerSampleNames {
			break
		}
		n := strings.TrimSpace(p.Name)
		if n == "" {
			n = fmt.Sprintf("#%d", p.ID)
		}
		names = append(names, n)
	}
	return &upstreamBalanceAlertPeerSummary{
		UpstreamHost:  identity.DisplayHost,
		AffectedCount: 1 + len(matching),
		SampleNames:   names,
	}
}

func formatUpstreamAlertPeerNames(summary *upstreamBalanceAlertPeerSummary) string {
	if summary == nil || len(summary.SampleNames) == 0 {
		return ""
	}
	joined := strings.Join(summary.SampleNames, "、")
	if summary.AffectedCount > len(summary.SampleNames) {
		joined += " 等"
	}
	return joined
}

func (s *UpstreamBillingProbeService) persistUpstreamBalanceAlertState(
	ctx context.Context,
	account *Account,
	state *UpstreamBalanceAlertState,
) error {
	if s == nil || s.accountRepo == nil || account == nil || state == nil {
		return nil
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if writer, ok := s.accountRepo.(upstreamBalanceAlertStateWriter); ok {
		return writer.UpdateUpstreamBalanceAlertState(persistCtx, account, state)
	}
	return s.accountRepo.UpdateExtra(persistCtx, account.ID, map[string]any{
		UpstreamBalanceAlertStateExtraKey: state.toExtraMap(),
	})
}

type upstreamBalanceAlertBarkStatusChecker interface {
	BarkReadyForUser(ctx context.Context, userID int64) bool
	BarkReadyForAdmins(ctx context.Context) bool
}

type upstreamBalanceAlertBarkPusher interface {
	PushBarkToUser(ctx context.Context, userID int64, title, body, group string) error
}

func formatUpstreamBalanceAlertAmount(amount float64, unit string) string {
	formatted := strconv.FormatFloat(roundUpstreamBalanceAlertValue(amount), 'f', -1, 64)
	trimmedUnit := strings.TrimSpace(unit)
	switch strings.ToUpper(trimmedUnit) {
	case "", "USD":
		return "$" + formatted
	case "CNY", "RMB":
		return "¥" + formatted
	default:
		return formatted + " " + trimmedUnit
	}
}

func (s *UpstreamBillingProbeService) deliverUpstreamBalanceAlert(
	ctx context.Context,
	account *Account,
	cfg UpstreamBalanceAlertConfig,
	audience *upstreamBalanceAlertAudience,
	balance float64,
	unit string,
	cooldown time.Duration,
	recovered bool,
) (bool, error) {
	return s.deliverUpstreamBalanceAlertWithSummary(ctx, account, cfg, audience, balance, unit, cooldown, recovered, nil)
}

func (s *UpstreamBillingProbeService) deliverUpstreamBalanceAlertWithSummary(
	ctx context.Context,
	account *Account,
	cfg UpstreamBalanceAlertConfig,
	audience *upstreamBalanceAlertAudience,
	balance float64,
	unit string,
	cooldown time.Duration,
	recovered bool,
	peerSummary *upstreamBalanceAlertPeerSummary,
) (bool, error) {
	thresholdVal := 0.0
	if cfg.Threshold != nil {
		thresholdVal = *cfg.Threshold
	}
	balanceText := formatUpstreamBalanceAlertAmount(balance, unit)
	thresholdText := formatUpstreamBalanceAlertAmount(thresholdVal, unit)
	accountName := strings.TrimSpace(account.Name)
	if accountName == "" {
		accountName = fmt.Sprintf("#%d", account.ID)
	}

	var (
		deliveredAny bool
		errs         []string
	)

	if cfg.NotifyBark {
		push := s.getPushNotifier()
		if push != nil {
			barkReady := true
			if checker, ok := push.(upstreamBalanceAlertBarkStatusChecker); ok {
				if audience.isSubsite {
					barkReady = checker.BarkReadyForUser(ctx, audience.barkOwnerUserID)
				} else {
					barkReady = checker.BarkReadyForAdmins(ctx)
				}
			}
			if barkReady {
				title, body := buildUpstreamBalanceAlertPushMessageWithSummary(account, accountName, balanceText, thresholdText, recovered, peerSummary)
				var pushErr error
				if audience.isSubsite {
					if barkOnly, ok := push.(upstreamBalanceAlertBarkPusher); ok {
						pushErr = barkOnly.PushBarkToUser(ctx, audience.barkOwnerUserID, title, body, upstreamBalanceAlertPushGroup)
					} else {
						pushErr = push.PushToUser(ctx, audience.barkOwnerUserID, title, body, upstreamBalanceAlertPushGroup)
					}
				} else {
					pushErr = push.PushToAdmins(ctx, title, body, upstreamBalanceAlertPushGroup)
				}
				if pushErr != nil {
					errs = append(errs, "bark: "+pushErr.Error())
					slog.Warn("upstream_balance_alert_bark_failed",
						"account_id", account.ID, "is_subsite", audience.isSubsite, "subsite_id", audience.subsiteID, "recovered", recovered, "error", pushErr)
				} else {
					deliveredAny = true
				}
			}
		}
	}

	if cfg.NotifyEmail {
		sender := s.getEmailSender()
		if sender != nil && len(audience.emailRecipients) > 0 {
			subject, htmlBody := buildUpstreamBalanceAlertEmailWithSummary(audience.brandName, account, accountName, balanceText, thresholdText, recovered, peerSummary)
			sendCtx := WithoutSubsiteTenant(ctx)
			if audience.isSubsite && audience.subsiteTenant != nil {
				sendCtx = WithSubsiteTenant(ctx, audience.subsiteTenant)
			}
			guard, guardCache := s.resolveAlertEmailRateGuard()
			emailSvc, isEmailService := sender.(*email.EmailService)
			for _, rawTo := range audience.emailRecipients {
				normalizedTo, parseErr := parseUpstreamBalanceAlertEmail(rawTo)
				if parseErr != nil {
					continue
				}
				if email.IsUnroutableSyntheticEmailDomain(normalizedTo) {
					slog.Info("upstream_balance_alert_email_synthetic_domain_dropped",
						"account_id", account.ID, "is_subsite", audience.isSubsite, "subsite_id", audience.subsiteID, "recipient_hash", notificationEmailHash(normalizedTo))
					continue
				}
				var (
					subRcptKey      string
					subRcptLeaseKey string
				)
				if audience.isSubsite && audience.subsiteID > 0 && !recovered {
					subRcptKey = upstreamBalanceAlertSubsiteRecipientCooldownKey(audience.subsiteID, normalizedTo)
					if s.hasUpstreamBalanceAlertCooldown(ctx, subRcptKey, account.ID) {
						slog.Info("upstream_balance_alert_subsite_recipient_cooldown",
							"account_id", account.ID, "subsite_id", audience.subsiteID, "recipient_hash", notificationEmailHash(normalizedTo))
						continue
					}
					subRcptLeaseKey = upstreamBalanceAlertSubsiteRecipientLeaseKey(audience.subsiteID, normalizedTo)
					if !s.acquireUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID, upstreamBalanceAlertDeliveryLeaseTTL) {
						slog.Info("upstream_balance_alert_subsite_recipient_lease_busy",
							"account_id", account.ID, "subsite_id", audience.subsiteID, "recipient_hash", notificationEmailHash(normalizedTo))
						continue
					}
					if s.hasUpstreamBalanceAlertCooldown(ctx, subRcptKey, account.ID) {
						s.releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID)
						slog.Info("upstream_balance_alert_subsite_recipient_cooldown",
							"account_id", account.ID, "subsite_id", audience.subsiteID, "recipient_hash", notificationEmailHash(normalizedTo))
						continue
					}
				}
				if guard != nil {
					// Check subsite-level quota BEFORE per-recipient/global quota so an
					// exhausted subsite can never drain third-party recipients' global allowance.
					if audience.isSubsite && audience.subsiteID > 0 {
						if allowed, reason := guard.AllowSubsiteQuota(
							ctx,
							guardCache,
							NotificationEmailEventUpstreamBalanceAlert,
							audience.subsiteID,
							email.EmailGuardSubsiteAlertHourlyCap,
							email.EmailGuardSubsiteAlertDailyCap,
						); !allowed {
							s.releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID)
							slog.Info("upstream_balance_alert_subsite_quota_limited",
								"account_id", account.ID, "subsite_id", audience.subsiteID, "recipient_hash", notificationEmailHash(normalizedTo), "reason", reason)
							continue
						}
					}
					guardInput := email.NotificationSendInput{
						Event:          NotificationEmailEventUpstreamBalanceAlert,
						RecipientEmail: normalizedTo,
						SourceID:       strconv.FormatInt(account.ID, 10),
					}
					if allowed, reason := guard.Allow(ctx, guardCache, guardInput); !allowed {
						s.releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID)
						slog.Info("upstream_balance_alert_email_rate_limited",
							"account_id", account.ID, "is_subsite", audience.isSubsite, "subsite_id", audience.subsiteID, "recipient_hash", notificationEmailHash(normalizedTo), "reason", reason)
						continue
					}
				}

				var sendErr error
				if audience.isSubsite && audience.usingCustomEmails {
					// Defense-in-depth against TOCTOU and stale local SMTP cache when Redis
					// version checks are unavailable: custom_emails must read authoritative
					// SMTP config and NEVER fall back to platform SMTP.
					reader := s.resolveSubsiteSecurityReader()
					if isEmailService && emailSvc != nil {
						if reader == nil {
							s.releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID)
							slog.Warn("upstream_balance_alert_subsite_custom_smtp_unavailable",
								"account_id", account.ID, "subsite_id", audience.subsiteID)
							continue
						}
						mode, subCfg, adminDisabled, cfgErr := readAuthoritativeSubsiteSMTPConfig(sendCtx, reader, audience.subsiteID)
						if cfgErr != nil || adminDisabled || mode != SubsiteSMTPModeCustom || !subCfg.IsConfigured() {
							s.releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID)
							slog.Warn("upstream_balance_alert_subsite_custom_smtp_revoked",
								"account_id", account.ID, "subsite_id", audience.subsiteID, "error", cfgErr)
							continue
						}
						sendErr = emailSvc.SendEmailWithConfigContext(sendCtx, applySubsiteSMTPFromName(sendCtx, subCfg, false), normalizedTo, subject, htmlBody)
					} else {
						if !subsiteHasActiveCustomSMTP(sendCtx, reader, audience.subsiteID) {
							s.releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID)
							slog.Warn("upstream_balance_alert_subsite_custom_smtp_revoked",
								"account_id", account.ID, "subsite_id", audience.subsiteID)
							continue
						}
						sendErr = sender.SendEmail(sendCtx, normalizedTo, subject, htmlBody)
					}
				} else if audience.isSubsite && isEmailService && emailSvc != nil {
					sendErr = s.sendSubsiteOwnerAlertEmail(sendCtx, emailSvc, audience.subsiteID, normalizedTo, subject, htmlBody)
				} else {
					sendErr = sender.SendEmail(sendCtx, normalizedTo, subject, htmlBody)
				}

				if sendErr != nil {
					s.releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID)
					errs = append(errs, "email: "+sendErr.Error())
					slog.Error("upstream_balance_alert_email_failed",
						"account_id", account.ID, "is_subsite", audience.isSubsite, "subsite_id", audience.subsiteID, "recipient_hash", notificationEmailHash(normalizedTo), "recovered", recovered, "error", sendErr)
				} else {
					deliveredAny = true
					if subRcptKey != "" {
						s.commitUpstreamBalanceAlertCooldown(ctx, subRcptKey, account.ID, cooldown)
					}
					s.releaseUpstreamBalanceAlertSubsiteRecipientLease(ctx, subRcptLeaseKey, account.ID)
				}
			}
		} else if len(audience.emailRecipients) == 0 {
			slog.Info("upstream_balance_alert_no_email_recipients",
				"account_id", account.ID, "is_subsite", audience.isSubsite, "subsite_id", audience.subsiteID)
		}
	}

	if len(errs) > 0 {
		return deliveredAny, errors.New(strings.Join(errs, "; "))
	}
	return deliveredAny, nil
}

func buildUpstreamBalanceAlertPushMessage(
	account *Account,
	accountName, balanceText, thresholdText string,
	recovered bool,
) (string, string) {
	return buildUpstreamBalanceAlertPushMessageWithSummary(account, accountName, balanceText, thresholdText, recovered, nil)
}

func buildUpstreamBalanceAlertPushMessageWithSummary(
	account *Account,
	accountName, balanceText, thresholdText string,
	recovered bool,
	peerSummary *upstreamBalanceAlertPeerSummary,
) (string, string) {
	suffix := ""
	if peerSummary != nil && peerSummary.AffectedCount > 1 {
		names := formatUpstreamAlertPeerNames(peerSummary)
		if peerSummary.UpstreamHost != "" {
			suffix = fmt.Sprintf("（上游 %s 共 %d 个账号：%s）", peerSummary.UpstreamHost, peerSummary.AffectedCount, names)
		} else {
			suffix = fmt.Sprintf("（同上游共 %d 个账号：%s）", peerSummary.AffectedCount, names)
		}
	}
	if recovered {
		return "上游余额已恢复", fmt.Sprintf(
			"账号「%s」(#%d · %s) 当前余额 %s，已恢复至提醒阈值 %s 以上%s",
			accountName, account.ID, account.Platform, balanceText, thresholdText, suffix,
		)
	}
	return "上游余额不足提醒", fmt.Sprintf(
		"账号「%s」(#%d · %s) 当前余额 %s，低于提醒阈值 %s，请及时充值%s",
		accountName, account.ID, account.Platform, balanceText, thresholdText, suffix,
	)
}

func buildUpstreamBalanceAlertEmail(
	brandName string,
	account *Account,
	accountName, balanceText, thresholdText string,
	recovered bool,
) (string, string) {
	return buildUpstreamBalanceAlertEmailWithSummary(brandName, account, accountName, balanceText, thresholdText, recovered, nil)
}

func buildUpstreamBalanceAlertEmailWithSummary(
	brandName string,
	account *Account,
	accountName, balanceText, thresholdText string,
	recovered bool,
	peerSummary *upstreamBalanceAlertPeerSummary,
) (string, string) {
	safeBrandHeader := sanitizeEmailHeader(brandName)
	safeAccountHeader := sanitizeEmailHeader(accountName)
	escapedBrand := html.EscapeString(brandName)
	escapedAccount := html.EscapeString(accountName)
	escapedPlatform := html.EscapeString(account.Platform)
	escapedBalance := html.EscapeString(balanceText)
	escapedThreshold := html.EscapeString(thresholdText)

	upstreamRow := ""
	if peerSummary != nil && peerSummary.AffectedCount > 1 {
		label := fmt.Sprintf("共 %d 个账号：%s", peerSummary.AffectedCount, formatUpstreamAlertPeerNames(peerSummary))
		if peerSummary.UpstreamHost != "" {
			label = fmt.Sprintf("%s（%s）", peerSummary.UpstreamHost, label)
		}
		upstreamRow = fmt.Sprintf(
			"\n            <div class=\"metric\"><span class=\"metric-label\">影响上游 / Affected Upstream</span><span class=\"metric-value\">%s</span></div>",
			html.EscapeString(label),
		)
	}

	if recovered {
		subject := fmt.Sprintf("[%s] 上游账号余额已恢复 / Upstream Balance Recovered - %s", safeBrandHeader, safeAccountHeader)
		body := fmt.Sprintf(upstreamBalanceRecoveredEmailTemplate,
			escapedBrand,
			account.ID,
			escapedAccount,
			escapedPlatform,
			escapedBalance,
			escapedThreshold,
		)
		if upstreamRow != "" {
			body = strings.Replace(body,
				`<div class="metric"><span class="metric-label">当前余额 / Current Balance</span>`,
				upstreamRow+"\n            "+`<div class="metric"><span class="metric-label">当前余额 / Current Balance</span>`,
				1,
			)
		}
		return subject, body
	}

	subject := fmt.Sprintf("[%s] 上游账号余额不足提醒 / Upstream Low Balance Alert - %s", safeBrandHeader, safeAccountHeader)
	body := fmt.Sprintf(upstreamBalanceLowEmailTemplate,
		escapedBrand,
		account.ID,
		escapedAccount,
		escapedPlatform,
		escapedBalance,
		escapedThreshold,
	)
	if upstreamRow != "" {
		body = strings.Replace(body,
			`<div class="metric"><span class="metric-label">当前余额 / Current Balance</span>`,
			upstreamRow+"\n            "+`<div class="metric"><span class="metric-label">当前余额 / Current Balance</span>`,
			1,
		)
	}
	return subject, body
}

const upstreamBalanceLowEmailTemplate = `<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; background-color: #f5f5f5; margin: 0; padding: 20px; }
        .container { max-width: 600px; margin: 0 auto; background-color: #fff; border-radius: 8px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.08); }
        .header { background: linear-gradient(135deg, #f59e0b 0%%, #d97706 100%%); color: white; padding: 28px; text-align: center; }
        .header h1 { margin: 0; font-size: 22px; }
        .content { padding: 32px 28px; }
        .title { font-size: 18px; color: #1f2937; text-align: center; margin: 0 0 20px; font-weight: 600; }
        .metric { display: flex; justify-content: space-between; padding: 11px 0; border-bottom: 1px solid #eee; font-size: 14px; }
        .metric-label { color: #6b7280; }
        .metric-value { font-weight: 600; color: #111827; }
        .metric-value.danger { color: #dc2626; }
        .info { color: #4b5563; font-size: 14px; line-height: 1.6; margin-top: 20px; text-align: center; }
        .footer { background-color: #f9fafb; padding: 16px; text-align: center; color: #9ca3af; font-size: 12px; }
    </style>
</head>
<body>
    <div class="container">
        <div class="header"><h1>%s</h1></div>
        <div class="content">
            <p class="title">上游账号余额不足提醒 / Upstream Low Balance Alert</p>
            <div class="metric"><span class="metric-label">账号 ID / Account ID</span><span class="metric-value">#%d</span></div>
            <div class="metric"><span class="metric-label">账号名称 / Account</span><span class="metric-value">%s</span></div>
            <div class="metric"><span class="metric-label">平台 / Platform</span><span class="metric-value">%s</span></div>
            <div class="metric"><span class="metric-label">当前余额 / Current Balance</span><span class="metric-value danger">%s</span></div>
            <div class="metric"><span class="metric-label">提醒阈值 / Alert Threshold</span><span class="metric-value">%s</span></div>
            <div class="info">
                <p>检测到该上游账号余额已低于自定义提醒阈值，请及时充值以免影响服务。</p>
                <p>The upstream account balance has dropped below your configured alert threshold. Please top up in time.</p>
            </div>
        </div>
        <div class="footer"><p>此邮件由系统自动发送，请勿回复。</p></div>
    </div>
</body>
</html>`

const upstreamBalanceRecoveredEmailTemplate = `<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; background-color: #f5f5f5; margin: 0; padding: 20px; }
        .container { max-width: 600px; margin: 0 auto; background-color: #fff; border-radius: 8px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.08); }
        .header { background: linear-gradient(135deg, #10b981 0%%, #059669 100%%); color: white; padding: 28px; text-align: center; }
        .header h1 { margin: 0; font-size: 22px; }
        .content { padding: 32px 28px; }
        .title { font-size: 18px; color: #1f2937; text-align: center; margin: 0 0 20px; font-weight: 600; }
        .metric { display: flex; justify-content: space-between; padding: 11px 0; border-bottom: 1px solid #eee; font-size: 14px; }
        .metric-label { color: #6b7280; }
        .metric-value { font-weight: 600; color: #111827; }
        .metric-value.ok { color: #059669; }
        .info { color: #4b5563; font-size: 14px; line-height: 1.6; margin-top: 20px; text-align: center; }
        .footer { background-color: #f9fafb; padding: 16px; text-align: center; color: #9ca3af; font-size: 12px; }
    </style>
</head>
<body>
    <div class="container">
        <div class="header"><h1>%s</h1></div>
        <div class="content">
            <p class="title">上游账号余额已恢复 / Upstream Balance Recovered</p>
            <div class="metric"><span class="metric-label">账号 ID / Account ID</span><span class="metric-value">#%d</span></div>
            <div class="metric"><span class="metric-label">账号名称 / Account</span><span class="metric-value">%s</span></div>
            <div class="metric"><span class="metric-label">平台 / Platform</span><span class="metric-value">%s</span></div>
            <div class="metric"><span class="metric-label">当前余额 / Current Balance</span><span class="metric-value ok">%s</span></div>
            <div class="metric"><span class="metric-label">提醒阈值 / Alert Threshold</span><span class="metric-value">%s</span></div>
            <div class="info">
                <p>该上游账号余额已恢复至提醒阈值以上，告警状态已自动解除。</p>
                <p>The upstream account balance has recovered above your alert threshold.</p>
            </div>
        </div>
        <div class="footer"><p>此邮件由系统自动发送，请勿回复。</p></div>
    </div>
</body>
</html>`
