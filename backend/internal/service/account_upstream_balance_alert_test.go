//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

type memoryBalanceCooldownCache struct {
	mu       sync.Mutex
	now      func() time.Time
	entries  map[string]time.Time
	acquired []string
	ttls     []time.Duration
}

func newMemoryBalanceCooldownCache(nowFn func() time.Time) *memoryBalanceCooldownCache {
	return &memoryBalanceCooldownCache{
		now:     nowFn,
		entries: make(map[string]time.Time),
	}
}

func (c *memoryBalanceCooldownCache) HasCooldown(_ context.Context, key string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, ok := c.entries[key]
	if !ok {
		return false, nil
	}
	if !c.now().Before(exp) {
		delete(c.entries, key)
		return false, nil
	}
	return true, nil
}

func (c *memoryBalanceCooldownCache) AcquireCooldown(_ context.Context, key string, ttl time.Duration) (bool, time.Duration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acquired = append(c.acquired, key)
	c.ttls = append(c.ttls, ttl)
	now := c.now()
	if exp, ok := c.entries[key]; ok && now.Before(exp) {
		return false, exp.Sub(now), nil
	}
	c.entries[key] = now.Add(ttl)
	return true, ttl, nil
}

func (c *memoryBalanceCooldownCache) ReleaseCooldown(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
	return nil
}

type spyUpstreamBalancePushNotifier struct {
	mu         sync.Mutex
	userCalls  []spyPushCall
	adminCalls []spyPushCall
	userErr    error
	adminErr   error
}

type spyPushCall struct {
	userID int64
	title  string
	body   string
	group  string
}

func (s *spyUpstreamBalancePushNotifier) PushToUser(_ context.Context, userID int64, title, body, group string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userCalls = append(s.userCalls, spyPushCall{userID: userID, title: title, body: body, group: group})
	return s.userErr
}

func (s *spyUpstreamBalancePushNotifier) PushToAdmins(_ context.Context, title, body, group string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.adminCalls = append(s.adminCalls, spyPushCall{title: title, body: body, group: group})
	return s.adminErr
}

type stubAlertSecurityReader struct {
	SubsiteSecurityReader
	mu            sync.Mutex
	mode          string
	cfg           *email.SMTPConfig
	adminDisabled bool
	err           error
	calls         int
	onGet         func(call int) (string, *email.SMTPConfig, bool, error)
}

func (r *stubAlertSecurityReader) GetSMTPConfig(_ context.Context, _ int64) (string, *email.SMTPConfig, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.onGet != nil {
		return r.onGet(r.calls)
	}
	return r.mode, r.cfg, r.adminDisabled, r.err
}

type spyUpstreamBalanceEmailSender struct {
	mu             sync.Mutex
	calls          []spyEmailCall
	err            error
	securityReader SubsiteSecurityReader
	rateGuard      *email.RateGuard
	guardCache     email.EmailCache
}

func (s *spyUpstreamBalanceEmailSender) SubsiteSecurityReader() SubsiteSecurityReader {
	return s.securityReader
}

func (s *spyUpstreamBalanceEmailSender) AlertEmailRateGuard() (*email.RateGuard, email.EmailCache) {
	return s.rateGuard, s.guardCache
}

type spyEmailCall struct {
	to            string
	subject       string
	body          string
	subsiteTenant *SubsiteTenant
}

func (s *spyUpstreamBalanceEmailSender) SendEmail(ctx context.Context, to, subject, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tenant, _ := SubsiteTenantFromContext(ctx)
	var tenantCopy *SubsiteTenant
	if tenant != nil {
		cp := *tenant
		tenantCopy = &cp
	}
	s.calls = append(s.calls, spyEmailCall{
		to:            to,
		subject:       subject,
		body:          body,
		subsiteTenant: tenantCopy,
	})
	return s.err
}

type spyBalanceCooldownCache struct {
	mu       sync.Mutex
	acquired bool
	err      error
	keys     []string
	ttls     []time.Duration
}

func (s *spyBalanceCooldownCache) AcquireCooldown(_ context.Context, key string, ttl time.Duration) (bool, time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, key)
	s.ttls = append(s.ttls, ttl)
	if s.err != nil {
		return false, 0, s.err
	}
	return s.acquired, ttl, nil
}

type stubBalanceAlertUserRepo struct {
	UserRepository
	users map[int64]*User
}

func (r *stubBalanceAlertUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	u := r.users[id]
	if u == nil {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

type stubBalanceAlertSubsiteRepo struct {
	SubsiteRepository
	subsites map[int64]*Subsite
	domains  map[int64]string
}

func (r *stubBalanceAlertSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	sub := r.subsites[id]
	if sub == nil {
		return nil, ErrSubsiteNotFound
	}
	cp := *sub
	return &cp, nil
}

func (r *stubBalanceAlertSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	dom, ok := r.domains[subsiteID]
	if !ok || dom == "" {
		return "", ErrSubsiteDomainNotFound
	}
	return dom, nil
}

type balanceAlertProbeHTTPStub struct {
	mu        sync.Mutex
	remaining float64
	unit      string
}

func (h *balanceAlertProbeHTTPStub) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return h.DoWithTLS(req, "", 0, 0, nil)
}

func (h *balanceAlertProbeHTTPStub) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	h.mu.Lock()
	rem := h.remaining
	unit := h.unit
	h.mu.Unlock()
	if unit == "" {
		unit = "USD"
	}
	if strings.HasSuffix(req.URL.Path, "/v1/sub2api/billing") {
		body := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T10:00:00Z"}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
	if strings.Contains(req.URL.Path, "/v1/usage") {
		body := `{"isValid":true,"planName":"Pro","remaining":` + formatFloatForTest(rem) + `,"unit":"` + unit + `"}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
	return &http.Response{
		StatusCode: http.StatusNotFound,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{}`)),
	}, nil
}

func formatFloatForTest(v float64) string {
	return strconv.FormatFloat(roundUpstreamBalanceAlertValue(v), 'f', -1, 64)
}

func TestValidateUpstreamBalanceAlertExtra(t *testing.T) {
	t.Run("absent key is a no-op", func(t *testing.T) {
		extra := map[string]any{"note": "keep"}
		require.NoError(t, ValidateUpstreamBalanceAlertExtra(extra))
		require.Equal(t, map[string]any{"note": "keep"}, extra)
	})

	t.Run("nil normalizes to explicit disabled config and clears state on preserve", func(t *testing.T) {
		extra := map[string]any{UpstreamBalanceAlertExtraKey: nil}
		require.NoError(t, ValidateUpstreamBalanceAlertExtra(extra))
		cfg, ok := UpstreamBalanceAlertConfigFromExtra(extra)
		require.True(t, ok)
		require.False(t, cfg.Enabled)
		require.Equal(t, DefaultBalanceLowCooldownMinutes, cfg.CooldownMinutes)
		require.True(t, cfg.NotifyEmail)
		require.True(t, cfg.NotifyBark)

		existing := &Account{
			Extra: map[string]any{
				UpstreamBalanceAlertExtraKey: map[string]any{
					"enabled":          true,
					"threshold":        10.0,
					"cooldown_minutes": 30,
					"notify_email":     true,
					"notify_bark":      true,
				},
				UpstreamBalanceAlertStateExtraKey: map[string]any{
					"alerting":         true,
					"last_notified_at": "2026-12-06T10:00:00Z",
				},
			},
		}
		preserveManagedAccountExtra(existing, extra)
		afterCfg, ok := UpstreamBalanceAlertConfigFromExtra(extra)
		require.True(t, ok)
		require.False(t, afterCfg.Enabled)
		require.Nil(t, UpstreamBalanceAlertStateFromExtra(extra))
	})

	t.Run("normalizes valid config rounding threshold and deduplicating emails while rejecting out-of-range cooldown", func(t *testing.T) {
		extraBadLow := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        12.345678,
				"cooldown_minutes": 2,
			},
		}
		require.Error(t, ValidateUpstreamBalanceAlertExtra(extraBadLow))
		cfgClamped, ok := UpstreamBalanceAlertConfigFromExtra(extraBadLow)
		require.True(t, ok)
		require.Equal(t, MinBalanceLowCooldownMinutes, cfgClamped.CooldownMinutes)

		extra := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        12.345678,
				"cooldown_minutes": 30,
				"notify_email":     true,
				"notify_bark":      false,
				"custom_emails":    []any{"Ops@Example.COM", "ops@example.com", "alerts@sub.example.org"},
			},
		}
		require.NoError(t, ValidateUpstreamBalanceAlertExtra(extra))
		cfg, ok := UpstreamBalanceAlertConfigFromExtra(extra)
		require.True(t, ok)
		require.True(t, cfg.Enabled)
		require.NotNil(t, cfg.Threshold)
		require.Equal(t, 12.3457, *cfg.Threshold)
		require.Equal(t, MinBalanceLowCooldownMinutes, cfg.CooldownMinutes)
		require.True(t, cfg.NotifyEmail)
		require.False(t, cfg.NotifyBark)
		require.Equal(t, []string{"ops@example.com", "alerts@sub.example.org"}, cfg.CustomEmails)

		extraHighCD := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        0,
				"cooldown_minutes": 99999,
			},
		}
		require.Error(t, ValidateUpstreamBalanceAlertExtra(extraHighCD))
		cfgHigh, ok := UpstreamBalanceAlertConfigFromExtra(extraHighCD)
		require.True(t, ok)
		require.Equal(t, MaxBalanceLowCooldownMinutes, cfgHigh.CooldownMinutes)
		require.NotNil(t, cfgHigh.Threshold)
		require.Equal(t, 0.0, *cfgHigh.Threshold)
	})

	t.Run("rejects invalid configs", func(t *testing.T) {
		cases := []struct {
			name string
			val  any
		}{
			{"non-object", "bad"},
			{"missing threshold when enabled", map[string]any{"enabled": true}},
			{"no channels when enabled", map[string]any{"enabled": true, "threshold": 5.0, "notify_email": false, "notify_bark": false}},
			{"negative threshold", map[string]any{"enabled": true, "threshold": -0.01}},
			{"over max threshold", map[string]any{"enabled": true, "threshold": 10000000.1}},
			{"nan threshold", map[string]any{"enabled": true, "threshold": math.NaN()}},
			{"inf threshold", map[string]any{"enabled": true, "threshold": math.Inf(1)}},
			{"negative cooldown", map[string]any{"enabled": true, "threshold": 5.0, "cooldown_minutes": -1}},
			{"fractional cooldown", map[string]any{"enabled": true, "threshold": 5.0, "cooldown_minutes": 10.5}},
			{"bad email format", map[string]any{"enabled": true, "threshold": 5.0, "custom_emails": []any{"not-an-email"}}},
			{"display name email rejected", map[string]any{"enabled": true, "threshold": 5.0, "custom_emails": []any{"Admin <a@b.com>"}}},
			{"crlf email rejected", map[string]any{"enabled": true, "threshold": 5.0, "custom_emails": []any{"a@b.com\r\nBcc:x@y.com"}}},
			{"too many custom emails", map[string]any{"enabled": true, "threshold": 5.0, "custom_emails": []any{"1@a.com", "2@a.com", "3@a.com", "4@a.com", "5@a.com", "6@a.com"}}},
		}
		for _, tc := range cases {
			extra := map[string]any{UpstreamBalanceAlertExtraKey: tc.val}
			require.Error(t, ValidateUpstreamBalanceAlertExtra(extra), tc.name)
		}
	})

	t.Run("preserveManagedAccountExtra strips client state and preserves server state only when enabled", func(t *testing.T) {
		existing := &Account{
			Extra: map[string]any{
				UpstreamBalanceAlertExtraKey: map[string]any{
					"enabled":          true,
					"threshold":        10.0,
					"cooldown_minutes": 60,
					"notify_email":     true,
					"notify_bark":      true,
				},
				UpstreamBalanceAlertStateExtraKey: map[string]any{
					"alerting":         true,
					"last_notified_at": "2026-12-06T09:00:00Z",
				},
			},
		}
		// Client tries to spoof alerting=false while config stays enabled
		incoming := map[string]any{
			UpstreamBalanceAlertStateExtraKey: map[string]any{"alerting": false},
		}
		preserveManagedAccountExtra(existing, incoming)
		state := UpstreamBalanceAlertStateFromExtra(incoming)
		require.NotNil(t, state)
		require.True(t, state.Alerting)
		require.Equal(t, "2026-12-06T09:00:00Z", state.LastNotifiedAt)
	})

	t.Run("duplicateAccountExtra strips alert runtime state while keeping config", func(t *testing.T) {
		cloned, err := duplicateAccountExtra(map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":   true,
				"threshold": 15.0,
			},
			UpstreamBalanceAlertStateExtraKey: map[string]any{
				"alerting": true,
			},
		})
		require.NoError(t, err)
		require.Contains(t, cloned, UpstreamBalanceAlertExtraKey)
		require.NotContains(t, cloned, UpstreamBalanceAlertStateExtraKey)
	})
}

