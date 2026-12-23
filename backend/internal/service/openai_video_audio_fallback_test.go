//go:build unit

package service

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestIsOpenAIVideoBridgeUnsupportedAudioError(t *testing.T) {
	require.True(t, IsOpenAIVideoBridgeUnsupportedAudioError(
		http.StatusBadRequest,
		[]byte(`{"error":{"message":"Audio input is not supported by this model.","type":"invalid_request_error"}}`),
	))
	require.True(t, IsOpenAIVideoBridgeUnsupportedAudioError(
		http.StatusBadRequest,
		[]byte(`{"error":{"code":"codex_unsupported_capability","message":"Unsupported content type: input_audio"}}`),
	))
	require.False(t, IsOpenAIVideoBridgeUnsupportedAudioError(
		http.StatusBadRequest,
		[]byte(`{"error":{"code":"audio_too_long","message":"Audio input is not supported because it is too long"}}`),
	))
	require.False(t, IsOpenAIVideoBridgeUnsupportedAudioError(
		http.StatusInternalServerError,
		[]byte(`{"error":{"message":"Audio input is not supported by this model."}}`),
	))
}

func TestStripVideoBridgeInputAudioFromBodyPreservesDirectUserAudio(t *testing.T) {
	// 1. Bridged single-pass payload strips input_audio, rewrites metadata, preserves frames.
	bridged := []byte(`{
		"model":"gpt-6.3-astra",
		"input":[{
			"type":"message",
			"role":"user",
			"content":[
				{"type":"input_text","text":"[Video metadata] filename=demo.mp4, duration=30.0s, resolution=1280x720, extracted_frames=2, audio=present (30.0s mono 16kHz MP3 attached). Sampled frames follow in chronological order with timestamps."},
				{"type":"input_text","text":"[Frame 00:05.0]"},
				{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},
				{"type":"input_text","text":"[Frame 00:20.0]"},
				{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}
			]
		}]
	}`)
	stripped, strippedCount, remainingFrames, err := StripVideoBridgeInputAudioFromBody(bridged, VideoBridgeAudioFallbackNotice)
	require.NoError(t, err)
	require.Equal(t, 1, strippedCount)
	require.Equal(t, 2, remainingFrames)
	require.NotContains(t, string(stripped), `"input_audio"`)
	require.Contains(t, string(stripped), VideoBridgeAudioFallbackNotice)
	require.Contains(t, gjson.GetBytes(stripped, "input.0.content.0.text").String(), "audio=omitted ("+VideoBridgeAudioFallbackNotice+")")

	// 2. Standalone non-video user audio message is NOT stripped.
	directAudio := []byte(`{
		"model":"gpt-6.3-astra",
		"input":[{
			"type":"message",
			"role":"user",
			"content":[
				{"type":"input_text","text":"Transcribe this voice memo"},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}
			]
		}]
	}`)
	untouched, count, frames, err := StripVideoBridgeInputAudioFromBody(directAudio, VideoBridgeAudioFallbackNotice)
	require.NoError(t, err)
	require.Equal(t, 0, count)
	require.Equal(t, 0, frames)
	require.Equal(t, string(directAudio), string(untouched))
}

