package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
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

	// balanceLowRepeatPushInterval is the minimum interval between consecutive
	// Bark phone pushes while a user remains below their balance threshold.
	balanceLowRepeatPushInterval = time.Minute
	// balanceLowPushCooldownKeyPrefix coordinates the 1-minute Bark push cadence
	// across multiple gateway replicas via Redis SET NX PX.
	balanceLowPushCooldownKeyPrefix = "balance_notify:low_push_cd:"
	// balanceLowInsufficientTimeout bounds async DB/Redis lookups triggered by
	// 429 insufficient-balance rejections so auth responses never stall.
	balanceLowInsufficientTimeout = 5 * time.Second
	// balanceLowPushTimeout bounds each Bark push delivery (DB key read + HTTP POST),
	// matching the Bark HTTP client's 10-second timeout so stalled lookups never pile up.
	balanceLowPushTimeout = 10 * time.Second
	// insufficientBalanceNotifyInterval dedupes rejection-triggered emails per user.
	insufficientBalanceNotifyInterval = 24 * time.Hour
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
	emailService             *EmailService
	settingRepo              SettingRepository
	accountRepo              AccountQuotaReader
	notificationEmailService *NotificationEmailService
	pushNotifierMu           sync.RWMutex
	pushNotifier             PushNotifier
	cooldownCacheMu          sync.RWMutex
	cooldownCache            BalanceNotifyCooldownCache

	// Merge-settlement and repeat low-balance alerts (see balance_notify_settlement.go).
	userReader              balanceNotifyUserReader
	settlementAlerts        settlementAlertTracker
	pushAlerts              settlementAlertTracker
	insufficientEmailVeto   settlementAlertTracker
	insufficientEmailAlerts settlementAlertTracker
	clock                   func() time.Time // test hook; nil means time.Now
	loadRetryBackoff        time.Duration    // test hook; zero means the default backoff
}

// NewBalanceNotifyService creates a new BalanceNotifyService.
func NewBalanceNotifyService(emailService *EmailService, settingRepo SettingRepository, accountRepo AccountQuotaReader) *BalanceNotifyService {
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

// SetCooldownCache wires the cluster cooldown backend (Redis) used to keep
// low-balance Bark pushes at most once per minute across replicas.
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
	if s == nil || s.getPushNotifier() == nil {
		return false
	}
	return s.pushAlerts.claim(userID, now, balanceLowRepeatPushInterval)
}

func (s *BalanceNotifyService) acquireClusterPushCooldown(ctx context.Context, userID int64, claimedAt time.Time) bool {
	cache := s.getCooldownCache()
	if cache == nil {
		return true
	}
	key := balanceLowPushCooldownKeyPrefix + strconv.FormatInt(userID, 10)
	acquired, retryAfter, err := cache.AcquireCooldown(ctx, key, balanceLowRepeatPushInterval)
	if err != nil {
		slog.Warn("balance push cluster cooldown unavailable, falling back to local cooldown",
			"user_id", userID, "error", err)
		return true
	}
	if !acquired {
		s.pushAlerts.syncCooldown(userID, claimedAt, s.settlementNow(), balanceLowRepeatPushInterval, retryAfter)
		return false
	}
	return true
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
// default), refreshes live preferences when userReader is wired, pushes via
// Bark at most once per minute cluster-wide, and keeps rejection emails deduped.
func (s *BalanceNotifyService) NotifyInsufficientBalance(_ context.Context, user *User) {
	if !s.canNotifyBalance(user) {
		return
	}
	now := s.settlementNow()
	needPush := s.claimLocalPushCooldown(user.ID, now)
	needEmail := s.emailService != nil &&
		!s.insufficientEmailVeto.inCooldown(user.ID, now, balanceLowRepeatPushInterval) &&
		s.insufficientEmailAlerts.claim(user.ID, now, insufficientBalanceNotifyInterval)
	if !needPush && !needEmail {
		return
	}
	snapshot := cloneUserForBalanceNotify(user)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in insufficient balance notification", "recover", r)
			}
		}()
		bgCtx, cancel := context.WithTimeout(context.Background(), balanceLowInsufficientTimeout)
		defer cancel()

		vetoEmail := func() {
			if needEmail {
				s.insufficientEmailAlerts.release(snapshot.ID, now)
				s.insufficientEmailVeto.claim(snapshot.ID, now, balanceLowRepeatPushInterval)
			}
		}

		globalEnabled, globalThreshold, rechargeURL := s.getBalanceNotifyConfig(bgCtx)
		if !globalEnabled {
			vetoEmail()
			return
		}
		alertUser := snapshot
		freshLoaded := false
		if s.userReader != nil {
			loaded, err := s.userReader.GetByID(bgCtx, snapshot.ID)
			if errors.Is(err, ErrUserNotFound) {
				vetoEmail()
				return
			}
			if err == nil && loaded != nil && loaded.ID == snapshot.ID {
				alertUser = loaded
				freshLoaded = true
			}
		}
		if !alertUser.BalanceNotifyEnabled {
			vetoEmail()
			return
		}
		effectiveThreshold, ok := resolveUserEffectiveThresholdFromGlobal(alertUser, globalThreshold)
		if !ok {
			vetoEmail()
			return
		}
		if freshLoaded && alertUser.Balance >= effectiveThreshold {
			vetoEmail()
			return
		}
		displayBalance := alertUser.Balance
		if displayBalance < 0 {
			displayBalance = 0
		}
		if needPush && s.acquireClusterPushCooldown(bgCtx, alertUser.ID, now) {
			pushCtx, pushCancel := context.WithTimeout(context.Background(), balanceLowPushTimeout)
			s.pushUserBalanceLowCtx(pushCtx, alertUser, displayBalance, effectiveThreshold)
			pushCancel()
		}
		if needEmail {
			siteName := s.getSiteName(WithoutSubsiteTenant(bgCtx))
			if !s.sendBalanceLowEmailWithContextSync(bgCtx, alertUser, displayBalance, effectiveThreshold, siteName, rechargeURL, "") {
				vetoEmail()
			}
		}
	}()
}

