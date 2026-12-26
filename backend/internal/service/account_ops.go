package service

import (
	"context"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const accountOpsSettingsKey = "account_ops_notifications_v1"

type AccountOpsConfig struct {
	Enabled             bool                    `json:"enabled"`
	Recipient           string                  `json:"recipient"`
	EmailName           string                  `json:"email_name,omitempty"`
	UseAdminEmail       *bool                   `json:"use_admin_email,omitempty"`
	UseAdminBark        *bool                   `json:"use_admin_bark,omitempty"`
	BalanceLow          bool                    `json:"balance_low"`
	WeeklyQuota         bool                    `json:"weekly_quota"`
	CooldownMinutes     int                     `json:"cooldown_minutes"`
	CooldownClamped     bool                    `json:"cooldown_clamped,omitempty"`
	EtaEnabled          *bool                   `json:"eta_enabled,omitempty"`
	EtaTiers            []int                   `json:"eta_tiers,omitempty"`
	Webhooks            []AccountOpsWebhook     `json:"webhooks"`
	Groups              []AccountOpsGroup       `json:"groups"`
	GroupsInitialized   bool                    `json:"groups_initialized,omitempty"`
	UngroupedAccountIDs []int64                 `json:"ungrouped_account_ids,omitempty"`
	BalanceThresholds   []AccountOpsBalanceRule `json:"balance_thresholds"`
	QuotaThresholds     []AccountOpsQuotaRule   `json:"quota_thresholds"`
	// Only profile availability is cached per read; credentials never enter this config.
	adminBarkAvailable bool
}

func defaultAccountOpsConfig() AccountOpsConfig {
	return AccountOpsConfig{
		BalanceLow:      true,
		WeeklyQuota:     true,
		CooldownMinutes: DefaultBalanceLowCooldownMinutes,
		EtaEnabled:      opsBool(true),
		EtaTiers:        NormalizeRunwayTiers(nil),
	}
}
func ValidateAccountOpsConfig(c AccountOpsConfig) (err error) {
	defer func() {
		if err != nil && !errors.Is(err, ErrAccountOpsConfigValidation) {
			err = accountOpsConfigValidation(err.Error())
		}
	}()
	if c.CooldownMinutes < MinBalanceLowCooldownMinutes || c.CooldownMinutes > MaxBalanceLowCooldownMinutes {
		return errors.New("cooldown_minutes must be between 30 and 1440")
	}
	if err := validateAccountOpsRecipient(c.Recipient); err != nil {
		return err
	}
	if err := validateAccountOpsExtras(c); err != nil {
		return err
	}
	if c.Enabled && (!c.hasDestination() || (!c.BalanceLow && !c.WeeklyQuota && !c.hasThreshold() && !c.hasQuotaThreshold())) {
		return errors.New("select an alert type and configure a recipient before enabling")
	}
	return nil
}
func validateAccountOpsRecipient(recipient string) error {
	if recipient != "" {
		address, err := mail.ParseAddress(recipient)
		if err != nil || address.Address != recipient || strings.ContainsAny(recipient, "\r\n") || len(recipient) > 254 {
			return errors.New("recipient must be one email address")
		}
	}
	return nil
}

func (c AccountOpsConfig) Allows(kind string) bool {
	return c.Enabled && c.hasDestination() && ((kind == "balance_low" && c.BalanceLow) || (kind == "weekly_quota" && c.WeeklyQuota) || (kind == "balance_threshold" && c.hasThreshold()) || (kind == "balance_eta" && c.hasThreshold() && c.usesEtaAlerts()) || (kind == "quota_threshold" && c.hasQuotaThreshold()))
}

type AccountOpsEvent struct {
	ID                  string                        `json:"id,omitempty"`
	EpisodeID           string                        `json:"episode_id,omitempty"`
	Phase               string                        `json:"phase,omitempty"`
	NotificationEnabled *bool                         `json:"notification_enabled,omitempty"`
	Criteria            string                        `json:"-"`
	RepeatMinutes       int                           `json:"-"`
	AccountID           int64                         `json:"account_id"`
	AccountName         string                        `json:"account_name"`
	GroupID             string                        `json:"group_id,omitempty"`
	GroupName           string                        `json:"group_name,omitempty"`
	Kind                string                        `json:"kind"`
	Signal              string                        `json:"signal"`
	HTTPStatus          int                           `json:"http_status"`
	FirstSeen           time.Time                     `json:"first_seen"`
	LastSeen            time.Time                     `json:"last_seen"`
	Occurrences         int64                         `json:"occurrences"`
	State               string                        `json:"state"`
	LastSentAt          *time.Time                    `json:"last_sent_at"`
	NextSendAt          time.Time                     `json:"next_send_at"`
	Attempts            int                           `json:"attempts"`
	Lease               string                        `json:"-"`
	Details             *AccountOpsDetails            `json:"details,omitempty"`
	Deliveries          map[string]AccountOpsDelivery `json:"deliveries,omitempty"`
	Identity            string                        `json:"-"`
}
type AccountOpsRepository interface {
	Record(context.Context, AccountOpsEvent) error
	Claim(context.Context) (*AccountOpsEvent, error)
	Complete(context.Context, *AccountOpsEvent, string, time.Duration) error
	SuppressDisabled(context.Context, AccountOpsConfig) error
	List(context.Context, int, int) ([]AccountOpsEvent, error)
}
type accountOpsEmailSender interface {
	SendEmail(context.Context, string, string, string) error
}

type AccountOpsService struct {
	thresholdLookupTimeout time.Duration
	usageLogs              UsageLogRepository
	spendStore             AccountOpsSpendStore
	geminiQuota            *GeminiQuotaService
	accounts               AccountRepository
	balanceProbe           *UpstreamBillingProbeService
	customUsage            *CustomUsageService
	customUsageOnce        sync.Once
	usageCache             *UsageCache
	encryptor              SecretEncryptor
	fixedKey               bool
	timezone               *time.Location
	robotClient            *http.Client
	robotMu                sync.Mutex
	robotLast              map[string]time.Time
	upstreamDedupMu        sync.Mutex
	upstreamDedupLast      map[string]accountOpsUpstreamCooldownEntry
	adminChannels          AccountOpsAdminChannels
	settings               SettingRepository
	repo                   AccountOpsRepository
	email                  accountOpsEmailSender
	config                 atomic.Value
	queue                  chan AccountOpsEvent
	cancel                 context.CancelFunc
	wg                     sync.WaitGroup
	lifecycle              sync.Mutex
	settingsMu             sync.Mutex
	dropped                atomic.Uint64
	failures               atomic.Uint64
	lastThresholdScan      atomic.Int64
}

func NewAccountOpsService(settings SettingRepository, repo AccountOpsRepository, email accountOpsEmailSender) *AccountOpsService {
	s := &AccountOpsService{settings: settings, repo: repo, email: email, queue: make(chan AccountOpsEvent, 256), timezone: time.FixedZone("Asia/Shanghai", 8*3600), robotLast: make(map[string]time.Time)}
	s.config.Store(defaultAccountOpsConfig())
	return s
}

// SetCustomUsageService attaches the process-wide custom usage reader. Account
// rules and the admin account page must share one instance: a second cache would
// query the same upstream twice per interval and could disagree about freshness.
func (s *AccountOpsService) SetCustomUsageService(usage *CustomUsageService) {
	if s != nil {
		s.customUsage = usage
	}
}

// SetSpendStore attaches an optional Redis/DB spend summary reader for tests and custom wiring.
func (s *AccountOpsService) SetSpendStore(store AccountOpsSpendStore) {
	if s != nil {
		s.spendStore = store
	}
}

// CustomUsageService returns the shared custom usage reader, creating it from
// the account repository only when wiring did not attach one.
func (s *AccountOpsService) CustomUsageService() *CustomUsageService {
	if s == nil {
		return nil
	}
	s.customUsageOnce.Do(func() {
		if s.customUsage == nil {
			s.customUsage = NewCustomUsageService(s.accounts)
		}
	})
	return s.customUsage
}
func (s *AccountOpsService) GetConfig(ctx context.Context) (AccountOpsConfig, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	c, err := s.loadConfig(ctx)
	if err == nil {
		s.config.Store(c)
	}
	return c.public(), err
}
func (s *AccountOpsService) SaveConfig(ctx context.Context, c AccountOpsConfig) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	result := &opsConfigResult{}
	ctx = context.WithValue(ctx, opsConfigResultKey{}, result)
	update := func(lockedCtx context.Context) error { return s.saveConfig(lockedCtx, c) }
	var err error
	if lock, ok := s.repo.(accountOpsConfigLocker); ok {
		err = lock.WithAccountOpsConfigLock(ctx, update)
	} else {
		err = update(ctx)
	}
	if err == nil && result.set {
		s.config.Store(result.cfg)
	}
	return err
}

