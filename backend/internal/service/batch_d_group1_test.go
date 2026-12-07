//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type batchDPoolCooldownRepo struct {
	AccountRepository
	modelRateLimitCalls int
	tempUnschedCalls    int
}

func (r *batchDPoolCooldownRepo) SetModelRateLimit(context.Context, int64, string, time.Time, ...string) error {
	r.modelRateLimitCalls++
	return nil
}

func (r *batchDPoolCooldownRepo) SetTempUnschedulable(context.Context, int64, time.Time, string) error {
	r.tempUnschedCalls++
	return nil
}

// #9237: pool-mode accounts skip local 404 model cooldown and transport reachability cooldown.
func TestBatchD_PoolModeExemptFrom404AndTransportCooldown(t *testing.T) {
	t.Run("HandleUpstreamModelNotFound exempts pool mode", func(t *testing.T) {
		repo := &batchDPoolCooldownRepo{}
		rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
		body := []byte(`{"error":{"type":"not_found_error","message":"model not found"}}`)

		poolAcc := &Account{
			ID:          101,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"pool_mode": true},
		}
		require.False(t, rl.HandleUpstreamModelNotFound(context.Background(), poolAcc, "gpt-5.4", http.StatusNotFound, body))
		require.Zero(t, repo.modelRateLimitCalls)

		poolAccWithRule := &Account{
			ID:       105,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"pool_mode":                  true,
				"temp_unschedulable_enabled": true,
				"temp_unschedulable_rules": []any{
					map[string]any{
						"error_code":       float64(http.StatusNotFound),
						"keywords":         []any{"model not found"},
						"duration_minutes": float64(10),
					},
				},
			},
		}
		require.True(t, rl.HandleUpstreamModelNotFound(context.Background(), poolAccWithRule, "gpt-5.4", http.StatusNotFound, body))
		require.Equal(t, 1, repo.modelRateLimitCalls)

		normalAcc := &Account{
			ID:       102,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		}
		require.True(t, rl.HandleUpstreamModelNotFound(context.Background(), normalAcc, "gpt-5.4", http.StatusNotFound, body))
		require.Equal(t, 2, repo.modelRateLimitCalls)
	})

	t.Run("transport reachability cooldown exempts pool mode", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		repo := &batchDPoolCooldownRepo{}
		svc := &OpenAIGatewayService{
			accountRepo: repo,
			cfg:         &config.Config{},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		poolAcc := &Account{
			ID:          103,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"pool_mode": true},
		}
		err := svc.handleOpenAIUpstreamTransportError(context.Background(), c, poolAcc, syscall.ECONNREFUSED, false)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Zero(t, repo.tempUnschedCalls)

		normalAcc := &Account{
			ID:       104,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		}
		err = svc.handleOpenAIUpstreamTransportError(context.Background(), c, normalAcc, syscall.ECONNREFUSED, false)
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, 1, repo.tempUnschedCalls)
	})
}

// #8968: HTTP 408 Request Timeout is classified as failover-eligible.
func TestBatchD_HTTP408FailoverClassification(t *testing.T) {
	class := ClassifyUpstreamFailure(http.StatusRequestTimeout, nil, nil, nil)
	require.True(t, class.Failover)
	require.True(t, ShouldFailoverUpstreamResponse(http.StatusRequestTimeout, nil, nil, false))
}

// #8671: OpenAI OAuth CAS persist prevents stale refresh_token overwrite when rotated concurrently.
type batchDCASAccountRepo struct {
	AccountRepository
	casUpdated bool
	casCalls   int
	gotOldRT   string
	latest     *Account
}

func (r *batchDCASAccountRepo) UpdateOpenAIOAuthCredentialsIfUnchanged(_ context.Context, _ int64, expectedCredentials map[string]any, _ *int64, _ map[string]any) (bool, error) {
	r.casCalls++
	r.gotOldRT, _ = expectedCredentials["refresh_token"].(string)
	return r.casUpdated, nil
}

func (r *batchDCASAccountRepo) GetByID(context.Context, int64) (*Account, error) {
	return r.latest, nil
}

func TestBatchD_OpenAIOAuthCASRefreshPreventsStaleOverwrite(t *testing.T) {
	repo := &batchDCASAccountRepo{
		casUpdated: false,
		latest: &Account{
			ID:          201,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Credentials: map[string]any{"access_token": "winner-at", "refresh_token": "winner-rt"},
		},
	}
	account := &Account{
		ID:          201,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "old-at", "refresh_token": "old-rt"},
	}
	newCreds := map[string]any{"access_token": "stale-at", "refresh_token": "stale-rt"}
	current, applied, err := persistOpenAIRefreshCredentials(context.Background(), repo, account, newCreds)
	require.NoError(t, err)
	require.False(t, applied, "CAS mismatch must report false and not overwrite newer token")
	require.NotNil(t, current)
	require.Equal(t, "winner-rt", current.GetCredential("refresh_token"))
	require.Equal(t, 1, repo.casCalls)
	require.Equal(t, "old-rt", repo.gotOldRT)

	// If CAS reports applied=true but GetByID still reads back unchanged pre-rotation
	// credentials (e.g. stale credentials_cipher), never report applied=true.
	staleReadRepo := &batchDCASAccountRepo{
		casUpdated: true,
		latest: &Account{
			ID:          201,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Credentials: map[string]any{"access_token": "old-at", "refresh_token": "old-rt"},
		},
	}
	_, applied, err = persistOpenAIRefreshCredentials(context.Background(), staleReadRepo, account, newCreds)
	require.Error(t, err)
	require.False(t, applied)
}

