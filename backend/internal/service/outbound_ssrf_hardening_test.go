package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type captureHTTPUpstream struct {
	hits     atomic.Int64
	lastReq  *http.Request
	response func(req *http.Request) (*http.Response, error)
}

func (c *captureHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	c.hits.Add(1)
	c.lastReq = req
	if c.response != nil {
		return c.response(req)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{}`)),
	}, nil
}

func (c *captureHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return c.Do(req, proxyURL, accountID, accountConcurrency)
}

func TestAntigravityForwardUpstream_ValidatesBaseURL_BoundsBody_AndGuardsSelfOperated(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("rejects_disallowed_or_insecure_base_url_before_dial", func(t *testing.T) {
		up := &captureHTTPUpstream{}
		cfg := &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:           true,
					UpstreamHosts:     []string{"api.allowed.example"},
					AllowPrivateHosts: false,
					AllowInsecureHTTP: false,
				},
			},
		}
		svc := &AntigravityGatewayService{
			settingService: NewSettingService(nil, cfg),
			httpUpstream:   up,
		}
		acc := &Account{
			ID:       101,
			Name:     "ag-bad-url",
			Platform: PlatformAntigravity,
			Type:     AccountTypeUpstream,
			Credentials: map[string]any{
				"base_url": "http://127.0.0.1:8080",
				"api_key":  "test-key-must-not-leak",
			},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

		_, err := svc.ForwardUpstream(context.Background(), c, acc, body)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid base_url")
		require.Zero(t, up.hits.Load(), "invalid base_url must not call httpUpstream")
	})

	t.Run("enforces_bounded_non_stream_response_body", func(t *testing.T) {
		oversized := strings.Repeat("x", 128)
		up := &captureHTTPUpstream{
			response: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(oversized)),
				}, nil
			},
		}
		cfg := &config.Config{
			Gateway: config.GatewayConfig{
				UpstreamResponseReadMaxBytes: 64,
			},
		}
		svc := &AntigravityGatewayService{
			settingService: NewSettingService(nil, cfg),
			httpUpstream:   up,
		}
		subID := int64(77)
		acc := &Account{
			ID:        102,
			Name:      "ag-oversized",
			Platform:  PlatformAntigravity,
			Type:      AccountTypeUpstream,
			SubsiteID: &subID,
			Credentials: map[string]any{
				"base_url": "https://relay.example.com",
				"api_key":  "test-key-must-not-leak",
			},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

		res, err := svc.ForwardUpstream(context.Background(), c, acc, body)
		require.Nil(t, res)
		require.ErrorIs(t, err, ErrUpstreamResponseBodyTooLarge)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Contains(t, rec.Body.String(), "Upstream response too large")
		require.NotNil(t, up.lastReq)
		require.True(t, HTTPUpstreamPublicHostsOnly(up.lastReq.Context()), "self-operated Antigravity account must enforce PublicHostsOnly")
		require.True(t, HTTPUpstreamRedirectsDisabled(up.lastReq.Context()), "self-operated Antigravity account must disable redirects")
	})

	t.Run("main_site_account_does_not_force_public_only_marker", func(t *testing.T) {
		up := &captureHTTPUpstream{
			response: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","usage":{"input_tokens":1,"output_tokens":1}}`)),
				}, nil
			},
		}
		svc := &AntigravityGatewayService{
			settingService: NewSettingService(nil, &config.Config{
				Security: config.SecurityConfig{
					URLAllowlist: config.URLAllowlistConfig{AllowInsecureHTTP: true, AllowPrivateHosts: true},
				},
			}),
			httpUpstream: up,
		}
		acc := &Account{
			ID:       103,
			Name:     "ag-main",
			Platform: PlatformAntigravity,
			Type:     AccountTypeUpstream,
			Credentials: map[string]any{
				"base_url": "http://203.0.113.10:18080",
				"api_key":  "test-key-must-not-leak",
			},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

		res, err := svc.ForwardUpstream(context.Background(), c, acc, body)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, up.lastReq)
		require.False(t, HTTPUpstreamPublicHostsOnly(up.lastReq.Context()))
	})
}