func (s *AccountOpsService) Observe(account *Account, status int, headers http.Header, body []byte) {
	if s == nil || account == nil || account.ID <= 0 || !isMainSiteAccountOpsAccount(account) {
		return
	}
	c := s.currentConfig()
	if !c.Enabled {
		return
	}
	kind, signal := classifyAccountOpsFailure(account.Platform, status, headers, body)
	if !c.Allows(kind) {
		return
	}
	name := []rune(account.Name)
	if len(name) > 120 {
		name = name[:120]
	}
	group := accountOpsGroupAssignment(account, c)
	event := AccountOpsEvent{AccountID: account.ID, AccountName: string(name), GroupID: group.ID, GroupName: group.Name, Kind: kind, Signal: signal, HTTPStatus: status}
	if kind == "balance_low" {
		upID := resolveUpstreamAlertIdentity(account, nil)
		if upID.Key != "" {
			if group.Mode == "account" {
				event.GroupID = "auto:" + strings.ReplaceAll(upID.Key, ":", "_")
				if upID.DisplayHost != "" {
					event.GroupName = upID.DisplayHost
				}
			}
			if upID.DisplayHost != "" {
				event.Details = &AccountOpsDetails{UpstreamHost: upID.DisplayHost}
			}
		}
	}
	// The hot request path never waits for SMTP or the database. Raw errors and credentials do not enter the queue.
	select {
	case s.queue <- event:
	default:
		s.dropped.Add(1)
	}
}
func (s *AccountOpsService) Start() {
	s.start(true)
}

