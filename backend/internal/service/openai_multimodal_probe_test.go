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
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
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

func TestSelectOpenAIMultimodalProbeModel_RankingAndSnapshotFallback(t *testing.T) {
	t.Run("0_07x_8_model_mapping_picks_vision_model_over_codex_auto_review", func(t *testing.T) {
		acc := &Account{
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"codex-auto-review":      "codex-auto-review",
					"gpt-5.4-openai-compact": "gpt-5.4-openai-compact",
					"gpt-5.6-sol":            "gpt-5.6-sol",
					"gpt-6-sol":              "gpt-6-sol",
					"gpt-6.1-sol":            "gpt-6.1-sol",
					"gpt-6.2-sol":            "gpt-6.2-sol",
					"gpt-6.2-astra":          "gpt-6.2-astra",
					"gpt-6.3-astra":          "gpt-6.3-astra",
				},
			},
		}
		require.Equal(t, "gpt-6.3-astra", selectOpenAIMultimodalProbeModel(acc))
	})

	t.Run("general_gpt_ranks_ahead_of_specialized_review_and_compact", func(t *testing.T) {
		acc := &Account{
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"codex-auto-review":      "codex-auto-review",
					"gpt-5.4-openai-compact": "gpt-5.4-openai-compact",
					"gpt-5.3-codex":          "gpt-5.3-codex",
				},
			},
		}
		require.Equal(t, "gpt-5.3-codex", selectOpenAIMultimodalProbeModel(acc))

		accCustom := &Account{
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-5.4": "custom-vision-upstream",
				},
			},
		}
		require.Equal(t, "custom-vision-upstream", selectOpenAIMultimodalProbeModel(accCustom))

		accSpecializedOnly := &Account{
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"codex-auto-review": "codex-auto-review",
				},
			},
		}
		require.Equal(t, "codex-auto-review", selectOpenAIMultimodalProbeModel(accSpecializedOnly))
	})

	t.Run("metadata_snapshot_fallback_when_mapping_empty_or_wildcards", func(t *testing.T) {
		acc := &Account{
			Credentials: map[string]any{
				"model_mapping": map[string]any{
					"gpt-*": "gpt-*",
				},
			},
		}
		acc.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
			Models: map[string]UpstreamModelMetadata{
				"whisper-1":              {ID: "whisper-1", InputModalities: []string{"audio"}},
				"codex-auto-review":      {ID: "codex-auto-review", InputModalities: []string{"text"}},
				"gpt-5.4-openai-compact": {ID: "gpt-5.4-openai-compact", InputModalities: []string{"text", "image"}},
				"gpt-6.2-sol":            {ID: "gpt-6.2-sol", InputModalities: []string{"text", "image"}},
				"gpt-4o":                 {ID: "gpt-4o", InputModalities: []string{"text", "image"}},
			},
		})
		require.Equal(t, "gpt-6.2-sol", selectOpenAIMultimodalProbeModel(acc))

		// Explicit image input modality signal beats text-only and unknown custom models.
		accCustomMeta := &Account{}
		accCustomMeta.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
			Models: map[string]UpstreamModelMetadata{
				"alpha-text":   {ID: "alpha-text", InputModalities: []string{"text"}},
				"beta-unknown": {ID: "beta-unknown"},
				"zeta-vision":  {ID: "zeta-vision", InputModalities: []string{"text", "image"}},
			},
		})
		require.Equal(t, "zeta-vision", selectOpenAIMultimodalProbeModel(accCustomMeta))
	})

	t.Run("falls_back_to_default_test_model_when_no_candidates", func(t *testing.T) {
		require.Equal(t, openai.DefaultTestModel, selectOpenAIMultimodalProbeModel(nil))
		require.Equal(t, openai.DefaultTestModel, selectOpenAIMultimodalProbeModel(&Account{}))
	})
}