func TestGatewayBedrock_RejectsInjectedRegion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	up := &captureHTTPUpstream{}
	svc := &GatewayService{httpUpstream: up}
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	modelID := "us.anthropic.claude-sonnet-4-5-20250929-v1:0"

	// Direct request builders reject injected regions.
	signer := &BedrockSigner{region: "us-east-1"}
	req, err := svc.buildUpstreamRequestBedrock(context.Background(), body, modelID, "us-east-1@127.0.0.1#", false, signer)
	require.Nil(t, req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid aws_region")

	req, err = svc.buildUpstreamRequestBedrockAPIKey(context.Background(), body, modelID, "127.0.0.1:8080/?", false, "test-key-must-not-leak")
	require.Nil(t, req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid aws_region")

	// End-to-end forwardBedrock rejects injected aws_region before dialing upstream (both SigV4 and API key modes).
	for _, acc := range []*Account{
		{
			ID:       201,
			Platform: PlatformAnthropic,
			Type:     AccountTypeBedrock,
			Credentials: map[string]any{
				"aws_access_key_id":     "test-akid",
				"aws_secret_access_key": "test-secret",
				"aws_region":            "us-east-1@127.0.0.1#",
			},
		},
		{
			ID:       202,
			Platform: PlatformAnthropic,
			Type:     AccountTypeBedrock,
			Credentials: map[string]any{
				"auth_mode":  "apikey",
				"api_key":    "test-key-must-not-leak",
				"aws_region": "127.0.0.1:8080/?",
			},
		},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
		res, fwdErr := svc.forwardBedrock(context.Background(), c, acc, &ParsedRequest{Model: "claude-sonnet-4-5", Stream: false, Body: NewRequestBodyRef(body)}, time.Now())
		require.Nil(t, res)
		require.Error(t, fwdErr)
		require.Contains(t, fwdErr.Error(), "invalid aws_region")
	}
	require.Zero(t, up.hits.Load(), "injected aws_region must never reach httpUpstream")
}

type noopOutboundAccountRepo struct {
	AccountRepository
}

func (n *noopOutboundAccountRepo) UpdateExtra(_ context.Context, _ int64, _ map[string]any) error {
	return nil
}

func TestCNProbesAndAccountTest_ForcePublicHostsOnlyAndRedirectsDisabled(t *testing.T) {
	t.Run("cn_balance_probe_sets_public_only_and_no_redirects", func(t *testing.T) {
		up := &captureHTTPUpstream{
			response: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"12.50"}]}`)),
				}, nil
			},
		}
		svc := NewCNProviderBalanceService(&noopOutboundAccountRepo{}, nil, up, &config.Config{})
		acc := &Account{
			ID:       301,
			Platform: PlatformDeepseek,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key": "test-key-must-not-leak",
			},
		}
		res, err := svc.QueryBalanceForAccount(context.Background(), acc)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, up.lastReq)
		require.True(t, HTTPUpstreamPublicHostsOnly(up.lastReq.Context()))
		require.True(t, HTTPUpstreamRedirectsDisabled(up.lastReq.Context()))
	})

	t.Run("cn_quota_probe_sets_public_only_and_no_redirects", func(t *testing.T) {
		up := &captureHTTPUpstream{
			response: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"usage":{"limit":"100","used":"10","remaining":"90"}}`)),
				}, nil
			},
		}
		svc := NewCNProviderQuotaService(&noopOutboundAccountRepo{}, nil, up, &config.Config{})
		acc := &Account{
			ID:       302,
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "test-key-must-not-leak",
				"account_mode": AccountModeCoding,
				"base_url":     "https://api.kimi.com/coding",
			},
		}
		res, err := svc.QueryUsageForAccount(context.Background(), acc)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, up.lastReq)
		require.True(t, HTTPUpstreamPublicHostsOnly(up.lastReq.Context()))
		require.True(t, HTTPUpstreamRedirectsDisabled(up.lastReq.Context()))
	})

	t.Run("account_test_guard_forces_no_redirects_and_public_only_for_subsite_and_default", func(t *testing.T) {
		prev := accountTestAllowPrivateTargets.Swap(false)
		t.Cleanup(func() { accountTestAllowPrivateTargets.Store(prev) })

		svc := &AccountTestService{}
		subID := int64(9)
		subAcc := &Account{ID: 401, SubsiteID: &subID}
		mainAcc := &Account{ID: 402}

		ctxSub := svc.guardTestOutboundContext(context.Background(), subAcc)
		require.True(t, HTTPUpstreamPublicHostsOnly(ctxSub))
		require.True(t, HTTPUpstreamRedirectsDisabled(ctxSub))

		ctxMain := svc.guardTestOutboundContext(context.Background(), mainAcc)
		require.True(t, HTTPUpstreamPublicHostsOnly(ctxMain))
		require.True(t, HTTPUpstreamRedirectsDisabled(ctxMain))

		// Even if private targets are explicitly enabled for a test fixture, subsite accounts remain public-only.
		accountTestAllowPrivateTargets.Store(true)
		ctxSubRelaxed := svc.guardTestOutboundContext(context.Background(), subAcc)
		require.True(t, HTTPUpstreamPublicHostsOnly(ctxSubRelaxed), "subsite account must stay PublicHostsOnly even when test private toggle is true")
		require.True(t, HTTPUpstreamRedirectsDisabled(ctxSubRelaxed))

		ctxMainRelaxed := svc.guardTestOutboundContext(context.Background(), mainAcc)
		require.False(t, HTTPUpstreamPublicHostsOnly(ctxMainRelaxed))
		require.True(t, HTTPUpstreamRedirectsDisabled(ctxMainRelaxed))
	})

	t.Run("cn_probes_preserve_allowlisted_main_site_private_while_guarding_subsite", func(t *testing.T) {
		allowPrivateCfg := &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{
					Enabled:           true,
					UpstreamHosts:     []string{"127.0.0.1"},
					AllowPrivateHosts: true,
				},
			},
		}
		up := &captureHTTPUpstream{
			response: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"5.00"}]}`)),
				}, nil
			},
		}
		balSvc := NewCNProviderBalanceService(&noopOutboundAccountRepo{}, nil, up, allowPrivateCfg)
		mainAcc := &Account{
			ID:       303,
			Platform: PlatformDeepseek,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-must-not-leak",
				"base_url": "https://127.0.0.1:18080",
			},
		}
		_, err := balSvc.QueryBalanceForAccount(context.Background(), mainAcc)
		require.NoError(t, err)
		require.NotNil(t, up.lastReq)
		require.False(t, HTTPUpstreamPublicHostsOnly(up.lastReq.Context()), "main-site allowlisted private host stays reachable")
		require.True(t, HTTPUpstreamRedirectsDisabled(up.lastReq.Context()))

		subID := int64(12)
		subAcc := *mainAcc
		subAcc.ID = 304
		subAcc.SubsiteID = &subID
		_, err = balSvc.QueryBalanceForAccount(context.Background(), &subAcc)
		require.NoError(t, err)
		require.True(t, HTTPUpstreamPublicHostsOnly(up.lastReq.Context()), "subsite account must stay PublicHostsOnly")
		require.True(t, HTTPUpstreamRedirectsDisabled(up.lastReq.Context()))
	})
}

type captureWSClientDialer struct {
	lastCtx context.Context
}

func (c *captureWSClientDialer) Dial(ctx context.Context, _ string, _ http.Header, _ string) (openAIWSClientConn, int, http.Header, error) {
	c.lastCtx = ctx
	return nil, http.StatusBadGateway, nil, io.EOF
}

func TestSelfOperatedAccountOutboundGuard_CoversCodexModelsTicketAndGrokWS(t *testing.T) {
	subID := int64(88)
	subAcc := &Account{
		ID:          501,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 1,
		SubsiteID:   &subID,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://relay.example.com",
		},
	}

	t.Run("fetchOpenAIModelsUpstream_guards_self_operated_apikey", func(t *testing.T) {
		up := &captureHTTPUpstream{
			response: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"gpt-5"}]}`)),
				}, nil
			},
		}
		svc := &OpenAIGatewayService{httpUpstream: up}
		_, err := svc.fetchOpenAIModelsUpstream(context.Background(), openAIModelsRequest{
			url:                "https://relay.example.com/v1/models",
			headers:            http.Header{"Authorization": []string{"Bearer test-key-must-not-leak"}},
			accountID:          subAcc.ID,
			credentialAccount:  subAcc,
			accountConcurrency: 1,
			useAPIKeyUpstream:  true,
			selfOperated:       true,
		}, "")
		require.NoError(t, err)
		require.NotNil(t, up.lastReq)
		require.True(t, HTTPUpstreamPublicHostsOnly(up.lastReq.Context()))
		require.True(t, HTTPUpstreamRedirectsDisabled(up.lastReq.Context()))
	})

	t.Run("fireOpenAICodexTicketProbe_guards_self_operated", func(t *testing.T) {
		up := &captureHTTPUpstream{}
		svc := &OpenAIGatewayService{httpUpstream: up}
		_, _, err := svc.fireOpenAICodexTicketProbe(context.Background(), subAcc, "test-key-must-not-leak", "gpt-5.1", "", time.Second)
		require.NoError(t, err)
		require.NotNil(t, up.lastReq)
		require.True(t, HTTPUpstreamPublicHostsOnly(up.lastReq.Context()))
		require.True(t, HTTPUpstreamRedirectsDisabled(up.lastReq.Context()))
	})

	t.Run("grok_realtime_ws_dial_and_probe_guard_self_operated", func(t *testing.T) {
		wsCap := &captureWSClientDialer{}
		svc := &OpenAIGatewayService{
			cfg:                       &config.Config{},
			openaiWSPassthroughDialer: wsCap,
		}
		svc.openaiWSPassthroughDialerOnce.Do(func() {})
		grokSub := &Account{
			ID:        502,
			Platform:  PlatformGrok,
			Type:      AccountTypeAPIKey,
			SubsiteID: &subID,
			Credentials: map[string]any{
				"api_key":  "test-key-must-not-leak",
				"base_url": "https://api.x.ai",
			},
		}
		_, _ = svc.OpenGrokRealtime(context.Background(), grokSub, "test-key-must-not-leak", "grok-voice-latest")
		require.NotNil(t, wsCap.lastCtx)
		require.True(t, HTTPUpstreamPublicHostsOnly(wsCap.lastCtx))
		require.True(t, HTTPUpstreamRedirectsDisabled(wsCap.lastCtx))

		wsCap.lastCtx = nil
		_ = svc.ProbeGrokRealtime(context.Background(), grokSub, "test-key-must-not-leak", "grok-voice-latest")
		require.NotNil(t, wsCap.lastCtx)
		require.True(t, HTTPUpstreamPublicHostsOnly(wsCap.lastCtx))
		require.True(t, HTTPUpstreamRedirectsDisabled(wsCap.lastCtx))
	})
}
