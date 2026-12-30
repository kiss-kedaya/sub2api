package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
)

// SubsiteAdminHandler serves the Subsite Owner Console (`/api/v1/subsite-admin/*`).
type SubsiteAdminHandler struct {
	consoleSvc           *service.SubsiteConsoleService
	usageSvc             *service.UsageService
	opsSvc               *service.OpsService
	channelSvc           *service.ChannelService
	billingSvc           *service.BillingService
	pricingSvc           *service.PricingService
	channelMonitorV2Svc  *service.ChannelMonitorV2Service
	settingSvc           *service.SettingService
	scheduledTestSvc     *service.ScheduledTestService
	groupQualityCheckSvc *service.GroupQualityCheckService
	totpSvc              *service.TotpService
	userSvc              *service.UserService
}

func NewSubsiteAdminHandler(consoleSvc *service.SubsiteConsoleService) *SubsiteAdminHandler {
	return &SubsiteAdminHandler{consoleSvc: consoleSvc}
}

func (h *SubsiteAdminHandler) SetUsageService(svc *service.UsageService) {
	if h != nil {
		h.usageSvc = svc
	}
}

func (h *SubsiteAdminHandler) SetOpsService(svc *service.OpsService) {
	if h != nil {
		h.opsSvc = svc
	}
}

func (h *SubsiteAdminHandler) SetChannelDeps(
	channelSvc *service.ChannelService,
	billingSvc *service.BillingService,
	pricingSvc *service.PricingService,
) {
	if h != nil {
		h.channelSvc = channelSvc
		h.billingSvc = billingSvc
		h.pricingSvc = pricingSvc
	}
}

func (h *SubsiteAdminHandler) SetChannelMonitorV2Deps(
	channelMonitorV2Svc *service.ChannelMonitorV2Service,
	settingSvc *service.SettingService,
) {
	if h != nil {
		h.channelMonitorV2Svc = channelMonitorV2Svc
		h.settingSvc = settingSvc
	}
}

func (h *SubsiteAdminHandler) SetScheduledQualityDeps(
	scheduledTestSvc *service.ScheduledTestService,
	groupQualityCheckSvc *service.GroupQualityCheckService,
) {
	if h != nil {
		h.scheduledTestSvc = scheduledTestSvc
		h.groupQualityCheckSvc = groupQualityCheckSvc
	}
}

func (h *SubsiteAdminHandler) SetStepUpDependencies(
	totpSvc *service.TotpService,
	userSvc *service.UserService,
) {
	if h != nil {
		h.totpSvc = totpSvc
		h.userSvc = userSvc
	}
}

func (h *SubsiteAdminHandler) SettingService() *service.SettingService {
	if h == nil {
		return nil
	}
	return h.settingSvc
}

// --- DTOs matching frontend/src/api/subsiteAdmin.ts 100% ---

type subsiteProfileDTO struct {
	ID                         int64     `json:"id"`
	OwnerUserID                int64     `json:"owner_user_id"`
	Status                     string    `json:"status"`
	SiteName                   string    `json:"site_name"`
	SiteSubtitle               string    `json:"site_subtitle"`
	LogoURL                    string    `json:"logo_url"`
	ContactURL                 string    `json:"contact_url"`
	FooterText                 string    `json:"footer_text"`
	ModelPlazaDescription      string    `json:"model_plaza_description"`
	ShowMainAnnouncements      bool      `json:"show_main_announcements"`
	ShowSelfOperatedMonitor    bool      `json:"show_self_operated_monitor"`
	ShowRateChangeHints        bool      `json:"show_rate_change_hints"`
	UsageRankingPublicEnabled  bool      `json:"usage_ranking_public_enabled"`
	RebateMode                 string    `json:"rebate_mode"`
	MaxMarkupRatio             float64   `json:"max_markup_ratio"`
	CommissionFreezeDays       int       `json:"commission_freeze_days"`
	DailyTransferLimit         float64   `json:"daily_transfer_limit"`
	AllowOnlineBalanceClawback bool      `json:"allow_online_balance_clawback"`
	CreatedAt                  time.Time `json:"created_at"`
	UpdatedAt                  time.Time `json:"updated_at"`
}

type subsiteWalletDTO struct {
	FrozenCommission    float64 `json:"frozen_commission"`
	AvailableCommission float64 `json:"available_commission"`
	PendingWithdrawal   float64 `json:"pending_withdrawal"`
	TotalEarned         float64 `json:"total_earned"`
	TotalWithdrawn      float64 `json:"total_withdrawn"`
	PaidWithdrawn       float64 `json:"paid_withdrawn"`
	ClawbackDeducted    float64 `json:"clawback_deducted"`
	DebtBalance         float64 `json:"debt_balance"`
	OwnerBalance        float64 `json:"owner_balance"`
}

type subsiteOverviewStatsDTO struct {
	TotalUsers                        int64   `json:"total_users"`
	ActiveUsers                       int64   `json:"active_users"`
	TodayNewUsers                     int64   `json:"today_new_users"`
	TodayRequests                     int64   `json:"today_requests"`
	TodayTokens                       int64   `json:"today_tokens"`
	TodayBilled                       float64 `json:"today_billed"`
	TodaySpread                       float64 `json:"today_spread"`
	TodaySelfOperatedUpstreamCost     float64 `json:"today_self_operated_upstream_cost"`
	TodayEstimatedNetProfit           float64 `json:"today_estimated_net_profit"`
	TodayRecharge                     float64 `json:"today_recharge"`
	D7Requests                        int64   `json:"d7_requests"`
	D7Billed                          float64 `json:"d7_billed"`
	D7Spread                          float64 `json:"d7_spread"`
	D7SelfOperatedUpstreamCost        float64 `json:"d7_self_operated_upstream_cost"`
	D7EstimatedNetProfit              float64 `json:"d7_estimated_net_profit"`
	D7Recharge                        float64 `json:"d7_recharge"`
	D30Requests                       int64   `json:"d30_requests"`
	D30Billed                         float64 `json:"d30_billed"`
	D30Spread                         float64 `json:"d30_spread"`
	D30SelfOperatedUpstreamCost       float64 `json:"d30_self_operated_upstream_cost"`
	D30EstimatedNetProfit             float64 `json:"d30_estimated_net_profit"`
	SelfOperatedUpstreamCostAvailable bool    `json:"self_operated_upstream_cost_available"`
	D30Recharge                       float64 `json:"d30_recharge"`
}

type subsiteDailyTrendPointDTO struct {
	Date                     string  `json:"date"`
	Requests                 int64   `json:"requests"`
	Tokens                   int64   `json:"tokens"`
	BilledAmount             float64 `json:"billed_amount"`
	SpreadAmount             float64 `json:"spread_amount"`
	SelfOperatedUpstreamCost float64 `json:"self_operated_upstream_cost"`
	EstimatedNetProfit       float64 `json:"estimated_net_profit"`
	RechargeAmount           float64 `json:"recharge_amount"`
}

type subsiteOverviewDTO struct {
	Subsite             subsiteProfileDTO                           `json:"subsite"`
	Wallet              subsiteWalletDTO                            `json:"wallet"`
	Stats               subsiteOverviewStatsDTO                     `json:"stats"`
	DailyTrend          []subsiteDailyTrendPointDTO                 `json:"daily_trend"`
	PrimaryDomain       string                                      `json:"primary_domain,omitempty"`
	CnameTarget         string                                      `json:"cname_target,omitempty"`
	DomainsCount        int                                         `json:"domains_count"`
	ErroredDomainsCount int                                         `json:"errored_domains_count"`
	ActiveGroupsCount   int                                         `json:"active_groups_count"`
	OpenTicketsCount    int64                                       `json:"open_tickets_count"`
	TwoFactorEnabled    bool                                        `json:"two_factor_enabled"`
	SelfOperatedSummary *service.SubsiteSelfOperatedOverviewSummary `json:"self_operated_summary,omitempty"`
}

type subsiteBrandDTO struct {
	SiteName                  string `json:"site_name"`
	SiteSubtitle              string `json:"site_subtitle"`
	LogoURL                   string `json:"logo_url"`
	ContactURL                string `json:"contact_url"`
	FooterText                string `json:"footer_text"`
	ModelPlazaDescription     string `json:"model_plaza_description"`
	ShowMainAnnouncements     bool   `json:"show_main_announcements"`
	ShowSelfOperatedMonitor   bool   `json:"show_self_operated_monitor"`
	ShowRateChangeHints       bool   `json:"show_rate_change_hints"`
	UsageRankingPublicEnabled bool   `json:"usage_ranking_public_enabled"`
}

type subsiteDomainDTO struct {
	ID                 int64      `json:"id"`
	SubsiteID          int64      `json:"subsite_id"`
	Domain             string     `json:"domain"`
	DomainType         string     `json:"domain_type"`
	WildcardBaseDomain string     `json:"wildcard_base_domain,omitempty"`
	WildcardPrefix     string     `json:"wildcard_prefix,omitempty"`
	VerifyToken        string     `json:"verify_token"`
	TXTRecordHost      string     `json:"txt_record_host,omitempty"`
	CnameTarget        string     `json:"cname_target,omitempty"`
	DNSVerifiedAt      *time.Time `json:"dns_verified_at,omitempty"`
	CertStatus         string     `json:"cert_status"`
	CertError          *string    `json:"cert_error,omitempty"`
	CertErrorCode      string     `json:"cert_error_code,omitempty"`
	CertErrorStatus    int        `json:"cert_error_status,omitempty"`
	CertCheckedAt      *time.Time `json:"cert_checked_at,omitempty"`
	IsPrimary          bool       `json:"is_primary"`
	Status             string     `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type subsiteDomainCNAMECheckDTO struct {
	Domain           subsiteDomainDTO `json:"domain"`
	Matched          bool             `json:"matched"`
	CnameTarget      string           `json:"cname_target"`
	ResolvedCname    string           `json:"resolved_cname"`
	TargetConfigured bool             `json:"target_configured"`
	ReasonCode       string           `json:"reason_code,omitempty"`
	Message          string           `json:"message"`
}

type subsiteDomainHTTPSCheckDTO struct {
	Domain     subsiteDomainDTO `json:"domain"`
	Reachable  bool             `json:"reachable"`
	StatusCode int              `json:"status_code"`
	CertStatus string           `json:"cert_status"`
	ReasonCode string           `json:"reason_code,omitempty"`
	Message    string           `json:"message"`
}

type subsiteGroupConfigDTO struct {
	GroupID                        int64      `json:"group_id"`
	GroupName                      string     `json:"group_name"`
	GroupDescription               string     `json:"group_description"`
	Platform                       string     `json:"platform"`
	FloorRateMultiplier            float64    `json:"floor_rate_multiplier"`
	BaseFloorRateMultiplier        float64    `json:"base_floor_rate_multiplier"`
	OwnerDiscountRateMultiplier    *float64   `json:"owner_discount_rate_multiplier,omitempty"`
	MaxRateMultiplier              float64    `json:"max_rate_multiplier"`
	RateMultiplier                 float64    `json:"rate_multiplier"`
	Enabled                        bool       `json:"enabled"`
	Configured                     bool       `json:"configured"`
	DisplayName                    string     `json:"display_name"`
	Description                    string     `json:"description"`
	HideDescription                bool       `json:"hide_description"`
	SortOrder                      int        `json:"sort_order"`
	GroupAllowImageGeneration      bool       `json:"group_allow_image_generation"`
	GroupAllowBatchImageGeneration bool       `json:"group_allow_batch_image_generation"`
	GroupImageRateIndependent      bool       `json:"group_image_rate_independent"`
	GroupImageRateMultiplier       float64    `json:"group_image_rate_multiplier"`
	ImageFloorRateMultiplier       float64    `json:"image_floor_rate_multiplier"`
	GroupImagePrice1K              *float64   `json:"group_image_price_1k,omitempty"`
	GroupImagePrice2K              *float64   `json:"group_image_price_2k,omitempty"`
	GroupImagePrice4K              *float64   `json:"group_image_price_4k,omitempty"`
	AllowImageGeneration           *bool      `json:"allow_image_generation"`
	EffectiveAllowImageGeneration  bool       `json:"effective_allow_image_generation"`
	ImageRateMultiplier            *float64   `json:"image_rate_multiplier"`
	EffectiveImageRateMultiplier   float64    `json:"effective_image_rate_multiplier"`
	DisabledModels                 []string   `json:"disabled_models"`
	CCSPreferredModel              string     `json:"ccs_preferred_model"`
	UpdatedAt                      *time.Time `json:"updated_at,omitempty"`
}

type subsiteAnnouncementDTO struct {
	ID         int64      `json:"id"`
	SubsiteID  *int64     `json:"subsite_id,omitempty"`
	Title      string     `json:"title"`
	Content    string     `json:"content"`
	Status     string     `json:"status"`
	NotifyMode string     `json:"notify_mode"`
	StartsAt   *time.Time `json:"starts_at,omitempty"`
	EndsAt     *time.Time `json:"ends_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type subsiteUserFundingBreakdownDTO struct {
	OwnerTransferIn  float64 `json:"owner_transfer_in"`
	OwnerRedeemIn    float64 `json:"owner_redeem_in"`
	OwnerClawbackOut float64 `json:"owner_clawback_out"`
	OwnerNetFunded   float64 `json:"owner_net_funded"`
	UserRecharged    float64 `json:"user_recharged"`
	RefundedAmount   float64 `json:"refunded_amount,omitempty"`
	TotalFunded      float64 `json:"total_funded"`
}

