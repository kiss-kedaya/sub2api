package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestValidateStrictMessagesRequest_MiniMaxM4AndStrictGroup(t *testing.T) {
	const baseline = `{"model":"MiniMax-M4","max_tokens":64,"messages":[{"role":"user","content":"Reply with just OK."}],"stream":false}`

	t.Run("baseline passes with and without strict group", func(t *testing.T) {
		msg, ok := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(baseline), false)
		require.True(t, ok, msg)
		msg, ok = ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(baseline), true)
		require.True(t, ok, msg)
	})

	t.Run("core invalid params always rejected on MiniMax-M4 even when strict group is off", func(t *testing.T) {
		cases := []struct {
			name      string
			body      string
			wantField string
		}{
			{
				name:      "top_p=0",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"top_p":0,"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "top_p",
			},
			{
				name:      "top_p=1.5",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"top_p":1.5,"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "top_p",
			},
			{
				name:      "top_p negative",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"top_p":-0.2,"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "top_p",
			},
			{
				name:      "top_p wrong type",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"top_p":"0.5","messages":[{"role":"user","content":"OK"}]}`,
				wantField: "top_p",
			},
			{
				name:      "thinking.type=bogus",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"thinking":{"type":"bogus"},"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "thinking.type",
			},
			{
				name:      "thinking missing type",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"thinking":{},"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "thinking.type",
			},
			{
				name:      "thinking non-object",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"thinking":"adaptive","messages":[{"role":"user","content":"OK"}]}`,
				wantField: "thinking",
			},
			{
				name:      "max_tokens=0",
				body:      `{"model":"MiniMax-M4","max_tokens":0,"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "max_tokens",
			},
			{
				name:      "max_tokens=-1",
				body:      `{"model":"MiniMax-M4","max_tokens":-1,"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "max_tokens",
			},
			{
				name:      "max_tokens non-integer",
				body:      `{"model":"MiniMax-M4","max_tokens":12.5,"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "max_tokens",
			},
			{
				name:      "max_tokens null",
				body:      `{"model":"MiniMax-M4","max_tokens":null,"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "max_tokens",
			},
			{
				name:      "max_tokens omitted",
				body:      `{"model":"MiniMax-M4","messages":[{"role":"user","content":"OK"}]}`,
				wantField: "max_tokens",
			},
			{
				name:      "empty messages",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"messages":[]}`,
				wantField: "messages",
			},
			{
				name:      "duplicate max_tokens smuggling",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"max_tokens":0,"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "max_tokens",
			},
			{
				name:      "duplicate thinking.type smuggling",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"thinking":{"type":"adaptive","type":"bogus"},"messages":[{"role":"user","content":"OK"}]}`,
				wantField: "thinking.type",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				msg, ok := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(tc.body), false)
				require.False(t, ok, "expected 400 for %s", tc.name)
				require.Contains(t, msg, tc.wantField)

				// Mapped alias to MiniMax-M4 must also be validated.
				msgAlias, okAlias := ValidateStrictMessagesRequest("custom-alias", "minimax/MiniMax-M4", []byte(tc.body), false)
				require.False(t, okAlias)
				require.Contains(t, msgAlias, tc.wantField)
			})
		}
	})

	t.Run("unknown top-level fields allowed when strict group is off, rejected when strict group is on", func(t *testing.T) {
		unknownCases := []struct {
			name      string
			body      string
			wantField string
		}{
			{
				name:      "unknown_field",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"unknown_field":"test","messages":[{"role":"user","content":"OK"}]}`,
				wantField: "unknown_field",
			},
			{
				name:      "top-level effort rejected while output_config.effort allowed",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"effort":"ultra","messages":[{"role":"user","content":"OK"}]}`,
				wantField: "effort",
			},
			{
				name:      "unicode-escaped unknown key rejected",
				body:      `{"model":"MiniMax-M4","max_tokens":64,"\u0075nknown_field":"test","messages":[{"role":"user","content":"OK"}]}`,
				wantField: "unknown_field",
			},
		}

		for _, tc := range unknownCases {
			t.Run(tc.name, func(t *testing.T) {
				msgOff, okOff := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(tc.body), false)
				require.True(t, okOff, "strictGroup=false must not reject unknown field: %s", msgOff)

				msgOn, okOn := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(tc.body), true)
				require.False(t, okOn)
				require.Contains(t, msgOn, tc.wantField)
			})
		}
	})

	t.Run("legitimate Anthropic Messages and beta fields pass when strict group is on", func(t *testing.T) {
		body := `{
			"model":"MiniMax-M4",
			"max_tokens":1024,
			"stream":true,
			"temperature":0.7,
			"top_p":1,
			"top_k":40,
			"stop_sequences":["END"],
			"system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral","ttl":"1h"}}],
			"messages":[{"role":"user","content":"hi"}],
			"metadata":{"user_id":"u1"},
			"tools":[],
			"tool_choice":{"type":"auto"},
			"thinking":{"type":"adaptive","display":"summarized"},
			"output_config":{"effort":"medium"},
			"service_tier":"auto",
			"context_management":{"edits":[]},
			"cache_control":{"type":"ephemeral"}
		}`
		msg, ok := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(body), true)
		require.True(t, ok, msg)
	})

	t.Run("valid thinking.type values pass local enum check so upstream or policy handles disabled", func(t *testing.T) {
		for _, typ := range []string{"adaptive", "enabled", "disabled"} {
			body := `{"model":"MiniMax-M4","max_tokens":64,"thinking":{"type":"` + typ + `"},"messages":[{"role":"user","content":"OK"}]}`
			msg, ok := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(body), true)
			require.True(t, ok, "type=%s got %s", typ, msg)
		}
	})

	t.Run("thinking.type=between_tools allowed for non-MiniMax-M4 strict groups and rejected for MiniMax-M4", func(t *testing.T) {
		sonnetBody := `{"model":"claude-sonnet-5-5","max_tokens":64,"thinking":{"type":"between_tools"},"messages":[{"role":"user","content":"OK"}]}`
		msg, ok := ValidateStrictMessagesRequest("claude-sonnet-5-5", "", []byte(sonnetBody), true)
		require.True(t, ok, "Sonnet 5.5 must allow between_tools under strictGroup=true, got: %s", msg)

		msgMapped, okMapped := ValidateStrictMessagesRequest("claude-sonnet-5-5", "claude-sonnet-5-5", []byte(sonnetBody), true)
		require.True(t, okMapped, msgMapped)

		// Pre-selection alias (mappedModel empty) passes stage 1; stage 2 rejects if mapped to MiniMax-M4.
		aliasBody := `{"model":"custom-alias","max_tokens":64,"thinking":{"type":"between_tools"},"messages":[{"role":"user","content":"OK"}]}`
		msgStage1, okStage1 := ValidateStrictMessagesRequest("custom-alias", "", []byte(aliasBody), true)
		require.True(t, okStage1, msgStage1)

		msgStage2, okStage2 := ValidateStrictMessagesRequest("custom-alias", "minimax/MiniMax-M4", []byte(aliasBody), true)
		require.False(t, okStage2)
		require.Equal(t, `thinking.type: invalid value "between_tools" (allowed: adaptive, enabled, disabled)`, msgStage2)

		// Direct MiniMax-M4 rejects between_tools with exact existing error copy whether strictGroup is on or off.
		m4Body := `{"model":"MiniMax-M4","max_tokens":64,"thinking":{"type":"between_tools"},"messages":[{"role":"user","content":"OK"}]}`
		for _, strict := range []bool{false, true} {
			msgM4, okM4 := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(m4Body), strict)
			require.False(t, okM4)
			require.Equal(t, `thinking.type: invalid value "between_tools" (allowed: adaptive, enabled, disabled)`, msgM4)
		}

		// Invalid thinking.type and duplicate key smuggling remain rejected on Sonnet 5.5.
		bogusBody := `{"model":"claude-sonnet-5-5","max_tokens":64,"thinking":{"type":"between_tools","type":"bogus"},"messages":[{"role":"user","content":"OK"}]}`
		msgBogus, okBogus := ValidateStrictMessagesRequest("claude-sonnet-5-5", "", []byte(bogusBody), true)
		require.False(t, okBogus)
		require.Equal(t, `thinking.type: invalid value "bogus" (allowed: adaptive, enabled, disabled, between_tools)`, msgBogus)
	})

	t.Run("non-MiniMax-M4 model skipped when strictGroup is false, validated when strictGroup is true", func(t *testing.T) {
		body := `{"model":"claude-sonnet-4-6","max_tokens":0,"unknown_field":"x","messages":[{"role":"user","content":"OK"}]}`
		msgOff, okOff := ValidateStrictMessagesRequest("claude-sonnet-4-6", "", []byte(body), false)
		require.True(t, okOff, msgOff)

		msgOn, okOn := ValidateStrictMessagesRequest("claude-sonnet-4-6", "", []byte(body), true)
		require.False(t, okOn)
		require.NotEmpty(t, msgOn)
	})

	t.Run("control characters and oversized unknown field names are sanitized", func(t *testing.T) {
		longKey := strings.Repeat("a", 120)
		body := `{"model":"MiniMax-M4","max_tokens":64,"` + longKey + `\n\r":1,"messages":[{"role":"user","content":"OK"}]}`
		msg, ok := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(body), true)
		require.False(t, ok)
		require.NotContains(t, msg, "\n")
		require.NotContains(t, msg, "\r")
		require.Less(t, len(msg), 120)
	})
}

