//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type probePolicyAccountRepoStub struct {
	AccountRepository
	accounts map[int64]*Account
}

func (r *probePolicyAccountRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	if a, ok := r.accounts[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

type probePolicyGroupRepoStub struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *probePolicyGroupRepoStub) GetByID(_ context.Context, id int64) (*Group, error) {
	if g, ok := r.groups[id]; ok {
		cp := *g
		return &cp, nil
	}
	return nil, ErrGroupNotFound
}

type probePolicyPlanRepoStub struct {
	ScheduledTestPlanRepository
}

func (r *probePolicyPlanRepoStub) UpdateAfterRun(_ context.Context, _ int64, _ time.Time, _ time.Time) error {
	return nil
}

type probePolicyResultRepoStub struct {
	ScheduledTestResultRepository
	saved []*ScheduledTestResult
}

func (r *probePolicyResultRepoStub) Create(_ context.Context, result *ScheduledTestResult) (*ScheduledTestResult, error) {
	cp := *result
	cp.ID = int64(len(r.saved) + 1)
	r.saved = append(r.saved, &cp)
	return &cp, nil
}

func (r *probePolicyResultRepoStub) PruneOldResults(_ context.Context, _ int64, _ int) error {
	return nil
}

type probeCapturingHTTPUpstream struct {
	bodies []string
	resp   string
}

func (u *probeCapturingHTTPUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return nil, context.Canceled
}

func (u *probeCapturingHTTPUpstream) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	raw, _ := io.ReadAll(req.Body)
	u.bodies = append(u.bodies, string(raw))
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(u.resp)),
	}, nil
}

