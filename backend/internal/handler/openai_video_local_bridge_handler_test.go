//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type detailedVideoExpanderStub struct {
	res     *service.OpenAIVideoBridgeExpandResult
	handled bool
	err     error
}

func (s *detailedVideoExpanderStub) ExpandStagedVideoRequest(ctx context.Context, tenant service.OpenAIFileTenant, pinned *service.OpenAIFilePinnedResolution, body []byte) ([]byte, bool, error) {
	r, ok, err := s.ExpandStagedVideoRequestDetailed(ctx, tenant, pinned, body)
	if err != nil || !ok || r == nil {
		return nil, ok, err
	}
	return r.ExpandedBody, true, nil
}

func (s *detailedVideoExpanderStub) ExpandStagedVideoRequestDetailed(_ context.Context, _ service.OpenAIFileTenant, _ *service.OpenAIFilePinnedResolution, _ []byte) (*service.OpenAIVideoBridgeExpandResult, bool, error) {
	if s.err != nil {
		return nil, false, s.err
	}
	return s.res, s.handled, nil
}

type capturingPreauthorizerStub struct {
	mu           sync.Mutex
	requests     []service.BalancePreauthorizationRequest
	rejectErr    error
	requiresHold bool
}

func (p *capturingPreauthorizerStub) RequiresPreauthorization(billingType int8) bool {
	return p.requiresHold && billingType == service.BillingTypeBalance
}

func (p *capturingPreauthorizerStub) Preauthorize(_ context.Context, req service.BalancePreauthorizationRequest) (*service.BalancePreauthorizationGuard, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	err := p.rejectErr
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return nil, nil
}

func (p *capturingPreauthorizerStub) lastRequest() (service.BalancePreauthorizationRequest, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.requests) == 0 {
		return service.BalancePreauthorizationRequest{}, false
	}
	return p.requests[len(p.requests)-1], true
}

