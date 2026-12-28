package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/shopspring/decimal"
)

const (
	subsiteMaxRedeemBatchCount    = 100
	subsiteMaxGroupBatchSize      = 500
	subsiteMaxGroupSortOrder      = 1_000_000
	subsiteRedeemCodeAlphabet     = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	subsiteClosePolicyFallback    = "fallback_main_standard"
	subsiteClosePolicyKeepDisable = "keep_disabled"
)

// SubsiteConsoleService orchestrates M4 Owner Console and Super-Admin Console
// mutations while keeping SubsiteService cycle-free and preserving cache/session
// invalidation and secret-scrubbed audit invariants.
type SubsiteConsoleService struct {
	subsiteService           *SubsiteService
	userRepo                 UserRepository
	apiKeyRepo               APIKeyRepository
	announcementSvc          *announcement.AnnouncementService
	authService              *AuthService
	emailService             *email.EmailService
	totpService              *TotpService
	billingCache             *BillingCacheService
	authCache                APIKeyAuthCacheInvalidator
	settingService           *SettingService
	securityService          *SubsiteSecurityService
	groupPriceChangeNotifier SubsiteGroupPriceChangeNotifier
	accountRepo              AccountRepository
	groupRepo                GroupRepository
	schedulerSnapshot        *SchedulerSnapshotService
	accountTestSvc           *AccountTestService
	upstreamBillingProbeSvc  *UpstreamBillingProbeService
	rateLimitSvc             *RateLimitService
	concurrencySvc           SubsiteAccountLoadReader
	paymentSvc               SubsitePaymentRefundService
	proxyRepo                ProxyRepository
	proxyProber              ProxyExitInfoProber
	affiliateService         *AffiliateService
}

// SetAffiliateService attaches AffiliateService for Option A subsite owner offline
// transfer invite rebate accrual.
func (s *SubsiteConsoleService) SetAffiliateService(svc *AffiliateService) {
	if s == nil {
		return
	}
	s.affiliateService = svc
}

func (s *SubsiteConsoleService) affiliate() *AffiliateService {
	if s == nil {
		return nil
	}
	if s.affiliateService != nil {
		return s.affiliateService
	}
	if s.subsiteService != nil {
		return s.subsiteService.AffiliateService()
	}
	return nil
}

// SetSelfOperatedProxyDeps attaches the proxy repository and exit-info prober
// used by subsite self-operated static proxy pool endpoints and account binding.
func (s *SubsiteConsoleService) SetSelfOperatedProxyDeps(
	proxyRepo ProxyRepository,
	proxyProber ProxyExitInfoProber,
) {
	if s == nil {
		return
	}
	s.proxyRepo = proxyRepo
	s.proxyProber = proxyProber
}

// SetConcurrencyService attaches the live concurrency reader used to enrich
// subsite self-operated account lists with current_concurrency.
func (s *SubsiteConsoleService) SetConcurrencyService(svc SubsiteAccountLoadReader) {
	if s == nil {
		return
	}
	s.concurrencySvc = svc
}

// SetPaymentService attaches the platform PaymentService for subsite-scoped
// order detail audit inspection and idempotent refund/clawback execution.
func (s *SubsiteConsoleService) SetPaymentService(svc SubsitePaymentRefundService) {
	if s == nil {
		return
	}
	s.paymentSvc = svc
}

// SetSelfOperatedDeps attaches repositories and scheduler snapshot invalidation
// needed for R2 self-operated account/group CRUD and super-admin supervision.
func (s *SubsiteConsoleService) SetSelfOperatedDeps(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	schedulerSnapshot *SchedulerSnapshotService,
) {
	if s == nil {
		return
	}
	s.accountRepo = accountRepo
	s.groupRepo = groupRepo
	s.schedulerSnapshot = schedulerSnapshot
}

// SetSelfOperatedR4Deps attaches account connectivity/model testing, upstream
// billing probe, and rate-limit recovery services for R4 self-operated endpoints.
func (s *SubsiteConsoleService) SetSelfOperatedR4Deps(
	accountTestSvc *AccountTestService,
	upstreamBillingProbeSvc *UpstreamBillingProbeService,
	rateLimitSvc *RateLimitService,
) {
	if s == nil {
		return
	}
	s.accountTestSvc = accountTestSvc
	s.upstreamBillingProbeSvc = upstreamBillingProbeSvc
	s.rateLimitSvc = rateLimitSvc
}

// UpstreamBillingProbeService exposes the attached UpstreamBillingProbeService
// for read-only self-operated channel upstream pricing sync.
func (s *SubsiteConsoleService) UpstreamBillingProbeService() *UpstreamBillingProbeService {
	if s == nil {
		return nil
	}
	return s.upstreamBillingProbeSvc
}

func NewSubsiteConsoleService(
	subsiteService *SubsiteService,
	userRepo UserRepository,
	apiKeyRepo APIKeyRepository,
	announcementSvc *announcement.AnnouncementService,
	authService *AuthService,
	emailService *email.EmailService,
	totpService *TotpService,
	billingCache *BillingCacheService,
	authCache APIKeyAuthCacheInvalidator,
	settingService *SettingService,
) *SubsiteConsoleService {
	return &SubsiteConsoleService{
		subsiteService:  subsiteService,
		userRepo:        userRepo,
		apiKeyRepo:      apiKeyRepo,
		announcementSvc: announcementSvc,
		authService:     authService,
		emailService:    emailService,
		totpService:     totpService,
		billingCache:    billingCache,
		authCache:       authCache,
		settingService:  settingService,
	}
}

func (s *SubsiteConsoleService) SubsiteService() *SubsiteService {
	if s == nil {
		return nil
	}
	return s.subsiteService
}

func (s *SubsiteConsoleService) SetSecurityService(svc *SubsiteSecurityService) {
	if s == nil {
		return
	}
	s.securityService = svc
}

func (s *SubsiteConsoleService) SecurityService() *SubsiteSecurityService {
	if s == nil {
		return nil
	}
	return s.securityService
}

// SetGroupPriceChangeNotifier attaches the optional GroupWatch notifier used to
// alert subsite subscribers after committed retail rate updates.
func (s *SubsiteConsoleService) SetGroupPriceChangeNotifier(n SubsiteGroupPriceChangeNotifier) {
	if s == nil {
		return
	}
	s.groupPriceChangeNotifier = n
}

func (s *SubsiteConsoleService) repo() SubsiteRepository {
	if s == nil || s.subsiteService == nil {
		return nil
	}
	return s.subsiteService.Repository()
}

// --- Secret-scrubbed immutable audit logging ---

var subsiteAuditForbiddenKeys = map[string]struct{}{
	"password":         {},
	"temp_password":    {},
	"new_password":     {},
	"old_password":     {},
	"password_hash":    {},
	"reset_url":        {},
	"reset_token":      {},
	"token":            {},
	"secret":           {},
	"totp_secret":      {},
	"totp_code":        {},
	"api_key":          {},
	"key":              {},
	"key_plaintext":    {},
	"code":             {},
	"codes":            {},
	"redeem_code":      {},
	"credential":       {},
	"authorization":    {},
	"refresh_token":    {},
	"access_token":     {},
	"private_key":      {},
	"verify_token_raw": {},
	"verify_code":      {},
	"email_code":       {},
	"admin_note":       {},
}

func sanitizeSubsiteAuditDetail(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		lower := strings.ToLower(strings.TrimSpace(k))
		if _, forbidden := subsiteAuditForbiddenKeys[lower]; forbidden {
			continue
		}
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
			continue
		}
		switch val := v.(type) {
		case map[string]any:
			if cleaned := sanitizeSubsiteAuditDetail(val); len(cleaned) > 0 {
				out[k] = cleaned
			}
		case string:
			out[k] = SanitizeSubsitePlainText(val, 500)
		default:
			out[k] = val
		}
	}
	return out
}

// RecordAuditLog writes an immutable, secret-scrubbed audit record to subsite_audit_logs.
func (s *SubsiteConsoleService) RecordAuditLog(
	ctx context.Context,
	subsiteID, actorUserID int64,
	action, targetType, targetID string,
	detail map[string]any,
	ipAddr string,
) {
	repo := s.repo()
	if repo == nil || subsiteID <= 0 || actorUserID <= 0 || strings.TrimSpace(action) == "" {
		return
	}
	cleanedDetail := sanitizeSubsiteAuditDetail(detail)
	if cleanedDetail == nil {
		cleanedDetail = map[string]any{}
	}
	entry := &SubsiteAuditLog{
		SubsiteID:   subsiteID,
		ActorUserID: actorUserID,
		Action:      SanitizeSubsitePlainText(action, 100),
		TargetType:  SanitizeSubsitePlainText(targetType, 64),
		TargetID:    SanitizeSubsitePlainText(targetID, 128),
		DetailJSON:  cleanedDetail,
		IP:          SanitizeSubsitePlainText(ipAddr, 64),
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := repo.CreateAuditLog(auditCtx, entry); err != nil {
		slog.Warn("subsite audit log write failed",
			"subsite_id", subsiteID,
			"actor_user_id", actorUserID,
			"action", action,
			"error", err,
		)
	}
}

// --- Overview & Dashboard ---

type SubsiteOverviewResult struct {
	Subsite             *Subsite
	Wallet              *SubsiteWallet
	OwnerBalance        float64
	Summary             *SubsiteDashboardSummary
	DailyTrend          []SubsiteUsageDaily
	PrimaryDomain       string
	CnameTarget         string
	DomainsCount        int
	ErroredDomainsCount int
	ActiveGroupsCount   int
	OpenTicketsCount    int64
	TwoFactorEnabled    bool
	SelfOperatedSummary *SubsiteSelfOperatedOverviewSummary
}

func (s *SubsiteConsoleService) mergeOwnerAffiliateWalletBestEffort(ctx context.Context, ownerUserID int64) {
	if s == nil || ownerUserID <= 0 {
		return
	}
	aff := s.affiliate()
	if aff == nil {
		return
	}
	if _, err := aff.MergeOwnerAffiliateWallet(ctx, ownerUserID); err != nil {
		slog.Warn("subsite console: best-effort owner affiliate wallet merge failed",
			"owner_user_id", ownerUserID,
			"error", err,
		)
	}
}

func (s *SubsiteConsoleService) thawSubsiteCommissionsBestEffort(ctx context.Context, subsiteID int64) {
	if s == nil || subsiteID <= 0 {
		return
	}
	thawer, ok := s.repo().(SubsiteCommissionSubsiteThawer)
	if !ok || thawer == nil {
		return
	}
	if _, err := thawer.ThawDueCommissionsForSubsiteAtomic(ctx, subsiteID, time.Now().UTC(), 200); err != nil {
		slog.Warn("subsite console: best-effort subsite commission thaw failed",
			"subsite_id", subsiteID,
			"error", err,
		)
	}
}

const (
	DefaultSubsiteOverviewTimezone = "Asia/Shanghai"
	maxSubsiteTimezoneNameLen      = 64
)

// ResolveSubsiteOverviewTimezone validates a caller-provided IANA timezone name
// safely (length/charset guard + time.LoadLocation) and falls back to Asia/Shanghai
// whenever omitted, "Local", or invalid. The returned tzName is always safe to bind
// as a SQL parameter (never interpolated into SQL).
func ResolveSubsiteOverviewTimezone(raw string) (string, *time.Location) {
	candidate := strings.TrimSpace(raw)
	if isSafeIANATimezoneName(candidate) {
		if loc, err := time.LoadLocation(candidate); err == nil && loc != nil {
			return candidate, loc
		}
	}
	if loc, err := time.LoadLocation(DefaultSubsiteOverviewTimezone); err == nil && loc != nil {
		return DefaultSubsiteOverviewTimezone, loc
	}
	return DefaultSubsiteOverviewTimezone, time.FixedZone(DefaultSubsiteOverviewTimezone, 8*3600)
}

func isSafeIANATimezoneName(s string) bool {
	if s == "" || len(s) > maxSubsiteTimezoneNameLen {
		return false
	}
	if strings.EqualFold(s, "local") || strings.HasPrefix(s, "/") || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'A' && ch <= 'Z') ||
			(ch >= 'a' && ch <= 'z') ||
			(ch >= '0' && ch <= '9') ||
			ch == '/' || ch == '_' || ch == '+' || ch == '-' {
			continue
		}
		return false
	}
	return true
}

