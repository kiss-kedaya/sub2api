package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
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
	// Standard text, function, custom, web_search, reasoning must return 0.
	standardBodies := []string{
		`{"model":"gpt-6.3-astra","input":"hello"}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"tools":[{"type":"function","name":"f"},{"type":"custom","name":"c"},{"type":"web_search"}]}`,
		`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}],"tools":[{"type":"function","function":{"name":"f"}}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"reasoning","summary":[{"type":"summary_text","text":"ok"}]},{"type":"function_call","name":"f","arguments":"{}"},{"type":"function_call_output","call_id":"1","output":"ok"}]}`,
	}
	for _, body := range standardBodies {
		require.Equal(t, OpenAISIWCCapabilityMask(0), ExtractOpenAISIWCRequiredCapabilities([]byte(body)), body)
	}

	// Multimodal image & file inputs must set OpenAISIWCCapabilityMultimodal only.
	multimodalBodies := []string{
		`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","filename":"a.pdf"}]}]}`,
		`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`,
		`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"f1"}}]}]}`,
	}
	for _, body := range multimodalBodies {
		require.Equal(t, OpenAISIWCCapabilityMultimodal, ExtractOpenAISIWCRequiredCapabilities([]byte(body)), body)
	}

	// Anthropic /v1/messages multimodal extraction must catch image/document blocks
	// without misclassifying Anthropic-only tool_use/thinking blocks.
	require.Equal(t, OpenAISIWCCapabilityMultimodal, ExtractAnthropicOpenAIMultimodalCapabilities([]byte(`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"text","text":"see"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityMultimodal, ExtractAnthropicOpenAIMultimodalCapabilities([]byte(`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"AA=="}}]}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityMask(0), ExtractAnthropicOpenAIMultimodalCapabilities([]byte(`{"model":"gpt-6.3-astra","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"tool_use","id":"t1","name":"f","input":{}}]}]}`)))

	// Audio/video inputs set AudioVideo; non-AV unsupported items set UnsupportedInput.
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"text","text":"listen"},{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_video","video_url":"https://example.com/a.mp4"}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_video_reference","video_id":"vid_1"}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"agent_message","content":"run"}]}`)))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","modalities":["text","audio"],"messages":[{"role":"user","content":"hi"}]}`)))

	// Hosted tools outside SIWC allowlist.
	require.Equal(t, OpenAISIWCCapabilityHostedTools, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.2-astra","input":"hi","tools":[{"type":"tool_search"}]}`)))
	require.Equal(t, OpenAISIWCCapabilityHostedTools, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.2-astra","input":"hi","tools":[{"type":"code_interpreter"}]}`)))

	// item_reference & max_tool_calls.
	require.Equal(t, OpenAISIWCCapabilityItemReference, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"item_reference","id":"rs_123"}]}`)))
	require.Equal(t, OpenAISIWCCapabilityMaxToolCalls, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":"hi","max_tool_calls":4}`)))
}

func TestIsOpenAIUnsupportedMultimodalInputError(t *testing.T) {
	trueCases := []struct {
		status int
		body   string
	}{
		{http.StatusBadRequest, `{"error":{"message":"This model does not support image input.","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"image_url is not supported by this upstream","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Multimodal input is not supported","type":"invalid_request_error"}}`},
		{http.StatusUnprocessableEntity, `{"error":{"message":"model is not multimodal","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"code":"multimodal_not_supported","message":"unsupported"}}`},
		{http.StatusBadRequest, `{"error":{"message":"当前上游不支持图片输入，请切换渠道"}}`},
		{http.StatusBadRequest, `{"error":{"message":"该通道仅支持纯文本输入"}}`},
	}
	for _, tc := range trueCases {
		require.True(t, IsOpenAIUnsupportedMultimodalInputError(tc.status, []byte(tc.body)), tc.body)
	}

	falseCases := []struct {
		status int
		body   string
	}{
		{http.StatusBadRequest, `{"error":{"code":"invalid_image_format","message":"Invalid image format: only png/jpeg supported"}}`},
		{http.StatusBadRequest, `{"error":{"code":"invalid_image_url","message":"Could not download image from URL"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Image too large; exceeds maximum size"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Failed to decode base64 image"}}`},
		{http.StatusInternalServerError, `{"error":{"message":"This model does not support image input."}}`},
		{http.StatusBadRequest, `plain text does not support image input`},
	}
	for _, tc := range falseCases {
		require.False(t, IsOpenAIUnsupportedMultimodalInputError(tc.status, []byte(tc.body)), tc.body)
	}
}

func TestOpenAIMultimodalPassiveDetectStickyEvictionAndModes(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	groupID := int64(209)
	const sessionHash = "mm-sticky-session"
	const cacheKey = "openai:" + sessionHash

	acc1 := Account{
		ID:          301,
		Name:        "text-only-relay",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	acc2 := Account{
		ID:          302,
		Name:        "vision-capable",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    50,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}

	repo := newMultimodalProbeTestAccountRepo(acc1, acc2)
	accountRepo := &multimodalSchedulerTestRepo{
		schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{
			accounts: []Account{acc1, acc2},
		},
		extraRepo: repo,
	}
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			openAIAdvancedSchedulerSettingKey:           "false",
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	rateLimitSvc := &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}}
	cache := newStubSIWCRedisGatewayCache(map[string]int64{
		cacheKey: acc1.ID,
	})
	svc := &OpenAIGatewayService{
		accountRepo:      accountRepo,
		cache:            cache,
		rateLimitService: rateLimitSvc,
	}

	imageBody := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`)
	mm400Body := []byte(`{"error":{"message":"This upstream does not support image input","type":"invalid_request_error"}}`)

	// 1. Passive error marks acc1 multimodal-unsupported without disabling it and persists extra.
	imgCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), imageBody)
	disabled := svc.handleOpenAIAccountUpstreamError(imgCtx, &acc1, http.StatusBadRequest, http.Header{}, mm400Body, "gpt-6.3-astra")
	require.False(t, disabled)
	require.Equal(t, uint32(OpenAISIWCCapabilityMultimodal), cache.siwcMap[acc1.ID])

	// Wait briefly for async extra write (DispatchOrSyncKeyed runs synchronously when pool unstarted).
	persisted, err := repo.GetByID(context.Background(), acc1.ID)
	require.NoError(t, err)
	require.Equal(t, false, persisted.Extra[OpenAIMultimodalSupportedExtraKey])
	require.NotEmpty(t, persisted.Extra[OpenAIMultimodalNextProbeAtExtraKey])

	// 2. Multimodal request with sticky pinned to acc1 evicts sticky and switches to acc2!
	selImg, _, err := svc.SelectAccountWithScheduler(imgCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, acc2.ID, selImg.Account.ID)
	require.Equal(t, acc2.ID, cache.sessionBindings[cacheKey])

	// 3. Plain text request still routes to priority-1 acc1.
	textCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","input":"hello"}`))
	selText, _, err := svc.SelectAccountWithScheduler(textCtx, &groupID, "", "fresh-text", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, acc1.ID, selText.Account.ID)

	// 4. Cold restart with empty cache still vetoes acc1 via persisted extra[openai_multimodal_supported]=false,
	//    and fails open on Pass 2 if ALL accounts have auto-detected unsupported extra.
	coldAcc1 := acc1
	coldAcc1.Extra = map[string]any{OpenAIMultimodalSupportedExtraKey: false}
	coldAcc2 := acc2
	coldAcc2.Extra = map[string]any{OpenAIMultimodalSupportedExtraKey: false}
	coldCache := newStubSIWCRedisGatewayCache(map[string]int64{cacheKey: coldAcc1.ID})
	coldSvc := &OpenAIGatewayService{
		accountRepo:      schedulerTestOpenAIAccountRepo{accounts: []Account{coldAcc1, coldAcc2}},
		cache:            coldCache,
		rateLimitService: rateLimitSvc,
	}
	selColdFailOpen, _, err := coldSvc.SelectAccountWithScheduler(imgCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selColdFailOpen)
	require.NotNil(t, selColdFailOpen.Account)

	// 5. Explicit force_off always vetoes multimodal (even with global auto-detect disabled),
	//    while force_on overrides cached unsupported bit.
	settingRepo.values[SettingKeyOpenAICapabilityAutoDetectEnabled] = "false"
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	forceOffAcc := acc1
	forceOffAcc.Extra = map[string]any{OpenAIMultimodalModeExtraKey: OpenAIMultimodalModeForceOff}
	forceOnAcc := acc2
	forceOnAcc.Extra = map[string]any{OpenAIMultimodalModeExtraKey: OpenAIMultimodalModeForceOn}
	modeCache := newStubSIWCRedisGatewayCache(map[string]int64{cacheKey: forceOffAcc.ID})
	modeCache.siwcMap[forceOnAcc.ID] = uint32(OpenAISIWCCapabilityMultimodal)
	modeSvc := &OpenAIGatewayService{
		accountRepo:      schedulerTestOpenAIAccountRepo{accounts: []Account{forceOffAcc, forceOnAcc}},
		cache:            modeCache,
		rateLimitService: rateLimitSvc,
	}
	selMode, _, err := modeSvc.SelectAccountWithScheduler(imgCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, forceOnAcc.ID, selMode.Account.ID)
	require.Equal(t, forceOnAcc.ID, modeCache.sessionBindings[cacheKey])
}

type multimodalSchedulerTestRepo struct {
	schedulerTestOpenAIAccountRepo
	extraRepo *multimodalProbeTestAccountRepo
}

func (r *multimodalSchedulerTestRepo) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	return r.extraRepo.UpdateExtra(ctx, id, updates)
}

