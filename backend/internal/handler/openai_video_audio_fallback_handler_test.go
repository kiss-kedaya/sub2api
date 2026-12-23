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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIResponsesVideoBridgeAudioFallbackMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const audioErrBody = `{"error":{"message":"Audio input is not supported by this model.","type":"invalid_request_error"}}`
	const okRespBody = `{"id":"resp_ok","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"frames ok"}]}],"usage":{"input_tokens":3100,"output_tokens":12}}`

	makeStagedRecord := func(t *testing.T, h *OpenAIGatewayHandler, key *service.APIKey, stagedID string) {
		t.Helper()
		tenant := service.ResolveOpenAIFileTenant(key, key.UserID)
		gid := int64(0)
		if key.GroupID != nil {
			gid = *key.GroupID
		}
		require.NoError(t, h.gatewayService.SaveOpenAIFileBinding(context.Background(), tenant, &service.OpenAIFileRecord{
			FileID: stagedID, AccountID: 0, UserID: key.UserID, APIKeyID: key.ID, GroupID: gid, RoutedGroupID: gid,
			Filename: "clip.mp4", Bytes: 256, Purpose: "user_data", CreatedAt: time.Now().Unix(),
			StorageMode: service.OpenAIFileStorageModeGatewayStaged, StagedKind: service.OpenAIFileStagedKindVideoMP4,
			ChunkCount: 1, ChunkSize: service.OpenAIVideoStageChunkSize,
		}, 15*time.Minute))
	}

	// 1. Silent MP4 never triggers audio fallback.
	t.Run("silent_mp4_does_not_trigger_fallback", func(t *testing.T) {
		const groupID int64 = 601
		acc := makeOpenAIFilesTestAccount(6011, service.AccountTypeAPIKey, groupID, 1, "https://acc6011.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.NotContains(t, string(call.Body), `"input_audio"`)
				require.NotContains(t, string(call.Body), service.VideoBridgeAudioFallbackNotice)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(okRespBody))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-60110000111122223333444455556666"
		makeStagedRecord(t, h, userKey, stagedID)

		silentExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata] filename=clip.mp4, audio=none."},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"}]}]}`)
		h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
			handled: true,
			res: &service.OpenAIVideoBridgeExpandResult{
				ExpandedBody:         silentExpanded,
				HasAudio:             false,
				FrameCount:           4,
				MediaInputTokenFloor: 4 * service.OpenAIVideoBridgeTokensPerFrame,
			},
		})
		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, upstream.snapshot(), 1)
		require.Equal(t, 4*service.OpenAIVideoBridgeTokensPerFrame, service.MediaInputTokenFloorFromContext(c.Request.Context()))
	})

	// 2 & 3. Audio MP4 hits 400 on first request -> degrades once to frames-only -> remembers account ->
	//        second request skips audio upfront with ZERO 400s!
	t.Run("audio_mp4_degrades_once_remembers_account_and_preempts_second_request", func(t *testing.T) {
		const groupID int64 = 602
		acc := makeOpenAIFilesTestAccount(6021, service.AccountTypeAPIKey, groupID, 1, "https://acc6021.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if strings.Contains(string(call.Body), `"input_audio"`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(audioErrBody))),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(okRespBody))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-60210000111122223333444455556666"
		makeStagedRecord(t, h, userKey, stagedID)

		audioExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata] filename=clip.mp4, duration=30.0s, resolution=1280x720, extracted_frames=8, audio=present (30.0s mono 16kHz MP3 attached). Sampled frames follow in chronological order with timestamps."},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}]}]}`)
		h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
			handled: true,
			res: &service.OpenAIVideoBridgeExpandResult{
				ExpandedBody:         audioExpanded,
				HasAudio:             true,
				FrameCount:           8,
				AudioDurationSec:     30,
				MediaInputTokenFloor: 8*service.OpenAIVideoBridgeTokensPerFrame + 30*service.OpenAIVideoBridgeAudioTokensPerSecond,
			},
		})
		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))

		// First request: attempt 1 (with audio) -> 400, attempt 2 (frames-only) -> 200 OK.
		c1, rec1 := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c1)
		require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
		calls := upstream.snapshot()
		require.Len(t, calls, 2, "must make 1 initial attempt + 1 frames-only retry")
		require.Contains(t, string(calls[0].Body), `"input_audio"`)
		require.NotContains(t, string(calls[1].Body), `"input_audio"`)
		require.Contains(t, string(calls[1].Body), `"input_image"`)
		require.Contains(t, string(calls[1].Body), service.VideoBridgeAudioFallbackNotice)
		require.Equal(t, 8*service.OpenAIVideoBridgeTokensPerFrame, service.MediaInputTokenFloorFromContext(c1.Request.Context()), "degraded floor must exclude dropped audio tokens")
		require.True(t, h.gatewayService.AccountHasAudioVideoUnsupported(context.Background(), &acc), "learned AudioVideo unsupported bit must survive frames-only 200 OK")

		// Second request: account is remembered -> skips audio upfront -> 1 upstream call, ZERO 400s!
		c2, rec2 := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c2)
		require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
		calls = upstream.snapshot()
		require.Len(t, calls, 3, "second request must preemptively drop audio with zero wasted 400")
		require.NotContains(t, string(calls[2].Body), `"input_audio"`)
		require.Contains(t, string(calls[2].Body), service.VideoBridgeAudioFallbackNotice)
		require.Equal(t, 8*service.OpenAIVideoBridgeTokensPerFrame, service.MediaInputTokenFloorFromContext(c2.Request.Context()))
	})

	// Anti-loop & no cross-group spillover.
	t.Run("caps_retry_at_1_and_never_spills_across_groups", func(t *testing.T) {
		const groupA int64 = 603
		const groupB int64 = 604
		accA := makeOpenAIFilesTestAccount(6031, service.AccountTypeAPIKey, groupA, 1, "https://accA.example")
		accB := makeOpenAIFilesTestAccount(6041, service.AccountTypeAPIKey, groupB, 1, "https://accB.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.Equal(t, int64(6031), call.AccountID, "must NEVER spill across groups to groupB")
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(audioErrBody))),
				}, nil
			},
		}
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Gateway.VideoBridgeEnabled = true
		cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
		repo := &groupScopedVideoAccountRepo{
			filesTestAccountRepo: &filesTestAccountRepo{
				grokCredentialHandlerRepo: &grokCredentialHandlerRepo{accounts: []service.Account{accA, accB}},
			},
		}
		gateway := service.NewOpenAIGatewayService(
			repo, nil, nil, nil, nil, nil, nil, cfg,
			nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		balCache := &filesBillingCacheStub{balances: map[int64]float64{}}
		billing := service.NewBillingCacheService(balCache, nil, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(billing.Stop)
		h := NewOpenAIGatewayHandler(
			gateway, service.NewConcurrencyService(nil), billing,
			service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
			nil, nil, nil, nil, cfg,
		)
		h.maxAccountSwitches = 10

		userKey := makeFilesTestAPIKey(1, 101, groupA, service.PlatformOpenAI, 50.0, nil, nil)
		userKey.RouteGroupIDs = []int64{groupA, groupB}
		stagedID := "file-stg-60310000111122223333444455556666"
		makeStagedRecord(t, h, userKey, stagedID)

		audioExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata] audio=present (10.0s)."},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}]}]}`)
		h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
			handled: true,
			res: &service.OpenAIVideoBridgeExpandResult{
				ExpandedBody:         audioExpanded,
				HasAudio:             true,
				FrameCount:           4,
				AudioDurationSec:     10,
				MediaInputTokenFloor: 4*service.OpenAIVideoBridgeTokensPerFrame + 10*service.OpenAIVideoBridgeAudioTokensPerSecond,
			},
		})
		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Len(t, upstream.snapshot(), 2, "must cap at 1 initial + 1 frames-only retry even when upstream keeps returning 400")
	})

	// Mixed group: Account #1 rejects audio, Account #2 supports audio -> fails over to #2 with FULL audio intact.
	t.Run("mixed_group_prefers_audio_capable_account_before_dropping_audio", func(t *testing.T) {
		const groupID int64 = 609
		accNoAudio := makeOpenAIFilesTestAccount(6091, service.AccountTypeAPIKey, groupID, 1, "https://acc6091.example")
		accWithAudio := makeOpenAIFilesTestAccount(6092, service.AccountTypeAPIKey, groupID, 2, "https://acc6092.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if call.AccountID == 6091 && strings.Contains(string(call.Body), `"input_audio"`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(audioErrBody))),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(okRespBody))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{accNoAudio, accWithAudio}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-60910000111122223333444455556666"
		makeStagedRecord(t, h, userKey, stagedID)

		audioExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata] audio=present (20.0s)."},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}]}]}`)
		h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
			handled: true,
			res: &service.OpenAIVideoBridgeExpandResult{
				ExpandedBody:         audioExpanded,
				HasAudio:             true,
				FrameCount:           4,
				AudioDurationSec:     20,
				MediaInputTokenFloor: 4*service.OpenAIVideoBridgeTokensPerFrame + 20*service.OpenAIVideoBridgeAudioTokensPerSecond,
			},
		})
		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		calls := upstream.snapshot()
		require.Len(t, calls, 2)
		require.Equal(t, int64(6091), calls[0].AccountID)
		require.Equal(t, int64(6092), calls[1].AccountID)
		require.Contains(t, string(calls[1].Body), `"input_audio"`, "must preserve full audio when another account in the same group supports audio")
		require.True(t, h.gatewayService.AccountHasAudioVideoUnsupported(context.Background(), &accNoAudio))
		require.False(t, h.gatewayService.AccountHasAudioVideoUnsupported(context.Background(), &accWithAudio))
	})

	// 4. Direct non-video pure audio request is NEVER stripped or retried without audio.
	t.Run("direct_non_video_audio_request_returns_400_verbatim", func(t *testing.T) {
		const groupID int64 = 605
		acc := makeOpenAIFilesTestAccount(6051, service.AccountTypeAPIKey, groupID, 1, "https://acc6051.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.Contains(t, string(call.Body), `"input_audio"`, "direct user audio must never be stripped")
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(audioErrBody))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
			cfg.Gateway.VideoBridgeDisableAudio = true
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		directAudioReq := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"transcribe"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}]}]}`)
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", directAudioReq, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "Audio input is not supported")
		require.Len(t, upstream.snapshot(), 1, "direct non-video audio must not retry with stripped audio")
	})

	// 5a. Config switch off (VideoBridgeDropAudioOnUnsupported=false) preserves strict 400 behavior.
	t.Run("drop_audio_flag_off_preserves_400_without_fallback", func(t *testing.T) {
		const groupID int64 = 606
		acc := makeOpenAIFilesTestAccount(6061, service.AccountTypeAPIKey, groupID, 1, "https://acc6061.example")
		upstream := &filesTestUpstream{
			handler: func(_ filesTestUpstreamCall) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(audioErrBody))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeDropAudioOnUnsupported = false
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-60610000111122223333444455556666"
		makeStagedRecord(t, h, userKey, stagedID)
		audioExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata] audio=present (10.0s)."},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}]}]}`)
		h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
			handled: true,
			res: &service.OpenAIVideoBridgeExpandResult{
				ExpandedBody:         audioExpanded,
				HasAudio:             true,
				FrameCount:           4,
				AudioDurationSec:     10,
				MediaInputTokenFloor: 4*service.OpenAIVideoBridgeTokensPerFrame + 10*service.OpenAIVideoBridgeAudioTokensPerSecond,
			},
		})
		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Len(t, upstream.snapshot(), 1)
	})

	// 5b. Force frames-only switch (VideoBridgeDisableAudio=true) skips audio upfront on Attempt 1.
	t.Run("disable_audio_flag_on_omits_audio_upfront", func(t *testing.T) {
		const groupID int64 = 607
		acc := makeOpenAIFilesTestAccount(6071, service.AccountTypeAPIKey, groupID, 1, "https://acc6071.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				require.NotContains(t, string(call.Body), `"input_audio"`)
				require.Contains(t, string(call.Body), service.VideoBridgeAudioDisabledNotice)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(okRespBody))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeDisableAudio = true
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-60710000111122223333444455556666"
		makeStagedRecord(t, h, userKey, stagedID)
		audioExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata] audio=present (15.0s)."},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}]}]}`)
		h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
			handled: true,
			res: &service.OpenAIVideoBridgeExpandResult{
				ExpandedBody:         audioExpanded,
				HasAudio:             true,
				FrameCount:           6,
				AudioDurationSec:     15,
				MediaInputTokenFloor: 6*service.OpenAIVideoBridgeTokensPerFrame + 15*service.OpenAIVideoBridgeAudioTokensPerSecond,
			},
		})
		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, upstream.snapshot(), 1)
		require.Equal(t, 6*service.OpenAIVideoBridgeTokensPerFrame, service.MediaInputTokenFloorFromContext(c.Request.Context()))
	})

	// 6. Client execution:"client" bridge audio fallback + disconnect billing uses frames-only floor (no dropped audio tokens).
	t.Run("client_bridge_audio_fallback_and_disconnect_billing_floor", func(t *testing.T) {
		const groupID int64 = 608
		acc := makeOpenAIFilesTestAccount(6081, service.AccountTypeAPIKey, groupID, 1, "https://acc6081.example")

		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if strings.Contains(string(call.Body), `"input_audio"`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(audioErrBody))),
					}, nil
				}
				pr, pw := io.Pipe()
				go func() {
					_, _ = pw.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Frame answer\"}\n\n"))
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
		cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
		repo := &filesTestAccountRepo{grokCredentialHandlerRepo: &grokCredentialHandlerRepo{accounts: []service.Account{acc}}}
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
		// Mark VideoReadClient unsupported so Turn 3 preemptively enters Client Bridge.
		videoReadClientCtx := service.WithOpenAISIWCRequiredCapabilityMask(context.Background(), service.OpenAISIWCCapabilityVideoReadClient)
		gateway.RecordOpenAISIWCUnsupportedCapability(videoReadClientCtx, &acc, http.StatusBadRequest, []byte(`{"error":{"type":"invalid_request_error","message":"Unsupported tool type: video_read"}}`))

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
		tinyPNG := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
		tinyMP3 := base64.StdEncoding.EncodeToString([]byte("ID3fake-client-mp3-audio-payload"))
		// 2 frames (510 tokens) + 300s audio (9600 tokens) = 10110 tokens before degradation;
		// after stripping audio, floor must drop cleanly to 510 tokens!
		reqBody := []byte(`{
			"model":"gpt-6.3-astra",
			"stream":true,
			"tools":[{"type":"video_read","execution":"client"}],
			"input":[
				{"type":"message","role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip_b"}]},
				{"type":"video_read_call","id":"vrc_b","call_id":"call_rb","execution":"client","video_id":"clip_b","start_seconds":0,"end_seconds":300,"modalities":["frames","audio"]},
				{"type":"video_read_call_output","call_id":"call_rb","execution":"client","status":"completed","output":{
					"frames":[
						{"timestamp_seconds":1,"image_url":"data:image/png;base64,` + tinyPNG + `"},
						{"timestamp_seconds":10,"image_url":"data:image/jpeg;base64,` + tinyPNG + `"}
					],
					"audio":{"audio_url":"data:audio/mpeg;base64,` + tinyMP3 + `","duration_seconds":300}
				}}
			]
		}`)

		c, _ := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)

		require.Eventually(t, func() bool {
			usageMu.Lock()
			defer usageMu.Unlock()
			return len(recordedUsage) > 0
		}, 2*time.Second, 20*time.Millisecond)

		calls := upstream.snapshot()
		require.Len(t, calls, 2)
		require.Contains(t, string(calls[0].Body), `"input_audio"`)
		require.NotContains(t, string(calls[1].Body), `"input_audio"`)
		require.Contains(t, string(calls[1].Body), service.VideoBridgeAudioFallbackNotice)

		framesOnlyFloor := 2 * service.OpenAIVideoBridgeTokensPerFrame
		require.Equal(t, framesOnlyFloor, service.MediaInputTokenFloorFromContext(c.Request.Context()))

		usageMu.Lock()
		defer usageMu.Unlock()
		require.Len(t, recordedUsage, 1, "failed 400 attempt must not create duplicate usage log")
		require.GreaterOrEqual(t, recordedUsage[0].InputTokens, framesOnlyFloor)
		require.Less(t, recordedUsage[0].InputTokens, framesOnlyFloor+300*service.OpenAIVideoBridgeAudioTokensPerSecond, "dropped audio tokens must NOT be billed on frames-only retry disconnect")
		require.Greater(t, recordedUsage[0].OutputTokens, 0)
		// Verify gjson sanity on translated retry body.
		require.True(t, gjson.ValidBytes(calls[1].Body))
	})

	// 7. Mixed bridged video + direct user input_audio retains OpenAISIWCCapabilityAudioVideo
	//    on the frames-only retry context and preserves the user's direct audio part.
	t.Run("mixed_bridged_and_direct_user_audio_retains_AudioVideo_capability_on_retry", func(t *testing.T) {
		const groupID int64 = 610
		acc := makeOpenAIFilesTestAccount(6101, service.AccountTypeAPIKey, groupID, 1, "https://acc6101.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if strings.Contains(string(call.Body), "QlJJREdFRF9BVURJTw==") {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(audioErrBody))),
					}, nil
				}
				// Retry body must drop bridged audio while keeping user's direct input_audio.
				require.Contains(t, string(call.Body), "VVNFUk1FTU8=")
				require.NotContains(t, string(call.Body), "QlJJREdFRF9BVURJTw==")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(okRespBody))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-61010000111122223333444455556666"
		makeStagedRecord(t, h, userKey, stagedID)

		mixedExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Compare with my voice note"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUk1FTU8="},{"type":"input_text","text":"[Video metadata] filename=clip.mp4, audio=present (10.0s)."},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,QlJJREdFRF9BVURJTw=="}]}]}`)
		h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
			handled: true,
			res: &service.OpenAIVideoBridgeExpandResult{
				ExpandedBody:         mixedExpanded,
				HasAudio:             true,
				FrameCount:           1,
				AudioDurationSec:     10,
				MediaInputTokenFloor: service.OpenAIVideoBridgeTokensPerFrame + 10*service.OpenAIVideoBridgeAudioTokensPerSecond,
				GeneratedAudioParts: []service.OpenAIVideoBridgeAudioPartRef{
					{InputIndex: 0, ContentIndex: 4, MetadataPartIndex: 2},
				},
			},
		})
		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUk1FTU8="},{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, upstream.snapshot(), 2)
		require.NotZero(
			t,
			service.OpenAISIWCRequiredCapabilitiesFromContext(c.Request.Context())&service.OpenAISIWCCapabilityAudioVideo,
			"AudioVideo capability requirement must remain set while direct user input_audio stays in body",
		)
	})

	// 8. Audio fallback preserves the request-wide failover budget (does not reset attempts/started).
	t.Run("audio_fallback_preserves_request_wide_failover_budget", func(t *testing.T) {
		prevGuard := currentRetryGuard()
		t.Cleanup(func() { activeRetryGuard.Store(&prevGuard) })
		tightCfg := &config.Config{}
		tightCfg.Gateway.RetryGuard = config.GatewayRetryGuardConfig{
			MaxAttempts:          3,
			LargeBodyMaxAttempts: 3,
			MaxElapsedSeconds:    120,
			BackoffBaseMs:        1,
			BackoffMaxMs:         5,
			RetryAfterEnabled:    false,
		}
		ConfigureRetryGuard(tightCfg)

		const groupID int64 = 611
		acc1 := makeOpenAIFilesTestAccount(6111, service.AccountTypeAPIKey, groupID, 1, "https://acc6111.example")
		acc2 := makeOpenAIFilesTestAccount(6112, service.AccountTypeAPIKey, groupID, 2, "https://acc6112.example")
		upstream := &filesTestUpstream{
			handler: func(call filesTestUpstreamCall) (*http.Response, error) {
				if call.AccountID == 6111 {
					return &http.Response{
						StatusCode: http.StatusBadGateway,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"upstream gateway timeout","type":"server_error"}}`))),
					}, nil
				}
				if strings.Contains(string(call.Body), `"input_audio"`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader([]byte(audioErrBody))),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusBadGateway,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":{"message":"upstream still failing","type":"server_error"}}`))),
				}, nil
			},
		}
		h, _, _ := newOpenAIFilesTestHandler(t, []service.Account{acc1, acc2}, upstream, nil, func(cfg *config.Config) {
			cfg.Gateway.VideoBridgeEnabled = true
			cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
		})
		userKey := makeFilesTestAPIKey(1, 101, groupID, service.PlatformOpenAI, 50.0, nil, nil)
		stagedID := "file-stg-61110000111122223333444455556666"
		makeStagedRecord(t, h, userKey, stagedID)

		audioExpanded := []byte(`{"model":"gpt-6.3-astra","stream":false,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata] audio=present (10.0s)."},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}]}]}`)
		h.gatewayService.SetVideoBridgeExpander(&detailedVideoExpanderStub{
			handled: true,
			res: &service.OpenAIVideoBridgeExpandResult{
				ExpandedBody:         audioExpanded,
				HasAudio:             true,
				FrameCount:           4,
				AudioDurationSec:     10,
				MediaInputTokenFloor: 4*service.OpenAIVideoBridgeTokensPerFrame + 10*service.OpenAIVideoBridgeAudioTokensPerSecond,
			},
		})
		reqBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, stagedID))
		c, rec := newFilesGinContext(http.MethodPost, "/v1/responses", reqBody, "application/json", userKey, nil)
		h.Responses(c)
		require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
		calls := upstream.snapshot()
		require.Len(t, calls, 3, "request-wide MaxAttempts=3 must NOT reset across audio fallback")
		require.Contains(t, string(calls[0].Body), `"input_audio"`)
		require.Contains(t, string(calls[1].Body), `"input_audio"`)
		require.NotContains(t, string(calls[2].Body), `"input_audio"`, "attempt 3 must be the frames-only retry before exhausting budget")
	})
}