func (s *SubsiteConsoleService) GetOwnerOverview(ctx context.Context, subsite *Subsite, tzRaw ...string) (*SubsiteOverviewResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	s.mergeOwnerAffiliateWalletBestEffort(ctx, subsite.OwnerUserID)
	s.thawSubsiteCommissionsBestEffort(ctx, subsite.ID)
	now := time.Now().UTC()
	var requestedTZ string
	if len(tzRaw) > 0 {
		requestedTZ = tzRaw[0]
	}
	tzName, loc := ResolveSubsiteOverviewTimezone(requestedTZ)
	nowLocal := now.In(loc)
	endLocalDay := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	startLocalDay := endLocalDay.AddDate(0, 0, -29)

	wallet, err := repo.EnsureWallet(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	var (
		summary *SubsiteDashboardSummary
		trend   []SubsiteUsageDaily
	)
	if tzRepo, ok := repo.(SubsiteTimezoneOverviewRepository); ok {
		summary, err = tzRepo.GetDashboardSummaryByTimezone(ctx, subsite.ID, now, tzName, loc)
		if err != nil {
			return nil, err
		}
		trend, err = tzRepo.QueryUsageDailyByTimezone(ctx, subsite.ID, startLocalDay, endLocalDay, tzName, loc)
		if err != nil {
			return nil, err
		}
	} else {
		summary, err = repo.GetDashboardSummary(ctx, subsite.ID, now)
		if err != nil {
			return nil, err
		}
		startDay := time.Date(startLocalDay.Year(), startLocalDay.Month(), startLocalDay.Day(), 0, 0, 0, 0, time.UTC)
		endDay := time.Date(endLocalDay.Year(), endLocalDay.Month(), endLocalDay.Day(), 0, 0, 0, 0, time.UTC)
		trend, err = repo.QueryUsageDaily(ctx, subsite.ID, startDay, endDay)
		if err != nil {
			return nil, err
		}
	}

	domains, err := repo.ListDomainsBySubsiteID(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	primaryDomain := ""
	erroredDomainsCount := 0
	for _, dom := range domains {
		if dom.Status == SubsiteDomainStatusActive && dom.CertStatus == SubsiteCertStatusError {
			erroredDomainsCount++
		}
		if primaryDomain == "" && dom.Status == SubsiteDomainStatusActive && dom.IsPrimary {
			primaryDomain = dom.Domain
		}
	}
	if primaryDomain == "" {
		for _, dom := range domains {
			if dom.Status == SubsiteDomainStatusActive {
				primaryDomain = dom.Domain
				break
			}
		}
	}

	activeGroupsCount := 0
	if cfgs, cfgErr := repo.ListEnabledGroupConfigsBySubsiteID(ctx, subsite.ID); cfgErr == nil {
		if authGroups, agErr := s.listOwnerAuthorizedDistributableGroups(ctx, subsite); agErr == nil {
			authSet := make(map[int64]struct{}, len(authGroups))
			for _, g := range authGroups {
				authSet[g.ID] = struct{}{}
			}
			for _, cfg := range cfgs {
				if _, ok := authSet[cfg.GroupID]; ok {
					activeGroupsCount++
				}
			}
		} else {
			activeGroupsCount = len(cfgs)
		}
	}

	openTicketsCount, _ := repo.CountOpenSubsiteTickets(ctx, subsite.ID)

	var ownerBalance float64
	var twoFactorEnabled bool
	var owner *User
	if s.userRepo != nil {
		if fetched, ownerErr := s.userRepo.GetByID(ctx, subsite.OwnerUserID); ownerErr == nil && fetched != nil {
			owner = fetched
			ownerBalance = owner.Balance
			twoFactorEnabled = owner.TotpEnabled
		}
	}
	if !twoFactorEnabled && s.totpService != nil && owner != nil {
		if factors, fErr := s.totpService.LoginRequiredFactors(ctx, owner); fErr == nil && len(factors) > 0 {
			twoFactorEnabled = true
		}
	}

	cnameTarget, _, _ := s.subsiteService.ResolveCnameTarget(ctx)
	selfOperatedSummary := s.buildOwnerSelfOperatedOverviewSummary(ctx, subsite, now)
	return &SubsiteOverviewResult{
		Subsite:             subsite,
		Wallet:              wallet,
		OwnerBalance:        ownerBalance,
		Summary:             summary,
		DailyTrend:          trend,
		PrimaryDomain:       primaryDomain,
		CnameTarget:         cnameTarget,
		DomainsCount:        len(domains),
		ErroredDomainsCount: erroredDomainsCount,
		ActiveGroupsCount:   activeGroupsCount,
		OpenTicketsCount:    openTicketsCount,
		TwoFactorEnabled:    twoFactorEnabled,
		SelfOperatedSummary: selfOperatedSummary,
	}, nil
}

// --- Owner Domain Management ---

func (s *SubsiteConsoleService) AddOwnerDomain(ctx context.Context, subsite *Subsite, rawDomain string, isPrimary bool) (*SubsiteDomain, error) {
	if s == nil || s.subsiteService == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	dom, err := s.subsiteService.AddDomain(ctx, subsite.ID, rawDomain)
	if err != nil {
		return nil, err
	}
	if isPrimary {
		if err := s.repo().SetPrimaryDomain(ctx, subsite.ID, dom.ID); err != nil {
			slog.Warn("subsite add domain: failed to set primary flag", "subsite_id", subsite.ID, "domain_id", dom.ID, "error", err)
		} else {
			dom.IsPrimary = true
			s.subsiteService.InvalidateCaches(ctx)
		}
	}
	return dom, nil
}

func (s *SubsiteConsoleService) ClaimOwnerWildcardDomain(
	ctx context.Context,
	subsite *Subsite,
	prefix string,
	baseDomain string,
	isPrimary bool,
) (*SubsiteDomain, error) {
	if s == nil || s.subsiteService == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	return s.subsiteService.ClaimWildcardDomain(ctx, subsite.ID, prefix, baseDomain, isPrimary)
}

func (s *SubsiteConsoleService) SetOwnerPrimaryDomain(ctx context.Context, subsite *Subsite, domainID int64) (*SubsiteDomain, error) {
	if s == nil || s.subsiteService == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.subsiteService.SetPrimaryDomain(ctx, subsite.ID, domainID); err != nil {
		return nil, err
	}
	return s.repo().GetDomainByID(ctx, domainID)
}

func (s *SubsiteConsoleService) VerifyOwnerDomainDNS(ctx context.Context, subsite *Subsite, domainID int64) (*SubsiteDomain, bool, string, string, error) {
	if s == nil || s.subsiteService == nil || subsite == nil {
		return nil, false, "", "", ErrServiceUnavailable
	}
	updated, method, err := s.subsiteService.VerifyDomainDNS(ctx, subsite.ID, domainID)
	if err == nil {
		msg := "DNS ownership verified"
		if method != "" {
			msg = fmt.Sprintf("DNS ownership verified via %s", method)
		}
		return updated, true, "verified", msg, nil
	}
	if errors.Is(err, ErrSubsiteDomainNotVerified) {
		dom, getErr := s.repo().GetDomainByID(ctx, domainID)
		if getErr != nil || dom == nil || dom.SubsiteID != subsite.ID {
			return nil, false, "", "", ErrSubsiteDomainNotFound
		}
		if dom.Status == SubsiteDomainStatusRevoked || dom.Status == SubsiteDomainStatusDisabled {
			return dom, false, "domain_disabled", "Domain is disabled and cannot be verified", nil
		}
		cnameTarget, _, _ := s.subsiteService.ResolveCnameTarget(ctx)
		if strings.TrimSpace(cnameTarget) != "" {
			return dom, false, "dns_not_matched", fmt.Sprintf("Domain DNS does not point to %s yet; confirm CNAME/A propagation and disable CDN proxy if enabled", cnameTarget), nil
		}
		return dom, false, "txt_not_found", "DNS record not matched yet; please confirm DNS propagation and retry", nil
	}
	return nil, false, "", "", err
}

func (s *SubsiteConsoleService) CheckOwnerDomainCNAME(ctx context.Context, subsite *Subsite, domainID int64) (*SubsiteDomainCNAMECheckResult, error) {
	if s == nil || s.subsiteService == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	return s.subsiteService.CheckDomainCNAME(ctx, subsite.ID, domainID)
}

func (s *SubsiteConsoleService) CheckOwnerDomainHTTPS(ctx context.Context, subsite *Subsite, domainID int64) (*SubsiteDomainHTTPSCheckResult, error) {
	if s == nil || s.subsiteService == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	return s.subsiteService.CheckDomainHTTPS(ctx, subsite.ID, domainID)
}

// --- Owner Group Pricing ---

type SubsiteOwnerGroupView struct {
	GroupID                        int64
	GroupName                      string
	GroupDescription               string
	Platform                       string
	FloorRateMultiplier            float64
	BaseFloorRateMultiplier        float64
	OwnerDiscountRateMultiplier    *float64
	MaxRateMultiplier              float64
	RateMultiplier                 float64
	Enabled                        bool
	Configured                     bool
	DisplayName                    string
	Description                    string
	HideDescription                bool
	SortOrder                      int
	GroupAllowImageGeneration      bool
	GroupAllowBatchImageGeneration bool
	GroupImageRateIndependent      bool
	GroupImageRateMultiplier       float64
	ImageFloorRateMultiplier       float64
	GroupImagePrice1K              *float64
	GroupImagePrice2K              *float64
	GroupImagePrice4K              *float64
	AllowImageGeneration           *bool
	EffectiveAllowImageGeneration  bool
	ImageRateMultiplier            *float64
	EffectiveImageRateMultiplier   float64
	DisabledModels                 []string
	CCSPreferredModel              string
	UpdatedAt                      *time.Time
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func buildSubsiteOwnerGroupView(dg SubsiteDistributableGroup, cfg *SubsiteGroupConfig, ownerPersonalRate *float64) SubsiteOwnerGroupView {
	baseFloor := ComputeSubsiteFloorRate(dg.RateMultiplier, dg.SubsiteMinRateMultiplier)
	ownerDiscount := activeOwnerDiscountRate(baseFloor, ownerPersonalRate)
	floor := ComputeSubsiteFloorRateWithOwnerDiscount(dg.RateMultiplier, dg.SubsiteMinRateMultiplier, ownerPersonalRate)
	imageFloor := ComputeSubsiteImageFloorRateWithOwnerDiscount(dg.RateMultiplier, dg.SubsiteMinRateMultiplier, ownerPersonalRate, dg.ImageRateIndependent, dg.ImageRateMultiplier)
	item := SubsiteOwnerGroupView{
		GroupID:                        dg.ID,
		GroupName:                      dg.Name,
		GroupDescription:               dg.Description,
		Platform:                       dg.Platform,
		FloorRateMultiplier:            floor,
		BaseFloorRateMultiplier:        baseFloor,
		OwnerDiscountRateMultiplier:    ownerDiscount,
		MaxRateMultiplier:              0,
		RateMultiplier:                 floor,
		Enabled:                        false,
		DisplayName:                    dg.Name,
		Description:                    "",
		HideDescription:                false,
		SortOrder:                      0,
		GroupAllowImageGeneration:      dg.AllowImageGeneration,
		GroupAllowBatchImageGeneration: dg.AllowBatchImageGeneration,
		GroupImageRateIndependent:      dg.ImageRateIndependent,
		GroupImageRateMultiplier:       dg.ImageRateMultiplier,
		ImageFloorRateMultiplier:       imageFloor,
		GroupImagePrice1K:              cloneFloat64Ptr(dg.ImagePrice1K),
		GroupImagePrice2K:              cloneFloat64Ptr(dg.ImagePrice2K),
		GroupImagePrice4K:              cloneFloat64Ptr(dg.ImagePrice4K),
		EffectiveAllowImageGeneration:  dg.AllowImageGeneration,
	}
	if cfg != nil {
		item.Enabled = cfg.Enabled
		item.Configured = true
		if strings.TrimSpace(cfg.DisplayName) != "" {
			item.DisplayName = cfg.DisplayName
		}
		item.Description = cfg.Description
		item.HideDescription = cfg.HideDescription
		item.RateMultiplier = ComputeSubsiteEffectiveRate(floor, cfg.RateMultiplier, 0)
		item.SortOrder = cfg.SortOrder
		item.AllowImageGeneration = cloneBoolPtr(cfg.AllowImageGeneration)
		if !dg.AllowImageGeneration || (cfg.AllowImageGeneration != nil && !*cfg.AllowImageGeneration) {
			item.EffectiveAllowImageGeneration = false
		}
		if cfg.ImageRateMultiplier != nil && !math.IsNaN(*cfg.ImageRateMultiplier) && !math.IsInf(*cfg.ImageRateMultiplier, 0) && *cfg.ImageRateMultiplier > 0 {
			raw := *cfg.ImageRateMultiplier
			item.ImageRateMultiplier = &raw
		}
		item.DisabledModels = cloneStringSlice(cfg.DisabledModels)
		item.CCSPreferredModel = cfg.CCSPreferredModel
		updatedAt := cfg.UpdatedAt
		if updatedAt.IsZero() {
			updatedAt = time.Now().UTC()
		}
		item.UpdatedAt = &updatedAt
	}
	if item.ImageRateMultiplier != nil {
		item.EffectiveImageRateMultiplier = ComputeSubsiteEffectiveRate(imageFloor, *item.ImageRateMultiplier, 0)
	} else if dg.ImageRateIndependent {
		item.EffectiveImageRateMultiplier = dg.ImageRateMultiplier
	} else {
		item.EffectiveImageRateMultiplier = item.RateMultiplier
	}
	return item
}

// listOwnerAuthorizedDistributableGroups returns active distributable groups visible
// to this subsite owner. Exclusive groups (is_exclusive=true) are strictly filtered
// to those explicitly granted to subsite.OwnerUserID in user_allowed_groups (fail-closed).
func (s *SubsiteConsoleService) listOwnerAuthorizedDistributableGroups(ctx context.Context, subsite *Subsite) ([]SubsiteDistributableGroup, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	distGroups, err := repo.ListDistributableGroups(ctx)
	if err != nil {
		return nil, err
	}
	hasExclusive := false
	for _, g := range distGroups {
		if g.IsExclusive {
			hasExclusive = true
			break
		}
	}
	if !hasExclusive {
		return distGroups, nil
	}

	var ownerAllowedSet map[int64]struct{}
	if reader, ok := repo.(subsiteOwnerAllowedGroupsReader); ok {
		gids, allowErr := reader.GetUserAllowedGroupIDs(ctx, subsite.OwnerUserID)
		if allowErr != nil {
			return nil, allowErr
		}
		ownerAllowedSet = make(map[int64]struct{}, len(gids))
		for _, gid := range gids {
			if gid > 0 {
				ownerAllowedSet[gid] = struct{}{}
			}
		}
	} else if s.userRepo != nil {
		owner, ownerErr := s.userRepo.GetByID(ctx, subsite.OwnerUserID)
		if ownerErr != nil {
			return nil, ownerErr
		}
		if owner != nil {
			ownerAllowedSet = make(map[int64]struct{}, len(owner.AllowedGroups))
			for _, gid := range owner.AllowedGroups {
				if gid > 0 {
					ownerAllowedSet[gid] = struct{}{}
				}
			}
		}
	}

	filtered := make([]SubsiteDistributableGroup, 0, len(distGroups))
	for _, g := range distGroups {
		if g.IsExclusive {
			if ownerAllowedSet == nil {
				continue
			}
			if _, ok := ownerAllowedSet[g.ID]; !ok {
				continue
			}
		}
		filtered = append(filtered, g)
	}
	return filtered, nil
}

// loadOwnerPersonalGroupRates loads the subsite owner's personal group rate
// multipliers from user_group_rate_multipliers for discount-only wholesale floor
// calculation. Fails closed on DB errors when the repository supports reading them.
func (s *SubsiteConsoleService) loadOwnerPersonalGroupRates(ctx context.Context, subsite *Subsite) (map[int64]float64, error) {
	repo := s.repo()
	if repo == nil || subsite == nil || subsite.OwnerUserID <= 0 {
		return nil, nil
	}
	rateReader, ok := repo.(subsiteOwnerGroupRatesReader)
	if !ok {
		return nil, nil
	}
	rawRates, err := rateReader.GetUserGroupRateMultipliers(ctx, subsite.OwnerUserID)
	if err != nil {
		return nil, err
	}
	if len(rawRates) == 0 {
		return nil, nil
	}
	out := make(map[int64]float64, len(rawRates))
	for gid, rate := range rawRates {
		if gid > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate > 0 {
			out[gid] = rate
		}
	}
	return out, nil
}

func filterSubsiteUserSummaryAuthorizedGroups(u *SubsiteUserSummary, authorizedSet map[int64]struct{}) {
	if u == nil {
		return
	}
	if len(u.AllowedGroups) > 0 {
		filtered := make([]int64, 0, len(u.AllowedGroups))
		for _, gid := range u.AllowedGroups {
			if _, ok := authorizedSet[gid]; ok {
				filtered = append(filtered, gid)
			}
		}
		u.AllowedGroups = filtered
	}
	if len(u.GroupRates) > 0 {
		filteredRates := make(map[int64]float64, len(u.GroupRates))
		for gid, rate := range u.GroupRates {
			if _, ok := authorizedSet[gid]; ok {
				filteredRates[gid] = rate
			}
		}
		u.GroupRates = filteredRates
	}
}

type subsiteOwnerAssignableGroup struct {
	ID                       int64
	Name                     string
	Description              string
	Platform                 string
	RateMultiplier           float64
	SubsiteMinRateMultiplier *float64
	IsExclusive              bool
	IsSelfOperated           bool
	SortOrder                int
}

// SubsiteAssignableGroupView describes a group a subsite owner may assign to
// downstream users (allowed_groups allowlist or L2 per-user rate override),
// combining authorized distributable groups and active self-operated groups.
type SubsiteAssignableGroupView struct {
	GroupID                     int64    `json:"group_id"`
	GroupName                   string   `json:"group_name"`
	DisplayName                 string   `json:"display_name"`
	Platform                    string   `json:"platform"`
	FloorRateMultiplier         float64  `json:"floor_rate_multiplier"`
	BaseFloorRateMultiplier     float64  `json:"base_floor_rate_multiplier,omitempty"`
	OwnerDiscountRateMultiplier *float64 `json:"owner_discount_rate_multiplier,omitempty"`
	RateMultiplier              float64  `json:"rate_multiplier"`
	Enabled                     bool     `json:"enabled"`
	IsSelfOperated              bool     `json:"is_self_operated"`
	SortOrder                   int      `json:"sort_order"`
}

// listOwnerAssignableGroups returns the union of authorized platform distributable
// groups and active self-operated groups owned by subsite.ID. It deliberately keeps
// ListDistributableGroups untouched so wholesale pricing/caches stay isolated.
func (s *SubsiteConsoleService) listOwnerAssignableGroups(ctx context.Context, subsite *Subsite) ([]subsiteOwnerAssignableGroup, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	out := make([]subsiteOwnerAssignableGroup, 0, len(distGroups))
	seen := make(map[int64]struct{}, len(distGroups))
	for _, dg := range distGroups {
		if dg.ID <= 0 {
			continue
		}
		if _, dup := seen[dg.ID]; dup {
			continue
		}
		seen[dg.ID] = struct{}{}
		out = append(out, subsiteOwnerAssignableGroup{
			ID:                       dg.ID,
			Name:                     dg.Name,
			Description:              dg.Description,
			Platform:                 dg.Platform,
			RateMultiplier:           dg.RateMultiplier,
			SubsiteMinRateMultiplier: dg.SubsiteMinRateMultiplier,
			IsExclusive:              dg.IsExclusive,
			IsSelfOperated:           false,
		})
	}
	if scoped := s.scopedGroupRepo(); scoped != nil {
		selfGroups, sErr := scoped.ListSelfOperatedActiveBySubsite(ctx, subsite.ID)
		if sErr != nil {
			return nil, sErr
		}
		for i := range selfGroups {
			g := selfGroups[i]
			if g.ID <= 0 || g.SubsiteID == nil || *g.SubsiteID != subsite.ID {
				continue
			}
			if g.Status != StatusActive || g.IsSubscriptionType() {
				continue
			}
			if _, dup := seen[g.ID]; dup {
				continue
			}
			seen[g.ID] = struct{}{}
			out = append(out, subsiteOwnerAssignableGroup{
				ID:             g.ID,
				Name:           g.Name,
				Description:    g.Description,
				Platform:       g.Platform,
				RateMultiplier: g.RateMultiplier,
				IsExclusive:    g.IsExclusive,
				IsSelfOperated: true,
				SortOrder:      g.SortOrder,
			})
		}
	}
	return out, nil
}

// ListOwnerAssignableGroups returns owner-facing group options for downstream user
// allowlists and L2 user-specific rates (distributable + active self-operated groups).
func (s *SubsiteConsoleService) ListOwnerAssignableGroups(ctx context.Context, subsite *Subsite) ([]SubsiteAssignableGroupView, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	assignable, err := s.listOwnerAssignableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	configs, err := repo.ListGroupConfigsBySubsiteID(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	ownerRates, err := s.loadOwnerPersonalGroupRates(ctx, subsite)
	if err != nil {
		return nil, err
	}
	cfgByGroup := make(map[int64]SubsiteGroupConfig, len(configs))
	for _, cfg := range configs {
		cfgByGroup[cfg.GroupID] = cfg
	}

	out := make([]SubsiteAssignableGroupView, 0, len(assignable))
	for _, ag := range assignable {
		if ag.IsSelfOperated {
			out = append(out, SubsiteAssignableGroupView{
				GroupID:             ag.ID,
				GroupName:           ag.Name,
				DisplayName:         ag.Name,
				Platform:            ag.Platform,
				FloorRateMultiplier: 0,
				RateMultiplier:      ag.RateMultiplier,
				Enabled:             true,
				IsSelfOperated:      true,
				SortOrder:           ag.SortOrder,
			})
			continue
		}
		ownerRate := ownerPersonalRatePtr(ownerRates, ag.ID)
		baseFloor := ComputeSubsiteFloorRate(ag.RateMultiplier, ag.SubsiteMinRateMultiplier)
		floor := ComputeSubsiteFloorRateWithOwnerDiscount(ag.RateMultiplier, ag.SubsiteMinRateMultiplier, ownerRate)
		item := SubsiteAssignableGroupView{
			GroupID:                     ag.ID,
			GroupName:                   ag.Name,
			DisplayName:                 ag.Name,
			Platform:                    ag.Platform,
			FloorRateMultiplier:         floor,
			BaseFloorRateMultiplier:     baseFloor,
			OwnerDiscountRateMultiplier: activeOwnerDiscountRate(baseFloor, ownerRate),
			RateMultiplier:              floor,
			Enabled:                     false,
			IsSelfOperated:              false,
			SortOrder:                   0,
		}
		if cfg, ok := cfgByGroup[ag.ID]; ok {
			item.Enabled = cfg.Enabled
			if strings.TrimSpace(cfg.DisplayName) != "" {
				item.DisplayName = cfg.DisplayName
			}
			item.RateMultiplier = ComputeSubsiteEffectiveRate(floor, cfg.RateMultiplier, 0)
			item.SortOrder = cfg.SortOrder
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].GroupID < out[j].GroupID
	})
	return out, nil
}

func (s *SubsiteConsoleService) ownerAuthorizedGroupIDSet(ctx context.Context, subsite *Subsite) (map[int64]struct{}, error) {
	groups, err := s.listOwnerAssignableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	set := make(map[int64]struct{}, len(groups))
	for _, g := range groups {
		set[g.ID] = struct{}{}
	}
	return set, nil
}

func (s *SubsiteConsoleService) ListOwnerUsers(ctx context.Context, subsite *Subsite, filter SubsiteUserFilter) ([]SubsiteUserSummary, *pagination.PaginationResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	authSet, err := s.ownerAuthorizedGroupIDSet(ctx, subsite)
	if err != nil {
		return nil, nil, err
	}
	items, pageRes, err := repo.ListSubsiteUsers(ctx, subsite.ID, filter)
	if err != nil {
		return nil, nil, err
	}
	for i := range items {
		filterSubsiteUserSummaryAuthorizedGroups(&items[i], authSet)
	}
	return items, pageRes, nil
}

func (s *SubsiteConsoleService) GetOwnerUser(ctx context.Context, subsite *Subsite, targetUserID int64) (*SubsiteUserSummary, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	authSet, err := s.ownerAuthorizedGroupIDSet(ctx, subsite)
	if err != nil {
		return nil, err
	}
	u, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID)
	if err != nil {
		return nil, err
	}
	filterSubsiteUserSummaryAuthorizedGroups(u, authSet)
	return u, nil
}

func (s *SubsiteConsoleService) ListOwnerGroups(ctx context.Context, subsite *Subsite) ([]SubsiteOwnerGroupView, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	configs, err := repo.ListGroupConfigsBySubsiteID(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	ownerRates, err := s.loadOwnerPersonalGroupRates(ctx, subsite)
	if err != nil {
		return nil, err
	}
	cfgByGroup := make(map[int64]SubsiteGroupConfig, len(configs))
	for _, cfg := range configs {
		cfgByGroup[cfg.GroupID] = cfg
	}

	out := make([]SubsiteOwnerGroupView, 0, len(distGroups))
	for _, dg := range distGroups {
		var cfgPtr *SubsiteGroupConfig
		if cfg, ok := cfgByGroup[dg.ID]; ok {
			copied := cfg
			cfgPtr = &copied
		}
		out = append(out, buildSubsiteOwnerGroupView(dg, cfgPtr, ownerPersonalRatePtr(ownerRates, dg.ID)))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].GroupID < out[j].GroupID
	})
	return out, nil
}

type SubsiteOwnerGroupUpdateInput struct {
	Enabled                 bool
	DisplayName             string
	Description             string
	DescriptionPatch        *string
	HideDescription         *bool
	RateMultiplier          float64
	AllowImageGenerationSet bool
	AllowImageGeneration    *bool
	ImageRateMultiplierSet  bool
	ImageRateMultiplier     *float64
	DisabledModelsSet       bool
	DisabledModels          []string
	CCSPreferredModel       *string
	SortOrder               int
}

type SubsiteOwnerGroupDisplayInput struct {
	DisplayName       *string
	Description       *string
	HideDescription   *bool
	CCSPreferredModel *string
}

type SubsiteOwnerGroupBatchUpdateItem struct {
	GroupID                 int64
	Enabled                 bool
	DisplayName             string
	Description             string
	DescriptionPatch        *string
	HideDescription         *bool
	RateMultiplier          float64
	AllowImageGenerationSet bool
	AllowImageGeneration    *bool
	ImageRateMultiplierSet  bool
	ImageRateMultiplier     *float64
	DisabledModelsSet       bool
	DisabledModels          []string
	CCSPreferredModel       *string
	SortOrder               int
}

type SubsiteDistributableGroupBatchUpdateItem struct {
	GroupID                  int64
	SubsiteDistributable     bool
	SubsiteMinRateMultiplier *float64
}

type subsiteBatchGroupRepository interface {
	BatchUpsertGroupConfigs(ctx context.Context, cfgs []*SubsiteGroupConfig) error
	BatchUpdateGroupSubsiteDistribution(ctx context.Context, items []SubsiteDistributableGroupBatchUpdateItem) error
}

// SubsiteGroupSortOrderUpdate represents a single owner sort-order mutation for either
// an authorized hosted distributable group or an owned self-operated group.
type SubsiteGroupSortOrderUpdate struct {
	GroupID   int64
	SortOrder int
}

// SubsiteGroupSortOrderUpsertItem carries a validated hosted-group sort-order write
// plus its floor fallback rate when inserting a hidden default row for an unconfigured group.
type SubsiteGroupSortOrderUpsertItem struct {
	GroupID               int64
	SortOrder             int
	DefaultRateMultiplier float64
}

type subsiteGroupSortOrderRepository interface {
	BatchUpsertGroupSortOrders(ctx context.Context, subsiteID int64, items []SubsiteGroupSortOrderUpsertItem) error
}

func validateSubsiteGroupSortOrder(sortOrder int) error {
	if sortOrder < 0 || sortOrder > subsiteMaxGroupSortOrder {
		return infraerrors.BadRequest("INVALID_SORT_ORDER", fmt.Sprintf("sort_order must be between 0 and %d", subsiteMaxGroupSortOrder))
	}
	return nil
}

func resolveOwnerGroupDescriptionFields(descPatch *string, legacyDesc string, hidePatch *bool, existing *SubsiteGroupConfig) (string, bool) {
	desc := ""
	hide := false
	if existing != nil {
		desc = existing.Description
		hide = existing.HideDescription
	}
	hasExplicitDesc := false
	if descPatch != nil {
		desc = SanitizeSubsitePlainText(*descPatch, 500)
		hasExplicitDesc = true
	} else if legacyDesc != "" {
		desc = SanitizeSubsitePlainText(legacyDesc, 500)
		hasExplicitDesc = true
	}
	if hidePatch != nil {
		hide = *hidePatch
	} else if hasExplicitDesc && desc != "" {
		hide = false
	}
	return desc, hide
}

func resolveOwnerGroupImageFields(
	target SubsiteDistributableGroup,
	ownerPersonalRate *float64,
	allowSet bool,
	allowVal *bool,
	rateSet bool,
	rateVal *float64,
	existing *SubsiteGroupConfig,
) (*bool, *float64, error) {
	var resolvedAllow *bool
	var resolvedRate *float64
	if existing != nil {
		resolvedAllow = cloneBoolPtr(existing.AllowImageGeneration)
		resolvedRate = cloneFloat64Ptr(existing.ImageRateMultiplier)
	}
	if allowSet {
		if allowVal == nil {
			resolvedAllow = nil
		} else {
			if *allowVal && !target.AllowImageGeneration {
				return nil, nil, infraerrors.BadRequest("SUBSITE_IMAGE_GENERATION_NOT_SUPPORTED", "image generation is disabled on the main-site group")
			}
			v := *allowVal
			resolvedAllow = &v
		}
	}
	if rateSet {
		if rateVal == nil {
			resolvedRate = nil
		} else {
			if !target.AllowImageGeneration {
				return nil, nil, infraerrors.BadRequest("SUBSITE_IMAGE_GENERATION_NOT_SUPPORTED", "image generation is disabled on the main-site group")
			}
			imageFloor := ComputeSubsiteImageFloorRateWithOwnerDiscount(target.RateMultiplier, target.SubsiteMinRateMultiplier, ownerPersonalRate, target.ImageRateIndependent, target.ImageRateMultiplier)
			v := *rateVal
			if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v < imageFloor-1e-9 || v > subsiteMaxDBRateMultiplier {
				return nil, nil, ErrSubsiteRateOutOfBounds
			}
			resolvedRate = &v
		}
	}
	return resolvedAllow, resolvedRate, nil
}

func resolveOwnerGroupDisabledModels(
	disabledSet bool,
	raw []string,
	existing *SubsiteGroupConfig,
) ([]string, error) {
	if disabledSet {
		return NormalizeSubsiteDisabledModels(raw)
	}
	if existing != nil {
		return cloneStringSlice(existing.DisabledModels), nil
	}
	return nil, nil
}

func resolveOwnerGroupCCSPreferredModel(
	patch *string,
	existing *SubsiteGroupConfig,
) (string, bool, error) {
	if patch != nil {
		normalized, err := NormalizeCCSPreferredModel(*patch)
		if err != nil {
			return "", false, err
		}
		return normalized, true, nil
	}
	if existing != nil {
		return existing.CCSPreferredModel, false, nil
	}
	return "", false, nil
}

// GetOwnerGroupAvailableModels returns the sorted, deduplicated list of concrete
// model IDs available on a distributable group authorized for this subsite owner.
// Respects main-site Group.ModelAllowlist and never exposes unauthorized exclusive groups.
func (s *SubsiteConsoleService) GetOwnerGroupAvailableModels(ctx context.Context, subsite *Subsite, groupID int64) ([]string, error) {
	return s.GetOwnerGroupAvailableModelsWithChannel(ctx, subsite, groupID, nil)
}

// GetOwnerGroupAvailableModelsWithChannel enriches group model candidates with
// active channel supported models when channelSvc is available. It supports both
// authorized main-site distributable groups and the subsite owner's own active
// self-operated groups.
func (s *SubsiteConsoleService) GetOwnerGroupAvailableModelsWithChannel(ctx context.Context, subsite *Subsite, groupID int64, channelSvc *ChannelService) ([]string, error) {
	if s.repo() == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	var target *SubsiteDistributableGroup
	for i := range distGroups {
		if distGroups[i].ID == groupID {
			target = &distGroups[i]
			break
		}
	}

	var (
		platform       string
		group          *Group
		isSelfOperated bool
	)
	if target != nil {
		platform = strings.TrimSpace(target.Platform)
		if s.schedulerSnapshot != nil {
			if g, gErr := s.schedulerSnapshot.GetGroupByIDLite(ctx, groupID); gErr == nil && g != nil {
				group = g
			}
		}
		if group == nil && s.groupRepo != nil {
			if g, gErr := s.groupRepo.GetByIDLite(ctx, groupID); gErr == nil && g != nil {
				group = g
			}
		}
	} else {
		// Fallback for the subsite owner's own active self-operated group.
		// Query groupRepo directly (rather than schedulerSnapshot) so ownership and status are authoritative.
		if s.groupRepo != nil {
			if g, gErr := s.groupRepo.GetByIDLite(ctx, groupID); gErr == nil && g != nil &&
				g.Status == StatusActive && g.SubsiteID != nil && *g.SubsiteID == subsite.ID {
				group = g
				platform = strings.TrimSpace(g.Platform)
				isSelfOperated = true
			}
		}
		if !isSelfOperated {
			return nil, ErrSubsiteGroupNotDistributable
		}
	}

	seen := make(map[string]struct{})
	candidates := make([]string, 0)
	add := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" || strings.Contains(model, "*") {
			return
		}
		if platform == PlatformDeepseek && IsDeepSeekToolAlias(model) {
			return
		}
		key := strings.ToLower(model)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, model)
	}

	var (
		matchedAccounts  []Account
		closedByPlatform = make(map[string][]string)
		openPlatforms    = make(map[string]bool)
		allClosed        bool
		allClosedModels  []string
	)
	if s.accountRepo != nil {
		if accounts, accErr := s.accountRepo.ListSchedulableByGroupID(ctx, groupID); accErr == nil {
			byAccPlatform := make(map[string][]Account)
			for i := range accounts {
				acc := accounts[i]
				if platform == PlatformComposite {
					if !isConcreteRequestPlatform(acc.Platform) {
						continue
					}
				} else if platform == PlatformGemini {
					if acc.Platform != PlatformGemini && acc.Platform != PlatformAntigravity && !isOpenAICompatibleUpstreamPlatform(acc.Platform) {
						continue
					}
				} else if platform == PlatformAnthropic {
					if acc.Platform != PlatformAnthropic && acc.Platform != PlatformAntigravity && !isOpenAICompatibleUpstreamPlatform(acc.Platform) {
						continue
					}
				} else if acc.Platform != platform {
					continue
				}
				matchedAccounts = append(matchedAccounts, acc)
				byAccPlatform[acc.Platform] = append(byAccPlatform[acc.Platform], acc)
			}
			if len(matchedAccounts) > 0 {
				hasOpenPlatform := false
				for accPlat, platAccs := range byAccPlatform {
					models, closed := modelsFromSchedulableAccountsWithState(platAccs, accPlat)
					for _, model := range models {
						add(model)
					}
					if closed {
						closedByPlatform[accPlat] = models
						allClosedModels = append(allClosedModels, models...)
					} else {
						hasOpenPlatform = true
						openPlatforms[accPlat] = true
					}
				}
				allClosed = !hasOpenPlatform
			}
		}
	}

	if channelSvc != nil {
		if ch, chErr := channelSvc.GetChannelForGroup(ctx, groupID); chErr == nil && ch != nil && ch.Status == StatusActive {
			channelMatchesScope := (!isSelfOperated && ch.SubsiteID == nil) ||
				(isSelfOperated && ch.SubsiteID != nil && *ch.SubsiteID == subsite.ID)
			if channelMatchesScope {
				for _, m := range ch.SupportedModels() {
					if platform == PlatformComposite {
						if !isConcreteRequestPlatform(m.Platform) {
							continue
						}
						if len(matchedAccounts) > 0 {
							if closedModels, isClosed := closedByPlatform[m.Platform]; isClosed {
								if !channelModelAllowedByClosedAccounts(ch, m.Platform, m.Name, closedModels) {
									continue
								}
							} else if !openPlatforms[m.Platform] {
								continue
							}
						}
					} else {
						if m.Platform != platform {
							continue
						}
						if allClosed && !channelModelAllowedByClosedAccounts(ch, m.Platform, m.Name, allClosedModels) {
							continue
						}
					}
					add(m.Name)
				}
			}
		}
	}

	switch platform {
	case PlatformComposite:
		if len(matchedAccounts) == 0 {
			for _, model := range defaultModelsListCandidateIDs(platform) {
				add(model)
			}
		} else {
			for accPlat, closedModels := range closedByPlatform {
				for _, model := range defaultModelsListCandidateIDs(accPlat) {
					if modelsAdmitRequestedModel(closedModels, model) {
						add(model)
					}
				}
			}
			for accPlat := range openPlatforms {
				for _, model := range defaultModelsListCandidateIDs(accPlat) {
					add(model)
				}
			}
		}
	case PlatformOpenAI, PlatformAnthropic, PlatformGemini, PlatformAntigravity, PlatformGrok, PlatformTypeSafe:
		for _, model := range defaultModelsListCandidateIDs(platform) {
			if allClosed && !modelsAdmitRequestedModel(allClosedModels, model) {
				continue
			}
			add(model)
		}
	}

	if group != nil && group.ModelAllowlistEnabled() {
		candidates = group.ModelAllowlist.FilterForListing(candidates)
	}
	sort.Slice(candidates, func(i, j int) bool {
		li, lj := strings.ToLower(candidates[i]), strings.ToLower(candidates[j])
		if li != lj {
			return li < lj
		}
		return candidates[i] < candidates[j]
	})
	if candidates == nil {
		return []string{}, nil
	}
	return candidates, nil
}

