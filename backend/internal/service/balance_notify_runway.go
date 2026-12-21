package service

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
)

const (
	// balanceBurnMicroUSDPerDollar converts float USD costs to integer micro-USD for Redis HINCRBY.
	balanceBurnMicroUSDPerDollar = 1_000_000.0
	// balanceBurnMinSampleBuckets requires at least two active 1-minute buckets before ETA tracking.
	balanceBurnMinSampleBuckets = 2
	// balanceBurnMinSampleSpan requires at least 3 minutes of elapsed span to avoid cold-start spikes.
	balanceBurnMinSampleSpan = 3 * time.Minute
	// balanceBurnMinSpendUSD avoids spurious runway alerts from tiny single-probe usage.
	balanceBurnMinSpendUSD = 0.05
	// balanceBurnIdleTimeout marks a user idle when no spend happened in the last 5 minutes.
	balanceBurnIdleTimeout = 5 * time.Minute
	// balanceBurnShortWindowMin / LongWindowMin blend recent spikes with hourly baseline.
	balanceBurnShortWindowMin = 10.0
	balanceBurnLongWindowMin  = 60.0
	// balanceBurnShortWeight / LongWeight blend 60% short + 40% long spend rate.
	balanceBurnShortWeight = 0.6
	balanceBurnLongWeight  = 0.4
	// balanceLowRetryBackoffTTL is the short cluster/local backoff after all SMTP sends fail transiently.
	balanceLowRetryBackoffTTL = 60 * time.Second
	// balanceLowRunwayRetryPrefix applies a 60s short backoff after transient SMTP failure
	// when no push was delivered so outages never hammer SMTP on every deduction.
	balanceLowRunwayRetryPrefix = "balance_notify:runway_retry:"
	// maxBalanceNotifyThreshold caps finite balance alert thresholds to prevent absurd floats.
	maxBalanceNotifyThreshold = 1e9
	// balanceLowNoEmailRedisPrefix shares negative no-email cache across gateway replicas.
	balanceLowNoEmailRedisPrefix = "balance_notify:no_email:"
	// balanceBurnBatchFlushInterval coalesces synchronous deduction burn updates inside 1s windows.
	balanceBurnBatchFlushInterval = time.Second
	// balanceBurnBatchMaxUsers caps pending micro-batch entries so memory stays strictly bounded.
	balanceBurnBatchMaxUsers = 8192
	// balanceDeductionSeenTTL / MaxEntries deduplicate retried deduction keys without unbounded growth.
	balanceDeductionSeenTTL        = 5 * time.Minute
	balanceDeductionSeenMaxEntries = 4096

	// BalanceNotifyStatus* values reported by GET /api/v1/user/balance-notify/status.
	BalanceNotifyStatusIdle           = "idle"
	BalanceNotifyStatusWarmingUp      = "warming_up"
	BalanceNotifyStatusTracking       = "tracking"
	BalanceNotifyStatusCritical       = "critical"
	BalanceNotifyStatusBelowThreshold = "below_threshold"
	BalanceNotifyStatusExhausted      = "exhausted"
)

// BalanceBurnRateCache stores 1-minute micro-USD spend buckets and runway tier state
// in Redis behind a narrow service interface (preserving depguard boundaries).
type BalanceBurnRateCache interface {
	RecordSpends(ctx context.Context, deltas map[int64]int64, now time.Time) error
	GetSpendBuckets(ctx context.Context, userID int64) (buckets map[int64]int64, lastSpendAt time.Time, err error)
	GetRunwayState(ctx context.Context, userID int64) (RunwayTierState, error)
	CompareAndSetRunwayState(ctx context.Context, userID int64, expectedLastTier int, state RunwayTierState, claimTighter bool) (won bool, err error)
}

// balanceNotifyCooldownExt is optionally implemented by BalanceNotifyCooldownCache
// backends (Redis) to support TTL inspection, short failure backoffs, and cross-node
// negative recipient caching without breaking minimal test stubs.
type balanceNotifyCooldownExt interface {
	CooldownRemaining(ctx context.Context, key string) (time.Duration, error)
	SetShortCooldown(ctx context.Context, key string, ttl time.Duration) error
	HasCooldown(ctx context.Context, key string) (bool, error)
	ReleaseCooldown(ctx context.Context, key string) error
}

// LeveledPushNotifier is optionally implemented by PushNotifier adapters that
// accept explicit hub urgency levels (info/warning/critical).
type LeveledPushNotifier interface {
	PushToUserWithLevel(ctx context.Context, userID int64, title, body, group, level string) error
}

// BalanceNotifyChannelReady describes one user notification channel's readiness.
type BalanceNotifyChannelReady struct {
	GlobalEnabled bool `json:"global_enabled"`
	Configured    bool `json:"configured"`
	Enabled       bool `json:"enabled"`
	Ready         bool `json:"ready"`
}

