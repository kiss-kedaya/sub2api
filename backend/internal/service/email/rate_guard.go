package email

import (
	"context"
	"log/slog"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	emailGuardCyberPolicyDefaultCooldown = 6 * time.Hour
	emailGuardCyberPolicyDailyCap        = 2

	emailGuardViolationDefaultCooldown = 2 * time.Hour
	emailGuardViolationDailyCap        = 4

	emailGuardAccountDisabledCooldown = 24 * time.Hour
	emailGuardAccountDisabledDailyCap = 1

	emailGuardGroupWatchCooldown = 30 * time.Minute

	emailGuardOpsAlertCooldown  = 10 * time.Minute
	emailGuardOpsAlertHourlyCap = 12

	EmailGuardUpstreamBalanceAlertHourlyCap = 6
	EmailGuardSubsiteAlertHourlyCap         = 20
	EmailGuardSubsiteAlertDailyCap          = 60

	EmailGuardGlobalNonTransactionalDailyCap = 10
	emailGuardDayWindow                      = 24 * time.Hour

	emailGuardInProcessMaxEntries = 10000
)

// emailCooldownCache is optionally implemented by EmailCache backends (Redis)
// to share notification email cooldowns and rolling caps across API instances.
type emailCooldownCache interface {
	CheckAndAcquireEmailGuard(
		ctx context.Context,
		cooldownKey string,
		cooldownTTL time.Duration,
		eventCapKey string,
		eventCapWindow time.Duration,
		eventCap int,
		globalCapKey string,
		globalCapWindow time.Duration,
		globalCap int,
	) (allowed bool, reason string, err error)
}

// IsTransactionalEmailEvent reports whether the notification email event is a
// transactional user/security/billing email that must never be suppressed by
// the notification frequency guard.
func IsTransactionalEmailEvent(event string) bool {
	switch strings.ToLower(strings.TrimSpace(event)) {
	case NotificationEmailEventAuthVerifyCode,
		NotificationEmailEventAuthPasswordReset,
		NotificationEmailEventNotificationEmailVerifyCode,
		NotificationEmailEventAdminSecurityTwoFactorReset,
		NotificationEmailEventBalanceRechargeSuccess,
		NotificationEmailEventSubscriptionPurchaseSuccess,
		NotificationEmailEventTicketReply,
		NotificationEmailEventTicketAdminNotify,
		NotificationEmailEventSubsiteApplicationApproved:
		return true
	default:
		return false
	}
}

// IsUnroutableSyntheticEmailDomain reports whether recipient uses a reserved
// synthetic/local domain (*.local, *.invalid, *.test, *.example, localhost)
// that can never receive external mail and should be fast-skipped for
// non-transactional notifications before dialing SMTP.
func IsUnroutableSyntheticEmailDomain(recipient string) bool {
	addr := strings.TrimSpace(recipient)
	if addr == "" {
		return false
	}
	if parsed, err := mail.ParseAddress(addr); err == nil && strings.TrimSpace(parsed.Address) != "" {
		addr = strings.TrimSpace(parsed.Address)
	}
	at := strings.LastIndexByte(addr, '@')
	if at < 0 || at >= len(addr)-1 {
		return false
	}
	domain := strings.ToLower(strings.TrimRight(strings.TrimSpace(addr[at+1:]), "."))
	if domain == "" {
		return false
	}
	switch domain {
	case "localhost", "local", "invalid", "test", "example":
		return true
	}
	return strings.HasSuffix(domain, ".local") ||
		strings.HasSuffix(domain, ".invalid") ||
		strings.HasSuffix(domain, ".test") ||
		strings.HasSuffix(domain, ".example")
}

type emailRatePolicy struct {
	Transactional  bool
	Cooldown       time.Duration
	ScopeByKey     bool
	EventCap       int
	EventCapWindow time.Duration
	ApplyGlobalCap bool
}