type subsiteDistributionRevokeRepository interface {
	UpdateGroupSubsiteDistributionWithRevoke(ctx context.Context, groupID int64, distributable bool, minRateMultiplier *float64) ([]int64, error)
	BatchUpdateGroupSubsiteDistributionWithRevoke(ctx context.Context, items []SubsiteDistributableGroupBatchUpdateItem) ([]int64, error)
}

// SubsiteTicketAttachmentRepository is an optional SubsiteRepository extension
// providing tenant-scoped ticket image storage and attachment-aware mutations.
type SubsiteTicketAttachmentRepository interface {
	UploadSubsiteTicketAttachment(ctx context.Context, subsiteID, ownerUserID int64, record ticket.TicketAttachmentRecord) (*ticket.TicketAttachment, error)
	GetSubsiteTicketAttachment(ctx context.Context, subsiteID, ownerUserID, ticketID, attachmentID int64) (*ticket.TicketAttachmentContent, error)
	DeletePendingSubsiteTicketAttachment(ctx context.Context, subsiteID, ownerUserID, attachmentID int64) error
	CreateSubsiteOwnerTicketWithAttachments(ctx context.Context, subsiteID, ownerUserID int64, subject, content, priority string, attachmentIDs []int64, imageOnly bool) (*SubsiteTicketDetail, error)
	ReplySubsiteTicketWithAttachments(ctx context.Context, subsiteID, ownerUserID, ticketID int64, content string, attachmentIDs []int64, imageOnly bool) (*SubsiteTicketMessageItem, error)
}

func computeSubsiteGroupPriceChange(
	subsite *Subsite,
	target SubsiteDistributableGroup,
	existingByGroup map[int64]SubsiteGroupConfig,
	cfg *SubsiteGroupConfig,
	floor, maxMarkup float64,
) (SubsiteGroupPriceChangeInput, bool) {
	if subsite == nil || cfg == nil || !cfg.Enabled {
		return SubsiteGroupPriceChangeInput{}, false
	}
	if subsite.Status != "" && subsite.Status != SubsiteStatusActive {
		return SubsiteGroupPriceChangeInput{}, false
	}
	var wasVisible bool
	var oldEffective float64
	if existing, ok := existingByGroup[target.ID]; ok {
		wasVisible = existing.Enabled
		oldEffective = ComputeSubsiteEffectiveRate(floor, existing.RateMultiplier, maxMarkup)
	} else {
		// Unconfigured distributable groups are hidden by default even when the
		// subsite has no group configs yet, so enabling them for the first time
		// must never emit a price-change diff against the wholesale floor.
		wasVisible = false
	}
	newEffective := ComputeSubsiteEffectiveRate(floor, cfg.RateMultiplier, maxMarkup)
	if !wasVisible || !floatDiffers(oldEffective, newEffective) {
		return SubsiteGroupPriceChangeInput{}, false
	}
	displayName := cfg.DisplayName
	if displayName == "" {
		displayName = target.Name
	}
	return SubsiteGroupPriceChangeInput{
		SubsiteID: subsite.ID,
		GroupID:   target.ID,
		GroupName: displayName,
		Platform:  target.Platform,
		OldRate:   oldEffective,
		NewRate:   newEffective,
	}, true
}

func (s *SubsiteConsoleService) dispatchSubsiteGroupPriceChanges(ctx context.Context, changes []SubsiteGroupPriceChangeInput) {
	if s == nil || s.groupPriceChangeNotifier == nil || len(changes) == 0 {
		return
	}
	for _, change := range changes {
		func(ch SubsiteGroupPriceChangeInput) {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("panic dispatching subsite group price change",
						"subsite_id", ch.SubsiteID, "group_id", ch.GroupID, "recover", r)
				}
			}()
			s.groupPriceChangeNotifier.NotifySubsiteGroupPriceChanged(ctx, ch)
		}(change)
	}
}

func (s *SubsiteConsoleService) UpdateOwnerGroup(ctx context.Context, subsite *Subsite, groupID int64, input SubsiteOwnerGroupUpdateInput) (*SubsiteOwnerGroupView, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	var target *SubsiteDistributableGroup
	for i := range distGroups {
		if distGroups[i].ID == groupID {
			target = &distGroups[i]
			break
		}
	}
	if target == nil {
		return nil, ErrSubsiteGroupNotDistributable
	}

	ownerRates, err := s.loadOwnerPersonalGroupRates(ctx, subsite)
	if err != nil {
		return nil, err
	}
	ownerRate := ownerPersonalRatePtr(ownerRates, target.ID)
	floor := ComputeSubsiteFloorRateWithOwnerDiscount(target.RateMultiplier, target.SubsiteMinRateMultiplier, ownerRate)
	if math.IsNaN(input.RateMultiplier) || math.IsInf(input.RateMultiplier, 0) ||
		input.RateMultiplier < floor-1e-9 || input.RateMultiplier <= 0 ||
		input.RateMultiplier > subsiteMaxDBRateMultiplier {
		return nil, ErrSubsiteRateOutOfBounds
	}
	if err := validateSubsiteGroupSortOrder(input.SortOrder); err != nil {
		return nil, err
	}

	needsPreserve := (input.DescriptionPatch == nil && input.Description == "") ||
		input.HideDescription == nil ||
		!input.AllowImageGenerationSet ||
		!input.ImageRateMultiplierSet ||
		!input.DisabledModelsSet ||
		input.CCSPreferredModel == nil
	var (
		existingByGroup map[int64]SubsiteGroupConfig
		existingCfg     *SubsiteGroupConfig
		priceChange     SubsiteGroupPriceChangeInput
		shouldNotify    bool
	)
	if needsPreserve || s.groupPriceChangeNotifier != nil {
		if existingCfgs, cfgErr := repo.ListGroupConfigsBySubsiteID(ctx, subsite.ID); cfgErr != nil {
			if needsPreserve {
				return nil, cfgErr
			}
			slog.Warn("subsite group update: failed to snapshot prior configs for group watch",
				"subsite_id", subsite.ID, "group_id", groupID, "error", cfgErr)
		} else {
			existingByGroup = make(map[int64]SubsiteGroupConfig, len(existingCfgs))
			for _, ec := range existingCfgs {
				existingByGroup[ec.GroupID] = ec
			}
			if ec, ok := existingByGroup[groupID]; ok {
				copied := ec
				existingCfg = &copied
			}
		}
	}

	resolvedDesc, resolvedHide := resolveOwnerGroupDescriptionFields(input.DescriptionPatch, input.Description, input.HideDescription, existingCfg)
	resolvedAllowImage, resolvedImageRate, imgErr := resolveOwnerGroupImageFields(
		*target,
		ownerRate,
		input.AllowImageGenerationSet,
		input.AllowImageGeneration,
		input.ImageRateMultiplierSet,
		input.ImageRateMultiplier,
		existingCfg,
	)
	if imgErr != nil {
		return nil, imgErr
	}
	resolvedDisabledModels, disabledErr := resolveOwnerGroupDisabledModels(
		input.DisabledModelsSet,
		input.DisabledModels,
		existingCfg,
	)
	if disabledErr != nil {
		return nil, disabledErr
	}
	resolvedCCSPreferredModel, ccsModelSet, ccsModelErr := resolveOwnerGroupCCSPreferredModel(
		input.CCSPreferredModel,
		existingCfg,
	)
	if ccsModelErr != nil {
		return nil, ccsModelErr
	}
	cfg := &SubsiteGroupConfig{
		SubsiteID:               subsite.ID,
		GroupID:                 groupID,
		Enabled:                 input.Enabled,
		DisplayName:             SanitizeSubsitePlainText(input.DisplayName, 120),
		Description:             resolvedDesc,
		HideDescription:         resolvedHide,
		RateMultiplier:          input.RateMultiplier,
		AllowImageGeneration:    resolvedAllowImage,
		ImageRateMultiplier:     resolvedImageRate,
		DisabledModels:          resolvedDisabledModels,
		CCSPreferredModel:       resolvedCCSPreferredModel,
		AllowImageGenerationSet: input.AllowImageGenerationSet,
		ImageRateMultiplierSet:  input.ImageRateMultiplierSet,
		DisabledModelsSet:       input.DisabledModelsSet,
		CCSPreferredModelSet:    ccsModelSet,
		SortOrder:               input.SortOrder,
	}

	if existingByGroup != nil && s.groupPriceChangeNotifier != nil {
		priceChange, shouldNotify = computeSubsiteGroupPriceChange(subsite, *target, existingByGroup, cfg, floor, 0)
	}

	if err := repo.UpsertGroupConfig(ctx, cfg); err != nil {
		return nil, err
	}
	s.subsiteService.InvalidateCaches(ctx)

	view := buildSubsiteOwnerGroupView(*target, cfg, ownerRate)
	if shouldNotify {
		priceChange.UpdatedAt = *view.UpdatedAt
		s.dispatchSubsiteGroupPriceChanges(ctx, []SubsiteGroupPriceChangeInput{priceChange})
	}
	return &view, nil
}

// UpdateOwnerGroupDisplayName updates only the subsite custom display_name for groupID
// without overwriting rate_multiplier, enabled, description, hide_description, or sort_order.
func (s *SubsiteConsoleService) UpdateOwnerGroupDisplayName(ctx context.Context, subsite *Subsite, groupID int64, rawDisplayName string) (*SubsiteOwnerGroupView, error) {
	return s.UpdateOwnerGroupDisplay(ctx, subsite, groupID, SubsiteOwnerGroupDisplayInput{
		DisplayName: &rawDisplayName,
	})
}

// UpdateOwnerGroupDisplay selectively updates display metadata (display_name, description,
// hide_description) on subsite_group_configs without overwriting rate_multiplier, enabled,
// sort_order, or unspecified display columns.
func (s *SubsiteConsoleService) UpdateOwnerGroupDisplay(ctx context.Context, subsite *Subsite, groupID int64, input SubsiteOwnerGroupDisplayInput) (*SubsiteOwnerGroupView, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if input.DisplayName == nil && input.Description == nil && input.HideDescription == nil && input.CCSPreferredModel == nil {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "at least one display field must be provided")
	}
	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	var target *SubsiteDistributableGroup
	for i := range distGroups {
		if distGroups[i].ID == groupID {
			target = &distGroups[i]
			break
		}
	}
	if target == nil {
		return nil, ErrSubsiteGroupNotDistributable
	}

	ownerRates, err := s.loadOwnerPersonalGroupRates(ctx, subsite)
	if err != nil {
		return nil, err
	}
	ownerRate := ownerPersonalRatePtr(ownerRates, target.ID)
	floor := ComputeSubsiteFloorRateWithOwnerDiscount(target.RateMultiplier, target.SubsiteMinRateMultiplier, ownerRate)
	patch := SubsiteGroupDisplayPatch{}
	if input.DisplayName != nil {
		sanitizedName := SanitizeSubsitePlainText(*input.DisplayName, 120)
		patch.DisplayName = &sanitizedName
	}
	if input.Description != nil {
		sanitizedDesc := SanitizeSubsitePlainText(*input.Description, 500)
		patch.Description = &sanitizedDesc
	}
	if input.HideDescription != nil {
		hide := *input.HideDescription
		patch.HideDescription = &hide
	} else if patch.Description != nil && *patch.Description != "" {
		// Setting a non-empty custom description implicitly un-hides so it takes effect immediately.
		hide := false
		patch.HideDescription = &hide
	}
	if input.CCSPreferredModel != nil {
		normalizedModel, mErr := NormalizeCCSPreferredModel(*input.CCSPreferredModel)
		if mErr != nil {
			return nil, mErr
		}
		patch.CCSPreferredModel = &normalizedModel
	}

	var cfg *SubsiteGroupConfig
	if displayRepo, ok := repo.(SubsiteGroupDisplayRepository); ok {
		cfg, err = displayRepo.UpsertGroupDisplay(ctx, subsite.ID, groupID, patch, floor)
		if err != nil {
			return nil, err
		}
	} else {
		existingCfgs, listErr := repo.ListGroupConfigsBySubsiteID(ctx, subsite.ID)
		if listErr != nil && !errors.Is(listErr, ErrSubsiteNotFound) {
			return nil, listErr
		}
		var existing *SubsiteGroupConfig
		for i := range existingCfgs {
			if existingCfgs[i].GroupID == groupID {
				copied := existingCfgs[i]
				existing = &copied
				break
			}
		}
		if existing != nil {
			cfg = existing
		} else {
			cfg = &SubsiteGroupConfig{
				SubsiteID:       subsite.ID,
				GroupID:         groupID,
				Enabled:         false,
				DisplayName:     "",
				Description:     "",
				HideDescription: false,
				RateMultiplier:  floor,
				SortOrder:       0,
			}
		}
		if patch.DisplayName != nil {
			cfg.DisplayName = *patch.DisplayName
		}
		if patch.Description != nil {
			cfg.Description = *patch.Description
		}
		if patch.HideDescription != nil {
			cfg.HideDescription = *patch.HideDescription
		}
		if patch.CCSPreferredModel != nil {
			cfg.CCSPreferredModel = *patch.CCSPreferredModel
			cfg.CCSPreferredModelSet = true
		}
		if err := repo.UpsertGroupConfig(ctx, cfg); err != nil {
			return nil, err
		}
	}
	s.subsiteService.InvalidateCaches(ctx)

	view := buildSubsiteOwnerGroupView(*target, cfg, ownerRate)
	return &view, nil
}

func (s *SubsiteConsoleService) BatchUpdateOwnerGroups(ctx context.Context, subsite *Subsite, items []SubsiteOwnerGroupBatchUpdateItem) error {
	_, err := s.BatchUpdateOwnerGroupsWithViews(ctx, subsite, items)
	return err
}

// BatchUpdateOwnerGroupsWithViews persists the batch group update and builds
// the refreshed group views from the already-validated distributable groups,
// owner personal rates, and committed configs so a committed batch is never
// reported as a failed save by a redundant post-commit read.
func (s *SubsiteConsoleService) BatchUpdateOwnerGroupsWithViews(ctx context.Context, subsite *Subsite, items []SubsiteOwnerGroupBatchUpdateItem) ([]SubsiteOwnerGroupView, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if len(items) == 0 {
		return nil, infraerrors.BadRequest("EMPTY_BATCH", "items must not be empty")
	}
	if len(items) > subsiteMaxGroupBatchSize {
		return nil, infraerrors.BadRequest("BATCH_TOO_LARGE", fmt.Sprintf("items count exceeds maximum %d", subsiteMaxGroupBatchSize))
	}

	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	ownerRates, err := s.loadOwnerPersonalGroupRates(ctx, subsite)
	if err != nil {
		return nil, err
	}
	distByID := make(map[int64]SubsiteDistributableGroup, len(distGroups))
	for _, g := range distGroups {
		distByID[g.ID] = g
	}

	existingCfgs, cfgErr := repo.ListGroupConfigsBySubsiteID(ctx, subsite.ID)
	if cfgErr != nil {
		return nil, cfgErr
	}
	existingByGroup := make(map[int64]SubsiteGroupConfig, len(existingCfgs))
	for _, ec := range existingCfgs {
		existingByGroup[ec.GroupID] = ec
	}
	hasExistingSnapshot := true

	seen := make(map[int64]struct{}, len(items))
	cfgs := make([]*SubsiteGroupConfig, 0, len(items))
	pendingPriceChanges := make([]SubsiteGroupPriceChangeInput, 0)
	for _, item := range items {
		if item.GroupID <= 0 {
			return nil, ErrSubsiteGroupNotDistributable
		}
		if _, dup := seen[item.GroupID]; dup {
			return nil, infraerrors.BadRequest("DUPLICATE_GROUP_ID", fmt.Sprintf("duplicate group_id %d in batch", item.GroupID))
		}
		seen[item.GroupID] = struct{}{}

		target, ok := distByID[item.GroupID]
		if !ok {
			return nil, ErrSubsiteGroupNotDistributable
		}
		ownerRate := ownerPersonalRatePtr(ownerRates, target.ID)
		floor := ComputeSubsiteFloorRateWithOwnerDiscount(target.RateMultiplier, target.SubsiteMinRateMultiplier, ownerRate)
		if math.IsNaN(item.RateMultiplier) || math.IsInf(item.RateMultiplier, 0) ||
			item.RateMultiplier < floor-1e-9 || item.RateMultiplier <= 0 ||
			item.RateMultiplier > subsiteMaxDBRateMultiplier {
			return nil, ErrSubsiteRateOutOfBounds
		}
		if err := validateSubsiteGroupSortOrder(item.SortOrder); err != nil {
			return nil, err
		}
		var existingPtr *SubsiteGroupConfig
		if ec, exists := existingByGroup[item.GroupID]; exists {
			copied := ec
			existingPtr = &copied
		}
		resolvedDesc, resolvedHide := resolveOwnerGroupDescriptionFields(item.DescriptionPatch, item.Description, item.HideDescription, existingPtr)
		resolvedAllowImage, resolvedImageRate, imgErr := resolveOwnerGroupImageFields(
			target,
			ownerRate,
			item.AllowImageGenerationSet,
			item.AllowImageGeneration,
			item.ImageRateMultiplierSet,
			item.ImageRateMultiplier,
			existingPtr,
		)
		if imgErr != nil {
			return nil, imgErr
		}
		resolvedDisabledModels, disabledErr := resolveOwnerGroupDisabledModels(
			item.DisabledModelsSet,
			item.DisabledModels,
			existingPtr,
		)
		if disabledErr != nil {
			return nil, disabledErr
		}
		resolvedCCSPreferredModel, ccsModelSet, ccsModelErr := resolveOwnerGroupCCSPreferredModel(
			item.CCSPreferredModel,
			existingPtr,
		)
		if ccsModelErr != nil {
			return nil, ccsModelErr
		}
		cfg := &SubsiteGroupConfig{
			SubsiteID:               subsite.ID,
			GroupID:                 item.GroupID,
			Enabled:                 item.Enabled,
			DisplayName:             SanitizeSubsitePlainText(item.DisplayName, 120),
			Description:             resolvedDesc,
			HideDescription:         resolvedHide,
			RateMultiplier:          item.RateMultiplier,
			AllowImageGeneration:    resolvedAllowImage,
			ImageRateMultiplier:     resolvedImageRate,
			DisabledModels:          resolvedDisabledModels,
			CCSPreferredModel:       resolvedCCSPreferredModel,
			AllowImageGenerationSet: item.AllowImageGenerationSet,
			ImageRateMultiplierSet:  item.ImageRateMultiplierSet,
			DisabledModelsSet:       item.DisabledModelsSet,
			CCSPreferredModelSet:    ccsModelSet,
			SortOrder:               item.SortOrder,
		}
		cfgs = append(cfgs, cfg)
		if hasExistingSnapshot && s.groupPriceChangeNotifier != nil {
			if change, shouldNotify := computeSubsiteGroupPriceChange(subsite, target, existingByGroup, cfg, floor, 0); shouldNotify {
				pendingPriceChanges = append(pendingPriceChanges, change)
			}
		}
	}

	if batchRepo, ok := repo.(subsiteBatchGroupRepository); ok {
		if err := batchRepo.BatchUpsertGroupConfigs(ctx, cfgs); err != nil {
			return nil, err
		}
	} else {
		for _, cfg := range cfgs {
			if err := repo.UpsertGroupConfig(ctx, cfg); err != nil {
				return nil, err
			}
		}
	}
	s.subsiteService.InvalidateCaches(ctx)
	committedAt := time.Now().UTC()
	if len(pendingPriceChanges) > 0 {
		cfgUpdatedAt := make(map[int64]time.Time, len(cfgs))
		for _, cfg := range cfgs {
			if !cfg.UpdatedAt.IsZero() {
				cfgUpdatedAt[cfg.GroupID] = cfg.UpdatedAt
			}
		}
		for i := range pendingPriceChanges {
			if ts, ok := cfgUpdatedAt[pendingPriceChanges[i].GroupID]; ok {
				pendingPriceChanges[i].UpdatedAt = ts
			} else {
				pendingPriceChanges[i].UpdatedAt = committedAt
			}
		}
		s.dispatchSubsiteGroupPriceChanges(ctx, pendingPriceChanges)
	}

	mergedByGroup := make(map[int64]SubsiteGroupConfig, len(existingByGroup)+len(cfgs))
	for gid, ec := range existingByGroup {
		mergedByGroup[gid] = ec
	}
	for _, cfg := range cfgs {
		copied := *cfg
		if copied.UpdatedAt.IsZero() {
			copied.UpdatedAt = committedAt
		}
		mergedByGroup[cfg.GroupID] = copied
	}
	out := make([]SubsiteOwnerGroupView, 0, len(distGroups))
	for _, dg := range distGroups {
		var cfgPtr *SubsiteGroupConfig
		if cfg, ok := mergedByGroup[dg.ID]; ok {
			copied := cfg
			cfgPtr = &copied
		}
		out = append(out, buildSubsiteOwnerGroupView(dg, cfgPtr, ownerPersonalRatePtr(ownerRates, dg.ID)))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].GroupID < out[j].GroupID
	})
	return out, nil
}

