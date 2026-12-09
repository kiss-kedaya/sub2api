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

type spyUpstreamBalanceEmailSender struct {
	mu    sync.Mutex
	calls []spyEmailCall
	err   error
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
		require.Equal(t, 60, cfg.CooldownMinutes)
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

	t.Run("normalizes valid config rounding threshold clamping cooldown and deduplicating emails", func(t *testing.T) {
		extra := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":          true,
				"threshold":        12.345678,
				"cooldown_minutes": 2,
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
		require.Equal(t, 5, cfg.CooldownMinutes)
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
		require.NoError(t, ValidateUpstreamBalanceAlertExtra(extraHighCD))
		cfgHigh, ok := UpstreamBalanceAlertConfigFromExtra(extraHighCD)
		require.True(t, ok)
		require.Equal(t, 10080, cfgHigh.CooldownMinutes)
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
	require.False(t, shouldTriggerUpstreamBalanceAlert(cfg10, 10.0))
	require.True(t, shouldRecoverUpstreamBalanceAlert(cfg10, &UpstreamBalanceAlertState{Alerting: true}, 10.0))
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
	fp := upstreamBalanceAlertIdentityFingerprint(repo.accounts[10])
	require.Equal(t, []string{
		"upstream_bal_alert:lease:10:" + fp,
		"upstream_bal_alert:cd:10:" + fp,
	}, cdSpy.keys)
	require.Equal(t, []time.Duration{
		upstreamBalanceAlertDeliveryLeaseTTL,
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

	// Custom emails override owner email while preserving subsite tenant context.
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
	require.Len(t, emailSpy.calls, 3)
	require.Equal(t, "ops-a@aurora.example.org", emailSpy.calls[1].to)
	require.Equal(t, "ops-b@aurora.example.org", emailSpy.calls[2].to)
	require.NotNil(t, emailSpy.calls[1].subsiteTenant)
	require.Equal(t, int64(42), emailSpy.calls[1].subsiteTenant.ID)
}

func TestUpstreamBalanceAlertLifecycleOnSubsiteAndAdminEdits(t *testing.T) {
	subID := int64(55)
	subsite := &Subsite{ID: subID, OwnerUserID: 500, Status: SubsiteStatusActive, SiteName: "Studio"}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{}}
	consoleSvc := &SubsiteConsoleService{accountRepo: repo}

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
				"cooldown_minutes": 3,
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
	require.Equal(t, 5, cfg.CooldownMinutes)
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

	// Credential change clears alert state cleanly.
	updatedCreds, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, created.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: map[string]any{"api_key": "test-key-rotated-new", "base_url": "https://relay-b.example.com"},
	})
	require.NoError(t, err)
	require.Nil(t, UpstreamBalanceAlertStateFromExtra(updatedCreds.Extra))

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
	require.Nil(t, UpstreamBalanceAlertStateFromExtra(adminCredRotated.Extra))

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
	require.Nil(t, UpstreamBalanceAlertStateFromExtra(afterExtra.Extra))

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

	fp := upstreamBalanceAlertIdentityFingerprint(repo.accounts[402])
	hasCD, err := cdCache.HasCooldown(context.Background(), "upstream_bal_alert:cd:402:"+fp)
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

	hasCD, err = cdCache.HasCooldown(context.Background(), "upstream_bal_alert:cd:402:"+fp)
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

	// Key A triggers low alert and sets A's Redis cooldown.
	_, err := svc.ProbeAccount(context.Background(), 403)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 1)
	fpA := upstreamBalanceAlertIdentityFingerprint(repo.accounts[403])

	// Repeated probe with Key A shares cooldown even if state were absent -> suppressed.
	now = now.Add(5 * time.Minute)
	repo.mu.Lock()
	delete(repo.accounts[403].Extra, UpstreamBalanceAlertStateExtraKey)
	repo.mu.Unlock()
	_, err = svc.ProbeAccount(context.Background(), 403)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 1)

	// Rotate to Key B while Key A's 60m Redis cooldown is still active -> fresh fingerprint, alert fires immediately!
	now = now.Add(5 * time.Minute)
	repo.mu.Lock()
	repo.accounts[403].Credentials["api_key"] = "test-key-identity-beta"
	delete(repo.accounts[403].Extra, UpstreamBalanceAlertStateExtraKey)
	repo.mu.Unlock()
	fpB := upstreamBalanceAlertIdentityFingerprint(repo.accounts[403])
	require.NotEqual(t, fpA, fpB)

	_, err = svc.ProbeAccount(context.Background(), 403)
	require.NoError(t, err)
	require.Len(t, pushSpy.adminCalls, 2, "rotated key B must not be blocked by key A's Redis cooldown")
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

	fp := upstreamBalanceAlertIdentityFingerprint(repo.accounts[408])
	hasCD, err := cdCache.HasCooldown(context.Background(), "upstream_bal_alert:cd:408:"+fp)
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
	hasCD, err = cdCache.HasCooldown(context.Background(), "upstream_bal_alert:cd:408:"+fp)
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

	delivered, err := svc.deliverUpstreamBalanceAlert(context.Background(), acc, cfg, audience, 3.5, "USD", false)
	require.NoError(t, err)
	require.True(t, delivered)
	require.Len(t, pushSpy.barkOnlyCalls, 1, "subsite operational alert must use Bark-only path")
	require.Equal(t, int64(777), pushSpy.barkOnlyCalls[0].userID)
	require.Equal(t, upstreamBalanceAlertPushGroup, pushSpy.barkOnlyCalls[0].group)
	require.Empty(t, pushSpy.userCalls, "subsite operational alert must never fan out through generic PushToUser")
	require.Empty(t, pushSpy.adminCalls)
}
