package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service/email"
)

const (
	emailSendTimeout = 30 * time.Second

	// Threshold type values
	thresholdTypeFixed      = "fixed"
	thresholdTypePercentage = "percentage"

	// Quota dimension labels
	quotaDimDaily  = "daily"
	quotaDimWeekly = "weekly"
	quotaDimTotal  = "total"

	defaultSiteName = "AI API Gateway"

	// balanceLowRepeatPushInterval is the default minimum interval between consecutive
	// push notifications (Bark / Feishu / WeCom) while a user remains at or below threshold.
	balanceLowRepeatPushInterval = DefaultBalanceLowCooldownMinutes * time.Minute
	// balanceLowPushCooldownKeyPrefix coordinates the low-balance push cadence
	// across multiple gateway replicas via Redis SET NX PX.
	balanceLowPushCooldownKeyPrefix = "balance_notify:low_push_cd:"
	// balanceLowRepeatEmailInterval is the default minimum interval between consecutive
	// low-balance emails while a user remains at or below threshold and continues
	// consuming or hitting insufficient-balance rejections.
	balanceLowRepeatEmailInterval = DefaultBalanceLowCooldownMinutes * time.Minute
	// balanceLowEmailCooldownKeyPrefix coordinates the low-balance email cadence
	// across multiple gateway replicas via Redis SET NX PX.
	balanceLowEmailCooldownKeyPrefix = "balance_notify:low_email_cd:"
	// balanceLowCooldownAcquireTimeout bounds Redis cluster cooldown acquisition
	// independently from DB/settings lookups so slow DB reads never exhaust the
	// Redis cooldown context and trigger fail-open duplicate alerts.
	balanceLowCooldownAcquireTimeout = 2 * time.Second
	// balanceLowInsufficientTimeout bounds async DB/Redis lookups triggered by
	// 429 insufficient-balance rejections so auth responses never stall.
	balanceLowInsufficientTimeout = 5 * time.Second
	// balanceLowPushTimeout bounds each Bark push delivery (DB key read + HTTP POST),
	// matching the Bark HTTP client's 10-second timeout so stalled lookups never pile up.
	balanceLowPushTimeout = 10 * time.Second
)

// BalanceNotifyCooldownCache coordinates per-user push cooldowns across replicas.
type BalanceNotifyCooldownCache interface {
	AcquireCooldown(ctx context.Context, key string, ttl time.Duration) (acquired bool, retryAfter time.Duration, err error)
}

// quotaDimLabels maps dimension names to display labels.
var quotaDimLabels = map[string]string{
	quotaDimDaily:  "日限额 / Daily",
	quotaDimWeekly: "周限额 / Weekly",
	quotaDimTotal:  "总限额 / Total",
}

// AccountQuotaReader provides read access to account quota data.
type AccountQuotaReader interface {
	GetByID(ctx context.Context, id int64) (*Account, error)
}

// PushNotifier delivers a short push notification. Implemented by the Bark
// adapter; the narrow signature keeps this package free of a notify import.
type PushNotifier interface {
	// PushToUser notifies one user; users without push configured are skipped.
	PushToUser(ctx context.Context, userID int64, title, body, group string) error
	// PushToAdmins sends private operational details to the primary administrator.
	PushToAdmins(ctx context.Context, title, body, group string) error
}

// BalanceNotifyService handles balance and quota threshold notifications.
type BalanceNotifyService struct {
	emailService             *email.EmailService
	settingRepo              SettingRepository
	accountRepo              AccountQuotaReader
	notificationEmailService *NotificationEmailService
	pushNotifierMu           sync.RWMutex
	pushNotifier             PushNotifier
	cooldownCacheMu          sync.RWMutex
	cooldownCache            BalanceNotifyCooldownCache
	burnRateMu               sync.RWMutex
	burnRateCache            BalanceBurnRateCache
	channelReaderMu          sync.RWMutex
	channelStatusReader      BalanceNotifyChannelStatusReader
	burnBatchMu              sync.Mutex
	burnBatchPending         map[int64]int64
	burnBatchTimer           *time.Timer
	burnBatchInterval        time.Duration // test hook; 0 means 1s, <0 flushes immediately
	runwayEvalTracker        settlementAlertTracker
	deductionSeen            deductionSeenCache

	// Merge-settlement and repeat low-balance alerts (see balance_notify_settlement.go).
	userReader          balanceNotifyUserReader
	emailAlerts         settlementAlertTracker
	pushAlerts          settlementAlertTracker
	noEmailCache        balanceNotifyNoEmailCache
	insufficientMu      sync.Mutex
	insufficientPending map[int64]struct{}
	clock               func() time.Time // test hook; nil means time.Now
	loadRetryBackoff    time.Duration    // test hook; zero means the default backoff
}

// NewBalanceNotifyService creates a new BalanceNotifyService.
func NewBalanceNotifyService(emailService *email.EmailService, settingRepo SettingRepository, accountRepo AccountQuotaReader) *BalanceNotifyService {
	return &BalanceNotifyService{
		emailService: emailService,
		settingRepo:  settingRepo,
		accountRepo:  accountRepo,
	}
}

func (s *BalanceNotifyService) SetNotificationEmailService(notificationEmailService *NotificationEmailService) {
	s.notificationEmailService = notificationEmailService
}

// SetPushNotifier wires the optional push channel (Bark). Nil disables it.
func (s *BalanceNotifyService) SetPushNotifier(n PushNotifier) {
	if s == nil {
		return
	}
	s.pushNotifierMu.Lock()
	s.pushNotifier = n
	s.pushNotifierMu.Unlock()
}

func (s *BalanceNotifyService) getPushNotifier() PushNotifier {
	if s == nil {
		return nil
	}
	s.pushNotifierMu.RLock()
	n := s.pushNotifier
	s.pushNotifierMu.RUnlock()
	return n
}

// SetCooldownCache wires the cluster cooldown backend (Redis) used to coordinate
// low-balance push and email cooldowns (default 30m, floor 30m) across replicas.
func (s *BalanceNotifyService) SetCooldownCache(cache BalanceNotifyCooldownCache) {
	if s == nil {
		return
	}
	s.cooldownCacheMu.Lock()
	s.cooldownCache = cache
	s.cooldownCacheMu.Unlock()
}

func (s *BalanceNotifyService) getCooldownCache() BalanceNotifyCooldownCache {
	if s == nil {
		return nil
	}
	s.cooldownCacheMu.RLock()
	cache := s.cooldownCache
	s.cooldownCacheMu.RUnlock()
	return cache
}

func (s *BalanceNotifyService) claimLocalPushCooldown(userID int64, now time.Time) bool {
	return s.claimLocalPushCooldownWith(userID, now, balanceLowRepeatPushInterval)
}

func (s *BalanceNotifyService) claimLocalPushCooldownWith(userID int64, now time.Time, cooldown time.Duration) bool {
	if s == nil || s.getPushNotifier() == nil {
		return false
	}
	return s.pushAlerts.claim(userID, now, cooldown)
}

func (s *BalanceNotifyService) claimLocalEmailCooldown(userID int64, now time.Time) bool {
	return s.claimLocalEmailCooldownWith(userID, now, balanceLowRepeatEmailInterval)
}

func (s *BalanceNotifyService) claimLocalEmailCooldownWith(userID int64, now time.Time, cooldown time.Duration) bool {
	if s == nil || s.emailService == nil {
		return false
	}
	return s.emailAlerts.claim(userID, now, cooldown)
}

