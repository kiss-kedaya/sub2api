package service

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

const (
	// UpstreamRateGuardExtraKey stores the opt-in per-account rate-guard config
	// in accounts.extra (default OFF so existing accounts are unchanged).
	UpstreamRateGuardExtraKey = "upstream_rate_guard"

	// UpstreamRateGuardPauseExtraKey is the server-owned runtime marker recorded
	// when the rate guard automatically stops scheduling an account (#877).
	UpstreamRateGuardPauseExtraKey = accounttimer.RateGuardPauseExtraKey

	UpstreamRateGuardModeSellingPrice = "selling_price"
	UpstreamRateGuardModeCustom       = "custom"
	UpstreamRateGuardModeBoth         = "both"

	UpstreamRateGuardReasonSellingPrice = "exceeded_selling_price"
	UpstreamRateGuardReasonCustom       = "exceeded_custom_threshold"

	UpstreamRateGuardSourceProbe       = "upstream_probe"
	UpstreamRateGuardSourceAccountRate = "account_rate_multiplier"

	upstreamRateGuardMaxThreshold  = 1000.0
	upstreamRateGuardCycleLimit    = 100
	upstreamRateGuardMaxPerCycle   = 1000
	upstreamRateGuardGroupFanout   = 200
	upstreamRateGuardRatePrecision = 10000.0
)

var errUpstreamRateGuardInvalid = infraerrors.BadRequest(
	"UPSTREAM_RATE_GUARD_INVALID",
	"upstream_rate_guard must be an object {enabled: bool, mode: \"selling_price\"|\"custom\"|\"both\", max_rate_multiplier?: 0-1000, auto_resume?: bool}",
)

// UpstreamRateGuardConfig is the administrator-owned per-account configuration
// persisted in accounts.extra.upstream_rate_guard.
type UpstreamRateGuardConfig struct {
	Enabled           bool     `json:"enabled"`
	Mode              string   `json:"mode"`
	MaxRateMultiplier *float64 `json:"max_rate_multiplier,omitempty"`
	AutoResume        bool     `json:"auto_resume"`
}

// UpstreamRateGuardPause is the server-owned runtime pause record persisted in
// accounts.extra.upstream_rate_guard_pause and surfaced in the admin UI.
type UpstreamRateGuardPause struct {
	At           string  `json:"at,omitempty"`
	Reason       string  `json:"reason"`
	UpstreamRate float64 `json:"upstream_rate"`
	RateSource   string  `json:"rate_source,omitempty"`
	Threshold    float64 `json:"threshold"`
	GroupID      *int64  `json:"group_id,omitempty"`
	GroupName    string  `json:"group_name,omitempty"`
}

// UpstreamRateGuardEvaluation is the pure verdict for one account at a moment in time.
type UpstreamRateGuardEvaluation struct {
	Violated     bool
	Reason       string
	UpstreamRate float64
	RateSource   string
	Threshold    float64
	GroupID      *int64
	GroupName    string
}

func (e UpstreamRateGuardEvaluation) toPauseMap(now time.Time) map[string]any {
	out := map[string]any{
		"at":            now.UTC().Format(time.RFC3339),
		"reason":        e.Reason,
		"upstream_rate": roundRateGuardValue(e.UpstreamRate),
		"rate_source":   e.RateSource,
		"threshold":     roundRateGuardValue(e.Threshold),
	}
	if e.GroupID != nil && *e.GroupID > 0 {
		out["group_id"] = *e.GroupID
	}
	if strings.TrimSpace(e.GroupName) != "" {
		out["group_name"] = strings.TrimSpace(e.GroupName)
	}
	return out
}

func roundRateGuardValue(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*upstreamRateGuardRatePrecision) / upstreamRateGuardRatePrecision
}