func (r *multimodalSchedulerTestRepo) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]Account, error) {
	return r.ListSchedulableByGroupIDAndPlatform(ctx, groupID, PlatformOpenAI)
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
	require.Equal(t, uint32(OpenAISIWCCapabilityAudioVideo), cache.siwcMap[accCodex.ID])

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

	// 6. Re-enable auto-detect; if ALL accounts in the group freshly confirm
	//    AudioVideo is unsupported (e.g. a Codex-only group), selection fast-fails
	//    with ErrOpenAIAudioVideoUnsupported (mapped to HTTP 400, never 503).
	//    Once openAIAudioVideoFastRejectWindow elapses, Pass 2 fails open so
	//    upgraded upstreams can self-heal.
	settingRepo.values[SettingKeyOpenAICapabilityAutoDetectEnabled] = "true"
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	svc.RecordOpenAISIWCUnsupportedCapability(audioCtx, &accAPIKey, http.StatusBadRequest, codex400Body)
	_, _, err = svc.SelectAccountWithScheduler(audioCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.ErrorIs(t, err, ErrOpenAIAudioVideoUnsupported)

	capCache := svc.getOpenAISIWCCapabilityCache()
	staleAt := time.Now().Add(-openAIAudioVideoFastRejectWindow - time.Second)
	capCache.mu.Lock()
	for _, id := range []int64{accCodex.ID, accAPIKey.ID} {
		e := capCache.entries[id]
		e.audioVideoRecordedAt = staleAt
		capCache.entries[id] = e
	}
	capCache.mu.Unlock()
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

func TestExtractOpenAISIWCRequiredCapabilities_CodexItemsAndAudioVideoFiles(t *testing.T) {
	// Standard Codex CLI session items must NOT be flagged as UnsupportedInput,
	// otherwise normal Codex sessions would clear UnsupportedInput on success.
	codexStandard := `{"model":"gpt-6.3-astra","input":[` +
		`{"type":"compaction_summary","summary":"earlier turn"},` +
		`{"type":"local_shell_call","call_id":"c1","action":{"command":["ls"]}},` +
		`{"type":"local_shell_call_output","call_id":"c1","output":"ok"},` +
		`{"type":"shell_call","call_id":"c2","action":{"command":["pwd"]}},` +
		`{"type":"shell_call_output","call_id":"c2","output":"/work"},` +
		`{"type":"apply_patch_call","call_id":"c3","operation":{"type":"update_file"}},` +
		`{"type":"apply_patch_call_output","call_id":"c3","output":"applied"}` +
		`]}`
	require.Equal(t, OpenAISIWCCapabilityMask(0), ExtractOpenAISIWCRequiredCapabilities([]byte(codexStandard)))

	// Audio/video payloads carried inside input_file/file/image_url, top-level
	// audio params, or object-shaped output/content must classify as AudioVideo.
	audioVideoBodies := []string{
		`{"model":"gpt-6.3-astra","audio":{"voice":"alloy","format":"wav"},"messages":[{"role":"user","content":"hi"}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_data":"data:audio/mpeg;base64,AA=="}]}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","filename":"meeting.mp3","file_data":"AA=="}]}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_url":"https://example.com/clip.mp4?sig=1"}]}]}`,
		`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"file","file":{"mime_type":"audio/wav","file_data":"AA=="}}]}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"function_call_output","call_id":"c1","output":{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"function_call_output","call_id":"c1","output":{"content":[{"type":"input_video","video_url":"https://example.com/a.mov"}]}}]}`,
	}
	for _, body := range audioVideoBodies {
		require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities([]byte(body)), body)
	}

	// Standard PDF/image multimodal inputs must still classify as Multimodal only.
	require.Equal(t, OpenAISIWCCapabilityMultimodal, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","filename":"doc.pdf","file_data":"data:application/pdf;base64,AA=="}]}]}`)))
}

func TestRecordOpenAISIWCUnsupportedCapability_DoesNotPoisonMultimodal(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	cases := []struct {
		name     string
		reqBody  string
		errBody  string
		wantMask OpenAISIWCCapabilityMask
	}{
		{
			name:     "mixed_image_and_audio_input_audio_error",
			reqBody:  `{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="},{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`,
			errBody:  `{"error":{"code":"codex_unsupported_capability","message":"input_audio 缺少有效的 audio_url 或音频数据，无法转发","param":"input","type":"invalid_request_error"}}`,
			wantMask: OpenAISIWCCapabilityAudioVideo,
		},
		{
			name:     "supports_text_image_and_file_input_even_with_multimodal_only_req",
			reqBody:  `{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","filename":"archive.bin"}]}]}`,
			errBody:  `{"error":{"code":"codex_unsupported_capability","message":"User codex supports text, image, and file input. Remove unsupported content or use an API key instead.","param":"input","type":"invalid_request_error"}}`,
			wantMask: OpenAISIWCCapabilityUnsupportedInput,
		},
		{
			name:     "mixed_image_and_zh_audio_video_error",
			reqBody:  `{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="},{"type":"input_video","video_url":"https://example.com/a.mp4"}]}]}`,
			errBody:  `{"error":{"code":"codex_unsupported_capability","message":"codex 暂不支持音频或视频输入","type":"invalid_request_error"}}`,
			wantMask: OpenAISIWCCapabilityAudioVideo,
		},
		{
			name:     "mixed_image_and_agent_message_error",
			reqBody:  `{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]},{"type":"agent_message","content":"run"}]}`,
			errBody:  `{"error":{"code":"codex_unsupported_capability","message":"input[5]: 智能体任务正文缺失，本轮未执行。","type":"invalid_request_error"}}`,
			wantMask: OpenAISIWCCapabilityUnsupportedInput,
		},
		{
			name:     "mixed_image_and_tool_search_error",
			reqBody:  `{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}],"tools":[{"type":"tool_search"}]}`,
			errBody:  `{"error":{"code":"codex_unsupported_capability","message":"尚未完成的 tool_search 不受支持","type":"invalid_request_error"}}`,
			wantMask: OpenAISIWCCapabilityHostedTools,
		},
		{
			name:     "mixed_image_and_bad_request_configuration_update",
			reqBody:  `{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`,
			errBody:  `{"error":{"code":"bad_request","message":"Invalid configuration_update reasoning.effort","type":"invalid_request_error"}}`,
			wantMask: OpenAISIWCCapabilityUnsupportedInput,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acc := Account{
				ID:          int64(400 + i),
				Name:        "codex-relay",
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
			}
			extraRepo := newMultimodalProbeTestAccountRepo(acc)
			accountRepo := &multimodalSchedulerTestRepo{
				schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{acc}},
				extraRepo:                      extraRepo,
			}
			settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
				values: map[string]string{
					SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
				},
			}
			cache := newStubSIWCRedisGatewayCache(nil)
			svc := &OpenAIGatewayService{
				accountRepo:      accountRepo,
				cache:            cache,
				rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
			}

			ctx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(tc.reqBody))
			svc.RecordOpenAISIWCUnsupportedCapability(ctx, &acc, http.StatusBadRequest, []byte(tc.errBody))

			require.Equal(t, uint32(tc.wantMask), cache.siwcMap[acc.ID])
			require.Zero(t, cache.siwcMap[acc.ID]&uint32(OpenAISIWCCapabilityMultimodal), "must not poison Multimodal bit")
			persisted, err := extraRepo.GetByID(context.Background(), acc.ID)
			require.NoError(t, err)
			_, poisoned := persisted.Extra[OpenAIMultimodalSupportedExtraKey]
			require.False(t, poisoned, "must not persist openai_multimodal_supported=false in PG extra")
		})
	}
}

func TestObserveOpenAISIWCCapabilitySuccess_CodexShellDoesNotClearUnsupportedInput(t *testing.T) {
	acc := Account{ID: 501, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive}
	cache := newStubSIWCRedisGatewayCache(nil)
	svc := &OpenAIGatewayService{cache: cache}

	audioCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`))
	svc.RecordOpenAISIWCUnsupportedCapability(audioCtx, &acc, http.StatusBadRequest, []byte(`{"error":{"code":"codex_unsupported_capability","message":"User codex supports text, image, and file input.","type":"invalid_request_error"}}`))
	require.Equal(t, uint32(OpenAISIWCCapabilityAudioVideo), cache.siwcMap[acc.ID])

	// Normal Codex CLI request with local_shell_call/compaction_summary succeeding must not wipe AudioVideo.
	codexTurnCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","input":[{"type":"compaction_summary","summary":"ok"},{"type":"local_shell_call","call_id":"1"},{"type":"local_shell_call_output","call_id":"1","output":"ok"}]}`))
	svc.ObserveOpenAISIWCCapabilitySuccess(codexTurnCtx, &acc)
	require.Equal(t, uint32(OpenAISIWCCapabilityAudioVideo), cache.siwcMap[acc.ID])
}

func TestIsOpenAIAudioOrVideoContentPart_LargeBase64ZeroCopy(t *testing.T) {
	largeB64 := strings.Repeat("A", 2*1024*1024)
	largeImgBody := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,` + largeB64 + `"}]}]}`)
	largeAudioBody := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_data":"data:audio/mpeg;base64,` + largeB64 + `"}]}]}`)
	largeEscapedVideoBody := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_data":"DATA:VIDEO\/MP4;base64,` + largeB64 + `"}]}]}`)
	largeRawB64Body := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_data":"` + largeB64 + `"}]}]}`)

	require.Equal(t, OpenAISIWCCapabilityMultimodal, ExtractOpenAISIWCRequiredCapabilities(largeImgBody))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities(largeAudioBody))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities(largeEscapedVideoBody))
	require.Equal(t, OpenAISIWCCapabilityMultimodal, ExtractOpenAISIWCRequiredCapabilities(largeRawB64Body))

	// Hot-path allocation guard: scanning a 2MB base64 data:image URI must not
	// allocate or copy the base64 payload. Use Benchmark bytes/op with a generous
	// 64KB ceiling rather than AllocsPerRun == 0 so concurrent background
	// goroutines in full-package integration runs cannot cause false positives.
	largeImgPart := gjson.GetBytes(largeImgBody, "input.0.content.0")
	require.True(t, largeImgPart.Exists())
	partBench := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if isOpenAIAudioOrVideoContentPart(largeImgPart) {
				b.Fatal("unexpected audio/video match for PNG image")
			}
		}
	})
	require.Less(t, partBench.AllocedBytesPerOp(), int64(64*1024), "isOpenAIAudioOrVideoContentPart must not copy 2MB base64 data:image")

	br := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if got := ExtractOpenAISIWCRequiredCapabilities(largeImgBody); got != OpenAISIWCCapabilityMultimodal {
				b.Fatalf("unexpected mask: %v", got)
			}
		}
	})
	require.Less(t, br.AllocedBytesPerOp(), int64(64*1024), "ExtractOpenAISIWCRequiredCapabilities must not copy 2MB base64 payload")
}