// BalanceNotifyChannelsSummary summarizes all user balance alert channels.
type BalanceNotifyChannelsSummary struct {
	Email  BalanceNotifyChannelReady `json:"email"`
	Bark   BalanceNotifyChannelReady `json:"bark"`
	Feishu BalanceNotifyChannelReady `json:"feishu"`
	WeCom  BalanceNotifyChannelReady `json:"wecom"`
}

// BalanceNotifyChannelStatusReader resolves Bark/Feishu/WeCom readiness for a user.
type BalanceNotifyChannelStatusReader interface {
	GetUserChannelStatuses(ctx context.Context, userID int64) (bark, feishu, wecom BalanceNotifyChannelReady)
}

// BalanceNotifyTierView exposes one exhaustion-countdown tier's live state.
type BalanceNotifyTierView struct {
	TierMinutes int              `json:"tier_minutes"`
	Status      RunwayTierStatus `json:"status"`
	SentAt      *time.Time       `json:"sent_at,omitempty"`
}

// BalanceNotifyStatus is returned by GET /api/v1/user/balance-notify/status.
type BalanceNotifyStatus struct {
	Enabled                  bool                         `json:"enabled"`
	GlobalEnabled            bool                         `json:"global_enabled"`
	Balance                  float64                      `json:"balance"`
	TotalRecharged           float64                      `json:"total_recharged"`
	ThresholdType            string                       `json:"threshold_type"`
	CustomThreshold          *float64                     `json:"custom_threshold"`
	SystemDefaultThreshold   float64                      `json:"system_default_threshold"`
	EffectiveThreshold       float64                      `json:"effective_threshold"`
	CooldownMinutes          int                          `json:"cooldown_minutes"`
	CooldownUntil            *time.Time                   `json:"cooldown_until,omitempty"`
	CooldownRemainingSeconds int64                        `json:"cooldown_remaining_seconds"`
	RunwayEnabled            bool                         `json:"runway_enabled"`
	RunwayTiers              []int                        `json:"runway_tiers"`
	BurnRatePerHour          float64                      `json:"burn_rate_per_hour"`
	Spend10m                 float64                      `json:"spend_10m"`
	Spend60m                 float64                      `json:"spend_60m"`
	ActiveBuckets60m         int                          `json:"active_buckets_60m"`
	ETAMinutes               *float64                     `json:"eta_minutes,omitempty"`
	Status                   string                       `json:"status"`
	ActiveTiers              []BalanceNotifyTierView      `json:"active_tiers"`
	Channels                 BalanceNotifyChannelsSummary `json:"channels"`
	UpdatedAt                time.Time                    `json:"updated_at"`
}

// balanceNotifyRuntimeConfig holds the global balance notification settings read in one GetMultiple call.
type balanceNotifyRuntimeConfig struct {
	Enabled         bool
	Threshold       float64
	RechargeURL     string
	CooldownMinutes int
	Cooldown        time.Duration
	RunwayEnabled   bool
	RunwayTiers     []int
}

// burnRateMetrics summarizes the anti-jitter blended spending rate derived from 1m buckets.
type burnRateMetrics struct {
	Spend10m         float64
	Spend60m         float64
	ActiveBuckets60m int
	RatePerMin       float64
	RatePerHour      float64
	ElapsedSpan      time.Duration
	Idle             bool
	WarmingUp        bool
	HasETA           bool
	ETAMinutes       float64
}

func computeUserBurnRate(buckets map[int64]int64, lastSpendAt, now time.Time, balance float64) burnRateMetrics {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowMin := now.Unix() / 60
	min10 := nowMin - 9
	min60 := nowMin - 59

	var micro10, micro60 int64
	var firstActiveMin int64
	activeBuckets := 0
	for m, micro := range buckets {
		if micro <= 0 || m > nowMin || m < min60 {
			continue
		}
		micro60 += micro
		activeBuckets++
		if firstActiveMin == 0 || m < firstActiveMin {
			firstActiveMin = m
		}
		if m >= min10 {
			micro10 += micro
		}
	}

	out := burnRateMetrics{
		Spend10m:         float64(micro10) / balanceBurnMicroUSDPerDollar,
		Spend60m:         float64(micro60) / balanceBurnMicroUSDPerDollar,
		ActiveBuckets60m: activeBuckets,
	}

	if lastSpendAt.IsZero() || now.Sub(lastSpendAt) > balanceBurnIdleTimeout || micro10 <= 0 {
		out.Idle = true
		return out
	}

	elapsed := time.Duration(0)
	if firstActiveMin > 0 {
		firstAt := time.Unix(firstActiveMin*60, 0)
		if now.After(firstAt) {
			elapsed = now.Sub(firstAt)
		}
	}
	out.ElapsedSpan = elapsed

	if activeBuckets < balanceBurnMinSampleBuckets || elapsed < balanceBurnMinSampleSpan || out.Spend60m < balanceBurnMinSpendUSD {
		out.WarmingUp = true
		return out
	}

	elapsedMin := elapsed.Minutes()
	denom10 := math.Max(3.0, math.Min(balanceBurnShortWindowMin, elapsedMin))
	denom60 := math.Max(3.0, math.Min(balanceBurnLongWindowMin, elapsedMin))
	rate10 := out.Spend10m / denom10
	rate60 := out.Spend60m / denom60
	ratePerMin := balanceBurnShortWeight*rate10 + balanceBurnLongWeight*rate60
	if ratePerMin <= 0 || math.IsNaN(ratePerMin) || math.IsInf(ratePerMin, 0) {
		out.Idle = true
		return out
	}

	out.RatePerMin = ratePerMin
	out.RatePerHour = ratePerMin * 60.0
	if balance > 0 {
		eta := balance / ratePerMin
		if !math.IsNaN(eta) && !math.IsInf(eta, 0) && eta >= 0 {
			out.HasETA = true
			out.ETAMinutes = eta
		}
	}
	return out
}

