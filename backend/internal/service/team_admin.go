package service

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/util/textsanitize"
	"github.com/shopspring/decimal"
)

type TeamAdminListFilters struct {
	Pagination     pagination.PaginationParams
	Search         string
	Status         string
	SubsiteID      *int64
	OwnerUserID    *int64
	IncludeDeleted bool
}

type TeamAdminListItem struct {
	Team
	OwnerUsername string `json:"owner_username,omitempty"`
	OwnerEmail    string `json:"owner_email,omitempty"`
	MemberCount   int64  `json:"member_count"`
	APIKeyCount   int64  `json:"api_key_count"`
}

type TeamAdminDetail struct {
	Team          *Team        `json:"team"`
	OwnerUsername string       `json:"owner_username,omitempty"`
	OwnerEmail    string       `json:"owner_email,omitempty"`
	MemberCount   int64        `json:"member_count"`
	APIKeyCount   int64        `json:"api_key_count"`
	Members       []TeamMember `json:"members"`
}

type UserTeamMembershipItem struct {
	TeamID      int64     `json:"team_id"`
	TeamName    string    `json:"team_name"`
	TeamStatus  string    `json:"team_status"`
	OwnerUserID int64     `json:"owner_user_id"`
	SubsiteID   *int64    `json:"subsite_id,omitempty"`
	Role        string    `json:"role"`
	Status      string    `json:"status"`
	QuotaLimit  float64   `json:"quota_limit"`
	QuotaUsed   float64   `json:"quota_used"`
	Balance     float64   `json:"balance"`
	JoinedAt    time.Time `json:"joined_at"`
	CreatedAt   time.Time `json:"created_at"`
}

// TeamAdminRepository defines admin oversight and daily usage rollup methods
// implemented by *repository.teamRepository.
type TeamAdminRepository interface {
	AdminListTeams(ctx context.Context, filters TeamAdminListFilters) ([]TeamAdminListItem, *pagination.PaginationResult, error)
	AdminGetTeamDetail(ctx context.Context, teamID int64) (*TeamAdminDetail, error)
	AdminUpdateTeamAtomic(ctx context.Context, teamID int64, input TeamUpdateInput) (*Team, bool, error)
	AdminSetTeamStatusAtomic(ctx context.Context, teamID int64, status string) (*Team, bool, error)
	AdminAdjustTeamBalanceAtomic(ctx context.Context, teamID, adminUserID int64, delta decimal.Decimal, refID, note string) (*TeamWalletTransferResult, error)
	AdminRemoveMemberAtomic(ctx context.Context, teamID, targetUserID int64, deactivateHook TeamTxHook) error
	AdminDissolveTeamAtomic(ctx context.Context, teamID int64, refID string, txHook TeamTxHook) (*TeamDissolveResult, error)
	ListUserTeamMemberships(ctx context.Context, userID int64) ([]UserTeamMembershipItem, error)
}

func (s *TeamService) adminRepo() (TeamAdminRepository, error) {
	if s == nil || s.teamRepo == nil {
		return nil, ErrServiceUnavailable
	}
	repo, ok := s.teamRepo.(TeamAdminRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}
	return repo, nil
}

// ResolveTeamUsageScope verifies active membership for callerUserID in teamID and
// returns nil for owner/admin (team-wide logs) or &callerUserID for regular members.
func (s *TeamService) ResolveTeamUsageScope(ctx context.Context, teamID, callerUserID int64) (*int64, error) {
	if err := s.ensureEnabled(ctx); err != nil {
		return nil, err
	}
	if _, err := s.teamRepo.GetTeamByID(ctx, teamID); err != nil {
		return nil, err
	}
	member, err := s.teamRepo.GetMember(ctx, teamID, callerUserID)
	if err != nil {
		return nil, err
	}
	if member.Status != TeamMemberStatusActive {
		return nil, ErrTeamNotMember
	}
	if member.Role == TeamRoleOwner || member.Role == TeamRoleAdmin {
		return nil, nil
	}
	uid := callerUserID
	return &uid, nil
}

