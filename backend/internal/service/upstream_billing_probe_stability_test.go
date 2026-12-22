//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

type stabilityProbeTransport struct {
	mu           sync.Mutex
	handler      func(req *http.Request) (*http.Response, error)
	activeByHost map[string]int
	maxByHost    map[string]int
	callsByPath  map[string]int
	deadlines    []time.Duration
}

func (u *stabilityProbeTransport) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	host := strings.TrimSuffix(strings.ToLower(req.URL.Hostname()), ".")
	u.mu.Lock()
	if u.activeByHost == nil {
		u.activeByHost = make(map[string]int)
		u.maxByHost = make(map[string]int)
		u.callsByPath = make(map[string]int)
	}
	u.activeByHost[host]++
	if u.activeByHost[host] > u.maxByHost[host] {
		u.maxByHost[host] = u.activeByHost[host]
	}
	u.callsByPath[req.URL.Path]++
	if dl, ok := req.Context().Deadline(); ok {
		u.deadlines = append(u.deadlines, time.Until(dl))
	}
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.activeByHost[host]--
		u.mu.Unlock()
	}()
	return u.handler(req)
}

func (u *stabilityProbeTransport) DoWithTLS(req *http.Request, proxyURL string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, concurrency)
}

func (u *stabilityProbeTransport) maxConcurrent(host string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.maxByHost[strings.ToLower(host)]
}

func (u *stabilityProbeTransport) pathCalls(path string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.callsByPath[path]
}