type subsiteUserDTO struct {
	ID                     int64                          `json:"id"`
	Email                  string                         `json:"email"`
	Username               string                         `json:"username"`
	Status                 string                         `json:"status"`
	BalanceDisabled        bool                           `json:"balance_disabled"`
	Balance                float64                        `json:"balance"`
	BonusBalance           float64                        `json:"bonus_balance"`
	OwnerNetFunded         float64                        `json:"owner_net_funded"`
	MaxRefundableClawback  float64                        `json:"max_refundable_clawback"`
	MaxBalanceClawback     float64                        `json:"max_balance_clawback"`
	TotalSpent             float64                        `json:"total_spent"`
	TotalRecharged         float64                        `json:"total_recharged"`
	RefundedAmount         float64                        `json:"refunded_amount,omitempty"`
	FundingBreakdown       subsiteUserFundingBreakdownDTO `json:"funding_breakdown"`
	TotalRequests          int64                          `json:"total_requests"`
	AllowedGroups          []int64                        `json:"allowed_groups"`
	GroupRates             map[int64]float64              `json:"group_rates,omitempty"`
	APIKeysCount           int64                          `json:"api_keys_count"`
	Note                   string                         `json:"note"`
	LastLoginAt            *time.Time                     `json:"last_login_at,omitempty"`
	LastActiveAt           *time.Time                     `json:"last_active_at,omitempty"`
	CanSoftDelete          bool                           `json:"can_soft_delete"`
	SoftDeleteBlockReasons []string                       `json:"soft_delete_block_reasons,omitempty"`
	CreatedAt              time.Time                      `json:"created_at"`
}