func resolveBalanceNotifyStatusLabel(balance, effectiveThreshold float64, metrics burnRateMetrics) string {
	if balance <= 0 {
		return BalanceNotifyStatusExhausted
	}
	if metrics.HasETA && metrics.ETAMinutes <= 10 {
		return BalanceNotifyStatusCritical
	}
	if effectiveThreshold > 0 && balance <= effectiveThreshold {
		return BalanceNotifyStatusBelowThreshold
	}
	if metrics.Idle {
		return BalanceNotifyStatusIdle
	}
	if metrics.WarmingUp || !metrics.HasETA {
		return BalanceNotifyStatusWarmingUp
	}
	return BalanceNotifyStatusTracking
}

func buildRunwayTierViews(tiers []int, state RunwayTierState) []BalanceNotifyTierView {
	norm := NormalizeRunwayTiers(tiers)
	views := make([]BalanceNotifyTierView, 0, len(norm))
	for _, tier := range norm {
		view := BalanceNotifyTierView{
			TierMinutes: tier,
			Status:      RunwayTierStatusPending,
		}
		if state.LastTier > 0 {
			if tier == state.LastTier {
				view.Status = RunwayTierStatusSent
				if at, ok := state.TierSentAt[tier]; ok && !at.IsZero() {
					ts := at.UTC()
					view.SentAt = &ts
				} else if !state.LastSentAt.IsZero() {
					ts := state.LastSentAt.UTC()
					view.SentAt = &ts
				}
			} else if tier > state.LastTier {
				if at, ok := state.TierSentAt[tier]; ok && !at.IsZero() {
					view.Status = RunwayTierStatusSent
					ts := at.UTC()
					view.SentAt = &ts
				} else {
					view.Status = RunwayTierStatusSuperseded
				}
			}
		}
		views = append(views, view)
	}
	return views
}

// ValidateBalanceLowNotifyThreshold rejects NaN, Inf, negative, and excessively large thresholds.
func ValidateBalanceLowNotifyThreshold(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return infraerrors.BadRequest("INVALID_BALANCE_THRESHOLD", "Balance notify threshold must be a finite number")
	}
	if v < 0 {
		return infraerrors.BadRequest("INVALID_BALANCE_THRESHOLD", "Balance notify threshold cannot be negative")
	}
	if v > maxBalanceNotifyThreshold {
		return infraerrors.BadRequest("INVALID_BALANCE_THRESHOLD", "Balance notify threshold exceeds maximum allowed value")
	}
	return nil
}

