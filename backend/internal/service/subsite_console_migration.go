package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

const (
	SubsiteUserMigrationSourceInviterDirect   = "inviter_direct"
	SubsiteUserMigrationSourceExplicitUserIDs = "explicit_user_ids"

	SubsiteUserMigrationRatePolicyDrop      = "drop_to_subsite_l1"
	SubsiteUserMigrationRatePolicyCarryOver = "carry_over_clamped_to_floor"

	SubsiteUserMigrationBatchStatusCompleted           = "completed"
	SubsiteUserMigrationBatchStatusPartiallyRolledBack = "partially_rolled_back"
	SubsiteUserMigrationBatchStatusRolledBack          = "rolled_back"

	SubsiteUserMigrationItemStatusMigrated   = "migrated"
	SubsiteUserMigrationItemStatusSkipped    = "skipped"
	SubsiteUserMigrationItemStatusRolledBack = "rolled_back"

	// Hard exclusion reasons (non-bypassable; re-verified under FOR UPDATE in Execute tx).
	SubsiteMigrationSkipNonStandardRole           = "non_standard_role"
	SubsiteMigrationSkipOwnsSubsite               = "owns_subsite"
	SubsiteMigrationSkipAlreadyInSubsite          = "already_in_subsite"
	SubsiteMigrationSkipInMainTeam                = "in_main_team"
	SubsiteMigrationSkipHasActiveSubscription     = "has_active_subscription"
	SubsiteMigrationSkipHasFrozenBalance          = "has_frozen_balance"
	SubsiteMigrationSkipHasInflightOrder          = "has_inflight_order"
	SubsiteMigrationSkipHasPendingRefundOrInvoice = "has_pending_refund_or_invoice"

	// Soft skip reasons (controlled by explicit opt-in/opt-out switches).
	SubsiteMigrationSkipNegativeBalance        = "negative_balance"
	SubsiteMigrationSkipHasDownstreamInvitees  = "has_downstream_invitees"
	SubsiteMigrationSkipHasIncompatibleAPIKeys = "has_incompatible_api_keys"

	// Incompatible API key reasons.
	SubsiteMigrationKeyReasonGroupInactive            = "group_inactive"
	SubsiteMigrationKeyReasonGroupNotDistributable    = "group_not_distributable"
	SubsiteMigrationKeyReasonGroupNotEnabledOnSubsite = "group_not_enabled_on_subsite"

	// Rollback blocker reasons.
	SubsiteMigrationRollbackBlockedNotInSubsite   = "user_not_in_subsite"
	SubsiteMigrationRollbackBlockedSuperseded     = "membership_superseded"
	SubsiteMigrationRollbackBlockedBonusBalance   = "has_subsite_bonus_balance"
	SubsiteMigrationRollbackBlockedOwnerNetFunded = "has_owner_net_funded"
	SubsiteMigrationRollbackBlockedInflightOrder  = "has_inflight_subsite_order"
	SubsiteMigrationRollbackBlockedSubsiteTeam    = "in_subsite_team"

	SubsiteUserMigrationMaxExecuteLimit      = 100
	SubsiteUserMigrationMaxPreviewLimit      = 500
	SubsiteUserMigrationMaxExplicitUserIDs   = 500
	SubsiteUserMigrationMaxIdempotencyKeyLen = 128
	SubsiteUserMigrationMaxNoteLen           = 500
)

// SubsiteUserMigrationFilterInput defines candidate selection & policy parameters
// shared by Preview and Execute so dry-run and execution never diverge.
type SubsiteUserMigrationFilterInput struct {
	SourceType                string     `json:"source_type"`
	UserIDs                   []int64    `json:"user_ids,omitempty"`
	RegisteredAfter           *time.Time `json:"registered_after,omitempty"`
	RegisteredBefore          *time.Time `json:"registered_before,omitempty"`
	IncludeNegativeBalance    bool       `json:"include_negative_balance"`
	IncludeDownstreamInviters bool       `json:"include_downstream_inviters"`
	SkipIncompatibleKeyUsers  bool       `json:"skip_incompatible_key_users"`
	CustomRatePolicy          string     `json:"custom_rate_policy"`
	Limit                     int        `json:"limit"`
}

