//go:build unit

package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIResponsesUsageReportsConfigurationUpdateEffort(t *testing.T) {
	for _, tc := range []struct {
		name, model, pinned, rawInputEffort, requested, ceiling, wireEffort, forwarded string
	}{
		{"current turn", "gpt-6.1-sol", "medium", "high", "high", "", "high", "high"},
		{"Astra Max", "gpt-6.3-astra", "xhigh", "max", "max", "", "max", "max"},
		{"Astra capped", "gpt-6.3-astra", "low", "max", "max", "high", "high", "high"},
		{"Astra persistent unbounded", "gpt-6.3-astra", "low", "disabled", "persistent", "", "disabled", "persistent"},
		{"Astra persistent capped", "gpt-6.3-astra", "low", "disabled", "persistent", "high", "high", "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const input = `[{"role":"user","content":"hello"},{"type":"configuration_update","reasoning":{"effort":%q}}]`
			body := fmt.Sprintf(`{"model":%q,"input":%s,"reasoning":{"effort":%q}}`, tc.model, fmt.Sprintf(input, tc.rawInputEffort), tc.pinned)
			wire, usage := captureResponsesEffortUsage(t, tc.model, body, tc.ceiling, nil)
			require.Equal(t, tc.pinned, gjson.GetBytes(wire, "reasoning.effort").String())
			require.JSONEq(t, fmt.Sprintf(input, tc.wireEffort), gjson.GetBytes(wire, "input").Raw)
			require.NotNil(t, usage.RequestedReasoningEffort)
			require.Equal(t, tc.requested, *usage.RequestedReasoningEffort)
			require.NotNil(t, usage.ReasoningEffort)
			require.Equal(t, tc.forwarded, *usage.ReasoningEffort)
			user := dto.UsageLogFromService(usage)
			admin := dto.UsageLogFromServiceAdmin(usage)
			require.NotNil(t, user.ReasoningEffort)
			require.Equal(t, tc.requested, *user.ReasoningEffort)
			require.NotNil(t, admin.ReasoningEffort)
			require.Equal(t, tc.requested, *admin.ReasoningEffort)
			if tc.ceiling == "" {
				require.Nil(t, admin.UpstreamReasoningEffort)
			} else {
				require.NotNil(t, admin.UpstreamReasoningEffort)
				require.Equal(t, tc.forwarded, *admin.UpstreamReasoningEffort)
			}
		})
	}
}

