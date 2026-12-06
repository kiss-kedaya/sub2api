package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

type syncTimePricingAccountRepo struct {
	AccountRepository
	accountsByGroup map[int64][]Account
	accountsByID    map[int64]*Account
}

func (r *syncTimePricingAccountRepo) ListByGroup(_ context.Context, groupID int64) ([]Account, error) {
	return append([]Account(nil), r.accountsByGroup[groupID]...), nil
}

func (r *syncTimePricingAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	acc := r.accountsByID[id]
	if acc == nil {
		return nil, ErrAccountNotFound
	}
	cp := *acc
	return &cp, nil
}

type syncTimePricingGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *syncTimePricingGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	g := r.groups[id]
	if g == nil {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

type syncTimePricingHTTPUpstream struct {
	HTTPUpstream
	onRequest func(req *http.Request) (*http.Response, error)
}

func (u *syncTimePricingHTTPUpstream) DoWithTLS(
	req *http.Request,
	_ string,
	_ int64,
	_ int,
	_ *tlsfingerprint.Profile,
) (*http.Response, error) {
	return u.onRequest(req)
}

func newSyncTimePricingTestService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	httpUpstream HTTPUpstream,
) *UpstreamBillingProbeService {
	testSvc := &AccountTestService{
		httpUpstream: httpUpstream,
		cfg: &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:           false,
					AllowPrivateHosts: false,
				},
			},
		},
	}
	svc := NewUpstreamBillingProbeService(accountRepo, testSvc, nil)
	svc.SetGroupRepository(groupRepo)
	return svc
}