func TestProbeOpenAIMultimodalSupport_EndpointAndStreamingFallback(t *testing.T) {
	t.Run("chat_to_responses_endpoint_mismatch_fallback", func(t *testing.T) {
		acc := Account{
			ID:          21,
			Name:        "chat-mismatch-fallback",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://relay.example.com",
				"model_mapping": map[string]any{
					"codex-auto-review": "codex-auto-review",
					"gpt-6.3-astra":     "gpt-6.3-astra",
				},
			},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesSupported: false,
				OpenAIMultimodalSupportedExtraKey:        false,
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		upstream := &multimodalProbeCaptureUpstream{
			handler: func(req *http.Request, _ []byte) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/v1/chat/completions") {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Model is not supported on the chat completions endpoint. Please use /v1/responses instead.","type":"invalid_request_error"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"resp_ok","status":"completed"}`)),
				}, nil
			},
		}
		redisCache := newStubSIWCRedisGatewayCache(nil)
		gw := &OpenAIGatewayService{accountRepo: repo, cache: redisCache}
		gw.MarkOpenAIMultimodalUnsupportedInCache(context.Background(), acc.ID)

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
		require.Len(t, upstream.reqs, 2)
		require.Equal(t, "https://relay.example.com/v1/chat/completions", upstream.reqs[0].URL.String())
		require.Contains(t, upstream.bodies[0], `"image_url"`)
		require.Contains(t, upstream.bodies[0], `"model":"gpt-6.3-astra"`)
		require.Equal(t, "https://relay.example.com/v1/responses", upstream.reqs[1].URL.String())
		require.Contains(t, upstream.bodies[1], `"input_image"`)
		require.Contains(t, upstream.bodies[1], `"model":"gpt-6.3-astra"`)
		_, stillInRedis := redisCache.siwcMap[acc.ID]
		require.False(t, stillInRedis)
	})

	t.Run("responses_to_chat_404_endpoint_mismatch_fallback", func(t *testing.T) {
		acc := Account{
			ID:          22,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://chat-only.example.com",
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		upstream := &multimodalProbeCaptureUpstream{
			handler: func(req *http.Request, _ []byte) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/v1/responses") {
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{"Content-Type": []string{"text/plain"}},
						Body:       io.NopCloser(strings.NewReader("404 page not found")),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"chatcmpl_1","choices":[{"message":{"content":"OK"}}]}`)),
				}, nil
			},
		}
		testSvc := &AccountTestService{
			accountRepo:  repo,
			httpUpstream: upstream,
			cfg:          &config.Config{},
		}
		res, err := testSvc.ProbeOpenAIMultimodalSupport(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, OpenAIMultimodalProbeStatusSupported, res.Status)
		require.NotNil(t, res.Supported)
		require.True(t, *res.Supported)
		require.Len(t, upstream.reqs, 2)
		require.Equal(t, "https://chat-only.example.com/v1/responses", upstream.reqs[0].URL.String())
		require.Equal(t, "https://chat-only.example.com/v1/chat/completions", upstream.reqs[1].URL.String())
	})

	t.Run("responses_stream_false_to_stream_true_sse_supported", func(t *testing.T) {
		acc := Account{
			ID:          23,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://codex-relay.example.com",
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		sseOK := strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","response":{"id":"resp_sse_1","status":"in_progress","error":null}}`,
			``,
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"OK"}`,
			``,
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"id":"resp_sse_1","status":"completed","error":null}}`,
			``,
			`data: [DONE]`,
		}, "\n")
		upstream := &multimodalProbeCaptureUpstream{
			handler: func(_ *http.Request, body []byte) (*http.Response, error) {
				if strings.Contains(string(body), `"stream":false`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Stream must be set to true","type":"invalid_request_error"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sseOK)),
				}, nil
			},
		}
		testSvc := &AccountTestService{
			accountRepo:  repo,
			httpUpstream: upstream,
			cfg:          &config.Config{},
		}
		res, err := testSvc.ProbeOpenAIMultimodalSupport(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, OpenAIMultimodalProbeStatusSupported, res.Status)
		require.NotNil(t, res.Supported)
		require.True(t, *res.Supported)
		require.Len(t, upstream.reqs, 2)
		require.Equal(t, "https://codex-relay.example.com/v1/responses", upstream.reqs[0].URL.String())
		require.Equal(t, "application/json", upstream.reqs[0].Header.Get("Accept"))
		require.Equal(t, "https://codex-relay.example.com/v1/responses", upstream.reqs[1].URL.String())
		require.Equal(t, "text/event-stream", upstream.reqs[1].Header.Get("Accept"))
		require.Contains(t, upstream.bodies[1], `"stream":true`)
		require.Contains(t, upstream.bodies[1], `"instructions":"Reply with OK."`)
		require.Contains(t, upstream.bodies[1], `"store":false`)
		require.NotContains(t, upstream.bodies[1], `"max_output_tokens"`)
	})

	t.Run("chat_to_responses_chained_with_instructions_required_and_sse_failed", func(t *testing.T) {
		acc := Account{
			ID:          24,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://chained.example.com",
			},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesSupported: false,
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		sseUnsupported := "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_fail\",\"status\":\"failed\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"This upstream does not support image input\"}}}\n\n"
		upstream := &multimodalProbeCaptureUpstream{
			handler: func(req *http.Request, body []byte) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/v1/chat/completions") {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Model is only supported in v1/responses"}}`)),
					}, nil
				}
				if strings.Contains(string(body), `"stream":false`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Instructions are required"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sseUnsupported)),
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
		require.Len(t, upstream.reqs, 3)
		require.Equal(t, "https://chained.example.com/v1/chat/completions", upstream.reqs[0].URL.String())
		require.Equal(t, "https://chained.example.com/v1/responses", upstream.reqs[1].URL.String())
		require.Equal(t, "https://chained.example.com/v1/responses", upstream.reqs[2].URL.String())
		require.Equal(t, "text/event-stream", upstream.reqs[2].Header.Get("Accept"))
		require.Equal(t, uint32(OpenAISIWCCapabilityMultimodal), redisCache.siwcMap[acc.ID])
	})

	t.Run("model_not_found_404_and_sse_error_inconclusive_preserve_supported", func(t *testing.T) {
		acc := Account{
			ID:          25,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://missing-model.example.com",
			},
			Extra: map[string]any{
				OpenAIMultimodalSupportedExtraKey: true,
			},
		}
		repo := newMultimodalProbeTestAccountRepo(acc)
		upstream := &multimodalProbeCaptureUpstream{
			handler: func(_ *http.Request, _ []byte) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"model_not_found","message":"The model gpt-5.4 does not exist"}}`)),
				}, nil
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
		require.True(t, *res.Supported, "inconclusive error must never overwrite existing supported=true")
		require.Len(t, upstream.reqs, 1, "pure model_not_found must not trigger endpoint fallback")
	})
}
