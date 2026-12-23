//go:build unit

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type videoBridgeMockHTTPUpstream struct {
	doFn func(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error)
}

func (m *videoBridgeMockHTTPUpstream) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	return m.doFn(req, proxyURL, accountID, accountConcurrency)
}

func (m *videoBridgeMockHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return m.doFn(req, proxyURL, accountID, accountConcurrency)
}

type mockVideoStageStore struct {
	mu          sync.Mutex
	blobs       map[string][]byte
	openCalls   atomic.Int32
	deleteCalls atomic.Int32
}

func newMockVideoStageStore() *mockVideoStageStore {
	return &mockVideoStageStore{blobs: make(map[string][]byte)}
}

func (s *mockVideoStageStore) Put(_ context.Context, _ OpenAIFileTenant, fileID string, reader io.Reader, size int64, _ time.Duration) (int, string, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return 0, "", err
	}
	sum := sha256.Sum256(data)
	s.mu.Lock()
	s.blobs[fileID] = data
	s.mu.Unlock()
	chunks := int((size + OpenAIVideoStageChunkSize - 1) / OpenAIVideoStageChunkSize)
	if chunks <= 0 {
		chunks = 1
	}
	return chunks, hex.EncodeToString(sum[:]), nil
}

func (s *mockVideoStageStore) OpenToWriter(_ context.Context, fileID string, _ int, w io.Writer) error {
	s.openCalls.Add(1)
	s.mu.Lock()
	data, ok := s.blobs[fileID]
	s.mu.Unlock()
	if !ok {
		return ErrOpenAIFileNotFound
	}
	_, err := w.Write(data)
	return err
}

func (s *mockVideoStageStore) Delete(_ context.Context, _ OpenAIFileTenant, fileID string, _ int) error {
	s.deleteCalls.Add(1)
	s.mu.Lock()
	delete(s.blobs, fileID)
	s.mu.Unlock()
	return nil
}

func (s *mockVideoStageStore) CheckRateLimit(_ context.Context, _ OpenAIFileTenant) error {
	return nil
}

func videoBridgeHTTPResp(status int, contentType, body string, headers ...string) *http.Response {
	h := make(http.Header)
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		h.Set(headers[i], headers[i+1])
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func sampleHostedVideoBody(fileID string) []byte {
	return []byte(`{
		"model": "gpt-5.4",
		"stream": false,
		"tools": [{"type": "video_read", "execution": "server"}],
		"input": [{
			"type": "message",
			"role": "user",
			"content": [
				{"type": "input_text", "text": "Describe the clip"},
				{"type": "input_video_reference", "execution": "server", "file_id": "` + fileID + `"}
			]
		}]
	}`)
}

func TestCodexVideoReadBridgeOverrideAndDefaultSwitch(t *testing.T) {
	// Default global config is OFF: never handles requests.
	cfgOff := &config.Config{}
	svcOff := &OpenAIGatewayService{cfg: cfgOff}
	oauthAcc := &Account{
		ID:          10,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"chatgpt_account_id": "acct-1"},
	}
	require.False(t, svcOff.IsCodexVideoReadBridgeEnabled(context.Background(), oauthAcc, nil))
	res, handled, err := svcOff.TryExecuteUpstreamVideoReadBridge(context.Background(), UpstreamVideoReadBridgeInput{
		Account: oauthAcc,
		Body:    sampleHostedVideoBody("file-stg-0001"),
	})
	require.NoError(t, err)
	require.False(t, handled)
	require.Nil(t, res)

	// Tri-state parsing (auto / force_on / force_off + legacy bool) & mode parsing.
	require.Nil(t, (&Account{Platform: PlatformOpenAI, Extra: map[string]any{CodexVideoReadBridgeExtraKey: "auto"}}).CodexVideoReadBridgeOverride())
	onPtr := (&Account{Platform: PlatformOpenAI, Extra: map[string]any{CodexVideoReadBridgeExtraKey: "force_on"}}).CodexVideoReadBridgeOverride()
	require.NotNil(t, onPtr)
	require.True(t, *onPtr)
	offPtr := (&Account{Platform: PlatformOpenAI, Extra: map[string]any{CodexVideoReadBridgeExtraKey: "force_off"}}).CodexVideoReadBridgeOverride()
	require.NotNil(t, offPtr)
	require.False(t, *offPtr)
	legacyPtr := (&Account{Platform: PlatformOpenAI, Extra: map[string]any{CodexVideoReadBridgeLegacyExtraKey: true}}).CodexVideoReadBridgeOverride()
	require.NotNil(t, legacyPtr)
	require.True(t, *legacyPtr)

	// API Key NEVER inherits global enablement; requires explicit force_on/true.
	cfgOn := &config.Config{}
	cfgOn.Gateway.VideoBridgeEnabled = true
	cfgOn.Gateway.VideoBridgeMode = "auto"
	svcOn := &OpenAIGatewayService{cfg: cfgOn}

	apiKeyDefault := &Account{ID: 11, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.False(t, svcOn.IsCodexVideoReadBridgeEnabled(context.Background(), apiKeyDefault, nil))
	require.False(t, apiKeyDefault.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead))

	apiKeyOptIn := &Account{
		ID:       12,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{CodexVideoReadBridgeExtraKey: "force_on"},
	}
	require.True(t, svcOn.IsCodexVideoReadBridgeEnabled(context.Background(), apiKeyOptIn, nil))
	require.True(t, apiKeyOptIn.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead))
	routeKind, ok := svcOn.ShouldRouteUpstreamVideoReadBridge(context.Background(), nil, apiKeyOptIn, sampleHostedVideoBody("file-stg-1"))
	require.True(t, ok)
	require.Equal(t, OpenAIVideoReadBridgeModeUpstreamRelay, routeKind)

	// Per-account local_ffmpeg mode bypasses upstream bridge so PR-3 handles it.
	localModeAcc := &Account{
		ID:          13,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"chatgpt_account_id": "acct-local"},
		Extra:       map[string]any{OpenAIVideoReadBridgeModeExtraKey: OpenAIVideoReadBridgeModeLocalFFmpeg},
	}
	require.False(t, localModeAcc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead))
	_, ok = svcOn.ShouldRouteUpstreamVideoReadBridge(context.Background(), nil, localModeAcc, sampleHostedVideoBody("file-stg-1"))
	require.False(t, ok)
}