// UpdateOwnerGroupSortOrders atomically updates sort_order across both authorized hosted
// distributable groups (subsite_group_configs.sort_order) and owned self-operated groups
// (groups.sort_order). Fails closed before writing if any group_id is unauthorized or invalid.
func (s *SubsiteConsoleService) UpdateOwnerGroupSortOrders(
	ctx context.Context,
	subsite *Subsite,
	updates []SubsiteGroupSortOrderUpdate,
) (int, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return 0, ErrServiceUnavailable
	}
	if len(updates) == 0 {
		return 0, infraerrors.BadRequest("INVALID_REQUEST", "updates must not be empty")
	}
	if len(updates) > subsiteMaxGroupBatchSize {
		return 0, infraerrors.BadRequest("INVALID_REQUEST", fmt.Sprintf("updates cannot exceed %d entries", subsiteMaxGroupBatchSize))
	}

	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return 0, err
	}
	distByID := make(map[int64]SubsiteDistributableGroup, len(distGroups))
	for _, dg := range distGroups {
		distByID[dg.ID] = dg
	}

	// Lazily load owner's self-operated groups only when an update references a non-hosted group ID.
	var (
		selfGroupsLoaded bool
		selfGroupByID    map[int64]Group
	)
	loadSelfGroups := func() error {
		if selfGroupsLoaded {
			return nil
		}
		selfGroupsLoaded = true
		selfGroupByID = make(map[int64]Group)
		scoped := s.scopedGroupRepo()
		if scoped == nil {
			return nil
		}
		for page := 1; page <= 20; page++ {
			pageItems, pageRes, listErr := scoped.ListBySubsiteID(
				ctx,
				subsite.ID,
				pagination.PaginationParams{Page: page, PageSize: 100},
				"", "", "",
			)
			if listErr != nil {
				return listErr
			}
			for _, g := range pageItems {
				if g.ID > 0 && g.SubsiteID != nil && *g.SubsiteID == subsite.ID {
					selfGroupByID[g.ID] = g
				}
			}
			if len(pageItems) == 0 || pageRes == nil || page >= pageRes.Pages {
				break
			}
		}
		return nil
	}

	seen := make(map[int64]struct{}, len(updates))
	hostedPlan := make([]SubsiteGroupSortOrderUpdate, 0, len(updates))
	selfOpPlan := make([]GroupSortOrderUpdate, 0)
	for _, u := range updates {
		if u.GroupID <= 0 {
			return 0, ErrSubsiteGroupNotDistributable
		}
		if err := validateSubsiteGroupSortOrder(u.SortOrder); err != nil {
			return 0, err
		}
		if _, dup := seen[u.GroupID]; dup {
			return 0, infraerrors.BadRequest("DUPLICATE_GROUP_ID", fmt.Sprintf("duplicate group_id %d in sort order updates", u.GroupID))
		}
		seen[u.GroupID] = struct{}{}

		if _, isHosted := distByID[u.GroupID]; isHosted {
			hostedPlan = append(hostedPlan, u)
			continue
		}
		if err := loadSelfGroups(); err != nil {
			return 0, err
		}
		if _, isSelfOp := selfGroupByID[u.GroupID]; isSelfOp {
			selfOpPlan = append(selfOpPlan, GroupSortOrderUpdate{
				ID:        u.GroupID,
				SortOrder: u.SortOrder,
			})
			continue
		}
		return 0, ErrSubsiteGroupNotDistributable
	}

	if len(hostedPlan) > 0 {
		ownerRates, rateErr := s.loadOwnerPersonalGroupRates(ctx, subsite)
		if rateErr != nil {
			return 0, rateErr
		}
		if sortRepo, ok := repo.(subsiteGroupSortOrderRepository); ok {
			upsertItems := make([]SubsiteGroupSortOrderUpsertItem, 0, len(hostedPlan))
			for _, u := range hostedPlan {
				target := distByID[u.GroupID]
				floor := ComputeSubsiteFloorRateWithOwnerDiscount(
					target.RateMultiplier,
					target.SubsiteMinRateMultiplier,
					ownerPersonalRatePtr(ownerRates, target.ID),
				)
				upsertItems = append(upsertItems, SubsiteGroupSortOrderUpsertItem{
					GroupID:               u.GroupID,
					SortOrder:             u.SortOrder,
					DefaultRateMultiplier: floor,
				})
			}
			if err := sortRepo.BatchUpsertGroupSortOrders(ctx, subsite.ID, upsertItems); err != nil {
				return 0, err
			}
		} else {
			existingCfgs, cfgErr := repo.ListGroupConfigsBySubsiteID(ctx, subsite.ID)
			if cfgErr != nil {
				return 0, cfgErr
			}
			existingByGroup := make(map[int64]SubsiteGroupConfig, len(existingCfgs))
			for _, ec := range existingCfgs {
				existingByGroup[ec.GroupID] = ec
			}
			for _, u := range hostedPlan {
				var cfg SubsiteGroupConfig
				if ec, ok := existingByGroup[u.GroupID]; ok {
					cfg = ec
					cfg.SortOrder = u.SortOrder
				} else {
					target := distByID[u.GroupID]
					floor := ComputeSubsiteFloorRateWithOwnerDiscount(
						target.RateMultiplier,
						target.SubsiteMinRateMultiplier,
						ownerPersonalRatePtr(ownerRates, target.ID),
					)
					cfg = SubsiteGroupConfig{
						SubsiteID:      subsite.ID,
						GroupID:        u.GroupID,
						Enabled:        false,
						RateMultiplier: floor,
						SortOrder:      u.SortOrder,
					}
				}
				if err := repo.UpsertGroupConfig(ctx, &cfg); err != nil {
					return 0, err
				}
			}
		}
	}

	if len(selfOpPlan) > 0 {
		if s.groupRepo == nil {
			return 0, ErrServiceUnavailable
		}
		if scopedSortRepo, ok := s.groupRepo.(SubsiteSelfOperatedSortOrderGroupRepository); ok && scopedSortRepo != nil {
			if err := scopedSortRepo.UpdateSortOrdersForSubsite(ctx, subsite.ID, selfOpPlan); err != nil {
				return 0, err
			}
		} else {
			for _, u := range selfOpPlan {
				grp, gErr := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, u.ID)
				if gErr != nil {
					return 0, gErr
				}
				grp.SortOrder = u.SortOrder
				if err := s.groupRepo.Update(ctx, grp); err != nil {
					return 0, err
				}
			}
		}
	}

	s.subsiteService.InvalidateCaches(ctx)
	for _, u := range selfOpPlan {
		if s.authCache != nil && u.ID > 0 {
			s.authCache.InvalidateAuthCacheByGroupID(ctx, u.ID)
		}
		if s.schedulerSnapshot != nil && u.ID > 0 {
			s.schedulerSnapshot.InvalidateGroup(ctx, u.ID)
		}
	}
	return len(hostedPlan) + len(selfOpPlan), nil
}

// --- Owner Announcements (strictly scoped to subsite_id) ---

func (s *SubsiteConsoleService) ListOwnerAnnouncements(ctx context.Context, subsite *Subsite, params pagination.PaginationParams, status, search string) ([]announcement.Announcement, *pagination.PaginationResult, error) {
	if s == nil || s.announcementSvc == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	sid := subsite.ID
	return s.announcementSvc.List(ctx, params, announcement.AnnouncementListFilters{
		Status:    strings.TrimSpace(status),
		Search:    strings.TrimSpace(search),
		SubsiteID: &sid,
	})
}

func (s *SubsiteConsoleService) CreateOwnerAnnouncement(ctx context.Context, subsite *Subsite, actorID int64, input *announcement.CreateAnnouncementInput) (*announcement.Announcement, error) {
	if s == nil || s.announcementSvc == nil || subsite == nil || input == nil {
		return nil, ErrServiceUnavailable
	}
	cleanTitle := SanitizeSubsitePlainText(input.Title, 200)
	if cleanTitle == "" {
		return nil, announcement.ErrAnnouncementInvalidTitle
	}
	cleanContent := SanitizeSubsitePlainText(input.Content, 10000)
	if cleanContent == "" {
		return nil, announcement.ErrAnnouncementContentRequired
	}
	sid := subsite.ID
	aid := actorID
	scoped := *input
	scoped.Title = cleanTitle
	scoped.Content = cleanContent
	scoped.SubsiteID = &sid
	scoped.ShowOnSubsites = false
	scoped.ActorID = &aid
	return s.announcementSvc.Create(ctx, &scoped)
}

func (s *SubsiteConsoleService) UpdateOwnerAnnouncement(ctx context.Context, subsite *Subsite, actorID, announcementID int64, input *announcement.UpdateAnnouncementInput) (*announcement.Announcement, error) {
	if s == nil || s.announcementSvc == nil || subsite == nil || input == nil {
		return nil, ErrServiceUnavailable
	}
	existing, err := s.announcementSvc.GetByID(ctx, announcementID)
	if err != nil {
		return nil, err
	}
	if existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsite.ID {
		return nil, announcement.ErrAnnouncementNotFound
	}
	aid := actorID
	showFalse := false
	scoped := *input
	if input.Title != nil {
		cleanTitle := SanitizeSubsitePlainText(*input.Title, 200)
		if cleanTitle == "" {
			return nil, announcement.ErrAnnouncementInvalidTitle
		}
		scoped.Title = &cleanTitle
	}
	if input.Content != nil {
		cleanContent := SanitizeSubsitePlainText(*input.Content, 10000)
		if cleanContent == "" {
			return nil, announcement.ErrAnnouncementContentRequired
		}
		scoped.Content = &cleanContent
	}
	scoped.ActorID = &aid
	scoped.ShowOnSubsites = &showFalse
	return s.announcementSvc.Update(ctx, announcementID, &scoped)
}

func (s *SubsiteConsoleService) DeleteOwnerAnnouncement(ctx context.Context, subsite *Subsite, announcementID int64) error {
	if s == nil || s.announcementSvc == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	existing, err := s.announcementSvc.GetByID(ctx, announcementID)
	if err != nil {
		return err
	}
	if existing == nil || existing.SubsiteID == nil || *existing.SubsiteID != subsite.ID {
		return announcement.ErrAnnouncementNotFound
	}
	return s.announcementSvc.Delete(ctx, announcementID)
}

// --- Owner Downstream User Management ---

// CreateSubsiteUserInput holds the strictly allowlisted fields a subsite owner
// may supply when manually creating a downstream user for their own subsite.
type CreateSubsiteUserInput struct {
	Email    string
	Password string
	Username string
}

// CreateOwnerUser manually creates a standard zero-balance downstream user
// atomically bound to the owner's active subsite.
//
// Security invariants:
//   - Requires an active subsite (defense-in-depth alongside SubsiteOwnerAuthMiddleware).
//   - Hardcodes Role=user, Status=active, Balance=0 (never inherits platform default_balance
//     or default_subscriptions, preventing free-balance or rebate farming).
//   - Enforces reserved-email, email-format, platform email-blacklist, and global
//     case-insensitive + inbox-alias uniqueness with neutral EMAIL_EXISTS errors.
//   - Never logs or returns plaintext passwords.
func (s *SubsiteConsoleService) CreateOwnerUser(ctx context.Context, subsite *Subsite, input CreateSubsiteUserInput) (*SubsiteUserSummary, error) {
	repo := s.repo()
	if repo == nil || s.userRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if subsite.ID <= 0 || subsite.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}

	email := strings.ToLower(strings.TrimSpace(input.Email))
	if isReservedEmail(email) {
		return nil, ErrEmailReserved
	}
	if err := ValidateRegistrationEmailFormat(email); err != nil {
		return nil, err
	}
	if s.settingService != nil && s.settingService.IsRegistrationEmailBlacklisted(ctx, email) {
		return nil, ErrEmailBlocked
	}

	if strings.TrimSpace(input.Password) == "" || utf8.RuneCountInString(input.Password) < 8 {
		return nil, infraerrors.BadRequest("INVALID_PASSWORD", "password must be at least 8 characters")
	}
	if len(input.Password) > 72 {
		return nil, infraerrors.BadRequest("INVALID_PASSWORD", "password must not exceed 72 bytes")
	}

	username, err := sanitizeUsernameInput(input.Username, "")
	if err != nil {
		return nil, err
	}
	if username != "" {
		if err := ValidateUsername(username); err != nil {
			return nil, err
		}
	}

	// Fast pre-check before bcrypt hashing; neutral ErrEmailExists avoids leaking
	// whether the address belongs to the main site or another subsite.
	exists, err := s.userRepo.ExistsByEmail(ctx, email)
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	if exists {
		return nil, ErrEmailExists
	}
	aliasExists, err := s.userRepo.ExistsByEmailAlias(ctx, email)
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	if aliasExists {
		return nil, ErrEmailExists
	}

	concurrency := 5
	rpmLimit := 0
	if s.settingService != nil {
		if c := s.settingService.GetDefaultConcurrency(ctx); c >= 0 {
			concurrency = c
		}
		if r := s.settingService.GetDefaultUserRPMLimit(ctx); r > 0 {
			rpmLimit = r
		}
	}

	now := time.Now().UTC()
	subsiteID := subsite.ID
	user := &User{
		Email:          email,
		Username:       username,
		Role:           RoleUser,
		Balance:        0,
		Concurrency:    concurrency,
		RPMLimit:       rpmLimit,
		Status:         StatusActive,
		SignupSource:   "email",
		SubsiteID:      &subsiteID,
		SubsiteBoundAt: &now,
	}
	if err := user.SetPassword(input.Password); err != nil {
		return nil, ErrServiceUnavailable
	}

	if err := s.userRepo.CreateWithEmailAliasGuard(ctx, user); err != nil {
		if errors.Is(err, ErrEmailExists) {
			return nil, ErrEmailExists
		}
		return nil, ErrServiceUnavailable
	}

	if s.subsiteService != nil {
		s.subsiteService.InvalidateUserSubsiteCache(user.ID)
		s.subsiteService.BindAffiliateInviterForSubsite(ctx, user.ID, subsite.OwnerUserID)
	}
	_ = repo.IncrementDailyNewUsers(ctx, subsite.ID, now, 1)
	if s.authService != nil {
		s.authService.SnapshotDefaultPlatformQuotasForUser(ctx, user.ID)
	}

	createdAt := user.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	return &SubsiteUserSummary{
		ID:                   user.ID,
		Email:                user.Email,
		Username:             user.Username,
		Status:               user.Status,
		BalanceDisabled:      user.BalanceDisabled,
		Balance:              user.Balance,
		TotalRecharged:       user.TotalRecharged,
		RestrictPublicGroups: user.RestrictPublicGroups,
		SubsiteID:            subsite.ID,
		AllowedGroups:        []int64{},
		CreatedAt:            createdAt,
	}, nil
}

// ensureNonAdminSubsiteTarget blocks subsite owners from mutating platform admin
// accounts (even if an admin carries a matching subsite_id), themselves, or any
// user who owns another subsite (H-3).
func (s *SubsiteConsoleService) ensureNonAdminSubsiteTarget(ctx context.Context, subsite *Subsite, targetUserID int64) error {
	if targetUserID <= 0 || subsite == nil || targetUserID == subsite.OwnerUserID {
		return ErrSubsiteUserNotMember
	}
	if s.userRepo != nil {
		u, err := s.userRepo.GetByID(ctx, targetUserID)
		if err != nil {
			return err
		}
		if u == nil || u.IsAdmin() || u.SubsiteID == nil || *u.SubsiteID != subsite.ID {
			return ErrSubsiteUserNotMember
		}
	}
	if s.subsiteService != nil {
		ownedID, ownedErr := s.subsiteService.GetOwnedSubsiteIDCached(ctx, targetUserID)
		if ownedErr != nil {
			return ownedErr
		}
		if ownedID != nil && *ownedID > 0 {
			return ErrSubsiteUserNotMember
		}
	}
	return nil
}

func (s *SubsiteConsoleService) UpdateOwnerUserStatus(ctx context.Context, subsite *Subsite, targetUserID int64, status string) (*SubsiteUserSummary, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	status = strings.TrimSpace(strings.ToLower(status))
	if status != StatusActive && status != StatusDisabled {
		return nil, infraerrors.BadRequest("INVALID_USER_STATUS", "status must be active or disabled")
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	if err := repo.UpdateSubsiteUserStatus(ctx, subsite.ID, targetUserID, status); err != nil {
		return nil, err
	}
	if status == StatusDisabled {
		s.revokeUserAccessEverywhere(ctx, targetUserID, "subsite_owner_disable_user")
	} else {
		s.invalidateAuthCache(ctx, targetUserID)
	}
	return s.GetOwnerUser(ctx, subsite, targetUserID)
}

// SubsiteUserNoteWriter updates one tenant-scoped owner note for a downstream user.
type SubsiteUserNoteWriter interface {
	UpdateSubsiteUserNote(ctx context.Context, subsiteID, userID int64, note string, updatedBy int64) error
}

// SubsiteUserNoteReader batch-reads tenant-scoped owner notes for usage display.
type SubsiteUserNoteReader interface {
	ListSubsiteUserNotes(ctx context.Context, subsiteID int64, userIDs []int64) (map[int64]string, error)
}

const subsiteMaxUserNoteRunes = 500

// UpdateOwnerUserNote sets or clears the subsite owner's private note for a downstream user.
func (s *SubsiteConsoleService) UpdateOwnerUserNote(ctx context.Context, subsite *Subsite, actorUserID, targetUserID int64, note string) (*SubsiteUserSummary, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	noteWriter, ok := repo.(SubsiteUserNoteWriter)
	if !ok || noteWriter == nil {
		return nil, ErrServiceUnavailable
	}
	cleanNote := SanitizeSubsitePlainText(note, subsiteMaxUserNoteRunes)
	if err := noteWriter.UpdateSubsiteUserNote(ctx, subsite.ID, targetUserID, cleanNote, actorUserID); err != nil {
		return nil, err
	}
	return s.GetOwnerUser(ctx, subsite, targetUserID)
}

// ListOwnerUserNotes batch-reads owner notes for subsite users (empty map on unavailable repo).
func (s *SubsiteConsoleService) ListOwnerUserNotes(ctx context.Context, subsite *Subsite, userIDs []int64) map[int64]string {
	if s == nil || subsite == nil || subsite.ID <= 0 || len(userIDs) == 0 {
		return nil
	}
	repo := s.repo()
	reader, ok := repo.(SubsiteUserNoteReader)
	if !ok || reader == nil {
		return nil
	}
	res, err := reader.ListSubsiteUserNotes(ctx, subsite.ID, userIDs)
	if err != nil {
		return nil
	}
	return res
}

func (s *SubsiteConsoleService) UpdateOwnerUserAllowedGroups(ctx context.Context, subsite *Subsite, targetUserID int64, allowedGroups *[]int64) (*SubsiteUserSummary, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	var groupIDs []int64
	restrictPublic := false
	if allowedGroups != nil {
		restrictPublic = true
		assignableGroups, err := s.listOwnerAssignableGroups(ctx, subsite)
		if err != nil {
			return nil, err
		}
		assignableSet := make(map[int64]struct{}, len(assignableGroups))
		for _, ag := range assignableGroups {
			assignableSet[ag.ID] = struct{}{}
		}
		seen := make(map[int64]struct{}, len(*allowedGroups))
		for _, gid := range *allowedGroups {
			if _, ok := assignableSet[gid]; !ok {
				return nil, ErrSubsiteGroupNotDistributable
			}
			if _, dup := seen[gid]; dup {
				continue
			}
			seen[gid] = struct{}{}
			groupIDs = append(groupIDs, gid)
		}
	}
	if err := repo.SetSubsiteUserAllowedGroups(ctx, subsite.ID, targetUserID, groupIDs, restrictPublic); err != nil {
		return nil, err
	}
	s.invalidateAuthCache(ctx, targetUserID)
	return s.GetOwnerUser(ctx, subsite, targetUserID)
}

func (s *SubsiteConsoleService) SetOwnerUserGroupRate(ctx context.Context, subsite *Subsite, targetUserID, groupID int64, rateMultiplier float64) (*SubsiteUserGroupRate, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID); err != nil {
		return nil, err
	}
	assignableGroups, err := s.listOwnerAssignableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	var target *subsiteOwnerAssignableGroup
	for i := range assignableGroups {
		if assignableGroups[i].ID == groupID {
			target = &assignableGroups[i]
			break
		}
	}
	if target == nil {
		return nil, ErrSubsiteGroupNotDistributable
	}
	if target.IsSelfOperated {
		if math.IsNaN(rateMultiplier) || math.IsInf(rateMultiplier, 0) ||
			rateMultiplier <= 0 || rateMultiplier > subsiteMaxDBRateMultiplier {
			return nil, ErrSubsiteRateOutOfBounds
		}
	} else {
		ownerRates, rateErr := s.loadOwnerPersonalGroupRates(ctx, subsite)
		if rateErr != nil {
			return nil, rateErr
		}
		floor := ComputeSubsiteFloorRateWithOwnerDiscount(target.RateMultiplier, target.SubsiteMinRateMultiplier, ownerPersonalRatePtr(ownerRates, target.ID))
		if math.IsNaN(rateMultiplier) || math.IsInf(rateMultiplier, 0) ||
			rateMultiplier < floor-1e-9 || rateMultiplier <= 0 ||
			rateMultiplier > subsiteMaxDBRateMultiplier {
			return nil, ErrSubsiteRateOutOfBounds
		}
	}

	rate := &SubsiteUserGroupRate{
		SubsiteID:      subsite.ID,
		UserID:         targetUserID,
		GroupID:        groupID,
		RateMultiplier: rateMultiplier,
	}
	if err := repo.UpsertUserGroupRate(ctx, rate); err != nil {
		return nil, err
	}
	s.subsiteService.InvalidateCaches(ctx)
	s.invalidateAuthCache(ctx, targetUserID)
	return rate, nil
}

func (s *SubsiteConsoleService) DeleteOwnerUserGroupRate(ctx context.Context, subsite *Subsite, targetUserID, groupID int64) error {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return err
	}
	if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID); err != nil {
		return err
	}
	if err := repo.DeleteUserGroupRate(ctx, subsite.ID, targetUserID, groupID); err != nil {
		return err
	}
	s.subsiteService.InvalidateCaches(ctx)
	s.invalidateAuthCache(ctx, targetUserID)
	return nil
}

// --- Downstream Password Reset (Tier 4, Step-Up Gated) ---

type SubsitePasswordResetResult struct {
	Message         string
	ResetURL        string
	TempPassword    string
	EmailSent       bool
	SessionsRevoked bool
}