// EnsureTeamMember verifies that targetUserID is a non-deleted member of teamID.
func (s *TeamService) EnsureTeamMember(ctx context.Context, teamID, targetUserID int64) error {
	if err := s.ensureEnabled(ctx); err != nil {
		return err
	}
	if targetUserID <= 0 {
		return ErrTeamNotMember
	}
	if _, err := s.teamRepo.GetMember(ctx, teamID, targetUserID); err != nil {
		return err
	}
	return nil
}

func (s *TeamService) AdminListTeams(ctx context.Context, filters TeamAdminListFilters) ([]TeamAdminListItem, *pagination.PaginationResult, error) {
	repo, err := s.adminRepo()
	if err != nil {
		return nil, nil, err
	}
	filters.Search = strings.TrimSpace(filters.Search)
	filters.Status = strings.ToLower(strings.TrimSpace(filters.Status))
	if filters.Status != "" && filters.Status != TeamStatusActive && filters.Status != TeamStatusDisabled {
		return nil, nil, teamInvalidInput("status must be active or disabled")
	}
	return repo.AdminListTeams(ctx, filters)
}

func (s *TeamService) AdminGetTeamDetail(ctx context.Context, teamID int64) (*TeamAdminDetail, error) {
	repo, err := s.adminRepo()
	if err != nil {
		return nil, err
	}
	if teamID <= 0 {
		return nil, ErrTeamNotFound
	}
	return repo.AdminGetTeamDetail(ctx, teamID)
}

func (s *TeamService) AdminEnsureTeamExists(ctx context.Context, teamID int64) (*Team, error) {
	if _, err := s.adminRepo(); err != nil {
		return nil, err
	}
	if teamID <= 0 {
		return nil, ErrTeamNotFound
	}
	return s.teamRepo.GetTeamByID(ctx, teamID)
}

func (s *TeamService) AdminListMembers(ctx context.Context, teamID int64) ([]TeamMember, error) {
	if _, err := s.AdminEnsureTeamExists(ctx, teamID); err != nil {
		return nil, err
	}
	return s.teamRepo.ListMembers(ctx, teamID)
}

func (s *TeamService) AdminListWalletLedger(ctx context.Context, teamID int64, params pagination.PaginationParams) ([]TeamWalletLedgerEntry, *pagination.PaginationResult, error) {
	if _, err := s.AdminEnsureTeamExists(ctx, teamID); err != nil {
		return nil, nil, err
	}
	return s.teamRepo.ListWalletLedger(ctx, teamID, nil, params)
}

func (s *TeamService) AdminGetTeamUsageSummary(ctx context.Context, teamID int64, startDate, endDate time.Time) (*TeamUsageSummary, error) {
	if _, err := s.AdminEnsureTeamExists(ctx, teamID); err != nil {
		return nil, err
	}
	normStart, normEnd, err := normalizeTeamUsageWindow(startDate, endDate)
	if err != nil {
		return nil, err
	}
	return s.teamRepo.GetTeamUsageSummary(ctx, teamID, normStart, normEnd, nil)
}