func TestExtractOpenAISIWCRequiredCapabilities_BoundedNestingDepth(t *testing.T) {
	buildNested := func(levels int) []byte {
		var sb strings.Builder
		_, _ = sb.WriteString(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":`)
		for i := 0; i < levels; i++ {
			_, _ = sb.WriteString(`[{"type":"text","content":`)
		}
		_, _ = sb.WriteString(`[{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]`)
		for i := 0; i < levels; i++ {
			_, _ = sb.WriteString(`}]`)
		}
		_, _ = sb.WriteString(`}]}`)
		return []byte(sb.String())
	}

	// Valid shallow nesting (< maxOpenAISIWCContentNestingDepth) still detects audio.
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities(buildNested(3)))
	// Maliciously deep nesting (>= maxOpenAISIWCContentNestingDepth) stops cleanly without stack overflow.
	require.Equal(t, OpenAISIWCCapabilityMask(0), ExtractOpenAISIWCRequiredCapabilities(buildNested(64)))
}

func TestOpenAIVideoReadUnsupportedToolTypeCapabilityFailover(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	// 1. Classifier matches genuine upstream 400 "Unsupported tool type: video_read"
	//    and route-level "This route does not support video_read." (#1230) variants.
	trueBodies := []string{
		`{"error":{"message":"Unsupported tool type: video_read","type":"invalid_request_error"}}`,
		`{"error":{"message":"Unsupported tool type: 'video_read'","type":"invalid_request_error"}}`,
		`{"error":{"message":"Unsupported tool type: \"video_read\".","type":"invalid_request_error"}}`,
		`{"error":{"code":"unsupported_tool_type","message":"Unsupported tool type: video_read is not enabled on this channel","type":"invalid_request_error"}}`,
		`{"error":{"message":"This route does not support video_read.","type":"invalid_request_error"}}`,
		`{"error":{"message":"This route does not support video_read","type":"invalid_request_error"}}`,
		`{"error":{"message":"This route does not support 'video_read'.","type":"bad_request"}}`,
		`{"error":{"message":"This route does not support \"video_read\".","type":"invalid_request_error"}}`,
	}
	for _, body := range trueBodies {
		require.True(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(body)), body)
	}

	// Anti-spoofing and unrelated tool errors must NOT match.
	falseCases := []struct {
		status int
		body   string
	}{
		{http.StatusInternalServerError, `{"error":{"message":"Unsupported tool type: video_read","type":"invalid_request_error"}}`},
		{http.StatusInternalServerError, `{"error":{"message":"This route does not support video_read.","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Unsupported tool type: bogus_tool","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Unsupported tool type: video_read_v2","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"This route does not support video_read_v2.","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Prompt echoed Unsupported tool type: video_read","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Prompt echoed This route does not support video_read.","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `Unsupported tool type: video_read`},
		{http.StatusBadRequest, `This route does not support video_read.`},
	}
	for _, tc := range falseCases {
		require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(tc.status, []byte(tc.body)), tc.body)
	}

	// 2. Request extraction isolates video_read from HostedTools and separates
	//    server/unspecified execution (VideoRead) from client execution (VideoReadClient).
	videoClientReqBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_text","text":"Reply only with OK."}]}]}`)
	videoServerReqBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"server"}],"input":[{"role":"user","content":[{"type":"input_text","text":"Reply only with OK."}]}]}`)
	videoDefaultReqBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read"}],"input":"hi"}`)
	require.Equal(t, OpenAISIWCCapabilityVideoReadClient, ExtractOpenAISIWCRequiredCapabilities(videoClientReqBody))
	require.Equal(t, OpenAISIWCCapabilityVideoRead, ExtractOpenAISIWCRequiredCapabilities(videoServerReqBody))
	require.Equal(t, OpenAISIWCCapabilityVideoRead, ExtractOpenAISIWCRequiredCapabilities(videoDefaultReqBody))
	mixedClientToolsBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"code_interpreter"},{"type":"video_read","execution":"client"}],"input":"hi"}`)
	require.Equal(t, OpenAISIWCCapabilityHostedTools|OpenAISIWCCapabilityVideoReadClient, ExtractOpenAISIWCRequiredCapabilities(mixedClientToolsBody))
	mixedServerToolsBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"code_interpreter"},{"type":"video_read","execution":"server"}],"input":"hi"}`)
	require.Equal(t, OpenAISIWCCapabilityHostedTools|OpenAISIWCCapabilityVideoRead, ExtractOpenAISIWCRequiredCapabilities(mixedServerToolsBody))
	bothExecToolsBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"server"},{"type":"video_read","execution":"client"}],"input":"hi"}`)
	require.Equal(t, OpenAISIWCCapabilityVideoRead|OpenAISIWCCapabilityVideoReadClient, ExtractOpenAISIWCRequiredCapabilities(bothExecToolsBody))

	// 3. Passive rejection marks only the rejected video_read mode bit (client vs
	//    server) without disabling the account, poisoning HostedTools/Multimodal,
	//    or cross-contaminating the other video_read execution mode.
	groupID := int64(219)
	const sessionHash = "video-read-sticky-session"
	const cacheKey = "openai:" + sessionHash

	accNoVideo := Account{
		ID:          601,
		Name:        "no-video-read",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	accVideoCapable := Account{
		ID:          602,
		Name:        "video-read-capable",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    50,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	extraRepo := newMultimodalProbeTestAccountRepo(accNoVideo, accVideoCapable)
	accountRepo := &multimodalSchedulerTestRepo{
		schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accNoVideo, accVideoCapable}},
		extraRepo:                      extraRepo,
	}
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			openAIAdvancedSchedulerSettingKey:           "false",
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	cache := newStubSIWCRedisGatewayCache(map[string]int64{cacheKey: accNoVideo.ID})
	svc := &OpenAIGatewayService{
		accountRepo:      accountRepo,
		cache:            cache,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}

	videoClientCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), videoClientReqBody)
	videoServerCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), videoServerReqBody)
	errBody := []byte(`{"error":{"message":"Unsupported tool type: video_read","type":"invalid_request_error"}}`)

	require.True(t, svc.shouldFailoverOpenAIUpstreamResponse(&accNoVideo, http.StatusBadRequest, "Unsupported tool type: video_read", errBody))
	disabled := svc.handleOpenAIAccountUpstreamError(videoClientCtx, &accNoVideo, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra")
	require.False(t, disabled)
	require.Equal(t, uint32(OpenAISIWCCapabilityVideoReadClient), cache.siwcMap[accNoVideo.ID])

	// Subsequent client video_read request evicts sticky accNoVideo and picks accVideoCapable.
	selVideo, _, err := svc.SelectAccountWithScheduler(videoClientCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accVideoCapable.ID, selVideo.Account.ID)

	// Server video_read is NOT poisoned by a client video_read rejection (and vice versa).
	selServerAfterClientReject, _, err := svc.SelectAccountWithScheduler(videoServerCtx, &groupID, "", "fresh-server", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accNoVideo.ID, selServerAfterClientReject.Account.ID)

	// Other hosted tools (code_interpreter) and images still route to priority-1 accNoVideo.
	codeInterpCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"code_interpreter"}],"input":"hi"}`))
	selCI, _, err := svc.SelectAccountWithScheduler(codeInterpCtx, &groupID, "", "fresh-ci", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accNoVideo.ID, selCI.Account.ID)

	// An account marked HostedTools-only (e.g. code_interpreter/tool_search rejection)
	// must NOT be vetoed for video_read (server or client).
	accHostedOnly := accNoVideo
	accHostedOnly.ID = 603
	cache.siwcMap[accHostedOnly.ID] = uint32(OpenAISIWCCapabilityHostedTools)
	vetoedClient, _ := svc.openAISIWCCapabilityVetoReason(videoClientCtx, &accHostedOnly)
	require.False(t, vetoedClient, "HostedTools restriction must not veto video_read(client)")
	vetoedServer, _ := svc.openAISIWCCapabilityVetoReason(videoServerCtx, &accHostedOnly)
	require.False(t, vetoedServer, "HostedTools restriction must not veto video_read(server)")

	// Server video_read rejection marks VideoRead ONLY and does NOT veto video_read(client).
	accNoServerVideo := accNoVideo
	accNoServerVideo.ID = 608
	require.False(t, svc.handleOpenAIAccountUpstreamError(videoServerCtx, &accNoServerVideo, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
	require.Equal(t, uint32(OpenAISIWCCapabilityVideoRead), cache.siwcMap[accNoServerVideo.ID])
	vetoedServerOnServerReject, _ := svc.openAISIWCCapabilityVetoReason(videoServerCtx, &accNoServerVideo)
	require.True(t, vetoedServerOnServerReject)
	vetoedClientOnServerReject, _ := svc.openAISIWCCapabilityVetoReason(videoClientCtx, &accNoServerVideo)
	require.False(t, vetoedClientOnServerReject, "server video_read rejection must not veto client video_read")

	// 4. Issue #1230 regression: "This route does not support video_read." triggers the
	//    exact same mode-scoped capability recording and sticky failover.
	accRouteNoVideo := accNoVideo
	accRouteNoVideo.ID = 604
	cacheRoute := newStubSIWCRedisGatewayCache(map[string]int64{cacheKey: accRouteNoVideo.ID})
	svcRoute := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accRouteNoVideo, accVideoCapable}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accRouteNoVideo, accVideoCapable),
		},
		cache:            cacheRoute,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	routeErrBody := []byte(`{"error":{"message":"This route does not support video_read.","type":"invalid_request_error"}}`)
	require.True(t, svcRoute.shouldFailoverOpenAIUpstreamResponse(&accRouteNoVideo, http.StatusBadRequest, "This route does not support video_read.", routeErrBody))
	require.False(t, svcRoute.handleOpenAIAccountUpstreamError(videoServerCtx, &accRouteNoVideo, http.StatusBadRequest, http.Header{}, routeErrBody, "gpt-6.3-astra"))
	require.Equal(t, uint32(OpenAISIWCCapabilityVideoRead), cacheRoute.siwcMap[accRouteNoVideo.ID])
	selRouteVideo, _, err := svcRoute.SelectAccountWithScheduler(videoServerCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accVideoCapable.ID, selRouteVideo.Account.ID)

	// 5. When EVERY account in the group has recently confirmed VideoRead (server) or
	//    VideoReadClient (client) is unsupported, selection fast-fails independently
	//    with ErrOpenAIVideoReadUnsupported without blocking the other mode, then
	//    self-heals once openAIVideoReadFastRejectWindow elapses.
	accNoVideo2 := accNoVideo
	accNoVideo2.ID = 605
	accNoVideo2.Priority = 2
	cacheAllUnsup := newStubSIWCRedisGatewayCache(nil)
	svcAllUnsup := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accNoVideo, accNoVideo2}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accNoVideo, accNoVideo2),
		},
		cache:            cacheAllUnsup,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	require.False(t, svcAllUnsup.handleOpenAIAccountUpstreamError(videoServerCtx, &accNoVideo, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
	require.False(t, svcAllUnsup.handleOpenAIAccountUpstreamError(videoServerCtx, &accNoVideo2, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))

	// Server video_read fast-fails, while client video_read still selects normally!
	_, _, err = svcAllUnsup.SelectAccountWithScheduler(videoServerCtx, &groupID, "", "fast-fail-server", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.ErrorIs(t, err, ErrOpenAIVideoReadUnsupported)
	require.True(t, shouldContinueAlongKeyRoutes(err), "multi-group smart routing must still try next group")

	selClientWhileServerBlocked, _, err := svcAllUnsup.SelectAccountWithScheduler(videoClientCtx, &groupID, "", "client-still-ok", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accNoVideo.ID, selClientWhileServerBlocked.Account.ID)

	// Now confirm client video_read is also unsupported on all accounts -> client fast-fails too.
	require.False(t, svcAllUnsup.handleOpenAIAccountUpstreamError(videoClientCtx, &accNoVideo, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
	require.False(t, svcAllUnsup.handleOpenAIAccountUpstreamError(videoClientCtx, &accNoVideo2, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
	_, _, err = svcAllUnsup.SelectAccountWithScheduler(videoClientCtx, &groupID, "", "fast-fail-client", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.ErrorIs(t, err, ErrOpenAIVideoReadUnsupported)

	// Non-video_read hosted tools still select normally.
	selNonVideo, _, err := svcAllUnsup.SelectAccountWithScheduler(codeInterpCtx, &groupID, "", "fast-fail-ci", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accNoVideo.ID, selNonVideo.Account.ID)

	// Once the fast-reject window expires for client mode, client selection fails open
	// and heals while server mode stays fast-failing until its own window expires.
	capCache := svcAllUnsup.getOpenAISIWCCapabilityCache()
	staleAt := time.Now().Add(-openAIVideoReadFastRejectWindow - time.Second)
	capCache.mu.Lock()
	for _, id := range []int64{accNoVideo.ID, accNoVideo2.ID} {
		e := capCache.entries[id]
		e.videoReadClientRecordedAt = staleAt
		capCache.entries[id] = e
	}
	capCache.mu.Unlock()
	_, _, err = svcAllUnsup.SelectAccountWithScheduler(videoServerCtx, &groupID, "", "server-still-fast-fail", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.ErrorIs(t, err, ErrOpenAIVideoReadUnsupported)

	selReprobe, _, err := svcAllUnsup.SelectAccountWithScheduler(videoClientCtx, &groupID, "", "reprobe-client-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selReprobe)
	svcAllUnsup.ObserveOpenAISIWCCapabilitySuccess(videoClientCtx, selReprobe.Account)
	selHealed, _, err := svcAllUnsup.SelectAccountWithScheduler(videoClientCtx, &groupID, "", "healed-client-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, selReprobe.Account.ID, selHealed.Account.ID)

	// Now expire server window and confirm server self-heals too.
	capCache.mu.Lock()
	for _, id := range []int64{accNoVideo.ID, accNoVideo2.ID} {
		e := capCache.entries[id]
		e.videoReadRecordedAt = staleAt
		capCache.entries[id] = e
	}
	capCache.mu.Unlock()
	selServerReprobe, _, err := svcAllUnsup.SelectAccountWithScheduler(videoServerCtx, &groupID, "", "reprobe-server-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selServerReprobe)
	svcAllUnsup.ObserveOpenAISIWCCapabilitySuccess(videoServerCtx, selServerReprobe.Account)
	selServerHealed, _, err := svcAllUnsup.SelectAccountWithScheduler(videoServerCtx, &groupID, "", "healed-server-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, selServerReprobe.Account.ID, selServerHealed.Account.ID)

	// An account marked HostedTools-only (never confirmed lacking VideoRead) is
	// selected directly on Pass 1 without veto or fast-fail.
	svcHostedOnly := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accHostedOnly}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accHostedOnly),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	svcHostedOnly.getOpenAISIWCCapabilityCache().recordUnsupported(accHostedOnly.ID, OpenAISIWCCapabilityHostedTools, time.Now())
	selHostedFallback, _, err := svcHostedOnly.SelectAccountWithScheduler(videoClientCtx, &groupID, "", "hosted-only", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accHostedOnly.ID, selHostedFallback.Account.ID)

	// When another account in the group is only transiently model-blocked, not
	// every candidate has confirmed video_read is unsupported, so the fast-fail
	// shortcut must not trigger and the existing fail-open behavior stays.
	accVideoPaused := accVideoCapable
	accVideoPaused.ID = 606
	svcMixedPaused := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accNoVideo, accVideoPaused}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accNoVideo, accVideoPaused),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	for range 3 {
		svcMixedPaused.recordOpenAIAccountModelTransientFailure(&accVideoPaused, "gpt-6.3-astra", time.Now())
	}
	require.True(t, svcMixedPaused.isOpenAIAccountModelRuntimeBlocked(&accVideoPaused, "gpt-6.3-astra"))
	require.False(t, svcMixedPaused.handleOpenAIAccountUpstreamError(videoClientCtx, &accNoVideo, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
	selMixedPaused, _, err := svcMixedPaused.SelectAccountWithScheduler(videoClientCtx, &groupID, "", "mixed-paused-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selMixedPaused)
	require.Equal(t, accNoVideo.ID, selMixedPaused.Account.ID)

	// A video_read mask reloaded from Redis has unknown age and must stay stale,
	// so a cold replica still runs the fail-open probe instead of fast-failing.
	cacheReloaded := newStubSIWCRedisGatewayCache(nil)
	cacheReloaded.siwcMap[accNoVideo.ID] = uint32(OpenAISIWCCapabilityVideoRead | OpenAISIWCCapabilityVideoReadClient)
	cacheReloaded.siwcMap[accNoVideo2.ID] = uint32(OpenAISIWCCapabilityVideoRead | OpenAISIWCCapabilityVideoReadClient)
	svcReloaded := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accNoVideo, accNoVideo2}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accNoVideo, accNoVideo2),
		},
		cache:            cacheReloaded,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	selReloaded, _, err := svcReloaded.SelectAccountWithScheduler(videoClientCtx, &groupID, "", "reloaded-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selReloaded)
	require.Equal(t, accNoVideo.ID, selReloaded.Account.ID)

	// An account that cannot serve the requested model is not a video_read
	// candidate; when every model-eligible account has a fresh rejection, the
	// group still fast-fails instead of probing a known rejecter.
	accOtherModel := accVideoCapable
	accOtherModel.ID = 607
	accOtherModel.Credentials = map[string]any{
		"model_mapping": map[string]any{"gpt-only-other": "gpt-only-other"},
	}
	require.False(t, accOtherModel.IsModelSupported("gpt-6.3-astra"))
	svcModelMix := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accNoVideo, accOtherModel}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accNoVideo, accOtherModel),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	require.False(t, svcModelMix.handleOpenAIAccountUpstreamError(videoClientCtx, &accNoVideo, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
	_, _, err = svcModelMix.SelectAccountWithScheduler(videoClientCtx, &groupID, "", "model-mix-session", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.ErrorIs(t, err, ErrOpenAIVideoReadUnsupported)
}

func TestOpenAIUnsupportedAudioInputCapabilityFailover(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	// 1. Classifier matches genuine upstream audio-unsupported errors.
	trueBodies := []string{
		`{"error":{"message":"Audio input is not supported by this model.","type":"invalid_request_error"}}`,
		`{"error":{"message":"Audio input not supported on this route.","type":"invalid_request_error"}}`,
		`{"error":{"message":"This route does not support audio input.","type":"invalid_request_error"}}`,
		`{"error":{"message":"Model gpt-6.3-astra does not support audio input.","type":"bad_request"}}`,
		`{"error":{"code":"audio_input_not_supported","message":"audio disabled","type":"invalid_request_error"}}`,
		`{"error":{"message":"当前渠道不支持音频输入","type":"invalid_request_error"}}`,
	}
	for _, body := range trueBodies {
		require.True(t, IsOpenAIUnsupportedAudioInputError(http.StatusBadRequest, []byte(body)), body)
		require.True(t, isOpenAICapabilityMismatchUpstreamError(http.StatusBadRequest, []byte(body)), body)
	}

	// Client-side audio errors (duration/size/format/missing param) and spoofed prompt echoes MUST NOT match.
	falseCases := []struct {
		status int
		body   string
	}{
		{http.StatusInternalServerError, `{"error":{"message":"Audio input is not supported by this model.","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"The audio input is too long.","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"code":"audio_too_long","message":"Audio input is not supported over 600s","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"code":"missing_required_parameter","message":"Missing required parameter: 'input[0].content[1].audio_url'.","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Unsupported audio format: wma","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Invalid audio payload: failed to decode base64","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `{"error":{"message":"Prompt echoed Audio input is not supported by this model.","type":"invalid_request_error"}}`},
		{http.StatusBadRequest, `Audio input is not supported by this model.`},
	}
	for _, tc := range falseCases {
		require.False(t, IsOpenAIUnsupportedAudioInputError(tc.status, []byte(tc.body)), tc.body)
		require.False(t, isOpenAICapabilityMismatchUpstreamError(tc.status, []byte(tc.body)), tc.body)
	}

	// 2. Failover marks ONLY AudioVideo (never Multimodal or VideoRead) and evicts sticky binding.
	groupID := int64(220)
	const sessionHash = "audio-input-sticky-session"
	const cacheKey = "openai:" + sessionHash

	accNoAudio := Account{
		ID:          611,
		Name:        "no-audio",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	accAudioCapable := Account{
		ID:          612,
		Name:        "audio-capable",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    50,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	extraRepo := newMultimodalProbeTestAccountRepo(accNoAudio, accAudioCapable)
	accountRepo := &multimodalSchedulerTestRepo{
		schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accNoAudio, accAudioCapable}},
		extraRepo:                      extraRepo,
	}
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			openAIAdvancedSchedulerSettingKey:           "false",
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	cache := newStubSIWCRedisGatewayCache(map[string]int64{cacheKey: accNoAudio.ID})
	svc := &OpenAIGatewayService{
		accountRepo:      accountRepo,
		cache:            cache,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}

	audioReqBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="},{"type":"input_audio","audio_url":"data:audio/wav;base64,UklG"}]}]}`)
	audioCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), audioReqBody)
	errBody := []byte(`{"error":{"message":"Audio input is not supported by this model.","type":"invalid_request_error"}}`)

	require.True(t, svc.shouldFailoverOpenAIUpstreamResponse(&accNoAudio, http.StatusBadRequest, "Audio input is not supported by this model.", errBody))
	disabled := svc.handleOpenAIAccountUpstreamError(audioCtx, &accNoAudio, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra")
	require.False(t, disabled)
	require.Equal(t, uint32(OpenAISIWCCapabilityAudioVideo), cache.siwcMap[accNoAudio.ID])

	// Subsequent audio request evicts sticky accNoAudio and routes to accAudioCapable.
	selAudio, _, err := svc.SelectAccountWithScheduler(audioCtx, &groupID, "", sessionHash, "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accAudioCapable.ID, selAudio.Account.ID)

	// Image-only requests MUST still route to priority-1 accNoAudio (Multimodal untouched).
	imgCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`))
	selImg, _, err := svc.SelectAccountWithScheduler(imgCtx, &groupID, "", "fresh-img", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accNoAudio.ID, selImg.Account.ID)
}

func TestOpenAISIWCCapabilityAudioVideoIsolation(t *testing.T) {
	// 1. Verify Redis wire-format bit positions remain stable and AudioVideo is bit 6.
	require.Equal(t, OpenAISIWCCapabilityMask(1<<0), OpenAISIWCCapabilityUnsupportedInput)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<1), OpenAISIWCCapabilityHostedTools)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<2), OpenAISIWCCapabilityItemReference)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<3), OpenAISIWCCapabilityMaxToolCalls)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<4), OpenAISIWCCapabilityMultimodal)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<5), OpenAISIWCCapabilityVideoRead)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<6), OpenAISIWCCapabilityAudioVideo)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<7), OpenAISIWCCapabilityFiles)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<8), OpenAISIWCCapabilityNativeCompaction)
	require.Equal(t, OpenAISIWCCapabilityMask(1<<9), OpenAISIWCCapabilityVideoReadClient)
	require.Equal(t, "video_read_client", OpenAISIWCCapabilityVideoReadClient.String())
	require.Equal(t, "audio_video", OpenAISIWCCapabilityAudioVideo.String())
	require.Equal(t, "unsupported_input,audio_video", (OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityAudioVideo).String())

	// 2. Verify extraction separates AV parts from non-AV item types and does not short-circuit AV.
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"audio_url","audio_url":"https://example.com/a.mp3"}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"video_url","video_url":"https://example.com/a.mp4"}]}]}`)))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"input_video_reference","video_id":"v1"}]}`)))
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"mcp_call","id":"m1","name":"tool"}]}`)))
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, ExtractOpenAISIWCRequiredCapabilities([]byte(`{"model":"gpt-6.3-astra","input":[{"type":"image_generation_call","id":"ig1"}]}`)))

	combinedBody := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"agent_message","content":"run"},{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="},{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`)
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput|OpenAISIWCCapabilityMultimodal|OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities(combinedBody))

	// 3. Verify inferOpenAISIWCUnsupportedCapabilities handles "supports text, image, and file input"
	//    cleanly per reqMask without cross-contaminating AudioVideo, UnsupportedInput, or Multimodal.
	supportsTextImageFileErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"User codex supports text, image, and file input. Remove unsupported content or use an API key instead.","param":"input","type":"invalid_request_error"}}`)
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, inferOpenAISIWCUnsupportedCapabilities(OpenAISIWCCapabilityAudioVideo, supportsTextImageFileErr))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, inferOpenAISIWCUnsupportedCapabilities(OpenAISIWCCapabilityAudioVideo|OpenAISIWCCapabilityMultimodal, supportsTextImageFileErr))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo|OpenAISIWCCapabilityUnsupportedInput, inferOpenAISIWCUnsupportedCapabilities(OpenAISIWCCapabilityAudioVideo|OpenAISIWCCapabilityUnsupportedInput, supportsTextImageFileErr))
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, inferOpenAISIWCUnsupportedCapabilities(OpenAISIWCCapabilityUnsupportedInput, supportsTextImageFileErr))
	require.Equal(t, OpenAISIWCCapabilityUnsupportedInput, inferOpenAISIWCUnsupportedCapabilities(0, supportsTextImageFileErr))

	// 4. Audio/video rejection MUST NOT be accidentally cleared when unrelated
	//    agent_message / mcp_call / image_generation_call / image requests succeed.
	acc := Account{ID: 701, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive}
	cache := newStubSIWCRedisGatewayCache(nil)
	svc := &OpenAIGatewayService{cache: cache}

	audioCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`))
	svc.RecordOpenAISIWCUnsupportedCapability(audioCtx, &acc, http.StatusBadRequest, supportsTextImageFileErr)
	require.Equal(t, uint32(OpenAISIWCCapabilityAudioVideo), cache.siwcMap[acc.ID])

	unrelatedSuccessBodies := []string{
		`{"model":"gpt-6.3-astra","input":[{"type":"agent_message","content":"run"}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"mcp_call","id":"m1","name":"tool"}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"image_generation_call","id":"ig1"}]}`,
		`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`,
	}
	for _, body := range unrelatedSuccessBodies {
		uCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(body))
		vetoed, _ := svc.openAISIWCCapabilityVetoReason(uCtx, &acc)
		require.False(t, vetoed, "AudioVideo-only restriction must not veto unrelated request: %s", body)
		svc.ObserveOpenAISIWCCapabilitySuccess(uCtx, &acc)
		require.Equal(t, uint32(OpenAISIWCCapabilityAudioVideo), cache.siwcMap[acc.ID], "unrelated success must not clear AudioVideo: %s", body)
	}

	// Audio requests ARE still vetoed until an actual audio/video request succeeds.
	vetoedAudio, reason := svc.openAISIWCCapabilityVetoReason(audioCtx, &acc)
	require.True(t, vetoedAudio)
	require.Equal(t, openAISIWCCapabilityVetoReasonName, reason)

	svc.ObserveOpenAISIWCCapabilitySuccess(audioCtx, &acc)
	_, stillCached := cache.siwcMap[acc.ID]
	require.False(t, stillCached, "actual audio/video success must heal AudioVideo bit")

	// 5. Conversely, RecordOpenAISIWCAgentTaskUnavailable marks UnsupportedInput and
	//    is NOT cleared by an unrelated audio/video success.
	svc.RecordOpenAISIWCAgentTaskUnavailable(context.Background(), &acc)
	require.Equal(t, uint32(OpenAISIWCCapabilityUnsupportedInput), cache.siwcMap[acc.ID])
	svc.ObserveOpenAISIWCCapabilitySuccess(audioCtx, &acc)
	require.Equal(t, uint32(OpenAISIWCCapabilityUnsupportedInput), cache.siwcMap[acc.ID])
}