func (s *SubsiteConsoleService) ResetOwnerUserPassword(
	ctx context.Context,
	subsite *Subsite,
	targetUserID int64,
	mode, reason, locale string,
) (*SubsitePasswordResetResult, error) {
	repo := s.repo()
	if repo == nil || s.userRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	mode = strings.TrimSpace(strings.ToLower(mode))
	if mode != "reset_link" {
		return nil, infraerrors.BadRequest("INVALID_RESET_MODE", "only reset_link mode is supported for subsite owners")
	}
	cleanReason := SanitizeSubsitePlainText(reason, 500)
	if cleanReason == "" {
		return nil, infraerrors.BadRequest("RESET_REASON_REQUIRED", "reason is required")
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	// Verify downstream membership via scoped SQL first.
	if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID); err != nil {
		return nil, err
	}
	user, err := s.userRepo.GetByID(ctx, targetUserID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.SubsiteID == nil || *user.SubsiteID != subsite.ID || user.IsAdmin() || user.ID == subsite.OwnerUserID {
		return nil, ErrSubsiteUserNotMember
	}

	resetBaseURL := ""
	primaryDomain := ""
	if primaryDom, pErr := repo.GetPrimaryActiveDomain(ctx, subsite.ID); pErr == nil && strings.TrimSpace(primaryDom) != "" {
		primaryDomain = strings.TrimSpace(primaryDom)
		resetBaseURL = "https://" + primaryDomain
	}

	siteName := strings.TrimSpace(subsite.SiteName)
	if siteName == "" {
		siteName = primaryDomain
	}
	if siteName == "" {
		siteName = defaultSiteName
	}

	subsiteCtx := ctx
	if tenant, ok := s.subsiteService.GetActiveTenantByID(ctx, subsite.ID); ok && tenant != nil {
		subsiteCtx = WithSubsiteTenant(ctx, tenant)
	} else if subsite.Status == SubsiteStatusActive {
		domainStatus := ""
		if primaryDomain != "" {
			domainStatus = SubsiteDomainStatusActive
		}
		subsiteCtx = WithSubsiteTenant(ctx, subsite.ToTenant(primaryDomain, domainStatus))
	}

	if s.emailService == nil {
		return nil, ErrServiceUnavailable
	}
	if resetBaseURL == "" {
		return nil, infraerrors.BadRequest("SUBSITE_ORIGIN_UNAVAILABLE", "no active subsite domain configured for reset link")
	}
	// H-3 / Account-takeover hardening: Deliver reset link via email ONLY (passing user.ID for
	// subsite branding and enforcing cooldown); NEVER return plaintext credentials or reset tokens to the subsite owner.
	if linkErr := s.emailService.SendPasswordResetLinkForSubsiteUser(subsiteCtx, user.ID, user.Email, siteName, resetBaseURL+"/reset-password", locale); linkErr != nil {
		return nil, linkErr
	}
	s.revokeUserAccessEverywhere(ctx, user.ID, "subsite_owner_password_reset_link")
	return &SubsitePasswordResetResult{
		Message:         "Password reset link sent via email and existing sessions revoked.",
		ResetURL:        "",
		TempPassword:    "",
		EmailSent:       true,
		SessionsRevoked: true,
	}, nil
}

// --- Downstream API Keys (Strictly Masked, Disable Only) ---

func (s *SubsiteConsoleService) ListOwnerUserAPIKeys(ctx context.Context, subsite *Subsite, targetUserID int64) ([]APIKey, error) {
	repo := s.repo()
	if repo == nil || s.apiKeyRepo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID); err != nil {
		return nil, err
	}
	keys, _, err := s.apiKeyRepo.ListByUserID(ctx, targetUserID, pagination.PaginationParams{Page: 1, PageSize: 200}, APIKeyListFilters{})
	if err != nil {
		return nil, err
	}
	// Defense-in-depth: strip any plaintext Key field before returning.
	for i := range keys {
		keys[i].Key = ""
	}
	return keys, nil
}

func (s *SubsiteConsoleService) DisableOwnerUserAPIKey(ctx context.Context, subsite *Subsite, targetUserID, keyID int64) error {
	repo := s.repo()
	if repo == nil || s.apiKeyRepo == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return err
	}
	if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID); err != nil {
		return err
	}
	key, err := s.apiKeyRepo.GetByID(ctx, keyID)
	if err != nil {
		return err
	}
	if key == nil || key.UserID != targetUserID {
		return ErrAPIKeyNotFound
	}
	key.Status = StatusAPIKeyDisabled
	if err := s.apiKeyRepo.Update(ctx, key, APIKeyUpdateFields{Status: true}); err != nil {
		return err
	}
	if s.authCache != nil {
		if key.KeyHash != "" {
			s.authCache.InvalidateAuthCacheByHash(ctx, key.KeyHash)
		} else {
			s.authCache.InvalidateAuthCacheForAPIKey(ctx, key)
		}
		s.authCache.InvalidateAuthCacheByUserID(ctx, targetUserID)
	}
	return nil
}

// --- Wallet, Commission Transfer, Sub-User Balance Transfer & Redeem Codes ---

type SubsiteCommissionTransferResult struct {
	TransferredAmount   float64
	AvailableCommission float64
	OwnerBalance        float64
}

func (s *SubsiteConsoleService) TransferCommissionToOwnerBalance(ctx context.Context, subsite *Subsite, amountOpt *float64) (*SubsiteCommissionTransferResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	s.mergeOwnerAffiliateWalletBestEffort(ctx, subsite.OwnerUserID)
	s.thawSubsiteCommissionsBestEffort(ctx, subsite.ID)
	wallet, err := repo.EnsureWallet(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	if wallet.DebtBalance > 0 {
		return nil, infraerrors.BadRequest("SUBSITE_DEBT_OUTSTANDING", "cannot transfer commission while debt balance is outstanding")
	}
	amtFloat := wallet.AvailableCommission
	if amountOpt != nil {
		if math.IsNaN(*amountOpt) || math.IsInf(*amountOpt, 0) || *amountOpt <= 0 || *amountOpt > SubsiteMaxMonetaryAmount {
			return nil, infraerrors.BadRequest("INVALID_AMOUNT", "amount must be positive and within allowed bounds")
		}
		amtFloat = *amountOpt
	} else if math.IsNaN(amtFloat) || math.IsInf(amtFloat, 0) || amtFloat > SubsiteMaxMonetaryAmount {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "amount exceeds allowed bounds")
	}
	amtDec := decimal.NewFromFloat(amtFloat).Truncate(8)
	if amtDec.LessThanOrEqual(decimal.Zero) {
		return nil, ErrSubsiteInsufficientBalance
	}

	refID := fmt.Sprintf("subsite-comm-bal:%d:%s", subsite.ID, subsiteRandomHex(8))
	if err := repo.TransferCommissionToOwnerBalanceAtomic(ctx, subsite.ID, subsite.OwnerUserID, amtDec, refID); err != nil {
		return nil, err
	}

	transferred, _ := amtDec.Float64()
	syncCommittedLiveBalanceAdjustment(s.billingCache, subsite.OwnerUserID, refID, transferred)
	s.invalidateAuthCache(ctx, subsite.OwnerUserID)

	updatedWallet, _ := repo.GetWalletBySubsiteID(ctx, subsite.ID)
	var avail float64
	if updatedWallet != nil {
		avail = updatedWallet.AvailableCommission
	}
	var ownerBal float64
	if s.userRepo != nil {
		if owner, oErr := s.userRepo.GetByID(ctx, subsite.OwnerUserID); oErr == nil && owner != nil {
			ownerBal = owner.Balance
		}
	}
	return &SubsiteCommissionTransferResult{
		TransferredAmount:   transferred,
		AvailableCommission: avail,
		OwnerBalance:        ownerBal,
	}, nil
}

// SubsiteUserEmailResolver looks up a downstream user belonging to a subsite by email.
type SubsiteUserEmailResolver interface {
	GetSubsiteUserByEmail(ctx context.Context, subsiteID int64, email string) (*SubsiteUserSummary, error)
}

type SubsiteBalanceTransferResult struct {
	TransferID               int64
	UserID                   int64
	UserEmail                string
	Amount                   float64
	UserBalanceAfter         float64
	OwnerBalanceAfter        *float64
	AvailableCommissionAfter *float64
}

func isValidSubsiteTransferEmail(email string) bool {
	if email == "" || len(email) > 255 || hasUnsafeSubsiteChars(email) {
		return false
	}
	return ValidateRegistrationEmailFormat(strings.ToLower(email)) == nil
}

// ResolveOwnerTransferTargetUser resolves a downstream transfer recipient from user_id and/or email.
// Strictly scoped to the owner's subsite and returns ErrSubsiteUserNotMember when not found (no cross-tenant oracle).
func (s *SubsiteConsoleService) ResolveOwnerTransferTargetUser(
	ctx context.Context,
	subsite *Subsite,
	userID int64,
	rawEmail string,
) (int64, string, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return 0, "", ErrServiceUnavailable
	}
	email := strings.TrimSpace(rawEmail)
	if userID < 0 {
		return 0, "", infraerrors.BadRequest("INVALID_REQUEST", "invalid user_id")
	}
	if userID == 0 && email == "" {
		return 0, "", infraerrors.BadRequest("INVALID_REQUEST", "user_id or email is required")
	}
	if email != "" && !isValidSubsiteTransferEmail(email) {
		return 0, "", infraerrors.BadRequest("INVALID_REQUEST", "invalid email address")
	}
	if userID > 0 {
		if email == "" {
			return userID, "", nil
		}
		u, err := repo.GetSubsiteUserByID(ctx, subsite.ID, userID)
		if err != nil {
			return 0, "", err
		}
		if !strings.EqualFold(strings.TrimSpace(u.Email), email) {
			return 0, "", infraerrors.BadRequest("INVALID_REQUEST", "user_id and email do not match")
		}
		return u.ID, strings.TrimSpace(u.Email), nil
	}

	if resolver, ok := repo.(SubsiteUserEmailResolver); ok && resolver != nil {
		u, err := resolver.GetSubsiteUserByEmail(ctx, subsite.ID, email)
		if err != nil {
			return 0, "", err
		}
		if u == nil || u.ID <= 0 {
			return 0, "", ErrSubsiteUserNotMember
		}
		return u.ID, strings.TrimSpace(u.Email), nil
	}

	items, _, err := repo.ListSubsiteUsers(ctx, subsite.ID, SubsiteUserFilter{
		Search:           email,
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	if err != nil {
		return 0, "", err
	}
	for i := range items {
		if strings.EqualFold(strings.TrimSpace(items[i].Email), email) {
			return items[i].ID, strings.TrimSpace(items[i].Email), nil
		}
	}
	return 0, "", ErrSubsiteUserNotMember
}

func (s *SubsiteConsoleService) TransferOwnerToSubUser(
	ctx context.Context,
	subsite *Subsite,
	targetUserID int64,
	amount float64,
	fundingSource, notes string,
) (*SubsiteBalanceTransferResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	fundingSource = strings.TrimSpace(strings.ToLower(fundingSource))
	if fundingSource != "balance" && fundingSource != "commission" {
		return nil, infraerrors.BadRequest("INVALID_FUNDING_SOURCE", "funding_source must be balance or commission")
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	subUser, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID)
	if err != nil {
		return nil, err
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 || amount > SubsiteMaxMonetaryAmount {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "amount must be positive and within allowed bounds")
	}
	amtDec := decimal.NewFromFloat(amount).Truncate(8)
	if amtDec.LessThanOrEqual(decimal.Zero) {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "amount must be positive")
	}
	if fundingSource == "commission" {
		wallet, wErr := repo.EnsureWallet(ctx, subsite.ID)
		if wErr != nil {
			return nil, wErr
		}
		if wallet.DebtBalance > 0 {
			return nil, infraerrors.BadRequest("SUBSITE_DEBT_OUTSTANDING", "cannot spend commission while debt balance is outstanding")
		}
	}

	if fundingSource == "balance" {
		releaseFence, fenceErr := s.acquireUserInflightBalanceFence(ctx, subsite.OwnerUserID)
		if fenceErr != nil {
			return nil, fenceErr
		}
		defer releaseFence()
	}

	refPrefix := "subsite-xfer"
	if fundingSource == "commission" {
		refPrefix = "subsite-xfer-comm"
	}
	refID := fmt.Sprintf("%s:%d:%d:%s", refPrefix, subsite.ID, targetUserID, subsiteRandomHex(8))
	limitDec := decimal.NewFromFloat(subsite.DailyTransferLimit).Truncate(8)
	if err := repo.TransferFromOwnerToSubUserAtomic(ctx, SubsiteOwnerTransferInput{
		SubsiteID:          subsite.ID,
		OwnerUserID:        subsite.OwnerUserID,
		TargetUserID:       targetUserID,
		Amount:             amtDec,
		FundingSource:      fundingSource,
		DailyTransferLimit: limitDec,
		Note:               SanitizeSubsitePlainText(notes, 500),
		RefID:              refID,
	}); err != nil {
		return nil, err
	}

	amtFloat, _ := amtDec.Float64()
	syncCommittedLiveBalanceAdjustment(s.billingCache, targetUserID, refID+":credit", amtFloat)
	s.invalidateAuthCache(ctx, targetUserID)
	if fundingSource == "balance" {
		syncCommittedLiveBalanceAdjustment(s.billingCache, subsite.OwnerUserID, refID+":debit", -amtFloat)
		s.invalidateAuthCache(ctx, subsite.OwnerUserID)
	}
	s.tryAccrueSubsiteOwnerOfflineRebateForTransfer(ctx, subsite, targetUserID, amtDec, fundingSource, refID)

	res := &SubsiteBalanceTransferResult{
		TransferID: time.Now().UTC().UnixNano() / int64(time.Millisecond),
		UserID:     targetUserID,
		Amount:     amtFloat,
	}
	if subUser != nil {
		res.UserEmail = strings.TrimSpace(subUser.Email)
	}
	if s.userRepo != nil {
		if target, tErr := s.userRepo.GetByID(ctx, targetUserID); tErr == nil && target != nil {
			res.UserBalanceAfter = target.Balance
			if res.UserEmail == "" {
				res.UserEmail = strings.TrimSpace(target.Email)
			}
		}
		if owner, oErr := s.userRepo.GetByID(ctx, subsite.OwnerUserID); oErr == nil && owner != nil {
			bal := owner.Balance
			res.OwnerBalanceAfter = &bal
		}
	}
	if w, wErr := repo.GetWalletBySubsiteID(ctx, subsite.ID); wErr == nil && w != nil {
		avail := w.AvailableCommission
		res.AvailableCommissionAfter = &avail
	}
	return res, nil
}

func (s *SubsiteConsoleService) tryAccrueSubsiteOwnerOfflineRebateForTransfer(
	ctx context.Context,
	subsite *Subsite,
	targetUserID int64,
	amount decimal.Decimal,
	fundingSource, refID string,
) {
	if s == nil || subsite == nil {
		return
	}
	affSvc := s.affiliate()
	if affSvc == nil || !affSvc.IsEnabled(ctx) {
		return
	}
	res, err := affSvc.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
		SubsiteID:     subsite.ID,
		OwnerUserID:   subsite.OwnerUserID,
		TargetUserID:  targetUserID,
		FundingSource: fundingSource,
		SourceType:    SubsiteOwnerRebateSourceSubUserTransfer,
		SourceRefID:   refID,
		Principal:     amount,
	})
	if err != nil {
		slog.Warn("subsite owner offline transfer rebate failed",
			"subsite_id", subsite.ID, "owner_user_id", subsite.OwnerUserID, "target_user_id", targetUserID, "ref_id", refID, "error", err)
		return
	}
	if res.Applied && res.RebateAmount > 0 {
		slog.Info("subsite owner offline transfer rebate accrued",
			"subsite_id", subsite.ID, "owner_user_id", subsite.OwnerUserID, "target_user_id", targetUserID,
			"ref_id", refID, "principal", res.RebatedPrincipal, "rebate", res.RebateAmount)
	}
}

type SubsiteIssueRedeemResult struct {
	Codes                        []RedeemCode
	TotalDeducted                float64
	FundingSource                string
	RemainingOwnerBalance        *float64
	RemainingAvailableCommission *float64
}

func (s *SubsiteConsoleService) IssueOwnerRedeemCodes(
	ctx context.Context,
	subsite *Subsite,
	unitValue float64,
	count int,
	fundingSource, notes string,
	expiresInDays int,
) (*SubsiteIssueRedeemResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	fundingSource = strings.TrimSpace(strings.ToLower(fundingSource))
	if fundingSource != "balance" && fundingSource != "commission" {
		return nil, infraerrors.BadRequest("INVALID_FUNDING_SOURCE", "funding_source must be balance or commission")
	}
	if count <= 0 || count > subsiteMaxRedeemBatchCount {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_COUNT", fmt.Sprintf("count must be between 1 and %d", subsiteMaxRedeemBatchCount))
	}
	if math.IsNaN(unitValue) || math.IsInf(unitValue, 0) || unitValue <= 0 || unitValue > SubsiteMaxMonetaryAmount {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_VALUE", "value must be positive and within allowed bounds")
	}
	unitDec := decimal.NewFromFloat(unitValue).Truncate(8)
	if unitDec.LessThanOrEqual(decimal.Zero) {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_VALUE", "value must be positive")
	}
	if unitDec.Mul(decimal.NewFromInt(int64(count))).GreaterThan(decimal.NewFromFloat(SubsiteMaxMonetaryAmount)) {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_VALUE", "total redeem value exceeds allowed bounds")
	}
	if fundingSource == "commission" {
		wallet, wErr := repo.EnsureWallet(ctx, subsite.ID)
		if wErr != nil {
			return nil, wErr
		}
		if wallet.DebtBalance > 0 {
			return nil, infraerrors.BadRequest("SUBSITE_DEBT_OUTSTANDING", "cannot spend commission while debt balance is outstanding")
		}
	}

	var expiresAt *time.Time
	if expiresInDays > 0 {
		if expiresInDays > 3650 {
			return nil, infraerrors.BadRequest("INVALID_EXPIRES_IN_DAYS", "expires_in_days must be <= 3650")
		}
		t := time.Now().UTC().AddDate(0, 0, expiresInDays)
		expiresAt = &t
	}
	cleanNotes := SanitizeSubsitePlainText(notes, 500)
	unitFloat, _ := unitDec.Float64()

	codes := make([]RedeemCode, 0, count)
	for i := 0; i < count; i++ {
		codeStr, genErr := generateSubsiteRedeemCode()
		if genErr != nil {
			return nil, fmt.Errorf("generate redeem code: %w", genErr)
		}
		sid := subsite.ID
		codes = append(codes, RedeemCode{
			Code:      codeStr,
			Type:      RedeemTypeBalance,
			Value:     unitFloat,
			Status:    StatusUnused,
			Notes:     cleanNotes,
			SubsiteID: &sid,
			ExpiresAt: expiresAt,
		})
	}

	if fundingSource == "balance" {
		releaseFence, fenceErr := s.acquireUserInflightBalanceFence(ctx, subsite.OwnerUserID)
		if fenceErr != nil {
			return nil, fenceErr
		}
		defer releaseFence()
	}

	refID := fmt.Sprintf("subsite-redeem:%d:%s", subsite.ID, subsiteRandomHex(8))
	limitDec := decimal.NewFromFloat(subsite.DailyTransferLimit).Truncate(8)
	if err := repo.IssueSubsiteRedeemCodesAtomic(ctx, SubsiteIssueRedeemCodesInput{
		SubsiteID:          subsite.ID,
		OwnerUserID:        subsite.OwnerUserID,
		UnitValue:          unitDec,
		Codes:              codes,
		FundingSource:      fundingSource,
		DailyTransferLimit: limitDec,
		Note:               cleanNotes,
		RefID:              refID,
	}); err != nil {
		return nil, err
	}

	totalDec := unitDec.Mul(decimal.NewFromInt(int64(count))).Truncate(8)
	totalFloat, _ := totalDec.Float64()
	if fundingSource == "balance" {
		syncCommittedLiveBalanceAdjustment(s.billingCache, subsite.OwnerUserID, refID, -totalFloat)
		s.invalidateAuthCache(ctx, subsite.OwnerUserID)
	}

	res := &SubsiteIssueRedeemResult{
		Codes:         codes,
		TotalDeducted: totalFloat,
		FundingSource: fundingSource,
	}
	if s.userRepo != nil {
		if owner, oErr := s.userRepo.GetByID(ctx, subsite.OwnerUserID); oErr == nil && owner != nil {
			bal := owner.Balance
			res.RemainingOwnerBalance = &bal
		}
	}
	if w, wErr := repo.GetWalletBySubsiteID(ctx, subsite.ID); wErr == nil && w != nil {
		avail := w.AvailableCommission
		res.RemainingAvailableCommission = &avail
	}
	return res, nil
}

type subsiteAtomicRedeemCodeRevoker interface {
	RevokeUnusedSubsiteRedeemCodeWithTargetAtomic(ctx context.Context, subsiteID, ownerUserID, codeID int64, refID string) (refunded decimal.Decimal, refundTarget string, err error)
}

func (s *SubsiteConsoleService) RevokeOwnerRedeemCode(ctx context.Context, subsite *Subsite, codeID int64) (float64, string, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return 0, "", ErrServiceUnavailable
	}
	refID := fmt.Sprintf("subsite-redeem-revoke:%d:%d:%s", subsite.ID, codeID, subsiteRandomHex(6))
	var (
		refundedDec  decimal.Decimal
		refundTarget string
		err          error
	)
	if atomicRevoker, ok := repo.(subsiteAtomicRedeemCodeRevoker); ok {
		refundedDec, refundTarget, err = atomicRevoker.RevokeUnusedSubsiteRedeemCodeWithTargetAtomic(ctx, subsite.ID, subsite.OwnerUserID, codeID, refID)
	} else {
		refundTarget, err = repo.GetSubsiteRedeemCodeFundingSource(ctx, subsite.ID, codeID)
		if err != nil {
			return 0, "", err
		}
		if refundTarget != "balance" && refundTarget != "commission" {
			return 0, "", infraerrors.BadRequest("INVALID_REDEEM_FUNDING_SOURCE", "redeem code has unrecognized funding source")
		}
		refundedDec, err = repo.RevokeUnusedSubsiteRedeemCodeAtomic(ctx, subsite.ID, subsite.OwnerUserID, codeID, refundTarget, refID)
	}
	if err != nil {
		return 0, "", err
	}
	refundedFloat, _ := refundedDec.Float64()
	if refundTarget == "balance" && refundedFloat > 0 {
		syncCommittedLiveBalanceAdjustment(s.billingCache, subsite.OwnerUserID, refID, refundedFloat)
		s.invalidateAuthCache(ctx, subsite.OwnerUserID)
	}
	return refundedFloat, refundTarget, nil
}

// SubsiteIssueBonusRedeemResult holds generated zero-cost bonus codes (returned once at creation).
type SubsiteIssueBonusRedeemResult struct {
	Codes []RedeemCode
	Count int
	Value float64
}

// SubsiteUserBonusOverview returns a subsite user's isolated bonus wallet totals and ledger slice.
type SubsiteUserBonusOverview struct {
	SubsiteID     int64
	Balance       float64
	TotalRedeemed float64
	TotalConsumed float64
	Ledger        []SubsiteBonusLedgerEntry
	Pagination    *pagination.PaginationResult
}

func (s *SubsiteConsoleService) IssueOwnerBonusRedeemCodes(
	ctx context.Context,
	subsite *Subsite,
	unitValue float64,
	count int,
	notes string,
	expiresAt *time.Time,
) (*SubsiteIssueBonusRedeemResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	bonusRedeemRepo, ok := repo.(SubsiteBonusRedeemRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}
	if count <= 0 || count > subsiteMaxRedeemBatchCount {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_COUNT", fmt.Sprintf("count must be between 1 and %d", subsiteMaxRedeemBatchCount))
	}
	if math.IsNaN(unitValue) || math.IsInf(unitValue, 0) || unitValue <= 0 || unitValue > SubsiteMaxMonetaryAmount {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_VALUE", "value must be positive and within allowed bounds")
	}
	unitDec := decimal.NewFromFloat(unitValue).Truncate(8)
	if unitDec.LessThanOrEqual(decimal.Zero) {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_VALUE", "value must be positive")
	}
	if unitDec.Mul(decimal.NewFromInt(int64(count))).GreaterThan(decimal.NewFromFloat(SubsiteMaxMonetaryAmount)) {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_VALUE", "total redeem value exceeds allowed bounds")
	}
	var cleanExpiresAt *time.Time
	if expiresAt != nil && !expiresAt.IsZero() {
		utc := expiresAt.UTC()
		if !utc.After(time.Now().UTC()) {
			return nil, infraerrors.BadRequest("INVALID_EXPIRES_AT", "expires_at must be in the future")
		}
		cleanExpiresAt = &utc
	}
	cleanNotes := SanitizeSubsitePlainText(notes, 500)
	unitFloat, _ := unitDec.Float64()

	codes := make([]RedeemCode, 0, count)
	for i := 0; i < count; i++ {
		codeStr, genErr := generateSubsiteBonusRedeemCode()
		if genErr != nil {
			return nil, fmt.Errorf("generate bonus redeem code: %w", genErr)
		}
		sid := subsite.ID
		codes = append(codes, RedeemCode{
			Code:      codeStr,
			Type:      RedeemTypeSubsiteBonus,
			Value:     unitFloat,
			Status:    StatusUnused,
			Notes:     cleanNotes,
			SubsiteID: &sid,
			ExpiresAt: cleanExpiresAt,
		})
	}

	refID := fmt.Sprintf("subsite-bonus:%d:%s", subsite.ID, subsiteRandomHex(8))
	if err := bonusRedeemRepo.IssueSubsiteBonusRedeemCodesAtomic(ctx, SubsiteIssueBonusRedeemCodesInput{
		SubsiteID: subsite.ID,
		UnitValue: unitDec,
		Codes:     codes,
		Note:      cleanNotes,
		RefID:     refID,
	}); err != nil {
		return nil, err
	}
	return &SubsiteIssueBonusRedeemResult{
		Codes: codes,
		Count: len(codes),
		Value: unitFloat,
	}, nil
}