func (s *TeamService) AdminUpdateTeam(ctx context.Context, teamID int64, req UpdateTeamRequest) (*Team, error) {
	repo, err := s.adminRepo()
	if err != nil {
		return nil, err
	}
	if teamID <= 0 {
		return nil, ErrTeamNotFound
	}

	var repoIn TeamUpdateInput
	hasChange := false
	limitChanged := false

	if req.Name != nil {
		name := textsanitize.PlainTextMax(*req.Name, 100)
		if name == "" {
			return nil, teamInvalidInput("team name cannot be empty")
		}
		repoIn.Name = &name
		hasChange = true
	}
	if req.Description != nil {
		desc := textsanitize.PlainTextMax(*req.Description, 1000)
		repoIn.Description = &desc
		hasChange = true
	}
	if req.MaxMembers != nil {
		if *req.MaxMembers < 1 || *req.MaxMembers > TeamMaxMembersCap {
			return nil, teamInvalidInput(fmt.Sprintf("max_members must be between 1 and %d", TeamMaxMembersCap))
		}
		v := *req.MaxMembers
		repoIn.MaxMembers = &v
		hasChange = true
	}
	if req.MaxAPIKeys != nil {
		if *req.MaxAPIKeys < 1 || *req.MaxAPIKeys > TeamMaxAPIKeysCap {
			return nil, teamInvalidInput(fmt.Sprintf("max_api_keys must be between 1 and %d", TeamMaxAPIKeysCap))
		}
		v := *req.MaxAPIKeys
		repoIn.MaxAPIKeys = &v
		hasChange = true
	}
	if req.AllowMemberKeyCreation != nil {
		v := *req.AllowMemberKeyCreation
		repoIn.AllowMemberKeyCreation = &v
		hasChange = true
	}
	if req.ClearDailyLimit {
		repoIn.ClearDailyLimit = true
		hasChange = true
		limitChanged = true
	} else if req.DailyLimitUSD != nil {
		d, err := validateTeamMonetaryFloat(*req.DailyLimitUSD, true)
		if err != nil {
			return nil, err
		}
		repoIn.DailyLimitUSD = &d
		hasChange = true
		limitChanged = true
	}
	if req.ClearMonthlyLimit {
		repoIn.ClearMonthlyLimit = true
		hasChange = true
		limitChanged = true
	} else if req.MonthlyLimitUSD != nil {
		d, err := validateTeamMonetaryFloat(*req.MonthlyLimitUSD, true)
		if err != nil {
			return nil, err
		}
		repoIn.MonthlyLimitUSD = &d
		hasChange = true
		limitChanged = true
	}
	if req.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*req.Status))
		if st != TeamStatusActive && st != TeamStatusDisabled {
			return nil, teamInvalidInput("status must be active or disabled")
		}
		repoIn.Status = &st
		hasChange = true
	}
	if !hasChange {
		return nil, teamInvalidInput("no update fields provided")
	}

	updated, statusChanged, err := repo.AdminUpdateTeamAtomic(ctx, teamID, repoIn)
	if err != nil {
		return nil, err
	}
	if (statusChanged || limitChanged) && s.hooks != nil {
		s.hooks.OnTeamBalanceOrStatusChanged(ctx, teamID)
	}
	return updated, nil
}

func (s *TeamService) AdminSetTeamStatus(ctx context.Context, teamID int64, status string) (*Team, error) {
	repo, err := s.adminRepo()
	if err != nil {
		return nil, err
	}
	if teamID <= 0 {
		return nil, ErrTeamNotFound
	}
	st := strings.ToLower(strings.TrimSpace(status))
	if st != TeamStatusActive && st != TeamStatusDisabled {
		return nil, teamInvalidInput("status must be active or disabled")
	}
	updated, changed, err := repo.AdminSetTeamStatusAtomic(ctx, teamID, st)
	if err != nil {
		return nil, err
	}
	if changed && s.hooks != nil {
		s.hooks.OnTeamBalanceOrStatusChanged(ctx, teamID)
	}
	return updated, nil
}

func (s *TeamService) AdminAdjustTeamBalance(
	ctx context.Context,
	teamID, adminUserID int64,
	amount float64,
	refID, note string,
) (*TeamWalletTransferResult, error) {
	repo, err := s.adminRepo()
	if err != nil {
		return nil, err
	}
	if teamID <= 0 {
		return nil, ErrTeamNotFound
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) || math.Abs(amount) > TeamMaxMonetaryAmount {
		return nil, ErrTeamInvalidAmount
	}
	delta := decimal.NewFromFloat(amount).Truncate(8)
	if delta.IsZero() {
		return nil, ErrTeamInvalidAmount
	}

	cleanRef := textsanitize.PlainTextMax(strings.TrimSpace(refID), 120)
	if delta.IsNegative() {
		if _, err := s.teamRepo.GetTeamByID(ctx, teamID); err != nil {
			return nil, err
		}
		if cleanRef != "" {
			if replay, replayErr := s.lookupCommittedWalletReplay(ctx, teamID, adminUserID, TeamWalletActionAdminAdjust, delta, cleanRef); replayErr != nil {
				return nil, replayErr
			} else if replay != nil {
				return replay, nil
			}
		}
		releaseFence, fenceErr := s.acquireTeamInflightFence(ctx, teamID)
		if fenceErr != nil {
			return nil, fenceErr
		}
		defer releaseFence()
	}
	if cleanRef == "" {
		suffix, err := generateTeamRandomHex(8)
		if err != nil {
			return nil, fmt.Errorf("generate admin adjust ref id: %w", err)
		}
		cleanRef = fmt.Sprintf("admin_adjust:%d:%s", teamID, suffix)
	}
	cleanNote := textsanitize.PlainTextMax(strings.TrimSpace(note), 500)

	res, err := repo.AdminAdjustTeamBalanceAtomic(ctx, teamID, adminUserID, delta, cleanRef, cleanNote)
	if err != nil {
		return nil, err
	}
	if !res.IdempotentReplay {
		if res.Ledger != nil {
			syncCommittedTeamLiveBalanceAdjustment(s.billingCache, teamID, res.Ledger.RefID, res.Ledger.Amount)
		}
		if s.hooks != nil {
			s.hooks.OnTeamBalanceOrStatusChanged(ctx, teamID)
		}
	}
	return res, nil
}

