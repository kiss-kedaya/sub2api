//go:build unit

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type stubHandlerTeamRepo struct {
	users       map[int64]*service.TeamUserRecord
	teams       map[int64]*service.Team
	members     map[int64]map[int64]*service.TeamMember
	invitations map[int64]*service.TeamInvitationRecord
	ledger      map[int64][]service.TeamWalletLedgerEntry
	nextTeamID  int64
	nextInvID   int64
}

func newStubHandlerTeamRepo() *stubHandlerTeamRepo {
	return &stubHandlerTeamRepo{
		users:       make(map[int64]*service.TeamUserRecord),
		teams:       make(map[int64]*service.Team),
		members:     make(map[int64]map[int64]*service.TeamMember),
		invitations: make(map[int64]*service.TeamInvitationRecord),
		ledger:      make(map[int64][]service.TeamWalletLedgerEntry),
		nextTeamID:  1,
		nextInvID:   1,
	}
}

func (r *stubHandlerTeamRepo) GetUserByID(_ context.Context, userID int64) (*service.TeamUserRecord, error) {
	u, ok := r.users[userID]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}
func (r *stubHandlerTeamRepo) GetUserByEmail(_ context.Context, email string) (*service.TeamUserRecord, error) {
	for _, u := range r.users {
		if strings.EqualFold(u.Email, email) {
			cp := *u
			return &cp, nil
		}
	}
	return nil, service.ErrUserNotFound
}
func (r *stubHandlerTeamRepo) CreateTeamAtomic(_ context.Context, input service.TeamCreateInput) (*service.Team, *service.TeamMember, error) {
	u := r.users[input.OwnerUserID]
	now := time.Now().UTC()
	id := r.nextTeamID
	r.nextTeamID++
	t := &service.Team{
		ID:                     id,
		Name:                   input.Name,
		Description:            input.Description,
		OwnerUserID:            input.OwnerUserID,
		SubsiteID:              u.SubsiteID,
		Status:                 service.TeamStatusActive,
		MaxMembers:             input.MaxMembers,
		MaxAPIKeys:             input.MaxAPIKeys,
		AllowMemberKeyCreation: input.AllowMemberKeyCreation,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	r.teams[id] = t
	ql, qu := 0.0, 0.0
	m := &service.TeamMember{
		ID:         id*10 + 1,
		TeamID:     id,
		UserID:     input.OwnerUserID,
		Email:      u.Email,
		Username:   u.Username,
		Role:       service.TeamRoleOwner,
		Status:     service.TeamMemberStatusActive,
		QuotaLimit: &ql,
		QuotaUsed:  &qu,
		JoinedAt:   now,
	}
	r.members[id] = map[int64]*service.TeamMember{input.OwnerUserID: m}
	return t, m, nil
}
func (r *stubHandlerTeamRepo) GetTeamByID(_ context.Context, teamID int64) (*service.Team, error) {
	t, ok := r.teams[teamID]
	if !ok || t.DeletedAt != nil {
		return nil, service.ErrTeamNotFound
	}
	cp := *t
	return &cp, nil
}
func (r *stubHandlerTeamRepo) GetMember(_ context.Context, teamID, userID int64) (*service.TeamMember, error) {
	m, ok := r.members[teamID][userID]
	if !ok {
		return nil, service.ErrTeamNotMember
	}
	cp := *m
	return &cp, nil
}
func (r *stubHandlerTeamRepo) CountActiveMembers(_ context.Context, teamID int64) (int64, error) {
	return int64(len(r.members[teamID])), nil
}
func (r *stubHandlerTeamRepo) ListTeamsByUser(_ context.Context, userID int64) ([]service.TeamSummary, error) {
	out := make([]service.TeamSummary, 0)
	for tid, t := range r.teams {
		if t.DeletedAt != nil {
			continue
		}
		if m, ok := r.members[tid][userID]; ok && m.Status == service.TeamMemberStatusActive {
			out = append(out, service.TeamSummary{
				ID:     t.ID,
				Name:   t.Name,
				Status: t.Status,
				MyRole: m.Role,
			})
		}
	}
	return out, nil
}
func (r *stubHandlerTeamRepo) UpdateTeamAtomic(_ context.Context, teamID, actorUserID int64, input service.TeamUpdateInput) (*service.Team, bool, error) {
	t := r.teams[teamID]
	if input.Name != nil {
		t.Name = *input.Name
	}
	cp := *t
	return &cp, false, nil
}
func (r *stubHandlerTeamRepo) DissolveTeamAtomic(_ context.Context, teamID, ownerUserID int64, _ string, _ service.TeamTxHook) (*service.TeamDissolveResult, error) {
	t, ok := r.teams[teamID]
	if !ok || t.DeletedAt != nil {
		return nil, service.ErrTeamNotFound
	}
	if t.OwnerUserID != ownerUserID {
		return nil, service.ErrTeamForbidden
	}
	now := time.Now().UTC()
	refund := t.Balance
	t.Balance = 0
	t.DeletedAt = &now
	u := r.users[ownerUserID]
	u.Balance = u.Balance.Add(decimal.NewFromFloat(refund))
	ob, _ := u.Balance.Float64()
	return &service.TeamDissolveResult{TeamID: teamID, RefundedAmount: refund, OwnerBalance: ob}, nil
}
func (r *stubHandlerTeamRepo) DepositToTeamAtomic(_ context.Context, teamID, actorUserID int64, amount decimal.Decimal, refID, note string) (*service.TeamWalletTransferResult, error) {
	t := r.teams[teamID]
	u := r.users[actorUserID]
	if u.Balance.LessThan(amount) {
		return nil, service.ErrTeamUserInsufficientFunds
	}
	amtF, _ := amount.Float64()
	u.Balance = u.Balance.Sub(amount)
	t.Balance += amtF
	ub, _ := u.Balance.Float64()
	return &service.TeamWalletTransferResult{
		Ledger:           &service.TeamWalletLedgerEntry{ID: 1, TeamID: teamID, ActorUserID: actorUserID, Action: service.TeamWalletActionDeposit, Amount: amtF, TeamBalanceAfter: t.Balance, RefID: refID, Note: note},
		TeamBalance:      t.Balance,
		UserBalance:      ub,
		UserBalanceDelta: -amtF,
	}, nil
}
func (r *stubHandlerTeamRepo) WithdrawFromTeamAtomic(_ context.Context, teamID, ownerUserID int64, amount decimal.Decimal, refID, note string) (*service.TeamWalletTransferResult, error) {
	t := r.teams[teamID]
	if t.OwnerUserID != ownerUserID {
		return nil, service.ErrTeamForbidden
	}
	amtF, _ := amount.Float64()
	if t.Balance-t.FrozenBalance < amtF {
		return nil, service.ErrTeamInsufficientBalance
	}
	t.Balance -= amtF
	u := r.users[ownerUserID]
	u.Balance = u.Balance.Add(amount)
	ub, _ := u.Balance.Float64()
	return &service.TeamWalletTransferResult{
		Ledger:           &service.TeamWalletLedgerEntry{ID: 2, TeamID: teamID, ActorUserID: ownerUserID, Action: service.TeamWalletActionWithdraw, Amount: -amtF, TeamBalanceAfter: t.Balance, RefID: refID, Note: note},
		TeamBalance:      t.Balance,
		UserBalance:      ub,
		UserBalanceDelta: amtF,
	}, nil
}
func (r *stubHandlerTeamRepo) ListWalletLedger(_ context.Context, teamID int64, viewerUserID *int64, params pagination.PaginationParams) ([]service.TeamWalletLedgerEntry, *pagination.PaginationResult, error) {
	out := make([]service.TeamWalletLedgerEntry, len(r.ledger[teamID]))
	copy(out, r.ledger[teamID])
	if viewerUserID != nil {
		for i := range out {
			if out[i].ActorUserID != *viewerUserID {
				out[i].UserBalanceAfter = nil
			}
		}
	}
	return out, &pagination.PaginationResult{Total: 0, Page: 1, PageSize: 20, Pages: 0}, nil
}
func (r *stubHandlerTeamRepo) ListMembers(_ context.Context, teamID int64) ([]service.TeamMember, error) {
	out := make([]service.TeamMember, 0, len(r.members[teamID]))
	for _, m := range r.members[teamID] {
		out = append(out, *m)
	}
	return out, nil
}
func (r *stubHandlerTeamRepo) UpdateMemberAtomic(_ context.Context, teamID, _, targetUserID int64, input service.TeamMemberUpdateInput, _ service.TeamTxHook) (*service.TeamMember, bool, error) {
	m := r.members[teamID][targetUserID]
	if input.Status != nil {
		m.Status = *input.Status
	}
	cp := *m
	return &cp, false, nil
}
func (r *stubHandlerTeamRepo) ResetMemberQuotaAtomic(_ context.Context, teamID, _, targetUserID int64) (*service.TeamMember, error) {
	m := r.members[teamID][targetUserID]
	z := 0.0
	m.QuotaUsed = &z
	cp := *m
	return &cp, nil
}
func (r *stubHandlerTeamRepo) RemoveMemberAtomic(_ context.Context, teamID, _, targetUserID int64, _ service.TeamTxHook) error {
	delete(r.members[teamID], targetUserID)
	return nil
}
func (r *stubHandlerTeamRepo) LeaveTeamAtomic(_ context.Context, teamID, userID int64, _ service.TeamTxHook) error {
	m := r.members[teamID][userID]
	if m.Role == service.TeamRoleOwner {
		return service.ErrTeamOwnerCannotLeave
	}
	delete(r.members[teamID], userID)
	return nil
}
func (r *stubHandlerTeamRepo) TransferOwnershipAtomic(_ context.Context, teamID, currentOwnerID, targetUserID int64) (*service.Team, error) {
	t := r.teams[teamID]
	if t.OwnerUserID != currentOwnerID {
		return nil, service.ErrTeamForbidden
	}
	r.members[teamID][currentOwnerID].Role = service.TeamRoleAdmin
	r.members[teamID][targetUserID].Role = service.TeamRoleOwner
	t.OwnerUserID = targetUserID
	cp := *t
	return &cp, nil
}
func (r *stubHandlerTeamRepo) CreateInvitationAtomic(_ context.Context, input service.TeamCreateInvitationInput) (*service.TeamInvitation, error) {
	id := r.nextInvID
	r.nextInvID++
	inv := service.TeamInvitation{
		ID:           id,
		TeamID:       input.TeamID,
		TeamName:     r.teams[input.TeamID].Name,
		InviteeEmail: input.InviteeEmail,
		InviteType:   input.InviteType,
		Role:         input.Role,
		TokenPrefix:  input.TokenPrefix,
		MaxUses:      input.MaxUses,
		Status:       service.TeamInviteStatusPending,
		ExpiresAt:    input.ExpiresAt,
	}
	r.invitations[id] = &service.TeamInvitationRecord{TeamInvitation: inv, TokenHash: input.TokenHash}
	return &inv, nil
}
func (r *stubHandlerTeamRepo) ListTeamInvitations(_ context.Context, _ int64, _ pagination.PaginationParams) ([]service.TeamInvitation, *pagination.PaginationResult, error) {
	return []service.TeamInvitation{}, &pagination.PaginationResult{Total: 0, Page: 1, PageSize: 20}, nil
}
func (r *stubHandlerTeamRepo) RevokeInvitationAtomic(_ context.Context, _, _, _ int64) error {
	return nil
}
func (r *stubHandlerTeamRepo) ListMyInvitations(_ context.Context, _ int64, _ string) ([]service.TeamInvitation, error) {
	return []service.TeamInvitation{}, nil
}
func (r *stubHandlerTeamRepo) GetInvitationPreviewByTokenHash(_ context.Context, tokenHash string, _ int64) (*service.TeamInvitationPreview, error) {
	for _, rec := range r.invitations {
		if rec.TokenHash == tokenHash {
			return &service.TeamInvitationPreview{
				TeamID:      rec.TeamID,
				TeamName:    rec.TeamName,
				TeamStatus:  service.TeamStatusActive,
				Role:        rec.Role,
				InviteType:  rec.InviteType,
				InviterName: "owner",
				ExpiresAt:   rec.ExpiresAt,
				Valid:       true,
			}, nil
		}
	}
	return nil, service.ErrTeamInvitationNotFound
}
func (r *stubHandlerTeamRepo) AcceptInvitationByTokenHashAtomic(_ context.Context, tokenHash string, userID int64) (*service.TeamMember, error) {
	for id, rec := range r.invitations {
		if rec.TokenHash == tokenHash {
			return r.AcceptInvitationByIDAtomic(context.Background(), id, userID)
		}
	}
	return nil, service.ErrTeamInvitationNotFound
}
func (r *stubHandlerTeamRepo) AcceptInvitationByIDAtomic(_ context.Context, inviteID, userID int64) (*service.TeamMember, error) {
	rec := r.invitations[inviteID]
	u := r.users[userID]
	ql, qu := 0.0, 0.0
	m := &service.TeamMember{
		ID:         100 + userID,
		TeamID:     rec.TeamID,
		UserID:     userID,
		Email:      u.Email,
		Username:   u.Username,
		Role:       rec.Role,
		Status:     service.TeamMemberStatusActive,
		QuotaLimit: &ql,
		QuotaUsed:  &qu,
	}
	r.members[rec.TeamID][userID] = m
	return m, nil
}
func (r *stubHandlerTeamRepo) DeclineInvitationAtomic(_ context.Context, _, _ int64) error {
	return nil
}
func (r *stubHandlerTeamRepo) GetTeamUsageSummary(_ context.Context, teamID int64, startDate, endDate time.Time, onlyUserID *int64) (*service.TeamUsageSummary, error) {
	return &service.TeamUsageSummary{
		TeamID:    teamID,
		StartDate: startDate.Format("2006-01-02"),
		EndDate:   endDate.Format("2006-01-02"),
		Members:   []service.TeamMemberUsageItem{},
	}, nil
}

func setupTeamHandlerTestRouter(h *TeamHandler, actorID int64, authMethod string) *gin.Engine {
	r := gin.New()
	r.GET("/api/v1/teams/invitations/preview", h.GetInvitationPreview)
	authed := r.Group("/api/v1/teams")
	authed.Use(func(c *gin.Context) {
		if actorID > 0 {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: actorID})
		}
		if authMethod != "" {
			c.Set("auth_method", authMethod)
		}
		c.Next()
	})
	authed.GET("", h.ListMyTeams)
	authed.POST("", h.CreateTeam)
	authed.GET("/:id", h.GetTeamDetail)
	authed.DELETE("/:id", h.DissolveTeam)
	authed.POST("/:id/wallet/deposit", h.DepositToTeam)
	authed.POST("/:id/wallet/withdraw", h.WithdrawFromTeam)
	authed.POST("/:id/invitations", h.CreateInvitation)
	authed.POST("/invitations/accept", h.AcceptInvitation)
	authed.POST("/:id/transfer-ownership", h.TransferOwnership)
	authed.GET("/:id/usage/summary", h.GetTeamUsageSummary)
	return r
}

