package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexClientMetadataOriginatorSync(t *testing.T) {
	t.Cleanup(func() {
		SetCodexIdentityEnforcementEnabled(true)
	})

	t.Run("account identity map and raw sync existing originator and never invent absent one", func(t *testing.T) {
		SetCodexIdentityEnforcementEnabled(true)
		oauthAccount := &Account{
			ID:          11,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Credentials: map[string]any{"chatgpt_account_id": "chatgpt-acc-11"},
		}

		// With existing client_metadata.originator -> rewritten to codex_cli_rs.
		bodyWithOrig := []byte(`{"model":"gpt-6.3-astra","client_metadata":{"originator":"codex_chatgpt_desktop","session_id":"sess-1","x-codex-turn-metadata":"{\"originator\":\"codex_vscode\",\"session_id\":\"sess-1\"}"}}`)
		out, changed, err := applyCodexAccountIdentityClientMetadataRaw(bodyWithOrig, oauthAccount, 77, openai.CodexDefaultOriginator)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, openai.CodexDefaultOriginator, gjson.GetBytes(out, "client_metadata.originator").String())

		var embedded map[string]any
		require.NoError(t, json.Unmarshal([]byte(gjson.GetBytes(out, "client_metadata.x-codex-turn-metadata").String()), &embedded))
		require.Equal(t, openai.CodexDefaultOriginator, embedded["originator"])

		// Map variant mirrors raw variant.
		reqMap := map[string]any{
			"model": "gpt-6.3-astra",
			"client_metadata": map[string]any{
				"originator": "codex_vscode",
				"session_id": "sess-1",
			},
		}
		require.True(t, applyCodexAccountIdentityClientMetadataMap(reqMap, oauthAccount, 77, "codex-tui"))
		cmMap, ok := reqMap["client_metadata"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "codex-tui", cmMap["originator"])

		// Without client_metadata.originator -> MUST NOT add originator field.
		bodyNoOrig := []byte(`{"model":"gpt-6.3-astra","client_metadata":{"session_id":"sess-1"}}`)
		outNoOrig, changed, err := applyCodexAccountIdentityClientMetadataRaw(bodyNoOrig, oauthAccount, 77, openai.CodexDefaultOriginator)
		require.NoError(t, err)
		require.True(t, changed) // session_id still scoped
		require.False(t, gjson.GetBytes(outNoOrig, "client_metadata.originator").Exists())
	})

	t.Run("OAuth account without namespace still syncs existing client_metadata.originator", func(t *testing.T) {
		SetCodexIdentityEnforcementEnabled(true)
		noNamespaceOAuth := &Account{
			ID:       12,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
		}
		require.Empty(t, codexAccountIdentityNamespace(noNamespaceOAuth))

		body := []byte(`{"model":"gpt-6.3-astra","client_metadata":{"originator":"Codex Desktop","session_id":"sess-1"}}`)
		out, changed, err := applyCodexAccountIdentityClientMetadataRaw(body, noNamespaceOAuth, 77, openai.CodexDefaultOriginator)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, openai.CodexDefaultOriginator, gjson.GetBytes(out, "client_metadata.originator").String())
		require.Equal(t, "sess-1", gjson.GetBytes(out, "client_metadata.session_id").String())

		// Absent originator with empty namespace stays completely untouched.
		bodyAbsent := []byte(`{"model":"gpt-6.3-astra","client_metadata":{"session_id":"sess-1"}}`)
		outAbsent, changed, err := applyCodexAccountIdentityClientMetadataRaw(bodyAbsent, noNamespaceOAuth, 77, openai.CodexDefaultOriginator)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, bodyAbsent, outAbsent)
	})

	t.Run("non-Codex API key account leaves client_metadata.originator untouched", func(t *testing.T) {
		apiKeyAcc := &Account{
			ID:       15,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
		}
		svc := &OpenAIGatewayService{}
		require.Empty(t, svc.resolveCodexOutboundOriginatorForRequest(apiKeyAcc, http.Header{"User-Agent": []string{"codex_vscode/0.179.0"}}))

		body := []byte(`{"model":"gpt-6.3-astra","client_metadata":{"originator":"codex_vscode"}}`)
		out, changed, err := applyCodexAccountIdentityClientMetadataRaw(body, apiKeyAcc, 77)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, "codex_vscode", gjson.GetBytes(out, "client_metadata.originator").String())
	})

	t.Run("fingerprint convergence map and raw sync originator across device/session/full modes", func(t *testing.T) {
		SetCodexIdentityEnforcementEnabled(true)
		seed := "22222222-2222-4222-8222-222222222222"
		for _, mode := range []codexFingerprintMode{codexFingerprintDevice, codexFingerprintSession, codexFingerprintFull} {
			acc := &Account{
				ID:       21,
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					codexFingerprintModeExtraKey: string(mode),
					codexFingerprintSeedExtraKey: seed,
					"custom_user_agent":          "codex-tui/0.178.0 (Ubuntu 22.4.0; x86_64) xterm-256color",
				},
			}
			svc := &OpenAIGatewayService{}
			ids := svc.resolveCodexFingerprintIDsForRequest(acc, http.Header{
				"User-Agent": []string{"codex_vscode/0.179.0"},
				"session-id": []string{"sess-abc"},
			})
			require.NotNil(t, ids, mode)
			require.Equal(t, "codex-tui", ids.originator, mode)

			body := []byte(`{"model":"gpt-6.3-astra","client_metadata":{"originator":"codex_vscode","session_id":"sess-abc"}}`)
			out, changed, err := applyCodexFingerprintClientMetadataRaw(body, ids)
			require.NoError(t, err)
			require.True(t, changed)
			require.Equal(t, "codex-tui", gjson.GetBytes(out, "client_metadata.originator").String(), mode)

			// Absent originator must not be invented.
			bodyNoOrig := []byte(`{"model":"gpt-6.3-astra","client_metadata":{"session_id":"sess-abc"}}`)
			outNoOrig, changed, err := applyCodexFingerprintClientMetadataRaw(bodyNoOrig, ids)
			require.NoError(t, err)
			require.True(t, changed)
			require.False(t, gjson.GetBytes(outNoOrig, "client_metadata.originator").Exists(), mode)
		}
	})

	t.Run("enforcement disabled pairs client UA for outbound originator", func(t *testing.T) {
		SetCodexIdentityEnforcementEnabled(false)
		acc := &Account{ID: 22, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		svc := &OpenAIGatewayService{}
		got := svc.resolveCodexOutboundOriginatorForRequest(acc, http.Header{
			"User-Agent": []string{"codex_vscode/0.179.0 (Mac OS X 15.0; arm64) vscode"},
		})
		require.Equal(t, "codex_vscode", got)

		// With ForceCodexCLI=true even while enforcement is disabled, falls back to canonical originator.
		svcForce := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{ForceCodexCLI: true}}}
		require.Equal(t, openai.CodexDefaultOriginator, svcForce.resolveCodexOutboundOriginatorForRequest(acc, http.Header{
			"User-Agent": []string{"codex_vscode/0.179.0"},
		}))
	})
}