func (s *BalanceNotifyService) canSendLocalPush(userID int64, now time.Time) bool {
	return s.canSendLocalPushWith(userID, now, balanceLowRepeatPushInterval)
}

func (s *BalanceNotifyService) canSendLocalPushWith(userID int64, now time.Time, cooldown time.Duration) bool {
	if s == nil || s.getPushNotifier() == nil {
		return false
	}
	return !s.pushAlerts.isInCooldown(userID, now, cooldown)
}

func (s *BalanceNotifyService) canSendLocalEmail(userID int64, now time.Time) bool {
	return s.canSendLocalEmailWith(userID, now, balanceLowRepeatEmailInterval)
}

func (s *BalanceNotifyService) canSendLocalEmailWith(userID int64, now time.Time, cooldown time.Duration) bool {
	if s == nil || s.emailService == nil {
		return false
	}
	return !s.emailAlerts.isInCooldown(userID, now, cooldown)
}

func (s *BalanceNotifyService) tryAcquireInsufficientInflight(userID int64) bool {
	if s == nil {
		return false
	}
	s.insufficientMu.Lock()
	defer s.insufficientMu.Unlock()
	if _, busy := s.insufficientPending[userID]; busy {
		return false
	}
	if s.insufficientPending == nil {
		s.insufficientPending = make(map[int64]struct{})
	}
	s.insufficientPending[userID] = struct{}{}
	return true
}

func (s *BalanceNotifyService) releaseInsufficientInflight(userID int64) {
	if s == nil {
		return
	}
	s.insufficientMu.Lock()
	delete(s.insufficientPending, userID)
	s.insufficientMu.Unlock()
}

// InvalidateUserNoEmailCache clears both process-local and cluster negative
// email-recipient cache entries for userID so newly added or verified emails take effect immediately.
func (s *BalanceNotifyService) InvalidateUserNoEmailCache(userID int64) {
	if s == nil {
		return
	}
	s.noEmailCache.delete(userID)
	if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
		ctx, cancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
		_ = ext.ReleaseCooldown(ctx, balanceLowNoEmailRedisPrefix+strconv.FormatInt(userID, 10))
		cancel()
	}
}

func (s *BalanceNotifyService) isNoEmailCached(ctx context.Context, userID int64, now time.Time) bool {
	if s.noEmailCache.has(userID, now) {
		return true
	}
	if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
		has, err := ext.HasCooldown(ctx, balanceLowNoEmailRedisPrefix+strconv.FormatInt(userID, 10))
		if err == nil && has {
			s.noEmailCache.mark(userID, now, balanceNotifyNoEmailCacheTTL)
			return true
		}
	}
	return false
}

func (s *BalanceNotifyService) markNoEmailCached(userID int64, now time.Time) {
	s.noEmailCache.mark(userID, now, balanceNotifyNoEmailCacheTTL)
	if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
		ctx, cancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
		_ = ext.SetShortCooldown(ctx, balanceLowNoEmailRedisPrefix+strconv.FormatInt(userID, 10), balanceNotifyNoEmailCacheTTL)
		cancel()
	}
}

func (s *BalanceNotifyService) clearNoEmailCached(userID int64) {
	s.noEmailCache.delete(userID)
	if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
		ctx, cancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
		_ = ext.ReleaseCooldown(ctx, balanceLowNoEmailRedisPrefix+strconv.FormatInt(userID, 10))
		cancel()
	}
}

// ClearNoEmailCache clears all negative email-recipient cache entries (e.g. after config changes).
func (s *BalanceNotifyService) ClearNoEmailCache() {
	if s == nil {
		return
	}
	s.noEmailCache.clear()
}

func (s *BalanceNotifyService) acquireClusterPushCooldown(ctx context.Context, userID int64, claimedAt time.Time) bool {
	return s.acquireClusterPushCooldownWith(ctx, userID, claimedAt, balanceLowRepeatPushInterval)
}

func (s *BalanceNotifyService) acquireClusterPushCooldownWith(ctx context.Context, userID int64, claimedAt time.Time, cooldown time.Duration) bool {
	cache := s.getCooldownCache()
	if cache == nil {
		return true
	}
	key := balanceLowPushCooldownKeyPrefix + strconv.FormatInt(userID, 10)
	acquired, retryAfter, err := cache.AcquireCooldown(ctx, key, cooldown)
	if err != nil {
		slog.Warn("balance push cluster cooldown unavailable, falling back to local cooldown",
			"user_id", userID, "error", err)
		return true
	}
	if !acquired {
		s.pushAlerts.syncCooldown(userID, claimedAt, s.settlementNow(), cooldown, retryAfter)
		return false
	}
	return true
}

func (s *BalanceNotifyService) acquireClusterEmailCooldown(ctx context.Context, userID int64, claimedAt time.Time) bool {
	return s.acquireClusterEmailCooldownWith(ctx, userID, claimedAt, balanceLowRepeatEmailInterval)
}

func (s *BalanceNotifyService) acquireClusterEmailCooldownWith(ctx context.Context, userID int64, claimedAt time.Time, cooldown time.Duration) bool {
	cache := s.getCooldownCache()
	if cache == nil {
		return true
	}
	key := balanceLowEmailCooldownKeyPrefix + strconv.FormatInt(userID, 10)
	acquired, retryAfter, err := cache.AcquireCooldown(ctx, key, cooldown)
	if err != nil {
		slog.Warn("balance email cluster cooldown unavailable, falling back to local cooldown",
			"user_id", userID, "error", err)
		return true
	}
	if !acquired {
		s.emailAlerts.syncCooldown(userID, claimedAt, s.settlementNow(), cooldown, retryAfter)
		return false
	}
	return true
}

func (s *BalanceNotifyService) releaseClusterEmailCooldown(userID int64) {
	if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
		ctx, cancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
		_ = ext.ReleaseCooldown(ctx, balanceLowEmailCooldownKeyPrefix+strconv.FormatInt(userID, 10))
		cancel()
	}
}

func (s *BalanceNotifyService) applyEmailFailureBackoff(userID int64, claimedAt time.Time, cooldown time.Duration) {
	backoff := balanceLowRetryBackoffTTL
	if backoff > cooldown {
		backoff = cooldown
	}
	s.emailAlerts.syncCooldown(userID, claimedAt, s.settlementNow(), cooldown, backoff)
	if ext, ok := s.getCooldownCache().(balanceNotifyCooldownExt); ok && ext != nil {
		ctx, cancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
		_ = ext.SetShortCooldown(ctx, balanceLowEmailCooldownKeyPrefix+strconv.FormatInt(userID, 10), backoff)
		cancel()
	}
}

// resolveBalanceThreshold returns the effective balance threshold.
// For percentage type, it computes threshold = totalRecharged * percentage / 100.
func resolveBalanceThreshold(threshold float64, thresholdType string, totalRecharged float64) float64 {
	if thresholdType == thresholdTypePercentage && totalRecharged > 0 {
		return totalRecharged * threshold / 100
	}
	return threshold
}

func cloneUserForBalanceNotify(user *User) *User {
	if user == nil {
		return nil
	}
	cloned := *user
	if user.BalanceNotifyThreshold != nil {
		v := *user.BalanceNotifyThreshold
		cloned.BalanceNotifyThreshold = &v
	}
	if user.SubsiteID != nil {
		v := *user.SubsiteID
		cloned.SubsiteID = &v
	}
	if len(user.BalanceNotifyExtraEmails) > 0 {
		cloned.BalanceNotifyExtraEmails = append([]NotifyEmailEntry(nil), user.BalanceNotifyExtraEmails...)
	}
	return &cloned
}

