//go:build unit

package handler

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type client4xxInvalidationRecord struct {
	groupID   int64
	userID    int64
	key       string
	accountID int64
}

type client4xxAffinitySpyCache struct {
	testutil.StubGatewayCache
	mu                 sync.Mutex
	bindings           map[string]int64
	failedUserAccounts map[string][]int64
	invalidations      []client4xxInvalidationRecord
}

func newClient4xxAffinitySpyCache() *client4xxAffinitySpyCache {
	return &client4xxAffinitySpyCache{
		bindings:           make(map[string]int64),
		failedUserAccounts: make(map[string][]int64),
	}
}

func (c *client4xxAffinitySpyCache) GetSessionAccountID(_ context.Context, groupID int64, key string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bindings[fmt.Sprintf("%d:%s", groupID, key)], nil
}

func (c *client4xxAffinitySpyCache) SetSessionAccountID(_ context.Context, groupID int64, key string, accountID int64, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bindings[fmt.Sprintf("%d:%s", groupID, key)] = accountID
	return nil
}

func (c *client4xxAffinitySpyCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (c *client4xxAffinitySpyCache) DeleteSessionAccountID(_ context.Context, groupID int64, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.bindings, fmt.Sprintf("%d:%s", groupID, key))
	return nil
}

func (c *client4xxAffinitySpyCache) InvalidateFailedSession(_ context.Context, groupID, userID int64, sessionHash string, accountID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidations = append(c.invalidations, client4xxInvalidationRecord{
		groupID:   groupID,
		userID:    userID,
		key:       sessionHash,
		accountID: accountID,
	})
	if sessionHash != "" {
		k := fmt.Sprintf("%d:%s", groupID, sessionHash)
		if c.bindings[k] == accountID {
			delete(c.bindings, k)
		}
	}
	if userID > 0 {
		uk := fmt.Sprintf("%d:%d", groupID, userID)
		c.failedUserAccounts[uk] = append(c.failedUserAccounts[uk], accountID)
	}
	return nil
}

func (c *client4xxAffinitySpyCache) InvalidateFailedSessionsBatch(ctx context.Context, groupID, userID int64, sessionHashes []string, accountID int64) error {
	if len(sessionHashes) == 0 {
		return c.InvalidateFailedSession(ctx, groupID, userID, "", accountID)
	}
	for i, h := range sessionHashes {
		uid := int64(0)
		if i == 0 {
			uid = userID
		}
		_ = c.InvalidateFailedSession(ctx, groupID, uid, h, accountID)
	}
	return nil
}

func (c *client4xxAffinitySpyCache) FailedUserAccounts(_ context.Context, groupID, userID int64) ([]int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int64(nil), c.failedUserAccounts[fmt.Sprintf("%d:%d", groupID, userID)]...), nil
}

func (c *client4xxAffinitySpyCache) failedForUser(groupID, userID int64) []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int64(nil), c.failedUserAccounts[fmt.Sprintf("%d:%d", groupID, userID)]...)
}

func (c *client4xxAffinitySpyCache) invalidationCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.invalidations)
}

func (c *client4xxAffinitySpyCache) binding(groupID int64, key string) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bindings[fmt.Sprintf("%d:%s", groupID, key)]
}

type client4xxSlotTrackingConcurrencyCache struct {
	fakeConcurrencyCache
	accountAcquired atomic.Int64
	accountReleased atomic.Int64
}

func (c *client4xxSlotTrackingConcurrencyCache) AcquireAccountSlot(context.Context, int64, int, string) (bool, error) {
	c.accountAcquired.Add(1)
	return true, nil
}

func (c *client4xxSlotTrackingConcurrencyCache) ReleaseAccountSlot(context.Context, int64, string) error {
	c.accountReleased.Add(1)
	return nil
}

type client4xxStaticHTTPUpstream struct {
	mu          sync.Mutex
	statusCode  int
	body        string
	contentType string
	accountIDs  []int64
}

