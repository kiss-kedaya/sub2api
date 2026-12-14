package service

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type stubSIWCRedisGatewayCache struct {
	*schedulerTestGatewayCache
	mu      sync.Mutex
	siwcMap map[int64]uint32
}

func newStubSIWCRedisGatewayCache(bindings map[string]int64) *stubSIWCRedisGatewayCache {
	return &stubSIWCRedisGatewayCache{
		schedulerTestGatewayCache: &schedulerTestGatewayCache{sessionBindings: bindings},
		siwcMap:                   make(map[int64]uint32),
	}
}

func (c *stubSIWCRedisGatewayCache) GetOpenAISIWCUnsupportedCapabilities(_ context.Context, accountID int64) (uint32, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	mask, ok := c.siwcMap[accountID]
	return mask, ok, nil
}

func (c *stubSIWCRedisGatewayCache) SetOpenAISIWCUnsupportedCapabilities(_ context.Context, accountID int64, mask uint32, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.siwcMap[accountID] = mask
	return nil
}

func (c *stubSIWCRedisGatewayCache) DeleteOpenAISIWCUnsupportedCapabilities(_ context.Context, accountID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.siwcMap, accountID)
	return nil
}

func TestIsOpenAISubscriptionSharingUnsupportedCapabilityError_CodexAliases(t *testing.T) {
	codexCases := []string{
		`{"error":{"code":"codex_unsupported_capability","message":"User codex supports text, image, and file input. Remove unsupported content or use an API key instead.","param":"input","type":"invalid_request_error"}}`,
		`{"error":{"code":"codex_unsupported_capability","message":"codex 暂不支持音频或视频输入","type":"invalid_request_error"}}`,
		`{"error":{"code":"codex_unsupported_capability","message":"codex 需要完整工具与消息条目，不能只传 item_reference","type":"invalid_request_error"}}`,
		`{"error":{"code":"codex_unsupported_capability","message":"input[5]: 智能体任务正文缺失，本轮未执行。请提供原始任务文本。","type":"invalid_request_error"}}`,
		`{"response":{"error":{"code":" CODEX_UNSUPPORTED_CAPABILITY ","message":"User codex supports text, image, and file input."}}}`,
		`{"detail":{"code":"codex_unsupported_capability","message":"codex 暂不支持视频输入"}}`,
		`{"code":"codex_unsupported_capability","message":"codex unsupported"}`,
		`{"error":{"code":"unsupported_parameter","message":"max_tool_calls is not supported by the Codex OAuth channel","type":"invalid_request_error"}}`,
	}
	for _, body := range codexCases {
		require.True(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(body)), body)
	}

	// Anti-spoofing and status code guards.
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusInternalServerError, []byte(codexCases[0])))
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`{"error":{"code":"invalid_request_error","message":"codex_unsupported_capability echoed in prompt"}}`)))
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`{"error":{"code":"unsupported_parameter","message":"temperature is not supported for this model"}}`)))
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`codex_unsupported_capability`)))

	// 424 codex_search_incomplete alias.
	require.True(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, []byte(`{"error":{"code":"codex_search_incomplete","message":"Codex search incomplete","type":"upstream_error"}}`)))
	require.False(t, isOpenAISIWCSearchIncompleteError(http.StatusBadRequest, []byte(`{"error":{"code":"codex_search_incomplete"}}`)))

	// Stream provider code & financial error classification for codex_* aliases.
	require.True(t, isOpenAIStreamNonClientProviderCode("codex_unsupported_capability"))
	require.True(t, isOpenAIStreamNonClientProviderCode("codex_search_incomplete"))
	require.True(t, isOpenAIStreamNonClientProviderCode("codex_usage_limit_exceeded"))
	require.True(t, IsUpstreamFinancialError(http.StatusBadGateway, []byte(`{"error":{"code":"codex_usage_limit_exceeded","message":"The ChatGPT user has reached their codex usage limit"}}`)))
}

func TestExtractOpenAISIWCRequiredCapabilities(t *testing.T) {
	// Standard text, image, file, function, custom, web_search, reasoning must return 0.
	standardBodies := []string{
		`{"model":"gpt-6.3-astra","input":"hello"}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"data:image/png;base64,AA=="},{"type":"input_file","filename":"a.pdf"}]}],"tools":[{"type":"function","name":"f"},{"type":"custom","name":"c"},{"type":"web_search"}]}`,
		`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}},{"type":"file","file":{"file_id":"f1"}}]}],"tools":[{"type":"function","function":{"name":"f"}}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"reasoning","summary":[{"type":"summary_text","text":"ok"}]},{"type":"function_call","name":"f","arguments":"{}"},{"type":"function_call_output","call_id":"1","output":"ok"}]}`,
	}
	for _, body := range standardBodies {
		require.Equal(t, OpenAISIWCCapabilityMask(0), ExtractOpenAISIWCRequiredCapabilities([]byte(body)), body)
	}

	// Unsupported input parts & items.
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"text","text":"listen"},{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_video","video_url":"https://example.com/a.mp4"}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"agent_message","content":"run"}]}`)))
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","modalities":["text","audio"],"messages":[{"role":"user","content":"hi"}]}`)))

	// Hosted tools outside SIWC allowlist.
	require.Equal(t, OpenAISIWCCapabilityHostedTools, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.2-astra","input":"hi","tools":[{"type":"tool_search"}]}`)))
	require.Equal(t, OpenAISIWCCapabilityHostedTools, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.2-astra","input":"hi","tools":[{"type":"code_interpreter"}]}`)))

	// item_reference & max_tool_calls.
	require.Equal(t, OpenAISIWCCapabilityItemReference, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"item_reference","id":"rs_123"}]}`)))
	require.Equal(t, OpenAISIWCCapabilityMaxToolCalls, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":"hi","max_tool_calls":4}`)))
}