// ValidateBalanceLowNotifyRechargeURL verifies optional recharge URLs use http/https with a host
// and rejects ASCII control characters or backslashes.
func ValidateBalanceLowNotifyRechargeURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	for i := 0; i < len(trimmed); i++ {
		b := trimmed[i]
		if b < 0x20 || b == 0x7f || b == '\\' {
			return infraerrors.BadRequest("INVALID_RECHARGE_URL", "Recharge URL contains disallowed characters")
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return infraerrors.BadRequest("INVALID_RECHARGE_URL", "Recharge URL is invalid")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(parsed.Host) == "" {
		return infraerrors.BadRequest("INVALID_RECHARGE_URL", "Recharge URL must use http:// or https:// with a valid host")
	}
	return nil
}

// ValidateBalanceLowNotifyCooldownMinutes enforces [30, 1440] on admin setting updates.
func ValidateBalanceLowNotifyCooldownMinutes(minutes int) error {
	if minutes < MinBalanceLowCooldownMinutes || minutes > MaxBalanceLowCooldownMinutes {
		return infraerrors.BadRequest(
			"INVALID_BALANCE_NOTIFY_COOLDOWN",
			fmt.Sprintf("Balance notify cooldown must be between %d and %d minutes", MinBalanceLowCooldownMinutes, MaxBalanceLowCooldownMinutes),
		)
	}
	return nil
}

// ValidateAndNormalizeRunwayTiersCSV strictly validates a comma-separated list of tier minutes (1..1440).
func ValidateAndNormalizeRunwayTiersCSV(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return FormatRunwayTiersCSV(DefaultBalanceRunwayTiers), nil
	}
	parts := strings.Split(trimmed, ",")
	vals := make([]int, 0, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if token == "" {
			return "", infraerrors.BadRequest("INVALID_RUNWAY_TIERS", "Runway tiers contain an empty entry")
		}
		n, err := strconv.Atoi(token)
		if err != nil || n < 1 || n > MaxBalanceLowCooldownMinutes {
			return "", infraerrors.BadRequest(
				"INVALID_RUNWAY_TIERS",
				fmt.Sprintf("Each runway tier must be an integer between 1 and %d minutes", MaxBalanceLowCooldownMinutes),
			)
		}
		vals = append(vals, n)
	}
	if len(vals) == 0 {
		return "", infraerrors.BadRequest("INVALID_RUNWAY_TIERS", "At least one runway tier is required")
	}
	return FormatRunwayTiersCSV(vals), nil
}

// deductionSeenCache deduplicates retried deduction keys in-process with bounded capacity.
type deductionSeenCache struct {
	mu      sync.Mutex
	entries map[string]time.Time
}

func (c *deductionSeenCache) claim(key string, now time.Time) bool {
	if key == "" {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]time.Time)
	}
	if exp, ok := c.entries[key]; ok && now.Before(exp) {
		return false
	}
	if len(c.entries) >= balanceDeductionSeenMaxEntries {
		for k, exp := range c.entries {
			if !now.Before(exp) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= balanceDeductionSeenMaxEntries {
			// Drop oldest half rather than growing unbounded under heavy burst.
			target := len(c.entries) / 2
			removed := 0
			for k := range c.entries {
				delete(c.entries, k)
				removed++
				if removed >= target {
					break
				}
			}
		}
	}
	c.entries[key] = now.Add(balanceDeductionSeenTTL)
	return true
}

func (s *BalanceNotifyService) SetBurnRateCache(cache BalanceBurnRateCache) {
	if s == nil {
		return
	}
	s.burnRateMu.Lock()
	s.burnRateCache = cache
	s.burnRateMu.Unlock()
}

func (s *BalanceNotifyService) getBurnRateCache() BalanceBurnRateCache {
	if s == nil {
		return nil
	}
	s.burnRateMu.RLock()
	cache := s.burnRateCache
	s.burnRateMu.RUnlock()
	return cache
}

func (s *BalanceNotifyService) SetChannelStatusReader(reader BalanceNotifyChannelStatusReader) {
	if s == nil {
		return
	}
	s.channelReaderMu.Lock()
	s.channelStatusReader = reader
	s.channelReaderMu.Unlock()
}

func (s *BalanceNotifyService) getChannelStatusReader() BalanceNotifyChannelStatusReader {
	if s == nil {
		return nil
	}
	s.channelReaderMu.RLock()
	reader := s.channelStatusReader
	s.channelReaderMu.RUnlock()
	return reader
}

func usdToMicroUSD(amount float64) int64 {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0
	}
	v := math.Round(amount * balanceBurnMicroUSDPerDollar)
	if v <= 0 {
		return 0
	}
	return int64(v)
}

// enqueueBurnSpend coalesces synchronous deduction burn deltas per user for up to 1s
// so high-QPS traffic does not issue a Redis script per request.
func (s *BalanceNotifyService) enqueueBurnSpend(userID int64, cost float64) {
	if s == nil || userID <= 0 || s.getBurnRateCache() == nil {
		return
	}
	micro := usdToMicroUSD(cost)
	if micro <= 0 {
		return
	}
	interval := s.burnBatchInterval
	if interval == 0 {
		interval = balanceBurnBatchFlushInterval
	}
	s.burnBatchMu.Lock()
	if s.burnBatchPending == nil {
		s.burnBatchPending = make(map[int64]int64)
	}
	if _, exists := s.burnBatchPending[userID]; !exists && len(s.burnBatchPending) >= balanceBurnBatchMaxUsers {
		s.burnBatchMu.Unlock()
		return
	}
	s.burnBatchPending[userID] += micro
	if s.burnBatchTimer == nil && interval > 0 {
		s.burnBatchTimer = time.AfterFunc(interval, func() {
			s.flushPendingBurnDeltas()
		})
	}
	flushNow := interval < 0
	s.burnBatchMu.Unlock()
	if flushNow {
		s.flushPendingBurnDeltas()
	}
}