func emailRatePolicyForEvent(event string) emailRatePolicy {
	normalized := strings.ToLower(strings.TrimSpace(event))
	if IsTransactionalEmailEvent(normalized) {
		return emailRatePolicy{Transactional: true}
	}
	switch normalized {
	case NotificationEmailEventCyberPolicyNotice:
		return emailRatePolicy{
			Cooldown:       emailGuardCyberPolicyDefaultCooldown,
			EventCap:       emailGuardCyberPolicyDailyCap,
			EventCapWindow: emailGuardDayWindow,
			ApplyGlobalCap: true,
		}
	case NotificationEmailEventContentModerationViolation:
		return emailRatePolicy{
			Cooldown:       emailGuardViolationDefaultCooldown,
			EventCap:       emailGuardViolationDailyCap,
			EventCapWindow: emailGuardDayWindow,
			ApplyGlobalCap: true,
		}
	case NotificationEmailEventContentModerationDisabled:
		return emailRatePolicy{
			Cooldown:       emailGuardAccountDisabledCooldown,
			EventCap:       emailGuardAccountDisabledDailyCap,
			EventCapWindow: emailGuardDayWindow,
			ApplyGlobalCap: true,
		}
	case NotificationEmailEventGroupWatchStatusBlack,
		NotificationEmailEventGroupWatchStatusGreen,
		NotificationEmailEventGroupWatchPriceChanged:
		return emailRatePolicy{
			Cooldown:       emailGuardGroupWatchCooldown,
			ScopeByKey:     true,
			ApplyGlobalCap: true,
		}
	case NotificationEmailEventBalanceLow:
		// 30-minute (configurable >=30m) repeat low-balance reminders are coordinated
		// per user by BalanceNotifyService's local + Redis cluster cooldown; keep them
		// out of the 10/day global non-transactional cap while preserving synthetic
		// domain fast-skip and user unsubscribe preferences.
		return emailRatePolicy{
			ApplyGlobalCap: false,
		}
	case NotificationEmailEventBalanceRunway:
		// Countdown runway warnings (60/30/20/10/5m) are strictly once-per-tier via
		// Redis Lua CAS; exempt them from the 10/day global cap while keeping a
		// generous 12/hr per-recipient safety cap.
		return emailRatePolicy{
			EventCap:       12,
			EventCapWindow: time.Hour,
			ApplyGlobalCap: false,
		}
	case NotificationEmailEventOpsAlert:
		return emailRatePolicy{
			Cooldown:       emailGuardOpsAlertCooldown,
			ScopeByKey:     true,
			EventCap:       emailGuardOpsAlertHourlyCap,
			EventCapWindow: time.Hour,
			ApplyGlobalCap: false,
		}
	case NotificationEmailEventUpstreamBalanceAlert:
		// Per-account cooldown, per-(subsite, recipient) cooldown, per-subsite
		// hourly/daily quotas, and the 6/hr per-recipient cap already throttle
		// upstream balance alerts; keep them out of the 10/day global cap so
		// unrelated non-transactional emails never silently silence alerts.
		return emailRatePolicy{
			EventCap:       EmailGuardUpstreamBalanceAlertHourlyCap,
			EventCapWindow: time.Hour,
			ApplyGlobalCap: false,
		}
	default:
		return emailRatePolicy{
			ApplyGlobalCap: true,
		}
	}
}

