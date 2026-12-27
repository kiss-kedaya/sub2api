//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type rotatedClaudeTokenRepo struct {
	AccountRepository
	account       *Account
	lookupErr     error
	reads         int
	cooldownCalls int
	errorCalls    int
}

func (r *rotatedClaudeTokenRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	r.reads++
	if r.lookupErr != nil {
		return nil, r.lookupErr
	}
	if r.account == nil {
		return nil, nil
	}
	cp := *r.account
	if r.account.Credentials != nil {
		cp.Credentials = make(map[string]any, len(r.account.Credentials))
		for k, v := range r.account.Credentials {
			cp.Credentials[k] = v
		}
	}
	return &cp, nil
}

func (r *rotatedClaudeTokenRepo) SetTempUnschedulable(_ context.Context, _ int64, _ time.Time, _ string) error {
	r.cooldownCalls++
	return nil
}

func (r *rotatedClaudeTokenRepo) SetError(_ context.Context, _ int64, _ string) error {
	r.errorCalls++
	return nil
}

type rotatedClaudeTokenBody struct {
	io.Reader
	closed bool
}

func (b *rotatedClaudeTokenBody) Close() error {
	b.closed = true
	return nil
}

func TestGatewayService_RotatedClaudeToken_SetupTokenAndOAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, stream := range []bool{false, true} {
		for _, tc := range []struct {
			name          string
			accountType   string
			snapshotToken string
			storedToken   string
			lookupErr     error
			inactive      bool
			unschedulable bool
			rejectRetry   bool
			wantCalls     int
			wantReads     int
			wantCooldown  int
			wantError     int
		}{
			{name: "oauth_rotated", accountType: AccountTypeOAuth, storedToken: "new-token", wantCalls: 2, wantReads: 1},
			{name: "oauth_unchanged", accountType: AccountTypeOAuth, storedToken: "old-token", wantCalls: 1, wantReads: 1, wantCooldown: 1},
			{name: "oauth_lookup_failed", accountType: AccountTypeOAuth, lookupErr: errors.New("database unavailable"), wantCalls: 1, wantReads: 1, wantCooldown: 1},
			{name: "setup_token_rotated", accountType: AccountTypeSetupToken, storedToken: "new-token", wantCalls: 2, wantReads: 1},
			{name: "setup_token_unchanged", accountType: AccountTypeSetupToken, storedToken: "old-token", wantCalls: 1, wantReads: 1, wantError: 1},
			{name: "setup_token_retry_rejected", accountType: AccountTypeSetupToken, storedToken: "new-token", rejectRetry: true, wantCalls: 2, wantReads: 1, wantError: 1},
			{name: "setup_token_disabled_account", accountType: AccountTypeSetupToken, storedToken: "new-token", inactive: true, wantCalls: 1, wantReads: 1, wantError: 1},
			{name: "setup_token_unschedulable_account", accountType: AccountTypeSetupToken, storedToken: "new-token", unschedulable: true, wantCalls: 1, wantReads: 1, wantError: 1},
			{name: "api_key_excluded", accountType: AccountTypeAPIKey, storedToken: "new-token", wantCalls: 1, wantReads: 0, wantError: 1},
		} {
			t.Run(fmt.Sprintf("stream=%t/%s", stream, tc.name), func(t *testing.T) {
				snapshotToken := tc.snapshotToken
				if snapshotToken == "" {
					snapshotToken = "old-token"
				}
				account := &Account{
					ID: 71, Platform: PlatformAnthropic, Type: tc.accountType,
					Status: StatusActive, Schedulable: true, Concurrency: 1,
					Credentials: map[string]any{"access_token": snapshotToken, "refresh_token": "refresh-token", "api_key": snapshotToken},
				}
				latest := *account
				if tc.inactive {
					latest.Status = StatusDisabled
				}
				if tc.unschedulable {
					latest.Schedulable = false
				}
				latest.Credentials = map[string]any{"access_token": tc.storedToken, "refresh_token": "new-refresh-token"}

				repo := &rotatedClaudeTokenRepo{account: account, lookupErr: tc.lookupErr}
				cache := newClaudeTokenCacheStub()
				require.NoError(t, cache.SetAccessToken(context.Background(), ClaudeTokenCacheKey(account), "old-token", time.Hour))

				cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
				calls := 0
				var rejectedBodies []*rotatedClaudeTokenBody
				upstream := &systemOneHTTPUpstream{do: func(req *http.Request) (*http.Response, error) {
					calls++
					if calls == 1 {
						repo.account = &latest
					}
					if calls == 1 || tc.rejectRetry {
						b := &rotatedClaudeTokenBody{Reader: strings.NewReader(`{"type":"error","error":{"type":"authentication_error","message":"OAuth access token has been revoked"}}`)}
						rejectedBodies = append(rejectedBodies, b)
						return &http.Response{StatusCode: http.StatusUnauthorized, Header: make(http.Header), Body: b}, nil
					}
					if stream {
						sse := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-6\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
							"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n" +
							"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
							Body:       io.NopCloser(strings.NewReader(sse)),
						}, nil
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`)),
					}, nil
				}}

				svc := &GatewayService{
					cfg:                 cfg,
					accountRepo:         repo,
					httpUpstream:        upstream,
					claudeTokenProvider: NewClaudeTokenProvider(repo, cache, nil),
					rateLimitService:    &RateLimitService{cfg: cfg, accountRepo: repo},
					deferredService:     &DeferredService{},
				}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				body := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4-6","stream":%t,"max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`, stream))
				parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
				require.NoError(t, err)

				result, err := svc.Forward(context.Background(), c, account, parsed)
				if tc.wantCalls == 2 && !tc.rejectRetry {
					require.NoError(t, err)
					require.NotNil(t, result)
					require.Equal(t, http.StatusOK, rec.Code)
				} else {
					require.Nil(t, result)
					var failover *UpstreamFailoverError
					require.ErrorAs(t, err, &failover)
					require.Equal(t, http.StatusUnauthorized, failover.StatusCode)
					require.False(t, c.Writer.Written(), "leave the response available for account failover")
				}
				require.Equal(t, tc.wantCalls, calls)
				require.Equal(t, tc.wantReads, repo.reads)
				require.Equal(t, tc.wantCooldown, repo.cooldownCalls)
				require.Equal(t, tc.wantError, repo.errorCalls)
				require.Equal(t, snapshotToken, account.GetCredential("access_token"), "do not mutate the shared account snapshot")
				for _, b := range rejectedBodies {
					require.True(t, b.closed)
				}
			})
		}
	}
}

