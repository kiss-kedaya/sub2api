package admin

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// SubsiteHandler serves Super-Admin subsite management (`/api/v1/admin/subsites*`).
type SubsiteHandler struct {
	consoleSvc *service.SubsiteConsoleService
}

func NewSubsiteHandler(consoleSvc *service.SubsiteConsoleService) *SubsiteHandler {
	return &SubsiteHandler{consoleSvc: consoleSvc}
}

// --- DTOs matching frontend/src/api/admin/subsites.ts 100% ---

type adminSubsiteDomainDTO struct {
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

type adminSubsiteItemDTO struct {
	ID                         int64                   `json:"id"`
	OwnerUserID                int64                   `json:"owner_user_id"`
	OwnerEmail                 string                  `json:"owner_email,omitempty"`
	OwnerUsername              string                  `json:"owner_username,omitempty"`
	Status                     string                  `json:"status"`
	SiteName                   string                  `json:"site_name"`
	SiteSubtitle               string                  `json:"site_subtitle,omitempty"`
	LogoURL                    string                  `json:"logo_url,omitempty"`
	ContactURL                 string                  `json:"contact_url,omitempty"`
	FooterText                 string                  `json:"footer_text,omitempty"`
	ModelPlazaDescription      string                  `json:"model_plaza_description,omitempty"`
	RebateMode                 string                  `json:"rebate_mode"`
	MainSiteAffPolicy          string                  `json:"main_site_aff_policy"`
	MaxMarkupRatio             float64                 `json:"max_markup_ratio"`
	CommissionFreezeDays       int                     `json:"commission_freeze_days"`
	DailyTransferLimit         float64                 `json:"daily_transfer_limit"`
	AutoApproveDomains         bool                    `json:"auto_approve_domains"`
	AllowOnlineBalanceClawback bool                    `json:"allow_online_balance_clawback"`
	Domains                    []adminSubsiteDomainDTO `json:"domains"`
	DNSVerifiedDomainsCount    int                     `json:"dns_verified_domains_count"`
	DownstreamUsersCount       int64                   `json:"downstream_users_count"`
	AvailableCommission        float64                 `json:"available_commission"`
	FrozenCommission           float64                 `json:"frozen_commission"`
	PendingWithdrawal          float64                 `json:"pending_withdrawal"`
	TotalEarned                float64                 `json:"total_earned"`
	TotalWithdrawn             float64                 `json:"total_withdrawn"`
	PaidWithdrawn              float64                 `json:"paid_withdrawn"`
	ClawbackDeducted           float64                 `json:"clawback_deducted"`
	DebtBalance                float64                 `json:"debt_balance"`
	CreatedAt                  time.Time               `json:"created_at"`
	UpdatedAt                  time.Time               `json:"updated_at"`
}

type adminSubsiteConfigDTO struct {
	CnameTarget                 string                                    `json:"cname_target"`
	DBCnameTarget               string                                    `json:"db_cname_target"`
	EnvCnameTarget              string                                    `json:"env_cname_target"`
	EdgeSecretConfigured        bool                                      `json:"edge_secret_configured"`
	AwaitingDomainsCount        int64                                     `json:"awaiting_domains_count"`
	SelfApplyEnabled            bool                                      `json:"self_apply_enabled"`
	AutoApprove                 bool                                      `json:"auto_approve"`
	MinTotalRecharged           float64                                   `json:"min_total_recharged"`
	BalanceFee                  float64                                   `json:"balance_fee"`
	MinWithdrawalAmount         float64                                   `json:"min_withdrawal_amount"`
	WithdrawalAutoApprove       bool                                      `json:"withdrawal_auto_approve"`
	DefaultRebateMode           string                                    `json:"default_rebate_mode"`
	DefaultCommissionFreezeDays int                                       `json:"default_commission_freeze_days"`
	WildcardBaseDomains         []string                                  `json:"wildcard_base_domains"`
	WildcardMaxPerSubsite       int                                       `json:"wildcard_max_per_subsite"`
	WildcardReservedPrefixes    map[string][]string                       `json:"wildcard_reserved_prefixes"`
	WildcardReservedConflicts   []service.SubsiteWildcardReservedConflict `json:"wildcard_reserved_conflicts"`
}

type adminDistributableGroupDTO struct {
	GroupID                  int64    `json:"group_id"`
	GroupName                string   `json:"group_name"`
	Platform                 string   `json:"platform"`
	Status                   string   `json:"status"`
	IsExclusive              bool     `json:"is_exclusive"`
	RateMultiplier           float64  `json:"rate_multiplier"`
	SubsiteDistributable     bool     `json:"subsite_distributable"`
	SubsiteMinRateMultiplier *float64 `json:"subsite_min_rate_multiplier"`
	EffectiveFloorRate       float64  `json:"effective_floor_rate"`
	ActiveSubsitesCount      int64    `json:"active_subsites_count"`
}

type adminSubsiteLedgerItemDTO struct {
	ID           int64      `json:"id"`
	SubsiteID    int64      `json:"subsite_id"`
	SubsiteName  string     `json:"subsite_name,omitempty"`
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

type adminSubsiteAuditItemDTO struct {
	ID          int64     `json:"id"`
	SubsiteID   int64     `json:"subsite_id"`
	SubsiteName string    `json:"subsite_name,omitempty"`
	ActorUserID int64     `json:"actor_user_id"`
	ActorEmail  string    `json:"actor_email,omitempty"`
	Action      string    `json:"action"`
	TargetType  string    `json:"target_type"`
	TargetID    string    `json:"target_id"`
	DetailJSON  any       `json:"detail_json,omitempty"`
	IP          string    `json:"ip"`
	CreatedAt   time.Time `json:"created_at"`
}

func mapAdminDomainStatus(dbStatus string) string {
	switch strings.TrimSpace(dbStatus) {
	case service.SubsiteDomainStatusPendingDNS:
		return "pending"
	case service.SubsiteDomainStatusRevoked:
		return "disabled"
	default:
		return dbStatus
	}
}

func toAdminSubsiteDomainDTO(d service.SubsiteDomain, cnameTarget string) adminSubsiteDomainDTO {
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
	return adminSubsiteDomainDTO{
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
		Status:             mapAdminDomainStatus(d.Status),
		CreatedAt:          d.CreatedAt,
		UpdatedAt:          d.UpdatedAt,
	}
}

func (h *SubsiteHandler) resolveCnameTarget(ctx context.Context) string {
	if h == nil || h.consoleSvc == nil || h.consoleSvc.SubsiteService() == nil {
		return ""
	}
	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(ctx)
	return cnameTarget
}

func (h *SubsiteHandler) toAdminSubsiteItemDTO(v service.AdminSubsiteDetailView, cnameTarget string) adminSubsiteItemDTO {
	domains := make([]adminSubsiteDomainDTO, 0, len(v.Domains))
	dnsVerifiedCount := 0
	for _, dom := range v.Domains {
		if dom.Status == service.SubsiteDomainStatusDNSVerified {
			dnsVerifiedCount++
		}
		domains = append(domains, toAdminSubsiteDomainDTO(dom, cnameTarget))
	}
	return adminSubsiteItemDTO{
		ID:                         v.Subsite.ID,
		OwnerUserID:                v.Subsite.OwnerUserID,
		OwnerEmail:                 v.Subsite.OwnerEmail,
		OwnerUsername:              v.Subsite.OwnerUsername,
		Status:                     v.Subsite.Status,
		SiteName:                   v.Subsite.SiteName,
		SiteSubtitle:               v.Subsite.SiteSubtitle,
		LogoURL:                    v.Subsite.LogoURL,
		ContactURL:                 v.Subsite.ContactURL,
		FooterText:                 v.Subsite.FooterText,
		ModelPlazaDescription:      v.Subsite.ModelPlazaDescription,
		RebateMode:                 v.Subsite.RebateMode,
		MainSiteAffPolicy:          v.Subsite.EffectiveMainSiteAffPolicy(),
		MaxMarkupRatio:             v.Subsite.MaxMarkupRatio,
		CommissionFreezeDays:       v.Subsite.CommissionFreezeDays,
		DailyTransferLimit:         v.Subsite.DailyTransferLimit,
		AutoApproveDomains:         v.Subsite.AutoApproveDomains,
		AllowOnlineBalanceClawback: v.Subsite.AllowOnlineBalanceClawback,
		Domains:                    domains,
		DNSVerifiedDomainsCount:    dnsVerifiedCount,
		DownstreamUsersCount:       v.DownstreamUsersCount,
		AvailableCommission:        v.Wallet.AvailableCommission,
		FrozenCommission:           v.Wallet.FrozenCommission,
		PendingWithdrawal:          v.Wallet.PendingWithdrawal,
		TotalEarned:                v.Wallet.TotalEarned,
		TotalWithdrawn:             v.Wallet.TotalWithdrawn,
		PaidWithdrawn:              v.Wallet.PaidWithdrawn,
		ClawbackDeducted:           v.Wallet.ClawbackDeducted,
		DebtBalance:                v.Wallet.DebtBalance,
		CreatedAt:                  v.Subsite.CreatedAt,
		UpdatedAt:                  v.Subsite.UpdatedAt,
	}
}

func toAdminDistributableGroupDTO(g service.SubsiteDistributableGroup) adminDistributableGroupDTO {
	return adminDistributableGroupDTO{
		GroupID:                  g.ID,
		GroupName:                g.Name,
		Platform:                 g.Platform,
		Status:                   g.Status,
		IsExclusive:              g.IsExclusive,
		RateMultiplier:           g.RateMultiplier,
		SubsiteDistributable:     g.SubsiteDistributable,
		SubsiteMinRateMultiplier: g.SubsiteMinRateMultiplier,
		EffectiveFloorRate:       service.ComputeSubsiteFloorRate(g.RateMultiplier, g.SubsiteMinRateMultiplier),
		ActiveSubsitesCount:      g.ActiveSubsitesCount,
	}
}

func parseAdminSubsiteID(c *gin.Context, param string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param(param)), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid "+param)
		return 0, false
	}
	return id, true
}