func TestAgenticVideoBridgeMidLoopAudioFallbackAndAccountMemory(t *testing.T) {
	const audioErrJSON = `{"error":{"message":"Audio input is not supported by this model.","type":"invalid_request_error"}}`

	t.Run("audio_mp4_retries_once_records_capability_and_skips_audio_on_next_turn", func(t *testing.T) {
		var extractWantAudio []bool
		ext := &stubAgenticExtractor{
			probe: openaivideo.VideoProbeInfo{
				DurationSec:      300,
				VideoDurationSec: 300,
				Width:            1280,
				Height:           720,
				AvgFPS:           30,
				VideoCodec:       "h264",
				HasAudio:         true,
				AudioCodec:       "aac",
				AudioDurationSec: 300,
			},
			filename: "keynote.mp4",
			fileID:   "file-stg-agenticaudiofallback0001",
			fn: func(_ context.Context, startSec, endSec, _ float64, wantFrames, wantAudio bool) (*openaivideo.ExtractedVideoSegment, error) {
				extractWantAudio = append(extractWantAudio, wantAudio)
				jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0xFF, 0xD9}
				seg := &openaivideo.ExtractedVideoSegment{
					StartSec:        startSec,
					EndSec:          endSec,
					FPS:             0.5,
					Frames:          []openaivideo.ExtractedVideoFrame{{TimestampSec: startSec + 1, Label: openaivideo.FormatFrameTimestamp(startSec + 1), JPEG: jpg}},
					TotalMediaBytes: int64(len(jpg)),
				}
				if wantAudio {
					seg.HasAudio = true
					seg.AudioMP3 = []byte("ID3stub-mp3-audio")
					seg.AudioDurationSec = endSec - startSec
					seg.TotalMediaBytes += int64(len(seg.AudioMP3))
				}
				return seg, nil
			},
		}
		session := makeAgenticTestSession(t, ext, false, "")
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Gateway.VideoBridgeEnabled = true
		cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
		svc := &OpenAIGatewayService{cfg: cfg}
		account := &Account{ID: 8801, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

		reqCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityAudioVideo|OpenAISIWCCapabilityMultimodal)
		c, rec := newAgenticTestGinContext(reqCtx, session.InitialBody)

		var roundBodies []string
		var observedFloors []int
		callIdx := 0
		res, err := svc.runAgenticFFmpegVideoBridgeForAccount(reqCtx, c, account, session, session.InitialBody, func(rCtx context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
			callIdx++
			roundBodies = append(roundBodies, string(roundBody))
			observedFloors = append(observedFloors, MediaInputTokenFloorFromContext(rCtx))
			switch callIdx {
			case 1:
				// Round 0: model asks for frames + audio on [0, 60)
				resp := `{"id":"resp_r0","object":"response","status":"completed","output":[{"id":"fc_1","type":"function_call","call_id":"call_1","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":60,\"modalities\":[\"frames\",\"audio\"]}"}],"usage":{"input_tokens":120,"output_tokens":30}}`
				roundC.Header("Content-Type", "application/json")
				roundC.Status(http.StatusOK)
				_, _ = roundC.Writer.Write([]byte(resp))
				return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 120, OutputTokens: 30}}, nil
			case 2:
				// Round 1 attempt 1: contains input_audio -> upstream rejects with 400
				require.Contains(t, string(roundBody), `"input_audio"`)
				return nil, &UpstreamFailoverError{
					StatusCode:   http.StatusBadRequest,
					ResponseBody: []byte(audioErrJSON),
				}
			case 3:
				// Round 1 retry (frames-only): NO input_audio, notice present, frames-only floor!
				require.NotContains(t, string(roundBody), `"input_audio"`)
				require.Contains(t, string(roundBody), `"input_image"`)
				require.Contains(t, string(roundBody), VideoBridgeAudioFallbackNotice)
				require.Equal(t, OpenAIVideoBridgeTokensPerFrame, MediaInputTokenFloorFromContext(rCtx), "retry floor must exclude stripped audio tokens")
				// Model asks for second segment [60, 120) still requesting frames + audio
				resp := `{"id":"resp_r1","object":"response","status":"completed","output":[{"id":"fc_2","type":"function_call","call_id":"call_2","name":"__sub2_video_read","arguments":"{\"start_seconds\":60,\"end_seconds\":120,\"modalities\":[\"frames\",\"audio\"]}"}],"usage":{"input_tokens":450,"output_tokens":25}}`
				roundC.Header("Content-Type", "application/json")
				roundC.Status(http.StatusOK)
				_, _ = roundC.Writer.Write([]byte(resp))
				return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 450, OutputTokens: 25}}, nil
			case 4:
				// Round 2: subsequent pagination turn skipped audio extraction completely -> zero 400!
				require.NotContains(t, string(roundBody), `"input_audio"`)
				require.Equal(t, 2*OpenAIVideoBridgeTokensPerFrame, MediaInputTokenFloorFromContext(rCtx))
				resp := `{"id":"resp_r2","object":"response","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Summary from frames"}]}],"usage":{"input_tokens":700,"output_tokens":40}}`
				roundC.Header("Content-Type", "application/json")
				roundC.Status(http.StatusOK)
				_, _ = roundC.Writer.Write([]byte(resp))
				return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 700, OutputTokens: 40}}, nil
			default:
				t.Fatalf("unexpected upstream call #%d", callIdx)
				return nil, errors.New("unexpected call")
			}
		})

		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "Summary from frames")
		require.Equal(t, 4, callIdx, "expected R0 + R1(400) + R1(frames-only retry) + R2(direct frames-only)")
		require.Equal(t, []bool{true, false}, extractWantAudio, "turn 2 must skip FFmpeg audio extraction after audio capability fallback")
		require.True(t, svc.AccountHasAudioVideoUnsupported(context.Background(), account), "account must remember AudioVideo unsupported in SIWC cache")
		require.Zero(t, OpenAISIWCRequiredCapabilitiesFromContext(c.Request.Context())&OpenAISIWCCapabilityAudioVideo, "AudioVideo must be cleared from gin ctx so success observer does not wipe learned bit")

		// Billing accuracy: TurnUsages has ONLY the 3 successful turns (failed 400 not double-counted).
		require.NotNil(t, res)
		require.Len(t, res.TurnUsages, 3)
		require.Equal(t, 120+450+700, res.Usage.InputTokens)
		require.Equal(t, 30+25+40, res.Usage.OutputTokens)
		// Attempt 2 carried audio+frames floor (255 + 60*32 = 2175); retry Attempt 3 carried exact frames-only floor (255).
		require.Equal(t, OpenAIVideoBridgeTokensPerFrame+60*OpenAIVideoBridgeAudioTokensPerSecond, observedFloors[1])
		require.Equal(t, OpenAIVideoBridgeTokensPerFrame, observedFloors[2])

		// Second session on same remembered account skips audio extraction from Round 1 with ZERO 400s!
		extractWantAudio = nil
		session2 := makeAgenticTestSession(t, ext, false, "")
		c2, rec2 := newAgenticTestGinContext(context.Background(), session2.InitialBody)
		calls2 := 0
		_, err2 := svc.runAgenticFFmpegVideoBridgeForAccount(context.Background(), c2, account, session2, session2.InitialBody, func(_ context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
			calls2++
			require.NotContains(t, string(roundBody), `"input_audio"`)
			if calls2 == 1 {
				resp := `{"id":"resp_s2_r0","object":"response","status":"completed","output":[{"id":"fc_s2","type":"function_call","call_id":"call_s2","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":30,\"modalities\":[\"audio\"]}"}],"usage":{"input_tokens":100,"output_tokens":20}}`
				roundC.Header("Content-Type", "application/json")
				roundC.Status(http.StatusOK)
				_, _ = roundC.Writer.Write([]byte(resp))
				return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 100, OutputTokens: 20}}, nil
			}
			resp := `{"id":"resp_s2_r1","object":"response","status":"completed","output":[{"id":"msg_s2","type":"message","role":"assistant","content":[{"type":"output_text","text":"Frames-only second session"}]}],"usage":{"input_tokens":360,"output_tokens":15}}`
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			_, _ = roundC.Writer.Write([]byte(resp))
			return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 360, OutputTokens: 15}}, nil
		})
		require.NoError(t, err2)
		require.Equal(t, http.StatusOK, rec2.Code)
		require.Equal(t, 2, calls2, "remembered account must skip audio immediately with zero 400s")
		require.Equal(t, []bool{false}, extractWantAudio, "audio-only request on remembered account must fall back to frames without extracting audio")
	})

	t.Run("drop_audio_disabled_keeps_original_400_without_retry", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			probe: openaivideo.VideoProbeInfo{
				DurationSec:      300,
				VideoDurationSec: 300,
				Width:            1280,
				Height:           720,
				AvgFPS:           30,
				VideoCodec:       "h264",
				HasAudio:         true,
				AudioCodec:       "aac",
				AudioDurationSec: 300,
			},
			filename: "keynote.mp4",
			fileID:   "file-stg-agenticaudiofallback0002",
		}
		session := makeAgenticTestSession(t, ext, false, "")
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Gateway.VideoBridgeEnabled = true
		cfg.Gateway.VideoBridgeDropAudioOnUnsupported = false
		svc := &OpenAIGatewayService{cfg: cfg}
		c, _ := newAgenticTestGinContext(context.Background(), session.InitialBody)

		calls := 0
		_, err := svc.runAgenticFFmpegVideoBridgeForAccount(context.Background(), c, &Account{ID: 8802, Platform: PlatformOpenAI}, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
			calls++
			if calls == 1 {
				resp := `{"id":"resp_r0","object":"response","status":"completed","output":[{"id":"fc_1","type":"function_call","call_id":"call_1","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":30,\"modalities\":[\"frames\",\"audio\"]}"}],"usage":{"input_tokens":100,"output_tokens":20}}`
				roundC.Header("Content-Type", "application/json")
				roundC.Status(http.StatusOK)
				_, _ = roundC.Writer.Write([]byte(resp))
				return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 100, OutputTokens: 20}}, nil
			}
			return nil, &UpstreamFailoverError{StatusCode: http.StatusBadRequest, ResponseBody: []byte(audioErrJSON)}
		})
		require.Error(t, err)
		require.Equal(t, 2, calls, "must NOT retry when VideoBridgeDropAudioOnUnsupported is false")
	})
}