// ValidateUpstreamRateGuardExtra validates and normalizes accounts.extra.upstream_rate_guard
// in place. A nil value normalizes to an explicit disabled guard so UpdateAccount,
// UpdateAccountExtra, and BulkUpdateAccounts all persist disablement and release
// any active rate-guard pause instead of being silently ignored or restored by
// preserveManagedAccountExtra; an absent key is a no-op.
func ValidateUpstreamRateGuardExtra(extra map[string]any) error {
	if extra == nil {
		return nil
	}
	raw, exists := extra[UpstreamRateGuardExtraKey]
	if !exists {
		return nil
	}
	if raw == nil {
		extra[UpstreamRateGuardExtraKey] = map[string]any{
			"enabled":     false,
			"mode":        UpstreamRateGuardModeSellingPrice,
			"auto_resume": true,
		}
		return nil
	}
	config, ok := raw.(map[string]any)
	if !ok {
		return errUpstreamRateGuardInvalid
	}

	enabled := false
	if value, present := config["enabled"]; present && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return errUpstreamRateGuardInvalid
		}
		enabled = flag
	}

	mode := UpstreamRateGuardModeSellingPrice
	if value, present := config["mode"]; present && value != nil {
		text, isString := value.(string)
		if !isString {
			return errUpstreamRateGuardInvalid
		}
		text = strings.TrimSpace(text)
		switch text {
		case UpstreamRateGuardModeSellingPrice, UpstreamRateGuardModeCustom, UpstreamRateGuardModeBoth:
			mode = text
		default:
			return errUpstreamRateGuardInvalid
		}
	}

	autoResume := true
	if value, present := config["auto_resume"]; present && value != nil {
		flag, isBool := value.(bool)
		if !isBool {
			return errUpstreamRateGuardInvalid
		}
		autoResume = flag
	}

	var maxRate *float64
	if value, present := config["max_rate_multiplier"]; present && value != nil {
		parsed, valid := rateGuardFloat(value)
		if !valid || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > upstreamRateGuardMaxThreshold {
			return errUpstreamRateGuardInvalid
		}
		rounded := roundRateGuardValue(parsed)
		maxRate = &rounded
	}

	if enabled && (mode == UpstreamRateGuardModeCustom || mode == UpstreamRateGuardModeBoth) && maxRate == nil {
		return infraerrors.BadRequest(
			"UPSTREAM_RATE_GUARD_THRESHOLD_REQUIRED",
			"max_rate_multiplier is required when upstream_rate_guard mode is custom or both",
		)
	}

	normalized := map[string]any{
		"enabled":     enabled,
		"mode":        mode,
		"auto_resume": autoResume,
	}
	if maxRate != nil {
		normalized["max_rate_multiplier"] = *maxRate
	}
	extra[UpstreamRateGuardExtraKey] = normalized
	return nil
}

// UpstreamRateGuardConfigFromExtra decodes the stored config with safe defaults.
// ok=false means the account has no valid guard config (treated as disabled).
func UpstreamRateGuardConfigFromExtra(extra map[string]any) (UpstreamRateGuardConfig, bool) {
	cfg := UpstreamRateGuardConfig{
		Mode:       UpstreamRateGuardModeSellingPrice,
		AutoResume: true,
	}
	if extra == nil {
		return cfg, false
	}
	raw, exists := extra[UpstreamRateGuardExtraKey]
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
	if value, isString := config["mode"].(string); isString {
		switch strings.TrimSpace(value) {
		case UpstreamRateGuardModeSellingPrice, UpstreamRateGuardModeCustom, UpstreamRateGuardModeBoth:
			cfg.Mode = strings.TrimSpace(value)
		}
	}
	if value, isBool := config["auto_resume"].(bool); isBool {
		cfg.AutoResume = value
	}
	if value, present := config["max_rate_multiplier"]; present && value != nil {
		if parsed, valid := rateGuardFloat(value); valid && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed >= 0 {
			rounded := roundRateGuardValue(parsed)
			cfg.MaxRateMultiplier = &rounded
		}
	}
	return cfg, true
}

// UpstreamRateGuardPauseFromExtra decodes the server-owned pause marker if present.
func UpstreamRateGuardPauseFromExtra(extra map[string]any) *UpstreamRateGuardPause {
	if extra == nil {
		return nil
	}
	raw, ok := extra[UpstreamRateGuardPauseExtraKey].(map[string]any)
	if !ok {
		return nil
	}
	pause := &UpstreamRateGuardPause{}
	pause.At, _ = raw["at"].(string)
	pause.Reason, _ = raw["reason"].(string)
	pause.RateSource, _ = raw["rate_source"].(string)
	pause.GroupName, _ = raw["group_name"].(string)
	if v, ok := rateGuardFloat(raw["upstream_rate"]); ok {
		pause.UpstreamRate = v
	}
	if v, ok := rateGuardFloat(raw["threshold"]); ok {
		pause.Threshold = v
	}
	if v, ok := rateGuardInt64(raw["group_id"]); ok && v > 0 {
		pause.GroupID = &v
	}
	return pause
}

