package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const teamSensitiveBodyMaxBytes = 16 << 10

type TeamHandler struct {
	teamService         *service.TeamService
	usageService        *service.UsageService
	subsiteService      *service.SubsiteService
	verificationService *service.APIKeyVerificationService
	totpService         *service.TotpService
	userService         *service.UserService
}

func NewTeamHandler(teamService *service.TeamService) *TeamHandler {
	return &TeamHandler{teamService: teamService}
}

// SetUsageService attaches UsageService for GET /api/v1/teams/:id/usage.
func (h *TeamHandler) SetUsageService(usageService *service.UsageService) {
	if h == nil {
		return
	}
	h.usageService = usageService
}

// SetSubsiteService attaches SubsiteService for subsite usage rate/group overlays.
func (h *TeamHandler) SetSubsiteService(subsiteService *service.SubsiteService) {
	if h == nil {
		return
	}
	h.subsiteService = subsiteService
}

// SetSecurityDependencies attaches identity verification and 2FA step-up dependencies
// used by sensitive owner operations (dissolve, withdraw, transfer ownership).
func (h *TeamHandler) SetSecurityDependencies(
	verificationService *service.APIKeyVerificationService,
	totpService *service.TotpService,
	userService *service.UserService,
) {
	if h == nil {
		return
	}
	h.verificationService = verificationService
	h.totpService = totpService
	h.userService = userService
}

// SetPasswordAttemptLimiter attaches the per-user password verification failure limiter.
func (h *TeamHandler) SetPasswordAttemptLimiter(limiter service.APIKeyPasswordAttemptLimiter) {
	if h == nil || h.verificationService == nil {
		return
	}
	h.verificationService.SetPasswordAttemptLimiter(limiter)
}

func (h *TeamHandler) requireInteractiveUser(c *gin.Context) (int64, bool) {
	if c == nil || c.Request == nil {
		return 0, false
	}
	authMethod := strings.TrimSpace(c.GetString("auth_method"))
	if authMethod == service.AuditAuthMethodUserAPIKey || (authMethod != "" && authMethod != service.AuditAuthMethodJWT) {
		response.ErrorFrom(c, infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot access team endpoints",
		))
		return 0, false
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return 0, false
	}
	if h == nil || h.teamService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return 0, false
	}
	return subject.UserID, true
}

func parseTeamPathID(c *gin.Context, param string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(param), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid "+param)
		return 0, false
	}
	return id, true
}

func (h *TeamHandler) hasSatisfiedStepUpGrant(c *gin.Context, userID int64, factors []service.Factor) bool {
	if h == nil || h.totpService == nil || len(factors) == 0 {
		return false
	}
	sessionKey := middleware2.StepUpSessionKey(c, userID)
	var satisfied []service.Factor
	var maxRemaining time.Duration
	for _, f := range factors {
		granted, gErr := h.totpService.HasStepUpGrant(c.Request.Context(), userID, sessionKey, f)
		if gErr == nil && granted {
			if rem, ok, rErr := h.totpService.StepUpGrantRemaining(c.Request.Context(), userID, sessionKey, f); rErr == nil && ok {
				satisfied = append(satisfied, f)
				if rem > maxRemaining {
					maxRemaining = rem
				}
			}
		}
	}
	if len(service.StepUpSatisfiedFactors(factors, satisfied)) == 0 {
		cookieSatisfied := consumeAllTwoFactorGrants(c, h.totpService, userID, factors)
		satisfied = service.StepUpSatisfiedFactors(factors, cookieSatisfied)
	}
	if len(satisfied) == 0 {
		return false
	}
	remSec := int64(maxRemaining / time.Second)
	if remSec < 0 {
		remSec = 0
	}
	c.Header(middleware2.StepUpSkippedHeader, "1")
	if remSec > 0 {
		c.Header(middleware2.StepUpRemainingHeader, strconv.FormatInt(remSec, 10))
	}
	c.Header(middleware2.StepUpFactorsHeader, strings.Join(service.FactorStrings(satisfied), ","))
	middleware2.SetAuditExtra(c, map[string]any{
		"two_factor_satisfied_factors": strings.Join(service.FactorStrings(satisfied), ","),
	})
	return true
}