func jsonHTTPResponse(status int, payload any) *http.Response {
	raw, _ := json.Marshal(payload)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

func TestSyncChannelUpstreamTimePricing_FromBillingProbe(t *testing.T) {
	subID := int64(72)
	groupRepo := &syncTimePricingGroupRepo{
		groups: map[int64]*Group{
			101: {ID: 101, Platform: PlatformDeepseek, SubsiteID: &subID},
		},
	}
	acc := Account{
		ID:        501,
		Platform:  PlatformDeepseek,
		Type:      AccountTypeAPIKey,
		Status:    StatusActive,
		SubsiteID: &subID,
		Credentials: map[string]any{
			"base_url": "https://relay.example.com/v1",
			"api_key":  "test-key-must-not-leak",
		},
	}
	accountRepo := &syncTimePricingAccountRepo{
		accountsByGroup: map[int64][]Account{101: {acc}},
		accountsByID:    map[int64]*Account{501: &acc},
	}

	var requestedURLs []string
	upstream := &syncTimePricingHTTPUpstream{
		onRequest: func(req *http.Request) (*http.Response, error) {
			requestedURLs = append(requestedURLs, req.URL.String())
			require.Equal(t, "Bearer test-key-must-not-leak", req.Header.Get("Authorization"))
			return jsonHTTPResponse(http.StatusOK, map[string]any{
				"object":                    "sub2api.key_billing",
				"schema_version":            1,
				"billing_scope":             "token",
				"group_rate_multiplier":     1.0,
				"resolved_rate_multiplier":  1.0,
				"peak_rate_enabled":         false,
				"effective_rate_multiplier": 1.0,
				"observed_at":               time.Now().UTC().Format(time.RFC3339Nano),
				"model_time_pricing": map[string]any{
					"deepseek-chat": map[string]any{
						"timezone":      "Asia/Shanghai",
						"weekdays_only": false,
						"periods": []map[string]any{
							{"start_time": "00:30:00", "end_time": "08:30:00", "multiplier": 0.5},
						},
					},
				},
			}), nil
		},
	}

	svc := newSyncTimePricingTestService(accountRepo, groupRepo, upstream)
	res, err := svc.SyncChannelUpstreamTimePricing(context.Background(), SyncChannelUpstreamTimePricingInput{
		SubsiteID: &subID,
		Platform:  PlatformDeepseek,
		GroupIDs:  []int64{101},
		Models:    []string{"deepseek-chat"},
	})
	require.NoError(t, err)
	require.Equal(t, "billing_probe", res.Source)
	require.Equal(t, "relay.example.com", res.UpstreamHost)
	require.Equal(t, 1, res.ScannedAccounts)
	require.Contains(t, res.MatchedModels, "deepseek-chat")
	require.Len(t, res.MatchedModels["deepseek-chat"].Periods, 1)
	require.Equal(t, 0.5, res.MatchedModels["deepseek-chat"].Periods[0].Multiplier)
	require.Equal(t, []string{"https://relay.example.com/v1/sub2api/billing?include_time_pricing=1&platform=deepseek"}, requestedURLs)
}

func TestSyncChannelUpstreamTimePricing_FallbackToModelPlazaWithoutCredentials(t *testing.T) {
	subID := int64(72)
	groupRepo := &syncTimePricingGroupRepo{
		groups: map[int64]*Group{
			102: {ID: 102, Platform: PlatformAnthropic, SubsiteID: &subID},
		},
	}
	acc := Account{
		ID:        502,
		Platform:  PlatformAnthropic,
		Type:      AccountTypeAPIKey,
		Status:    StatusActive,
		SubsiteID: &subID,
		Credentials: map[string]any{
			"base_url": "https://relay.example.com",
			"api_key":  "test-key-must-not-leak",
		},
	}
	accountRepo := &syncTimePricingAccountRepo{
		accountsByGroup: map[int64][]Account{102: {acc}},
		accountsByID:    map[int64]*Account{502: &acc},
	}

	upstream := &syncTimePricingHTTPUpstream{
		onRequest: func(req *http.Request) (*http.Response, error) {
			if strings.HasSuffix(req.URL.Path, "/v1/sub2api/billing") {
				return jsonHTTPResponse(http.StatusOK, map[string]any{
					"object":                    "sub2api.key_billing",
					"schema_version":            1,
					"billing_scope":             "token",
					"group_rate_multiplier":     0.8,
					"resolved_rate_multiplier":  0.8,
					"peak_rate_enabled":         false,
					"effective_rate_multiplier": 0.8,
					"observed_at":               time.Now().UTC().Format(time.RFC3339Nano),
				}), nil
			}
			require.Equal(t, "/api/v1/model-plaza", req.URL.Path)
			require.Empty(t, req.Header.Get("Authorization"), "public model-plaza probe must never send API key")
			return jsonHTTPResponse(http.StatusOK, map[string]any{
				"code": 0,
				"data": map[string]any{
					"groups": []map[string]any{
						{
							"name":            "Claude 1.0x",
							"platform":        "anthropic",
							"rate_multiplier": 1.0,
							"models": []map[string]any{
								{
									"name":     "claude-sonnet-4-5",
									"platform": "anthropic",
									"time_pricing": map[string]any{
										"timezone": "Asia/Shanghai",
										"periods": []map[string]any{
											{"start_time": "09:00:00", "end_time": "18:00:00", "multiplier": 2.0},
										},
									},
								},
							},
						},
						{
							"name":            "Claude 0.8x Matched",
							"platform":        "anthropic",
							"rate_multiplier": 0.8,
							"models": []map[string]any{
								{
									"name":     "claude-sonnet-4-5",
									"platform": "anthropic",
									"time_pricing": map[string]any{
										"timezone":      "Asia/Shanghai",
										"weekdays_only": true,
										"periods": []map[string]any{
											{"start_time": "01:00:00", "end_time": "09:00:00", "multiplier": 0.6},
										},
									},
								},
							},
						},
					},
				},
			}), nil
		},
	}

	svc := newSyncTimePricingTestService(accountRepo, groupRepo, upstream)
	res, err := svc.SyncChannelUpstreamTimePricing(context.Background(), SyncChannelUpstreamTimePricingInput{
		SubsiteID: &subID,
		Platform:  PlatformAnthropic,
		GroupIDs:  []int64{102},
		Models:    []string{"claude-sonnet-4-5"},
	})
	require.NoError(t, err)
	require.Equal(t, "model_plaza", res.Source)
	require.Contains(t, res.MatchedModels, "claude-sonnet-4-5")
	require.True(t, res.MatchedModels["claude-sonnet-4-5"].WeekdaysOnly)
	require.Equal(t, 0.6, res.MatchedModels["claude-sonnet-4-5"].Periods[0].Multiplier)
}

func TestSyncChannelUpstreamTimePricing_EnforcesTenantIsolationAndSSRF(t *testing.T) {
	prevAllowPrivate := accountTestAllowPrivateTargets.Load()
	SetAccountTestAllowPrivateTargetsForTest(false)
	t.Cleanup(func() { SetAccountTestAllowPrivateTargetsForTest(prevAllowPrivate) })

	sub72 := int64(72)
	sub99 := int64(99)
	groupRepo := &syncTimePricingGroupRepo{
		groups: map[int64]*Group{
			1: {ID: 1, Platform: PlatformOpenAI, SubsiteID: nil},
			2: {ID: 2, Platform: PlatformOpenAI, SubsiteID: &sub99},
			3: {ID: 3, Platform: PlatformOpenAI, SubsiteID: &sub72},
		},
	}
	privateAcc := Account{
		ID:        600,
		Platform:  PlatformOpenAI,
		Type:      AccountTypeAPIKey,
		Status:    StatusActive,
		SubsiteID: &sub72,
		Credentials: map[string]any{
			"base_url": "https://127.0.0.1:8443/v1",
			"api_key":  "test-key-must-not-leak",
		},
	}
	accountRepo := &syncTimePricingAccountRepo{
		accountsByGroup: map[int64][]Account{3: {privateAcc}},
		accountsByID:    map[int64]*Account{600: &privateAcc},
	}

	called := 0
	upstream := &syncTimePricingHTTPUpstream{
		onRequest: func(req *http.Request) (*http.Response, error) {
			called++
			return jsonHTTPResponse(http.StatusOK, map[string]any{}), nil
		},
	}
	svc := newSyncTimePricingTestService(accountRepo, groupRepo, upstream)

	// Subsite 72 cannot query main-site group 1.
	_, err := svc.SyncChannelUpstreamTimePricing(context.Background(), SyncChannelUpstreamTimePricingInput{
		SubsiteID: &sub72,
		Platform:  PlatformOpenAI,
		GroupIDs:  []int64{1},
	})
	require.Error(t, err)
	require.Zero(t, called)

	// Subsite 72 cannot query subsite 99's group 2.
	_, err = svc.SyncChannelUpstreamTimePricing(context.Background(), SyncChannelUpstreamTimePricingInput{
		SubsiteID: &sub72,
		Platform:  PlatformOpenAI,
		GroupIDs:  []int64{2},
	})
	require.Error(t, err)
	require.Zero(t, called)

	// Main-site cannot sync a subsite group.
	_, err = svc.SyncChannelUpstreamTimePricing(context.Background(), SyncChannelUpstreamTimePricingInput{
		SubsiteID: nil,
		Platform:  PlatformOpenAI,
		GroupIDs:  []int64{3},
	})
	require.Error(t, err)
	require.Zero(t, called)

	// Private loopback base_url is rejected without making outbound HTTP request.
	res, err := svc.SyncChannelUpstreamTimePricing(context.Background(), SyncChannelUpstreamTimePricingInput{
		SubsiteID: &sub72,
		Platform:  PlatformOpenAI,
		GroupIDs:  []int64{3},
	})
	require.NoError(t, err)
	require.Zero(t, called)
	require.Equal(t, "none", res.Source)
	require.Contains(t, res.Warnings, "invalid_upstream_base_url")
}

func TestChannelTimePricingFromPeakRate_OvernightSplit(t *testing.T) {
	tp := channelTimePricingFromPeakRate("22:00", "08:00", "Asia/Shanghai", 0.5)
	require.NotNil(t, tp)
	require.Equal(t, "Asia/Shanghai", tp.Timezone)
	require.Len(t, tp.Periods, 2)
	require.Equal(t, "00:00:00", tp.Periods[0].StartTime)
	require.Equal(t, "08:00:00", tp.Periods[0].EndTime)
	require.Equal(t, "22:00:00", tp.Periods[1].StartTime)
	require.Equal(t, "00:00:00", tp.Periods[1].EndTime)
	require.NoError(t, validateChannelTimePricing(tp))
}

func TestSyncChannelUpstreamTimePricing_RejectsCleartextHTTPBillingEvenWhenPrivateHostsAllowed(t *testing.T) {
	groupRepo := &syncTimePricingGroupRepo{
		groups: map[int64]*Group{
			10: {ID: 10, Platform: PlatformAnthropic},
		},
	}
	acc := Account{
		ID:       701,
		Platform: PlatformAnthropic,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"base_url": "http://relay.example.com/v1",
			"api_key":  "test-key-must-not-leak",
		},
	}
	accountRepo := &syncTimePricingAccountRepo{
		accountsByGroup: map[int64][]Account{10: {acc}},
		accountsByID:    map[int64]*Account{701: &acc},
	}

	var billingAttempted bool
	upstream := &syncTimePricingHTTPUpstream{
		onRequest: func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "/v1/sub2api/billing") {
				billingAttempted = true
			}
			// Public model-plaza probe must never carry Authorization header.
			require.Empty(t, req.Header.Get("Authorization"))
			return jsonHTTPResponse(http.StatusNotFound, map[string]any{}), nil
		},
	}
	testSvc := &AccountTestService{
		httpUpstream: upstream,
		cfg: &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:           false,
					AllowPrivateHosts: true,
					AllowInsecureHTTP: true,
				},
			},
		},
	}
	svc := NewUpstreamBillingProbeService(accountRepo, testSvc, nil)
	svc.SetGroupRepository(groupRepo)

	res, err := svc.SyncChannelUpstreamTimePricing(context.Background(), SyncChannelUpstreamTimePricingInput{
		Platform: PlatformAnthropic,
		GroupIDs: []int64{10},
		Models:   []string{"claude-sonnet-4-5"},
	})
	require.NoError(t, err)
	require.False(t, billingAttempted, "stored API key must never be sent over cleartext HTTP")
	require.Contains(t, res.Warnings, "insecure_upstream_scheme")
}