func (s *TeamService) AdminRemoveMember(ctx context.Context, teamID, targetUserID int64) error {
	repo, err := s.adminRepo()
	if err != nil {
		return err
	}
	if teamID <= 0 {
		return ErrTeamNotFound
	}
	if targetUserID <= 0 {
		return ErrTeamNotMember
	}

	var txHook TeamTxHook
	if s.hooks != nil {
		txHook = func(hookCtx context.Context, tx *sql.Tx) error {
			return s.hooks.OnMemberDeactivatedTx(hookCtx, tx, teamID, targetUserID)
		}
	}

	if err := repo.AdminRemoveMemberAtomic(ctx, teamID, targetUserID, txHook); err != nil {
		return err
	}
	if s.hooks != nil {
		s.hooks.AfterMemberDeactivated(ctx, teamID, targetUserID)
	}
	return nil
}

func (s *TeamService) AdminDissolveTeam(ctx context.Context, teamID int64) (*TeamDissolveResult, error) {
	repo, err := s.adminRepo()
	if err != nil {
		return nil, err
	}
	if teamID <= 0 {
		return nil, ErrTeamNotFound
	}
	if _, err := s.teamRepo.GetTeamByID(ctx, teamID); err != nil {
		return nil, err
	}
	releaseFence, err := s.acquireTeamInflightFence(ctx, teamID)
	if err != nil {
		return nil, err
	}
	defer releaseFence()
	suffix, err := generateTeamRandomHex(8)
	if err != nil {
		return nil, fmt.Errorf("generate admin dissolve ref id: %w", err)
	}
	refID := fmt.Sprintf("admin_dissolve:%d:%s", teamID, suffix)

	var txHook TeamTxHook
	if s.hooks != nil {
		txHook = func(hookCtx context.Context, tx *sql.Tx) error {
			return s.hooks.OnTeamDissolvedTx(hookCtx, tx, teamID)
		}
	}

	res, err := repo.AdminDissolveTeamAtomic(ctx, teamID, refID, txHook)
	if err != nil {
		return nil, err
	}
	if res.RefundedAmount > 0 {
		syncCommittedLiveBalanceAdjustment(s.billingCache, res.OwnerUserID, refID, res.RefundedAmount)
		syncCommittedTeamLiveBalanceAdjustment(s.billingCache, teamID, refID+":team", -res.RefundedAmount)
		s.invalidateUserAuthCache(ctx, res.OwnerUserID)
	}
	if s.billingCache != nil {
		s.billingCache.RetireTeamLiveBalanceIfIdle(ctx, teamID)
	}
	if s.hooks != nil {
		s.hooks.AfterTeamDissolved(ctx, teamID)
		s.hooks.OnTeamBalanceOrStatusChanged(ctx, teamID)
	}
	return res, nil
}

func (s *TeamService) ListUserTeamMemberships(ctx context.Context, userID int64) ([]UserTeamMembershipItem, error) {
	repo, err := s.adminRepo()
	if err != nil {
		return nil, err
	}
	if userID <= 0 {
		return []UserTeamMembershipItem{}, nil
	}
	return repo.ListUserTeamMemberships(ctx, userID)
}