// requireSensitiveVerification validates caller identity for destructive/money-out team actions
// (dissolve, withdraw, transfer ownership, deposit). Supports:
//  1. Explicit `verification` object (`totp` / `passkey`; `password` requires an active 2FA step-up grant if 2FA is bound) via VerifyStrict.
//  2. Active 5-minute 2FA step-up session grant (Redis or two-factor grant cookie) when 2FA is enabled.
//  3. Fails closed if verification service or 2FA policy lookup is unavailable.
func (h *TeamHandler) requireSensitiveVerification(
	c *gin.Context,
	userID int64,
	verification *apiKeyVerificationRequest,
	passwordFallback string,
) bool {
	if verification == nil && strings.TrimSpace(passwordFallback) != "" {
		verification = &apiKeyVerificationRequest{
			Method:   service.APIKeyFactorPassword,
			Password: passwordFallback,
		}
	}

	var host, origin string
	if c != nil && c.Request != nil {
		host = c.Request.Host
		origin = c.GetHeader("Origin")
	}

	if verification != nil && strings.TrimSpace(verification.Method) != "" {
		if h.verificationService == nil {
			response.ErrorFrom(c, service.ErrAPIKeyVerificationUnavailable)
			return false
		}
		method := strings.ToLower(strings.TrimSpace(verification.Method))
		if method != service.APIKeyFactorTOTP && method != service.APIKeyFactorPasskey && h.totpService != nil {
			factors, err := h.totpService.StepUpRequiredFactors(c.Request.Context(), host, origin, userID)
			if err != nil {
				setVerificationAudit(c, nil, auditVerificationRejected, infraerrors.Reason(err))
				response.ErrorFrom(c, service.ErrTwoFactorPolicyUnavailable)
				return false
			}
			if len(factors) > 0 && !h.hasSatisfiedStepUpGrant(c, userID, factors) {
				setVerificationAudit(c, nil, auditVerificationRejected, "STEP_UP_REQUIRED")
				response.ErrorFrom(c, service.ErrPasswordTwoFactorRequired.WithMetadata(service.StepUpChallengeMetadata(factors)))
				return false
			}
		}
		res, err := h.verificationService.VerifyStrict(c.Request.Context(), userID, verification.toService())
		if err != nil {
			setVerificationAudit(c, nil, auditVerificationRejected, infraerrors.Reason(err))
			respondVerificationError(c, err)
			return false
		}
		setVerificationAudit(c, res, auditVerificationVerified, "")
		return true
	}

	if h.totpService != nil {
		factors, err := h.totpService.StepUpRequiredFactors(c.Request.Context(), host, origin, userID)
		if err != nil {
			setVerificationAudit(c, nil, auditVerificationRejected, infraerrors.Reason(err))
			response.ErrorFrom(c, service.ErrTwoFactorPolicyUnavailable)
			return false
		}
		if len(factors) > 0 && h.hasSatisfiedStepUpGrant(c, userID, factors) {
			return true
		}
	}

	if h.verificationService == nil {
		response.ErrorFrom(c, service.ErrAPIKeyVerificationUnavailable)
		return false
	}
	res, err := h.verificationService.VerifyStrict(c.Request.Context(), userID, nil)
	if err != nil {
		setVerificationAudit(c, nil, auditVerificationRejected, infraerrors.Reason(err))
		respondVerificationError(c, err)
		return false
	}
	setVerificationAudit(c, res, auditVerificationVerified, "")
	return true
}

// sanitizeTeamSummaryForUser strips internal tenant attribution fields before
// returning team responses to end users.
func sanitizeTeamSummaryForUser(item *service.TeamSummary) {
	if item == nil {
		return
	}
	item.SubsiteID = nil
}

