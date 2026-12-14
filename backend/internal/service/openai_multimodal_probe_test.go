package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

type multimodalProbeTestAccountRepo struct {
	AccountRepository
	mu       sync.Mutex
	accounts map[int64]*Account
	updates  map[int64][]map[string]any
}

func newMultimodalProbeTestAccountRepo(accounts ...Account) *multimodalProbeTestAccountRepo {
	m := make(map[int64]*Account, len(accounts))
	for i := range accounts {
		cp := accounts[i]
		if cp.Extra != nil {
			extraCopy := make(map[string]any, len(cp.Extra))
			for k, v := range cp.Extra {
				extraCopy[k] = v
			}
			cp.Extra = extraCopy
		}
		m[cp.ID] = &cp
	}
	return &multimodalProbeTestAccountRepo{
		accounts: m,
		updates:  make(map[int64][]map[string]any),
	}
}

func (r *multimodalProbeTestAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := *acc
	if acc.Extra != nil {
		cp.Extra = make(map[string]any, len(acc.Extra))
		for k, v := range acc.Extra {
			cp.Extra[k] = v
		}
	}
	return &cp, nil
}

func (r *multimodalProbeTestAccountRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if acc.Platform != platform || acc.Status != StatusActive || !acc.Schedulable {
			continue
		}
		cp := *acc
		if acc.Extra != nil {
			cp.Extra = make(map[string]any, len(acc.Extra))
			for k, v := range acc.Extra {
				cp.Extra[k] = v
			}
		}
		out = append(out, cp)
	}
	return out, nil
}

func (r *multimodalProbeTestAccountRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok {
		return ErrAccountNotFound
	}
	if acc.Extra == nil {
		acc.Extra = make(map[string]any)
	}
	copied := make(map[string]any, len(updates))
	for k, v := range updates {
		acc.Extra[k] = v
		copied[k] = v
	}
	r.updates[id] = append(r.updates[id], copied)
	return nil
}

type multimodalProbeCaptureUpstream struct {
	mu      sync.Mutex
	reqs    []*http.Request
	bodies  []string
	handler func(req *http.Request, body []byte) (*http.Response, error)
}

func (u *multimodalProbeCaptureUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.recordAndHandle(req)
}

func (u *multimodalProbeCaptureUpstream) DoWithTLS(req *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.recordAndHandle(req)
}