func TestOpenAIGatewayHandlerMessages_StrictMessagesValidationE2E(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newRouter := func(t *testing.T, strict bool, upstreamHits *atomic.Int32) *gin.Engine {
		t.Helper()
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_m4_ok","type":"message","role":"assistant","model":"MiniMax-M4","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`))
		}))
		t.Cleanup(upstream.Close)

		groupID := int64(42)
		account := service.Account{
			ID: 1001, Name: "minimax-m4-e2e", Platform: service.PlatformMiniMax,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			GroupIDs: []int64{groupID},
			Credentials: map[string]any{
				"api_key":      "fixture",
				"base_url":     upstream.URL,
				"api_protocol": service.APIProtocolAnthropic,
			},
		}
		cfg := &config.Config{RunMode: config.RunModeSimple}
		cfg.Default.RateMultiplier = 1
		cfg.Security.URLAllowlist.Enabled = false
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true
		cfg.Gateway.MaxAccountSwitches = 1
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(billingCache.Stop)

		gateway := service.NewOpenAIGatewayService(
			&openAIWSUsageHandlerAccountRepoStub{account: account}, nil, nil, nil, nil, nil, nil, cfg, nil, nil,
			service.NewBillingService(cfg, nil), nil, billingCache,
			&openAIWSFirstRefusalHTTPUpstream{client: &http.Client{Timeout: 3 * time.Second}},
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
		)
		handler := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billingCache,
			service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
		key := &service.APIKey{
			ID: 2001, UserID: 3001, GroupID: &groupID,
			User: &service.User{ID: 3001, Status: service.StatusActive},
			Group: &service.Group{
				ID: groupID, Platform: service.PlatformMiniMax, Status: service.StatusActive,
				Hydrated: true, StrictMessagesValidation: strict,
			},
		}
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.User.ID})
			c.Next()
		})
		router.POST("/v1/messages", handler.Messages)
		return router
	}

	post := func(router *gin.Engine, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("anthropic-version", "2023-06-01")
		router.ServeHTTP(rec, req)
		return rec
	}

	t.Run("strict_messages_validation=true rejects all 5 bad inputs before upstream and passes baseline", func(t *testing.T) {
		var hits atomic.Int32
		router := newRouter(t, true, &hits)

		rec := post(router, `{"model":"MiniMax-M4","max_tokens":64,"messages":[{"role":"user","content":"Reply with just OK."}],"stream":false}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, int32(1), hits.Load())

		badCases := []struct {
			name      string
			body      string
			wantField string
		}{
			{"top_p=0", `{"model":"MiniMax-M4","max_tokens":64,"top_p":0,"messages":[{"role":"user","content":"OK"}],"stream":false}`, "top_p"},
			{"thinking.type=bogus", `{"model":"MiniMax-M4","max_tokens":64,"thinking":{"type":"bogus"},"messages":[{"role":"user","content":"OK"}],"stream":false}`, "thinking.type"},
			{"max_tokens=0", `{"model":"MiniMax-M4","max_tokens":0,"messages":[{"role":"user","content":"OK"}],"stream":false}`, "max_tokens"},
			{"unknown_field", `{"model":"MiniMax-M4","max_tokens":64,"unknown_field":"test","messages":[{"role":"user","content":"OK"}],"stream":false}`, "unknown_field"},
			{"top-level effort", `{"model":"MiniMax-M4","max_tokens":64,"effort":"ultra","messages":[{"role":"user","content":"OK"}],"stream":false}`, "effort"},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				before := hits.Load()
				res := post(router, tc.body)
				require.Equal(t, http.StatusBadRequest, res.Code, res.Body.String())
				require.Equal(t, before, hits.Load(), "rejected request must not hit upstream")
				var payload struct {
					Error struct {
						Type    string `json:"type"`
						Message string `json:"message"`
					} `json:"error"`
				}
				require.NoError(t, json.Unmarshal(res.Body.Bytes(), &payload))
				require.Equal(t, "invalid_request_error", payload.Error.Type)
				require.Contains(t, payload.Error.Message, tc.wantField)
			})
		}
	})

	t.Run("strict_messages_validation=false still rejects MiniMax-M4 core errors but allows unknown_field", func(t *testing.T) {
		var hits atomic.Int32
		router := newRouter(t, false, &hits)

		resUnknown := post(router, `{"model":"MiniMax-M4","max_tokens":64,"unknown_field":"test","messages":[{"role":"user","content":"OK"}],"stream":false}`)
		require.Equal(t, http.StatusOK, resUnknown.Code, resUnknown.Body.String())
		require.Equal(t, int32(1), hits.Load())

		resTopP := post(router, `{"model":"MiniMax-M4","max_tokens":64,"top_p":0,"messages":[{"role":"user","content":"OK"}],"stream":false}`)
		require.Equal(t, http.StatusBadRequest, resTopP.Code)
		require.Equal(t, int32(1), hits.Load())
	})
}