// SubsiteUserMigrationExecuteInput defines Execute request parameters.
type SubsiteUserMigrationExecuteInput struct {
	SubsiteUserMigrationFilterInput
	IdempotencyKey     string `json:"idempotency_key"`
	Note               string `json:"note"`
	ClientIP           string `json:"-"`
	RequestFingerprint string `json:"-"`
}

// SubsiteUserMigrationRollbackInput defines Rollback request parameters.
type SubsiteUserMigrationRollbackInput struct {
	UserIDs     []int64 `json:"user_ids,omitempty"`
	Reason      string  `json:"reason"`
	SkipBlocked bool    `json:"skip_blocked"`
	ClientIP    string  `json:"-"`
}

// SubsiteMigrationAppliedRate records the exact rate_multiplier and updated_at written
// into subsite_user_group_rates during migration so rollback only deletes unmodified rows.
// UnmarshalJSON also accepts legacy plain float values for backward compatibility.
type SubsiteMigrationAppliedRate struct {
	RateMultiplier float64    `json:"rate_multiplier"`
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
}

func (r *SubsiteMigrationAppliedRate) UnmarshalJSON(data []byte) error {
	var plain float64
	if err := json.Unmarshal(data, &plain); err == nil {
		r.RateMultiplier = plain
		r.UpdatedAt = nil
		return nil
	}
	type alias SubsiteMigrationAppliedRate
	var obj alias
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	*r = SubsiteMigrationAppliedRate(obj)
	return nil
}

// SubsiteMigrationIncompatibleKey describes one active API key route whose group
// will not work on the target subsite.
type SubsiteMigrationIncompatibleKey struct {
	APIKeyID   int64  `json:"api_key_id"`
	APIKeyName string `json:"api_key_name"`
	GroupID    int64  `json:"group_id"`
	GroupName  string `json:"group_name"`
	Platform   string `json:"platform"`
	Reason     string `json:"reason"`
}

// SubsiteMigrationIncompatibleKeyDetail attaches user identity to an
// incompatible key entry in the top-level preview table.
type SubsiteMigrationIncompatibleKeyDetail struct {
	UserID    int64  `json:"user_id"`
	UserEmail string `json:"user_email"`
	SubsiteMigrationIncompatibleKey
}

// SubsiteMigrationGroupRateComparison summarizes how an active main-site group's
// multiplier compares with the target subsite's effective L1 rate.
type SubsiteMigrationGroupRateComparison struct {
	GroupID           int64   `json:"group_id"`
	GroupName         string  `json:"group_name"`
	Platform          string  `json:"platform"`
	MainRate          float64 `json:"main_rate"`
	SubsiteRate       float64 `json:"subsite_rate"`
	FloorRate         float64 `json:"floor_rate"`
	EnabledOnSubsite  bool    `json:"enabled_on_subsite"`
	AffectedKeyCount  int     `json:"affected_key_count"`
	AffectedUserCount int     `json:"affected_user_count"`
}

// SubsiteUserMigrationCandidate represents one evaluated user in a Preview response.
type SubsiteUserMigrationCandidate struct {
	UserID                     int64                             `json:"user_id"`
	Email                      string                            `json:"email"`
	Username                   string                            `json:"username"`
	Status                     string                            `json:"status"`
	Balance                    float64                           `json:"balance"`
	TotalRecharged             float64                           `json:"total_recharged"`
	CreatedAt                  time.Time                         `json:"created_at"`
	Eligible                   bool                              `json:"eligible"`
	ExclusionReason            string                            `json:"exclusion_reason,omitempty"`
	IsHardExclusion            bool                              `json:"is_hard_exclusion,omitempty"`
	Warnings                   []string                          `json:"warnings,omitempty"`
	PasskeyOnlyNoTOTP          bool                              `json:"passkey_only_no_totp"`
	HasCustomMainRates         bool                              `json:"has_custom_main_rates"`
	UninvoicedMainOrdersAmount float64                           `json:"uninvoiced_main_orders_amount"`
	IncompatibleKeys           []SubsiteMigrationIncompatibleKey `json:"incompatible_keys,omitempty"`
	PreUserGroupRates          map[int64]float64                 `json:"pre_user_group_rates,omitempty"`
	PlannedSubsiteGroupRates   map[int64]float64                 `json:"planned_subsite_group_rates,omitempty"`
}

