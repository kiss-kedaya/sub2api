//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamAPIKeyHandler_NonCreatorRegenerateRejectedBeforeVerification(t *testing.T) {
	gin.SetMode(gin.TestMode)

	teamRepo := newStubHandlerTeamRepo()
	teamRepo.users[1] = &service.TeamUserRecord{ID: 1, Email: "owner@example.test", Username: "owner", Status: service.StatusActive}
	teamRepo.users[2] = &service.TeamUserRecord{ID: 2, Email: "member@example.test", Username: "member", Status: service.StatusActive}
	team, _, err := teamRepo.CreateTeamAtomic(context.Background(), service.TeamCreateInput{
		OwnerUserID: 1, Name: "Key Rotate Guard", MaxMembers: 10, MaxAPIKeys: 5, AllowMemberKeyCreation: true,
	})
	require.NoError(t, err)
	teamRepo.members[team.ID][2] = &service.TeamMember{
		ID: 202, TeamID: team.ID, UserID: 2, Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive,
	}

	keyRepo := newStubTeamKeyHandlerRepo()
	tid := team.ID
	keyRepo.keys[10] = &service.APIKey{
		ID: 10, TeamID: &tid, UserID: 2, Name: "member-key", Status: service.StatusActive, Key: "test-key-must-not-leak-member-10",
	}
	userRepo := &stubTeamKeyUserRepo{users: map[int64]*service.User{
		1: {ID: 1, Status: service.StatusActive, Role: service.RoleUser},
		2: {ID: 2, Status: service.StatusActive, Role: service.RoleUser},
	}}
	groupRepo := &stubTeamKeyGroupRepo{groups: map[int64]*service.Group{
		10: {ID: 10, Name: "std", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard},
	}}

	apiKeySvc := service.NewAPIKeyService(keyRepo, userRepo, groupRepo, nil, nil, nil, &config.Config{})
	apiKeySvc.SetTeamDependencies(teamRepo, nil)
	h := NewTeamAPIKeyHandler(apiKeySvc, nil)

	// Even without verification service wired, non-creator regenerate_key must fail with 403 TEAM_FORBIDDEN.
	var buf bytes.Buffer
	require.NoError(t, json.NewEncoder(&buf).Encode(map[string]any{"regenerate_key": true}))
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/teams/1/api-keys/10", &buf)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = gin.Params{{Key: "id", Value: "1"}, {Key: "key_id", Value: "10"}}
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1})
	c.Set("auth_method", service.AuditAuthMethodJWT)
	h.Update(c)

	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "TEAM_FORBIDDEN")
}

type failingGetAPIKeyRepo struct {
	service.APIKeyRepository
	getErr error
}

func (r *failingGetAPIKeyRepo) GetByID(_ context.Context, _ int64) (*service.APIKey, error) {
	return nil, r.getErr
}

func TestAPIKeyHandler_UpdateAndDeleteFailClosedOnGetByIDError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &failingGetAPIKeyRepo{getErr: errors.New("database unreachable")}
	svc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, &config.Config{})
	h := NewAPIKeyHandler(svc, nil)

	// Update must fail closed (500) rather than ignoring GetByID error
	wUpd := httptest.NewRecorder()
	cUpd, _ := gin.CreateTestContext(wUpd)
	cUpd.Request = httptest.NewRequest(http.MethodPut, "/api/v1/keys/99", bytes.NewBufferString(`{"name":"new"}`))
	cUpd.Request.Header.Set("Content-Type", "application/json")
	cUpd.Params = gin.Params{{Key: "id", Value: "99"}}
	cUpd.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1})
	h.Update(cUpd)
	require.Equal(t, http.StatusInternalServerError, wUpd.Code)

	// Delete must fail closed (500) rather than ignoring GetByID error
	wDel := httptest.NewRecorder()
	cDel, _ := gin.CreateTestContext(wDel)
	cDel.Request = httptest.NewRequest(http.MethodDelete, "/api/v1/keys/99", nil)
	cDel.Params = gin.Params{{Key: "id", Value: "99"}}
	cDel.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1})
	h.Delete(cDel)
	require.Equal(t, http.StatusInternalServerError, wDel.Code)
}

type stubOpenAIWSTeamLookup struct {
	key   *service.APIKey
	group *service.Group
	err   error
}