func TestGatewayService_RotatedClaudeToken_RetryBudgetExceeded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origMaxRetryElapsed := maxRetryElapsed
	maxRetryElapsed = 0
	t.Cleanup(func() {
		maxRetryElapsed = origMaxRetryElapsed
	})

	for _, tc := range []struct {
		name         string
		accountType  string
		storedToken  string
		wantReads    int
		wantCooldown int
		wantError    int
	}{
		{name: "setup_token_rotated", accountType: AccountTypeSetupToken, storedToken: "new-token", wantReads: 1},
		{name: "setup_token_unchanged", accountType: AccountTypeSetupToken, storedToken: "old-token", wantReads: 1, wantError: 1},
		{name: "oauth_rotated", accountType: AccountTypeOAuth, storedToken: "new-token", wantReads: 1},
		{name: "oauth_unchanged", accountType: AccountTypeOAuth, storedToken: "old-token", wantReads: 1, wantCooldown: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				ID: 72, Platform: PlatformAnthropic, Type: tc.accountType,
				Status: StatusActive, Schedulable: true, Concurrency: 1,
				Credentials: map[string]any{"access_token": "old-token", "refresh_token": "refresh-token"},
			}
			latest := *account
			latest.Credentials = map[string]any{"access_token": tc.storedToken, "refresh_token": "new-refresh-token"}

			repo := &rotatedClaudeTokenRepo{account: account}
			cache := newClaudeTokenCacheStub()
			require.NoError(t, cache.SetAccessToken(context.Background(), ClaudeTokenCacheKey(account), "old-token", time.Hour))

			cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
			calls := 0
			var rejectedBody *rotatedClaudeTokenBody
			upstream := &systemOneHTTPUpstream{do: func(req *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, "Bearer old-token", getHeaderRaw(req.Header, "authorization"))
				repo.account = &latest
				rejectedBody = &rotatedClaudeTokenBody{Reader: strings.NewReader(`{"type":"error","error":{"type":"authentication_error","message":"OAuth access token has been revoked"}}`)}
				return &http.Response{StatusCode: http.StatusUnauthorized, Header: make(http.Header), Body: rejectedBody}, nil
			}}

			svc := &GatewayService{
				cfg:                 cfg,
				accountRepo:         repo,
				httpUpstream:        upstream,
				claudeTokenProvider: NewClaudeTokenProvider(repo, cache, nil),
				rateLimitService:    &RateLimitService{cfg: cfg, accountRepo: repo},
				deferredService:     &DeferredService{},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			body := []byte(`{"model":"claude-sonnet-4-6","stream":false,"max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`)
			parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
			require.NoError(t, err)

			result, err := svc.Forward(context.Background(), c, account, parsed)
			require.Nil(t, result)
			var failover *UpstreamFailoverError
			require.ErrorAs(t, err, &failover)
			require.Equal(t, http.StatusUnauthorized, failover.StatusCode)
			require.False(t, c.Writer.Written(), "leave the response available for account failover")

			require.Equal(t, 1, calls, "do not retry in-loop once retry budget elapsed")
			require.Equal(t, tc.wantReads, repo.reads)
			require.Equal(t, tc.wantCooldown, repo.cooldownCalls)
			require.Equal(t, tc.wantError, repo.errorCalls)
			require.NotNil(t, rejectedBody)
			require.True(t, rejectedBody.closed)

			if tc.storedToken != "old-token" {
				cached, cacheErr := cache.GetAccessToken(context.Background(), ClaudeTokenCacheKey(account))
				require.NoError(t, cacheErr)
				require.NotEqual(t, "old-token", cached)
			}
		})
	}
}