func TestOpenAIReasoningEffortUltraPolicy(t *testing.T) {
	t.Run("normalization and rank strictly between max and persistent", func(t *testing.T) {
		require.Equal(t, "ultra", NormalizeMaxReasoningEffort("ultra"))
		require.Equal(t, "ultra", NormalizeMaxReasoningEffort(" ULTRA "))

		ordered := []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
		prev := 0
		for _, effort := range ordered {
			rank, ok := reasoningEffortRank(effort)
			require.True(t, ok, effort)
			require.Greater(t, rank, prev, "rank(%s) must exceed previous", effort)
			prev = rank
		}

		// OpenAI & Composite accept ultra; Anthropic rejects ultra.
		val, err := normalizeMaxReasoningEffortForPlatform(PlatformOpenAI, "ultra")
		require.NoError(t, err)
		require.Equal(t, "ultra", val)

		val, err = normalizeMaxReasoningEffortForPlatform(PlatformComposite, "ultra")
		require.NoError(t, err)
		require.Equal(t, "ultra", val)

		_, err = normalizeMaxReasoningEffortForPlatform(PlatformAnthropic, "ultra")
		require.Error(t, err)
	})

	t.Run("ceiling downgrade and deny enforce ultra properly", func(t *testing.T) {
		bodyUltra := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"ultra"},"input":"hi"}`)

		// Cap at max -> downgrades ultra to max.
		out, changed, err := ApplyReasoningEffortPolicy(bodyUltra, "max", nil, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "max", gjson.GetBytes(out, "reasoning.effort").String())

		// Cap at high with deny -> rejects ultra instead of bypassing.
		_, _, err = ApplyReasoningEffortPolicy(bodyUltra, "high", nil, ReasoningEffortOverLimitDeny)
		require.Error(t, err)
		var overErr *ReasoningEffortOverLimitError
		require.ErrorAs(t, err, &overErr)
		require.Equal(t, "ultra", overErr.Requested)
		require.Equal(t, "high", overErr.Max)

		// Cap at ultra allows max and ultra, but downgrades persistent.
		bodyMax := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"max"},"input":"hi"}`)
		outMax, changed, err := ApplyReasoningEffortPolicy(bodyMax, "ultra", nil, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, "max", gjson.GetBytes(outMax, "reasoning.effort").String())

		outUltra, changed, err := ApplyReasoningEffortPolicy(bodyUltra, "ultra", nil, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, "ultra", gjson.GetBytes(outUltra, "reasoning.effort").String())

		bodyPersistent := []byte(`{"model":"gpt-6.3-astra","reasoning":{"experimental":{"persistent":true}},"input":"hi"}`)
		outPers, changed, err := ApplyReasoningEffortPolicy(bodyPersistent, "ultra", nil, ReasoningEffortOverLimitDowngrade)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "ultra", gjson.GetBytes(outPers, "reasoning.effort").String())
		require.False(t, gjson.GetBytes(outPers, "reasoning.experimental.persistent").Exists())
	})
}

