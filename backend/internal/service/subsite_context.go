package service

import (
	"context"
	"errors"
	"html"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/textsanitize"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

const (
	SubsiteStatusPending   = "pending"
	SubsiteStatusActive    = "active"
	SubsiteStatusSuspended = "suspended"
	SubsiteStatusClosed    = "closed"

	SubsiteDomainStatusPendingDNS  = "pending_dns"
	SubsiteDomainStatusDNSVerified = "dns_verified"
	SubsiteDomainStatusActive      = "active"
	SubsiteDomainStatusDisabled    = "disabled"
	SubsiteDomainStatusRevoked     = "revoked"

	SubsiteDomainTypeCustom   = "custom"
	SubsiteDomainTypeWildcard = "wildcard"

	SubsiteCertStatusPendingDNS  = "pending_dns"
	SubsiteCertStatusPendingCert = "pending_cert"
	SubsiteCertStatusActive      = "active"
	SubsiteCertStatusError       = "error"

	SubsiteRebateModeSpreadOnly = "spread_only"
	SubsiteRebateModeHybrid     = "hybrid"

	SubsiteMainSiteAffPolicyKeepMainSite    = "keep_main_site"
	SubsiteMainSiteAffPolicyAutoBindSubsite = "auto_bind_subsite"
	SubsiteDefaultMainSiteAffPolicy         = SubsiteMainSiteAffPolicyKeepMainSite

	SubsiteDefaultRebateMode          = SubsiteRebateModeHybrid
	SubsiteDefaultMaxMarkupRatio      = 3.0
	SubsiteDefaultCommissionFreezeDay = 7
	SubsiteDefaultDailyTransferLimit  = 1000.0

	// Safe upper bounds preventing PostgreSQL NUMERIC(20,8) / NUMERIC(12,6) / DECIMAL(10,4) overflow errors (M-5).
	SubsiteMaxMonetaryAmount   = 1e9
	SubsiteMaxRateMultiplier   = 1000.0
	subsiteMaxDBRateMultiplier = 999999.0

	SubsiteLedgerSourceUsage                   = "usage"
	SubsiteLedgerSourceMedia                   = "media"
	SubsiteLedgerSourceBatchImage              = "batch_image"
	SubsiteLedgerSourceVideo                   = "video"
	SubsiteLedgerSourceWS                      = "ws"
	SubsiteLedgerSourceTool                    = "tool"
	SubsiteLedgerSourceRefundReversal          = "refund_reversal"
	SubsiteLedgerSourceThaw                    = "thaw"
	SubsiteLedgerSourceTransferToBalance       = "transfer_to_balance"
	SubsiteLedgerSourceRedeemCodeIssue         = "redeem_code_issue"
	SubsiteLedgerSourceRedeemCodeRevoke        = "redeem_code_revoke"
	SubsiteLedgerSourceSubUserTransfer         = "sub_user_transfer"
	SubsiteLedgerSourceAdminAdjust             = "admin_adjust"
	SubsiteLedgerSourceInviteRebateExcess      = "invite_rebate_excess"
	SubsiteLedgerSourceInviteRebateReversal    = "invite_rebate_reversal"
	SubsiteLedgerSourceWithdrawalRequest       = "withdrawal_request"
	SubsiteLedgerSourceWithdrawalRefund        = "withdrawal_refund"
	SubsiteLedgerSourceMainSiteInviteRebate    = "main_site_invite_rebate"
	SubsiteLedgerSourceSubsiteInviteRebate     = "subsite_invite_rebate"
	SubsiteLedgerSourceAffiliateWalletMerge    = "affiliate_wallet_merge"
	SubsiteLedgerSourceAffiliateRebateReversal = "affiliate_rebate_reversal"

	// SubsiteCommissionFundingScopeAffiliate tags affiliate-rebate rows written
	// into subsite_commission_ledger so usage-spread clawbacks (personal/team)
	// can never misattribute or reverse invite rebates.
	SubsiteCommissionFundingScopeAffiliate = "affiliate"

	SubsiteWithdrawalSourceSubsite   = "subsite"
	SubsiteWithdrawalSourceAffiliate = "affiliate"

	SubsitePayoutMethodUSDT   = "usdt"
	SubsitePayoutMethodAlipay = "alipay"

	SubsiteUSDTNetworkTRC20   = "trc20"
	SubsiteUSDTNetworkERC20   = "erc20"
	SubsiteUSDTNetworkBEP20   = "bep20"
	SubsiteUSDTNetworkPolygon = "polygon"
	SubsiteUSDTNetworkSolana  = "solana"

	SubsiteWithdrawalStatusPending   = "pending"
	SubsiteWithdrawalStatusApproved  = "approved"
	SubsiteWithdrawalStatusPaid      = "paid"
	SubsiteWithdrawalStatusRejected  = "rejected"
	SubsiteWithdrawalStatusCancelled = "cancelled"

	SubsitePayoutVerifyMethodEmailCode = "email_code"
	SubsitePayoutVerifyMethodTOTP      = "totp"
	SubsitePayoutVerifyMethodPasskey   = "passkey"

	SubsiteBonusActionRedeem       = "redeem"
	SubsiteBonusActionConsume      = "consume"
	SubsiteBonusActionClampConsume = "clamp_consume"
	SubsiteBonusActionRefund       = "refund"
	SubsiteBonusActionAdjust       = "adjust"

	SubsiteLedgerStatusFrozen   = "frozen"
	SubsiteLedgerStatusThawed   = "thawed"
	SubsiteLedgerStatusReversed = "reversed"
	SubsiteLedgerStatusSettled  = "settled"

	SubsiteApplicationStatusPending  = "pending"
	SubsiteApplicationStatusApproved = "approved"
	SubsiteApplicationStatusRejected = "rejected"
	SubsiteApplicationStatusClosed   = "closed"

	SubsiteQualificationCumulativeRecharge = "cumulative_recharge"
	SubsiteQualificationBalanceFee         = "balance_fee"
)

var (
	ErrSubsiteNotFound                        = infraerrors.NotFound("SUBSITE_NOT_FOUND", "subsite not found")
	ErrSubsiteAlreadyExists                   = infraerrors.Conflict("SUBSITE_ALREADY_EXISTS", "user already owns a subsite")
	ErrSubsiteInactive                        = infraerrors.Forbidden("SUBSITE_INACTIVE", "subsite is not active")
	ErrSubsiteDomainInvalid                   = infraerrors.BadRequest("SUBSITE_DOMAIN_INVALID", "invalid subsite domain")
	ErrSubsiteDomainReserved                  = infraerrors.BadRequest("SUBSITE_DOMAIN_RESERVED", "domain is reserved")
	ErrSubsiteDomainExists                    = infraerrors.Conflict("SUBSITE_DOMAIN_EXISTS", "domain is already registered")
	ErrSubsiteDomainNotFound                  = infraerrors.NotFound("SUBSITE_DOMAIN_NOT_FOUND", "subsite domain not found")
	ErrSubsiteDomainNotVerified               = infraerrors.Forbidden("SUBSITE_DOMAIN_NOT_VERIFIED", "subsite domain dns ownership is not verified")
	ErrSubsiteWildcardNotConfigured           = infraerrors.BadRequest("SUBSITE_WILDCARD_NOT_CONFIGURED", "wildcard subdomain provisioning is not enabled")
	ErrSubsiteWildcardBaseDomainInvalid       = infraerrors.BadRequest("SUBSITE_WILDCARD_BASE_DOMAIN_INVALID", "invalid wildcard base domain")
	ErrSubsiteWildcardBaseDomainMainSite      = infraerrors.BadRequest("SUBSITE_WILDCARD_BASE_DOMAIN_MAIN_SITE", "wildcard base domain must be isolated from main-site and reserved domains")
	ErrSubsiteWildcardBaseDomainNotAllowed    = infraerrors.BadRequest("SUBSITE_WILDCARD_BASE_DOMAIN_NOT_ALLOWED", "selected wildcard base domain is not enabled")
	ErrSubsiteWildcardPrefixInvalid           = infraerrors.BadRequest("SUBSITE_WILDCARD_PREFIX_INVALID", "prefix must be 3-32 lowercase letters, digits, or hyphens without leading/trailing hyphens")
	ErrSubsiteWildcardPrefixReserved          = infraerrors.BadRequest("SUBSITE_WILDCARD_PREFIX_RESERVED", "prefix is reserved and cannot be claimed")
	ErrSubsiteWildcardPrefixPlatformReserved  = infraerrors.BadRequest("SUBSITE_WILDCARD_PREFIX_PLATFORM_RESERVED", "this prefix is reserved by the platform, please choose another")
	ErrSubsiteWildcardReservedPrefixesInvalid = infraerrors.BadRequest("INVALID_WILDCARD_RESERVED_PREFIXES", "invalid wildcard reserved prefixes")
	ErrSubsiteWildcardQuotaExceeded           = infraerrors.BadRequest("SUBSITE_WILDCARD_QUOTA_EXCEEDED", "wildcard subdomain quota exceeded for this subsite")
	ErrSubsiteTLSAskDenied                    = infraerrors.Forbidden("SUBSITE_TLS_ASK_DENIED", "tls certificate issuance denied")
	ErrSubsiteBrandURLInvalid                 = infraerrors.BadRequest("SUBSITE_BRAND_URL_INVALID", "invalid subsite brand url")
	ErrSubsiteOAuthTicketInvalid              = infraerrors.Unauthorized("OAUTH_TICKET_INVALID", "oauth exchange ticket is invalid or expired")
	ErrSubsiteOAuthUnavailable                = infraerrors.ServiceUnavailable("OAUTH_UNAVAILABLE", "oauth service is unavailable")
	ErrSubsiteInsufficientBalance             = infraerrors.BadRequest("SUBSITE_INSUFFICIENT_BALANCE", "insufficient available balance or commission")
	ErrSubsiteDailyTransferLimit              = infraerrors.BadRequest("SUBSITE_DAILY_TRANSFER_LIMIT", "daily subsite transfer limit exceeded")
	ErrSubsiteUserNotMember                   = infraerrors.NotFound("SUBSITE_USER_NOT_MEMBER", "user does not belong to this subsite")
	ErrSubsiteRateOutOfBounds                 = infraerrors.BadRequest("SUBSITE_RATE_OUT_OF_BOUNDS", "rate multiplier must not be below platform floor")
	ErrSubsiteGroupNotDistributable           = infraerrors.Forbidden("SUBSITE_GROUP_NOT_DISTRIBUTABLE", "group is not open for subsite distribution")
	ErrSubsiteDomainDisabledCannotDelete      = infraerrors.Forbidden("SUBSITE_DOMAIN_DISABLED_CANNOT_DELETE", "disabled domain cannot be deleted")
	ErrSubsiteTicketClosed                    = infraerrors.BadRequest("SUBSITE_TICKET_CLOSED", "closed ticket cannot be replied to")
	ErrSubsitePasswordResetCooldown           = infraerrors.TooManyRequests("SUBSITE_PASSWORD_RESET_COOLDOWN", "password reset email was recently sent; please wait before retrying")
	ErrSubsiteDisabled                        = infraerrors.Forbidden("SUBSITE_DISABLED", "subsite feature is currently disabled")
	ErrSubsiteSelfApplyDisabled               = infraerrors.Forbidden("SUBSITE_SELF_APPLY_DISABLED", "subsite self-service application is currently disabled")
	ErrSubsiteDownstreamUserForbidden         = infraerrors.Forbidden("SUBSITE_DOWNSTREAM_USER_FORBIDDEN", "subsite users cannot apply for a subsite")
	ErrSubsiteMainSiteOnly                    = infraerrors.Forbidden("SUBSITE_MAIN_SITE_ONLY", "subsite self-service application is only available on the main site")
	ErrSubsiteApplicationPending              = infraerrors.Conflict("SUBSITE_APPLICATION_PENDING", "user already has a pending subsite application")
	ErrSubsiteApplicationNotFound             = infraerrors.NotFound("SUBSITE_APPLICATION_NOT_FOUND", "subsite application not found")
	ErrSubsiteApplicationNotPending           = infraerrors.Conflict("SUBSITE_APPLICATION_NOT_PENDING", "subsite application is no longer pending")
	ErrSubsiteApplyTermsChanged               = infraerrors.Conflict("SUBSITE_APPLY_TERMS_CHANGED", "subsite application fee terms changed; please review updated terms and submit again")
	ErrAdminSubsiteLoginForbidden             = infraerrors.Forbidden("ACCOUNT_LOGIN_FORBIDDEN", "This account cannot sign in on this domain")
	ErrSubsiteOwnerInSubsiteTeam              = infraerrors.Conflict("SUBSITE_OWNER_IN_SUBSITE_TEAM", "user owns a subsite-scoped team and must dissolve or transfer it first")
	ErrSubsiteMainAccountLoginForbidden       = infraerrors.Forbidden("INVALID_CREDENTIALS", "Invalid email or password")
	ErrSubsiteCrossTenantLoginForbidden       = infraerrors.Forbidden("INVALID_CREDENTIALS", "Invalid email or password")
	ErrSubsiteBonusInsufficient               = infraerrors.BadRequest("INSUFFICIENT_BONUS_BALANCE", "insufficient bonus balance")
	ErrSubsiteSelfOperatedIsolation           = infraerrors.Forbidden("SUBSITE_SELF_OPERATED_ISOLATION", "self-operated group and account cannot be mixed across sites")
	ErrSubsiteFundingModeInvalid              = infraerrors.BadRequest("SUBSITE_FUNDING_MODE_INVALID", "invalid self-operated funding mode")
	ErrSubsitePayoutVerificationRequired      = infraerrors.BadRequest("PAYOUT_VERIFICATION_REQUIRED", "payout verification is required")
	ErrSubsitePayoutEmailUnavailable          = infraerrors.BadRequest("PAYOUT_EMAIL_UNAVAILABLE", "account email is not configured for verification")
	ErrSubsitePayoutEmailForbiddenWith2FA     = infraerrors.Forbidden("PAYOUT_EMAIL_FORBIDDEN_WITH_2FA", "accounts with 2FA enabled must verify with TOTP or passkey")
	ErrSubsitePayoutTOTPNotEnabled            = infraerrors.BadRequest("PAYOUT_TOTP_NOT_ENABLED", "TOTP is not enabled for this account")
	ErrSubsitePayoutPasskeyNotVerified        = infraerrors.Forbidden("PAYOUT_PASSKEY_STEP_UP_REQUIRED", "passkey step-up verification is required")
	ErrSubsitePayoutMethodInvalid             = infraerrors.BadRequest("SUBSITE_PAYOUT_METHOD_INVALID", "invalid payout method")
	ErrSubsitePayoutMethodNotConfigured       = infraerrors.BadRequest("SUBSITE_PAYOUT_METHOD_NOT_CONFIGURED", "selected payout method is not configured")
	ErrSubsitePayoutAccountChanged            = infraerrors.Conflict("SUBSITE_PAYOUT_ACCOUNT_CHANGED", "payout destination changed since preview; please reload and confirm again")
	ErrSubsiteUSDTNetworkInvalid              = infraerrors.BadRequest("SUBSITE_USDT_NETWORK_INVALID", "invalid USDT network")
	ErrSubsiteUSDTAddressInvalid              = infraerrors.BadRequest("SUBSITE_USDT_ADDRESS_INVALID", "invalid USDT wallet address")
	ErrSubsiteAlipayQRTooLarge                = infraerrors.BadRequest("SUBSITE_ALIPAY_QR_TOO_LARGE", "Alipay QR image must be 2MB or smaller")
	ErrSubsiteAlipayQRDimensionsTooLarge      = infraerrors.BadRequest("SUBSITE_ALIPAY_QR_DIMENSIONS_TOO_LARGE", "Alipay QR image dimensions must be 4096x4096 or smaller")
	ErrSubsiteAlipayQRUnsupported             = infraerrors.BadRequest("SUBSITE_ALIPAY_QR_UNSUPPORTED", "only PNG, JPEG, WebP, or GIF images are supported")
	ErrSubsiteAlipayQRInvalid                 = infraerrors.BadRequest("SUBSITE_ALIPAY_QR_INVALID", "invalid or corrupted Alipay QR image")
	ErrSubsiteAlipayQRNotFound                = infraerrors.NotFound("SUBSITE_ALIPAY_QR_NOT_FOUND", "Alipay QR image not found")
	ErrSubsiteWithdrawalNotFound              = infraerrors.NotFound("SUBSITE_WITHDRAWAL_NOT_FOUND", "withdrawal request not found")
	ErrSubsiteWithdrawalStatusConflict        = infraerrors.Conflict("SUBSITE_WITHDRAWAL_STATUS_CONFLICT", "withdrawal request cannot transition from its current status")
	ErrSubsiteWithdrawalApproveFirstRequired  = infraerrors.Conflict("SUBSITE_WITHDRAWAL_APPROVE_FIRST", "withdrawal request must be approved and locked before marking as paid")
	ErrSubsiteWithdrawalClaimedByOther        = infraerrors.Conflict("SUBSITE_WITHDRAWAL_CLAIMED_BY_OTHER", "withdrawal request is claimed for payout by another administrator")
	ErrSubsiteWithdrawalDebtExists            = infraerrors.BadRequest("SUBSITE_WITHDRAWAL_DEBT_EXISTS", "cannot withdraw while commission debt balance is non-zero")
	ErrSubsiteWithdrawalAmountTooLow          = infraerrors.BadRequest("SUBSITE_WITHDRAWAL_AMOUNT_TOO_LOW", "withdrawal amount is below minimum threshold")
	ErrSubsiteWithdrawalAmountInvalid         = infraerrors.BadRequest("SUBSITE_WITHDRAWAL_AMOUNT_INVALID", "invalid withdrawal amount")
	ErrSubsiteWithdrawalAmountPrecision       = infraerrors.BadRequest("SUBSITE_WITHDRAWAL_AMOUNT_PRECISION", "withdrawal amount must be a whole integer")
	ErrSubsiteWithdrawalRejectReasonRequired  = infraerrors.BadRequest("SUBSITE_WITHDRAWAL_REJECT_REASON_REQUIRED", "reject reason is required")
	ErrSubsiteWithdrawalIdempotencyInvalid    = infraerrors.BadRequest("SUBSITE_WITHDRAWAL_IDEMPOTENCY_INVALID", "idempotency key contains unsupported characters or exceeds max length")
	ErrSubsiteWithdrawalIdempotencyConflict   = infraerrors.Conflict("SUBSITE_WITHDRAWAL_IDEMPOTENCY_CONFLICT", "idempotency key already used with different withdrawal parameters")
	ErrSubsiteInviteRateInvalid               = infraerrors.BadRequest("SUBSITE_INVITE_RATE_INVALID", "invalid subsite invite rebate rate")
	ErrSubsiteAffiliateCycle                  = infraerrors.BadRequest("SUBSITE_AFFILIATE_CYCLE", "subsite owner cannot invite themselves or form a circular invite chain")
	ErrSubsiteOrderNotFound                   = infraerrors.NotFound("ORDER_NOT_FOUND", "order not found")
	ErrSubsiteUnsettledPersonalBilling        = infraerrors.Conflict("UNSETTLED_ASYNC_BILLING", "user has unsettled async media or batch billing jobs; please retry shortly")
	ErrSubsiteProvisionalDepositPending       = infraerrors.Conflict("PROVISIONAL_DEPOSIT_PENDING", "unconfirmed deposit must be finalized before modifying balance")
)

// IsSubsiteLoginForbiddenError reports whether err is a subsite-domain login
// tenant-isolation rejection (admin, main-site account, or cross-subsite account).
func IsSubsiteLoginForbiddenError(err error) bool {
	return errors.Is(err, ErrAdminSubsiteLoginForbidden) ||
		errors.Is(err, ErrSubsiteMainAccountLoginForbidden) ||
		errors.Is(err, ErrSubsiteCrossTenantLoginForbidden)
}

// EnsureSubsiteAllowsUser enforces strict tenant login isolation on active subsite domains:
//   - Platform administrators (user.IsAdmin()) are forbidden (ADMIN_SUBSITE_LOGIN_FORBIDDEN).
//   - Main-site accounts (user.SubsiteID == nil or <= 0) are forbidden (SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN).
//   - Accounts belonging to a different subsite (*user.SubsiteID != tenant.ID) are forbidden
//     (SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN).
//
// Requests without an active SubsiteTenant context (main site) remain allowed.
func EnsureSubsiteAllowsUser(ctx context.Context, user *User) error {
	if user == nil {
		return infraerrors.Unauthorized("INVALID_USER", "user not found")
	}
	tenant, ok := SubsiteTenantFromContext(ctx)
	if !ok || tenant == nil || !tenant.IsActive() {
		return nil
	}
	if user.IsAdmin() {
		return ErrAdminSubsiteLoginForbidden
	}
	if user.SubsiteID == nil || *user.SubsiteID <= 0 {
		return ErrSubsiteMainAccountLoginForbidden
	}
	if *user.SubsiteID != tenant.ID {
		return ErrSubsiteCrossTenantLoginForbidden
	}
	return nil
}

// SubsiteTenant represents the immutable resolved tenant context attached to a request.
type SubsiteTenant struct {
	ID                         int64    `json:"id"`
	OwnerUserID                int64    `json:"owner_user_id"`
	Status                     string   `json:"status"`
	Domain                     string   `json:"domain"`
	DomainStatus               string   `json:"domain_status"`
	DomainType                 string   `json:"-"`
	WildcardBaseDomain         string   `json:"-"`
	SiteName                   string   `json:"site_name"`
	SiteSubtitle               string   `json:"site_subtitle"`
	LogoURL                    string   `json:"logo_url"`
	ContactURL                 string   `json:"contact_url"`
	FooterText                 string   `json:"footer_text"`
	ModelPlazaDescription      string   `json:"model_plaza_description"`
	ShowMainAnnouncements      *bool    `json:"show_main_announcements,omitempty"`
	ShowSelfOperatedMonitor    *bool    `json:"show_self_operated_monitor,omitempty"`
	ShowRateChangeHints        *bool    `json:"show_rate_change_hints,omitempty"`
	UsageRankingPublicEnabled  *bool    `json:"usage_ranking_public_enabled,omitempty"`
	APIKeyPlatformOrder        []string `json:"api_key_platform_order,omitempty"`
	ChannelStatusGroupOrder    []int64  `json:"channel_status_group_order,omitempty"`
	DefaultSmartRoutingEnabled bool     `json:"default_smart_routing_enabled"`
	RebateMode                 string   `json:"rebate_mode"`
	InviteRebateEnabled        bool     `json:"invite_rebate_enabled"`
	InviteRebateRatePercent    *float64 `json:"invite_rebate_rate_percent,omitempty"`
	MaxMarkupRatio             float64  `json:"max_markup_ratio"`
	CommissionFreezeDays       int      `json:"commission_freeze_days"`
	DailyTransferLimit         float64  `json:"daily_transfer_limit"`
}

// ShouldShowSelfOperatedMonitor reports whether this subsite's self-operated
// channels are displayed on the customer-facing /monitor page (defaults to true when unset).
func (t *SubsiteTenant) ShouldShowSelfOperatedMonitor() bool {
	if t == nil || t.ShowSelfOperatedMonitor == nil {
		return true
	}
	return *t.ShowSelfOperatedMonitor
}

// ShouldShowRateChangeHints reports whether this subsite exposes recent 48h
// group rate-change hints (↑/↓ delta) to end-users (defaults to true when unset).
func (t *SubsiteTenant) ShouldShowRateChangeHints() bool {
	if t == nil || t.ShowRateChangeHints == nil {
		return true
	}
	return *t.ShowRateChangeHints
}

// ShouldEnableUsageRankingPublic reports whether this subsite allows customers
// to view the privacy-masked usage leaderboard (defaults to false when unset).
func (t *SubsiteTenant) ShouldEnableUsageRankingPublic() bool {
	if t == nil || t.UsageRankingPublicEnabled == nil {
		return false
	}
	return *t.UsageRankingPublicEnabled
}

// IsActive reports whether both the subsite and its matched domain are active.
func (t *SubsiteTenant) IsActive() bool {
	if t == nil || t.ID <= 0 {
		return false
	}
	if t.Status != SubsiteStatusActive {
		return false
	}
	return t.DomainStatus == "" || t.DomainStatus == SubsiteDomainStatusActive
}

// IsBlocked reports whether the subsite has been suspended or closed and must
// serve a neutral service-unavailable response instead of falling back to main.
func (t *SubsiteTenant) IsBlocked() bool {
	if t == nil || t.ID <= 0 {
		return false
	}
	return t.Status == SubsiteStatusSuspended || t.Status == SubsiteStatusClosed
}

// DisplayName returns the subsite's non-empty brand name, falling back to its
// active custom domain, or empty string if neither is configured.
// Callers on an active subsite MUST NEVER fall back to the main site's brand name.
func (t *SubsiteTenant) DisplayName() string {
	if t == nil {
		return ""
	}
	if name := strings.TrimSpace(t.SiteName); name != "" {
		return name
	}
	if domain := strings.TrimSpace(t.Domain); domain != "" {
		return domain
	}
	return ""
}

// Origin returns the canonical HTTPS origin ("https://<domain>") when the
// tenant has a non-empty domain, or empty string otherwise.
func (t *SubsiteTenant) Origin() string {
	if t == nil {
		return ""
	}
	if domain := strings.TrimSpace(t.Domain); domain != "" {
		return "https://" + domain
	}
	return ""
}

type subsiteTenantContextKey struct{}

// WithSubsiteTenant attaches a resolved SubsiteTenant to ctx.
func WithSubsiteTenant(ctx context.Context, tenant *SubsiteTenant) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if tenant == nil {
		return ctx
	}
	copyTenant := *tenant
	copyTenant.APIKeyPlatformOrder = cloneStringSlice(tenant.APIKeyPlatformOrder)
	copyTenant.ChannelStatusGroupOrder = cloneSubsiteInt64Slice(tenant.ChannelStatusGroupOrder)
	return context.WithValue(ctx, subsiteTenantContextKey{}, &copyTenant)
}