func adminActorID(c *gin.Context) int64 {
	if subject, ok := middleware.GetAuthSubjectFromContext(c); ok && subject.UserID > 0 {
		return subject.UserID
	}
	return 0
}

func parseOptionalQueryInt64(c *gin.Context, key string) *int64 {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return nil
	}
	return &v
}

func parseAdminAuditDetail(detail map[string]any) any {
	if len(detail) == 0 {
		return nil
	}
	return detail
}

// --- Endpoints ---

// GetConfig GET /api/v1/admin/subsites/config
func (h *SubsiteHandler) GetConfig(c *gin.Context) {
	if h == nil || h.consoleSvc == nil || h.consoleSvc.SubsiteService() == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	ctx := c.Request.Context()
	subSvc := h.consoleSvc.SubsiteService()
	effective, dbVal, envVal, err := subSvc.ResolveCnameTargetStrict(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	selfApplyCfg, err := subSvc.ResolveSelfApplyConfigStrict(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	wildcardCfg, err := subSvc.ResolveWildcardConfigStrict(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	wildcardReservedConflicts, _ := subSvc.ListWildcardReservedConflicts(ctx, wildcardCfg.ReservedPrefixes)
	if wildcardReservedConflicts == nil {
		wildcardReservedConflicts = []service.SubsiteWildcardReservedConflict{}
	}
	reservedPrefixes := wildcardCfg.ReservedPrefixes
	if reservedPrefixes == nil {
		reservedPrefixes = map[string][]string{}
	}
	awaitingCount, _ := subSvc.CountAwaitingDomains(ctx)
	response.Success(c, adminSubsiteConfigDTO{
		CnameTarget:                 effective,
		DBCnameTarget:               dbVal,
		EnvCnameTarget:              envVal,
		EdgeSecretConfigured:        subSvc.EdgeSecretConfigured(),
		AwaitingDomainsCount:        awaitingCount,
		SelfApplyEnabled:            selfApplyCfg.SelfApplyEnabled,
		AutoApprove:                 selfApplyCfg.AutoApprove,
		MinTotalRecharged:           selfApplyCfg.MinTotalRecharged,
		BalanceFee:                  selfApplyCfg.BalanceFee,
		MinWithdrawalAmount:         selfApplyCfg.MinWithdrawalAmount,
		WithdrawalAutoApprove:       selfApplyCfg.WithdrawalAutoApprove,
		DefaultRebateMode:           selfApplyCfg.DefaultRebateMode,
		DefaultCommissionFreezeDays: selfApplyCfg.DefaultCommissionFreezeDays,
		WildcardBaseDomains:         wildcardCfg.BaseDomains,
		WildcardMaxPerSubsite:       wildcardCfg.MaxPerSubsite,
		WildcardReservedPrefixes:    reservedPrefixes,
		WildcardReservedConflicts:   wildcardReservedConflicts,
	})
}

// UpdateConfig PUT /api/v1/admin/subsites/config
func (h *SubsiteHandler) UpdateConfig(c *gin.Context) {
	if h == nil || h.consoleSvc == nil || h.consoleSvc.SubsiteService() == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req struct {
		CnameTarget                 *string              `json:"cname_target"`
		SelfApplyEnabled            *bool                `json:"self_apply_enabled"`
		AutoApprove                 *bool                `json:"auto_approve"`
		MinTotalRecharged           *float64             `json:"min_total_recharged"`
		BalanceFee                  *float64             `json:"balance_fee"`
		MinWithdrawalAmount         *float64             `json:"min_withdrawal_amount"`
		WithdrawalAutoApprove       *bool                `json:"withdrawal_auto_approve"`
		DefaultRebateMode           *string              `json:"default_rebate_mode"`
		DefaultCommissionFreezeDays *int                 `json:"default_commission_freeze_days"`
		WildcardBaseDomains         *[]string            `json:"wildcard_base_domains"`
		WildcardMaxPerSubsite       *int                 `json:"wildcard_max_per_subsite"`
		WildcardReservedPrefixes    *map[string][]string `json:"wildcard_reserved_prefixes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	if req.CnameTarget == nil && req.SelfApplyEnabled == nil && req.AutoApprove == nil &&
		req.MinTotalRecharged == nil && req.BalanceFee == nil && req.MinWithdrawalAmount == nil &&
		req.WithdrawalAutoApprove == nil && req.DefaultRebateMode == nil && req.DefaultCommissionFreezeDays == nil &&
		req.WildcardBaseDomains == nil && req.WildcardMaxPerSubsite == nil && req.WildcardReservedPrefixes == nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "At least one config field is required", "INVALID_REQUEST", nil)
		return
	}
	selfApplyUpdate := service.SubsiteSelfApplyConfigUpdate{
		SelfApplyEnabled:            req.SelfApplyEnabled,
		AutoApprove:                 req.AutoApprove,
		MinTotalRecharged:           req.MinTotalRecharged,
		BalanceFee:                  req.BalanceFee,
		MinWithdrawalAmount:         req.MinWithdrawalAmount,
		WithdrawalAutoApprove:       req.WithdrawalAutoApprove,
		DefaultRebateMode:           req.DefaultRebateMode,
		DefaultCommissionFreezeDays: req.DefaultCommissionFreezeDays,
	}
	hasSelfApplyUpdate := req.SelfApplyEnabled != nil || req.AutoApprove != nil ||
		req.MinTotalRecharged != nil || req.BalanceFee != nil || req.MinWithdrawalAmount != nil ||
		req.WithdrawalAutoApprove != nil || req.DefaultRebateMode != nil || req.DefaultCommissionFreezeDays != nil
	if hasSelfApplyUpdate {
		if err := service.ValidateSelfApplyConfigUpdate(selfApplyUpdate); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}

	ctx := c.Request.Context()
	subSvc := h.consoleSvc.SubsiteService()
	updated, err := subSvc.UpdateAdminSubsiteConfigWithWildcard(ctx, req.CnameTarget, selfApplyUpdate, service.SubsiteWildcardConfigUpdate{
		BaseDomains:      req.WildcardBaseDomains,
		MaxPerSubsite:    req.WildcardMaxPerSubsite,
		ReservedPrefixes: req.WildcardReservedPrefixes,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	middleware.SetAuditAction(c, "admin.subsite.config.update")
	middleware.SetAuditExtra(c, map[string]any{
		"subsite_min_withdrawal_amount":   updated.SelfApplyConfig.MinWithdrawalAmount,
		"subsite_withdrawal_auto_approve": updated.SelfApplyConfig.WithdrawalAutoApprove,
	})

	awaitingCount, _ := subSvc.CountAwaitingDomains(ctx)
	response.Success(c, adminSubsiteConfigDTO{
		CnameTarget:                 updated.EffectiveCnameTarget,
		DBCnameTarget:               updated.DBCnameTarget,
		EnvCnameTarget:              updated.EnvCnameTarget,
		EdgeSecretConfigured:        subSvc.EdgeSecretConfigured(),
		AwaitingDomainsCount:        awaitingCount,
		SelfApplyEnabled:            updated.SelfApplyConfig.SelfApplyEnabled,
		AutoApprove:                 updated.SelfApplyConfig.AutoApprove,
		MinTotalRecharged:           updated.SelfApplyConfig.MinTotalRecharged,
		BalanceFee:                  updated.SelfApplyConfig.BalanceFee,
		MinWithdrawalAmount:         updated.SelfApplyConfig.MinWithdrawalAmount,
		WithdrawalAutoApprove:       updated.SelfApplyConfig.WithdrawalAutoApprove,
		DefaultRebateMode:           updated.SelfApplyConfig.DefaultRebateMode,
		DefaultCommissionFreezeDays: updated.SelfApplyConfig.DefaultCommissionFreezeDays,
		WildcardBaseDomains:         updated.WildcardBaseDomains,
		WildcardMaxPerSubsite:       updated.WildcardMaxPerSubsite,
		WildcardReservedPrefixes:    updated.WildcardReservedPrefixes,
		WildcardReservedConflicts:   updated.WildcardReservedConflicts,
	})
}

// List GET /api/v1/admin/subsites
func (h *SubsiteHandler) List(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	page, pageSize := response.ParsePagination(c)
	awaitingRaw := strings.TrimSpace(c.Query("awaiting_domains"))
	awaitingOnly := strings.EqualFold(awaitingRaw, "true") || awaitingRaw == "1"
	views, pageRes, err := h.consoleSvc.AdminListSubsites(c.Request.Context(), service.SubsiteListFilter{
		Status:              strings.TrimSpace(c.Query("status")),
		Search:              strings.TrimSpace(c.Query("search")),
		AwaitingDomainsOnly: awaitingOnly,
		PaginationParams:    pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	cnameTarget := h.resolveCnameTarget(c.Request.Context())
	out := make([]adminSubsiteItemDTO, 0, len(views))
	for _, v := range views {
		out = append(out, h.toAdminSubsiteItemDTO(v, cnameTarget))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// Get GET /api/v1/admin/subsites/:id
func (h *SubsiteHandler) Get(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	view, err := h.consoleSvc.AdminGetSubsite(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, h.toAdminSubsiteItemDTO(*view, h.resolveCnameTarget(c.Request.Context())))
}

// Create POST /api/v1/admin/subsites
func (h *SubsiteHandler) Create(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req struct {
		OwnerUserID          int64    `json:"owner_user_id" binding:"required"`
		SiteName             string   `json:"site_name" binding:"required"`
		InitialDomain        string   `json:"initial_domain"`
		RebateMode           string   `json:"rebate_mode"`
		MainSiteAffPolicy    string   `json:"main_site_aff_policy"`
		MaxMarkupRatio       float64  `json:"max_markup_ratio"`
		CommissionFreezeDays *int     `json:"commission_freeze_days"`
		DailyTransferLimit   *float64 `json:"daily_transfer_limit"`
		AutoApproveDomains   *bool    `json:"auto_approve_domains"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	actorID := adminActorID(c)
	view, err := h.consoleSvc.AdminCreateSubsite(c.Request.Context(), actorID, service.AdminCreateSubsiteInput{
		OwnerUserID:          req.OwnerUserID,
		SiteName:             req.SiteName,
		InitialDomain:        req.InitialDomain,
		RebateMode:           req.RebateMode,
		MainSiteAffPolicy:    req.MainSiteAffPolicy,
		MaxMarkupRatio:       req.MaxMarkupRatio,
		CommissionFreezeDays: req.CommissionFreezeDays,
		DailyTransferLimit:   req.DailyTransferLimit,
		AutoApproveDomains:   req.AutoApproveDomains,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), view.Subsite.ID, actorID, "admin.subsite.create", "subsite", strconv.FormatInt(view.Subsite.ID, 10), map[string]any{
		"owner_user_id": view.Subsite.OwnerUserID,
		"site_name":     view.Subsite.SiteName,
		"rebate_mode":   view.Subsite.RebateMode,
	}, ip.GetClientIP(c))
	response.Success(c, h.toAdminSubsiteItemDTO(*view, h.resolveCnameTarget(c.Request.Context())))
}

// Approve POST /api/v1/admin/subsites/:id/approve
func (h *SubsiteHandler) Approve(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	_ = c.ShouldBindJSON(&req)
	actorID := adminActorID(c)
	if _, err := h.consoleSvc.SubsiteService().ApproveSubsite(c.Request.Context(), id, actorID, req.Note); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), id, actorID, "admin.subsite.approve", "subsite", strconv.FormatInt(id, 10), map[string]any{
		"note": req.Note,
	}, ip.GetClientIP(c))
	view, err := h.consoleSvc.AdminGetSubsite(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, h.toAdminSubsiteItemDTO(*view, h.resolveCnameTarget(c.Request.Context())))
}

// Suspend POST /api/v1/admin/subsites/:id/suspend
func (h *SubsiteHandler) Suspend(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	actorID := adminActorID(c)
	if _, err := h.consoleSvc.SubsiteService().SuspendSubsite(c.Request.Context(), id, actorID, req.Reason); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), id, actorID, "admin.subsite.suspend", "subsite", strconv.FormatInt(id, 10), map[string]any{
		"reason": req.Reason,
	}, ip.GetClientIP(c))
	view, err := h.consoleSvc.AdminGetSubsite(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, h.toAdminSubsiteItemDTO(*view, h.resolveCnameTarget(c.Request.Context())))
}