// NotifyInsufficientBalance alerts the user when a request is rejected because
// the balance is already exhausted. Deduction-time notifications never fire for
// that case: the request is rejected before any cost is applied.
//
// It resolves the user's effective custom threshold (instead of the raw global
// default), refreshes live preferences when userReader is wired, and reminds
// via Push (Bark/Feishu/WeCom) and Email at most once per configured cooldown
// (default 30m, hard floor 30m) cluster-wide until the user tops up above threshold.
func (s *BalanceNotifyService) NotifyInsufficientBalance(_ context.Context, user *User) {
	if !s.canNotifyBalance(user) {
		return
	}
	now := s.settlementNow()
	wantPush := s.canSendLocalPush(user.ID, now)
	wantEmail := s.canSendLocalEmail(user.ID, now) && !s.noEmailCache.has(user.ID, now)
	if !wantPush && !wantEmail {
		return
	}
	if !s.tryAcquireInsufficientInflight(user.ID) {
		return
	}
	snapshot := cloneUserForBalanceNotify(user)
	go func() {
		defer func() {
			s.releaseInsufficientInflight(snapshot.ID)
			if r := recover(); r != nil {
				slog.Error("panic in insufficient balance notification", "recover", r)
			}
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), balanceLowInsufficientTimeout)
		defer cancel()

		cfg := s.getBalanceNotifyRuntimeConfig(bgCtx)
		if !cfg.Enabled {
			return
		}
		alertUser := snapshot
		if s.userReader != nil {
			loaded, err := s.userReader.GetByID(bgCtx, snapshot.ID)
			if errors.Is(err, ErrUserNotFound) {
				return
			}
			if err == nil && loaded != nil && loaded.ID == snapshot.ID {
				alertUser = loaded
			}
		}
		if !isUserBalanceAlertEligible(alertUser) {
			return
		}
		effectiveThreshold, ok := resolveUserEffectiveThresholdFromGlobal(alertUser, cfg.Threshold)
		if !ok {
			return
		}
		// Enforce the threshold check unconditionally (both on fresh DB reads and on
		// snapshot fallback when GetByID hits a transient error), BEFORE consuming any
		// local cooldown slot so topped-up users never waste a cooldown window.
		if alertUser.Balance > effectiveThreshold {
			return
		}
		displayBalance := alertUser.Balance
		if displayBalance < 0 {
			displayBalance = 0
		}

		if wantEmail && s.isNoEmailCached(bgCtx, alertUser.ID, s.settlementNow()) {
			wantEmail = false
		}
		claimNow := s.settlementNow()
		needPush := wantPush && s.claimLocalPushCooldownWith(alertUser.ID, claimNow, cfg.Cooldown)
		needEmail := wantEmail && s.claimLocalEmailCooldownWith(alertUser.ID, claimNow, cfg.Cooldown)
		if !needPush && !needEmail {
			return
		}

		// Acquire cluster cooldown locks BEFORE resolving email targets / site names
		// so cooled-down replicas never trigger extra DB/tenant lookups.
		var pushAllowed bool
		if needPush {
			cdCtx, cdCancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
			pushAllowed = s.acquireClusterPushCooldownWith(cdCtx, alertUser.ID, claimNow, cfg.Cooldown)
			cdCancel()
		}
		var emailAllowed bool
		if needEmail {
			cdCtx, cdCancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
			emailAllowed = s.acquireClusterEmailCooldownWith(cdCtx, alertUser.ID, claimNow, cfg.Cooldown)
			cdCancel()
		}

		var emailTarget balanceLowEmailTarget
		if emailAllowed {
			siteName := s.getSiteName(WithoutSubsiteTenant(bgCtx))
			emailTarget = s.resolveBalanceLowEmailTarget(bgCtx, alertUser, siteName, cfg.RechargeURL)
			if len(emailTarget.recipients) == 0 {
				s.emailAlerts.release(alertUser.ID, claimNow)
				s.releaseClusterEmailCooldown(alertUser.ID)
				s.markNoEmailCached(alertUser.ID, s.settlementNow())
				slog.Warn("sendBalanceLowEmails: no recipients", "user_id", alertUser.ID)
				emailAllowed = false
			} else {
				s.clearNoEmailCached(alertUser.ID)
			}
		}

		if pushAllowed {
			pushCtx, pushCancel := context.WithTimeout(context.Background(), balanceLowPushTimeout)
			s.pushUserBalanceLowCtx(pushCtx, alertUser, displayBalance, effectiveThreshold)
			pushCancel()
		}
		if emailAllowed {
			slog.Info("NotifyInsufficientBalance: sending notification",
				"user_id", alertUser.ID, "recipients", emailTarget.recipients, "balance", displayBalance, "threshold", effectiveThreshold)
			sentCount, hadTransientErr := s.sendBalanceLowEmails(emailTarget.recipients, alertUser.ID, alertUser.Username, alertUser.Email, displayBalance, effectiveThreshold, emailTarget.effectiveSiteName, emailTarget.effectiveRecharge, emailTarget.fallbackRechargeURL, emailTarget.subsiteTenant)
			if sentCount == 0 && hadTransientErr {
				s.applyEmailFailureBackoff(alertUser.ID, claimNow, cfg.Cooldown)
			}
		}
	}()
}

// CheckBalanceAfterDeduction checks if balance is at or below threshold after a
// positive deduction, reminding via Push and Email at most once per configured
// cooldown (default 30m, floor 30m) cluster-wide while consuming without recharging.
func (s *BalanceNotifyService) CheckBalanceAfterDeduction(ctx context.Context, user *User, oldBalance, cost float64) {
	s.CheckBalanceAfterDeductionWithKey(ctx, user, oldBalance, cost, "")
}