func sanitizeTeamDetailForUser(detail *service.TeamDetail) {
	if detail == nil {
		return
	}
	detail.SubsiteID = nil
}

func sanitizeTeamForUser(team *service.Team) {
	if team == nil {
		return
	}
	team.SubsiteID = nil
}

// ListMyTeams handles GET /api/v1/teams
func (h *TeamHandler) ListMyTeams(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teams, err := h.teamService.ListMyTeams(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	for i := range teams {
		sanitizeTeamSummaryForUser(&teams[i])
	}
	response.Success(c, gin.H{"items": teams})
}

// CreateTeam handles POST /api/v1/teams
func (h *TeamHandler) CreateTeam(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	var req service.CreateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	detail, err := h.teamService.CreateTeam(c.Request.Context(), userID, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	sanitizeTeamDetailForUser(detail)
	response.Success(c, detail)
}

// GetTeamDetail handles GET /api/v1/teams/:id
func (h *TeamHandler) GetTeamDetail(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	detail, err := h.teamService.GetTeamDetail(c.Request.Context(), teamID, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	sanitizeTeamDetailForUser(detail)
	response.Success(c, detail)
}

// UpdateTeam handles PATCH /api/v1/teams/:id
func (h *TeamHandler) UpdateTeam(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	var req service.UpdateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	updated, err := h.teamService.UpdateTeam(c.Request.Context(), teamID, userID, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	sanitizeTeamForUser(updated)
	response.Success(c, updated)
}

type dissolveTeamRequest struct {
	Password     string                     `json:"password"`
	Verification *apiKeyVerificationRequest `json:"verification"`
}

// DissolveTeam handles DELETE /api/v1/teams/:id
func (h *TeamHandler) DissolveTeam(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	var req dissolveTeamRequest
	if c.Request != nil && c.Request.Body != nil && c.Request.Body != http.NoBody {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, teamSensitiveBodyMaxBytes)
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.BadRequest(c, "Invalid request parameters")
			return
		}
	}
	if !h.requireSensitiveVerification(c, userID, req.Verification, req.Password) {
		return
	}
	res, err := h.teamService.DissolveTeam(c.Request.Context(), teamID, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

type teamWalletTransferRequest struct {
	Amount       float64                    `json:"amount" binding:"required"`
	RefID        string                     `json:"ref_id"`
	Note         string                     `json:"note"`
	Password     string                     `json:"password"`
	Verification *apiKeyVerificationRequest `json:"verification"`
}

// DepositToTeam handles POST /api/v1/teams/:id/wallet/deposit
func (h *TeamHandler) DepositToTeam(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, teamSensitiveBodyMaxBytes)
	var req teamWalletTransferRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	if !h.requireSensitiveVerification(c, userID, req.Verification, req.Password) {
		return
	}
	res, err := h.teamService.DepositToTeam(c.Request.Context(), teamID, userID, req.Amount, req.RefID, req.Note)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

// WithdrawFromTeam handles POST /api/v1/teams/:id/wallet/withdraw
func (h *TeamHandler) WithdrawFromTeam(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, teamSensitiveBodyMaxBytes)
	var req teamWalletTransferRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	if !h.requireSensitiveVerification(c, userID, req.Verification, req.Password) {
		return
	}
	res, err := h.teamService.WithdrawFromTeam(c.Request.Context(), teamID, userID, req.Amount, req.RefID, req.Note)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

// ListWalletLedger handles GET /api/v1/teams/:id/wallet/ledger
func (h *TeamHandler) ListWalletLedger(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.teamService.ListWalletLedger(c.Request.Context(), teamID, userID, pagination.PaginationParams{
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, pageRes.Total, pageRes.Page, pageRes.PageSize)
}

// ListMembers handles GET /api/v1/teams/:id/members
func (h *TeamHandler) ListMembers(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	members, err := h.teamService.ListMembers(c.Request.Context(), teamID, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"items": members})
}

// UpdateMember handles PATCH /api/v1/teams/:id/members/:user_id
func (h *TeamHandler) UpdateMember(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	targetUserID, ok := parseTeamPathID(c, "user_id")
	if !ok {
		return
	}
	var req service.UpdateTeamMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	updated, err := h.teamService.UpdateMember(c.Request.Context(), teamID, userID, targetUserID, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, updated)
}

// ResetMemberQuota handles POST /api/v1/teams/:id/members/:user_id/reset-quota
func (h *TeamHandler) ResetMemberQuota(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	targetUserID, ok := parseTeamPathID(c, "user_id")
	if !ok {
		return
	}
	updated, err := h.teamService.ResetMemberQuota(c.Request.Context(), teamID, userID, targetUserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, updated)
}

// RemoveMember handles DELETE /api/v1/teams/:id/members/:user_id
func (h *TeamHandler) RemoveMember(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	targetUserID, ok := parseTeamPathID(c, "user_id")
	if !ok {
		return
	}
	if err := h.teamService.RemoveMember(c.Request.Context(), teamID, userID, targetUserID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "Member removed"})
}

// LeaveTeam handles POST /api/v1/teams/:id/leave
func (h *TeamHandler) LeaveTeam(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	if err := h.teamService.LeaveTeam(c.Request.Context(), teamID, userID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "Left team successfully"})
}

type transferOwnershipRequest struct {
	TargetUserID int64                      `json:"target_user_id" binding:"required"`
	Password     string                     `json:"password"`
	Verification *apiKeyVerificationRequest `json:"verification"`
}

// TransferOwnership handles POST /api/v1/teams/:id/transfer-ownership
func (h *TeamHandler) TransferOwnership(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, teamSensitiveBodyMaxBytes)
	var req transferOwnershipRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	if !h.requireSensitiveVerification(c, userID, req.Verification, req.Password) {
		return
	}
	updated, err := h.teamService.TransferOwnership(c.Request.Context(), teamID, userID, req.TargetUserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	sanitizeTeamForUser(updated)
	response.Success(c, updated)
}

// ListTeamInvitations handles GET /api/v1/teams/:id/invitations
func (h *TeamHandler) ListTeamInvitations(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.teamService.ListTeamInvitations(c.Request.Context(), teamID, userID, pagination.PaginationParams{
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, pageRes.Total, pageRes.Page, pageRes.PageSize)
}

// CreateInvitation handles POST /api/v1/teams/:id/invitations
func (h *TeamHandler) CreateInvitation(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	if c.Request == nil || c.Request.Body == nil {
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, teamSensitiveBodyMaxBytes)
	var req service.CreateTeamInvitationRequest
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), `"invitee_user_id"`) {
			response.BadRequest(c, "invitee_user_id is not supported; invite by invitee_email or link")
			return
		}
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		response.BadRequest(c, "Invalid request parameters")
		return
	}
	created, err := h.teamService.CreateInvitation(c.Request.Context(), teamID, userID, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, created)
}