func TestClientVideoBridgeTranslateWithOmitAudioRecalculatesFloor(t *testing.T) {
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	tinyMP3 := base64.StdEncoding.EncodeToString([]byte("ID3fake-client-mp3-audio-payload"))

	turn3Req := []byte(`{
		"model": "gpt-6.3-astra",
		"stream": false,
		"tools": [{"type": "video_read", "execution": "client"}],
		"input": [
			{"type": "message", "role": "user", "content": [{"type": "input_video_reference", "execution": "client", "video_id": "clip_9"}]},
			{"type": "video_read_call", "id": "vrc_1", "call_id": "call_r1", "execution": "client", "video_id": "clip_9", "start_seconds": 0, "end_seconds": 10, "modalities": ["frames", "audio"]},
			{"type": "video_read_call_output", "call_id": "call_r1", "execution": "client", "status": "completed", "output": {
				"frames": [
					{"timestamp_seconds": 1, "image_url": "data:image/png;base64,` + tinyPNG + `"},
					{"timestamp_seconds": 5, "image_url": "data:image/jpeg;base64,` + tinyPNG + `"}
				],
				"audio": {"audio_url": "data:audio/mpeg;base64,` + tinyMP3 + `", "duration_seconds": 10}
			}}
		]
	}`)

	withAudio, err := TranslateInboundClientVideoReadRequest(turn3Req)
	require.NoError(t, err)
	require.True(t, withAudio.HasAudio)
	require.False(t, withAudio.AudioDropped)
	require.Equal(t, 2*OpenAIVideoBridgeTokensPerFrame+10*OpenAIVideoBridgeAudioTokensPerSecond, withAudio.MediaInputTokenFloor)

	framesOnly, err := TranslateInboundClientVideoReadRequestWithOptions(turn3Req, ClientVideoBridgeTranslateOptions{
		OmitAudio:       true,
		AudioOmitNotice: VideoBridgeAudioFallbackNotice,
	})
	require.NoError(t, err)
	require.False(t, framesOnly.HasAudio)
	require.True(t, framesOnly.AudioDropped)
	require.True(t, framesOnly.HasFrames)
	require.Equal(t, 2, framesOnly.FrameCount)
	require.Equal(t, 2*OpenAIVideoBridgeTokensPerFrame, framesOnly.MediaInputTokenFloor, "audio tokens must not be counted after stripping audio")
	require.NotContains(t, string(framesOnly.TranslatedBody), `"input_audio"`)
	require.Contains(t, string(framesOnly.TranslatedBody), `"input_image"`)
	require.Contains(t, string(framesOnly.TranslatedBody), VideoBridgeAudioFallbackNotice)
	require.True(t, strings.Contains(gjson.GetBytes(framesOnly.TranslatedBody, "input.2.output").String(), `"audio_degraded":true`))
}