type subsiteUserAPIKeyDTO struct {
	ID                   int64      `json:"id"`
	Name                 string     `json:"name"`
	KeyPrefix            string     `json:"key_prefix"`
	KeyMasked            string     `json:"key_masked"`
	Status               string     `json:"status"`
	DisableReason        string     `json:"disable_reason,omitempty"`
	DisabledAt           *time.Time `json:"disabled_at,omitempty"`
	CanRestore           bool       `json:"can_restore"`
	RestoreBlockedReason string     `json:"restore_blocked_reason,omitempty"`
	GroupID              *int64     `json:"group_id,omitempty"`
	GroupName            *string    `json:"group_name,omitempty"`
	Quota                float64    `json:"quota"`
	QuotaUsed            float64    `json:"quota_used"`
	LastUsedAt           *time.Time `json:"last_used_at,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
}

type subsiteOrderDTO struct {
	ID                        int64      `json:"id"`
	OutTradeNo                string     `json:"out_trade_no"`
	UserID                    int64      `json:"user_id"`
	UserEmail                 string     `json:"user_email"`
	UserName                  string     `json:"user_name,omitempty"`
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
}

type subsiteCommissionLedgerDTO struct {
	ID           int64      `json:"id"`
	SubsiteID    int64      `json:"subsite_id"`
	SourceType   string     `json:"source_type"`
	SourceRefID  string     `json:"source_ref_id"`
	UserID       int64      `json:"user_id"`
	UserEmail    string     `json:"user_email,omitempty"`
	GroupID      *int64     `json:"group_id,omitempty"`
	GroupName    string     `json:"group_name,omitempty"`
	BilledAmount float64    `json:"billed_amount"`
	PlatformCost float64    `json:"platform_cost"`
	SpreadAmount float64    `json:"spread_amount"`
	Status       string     `json:"status"`
	ThawAt       *time.Time `json:"thaw_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

type subsiteRedeemCodeDTO struct {
	ID           int64      `json:"id"`
	Code         string     `json:"code"`
	Value        float64    `json:"value"`
	Status       string     `json:"status"`
	UsedByUserID *int64     `json:"used_by_user_id,omitempty"`
	UsedByEmail  *string    `json:"used_by_email,omitempty"`
	UsedAt       *time.Time `json:"used_at,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	Notes        string     `json:"notes,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

type subsiteRedeemCodeLookupDTO struct {
	ID             int64      `json:"id"`
	Code           string     `json:"code"`
	Type           string     `json:"type"`
	Value          float64    `json:"value"`
	Status         string     `json:"status"`
	UsedBy         *int64     `json:"used_by,omitempty"`
	UsedByUsername *string    `json:"used_by_username,omitempty"`
	UsedByEmail    *string    `json:"used_by_email,omitempty"`
	UsedAt         *time.Time `json:"used_at,omitempty"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	Notes          string     `json:"notes,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type subsiteTicketSummaryDTO struct {
	ID          int64      `json:"id"`
	UserID      int64      `json:"user_id"`
	UserEmail   string     `json:"user_email,omitempty"`
	Subject     string     `json:"subject"`
	Status      string     `json:"status"`
	Priority    string     `json:"priority,omitempty"`
	UnreadCount int        `json:"unread_count"`
	LastReplyAt *time.Time `json:"last_reply_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type subsiteTicketMessageDTO struct {
	ID          int64                     `json:"id"`
	SenderID    int64                     `json:"sender_id"`
	SenderRole  string                    `json:"sender_role"`
	SenderName  string                    `json:"sender_name,omitempty"`
	Content     string                    `json:"content"`
	ImageOnly   bool                      `json:"image_only,omitempty"`
	Attachments []ticket.TicketAttachment `json:"attachments,omitempty"`
	CreatedAt   time.Time                 `json:"created_at"`
}

type subsiteTicketDetailDTO struct {
	subsiteTicketSummaryDTO
	Messages []subsiteTicketMessageDTO `json:"messages"`
}

type subsiteAuditLogDTO struct {
	ID          int64     `json:"id"`
	SubsiteID   int64     `json:"subsite_id"`
	ActorUserID int64     `json:"actor_user_id"`
	ActorEmail  string    `json:"actor_email,omitempty"`
	Action      string    `json:"action"`
	TargetType  string    `json:"target_type"`
	TargetID    string    `json:"target_id"`
	DetailJSON  any       `json:"detail_json,omitempty"`
	IP          string    `json:"ip"`
	CreatedAt   time.Time `json:"created_at"`
}

// --- Converters ---

func mapSubsiteDomainStatusToDTO(dbStatus string) string {
	switch strings.TrimSpace(dbStatus) {
	case service.SubsiteDomainStatusPendingDNS:
		return "pending"
	case service.SubsiteDomainStatusRevoked:
		return "disabled"
	default:
		return dbStatus
	}
}

func toSubsiteDomainDTO(d service.SubsiteDomain, cnameTarget string) subsiteDomainDTO {
	var certErr *string
	certErrCode, certErrStatus := service.ClassifySubsiteCertError(d.CertLastError)
	if strings.TrimSpace(d.CertLastError) != "" {
		v := d.CertLastError
		certErr = &v
	}
	txtRecordHost := "_kedaya-verify." + d.Domain
	if d.IsWildcard() {
		txtRecordHost = ""
	}
	return subsiteDomainDTO{
		ID:                 d.ID,
		SubsiteID:          d.SubsiteID,
		Domain:             d.Domain,
		DomainType:         d.EffectiveDomainType(),
		WildcardBaseDomain: d.WildcardBaseDomain,
		WildcardPrefix:     d.WildcardPrefix,
		VerifyToken:        d.VerifyToken,
		TXTRecordHost:      txtRecordHost,
		CnameTarget:        cnameTarget,
		DNSVerifiedAt:      d.DNSVerifiedAt,
		CertStatus:         d.CertStatus,
		CertError:          certErr,
		CertErrorCode:      certErrCode,
		CertErrorStatus:    certErrStatus,
		CertCheckedAt:      d.CertCheckedAt,
		IsPrimary:          d.IsPrimary,
		Status:             mapSubsiteDomainStatusToDTO(d.Status),
		CreatedAt:          d.CreatedAt,
		UpdatedAt:          d.UpdatedAt,
	}
}

func toSubsiteProfileDTO(s *service.Subsite) subsiteProfileDTO {
	return subsiteProfileDTO{
		ID:                         s.ID,
		OwnerUserID:                s.OwnerUserID,
		Status:                     s.Status,
		SiteName:                   s.SiteName,
		SiteSubtitle:               s.SiteSubtitle,
		LogoURL:                    s.LogoURL,
		ContactURL:                 s.ContactURL,
		FooterText:                 s.FooterText,
		ModelPlazaDescription:      s.ModelPlazaDescription,
		ShowMainAnnouncements:      s.ShowMainAnnouncements,
		ShowSelfOperatedMonitor:    s.ShowSelfOperatedMonitor,
		ShowRateChangeHints:        s.ShouldShowRateChangeHints(),
		UsageRankingPublicEnabled:  s.UsageRankingPublicEnabled,
		RebateMode:                 s.RebateMode,
		MaxMarkupRatio:             s.MaxMarkupRatio,
		CommissionFreezeDays:       s.CommissionFreezeDays,
		DailyTransferLimit:         s.DailyTransferLimit,
		AllowOnlineBalanceClawback: s.AllowOnlineBalanceClawback,
		CreatedAt:                  s.CreatedAt,
		UpdatedAt:                  s.UpdatedAt,
	}
}

func toSubsiteGroupConfigDTO(v service.SubsiteOwnerGroupView) subsiteGroupConfigDTO {
	disabledModels := v.DisabledModels
	if disabledModels == nil {
		disabledModels = []string{}
	}
	return subsiteGroupConfigDTO{
		GroupID:                        v.GroupID,
		GroupName:                      v.GroupName,
		GroupDescription:               v.GroupDescription,
		Platform:                       v.Platform,
		FloorRateMultiplier:            v.FloorRateMultiplier,
		BaseFloorRateMultiplier:        v.BaseFloorRateMultiplier,
		OwnerDiscountRateMultiplier:    v.OwnerDiscountRateMultiplier,
		MaxRateMultiplier:              v.MaxRateMultiplier,
		RateMultiplier:                 v.RateMultiplier,
		Enabled:                        v.Enabled,
		Configured:                     v.Configured,
		DisplayName:                    v.DisplayName,
		Description:                    v.Description,
		HideDescription:                v.HideDescription,
		SortOrder:                      v.SortOrder,
		GroupAllowImageGeneration:      v.GroupAllowImageGeneration,
		GroupAllowBatchImageGeneration: v.GroupAllowBatchImageGeneration,
		GroupImageRateIndependent:      v.GroupImageRateIndependent,
		GroupImageRateMultiplier:       v.GroupImageRateMultiplier,
		ImageFloorRateMultiplier:       v.ImageFloorRateMultiplier,
		GroupImagePrice1K:              v.GroupImagePrice1K,
		GroupImagePrice2K:              v.GroupImagePrice2K,
		GroupImagePrice4K:              v.GroupImagePrice4K,
		AllowImageGeneration:           v.AllowImageGeneration,
		EffectiveAllowImageGeneration:  v.EffectiveAllowImageGeneration,
		ImageRateMultiplier:            v.ImageRateMultiplier,
		EffectiveImageRateMultiplier:   v.EffectiveImageRateMultiplier,
		DisabledModels:                 disabledModels,
		CCSPreferredModel:              v.CCSPreferredModel,
		UpdatedAt:                      v.UpdatedAt,
	}
}

func toSubsiteAnnouncementDTO(a announcement.Announcement) subsiteAnnouncementDTO {
	return subsiteAnnouncementDTO{
		ID:         a.ID,
		SubsiteID:  a.SubsiteID,
		Title:      a.Title,
		Content:    a.Content,
		Status:     a.Status,
		NotifyMode: a.NotifyMode,
		StartsAt:   a.StartsAt,
		EndsAt:     a.EndsAt,
		CreatedAt:  a.CreatedAt,
		UpdatedAt:  a.UpdatedAt,
	}
}

func toSubsiteUserDTO(u service.SubsiteUserSummary) subsiteUserDTO {
	var allowed []int64
	if u.RestrictPublicGroups {
		if u.AllowedGroups == nil {
			allowed = []int64{}
		} else {
			allowed = u.AllowedGroups
		}
	}
	return subsiteUserDTO{
		ID:                    u.ID,
		Email:                 u.Email,
		Username:              u.Username,
		Status:                u.Status,
		BalanceDisabled:       u.BalanceDisabled,
		Balance:               u.Balance,
		BonusBalance:          u.BonusBalance,
		OwnerNetFunded:        u.OwnerNetFunded,
		MaxRefundableClawback: u.MaxRefundableClawback,
		MaxBalanceClawback:    u.MaxBalanceClawback,
		TotalSpent:            u.TotalSpent,
		TotalRecharged:        u.TotalRecharged,
		RefundedAmount:        u.RefundedAmount,
		FundingBreakdown: subsiteUserFundingBreakdownDTO{
			OwnerTransferIn:  u.FundingBreakdown.OwnerTransferIn,
			OwnerRedeemIn:    u.FundingBreakdown.OwnerRedeemIn,
			OwnerClawbackOut: u.FundingBreakdown.OwnerClawbackOut,
			OwnerNetFunded:   u.FundingBreakdown.OwnerNetFunded,
			UserRecharged:    u.FundingBreakdown.UserRecharged,
			RefundedAmount:   u.FundingBreakdown.RefundedAmount,
			TotalFunded:      u.FundingBreakdown.TotalFunded,
		},
		TotalRequests:          u.TotalRequests,
		AllowedGroups:          allowed,
		GroupRates:             u.GroupRates,
		APIKeysCount:           u.APIKeysCount,
		Note:                   u.Note,
		LastLoginAt:            u.LastLoginAt,
		LastActiveAt:           u.LastActiveAt,
		CanSoftDelete:          u.CanSoftDelete,
		SoftDeleteBlockReasons: u.SoftDeleteBlockReasons,
		CreatedAt:              u.CreatedAt,
	}
}

func toSubsiteRedeemCodeDTO(r service.SubsiteRedeemCodeSummary) subsiteRedeemCodeDTO {
	code := strings.TrimSpace(r.CodePrefix)
	if code == "" {
		code = "****"
	} else if !strings.Contains(code, "*") {
		code += "****"
	}
	var usedEmail *string
	if strings.TrimSpace(r.UsedByEmail) != "" {
		v := r.UsedByEmail
		usedEmail = &v
	}
	status := r.Status
	if status == service.StatusUnused && r.ExpiresAt != nil && r.ExpiresAt.Before(time.Now().UTC()) {
		status = "expired"
	}
	return subsiteRedeemCodeDTO{
		ID:           r.ID,
		Code:         code,
		Value:        r.Value,
		Status:       status,
		UsedByUserID: r.UsedBy,
		UsedByEmail:  usedEmail,
		UsedAt:       r.UsedAt,
		ExpiresAt:    r.ExpiresAt,
		Notes:        r.Notes,
		CreatedAt:    r.CreatedAt,
	}
}

func toSubsiteRedeemCodeLookupDTO(r service.SubsiteRedeemCodeSummary) subsiteRedeemCodeLookupDTO {
	code := strings.TrimSpace(r.CodePrefix)
	if code == "" {
		code = "****"
	} else if !strings.Contains(code, "*") {
		code += "****"
	}
	status := r.Status
	if status == service.StatusUnused && r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now().UTC()) {
		status = service.StatusExpired
	}
	dto := subsiteRedeemCodeLookupDTO{
		ID:        r.ID,
		Code:      code,
		Type:      r.Type,
		Value:     r.Value,
		Status:    status,
		ExpiresAt: r.ExpiresAt,
		Notes:     r.Notes,
		CreatedAt: r.CreatedAt,
	}
	if r.UsedBy != nil {
		dto.UsedBy = r.UsedBy
		if username := strings.TrimSpace(r.UsedByUsername); username != "" {
			dto.UsedByUsername = &username
		}
		if email := strings.TrimSpace(r.UsedByEmail); email != "" {
			dto.UsedByEmail = &email
		}
		dto.UsedAt = r.UsedAt
	}
	return dto
}

func mapSubsiteTicketStatusToDTO(dbStatus string) string {
	if dbStatus == "waiting_user" {
		return "pending"
	}
	return dbStatus
}

func toSubsiteTicketSummaryDTO(t ticket.Ticket) subsiteTicketSummaryDTO {
	var lastReply *time.Time
	if !t.LastMessageAt.IsZero() {
		v := t.LastMessageAt
		lastReply = &v
	}
	return subsiteTicketSummaryDTO{
		ID:          t.ID,
		UserID:      t.UserID,
		UserEmail:   t.UserEmail,
		Subject:     t.Subject,
		Status:      mapSubsiteTicketStatusToDTO(t.Status),
		Priority:    t.Priority,
		UnreadCount: int(t.UnreadCount),
		LastReplyAt: lastReply,
		CreatedAt:   t.CreatedAt,
		UpdatedAt:   t.UpdatedAt,
	}
}

func normalizeAuditDetailMap(detail map[string]any) any {
	if len(detail) == 0 {
		return nil
	}
	return detail
}

func (h *SubsiteAdminHandler) requireSubsite(c *gin.Context) (*service.Subsite, int64, bool) {
	if h == nil || h.consoleSvc == nil || h.consoleSvc.SubsiteService() == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return nil, 0, false
	}
	subsite, ok := middleware2.GetOwnedSubsiteFromContext(c)
	if !ok || subsite == nil {
		response.ErrorWithDetails(c, http.StatusForbidden, "Current account does not own a subsite", "SUBSITE_NOT_OWNER", nil)
		return nil, 0, false
	}
	subject, _ := middleware2.GetAuthSubjectFromContext(c)
	return subsite, subject.UserID, true
}

func parsePositiveInt64Param(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param(name)), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid "+name)
		return 0, false
	}
	return id, true
}

// --- 1. Overview & Brand ---

// GetOverview GET /api/v1/subsite-admin/overview
func (h *SubsiteAdminHandler) GetOverview(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	res, err := h.consoleSvc.GetOwnerOverview(c.Request.Context(), subsite, c.Query("timezone"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	trend := make([]subsiteDailyTrendPointDTO, 0, len(res.DailyTrend))
	for _, pt := range res.DailyTrend {
		trend = append(trend, subsiteDailyTrendPointDTO{
			Date:                     pt.BucketDate.UTC().Format("2006-01-02"),
			Requests:                 pt.Requests,
			Tokens:                   pt.Tokens,
			BilledAmount:             pt.BilledAmount,
			SpreadAmount:             pt.SpreadAmount,
			SelfOperatedUpstreamCost: pt.SelfOperatedUpstreamCost,
			EstimatedNetProfit:       pt.EstimatedNetProfit,
			RechargeAmount:           pt.RechargeAmount,
		})
	}
	response.Success(c, subsiteOverviewDTO{
		Subsite: toSubsiteProfileDTO(res.Subsite),
		Wallet: subsiteWalletDTO{
			FrozenCommission:    res.Wallet.FrozenCommission,
			AvailableCommission: res.Wallet.AvailableCommission,
			PendingWithdrawal:   res.Wallet.PendingWithdrawal,
			TotalEarned:         res.Wallet.TotalEarned,
			TotalWithdrawn:      res.Wallet.TotalWithdrawn,
			PaidWithdrawn:       res.Wallet.PaidWithdrawn,
			ClawbackDeducted:    res.Wallet.ClawbackDeducted,
			DebtBalance:         res.Wallet.DebtBalance,
			OwnerBalance:        res.OwnerBalance,
		},
		Stats: subsiteOverviewStatsDTO{
			TotalUsers:                        res.Summary.TotalUsers,
			ActiveUsers:                       res.Summary.ActiveUsers,
			TodayNewUsers:                     res.Summary.TodayNewUsers,
			TodayRequests:                     res.Summary.TodayRequests,
			TodayTokens:                       res.Summary.TodayTokens,
			TodayBilled:                       res.Summary.TodayBilled,
			TodaySpread:                       res.Summary.TodaySpread,
			TodaySelfOperatedUpstreamCost:     res.Summary.TodaySelfOperatedUpstreamCost,
			TodayEstimatedNetProfit:           res.Summary.TodayEstimatedNetProfit,
			TodayRecharge:                     res.Summary.TodayRecharge,
			D7Requests:                        res.Summary.Last7DaysRequests,
			D7Billed:                          res.Summary.Last7DaysBilled,
			D7Spread:                          res.Summary.Last7DaysSpread,
			D7SelfOperatedUpstreamCost:        res.Summary.Last7DaysSelfOperatedUpstreamCost,
			D7EstimatedNetProfit:              res.Summary.Last7DaysEstimatedNetProfit,
			D7Recharge:                        res.Summary.Last7DaysRecharge,
			D30Requests:                       res.Summary.Last30DaysRequests,
			D30Billed:                         res.Summary.Last30DaysBilled,
			D30Spread:                         res.Summary.Last30DaysSpread,
			D30SelfOperatedUpstreamCost:       res.Summary.Last30DaysSelfOperatedUpstreamCost,
			D30EstimatedNetProfit:             res.Summary.Last30DaysEstimatedNetProfit,
			SelfOperatedUpstreamCostAvailable: res.Summary.SelfOperatedUpstreamCostAvailable,
			D30Recharge:                       res.Summary.Last30DaysRecharge,
		},
		DailyTrend:          trend,
		PrimaryDomain:       res.PrimaryDomain,
		CnameTarget:         res.CnameTarget,
		DomainsCount:        res.DomainsCount,
		ErroredDomainsCount: res.ErroredDomainsCount,
		ActiveGroupsCount:   res.ActiveGroupsCount,
		OpenTicketsCount:    res.OpenTicketsCount,
		TwoFactorEnabled:    res.TwoFactorEnabled,
		SelfOperatedSummary: res.SelfOperatedSummary,
	})
}

// GetBrand GET /api/v1/subsite-admin/brand
func (h *SubsiteAdminHandler) GetBrand(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	response.Success(c, subsiteBrandDTO{
		SiteName:                  subsite.SiteName,
		SiteSubtitle:              subsite.SiteSubtitle,
		LogoURL:                   subsite.LogoURL,
		ContactURL:                subsite.ContactURL,
		FooterText:                subsite.FooterText,
		ModelPlazaDescription:     subsite.ModelPlazaDescription,
		ShowMainAnnouncements:     subsite.ShowMainAnnouncements,
		ShowSelfOperatedMonitor:   subsite.ShowSelfOperatedMonitor,
		ShowRateChangeHints:       subsite.ShouldShowRateChangeHints(),
		UsageRankingPublicEnabled: subsite.UsageRankingPublicEnabled,
	})
}

// UpdateBrand PUT /api/v1/subsite-admin/brand
func (h *SubsiteAdminHandler) UpdateBrand(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		SiteName                  *string `json:"site_name"`
		SiteSubtitle              *string `json:"site_subtitle"`
		LogoURL                   *string `json:"logo_url"`
		ContactURL                *string `json:"contact_url"`
		FooterText                *string `json:"footer_text"`
		ModelPlazaDescription     *string `json:"model_plaza_description"`
		ShowMainAnnouncements     *bool   `json:"show_main_announcements"`
		ShowSelfOperatedMonitor   *bool   `json:"show_self_operated_monitor"`
		ShowRateChangeHints       *bool   `json:"show_rate_change_hints"`
		UsageRankingPublicEnabled *bool   `json:"usage_ranking_public_enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.SubsiteService().UpdateSubsiteBranding(c.Request.Context(), subsite.ID, service.SubsiteBrandUpdateInput{
		SiteName:                  req.SiteName,
		SiteSubtitle:              req.SiteSubtitle,
		LogoURL:                   req.LogoURL,
		ContactURL:                req.ContactURL,
		FooterText:                req.FooterText,
		ModelPlazaDescription:     req.ModelPlazaDescription,
		ShowMainAnnouncements:     req.ShowMainAnnouncements,
		ShowSelfOperatedMonitor:   req.ShowSelfOperatedMonitor,
		ShowRateChangeHints:       req.ShowRateChangeHints,
		UsageRankingPublicEnabled: req.UsageRankingPublicEnabled,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.brand.update", "subsite", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"site_name":                    updated.SiteName,
		"show_main_announcements":      updated.ShowMainAnnouncements,
		"show_self_operated_monitor":   updated.ShowSelfOperatedMonitor,
		"show_rate_change_hints":       updated.ShouldShowRateChangeHints(),
		"usage_ranking_public_enabled": updated.UsageRankingPublicEnabled,
		"model_plaza_description_len":  len([]rune(updated.ModelPlazaDescription)),
	}, ip.GetClientIP(c))

	response.Success(c, subsiteBrandDTO{
		SiteName:                  updated.SiteName,
		SiteSubtitle:              updated.SiteSubtitle,
		LogoURL:                   updated.LogoURL,
		ContactURL:                updated.ContactURL,
		FooterText:                updated.FooterText,
		ModelPlazaDescription:     updated.ModelPlazaDescription,
		ShowMainAnnouncements:     updated.ShowMainAnnouncements,
		ShowSelfOperatedMonitor:   updated.ShowSelfOperatedMonitor,
		ShowRateChangeHints:       updated.ShouldShowRateChangeHints(),
		UsageRankingPublicEnabled: updated.UsageRankingPublicEnabled,
	})
}

// --- 2. Domains ---