func resolveEmailGuardScope(input NotificationSendInput) string {
	if scope := strings.TrimSpace(input.CooldownScope); scope != "" {
		return scope
	}
	event := strings.ToLower(strings.TrimSpace(input.Event))
	switch event {
	case NotificationEmailEventGroupWatchStatusBlack,
		NotificationEmailEventGroupWatchStatusGreen,
		NotificationEmailEventGroupWatchPriceChanged:
		if sid := strings.TrimSpace(input.SourceID); sid != "" {
			if groupID, _, ok := strings.Cut(sid, ":"); ok && strings.TrimSpace(groupID) != "" {
				return strings.TrimSpace(groupID)
			}
			return sid
		}
		if input.Variables != nil {
			if g := strings.TrimSpace(input.Variables["group_name"]); g != "" {
				return g
			}
		}
	case NotificationEmailEventOpsAlert:
		if input.Variables != nil {
			if r := strings.TrimSpace(input.Variables["rule_name"]); r != "" {
				return r
			}
		}
		if sid := strings.TrimSpace(input.SourceID); sid != "" {
			return sid
		}
	}
	return strings.TrimSpace(input.SourceID)
}

type emailGuardCounter struct {
	count     int
	expiresAt time.Time
}

// RateGuard coordinates per-recipient and per-subsite notification email
// cooldowns and rolling send caps (Redis-first with bounded in-process fallback).
type RateGuard struct {
	mu        sync.Mutex
	cooldowns map[string]time.Time
	counters  map[string]*emailGuardCounter
	now       func() time.Time
}

// NewRateGuard creates an in-process RateGuard instance.
func NewRateGuard() *RateGuard {
	return &RateGuard{
		cooldowns: make(map[string]time.Time),
		counters:  make(map[string]*emailGuardCounter),
		now:       time.Now,
	}
}

// SetNowFunc overrides the clock function (intended for tests).
func (g *RateGuard) SetNowFunc(fn func() time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.now = fn
	g.mu.Unlock()
}

func (g *RateGuard) currentTime() time.Time {
	if g != nil {
		g.mu.Lock()
		fn := g.now
		g.mu.Unlock()
		if fn != nil {
			return fn()
		}
	}
	return time.Now()
}

// Allow checks and acquires cooldown/event/global caps for a notification email.
func (g *RateGuard) Allow(ctx context.Context, cache EmailCache, input NotificationSendInput) (bool, string) {
	event := strings.ToLower(strings.TrimSpace(input.Event))
	recipient := strings.TrimSpace(input.RecipientEmail)
	if recipient == "" {
		return false, "empty_recipient"
	}

	policy := emailRatePolicyForEvent(event)
	if policy.Transactional {
		return true, "transactional"
	}
	if IsUnroutableSyntheticEmailDomain(recipient) {
		return false, "synthetic_domain"
	}

	cooldown := policy.Cooldown
	if input.CooldownOverride > 0 {
		cooldown = input.CooldownOverride
	}

	rcptHash := notificationEmailHash(recipient)
	if rcptHash == "" {
		return false, "empty_recipient"
	}

	var cooldownKey string
	if cooldown > 0 {
		if policy.ScopeByKey {
			scope := resolveEmailGuardScope(input)
			if scope != "" {
				cooldownKey = "email_guard:cd:" + event + ":" + rcptHash + ":" + notificationEmailHash(scope)
			} else {
				cooldownKey = "email_guard:cd:" + event + ":" + rcptHash
			}
		} else {
			cooldownKey = "email_guard:cd:" + event + ":" + rcptHash
		}
	}

	var eventCapKey string
	if policy.EventCap > 0 && policy.EventCapWindow > 0 {
		eventCapKey = "email_guard:cap:" + event + ":" + rcptHash
	}

	var globalCapKey string
	globalCap := 0
	var globalWindow time.Duration
	if policy.ApplyGlobalCap {
		globalCapKey = "email_guard:gcap:" + rcptHash
		globalCap = EmailGuardGlobalNonTransactionalDailyCap
		globalWindow = emailGuardDayWindow
	}

	if cooldownKey == "" && eventCapKey == "" && globalCapKey == "" {
		return true, "ok"
	}

	if distCache, ok := cache.(emailCooldownCache); ok && distCache != nil {
		allowed, reason, err := distCache.CheckAndAcquireEmailGuard(
			ctx,
			cooldownKey, cooldown,
			eventCapKey, policy.EventCapWindow, policy.EventCap,
			globalCapKey, globalWindow, globalCap,
		)
		if err == nil {
			return allowed, reason
		}
		slog.Warn("distributed email rate guard unavailable, falling back to in-process guard",
			"event", event, "recipient_hash", rcptHash, "error", err)
	}

	return g.allowLocal(cooldownKey, cooldown, eventCapKey, policy.EventCapWindow, policy.EventCap, globalCapKey, globalWindow, globalCap)
}