func TestOpenAICapacityAndStrongSessionUpstreamErrors(t *testing.T) {
	t.Run("selected model is at capacity matches non-400 capacity statuses", func(t *testing.T) {
		body := []byte(`{"error":{"message":"Selected model is at capacity. Please try again later.","type":"server_error"}}`)
		for _, status := range []int{
			http.StatusBadRequest,
			http.StatusTooManyRequests,
			http.StatusInternalServerError,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			529,
		} {
			require.True(t, isOpenAITransientProcessingError(status, "", body), "status=%d", status)
		}
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
			require.False(t, isOpenAITransientProcessingError(status, "", body), "status=%d", status)
		}
	})

	t.Run("policy_capacity_unavailable recognized as capacity shed and sanitized for client", func(t *testing.T) {
		payload := []byte(`{"type":"response.failed","response":{"error":{"code":"policy_capacity_unavailable","message":"Model policy capacity unavailable","retry_after":300}}}`)
		require.True(t, isOpenAIUpstreamCapacityShedEvent(payload))
		require.True(t, isOpenAITransientProcessingError(http.StatusTooManyRequests, "", payload))
		require.True(t, openAIStreamFailedEventShouldFailover(payload, "Model policy capacity unavailable"))
		require.False(t, openAIStreamDataStartsClientOutput(string(payload), "error"))

		sanitized, changed := sanitizeOpenAICapacityShedErrorCodeForClient(payload)
		require.True(t, changed)
		require.Equal(t, openAICapacityShedRetryableClientCode, gjson.GetBytes(sanitized, "response.error.code").String())
		require.False(t, gjson.GetBytes(sanitized, "response.error.retry_after").Exists())
	})

	t.Run("daybreak_red_strong_session_required triggers failover and 403 cooldown on HTTP and stream", func(t *testing.T) {
		httpBody := []byte(`{"error":{"type":"invalid_request_error","code":"daybreak_red_strong_session_required","message":"Please sign in again to verify your session."}}`)
		streamBody := []byte(`{"type":"response.failed","response":{"error":{"type":"invalid_request_error","code":"daybreak_red_strong_session_required","message":"Please sign in again to verify your session."}}}`)

		require.True(t, IsOpenAIStrongSessionRequiredError(httpBody))
		require.True(t, IsOpenAIStrongSessionRequiredError(streamBody))
		require.False(t, IsOpenAIStrongSessionRequiredError([]byte(`{"error":{"code":"invalid_request_error","message":"daybreak_red_strong_session_required in prompt"}}`)))

		svc := &OpenAIGatewayService{}
		acc := &Account{ID: 88, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		require.True(t, svc.shouldFailoverOpenAIUpstreamResponse(acc, http.StatusForbidden, "", httpBody))
		require.True(t, svc.shouldFailoverOpenAIUpstreamResponse(acc, http.StatusBadRequest, "", httpBody))

		fe := newOpenAIUpstreamFailoverError(http.StatusForbidden, nil, httpBody, "", true)
		require.False(t, fe.RetryableOnSameAccount)
		require.False(t, fe.RequestScopedTransient)
		require.Equal(t, OpenAIStrongSessionRequiredReason, fe.Reason)
		require.Equal(t, http.StatusBadGateway, fe.ClientStatusCode)

		// Stream classifiers: semantic 403, failover enabled, no same-account retry, error frame buffered.
		require.Equal(t, http.StatusForbidden, openAIStreamFailedEventSemanticStatus(streamBody, ""))
		require.True(t, openAIStream403AccountFailure(streamBody, ""))
		require.True(t, openAIStreamFailedEventShouldFailover(streamBody, ""))
		require.True(t, openAIStreamErrorEventShouldFailover(streamBody, ""))
		require.False(t, openAIStreamDataStartsClientOutput(string(streamBody), "error"))
		require.False(t, openAIStreamFailedEventRetryableOnSameAccount(acc, streamBody, ""))

		// Cooldown side effect routes even wrapped non-403 through 403 cooldown.
		repo := &strongSessionAccountRepoStub{}
		counter := &strongSession403CounterStub{nextCount: 1}
		rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
		rl.SetOpenAI403CounterCache(counter)
		gw := &OpenAIGatewayService{rateLimitService: rl}
		require.True(t, gw.handleOpenAIAccountUpstreamError(context.Background(), acc, http.StatusBadRequest, nil, httpBody, "gpt-6.3-astra"))
		require.Equal(t, 1, counter.increments)
		require.Equal(t, 1, repo.tempUnschedCalls)
		require.Equal(t, 0, repo.setErrorCalls)
		require.Contains(t, repo.lastTempReason, "OpenAI 403 temporary cooldown")
		require.Contains(t, repo.lastTempReason, "Please sign in again to verify your session.")
	})
}