type groupScopedVideoAccountRepo struct {
	*filesTestAccountRepo
}

func (r *groupScopedVideoAccountRepo) filterGroup(groupID *int64, platforms []string) []service.Account {
	r.mu.Lock()
	defer r.mu.Unlock()
	allowed := make(map[string]struct{}, len(platforms))
	for _, p := range platforms {
		allowed[p] = struct{}{}
	}
	out := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if acc.Status != service.StatusActive || !acc.Schedulable {
			continue
		}
		if len(allowed) > 0 {
			if _, ok := allowed[acc.Platform]; !ok {
				continue
			}
		}
		if groupID != nil {
			matched := false
			for _, gid := range acc.GroupIDs {
				if gid == *groupID {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, acc)
	}
	return out
}

func (r *groupScopedVideoAccountRepo) ListModelAvailabilityCandidates(_ context.Context, groupID *int64, platforms []string, _ bool) ([]service.Account, error) {
	return r.filterGroup(groupID, platforms), nil
}

func (r *groupScopedVideoAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]service.Account, error) {
	return r.filterGroup(&groupID, []string{platform}), nil
}

func (r *groupScopedVideoAccountRepo) ListSchedulableByGroupIDAndPlatforms(_ context.Context, groupID int64, platforms []string) ([]service.Account, error) {
	return r.filterGroup(&groupID, platforms), nil
}