// WithoutSubsiteTenant clears any SubsiteTenant from ctx so main-site users
// or platform flows do not inherit an ambient subsite tenant.
func WithoutSubsiteTenant(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithValue(ctx, subsiteTenantContextKey{}, (*SubsiteTenant)(nil))
}

// SubsiteTenantFromContext extracts the resolved SubsiteTenant from ctx, if any.
func SubsiteTenantFromContext(ctx context.Context) (*SubsiteTenant, bool) {
	if ctx == nil {
		return nil, false
	}
	tenant, ok := ctx.Value(subsiteTenantContextKey{}).(*SubsiteTenant)
	if !ok || tenant == nil || tenant.ID <= 0 {
		return nil, false
	}
	copyTenant := *tenant
	copyTenant.APIKeyPlatformOrder = cloneStringSlice(tenant.APIKeyPlatformOrder)
	copyTenant.ChannelStatusGroupOrder = cloneSubsiteInt64Slice(tenant.ChannelStatusGroupOrder)
	return &copyTenant, true
}

// StripHostPort extracts the bare hostname from an HTTP Host header value.
// Rejects control characters, whitespace, backslashes, userinfo, paths, and invalid ports.
func StripHostPort(rawHost string) (string, bool) {
	if hasUnsafeSubsiteChars(rawHost) {
		return "", false
	}
	rawHost = strings.TrimSpace(rawHost)
	if rawHost == "" || len(rawHost) > 300 {
		return "", false
	}
	if strings.ContainsAny(rawHost, " \t/@?#") {
		return "", false
	}
	// Reject bracketed IPv6 literals directly.
	if strings.HasPrefix(rawHost, "[") {
		return "", false
	}
	if strings.Contains(rawHost, ":") {
		host, portStr, err := net.SplitHostPort(rawHost)
		if err != nil || host == "" {
			return "", false
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			return "", false
		}
		return host, true
	}
	return rawHost, true
}