// CheckBalanceAfterDeductionWithKey records burn-rate spend buckets (even above
// threshold for active opted-in users), evaluates exhaustion countdown tiers
// (60/30/20/10/5m), and checks low-balance alerts governed by a >=30m cooldown.
func (s *BalanceNotifyService) CheckBalanceAfterDeductionWithKey(ctx context.Context, user *User, oldBalance, cost float64, deductionKey string) {
	if !s.canNotifyBalance(user) || cost <= 0 {
		return
	}
	now := s.settlementNow()
	if !s.deductionSeen.claim(strings.TrimSpace(deductionKey), now) {
		return
	}

	// Always record spend for eligible opted-in users (even above threshold) so
	// burn-rate predictions and 60/30/20/10/5m runway warnings stay accurate.
	s.enqueueBurnSpend(user.ID, cost)

	cfg := s.getBalanceNotifyRuntimeConfig(ctx)
	if !cfg.Enabled {
		return
	}
	newBalance := oldBalance - cost
	if newBalance < 0 {
		newBalance = 0
	}

	// Evaluate runway tier asynchronously (never block the billing caller goroutine on Redis I/O).
	effectiveThreshold, ok := resolveUserEffectiveThresholdFromGlobal(user, cfg.Threshold)
	belowThreshold := ok && (oldBalance-cost) <= effectiveThreshold
	checkRunwayAsync := cfg.RunwayEnabled && newBalance > 0 && s.getBurnRateCache() != nil &&
		(belowThreshold || s.runwayEvalTracker.claim(user.ID, now, 15*time.Second))

	if !belowThreshold {
		if checkRunwayAsync {
			snapshot := cloneUserForBalanceNotify(user)
			subsiteTenant, hasSubsiteTenant := SubsiteTenantFromContext(ctx)
			go func() {
				defer func() {
					if r := recover(); r != nil {
						slog.Error("panic in balance runway evaluation", "recover", r)
					}
				}()
				s.flushPendingBurnDeltas()
				bgCtx, bgCancel := context.WithTimeout(context.Background(), balanceLowInsufficientTimeout)
				defer bgCancel()
				if hasSubsiteTenant && subsiteTenant != nil {
					bgCtx = WithSubsiteTenant(bgCtx, subsiteTenant)
				}
				s.evaluateAndNotifyRunway(bgCtx, snapshot, newBalance, cfg, "", subsiteTenant)
			}()
		}
		return
	}

	needPush := s.claimLocalPushCooldownWith(user.ID, now, cfg.Cooldown)
	needEmail := !s.noEmailCache.has(user.ID, now) && s.claimLocalEmailCooldownWith(user.ID, now, cfg.Cooldown)
	if !needPush && !needEmail && !checkRunwayAsync {
		return
	}
	displayBalance := newBalance
	if s.userReader != nil {
		snapshot := cloneUserForBalanceNotify(user)
		subsiteTenant, hasSubsiteTenant := SubsiteTenantFromContext(ctx)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("panic in balance deduction notification", "recover", r)
				}
			}()
			releaseClaimed := func() {
				if needPush {
					s.pushAlerts.release(snapshot.ID, now)
				}
				if needEmail {
					s.emailAlerts.release(snapshot.ID, now)
				}
			}
			loadCtx, loadCancel := context.WithTimeout(context.Background(), settlementLowBalanceLoadTimeout)
			loaded, err := s.userReader.GetByID(loadCtx, snapshot.ID)
			loadCancel()
			if err != nil || loaded == nil || loaded.ID != snapshot.ID {
				// Skip alerting on transient read errors instead of trusting a stale snapshot.
				releaseClaimed()
				if err != nil && !errors.Is(err, ErrUserNotFound) {
					slog.Warn("balance deduction alert skipped: live user load failed", "user_id", snapshot.ID, "error", err)
				}
				return
			}
			alertUser := loaded
			if !isUserBalanceAlertEligible(alertUser) {
				releaseClaimed()
				return
			}
			targetCtx, targetCancel := context.WithTimeout(context.Background(), balanceLowInsufficientTimeout)
			defer targetCancel()
			if hasSubsiteTenant && subsiteTenant != nil {
				targetCtx = WithSubsiteTenant(targetCtx, subsiteTenant)
			}
			if checkRunwayAsync && alertUser.Balance > 0 {
				s.flushPendingBurnDeltas()
				if s.evaluateAndNotifyRunway(targetCtx, alertUser, alertUser.Balance, cfg, "", subsiteTenant) {
					releaseClaimed()
					return
				}
			}
			if !needPush && !needEmail {
				return
			}
			recomputedThreshold, ok := resolveUserEffectiveThresholdFromGlobal(alertUser, cfg.Threshold)
			if !ok || alertUser.Balance > recomputedThreshold {
				releaseClaimed()
				return
			}
			liveBalance := alertUser.Balance
			if liveBalance < 0 {
				liveBalance = 0
			}
			if needEmail && s.isNoEmailCached(targetCtx, alertUser.ID, s.settlementNow()) {
				s.emailAlerts.release(alertUser.ID, now)
				needEmail = false
			}
			if !needPush && !needEmail {
				return
			}
			s.dispatchBalanceLowWithContext(targetCtx, alertUser, liveBalance, recomputedThreshold, "", cfg.RechargeURL, needPush, needEmail, now, now, cfg.Cooldown)
		}()
		return
	}
	if checkRunwayAsync {
		snapshot := cloneUserForBalanceNotify(user)
		subsiteTenant, hasSubsiteTenant := SubsiteTenantFromContext(ctx)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("panic in balance runway evaluation", "recover", r)
				}
			}()
			s.flushPendingBurnDeltas()
			bgCtx, bgCancel := context.WithTimeout(context.Background(), balanceLowInsufficientTimeout)
			defer bgCancel()
			if hasSubsiteTenant && subsiteTenant != nil {
				bgCtx = WithSubsiteTenant(bgCtx, subsiteTenant)
			}
			if s.evaluateAndNotifyRunway(bgCtx, snapshot, displayBalance, cfg, "", subsiteTenant) {
				if needPush {
					s.pushAlerts.release(snapshot.ID, now)
				}
				if needEmail {
					s.emailAlerts.release(snapshot.ID, now)
				}
				return
			}
			if !needPush && !needEmail {
				return
			}
			s.dispatchBalanceLowWithContext(bgCtx, snapshot, displayBalance, effectiveThreshold, "", cfg.RechargeURL, needPush, needEmail, now, now, cfg.Cooldown)
		}()
		return
	}
	s.dispatchBalanceLowWithContext(ctx, user, displayBalance, effectiveThreshold, "", cfg.RechargeURL, needPush, needEmail, now, now, cfg.Cooldown)
}

// balanceNotifyDeductionKey identifies one committed deduction. The billing
// request ID alone can repeat across API keys, so the key ID keeps them apart.
func balanceNotifyDeductionKey(apiKeyID int64, requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return ""
	}
	return strconv.FormatInt(apiKeyID, 10) + ":" + requestID
}

// isUserBalanceAlertEligible reports whether a user is active, unfrozen, and
// opted in to low-balance reminders. Disabled or balance-frozen accounts never
// receive low-balance top-up alerts.
func isUserBalanceAlertEligible(user *User) bool {
	return user != nil && user.BalanceNotifyEnabled && user.Status == StatusActive && !user.BalanceDisabled
}

// canNotifyBalance checks nil guards, user status/freeze eligibility, and opt-in.
func (s *BalanceNotifyService) canNotifyBalance(user *User) bool {
	if s == nil || s.settingRepo == nil || !isUserBalanceAlertEligible(user) {
		return false
	}
	return s.emailService != nil || s.getPushNotifier() != nil
}

// resolveUserEffectiveThreshold reads global + user config, returns the effective threshold
// along with the raw global threshold and recharge URL.
// Returns ok=false when notifications should be skipped.
func (s *BalanceNotifyService) resolveUserEffectiveThreshold(ctx context.Context, user *User) (effectiveThreshold, globalThreshold float64, rechargeURL string, ok bool) {
	globalEnabled, globalThreshold, rechargeURL := s.getBalanceNotifyConfig(ctx)
	if !globalEnabled {
		return 0, 0, "", false
	}
	effectiveThreshold, ok = resolveUserEffectiveThresholdFromGlobal(user, globalThreshold)
	if !ok {
		return 0, 0, "", false
	}
	return effectiveThreshold, globalThreshold, rechargeURL, true
}

func resolveUserEffectiveThresholdFromGlobal(user *User, globalThreshold float64) (float64, bool) {
	threshold := globalThreshold
	if user.BalanceNotifyThreshold != nil {
		threshold = *user.BalanceNotifyThreshold
	}
	if threshold <= 0 {
		return 0, false
	}
	effectiveThreshold := resolveBalanceThreshold(threshold, user.BalanceNotifyThresholdType, user.TotalRecharged)
	if effectiveThreshold <= 0 {
		return 0, false
	}
	return effectiveThreshold, true
}

// crossedDownward returns true when oldV was at-or-above threshold but newV dropped below it.
func crossedDownward(oldV, newV, threshold float64) bool {
	return oldV >= threshold && newV < threshold
}

type balanceLowEmailTarget struct {
	recipients          []string
	effectiveSiteName   string
	effectiveRecharge   string
	fallbackRechargeURL string
	subsiteTenant       *SubsiteTenant
}