func TestRecordUsage_TurnUsagesPreventsCrossTierLongContextOvercharge(t *testing.T) {
	const model = "gpt-5.4"
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	userRepo := &openAIRecordUsageUserRepoStub{}
	svc := newOpenAIRecordUsageServiceForTest(usageRepo, userRepo, &openAIRecordUsageSubRepoStub{}, nil)
	svc.billingService.pricingService = openAILadderCatalog()
	svc.resolver = NewModelPricingResolver(nil, svc.billingService)

	groupID := int64(88)
	// Official gpt-5.4 ladder in openAILadderCatalog():
	//   <=272K: input $2.5/1M, output $15/1M
	//   >272K:  input $5.0/1M, output $22.5/1M
	baseIn, baseOut := 2.5e-6, 15e-6
	longIn, longOut := 5e-6, 22.5e-6
	group := &Group{
		ID:                        groupID,
		Platform:                  PlatformOpenAI,
		Status:                    StatusActive,
		Hydrated:                  true,
		RateMultiplier:            1.0,
		LongContextPricingEnabled: true,
	}
	apiKey := &APIKey{ID: 1001, GroupID: &groupID, Group: group}
	account := &Account{
		ID:       2001,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{openAILongContextBillingEnabledKey: true},
	}

	// 3 turns, each with 150,000 input + 1,000 output tokens.
	// Aggregate input is 450,000 (> 272,000), but EVERY individual turn is 150,000 (< 272,000).
	t.Run("multi-turn below threshold each stays at base tier", func(t *testing.T) {
		usageRepo.lastLog = nil
		in := &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "req_multi_no_cross",
				Model:     model,
				Usage:     OpenAIUsage{InputTokens: 450000, OutputTokens: 3000},
				TurnUsages: []OpenAIUsage{
					{InputTokens: 150000, OutputTokens: 1000},
					{InputTokens: 150000, OutputTokens: 1000},
					{InputTokens: 150000, OutputTokens: 1000},
				},
				Duration: time.Second,
			},
			APIKey:  apiKey,
			User:    &User{ID: 501},
			Account: account,
		}
		require.NoError(t, svc.RecordUsage(context.Background(), in))
		require.NotNil(t, usageRepo.lastLog)
		wantCost := 3 * (150000*baseIn + 1000*baseOut)
		require.InDelta(t, wantCost, usageRepo.lastLog.TotalCost, 1e-9)
		require.InDelta(t, wantCost, usageRepo.lastLog.ActualCost, 1e-9)
		require.False(t, usageRepo.lastLog.LongContextBillingApplied, "per-turn inputs <=272k must NOT cross long-context tier")
		require.Equal(t, 450000, usageRepo.lastLog.InputTokens)
		require.Equal(t, 3000, usageRepo.lastLog.OutputTokens)
	})

	// Empty TurnUsages takes the single-turn path and crosses the 272k long-context tier.
	t.Run("single-turn 450k crosses long-context tier", func(t *testing.T) {
		usageRepo.lastLog = nil
		in := &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "req_single_cross",
				Model:     model,
				Usage:     OpenAIUsage{InputTokens: 450000, OutputTokens: 3000},
				Duration:  time.Second,
			},
			APIKey:  apiKey,
			User:    &User{ID: 501},
			Account: account,
		}
		require.NoError(t, svc.RecordUsage(context.Background(), in))
		require.NotNil(t, usageRepo.lastLog)
		wantLongCost := 450000*longIn + 3000*longOut
		require.InDelta(t, wantLongCost, usageRepo.lastLog.TotalCost, 1e-9)
		require.True(t, usageRepo.lastLog.LongContextBillingApplied)
	})

	// Mixed turns: turn 0 (100k <= 272k -> base tier) + turn 1 (300k > 272k -> long tier).
	t.Run("mixed turns price each turn at its own tier", func(t *testing.T) {
		usageRepo.lastLog = nil
		in := &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "req_mixed_tiers",
				Model:     model,
				Usage:     OpenAIUsage{InputTokens: 400000, OutputTokens: 2000},
				TurnUsages: []OpenAIUsage{
					{InputTokens: 100000, OutputTokens: 1000},
					{InputTokens: 300000, OutputTokens: 1000},
				},
				Duration: time.Second,
			},
			APIKey:  apiKey,
			User:    &User{ID: 501},
			Account: account,
		}
		require.NoError(t, svc.RecordUsage(context.Background(), in))
		require.NotNil(t, usageRepo.lastLog)
		wantMixed := (100000*baseIn + 1000*baseOut) + (300000*longIn + 1000*longOut)
		require.InDelta(t, wantMixed, usageRepo.lastLog.TotalCost, 1e-9)
		require.True(t, usageRepo.lastLog.LongContextBillingApplied)
	})
}