func TestExtractUpstreamBalanceAlertSampleAndBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	fresh := func(data map[string]any, kind string) *UpstreamBillingProbeSnapshot {
		recv := now.Add(-1 * time.Minute)
		until := now.Add(30 * time.Minute)
		return &UpstreamBillingProbeSnapshot{
			Status:       UpstreamBillingProbeStatusOK,
			UpstreamKind: kind,
			Balance: &UpstreamBalanceSnapshot{
				Status:     UpstreamBillingProbeStatusOK,
				Data:       data,
				ReceivedAt: &recv,
				FreshUntil: &until,
			},
		}
	}
	acc := &Account{ID: 1, Type: AccountTypeAPIKey}

	// Sub2API remaining
	bal, unit, ok := extractUpstreamBalanceAlertSample(acc, fresh(map[string]any{"remaining": 8.5, "unit": "CNY"}, UpstreamKindSub2API), now)
	require.True(t, ok)
	require.Equal(t, 8.5, bal)
	require.Equal(t, "CNY", unit)

	// New API wallet_balance wins even if key unlimited=true
	bal, unit, ok = extractUpstreamBalanceAlertSample(acc, fresh(map[string]any{"unlimited": true, "wallet_balance": 3.25, "unit": "USD"}, UpstreamKindNewAPI), now)
	require.True(t, ok)
	require.Equal(t, 3.25, bal)
	require.Equal(t, "USD", unit)

	// New API unlimited without wallet_balance is ignored
	_, _, ok = extractUpstreamBalanceAlertSample(acc, fresh(map[string]any{"unlimited": true}, UpstreamKindNewAPI), now)
	require.False(t, ok)

	// Non-NewAPI unlimited is ignored
	_, _, ok = extractUpstreamBalanceAlertSample(acc, fresh(map[string]any{"unlimited": true, "remaining": 0.0}, UpstreamKindSub2API), now)
	require.False(t, ok)

	// Stale snapshot is ignored
	staleSnap := fresh(map[string]any{"remaining": 1.0}, UpstreamKindSub2API)
	staleUntil := now.Add(-1 * time.Second)
	staleSnap.Balance.FreshUntil = &staleUntil
	_, _, ok = extractUpstreamBalanceAlertSample(acc, staleSnap, now)
	require.False(t, ok)

	// Failed/pending/unsupported ignored
	for _, st := range []string{UpstreamBillingProbeStatusFailed, UpstreamBillingProbeStatusPending, UpstreamBillingProbeStatusUnsupported} {
		badSnap := fresh(map[string]any{"remaining": 1.0}, UpstreamKindSub2API)
		badSnap.Balance.Status = st
		_, _, ok = extractUpstreamBalanceAlertSample(acc, badSnap, now)
		require.False(t, ok, "status=%s", st)
	}

	// Trigger & recovery boundary matrix
	th10 := 10.0
	cfg10 := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &th10}
	require.True(t, shouldTriggerUpstreamBalanceAlert(cfg10, 9.9999))
	require.True(t, shouldTriggerUpstreamBalanceAlert(cfg10, 0))
	require.True(t, shouldTriggerUpstreamBalanceAlert(cfg10, -2))
	require.True(t, shouldTriggerUpstreamBalanceAlert(cfg10, 10.0))
	require.False(t, shouldRecoverUpstreamBalanceAlert(cfg10, &UpstreamBalanceAlertState{Alerting: true}, 10.0))
	require.True(t, shouldRecoverUpstreamBalanceAlert(cfg10, &UpstreamBalanceAlertState{Alerting: true}, 10.01))
	require.False(t, shouldRecoverUpstreamBalanceAlert(cfg10, &UpstreamBalanceAlertState{Alerting: true}, 9.99))

	th0 := 0.0
	cfg0 := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &th0}
	require.True(t, shouldTriggerUpstreamBalanceAlert(cfg0, 0))
	require.True(t, shouldTriggerUpstreamBalanceAlert(cfg0, -0.5))
	require.False(t, shouldTriggerUpstreamBalanceAlert(cfg0, 0.0001))
	require.True(t, shouldRecoverUpstreamBalanceAlert(cfg0, &UpstreamBalanceAlertState{Alerting: true}, 0.01))
	require.False(t, shouldRecoverUpstreamBalanceAlert(cfg0, &UpstreamBalanceAlertState{Alerting: true}, 0))
}

func TestUpstreamBalanceAlertPlatformProbeCooldownAndRecovery(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	repo := &upstreamBillingProbeAccountRepo{
		accounts: map[int64]*Account{
			10: {
				ID:       10,
				Name:     "Platform Relay A",
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Status:   StatusActive,
				Credentials: map[string]any{
					"api_key":  "test-key-must-not-leak",
					"base_url": "https://relay.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":          true,
						"threshold":        10.0,
						"cooldown_minutes": 60,
						"notify_email":     true,
						"notify_bark":      true,
					},
				},
			},
		},
	}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 4.5, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	svc.now = func() time.Time { return now }

	pushSpy := &spyUpstreamBalancePushNotifier{}
	emailSpy := &spyUpstreamBalanceEmailSender{}
	cdSpy := &spyBalanceCooldownCache{acquired: true}
	userRepo := &stubBalanceAlertUserRepo{
		users: map[int64]*User{
			1: {ID: 1, Role: RoleAdmin, Status: StatusActive, Email: "admin@example.com"},
		},
	}
	svc.SetPushNotifier(pushSpy)
	svc.SetCooldownCache(cdSpy)
	svc.emailSender = emailSpy
	svc.SetUserRepository(userRepo)

	// 1. First probe below threshold triggers Bark (admin) + Email (admin) and persists state.
	snap, err := svc.ProbeAccount(context.Background(), 10)
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Len(t, pushSpy.adminCalls, 1)
	require.Empty(t, pushSpy.userCalls)
	require.Len(t, emailSpy.calls, 1)
	require.Equal(t, "admin@example.com", emailSpy.calls[0].to)
	require.Nil(t, emailSpy.calls[0].subsiteTenant)
	require.Contains(t, emailSpy.calls[0].body, "$4.5")
	require.Contains(t, emailSpy.calls[0].body, "$10")
	expectedUpID := resolveUpstreamAlertIdentity(repo.accounts[10], snap)
	require.NotEmpty(t, expectedUpID.Key)
	require.Equal(t, []string{
		"upstream_bal_alert:lease:10",
		upstreamBalanceAlertUpstreamLeaseKeyPrefix + expectedUpID.Key,
		"upstream_bal_alert:cd:10",
		upstreamBalanceAlertUpstreamCooldownKeyPrefix + expectedUpID.Key,
	}, cdSpy.keys)
	require.Equal(t, []time.Duration{
		upstreamBalanceAlertDeliveryLeaseTTL,
		upstreamBalanceAlertDeliveryLeaseTTL,
		60 * time.Minute,
		60 * time.Minute,
	}, cdSpy.ttls)

	saved, err := repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	state := UpstreamBalanceAlertStateFromExtra(saved.Extra)
	require.NotNil(t, state)
	require.True(t, state.Alerting)
	require.NotEmpty(t, state.LastNotifiedAt)
	require.NotNil(t, state.LastBalance)
	require.Equal(t, 4.5, *state.LastBalance)
	require.Equal(t, "USD", state.Unit)

	// 2. Second probe 15m later is suppressed by persisted cooldown.
	now = now.Add(15 * time.Minute)
	_, err = svc.ProbeAccount(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 1)
	require.Len(t, emailSpy.calls, 1)

	// 3. Probe 65m after first alert, but Redis dedupe denies acquisition -> suppressed.
	now = now.Add(50 * time.Minute)
	cdSpy.acquired = false
	_, err = svc.ProbeAccount(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 1)
	require.Len(t, emailSpy.calls, 1)

	// 4. Redis error gracefully falls back to persisted cooldown (which already elapsed) -> sends repeat alert.
	cdSpy.err = errors.New("redis down")
	_, err = svc.ProbeAccount(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 2)
	require.Len(t, emailSpy.calls, 2)

	// 5. Balance recovers above threshold -> clears alerting, records last_recovered_at, sends recovery notice.
	cdSpy.err = nil
	cdSpy.acquired = true
	now = now.Add(5 * time.Minute)
	httpStub.mu.Lock()
	httpStub.remaining = 25.0
	httpStub.mu.Unlock()
	_, err = svc.ProbeAccount(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 3)
	require.Contains(t, pushSpy.adminCalls[2].title, "恢复")
	require.Len(t, emailSpy.calls, 3)
	require.Contains(t, emailSpy.calls[2].subject, "Recovered")

	recovered, err := repo.GetByID(context.Background(), 10)
	require.NoError(t, err)
	recState := UpstreamBalanceAlertStateFromExtra(recovered.Extra)
	require.NotNil(t, recState)
	require.False(t, recState.Alerting)
	require.NotEmpty(t, recState.LastRecoveredAt)
	require.Equal(t, 25.0, *recState.LastBalance)

	// 6. Another healthy probe does NOT re-send recovery notice.
	now = now.Add(5 * time.Minute)
	_, err = svc.ProbeAccount(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 3)
	require.Len(t, emailSpy.calls, 3)
}

func TestUpstreamBalanceAlertSubsiteTenantIsolationAndFailClosed(t *testing.T) {
	now := time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)
	subID := int64(42)
	closedSubID := int64(99)

	repo := &upstreamBillingProbeAccountRepo{
		accounts: map[int64]*Account{
			21: {
				ID:        21,
				Name:      "Partner Relay #1",
				Platform:  PlatformAnthropic,
				Type:      AccountTypeAPIKey,
				Status:    StatusActive,
				SubsiteID: &subID,
				Credentials: map[string]any{
					"api_key":  "test-key-must-not-leak",
					"base_url": "https://partner-upstream.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":          true,
						"threshold":        20.0,
						"cooldown_minutes": 30,
						"notify_email":     true,
						"notify_bark":      true,
					},
				},
			},
			22: {
				ID:        22,
				Name:      "Suspended Subsite Account",
				Platform:  PlatformAnthropic,
				Type:      AccountTypeAPIKey,
				Status:    StatusActive,
				SubsiteID: &closedSubID,
				Credentials: map[string]any{
					"api_key":  "test-key-must-not-leak",
					"base_url": "https://partner-upstream.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":      true,
						"threshold":    20.0,
						"notify_email": true,
						"notify_bark":  true,
					},
				},
			},
		},
	}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 5.0, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	svc.now = func() time.Time { return now }

	pushSpy := &spyUpstreamBalancePushNotifier{}
	emailSpy := &spyUpstreamBalanceEmailSender{}
	subRepo := &stubBalanceAlertSubsiteRepo{
		subsites: map[int64]*Subsite{
			42: {ID: 42, OwnerUserID: 777, Status: SubsiteStatusActive, SiteName: "Aurora Relay"},
			99: {ID: 99, OwnerUserID: 888, Status: SubsiteStatusSuspended, SiteName: "Closed Relay"},
		},
		domains: map[int64]string{
			42: "aurora.example.org",
		},
	}
	userRepo := &stubBalanceAlertUserRepo{
		users: map[int64]*User{
			1:   {ID: 1, Role: RoleAdmin, Status: StatusActive, Email: "platform-admin@example.com"},
			777: {ID: 777, Role: RoleUser, Status: StatusActive, Email: "owner@aurora.example.org"},
			888: {ID: 888, Role: RoleUser, Status: StatusActive, Email: "owner@closed.example.org"},
		},
	}
	svc.SetPushNotifier(pushSpy)
	svc.emailSender = emailSpy
	svc.SetSubsiteRepository(subRepo)
	svc.SetUserRepository(userRepo)

	// Active subsite account: PushToUser(777) ONLY (never PushToAdmins), email branded with Aurora Relay.
	_, err := svc.ProbeAccount(context.Background(), 21)
	require.NoError(t, err)
	require.Empty(t, pushSpy.adminCalls, "subsite alert must never push to platform admins")
	require.Len(t, pushSpy.userCalls, 1)
	require.Equal(t, int64(777), pushSpy.userCalls[0].userID)
	require.Len(t, emailSpy.calls, 1)
	require.Equal(t, "owner@aurora.example.org", emailSpy.calls[0].to)
	require.NotNil(t, emailSpy.calls[0].subsiteTenant)
	require.Equal(t, int64(42), emailSpy.calls[0].subsiteTenant.ID)
	require.Contains(t, emailSpy.calls[0].subject, "Aurora Relay")
	require.Contains(t, emailSpy.calls[0].body, "Aurora Relay")
	require.NotContains(t, strings.ToLower(emailSpy.calls[0].subject+emailSpy.calls[0].body), "kedaya")
	require.NotContains(t, strings.ToLower(emailSpy.calls[0].subject+emailSpy.calls[0].body), "sub2api")

	// Suspended subsite account: strictly fail-closed, zero notifications.
	_, err = svc.ProbeAccount(context.Background(), 22)
	require.NoError(t, err)
	require.Empty(t, pushSpy.adminCalls)
	require.Len(t, pushSpy.userCalls, 1)
	require.Len(t, emailSpy.calls, 1)

	// Without custom SMTP configured, custom_emails MUST be dropped at delivery time
	// and fall back ONLY to the verified subsite owner email (fail-closed).
	now = now.Add(2 * time.Hour)
	repo.mu.Lock()
	repo.accounts[21].Extra[UpstreamBalanceAlertExtraKey] = map[string]any{
		"enabled":          true,
		"threshold":        20.0,
		"cooldown_minutes": 30,
		"notify_email":     true,
		"notify_bark":      false,
		"custom_emails":    []string{"ops-a@aurora.example.org", "ops-b@aurora.example.org"},
	}
	repo.mu.Unlock()
	_, err = svc.ProbeAccount(context.Background(), 21)
	require.NoError(t, err)
	require.Len(t, pushSpy.userCalls, 1, "notify_bark=false must not send Bark")
	require.Len(t, emailSpy.calls, 2, "custom_emails must be dropped when subsite lacks custom SMTP")
	require.Equal(t, "owner@aurora.example.org", emailSpy.calls[1].to)

	// Once custom SMTP is configured and active, custom_emails override owner email
	// while preserving subsite tenant context.
	emailSpy.securityReader = &stubAlertSecurityReader{
		mode: SubsiteSMTPModeCustom,
		cfg:  &email.SMTPConfig{Provider: email.EmailRelayProviderSMTP, Host: "smtp.aurora.example.org", Port: 587, From: "noreply@aurora.example.org"},
	}
	now = now.Add(2 * time.Hour)
	_, err = svc.ProbeAccount(context.Background(), 21)
	require.NoError(t, err)
	require.Len(t, pushSpy.userCalls, 1, "notify_bark=false must not send Bark")
	require.Len(t, emailSpy.calls, 4)
	require.Equal(t, "ops-a@aurora.example.org", emailSpy.calls[2].to)
	require.Equal(t, "ops-b@aurora.example.org", emailSpy.calls[3].to)
	require.NotNil(t, emailSpy.calls[2].subsiteTenant)
	require.Equal(t, int64(42), emailSpy.calls[2].subsiteTenant.ID)
}

