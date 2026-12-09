//go:build unit

package handler

import (
	"bytes"
	"context"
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
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func init() {
	gin.SetMode(gin.TestMode)
}

type countTokensTestUpstream struct {
	calls           atomic.Int64
	lastAccountID   atomic.Int64
	lastMethod      string
	lastURL         string
	lastHasDeadline bool
	status          int
	respBody        string
}

func (u *countTokensTestUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.calls.Add(1)
	u.lastAccountID.Store(accountID)
	u.lastMethod = req.Method
	u.lastURL = req.URL.String()
	_, u.lastHasDeadline = req.Context().Deadline()
	status := u.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(u.respBody)),
		Request:    req,
	}, nil
}

func (u *countTokensTestUpstream) DoWithTLS(req *http.Request, proxy string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, accountID, concurrency)
}

func TestGatewayHandler_CountTokens_ForwardsToUpstream(t *testing.T) {
	t.Parallel()

	newHandler := func(t *testing.T, group *service.Group, account *service.Account, upstream *countTokensTestUpstream) *GatewayHandler {
		t.Helper()
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Default.RateMultiplier = 1
		cfg.Gateway.MaxLineSize = 1024 * 1024
		cfg.Gateway.MaxBodySize = 16 << 20
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple}, nil)
		t.Cleanup(billingCache.Stop)
		snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{account}}, nil, nil, nil, nil)
		gateway := service.NewGatewayService(
			nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, nil, cfg,
			snapshot, nil, service.NewBillingService(cfg, nil), nil, billingCache, nil,
			upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		return &GatewayHandler{
			gatewayService:      gateway,
			billingCacheService: billingCache,
			cfg:                 cfg,
			concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(&fakeConcurrencyCache{}), SSEPingFormatClaude, 0),
			maxAccountSwitches:  2,
		}
	}

	t.Run("Anthropic APIKey forwards to upstream /v1/messages/count_tokens", func(t *testing.T) {
		t.Parallel()
		group := &service.Group{ID: 9801, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1}
		account := &service.Account{
			ID: 9802, Name: "anthropic-ct-test", Platform: service.PlatformAnthropic,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			Concurrency: 1, GroupIDs: []int64{group.ID},
			AccountGroups: []service.AccountGroup{{AccountID: 9802, GroupID: group.ID}},
			Credentials:   map[string]any{"api_key": "synthetic-key", "base_url": "https://api.anthropic.com"},
		}
		upstream := &countTokensTestUpstream{status: http.StatusOK, respBody: `{"input_tokens":4242}`}
		h := newHandler(t, group, account, upstream)

		key := &service.APIKey{
			ID: 9803, UserID: 9804, GroupID: &group.ID, Group: group, Status: service.StatusActive,
			User: &service.User{ID: 9804, Status: service.StatusActive, Balance: 100, Concurrency: 10},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx := context.WithValue(context.Background(), ctxkey.Group, group)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewBufferString(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 10})

		h.CountTokens(c)

		require.Equal(t, http.StatusOK, rec.Code)
		require.EqualValues(t, 1, upstream.calls.Load())
		require.True(t, upstream.lastHasDeadline, "count_tokens upstream request must carry a total exchange deadline")
		require.Contains(t, upstream.lastURL, "/v1/messages/count_tokens")
		require.JSONEq(t, `{"input_tokens":4242}`, rec.Body.String())
	})

	t.Run("Anthropic APIKey upstream unsupported 404 returns clean 404 not_found_error", func(t *testing.T) {
		t.Parallel()
		group := &service.Group{ID: 9811, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1}
		account := &service.Account{
			ID: 9812, Name: "anthropic-ct-404", Platform: service.PlatformAnthropic,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			Concurrency: 1, GroupIDs: []int64{group.ID},
			AccountGroups: []service.AccountGroup{{AccountID: 9812, GroupID: group.ID}},
			Credentials:   map[string]any{"api_key": "synthetic-key", "base_url": "https://api.anthropic.com"},
		}
		upstream := &countTokensTestUpstream{
			status:   http.StatusNotFound,
			respBody: `{"error":{"type":"invalid_request_error","message":"Invalid URL (POST /v1/messages/count_tokens)"}}`,
		}
		h := newHandler(t, group, account, upstream)

		key := &service.APIKey{
			ID: 9813, UserID: 9814, GroupID: &group.ID, Group: group, Status: service.StatusActive,
			User: &service.User{ID: 9814, Status: service.StatusActive, Balance: 100, Concurrency: 10},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx := context.WithValue(context.Background(), ctxkey.Group, group)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewBufferString(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 10})

		h.CountTokens(c)

		require.Equal(t, http.StatusNotFound, rec.Code)
		require.EqualValues(t, 1, upstream.calls.Load())
		require.Contains(t, rec.Body.String(), "not_found_error")
		require.Contains(t, rec.Body.String(), "count_tokens endpoint is not supported by upstream")
	})

	t.Run("Antigravity account returns 404 without calling upstream", func(t *testing.T) {
		t.Parallel()
		group := &service.Group{ID: 9821, Hydrated: true, Platform: service.PlatformAntigravity, Status: service.StatusActive, RateMultiplier: 1}
		account := &service.Account{
			ID: 9822, Name: "antigravity-ct", Platform: service.PlatformAntigravity,
			Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true,
			Concurrency: 1, GroupIDs: []int64{group.ID},
			AccountGroups: []service.AccountGroup{{AccountID: 9822, GroupID: group.ID}},
		}
		upstream := &countTokensTestUpstream{status: http.StatusOK, respBody: `{"input_tokens":1}`}
		h := newHandler(t, group, account, upstream)

		key := &service.APIKey{
			ID: 9823, UserID: 9824, GroupID: &group.ID, Group: group, Status: service.StatusActive,
			User: &service.User{ID: 9824, Status: service.StatusActive, Balance: 100, Concurrency: 10},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx := context.WithValue(context.Background(), ctxkey.Group, group)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewBufferString(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 10})

		h.CountTokens(c)

		require.Equal(t, http.StatusNotFound, rec.Code)
		require.EqualValues(t, 0, upstream.calls.Load())
		require.Contains(t, rec.Body.String(), "count_tokens endpoint is not supported for this platform")
	})
}

