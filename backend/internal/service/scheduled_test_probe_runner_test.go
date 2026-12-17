package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func newProbeTestRunner(transport chanshuiTestTransport) (*ScheduledTestRunnerService, *chanshuiStateAccountFake, *scheduledQualityResultRepo, *ScheduledTestPlan) {
	account := &Account{
		ID: 2, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "fixture-upstream-key", "base_url": "https://upstream.example/v1"},
	}
	results := &scheduledQualityResultRepo{}
	runner, baseAccounts, _ := scheduledQualityRunner(account, results)
	accounts := &chanshuiStateAccountFake{scheduledQualityAccountRepo: baseAccounts}
	runner.accountTestSvc.accountRepo = accounts
	runner.chanshuiClient = newCustomUsageClient()
	runner.chanshuiClient.Transport = transport
	plan := &ScheduledTestPlan{
		ID: 1, AccountID: 2, ModelID: "gpt-test", Enabled: true, MaxResults: 20, CronExpression: "*/5 * * * *",
		QualityCheckEnabled: true, QualityProvider: QualityProviderProbe,
		QualityConfig: ChanshuiConfig{Protocol: "chat", Timeout: 30, Probes: []TextProbe{
			{ID: "tibo", Prompt: "Do you know Tibo? Only return True or False.", Expect: "True", Match: "equals", MaxOutputTokens: 16},
		}},
	}
	return runner, accounts, results, plan
}

func TestProbePlanPassFailAndReport(t *testing.T) {
	t.Run("passing probe", func(t *testing.T) {
		calls := 0
		runner, accounts, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			require.Equal(t, "upstream.example", req.URL.Host)
			require.Equal(t, "/v1/chat/completions", req.URL.Path)
			require.Equal(t, "Bearer fixture-upstream-key", req.Header.Get("Authorization"))
			var body map[string]any
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			require.EqualValues(t, 16, body["max_tokens"])
			require.Equal(t, "gpt-test", body["model"])
			require.Equal(t, false, body["stream"])
			return chanshuiTestResponse(200, `{"choices":[{"message":{"content":" True. "}}]}`), nil
		}))
		runner.runOnePlan(context.Background(), plan)
		require.Equal(t, 1, calls)
		require.Len(t, results.results, 1)
		require.Equal(t, "audit_pass", results.results[0].Status)
		require.Contains(t, results.results[0].ResponseText, `"provider":"probe"`)
		require.Contains(t, results.results[0].ResponseText, `"score":100`)
		require.NotContains(t, results.results[0].ResponseText, "fixture-upstream-key")
		require.True(t, accounts.account.Schedulable)
		require.Zero(t, accounts.changes)
	})

	t.Run("failing critical probe pauses account", func(t *testing.T) {
		runner, accounts, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			return chanshuiTestResponse(200, `{"choices":[{"message":{"content":"False"}}]}`), nil
		}))
		runner.runOnePlan(context.Background(), plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "audit_fail", results.results[0].Status)
		require.Contains(t, results.results[0].ResponseText, `"score":0`)
		require.False(t, accounts.account.Schedulable)
		require.Equal(t, 1, accounts.changes)
		require.Contains(t, results.results[0].ResponseText, `"status":"fail"`)
		require.NotContains(t, results.results[0].ResponseText, "fixture-upstream-key")
	})

	t.Run("request error stays unknown and does not recover", func(t *testing.T) {
		account := &Account{ID: 2, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"api_key": "fixture-upstream-key", "base_url": "https://upstream.example/v1"}}
		results := &scheduledQualityResultRepo{}
		runner, baseAccounts, _ := scheduledQualityRunner(account, results)
		accounts := &chanshuiStateAccountFake{scheduledQualityAccountRepo: baseAccounts}
		runner.accountTestSvc.accountRepo = accounts
		runner.chanshuiClient = newCustomUsageClient()
		runner.chanshuiClient.Transport = chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
			return chanshuiTestResponse(503, `{"error":"busy"}`), nil
		})
		plan := &ScheduledTestPlan{ID: 1, AccountID: 2, ModelID: "gpt-test", Enabled: true, MaxResults: 20, CronExpression: "*/5 * * * *",
			QualityCheckEnabled: true, QualityProvider: QualityProviderProbe,
			QualityConfig: ChanshuiConfig{Protocol: "chat", Timeout: 30, Probes: []TextProbe{{Prompt: "Return True", Expect: "True"}}}}
		runner.runOnePlan(context.Background(), plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "unknown", results.results[0].Status)
		require.True(t, accounts.account.Schedulable)
		require.Zero(t, accounts.changes)
	})
}

