//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type grokRefusalUpstream struct {
	service.HTTPUpstream
	body  string
	calls int
}

func TestGrokModerationBlockedSessionRejectsWebSocketBeforeUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	harness := newOpenAIWSPassthroughHandlerHarness(t, "http://127.0.0.1:1")
	payload := []byte(`{"type":"response.create","model":"gpt-5.1","previous_response_id":"resp_refused_conversation","input":"hello"}`)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// The refusal of this exact turn was recorded earlier, by content.
	recorder := service.NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, harness.gatewayCache, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	recorder.BlockGrokModerationRefusedRequest(ctx, c, harness.apiKey, payload)
	require.True(t, recorder.GrokModerationRefusedRequestBlocked(ctx, c, harness.apiKey, payload))
	require.NoError(t, harness.clientConn.Write(ctx, coderws.MessageText, payload))
	_, _, err := harness.clientConn.Read(ctx)
	require.Equal(t, coderws.StatusPolicyViolation, coderws.CloseStatus(err), "must block before dialing the deliberately unreachable upstream")
	select {
	case <-harness.handlerDone:
	case <-ctx.Done():
		t.Fatal("blocked websocket handler did not finish")
	}
}

func TestGrokModerationTranscriptBlockPersistsInRedis(t *testing.T) {
	cache := testutil.NewRedisGatewayCache(t)
	svc := service.NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, cache, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	key := &service.APIKey{UserID: 77}
	body := []byte(`{"model":"grok-4.7","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"history A"},{"role":"user","content":"refused turn"}]}`)
	next := []byte(`{"model":"grok-4.6","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"history A"},{"role":"user","content":"refused turn"},{"role":"user","content":"continue"}]}`)
	other := []byte(`{"model":"grok-4.6","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"history B"},{"role":"user","content":"ordinary request"}]}`)
	ctx := context.Background()
	require.False(t, svc.GrokModerationRefusedRequestBlocked(ctx, c, key, body))
	svc.BlockGrokModerationRefusedRequest(ctx, c, key, body)
	require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, c, key, body))
	require.True(t, svc.GrokModerationRefusedRequestBlocked(ctx, c, key, next))
	require.False(t, svc.GrokModerationRefusedRequestBlocked(ctx, c, key, other))
	require.False(t, svc.GrokModerationRefusedRequestBlocked(ctx, c, &service.APIKey{UserID: 78}, next))
}

func (s *grokRefusalUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	s.calls++
	return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(s.body))}, nil
}

type grokRefusalCache struct {
	testutil.StubGatewayCache
	blocked map[string]bool
}

func (s *grokRefusalCache) BlockSession(_ context.Context, groupID int64, hash string, ttl time.Duration) error {
	s.blocked[strconv.FormatInt(groupID, 10)+":"+hash] = ttl >= 0
	return nil
}

func (s *grokRefusalCache) IsSessionBlocked(_ context.Context, groupID int64, hash string) (bool, error) {
	return s.blocked[strconv.FormatInt(groupID, 10)+":"+hash], nil
}

// The refusal lock is keyed on the refused transcript, stored through the
// cyber session block store. Keep it in the same map under its own prefixes.
func (s *grokRefusalCache) SetCyberSessionBlocked(_ context.Context, scopeKey string, keys []string, _ time.Duration) error {
	for _, key := range keys {
		s.blocked["transcript:"+key] = true
	}
	if scopeKey != "" {
		s.blocked["scope:"+scopeKey] = true
	}
	return nil
}

func (s *grokRefusalCache) IsCyberSessionScopeActive(_ context.Context, scopeKey string) (bool, error) {
	return s.blocked["scope:"+scopeKey], nil
}

func (s *grokRefusalCache) FindCyberSessionBlocked(_ context.Context, keys []string) (string, error) {
	for _, key := range keys {
		if s.blocked["transcript:"+key] {
			return key, nil
		}
	}
	return "", nil
}

