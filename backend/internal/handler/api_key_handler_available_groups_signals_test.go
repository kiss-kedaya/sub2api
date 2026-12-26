package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type availableGroupsUserRepoStub struct{ service.UserRepository }

func (availableGroupsUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	return &service.User{ID: id}, nil
}

type availableGroupsSubRepoStub struct {
	service.UserSubscriptionRepository
}

func (availableGroupsSubRepoStub) ListActiveByUserID(context.Context, int64) ([]service.UserSubscription, error) {
	return nil, nil
}

type availableGroupsRateRepoStub struct {
	service.UserGroupRateRepository
	rates map[int64]float64
}

func (r availableGroupsRateRepoStub) GetByUserID(context.Context, int64) (map[int64]float64, error) {
	return r.rates, nil
}

type availableGroupsRepoStub struct {
	service.GroupRepository
	groups   []service.Group
	history  []service.GroupRateChange
	histErr  error
	gotSince time.Time
}

func (r *availableGroupsRepoStub) ListActive(context.Context) ([]service.Group, error) {
	return append([]service.Group(nil), r.groups...), nil
}

func (r *availableGroupsRepoStub) ListGroupRateChangesSince(_ context.Context, _ []int64, since time.Time) ([]service.GroupRateChange, error) {
	r.gotSince = since
	return r.history, r.histErr
}

// availableGroupsFixture: group 1 is old and was repriced 1h ago, group 2 is
// two hours old and never repriced, group 3 is old and untouched.
func availableGroupsFixture(now time.Time) (*availableGroupsRepoStub, time.Time) {
	newCreatedAt := now.Add(-2 * time.Hour)
	return &availableGroupsRepoStub{
		groups: []service.Group{
			{ID: 1, Name: "repriced", Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 0.08, CreatedAt: now.Add(-30 * 24 * time.Hour)},
			{ID: 2, Name: "fresh", Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 0.05, CreatedAt: newCreatedAt},
			{ID: 3, Name: "quiet", Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1, CreatedAt: now.Add(-30 * 24 * time.Hour)},
		},
		history: []service.GroupRateChange{
			{ID: 1, GroupID: 1, OldRate: 0.06, NewRate: 0.08, ChangedAt: now.Add(-time.Hour)},
		},
	}, newCreatedAt
}

func getAvailableGroupsPayload(t *testing.T, repo *availableGroupsRepoStub, rates map[int64]float64) []map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)

	var rateRepo service.UserGroupRateRepository
	if rates != nil {
		rateRepo = availableGroupsRateRepoStub{rates: rates}
	}
	svc := service.NewAPIKeyService(nil, availableGroupsUserRepoStub{}, repo, availableGroupsSubRepoStub{}, rateRepo, nil, nil)
	h := NewAPIKeyHandler(svc, nil)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 9})
		c.Next()
	})
	router.GET("/groups/available", h.GetAvailableGroups)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/groups/available", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Zero(t, body.Code)
	require.Len(t, body.Data, 3)
	return body.Data
}

func TestGetAvailableGroupsAddsRateChangeAndNewHints(t *testing.T) {
	repo, createdAt := availableGroupsFixture(time.Now())
	data := getAvailableGroupsPayload(t, repo, nil)

	require.WithinDuration(t, time.Now().Add(-service.GroupRateChangeWindow), repo.gotSince, 5*time.Second,
		"history is read for the 48h window")

	repriced := data[0]
	change, ok := repriced["recent_rate_change"].(map[string]any)
	require.True(t, ok, "repriced group carries recent_rate_change")
	require.Equal(t, "up", change["direction"])
	require.InDelta(t, 0.02, change["delta"], 1e-9)
	require.InDelta(t, 0.06, change["previous_rate"], 1e-9)
	require.Contains(t, change, "changed_at")
	require.NotContains(t, repriced, "is_new")

	fresh := data[1]
	require.Equal(t, true, fresh["is_new"])
	require.InDelta(t, 0.05, fresh["launch_rate"], 1e-9)
	launchedAtRaw, ok := fresh["launched_at"].(string)
	require.True(t, ok, "launched_at is a string timestamp")
	launchedAt, err := time.Parse(time.RFC3339Nano, launchedAtRaw)
	require.NoError(t, err)
	require.WithinDuration(t, createdAt, launchedAt, time.Second)
	require.NotContains(t, fresh, "recent_rate_change")

	quiet := data[2]
	for _, key := range []string{"recent_rate_change", "is_new", "launched_at", "launch_rate"} {
		require.NotContains(t, quiet, key)
	}
}