func stabilityJSONResp(status int, header http.Header, body string) *http.Response {
	if header == nil {
		header = make(http.Header)
	}
	if header.Get("Content-Type") == "" {
		header.Set("Content-Type", "application/json")
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestUpstreamBillingProbeScheduledTransientRetryRecoversRateAndBalance(t *testing.T) {
	fastUpstreamBalanceRetryBackoff(t)
	now := time.Date(2026, time.December, 22, 10, 0, 0, 0, time.UTC)

	const billingBody = `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":0.75,"resolved_rate_multiplier":0.75,"peak_rate_enabled":false,"effective_rate_multiplier":0.75,"observed_at":"2026-12-22T09:00:00Z"}`
	const usageBody = `{"isValid":true,"mode":"unrestricted","remaining":66.5,"balance":66.5,"unit":"USD"}`

	transientCases := []struct {
		name      string
		failFirst func(attempt int) (*http.Response, error)
	}{
		{
			name: "network_timeout",
			failFirst: func(_ int) (*http.Response, error) {
				return nil, context.DeadlineExceeded
			},
		},
		{
			name: "eof_and_tls_reset",
			failFirst: func(attempt int) (*http.Response, error) {
				if attempt == 1 {
					return nil, io.ErrUnexpectedEOF
				}
				return nil, errors.New("tls: connection reset by peer")
			},
		},
		{
			name: "http_502_then_503",
			failFirst: func(attempt int) (*http.Response, error) {
				if attempt == 1 {
					return stabilityJSONResp(http.StatusBadGateway, nil, `bad gateway`), nil
				}
				return stabilityJSONResp(http.StatusServiceUnavailable, nil, `unavailable`), nil
			},
		},
		{
			name: "http_504_gateway_timeout",
			failFirst: func(_ int) (*http.Response, error) {
				return stabilityJSONResp(http.StatusGatewayTimeout, nil, `gateway timeout`), nil
			},
		},
		{
			name: "http_429_without_long_retry_after",
			failFirst: func(_ int) (*http.Response, error) {
				return stabilityJSONResp(http.StatusTooManyRequests, nil, `{"error":"slow down"}`), nil
			},
		},
	}

	for i, tc := range transientCases {
		t.Run("scheduled_recovers_"+tc.name, func(t *testing.T) {
			var rateAttempts atomic.Int32
			transport := &stabilityProbeTransport{
				handler: func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == "/v1/sub2api/billing" {
						attempt := int(rateAttempts.Add(1))
						if attempt <= 2 {
							return tc.failFirst(attempt)
						}
						return stabilityJSONResp(http.StatusOK, nil, billingBody), nil
					}
					if req.URL.Path == upstreamBalanceProbePath {
						return stabilityJSONResp(http.StatusOK, nil, usageBody), nil
					}
					return stabilityJSONResp(http.StatusNotFound, nil, `{}`), nil
				},
			}
			acc := &Account{
				ID:          int64(96001 + i),
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Concurrency: 1,
				Credentials: map[string]any{
					"api_key":  "synthetic-transient-key",
					"base_url": "https://transient-sub2.example.invalid/v1",
				},
				Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
			}
			repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
			svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
			svc.now = func() time.Time { return now }

			snap, err := svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
			require.NoError(t, err)
			require.NotNil(t, snap)
			require.Equal(t, UpstreamBillingProbeStatusOK, snap.Status)
			require.Empty(t, snap.LastError)
			require.Equal(t, int32(3), rateAttempts.Load(), "scheduled rate probe must retry transient faults up to 3 attempts")
			require.NotNil(t, snap.Balance)
			require.Equal(t, UpstreamBillingProbeStatusOK, snap.Balance.Status)
			require.Equal(t, 66.5, snap.Balance.Data["remaining"])
		})
	}

	t.Run("manual_probe_remains_single_attempt_without_retry_sleep", func(t *testing.T) {
		var rateAttempts atomic.Int32
		transport := &stabilityProbeTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/sub2api/billing" {
					rateAttempts.Add(1)
					return nil, context.DeadlineExceeded
				}
				return stabilityJSONResp(http.StatusOK, nil, usageBody), nil
			},
		}
		acc := &Account{
			ID:          96050,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  "synthetic-manual-key",
				"base_url": "https://manual-single.example.invalid/v1",
			},
			Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		snap, err := svc.ProbeAccount(context.Background(), acc.ID)
		require.NoError(t, err)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamBillingProbeStatusFailed, snap.Status)
		require.Equal(t, "timeout", snap.LastError)
		require.Equal(t, int32(1), rateAttempts.Load(), "manual probe must never retry/sleep on admin request path")
	})

	t.Run("scheduled_probe_does_not_retry_deterministic_or_long_retry_after_errors", func(t *testing.T) {
		deterministic := []struct {
			name string
			fn   func() (*http.Response, error)
		}{
			{"http_401", func() (*http.Response, error) { return stabilityJSONResp(http.StatusUnauthorized, nil, `{}`), nil }},
			{"http_403", func() (*http.Response, error) { return stabilityJSONResp(http.StatusForbidden, nil, `{}`), nil }},
			{"http_404", func() (*http.Response, error) { return stabilityJSONResp(http.StatusNotFound, nil, `{}`), nil }},
			{"blocked_host", func() (*http.Response, error) {
				return nil, fmt.Errorf("dial: %w", urlvalidator.ErrOutboundTargetNotAllowed)
			}},
			{"http_429_long_retry_after", func() (*http.Response, error) {
				return stabilityJSONResp(http.StatusTooManyRequests, http.Header{"Retry-After": []string{"1200"}}, `{}`), nil
			}},
		}
		for idx, tc := range deterministic {
			t.Run(tc.name, func(t *testing.T) {
				var rateCalls atomic.Int32
				transport := &stabilityProbeTransport{
					handler: func(req *http.Request) (*http.Response, error) {
						if req.URL.Path == "/v1/sub2api/billing" {
							rateCalls.Add(1)
							return tc.fn()
						}
						return stabilityJSONResp(http.StatusNotFound, nil, `{}`), nil
					},
				}
				acc := &Account{
					ID:          int64(96060 + idx),
					Platform:    PlatformOpenAI,
					Type:        AccountTypeAPIKey,
					Status:      StatusActive,
					Concurrency: 1,
					Credentials: map[string]any{
						"api_key":  "synthetic-det-key",
						"base_url": "https://det-sub2.example.invalid/v1",
					},
					Extra: map[string]any{
						UpstreamBillingProbeEnabledExtraKey: true,
						UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
							Status:       UpstreamBillingProbeStatusOK,
							UpstreamKind: UpstreamKindSub2API,
						},
					},
				}
				repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
				svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
				svc.now = func() time.Time { return now }

				_, err := svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
				require.NoError(t, err)
				require.Equal(t, int32(1), rateCalls.Load(), "%s must not be retried in-round", tc.name)
			})
		}
	})

	t.Run("scheduled_probe_uses_extended_request_timeout", func(t *testing.T) {
		transport := &stabilityProbeTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/sub2api/billing" {
					return stabilityJSONResp(http.StatusOK, nil, billingBody), nil
				}
				return stabilityJSONResp(http.StatusOK, nil, usageBody), nil
			},
		}
		acc := &Account{
			ID:          96090,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  "synthetic-timeout-key",
				"base_url": "https://timeout-budget.example.invalid/v1",
			},
			Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		_, err := svc.ProbeAccount(context.Background(), acc.ID)
		require.NoError(t, err)
		require.NotEmpty(t, transport.deadlines)
		manualDeadline := transport.deadlines[0]
		require.LessOrEqual(t, manualDeadline, upstreamBillingProbeRequestTimeout+time.Second)

		transport.mu.Lock()
		transport.deadlines = nil
		transport.mu.Unlock()

		// Advance clock past next_probe_at so scheduled probe runs.
		now = now.Add(time.Hour)
		_, err = svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
		require.NoError(t, err)
		require.NotEmpty(t, transport.deadlines)
		scheduledDeadline := transport.deadlines[0]
		require.Greater(t, scheduledDeadline, upstreamBillingProbeRequestTimeout+time.Second, "scheduled probe request must receive extended timeout headroom")
		require.LessOrEqual(t, scheduledDeadline, upstreamBillingProbeScheduledRequestTimeout+time.Second)
	})
}