func (u *client4xxStaticHTTPUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.accountIDs = append(u.accountIDs, accountID)
	status := u.statusCode
	body := u.body
	ct := u.contentType
	u.mu.Unlock()
	if ct == "" {
		ct = "application/json"
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{ct}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func (u *client4xxStaticHTTPUpstream) DoWithTLS(req *http.Request, proxy string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, accountID, concurrency)
}

func (u *client4xxStaticHTTPUpstream) setResponse(status int, contentType, body string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.statusCode = status
	u.contentType = contentType
	u.body = body
}

func (u *client4xxStaticHTTPUpstream) recordedAccounts() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]int64(nil), u.accountIDs...)
}

func newClient4xxOpenAIFixture(t *testing.T, upstream *client4xxStaticHTTPUpstream) (*OpenAIGatewayHandler, *client4xxAffinitySpyCache, *client4xxSlotTrackingConcurrencyCache, *service.APIKey, int64) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	groupID := int64(5101)
	userID := int64(8101)
	group := &service.Group{
		ID:                             groupID,
		Name:                           "openai-affinity-test",
		Platform:                       service.PlatformOpenAI,
		Status:                         service.StatusActive,
		Hydrated:                       true,
		RateMultiplier:                 1.0,
		AllowMessagesDispatch:          true,
		CrossProtocolConversionEnabled: true,
	}
	acc1 := &service.Account{
		ID:            1001,
		Name:          "openai-healthy-1",
		Platform:      service.PlatformOpenAI,
		Type:          service.AccountTypeAPIKey,
		Status:        service.StatusActive,
		Schedulable:   true,
		Concurrency:   5,
		Priority:      1,
		GroupIDs:      []int64{groupID},
		AccountGroups: []service.AccountGroup{{AccountID: 1001, GroupID: groupID}},
		Credentials:   map[string]any{"api_key": "fixture-key-1", "base_url": "https://api.openai.com"},
	}
	acc2 := &service.Account{
		ID:            1002,
		Name:          "openai-healthy-2",
		Platform:      service.PlatformOpenAI,
		Type:          service.AccountTypeAPIKey,
		Status:        service.StatusActive,
		Schedulable:   true,
		Concurrency:   5,
		Priority:      10,
		GroupIDs:      []int64{groupID},
		AccountGroups: []service.AccountGroup{{AccountID: 1002, GroupID: groupID}},
		Credentials:   map[string]any{"api_key": "fixture-key-2", "base_url": "https://api.openai.com"},
	}

	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.MaxAccountSwitches = 1
	cfg.Security.URLAllowlist.Enabled = false

	cache := newClient4xxAffinitySpyCache()
	slotCache := &client4xxSlotTrackingConcurrencyCache{}
	concurrencySvc := service.NewConcurrencyService(slotCache)
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{acc1, acc2}}, nil, nil, nil, nil)

	gatewaySvc := service.NewOpenAIGatewayService(
		nil, nil, nil, nil, nil, nil, cache, cfg, snapshot, concurrencySvc,
		service.NewBillingService(cfg, nil), nil, billingCache,
		upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	handler := NewOpenAIGatewayHandler(
		gatewaySvc, concurrencySvc, billingCache,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)
	key := &service.APIKey{
		ID:      7101,
		UserID:  userID,
		GroupID: &groupID,
		Group:   group,
		Status:  service.StatusActive,
		User:    &service.User{ID: userID, Status: service.StatusActive, Concurrency: 10, Balance: 100},
	}
	return handler, cache, slotCache, key, groupID
}

func serveWithAuthKey(method, target, body string, key *service.APIKey, headers map[string]string, fn func(*gin.Context)) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	ctx := context.WithValue(req.Context(), ctxkey.Group, key.Group)
	ctx = context.WithValue(ctx, ctxkey.UserID, key.UserID)
	c.Request = req.WithContext(ctx)
	c.Set(string(middleware.ContextKeyAPIKey), key)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 10})
	fn(c)
	return rec
}