// Resume POST /api/v1/admin/subsites/:id/resume
func (h *SubsiteHandler) Resume(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&req)
	actorID := adminActorID(c)
	view, err := h.consoleSvc.AdminResumeSubsite(c.Request.Context(), id, actorID, req.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), id, actorID, "admin.subsite.resume", "subsite", strconv.FormatInt(id, 10), map[string]any{
		"reason": req.Reason,
	}, ip.GetClientIP(c))
	response.Success(c, h.toAdminSubsiteItemDTO(*view, h.resolveCnameTarget(c.Request.Context())))
}

// Close POST /api/v1/admin/subsites/:id/close
func (h *SubsiteHandler) Close(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Reason              string `json:"reason" binding:"required"`
		UserMigrationPolicy string `json:"user_migration_policy"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	actorID := adminActorID(c)
	view, err := h.consoleSvc.AdminCloseSubsite(c.Request.Context(), id, actorID, req.Reason, req.UserMigrationPolicy)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), id, actorID, "admin.subsite.close", "subsite", strconv.FormatInt(id, 10), map[string]any{
		"reason":                req.Reason,
		"user_migration_policy": req.UserMigrationPolicy,
	}, ip.GetClientIP(c))
	response.Success(c, h.toAdminSubsiteItemDTO(*view, h.resolveCnameTarget(c.Request.Context())))
}

// UpdatePolicy PUT /api/v1/admin/subsites/:id/policy
func (h *SubsiteHandler) UpdatePolicy(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		SiteName                   *string  `json:"site_name"`
		RebateMode                 *string  `json:"rebate_mode"`
		MainSiteAffPolicy          *string  `json:"main_site_aff_policy"`
		MaxMarkupRatio             *float64 `json:"max_markup_ratio"`
		CommissionFreezeDays       *int     `json:"commission_freeze_days"`
		DailyTransferLimit         *float64 `json:"daily_transfer_limit"`
		AutoApproveDomains         *bool    `json:"auto_approve_domains"`
		AllowOnlineBalanceClawback *bool    `json:"allow_online_balance_clawback"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	actorID := adminActorID(c)
	updated, err := h.consoleSvc.SubsiteService().AdminUpdateSubsiteConfig(c.Request.Context(), id, service.SubsiteAdminConfigUpdateInput{
		SiteName:                   req.SiteName,
		RebateMode:                 req.RebateMode,
		MainSiteAffPolicy:          req.MainSiteAffPolicy,
		MaxMarkupRatio:             req.MaxMarkupRatio,
		CommissionFreezeDays:       req.CommissionFreezeDays,
		DailyTransferLimit:         req.DailyTransferLimit,
		AutoApproveDomains:         req.AutoApproveDomains,
		AllowOnlineBalanceClawback: req.AllowOnlineBalanceClawback,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	auditDetail := map[string]any{
		"rebate_mode":                   req.RebateMode,
		"main_site_aff_policy":          req.MainSiteAffPolicy,
		"max_markup_ratio":              req.MaxMarkupRatio,
		"commission_freeze_days":        req.CommissionFreezeDays,
		"daily_transfer_limit":          req.DailyTransferLimit,
		"auto_approve_domains":          req.AutoApproveDomains,
		"allow_online_balance_clawback": req.AllowOnlineBalanceClawback,
	}
	if req.SiteName != nil && updated != nil {
		auditDetail["site_name"] = updated.SiteName
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), id, actorID, "admin.subsite.policy.update", "subsite", strconv.FormatInt(id, 10), auditDetail, ip.GetClientIP(c))
	view, err := h.consoleSvc.AdminGetSubsite(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, h.toAdminSubsiteItemDTO(*view, h.resolveCnameTarget(c.Request.Context())))
}

// ActivateDomain POST /api/v1/admin/subsites/:id/domains/:domain_id/activate
func (h *SubsiteHandler) ActivateDomain(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	domainID, ok := parseAdminSubsiteID(c, "domain_id")
	if !ok {
		return
	}
	dom, err := h.consoleSvc.AdminActivateDomain(c.Request.Context(), subsiteID, domainID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsiteID, adminActorID(c), "admin.subsite.domain.activate", "domain", strconv.FormatInt(domainID, 10), map[string]any{
		"domain": dom.Domain,
	}, ip.GetClientIP(c))
	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(c.Request.Context())
	response.Success(c, toAdminSubsiteDomainDTO(*dom, cnameTarget))
}

// DisableDomain POST /api/v1/admin/subsites/:id/domains/:domain_id/disable
func (h *SubsiteHandler) DisableDomain(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	domainID, ok := parseAdminSubsiteID(c, "domain_id")
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&req)
	dom, err := h.consoleSvc.AdminDisableDomain(c.Request.Context(), subsiteID, domainID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsiteID, adminActorID(c), "admin.subsite.domain.disable", "domain", strconv.FormatInt(domainID, 10), map[string]any{
		"domain": dom.Domain,
		"reason": req.Reason,
	}, ip.GetClientIP(c))
	cnameTarget, _, _ := h.consoleSvc.SubsiteService().ResolveCnameTarget(c.Request.Context())
	response.Success(c, toAdminSubsiteDomainDTO(*dom, cnameTarget))
}

