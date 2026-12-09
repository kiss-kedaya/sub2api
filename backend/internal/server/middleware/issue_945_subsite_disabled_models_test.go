package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func newSubsiteBlacklistRouter(apiKey *service.APIKey) (*gin.Engine, *[]string) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var calls []string
	r.Use(func(c *gin.Context) {
		if apiKey != nil {
			c.Set(string(ContextKeyAPIKey), apiKey)
		}
		c.Next()
	})
	r.Use(GroupModelAllowlist())
	reg := func(method, path string) {
		r.Handle(method, path, func(c *gin.Context) {
			calls = append(calls, method+" "+path)
			c.Status(http.StatusOK)
		})
	}
	reg(http.MethodPost, "/v1/messages")
	reg(http.MethodPost, "/antigravity/v1/messages")
	reg(http.MethodPost, "/v1/chat/completions")
	reg(http.MethodPost, "/v1/responses")
	reg(http.MethodPost, "/v1/images/generations")
	reg(http.MethodPost, "/v1/images/edits")
	reg(http.MethodPost, "/v1/images/generations/async")
	reg(http.MethodPost, "/v1/images/batches")
	reg(http.MethodPost, "/v1/videos")
	reg(http.MethodPost, "/v1beta/models/*modelAction")
	reg(http.MethodPost, "/antigravity/v1beta/models/*modelAction")
	reg(http.MethodGet, "/v1beta/models/:model")
	return r, &calls
}

func TestGroupModelAllowlist_SubsiteDisabledModelsAllProtocols(t *testing.T) {
	gid := int64(10)
	key := &service.APIKey{
		GroupID: &gid,
		Group: &service.Group{
			ID:                    gid,
			Platform:              service.PlatformComposite,
			SubsiteDisabledModels: []string{"claude-opus-4-6", "gpt-4o", "gpt-image-1", "grok-imagine-video", "gemini-2.5-pro"},
		},
	}
	router, calls := newSubsiteBlacklistRouter(key)

	blockedCases := []struct {
		name      string
		method    string
		path      string
		body      string
		expectSub string
	}{
		{"anthropic messages", http.MethodPost, "/v1/messages", `{"model":"claude-opus-4-6"}`, `"not_found_error"`},
		{"antigravity messages case-insensitive", http.MethodPost, "/antigravity/v1/messages", `{"model":"CLAUDE-OPUS-4-6-thinking"}`, `"not_found_error"`},
		{"openai chat completions", http.MethodPost, "/v1/chat/completions", `{"model":"GPT-4O"}`, `"model_not_found"`},
		{"openai responses", http.MethodPost, "/v1/responses", `{"model":"gpt-4o"}`, `"model_not_found"`},
		{"images generations", http.MethodPost, "/v1/images/generations", `{"model":"gpt-image-1","prompt":"cat"}`, `"model_not_found"`},
		{"images edits", http.MethodPost, "/v1/images/edits", `{"model":"gpt-image-1","prompt":"cat"}`, `"model_not_found"`},
		{"async images", http.MethodPost, "/v1/images/generations/async", `{"model":"gpt-image-1","prompt":"cat"}`, `"model_not_found"`},
		{"batch images", http.MethodPost, "/v1/images/batches", `{"model":"gemini-2.5-pro","items":[]}`, `"model_not_found"`},
		{"videos", http.MethodPost, "/v1/videos", `{"model":"grok-imagine-video","prompt":"waves"}`, `"model_not_found"`},
		{"gemini v1beta generateContent", http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", `{}`, `"NOT_FOUND"`},
		{"antigravity v1beta generateContent", http.MethodPost, "/antigravity/v1beta/models/gemini-2.5-pro:streamGenerateContent", `{}`, `"NOT_FOUND"`},
		{"gemini v1beta get model", http.MethodGet, "/v1beta/models/gemini-2.5-pro", ``, `"NOT_FOUND"`},
	}

	for _, tc := range blockedCases {
		t.Run("blocked/"+tc.name, func(t *testing.T) {
			*calls = nil
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.expectSub) {
				t.Fatalf("expected body containing %s, got %s", tc.expectSub, w.Body.String())
			}
			if len(*calls) != 0 {
				t.Fatalf("blocked model must not reach handler, got %v", *calls)
			}
		})
	}

	// Non-blacklisted (including newly added upstream models) stay allowed by default.
	allowedCases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/v1/messages", `{"model":"claude-sonnet-4-6"}`},
		{http.MethodPost, "/v1/chat/completions", `{"model":"gpt-5.9-new-release"}`},
		{http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", `{}`},
	}
	for _, tc := range allowedCases {
		*calls = nil
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK || len(*calls) != 1 {
			t.Fatalf("expected allowed model (%s %s) to pass, got status=%d calls=%v body=%s", tc.method, tc.path, w.Code, *calls, w.Body.String())
		}
	}
}