type strongSessionAccountRepoStub struct {
	AccountRepository
	tempUnschedCalls int
	setErrorCalls    int
	lastTempReason   string
	lastErrorMsg     string
}

func (r *strongSessionAccountRepoStub) SetTempUnschedulable(_ context.Context, _ int64, _ time.Time, reason string) error {
	r.tempUnschedCalls++
	r.lastTempReason = reason
	return nil
}

func (r *strongSessionAccountRepoStub) SetError(_ context.Context, _ int64, errorMsg string) error {
	r.setErrorCalls++
	r.lastErrorMsg = errorMsg
	return nil
}

type strongSession403CounterStub struct {
	nextCount  int64
	increments int
}

func (c *strongSession403CounterStub) IncrementOpenAI403Count(_ context.Context, _ int64, _ int) (int64, error) {
	c.increments++
	return c.nextCount, nil
}

func (c *strongSession403CounterStub) ResetOpenAI403Count(_ context.Context, _ int64) error {
	return nil
}

func TestOpenAIUnsupportedAudioInputHardeningAndUnicodeEscapeNormalize(t *testing.T) {
	t.Run("audio client errors and prompt echoes are excluded while anchored zh prefixes match", func(t *testing.T) {
		excluded := []string{
			`{"error":{"code":"audio_too_large","message":"The combined audio input is too large.","type":"invalid_request_error"}}`,
			`{"error":{"code":"audio_too_short","message":"Audio input is not supported because it is too short","type":"invalid_request_error"}}`,
			`{"error":{"code":"invalid_audio_data","message":"Audio input is not supported: invalid_audio_data","type":"invalid_request_error"}}`,
			`{"error":{"code":"missing_audio_sample_rate","message":"Audio input is not supported: missing_audio_sample_rate","type":"invalid_request_error"}}`,
			`{"error":{"message":"Audio input is not supported with audio output enabled","type":"invalid_request_error"}}`,
			`{"error":{"message":"Audio input is not supported for this audio format","type":"invalid_request_error"}}`,
			`{"error":{"message":"参数校验失败：用户内容包含不支持音频输入","type":"invalid_request_error"}}`,
		}
		for _, body := range excluded {
			require.False(t, IsOpenAIUnsupportedAudioInputError(http.StatusBadRequest, []byte(body)), body)
		}

		matched := []string{
			`{"error":{"message":"当前模型不支持音频输入","type":"invalid_request_error"}}`,
			`{"error":{"message":"该模型不支持音频输入，请切换模型","type":"invalid_request_error"}}`,
			`{"error":{"message":"当前渠道不支持音频输入","type":"invalid_request_error"}}`,
			`{"error":{"message":"不支持音频输入","type":"invalid_request_error"}}`,
		}
		for _, body := range matched {
			require.True(t, IsOpenAIUnsupportedAudioInputError(http.StatusBadRequest, []byte(body)), body)
		}
	})

	t.Run("unicode escaped input_audio and audio_url bypass fast path and normalize", func(t *testing.T) {
		in := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"\u0069nput_audio","\u0069nput_audio":{"data":"UklGRg==","format":"wav"}}]}]}`)
		out, changed, err := normalizeOpenAIResponsesInputAudioParts(in)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "data:audio/wav;base64,UklGRg==", gjson.GetBytes(out, "input.0.content.0.audio_url").String())

		inURL := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"\u0061udio_url","\u0061udio_url":{"url":"data:audio/ogg;base64,T2dnUw=="}}]}]}`)
		outURL, changed, err := normalizeOpenAIResponsesInputAudioParts(inURL)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "input_audio", gjson.GetBytes(outURL, "input.0.content.0.type").String())
		require.Equal(t, "data:audio/ogg;base64,T2dnUw==", gjson.GetBytes(outURL, "input.0.content.0.audio_url").String())
	})
}