func (s *BalanceNotifyService) flushPendingBurnDeltas() {
	if s == nil {
		return
	}
	s.burnBatchMu.Lock()
	if s.burnBatchTimer != nil {
		s.burnBatchTimer.Stop()
		s.burnBatchTimer = nil
	}
	pending := s.burnBatchPending
	s.burnBatchPending = nil
	s.burnBatchMu.Unlock()

	if len(pending) == 0 {
		return
	}
	cache := s.getBurnRateCache()
	if cache == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
	defer cancel()
	if err := cache.RecordSpends(ctx, pending, s.settlementNow()); err != nil {
		slog.Warn("failed to record balance burn deltas", "users", len(pending), "error", err)
	}
}

func (s *BalanceNotifyService) recordBurnSpendsSync(ctx context.Context, deltas map[int64]int64, now time.Time) {
	if s == nil || len(deltas) == 0 {
		return
	}
	cache := s.getBurnRateCache()
	if cache == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(ctx, balanceLowCooldownAcquireTimeout)
	defer cancel()
	if err := cache.RecordSpends(writeCtx, deltas, now); err != nil {
		slog.Warn("failed to record settlement balance burn deltas", "users", len(deltas), "error", err)
	}
}

// evaluateAndNotifyRunway evaluates exhaustion countdown tiers for an active user.
// Returns true when a runway notification was triggered (so callers skip concurrent
// threshold_low reminders in the same flush to avoid back-to-back duplicate alerts).
func (s *BalanceNotifyService) evaluateAndNotifyRunway(
	ctx context.Context,
	user *User,
	balance float64,
	cfg balanceNotifyRuntimeConfig,
	siteName string,
	subsiteTenant *SubsiteTenant,
) bool {
	if s == nil || !cfg.RunwayEnabled || balance <= 0 || !isUserBalanceAlertEligible(user) {
		return false
	}
	cache := s.getBurnRateCache()
	if cache == nil {
		return false
	}

	readCtx, cancel := context.WithTimeout(ctx, balanceLowCooldownAcquireTimeout)
	buckets, lastSpendAt, err := cache.GetSpendBuckets(readCtx, user.ID)
	if err != nil {
		cancel()
		slog.Warn("failed to load balance burn buckets", "user_id", user.ID, "error", err)
		return false
	}
	prevState, err := cache.GetRunwayState(readCtx, user.ID)
	cancel()
	if err != nil {
		slog.Warn("failed to load balance runway state", "user_id", user.ID, "error", err)
		return false
	}

	now := s.settlementNow()
	metrics := computeUserBurnRate(buckets, lastSpendAt, now, balance)
	evalRes := EvaluateRunwayTier(RunwayEvalInput{
		Now:        now,
		Balance:    balance,
		ETAMinutes: metrics.ETAMinutes,
		HasETA:     metrics.HasETA,
		Tiers:      cfg.RunwayTiers,
	}, prevState)

	if !evalRes.ShouldNotify {
		if evalRes.RechargeReset || evalRes.Rearmed || !prevState.HasLastBalance || math.Abs(evalRes.NextState.LastBalance-prevState.LastBalance) >= 0.01 {
			casCtx, casCancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
			_, _ = cache.CompareAndSetRunwayState(casCtx, user.ID, prevState.LastTier, evalRes.NextState, false)
			casCancel()
		}
		return false
	}

	// Skip claim while a recent SMTP-only retry backoff is active (avoids retry storms).
	if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
		retryCtx, retryCancel := context.WithTimeout(ctx, balanceLowCooldownAcquireTimeout)
		inBackoff, bErr := ext.HasCooldown(retryCtx, balanceLowRunwayRetryPrefix+strconv.FormatInt(user.ID, 10))
		retryCancel()
		if bErr == nil && inBackoff {
			return false
		}
	}

	// Atomically claim the tighter tier across replicas via Redis Lua CAS.
	casCtx, casCancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
	won, err := cache.CompareAndSetRunwayState(casCtx, user.ID, prevState.LastTier, evalRes.NextState, true)
	casCancel()
	if err != nil {
		slog.Warn("failed to claim balance runway tier", "user_id", user.ID, "tier", evalRes.TriggerTier, "error", err)
		return false
	}
	if !won {
		return false
	}

	targetCtx := ctx
	if subsiteTenant != nil {
		targetCtx = WithSubsiteTenant(targetCtx, subsiteTenant)
	}
	if siteName == "" && s.emailService != nil {
		siteName = s.getSiteName(WithoutSubsiteTenant(targetCtx))
	}
	emailTarget := s.resolveBalanceLowEmailTarget(targetCtx, user, siteName, cfg.RechargeURL)
	userSnapshot := cloneUserForBalanceNotify(user)
	tier := evalRes.TriggerTier
	skipped := append([]int(nil), evalRes.SkippedTiers...)
	etaMin := metrics.ETAMinutes
	ratePerHour := metrics.RatePerHour

	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in balance runway notification", "recover", r)
			}
		}()

		pushCtx, pushCancel := context.WithTimeout(context.Background(), balanceLowPushTimeout)
		pushDelivered := s.pushUserBalanceRunwayCtx(pushCtx, userSnapshot.ID, balance, etaMin, ratePerHour, tier, skipped)
		pushCancel()

		if s.emailService == nil || len(emailTarget.recipients) == 0 {
			return
		}
		sentCount, hadTransientErr := s.sendBalanceRunwayEmails(
			emailTarget.recipients,
			userSnapshot.ID,
			userSnapshot.Username,
			userSnapshot.Email,
			balance,
			etaMin,
			ratePerHour,
			tier,
			skipped,
			emailTarget.effectiveSiteName,
			emailTarget.effectiveRecharge,
			emailTarget.fallbackRechargeURL,
			emailTarget.subsiteTenant,
		)
		if sentCount == 0 && hadTransientErr {
			if !pushDelivered {
				// Restore previous tier ONLY when Push did not already deliver, so SMTP outages
				// never re-bombard Bark/Feishu/WeCom; add a 60s retry backoff to prevent SMTP storms.
				restoreCtx, restoreCancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
				_, _ = cache.CompareAndSetRunwayState(restoreCtx, userSnapshot.ID, tier, prevState, false)
				if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
					_ = ext.SetShortCooldown(restoreCtx, balanceLowRunwayRetryPrefix+strconv.FormatInt(userSnapshot.ID, 10), balanceLowRetryBackoffTTL)
				}
				restoreCancel()
			} else {
				slog.Warn("balance runway email failed transiently after push succeeded; keeping tier claimed to avoid duplicate pushes",
					"user_id", userSnapshot.ID, "tier", tier)
			}
		}
	}()
	return true
}