func TestRecordUsage_MultiTurnMixedServiceTierOverride(t *testing.T) {
	const model = "gpt-5.6-sol"
	f, apiKey := newTierBillingFixture(t, model, func(g *Group) {
		g.OpenAIFastMultiplier = ptrTierFloat(1.5) // Official fast is 3x, group bills customer 1.5x
	})

	// Turn 0 ran priority (fast), Turn 1 downgraded to default.
	priority := "priority"
	in := &OpenAIRecordUsageInput{
		Result: &OpenAIForwardResult{
			RequestID:   "req_mixed_fast",
			Model:       model,
			ServiceTier: &priority,
			Usage:       OpenAIUsage{InputTokens: 200, OutputTokens: 100},
			TurnUsages: []OpenAIUsage{
				{InputTokens: 100, OutputTokens: 50, RequestedServiceTier: "priority", ObservedServiceTier: "priority", HasTurnServiceTier: true},
				{InputTokens: 100, OutputTokens: 50, RequestedServiceTier: "priority", ObservedServiceTier: "default", HasTurnServiceTier: true},
			},
			Duration: time.Second,
		},
		APIKey:  apiKey,
		User:    &User{ID: 2020},
		Account: &Account{ID: 3020, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
	}
	require.NoError(t, f.svc.RecordUsage(context.Background(), in))
	row := f.usage.lastLog
	require.NotNil(t, row)
	// Upstream TotalCost: turn 0 at 3x standard + turn 1 at 1x standard = 4x standard.
	require.InDelta(t, f.standard*4, row.TotalCost, 1e-9)
	// Customer ActualCost (rate=0.5): turn 0 at 1.5x*0.5 + turn 1 at 1x*0.5 = 2.5 * 0.5 * standard.
	require.InDelta(t, f.standard*2.5*0.5, row.ActualCost, 1e-9)
}

func TestEstimateInflightReservation_MultiTurnAndExtraTurnBodyBytes(t *testing.T) {
	const model = "gpt-5.6-sol"
	f, apiKey := newTierBillingFixture(t, model, nil)
	apiKey.User = &User{ID: 2020}

	singleCost, ok := f.svc.EstimateInflightReservation(context.Background(), apiKey, InflightEstimateRequest{
		Model:     model,
		BodyBytes: 4000,
		MaxTokens: 1000,
		Kind:      InflightEstimateToken,
	})
	require.True(t, ok)
	require.Greater(t, singleCost, 0.0)

	multiCost, ok := f.svc.EstimateInflightReservation(context.Background(), apiKey, InflightEstimateRequest{
		Model:              model,
		BodyBytes:          4000,
		MaxTokens:          1000,
		Kind:               InflightEstimateToken,
		Turns:              openaivideo.MaxInferenceTurns,
		ExtraTurnBodyBytes: openaivideo.DefaultMaxTurnFrameBytes,
	})
	require.True(t, ok)
	require.Greater(t, multiCost, singleCost*float64(openaivideo.MaxInferenceTurns),
		"multi-turn video_read reservation must reserve for all turns plus frame payload replay")
}

func TestProbeOpenAIVideoToolSupport_PositiveNegativeTTLCacheAndRuntimeDowngrade(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	svc := &OpenAIGatewayService{}
	svc.openaiVideoToolSupportCache.nowFunc = func() time.Time { return now }

	teamAcc := &Account{
		ID:       301,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"chatgpt_account_id": "acct-team-301",
			"plan_type":          "team",
		},
	}

	var probeCalls atomic.Int32
	var exposeTool atomic.Bool
	remote := openaivideo.Remote{
		Token:     "oauth-token",
		AccountID: "acct-team-301",
		Do: func(req *http.Request) (*http.Response, error) {
			probeCalls.Add(1)
			if exposeTool.Load() {
				return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":100,"result":{"tools":[{"name":"video_understanding.video_view"}]}}`), nil
			}
			return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":100,"result":{"tools":[{"name":"other.tool"}]}}`), nil
		},
	}

	// 1. Cold Team probe -> unsupported, cached for 15m.
	supported, err := svc.ProbeOpenAIVideoToolSupport(context.Background(), teamAcc, remote)
	require.NoError(t, err)
	require.False(t, supported)
	require.Equal(t, int32(1), probeCalls.Load())
	require.True(t, svc.isOpenAIVideoToolCachedUnsupported(teamAcc))

	// Within 15m -> hits negative cache (0 extra HTTP calls).
	now = now.Add(10 * time.Minute)
	supported, err = svc.ProbeOpenAIVideoToolSupport(context.Background(), teamAcc, remote)
	require.NoError(t, err)
	require.False(t, supported)
	require.Equal(t, int32(1), probeCalls.Load())

	// After 15m -> cache expires, OpenAI opens tool -> positive cached for 30m!
	exposeTool.Store(true)
	now = now.Add(6 * time.Minute)
	supported, err = svc.ProbeOpenAIVideoToolSupport(context.Background(), teamAcc, remote)
	require.NoError(t, err)
	require.True(t, supported)
	require.Equal(t, int32(2), probeCalls.Load())
	require.False(t, svc.isOpenAIVideoToolCachedUnsupported(teamAcc))

	// Within 30m -> hits positive cache.
	now = now.Add(25 * time.Minute)
	supported, err = svc.ProbeOpenAIVideoToolSupport(context.Background(), teamAcc, remote)
	require.NoError(t, err)
	require.True(t, supported)
	require.Equal(t, int32(2), probeCalls.Load())

	// After 30m -> expires and re-probes.
	now = now.Add(6 * time.Minute)
	supported, err = svc.ProbeOpenAIVideoToolSupport(context.Background(), teamAcc, remote)
	require.NoError(t, err)
	require.True(t, supported)
	require.Equal(t, int32(3), probeCalls.Load())

	// Plus account skips preflight on cache miss (0 RTT), but runtime -32001 records negative cache.
	plusAcc := &Account{
		ID:       302,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"chatgpt_account_id": "acct-plus-302",
			"plan_type":          "plus",
		},
	}
	beforeCalls := probeCalls.Load()
	supported, err = svc.ProbeOpenAIVideoToolSupport(context.Background(), plusAcc, remote)
	require.NoError(t, err)
	require.True(t, supported)
	require.Equal(t, beforeCalls, probeCalls.Load(), "Plus account must not pay preflight RTT on cache miss")

	// Simulate runtime -32001 degradation learning.
	svc.recordOpenAIVideoToolSupport(plusAcc, false)
	require.True(t, svc.isOpenAIVideoToolCachedUnsupported(plusAcc))
	supported, err = svc.ProbeOpenAIVideoToolSupport(context.Background(), plusAcc, remote)
	require.NoError(t, err)
	require.False(t, supported, "negative-cached Plus account must immediately report unsupported")
}

