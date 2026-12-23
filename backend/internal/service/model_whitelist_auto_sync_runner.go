package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/sliceutil"
	"github.com/google/uuid"
)

// ModelWhitelistAutoSyncStateExtraKey stores the runner's own runtime state,
// separate from the administrator-owned configuration key. Keeping them apart
// means a full account edit that rewrites `model_whitelist_auto_sync` cannot
// erase the last run/next run/error bookkeeping, and the runner never has to
// merge its writes into a map the UI also edits.
const ModelWhitelistAutoSyncStateExtraKey = "model_whitelist_auto_sync_state"

const (
	modelWhitelistAutoSyncCycleInterval  = time.Minute
	modelWhitelistAutoSyncRequestTimeout = 60 * time.Second
	modelWhitelistAutoSyncMaxPerCycle    = 20
	modelWhitelistAutoSyncDueScanLimit   = 100
	modelWhitelistAutoSyncCycleTimeout   = 21 * time.Minute
	modelWhitelistAutoSyncLeaderLockKey  = "model:whitelist:auto-sync:leader"
	// The lease covers the bounded cycle and is always released after completion.
	// TTL is only crash recovery if a process is terminated before defer runs.
	modelWhitelistAutoSyncLeaderLockTTL = 23 * time.Minute
	modelWhitelistAutoSyncMaxManualIDs  = 20
	modelWhitelistAutoSyncBackoffBase   = 5 * time.Minute
	modelWhitelistAutoSyncBackoffMax    = 6 * time.Hour
	// modelWhitelistMetadataRefreshTimeout bounds the post-apply metadata refresh
	// so a slow models.dev catalogue never holds the whitelist runner.
	modelWhitelistMetadataRefreshTimeout = 25 * time.Second
	// modelWhitelistChannelPricingSyncTimeout bounds the best-effort post-apply
	// channel pricing append hook so it can never block whitelist synchronization.
	modelWhitelistChannelPricingSyncTimeout = 15 * time.Second
)

// ErrModelWhitelistAutoSyncUnavailable is returned when the runner has no
// account repository or upstream fetch service wired.
var ErrModelWhitelistAutoSyncUnavailable = infraerrors.ServiceUnavailable(
	"MODEL_WHITELIST_AUTO_SYNC_UNAVAILABLE", "model whitelist auto sync is unavailable",
)

// Reasons a run can finish without writing the account.
const (
	ModelWhitelistAutoSyncSkipDisabled       = "disabled"
	ModelWhitelistAutoSyncSkipCustomMap      = "custom_mapping"
	ModelWhitelistAutoSyncSkipEmptyCatalog   = "empty_catalog"
	ModelWhitelistAutoSyncSkipConcurrent     = "concurrent_edit"
	ModelWhitelistAutoSyncSkipNotDue         = "not_due"
	ModelWhitelistAutoSyncSkipNotAPIKey      = "not_apikey_account"
	ModelWhitelistAutoSyncSkipSubsiteAccount = "subsite_account"
	ModelWhitelistAutoSyncSkipLocked         = "locked"
)