func (s *BalanceNotifyService) resolveBalanceLowEmailTarget(ctx context.Context, user *User, siteName, rechargeURL string) balanceLowEmailTarget {
	target := balanceLowEmailTarget{
		recipients:          s.collectRoutableBalanceNotifyRecipients(user),
		effectiveSiteName:   siteName,
		effectiveRecharge:   rechargeURL,
		fallbackRechargeURL: rechargeURL,
	}
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		target.effectiveSiteName = defaultSiteName
		target.effectiveRecharge = ""
		target.fallbackRechargeURL = ""
		if tenant := s.resolveSubsiteTenantForUser(ctx, user); tenant != nil && tenant.IsActive() {
			target.subsiteTenant = tenant
			if name := tenant.DisplayName(); name != "" {
				target.effectiveSiteName = name
			}
			if origin := tenant.Origin(); origin != "" {
				target.effectiveRecharge = origin + "/purchase"
				target.fallbackRechargeURL = target.effectiveRecharge
			}
		}
	}
	return target
}

func (s *BalanceNotifyService) resolveSubsiteTenantForUser(ctx context.Context, user *User) *SubsiteTenant {
	if user == nil || user.SubsiteID == nil || *user.SubsiteID <= 0 {
		return nil
	}
	subID := *user.SubsiteID
	var subSvc *SubsiteService
	if s.notificationEmailService != nil && s.notificationEmailService.subsiteService != nil {
		subSvc = s.notificationEmailService.subsiteService
	} else if s.emailService != nil {
		subSvc = resolveSubsiteServiceFromEmail(s.emailService)
	}
	if subSvc != nil {
		if tenant, ok := subSvc.GetActiveTenantByID(ctx, subID); ok && tenant != nil && tenant.IsActive() {
			return tenant
		}
		return nil
	}
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() && tenant.ID == subID {
		return tenant
	}
	return nil
}

func (s *BalanceNotifyService) dispatchBalanceLowWithContext(ctx context.Context, user *User, newBalance, threshold float64, siteName, rechargeURL string, sendPush, sendEmail bool, pushClaimedAt, emailClaimedAt time.Time, cooldown time.Duration) {
	if cooldown < MinBalanceLowCooldownMinutes*time.Minute {
		cooldown = balanceLowRepeatEmailInterval
	}
	// Acquire cluster cooldowns BEFORE calling resolveBalanceLowEmailTarget / getSiteName
	// so cooled-down replicas skip recipient/tenant lookups.
	var pushAllowed bool
	if sendPush {
		cdCtx, cdCancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
		pushAllowed = s.acquireClusterPushCooldownWith(cdCtx, user.ID, pushClaimedAt, cooldown)
		cdCancel()
	}
	var emailAllowed bool
	if sendEmail {
		cdCtx, cdCancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
		emailAllowed = s.acquireClusterEmailCooldownWith(cdCtx, user.ID, emailClaimedAt, cooldown)
		cdCancel()
	}
	var target balanceLowEmailTarget
	if emailAllowed {
		if siteName == "" {
			siteName = s.getSiteName(WithoutSubsiteTenant(ctx))
		}
		target = s.resolveBalanceLowEmailTarget(ctx, user, siteName, rechargeURL)
		if len(target.recipients) == 0 {
			s.emailAlerts.release(user.ID, emailClaimedAt)
			s.releaseClusterEmailCooldown(user.ID)
			s.markNoEmailCached(user.ID, s.settlementNow())
			slog.Warn("sendBalanceLowEmails: no recipients", "user_id", user.ID)
			emailAllowed = false
		} else {
			s.clearNoEmailCached(user.ID)
		}
	}
	if !pushAllowed && !emailAllowed {
		return
	}
	slog.Info("CheckBalanceAfterDeduction: sending notification",
		"user_id", user.ID, "recipients", target.recipients, "new_balance", newBalance, "threshold", threshold, "push", pushAllowed, "email", emailAllowed)
	userSnapshot := cloneUserForBalanceNotify(user)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in balance notification", "recover", r)
			}
		}()
		// Push first: it reaches a phone/group bot and needs no SMTP configuration.
		if pushAllowed {
			pushCtx, pushCancel := context.WithTimeout(context.Background(), balanceLowPushTimeout)
			s.pushUserBalanceLowCtx(pushCtx, userSnapshot, newBalance, threshold)
			pushCancel()
		}
		if emailAllowed {
			sentCount, hadTransientErr := s.sendBalanceLowEmails(target.recipients, userSnapshot.ID, userSnapshot.Username, userSnapshot.Email, newBalance, threshold, target.effectiveSiteName, target.effectiveRecharge, target.fallbackRechargeURL, target.subsiteTenant)
			if sentCount == 0 && hadTransientErr {
				s.applyEmailFailureBackoff(userSnapshot.ID, emailClaimedAt, cooldown)
			}
		}
	}()
}

func (s *BalanceNotifyService) dispatchLowBalancePushAsync(userID int64, newBalance, threshold float64, claimedAt time.Time) {
	s.dispatchLowBalancePushAsyncWith(userID, newBalance, threshold, claimedAt, balanceLowRepeatPushInterval)
}

func (s *BalanceNotifyService) dispatchLowBalancePushAsyncWith(userID int64, newBalance, threshold float64, claimedAt time.Time, cooldown time.Duration) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in balance push notification", "recover", r)
			}
		}()
		cdCtx, cdCancel := context.WithTimeout(context.Background(), balanceLowCooldownAcquireTimeout)
		allowed := s.acquireClusterPushCooldownWith(cdCtx, userID, claimedAt, cooldown)
		cdCancel()
		if !allowed {
			return
		}
		pushCtx, pushCancel := context.WithTimeout(context.Background(), balanceLowPushTimeout)
		defer pushCancel()
		s.pushUserBalanceLowCtx(pushCtx, &User{ID: userID}, newBalance, threshold)
	}()
}

// pushUserBalanceLow sends the phone push for a low balance with a bounded deadline.
// Push failures are logged, never fatal: the email path still runs.
func (s *BalanceNotifyService) pushUserBalanceLow(user *User, newBalance, threshold float64) {
	ctx, cancel := context.WithTimeout(context.Background(), balanceLowPushTimeout)
	defer cancel()
	s.pushUserBalanceLowCtx(ctx, user, newBalance, threshold)
}

func (s *BalanceNotifyService) pushUserBalanceLowCtx(ctx context.Context, user *User, newBalance, threshold float64) {
	notifier := s.getPushNotifier()
	if notifier == nil {
		return
	}
	body := fmt.Sprintf("当前余额 %.2f，已低于提醒阈值 %.2f，请及时充值", newBalance, threshold)
	if newBalance == threshold {
		body = fmt.Sprintf("当前余额 %.2f，已达到提醒阈值 %.2f，请及时充值", newBalance, threshold)
	}
	err := notifier.PushToUser(ctx, user.ID, "余额不足", body, "balance")
	if err != nil {
		slog.Warn("balance push failed", "user_id", user.ID, "error", err)
	}
}

// quotaDim describes one quota dimension for notification checking.
type quotaDim struct {
	name          string
	enabled       bool
	threshold     float64
	thresholdType string // "fixed" (default) or "percentage"
	currentUsed   float64
	limit         float64
}