func TestGrokModerationRefusalBillsOnceAndBlocksBeforeUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, endpoint := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages"} {
		for _, refusal := range []string{
			`{"error":{"message":"I'm sorry, I can't help with that request. Failed check: SAFETY_CHECK_TYPE"}}`,
			`{"error":{"message":"I'm sorry. Failed check: SAFETY_CHECK_TYPE"}}`,
			`{"error":{"message":"I'm sorry, I can't help with that request.","type":"upstream_error"}}`,
			`{"error":{"message":"blocked by global ip blacklist"}}`,
		} {
			for _, price := range []float64{0.1, 0.25, 0} {
				t.Run(endpoint+"/"+refusal+"/"+strconv.FormatFloat(price, 'f', 2, 64), func(t *testing.T) {
					groupID := int64(1234)
					cfg := &config.Config{RunMode: config.RunModeStandard}
					cfg.Default.RateMultiplier = 1
					cfg.Gateway.MaxAccountSwitches = 1
					account := service.Account{ID: 9910, Name: "fixture", Platform: service.PlatformGrok, Type: service.AccountTypeAPIKey,
						Status: service.StatusActive, Schedulable: true, GroupIDs: []int64{groupID},
						Credentials: map[string]any{"api_key": "fixture", "base_url": "https://api.example.test"}}
					accounts := &openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{account}}
					logs, ledger := &geminiBridgeUsageRepo{}, &geminiBridgeBillingRepo{}
					upstream := &grokRefusalUpstream{body: refusal}
					cache := &grokRefusalCache{blocked: map[string]bool{}}
					admissionCfg := *cfg
					admissionCfg.RunMode = config.RunModeSimple // isolate admission; gateway billing remains standard
					billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &admissionCfg, nil)
					t.Cleanup(billing.Stop)
					svc := service.NewOpenAIGatewayService(accounts, logs, ledger, nil, nil, nil, cache, cfg, nil, nil,
						service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
					h := NewOpenAIGatewayHandler(svc, service.NewConcurrencyService(nil), billing,
						service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
					key := &service.APIKey{ID: 55, UserID: 77, GroupID: &groupID, User: &service.User{ID: 77, Balance: 100, Status: service.StatusActive},
						Group: &service.Group{ID: groupID, Platform: service.PlatformGrok, Status: service.StatusActive, Hydrated: true,
							CrossProtocolConversionEnabled: true, RateMultiplier: 0.07, GrokModerationRefusalPrice: &price}}
					call := func(endpoint, model string) *httptest.ResponseRecorder {
						body := `{"model":"` + model + `","stream":false,"input":"hello","messages":[{"role":"user","content":"hello"}],"max_tokens":128}`
						rec := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(rec)
						c.Request = httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
						c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.ClientRequestID, "refusal-fixture"))
						c.Request.Header.Set("Content-Type", "application/json")
						c.Request.Header.Set("Session_id", "refused-conversation")
						c.Set(string(middleware.ContextKeyAPIKey), key)
						c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 77})
						switch endpoint {
						case "/v1/chat/completions":
							h.ChatCompletions(c)
						case "/v1/responses":
							h.Responses(c)
						case "/v1/messages":
							h.Messages(c)
						}
						return rec
					}
					first := call(endpoint, "grok-4.7")
					require.Equal(t, 403, first.Code, first.Body.String())
					require.Equal(t, refusal, first.Body.String(), "return the exact upstream refusal body")
					require.Equal(t, 1, upstream.calls, "refusal must not retry or switch accounts")
					require.NotNil(t, ledger.last)
					require.InDelta(t, price, ledger.last.BalanceCost, 1e-8, "fixed price must not use the group multiplier")
					if price > 0 {
						require.NotNil(t, logs.last, "billable refusal must write a usage record")
						require.Equal(t, "per_request", *logs.last.BillingMode)
					} else {
						require.Nil(t, logs.last, "zero-cost non-billable refusal must not pollute usage_logs")
					}
					lastUsage, lastCommand := logs.last, ledger.last
					otherGroup := int64(1235)
					key.GroupID = &otherGroup
					for _, nextEndpoint := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages"} {
						second := call(nextEndpoint, "grok-4.6")
						require.Equal(t, 403, second.Code, second.Body.String())
						require.Equal(t, 1, upstream.calls, "blocked session must stay local across model, protocol and group changes")
						require.Same(t, lastUsage, logs.last, "local block must not create another bill")
						require.Same(t, lastCommand, ledger.last)
					}
				})
			}
		}
	}
}