func TestUpstreamBalanceRetryNewAPIAndSub2APIScheduledTransientRecovery(t *testing.T) {
	fastUpstreamBalanceRetryBackoff(t)
	now := time.Date(2026, time.December, 22, 11, 0, 0, 0, time.UTC)

	t.Run("newapi_scheduled_balance_and_status_recover_from_eof_and_503", func(t *testing.T) {
		var usageCalls, statusCalls atomic.Int32
		transport := &stabilityProbeTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case upstreamNewAPIUsagePath:
					switch usageCalls.Add(1) {
					case 1:
						return nil, io.EOF
					case 2:
						return stabilityJSONResp(http.StatusServiceUnavailable, nil, `service unavailable`), nil
					default:
						return stabilityJSONResp(http.StatusOK, nil, `{"code":true,"data":{"object":"token_usage","total_available":1500000,"total_used":500000,"total_granted":2000000,"unlimited_quota":false,"user_quota":{"total_available":5000000,"total_used":1000000}}}`), nil
					}
				case upstreamNewAPIStatusPath:
					if statusCalls.Add(1) == 1 {
						return stabilityJSONResp(http.StatusBadGateway, nil, `bad gateway`), nil
					}
					return stabilityJSONResp(http.StatusOK, nil, `{"data":{"quota_per_unit":500000}}`), nil
				default:
					return stabilityJSONResp(http.StatusNotFound, nil, `{}`), nil
				}
			},
		}
		acc := &Account{
			ID:          96101,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  "synthetic-newapi-retry",
				"base_url": "https://newapi-retry.example.invalid/v1",
			},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       UpstreamBillingProbeStatusOK,
					UpstreamKind: UpstreamKindNewAPI,
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		snap, err := svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
		require.NoError(t, err)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamKindNewAPI, snap.UpstreamKind)
		require.Equal(t, UpstreamBillingProbeStatusOK, snap.Status)
		require.NotNil(t, snap.Balance)
		require.Equal(t, UpstreamBillingProbeStatusOK, snap.Balance.Status)
		require.Empty(t, snap.Balance.LastError)
		require.Zero(t, snap.Balance.RetryCount)
		require.InDelta(t, 3.0, snap.Balance.Data["remaining"], 1e-9)
		require.InDelta(t, 10.0, snap.Balance.Data["wallet_balance"], 1e-9)
		require.Equal(t, false, snap.Balance.Data["unit_assumed"], "status endpoint retry should populate exact quota_per_unit")
		require.Equal(t, int32(3), usageCalls.Load())
		require.Equal(t, int32(2), statusCalls.Load())
	})

	t.Run("sub2api_balance_read_retries_short_429_and_stops_on_long_retry_after", func(t *testing.T) {
		var shortCalls atomic.Int32
		res, data, ok := upstreamBalanceReadWithClock(
			context.Background(),
			upstreamBalanceRetryAttempts,
			func() time.Time { return now },
			func() upstreamBillingProbeHTTPResult {
				if shortCalls.Add(1) == 1 {
					return upstreamBillingProbeHTTPResult{statusCode: http.StatusTooManyRequests}
				}
				return upstreamBillingProbeHTTPResult{
					statusCode: http.StatusOK,
					body:       []byte(`{"isValid":true,"remaining":22.5,"unit":"USD"}`),
				}
			},
			parseUpstreamBalanceResponse,
		)
		require.True(t, ok)
		require.Equal(t, http.StatusOK, res.statusCode)
		require.Equal(t, 22.5, data["remaining"])
		require.Equal(t, int32(2), shortCalls.Load())

		var longCalls atomic.Int32
		_, _, ok = upstreamBalanceReadWithClock(
			context.Background(),
			upstreamBalanceRetryAttempts,
			func() time.Time { return now },
			func() upstreamBillingProbeHTTPResult {
				longCalls.Add(1)
				return upstreamBillingProbeHTTPResult{
					statusCode: http.StatusTooManyRequests,
					header:     http.Header{"Retry-After": []string{"600"}},
				}
			},
			parseUpstreamBalanceResponse,
		)
		require.False(t, ok)
		require.Equal(t, int32(1), longCalls.Load(), "long Retry-After must not be retried in-round")
	})
}