func TestSyncChannelUpstreamTimePricing_ExposesAmbiguousModelsThroughDefaultFallback(t *testing.T) {
	groupRepo := &syncTimePricingGroupRepo{
		groups: map[int64]*Group{
			11: {ID: 11, Platform: PlatformAnthropic},
		},
	}
	acc := Account{
		ID:       702,
		Platform: PlatformAnthropic,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
		Credentials: map[string]any{
			"base_url": "https://relay.example.com/v1",
			"api_key":  "test-key-must-not-leak",
		},
	}
	accountRepo := &syncTimePricingAccountRepo{
		accountsByGroup: map[int64][]Account{11: {acc}},
		accountsByID:    map[int64]*Account{702: &acc},
	}

	upstream := &syncTimePricingHTTPUpstream{
		onRequest: func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "/v1/sub2api/billing") {
				return jsonHTTPResponse(http.StatusNotFound, map[string]any{}), nil
			}
			return jsonHTTPResponse(http.StatusOK, map[string]any{
				"data": map[string]any{
					"groups": []map[string]any{
						{
							"name":                 "Group A",
							"platform":             "anthropic",
							"rate_multiplier":      1.0,
							"peak_rate_enabled":    true,
							"peak_start":           "09:00",
							"peak_end":             "18:00",
							"peak_rate_multiplier": 1.2,
							"timezone":             "Asia/Shanghai",
							"models": []map[string]any{
								{
									"name": "claude-sonnet-4-5",
									"time_pricing": map[string]any{
										"timezone": "Asia/Shanghai",
										"periods": []map[string]any{
											{"start_time": "01:00:00", "end_time": "08:00:00", "multiplier": 0.5},
										},
									},
								},
							},
						},
						{
							"name":                 "Group B",
							"platform":             "anthropic",
							"rate_multiplier":      1.0,
							"peak_rate_enabled":    true,
							"peak_start":           "09:00",
							"peak_end":             "18:00",
							"peak_rate_multiplier": 1.2,
							"timezone":             "Asia/Shanghai",
							"models": []map[string]any{
								{
									"name": "claude-sonnet-4-5",
									"time_pricing": map[string]any{
										"timezone": "Asia/Shanghai",
										"periods": []map[string]any{
											{"start_time": "00:00:00", "end_time": "06:00:00", "multiplier": 0.7},
										},
									},
								},
							},
						},
					},
				},
			}), nil
		},
	}
	svc := newSyncTimePricingTestService(accountRepo, groupRepo, upstream)
	res, err := svc.SyncChannelUpstreamTimePricing(context.Background(), SyncChannelUpstreamTimePricingInput{
		Platform: PlatformAnthropic,
		GroupIDs: []int64{11},
		Models:   []string{"claude-sonnet-4-5", "claude-haiku-4-5"},
	})
	require.NoError(t, err)
	require.NotContains(t, res.MatchedModels, "claude-sonnet-4-5")
	require.Equal(t, []string{"claude-sonnet-4-5"}, res.AmbiguousModels)
	require.NotNil(t, res.DefaultTimePricing)
	require.Contains(t, res.Warnings, "ambiguous_upstream_schedule")
}