func TestOpenAIGatewayHandler_CountTokensAndResponsesInputTokens_ForwardToUpstream(t *testing.T) {
	t.Parallel()

	newOpenAIHandler := func(t *testing.T, groupID int64, account service.Account, upstream *countTokensTestUpstream) *OpenAIGatewayHandler {
		t.Helper()
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Default.RateMultiplier = 1
		cfg.Gateway.MaxLineSize = 1024 * 1024
		cfg.Gateway.MaxBodySize = 16 << 20
		admission := *cfg
		admission.RunMode = config.RunModeSimple
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &admission, nil)
		t.Cleanup(billingCache.Stop)
		gateway := service.NewOpenAIGatewayService(
			&openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{account}},
			nil, nil, nil, nil, nil, nil, cfg, nil, nil,
			service.NewBillingService(cfg, nil), nil, billingCache, upstream,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
		)
		t.Cleanup(gateway.StopOpenAICodexTicketHarvester)
		return NewOpenAIGatewayHandler(
			gateway, service.NewConcurrencyService(nil), billingCache,
			service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
			nil, nil, nil, nil, cfg,
		)
	}

	t.Run("OpenAI APIKey /v1/messages/count_tokens bridges to upstream /v1/responses/input_tokens", func(t *testing.T) {
		t.Parallel()
		groupID := int64(9831)
		account := service.Account{
			ID: 9832, Name: "openai-ct-test", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "synthetic-openai-key", "base_url": "https://api.openai.com"},
		}
		upstream := &countTokensTestUpstream{status: http.StatusOK, respBody: `{"object":"response.input_tokens","input_tokens":31337}`}
		h := newOpenAIHandler(t, groupID, account, upstream)

		group := &service.Group{
			ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive,
			Hydrated: true, RateMultiplier: 1, AllowMessagesDispatch: true,
		}
		key := &service.APIKey{
			ID: 9833, UserID: 9834, GroupID: &groupID, Group: group, Status: service.StatusActive,
			User: &service.User{ID: 9834, Status: service.StatusActive, Balance: 100},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID})

		h.CountTokens(c)

		require.Equal(t, http.StatusOK, rec.Code)
		require.EqualValues(t, 1, upstream.calls.Load())
		require.True(t, upstream.lastHasDeadline, "openai count_tokens bridge request must carry a total exchange deadline")
		require.Contains(t, upstream.lastURL, "/v1/responses/input_tokens")
		require.JSONEq(t, `{"input_tokens":31337}`, rec.Body.String())
	})

	t.Run("OpenAI APIKey /v1/responses/input_tokens forwards to official upstream", func(t *testing.T) {
		t.Parallel()
		groupID := int64(9841)
		account := service.Account{
			ID: 9842, Name: "openai-input-tokens-test", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			GroupIDs:    []int64{groupID},
			Credentials: map[string]any{"api_key": "synthetic-openai-key", "base_url": "https://api.openai.com"},
		}
		upstream := &countTokensTestUpstream{status: http.StatusOK, respBody: `{"object":"response.input_tokens","input_tokens":24680}`}
		h := newOpenAIHandler(t, groupID, account, upstream)

		group := &service.Group{
			ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive,
			Hydrated: true, RateMultiplier: 1,
		}
		key := &service.APIKey{
			ID: 9843, UserID: 9844, GroupID: &groupID, Group: group, Status: service.StatusActive,
			User: &service.User{ID: 9844, Status: service.StatusActive, Balance: 100},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/input_tokens", strings.NewReader(`{"model":"gpt-5.4","input":"hi"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID})

		h.ResponsesInputTokens(c)

		require.Equal(t, http.StatusOK, rec.Code)
		require.EqualValues(t, 1, upstream.calls.Load())
		require.True(t, upstream.lastHasDeadline, "openai responses input_tokens request must carry a total exchange deadline")
		require.Contains(t, upstream.lastURL, "/v1/responses/input_tokens")
		require.JSONEq(t, `{"object":"response.input_tokens","input_tokens":24680}`, rec.Body.String())
	})
}