// AllowSubsiteQuota checks and acquires per-subsite hourly/daily notification caps.
func (g *RateGuard) AllowSubsiteQuota(
	ctx context.Context,
	cache EmailCache,
	event string,
	subsiteID int64,
	hourlyCap int,
	dailyCap int,
) (bool, string) {
	if subsiteID <= 0 || (hourlyCap <= 0 && dailyCap <= 0) {
		return true, "ok"
	}
	normalizedEvent := strings.ToLower(strings.TrimSpace(event))
	if normalizedEvent == "" {
		normalizedEvent = "default"
	}
	subKey := strconv.FormatInt(subsiteID, 10)
	var hourlyKey string
	var hourlyWindow time.Duration
	if hourlyCap > 0 {
		hourlyKey = "email_guard:subsite_hcap:" + normalizedEvent + ":" + subKey
		hourlyWindow = time.Hour
	}
	var dailyKey string
	var dailyWindow time.Duration
	if dailyCap > 0 {
		dailyKey = "email_guard:subsite_dcap:" + normalizedEvent + ":" + subKey
		dailyWindow = emailGuardDayWindow
	}
	if distCache, ok := cache.(emailCooldownCache); ok && distCache != nil {
		allowed, reason, err := distCache.CheckAndAcquireEmailGuard(
			ctx,
			"", 0,
			hourlyKey, hourlyWindow, hourlyCap,
			dailyKey, dailyWindow, dailyCap,
		)
		if err == nil {
			return allowed, reason
		}
		slog.Warn("distributed subsite email quota guard unavailable, falling back to in-process guard",
			"event", normalizedEvent, "subsite_id", subsiteID, "error", err)
	}
	return g.allowLocal("", 0, hourlyKey, hourlyWindow, hourlyCap, dailyKey, dailyWindow, dailyCap)
}

// HasLocalCooldown reports whether key currently has an active in-process cooldown.
func (g *RateGuard) HasLocalCooldown(key string) bool {
	if g == nil || key == "" {
		return false
	}
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()
	exp, ok := g.cooldowns[key]
	if !ok {
		return false
	}
	if !now.Before(exp) {
		delete(g.cooldowns, key)
		return false
	}
	return true
}

// SetLocalCooldown sets an in-process cooldown for key.
func (g *RateGuard) SetLocalCooldown(key string, ttl time.Duration) {
	if g == nil || key == "" || ttl <= 0 {
		return
	}
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cooldowns == nil {
		g.cooldowns = make(map[string]time.Time)
	}
	if len(g.cooldowns)+len(g.counters) >= emailGuardInProcessMaxEntries {
		g.pruneLocked(now)
	}
	g.cooldowns[key] = now.Add(ttl)
}

// AcquireLocalCooldown atomically acquires an in-process cooldown lease.
func (g *RateGuard) AcquireLocalCooldown(key string, ttl time.Duration) bool {
	if g == nil || key == "" || ttl <= 0 {
		return true
	}
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cooldowns == nil {
		g.cooldowns = make(map[string]time.Time)
	}
	if exp, ok := g.cooldowns[key]; ok {
		if now.Before(exp) {
			return false
		}
		delete(g.cooldowns, key)
	}
	if len(g.cooldowns)+len(g.counters) >= emailGuardInProcessMaxEntries {
		g.pruneLocked(now)
	}
	g.cooldowns[key] = now.Add(ttl)
	return true
}

