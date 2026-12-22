package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
)

// Upstream monitor is a light read model over the upstream billing probe that
// accounts already collect. It never calls an upstream by itself: the existing
// probe owns every network request, and this service only aggregates the stored
// snapshots plus a bounded history for the operations center page.
const (
	upstreamMonitorSampleInterval   = 5 * time.Minute
	upstreamMonitorSampleMaxAge     = 30 * time.Minute
	upstreamMonitorSampleRetention  = 14 * 24 * time.Hour
	upstreamMonitorRateRetention    = 90 * 24 * time.Hour
	upstreamMonitorLeaderLockKey    = "upstream:monitor:sampler:leader"
	upstreamMonitorLeaderLockTTL    = 4 * time.Minute
	upstreamMonitorDefaultHistory   = 7 * 24 * time.Hour
	upstreamMonitorMaxHistory       = 30 * 24 * time.Hour
	upstreamMonitorMaxHistoryPoints = 240
	upstreamMonitorMaxPageSize      = 200

	// Second batch: spend rollups and alerts. All windows stay bounded so the
	// page never reads the full sample history.
	upstreamMonitorDailyRetention  = 120 * 24 * time.Hour
	upstreamMonitorAlertRetention  = 90 * 24 * time.Hour
	upstreamMonitorAlertCooldown   = 6 * time.Hour
	upstreamMonitorRateAlertMinPct = 10.0
	upstreamMonitorBeijingOffset   = 8 * time.Hour

	// Guardrails against bogus spend spikes caused by switching balance scopes
	// or upstream glitches reporting 0/sentinel values for high-balance wallets.
	upstreamSpendAnomalyMinPrevBalance = 100.0
	upstreamSpendAnomalyDropRatio      = 0.90

	upstreamMonitorAckBatchMaxIDs     = 500
	upstreamMonitorProbeBatchMaxInput = 500

	// Third batch: plan, quota and subscription state stays read-only here. The
	// probe already parses /v1/usage; these limits only bound what the page
	// shows and when the sampler raises a quota or expiry alert.
	upstreamMonitorUsageAlertMinPct = 20.0
	upstreamMonitorExpireAlertDays  = 7
	upstreamMonitorUsageAlertMaxAge = 24 * time.Hour
	upstreamMonitorExportMaxRows    = 5000
)

// UpstreamMonitorBeijingZone is the fixed +08:00 day boundary used for "today"
// spend and the daily rollup. A fixed offset keeps the rollup stable on servers
// that run in UTC and do not ship a tz database.
var UpstreamMonitorBeijingZone = time.FixedZone("CST", int(upstreamMonitorBeijingOffset/time.Second))

const (
	UpstreamBalanceStatusOK          = "ok"
	UpstreamBalanceStatusPending     = "pending"
	UpstreamBalanceStatusStale       = "stale"
	UpstreamBalanceStatusFailed      = "failed"
	UpstreamBalanceStatusUnsupported = "unsupported"
	UpstreamBalanceStatusUnknown     = "unknown"

	// UpstreamBalanceDedupModeSite deduplicates multi-key accounts sharing the
	// same custom upstream host while preserving distinct proven user wallets.
	UpstreamBalanceDedupModeSite = "site"
	// UpstreamBalanceDedupModeWallet deduplicates only proven shared wallets.
	UpstreamBalanceDedupModeWallet = "wallet"
	// UpstreamBalanceDedupModeAccount sums every eligible account without dedup.
	UpstreamBalanceDedupModeAccount = "account"
)

// NormalizeUpstreamBalanceDedupMode canonicalizes the requested overview/trend
// balance aggregation mode, defaulting to "site".
func NormalizeUpstreamBalanceDedupMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case UpstreamBalanceDedupModeWallet:
		return UpstreamBalanceDedupModeWallet
	case UpstreamBalanceDedupModeAccount:
		return UpstreamBalanceDedupModeAccount
	default:
		return UpstreamBalanceDedupModeSite
	}
}

// UpstreamMonitorFilter is the account list query. Empty strings mean "all".
type UpstreamMonitorFilter struct {
	AccountID     int64
	Platform      string
	AccountType   string
	AccountStatus string
	Search        string
	BalanceStatus string
	Sort          string
	Page          int
	PageSize      int
}

// UpstreamMonitorAccount is one upstream account row with the balance and rate
// captured by the billing probe. All optional fields are nil until the probe
// has produced a value, so the UI does not have to guess a zero balance.
type UpstreamMonitorAccount struct {
	AccountID       int64      `json:"account_id"`
	Name            string     `json:"name"`
	Notes           string     `json:"notes,omitempty"`
	Platform        string     `json:"platform"`
	Type            string     `json:"type"`
	Status          string     `json:"status"`
	UpstreamKind    string     `json:"upstream_kind,omitempty"`
	Balance         *float64   `json:"balance"`
	WalletBalance   *float64   `json:"wallet_balance,omitempty"`
	WalletStatus    string     `json:"wallet_status,omitempty"`
	UnitAssumed     bool       `json:"unit_assumed,omitempty"`
	Unlimited       bool       `json:"unlimited"`
	Unit            string     `json:"unit"`
	BalanceStatus   string     `json:"balance_status"`
	BalanceReadAt   *time.Time `json:"balance_read_at"`
	BalanceFreshTo  *time.Time `json:"balance_fresh_until"`
	BalanceError    string     `json:"balance_error,omitempty"`
	Rate            *float64   `json:"rate"`
	RateStatus      string     `json:"rate_status,omitempty"`
	RateSynced      *float64   `json:"rate_synced,omitempty"`
	RateReadAt      *time.Time `json:"rate_read_at"`
	RateError       string     `json:"rate_error,omitempty"`
	RateSyncEnabled bool       `json:"rate_sync_enabled"`
	LastSampledAt   *time.Time `json:"last_sampled_at,omitempty"`
	AlertThreshold  *float64   `json:"alert_threshold,omitempty"`
	AlertEnabled    bool       `json:"alert_enabled"`
	// Usage is the plan, quota windows and expiry already present in the
	// stored balance snapshot; it is nil for upstreams that report none.
	Usage *UpstreamUsageSummary `json:"usage,omitempty"`
}

// UpstreamCurrencyTotal is the balance sum of one currency unit.
type UpstreamCurrencyTotal struct {
	Unit              string  `json:"unit"`
	Total             float64 `json:"total"`
	Accounts          int64   `json:"accounts"`
	UniqueWallets     int64   `json:"unique_wallets"`
	UniqueSites       int64   `json:"unique_sites,omitempty"`
	CollapsedAccounts int64   `json:"collapsed_accounts,omitempty"`
	DedupMode         string  `json:"dedup_mode"`
}

// UpstreamMonitorOverview is the header payload of the page. It is intentionally
// small and derives every number from the accounts table plus the two bounded
// history tables; no usage_logs scan is involved.
type UpstreamMonitorOverview struct {
	GeneratedAt      time.Time                `json:"generated_at"`
	TotalAccounts    int64                    `json:"total_accounts"`
	WithBalance      int64                    `json:"with_balance"`
	UniqueWallets    int64                    `json:"unique_wallets"`
	UniqueSites      int64                    `json:"unique_sites,omitempty"`
	DedupMode        string                   `json:"dedup_mode,omitempty"`
	Healthy          int64                    `json:"healthy"`
	Pending          int64                    `json:"pending"`
	Stale            int64                    `json:"stale"`
	Failed           int64                    `json:"failed"`
	Unsupported      int64                    `json:"unsupported"`
	Unknown          int64                    `json:"unknown"`
	RateKnown        int64                    `json:"rate_known"`
	RateChanges24h   int64                    `json:"rate_changes_24h"`
	Currencies       []UpstreamCurrencyTotal  `json:"currencies"`
	Attention        []UpstreamMonitorAccount `json:"attention"`
	LastSampleAt     *time.Time               `json:"last_sample_at,omitempty"`
	Spend            []UpstreamSpendTotal     `json:"spend"`
	OpenAlerts       int64                    `json:"open_alerts"`
	OpenAlertsByKind map[string]int           `json:"open_alerts_by_kind"`
}

// UpstreamSpendTotal is balance-derived spend for one currency. "Spend" means
// the sampled balance dropped between two consecutive samples; top-ups are not
// counted, so the page labels the number as an estimate instead of pretending
// it is an invoice.
type UpstreamSpendTotal struct {
	Unit       string  `json:"unit"`
	Today      float64 `json:"today"`
	Last7Days  float64 `json:"last_7_days"`
	Last30Days float64 `json:"last_30_days"`
}

// UpstreamTrendPoint is one day of the daily rollup for one currency.
type UpstreamTrendPoint struct {
	Day          string   `json:"day"`
	Unit         string   `json:"unit"`
	Spend        float64  `json:"spend"`
	BalanceClose *float64 `json:"balance_close,omitempty"`
	Accounts     int64    `json:"accounts"`
}