func TestGetAvailableGroupsHidesBaseRateHintsFromViewersWithAPersonalRate(t *testing.T) {
	repo, _ := availableGroupsFixture(time.Now())
	data := getAvailableGroupsPayload(t, repo, map[int64]float64{1: 0.05, 2: 0.02})

	require.NotContains(t, data[0], "recent_rate_change", "a fixed personal rate does not follow the base rate")
	require.Equal(t, true, data[1]["is_new"], "the group is still new for this viewer")
	require.NotContains(t, data[1], "launch_rate", "the base launch rate is not what this viewer pays")
	require.Contains(t, data[1], "launched_at")
}

func TestGetAvailableGroupsKeepsTheListWhenHistoryFails(t *testing.T) {
	repo, _ := availableGroupsFixture(time.Now())
	repo.histErr = errors.New("history unavailable")
	data := getAvailableGroupsPayload(t, repo, nil)

	require.NotContains(t, data[0], "recent_rate_change", "an unreadable history must not invent a change")
	require.Equal(t, true, data[1]["is_new"])
	require.NotContains(t, data[1], "launch_rate")
	require.Equal(t, "repriced", data[0]["name"], "the list itself is intact")
}

type subsiteAvailableGroupsUserStub struct {
	service.UserRepository
	user *service.User
}

func (r subsiteAvailableGroupsUserStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	cp := *r.user
	cp.ID = id
	return &cp, nil
}

type subsiteAvailableGroupsSubsiteRepoStub struct {
	service.SubsiteRepository
	subsite      *service.Subsite
	distGroups   []service.SubsiteDistributableGroup
	groupConfigs []service.SubsiteGroupConfig
	userRates    []service.SubsiteUserGroupRate
	subsiteID    int64
	rateHistory  []service.GroupRateChange
}

func (r *subsiteAvailableGroupsSubsiteRepoStub) GetUserSubsiteID(_ context.Context, _ int64) (*int64, error) {
	id := r.subsiteID
	return &id, nil
}

func (r *subsiteAvailableGroupsSubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if r.subsite != nil && r.subsite.ID == id {
		cp := *r.subsite
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *subsiteAvailableGroupsSubsiteRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteGroupConfig, error) {
	if subsiteID != r.subsiteID {
		return nil, nil
	}
	return append([]service.SubsiteGroupConfig(nil), r.groupConfigs...), nil
}

func (r *subsiteAvailableGroupsSubsiteRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteUserGroupRate, error) {
	if subsiteID != r.subsiteID {
		return nil, nil
	}
	return append([]service.SubsiteUserGroupRate(nil), r.userRates...), nil
}

func (r *subsiteAvailableGroupsSubsiteRepoStub) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *subsiteAvailableGroupsSubsiteRepoStub) ListSubsiteGroupRateChangesSince(_ context.Context, subsiteID int64, groupIDs []int64, since time.Time) ([]service.GroupRateChange, error) {
	if subsiteID != r.subsiteID {
		return nil, nil
	}
	allowed := make(map[int64]struct{}, len(groupIDs))
	for _, id := range groupIDs {
		allowed[id] = struct{}{}
	}
	var out []service.GroupRateChange
	for _, row := range r.rateHistory {
		if _, ok := allowed[row.GroupID]; ok && !row.ChangedAt.Before(since) {
			out = append(out, row)
		}
	}
	return out, nil
}