// SubsiteUserMigrationPreviewSummary holds aggregate counts across all matched candidates.
type SubsiteUserMigrationPreviewSummary struct {
	TotalMatched              int     `json:"total_matched"`
	EligibleCount             int     `json:"eligible_count"`
	ExcludedCount             int     `json:"excluded_count"`
	HardExcludedCount         int     `json:"hard_excluded_count"`
	SoftSkippedCount          int     `json:"soft_skipped_count"`
	WarningUserCount          int     `json:"warning_user_count"`
	IncompatibleKeyCount      int     `json:"incompatible_key_count"`
	IncompatibleKeyUserCount  int     `json:"incompatible_key_user_count"`
	PasskeyOnlyCount          int     `json:"passkey_only_count"`
	CustomMainRateUserCount   int     `json:"custom_main_rate_user_count"`
	UninvoicedMainOrdersTotal float64 `json:"uninvoiced_main_orders_total"`
	TotalPreMigrationBalance  float64 `json:"total_pre_migration_balance"`
	Truncated                 bool    `json:"truncated"`
	ReturnedCount             int     `json:"returned_count"`
}

// SubsiteUserMigrationPreviewResult is returned by POST /api/v1/admin/subsites/:id/user-migrations/preview.
type SubsiteUserMigrationPreviewResult struct {
	SubsiteID            int64                                   `json:"subsite_id"`
	SubsiteName          string                                  `json:"subsite_name"`
	SubsiteStatus        string                                  `json:"subsite_status"`
	OwnerUserID          int64                                   `json:"owner_user_id"`
	OwnerEmail           string                                  `json:"owner_email,omitempty"`
	SourceType           string                                  `json:"source_type"`
	CustomRatePolicy     string                                  `json:"custom_rate_policy"`
	Summary              SubsiteUserMigrationPreviewSummary      `json:"summary"`
	ExclusionBuckets     map[string]int                          `json:"exclusion_buckets"`
	IncompatibleKeys     []SubsiteMigrationIncompatibleKeyDetail `json:"incompatible_keys"`
	GroupRateComparisons []SubsiteMigrationGroupRateComparison   `json:"group_rate_comparisons"`
	Candidates           []SubsiteUserMigrationCandidate         `json:"candidates"`
}

// SubsiteUserMigrationBatch models a row in subsite_user_migration_batches.
type SubsiteUserMigrationBatch struct {
	ID              int64          `json:"id"`
	SubsiteID       int64          `json:"subsite_id"`
	OwnerUserID     int64          `json:"owner_user_id"`
	ActorUserID     int64          `json:"actor_user_id"`
	ActorEmail      string         `json:"actor_email,omitempty"`
	SourceType      string         `json:"source_type"`
	Status          string         `json:"status"`
	Options         map[string]any `json:"options"`
	MatchedCount    int            `json:"matched_count"`
	MigratedCount   int            `json:"migrated_count"`
	SkippedCount    int            `json:"skipped_count"`
	RolledBackCount int            `json:"rolled_back_count"`
	IdempotencyKey  string         `json:"idempotency_key"`
	Note            string         `json:"note"`
	CreatedAt       time.Time      `json:"created_at"`
	RolledBackAt    *time.Time     `json:"rolled_back_at,omitempty"`
	RolledBackBy    *int64         `json:"rolled_back_by,omitempty"`
}

// SubsiteUserMigrationItem models a row in subsite_user_migration_items.
type SubsiteUserMigrationItem struct {
	ID                        int64                                 `json:"id"`
	BatchID                   int64                                 `json:"batch_id"`
	SubsiteID                 int64                                 `json:"subsite_id"`
	UserID                    int64                                 `json:"user_id"`
	UserEmail                 string                                `json:"user_email,omitempty"`
	Username                  string                                `json:"username,omitempty"`
	Status                    string                                `json:"status"`
	SkipReason                string                                `json:"skip_reason,omitempty"`
	PreBalanceSnapshot        float64                               `json:"pre_balance_snapshot"`
	PreTotalRechargedSnapshot float64                               `json:"pre_total_recharged_snapshot"`
	PreUserGroupRates         map[int64]float64                     `json:"pre_user_group_rates"`
	AppliedSubsiteGroupRates  map[int64]SubsiteMigrationAppliedRate `json:"applied_subsite_group_rates"`
	IncompatibleKeys          []SubsiteMigrationIncompatibleKey     `json:"incompatible_keys"`
	CreatedAt                 time.Time                             `json:"created_at"`
	MigratedAt                *time.Time                            `json:"migrated_at,omitempty"`
	RolledBackAt              *time.Time                            `json:"rolled_back_at,omitempty"`
}