type countTokensTrackingConcurrencyCache struct {
	fakeConcurrencyCache
	mu              sync.Mutex
	userActive      map[int64]int
	accountActive   map[int64]int
	userAcquired    int
	userReleased    int
	accountAcquired int
	accountReleased int
	rejectWaitQueue bool
}

func newCountTokensTrackingConcurrencyCache() *countTokensTrackingConcurrencyCache {
	return &countTokensTrackingConcurrencyCache{
		userActive:    make(map[int64]int),
		accountActive: make(map[int64]int),
	}
}

func (c *countTokensTrackingConcurrencyCache) AcquireUserSlot(_ context.Context, userID int64, maxConcurrency int, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if maxConcurrency > 0 && c.userActive[userID] >= maxConcurrency {
		return false, nil
	}
	c.userActive[userID]++
	c.userAcquired++
	return true, nil
}

func (c *countTokensTrackingConcurrencyCache) ReleaseUserSlot(_ context.Context, userID int64, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.userActive[userID] > 0 {
		c.userActive[userID]--
	}
	c.userReleased++
	return nil
}

func (c *countTokensTrackingConcurrencyCache) IncrementWaitCount(_ context.Context, _ int64, _ int) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.rejectWaitQueue, nil
}

func (c *countTokensTrackingConcurrencyCache) AcquireAccountSlot(_ context.Context, accountID int64, maxConcurrency int, _ string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if maxConcurrency > 0 && c.accountActive[accountID] >= maxConcurrency {
		return false, nil
	}
	c.accountActive[accountID]++
	c.accountAcquired++
	return true, nil
}

func (c *countTokensTrackingConcurrencyCache) ReleaseAccountSlot(_ context.Context, accountID int64, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accountActive[accountID] > 0 {
		c.accountActive[accountID]--
	}
	c.accountReleased++
	return nil
}

type countTokensBodyReadTracker struct {
	reader io.Reader
	reads  atomic.Int64
}

func (r *countTokensBodyReadTracker) Read(p []byte) (int, error) {
	r.reads.Add(1)
	return r.reader.Read(p)
}

func (r *countTokensBodyReadTracker) Close() error { return nil }