func TestUpstreamBillingProbeScheduledPerHostThrottlingAndNonBlocking(t *testing.T) {
	const billingBody = `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-22T09:00:00Z"}`
	const usageBody = `{"isValid":true,"mode":"unrestricted","remaining":15.0,"balance":15.0,"unit":"USD"}`

	t.Run("serializes_same_normalized_host_across_subsites_proxies_and_never_blocks_other_hosts", func(t *testing.T) {
		prevStagger := upstreamSameHostProbeStaggerDelay
		prevMaxPerHost := upstreamBillingProbeScheduledHostConcurrency
		upstreamSameHostProbeStaggerDelay = 15 * time.Millisecond
		upstreamBillingProbeScheduledHostConcurrency = 1
		t.Cleanup(func() {
			upstreamSameHostProbeStaggerDelay = prevStagger
			upstreamBillingProbeScheduledHostConcurrency = prevMaxPerHost
		})

		now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
		slowStarted := make(chan struct{}, 1)
		fastDone := make(chan struct{}, 1)
		releaseSlow := make(chan struct{})
		var slowReleased atomic.Bool

		var slowBillingTimesMu sync.Mutex
		var slowBillingStarts []time.Time

		transport := &stabilityProbeTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				host := strings.TrimSuffix(strings.ToLower(req.URL.Hostname()), ".")
				if host == "shared-burst.example.invalid" {
					if req.URL.Path == "/v1/sub2api/billing" {
						slowBillingTimesMu.Lock()
						slowBillingStarts = append(slowBillingStarts, time.Now())
						first := len(slowBillingStarts) == 1
						slowBillingTimesMu.Unlock()
						if first {
							select {
							case slowStarted <- struct{}{}:
							default:
							}
							<-releaseSlow
						} else {
							time.Sleep(5 * time.Millisecond)
						}
						return stabilityJSONResp(http.StatusOK, nil, billingBody), nil
					}
					return stabilityJSONResp(http.StatusOK, nil, usageBody), nil
				}
				if host == "other-fast.example.invalid" {
					if req.URL.Path == "/v1/sub2api/billing" {
						return stabilityJSONResp(http.StatusOK, nil, billingBody), nil
					}
					select {
					case fastDone <- struct{}{}:
					default:
					}
					return stabilityJSONResp(http.StatusOK, nil, usageBody), nil
				}
				return stabilityJSONResp(http.StatusNotFound, nil, `{}`), nil
			},
		}

		sub1 := int64(11)
		sub2 := int64(22)
		p1 := int64(101)
		accounts := map[int64]*Account{
			96201: {
				ID: 96201, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
				Credentials: map[string]any{"api_key": "synthetic-burst-1", "base_url": "https://Shared-Burst.Example.INVALID/v1"},
				Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
			},
			96202: {
				ID: 96202, SubsiteID: &sub1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
				Credentials: map[string]any{"api_key": "synthetic-burst-2", "base_url": "https://shared-burst.example.invalid./v1"},
				Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
			},
			96203: {
				ID: 96203, SubsiteID: &sub2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
				ProxyID: &p1, Proxy: &Proxy{ID: p1, Protocol: "http", Host: "proxy-a.example.invalid", Port: 8080, Status: StatusActive},
				Credentials: map[string]any{"api_key": "synthetic-burst-3", "base_url": "http://shared-burst.example.invalid:8080/v1"},
				Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
			},
			96204: {
				ID: 96204, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
				Credentials: map[string]any{"api_key": "synthetic-fast-1", "base_url": "https://other-fast.example.invalid/v1"},
				Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: accounts}
		settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
			SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30,"balance_interval_minutes":30}`,
		}}
		svc := newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
		svc.now = func() time.Time { return now }

		runErr := make(chan error, 1)
		go func() {
			runErr <- svc.RunDue(context.Background())
		}()

		select {
		case <-slowStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("slow host probe did not start")
		}

		// The unrelated fast host must finish while the slow host is still blocked.
		select {
		case <-fastDone:
		case <-time.After(2 * time.Second):
			if slowReleased.CompareAndSwap(false, true) {
				close(releaseSlow)
			}
			t.Fatal("unrelated fast host was blocked by slow host throttling")
		}

		if slowReleased.CompareAndSwap(false, true) {
			close(releaseSlow)
		}
		require.NoError(t, <-runErr)

		require.Equal(t, 1, transport.maxConcurrent("shared-burst.example.invalid"), "same normalized host across subsites/proxies/ports must stay serialized in scheduled sweep")
		require.Equal(t, 1, transport.maxConcurrent("other-fast.example.invalid"))

		slowBillingTimesMu.Lock()
		starts := append([]time.Time(nil), slowBillingStarts...)
		slowBillingTimesMu.Unlock()
		require.Len(t, starts, 3)
		require.GreaterOrEqual(t, starts[2].Sub(starts[1]), 10*time.Millisecond, "consecutive same-host network probes must honor stagger pacing")
	})

	t.Run("respects_bounded_per_host_concurrency_cap_greater_than_one", func(t *testing.T) {
		prevStagger := upstreamSameHostProbeStaggerDelay
		prevMaxPerHost := upstreamBillingProbeScheduledHostConcurrency
		upstreamSameHostProbeStaggerDelay = 0
		upstreamBillingProbeScheduledHostConcurrency = 2
		t.Cleanup(func() {
			upstreamSameHostProbeStaggerDelay = prevStagger
			upstreamBillingProbeScheduledHostConcurrency = prevMaxPerHost
		})

		now := time.Date(2026, time.December, 22, 12, 30, 0, 0, time.UTC)
		transport := &stabilityProbeTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				time.Sleep(25 * time.Millisecond)
				if req.URL.Path == "/v1/sub2api/billing" {
					return stabilityJSONResp(http.StatusOK, nil, billingBody), nil
				}
				return stabilityJSONResp(http.StatusOK, nil, usageBody), nil
			},
		}

		accounts := make(map[int64]*Account, 6)
		for i := int64(0); i < 4; i++ {
			id := 96301 + i
			sub := i + 1
			accounts[id] = &Account{
				ID: id, SubsiteID: &sub, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
				Credentials: map[string]any{"api_key": fmt.Sprintf("synthetic-cap2-%d", id), "base_url": "https://cap2-host.example.invalid/v1"},
				Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
			}
		}
		for i := int64(0); i < 2; i++ {
			id := 96311 + i
			accounts[id] = &Account{
				ID: id, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
				Credentials: map[string]any{"api_key": fmt.Sprintf("synthetic-peer-%d", id), "base_url": fmt.Sprintf("https://peer-host-%d.example.invalid/v1", i)},
				Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
			}
		}

		repo := &upstreamBillingProbeAccountRepo{accounts: accounts}
		settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
			SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30,"balance_interval_minutes":30}`,
		}}
		svc := newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
		svc.now = func() time.Time { return now }

		require.NoError(t, svc.RunDue(context.Background()))
		require.Equal(t, 2, transport.maxConcurrent("cap2-host.example.invalid"), "per-host semaphore must cap concurrent probes at configured bound")
	})

	t.Run("bounded_host_throttle_pool_reclaims_idle_and_releases_on_cancel", func(t *testing.T) {
		now := time.Date(2026, time.December, 22, 13, 0, 0, 0, time.UTC)
		svc := &UpstreamBillingProbeService{
			hostThrottles: boundedHostThrottlePool{maxEntries: 3, idleTTL: 10 * time.Minute},
			now:           func() time.Time { return now },
		}

		for i := range 10 {
			rel, ok := svc.acquireHostThrottle(context.Background(), fmt.Sprintf("host-%d.example.invalid", i), 1, 0)
			require.True(t, ok)
			rel(false)
		}
		require.LessOrEqual(t, svc.hostThrottles.Len(), 3)

		relHeld, ok := svc.acquireHostThrottle(context.Background(), "busy.example.invalid", 1, 0)
		require.True(t, ok)

		cancelCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, ok = svc.acquireHostThrottle(cancelCtx, "busy.example.invalid", 1, 0)
		require.False(t, ok)

		relHeld(false)
		// After releasing, next acquire succeeds immediately (no leaked semaphore slot).
		relNext, ok := svc.acquireHostThrottle(context.Background(), "busy.example.invalid", 1, 0)
		require.True(t, ok)
		relNext(false)

		now = now.Add(15 * time.Minute)
		swept := svc.hostThrottles.SweepIdle(now)
		require.GreaterOrEqual(t, swept, 1)
		require.Zero(t, svc.hostThrottles.Len())
	})
}