// ListDomains GET /api/v1/subsite-admin/domains
func (h *SubsiteAdminHandler) ListDomains(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	domains, err := h.consoleSvc.SubsiteService().Repository().ListDomainsBySubsiteID(c.Request.Context(), subsite.ID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(c.Request.Context())
	wildcardCfg, _ := h.consoleSvc.SubsiteService().ResolveWildcardConfigStrict(c.Request.Context())
	items := make([]subsiteDomainDTO, 0, len(domains))
	wildcardUsedCount := 0
	for _, dom := range domains {
		if dom.IsWildcard() {
			wildcardUsedCount++
		}
		items = append(items, toSubsiteDomainDTO(dom, cnameTarget))
	}
	baseDomains := wildcardCfg.BaseDomains
	if baseDomains == nil {
		baseDomains = []string{}
	}
	response.Success(c, gin.H{
		"items":                    items,
		"cname_target":             cnameTarget,
		"wildcard_base_domains":    baseDomains,
		"wildcard_max_per_subsite": wildcardCfg.MaxPerSubsite,
		"wildcard_used_count":      wildcardUsedCount,
	})
}

// ClaimWildcardDomain POST /api/v1/subsite-admin/domains/wildcard
func (h *SubsiteAdminHandler) ClaimWildcardDomain(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Prefix     string `json:"prefix" binding:"required"`
		BaseDomain string `json:"base_domain"`
		IsPrimary  bool   `json:"is_primary"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	dom, err := h.consoleSvc.ClaimOwnerWildcardDomain(c.Request.Context(), subsite, req.Prefix, req.BaseDomain, req.IsPrimary)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.domain.claim_wildcard", "domain", strconv.FormatInt(dom.ID, 10), map[string]any{
		"domain":      dom.Domain,
		"prefix":      dom.WildcardPrefix,
		"base_domain": dom.WildcardBaseDomain,
		"is_primary":  dom.IsPrimary,
	}, ip.GetClientIP(c))

	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(c.Request.Context())
	response.Success(c, toSubsiteDomainDTO(*dom, cnameTarget))
}

// SetPrimaryDomain POST /api/v1/subsite-admin/domains/:id/primary
func (h *SubsiteAdminHandler) SetPrimaryDomain(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	domainID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	dom, err := h.consoleSvc.SetOwnerPrimaryDomain(c.Request.Context(), subsite, domainID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.domain.set_primary", "domain", strconv.FormatInt(domainID, 10), map[string]any{
		"domain": dom.Domain,
	}, ip.GetClientIP(c))

	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(c.Request.Context())
	response.Success(c, toSubsiteDomainDTO(*dom, cnameTarget))
}

// AddDomain POST /api/v1/subsite-admin/domains
func (h *SubsiteAdminHandler) AddDomain(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Domain    string `json:"domain" binding:"required"`
		IsPrimary bool   `json:"is_primary"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	dom, err := h.consoleSvc.AddOwnerDomain(c.Request.Context(), subsite, req.Domain, req.IsPrimary)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.domain.add", "domain", strconv.FormatInt(dom.ID, 10), map[string]any{
		"domain":     dom.Domain,
		"is_primary": dom.IsPrimary,
	}, ip.GetClientIP(c))

	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(c.Request.Context())
	response.Success(c, toSubsiteDomainDTO(*dom, cnameTarget))
}

// VerifyDomainDNS POST /api/v1/subsite-admin/domains/:id/verify-dns
func (h *SubsiteAdminHandler) VerifyDomainDNS(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	domainID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	dom, verified, reasonCode, msg, err := h.consoleSvc.VerifyOwnerDomainDNS(c.Request.Context(), subsite, domainID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.domain.verify_dns", "domain", strconv.FormatInt(domainID, 10), map[string]any{
		"domain":      dom.Domain,
		"verified":    verified,
		"reason_code": reasonCode,
	}, ip.GetClientIP(c))

	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(c.Request.Context())
	response.Success(c, gin.H{
		"domain":      toSubsiteDomainDTO(*dom, cnameTarget),
		"verified":    verified,
		"reason_code": reasonCode,
		"message":     msg,
	})
}

// CheckDomainCNAME POST /api/v1/subsite-admin/domains/:id/check-cname
func (h *SubsiteAdminHandler) CheckDomainCNAME(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	domainID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	middleware2.SkipAudit(c)
	res, err := h.consoleSvc.CheckOwnerDomainCNAME(c.Request.Context(), subsite, domainID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, subsiteDomainCNAMECheckDTO{
		Domain:           toSubsiteDomainDTO(*res.Domain, res.CnameTarget),
		Matched:          res.Matched,
		CnameTarget:      res.CnameTarget,
		ResolvedCname:    res.ResolvedCname,
		TargetConfigured: res.TargetConfigured,
		ReasonCode:       res.ReasonCode,
		Message:          res.Message,
	})
}

// CheckDomainHTTPS POST /api/v1/subsite-admin/domains/:id/check-https
func (h *SubsiteAdminHandler) CheckDomainHTTPS(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	domainID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	res, err := h.consoleSvc.CheckOwnerDomainHTTPS(c.Request.Context(), subsite, domainID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.domain.check_https", "domain", strconv.FormatInt(domainID, 10), map[string]any{
		"domain":      res.Domain.Domain,
		"reachable":   res.Reachable,
		"cert_status": res.CertStatus,
		"status_code": res.StatusCode,
		"reason_code": res.ReasonCode,
	}, ip.GetClientIP(c))
	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(c.Request.Context())
	response.Success(c, subsiteDomainHTTPSCheckDTO{
		Domain:     toSubsiteDomainDTO(*res.Domain, cnameTarget),
		Reachable:  res.Reachable,
		StatusCode: res.StatusCode,
		CertStatus: res.CertStatus,
		ReasonCode: res.ReasonCode,
		Message:    res.Message,
	})
}