func TestTryExecuteUpstreamVideoReadBridge_OAuthMCPEndToEndAndRuntime32001(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pngB64 := base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a})
	fileID := "file-stg-00112233445566778899aabbccddeeff"
	mp4Bytes := []byte("staged-mp4-video-payload")
	sum := sha256.Sum256(mp4Bytes)

	stageStore := newMockVideoStageStore()
	tenant := OpenAIFileTenant{UserID: 77}
	chunks, shaHex, err := stageStore.Put(context.Background(), tenant, fileID, bytes.NewReader(mp4Bytes), int64(len(mp4Bytes)), 15*time.Minute)
	require.NoError(t, err)
	require.Equal(t, hex.EncodeToString(sum[:]), shaHex)

	record := &OpenAIFileRecord{
		FileID:        fileID,
		Filename:      "clip.mp4",
		Bytes:         int64(len(mp4Bytes)),
		Purpose:       "user_data",
		StorageMode:   OpenAIFileStorageModeGatewayStaged,
		StagedKind:    OpenAIFileStagedKindVideoMP4,
		ChunkCount:    chunks,
		ChunkSize:     OpenAIVideoStageChunkSize,
		ContentSHA256: shaHex,
	}

	makeService := func(return32001 bool) *OpenAIGatewayService {
		var inferRound int
		cfg := &config.Config{}
		cfg.Gateway.VideoBridgeEnabled = true
		cfg.Gateway.VideoBridgeMode = "auto"

		svc := &OpenAIGatewayService{
			cfg:             cfg,
			videoStageStore: stageStore,
			httpUpstream: &videoBridgeMockHTTPUpstream{
				doFn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
					switch {
					case req.Method == http.MethodPost && req.URL.String() == "https://chatgpt.com/backend-api/files":
						return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"file_id":"file_oauth1","upload_url":"https://estuary.blob.core.windows.net/c/file_oauth1?sig=s"}`), nil
					case req.Method == http.MethodPut && strings.HasPrefix(req.URL.String(), "https://estuary.blob.core.windows.net/"):
						got, _ := io.ReadAll(req.Body)
						require.Equal(t, mp4Bytes, got)
						return videoBridgeHTTPResp(http.StatusCreated, "", ""), nil
					case req.Method == http.MethodPost && req.URL.String() == "https://chatgpt.com/backend-api/files/file_oauth1/uploaded":
						return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"status":"success","download_url":"https://files.oaiusercontent.com/dl"}`), nil
					case req.URL.String() == "https://chatgpt.com/backend-api/ps/mcp":
						if req.Method == http.MethodDelete {
							return videoBridgeHTTPResp(http.StatusNoContent, "", ""), nil
						}
						b, _ := io.ReadAll(req.Body)
						if bytes.Contains(b, []byte(`"method":"initialize"`)) {
							return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"2025-06-18"}}`, "Mcp-Session-Id", "mcp-s1"), nil
						}
						if bytes.Contains(b, []byte(`"method":"notifications/initialized"`)) {
							return videoBridgeHTTPResp(http.StatusAccepted, "", ""), nil
						}
						if return32001 {
							return videoBridgeHTTPResp(http.StatusOK, "application/json", `{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"Unknown tool: video_understanding.video_view"}}`), nil
						}
						return videoBridgeHTTPResp(http.StatusOK, "application/json",
							`{"jsonrpc":"2.0","id":1,"result":{"isError":false,"content":[{"type":"image","mimeType":"image/png","data":"`+pngB64+`"}]}}`), nil
					case req.Method == http.MethodPost && req.URL.String() == chatgptCodexURL:
						inferRound++
						if inferRound == 1 {
							return videoBridgeHTTPResp(http.StatusOK, "application/json", `{
								"id": "resp_t1",
								"status": "completed",
								"model": "gpt-5.4",
								"output": [
									{"id":"fc1","type":"function_call","call_id":"call_v1","name":"video_read","arguments":"{\"start\":0,\"end\":3,\"fps\":1}","status":"completed"}
								],
								"usage": {"input_tokens": 1200, "output_tokens": 40}
							}`, "x-request-id", "req-t1"), nil
						}
						return videoBridgeHTTPResp(http.StatusOK, "application/json", `{
							"id": "resp_t2",
							"status": "completed",
							"model": "gpt-5.4",
							"output": [
								{"id":"m1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Done analyzing clip"}]}
							],
							"usage": {"input_tokens": 2400, "output_tokens": 60}
						}`, "x-request-id", "req-t2"), nil
					default:
						t.Fatalf("unexpected upstream request: %s %s", req.Method, req.URL.String())
						return nil, nil
					}
				},
			},
		}
		return svc
	}

	account := &Account{
		ID:       401,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Status:   StatusActive,
		Credentials: map[string]any{
			"access_token":       "oauth-access-token",
			"chatgpt_account_id": "acct-plus-401",
			"plan_type":          "plus",
		},
	}

	t.Run("happy path reads from cross-node stage store and records per-turn TurnUsages", func(t *testing.T) {
		svc := makeService(false)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		res, handled, err := svc.TryExecuteUpstreamVideoReadBridge(context.Background(), UpstreamVideoReadBridgeInput{
			GinContext:  c,
			Tenant:      tenant,
			Account:     account,
			PinnedFile:  record,
			Body:        sampleHostedVideoBody(fileID),
			ClientModel: "gpt-5.4",
		})
		require.NoError(t, err)
		require.True(t, handled)
		require.NotNil(t, res)
		require.Equal(t, http.StatusOK, w.Code)
		require.Len(t, res.TurnUsages, 2)
		require.Equal(t, 1200, res.TurnUsages[0].InputTokens)
		require.Equal(t, 2400, res.TurnUsages[1].InputTokens)
		require.Equal(t, 3600, res.Usage.InputTokens)
		require.Equal(t, 100, res.Usage.OutputTokens)
		require.Equal(t, "video_read_call", gjson.GetBytes(w.Body.Bytes(), "output.0.type").String())
		require.Equal(t, "Done analyzing clip", gjson.GetBytes(w.Body.Bytes(), "output.1.content.0.text").String())
		require.GreaterOrEqual(t, stageStore.openCalls.Load(), int32(1))
	})

	t.Run("runtime -32001 writes negative cache, bills partial turn 0, and returns 422", func(t *testing.T) {
		svc := makeService(true)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		res, handled, err := svc.TryExecuteUpstreamVideoReadBridge(context.Background(), UpstreamVideoReadBridgeInput{
			GinContext:  c,
			Tenant:      tenant,
			Account:     account,
			PinnedFile:  record,
			Body:        sampleHostedVideoBody(fileID),
			ClientModel: "gpt-5.4",
		})
		require.ErrorIs(t, err, openaivideo.ErrVideoToolUnsupported)
		require.True(t, handled)
		require.Equal(t, http.StatusUnprocessableEntity, w.Code)
		require.Equal(t, "invalid_request_error", gjson.GetBytes(w.Body.Bytes(), "error.type").String())
		require.True(t, svc.isOpenAIVideoToolCachedUnsupported(account), "runtime -32001 must populate negative cache")
		require.NotNil(t, res, "partial turn 0 tokens must remain billable")
		require.Len(t, res.TurnUsages, 1)
		require.Equal(t, 1200, res.TurnUsages[0].InputTokens)
	})
}