// SubsiteUserMigrationBatchDetail pairs a batch header with its item rows.
type SubsiteUserMigrationBatchDetail struct {
	Batch            SubsiteUserMigrationBatch  `json:"batch"`
	Items            []SubsiteUserMigrationItem `json:"items"`
	IdempotentReplay bool                       `json:"idempotent_replay,omitempty"`
	MigratedUserIDs  []int64                    `json:"-"`
}

// SubsiteUserMigrationRollbackBlockedUser identifies one user that failed a rollback guard.
type SubsiteUserMigrationRollbackBlockedUser struct {
	UserID    int64    `json:"user_id"`
	UserEmail string   `json:"user_email,omitempty"`
	Reasons   []string `json:"reasons"`
}

// SubsiteUserMigrationRollbackBlockedError is returned when skip_blocked=false and >=1 user is blocked.
type SubsiteUserMigrationRollbackBlockedError struct {
	BlockedUsers []SubsiteUserMigrationRollbackBlockedUser
}

func (e *SubsiteUserMigrationRollbackBlockedError) Error() string {
	if e == nil || len(e.BlockedUsers) == 0 {
		return "migration rollback blocked by safety checks"
	}
	return fmt.Sprintf("migration rollback blocked for %d user(s)", len(e.BlockedUsers))
}

// SubsiteUserMigrationRollbackResult is returned by POST /api/v1/admin/subsites/:id/user-migrations/:batch_id/rollback.
type SubsiteUserMigrationRollbackResult struct {
	Batch             SubsiteUserMigrationBatch                 `json:"batch"`
	RolledBackUserIDs []int64                                   `json:"rolled_back_user_ids"`
	BlockedUsers      []SubsiteUserMigrationRollbackBlockedUser `json:"blocked_users"`
}

// SubsiteUserMigrationRepository is an optional SubsiteRepository extension
// implemented by *subsiteRepository for batch user migration preview, execute,
// audit ledger reads, and guarded rollback.
type SubsiteUserMigrationRepository interface {
	PreviewSubsiteUserMigration(ctx context.Context, subsiteID int64, filter SubsiteUserMigrationFilterInput) (*SubsiteUserMigrationPreviewResult, error)
	ExecuteSubsiteUserMigrationAtomic(ctx context.Context, subsiteID, actorUserID int64, input SubsiteUserMigrationExecuteInput) (*SubsiteUserMigrationBatchDetail, error)
	ListSubsiteUserMigrationBatches(ctx context.Context, subsiteID int64, params pagination.PaginationParams) ([]SubsiteUserMigrationBatch, *pagination.PaginationResult, error)
	GetSubsiteUserMigrationBatchDetail(ctx context.Context, subsiteID, batchID int64) (*SubsiteUserMigrationBatchDetail, error)
	RollbackSubsiteUserMigrationAtomic(ctx context.Context, subsiteID, batchID, actorUserID int64, input SubsiteUserMigrationRollbackInput) (*SubsiteUserMigrationRollbackResult, error)
}

func (s *SubsiteConsoleService) migrationRepo() (SubsiteUserMigrationRepository, error) {
	repo, ok := s.repo().(SubsiteUserMigrationRepository)
	if !ok || repo == nil {
		return nil, ErrServiceUnavailable
	}
	return repo, nil
}