// Gateways still persist locally observed failures. Delivery and threshold
// scanning belong to the shared background node, reducing duplicate work.
func (s *AccountOpsService) StartGateway() {
	s.start(false)
}

// Request observations and auto-configuration must drain on every replica.
// Only the full node reconciles shared manual groups and delivers the shared
// notification queue; gateways still reload settings and persist local events.
func (s *AccountOpsService) start(runSharedJobs bool) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.refreshConfig(ctx, runSharedJobs)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case event := <-s.queue:
				if !s.currentConfig().Allows(event.Kind) {
					continue
				}
				query, stop := context.WithTimeout(ctx, 3*time.Second)
				err := s.repo.Record(query, event)
				stop()
				if err != nil {
					s.failures.Add(1)
				}
			case <-ticker.C:
				if s.refreshConfig(ctx, runSharedJobs) && runSharedJobs {
					if s.thresholdScanDue(time.Now()) {
						s.scanBalances(ctx)
					}
					s.deliver(ctx)
				}
			}
		}
	}()
}

// thresholdScanDue keeps the inexpensive config refresh/queue drain at 15s
// while bounding upstream balance/quota snapshot work to once per minute. The
// first scan after startup is immediate, and no scan is attempted when no
// threshold rule is enabled.
func (s *AccountOpsService) thresholdScanDue(now time.Time) bool {
	c := s.currentConfig()
	if !c.hasThreshold() && !c.hasQuotaThreshold() {
		return false
	}
	next := now.UnixNano()
	last := s.lastThresholdScan.Load()
	if last != 0 && next-last < int64(time.Minute) {
		return false
	}
	return s.lastThresholdScan.CompareAndSwap(last, next)
}
func (s *AccountOpsService) Stop() {
	s.lifecycle.Lock()
	cancel := s.cancel
	s.lifecycle.Unlock()
	if cancel != nil {
		cancel()
		s.wg.Wait()
	}
}
func (s *AccountOpsService) refreshConfig(ctx context.Context, reconcileGroups bool) bool {
	query, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := s.GetConfig(query)
	if err != nil {
		s.config.Store(defaultAccountOpsConfig())
		s.failures.Add(1)
		return false
	}
	if reconcileGroups && c.Enabled && s.accounts != nil {
		if reconciled, reconcileErr := s.ensureManualAccountOpsGroups(query); reconcileErr != nil {
			s.failures.Add(1)
			return false
		} else {
			c = reconciled
		}
	}
	if err = s.repo.SuppressDisabled(query, c); err != nil {
		s.failures.Add(1)
		return false
	}
	return c.Enabled
}
func (s *AccountOpsService) deliver(ctx context.Context) {
	for i := 0; i < 10 && ctx.Err() == nil; i++ {
		query, cancel := context.WithTimeout(ctx, 5*time.Second)
		event, err := s.repo.Claim(query)
		cancel()
		if err != nil {
			s.failures.Add(1)
			return
		}
		if event == nil {
			return
		}
		s.deliverNotification(ctx, event)
	}
}

func (s *AccountOpsService) List(ctx context.Context, offset, limit int) ([]AccountOpsEvent, error) {
	return s.repo.List(ctx, offset, limit)
}
func (s *AccountOpsService) RuntimeCounters() (uint64, uint64) {
	return s.dropped.Load(), s.failures.Load()
}

func (s *AccountOpsService) currentConfig() AccountOpsConfig {
	c, _ := s.config.Load().(AccountOpsConfig)
	return c
}

type accountOpsObservedKey struct{}

func (s *RateLimitService) observeAccountOps(ctx context.Context, account *Account, status int, headers http.Header, body []byte) context.Context {
	if s == nil || s.accountOps == nil || ctx.Value(accountOpsObservedKey{}) != nil {
		return ctx
	}
	s.accountOps.Observe(account, status, headers, body)
	return context.WithValue(ctx, accountOpsObservedKey{}, true)
}

func accountOpsSignalLabel(signal string) string {
	labels := map[string]string{"balance_error_code": "明确的余额错误码", "balance_error_message": "明确的余额不足提示", "weekly_error_code": "明确的周额度错误码", "weekly_error_message": "明确的周限提示", "codex_weekly_header": "Codex 七天用量窗口已耗尽", "anthropic_weekly_header": "Anthropic 七天用量窗口已耗尽"}
	if label, ok := labels[signal]; ok {
		return label
	}
	return "已识别的上游失败信号"
}