func TestGetAvailableGroupsReturnsTenantIsolatedSubsiteRateSignals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now()
	old := 30 * 24 * time.Hour
	subID := int64(55)
	userID := int64(505)

	groupRepo := &availableGroupsRepoStub{
		groups: []service.Group{
			{ID: 1, Name: "DistA", Platform: service.PlatformAnthropic, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0, SubsiteDistributable: true, CreatedAt: now.Add(-old)},
			{ID: 2, Name: "DistPersonalL2", Platform: service.PlatformAnthropic, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0, SubsiteDistributable: true, CreatedAt: now.Add(-old)},
			{ID: 101, Name: "SelfOp", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 0.9, SubsiteID: &subID, CreatedAt: now.Add(-old)},
		},
		history: []service.GroupRateChange{
			// Wholesale change on distributed group 1 must NEVER leak; self-op 101 change IS returned.
			{ID: 1, GroupID: 1, OldRate: 0.8, NewRate: 1.0, ChangedAt: now.Add(-time.Hour)},
			{ID: 2, GroupID: 101, OldRate: 1.2, NewRate: 0.9, ChangedAt: now.Add(-2 * time.Hour)},
		},
	}
	subRepo := &subsiteAvailableGroupsSubsiteRepoStub{
		subsiteID: subID,
		subsite:   &service.Subsite{ID: subID, OwnerUserID: 1, Status: service.SubsiteStatusActive},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 1, Name: "DistA", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 2, Name: "DistPersonalL2", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: []service.SubsiteGroupConfig{
			{SubsiteID: subID, GroupID: 1, Enabled: true, DisplayName: "Retail Claude", RateMultiplier: 1.8},
			{SubsiteID: subID, GroupID: 2, Enabled: true, DisplayName: "Retail VIP", RateMultiplier: 1.6},
		},
		userRates: []service.SubsiteUserGroupRate{
			{SubsiteID: subID, UserID: userID, GroupID: 2, RateMultiplier: 1.3},
		},
		rateHistory: []service.GroupRateChange{
			{ID: 10, GroupID: 1, OldRate: 1.5, NewRate: 1.8, ChangedAt: now.Add(-time.Hour)},
			{ID: 11, GroupID: 2, OldRate: 1.4, NewRate: 1.6, ChangedAt: now.Add(-time.Hour)},
		},
	}

	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	svc := service.NewAPIKeyService(
		nil,
		subsiteAvailableGroupsUserStub{user: &service.User{ID: userID, Status: service.StatusActive, SubsiteID: &subID}},
		groupRepo,
		availableGroupsSubRepoStub{},
		nil,
		nil,
		nil,
	)
	svc.SetSubsiteService(subSvc)
	h := NewAPIKeyHandler(svc, nil)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		ctx := service.WithSubsiteTenant(c.Request.Context(), &service.SubsiteTenant{
			ID:           subID,
			Status:       service.SubsiteStatusActive,
			Domain:       "sub.example.test",
			DomainStatus: service.SubsiteDomainStatusActive,
		})
		c.Request = c.Request.WithContext(ctx)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: userID})
		c.Next()
	})
	router.GET("/groups/available", h.GetAvailableGroups)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/groups/available", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Zero(t, body.Code)
	require.Len(t, body.Data, 3)

	byID := make(map[int64]map[string]any, len(body.Data))
	for _, item := range body.Data {
		idFloat, ok := item["id"].(float64)
		require.True(t, ok, "group item id must be a JSON number")
		byID[int64(idFloat)] = item
	}

	// Group 1 (distributed): shows subsite retail rate change 1.5 -> 1.8, never wholesale 0.8 -> 1.0.
	distChange, ok := byID[1]["recent_rate_change"].(map[string]any)
	require.True(t, ok, "distributed group must expose subsite retail recent_rate_change")
	require.Equal(t, "up", distChange["direction"])
	require.InDelta(t, 0.3, distChange["delta"], 1e-9)
	require.InDelta(t, 1.5, distChange["previous_rate"], 1e-9)

	// Group 2 (L2 personal override): hides base rate change.
	require.NotContains(t, byID[2], "recent_rate_change")

	// Group 101 (self-operated): shows self-operated rate change 1.2 -> 0.9.
	selfChange, ok := byID[101]["recent_rate_change"].(map[string]any)
	require.True(t, ok, "self-operated group must expose recent_rate_change")
	require.Equal(t, "down", selfChange["direction"])
	require.InDelta(t, 0.3, selfChange["delta"], 1e-9)
	require.InDelta(t, 1.2, selfChange["previous_rate"], 1e-9)

	// When subsite disables show_rate_change_hints, /groups/available omits recent_rate_change for all groups
	// and never leaks any show_rate_change_hints metadata key to end-users.
	hide := false
	subRepo.subsite.ShowRateChangeHints = &hide
	subSvc.InvalidateCaches(context.Background())

	recHidden := httptest.NewRecorder()
	router.ServeHTTP(recHidden, httptest.NewRequest(http.MethodGet, "/groups/available", nil))
	require.Equal(t, http.StatusOK, recHidden.Code)
	require.NotContains(t, recHidden.Body.String(), "show_rate_change_hints")

	var hiddenBody struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recHidden.Body.Bytes(), &hiddenBody))
	require.Len(t, hiddenBody.Data, 3)
	for _, item := range hiddenBody.Data {
		require.NotContains(t, item, "recent_rate_change")
	}
}