func TestProbePlanMapsModelAndTreatsEmptyResponsesAsErrors(t *testing.T) {
	t.Run("model is mapped before probing", func(t *testing.T) {
		runner, accounts, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			var body map[string]any
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			require.Equal(t, "gpt-upstream", body["model"])
			return chanshuiTestResponse(200, `{"choices":[{"message":{"content":"True"},"finish_reason":"stop"}]}`), nil
		}))
		accounts.account.Credentials["model_mapping"] = map[string]any{"gpt-test": "gpt-upstream"}
		runner.runOnePlan(context.Background(), plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "audit_pass", results.results[0].Status)
	})

	t.Run("empty response stays unknown and does not pause", func(t *testing.T) {
		runner, accounts, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
			return chanshuiTestResponse(200, `{}`), nil
		}))
		runner.runOnePlan(context.Background(), plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "unknown", results.results[0].Status)
		require.True(t, accounts.account.Schedulable)
		require.Zero(t, accounts.changes)
	})

	t.Run("incomplete chat response stays unknown", func(t *testing.T) {
		for _, body := range []string{
			`{"choices":[{"message":{"content":""}}]}`,
			`{"choices":[{"message":{"content":"Tru"},"finish_reason":"length"}]}`,
		} {
			runner, accounts, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
				return chanshuiTestResponse(200, body), nil
			}))
			runner.runOnePlan(context.Background(), plan)
			require.Len(t, results.results, 1)
			require.Equal(t, "unknown", results.results[0].Status)
			require.True(t, accounts.account.Schedulable)
			require.Zero(t, accounts.changes)
		}
	})
}

type probeCtxCheckingResultRepo struct {
	*scheduledQualityResultRepo
	createCtxErr error
}

func (r *probeCtxCheckingResultRepo) Create(ctx context.Context, result *ScheduledTestResult) (*ScheduledTestResult, error) {
	r.createCtxErr = ctx.Err()
	return r.scheduledQualityResultRepo.Create(ctx, result)
}

func TestCompletePlanRunPersistsWithExpiredSchedulingContext(t *testing.T) {
	runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
		return chanshuiTestResponse(200, `{"choices":[{"message":{"content":"True"},"finish_reason":"stop"}]}`), nil
	}))
	checkRepo := &probeCtxCheckingResultRepo{scheduledQualityResultRepo: results}
	runner.scheduledSvc = NewScheduledTestService(runner.planRepo, checkRepo)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runner.completePlanRun(ctx, plan, &ScheduledTestResult{Status: "unknown", ErrorMessage: "timeout"})
	require.NoError(t, checkRepo.createCtxErr)
	require.Len(t, results.results, 1)
}