// ReleaseLocalCooldown clears an in-process cooldown lease.
func (g *RateGuard) ReleaseLocalCooldown(key string) {
	if g == nil || key == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.cooldowns, key)
}

func (g *RateGuard) allowLocal(
	cooldownKey string, cooldownTTL time.Duration,
	eventCapKey string, eventCapWindow time.Duration, eventCap int,
	globalCapKey string, globalCapWindow time.Duration, globalCap int,
) (bool, string) {
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.cooldowns == nil {
		g.cooldowns = make(map[string]time.Time)
	}
	if g.counters == nil {
		g.counters = make(map[string]*emailGuardCounter)
	}
	if len(g.cooldowns)+len(g.counters) >= emailGuardInProcessMaxEntries {
		g.pruneLocked(now)
	}

	if cooldownKey != "" && cooldownTTL > 0 {
		if exp, ok := g.cooldowns[cooldownKey]; ok {
			if now.Before(exp) {
				return false, "cooldown"
			}
			delete(g.cooldowns, cooldownKey)
		}
	}
	if eventCapKey != "" && eventCap > 0 && eventCapWindow > 0 {
		if c, ok := g.counters[eventCapKey]; ok {
			if now.Before(c.expiresAt) {
				if c.count >= eventCap {
					return false, "event_cap"
				}
			} else {
				delete(g.counters, eventCapKey)
			}
		}
	}
	if globalCapKey != "" && globalCap > 0 && globalCapWindow > 0 {
		if c, ok := g.counters[globalCapKey]; ok {
			if now.Before(c.expiresAt) {
				if c.count >= globalCap {
					return false, "global_cap"
				}
			} else {
				delete(g.counters, globalCapKey)
			}
		}
	}

	if cooldownKey != "" && cooldownTTL > 0 {
		g.cooldowns[cooldownKey] = now.Add(cooldownTTL)
	}
	if eventCapKey != "" && eventCap > 0 && eventCapWindow > 0 {
		c, ok := g.counters[eventCapKey]
		if !ok || !now.Before(c.expiresAt) {
			g.counters[eventCapKey] = &emailGuardCounter{count: 1, expiresAt: now.Add(eventCapWindow)}
		} else {
			c.count++
		}
	}
	if globalCapKey != "" && globalCap > 0 && globalCapWindow > 0 {
		c, ok := g.counters[globalCapKey]
		if !ok || !now.Before(c.expiresAt) {
			g.counters[globalCapKey] = &emailGuardCounter{count: 1, expiresAt: now.Add(globalCapWindow)}
		} else {
			c.count++
		}
	}
	return true, "ok"
}

func (g *RateGuard) pruneLocked(now time.Time) {
	for k, exp := range g.cooldowns {
		if !now.Before(exp) {
			delete(g.cooldowns, k)
		}
	}
	for k, c := range g.counters {
		if c == nil || !now.Before(c.expiresAt) {
			delete(g.counters, k)
		}
	}
	// If still over cap after expiring stale entries, drop half of cooldowns and
	// half of counters as needed so total entries always stay strictly bounded
	// even when traffic only creates counters (e.g. balance-low without cooldowns).
	if len(g.cooldowns)+len(g.counters) >= emailGuardInProcessMaxEntries {
		if len(g.cooldowns) > 0 {
			targetDrop := (len(g.cooldowns) + 1) / 2
			dropped := 0
			for k := range g.cooldowns {
				delete(g.cooldowns, k)
				dropped++
				if dropped >= targetDrop {
					break
				}
			}
		}
		if len(g.cooldowns)+len(g.counters) >= emailGuardInProcessMaxEntries && len(g.counters) > 0 {
			targetDrop := (len(g.counters) + 1) / 2
			dropped := 0
			for k := range g.counters {
				delete(g.counters, k)
				dropped++
				if dropped >= targetDrop {
					break
				}
			}
		}
	}
}