// ResolveAccountUpstreamRateForGuard returns the account's current upstream rate
// multiplier for rate-guard evaluation.
//
// When upstream billing probe is not explicitly disabled and carries a valid
// /v1/sub2api/billing snapshot, upstreamBillingRateAt(data, now) is preferred
// because it reflects both live upstream rate changes (even when rate sync is
// off or rejected for an anomaly spike) and upstream peak multipliers at now.
// Otherwise it falls back to account.BillingRateMultiplier().
func ResolveAccountUpstreamRateForGuard(account *Account, now time.Time) (float64, string, bool) {
	if account == nil {
		return 0, "", false
	}
	probeExplicitlyOff := false
	if account.Extra != nil {
		if enabled, ok := account.Extra[UpstreamBillingProbeEnabledExtraKey].(bool); ok && !enabled {
			probeExplicitlyOff = true
		}
	}
	if !probeExplicitlyOff {
		if snapshot := decodeUpstreamBillingProbeSnapshot(account.Extra); snapshot != nil &&
			(snapshot.Status == UpstreamBillingProbeStatusOK || snapshot.Status == UpstreamBillingProbeStatusFailed) &&
			snapshot.Data != nil &&
			snapshot.ReceivedAt != nil && !snapshot.ReceivedAt.IsZero() {
			receivedAt := *snapshot.ReceivedAt
			freshUntil := snapshot.FreshUntil
			if freshUntil == nil && snapshot.Status == UpstreamBillingProbeStatusOK {
				interval := snapshot.NextProbeAt.Sub(receivedAt)
				if interval > 0 {
					freshUntil = probeTimePtr(receivedAt.Add(2 * interval))
				}
			}
			if freshUntil != nil && freshUntil.After(receivedAt) && !now.Before(receivedAt) && !now.After(*freshUntil) {
				if probedRate, ok := upstreamBillingRateAt(snapshot.Data, now); ok {
					return probedRate, UpstreamRateGuardSourceProbe, true
				}
			}
		}
	}
	if account.RateMultiplier != nil {
		rate := *account.RateMultiplier
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
			return 0, "", false
		}
		return rate, UpstreamRateGuardSourceAccountRate, true
	}
	return 1.0, UpstreamRateGuardSourceAccountRate, true
}

// EvaluateUpstreamRateGuard evaluates whether account's upstream rate exceeds
// its configured selling-price and/or custom threshold at now.
func EvaluateUpstreamRateGuard(account *Account, groups []*Group, now time.Time) UpstreamRateGuardEvaluation {
	if account == nil {
		return UpstreamRateGuardEvaluation{}
	}
	cfg, ok := UpstreamRateGuardConfigFromExtra(account.Extra)
	if !ok || !cfg.Enabled {
		return UpstreamRateGuardEvaluation{}
	}
	upstreamRate, rateSource, ok := ResolveAccountUpstreamRateForGuard(account, now)
	if !ok {
		return UpstreamRateGuardEvaluation{}
	}

	var (
		hasSelling     bool
		minSellingRate float64
		minGroup       *Group
	)
	for _, g := range groups {
		if g == nil || g.Status != StatusActive {
			continue
		}
		if math.IsNaN(g.RateMultiplier) || math.IsInf(g.RateMultiplier, 0) || g.RateMultiplier < 0 {
			continue
		}
		selling := g.RateMultiplier * g.PeakMultiplierAt(now)
		if math.IsNaN(selling) || math.IsInf(selling, 0) || selling < 0 {
			continue
		}
		if !hasSelling || selling < minSellingRate || (selling == minSellingRate && minGroup != nil && g.ID < minGroup.ID) {
			hasSelling = true
			minSellingRate = selling
			minGroup = g
		}
	}

	eval := UpstreamRateGuardEvaluation{
		UpstreamRate: upstreamRate,
		RateSource:   rateSource,
	}

	checkSelling := func() bool {
		if !hasSelling {
			return false
		}
		if profitControlOverThreshold(upstreamRate, minSellingRate) {
			eval.Violated = true
			eval.Reason = UpstreamRateGuardReasonSellingPrice
			eval.Threshold = minSellingRate
			if minGroup != nil {
				gid := minGroup.ID
				eval.GroupID = &gid
				eval.GroupName = minGroup.Name
			}
			return true
		}
		return false
	}

	checkCustom := func() bool {
		if cfg.MaxRateMultiplier == nil {
			return false
		}
		if profitControlOverThreshold(upstreamRate, *cfg.MaxRateMultiplier) {
			eval.Violated = true
			eval.Reason = UpstreamRateGuardReasonCustom
			eval.Threshold = *cfg.MaxRateMultiplier
			return true
		}
		return false
	}

	switch cfg.Mode {
	case UpstreamRateGuardModeSellingPrice:
		checkSelling()
	case UpstreamRateGuardModeCustom:
		checkCustom()
	case UpstreamRateGuardModeBoth:
		hasCustom := cfg.MaxRateMultiplier != nil
		switch {
		case hasSelling && hasCustom:
			if *cfg.MaxRateMultiplier <= minSellingRate {
				if !checkCustom() {
					checkSelling()
				}
			} else {
				if !checkSelling() {
					checkCustom()
				}
			}
		case hasSelling:
			checkSelling()
		case hasCustom:
			checkCustom()
		}
	}
	return eval
}

