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

func TestProbePlanReasoningEffortProtocolPassthrough(t *testing.T) {
	t.Run("omits reasoning fields when reasoning_effort is empty across all protocols", func(t *testing.T) {
		for _, tc := range []struct {
			protocol string
			respBody string
		}{
			{protocol: "openai", respBody: `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"True"}]}]}`},
			{protocol: "chat", respBody: `{"choices":[{"message":{"content":"True"},"finish_reason":"stop"}]}`},
			{protocol: "anthropic", respBody: `{"stop_reason":"end_turn","content":[{"type":"text","text":"True"}]}`},
		} {
			t.Run(tc.protocol, func(t *testing.T) {
				var captured map[string]any
				runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
					require.NoError(t, json.NewDecoder(req.Body).Decode(&captured))
					return chanshuiTestResponse(200, tc.respBody), nil
				}))
				plan.ModelID = "claude-opus-5-6"
				plan.QualityConfig.Protocol = tc.protocol
				plan.QualityConfig.Probes[0] = TextProbe{ID: "p1", Prompt: "Return True", Expect: "True", Match: "equals", MaxOutputTokens: 16}
				runner.runOnePlan(context.Background(), plan)
				require.Len(t, results.results, 1)
				require.Equal(t, "audit_pass", results.results[0].Status)
				require.NotContains(t, captured, "reasoning")
				require.NotContains(t, captured, "reasoning_effort")
				require.NotContains(t, captured, "output_config")
				require.NotContains(t, captured, "thinking")
			})
		}
	})

	t.Run("openai responses sends reasoning.effort", func(t *testing.T) {
		var captured map[string]any
		runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
			require.Equal(t, "/v1/responses", req.URL.Path)
			require.NoError(t, json.NewDecoder(req.Body).Decode(&captured))
			return chanshuiTestResponse(200, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"True"}]}]}`), nil
		}))
		plan.ModelID = "gpt-6.3-astra"
		plan.QualityConfig.Protocol = "openai"
		plan.QualityConfig.Probes[0] = TextProbe{ID: "p1", Prompt: "Return True", Expect: "True", Match: "equals", MaxOutputTokens: 1024, ReasoningEffort: "medium"}
		runner.runOnePlan(context.Background(), plan)
		require.Equal(t, "audit_pass", results.results[0].Status)
		require.EqualValues(t, 1024, captured["max_output_tokens"])
		require.Equal(t, map[string]any{"effort": "medium"}, captured["reasoning"])
		require.NotContains(t, captured, "reasoning_effort")
	})

	t.Run("chat completions sends max_completion_tokens for OpenAI reasoning models and max_tokens for third-party models", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			model      string
			wantCapKey string
			omitCapKey string
			effort     string
		}{
			{name: "gpt-6.3-astra uses max_completion_tokens", model: "gpt-6.3-astra", wantCapKey: "max_completion_tokens", omitCapKey: "max_tokens", effort: "high"},
			{name: "o3-mini uses max_completion_tokens even without effort", model: "o3-mini", wantCapKey: "max_completion_tokens", omitCapKey: "max_tokens", effort: ""},
			{name: "openai/gpt-5.4 uses max_completion_tokens", model: "openai/gpt-5.4", wantCapKey: "max_completion_tokens", omitCapKey: "max_tokens", effort: "medium"},
			{name: "deepseek-reasoner keeps max_tokens", model: "deepseek-reasoner", wantCapKey: "max_tokens", omitCapKey: "max_completion_tokens", effort: "high"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var captured map[string]any
				runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
					require.Equal(t, "/v1/chat/completions", req.URL.Path)
					require.NoError(t, json.NewDecoder(req.Body).Decode(&captured))
					return chanshuiTestResponse(200, `{"choices":[{"message":{"content":"True"},"finish_reason":"stop"}]}`), nil
				}))
				plan.ModelID = tc.model
				plan.QualityConfig.Protocol = "chat"
				plan.QualityConfig.Probes[0] = TextProbe{ID: "p1", Prompt: "Return True", Expect: "True", Match: "equals", MaxOutputTokens: 2048, ReasoningEffort: tc.effort}
				runner.runOnePlan(context.Background(), plan)
				require.Equal(t, "audit_pass", results.results[0].Status)
				require.EqualValues(t, 2048, captured[tc.wantCapKey])
				require.NotContains(t, captured, tc.omitCapKey)
				if tc.effort != "" {
					require.Equal(t, tc.effort, captured["reasoning_effort"])
				} else {
					require.NotContains(t, captured, "reasoning_effort")
				}
				require.NotContains(t, captured, "reasoning")
			})
		}
	})

	t.Run("anthropic adaptive-only Claude 5.5/5.6 and Fable-5 never emit thinking.type=enabled or disabled", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			model      string
			effort     string
			maxTokens  int
			wantEffort string
			wantThink  map[string]any
		}{
			{
				name: "opus-5-6 medium uses adaptive", model: "claude-opus-5-6", effort: "medium", maxTokens: 512,
				wantEffort: "medium", wantThink: map[string]any{"type": "adaptive"},
			},
			{
				name: "sonnet-5-5 minimal clamps to low with adaptive", model: "claude-sonnet-5-5", effort: "minimal", maxTokens: 256,
				wantEffort: "low", wantThink: map[string]any{"type": "adaptive"},
			},
			{
				name: "fable-5-1 xhigh uses adaptive", model: "claude-fable-5-1", effort: "xhigh", maxTokens: 2048,
				wantEffort: "xhigh", wantThink: map[string]any{"type": "adaptive"},
			},
			{
				name: "opus-5-6 none omits thinking and output_config", model: "claude-opus-5-6", effort: "none", maxTokens: 64,
				wantEffort: "", wantThink: nil,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var captured map[string]any
				runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
					require.Equal(t, "/v1/messages", req.URL.Path)
					require.NoError(t, json.NewDecoder(req.Body).Decode(&captured))
					return chanshuiTestResponse(200, `{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"step 1"},{"type":"text","text":"True"}]}`), nil
				}))
				plan.ModelID = tc.model
				plan.QualityConfig.Protocol = "anthropic"
				plan.QualityConfig.Probes[0] = TextProbe{ID: "p1", Prompt: "Return True", Expect: "True", Match: "equals", MaxOutputTokens: tc.maxTokens, ReasoningEffort: tc.effort}
				runner.runOnePlan(context.Background(), plan)
				require.Equal(t, "audit_pass", results.results[0].Status)
				require.EqualValues(t, tc.maxTokens, captured["max_tokens"])
				if tc.wantEffort == "" {
					require.NotContains(t, captured, "output_config")
				} else {
					require.Equal(t, map[string]any{"effort": tc.wantEffort}, captured["output_config"])
				}
				if tc.wantThink == nil {
					require.NotContains(t, captured, "thinking")
				} else {
					require.Equal(t, tc.wantThink, captured["thinking"])
				}
			})
		}
	})

	t.Run("anthropic legacy Claude and non-Claude models preserve max_tokens and clamp safely", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			model      string
			effort     string
			maxTokens  int
			wantEffort string
			wantThink  map[string]any
		}{
			{
				name: "opus-4-6 xhigh clamps effort to high and budget below max_tokens", model: "claude-opus-4-6", effort: "xhigh", maxTokens: 2048,
				wantEffort: "high", wantThink: map[string]any{"type": "enabled", "budget_tokens": float64(1024)},
			},
			{
				name: "opus-4-5 max clamps to high and reserves 1024 output headroom", model: "claude-opus-4-5", effort: "max", maxTokens: 4096,
				wantEffort: "high", wantThink: map[string]any{"type": "enabled", "budget_tokens": float64(3072)},
			},
			{
				name: "opus-4-6 with small max_tokens omits enabled thinking instead of raising max_tokens", model: "claude-opus-4-6", effort: "medium", maxTokens: 512,
				wantEffort: "medium", wantThink: nil,
			},
			{
				name: "sonnet-4-5 omits unsupported output_config while enabling thinking", model: "claude-sonnet-4-5", effort: "high", maxTokens: 2048,
				wantEffort: "", wantThink: map[string]any{"type": "enabled", "budget_tokens": float64(1024)},
			},
			{
				name: "sonnet-4-5 none sends thinking.type=disabled without output_config", model: "claude-sonnet-4-5", effort: "none", maxTokens: 16,
				wantEffort: "", wantThink: map[string]any{"type": "disabled"},
			},
			{
				name: "non-claude anthropic protocol passes output_config and clamped enabled thinking", model: "deepseek-reasoner", effort: "high", maxTokens: 2048,
				wantEffort: "high", wantThink: map[string]any{"type": "enabled", "budget_tokens": float64(1024)},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var captured map[string]any
				runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(req *http.Request) (*http.Response, error) {
					require.NoError(t, json.NewDecoder(req.Body).Decode(&captured))
					return chanshuiTestResponse(200, `{"stop_reason":"end_turn","content":[{"type":"text","text":"True"}]}`), nil
				}))
				plan.ModelID = tc.model
				plan.QualityConfig.Protocol = "anthropic"
				plan.QualityConfig.Probes[0] = TextProbe{ID: "p1", Prompt: "Return True", Expect: "True", Match: "equals", MaxOutputTokens: tc.maxTokens, ReasoningEffort: tc.effort}
				runner.runOnePlan(context.Background(), plan)
				require.Equal(t, "audit_pass", results.results[0].Status)
				require.EqualValues(t, tc.maxTokens, captured["max_tokens"])
				if tc.wantEffort == "" {
					require.NotContains(t, captured, "output_config")
				} else {
					require.Equal(t, map[string]any{"effort": tc.wantEffort}, captured["output_config"])
				}
				if tc.wantThink == nil {
					require.NotContains(t, captured, "thinking")
				} else {
					require.Equal(t, tc.wantThink, captured["thinking"])
				}
			})
		}
	})

	t.Run("anthropic rejects explicit effort when neither output_config nor thinking budget can be applied", func(t *testing.T) {
		called := false
		runner, accounts, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
			called = true
			return chanshuiTestResponse(200, `{"stop_reason":"end_turn","content":[{"type":"text","text":"True"}]}`), nil
		}))
		plan.ModelID = "claude-sonnet-4-5"
		plan.QualityConfig.Protocol = "anthropic"
		plan.QualityConfig.Probes[0] = TextProbe{ID: "p1", Prompt: "Return True", Expect: "True", Match: "equals", MaxOutputTokens: 16, ReasoningEffort: "high"}
		require.ErrorContains(t, normalizeScheduledQualityProvider(plan), "requires max_output_tokens of at least 1025")
		runner.runOnePlan(context.Background(), plan)
		require.False(t, called, "incompatible effort + small max_output_tokens must fail before hitting upstream")
		require.Len(t, results.results, 1)
		require.Equal(t, "unknown", results.results[0].Status)
		require.Contains(t, results.results[0].ErrorMessage, "requires max_output_tokens of at least 1025")
		require.True(t, accounts.account.Schedulable)

		// Runtime guard also blocks mapped target models when protocol is auto-inferred from an Anthropic account.
		called = false
		runner2, accounts2, results2, plan2 := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
			called = true
			return chanshuiTestResponse(200, `{"stop_reason":"end_turn","content":[{"type":"text","text":"True"}]}`), nil
		}))
		accounts2.account.Platform = PlatformAnthropic
		accounts2.account.Credentials = map[string]any{"api_key": "test-key", "model_mapping": map[string]any{"custom-alias": "claude-sonnet-4-5"}}
		plan2.ModelID = "custom-alias"
		plan2.QualityConfig.Protocol = ""
		plan2.QualityConfig.Probes[0] = TextProbe{ID: "p1", Prompt: "Return True", Expect: "True", Match: "equals", MaxOutputTokens: 16, ReasoningEffort: "high"}
		runner2.runOnePlan(context.Background(), plan2)
		require.False(t, called)
		require.Len(t, results2.results, 1)
		require.Equal(t, "unknown", results2.results[0].Status)
		require.Contains(t, results2.results[0].ResponseText, "requires max_output_tokens of at least 1025")
	})
}

func TestProbeExtractTextHandlesReasoningAndThinkingBlocks(t *testing.T) {
	t.Run("anthropic skips thinking and redacted_thinking blocks", func(t *testing.T) {
		runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
			return chanshuiTestResponse(200, `{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"Maybe False","text":"Should ignore"},{"type":"redacted_thinking","data":"opaque"},{"type":"text","text":"True"}]}`), nil
		}))
		plan.QualityConfig.Protocol = "anthropic"
		runner.runOnePlan(context.Background(), plan)
		require.Equal(t, "audit_pass", results.results[0].Status)
		require.NotContains(t, results.results[0].ResponseText, "Maybe False")
		require.NotContains(t, results.results[0].ResponseText, "Should ignore")
	})

	t.Run("anthropic thinking-only or context-window-exceeded stays unknown", func(t *testing.T) {
		for _, body := range []string{
			`{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"Still thinking..."}]}`,
			`{"stop_reason":"max_tokens","content":[{"type":"thinking","thinking":"..."},{"type":"text","text":"True"}]}`,
			`{"stop_reason":"model_context_window_exceeded","content":[{"type":"text","text":"True"}]}`,
		} {
			runner, accounts, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
				return chanshuiTestResponse(200, body), nil
			}))
			plan.QualityConfig.Protocol = "anthropic"
			runner.runOnePlan(context.Background(), plan)
			require.Equal(t, "unknown", results.results[0].Status)
			require.True(t, accounts.account.Schedulable)
		}
	})

	t.Run("chat ignores reasoning_content and structured thinking parts", func(t *testing.T) {
		for _, body := range []string{
			`{"choices":[{"finish_reason":"stop","message":{"reasoning_content":"Could be False","content":"True"}}]}`,
			`{"choices":[{"finish_reason":"stop","message":{"content":[{"type":"thinking","text":"Could be False"},{"type":"reasoning_text","text":"Still thinking"},{"type":"text","thought":true,"text":"Internal"},{"type":"text","text":"True"}]}}]}`,
		} {
			runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
				return chanshuiTestResponse(200, body), nil
			}))
			plan.QualityConfig.Protocol = "chat"
			runner.runOnePlan(context.Background(), plan)
			require.Equal(t, "audit_pass", results.results[0].Status)
			require.NotContains(t, results.results[0].ResponseText, "Could be False")
			require.NotContains(t, results.results[0].ResponseText, "Internal")
		}
	})

	t.Run("responses extracts final answer with reasoning summary and rejects incomplete", func(t *testing.T) {
		runner, _, results, plan := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
			return chanshuiTestResponse(200, `{"status":"completed","incomplete_details":null,"output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"False?"}],"content":[{"type":"reasoning_text","text":"thinking"}]},{"type":"message","status":"completed","content":[{"type":"output_text","text":"True"}]}]}`), nil
		}))
		plan.QualityConfig.Protocol = "openai"
		runner.runOnePlan(context.Background(), plan)
		require.Equal(t, "audit_pass", results.results[0].Status)
		require.NotContains(t, results.results[0].ResponseText, "False?")

		runner2, accounts2, results2, plan2 := newProbeTestRunner(chanshuiTestTransport(func(*http.Request) (*http.Response, error) {
			return chanshuiTestResponse(200, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"reasoning","content":[{"type":"reasoning_text","text":"ran out of tokens"}]}]}`), nil
		}))
		plan2.QualityConfig.Protocol = "openai"
		runner2.runOnePlan(context.Background(), plan2)
		require.Equal(t, "unknown", results2.results[0].Status)
		require.True(t, accounts2.account.Schedulable)
	})
}