func TestCodexGroupModelsETagCacheZeroOverheadAndInvalidation(t *testing.T) {
	svc := &OpenAIGatewayService{}
	groupA := &Group{
		ID:       10,
		Platform: PlatformOpenAI,
		ModelAllowlist: GroupModelAllowlist{
			Enabled: true,
			Models:  []string{"gpt-6.3-astra"},
		},
	}
	groupASubsiteRestricted := &Group{
		ID:                    10,
		Platform:              PlatformOpenAI,
		ModelAllowlist:        groupA.ModelAllowlist,
		SubsiteDisabledModels: []string{"gpt-6.3-astra"},
	}
	groupB := &Group{
		ID:       20,
		Platform: PlatformOpenAI,
	}

	require.Empty(t, svc.CachedGroupCodexModelsETag(groupA))
	svc.RememberGroupCodexModelsETag(groupA, `"etag-group-10"`)
	svc.RememberGroupCodexModelsETag(groupB, `"etag-group-20"`)

	require.Equal(t, `"etag-group-10"`, svc.CachedGroupCodexModelsETag(groupA))
	require.Empty(t, svc.CachedGroupCodexModelsETag(groupASubsiteRestricted), "different subsite filter must not reuse main-site ETag")
	require.Equal(t, `"etag-group-20"`, svc.CachedGroupCodexModelsETag(groupB))

	// Invalidating group 10 leaves group 20 intact.
	gid := int64(10)
	svc.InvalidateAvailableModelsCache(&gid)
	require.Empty(t, svc.CachedGroupCodexModelsETag(groupA))
	require.Equal(t, `"etag-group-20"`, svc.CachedGroupCodexModelsETag(groupB))

	// Global invalidation clears all entries.
	svc.InvalidateAvailableModelsCache(nil)
	require.Empty(t, svc.CachedGroupCodexModelsETag(groupB))
}

func TestOpenAIFirstOutputTimeoutSupportsUltra(t *testing.T) {
	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIFirstOutputTimeoutSeconds:           45,
				OpenAIHighEffortFirstOutputTimeoutSeconds: 180,
			},
		},
	}
	require.Equal(t, 45*time.Second, svc.openAIFirstOutputTimeout("medium"))
	require.Equal(t, 180*time.Second, svc.openAIFirstOutputTimeout("high"))
	require.Equal(t, 180*time.Second, svc.openAIFirstOutputTimeout("xhigh"))
	require.Equal(t, 180*time.Second, svc.openAIFirstOutputTimeout("max"))
	require.Equal(t, 180*time.Second, svc.openAIFirstOutputTimeout("ultra"))
	require.Equal(t, 180*time.Second, svc.openAIFirstOutputTimeout(" ULTRA "))
	require.Equal(t, 180*time.Second, svc.openAIFirstOutputTimeout("persistent"))
}