func (u *multimodalProbeCaptureUpstream) recordAndHandle(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	u.mu.Lock()
	u.reqs = append(u.reqs, req)
	u.bodies = append(u.bodies, string(body))
	fn := u.handler
	u.mu.Unlock()
	if fn != nil {
		return fn(req, body)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"id":"resp_ok","status":"completed"}`)),
	}, nil
}

type stubLeaderLockCache struct {
	allow bool
}

func (s *stubLeaderLockCache) TryAcquireLeaderLock(_ context.Context, _, _ string, _ time.Duration) (bool, error) {
	return s.allow, nil
}

func (s *stubLeaderLockCache) ReleaseLeaderLock(_ context.Context, _, _ string) error {
	return nil
}

func TestOpenAIMultimodalProbe1x1PNGIsValid(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(openAIMultimodalProbe1x1PNGBase64)
	require.NoError(t, err)
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	require.NoError(t, err)
	require.Equal(t, 1, cfg.Width)
	require.Equal(t, 1, cfg.Height)
}

func TestProbeOpenAIMultimodalSupport_ResponsesChatOAuthInconclusiveAndSSRF(t *testing.T) {
	t.Run("apikey_responses_supported_clears_cache", func(t *testing.T) {
		acc := Account{
			ID:          11,
			Name:        "openai-responses",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://api.example.com",
				"model_mapping": map[string]any{
					"gpt-image-1": "gpt-image-1",
					"gpt-5.4":     "gpt-5.4",
				},
			},
			Extra: map[string]any{
				OpenAIMultimodalSupportedExtraKey: false,
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		upstream := &multimodalProbeCaptureUpstream{}
		redisCache := newStubSIWCRedisGatewayCache(nil)
		gw := &OpenAIGatewayService{accountRepo: repo, cache: redisCache}
		gw.MarkOpenAIMultimodalUnsupportedInCache(context.Background(), acc.ID)
		require.Equal(t, uint32(OpenAISIWCCapabilityMultimodal), redisCache.siwcMap[acc.ID])

		testSvc := &AccountTestService{
			accountRepo:          repo,
			httpUpstream:         upstream,
			cfg:                  &config.Config{},
			openaiGatewayService: gw,
		}
		res, err := testSvc.ProbeOpenAIMultimodalSupport(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, OpenAIMultimodalProbeStatusSupported, res.Status)
		require.NotNil(t, res.Supported)
		require.True(t, *res.Supported)
		require.Equal(t, http.StatusOK, res.HTTPStatus)
		require.Empty(t, res.NextProbeAt)
		require.Len(t, upstream.reqs, 1)
		require.Equal(t, "https://api.example.com/v1/responses", upstream.reqs[0].URL.String())
		require.Contains(t, upstream.bodies[0], `"input_image"`)
		require.Contains(t, upstream.bodies[0], `"model":"gpt-5.4"`)

		updated, err := repo.GetByID(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, true, updated.Extra[OpenAIMultimodalSupportedExtraKey])
		_, stillInRedis := redisCache.siwcMap[acc.ID]
		require.False(t, stillInRedis, "successful probe must clear cached unsupported bit")
	})

	t.Run("apikey_chat_completions_unsupported_marks_and_schedules_cooldown", func(t *testing.T) {
		acc := Account{
			ID:          12,
			Name:        "openai-chat-only",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://relay.example.com",
			},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesSupported: false,
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		upstream := &multimodalProbeCaptureUpstream{
			handler: func(_ *http.Request, _ []byte) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"This upstream does not support image input","type":"invalid_request_error"}}`)),
				}, nil
			},
		}
		redisCache := newStubSIWCRedisGatewayCache(nil)
		gw := &OpenAIGatewayService{accountRepo: repo, cache: redisCache}
		testSvc := &AccountTestService{
			accountRepo:          repo,
			httpUpstream:         upstream,
			cfg:                  &config.Config{},
			openaiGatewayService: gw,
		}
		res, err := testSvc.ProbeOpenAIMultimodalSupport(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, OpenAIMultimodalProbeStatusUnsupported, res.Status)
		require.NotNil(t, res.Supported)
		require.False(t, *res.Supported)
		require.NotEmpty(t, res.NextProbeAt)
		require.Len(t, upstream.reqs, 1)
		require.Equal(t, "https://relay.example.com/v1/chat/completions", upstream.reqs[0].URL.String())
		require.Contains(t, upstream.bodies[0], `"image_url"`)
		require.Equal(t, uint32(OpenAISIWCCapabilityMultimodal), redisCache.siwcMap[acc.ID])

		updated, err := repo.GetByID(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, false, updated.Extra[OpenAIMultimodalSupportedExtraKey])
	})

	t.Run("inconclusive_5xx_preserves_existing_verdict", func(t *testing.T) {
		acc := Account{
			ID:          13,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://flaky.example.com",
			},
			Extra: map[string]any{
				OpenAIMultimodalSupportedExtraKey: true,
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		upstream := &multimodalProbeCaptureUpstream{
			handler: func(_ *http.Request, _ []byte) (*http.Response, error) {
				return nil, errors.New("dial tcp timeout")
			},
		}
		testSvc := &AccountTestService{
			accountRepo:  repo,
			httpUpstream: upstream,
			cfg:          &config.Config{},
		}
		res, err := testSvc.ProbeOpenAIMultimodalSupport(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, OpenAIMultimodalProbeStatusInconclusive, res.Status)
		require.NotNil(t, res.Supported)
		require.True(t, *res.Supported, "inconclusive error must not overwrite known supported=true")

		updated, err := repo.GetByID(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, true, updated.Extra[OpenAIMultimodalSupportedExtraKey])
	})

	t.Run("private_ip_rejected_by_urlvalidator", func(t *testing.T) {
		prev := accountTestAllowPrivateTargets.Load()
		SetAccountTestAllowPrivateTargetsForTest(false)
		t.Cleanup(func() { SetAccountTestAllowPrivateTargetsForTest(prev) })
		acc := Account{
			ID:          14,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "http://127.0.0.1:8080",
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		upstream := &multimodalProbeCaptureUpstream{}
		testSvc := &AccountTestService{
			accountRepo:  repo,
			httpUpstream: upstream,
			cfg:          &config.Config{},
		}
		_, err := testSvc.ProbeOpenAIMultimodalSupport(context.Background(), acc.ID)
		require.Error(t, err)
		require.Empty(t, upstream.reqs, "SSRF guard must block private IP before dialing")
	})
}

func TestRunDueMultimodalProbes_LeaderLockCooldownAndRecovery(t *testing.T) {
	prev := accountTestAllowPrivateTargets.Load()
	SetAccountTestAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { SetAccountTestAllowPrivateTargetsForTest(prev) })
	now := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)

	dueUnsupported := Account{
		ID:          101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"api_key": "k1", "base_url": "https://recover.example.com"},
		Extra: map[string]any{
			OpenAIMultimodalSupportedExtraKey:   false,
			OpenAIMultimodalCheckedAtExtraKey:   now.Add(-45 * time.Minute).Format(time.RFC3339),
			OpenAIMultimodalNextProbeAtExtraKey: now.Add(-5 * time.Minute).Format(time.RFC3339),
		},
	}
	healthyAccount := Account{
		ID:          102,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"api_key": "k2", "base_url": "https://healthy.example.com"},
		Extra: map[string]any{
			OpenAIMultimodalSupportedExtraKey: true,
		},
	}
	untouchedAccount := Account{
		ID:          103,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"api_key": "k3", "base_url": "https://untouched.example.com"},
	}
	cooldownAccount := Account{
		ID:          104,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"api_key": "k4", "base_url": "https://cooling.example.com"},
		Extra: map[string]any{
			OpenAIMultimodalSupportedExtraKey:   false,
			OpenAIMultimodalCheckedAtExtraKey:   now.Add(-5 * time.Minute).Format(time.RFC3339),
			OpenAIMultimodalNextProbeAtExtraKey: now.Add(25 * time.Minute).Format(time.RFC3339),
		},
	}
	autoProbeDisabled := Account{
		ID:          105,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"api_key": "k5", "base_url": "https://optedout.example.com"},
		Extra: map[string]any{
			OpenAIMultimodalSupportedExtraKey: false,
			OpenAIMultimodalAutoProbeExtraKey: false,
			OpenAIMultimodalCheckedAtExtraKey: now.Add(-2 * time.Hour).Format(time.RFC3339),
		},
	}

	repo := newMultimodalProbeTestAccountRepo(dueUnsupported, healthyAccount, untouchedAccount, cooldownAccount, autoProbeDisabled)
	upstream := &multimodalProbeCaptureUpstream{}
	redisCache := newStubSIWCRedisGatewayCache(nil)
	gw := &OpenAIGatewayService{accountRepo: repo, cache: redisCache}
	gw.MarkOpenAIMultimodalUnsupportedInCache(context.Background(), dueUnsupported.ID)

	testSvc := &AccountTestService{
		accountRepo:          repo,
		httpUpstream:         upstream,
		cfg:                  &config.Config{},
		openaiGatewayService: gw,
	}
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	settingSvc := &SettingService{settingRepo: settingRepo}

	// Non-leader must skip all probes.
	worker := NewUpstreamBillingProbeService(repo, testSvc, settingSvc)
	worker.now = func() time.Time { return now }
	worker.SetLeaderLock(&stubLeaderLockCache{allow: false}, nil)
	require.NoError(t, worker.RunDueMultimodalProbes(context.Background()))
	require.Empty(t, upstream.reqs, "non-leader node must not run probes")

	// Global setting disabled must skip all probes.
	settingRepo.values[SettingKeyOpenAICapabilityAutoDetectEnabled] = "false"
	worker.SetLeaderLock(&stubLeaderLockCache{allow: true}, nil)
	require.NoError(t, worker.RunDueMultimodalProbes(context.Background()))
	require.Empty(t, upstream.reqs, "global auto-detect disabled must skip periodic probes")

	// Leader with global setting enabled probes ONLY dueUnsupported (account 101) and recovers it!
	settingRepo.values[SettingKeyOpenAICapabilityAutoDetectEnabled] = "true"
	require.NoError(t, worker.RunDueMultimodalProbes(context.Background()))
	require.Len(t, upstream.reqs, 1, "must probe ONLY due unsupported account, never healthy/untouched/cooling/opted-out accounts")
	require.Equal(t, "https://recover.example.com/v1/responses", upstream.reqs[0].URL.String())

	recovered, err := repo.GetByID(context.Background(), dueUnsupported.ID)
	require.NoError(t, err)
	require.Equal(t, true, recovered.Extra[OpenAIMultimodalSupportedExtraKey])
	_, stillCached := redisCache.siwcMap[dueUnsupported.ID]
	require.False(t, stillCached)
}