func runwayPushTitleAndLevel(tier int) (string, string) {
	switch {
	case tier <= 5:
		return "余额耗尽紧急提醒", NotificationLevelWarning
	case tier <= 10:
		return "余额耗尽预警", NotificationLevelWarning
	case tier <= 20:
		return "余额耗尽预警", NotificationLevelInfo
	default:
		return "余额耗尽提醒", NotificationLevelInfo
	}
}

func (s *BalanceNotifyService) pushUserBalanceRunwayCtx(
	ctx context.Context,
	userID int64,
	balance, etaMinutes, ratePerHour float64,
	tier int,
	skipped []int,
) bool {
	notifier := s.getPushNotifier()
	if notifier == nil {
		return false
	}
	title, level := runwayPushTitleAndLevel(tier)
	etaRounded := int(math.Ceil(etaMinutes))
	if etaRounded < 1 {
		etaRounded = 1
	}
	body := fmt.Sprintf("当前余额 $%.2f，近 1h/10m 速率约 $%.2f/小时，预计约 %d 分钟后耗尽（已触发 %d 分钟档）",
		balance, ratePerHour, etaRounded, tier)
	if len(skipped) > 0 {
		parts := make([]string, len(skipped))
		for i, m := range skipped {
			parts[i] = strconv.Itoa(m) + "m"
		}
		body += "，已跳过 " + strings.Join(parts, "/")
	}
	var err error
	if leveled, ok := notifier.(LeveledPushNotifier); ok && leveled != nil {
		err = leveled.PushToUserWithLevel(ctx, userID, title, body, "balance", level)
	} else {
		err = notifier.PushToUser(ctx, userID, title, body, "balance")
	}
	if err != nil {
		slog.Warn("balance runway push failed", "user_id", userID, "tier", tier, "error", err)
		return false
	}
	return true
}