// CheckBalanceAfterDeduction checks if balance is below threshold after deduction.
// Email alerts fire on downward crossing; Bark phone pushes remind every 1 minute
// while the user continues consuming below threshold.
func (s *BalanceNotifyService) CheckBalanceAfterDeduction(ctx context.Context, user *User, oldBalance, cost float64) {
	s.CheckBalanceAfterDeductionWithKey(ctx, user, oldBalance, cost, "")
}

// CheckBalanceAfterDeductionWithKey is CheckBalanceAfterDeduction with the
// committed deduction identity. The identity scopes the delivery dedup key, so
// a later deduction that crosses the threshold again alerts even on the same
// UTC day, while a replay of the same deduction stays deduplicated.
func (s *BalanceNotifyService) CheckBalanceAfterDeductionWithKey(ctx context.Context, user *User, oldBalance, cost float64, deductionKey string) {
	if !s.canNotifyBalance(user) {
		return
	}
	effectiveThreshold, rechargeURL, ok := s.resolveUserEffectiveThreshold(ctx, user)
	if !ok {
		return
	}
	newBalance := oldBalance - cost
	if newBalance >= effectiveThreshold {
		return
	}
	crossed := crossedDownward(oldBalance, newBalance, effectiveThreshold)
	now := s.settlementNow()
	needPush := s.claimLocalPushCooldown(user.ID, now)
	needEmail := crossed && s.emailService != nil
	if !needPush && !needEmail {
		return
	}
	if needEmail {
		siteName := s.getSiteName(WithoutSubsiteTenant(ctx))
		s.dispatchBalanceLowWithContext(ctx, user, newBalance, effectiveThreshold, siteName, rechargeURL, deductionKey, needPush, true, now)
		return
	}
	s.dispatchLowBalancePushAsync(user.ID, newBalance, effectiveThreshold, now)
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

// balanceLowReminderKey scopes the balance-low delivery dedup. A deduction key
// gives every newly committed crossing its own stable reminder key; callers
// without one keep the historical per-UTC-day behavior.
func balanceLowReminderKey(deductionKey string) string {
	deductionKey = strings.TrimSpace(deductionKey)
	if deductionKey == "" {
		return time.Now().UTC().Format("2006-01-02")
	}
	sum := sha256.Sum256([]byte(deductionKey))
	return "deduction:" + hex.EncodeToString(sum[:])
}

// canNotifyBalance checks nil guards and user-level toggle.
func (s *BalanceNotifyService) canNotifyBalance(user *User) bool {
	if s == nil || user == nil || s.settingRepo == nil {
		return false
	}
	if s.emailService == nil && s.getPushNotifier() == nil {
		return false
	}
	return user.BalanceNotifyEnabled
}

// resolveUserEffectiveThreshold reads global + user config, returns the effective threshold.
// Returns ok=false when notifications should be skipped.
func (s *BalanceNotifyService) resolveUserEffectiveThreshold(ctx context.Context, user *User) (effectiveThreshold float64, rechargeURL string, ok bool) {
	globalEnabled, globalThreshold, rechargeURL := s.getBalanceNotifyConfig(ctx)
	if !globalEnabled {
		return 0, "", false
	}
	effectiveThreshold, ok = resolveUserEffectiveThresholdFromGlobal(user, globalThreshold)
	if !ok {
		return 0, "", false
	}
	return effectiveThreshold, rechargeURL, true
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
		recipients:          s.collectBalanceNotifyRecipients(user),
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
		subSvc = s.emailService.resolveSubsiteService()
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

func (s *BalanceNotifyService) sendBalanceLowEmailWithContextSync(ctx context.Context, user *User, newBalance, threshold float64, siteName, rechargeURL, deductionKey string) bool {
	target := s.resolveBalanceLowEmailTarget(ctx, user, siteName, rechargeURL)
	if len(target.recipients) == 0 {
		slog.Warn("sendBalanceLowEmails: no recipients", "user_id", user.ID)
		return false
	}
	slog.Info("CheckBalanceAfterDeduction: sending notification",
		"user_id", user.ID, "recipients", target.recipients, "new_balance", newBalance, "threshold", threshold)
	s.sendBalanceLowEmails(target.recipients, user.ID, user.Username, user.Email, newBalance, threshold, target.effectiveSiteName, target.effectiveRecharge, target.fallbackRechargeURL, deductionKey, target.subsiteTenant)
	return true
}

func (s *BalanceNotifyService) dispatchBalanceLowWithContext(ctx context.Context, user *User, newBalance, threshold float64, siteName, rechargeURL, deductionKey string, sendPush, sendEmail bool, pushClaimedAt time.Time) {
	var target balanceLowEmailTarget
	if sendEmail {
		target = s.resolveBalanceLowEmailTarget(ctx, user, siteName, rechargeURL)
	}
	slog.Info("CheckBalanceAfterDeduction: sending notification",
		"user_id", user.ID, "recipients", target.recipients, "new_balance", newBalance, "threshold", threshold, "push", sendPush, "email", sendEmail)
	userSnapshot := cloneUserForBalanceNotify(user)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in balance notification", "recover", r)
			}
		}()
		// Push first: it reaches a phone and needs no SMTP configuration.
		if sendPush {
			cdCtx, cdCancel := context.WithTimeout(context.Background(), balanceLowInsufficientTimeout)
			allowed := s.acquireClusterPushCooldown(cdCtx, userSnapshot.ID, pushClaimedAt)
			cdCancel()
			if allowed {
				pushCtx, pushCancel := context.WithTimeout(context.Background(), balanceLowPushTimeout)
				s.pushUserBalanceLowCtx(pushCtx, userSnapshot, newBalance, threshold)
				pushCancel()
			}
		}
		if sendEmail {
			s.sendBalanceLowEmails(target.recipients, userSnapshot.ID, userSnapshot.Username, userSnapshot.Email, newBalance, threshold, target.effectiveSiteName, target.effectiveRecharge, target.fallbackRechargeURL, deductionKey, target.subsiteTenant)
		}
	}()
}