// NormalizeSubsiteDomain validates and normalizes a domain into a lowercase ASCII/Punycode FQDN.
// Rejects IPs (canonical and non-canonical IPv4 like 127.1, 2130706433, 0x7f000001, 0177.0.0.1),
// wildcards, localhost/internal/local/invalid suffixes, ports, schemes, paths, and control characters.
func NormalizeSubsiteDomain(raw string) (string, error) {
	domain, err := urlvalidator.NormalizePublicDomain(raw)
	if err != nil {
		return "", ErrSubsiteDomainInvalid
	}
	return domain, nil
}

// SanitizeSubsiteBrandURL validates an external HTTPS brand URL (logo or contact link).
// Empty strings are accepted (clears the field). Only https:// public hosts are permitted;
// control characters, backslashes, credentials, private/non-canonical IPs, and SVG assets are rejected.
func SanitizeSubsiteBrandURL(raw string, imageOnly bool) (string, error) {
	if hasUnsafeSubsiteChars(raw) {
		return "", ErrSubsiteBrandURLInvalid
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 512 || strings.ContainsAny(trimmed, " \t\\") {
		return "", ErrSubsiteBrandURLInvalid
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" || parsed.User != nil || parsed.Opaque != "" {
		return "", ErrSubsiteBrandURLInvalid
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", ErrSubsiteBrandURLInvalid
	}
	if hasUnsafeSubsiteChars(parsed.Path) || hasUnsafeSubsiteChars(parsed.RawQuery) || hasUnsafeSubsiteChars(parsed.Fragment) {
		return "", ErrSubsiteBrandURLInvalid
	}
	if parsed.RawPath != "" {
		unescapedPath, unescErr := url.PathUnescape(parsed.RawPath)
		if unescErr != nil || hasUnsafeSubsiteChars(unescapedPath) {
			return "", ErrSubsiteBrandURLInvalid
		}
	}
	if parsed.RawQuery != "" {
		unescapedQuery, unescErr := url.QueryUnescape(parsed.RawQuery)
		if unescErr != nil || hasUnsafeSubsiteChars(unescapedQuery) {
			return "", ErrSubsiteBrandURLInvalid
		}
	}
	if parsed.RawFragment != "" {
		unescapedFrag, unescErr := url.PathUnescape(parsed.RawFragment)
		if unescErr != nil || hasUnsafeSubsiteChars(unescapedFrag) {
			return "", ErrSubsiteBrandURLInvalid
		}
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(parsed.Hostname()), "."))
	if host == "" || urlvalidator.IsNonCanonicalIPv4Host(host) {
		return "", ErrSubsiteBrandURLInvalid
	}
	if _, err := urlvalidator.ValidateHTTPSURL(trimmed, urlvalidator.ValidationOptions{AllowPrivate: false}); err != nil {
		return "", ErrSubsiteBrandURLInvalid
	}

	lowerFull := strings.ToLower(trimmed)
	if strings.Contains(lowerFull, "image/svg") || strings.Contains(strings.ToLower(parsed.Path), "image/svg") {
		return "", ErrSubsiteBrandURLInvalid
	}
	for _, seg := range strings.Split(parsed.Path, "/") {
		if semi := strings.IndexByte(seg, ';'); semi >= 0 {
			seg = seg[:semi]
		}
		segLower := strings.ToLower(strings.TrimSpace(seg))
		if strings.HasSuffix(segLower, ".svg") || strings.HasSuffix(segLower, ".svgz") {
			return "", ErrSubsiteBrandURLInvalid
		}
	}
	ext := strings.ToLower(path.Ext(strings.TrimSpace(parsed.Path)))
	if ext == ".svg" || ext == ".svgz" {
		return "", ErrSubsiteBrandURLInvalid
	}
	for k, vals := range parsed.Query() {
		if hasUnsafeSubsiteChars(k) {
			return "", ErrSubsiteBrandURLInvalid
		}
		for _, v := range vals {
			if hasUnsafeSubsiteChars(v) {
				return "", ErrSubsiteBrandURLInvalid
			}
			if imageOnly {
				// Reject SVG even if disguised inside query parameters (e.g. ?format=svg).
				lv := strings.ToLower(strings.TrimSpace(v))
				if lv == "svg" || lv == "svgz" || strings.Contains(lv, "image/svg") || strings.HasSuffix(lv, ".svg") || strings.HasSuffix(lv, ".svgz") {
					return "", ErrSubsiteBrandURLInvalid
				}
			}
		}
	}

	return trimmed, nil
}