// DeleteDomain DELETE /api/v1/subsite-admin/domains/:id
func (h *SubsiteAdminHandler) DeleteDomain(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	domainID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if err := h.consoleSvc.SubsiteService().DeleteDomain(c.Request.Context(), subsite.ID, domainID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.domain.delete", "domain", strconv.FormatInt(domainID, 10), nil, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "Domain deleted"})
}

// --- 3. Groups & L1 Pricing ---

// ListGroups GET /api/v1/subsite-admin/groups
func (h *SubsiteAdminHandler) ListGroups(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	views, err := h.consoleSvc.ListOwnerGroups(c.Request.Context(), subsite)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items := make([]subsiteGroupConfigDTO, 0, len(views))
	for _, v := range views {
		items = append(items, toSubsiteGroupConfigDTO(v))
	}
	autoSyncRule, ruleErr := h.consoleSvc.GetOwnerGroupAutoSyncRule(c.Request.Context(), subsite)
	if ruleErr != nil {
		autoSyncRule = service.NormalizeSubsiteGroupAutoSyncRule(subsite.GroupAutoSyncRule)
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Vary", "Authorization, Cookie")
	response.Success(c, gin.H{
		"items":            items,
		"max_markup_ratio": subsite.MaxMarkupRatio,
		"auto_sync_rule":   autoSyncRule,
	})
}

// ListGroupToggleHistory GET /api/v1/subsite-admin/groups/toggle-history
func (h *SubsiteAdminHandler) ListGroupToggleHistory(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.ListOwnerGroupToggleHistory(
		c.Request.Context(),
		subsite,
		service.SubsiteGroupToggleHistoryFilter{
			Action:           strings.TrimSpace(c.Query("action")),
			Search:           strings.TrimSpace(c.Query("search")),
			PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
		},
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Vary", "Authorization, Cookie")
	response.Paginated(c, items, total, page, pageSize)
}

// GetGroupAutoSyncRule GET /api/v1/subsite-admin/groups/auto-sync-rule
func (h *SubsiteAdminHandler) GetGroupAutoSyncRule(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	rule, err := h.consoleSvc.GetOwnerGroupAutoSyncRule(c.Request.Context(), subsite)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, rule)
}

// UpdateGroupAutoSyncRule PUT /api/v1/subsite-admin/groups/auto-sync-rule
func (h *SubsiteAdminHandler) UpdateGroupAutoSyncRule(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Enabled       bool    `json:"enabled"`
		Visibility    string  `json:"visibility"`
		PricingMode   string  `json:"pricing_mode"`
		PricingValue  float64 `json:"pricing_value"`
		ApplyExisting bool    `json:"apply_existing"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.UpdateOwnerGroupAutoSyncRule(c.Request.Context(), subsite, service.SubsiteGroupAutoSyncRuleUpdateInput{
		Enabled:       req.Enabled,
		Visibility:    req.Visibility,
		PricingMode:   req.PricingMode,
		PricingValue:  req.PricingValue,
		ApplyExisting: req.ApplyExisting,
		ActorUserID:   actorID,
		ClientIP:      ip.GetClientIP(c),
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

// ListAssignableGroups GET /api/v1/subsite-admin/assignable-groups
func (h *SubsiteAdminHandler) ListAssignableGroups(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	views, err := h.consoleSvc.ListOwnerAssignableGroups(c.Request.Context(), subsite)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Vary", "Authorization, Cookie")
	response.Success(c, gin.H{
		"items": views,
	})
}

// ListGroupModels GET /api/v1/subsite-admin/groups/:group_id/models
func (h *SubsiteAdminHandler) ListGroupModels(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "group_id")
	if !valid {
		return
	}
	models, err := h.consoleSvc.GetOwnerGroupAvailableModelsWithChannel(c.Request.Context(), subsite, groupID, h.channelSvc)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"models": models,
	})
}

// UpdateGroup PUT /api/v1/subsite-admin/groups/:group_id
func (h *SubsiteAdminHandler) UpdateGroup(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "group_id")
	if !valid {
		return
	}
	var req struct {
		Enabled              *bool                   `json:"enabled"`
		DisplayName          *string                 `json:"display_name"`
		Description          *string                 `json:"description"`
		HideDescription      *bool                   `json:"hide_description"`
		RateMultiplier       *float64                `json:"rate_multiplier"`
		AllowImageGeneration optionalNullableBool    `json:"allow_image_generation"`
		ImageRateMultiplier  optionalNullableFloat64 `json:"image_rate_multiplier"`
		DisabledModels       optionalStringSlice     `json:"disabled_models"`
		CCSPreferredModel    *string                 `json:"ccs_preferred_model"`
		SortOrder            *int                    `json:"sort_order"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	// Display-only inline update (display_name, description, hide_description, and/or ccs_preferred_model):
	// atomically update only the provided metadata columns without touching stored
	// enabled/rate_multiplier/allow_image_generation/image_rate_multiplier/disabled_models/sort_order (prevents stale overwrites).
	isDisplayOnly := (req.DisplayName != nil || req.Description != nil || req.HideDescription != nil || req.CCSPreferredModel != nil) &&
		req.RateMultiplier == nil && req.Enabled == nil && req.SortOrder == nil &&
		!req.AllowImageGeneration.Set && !req.ImageRateMultiplier.Set && !req.DisabledModels.Set
	if isDisplayOnly {
		updated, err := h.consoleSvc.UpdateOwnerGroupDisplay(c.Request.Context(), subsite, groupID, service.SubsiteOwnerGroupDisplayInput{
			DisplayName:       req.DisplayName,
			Description:       req.Description,
			HideDescription:   req.HideDescription,
			CCSPreferredModel: req.CCSPreferredModel,
		})
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		auditMeta := map[string]any{
			"display_name":        updated.DisplayName,
			"display_only":        true,
			"description_updated": req.Description != nil,
			"hide_description":    updated.HideDescription,
			"ccs_preferred_model": updated.CCSPreferredModel,
		}
		if req.DisplayName != nil && req.Description == nil && req.HideDescription == nil && req.CCSPreferredModel == nil {
			auditMeta["name_only"] = true
		}
		h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.group.update", "group", strconv.FormatInt(groupID, 10), auditMeta, ip.GetClientIP(c))
		response.Success(c, toSubsiteGroupConfigDTO(*updated))
		return
	}
	if req.RateMultiplier == nil || *req.RateMultiplier == 0 {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	var enabled bool
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	var displayName string
	if req.DisplayName != nil {
		displayName = *req.DisplayName
	}
	var sortOrder int
	if req.SortOrder != nil {
		sortOrder = *req.SortOrder
	}
	updated, err := h.consoleSvc.UpdateOwnerGroup(c.Request.Context(), subsite, groupID, service.SubsiteOwnerGroupUpdateInput{
		Enabled:                 enabled,
		DisplayName:             displayName,
		DescriptionPatch:        req.Description,
		HideDescription:         req.HideDescription,
		RateMultiplier:          *req.RateMultiplier,
		AllowImageGenerationSet: req.AllowImageGeneration.Set,
		AllowImageGeneration:    req.AllowImageGeneration.Value,
		ImageRateMultiplierSet:  req.ImageRateMultiplier.Set,
		ImageRateMultiplier:     req.ImageRateMultiplier.Value,
		DisabledModelsSet:       req.DisabledModels.Set,
		DisabledModels:          req.DisabledModels.Value,
		CCSPreferredModel:       req.CCSPreferredModel,
		SortOrder:               sortOrder,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.group.update", "group", strconv.FormatInt(groupID, 10), map[string]any{
		"enabled":                          updated.Enabled,
		"rate_multiplier":                  updated.RateMultiplier,
		"display_name":                     updated.DisplayName,
		"description_updated":              req.Description != nil,
		"hide_description":                 updated.HideDescription,
		"allow_image_generation":           updated.AllowImageGeneration,
		"effective_allow_image_generation": updated.EffectiveAllowImageGeneration,
		"image_rate_multiplier":            updated.ImageRateMultiplier,
		"disabled_models_count":            len(updated.DisabledModels),
		"ccs_preferred_model":              updated.CCSPreferredModel,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteGroupConfigDTO(*updated))
}

// BatchUpdateGroups PUT /api/v1/subsite-admin/groups/batch
func (h *SubsiteAdminHandler) BatchUpdateGroups(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Items []struct {
			GroupID              int64                   `json:"group_id" binding:"required"`
			Enabled              bool                    `json:"enabled"`
			DisplayName          string                  `json:"display_name"`
			Description          *string                 `json:"description"`
			HideDescription      *bool                   `json:"hide_description"`
			RateMultiplier       float64                 `json:"rate_multiplier" binding:"required"`
			AllowImageGeneration optionalNullableBool    `json:"allow_image_generation"`
			ImageRateMultiplier  optionalNullableFloat64 `json:"image_rate_multiplier"`
			DisabledModels       optionalStringSlice     `json:"disabled_models"`
			CCSPreferredModel    *string                 `json:"ccs_preferred_model"`
			SortOrder            int                     `json:"sort_order"`
		} `json:"items" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	inputs := make([]service.SubsiteOwnerGroupBatchUpdateItem, 0, len(req.Items))
	groupIDs := make([]int64, 0, len(req.Items))
	for _, it := range req.Items {
		inputs = append(inputs, service.SubsiteOwnerGroupBatchUpdateItem{
			GroupID:                 it.GroupID,
			Enabled:                 it.Enabled,
			DisplayName:             it.DisplayName,
			DescriptionPatch:        it.Description,
			HideDescription:         it.HideDescription,
			RateMultiplier:          it.RateMultiplier,
			AllowImageGenerationSet: it.AllowImageGeneration.Set,
			AllowImageGeneration:    it.AllowImageGeneration.Value,
			ImageRateMultiplierSet:  it.ImageRateMultiplier.Set,
			ImageRateMultiplier:     it.ImageRateMultiplier.Value,
			DisabledModelsSet:       it.DisabledModels.Set,
			DisabledModels:          it.DisabledModels.Value,
			CCSPreferredModel:       it.CCSPreferredModel,
			SortOrder:               it.SortOrder,
		})
		groupIDs = append(groupIDs, it.GroupID)
	}
	views, err := h.consoleSvc.BatchUpdateOwnerGroupsWithViews(c.Request.Context(), subsite, inputs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// Record batch audit right after persistence commits.
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.group.batch_update", "group", "batch", map[string]any{
		"updated_count": len(inputs),
		"group_ids":     groupIDs,
	}, ip.GetClientIP(c))
	items := make([]subsiteGroupConfigDTO, 0, len(views))
	for _, v := range views {
		items = append(items, toSubsiteGroupConfigDTO(v))
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Vary", "Authorization, Cookie")
	response.Success(c, gin.H{
		"items":            items,
		"updated_count":    len(inputs),
		"max_markup_ratio": subsite.MaxMarkupRatio,
	})
}

// UpdateGroupSortOrders PUT /api/v1/subsite-admin/groups/sort-order
func (h *SubsiteAdminHandler) UpdateGroupSortOrders(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Updates []struct {
			GroupID   int64 `json:"group_id" binding:"required"`
			SortOrder int   `json:"sort_order"`
		} `json:"updates" binding:"required,min=1"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updates := make([]service.SubsiteGroupSortOrderUpdate, 0, len(req.Updates))
	groupIDs := make([]int64, 0, len(req.Updates))
	for _, u := range req.Updates {
		updates = append(updates, service.SubsiteGroupSortOrderUpdate{
			GroupID:   u.GroupID,
			SortOrder: u.SortOrder,
		})
		groupIDs = append(groupIDs, u.GroupID)
	}
	updatedCount, err := h.consoleSvc.UpdateOwnerGroupSortOrders(c.Request.Context(), subsite, updates)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.group.sort_order.update", "group", "sort_order", map[string]any{
		"updated_count": updatedCount,
		"group_ids":     groupIDs,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"updated_count": updatedCount,
	})
}

// --- 4. Announcements ---

// ListAnnouncements GET /api/v1/subsite-admin/announcements
func (h *SubsiteAdminHandler) ListAnnouncements(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.ListOwnerAnnouncements(
		c.Request.Context(),
		subsite,
		pagination.PaginationParams{Page: page, PageSize: pageSize},
		c.Query("status"),
		c.Query("search"),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteAnnouncementDTO, 0, len(items))
	for _, a := range items {
		out = append(out, toSubsiteAnnouncementDTO(a))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// CreateAnnouncement POST /api/v1/subsite-admin/announcements
func (h *SubsiteAdminHandler) CreateAnnouncement(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Title      string     `json:"title" binding:"required"`
		Content    string     `json:"content" binding:"required"`
		Status     string     `json:"status"`
		NotifyMode string     `json:"notify_mode"`
		StartsAt   *time.Time `json:"starts_at"`
		EndsAt     *time.Time `json:"ends_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	created, err := h.consoleSvc.CreateOwnerAnnouncement(c.Request.Context(), subsite, actorID, &announcement.CreateAnnouncementInput{
		Title:      req.Title,
		Content:    req.Content,
		Status:     req.Status,
		NotifyMode: req.NotifyMode,
		StartsAt:   req.StartsAt,
		EndsAt:     req.EndsAt,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.announcement.create", "announcement", strconv.FormatInt(created.ID, 10), map[string]any{
		"title":  created.Title,
		"status": created.Status,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteAnnouncementDTO(*created))
}

type subsiteOptionalNullableTime struct {
	Set   bool
	Value *time.Time
}

func (o *subsiteOptionalNullableTime) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		o.Value = nil
		return nil
	}
	var t time.Time
	if err := json.Unmarshal(data, &t); err != nil {
		return err
	}
	o.Value = &t
	return nil
}

// UpdateAnnouncement PUT /api/v1/subsite-admin/announcements/:id
func (h *SubsiteAdminHandler) UpdateAnnouncement(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	annID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Title      *string                     `json:"title"`
		Content    *string                     `json:"content"`
		Status     *string                     `json:"status"`
		NotifyMode *string                     `json:"notify_mode"`
		StartsAt   subsiteOptionalNullableTime `json:"starts_at"`
		EndsAt     subsiteOptionalNullableTime `json:"ends_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	input := &announcement.UpdateAnnouncementInput{
		Title:      req.Title,
		Content:    req.Content,
		Status:     req.Status,
		NotifyMode: req.NotifyMode,
	}
	// B-1: Only overwrite starts_at / ends_at when the field is explicitly present in JSON.
	if req.StartsAt.Set {
		v := req.StartsAt.Value
		input.StartsAt = &v
	}
	if req.EndsAt.Set {
		v := req.EndsAt.Value
		input.EndsAt = &v
	}
	updated, err := h.consoleSvc.UpdateOwnerAnnouncement(c.Request.Context(), subsite, actorID, annID, input)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.announcement.update", "announcement", strconv.FormatInt(annID, 10), map[string]any{
		"title":  updated.Title,
		"status": updated.Status,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteAnnouncementDTO(*updated))
}

// DeleteAnnouncement DELETE /api/v1/subsite-admin/announcements/:id
func (h *SubsiteAdminHandler) DeleteAnnouncement(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	annID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if err := h.consoleSvc.DeleteOwnerAnnouncement(c.Request.Context(), subsite, annID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.announcement.delete", "announcement", strconv.FormatInt(annID, 10), nil, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "Announcement deleted"})
}

// --- 5. Downstream Users & L2 Rates & Assisted Security ---

// ListUsers GET /api/v1/subsite-admin/users
func (h *SubsiteAdminHandler) ListUsers(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	var balanceDisabledFilter *bool
	if rawBD := strings.TrimSpace(strings.ToLower(c.Query("balance_disabled"))); rawBD != "" {
		switch rawBD {
		case "true", "1":
			v := true
			balanceDisabledFilter = &v
		case "false", "0":
			v := false
			balanceDisabledFilter = &v
		}
	}
	excludeDisabled := false
	if rawED := strings.TrimSpace(strings.ToLower(c.Query("exclude_disabled"))); rawED == "true" || rawED == "1" {
		excludeDisabled = true
	}
	excludeUnrecharged := false
	if rawEU := strings.TrimSpace(strings.ToLower(c.Query("exclude_unrecharged"))); rawEU == "true" || rawEU == "1" {
		excludeUnrecharged = true
	}
	items, pageRes, err := h.consoleSvc.ListOwnerUsers(c.Request.Context(), subsite, service.SubsiteUserFilter{
		Search:             strings.TrimSpace(c.Query("search")),
		Status:             strings.TrimSpace(c.Query("status")),
		ExcludeDisabled:    excludeDisabled,
		ExcludeUnrecharged: excludeUnrecharged,
		BalanceDisabled:    balanceDisabledFilter,
		PaginationParams: pagination.PaginationParams{
			Page:      page,
			PageSize:  pageSize,
			SortBy:    strings.TrimSpace(c.Query("sort_by")),
			SortOrder: strings.TrimSpace(c.Query("sort_order")),
		},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteUserDTO, 0, len(items))
	for _, u := range items {
		out = append(out, toSubsiteUserDTO(u))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// CreateUser POST /api/v1/subsite-admin/users
func (h *SubsiteAdminHandler) CreateUser(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Email    string `json:"email" binding:"required"`
		Password string `json:"password" binding:"required"`
		Username string `json:"username"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	created, err := h.consoleSvc.CreateOwnerUser(c.Request.Context(), subsite, service.CreateSubsiteUserInput{
		Email:    req.Email,
		Password: req.Password,
		Username: req.Username,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// NEVER log password into audit logs.
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.create", "user", strconv.FormatInt(created.ID, 10), map[string]any{
		"email":    created.Email,
		"username": created.Username,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteUserDTO(*created))
}

// GetUser GET /api/v1/subsite-admin/users/:id
func (h *SubsiteAdminHandler) GetUser(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	u, err := h.consoleSvc.GetOwnerUser(c.Request.Context(), subsite, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toSubsiteUserDTO(*u))
}

// UpdateUserStatus PUT /api/v1/subsite-admin/users/:id/status
func (h *SubsiteAdminHandler) UpdateUserStatus(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Status string `json:"status" binding:"required"`
		Reason string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.UpdateOwnerUserStatus(c.Request.Context(), subsite, userID, req.Status)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(userID)
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.status.update", "user", strconv.FormatInt(userID, 10), map[string]any{
		"status": updated.Status,
		"reason": req.Reason,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteUserDTO(*updated))
}

// UpdateUserBalanceDisabled PUT /api/v1/subsite-admin/users/:id/balance-disabled
func (h *SubsiteAdminHandler) UpdateUserBalanceDisabled(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		BalanceDisabled *bool  `json:"balance_disabled" binding:"required"`
		Reason          string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.BalanceDisabled == nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.UpdateOwnerUserBalanceDisabled(c.Request.Context(), subsite, actorID, userID, *req.BalanceDisabled, req.Reason, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(userID)
	response.Success(c, toSubsiteUserDTO(*updated))
}

// DisableUserAndReclaim POST /api/v1/subsite-admin/users/:id/disable-and-reclaim
func (h *SubsiteAdminHandler) DisableUserAndReclaim(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req service.SubsiteDisableAndReclaimInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.DisableOwnerUserAndReclaim(c.Request.Context(), subsite, actorID, userID, req, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(userID)
	if res.OwnerRefunded > 0 || res.DebtOffset > 0 || res.RebateReversed > 0 {
		InvalidateCurrentUserCacheForUser(subsite.OwnerUserID)
	}
	for _, delta := range res.OnlineRebateBalanceDeltas {
		if delta.UserID > 0 {
			InvalidateCurrentUserCacheForUser(delta.UserID)
		}
	}
	for _, inviterID := range res.ReplayAffectedInviterIDs {
		if inviterID > 0 {
			InvalidateCurrentUserCacheForUser(inviterID)
		}
	}
	payload := gin.H{
		"user_id":              res.UserID,
		"status":               res.Status,
		"reclaim_mode":         res.ReclaimMode,
		"balance_deducted":     res.BalanceDeducted,
		"before_balance":       res.BeforeBalance,
		"after_balance":        res.AfterBalance,
		"bonus_deducted":       res.BonusDeducted,
		"before_bonus_balance": res.BeforeBonusBalance,
		"after_bonus_balance":  res.AfterBonusBalance,
		"debt_offset":          res.DebtOffset,
		"owner_refunded":       res.OwnerRefunded,
		"forfeited_amount":     res.ForfeitedAmount,
		"idempotent_replay":    res.IdempotentReplay,
	}
	if res.OnlineClawedBack > 0 {
		payload["online_clawed_back"] = res.OnlineClawedBack
	}
	if res.RebateReversed > 0 {
		payload["rebate_reversed"] = res.RebateReversed
	}
	if res.User != nil {
		payload["user"] = toSubsiteUserDTO(*res.User)
	}
	response.Success(c, payload)
}

// UpdateUserAllowedGroups PUT /api/v1/subsite-admin/users/:id/allowed-groups
func (h *SubsiteAdminHandler) UpdateUserAllowedGroups(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		AllowedGroups *[]int64 `json:"allowed_groups"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.UpdateOwnerUserAllowedGroups(c.Request.Context(), subsite, userID, req.AllowedGroups)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(userID)
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.allowed_groups.update", "user", strconv.FormatInt(userID, 10), map[string]any{
		"restricted":     req.AllowedGroups != nil,
		"allowed_groups": updated.AllowedGroups,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteUserDTO(*updated))
}

// UpdateUserNote PUT /api/v1/subsite-admin/users/:id/note
func (h *SubsiteAdminHandler) UpdateUserNote(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Note *string `json:"note" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Note == nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.UpdateOwnerUserNote(c.Request.Context(), subsite, actorID, userID, *req.Note)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.note.update", "user", strconv.FormatInt(userID, 10), map[string]any{
		"note": updated.Note,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteUserDTO(*updated))
}

// SetUserGroupRate PUT /api/v1/subsite-admin/users/:id/group-rates/:group_id
func (h *SubsiteAdminHandler) SetUserGroupRate(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "group_id")
	if !valid {
		return
	}
	var req struct {
		RateMultiplier float64 `json:"rate_multiplier" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	rate, err := h.consoleSvc.SetOwnerUserGroupRate(c.Request.Context(), subsite, userID, groupID, req.RateMultiplier)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.group_rate.set", "user", strconv.FormatInt(userID, 10), map[string]any{
		"group_id":        groupID,
		"rate_multiplier": rate.RateMultiplier,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"group_id":        rate.GroupID,
		"rate_multiplier": rate.RateMultiplier,
	})
}

// DeleteUserGroupRate DELETE /api/v1/subsite-admin/users/:id/group-rates/:group_id
func (h *SubsiteAdminHandler) DeleteUserGroupRate(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "group_id")
	if !valid {
		return
	}
	if err := h.consoleSvc.DeleteOwnerUserGroupRate(c.Request.Context(), subsite, userID, groupID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.group_rate.delete", "user", strconv.FormatInt(userID, 10), map[string]any{
		"group_id": groupID,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "User group rate deleted"})
}

// ResetUserPassword POST /api/v1/subsite-admin/users/:id/reset-password
func (h *SubsiteAdminHandler) ResetUserPassword(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Mode   string `json:"mode" binding:"required"`
		Reason string `json:"reason" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.ResetOwnerUserPassword(c.Request.Context(), subsite, userID, req.Mode, req.Reason, c.GetHeader("Accept-Language"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// NEVER log reset_url or temp_password into audit logs!
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.password.reset", "user", strconv.FormatInt(userID, 10), map[string]any{
		"mode":             strings.TrimSpace(strings.ToLower(req.Mode)),
		"reason":           req.Reason,
		"email_sent":       res.EmailSent,
		"sessions_revoked": res.SessionsRevoked,
	}, ip.GetClientIP(c))

	payload := gin.H{
		"message":          res.Message,
		"email_sent":       res.EmailSent,
		"sessions_revoked": res.SessionsRevoked,
	}
	response.Success(c, payload)
}

// ListUserAPIKeys GET /api/v1/subsite-admin/users/:id/api-keys
func (h *SubsiteAdminHandler) ListUserAPIKeys(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	keys, err := h.consoleSvc.ListOwnerUserAPIKeys(c.Request.Context(), subsite, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items := make([]subsiteUserAPIKeyDTO, 0, len(keys))
	for i := range keys {
		k := keys[i]
		prefix := k.DisplayPrefix()
		masked := "****"
		if prefix != "" {
			masked = prefix + "****"
		}
		status := k.Status
		if status == service.StatusAPIKeyInactive {
			status = service.StatusAPIKeyDisabled
		}
		if status == service.StatusAPIKeyActive && k.IsExpired() {
			status = service.StatusAPIKeyExpired
		}
		var groupName *string
		if k.Group != nil && strings.TrimSpace(k.Group.Name) != "" {
			gn := k.Group.Name
			groupName = &gn
		}
		canRestore, restoreBlockedReason := service.CanSubsiteOwnerRestoreAPIKey(subsite.ID, &k)
		var disableReason string
		var disabledAt *time.Time
		if status == service.StatusAPIKeyDisabled {
			disableReason = k.DisableReason
			disabledAt = k.DisabledAt
		}
		items = append(items, subsiteUserAPIKeyDTO{
			ID:                   k.ID,
			Name:                 k.Name,
			KeyPrefix:            prefix,
			KeyMasked:            masked,
			Status:               status,
			DisableReason:        disableReason,
			DisabledAt:           disabledAt,
			CanRestore:           canRestore,
			RestoreBlockedReason: restoreBlockedReason,
			GroupID:              k.GroupID,
			GroupName:            groupName,
			Quota:                k.Quota,
			QuotaUsed:            k.QuotaUsed,
			LastUsedAt:           k.LastUsedAt,
			CreatedAt:            k.CreatedAt,
		})
	}
	response.Success(c, gin.H{"items": items})
}

// DisableUserAPIKey POST /api/v1/subsite-admin/users/:id/api-keys/:key_id/disable
func (h *SubsiteAdminHandler) DisableUserAPIKey(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	keyID, valid := parsePositiveInt64Param(c, "key_id")
	if !valid {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&req)
	cleanReason, err := h.consoleSvc.DisableOwnerUserAPIKeyWithReason(c.Request.Context(), subsite, userID, keyID, req.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.api_key.disable", "api_key", strconv.FormatInt(keyID, 10), map[string]any{
		"user_id": userID,
		"reason":  cleanReason,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "API key disabled"})
}

// --- 6. Orders, Commission Ledger & Wallet Transfers ---

func toSubsiteOrderDTO(o service.SubsitePaymentOrderSummary) subsiteOrderDTO {
	currency := o.Currency
	if currency == "" {
		currency = "USD"
	}
	return subsiteOrderDTO{
		ID:                        o.ID,
		OutTradeNo:                o.OutTradeNo,
		UserID:                    o.UserID,
		UserEmail:                 o.UserEmail,
		UserName:                  o.UserName,
		OrderType:                 o.OrderType,
		PaymentType:               o.PaymentType,
		Currency:                  currency,
		Amount:                    o.Amount,
		PayAmount:                 o.PayAmount,
		FeeRate:                   o.FeeRate,
		Status:                    o.Status,
		RefundAmount:              o.RefundAmount,
		SettledRefundAmount:       o.SettledRefundAmount,
		RefundDecision:            o.RefundDecision,
		RefundRejectedAt:          o.RefundRejectedAt,
		RefundRejectReason:        o.RefundRejectReason,
		ActiveRequestAuditID:      o.ActiveRequestAuditID,
		RefundReason:              o.RefundReason,
		RefundAt:                  o.RefundAt,
		ForceRefund:               o.ForceRefund,
		RefundRequestedAt:         o.RefundRequestedAt,
		RefundRequestReason:       o.RefundRequestReason,
		RefundRequestedBy:         o.RefundRequestedBy,
		PlanID:                    o.PlanID,
		SubscriptionGroupID:       o.SubscriptionGroupID,
		SubscriptionDays:          o.SubscriptionDays,
		ExpiresAt:                 o.ExpiresAt,
		PaidAt:                    o.PaidAt,
		CompletedAt:               o.CompletedAt,
		FailedAt:                  o.FailedAt,
		FailedReason:              service.SanitizeSubsiteOrderFailedReason(o.Status, o.FailedReason),
		CreatedAt:                 o.CreatedAt,
		SubsiteCommissionReversed: o.SubsiteCommissionReversed,
	}
}

// ListOrders GET /api/v1/subsite-admin/orders
func (h *SubsiteAdminHandler) ListOrders(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	var userID *int64
	if rawUID := strings.TrimSpace(c.Query("user_id")); rawUID != "" {
		parsedUID, err := strconv.ParseInt(rawUID, 10, 64)
		if err != nil || parsedUID <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid user_id", "INVALID_REQUEST", nil)
			return
		}
		userID = &parsedUID
	}
	search := strings.TrimSpace(c.Query("search"))
	if search == "" {
		search = strings.TrimSpace(c.Query("keyword"))
	}
	if searchRunes := []rune(search); len(searchRunes) > 128 {
		search = string(searchRunes[:128])
	}
	userTZ := strings.TrimSpace(c.Query("timezone"))
	var startTime, endTime *time.Time
	if raw := strings.TrimSpace(c.Query("start_date")); raw != "" {
		t, err := parseSubsiteUsageDateBoundary(raw, userTZ, false)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid start_date format", "INVALID_DATE_RANGE", nil)
			return
		}
		startTime = &t
	}
	if raw := strings.TrimSpace(c.Query("end_date")); raw != "" {
		t, err := parseSubsiteUsageDateBoundary(raw, userTZ, true)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid end_date format", "INVALID_DATE_RANGE", nil)
			return
		}
		endTime = &t
	}
	if startTime != nil && endTime != nil && !startTime.Before(*endTime) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "start_date must not be after end_date", "INVALID_DATE_RANGE", nil)
		return
	}
	rawBeforeCreatedAt := strings.TrimSpace(c.Query("before_created_at"))
	rawBeforeID := strings.TrimSpace(c.Query("before_id"))
	var beforeCreatedAt *time.Time
	var beforeID *int64
	if rawBeforeCreatedAt != "" || rawBeforeID != "" {
		if rawBeforeCreatedAt == "" || rawBeforeID == "" {
			response.ErrorWithDetails(c, http.StatusBadRequest, "before_created_at and before_id must be provided together", "INVALID_REQUEST", nil)
			return
		}
		parsedBeforeAt, err := time.Parse(time.RFC3339Nano, rawBeforeCreatedAt)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid before_created_at format", "INVALID_REQUEST", nil)
			return
		}
		parsedBeforeID, err := strconv.ParseInt(rawBeforeID, 10, 64)
		if err != nil || parsedBeforeID <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid before_id", "INVALID_REQUEST", nil)
			return
		}
		utcBeforeAt := parsedBeforeAt.UTC()
		beforeCreatedAt = &utcBeforeAt
		beforeID = &parsedBeforeID
	}

	items, pageRes, err := h.consoleSvc.ListOwnerPaymentOrders(c.Request.Context(), subsite, service.SubsiteOrderFilter{
		Status:           strings.TrimSpace(c.Query("status")),
		PaymentType:      strings.TrimSpace(c.Query("payment_type")),
		OrderType:        strings.TrimSpace(c.Query("order_type")),
		UserID:           userID,
		Search:           search,
		StartTime:        startTime,
		EndTime:          endTime,
		BeforeCreatedAt:  beforeCreatedAt,
		BeforeID:         beforeID,
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteOrderDTO, 0, len(items))
	for _, o := range items {
		out = append(out, toSubsiteOrderDTO(o))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// GetOrderDetail GET /api/v1/subsite-admin/orders/:id
func (h *SubsiteAdminHandler) GetOrderDetail(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	orderID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	detail, err := h.consoleSvc.GetOwnerPaymentOrderDetail(c.Request.Context(), subsite, orderID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"order":        toSubsiteOrderDTO(detail.Order),
		"user_balance": detail.UserBalance,
		"auditLogs":    detail.AuditLogs,
	})
}

// SubmitOrderRefundRequest POST /api/v1/subsite-admin/orders/:id/refund-request
func (h *SubsiteAdminHandler) SubmitOrderRefundRequest(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	orderID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req service.SubsiteOrderRefundRequestInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.SubmitOwnerOrderRefundRequest(c.Request.Context(), subsite, actorID, orderID, req, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if res != nil && !res.IdempotentReplay && res.Order.UserID > 0 {
		InvalidateCurrentUserCacheForUser(res.Order.UserID)
	}
	response.Success(c, gin.H{
		"order":             toSubsiteOrderDTO(res.Order),
		"idempotent_replay": res.IdempotentReplay,
	})
}

// GetUserClawbackPreview GET /api/v1/subsite-admin/users/:id/clawback-preview
func (h *SubsiteAdminHandler) GetUserClawbackPreview(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	preview, err := h.consoleSvc.GetOwnerUserClawbackPreview(c.Request.Context(), subsite, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, preview)
}

// ClawbackUserBonus POST /api/v1/subsite-admin/users/:id/bonus-clawback
func (h *SubsiteAdminHandler) ClawbackUserBonus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req service.SubsiteBonusClawbackInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.ClawbackUserBonus(c.Request.Context(), subsite, actorID, userID, req, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(userID)
	response.Success(c, res)
}

// ClawbackUserBalance POST /api/v1/subsite-admin/users/:id/balance-clawback
func (h *SubsiteAdminHandler) ClawbackUserBalance(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req service.SubsiteBalanceClawbackInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.ClawbackUserBalance(c.Request.Context(), subsite, actorID, userID, req, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(userID)
	if res.OwnerRefunded > 0 || res.DebtOffset > 0 || res.RebateReversed > 0 {
		InvalidateCurrentUserCacheForUser(subsite.OwnerUserID)
	}
	for _, delta := range res.OnlineRebateBalanceDeltas {
		if delta.UserID > 0 {
			InvalidateCurrentUserCacheForUser(delta.UserID)
		}
	}
	for _, inviterID := range res.ReplayAffectedInviterIDs {
		if inviterID > 0 {
			InvalidateCurrentUserCacheForUser(inviterID)
		}
	}
	response.Success(c, res)
}

// ListCommissionLedger GET /api/v1/subsite-admin/commission-ledger
func (h *SubsiteAdminHandler) ListCommissionLedger(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	sourceType, err := service.ValidateSubsiteCommissionLedgerSourceType(c.Query("source_type"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items, pageRes, err := h.consoleSvc.SubsiteService().Repository().ListCommissionLedger(c.Request.Context(), subsite.ID, service.SubsiteLedgerFilter{
		SourceType:       sourceType,
		Status:           strings.TrimSpace(c.Query("status")),
		Search:           strings.TrimSpace(c.Query("search")),
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteCommissionLedgerDTO, 0, len(items))
	for _, e := range items {
		var uid int64
		if e.UserID != nil {
			uid = *e.UserID
		}
		out = append(out, subsiteCommissionLedgerDTO{
			ID:           e.ID,
			SubsiteID:    e.SubsiteID,
			SourceType:   e.SourceType,
			SourceRefID:  e.SourceRefID,
			UserID:       uid,
			UserEmail:    e.UserEmail,
			GroupID:      e.GroupID,
			GroupName:    e.GroupName,
			BilledAmount: e.BilledAmount,
			PlatformCost: e.PlatformCost,
			SpreadAmount: e.SpreadAmount,
			Status:       e.Status,
			ThawAt:       e.ThawAt,
			CreatedAt:    e.CreatedAt,
		})
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// TransferCommissionToBalance POST /api/v1/subsite-admin/commission/transfer-to-balance
func (h *SubsiteAdminHandler) TransferCommissionToBalance(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Amount *float64 `json:"amount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.TransferCommissionToOwnerBalance(c.Request.Context(), subsite, req.Amount)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(subsite.OwnerUserID)
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.commission.transfer_to_balance", "wallet", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"transferred_amount":   res.TransferredAmount,
		"available_commission": res.AvailableCommission,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"transferred_amount":   res.TransferredAmount,
		"available_commission": res.AvailableCommission,
		"owner_balance":        res.OwnerBalance,
	})
}