func TestForwardCountTokens_RotatedClaudeToken(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name        string
		accountType string
		storedToken string
		rejectRetry bool
		wantCalls   int
		wantReads   int
		wantStatus  int
	}{
		{name: "oauth_rotated", accountType: AccountTypeOAuth, storedToken: "new-token", wantCalls: 2, wantReads: 1, wantStatus: http.StatusOK},
		{name: "oauth_unchanged", accountType: AccountTypeOAuth, storedToken: "old-token", wantCalls: 1, wantReads: 1, wantStatus: http.StatusUnauthorized},
		{name: "oauth_retry_rejected", accountType: AccountTypeOAuth, storedToken: "new-token", rejectRetry: true, wantCalls: 2, wantReads: 1, wantStatus: http.StatusUnauthorized},
		{name: "setup_token_rotated", accountType: AccountTypeSetupToken, storedToken: "new-token", wantCalls: 2, wantReads: 1, wantStatus: http.StatusOK},
		{name: "setup_token_unchanged", accountType: AccountTypeSetupToken, storedToken: "old-token", wantCalls: 1, wantReads: 1, wantStatus: http.StatusUnauthorized},
		{name: "setup_token_retry_rejected", accountType: AccountTypeSetupToken, storedToken: "new-token", rejectRetry: true, wantCalls: 2, wantReads: 1, wantStatus: http.StatusUnauthorized},
		{name: "api_key_excluded", accountType: AccountTypeAPIKey, storedToken: "new-token", wantCalls: 1, wantReads: 0, wantStatus: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				ID: 73, Platform: PlatformAnthropic, Type: tc.accountType,
				Status: StatusActive, Schedulable: true, Concurrency: 1,
				Credentials: map[string]any{"access_token": "old-token", "refresh_token": "refresh-token", "api_key": "old-token"},
			}
			latest := *account
			latest.Credentials = map[string]any{"access_token": tc.storedToken, "refresh_token": "new-refresh-token"}

			repo := &rotatedClaudeTokenRepo{account: account}
			cache := newClaudeTokenCacheStub()
			require.NoError(t, cache.SetAccessToken(context.Background(), ClaudeTokenCacheKey(account), "old-token", time.Hour))

			cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
			calls := 0
			var firstWireBody []byte
			var rejectedBodies []*rotatedClaudeTokenBody
			upstream := &systemOneHTTPUpstream{do: func(req *http.Request) (*http.Response, error) {
				calls++
				wireBody, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				_ = req.Body.Close()
				if calls == 1 {
					if account.Type == AccountTypeAPIKey {
						require.Equal(t, "old-token", getHeaderRaw(req.Header, "x-api-key"))
					} else {
						require.Equal(t, "Bearer old-token", getHeaderRaw(req.Header, "authorization"))
					}
					firstWireBody = wireBody
					repo.account = &latest
				} else {
					require.Equal(t, 2, calls, "recover at most once, even if the token rotates again")
					require.Equal(t, "Bearer new-token", getHeaderRaw(req.Header, "authorization"))
					require.Equal(t, firstWireBody, wireBody, "replay the complete count_tokens request")
					require.True(t, rejectedBodies[0].closed)
					latest.Credentials["access_token"] = "third-token"
				}
				if calls == 1 || tc.rejectRetry {
					b := &rotatedClaudeTokenBody{Reader: strings.NewReader(`{"type":"error","error":{"type":"authentication_error","message":"OAuth access token has been revoked"}}`)}
					rejectedBodies = append(rejectedBodies, b)
					return &http.Response{StatusCode: http.StatusUnauthorized, Header: make(http.Header), Body: b}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"input_tokens":42}`)),
				}, nil
			}}

			svc := &GatewayService{
				cfg:                 cfg,
				accountRepo:         repo,
				httpUpstream:        upstream,
				claudeTokenProvider: NewClaudeTokenProvider(repo, cache, nil),
				rateLimitService:    &RateLimitService{cfg: cfg, accountRepo: repo},
				deferredService:     &DeferredService{},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)
			body := []byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hello"}]}`)
			parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), PlatformAnthropic)
			require.NoError(t, err)

			err = svc.ForwardCountTokens(context.Background(), c, account, parsed)
			require.Equal(t, tc.wantStatus, rec.Code)
			if tc.wantStatus == http.StatusOK {
				require.NoError(t, err)
				require.JSONEq(t, `{"input_tokens":42}`, rec.Body.String())
				cached, cacheErr := cache.GetAccessToken(context.Background(), ClaudeTokenCacheKey(account))
				require.NoError(t, cacheErr)
				require.NotEqual(t, "old-token", cached)
			} else {
				require.Error(t, err)
			}

			require.Equal(t, tc.wantCalls, calls)
			require.Equal(t, tc.wantReads, repo.reads)
			// Fork invariant: unbilled count_tokens probes never poison shared account health state.
			require.Zero(t, repo.cooldownCalls)
			require.Zero(t, repo.errorCalls)
			require.Equal(t, "old-token", account.GetCredential("access_token"), "do not mutate the shared account snapshot")
			for _, b := range rejectedBodies {
				require.True(t, b.closed)
			}
		})
	}
}