func hasForbiddenSubsiteContactPattern(value string) bool {
	if strings.ContainsAny(value, "<>") {
		return true
	}
	var compact strings.Builder
	compact.Grow(len(value))
	for _, r := range value {
		if !unicode.IsSpace(r) {
			_, _ = compact.WriteRune(unicode.ToLower(r))
		}
	}
	compactLower := compact.String()
	for _, forbiddenPrefix := range []string{
		"http://", "ftp://", "file://", "ws://", "wss://", "//",
		"javascript:", "vbscript:", "data:", "blob:", "about:",
	} {
		if strings.HasPrefix(compactLower, forbiddenPrefix) {
			return true
		}
	}
	for _, forbiddenSubstr := range []string{"javascript:", "vbscript:", "data:text/"} {
		if strings.Contains(compactLower, forbiddenSubstr) {
			return true
		}
	}
	return false
}

// SanitizeSubsiteContactValue validates a subsite support contact value.
// Empty strings clear the field. Values starting with https:// must pass strict
// public HTTPS URL validation (up to 512 bytes); otherwise plain-text contact
// details (WeChat, QQ, Telegram handle, email, etc.) up to 300 runes are accepted
// while explicitly rejecting insecure/executable schemes, HTML tags/entity smuggling,
// backslashes, and control chars.
func SanitizeSubsiteContactValue(raw string) (string, error) {
	if hasUnsafeSubsiteChars(raw) {
		return "", ErrSubsiteBrandURLInvalid
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "<>") {
		return "", ErrSubsiteBrandURLInvalid
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		return SanitizeSubsiteBrandURL(trimmed, false)
	}
	if utf8.RuneCountInString(trimmed) > 300 || hasForbiddenSubsiteContactPattern(trimmed) {
		return "", ErrSubsiteBrandURLInvalid
	}
	// Check HTML-entity decoded content before PlainTextMax strips dangerous schemes/tags,
	// so entity-smuggled payloads (e.g. javascript&#58; or &lt;script&gt;) are rejected with 400.
	decoded := strings.TrimSpace(html.UnescapeString(trimmed))
	if hasUnsafeSubsiteChars(decoded) || hasForbiddenSubsiteContactPattern(decoded) {
		return "", ErrSubsiteBrandURLInvalid
	}
	if strings.HasPrefix(strings.ToLower(decoded), "https://") {
		return SanitizeSubsiteBrandURL(decoded, false)
	}
	cleaned := SanitizeSubsitePlainText(trimmed, 300)
	if cleaned == "" || hasUnsafeSubsiteChars(cleaned) {
		return "", ErrSubsiteBrandURLInvalid
	}
	if strings.HasPrefix(strings.ToLower(cleaned), "https://") {
		return SanitizeSubsiteBrandURL(cleaned, false)
	}
	if hasForbiddenSubsiteContactPattern(cleaned) {
		return "", ErrSubsiteBrandURLInvalid
	}
	return cleaned, nil
}

// SanitizeSubsitePlainText strips HTML, dangerous schemes, control chars and bidi overrides.
func SanitizeSubsitePlainText(raw string, maxRunes int) string {
	return textsanitize.PlainTextMax(raw, maxRunes)
}

func hasUnsafeSubsiteChars(value string) bool {
	return urlvalidator.HasControlOrBackslash(value)
}

// Ensure sentinel errors satisfy errors.Is checks cleanly when wrapped.
func IsSubsiteDomainError(err error) bool {
	return errors.Is(err, ErrSubsiteDomainInvalid) ||
		errors.Is(err, ErrSubsiteDomainReserved) ||
		errors.Is(err, ErrSubsiteDomainExists) ||
		errors.Is(err, ErrSubsiteDomainNotFound) ||
		errors.Is(err, ErrSubsiteDomainNotVerified)
}