type upstreamRateGuardRepository interface {
	ApplyUpstreamRateGuardPause(ctx context.Context, accountID int64, pause map[string]any, expectedUpdatedAt time.Time) (bool, error)
	ClearUpstreamRateGuardPause(ctx context.Context, accountID int64, autoResume bool, expectedUpdatedAt time.Time, expectedGroupUpdatedAts map[int64]time.Time) (bool, error)
}

type upstreamRateGuardLister interface {
	ListUpstreamRateGuardAccounts(ctx context.Context, afterID int64, limit int) ([]Account, error)
}

type upstreamRateGuardGroupLister interface {
	ListUpstreamRateGuardAccountIDsByGroupID(ctx context.Context, groupID int64, afterID int64, limit int) ([]int64, error)
}

// evaluateAndApplyAccountUpstreamRateGuard loads fresh state for accountID,
// evaluates its upstream rate guard, and atomically applies or clears the
// server-owned pause marker.
func evaluateAndApplyAccountUpstreamRateGuard(
	ctx context.Context,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	accountID int64,
	now time.Time,
) {
	if accountRepo == nil || accountID <= 0 {
		return
	}
	guardRepo, ok := accountRepo.(upstreamRateGuardRepository)
	if !ok {
		return
	}
	account, err := accountRepo.GetByID(ctx, accountID)
	if err != nil || account == nil || !account.IsActive() {
		return
	}
	evaluateAndApplyLoadedAccountUpstreamRateGuard(ctx, accountRepo, guardRepo, groupRepo, account, now, true)
}

func hasAutomatedPauseOwnershipForRateGuard(extra map[string]any) bool {
	if extra == nil {
		return false
	}
	if accounttimer.HasRateGuardPause(extra) {
		return true
	}
	if accounttimer.HasBalancePause(extra) {
		return true
	}
	if m, ok := extra["chanshui_quality_pauses"].(map[string]any); ok && len(m) > 0 {
		return true
	}
	if m, ok := extra["local_reasoning_quality_pauses"].(map[string]any); ok && len(m) > 0 {
		return true
	}
	if m, ok := extra["oauth_admission_pause"].(map[string]any); ok {
		if token, ok := m["token"].(string); ok && strings.TrimSpace(token) != "" {
			return true
		}
	}
	return false
}