func TestAccountTestService_AppliesGroupReasoningEffortPolicy(t *testing.T) {
	prevAllowPrivate := accountTestAllowPrivateTargets.Load()
	SetAccountTestAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { SetAccountTestAllowPrivateTargetsForTest(prevAllowPrivate) })

	openAISSE := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\"}\n\n"
	chatSSE := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"
	claudeSSE := "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"ok\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n"

	t.Run("manual OpenAI Responses probe applies explicit group_id policy", func(t *testing.T) {
		acc := &Account{
			ID:       101,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-101",
				"base_url": "https://api.example.com",
			},
			Extra:    map[string]any{"openai_responses_supported": true},
			GroupIDs: []int64{10, 20},
		}
		accRepo := &probePolicyAccountRepoStub{accounts: map[int64]*Account{101: acc}}
		grpRepo := &probePolicyGroupRepoStub{
			groups: map[int64]*Group{
				20: {
					ID:                 20,
					Platform:           PlatformOpenAI,
					MaxReasoningEffort: "medium",
					ReasoningEffortMappings: []ReasoningEffortMapping{
						{From: "disabled", To: "high", MatchType: domain.ReasoningEffortMatchPrefix, Model: "gpt-5"},
					},
				},
			},
		}
		up := &probeCapturingHTTPUpstream{resp: openAISSE}
		svc := NewAccountTestService(accRepo, nil, nil, nil, nil, up, &config.Config{}, nil)
		svc.SetGroupRepository(grpRepo)

		gid := int64(20)
		c, _ := newTestContext()
		require.NoError(t, svc.TestAccountConnection(c, 101, "gpt-5.4", "", AccountTestModeDefault, AccountTestOptions{GroupID: &gid}))
		require.Len(t, up.bodies, 1)
		// disabled -> high capped by group max_reasoning_effort=medium.
		require.Equal(t, "medium", gjson.Get(up.bodies[0], "reasoning.effort").String())
	})

	t.Run("multi-group account without explicit group_id does not guess arbitrarily", func(t *testing.T) {
		acc := &Account{
			ID:       102,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-102",
				"base_url": "https://api.example.com",
			},
			Extra:    map[string]any{"openai_responses_supported": false},
			GroupIDs: []int64{10, 20},
		}
		accRepo := &probePolicyAccountRepoStub{accounts: map[int64]*Account{102: acc}}
		grpRepo := &probePolicyGroupRepoStub{
			groups: map[int64]*Group{
				10: {ID: 10, Platform: PlatformOpenAI, ReasoningEffortMappings: []ReasoningEffortMapping{{From: "none", To: "low"}}},
				20: {ID: 20, Platform: PlatformOpenAI, ReasoningEffortMappings: []ReasoningEffortMapping{{From: "none", To: "high"}}},
			},
		}
		up := &probeCapturingHTTPUpstream{resp: chatSSE}
		svc := NewAccountTestService(accRepo, nil, nil, nil, nil, up, &config.Config{}, nil)
		svc.SetGroupRepository(grpRepo)

		c, _ := newTestContext()
		require.NoError(t, svc.TestAccountConnection(c, 102, "glm-5.3", "", AccountTestModeDefault))
		require.Len(t, up.bodies, 1)
		require.False(t, gjson.Get(up.bodies[0], "reasoning_effort").Exists())
	})

	t.Run("single-group account uses primary group fallback automatically", func(t *testing.T) {
		acc := &Account{
			ID:       103,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-103",
				"base_url": "https://api.example.com",
			},
			GroupIDs: []int64{30},
		}
		accRepo := &probePolicyAccountRepoStub{accounts: map[int64]*Account{103: acc}}
		grpRepo := &probePolicyGroupRepoStub{
			groups: map[int64]*Group{
				30: {
					ID:       30,
					Platform: PlatformAnthropic,
					ReasoningEffortMappings: []ReasoningEffortMapping{
						{From: "disabled", To: "low"},
					},
				},
			},
		}
		up := &probeCapturingHTTPUpstream{resp: claudeSSE}
		svc := NewAccountTestService(accRepo, nil, nil, nil, nil, up, &config.Config{}, nil)
		svc.SetGroupRepository(grpRepo)

		c, _ := newTestContext()
		require.NoError(t, svc.TestAccountConnection(c, 103, "claude-opus-5-5", "", AccountTestModeDefault))
		require.Len(t, up.bodies, 1)
		require.Equal(t, "adaptive", gjson.Get(up.bodies[0], "thinking.type").String())
		require.Equal(t, "low", gjson.Get(up.bodies[0], "output_config.effort").String())
	})

	t.Run("subsite account fails closed on cross-tenant or main-site group_id", func(t *testing.T) {
		sub1 := int64(1)
		sub2 := int64(2)
		acc := &Account{
			ID:        104,
			SubsiteID: &sub1,
			Platform:  PlatformAnthropic,
			Type:      AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-104",
				"base_url": "https://api.example.com",
			},
		}
		accRepo := &probePolicyAccountRepoStub{accounts: map[int64]*Account{104: acc}}
		grpRepo := &probePolicyGroupRepoStub{
			groups: map[int64]*Group{
				40: {ID: 40, SubsiteID: nil, Platform: PlatformAnthropic, ReasoningEffortMappings: []ReasoningEffortMapping{{From: "disabled", To: "high"}}},
				41: {ID: 41, SubsiteID: &sub2, Platform: PlatformAnthropic, ReasoningEffortMappings: []ReasoningEffortMapping{{From: "disabled", To: "high"}}},
				42: {ID: 42, SubsiteID: &sub1, Platform: PlatformAnthropic, ReasoningEffortMappings: []ReasoningEffortMapping{{From: "disabled", To: "low"}}},
			},
		}
		up := &probeCapturingHTTPUpstream{resp: claudeSSE}
		svc := NewAccountTestService(accRepo, nil, nil, nil, nil, up, &config.Config{}, nil)
		svc.SetGroupRepository(grpRepo)

		for _, foreignID := range []int64{40, 41} {
			gid := foreignID
			c, _ := newTestContext()
			require.NoError(t, svc.TestAccountConnection(c, 104, "claude-opus-4-6", "", AccountTestModeDefault, AccountTestOptions{GroupID: &gid}))
		}
		require.Len(t, up.bodies, 2)
		require.False(t, gjson.Get(up.bodies[0], "thinking").Exists(), "main-site group policy must never apply to subsite account")
		require.False(t, gjson.Get(up.bodies[1], "thinking").Exists(), "other-subsite group policy must never apply to subsite account")

		ownedID := int64(42)
		c, _ := newTestContext()
		require.NoError(t, svc.TestAccountConnection(c, 104, "claude-opus-4-6", "", AccountTestModeDefault, AccountTestOptions{GroupID: &ownedID}))
		require.Len(t, up.bodies, 3)
		require.Equal(t, "enabled", gjson.Get(up.bodies[2], "thinking.type").String())
		require.Equal(t, int64(1024), gjson.Get(up.bodies[2], "thinking.budget_tokens").Int())
		require.Equal(t, int64(2048), gjson.Get(up.bodies[2], "max_tokens").Int())
		require.Equal(t, "low", gjson.Get(up.bodies[2], "output_config.effort").String())
	})

	t.Run("scheduled test runner passes plan group_id into background probe", func(t *testing.T) {
		acc := &Account{
			ID:       105,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-105",
				"base_url": "https://api.example.com",
			},
			Extra:    map[string]any{"openai_responses_supported": false},
			GroupIDs: []int64{50, 51},
		}
		accRepo := &probePolicyAccountRepoStub{accounts: map[int64]*Account{105: acc}}
		grpRepo := &probePolicyGroupRepoStub{
			groups: map[int64]*Group{
				51: {
					ID:       51,
					Platform: PlatformComposite,
					ReasoningEffortMappings: []ReasoningEffortMapping{
						{From: "none", To: "low", MatchType: domain.ReasoningEffortMatchExact, Model: "glm-5.3"},
					},
				},
			},
		}
		up := &probeCapturingHTTPUpstream{resp: chatSSE}
		testSvc := NewAccountTestService(accRepo, nil, nil, nil, nil, up, &config.Config{}, nil)
		testSvc.SetGroupRepository(grpRepo)

		planRepo := &probePolicyPlanRepoStub{}
		resultRepo := &probePolicyResultRepoStub{}
		schedSvc := NewScheduledTestService(planRepo, resultRepo)
		runner := NewScheduledTestRunnerService(planRepo, schedSvc, testSvc, nil, &config.Config{})

		gid := int64(51)
		plan := &ScheduledTestPlan{
			ID:             700,
			AccountID:      105,
			GroupID:        &gid,
			ModelID:        "glm-5.3",
			CronExpression: "*/5 * * * *",
			Enabled:        true,
			MaxResults:     10,
			UpdatedAt:      time.Now(),
		}
		runner.runOnePlan(context.Background(), plan)
		require.Len(t, up.bodies, 1)
		require.Equal(t, "low", gjson.Get(up.bodies[0], "reasoning_effort").String())
		require.Len(t, resultRepo.saved, 1)
		require.Equal(t, "success", resultRepo.saved[0].Status)
	})
}