// resolvedThreshold converts the user-facing "remaining" threshold into a usage-based trigger point.
// The threshold represents how much quota REMAINS when the alert fires:
//   - Fixed ($): threshold=400, limit=1000 → fires when usage reaches 600 (remaining drops to 400)
//   - Percentage (%): threshold=30, limit=1000 → fires when usage reaches 700 (remaining drops to 30%)
func (d quotaDim) resolvedThreshold() float64 {
	if d.limit <= 0 {
		return 0
	}
	if d.thresholdType == thresholdTypePercentage {
		return d.limit * (1 - d.threshold/100)
	}
	return d.limit - d.threshold
}

// buildQuotaDims returns the three quota dimensions for notification checking.
func buildQuotaDims(account *Account) []quotaDim {
	return []quotaDim{
		{quotaDimDaily, account.GetQuotaNotifyDailyEnabled(), account.GetQuotaNotifyDailyThreshold(), account.GetQuotaNotifyDailyThresholdType(), account.GetQuotaDailyUsed(), account.GetQuotaDailyLimit()},
		{quotaDimWeekly, account.GetQuotaNotifyWeeklyEnabled(), account.GetQuotaNotifyWeeklyThreshold(), account.GetQuotaNotifyWeeklyThresholdType(), account.GetQuotaWeeklyUsed(), account.GetQuotaWeeklyLimit()},
		{quotaDimTotal, account.GetQuotaNotifyTotalEnabled(), account.GetQuotaNotifyTotalThreshold(), account.GetQuotaNotifyTotalThresholdType(), account.GetQuotaUsed(), account.GetQuotaLimit()},
	}
}

// buildQuotaDimsFromState builds quota dimensions using DB transaction state instead of account snapshot.
// Notification settings (enabled, threshold, thresholdType) come from the account; usage values from quotaState.
func buildQuotaDimsFromState(account *Account, state *AccountQuotaState) []quotaDim {
	return []quotaDim{
		{quotaDimDaily, account.GetQuotaNotifyDailyEnabled(), account.GetQuotaNotifyDailyThreshold(), account.GetQuotaNotifyDailyThresholdType(), state.DailyUsed, state.DailyLimit},
		{quotaDimWeekly, account.GetQuotaNotifyWeeklyEnabled(), account.GetQuotaNotifyWeeklyThreshold(), account.GetQuotaNotifyWeeklyThresholdType(), state.WeeklyUsed, state.WeeklyLimit},
		{quotaDimTotal, account.GetQuotaNotifyTotalEnabled(), account.GetQuotaNotifyTotalThreshold(), account.GetQuotaNotifyTotalThresholdType(), state.TotalUsed, state.TotalLimit},
	}
}

// CheckAccountQuotaAfterIncrement checks if any quota dimension crossed above its notify threshold.
// When quotaState is non-nil (from DB transaction RETURNING), it is used directly for threshold
// checking, avoiding a separate DB read. Otherwise it falls back to fetching fresh account data.
func (s *BalanceNotifyService) CheckAccountQuotaAfterIncrement(ctx context.Context, account *Account, cost float64, quotaState *AccountQuotaState) {
	if account == nil || s.emailService == nil || s.settingRepo == nil || cost <= 0 {
		return
	}
	if !s.isAccountQuotaNotifyEnabled(ctx) {
		return
	}
	adminEmails := s.getAccountQuotaNotifyEmails(ctx)
	if len(adminEmails) == 0 {
		return
	}

	siteName := s.getSiteName(WithoutSubsiteTenant(ctx))
	var dims []quotaDim
	if quotaState != nil {
		dims = buildQuotaDimsFromState(account, quotaState)
	} else {
		freshAccount := s.fetchFreshAccount(ctx, account)
		dims = buildQuotaDims(freshAccount)
		account = freshAccount // use fresh data for alert metadata
	}
	s.checkQuotaDimCrossings(account, dims, cost, adminEmails, siteName)
}

// fetchFreshAccount loads the latest account from DB; falls back to the snapshot on error.
func (s *BalanceNotifyService) fetchFreshAccount(ctx context.Context, snapshot *Account) *Account {
	if s.accountRepo == nil {
		return snapshot
	}
	fresh, err := s.accountRepo.GetByID(ctx, snapshot.ID)
	if err != nil {
		slog.Warn("failed to fetch fresh account for quota notify, using snapshot",
			"account_id", snapshot.ID, "error", err)
		return snapshot
	}
	return fresh
}

// checkQuotaDimCrossings iterates pre-built quota dimensions and sends alerts for threshold crossings.
// Pre-increment value is reconstructed as currentUsed - cost to detect the crossing moment.
func (s *BalanceNotifyService) checkQuotaDimCrossings(account *Account, dims []quotaDim, cost float64, adminEmails []string, siteName string) {
	for _, dim := range dims {
		if !dim.enabled || dim.threshold <= 0 {
			continue
		}
		effectiveThreshold := dim.resolvedThreshold()
		if effectiveThreshold <= 0 {
			continue
		}
		newUsed := dim.currentUsed
		oldUsed := dim.currentUsed - cost
		if oldUsed < effectiveThreshold && newUsed >= effectiveThreshold {
			s.asyncSendQuotaAlert(adminEmails, account.ID, account.Name, account.Platform, dim, newUsed, effectiveThreshold, siteName)
		}
	}
}

// asyncSendQuotaAlert sends quota alert email in a goroutine with panic recovery.
func (s *BalanceNotifyService) asyncSendQuotaAlert(adminEmails []string, accountID int64, accountName, platform string, dim quotaDim, newUsed, effectiveThreshold float64, siteName string) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in quota notification", "recover", r)
			}
		}()
		s.sendQuotaAlertEmails(adminEmails, accountID, accountName, platform, dim, newUsed, siteName)
	}()
}

// getBalanceNotifyConfig reads global balance notification settings.
func (s *BalanceNotifyService) getBalanceNotifyConfig(ctx context.Context) (enabled bool, threshold float64, rechargeURL string) {
	cfg := s.getBalanceNotifyRuntimeConfig(ctx)
	return cfg.Enabled, cfg.Threshold, cfg.RechargeURL
}

func (s *BalanceNotifyService) getBalanceNotifyRuntimeConfig(ctx context.Context) balanceNotifyRuntimeConfig {
	cfg := balanceNotifyRuntimeConfig{
		CooldownMinutes: DefaultBalanceLowCooldownMinutes,
		Cooldown:        DefaultBalanceLowCooldownMinutes * time.Minute,
		RunwayEnabled:   true,
		RunwayTiers:     append([]int(nil), DefaultBalanceRunwayTiers...),
	}
	if s == nil || s.settingRepo == nil {
		return cfg
	}
	keys := []string{
		SettingKeyBalanceLowNotifyEnabled,
		SettingKeyBalanceLowNotifyThreshold,
		SettingKeyBalanceLowNotifyRechargeURL,
		SettingKeyBalanceLowNotifyCooldownMinutes,
		SettingKeyBalanceLowNotifyRunwayEnabled,
		SettingKeyBalanceLowNotifyRunwayTiers,
	}
	settings, err := s.settingRepo.GetMultiple(ctx, keys)
	if err != nil {
		return cfg
	}
	cfg.Enabled = settings[SettingKeyBalanceLowNotifyEnabled] == "true"
	if v := settings[SettingKeyBalanceLowNotifyThreshold]; v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 {
			cfg.Threshold = f
		}
	}
	cfg.RechargeURL = settings[SettingKeyBalanceLowNotifyRechargeURL]
	if rawCooldown := strings.TrimSpace(settings[SettingKeyBalanceLowNotifyCooldownMinutes]); rawCooldown != "" {
		if parsed, err := strconv.Atoi(rawCooldown); err == nil {
			cfg.CooldownMinutes = ClampBalanceLowCooldownMinutes(parsed)
			cfg.Cooldown = time.Duration(cfg.CooldownMinutes) * time.Minute
		}
	}
	cfg.RunwayEnabled = !isFalseSettingValue(settings[SettingKeyBalanceLowNotifyRunwayEnabled])
	cfg.RunwayTiers = ParseRunwayTiersCSV(settings[SettingKeyBalanceLowNotifyRunwayTiers])
	return cfg
}

