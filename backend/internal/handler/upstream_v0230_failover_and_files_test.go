//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 5. #9473: FailoverState.ForceCacheBillingFor & ResetForFallbackGroup semantics.
func TestUpstreamV0230_FailoverStateForceCacheBillingFor(t *testing.T) {
	const boundID, otherID = int64(100), int64(200)

	t.Run("back to originally bound account does not force cache billing", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)

		err := newTestFailoverErr(http.StatusTooManyRequests, false, false)
		require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, otherID, "anthropic", maxSameAccountRetries, err))

		require.True(t, fs.ForceCacheBilling)
		require.False(t, fs.ForceCacheBillingFor(boundID))
		require.True(t, fs.ForceCacheBillingFor(otherID))
	})

	t.Run("switched off bound account still forces cache billing", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)

		err := newTestFailoverErr(http.StatusInternalServerError, false, false)
		require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, boundID, "anthropic", maxSameAccountRetries, err))
		require.True(t, fs.ForceCacheBillingFor(otherID))
	})

	t.Run("explicit ForceCacheBilling flag also respects bound account loopback", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)

		err := newTestFailoverErr(http.StatusServiceUnavailable, false, true)
		fs.HandleFailoverError(context.Background(), mock, otherID, service.PlatformAntigravity, maxSameAccountRetries, err)
		require.False(t, fs.ForceCacheBillingFor(boundID))
		require.True(t, fs.ForceCacheBillingFor(otherID))
	})

	t.Run("unbound session ignores SetBoundAccountID and preserves legacy behavior", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		fs.SetBoundAccountID(boundID)

		err := newTestFailoverErr(http.StatusInternalServerError, false, true)
		fs.HandleFailoverError(context.Background(), mock, otherID, "openai", maxSameAccountRetries, err)
		require.True(t, fs.ForceCacheBillingFor(boundID))
		require.True(t, fs.ForceCacheBillingFor(otherID))
	})

	t.Run("ResetForFallbackGroup resets ForceCacheBilling while keeping boundAccountID", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)
		err := newTestFailoverErr(http.StatusInternalServerError, false, false)
		fs.HandleFailoverError(context.Background(), mock, otherID, "anthropic", maxSameAccountRetries, err)
		require.True(t, fs.ForceCacheBilling)

		fs.ResetForFallbackGroup()
		require.False(t, fs.ForceCacheBilling)
		require.False(t, fs.ForceCacheBillingFor(otherID))

		fs.HandleFailoverError(context.Background(), mock, otherID, "anthropic", maxSameAccountRetries, err)
		require.False(t, fs.ForceCacheBillingFor(boundID))
		require.True(t, fs.ForceCacheBillingFor(otherID))
	})
}

type v0230DynamicAccountRepo struct {
	service.AccountRepository
	accounts []*service.Account
}

func (r *v0230DynamicAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	for _, a := range r.accounts {
		if a.ID == id {
			cp := *a
			return &cp, nil
		}
	}
	return nil, service.ErrAccountNotFound
}

func (r *v0230DynamicAccountRepo) listSchedulable() []service.Account {
	out := make([]service.Account, 0, len(r.accounts))
	for _, a := range r.accounts {
		if a.IsSchedulable() {
			out = append(out, *a)
		}
	}
	return out
}

func (r *v0230DynamicAccountRepo) ListSchedulableByGroupID(_ context.Context, _ int64) ([]service.Account, error) {
	return r.listSchedulable(), nil
}

func (r *v0230DynamicAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, _ string) ([]service.Account, error) {
	return r.listSchedulable(), nil
}

func (r *v0230DynamicAccountRepo) ListSchedulableByGroupIDAndPlatforms(_ context.Context, _ int64, _ []string) ([]service.Account, error) {
	return r.listSchedulable(), nil
}

func (r *v0230DynamicAccountRepo) ListSchedulableByPlatform(_ context.Context, _ string) ([]service.Account, error) {
	return r.listSchedulable(), nil
}

type v0230UsageLogRepo struct {
	service.UsageLogRepository
	mu   sync.Mutex
	logs []*service.UsageLog
}

func (r *v0230UsageLogRepo) Create(_ context.Context, log *service.UsageLog) (bool, error) {
	r.mu.Lock()
	r.logs = append(r.logs, log)
	r.mu.Unlock()
	return true, nil
}

func (r *v0230UsageLogRepo) snapshot() []*service.UsageLog {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*service.UsageLog, len(r.logs))
	copy(out, r.logs)
	return out
}