func TestUpstreamBalanceAlertLifecycleOnSubsiteAndAdminEdits(t *testing.T) {
	subID := int64(55)
	subsite := &Subsite{ID: subID, OwnerUserID: 500, Status: SubsiteStatusActive, SiteName: "Studio"}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{}}
	smtpReader := &stubAlertSecurityReader{mode: SubsiteSMTPModeInheritPlatform}
	emailSvc := NewEmailService(nil, nil)
	emailSvc.SetSubsiteSecurityReader(smtpReader)
	consoleSvc := &SubsiteConsoleService{accountRepo: repo, emailService: emailSvc}

	// Subsite create rejects invalid alert config.
	_, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 500, SubsiteSelfOperatedAccountCreateInput{
		Name:        "Bad Alert",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{"enabled": true},
		},
	})
	require.Error(t, err)

	// Subsite create MUST reject non-empty custom_emails when subsite uses platform SMTP (H2 fail-closed).
	_, err = consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 500, SubsiteSelfOperatedAccountCreateInput{
		Name:        "Subsite Relay Platform SMTP",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://relay-a.example.com"},
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":       true,
				"threshold":     15.5,
				"custom_emails": []any{"OPS@Example.com"},
			},
		},
	})
	require.ErrorIs(t, err, ErrUpstreamBalanceAlertCustomEmailsRequireCustomSMTP)

	// Enable custom SMTP for subsite: create now accepts & normalizes custom_emails and strips spoofed state.
	smtpReader.mode = SubsiteSMTPModeCustom
	smtpReader.cfg = &email.SMTPConfig{Provider: email.EmailRelayProviderSMTP, Host: "smtp.studio.example.com", Port: 587, From: "noreply@studio.example.com"}

	// Subsite create strips spoofed state and persists normalized config.
	created, err := consoleSvc.CreateOwnerSelfOperatedAccount(context.Background(), subsite, 500, SubsiteSelfOperatedAccountCreateInput{
		Name:        "Subsite Relay",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://relay-a.example.com"},
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        15.5,
				"cooldown_minutes": 30,
				"custom_emails":    []any{"OPS@Example.com"},
			},
			UpstreamBalanceAlertStateExtraKey: map[string]any{"alerting": true},
		},
	})
	require.NoError(t, err)
	require.Nil(t, UpstreamBalanceAlertStateFromExtra(created.Extra))
	cfg, ok := UpstreamBalanceAlertConfigFromExtra(created.Extra)
	require.True(t, ok)
	require.True(t, cfg.Enabled)
	require.Equal(t, 15.5, *cfg.Threshold)
	require.Equal(t, MinBalanceLowCooldownMinutes, cfg.CooldownMinutes)
	require.Equal(t, []string{"ops@example.com"}, cfg.CustomEmails)

	// Simulate persisted alerting state from probe.
	repo.mu.Lock()
	repo.accounts[created.ID].Extra[UpstreamBalanceAlertStateExtraKey] = map[string]any{
		"alerting":         true,
		"last_notified_at": "2026-12-06T09:00:00Z",
	}
	repo.mu.Unlock()

	// Metadata edit without credential change preserves state.
	newName := "Subsite Relay Renamed"
	updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Name: &newName,
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        12.0,
				"cooldown_minutes": 60,
				"notify_email":     true,
				"notify_bark":      true,
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, UpstreamBalanceAlertStateFromExtra(updated.Extra))
	require.True(t, UpstreamBalanceAlertStateFromExtra(updated.Extra).Alerting)

	// Credential change clears stale alerting snapshot while preserving last_notified_at cooldown (H2).
	updatedCreds, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: map[string]any{"api_key": "test-key-rotated-new", "base_url": "https://relay-b.example.com"},
	})
	require.NoError(t, err)
	rotState := UpstreamBalanceAlertStateFromExtra(updatedCreds.Extra)
	require.NotNil(t, rotState)
	require.False(t, rotState.Alerting)
	require.Equal(t, "2026-12-06T09:00:00Z", rotState.LastNotifiedAt)

	// Re-seed state, then disable alert -> clears state.
	repo.mu.Lock()
	repo.accounts[created.ID].Extra[UpstreamBalanceAlertStateExtraKey] = map[string]any{"alerting": true}
	repo.mu.Unlock()
	disabled, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{"enabled": false},
		},
	})
	require.NoError(t, err)
	require.Nil(t, UpstreamBalanceAlertStateFromExtra(disabled.Extra))

	// DuplicateOwnerSelfOperatedAccount copies config but strips runtime alerting state.
	repo.mu.Lock()
	repo.accounts[created.ID].Extra[UpstreamBalanceAlertExtraKey] = map[string]any{
		"enabled":          true,
		"threshold":        10.0,
		"cooldown_minutes": 60,
		"notify_email":     true,
		"notify_bark":      true,
	}
	repo.accounts[created.ID].Extra[UpstreamBalanceAlertStateExtraKey] = map[string]any{"alerting": true}
	repo.mu.Unlock()
	dup, err := consoleSvc.DuplicateOwnerSelfOperatedAccount(context.Background(), subsite, 500, created.ID, "Copy Relay", "")
	require.NoError(t, err)
	dupCfg, ok := UpstreamBalanceAlertConfigFromExtra(dup.Extra)
	require.True(t, ok)
	require.True(t, dupCfg.Enabled)
	require.Nil(t, UpstreamBalanceAlertStateFromExtra(dup.Extra))

	// Main-site adminServiceImpl lifecycle: CreateAccount, UpdateAccount, UpdateAccountExtra, BulkUpdateAccounts.
	adminSvc := &adminServiceImpl{accountRepo: repo}
	_, err = adminSvc.CreateAccount(context.Background(), &CreateAccountInput{
		Name:                 "Admin Invalid Alert",
		Platform:             PlatformOpenAI,
		Type:                 AccountTypeAPIKey,
		Credentials:          map[string]any{"api_key": "test-key-must-not-leak"},
		SkipDefaultGroupBind: true,
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{"enabled": true},
		},
	})
	require.Error(t, err)

	adminAcc, err := adminSvc.CreateAccount(context.Background(), &CreateAccountInput{
		Name:                 "Admin Valid Alert",
		Platform:             PlatformOpenAI,
		Type:                 AccountTypeAPIKey,
		Credentials:          map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://admin-relay.example.com"},
		SkipDefaultGroupBind: true,
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        25.0,
				"cooldown_minutes": 45,
				"notify_email":     true,
				"notify_bark":      true,
			},
			UpstreamBalanceAlertStateExtraKey: map[string]any{"alerting": true},
		},
	})
	require.NoError(t, err)
	require.Nil(t, UpstreamBalanceAlertStateFromExtra(adminAcc.Extra))

	// Seed server alerting state, verify UpdateAccount preserves it on metadata edit & clears on credential change.
	repo.mu.Lock()
	repo.accounts[adminAcc.ID].Extra[UpstreamBalanceAlertStateExtraKey] = map[string]any{
		"alerting":         true,
		"last_notified_at": "2026-12-06T09:00:00Z",
	}
	repo.mu.Unlock()

	adminUpdated, err := adminSvc.UpdateAccount(context.Background(), adminAcc.ID, &UpdateAccountInput{
		Name: "Admin Valid Alert Edited",
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        20.0,
				"cooldown_minutes": 45,
				"notify_email":     true,
				"notify_bark":      true,
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, UpstreamBalanceAlertStateFromExtra(adminUpdated.Extra))
	require.True(t, UpstreamBalanceAlertStateFromExtra(adminUpdated.Extra).Alerting)

	adminCredRotated, err := adminSvc.UpdateAccount(context.Background(), adminAcc.ID, &UpdateAccountInput{
		Credentials: map[string]any{"api_key": "test-key-rotated-admin", "base_url": "https://admin-relay.example.com"},
	})
	require.NoError(t, err)
	adminRotState := UpstreamBalanceAlertStateFromExtra(adminCredRotated.Extra)
	require.NotNil(t, adminRotState)
	require.False(t, adminRotState.Alerting)
	require.Equal(t, "2026-12-06T09:00:00Z", adminRotState.LastNotifiedAt)

	// UpdateAccountExtra strips spoofed state and rejects invalid alert config.
	require.Error(t, adminSvc.UpdateAccountExtra(context.Background(), adminAcc.ID, map[string]any{
		UpstreamBalanceAlertExtraKey: map[string]any{"enabled": true, "threshold": -5.0},
	}))
	require.NoError(t, adminSvc.UpdateAccountExtra(context.Background(), adminAcc.ID, map[string]any{
		UpstreamBalanceAlertStateExtraKey: map[string]any{"alerting": true},
		UpstreamBalanceAlertExtraKey: map[string]any{
			"enabled":   true,
			"threshold": 18.0,
		},
	}))
	afterExtra, err := repo.GetByID(context.Background(), adminAcc.ID)
	require.NoError(t, err)
	afterExtraState := UpstreamBalanceAlertStateFromExtra(afterExtra.Extra)
	require.NotNil(t, afterExtraState)
	require.False(t, afterExtraState.Alerting, "UpdateAccountExtra must not accept spoofed alerting=true")
	require.Equal(t, "2026-12-06T09:00:00Z", afterExtraState.LastNotifiedAt)

	// BulkUpdateAccounts strips spoofed state and validates config.
	_, err = adminSvc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{adminAcc.ID},
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{"enabled": true, "threshold": 5.0, "notify_email": false, "notify_bark": false},
		},
	})
	require.Error(t, err)
	_, err = adminSvc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs: []int64{adminAcc.ID},
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey:      map[string]any{"enabled": true, "threshold": 8.0},
			UpstreamBalanceAlertStateExtraKey: map[string]any{"alerting": true},
		},
	})
	require.NoError(t, err)
	require.NotEmpty(t, repo.bulkUpdates)
	lastBulk := repo.bulkUpdates[len(repo.bulkUpdates)-1]
	require.NotContains(t, lastBulk.Extra, UpstreamBalanceAlertStateExtraKey)
}

func TestUpstreamBalanceAlertRunDueScheduledProbe(t *testing.T) {
	now := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)
	subID := int64(77)
	acc := &Account{
		ID:        301,
		Name:      "Scheduled Subsite Account",
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		Status:    StatusActive,
		SubsiteID: &subID,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://sched-relay.example.com",
		},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        10.0,
				"cooldown_minutes": 60,
				"notify_email":     false,
				"notify_bark":      true,
			},
		},
	}
	baseRepo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{301: acc}}
	dueRepo := &staleDueUpstreamBillingProbeAccountRepo{
		upstreamBillingProbeAccountRepo: baseRepo,
		due:                             []Account{*acc},
	}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 2.0, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(dueRepo, testSvc, nil)
	svc.now = func() time.Time { return now }
	pushSpy := &spyUpstreamBalancePushNotifier{}
	svc.SetPushNotifier(pushSpy)
	svc.SetSubsiteRepository(&stubBalanceAlertSubsiteRepo{
		subsites: map[int64]*Subsite{
			77: {ID: 77, OwnerUserID: 901, Status: SubsiteStatusActive, SiteName: "Nebula Gateway"},
		},
	})

	require.NoError(t, svc.RunDue(context.Background()))
	require.Empty(t, pushSpy.adminCalls)
	require.Len(t, pushSpy.userCalls, 1)
	require.Equal(t, int64(901), pushSpy.userCalls[0].userID)
}

type newAPIAdvancingClockHTTPStub struct {
	onBalance func()
}

func (h *newAPIAdvancingClockHTTPStub) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return h.DoWithTLS(req, "", 0, 0, nil)
}

func (h *newAPIAdvancingClockHTTPStub) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	switch {
	case strings.HasSuffix(req.URL.Path, "/v1/sub2api/billing"):
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"X-New-Api-Version": []string{"0.9.0"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"not found"}`)),
		}, nil
	case strings.Contains(req.URL.Path, "/api/usage/token"):
		if h.onBalance != nil {
			h.onBalance()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}, "X-New-Api-Version": []string{"0.9.0"}},
			Body:       io.NopCloser(strings.NewReader(`{"code":true,"data":{"object":"token_usage","total_granted":5000000,"total_used":4500000,"total_available":500000,"unlimited_quota":false,"user_quota":{"total_available":500000,"total_used":4500000}}}`)),
		}, nil
	case strings.Contains(req.URL.Path, "/api/status"):
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"success":true,"data":{"quota_per_unit":500000}}`)),
		}, nil
	default:
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(`{}`)),
		}, nil
	}
}

func TestUpstreamBalanceAlertUncachedNewAPIProbeWithAdvancingClock(t *testing.T) {
	current := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	repo := &upstreamBillingProbeAccountRepo{
		accounts: map[int64]*Account{
			401: {
				ID:       401,
				Name:     "New API Relay",
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Status:   StatusActive,
				Credentials: map[string]any{
					"api_key":  "test-key-must-not-leak",
					"base_url": "https://newapi-relay.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":          true,
						"threshold":        10.0,
						"cooldown_minutes": 60,
						"notify_email":     false,
						"notify_bark":      true,
					},
				},
			},
		},
	}
	httpStub := &newAPIAdvancingClockHTTPStub{
		onBalance: func() {
			mu.Lock()
			current = current.Add(2 * time.Second)
			mu.Unlock()
		},
	}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	svc.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		current = current.Add(1 * time.Second)
		return current
	}
	pushSpy := &spyUpstreamBalancePushNotifier{}
	svc.SetPushNotifier(pushSpy)

	snap, err := svc.ProbeAccount(context.Background(), 401)
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Equal(t, UpstreamKindNewAPI, snap.UpstreamKind)
	require.Len(t, pushSpy.adminCalls, 1, "uncached New API probe must evaluate with post-probe currentTime so opsFresh succeeds")

	saved, err := repo.GetByID(context.Background(), 401)
	require.NoError(t, err)
	state := UpstreamBalanceAlertStateFromExtra(saved.Extra)
	require.NotNil(t, state)
	require.True(t, state.Alerting)
	require.NotEmpty(t, state.ObservedAt)
	require.NotNil(t, state.LastBalance)
	require.Equal(t, 1.0, *state.LastBalance)
}

func TestUpstreamBalanceAlertTotalFailureDoesNotLockFullCooldown(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	repo := &upstreamBillingProbeAccountRepo{
		accounts: map[int64]*Account{
			402: {
				ID:       402,
				Name:     "Email-Only Relay",
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Status:   StatusActive,
				Credentials: map[string]any{
					"api_key":  "test-key-must-not-leak",
					"base_url": "https://relay-email.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":          true,
						"threshold":        10.0,
						"cooldown_minutes": 10080, // 7 days
						"notify_email":     true,
						"notify_bark":      false,
						"custom_emails":    []string{"ops@example.com"},
					},
				},
			},
		},
	}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 3.0, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	svc.now = func() time.Time { return now }

	emailSpy := &spyUpstreamBalanceEmailSender{err: errors.New("smtp connection refused")}
	cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
	svc.emailSender = emailSpy
	svc.SetCooldownCache(cdCache)

	// 1. First probe fails Email delivery: must NOT commit 7-day cooldown, only 30s lease.
	_, err := svc.ProbeAccount(context.Background(), 402)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 1)

	hasCD, err := cdCache.HasCooldown(context.Background(), "upstream_bal_alert:cd:402")
	require.NoError(t, err)
	require.False(t, hasCD, "total delivery failure must not commit full 7-day cooldown")

	saved, err := repo.GetByID(context.Background(), 402)
	require.NoError(t, err)
	state := UpstreamBalanceAlertStateFromExtra(saved.Extra)
	require.NotNil(t, state)
	require.True(t, state.Alerting)
	require.Empty(t, state.LastNotifiedAt)
	require.Contains(t, state.LastError, "smtp connection refused")

	// 2. Within 30s delivery lease: deduplicated without immediate retry storm.
	now = now.Add(10 * time.Second)
	_, err = svc.ProbeAccount(context.Background(), 402)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 1)

	// 3. After 30s lease expires (well inside 7-day window): retry succeeds and commits full cooldown.
	now = now.Add(25 * time.Second)
	emailSpy.err = nil
	_, err = svc.ProbeAccount(context.Background(), 402)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 2)

	hasCD, err = cdCache.HasCooldown(context.Background(), "upstream_bal_alert:cd:402")
	require.NoError(t, err)
	require.True(t, hasCD, "successful delivery must commit full cooldown")

	saved2, err := repo.GetByID(context.Background(), 402)
	require.NoError(t, err)
	state2 := UpstreamBalanceAlertStateFromExtra(saved2.Extra)
	require.NotNil(t, state2)
	require.NotEmpty(t, state2.LastNotifiedAt)
	require.Empty(t, state2.LastError)
}