// isAccountQuotaNotifyEnabled checks the global account quota notification toggle.
func (s *BalanceNotifyService) isAccountQuotaNotifyEnabled(ctx context.Context) bool {
	val, err := s.settingRepo.GetValue(ctx, SettingKeyAccountQuotaNotifyEnabled)
	if err != nil {
		return false
	}
	return val == "true"
}

// getAccountQuotaNotifyEmails reads admin notification emails from settings,
// filtering out disabled and unverified entries.
func (s *BalanceNotifyService) getAccountQuotaNotifyEmails(ctx context.Context) []string {
	raw, err := s.settingRepo.GetValue(ctx, SettingKeyAccountQuotaNotifyEmails)
	if err != nil || strings.TrimSpace(raw) == "" || raw == "[]" {
		return nil
	}

	entries := ParseNotifyEmails(raw)
	if len(entries) == 0 {
		return nil
	}

	return filterVerifiedEmails(entries)
}

// getSiteName reads site name from settings with fallback.
func (s *BalanceNotifyService) getSiteName(ctx context.Context) string {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		if name := strings.TrimSpace(tenant.SiteName); name != "" {
			return name
		}
		if domain := strings.TrimSpace(tenant.Domain); domain != "" {
			return domain
		}
		return defaultSiteName
	}
	name, err := s.settingRepo.GetValue(ctx, SettingKeySiteName)
	if err != nil || name == "" {
		return defaultSiteName
	}
	return name
}

// filterVerifiedEmails returns deduplicated, non-disabled, verified emails.
func filterVerifiedEmails(entries []NotifyEmailEntry) []string {
	var recipients []string
	seen := make(map[string]bool)
	for _, entry := range entries {
		if entry.Disabled || !entry.Verified {
			continue
		}
		email := strings.TrimSpace(entry.Email)
		if email == "" {
			continue
		}
		lower := strings.ToLower(email)
		if seen[lower] {
			continue
		}
		seen[lower] = true
		recipients = append(recipients, email)
	}
	return recipients
}

// collectBalanceNotifyRecipients returns verified, non-disabled email recipients.
// Only emails with verified=true and disabled=false are included.
func (s *BalanceNotifyService) collectBalanceNotifyRecipients(user *User) []string {
	return filterVerifiedEmails(BuildNotifyEmailEntries(user))
}

// collectRoutableBalanceNotifyRecipients filters out reserved unroutable synthetic
// domains (*.local, *.test, *.invalid, *.example, localhost) so accounts without
// deliverable email addresses never waste cooldowns, DB reads, or SMTP connections.
func (s *BalanceNotifyService) collectRoutableBalanceNotifyRecipients(user *User) []string {
	all := s.collectBalanceNotifyRecipients(user)
	if len(all) == 0 {
		return nil
	}
	routable := make([]string, 0, len(all))
	for _, addr := range all {
		if email.IsUnroutableSyntheticEmailDomain(addr) {
			continue
		}
		routable = append(routable, addr)
	}
	return routable
}

// sendBalanceLowEmails sends balance low notification to all recipients.
// Returns (sentCount, hadTransientErr) so callers can apply a short retry backoff
// instead of swallowing the entire 30m+ cooldown window when every SMTP attempt fails.
func (s *BalanceNotifyService) sendBalanceLowEmails(recipients []string, userID int64, userName, userEmail string, balance, threshold float64, siteName, rechargeURL, fallbackRechargeURL string, subsiteTenant *SubsiteTenant) (sentCount int, hadTransientErr bool) {
	if s.emailService == nil || len(recipients) == 0 {
		slog.Warn("sendBalanceLowEmails: no recipients", "user_id", userID)
		return 0, false
	}
	displayName := userName
	if displayName == "" {
		displayName = userEmail
	}
	fallbackSubject := fmt.Sprintf("[%s] 余额不足提醒 / Balance Low Alert", sanitizeEmailHeader(siteName))
	fallbackBody := s.buildBalanceLowEmailBody(html.EscapeString(displayName), balance, threshold, html.EscapeString(siteName), fallbackRechargeURL)

	for _, to := range recipients {
		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		if subsiteTenant != nil {
			ctx = WithSubsiteTenant(ctx, subsiteTenant)
		}
		sent, err := sendTemplatedOrFallbackEmail(ctx, s.emailService, s.notificationEmailService, NotificationEmailSendInput{
			Event:          NotificationEmailEventBalanceLow,
			RecipientEmail: to,
			RecipientName:  displayName,
			UserID:         userID,
			// Leave SourceType/SourceID/ReminderKey empty so cooldown-governed
			// >=30-minute reminders do not append unbounded delivery receipt rows to
			// PostgreSQL settings; deduplication is handled by Redis SET NX PX
			// (balance_notify:low_email_cd:<userID>) + the in-process tracker.
			Variables: map[string]string{
				"current_balance": fmt.Sprintf("%.2f", balance),
				"threshold":       fmt.Sprintf("%.2f", threshold),
				"recharge_url":    rechargeURL,
			},
		}, email.TemplatedEmailFallback{
			LogMsg: "template balance low notification failed; falling back to built-in body",
			Build: func() (string, string) {
				return fallbackSubject, fallbackBody
			},
		})
		cancel()
		if err != nil {
			hadTransientErr = true
			slog.Error("failed to send balance low notification", "recipient_hash", notificationEmailHash(to), "user_id", userID, "balance", balance, "error", err)
		} else if sent {
			sentCount++
			slog.Info("balance low notification email sent", "recipient_hash", notificationEmailHash(to), "user_id", userID)
		}
	}
	return sentCount, hadTransientErr
}

