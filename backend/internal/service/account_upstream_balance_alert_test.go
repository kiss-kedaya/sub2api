//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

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
	return strings.TrimRight(strings.TrimRight(
		strings.ReplaceAll(time.Duration(0).String(), "0s", "")+
			func() string {
				if v == 0 {
					return "0"
				}
				return strings.TrimSpace(
					func() string {
						raw := roundUpstreamBalanceAlertValue(v)
						return strings.TrimPrefix(formatUpstreamBalanceAlertAmount(raw, "USD"), "$")
					}(),
				)
			}(),
		"0"), ".")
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
	require.Equal(t, []string{"upstream_bal_alert:cd:10"}, cdSpy.keys)
	require.Equal(t, []time.Duration{60 * time.Minute}, cdSpy.ttls)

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