func TestOpenAIResponsesUsageReportsPersistentModesAndAliases(t *testing.T) {
	for _, tc := range []struct {
		name           string
		upstreamModel  string
		body           string
		ceiling        string
		modelMapping   map[string]any
		wantRequested  string
		wantForwarded  string
		wantAdminArrow string
	}{
		{
			name:          "codex cli top-level disabled unbounded",
			upstreamModel: "gpt-6.3-astra",
			body:          `{"model":"gpt-6.3-astra","input":"hello","reasoning":{"effort":"disabled"}}`,
			wantRequested: "persistent",
			wantForwarded: "persistent",
		},
		{
			name:           "codex cli top-level disabled downgraded",
			upstreamModel:  "gpt-6.3-astra",
			body:           `{"model":"gpt-6.3-astra","input":"hello","reasoning":{"effort":"disabled"}}`,
			ceiling:        "high",
			wantRequested:  "persistent",
			wantForwarded:  "high",
			wantAdminArrow: "high",
		},
		{
			name:          "public responses experimental.persistent unbounded",
			upstreamModel: "gpt-6.3-astra",
			body:          `{"model":"gpt-6.3-astra","input":"hello","tools":[{"type":"clock"}],"reasoning":{"summary":"auto","experimental":{"persistent":{"deadline":"24h"}}}}`,
			wantRequested: "persistent",
			wantForwarded: "persistent",
		},
		{
			name:           "public responses experimental.persistent downgraded",
			upstreamModel:  "gpt-6.3-astra",
			body:           `{"model":"gpt-6.3-astra","input":"hello","tools":[{"type":"clock"}],"reasoning":{"summary":"auto","experimental":{"persistent":{"deadline":"24h"}}}}`,
			ceiling:        "max",
			wantRequested:  "persistent",
			wantForwarded:  "max",
			wantAdminArrow: "max",
		},
		{
			name:           "aliased model mapped to gpt-6.3-astra downgraded",
			upstreamModel:  "gpt-6.3-astra",
			body:           `{"model":"public","input":"hello","reasoning":{"effort":"disabled"}}`,
			ceiling:        "high",
			modelMapping:   map[string]any{"public": "gpt-6.3-astra"},
			wantRequested:  "persistent",
			wantForwarded:  "high",
			wantAdminArrow: "high",
		},
		{
			name:           "aliased experimental.persistent mapped to gpt-6.3-astra downgraded",
			upstreamModel:  "gpt-6.3-astra",
			body:           `{"model":"public","input":"hello","tools":[{"type":"clock"}],"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`,
			ceiling:        "high",
			modelMapping:   map[string]any{"public": "gpt-6.3-astra"},
			wantRequested:  "persistent",
			wantForwarded:  "high",
			wantAdminArrow: "high",
		},
		{
			name:           "aliased experimental.persistent with low effort mapped to gpt-6.3-astra downgraded",
			upstreamModel:  "gpt-6.3-astra",
			body:           `{"model":"public","input":"hello","tools":[{"type":"clock"}],"reasoning":{"effort":"low","experimental":{"persistent":{"deadline":"24h"}}}}`,
			ceiling:        "high",
			modelMapping:   map[string]any{"public": "gpt-6.3-astra"},
			wantRequested:  "persistent",
			wantForwarded:  "high",
			wantAdminArrow: "high",
		},
		{
			name:          "aliased experimental.persistent with low effort mapped to non-gpt63 keeps low",
			upstreamModel: "gpt-6.2-astra",
			body:          `{"model":"public","input":"hello","reasoning":{"effort":"low","experimental":{"persistent":{"deadline":"24h"}}}}`,
			ceiling:       "high",
			modelMapping:  map[string]any{"public": "gpt-6.2-astra"},
			wantRequested: "low",
			wantForwarded: "low",
		},
		{
			name:          "aliased model mapped to non-gpt63 ignores disabled",
			upstreamModel: "gpt-6.2-astra",
			body:          `{"model":"public","input":"hello","reasoning":{"effort":"disabled"}}`,
			ceiling:       "high",
			modelMapping:  map[string]any{"public": "gpt-6.2-astra"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, usage := captureResponsesEffortUsage(t, tc.upstreamModel, tc.body, tc.ceiling, tc.modelMapping)
			user := dto.UsageLogFromService(usage)
			admin := dto.UsageLogFromServiceAdmin(usage)
			if tc.wantRequested == "" {
				require.Nil(t, usage.RequestedReasoningEffort)
				require.Nil(t, usage.ReasoningEffort)
				require.Nil(t, user.ReasoningEffort)
				require.Nil(t, admin.ReasoningEffort)
				require.Nil(t, admin.UpstreamReasoningEffort)
				return
			}
			require.NotNil(t, usage.RequestedReasoningEffort)
			require.Equal(t, tc.wantRequested, *usage.RequestedReasoningEffort)
			require.NotNil(t, usage.ReasoningEffort)
			require.Equal(t, tc.wantForwarded, *usage.ReasoningEffort)
			require.NotNil(t, user.ReasoningEffort)
			require.Equal(t, tc.wantRequested, *user.ReasoningEffort)
			require.NotNil(t, admin.ReasoningEffort)
			require.Equal(t, tc.wantRequested, *admin.ReasoningEffort)
			if tc.wantAdminArrow == "" {
				require.Nil(t, admin.UpstreamReasoningEffort)
			} else {
				require.NotNil(t, admin.UpstreamReasoningEffort)
				require.Equal(t, tc.wantAdminArrow, *admin.UpstreamReasoningEffort)
			}
		})
	}
}

func captureResponsesEffortUsage(t *testing.T, model, body, ceiling string, modelMapping map[string]any) ([]byte, *service.UsageLog) {
	t.Helper()
	upstream := newAstraProCapturedUpstream(&http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"id":"resp_effort","model":%q,"status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":1}}`, model))),
	})
	creds := map[string]any{"api_key": "test-key"}
	if len(modelMapping) > 0 {
		creds["model_mapping"] = modelMapping
	}
	account := service.Account{
		ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Credentials: creds,
	}
	usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 1)}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	userRepo := &filteredUserRepo{}
	billing := service.NewBillingCacheService(nil, userRepo, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	gateway := service.NewOpenAIGatewayService(
		&grokCredentialHandlerRepo{accounts: []service.Account{account}},
		usageRepo, nil, userRepo, nil, nil, nil, cfg, nil, nil,
		service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
	c, rec := newAstraProFailoverContext(t, body)
	key, ok := c.MustGet(string(middleware.ContextKeyAPIKey)).(*service.APIKey)
	require.True(t, ok)
	key.User.Status = service.StatusActive
	key.User.Balance = 100
	key.Group.Status = service.StatusActive
	key.Group.Hydrated = true
	key.Group.MaxReasoningEffort = ceiling
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, key.Group))
	h.Responses(c)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, _, bodies := upstream.snapshot()
	require.Len(t, bodies, 1)
	return bodies[0], <-usageRepo.created
}

func TestOpenAIChatCompletionsResponsesShapeAliasGPT63PersistentDeny(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "experimental persistent denied on aliased gpt-6.3-astra",
			body: `{"model":"public","input":[{"role":"user","content":"hello"}],"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`,
		},
		{
			name: "disabled persistent denied on aliased gpt-6.3-astra",
			body: `{"model":"public","input":[{"role":"user","content":"hello"}],"reasoning":{"effort":"disabled"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := newAstraProCapturedUpstream(&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"resp_unused","model":"gpt-6.3-astra","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`)),
			})
			account := service.Account{
				ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true,
				Credentials: map[string]any{
					"api_key":       "test-key",
					"model_mapping": map[string]any{"public": "gpt-6.3-astra"},
				},
			}
			usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 1)}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			userRepo := &filteredUserRepo{}
			billing := service.NewBillingCacheService(nil, userRepo, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			gateway := service.NewOpenAIGatewayService(
				&grokCredentialHandlerRepo{accounts: []service.Account{account}},
				usageRepo, nil, userRepo, nil, nil, nil, cfg, nil, nil,
				service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
			)
			h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billing,
				service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
			c, rec := newAstraProFailoverContext(t, tc.body)
			c.Request.URL.Path = "/v1/chat/completions"
			key, ok := c.MustGet(string(middleware.ContextKeyAPIKey)).(*service.APIKey)
			require.True(t, ok)
			key.User.Status = service.StatusActive
			key.User.Balance = 100
			key.Group.Status = service.StatusActive
			key.Group.Hydrated = true
			key.Group.MaxReasoningEffort = "high"
			key.Group.MaxReasoningEffortOverLimit = service.ReasoningEffortOverLimitDeny
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, key.Group))

			h.ChatCompletions(c)

			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			require.Equal(t, "permission_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
			_, ids, _ := upstream.snapshot()
			require.Empty(t, ids)
		})
	}
}