// sendQuotaAlertEmails sends quota alert notification to admin emails.
func (s *BalanceNotifyService) sendQuotaAlertEmails(adminEmails []string, accountID int64, accountName, platform string, dim quotaDim, used float64, siteName string) {
	if len(adminEmails) == 0 {
		slog.Warn("sendQuotaAlertEmails: no recipients", "account_id", accountID, "dimension", dim.name)
		return
	}
	dimLabel := quotaDimLabels[dim.name]
	if dimLabel == "" {
		dimLabel = dim.name
	}

	// Format the remaining-based threshold for display
	thresholdDisplay := fmt.Sprintf("$%.2f", dim.threshold)
	if dim.thresholdType == thresholdTypePercentage {
		thresholdDisplay = fmt.Sprintf("%.0f%%", dim.threshold)
	}
	remaining := dim.limit - used
	if remaining < 0 {
		remaining = 0
	}

	fallbackSubject := fmt.Sprintf("[%s] 账号限额告警 / Account Quota Alert - %s", sanitizeEmailHeader(siteName), sanitizeEmailHeader(accountName))
	fallbackBody := s.buildQuotaAlertEmailBody(accountID, html.EscapeString(accountName), html.EscapeString(platform), html.EscapeString(dimLabel), used, dim.limit, remaining, thresholdDisplay, html.EscapeString(siteName))

	for _, to := range adminEmails {
		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		sent, err := sendTemplatedOrFallbackEmail(ctx, s.emailService, s.notificationEmailService, NotificationEmailSendInput{
			Event:          NotificationEmailEventAccountQuotaAlert,
			RecipientEmail: to,
			RecipientName:  email.EmailRecipientName(to),
			SourceType:     "account_quota",
			SourceID:       fmt.Sprintf("%d-%s", accountID, dim.name),
			ReminderKey:    time.Now().UTC().Format("2006-01-02"),
			Variables: map[string]string{
				"account_id":      strconv.FormatInt(accountID, 10),
				"account_name":    accountName,
				"platform":        platform,
				"quota_dimension": dimLabel,
				"quota_used":      fmt.Sprintf("%.2f", used),
				"quota_limit":     fmt.Sprintf("%.2f", dim.limit),
				"quota_remaining": fmt.Sprintf("%.2f", remaining),
				"quota_threshold": thresholdDisplay,
			},
		}, email.TemplatedEmailFallback{
			LogMsg:  "template account quota alert failed; falling back to built-in body",
			LogArgs: []any{"account_id", accountID, "dimension", dim.name},
			Build: func() (string, string) {
				return fallbackSubject, fallbackBody
			},
		})
		cancel()
		if err != nil {
			slog.Warn("failed to send account quota alert notification", "recipient_hash", notificationEmailHash(to), "account_id", accountID, "dimension", dim.name, "error", err)
		} else if sent {
			slog.Info("account quota alert notification email sent", "recipient_hash", notificationEmailHash(to), "account_id", accountID, "dimension", dim.name)
		}
	}
}

// sanitizeEmailHeader removes CR/LF characters to prevent SMTP header injection.
func sanitizeEmailHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

// balanceLowEmailTemplate is the HTML template for balance low notifications.
// Format args: siteName, userName, userName, balance, threshold, threshold.
// The recharge button is appended dynamically when rechargeURL is set.
const balanceLowEmailTemplate = `<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; background-color: #f5f5f5; margin: 0; padding: 20px; }
        .container { max-width: 600px; margin: 0 auto; background-color: #fff; border-radius: 8px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.1); }
        .header { background: linear-gradient(135deg, #f59e0b 0%%, #d97706 100%%); color: white; padding: 30px; text-align: center; }
        .header h1 { margin: 0; font-size: 24px; }
        .content { padding: 40px 30px; text-align: center; }
        .balance { font-size: 36px; font-weight: bold; color: #dc2626; margin: 20px 0; }
        .info { color: #666; font-size: 14px; line-height: 1.6; margin-top: 20px; }
        .recharge-btn { display: inline-block; margin-top: 24px; padding: 12px 32px; background: linear-gradient(135deg, #f59e0b 0%%, #d97706 100%%); color: #fff; text-decoration: none; border-radius: 6px; font-size: 16px; font-weight: bold; }
        .footer { background-color: #f8f9fa; padding: 20px; text-align: center; color: #999; font-size: 12px; }
    </style>
</head>
<body>
    <div class="container">
        <div class="header"><h1>%s</h1></div>
        <div class="content">
            <p style="font-size: 18px; color: #333;">%s，您的余额不足</p>
            <p style="color: #666;">Dear %s, your balance is running low</p>
            <div class="balance">$%.2f</div>
            <div class="info">
                <p>您的账户余额已低于提醒阈值 <strong>$%.2f</strong>。</p>
                <p>Your account balance has fallen below the alert threshold of <strong>$%.2f</strong>.</p>
                <p>请及时充值以免服务中断。</p>
                <p>Please top up to avoid service interruption.</p>
            </div>
            %s
        </div>
        <div class="footer"><p>此邮件由系统自动发送，请勿回复。</p></div>
    </div>
</body>
</html>`

// quotaAlertEmailTemplate is the HTML template for account quota alert notifications.
// Format args: siteName, accountID, accountName, platform, dimLabel, used, limitStr, remaining, thresholdDisplay.
const quotaAlertEmailTemplate = `<!DOCTYPE html>
<html>
<head>
    <meta charset="UTF-8">
    <style>
        body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; background-color: #f5f5f5; margin: 0; padding: 20px; }
        .container { max-width: 600px; margin: 0 auto; background-color: #fff; border-radius: 8px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.1); }
        .header { background: linear-gradient(135deg, #ef4444 0%%, #dc2626 100%%); color: white; padding: 30px; text-align: center; }
        .header h1 { margin: 0; font-size: 24px; }
        .content { padding: 40px 30px; }
        .metric { display: flex; justify-content: space-between; padding: 12px 0; border-bottom: 1px solid #eee; }
        .metric-label { color: #666; }
        .metric-value { font-weight: bold; color: #333; }
        .info { color: #666; font-size: 14px; line-height: 1.6; margin-top: 20px; text-align: center; }
        .footer { background-color: #f8f9fa; padding: 20px; text-align: center; color: #999; font-size: 12px; }
    </style>
</head>
<body>
    <div class="container">
        <div class="header"><h1>%s</h1></div>
        <div class="content">
            <p style="font-size: 18px; color: #333; text-align: center;">账号限额告警 / Account Quota Alert</p>
            <div class="metric"><span class="metric-label">账号 ID / Account ID</span><span class="metric-value">#%d</span></div>
            <div class="metric"><span class="metric-label">账号 / Account</span><span class="metric-value">%s</span></div>
            <div class="metric"><span class="metric-label">平台 / Platform</span><span class="metric-value">%s</span></div>
            <div class="metric"><span class="metric-label">维度 / Dimension</span><span class="metric-value">%s</span></div>
            <div class="metric"><span class="metric-label">已使用 / Used</span><span class="metric-value">$%.2f</span></div>
            <div class="metric"><span class="metric-label">限额 / Limit</span><span class="metric-value">%s</span></div>
            <div class="metric"><span class="metric-label">剩余额度 / Remaining</span><span class="metric-value">$%.2f</span></div>
            <div class="metric"><span class="metric-label">提醒阈值 / Alert Threshold</span><span class="metric-value">%s</span></div>
            <div class="info">
                <p>账号剩余额度已低于提醒阈值，请及时关注。</p>
                <p>Account remaining quota has fallen below the alert threshold.</p>
            </div>
        </div>
        <div class="footer"><p>此邮件由系统自动发送，请勿回复。</p></div>
    </div>
</body>
</html>`

// buildBalanceLowEmailBody builds HTML email for balance low notification.
func (s *BalanceNotifyService) buildBalanceLowEmailBody(userName string, balance, threshold float64, siteName, rechargeURL string) string {
	rechargeBlock := ""
	if rechargeURL != "" {
		rechargeBlock = fmt.Sprintf(`<a href="%s" class="recharge-btn">立即充值 / Top Up Now</a>`, html.EscapeString(rechargeURL))
	}
	return fmt.Sprintf(balanceLowEmailTemplate, siteName, userName, userName, balance, threshold, threshold, rechargeBlock)
}

// buildQuotaAlertEmailBody builds HTML email for account quota alert.
func (s *BalanceNotifyService) buildQuotaAlertEmailBody(accountID int64, accountName, platform, dimLabel string, used, limit, remaining float64, thresholdDisplay, siteName string) string {
	limitStr := fmt.Sprintf("$%.2f", limit)
	if limit <= 0 {
		limitStr = "无限制 / Unlimited"
	}
	return fmt.Sprintf(quotaAlertEmailTemplate, siteName, accountID, accountName, platform, dimLabel, used, limitStr, remaining, thresholdDisplay)
}