func (s *SubsiteConsoleService) ListOwnerBonusRedeemCodes(
	ctx context.Context,
	subsite *Subsite,
	filter SubsiteRedeemCodeFilter,
) ([]SubsiteRedeemCodeSummary, *pagination.PaginationResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	filter.CodeType = RedeemTypeSubsiteBonus
	filter.ExcludeCodeType = ""
	return repo.ListSubsiteRedeemCodes(ctx, subsite.ID, filter)
}

func (s *SubsiteConsoleService) RevokeOwnerBonusRedeemCode(
	ctx context.Context,
	subsite *Subsite,
	codeID int64,
) (*SubsiteRedeemCodeSummary, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	bonusRedeemRepo, ok := repo.(SubsiteBonusRedeemRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}
	return bonusRedeemRepo.RevokeUnusedSubsiteBonusRedeemCodeAtomic(ctx, subsite.ID, codeID)
}

const subsiteRedeemLookupMaxCodeLen = 128

func isSubsiteLookupExcludedRedeemType(codeType string) bool {
	switch strings.TrimSpace(codeType) {
	case RedeemTypeCryptoRevoke,
		RedeemTypeInvoiceFee,
		RedeemTypeInvoiceFeeRefund,
		RedeemTypePaymentBalance,
		AdjustmentTypeAdminBalance,
		AdjustmentTypeAdminConcurrency:
		return true
	default:
		return false
	}
}

// LookupOwnerRedeemCode resolves an exact redeem code belonging strictly to the
// caller's owned subsite. Main-site codes (subsite_id IS NULL), other subsites'
// codes, synthetic ledger rows, and nonexistent codes all yield ErrRedeemCodeNotFound
// with zero existence oracle.
func (s *SubsiteConsoleService) LookupOwnerRedeemCode(
	ctx context.Context,
	subsite *Subsite,
	rawCode string,
) (*SubsiteRedeemCodeSummary, error) {
	repo := s.repo()
	if repo == nil || subsite == nil || subsite.ID <= 0 {
		return nil, ErrServiceUnavailable
	}
	lookupRepo, ok := repo.(SubsiteRedeemCodeLookupRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}
	normalized := NormalizeRedeemCode(rawCode)
	if normalized == "" {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_CODE", "redeem code is required")
	}
	if len(normalized) > subsiteRedeemLookupMaxCodeLen {
		return nil, infraerrors.BadRequest("INVALID_REDEEM_CODE", "redeem code is too long")
	}

	codeHash := HashRedeemCode(normalized)
	item, err := lookupRepo.LookupSubsiteRedeemCodeByPlaintext(ctx, subsite.ID, codeHash, normalized)
	if err != nil {
		return nil, err
	}
	if item == nil || item.SubsiteID != subsite.ID || isSubsiteLookupExcludedRedeemType(item.Type) {
		return nil, ErrRedeemCodeNotFound
	}
	return item, nil
}

func (s *SubsiteConsoleService) GetUserSubsiteBonusOverview(
	ctx context.Context,
	userID int64,
	params pagination.PaginationParams,
) (*SubsiteUserBonusOverview, error) {
	if s == nil || s.userRepo == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	bonusRepo := s.subsiteService.BonusRepository()
	if bonusRepo == nil {
		return nil, ErrServiceUnavailable
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.SubsiteID == nil || *user.SubsiteID <= 0 {
		return nil, infraerrors.Forbidden("BONUS_WALLET_UNAVAILABLE", "bonus wallet is not available for this account")
	}
	subsiteID := *user.SubsiteID
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.ID > 0 && tenant.ID != subsiteID {
		return nil, infraerrors.Forbidden("BONUS_WALLET_UNAVAILABLE", "bonus wallet is not available for this account")
	}
	wallet, err := bonusRepo.GetWallet(ctx, subsiteID, userID)
	if err != nil {
		return nil, err
	}
	entries, pageRes, err := bonusRepo.ListLedger(ctx, SubsiteBonusLedgerFilter{
		SubsiteID: subsiteID,
		UserID:    userID,
		Params:    params,
	})
	if err != nil {
		return nil, err
	}
	out := &SubsiteUserBonusOverview{
		SubsiteID:  subsiteID,
		Ledger:     entries,
		Pagination: pageRes,
	}
	if wallet != nil {
		out.Balance, _ = wallet.Balance.Float64()
		out.TotalRedeemed, _ = wallet.TotalRedeemed.Float64()
		out.TotalConsumed, _ = wallet.TotalConsumed.Float64()
	}
	return out, nil
}

// --- Owner Tickets ---

func normalizeSubsiteTicketMessageContent(raw string, hasAttachments bool) (string, bool, error) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", false, infraerrors.BadRequest("TICKET_CONTENT_REQUIRED", "content is invalid")
	}
	if strings.TrimSpace(raw) == "" {
		if hasAttachments {
			return ticket.TicketImageOnlyContent, true, nil
		}
		return "", false, infraerrors.BadRequest("TICKET_CONTENT_REQUIRED", "content is required")
	}
	cleaned := SanitizeSubsitePlainText(raw, 4000)
	if cleaned == "" {
		return "", false, infraerrors.BadRequest("TICKET_CONTENT_REQUIRED", "content is required")
	}
	return cleaned, false, nil
}

func (s *SubsiteConsoleService) CreateOwnerTicket(ctx context.Context, subsite *Subsite, subject, content, priority string) (*SubsiteTicketDetail, error) {
	return s.CreateOwnerTicketWithAttachments(ctx, subsite, subject, content, priority, nil)
}

func (s *SubsiteConsoleService) CreateOwnerTicketWithAttachments(ctx context.Context, subsite *Subsite, subject, content, priority string, attachmentIDs []int64) (*SubsiteTicketDetail, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	normalizedIDs, err := ticket.NormalizeAttachmentIDs(attachmentIDs)
	if err != nil {
		return nil, err
	}
	cleanSubject := SanitizeSubsitePlainText(subject, 200)
	if cleanSubject == "" {
		return nil, infraerrors.BadRequest("TICKET_CONTENT_REQUIRED", "subject and content are required")
	}
	cleanContent, imageOnly, err := normalizeSubsiteTicketMessageContent(content, len(normalizedIDs) > 0)
	if err != nil {
		return nil, err
	}
	dbPriority := normalizeSubsiteTicketPriority(priority)
	dailyLimit := ticket.DefaultTicketDailyLimit
	if s.settingService != nil {
		if raw, rErr := s.settingService.GetRawSetting(ctx, SettingKeyTicketDailyLimit); rErr == nil {
			dailyLimit = ticket.ParseTicketDailyLimit(raw)
		}
	}
	createCtx := ticket.WithTicketDailyLimit(ctx, dailyLimit)
	if len(normalizedIDs) > 0 {
		attRepo, ok := repo.(SubsiteTicketAttachmentRepository)
		if !ok {
			return nil, ErrServiceUnavailable
		}
		return attRepo.CreateSubsiteOwnerTicketWithAttachments(createCtx, subsite.ID, subsite.OwnerUserID, cleanSubject, cleanContent, dbPriority, normalizedIDs, imageOnly)
	}
	return repo.CreateSubsiteOwnerTicket(createCtx, subsite.ID, subsite.OwnerUserID, cleanSubject, cleanContent, dbPriority)
}

// SubsiteTicketSettingsView exposes a subsite's optional overrides and resolved effective ticket limits.
type SubsiteTicketSettingsView struct {
	MinBalance          *float64 `json:"min_balance"`
	DailyLimit          *int     `json:"daily_limit"`
	EffectiveMinBalance float64  `json:"effective_min_balance"`
	EffectiveDailyLimit int      `json:"effective_daily_limit"`
	GlobalMinBalance    float64  `json:"global_min_balance"`
	GlobalDailyLimit    int      `json:"global_daily_limit"`
}

func (s *SubsiteConsoleService) resolveGlobalTicketPolicy(ctx context.Context) (float64, int) {
	globalMin := ticket.DefaultTicketMinCreateBalance
	globalDaily := ticket.DefaultTicketDailyLimit
	if s == nil || s.settingService == nil {
		return globalMin, globalDaily
	}
	if raw, err := s.settingService.GetRawSetting(ctx, SettingKeyTicketMinBalance); err == nil {
		globalMin = ticket.ParseTicketMinBalance(raw)
	}
	if raw, err := s.settingService.GetRawSetting(ctx, SettingKeyTicketDailyLimit); err == nil {
		globalDaily = ticket.ParseTicketDailyLimit(raw)
	}
	return globalMin, globalDaily
}

func buildSubsiteTicketSettingsView(cfg ticket.SubsiteTicketSettings, globalMin float64, globalDaily int) *SubsiteTicketSettingsView {
	effMin := globalMin
	if cfg.MinBalance != nil {
		effMin = *cfg.MinBalance
	}
	effDaily := globalDaily
	if cfg.DailyLimit != nil {
		effDaily = *cfg.DailyLimit
	}
	return &SubsiteTicketSettingsView{
		MinBalance:          cfg.MinBalance,
		DailyLimit:          cfg.DailyLimit,
		EffectiveMinBalance: effMin,
		EffectiveDailyLimit: effDaily,
		GlobalMinBalance:    globalMin,
		GlobalDailyLimit:    globalDaily,
	}
}

// GetOwnerTicketSettings returns the subsite's ticket threshold/daily-limit overrides and effective values.
func (s *SubsiteConsoleService) GetOwnerTicketSettings(ctx context.Context, subsite *Subsite) (*SubsiteTicketSettingsView, error) {
	if s == nil || subsite == nil || subsite.ID <= 0 {
		return nil, ErrServiceUnavailable
	}
	globalMin, globalDaily := s.resolveGlobalTicketPolicy(ctx)
	var cfg ticket.SubsiteTicketSettings
	if s.settingService != nil {
		if raw, err := s.settingService.GetRawSetting(ctx, ticket.SubsiteTicketSettingsKey(subsite.ID)); err == nil {
			cfg = ticket.ParseSubsiteTicketSettings(raw)
		}
	}
	return buildSubsiteTicketSettingsView(cfg, globalMin, globalDaily), nil
}

// UpdateOwnerTicketSettings validates and saves per-subsite ticket thresholds (nil inherits default; 0 disables).
func (s *SubsiteConsoleService) UpdateOwnerTicketSettings(ctx context.Context, subsite *Subsite, input ticket.SubsiteTicketSettings) (*SubsiteTicketSettingsView, error) {
	if s == nil || subsite == nil || subsite.ID <= 0 || s.settingService == nil {
		return nil, ErrServiceUnavailable
	}
	if input.MinBalance != nil {
		if err := ticket.ValidateTicketMinBalance(*input.MinBalance); err != nil {
			return nil, err
		}
	}
	if input.DailyLimit != nil {
		if err := ticket.ValidateTicketDailyLimit(*input.DailyLimit); err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("marshal subsite ticket settings: %w", err)
	}
	if err := s.settingService.SetRawSetting(ctx, ticket.SubsiteTicketSettingsKey(subsite.ID), string(encoded)); err != nil {
		return nil, err
	}
	globalMin, globalDaily := s.resolveGlobalTicketPolicy(ctx)
	return buildSubsiteTicketSettingsView(input, globalMin, globalDaily), nil
}

func (s *SubsiteConsoleService) ReplyOwnerTicket(ctx context.Context, subsite *Subsite, ticketID int64, content string) (*SubsiteTicketMessageItem, error) {
	return s.ReplyOwnerTicketWithAttachments(ctx, subsite, ticketID, content, nil)
}

func (s *SubsiteConsoleService) ReplyOwnerTicketWithAttachments(ctx context.Context, subsite *Subsite, ticketID int64, content string, attachmentIDs []int64) (*SubsiteTicketMessageItem, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	normalizedIDs, err := ticket.NormalizeAttachmentIDs(attachmentIDs)
	if err != nil {
		return nil, err
	}
	cleanContent, imageOnly, err := normalizeSubsiteTicketMessageContent(content, len(normalizedIDs) > 0)
	if err != nil {
		return nil, err
	}
	if len(normalizedIDs) > 0 {
		attRepo, ok := repo.(SubsiteTicketAttachmentRepository)
		if !ok {
			return nil, ErrServiceUnavailable
		}
		return attRepo.ReplySubsiteTicketWithAttachments(ctx, subsite.ID, subsite.OwnerUserID, ticketID, cleanContent, normalizedIDs, imageOnly)
	}
	return repo.ReplySubsiteTicket(ctx, subsite.ID, subsite.OwnerUserID, ticketID, cleanContent)
}

func (s *SubsiteConsoleService) UploadOwnerTicketAttachment(ctx context.Context, subsite *Subsite, in ticket.UploadTicketAttachmentInput) (*ticket.TicketAttachment, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	attRepo, ok := repo.(SubsiteTicketAttachmentRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}
	contentType, width, height, err := ticket.DetectImage(in.Data)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(in.Data)
	record := ticket.TicketAttachmentRecord{
		FileName:    ticket.SanitizeAttachmentFileName(in.FileName, contentType),
		ContentType: contentType,
		SizeBytes:   len(in.Data),
		Width:       width,
		Height:      height,
		SHA256:      hex.EncodeToString(sum[:]),
		Data:        in.Data,
	}
	return attRepo.UploadSubsiteTicketAttachment(ctx, subsite.ID, subsite.OwnerUserID, record)
}

func (s *SubsiteConsoleService) GetOwnerTicketAttachment(ctx context.Context, subsite *Subsite, ticketID, attachmentID int64) (*ticket.TicketAttachmentContent, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if ticketID <= 0 || attachmentID <= 0 {
		return nil, ticket.InvalidRequest("invalid ticket or attachment ID")
	}
	attRepo, ok := repo.(SubsiteTicketAttachmentRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}
	att, err := attRepo.GetSubsiteTicketAttachment(ctx, subsite.ID, subsite.OwnerUserID, ticketID, attachmentID)
	if err != nil {
		return nil, err
	}
	if att == nil || !ticket.IsAllowedTicketImageContentType(att.ContentType) {
		return nil, ticket.ErrTicketAttachmentNotFound
	}
	return att, nil
}

func (s *SubsiteConsoleService) DeletePendingOwnerTicketAttachment(ctx context.Context, subsite *Subsite, attachmentID int64) error {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	if attachmentID <= 0 {
		return ticket.InvalidRequest("invalid attachment ID")
	}
	attRepo, ok := repo.(SubsiteTicketAttachmentRepository)
	if !ok {
		return ErrServiceUnavailable
	}
	return attRepo.DeletePendingSubsiteTicketAttachment(ctx, subsite.ID, subsite.OwnerUserID, attachmentID)
}

func (s *SubsiteConsoleService) UpdateOwnerTicketStatus(ctx context.Context, subsite *Subsite, ticketID int64, status string) (*ticket.Ticket, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	dbStatus, ok := normalizeSubsiteTicketStatus(status)
	if !ok {
		return nil, infraerrors.BadRequest("INVALID_TICKET_STATUS", "unsupported ticket status")
	}
	return repo.UpdateSubsiteTicketStatus(ctx, subsite.ID, subsite.OwnerUserID, ticketID, dbStatus)
}

func normalizeSubsiteTicketPriority(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "high":
		return "high"
	case "urgent":
		return "urgent"
	default:
		// Map "low", "normal", or empty to valid DB CHECK value "normal".
		return "normal"
	}
}

func normalizeSubsiteTicketStatus(raw string) (string, bool) {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "open":
		return "open", true
	case "in_progress":
		return "in_progress", true
	case "pending", "waiting_user":
		return "waiting_user", true
	case "resolved":
		return "resolved", true
	case "closed":
		return "closed", true
	default:
		return "", false
	}
}

// --- Super-Admin Subsite Operations ---

type AdminSubsiteDetailView struct {
	Subsite              Subsite
	Domains              []SubsiteDomain
	DownstreamUsersCount int64
	Wallet               SubsiteWallet
}

type AdminCreateSubsiteInput struct {
	OwnerUserID          int64
	SiteName             string
	InitialDomain        string
	RebateMode           string
	MainSiteAffPolicy    string
	MaxMarkupRatio       float64
	CommissionFreezeDays *int
	DailyTransferLimit   *float64
	AutoApproveDomains   *bool
}

func (s *SubsiteConsoleService) AdminListSubsites(ctx context.Context, filter SubsiteListFilter) ([]AdminSubsiteDetailView, *pagination.PaginationResult, error) {
	repo := s.repo()
	if repo == nil {
		return nil, nil, ErrServiceUnavailable
	}
	items, pageRes, err := repo.ListSubsites(ctx, filter)
	if err != nil {
		return nil, nil, err
	}
	if len(items) == 0 {
		return []AdminSubsiteDetailView{}, pageRes, nil
	}
	ids := make([]int64, len(items))
	for i := range items {
		ids[i] = items[i].ID
	}
	userCounts, err := repo.CountUsersBySubsiteIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	domainMap, err := repo.ListDomainsBySubsiteIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	walletMap, err := repo.GetWalletsBySubsiteIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}

	out := make([]AdminSubsiteDetailView, 0, len(items))
	for i := range items {
		sub := items[i]
		domains := domainMap[sub.ID]
		if domains == nil {
			domains = []SubsiteDomain{}
		}
		out = append(out, AdminSubsiteDetailView{
			Subsite:              sub,
			Domains:              domains,
			DownstreamUsersCount: userCounts[sub.ID],
			Wallet:               walletMap[sub.ID],
		})
	}
	return out, pageRes, nil
}