func TestOpenAISIWCCapabilityAutoDetectRoutingStickySwitchAndToggle(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	groupID := int64(109)
	const sessionHash = "siwc-auto-detect-session"
	const cacheKey = "openai:" + sessionHash

	accCodex := Account{
		ID:          101,
		Name:        "codex-prio-1",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	accAPIKey := Account{
		ID:          202,
		Name:        "apikey-prio-50",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    50,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}

	accountRepo := schedulerTestOpenAIAccountRepo{
		accounts: []Account{accCodex, accAPIKey},
	}
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			openAIAdvancedSchedulerSettingKey:           "false",
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	settingSvc := &SettingService{settingRepo: settingRepo}
	rateLimitSvc := &RateLimitService{settingService: settingSvc}
	cache := newStubSIWCRedisGatewayCache(map[string]int64{
		cacheKey: accCodex.ID,
	})

	svc := &OpenAIGatewayService{
		accountRepo:      accountRepo,
		cache:            cache,
		rateLimitService: rateLimitSvc,
	}

	audioBody := []byte(`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`)
	codex400Body := []byte(`{"error":{"code":"codex_unsupported_capability","message":"User codex supports text, image, and file input. Remove unsupported content or use an API key instead.","param":"input","type":"invalid_request_error"}}`)

	// 1. Account 101 rejects audio input with codex_unsupported_capability:
	//    handleOpenAIAccountUpstreamError must NOT disable the account, and MUST
	//    record the auto-detected capability restriction.
	audioCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), audioBody)
	disabled := svc.handleOpenAIAccountUpstreamError(audioCtx, &accCodex, http.StatusBadRequest, http.Header{}, codex400Body, "gpt-6.3-astra")
	require.False(t, disabled)
	require.Equal(t, uint32(OpenAISIWCCapabilityUnsupportedInput), cache.siwcMap[accCodex.ID])

	// 2. Plain text requests STILL hit sticky Account 101 (no collateral damage).
	textCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","input":"plain text"}`))
	selText, _, err := svc.SelectAccountWithScheduler(textCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accCodex.ID, selText.Account.ID)

	// 3. Matching audio request with sticky pinned to Account 101 automatically
	//    bypasses Account 101, routes to Account 202, AND switches sticky session to 202!
	selAudio, _, err := svc.SelectAccountWithScheduler(audioCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accAPIKey.ID, selAudio.Account.ID)
	require.Equal(t, accAPIKey.ID, cache.sessionBindings[cacheKey], "sticky session must automatically switch away from unsupported account")

	// 4. Even under group profit control, BindStickySessionAfterProfitAdmission
	//    must yield when the previous sticky account is vetoed by auto-detected SIWC capability.
	cache.sessionBindings[cacheKey] = accCodex.ID
	profitAudioCtx := context.WithValue(audioCtx, openAIProfitControlGateCtxKey{}, &openAIProfitControlGate{
		groupID:   groupID,
		platform:  PlatformOpenAI,
		threshold: 0.5,
	})
	require.NoError(t, svc.BindStickySessionAfterProfitAdmission(profitAudioCtx, &groupID, sessionHash, accAPIKey.ID))
	require.Equal(t, accAPIKey.ID, cache.sessionBindings[cacheKey])

	// 5. Turning off the auto-detect switch restores legacy direct sticky routing.
	settingRepo.values[SettingKeyOpenAICapabilityAutoDetectEnabled] = "false"
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	cache.sessionBindings[cacheKey] = accCodex.ID
	selToggleOff, _, err := svc.SelectAccountWithScheduler(audioCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accCodex.ID, selToggleOff.Account.ID)

	// 6. Re-enable auto-detect; if ALL accounts in the group are marked unsupported
	//    (e.g. a Codex-only group), Pass 2 fails open instead of returning 503.
	settingRepo.values[SettingKeyOpenAICapabilityAutoDetectEnabled] = "true"
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	svc.RecordOpenAISIWCUnsupportedCapability(audioCtx, &accAPIKey, http.StatusBadRequest, codex400Body)
	selFailOpen, _, err := svc.SelectAccountWithScheduler(audioCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selFailOpen)
	require.NotNil(t, selFailOpen.Account)

	// 7. Auto-heal: once Account 101 succeeds on an audio request, its unsupported
	//    marker is cleared locally and in Redis so it re-enters normal routing.
	svc.ObserveOpenAISIWCCapabilitySuccess(audioCtx, &accCodex)
	_, stillInRedis := cache.siwcMap[accCodex.ID]
	require.False(t, stillInRedis)
	selHealed, _, err := svc.SelectAccountWithScheduler(audioCtx, &groupID, "", "fresh-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accCodex.ID, selHealed.Account.ID)

	// 8. Cross-replica Redis propagation: a fresh replica with empty in-process cache
	//    learns Account 202's restriction from shared Redis cache and avoids it.
	replicaB := &OpenAIGatewayService{
		accountRepo:      accountRepo,
		cache:            cache,
		rateLimitService: rateLimitSvc,
	}
	cache.sessionBindings["openai:replica-b-session"] = accAPIKey.ID
	selReplicaB, _, err := replicaB.SelectAccountWithScheduler(audioCtx, &groupID, "", "replica-b-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accCodex.ID, selReplicaB.Account.ID)
	require.Equal(t, accCodex.ID, cache.sessionBindings["openai:replica-b-session"])
}