// --- 7. Subsite Redeem Codes & Balance Transfers ---

// ListRedeemCodes GET /api/v1/subsite-admin/redeem-codes
func (h *SubsiteAdminHandler) ListRedeemCodes(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.SubsiteService().Repository().ListSubsiteRedeemCodes(c.Request.Context(), subsite.ID, service.SubsiteRedeemCodeFilter{
		Status:           strings.TrimSpace(c.Query("status")),
		Search:           strings.TrimSpace(c.Query("search")),
		ExcludeCodeType:  service.RedeemTypeSubsiteBonus,
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteRedeemCodeDTO, 0, len(items))
	for _, item := range items {
		out = append(out, toSubsiteRedeemCodeDTO(item))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// LookupRedeemCode POST /api/v1/subsite-admin/redeem-codes/lookup
// Read-only exact lookup by plaintext redeem code (sent in JSON body to keep
// credentials out of URL access logs and browser history). Enforces strict
// subsite_id isolation and returns an identical neutral not-found payload for
// missing, main-site, and cross-subsite codes (zero existence oracle).
func (h *SubsiteAdminHandler) LookupRedeemCode(c *gin.Context) {
	middleware2.SkipAudit(c)
	c.Header("Cache-Control", "no-store")
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	normalized := service.NormalizeRedeemCode(req.Code)
	if normalized == "" || len(normalized) > 128 {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid redeem code", "INVALID_REDEEM_CODE", nil)
		return
	}
	item, err := h.consoleSvc.LookupOwnerRedeemCode(c.Request.Context(), subsite, normalized)
	if err != nil {
		if errors.Is(err, service.ErrRedeemCodeNotFound) {
			response.Success(c, gin.H{
				"found":       false,
				"redeem_code": nil,
			})
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"found":       true,
		"redeem_code": toSubsiteRedeemCodeLookupDTO(*item),
	})
}

// CreateRedeemCodes POST /api/v1/subsite-admin/redeem-codes
func (h *SubsiteAdminHandler) CreateRedeemCodes(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Value         float64 `json:"value" binding:"required"`
		Count         int     `json:"count" binding:"required"`
		FundingSource string  `json:"funding_source" binding:"required"`
		Notes         string  `json:"notes"`
		ExpiresInDays int     `json:"expires_in_days"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.IssueOwnerRedeemCodes(c.Request.Context(), subsite, req.Value, req.Count, req.FundingSource, req.Notes, req.ExpiresInDays)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(subsite.OwnerUserID)
	// NEVER log plaintext redeem codes into audit logs!
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.redeem_codes.create", "redeem_code", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"count":          len(res.Codes),
		"unit_value":     req.Value,
		"total_deducted": res.TotalDeducted,
		"funding_source": res.FundingSource,
	}, ip.GetClientIP(c))

	codeDTOs := make([]subsiteRedeemCodeDTO, 0, len(res.Codes))
	now := time.Now().UTC()
	for _, rc := range res.Codes {
		createdAt := rc.CreatedAt
		if createdAt.IsZero() {
			createdAt = now
		}
		codeDTOs = append(codeDTOs, subsiteRedeemCodeDTO{
			ID:        rc.ID,
			Code:      rc.Code, // Shown ONCE on creation receipt
			Value:     rc.Value,
			Status:    rc.Status,
			ExpiresAt: rc.ExpiresAt,
			Notes:     rc.Notes,
			CreatedAt: createdAt,
		})
	}
	response.Success(c, gin.H{
		"codes":                          codeDTOs,
		"total_deducted":                 res.TotalDeducted,
		"funding_source":                 res.FundingSource,
		"remaining_owner_balance":        res.RemainingOwnerBalance,
		"remaining_available_commission": res.RemainingAvailableCommission,
	})
}

// RevokeRedeemCode POST /api/v1/subsite-admin/redeem-codes/:id/revoke
func (h *SubsiteAdminHandler) RevokeRedeemCode(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	codeID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	refunded, refundTarget, err := h.consoleSvc.RevokeOwnerRedeemCode(c.Request.Context(), subsite, codeID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(subsite.OwnerUserID)
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.redeem_codes.revoke", "redeem_code", strconv.FormatInt(codeID, 10), map[string]any{
		"refunded_amount": refunded,
		"refund_target":   refundTarget,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"message":         "Redeem code revoked",
		"refunded_amount": refunded,
	})
}

// --- 7b. Subsite Bonus Redeem Codes (Zero-Cost Isolated Wallet, R3) ---

type subsiteBonusRedeemCodeDTO struct {
	ID          int64      `json:"id"`
	CodePrefix  string     `json:"code_prefix"`
	Value       float64    `json:"value"`
	Status      string     `json:"status"`
	Notes       string     `json:"notes"`
	ExpiresAt   *time.Time `json:"expires_at"`
	UsedBy      *int64     `json:"used_by"`
	UsedByEmail *string    `json:"used_by_email,omitempty"`
	UsedAt      *time.Time `json:"used_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

func toSubsiteBonusRedeemCodeDTO(r service.SubsiteRedeemCodeSummary) subsiteBonusRedeemCodeDTO {
	var usedEmail *string
	if strings.TrimSpace(r.UsedByEmail) != "" {
		v := r.UsedByEmail
		usedEmail = &v
	}
	status := r.Status
	if status == service.StatusUnused && r.ExpiresAt != nil && r.ExpiresAt.Before(time.Now().UTC()) {
		status = "expired"
	}
	return subsiteBonusRedeemCodeDTO{
		ID:          r.ID,
		CodePrefix:  strings.TrimSpace(r.CodePrefix),
		Value:       r.Value,
		Status:      status,
		Notes:       r.Notes,
		ExpiresAt:   r.ExpiresAt,
		UsedBy:      r.UsedBy,
		UsedByEmail: usedEmail,
		UsedAt:      r.UsedAt,
		CreatedAt:   r.CreatedAt,
	}
}

// ListBonusRedeemCodes GET /api/v1/subsite-admin/bonus-redeem-codes
func (h *SubsiteAdminHandler) ListBonusRedeemCodes(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.ListOwnerBonusRedeemCodes(c.Request.Context(), subsite, service.SubsiteRedeemCodeFilter{
		Status:           strings.TrimSpace(c.Query("status")),
		Search:           strings.TrimSpace(c.Query("search")),
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteBonusRedeemCodeDTO, 0, len(items))
	for _, item := range items {
		out = append(out, toSubsiteBonusRedeemCodeDTO(item))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// CreateBonusRedeemCodes POST /api/v1/subsite-admin/bonus-redeem-codes
func (h *SubsiteAdminHandler) CreateBonusRedeemCodes(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Value     float64    `json:"value" binding:"required"`
		Count     int        `json:"count" binding:"required"`
		Notes     string     `json:"notes"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.IssueOwnerBonusRedeemCodes(c.Request.Context(), subsite, req.Value, req.Count, req.Notes, req.ExpiresAt)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// NEVER log plaintext redeem codes into audit logs!
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.bonus_redeem_codes.create", "redeem_code", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"count":      res.Count,
		"unit_value": res.Value,
	}, ip.GetClientIP(c))

	plainCodes := make([]string, 0, len(res.Codes))
	for _, rc := range res.Codes {
		plainCodes = append(plainCodes, rc.Code)
	}
	response.Success(c, gin.H{
		"codes": plainCodes,
		"count": res.Count,
		"value": res.Value,
	})
}

// RevokeBonusRedeemCode POST /api/v1/subsite-admin/bonus-redeem-codes/:id/revoke
func (h *SubsiteAdminHandler) RevokeBonusRedeemCode(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	codeID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	summary, err := h.consoleSvc.RevokeOwnerBonusRedeemCode(c.Request.Context(), subsite, codeID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.bonus_redeem_codes.revoke", "redeem_code", strconv.FormatInt(codeID, 10), map[string]any{
		"status": summary.Status,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"code": toSubsiteBonusRedeemCodeDTO(*summary),
	})
}

// CreateBalanceTransfer POST /api/v1/subsite-admin/balance-transfers
func (h *SubsiteAdminHandler) CreateBalanceTransfer(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		UserID        int64   `json:"user_id"`
		Email         string  `json:"email"`
		Amount        float64 `json:"amount" binding:"required"`
		FundingSource string  `json:"funding_source" binding:"required"`
		Notes         string  `json:"notes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	targetUserID, targetEmail, err := h.consoleSvc.ResolveOwnerTransferTargetUser(c.Request.Context(), subsite, req.UserID, req.Email)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	res, err := h.consoleSvc.TransferOwnerToSubUser(c.Request.Context(), subsite, targetUserID, req.Amount, req.FundingSource, req.Notes)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	InvalidateCurrentUserCacheForUser(res.UserID)
	InvalidateCurrentUserCacheForUser(subsite.OwnerUserID)
	userEmail := strings.TrimSpace(res.UserEmail)
	if userEmail == "" {
		userEmail = targetEmail
	}
	auditDetails := map[string]any{
		"amount":         res.Amount,
		"funding_source": strings.TrimSpace(strings.ToLower(req.FundingSource)),
		"notes":          req.Notes,
	}
	if userEmail != "" {
		auditDetails["user_email"] = userEmail
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.balance.transfer", "user", strconv.FormatInt(res.UserID, 10), auditDetails, ip.GetClientIP(c))
	resp := gin.H{
		"transfer_id":                res.TransferID,
		"user_id":                    res.UserID,
		"amount":                     res.Amount,
		"user_balance_after":         res.UserBalanceAfter,
		"owner_balance_after":        res.OwnerBalanceAfter,
		"available_commission_after": res.AvailableCommissionAfter,
	}
	if userEmail != "" {
		resp["user_email"] = userEmail
	}
	response.Success(c, resp)
}

// --- 8. Tickets ---

// ListTickets GET /api/v1/subsite-admin/tickets
func (h *SubsiteAdminHandler) ListTickets(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	statusFilter := strings.TrimSpace(c.Query("status"))
	if statusFilter == "pending" {
		statusFilter = "waiting_user"
	}
	tickets, total, err := h.consoleSvc.SubsiteService().Repository().ListSubsiteTickets(c.Request.Context(), subsite.ID, ticket.TicketFilter{
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
		Status:           statusFilter,
		Search:           strings.TrimSpace(c.Query("search")),
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteTicketSummaryDTO, 0, len(tickets))
	for _, t := range tickets {
		out = append(out, toSubsiteTicketSummaryDTO(t))
	}
	response.Paginated(c, out, total, page, pageSize)
}

// GetTicketSettings GET /api/v1/subsite-admin/tickets/settings
func (h *SubsiteAdminHandler) GetTicketSettings(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	settings, err := h.consoleSvc.GetOwnerTicketSettings(c.Request.Context(), subsite)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, settings)
}

// UpdateTicketSettings PUT /api/v1/subsite-admin/tickets/settings
func (h *SubsiteAdminHandler) UpdateTicketSettings(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req ticket.SubsiteTicketSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.UpdateOwnerTicketSettings(c.Request.Context(), subsite, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.ticket.settings_update", "subsite", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"min_balance":           updated.MinBalance,
		"daily_limit":           updated.DailyLimit,
		"effective_min_balance": updated.EffectiveMinBalance,
		"effective_daily_limit": updated.EffectiveDailyLimit,
	}, ip.GetClientIP(c))
	response.Success(c, updated)
}

// CreateTicket POST /api/v1/subsite-admin/tickets
func (h *SubsiteAdminHandler) CreateTicket(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Subject       string  `json:"subject" binding:"required"`
		Content       string  `json:"content"`
		Priority      string  `json:"priority"`
		AttachmentIDs []int64 `json:"attachment_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	detail, err := h.consoleSvc.CreateOwnerTicketWithAttachments(c.Request.Context(), subsite, req.Subject, req.Content, req.Priority, req.AttachmentIDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.ticket.create", "ticket", strconv.FormatInt(detail.Ticket.ID, 10), map[string]any{
		"subject":           detail.Ticket.Subject,
		"priority":          detail.Ticket.Priority,
		"attachments_count": len(req.AttachmentIDs),
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteTicketDetailDTO(detail))
}

// UploadTicketAttachment POST /api/v1/subsite-admin/tickets/attachments
func (h *SubsiteAdminHandler) UploadTicketAttachment(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, ticket.TicketMaxAttachmentBytes+(1<<20))
	if err := c.Request.ParseMultipartForm(ticket.TicketMaxAttachmentBytes + (256 << 10)); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			_ = response.ErrorFrom(c, ticket.ErrTicketAttachmentTooLarge)
			return
		}
		response.BadRequest(c, "invalid multipart image upload")
		return
	}
	if c.Request.MultipartForm != nil {
		defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
	}
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		response.BadRequest(c, "missing image file")
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, ticket.TicketMaxAttachmentBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			_ = response.ErrorFrom(c, ticket.ErrTicketAttachmentTooLarge)
			return
		}
		response.BadRequest(c, "failed to read image file")
		return
	}
	if len(data) > ticket.TicketMaxAttachmentBytes {
		_ = response.ErrorFrom(c, ticket.ErrTicketAttachmentTooLarge)
		return
	}
	att, err := h.consoleSvc.UploadOwnerTicketAttachment(c.Request.Context(), subsite, ticket.UploadTicketAttachmentInput{
		FileName: header.Filename,
		Data:     data,
	})
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, att)
}

// DeletePendingTicketAttachment DELETE /api/v1/subsite-admin/tickets/attachments/:attachmentId
func (h *SubsiteAdminHandler) DeletePendingTicketAttachment(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	attachmentID, valid := parsePositiveInt64Param(c, "attachmentId")
	if !valid {
		return
	}
	if response.ErrorFrom(c, h.consoleSvc.DeletePendingOwnerTicketAttachment(c.Request.Context(), subsite, attachmentID)) {
		return
	}
	response.Success(c, gin.H{"message": "ok"})
}

// GetTicketAttachment GET /api/v1/subsite-admin/tickets/:id/attachments/:attachmentId
func (h *SubsiteAdminHandler) GetTicketAttachment(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	ticketID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	attachmentID, valid := parsePositiveInt64Param(c, "attachmentId")
	if !valid {
		return
	}
	att, err := h.consoleSvc.GetOwnerTicketAttachment(c.Request.Context(), subsite, ticketID, attachmentID)
	if response.ErrorFrom(c, err) {
		return
	}
	if !ticket.IsAllowedTicketImageContentType(att.ContentType) {
		_ = response.ErrorFrom(c, ticket.ErrTicketAttachmentNotFound)
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization, Cookie")
	c.Header("Content-Disposition", "inline")
	c.Data(http.StatusOK, att.ContentType, att.Data)
}

// GetTicket GET /api/v1/subsite-admin/tickets/:id
func (h *SubsiteAdminHandler) GetTicket(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	ticketID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	detail, err := h.consoleSvc.SubsiteService().Repository().GetSubsiteTicketDetail(c.Request.Context(), subsite.ID, subsite.OwnerUserID, ticketID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toSubsiteTicketDetailDTO(detail))
}

// ReplyTicket POST /api/v1/subsite-admin/tickets/:id/reply
func (h *SubsiteAdminHandler) ReplyTicket(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	ticketID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Content       string  `json:"content"`
		AttachmentIDs []int64 `json:"attachment_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	msg, err := h.consoleSvc.ReplyOwnerTicketWithAttachments(c.Request.Context(), subsite, ticketID, req.Content, req.AttachmentIDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.ticket.reply", "ticket", strconv.FormatInt(ticketID, 10), map[string]any{
		"attachments_count": len(req.AttachmentIDs),
	}, ip.GetClientIP(c))
	response.Success(c, subsiteTicketMessageDTO{
		ID:          msg.ID,
		SenderID:    msg.SenderID,
		SenderRole:  msg.SenderRole,
		SenderName:  msg.SenderName,
		Content:     msg.Content,
		ImageOnly:   msg.ImageOnly,
		Attachments: msg.Attachments,
		CreatedAt:   msg.CreatedAt,
	})
}

// UpdateTicketStatus PUT /api/v1/subsite-admin/tickets/:id/status
func (h *SubsiteAdminHandler) UpdateTicketStatus(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	ticketID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Status string `json:"status" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.UpdateOwnerTicketStatus(c.Request.Context(), subsite, ticketID, req.Status)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.ticket.status.update", "ticket", strconv.FormatInt(ticketID, 10), map[string]any{
		"status": updated.Status,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteTicketSummaryDTO(*updated))
}

func toSubsiteTicketDetailDTO(d *service.SubsiteTicketDetail) subsiteTicketDetailDTO {
	msgs := make([]subsiteTicketMessageDTO, 0, len(d.Messages))
	for _, m := range d.Messages {
		msgs = append(msgs, subsiteTicketMessageDTO{
			ID:          m.ID,
			SenderID:    m.SenderID,
			SenderRole:  m.SenderRole,
			SenderName:  m.SenderName,
			Content:     m.Content,
			ImageOnly:   m.ImageOnly,
			Attachments: m.Attachments,
			CreatedAt:   m.CreatedAt,
		})
	}
	return subsiteTicketDetailDTO{
		subsiteTicketSummaryDTO: toSubsiteTicketSummaryDTO(d.Ticket),
		Messages:                msgs,
	}
}

// --- 9. Audit Logs ---

// ListAuditLogs GET /api/v1/subsite-admin/audit-logs
func (h *SubsiteAdminHandler) ListAuditLogs(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.SubsiteService().Repository().ListAuditLogs(c.Request.Context(), subsite.ID, service.SubsiteAuditFilter{
		Action:           strings.TrimSpace(c.Query("action")),
		Search:           strings.TrimSpace(c.Query("search")),
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteAuditLogDTO, 0, len(items))
	for _, entry := range items {
		out = append(out, subsiteAuditLogDTO{
			ID:          entry.ID,
			SubsiteID:   entry.SubsiteID,
			ActorUserID: entry.ActorUserID,
			ActorEmail:  entry.ActorEmail,
			Action:      entry.Action,
			TargetType:  entry.TargetType,
			TargetID:    entry.TargetID,
			DetailJSON:  normalizeAuditDetailMap(entry.DetailJSON),
			IP:          entry.IP,
			CreatedAt:   entry.CreatedAt,
		})
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// --- 10. Security Isolation (Captcha, OAuth, SMTP) ---

// GetSecurity GET /api/v1/subsite-admin/security
func (h *SubsiteAdminHandler) GetSecurity(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	secSvc := h.consoleSvc.SecurityService()
	if secSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	dto, err := secSvc.GetSecurityConfigDTO(c.Request.Context(), subsite.ID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto)
}

// UpdateSecurityCaptcha PUT /api/v1/subsite-admin/security/captcha
func (h *SubsiteAdminHandler) UpdateSecurityCaptcha(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	secSvc := h.consoleSvc.SecurityService()
	if secSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req service.SubsiteCaptchaUpdateInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	dto, err := secSvc.UpdateCaptchaConfig(c.Request.Context(), subsite.ID, actorID, req, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto)
}

// UpdateSecurityOAuth PUT /api/v1/subsite-admin/security/oauth
func (h *SubsiteAdminHandler) UpdateSecurityOAuth(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	secSvc := h.consoleSvc.SecurityService()
	if secSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req struct {
		OAuthProviders map[string]service.SubsiteOAuthProviderUpdateInput `json:"oauth_providers"`
		Providers      map[string]service.SubsiteOAuthProviderUpdateInput `json:"providers"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	providers := req.OAuthProviders
	if providers == nil {
		providers = req.Providers
	}
	dto, err := secSvc.UpdateOAuthConfig(c.Request.Context(), subsite.ID, actorID, providers, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto)
}

// UpdateSecuritySMTP PUT /api/v1/subsite-admin/security/smtp
func (h *SubsiteAdminHandler) UpdateSecuritySMTP(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	secSvc := h.consoleSvc.SecurityService()
	if secSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req service.SubsiteSMTPUpdateInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	dto, err := secSvc.UpdateSMTPConfig(c.Request.Context(), subsite.ID, actorID, req, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto)
}

// TestSecuritySMTP POST /api/v1/subsite-admin/security/smtp/test
func (h *SubsiteAdminHandler) TestSecuritySMTP(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	secSvc := h.consoleSvc.SecurityService()
	if secSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req service.SubsiteSMTPTestInput
	if c.Request != nil && c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
			return
		}
	}
	if err := secSvc.TestSMTPConfig(c.Request.Context(), subsite.ID, req); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

// --- R1: Subsite Custom Invite Rebate Config & Per-User Rates ---

type optionalNullableString struct {
	Set   bool
	Value string
}

func (o *optionalNullableString) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		o.Value = ""
		return nil
	}
	var v string
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Value = v
	return nil
}

type optionalNullableFloat64 struct {
	Set   bool
	Value *float64
}

func (o *optionalNullableFloat64) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		o.Value = nil
		return nil
	}
	var v float64
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

type optionalNullableBool struct {
	Set   bool
	Value *bool
}

func (o *optionalNullableBool) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		o.Value = nil
		return nil
	}
	var v bool
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

type optionalStringSlice struct {
	Set   bool
	Value []string
}

func (o *optionalStringSlice) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		o.Value = nil
		return nil
	}
	var v []string
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Value = v
	return nil
}