func (s *SubsiteConsoleService) AdminGetSubsite(ctx context.Context, subsiteID int64) (*AdminSubsiteDetailView, error) {
	repo := s.repo()
	if repo == nil {
		return nil, ErrServiceUnavailable
	}
	sub, err := repo.GetSubsiteByID(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	if sub.OwnerEmail == "" && s.userRepo != nil {
		if owner, oErr := s.userRepo.GetByID(ctx, sub.OwnerUserID); oErr == nil && owner != nil {
			sub.OwnerEmail = owner.Email
			sub.OwnerUsername = owner.Username
		}
	}
	domains, err := repo.ListDomainsBySubsiteID(ctx, sub.ID)
	if err != nil {
		return nil, err
	}
	if domains == nil {
		domains = []SubsiteDomain{}
	}
	counts, err := repo.CountUsersBySubsiteIDs(ctx, []int64{sub.ID})
	if err != nil {
		return nil, err
	}
	wallet, err := repo.EnsureWallet(ctx, sub.ID)
	if err != nil {
		return nil, err
	}
	return &AdminSubsiteDetailView{
		Subsite:              *sub,
		Domains:              domains,
		DownstreamUsersCount: counts[sub.ID],
		Wallet:               *wallet,
	}, nil
}

func (s *SubsiteConsoleService) AdminCreateSubsite(ctx context.Context, adminUserID int64, input AdminCreateSubsiteInput) (*AdminSubsiteDetailView, error) {
	repo := s.repo()
	if repo == nil || s.userRepo == nil {
		return nil, ErrServiceUnavailable
	}
	if input.OwnerUserID <= 0 {
		return nil, infraerrors.BadRequest("OWNER_USER_ID_REQUIRED", "owner_user_id is required")
	}
	owner, err := s.userRepo.GetByID(ctx, input.OwnerUserID)
	if err != nil {
		return nil, err
	}
	if owner == nil {
		return nil, ErrUserNotFound
	}
	if app, appErr := repo.GetLatestApplicationByUserID(ctx, owner.ID); appErr == nil && app != nil && app.Status == SubsiteApplicationStatusPending {
		return nil, ErrSubsiteApplicationPending
	} else if appErr != nil && !errors.Is(appErr, ErrSubsiteApplicationNotFound) {
		return nil, appErr
	}

	cleanName := SanitizeSubsitePlainText(input.SiteName, 120)
	if cleanName == "" {
		return nil, infraerrors.BadRequest("SUBSITE_NAME_REQUIRED", "site_name is required")
	}

	rebateMode := strings.TrimSpace(input.RebateMode)
	needDefaultRebate := rebateMode == ""
	needDefaultFreeze := input.CommissionFreezeDays == nil
	defaultRebateMode := SubsiteDefaultRebateMode
	defaultFreezeDays := SubsiteDefaultCommissionFreezeDay
	if needDefaultRebate || needDefaultFreeze {
		var resolveErr error
		defaultRebateMode, defaultFreezeDays, resolveErr = s.subsiteService.ResolveNewSubsiteDefaultsStrict(ctx)
		if resolveErr != nil {
			return nil, resolveErr
		}
	}
	if needDefaultRebate {
		rebateMode = defaultRebateMode
	}
	if rebateMode != SubsiteRebateModeSpreadOnly && rebateMode != SubsiteRebateModeHybrid {
		return nil, infraerrors.BadRequest("INVALID_REBATE_MODE", "rebate_mode must be spread_only or hybrid")
	}
	mainSiteAffPolicy, err := NormalizeSubsiteMainSiteAffPolicy(input.MainSiteAffPolicy)
	if err != nil {
		return nil, err
	}

	maxMarkup := input.MaxMarkupRatio
	if math.IsNaN(maxMarkup) || math.IsInf(maxMarkup, 0) {
		return nil, infraerrors.BadRequest("INVALID_MAX_MARKUP_RATIO", "max_markup_ratio must be a positive number <= 999999")
	}
	if maxMarkup == 0 {
		maxMarkup = SubsiteDefaultMaxMarkupRatio
	}
	// max_markup_ratio is retained for schema backward compatibility only (uncapped subsite pricing);
	// guard only against non-positive values or PostgreSQL NUMERIC(12,6) overflow (0 < v <= 999999).
	if maxMarkup <= 0 || maxMarkup > 999999 {
		return nil, infraerrors.BadRequest("INVALID_MAX_MARKUP_RATIO", "max_markup_ratio must be a positive number <= 999999")
	}

	freezeDays := defaultFreezeDays
	if input.CommissionFreezeDays != nil {
		freezeDays = *input.CommissionFreezeDays
	}
	if freezeDays < SubsiteCommissionFreezeDaysMin || freezeDays > SubsiteCommissionFreezeDaysMax {
		return nil, infraerrors.BadRequest("INVALID_FREEZE_DAYS", "commission_freeze_days must be between 0 and 365")
	}

	dailyTransferLimit := SubsiteDefaultDailyTransferLimit
	if input.DailyTransferLimit != nil {
		if math.IsNaN(*input.DailyTransferLimit) || math.IsInf(*input.DailyTransferLimit, 0) ||
			*input.DailyTransferLimit < 0 || *input.DailyTransferLimit > SubsiteMaxMonetaryAmount {
			return nil, infraerrors.BadRequest("INVALID_TRANSFER_LIMIT", "daily_transfer_limit must be between 0 and 1000000000")
		}
		dailyTransferLimit = *input.DailyTransferLimit
	}
	autoApproveDomains := true
	if input.AutoApproveDomains != nil {
		autoApproveDomains = *input.AutoApproveDomains
	}

	initialDom := strings.TrimSpace(input.InitialDomain)
	if initialDom != "" {
		normDom, domErr := NormalizeSubsiteDomain(initialDom)
		if domErr != nil {
			return nil, domErr
		}
		if s.subsiteService.isReservedDomain(ctx, normDom) {
			return nil, ErrSubsiteDomainReserved
		}
		existingDom, lookupErr := repo.GetDomainByName(ctx, normDom)
		if lookupErr == nil && existingDom != nil {
			return nil, ErrSubsiteDomainExists
		}
		if lookupErr != nil && !errors.Is(lookupErr, ErrSubsiteDomainNotFound) {
			return nil, lookupErr
		}
		initialDom = normDom
	}

	now := time.Now().UTC()
	approver := adminUserID
	showRateHintsDefault := true
	sub := &Subsite{
		OwnerUserID:             owner.ID,
		Status:                  SubsiteStatusActive,
		SiteName:                cleanName,
		ShowMainAnnouncements:   true,
		ShowSelfOperatedMonitor: true,
		ShowRateChangeHints:     &showRateHintsDefault,
		AutoApproveDomains:      autoApproveDomains,
		RebateMode:              rebateMode,
		MainSiteAffPolicy:       mainSiteAffPolicy,
		MaxMarkupRatio:          maxMarkup,
		CommissionFreezeDays:    freezeDays,
		DailyTransferLimit:      dailyTransferLimit,
		ApprovedAt:              &now,
		ApprovedBy:              &approver,
	}
	if err := repo.CreateSubsite(ctx, sub); err != nil {
		return nil, err
	}
	defer s.subsiteService.InvalidateCaches(ctx)
	s.invalidateAuthCache(ctx, owner.ID)

	if initialDom != "" {
		dom, domErr := s.subsiteService.AddDomain(ctx, sub.ID, initialDom)
		if domErr != nil {
			return nil, domErr
		}
		_ = repo.SetPrimaryDomain(ctx, sub.ID, dom.ID)
	}
	// Tx2 (independent of Tx1): auto-merge owner's residual affiliate wallet after required domain work.
	s.mergeOwnerAffiliateWalletBestEffort(ctx, owner.ID)
	return s.AdminGetSubsite(ctx, sub.ID)
}

func (s *SubsiteConsoleService) AdminResumeSubsite(ctx context.Context, subsiteID, adminUserID int64, reason string) (*AdminSubsiteDetailView, error) {
	repo := s.repo()
	if repo == nil {
		return nil, ErrServiceUnavailable
	}
	existing, err := repo.GetSubsiteByID(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	if existing.Status == SubsiteStatusClosed {
		return nil, infraerrors.BadRequest("SUBSITE_CLOSED", "closed subsite cannot be resumed")
	}
	cleanReason := SanitizeSubsitePlainText(reason, 500)
	if _, err := repo.UpdateSubsiteStatus(ctx, subsiteID, SubsiteStatusActive, &adminUserID, &cleanReason); err != nil {
		return nil, err
	}
	s.invalidateAuthCache(ctx, existing.OwnerUserID)
	s.subsiteService.InvalidateCaches(ctx)
	s.mergeOwnerAffiliateWalletBestEffort(ctx, existing.OwnerUserID)
	return s.AdminGetSubsite(ctx, subsiteID)
}

func (s *SubsiteConsoleService) AdminCloseSubsite(ctx context.Context, subsiteID, adminUserID int64, reason, migrationPolicy string) (*AdminSubsiteDetailView, error) {
	repo := s.repo()
	if repo == nil {
		return nil, ErrServiceUnavailable
	}
	cleanReason := SanitizeSubsitePlainText(reason, 500)
	if cleanReason == "" {
		return nil, infraerrors.BadRequest("CLOSE_REASON_REQUIRED", "reason is required")
	}
	policy := strings.TrimSpace(strings.ToLower(migrationPolicy))
	if policy == "" {
		policy = subsiteClosePolicyFallback
	}
	if policy != subsiteClosePolicyFallback && policy != subsiteClosePolicyKeepDisable {
		return nil, infraerrors.BadRequest("INVALID_MIGRATION_POLICY", "user_migration_policy must be fallback_main_standard or keep_disabled")
	}

	_, disabledIDs, err := repo.CloseSubsiteAtomic(ctx, subsiteID, adminUserID, cleanReason, policy == subsiteClosePolicyKeepDisable)
	if err != nil {
		return nil, err
	}
	for _, uid := range disabledIDs {
		s.revokeUserAccessEverywhere(ctx, uid, "subsite_closed_keep_disabled")
	}
	s.subsiteService.InvalidateCaches(ctx)
	return s.AdminGetSubsite(ctx, subsiteID)
}

func (s *SubsiteConsoleService) AdminActivateDomain(ctx context.Context, subsiteID, domainID int64) (*SubsiteDomain, error) {
	repo := s.repo()
	if repo == nil {
		return nil, ErrServiceUnavailable
	}
	// N-10: Subsite must be active before activating any of its domains.
	sub, subErr := repo.GetSubsiteByID(ctx, subsiteID)
	if subErr != nil {
		return nil, subErr
	}
	if sub == nil || sub.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}
	dom, err := repo.GetDomainByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if dom == nil || dom.SubsiteID != subsiteID {
		return nil, ErrSubsiteDomainNotFound
	}
	if dom.DNSVerifiedAt == nil {
		return nil, infraerrors.BadRequest("SUBSITE_DOMAIN_DNS_NOT_VERIFIED", "domain DNS ownership must be verified before activation")
	}
	if dom.IsWildcard() && s.subsiteService != nil {
		allowed, wcErr := s.subsiteService.isAllowedWildcardBaseDomain(ctx, dom.WildcardBaseDomain)
		if wcErr != nil {
			return nil, wcErr
		}
		if !allowed {
			return nil, ErrSubsiteWildcardBaseDomainNotAllowed
		}
	}
	currentPrimary, pErr := repo.GetPrimaryActiveDomain(ctx, subsiteID)
	needsPrimary := !dom.IsPrimary && (pErr != nil || currentPrimary == "")
	now := time.Now().UTC()
	nextCert := dom.CertStatus
	if nextCert == "" || nextCert == SubsiteCertStatusPendingDNS || nextCert == SubsiteCertStatusError {
		nextCert = SubsiteCertStatusPendingCert
	}
	if err := repo.UpdateDomainCertStatus(ctx, dom.ID, nextCert, "", now, SubsiteDomainStatusActive); err != nil {
		return nil, err
	}
	if needsPrimary {
		_ = repo.SetPrimaryDomain(ctx, subsiteID, dom.ID)
	}
	s.subsiteService.InvalidateCaches(ctx)
	return repo.GetDomainByID(ctx, dom.ID)
}

func (s *SubsiteConsoleService) AdminDisableDomain(ctx context.Context, subsiteID, domainID int64) (*SubsiteDomain, error) {
	repo := s.repo()
	if repo == nil {
		return nil, ErrServiceUnavailable
	}
	dom, err := repo.GetDomainByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if dom == nil || dom.SubsiteID != subsiteID {
		return nil, ErrSubsiteDomainNotFound
	}
	if err := repo.UpdateDomainStatus(ctx, dom.ID, SubsiteDomainStatusDisabled); err != nil {
		return nil, err
	}
	s.subsiteService.InvalidateCaches(ctx)
	return repo.GetDomainByID(ctx, dom.ID)
}

func (s *SubsiteConsoleService) AdminUpdateDistributableGroup(ctx context.Context, groupID int64, distributable bool, minRateMultiplier *float64) (*SubsiteDistributableGroup, error) {
	repo := s.repo()
	if repo == nil {
		return nil, ErrServiceUnavailable
	}
	if minRateMultiplier != nil && (math.IsNaN(*minRateMultiplier) || math.IsInf(*minRateMultiplier, 0) || *minRateMultiplier <= 0 || *minRateMultiplier > SubsiteMaxRateMultiplier) {
		return nil, infraerrors.BadRequest("INVALID_MIN_RATE", "subsite_min_rate_multiplier must be positive and within allowed bounds")
	}
	// N-10: Reject enabling distribution on subscription-type groups, while allowing
	// distributable=false so admins can clean up any previously marked subscription groups.
	preGroups, preErr := repo.ListAllGroupsForSubsiteAdmin(ctx)
	if preErr != nil {
		return nil, preErr
	}
	var matchedGroup SubsiteDistributableGroup
	foundGroup := false
	for _, g := range preGroups {
		if g.ID == groupID {
			if distributable && strings.EqualFold(strings.TrimSpace(g.SubscriptionType), SubscriptionTypeSubscription) {
				return nil, infraerrors.BadRequest("SUBSITE_SUBSCRIPTION_GROUP_NOT_DISTRIBUTABLE", "subscription groups cannot be distributed to subsites")
			}
			matchedGroup = g
			foundGroup = true
			break
		}
	}
	if !foundGroup {
		return nil, ErrGroupNotFound
	}
	var revokedUserIDs []int64
	if revokeRepo, ok := repo.(subsiteDistributionRevokeRepository); ok {
		var err error
		revokedUserIDs, err = revokeRepo.UpdateGroupSubsiteDistributionWithRevoke(ctx, groupID, distributable, minRateMultiplier)
		if err != nil {
			return nil, err
		}
	} else if err := repo.UpdateGroupSubsiteDistribution(ctx, groupID, distributable, minRateMultiplier); err != nil {
		return nil, err
	}
	s.subsiteService.InvalidateCaches(ctx)
	// N-4: Invalidate cached APIKey group snapshots for this group and any revoked users immediately.
	if s.authCache != nil {
		s.authCache.InvalidateAuthCacheByGroupID(ctx, groupID)
		for _, uid := range revokedUserIDs {
			s.authCache.InvalidateAuthCacheByUserID(ctx, uid)
		}
	}
	if !matchedGroup.SubsiteDistributable && distributable {
		s.subsiteService.TriggerAutoSyncDistributableGroups(ctx, []int64{groupID}, "AdminUpdateDistributableGroup")
	}
	all, err := repo.ListAllGroupsForSubsiteAdmin(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].ID == groupID {
			return &all[i], nil
		}
	}
	// If a previously distributable subscription group was just disabled for cleanup,
	// ListAllGroupsForSubsiteAdmin intentionally hides it; return its updated state.
	if !distributable && strings.EqualFold(strings.TrimSpace(matchedGroup.SubscriptionType), SubscriptionTypeSubscription) {
		matchedGroup.SubsiteDistributable = false
		matchedGroup.SubsiteMinRateMultiplier = minRateMultiplier
		matchedGroup.FloorRateMultiplier = ComputeSubsiteFloorRate(matchedGroup.RateMultiplier, minRateMultiplier)
		return &matchedGroup, nil
	}
	return nil, ErrGroupNotFound
}

func (s *SubsiteConsoleService) AdminBatchUpdateDistributableGroups(ctx context.Context, items []SubsiteDistributableGroupBatchUpdateItem) ([]SubsiteDistributableGroup, error) {
	repo := s.repo()
	if repo == nil {
		return nil, ErrServiceUnavailable
	}
	if len(items) == 0 {
		return nil, infraerrors.BadRequest("EMPTY_BATCH", "items must not be empty")
	}
	if len(items) > subsiteMaxGroupBatchSize {
		return nil, infraerrors.BadRequest("BATCH_TOO_LARGE", fmt.Sprintf("items count exceeds maximum %d", subsiteMaxGroupBatchSize))
	}

	all, err := repo.ListAllGroupsForSubsiteAdmin(ctx)
	if err != nil {
		return nil, err
	}
	groupsByID := make(map[int64]SubsiteDistributableGroup, len(all))
	for _, g := range all {
		groupsByID[g.ID] = g
	}

	seen := make(map[int64]struct{}, len(items))
	for _, item := range items {
		if item.GroupID <= 0 {
			return nil, ErrGroupNotFound
		}
		if _, dup := seen[item.GroupID]; dup {
			return nil, infraerrors.BadRequest("DUPLICATE_GROUP_ID", fmt.Sprintf("duplicate group_id %d in batch", item.GroupID))
		}
		seen[item.GroupID] = struct{}{}
		g, ok := groupsByID[item.GroupID]
		if !ok {
			return nil, ErrGroupNotFound
		}
		if item.SubsiteDistributable && strings.EqualFold(strings.TrimSpace(g.SubscriptionType), SubscriptionTypeSubscription) {
			return nil, infraerrors.BadRequest("SUBSITE_SUBSCRIPTION_GROUP_NOT_DISTRIBUTABLE", "subscription groups cannot be distributed to subsites")
		}
		if item.SubsiteMinRateMultiplier != nil &&
			(math.IsNaN(*item.SubsiteMinRateMultiplier) || math.IsInf(*item.SubsiteMinRateMultiplier, 0) || *item.SubsiteMinRateMultiplier <= 0 || *item.SubsiteMinRateMultiplier > SubsiteMaxRateMultiplier) {
			return nil, infraerrors.BadRequest("INVALID_MIN_RATE", "subsite_min_rate_multiplier must be positive and within allowed bounds")
		}
	}

	var revokedUserIDs []int64
	if revokeRepo, ok := repo.(subsiteDistributionRevokeRepository); ok {
		revokedUserIDs, err = revokeRepo.BatchUpdateGroupSubsiteDistributionWithRevoke(ctx, items)
		if err != nil {
			return nil, err
		}
	} else if batchRepo, ok := repo.(subsiteBatchGroupRepository); ok {
		if err := batchRepo.BatchUpdateGroupSubsiteDistribution(ctx, items); err != nil {
			return nil, err
		}
	} else {
		for _, item := range items {
			if err := repo.UpdateGroupSubsiteDistribution(ctx, item.GroupID, item.SubsiteDistributable, item.SubsiteMinRateMultiplier); err != nil {
				return nil, err
			}
		}
	}
	s.subsiteService.InvalidateCaches(ctx)
	// N-4: Invalidate cached APIKey group snapshots for all mutated groups and revoked users.
	if s.authCache != nil {
		for _, item := range items {
			s.authCache.InvalidateAuthCacheByGroupID(ctx, item.GroupID)
		}
		for _, uid := range revokedUserIDs {
			s.authCache.InvalidateAuthCacheByUserID(ctx, uid)
		}
	}
	enabledGroupIDs := make([]int64, 0, len(items))
	for _, item := range items {
		if item.SubsiteDistributable && !groupsByID[item.GroupID].SubsiteDistributable {
			enabledGroupIDs = append(enabledGroupIDs, item.GroupID)
		}
	}
	if len(enabledGroupIDs) > 0 {
		s.subsiteService.TriggerAutoSyncDistributableGroups(ctx, enabledGroupIDs, "AdminBatchUpdateDistributableGroups")
	}
	return repo.ListAllGroupsForSubsiteAdmin(ctx)
}

// --- Self-service Subsite Application (R3 / PR2) ---

func (s *SubsiteConsoleService) ensureSubsiteFeatureEnabled(ctx context.Context) error {
	if s == nil {
		return ErrServiceUnavailable
	}
	if s.settingService != nil {
		enabled, err := s.settingService.IsSubsiteEnabled(ctx)
		if err != nil {
			return err
		}
		if !enabled {
			return ErrSubsiteDisabled
		}
		return nil
	}
	if s.subsiteService != nil {
		enabled, err := s.subsiteService.IsSubsiteEnabled(ctx)
		if err != nil {
			return err
		}
		if !enabled {
			return ErrSubsiteDisabled
		}
	}
	return nil
}

func (s *SubsiteConsoleService) GetMySubsiteApplicationStatus(ctx context.Context, userID int64) (*SubsiteApplicationStatusView, error) {
	repo := s.repo()
	if repo == nil || s.userRepo == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.ensureSubsiteFeatureEnabled(ctx); err != nil {
		return nil, err
	}
	if userID <= 0 {
		return nil, ErrUserNotFound
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, ErrUserNotFound
	}
	cfg, err := s.subsiteService.ResolveSelfApplyConfigStrict(ctx)
	if err != nil {
		return nil, err
	}

	var ownedSubsite *Subsite
	if sub, subErr := repo.GetSubsiteByOwnerUserID(ctx, userID); subErr == nil && sub != nil {
		ownedSubsite = sub
	} else if subErr != nil && !errors.Is(subErr, ErrSubsiteNotFound) {
		return nil, subErr
	}

	var latestApp *SubsiteApplication
	if app, appErr := repo.GetLatestApplicationByUserID(ctx, userID); appErr == nil && app != nil {
		latestApp = app
	} else if appErr != nil && !errors.Is(appErr, ErrSubsiteApplicationNotFound) {
		return nil, appErr
	}

	spendableDec := decimal.NewFromFloat(user.Balance).Truncate(8)
	if spendableDec.IsNegative() {
		spendableDec = decimal.Zero
	}
	spendableFloat, _ := spendableDec.Float64()

	totalRechargedDec := decimal.NewFromFloat(user.TotalRecharged).Truncate(8)
	minThresholdDec := decimal.NewFromFloat(cfg.MinTotalRecharged).Truncate(8)
	balanceFeeDec := decimal.NewFromFloat(cfg.BalanceFee).Truncate(8)

	qualMode := SubsiteQualificationBalanceFee
	if totalRechargedDec.GreaterThanOrEqual(minThresholdDec) {
		qualMode = SubsiteQualificationCumulativeRecharge
	}

	canApply := true
	blockReason := ""
	switch {
	case user.Status != StatusActive:
		canApply = false
		blockReason = "user_inactive"
	case user.SubsiteID != nil && *user.SubsiteID > 0:
		canApply = false
		blockReason = "subsite_downstream_user"
	case ownedSubsite != nil:
		canApply = false
		blockReason = "already_owns_subsite"
	case latestApp != nil && latestApp.Status == SubsiteApplicationStatusPending:
		canApply = false
		blockReason = "pending_application"
	case !cfg.SelfApplyEnabled:
		canApply = false
		blockReason = "self_apply_disabled"
	case qualMode == SubsiteQualificationBalanceFee && balanceFeeDec.IsPositive() && spendableDec.LessThan(balanceFeeDec):
		canApply = false
		blockReason = "insufficient_balance"
	}

	view := &SubsiteApplicationStatusView{
		SelfApplyEnabled:  cfg.SelfApplyEnabled,
		AutoApprove:       cfg.AutoApprove,
		MinTotalRecharged: cfg.MinTotalRecharged,
		BalanceFee:        cfg.BalanceFee,
		TotalRecharged:    user.TotalRecharged,
		SpendableBalance:  spendableFloat,
		QualificationMode: qualMode,
		CanApply:          canApply,
		BlockReason:       blockReason,
		Application:       latestApp,
	}
	if ownedSubsite != nil {
		id := ownedSubsite.ID
		view.OwnsSubsite = true
		view.OwnedSubsiteID = &id
		view.OwnedSubsiteStatus = ownedSubsite.Status
	}
	return view, nil
}

func (s *SubsiteConsoleService) SubmitSubsiteApplication(ctx context.Context, userID int64, siteName, applyReason string, maxFeeAmount *float64) (*SubsiteApplicationStatusView, error) {
	repo := s.repo()
	if repo == nil || s.userRepo == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.ensureSubsiteFeatureEnabled(ctx); err != nil {
		return nil, err
	}
	if userID <= 0 {
		return nil, ErrUserNotFound
	}
	if maxFeeAmount != nil {
		v := *maxFeeAmount
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "max_fee_amount must be non-negative")
		}
	}
	cfg, err := s.subsiteService.ResolveSelfApplyConfigStrict(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.SelfApplyEnabled {
		return nil, ErrSubsiteSelfApplyDisabled
	}

	cleanName := SanitizeSubsitePlainText(siteName, 120)
	if cleanName == "" {
		return nil, infraerrors.BadRequest("SUBSITE_NAME_REQUIRED", "site_name is required")
	}
	cleanReason := SanitizeSubsitePlainText(applyReason, 1000)
	if cleanReason == "" {
		return nil, infraerrors.BadRequest("SUBSITE_APPLY_REASON_REQUIRED", "apply_reason is required")
	}

	var maxFeeDec *decimal.Decimal
	if maxFeeAmount != nil {
		d := decimal.NewFromFloat(*maxFeeAmount).Truncate(8)
		maxFeeDec = &d
	}

	var releaseFence func()
	if cfg.BalanceFee > 0 && (maxFeeDec == nil || maxFeeDec.IsPositive()) {
		rel, fenceErr := s.acquireUserInflightBalanceFence(ctx, userID)
		if fenceErr != nil {
			return nil, fenceErr
		}
		releaseFence = rel
		defer releaseFence()
	}

	feeRefID := fmt.Sprintf("subsite-app-fee:%d:%s", userID, subsiteRandomHex(8))
	app, err := repo.CreateSubsiteApplicationAtomic(ctx, SubmitSubsiteApplicationAtomicInput{
		UserID:            userID,
		SiteName:          cleanName,
		ApplyReason:       cleanReason,
		MinTotalRecharged: decimal.NewFromFloat(cfg.MinTotalRecharged).Truncate(8),
		BalanceFee:        decimal.NewFromFloat(cfg.BalanceFee).Truncate(8),
		MaxFeeAmount:      maxFeeDec,
		FeeRefID:          feeRefID,
	})
	if err != nil {
		return nil, err
	}

	if app != nil && app.FeeAmount > 0 {
		ref := app.FeeRefID
		if ref == "" {
			ref = feeRefID
		}
		syncCommittedLiveBalanceAdjustment(s.billingCache, userID, ref, -app.FeeAmount)
		s.invalidateAuthCache(ctx, userID)
	}
	if releaseFence != nil {
		releaseFence()
	}

	var autoApprovedSub *Subsite
	if cfg.AutoApprove && app != nil && app.ID > 0 {
		defaultFreezeDays := cfg.DefaultCommissionFreezeDays
		defaultOpts := &AdminCreateSubsiteInput{
			RebateMode:           cfg.DefaultRebateMode,
			CommissionFreezeDays: &defaultFreezeDays,
		}
		approvedApp, createdSub, approveErr := repo.ApproveApplicationAtomic(ctx, app.ID, 0, "auto-approved", defaultOpts)
		if approveErr != nil {
			slog.Warn("subsite self-apply auto-approve failed; keeping application pending for admin review",
				"application_id", app.ID,
				"user_id", userID,
				"error", approveErr,
			)
		} else {
			if approvedApp != nil {
				app = approvedApp
			}
			autoApprovedSub = createdSub
			s.subsiteService.InvalidateCaches(ctx)
			s.invalidateAuthCache(ctx, userID)
			// Tx2 (independent of Tx1): auto-merge owner's residual affiliate wallet into subsite_wallets.
			s.mergeOwnerAffiliateWalletBestEffort(ctx, userID)
			s.dispatchSubsiteApplicationApprovedEmail(app, createdSub)
			if createdSub != nil {
				s.RecordAuditLog(ctx, createdSub.ID, userID, "subsite_application.auto_approve", "subsite_application", strconv.FormatInt(app.ID, 10), map[string]any{
					"user_id":            app.UserID,
					"site_name":          app.SiteName,
					"qualification_type": app.QualificationType,
					"fee_amount":         app.FeeAmount,
					"auto_approved":      true,
				}, "")
			}
		}
	}

	view, viewErr := s.GetMySubsiteApplicationStatus(ctx, userID)
	if viewErr == nil && view != nil {
		return view, nil
	}
	fallbackView := &SubsiteApplicationStatusView{
		SelfApplyEnabled:  cfg.SelfApplyEnabled,
		AutoApprove:       cfg.AutoApprove,
		MinTotalRecharged: cfg.MinTotalRecharged,
		BalanceFee:        cfg.BalanceFee,
		TotalRecharged:    app.TotalRechargedSnapshot,
		QualificationMode: app.QualificationType,
		CanApply:          false,
		BlockReason:       "pending_application",
		Application:       app,
	}
	if autoApprovedSub != nil {
		id := autoApprovedSub.ID
		fallbackView.OwnsSubsite = true
		fallbackView.OwnedSubsiteID = &id
		fallbackView.OwnedSubsiteStatus = autoApprovedSub.Status
		fallbackView.BlockReason = "already_owns_subsite"
	}
	return fallbackView, nil
}