// EnsureRateGuard initializes and returns the EmailService's shared RateGuard.
func (s *EmailService) EnsureRateGuard() *RateGuard {
	s.rateGuardOnce.Do(func() {
		if s.rateGuard == nil {
			s.rateGuard = NewRateGuard()
		}
	})
	return s.rateGuard
}

// CheckEmailRateGuard evaluates the shared notification email rate guard for input.
func (s *EmailService) CheckEmailRateGuard(ctx context.Context, input NotificationSendInput) (bool, string) {
	if s == nil {
		return true, "ok"
	}
	return s.EnsureRateGuard().Allow(ctx, s.cache, input)
}

// TemplatedEmailFallback configures fallback subject/body generation and logging
// when template-based notification email delivery is unavailable.
type TemplatedEmailFallback struct {
	Build   func() (subject, body string)
	LogMsg  string
	LogArgs []any
}

// SendTemplatedOrFallback attempts delivery via NotificationSender first,
// never falling back when the email was suppressed (returns sent=false, err=nil) or
// failed at SMTP delivery. On template/config fallback or when NotificationSender
// is nil, it still enforces the shared notification frequency guard before calling
// EmailService.SendEmail.
func SendTemplatedOrFallback(
	ctx context.Context,
	emailSvc *EmailService,
	notifSender NotificationSender,
	input NotificationSendInput,
	fallback TemplatedEmailFallback,
) (bool, error) {
	if notifSender == nil && emailSvc != nil {
		notifSender = emailSvc.notificationSender
	}
	if notifSender != nil {
		sent, err := notifSender.SendDetailed(ctx, input)
		if err == nil {
			return sent, nil
		}
		if !notifSender.ShouldFallback(err) {
			return false, err
		}
		logMsg := fallback.LogMsg
		if logMsg == "" {
			logMsg = "template notification email failed; falling back to built-in body"
		}
		args := append([]any{
			"event", input.Event,
			"recipient_hash", notificationEmailHash(input.RecipientEmail),
			"error", err,
		}, fallback.LogArgs...)
		slog.Warn(logMsg, args...)
	}

	if emailSvc == nil {
		return false, ErrEmailNotConfigured
	}
	allowed, reason := emailSvc.CheckEmailRateGuard(ctx, input)
	if !allowed {
		slog.Info("fallback notification email suppressed by frequency guard",
			"event", input.Event,
			"reason", reason,
			"recipient_hash", notificationEmailHash(input.RecipientEmail),
		)
		return false, nil
	}
	if fallback.Build == nil {
		return false, ErrEmailNotConfigured
	}
	subject, body := fallback.Build()
	sendCtx := ctx
	if input.Event == NotificationEmailEventSubsiteApplicationApproved {
		sendCtx = emailSvc.withoutSubsiteTenant(ctx)
	} else if input.UserID > 0 {
		subResolver := emailSvc.resolveSubsiteTenantResolver()
		if subResolver == nil && notifSender != nil {
			subResolver = notifSender.SubsiteTenantResolver()
		}
		if subResolver != nil {
			if resolvedCtx, tenant, ok := subResolver.ResolveActiveTenantByUserID(ctx, input.UserID); ok && tenant.Active {
				sendCtx = resolvedCtx
			} else {
				sendCtx = emailSvc.withoutSubsiteTenant(ctx)
			}
		}
	} else if input.Event != NotificationEmailEventAuthVerifyCode && input.Event != NotificationEmailEventAuthPasswordReset {
		sendCtx = emailSvc.withoutSubsiteTenant(ctx)
	}
	if IsTransactionalEmailEvent(input.Event) {
		sendCtx = WithTransactionalEmail(sendCtx)
	}
	if IsCloudflareEligibleEmailEvent(input.Event) {
		sendCtx = WithCloudflareEligibleEmail(sendCtx)
	}
	if err := emailSvc.SendEmail(sendCtx, input.RecipientEmail, subject, body); err != nil {
		return false, err
	}
	return true, nil
}