func (s *BalanceNotifyService) dispatchLowBalancePushAsync(userID int64, newBalance, threshold float64, claimedAt time.Time) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in balance push notification", "recover", r)
			}
		}()
		cdCtx, cdCancel := context.WithTimeout(context.Background(), balanceLowInsufficientTimeout)
		allowed := s.acquireClusterPushCooldown(cdCtx, userID, claimedAt)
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
	err := notifier.PushToUser(ctx, user.ID,
		"余额不足",
		fmt.Sprintf("当前余额 %.2f，已低于提醒阈值 %.2f，请及时充值", newBalance, threshold),
		"balance")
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
	keys := []string{SettingKeyBalanceLowNotifyEnabled, SettingKeyBalanceLowNotifyThreshold, SettingKeyBalanceLowNotifyRechargeURL}
	settings, err := s.settingRepo.GetMultiple(ctx, keys)
	if err != nil {
		return false, 0, ""
	}
	enabled = settings[SettingKeyBalanceLowNotifyEnabled] == "true"
	if v := settings[SettingKeyBalanceLowNotifyThreshold]; v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			threshold = f
		}
	}
	rechargeURL = settings[SettingKeyBalanceLowNotifyRechargeURL]
	return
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

// sendBalanceLowEmails sends balance low notification to all recipients.
func (s *BalanceNotifyService) sendBalanceLowEmails(recipients []string, userID int64, userName, userEmail string, balance, threshold float64, siteName, rechargeURL, fallbackRechargeURL, deductionKey string, subsiteTenant *SubsiteTenant) {
	if s.emailService == nil || len(recipients) == 0 {
		slog.Warn("sendBalanceLowEmails: no recipients", "user_id", userID)
		return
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
			SourceType:     "balance_low",
			SourceID:       firstNonEmpty(strconv.FormatInt(userID, 10), userEmail),
			ReminderKey:    balanceLowReminderKey(deductionKey),
			Variables: map[string]string{
				"current_balance": fmt.Sprintf("%.2f", balance),
				"threshold":       fmt.Sprintf("%.2f", threshold),
				"recharge_url":    rechargeURL,
			},
		}, templatedEmailFallback{
			LogMsg: "template balance low notification failed; falling back to built-in body",
			Build: func() (string, string) {
				return fallbackSubject, fallbackBody
			},
		})
		cancel()
		if err != nil {
			slog.Warn("failed to send balance low notification", "recipient_hash", notificationEmailHash(to), "user_id", userID, "balance", balance, "error", err)
		} else if sent {
			slog.Info("balance low notification email sent", "recipient_hash", notificationEmailHash(to), "user_id", userID)
		}
	}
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
			RecipientName:  emailRecipientName(to),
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
		}, templatedEmailFallback{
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