func (s *BalanceNotifyService) sendBalanceRunwayEmails(
	recipients []string,
	userID int64,
	userName, userEmail string,
	balance, etaMinutes, ratePerHour float64,
	tier int,
	skipped []int,
	siteName, rechargeURL, fallbackRechargeURL string,
	subsiteTenant *SubsiteTenant,
) (sentCount int, hadTransientErr bool) {
	if s.emailService == nil || len(recipients) == 0 {
		return 0, false
	}
	displayName := userName
	if displayName == "" {
		displayName = userEmail
	}
	etaRounded := int(math.Ceil(etaMinutes))
	if etaRounded < 1 {
		etaRounded = 1
	}
	tierStr := strconv.Itoa(tier)
	etaStr := strconv.Itoa(etaRounded)
	rateStr := fmt.Sprintf("%.2f", ratePerHour)
	balStr := fmt.Sprintf("%.2f", balance)

	fallbackSubject := fmt.Sprintf("[%s] 预计余额约 %s 分钟后耗尽 / Balance Runway Alert", sanitizeEmailHeader(siteName), etaStr)
	fallbackBody := buildBalanceRunwayFallbackHTML(html.EscapeString(displayName), html.EscapeString(siteName), balStr, etaStr, tierStr, rateStr, skipped, fallbackRechargeURL)

	for _, to := range recipients {
		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		if subsiteTenant != nil {
			ctx = WithSubsiteTenant(ctx, subsiteTenant)
		}
		sent, err := sendTemplatedOrFallbackEmail(ctx, s.emailService, s.notificationEmailService, NotificationEmailSendInput{
			Event:          NotificationEmailEventBalanceRunway,
			RecipientEmail: to,
			RecipientName:  displayName,
			UserID:         userID,
			// Leave SourceType/SourceID/ReminderKey empty so countdown emails do not
			// append unbounded delivery receipt rows into PostgreSQL settings.
			Variables: map[string]string{
				"current_balance":    balStr,
				"eta_minutes":        etaStr,
				"tier_minutes":       tierStr,
				"burn_rate_per_hour": rateStr,
				"recharge_url":       rechargeURL,
			},
		}, email.TemplatedEmailFallback{
			LogMsg: "template balance runway notification failed; falling back to built-in body",
			Build: func() (string, string) {
				return fallbackSubject, fallbackBody
			},
		})
		cancel()
		if err != nil {
			hadTransientErr = true
			slog.Error("failed to send balance runway notification", "recipient_hash", notificationEmailHash(to), "user_id", userID, "tier", tier, "error", err)
		} else if sent {
			sentCount++
			slog.Info("balance runway notification email sent", "recipient_hash", notificationEmailHash(to), "user_id", userID, "tier", tier)
		}
	}
	return sentCount, hadTransientErr
}

func buildBalanceRunwayFallbackHTML(userName, siteName, balance, etaMinutes, tierMinutes, ratePerHour string, skipped []int, rechargeURL string) string {
	accent := "#2563eb"
	if tierNum, err := strconv.Atoi(tierMinutes); err == nil && tierNum <= 10 {
		accent = "#dc2626"
	}
	skippedNote := ""
	if len(skipped) > 0 {
		parts := make([]string, len(skipped))
		for i, m := range skipped {
			parts[i] = strconv.Itoa(m) + "m"
		}
		skippedNote = fmt.Sprintf(`<p style="color:#64748b;font-size:13px;">已合并跳过档位 / Superseded tiers: %s</p>`, html.EscapeString(strings.Join(parts, ", ")))
	}
	rechargeBlock := ""
	if rechargeURL != "" {
		rechargeBlock = fmt.Sprintf(`<p style="margin-top:24px;"><a href="%s" style="display:inline-block;padding:12px 28px;background:%s;color:#fff;text-decoration:none;border-radius:8px;font-weight:600;">立即充值 / Top Up Now</a></p>`, html.EscapeString(rechargeURL), accent)
	}
	return fmt.Sprintf(`<!DOCTYPE html><html><head><meta charset="UTF-8"></head><body style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;background:#f5f5f5;margin:0;padding:20px;"><div style="max-width:600px;margin:0 auto;background:#fff;border-radius:10px;overflow:hidden;"><div style="background:%s;color:#fff;padding:24px;text-align:center;"><h1 style="margin:0;font-size:22px;">%s</h1></div><div style="padding:32px;text-align:center;"><p style="font-size:18px;color:#111;">%s，预计余额约 <strong>%s 分钟</strong> 后耗尽</p><p style="color:#475569;">当前余额 <strong>$%s</strong> · 消耗速率 <strong>$%s/小时</strong> · 触发档位 <strong>%sm</strong></p>%s%s</div></div></body></html>`,
		accent, siteName, userName, etaMinutes, balance, ratePerHour, tierMinutes, skippedNote, rechargeBlock)
}