func TestUpstreamBalanceAlertCooldownScopedToUpstreamIdentity(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	repo := &upstreamBillingProbeAccountRepo{
		accounts: map[int64]*Account{
			403: {
				ID:       403,
				Name:     "Rotatable Key Relay",
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Status:   StatusActive,
				Credentials: map[string]any{
					"api_key":  "test-key-identity-alpha",
					"base_url": "https://rotatable.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":          true,
						"threshold":        10.0,
						"cooldown_minutes": 60,
						"notify_email":     false,
						"notify_bark":      true,
					},
				},
			},
		},
	}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 2.0, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	svc.now = func() time.Time { return now }

	pushSpy := &spyUpstreamBalancePushNotifier{}
	cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
	svc.SetPushNotifier(pushSpy)
	svc.SetCooldownCache(cdCache)

	// Key A triggers low alert and sets account_id Redis cooldown.
	_, err := svc.ProbeAccount(context.Background(), 403)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 1)

	// Repeated probe with Key A shares account_id cooldown even if state were absent -> suppressed.
	now = now.Add(5 * time.Minute)
	repo.mu.Lock()
	delete(repo.accounts[403].Extra, UpstreamBalanceAlertStateExtraKey)
	repo.mu.Unlock()
	_, err = svc.ProbeAccount(context.Background(), 403)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 1)

	// H2: Rotating to Key B while account_id's 60m Redis cooldown is active MUST NOT bypass cooldown!
	now = now.Add(5 * time.Minute)
	repo.mu.Lock()
	repo.accounts[403].Credentials["api_key"] = "test-key-identity-beta"
	delete(repo.accounts[403].Extra, UpstreamBalanceAlertStateExtraKey)
	repo.mu.Unlock()

	_, err = svc.ProbeAccount(context.Background(), 403)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 1, "rotating api_key must NOT bypass account_id Redis cooldown")

	// After 60m cooldown expires, Key B fires normally.
	now = now.Add(55 * time.Minute)
	_, err = svc.ProbeAccount(context.Background(), 403)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 2)
}

type failOnSecondGetAccountRepo struct {
	*upstreamBillingProbeAccountRepo
	mu        sync.Mutex
	getCalls  int
	secondErr error
	returnNil bool
}

func (r *failOnSecondGetAccountRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	r.getCalls++
	call := r.getCalls
	r.mu.Unlock()
	if call >= 2 {
		if r.returnNil {
			return nil, nil
		}
		return nil, r.secondErr
	}
	return r.upstreamBillingProbeAccountRepo.GetByID(ctx, id)
}

func TestUpstreamBalanceAlertFailClosedOnReloadError(t *testing.T) {
	for _, tc := range []struct {
		name      string
		secondErr error
		returnNil bool
	}{
		{name: "reload returns error", secondErr: errors.New("db timeout")},
		{name: "reload returns nil account", returnNil: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
			baseRepo := &upstreamBillingProbeAccountRepo{
				accounts: map[int64]*Account{
					404: {
						ID:       404,
						Name:     "Reload Fail Relay",
						Platform: PlatformOpenAI,
						Type:     AccountTypeAPIKey,
						Status:   StatusActive,
						Credentials: map[string]any{
							"api_key":  "test-key-must-not-leak",
							"base_url": "https://reload-fail.example.com",
						},
						Extra: map[string]any{
							UpstreamBillingProbeEnabledExtraKey: true,
							UpstreamBalanceAlertExtraKey: map[string]any{
								"enabled":          true,
								"threshold":        10.0,
								"cooldown_minutes": 60,
								"notify_email":     true,
								"notify_bark":      true,
								"custom_emails":    []string{"ops@example.com"},
							},
						},
					},
				},
			}
			flakyRepo := &failOnSecondGetAccountRepo{
				upstreamBillingProbeAccountRepo: baseRepo,
				secondErr:                       tc.secondErr,
				returnNil:                       tc.returnNil,
			}
			httpStub := &balanceAlertProbeHTTPStub{remaining: 1.0, unit: "USD"}
			testSvc := &AccountTestService{
				httpUpstream: httpStub,
				cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
			}
			svc := NewUpstreamBillingProbeService(flakyRepo, testSvc, nil)
			svc.now = func() time.Time { return now }
			pushSpy := &spyUpstreamBalancePushNotifier{}
			emailSpy := &spyUpstreamBalanceEmailSender{}
			svc.SetPushNotifier(pushSpy)
			svc.emailSender = emailSpy

			_, err := svc.ProbeAccount(context.Background(), 404)
			require.NoError(t, err)
			require.Empty(t, pushSpy.adminCalls, "must fail closed when reload fails")
			require.Empty(t, emailSpy.calls, "must fail closed when reload fails")
		})
	}
}

func TestUpstreamBalanceAlertCooldownSuppressedReAlertStillPersistsAlerting(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	repo := &upstreamBillingProbeAccountRepo{
		accounts: map[int64]*Account{
			405: {
				ID:       405,
				Name:     "Flapping Relay",
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Status:   StatusActive,
				Credentials: map[string]any{
					"api_key":  "test-key-must-not-leak",
					"base_url": "https://flap.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":          true,
						"threshold":        10.0,
						"cooldown_minutes": 60,
						"notify_email":     false,
						"notify_bark":      true,
					},
				},
			},
		},
	}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 4.0, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	svc.now = func() time.Time { return now }
	pushSpy := &spyUpstreamBalancePushNotifier{}
	cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
	svc.SetPushNotifier(pushSpy)
	svc.SetCooldownCache(cdCache)

	// 10:00 low -> alerts
	_, err := svc.ProbeAccount(context.Background(), 405)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 1)
	firstNotifiedAt := UpstreamBalanceAlertStateFromExtra(repo.accounts[405].Extra).LastNotifiedAt
	require.NotEmpty(t, firstNotifiedAt)

	// 10:05 recovers -> Alerting=false
	now = now.Add(5 * time.Minute)
	httpStub.mu.Lock()
	httpStub.remaining = 25.0
	httpStub.mu.Unlock()
	_, err = svc.ProbeAccount(context.Background(), 405)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 2)
	require.False(t, UpstreamBalanceAlertStateFromExtra(repo.accounts[405].Extra).Alerting)

	// 10:10 drops again inside 60m cooldown -> no notification, but Alerting=true persisted!
	now = now.Add(5 * time.Minute)
	httpStub.mu.Lock()
	httpStub.remaining = 3.5
	httpStub.mu.Unlock()
	_, err = svc.ProbeAccount(context.Background(), 405)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 2, "re-alert inside cooldown must not deliver duplicate notification")

	state := UpstreamBalanceAlertStateFromExtra(repo.accounts[405].Extra)
	require.NotNil(t, state)
	require.True(t, state.Alerting, "Alerting=true must still be persisted when cooldown suppresses delivery")
	require.Equal(t, firstNotifiedAt, state.LastNotifiedAt, "LastNotifiedAt must remain unchanged when suppressed")
	require.NotNil(t, state.LastBalance)
	require.Equal(t, 3.5, *state.LastBalance)
	require.Equal(t, now.UTC().Format(time.RFC3339Nano), state.ObservedAt)
}

func TestUpstreamBalanceAlertFailedRecoveryRemainsRetryable(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	repo := &upstreamBillingProbeAccountRepo{
		accounts: map[int64]*Account{
			406: {
				ID:       406,
				Name:     "Recovery Retry Relay",
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Status:   StatusActive,
				Credentials: map[string]any{
					"api_key":  "test-key-must-not-leak",
					"base_url": "https://recovery-retry.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":          true,
						"threshold":        10.0,
						"cooldown_minutes": 60,
						"notify_email":     true,
						"notify_bark":      false,
						"custom_emails":    []string{"ops@example.com"},
					},
					UpstreamBalanceAlertStateExtraKey: map[string]any{
						"alerting":         true,
						"last_notified_at": "2026-12-06T09:00:00Z",
						"last_balance":     2.0,
						"unit":             "USD",
					},
				},
			},
		},
	}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 30.0, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	svc.now = func() time.Time { return now }
	emailSpy := &spyUpstreamBalanceEmailSender{err: errors.New("smtp unavailable")}
	cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
	svc.emailSender = emailSpy
	svc.SetCooldownCache(cdCache)

	// 1. Recovery delivery fails -> Alerting=false, RecoveryPending=true, LastRecoveredAt empty.
	_, err := svc.ProbeAccount(context.Background(), 406)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 1)
	state1 := UpstreamBalanceAlertStateFromExtra(repo.accounts[406].Extra)
	require.NotNil(t, state1)
	require.False(t, state1.Alerting)
	require.True(t, state1.RecoveryPending)
	require.Empty(t, state1.LastRecoveredAt)
	require.Contains(t, state1.LastError, "smtp unavailable")

	// 2. After 30s recovery lease expires, healthy probe retries recovery and succeeds!
	now = now.Add(1 * time.Minute)
	emailSpy.err = nil
	_, err = svc.ProbeAccount(context.Background(), 406)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 2)
	require.Contains(t, emailSpy.calls[1].subject, "Recovered")
	state2 := UpstreamBalanceAlertStateFromExtra(repo.accounts[406].Extra)
	require.NotNil(t, state2)
	require.False(t, state2.Alerting)
	require.False(t, state2.RecoveryPending)
	require.NotEmpty(t, state2.LastRecoveredAt)
	require.Empty(t, state2.LastError)

	// 3. Later healthy probe does not re-send recovery.
	now = now.Add(10 * time.Minute)
	_, err = svc.ProbeAccount(context.Background(), 406)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 2)
}

func TestUpstreamBalanceAlertSkipsStaleObservationAndProjectsSnapshotItem(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 10, 0, 0, time.UTC)
	newerObs := time.Date(2026, 12, 6, 12, 5, 0, 0, time.UTC)
	olderRecv := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	freshUntil := now.Add(30 * time.Minute)

	acc := &Account{
		ID:       407,
		Name:     "Monotonic Relay",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://monotonic.example.com",
		},
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        10.0,
				"cooldown_minutes": 60,
				"notify_email":     false,
				"notify_bark":      true,
			},
			UpstreamBalanceAlertStateExtraKey: map[string]any{
				"alerting":          false,
				"last_balance":      40.0,
				"unit":              "USD",
				"observed_at":       newerObs.Format(time.RFC3339Nano),
				"last_recovered_at": newerObs.Format(time.RFC3339),
			},
		},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{407: acc}}
	svc := NewUpstreamBillingProbeService(repo, nil, nil)
	pushSpy := &spyUpstreamBalancePushNotifier{}
	svc.SetPushNotifier(pushSpy)

	staleSnap := &UpstreamBillingProbeSnapshot{
		Status:       UpstreamBillingProbeStatusOK,
		UpstreamKind: UpstreamKindSub2API,
		Balance: &UpstreamBalanceSnapshot{
			Status:     UpstreamBillingProbeStatusOK,
			Data:       map[string]any{"remaining": 1.0, "unit": "USD"},
			ReceivedAt: &olderRecv,
			FreshUntil: &freshUntil,
		},
	}
	svc.evaluateUpstreamBalanceAlert(context.Background(), acc, staleSnap, now)
	require.Empty(t, pushSpy.adminCalls, "stale observation must not fire notification")
	state := UpstreamBalanceAlertStateFromExtra(repo.accounts[407].Extra)
	require.NotNil(t, state)
	require.False(t, state.Alerting)
	require.Equal(t, 40.0, *state.LastBalance)

	// Finding 12: BuildUpstreamBillingRateSnapshotItems projects balance_alert_state for API-key accounts.
	items := BuildUpstreamBillingRateSnapshotItems([]Account{*repo.accounts[407]})
	require.Len(t, items, 1)
	require.NotNil(t, items[0].BalanceAlertState)
	require.False(t, items[0].BalanceAlertState.Alerting)
	require.Equal(t, newerObs.Format(time.RFC3339Nano), items[0].BalanceAlertState.ObservedAt)
}

type unconfiguredBarkPushStub struct {
	spyUpstreamBalancePushNotifier
}

func (*unconfiguredBarkPushStub) BarkReadyForUser(context.Context, int64) bool { return false }
func (*unconfiguredBarkPushStub) BarkReadyForAdmins(context.Context) bool      { return false }

func TestUpstreamBalanceAlertUnconfiguredBarkDoesNotLockCooldownOnEmailFailure(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	repo := &upstreamBillingProbeAccountRepo{
		accounts: map[int64]*Account{
			408: {
				ID:       408,
				Name:     "Email+UnconfiguredBark Relay",
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Status:   StatusActive,
				Credentials: map[string]any{
					"api_key":  "test-key-unconfigured-bark",
					"base_url": "https://unconfigured-bark.example.com",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":          true,
						"threshold":        15.0,
						"cooldown_minutes": 10080,
						"notify_email":     true,
						"notify_bark":      true,
						"custom_emails":    []string{"ops@example.com"},
					},
				},
			},
		},
	}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 4.0, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	svc.now = func() time.Time { return now }

	pushStub := &unconfiguredBarkPushStub{}
	emailSpy := &spyUpstreamBalanceEmailSender{err: errors.New("smtp timeout")}
	cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
	svc.SetPushNotifier(pushStub)
	svc.emailSender = emailSpy
	svc.SetCooldownCache(cdCache)

	_, err := svc.ProbeAccount(context.Background(), 408)
	require.NoError(t, err)
	require.Empty(t, pushStub.adminCalls, "unconfigured Bark must be skipped")
	require.Len(t, emailSpy.calls, 1)

	hasCD, err := cdCache.HasCooldown(context.Background(), "upstream_bal_alert:cd:408")
	require.NoError(t, err)
	require.False(t, hasCD, "skipped Bark + failed Email must not commit 7-day cooldown")

	saved, err := repo.GetByID(context.Background(), 408)
	require.NoError(t, err)
	state := UpstreamBalanceAlertStateFromExtra(saved.Extra)
	require.NotNil(t, state)
	require.Empty(t, state.LastNotifiedAt)
	require.Contains(t, state.LastError, "smtp timeout")

	// After 30s lease expires and SMTP recovers, retry delivers email and commits full cooldown.
	now = now.Add(35 * time.Second)
	emailSpy.err = nil
	_, err = svc.ProbeAccount(context.Background(), 408)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 2)
	hasCD, err = cdCache.HasCooldown(context.Background(), "upstream_bal_alert:cd:408")
	require.NoError(t, err)
	require.True(t, hasCD)
}