func (s *SubsiteConsoleService) AdminListSubsiteApplications(ctx context.Context, filter SubsiteApplicationFilter) ([]SubsiteApplication, *pagination.PaginationResult, error) {
	repo := s.repo()
	if repo == nil {
		return nil, nil, ErrServiceUnavailable
	}
	return repo.ListApplications(ctx, filter)
}

func (s *SubsiteConsoleService) AdminApproveSubsiteApplication(ctx context.Context, appID, adminUserID int64, note string) (*SubsiteApplication, *AdminSubsiteDetailView, error) {
	repo := s.repo()
	if repo == nil || s.subsiteService == nil {
		return nil, nil, ErrServiceUnavailable
	}
	if appID <= 0 {
		return nil, nil, ErrSubsiteApplicationNotFound
	}
	cleanNote := SanitizeSubsitePlainText(note, 500)
	defaultRebateMode, defaultFreezeDays, err := s.subsiteService.ResolveNewSubsiteDefaultsStrict(ctx)
	if err != nil {
		return nil, nil, err
	}
	defaultOpts := &AdminCreateSubsiteInput{
		RebateMode:           defaultRebateMode,
		CommissionFreezeDays: &defaultFreezeDays,
	}
	app, sub, err := repo.ApproveApplicationAtomic(ctx, appID, adminUserID, cleanNote, defaultOpts)
	if err != nil {
		return nil, nil, err
	}
	s.subsiteService.InvalidateCaches(ctx)
	s.invalidateAuthCache(ctx, app.UserID)
	// Tx2 (independent of Tx1): auto-merge owner's residual affiliate wallet into subsite_wallets.
	s.mergeOwnerAffiliateWalletBestEffort(ctx, app.UserID)
	s.dispatchSubsiteApplicationApprovedEmail(app, sub)

	view, viewErr := s.AdminGetSubsite(ctx, sub.ID)
	if viewErr != nil || view == nil {
		view = &AdminSubsiteDetailView{
			Subsite: *sub,
			Domains: []SubsiteDomain{},
		}
	}
	return app, view, nil
}

func (s *SubsiteConsoleService) dispatchSubsiteApplicationApprovedEmail(app *SubsiteApplication, sub *Subsite) {
	if s == nil || s.emailService == nil || app == nil {
		return
	}
	appCopy := *app
	var subCopy *Subsite
	if sub != nil {
		cp := *sub
		subCopy = &cp
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("subsite application approved email panicked", "application_id", appCopy.ID, "user_id", appCopy.UserID, "panic", r)
			}
		}()
		notifyCtx, cancel := context.WithTimeout(WithoutSubsiteTenant(context.Background()), 15*time.Second)
		defer cancel()
		s.sendSubsiteApplicationApprovedEmail(notifyCtx, &appCopy, subCopy)
	}()
}

// sendSubsiteApplicationApprovedEmail resolves the applicant's email and sends the
// approval notice synchronously over the platform main-site SMTP context.
func (s *SubsiteConsoleService) sendSubsiteApplicationApprovedEmail(ctx context.Context, app *SubsiteApplication, sub *Subsite) bool {
	if s == nil || s.emailService == nil || app == nil {
		return false
	}
	mainCtx := WithoutSubsiteTenant(ctx)
	recipientEmail := strings.TrimSpace(app.UserEmail)
	recipientName := strings.TrimSpace(app.UserUsername)
	if recipientEmail == "" && s.userRepo != nil && app.UserID > 0 {
		if user, err := s.userRepo.GetByID(mainCtx, app.UserID); err == nil && user != nil {
			recipientEmail = strings.TrimSpace(user.Email)
			if recipientName == "" {
				recipientName = strings.TrimSpace(user.Username)
			}
		} else if err != nil {
			slog.Warn("subsite application approved email: lookup applicant failed",
				"application_id", app.ID,
				"user_id", app.UserID,
				"error", err,
			)
		}
	}
	if recipientEmail == "" {
		slog.Warn("subsite application approved email skipped: applicant has no email",
			"application_id", app.ID,
			"user_id", app.UserID,
		)
		return false
	}

	subsiteName := strings.TrimSpace(app.SiteName)
	if sub != nil && strings.TrimSpace(sub.SiteName) != "" {
		subsiteName = strings.TrimSpace(sub.SiteName)
	}
	approvedAt := time.Now().UTC()
	if app.ReviewedAt != nil && !app.ReviewedAt.IsZero() {
		approvedAt = app.ReviewedAt.UTC()
	} else if sub != nil && sub.ApprovedAt != nil && !sub.ApprovedAt.IsZero() {
		approvedAt = sub.ApprovedAt.UTC()
	}

	consoleURL := ""
	if s.settingService != nil {
		if baseURL := strings.TrimRight(strings.TrimSpace(s.settingService.GetFrontendURL(mainCtx)), "/"); baseURL != "" {
			consoleURL = email.SanitizeSubsiteConsoleNoticeURL(baseURL + "/subsite-admin")
		}
	}

	return s.emailService.SendSubsiteApplicationApprovedNotice(mainCtx, email.SubsiteApplicationApprovedEmailInput{
		ApplicationID:  app.ID,
		UserID:         app.UserID,
		RecipientEmail: recipientEmail,
		RecipientName:  recipientName,
		SubsiteName:    subsiteName,
		ReviewNote:     app.ReviewNote,
		ApprovedAt:     approvedAt,
		ConsoleURL:     consoleURL,
	})
}

func (s *SubsiteConsoleService) AdminRejectSubsiteApplication(ctx context.Context, appID, adminUserID int64, reason string) (*SubsiteApplication, error) {
	return s.adminRejectOrCloseApplication(ctx, appID, adminUserID, SubsiteApplicationStatusRejected, reason, "REJECT_REASON_REQUIRED")
}

func (s *SubsiteConsoleService) AdminCloseSubsiteApplication(ctx context.Context, appID, adminUserID int64, reason string) (*SubsiteApplication, error) {
	return s.adminRejectOrCloseApplication(ctx, appID, adminUserID, SubsiteApplicationStatusClosed, reason, "CLOSE_REASON_REQUIRED")
}

func (s *SubsiteConsoleService) adminRejectOrCloseApplication(ctx context.Context, appID, adminUserID int64, targetStatus, reason, emptyErrCode string) (*SubsiteApplication, error) {
	repo := s.repo()
	if repo == nil {
		return nil, ErrServiceUnavailable
	}
	if appID <= 0 {
		return nil, ErrSubsiteApplicationNotFound
	}
	cleanReason := SanitizeSubsitePlainText(reason, 500)
	if cleanReason == "" {
		return nil, infraerrors.BadRequest(emptyErrCode, "reason is required")
	}
	refundRefID := fmt.Sprintf("subsite-app-refund:%d", appID)
	app, refundedDec, err := repo.RejectOrCloseApplicationAtomic(ctx, appID, adminUserID, targetStatus, cleanReason, refundRefID)
	if err != nil {
		return nil, err
	}
	if refundedDec.IsPositive() {
		refundedFloat, _ := refundedDec.Float64()
		syncCommittedLiveBalanceAdjustment(s.billingCache, app.UserID, refundRefID, refundedFloat)
		s.invalidateAuthCache(ctx, app.UserID)
	}
	return app, nil
}

// --- Internal helpers ---

func (s *SubsiteConsoleService) invalidateAuthCache(ctx context.Context, userID int64) {
	if s == nil || s.authCache == nil || userID <= 0 {
		return
	}
	s.authCache.InvalidateAuthCacheByUserID(ctx, userID)
}

func (s *SubsiteConsoleService) revokeUserAccessEverywhere(ctx context.Context, userID int64, reason string) {
	if s == nil || userID <= 0 {
		return
	}
	revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if s.authService != nil {
		if err := s.authService.RevokeAllUserTokens(revokeCtx, userID); err != nil {
			slog.Warn("subsite revoke all user tokens failed", "user_id", userID, "reason", reason, "error", err)
		}
		s.authService.RevokePersonalAPIKeyQuietly(revokeCtx, userID, reason)
	}
	if s.totpService != nil {
		if err := s.totpService.RevokeTwoFactorGrantsForUser(revokeCtx, userID); err != nil {
			slog.Warn("subsite revoke two-factor grants failed", "user_id", userID, "reason", reason, "error", err)
		}
	}
	s.invalidateAuthCache(revokeCtx, userID)
}

func subsiteRandomHex(byteLen int) string {
	b := make([]byte, byteLen)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UTC().UnixNano())
	}
	return hex.EncodeToString(b)
}

func generateSubsiteRedeemCode() (string, error) {
	return generateSubsitePrefixedCode("SUB")
}

func generateSubsiteBonusRedeemCode() (string, error) {
	return generateSubsitePrefixedCode("SBNS")
}

func generateSubsitePrefixedCode(prefix string) (string, error) {
	// Format: <PREFIX>-XXXX-XXXX-XXXX (12 random chars from unambiguous base32 alphabet = 60 bits entropy)
	const groups = 3
	const groupLen = 4
	parts := make([]string, groups)
	alphaLen := big.NewInt(int64(len(subsiteRedeemCodeAlphabet)))
	for g := 0; g < groups; g++ {
		buf := make([]byte, groupLen)
		for i := 0; i < groupLen; i++ {
			n, err := rand.Int(rand.Reader, alphaLen)
			if err != nil {
				return "", err
			}
			buf[i] = subsiteRedeemCodeAlphabet[n.Int64()]
		}
		parts[g] = string(buf)
	}
	return prefix + "-" + strings.Join(parts, "-"), nil
}

// --- R1: Subsite Custom Invite Rebate Config & Per-User Rates ---

type SubsiteOwnerAffiliateConfig struct {
	Enabled                  bool     `json:"enabled"`
	RatePercent              *float64 `json:"rate_percent"`
	PlatformBaselinePercent  float64  `json:"platform_baseline_percent"`
	PlatformAffiliateEnabled bool     `json:"platform_affiliate_enabled"`
	RebateFreezeHours        int      `json:"rebate_freeze_hours"`
	AvailableCommission      float64  `json:"available_commission"`
	DebtBalance              float64  `json:"debt_balance"`
	OwnerBalance             float64  `json:"owner_balance"`
	OwnerFrozenBalance       float64  `json:"owner_frozen_balance"`
	OwnerSpendableBalance    float64  `json:"owner_spendable_balance"`
}

type SubsiteAffiliateUserRateView struct {
	SubsiteID   int64      `json:"subsite_id"`
	UserID      int64      `json:"user_id"`
	Email       string     `json:"email"`
	Username    string     `json:"username"`
	Status      string     `json:"status,omitempty"`
	RatePercent *float64   `json:"rate_percent"`
	UpdatedBy   *int64     `json:"updated_by,omitempty"`
	CreatedAt   *time.Time `json:"created_at,omitempty"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty"`
}

func validateSubsiteInviteRatePercent(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
		return ErrSubsiteInviteRateInvalid
	}
	return nil
}

func (s *SubsiteConsoleService) resolvePlatformBaselineInviteRate(ctx context.Context) float64 {
	if s != nil && s.settingService != nil {
		return clampAffiliateRebateRate(s.settingService.GetAffiliateRebateRatePercent(ctx))
	}
	return AffiliateRebateRateDefault
}

func (s *SubsiteConsoleService) GetOwnerAffiliateConfig(ctx context.Context, subsite *Subsite) (*SubsiteOwnerAffiliateConfig, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	s.mergeOwnerAffiliateWalletBestEffort(ctx, subsite.OwnerUserID)
	s.thawSubsiteCommissionsBestEffort(ctx, subsite.ID)
	var availComm, debtBalance float64
	if wallet, err := repo.EnsureWallet(ctx, subsite.ID); err != nil {
		return nil, err
	} else if wallet != nil {
		availComm = wallet.AvailableCommission
		debtBalance = wallet.DebtBalance
	}
	var ownerBalance, ownerFrozen, ownerSpendable float64
	if s.userRepo != nil {
		owner, err := s.userRepo.GetByID(ctx, subsite.OwnerUserID)
		if err != nil && !errors.Is(err, ErrUserNotFound) {
			return nil, err
		}
		if owner != nil {
			ownerBalance = owner.Balance
			ownerFrozen = owner.FrozenBalance
			spendDec := decimal.NewFromFloat(owner.Balance).Truncate(8)
			if spendDec.IsNegative() {
				spendDec = decimal.Zero
			}
			ownerSpendable, _ = spendDec.Float64()
		}
	}
	platformAffiliateEnabled := true
	rebateFreezeHours := 0
	if s.settingService != nil {
		platformAffiliateEnabled = s.settingService.IsAffiliateEnabled(ctx)
		rebateFreezeHours = s.settingService.GetAffiliateRebateFreezeHours(ctx)
	}
	return &SubsiteOwnerAffiliateConfig{
		Enabled:                  subsite.IsInviteRebateEnabled(),
		RatePercent:              subsite.InviteRebateRatePercent,
		PlatformBaselinePercent:  s.resolvePlatformBaselineInviteRate(ctx),
		PlatformAffiliateEnabled: platformAffiliateEnabled,
		RebateFreezeHours:        rebateFreezeHours,
		AvailableCommission:      availComm,
		DebtBalance:              debtBalance,
		OwnerBalance:             ownerBalance,
		OwnerFrozenBalance:       ownerFrozen,
		OwnerSpendableBalance:    ownerSpendable,
	}, nil
}

func (s *SubsiteConsoleService) UpdateOwnerAffiliateConfig(
	ctx context.Context,
	subsite *Subsite,
	enabled *bool,
	ratePercent *float64,
	clearRate bool,
) (*SubsiteOwnerAffiliateConfig, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if ratePercent != nil {
		if err := validateSubsiteInviteRatePercent(*ratePercent); err != nil {
			return nil, err
		}
	}
	updated, err := repo.UpdateSubsiteInviteRebateConfig(ctx, subsite.ID, SubsiteInviteRebateConfigUpdateInput{
		InviteRebateEnabled:     enabled,
		InviteRebateRatePercent: ratePercent,
		ClearInviteRatePercent:  clearRate,
	})
	if err != nil {
		return nil, err
	}
	s.subsiteService.InvalidateCaches(ctx)
	return s.GetOwnerAffiliateConfig(ctx, updated)
}

func (s *SubsiteConsoleService) ensureSubsiteInviteRateTarget(ctx context.Context, subsite *Subsite, targetUserID int64) error {
	if targetUserID <= 0 || subsite == nil {
		return ErrSubsiteUserNotMember
	}
	if targetUserID == subsite.OwnerUserID {
		return nil
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return err
	}
	repo := s.repo()
	if repo == nil {
		return ErrServiceUnavailable
	}
	_, err := repo.GetSubsiteUserByID(ctx, subsite.ID, targetUserID)
	return err
}

func (s *SubsiteConsoleService) hydrateAffiliateUserRateViews(
	ctx context.Context,
	subsiteID int64,
	rates []SubsiteUserInviteRate,
) ([]SubsiteAffiliateUserRateView, error) {
	out := make([]SubsiteAffiliateUserRateView, 0, len(rates))
	for i := range rates {
		r := rates[i]
		rp := r.RatePercent
		ca := r.CreatedAt
		ua := r.UpdatedAt
		view := SubsiteAffiliateUserRateView{
			SubsiteID:   subsiteID,
			UserID:      r.UserID,
			RatePercent: &rp,
			UpdatedBy:   r.UpdatedBy,
			CreatedAt:   &ca,
			UpdatedAt:   &ua,
		}
		if s.userRepo != nil {
			u, uErr := s.userRepo.GetByID(ctx, r.UserID)
			if uErr != nil && !errors.Is(uErr, ErrUserNotFound) {
				return nil, uErr
			}
			if u != nil {
				view.Email = u.Email
				view.Username = u.Username
				view.Status = u.Status
			}
		}
		out = append(out, view)
	}
	return out, nil
}

func (s *SubsiteConsoleService) ListOwnerAffiliateUserRates(
	ctx context.Context,
	subsite *Subsite,
	filter SubsiteUserFilter,
	configuredOnly bool,
) ([]SubsiteAffiliateUserRateView, *pagination.PaginationResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	searchTrim := strings.ToLower(strings.TrimSpace(filter.Search))
	statusTrim := strings.ToLower(strings.TrimSpace(filter.Status))
	if configuredOnly {
		if searchTrim == "" && statusTrim == "" {
			rates, pageRes, err := repo.ListSubsiteUserInviteRates(ctx, subsite.ID, filter.PaginationParams)
			if err != nil {
				return nil, nil, err
			}
			out, err := s.hydrateAffiliateUserRateViews(ctx, subsite.ID, rates)
			if err != nil {
				return nil, nil, err
			}
			return out, pageRes, nil
		}

		// When filtering configured overrides by search/status, fetch configured rows
		// in bounded pages so the search filter is actually applied before pagination.
		const fetchBatchSize = 500
		var allRates []SubsiteUserInviteRate
		for page := 1; ; page++ {
			batch, batchPage, err := repo.ListSubsiteUserInviteRates(ctx, subsite.ID, pagination.PaginationParams{
				Page:     page,
				PageSize: fetchBatchSize,
			})
			if err != nil {
				return nil, nil, err
			}
			allRates = append(allRates, batch...)
			if len(batch) < fetchBatchSize || batchPage == nil || int64(len(allRates)) >= batchPage.Total {
				break
			}
		}
		hydrated, err := s.hydrateAffiliateUserRateViews(ctx, subsite.ID, allRates)
		if err != nil {
			return nil, nil, err
		}
		parsedSearchID, hasParsedSearchID := parsePositiveSubsiteSearchID(filter.Search)
		matched := make([]SubsiteAffiliateUserRateView, 0, len(hydrated))
		var exactMatched []SubsiteAffiliateUserRateView
		for _, item := range hydrated {
			if statusTrim != "" && strings.ToLower(strings.TrimSpace(item.Status)) != statusTrim {
				continue
			}
			if searchTrim != "" {
				uidStr := strconv.FormatInt(item.UserID, 10)
				idMatch := (hasParsedSearchID && item.UserID == parsedSearchID) || strings.Contains(uidStr, searchTrim)
				if !idMatch &&
					!strings.Contains(strings.ToLower(item.Email), searchTrim) &&
					!strings.Contains(strings.ToLower(item.Username), searchTrim) {
					continue
				}
			}
			if hasParsedSearchID && item.UserID == parsedSearchID {
				exactMatched = append(exactMatched, item)
			} else {
				matched = append(matched, item)
			}
		}
		if len(exactMatched) > 0 {
			matched = append(exactMatched, matched...)
		}
		page := filter.Page
		if page <= 0 {
			page = 1
		}
		pageSize := filter.PageSize
		if pageSize <= 0 {
			pageSize = 20
		}
		total := int64(len(matched))
		start := (page - 1) * pageSize
		if start > len(matched) {
			start = len(matched)
		}
		end := start + pageSize
		if end > len(matched) {
			end = len(matched)
		}
		pages := int((total + int64(pageSize) - 1) / int64(pageSize))
		if pages < 1 && total > 0 {
			pages = 1
		}
		return matched[start:end], &pagination.PaginationResult{
			Total:    total,
			Page:     page,
			PageSize: pageSize,
			Pages:    pages,
		}, nil
	}

	users, pageRes, err := repo.ListSubsiteUsers(ctx, subsite.ID, filter)
	if err != nil {
		return nil, nil, err
	}
	if len(users) == 0 && (pageRes == nil || pageRes.Total == 0) &&
		searchTrim == "" && statusTrim == "" {
		rates, ratePage, rErr := repo.ListSubsiteUserInviteRates(ctx, subsite.ID, filter.PaginationParams)
		if rErr != nil {
			return nil, nil, rErr
		}
		if len(rates) > 0 {
			out, err := s.hydrateAffiliateUserRateViews(ctx, subsite.ID, rates)
			if err != nil {
				return nil, nil, err
			}
			return out, ratePage, nil
		}
	}

	rateMap := make(map[int64]SubsiteUserInviteRate)
	rates, rPage, rErr := repo.ListSubsiteUserInviteRates(ctx, subsite.ID, pagination.PaginationParams{Page: 1, PageSize: 500})
	if rErr != nil {
		return nil, nil, rErr
	}
	for i := range rates {
		rateMap[rates[i].UserID] = rates[i]
	}
	if rPage != nil && rPage.Total > int64(len(rates)) {
		for i := range users {
			if _, ok := rateMap[users[i].ID]; !ok {
				r, gErr := repo.GetSubsiteUserInviteRate(ctx, subsite.ID, users[i].ID)
				if gErr != nil {
					return nil, nil, gErr
				}
				if r != nil {
					rateMap[users[i].ID] = *r
				}
			}
		}
	}

	out := make([]SubsiteAffiliateUserRateView, 0, len(users))
	for i := range users {
		u := users[i]
		view := SubsiteAffiliateUserRateView{
			SubsiteID: subsite.ID,
			UserID:    u.ID,
			Email:     u.Email,
			Username:  u.Username,
			Status:    u.Status,
		}
		if r, ok := rateMap[u.ID]; ok {
			rp := r.RatePercent
			ca := r.CreatedAt
			ua := r.UpdatedAt
			view.RatePercent = &rp
			view.UpdatedBy = r.UpdatedBy
			view.CreatedAt = &ca
			view.UpdatedAt = &ua
		}
		out = append(out, view)
	}
	return out, pageRes, nil
}

func (s *SubsiteConsoleService) SetOwnerUserAffiliateRate(
	ctx context.Context,
	subsite *Subsite,
	actorUserID, targetUserID int64,
	ratePercent float64,
) (*SubsiteUserInviteRate, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if err := validateSubsiteInviteRatePercent(ratePercent); err != nil {
		return nil, err
	}
	if err := s.ensureSubsiteInviteRateTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	var updatedBy *int64
	if actorUserID > 0 {
		updatedBy = &actorUserID
	}
	saved, err := repo.UpsertSubsiteUserInviteRate(ctx, &SubsiteUserInviteRate{
		SubsiteID:   subsite.ID,
		UserID:      targetUserID,
		RatePercent: ratePercent,
		UpdatedBy:   updatedBy,
	})
	if err != nil {
		return nil, err
	}
	s.subsiteService.InvalidateCaches(ctx)
	s.invalidateAuthCache(ctx, targetUserID)
	return saved, nil
}

func (s *SubsiteConsoleService) DeleteOwnerUserAffiliateRate(ctx context.Context, subsite *Subsite, targetUserID int64) error {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	if err := s.ensureSubsiteInviteRateTarget(ctx, subsite, targetUserID); err != nil {
		return err
	}
	if err := repo.DeleteSubsiteUserInviteRate(ctx, subsite.ID, targetUserID); err != nil {
		return err
	}
	s.subsiteService.InvalidateCaches(ctx)
	s.invalidateAuthCache(ctx, targetUserID)
	return nil
}

// ListOwnerAffiliateRecords returns paginated rebate accrual/reversal ledger
// rows strictly scoped to subsite.ID along with filter-scoped summary totals.
func (s *SubsiteConsoleService) ListOwnerAffiliateRecords(
	ctx context.Context,
	subsite *Subsite,
	filter SubsiteAffiliateRecordFilter,
) ([]SubsiteAffiliateRecord, int64, *SubsiteAffiliateRecordSummary, error) {
	if subsite == nil || subsite.ID <= 0 {
		return nil, 0, nil, ErrSubsiteNotFound
	}
	affSvc := s.affiliate()
	if affSvc == nil {
		return nil, 0, nil, ErrServiceUnavailable
	}
	return affSvc.ListSubsiteAffiliateRecords(ctx, subsite.ID, filter)
}