// UpstreamAlertRule is the per-account alert configuration. No row means the
// account is not alerting at all.
type UpstreamAlertRule struct {
	AccountID  int64   `json:"account_id"`
	Threshold  float64 `json:"threshold"`
	Unit       string  `json:"unit"`
	RateMinPct float64 `json:"rate_min_pct"`
	// UsageMinPct alerts when the tightest quota window keeps less than this
	// percentage of its limit. Zero falls back to the built-in default.
	UsageMinPct float64 `json:"usage_min_pct"`
	// ExpireDays alerts when a subscription or key expires within this many
	// days. Zero falls back to the built-in default.
	ExpireDays int       `json:"expire_days"`
	Enabled    bool      `json:"enabled"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// UpstreamAlert is one recorded alert.
type UpstreamAlert struct {
	ID               int64      `json:"id"`
	AccountID        int64      `json:"account_id"`
	Name             string     `json:"name"`
	Kind             string     `json:"kind"`
	Level            string     `json:"level"`
	Balance          *float64   `json:"balance,omitempty"`
	Threshold        *float64   `json:"threshold,omitempty"`
	Unit             string     `json:"unit"`
	OldRate          *float64   `json:"old_rate,omitempty"`
	NewRate          *float64   `json:"new_rate,omitempty"`
	Message          string     `json:"message"`
	CreatedAt        time.Time  `json:"created_at"`
	AckedAt          *time.Time `json:"acked_at,omitempty"`
	UpstreamDedupKey string     `json:"-"`
	UpstreamHost     string     `json:"-"`
}

// UpstreamAlertFilter queries recorded alerts. Acked is "", "open" or "acked".
type UpstreamAlertFilter struct {
	AccountID int64
	Kind      string
	Acked     string
	From      time.Time
	Page      int
	PageSize  int
}

// UpstreamAlertAckBatchRequest acknowledges matching open alerts idempotently.
type UpstreamAlertAckBatchRequest struct {
	IDs        []int64 `json:"ids"`
	Kind       string  `json:"kind"`
	AllOpen    bool    `json:"all_open"`
	BeforeDays int     `json:"before_days"`
	AccountID  int64   `json:"account_id"`
}

// UpstreamProbeUnhealthyRequest re-probes failed/stale (or explicit) accounts.
type UpstreamProbeUnhealthyRequest struct {
	Statuses   []string `json:"statuses"`
	AccountIDs []int64  `json:"account_ids"`
	Limit      int      `json:"limit"`
}

// UpstreamProbeUnhealthyResult summarizes one bounded unhealthy re-probe batch.
type UpstreamProbeUnhealthyResult struct {
	Requested  int     `json:"requested"`
	Probed     int     `json:"probed"`
	Succeeded  int     `json:"succeeded"`
	Failed     int     `json:"failed"`
	AccountIDs []int64 `json:"account_ids"`
}

// UpstreamMonitorProber runs bounded live probes via UpstreamBillingProbeService.
type UpstreamMonitorProber interface {
	ProbeAccounts(ctx context.Context, accountIDs []int64) []UpstreamBillingProbeResult
}

// Alert kinds raised by the sampler. Balance and rate kinds came with the
// second batch; the usage kinds read the plan and expiry the probe stored.
const (
	UpstreamAlertKindBalanceDepleted = "balance_depleted"
	UpstreamAlertKindBalanceLow      = "balance_low"
	UpstreamAlertKindRateJump        = "rate_jump"
	UpstreamAlertKindQuotaLow        = "quota_low"
	UpstreamAlertKindExpiring        = "subscription_expiring"
)

// UpstreamUsageWindow is one quota window the upstream reported: daily,
// weekly, monthly, or a key rate-limit window such as 5h or 1d.
type UpstreamUsageWindow struct {
	Window       string     `json:"window"`
	Limit        float64    `json:"limit"`
	Used         float64    `json:"used"`
	Remaining    float64    `json:"remaining"`
	RemainingPct float64    `json:"remaining_pct"`
	ResetAt      *time.Time `json:"reset_at,omitempty"`
}

// UpstreamUsageSummary is the plan and quota projection of the balance
// snapshot. Unrestricted wallet accounts usually only carry Mode and
// KeyStatus; subscription and quota-limited keys add windows and an expiry.
type UpstreamUsageSummary struct {
	Mode            string                `json:"mode,omitempty"`
	KeyStatus       string                `json:"key_status,omitempty"`
	PlanName        string                `json:"plan_name,omitempty"`
	Unit            string                `json:"unit,omitempty"`
	Unlimited       bool                  `json:"unlimited"`
	Limit           *float64              `json:"limit,omitempty"`
	Used            *float64              `json:"used,omitempty"`
	Remaining       *float64              `json:"remaining,omitempty"`
	MinRemainingPct *float64              `json:"min_remaining_pct,omitempty"`
	Windows         []UpstreamUsageWindow `json:"windows,omitempty"`
	ExpiresAt       *time.Time            `json:"expires_at,omitempty"`
	ReceivedAt      *time.Time            `json:"received_at,omitempty"`
	Status          string                `json:"status,omitempty"`
}

// UpstreamMonitorPoint is one sampled balance value.
type UpstreamMonitorPoint struct {
	Balance   float64   `json:"balance"`
	Unit      string    `json:"unit"`
	SampledAt time.Time `json:"sampled_at"`
}

// UpstreamRateChange is one observed upstream billing-rate change.
type UpstreamRateChange struct {
	ID        int64     `json:"id"`
	AccountID int64     `json:"account_id"`
	Name      string    `json:"name"`
	OldRate   float64   `json:"old_rate"`
	NewRate   float64   `json:"new_rate"`
	ChangePct float64   `json:"change_pct"`
	ChangedAt time.Time `json:"changed_at"`
}

// UpstreamRateFilter queries the rate change history.
type UpstreamRateFilter struct {
	AccountID int64
	From      time.Time
	// MinPct drops moves smaller than this absolute percentage. Zero means all.
	MinPct   float64
	Page     int
	PageSize int
}

// UpstreamProbeSnapshot is the raw text projection read from accounts.extra.
type UpstreamProbeSnapshot struct {
	AccountID     int64
	BalanceStatus string
	BalanceText   string
	// BalanceScope identifies which balance field BalanceText came from:
	// "" / "remaining" for the key/account remaining quota, "wallet" when
	// falling back to wallet_balance (for example an unlimited New API key).
	BalanceScope        string
	Unit                string
	Unlimited           bool
	WalletStatus        string
	WalletGroupKey      string
	WalletRouteIdentity string
	WalletUserID        int64
	UpstreamSite        string
	RateText            string
	// BalanceJSON is the raw upstream_billing_probe.balance object. The probe
	// already parsed /v1/usage into it, so plan and quota state cost no extra
	// request; ParseUpstreamUsageSummary only reshapes it for readers.
	BalanceJSON string
	Usage       *UpstreamUsageSummary
}

// UpstreamMonitorState is the last value observed by the sampler. It keeps
// change detection to one indexed row per account instead of a lateral scan.
type UpstreamMonitorState struct {
	LastBalance  *float64
	LastUnit     string
	LastRate     *float64
	LastSampleAt *time.Time
}

// UpstreamSampleWrite is one change the sampler applies in a transaction.
type UpstreamSampleWrite struct {
	AccountID        int64
	HasBalance       bool
	Balance          float64
	Unit             string
	BalanceStateUnit string
	SampledAt        *time.Time
	HasRate          bool
	Rate             float64
	PreviousRate     *float64
	RateChanged      bool
	// Spend is the balance drop since the previous sample, in the sample unit.
	// A top-up or a currency change leaves it at zero.
	Spend float64
}

// UpstreamMonitorSampleResult reports what one sampling cycle did.
type UpstreamMonitorSampleResult struct {
	Scanned     int `json:"scanned"`
	Sampled     int `json:"sampled"`
	RateChanges int `json:"rate_changes"`
	Alerts      int `json:"alerts"`
}

// UpstreamMonitorRepository is the read/write boundary.
type UpstreamMonitorRepository interface {
	ListAccounts(ctx context.Context, filter UpstreamMonitorFilter) ([]UpstreamMonitorAccount, int64, error)
	Overview(ctx context.Context, now time.Time) (UpstreamMonitorOverview, error)
	BalanceHistory(ctx context.Context, accountID int64, from time.Time) ([]UpstreamMonitorPoint, error)
	RateChanges(ctx context.Context, filter UpstreamRateFilter) ([]UpstreamRateChange, int64, error)
	ListProbeSnapshots(ctx context.Context) ([]UpstreamProbeSnapshot, error)
	LoadSampleStates(ctx context.Context) (map[int64]UpstreamMonitorState, error)
	ApplySamples(ctx context.Context, writes []UpstreamSampleWrite, pruneSamplesBefore, pruneRatesBefore, pruneDailyBefore time.Time) error

	// Second batch: spend rollups and alerts.
	SpendTotals(ctx context.Context, today time.Time) ([]UpstreamSpendTotal, error)
	OpenAlertCount(ctx context.Context, since time.Time) (int64, error)
	OpenAlertCountsByKind(ctx context.Context, since time.Time) (map[string]int, error)
	Trend(ctx context.Context, from time.Time) ([]UpstreamTrendPoint, error)
	LoadAlertRules(ctx context.Context) (map[int64]UpstreamAlertRule, error)
	UpsertAlertRule(ctx context.Context, rule UpstreamAlertRule) (UpstreamAlertRule, error)
	DeleteAlertRule(ctx context.Context, accountID int64) error
	RecordAlerts(ctx context.Context, alerts []UpstreamAlert, cooldownSince time.Time) (int, error)
	Alerts(ctx context.Context, filter UpstreamAlertFilter) ([]UpstreamAlert, int64, error)
	AckAlert(ctx context.Context, id int64) error
	AckAlertsBatch(ctx context.Context, req UpstreamAlertAckBatchRequest, before *time.Time) (int64, error)
	FilterMainSiteActiveAccountIDs(ctx context.Context, ids []int64) ([]int64, error)
	ListUnhealthyAccountIDs(ctx context.Context, statuses []string, limit int) ([]int64, error)
	ListAccountsForExport(ctx context.Context, filter UpstreamMonitorFilter, limit int) ([]UpstreamMonitorAccount, error)
}

// UpstreamMonitorDedupModeRepository is an optional extension implemented by the
// PostgreSQL repository to evaluate Overview and Trend under an explicit
// aggregation mode ("site" | "wallet" | "account") without breaking existing
// repository mocks.
type UpstreamMonitorDedupModeRepository interface {
	OverviewWithDedupMode(ctx context.Context, now time.Time, dedupMode string) (UpstreamMonitorOverview, error)
	TrendWithDedupMode(ctx context.Context, from time.Time, dedupMode string) ([]UpstreamTrendPoint, error)
}

// UpstreamMonitorService serves the operations center page and runs the sampler.
type UpstreamMonitorService struct {
	repo       UpstreamMonitorRepository
	prober     UpstreamMonitorProber
	lockCache  LeaderLockCache
	db         *sql.DB
	instanceID string
	hub        *NotificationHub

	// ponytail: retries are process-local and bounded to one alert per account/kind;
	// durable retries across leader changes would need an outbox.
	sampleMu                 sync.Mutex
	pendingAlerts            map[string]UpstreamAlert
	lastUpstreamBalanceAlert map[string]time.Time
}

func NewUpstreamMonitorService(repo UpstreamMonitorRepository) *UpstreamMonitorService {
	return &UpstreamMonitorService{repo: repo, instanceID: uuid.NewString()}
}

// SetNotificationHub routes upstream alerts through the shared notification
// hub instead of a private Bark/email loop. Nil keeps alerts local-only, which
// is what tests and single-purpose tools want.
func (s *UpstreamMonitorService) SetNotificationHub(hub *NotificationHub) {
	if s == nil {
		return
	}
	s.hub = hub
}

// publishAlerts hands newly recorded alerts to the shared channels. Dedupe keys
// mirror the database cooldown, so the six-hour rule holds even when several
// instances sample the same account.
func (s *UpstreamMonitorService) publishAlerts(ctx context.Context, alerts []UpstreamAlert) {
	if s == nil || s.hub == nil || len(alerts) == 0 {
		return
	}
	for _, alert := range alerts {
		level := NotificationLevelWarning
		if alert.Level == "critical" {
			level = NotificationLevelCritical
		}
		title := fmt.Sprintf("上游账号告警 #%d", alert.AccountID)
		if alert.Name != "" {
			title = fmt.Sprintf("上游账号告警 · %s", alert.Name)
		}
		dedupeKey := fmt.Sprintf("upstream:alert:%d:%s", alert.AccountID, alert.Kind)
		if alert.UpstreamDedupKey != "" {
			dedupeKey = fmt.Sprintf("upstream:alert:up:%s:%s", alert.UpstreamDedupKey, alert.Kind)
		}
		meta := map[string]string{
			"account_id": strconv.FormatInt(alert.AccountID, 10),
			"kind":       alert.Kind,
		}
		if alert.UpstreamHost != "" {
			meta["upstream_host"] = alert.UpstreamHost
		}
		s.hub.Publish(ctx, NotificationMessage{
			EventKind: "upstream.alert",
			DedupeKey: dedupeKey,
			Title:     title,
			Body:      alert.Message,
			Level:     level,
			Group:     "上游监控",
			Target:    NotificationTargetAdmins,
			Metadata:  meta,
		})
	}
}

// SetProbeService attaches the existing billing probe service so operators
// can re-probe failed/stale accounts directly from the monitor page.
func (s *UpstreamMonitorService) SetProbeService(prober UpstreamMonitorProber) {
	if s == nil {
		return
	}
	s.prober = prober
}

// SetLeaderLock injects cross-instance coordination. Without it the sampler
// still runs, which keeps local development and single-instance setups working.
func (s *UpstreamMonitorService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if s == nil {
		return
	}
	s.lockCache = lockCache
	s.db = db
}

func (s *UpstreamMonitorService) List(ctx context.Context, filter UpstreamMonitorFilter) ([]UpstreamMonitorAccount, int64, error) {
	filter = normalizeUpstreamMonitorFilter(filter)
	rows, total, err := s.repo.ListAccounts(ctx, filter)
	if err != nil {
		return nil, 0, err
	}
	now := time.Now().UTC()
	for i := range rows {
		rows[i].finalize(now)
	}
	return rows, total, nil
}

func (s *UpstreamMonitorService) Overview(ctx context.Context) (UpstreamMonitorOverview, error) {
	return s.OverviewWithDedupMode(ctx, UpstreamBalanceDedupModeSite)
}

func (s *UpstreamMonitorService) OverviewWithDedupMode(ctx context.Context, dedupMode string) (UpstreamMonitorOverview, error) {
	mode := NormalizeUpstreamBalanceDedupMode(dedupMode)
	now := time.Now().UTC()
	var (
		overview UpstreamMonitorOverview
		err      error
	)
	if modeRepo, ok := s.repo.(UpstreamMonitorDedupModeRepository); ok {
		overview, err = modeRepo.OverviewWithDedupMode(ctx, now, mode)
	} else {
		overview, err = s.repo.Overview(ctx, now)
	}
	if err != nil {
		return UpstreamMonitorOverview{}, err
	}
	overview.DedupMode = mode
	for i := range overview.Attention {
		overview.Attention[i].finalize(now)
	}
	if overview.Currencies == nil {
		overview.Currencies = []UpstreamCurrencyTotal{}
	}
	for i := range overview.Currencies {
		if overview.Currencies[i].Accounts > overview.Currencies[i].UniqueWallets && overview.Currencies[i].UniqueWallets > 0 {
			overview.Currencies[i].CollapsedAccounts = overview.Currencies[i].Accounts - overview.Currencies[i].UniqueWallets
		}
	}
	if overview.Attention == nil {
		overview.Attention = []UpstreamMonitorAccount{}
	}
	spend, err := s.repo.SpendTotals(ctx, now)
	if err != nil {
		return UpstreamMonitorOverview{}, err
	}
	if spend == nil {
		spend = []UpstreamSpendTotal{}
	}
	overview.Spend = spend
	byKind, err := s.repo.OpenAlertCountsByKind(ctx, now.Add(-upstreamMonitorAlertRetention))
	if err != nil {
		return UpstreamMonitorOverview{}, err
	}
	normalizedKinds := defaultUpstreamOpenAlertsByKind()
	var totalOpen int64
	for kind, count := range byKind {
		if count < 0 {
			continue
		}
		normalizedKinds[kind] = count
		totalOpen += int64(count)
	}
	overview.OpenAlertsByKind = normalizedKinds
	overview.OpenAlerts = totalOpen
	return overview, nil
}

func defaultUpstreamOpenAlertsByKind() map[string]int {
	return map[string]int{
		UpstreamAlertKindBalanceLow:      0,
		UpstreamAlertKindBalanceDepleted: 0,
		UpstreamAlertKindQuotaLow:        0,
		UpstreamAlertKindExpiring:        0,
		UpstreamAlertKindRateJump:        0,
	}
}

func (s *UpstreamMonitorService) History(ctx context.Context, accountID int64, from time.Time) ([]UpstreamMonitorPoint, error) {
	if accountID <= 0 {
		return []UpstreamMonitorPoint{}, nil
	}
	now := time.Now().UTC()
	if from.IsZero() {
		from = now.Add(-upstreamMonitorDefaultHistory)
	}
	if from.Before(now.Add(-upstreamMonitorMaxHistory)) {
		from = now.Add(-upstreamMonitorMaxHistory)
	}
	points, err := s.repo.BalanceHistory(ctx, accountID, from)
	if err != nil {
		return nil, err
	}
	return downsampleUpstreamPoints(points, upstreamMonitorMaxHistoryPoints), nil
}

func (s *UpstreamMonitorService) RateChanges(ctx context.Context, filter UpstreamRateFilter) ([]UpstreamRateChange, int64, error) {
	now := time.Now().UTC()
	if filter.From.IsZero() || filter.From.Before(now.Add(-upstreamMonitorRateRetention)) {
		filter.From = now.Add(-7 * 24 * time.Hour)
	}
	if filter.AccountID < 0 {
		filter.AccountID = 0
	}
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > upstreamMonitorMaxPageSize {
		filter.PageSize = upstreamMonitorMaxPageSize
	}
	if filter.MinPct < 0 {
		filter.MinPct = 0
	}
	if filter.MinPct > 100 {
		filter.MinPct = 100
	}
	return s.repo.RateChanges(ctx, filter)
}

// SampleNow collects one bounded snapshot pass. It reads only accounts.extra,
// so it adds no upstream requests and no usage_logs work.
func (s *UpstreamMonitorService) SampleNow(ctx context.Context) (UpstreamMonitorSampleResult, error) {
	s.sampleMu.Lock()
	defer s.sampleMu.Unlock()

	var result UpstreamMonitorSampleResult
	snapshots, err := s.repo.ListProbeSnapshots(ctx)
	if err != nil {
		return result, err
	}
	result.Scanned = len(snapshots)
	if len(snapshots) == 0 && len(s.pendingAlerts) == 0 {
		return result, nil
	}
	states, err := s.repo.LoadSampleStates(ctx)
	if err != nil {
		return result, err
	}
	now := time.Now().UTC()
	writes := buildUpstreamSampleWrites(snapshots, states, now)
	if len(writes) == 0 && len(s.pendingAlerts) == 0 {
		return result, nil
	}
	for _, write := range writes {
		if write.SampledAt != nil {
			result.Sampled++
		}
		if write.RateChanged {
			result.RateChanges++
		}
	}
	rules, err := s.repo.LoadAlertRules(ctx)
	if err != nil {
		return result, err
	}
	alerts := buildUpstreamAlerts(writes, rules)
	alerts = deduplicateUpstreamMonitorBalanceAlerts(alerts, snapshots)
	alerts = s.filterUpstreamMonitorBalanceCooldown(alerts, now)
	alerts = append(alerts, buildUpstreamUsageAlerts(snapshots, rules, now)...)
	cooldownSince := now.Add(-upstreamMonitorAlertCooldown)
	accounts := make(map[int64]bool, len(snapshots))
	for _, snapshot := range snapshots {
		accounts[snapshot.AccountID] = true
	}
	for key, alert := range s.pendingAlerts {
		if !accounts[alert.AccountID] {
			delete(s.pendingAlerts, key)
		}
	}
	if s.pendingAlerts == nil {
		s.pendingAlerts = make(map[string]UpstreamAlert)
	}
	for _, alert := range alerts {
		key := upstreamPendingAlertKey(alert)
		if _, pending := s.pendingAlerts[key]; !pending {
			s.pendingAlerts[key] = alert
		}
	}
	alerts = alerts[:0]
	for _, alert := range s.pendingAlerts {
		// A successful retry starts the same six-hour cooldown as a fresh alert.
		alert.CreatedAt = now
		alerts = append(alerts, alert)
	}
	var recordErr error
	if len(alerts) > 0 {
		var recorded int
		recorded, recordErr = s.repo.RecordAlerts(ctx, alerts, cooldownSince)
		if recordErr == nil {
			result.Alerts = recorded
			s.pendingAlerts = nil
			s.recordUpstreamMonitorBalanceCooldown(alerts, now)
			s.publishAlerts(ctx, alerts)
		}
	}
	err = s.repo.ApplySamples(
		ctx,
		writes,
		now.Add(-upstreamMonitorSampleRetention),
		now.Add(-upstreamMonitorRateRetention),
		now.Add(-upstreamMonitorDailyRetention),
	)
	return result, errors.Join(recordErr, err)
}

// Start runs the sampler until ctx is cancelled. Leadership is re-contested on
// every cycle so several gateway instances can share one database safely.
func (s *UpstreamMonitorService) Start(ctx context.Context) {
	if s == nil || s.repo == nil {
		return
	}
	go func() {
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.runOnce(ctx)
		}
		ticker := time.NewTicker(upstreamMonitorSampleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runOnce(ctx)
			}
		}
	}()
}

func (s *UpstreamMonitorService) runOnce(ctx context.Context) {
	release, ok := tryAcquireSingletonLeaderLock(ctx, s.lockCache, s.db, upstreamMonitorLeaderLockKey, s.instanceID, upstreamMonitorLeaderLockTTL)
	if !ok {
		return
	}
	defer release()

	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result, err := s.SampleNow(runCtx)
	if err != nil {
		slog.Warn("upstream_monitor_sample_failed", "error", err)
		return
	}
	if result.Sampled > 0 || result.RateChanges > 0 {
		slog.Info("upstream_monitor_sampled", "scanned", result.Scanned, "samples", result.Sampled, "rate_changes", result.RateChanges)
	}
}

// Trend returns the daily rollup for the last N days (7, 14 or 30).
func (s *UpstreamMonitorService) Trend(ctx context.Context, days int) ([]UpstreamTrendPoint, error) {
	return s.TrendWithDedupMode(ctx, days, UpstreamBalanceDedupModeSite)
}

// TrendWithDedupMode returns the daily rollup under an explicit balance
// deduplication mode ("site" | "wallet" | "account").
func (s *UpstreamMonitorService) TrendWithDedupMode(ctx context.Context, days int, dedupMode string) ([]UpstreamTrendPoint, error) {
	if days <= 0 {
		days = 7
	}
	if days > 30 {
		days = 30
	}
	mode := NormalizeUpstreamBalanceDedupMode(dedupMode)
	from := beginOfUpstreamBeijingDay(time.Now().UTC()).AddDate(0, 0, -(days - 1))
	var (
		points []UpstreamTrendPoint
		err    error
	)
	if modeRepo, ok := s.repo.(UpstreamMonitorDedupModeRepository); ok {
		points, err = modeRepo.TrendWithDedupMode(ctx, from, mode)
	} else {
		points, err = s.repo.Trend(ctx, from)
	}
	if err != nil {
		return nil, err
	}
	if points == nil {
		points = []UpstreamTrendPoint{}
	}
	return points, nil
}

// AlertRules returns every per-account rule. The page merges it with the account
// list client-side; the sampler uses the same map.
func (s *UpstreamMonitorService) AlertRules(ctx context.Context) (map[int64]UpstreamAlertRule, error) {
	return s.repo.LoadAlertRules(ctx)
}

// SaveAlertRule creates or updates one account rule.
func (s *UpstreamMonitorService) SaveAlertRule(ctx context.Context, rule UpstreamAlertRule) (UpstreamAlertRule, error) {
	if rule.AccountID <= 0 {
		return UpstreamAlertRule{}, fmt.Errorf("invalid account id")
	}
	if rule.Threshold < 0 {
		rule.Threshold = 0
	}
	if rule.RateMinPct < 0 {
		rule.RateMinPct = 0
	}
	if rule.RateMinPct > 100 {
		rule.RateMinPct = 100
	}
	if rule.UsageMinPct < 0 {
		rule.UsageMinPct = 0
	}
	if rule.UsageMinPct > 100 {
		rule.UsageMinPct = 100
	}
	if rule.ExpireDays < 0 {
		rule.ExpireDays = 0
	}
	if rule.ExpireDays > 365 {
		rule.ExpireDays = 365
	}
	rule.Unit = strings.TrimSpace(rule.Unit)
	if rule.Unit != "" {
		rule.Unit = NormalizeUpstreamUnit(rule.Unit)
	}
	if len(rule.Unit) > 16 {
		rule.Unit = rule.Unit[:16]
	}
	return s.repo.UpsertAlertRule(ctx, rule)
}

func (s *UpstreamMonitorService) DeleteAlertRule(ctx context.Context, accountID int64) error {
	if accountID <= 0 {
		return fmt.Errorf("invalid account id")
	}
	return s.repo.DeleteAlertRule(ctx, accountID)
}

func (s *UpstreamMonitorService) Alerts(ctx context.Context, filter UpstreamAlertFilter) ([]UpstreamAlert, int64, error) {
	filter = normalizeUpstreamAlertFilter(filter)
	return s.repo.Alerts(ctx, filter)
}

func (s *UpstreamMonitorService) AckAlert(ctx context.Context, id int64) error {
	if id <= 0 {
		return fmt.Errorf("invalid alert id")
	}
	return s.repo.AckAlert(ctx, id)
}

func isValidUpstreamAlertKind(kind string) bool {
	switch kind {
	case UpstreamAlertKindBalanceLow,
		UpstreamAlertKindBalanceDepleted,
		UpstreamAlertKindRateJump,
		UpstreamAlertKindQuotaLow,
		UpstreamAlertKindExpiring:
		return true
	default:
		return false
	}
}

func (s *UpstreamMonitorService) AckAlertsBatch(ctx context.Context, req UpstreamAlertAckBatchRequest) (int64, error) {
	req.Kind = strings.TrimSpace(req.Kind)
	if req.Kind != "" && !isValidUpstreamAlertKind(req.Kind) {
		return 0, infraerrors.BadRequest("INVALID_ACK_BATCH", "invalid alert kind")
	}
	if req.AccountID < 0 {
		return 0, infraerrors.BadRequest("INVALID_ACK_BATCH", "invalid account id")
	}
	if req.BeforeDays < 0 || req.BeforeDays > 365 {
		return 0, infraerrors.BadRequest("INVALID_ACK_BATCH", "before_days must be between 0 and 365")
	}
	if len(req.IDs) > upstreamMonitorAckBatchMaxIDs {
		return 0, infraerrors.BadRequest("INVALID_ACK_BATCH", "ids limit exceeded (max 500)")
	}
	if len(req.IDs) > 0 {
		dedup := make([]int64, 0, len(req.IDs))
		seen := make(map[int64]struct{}, len(req.IDs))
		for _, id := range req.IDs {
			if id <= 0 {
				return 0, infraerrors.BadRequest("INVALID_ACK_BATCH", "ids must contain only positive integers")
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			dedup = append(dedup, id)
		}
		req.IDs = dedup
	}
	if len(req.IDs) == 0 && req.Kind == "" && !req.AllOpen && req.BeforeDays == 0 && req.AccountID == 0 {
		return 0, infraerrors.BadRequest("INVALID_ACK_BATCH", "at least one filter scope is required")
	}
	var before *time.Time
	if req.BeforeDays > 0 {
		cutoff := time.Now().UTC().AddDate(0, 0, -req.BeforeDays)
		before = &cutoff
	}
	return s.repo.AckAlertsBatch(ctx, req, before)
}

func (s *UpstreamMonitorService) ProbeUnhealthy(ctx context.Context, req UpstreamProbeUnhealthyRequest) (UpstreamProbeUnhealthyResult, error) {
	result := UpstreamProbeUnhealthyResult{AccountIDs: []int64{}}
	if s == nil || s.prober == nil {
		return result, ErrUpstreamBillingProbeUnavailable
	}
	limit := req.Limit
	if limit <= 0 || limit > UpstreamBillingProbeMaxBatchSize {
		limit = UpstreamBillingProbeMaxBatchSize
	}
	var targetIDs []int64
	if len(req.AccountIDs) > 0 {
		if len(req.AccountIDs) > upstreamMonitorProbeBatchMaxInput {
			return result, infraerrors.BadRequest("INVALID_PROBE_UNHEALTHY", "account_ids limit exceeded (max 500)")
		}
		dedupIDs := make([]int64, 0, len(req.AccountIDs))
		seen := make(map[int64]struct{}, len(req.AccountIDs))
		for _, id := range req.AccountIDs {
			if id <= 0 {
				return result, infraerrors.BadRequest("INVALID_PROBE_UNHEALTHY", "account_ids must contain only positive integers")
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			dedupIDs = append(dedupIDs, id)
		}
		filtered, err := s.repo.FilterMainSiteActiveAccountIDs(ctx, dedupIDs)
		if err != nil {
			return result, err
		}
		if len(filtered) > limit {
			filtered = filtered[:limit]
		}
		targetIDs = filtered
	} else {
		statuses := req.Statuses
		if len(statuses) == 0 {
			statuses = []string{UpstreamBalanceStatusFailed, UpstreamBalanceStatusStale}
		}
		normalizedStatuses := make([]string, 0, len(statuses))
		seenStatus := make(map[string]struct{}, len(statuses))
		for _, raw := range statuses {
			status := strings.ToLower(strings.TrimSpace(raw))
			switch status {
			case UpstreamBalanceStatusFailed, UpstreamBalanceStatusStale, UpstreamBalanceStatusUnknown, UpstreamBalanceStatusPending:
				if _, ok := seenStatus[status]; !ok {
					seenStatus[status] = struct{}{}
					normalizedStatuses = append(normalizedStatuses, status)
				}
			default:
				return result, infraerrors.BadRequest("INVALID_PROBE_UNHEALTHY", "invalid status filter")
			}
		}
		var err error
		targetIDs, err = s.repo.ListUnhealthyAccountIDs(ctx, normalizedStatuses, limit)
		if err != nil {
			return result, err
		}
	}
	result.Requested = len(targetIDs)
	result.AccountIDs = append([]int64{}, targetIDs...)
	if len(targetIDs) == 0 {
		return result, nil
	}
	probeResults := s.prober.ProbeAccounts(ctx, targetIDs)
	result.Probed = len(probeResults)
	for _, item := range probeResults {
		if item.Error == "" && item.Snapshot != nil &&
			((item.Snapshot.Balance != nil && item.Snapshot.Balance.Status == UpstreamBillingProbeStatusOK) ||
				(item.Snapshot.Balance == nil && item.Snapshot.Status == UpstreamBillingProbeStatusOK)) {
			result.Succeeded++
		} else {
			result.Failed++
		}
	}
	if _, err := s.SampleNow(ctx); err != nil {
		slog.Warn("upstream_monitor_post_probe_sample_failed", "requested", result.Requested, "error", err)
	}
	return result, nil
}

// ExportAccounts returns the filtered rows for CSV export. The limit keeps one
// click from turning into an unbounded query.
func (s *UpstreamMonitorService) ExportAccounts(ctx context.Context, filter UpstreamMonitorFilter, limit int) ([]UpstreamMonitorAccount, error) {
	filter = normalizeUpstreamMonitorFilter(filter)
	if limit <= 0 || limit > upstreamMonitorExportMaxRows {
		limit = upstreamMonitorExportMaxRows
	}
	rows, err := s.repo.ListAccountsForExport(ctx, filter, limit)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	for i := range rows {
		rows[i].finalize(now)
	}
	return rows, nil
}

func normalizeUpstreamMonitorFilter(filter UpstreamMonitorFilter) UpstreamMonitorFilter {
	filter.Platform = strings.TrimSpace(filter.Platform)
	filter.AccountType = strings.TrimSpace(filter.AccountType)
	filter.AccountStatus = strings.TrimSpace(filter.AccountStatus)
	filter.Search = strings.TrimSpace(filter.Search)
	if len(filter.Search) > 100 {
		filter.Search = filter.Search[:100]
	}
	switch strings.TrimSpace(filter.BalanceStatus) {
	case "", "all":
		filter.BalanceStatus = ""
	case UpstreamBalanceStatusOK, UpstreamBalanceStatusPending, UpstreamBalanceStatusStale, UpstreamBalanceStatusFailed, UpstreamBalanceStatusUnsupported, UpstreamBalanceStatusUnknown:
		filter.BalanceStatus = strings.TrimSpace(filter.BalanceStatus)
	default:
		filter.BalanceStatus = ""
	}
	switch strings.TrimSpace(filter.Sort) {
	case "balance_asc", "balance_desc", "name":
		filter.Sort = strings.TrimSpace(filter.Sort)
	default:
		filter.Sort = "name"
	}
	if filter.AccountID < 0 {
		filter.AccountID = 0
	}
	if filter.Page < 1 || filter.AccountID > 0 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > upstreamMonitorMaxPageSize {
		filter.PageSize = upstreamMonitorMaxPageSize
	}
	return filter
}

// finalize converts the stored "ok" into "stale" once its freshness window has
// elapsed, so the page shows the same status the account list shows.
func (a *UpstreamMonitorAccount) finalize(now time.Time) {
	if a.BalanceStatus == "" {
		a.BalanceStatus = UpstreamBalanceStatusUnknown
	}
	if a.BalanceStatus == UpstreamBalanceStatusOK && a.BalanceFreshTo != nil && now.After(*a.BalanceFreshTo) {
		a.BalanceStatus = UpstreamBalanceStatusStale
	}
}

// NormalizeUpstreamUnit canonicalizes currency units across probes, samples,
// daily rollups and overview aggregation.
func NormalizeUpstreamUnit(raw string) string {
	unit := strings.ToUpper(strings.TrimSpace(raw))
	switch unit {
	case "":
		return "USD"
	case "RMB":
		return "CNY"
	default:
		return unit
	}
}

func splitUpstreamMonitorStateUnit(stateUnit string) (unit, scope string) {
	trimmed := strings.TrimSpace(stateUnit)
	if strings.HasSuffix(trimmed, "|w") {
		return NormalizeUpstreamUnit(strings.TrimSuffix(trimmed, "|w")), "wallet"
	}
	return NormalizeUpstreamUnit(trimmed), ""
}

func isUpstreamSpendAnomaly(prev, curr float64) bool {
	if prev < upstreamSpendAnomalyMinPrevBalance {
		return false
	}
	return (prev-curr)/prev > upstreamSpendAnomalyDropRatio
}

func upstreamSnapshotWalletSpendKey(snapshot UpstreamProbeSnapshot) string {
	if snapshot.BalanceScope != "wallet" {
		return ""
	}
	if snapshot.WalletUserID > 0 && strings.TrimSpace(snapshot.UpstreamSite) != "" {
		return "site:" + strings.TrimSpace(snapshot.UpstreamSite) + "|uid:" + strconv.FormatInt(snapshot.WalletUserID, 10)
	}
	// Only deduplicate proven user-scoped wallet groups ("u1:") or exact same
	// authenticated key proofs. Route-only "r1:" keys are diagnostic hints and
	// must never merge two different users sharing one relay/proxy.
	if groupKey := strings.TrimSpace(snapshot.WalletGroupKey); strings.HasPrefix(groupKey, "u1:") {
		return "wgrp:" + groupKey
	}
	if proof := strings.TrimSpace(snapshot.WalletRouteIdentity); proof != "" {
		return "proof:" + proof
	}
	return ""
}

// buildUpstreamSampleWrites is pure so the change detection can be unit tested
// without a database. A sample is written when the balance changed, when the
// currency changed, or when the previous sample is older than the refresh
// window; a rate row is written only for a real value change.
func buildUpstreamSampleWrites(snapshots []UpstreamProbeSnapshot, states map[int64]UpstreamMonitorState, now time.Time) []UpstreamSampleWrite {
	writes := make([]UpstreamSampleWrite, 0, len(snapshots))
	seenWalletSpend := make(map[string]bool)
	for _, snapshot := range snapshots {
		balance, balanceOK := ParseUpstreamMonitorNumber(snapshot.BalanceText)
		if snapshot.BalanceStatus == UpstreamBalanceStatusFailed ||
			snapshot.BalanceStatus == UpstreamBalanceStatusUnsupported ||
			snapshot.BalanceStatus == UpstreamBalanceStatusPending {
			balanceOK = false
		}
		if balance < 0 {
			balanceOK = false
		}
		if snapshot.Unlimited && (snapshot.BalanceScope != "wallet" || snapshot.WalletStatus == "unlimited") {
			balanceOK = false
		}
		rate, rateOK := ParseUpstreamMonitorNumber(snapshot.RateText)
		if !balanceOK && !rateOK {
			continue
		}
		state, hasState := states[snapshot.AccountID]
		unit := NormalizeUpstreamUnit(snapshot.Unit)
		write := UpstreamSampleWrite{AccountID: snapshot.AccountID}

		if balanceOK {
			stateUnit := upstreamMonitorStateUnit(unit, snapshot.BalanceScope)
			prevUnit, prevScope := splitUpstreamMonitorStateUnit(state.LastUnit)
			write.HasBalance = true
			write.Balance = balance
			write.Unit = unit
			write.BalanceStateUnit = stateUnit
			needsSample := !hasState ||
				state.LastBalance == nil ||
				upstreamMonitorStateUnit(prevUnit, prevScope) != stateUnit ||
				!upstreamMonitorSameNumber(*state.LastBalance, balance) ||
				state.LastSampleAt == nil ||
				now.Sub(*state.LastSampleAt) >= upstreamMonitorSampleMaxAge
			if needsSample {
				sampledAt := now
				write.SampledAt = &sampledAt
				if hasState && state.LastBalance != nil && *state.LastBalance >= 0 &&
					prevUnit == unit && prevScope == snapshot.BalanceScope && *state.LastBalance > balance {
					if isUpstreamSpendAnomaly(*state.LastBalance, balance) {
						slog.Warn("upstream_monitor_spend_anomaly_skipped",
							"account_id", snapshot.AccountID,
							"unit", unit,
							"prev_balance", *state.LastBalance,
							"curr_balance", balance,
						)
					} else if walletKey := upstreamSnapshotWalletSpendKey(snapshot); walletKey != "" {
						spendKey := unit + "|" + walletKey
						if !seenWalletSpend[spendKey] {
							write.Spend = *state.LastBalance - balance
							seenWalletSpend[spendKey] = true
						}
					} else {
						write.Spend = *state.LastBalance - balance
					}
				}
			}
		}

		if rateOK {
			write.HasRate = true
			write.Rate = rate
			if hasState && state.LastRate != nil && !upstreamMonitorSameNumber(*state.LastRate, rate) {
				previous := *state.LastRate
				write.PreviousRate = &previous
				write.RateChanged = true
			}
		}

		if write.SampledAt != nil || write.RateChanged || (write.HasRate && !hasState) {
			writes = append(writes, write)
		}
	}
	return writes
}

func upstreamMonitorStateUnit(unit, scope string) string {
	if strings.TrimSpace(scope) != "wallet" {
		return unit
	}
	const suffix = "|w"
	if len(unit) > 16-len(suffix) {
		unit = unit[:16-len(suffix)]
	}
	return unit + suffix
}

func ParseUpstreamMonitorNumber(raw string) (float64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

func upstreamMonitorSameNumber(a, b float64) bool {
	return math.Abs(a-b) < 0.0000005
}

func ParseUpstreamSnapshotTime(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		value := parsed.UTC()
		return &value
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		value := parsed.UTC()
		return &value
	}
	return nil
}

func downsampleUpstreamPoints(points []UpstreamMonitorPoint, limit int) []UpstreamMonitorPoint {
	if limit <= 2 || len(points) <= limit {
		return points
	}
	out := make([]UpstreamMonitorPoint, 0, limit)
	step := float64(len(points)) / float64(limit)
	for i := 0; i < limit; i++ {
		index := int(float64(i) * step)
		if index >= len(points) {
			index = len(points) - 1
		}
		out = append(out, points[index])
	}
	last := points[len(points)-1]
	if out[len(out)-1].SampledAt != last.SampledAt {
		out = append(out, last)
	}
	return out
}

func normalizeUpstreamAlertFilter(filter UpstreamAlertFilter) UpstreamAlertFilter {
	switch strings.TrimSpace(filter.Acked) {
	case "open", "acked":
		filter.Acked = strings.TrimSpace(filter.Acked)
	default:
		filter.Acked = ""
	}
	kind := strings.TrimSpace(filter.Kind)
	if isValidUpstreamAlertKind(kind) {
		filter.Kind = kind
	} else {
		filter.Kind = ""
	}
	now := time.Now().UTC()
	if filter.From.IsZero() || filter.From.Before(now.Add(-upstreamMonitorAlertRetention)) {
		if filter.Acked == "open" {
			filter.From = now.Add(-upstreamMonitorAlertRetention)
		} else {
			filter.From = now.Add(-7 * 24 * time.Hour)
		}
	}
	if filter.AccountID < 0 {
		filter.AccountID = 0
	}
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > upstreamMonitorMaxPageSize {
		filter.PageSize = upstreamMonitorMaxPageSize
	}
	return filter
}

// buildUpstreamAlerts is pure so the low-balance and rate-jump rules can be
// unit tested without a database. Cooldown and de-duplication live in the
// repository, which keeps one alert per account and kind per cooling window.
func buildUpstreamAlerts(writes []UpstreamSampleWrite, rules map[int64]UpstreamAlertRule) []UpstreamAlert {
	alerts := make([]UpstreamAlert, 0, 4)
	now := time.Now().UTC()
	for _, write := range writes {
		rule, hasRule := rules[write.AccountID]
		if write.SampledAt != nil && write.HasBalance && hasRule && rule.Enabled {
			writeUnit := NormalizeUpstreamUnit(write.Unit)
			ruleUnit := ""
			if strings.TrimSpace(rule.Unit) != "" {
				ruleUnit = NormalizeUpstreamUnit(rule.Unit)
			}
			if ruleUnit == "" || ruleUnit == writeUnit {
				balance := write.Balance
				threshold := rule.Threshold
				switch {
				case balance <= 0:
					alerts = append(alerts, UpstreamAlert{
						AccountID: write.AccountID,
						Kind:      "balance_depleted",
						Level:     "critical",
						Balance:   &balance,
						Threshold: &threshold,
						Unit:      writeUnit,
						Message:   fmt.Sprintf("余额已归零（%s）", formatUpstreamAlertMoney(balance, writeUnit)),
						CreatedAt: now,
					})
				case balance < threshold:
					alerts = append(alerts, UpstreamAlert{
						AccountID: write.AccountID,
						Kind:      "balance_low",
						Level:     "warning",
						Balance:   &balance,
						Threshold: &threshold,
						Unit:      writeUnit,
						Message: fmt.Sprintf("余额 %s 低于阈值 %s",
							formatUpstreamAlertMoney(balance, writeUnit),
							formatUpstreamAlertMoney(threshold, ruleUnit)),
						CreatedAt: now,
					})
				}
			}
		}
		if write.RateChanged && write.PreviousRate != nil && *write.PreviousRate > 0 {
			minPct := upstreamMonitorRateAlertMinPct
			if hasRule && rule.RateMinPct > 0 {
				minPct = rule.RateMinPct
			}
			pct := UpstreamRateChangePct(*write.PreviousRate, write.Rate)
			if math.Abs(pct) >= minPct {
				oldRate := *write.PreviousRate
				newRate := write.Rate
				alerts = append(alerts, UpstreamAlert{
					AccountID: write.AccountID,
					Kind:      "rate_jump",
					Level:     "warning",
					OldRate:   &oldRate,
					NewRate:   &newRate,
					Message: fmt.Sprintf("上游倍率 ×%s → ×%s（%+.1f%%）",
						strconv.FormatFloat(oldRate, 'f', 4, 64),
						strconv.FormatFloat(newRate, 'f', 4, 64),
						pct),
					CreatedAt: now,
				})
			}
		}
	}
	return alerts
}

func isUpstreamMonitorBalanceAlertKind(kind string) bool {
	return kind == UpstreamAlertKindBalanceLow || kind == UpstreamAlertKindBalanceDepleted
}

func upstreamPendingAlertKey(alert UpstreamAlert) string {
	if isUpstreamMonitorBalanceAlertKind(alert.Kind) && alert.UpstreamDedupKey != "" {
		return "up:" + alert.UpstreamDedupKey + ":" + alert.Kind
	}
	return fmt.Sprintf("%d:%s", alert.AccountID, alert.Kind)
}

// deduplicateUpstreamMonitorBalanceAlerts collapses multiple low-balance or
// depleted-balance alerts belonging to the same upstream wallet/site into one
// representative alert per sampling pass (#1365). Non-balance alerts (rate jump,
// quota, expiry) and accounts without an upstream identity are preserved as-is.
func deduplicateUpstreamMonitorBalanceAlerts(alerts []UpstreamAlert, snapshots []UpstreamProbeSnapshot) []UpstreamAlert {
	if len(alerts) == 0 {
		return alerts
	}
	snapByAccount := make(map[int64]UpstreamProbeSnapshot, len(snapshots))
	for _, snap := range snapshots {
		snapByAccount[snap.AccountID] = snap
	}
	type groupedAlert struct {
		rep      UpstreamAlert
		identity upstreamAlertIdentity
		count    int
		orderIdx int
	}
	groups := make(map[string]*groupedAlert)
	out := make([]UpstreamAlert, 0, len(alerts))
	type emittedSlot struct {
		groupKey string
		alert    UpstreamAlert
	}
	slots := make([]emittedSlot, 0, len(alerts))

	for idx, alert := range alerts {
		if !isUpstreamMonitorBalanceAlertKind(alert.Kind) {
			slots = append(slots, emittedSlot{alert: alert})
			continue
		}
		snap, hasSnap := snapByAccount[alert.AccountID]
		if !hasSnap {
			slots = append(slots, emittedSlot{alert: alert})
			continue
		}
		identity := resolveUpstreamAlertIdentityFromSnapshot(snap)
		if identity.Key == "" {
			slots = append(slots, emittedSlot{alert: alert})
			continue
		}
		alert.UpstreamDedupKey = identity.Key
		alert.UpstreamHost = identity.DisplayHost
		existing, ok := groups[identity.Key]
		if !ok {
			groups[identity.Key] = &groupedAlert{
				rep:      alert,
				identity: identity,
				count:    1,
				orderIdx: idx,
			}
			slots = append(slots, emittedSlot{groupKey: identity.Key})
			continue
		}
		existing.count++
		// Prefer critical balance_depleted over warning balance_low, then lower account_id.
		if (alert.Kind == UpstreamAlertKindBalanceDepleted && existing.rep.Kind != UpstreamAlertKindBalanceDepleted) ||
			(alert.Kind == existing.rep.Kind && alert.AccountID < existing.rep.AccountID) {
			existing.rep = alert
		}
	}

	for _, slot := range slots {
		if slot.groupKey == "" {
			out = append(out, slot.alert)
			continue
		}
		g := groups[slot.groupKey]
		if g == nil {
			continue
		}
		rep := g.rep
		if g.count > 1 {
			if g.identity.DisplayHost != "" {
				rep.Message = fmt.Sprintf("%s（上游 %s 共 %d 个账号受影响）", rep.Message, g.identity.DisplayHost, g.count)
			} else {
				rep.Message = fmt.Sprintf("%s（同上游共 %d 个账号受影响）", rep.Message, g.count)
			}
		}
		out = append(out, rep)
	}
	return out
}

func (s *UpstreamMonitorService) filterUpstreamMonitorBalanceCooldown(alerts []UpstreamAlert, now time.Time) []UpstreamAlert {
	if s == nil || len(alerts) == 0 || len(s.lastUpstreamBalanceAlert) == 0 {
		return alerts
	}
	cutoff := now.Add(-upstreamMonitorAlertCooldown)
	for key, ts := range s.lastUpstreamBalanceAlert {
		if !ts.After(cutoff) {
			delete(s.lastUpstreamBalanceAlert, key)
		}
	}
	filtered := make([]UpstreamAlert, 0, len(alerts))
	for _, alert := range alerts {
		if isUpstreamMonitorBalanceAlertKind(alert.Kind) && alert.UpstreamDedupKey != "" {
			cdKey := alert.UpstreamDedupKey + "|" + alert.Kind
			if last, ok := s.lastUpstreamBalanceAlert[cdKey]; ok && last.After(cutoff) {
				continue
			}
		}
		filtered = append(filtered, alert)
	}
	return filtered
}

func (s *UpstreamMonitorService) recordUpstreamMonitorBalanceCooldown(alerts []UpstreamAlert, now time.Time) {
	if s == nil || len(alerts) == 0 {
		return
	}
	if s.lastUpstreamBalanceAlert == nil {
		s.lastUpstreamBalanceAlert = make(map[string]time.Time)
	}
	cutoff := now.Add(-upstreamMonitorAlertCooldown)
	for key, ts := range s.lastUpstreamBalanceAlert {
		if !ts.After(cutoff) {
			delete(s.lastUpstreamBalanceAlert, key)
		}
	}
	for _, alert := range alerts {
		if isUpstreamMonitorBalanceAlertKind(alert.Kind) && alert.UpstreamDedupKey != "" {
			if len(s.lastUpstreamBalanceAlert) >= defaultUpstreamBalanceSharedCacheMaxEntries {
				// Bounded guard against unbounded heap growth.
				for k := range s.lastUpstreamBalanceAlert {
					delete(s.lastUpstreamBalanceAlert, k)
					break
				}
			}
			s.lastUpstreamBalanceAlert[alert.UpstreamDedupKey+"|"+alert.Kind] = now
		}
	}
}

// ParseUpstreamUsageSummary reshapes the stored balance snapshot into the
// plan and quota view the operations center renders. It returns nil when the
// upstream reported neither a plan, a quota window nor an expiry, so plain
// wallet accounts keep an empty usage section instead of a row of dashes.
func ParseUpstreamUsageSummary(raw string) *UpstreamUsageSummary {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var stored struct {
		Status     string `json:"status"`
		ReceivedAt string `json:"received_at"`
		Data       struct {
			Mode       string   `json:"mode"`
			KeyStatus  string   `json:"key_status"`
			PlanName   string   `json:"plan_name"`
			Unit       string   `json:"unit"`
			Unlimited  bool     `json:"unlimited"`
			Remaining  *float64 `json:"remaining"`
			QuotaLimit *float64 `json:"quota_limit"`
			QuotaUsed  *float64 `json:"quota_used"`
			ExpiresAt  string   `json:"expires_at"`
			Windows    []struct {
				Window  string   `json:"window"`
				Limit   float64  `json:"limit"`
				Used    *float64 `json:"used"`
				ResetAt string   `json:"reset_at"`
			} `json:"windows"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil
	}
	if stored.Status != UpstreamBillingProbeStatusOK {
		// Preserve the previously observed plan_name across non-ok snapshots
		// (failed/pending/unsupported/stale) so the operations table keeps
		// showing the token/plan label without exposing stale quota windows.
		// buildUpstreamUsageAlerts only alerts on status == "ok".
		if planName := strings.TrimSpace(stored.Data.PlanName); planName != "" {
			return &UpstreamUsageSummary{
				PlanName:   planName,
				Unit:       strings.TrimSpace(stored.Data.Unit),
				Status:     stored.Status,
				ReceivedAt: ParseUpstreamSnapshotTime(stored.ReceivedAt),
			}
		}
		return nil
	}
	summary := &UpstreamUsageSummary{
		Mode:       strings.TrimSpace(stored.Data.Mode),
		KeyStatus:  strings.TrimSpace(stored.Data.KeyStatus),
		PlanName:   strings.TrimSpace(stored.Data.PlanName),
		Unit:       strings.TrimSpace(stored.Data.Unit),
		Unlimited:  stored.Data.Unlimited,
		Limit:      finiteUpstreamMonitorFloat(stored.Data.QuotaLimit),
		Used:       finiteUpstreamMonitorFloat(stored.Data.QuotaUsed),
		Remaining:  finiteUpstreamMonitorFloat(stored.Data.Remaining),
		ExpiresAt:  ParseUpstreamSnapshotTime(stored.Data.ExpiresAt),
		Status:     stored.Status,
		ReceivedAt: ParseUpstreamSnapshotTime(stored.ReceivedAt),
	}
	if len(stored.Data.Windows) > 0 {
		summary.Windows = make([]UpstreamUsageWindow, 0, len(stored.Data.Windows))
	}
	for _, window := range stored.Data.Windows {
		name := strings.TrimSpace(window.Window)
		if name == "" || window.Limit <= 0 || math.IsNaN(window.Limit) || math.IsInf(window.Limit, 0) {
			continue
		}
		used := 0.0
		if window.Used != nil && !math.IsNaN(*window.Used) && !math.IsInf(*window.Used, 0) {
			used = *window.Used
		}
		remaining := window.Limit - used
		if remaining < 0 {
			remaining = 0
		}
		entry := UpstreamUsageWindow{
			Window:       name,
			Limit:        window.Limit,
			Used:         used,
			Remaining:    remaining,
			RemainingPct: remaining / window.Limit * 100,
		}
		if reset := ParseUpstreamSnapshotTime(window.ResetAt); reset != nil {
			entry.ResetAt = reset
		}
		summary.Windows = append(summary.Windows, entry)
		if summary.MinRemainingPct == nil || entry.RemainingPct < *summary.MinRemainingPct {
			value := entry.RemainingPct
			summary.MinRemainingPct = &value
		}
	}
	// Quota-limited keys report one window at the top level instead of a list.
	if summary.MinRemainingPct == nil && summary.Limit != nil && *summary.Limit > 0 {
		if summary.Used != nil {
			remaining := *summary.Limit - *summary.Used
			if remaining < 0 {
				remaining = 0
			}
			pct := remaining / *summary.Limit * 100
			summary.Remaining = &remaining
			summary.MinRemainingPct = &pct
		} else if summary.Remaining != nil {
			pct := *summary.Remaining / *summary.Limit * 100
			summary.MinRemainingPct = &pct
		}
	}
	if summary.Mode == "" && summary.PlanName == "" && len(summary.Windows) == 0 &&
		summary.ExpiresAt == nil && summary.Limit == nil {
		return nil
	}
	return summary
}