func TestOpenAIResponsesLocalVideoBridgeSIWCRoutingSilentVsAudio(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 109

	// Account 1 simulates #34939 (VideoRead + HostedTools + AudioVideo ALL unsupported).
	accSilentOnly := makeOpenAIFilesTestAccount(34939, service.AccountTypeAPIKey, groupID, 1, "https://acc34939.example")
	// Account 2 simulates #30772 (VideoRead unsupported, but supports input_audio + input_image).
	accWithAudio := makeOpenAIFilesTestAccount(30772, service.AccountTypeAPIKey, groupID, 2, "https://acc30772.example")

	upstream := &filesTestUpstream{
		handler: func(call filesTestUpstreamCall) (*http.Response, error) {
			respJSON := fmt.Sprintf(`{"id":"resp_acc_%d","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":4200,"output_tokens":10}}`, call.AccountID)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(respJSON))),
			}, nil
		},
	}

	h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accSilentOnly, accWithAudio}, upstream, nil, func(cfg *config.Config) {
		cfg.Gateway.VideoBridgeEnabled = true
	})

	// Mark SIWC unsupported masks on both accounts via the real auto-detect path
	// (matching production G#109 state):
	// #34939 rejects VideoRead | HostedTools | AudioVideo | Files
	// #30772 rejects VideoRead | Files (supports AudioVideo + Multimodal)
	videoReadErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"Unsupported tool type: video_read"}}`)
	hostedToolErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"Unsupported tool type: code_interpreter"}}`)
	audioErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"Audio input is not supported"}}`)
	videoReadCtx := service.WithOpenAISIWCRequiredCapabilityMask(context.Background(), service.OpenAISIWCCapabilityVideoRead)
	hostedToolCtx := service.WithOpenAISIWCRequiredCapabilityMask(context.Background(), service.OpenAISIWCCapabilityHostedTools)
	audioCtx := service.WithOpenAISIWCRequiredCapabilityMask(context.Background(), service.OpenAISIWCCapabilityAudioVideo)
	h.gatewayService.RecordOpenAISIWCUnsupportedCapability(videoReadCtx, &accSilentOnly, http.StatusBadRequest, videoReadErr)
	h.gatewayService.RecordOpenAISIWCUnsupportedCapability(hostedToolCtx, &accSilentOnly, http.StatusBadRequest, hostedToolErr)
	h.gatewayService.RecordOpenAISIWCUnsupportedCapability(audioCtx, &accSilentOnly, http.StatusBadRequest, audioErr)
	h.gatewayService.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accSilentOnly)
	h.gatewayService.RecordOpenAISIWCUnsupportedCapability(videoReadCtx, &accWithAudio, http.StatusBadRequest, videoReadErr)
	h.gatewayService.RecordOpenAIFilesUnsupportedCapability(context.Background(), &accWithAudio)

	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(userKey, 1)
	stagedID := "file-stg-99998888777766665555444433332222"
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: stagedID, AccountID: 0, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "clip.mp4", Bytes: 256, Purpose: "user_data", CreatedAt: time.Now().Unix(),
		StorageMode: service.OpenAIFileStorageModeGatewayStaged, StagedKind: service.OpenAIFileStagedKindVideoMP4,
		ChunkCount: 1, ChunkSize: service.OpenAIVideoStageChunkSize,
	}, 15*time.Minute))

	reqBody := []byte(fmt.Sprintf(`{
		"model":"gpt-6.3-astra",
		"stream":false,
		"tools":[{"type":"video_read","execution":"server"}],
		"tool_choice":"required",
		"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":%q}]}]
	}`, stagedID))

	// 1. SILENT video (HasAudio=false): VideoRead|HostedTools stripped, AudioVideo NOT set ->
	//    higher-priority #34939 (AudioVideo-vetoed) CAN serve it!
	silentExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata]"},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"}]}]}`)
	h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
		handled: true,
		res: &service.OpenAIVideoBridgeExpandResult{
			ExpandedBody:         silentExpanded,
			HasAudio:             false,
			FrameCount:           8,
			MediaInputTokenFloor: 8 * service.OpenAIVideoBridgeTokensPerFrame,
		},
	})
	cSilent, recSilent := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
	h.Responses(cSilent)
	require.Equal(t, http.StatusOK, recSilent.Code, recSilent.Body.String())

	// Verify SIWC bitmask on silent request context: Multimodal set, NO VideoRead / HostedTools / AudioVideo.
	silentMask := service.OpenAISIWCRequiredCapabilitiesFromContext(cSilent.Request.Context())
	require.NotZero(t, silentMask&service.OpenAISIWCCapabilityMultimodal)
	require.Zero(t, silentMask&(service.OpenAISIWCCapabilityVideoRead|service.OpenAISIWCCapabilityHostedTools|service.OpenAISIWCCapabilityAudioVideo))
	calls := upstream.snapshot()
	require.Len(t, calls, 1)
	require.Equal(t, int64(34939), calls[0].AccountID, "silent bridged video must be routable even to audio-vetoed account #34939")

	// 2. AUDIO video (HasAudio=true): AudioVideo IS set, VideoRead|HostedTools stripped ->
	//    automatically skips #34939 and routes directly to #30772!
	audioExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata]"},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}]}]}`)
	h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
		handled: true,
		res: &service.OpenAIVideoBridgeExpandResult{
			ExpandedBody:         audioExpanded,
			HasAudio:             true,
			FrameCount:           12,
			AudioDurationSec:     60,
			MediaInputTokenFloor: 12*service.OpenAIVideoBridgeTokensPerFrame + 60*service.OpenAIVideoBridgeAudioTokensPerSecond,
		},
	})
	cAudio, recAudio := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
	h.Responses(cAudio)
	require.Equal(t, http.StatusOK, recAudio.Code, recAudio.Body.String())

	audioMask := service.OpenAISIWCRequiredCapabilitiesFromContext(cAudio.Request.Context())
	require.NotZero(t, audioMask&service.OpenAISIWCCapabilityMultimodal)
	require.NotZero(t, audioMask&service.OpenAISIWCCapabilityAudioVideo)
	require.Zero(t, audioMask&(service.OpenAISIWCCapabilityVideoRead|service.OpenAISIWCCapabilityHostedTools))
	calls = upstream.snapshot()
	require.Len(t, calls, 2)
	require.Equal(t, int64(30772), calls[1].AccountID, "audio bridged video must skip audio-vetoed #34939 and route directly to #30772")

	// 3. HostedTools preservation (Major P3-2): when the expanded request retains
	//    another hosted tool (e.g. code_interpreter), HostedTools MUST stay set
	//    while VideoRead is cleared, routing away from HostedTools-vetoed #34939 to #30772.
	hostedExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"tools":[{"type":"code_interpreter","container":{"type":"auto"}}],"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata]"},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"}]}]}`)
	h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
		handled: true,
		res: &service.OpenAIVideoBridgeExpandResult{
			ExpandedBody:         hostedExpanded,
			HasAudio:             false,
			FrameCount:           8,
			MediaInputTokenFloor: 8 * service.OpenAIVideoBridgeTokensPerFrame,
		},
	})
	cHosted, recHosted := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
	h.Responses(cHosted)
	require.Equal(t, http.StatusOK, recHosted.Code, recHosted.Body.String())

	hostedMask := service.OpenAISIWCRequiredCapabilitiesFromContext(cHosted.Request.Context())
	require.NotZero(t, hostedMask&service.OpenAISIWCCapabilityHostedTools, "other hosted tools must keep OpenAISIWCCapabilityHostedTools")
	require.Zero(t, hostedMask&service.OpenAISIWCCapabilityVideoRead)
	calls = upstream.snapshot()
	require.Len(t, calls, 3)
	require.Equal(t, int64(30772), calls[2].AccountID, "hosted-tool bridged request must skip HostedTools-vetoed #34939 and route to #30772")
}