// RevokeInvitation handles DELETE /api/v1/teams/:id/invitations/:invite_id
func (h *TeamHandler) RevokeInvitation(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	inviteID, ok := parseTeamPathID(c, "invite_id")
	if !ok {
		return
	}
	if err := h.teamService.RevokeInvitation(c.Request.Context(), teamID, userID, inviteID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "Invitation revoked"})
}

// ListMyInvitations handles GET /api/v1/teams/invitations/mine
func (h *TeamHandler) ListMyInvitations(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	items, err := h.teamService.ListMyInvitations(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"items": items})
}

// GetInvitationPreview handles GET /api/v1/teams/invitations/preview?token=...
func (h *TeamHandler) GetInvitationPreview(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if c == nil || c.Request == nil {
		return
	}
	authMethod := strings.TrimSpace(c.GetString("auth_method"))
	if authMethod == service.AuditAuthMethodUserAPIKey {
		response.ErrorFrom(c, infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot access team endpoints",
		))
		return
	}
	if h == nil || h.teamService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var viewerUserID int64
	if subject, ok := middleware2.GetAuthSubjectFromContext(c); ok && subject.UserID > 0 {
		viewerUserID = subject.UserID
	}
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		response.BadRequest(c, "Invitation token is required")
		return
	}
	preview, err := h.teamService.GetInvitationPreview(c.Request.Context(), token, viewerUserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, preview)
}