func TestOpenAIChatCompletions_Client4xxPreservesAffinityAndUserPool(t *testing.T) {
	t.Run("client 400 invalid_request_error preserves sticky session, upstream_failed_user, and releases slot", func(t *testing.T) {
		upstream := &client4xxStaticHTTPUpstream{
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"type":"invalid_request_error","message":"temperature must be between 0 and 2","param":"temperature"}}`,
		}
		h, cache, slotCache, key, groupID := newClient4xxOpenAIFixture(t, upstream)

		// Pre-bind another healthy multi-turn conversation of the same user to account 1001.
		require.NoError(t, cache.SetSessionAccountID(context.Background(), groupID, "openai:healthy-session", 1001, time.Hour))

		rec := serveWithAuthKey(
			http.MethodPost,
			"/v1/chat/completions",
			`{"model":"gpt-5.4","temperature":99,"stream":false,"messages":[{"role":"user","content":"bad param"}]}`,
			key,
			map[string]string{"session_id": "bad-param-session"},
			h.ChatCompletions,
		)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Zero(t, cache.invalidationCount(), "client 400 must not call InvalidateFailedSession")
		require.Empty(t, cache.failedForUser(groupID, key.UserID), "client 400 must not write upstream_failed_user")
		require.Equal(t, int64(1001), cache.binding(groupID, "openai:healthy-session"), "other healthy session stays pinned to account 1001")
		require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load(), "concurrency slot must be released")

		// A subsequent healthy request from the same user must still select priority-1 account 1001 (not kicked to 1002).
		upstream.setResponse(
			http.StatusOK,
			"text/event-stream",
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"gpt-5.4\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":5,\"output_tokens\":2,\"total_tokens\":7}}}\n\ndata: [DONE]\n\n",
		)
		recOK := serveWithAuthKey(
			http.MethodPost,
			"/v1/chat/completions",
			`{"model":"gpt-5.4","stream":false,"messages":[{"role":"user","content":"healthy turn"}]}`,
			key,
			map[string]string{"session_id": "other-concurrent-session"},
			h.ChatCompletions,
		)
		require.Equal(t, http.StatusOK, recOK.Code)
		require.Equal(t, []int64{1001, 1001}, upstream.recordedAccounts(), "healthy concurrent session must stay on account 1001")
	})

	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusUnauthorized} {
		t.Run(fmt.Sprintf("upstream %d still invalidates affinity and records upstream_failed_user", status), func(t *testing.T) {
			upstream := &client4xxStaticHTTPUpstream{
				statusCode: status,
				body:       `{"error":{"type":"server_error","message":"upstream failed"}}`,
			}
			h, cache, slotCache, key, groupID := newClient4xxOpenAIFixture(t, upstream)

			_ = serveWithAuthKey(
				http.MethodPost,
				"/v1/chat/completions",
				`{"model":"gpt-5.4","stream":false,"messages":[{"role":"user","content":"hello"}]}`,
				key,
				map[string]string{"session_id": "failover-session"},
				h.ChatCompletions,
			)
			require.Greater(t, cache.invalidationCount(), 0, "upstream %d must invalidate affinity", status)
			require.Contains(t, cache.failedForUser(groupID, key.UserID), int64(1001), "upstream %d must write account to upstream_failed_user", status)
			require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
		})
	}
}

func TestOpenAIResponses_Client4xxPreservesAffinityAndUserPool(t *testing.T) {
	t.Run("client 400 invalid_request_error skips affinity invalidation and keeps user pool intact", func(t *testing.T) {
		upstream := &client4xxStaticHTTPUpstream{
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"type":"invalid_request_error","code":"invalid_value","param":"max_output_tokens","message":"max_output_tokens must be >= 1"}}`,
		}
		h, cache, slotCache, key, groupID := newClient4xxOpenAIFixture(t, upstream)

		rec := serveWithAuthKey(
			http.MethodPost,
			"/v1/responses",
			`{"model":"gpt-5.4","max_output_tokens":0,"stream":false,"input":"hello"}`,
			key,
			map[string]string{"session_id": "resp-bad-param"},
			h.Responses,
		)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Zero(t, cache.invalidationCount())
		require.Empty(t, cache.failedForUser(groupID, key.UserID))
		require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
	})

	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusUnauthorized} {
		t.Run(fmt.Sprintf("upstream %d still invalidates affinity", status), func(t *testing.T) {
			upstream := &client4xxStaticHTTPUpstream{
				statusCode: status,
				body:       `{"error":{"type":"server_error","message":"upstream failed"}}`,
			}
			h, cache, slotCache, key, groupID := newClient4xxOpenAIFixture(t, upstream)

			_ = serveWithAuthKey(
				http.MethodPost,
				"/v1/responses",
				`{"model":"gpt-5.4","stream":false,"input":"hello"}`,
				key,
				map[string]string{"session_id": "resp-failover"},
				h.Responses,
			)
			require.Greater(t, cache.invalidationCount(), 0)
			require.Contains(t, cache.failedForUser(groupID, key.UserID), int64(1001))
			require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
		})
	}
}

