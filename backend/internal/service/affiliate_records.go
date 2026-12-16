package service

import (
	"context"
	"math"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

const (
	AffiliateLedgerActionAccrue         = "accrue"
	AffiliateLedgerActionTransfer       = "transfer"
	AffiliateLedgerActionRefundReversal = "refund_reversal"

	AffiliateSourceTypePaymentOrder    = "payment_order"
	AffiliateSourceTypeRedeemCode      = "redeem_code"
	AffiliateSourceTypeSubUserTransfer = "sub_user_transfer"
	AffiliateSourceTypeAdjustment      = "adjustment"
	AffiliateSourceTypeTransfer        = "transfer"

	AffiliateRecordStatusFrozen      = "frozen"
	AffiliateRecordStatusAvailable   = "available"
	AffiliateRecordStatusReversed    = "reversed"
	AffiliateRecordStatusTransferred = "transferred"
)

var (
	ErrAffiliateInvalidAction       = infraerrors.BadRequest("INVALID_ACTION", "invalid action filter")
	ErrAffiliateInvalidSourceType   = infraerrors.BadRequest("INVALID_SOURCE_TYPE", "invalid source_type filter")
	ErrAffiliateInvalidStatus       = infraerrors.BadRequest("INVALID_STATUS", "invalid status filter")
	ErrAffiliateInvalidSourceUserID = infraerrors.BadRequest("INVALID_SOURCE_USER_ID", "invalid source_user_id")
)

// UserAffiliateRecordFilter carries validated query parameters for
// GET /api/v1/user/aff/records.
type UserAffiliateRecordFilter struct {
	Action       string
	SourceType   string
	Status       string
	SourceUserID *int64
	Search       string
	StartAt      *time.Time
	EndAt        *time.Time
	SortBy       string
	SortDesc     bool
	Page         int
	PageSize     int
}

// UserAffiliateRecord represents one white-label, fee-opaque entry in a user's
// affiliate ledger. Regular users never receive out_trade_no, pay_amount,
// payment_type, platform/owner split fields, or subsite_id.
type UserAffiliateRecord struct {
	ID                  int64      `json:"id"`
	Action              string     `json:"action"`
	SourceType          string     `json:"source_type"`
	Status              string     `json:"status"`
	Amount              float64    `json:"amount"`
	OrderAmount         *float64   `json:"order_amount,omitempty"`
	SourceUserID        *int64     `json:"source_user_id,omitempty"`
	InviteeEmail        string     `json:"invitee_email"`
	InviteeUsername     string     `json:"invitee_username"`
	FrozenUntil         *time.Time `json:"frozen_until,omitempty"`
	BalanceAfter        *float64   `json:"balance_after,omitempty"`
	AvailableQuotaAfter *float64   `json:"available_quota_after,omitempty"`
	FrozenQuotaAfter    *float64   `json:"frozen_quota_after,omitempty"`
	HistoryQuotaAfter   *float64   `json:"history_quota_after,omitempty"`
	SnapshotAvailable   bool       `json:"snapshot_available"`
	CreatedAt           time.Time  `json:"created_at"`
}

// UserAffiliateRecordSummary aggregates a user's account-wide affiliate totals
// alongside live reversal-aware frozen/available balances.
type UserAffiliateRecordSummary struct {
	TotalAccrued     float64 `json:"total_accrued"`
	TotalTransferred float64 `json:"total_transferred"`
	TotalReversed    float64 `json:"total_reversed"`
	FrozenAmount     float64 `json:"frozen_amount"`
	AvailableAmount  float64 `json:"available_amount"`
}

// SubsiteAffiliateRecordFilter carries validated query parameters for
// GET /api/v1/subsite-admin/affiliate-records.
type SubsiteAffiliateRecordFilter struct {
	Action     string
	SourceType string
	Status     string
	Search     string
	StartAt    *time.Time
	EndAt      *time.Time
	SortBy     string
	SortDesc   bool
	Page       int
	PageSize   int
}

// SubsiteAffiliateRecord represents one subsite-scoped affiliate accrual or
// reversal row visible to the subsite owner. White-label neutral: never exposes
// out_trade_no, pay_amount, payment_type, upstream costs, or main-site users.
type SubsiteAffiliateRecord struct {
	ID                       int64      `json:"id"`
	Action                   string     `json:"action"`
	SourceType               string     `json:"source_type"`
	Status                   string     `json:"status"`
	InviterID                int64      `json:"inviter_id"`
	InviterEmail             string     `json:"inviter_email"`
	InviterUsername          string     `json:"inviter_username"`
	InviteeID                int64      `json:"invitee_id"`
	InviteeEmail             string     `json:"invitee_email"`
	InviteeUsername          string     `json:"invitee_username"`
	PrincipalAmount          *float64   `json:"principal_amount,omitempty"`
	RebateAmount             float64    `json:"rebate_amount"`
	PlatformAmount           float64    `json:"platform_amount"`
	SubsiteOwnerExcessAmount float64    `json:"subsite_owner_excess_amount"`
	OwnerCommissionDeducted  float64    `json:"owner_commission_deducted"`
	OwnerBalanceDeducted     float64    `json:"owner_balance_deducted"`
	FrozenUntil              *time.Time `json:"frozen_until,omitempty"`
	CreatedAt                time.Time  `json:"created_at"`
}

// SubsiteAffiliateRecordSummary aggregates filter-scoped rebate totals and
// platform/owner funding splits for a subsite.
type SubsiteAffiliateRecordSummary struct {
	TotalAccrued             float64 `json:"total_accrued"`
	TotalReversed            float64 `json:"total_reversed"`
	PlatformAmount           float64 `json:"platform_amount"`
	SubsiteOwnerExcessAmount float64 `json:"subsite_owner_excess_amount"`
	OwnerCommissionDeducted  float64 `json:"owner_commission_deducted"`
	OwnerBalanceDeducted     float64 `json:"owner_balance_deducted"`
}

// AffiliateLedgerRecordReader is implemented by the SQL affiliate repository
// to serve paginated user-scoped and subsite-scoped rebate detail ledgers.
type AffiliateLedgerRecordReader interface {
	ListUserAffiliateRecords(ctx context.Context, userID int64, filter UserAffiliateRecordFilter) ([]UserAffiliateRecord, int64, *UserAffiliateRecordSummary, error)
	ListSubsiteAffiliateRecords(ctx context.Context, subsiteID int64, filter SubsiteAffiliateRecordFilter) ([]SubsiteAffiliateRecord, int64, *SubsiteAffiliateRecordSummary, error)
}

// ParseAffiliateRecordStartTime parses an RFC3339 timestamp or YYYY-MM-DD date
// string in userTZ for affiliate record filtering.
func ParseAffiliateRecordStartTime(raw, userTZ string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return &parsed
	}
	if parsed, err := timezone.ParseInUserLocation("2006-01-02", raw, userTZ); err == nil {
		return &parsed
	}
	return nil
}