type acceptInvitationRequest struct {
	Token string `json:"token" binding:"required"`
}

// AcceptInvitation handles POST /api/v1/teams/invitations/accept
func (h *TeamHandler) AcceptInvitation(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	var req acceptInvitationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invitation token is required")
		return
	}
	member, err := h.teamService.AcceptInvitationByToken(c.Request.Context(), req.Token, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, member)
}

// AcceptInvitationByID handles POST /api/v1/teams/invitations/:invite_id/accept
func (h *TeamHandler) AcceptInvitationByID(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	inviteID, ok := parseTeamPathID(c, "invite_id")
	if !ok {
		return
	}
	member, err := h.teamService.AcceptInvitationByID(c.Request.Context(), inviteID, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, member)
}

// DeclineInvitation handles POST /api/v1/teams/invitations/:invite_id/decline
func (h *TeamHandler) DeclineInvitation(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	inviteID, ok := parseTeamPathID(c, "invite_id")
	if !ok {
		return
	}
	if err := h.teamService.DeclineInvitation(c.Request.Context(), inviteID, userID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"message": "Invitation declined"})
}

func parseTeamUsageDates(c *gin.Context) (time.Time, time.Time, bool) {
	var startDate, endDate time.Time
	if raw := strings.TrimSpace(c.Query("start_date")); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			response.BadRequest(c, "Invalid start_date; expected YYYY-MM-DD")
			return time.Time{}, time.Time{}, false
		}
		startDate = parsed
	}
	if raw := strings.TrimSpace(c.Query("end_date")); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			response.BadRequest(c, "Invalid end_date; expected YYYY-MM-DD")
			return time.Time{}, time.Time{}, false
		}
		endDate = parsed
	}
	return startDate, endDate, true
}

// GetTeamUsageSummary handles GET /api/v1/teams/:id/usage/summary
func (h *TeamHandler) GetTeamUsageSummary(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	startDate, endDate, ok := parseTeamUsageDates(c)
	if !ok {
		return
	}
	summary, err := h.teamService.GetTeamUsageSummary(c.Request.Context(), teamID, userID, startDate, endDate)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, summary)
}

// GetTeamMemberUsageBreakdown handles GET /api/v1/teams/:id/usage/members
func (h *TeamHandler) GetTeamMemberUsageBreakdown(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	startDate, endDate, ok := parseTeamUsageDates(c)
	if !ok {
		return
	}
	items, err := h.teamService.GetTeamMemberUsageBreakdown(c.Request.Context(), teamID, userID, startDate, endDate)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"items": items})
}