// GetAffiliateConfig GET /api/v1/subsite-admin/affiliate-config
func (h *SubsiteAdminHandler) GetAffiliateConfig(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	cfg, err := h.consoleSvc.GetOwnerAffiliateConfig(c.Request.Context(), subsite)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

// UpdateAffiliateConfig PUT /api/v1/subsite-admin/affiliate-config
func (h *SubsiteAdminHandler) UpdateAffiliateConfig(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Enabled          *bool                   `json:"enabled"`
		RatePercent      optionalNullableFloat64 `json:"rate_percent"`
		ClearRatePercent bool                    `json:"clear_rate_percent"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	clearRate := req.ClearRatePercent || (req.RatePercent.Set && req.RatePercent.Value == nil)
	cfg, err := h.consoleSvc.UpdateOwnerAffiliateConfig(c.Request.Context(), subsite, req.Enabled, req.RatePercent.Value, clearRate)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.affiliate_config.update", "subsite", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"enabled":            cfg.Enabled,
		"rate_percent":       cfg.RatePercent,
		"clear_rate_percent": clearRate,
	}, ip.GetClientIP(c))
	response.Success(c, cfg)
}

// ListAffiliateUserRates GET /api/v1/subsite-admin/affiliate-user-rates
func (h *SubsiteAdminHandler) ListAffiliateUserRates(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	configuredOnly := strings.EqualFold(strings.TrimSpace(c.Query("configured_only")), "true") || strings.TrimSpace(c.Query("configured_only")) == "1"
	items, pageRes, err := h.consoleSvc.ListOwnerAffiliateUserRates(c.Request.Context(), subsite, service.SubsiteUserFilter{
		Search:           strings.TrimSpace(c.Query("search")),
		Status:           strings.TrimSpace(c.Query("status")),
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	}, configuredOnly)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, items, total, page, pageSize)
}

// SetUserAffiliateRate PUT /api/v1/subsite-admin/users/:id/affiliate-rate
func (h *SubsiteAdminHandler) SetUserAffiliateRate(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		RatePercent *float64 `json:"rate_percent"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.RatePercent == nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	saved, err := h.consoleSvc.SetOwnerUserAffiliateRate(c.Request.Context(), subsite, actorID, userID, *req.RatePercent)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.affiliate_rate.set", "user", strconv.FormatInt(userID, 10), map[string]any{
		"rate_percent": saved.RatePercent,
	}, ip.GetClientIP(c))
	response.Success(c, saved)
}