func TestCodexTurnMetadataHeaderOriginatorSync(t *testing.T) {
	t.Cleanup(func() {
		SetCodexIdentityEnforcementEnabled(true)
	})
	SetCodexIdentityEnforcementEnabled(true)

	t.Run("applyCodexAccountIdentityHeaders syncs x-codex-turn-metadata.originator with and without namespace", func(t *testing.T) {
		oauthAcc := &Account{
			ID:          21,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Credentials: map[string]any{"chatgpt_account_id": "chatgpt-acc-21"},
		}
		h := http.Header{}
		h.Set("x-codex-turn-metadata", `{"originator":"codex_chatgpt_desktop","session_id":"sess-1","sandbox":"danger-full-access"}`)
		applyCodexAccountIdentityHeaders(h, oauthAcc, 10, openai.CodexDefaultOriginator)

		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(h.Get("x-codex-turn-metadata")), &parsed))
		require.Equal(t, openai.CodexDefaultOriginator, parsed["originator"])
		require.Equal(t, "danger-full-access", parsed["sandbox"])

		// Without embedded originator, must not invent one.
		hNoOrig := http.Header{}
		hNoOrig.Set("x-codex-turn-metadata", `{"session_id":"sess-1"}`)
		applyCodexAccountIdentityHeaders(hNoOrig, oauthAcc, 10, openai.CodexDefaultOriginator)
		parsed = nil
		require.NoError(t, json.Unmarshal([]byte(hNoOrig.Get("x-codex-turn-metadata")), &parsed))
		_, exists := parsed["originator"]
		require.False(t, exists)

		// OAuth account without namespace still syncs when originator is given.
		noNS := &Account{ID: 22, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		hNoNS := http.Header{}
		hNoNS.Set("x-codex-turn-metadata", `{"originator":"codex_vscode","turn_id":"t-1"}`)
		applyCodexAccountIdentityHeaders(hNoNS, noNS, 10, openai.CodexDefaultOriginator)
		parsed = nil
		require.NoError(t, json.Unmarshal([]byte(hNoNS.Get("x-codex-turn-metadata")), &parsed))
		require.Equal(t, openai.CodexDefaultOriginator, parsed["originator"])
	})

	t.Run("applyCodexFingerprintHeaders and enforceCodexIdentityHeadersWithUA keep header turn-metadata originator consistent", func(t *testing.T) {
		seed := "33333333-3333-4333-8333-333333333333"
		gwSvc := &OpenAIGatewayService{}
		for _, mode := range []codexFingerprintMode{codexFingerprintDevice, codexFingerprintSession} {
			acc := &Account{
				ID:       33,
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Extra: map[string]any{
					codexFingerprintModeExtraKey: string(mode),
					codexFingerprintSeedExtraKey: seed,
				},
			}
			ids := gwSvc.resolveCodexFingerprintIDsForRequest(acc, http.Header{})
			require.NotNil(t, ids)
			require.Equal(t, openai.CodexDefaultOriginator, ids.originator)

			h := http.Header{}
			h.Set("x-codex-turn-metadata", `{"originator":"codex_chatgpt_desktop","sandbox":"read-only"}`)
			applyCodexFingerprintHeaders(h, ids)

			var parsed map[string]any
			require.NoError(t, json.Unmarshal([]byte(h.Get("x-codex-turn-metadata")), &parsed))
			require.Equal(t, openai.CodexDefaultOriginator, parsed["originator"])
			require.Equal(t, "read-only", parsed["sandbox"])
		}

		// Final enforcement step also converges handshake header turn-metadata originator.
		hWS := http.Header{}
		hWS.Set("originator", "codex_chatgpt_desktop")
		hWS.Set("user-agent", "codex_chatgpt_desktop/0.178.0")
		hWS.Set("x-codex-turn-metadata", `{"originator":"codex_chatgpt_desktop","turn_id":"t-ws"}`)
		enforceCodexIdentityHeadersWithUA(hWS, "")
		require.Equal(t, openai.CodexDefaultOriginator, hWS.Get("originator"))
		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(hWS.Get("x-codex-turn-metadata")), &parsed))
		require.Equal(t, openai.CodexDefaultOriginator, parsed["originator"])
	})
}