func TestOpenAIMessages_Client4xxPreservesAffinityAndUserPool(t *testing.T) {
	t.Run("client 400 invalid_request_error skips affinity invalidation", func(t *testing.T) {
		upstream := &client4xxStaticHTTPUpstream{
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"type":"invalid_request_error","message":"max_tokens must be positive"}}`,
		}
		h, cache, slotCache, key, groupID := newClient4xxOpenAIFixture(t, upstream)

		rec := serveWithAuthKey(
			http.MethodPost,
			"/v1/messages",
			`{"model":"gpt-5.4","max_tokens":1,"stream":false,"messages":[{"role":"user","content":"hello"}]}`,
			key,
			nil,
			h.Messages,
		)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, []int64{1001}, upstream.recordedAccounts(), "must actually hit upstream account 1001")
		require.Zero(t, cache.invalidationCount())
		require.Empty(t, cache.failedForUser(groupID, key.UserID))
		require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
	})

	t.Run("upstream 502 still invalidates affinity", func(t *testing.T) {
		upstream := &client4xxStaticHTTPUpstream{
			statusCode: http.StatusBadGateway,
			body:       `{"error":{"type":"server_error","message":"bad gateway"}}`,
		}
		h, cache, slotCache, key, groupID := newClient4xxOpenAIFixture(t, upstream)

		_ = serveWithAuthKey(
			http.MethodPost,
			"/v1/messages",
			`{"model":"gpt-5.4","max_tokens":64,"stream":false,"messages":[{"role":"user","content":"hello"}]}`,
			key,
			nil,
			h.Messages,
		)
		require.Greater(t, cache.invalidationCount(), 0)
		require.Contains(t, cache.failedForUser(groupID, key.UserID), int64(1001))
		require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
	})
}

func TestGatewayMessages_GeminiOpenAIAndAnthropicAffinityGuard(t *testing.T) {
	t.Run("gateway_handler Gemini-compat path skips invalidation on client 400 and invalidates on 502", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		for _, tc := range []struct {
			name           string
			upstreamStatus int
			upstreamBody   string
			wantInvalid    bool
		}{
			{
				name:           "client 400 invalid_request_error preserves affinity",
				upstreamStatus: http.StatusBadRequest,
				upstreamBody:   `{"error":{"type":"invalid_request_error","message":"temperature out of range"}}`,
				wantInvalid:    false,
			},
			{
				name:           "upstream 502 invalidates affinity",
				upstreamStatus: http.StatusBadGateway,
				upstreamBody:   `{"error":{"type":"server_error","message":"upstream 502"}}`,
				wantInvalid:    true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				groupID := int64(5201)
				userID := int64(8201)
				group := &service.Group{
					ID: groupID, Name: "gemini-openai-compat", Platform: service.PlatformGemini,
					Status: service.StatusActive, Hydrated: true, RateMultiplier: 1.0,
					CrossProtocolConversionEnabled: true,
				}
				acc := &service.Account{
					ID: 2001, Name: "gemini-openai-acc", Platform: service.PlatformGemini,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 5, Priority: 1, GroupIDs: []int64{groupID},
					AccountGroups: []service.AccountGroup{{AccountID: 2001, GroupID: groupID}},
					Credentials: map[string]any{
						"api_key":      "fixture-gem-key",
						"base_url":     "https://generativelanguage.googleapis.com/v1beta/openai",
						"api_protocol": service.APIProtocolChatCompletions,
					},
				}

				cfg := &config.Config{RunMode: config.RunModeSimple}
				cfg.Default.RateMultiplier = 1
				cfg.Gateway.MaxAccountSwitches = 1
				cfg.Security.URLAllowlist.Enabled = false

				cache := newClient4xxAffinitySpyCache()
				slotCache := &client4xxSlotTrackingConcurrencyCache{}
				concurrencySvc := service.NewConcurrencyService(slotCache)
				billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
				t.Cleanup(billingCache.Stop)
				upstream := &client4xxStaticHTTPUpstream{statusCode: tc.upstreamStatus, body: tc.upstreamBody}
				snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{acc}}, nil, nil, nil, nil)

				gatewaySvc := service.NewGatewayService(
					nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, cache, cfg,
					snapshot, concurrencySvc, service.NewBillingService(cfg, nil), nil, billingCache, nil,
					upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
				)
				openAISvc := service.NewOpenAIGatewayService(
					nil, nil, nil, nil, nil, nil, cache, cfg, snapshot, concurrencySvc,
					service.NewBillingService(cfg, nil), nil, billingCache,
					upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
				)
				h := &GatewayHandler{
					gatewayService:       gatewaySvc,
					openAIGatewayService: openAISvc,
					billingCacheService:  billingCache,
					cfg:                  cfg,
					concurrencyHelper:    NewConcurrencyHelper(concurrencySvc, SSEPingFormatClaude, 0),
					maxAccountSwitches:   1,
				}
				key := &service.APIKey{
					ID: 7201, UserID: userID, GroupID: &groupID, Group: group, Status: service.StatusActive,
					User: &service.User{ID: userID, Status: service.StatusActive, Concurrency: 10, Balance: 100},
				}

				_ = serveWithAuthKey(
					http.MethodPost,
					EndpointMessages,
					`{"model":"gemini-2.5-pro","max_tokens":32,"stream":false,"messages":[{"role":"user","content":"hello"}]}`,
					key,
					nil,
					h.Messages,
				)
				if tc.wantInvalid {
					require.NotEmpty(t, upstream.recordedAccounts())
					require.Greater(t, cache.invalidationCount(), 0)
					require.Contains(t, cache.failedForUser(groupID, userID), int64(2001))
				} else {
					require.Equal(t, []int64{2001}, upstream.recordedAccounts(), "must actually hit upstream account 2001")
					require.Zero(t, cache.invalidationCount())
					require.Empty(t, cache.failedForUser(groupID, userID))
				}
				require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
			})
		}
	})

	t.Run("gateway_handler Anthropic path still invalidates affinity on upstream 502/429/401", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		for _, status := range []int{http.StatusBadGateway, http.StatusTooManyRequests, http.StatusUnauthorized} {
			t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
				groupID := int64(5301)
				userID := int64(8301)
				group := &service.Group{
					ID: groupID, Name: "anthropic-affinity", Platform: service.PlatformAnthropic,
					Status: service.StatusActive, Hydrated: true, RateMultiplier: 1.0,
				}
				acc := &service.Account{
					ID: 3001, Name: "claude-acc", Platform: service.PlatformAnthropic,
					Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
					Concurrency: 5, Priority: 1, GroupIDs: []int64{groupID},
					AccountGroups: []service.AccountGroup{{AccountID: 3001, GroupID: groupID}},
					Credentials:   map[string]any{"api_key": "fixture-claude-key", "base_url": "https://api.anthropic.com"},
				}
				cfg := &config.Config{RunMode: config.RunModeSimple}
				cfg.Default.RateMultiplier = 1
				cfg.Gateway.MaxAccountSwitches = 1
				cfg.Security.URLAllowlist.Enabled = false

				cache := newClient4xxAffinitySpyCache()
				slotCache := &client4xxSlotTrackingConcurrencyCache{}
				concurrencySvc := service.NewConcurrencyService(slotCache)
				billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
				t.Cleanup(billingCache.Stop)
				upstream := &client4xxStaticHTTPUpstream{
					statusCode: status,
					body:       `{"type":"error","error":{"type":"api_error","message":"upstream failed"}}`,
				}
				snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{acc}}, nil, nil, nil, nil)
				gatewaySvc := service.NewGatewayService(
					nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, cache, cfg,
					snapshot, concurrencySvc, service.NewBillingService(cfg, nil), nil, billingCache, nil,
					upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
				)
				h := &GatewayHandler{
					gatewayService:      gatewaySvc,
					billingCacheService: billingCache,
					cfg:                 cfg,
					concurrencyHelper:   NewConcurrencyHelper(concurrencySvc, SSEPingFormatClaude, 0),
					maxAccountSwitches:  1,
				}
				key := &service.APIKey{
					ID: 7301, UserID: userID, GroupID: &groupID, Group: group, Status: service.StatusActive,
					User: &service.User{ID: userID, Status: service.StatusActive, Concurrency: 10, Balance: 100},
				}

				_ = serveWithAuthKey(
					http.MethodPost,
					EndpointMessages,
					`{"model":"claude-sonnet-4-5-20250929","max_tokens":32,"stream":false,"messages":[{"role":"user","content":"hello"}]}`,
					key,
					nil,
					h.Messages,
				)
				require.Greater(t, cache.invalidationCount(), 0)
				require.Contains(t, cache.failedForUser(groupID, userID), int64(3001))
				require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
			})
		}
	})
}

type client4xxAccountRepoStub struct {
	service.AccountRepository
	accounts map[int64]*service.Account
}

func (r *client4xxAccountRepoStub) GetByID(_ context.Context, id int64) (*service.Account, error) {
	return r.accounts[id], nil
}

func (r *client4xxAccountRepoStub) SetRateLimited(context.Context, int64, time.Time) error {
	return nil
}

func (r *client4xxAccountRepoStub) SetError(context.Context, int64, string) error {
	return nil
}

func (r *client4xxAccountRepoStub) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	return nil
}

func TestGeminiV1BetaModels_Client4xxPreservesAffinityAndUserPool(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name           string
		upstreamStatus int
		upstreamBody   string
		wantInvalid    bool
	}{
		{
			name:           "client request-scoped CachedContent not found skips affinity invalidation",
			upstreamStatus: http.StatusForbidden,
			upstreamBody:   `{"error":{"code":403,"message":"CachedContent not found (or permission denied)","status":"PERMISSION_DENIED"}}`,
			wantInvalid:    false,
		},
		{
			name:           "upstream 502 invalidates affinity",
			upstreamStatus: http.StatusBadGateway,
			upstreamBody:   `{"error":{"code":502,"message":"bad gateway","status":"UNAVAILABLE"}}`,
			wantInvalid:    true,
		},
		{
			name:           "upstream 503 invalidates affinity",
			upstreamStatus: http.StatusServiceUnavailable,
			upstreamBody:   `{"error":{"code":503,"message":"service unavailable","status":"UNAVAILABLE"}}`,
			wantInvalid:    true,
		},
		{
			name:           "upstream 429 invalidates affinity",
			upstreamStatus: http.StatusTooManyRequests,
			upstreamBody:   `{"error":{"code":429,"message":"quota exceeded","status":"RESOURCE_EXHAUSTED"}}`,
			wantInvalid:    true,
		},
		{
			name:           "upstream 401 invalidates affinity",
			upstreamStatus: http.StatusUnauthorized,
			upstreamBody:   `{"error":{"code":401,"message":"invalid api key","status":"UNAUTHENTICATED"}}`,
			wantInvalid:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groupID := int64(5401)
			userID := int64(8401)
			group := &service.Group{
				ID: groupID, Name: "gemini-v1beta-affinity", Platform: service.PlatformGemini,
				Status: service.StatusActive, Hydrated: true, RateMultiplier: 1.0,
			}
			acc := &service.Account{
				ID: 4001, Name: "gemini-v1beta-acc", Platform: service.PlatformGemini,
				Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
				Concurrency: 5, Priority: 1, GroupIDs: []int64{groupID},
				AccountGroups: []service.AccountGroup{{AccountID: 4001, GroupID: groupID}},
				Credentials:   map[string]any{"api_key": "fixture-v1beta-key"},
			}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Default.RateMultiplier = 1
			cfg.Gateway.MaxAccountSwitches = 1
			cfg.Security.URLAllowlist.Enabled = false

			cache := newClient4xxAffinitySpyCache()
			slotCache := &client4xxSlotTrackingConcurrencyCache{}
			concurrencySvc := service.NewConcurrencyService(slotCache)
			billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billingCache.Stop)
			upstream := &client4xxStaticHTTPUpstream{statusCode: tc.upstreamStatus, body: tc.upstreamBody}
			snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{acc}}, nil, nil, nil, nil)

			gatewaySvc := service.NewGatewayService(
				nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, cache, cfg,
				snapshot, concurrencySvc, service.NewBillingService(cfg, nil), nil, billingCache, nil,
				upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
			)
			compatSvc := service.NewGeminiMessagesCompatService(
				&client4xxAccountRepoStub{accounts: map[int64]*service.Account{4001: acc}},
				nil, nil, nil, nil, nil, upstream, nil, cfg,
			)
			h := &GatewayHandler{
				gatewayService:      gatewaySvc,
				geminiCompatService: compatSvc,
				billingCacheService: billingCache,
				cfg:                 cfg,
				concurrencyHelper:   NewConcurrencyHelper(concurrencySvc, SSEPingFormatNone, 0),
				maxAccountSwitches:  1,
			}
			key := &service.APIKey{
				ID: 7401, UserID: userID, GroupID: &groupID, Group: group, Status: service.StatusActive,
				User: &service.User{ID: userID, Status: service.StatusActive, Concurrency: 10, Balance: 100},
			}

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			req := httptest.NewRequest(
				http.MethodPost,
				"/v1beta/models/gemini-2.5-pro:generateContent",
				bytes.NewBufferString(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`),
			)
			req.Header.Set("Content-Type", "application/json")
			ctx := context.WithValue(req.Context(), ctxkey.Group, group)
			ctx = context.WithValue(ctx, ctxkey.UserID, userID)
			c.Request = req.WithContext(ctx)
			c.Params = gin.Params{{Key: "modelAction", Value: "/gemini-2.5-pro:generateContent"}}
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID, Concurrency: 10})

			h.GeminiV1BetaModels(c)

			if tc.wantInvalid {
				require.Greater(t, cache.invalidationCount(), 0)
				require.Contains(t, cache.failedForUser(groupID, userID), int64(4001))
			} else {
				require.Equal(t, http.StatusForbidden, rec.Code)
				require.Zero(t, cache.invalidationCount())
				require.Empty(t, cache.failedForUser(groupID, userID))
			}
			require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
		})
	}
}
