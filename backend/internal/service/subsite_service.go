package service

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	gocache "github.com/patrickmn/go-cache"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/singleflight"
)

const (
	subsiteTenantCachePositiveTTL = 60 * time.Second
	subsiteTenantCacheNegativeTTL = 15 * time.Second
	subsiteCacheCleanupInterval   = 2 * time.Minute
	subsiteDefaultRatePerDay      = 5
	subsiteDefaultGlobalPerMin    = 10

	// SubsiteMaxModelPlazaDescriptionRunes bounds per-subsite Model Plaza Markdown notes
	// (matching subsite announcement content limit).
	SubsiteMaxModelPlazaDescriptionRunes = 10000

	// SubsiteMaxDisabledModels bounds the number of disabled model IDs per subsite group.
	SubsiteMaxDisabledModels = 500
	// SubsiteMaxDisabledModelRunes bounds the rune length of each disabled model ID.
	SubsiteMaxDisabledModelRunes = 200
)

// --- Domain Models (M1–M4) ---

type Subsite struct {
	ID                         int64                    `json:"id"`
	OwnerUserID                int64                    `json:"owner_user_id"`
	OwnerEmail                 string                   `json:"owner_email,omitempty"`
	OwnerUsername              string                   `json:"owner_username,omitempty"`
	Status                     string                   `json:"status"`
	SiteName                   string                   `json:"site_name"`
	SiteSubtitle               string                   `json:"site_subtitle"`
	LogoURL                    string                   `json:"logo_url"`
	ContactURL                 string                   `json:"contact_url"`
	FooterText                 string                   `json:"footer_text"`
	ModelPlazaDescription      string                   `json:"model_plaza_description"`
	ShowMainAnnouncements      bool                     `json:"show_main_announcements"`
	ShowSelfOperatedMonitor    bool                     `json:"show_self_operated_monitor"`
	ShowRateChangeHints        *bool                    `json:"show_rate_change_hints,omitempty"`
	UsageRankingPublicEnabled  bool                     `json:"usage_ranking_public_enabled"`
	APIKeyPlatformOrder        []string                 `json:"api_key_platform_order,omitempty"`
	ChannelStatusGroupOrder    []int64                  `json:"channel_status_group_order,omitempty"`
	DefaultSmartRoutingEnabled bool                     `json:"default_smart_routing_enabled"`
	AutoApproveDomains         bool                     `json:"auto_approve_domains"`
	AllowOnlineBalanceClawback bool                     `json:"allow_online_balance_clawback"`
	RebateMode                 string                   `json:"rebate_mode"`
	MainSiteAffPolicy          string                   `json:"main_site_aff_policy"`
	InviteRebateEnabled        *bool                    `json:"invite_rebate_enabled,omitempty"`
	InviteRebateRatePercent    *float64                 `json:"invite_rebate_rate_percent,omitempty"`
	MaxMarkupRatio             float64                  `json:"max_markup_ratio"`
	CommissionFreezeDays       int                      `json:"commission_freeze_days"`
	DailyTransferLimit         float64                  `json:"daily_transfer_limit"`
	GroupAutoSyncRule          SubsiteGroupAutoSyncRule `json:"group_auto_sync_rule"`
	AdminNote                  string                   `json:"admin_note"`
	ApprovedAt                 *time.Time               `json:"approved_at,omitempty"`
	ApprovedBy                 *int64                   `json:"approved_by,omitempty"`
	SuspendedAt                *time.Time               `json:"suspended_at,omitempty"`
	ClosedAt                   *time.Time               `json:"closed_at,omitempty"`
	CreatedAt                  time.Time                `json:"created_at"`
	UpdatedAt                  time.Time                `json:"updated_at"`
}

// ShouldShowRateChangeHints reports whether the subsite displays recent 48h
// group rate-change badges (↑/↓ delta) on end-user views (defaults to true when unset).
func (s *Subsite) ShouldShowRateChangeHints() bool {
	if s == nil || s.ShowRateChangeHints == nil {
		return true
	}
	return *s.ShowRateChangeHints
}

func (s *Subsite) ToTenant(domain, domainStatus string) *SubsiteTenant {
	if s == nil {
		return nil
	}
	showMain := s.ShowMainAnnouncements
	showSelfOpMonitor := s.ShowSelfOperatedMonitor
	showRateChangeHints := s.ShouldShowRateChangeHints()
	usageRankingPublic := s.UsageRankingPublicEnabled
	return &SubsiteTenant{
		ID:                         s.ID,
		OwnerUserID:                s.OwnerUserID,
		Status:                     s.Status,
		Domain:                     domain,
		DomainStatus:               domainStatus,
		SiteName:                   s.SiteName,
		SiteSubtitle:               s.SiteSubtitle,
		LogoURL:                    s.LogoURL,
		ContactURL:                 s.ContactURL,
		FooterText:                 s.FooterText,
		ModelPlazaDescription:      s.ModelPlazaDescription,
		ShowMainAnnouncements:      &showMain,
		ShowSelfOperatedMonitor:    &showSelfOpMonitor,
		ShowRateChangeHints:        &showRateChangeHints,
		UsageRankingPublicEnabled:  &usageRankingPublic,
		APIKeyPlatformOrder:        NormalizeSubsiteAPIKeyPlatformOrderForRead(s.APIKeyPlatformOrder),
		ChannelStatusGroupOrder:    NormalizeSubsiteChannelStatusGroupOrderForRead(s.ChannelStatusGroupOrder),
		DefaultSmartRoutingEnabled: s.DefaultSmartRoutingEnabled,
		RebateMode:                 s.RebateMode,
		InviteRebateEnabled:        s.IsInviteRebateEnabled(),
		InviteRebateRatePercent:    s.InviteRebateRatePercent,
		MaxMarkupRatio:             s.MaxMarkupRatio,
		CommissionFreezeDays:       s.CommissionFreezeDays,
		DailyTransferLimit:         s.DailyTransferLimit,
	}
}