// GetTeamUsage handles GET /api/v1/teams/:id/usage
func (h *TeamHandler) GetTeamUsage(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	userID, ok := h.requireInteractiveUser(c)
	if !ok {
		return
	}
	teamID, ok := parseTeamPathID(c, "id")
	if !ok {
		return
	}
	if h.teamService == nil || h.usageService == nil {
		response.InternalError(c, "Usage service unavailable")
		return
	}

	onlyUserID, err := h.teamService.ResolveTeamUsageScope(c.Request.Context(), teamID, userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	var filterUserID int64
	if rawUID := strings.TrimSpace(c.Query("user_id")); rawUID != "" {
		uid, err := strconv.ParseInt(rawUID, 10, 64)
		if err != nil || uid <= 0 {
			response.BadRequest(c, "Invalid user_id")
			return
		}
		if onlyUserID != nil && uid != *onlyUserID {
			response.Forbidden(c, "Members can only view their own team usage")
			return
		}
		if err := h.teamService.EnsureTeamMember(c.Request.Context(), teamID, uid); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		filterUserID = uid
	}
	if onlyUserID != nil {
		filterUserID = *onlyUserID
	}

	var apiKeyID int64
	if rawKeyID := strings.TrimSpace(c.Query("api_key_id")); rawKeyID != "" {
		kid, err := strconv.ParseInt(rawKeyID, 10, 64)
		if err != nil || kid <= 0 {
			response.BadRequest(c, "Invalid api_key_id")
			return
		}
		apiKeyID = kid
	}

	var groupID int64
	if rawGroupID := strings.TrimSpace(c.Query("group_id")); rawGroupID != "" {
		gid, err := strconv.ParseInt(rawGroupID, 10, 64)
		if err != nil || gid <= 0 {
			response.BadRequest(c, "Invalid group_id")
			return
		}
		groupID = gid
	}

	var requestType *int16
	var stream *bool
	if rtStr := strings.TrimSpace(c.Query("request_type")); rtStr != "" {
		parsed, err := service.ParseUsageRequestType(rtStr)
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		val := int16(parsed)
		requestType = &val
	} else if streamStr := strings.TrimSpace(c.Query("stream")); streamStr != "" {
		val, err := strconv.ParseBool(streamStr)
		if err != nil {
			response.BadRequest(c, "Invalid stream value, use true or false")
			return
		}
		stream = &val
	}

	userTZ := strings.TrimSpace(c.Query("timezone"))
	var startPtr, endPtr *time.Time
	if s := strings.TrimSpace(c.Query("start_date")); s != "" {
		t, err := admin.ParseUsageDateBoundary(s, userTZ, false)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		startPtr = &t
	}
	if e := strings.TrimSpace(c.Query("end_date")); e != "" {
		t, err := admin.ParseUsageDateBoundary(e, userTZ, true)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		endPtr = &t
	}
	if startPtr != nil && endPtr != nil && !startPtr.Before(*endPtr) {
		response.BadRequest(c, "end_date must be on or after start_date")
		return
	}

	page, pageSize := response.ParsePagination(c)
	sortBy := strings.ToLower(strings.TrimSpace(c.DefaultQuery("sort_by", "created_at")))
	if sortBy != "created_at" && sortBy != "model" {
		sortBy = "created_at"
	}
	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    sortBy,
		SortOrder: c.DefaultQuery("sort_order", "desc"),
	}

	filters := usagestats.UsageLogFilters{
		TeamID:                         &teamID,
		UserID:                         filterUserID,
		APIKeyID:                       apiKeyID,
		GroupID:                        groupID,
		RequestID:                      strings.TrimSpace(c.Query("request_id")),
		ExcludeUpstreamRequestIDSearch: true,
		Model:                          strings.TrimSpace(c.Query("model")),
		ModelFilterSource:              usagestats.ModelSourceRequested,
		RequestType:                    requestType,
		Stream:                         stream,
		StartTime:                      startPtr,
		EndTime:                        endPtr,
		OmitAccountCost:                true,
	}

	records, result, err := h.usageService.ListWithFilters(c.Request.Context(), params, filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]dto.UsageLog, 0, len(records))
	for i := range records {
		out = append(out, *dto.UsageLogFromService(&records[i]))
	}
	if h.subsiteService != nil && len(out) > 0 {
		if subsiteID, err := h.subsiteService.GetUserSubsiteIDCached(c.Request.Context(), userID); err == nil && subsiteID != nil && *subsiteID > 0 {
			for i := range out {
				overlaySubsiteUsageLogDTO(c.Request.Context(), h.subsiteService, userID, subsiteID, &out[i])
			}
		}
	}
	response.Paginated(c, out, result.Total, page, pageSize)
}