// ParseAffiliateRecordEndTime parses an RFC3339 timestamp or inclusive
// YYYY-MM-DD end date (23:59:59.999999999 in userTZ) for affiliate filtering.
func ParseAffiliateRecordEndTime(raw, userTZ string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return &parsed
	}
	if parsed, err := timezone.ParseInUserLocation("2006-01-02", raw, userTZ); err == nil {
		end := parsed.AddDate(0, 0, 1).Add(-time.Nanosecond)
		return &end
	}
	return nil
}

// ValidateAffiliateRecordAction normalizes and validates the action query filter.
func ValidateAffiliateRecordAction(raw string, allowTransfer bool) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "all":
		return "", nil
	case AffiliateLedgerActionAccrue, AffiliateLedgerActionRefundReversal:
		return v, nil
	case AffiliateLedgerActionTransfer:
		if allowTransfer {
			return v, nil
		}
		return "", ErrAffiliateInvalidAction
	default:
		return "", ErrAffiliateInvalidAction
	}
}

// ValidateAffiliateRecordSourceType normalizes and validates the source_type query filter.
func ValidateAffiliateRecordSourceType(raw string, allowTransfer bool) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "all":
		return "", nil
	case AffiliateSourceTypePaymentOrder,
		AffiliateSourceTypeRedeemCode,
		AffiliateSourceTypeSubUserTransfer,
		AffiliateSourceTypeAdjustment:
		return v, nil
	case AffiliateSourceTypeTransfer:
		if allowTransfer {
			return v, nil
		}
		return "", ErrAffiliateInvalidSourceType
	default:
		return "", ErrAffiliateInvalidSourceType
	}
}

// ValidateAffiliateRecordStatus normalizes and validates the status query filter.
func ValidateAffiliateRecordStatus(raw string, allowTransferred bool) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "all":
		return "", nil
	case AffiliateRecordStatusFrozen,
		AffiliateRecordStatusAvailable,
		AffiliateRecordStatusReversed:
		return v, nil
	case AffiliateRecordStatusTransferred:
		if allowTransferred {
			return v, nil
		}
		return "", ErrAffiliateInvalidStatus
	default:
		return "", ErrAffiliateInvalidStatus
	}
}

func normalizeAffiliatePagination(page, pageSize int) (int, int) {
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	if page <= 0 || page > math.MaxInt/pageSize {
		page = 1
	}
	return page, pageSize
}