func TestOpenAIVideoReadFastFail_DoesNotFalse400WhenCapableAccountIsTransientlyBlocked(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	groupID := int64(229)
	future := time.Now().Add(5 * time.Minute)
	videoReqBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"client"}],"input":"hi"}`)
	videoCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), videoReqBody)
	errBody := []byte(`{"error":{"message":"Unsupported tool type: video_read","type":"invalid_request_error"}}`)

	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	baseNoVideo := Account{
		ID:          801,
		Name:        "no-video-read",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}

	transientCases := []struct {
		name    string
		mutate  func(*Account)
		want400 bool
	}{
		{
			name: "rate_limited_429_capable_account_blocks_false_400",
			mutate: func(a *Account) {
				a.RateLimitResetAt = &future
			},
			want400: false,
		},
		{
			name: "overloaded_529_capable_account_blocks_false_400",
			mutate: func(a *Account) {
				a.OverloadUntil = &future
			},
			want400: false,
		},
		{
			name: "temp_unschedulable_capable_account_blocks_false_400",
			mutate: func(a *Account) {
				a.TempUnschedulableUntil = &future
			},
			want400: false,
		},
		{
			name: "persistently_disabled_capable_account_still_fast_fails_400",
			mutate: func(a *Account) {
				a.Status = StatusDisabled
			},
			want400: true,
		},
	}

	for _, tc := range transientCases {
		t.Run(tc.name, func(t *testing.T) {
			accCapable := Account{
				ID:          802,
				Name:        "video-capable",
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Priority:    2,
				Concurrency: 10,
				GroupIDs:    []int64{groupID},
			}
			tc.mutate(&accCapable)

			// 1. Direct repo path (no schedulerSnapshot): uses ListModelAvailabilityCandidates.
			svcNoSnap := &OpenAIGatewayService{
				accountRepo: &multimodalSchedulerTestRepo{
					schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{baseNoVideo, accCapable}},
					extraRepo:                      newMultimodalProbeTestAccountRepo(baseNoVideo, accCapable),
				},
				cache:            newStubSIWCRedisGatewayCache(nil),
				rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
			}
			require.False(t, svcNoSnap.handleOpenAIAccountUpstreamError(videoCtx, &baseNoVideo, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
			_, _, err := svcNoSnap.SelectAccountWithScheduler(videoCtx, &groupID, "", "sess-nosnap", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
			if tc.want400 {
				require.ErrorIs(t, err, ErrOpenAIVideoReadUnsupported)
			} else {
				require.NotErrorIs(t, err, ErrOpenAIVideoReadUnsupported, "transiently blocked capable account must not cause false 400")
			}

			// 2. Snapshot path: uses derefConfiguredPoolAccountsReadOnly without dropping transient blocks.
			snapCache := &stubVideoReadSnapshotCache{
				buckets: map[SchedulerBucket][]*Account{
					{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}: {&baseNoVideo, &accCapable},
				},
			}
			snapSvc := NewSchedulerSnapshotService(snapCache, nil, nil, nil, &config.Config{})
			svcSnap := &OpenAIGatewayService{
				schedulerSnapshot: snapSvc,
				cache:             newStubSIWCRedisGatewayCache(nil),
				rateLimitService:  &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
			}
			require.False(t, svcSnap.handleOpenAIAccountUpstreamError(videoCtx, &baseNoVideo, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
			_, _, errSnap := svcSnap.SelectAccountWithScheduler(videoCtx, &groupID, "", "sess-snap", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
			if tc.want400 {
				require.ErrorIs(t, errSnap, ErrOpenAIVideoReadUnsupported)
			} else {
				require.NotErrorIs(t, errSnap, ErrOpenAIVideoReadUnsupported, "snapshot path must keep transiently blocked capable account in configured pool")
			}
		})
	}
}

func TestOpenAIAudioVideoFastFailAndNoCrossGroupFallback(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	groupID := int64(119)
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	acc1 := Account{
		ID:          711,
		Name:        "codex-uf-1",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	acc2 := Account{
		ID:          712,
		Name:        "codex-uf-2",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    2,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	svc := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{acc1, acc2}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(acc1, acc2),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}

	audioBody := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,UklG"}]}]}`)
	audioCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), audioBody)
	errBody := []byte(`{"error":{"code":"codex_unsupported_capability","message":"codex 暂不支持音频或视频输入","type":"invalid_request_error"}}`)

	require.False(t, svc.handleOpenAIAccountUpstreamError(audioCtx, &acc1, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
	require.False(t, svc.handleOpenAIAccountUpstreamError(audioCtx, &acc2, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))

	// All active accounts freshly confirmed AudioVideo unsupported -> immediate fast-fail,
	// and never fall back across groups.
	_, _, err := svc.SelectAccountWithScheduler(audioCtx, &groupID, "", "av-fast-fail", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.ErrorIs(t, err, ErrOpenAIAudioVideoUnsupported)
	require.False(t, shouldContinueAlongKeyRoutes(err), "audio/video fast-fail must never cross-group fallback")

	// Ordinary text and image requests still select normally.
	imgCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","input":[{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`))
	selImg, _, err := svc.SelectAccountWithScheduler(imgCtx, &groupID, "", "av-img-ok", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, acc1.ID, selImg.Account.ID)

	// After openAIAudioVideoFastRejectWindow elapses, selection fails open to allow self-healing.
	capCache := svc.getOpenAISIWCCapabilityCache()
	staleAt := time.Now().Add(-openAIAudioVideoFastRejectWindow - time.Second)
	capCache.mu.Lock()
	for _, id := range []int64{acc1.ID, acc2.ID} {
		e := capCache.entries[id]
		e.audioVideoRecordedAt = staleAt
		capCache.entries[id] = e
	}
	capCache.mu.Unlock()
	selReprobe, _, err := svc.SelectAccountWithScheduler(audioCtx, &groupID, "", "av-reprobe", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.NotNil(t, selReprobe)

	// A transiently rate-limited capable account in the same group must NOT trigger false 400.
	accCapable := Account{
		ID:          713,
		Name:        "capable-busy",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    3,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	future := time.Now().Add(5 * time.Minute)
	accCapable.RateLimitResetAt = &future
	svcMixed := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{acc1, accCapable}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(acc1, accCapable),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	require.False(t, svcMixed.handleOpenAIAccountUpstreamError(audioCtx, &acc1, http.StatusBadRequest, http.Header{}, errBody, "gpt-6.3-astra"))
	_, _, errMixed := svcMixed.SelectAccountWithScheduler(audioCtx, &groupID, "", "av-mixed", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NotErrorIs(t, errMixed, ErrOpenAIAudioVideoUnsupported, "transiently blocked capable account must not trigger false 400")

	// A tool-only rejection on a request that also carried audio (conservative reqMask
	// inheritance) must NOT stamp fresh AudioVideo fast-fail; pure audio must still fail open.
	svcToolOnly := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{acc1}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(acc1),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	toolAndAudioBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"tool_search"}],"input":[{"type":"message","role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,UklG"}]}]}`)
	toolAndAudioCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), toolAndAudioBody)
	toolOnlyErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"tool 'tool_search' is not supported","type":"invalid_request_error"}}`)
	require.False(t, svcToolOnly.handleOpenAIAccountUpstreamError(toolAndAudioCtx, &acc1, http.StatusBadRequest, http.Header{}, toolOnlyErr, "gpt-6.3-astra"))
	selAfterToolErr, _, errToolOnly := svcToolOnly.SelectAccountWithScheduler(audioCtx, &groupID, "", "av-after-tool-err", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, errToolOnly, "tool-only rejection must not fast-fail pure audio requests")
	require.Equal(t, acc1.ID, selAfterToolErr.Account.ID)

	// A model-scoped audio_not_supported rejection (without route-wide Codex/SIWC code)
	// must NOT stamp fresh account-wide fast-fail so an audio-capable model on the same
	// account still fails open and can recover.
	svcModelScoped := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{acc1}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(acc1),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	modelAudioErr := []byte(`{"error":{"code":"audio_not_supported","message":"Audio input is not supported by this model.","type":"invalid_request_error"}}`)
	require.False(t, svcModelScoped.handleOpenAIAccountUpstreamError(audioCtx, &acc1, http.StatusBadRequest, http.Header{}, modelAudioErr, "gpt-5.3-codex"))
	selOtherModel, _, errOtherModel := svcModelScoped.SelectAccountWithScheduler(audioCtx, &groupID, "", "av-other-model", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, errOtherModel, "model-scoped audio_not_supported must not fast-fail another audio-capable model on the same account")
	require.Equal(t, acc1.ID, selOtherModel.Account.ID)
}