func TestGroupModelAllowlist_SmartRoutingMultiGroupAndFailClosed(t *testing.T) {
	g1, g2 := int64(10), int64(20)

	// Smart routing: disabled on groupA only, allowed on groupB -> intersection is empty,
	// so ingress middleware lets request proceed to smart routing (which skips groupA and routes to groupB).
	keyPartial := &service.APIKey{
		GroupID:       &g1,
		RouteGroupIDs: []int64{g1, g2},
		Group: &service.Group{
			ID:                    g1,
			Platform:              service.PlatformOpenAI,
			SubsiteDisabledModels: []string{"gpt-4o"},
		},
		SubsiteAllGroupsDisabledModels: nil,
		SubsiteHasAnyModelRestrictions: true,
	}
	routerPartial, callsPartial := newSubsiteBlacklistRouter(keyPartial)
	w := doJSON(t, routerPartial, http.MethodPost, "/v1/chat/completions", `{"model":"gpt-4o"}`)
	if w.Code != http.StatusOK || len(*callsPartial) != 1 {
		t.Fatalf("smart-routing key with alternative group allowing model must pass ingress, got %d: %s", w.Code, w.Body.String())
	}

	// Smart routing: disabled on ALL candidate groups -> rejected 404 right at ingress.
	keyAllBlocked := &service.APIKey{
		GroupID:       &g1,
		RouteGroupIDs: []int64{g1, g2},
		Group: &service.Group{
			ID:                    g1,
			Platform:              service.PlatformOpenAI,
			SubsiteDisabledModels: []string{"gpt-4o"},
		},
		SubsiteAllGroupsDisabledModels: []string{"gpt-4o"},
		SubsiteHasAnyModelRestrictions: true,
	}
	routerAll, callsAll := newSubsiteBlacklistRouter(keyAllBlocked)
	w = doJSON(t, routerAll, http.MethodPost, "/v1/chat/completions", `{"model":"gpt-4o"}`)
	if w.Code != http.StatusNotFound || len(*callsAll) != 0 {
		t.Fatalf("smart-routing key with model disabled on all groups must reject 404 at ingress, got %d", w.Code)
	}

	// Fail-closed: snapshot error sets SubsiteModelsFailClosed -> blocks all models with 404.
	keyFailClosed := &service.APIKey{
		GroupID: &g1,
		Group: &service.Group{
			ID:                      g1,
			Platform:                service.PlatformOpenAI,
			SubsiteModelsFailClosed: true,
		},
	}
	routerFC, callsFC := newSubsiteBlacklistRouter(keyFailClosed)
	w = doJSON(t, routerFC, http.MethodPost, "/v1/responses", `{"model":"gpt-5.4"}`)
	if w.Code != http.StatusNotFound || len(*callsFC) != 0 {
		t.Fatalf("fail-closed key must reject 404, got %d", w.Code)
	}

	// Queue/WS turn revalidator: newly blacklisted model is caught by apiKeyQueueBlockedModel.
	blocked := apiKeyQueueBlockedModel(
		&service.APIKey{
			GroupID: &g1,
			Group: &service.Group{
				ID:                    g1,
				SubsiteDisabledModels: []string{"gpt-4o"},
			},
		},
		service.APIKeyQueueRequestPermissions{Models: []string{"GPT-4O"}},
	)
	if blocked != "GPT-4O" {
		t.Fatalf("expected queue revalidator to block GPT-4O, got %q", blocked)
	}
}