func TestTeamHandler_VerificationGatingAndFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newStubHandlerTeamRepo()
	repo.users[11] = &service.TeamUserRecord{ID: 11, Email: "owner@example.com", Username: "owner", Status: service.StatusActive, Balance: decimal.NewFromInt(100)}
	repo.users[12] = &service.TeamUserRecord{ID: 12, Email: "peer@example.com", Username: "peer", Status: service.StatusActive}

	ownerUser := &service.User{ID: 11, Email: "owner@example.com", Status: service.StatusActive, SignupSource: "email"}
	require.NoError(t, ownerUser.SetPassword("team-pass-123"))
	verifySvc := service.NewAPIKeyVerificationService(&handlerVerifyUserRepo{user: ownerUser}, nil, nil, nil, nil, newHandlerVerifyStore())

	svc := service.NewTeamService(repo, nil, nil, nil)
	h := NewTeamHandler(svc)
	h.SetSecurityDependencies(verifySvc, nil, nil)

	// 1. Personal API key (uak_) rejected at handler defense-in-depth
	rUak := setupTeamHandlerTestRouter(h, 11, service.AuditAuthMethodUserAPIKey)
	wUak := httptest.NewRecorder()
	rUak.ServeHTTP(wUak, httptest.NewRequest(http.MethodGet, "/api/v1/teams", nil))
	require.Equal(t, http.StatusForbidden, wUak.Code)
	require.Contains(t, wUak.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")

	// 2. Create team + deposit (requires sensitive verification)
	r := setupTeamHandlerTestRouter(h, 11, service.AuditAuthMethodJWT)
	wCreate := httptest.NewRecorder()
	r.ServeHTTP(wCreate, httptest.NewRequest(http.MethodPost, "/api/v1/teams", bytes.NewBufferString(`{"name":"Team Rocket"}`)))
	require.Equal(t, http.StatusOK, wCreate.Code)

	wDepNoVerify := httptest.NewRecorder()
	r.ServeHTTP(wDepNoVerify, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/wallet/deposit", bytes.NewBufferString(`{"amount":40}`)))
	require.Equal(t, http.StatusBadRequest, wDepNoVerify.Code)
	require.Contains(t, wDepNoVerify.Body.String(), "VERIFY_REQUIRED")

	wDep := httptest.NewRecorder()
	r.ServeHTTP(wDep, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/wallet/deposit", bytes.NewBufferString(`{"amount":40,"verification":{"method":"password","password":"team-pass-123"}}`)))
	require.Equal(t, http.StatusOK, wDep.Code)

	// 3. Create invite + anonymous preview
	wInv := httptest.NewRecorder()
	r.ServeHTTP(wInv, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/invitations", bytes.NewBufferString(`{"invite_type":"link","role":"admin"}`)))
	require.Equal(t, http.StatusOK, wInv.Code)
	var invResp struct {
		Data service.TeamInvitationCreated `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wInv.Body.Bytes(), &invResp))
	require.NotEmpty(t, invResp.Data.Token)

	wPrev := httptest.NewRecorder()
	r.ServeHTTP(wPrev, httptest.NewRequest(http.MethodGet, "/api/v1/teams/invitations/preview?token="+invResp.Data.Token, nil))
	require.Equal(t, http.StatusOK, wPrev.Code)
	require.Contains(t, wPrev.Body.String(), `"valid":true`)

	// Peer accepts invite
	rPeer := setupTeamHandlerTestRouter(h, 12, service.AuditAuthMethodJWT)
	wAcc := httptest.NewRecorder()
	rPeer.ServeHTTP(wAcc, httptest.NewRequest(http.MethodPost, "/api/v1/teams/invitations/accept", bytes.NewBufferString(`{"token":"`+invResp.Data.Token+`"}`)))
	require.Equal(t, http.StatusOK, wAcc.Code)

	// 4. Withdraw without verification rejected (400 VERIFY_REQUIRED)
	wWdNoVerify := httptest.NewRecorder()
	r.ServeHTTP(wWdNoVerify, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/wallet/withdraw", bytes.NewBufferString(`{"amount":10}`)))
	require.Equal(t, http.StatusBadRequest, wWdNoVerify.Code)
	require.Contains(t, wWdNoVerify.Body.String(), "VERIFY_REQUIRED")

	// Withdraw with wrong password rejected (400 VERIFY_PASSWORD_INVALID)
	wWdBad := httptest.NewRecorder()
	r.ServeHTTP(wWdBad, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/wallet/withdraw", bytes.NewBufferString(`{"amount":10,"verification":{"method":"password","password":"wrong"}}`)))
	require.Equal(t, http.StatusBadRequest, wWdBad.Code)
	require.Contains(t, wWdBad.Body.String(), "VERIFY_PASSWORD_INVALID")

	// Withdraw with valid password succeeds
	wWdOK := httptest.NewRecorder()
	r.ServeHTTP(wWdOK, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/wallet/withdraw", bytes.NewBufferString(`{"amount":10,"verification":{"method":"password","password":"team-pass-123"}}`)))
	require.Equal(t, http.StatusOK, wWdOK.Code)
	require.Contains(t, wWdOK.Body.String(), `"team_balance":30`)

	// 5. Dissolve without verification rejected; with verification refunds remaining 30
	wDisNoVerify := httptest.NewRecorder()
	r.ServeHTTP(wDisNoVerify, httptest.NewRequest(http.MethodDelete, "/api/v1/teams/1", nil))
	require.Equal(t, http.StatusBadRequest, wDisNoVerify.Code)

	wDisOK := httptest.NewRecorder()
	r.ServeHTTP(wDisOK, httptest.NewRequest(http.MethodDelete, "/api/v1/teams/1", bytes.NewBufferString(`{"password":"team-pass-123"}`)))
	require.Equal(t, http.StatusOK, wDisOK.Code)
	require.Contains(t, wDisOK.Body.String(), `"refunded_amount":30`)
}

func TestTeamHandler_FailClosedWhenVerificationServiceMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newStubHandlerTeamRepo()
	repo.users[11] = &service.TeamUserRecord{ID: 11, Email: "owner@example.com", Status: service.StatusActive}
	svc := service.NewTeamService(repo, nil, nil, nil)
	h := NewTeamHandler(svc)
	r := setupTeamHandlerTestRouter(h, 11, service.AuditAuthMethodJWT)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/teams/1", bytes.NewBufferString(`{}`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}

type teamHandlerEncryptorStub struct{}

func (teamHandlerEncryptorStub) Encrypt(p string) (string, error) { return p, nil }
func (teamHandlerEncryptorStub) Decrypt(c string) (string, error) { return c, nil }

type teamHandlerTotpStoreStub struct {
	handlerVerifyStore
	stepUp map[string]time.Time
}

func (s *teamHandlerTotpStoreStub) GetSetupSession(context.Context, int64) (*service.TotpSetupSession, error) {
	return nil, nil
}
func (s *teamHandlerTotpStoreStub) SetSetupSession(context.Context, int64, *service.TotpSetupSession, time.Duration) error {
	return nil
}
func (s *teamHandlerTotpStoreStub) DeleteSetupSession(context.Context, int64) error { return nil }
func (s *teamHandlerTotpStoreStub) GetLoginSession(context.Context, string) (*service.TotpLoginSession, error) {
	return nil, nil
}
func (s *teamHandlerTotpStoreStub) SetLoginSession(context.Context, string, *service.TotpLoginSession, time.Duration) error {
	return nil
}
func (s *teamHandlerTotpStoreStub) DeleteLoginSession(context.Context, string) error { return nil }
func (s *teamHandlerTotpStoreStub) SetStepUpGrant(_ context.Context, userID int64, sessionKey string, factor service.Factor, ttl time.Duration) error {
	if s.stepUp == nil {
		s.stepUp = make(map[string]time.Time)
	}
	s.stepUp[string(factor)+":"+sessionKey] = time.Now().Add(ttl)
	return nil
}
func (s *teamHandlerTotpStoreStub) HasStepUpGrant(_ context.Context, _ int64, sessionKey string, factor service.Factor) (bool, error) {
	exp, ok := s.stepUp[string(factor)+":"+sessionKey]
	return ok && time.Now().Before(exp), nil
}
func (s *teamHandlerTotpStoreStub) StepUpGrantRemaining(_ context.Context, _ int64, sessionKey string, factor service.Factor) (time.Duration, bool, error) {
	exp, ok := s.stepUp[string(factor)+":"+sessionKey]
	if !ok || !time.Now().Before(exp) {
		return 0, false, nil
	}
	return time.Until(exp), true, nil
}
func (s *teamHandlerTotpStoreStub) MarkLoginCodeUsed(context.Context, int64, string, time.Duration) (bool, error) {
	return true, nil
}

func TestTeamHandler_RequireSensitiveVerification_BlocksPasswordOnlyWhen2FABound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newStubHandlerTeamRepo()
	repo.users[11] = &service.TeamUserRecord{ID: 11, Email: "owner2fa@example.com", Username: "owner2fa", Status: service.StatusActive, Balance: decimal.NewFromInt(100)}
	secret := "JBSWY3DPEHPK3PXP"
	ownerUser := &service.User{
		ID:                  11,
		Email:               "owner2fa@example.com",
		Status:              service.StatusActive,
		SignupSource:        "email",
		TotpEnabled:         true,
		TotpSecretEncrypted: &secret,
	}
	require.NoError(t, ownerUser.SetPassword("team-pass-123"))
	uRepo := &handlerVerifyUserRepo{user: ownerUser}
	store := &teamHandlerTotpStoreStub{handlerVerifyStore: *newHandlerVerifyStore()}
	verifySvc := service.NewAPIKeyVerificationService(uRepo, nil, nil, nil, nil, store)
	totpSvc := service.NewTotpService(uRepo, teamHandlerEncryptorStub{}, store, nil, nil, nil)
	svc := service.NewTeamService(repo, nil, nil, nil)
	h := NewTeamHandler(svc)
	h.SetSecurityDependencies(verifySvc, totpSvc, nil)

	r := setupTeamHandlerTestRouter(h, 11, service.AuditAuthMethodJWT)
	wCreate := httptest.NewRecorder()
	r.ServeHTTP(wCreate, httptest.NewRequest(http.MethodPost, "/api/v1/teams", bytes.NewBufferString(`{"name":"2FA Team"}`)))
	require.Equal(t, http.StatusOK, wCreate.Code)

	// Password alone WITHOUT 2FA step-up grant MUST be blocked when 2FA is bound!
	wBypass := httptest.NewRecorder()
	r.ServeHTTP(wBypass, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/wallet/deposit", bytes.NewBufferString(`{"amount":20,"verification":{"method":"password","password":"team-pass-123"}}`)))
	require.Equal(t, http.StatusForbidden, wBypass.Code)
	require.Contains(t, wBypass.Body.String(), "STEP_UP_REQUIRED")
}

func TestTeamHandler_CreateInvitation_RejectsRawInviteeUserIDAndAllowsEmailOrLink(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newStubHandlerTeamRepo()
	repo.users[11] = &service.TeamUserRecord{ID: 11, Email: "owner@example.com", Username: "owner", Status: service.StatusActive}
	repo.users[1] = &service.TeamUserRecord{ID: 1, Email: "admin@example.com", Username: "admin", Status: service.StatusActive}

	svc := service.NewTeamService(repo, nil, nil, nil)
	h := NewTeamHandler(svc)
	r := setupTeamHandlerTestRouter(h, 11, service.AuditAuthMethodJWT)

	wCreate := httptest.NewRecorder()
	r.ServeHTTP(wCreate, httptest.NewRequest(http.MethodPost, "/api/v1/teams", bytes.NewBufferString(`{"name":"Anti-Enum Team"}`)))
	require.Equal(t, http.StatusOK, wCreate.Code)

	rejectedPayloads := []struct {
		name           string
		body           string
		wantMsgContain string
	}{
		{
			name:           "uid_only_must_not_fallback_to_link",
			body:           `{"invitee_user_id":1}`,
			wantMsgContain: "invitee_user_id is not supported",
		},
		{
			name:           "direct_with_uid",
			body:           `{"invite_type":"direct","invitee_user_id":1,"role":"member"}`,
			wantMsgContain: "invitee_user_id is not supported",
		},
		{
			name:           "direct_with_uid_and_email",
			body:           `{"invite_type":"direct","invitee_user_id":1,"invitee_email":"peer@example.com"}`,
			wantMsgContain: "invitee_user_id is not supported",
		},
		{
			name:           "link_with_uid",
			body:           `{"invite_type":"link","invitee_user_id":1}`,
			wantMsgContain: "invitee_user_id is not supported",
		},
		{
			name:           "null_uid",
			body:           `{"invitee_user_id":null,"invitee_email":"peer@example.com"}`,
			wantMsgContain: "invitee_user_id is not supported",
		},
		{
			name:           "uppercase_uid_field",
			body:           `{"INVITEE_USER_ID":1}`,
			wantMsgContain: "invitee_user_id is not supported",
		},
		{
			name:           "direct_missing_email",
			body:           `{"invite_type":"direct","role":"member"}`,
			wantMsgContain: "TEAM_INVALID_INPUT",
		},
		{
			name:           "unknown_field_rejected",
			body:           `{"invite_type":"link","unexpected_field":true}`,
			wantMsgContain: "Invalid request parameters",
		},
		{
			name:           "trailing_json_rejected",
			body:           `{"invite_type":"link"}{"extra":1}`,
			wantMsgContain: "Invalid request parameters",
		},
	}

	for _, tc := range rejectedPayloads {
		t.Run(tc.name, func(t *testing.T) {
			beforeCount := len(repo.invitations)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/invitations", bytes.NewBufferString(tc.body)))
			require.Equal(t, http.StatusBadRequest, w.Code, "body=%s resp=%s", tc.body, w.Body.String())
			require.Contains(t, w.Body.String(), tc.wantMsgContain)
			require.Equal(t, beforeCount, len(repo.invitations), "rejected request must not create invitation")
		})
	}

	// Valid direct email invitation succeeds with nil invitee_user_id
	wDirect := httptest.NewRecorder()
	r.ServeHTTP(wDirect, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/invitations", bytes.NewBufferString(`{"invite_type":"direct","invitee_email":"peer@example.com","role":"member"}`)))
	require.Equal(t, http.StatusOK, wDirect.Code, wDirect.Body.String())
	var directResp struct {
		Data service.TeamInvitationCreated `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wDirect.Body.Bytes(), &directResp))
	require.NotNil(t, directResp.Data.Invitation)
	require.Equal(t, service.TeamInviteTypeDirect, directResp.Data.Invitation.InviteType)
	require.Equal(t, "peer@example.com", directResp.Data.Invitation.InviteeEmail)
	require.Nil(t, directResp.Data.Invitation.InviteeUserID)

	// Omitted invite_type with invitee_email infers direct invitation
	wInferred := httptest.NewRecorder()
	r.ServeHTTP(wInferred, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/invitations", bytes.NewBufferString(`{"invitee_email":"peer2@example.com"}`)))
	require.Equal(t, http.StatusOK, wInferred.Code, wInferred.Body.String())
	var inferredResp struct {
		Data service.TeamInvitationCreated `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wInferred.Body.Bytes(), &inferredResp))
	require.Equal(t, service.TeamInviteTypeDirect, inferredResp.Data.Invitation.InviteType)
	require.Equal(t, "peer2@example.com", inferredResp.Data.Invitation.InviteeEmail)
	require.Nil(t, inferredResp.Data.Invitation.InviteeUserID)

	// Valid link invitation still succeeds
	wLink := httptest.NewRecorder()
	r.ServeHTTP(wLink, httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/invitations", bytes.NewBufferString(`{"invite_type":"link","role":"admin","max_uses":5,"expires_in_hours":24}`)))
	require.Equal(t, http.StatusOK, wLink.Code, wLink.Body.String())
	var linkResp struct {
		Data service.TeamInvitationCreated `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wLink.Body.Bytes(), &linkResp))
	require.Equal(t, service.TeamInviteTypeLink, linkResp.Data.Invitation.InviteType)
	require.Empty(t, linkResp.Data.Invitation.InviteeEmail)
	require.Nil(t, linkResp.Data.Invitation.InviteeUserID)
}

var _ = sql.ErrNoRows