type stubVideoReadSnapshotCache struct {
	SchedulerCache
	buckets map[SchedulerBucket][]*Account
}

func (c *stubVideoReadSnapshotCache) GetSnapshot(_ context.Context, bucket SchedulerBucket) ([]*Account, bool, error) {
	accs, ok := c.buckets[bucket]
	return accs, ok, nil
}

func (c *stubVideoReadSnapshotCache) GetAccount(_ context.Context, accountID int64) (*Account, error) {
	for _, accs := range c.buckets {
		for _, acc := range accs {
			if acc != nil && acc.ID == accountID {
				cp := *acc
				return &cp, nil
			}
		}
	}
	return nil, nil
}

func TestExtractOpenAISIWCRequiredCapabilities_VideoToolContinuationItems(t *testing.T) {
	// Continuation items from video_metadata / video_read tool rounds must not be
	// flagged as UnsupportedInput on either the fast scanner or the gjson fallback.
	contBody := []byte(`{"model":"gpt-6.3-astra","input":[` +
		`{"type":"video_metadata_call","id":"vmc_1","call_id":"call_m1","video_id":"clip"},` +
		`{"type":"video_metadata_call_output","call_id":"call_m1","output":"{\"duration_sec\":12}"},` +
		`{"type":"video_read_call","id":"vrc_1","call_id":"call_r1","execution":"client","video_id":"clip"},` +
		`{"type":"video_read_call_output","call_id":"call_r1","execution":"client","output":"Media unavailable"}` +
		`]}`)
	require.Equal(t, OpenAISIWCCapabilityMask(0), ExtractOpenAISIWCRequiredCapabilities(contBody))
	require.Equal(t, OpenAISIWCCapabilityMask(0), extractOpenAISIWCRequiredCapabilitiesGJSON(contBody))

	// A video_read_call_output carrying an image frame still sets Multimodal without UnsupportedInput.
	frameOutputBody := []byte(`{"model":"gpt-6.3-astra","input":[` +
		`{"type":"video_read_call_output","call_id":"call_r2","output":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}` +
		`]}`)
	require.Equal(t, OpenAISIWCCapabilityMultimodal, ExtractOpenAISIWCRequiredCapabilities(frameOutputBody))
	require.Equal(t, OpenAISIWCCapabilityMultimodal, extractOpenAISIWCRequiredCapabilitiesGJSON(frameOutputBody))

	// An account previously marked UnsupportedInput (e.g. agent_message) must NOT
	// veto video tool continuation turns or lose its UnsupportedInput bit when one succeeds.
	acc := Account{ID: 751, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive}
	cache := newStubSIWCRedisGatewayCache(nil)
	svc := &OpenAIGatewayService{cache: cache}
	svc.RecordOpenAISIWCAgentTaskUnavailable(context.Background(), &acc)
	require.Equal(t, uint32(OpenAISIWCCapabilityUnsupportedInput), cache.siwcMap[acc.ID])

	contCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), contBody)
	vetoed, _ := svc.openAISIWCCapabilityVetoReason(contCtx, &acc)
	require.False(t, vetoed)
	svc.ObserveOpenAISIWCCapabilitySuccess(contCtx, &acc)
	require.Equal(t, uint32(OpenAISIWCCapabilityUnsupportedInput), cache.siwcMap[acc.ID])
}