// DeleteDomain DELETE /api/v1/admin/subsites/:id/domains/:domain_id
func (h *SubsiteHandler) DeleteDomain(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	domainID, ok := parseAdminSubsiteID(c, "domain_id")
	if !ok {
		return
	}
	if err := h.consoleSvc.SubsiteService().AdminDeleteDomain(c.Request.Context(), subsiteID, domainID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsiteID, adminActorID(c), "admin.subsite.domain.delete", "domain", strconv.FormatInt(domainID, 10), nil, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "Domain deleted"})
}

// ListDistributableGroups GET /api/v1/admin/subsites/distributable-groups
func (h *SubsiteHandler) ListDistributableGroups(c *gin.Context) {
	if h == nil || h.consoleSvc == nil || h.consoleSvc.SubsiteService() == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	groups, err := h.consoleSvc.SubsiteService().Repository().ListAllGroupsForSubsiteAdmin(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]adminDistributableGroupDTO, 0, len(groups))
	for _, g := range groups {
		out = append(out, toAdminDistributableGroupDTO(g))
	}
	response.Success(c, gin.H{"items": out})
}

// UpdateDistributableGroup PUT /api/v1/admin/subsites/distributable-groups/:group_id
func (h *SubsiteHandler) UpdateDistributableGroup(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	groupID, ok := parseAdminSubsiteID(c, "group_id")
	if !ok {
		return
	}
	var req struct {
		SubsiteDistributable     bool     `json:"subsite_distributable"`
		SubsiteMinRateMultiplier *float64 `json:"subsite_min_rate_multiplier"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.AdminUpdateDistributableGroup(c.Request.Context(), groupID, req.SubsiteDistributable, req.SubsiteMinRateMultiplier)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toAdminDistributableGroupDTO(*updated))
}

// BatchUpdateDistributableGroups PUT /api/v1/admin/subsites/distributable-groups/batch
func (h *SubsiteHandler) BatchUpdateDistributableGroups(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req struct {
		Items []struct {
			GroupID                  int64    `json:"group_id" binding:"required"`
			SubsiteDistributable     bool     `json:"subsite_distributable"`
			SubsiteMinRateMultiplier *float64 `json:"subsite_min_rate_multiplier"`
		} `json:"items" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	inputs := make([]service.SubsiteDistributableGroupBatchUpdateItem, 0, len(req.Items))
	for _, it := range req.Items {
		inputs = append(inputs, service.SubsiteDistributableGroupBatchUpdateItem{
			GroupID:                  it.GroupID,
			SubsiteDistributable:     it.SubsiteDistributable,
			SubsiteMinRateMultiplier: it.SubsiteMinRateMultiplier,
		})
	}
	groups, err := h.consoleSvc.AdminBatchUpdateDistributableGroups(c.Request.Context(), inputs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]adminDistributableGroupDTO, 0, len(groups))
	for _, g := range groups {
		out = append(out, toAdminDistributableGroupDTO(g))
	}
	response.Success(c, gin.H{
		"items":         out,
		"updated_count": len(inputs),
	})
}