// #8577 + #8920: OpenAI pre-output stream idle timeout returns SafeToFailoverAfterWrite
// on the first account, and enforces the 1-switch pre-output timeout budget on the second.
func TestBatchD_OpenAIStreamPreOutputIdleTimeoutFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.Gateway.StreamDataIntervalTimeout = 1
	svc := &OpenAIGatewayService{cfg: cfg}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	// First silent account consumes the 1-switch pre-output timeout budget.
	pr1, pw1 := io.Pipe()
	defer func() { _ = pw1.Close() }()
	resp1 := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       pr1,
	}
	account1 := &Account{ID: 301, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	_, err := svc.handleStreamingResponseWithReasoning(
		context.Background(), resp1, c, account1, time.Now(),
		"gpt-5.4", "gpt-5.4", "",
	)
	var failoverErr *UpstreamFailoverError
	require.True(t, errors.As(err, &failoverErr), "expected failover error on first pre-output idle timeout, got %v", err)
	require.True(t, failoverErr.SafeToFailoverAfterWrite)
	require.True(t, failoverErr.ShouldRetryNextAccount())

	// Second silent account on the same request must NOT fail over again.
	pr2, pw2 := io.Pipe()
	defer func() { _ = pw2.Close() }()
	resp2 := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       pr2,
	}
	account2 := &Account{ID: 302, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
	_, err2 := svc.handleStreamingResponseWithReasoning(
		context.Background(), resp2, c, account2, time.Now(),
		"gpt-5.4", "gpt-5.4", "",
	)
	require.Error(t, err2)
	var secondFailover *UpstreamFailoverError
	require.False(t, errors.As(err2, &secondFailover), "second pre-output idle timeout must stop failover instead of chaining 3+ accounts")

	// newOpenAIFirstOutputTimeoutError shares the same 1-switch budget per request/turn.
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	fe1 := svc.newOpenAIFirstOutputTimeoutError(context.Background(), c2, account1, nil, "", time.Now(), "gpt-5.4", "", time.Second, "semantic_output", nil)
	require.True(t, fe1.ShouldRetryNextAccount())
	fe2 := svc.newOpenAIFirstOutputTimeoutError(context.Background(), c2, account2, nil, "", time.Now(), "gpt-5.4", "", time.Second, "semantic_output", nil)
	require.False(t, fe2.ShouldRetryNextAccount())
	BeginOpsStreamTurn(c2, 2)
	feTurn2 := svc.newOpenAIFirstOutputTimeoutError(context.Background(), c2, account1, nil, "", time.Now(), "gpt-5.4", "", time.Second, "semantic_output", nil)
	require.True(t, feTurn2.ShouldRetryNextAccount())
}

// #9252 + #8560: Capacity shed >8s switches accounts immediately and strips retry-after payload fields.
func TestBatchD_OpenAICapacityShedDelayAndStrip(t *testing.T) {
	body := []byte(`{"error":{"code":"server_is_overloaded","message":"The server is overloaded","retry_after":60,"headers":{"retry-after":"60","Retry-After":"60","X-Keep":"1"}}}`)
	longHeaders := http.Header{"Retry-After": []string{"60"}}
	shortHeaders := http.Header{"Retry-After": []string{"3"}}

	require.False(t, openAICapacityShedAllowsSameAccountRetry(60*time.Second))
	require.True(t, openAICapacityShedAllowsSameAccountRetry(8*time.Second))
	require.True(t, openAICapacityShedAllowsSameAccountRetry(0))

	feLong := newOpenAIUpstreamFailoverError(http.StatusServiceUnavailable, longHeaders, body, "The server is overloaded", false)
	require.False(t, feLong.RetryableOnSameAccount, "Retry-After > 8s must switch accounts instead of retrying same account")
	require.Equal(t, 60*time.Second, feLong.UpstreamRetryAfter)

	// HTTP 503 parses JSON body error.headers.retry-after when HTTP header is absent.
	fe503Body := newOpenAIUpstreamFailoverError(http.StatusServiceUnavailable, nil, body, "The server is overloaded", false)
	require.False(t, fe503Body.RetryableOnSameAccount)
	require.Equal(t, 60*time.Second, fe503Body.UpstreamRetryAfter)

	// HTTP 429 must NOT feed responseBody into retry-after parsing (body may carry
	// account-level long rate-limit duration), while explicit HTTP header still applies.
	fe429BodyOnly := newOpenAIUpstreamFailoverError(http.StatusTooManyRequests, nil, body, "The server is overloaded", false)
	require.True(t, fe429BodyOnly.RetryableOnSameAccount, "429 without Retry-After header must not treat body retry-after as >8s capacity switch")
	require.Zero(t, fe429BodyOnly.UpstreamRetryAfter)

	fe429Header := newOpenAIUpstreamFailoverError(http.StatusTooManyRequests, longHeaders, body, "The server is overloaded", false)
	require.False(t, fe429Header.RetryableOnSameAccount)
	require.Equal(t, 60*time.Second, fe429Header.UpstreamRetryAfter)

	feShort := newOpenAIUpstreamFailoverError(http.StatusServiceUnavailable, shortHeaders, body, "The server is overloaded", false)
	require.True(t, feShort.RetryableOnSameAccount, "Retry-After <= 8s may retry same account")
	require.Equal(t, 3*time.Second, feShort.SameAccountRetryDelay)

	sanitized, changed := sanitizeOpenAICapacityShedErrorCodeForClient(body)
	require.True(t, changed)
	require.Contains(t, string(sanitized), `"server_error"`)
	require.NotContains(t, string(sanitized), `"retry_after"`)
	require.NotContains(t, string(sanitized), `"Retry-After"`)
	require.Contains(t, string(sanitized), `"X-Keep"`)
}