// NormalizeSubsiteUserMigrationFilter validates and normalizes candidate filter options.
func NormalizeSubsiteUserMigrationFilter(in SubsiteUserMigrationFilterInput, forExecute bool) (SubsiteUserMigrationFilterInput, error) {
	out := in
	out.SourceType = strings.TrimSpace(strings.ToLower(out.SourceType))
	if out.SourceType == "" {
		out.SourceType = SubsiteUserMigrationSourceInviterDirect
	}
	switch out.SourceType {
	case SubsiteUserMigrationSourceInviterDirect, SubsiteUserMigrationSourceExplicitUserIDs:
	default:
		return out, infraerrors.BadRequest("INVALID_MIGRATION_SOURCE_TYPE", "source_type must be inviter_direct or explicit_user_ids")
	}

	out.CustomRatePolicy = strings.TrimSpace(strings.ToLower(out.CustomRatePolicy))
	if out.CustomRatePolicy == "" {
		out.CustomRatePolicy = SubsiteUserMigrationRatePolicyDrop
	}
	switch out.CustomRatePolicy {
	case SubsiteUserMigrationRatePolicyDrop, SubsiteUserMigrationRatePolicyCarryOver:
	default:
		return out, infraerrors.BadRequest("INVALID_CUSTOM_RATE_POLICY", "custom_rate_policy must be drop_to_subsite_l1 or carry_over_clamped_to_floor")
	}

	if out.RegisteredAfter != nil && out.RegisteredBefore != nil && out.RegisteredAfter.After(*out.RegisteredBefore) {
		return out, infraerrors.BadRequest("INVALID_DATE_RANGE", "registered_after must not be later than registered_before")
	}

	normalizedIDs, err := normalizeStrictPositiveUniqueInt64s(out.UserIDs)
	if err != nil {
		return out, err
	}
	out.UserIDs = normalizedIDs
	if out.SourceType == SubsiteUserMigrationSourceExplicitUserIDs {
		if len(out.UserIDs) == 0 {
			return out, infraerrors.BadRequest("MIGRATION_USER_IDS_REQUIRED", "user_ids is required when source_type is explicit_user_ids")
		}
		if len(out.UserIDs) > SubsiteUserMigrationMaxExplicitUserIDs {
			return out, infraerrors.BadRequest("MIGRATION_USER_IDS_LIMIT_EXCEEDED", fmt.Sprintf("user_ids cannot exceed %d entries", SubsiteUserMigrationMaxExplicitUserIDs))
		}
	} else if len(out.UserIDs) > SubsiteUserMigrationMaxExplicitUserIDs {
		return out, infraerrors.BadRequest("MIGRATION_USER_IDS_LIMIT_EXCEEDED", fmt.Sprintf("user_ids cannot exceed %d entries", SubsiteUserMigrationMaxExplicitUserIDs))
	}

	if forExecute {
		if out.Limit <= 0 {
			out.Limit = SubsiteUserMigrationMaxExecuteLimit
		}
		if out.Limit > SubsiteUserMigrationMaxExecuteLimit {
			return out, infraerrors.BadRequest("MIGRATION_EXECUTE_LIMIT_EXCEEDED", fmt.Sprintf("execute limit cannot exceed %d users per batch", SubsiteUserMigrationMaxExecuteLimit))
		}
	} else {
		if out.Limit <= 0 || out.Limit > SubsiteUserMigrationMaxPreviewLimit {
			out.Limit = SubsiteUserMigrationMaxPreviewLimit
		}
	}

	return out, nil
}