// ListLedger GET /api/v1/admin/subsites/ledger
func (h *SubsiteHandler) ListLedger(c *gin.Context) {
	h.listAdminCommissionLedger(c, parseOptionalQueryInt64(c, "subsite_id"))
}

// ListSubsiteCommissionLedger GET /api/v1/admin/subsites/:id/commission-ledger
func (h *SubsiteHandler) ListSubsiteCommissionLedger(c *gin.Context) {
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	h.listAdminCommissionLedger(c, &subsiteID)
}

func (h *SubsiteHandler) listAdminCommissionLedger(c *gin.Context, subsiteID *int64) {
	if h == nil || h.consoleSvc == nil || h.consoleSvc.SubsiteService() == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	sourceType, err := service.ValidateSubsiteCommissionLedgerSourceType(c.Query("source_type"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.SubsiteService().Repository().ListAllCommissionLedger(c.Request.Context(), service.SubsiteLedgerFilter{
		SubsiteID:        subsiteID,
		SourceType:       sourceType,
		Status:           strings.TrimSpace(c.Query("status")),
		Search:           strings.TrimSpace(c.Query("search")),
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]adminSubsiteLedgerItemDTO, 0, len(items))
	for _, e := range items {
		var uid int64
		if e.UserID != nil {
			uid = *e.UserID
		}
		out = append(out, adminSubsiteLedgerItemDTO{
			ID:           e.ID,
			SubsiteID:    e.SubsiteID,
			SubsiteName:  e.SubsiteName,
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

// ListAuditLogs GET /api/v1/admin/subsites/audit-logs
func (h *SubsiteHandler) ListAuditLogs(c *gin.Context) {
	if h == nil || h.consoleSvc == nil || h.consoleSvc.SubsiteService() == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.SubsiteService().Repository().ListAllAuditLogs(c.Request.Context(), service.SubsiteAuditFilter{
		SubsiteID:        parseOptionalQueryInt64(c, "subsite_id"),
		Action:           strings.TrimSpace(c.Query("action")),
		Search:           strings.TrimSpace(c.Query("search")),
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]adminSubsiteAuditItemDTO, 0, len(items))
	for _, entry := range items {
		out = append(out, adminSubsiteAuditItemDTO{
			ID:          entry.ID,
			SubsiteID:   entry.SubsiteID,
			SubsiteName: entry.SubsiteName,
			ActorUserID: entry.ActorUserID,
			ActorEmail:  entry.ActorEmail,
			Action:      entry.Action,
			TargetType:  entry.TargetType,
			TargetID:    entry.TargetID,
			DetailJSON:  parseAdminAuditDetail(entry.DetailJSON),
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

// ListApplications GET /api/v1/admin/subsites/applications
func (h *SubsiteHandler) ListApplications(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.AdminListSubsiteApplications(c.Request.Context(), service.SubsiteApplicationFilter{
		Status:           strings.TrimSpace(c.Query("status")),
		Search:           strings.TrimSpace(c.Query("search")),
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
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

// ApproveApplication POST /api/v1/admin/subsites/applications/:id/approve
func (h *SubsiteHandler) ApproveApplication(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	if c.Request != nil && c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
			return
		}
	}
	actorID := adminActorID(c)
	app, view, err := h.consoleSvc.AdminApproveSubsiteApplication(c.Request.Context(), id, actorID, req.Note)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), view.Subsite.ID, actorID, "admin.subsite_application.approve", "subsite_application", strconv.FormatInt(app.ID, 10), map[string]any{
		"user_id":            app.UserID,
		"site_name":          app.SiteName,
		"qualification_type": app.QualificationType,
		"fee_amount":         app.FeeAmount,
		"note":               app.ReviewNote,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"application": app,
		"subsite":     h.toAdminSubsiteItemDTO(*view, h.resolveCnameTarget(c.Request.Context())),
	})
}

// RejectApplication POST /api/v1/admin/subsites/applications/:id/reject
func (h *SubsiteHandler) RejectApplication(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	app, err := h.consoleSvc.AdminRejectSubsiteApplication(c.Request.Context(), id, adminActorID(c), req.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, app)
}

// CloseApplication POST /api/v1/admin/subsites/applications/:id/close
func (h *SubsiteHandler) CloseApplication(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	app, err := h.consoleSvc.AdminCloseSubsiteApplication(c.Request.Context(), id, adminActorID(c), req.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, app)
}

// GetSecurity GET /api/v1/admin/subsites/:id/security
func (h *SubsiteHandler) GetSecurity(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	if subSvc := h.consoleSvc.SubsiteService(); subSvc != nil && subSvc.Repository() != nil {
		if _, err := subSvc.Repository().GetSubsiteByID(c.Request.Context(), id); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	secSvc := h.consoleSvc.SecurityService()
	if secSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	dto, err := secSvc.GetSecurityConfigDTO(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto)
}

// ResetSecurity POST /api/v1/admin/subsites/:id/security/reset
func (h *SubsiteHandler) ResetSecurity(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Scope  string `json:"scope" binding:"required"`
		Mode   string `json:"mode" binding:"required"`
		Reason string `json:"reason" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	if subSvc := h.consoleSvc.SubsiteService(); subSvc != nil && subSvc.Repository() != nil {
		if _, err := subSvc.Repository().GetSubsiteByID(c.Request.Context(), id); err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	secSvc := h.consoleSvc.SecurityService()
	if secSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	dto, err := secSvc.AdminResetOrDisableSecurity(c.Request.Context(), id, adminActorID(c), req.Scope, req.Mode, req.Reason, ip.GetClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto)
}