// TightestUpstreamUsageWindow returns the window with the least headroom, the
// one an operator has to act on first.
func TightestUpstreamUsageWindow(usage *UpstreamUsageSummary) *UpstreamUsageWindow {
	if usage == nil || len(usage.Windows) == 0 {
		return nil
	}
	tightest := &usage.Windows[0]
	for index := 1; index < len(usage.Windows); index++ {
		if usage.Windows[index].RemainingPct < tightest.RemainingPct {
			tightest = &usage.Windows[index]
		}
	}
	return tightest
}

func finiteUpstreamMonitorFloat(value *float64) *float64 {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) {
		return nil
	}
	copied := *value
	return &copied
}

// UpstreamUsageWindowLabel renders the upstream window token for operators.
func UpstreamUsageWindowLabel(window string) string {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "daily", "day", "1d":
		return "日额度"
	case "weekly", "week", "7d":
		return "周额度"
	case "monthly", "month", "30d":
		return "月额度"
	case "5h":
		return "5 小时额度"
	case "":
		return "额度"
	default:
		return window + " 额度"
	}
}

// buildUpstreamUsageAlerts raises quota and expiry alerts from the snapshots
// the probe already stored. Nothing here calls an upstream: a snapshot older
// than a day is ignored so a paused probe cannot keep paging.
func buildUpstreamUsageAlerts(snapshots []UpstreamProbeSnapshot, rules map[int64]UpstreamAlertRule, now time.Time) []UpstreamAlert {
	alerts := make([]UpstreamAlert, 0, 4)
	for _, snapshot := range snapshots {
		usage := snapshot.Usage
		if usage == nil || usage.Status != UpstreamBillingProbeStatusOK {
			continue
		}
		if usage.ReceivedAt == nil || now.Sub(*usage.ReceivedAt) > upstreamMonitorUsageAlertMaxAge {
			continue
		}
		rule, hasRule := rules[snapshot.AccountID]
		if !hasRule || !rule.Enabled {
			continue
		}
		minPct := upstreamMonitorUsageAlertMinPct
		if rule.UsageMinPct > 0 {
			minPct = rule.UsageMinPct
		}
		if window := TightestUpstreamUsageWindow(usage); window != nil && window.RemainingPct < minPct {
			level := "warning"
			if window.RemainingPct <= 5 {
				level = "critical"
			}
			alerts = append(alerts, UpstreamAlert{
				AccountID: snapshot.AccountID,
				Kind:      UpstreamAlertKindQuotaLow,
				Level:     level,
				Unit:      usage.Unit,
				Message: fmt.Sprintf("%s剩余 %.1f%%（%s / %s）",
					UpstreamUsageWindowLabel(window.Window),
					window.RemainingPct,
					formatUpstreamAlertMoney(window.Remaining, usage.Unit),
					formatUpstreamAlertMoney(window.Limit, usage.Unit)),
				CreatedAt: now,
			})
		}
		if usage.ExpiresAt == nil {
			continue
		}
		expireDays := upstreamMonitorExpireAlertDays
		if rule.ExpireDays > 0 {
			expireDays = rule.ExpireDays
		}
		left := usage.ExpiresAt.Sub(now)
		if left > time.Duration(expireDays)*24*time.Hour {
			continue
		}
		expiresAt := usage.ExpiresAt.In(UpstreamMonitorBeijingZone).Format("2006-01-02 15:04")
		message := fmt.Sprintf("订阅或密钥将于 %s 到期（还剩 %d 天）", expiresAt, int(math.Ceil(left.Hours()/24)))
		level := "warning"
		switch {
		case left <= 0:
			level = "critical"
			message = fmt.Sprintf("订阅或密钥已到期（%s）", expiresAt)
		case left <= 48*time.Hour:
			level = "critical"
		}
		alerts = append(alerts, UpstreamAlert{
			AccountID: snapshot.AccountID,
			Kind:      UpstreamAlertKindExpiring,
			Level:     level,
			Unit:      usage.Unit,
			Message:   message,
			CreatedAt: now,
		})
	}
	return alerts
}

// UpstreamRateChangePct reports the relative move between two rates.
func UpstreamRateChangePct(oldRate, newRate float64) float64 {
	if oldRate == 0 {
		return 0
	}
	return (newRate - oldRate) / oldRate * 100
}

func formatUpstreamAlertMoney(value float64, unit string) string {
	text := strconv.FormatFloat(math.Round(value*10000)/10000, 'f', -1, 64)
	if unit == "" {
		return text
	}
	return text + " " + unit
}

// beginOfUpstreamBeijingDay returns local midnight in the fixed +08:00 zone.
func beginOfUpstreamBeijingDay(t time.Time) time.Time {
	local := t.In(UpstreamMonitorBeijingZone)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, UpstreamMonitorBeijingZone)
}

// UpstreamBeijingDay formats a sample time as the rollup day key.
func UpstreamBeijingDay(t time.Time) string {
	return t.In(UpstreamMonitorBeijingZone).Format("2006-01-02")
}
