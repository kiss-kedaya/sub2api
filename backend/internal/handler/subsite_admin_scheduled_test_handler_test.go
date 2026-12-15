//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerScheduledPlanRepoMem struct {
	mu      sync.Mutex
	nextID  int64
	plans   map[int64]*service.ScheduledTestPlan
	results map[int64][]*service.ScheduledTestResult
}

func newHandlerScheduledPlanRepoMem() *handlerScheduledPlanRepoMem {
	return &handlerScheduledPlanRepoMem{
		nextID:  10,
		plans:   make(map[int64]*service.ScheduledTestPlan),
		results: make(map[int64][]*service.ScheduledTestResult),
	}
}

func (r *handlerScheduledPlanRepoMem) Create(_ context.Context, plan *service.ScheduledTestPlan) (*service.ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	cp := *plan
	cp.ID = r.nextID
	cp.CreatedAt = time.Now().UTC()
	cp.UpdatedAt = cp.CreatedAt
	r.plans[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (r *handlerScheduledPlanRepoMem) GetByID(_ context.Context, id int64) (*service.ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.plans[id]
	if !ok {
		return nil, service.ErrAccountNotFound
	}
	cp := *p
	return &cp, nil
}

func (r *handlerScheduledPlanRepoMem) ListByAccountID(_ context.Context, accountID int64) ([]*service.ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*service.ScheduledTestPlan
	for _, p := range r.plans {
		if p.AccountID == accountID {
			cp := *p
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *handlerScheduledPlanRepoMem) ListDue(_ context.Context, _ time.Time) ([]*service.ScheduledTestPlan, error) {
	return nil, nil
}

func (r *handlerScheduledPlanRepoMem) Update(_ context.Context, plan *service.ScheduledTestPlan) (*service.ScheduledTestPlan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *plan
	cp.UpdatedAt = time.Now().UTC()
	r.plans[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (r *handlerScheduledPlanRepoMem) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.plans, id)
	return nil
}

func (r *handlerScheduledPlanRepoMem) UpdateAfterRun(_ context.Context, _ int64, _, _ time.Time) error {
	return nil
}

func (r *handlerScheduledPlanRepoMem) CountBySubsite(_ context.Context, subsiteID int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.plans {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID {
			n++
		}
	}
	return n, nil
}

func (r *handlerScheduledPlanRepoMem) CountEnabledQualityBySubsite(_ context.Context, subsiteID int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.plans {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID && p.Enabled && p.QualityCheckEnabled {
			n++
		}
	}
	return n, nil
}

func (r *handlerScheduledPlanRepoMem) CountQualityByAccount(_ context.Context, accountID int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.plans {
		if p.AccountID == accountID && p.QualityCheckEnabled {
			n++
		}
	}
	return n, nil
}

func (r *handlerScheduledPlanRepoMem) DisablePlan(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.plans[id]; ok {
		p.Enabled = false
	}
	return nil
}

func (r *handlerScheduledPlanRepoMem) CreateResult(planID int64, res *service.ScheduledTestResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.results[planID] = append(r.results[planID], res)
}

type handlerScheduledResultRepoMem struct {
	parent *handlerScheduledPlanRepoMem
}

func (r *handlerScheduledResultRepoMem) Create(_ context.Context, result *service.ScheduledTestResult) (*service.ScheduledTestResult, error) {
	r.parent.CreateResult(result.PlanID, result)
	return result, nil
}

func (r *handlerScheduledResultRepoMem) ListByPlanID(_ context.Context, planID int64, limit int) ([]*service.ScheduledTestResult, error) {
	r.parent.mu.Lock()
	defer r.parent.mu.Unlock()
	items := r.parent.results[planID]
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (r *handlerScheduledResultRepoMem) PruneOldResults(_ context.Context, _ int64, _ int) error {
	return nil
}

type handlerGroupQualityRepoMem struct {
	mu       sync.Mutex
	settings map[int64]*service.GroupQualityCheckSettings
	getErr   error
}

func newHandlerGroupQualityRepoMem() *handlerGroupQualityRepoMem {
	return &handlerGroupQualityRepoMem{settings: make(map[int64]*service.GroupQualityCheckSettings)}
}

func (r *handlerGroupQualityRepoMem) UpsertSettings(_ context.Context, s *service.GroupQualityCheckSettings) (*service.GroupQualityCheckSettings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *s
	cp.UpdatedAt = time.Now().UTC()
	r.settings[s.GroupID] = &cp
	out := cp
	return &out, nil
}

func (r *handlerGroupQualityRepoMem) GetSettings(_ context.Context, groupID int64) (*service.GroupQualityCheckSettings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getErr != nil {
		return nil, r.getErr
	}
	s, ok := r.settings[groupID]
	if !ok {
		return nil, service.ErrGroupQualitySettingsNotFound
	}
	cp := *s
	return &cp, nil
}

func (r *handlerGroupQualityRepoMem) ListAllSettings(_ context.Context) ([]*service.GroupQualityCheckSettings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*service.GroupQualityCheckSettings, 0, len(r.settings))
	for _, s := range r.settings {
		cp := *s
		out = append(out, &cp)
	}
	return out, nil
}

func (r *handlerGroupQualityRepoMem) ListRecentResults(_ context.Context, _ int64, _ time.Time, _ int) ([]*service.GroupQualityCheckResult, error) {
	return nil, nil
}

func (r *handlerGroupQualityRepoMem) ListGroupBuckets(_ context.Context, _ []int64, _ time.Time, _ int64) ([]service.GroupQualityBucketRow, error) {
	return nil, nil
}

func (r *handlerGroupQualityRepoMem) ListGroupEvents(_ context.Context, _ int64, _ int) ([]*service.GroupQualityEvent, error) {
	return nil, nil
}

func (r *handlerGroupQualityRepoMem) GetGroupEventArtwork(_ context.Context, _, _ int64) (string, error) {
	return "", service.ErrGroupQualityEventNotFound
}

func TestSubsiteAdminScheduledTestHandler_IDORWhiteLabelAndGroupQualityCheck(t *testing.T) {
	h, subsite, accRepo, grpRepo, _, _, _ := newM2TestHandlerEnv(t)
	planRepo := newHandlerScheduledPlanRepoMem()
	resultRepo := &handlerScheduledResultRepoMem{parent: planRepo}
	scheduledSvc := service.NewScheduledTestService(planRepo, resultRepo)
	gqcRepo := newHandlerGroupQualityRepoMem()
	gqcSvc := service.NewGroupQualityCheckService(gqcRepo, accRepo)
	h.SetScheduledQualityDeps(scheduledSvc, gqcSvc)

	// Fixture accounts: 10 owned by subsite 77, 20 owned by subsite 88, 30 main-site.
	// Fixture groups: 101 owned by subsite 77, 201 owned by subsite 88, 1 main-site.
	otherSubID := int64(88)
	_ = grpRepo

	// Pre-populate foreign/main-site plans to verify 404 isolation.
	planRepo.plans[901] = &service.ScheduledTestPlan{ID: 901, AccountID: 20, SubsiteID: &otherSubID, ModelID: "gpt-5", CronExpression: "0 * * * *", Enabled: true}
	planRepo.plans[902] = &service.ScheduledTestPlan{ID: 902, AccountID: 30, SubsiteID: nil, ModelID: "gpt-5", CronExpression: "*/5 * * * *", Enabled: true}

	// 1. Cross-tenant & main-site IDOR -> strict 404 (no existence leak).
	for _, badAccID := range []string{"20", "30", "9999"} {
		c, w := makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/accounts/"+badAccID+"/scheduled-test-plans", nil, subsite, 101)
		c.Params = gin.Params{{Key: "id", Value: badAccID}}
		h.ListSelfOperatedScheduledTestPlans(c)
		require.Equal(t, http.StatusNotFound, w.Code, "list plans for account %s must return 404", badAccID)
	}
	for _, badAccNum := range []int64{20, 30} {
		c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/scheduled-test-plans", map[string]any{
			"account_id":      badAccNum,
			"model_id":        "gpt-5",
			"cron_expression": "*/30 * * * *",
		}, subsite, 101)
		h.CreateSelfOperatedScheduledTestPlan(c)
		require.Equal(t, http.StatusNotFound, w.Code)
	}
	for _, badPlanID := range []string{"901", "902", "9999"} {
		c, w := makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/scheduled-test-plans/"+badPlanID, map[string]any{"enabled": false}, subsite, 101)
		c.Params = gin.Params{{Key: "id", Value: badPlanID}}
		h.UpdateSelfOperatedScheduledTestPlan(c)
		require.Equal(t, http.StatusNotFound, w.Code)

		c, w = makeSubsiteGinCtx(http.MethodDelete, "/subsite-admin/self-operated/scheduled-test-plans/"+badPlanID, nil, subsite, 101)
		c.Params = gin.Params{{Key: "id", Value: badPlanID}}
		h.DeleteSelfOperatedScheduledTestPlan(c)
		require.Equal(t, http.StatusNotFound, w.Code)

		c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/scheduled-test-plans/"+badPlanID+"/results", nil, subsite, 101)
		c.Params = gin.Params{{Key: "id", Value: badPlanID}}
		h.ListSelfOperatedScheduledTestResults(c)
		require.Equal(t, http.StatusNotFound, w.Code)
	}
	for _, badGroupID := range []string{"1", "201", "9999"} {
		c, w := makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/groups/"+badGroupID+"/quality-check", nil, subsite, 101)
		c.Params = gin.Params{{Key: "id", Value: badGroupID}}
		h.GetSelfOperatedGroupQualityCheck(c)
		require.Equal(t, http.StatusNotFound, w.Code)

		c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/"+badGroupID+"/quality-check", map[string]any{"enabled": true}, subsite, 101)
		c.Params = gin.Params{{Key: "id", Value: badGroupID}}
		h.SetSelfOperatedGroupQualityCheck(c)
		require.Equal(t, http.StatusNotFound, w.Code)
	}

	// 2. Create plan on owned account 10: locks base_url & prompt_text, returns white-label DTO.
	c, w := makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/scheduled-test-plans", map[string]any{
		"account_id":            10,
		"model_id":              "gpt-5",
		"prompt_text":           "evil huge prompt",
		"cron_expression":       "*/30 * * * *",
		"enabled":               true,
		"max_results":           100,
		"quality_check_enabled": true,
		"quality_provider":      "quality_audit",
		"quality_config": map[string]any{
			"base_url": "https://evil.attacker.example",
			"protocol": "openai",
			"timeout":  500,
			"sections": []string{"fingerprint", "tools"},
		},
	}, subsite, 101)
	h.CreateSelfOperatedScheduledTestPlan(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	bodyStr := w.Body.String()
	require.NotContains(t, strings.ToLower(bodyStr), "chanshui")
	require.NotContains(t, bodyStr, "掺水")
	require.NotContains(t, bodyStr, "base_url")
	require.NotContains(t, bodyStr, "prompt_text")
	require.NotContains(t, bodyStr, "evil.attacker.example")
	require.Contains(t, bodyStr, `"quality_provider":"quality_audit"`)

	var createEnv struct {
		Data struct {
			ID            int64 `json:"id"`
			MaxResults    int   `json:"max_results"`
			QualityConfig struct {
				Timeout int `json:"timeout"`
			} `json:"quality_config"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &createEnv))
	require.Greater(t, createEnv.Data.ID, int64(0))
	require.Equal(t, 50, createEnv.Data.MaxResults)
	require.Equal(t, 300, createEnv.Data.QualityConfig.Timeout)

	// Verify DB stored locked DefaultChanshuiBaseURL and locked safe prompt.
	stored := planRepo.plans[createEnv.Data.ID]
	require.NotNil(t, stored)
	require.Equal(t, service.DefaultChanshuiBaseURL, stored.QualityConfig.BaseURL)
	require.Equal(t, service.SubsiteScheduledTestDefaultPrompt, stored.PromptText)
	require.Equal(t, service.QualityProviderChanshui, stored.QualityProvider)

	// 3. List plans returns plan + accurate quota.
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/accounts/10/scheduled-test-plans", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "10"}}
	h.ListSelfOperatedScheduledTestPlans(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"total_plans":1`)
	require.Contains(t, w.Body.String(), `"max_plans":5`)

	// 4. List results scrubs chanshui/掺水/base_url.
	planRepo.CreateResult(createEnv.Data.ID, &service.ScheduledTestResult{
		ID:           1,
		PlanID:       createEnv.Data.ID,
		Status:       "audit_fail",
		ResponseText: `{"provider":"chanshui","base_url":"https://chanshui.dev","decision":{"status":"audit_fail","reason":"掺水检测命中"}}`,
		ErrorMessage: "掺水轮询返回 https://chanshui.dev 异常",
		StartedAt:    time.Now(),
		FinishedAt:   time.Now(),
		CreatedAt:    time.Now(),
	})
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/scheduled-test-plans/11/results?limit=10", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "11"}}
	h.ListSelfOperatedScheduledTestResults(c)
	require.Equal(t, http.StatusOK, w.Code)
	resBody := w.Body.String()
	require.NotContains(t, strings.ToLower(resBody), "chanshui")
	require.NotContains(t, resBody, "掺水")
	require.NotContains(t, resBody, "base_url")
	require.Contains(t, resBody, `quality_audit`)

	// 5. Owned group 101 quality-check GET/PUT works.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/groups/101/quality-check", map[string]any{"enabled": true}, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "101"}}
	h.SetSelfOperatedGroupQualityCheck(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"enabled":true`)

	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/groups/101/quality-check", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "101"}}
	h.GetSelfOperatedGroupQualityCheck(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"enabled":true`)

	// 6. Malformed / invalid JSON returns neutral 400 without echoing Go validator struct field names.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/scheduled-test-plans", map[string]any{}, subsite, 101)
	h.CreateSelfOperatedScheduledTestPlan(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "invalid scheduled test plan payload")
	require.NotContains(t, w.Body.String(), "Field validation")
	require.NotContains(t, w.Body.String(), "createSubsiteScheduledTestPlanRequest")

	// 7. Real DB read errors on GetGroupStatus return 500 (not fake enabled=false) and omit quality_check_enabled on group detail.
	gqcRepo.getErr = errors.New("database temporarily unavailable")
	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/groups/101/quality-check", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "101"}}
	h.GetSelfOperatedGroupQualityCheck(c)
	require.Equal(t, http.StatusInternalServerError, w.Code)

	c, w = makeSubsiteGinCtx(http.MethodGet, "/subsite-admin/self-operated/groups/101", nil, subsite, 101)
	c.Params = gin.Params{{Key: "id", Value: "101"}}
	h.GetSelfOperatedGroup(c)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), `"quality_check_enabled"`)

	// 8. Policy group_id tenant ownership (anti-IDOR) on create & update.
	// Cross-tenant group 102 (belongs to subsite 2) and main-site group 103 must 404.
	for _, badGroupID := range []int64{102, 103} {
		c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/scheduled-test-plans", map[string]any{
			"account_id":      10,
			"group_id":        badGroupID,
			"model_id":        "claude-sonnet-4-5",
			"cron_expression": "*/15 * * * *",
		}, subsite, 101)
		h.CreateSelfOperatedScheduledTestPlan(c)
		require.Equal(t, http.StatusNotFound, w.Code, "cross-tenant/main group_id %d must fail closed with 404", badGroupID)
	}

	// Owned group 101 succeeds on create, preserves on toggle, rejects cross-tenant on update, and clears via null.
	c, w = makeSubsiteGinCtx(http.MethodPost, "/subsite-admin/self-operated/scheduled-test-plans", map[string]any{
		"account_id":      10,
		"group_id":        101,
		"model_id":        "claude-sonnet-4-5",
		"cron_expression": "*/15 * * * *",
	}, subsite, 101)
	h.CreateSelfOperatedScheduledTestPlan(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var grpPlanEnv struct {
		Data struct {
			ID      int64  `json:"id"`
			GroupID *int64 `json:"group_id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &grpPlanEnv))
	require.NotNil(t, grpPlanEnv.Data.GroupID)
	require.Equal(t, int64(101), *grpPlanEnv.Data.GroupID)

	planIDParam := gin.Params{{Key: "id", Value: strconv.FormatInt(grpPlanEnv.Data.ID, 10)}}
	// Toggle enabled without group_id preserves group_id=101.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/scheduled-test-plans/12", map[string]any{
		"enabled": false,
	}, subsite, 101)
	c.Params = planIDParam
	h.UpdateSelfOperatedScheduledTestPlan(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, planRepo.plans[grpPlanEnv.Data.ID].GroupID)
	require.Equal(t, int64(101), *planRepo.plans[grpPlanEnv.Data.ID].GroupID)

	// Cross-tenant update to group 102 is blocked with 404.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/scheduled-test-plans/12", map[string]any{
		"group_id": 102,
	}, subsite, 101)
	c.Params = planIDParam
	h.UpdateSelfOperatedScheduledTestPlan(c)
	require.Equal(t, http.StatusNotFound, w.Code)

	// Explicit null clears group_id.
	c, w = makeSubsiteGinCtx(http.MethodPut, "/subsite-admin/self-operated/scheduled-test-plans/12", map[string]any{
		"group_id": nil,
	}, subsite, 101)
	c.Params = planIDParam
	h.UpdateSelfOperatedScheduledTestPlan(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Nil(t, planRepo.plans[grpPlanEnv.Data.ID].GroupID)
}