// ModelWhitelistAutoSyncState is persisted in accounts.extra. Timestamps are
// stored as RFC3339 strings so the value survives a JSON round-trip without a
// schema migration.
type ModelWhitelistAutoSyncState struct {
	LastRunAt           *time.Time `json:"last_run_at,omitempty"`
	LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
	NextRunAt           *time.Time `json:"next_run_at,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
	LastErrorAt         *time.Time `json:"last_error_at,omitempty"`
	LastSkippedReason   string     `json:"last_skipped_reason,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures,omitempty"`
	LastAppliedModels   int        `json:"last_applied_models,omitempty"`
}

// ModelWhitelistAutoSyncResult is the manual-run response and the per-account
// unit the runner processes.
type ModelWhitelistAutoSyncResult struct {
	AccountID     int64                        `json:"account_id"`
	Applied       bool                         `json:"applied"`
	SkippedReason string                       `json:"skipped_reason,omitempty"`
	Models        []string                     `json:"models,omitempty"`
	ModelCount    int                          `json:"model_count"`
	Error         string                       `json:"error,omitempty"`
	State         *ModelWhitelistAutoSyncState `json:"state,omitempty"`
}

// ModelWhitelistAutoSyncSettings controls the global periodic runner switch,
// default per-account enabled state (for new and unconfigured accounts), and
// default sync interval (hours) for accounts without an explicit interval.
type ModelWhitelistAutoSyncSettings struct {
	Enabled              bool  `json:"enabled"`
	DefaultEnabled       *bool `json:"default_enabled,omitempty"`
	DefaultIntervalHours int   `json:"default_interval_hours"`
}

// IsDefaultEnabled returns whether unconfigured API-key accounts participate in
// model whitelist auto-sync by default (defaults to true when omitted).
func (s *ModelWhitelistAutoSyncSettings) IsDefaultEnabled() bool {
	if s == nil || s.DefaultEnabled == nil {
		return true
	}
	return *s.DefaultEnabled
}

func defaultModelWhitelistAutoSyncSettings() *ModelWhitelistAutoSyncSettings {
	return &ModelWhitelistAutoSyncSettings{
		Enabled:              true,
		DefaultEnabled:       boolPtr(true),
		DefaultIntervalHours: modelWhitelistAutoSyncDefaultIntervalHours,
	}
}

func normalizeModelWhitelistAutoSyncSettings(settings *ModelWhitelistAutoSyncSettings) {
	if settings.DefaultEnabled == nil {
		settings.DefaultEnabled = boolPtr(true)
	}
	if settings.DefaultIntervalHours < modelWhitelistAutoSyncMinIntervalHours {
		settings.DefaultIntervalHours = modelWhitelistAutoSyncMinIntervalHours
	}
	if settings.DefaultIntervalHours > modelWhitelistAutoSyncMaxIntervalHours {
		settings.DefaultIntervalHours = modelWhitelistAutoSyncMaxIntervalHours
	}
}

// GetModelWhitelistAutoSyncSettings returns defaults when the setting is absent.
func (s *SettingService) GetModelWhitelistAutoSyncSettings(ctx context.Context) (*ModelWhitelistAutoSyncSettings, error) {
	defaults := defaultModelWhitelistAutoSyncSettings()
	if s == nil || s.settingRepo == nil {
		return defaults, nil
	}
	value, err := s.settingRepo.GetValue(ctx, SettingKeyModelWhitelistAutoSyncSettings)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return defaults, nil
		}
		return nil, fmt.Errorf("get model whitelist auto sync settings: %w", err)
	}
	if strings.TrimSpace(value) == "" {
		return defaults, nil
	}
	settings := *defaults
	settings.DefaultEnabled = nil
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return nil, fmt.Errorf("parse model whitelist auto sync settings: %w", err)
	}
	if settings.DefaultIntervalHours == 0 {
		settings.DefaultIntervalHours = defaults.DefaultIntervalHours
	}
	normalizeModelWhitelistAutoSyncSettings(&settings)
	return &settings, nil
}

// SetModelWhitelistAutoSyncSettings validates, persists, and broadcasts the global auto-sync settings.
func (s *SettingService) SetModelWhitelistAutoSyncSettings(ctx context.Context, settings *ModelWhitelistAutoSyncSettings) error {
	if s == nil || s.settingRepo == nil {
		return fmt.Errorf("setting repository is unavailable")
	}
	if settings == nil {
		return infraerrors.BadRequest("INVALID_MODEL_WHITELIST_AUTO_SYNC_SETTINGS", "settings cannot be nil")
	}
	if settings.DefaultIntervalHours < modelWhitelistAutoSyncMinIntervalHours || settings.DefaultIntervalHours > modelWhitelistAutoSyncMaxIntervalHours {
		return infraerrors.BadRequest(
			"INVALID_MODEL_WHITELIST_AUTO_SYNC_INTERVAL",
			fmt.Sprintf("default_interval_hours must be between %d and %d", modelWhitelistAutoSyncMinIntervalHours, modelWhitelistAutoSyncMaxIntervalHours),
		)
	}
	normalizeModelWhitelistAutoSyncSettings(settings)
	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("marshal model whitelist auto sync settings: %w", err)
	}
	if err := s.settingRepo.Set(ctx, SettingKeyModelWhitelistAutoSyncSettings, string(data)); err != nil {
		return err
	}
	s.broadcastSettingsChanged(ctx)
	return nil
}

// ModelWhitelistAutoSyncService runs the periodic, strictly serial
// "fetch upstream models and replace model_mapping" job.
type ModelWhitelistAutoSyncService struct {
	accountRepo          AccountRepository
	accountTestService   modelWhitelistFetcher
	settingService       *SettingService
	channelPricingSyncer modelWhitelistChannelPricingSyncer

	parentCtx    context.Context
	parentCancel context.CancelFunc
	wg           sync.WaitGroup
	mu           sync.Mutex
	started      bool
	stopped      bool
	runMu        sync.Mutex

	now        func() time.Time
	lockCache  LeaderLockCache
	db         *sql.DB
	instanceID string

	// retryBackoffUnit is the wait before the second fetch attempt; the third
	// waits twice as long. Zero means the default. Tests shorten it.
	retryBackoffUnit time.Duration
}

const modelWhitelistFetchRetryBackoffUnit = 3 * time.Second

func (s *ModelWhitelistAutoSyncService) fetchRetryBackoffUnit() time.Duration {
	if s != nil && s.retryBackoffUnit > 0 {
		return s.retryBackoffUnit
	}
	return modelWhitelistFetchRetryBackoffUnit
}

type modelWhitelistFetcher interface {
	FetchUpstreamSupportedModels(context.Context, *Account) ([]string, error)
}

// modelWhitelistMetadataRefresher keeps the per-account model metadata snapshot
// aligned with the whitelist the runner just applied. *AccountTestService
// implements it; the optional assertion keeps lightweight test fakes working.
type modelWhitelistMetadataRefresher interface {
	RefreshUpstreamModelMetadata(context.Context, *Account, []string) (UpstreamModelMetadataRefreshResult, error)
}

type modelWhitelistChannelPricingSyncer interface {
	SyncGroupModelsToChannelPricing(ctx context.Context, groupID int64) (int, error)
}

type modelWhitelistAutoSyncDueLister interface {
	ListDueModelWhitelistAutoSyncAccounts(context.Context, time.Time, int) ([]Account, error)
}

type modelWhitelistAutoSyncDueListerWithDefault interface {
	ListDueModelWhitelistAutoSyncAccountsWithDefault(context.Context, time.Time, int, bool) ([]Account, error)
}

type modelWhitelistAutoSyncDefaultsApplier interface {
	ApplyModelWhitelistAutoSyncGlobalDefaults(ctx context.Context, now time.Time, defaultHours int, resetOverrides bool) (int64, error)
}

type modelWhitelistAutoSyncMappingWriter interface {
	UpdateAccountModelMappingCAS(ctx context.Context, account *Account, expected, next map[string]string, expectedConfig map[string]any) (bool, error)
}

// NewModelWhitelistAutoSyncService creates the runner without starting it.
func NewModelWhitelistAutoSyncService(accountRepo AccountRepository, accountTestService modelWhitelistFetcher) *ModelWhitelistAutoSyncService {
	ctx, cancel := context.WithCancel(context.Background())
	return &ModelWhitelistAutoSyncService{
		accountRepo:        accountRepo,
		accountTestService: accountTestService,
		parentCtx:          ctx,
		parentCancel:       cancel,
		now:                time.Now,
		instanceID:         uuid.NewString(),
	}
}

// SetLeaderLock wires cross-instance coordination.
func (s *ModelWhitelistAutoSyncService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if s == nil {
		return
	}
	s.lockCache = lockCache
	s.db = db
}

// SetSettingService wires optional global settings persistence.
func (s *ModelWhitelistAutoSyncService) SetSettingService(settingService *SettingService) {
	if s == nil {
		return
	}
	s.settingService = settingService
}

func (s *ModelWhitelistAutoSyncService) getSettings(ctx context.Context) (*ModelWhitelistAutoSyncSettings, error) {
	if s == nil || s.settingService == nil {
		return defaultModelWhitelistAutoSyncSettings(), nil
	}
	return s.settingService.GetModelWhitelistAutoSyncSettings(ctx)
}

// GetSettings returns the global auto-sync switch and default interval.
func (s *ModelWhitelistAutoSyncService) GetSettings(ctx context.Context) (*ModelWhitelistAutoSyncSettings, error) {
	return s.getSettings(ctx)
}

// UpdateSettings validates and persists the global auto-sync settings, then
// automatically tightens next_run_at on existing accounts that follow the
// global default interval so lowered intervals take effect immediately.
func (s *ModelWhitelistAutoSyncService) UpdateSettings(ctx context.Context, settings *ModelWhitelistAutoSyncSettings) error {
	if s == nil || s.settingService == nil {
		return ErrModelWhitelistAutoSyncUnavailable
	}
	if err := s.settingService.SetModelWhitelistAutoSyncSettings(ctx, settings); err != nil {
		return err
	}
	if applier, ok := s.accountRepo.(modelWhitelistAutoSyncDefaultsApplier); ok && settings != nil {
		if _, applyErr := applier.ApplyModelWhitelistAutoSyncGlobalDefaults(ctx, s.currentTime(), settings.DefaultIntervalHours, false); applyErr != nil {
			logger.LegacyPrintf("service.model_whitelist_auto_sync", "tighten_global_default_deadlines_failed: err=%v", applyErr)
		}
	}
	return nil
}

// ApplyGlobalDefaults applies the current global auto-sync defaults to existing
// main-site API-key accounts. When resetOverrides is true, per-account
// model_whitelist_auto_sync overrides are cleared so every account follows the
// global default switch and interval; when false, only accounts already
// following the global default interval have future deadlines tightened.
func (s *ModelWhitelistAutoSyncService) ApplyGlobalDefaults(ctx context.Context, resetOverrides bool) (int64, error) {
	if s == nil || s.accountRepo == nil {
		return 0, ErrModelWhitelistAutoSyncUnavailable
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return 0, err
	}
	applier, ok := s.accountRepo.(modelWhitelistAutoSyncDefaultsApplier)
	if !ok {
		return 0, ErrModelWhitelistAutoSyncUnavailable
	}
	return applier.ApplyModelWhitelistAutoSyncGlobalDefaults(ctx, s.currentTime(), settings.DefaultIntervalHours, resetOverrides)
}

// SetChannelService wires ChannelService for best-effort auto-appending newly
// discovered models to opt-in channel pricing after whitelist updates.
func (s *ModelWhitelistAutoSyncService) SetChannelService(channelService modelWhitelistChannelPricingSyncer) {
	if s == nil {
		return
	}
	s.channelPricingSyncer = channelService
}

// ProvideModelWhitelistAutoSyncService is the wire provider; it starts the
// process-wide runner the same way the upstream billing probe does.
func ProvideModelWhitelistAutoSyncService(
	accountRepo AccountRepository,
	accountTestService *AccountTestService,
	settingService *SettingService,
	lockCache LeaderLockCache,
	db *sql.DB,
	channelService *ChannelService,
) *ModelWhitelistAutoSyncService {
	svc := NewModelWhitelistAutoSyncService(accountRepo, accountTestService)
	svc.SetSettingService(settingService)
	svc.SetLeaderLock(lockCache, db)
	svc.SetChannelService(channelService)
	startBackgroundJob(svc.Start)
	return svc
}

// Start begins the periodic loop (no-op when background jobs are disabled).
func (s *ModelWhitelistAutoSyncService) Start() {
	if BackgroundJobsDisabled() || s == nil {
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

// Stop cancels the loop and waits for the in-flight cycle.
func (s *ModelWhitelistAutoSyncService) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	s.parentCancel()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *ModelWhitelistAutoSyncService) runLoop() {
	defer s.wg.Done()
	_ = s.RunDue(s.parentCtx)
	ticker := time.NewTicker(modelWhitelistAutoSyncCycleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.parentCtx.Done():
			return
		case <-ticker.C:
			if err := s.RunDue(s.parentCtx); err != nil {
				logger.LegacyPrintf("service.model_whitelist_auto_sync", "run_due_failed: err=%v", err)
			}
		}
	}
}

// RunDue processes at most one bounded, strictly serial batch of due accounts.
func (s *ModelWhitelistAutoSyncService) RunDue(ctx context.Context) error {
	if s == nil || s.accountRepo == nil {
		return nil
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()

	settings, err := s.getSettings(ctx)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return nil
	}

	now := s.currentTime()
	cycleCtx, cycleCancel := context.WithTimeout(ctx, modelWhitelistAutoSyncCycleTimeout)
	defer cycleCancel()
	release, acquired, err := s.tryAcquireLeaderLock(cycleCtx, modelWhitelistAutoSyncLeaderLockKey)
	if err != nil {
		return fmt.Errorf("acquire model whitelist auto sync cycle lock: %w", err)
	}
	if !acquired {
		return nil
	}
	release = releaseOnce(release)
	defer release()

	defaultEnabled := settings.IsDefaultEnabled()
	var accounts []Account
	if listerWithDefault, ok := s.accountRepo.(modelWhitelistAutoSyncDueListerWithDefault); ok {
		accounts, err = listerWithDefault.ListDueModelWhitelistAutoSyncAccountsWithDefault(cycleCtx, now, modelWhitelistAutoSyncDueScanLimit, defaultEnabled)
	} else if lister, ok := s.accountRepo.(modelWhitelistAutoSyncDueLister); ok {
		accounts, err = lister.ListDueModelWhitelistAutoSyncAccounts(cycleCtx, now, modelWhitelistAutoSyncDueScanLimit)
	} else {
		return fmt.Errorf("account repository does not support model whitelist auto sync listing")
	}
	if err != nil {
		return fmt.Errorf("list due model whitelist auto sync accounts: %w", err)
	}

	processed := 0
	for i := range accounts {
		if processed >= modelWhitelistAutoSyncMaxPerCycle {
			break
		}
		if err := cycleCtx.Err(); err != nil {
			return err
		}
		account := &accounts[i]
		freshAccount, readErr := s.accountRepo.GetByID(cycleCtx, account.ID)
		if readErr != nil {
			continue
		}
		account = freshAccount
		if isSubsiteOwnedAccountForModelSync(account) {
			continue
		}
		enabled, interval, ok := modelWhitelistAutoSyncConfigWithDefaults(account.Extra, defaultEnabled, settings.DefaultIntervalHours)
		if !ok || !enabled || !account.IsActive() {
			continue
		}
		state := decodeModelWhitelistAutoSyncState(account.Extra)
		if state != nil && state.NextRunAt != nil && now.Before(*state.NextRunAt) {
			continue
		}
		processed++
		// Serial by construction: one account at a time, each with its own
		// deadline, so a slow upstream cannot turn into a stampede.
		func() {
			accountCtx, cancel := context.WithTimeout(cycleCtx, modelWhitelistAutoSyncRequestTimeout)
			defer cancel()
			_, runErr := s.syncAccountWithDefaults(accountCtx, account, interval, defaultEnabled, settings.DefaultIntervalHours)
			if runErr != nil {
				logger.LegacyPrintf("service.model_whitelist_auto_sync",
					"account_id=%d sync_failed: %s", account.ID, safeModelWhitelistError(runErr))
			}
		}()
	}
	return nil
}

// RunNow performs the atomic "fetch upstream models and replace model_mapping"
// action for one account, ignoring the schedule but keeping every guard.
func (s *ModelWhitelistAutoSyncService) RunNow(ctx context.Context, accountID int64) (ModelWhitelistAutoSyncResult, error) {
	if s == nil || s.accountRepo == nil {
		return ModelWhitelistAutoSyncResult{AccountID: accountID}, ErrModelWhitelistAutoSyncUnavailable
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	lockCtx, lockCancel := context.WithTimeout(ctx, 2*time.Second)
	release, acquired, err := s.tryAcquireLeaderLock(lockCtx, modelWhitelistAutoSyncLeaderLockKey)
	lockCancel()
	if err != nil {
		return ModelWhitelistAutoSyncResult{AccountID: accountID}, err
	}
	if !acquired {
		return ModelWhitelistAutoSyncResult{AccountID: accountID, SkippedReason: ModelWhitelistAutoSyncSkipLocked}, nil
	}
	release = releaseOnce(release)
	defer release()
	return s.runNowUnderGlobalLease(ctx, accountID)
}

// runNowUnderGlobalLease reloads every account field after the global lease is
// held. It is also used inside a batch that owns one lease for its full run.
func (s *ModelWhitelistAutoSyncService) runNowUnderGlobalLease(ctx context.Context, accountID int64) (ModelWhitelistAutoSyncResult, error) {
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return ModelWhitelistAutoSyncResult{AccountID: accountID}, err
	}
	if account.Type != AccountTypeAPIKey {
		return ModelWhitelistAutoSyncResult{AccountID: accountID, SkippedReason: ModelWhitelistAutoSyncSkipNotAPIKey, State: decodeModelWhitelistAutoSyncState(account.Extra)}, nil
	}
	if isSubsiteOwnedAccountForModelSync(account) {
		return ModelWhitelistAutoSyncResult{AccountID: accountID, SkippedReason: ModelWhitelistAutoSyncSkipSubsiteAccount, State: decodeModelWhitelistAutoSyncState(account.Extra)}, nil
	}
	if !account.IsActive() {
		return ModelWhitelistAutoSyncResult{AccountID: accountID, SkippedReason: ModelWhitelistAutoSyncSkipDisabled, State: decodeModelWhitelistAutoSyncState(account.Extra)}, nil
	}
	defaultEnabled := true
	defaultHours := modelWhitelistAutoSyncDefaultIntervalHours
	if settings, err := s.getSettings(ctx); err == nil && settings != nil {
		defaultEnabled = settings.IsDefaultEnabled()
		if settings.DefaultIntervalHours > 0 {
			defaultHours = settings.DefaultIntervalHours
		}
	}
	enabled, interval, ok := modelWhitelistAutoSyncConfigWithDefaults(account.Extra, defaultEnabled, defaultHours)
	if !ok || !enabled {
		return ModelWhitelistAutoSyncResult{AccountID: accountID, SkippedReason: ModelWhitelistAutoSyncSkipDisabled, State: decodeModelWhitelistAutoSyncState(account.Extra)}, nil
	}
	runCtx, runCancel := context.WithTimeout(ctx, modelWhitelistAutoSyncRequestTimeout)
	defer runCancel()
	return s.syncAccountWithDefaults(runCtx, account, interval, defaultEnabled, defaultHours)
}

// RunManyNow processes an explicitly selected account set serially. It is used
// by the bulk-edit dialog so the browser sends one request and upstream calls
// never fan out concurrently. IDs are deduplicated and capped to bound request
// duration and upstream load; individual failures are returned per account.
func (s *ModelWhitelistAutoSyncService) RunManyNow(ctx context.Context, accountIDs []int64) []ModelWhitelistAutoSyncResult {
	if s == nil || s.accountRepo == nil {
		results := make([]ModelWhitelistAutoSyncResult, 0, len(accountIDs))
		for _, id := range accountIDs {
			results = append(results, ModelWhitelistAutoSyncResult{AccountID: id, Error: ErrModelWhitelistAutoSyncUnavailable.Error()})
		}
		return results
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	batchCtx, batchCancel := context.WithTimeout(ctx, modelWhitelistAutoSyncCycleTimeout)
	defer batchCancel()
	lockCtx, lockCancel := context.WithTimeout(batchCtx, 2*time.Second)
	release, acquired, lockErr := s.tryAcquireLeaderLock(lockCtx, modelWhitelistAutoSyncLeaderLockKey)
	lockCancel()
	if lockErr != nil {
		return []ModelWhitelistAutoSyncResult{{Error: safeModelWhitelistError(lockErr)}}
	}
	if !acquired {
		return []ModelWhitelistAutoSyncResult{{SkippedReason: ModelWhitelistAutoSyncSkipLocked}}
	}
	release = releaseOnce(release)
	defer release()
	seen := make(map[int64]struct{}, len(accountIDs))
	results := make([]ModelWhitelistAutoSyncResult, 0, min(len(accountIDs), modelWhitelistAutoSyncMaxManualIDs))
	for _, id := range accountIDs {
		if err := batchCtx.Err(); err != nil {
			break
		}
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		if len(results) >= modelWhitelistAutoSyncMaxManualIDs {
			break
		}
		result, err := s.runNowUnderGlobalLease(batchCtx, id)
		if err != nil && result.Error == "" {
			result.Error = safeModelWhitelistError(err)
		}
		results = append(results, result)
	}
	return results
}

func releaseOnce(release func()) func() {
	var once sync.Once
	return func() { once.Do(release) }
}

// syncAccount is the single-account unit used by both the runner and RunNow.
// Order matters: guards run before the upstream call, and the write is a
// compare-and-set on credentials.model_mapping so a concurrent credential edit
// is never overwritten.
func (s *ModelWhitelistAutoSyncService) syncAccount(ctx context.Context, account *Account, interval time.Duration) (ModelWhitelistAutoSyncResult, error) {
	return s.syncAccountWithDefaults(ctx, account, interval, true, modelWhitelistAutoSyncDefaultIntervalHours)
}

func isSubsiteOwnedAccountForModelSync(account *Account) bool {
	return account != nil && account.SubsiteID != nil && *account.SubsiteID > 0
}

func (s *ModelWhitelistAutoSyncService) syncAccountWithDefault(ctx context.Context, account *Account, interval time.Duration, defaultHours int) (ModelWhitelistAutoSyncResult, error) {
	return s.syncAccountWithDefaults(ctx, account, interval, true, defaultHours)
}

func (s *ModelWhitelistAutoSyncService) syncAccountWithDefaults(ctx context.Context, account *Account, interval time.Duration, defaultEnabled bool, defaultHours int) (ModelWhitelistAutoSyncResult, error) {
	result := ModelWhitelistAutoSyncResult{AccountID: account.ID}
	if isSubsiteOwnedAccountForModelSync(account) {
		result.SkippedReason = ModelWhitelistAutoSyncSkipSubsiteAccount
		return result, nil
	}
	now := s.currentTime()

	_, custom, err := modelWhitelistBaselineMapping(account)
	if err != nil {
		return s.finishWithError(ctx, account, interval, now, result, fmt.Errorf("read model_mapping: %w", err))
	}
	if custom {
		result.SkippedReason = ModelWhitelistAutoSyncSkipCustomMap
		return s.finishSkipped(ctx, account, interval, now, result)
	}
	baselineCredentials := cloneMap(account.Credentials)
	baselineConfig := autoSyncConfigSnapshot(account.Extra)

	if s.accountTestService == nil {
		return s.finishWithError(ctx, account, interval, now, result, ErrModelWhitelistAutoSyncUnavailable)
	}
	// The auto-sync policy must only overwrite from a live upstream response.
	// SyncUpstreamModelCatalog intentionally falls back to configured models for
	// unsupported /models endpoints, which is useful for capability hydration but
	// would make an auto-sync silently re-apply a stale whitelist.
	var models []string
	var fetchErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			// Wait before retrying. Only the context ending stops the retries:
			// fetchErr still holds the previous attempt's error here, so testing
			// it would end the loop after the first failure and the retries
			// would never run.
			backoff := time.Duration(attempt) * s.fetchRetryBackoffUnit()
			cancelled := false
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				fetchErr = ctx.Err()
				cancelled = true
			}
			if cancelled {
				break
			}
		}
		models, fetchErr = s.accountTestService.FetchUpstreamSupportedModels(ctx, account)
		if fetchErr == nil {
			break
		}
	}
	if fetchErr != nil {
		// The upstream model list could not be read. Leave the account's model
		// list exactly as it is: a failed read says nothing about which models
		// the upstream serves, so the last list that was read successfully is
		// still the best one available. Clearing it here used to open the
		// account to every model on a transient upstream error. The error is
		// recorded for the operator and the sync is retried on its backoff.
		return s.finishWithError(ctx, account, interval, now, result, fmt.Errorf("upstream model sync failed after 3 attempts: %w", fetchErr))
	}
	models = normalizeModelIDs(models)
	if len(models) == 0 {
		result.SkippedReason = ModelWhitelistAutoSyncSkipEmptyCatalog
		return s.finishSkipped(ctx, account, interval, now, result)
	}
	current, err := s.accountRepo.GetByID(ctx, account.ID)
	if err != nil {
		return s.finishWithError(ctx, account, interval, now, result, err)
	}
	currentEnabled, currentInterval, configOK := modelWhitelistAutoSyncConfigWithDefaults(current.Extra, defaultEnabled, defaultHours)
	if current.Type != AccountTypeAPIKey || !current.IsActive() || !configOK || !currentEnabled || currentInterval != interval ||
		!reflect.DeepEqual(baselineConfig, autoSyncConfigSnapshot(current.Extra)) ||
		!reflect.DeepEqual(baselineCredentials, cloneMap(current.Credentials)) {
		result.SkippedReason = ModelWhitelistAutoSyncSkipConcurrent
		return s.finishSkipped(ctx, account, interval, now, result)
	}
	baseline, custom, err := modelWhitelistBaselineMapping(current)
	if err != nil {
		return s.finishWithError(ctx, current, interval, now, result, err)
	}
	if custom {
		result.SkippedReason = ModelWhitelistAutoSyncSkipCustomMap
		return s.finishSkipped(ctx, current, interval, now, result)
	}
	result.Models = models
	result.ModelCount = len(models)

	next := make(map[string]string, len(models))
	for _, model := range models {
		next[model] = model
	}

	writer, ok := s.accountRepo.(modelWhitelistAutoSyncMappingWriter)
	if !ok {
		return s.finishWithError(ctx, account, interval, now, result, fmt.Errorf("account repository does not support model mapping writes"))
	}
	applied, writeErr := writer.UpdateAccountModelMappingCAS(ctx, current, baseline, next, autoSyncConfigSnapshot(current.Extra))
	if writeErr != nil {
		return s.finishWithError(ctx, account, interval, now, result, writeErr)
	}
	if !applied {
		// Somebody edited the account (mapping or credentials) while we fetched.
		// Nothing was written; retry on the normal cadence.
		result.SkippedReason = ModelWhitelistAutoSyncSkipConcurrent
		return s.finishSkipped(ctx, account, interval, now, result)
	}

	result.Applied = true
	state := ModelWhitelistAutoSyncState{
		LastRunAt:         modelWhitelistTimePtr(now),
		LastSuccessAt:     modelWhitelistTimePtr(now),
		NextRunAt:         modelWhitelistTimePtr(now.Add(effectiveModelWhitelistInterval(interval, 0))),
		LastAppliedModels: len(models),
	}
	result.State = &state
	if err := s.writeState(ctx, account.ID, &state); err != nil {
		logger.LegacyPrintf("service.model_whitelist_auto_sync", "account_id=%d state_write_failed: %v", account.ID, err)
	}
	s.refreshMetadataAfterWhitelistSync(ctx, current, models)
	if hasNewWhitelistModels(baseline, next) {
		s.syncChannelPricingAfterWhitelistSync(ctx, current)
	}
	return result, nil
}

func hasNewWhitelistModels(baseline, next map[string]string) bool {
	if len(next) == 0 {
		return false
	}
	if len(baseline) == 0 {
		return true
	}
	baseLower := make(map[string]struct{}, len(baseline))
	for model := range baseline {
		baseLower[strings.ToLower(strings.TrimSpace(model))] = struct{}{}
	}
	for model := range next {
		if _, exists := baseLower[strings.ToLower(strings.TrimSpace(model))]; !exists {
			return true
		}
	}
	return false
}

func (s *ModelWhitelistAutoSyncService) syncChannelPricingAfterWhitelistSync(ctx context.Context, account *Account) {
	if s == nil || s.channelPricingSyncer == nil || account == nil {
		return
	}
	seen := make(map[int64]struct{}, len(account.GroupIDs)+len(account.AccountGroups))
	groupIDs := make([]int64, 0, len(account.GroupIDs)+len(account.AccountGroups))
	for _, gid := range account.GroupIDs {
		if gid <= 0 {
			continue
		}
		if _, dup := seen[gid]; dup {
			continue
		}
		seen[gid] = struct{}{}
		groupIDs = append(groupIDs, gid)
	}
	for _, ag := range account.AccountGroups {
		if ag.GroupID <= 0 {
			continue
		}
		if _, dup := seen[ag.GroupID]; dup {
			continue
		}
		seen[ag.GroupID] = struct{}{}
		groupIDs = append(groupIDs, ag.GroupID)
	}
	if len(groupIDs) == 0 {
		return
	}
	syncCtx, cancel := context.WithTimeout(ctx, modelWhitelistChannelPricingSyncTimeout)
	defer cancel()
	for _, gid := range groupIDs {
		added, err := s.channelPricingSyncer.SyncGroupModelsToChannelPricing(syncCtx, gid)
		if err != nil {
			logger.LegacyPrintf("service.model_whitelist_auto_sync",
				"account_id=%d group_id=%d channel_pricing_sync_failed: %s",
				account.ID, gid, safeModelWhitelistError(err))
			continue
		}
		if added > 0 {
			logger.LegacyPrintf("service.model_whitelist_auto_sync",
				"account_id=%d group_id=%d channel_pricing_synced added=%d",
				account.ID, gid, added)
		}
	}
}

// refreshMetadataAfterWhitelistSync keeps extra.upstream_model_metadata in step
// with the freshly applied model whitelist. It is strictly best effort: the
// whitelist write and the next run have already been persisted, so a catalogue
// or persistence failure is only logged and can never roll back or delay the
// whitelist application or the schedule.
func (s *ModelWhitelistAutoSyncService) refreshMetadataAfterWhitelistSync(ctx context.Context, account *Account, models []string) {
	if s == nil || account == nil {
		return
	}
	refresher, ok := s.accountTestService.(modelWhitelistMetadataRefresher)
	if !ok {
		return
	}
	refreshCtx, cancel := context.WithTimeout(ctx, modelWhitelistMetadataRefreshTimeout)
	defer cancel()
	refreshResult, err := refresher.RefreshUpstreamModelMetadata(refreshCtx, account, models)
	if err != nil {
		logger.LegacyPrintf("service.model_whitelist_auto_sync",
			"account_id=%d metadata_refresh_failed: %s", account.ID, safeModelWhitelistError(err))
		return
	}
	if refreshResult.RegistryError != "" {
		logger.LegacyPrintf("service.model_whitelist_auto_sync",
			"account_id=%d metadata_refresh_degraded: models=%d enriched=%d registry_error=%s",
			account.ID, refreshResult.Models, refreshResult.Enriched, refreshResult.RegistryError)
	}
}

func cloneMap(input map[string]any) map[string]any {
	if input == nil {
		return map[string]any{}
	}
	output := make(map[string]any, len(input))
	for key, value := range input {
		output[key] = value
	}
	return output
}

func autoSyncConfigSnapshot(extra map[string]any) map[string]any {
	if extra == nil {
		return map[string]any{}
	}
	raw, ok := extra[ModelWhitelistAutoSyncExtraKey]
	if !ok {
		return map[string]any{}
	}
	config, ok := raw.(map[string]any)
	if !ok {
		return map[string]any{"invalid": true}
	}
	return cloneMap(config)
}

func (s *ModelWhitelistAutoSyncService) finishSkipped(ctx context.Context, account *Account, interval time.Duration, now time.Time, result ModelWhitelistAutoSyncResult) (ModelWhitelistAutoSyncResult, error) {
	state := ModelWhitelistAutoSyncState{
		LastRunAt:         modelWhitelistTimePtr(now),
		NextRunAt:         modelWhitelistTimePtr(now.Add(effectiveModelWhitelistInterval(interval, 0))),
		LastSkippedReason: result.SkippedReason,
	}
	if previous := decodeModelWhitelistAutoSyncState(account.Extra); previous != nil {
		state.LastSuccessAt = previous.LastSuccessAt
		state.ConsecutiveFailures = previous.ConsecutiveFailures
		state.LastError = previous.LastError
		state.LastErrorAt = previous.LastErrorAt
		state.LastAppliedModels = previous.LastAppliedModels
	}
	result.State = &state
	if err := s.writeState(ctx, account.ID, &state); err != nil {
		logger.LegacyPrintf("service.model_whitelist_auto_sync", "account_id=%d state_write_failed: %v", account.ID, err)
	}
	return result, nil
}

func (s *ModelWhitelistAutoSyncService) finishWithError(ctx context.Context, account *Account, interval time.Duration, now time.Time, result ModelWhitelistAutoSyncResult, runErr error) (ModelWhitelistAutoSyncResult, error) {
	failures := 1
	state := ModelWhitelistAutoSyncState{LastRunAt: modelWhitelistTimePtr(now)}
	if previous := decodeModelWhitelistAutoSyncState(account.Extra); previous != nil {
		failures = previous.ConsecutiveFailures + 1
		state.LastSuccessAt = previous.LastSuccessAt
		state.LastAppliedModels = previous.LastAppliedModels
	}
	state.ConsecutiveFailures = failures
	state.LastError = safeModelWhitelistError(runErr)
	state.LastErrorAt = modelWhitelistTimePtr(now)
	state.NextRunAt = modelWhitelistTimePtr(now.Add(modelWhitelistBackoff(interval, failures)))
	result.Error = state.LastError
	result.State = &state
	if err := s.writeState(ctx, account.ID, &state); err != nil {
		logger.LegacyPrintf("service.model_whitelist_auto_sync", "account_id=%d state_write_failed: %v", account.ID, err)
	}
	return result, runErr
}

func (s *ModelWhitelistAutoSyncService) writeState(ctx context.Context, accountID int64, state *ModelWhitelistAutoSyncState) error {
	if state == nil {
		return nil
	}
	// The upstream request context may already be deadline-exceeded when a
	// timeout is recorded. State is durable bookkeeping and must still be
	// persisted with a short independent timeout.
	stateCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.accountRepo.UpdateExtra(stateCtx, accountID, map[string]any{
		ModelWhitelistAutoSyncStateExtraKey: state.toMap(),
	})
}

func (s *ModelWhitelistAutoSyncService) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *ModelWhitelistAutoSyncService) tryAcquireLeaderLock(ctx context.Context, key string) (func(), bool, error) {
	lockTTL := modelWhitelistAutoSyncLeaderLockTTL
	lockCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if s.lockCache != nil {
		acquired, err := s.lockCache.TryAcquireLeaderLock(lockCtx, key, s.instanceID, lockTTL)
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

// modelWhitelistAutoSyncConfig reads the administrator-owned config object.
// ok=false means "no usable config" (absent or malformed), which the runner
// treats as disabled.
func modelWhitelistAutoSyncConfig(extra map[string]any) (enabled bool, interval time.Duration, ok bool) {
	return modelWhitelistAutoSyncConfigWithDefault(extra, modelWhitelistAutoSyncDefaultIntervalHours)
}

func modelWhitelistAutoSyncConfigWithDefault(extra map[string]any, defaultHours int) (enabled bool, interval time.Duration, ok bool) {
	return modelWhitelistAutoSyncConfigWithDefaults(extra, true, defaultHours)
}

func modelWhitelistAutoSyncConfigWithDefaults(extra map[string]any, defaultEnabled bool, defaultHours int) (enabled bool, interval time.Duration, ok bool) {
	if defaultHours < modelWhitelistAutoSyncMinIntervalHours {
		defaultHours = modelWhitelistAutoSyncDefaultIntervalHours
	}
	if defaultHours > modelWhitelistAutoSyncMaxIntervalHours {
		defaultHours = modelWhitelistAutoSyncMaxIntervalHours
	}
	// An account without an explicit config inherits global default_enabled and
	// default_interval_hours.
	if extra == nil {
		return defaultEnabled, time.Duration(defaultHours) * time.Hour, true
	}
	raw, exists := extra[ModelWhitelistAutoSyncExtraKey]
	if !exists || raw == nil {
		return defaultEnabled, time.Duration(defaultHours) * time.Hour, true
	}
	config, isMap := raw.(map[string]any)
	if !isMap {
		return false, 0, false
	}
	enabled, _ = config["enabled"].(bool)
	hours := defaultHours
	useGlobalInterval, _ := config["use_global_default_interval"].(bool)
	if !useGlobalInterval {
		if value, present := config["interval_hours"]; present && value != nil {
			if parsed, valid := modelWhitelistAutoSyncHours(value); valid && parsed > 0 {
				hours = parsed
			}
		}
	}
	if hours < modelWhitelistAutoSyncMinIntervalHours {
		hours = modelWhitelistAutoSyncMinIntervalHours
	}
	if hours > modelWhitelistAutoSyncMaxIntervalHours {
		hours = modelWhitelistAutoSyncMaxIntervalHours
	}
	return enabled, time.Duration(hours) * time.Hour, true
}

// modelWhitelistBaselineMapping returns the mapping the runner may overwrite.
// A non-object value or any non-identity entry is treated as an administrator's
// custom mapping and blocks the write.
func modelWhitelistBaselineMapping(account *Account) (map[string]string, bool, error) {
	baseline := map[string]string{}
	if account == nil || account.Credentials == nil {
		return baseline, false, nil
	}
	raw, exists := account.Credentials["model_mapping"]
	if !exists || raw == nil {
		return baseline, false, nil
	}
	payload, err := json.Marshal(raw)
	if err != nil {
		return nil, false, err
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil, true, nil
	}
	for key, value := range decoded {
		text, isString := value.(string)
		if !isString {
			return nil, true, nil
		}
		key = strings.TrimSpace(key)
		text = strings.TrimSpace(text)
		if key == "" {
			continue
		}
		if text != key {
			return nil, true, nil
		}
		baseline[key] = text
	}
	return baseline, false, nil
}

func normalizeModelIDs(input []string) []string {
	return sliceutil.SortedUniqueTrimmedStrings(input)
}

func effectiveModelWhitelistInterval(interval time.Duration, failures int) time.Duration {
	if interval <= 0 {
		interval = time.Duration(modelWhitelistAutoSyncDefaultIntervalHours) * time.Hour
	}
	if failures <= 0 {
		return interval
	}
	delay := modelWhitelistAutoSyncBackoffBase
	for i := 1; i < failures; i++ {
		if delay >= modelWhitelistAutoSyncBackoffMax {
			break
		}
		delay *= 2
	}
	if delay > modelWhitelistAutoSyncBackoffMax {
		delay = modelWhitelistAutoSyncBackoffMax
	}
	if delay < interval {
		delay = interval
	}
	return delay
}

func modelWhitelistBackoff(interval time.Duration, failures int) time.Duration {
	return effectiveModelWhitelistInterval(interval, failures)
}

func safeModelWhitelistError(err error) string {
	if err == nil {
		return ""
	}
	var syncErr *UpstreamModelSyncError
	if errors.As(err, &syncErr) {
		return syncErr.SafeMessage()
	}
	return "model_sync_failed"
}

func modelWhitelistTimePtr(value time.Time) *time.Time {
	utc := value.UTC()
	return &utc
}

// toMap renders the state for accounts.extra (RFC3339 strings survive JSON).
func (s *ModelWhitelistAutoSyncState) toMap() map[string]any {
	if s == nil {
		return nil
	}
	out := map[string]any{}
	if s.LastRunAt != nil {
		out["last_run_at"] = s.LastRunAt.UTC().Format(time.RFC3339)
	}
	if s.LastSuccessAt != nil {
		out["last_success_at"] = s.LastSuccessAt.UTC().Format(time.RFC3339)
	}
	if s.NextRunAt != nil {
		out["next_run_at"] = s.NextRunAt.UTC().Format(time.RFC3339)
	}
	if s.LastErrorAt != nil {
		out["last_error_at"] = s.LastErrorAt.UTC().Format(time.RFC3339)
	}
	if s.LastError != "" {
		out["last_error"] = s.LastError
	}
	if s.LastSkippedReason != "" {
		out["last_skipped_reason"] = s.LastSkippedReason
	}
	if s.ConsecutiveFailures > 0 {
		out["consecutive_failures"] = s.ConsecutiveFailures
	}
	if s.LastAppliedModels > 0 {
		out["last_applied_models"] = s.LastAppliedModels
	}
	return out
}

func decodeModelWhitelistAutoSyncState(extra map[string]any) *ModelWhitelistAutoSyncState {
	if extra == nil {
		return nil
	}
	return decodeModelWhitelistAutoSyncStateRaw(extra[ModelWhitelistAutoSyncStateExtraKey])
}

func decodeModelWhitelistAutoSyncStateRaw(raw any) *ModelWhitelistAutoSyncState {
	if raw == nil {
		return nil
	}
	decoded, ok := raw.(map[string]any)
	if !ok {
		payload, err := json.Marshal(raw)
		if err != nil {
			return nil
		}
		if err := json.Unmarshal(payload, &decoded); err != nil {
			return nil
		}
	}
	state := &ModelWhitelistAutoSyncState{}
	state.LastRunAt = parseModelWhitelistTime(decoded["last_run_at"])
	state.LastSuccessAt = parseModelWhitelistTime(decoded["last_success_at"])
	state.NextRunAt = parseModelWhitelistTime(decoded["next_run_at"])
	state.LastErrorAt = parseModelWhitelistTime(decoded["last_error_at"])
	if text, ok := decoded["last_error"].(string); ok {
		state.LastError = text
	}
	if text, ok := decoded["last_skipped_reason"].(string); ok {
		state.LastSkippedReason = text
	}
	state.ConsecutiveFailures = modelWhitelistIntValue(decoded["consecutive_failures"])
	state.LastAppliedModels = modelWhitelistIntValue(decoded["last_applied_models"])
	return state
}

// ClampModelWhitelistAutoSyncStateNextRunAt tightens a future non-backoff
// next_run_at when the effective sync interval is lowered so the shorter global
// default cadence takes effect immediately. Active failure backoff windows are
// preserved untouched.
func ClampModelWhitelistAutoSyncStateNextRunAt(rawState any, intervalHours int, now time.Time) (map[string]any, bool) {
	if rawState == nil || intervalHours < modelWhitelistAutoSyncMinIntervalHours {
		return nil, false
	}
	if intervalHours > modelWhitelistAutoSyncMaxIntervalHours {
		intervalHours = modelWhitelistAutoSyncMaxIntervalHours
	}
	state := decodeModelWhitelistAutoSyncStateRaw(rawState)
	if state == nil || state.NextRunAt == nil || state.ConsecutiveFailures > 0 {
		return nil, false
	}
	nowUTC := now.UTC()
	base := nowUTC
	if state.LastRunAt != nil && !state.LastRunAt.IsZero() {
		base = state.LastRunAt.UTC()
	}
	target := base.Add(time.Duration(intervalHours) * time.Hour)
	if target.Before(nowUTC) {
		target = nowUTC
	}
	if !state.NextRunAt.After(target) {
		return nil, false
	}
	state.NextRunAt = modelWhitelistTimePtr(target)
	return state.toMap(), true
}

func modelWhitelistIntValue(raw any) int {
	switch typed := raw.(type) {
	case int:
		return typed
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

func parseModelWhitelistTime(raw any) *time.Time {
	text, ok := raw.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return nil
	}
	utc := parsed.UTC()
	return &utc
}