func TestOpenAIResponsesAliasPersistentMappingNotPrematurelyDenied(t *testing.T) {
	body := `{"model":"public","input":"hello","reasoning":{"effort":"high","experimental":{"persistent":{"deadline":"24h"}}}}`
	mappings := []service.ReasoningEffortMapping{{From: "persistent", To: "low"}}

	t.Run("public mapped to gpt-6.3-astra maps persistent to low and succeeds under deny ceiling", func(t *testing.T) {
		upstream := newAstraProCapturedUpstream(&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_ok","model":"gpt-6.3-astra","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":1}}`)),
		})
		account := service.Account{
			ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"model_mapping": map[string]any{"public": "gpt-6.3-astra"},
			},
		}
		usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 1)}
		cfg := &config.Config{RunMode: config.RunModeSimple}
		userRepo := &filteredUserRepo{}
		billing := service.NewBillingCacheService(nil, userRepo, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(billing.Stop)
		gateway := service.NewOpenAIGatewayService(
			&grokCredentialHandlerRepo{accounts: []service.Account{account}},
			usageRepo, nil, userRepo, nil, nil, nil, cfg, nil, nil,
			service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
		)
		h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billing,
			service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
		c, rec := newAstraProFailoverContext(t, body)
		key, ok := c.MustGet(string(middleware.ContextKeyAPIKey)).(*service.APIKey)
		require.True(t, ok)
		key.User.Status = service.StatusActive
		key.User.Balance = 100
		key.Group.Status = service.StatusActive
		key.Group.Hydrated = true
		key.Group.MaxReasoningEffort = "low"
		key.Group.MaxReasoningEffortOverLimit = service.ReasoningEffortOverLimitDeny
		key.Group.ReasoningEffortMappings = mappings
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, key.Group))

		h.Responses(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		_, _, bodies := upstream.snapshot()
		require.Len(t, bodies, 1)
		require.Equal(t, "low", gjson.GetBytes(bodies[0], "reasoning.effort").String())
		require.False(t, gjson.GetBytes(bodies[0], "reasoning.experimental.persistent").Exists())
		usage := <-usageRepo.created
		require.NotNil(t, usage.RequestedReasoningEffort)
		require.Equal(t, "persistent", *usage.RequestedReasoningEffort)
		require.NotNil(t, usage.ReasoningEffort)
		require.Equal(t, "low", *usage.ReasoningEffort)
	})

	t.Run("public mapped to non-gpt-6.3 still enforces deny ceiling on scalar high effort", func(t *testing.T) {
		upstream := newAstraProCapturedUpstream(&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_unused","model":"gpt-6.2-astra","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":1}}`)),
		})
		account := service.Account{
			ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"model_mapping": map[string]any{"public": "gpt-6.2-astra"},
			},
		}
		usageRepo := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 1)}
		cfg := &config.Config{RunMode: config.RunModeSimple}
		userRepo := &filteredUserRepo{}
		billing := service.NewBillingCacheService(nil, userRepo, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(billing.Stop)
		gateway := service.NewOpenAIGatewayService(
			&grokCredentialHandlerRepo{accounts: []service.Account{account}},
			usageRepo, nil, userRepo, nil, nil, nil, cfg, nil, nil,
			service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
		)
		h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billing,
			service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
		c, rec := newAstraProFailoverContext(t, body)
		key, ok := c.MustGet(string(middleware.ContextKeyAPIKey)).(*service.APIKey)
		require.True(t, ok)
		key.User.Status = service.StatusActive
		key.User.Balance = 100
		key.Group.Status = service.StatusActive
		key.Group.Hydrated = true
		key.Group.MaxReasoningEffort = "low"
		key.Group.MaxReasoningEffortOverLimit = service.ReasoningEffortOverLimitDeny
		key.Group.ReasoningEffortMappings = mappings
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, key.Group))

		h.Responses(c)

		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		require.Equal(t, "permission_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		_, ids, _ := upstream.snapshot()
		require.Empty(t, ids)
	})
}