type SubsiteDomain struct {
	ID                 int64      `json:"id"`
	SubsiteID          int64      `json:"subsite_id"`
	Domain             string     `json:"domain"`
	DomainType         string     `json:"domain_type"`
	WildcardBaseDomain string     `json:"wildcard_base_domain,omitempty"`
	WildcardPrefix     string     `json:"wildcard_prefix,omitempty"`
	VerifyToken        string     `json:"verify_token"`
	DNSVerifiedAt      *time.Time `json:"dns_verified_at,omitempty"`
	CertStatus         string     `json:"cert_status"`
	CertLastError      string     `json:"cert_last_error,omitempty"`
	CertCheckedAt      *time.Time `json:"cert_checked_at,omitempty"`
	IsPrimary          bool       `json:"is_primary"`
	Status             string     `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type SubsiteGroupConfig struct {
	ID                      int64     `json:"id"`
	SubsiteID               int64     `json:"subsite_id"`
	GroupID                 int64     `json:"group_id"`
	Enabled                 bool      `json:"enabled"`
	DisplayName             string    `json:"display_name"`
	Description             string    `json:"description"`
	HideDescription         bool      `json:"hide_description"`
	RateMultiplier          float64   `json:"rate_multiplier"`
	AllowImageGeneration    *bool     `json:"allow_image_generation,omitempty"`
	ImageRateMultiplier     *float64  `json:"image_rate_multiplier,omitempty"`
	DisabledModels          []string  `json:"disabled_models,omitempty"`
	CCSPreferredModel       string    `json:"ccs_preferred_model,omitempty"`
	AllowImageGenerationSet bool      `json:"-"`
	ImageRateMultiplierSet  bool      `json:"-"`
	DisabledModelsSet       bool      `json:"-"`
	CCSPreferredModelSet    bool      `json:"-"`
	SortOrder               int       `json:"sort_order"`
	CreatedAt               time.Time `json:"created_at"`
	UpdatedAt               time.Time `json:"updated_at"`
}

const SubsiteMaxCCSPreferredModelRunes = 128

// NormalizeCCSPreferredModel validates and normalizes an optional preset model ID
// for "Import to CCS": trims outer ASCII spaces, rejects control characters (including
// newlines/tabs) and oversized values (>128 runes), and allows empty string to clear.
func NormalizeCCSPreferredModel(raw string) (string, error) {
	trimmed := strings.Trim(raw, " ")
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", infraerrors.BadRequest(
				"INVALID_CCS_PREFERRED_MODEL",
				"ccs_preferred_model must not contain control characters",
			)
		}
	}
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > SubsiteMaxCCSPreferredModelRunes {
		return "", infraerrors.BadRequest(
			"INVALID_CCS_PREFERRED_MODEL",
			fmt.Sprintf("ccs_preferred_model exceeds maximum %d characters", SubsiteMaxCCSPreferredModelRunes),
		)
	}
	return trimmed, nil
}

// NormalizeSubsiteDisabledModels validates and normalizes a subsite group's
// model blacklist: trims surrounding ASCII spaces, rejects control characters
// and oversized payloads/entries, strips blanks, and deduplicates case-insensitively
// while preserving first-seen casing and order.
func NormalizeSubsiteDisabledModels(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > SubsiteMaxDisabledModels {
		return nil, infraerrors.BadRequest(
			"INVALID_DISABLED_MODELS",
			fmt.Sprintf("disabled_models exceeds maximum %d entries", SubsiteMaxDisabledModels),
		)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.Trim(item, " ")
		for _, r := range trimmed {
			if unicode.IsControl(r) {
				return nil, infraerrors.BadRequest(
					"INVALID_DISABLED_MODELS",
					"disabled_models entries must not contain control characters",
				)
			}
		}
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == "" {
			continue
		}
		if utf8.RuneCountInString(trimmed) > SubsiteMaxDisabledModelRunes {
			return nil, infraerrors.BadRequest(
				"INVALID_DISABLED_MODELS",
				fmt.Sprintf("disabled_models entry exceeds maximum %d characters", SubsiteMaxDisabledModelRunes),
			)
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// SubsiteGroupDisplayPatch selectively updates display metadata on a
// subsite_group_configs row without touching unspecified columns.
type SubsiteGroupDisplayPatch struct {
	DisplayName       *string
	Description       *string
	HideDescription   *bool
	CCSPreferredModel *string
}

// SubsiteGroupDisplayRepository is an optional SubsiteRepository extension
// providing atomic partial display-metadata upserts on subsite_group_configs.
type SubsiteGroupDisplayRepository interface {
	UpsertGroupDisplay(ctx context.Context, subsiteID, groupID int64, patch SubsiteGroupDisplayPatch, defaultRateMultiplier float64) (*SubsiteGroupConfig, error)
}

// SubsiteTimezoneOverviewRepository is an optional SubsiteRepository extension
// providing timezone-aware dashboard summary and 30-day trend queries backed by
// pre-aggregated subsite_usage_hourly (+ pre-hourly subsite_usage_daily fallback)
// without scanning usage_logs.
type SubsiteTimezoneOverviewRepository interface {
	GetDashboardSummaryByTimezone(ctx context.Context, subsiteID int64, now time.Time, tzName string, loc *time.Location) (*SubsiteDashboardSummary, error)
	QueryUsageDailyByTimezone(ctx context.Context, subsiteID int64, startLocalDay, endLocalDay time.Time, tzName string, loc *time.Location) ([]SubsiteUsageDaily, error)
}

type SubsiteUserGroupRate struct {
	ID             int64     `json:"id"`
	SubsiteID      int64     `json:"subsite_id"`
	UserID         int64     `json:"user_id"`
	GroupID        int64     `json:"group_id"`
	RateMultiplier float64   `json:"rate_multiplier"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type SubsiteWallet struct {
	SubsiteID           int64     `json:"subsite_id"`
	FrozenCommission    float64   `json:"frozen_commission"`
	AvailableCommission float64   `json:"available_commission"`
	PendingWithdrawal   float64   `json:"pending_withdrawal"`
	TotalEarned         float64   `json:"total_earned"`
	TotalWithdrawn      float64   `json:"total_withdrawn"`
	PaidWithdrawn       float64   `json:"paid_withdrawn"`
	ClawbackDeducted    float64   `json:"clawback_deducted"`
	DebtBalance         float64   `json:"debt_balance"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type SubsiteCommissionLedgerEntry struct {
	ID             int64      `json:"id"`
	SubsiteID      int64      `json:"subsite_id"`
	SubsiteName    string     `json:"subsite_name,omitempty"`
	SourceType     string     `json:"source_type"`
	SourceRefID    string     `json:"source_ref_id"`
	UserID         *int64     `json:"user_id,omitempty"`
	UserEmail      string     `json:"user_email,omitempty"`
	GroupID        *int64     `json:"group_id,omitempty"`
	GroupName      string     `json:"group_name,omitempty"`
	OrderID        *int64     `json:"order_id,omitempty"`
	BilledAmount   float64    `json:"billed_amount"`
	PlatformCost   float64    `json:"platform_cost"`
	SpreadAmount   float64    `json:"spread_amount"`
	Status         string     `json:"status"`
	ThawAt         *time.Time `json:"thaw_at,omitempty"`
	ThawedAt       *time.Time `json:"thawed_at,omitempty"`
	ReversedAmount float64    `json:"reversed_amount"`
	Note           string     `json:"note,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type SubsiteUsageHourly struct {
	SubsiteID      int64     `json:"subsite_id"`
	BucketTime     time.Time `json:"bucket_time"`
	Requests       int64     `json:"requests"`
	Tokens         int64     `json:"tokens"`
	BilledAmount   float64   `json:"billed_amount"`
	PlatformCost   float64   `json:"platform_cost"`
	SpreadAmount   float64   `json:"spread_amount"`
	RechargeAmount float64   `json:"recharge_amount"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type SubsiteUsageDaily struct {
	SubsiteID                int64     `json:"subsite_id"`
	BucketDate               time.Time `json:"bucket_date"`
	Requests                 int64     `json:"requests"`
	Tokens                   int64     `json:"tokens"`
	BilledAmount             float64   `json:"billed_amount"`
	PlatformCost             float64   `json:"platform_cost"`
	SpreadAmount             float64   `json:"spread_amount"`
	SelfOperatedUpstreamCost float64   `json:"self_operated_upstream_cost"`
	EstimatedNetProfit       float64   `json:"estimated_net_profit"`
	RechargeAmount           float64   `json:"recharge_amount"`
	NewUsers                 int64     `json:"new_users"`
	UpdatedAt                time.Time `json:"updated_at"`
}

type SubsiteAuditLog struct {
	ID          int64          `json:"id"`
	SubsiteID   int64          `json:"subsite_id"`
	SubsiteName string         `json:"subsite_name,omitempty"`
	ActorUserID int64          `json:"actor_user_id"`
	ActorEmail  string         `json:"actor_email,omitempty"`
	Action      string         `json:"action"`
	TargetType  string         `json:"target_type"`
	TargetID    string         `json:"target_id"`
	DetailJSON  map[string]any `json:"detail_json"`
	IP          string         `json:"ip"`
	CreatedAt   time.Time      `json:"created_at"`
}

type SubsiteDashboardSummary struct {
	SubsiteID                          int64   `json:"subsite_id"`
	TotalUsers                         int64   `json:"total_users"`
	ActiveUsers                        int64   `json:"active_users"`
	TodayNewUsers                      int64   `json:"today_new_users"`
	TodayRequests                      int64   `json:"today_requests"`
	TodayTokens                        int64   `json:"today_tokens"`
	TodayBilled                        float64 `json:"today_billed"`
	TodaySpread                        float64 `json:"today_spread"`
	TodaySelfOperatedUpstreamCost      float64 `json:"today_self_operated_upstream_cost"`
	TodayEstimatedNetProfit            float64 `json:"today_estimated_net_profit"`
	TodayRecharge                      float64 `json:"today_recharge"`
	Last7DaysRequests                  int64   `json:"last_7d_requests"`
	Last7DaysBilled                    float64 `json:"last_7d_billed"`
	Last7DaysSpread                    float64 `json:"last_7d_spread"`
	Last7DaysSelfOperatedUpstreamCost  float64 `json:"last_7d_self_operated_upstream_cost"`
	Last7DaysEstimatedNetProfit        float64 `json:"last_7d_estimated_net_profit"`
	Last7DaysRecharge                  float64 `json:"last_7d_recharge"`
	Last30DaysRequests                 int64   `json:"last_30d_requests"`
	Last30DaysBilled                   float64 `json:"last_30d_billed"`
	Last30DaysSpread                   float64 `json:"last_30d_spread"`
	Last30DaysSelfOperatedUpstreamCost float64 `json:"last_30d_self_operated_upstream_cost"`
	Last30DaysEstimatedNetProfit       float64 `json:"last_30d_estimated_net_profit"`
	SelfOperatedUpstreamCostAvailable  bool    `json:"self_operated_upstream_cost_available"`
	Last30DaysRecharge                 float64 `json:"last_30d_recharge"`
	FrozenCommission                   float64 `json:"frozen_commission"`
	AvailableCommission                float64 `json:"available_commission"`
	PendingWithdrawal                  float64 `json:"pending_withdrawal"`
	TotalEarned                        float64 `json:"total_earned"`
	TotalWithdrawn                     float64 `json:"total_withdrawn"`
	PaidWithdrawn                      float64 `json:"paid_withdrawn"`
	ClawbackDeducted                   float64 `json:"clawback_deducted"`
	DebtBalance                        float64 `json:"debt_balance"`
}

// SubsiteUserFundingBreakdown splits a subsite downstream user's funding inflows,
// settled balance-order refunds, and owner-reclaimed clawbacks for display without
// altering users.total_recharged or total_spent ledger semantics:
//   - OwnerTransferIn: settled direct owner-to-sub-user balance transfers (subsite_commission_ledger source_type='sub_user_transfer').
//   - OwnerRedeemIn: used subsite-issued balance redeem codes (redeem_codes subsite_id=$1, type='balance', status='used').
//   - OwnerClawbackOut: owner-funded balance clawbacks returned to owner / owner debt (subsite_offline_clawbacks channel='balance', SUM(debt_offset + owner_refunded)).
//   - OwnerNetFunded: max(0, OwnerTransferIn + OwnerRedeemIn - OwnerClawbackOut), matching top-level OwnerNetFunded.
//   - RefundedAmount: settled cumulative balance payment-order refunds (omitted from JSON when zero).
//   - UserRecharged: max(0, max(0, GrossTotalRecharged - RefundedAmount) - OwnerRedeemCredited), net user self-recharge after settled refunds without double-counting owner balance redeem codes.
//   - TotalFunded: UserRecharged + OwnerTransferIn + OwnerRedeemIn (reconciled net funding received).
type SubsiteUserFundingBreakdown struct {
	OwnerTransferIn  float64 `json:"owner_transfer_in"`
	OwnerRedeemIn    float64 `json:"owner_redeem_in"`
	OwnerClawbackOut float64 `json:"owner_clawback_out"`
	OwnerNetFunded   float64 `json:"owner_net_funded"`
	UserRecharged    float64 `json:"user_recharged"`
	RefundedAmount   float64 `json:"refunded_amount,omitempty"`
	TotalFunded      float64 `json:"total_funded"`
}

type SubsiteUserSummary struct {
	ID                     int64                       `json:"id"`
	Email                  string                      `json:"email"`
	Username               string                      `json:"username"`
	Status                 string                      `json:"status"`
	BalanceDisabled        bool                        `json:"balance_disabled"`
	Balance                float64                     `json:"balance"`
	BonusBalance           float64                     `json:"bonus_balance"`
	OwnerNetFunded         float64                     `json:"owner_net_funded"`
	MaxRefundableClawback  float64                     `json:"max_refundable_clawback"`
	MaxBalanceClawback     float64                     `json:"max_balance_clawback"`
	TotalSpent             float64                     `json:"total_spent"`
	TotalRecharged         float64                     `json:"total_recharged"`
	RefundedAmount         float64                     `json:"refunded_amount,omitempty"`
	FundingBreakdown       SubsiteUserFundingBreakdown `json:"funding_breakdown"`
	TotalRequests          int64                       `json:"total_requests"`
	RestrictPublicGroups   bool                        `json:"restrict_public_groups"`
	AllowedGroups          []int64                     `json:"allowed_groups"`
	GroupRates             map[int64]float64           `json:"group_rates,omitempty"`
	APIKeysCount           int64                       `json:"api_keys_count"`
	Note                   string                      `json:"note"`
	SubsiteID              int64                       `json:"subsite_id"`
	LastLoginAt            *time.Time                  `json:"last_login_at,omitempty"`
	LastActiveAt           *time.Time                  `json:"last_active_at,omitempty"`
	CanSoftDelete          bool                        `json:"can_soft_delete"`
	SoftDeleteBlockReasons []string                    `json:"soft_delete_block_reasons,omitempty"`
	CreatedAt              time.Time                   `json:"created_at"`
}

type SubsiteDistributableGroup struct {
	ID                        int64    `json:"id"`
	Name                      string   `json:"name"`
	Description               string   `json:"description"`
	Platform                  string   `json:"platform"`
	Status                    string   `json:"status"`
	SubscriptionType          string   `json:"subscription_type,omitempty"`
	IsExclusive               bool     `json:"is_exclusive"`
	RateMultiplier            float64  `json:"rate_multiplier"`
	SubsiteDistributable      bool     `json:"subsite_distributable"`
	SubsiteMinRateMultiplier  *float64 `json:"subsite_min_rate_multiplier,omitempty"`
	FloorRateMultiplier       float64  `json:"floor_rate_multiplier"`
	AllowImageGeneration      bool     `json:"allow_image_generation"`
	AllowBatchImageGeneration bool     `json:"allow_batch_image_generation"`
	ImageRateIndependent      bool     `json:"image_rate_independent"`
	ImageRateMultiplier       float64  `json:"image_rate_multiplier"`
	ImagePrice1K              *float64 `json:"image_price_1k,omitempty"`
	ImagePrice2K              *float64 `json:"image_price_2k,omitempty"`
	ImagePrice4K              *float64 `json:"image_price_4k,omitempty"`
	ImageConfigKnown          bool     `json:"-"`
	ActiveSubsitesCount       int64    `json:"active_subsites_count"`
}

type SubsitePaymentOrderSummary struct {
	ID                        int64      `json:"id"`
	SubsiteID                 *int64     `json:"-"`
	UserID                    int64      `json:"user_id"`
	UserEmail                 string     `json:"user_email"`
	UserName                  string     `json:"user_name,omitempty"`
	OutTradeNo                string     `json:"out_trade_no"`
	OrderType                 string     `json:"order_type"`
	PaymentType               string     `json:"payment_type"`
	Currency                  string     `json:"currency"`
	Amount                    float64    `json:"amount"`
	PayAmount                 float64    `json:"pay_amount"`
	FeeRate                   float64    `json:"fee_rate"`
	Status                    string     `json:"status"`
	RefundAmount              float64    `json:"refund_amount"`
	SettledRefundAmount       float64    `json:"settled_refund_amount"`
	RefundDecision            string     `json:"refund_decision,omitempty"`
	RefundRejectedAt          *time.Time `json:"refund_rejected_at,omitempty"`
	RefundRejectReason        *string    `json:"refund_reject_reason,omitempty"`
	ActiveRequestAuditID      int64      `json:"active_refund_request_audit_id,omitempty"`
	RefundReason              *string    `json:"refund_reason,omitempty"`
	RefundAt                  *time.Time `json:"refund_at,omitempty"`
	ForceRefund               bool       `json:"force_refund,omitempty"`
	RefundRequestedAt         *time.Time `json:"refund_requested_at,omitempty"`
	RefundRequestReason       *string    `json:"refund_request_reason,omitempty"`
	RefundRequestedBy         *string    `json:"refund_requested_by,omitempty"`
	PlanID                    *int64     `json:"plan_id,omitempty"`
	SubscriptionGroupID       *int64     `json:"subscription_group_id,omitempty"`
	SubscriptionDays          *int       `json:"subscription_days,omitempty"`
	ExpiresAt                 time.Time  `json:"expires_at"`
	PaidAt                    *time.Time `json:"paid_at,omitempty"`
	CompletedAt               *time.Time `json:"completed_at,omitempty"`
	FailedAt                  *time.Time `json:"failed_at,omitempty"`
	FailedReason              *string    `json:"failed_reason,omitempty"`
	CreatedAt                 time.Time  `json:"created_at"`
	SubsiteCommissionReversed float64    `json:"subsite_commission_reversed"`
	// Populated only on single-order detail lookups (never leaked cross-tenant):
	UserBalance *float64 `json:"-"`
	UserRole    string   `json:"-"`
}

type SubsiteRedeemCodeSummary struct {
	ID             int64      `json:"id"`
	CodePrefix     string     `json:"code_prefix"`
	Type           string     `json:"type"`
	Value          float64    `json:"value"`
	Status         string     `json:"status"`
	UsedBy         *int64     `json:"used_by,omitempty"`
	UsedByUsername string     `json:"used_by_username,omitempty"`
	UsedByEmail    string     `json:"used_by_email,omitempty"`
	UsedAt         *time.Time `json:"used_at,omitempty"`
	Notes          string     `json:"notes"`
	SourceRef      string     `json:"-"`
	SubsiteID      int64      `json:"subsite_id"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
}

type SubsiteTicketMessageItem struct {
	ID          int64                     `json:"id"`
	SenderID    int64                     `json:"sender_id"`
	SenderRole  string                    `json:"sender_role"`
	SenderName  string                    `json:"sender_name,omitempty"`
	Content     string                    `json:"content"`
	ImageOnly   bool                      `json:"image_only,omitempty"`
	Attachments []ticket.TicketAttachment `json:"attachments,omitempty"`
	CreatedAt   time.Time                 `json:"created_at"`
}

type SubsiteTicketDetail struct {
	Ticket   ticket.Ticket              `json:"ticket"`
	Messages []SubsiteTicketMessageItem `json:"messages"`
}

type SubsiteListFilter struct {
	Status              string
	Search              string
	AwaitingDomainsOnly bool
	pagination.PaginationParams
}

type SubsiteUserFilter struct {
	Status             string
	ExcludeDisabled    bool
	ExcludeUnrecharged bool
	BalanceDisabled    *bool
	Search             string
	pagination.PaginationParams
}

type SubsiteLedgerFilter struct {
	SubsiteID  *int64
	SourceType string
	Status     string
	UserID     *int64
	Search     string
	StartAt    *time.Time
	EndAt      *time.Time
	pagination.PaginationParams
}

type SubsiteAuditFilter struct {
	SubsiteID *int64
	Action    string
	Search    string
	StartAt   *time.Time
	EndAt     *time.Time
	pagination.PaginationParams
}

type SubsiteOrderFilter struct {
	Status          string
	PaymentType     string
	OrderType       string
	UserID          *int64
	Search          string
	StartTime       *time.Time
	EndTime         *time.Time
	BeforeCreatedAt *time.Time
	BeforeID        *int64
	pagination.PaginationParams
}

type SubsiteRedeemCodeFilter struct {
	Status          string
	Search          string
	CodeType        string
	ExcludeCodeType string
	pagination.PaginationParams
}

type SubsiteBrandUpdateInput struct {
	SiteName                  *string
	SiteSubtitle              *string
	LogoURL                   *string
	ContactURL                *string
	FooterText                *string
	ModelPlazaDescription     *string
	ShowMainAnnouncements     *bool
	ShowSelfOperatedMonitor   *bool
	ShowRateChangeHints       *bool
	UsageRankingPublicEnabled *bool
}

type SubsiteAdminConfigUpdateInput struct {
	SiteName                   *string
	RebateMode                 *string
	MainSiteAffPolicy          *string
	InviteRebateEnabled        *bool
	InviteRebateRatePercent    *float64
	ClearInviteRatePercent     bool
	MaxMarkupRatio             *float64
	CommissionFreezeDays       *int
	DailyTransferLimit         *float64
	AdminNote                  *string
	AutoApproveDomains         *bool
	AllowOnlineBalanceClawback *bool
}

// EffectiveMainSiteAffPolicy returns the normalized main-site affiliate
// registration binding policy, defaulting to keep_main_site.
func (s *Subsite) EffectiveMainSiteAffPolicy() string {
	if s != nil && strings.TrimSpace(s.MainSiteAffPolicy) == SubsiteMainSiteAffPolicyAutoBindSubsite {
		return SubsiteMainSiteAffPolicyAutoBindSubsite
	}
	return SubsiteMainSiteAffPolicyKeepMainSite
}

// NormalizeSubsiteMainSiteAffPolicy validates and normalizes main_site_aff_policy.
func NormalizeSubsiteMainSiteAffPolicy(raw string) (string, error) {
	v := strings.TrimSpace(strings.ToLower(raw))
	switch v {
	case "", SubsiteMainSiteAffPolicyKeepMainSite:
		return SubsiteMainSiteAffPolicyKeepMainSite, nil
	case SubsiteMainSiteAffPolicyAutoBindSubsite:
		return SubsiteMainSiteAffPolicyAutoBindSubsite, nil
	default:
		return "", infraerrors.BadRequest("INVALID_MAIN_SITE_AFF_POLICY", "main_site_aff_policy must be keep_main_site or auto_bind_subsite")
	}
}

// IsInviteRebateEnabled reports whether invite-commission rebate is enabled for this subsite.
// Nil preserves backwards compatibility with legacy hybrid subsites.
func (s *Subsite) IsInviteRebateEnabled() bool {
	if s == nil {
		return false
	}
	if s.InviteRebateEnabled != nil {
		return *s.InviteRebateEnabled
	}
	return s.RebateMode == SubsiteRebateModeHybrid
}

const (
	SubsiteCommissionFundingScopePersonal   = "personal"
	SubsiteCommissionFundingScopeTeam       = "team"
	SubsiteCommissionFundingScopeBalance    = "balance"
	SubsiteCommissionFundingScopeCommission = "commission"
)

type SubsiteCommissionCreditInput struct {
	SubsiteID    int64
	SourceType   string
	SourceRefID  string
	UserID       *int64
	GroupID      *int64
	OrderID      *int64
	FundingScope string
	BilledAmount decimal.Decimal
	PlatformCost decimal.Decimal
	SpreadAmount decimal.Decimal
	FreezeDays   int
	Note         string
	OccurredAt   time.Time
}

type SubsiteUsageDeltaInput struct {
	SubsiteID      int64
	BucketTime     time.Time
	Requests       int64
	Tokens         int64
	BilledAmount   decimal.Decimal
	PlatformCost   decimal.Decimal
	SpreadAmount   decimal.Decimal
	RechargeAmount decimal.Decimal
}

type SubsiteOwnerTransferInput struct {
	SubsiteID          int64
	OwnerUserID        int64
	TargetUserID       int64
	Amount             decimal.Decimal
	FundingSource      string // "balance" | "commission"
	DailyTransferLimit decimal.Decimal
	Note               string
	RefID              string
}

type SubsiteIssueRedeemCodesInput struct {
	SubsiteID          int64
	OwnerUserID        int64
	UnitValue          decimal.Decimal
	Codes              []RedeemCode
	FundingSource      string // "balance" | "commission"
	DailyTransferLimit decimal.Decimal
	Note               string
	RefID              string
}

// SubsiteIssueBonusRedeemCodesInput creates zero-cost self-operated bonus codes for a subsite.
type SubsiteIssueBonusRedeemCodesInput struct {
	SubsiteID int64
	UnitValue decimal.Decimal
	Codes     []RedeemCode
	Note      string
	RefID     string
}

// SubsiteBonusRedeemRepository optionally extends SubsiteRepository with zero-cost bonus code CRUD.
type SubsiteBonusRedeemRepository interface {
	IssueSubsiteBonusRedeemCodesAtomic(ctx context.Context, input SubsiteIssueBonusRedeemCodesInput) error
	RevokeUnusedSubsiteBonusRedeemCodeAtomic(ctx context.Context, subsiteID, codeID int64) (*SubsiteRedeemCodeSummary, error)
}

// SubsiteRedeemCodeLookupRepository optionally extends SubsiteRepository with
// tenant-scoped exact redeem code lookup (hash-first + legacy plaintext fallback).
type SubsiteRedeemCodeLookupRepository interface {
	LookupSubsiteRedeemCodeByPlaintext(ctx context.Context, subsiteID int64, codeHash, plaintext string) (*SubsiteRedeemCodeSummary, error)
}

type SubsiteThawResult struct {
	ThawedCount  int
	ThawedAmount decimal.Decimal
	DebtOffset   decimal.Decimal
}

type SubsiteDomainCNAMECheckResult struct {
	Domain           *SubsiteDomain
	Matched          bool
	CnameTarget      string
	ResolvedCname    string
	TargetConfigured bool
	ReasonCode       string
	Message          string
}

type SubsiteDomainHTTPSCheckResult struct {
	Domain     *SubsiteDomain
	Reachable  bool
	StatusCode int
	CertStatus string
	ReasonCode string
	Message    string
}

type SubsiteSelfApplyConfig struct {
	SelfApplyEnabled            bool    `json:"self_apply_enabled"`
	AutoApprove                 bool    `json:"auto_approve"`
	MinTotalRecharged           float64 `json:"min_total_recharged"`
	BalanceFee                  float64 `json:"balance_fee"`
	MinWithdrawalAmount         float64 `json:"min_withdrawal_amount"`
	WithdrawalAutoApprove       bool    `json:"withdrawal_auto_approve"`
	DefaultRebateMode           string  `json:"default_rebate_mode"`
	DefaultCommissionFreezeDays int     `json:"default_commission_freeze_days"`
}

type SubsiteSelfApplyConfigUpdate struct {
	SelfApplyEnabled            *bool
	AutoApprove                 *bool
	MinTotalRecharged           *float64
	BalanceFee                  *float64
	MinWithdrawalAmount         *float64
	WithdrawalAutoApprove       *bool
	DefaultRebateMode           *string
	DefaultCommissionFreezeDays *int
}

type SubsiteApplication struct {
	ID                     int64      `json:"id"`
	UserID                 int64      `json:"user_id"`
	UserEmail              string     `json:"user_email,omitempty"`
	UserUsername           string     `json:"user_username,omitempty"`
	SiteName               string     `json:"site_name"`
	ApplyReason            string     `json:"apply_reason"`
	Status                 string     `json:"status"`
	QualificationType      string     `json:"qualification_type"`
	ThresholdSnapshot      float64    `json:"threshold_snapshot"`
	TotalRechargedSnapshot float64    `json:"total_recharged_snapshot"`
	FeeAmount              float64    `json:"fee_amount"`
	FeePaidAt              *time.Time `json:"fee_paid_at,omitempty"`
	FeeRefID               string     `json:"fee_ref_id,omitempty"`
	FeeRefundedAt          *time.Time `json:"fee_refunded_at,omitempty"`
	RefundRefID            string     `json:"refund_ref_id,omitempty"`
	SubsiteID              *int64     `json:"subsite_id,omitempty"`
	ReviewedBy             *int64     `json:"reviewed_by,omitempty"`
	ReviewedAt             *time.Time `json:"reviewed_at,omitempty"`
	ReviewNote             string     `json:"review_note,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

type SubsiteApplicationFilter struct {
	Status string
	Search string
	pagination.PaginationParams
}

type SubsiteApplicationStatusView struct {
	SelfApplyEnabled   bool                `json:"self_apply_enabled"`
	AutoApprove        bool                `json:"auto_approve"`
	MinTotalRecharged  float64             `json:"min_total_recharged"`
	BalanceFee         float64             `json:"balance_fee"`
	TotalRecharged     float64             `json:"total_recharged"`
	SpendableBalance   float64             `json:"spendable_balance"`
	QualificationMode  string              `json:"qualification_mode"`
	CanApply           bool                `json:"can_apply"`
	BlockReason        string              `json:"block_reason"`
	OwnsSubsite        bool                `json:"owns_subsite"`
	OwnedSubsiteStatus string              `json:"owned_subsite_status,omitempty"`
	OwnedSubsiteID     *int64              `json:"owned_subsite_id,omitempty"`
	Application        *SubsiteApplication `json:"application,omitempty"`
}

type SubmitSubsiteApplicationAtomicInput struct {
	UserID            int64
	SiteName          string
	ApplyReason       string
	MinTotalRecharged decimal.Decimal
	BalanceFee        decimal.Decimal
	MaxFeeAmount      *decimal.Decimal
	FeeRefID          string
}

type AdminSubsiteConfigResult struct {
	EffectiveCnameTarget      string
	DBCnameTarget             string
	EnvCnameTarget            string
	SelfApplyConfig           SubsiteSelfApplyConfig
	WildcardBaseDomains       []string
	WildcardMaxPerSubsite     int
	WildcardReservedPrefixes  map[string][]string
	WildcardReservedConflicts []SubsiteWildcardReservedConflict
}

// subsiteOwnerMembershipCleaner is an optional SubsiteRepository extension
// used to clear a newly created/approved subsite owner's prior subsite_id so
// another subsite owner can never retain control over them (H-3).
type subsiteOwnerMembershipCleaner interface {
	ClearUserSubsiteID(ctx context.Context, userID int64) error
}

// subsiteOwnerAllowedGroupsReader is an optional SubsiteRepository extension
// that reads a user's user_allowed_groups bindings so exclusive distributable
// groups stay strictly restricted to authorized subsite owners.
type subsiteOwnerAllowedGroupsReader interface {
	GetUserAllowedGroupIDs(ctx context.Context, userID int64) ([]int64, error)
}

// subsiteOwnerGroupRatesReader is an optional SubsiteRepository extension
// that reads a subsite owner's personal group rate multipliers from
// user_group_rate_multipliers so personal discounts below the platform floor
// act as the subsite's wholesale cost floor.
type subsiteOwnerGroupRatesReader interface {
	GetUserGroupRateMultipliers(ctx context.Context, userID int64) (map[int64]float64, error)
}

// subsiteUsersGroupRatesBatchReader is an optional SubsiteRepository extension
// for batch-loading personal user_group_rate_multipliers for multiple subsite owners.
type subsiteUsersGroupRatesBatchReader interface {
	ListUsersGroupRateMultipliers(ctx context.Context, userIDs []int64) (map[int64]map[int64]float64, error)
}

// subsiteExclusiveRevokeRepository is an optional SubsiteRepository extension
// used when a platform admin revokes an owner's exclusive-group access or flips
// a distributable group to exclusive so stale subsite configs and owner-managed
// downstream grants are cleaned up atomically.
type subsiteExclusiveRevokeRepository interface {
	RevokeUnauthorizedExclusiveGroupsForSubsite(ctx context.Context, subsiteID int64, groupIDs []int64) ([]int64, error)
	RevokeUnauthorizedExclusiveGroupOnSubsites(ctx context.Context, groupID int64) ([]int64, error)
}

// --- Infrastructure Ports (depguard-safe) ---

// SubsiteCacheBus broadcasts subsite / domain mutations across instances.
type SubsiteCacheBus interface {
	PublishSubsiteChanged(ctx context.Context) error
	SubscribeSubsiteChanged(ctx context.Context, handler func()) error
}

// SubsiteTLSRateLimiter guards On-Demand TLS issuance with per-domain 24h and global 1m quotas.
type SubsiteTLSRateLimiter interface {
	AllowTLSAsk(ctx context.Context, domain string, perDomainPerDay int, globalPerMinute int) (bool, error)
}

// SubsiteAffiliateBinder binds a new subsite user's affiliate inviter without stealing existing attribution.
type SubsiteAffiliateBinder interface {
	BindInviterIfEmpty(ctx context.Context, userID, inviterID int64) (bool, error)
}

// SubsiteRepository is the complete pure-SQL persistence boundary for M1–M4.
type SubsiteRepository interface {
	// Subsite CRUD
	CreateSubsite(ctx context.Context, subsite *Subsite) error
	GetSubsiteByID(ctx context.Context, id int64) (*Subsite, error)
	GetSubsiteByOwnerUserID(ctx context.Context, ownerUserID int64) (*Subsite, error)
	UpdateSubsiteBranding(ctx context.Context, id int64, input SubsiteBrandUpdateInput) (*Subsite, error)
	UpdateSubsiteStatus(ctx context.Context, id int64, status string, actorID *int64, adminNote *string) (*Subsite, error)
	UpdateSubsiteAdminConfig(ctx context.Context, id int64, input SubsiteAdminConfigUpdateInput) (*Subsite, error)
	ListSubsites(ctx context.Context, filter SubsiteListFilter) ([]Subsite, *pagination.PaginationResult, error)

	// Domain lifecycle & lookup
	CreateDomain(ctx context.Context, domain *SubsiteDomain) error
	GetDomainByID(ctx context.Context, id int64) (*SubsiteDomain, error)
	GetDomainByName(ctx context.Context, normalizedDomain string) (*SubsiteDomain, error)
	ListDomainsBySubsiteID(ctx context.Context, subsiteID int64) ([]SubsiteDomain, error)
	ListActiveDomains(ctx context.Context) ([]string, error)
	GetPrimaryActiveDomain(ctx context.Context, subsiteID int64) (string, error)
	GetTenantByDomain(ctx context.Context, normalizedDomain string) (*SubsiteTenant, error)
	UpdateDomainDNSVerified(ctx context.Context, domainID int64, verifiedAt time.Time, status string) error
	UpdateDomainCertStatus(ctx context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time, status string) error
	UpdateDomainCertStatusIfActive(ctx context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) (bool, error)
	UpdateDomainStatus(ctx context.Context, domainID int64, status string) error
	CountDomainsByStatus(ctx context.Context, status string) (int64, error)
	SetPrimaryDomain(ctx context.Context, subsiteID, domainID int64) error
	DeleteDomain(ctx context.Context, subsiteID, domainID int64) error

	// L1 / L2 Pricing configs (M3)
	UpsertGroupConfig(ctx context.Context, cfg *SubsiteGroupConfig) error
	GetGroupConfig(ctx context.Context, subsiteID, groupID int64) (*SubsiteGroupConfig, error)
	ListGroupConfigsBySubsiteID(ctx context.Context, subsiteID int64) ([]SubsiteGroupConfig, error)
	ListEnabledGroupConfigsBySubsiteID(ctx context.Context, subsiteID int64) ([]SubsiteGroupConfig, error)
	DeleteGroupConfig(ctx context.Context, subsiteID, groupID int64) error
	ListSubsiteGroupToggleHistory(ctx context.Context, subsiteID int64, filter SubsiteGroupToggleHistoryFilter) ([]SubsiteGroupToggleHistoryEntry, *pagination.PaginationResult, error)

	UpsertUserGroupRate(ctx context.Context, rate *SubsiteUserGroupRate) error
	GetUserGroupRate(ctx context.Context, subsiteID, userID, groupID int64) (*SubsiteUserGroupRate, error)
	ListUserGroupRatesBySubsiteID(ctx context.Context, subsiteID int64) ([]SubsiteUserGroupRate, error)
	ListUserGroupRatesBySubsiteAndUser(ctx context.Context, subsiteID, userID int64) ([]SubsiteUserGroupRate, error)
	DeleteUserGroupRate(ctx context.Context, subsiteID, userID, groupID int64) error

	// Wallet & Commission Ledger (M3)
	EnsureWallet(ctx context.Context, subsiteID int64) (*SubsiteWallet, error)
	GetWalletBySubsiteID(ctx context.Context, subsiteID int64) (*SubsiteWallet, error)
	CreditFrozenCommissionAtomic(ctx context.Context, input SubsiteCommissionCreditInput) (inserted bool, err error)
	ThawDueCommissionsAtomic(ctx context.Context, now time.Time, batchLimit int) (*SubsiteThawResult, error)
	ReverseCommissionForUserOrderAtomic(ctx context.Context, subsiteID, userID, orderID int64, maxReverse decimal.Decimal, since time.Time, refID, note string) (reversed decimal.Decimal, err error)
	TransferCommissionToOwnerBalanceAtomic(ctx context.Context, subsiteID, ownerUserID int64, amount decimal.Decimal, refID string) error
	TransferFromOwnerToSubUserAtomic(ctx context.Context, input SubsiteOwnerTransferInput) error
	IssueSubsiteRedeemCodesAtomic(ctx context.Context, input SubsiteIssueRedeemCodesInput) error
	RevokeUnusedSubsiteRedeemCodeAtomic(ctx context.Context, subsiteID, ownerUserID, codeID int64, refundTarget string, refID string) (refunded decimal.Decimal, err error)
	ListCommissionLedger(ctx context.Context, subsiteID int64, filter SubsiteLedgerFilter) ([]SubsiteCommissionLedgerEntry, *pagination.PaginationResult, error)
	ListAllCommissionLedger(ctx context.Context, filter SubsiteLedgerFilter) ([]SubsiteCommissionLedgerEntry, *pagination.PaginationResult, error)

	// Usage Aggregates & Dashboard (M3/M4 — never scans usage_logs)
	UpsertUsageHourlyDelta(ctx context.Context, delta SubsiteUsageDeltaInput) error
	UpsertUsageDailyDelta(ctx context.Context, delta SubsiteUsageDeltaInput) error
	IncrementDailyNewUsers(ctx context.Context, subsiteID int64, day time.Time, delta int64) error
	QueryUsageHourly(ctx context.Context, subsiteID int64, start, end time.Time) ([]SubsiteUsageHourly, error)
	QueryUsageDaily(ctx context.Context, subsiteID int64, startDate, endDate time.Time) ([]SubsiteUsageDaily, error)
	GetDashboardSummary(ctx context.Context, subsiteID int64, now time.Time) (*SubsiteDashboardSummary, error)

	// Audit Logs (M4)
	CreateAuditLog(ctx context.Context, log *SubsiteAuditLog) error
	ListAuditLogs(ctx context.Context, subsiteID int64, filter SubsiteAuditFilter) ([]SubsiteAuditLog, *pagination.PaginationResult, error)
	ListAllAuditLogs(ctx context.Context, filter SubsiteAuditFilter) ([]SubsiteAuditLog, *pagination.PaginationResult, error)

	// Cross-table scoped helpers (M1–M4)
	BindUserSubsiteIfEmpty(ctx context.Context, userID, subsiteID int64) (bound bool, err error)
	GetUserSubsiteID(ctx context.Context, userID int64) (*int64, error)
	ListSubsiteUsers(ctx context.Context, subsiteID int64, filter SubsiteUserFilter) ([]SubsiteUserSummary, *pagination.PaginationResult, error)
	GetSubsiteUserByID(ctx context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error)
	UpdateSubsiteUserStatus(ctx context.Context, subsiteID, userID int64, status string) error
	SetSubsiteUserAllowedGroups(ctx context.Context, subsiteID, userID int64, groupIDs []int64, restrictPublicGroups bool) error
	ListDistributableGroups(ctx context.Context) ([]SubsiteDistributableGroup, error)
	UpdateGroupSubsiteDistribution(ctx context.Context, groupID int64, distributable bool, minRateMultiplier *float64) error
	ListSubsiteAnnouncements(ctx context.Context, subsiteID int64, params pagination.PaginationParams) ([]announcement.Announcement, *pagination.PaginationResult, error)
	ListSubsitePaymentOrders(ctx context.Context, subsiteID int64, filter SubsiteOrderFilter) ([]SubsitePaymentOrderSummary, *pagination.PaginationResult, error)
	ListSubsiteTickets(ctx context.Context, subsiteID int64, filter ticket.TicketFilter) ([]ticket.Ticket, int64, error)
	ListSubsiteRedeemCodes(ctx context.Context, subsiteID int64, filter SubsiteRedeemCodeFilter) ([]SubsiteRedeemCodeSummary, *pagination.PaginationResult, error)
	SetPaymentOrderSubsiteID(ctx context.Context, orderID, subsiteID int64) error

	// Wave 2 (M3/M4) extensions
	ListAllGroupsForSubsiteAdmin(ctx context.Context) ([]SubsiteDistributableGroup, error)
	SumUserEarnedSpreadSince(ctx context.Context, subsiteID, userID int64, since time.Time) (decimal.Decimal, error)
	GetSubsiteRedeemCodeFundingSource(ctx context.Context, subsiteID, codeID int64) (string, error)
	CountOpenSubsiteTickets(ctx context.Context, subsiteID int64) (int64, error)
	GetSubsiteTicketDetail(ctx context.Context, subsiteID, ownerUserID, ticketID int64) (*SubsiteTicketDetail, error)
	CreateSubsiteOwnerTicket(ctx context.Context, subsiteID, ownerUserID int64, subject, content, priority string) (*SubsiteTicketDetail, error)
	ReplySubsiteTicket(ctx context.Context, subsiteID, ownerUserID, ticketID int64, content string) (*SubsiteTicketMessageItem, error)
	UpdateSubsiteTicketStatus(ctx context.Context, subsiteID, ownerUserID, ticketID int64, status string) (*ticket.Ticket, error)
	DisableAllDomainsForSubsite(ctx context.Context, subsiteID int64) error
	DisableAllUsersForSubsite(ctx context.Context, subsiteID int64) ([]int64, error)
	CloseSubsiteAtomic(ctx context.Context, subsiteID, adminUserID int64, adminNote string, disableUsers bool) (*Subsite, []int64, error)
	CountUsersBySubsiteIDs(ctx context.Context, subsiteIDs []int64) (map[int64]int64, error)
	ListDomainsBySubsiteIDs(ctx context.Context, subsiteIDs []int64) (map[int64][]SubsiteDomain, error)
	GetWalletsBySubsiteIDs(ctx context.Context, subsiteIDs []int64) (map[int64]SubsiteWallet, error)

	// Self-service subsite application (R3 / PR2)
	CreateSubsiteApplicationAtomic(ctx context.Context, input SubmitSubsiteApplicationAtomicInput) (*SubsiteApplication, error)
	GetLatestApplicationByUserID(ctx context.Context, userID int64) (*SubsiteApplication, error)
	GetApplicationByID(ctx context.Context, appID int64) (*SubsiteApplication, error)
	ListApplications(ctx context.Context, filter SubsiteApplicationFilter) ([]SubsiteApplication, *pagination.PaginationResult, error)
	ApproveApplicationAtomic(ctx context.Context, appID, adminUserID int64, note string, opts *AdminCreateSubsiteInput) (*SubsiteApplication, *Subsite, error)
	RejectOrCloseApplicationAtomic(ctx context.Context, appID, adminUserID int64, targetStatus, reviewNote, refundRefID string) (*SubsiteApplication, decimal.Decimal, error)

	// Subsite invite rebate config & per-user override rates (M1 self-operated / R1)
	UpdateSubsiteInviteRebateConfig(ctx context.Context, subsiteID int64, input SubsiteInviteRebateConfigUpdateInput) (*Subsite, error)
	UpsertSubsiteUserInviteRate(ctx context.Context, rate *SubsiteUserInviteRate) (*SubsiteUserInviteRate, error)
	GetSubsiteUserInviteRate(ctx context.Context, subsiteID, userID int64) (*SubsiteUserInviteRate, error)
	ListSubsiteUserInviteRates(ctx context.Context, subsiteID int64, params pagination.PaginationParams) ([]SubsiteUserInviteRate, *pagination.PaginationResult, error)
	DeleteSubsiteUserInviteRate(ctx context.Context, subsiteID, userID int64) error
}

// --- Cached entries ---

type cachedSubsiteTenantEntry struct {
	found  bool
	tenant *SubsiteTenant
	gen    uint64
}

type cachedSubsiteProfileEntry struct {
	found   bool
	subsite *Subsite
	domain  string
	gen     uint64
}

type cachedSubsiteBrandEntry struct {
	found    bool
	siteName string
	origin   string
}

// SubsiteService manages subsite tenant resolution, domain lifecycle, TLS-ask
// enforcement, user attribution, and cross-instance cache invalidation.
type SubsiteService struct {
	repo                 SubsiteRepository
	bonusRepo            SubsiteBonusRepository
	billingCacheService  *BillingCacheService
	cfg                  *config.Config
	settingService       *SettingService
	dnsResolver          SubsiteDNSResolver
	cacheBus             SubsiteCacheBus
	tlsRateLimiter       SubsiteTLSRateLimiter
	affiliateBinder      SubsiteAffiliateBinder
	authCacheInvalidator APIKeyAuthCacheInvalidator

	tenantByDomainCache *gocache.Cache
	tenantByIDCache     *gocache.Cache
	userBrandCache      *gocache.Cache
	pricingCache        *gocache.Cache
	pricingCacheGen     atomic.Uint64
	userSubsiteIDCache  *shardedUserSubsiteCache
	distGroupsCache     *gocache.Cache
	ownerSubsiteCache   *gocache.Cache
	cnameTargetCache    *gocache.Cache
	tenantCacheGen      atomic.Uint64
	cnameCacheGen       atomic.Uint64
	sf                  singleflight.Group

	httpsClientOnce sync.Once
	httpsClientMu   sync.RWMutex
	httpsClient     *http.Client

	callbacksMu     sync.RWMutex
	onInvalidateFns []func()

	subMu     sync.Mutex
	subCancel context.CancelFunc
	subDone   chan struct{}

	spreadRetryMu          sync.Mutex
	spreadRetryCancel      context.CancelFunc
	spreadRetryDone        chan struct{}
	spreadRetryCh          chan pendingSubsiteSpreadCredit
	spreadCreditRetryWait  time.Duration
	spreadCreditSyncBudget time.Duration

	autoSyncRetryMu       sync.Mutex
	autoSyncRetrySem      chan struct{}
	autoSyncRetryCtx      context.Context
	autoSyncRetryCancel   context.CancelFunc
	autoSyncRetryStopped  bool
	autoSyncRetryBackoffs []time.Duration

	wildcardGuardOnce sync.Once
	wildcardGuard     *subsiteWildcardLocalGuard
}

// SetBonusRepository attaches the optional SubsiteBonusRepository used by R3/R4 wallet lookups.
func (s *SubsiteService) SetBonusRepository(repo SubsiteBonusRepository) {
	if s != nil {
		s.bonusRepo = repo
	}
}

// BonusRepository returns the attached SubsiteBonusRepository, if configured.
func (s *SubsiteService) BonusRepository() SubsiteBonusRepository {
	if s == nil {
		return nil
	}
	return s.bonusRepo
}

func NewSubsiteService(
	repo SubsiteRepository,
	cfg *config.Config,
	settingService *SettingService,
	cacheBus SubsiteCacheBus,
	tlsRateLimiter SubsiteTLSRateLimiter,
	affiliateBinder SubsiteAffiliateBinder,
) *SubsiteService {
	return &SubsiteService{
		repo:                repo,
		cfg:                 cfg,
		settingService:      settingService,
		dnsResolver:         NewDefaultSubsiteDNSResolver(),
		cacheBus:            cacheBus,
		tlsRateLimiter:      tlsRateLimiter,
		affiliateBinder:     affiliateBinder,
		tenantByDomainCache: gocache.New(subsiteTenantCachePositiveTTL, subsiteCacheCleanupInterval),
		tenantByIDCache:     gocache.New(subsiteTenantCachePositiveTTL, subsiteCacheCleanupInterval),
		userBrandCache:      gocache.New(subsiteTenantCachePositiveTTL, subsiteCacheCleanupInterval),
		pricingCache:        gocache.New(subsiteTenantCachePositiveTTL, subsiteCacheCleanupInterval),
		userSubsiteIDCache:  newShardedUserSubsiteCache(userSubsiteCacheDefaultMaxSize, subsiteCacheCleanupInterval),
		distGroupsCache:     gocache.New(subsiteTenantCachePositiveTTL, subsiteCacheCleanupInterval),
		ownerSubsiteCache:   gocache.New(subsiteTenantCachePositiveTTL, subsiteCacheCleanupInterval),
		cnameTargetCache:    gocache.New(subsiteTenantCachePositiveTTL, subsiteCacheCleanupInterval),
		httpsClient:         newSubsiteHTTPSProbeClient(),
	}
}

func (s *SubsiteService) SetDNSResolver(resolver SubsiteDNSResolver) {
	if s == nil {
		return
	}
	if resolver == nil {
		s.dnsResolver = NewDefaultSubsiteDNSResolver()
		return
	}
	s.dnsResolver = resolver
}

func (s *SubsiteService) SetSettingService(settingService *SettingService) {
	if s == nil {
		return
	}
	s.settingService = settingService
}

// IsSubsiteEnabled reports whether the global subsite feature toggle is enabled
// (opt-in: defaults to false when unset or unconfigured).
func (s *SubsiteService) IsSubsiteEnabled(ctx context.Context) (bool, error) {
	if s == nil || s.settingService == nil {
		return SubsiteEnabledDefault, nil
	}
	return s.settingService.IsSubsiteEnabled(ctx)
}

func (s *SubsiteService) SetAffiliateBinder(binder SubsiteAffiliateBinder) {
	if s == nil {
		return
	}
	s.affiliateBinder = binder
}

// AffiliateService returns the attached *AffiliateService when wired via SetAffiliateBinder/NewSubsiteService.
func (s *SubsiteService) AffiliateService() *AffiliateService {
	if s == nil || s.affiliateBinder == nil {
		return nil
	}
	svc, _ := s.affiliateBinder.(*AffiliateService)
	return svc
}

// SetAuthCacheInvalidator attaches an optional APIKeyAuthCacheInvalidator so
// membership changes (e.g. clearing prior owner subsite_id) evict stale gateway auth caches.
func (s *SubsiteService) SetAuthCacheInvalidator(invalidator APIKeyAuthCacheInvalidator) {
	if s == nil {
		return
	}
	s.authCacheInvalidator = invalidator
}

func (s *SubsiteService) Repository() SubsiteRepository {
	if s == nil {
		return nil
	}
	return s.repo
}

// CnameTarget returns the configured CNAME target for custom subsite domains.
func (s *SubsiteService) CnameTarget() string {
	effective, _, _ := s.ResolveCnameTarget(context.Background())
	return effective
}

func (s *SubsiteService) envCnameTarget() string {
	if s == nil || s.cfg == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s.cfg.Subsite.CnameTarget), "."))
}

// ResolveCnameTargetStrict resolves the effective CNAME target (non-empty DB override first,
// then cfg.Subsite.CnameTarget env fallback) and returns settings-store read errors instead
// of masking them as an absent override.
func (s *SubsiteService) ResolveCnameTargetStrict(ctx context.Context) (effective string, dbValue string, envDefault string, err error) {
	envDefault = s.envCnameTarget()
	if s == nil {
		return "", "", "", nil
	}
	if s.settingService == nil {
		return envDefault, "", envDefault, nil
	}
	const cacheKey = "cname_target"
	if s.cnameTargetCache != nil {
		if cached, hit := s.cnameTargetCache.Get(cacheKey); hit {
			if val, ok := cached.(string); ok {
				if val != "" {
					return val, val, envDefault, nil
				}
				return envDefault, "", envDefault, nil
			}
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	val, sfErr, _ := s.sf.Do("setting:cname_target", func() (any, error) {
		if s.cnameTargetCache != nil {
			if cached, hit := s.cnameTargetCache.Get(cacheKey); hit {
				if v, ok := cached.(string); ok {
					return v, nil
				}
			}
		}
		gen := s.cnameCacheGen.Load()
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		raw, readErr := s.settingService.GetRawSettingUncached(sfCtx, SettingKeySubsiteCnameTarget)
		if errors.Is(readErr, ErrAtomicSettingUnavailable) {
			raw, readErr = s.settingService.GetRawSetting(sfCtx, SettingKeySubsiteCnameTarget)
		}
		if readErr != nil {
			if errors.Is(readErr, ErrSettingNotFound) {
				if s.cnameTargetCache != nil && s.cnameCacheGen.Load() == gen {
					s.cnameTargetCache.Set(cacheKey, "", subsiteTenantCachePositiveTTL)
				}
				return "", nil
			}
			return "", readErr
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			if s.cnameTargetCache != nil && s.cnameCacheGen.Load() == gen {
				s.cnameTargetCache.Set(cacheKey, "", subsiteTenantCachePositiveTTL)
			}
			return "", nil
		}
		norm, normErr := NormalizeSubsiteDomain(trimmed)
		if normErr != nil {
			slog.Warn("subsite cname_target setting invalid; ignoring", "error", normErr)
			return "", nil
		}
		if s.cnameTargetCache != nil && s.cnameCacheGen.Load() == gen {
			s.cnameTargetCache.Set(cacheKey, norm, subsiteTenantCachePositiveTTL)
		}
		return norm, nil
	})
	if sfErr != nil {
		return envDefault, "", envDefault, sfErr
	}
	dbValue, _ = val.(string)
	if dbValue != "" {
		return dbValue, dbValue, envDefault, nil
	}
	return envDefault, "", envDefault, nil
}

// ResolveCnameTarget returns the effective CNAME target (non-empty DB override first,
// then cfg.Subsite.CnameTarget env fallback), along with the raw DB override and env default.
func (s *SubsiteService) ResolveCnameTarget(ctx context.Context) (effective string, dbValue string, envDefault string) {
	effective, dbValue, envDefault, err := s.ResolveCnameTargetStrict(ctx)
	if err != nil {
		slog.Warn("subsite resolve cname_target failed; falling back to env", "error", err)
		return envDefault, "", envDefault
	}
	return effective, dbValue, envDefault
}

// CountAwaitingDomains returns the total number of dns_verified domains awaiting admin activation.
func (s *SubsiteService) CountAwaitingDomains(ctx context.Context) (int64, error) {
	if s == nil || s.repo == nil {
		return 0, nil
	}
	return s.repo.CountDomainsByStatus(ctx, SubsiteDomainStatusDNSVerified)
}

func (s *SubsiteService) readRawSubsiteSetting(ctx context.Context, key string) (string, bool, error) {
	if s == nil || s.settingService == nil {
		return "", false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	raw, readErr := s.settingService.GetRawSettingUncached(ctx, key)
	if errors.Is(readErr, ErrAtomicSettingUnavailable) {
		raw, readErr = s.settingService.GetRawSetting(ctx, key)
	}
	if readErr != nil {
		if errors.Is(readErr, ErrSettingNotFound) {
			return "", false, nil
		}
		return "", false, readErr
	}
	return raw, true, nil
}

func parseSubsiteMonetarySetting(raw string, defaultVal float64, settingKey string) float64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultVal
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > SubsiteMaxMonetaryAmount {
		slog.Warn("subsite self-apply setting invalid; falling back to default", "key", settingKey, "raw", trimmed, "default", defaultVal)
		return defaultVal
	}
	return parsed
}

func parseSubsiteMinWithdrawalSetting(raw string) float64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SubsiteDefaultMinWithdrawalAmount
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) ||
		parsed < SubsiteMinWithdrawalAmountMin || parsed > SubsiteMinWithdrawalAmountMax {
		slog.Warn("subsite min withdrawal setting invalid; falling back to default",
			"key", SettingKeySubsiteMinWithdrawalAmount, "raw", trimmed, "default", SubsiteDefaultMinWithdrawalAmount)
		return SubsiteDefaultMinWithdrawalAmount
	}
	dec := decimal.NewFromFloat(parsed).Truncate(2)
	out, _ := dec.Float64()
	return out
}

// ResolveMinWithdrawalAmountStrict reads the platform-wide minimum commission
// withdrawal amount directly from settings, defaulting to 10.0 when unset.
func (s *SubsiteService) ResolveMinWithdrawalAmountStrict(ctx context.Context) (float64, error) {
	if s == nil || s.settingService == nil {
		return SubsiteDefaultMinWithdrawalAmount, nil
	}
	raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteMinWithdrawalAmount)
	if err != nil {
		return SubsiteDefaultMinWithdrawalAmount, err
	}
	if !found {
		return SubsiteDefaultMinWithdrawalAmount, nil
	}
	return parseSubsiteMinWithdrawalSetting(raw), nil
}

// ResolveWithdrawalAutoApproveStrict reads whether new subsite commission
// withdrawal requests automatically pass first-gate review into status='approved'
// (funds remain frozen for manual payout; defaults to false, fail-closed).
func (s *SubsiteService) ResolveWithdrawalAutoApproveStrict(ctx context.Context) (bool, error) {
	if s == nil || s.settingService == nil {
		return SubsiteDefaultWithdrawalAutoApprove, nil
	}
	raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteWithdrawalAutoApprove)
	if err != nil {
		return false, err
	}
	if !found {
		return SubsiteDefaultWithdrawalAutoApprove, nil
	}
	return isTrueSettingValue(raw), nil
}

func parseSubsiteDefaultRebateModeSetting(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SubsiteDefaultRebateMode
	}
	if trimmed != SubsiteRebateModeSpreadOnly && trimmed != SubsiteRebateModeHybrid {
		slog.Warn("subsite default rebate mode setting invalid; falling back to default",
			"key", SettingKeySubsiteDefaultRebateMode, "raw", trimmed, "default", SubsiteDefaultRebateMode)
		return SubsiteDefaultRebateMode
	}
	return trimmed
}

func parseSubsiteDefaultFreezeDaysSetting(raw string) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SubsiteDefaultCommissionFreezeDay
	}
	parsed, err := strconv.Atoi(trimmed)
	if err != nil || parsed < SubsiteCommissionFreezeDaysMin || parsed > SubsiteCommissionFreezeDaysMax {
		slog.Warn("subsite default commission freeze days setting invalid; falling back to default",
			"key", SettingKeySubsiteDefaultCommissionFreezeDays, "raw", trimmed, "default", SubsiteDefaultCommissionFreezeDay)
		return SubsiteDefaultCommissionFreezeDay
	}
	return parsed
}

// ResolveNewSubsiteDefaultsStrict reads the platform-wide default rebate mode
// and commission freeze days applied when creating or approving a new subsite.
func (s *SubsiteService) ResolveNewSubsiteDefaultsStrict(ctx context.Context) (string, int, error) {
	rebateMode := SubsiteDefaultRebateMode
	freezeDays := SubsiteDefaultCommissionFreezeDay
	if s == nil || s.settingService == nil {
		return rebateMode, freezeDays, nil
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteDefaultRebateMode); err != nil {
		return rebateMode, freezeDays, err
	} else if found {
		rebateMode = parseSubsiteDefaultRebateModeSetting(raw)
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteDefaultCommissionFreezeDays); err != nil {
		return rebateMode, freezeDays, err
	} else if found {
		freezeDays = parseSubsiteDefaultFreezeDaysSetting(raw)
	}
	return rebateMode, freezeDays, nil
}

// ResolveSelfApplyConfigStrict reads the platform-wide self-application settings
// directly from the settings store, returning defaults when keys are absent.
func (s *SubsiteService) ResolveSelfApplyConfigStrict(ctx context.Context) (SubsiteSelfApplyConfig, error) {
	out := SubsiteSelfApplyConfig{
		SelfApplyEnabled:            SubsiteDefaultSelfApplyEnabled,
		AutoApprove:                 SubsiteDefaultApplyAutoApprove,
		MinTotalRecharged:           SubsiteDefaultApplyMinTotalRecharged,
		BalanceFee:                  SubsiteDefaultApplyBalanceFee,
		MinWithdrawalAmount:         SubsiteDefaultMinWithdrawalAmount,
		WithdrawalAutoApprove:       SubsiteDefaultWithdrawalAutoApprove,
		DefaultRebateMode:           SubsiteDefaultRebateMode,
		DefaultCommissionFreezeDays: SubsiteDefaultCommissionFreezeDay,
	}
	if s == nil || s.settingService == nil {
		return out, nil
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteSelfApplyEnabled); err != nil {
		return out, err
	} else if found {
		out.SelfApplyEnabled = isTrueSettingValue(raw)
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteApplyAutoApprove); err != nil {
		return out, err
	} else if found {
		out.AutoApprove = !isFalseSettingValue(raw)
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteApplyMinTotalRecharged); err != nil {
		return out, err
	} else if found {
		out.MinTotalRecharged = parseSubsiteMonetarySetting(raw, SubsiteDefaultApplyMinTotalRecharged, SettingKeySubsiteApplyMinTotalRecharged)
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteApplyBalanceFee); err != nil {
		return out, err
	} else if found {
		out.BalanceFee = parseSubsiteMonetarySetting(raw, SubsiteDefaultApplyBalanceFee, SettingKeySubsiteApplyBalanceFee)
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteMinWithdrawalAmount); err != nil {
		return out, err
	} else if found {
		out.MinWithdrawalAmount = parseSubsiteMinWithdrawalSetting(raw)
	}
	if raw, found, err := s.readRawSubsiteSetting(ctx, SettingKeySubsiteWithdrawalAutoApprove); err != nil {
		return out, err
	} else if found {
		out.WithdrawalAutoApprove = isTrueSettingValue(raw)
	}
	defaultRebateMode, defaultFreezeDays, err := s.ResolveNewSubsiteDefaultsStrict(ctx)
	if err != nil {
		return out, err
	}
	out.DefaultRebateMode = defaultRebateMode
	out.DefaultCommissionFreezeDays = defaultFreezeDays
	return out, nil
}

// ValidateSelfApplyConfigUpdate validates self-apply config updates without persisting.
func ValidateSelfApplyConfigUpdate(input SubsiteSelfApplyConfigUpdate) error {
	if input.MinTotalRecharged != nil {
		v := *input.MinTotalRecharged
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > SubsiteMaxMonetaryAmount {
			return infraerrors.BadRequest("INVALID_MIN_TOTAL_RECHARGED", "min_total_recharged must be between 0 and 1000000000")
		}
	}
	if input.BalanceFee != nil {
		v := *input.BalanceFee
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > SubsiteMaxMonetaryAmount {
			return infraerrors.BadRequest("INVALID_BALANCE_FEE", "balance_fee must be between 0 and 1000000000")
		}
	}
	if input.MinWithdrawalAmount != nil {
		v := *input.MinWithdrawalAmount
		if math.IsNaN(v) || math.IsInf(v, 0) || v < SubsiteMinWithdrawalAmountMin || v > SubsiteMinWithdrawalAmountMax {
			return infraerrors.BadRequest("INVALID_MIN_WITHDRAWAL_AMOUNT", "min_withdrawal_amount must be between 1 and 100000")
		}
		dec := decimal.NewFromFloat(v)
		if !dec.Equal(dec.Truncate(2)) {
			return infraerrors.BadRequest("INVALID_MIN_WITHDRAWAL_AMOUNT", "min_withdrawal_amount supports at most 2 decimal places")
		}
	}
	if input.DefaultRebateMode != nil {
		m := strings.TrimSpace(*input.DefaultRebateMode)
		if m != SubsiteRebateModeSpreadOnly && m != SubsiteRebateModeHybrid {
			return infraerrors.BadRequest("INVALID_DEFAULT_REBATE_MODE", "default_rebate_mode must be spread_only or hybrid")
		}
	}
	if input.DefaultCommissionFreezeDays != nil {
		v := *input.DefaultCommissionFreezeDays
		if v < SubsiteCommissionFreezeDaysMin || v > SubsiteCommissionFreezeDaysMax {
			return infraerrors.BadRequest("INVALID_DEFAULT_FREEZE_DAYS", "default_commission_freeze_days must be between 0 and 365")
		}
	}
	return nil
}

// UpdateSelfApplyConfig validates and persists self-application toggles and thresholds atomically.
func (s *SubsiteService) UpdateSelfApplyConfig(ctx context.Context, input SubsiteSelfApplyConfigUpdate) (SubsiteSelfApplyConfig, error) {
	res, err := s.UpdateAdminSubsiteConfig(ctx, nil, input)
	if err != nil {
		return SubsiteSelfApplyConfig{}, err
	}
	return res.SelfApplyConfig, nil
}

// UpdateAdminSubsiteConfig validates and persists CNAME target and self-application
// settings in one atomic batch write without any post-write fallible read.
func (s *SubsiteService) UpdateAdminSubsiteConfig(ctx context.Context, cnameTarget *string, selfApply SubsiteSelfApplyConfigUpdate) (AdminSubsiteConfigResult, error) {
	return s.UpdateAdminSubsiteConfigWithWildcard(ctx, cnameTarget, selfApply, SubsiteWildcardConfigUpdate{})
}

// UpdateAdminSubsiteConfigWithWildcard validates and persists CNAME target, self-application,
// and isolated neutral wildcard base-domain settings atomically.
func (s *SubsiteService) UpdateAdminSubsiteConfigWithWildcard(
	ctx context.Context,
	cnameTarget *string,
	selfApply SubsiteSelfApplyConfigUpdate,
	wildcard SubsiteWildcardConfigUpdate,
) (AdminSubsiteConfigResult, error) {
	if s == nil || s.settingService == nil {
		return AdminSubsiteConfigResult{}, ErrServiceUnavailable
	}
	if err := ValidateSelfApplyConfigUpdate(selfApply); err != nil {
		return AdminSubsiteConfigResult{}, err
	}
	validatedWildcardDomains, validatedWildcardMax, err := s.ValidateWildcardConfigUpdate(ctx, wildcard)
	if err != nil {
		return AdminSubsiteConfigResult{}, err
	}

	updates := make(map[string]string, 10)
	envVal := s.envCnameTarget()
	var effective, dbVal string

	if cnameTarget != nil {
		trimmed := strings.TrimSpace(*cnameTarget)
		normalized := ""
		if trimmed != "" {
			norm, normErr := NormalizeSubsiteDomain(trimmed)
			if normErr != nil {
				return AdminSubsiteConfigResult{}, normErr
			}
			normalized = norm
		}
		updates[SettingKeySubsiteCnameTarget] = normalized
		dbVal = normalized
		effective = dbVal
		if effective == "" {
			effective = envVal
		}
	} else {
		var err error
		effective, dbVal, envVal, err = s.ResolveCnameTargetStrict(ctx)
		if err != nil {
			return AdminSubsiteConfigResult{}, err
		}
	}

	// Ensure newly configured wildcard base domains do not collide with the effective CNAME target
	// being saved in the same request.
	if wildcard.BaseDomains != nil && effective != "" {
		for _, base := range validatedWildcardDomains {
			if base == effective || strings.HasSuffix(base, "."+effective) || strings.HasSuffix(effective, "."+base) {
				return AdminSubsiteConfigResult{}, ErrSubsiteWildcardBaseDomainMainSite
			}
		}
	}

	var selfApplyCfg SubsiteSelfApplyConfig
	if selfApply.SelfApplyEnabled == nil || selfApply.AutoApprove == nil ||
		selfApply.MinTotalRecharged == nil || selfApply.BalanceFee == nil ||
		selfApply.MinWithdrawalAmount == nil || selfApply.WithdrawalAutoApprove == nil ||
		selfApply.DefaultRebateMode == nil || selfApply.DefaultCommissionFreezeDays == nil {
		var err error
		selfApplyCfg, err = s.ResolveSelfApplyConfigStrict(ctx)
		if err != nil {
			return AdminSubsiteConfigResult{}, err
		}
	}

	var wildcardCfg SubsiteWildcardConfig
	if wildcard.BaseDomains == nil || wildcard.MaxPerSubsite == nil || wildcard.ReservedPrefixes == nil {
		var err error
		wildcardCfg, err = s.ResolveWildcardConfigStrict(ctx)
		if err != nil {
			return AdminSubsiteConfigResult{}, err
		}
	}

	effectiveBases := wildcardCfg.BaseDomains
	if wildcard.BaseDomains != nil {
		effectiveBases = validatedWildcardDomains
	}
	var validatedReservedPrefixes map[string][]string
	if wildcard.ReservedPrefixes != nil {
		var rErr error
		validatedReservedPrefixes, rErr = ValidateWildcardReservedPrefixesUpdate(*wildcard.ReservedPrefixes, effectiveBases, wildcard.BaseDomains != nil)
		if rErr != nil {
			return AdminSubsiteConfigResult{}, rErr
		}
	}

	if selfApply.SelfApplyEnabled != nil {
		selfApplyCfg.SelfApplyEnabled = *selfApply.SelfApplyEnabled
		updates[SettingKeySubsiteSelfApplyEnabled] = strconv.FormatBool(*selfApply.SelfApplyEnabled)
	}
	if selfApply.AutoApprove != nil {
		selfApplyCfg.AutoApprove = *selfApply.AutoApprove
		updates[SettingKeySubsiteApplyAutoApprove] = strconv.FormatBool(*selfApply.AutoApprove)
	}
	if selfApply.MinTotalRecharged != nil {
		dec := decimal.NewFromFloat(*selfApply.MinTotalRecharged).Truncate(8)
		selfApplyCfg.MinTotalRecharged, _ = dec.Float64()
		updates[SettingKeySubsiteApplyMinTotalRecharged] = dec.String()
	}
	if selfApply.BalanceFee != nil {
		dec := decimal.NewFromFloat(*selfApply.BalanceFee).Truncate(8)
		selfApplyCfg.BalanceFee, _ = dec.Float64()
		updates[SettingKeySubsiteApplyBalanceFee] = dec.String()
	}
	if selfApply.MinWithdrawalAmount != nil {
		dec := decimal.NewFromFloat(*selfApply.MinWithdrawalAmount).Truncate(2)
		selfApplyCfg.MinWithdrawalAmount, _ = dec.Float64()
		updates[SettingKeySubsiteMinWithdrawalAmount] = dec.String()
	}
	if selfApply.WithdrawalAutoApprove != nil {
		selfApplyCfg.WithdrawalAutoApprove = *selfApply.WithdrawalAutoApprove
		updates[SettingKeySubsiteWithdrawalAutoApprove] = strconv.FormatBool(*selfApply.WithdrawalAutoApprove)
	}
	if selfApply.DefaultRebateMode != nil {
		m := strings.TrimSpace(*selfApply.DefaultRebateMode)
		selfApplyCfg.DefaultRebateMode = m
		updates[SettingKeySubsiteDefaultRebateMode] = m
	}
	if selfApply.DefaultCommissionFreezeDays != nil {
		selfApplyCfg.DefaultCommissionFreezeDays = *selfApply.DefaultCommissionFreezeDays
		updates[SettingKeySubsiteDefaultCommissionFreezeDays] = strconv.Itoa(*selfApply.DefaultCommissionFreezeDays)
	}
	if wildcard.BaseDomains != nil {
		wildcardCfg.BaseDomains = validatedWildcardDomains
		updates[SettingKeySubsiteWildcardBaseDomains] = marshalWildcardBaseDomains(validatedWildcardDomains)
	}
	if validatedWildcardMax != nil {
		wildcardCfg.MaxPerSubsite = *validatedWildcardMax
		updates[SettingKeySubsiteWildcardMaxPerSubsite] = strconv.Itoa(*validatedWildcardMax)
	}
	if wildcard.ReservedPrefixes != nil {
		wildcardCfg.ReservedPrefixes = validatedReservedPrefixes
		updates[SettingKeySubsiteWildcardReservedPrefixes] = marshalWildcardReservedPrefixes(validatedReservedPrefixes)
	} else {
		wildcardCfg.ReservedPrefixes = filterWildcardReservedPrefixesByBases(wildcardCfg.ReservedPrefixes, effectiveBases)
	}

	if len(updates) > 0 {
		if err := s.settingService.SetRawSettings(ctx, updates); err != nil {
			return AdminSubsiteConfigResult{}, err
		}
		// Always invalidate tenant/domain caches after settings commit, even if
		// child-domain deactivation fails and must be retried.
		defer s.InvalidateCaches(ctx)
	}
	if wildcard.BaseDomains != nil && s.repo != nil {
		if deactivator, ok := s.repo.(subsiteWildcardDomainDeactivator); ok && deactivator != nil {
			if _, deactErr := deactivator.DeactivateWildcardDomainsNotInBasesAtomic(ctx, validatedWildcardDomains); deactErr != nil {
				return AdminSubsiteConfigResult{}, fmt.Errorf("deactivate revoked wildcard domains: %w", deactErr)
			}
		}
	}

	if wildcardCfg.BaseDomains == nil {
		wildcardCfg.BaseDomains = []string{}
	}
	if wildcardCfg.ReservedPrefixes == nil {
		wildcardCfg.ReservedPrefixes = map[string][]string{}
	}
	// Report already-claimed wildcard domains matching reserved prefixes read-only;
	// never auto-deactivate existing domains.
	conflicts, _ := s.ListWildcardReservedConflicts(ctx, wildcardCfg.ReservedPrefixes)
	if conflicts == nil {
		conflicts = []SubsiteWildcardReservedConflict{}
	}
	return AdminSubsiteConfigResult{
		EffectiveCnameTarget:      effective,
		DBCnameTarget:             dbVal,
		EnvCnameTarget:            envVal,
		SelfApplyConfig:           selfApplyCfg,
		WildcardBaseDomains:       wildcardCfg.BaseDomains,
		WildcardMaxPerSubsite:     wildcardCfg.MaxPerSubsite,
		WildcardReservedPrefixes:  wildcardCfg.ReservedPrefixes,
		WildcardReservedConflicts: conflicts,
	}, nil
}

var errSubsiteHTTPSRedirectBlocked = errors.New("subsite https probe redirect blocked")

func subsiteHTTPSRedirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return errSubsiteHTTPSRedirectBlocked
	}
	if req == nil || req.URL == nil || len(via) == 0 || via[0] == nil || via[0].URL == nil {
		return errSubsiteHTTPSRedirectBlocked
	}
	if !strings.EqualFold(req.URL.Scheme, "https") {
		return errSubsiteHTTPSRedirectBlocked
	}
	if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		return errSubsiteHTTPSRedirectBlocked
	}
	if err := urlvalidator.ValidateOutboundHost(req.Context(), req.URL.Hostname(), false); err != nil {
		return err
	}
	return nil
}

func newSubsiteHTTPSProbeClient() *http.Client {
	client := urlvalidator.NewSafeHTTPClient(
		urlvalidator.OutboundPolicy{
			AllowPrivate:      false,
			AllowInsecureHTTP: false,
		},
		urlvalidator.HTTPClientOptions{
			Timeout:               8 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   4,
		},
	)
	client.CheckRedirect = subsiteHTTPSRedirectPolicy
	return client
}

// SetHTTPSProbeClient overrides the pooled HTTPS probe client (intended for unit tests).
func (s *SubsiteService) SetHTTPSProbeClient(client *http.Client) {
	if s == nil {
		return
	}
	s.httpsClientMu.Lock()
	defer s.httpsClientMu.Unlock()
	if client == nil {
		s.httpsClient = newSubsiteHTTPSProbeClient()
		return
	}
	if client.CheckRedirect == nil {
		client.CheckRedirect = subsiteHTTPSRedirectPolicy
	}
	s.httpsClient = client
}

func (s *SubsiteService) getHTTPSProbeClient() *http.Client {
	if s == nil {
		return newSubsiteHTTPSProbeClient()
	}
	s.httpsClientMu.RLock()
	client := s.httpsClient
	s.httpsClientMu.RUnlock()
	if client != nil {
		return client
	}
	s.httpsClientOnce.Do(func() {
		s.httpsClientMu.Lock()
		if s.httpsClient == nil {
			s.httpsClient = newSubsiteHTTPSProbeClient()
		}
		s.httpsClientMu.Unlock()
	})
	s.httpsClientMu.RLock()
	client = s.httpsClient
	s.httpsClientMu.RUnlock()
	return client
}

// OnInvalidate registers a listener notified whenever subsite caches invalidate
// (locally or via Redis Pub/Sub), e.g., FrontendServer.InvalidateCache.
func (s *SubsiteService) OnInvalidate(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.callbacksMu.Lock()
	s.onInvalidateFns = append(s.onInvalidateFns, fn)
	s.callbacksMu.Unlock()
}

// PlazaCacheVersions returns the monotonically increasing in-process cache
// invalidation generations for subsite pricing/distributable-group state and
// tenant metadata, allowing downstream snapshot caches to detect invalidations
// lock-free.
func (s *SubsiteService) PlazaCacheVersions() (pricingGen uint64, tenantGen uint64) {
	if s == nil {
		return 0, 0
	}
	return s.pricingCacheGen.Load(), s.tenantCacheGen.Load()
}

// InvalidateLocalCaches drops all in-process caches and invokes registered listeners.
func (s *SubsiteService) InvalidateLocalCaches() {
	if s == nil {
		return
	}
	s.tenantCacheGen.Add(1)
	if s.tenantByDomainCache != nil {
		s.tenantByDomainCache.Flush()
	}
	if s.tenantByIDCache != nil {
		s.tenantByIDCache.Flush()
	}
	if s.userBrandCache != nil {
		s.userBrandCache.Flush()
	}
	s.pricingCacheGen.Add(1)
	if s.pricingCache != nil {
		s.pricingCache.Flush()
	}
	if s.userSubsiteIDCache != nil {
		s.userSubsiteIDCache.Flush()
	}
	if s.distGroupsCache != nil {
		s.distGroupsCache.Flush()
	}
	if s.ownerSubsiteCache != nil {
		s.ownerSubsiteCache.Flush()
	}
	s.cnameCacheGen.Add(1)
	if s.cnameTargetCache != nil {
		s.cnameTargetCache.Flush()
	}
	s.sf.Forget("setting:cname_target")

	s.callbacksMu.RLock()
	fns := append([]func(){}, s.onInvalidateFns...)
	s.callbacksMu.RUnlock()
	for _, fn := range fns {
		fn()
	}
}

// InvalidateCaches clears local caches and broadcasts invalidation across replicas.
func (s *SubsiteService) InvalidateCaches(ctx context.Context) {
	if s == nil {
		return
	}
	s.InvalidateLocalCaches()
	if s.cacheBus != nil {
		pubCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if ctx != nil && ctx.Err() == nil {
			pubCtx = ctx
		}
		if err := s.cacheBus.PublishSubsiteChanged(pubCtx); err != nil {
			slog.Warn("subsite cache invalidation publish failed", "error", err)
		}
	}
}

// StartInvalidationSubscriber starts the background Redis Pub/Sub subscriber so
// domain/brand/status mutations propagate to every replica within milliseconds,
// and starts the bounded async retry worker for transient spread credit failures.
func (s *SubsiteService) StartInvalidationSubscriber() {
	if s == nil {
		return
	}
	s.startSpreadRetryWorker()
	if s.cacheBus == nil {
		return
	}
	s.subMu.Lock()
	defer s.subMu.Unlock()
	if s.subCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.subCancel = cancel
	s.subDone = done

	go func() {
		defer close(done)
		backoff := time.Second
		for {
			if ctx.Err() != nil {
				return
			}
			err := s.cacheBus.SubscribeSubsiteChanged(ctx, func() {
				s.InvalidateLocalCaches()
			})
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				slog.Warn("subsite cache invalidation subscriber disconnected, retrying", "error", err)
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if backoff < 15*time.Second {
				backoff *= 2
			}
		}
	}()
}

// Stop stops the background cache invalidation subscriber and spread retry worker.
func (s *SubsiteService) Stop() {
	if s == nil {
		return
	}
	s.subMu.Lock()
	cancel := s.subCancel
	done := s.subDone
	s.subCancel = nil
	s.subDone = nil
	s.subMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}

	s.spreadRetryMu.Lock()
	retryCancel := s.spreadRetryCancel
	retryDone := s.spreadRetryDone
	s.spreadRetryCancel = nil
	s.spreadRetryDone = nil
	s.spreadRetryCh = nil
	s.spreadRetryMu.Unlock()
	if retryCancel != nil {
		retryCancel()
	}
	if retryDone != nil {
		select {
		case <-retryDone:
		case <-time.After(3 * time.Second):
		}
	}

	s.stopAutoSyncRetries()
}

// --- Hot-path Cached Resolution (0 PG queries on cache hit, negative-cached) ---

// ResolveTenantForMiddleware resolves a request host to its SubsiteTenant using
// process-local TTL cache + singleflight (including negative caching for unknown domains).
// Suspended/closed subsites are returned with found=true so the middleware can return 503.
func (s *SubsiteService) ResolveTenantForMiddleware(ctx context.Context, rawHost string) (*SubsiteTenant, bool, error) {
	if s == nil || s.repo == nil {
		return nil, false, nil
	}
	bareHost, ok := StripHostPort(rawHost)
	if !ok {
		return nil, false, nil
	}
	domain, err := NormalizeSubsiteDomain(bareHost)
	if err != nil {
		return nil, false, nil
	}

	curGen := s.tenantCacheGen.Load()
	if cached, hit := s.tenantByDomainCache.Get(domain); hit {
		if entry, ok := cached.(*cachedSubsiteTenantEntry); ok && entry != nil && entry.gen == curGen {
			if !entry.found || entry.tenant == nil {
				return nil, false, nil
			}
			cp := *entry.tenant
			return &cp, true, nil
		}
	}

	gen := s.tenantCacheGen.Load()
	val, sfErr, _ := s.sf.Do(fmt.Sprintf("domain:%s:g%d", domain, gen), func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		tenant, lookupErr := s.repo.GetTenantByDomain(sfCtx, domain)
		if lookupErr != nil {
			if errors.Is(lookupErr, ErrSubsiteDomainNotFound) || errors.Is(lookupErr, ErrSubsiteNotFound) {
				entry := &cachedSubsiteTenantEntry{found: false, gen: gen}
				if s.tenantCacheGen.Load() == gen {
					s.tenantByDomainCache.Set(domain, entry, subsiteTenantCacheNegativeTTL)
				}
				return entry, nil
			}
			return nil, lookupErr
		}
		if tenant == nil {
			entry := &cachedSubsiteTenantEntry{found: false, gen: gen}
			if s.tenantCacheGen.Load() == gen {
				s.tenantByDomainCache.Set(domain, entry, subsiteTenantCacheNegativeTTL)
			}
			return entry, nil
		}
		// P1-V05: Fail-closed verify wildcard domains against the current allowed
		// wildcard base domain allowlist (including main-site/reserved conflict checks).
		if strings.EqualFold(strings.TrimSpace(tenant.DomainType), SubsiteDomainTypeWildcard) {
			allowed, wcErr := s.isWildcardTenantAllowed(sfCtx, tenant)
			if wcErr != nil {
				// Never negative-cache transient settings read failures.
				return nil, wcErr
			}
			if !allowed {
				entry := &cachedSubsiteTenantEntry{found: false, gen: gen}
				if s.tenantCacheGen.Load() == gen {
					s.tenantByDomainCache.Set(domain, entry, subsiteTenantCacheNegativeTTL)
				}
				return entry, nil
			}
		}
		// Suspended/closed subsites on any previously verified/active domain MUST return
		// found=true so SubsiteTenant middleware serves neutral 503 SUBSITE_UNAVAILABLE
		// instead of silently falling through to the main site (even after CloseSubsite
		// disables all domains on the closed subsite).
		if tenant.IsBlocked() && tenant.DomainStatus != SubsiteDomainStatusPendingDNS {
			cp := *tenant
			entry := &cachedSubsiteTenantEntry{found: true, tenant: &cp, gen: gen}
			if s.tenantCacheGen.Load() == gen {
				s.tenantByDomainCache.Set(domain, entry, subsiteTenantCachePositiveTTL)
			}
			return entry, nil
		}
		// Revoked/disabled/unverified domains on non-blocked subsites are treated as unregistered.
		if tenant.DomainStatus == SubsiteDomainStatusRevoked || tenant.DomainStatus == SubsiteDomainStatusDisabled || tenant.DomainStatus == SubsiteDomainStatusPendingDNS {
			entry := &cachedSubsiteTenantEntry{found: false, gen: gen}
			if s.tenantCacheGen.Load() == gen {
				s.tenantByDomainCache.Set(domain, entry, subsiteTenantCacheNegativeTTL)
			}
			return entry, nil
		}
		cp := *tenant
		entry := &cachedSubsiteTenantEntry{found: true, tenant: &cp, gen: gen}
		if s.tenantCacheGen.Load() == gen {
			s.tenantByDomainCache.Set(domain, entry, subsiteTenantCachePositiveTTL)
		}
		return entry, nil
	})
	if sfErr != nil {
		return nil, false, sfErr
	}
	entry, ok := val.(*cachedSubsiteTenantEntry)
	if !ok || entry == nil || !entry.found || entry.tenant == nil {
		return nil, false, nil
	}
	cp := *entry.tenant
	return &cp, true, nil
}

// ResolveActiveTenantByDomain returns the tenant only if both the subsite and domain are active.
func (s *SubsiteService) ResolveActiveTenantByDomain(ctx context.Context, rawDomain string) (*SubsiteTenant, error) {
	tenant, found, err := s.ResolveTenantForMiddleware(ctx, rawDomain)
	if err != nil {
		return nil, err
	}
	if !found || tenant == nil || !tenant.IsActive() {
		return nil, ErrSubsiteDomainNotFound
	}
	return tenant, nil
}

// IsActiveDomain reports whether rawDomain is currently an active domain of an active subsite.
func (s *SubsiteService) IsActiveDomain(ctx context.Context, rawDomain string) bool {
	tenant, err := s.ResolveActiveTenantByDomain(ctx, rawDomain)
	return err == nil && tenant != nil && tenant.IsActive()
}

// GetActiveTenantByID resolves an active subsite + its primary active domain by subsite ID (cached).
func (s *SubsiteService) GetActiveTenantByID(ctx context.Context, subsiteID int64) (*SubsiteTenant, bool) {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return nil, false
	}
	cacheKey := fmt.Sprintf("id:%d", subsiteID)
	curGen := s.tenantCacheGen.Load()
	if cached, hit := s.tenantByIDCache.Get(cacheKey); hit {
		if entry, ok := cached.(*cachedSubsiteTenantEntry); ok && entry != nil && entry.gen == curGen {
			if !entry.found || entry.tenant == nil {
				return nil, false
			}
			cp := *entry.tenant
			return &cp, true
		}
	}

	gen := s.tenantCacheGen.Load()
	val, err, _ := s.sf.Do(fmt.Sprintf("%s:g%d", cacheKey, gen), func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		sub, subErr := s.repo.GetSubsiteByID(sfCtx, subsiteID)
		if subErr != nil {
			if errors.Is(subErr, ErrSubsiteNotFound) {
				entry := &cachedSubsiteTenantEntry{found: false, gen: gen}
				if s.tenantCacheGen.Load() == gen {
					s.tenantByIDCache.Set(cacheKey, entry, subsiteTenantCacheNegativeTTL)
				}
				return entry, nil
			}
			// Never negative-cache transient DB failures.
			return nil, subErr
		}
		if sub == nil || sub.Status != SubsiteStatusActive {
			entry := &cachedSubsiteTenantEntry{found: false, gen: gen}
			if s.tenantCacheGen.Load() == gen {
				s.tenantByIDCache.Set(cacheKey, entry, subsiteTenantCacheNegativeTTL)
			}
			return entry, nil
		}
		primaryDomain, domErr := s.resolveVerifiedPrimaryActiveDomain(sfCtx, subsiteID)
		if domErr != nil {
			if !errors.Is(domErr, ErrSubsiteDomainNotFound) {
				return nil, domErr
			}
			primaryDomain = ""
		}
		domainStatus := ""
		if primaryDomain != "" {
			domainStatus = SubsiteDomainStatusActive
		}
		tenant := sub.ToTenant(primaryDomain, domainStatus)
		entry := &cachedSubsiteTenantEntry{found: true, tenant: tenant, gen: gen}
		if s.tenantCacheGen.Load() == gen {
			s.tenantByIDCache.Set(cacheKey, entry, subsiteTenantCachePositiveTTL)
		}
		return entry, nil
	})
	if err != nil {
		return nil, false
	}
	entry, ok := val.(*cachedSubsiteTenantEntry)
	if !ok || entry == nil || !entry.found || entry.tenant == nil {
		return nil, false
	}
	cp := *entry.tenant
	return &cp, true
}

// ResolveActiveBrandByUserID returns the active subsite's site name and HTTPS origin for a user
// when the user is attributed to an active subsite with an active primary domain.
func (s *SubsiteService) ResolveActiveBrandByUserID(ctx context.Context, userID int64) (siteName string, origin string, ok bool) {
	if s == nil || s.repo == nil || userID <= 0 {
		return "", "", false
	}
	cacheKey := fmt.Sprintf("ubrand:%d", userID)
	if cached, hit := s.userBrandCache.Get(cacheKey); hit {
		if entry, valid := cached.(*cachedSubsiteBrandEntry); valid && entry != nil {
			return entry.siteName, entry.origin, entry.found
		}
	}

	val, err, _ := s.sf.Do(cacheKey, func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		subsiteID, lookupErr := s.repo.GetUserSubsiteID(sfCtx, userID)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if subsiteID == nil || *subsiteID <= 0 {
			entry := &cachedSubsiteBrandEntry{found: false}
			s.userBrandCache.Set(cacheKey, entry, subsiteTenantCacheNegativeTTL)
			return entry, nil
		}
		tenant, active := s.GetActiveTenantByID(sfCtx, *subsiteID)
		if !active || tenant == nil || strings.TrimSpace(tenant.Domain) == "" {
			entry := &cachedSubsiteBrandEntry{found: false}
			s.userBrandCache.Set(cacheKey, entry, subsiteTenantCacheNegativeTTL)
			return entry, nil
		}
		entry := &cachedSubsiteBrandEntry{
			found:    true,
			siteName: strings.TrimSpace(tenant.SiteName),
			origin:   "https://" + tenant.Domain,
		}
		s.userBrandCache.Set(cacheKey, entry, subsiteTenantCachePositiveTTL)
		return entry, nil
	})
	if err != nil {
		return "", "", false
	}
	entry, valid := val.(*cachedSubsiteBrandEntry)
	if !valid || entry == nil {
		return "", "", false
	}
	return entry.siteName, entry.origin, entry.found
}

// ResolveActiveTenantByUserID returns the active subsite tenant for a user
// attributed to an active subsite (cached via GetUserSubsiteIDCached + GetActiveTenantByID).
func (s *SubsiteService) ResolveActiveTenantByUserID(ctx context.Context, userID int64) (*SubsiteTenant, bool) {
	if s == nil || s.repo == nil || userID <= 0 {
		return nil, false
	}
	subsiteID, err := s.GetUserSubsiteIDCached(ctx, userID)
	if err != nil || subsiteID == nil || *subsiteID <= 0 {
		return nil, false
	}
	return s.GetActiveTenantByID(ctx, *subsiteID)
}

// --- On-Demand TLS 4-Gate Verification ---

// CheckTLSAsk enforces the 4 security gates before Caddy On-Demand TLS may issue a cert:
//  1. Normalized lowercase ASCII/Punycode FQDN; rejects IPs, wildcards, localhost, reserved/main domains;
//  2. Domain exists in subsite_domains with status IN ('dns_verified', 'active') AND parent subsite.status == 'active';
//  3. DNS ownership verified (dns_verified_at IS NOT NULL and live TXT/CNAME matches);
//  4. Redis rate limits (per-domain per 24h AND global per minute).
func (s *SubsiteService) CheckTLSAsk(ctx context.Context, rawDomain string) error {
	if s == nil || s.repo == nil {
		return ErrSubsiteTLSAskDenied
	}

	// Gate 1: Strict domain normalization & reserved domain blocklist.
	domain, err := NormalizeSubsiteDomain(rawDomain)
	if err != nil {
		return ErrSubsiteTLSAskDenied
	}
	if s.isReservedDomain(ctx, domain) {
		return ErrSubsiteTLSAskDenied
	}

	// Gate 2: Database status check (domain dns_verified|active + parent subsite active).
	dom, err := s.repo.GetDomainByName(ctx, domain)
	if err != nil || dom == nil {
		return ErrSubsiteTLSAskDenied
	}
	if dom.Status != SubsiteDomainStatusDNSVerified && dom.Status != SubsiteDomainStatusActive {
		return ErrSubsiteTLSAskDenied
	}
	sub, err := s.repo.GetSubsiteByID(ctx, dom.SubsiteID)
	if err != nil || sub == nil || sub.Status != SubsiteStatusActive {
		return ErrSubsiteTLSAskDenied
	}

	// Gate 3: Ownership check. Managed wildcard subdomains are pre-verified by the
	// platform and re-checked against active neutral wildcard base-domain policy;
	// custom domains must still pass live DNS verification.
	if dom.DNSVerifiedAt == nil {
		return ErrSubsiteTLSAskDenied
	}
	if dom.IsWildcard() {
		if !s.isActiveWildcardDomainEligibleForTLS(ctx, dom) {
			return ErrSubsiteTLSAskDenied
		}
	} else {
		cnameTarget, _, _ := s.ResolveCnameTarget(ctx)
		_, verified, dnsErr := VerifySubsiteDomainDNS(ctx, s.dnsResolver, domain, dom.VerifyToken, cnameTarget)
		if dnsErr != nil || !verified {
			return ErrSubsiteTLSAskDenied
		}
	}

	// Gate 4 prerequisite: fail-closed if limiter is absent.
	if s.tlsRateLimiter == nil {
		return ErrSubsiteTLSAskDenied
	}
	// Gate 5 (V-13): Per-wildcard-base-domain daily cap on new (non-active) cert issuances,
	// deduplicated per domain and checked BEFORE Gate 4 so Gate-5 denials never burn Gate-4 quota.
	// Active cert renewals/rechecks and already-admitted-today domains bypass this cap.
	if !s.allowWildcardBaseNewCertTLSAsk(ctx, dom) {
		return ErrSubsiteTLSAskDenied
	}
	// Gate 4: Redis rate limits (per-domain 24h + global 1m).
	perDomainLimit, globalLimit := s.tlsRateLimits()
	allowed, rlErr := s.tlsRateLimiter.AllowTLSAsk(ctx, domain, perDomainLimit, globalLimit)
	if rlErr != nil || !allowed {
		return ErrSubsiteTLSAskDenied
	}

	return nil
}

func (s *SubsiteService) tlsRateLimits() (perDomainPerDay int, globalPerMinute int) {
	perDomainPerDay = subsiteDefaultRatePerDay
	globalPerMinute = subsiteDefaultGlobalPerMin
	if s != nil && s.cfg != nil {
		if s.cfg.Subsite.TLSCertRatePerDomainPerDay > 0 {
			perDomainPerDay = s.cfg.Subsite.TLSCertRatePerDomainPerDay
		}
		if s.cfg.Subsite.TLSCertGlobalPerMinute > 0 {
			globalPerMinute = s.cfg.Subsite.TLSCertGlobalPerMinute
		}
	}
	return perDomainPerDay, globalPerMinute
}

func (s *SubsiteService) isReservedDomain(ctx context.Context, normalizedDomain string) bool {
	if s == nil {
		return false
	}
	checkHost := func(candidate string) bool {
		candidate = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(candidate), "."))
		if candidate == "" {
			return false
		}
		if strings.HasPrefix(candidate, "*.") {
			suffix := strings.TrimPrefix(candidate, "*.")
			return normalizedDomain == suffix || strings.HasSuffix(normalizedDomain, "."+suffix)
		}
		return normalizedDomain == candidate || strings.HasSuffix(normalizedDomain, "."+candidate)
	}

	if s.cfg != nil {
		for _, reserved := range s.cfg.Subsite.ReservedDomains {
			if checkHost(reserved) {
				return true
			}
		}
		if host := extractHostFromURLString(s.cfg.Server.FrontendURL); host != "" && checkHost(host) {
			return true
		}
	}
	if cnameTarget, _, _ := s.ResolveCnameTarget(ctx); cnameTarget != "" && checkHost(cnameTarget) {
		return true
	}
	if s.settingService != nil {
		if host := extractHostFromURLString(s.settingService.GetFrontendURL(ctx)); host != "" && checkHost(host) {
			return true
		}
		if pub, err := s.settingService.GetPublicSettings(context.Background()); err == nil && pub != nil {
			if host := extractHostFromURLString(pub.APIBaseURL); host != "" && checkHost(host) {
				return true
			}
		}
	}
	return false
}

func (s *SubsiteService) isMainSiteBrandURLHost(ctx context.Context, rawURL string) bool {
	if s == nil {
		return false
	}
	host := extractHostFromURLString(rawURL)
	if host == "" {
		return false
	}
	matchHost := func(candidate string) bool {
		candidate = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(candidate), "."))
		return candidate != "" && (host == candidate || strings.HasSuffix(host, "."+candidate))
	}
	if s.cfg != nil {
		if matchHost(extractHostFromURLString(s.cfg.Server.FrontendURL)) {
			return true
		}
	}
	if s.settingService != nil {
		if matchHost(extractHostFromURLString(s.settingService.GetFrontendURL(ctx))) {
			return true
		}
		if pub, err := s.settingService.GetPublicSettings(context.Background()); err == nil && pub != nil {
			if matchHost(extractHostFromURLString(pub.APIBaseURL)) {
				return true
			}
		}
	}
	return false
}

func extractHostFromURLString(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
}

// --- User Attribution (Anti-poaching / Permanent Lock) ---

// BindUserToSubsiteIfEmpty permanently binds a newly registered user to subsiteID
// if and only if users.subsite_id is currently NULL, and syncs affiliate inviter
// to subsite.owner_user_id without ever stealing existing user attribution.
func (s *SubsiteService) BindUserToSubsiteIfEmpty(ctx context.Context, userID, subsiteID int64) (bool, error) {
	if s == nil || s.repo == nil || userID <= 0 || subsiteID <= 0 {
		return false, nil
	}
	sub, err := s.repo.GetSubsiteByID(ctx, subsiteID)
	if err != nil {
		return false, err
	}
	if sub == nil || sub.Status != SubsiteStatusActive {
		return false, ErrSubsiteInactive
	}
	// Never allow a subsite owner to self-bind as their own sub-user.
	if sub.OwnerUserID == userID {
		return false, nil
	}

	bound, err := s.repo.BindUserSubsiteIfEmpty(ctx, userID, subsiteID)
	if err != nil {
		return false, err
	}
	if bound {
		s.InvalidateUserSubsiteCache(userID)
		_ = s.repo.IncrementDailyNewUsers(ctx, subsiteID, time.Now().UTC(), 1)
		s.BindAffiliateInviterForSubsite(ctx, userID, sub.OwnerUserID)
	}
	return bound, nil
}

// InvalidateUserSubsiteCache evicts per-user subsite branding and membership caches.
func (s *SubsiteService) InvalidateUserSubsiteCache(userID int64) {
	if s == nil || userID <= 0 {
		return
	}
	if s.userBrandCache != nil {
		s.userBrandCache.Delete(fmt.Sprintf("ubrand:%d", userID))
	}
	if s.userSubsiteIDCache != nil {
		s.userSubsiteIDCache.Delete(userID)
	}
}

// BindAffiliateInviterForSubsite binds inviter_user_id = ownerUserID if the user
// does not already have an inviter (never steals existing affiliate attribution).
func (s *SubsiteService) BindAffiliateInviterForSubsite(ctx context.Context, userID, ownerUserID int64) {
	if s == nil || s.affiliateBinder == nil || userID <= 0 || ownerUserID <= 0 || userID == ownerUserID {
		return
	}
	if _, err := s.affiliateBinder.BindInviterIfEmpty(ctx, userID, ownerUserID); err != nil {
		slog.Warn("subsite affiliate inviter bind failed", "user_id", userID, "owner_user_id", ownerUserID, "error", err)
	}
}

// --- Subsite & Domain Lifecycle Operations ---

// EdgeSecretConfigured reports whether at least one SUBSITE_EDGE_SECRET
// (primary or previous) is non-empty. Never exposes any secret value.
func (s *SubsiteService) EdgeSecretConfigured() bool {
	return s != nil && s.cfg != nil && len(s.cfg.Subsite.EdgeSecrets()) > 0
}

func (s *SubsiteService) clearOwnerPriorSubsiteMembership(ctx context.Context, ownerUserID int64) error {
	if s == nil || s.repo == nil || ownerUserID <= 0 {
		return nil
	}
	if cleaner, ok := s.repo.(subsiteOwnerMembershipCleaner); ok {
		if err := cleaner.ClearUserSubsiteID(ctx, ownerUserID); err != nil {
			if errors.Is(err, ErrSubsiteOwnerInSubsiteTeam) {
				return err
			}
			slog.Warn("subsite: failed to clear prior owner subsite_id", "owner_user_id", ownerUserID, "error", err)
		} else {
			s.InvalidateUserSubsiteCache(ownerUserID)
			if s.authCacheInvalidator != nil {
				s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, ownerUserID)
			}
		}
	}
	return nil
}

func (s *SubsiteService) ApproveSubsite(ctx context.Context, subsiteID, adminUserID int64, note string) (*Subsite, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	existing, err := s.repo.GetSubsiteByID(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	if err := s.clearOwnerPriorSubsiteMembership(ctx, existing.OwnerUserID); err != nil {
		return nil, err
	}
	cleanNote := SanitizeSubsitePlainText(note, 500)
	sub, err := s.repo.UpdateSubsiteStatus(ctx, subsiteID, SubsiteStatusActive, &adminUserID, &cleanNote)
	if err != nil {
		return nil, err
	}
	// Always invalidate caches once subsite status has been persisted, even if a
	// subsequent domain-promotion step fails and needs to be retried idempotently.
	defer s.InvalidateCaches(ctx)

	// Promote any DNS-verified domains submitted before approval to active so Caddy TLS
	// and TenantContextMiddleware recognize them immediately, and ensure a primary domain exists.
	domains, err := s.repo.ListDomainsBySubsiteID(ctx, subsiteID)
	if err != nil {
		return nil, fmt.Errorf("list subsite domains on approve: %w", err)
	}
	now := time.Now().UTC()
	hasPrimaryActive := false
	var firstActiveID int64
	for _, dom := range domains {
		if dom.Status == SubsiteDomainStatusDNSVerified && dom.DNSVerifiedAt != nil {
			if dom.IsWildcard() {
				eligible, eligErr := s.checkActiveWildcardDomainEligibleForTLS(ctx, &dom)
				if eligErr != nil {
					return nil, fmt.Errorf("check wildcard domain %d eligibility on approve: %w", dom.ID, eligErr)
				}
				if !eligible {
					continue
				}
			}
			nextCertStatus := SubsiteCertStatusPendingCert
			if dom.CertStatus == SubsiteCertStatusActive {
				nextCertStatus = SubsiteCertStatusActive
			}
			if err := s.activateVerifiedDomain(ctx, dom.ID, nextCertStatus, now); err != nil {
				return nil, fmt.Errorf("promote verified domain %d on approve: %w", dom.ID, err)
			}
			dom.Status = SubsiteDomainStatusActive
		}
		if dom.Status == SubsiteDomainStatusActive {
			if firstActiveID == 0 {
				firstActiveID = dom.ID
			}
			if dom.IsPrimary {
				hasPrimaryActive = true
			}
		}
	}
	if !hasPrimaryActive && firstActiveID > 0 {
		if err := s.repo.SetPrimaryDomain(ctx, subsiteID, firstActiveID); err != nil {
			return nil, fmt.Errorf("set primary domain %d on approve: %w", firstActiveID, err)
		}
	}

	// Tx2 (independent of Tx1): merge owner's residual affiliate wallet after required domain work.
	if aff := s.AffiliateService(); aff != nil && existing.OwnerUserID > 0 {
		if _, mergeErr := aff.MergeOwnerAffiliateWallet(ctx, existing.OwnerUserID); mergeErr != nil {
			slog.Warn("subsite approve: best-effort owner affiliate wallet merge failed",
				"subsite_id", subsiteID,
				"owner_user_id", existing.OwnerUserID,
				"error", mergeErr,
			)
		}
	}
	return sub, nil
}

func (s *SubsiteService) SuspendSubsite(ctx context.Context, subsiteID, adminUserID int64, note string) (*Subsite, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	cleanNote := SanitizeSubsitePlainText(note, 500)
	sub, err := s.repo.UpdateSubsiteStatus(ctx, subsiteID, SubsiteStatusSuspended, &adminUserID, &cleanNote)
	if err != nil {
		return nil, err
	}
	s.InvalidateCaches(ctx)
	return sub, nil
}

func (s *SubsiteService) CloseSubsite(ctx context.Context, subsiteID, adminUserID int64, note string) (*Subsite, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	cleanNote := SanitizeSubsitePlainText(note, 500)
	sub, err := s.repo.UpdateSubsiteStatus(ctx, subsiteID, SubsiteStatusClosed, &adminUserID, &cleanNote)
	if err != nil {
		return nil, err
	}
	s.InvalidateCaches(ctx)
	return sub, nil
}

func (s *SubsiteService) UpdateSubsiteBranding(ctx context.Context, subsiteID int64, input SubsiteBrandUpdateInput) (*Subsite, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	sanitized := SubsiteBrandUpdateInput{}
	if input.SiteName != nil {
		v := SanitizeSubsitePlainText(*input.SiteName, 120)
		if v == "" {
			return nil, infraerrors.BadRequest("SUBSITE_NAME_REQUIRED", "site_name cannot be empty")
		}
		sanitized.SiteName = &v
	}
	if input.SiteSubtitle != nil {
		v := SanitizeSubsitePlainText(*input.SiteSubtitle, 200)
		sanitized.SiteSubtitle = &v
	}
	if input.FooterText != nil {
		v := SanitizeSubsitePlainText(*input.FooterText, 500)
		sanitized.FooterText = &v
	}
	if input.ModelPlazaDescription != nil {
		v := SanitizeSubsitePlainText(*input.ModelPlazaDescription, SubsiteMaxModelPlazaDescriptionRunes)
		sanitized.ModelPlazaDescription = &v
	}
	if input.LogoURL != nil {
		v, err := SanitizeSubsiteBrandURL(*input.LogoURL, true)
		if err != nil {
			return nil, err
		}
		if v != "" && s.isMainSiteBrandURLHost(ctx, v) {
			return nil, infraerrors.BadRequest("INVALID_BRAND_URL", "logo_url cannot reference the main platform host")
		}
		sanitized.LogoURL = &v
	}
	if input.ContactURL != nil {
		v, err := SanitizeSubsiteContactValue(*input.ContactURL)
		if err != nil {
			return nil, err
		}
		sanitized.ContactURL = &v
	}
	if input.ShowMainAnnouncements != nil {
		v := *input.ShowMainAnnouncements
		sanitized.ShowMainAnnouncements = &v
	}
	if input.ShowSelfOperatedMonitor != nil {
		v := *input.ShowSelfOperatedMonitor
		sanitized.ShowSelfOperatedMonitor = &v
	}
	if input.ShowRateChangeHints != nil {
		v := *input.ShowRateChangeHints
		sanitized.ShowRateChangeHints = &v
	}
	if input.UsageRankingPublicEnabled != nil {
		v := *input.UsageRankingPublicEnabled
		sanitized.UsageRankingPublicEnabled = &v
	}
	sub, err := s.repo.UpdateSubsiteBranding(ctx, subsiteID, sanitized)
	if err != nil {
		if !errors.Is(err, ErrSubsiteNotFound) {
			// The UPDATE may have committed before a transient post-update read-back
			// failure; flush caches defensively so no stale visibility decision survives.
			s.InvalidateCaches(ctx)
		}
		return nil, err
	}
	s.InvalidateCaches(ctx)
	return sub, nil
}

func (s *SubsiteService) AdminUpdateSubsiteConfig(ctx context.Context, subsiteID int64, input SubsiteAdminConfigUpdateInput) (*Subsite, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	if input.SiteName != nil {
		v := SanitizeSubsitePlainText(*input.SiteName, 120)
		if v == "" {
			return nil, infraerrors.BadRequest("SUBSITE_NAME_REQUIRED", "site_name cannot be empty")
		}
		input.SiteName = &v
	}
	if input.RebateMode != nil {
		m := strings.TrimSpace(*input.RebateMode)
		if m != SubsiteRebateModeSpreadOnly && m != SubsiteRebateModeHybrid {
			return nil, infraerrors.BadRequest("INVALID_REBATE_MODE", "rebate_mode must be spread_only or hybrid")
		}
		input.RebateMode = &m
	}
	if input.MainSiteAffPolicy != nil {
		policy, err := NormalizeSubsiteMainSiteAffPolicy(*input.MainSiteAffPolicy)
		if err != nil {
			return nil, err
		}
		input.MainSiteAffPolicy = &policy
	}
	// max_markup_ratio is retained for schema backward compatibility only (uncapped subsite pricing);
	// guard only against non-finite values or PostgreSQL NUMERIC(12,6) overflow (0 < v <= 999999).
	if input.MaxMarkupRatio != nil && (math.IsNaN(*input.MaxMarkupRatio) || math.IsInf(*input.MaxMarkupRatio, 0) || *input.MaxMarkupRatio <= 0 || *input.MaxMarkupRatio > 999999) {
		return nil, infraerrors.BadRequest("INVALID_MAX_MARKUP_RATIO", "max_markup_ratio must be a positive number <= 999999")
	}
	if input.CommissionFreezeDays != nil && (*input.CommissionFreezeDays < 0 || *input.CommissionFreezeDays > 365) {
		return nil, infraerrors.BadRequest("INVALID_FREEZE_DAYS", "commission_freeze_days must be between 0 and 365")
	}
	if input.DailyTransferLimit != nil && (math.IsNaN(*input.DailyTransferLimit) || math.IsInf(*input.DailyTransferLimit, 0) || *input.DailyTransferLimit < 0 || *input.DailyTransferLimit > SubsiteMaxMonetaryAmount) {
		return nil, infraerrors.BadRequest("INVALID_TRANSFER_LIMIT", "daily_transfer_limit must be between 0 and 1000000000")
	}
	if input.AdminNote != nil {
		v := SanitizeSubsitePlainText(*input.AdminNote, 500)
		input.AdminNote = &v
	}
	sub, err := s.repo.UpdateSubsiteAdminConfig(ctx, subsiteID, input)
	if err != nil {
		return nil, err
	}
	s.InvalidateCaches(ctx)
	return sub, nil
}

func (s *SubsiteService) AddDomain(ctx context.Context, subsiteID int64, rawDomain string) (*SubsiteDomain, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	domain, err := NormalizeSubsiteDomain(rawDomain)
	if err != nil {
		return nil, err
	}
	if s.isReservedDomain(ctx, domain) || s.matchesConfiguredWildcardBase(ctx, domain) {
		return nil, ErrSubsiteDomainReserved
	}
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("generate dns verify token: %w", err)
	}
	dom := &SubsiteDomain{
		SubsiteID:   subsiteID,
		Domain:      domain,
		DomainType:  SubsiteDomainTypeCustom,
		VerifyToken: "kv-" + hex.EncodeToString(tokenBytes),
		CertStatus:  SubsiteCertStatusPendingDNS,
		Status:      SubsiteDomainStatusPendingDNS,
	}
	if err := s.repo.CreateDomain(ctx, dom); err != nil {
		return nil, err
	}
	s.InvalidateCaches(ctx)
	return dom, nil
}

func (s *SubsiteService) VerifyDomainDNS(ctx context.Context, subsiteID, domainID int64) (*SubsiteDomain, string, error) {
	if s == nil || s.repo == nil {
		return nil, "", ErrServiceUnavailable
	}
	dom, err := s.repo.GetDomainByID(ctx, domainID)
	if err != nil {
		return nil, "", err
	}
	if dom == nil || dom.SubsiteID != subsiteID {
		return nil, "", ErrSubsiteDomainNotFound
	}
	if dom.Status == SubsiteDomainStatusRevoked || dom.Status == SubsiteDomainStatusDisabled {
		return nil, "", ErrSubsiteDomainNotVerified
	}
	if dom.IsWildcard() {
		if !s.isActiveWildcardDomainEligibleForTLS(ctx, dom) {
			return nil, "", ErrSubsiteDomainNotVerified
		}
		return dom, "wildcard", nil
	}
	cnameTarget, _, _ := s.ResolveCnameTarget(ctx)
	method, verified, dnsErr := VerifySubsiteDomainDNS(ctx, s.dnsResolver, dom.Domain, dom.VerifyToken, cnameTarget)
	if dnsErr != nil || !verified {
		return nil, "", ErrSubsiteDomainNotVerified
	}
	now := time.Now().UTC()
	nextStatus := dom.Status
	if nextStatus == SubsiteDomainStatusPendingDNS {
		nextStatus = SubsiteDomainStatusDNSVerified
	}
	if err := s.repo.UpdateDomainDNSVerified(ctx, dom.ID, now, nextStatus); err != nil {
		return nil, "", err
	}
	// Promote verified domains to active automatically whenever the parent subsite is active
	// (no manual admin domain approval needed after TXT ownership passes); preserve already-active
	// cert_status on re-verification. Domains on pending/suspended/closed subsites stay dns_verified
	// until the subsite itself becomes active.
	sub, subErr := s.repo.GetSubsiteByID(ctx, subsiteID)
	if subErr == nil && sub != nil && sub.Status == SubsiteStatusActive {
		currentPrimary, pErr := s.repo.GetPrimaryActiveDomain(ctx, subsiteID)
		needsPrimary := !dom.IsPrimary && (pErr != nil || currentPrimary == "")
		nextCertStatus := SubsiteCertStatusPendingCert
		if dom.CertStatus == SubsiteCertStatusActive {
			nextCertStatus = SubsiteCertStatusActive
		}
		if err := s.activateVerifiedDomain(ctx, dom.ID, nextCertStatus, now); err != nil {
			return nil, "", err
		}
		// If this is the subsite's first verified/active domain, promote it to primary.
		if needsPrimary {
			if err := s.repo.SetPrimaryDomain(ctx, subsiteID, dom.ID); err != nil {
				slog.Warn("subsite verify domain: failed to set primary domain", "subsite_id", subsiteID, "domain_id", dom.ID, "error", err)
			}
		}
	}
	s.InvalidateCaches(ctx)
	updated, err := s.repo.GetDomainByID(ctx, dom.ID)
	return updated, method, err
}

type subsiteDomainConditionalActivator interface {
	ActivateDomainIfNotDisabled(ctx context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) error
}

func (s *SubsiteService) activateVerifiedDomain(ctx context.Context, domainID int64, certStatus string, checkedAt time.Time) error {
	if activator, ok := s.repo.(subsiteDomainConditionalActivator); ok {
		return activator.ActivateDomainIfNotDisabled(ctx, domainID, certStatus, "", checkedAt)
	}
	latest, err := s.repo.GetDomainByID(ctx, domainID)
	if err != nil {
		return err
	}
	if latest == nil {
		return ErrSubsiteDomainNotFound
	}
	if latest.Status == SubsiteDomainStatusDisabled || latest.Status == SubsiteDomainStatusRevoked {
		return ErrSubsiteDomainNotVerified
	}
	return s.repo.UpdateDomainCertStatus(ctx, domainID, certStatus, "", checkedAt, SubsiteDomainStatusActive)
}

func (s *SubsiteService) SetPrimaryDomain(ctx context.Context, subsiteID, domainID int64) error {
	if s == nil || s.repo == nil {
		return ErrServiceUnavailable
	}
	dom, err := s.repo.GetDomainByID(ctx, domainID)
	if err != nil {
		return err
	}
	if dom == nil || dom.SubsiteID != subsiteID {
		return ErrSubsiteDomainNotFound
	}
	if dom.Status != SubsiteDomainStatusActive && dom.Status != SubsiteDomainStatusDNSVerified {
		return ErrSubsiteDomainNotVerified
	}
	if err := s.repo.SetPrimaryDomain(ctx, subsiteID, domainID); err != nil {
		return err
	}
	s.InvalidateCaches(ctx)
	return nil
}

type subsiteOwnerDomainDeleter interface {
	DeleteOwnerDomainAtomic(ctx context.Context, subsiteID, domainID int64) error
}

func (s *SubsiteService) DeleteDomain(ctx context.Context, subsiteID, domainID int64) error {
	if s == nil || s.repo == nil {
		return ErrServiceUnavailable
	}
	dom, err := s.repo.GetDomainByID(ctx, domainID)
	if err != nil {
		return err
	}
	if dom == nil || dom.SubsiteID != subsiteID {
		return ErrSubsiteDomainNotFound
	}
	if dom.Status == SubsiteDomainStatusDisabled || dom.Status == SubsiteDomainStatusRevoked {
		return ErrSubsiteDomainDisabledCannotDelete
	}
	// V-13: atomically reserve per-subsite delete cooldown via SetNX BEFORE deleting
	// wildcard or verified domains to prevent concurrent delete races and rapid
	// delete/re-claim ACME churn, releasing on DB error. Unverified mistyped custom
	// domains (domain_type='custom' && status='pending_dns') remain freely deletable.
	if domainRequiresDeleteCooldown(dom) {
		acquired, reservedViaRedis := s.reserveDomainDeleteCooldown(ctx, subsiteID)
		if !acquired {
			return ErrSubsiteDomainDeleteCooldown
		}
		deleted := false
		defer func() {
			if !deleted {
				s.releaseDomainDeleteCooldown(ctx, subsiteID, reservedViaRedis)
			}
		}()
		// H-5: Atomically prevent subsite owners from bypassing an admin domain ban by
		// deleting and re-adding the domain (eliminates TOCTOU with concurrent admin disable).
		if atomicDeleter, ok := s.repo.(subsiteOwnerDomainDeleter); ok {
			if err := atomicDeleter.DeleteOwnerDomainAtomic(ctx, subsiteID, domainID); err != nil {
				return err
			}
		} else {
			if err := s.repo.DeleteDomain(ctx, subsiteID, domainID); err != nil {
				return err
			}
		}
		deleted = true
		s.InvalidateCaches(ctx)
		return nil
	}
	// H-5: Atomically prevent subsite owners from bypassing an admin domain ban by
	// deleting and re-adding the domain (eliminates TOCTOU with concurrent admin disable).
	if atomicDeleter, ok := s.repo.(subsiteOwnerDomainDeleter); ok {
		if err := atomicDeleter.DeleteOwnerDomainAtomic(ctx, subsiteID, domainID); err != nil {
			return err
		}
	} else {
		if err := s.repo.DeleteDomain(ctx, subsiteID, domainID); err != nil {
			return err
		}
	}
	s.InvalidateCaches(ctx)
	return nil
}

// AdminDeleteDomain allows a platform administrator to delete any domain (including disabled/revoked).
func (s *SubsiteService) AdminDeleteDomain(ctx context.Context, subsiteID, domainID int64) error {
	if s == nil || s.repo == nil {
		return ErrServiceUnavailable
	}
	if err := s.repo.DeleteDomain(ctx, subsiteID, domainID); err != nil {
		return err
	}
	s.InvalidateCaches(ctx)
	return nil
}

func (s *SubsiteService) AdminRevokeDomain(ctx context.Context, domainID int64) error {
	if s == nil || s.repo == nil {
		return ErrServiceUnavailable
	}
	if err := s.repo.UpdateDomainStatus(ctx, domainID, SubsiteDomainStatusRevoked); err != nil {
		return err
	}
	s.InvalidateCaches(ctx)
	return nil
}

// CheckDomainCNAME performs a bounded live DNS CNAME lookup for a subsite domain
// without mutating domain status or bypassing TXT ownership verification.
func (s *SubsiteService) CheckDomainCNAME(ctx context.Context, subsiteID, domainID int64) (*SubsiteDomainCNAMECheckResult, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	dom, err := s.repo.GetDomainByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if dom == nil || dom.SubsiteID != subsiteID {
		return nil, ErrSubsiteDomainNotFound
	}
	if dom.Status == SubsiteDomainStatusDisabled || dom.Status == SubsiteDomainStatusRevoked {
		return nil, infraerrors.BadRequest("SUBSITE_DOMAIN_DISABLED", "domain is disabled")
	}
	normalizedDomain, normErr := NormalizeSubsiteDomain(dom.Domain)
	if normErr != nil {
		return nil, normErr
	}

	cnameTarget, _, _ := s.ResolveCnameTarget(ctx)
	cnameTarget = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(cnameTarget), "."))
	if cnameTarget == "" {
		return &SubsiteDomainCNAMECheckResult{
			Domain:           dom,
			Matched:          false,
			CnameTarget:      "",
			ResolvedCname:    "",
			TargetConfigured: false,
			ReasonCode:       "target_not_configured",
			Message:          "Platform CNAME target is not configured yet",
		}, nil
	}

	resolver := s.dnsResolver
	if resolver == nil {
		resolver = NewDefaultSubsiteDNSResolver()
	}

	method, resolvedCname, matched := matchSubsiteDomainRoutingTarget(ctx, resolver, normalizedDomain, cnameTarget)
	if matched {
		reasonCode := "cname_matched"
		msg := "CNAME record matches platform target"
		if method == "a_record" {
			reasonCode = "a_record_matched"
			msg = "Domain A/AAAA record matches platform edge target"
		}
		return &SubsiteDomainCNAMECheckResult{
			Domain:           dom,
			Matched:          true,
			CnameTarget:      cnameTarget,
			ResolvedCname:    resolvedCname,
			TargetConfigured: true,
			ReasonCode:       reasonCode,
			Message:          msg,
		}, nil
	}

	if resolvedCname == "" || resolvedCname == normalizedDomain {
		return &SubsiteDomainCNAMECheckResult{
			Domain:           dom,
			Matched:          false,
			CnameTarget:      cnameTarget,
			ResolvedCname:    "",
			TargetConfigured: true,
			ReasonCode:       "cname_not_detected",
			Message:          "DNS record not pointing to platform target yet; confirm CNAME/A propagation and disable CDN proxy if enabled",
		}, nil
	}

	return &SubsiteDomainCNAMECheckResult{
		Domain:           dom,
		Matched:          false,
		CnameTarget:      cnameTarget,
		ResolvedCname:    resolvedCname,
		TargetConfigured: true,
		ReasonCode:       "cname_mismatch",
		Message:          "CNAME record does not match platform target",
	}, nil
}

// CheckDomainHTTPS probes https://<domain>/health via a pooled SSRF-safe HTTP client
// and updates cert_status to active on valid TLS + 2xx/3xx reachability, or error with
// a sanitized user-facing message on failure.
func (s *SubsiteService) CheckDomainHTTPS(ctx context.Context, subsiteID, domainID int64) (*SubsiteDomainHTTPSCheckResult, error) {
	if s == nil || s.repo == nil {
		return nil, ErrServiceUnavailable
	}
	dom, err := s.repo.GetDomainByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if dom == nil || dom.SubsiteID != subsiteID {
		return nil, ErrSubsiteDomainNotFound
	}
	sub, subErr := s.repo.GetSubsiteByID(ctx, subsiteID)
	if subErr != nil {
		return nil, subErr
	}
	if dom.Status != SubsiteDomainStatusActive || sub == nil || sub.Status != SubsiteStatusActive {
		return nil, infraerrors.BadRequest("SUBSITE_DOMAIN_NOT_ACTIVE", "domain and subsite must be active before checking HTTPS")
	}

	normalizedDomain, normErr := NormalizeSubsiteDomain(dom.Domain)
	if normErr != nil {
		return nil, normErr
	}
	if s.isReservedDomain(ctx, normalizedDomain) {
		return nil, ErrSubsiteDomainReserved
	}

	probeURL := "https://" + normalizedDomain + "/health"
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	req, reqErr := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if reqErr != nil {
		return nil, ErrSubsiteDomainInvalid
	}
	req.Header.Set("User-Agent", "Sub2API-Domain-Check/1.0")

	client := s.getHTTPSProbeClient()
	resp, probeErr := client.Do(req)
	statusCode := 0
	if resp != nil {
		statusCode = resp.StatusCode
		if resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}
	}

	now := time.Now().UTC()
	// V-13: Record issued-cert marker whenever the domain was already active OR completed
	// a valid TLS handshake (even on HTTP 4xx/5xx such as 503), so transient origin errors
	// flipping cert_status to "error" can never block future Caddy renewal asks.
	if strings.EqualFold(strings.TrimSpace(dom.CertStatus), SubsiteCertStatusActive) ||
		(probeErr == nil && resp != nil && resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0) {
		s.markDomainCertIssued(ctx, normalizedDomain)
	}
	if probeErr == nil && resp != nil && resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 && resp.StatusCode >= 200 && resp.StatusCode < 400 {
		applied, updErr := s.repo.UpdateDomainCertStatusIfActive(ctx, dom.ID, SubsiteCertStatusActive, "", now)
		if updErr != nil {
			return nil, updErr
		}
		if !applied {
			return nil, infraerrors.Conflict("SUBSITE_DOMAIN_NOT_ACTIVE", "domain is no longer active")
		}
		s.InvalidateCaches(ctx)
		updated, getErr := s.repo.GetDomainByID(ctx, dom.ID)
		if getErr != nil || updated == nil {
			cp := *dom
			cp.CertStatus = SubsiteCertStatusActive
			cp.CertLastError = ""
			cp.CertCheckedAt = &now
			updated = &cp
		}
		return &SubsiteDomainHTTPSCheckResult{
			Domain:     updated,
			Reachable:  true,
			StatusCode: statusCode,
			CertStatus: SubsiteCertStatusActive,
			ReasonCode: "https_live",
			Message:    "HTTPS is active and reachable",
		}, nil
	}

	reasonCode, safeMsg := sanitizeSubsiteHTTPSProbeError(probeErr, resp)
	applied, updErr := s.repo.UpdateDomainCertStatusIfActive(ctx, dom.ID, SubsiteCertStatusError, safeMsg, now)
	if updErr != nil {
		return nil, updErr
	}
	if !applied {
		return nil, infraerrors.Conflict("SUBSITE_DOMAIN_NOT_ACTIVE", "domain is no longer active")
	}
	s.InvalidateCaches(ctx)
	updated, getErr := s.repo.GetDomainByID(ctx, dom.ID)
	if getErr != nil || updated == nil {
		cp := *dom
		cp.CertStatus = SubsiteCertStatusError
		cp.CertLastError = safeMsg
		cp.CertCheckedAt = &now
		updated = &cp
	}
	return &SubsiteDomainHTTPSCheckResult{
		Domain:     updated,
		Reachable:  false,
		StatusCode: statusCode,
		CertStatus: SubsiteCertStatusError,
		ReasonCode: reasonCode,
		Message:    safeMsg,
	}, nil
}

// ClassifySubsiteCertError maps both new and legacy persisted cert_last_error strings
// to canonical machine-readable codes (and HTTP status when code == "http_status_error").
func ClassifySubsiteCertError(raw string) (code string, status int) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", 0
	}
	lower := strings.ToLower(trimmed)
	const statusPrefix = "https endpoint returned status "
	if strings.HasPrefix(lower, statusPrefix) {
		rest := strings.TrimSpace(lower[len(statusPrefix):])
		if sp := strings.IndexByte(rest, ' '); sp > 0 {
			rest = rest[:sp]
		}
		if parsed, err := strconv.Atoi(rest); err == nil && parsed > 0 {
			return "http_status_error", parsed
		}
		return "http_status_error", 0
	}
	if strings.Contains(lower, "dns") &&
		(strings.Contains(lower, "not resolved") ||
			strings.Contains(lower, "unresolved") ||
			strings.Contains(lower, "not resolvable") ||
			strings.Contains(lower, "nxdomain") ||
			strings.Contains(lower, "no such host")) {
		return "dns_not_resolved", 0
	}
	if strings.Contains(lower, "disallowed address") {
		return "disallowed_address", 0
	}
	if strings.Contains(lower, "unsafe redirect") {
		return "unsafe_redirect", 0
	}
	if strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout") {
		return "timeout", 0
	}
	if strings.Contains(lower, "did not present a valid tls certificate") || strings.Contains(lower, "no tls cert") {
		return "no_tls_cert", 0
	}
	if strings.Contains(lower, "connection failed") {
		return "connection_failed", 0
	}
	if strings.Contains(lower, "certificate is not ready") || strings.Contains(lower, "certificate") || strings.Contains(lower, "x509") || strings.Contains(lower, "tls") {
		return "tls_cert_not_ready", 0
	}
	return "probe_failed", 0
}

func sanitizeSubsiteHTTPSProbeError(probeErr error, resp *http.Response) (string, string) {
	if probeErr != nil {
		if errors.Is(probeErr, urlvalidator.ErrOutboundDNSLookupFailed) {
			return "dns_not_resolved", "Domain DNS is not resolved yet; verify CNAME record propagation and retry"
		}
		if errors.Is(probeErr, errSubsiteHTTPSRedirectBlocked) {
			return "unsafe_redirect", "HTTPS endpoint returned a disallowed unsafe redirect"
		}
		if urlvalidator.IsOutboundTargetRejected(probeErr) {
			return "disallowed_address", "Domain resolved to a disallowed address"
		}
		var netErr net.Error
		if errors.Is(probeErr, context.DeadlineExceeded) || (errors.As(probeErr, &netErr) && netErr.Timeout()) {
			return "timeout", "HTTPS probe timed out; verify CNAME propagation and disable CDN proxy if needed"
		}
		var certInvalid x509.CertificateInvalidError
		var unknownAuth x509.UnknownAuthorityError
		var hostErr x509.HostnameError
		var recordErr tls.RecordHeaderError
		if errors.As(probeErr, &certInvalid) ||
			errors.As(probeErr, &unknownAuth) ||
			errors.As(probeErr, &hostErr) ||
			errors.As(probeErr, &recordErr) {
			return "tls_cert_not_ready", "HTTPS certificate is not ready or invalid; wait briefly and retry"
		}
		lower := strings.ToLower(probeErr.Error())
		if strings.Contains(lower, "tls") || strings.Contains(lower, "x509") || strings.Contains(lower, "certificate") {
			return "tls_cert_not_ready", "HTTPS certificate is not ready or invalid; wait briefly and retry"
		}
		return "connection_failed", "HTTPS connection failed; verify CNAME propagation and wait briefly for certificate issuance"
	}
	if resp != nil {
		if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
			return "no_tls_cert", "HTTPS connection did not present a valid TLS certificate"
		}
		if resp.StatusCode >= 400 {
			return "http_status_error", fmt.Sprintf("HTTPS endpoint returned status %d", resp.StatusCode)
		}
	}
	return "probe_failed", "HTTPS probe failed"
}