func TestOpenAIOutboundResponseHeadersReconcileETagAndModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeCtx := func(group *Group) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		if group != nil {
			gid := group.ID
			c.Set("api_key", &APIKey{ID: 1, GroupID: &gid, Group: group})
		}
		return c
	}

	filteredGroup := &Group{
		ID:       77,
		Platform: PlatformOpenAI,
		ModelAllowlist: GroupModelAllowlist{
			Enabled: true,
			Models:  []string{"gpt-6.3-astra"},
		},
	}
	subsiteGroup := &Group{
		ID:                    78,
		Platform:              PlatformOpenAI,
		SubsiteDisabledModels: []string{"gpt-5.4"},
	}
	unfilteredGroup := &Group{
		ID:       79,
		Platform: PlatformOpenAI,
	}

	svc := &OpenAIGatewayService{
		responseHeaderFilter: responseheaders.CompileHeaderFilter(config.ResponseHeaderConfig{Enabled: true}),
	}

	// 1. Cache hit overrides raw upstream X-Models-Etag and restores originalModel on Openai-Model.
	svc.RememberGroupCodexModelsETag(filteredGroup, `"local-filtered-etag"`)
	dst := http.Header{
		"X-Models-Etag": []string{`"raw-upstream-etag"`},
		"Openai-Model":  []string{"gpt-6.3-astra-upstream-mapped"},
	}
	svc.reconcileOpenAIOutboundResponseHeaders(dst, makeCtx(filteredGroup), "gpt-6.3-astra", "gpt-6.3-astra-upstream-mapped")
	require.Equal(t, `"local-filtered-etag"`, dst.Get("X-Models-Etag"))
	require.Equal(t, "gpt-6.3-astra", dst.Get("Openai-Model"))

	// 2. Cache miss with local allowlist / subsite filtering strips raw upstream X-Models-Etag.
	svc.InvalidateAvailableModelsCache(nil)
	for _, grp := range []*Group{filteredGroup, subsiteGroup} {
		dstMiss := http.Header{"X-Models-Etag": []string{`"raw-upstream-etag"`}}
		svc.reconcileOpenAIOutboundResponseHeaders(dstMiss, makeCtx(grp), "gpt-6.3-astra", "gpt-6.3-astra")
		require.Empty(t, dstMiss.Get("X-Models-Etag"))
	}

	// 3. Cache miss without local filtering keeps upstream X-Models-Etag and preserves unmapped Openai-Model.
	dstPass := http.Header{
		"X-Models-Etag": []string{`"raw-upstream-etag"`},
		"Openai-Model":  []string{"gpt-6.3-astra"},
	}
	svc.reconcileOpenAIOutboundResponseHeaders(dstPass, makeCtx(unfilteredGroup), "gpt-6.3-astra", "gpt-6.3-astra")
	require.Equal(t, `"raw-upstream-etag"`, dstPass.Get("X-Models-Etag"))
	require.Equal(t, "gpt-6.3-astra", dstPass.Get("Openai-Model"))
}

func TestOpenAIStreamingUltraEffortHitsHighFirstOutputTimeout(t *testing.T) {
	require.Equal(t, "ultra", normalizeOpenAIReasoningEffort(" ULTRA "))
	require.Equal(t, "ultra", normalizeOpenAIReasoningEffortForModel("ultra", "gpt-6.3-astra"))

	responsesBody := []byte(`{"model":"gpt-6.3-astra","stream":true,"reasoning":{"effort":"ultra"},"input":"hi"}`)
	extracted := extractOpenAIReasoningEffortFromBody(nil, responsesBody, "gpt-6.3-astra")
	require.NotNil(t, extracted)
	require.Equal(t, "ultra", *extracted)

	chatBody := []byte(`{"model":"gpt-6.3-astra","stream":true,"reasoning_effort":"ultra","messages":[{"role":"user","content":"hi"}]}`)
	extractedChat := extractOpenAIReasoningEffortFromBody(nil, chatBody, "gpt-6.3-astra")
	require.NotNil(t, extractedChat)
	require.Equal(t, "ultra", *extractedChat)

	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				OpenAIFirstOutputTimeoutSeconds:           45,
				OpenAIHighEffortFirstOutputTimeoutSeconds: 180,
			},
		},
	}
	require.Equal(t, 180*time.Second, svc.openAIFirstOutputTimeout(*extracted))
	require.Equal(t, 180*time.Second, svc.openAIFirstOutputTimeout(*extractedChat))
}