func TestUpstreamBillingProbeBalanceAndRateStatusIsolation(t *testing.T) {
	now := time.Date(2026, time.December, 22, 14, 0, 0, 0, time.UTC)

	const sub2UsageBody = `{"isValid":true,"mode":"unrestricted","remaining":88.25,"balance":88.25,"unit":"USD"}`
	const newAPIUsageBody = `{"code":true,"data":{"object":"token_usage","total_available":2500000,"total_used":500000,"total_granted":3000000,"unlimited_quota":false,"user_quota":{"total_available":10000000,"total_used":0}}}`
	const legacySubBody = `{"object":"billing_subscription","hard_limit_usd":50,"soft_limit_usd":50,"system_hard_limit_usd":50,"access_until":0}`
	const legacyUsageBody = `{"object":"list","total_usage":1000}`

	rateCases := []struct {
		name       string
		statusCode int
		header     http.Header
		body       string
	}{
		{"200_html_spa_fallback", http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, `<!doctype html><html><body>SPA</body></html>`},
		{"200_non_sub2api_json", http.StatusOK, nil, `{"success":false,"message":"unknown route"}`},
		{"200_empty_body", http.StatusOK, nil, ``},
		{"302_login_redirect", http.StatusFound, http.Header{"Location": []string{"/login"}}, ``},
		{"404_not_found", http.StatusNotFound, nil, `{"error":"not found"}`},
	}

	kinds := []struct {
		name       string
		wantKind   string
		balanceURL string
		routes     map[string]string
	}{
		{
			name:       "sub2api_without_rate_endpoint",
			wantKind:   UpstreamKindSub2API,
			balanceURL: upstreamBalanceProbePath,
			routes:     map[string]string{upstreamBalanceProbePath: sub2UsageBody},
		},
		{
			name:       "newapi",
			wantKind:   UpstreamKindNewAPI,
			balanceURL: upstreamNewAPIUsagePath,
			routes: map[string]string{
				upstreamNewAPIUsagePath:  newAPIUsageBody,
				upstreamNewAPIStatusPath: `{"data":{"quota_per_unit":500000}}`,
			},
		},
		{
			name:       "openai_compatible",
			wantKind:   UpstreamKindOpenAICompatible,
			balanceURL: upstreamLegacySubscriptionPath,
			routes: map[string]string{
				upstreamLegacySubscriptionPath: legacySubBody,
				upstreamLegacyUsagePath:        legacyUsageBody,
			},
		},
	}

	var nextID int64 = 96400
	for _, kindCase := range kinds {
		for _, rateCase := range rateCases {
			nextID++
			id := nextID
			t.Run(kindCase.name+"_"+rateCase.name, func(t *testing.T) {
				transport := &stabilityProbeTransport{
					handler: func(req *http.Request) (*http.Response, error) {
						if req.URL.Path == "/v1/sub2api/billing" {
							return stabilityJSONResp(rateCase.statusCode, rateCase.header, rateCase.body), nil
						}
						if body, ok := kindCase.routes[req.URL.Path]; ok {
							return stabilityJSONResp(http.StatusOK, nil, body), nil
						}
						return stabilityJSONResp(http.StatusNotFound, nil, `{}`), nil
					},
				}
				acc := &Account{
					ID:          id,
					Platform:    PlatformOpenAI,
					Type:        AccountTypeAPIKey,
					Status:      StatusActive,
					Concurrency: 1,
					Credentials: map[string]any{
						"api_key":  fmt.Sprintf("synthetic-iso-%d", id),
						"base_url": fmt.Sprintf("https://iso-%d.example.invalid/v1", id),
					},
					Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
				}
				repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
				svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
				svc.now = func() time.Time { return now }

				snap, err := svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
				require.NoError(t, err)
				require.NotNil(t, snap)
				require.Equal(t, kindCase.wantKind, snap.UpstreamKind)
				require.NotNil(t, snap.Balance)
				require.Equal(t, UpstreamBillingProbeStatusOK, snap.Balance.Status, "healthy balance must remain ok")
				require.Empty(t, snap.Balance.LastError)
				require.Equal(t, UpstreamBillingProbeStatusOK, snap.Status, "unsupported/non-JSON rate endpoint must not clobber healthy balance into failed")
				require.Empty(t, snap.LastError)
				require.Empty(t, snap.ErrorCode)
				require.Zero(t, snap.FailureCount)
				require.Nil(t, snap.RateNextProbeAt)
			})
		}
	}

	t.Run("balance_wake_self_heals_legacy_invalid_response_snapshot_without_prior_rate", func(t *testing.T) {
		rateFuture := now.Add(20 * time.Minute)
		balDue := now.Add(-time.Minute)
		transport := &stabilityProbeTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == upstreamBalanceProbePath {
					return stabilityJSONResp(http.StatusOK, nil, sub2UsageBody), nil
				}
				return stabilityJSONResp(http.StatusOK, nil, `<html>SPA</html>`), nil
			},
		}
		acc := &Account{
			ID:          96501,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  "synthetic-heal-key",
				"base_url": "https://self-heal.example.invalid/v1",
			},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:          UpstreamBillingProbeStatusFailed,
					UpstreamKind:    UpstreamKindSub2API,
					HTTPStatus:      http.StatusOK,
					LastError:       "invalid_response",
					ErrorCode:       "invalid_response",
					FailureCount:    3,
					NextProbeAt:     balDue,
					RateNextProbeAt: &rateFuture,
					Balance: &UpstreamBalanceSnapshot{
						Status:      UpstreamBillingProbeStatusOK,
						NextProbeAt: &balDue,
						Data:        map[string]any{"is_valid": true, "remaining": 50.0, "unit": "USD"},
					},
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		snap, err := svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
		require.NoError(t, err)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamBillingProbeStatusOK, snap.Status, "legacy poisoned invalid_response snapshot with no prior rate must self-heal when balance succeeds")
		require.Empty(t, snap.LastError)
		require.Empty(t, snap.ErrorCode)
		require.Zero(t, snap.FailureCount)
		require.Nil(t, snap.RateNextProbeAt)
		require.NotNil(t, snap.Balance)
		require.Equal(t, UpstreamBillingProbeStatusOK, snap.Balance.Status)
		require.Equal(t, 88.25, snap.Balance.Data["remaining"])
	})

	t.Run("sub2api_with_prior_rate_isolates_rate_invalid_response_from_healthy_balance", func(t *testing.T) {
		prevTime := now.Add(-30 * time.Minute)
		prevFresh := prevTime.Add(time.Hour)
		transport := &stabilityProbeTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/sub2api/billing" {
					return stabilityJSONResp(http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, `<html>temporary maintenance</html>`), nil
				}
				if req.URL.Path == upstreamBalanceProbePath {
					return stabilityJSONResp(http.StatusOK, nil, sub2UsageBody), nil
				}
				return stabilityJSONResp(http.StatusNotFound, nil, `{}`), nil
			},
		}
		acc := &Account{
			ID:          96502,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  "synthetic-prior-rate-key",
				"base_url": "https://prior-rate.example.invalid/v1",
			},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       UpstreamBillingProbeStatusOK,
					UpstreamKind: UpstreamKindSub2API,
					ReceivedAt:   &prevTime,
					FreshUntil:   &prevFresh,
					Data: map[string]any{
						"object":                    "sub2api.key_billing",
						"schema_version":            1,
						"billing_scope":             "token",
						"group_rate_multiplier":     0.8,
						"resolved_rate_multiplier":  0.8,
						"peak_rate_enabled":         false,
						"effective_rate_multiplier": 0.8,
						"observed_at":               prevTime.Format(time.RFC3339),
					},
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		snap, err := svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
		require.NoError(t, err)
		require.NotNil(t, snap)
		// Rate tracks its own failure while preserving previous rate data.
		require.Equal(t, UpstreamBillingProbeStatusFailed, snap.Status)
		require.Equal(t, "invalid_response", snap.LastError)
		require.Equal(t, 0.8, snap.Data["resolved_rate_multiplier"])
		require.NotNil(t, snap.RateNextProbeAt)
		// Balance stays cleanly separated and healthy.
		require.NotNil(t, snap.Balance)
		require.Equal(t, UpstreamBillingProbeStatusOK, snap.Balance.Status)
		require.Empty(t, snap.Balance.LastError)
		require.Zero(t, snap.Balance.RetryCount)
		require.Equal(t, 88.25, snap.Balance.Data["remaining"])
	})

	t.Run("shared_balance_reuse_preserves_real_rate_failure_and_clears_unsupported_error_code", func(t *testing.T) {
		prevStagger := upstreamSameHostProbeStaggerDelay
		upstreamSameHostProbeStaggerDelay = 0
		t.Cleanup(func() { upstreamSameHostProbeStaggerDelay = prevStagger })

		const sharedURL = "https://shared-iso.example.invalid/v1"
		const sharedKey = "synthetic-shared-iso-key"
		var failPeerRate atomic.Bool

		transport := &stabilityProbeTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/sub2api/billing" {
					if failPeerRate.Load() {
						return stabilityJSONResp(http.StatusInternalServerError, nil, `{"error":"rate down"}`), nil
					}
					return stabilityJSONResp(http.StatusOK, http.Header{"Content-Type": []string{"text/html"}}, `<html>SPA</html>`), nil
				}
				if req.URL.Path == upstreamBalanceProbePath {
					return stabilityJSONResp(http.StatusOK, nil, sub2UsageBody), nil
				}
				return stabilityJSONResp(http.StatusNotFound, nil, `{}`), nil
			},
		}

		donor := &Account{
			ID: 96511, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": sharedKey, "base_url": sharedURL},
			Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
		peerUnsupportedRate := &Account{
			ID: 96512, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": sharedKey, "base_url": sharedURL},
			Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
		peerFailedRate := &Account{
			ID: 96513, Platform: PlatformGemini, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": sharedKey, "base_url": sharedURL},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       UpstreamBillingProbeStatusOK,
					UpstreamKind: UpstreamKindSub2API,
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{
			donor.ID: donor, peerUnsupportedRate.ID: peerUnsupportedRate, peerFailedRate.ID: peerFailedRate,
		}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		// Donor warms sameKeyBalanceCache.
		donorSnap, err := svc.probeScheduledAccountWithIntervals(context.Background(), donor.ID, 30, 30)
		require.NoError(t, err)
		require.Equal(t, UpstreamBillingProbeStatusOK, donorSnap.Status)
		require.Equal(t, UpstreamBillingProbeStatusOK, donorSnap.Balance.Status)

		// Peer with 200 HTML unsupported rate reuses donor balance and promotes cleanly with empty ErrorCode.
		peerSnap1, err := svc.probeScheduledAccountWithIntervals(context.Background(), peerUnsupportedRate.ID, 30, 30)
		require.NoError(t, err)
		require.Equal(t, UpstreamBillingProbeStatusOK, peerSnap1.Status)
		require.Empty(t, peerSnap1.LastError)
		require.Empty(t, peerSnap1.ErrorCode)
		require.Equal(t, UpstreamBillingProbeStatusOK, peerSnap1.Balance.Status)
		require.Equal(t, 1, transport.pathCalls(upstreamBalanceProbePath), "peer must reuse cached same-key balance")

		// Peer whose Sub2API rate endpoint genuinely failed (500) reuses donor balance
		// while preserving its failed rate status cleanly separated from the healthy balance.
		fastUpstreamBalanceRetryBackoff(t)
		failPeerRate.Store(true)
		peerSnap2, err := svc.probeScheduledAccountWithIntervals(context.Background(), peerFailedRate.ID, 30, 30)
		require.NoError(t, err)
		require.Equal(t, UpstreamBillingProbeStatusFailed, peerSnap2.Status)
		require.Equal(t, "http_error", peerSnap2.LastError)
		require.Equal(t, UpstreamBillingProbeStatusOK, peerSnap2.Balance.Status)
		require.Equal(t, 88.25, peerSnap2.Balance.Data["remaining"])
	})
}