type barkOnlySubsitePushSpy struct {
	spyUpstreamBalancePushNotifier
	barkOnlyCalls []spyPushCall
}

func (s *barkOnlySubsitePushSpy) PushBarkToUser(_ context.Context, userID int64, title, body, group string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.barkOnlyCalls = append(s.barkOnlyCalls, spyPushCall{userID: userID, title: title, body: body, group: group})
	return s.userErr
}

func TestUpstreamBalanceAlertSubsiteUsesBarkOnlyPusher(t *testing.T) {
	subsiteID := int64(99)
	acc := &Account{
		ID:        509,
		Name:      "Subsite Ops Account",
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		Status:    StatusActive,
		SubsiteID: &subsiteID,
	}
	threshold := 10.0
	cfg := UpstreamBalanceAlertConfig{
		Enabled:    true,
		Threshold:  &threshold,
		NotifyBark: true,
	}
	audience := &upstreamBalanceAlertAudience{
		isSubsite:       true,
		subsiteID:       subsiteID,
		barkOwnerUserID: 777,
		brandName:       "Aurora Relay",
	}

	svc := &UpstreamBillingProbeService{}
	pushSpy := &barkOnlySubsitePushSpy{}
	svc.SetPushNotifier(pushSpy)

	delivered, err := svc.deliverUpstreamBalanceAlert(context.Background(), acc, cfg, audience, 3.5, "USD", 60*time.Minute, false)
	require.NoError(t, err)
	require.True(t, delivered)
	require.Len(t, pushSpy.barkOnlyCalls, 1, "subsite operational alert must use Bark-only path")
	require.Equal(t, int64(777), pushSpy.barkOnlyCalls[0].userID)
	require.Equal(t, upstreamBalanceAlertPushGroup, pushSpy.barkOnlyCalls[0].group)
	require.Empty(t, pushSpy.userCalls, "subsite operational alert must never fan out through generic PushToUser")
	require.Empty(t, pushSpy.adminCalls)
}

func TestUpstreamBalanceAlertH2_SubsiteCustomEmailsFailClosedWriteAndDelivery(t *testing.T) {
	ctx := context.Background()
	subID := int64(66)
	subsite := &Subsite{ID: subID, OwnerUserID: 601, Status: SubsiteStatusActive, SiteName: "Helios Relay"}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{}}
	smtpReader := &stubAlertSecurityReader{mode: SubsiteSMTPModeInheritPlatform}
	emailSvc := NewEmailService(nil, nil)
	emailSvc.SetSubsiteSecurityReader(smtpReader)
	consoleSvc := &SubsiteConsoleService{accountRepo: repo, emailService: emailSvc}

	// 1. Write-time fail-closed across inherit_platform, disabled, adminDisabled, incomplete custom SMTP, and reader error.
	for _, tc := range []struct {
		name          string
		mode          string
		cfg           *email.SMTPConfig
		adminDisabled bool
		err           error
	}{
		{"inherit_platform", SubsiteSMTPModeInheritPlatform, nil, false, nil},
		{"disabled", SubsiteSMTPModeDisabled, nil, false, nil},
		{"admin_disabled_custom", SubsiteSMTPModeCustom, &email.SMTPConfig{Host: "smtp.helios.example.org"}, true, nil},
		{"incomplete_custom_smtp", SubsiteSMTPModeCustom, &email.SMTPConfig{Host: ""}, false, nil},
		{"reader_error", "", nil, false, errors.New("db unavailable")},
	} {
		t.Run("write_rejects_"+tc.name, func(t *testing.T) {
			smtpReader.mode = tc.mode
			smtpReader.cfg = tc.cfg
			smtpReader.adminDisabled = tc.adminDisabled
			smtpReader.err = tc.err
			_, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, subsite, 601, SubsiteSelfOperatedAccountCreateInput{
				Name:        "Blocked " + tc.name,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "test-key-h2", "base_url": "https://relay.example.com"},
				Extra: map[string]any{
					UpstreamBalanceAlertExtraKey: map[string]any{
						"enabled":       true,
						"threshold":     10.0,
						"custom_emails": []any{"victim@target.example.org"},
					},
				},
			})
			require.ErrorIs(t, err, ErrUpstreamBalanceAlertCustomEmailsRequireCustomSMTP)
		})
	}

	// Create without custom_emails succeeds under platform SMTP, then update with custom_emails is rejected.
	smtpReader.mode = SubsiteSMTPModeInheritPlatform
	smtpReader.cfg = nil
	smtpReader.adminDisabled = false
	smtpReader.err = nil
	acc, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, subsite, 601, SubsiteSelfOperatedAccountCreateInput{
		Name:        "Safe Owner Only",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-h2-safe", "base_url": "https://relay.example.com"},
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":   true,
				"threshold": 10.0,
			},
		},
	})
	require.NoError(t, err)

	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":       true,
				"threshold":     10.0,
				"custom_emails": []any{"victim@target.example.org"},
			},
		},
	})
	require.ErrorIs(t, err, ErrUpstreamBalanceAlertCustomEmailsRequireCustomSMTP)

	// Enable valid custom SMTP -> update succeeds; then disable custom SMTP -> duplicate strips custom_emails.
	smtpReader.mode = SubsiteSMTPModeCustom
	smtpReader.cfg = &email.SMTPConfig{Provider: email.EmailRelayProviderSMTP, Host: "smtp.helios.example.org", Port: 587, From: "noreply@helios.example.org"}
	updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":       true,
				"threshold":     10.0,
				"custom_emails": []any{"ops@helios.example.org"},
			},
		},
	})
	require.NoError(t, err)
	cfgAfter, ok := UpstreamBalanceAlertConfigFromExtra(updated.Extra)
	require.True(t, ok)
	require.Equal(t, []string{"ops@helios.example.org"}, cfgAfter.CustomEmails)

	smtpReader.mode = SubsiteSMTPModeInheritPlatform
	smtpReader.cfg = nil
	dup, err := consoleSvc.DuplicateOwnerSelfOperatedAccount(ctx, subsite, 601, acc.ID, "Cloned Without Custom SMTP", "")
	require.NoError(t, err)
	dupCfg, ok := UpstreamBalanceAlertConfigFromExtra(dup.Extra)
	require.True(t, ok)
	require.Empty(t, dupCfg.CustomEmails, "duplicate must strip custom_emails when custom SMTP is inactive")

	// 2. Delivery-time TOCTOU: custom SMTP active during audience resolution, revoked before SendEmail -> fail closed (0 emails sent).
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	toctouReader := &stubAlertSecurityReader{
		onGet: func(call int) (string, *email.SMTPConfig, bool, error) {
			if call == 1 {
				return SubsiteSMTPModeCustom, &email.SMTPConfig{Provider: email.EmailRelayProviderSMTP, Host: "smtp.helios.example.org", Port: 587}, false, nil
			}
			return SubsiteSMTPModeInheritPlatform, nil, false, nil
		},
	}
	emailSpy := &spyUpstreamBalanceEmailSender{securityReader: toctouReader}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 2.0, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	repo.mu.Lock()
	repo.accounts[acc.ID].Extra[UpstreamBillingProbeEnabledExtraKey] = true
	repo.mu.Unlock()

	probeSvc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	probeSvc.now = func() time.Time { return now }
	probeSvc.emailSender = emailSpy
	probeSvc.SetSubsiteRepository(&stubBalanceAlertSubsiteRepo{
		subsites: map[int64]*Subsite{subID: subsite},
		domains:  map[int64]string{subID: "helios.example.org"},
	})
	probeSvc.SetUserRepository(&stubBalanceAlertUserRepo{
		users: map[int64]*User{
			601: {ID: 601, Role: RoleUser, Status: StatusActive, Email: "owner@helios.example.org"},
		},
	})
	_, err = probeSvc.ProbeAccount(ctx, acc.ID)
	require.NoError(t, err)
	require.Empty(t, emailSpy.calls, "revoked custom SMTP between resolution and send must fail closed and never use platform SMTP")
}

func TestUpstreamBalanceAlertH2_APIKeyRotationAndSubsiteRecipientCooldown(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	subID := int64(88)
	subsite := &Subsite{ID: subID, OwnerUserID: 801, Status: SubsiteStatusActive, SiteName: "Vega Relay"}

	acc1 := &Account{
		ID:        8001,
		Name:      "Subsite Account 1",
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		Status:    StatusActive,
		SubsiteID: &subID,
		Credentials: map[string]any{
			"api_key":  "test-key-rotation-1",
			"base_url": "https://vega-a.example.com",
		},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        10.0,
				"cooldown_minutes": 60,
				"notify_email":     true,
				"notify_bark":      false,
			},
		},
	}
	acc2 := &Account{
		ID:        8002,
		Name:      "Subsite Account 2",
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		Status:    StatusActive,
		SubsiteID: &subID,
		Credentials: map[string]any{
			"api_key":  "test-key-rotation-2",
			"base_url": "https://vega-b.example.com",
		},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        10.0,
				"cooldown_minutes": 60,
				"notify_email":     true,
				"notify_bark":      false,
			},
		},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{8001: acc1, 8002: acc2}}
	httpStub := &balanceAlertProbeHTTPStub{remaining: 1.5, unit: "USD"}
	testSvc := &AccountTestService{
		httpUpstream: httpStub,
		cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
	}
	cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
	guard := email.NewRateGuard()
	guard.SetNowFunc(func() time.Time { return now })
	emailSpy := &spyUpstreamBalanceEmailSender{rateGuard: guard}

	probeSvc := NewUpstreamBillingProbeService(repo, testSvc, nil)
	probeSvc.now = func() time.Time { return now }
	probeSvc.emailSender = emailSpy
	probeSvc.SetCooldownCache(cdCache)
	probeSvc.SetSubsiteRepository(&stubBalanceAlertSubsiteRepo{
		subsites: map[int64]*Subsite{subID: subsite},
		domains:  map[int64]string{subID: "vega.example.org"},
	})
	probeSvc.SetUserRepository(&stubBalanceAlertUserRepo{
		users: map[int64]*User{
			801: {ID: 801, Role: RoleUser, Status: StatusActive, Email: "Owner@Vega.Example.Org"},
		},
	})
	consoleSvc := &SubsiteConsoleService{accountRepo: repo}

	// 1. Account #8001 triggers alert and sets BOTH account_id and (subsite_id, recipient) cooldowns.
	_, err := probeSvc.ProbeAccount(ctx, 8001)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 1)
	require.Equal(t, "owner@vega.example.org", emailSpy.calls[0].to)

	hasAccCD, err := cdCache.HasCooldown(ctx, "upstream_bal_alert:cd:8001")
	require.NoError(t, err)
	require.True(t, hasAccCD)
	rcptKey := upstreamBalanceAlertSubsiteRecipientCooldownKey(subID, "owner@vega.example.org")
	hasRcptCD, err := cdCache.HasCooldown(ctx, rcptKey)
	require.NoError(t, err)
	require.True(t, hasRcptCD)

	// 2. Rotate api_key on #8001 via SubsiteConsoleService: persisted LastNotifiedAt is preserved
	// AND Redis account_id cooldown blocks immediate re-alert.
	now = now.Add(2 * time.Minute)
	updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, 8001, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: map[string]any{"api_key": "test-key-rotated-fake", "base_url": "https://vega-a.example.com"},
	})
	require.NoError(t, err)
	persistedState := UpstreamBalanceAlertStateFromExtra(updated.Extra)
	require.NotNil(t, persistedState)
	require.NotEmpty(t, persistedState.LastNotifiedAt, "rotating api_key must preserve persisted last_notified_at")

	_, err = probeSvc.ProbeAccount(ctx, 8001)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 1, "rotating api_key must NOT bypass cooldown")

	// Even if Redis cooldown cache were wiped/unavailable, persisted last_notified_at STILL blocks #8001!
	probeSvc.SetCooldownCache(nil)
	now = now.Add(2 * time.Minute)
	_, err = probeSvc.ProbeAccount(ctx, 8001)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 1, "persisted last_notified_at must block re-alert even without Redis")
	probeSvc.SetCooldownCache(cdCache)

	// 3. Different account #8002 under the SAME subsite targeting the SAME owner email
	// MUST be suppressed by (subsite_id, normalized_recipient_email) cooldown!
	now = now.Add(2 * time.Minute)
	_, err = probeSvc.ProbeAccount(ctx, 8002)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 1, "different account in same subsite must respect (subsite_id, recipient) cooldown")

	// 4. After 60m cooldown elapses, #8002 delivers cleanly.
	now = now.Add(60 * time.Minute)
	_, err = probeSvc.ProbeAccount(ctx, 8002)
	require.NoError(t, err)
	require.Len(t, emailSpy.calls, 2)
}