func TestUpstreamV0230_GatewayMessagesForceCacheBillingFollowsServingAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const boundID, otherID = int64(9801), int64(9802)

	for _, tt := range []struct {
		name             string
		bound            int64
		boundUnavailable bool
		boundStatus      int
		otherStatus      int
		wantSeen         []int64
		wantForced       bool
	}{
		{
			name: "back on originally bound account", bound: boundID, boundUnavailable: true,
			boundStatus: http.StatusOK, otherStatus: http.StatusInternalServerError,
			wantSeen: []int64{otherID, boundID},
		},
		{
			name: "switched off bound account", bound: boundID,
			boundStatus: http.StatusInternalServerError, otherStatus: http.StatusOK,
			wantSeen: []int64{boundID, otherID}, wantForced: true,
		},
		{
			name:        "no bound session",
			boundStatus: http.StatusInternalServerError, otherStatus: http.StatusOK,
			wantSeen: []int64{boundID, otherID},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			groupID := int64(9800)
			group := &service.Group{
				ID: groupID, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive,
				RateMultiplier: 1, SubscriptionType: service.SubscriptionTypeStandard,
			}
			newAccount := func(id int64, priority int) *service.Account {
				return &service.Account{
					ID: id, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
					Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: priority,
					Credentials:   map[string]any{"api_key": "test-key"},
					Extra:         map[string]any{"anthropic_passthrough": true},
					AccountGroups: []service.AccountGroup{{AccountID: id, GroupID: groupID}},
				}
			}
			bound := newAccount(boundID, 0)
			other := newAccount(otherID, 1)
			bound.Schedulable = !tt.boundUnavailable

			okBody := `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-20250514","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":3}}`
			errBody := `{"type":"error","error":{"type":"api_error","message":"upstream boom"}}`
			respond := func(status int, onDone func()) func() *http.Response {
				return func() *http.Response {
					if onDone != nil {
						onDone()
					}
					body := okBody
					if status != http.StatusOK {
						body = errBody
					}
					return &http.Response{
						StatusCode: status,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
					}
				}
			}
			upstream := &stickyWritebackUpstream{responses: map[int64]func() *http.Response{
				boundID: respond(tt.boundStatus, nil),
				otherID: respond(tt.otherStatus, func() { bound.Schedulable = true }),
			}}
			usageRepo := &v0230UsageLogRepo{}
			accountRepo := &v0230DynamicAccountRepo{accounts: []*service.Account{bound, other}}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			gw := service.NewGatewayService(
				accountRepo, &fakeGroupRepo{group: group}, usageRepo, nil, nil, nil, nil, &stickyWritebackCache{accountID: tt.bound}, cfg,
				nil, nil, service.NewBillingService(cfg, nil), nil, nil, nil, upstream,
				&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
			)
			billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billingCache.Stop)
			h := NewGatewayHandler(
				gw, nil, nil, nil, nil,
				service.NewConcurrencyService(&fakeConcurrencyCache{}),
				billingCache, nil, nil, nil, nil, nil, nil, cfg, nil,
			)

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			requestBody := `{"model":"claude-sonnet-4-20250514","max_tokens":16,"stream":false,"metadata":{"user_id":"user_9804_account__session_bound-cache-test"},"messages":[{"role":"user","content":"bound cache billing test"}]}`
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(requestBody))
			c.Request.Header.Set("Content-Type", "application/json")
			key := &service.APIKey{ID: 9803, UserID: 9804, GroupID: &groupID, Group: group, User: &service.User{ID: 9804, Balance: 100}}
			c.Set(string(middleware.ContextKeyAPIKey), key)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 9804})

			h.Messages(c)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, tt.wantSeen, upstream.seen)
			logs := usageRepo.snapshot()
			require.Len(t, logs, 1)
			require.Equal(t, tt.wantSeen[len(tt.wantSeen)-1], logs[0].AccountID)
			wantInput, wantCacheRead := 12, 0
			if tt.wantForced {
				wantInput, wantCacheRead = 0, 12
			}
			require.Equal(t, wantInput, logs[0].InputTokens)
			require.Equal(t, wantCacheRead, logs[0].CacheReadTokens)
			require.EqualValues(t, wantInput, gjson.GetBytes(rec.Body.Bytes(), "usage.input_tokens").Int())
		})
	}
}

// 9. #9466: WS per-turn NativeCompactionV2 marking across passthrough and ctx_pool.
func TestUpstreamV0230_WSNativeCompactionPerTurn(t *testing.T) {
	const chat = `{"type":"response.create","model":"gpt-5.6-sol","input":[{"role":"user","content":"hello"}]}`
	const compact = `{"type":"response.create","model":"gpt-5.6-sol","input":[{"type":"compaction_trigger"}]}`
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeCtxPool} {
		t.Run(mode, func(t *testing.T) {
			got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				ingressMode:   mode,
				firstPayload:  chat,
				midPayload:    compact,
				secondPayload: chat,
			})
			require.Len(t, got.logs, 3)
			require.False(t, got.logs[0].NativeCompactionV2)
			require.True(t, got.logs[1].NativeCompactionV2)
			require.False(t, got.logs[2].NativeCompactionV2)

			first := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				ingressMode:  mode,
				firstPayload: compact,
			})
			require.True(t, first.log.NativeCompactionV2)
		})
	}
}

// 15. #9496: EndpointFiles normalization prevents raw file_id metric cardinality explosion.
func TestUpstreamV0230_EndpointFilesNormalization(t *testing.T) {
	for _, path := range []string{
		"/v1/files",
		"/v1/files/file-abc123",
		"/v1/files/file-abc123/content",
		"/openai/v1/files",
		"/openai/v1/files/file-abc123",
		"/files",
		"/files/file-abc123",
		"/files/file-abc123/content",
	} {
		require.Equal(t, EndpointFiles, NormalizeInboundEndpoint(path), path)
	}
	require.NotEqual(t, EndpointFiles, NormalizeInboundEndpoint("/v1/files_other"))
	require.Equal(t, EndpointFiles, DeriveUpstreamEndpoint(EndpointFiles, "/v1/files/file-abc123", service.PlatformOpenAI))
}