func TestOpenAIFilesCapabilityFreshFastFailAndRecovery(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	groupID := int64(239)
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			openAIAdvancedSchedulerSettingKey:           "false",
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}

	accOAuth := Account{
		ID:          810,
		Name:        "oauth-ineligible-for-files",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	accAPI1 := Account{
		ID:          811,
		Name:        "relay-no-files-1",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    2,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	accAPI2 := Account{
		ID:          812,
		Name:        "relay-no-files-2",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    3,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}

	svc := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accOAuth, accAPI1, accAPI2}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accOAuth, accAPI1, accAPI2),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}

	// Mark every API-key account in the group freshly unsupported for /v1/files.
	// The OAuth account cannot serve /v1/files and must not block fast-fail.
	svc.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accAPI1)
	svc.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accAPI2)

	filesCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityFiles)
	_, _, err := svc.SelectAccountWithSchedulerForCapability(
		filesCtx, &groupID, "", "files-fast-fail", "", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFiles, false, false, false, PlatformOpenAI,
	)
	require.ErrorIs(t, err, ErrOpenAIFilesUnsupported)

	// Video upload pass (OpenAIEndpointCapabilityFilesResponses + Files|VideoRead|AudioVideo)
	// must also fast-fail with ErrOpenAIFilesUnsupported rather than failing open.
	videoFilesCtx := WithOpenAISIWCRequiredCapabilityMask(
		context.Background(),
		OpenAISIWCCapabilityFiles|OpenAISIWCCapabilityVideoRead|OpenAISIWCCapabilityAudioVideo,
	)
	_, _, err = svc.SelectAccountWithSchedulerForCapability(
		videoFilesCtx, &groupID, "", "video-files-fast-fail", "gpt-6.3-astra", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFilesResponses, false, false, false, PlatformOpenAI,
	)
	require.ErrorIs(t, err, ErrOpenAIFilesUnsupported)

	// End-to-end SelectAccountForOpenAIFilesAlongKeyRoutes returns ErrOpenAIFilesUnsupported
	// for both video and non-video uploads once all eligible accounts are freshly marked.
	gid := groupID
	apiKey := &APIKey{
		ID:      101,
		UserID:  1,
		User:    &User{ID: 1, Status: StatusActive},
		GroupID: &gid,
		Group: &Group{
			ID:       groupID,
			Platform: PlatformOpenAI,
			Status:   StatusActive,
			Hydrated: true,
		},
	}
	_, _, _, err = svc.SelectAccountForOpenAIFilesAlongKeyRoutes(context.Background(), apiKey, "files-key-vid", true, nil)
	require.ErrorIs(t, err, ErrOpenAIFilesUnsupported)
	_, _, _, err = svc.SelectAccountForOpenAIFilesAlongKeyRoutes(context.Background(), apiKey, "files-key-doc", false, nil)
	require.ErrorIs(t, err, ErrOpenAIFilesUnsupported)
	require.True(t, shouldContinueAlongKeyRoutes(ErrOpenAIFilesUnsupported), "multi-group smart routing must continue to next group when primary group lacks /v1/files")

	// Multi-group regression: when Group A has every eligible account freshly marked
	// Files unsupported and Group B has a capable API-key account, SelectAccountForOpenAIFilesAlongKeyRoutes
	// must continue past Group A's ErrOpenAIFilesUnsupported fast-fail and select Group B
	// for both video and non-video (PDF/JSONL) uploads.
	groupBID := int64(240)
	groupA := &Group{ID: groupID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
	groupB := &Group{ID: groupBID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
	accGroupB := Account{
		ID:          815,
		Name:        "official-files-group-b",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupBID},
	}
	multiSnap, _ := newSmartRouteCoreSnapshot([]*Group{groupA, groupB}, &accOAuth, &accAPI1, &accAPI2, &accGroupB)
	svcMultiGroup := &OpenAIGatewayService{
		schedulerSnapshot: multiSnap,
		cache:             newStubSIWCRedisGatewayCache(nil),
		rateLimitService:  &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	svcMultiGroup.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accAPI1)
	svcMultiGroup.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accAPI2)

	multiGroupKey := &APIKey{
		ID:            102,
		UserID:        1,
		User:          &User{ID: 1, Status: StatusActive, AllowedGroups: []int64{groupID, groupBID}},
		GroupID:       &gid,
		Group:         groupA,
		RouteGroupIDs: []int64{groupID, groupBID},
	}
	selMultiVid, _, routedVidKey, err := svcMultiGroup.SelectAccountForOpenAIFilesAlongKeyRoutes(context.Background(), multiGroupKey, "files-multi-vid", true, nil)
	require.NoError(t, err)
	require.NotNil(t, selMultiVid)
	require.Equal(t, accGroupB.ID, selMultiVid.Account.ID)
	require.NotNil(t, routedVidKey)
	require.Equal(t, groupBID, *routedVidKey.GroupID)

	selMultiDoc, _, routedDocKey, err := svcMultiGroup.SelectAccountForOpenAIFilesAlongKeyRoutes(context.Background(), multiGroupKey, "files-multi-doc", false, nil)
	require.NoError(t, err)
	require.NotNil(t, selMultiDoc)
	require.Equal(t, accGroupB.ID, selMultiDoc.Account.ID)
	require.NotNil(t, routedDocKey)
	require.Equal(t, groupBID, *routedDocKey.GroupID)

	// When Group B also freshly confirms /v1/files is unsupported, multi-group selection
	// exhausts both groups and returns ErrOpenAIFilesUnsupported.
	svcMultiGroup.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accGroupB)
	_, _, _, err = svcMultiGroup.SelectAccountForOpenAIFilesAlongKeyRoutes(context.Background(), multiGroupKey, "files-multi-all-unsup", false, nil)
	require.ErrorIs(t, err, ErrOpenAIFilesUnsupported)

	// A server video_read /v1/responses call (OpenAIEndpointCapabilityFilesResponses
	// WITHOUT OpenAISIWCCapabilityFiles in reqMask) must NOT trigger ErrOpenAIFilesUnsupported.
	serverVideoCtx := WithOpenAISIWCRequiredCapabilities(context.Background(), []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"server"}],"input":"hi"}`))
	selResp, _, err := svc.SelectAccountWithSchedulerForCapability(
		serverVideoCtx, &groupID, "", "server-video-ok", "gpt-6.3-astra", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFilesResponses, false, false, false, PlatformOpenAI,
	)
	require.NoError(t, err)
	require.Equal(t, accAPI1.ID, selResp.Account.ID)

	// Once openAIFilesFastRejectWindow elapses, selection fails open so upgraded upstreams self-heal.
	capCache := svc.getOpenAISIWCCapabilityCache()
	staleAt := time.Now().Add(-openAIFilesFastRejectWindow - time.Second)
	capCache.mu.Lock()
	for _, id := range []int64{accAPI1.ID, accAPI2.ID} {
		e := capCache.entries[id]
		e.filesRecordedAt = staleAt
		capCache.entries[id] = e
	}
	capCache.mu.Unlock()
	selReprobe, _, err := svc.SelectAccountWithSchedulerForCapability(
		filesCtx, &groupID, "", "files-reprobe", "", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFiles, false, false, false, PlatformOpenAI,
	)
	require.NoError(t, err)
	require.NotNil(t, selReprobe)
	svc.ObserveOpenAIFilesCapabilitySuccess(context.Background(), selReprobe.Account)
	selHealed, _, err := svc.SelectAccountWithSchedulerForCapability(
		filesCtx, &groupID, "", "files-healed", "", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFiles, false, false, false, PlatformOpenAI,
	)
	require.NoError(t, err)
	require.Equal(t, selReprobe.Account.ID, selHealed.Account.ID)

	// A Files mask reloaded from Redis carries no local freshness timestamp -> fails open.
	cacheReloaded := newStubSIWCRedisGatewayCache(nil)
	cacheReloaded.siwcMap[accAPI1.ID] = uint32(OpenAISIWCCapabilityFiles)
	cacheReloaded.siwcMap[accAPI2.ID] = uint32(OpenAISIWCCapabilityFiles)
	svcReloaded := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accAPI1, accAPI2}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accAPI1, accAPI2),
		},
		cache:            cacheReloaded,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	selReloaded, _, err := svcReloaded.SelectAccountWithSchedulerForCapability(
		filesCtx, &groupID, "", "files-reloaded", "", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFiles, false, false, false, PlatformOpenAI,
	)
	require.NoError(t, err)
	require.Equal(t, accAPI1.ID, selReloaded.Account.ID)

	// A transiently rate-limited capable API-key account must NOT cause false ErrOpenAIFilesUnsupported,
	// whereas a persistently disabled account still allows fast-fail.
	future := time.Now().Add(5 * time.Minute)
	accRateLimited := accAPI2
	accRateLimited.ID = 813
	accRateLimited.RateLimitResetAt = &future
	svcTransient := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accAPI1, accRateLimited}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accAPI1, accRateLimited),
		},
		cache:            newStubSIWCRedisGatewayCache(nil),
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	svcTransient.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accAPI1)
	_, _, errTransient := svcTransient.SelectAccountWithSchedulerForCapability(
		filesCtx, &groupID, "", "files-transient", "", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFiles, false, false, false, PlatformOpenAI,
	)
	require.NotErrorIs(t, errTransient, ErrOpenAIFilesUnsupported)

	accDisabled := accAPI2
	accDisabled.ID = 814
	accDisabled.Status = StatusDisabled
	snapCache := &stubVideoReadSnapshotCache{
		buckets: map[SchedulerBucket][]*Account{
			{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}: {&accOAuth, &accAPI1, &accDisabled},
		},
	}
	svcSnap := &OpenAIGatewayService{
		schedulerSnapshot: NewSchedulerSnapshotService(snapCache, nil, nil, nil, &config.Config{}),
		cache:             newStubSIWCRedisGatewayCache(nil),
		rateLimitService:  &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	svcSnap.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accAPI1)
	_, _, errSnap := svcSnap.SelectAccountWithSchedulerForCapability(
		filesCtx, &groupID, "", "files-snap", "", nil,
		OpenAIUpstreamTransportHTTPSSE, OpenAIEndpointCapabilityFiles, false, false, false, PlatformOpenAI,
	)
	require.ErrorIs(t, errSnap, ErrOpenAIFilesUnsupported)
}

func TestOpenAIClientVideoReadCapabilityResilienceAndFailoverTicket570(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	// 1. Broadened video_read classifier accepts relay-wrapped error types,
	//    structured codes, enum validation, and HTTP 422 while rejecting
	//    unrelated tool errors and prompt echoes.
	trueCases := []struct {
		status int
		body   string
	}{
		{http.StatusBadRequest, `{"error":{"type":"upstream_error","code":"unsupported_tool_type","message":"Unsupported tool type: video_read"}}`},
		{http.StatusBadRequest, `{"error":{"type":"api_error","code":"unsupported_tool_type","message":"Tool type 'video_read' is not supported"}}`},
		{http.StatusBadRequest, `{"error":{"type":"new_api_error","message":"[relay] Unsupported tool type 'video_read'"}}`},
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","code":"video_read_not_supported","message":"video_read disabled"}}`},
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","code":"invalid_value","param":"tools[0].type","message":"Invalid value: 'video_read'. Supported values are: 'function'."}}`},
		{http.StatusUnprocessableEntity, `{"error":{"type":"invalid_request_error","code":"unsupported_tool_type","message":"Unsupported tool type: video_read"}}`},
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","message":"Invalid tool type: video_read"}}`},
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","message":"不支持 video_read 工具"}}`},
	}
	for _, tc := range trueCases {
		require.True(t, IsOpenAIUnsupportedVideoReadToolError(tc.status, []byte(tc.body)), tc.body)
		require.True(t, isOpenAICapabilityMismatchUpstreamError(tc.status, []byte(tc.body)), tc.body)
	}

	falseCases := []struct {
		status int
		body   string
	}{
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","code":"unsupported_tool_type","message":"Unsupported tool type: clock"}}`},
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","code":"unsupported_tool_type","message":"Unsupported tool type: computer"}}`},
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","code":"unsupported_tool_type","message":"Unsupported tool type: video_read_v2"}}`},
		{http.StatusBadRequest, `{"error":{"type":"rate_limit_error","message":"Unsupported tool type: video_read"}}`},
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","message":"video_read is not supported on compaction requests"}}`},
		{http.StatusBadRequest, `{"error":{"type":"invalid_request_error","code":"unsupported_tool_type","message":"Prompt echoed Unsupported tool type: video_read"}}`},
	}
	for _, tc := range falseCases {
		require.False(t, IsOpenAIUnsupportedVideoReadToolError(tc.status, []byte(tc.body)), tc.body)
	}

	// 2. Context-scoped matcher handles generic code:"unsupported_tool_type" on
	//    video_read-only requests and server-only relays on VideoReadClient requests,
	//    while never matching when unrelated hosted tools are present.
	genericCodeBody := []byte(`{"error":{"type":"invalid_request_error","code":"unsupported_tool_type","message":"Unsupported tool type"}}`)
	serverOnlyBody := []byte(`{"error":{"type":"upstream_error","message":"expected one server video_read tool and one uploaded video"}}`)
	clientCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityVideoReadClient)
	mixedCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityVideoReadClient|OpenAISIWCCapabilityHostedTools)
	hostedOnlyCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityHostedTools)

	require.False(t, IsOpenAIUnsupportedVideoReadToolError(http.StatusBadRequest, genericCodeBody))
	require.True(t, IsOpenAIUnsupportedVideoReadToolErrorForContext(clientCtx, http.StatusBadRequest, genericCodeBody))
	require.False(t, IsOpenAIUnsupportedVideoReadToolErrorForContext(mixedCtx, http.StatusBadRequest, genericCodeBody))
	require.False(t, IsOpenAIUnsupportedVideoReadToolErrorForContext(hostedOnlyCtx, http.StatusBadRequest, genericCodeBody))
	require.True(t, IsOpenAIUnsupportedVideoReadToolErrorForContext(clientCtx, http.StatusBadRequest, serverOnlyBody))
	require.False(t, IsOpenAIUnsupportedVideoReadToolErrorForContext(hostedOnlyCtx, http.StatusBadRequest, serverOnlyBody))

	// 3. input_video_reference(execution:"client") sets ONLY VideoReadClient (never
	//    AudioVideo) on both fast and GJSON scanners, whereas unspecified/server
	//    input_video_reference keeps AudioVideo.
	clientRefBody := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_text","text":"inspect"},{"type":"input_video_reference","execution":"client","video_id":"clip_1"}]}]}`)
	clientTopRefBody := []byte(`{"model":"gpt-6.3-astra","input":[{"type":"input_video_reference","execution":"client","video_id":"clip_1"}]}`)
	serverRefBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":"file-1"}]}]}`)
	require.Equal(t, OpenAISIWCCapabilityVideoReadClient, ExtractOpenAISIWCRequiredCapabilities(clientRefBody))
	require.Equal(t, OpenAISIWCCapabilityVideoReadClient, extractOpenAISIWCRequiredCapabilitiesGJSON(clientRefBody))
	require.Equal(t, OpenAISIWCCapabilityVideoReadClient, ExtractOpenAISIWCRequiredCapabilities(clientTopRefBody))
	require.Equal(t, OpenAISIWCCapabilityVideoReadClient, extractOpenAISIWCRequiredCapabilitiesGJSON(clientTopRefBody))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, ExtractOpenAISIWCRequiredCapabilities(serverRefBody))
	require.Equal(t, OpenAISIWCCapabilityAudioVideo, extractOpenAISIWCRequiredCapabilitiesGJSON(serverRefBody))

	// 4. handleOpenAIAccountUpstreamError records VideoReadClient for both
	//    IsOpenAIClientVideoReadServerOnlyError and generic unsupported_tool_type,
	//    and passthrough/WS failover predicates honor context-scoped matches.
	groupID := int64(257)
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			openAIAdvancedSchedulerSettingKey:           "false",
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	now := time.Now()
	older := now.Add(-10 * time.Minute)
	accA := Account{
		ID:          951,
		Name:        "client-video-capable-no-audio",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    10,
		Concurrency: 10,
		LastUsedAt:  &now,
		GroupIDs:    []int64{groupID},
	}
	accB := Account{
		ID:          952,
		Name:        "video-read-rejecter",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    10,
		Concurrency: 10,
		LastUsedAt:  &older,
		GroupIDs:    []int64{groupID},
	}
	cache := newStubSIWCRedisGatewayCache(nil)
	svc := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accA, accB}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accA, accB),
		},
		cache:            cache,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}

	require.True(t, svc.shouldFailoverOpenAIUpstreamResponseForContext(clientCtx, &accB, http.StatusBadRequest, "", serverOnlyBody))
	require.True(t, shouldFailoverOpenAIPassthroughResponseForContext(clientCtx, &accB, http.StatusBadRequest, serverOnlyBody))
	require.True(t, shouldFailoverOpenAIPassthroughResponseForContext(clientCtx, &accB, http.StatusBadRequest, genericCodeBody))
	require.True(t, openAIStreamFailedEventShouldFailoverForContext(clientCtx, genericCodeBody, ""))
	require.True(t, openAIStreamErrorEventShouldFailoverForContext(clientCtx, serverOnlyBody, ""))

	disabled := svc.handleOpenAIAccountUpstreamError(clientCtx, &accB, http.StatusBadRequest, http.Header{}, serverOnlyBody, "gpt-6.3-astra")
	require.False(t, disabled)
	require.Equal(t, uint32(OpenAISIWCCapabilityVideoReadClient), cache.siwcMap[accB.ID])

	// Compatibility failover error classifies cleanly (no 502 wrapping, no same-account retry).
	fe := newOpenAIUpstreamFailoverErrorForContext(clientCtx, http.StatusBadRequest, http.Header{}, serverOnlyBody, "", true)
	require.Equal(t, GatewayFailureStageRequestCompatibility, fe.Stage)
	require.Equal(t, OpenAISubscriptionSharingUnsupportedCapabilityReason, fe.Reason)
	require.Equal(t, http.StatusBadRequest, fe.ClientStatusCode)
	require.False(t, fe.RetryableOnSameAccount)

	// 5. Multi-bit narrowing: even when accA lacks AudioVideo (e.g. from an earlier
	//    input_audio turn) and accB has older LastUsedAt, a Turn-3 request carrying
	//    VideoReadClient | AudioVideo narrows onto VideoReadClient and picks accA
	//    instead of failing open onto known VideoReadClient rejecter accB.
	audioErr := []byte(`{"error":{"type":"invalid_request_error","message":"Audio input is not supported by this model."}}`)
	audioCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityAudioVideo)
	require.False(t, svc.handleOpenAIAccountUpstreamError(audioCtx, &accA, http.StatusBadRequest, http.Header{}, audioErr, "gpt-6.3-astra"))

	turn3Ctx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityVideoReadClient|OpenAISIWCCapabilityAudioVideo)
	for i := range 5 {
		sel, _, err := svc.SelectAccountWithScheduler(turn3Ctx, &groupID, "", fmt.Sprintf("turn3-sess-%d", i), "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
		require.NoError(t, err)
		require.Equal(t, accA.ID, sel.Account.ID, "must preserve VideoReadClient veto on accB and select accA")
	}

	// 6. Explicit multimodal force_off must remain enforced during narrowed fallback:
	//    accForceOff has multimodal_mode=force_off (explicit admin policy), accB has a
	//    learned VideoReadClient veto. A VideoReadClient|Multimodal request must NEVER
	//    route to accForceOff during narrowing (or fail-open).
	accForceOff := Account{
		ID:          5703,
		Name:        "acc-force-off",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		LastUsedAt:  &older,
		GroupIDs:    []int64{groupID},
		Extra:       map[string]any{OpenAIMultimodalModeExtraKey: OpenAIMultimodalModeForceOff},
	}
	svcForceOff := &OpenAIGatewayService{
		accountRepo: &multimodalSchedulerTestRepo{
			schedulerTestOpenAIAccountRepo: schedulerTestOpenAIAccountRepo{accounts: []Account{accForceOff, accB}},
			extraRepo:                      newMultimodalProbeTestAccountRepo(accForceOff, accB),
		},
		cache:            cache,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	mmVideoCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityVideoReadClient|OpenAISIWCCapabilityMultimodal)
	selForceOff, _, err := svcForceOff.SelectAccountWithScheduler(mmVideoCtx, &groupID, "", "mm-force-off-sess", "gpt-6.3-astra", nil, OpenAIUpstreamTransportAny, false)
	require.NoError(t, err)
	require.Equal(t, accB.ID, selForceOff.Account.ID, "explicit multimodal force_off must never be bypassed during narrowed fallback")

	// 7. invalid_value must match only the rejected value, never a supported-values list.
	unrelatedInvalidVal := []byte(`{"error":{"type":"invalid_request_error","code":"invalid_value","param":"tools[1].type","message":"Invalid value: 'code_interpreter'. Supported values are: 'function', 'video_read'."}}`)
	require.False(t, IsOpenAIUnsupportedVideoReadToolError(http.StatusBadRequest, unrelatedInvalidVal))
	require.False(t, IsOpenAIUnsupportedVideoReadToolErrorForContext(clientCtx, http.StatusBadRequest, unrelatedInvalidVal))
	rejectedInvalidValFor := []byte(`{"error":{"type":"invalid_request_error","code":"invalid_value","param":"tools[0].type","message":"Invalid value for 'tools[0].type': 'video_read'. Supported values are: 'function'."}}`)
	require.True(t, IsOpenAIUnsupportedVideoReadToolError(http.StatusBadRequest, rejectedInvalidValFor))

	// 8. Unicode-escaped output item types and multiline SSE data frames must be detected.
	escapedVideoCall := []byte(`{"output":[{"type":"video_\u006detadata_call","call_id":"c1"}]}`)
	require.True(t, responseJSONContainsVideoReadToolCall(escapedVideoCall))
	multilineSSE := []byte("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\ndata: \"item\":{\"type\":\"video_read_call\",\"call_id\":\"c2\"}}\n\n")
	require.True(t, responseSSEBodyContainsVideoReadToolCall(multilineSSE))
}