func TestUpstreamBalanceAlertH2_EmailRateGuardQuotasAndSyntheticDrop(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)
	subID := int64(91)
	guard := email.NewRateGuard()
	guard.SetNowFunc(func() time.Time { return now })
	smtpReader := &stubAlertSecurityReader{
		mode: SubsiteSMTPModeCustom,
		cfg:  &email.SMTPConfig{Provider: email.EmailRelayProviderSMTP, Host: "smtp.quota.example.org", Port: 587, From: "noreply@quota.example.org"},
	}
	emailSpy := &spyUpstreamBalanceEmailSender{
		securityReader: smtpReader,
		rateGuard:      guard,
	}
	svc := &UpstreamBillingProbeService{}
	svc.emailSender = emailSpy

	threshold := 10.0
	cfg := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &threshold, NotifyEmail: true, NotifyBark: false}
	acc := &Account{ID: 9100, Name: "Quota Test", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, SubsiteID: &subID}

	// 1. Unroutable synthetic domains are dropped before dialing SMTP.
	syntheticAudience := &upstreamBalanceAlertAudience{
		isSubsite:         true,
		subsiteID:         subID,
		brandName:         "Quota Sub",
		emailRecipients:   []string{"a@foo.local", "b@bar.test", "c@baz.invalid", "d@qux.example"},
		usingCustomEmails: true,
	}
	delivered, err := svc.deliverUpstreamBalanceAlert(ctx, acc, cfg, syntheticAudience, 2.0, "USD", 5*time.Minute, true)
	require.NoError(t, err)
	require.False(t, delivered)
	require.Empty(t, emailSpy.calls, "synthetic domains must be dropped before SendEmail")

	// 2. Per-recipient hourly cap (6/hour) stops repeated deliveries to the same recipient.
	singleAudience := &upstreamBalanceAlertAudience{
		isSubsite:       false,
		brandName:       "Platform",
		emailRecipients: []string{"single@example.com"},
	}
	for i := 0; i < 8; i++ {
		_, _ = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: int64(9200 + i), Name: "P", Platform: PlatformOpenAI}, cfg, singleAudience, 1.0, "USD", 5*time.Minute, true)
	}
	require.Len(t, emailSpy.calls, email.EmailGuardUpstreamBalanceAlertHourlyCap, "per-recipient hourly cap must enforce limit=6")

	// 3. Per-subsite hourly quota (20/hour) stops blasting distinct recipients across many accounts.
	emailSpy.calls = nil
	for i := 0; i < 25; i++ {
		aud := &upstreamBalanceAlertAudience{
			isSubsite:         true,
			subsiteID:         subID,
			brandName:         "Quota Sub",
			emailRecipients:   []string{"victim-" + strconv.Itoa(i) + "@example.org"},
			usingCustomEmails: true,
		}
		_, _ = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: int64(9300 + i), Name: "S", Platform: PlatformOpenAI, SubsiteID: &subID}, cfg, aud, 1.0, "USD", 5*time.Minute, false)
	}
	require.Len(t, emailSpy.calls, email.EmailGuardSubsiteAlertHourlyCap, "per-subsite hourly quota must cap total subsite alert emails at 20/hr")

	// 4. Concurrent deliveries against shared emailRateGuard are race-free.
	emailSpy.calls = nil
	subID2 := int64(92)
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			aud := &upstreamBalanceAlertAudience{
				isSubsite:         true,
				subsiteID:         subID2,
				brandName:         "Concurrent Sub",
				emailRecipients:   []string{"user-" + strconv.Itoa(idx) + "@example.org"},
				usingCustomEmails: true,
			}
			_, _ = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: int64(9400 + idx), Name: "C", Platform: PlatformOpenAI, SubsiteID: &subID2}, cfg, aud, 1.0, "USD", 5*time.Minute, false)
		}(i)
	}
	wg.Wait()
	require.Len(t, emailSpy.calls, email.EmailGuardSubsiteAlertHourlyCap, "concurrent subsite alert fan-out must never exceed subsite hourly quota")
}

func TestUpstreamBalanceAlertH2_RealEmailServiceUsesDistributedRateGuardAndBlocksCustomSMTPFallback(t *testing.T) {
	ctx := context.Background()
	subID := int64(95)
	dist := &stubDistributedEmailGuardCache{allowed: false, reason: "event_cap"}
	emailSvc := NewEmailService(nil, dist)
	emailSvc.SetSubsiteSecurityReader(&stubAlertSecurityReader{
		mode: SubsiteSMTPModeCustom,
		cfg:  &email.SMTPConfig{Provider: email.EmailRelayProviderSMTP, Host: "smtp.sub95.example.org", Port: 587, From: "noreply@sub95.example.org"},
	})

	svc := NewUpstreamBillingProbeService(nil, nil, nil)
	svc.SetEmailService(emailSvc)

	threshold := 10.0
	cfg := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &threshold, NotifyEmail: true, NotifyBark: false}
	acc := &Account{ID: 9501, Name: "Prod Wired Subsite", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, SubsiteID: &subID}
	aud := &upstreamBalanceAlertAudience{
		isSubsite:         true,
		subsiteID:         subID,
		subsiteTenant:     &SubsiteTenant{ID: subID, Status: SubsiteStatusActive, SiteName: "Sub95"},
		brandName:         "Sub95",
		emailRecipients:   []string{"ops@sub95.example.org"},
		usingCustomEmails: true,
	}

	// 1. Distributed rate guard denial suppresses delivery BEFORE attempting SMTP dial.
	delivered, err := svc.deliverUpstreamBalanceAlert(ctx, acc, cfg, aud, 1.0, "USD", 60*time.Minute, false)
	require.NoError(t, err)
	require.False(t, delivered)
	require.Equal(t, int64(1), dist.called.Load(), "real *EmailService path must invoke distributed emailRateGuard")

	// 2. When custom SMTP is revoked mid-flight (now inherit_platform), usingCustomEmails MUST fail closed
	// and NEVER fall through to platform SMTP pool (even if distributed rate guard allows).
	dist2 := &stubDistributedEmailGuardCache{allowed: true, reason: "ok"}
	platformSettings := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost: "127.0.0.1",
		SettingKeySMTPPort: "1",
		SettingKeySMTPFrom: "noreply@platform.example.com",
	}}
	emailSvc2 := NewEmailService(platformSettings, dist2)
	emailSvc2.SetSubsiteSecurityReader(&stubAlertSecurityReader{mode: SubsiteSMTPModeInheritPlatform})
	svc2 := NewUpstreamBillingProbeService(nil, nil, nil)
	svc2.SetEmailService(emailSvc2)

	delivered, err = svc2.deliverUpstreamBalanceAlert(ctx, acc, cfg, aud, 1.0, "USD", 60*time.Minute, false)
	require.NoError(t, err)
	require.False(t, delivered, "revoked custom SMTP must never fall back to platform SMTP for custom_emails")
	require.Equal(t, int64(2), dist2.called.Load(), "per-recipient + per-subsite distributed rate guard checks must run")
}

type blockingAlertEmailSender struct {
	spyUpstreamBalanceEmailSender
	onSend func(to string) error
}

func (s *blockingAlertEmailSender) SendEmail(ctx context.Context, to, subject, body string) error {
	if s.onSend != nil {
		if err := s.onSend(to); err != nil {
			return err
		}
	}
	return s.spyUpstreamBalanceEmailSender.SendEmail(ctx, to, subject, body)
}

type freshSMTPTestSecurityRepo struct {
	SubsiteSecurityRepository
	mu  sync.Mutex
	cfg *SubsiteSecurityConfig
	err error
}

func (r *freshSMTPTestSecurityRepo) GetBySubsiteID(_ context.Context, _ int64) (*SubsiteSecurityConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	return CloneSubsiteSecurityConfig(r.cfg), nil
}

type unavailableSecurityVersionStore struct{}

func (unavailableSecurityVersionStore) GetVersion(context.Context, int64) (string, bool) {
	return "", false
}
func (unavailableSecurityVersionStore) BumpVersion(context.Context, int64) error { return nil }

func TestUpstreamBalanceAlertH2_CodeRabbitHardening(t *testing.T) {
	ctx := context.Background()

	t.Run("CR#3: local cooldown still suppresses after Redis outage recovers empty", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
		guard := email.NewRateGuard()
		guard.SetNowFunc(func() time.Time { return now })
		emailSpy := &spyUpstreamBalanceEmailSender{rateGuard: guard}

		svc := NewUpstreamBillingProbeService(nil, nil, nil)
		svc.emailSender = emailSpy

		// Commit cooldown while Redis is unavailable (only local guard stores it).
		svc.SetCooldownCache(&spyBalanceCooldownCache{err: errors.New("redis down")})
		key := upstreamBalanceAlertSubsiteRecipientCooldownKey(101, "owner@sub101.example.org")
		svc.commitUpstreamBalanceAlertCooldown(ctx, key, 1001, 30*time.Minute)

		// Redis recovers with an empty cache (HasCooldown returns false, nil):
		// unexpired local memory cooldown MUST still suppress!
		emptyRedis := newMemoryBalanceCooldownCache(func() time.Time { return now })
		svc.SetCooldownCache(emptyRedis)
		require.True(t, svc.hasUpstreamBalanceAlertCooldown(ctx, key, 1001), "unexpired local cooldown must survive Redis recovery")

		// After TTL expires, both Redis and local cooldown are cleared.
		now = now.Add(31 * time.Minute)
		require.False(t, svc.hasUpstreamBalanceAlertCooldown(ctx, key, 1001))
	})

	t.Run("CR#4: concurrent multi-account probes share subsite-recipient lease and failed sends release it", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 15, 30, 0, 0, time.UTC)
		subID := int64(102)
		cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
		guard := email.NewRateGuard()
		guard.SetNowFunc(func() time.Time { return now })

		entered := make(chan struct{}, 2)
		releaseSend := make(chan struct{})
		sender := &blockingAlertEmailSender{
			spyUpstreamBalanceEmailSender: spyUpstreamBalanceEmailSender{rateGuard: guard},
			onSend: func(_ string) error {
				entered <- struct{}{}
				<-releaseSend
				return nil
			},
		}
		svc := NewUpstreamBillingProbeService(nil, nil, nil)
		svc.emailSender = sender
		svc.SetCooldownCache(cdCache)

		threshold := 10.0
		cfg := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &threshold, NotifyEmail: true, NotifyBark: false}
		aud := &upstreamBalanceAlertAudience{
			isSubsite:       true,
			subsiteID:       subID,
			brandName:       "Concurrent Sub",
			emailRecipients: []string{"owner@sub102.example.org"},
		}

		// Two accounts in the same subsite race concurrently for the same recipient.
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: 10201, Name: "A1", Platform: PlatformOpenAI, SubsiteID: &subID}, cfg, aud, 1.0, "USD", 60*time.Minute, false)
		}()
		// Wait until first goroutine is mid-send, then start second goroutine.
		<-entered
		go func() {
			defer wg.Done()
			_, _ = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: 10202, Name: "A2", Platform: PlatformOpenAI, SubsiteID: &subID}, cfg, aud, 1.0, "USD", 60*time.Minute, false)
		}()
		time.Sleep(25 * time.Millisecond)
		close(releaseSend)
		wg.Wait()
		require.Len(t, sender.calls, 1, "subsite-recipient lease must prevent concurrent multi-account double send")

		// Failed send MUST release the subsite-recipient lease so immediate retry succeeds.
		subIDFail := int64(103)
		failAud := &upstreamBalanceAlertAudience{
			isSubsite:       true,
			subsiteID:       subIDFail,
			brandName:       "Retry Sub",
			emailRecipients: []string{"owner@sub103.example.org"},
		}
		failSender := &spyUpstreamBalanceEmailSender{rateGuard: guard, err: errors.New("smtp 421")}
		svc.emailSender = failSender
		delivered, err := svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: 10301, Name: "F1", Platform: PlatformOpenAI, SubsiteID: &subIDFail}, cfg, failAud, 1.0, "USD", 60*time.Minute, false)
		require.Error(t, err)
		require.False(t, delivered)

		failSender.err = nil
		delivered, err = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: 10302, Name: "F2", Platform: PlatformOpenAI, SubsiteID: &subIDFail}, cfg, failAud, 1.0, "USD", 60*time.Minute, false)
		require.NoError(t, err)
		require.True(t, delivered, "released subsite-recipient lease after failure must allow retry")
	})

	t.Run("CR#5: exhausted subsite quota must NOT drain third-party recipient quota", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 16, 0, 0, 0, time.UTC)
		subID := int64(104)
		guard := email.NewRateGuard()
		guard.SetNowFunc(func() time.Time { return now })
		smtpReader := &stubAlertSecurityReader{
			mode: SubsiteSMTPModeCustom,
			cfg:  &email.SMTPConfig{Provider: email.EmailRelayProviderSMTP, Host: "smtp.sub104.example.org", Port: 587, From: "noreply@sub104.example.org"},
		}
		emailSpy := &spyUpstreamBalanceEmailSender{securityReader: smtpReader, rateGuard: guard}
		svc := NewUpstreamBillingProbeService(nil, nil, nil)
		svc.emailSender = emailSpy

		threshold := 10.0
		cfg := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &threshold, NotifyEmail: true, NotifyBark: false}

		// Exhaust subsite #104's 20/hr quota across 20 distinct emails.
		for i := 0; i < email.EmailGuardSubsiteAlertHourlyCap; i++ {
			aud := &upstreamBalanceAlertAudience{
				isSubsite:         true,
				subsiteID:         subID,
				brandName:         "Sub104",
				emailRecipients:   []string{"drain-" + strconv.Itoa(i) + "@example.org"},
				usingCustomEmails: true,
			}
			_, _ = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: int64(10400 + i), Name: "S", Platform: PlatformOpenAI, SubsiteID: &subID}, cfg, aud, 1.0, "USD", 5*time.Minute, false)
		}
		require.Len(t, emailSpy.calls, email.EmailGuardSubsiteAlertHourlyCap)

		// Now exhausted subsite #104 tries 10 times to send to innocent@example.org (all rejected by subsite quota).
		for i := 0; i < 10; i++ {
			aud := &upstreamBalanceAlertAudience{
				isSubsite:         true,
				subsiteID:         subID,
				brandName:         "Sub104",
				emailRecipients:   []string{"innocent@example.org"},
				usingCustomEmails: true,
			}
			_, _ = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: int64(10500 + i), Name: "S", Platform: PlatformOpenAI, SubsiteID: &subID}, cfg, aud, 1.0, "USD", 5*time.Minute, true)
		}
		require.Len(t, emailSpy.calls, email.EmailGuardSubsiteAlertHourlyCap)

		// Innocent recipient must still have its ENTIRE 6/hr per-recipient quota untouched!
		emailSpy.calls = nil
		platformAud := &upstreamBalanceAlertAudience{
			isSubsite:       false,
			brandName:       "Platform",
			emailRecipients: []string{"innocent@example.org"},
		}
		for i := 0; i < email.EmailGuardUpstreamBalanceAlertHourlyCap; i++ {
			_, _ = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: int64(10600 + i), Name: "P", Platform: PlatformOpenAI}, cfg, platformAud, 1.0, "USD", 5*time.Minute, true)
		}
		require.Len(t, emailSpy.calls, email.EmailGuardUpstreamBalanceAlertHourlyCap, "exhausted subsite must never consume innocent recipient's quota")
	})

	t.Run("CR#6: custom-recipient delivery bypasses stale SubsiteSecurityService cache when Redis version is unreadable", func(t *testing.T) {
		subID := int64(105)
		secRepo := &freshSMTPTestSecurityRepo{
			cfg: &SubsiteSecurityConfig{
				SubsiteID:     subID,
				SMTPMode:      SubsiteSMTPModeCustom,
				SMTPProvider:  email.EmailRelayProviderSMTP,
				SMTPHost:      "smtp.sub105.example.org",
				SMTPPort:      587,
				SMTPFromEmail: "noreply@sub105.example.org",
			},
		}
		secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, nil)
		secSvc.SetVersionStore(unavailableSecurityVersionStore{})

		// Warm local 60s cache while custom SMTP is active.
		cachedMode, cachedCfg, adminDis, err := secSvc.GetSMTPConfig(ctx, subID)
		require.NoError(t, err)
		require.Equal(t, SubsiteSMTPModeCustom, cachedMode)
		require.True(t, cachedCfg.IsConfigured())
		require.False(t, adminDis)

		// Simulate revocation in PG on another instance while Redis version store is unreadable:
		// local cache still holds custom SMTP, so cached GetSMTPConfig returns stale custom!
		secRepo.mu.Lock()
		secRepo.cfg.SMTPMode = SubsiteSMTPModeInheritPlatform
		secRepo.cfg.SMTPHost = ""
		secRepo.mu.Unlock()
		staleMode, _, _, err := secSvc.GetSMTPConfig(ctx, subID)
		require.NoError(t, err)
		require.Equal(t, SubsiteSMTPModeCustom, staleMode, "precondition: cached GetSMTPConfig is stale")

		// Authoritative fresh read used by custom-recipient delivery MUST detect revocation and fail closed!
		emailSvc := NewEmailService(nil, nil)
		emailSvc.SetSubsiteSecurityReader(secSvc)
		svc := NewUpstreamBillingProbeService(nil, nil, nil)
		svc.SetEmailService(emailSvc)

		threshold := 10.0
		cfg := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &threshold, NotifyEmail: true, NotifyBark: false, CustomEmails: []string{"ops@sub105.example.org"}}
		aud := &upstreamBalanceAlertAudience{
			isSubsite:         true,
			subsiteID:         subID,
			subsiteTenant:     &SubsiteTenant{ID: subID, Status: SubsiteStatusActive, SiteName: "Sub105"},
			brandName:         "Sub105",
			emailRecipients:   []string{"ops@sub105.example.org"},
			usingCustomEmails: true,
		}
		delivered, err := svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: 10501, Name: "StaleCache", Platform: PlatformOpenAI, SubsiteID: &subID}, cfg, aud, 1.0, "USD", 60*time.Minute, false)
		require.NoError(t, err)
		require.False(t, delivered, "stale cached custom SMTP must never be trusted after DB revocation")

		// DB read error during GetFreshSMTPConfig also fails closed.
		secRepo.mu.Lock()
		secRepo.err = errors.New("pg timeout")
		secRepo.mu.Unlock()
		require.False(t, subsiteHasActiveCustomSMTP(ctx, secSvc, subID))
	})

	t.Run("CR#7: editing unrelated fields succeeds with unchanged legacy custom_emails after SMTP revocation, while modifying custom_emails still returns 400", func(t *testing.T) {
		subID := int64(106)
		subsite := &Subsite{ID: subID, OwnerUserID: 1060, Status: SubsiteStatusActive, SiteName: "Legacy Sub"}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{}}
		smtpReader := &stubAlertSecurityReader{
			mode: SubsiteSMTPModeCustom,
			cfg:  &email.SMTPConfig{Provider: email.EmailRelayProviderSMTP, Host: "smtp.sub106.example.org", Port: 587, From: "noreply@sub106.example.org"},
		}
		emailSvc := NewEmailService(nil, nil)
		emailSvc.SetSubsiteSecurityReader(smtpReader)
		consoleSvc := &SubsiteConsoleService{accountRepo: repo, emailService: emailSvc}

		created, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, subsite, 1060, SubsiteSelfOperatedAccountCreateInput{
			Name:        "Original Name",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key-cr7", "base_url": "https://relay.example.com"},
			Extra: map[string]any{
				UpstreamBalanceAlertExtraKey: map[string]any{
					"enabled":       true,
					"threshold":     10.0,
					"custom_emails": []any{"ops@sub106.example.org"},
				},
			},
		})
		require.NoError(t, err)

		// Revoke custom SMTP back to platform SMTP.
		smtpReader.mode = SubsiteSMTPModeInheritPlatform
		smtpReader.cfg = nil

		// Renaming while resending unchanged custom_emails MUST succeed (no form deadlock).
		renamed := "Renamed Account"
		updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
			Name: &renamed,
			Extra: map[string]any{
				UpstreamBalanceAlertExtraKey: map[string]any{
					"enabled":       true,
					"threshold":     12.0,
					"custom_emails": []any{"OPS@SUB106.EXAMPLE.ORG"},
				},
			},
		})
		require.NoError(t, err)
		require.Equal(t, "Renamed Account", updated.Name)

		// Adding or changing custom_emails MUST still be rejected with 400.
		_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
			Extra: map[string]any{
				UpstreamBalanceAlertExtraKey: map[string]any{
					"enabled":       true,
					"threshold":     12.0,
					"custom_emails": []any{"ops@sub106.example.org", "new-victim@example.org"},
				},
			},
		})
		require.ErrorIs(t, err, ErrUpstreamBalanceAlertCustomEmailsRequireCustomSMTP)
	})
}

