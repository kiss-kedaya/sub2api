//go:build unit

package handler

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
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
	lastMethod      string
	lastURL         string
	lastHasDeadline bool
	status          int
	respBody        string
}

func (u *countTokensTestUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls.Add(1)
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