func evaluateAndApplyLoadedAccountUpstreamRateGuard(
	ctx context.Context,
	accountRepo AccountRepository,
	guardRepo upstreamRateGuardRepository,
	groupRepo GroupRepository,
	account *Account,
	now time.Time,
	retryOnStale bool,
) {
	if guardRepo == nil || account == nil || !account.IsActive() {
		return
	}
	cfg, hasConfig := UpstreamRateGuardConfigFromExtra(account.Extra)
	existingPause := UpstreamRateGuardPauseFromExtra(account.Extra)
	if (!hasConfig || !cfg.Enabled) && existingPause == nil {
		return
	}
	if !hasConfig || !cfg.Enabled {
		// Guard was disabled by administrator: release the rate-guard pause
		// (still respecting manual-off, updated_at CAS, and other pauses in SQL).
		changed, err := guardRepo.ClearUpstreamRateGuardPause(ctx, account.ID, true, account.UpdatedAt, nil)
		if err != nil {
			slog.Warn("upstream_rate_guard_clear_failed", "account_id", account.ID, "error", err)
			return
		}
		if !changed && retryOnStale && accountRepo != nil && !account.UpdatedAt.IsZero() {
			if fresh, getErr := accountRepo.GetByID(ctx, account.ID); getErr == nil && fresh != nil && fresh.IsActive() && !fresh.UpdatedAt.Equal(account.UpdatedAt) {
				evaluateAndApplyLoadedAccountUpstreamRateGuard(ctx, accountRepo, guardRepo, groupRepo, fresh, now, false)
			}
		}
		return
	}

	var groups []*Group
	var groupStamps map[int64]time.Time
	if cfg.Mode == UpstreamRateGuardModeSellingPrice || cfg.Mode == UpstreamRateGuardModeBoth {
		var resolveErr error
		groups, resolveErr = resolveGroupsForRateGuard(ctx, groupRepo, account)
		if resolveErr != nil {
			slog.Warn("upstream_rate_guard_group_resolve_failed", "account_id", account.ID, "error", resolveErr)
			return
		}
		groupStamps = activeGroupUpdatedAtsForRateGuard(groups)
	}
	eval := EvaluateUpstreamRateGuard(account, groups, now)
	if eval.Violated {
		if accounttimer.HasManualOff(account.Extra) {
			return
		}
		// Never attach a rate-guard pause onto an already-unschedulable account
		// that has no automated pause ownership (e.g., DuplicateAccount review hold),
		// otherwise later rate recovery could accidentally activate it.
		if !account.Schedulable && !hasAutomatedPauseOwnershipForRateGuard(account.Extra) {
			return
		}
		if !account.Schedulable && existingPause != nil && sameRateGuardPause(existingPause, eval) {
			return
		}
		changed, err := guardRepo.ApplyUpstreamRateGuardPause(ctx, account.ID, eval.toPauseMap(now), account.UpdatedAt)
		if err != nil {
			slog.Warn("upstream_rate_guard_pause_failed", "account_id", account.ID, "error", err)
			return
		}
		if !changed && retryOnStale && accountRepo != nil && !account.UpdatedAt.IsZero() {
			if fresh, getErr := accountRepo.GetByID(ctx, account.ID); getErr == nil && fresh != nil && fresh.IsActive() && !fresh.UpdatedAt.Equal(account.UpdatedAt) {
				evaluateAndApplyLoadedAccountUpstreamRateGuard(ctx, accountRepo, guardRepo, groupRepo, fresh, now, false)
			}
			return
		}
		if changed {
			var gid int64
			if eval.GroupID != nil {
				gid = *eval.GroupID
			}
			slog.Warn("upstream_rate_guard_paused",
				"account_id", account.ID,
				"reason", eval.Reason,
				"upstream_rate", roundRateGuardValue(eval.UpstreamRate),
				"rate_source", eval.RateSource,
				"threshold", roundRateGuardValue(eval.Threshold),
				"group_id", gid,
			)
		}
		return
	}

	// Not violating. Only clear the pause when auto_resume is enabled; when
	// auto_resume is false, keep the marker so unrelated automatic recovery
	// paths cannot reopen the account until an admin explicitly resumes it or
	// disables the guard. Fence clear on account.UpdatedAt and active group
	// UpdatedAt timestamps so neither a stale account snapshot nor a concurrent
	// group price reduction can resume a losing account.
	if existingPause != nil && cfg.AutoResume {
		changed, err := guardRepo.ClearUpstreamRateGuardPause(ctx, account.ID, true, account.UpdatedAt, groupStamps)
		if err != nil {
			slog.Warn("upstream_rate_guard_resume_failed", "account_id", account.ID, "error", err)
			return
		}
		if !changed && retryOnStale && accountRepo != nil && (!account.UpdatedAt.IsZero() || len(groupStamps) > 0) {
			if fresh, getErr := accountRepo.GetByID(ctx, account.ID); getErr == nil && fresh != nil && fresh.IsActive() {
				evaluateAndApplyLoadedAccountUpstreamRateGuard(ctx, accountRepo, guardRepo, groupRepo, fresh, now, false)
			}
			return
		}
		if changed {
			slog.Info("upstream_rate_guard_resumed",
				"account_id", account.ID,
				"upstream_rate", roundRateGuardValue(eval.UpstreamRate),
				"rate_source", eval.RateSource,
			)
		}
	}
}