// DeleteUserAffiliateRate DELETE /api/v1/subsite-admin/users/:id/affiliate-rate
func (h *SubsiteAdminHandler) DeleteUserAffiliateRate(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if err := h.consoleSvc.DeleteOwnerUserAffiliateRate(c.Request.Context(), subsite, userID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.affiliate_rate.delete", "user", strconv.FormatInt(userID, 10), map[string]any{}, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "User affiliate rate deleted"})
}

// ListAffiliateRecords GET /api/v1/subsite-admin/affiliate-records
func (h *SubsiteAdminHandler) ListAffiliateRecords(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	if pageSize > 100 {
		pageSize = 100
	}
	userTZ := c.Query("timezone")
	startAt, err := service.ParseAffiliateRecordStartTime(c.Query("start_at"), userTZ)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	endAt, endExclusive, err := service.ParseAffiliateRecordEndTime(c.Query("end_at"), userTZ)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	filter := service.SubsiteAffiliateRecordFilter{
		Action:       c.Query("action"),
		SourceType:   c.Query("source_type"),
		Status:       c.Query("status"),
		Search:       c.Query("search"),
		StartAt:      startAt,
		EndAt:        endAt,
		EndExclusive: endExclusive,
		SortBy:       c.Query("sort_by"),
		SortDesc:     c.Query("sort_order") != "asc",
		Page:         page,
		PageSize:     pageSize,
	}
	items, total, summary, err := h.consoleSvc.ListOwnerAffiliateRecords(c.Request.Context(), subsite, filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, affiliatePaginatedWithSummary{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    computeAffiliatePaginatedPages(total, pageSize),
		Summary:  summary,
	})
}