func TestUpstreamBalanceAlertIssue1068_SubsiteOwnerEmailResolutionAndSMTPDisabledFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("resolves verified extra emails when subsite owner primary email is synthetic OAuth or disabled", func(t *testing.T) {
		now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
		subID := int64(201)
		subID2 := int64(202)
		repo := &upstreamBillingProbeAccountRepo{
			accounts: map[int64]*Account{
				20101: {
					ID:        20101,
					Name:      "OAuth Owner Relay",
					Platform:  PlatformOpenAI,
					Type:      AccountTypeAPIKey,
					Status:    StatusActive,
					SubsiteID: &subID,
					Credentials: map[string]any{
						"api_key":  "test-key-1068-oauth",
						"base_url": "https://relay-oauth.example.com",
					},
					Extra: map[string]any{
						UpstreamBillingProbeEnabledExtraKey: true,
						UpstreamBalanceAlertExtraKey: map[string]any{
							"enabled":          true,
							"threshold":        20.0,
							"cooldown_minutes": 60,
							"notify_email":     true,
							"notify_bark":      false,
						},
					},
				},
				20201: {
					ID:        20201,
					Name:      "Disabled Primary Owner Relay",
					Platform:  PlatformOpenAI,
					Type:      AccountTypeAPIKey,
					Status:    StatusActive,
					SubsiteID: &subID2,
					Credentials: map[string]any{
						"api_key":  "test-key-1068-dis",
						"base_url": "https://relay-dis.example.com",
					},
					Extra: map[string]any{
						UpstreamBillingProbeEnabledExtraKey: true,
						UpstreamBalanceAlertExtraKey: map[string]any{
							"enabled":          true,
							"threshold":        20.0,
							"cooldown_minutes": 60,
							"notify_email":     true,
							"notify_bark":      false,
						},
					},
				},
			},
		}
		httpStub := &balanceAlertProbeHTTPStub{remaining: 2.5, unit: "USD"}
		testSvc := &AccountTestService{
			httpUpstream: httpStub,
			cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
		}
		svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
		svc.now = func() time.Time { return now }
		emailSpy := &spyUpstreamBalanceEmailSender{}
		svc.emailSender = emailSpy
		svc.SetSubsiteRepository(&stubBalanceAlertSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID:  {ID: subID, OwnerUserID: 2001, Status: SubsiteStatusActive, SiteName: "OAuth Subsite"},
				subID2: {ID: subID2, OwnerUserID: 2002, Status: SubsiteStatusActive, SiteName: "OptOut Subsite"},
			},
			domains: map[int64]string{
				subID:  "oauth-sub.example.org",
				subID2: "optout-sub.example.org",
			},
		})
		svc.SetUserRepository(&stubBalanceAlertUserRepo{
			users: map[int64]*User{
				2001: {
					ID:     2001,
					Role:   RoleUser,
					Status: StatusActive,
					Email:  "linuxdo_2001@linuxdo.local",
					BalanceNotifyExtraEmails: []NotifyEmailEntry{
						{Email: "unverified@example.org", Verified: false, Disabled: false},
						{Email: "disabled@example.org", Verified: true, Disabled: true},
						{Email: "Owner-Verified@RealMail.org", Verified: true, Disabled: false},
					},
				},
				2002: {
					ID:                                2002,
					Role:                              RoleUser,
					Status:                            StatusActive,
					Email:                             "primary-muted@example.org",
					BalanceNotifyPrimaryEmailDisabled: true,
					BalanceNotifyExtraEmails: []NotifyEmailEntry{
						{Email: "alerts-only@realmail.org", Verified: true, Disabled: false},
					},
				},
			},
		})

		_, err := svc.ProbeAccount(ctx, 20101)
		require.NoError(t, err)
		require.Len(t, emailSpy.calls, 1)
		require.Equal(t, "owner-verified@realmail.org", emailSpy.calls[0].to)

		_, err = svc.ProbeAccount(ctx, 20201)
		require.NoError(t, err)
		require.Len(t, emailSpy.calls, 2)
		require.Equal(t, "alerts-only@realmail.org", emailSpy.calls[1].to)
	})

	t.Run("real EmailService delivers subsite owner alert via platform SMTP when subsite SMTP mode is disabled or broken custom SMTP, while custom_emails stays strictly fail-closed", func(t *testing.T) {
		platSMTP := startNotificationEmailTestSMTPServer(t)
		platformSettings := &countingSMTPSettingRepo{values: platSMTP.settings()}
		emailSvc := NewEmailService(platformSettings, nil)

		subIDDisabled := int64(211)
		subIDBroken := int64(212)
		smtpReader := &stubAlertSecurityReader{mode: SubsiteSMTPModeDisabled}
		emailSvc.SetSubsiteSecurityReader(smtpReader)

		svc := NewUpstreamBillingProbeService(nil, nil, nil)
		svc.SetEmailService(emailSvc)

		threshold := 10.0
		cfg := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &threshold, NotifyEmail: true, NotifyBark: false}
		ownerAudDisabled := &upstreamBalanceAlertAudience{
			isSubsite:         true,
			subsiteID:         subIDDisabled,
			subsiteTenant:     &SubsiteTenant{ID: subIDDisabled, Status: SubsiteStatusActive, SiteName: "DisabledSMTP Sub"},
			brandName:         "DisabledSMTP Sub",
			emailRecipients:   []string{"owner211@realmail.org"},
			usingCustomEmails: false,
		}
		delivered, err := svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: 21101, Name: "Rel-211", Platform: PlatformOpenAI, SubsiteID: &subIDDisabled}, cfg, ownerAudDisabled, 1.5, "USD", 60*time.Minute, false)
		require.NoError(t, err)
		require.True(t, delivered, "subsite owner alert must still deliver via platform pool when end-user SMTP is disabled")
		require.Equal(t, int64(1), platSMTP.messageCount())
		require.Contains(t, platSMTP.lastMessage(), "DisabledSMTP Sub")

		// Broken custom SMTP for verified subsite owner email falls back cleanly to platform pool.
		smtpReader.mode = SubsiteSMTPModeCustom
		smtpReader.cfg = &email.SMTPConfig{
			Provider: email.EmailRelayProviderSMTP,
			Host:     "127.0.0.1",
			Port:     1, // closed port -> dial error
			From:     "noreply@broken.example.org",
			UseTLS:   false,
		}
		ownerAudBroken := &upstreamBalanceAlertAudience{
			isSubsite:         true,
			subsiteID:         subIDBroken,
			subsiteTenant:     &SubsiteTenant{ID: subIDBroken, Status: SubsiteStatusActive, SiteName: "BrokenSMTP Sub"},
			brandName:         "BrokenSMTP Sub",
			emailRecipients:   []string{"owner212@realmail.org"},
			usingCustomEmails: false,
		}
		delivered, err = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: 21201, Name: "Rel-212", Platform: PlatformOpenAI, SubsiteID: &subIDBroken}, cfg, ownerAudBroken, 1.5, "USD", 60*time.Minute, false)
		require.NoError(t, err)
		require.True(t, delivered, "subsite owner alert must fall back to platform pool when custom SMTP fails")
		require.Equal(t, int64(2), platSMTP.messageCount())

		// Arbitrary custom_emails with broken custom SMTP MUST NOT fall back to platform pool (H2 invariant).
		customAudBroken := &upstreamBalanceAlertAudience{
			isSubsite:         true,
			subsiteID:         subIDBroken,
			subsiteTenant:     &SubsiteTenant{ID: subIDBroken, Status: SubsiteStatusActive, SiteName: "BrokenSMTP Sub"},
			brandName:         "BrokenSMTP Sub",
			emailRecipients:   []string{"thirdparty@realmail.org"},
			usingCustomEmails: true,
		}
		delivered, err = svc.deliverUpstreamBalanceAlert(ctx, &Account{ID: 21202, Name: "Rel-212-Custom", Platform: PlatformOpenAI, SubsiteID: &subIDBroken}, cfg, customAudBroken, 1.5, "USD", 60*time.Minute, false)
		require.Error(t, err)
		require.False(t, delivered)
		require.Equal(t, int64(2), platSMTP.messageCount(), "custom_emails must never fall back to platform SMTP pool")
	})

	t.Run("exempts upstream balance alert from 10/day global non-transactional cap while preserving 6/hr cap", func(t *testing.T) {
		now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
		guard := email.NewRateGuard()
		guard.SetNowFunc(func() time.Time { return now })
		rcpt := "busy-admin@realmail.org"

		// Saturate the 10/day global non-transactional cap with unrelated events.
		for i := 0; i < email.EmailGuardGlobalNonTransactionalDailyCap; i++ {
			allowed, reason := guard.Allow(ctx, nil, email.NotificationSendInput{
				Event:          "misc.notice." + strconv.Itoa(i),
				RecipientEmail: rcpt,
			})
			require.True(t, allowed, "pre-saturation event %d should be allowed (reason=%s)", i, reason)
		}

		// Upstream balance alert MUST still pass up to its dedicated 6/hr event cap.
		for i := 0; i < email.EmailGuardUpstreamBalanceAlertHourlyCap; i++ {
			allowed, reason := guard.Allow(ctx, nil, email.NotificationSendInput{
				Event:          NotificationEmailEventUpstreamBalanceAlert,
				RecipientEmail: rcpt,
				SourceID:       strconv.Itoa(3000 + i),
			})
			require.True(t, allowed, "upstream balance alert #%d must not be blocked by unrelated global cap (reason=%s)", i, reason)
		}
		allowed, reason := guard.Allow(ctx, nil, email.NotificationSendInput{
			Event:          NotificationEmailEventUpstreamBalanceAlert,
			RecipientEmail: rcpt,
			SourceID:       "3999",
		})
		require.False(t, allowed)
		require.Equal(t, "event_cap", reason)
	})
}

type peerAwareBalanceAlertRepo struct {
	*upstreamBillingProbeAccountRepo
	pausedIDs map[int64]bool
}