func TestCountTokens_ConcurrencySlotsAndBodyLimitGuards(t *testing.T) {
	origWait := countTokensUserSlotWaitTimeout
	countTokensUserSlotWaitTimeout = 40 * time.Millisecond
	t.Cleanup(func() { countTokensUserSlotWaitTimeout = origWait })

	t.Run("Anthropic CountTokens acquires/releases user and account slots and enforces limits", func(t *testing.T) {
		group := &service.Group{ID: 9901, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1}
		account := &service.Account{
			ID: 9902, Name: "anthropic-slot-test", Platform: service.PlatformAnthropic,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			Concurrency: 1, GroupIDs: []int64{group.ID},
			AccountGroups: []service.AccountGroup{{AccountID: 9902, GroupID: group.ID}},
			Credentials:   map[string]any{"api_key": "synthetic-key", "base_url": "https://api.anthropic.com"},
		}
		upstream := &countTokensTestUpstream{status: http.StatusOK, respBody: `{"input_tokens":12}`}
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Default.RateMultiplier = 1
		cfg.Gateway.MaxLineSize = 1024 * 1024
		cfg.Gateway.MaxBodySize = 512
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple}, nil)
		t.Cleanup(billingCache.Stop)
		snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{account}}, nil, nil, nil, nil)
		gateway := service.NewGatewayService(
			nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, nil, cfg,
			snapshot, nil, service.NewBillingService(cfg, nil), nil, billingCache, nil,
			upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		concCache := newCountTokensTrackingConcurrencyCache()
		h := &GatewayHandler{
			gatewayService:      gateway,
			billingCacheService: billingCache,
			cfg:                 cfg,
			concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(concCache), SSEPingFormatClaude, 0),
			maxAccountSwitches:  1,
		}

		makeCtx := func(body string) (*gin.Context, *httptest.ResponseRecorder) {
			key := &service.APIKey{
				ID: 9903, UserID: 9904, GroupID: &group.ID, Group: group, Status: service.StatusActive,
				User: &service.User{ID: 9904, Status: service.StatusActive, Balance: 100, Concurrency: 1},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			ctx := context.WithValue(context.Background(), ctxkey.Group, group)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(body)).WithContext(ctx)
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 1})
			return c, rec
		}

		// 1. Happy path acquires & releases both user and account slots cleanly.
		c, rec := makeCtx(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)
		h.CountTokens(c)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 1, concCache.userAcquired)
		require.Equal(t, 1, concCache.userReleased)
		require.Equal(t, 1, concCache.accountAcquired)
		require.Equal(t, 1, concCache.accountReleased)
		require.Zero(t, concCache.userActive[9904])
		require.Zero(t, concCache.accountActive[9902])

		// 2. Saturated user slot rejects with 429 before forwarding.
		concCache.userActive[9904] = 1
		concCache.rejectWaitQueue = true
		c2, rec2 := makeCtx(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)
		h.CountTokens(c2)
		require.Equal(t, http.StatusTooManyRequests, rec2.Code)
		require.EqualValues(t, 1, upstream.calls.Load())
		concCache.userActive[9904] = 0
		concCache.rejectWaitQueue = false

		// 3. Saturated account slot rejects with 429 and releases user slot.
		concCache.accountActive[9902] = 1
		c3, rec3 := makeCtx(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)
		h.CountTokens(c3)
		require.Equal(t, http.StatusTooManyRequests, rec3.Code)
		require.EqualValues(t, 1, upstream.calls.Load())
		require.Zero(t, concCache.userActive[9904], "user slot must be released when account slot acquisition fails")
		concCache.accountActive[9902] = 0

		// 4. Oversized body rejected with 413 before forwarding.
		oversized := `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"` + strings.Repeat("x", 1024) + `"}]}`
		c4, rec4 := makeCtx(oversized)
		h.CountTokens(c4)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec4.Code)
		require.EqualValues(t, 1, upstream.calls.Load())
		require.Zero(t, concCache.userActive[9904])
	})

	t.Run("OpenAI CountTokens and ResponsesInputTokens enforce user/account slots and body limit", func(t *testing.T) {
		groupID := int64(9911)
		account := service.Account{
			ID: 9912, Name: "openai-slot-test", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			Concurrency: 1, GroupIDs: []int64{groupID},
			Credentials: map[string]any{"api_key": "synthetic-openai-key", "base_url": "https://api.openai.com"},
		}
		upstream := &countTokensTestUpstream{status: http.StatusOK, respBody: `{"object":"response.input_tokens","input_tokens":77}`}
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Default.RateMultiplier = 1
		cfg.Gateway.MaxLineSize = 1024 * 1024
		cfg.Gateway.MaxBodySize = 512
		admission := *cfg
		admission.RunMode = config.RunModeSimple
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &admission, nil)
		t.Cleanup(billingCache.Stop)
		concCache := newCountTokensTrackingConcurrencyCache()
		gateway := service.NewOpenAIGatewayService(
			&openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{account}},
			nil, nil, nil, nil, nil, nil, cfg, nil, nil,
			service.NewBillingService(cfg, nil), nil, billingCache, upstream,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
		)
		t.Cleanup(gateway.StopOpenAICodexTicketHarvester)
		h := NewOpenAIGatewayHandler(
			gateway, service.NewConcurrencyService(concCache), billingCache,
			service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
			nil, nil, nil, nil, cfg,
		)

		group := &service.Group{
			ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive,
			Hydrated: true, RateMultiplier: 1, AllowMessagesDispatch: true,
		}
		makeCtx := func(path, body string) (*gin.Context, *httptest.ResponseRecorder) {
			key := &service.APIKey{
				ID: 9913, UserID: 9914, GroupID: &groupID, Group: group, Status: service.StatusActive,
				User: &service.User{ID: 9914, Status: service.StatusActive, Balance: 100, Concurrency: 1},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 1})
			return c, rec
		}

		// ResponsesInputTokens happy path + account limit + body limit.
		c1, rec1 := makeCtx("/v1/responses/input_tokens", `{"model":"gpt-5.4","input":"hi"}`)
		h.ResponsesInputTokens(c1)
		require.Equal(t, http.StatusOK, rec1.Code)
		require.Equal(t, 1, concCache.userAcquired)
		require.Equal(t, 1, concCache.accountAcquired)
		require.Zero(t, concCache.userActive[9914])
		require.Zero(t, concCache.accountActive[9912])

		concCache.accountActive[9912] = 1
		c2, rec2 := makeCtx("/v1/responses/input_tokens", `{"model":"gpt-5.4","input":"hi"}`)
		h.ResponsesInputTokens(c2)
		require.Equal(t, http.StatusTooManyRequests, rec2.Code)
		require.Zero(t, concCache.userActive[9914])
		concCache.accountActive[9912] = 0

		// OpenAI CountTokens happy path + user saturation + oversized body.
		c3, rec3 := makeCtx("/v1/messages/count_tokens", `{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`)
		h.CountTokens(c3)
		require.Equal(t, http.StatusOK, rec3.Code)
		require.Equal(t, 3, concCache.userAcquired)
		require.Equal(t, 2, concCache.accountAcquired)
		require.Zero(t, concCache.userActive[9914])
		require.Zero(t, concCache.accountActive[9912])

		concCache.userActive[9914] = 1
		concCache.rejectWaitQueue = true
		c4, rec4 := makeCtx("/v1/messages/count_tokens", `{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`)
		h.CountTokens(c4)
		require.Equal(t, http.StatusTooManyRequests, rec4.Code)
		require.Contains(t, rec4.Body.String(), `"type":"error"`, "OpenAI CountTokens must keep Anthropic error envelope")
		concCache.userActive[9914] = 0
		concCache.rejectWaitQueue = false

		bigBody := `{"model":"gpt-5.4","messages":[{"role":"user","content":"` + strings.Repeat("a", 1024) + `"}]}`
		c5, rec5 := makeCtx("/v1/messages/count_tokens", bigBody)
		h.CountTokens(c5)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec5.Code)
		require.Zero(t, concCache.userActive[9914])
	})
}