func TestOpenAIResponsesLocalVideoBridgeBusyReturns503WithRetryAfter5(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 109
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://acc1.example"),
	}
	upstream := &filesTestUpstream{}
	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
		cfg.Gateway.VideoBridgeEnabled = true
	})

	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(userKey, 1)
	stagedID := "file-stg-1234567890abcdef1234567890abcdef"
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: stagedID, AccountID: 0, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "busy.mp4", Bytes: 256, Purpose: "user_data", CreatedAt: time.Now().Unix(),
		StorageMode: service.OpenAIFileStorageModeGatewayStaged, StagedKind: service.OpenAIFileStagedKindVideoMP4,
		ChunkCount: 1, ChunkSize: service.OpenAIVideoStageChunkSize,
	}, 15*time.Minute))

	h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
		err: &service.OpenAIFileRoutingError{
			Status:            http.StatusServiceUnavailable,
			Code:              "service_unavailable",
			Message:           openaivideo.ErrVideoBridgeBusy.Error(),
			Cause:             openaivideo.ErrVideoBridgeBusy,
			RetryAfterSeconds: openaivideo.DefaultBridgeRetryAfterSeconds,
		},
	})

	reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))
	c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
	h.Responses(c)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	require.Equal(t, "5", rec.Header().Get("Retry-After"))
	require.Empty(t, upstream.snapshot())
}

func TestOpenAIResponsesLocalVideoBridgePreauthAndWithholdingMediaFloor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 109
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://acc1.example"),
	}
	upstream := &filesTestUpstream{
		handler: func(_ filesTestUpstreamCall) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"id":"resp_ok","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":23350,"output_tokens":10}}`))),
			}, nil
		},
	}

	h, _, _ := newOpenAIFilesTestHandler(t, accounts, upstream, nil, func(cfg *config.Config) {
		cfg.Gateway.VideoBridgeEnabled = true
	})

	preauth := &capturingPreauthorizerStub{requiresHold: true}
	h.balancePreauthorizer = preauth

	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(userKey, 1)
	stagedID := "file-stg-fedcba9876543210fedcba9876543210"
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: stagedID, AccountID: 0, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "long.mp4", Bytes: 256, Purpose: "user_data", CreatedAt: time.Now().Unix(),
		StorageMode: service.OpenAIFileStorageModeGatewayStaged, StagedKind: service.OpenAIFileStagedKindVideoMP4,
		ChunkCount: 1, ChunkSize: service.OpenAIVideoStageChunkSize,
	}, 15*time.Minute))

	const mediaFloor = 23280 // 16 frames * 255 + 600s audio * 32
	largeB64 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 16384))
	expandedBody := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata]"},{"type":"input_image","image_url":"data:image/jpeg;base64,` + largeB64 + `"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,` + largeB64 + `"}]}]}`)
	h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
		handled: true,
		res: &service.OpenAIVideoBridgeExpandResult{
			ExpandedBody:         expandedBody,
			HasAudio:             true,
			FrameCount:           16,
			AudioDurationSec:     600,
			MediaInputTokenFloor: mediaFloor,
		},
	})

	reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))

	// 1. Funded user: Preauthorize receives EstimatedInputTokens >= mediaFloor (NOT folded ~30 text tokens).
	c1, rec1 := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
	h.Responses(c1)
	require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
	preauthReq, ok := preauth.lastRequest()
	require.True(t, ok)
	require.GreaterOrEqual(t, preauthReq.EstimatedInputTokens, mediaFloor, "balance preauthorization must include MediaInputTokenFloor")
	require.Equal(t, mediaFloor, service.MediaInputTokenFloorFromContext(c1.Request.Context()))

	// 2. Insufficient balance during preauth (ErrBalanceWithholdingFailed) rejects with 429 insufficient_quota before hitting upstream.
	preauth.rejectErr = service.ErrBalanceWithholdingFailed
	beforeCalls := len(upstream.snapshot())
	c2, rec2 := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
	h.Responses(c2)
	require.Equal(t, http.StatusTooManyRequests, rec2.Code, rec2.Body.String())
	require.Equal(t, "insufficient_quota", gjson.GetBytes(rec2.Body.Bytes(), "error.type").String())
	require.Equal(t, beforeCalls, len(upstream.snapshot()), "rejected preauth must not call upstream")
}