func (r *peerAwareBalanceAlertRepo) ListUpstreamAlertPeers(_ context.Context, subsiteID *int64, upstreamHost string, limit int) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Account, 0)
	for _, acc := range r.accounts {
		if acc == nil || !acc.IsActive() || acc.Type != AccountTypeAPIKey {
			continue
		}
		if (subsiteID == nil) != (acc.SubsiteID == nil) {
			continue
		}
		if subsiteID != nil && *subsiteID != *acc.SubsiteID {
			continue
		}
		if ExtractAccountUpstreamHostDisplay(acc) != upstreamHost {
			continue
		}
		cloned := *acc
		out = append(out, cloned)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *peerAwareBalanceAlertRepo) ApplyUpstreamBalancePause(_ context.Context, account *Account, pause map[string]any, _ time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pausedIDs == nil {
		r.pausedIDs = make(map[int64]bool)
	}
	stored := r.accounts[account.ID]
	if stored == nil {
		return false, nil
	}
	stored.Schedulable = false
	if stored.Extra == nil {
		stored.Extra = map[string]any{}
	}
	stored.Extra[UpstreamBalancePauseExtraKey] = pause
	r.pausedIDs[account.ID] = true
	return true, nil
}

func (r *peerAwareBalanceAlertRepo) ClearUpstreamBalancePause(_ context.Context, accountID int64, autoResume bool, _ time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	stored := r.accounts[accountID]
	if stored == nil {
		return false, nil
	}
	delete(stored.Extra, UpstreamBalancePauseExtraKey)
	if autoResume {
		stored.Schedulable = true
	}
	return true, nil
}

func TestUpstreamBalanceAlertDeduplicatesByUpstream(t *testing.T) {
	ctx := context.Background()

	makeAccount := func(id int64, name, baseURL string, subsiteID *int64, userID int64, extraOverrides map[string]any) *Account {
		alertCfg := map[string]any{
			"enabled":          true,
			"threshold":        10.0,
			"cooldown_minutes": 30,
			"notify_email":     true,
			"notify_bark":      true,
		}
		extra := map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBalanceAlertExtraKey:        alertCfg,
		}
		if userID > 0 {
			extra[UpstreamBillingUserIDExtraKey] = userID
		}
		for k, v := range extraOverrides {
			if k == UpstreamBalanceAlertExtraKey {
				if m, ok := v.(map[string]any); ok {
					for ak, av := range m {
						alertCfg[ak] = av
					}
					continue
				}
			}
			extra[k] = v
		}
		return &Account{
			ID:          id,
			Name:        name,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			SubsiteID:   subsiteID,
			Credentials: map[string]any{
				"api_key":  "synthetic-key-" + strconv.FormatInt(id, 10),
				"base_url": baseURL,
			},
			Extra: extra,
		}
	}

	t.Run("multiple accounts on same upstream send one consolidated low and one recovery alert", func(t *testing.T) {
		now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
		baseRepo := &upstreamBillingProbeAccountRepo{
			accounts: map[int64]*Account{
				101: makeAccount(101, "RelayA-Key1", "https://relay-a.example.com/v1", nil, 0, nil),
				102: makeAccount(102, "RelayA-Key2", "https://relay-a.example.com/claude", nil, 0, nil),
				103: makeAccount(103, "RelayA-Key3", "https://relay-a.example.com/openai/v1", nil, 0, nil),
			},
		}
		repo := &peerAwareBalanceAlertRepo{upstreamBillingProbeAccountRepo: baseRepo}
		httpStub := &balanceAlertProbeHTTPStub{remaining: 3.5, unit: "USD"}
		testSvc := &AccountTestService{
			httpUpstream: httpStub,
			cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
		}
		svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
		svc.now = func() time.Time { return now }

		pushSpy := &spyUpstreamBalancePushNotifier{}
		emailSpy := &spyUpstreamBalanceEmailSender{}
		cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
		userRepo := &stubBalanceAlertUserRepo{
			users: map[int64]*User{
				1: {ID: 1, Role: RoleAdmin, Status: StatusActive, Email: "admin@example.com"},
			},
		}
		svc.SetPushNotifier(pushSpy)
		svc.SetCooldownCache(cdCache)
		svc.emailSender = emailSpy
		svc.SetUserRepository(userRepo)

		// All 3 accounts probe low balance -> ONLY ONE Bark + ONE Email should be sent!
		for _, id := range []int64{101, 102, 103} {
			_, err := svc.ProbeAccount(ctx, id)
			require.NoError(t, err)
		}
		require.Len(t, pushSpy.adminCalls, 1, "same upstream must send only 1 Bark alert across 3 sibling accounts")
		require.Len(t, emailSpy.calls, 1, "same upstream must send only 1 email alert across 3 sibling accounts")
		require.Contains(t, pushSpy.adminCalls[0].body, "relay-a.example.com")
		require.Contains(t, pushSpy.adminCalls[0].body, "共 3 个账号")
		require.Contains(t, pushSpy.adminCalls[0].body, "RelayA-Key1")
		require.Contains(t, pushSpy.adminCalls[0].body, "RelayA-Key2")
		require.Contains(t, emailSpy.calls[0].body, "relay-a.example.com")
		require.Contains(t, emailSpy.calls[0].body, "共 3 个账号")

		// All 3 accounts must mark alerting=true so any sibling can drive recovery.
		for _, id := range []int64{101, 102, 103} {
			saved, err := repo.GetByID(ctx, id)
			require.NoError(t, err)
			st := UpstreamBalanceAlertStateFromExtra(saved.Extra)
			require.NotNil(t, st)
			require.True(t, st.Alerting, "account %d must record alerting=true", id)
		}

		// Re-probe 15m later (<30m cooldown floor) -> still suppressed across all siblings.
		now = now.Add(15 * time.Minute)
		for _, id := range []int64{101, 102, 103} {
			_, err := svc.ProbeAccount(ctx, id)
			require.NoError(t, err)
		}
		require.Len(t, pushSpy.adminCalls, 1)
		require.Len(t, emailSpy.calls, 1)

		// Recharge above threshold -> ONLY ONE recovery alert across all 3 siblings!
		now = now.Add(5 * time.Minute)
		httpStub.mu.Lock()
		httpStub.remaining = 50.0
		httpStub.mu.Unlock()
		for _, id := range []int64{102, 103, 101} {
			_, err := svc.ProbeAccount(ctx, id)
			require.NoError(t, err)
		}
		require.Len(t, pushSpy.adminCalls, 2, "recovery across 3 siblings must fire only once")
		require.Contains(t, pushSpy.adminCalls[1].title, "恢复")
		require.Contains(t, pushSpy.adminCalls[1].body, "relay-a.example.com")
		require.Len(t, emailSpy.calls, 2)
		for _, id := range []int64{101, 102, 103} {
			saved, err := repo.GetByID(ctx, id)
			require.NoError(t, err)
			st := UpstreamBalanceAlertStateFromExtra(saved.Extra)
			require.NotNil(t, st)
			require.False(t, st.Alerting, "account %d must clear alerting after upstream recovery", id)
		}

		// After >= 30m cooldown elapses and balance drops again -> sends 1 fresh alert again.
		now = now.Add(35 * time.Minute)
		httpStub.mu.Lock()
		httpStub.remaining = 2.0
		httpStub.mu.Unlock()
		for _, id := range []int64{103, 101} {
			_, err := svc.ProbeAccount(ctx, id)
			require.NoError(t, err)
		}
		require.Len(t, pushSpy.adminCalls, 3)
		require.Len(t, emailSpy.calls, 3)
	})

	t.Run("distinct upstream user_ids on same host send separate alerts", func(t *testing.T) {
		now := time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC)
		baseRepo := &upstreamBillingProbeAccountRepo{
			accounts: map[int64]*Account{
				201: makeAccount(201, "RelayB-UID1", "https://relay-b.example.com/v1", nil, 1001, nil),
				202: makeAccount(202, "RelayB-UID2", "https://relay-b.example.com/v1", nil, 2002, nil),
			},
		}
		repo := &peerAwareBalanceAlertRepo{upstreamBillingProbeAccountRepo: baseRepo}
		httpStub := &balanceAlertProbeHTTPStub{remaining: 2.0, unit: "USD"}
		testSvc := &AccountTestService{
			httpUpstream: httpStub,
			cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
		}
		svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
		svc.now = func() time.Time { return now }

		pushSpy := &spyUpstreamBalancePushNotifier{}
		cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
		svc.SetPushNotifier(pushSpy)
		svc.SetCooldownCache(cdCache)

		_, err := svc.ProbeAccount(ctx, 201)
		require.NoError(t, err)
		_, err = svc.ProbeAccount(ctx, 202)
		require.NoError(t, err)
		require.Len(t, pushSpy.adminCalls, 2, "distinct proven upstream user_ids on same host must alert separately")
	})

	t.Run("subsite and main-site accounts on same host stay isolated", func(t *testing.T) {
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		subID := int64(50)
		baseRepo := &upstreamBillingProbeAccountRepo{
			accounts: map[int64]*Account{
				301: makeAccount(301, "Main-Relay", "https://shared-relay.example.com/v1", nil, 0, nil),
				302: makeAccount(302, "Sub-Relay", "https://shared-relay.example.com/v1", &subID, 0, nil),
			},
		}
		repo := &peerAwareBalanceAlertRepo{upstreamBillingProbeAccountRepo: baseRepo}
		httpStub := &balanceAlertProbeHTTPStub{remaining: 2.0, unit: "USD"}
		testSvc := &AccountTestService{
			httpUpstream: httpStub,
			cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
		}
		svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
		svc.now = func() time.Time { return now }

		pushSpy := &spyUpstreamBalancePushNotifier{}
		cdCache := newMemoryBalanceCooldownCache(func() time.Time { return now })
		subRepo := &stubBalanceAlertSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, Status: SubsiteStatusActive, OwnerUserID: 500, SiteName: "Sub50"},
			},
		}
		svc.SetPushNotifier(pushSpy)
		svc.SetCooldownCache(cdCache)
		svc.SetSubsiteRepository(subRepo)

		_, err := svc.ProbeAccount(ctx, 301)
		require.NoError(t, err)
		_, err = svc.ProbeAccount(ctx, 302)
		require.NoError(t, err)
		require.Len(t, pushSpy.adminCalls, 1)
		require.Len(t, pushSpy.userCalls, 1)
		require.Equal(t, int64(500), pushSpy.userCalls[0].userID)
	})

	t.Run("official API hosts and deduplicate_by_upstream=false keep per-account alerts", func(t *testing.T) {
		// Validate bool validation for deduplicate_by_upstream.
		badExtra := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":                 true,
				"threshold":               5.0,
				"deduplicate_by_upstream": "yes",
			},
		}
		require.Error(t, ValidateUpstreamBalanceAlertExtra(badExtra))
		goodExtra := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":                 true,
				"threshold":               5.0,
				"deduplicate_by_upstream": false,
			},
		}
		require.NoError(t, ValidateUpstreamBalanceAlertExtra(goodExtra))
		parsedCfg, ok := UpstreamBalanceAlertConfigFromExtra(goodExtra)
		require.True(t, ok)
		require.False(t, parsedCfg.ShouldDeduplicateByUpstream())

		now := time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC)
		baseRepo := &upstreamBillingProbeAccountRepo{
			accounts: map[int64]*Account{
				401: makeAccount(401, "OptOut-1", "https://relay-optout.example.com/v1", nil, 0, map[string]any{
					UpstreamBalanceAlertExtraKey: map[string]any{"deduplicate_by_upstream": false},
				}),
				402: makeAccount(402, "OptOut-2", "https://relay-optout.example.com/v1", nil, 0, map[string]any{
					UpstreamBalanceAlertExtraKey: map[string]any{"deduplicate_by_upstream": false},
				}),
				403: makeAccount(403, "Official-1", "https://api.openai.com/v1", nil, 0, nil),
				404: makeAccount(404, "Official-2", "https://api.openai.com/v1", nil, 0, nil),
			},
		}
		repo := &peerAwareBalanceAlertRepo{upstreamBillingProbeAccountRepo: baseRepo}
		httpStub := &balanceAlertProbeHTTPStub{remaining: 2.0, unit: "USD"}
		testSvc := &AccountTestService{
			httpUpstream: httpStub,
			cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
		}
		svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
		svc.now = func() time.Time { return now }
		pushSpy := &spyUpstreamBalancePushNotifier{}
		svc.SetPushNotifier(pushSpy)
		svc.SetCooldownCache(newMemoryBalanceCooldownCache(func() time.Time { return now }))

		for _, id := range []int64{401, 402} {
			_, err := svc.ProbeAccount(ctx, id)
			require.NoError(t, err)
		}
		receivedAt := now
		freshUntil := now.Add(15 * time.Minute)
		officialSnap := &UpstreamBillingProbeSnapshot{
			Balance: &UpstreamBalanceSnapshot{
				Status:     UpstreamBillingProbeStatusOK,
				ReceivedAt: &receivedAt,
				FreshUntil: &freshUntil,
				Data: map[string]any{
					"remaining": 2.0,
					"unit":      "USD",
				},
			},
		}
		for _, id := range []int64{403, 404} {
			acc := baseRepo.accounts[id]
			require.Empty(t, resolveUpstreamAlertIdentity(acc, officialSnap).Key)
			svc.evaluateUpstreamBalanceAlert(ctx, acc, officialSnap, now)
		}
		require.Len(t, pushSpy.adminCalls, 4)
	})

	t.Run("per-account auto-pause still pauses every sibling even when notification is deduplicated", func(t *testing.T) {
		now := time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC)
		pauseCfg := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"auto_pause_enabled":       true,
				"auto_pause_threshold":     5.0,
				"auto_pause_confirm_count": 1,
			},
		}
		baseRepo := &upstreamBillingProbeAccountRepo{
			accounts: map[int64]*Account{
				501: makeAccount(501, "Pause-1", "https://relay-pause.example.com/v1", nil, 0, pauseCfg),
				502: makeAccount(502, "Pause-2", "https://relay-pause.example.com/v1", nil, 0, pauseCfg),
			},
		}
		repo := &peerAwareBalanceAlertRepo{upstreamBillingProbeAccountRepo: baseRepo}
		httpStub := &balanceAlertProbeHTTPStub{remaining: 1.0, unit: "USD"}
		testSvc := &AccountTestService{
			httpUpstream: httpStub,
			cfg:          &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true}}},
		}
		svc := NewUpstreamBillingProbeService(repo, testSvc, nil)
		svc.now = func() time.Time { return now }
		pushSpy := &spyUpstreamBalancePushNotifier{}
		svc.SetPushNotifier(pushSpy)
		svc.SetCooldownCache(newMemoryBalanceCooldownCache(func() time.Time { return now }))

		_, err := svc.ProbeAccount(ctx, 501)
		require.NoError(t, err)
		_, err = svc.ProbeAccount(ctx, 502)
		require.NoError(t, err)

		require.Len(t, pushSpy.adminCalls, 1, "alert notification deduplicated to 1")
		require.True(t, repo.pausedIDs[501], "first sibling must be auto-paused")
		require.True(t, repo.pausedIDs[502], "second sibling must also be auto-paused independently")
	})
}