func TestNonGrokGlobalIPBlacklistBlocksSessionWithoutBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, fixture := range []struct {
		name, platform, model string
		passthrough           bool
	}{
		{"openai", service.PlatformOpenAI, "gpt-5.1", false},
		{"openai-passthrough", service.PlatformOpenAI, "gpt-5.1", true},
		{"deepseek", service.PlatformDeepseek, "deepseek-chat", false},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			for _, endpoint := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages"} {
				t.Run(endpoint, func(t *testing.T) {
					groupID := int64(1234)
					cfg := &config.Config{RunMode: config.RunModeStandard}
					cfg.Default.RateMultiplier = 1
					cfg.Gateway.MaxAccountSwitches = 1
					account := service.Account{ID: 9910, Name: "fixture", Platform: fixture.platform, Type: service.AccountTypeAPIKey,
						Status: service.StatusActive, Schedulable: true, GroupIDs: []int64{groupID},
						Extra:       map[string]any{"openai_passthrough": fixture.passthrough},
						Credentials: map[string]any{"api_key": "fixture", "base_url": "https://api.example.test"}}
					accounts := &openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{account}}
					logs, ledger := &geminiBridgeUsageRepo{}, &geminiBridgeBillingRepo{}
					upstream := &grokRefusalUpstream{body: `{"error":{"message":"blocked by global ip blacklist"}}`}
					cache := &grokRefusalCache{blocked: map[string]bool{}}
					admissionCfg := *cfg
					admissionCfg.RunMode = config.RunModeSimple
					billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &admissionCfg, nil)
					t.Cleanup(billing.Stop)
					svc := service.NewOpenAIGatewayService(accounts, logs, ledger, nil, nil, nil, cache, cfg, nil, nil,
						service.NewBillingService(cfg, nil), nil, billing, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
					h := NewOpenAIGatewayHandler(svc, service.NewConcurrencyService(nil), billing,
						service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
					refusalPrice := 0.25
					key := &service.APIKey{ID: 55, UserID: 77, GroupID: &groupID, User: &service.User{ID: 77, Balance: 100, Status: service.StatusActive},
						Group: &service.Group{ID: groupID, Platform: fixture.platform, Status: service.StatusActive, Hydrated: true,
							CrossProtocolConversionEnabled: true, AllowMessagesDispatch: true, RateMultiplier: 0.07, GrokModerationRefusalPrice: &refusalPrice}}
					call := func(nextEndpoint, model string) *httptest.ResponseRecorder {
						body := `{"model":"` + model + `","stream":false,"input":"hello","messages":[{"role":"user","content":"hello"}],"max_tokens":128}`
						rec := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(rec)
						c.Request = httptest.NewRequest(http.MethodPost, nextEndpoint, strings.NewReader(body))
						c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.ClientRequestID, "ip-blacklist-fixture"))
						c.Request.Header.Set("Content-Type", "application/json")
						c.Request.Header.Set("Session_id", "blacklisted-conversation")
						c.Set(string(middleware.ContextKeyAPIKey), key)
						c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 77})
						switch nextEndpoint {
						case "/v1/chat/completions":
							h.ChatCompletions(c)
						case "/v1/responses":
							h.Responses(c)
						case "/v1/messages":
							h.Messages(c)
						}
						return rec
					}

					first := call(endpoint, fixture.model)
					require.Equal(t, http.StatusForbidden, first.Code, first.Body.String())
					require.Contains(t, first.Body.String(), service.GlobalIPBlacklistSessionBlockedMessage())
					require.Equal(t, 1, upstream.calls, "first blacklist rejection should make one upstream call")
					require.Nil(t, logs.last, "global IP blacklist must not write a billable usage record")
					require.Nil(t, ledger.last, "global IP blacklist must not apply the fixed Grok refusal fee")

					for _, nextEndpoint := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages"} {
						next := call(nextEndpoint, "grok-4.6")
						require.Equal(t, http.StatusForbidden, next.Code, next.Body.String())
						require.Equal(t, 1, upstream.calls, "a blocked conversation must be rejected before another upstream call")
						require.Nil(t, logs.last, "local block must not create another usage record")
						require.Nil(t, ledger.last, "local block must not create another ledger entry")
					}
				})
			}
		})
	}
}