type grokCountTokensUserRepoStub struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *grokCountTokensUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok {
		return u, nil
	}
	return nil, service.ErrUserNotFound
}

func TestOpenAIGatewayHandler_GrokCountTokens_BillingAndBodySizeGuards(t *testing.T) {
	origGrokLimit := grokCountTokensMaxBodySize
	origWait := countTokensUserSlotWaitTimeout
	grokCountTokensMaxBodySize = 256
	countTokensUserSlotWaitTimeout = 40 * time.Millisecond
	t.Cleanup(func() {
		grokCountTokensMaxBodySize = origGrokLimit
		countTokensUserSlotWaitTimeout = origWait
	})

	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.MaxBodySize = 16 << 20
	userRepo := &grokCountTokensUserRepoStub{users: map[int64]*service.User{}}
	billingCache := service.NewBillingCacheService(nil, userRepo, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	concCache := newCountTokensTrackingConcurrencyCache()
	h := NewOpenAIGatewayHandler(
		nil, service.NewConcurrencyService(concCache), billingCache,
		nil, nil, nil, nil, nil, cfg,
	)

	groupID := int64(9921)
	group := &service.Group{
		ID: groupID, Platform: service.PlatformGrok, Status: service.StatusActive,
		Hydrated: true, RateMultiplier: 1,
	}

	makeReq := func(user *service.User, key *service.APIKey, body io.ReadCloser, contentLen int64) (*gin.Context, *httptest.ResponseRecorder) {
		userRepo.users[user.ID] = user
		key.User = user
		key.GroupID = &groupID
		key.Group = group
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)
		req.Body = body
		req.ContentLength = contentLen
		req.Header.Set("Content-Type", "application/json")
		c.Request = req
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: user.Concurrency})
		return c, rec
	}

	t.Run("zero balance rejected before reading body", func(t *testing.T) {
		tracker := &countTokensBodyReadTracker{reader: strings.NewReader(`{"model":"grok-4","messages":[{"role":"user","content":"hello"}]}`)}
		user := &service.User{ID: 9931, Status: service.StatusActive, Balance: 0, Concurrency: 2}
		key := &service.APIKey{ID: 9931, UserID: user.ID, Status: service.StatusActive}
		c, rec := makeReq(user, key, tracker, 64)

		h.GrokCountTokens(c)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Contains(t, rec.Body.String(), "insufficient_quota")
		require.Zero(t, tracker.reads.Load(), "zero-balance request must fail before reading body or running tiktoken")
	})

	t.Run("balance_disabled user rejected before reading body", func(t *testing.T) {
		tracker := &countTokensBodyReadTracker{reader: strings.NewReader(`{"model":"grok-4","messages":[{"role":"user","content":"hello"}]}`)}
		user := &service.User{ID: 9932, Status: service.StatusActive, Balance: 100, BalanceDisabled: true, Concurrency: 2}
		key := &service.APIKey{ID: 9932, UserID: user.ID, Status: service.StatusActive}
		c, rec := makeReq(user, key, tracker, 64)

		h.GrokCountTokens(c)
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.Contains(t, rec.Body.String(), "BALANCE_DISABLED")
		require.Zero(t, tracker.reads.Load(), "balance_disabled user must fail before reading body")
	})

	t.Run("quota-exhausted API key rejected before reading body", func(t *testing.T) {
		tracker := &countTokensBodyReadTracker{reader: strings.NewReader(`{"model":"grok-4","messages":[{"role":"user","content":"hello"}]}`)}
		user := &service.User{ID: 9933, Status: service.StatusActive, Balance: 100, Concurrency: 2}
		key := &service.APIKey{ID: 9933, UserID: user.ID, Status: service.StatusActive, Quota: 10, QuotaUsed: 10}
		c, rec := makeReq(user, key, tracker, 64)

		h.GrokCountTokens(c)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Contains(t, rec.Body.String(), "API_KEY_QUOTA_EXHAUSTED")
		require.Zero(t, tracker.reads.Load(), "quota-exhausted API key must fail before reading body")
	})

	t.Run("oversized Content-Length rejected with 413 without reading body", func(t *testing.T) {
		payload := `{"model":"grok-4","messages":[{"role":"user","content":"` + strings.Repeat("A", 512) + `"}]}`
		tracker := &countTokensBodyReadTracker{reader: strings.NewReader(payload)}
		user := &service.User{ID: 9934, Status: service.StatusActive, Balance: 100, Concurrency: 2}
		key := &service.APIKey{ID: 9934, UserID: user.ID, Status: service.StatusActive}
		c, rec := makeReq(user, key, tracker, int64(len(payload)))

		h.GrokCountTokens(c)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Zero(t, tracker.reads.Load(), "declared oversized body must be rejected before io.ReadAll")
		require.Zero(t, concCache.userActive[user.ID])
	})

	t.Run("chunked oversized body rejected with 413 via MaxBytesReader", func(t *testing.T) {
		payload := `{"model":"grok-4","messages":[{"role":"user","content":"` + strings.Repeat("B", 1024) + `"}]}`
		user := &service.User{ID: 9935, Status: service.StatusActive, Balance: 100, Concurrency: 2}
		key := &service.APIKey{ID: 9935, UserID: user.ID, Status: service.StatusActive}
		c, rec := makeReq(user, key, io.NopCloser(strings.NewReader(payload)), -1)

		h.GrokCountTokens(c)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Zero(t, concCache.userActive[user.ID])
	})

	t.Run("preread oversized body rejected with 413 before tiktoken", func(t *testing.T) {
		payload := []byte(`{"model":"grok-4","messages":[{"role":"user","content":"` + strings.Repeat("C", 512) + `"}]}`)
		user := &service.User{ID: 9936, Status: service.StatusActive, Balance: 100, Concurrency: 2}
		key := &service.APIKey{ID: 9936, UserID: user.ID, Status: service.StatusActive}
		c, rec := makeReq(user, key, pkghttputil.NewPrereadBody(payload), -1)

		h.GrokCountTokens(c)
		require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
		require.Zero(t, concCache.userActive[user.ID])
	})

	t.Run("eligible paid user within limit succeeds and releases slot", func(t *testing.T) {
		payload := `{"model":"grok-4","messages":[{"role":"user","content":"hello world"}]}`
		user := &service.User{ID: 9937, Status: service.StatusActive, Balance: 50, Concurrency: 2}
		key := &service.APIKey{ID: 9937, UserID: user.ID, Status: service.StatusActive}
		c, rec := makeReq(user, key, io.NopCloser(strings.NewReader(payload)), int64(len(payload)))

		h.GrokCountTokens(c)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"input_tokens"`)
		require.Zero(t, concCache.userActive[user.ID])
	})

	t.Run("client disconnect does not release user slot before GrokCountTokens returns", func(t *testing.T) {
		user := &service.User{ID: 9938, Status: service.StatusActive, Balance: 50, Concurrency: 1}
		key := &service.APIKey{ID: 9938, UserID: user.ID, Status: service.StatusActive}
		userRepo.users[user.ID] = user

		// Acquire user slot directly through the handler helper on a cancellable
		// request context (mirroring GrokCountTokens holding the slot across
		// synchronous local tiktoken CPU work).
		reqCtx, cancel := context.WithCancel(context.Background())
		rec1 := httptest.NewRecorder()
		c1, _ := gin.CreateTestContext(rec1)
		c1.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"grok-4","messages":[{"role":"user","content":"hi"}]}`)).WithContext(reqCtx)
		c1.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: key.ID, UserID: user.ID, User: user, GroupID: &groupID, Group: group, Status: service.StatusActive})
		c1.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: user.ID, Concurrency: 1})

		release1, err := acquireCountTokensUserSlot(c1, h.concurrencyHelper, middleware.AuthSubject{UserID: user.ID, Concurrency: 1})
		require.NoError(t, err)
		require.Equal(t, 1, concCache.userActive[user.ID])

		// Simulate client disconnect mid-estimation: slot MUST stay held until defer release1().
		cancel()
		time.Sleep(25 * time.Millisecond)
		require.Equal(t, 1, concCache.userActive[user.ID], "client disconnect must not prematurely release user slot before local estimation returns")

		// A second concurrent GrokCountTokens request from the same concurrency=1 user must be rejected with 429.
		concCache.rejectWaitQueue = true
		t.Cleanup(func() { concCache.rejectWaitQueue = false })
		payload := `{"model":"grok-4","messages":[{"role":"user","content":"retry after disconnect"}]}`
		c2, rec2 := makeReq(user, &service.APIKey{ID: key.ID, UserID: user.ID, Status: service.StatusActive}, io.NopCloser(strings.NewReader(payload)), int64(len(payload)))
		h.GrokCountTokens(c2)
		require.Equal(t, http.StatusTooManyRequests, rec2.Code, "disconnect-and-retry must not bypass user concurrency cap")

		// Releasing after handler return frees the slot cleanly (and calling twice is safe).
		release1()
		release1()
		require.Zero(t, concCache.userActive[user.ID])
	})
}