func TestAnthropicCompositeUltraMappingClampsToClaudeCatalog(t *testing.T) {
	mappings := []ReasoningEffortMapping{{From: "high", To: "ultra"}}

	// Opus 4.6 supports up to "max" -> "ultra" clamps to "max".
	out46, changed, err := ApplyReasoningEffortPolicy(
		[]byte(`{"model":"claude-opus-4-6","output_config":{"effort":"high"}}`),
		"",
		mappings,
		"",
	)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "max", gjson.GetBytes(out46, "output_config.effort").String())

	// Opus 4.5 supports up to "high" -> "medium" -> "ultra" clamps to "high".
	out45, changed, err := ApplyReasoningEffortPolicy(
		[]byte(`{"model":"claude-opus-4-5","output_config":{"effort":"medium"}}`),
		"",
		[]ReasoningEffortMapping{{From: "medium", To: "ultra"}},
		"",
	)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "high", gjson.GetBytes(out45, "output_config.effort").String())

	// Unknown future Claude model (empty catalog) still never receives "ultra".
	outFuture, changed, err := ApplyReasoningEffortPolicy(
		[]byte(`{"model":"claude-future-9","output_config":{"effort":"high"}}`),
		"",
		mappings,
		"",
	)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "max", gjson.GetBytes(outFuture, "output_config.effort").String())

	// Disabled thinking mapped to "ultra" also clamps via applyAnthropicActiveThinking.
	outDisabled, changed, err := ApplyReasoningEffortPolicy(
		[]byte(`{"model":"claude-opus-4-6","thinking":{"type":"disabled"}}`),
		"",
		[]ReasoningEffortMapping{{From: "disabled", To: "ultra"}},
		"",
	)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "max", gjson.GetBytes(outDisabled, "output_config.effort").String())

	// OpenAI route with the exact same composite mapping keeps "ultra" verbatim.
	outOpenAI, changed, err := ApplyOpenAIReasoningEffortPolicy(
		[]byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"high"},"input":"hi"}`),
		"",
		mappings,
		"",
	)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "ultra", gjson.GetBytes(outOpenAI, "reasoning.effort").String())
}

func build4000EscapedAudioResponsesPayload() []byte {
	const count = 4000
	part := `{"type":"\u0069nput_audio","\u0069nput_audio":{"data":"UklGRgAAAABXQVZFZm10IBAAAAABAAEARKwAAIhYAQACABAAZGF0YQAAAAA=","format":"wav"}}`
	var b bytes.Buffer
	b.Grow(count*(len(part)+1) + 128)
	_, _ = b.WriteString(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[`)
	for i := 0; i < count; i++ {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		_, _ = b.WriteString(part)
	}
	_, _ = b.WriteString(`]}],"stream":true}`)
	return b.Bytes()
}

func TestNormalizeOpenAIResponsesInputAudioParts_Linear4000EscapedParts(t *testing.T) {
	body := build4000EscapedAudioResponsesPayload()

	start := time.Now()
	out, changed, err := normalizeOpenAIResponsesInputAudioParts(body)
	elapsed := time.Since(start)

	require.NoError(t, err)
	require.True(t, changed)
	require.True(t, gjson.ValidBytes(out))
	require.Equal(t, "data:audio/wav;base64,UklGRgAAAABXQVZFZm10IBAAAAABAAEARKwAAIhYAQACABAAZGF0YQAAAAA=", gjson.GetBytes(out, "input.0.content.0.audio_url").String())
	require.False(t, gjson.GetBytes(out, "input.0.content.0.input_audio").Exists())
	require.Equal(t, "data:audio/wav;base64,UklGRgAAAABXQVZFZm10IBAAAAABAAEARKwAAIhYAQACABAAZGF0YQAAAAA=", gjson.GetBytes(out, "input.0.content.1999.audio_url").String())
	require.Equal(t, "data:audio/wav;base64,UklGRgAAAABXQVZFZm10IBAAAAABAAEARKwAAIhYAQACABAAZGF0YQAAAAA=", gjson.GetBytes(out, "input.0.content.3999.audio_url").String())
	require.False(t, gjson.GetBytes(out, "input.0.content.3999.input_audio").Exists())
	require.Less(t, elapsed, 500*time.Millisecond, "single-pass O(N) normalization of 4000 escaped audio parts must stay fast (got %v)", elapsed)
	t.Logf("4000 escaped audio parts (%d bytes) normalized in %v", len(body), elapsed)

	// Output array appearing before content array in the same item must sort spans cleanly.
	reordered := []byte(`{"model":"gpt-6.3-astra","input":[{"output":[{"type":"input_audio","input_audio":{"data":"AAAA","format":"wav"}}],"content":[{"type":"input_audio","input_audio":{"data":"BBBB","format":"mp3"}}]}]}`)
	outReordered, changed, err := normalizeOpenAIResponsesInputAudioParts(reordered)
	require.NoError(t, err)
	require.True(t, changed)
	require.True(t, gjson.ValidBytes(outReordered))
	require.Equal(t, "data:audio/wav;base64,AAAA", gjson.GetBytes(outReordered, "input.0.output.0.audio_url").String())
	require.Equal(t, "data:audio/mpeg;base64,BBBB", gjson.GetBytes(outReordered, "input.0.content.0.audio_url").String())
}

func BenchmarkNormalizeOpenAIResponsesInputAudioParts4000Escaped(b *testing.B) {
	body := build4000EscapedAudioResponsesPayload()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, changed, err := normalizeOpenAIResponsesInputAudioParts(body)
		if err != nil || !changed || len(out) == 0 {
			b.Fatalf("unexpected result: changed=%v err=%v", changed, err)
		}
	}
}