func activeGroupUpdatedAtsForRateGuard(groups []*Group) map[int64]time.Time {
	if len(groups) == 0 {
		return nil
	}
	stamps := make(map[int64]time.Time, len(groups))
	for _, g := range groups {
		if g == nil || g.Status != StatusActive || g.ID <= 0 || g.UpdatedAt.IsZero() {
			continue
		}
		stamps[g.ID] = g.UpdatedAt.UTC()
	}
	if len(stamps) == 0 {
		return nil
	}
	return stamps
}

func resolveGroupsForRateGuard(ctx context.Context, groupRepo GroupRepository, account *Account) ([]*Group, error) {
	if account == nil {
		return nil, nil
	}
	if len(account.Groups) > 0 {
		return account.Groups, nil
	}
	if len(account.GroupIDs) == 0 {
		return nil, nil
	}
	if groupRepo == nil {
		return nil, errors.New("group repository unavailable")
	}
	groups := make([]*Group, 0, len(account.GroupIDs))
	seen := make(map[int64]struct{}, len(account.GroupIDs))
	for _, gid := range account.GroupIDs {
		if gid <= 0 {
			continue
		}
		if _, dup := seen[gid]; dup {
			continue
		}
		seen[gid] = struct{}{}
		g, err := groupRepo.GetByID(ctx, gid)
		if err != nil {
			if errors.Is(err, ErrGroupNotFound) {
				continue
			}
			return nil, err
		}
		if g == nil {
			continue
		}
		groups = append(groups, g)
	}
	return groups, nil
}

func sameRateGuardPause(prev *UpstreamRateGuardPause, eval UpstreamRateGuardEvaluation) bool {
	if prev == nil {
		return false
	}
	if prev.Reason != eval.Reason || prev.RateSource != eval.RateSource {
		return false
	}
	if roundRateGuardValue(prev.UpstreamRate) != roundRateGuardValue(eval.UpstreamRate) {
		return false
	}
	if roundRateGuardValue(prev.Threshold) != roundRateGuardValue(eval.Threshold) {
		return false
	}
	prevGID := int64(0)
	if prev.GroupID != nil {
		prevGID = *prev.GroupID
	}
	evalGID := int64(0)
	if eval.GroupID != nil {
		evalGID = *eval.GroupID
	}
	return prevGID == evalGID && prev.GroupName == strings.TrimSpace(eval.GroupName)
}

func evaluateGroupUpstreamRateGuards(
	ctx context.Context,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	groupID int64,
) {
	if accountRepo == nil || groupID <= 0 {
		return
	}
	lister, ok := accountRepo.(upstreamRateGuardGroupLister)
	if !ok {
		return
	}
	now := timezone.Now()
	var afterID int64
	for {
		if ctx.Err() != nil {
			return
		}
		ids, err := lister.ListUpstreamRateGuardAccountIDsByGroupID(ctx, groupID, afterID, upstreamRateGuardGroupFanout)
		if err != nil || len(ids) == 0 {
			return
		}
		for _, accountID := range ids {
			if ctx.Err() != nil {
				return
			}
			evaluateAndApplyAccountUpstreamRateGuard(ctx, accountRepo, groupRepo, accountID, now)
		}
		nextAfterID := ids[len(ids)-1]
		if len(ids) < upstreamRateGuardGroupFanout || nextAfterID <= afterID {
			return
		}
		afterID = nextAfterID
	}
}

func rateGuardFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return 0, false
	}
}

func rateGuardInt64(value any) (int64, bool) {
	switch typed := value.(type) {
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case int32:
		return int64(typed), true
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) {
			return 0, false
		}
		return int64(typed), true
	default:
		return 0, false
	}
}
