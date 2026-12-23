package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type scheduledUpdatePlans struct {
	service.ScheduledTestPlanRepository
	plan *service.ScheduledTestPlan
}

func (r *scheduledUpdatePlans) GetByID(context.Context, int64) (*service.ScheduledTestPlan, error) {
	copy := *r.plan
	return &copy, nil
}

func (r *scheduledUpdatePlans) Update(_ context.Context, plan *service.ScheduledTestPlan) (*service.ScheduledTestPlan, error) {
	r.plan = plan
	return plan, nil
}

type scheduledUpdateAdmin struct {
	service.AdminService
	groups map[int64]*service.Group
}

func (scheduledUpdateAdmin) GetAccount(context.Context, int64) (*service.Account, error) {
	owner := int64(7)
	return &service.Account{ID: 22, CreatedBy: &owner}, nil
}

func (a scheduledUpdateAdmin) GetGroup(_ context.Context, id int64) (*service.Group, error) {
	if g, ok := a.groups[id]; ok {
		return g, nil
	}
	return nil, service.ErrGroupNotFound
}

func (r *scheduledUpdatePlans) Create(_ context.Context, plan *service.ScheduledTestPlan) (*service.ScheduledTestPlan, error) {
	cp := *plan
	cp.ID = 99
	r.plan = &cp
	return &cp, nil
}

func TestScheduledTestGroupIDContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	gid := int64(42)
	plans := &scheduledUpdatePlans{plan: &service.ScheduledTestPlan{
		ID: 1, AccountID: 22, GroupID: &gid, ModelID: "model-a", PromptText: "custom", CronExpression: "0 * * * *", MaxResults: 20,
	}}
	adminStub := scheduledUpdateAdmin{
		groups: map[int64]*service.Group{
			42: {ID: 42, Name: "G42", Platform: service.PlatformOpenAI},
			77: {ID: 77, Name: "G77", Platform: service.PlatformAnthropic},
		},
	}
	h := NewScheduledTestHandler(service.NewScheduledTestService(plans, nil), adminStub)

	newRouter := func() *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
			c.Next()
		})
		r.POST("/plans", h.Create)
		r.PUT("/plans/:id", h.Update)
		return r
	}

	// Omitting group_id on update preserves existing binding.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/plans/1", strings.NewReader(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	newRouter().ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, plans.plan.GroupID)
	require.Equal(t, int64(42), *plans.plan.GroupID)

	// Updating group_id to valid group 77 succeeds.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/plans/1", strings.NewReader(`{"group_id":77}`))
	req.Header.Set("Content-Type", "application/json")
	newRouter().ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, plans.plan.GroupID)
	require.Equal(t, int64(77), *plans.plan.GroupID)

	// Explicit null clears group_id.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/plans/1", strings.NewReader(`{"group_id":null}`))
	req.Header.Set("Content-Type", "application/json")
	newRouter().ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Nil(t, plans.plan.GroupID)

	// Non-existent group_id fails with 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/plans", strings.NewReader(`{"account_id":22,"group_id":999,"model_id":"gpt-5.4","cron_expression":"*/5 * * * *"}`))
	req.Header.Set("Content-Type", "application/json")
	newRouter().ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// Valid group_id on Create persists cleanly.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/plans", strings.NewReader(`{"account_id":22,"group_id":42,"model_id":"gpt-5.4","cron_expression":"*/5 * * * *"}`))
	req.Header.Set("Content-Type", "application/json")
	newRouter().ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, plans.plan.GroupID)
	require.Equal(t, int64(42), *plans.plan.GroupID)
}

func TestScheduledTestUpdateDistinguishesMissingAndExplicitZeroValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	plans := &scheduledUpdatePlans{plan: &service.ScheduledTestPlan{
		ID: 1, AccountID: 22, ModelID: "model-a", PromptText: "custom", CronExpression: "0 * * * *", MaxResults: 20,
	}}
	h := NewScheduledTestHandler(service.NewScheduledTestService(plans, nil), scheduledUpdateAdmin{})

	for _, tc := range []struct {
		name, body           string
		wantPrompt, wantCron string
		wantMax              int
	}{
		{name: "missing fields preserve", body: `{}`, wantPrompt: "custom", wantCron: "0 * * * *", wantMax: 20},
		{name: "explicit defaults normalize", body: `{"prompt_text":"","cron_expression":"","max_results":0}`, wantPrompt: service.DefaultScheduledTestPrompt, wantCron: service.DefaultScheduledTestCron, wantMax: 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
				c.Next()
			})
			r.PUT("/plans/:id", h.Update)
			req := httptest.NewRequest(http.MethodPut, "/plans/1", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, tc.wantPrompt, plans.plan.PromptText)
			require.Equal(t, tc.wantCron, plans.plan.CronExpression)
			require.Equal(t, tc.wantMax, plans.plan.MaxResults)
		})
	}
}