func TestProbePlanSupportsAnthropicAndResponsesProtocols(t *testing.T) {
	t.Run("anthropic protocol", func(t *testing.T) {
		runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, "/v1/messages", req.URL.Path)
			require.Equal(t, "fixture-upstream-key", req.Header.Get("x-api-key"))
			require.Equal(t, "2023-06-01", req.Header.Get("anthropic-version"))
			var body map[string]any
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			require.EqualValues(t, 16, body["max_tokens"])
			return chanshuiTestResponse(200, `{"content":[{"type":"text","text":"Tibo"}]}`), nil
		}))
		plan.QualityConfig.Protocol = "anthropic"
		plan.QualityConfig.Probes[0] = TextProbe{ID: "lead", Prompt: "Who led GPT-4o?", Expect: "tibo", Match: "contains", MaxOutputTokens: 16}
		runner.runOnePlan(context.Background(), plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "audit_pass", results.results[0].Status)
	})

	t.Run("responses protocol", func(t *testing.T) {
		runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, "/v1/responses", req.URL.Path)
			var body map[string]any
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			require.EqualValues(t, 16, body["max_output_tokens"])
			return chanshuiTestResponse(200, `{"output":[{"content":[{"type":"output_text","text":"Tibo"}]}]}`), nil
		}))
		plan.QualityConfig.Protocol = "openai"
		plan.QualityConfig.Probes[0] = TextProbe{ID: "lead", Prompt: "Who led GPT-4o?", Expect: "tibo", Match: "contains", MaxOutputTokens: 16}
		runner.runOnePlan(context.Background(), plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "audit_pass", results.results[0].Status)
	})

	t.Run("responses ignores reasoning text", func(t *testing.T) {
		runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, "/v1/responses", req.URL.Path)
			return chanshuiTestResponse(200, `{"status":"completed","output":[{"type":"reasoning","content":[{"type":"reasoning_text","text":"Let me think."}]},{"type":"message","content":[{"type":"output_text","text":"True"}]}]}`), nil
		}))
		plan.QualityConfig.Protocol = "openai"
		plan.QualityConfig.Probes[0] = TextProbe{ID: "tibo", Prompt: "Return True or False.", Expect: "True", Match: "equals", MaxOutputTokens: 16}
		runner.runOnePlan(context.Background(), plan)
		require.Len(t, results.results, 1)
		require.Equal(t, "audit_pass", results.results[0].Status)
		require.NotContains(t, results.results[0].ResponseText, "Let me think.")
	})
}

func TestProbePlanDoesNotLeakKeyInErrorReport(t *testing.T) {
	runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"fixture-upstream-key"}}]}`))}, nil
	}))
	plan.QualityConfig.Probes[0].Expect = "True"
	runner.runOnePlan(context.Background(), plan)
	require.Len(t, results.results, 1)
	require.Equal(t, "audit_fail", results.results[0].Status)
	require.NotContains(t, results.results[0].ResponseText, "fixture-upstream-key")
	require.Contains(t, results.results[0].ResponseText, "[REDACTED]")
}

func TestNormalizeScheduledQualityProviderAcceptsProbeAndKeepsLegacyBehavior(t *testing.T) {
	plan := &ScheduledTestPlan{
		ModelID: "gpt-test", QualityCheckEnabled: true, QualityProvider: " probe ",
		QualityConfig: ChanshuiConfig{Probes: []TextProbe{{Prompt: "Return True", Expect: "True"}}},
	}
	require.NoError(t, normalizeScheduledQualityProvider(plan))
	require.Equal(t, QualityProviderProbe, plan.QualityProvider)
	require.True(t, plan.QualityCheckEnabled)
	require.Equal(t, "probe_1", plan.QualityConfig.Probes[0].ID)

	// Turning quality checks off must not be blocked by an incomplete probe config.
	disabled := &ScheduledTestPlan{
		ModelID: "gpt-test", QualityCheckEnabled: false, QualityProvider: QualityProviderProbe,
		QualityConfig: ChanshuiConfig{Probes: []TextProbe{{Prompt: ""}}},
	}
	require.NoError(t, normalizeScheduledQualityProvider(disabled))
	require.Equal(t, QualityProviderProbe, disabled.QualityProvider)
	require.False(t, disabled.QualityCheckEnabled)
	disabled.QualityCheckEnabled = true
	require.Error(t, normalizeScheduledQualityProvider(disabled))

	legacy := &ScheduledTestPlan{ModelID: "gpt-test", QualityCheckEnabled: true, QualityProvider: QualityProviderPelican}
	require.NoError(t, normalizeScheduledQualityProvider(legacy))
	require.Equal(t, QualityProviderChanshui, legacy.QualityProvider)
	require.False(t, legacy.QualityCheckEnabled)
}

func TestProbePlanClearsStaleAuditStateOnCompletion(t *testing.T) {
	runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
		return chanshuiTestResponse(200, `{"choices":[{"message":{"content":"True"},"finish_reason":"stop"}]}`), nil
	}))
	repo := &chanshuiPlanRepoFake{allow: true, state: &ChanshuiAuditState{ID: "stale-audit", Status: "running"}}
	runner.planRepo = repo
	runner.scheduledSvc = NewScheduledTestService(repo, results)
	runner.runOnePlan(context.Background(), plan)
	require.Len(t, results.results, 1)
	require.Equal(t, "audit_pass", results.results[0].Status)
	require.Nil(t, repo.state)
}