func TestCountTokens_BusyAccountFailoverRetry(t *testing.T) {
	origWait := countTokensUserSlotWaitTimeout
	countTokensUserSlotWaitTimeout = 40 * time.Millisecond
	t.Cleanup(func() { countTokensUserSlotWaitTimeout = origWait })

	t.Run("Anthropic CountTokens retries excluding busy account and returns 429 only when all busy", func(t *testing.T) {
		group := &service.Group{ID: 9950, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1}
		accBusy := &service.Account{
			ID: 9951, Name: "anthropic-busy", Platform: service.PlatformAnthropic,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			Priority: 1, Concurrency: 1, GroupIDs: []int64{group.ID},
			AccountGroups: []service.AccountGroup{{AccountID: 9951, GroupID: group.ID}},
			Credentials:   map[string]any{"api_key": "synthetic-key-1", "base_url": "https://api.anthropic.com"},
		}
		accIdle := &service.Account{
			ID: 9952, Name: "anthropic-idle", Platform: service.PlatformAnthropic,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			Priority: 2, Concurrency: 1, GroupIDs: []int64{group.ID},
			AccountGroups: []service.AccountGroup{{AccountID: 9952, GroupID: group.ID}},
			Credentials:   map[string]any{"api_key": "synthetic-key-2", "base_url": "https://api.anthropic.com"},
		}
		upstream := &countTokensTestUpstream{status: http.StatusOK, respBody: `{"input_tokens":88}`}
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Default.RateMultiplier = 1
		cfg.Gateway.MaxLineSize = 1024 * 1024
		cfg.Gateway.MaxBodySize = 16 << 20
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple}, nil)
		t.Cleanup(billingCache.Stop)
		snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{accBusy, accIdle}}, nil, nil, nil, nil)
		gateway := service.NewGatewayService(
			nil, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, nil, cfg,
			snapshot, nil, service.NewBillingService(cfg, nil), nil, billingCache, nil,
			upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		concCache := newCountTokensTrackingConcurrencyCache()
		h := &GatewayHandler{
			gatewayService:      gateway,
			billingCacheService: billingCache,
			cfg:                 cfg,
			concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(concCache), SSEPingFormatClaude, 0),
			maxAccountSwitches:  2,
		}

		makeCtx := func() (*gin.Context, *httptest.ResponseRecorder) {
			key := &service.APIKey{
				ID: 9953, UserID: 9954, GroupID: &group.ID, Group: group, Status: service.StatusActive,
				User: &service.User{ID: 9954, Status: service.StatusActive, Balance: 100, Concurrency: 2},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			ctx := context.WithValue(context.Background(), ctxkey.Group, group)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`)).WithContext(ctx)
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 2})
			return c, rec
		}

		// Account 9951 is busy -> must retry with exclusion and succeed on 9952.
		concCache.accountActive[accBusy.ID] = 1
		c1, rec1 := makeCtx()
		h.CountTokens(c1)
		require.Equal(t, http.StatusOK, rec1.Code)
		require.EqualValues(t, 1, upstream.calls.Load())
		require.EqualValues(t, accIdle.ID, upstream.lastAccountID.Load())
		require.Zero(t, concCache.userActive[9954])
		require.Zero(t, concCache.accountActive[accIdle.ID])

		// Both accounts busy -> must return 429 and release user slot without hitting upstream.
		concCache.accountActive[accIdle.ID] = 1
		c2, rec2 := makeCtx()
		h.CountTokens(c2)
		require.Equal(t, http.StatusTooManyRequests, rec2.Code)
		require.Contains(t, rec2.Body.String(), "rate_limit_error")
		require.EqualValues(t, 1, upstream.calls.Load())
		require.Zero(t, concCache.userActive[9954])
	})

	t.Run("OpenAI CountTokens and ResponsesInputTokens retry excluding busy account", func(t *testing.T) {
		groupID := int64(9960)
		accBusy := service.Account{
			ID: 9961, Name: "openai-busy", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			Priority: 1, Concurrency: 1, GroupIDs: []int64{groupID},
			Credentials: map[string]any{"api_key": "synthetic-openai-1", "base_url": "https://api.openai.com"},
		}
		accIdle := service.Account{
			ID: 9962, Name: "openai-idle", Platform: service.PlatformOpenAI,
			Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
			Priority: 2, Concurrency: 1, GroupIDs: []int64{groupID},
			Credentials: map[string]any{"api_key": "synthetic-openai-2", "base_url": "https://api.openai.com"},
		}
		upstream := &countTokensTestUpstream{status: http.StatusOK, respBody: `{"object":"response.input_tokens","input_tokens":99}`}
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Default.RateMultiplier = 1
		cfg.Gateway.MaxLineSize = 1024 * 1024
		cfg.Gateway.MaxBodySize = 16 << 20
		admission := *cfg
		admission.RunMode = config.RunModeSimple
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &admission, nil)
		t.Cleanup(billingCache.Stop)
		concCache := newCountTokensTrackingConcurrencyCache()
		gateway := service.NewOpenAIGatewayService(
			&openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{accBusy, accIdle}},
			nil, nil, nil, nil, nil, nil, cfg, nil, nil,
			service.NewBillingService(cfg, nil), nil, billingCache, upstream,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
		)
		t.Cleanup(gateway.StopOpenAICodexTicketHarvester)
		h := NewOpenAIGatewayHandler(
			gateway, service.NewConcurrencyService(concCache), billingCache,
			service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
			nil, nil, nil, nil, cfg,
		)
		group := &service.Group{
			ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive,
			Hydrated: true, RateMultiplier: 1, AllowMessagesDispatch: true,
		}
		makeCtx := func(path, body string) (*gin.Context, *httptest.ResponseRecorder) {
			key := &service.APIKey{
				ID: 9963, UserID: 9964, GroupID: &groupID, Group: group, Status: service.StatusActive,
				User: &service.User{ID: 9964, Status: service.StatusActive, Balance: 100, Concurrency: 2},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 2})
			return c, rec
		}

		// Pre-saturate primary account 9961; both CountTokens and ResponsesInputTokens must fail over to 9962.
		concCache.accountActive[accBusy.ID] = 1
		c1, rec1 := makeCtx("/v1/messages/count_tokens", `{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`)
		h.CountTokens(c1)
		require.Equal(t, http.StatusOK, rec1.Code)
		require.EqualValues(t, accIdle.ID, upstream.lastAccountID.Load())
		require.Zero(t, concCache.userActive[9964])
		require.Zero(t, concCache.accountActive[accIdle.ID])

		c2, rec2 := makeCtx("/v1/responses/input_tokens", `{"model":"gpt-5.4","input":"hi"}`)
		h.ResponsesInputTokens(c2)
		require.Equal(t, http.StatusOK, rec2.Code)
		require.EqualValues(t, accIdle.ID, upstream.lastAccountID.Load())
		require.Zero(t, concCache.userActive[9964])
		require.Zero(t, concCache.accountActive[accIdle.ID])

		// Saturate both accounts -> both endpoints return 429 with their respective envelopes and release user slot.
		concCache.accountActive[accIdle.ID] = 1
		callsBefore := upstream.calls.Load()

		c3, rec3 := makeCtx("/v1/messages/count_tokens", `{"model":"gpt-5.4","messages":[{"role":"user","content":"hi"}]}`)
		h.CountTokens(c3)
		require.Equal(t, http.StatusTooManyRequests, rec3.Code)
		require.Contains(t, rec3.Body.String(), `"type":"error"`)
		require.Zero(t, concCache.userActive[9964])

		c4, rec4 := makeCtx("/v1/responses/input_tokens", `{"model":"gpt-5.4","input":"hi"}`)
		h.ResponsesInputTokens(c4)
		require.Equal(t, http.StatusTooManyRequests, rec4.Code)
		require.NotContains(t, rec4.Body.String(), `"type":"error"`)
		require.Contains(t, rec4.Body.String(), `"rate_limit_error"`)
		require.EqualValues(t, callsBefore, upstream.calls.Load())
		require.Zero(t, concCache.userActive[9964])
	})
}