// normalizeStrictPositiveUniqueInt64s deduplicates and sorts user IDs, rejecting any
// non-positive entry so callers passing e.g. [0] or [-1] never silently degrade to a
// broader unfiltered pool or full-batch rollback.
func normalizeStrictPositiveUniqueInt64s(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, infraerrors.BadRequest("INVALID_USER_IDS", "user_ids must contain only positive integer IDs")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

// ComputeSubsiteMigrationRequestFingerprint builds a deterministic SHA-256 hash over
// the normalized execute parameters (including sanitized note) to detect idempotency key
// reuse with mismatched payloads.
func ComputeSubsiteMigrationRequestFingerprint(f SubsiteUserMigrationFilterInput, note ...string) string {
	afterStr := ""
	if f.RegisteredAfter != nil {
		afterStr = f.RegisteredAfter.UTC().Format(time.RFC3339Nano)
	}
	beforeStr := ""
	if f.RegisteredBefore != nil {
		beforeStr = f.RegisteredBefore.UTC().Format(time.RFC3339Nano)
	}
	sanitizedNote := ""
	if len(note) > 0 {
		sanitizedNote = SanitizeSubsitePlainText(note[0], SubsiteUserMigrationMaxNoteLen)
	}
	ids := append([]int64(nil), f.UserIDs...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	canonical := struct {
		SourceType                string  `json:"source_type"`
		UserIDs                   []int64 `json:"user_ids"`
		RegisteredAfter           string  `json:"registered_after"`
		RegisteredBefore          string  `json:"registered_before"`
		IncludeNegativeBalance    bool    `json:"include_negative_balance"`
		IncludeDownstreamInviters bool    `json:"include_downstream_inviters"`
		SkipIncompatibleKeyUsers  bool    `json:"skip_incompatible_key_users"`
		CustomRatePolicy          string  `json:"custom_rate_policy"`
		Limit                     int     `json:"limit"`
		Note                      string  `json:"note"`
	}{
		SourceType:                f.SourceType,
		UserIDs:                   ids,
		RegisteredAfter:           afterStr,
		RegisteredBefore:          beforeStr,
		IncludeNegativeBalance:    f.IncludeNegativeBalance,
		IncludeDownstreamInviters: f.IncludeDownstreamInviters,
		SkipIncompatibleKeyUsers:  f.SkipIncompatibleKeyUsers,
		CustomRatePolicy:          f.CustomRatePolicy,
		Limit:                     f.Limit,
		Note:                      sanitizedNote,
	}
	raw, _ := json.Marshal(canonical)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ComputeSubsiteMigrationCarriedRate clamps a user's main-site custom group rate
// up to the target subsite's effective wholesale floor rate.
func ComputeSubsiteMigrationCarriedRate(mainUserRate, effectiveFloorRate float64) float64 {
	if math.IsNaN(mainUserRate) || math.IsInf(mainUserRate, 0) || mainUserRate <= 0 {
		return effectiveFloorRate
	}
	if math.IsNaN(effectiveFloorRate) || math.IsInf(effectiveFloorRate, 0) || effectiveFloorRate <= 0 {
		return mainUserRate
	}
	if mainUserRate < effectiveFloorRate {
		return effectiveFloorRate
	}
	return mainUserRate
}

// AdminPreviewSubsiteUserMigration runs a read-only dry-run migration assessment.
func (s *SubsiteConsoleService) AdminPreviewSubsiteUserMigration(
	ctx context.Context,
	subsiteID int64,
	input SubsiteUserMigrationFilterInput,
) (*SubsiteUserMigrationPreviewResult, error) {
	if s == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	if subsiteID <= 0 {
		return nil, ErrSubsiteNotFound
	}
	normalized, err := NormalizeSubsiteUserMigrationFilter(input, false)
	if err != nil {
		return nil, err
	}
	repo, err := s.migrationRepo()
	if err != nil {
		return nil, err
	}
	return repo.PreviewSubsiteUserMigration(ctx, subsiteID, normalized)
}

// AdminExecuteSubsiteUserMigration atomically migrates eligible users into the target subsite
// (persisting the immutable audit log inside the same DB transaction) and invalidates auth +
// subsite caches after commit.
func (s *SubsiteConsoleService) AdminExecuteSubsiteUserMigration(
	ctx context.Context,
	subsiteID, actorUserID int64,
	input SubsiteUserMigrationExecuteInput,
	clientIP string,
) (*SubsiteUserMigrationBatchDetail, error) {
	if s == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	if subsiteID <= 0 {
		return nil, ErrSubsiteNotFound
	}
	idemKey := strings.TrimSpace(input.IdempotencyKey)
	if idemKey == "" {
		return nil, infraerrors.BadRequest("IDEMPOTENCY_KEY_REQUIRED", "idempotency_key is required")
	}
	if len(idemKey) > SubsiteUserMigrationMaxIdempotencyKeyLen {
		return nil, infraerrors.BadRequest("INVALID_IDEMPOTENCY_KEY", "idempotency_key exceeds maximum length")
	}
	normalizedFilter, err := NormalizeSubsiteUserMigrationFilter(input.SubsiteUserMigrationFilterInput, true)
	if err != nil {
		return nil, err
	}
	sanitizedNote := SanitizeSubsitePlainText(input.Note, SubsiteUserMigrationMaxNoteLen)
	execInput := SubsiteUserMigrationExecuteInput{
		SubsiteUserMigrationFilterInput: normalizedFilter,
		IdempotencyKey:                  idemKey,
		Note:                            sanitizedNote,
		ClientIP:                        strings.TrimSpace(clientIP),
		RequestFingerprint:              ComputeSubsiteMigrationRequestFingerprint(normalizedFilter, sanitizedNote),
	}

	repo, err := s.migrationRepo()
	if err != nil {
		return nil, err
	}
	detail, err := repo.ExecuteSubsiteUserMigrationAtomic(ctx, subsiteID, actorUserID, execInput)
	if err != nil {
		return nil, err
	}

	if detail != nil && !detail.IdempotentReplay {
		if s.authCache != nil {
			for _, uid := range detail.MigratedUserIDs {
				if uid > 0 {
					s.authCache.InvalidateAuthCacheByUserID(ctx, uid)
				}
			}
		}
		s.subsiteService.InvalidateCaches(ctx)
	}
	return detail, nil
}

// AdminListSubsiteUserMigrationBatches lists paginated historical migration batches for a subsite.
func (s *SubsiteConsoleService) AdminListSubsiteUserMigrationBatches(
	ctx context.Context,
	subsiteID int64,
	params pagination.PaginationParams,
) ([]SubsiteUserMigrationBatch, *pagination.PaginationResult, error) {
	if s == nil || s.subsiteService == nil {
		return nil, nil, ErrServiceUnavailable
	}
	if subsiteID <= 0 {
		return nil, nil, ErrSubsiteNotFound
	}
	if params.Page < 1 {
		params.Page = 1
	}
	if params.PageSize <= 0 || params.PageSize > 100 {
		params.PageSize = 20
	}
	repo, err := s.migrationRepo()
	if err != nil {
		return nil, nil, err
	}
	return repo.ListSubsiteUserMigrationBatches(ctx, subsiteID, params)
}

// AdminGetSubsiteUserMigrationBatch returns one migration batch and all its items.
func (s *SubsiteConsoleService) AdminGetSubsiteUserMigrationBatch(
	ctx context.Context,
	subsiteID, batchID int64,
) (*SubsiteUserMigrationBatchDetail, error) {
	if s == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	if subsiteID <= 0 {
		return nil, ErrSubsiteNotFound
	}
	if batchID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_BATCH_ID", "batch_id must be a positive integer")
	}
	repo, err := s.migrationRepo()
	if err != nil {
		return nil, err
	}
	return repo.GetSubsiteUserMigrationBatchDetail(ctx, subsiteID, batchID)
}

// AdminRollbackSubsiteUserMigration rolls back an entire batch or selected users after verifying
// all rollback guards, atomically persists the audit log inside the same DB transaction, and
// invalidates auth + subsite caches after commit.
func (s *SubsiteConsoleService) AdminRollbackSubsiteUserMigration(
	ctx context.Context,
	subsiteID, batchID, actorUserID int64,
	input SubsiteUserMigrationRollbackInput,
	clientIP string,
) (*SubsiteUserMigrationRollbackResult, error) {
	if s == nil || s.subsiteService == nil {
		return nil, ErrServiceUnavailable
	}
	if subsiteID <= 0 {
		return nil, ErrSubsiteNotFound
	}
	if batchID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_BATCH_ID", "batch_id must be a positive integer")
	}
	reason := SanitizeSubsitePlainText(input.Reason, SubsiteUserMigrationMaxNoteLen)
	if reason == "" {
		return nil, infraerrors.BadRequest("ROLLBACK_REASON_REQUIRED", "reason is required for migration rollback")
	}
	userIDs, err := normalizeStrictPositiveUniqueInt64s(input.UserIDs)
	if err != nil {
		return nil, err
	}
	normalized := SubsiteUserMigrationRollbackInput{
		UserIDs:     userIDs,
		Reason:      reason,
		SkipBlocked: input.SkipBlocked,
		ClientIP:    strings.TrimSpace(clientIP),
	}
	if len(normalized.UserIDs) > SubsiteUserMigrationMaxExplicitUserIDs {
		return nil, infraerrors.BadRequest("MIGRATION_USER_IDS_LIMIT_EXCEEDED", fmt.Sprintf("user_ids cannot exceed %d entries", SubsiteUserMigrationMaxExplicitUserIDs))
	}

	repo, err := s.migrationRepo()
	if err != nil {
		return nil, err
	}
	res, err := repo.RollbackSubsiteUserMigrationAtomic(ctx, subsiteID, batchID, actorUserID, normalized)
	if err != nil {
		return nil, err
	}

	if res != nil && len(res.RolledBackUserIDs) > 0 {
		if s.authCache != nil {
			for _, uid := range res.RolledBackUserIDs {
				if uid > 0 {
					s.authCache.InvalidateAuthCacheByUserID(ctx, uid)
				}
			}
		}
		s.subsiteService.InvalidateCaches(ctx)
	}
	return res, nil
}