func TestOpenAIResponsesLocalVideoBridgeDisconnectBillsMediaFloor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 109
	accounts := []service.Account{
		makeOpenAIFilesTestAccount(1, service.AccountTypeAPIKey, groupID, 1, "https://acc1.example"),
	}

	// Simulate an SSE stream where upstream emits 1 text delta and then drops
	// without a terminal response.completed usage frame (client/stream disconnect).
	upstream := &filesTestUpstream{
		handler: func(_ filesTestUpstreamCall) (*http.Response, error) {
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello video\"}\n\n"))
				_ = pw.CloseWithError(errors.New("unexpected EOF mid-stream"))
			}()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       pr,
			}, nil
		},
	}

	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.VideoBridgeEnabled = true
	baseRepo := &grokCredentialHandlerRepo{accounts: accounts}
	repo := &filesTestAccountRepo{grokCredentialHandlerRepo: baseRepo}
	var (
		usageMu       sync.Mutex
		recordedUsage []*service.UsageLog
	)
	usageRepo := &videoBridgeTestUsageRepo{
		onCreate: func(log *service.UsageLog) {
			usageMu.Lock()
			recordedUsage = append(recordedUsage, log)
			usageMu.Unlock()
		},
	}
	billingSvc := service.NewBillingService(cfg, nil)
	gateway := service.NewOpenAIGatewayService(
		repo, usageRepo, nil, nil, nil, nil, nil, cfg,
		nil, nil, billingSvc, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	balCache := &filesBillingCacheStub{balances: map[int64]float64{}}
	billingCache := service.NewBillingCacheService(balCache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	h := NewOpenAIGatewayHandler(
		gateway, service.NewConcurrencyService(nil), billingCache,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)
	h.maxAccountSwitches = 1

	userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
	tenant := service.ResolveOpenAIFileTenant(userKey, 1)
	stagedID := "file-stg-00001111222233334444555566667777"
	require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
		FileID: stagedID, AccountID: 0, UserID: 1, APIKeyID: 101, GroupID: groupID, RoutedGroupID: groupID,
		Filename: "cut.mp4", Bytes: 256, Purpose: "user_data", CreatedAt: time.Now().Unix(),
		StorageMode: service.OpenAIFileStorageModeGatewayStaged, StagedKind: service.OpenAIFileStagedKindVideoMP4,
		ChunkCount: 1, ChunkSize: service.OpenAIVideoStageChunkSize,
	}, 15*time.Minute))

	const mediaFloor = 12450
	largeB64 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x77}, 16384))
	expandedBody := []byte(`{"model":"gpt-6.3-astra","stream":true,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata]"},{"type":"input_image","image_url":"data:image/jpeg;base64,` + largeB64 + `"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,` + largeB64 + `"}]}]}`)
	h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
		handled: true,
		res: &service.OpenAIVideoBridgeExpandResult{
			ExpandedBody:         expandedBody,
			HasAudio:             true,
			FrameCount:           10,
			AudioDurationSec:     300,
			MediaInputTokenFloor: mediaFloor,
		},
	})

	reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":true,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))
	c, _ := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
	h.Responses(c)

	require.Eventually(t, func() bool {
		usageMu.Lock()
		defer usageMu.Unlock()
		return len(recordedUsage) > 0
	}, 2*time.Second, 20*time.Millisecond, "incomplete stream on bridged video must record usage")

	usageMu.Lock()
	defer usageMu.Unlock()
	require.GreaterOrEqual(t, recordedUsage[0].InputTokens, mediaFloor, "stream disconnect on bridged video must bill at least MediaInputTokenFloor, never just tiny folded text tokens")
	require.Greater(t, recordedUsage[0].OutputTokens, 0)
	// Verify large expanded body (>=1 MiB) triggers tighter large-body failover budget.
	smallBudget := newFailoverBudgetForBodySize(len(reqBody))
	largeBudget := newFailoverBudgetForBodySize(2 << 20)
	require.Less(t, largeBudget.settings.maxAttempts, smallBudget.settings.maxAttempts, "large expanded video body must use tighter failover attempt cap")
}

type videoBridgeTestUsageRepo struct {
	service.UsageLogRepository
	onCreate func(*service.UsageLog)
}

func (r *videoBridgeTestUsageRepo) Create(_ context.Context, log *service.UsageLog) (bool, error) {
	if r.onCreate != nil {
		r.onCreate(log)
	}
	return true, nil
}