func TestScheduledTestUpdateAllowsDisabledIncompleteProbeConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	plans := &scheduledUpdatePlans{plan: &service.ScheduledTestPlan{
		ID: 1, AccountID: 22, ModelID: "gpt-test", PromptText: "p", CronExpression: "*/5 * * * *", MaxResults: 20,
		QualityCheckEnabled: true, QualityProvider: service.QualityProviderChanshui,
	}}
	h := NewScheduledTestHandler(service.NewScheduledTestService(plans, nil), scheduledUpdateAdmin{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		c.Next()
	})
	router.PUT("/plans/:id", h.Update)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/plans/1", strings.NewReader(`{"quality_check_enabled":false,"quality_provider":"probe","quality_config":{"probes":[{"prompt":""}]}}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.False(t, plans.plan.QualityCheckEnabled)
	require.Equal(t, service.QualityProviderProbe, plans.plan.QualityProvider)
}

func TestScheduledTestProbeReasoningEffortAndOutputTokenLimitsContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	plans := &scheduledUpdatePlans{plan: &service.ScheduledTestPlan{
		ID: 1, AccountID: 22, ModelID: "gpt-6.3-astra", PromptText: "p", CronExpression: "*/5 * * * *", MaxResults: 20,
	}}
	h := NewScheduledTestHandler(service.NewScheduledTestService(plans, nil), scheduledUpdateAdmin{})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		c.Next()
	})
	router.POST("/plans", h.Create)
	router.PUT("/plans/:id", h.Update)

	// Create with relaxed max_output_tokens (4096) and canonicalized reasoning_effort succeeds.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/plans", strings.NewReader(`{
		"account_id": 22,
		"model_id": "gpt-6.3-astra",
		"cron_expression": "*/5 * * * *",
		"quality_check_enabled": true,
		"quality_provider": "probe",
		"quality_config": {
			"protocol": "openai",
			"timeout": 30,
			"probes": [{"prompt": "Return True", "expect": "True", "match": "equals", "max_output_tokens": 4096, "reasoning_effort": " X-HIGH "}]
		}
	}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, plans.plan.QualityConfig.Probes, 1)
	require.Equal(t, 4096, plans.plan.QualityConfig.Probes[0].MaxOutputTokens)
	require.Equal(t, "xhigh", plans.plan.QualityConfig.Probes[0].ReasoningEffort)

	// Update clearing reasoning_effort and omitting max_output_tokens restores defaults (empty effort, 16 tokens).
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/plans/1", strings.NewReader(`{
		"quality_check_enabled": true,
		"quality_provider": "probe",
		"quality_config": {
			"protocol": "openai",
			"timeout": 30,
			"probes": [{"prompt": "Return True", "expect": "True", "match": "equals", "reasoning_effort": ""}]
		}
	}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 16, plans.plan.QualityConfig.Probes[0].MaxOutputTokens)
	require.Empty(t, plans.plan.QualityConfig.Probes[0].ReasoningEffort)

	// Out-of-range max_output_tokens (4097) is rejected with 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/plans", strings.NewReader(`{
		"account_id": 22,
		"model_id": "gpt-6.3-astra",
		"cron_expression": "*/5 * * * *",
		"quality_check_enabled": true,
		"quality_provider": "probe",
		"quality_config": {
			"protocol": "openai",
			"timeout": 30,
			"probes": [{"prompt": "Return True", "expect": "True", "max_output_tokens": 4097}]
		}
	}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "4096")

	// Invalid reasoning_effort is rejected with 400.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/plans/1", strings.NewReader(`{
		"quality_check_enabled": true,
		"quality_provider": "probe",
		"quality_config": {
			"protocol": "openai",
			"timeout": 30,
			"probes": [{"prompt": "Return True", "expect": "True", "reasoning_effort": "ultra"}]
		}
	}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}