func (s *stubOpenAIWSTeamLookup) GetByKey(_ context.Context, _ string) (*service.APIKey, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.key, nil
}

func (s *stubOpenAIWSTeamLookup) GetGroupByIDLite(_ context.Context, _ int64) (*service.Group, error) {
	if s.group == nil {
		return nil, service.ErrGroupNotFound
	}
	return s.group, nil
}

func TestOpenAIWSTurnBillingAPIKey_TeamRefreshAndValidation(t *testing.T) {
	ctx := context.Background()
	teamID := int64(42)
	otherTeamID := int64(99)
	groupID := int64(10)
	subID := int64(7)
	otherSubID := int64(8)
	now := time.Now().UTC()
	dailyLimit := 50.0
	monthlyLimit := 200.0

	baseConn := func() *service.APIKey {
		subCopy := subID
		dailyCopy := dailyLimit
		monthlyCopy := monthlyLimit
		dailyWin := now
		monthlyWin := now.Add(-24 * time.Hour)
		return &service.APIKey{
			ID:      101,
			UserID:  5,
			TeamID:  &teamID,
			GroupID: &groupID,
			Key:     "test-key-must-not-leak-ws-team",
			Status:  service.StatusActive,
			User:    &service.User{ID: 5, Status: service.StatusActive, SubsiteID: &subCopy},
			Group:   &service.Group{ID: groupID, Status: service.StatusActive, Platform: service.PlatformOpenAI, SubscriptionType: service.SubscriptionTypeStandard},
			Team: &service.APIKeyTeamContext{
				ID:                 teamID,
				Status:             service.TeamStatusActive,
				SubsiteID:          &subCopy,
				Balance:            100.0,
				DailyLimitUSD:      &dailyCopy,
				DailyUsageUSD:      10.0,
				DailyWindowStart:   &dailyWin,
				MonthlyLimitUSD:    &monthlyCopy,
				MonthlyUsageUSD:    25.0,
				MonthlyWindowStart: &monthlyWin,
			},
			TeamMember: &service.APIKeyTeamMemberContext{
				ID:         301,
				Role:       service.TeamRoleMember,
				Status:     service.TeamMemberStatusActive,
				QuotaLimit: 20.0,
				QuotaUsed:  5.0,
			},
		}
	}

	// 1. Healthy turn refresh copies updated Team & TeamMember deeply without mutating conn or aliasing latest
	conn := baseConn()
	newLimit := 80.0
	newMonthlyLimit := 300.0
	latest := baseConn()
	latest.Team.Balance = 42.5
	latest.Team.DailyLimitUSD = &newLimit
	latest.Team.DailyUsageUSD = 15.0
	latest.Team.MonthlyLimitUSD = &newMonthlyLimit
	latest.Team.MonthlyUsageUSD = 60.0
	latest.TeamMember.QuotaUsed = 12.0
	lookup := &stubOpenAIWSTeamLookup{key: latest}

	refreshed, err := refreshOpenAIWSTurnBillingAPIKey(ctx, lookup, conn)
	require.NoError(t, err)
	require.NotNil(t, refreshed.Team)
	require.NotNil(t, refreshed.TeamMember)

	// Mutate latest (including pointer-backed fields) after refresh to prove deep snapshot copy
	*latest.Team.DailyLimitUSD = 999.0
	*latest.Team.MonthlyLimitUSD = 888.0
	*latest.Team.SubsiteID = otherSubID
	*latest.Team.DailyWindowStart = now.Add(48 * time.Hour)
	*latest.Team.MonthlyWindowStart = now.Add(72 * time.Hour)
	latest.Team.Balance = 1.0
	latest.TeamMember.QuotaUsed = 19.5

	require.InDelta(t, 42.5, refreshed.Team.Balance, 1e-9)
	require.InDelta(t, 80.0, *refreshed.Team.DailyLimitUSD, 1e-9)
	require.InDelta(t, 300.0, *refreshed.Team.MonthlyLimitUSD, 1e-9)
	require.InDelta(t, 60.0, refreshed.Team.MonthlyUsageUSD, 1e-9)
	require.Equal(t, subID, *refreshed.Team.SubsiteID)
	require.True(t, refreshed.Team.DailyWindowStart.Equal(now))
	require.True(t, refreshed.Team.MonthlyWindowStart.Equal(now.Add(-24*time.Hour)))
	require.InDelta(t, 12.0, refreshed.TeamMember.QuotaUsed, 1e-9)
	// Original conn snapshot remains untouched
	require.InDelta(t, 100.0, conn.Team.Balance, 1e-9)
	require.InDelta(t, 5.0, conn.TeamMember.QuotaUsed, 1e-9)

	// 2. Team disabled -> PolicyViolation
	disabledTeam := baseConn()
	disabledTeam.Team.Status = service.TeamStatusDisabled
	_, err = refreshOpenAIWSTurnBillingAPIKey(ctx, &stubOpenAIWSTeamLookup{key: disabledTeam}, baseConn())
	require.ErrorIs(t, err, errOpenAIWSTeamDisabled)
	code, _ := openAIWSAPIKeyCloseStatusAndReason(err)
	require.Equal(t, coderws.StatusPolicyViolation, code)

	// 3. TeamMember suspended or missing -> PolicyViolation
	suspMember := baseConn()
	suspMember.TeamMember.Status = service.TeamMemberStatusSuspended
	_, err = refreshOpenAIWSTurnBillingAPIKey(ctx, &stubOpenAIWSTeamLookup{key: suspMember}, baseConn())
	require.ErrorIs(t, err, errOpenAIWSTeamMemberInactive)
	code, _ = openAIWSAPIKeyCloseStatusAndReason(err)
	require.Equal(t, coderws.StatusPolicyViolation, code)

	missingMember := baseConn()
	missingMember.TeamMember = nil
	_, err = refreshOpenAIWSTurnBillingAPIKey(ctx, &stubOpenAIWSTeamLookup{key: missingMember}, baseConn())
	require.ErrorIs(t, err, errOpenAIWSTeamMemberInactive)

	// 4. TeamMember quota exhausted -> PolicyViolation
	quotaExhausted := baseConn()
	quotaExhausted.TeamMember.QuotaUsed = 20.0
	_, err = refreshOpenAIWSTurnBillingAPIKey(ctx, &stubOpenAIWSTeamLookup{key: quotaExhausted}, baseConn())
	require.ErrorIs(t, err, errOpenAIWSTeamMemberQuotaExhaust)
	code, _ = openAIWSAPIKeyCloseStatusAndReason(err)
	require.Equal(t, coderws.StatusPolicyViolation, code)

	// 5. Team daily budget exhausted -> PolicyViolation
	budgetExhausted := baseConn()
	budgetExhausted.Team.DailyUsageUSD = 50.0
	_, err = refreshOpenAIWSTurnBillingAPIKey(ctx, &stubOpenAIWSTeamLookup{key: budgetExhausted}, baseConn())
	require.ErrorIs(t, err, errOpenAIWSTeamBudgetExhausted)
	code, _ = openAIWSAPIKeyCloseStatusAndReason(err)
	require.Equal(t, coderws.StatusPolicyViolation, code)

	// 6. Team subsite mismatch with User -> PolicyViolation
	subMismatch := baseConn()
	subMismatch.Team.SubsiteID = &otherSubID
	_, err = refreshOpenAIWSTurnBillingAPIKey(ctx, &stubOpenAIWSTeamLookup{key: subMismatch}, baseConn())
	require.ErrorIs(t, err, errOpenAIWSTeamSubsiteMismatch)
	code, _ = openAIWSAPIKeyCloseStatusAndReason(err)
	require.Equal(t, coderws.StatusPolicyViolation, code)

	// 7. TeamID changed between conn and latest -> ErrAPIKeyNotFound
	teamChanged := baseConn()
	teamChanged.TeamID = &otherTeamID
	teamChanged.Team.ID = otherTeamID
	_, err = refreshOpenAIWSTurnBillingAPIKey(ctx, &stubOpenAIWSTeamLookup{key: teamChanged}, baseConn())
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)

	// 8. Group changed to self-operated on team key -> errOpenAIWSGroupUnauthorized
	subOwner := int64(77)
	selfOpKey := baseConn()
	selfOpKey.Group.SubsiteID = &subOwner
	_, err = refreshOpenAIWSTurnBillingAPIKey(ctx, &stubOpenAIWSTeamLookup{key: selfOpKey}, baseConn())
	require.ErrorIs(t, err, errOpenAIWSGroupUnauthorized)
}