// GetUserBalanceNotifyStatus returns real-time balance alert status using only
// the user primary-key read, global settings, and Redis state (zero usage_logs scans).
func (s *BalanceNotifyService) GetUserBalanceNotifyStatus(ctx context.Context, userID int64) (*BalanceNotifyStatus, error) {
	if s == nil || userID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_USER_ID", "Invalid user ID")
	}
	if s.userReader == nil {
		return nil, ErrServiceUnavailable
	}
	user, err := s.userReader.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, ErrUserNotFound
	}
	cfg := s.getBalanceNotifyRuntimeConfig(ctx)
	now := s.settlementNow().UTC()

	thresholdType := normalizeUserThresholdType(user.BalanceNotifyThresholdType)
	var effectiveThreshold float64
	if thr, ok := resolveUserEffectiveThresholdFromGlobal(user, cfg.Threshold); ok {
		effectiveThreshold = thr
	}

	var buckets map[int64]int64
	var lastSpendAt time.Time
	var runwayState RunwayTierState
	if cache := s.getBurnRateCache(); cache != nil {
		if b, ls, bErr := cache.GetSpendBuckets(ctx, userID); bErr == nil {
			buckets = b
			lastSpendAt = ls
		} else {
			slog.Warn("balance notify status: burn buckets unavailable", "user_id", userID, "error", bErr)
		}
		if st, sErr := cache.GetRunwayState(ctx, userID); sErr == nil {
			runwayState = st
		} else {
			slog.Warn("balance notify status: runway state unavailable", "user_id", userID, "error", sErr)
		}
	}

	metrics := computeUserBurnRate(buckets, lastSpendAt, now, user.Balance)
	statusLabel := resolveBalanceNotifyStatusLabel(user.Balance, effectiveThreshold, metrics)

	var etaPtr *float64
	if metrics.HasETA {
		etaVal := math.Round(metrics.ETAMinutes*10) / 10
		etaPtr = &etaVal
	}

	cooldownRem := s.getMaxLowBalanceCooldownRemaining(ctx, userID, now, cfg.Cooldown)
	var cooldownUntil *time.Time
	if cooldownRem > 0 {
		until := now.Add(cooldownRem).UTC()
		cooldownUntil = &until
	}

	var emailRecipients int
	if s.emailService != nil {
		emailRecipients = len(s.collectRoutableBalanceNotifyRecipients(user))
	}
	emailSummary := BalanceNotifyChannelReady{
		GlobalEnabled: s.emailService != nil,
		Configured:    emailRecipients > 0,
		Enabled:       user.BalanceNotifyEnabled && emailRecipients > 0,
		Ready:         s.emailService != nil && user.BalanceNotifyEnabled && emailRecipients > 0,
	}
	var barkSummary, feishuSummary, wecomSummary BalanceNotifyChannelReady
	if reader := s.getChannelStatusReader(); reader != nil {
		barkSummary, feishuSummary, wecomSummary = reader.GetUserChannelStatuses(ctx, userID)
	}

	var customThreshold *float64
	if user.BalanceNotifyThreshold != nil && *user.BalanceNotifyThreshold > 0 {
		v := *user.BalanceNotifyThreshold
		customThreshold = &v
	}

	return &BalanceNotifyStatus{
		Enabled:                  user.BalanceNotifyEnabled,
		GlobalEnabled:            cfg.Enabled,
		Balance:                  user.Balance,
		TotalRecharged:           user.TotalRecharged,
		ThresholdType:            thresholdType,
		CustomThreshold:          customThreshold,
		SystemDefaultThreshold:   cfg.Threshold,
		EffectiveThreshold:       effectiveThreshold,
		CooldownMinutes:          cfg.CooldownMinutes,
		CooldownUntil:            cooldownUntil,
		CooldownRemainingSeconds: int64(math.Ceil(cooldownRem.Seconds())),
		RunwayEnabled:            cfg.RunwayEnabled,
		RunwayTiers:              append([]int(nil), cfg.RunwayTiers...),
		BurnRatePerHour:          math.Round(metrics.RatePerHour*10000) / 10000,
		Spend10m:                 math.Round(metrics.Spend10m*10000) / 10000,
		Spend60m:                 math.Round(metrics.Spend60m*10000) / 10000,
		ActiveBuckets60m:         metrics.ActiveBuckets60m,
		ETAMinutes:               etaPtr,
		Status:                   statusLabel,
		ActiveTiers:              buildRunwayTierViews(cfg.RunwayTiers, runwayState),
		Channels: BalanceNotifyChannelsSummary{
			Email:  emailSummary,
			Bark:   barkSummary,
			Feishu: feishuSummary,
			WeCom:  wecomSummary,
		},
		UpdatedAt: now,
	}, nil
}

func (s *BalanceNotifyService) getMaxLowBalanceCooldownRemaining(ctx context.Context, userID int64, now time.Time, cooldown time.Duration) time.Duration {
	var maxRem time.Duration
	if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
		for _, prefix := range []string{balanceLowEmailCooldownKeyPrefix, balanceLowPushCooldownKeyPrefix} {
			if rem, err := ext.CooldownRemaining(ctx, prefix+strconv.FormatInt(userID, 10)); err == nil && rem > maxRem {
				maxRem = rem
			}
		}
	}
	if rem := s.emailAlerts.remaining(userID, now, cooldown); rem > maxRem {
		maxRem = rem
	}
	if rem := s.pushAlerts.remaining(userID, now, cooldown); rem > maxRem {
		maxRem = rem
	}
	return maxRem
}

func normalizeUserThresholdType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case thresholdTypePercentage:
		return thresholdTypePercentage
	default:
		return thresholdTypeFixed
	}
}