func normalizeUserAffiliateRecordFilter(filter UserAffiliateRecordFilter) (UserAffiliateRecordFilter, error) {
	action, err := ValidateAffiliateRecordAction(filter.Action, true)
	if err != nil {
		return filter, err
	}
	sourceType, err := ValidateAffiliateRecordSourceType(filter.SourceType, true)
	if err != nil {
		return filter, err
	}
	status, err := ValidateAffiliateRecordStatus(filter.Status, true)
	if err != nil {
		return filter, err
	}
	if filter.SourceUserID != nil && *filter.SourceUserID <= 0 {
		return filter, ErrAffiliateInvalidSourceUserID
	}
	filter.Action = action
	filter.SourceType = sourceType
	filter.Status = status
	filter.Search = strings.TrimSpace(filter.Search)
	filter.SortBy = strings.TrimSpace(filter.SortBy)
	filter.Page, filter.PageSize = normalizeAffiliatePagination(filter.Page, filter.PageSize)
	return filter, nil
}

func normalizeSubsiteAffiliateRecordFilter(filter SubsiteAffiliateRecordFilter) (SubsiteAffiliateRecordFilter, error) {
	action, err := ValidateAffiliateRecordAction(filter.Action, false)
	if err != nil {
		return filter, err
	}
	sourceType, err := ValidateAffiliateRecordSourceType(filter.SourceType, false)
	if err != nil {
		return filter, err
	}
	status, err := ValidateAffiliateRecordStatus(filter.Status, false)
	if err != nil {
		return filter, err
	}
	filter.Action = action
	filter.SourceType = sourceType
	filter.Status = status
	filter.Search = strings.TrimSpace(filter.Search)
	filter.SortBy = strings.TrimSpace(filter.SortBy)
	filter.Page, filter.PageSize = normalizeAffiliatePagination(filter.Page, filter.PageSize)
	return filter, nil
}

func normalizeAdminAffiliateRebateFilter(filter AffiliateRecordFilter) (AffiliateRecordFilter, error) {
	action, err := ValidateAffiliateRecordAction(filter.Action, false)
	if err != nil {
		return filter, err
	}
	sourceType, err := ValidateAffiliateRecordSourceType(filter.SourceType, false)
	if err != nil {
		return filter, err
	}
	status, err := ValidateAffiliateRecordStatus(filter.Status, false)
	if err != nil {
		return filter, err
	}
	filter = normalizeAffiliateRecordFilter(filter)
	filter.Action = action
	filter.SourceType = sourceType
	filter.Status = status
	return filter, nil
}

// ListUserAffiliateRecords returns paginated affiliate ledger records strictly
// scoped to userID along with account-wide summary totals.
func (s *AffiliateService) ListUserAffiliateRecords(
	ctx context.Context,
	userID int64,
	filter UserAffiliateRecordFilter,
) ([]UserAffiliateRecord, int64, *UserAffiliateRecordSummary, error) {
	if userID <= 0 {
		return nil, 0, nil, infraerrors.BadRequest("INVALID_USER", "invalid user")
	}
	if s == nil || s.repo == nil {
		return nil, 0, nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	normalized, err := normalizeUserAffiliateRecordFilter(filter)
	if err != nil {
		return nil, 0, nil, err
	}
	reader, ok := s.repo.(AffiliateLedgerRecordReader)
	if !ok {
		return nil, 0, nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate record reader unavailable")
	}
	items, total, summary, err := reader.ListUserAffiliateRecords(ctx, userID, normalized)
	if err != nil {
		return nil, 0, nil, err
	}
	if items == nil {
		items = []UserAffiliateRecord{}
	}
	if summary == nil {
		summary = &UserAffiliateRecordSummary{}
	}
	return items, total, summary, nil
}

// ListSubsiteAffiliateRecords returns paginated affiliate accrual/reversal
// records strictly scoped to subsiteID along with filter-scoped summary totals.
func (s *AffiliateService) ListSubsiteAffiliateRecords(
	ctx context.Context,
	subsiteID int64,
	filter SubsiteAffiliateRecordFilter,
) ([]SubsiteAffiliateRecord, int64, *SubsiteAffiliateRecordSummary, error) {
	if subsiteID <= 0 {
		return nil, 0, nil, ErrSubsiteNotFound
	}
	if s == nil || s.repo == nil {
		return nil, 0, nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	normalized, err := normalizeSubsiteAffiliateRecordFilter(filter)
	if err != nil {
		return nil, 0, nil, err
	}
	reader, ok := s.repo.(AffiliateLedgerRecordReader)
	if !ok {
		return nil, 0, nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate record reader unavailable")
	}
	items, total, summary, err := reader.ListSubsiteAffiliateRecords(ctx, subsiteID, normalized)
	if err != nil {
		return nil, 0, nil, err
	}
	if items == nil {
		items = []SubsiteAffiliateRecord{}
	}
	if summary == nil {
		summary = &SubsiteAffiliateRecordSummary{}
	}
	return items, total, summary, nil
}