func TestGrokGlobalIPBlacklistFeeRequiresReal403(t *testing.T) {
	gin.SetMode(gin.TestMode)
	price := 0.25
	key := &service.APIKey{UserID: 77, Group: &service.Group{GrokModerationRefusalPrice: &price}}
	account := &service.Account{Platform: service.PlatformGrok}
	for _, status := range []int{403, 429, 500, 502, 529} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			cache := &grokRefusalCache{blocked: map[string]bool{}}
			svc := service.NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, cache, nil, nil, nil,
				nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			h := &OpenAIGatewayHandler{gatewayService: svc}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("Session_id", "actual-status-fixture")
			var billed *service.OpenAIForwardResult
			err := &service.UpstreamFailoverError{StatusCode: status, ResponseBody: []byte(`{"error":{"message":"blocked by global ip blacklist"}}`)}
			body := []byte(`{"model":"grok-4.7","input":"hello"}`)
			handled := h.handleGrokModerationRefusalWithPrecomputedKeys(c, key, account, body, nil, false, "grok-4.7", false, nil, err, func(result *service.OpenAIForwardResult) { billed = result })
			require.Equal(t, status == http.StatusForbidden, handled)
			require.Equal(t, status == http.StatusForbidden, h.grokModerationSessionBlocked(c, key, body), "only an actual Grok 403 may persist the conversation block")
			if status == http.StatusForbidden {
				require.NotNil(t, billed)
				require.Equal(t, price, billed.ForcedBillingCost)
				require.True(t, billed.ForceBalanceBilling)
			} else {
				require.Nil(t, billed, "IP refusal text in 429/5xx is never a fixed fee")
			}
		})
	}
}

func TestGrokModerationRefusalClampsContentTypeAndSanitizesBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	price := 0.25
	key := &service.APIKey{UserID: 77, Group: &service.Group{GrokModerationRefusalPrice: &price}}
	account := &service.Account{Platform: service.PlatformGrok}
	cache := &grokRefusalCache{blocked: map[string]bool{}}
	svc := service.NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, cache, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &OpenAIGatewayHandler{gatewayService: svc}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Session_id", "xss-content-type-fixture")
	c.Set(service.ForceRedactUpstreamErrorsGinKey, true)

	err := &service.UpstreamFailoverError{
		StatusCode: http.StatusForbidden,
		ResponseHeaders: http.Header{
			"Content-Type": {"text/html; charset=utf-8"},
		},
		ResponseBody: []byte(`{"error":{"message":"blocked by global ip blacklist via https://secret-relay.example.com/v1 (10.254.0.1:8080)"}}`),
	}
	body := []byte(`{"model":"grok-4.7","input":"hello"}`)
	handled := h.handleGrokModerationRefusalWithPrecomputedKeys(c, key, account, body, nil, false, "grok-4.7", false, nil, err, func(*service.OpenAIForwardResult) {})
	require.True(t, handled)
	require.Equal(t, http.StatusForbidden, recorder.Code)
	require.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	require.NotContains(t, recorder.Body.String(), "secret-relay.example.com")
	require.NotContains(t, recorder.Body.String(), "10.254.0.1")
}
