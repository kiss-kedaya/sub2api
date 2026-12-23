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
	"github.com/tidwall/sjson"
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

	// 3. Ordinary user message with image + direct input_audio (no bridge header) is NOT stripped.
	imagePlusDirectAudio := []byte(`{
		"model":"gpt-6.3-astra",
		"input":[{
			"type":"message",
			"role":"user",
			"content":[
				{"type":"input_text","text":"Explain this chart and my voice note"},
				{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUkFVRElP"}
			]
		}]
	}`)
	untouchedImgAudio, count, frames, err := StripVideoBridgeInputAudioFromBody(imagePlusDirectAudio, VideoBridgeAudioFallbackNotice)
	require.NoError(t, err)
	require.Equal(t, 0, count)
	require.Equal(t, 0, frames)
	require.Equal(t, string(imagePlusDirectAudio), string(untouchedImgAudio))

	// 4. Mixed request: message 0 is user's image+audio, message 1 is bridged video with audio.
	//    Only message 1's bridged audio is stripped; message 0's direct audio survives verbatim.
	mixedReq := []byte(`{
		"model":"gpt-6.3-astra",
		"input":[
			{
				"type":"message",
				"role":"user",
				"content":[
					{"type":"input_text","text":"My screenshot and voice memo"},
					{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},
					{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUk1FTU8="}
				]
			},
			{
				"type":"message",
				"role":"user",
				"content":[
					{"type":"input_text","text":"[Video metadata] filename=clip.mp4, duration=15.0s, resolution=1280x720, extracted_frames=1, audio=present (15.0s mono 16kHz MP3 attached)."},
					{"type":"input_text","text":"[Frame 00:05.0]"},
					{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},
					{"type":"input_audio","audio_url":"data:audio/mpeg;base64,QlJJREdF"}
				]
			}
		]
	}`)
	mixedStripped, mixedCount, mixedFrames, err := StripVideoBridgeInputAudioFromBody(mixedReq, VideoBridgeAudioFallbackNotice)
	require.NoError(t, err)
	require.Equal(t, 1, mixedCount)
	require.Equal(t, 1, mixedFrames)
	require.Contains(t, string(mixedStripped), "VVNFUk1FTU8=", "user voice memo in ordinary image+audio message must survive")
	require.NotContains(t, string(mixedStripped), "QlJJREdF", "bridged video audio must be stripped")

	// 5. Real LocalFFmpegVideoBridgeExpander merged user message: user direct audio BEFORE and
	//    AFTER input_video_reference in the SAME content[] array must BOTH survive when stripping
	//    via GeneratedAudioParts AND via block-scoped fallback stripping.
	mp4 := makeServiceTestMP4()
	fileID := "file-stg-aaaabbbb111122223333444455556666"
	store := &stubVideoStageStore{blobs: map[string][]byte{fileID: mp4}}
	rec := &OpenAIFileRecord{
		FileID:      fileID,
		Filename:    "merged.mp4",
		Bytes:       int64(len(mp4)),
		StorageMode: OpenAIFileStorageModeGatewayStaged,
		StagedKind:  OpenAIFileStagedKindVideoMP4,
		ChunkCount:  1,
	}
	pinned := &OpenAIFilePinnedResolution{
		Record:          rec,
		Records:         []*OpenAIFileRecord{rec},
		FileIDs:         []string{fileID},
		IsGatewayStaged: true,
	}
	exp := newTestVideoExpander(t, store, 2, 12.0, true, 64, DefaultOpenAIVideoBridgeMaxExpandedBodyBytes)
	mergedUserReq := []byte(`{
		"model":"gpt-6.3-astra",
		"input":[{
			"type":"message",
			"role":"user",
			"content":[
				{"type":"input_text","text":"[Video metadata] audio=present user-authored spoof"},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUkJFRk9SRQ=="},
				{"type":"input_video_reference","execution":"server","file_id":"` + fileID + `"},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUkFGVEVS"}
			]
		}]
	}`)
	expandRes, handled, err := exp.ExpandStagedVideoRequestDetailed(context.Background(), OpenAIFileTenant{UserID: 77}, pinned, mergedUserReq)
	require.NoError(t, err)
	require.True(t, handled)
	require.True(t, expandRes.HasAudio)
	require.Len(t, expandRes.GeneratedAudioParts, 1, "expander must track exact generated bridged audio ref")

	// Exact ref-based stripping preserves BOTH user audio parts (even the one after a spoofed [Video metadata] text!).
	strippedWithRefs, refCount, _, err := StripVideoBridgeInputAudioFromBodyWithRefs(
		expandRes.ExpandedBody,
		VideoBridgeAudioFallbackNotice,
		expandRes.GeneratedAudioParts,
	)
	require.NoError(t, err)
	require.Equal(t, 1, refCount)
	require.Contains(t, string(strippedWithRefs), "VVNFUkJFRk9SRQ==", "leading direct user audio must survive")
	require.Contains(t, string(strippedWithRefs), "VVNFUkFGVEVS", "trailing direct user audio must survive")
	require.NotContains(t, string(strippedWithRefs), base64.StdEncoding.EncodeToString([]byte("ID3fake-mp3-audio-bytes")), "bridge-generated audio must be removed")
	require.Contains(t, string(strippedWithRefs), "audio=omitted ("+VideoBridgeAudioFallbackNotice+")")

	// Block-scoped fallback (no refs) on an ordinary merged user message (without spoofed header)
	// also strips ONLY the bridged audio and preserves both leading and trailing direct user audio.
	ordinaryMerged := []byte(`{
		"model":"gpt-6.3-astra",
		"input":[{
			"type":"message",
			"role":"user",
			"content":[
				{"type":"input_text","text":"Compare my voice notes with this clip"},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUkJFRk9SRQ=="},
				{"type":"input_text","text":"[Video metadata] filename=merged.mp4, duration=12.0s, resolution=1280x720, extracted_frames=1, audio=present (12.0s mono 16kHz MP3 attached)."},
				{"type":"input_text","text":"[Frame 00:02.0]"},
				{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,QlJJREdFRF9BVURJTw=="},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUkFGVEVS"}
			]
		}]
	}`)
	strippedBlock, blockCount, blockFrames, err := StripVideoBridgeInputAudioFromBody(ordinaryMerged, VideoBridgeAudioFallbackNotice)
	require.NoError(t, err)
	require.Equal(t, 1, blockCount)
	require.Equal(t, 1, blockFrames)
	require.Contains(t, string(strippedBlock), "VVNFUkJFRk9SRQ==")
	require.Contains(t, string(strippedBlock), "VVNFUkFGVEVS")
	require.NotContains(t, string(strippedBlock), "QlJJREdFRF9BVURJTw==")

	// 6. Silent video block (audio=none) followed immediately by user direct audio must NOT strip user audio.
	silentPlusDirectAudio := []byte(`{
		"model":"gpt-6.3-astra",
		"input":[{
			"type":"message",
			"role":"user",
			"content":[
				{"type":"input_text","text":"[Video metadata] filename=silent.mp4, duration=10.0s, resolution=1280x720, extracted_frames=1, audio=none."},
				{"type":"input_text","text":"[Frame 00:05.0]"},
				{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},
				{"type":"input_audio","audio_url":"data:audio/mpeg;base64,VVNFUk9OTFk="}
			]
		}]
	}`)
	untouchedSilent, silentCount, _, err := StripVideoBridgeInputAudioFromBody(silentPlusDirectAudio, VideoBridgeAudioFallbackNotice)
	require.NoError(t, err)
	require.Equal(t, 0, silentCount)
	require.Contains(t, string(untouchedSilent), "VVNFUk9OTFk=")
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

func TestAudioRejectionEvidenceIgnoresConservativelyInheritedAudioVideoBit(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	t.Cleanup(resetOpenAIAdvancedSchedulerSettingCacheForTest)

	groupID := int64(905)
	acc := Account{
		ID:          9051,
		Name:        "tool-search-rejecter",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Priority:    1,
		Concurrency: 10,
		GroupIDs:    []int64{groupID},
	}
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	accountRepo := &schedulerTestOpenAIAccountRepo{accounts: []Account{acc}}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.VideoBridgeEnabled = true
	cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
	svc := &OpenAIGatewayService{
		cfg:              cfg,
		accountRepo:      accountRepo,
		rateLimitService: &RateLimitService{settingService: &SettingService{settingRepo: settingRepo}},
	}
	apiKey := &APIKey{GroupID: &groupID}

	// 1. A request carrying both tool_search (HostedTools) and input_audio (AudioVideo)
	//    receives a tool-only codex_unsupported_capability rejection. Capability inference
	//    conservatively retains AudioVideo in the mask, but there is NO audio-rejection evidence.
	toolPlusAudioCtx := WithOpenAISIWCRequiredCapabilityMask(
		context.Background(),
		OpenAISIWCCapabilityHostedTools|OpenAISIWCCapabilityAudioVideo,
	)
	toolOnlyErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"tool 'tool_search' is not supported","type":"invalid_request_error"}}`)
	svc.RecordOpenAISIWCUnsupportedCapability(toolPlusAudioCtx, &acc, http.StatusBadRequest, toolOnlyErr)

	// Conservative routing mask still includes AudioVideo...
	require.NotZero(t, svc.lookupAccountSIWCUnsupportedMask(context.Background(), acc.ID)&OpenAISIWCCapabilityAudioVideo)
	// ...yet all three video-bridge audio-decision sites MUST retain audio!
	require.False(t, svc.AccountHasAudioVideoUnsupported(context.Background(), &acc), "tool-only rejection must not discard audio in agentic sessions")
	preemptOmit, _ := svc.ShouldPreemptivelyDropVideoBridgeAudio(context.Background(), apiKey, "gpt-6.3-astra", "")
	require.False(t, preemptOmit, "tool-only rejection must not preemptively omit video bridge audio")
	require.True(t, svc.HasRemainingAudioCapableAccountInGroup(context.Background(), &groupID, PlatformOpenAI, "gpt-6.3-astra", "", nil), "tool-only rejection must not exclude audio-capable alternative")

	// Ambiguous UnsupportedInput|AudioVideo rejection with "supports text, image, and file input"
	// also lacks unambiguous audio-only rejection evidence.
	ambiguousCtx := WithOpenAISIWCRequiredCapabilityMask(
		context.Background(),
		OpenAISIWCCapabilityUnsupportedInput|OpenAISIWCCapabilityAudioVideo,
	)
	ambiguousErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"User codex supports text, image, and file input.","type":"invalid_request_error"}}`)
	svc.RecordOpenAISIWCUnsupportedCapability(ambiguousCtx, &acc, http.StatusBadRequest, ambiguousErr)
	require.False(t, svc.AccountHasAudioVideoUnsupported(context.Background(), &acc))

	// 2. Once a genuine audio rejection arrives, all three sites activate fallback.
	audioCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityAudioVideo)
	genuineAudioErr := []byte(`{"error":{"message":"Audio input is not supported by this model.","type":"invalid_request_error"}}`)
	svc.RecordOpenAISIWCUnsupportedCapability(audioCtx, &acc, http.StatusBadRequest, genuineAudioErr)

	require.True(t, svc.AccountHasAudioVideoUnsupported(context.Background(), &acc))
	preemptOmit, notice := svc.ShouldPreemptivelyDropVideoBridgeAudio(context.Background(), apiKey, "gpt-6.3-astra", "")
	require.True(t, preemptOmit)
	require.Equal(t, VideoBridgeAudioFallbackNotice, notice)
	require.False(t, svc.HasRemainingAudioCapableAccountInGroup(context.Background(), &groupID, PlatformOpenAI, "gpt-6.3-astra", "", nil))

	// 3. Subsequent audio success heals confirmed audio rejection evidence.
	svc.ObserveOpenAISIWCCapabilitySuccess(audioCtx, &acc)
	require.False(t, svc.AccountHasAudioVideoUnsupported(context.Background(), &acc))
	preemptOmit, _ = svc.ShouldPreemptivelyDropVideoBridgeAudio(context.Background(), apiKey, "gpt-6.3-astra", "")
	require.False(t, preemptOmit)
	require.True(t, svc.HasRemainingAudioCapableAccountInGroup(context.Background(), &groupID, PlatformOpenAI, "gpt-6.3-astra", "", nil))
}

func TestAgenticVideoBridgeRound0PreservesAudioVideoCapabilityForDirectAudio(t *testing.T) {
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
		filename: "direct_audio_mix.mp4",
		fileID:   "file-stg-agenticdirectaudio00001",
	}

	// Build Round-0 body that ALSO carries a direct user input_audio part.
	session := makeAgenticTestSession(t, ext, false, "")
	directAudioBody, err := sjson.SetBytes(session.InitialBody, "input.-1", map[string]any{
		"type": "message",
		"role": "user",
		"content": []map[string]any{
			{"type": "input_text", "text": "Also listen to my direct voice memo"},
			{"type": "input_audio", "audio_url": "data:audio/mpeg;base64,VVNFUkFVRElP"},
		},
	})
	require.NoError(t, err)
	session.InitialBody = directAudioBody

	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.VideoBridgeEnabled = true
	cfg.Gateway.VideoBridgeDropAudioOnUnsupported = true
	svc := &OpenAIGatewayService{cfg: cfg}
	account := &Account{ID: 8810, Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	reqCtx := WithOpenAISIWCRequiredCapabilityMask(context.Background(), OpenAISIWCCapabilityAudioVideo|OpenAISIWCCapabilityMultimodal)
	c, _ := newAgenticTestGinContext(reqCtx, session.InitialBody)

	codexErr := []byte(`{"error":{"code":"codex_unsupported_capability","message":"User codex supports text, image, and file input. Remove unsupported content.","type":"invalid_request_error"}}`)
	var observedRound0Mask OpenAISIWCCapabilityMask
	_, err = svc.runAgenticFFmpegVideoBridgeForAccount(reqCtx, c, account, session, session.InitialBody, func(rCtx context.Context, _ *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
		observedRound0Mask = OpenAISIWCRequiredCapabilitiesFromContext(rCtx)
		svc.RecordOpenAISIWCUnsupportedCapability(rCtx, account, http.StatusBadRequest, codexErr)
		return nil, &UpstreamFailoverError{StatusCode: http.StatusBadRequest, ResponseBody: codexErr}
	})
	require.Error(t, err)
	require.NotZero(t, observedRound0Mask&OpenAISIWCCapabilityAudioVideo, "Round 0 carrying direct user input_audio must keep AudioVideo on roundCtx")
	learnedMask := svc.lookupAccountSIWCUnsupportedMask(context.Background(), account.ID)
	require.NotZero(t, learnedMask&OpenAISIWCCapabilityAudioVideo, "rejection must learn AudioVideo rather than UnsupportedInput")
	require.Zero(t, learnedMask&OpenAISIWCCapabilityUnsupportedInput)

	// Contrast: Round 0 WITHOUT direct user audio strips AudioVideo on roundCtx.
	sessionNoDirect := makeAgenticTestSession(t, ext, false, "")
	c2, _ := newAgenticTestGinContext(reqCtx, sessionNoDirect.InitialBody)
	var noDirectMask OpenAISIWCCapabilityMask
	_, _ = svc.runAgenticFFmpegVideoBridgeForAccount(reqCtx, c2, &Account{ID: 8811, Platform: PlatformOpenAI}, sessionNoDirect, sessionNoDirect.InitialBody, func(rCtx context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
		noDirectMask = OpenAISIWCRequiredCapabilitiesFromContext(rCtx)
		roundC.Header("Content-Type", "application/json")
		roundC.Status(http.StatusOK)
		_, _ = roundC.Writer.Write([]byte(`{"id":"resp_ok","object":"response","status":"completed","output":[{"id":"m1","type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":50,"output_tokens":5}}`))
		return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 50, OutputTokens: 5}}, nil
	})
	require.Zero(t, noDirectMask&OpenAISIWCCapabilityAudioVideo, "Round 0 without direct user audio must clear AudioVideo")
}

func TestAgenticVideoBridgeOversizedContinuationTrimRevertsDroppedMediaFloor(t *testing.T) {
	origCap := openAIVideoAgenticMaxBodyBytes
	t.Cleanup(func() { openAIVideoAgenticMaxBodyBytes = origCap })

	jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0xFF, 0xD9}
	mp3 := []byte("ID3stub-mp3-audio-payload")
	callNum := 0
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
		filename: "trim_floor.mp4",
		fileID:   "file-stg-agentictrimfloor0000001",
		fn: func(_ context.Context, startSec, endSec, _ float64, _ bool, wantAudio bool) (*openaivideo.ExtractedVideoSegment, error) {
			callNum++
			label := openaivideo.FormatFrameTimestamp(startSec + 1)
			if callNum == 2 {
				// Long label pushes actual marshaled nextReq past openAIVideoAgenticMaxBodyBytes
				// even after passing projectedReqBytes+encodedGrowth pre-check, exercising the
				// oversized-continuation trim branch deterministically without allocating 24 MiB.
				label = strings.Repeat("L", 2400)
			}
			seg := &openaivideo.ExtractedVideoSegment{
				StartSec:        startSec,
				EndSec:          endSec,
				FPS:             0.5,
				Frames:          []openaivideo.ExtractedVideoFrame{{TimestampSec: startSec + 1, Label: label, JPEG: jpg}},
				TotalMediaBytes: int64(len(jpg)),
			}
			if wantAudio {
				seg.HasAudio = true
				seg.AudioMP3 = mp3
				seg.AudioDurationSec = endSec - startSec
				seg.TotalMediaBytes += int64(len(mp3))
			}
			return seg, nil
		},
	}

	session := makeAgenticTestSession(t, ext, false, "")
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.VideoBridgeEnabled = true
	svc := &OpenAIGatewayService{cfg: cfg}
	c, rec := newAgenticTestGinContext(context.Background(), session.InitialBody)

	round1ExpectedFloor := OpenAIVideoBridgeTokensPerFrame + 20*OpenAIVideoBridgeAudioTokensPerSecond
	var observedFloors []int
	roundIdx := 0
	_, err := svc.runAgenticFFmpegVideoBridgeForAccount(context.Background(), c, &Account{ID: 8820, Platform: PlatformOpenAI}, session, session.InitialBody, func(rCtx context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
		roundIdx++
		observedFloors = append(observedFloors, MediaInputTokenFloorFromContext(rCtx))
		switch roundIdx {
		case 1:
			// Round 0: request small segment [0, 20) (floor = 255 + 20*32 = 895).
			resp := `{"id":"resp_t0","object":"response","status":"completed","output":[{"id":"fc_t1","type":"function_call","call_id":"call_t1","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":20,\"modalities\":[\"frames\",\"audio\"]}"}],"usage":{"input_tokens":100,"output_tokens":20}}`
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			_, _ = roundC.Writer.Write([]byte(resp))
			return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 100, OutputTokens: 20}}, nil
		case 2:
			// Round 1: tighten body cap just above projectedReqBytes+encodedGrowth so the
			// 2400-byte label pushes full nextReq over cap, forcing the trimmed wind-down.
			openAIVideoAgenticMaxBodyBytes = int64(len(roundBody)) + 2600
			resp := `{"id":"resp_t1","object":"response","status":"completed","output":[{"id":"fc_t2","type":"function_call","call_id":"call_t2","name":"__sub2_video_read","arguments":"{\"start_seconds\":20,\"end_seconds\":120,\"modalities\":[\"frames\",\"audio\"]}"}],"usage":{"input_tokens":950,"output_tokens":20}}`
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			_, _ = roundC.Writer.Write([]byte(resp))
			return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 950, OutputTokens: 20}}, nil
		case 3:
			// Round 2 (trimmed wind-down): dropped Round 1 media MUST NOT inflate the floor!
			require.Contains(t, string(roundBody), "request payload size budget (24 MiB) reached")
			require.NotContains(t, string(roundBody), strings.Repeat("L", 100))
			resp := `{"id":"resp_t2","object":"response","status":"completed","output":[{"id":"msg_t2","type":"message","role":"assistant","content":[{"type":"output_text","text":"Final answer from round 1"}]}],"usage":{"input_tokens":980,"output_tokens":30}}`
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			_, _ = roundC.Writer.Write([]byte(resp))
			return &OpenAIForwardResult{Usage: OpenAIUsage{InputTokens: 980, OutputTokens: 30}}, nil
		default:
			t.Fatalf("unexpected round %d", roundIdx)
			return nil, errors.New("unexpected round")
		}
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, observedFloors, 3)
	require.Equal(t, 0, observedFloors[0])
	require.Equal(t, round1ExpectedFloor, observedFloors[1])
	require.Equal(t, round1ExpectedFloor, observedFloors[2], "trimmed wind-down round must revert dropped segment frame+audio floor")
}

func TestClientVideoBridgeArrayOutputPreservesTextNotesWhenAudioOmitted(t *testing.T) {
	tinyMP3 := base64.StdEncoding.EncodeToString([]byte("ID3fake-client-mp3-audio-payload"))

	// 1. Array-form output with input_text + input_audio (NO frames) under OmitAudio=true:
	//    must strip audio, emit audio_degraded notice, AND preserve all text notes.
	reqWithNotes := []byte(`{
		"model": "gpt-6.3-astra",
		"stream": false,
		"tools": [{"type": "video_read", "execution": "client"}],
		"input": [
			{"type": "message", "role": "user", "content": [{"type": "input_video_reference", "execution": "client", "video_id": "clip_arr"}]},
			{"type": "video_read_call", "id": "vrc_a1", "call_id": "call_arr1", "execution": "client", "video_id": "clip_arr", "start_seconds": 0, "end_seconds": 10, "modalities": ["audio"]},
			{"type": "video_read_call_output", "call_id": "call_arr1", "execution": "client", "status": "completed", "output": [
				{"type": "input_text", "text": "Caption line 1: Speaker introduces agenda"},
				{"type": "input_audio", "audio_url": "data:audio/mpeg;base64,` + tinyMP3 + `", "duration_seconds": 10},
				{"type": "text", "text": "Transcript note 2: Q3 revenue grew 40%"}
			]}
		]
	}`)

	res, err := TranslateInboundClientVideoReadRequestWithOptions(reqWithNotes, ClientVideoBridgeTranslateOptions{
		OmitAudio:       true,
		AudioOmitNotice: VideoBridgeAudioFallbackNotice,
	})
	require.NoError(t, err)
	require.True(t, res.AudioDropped)
	require.False(t, res.HasAudio)
	require.False(t, res.HasFrames)
	require.Equal(t, 0, res.MediaInputTokenFloor)
	require.NotContains(t, string(res.TranslatedBody), `"input_audio"`)
	require.Contains(t, gjson.GetBytes(res.TranslatedBody, "input.2.output").String(), `"audio_degraded":true`)
	require.Contains(t, gjson.GetBytes(res.TranslatedBody, "input.2.output").String(), VideoBridgeAudioFallbackNotice)
	require.Equal(t, "user", gjson.GetBytes(res.TranslatedBody, "input.3.role").String())
	require.Equal(t, int64(2), gjson.GetBytes(res.TranslatedBody, "input.3.content.#").Int())
	require.Equal(t, "Caption line 1: Speaker introduces agenda", gjson.GetBytes(res.TranslatedBody, "input.3.content.0.text").String())
	require.Equal(t, "Transcript note 2: Q3 revenue grew 40%", gjson.GetBytes(res.TranslatedBody, "input.3.content.1.text").String())

	// 2. Array-form output with ONLY input_audio (no text notes, no frames): no empty user message emitted.
	reqAudioOnly := []byte(`{
		"model": "gpt-6.3-astra",
		"stream": false,
		"tools": [{"type": "video_read", "execution": "client"}],
		"input": [
			{"type": "message", "role": "user", "content": [{"type": "input_video_reference", "execution": "client", "video_id": "clip_arr2"}]},
			{"type": "video_read_call", "id": "vrc_a2", "call_id": "call_arr2", "execution": "client", "video_id": "clip_arr2", "start_seconds": 0, "end_seconds": 10, "modalities": ["audio"]},
			{"type": "video_read_call_output", "call_id": "call_arr2", "execution": "client", "status": "completed", "output": [
				{"type": "input_audio", "audio_url": "data:audio/mpeg;base64,` + tinyMP3 + `", "duration_seconds": 10}
			]}
		]
	}`)
	resOnly, err := TranslateInboundClientVideoReadRequestWithOptions(reqAudioOnly, ClientVideoBridgeTranslateOptions{
		OmitAudio:       true,
		AudioOmitNotice: VideoBridgeAudioFallbackNotice,
	})
	require.NoError(t, err)
	require.True(t, resOnly.AudioDropped)
	require.False(t, resOnly.HasAudio)
	require.Equal(t, int64(3), gjson.GetBytes(resOnly.TranslatedBody, "input.#").Int(), "no empty user message should be appended when no text notes exist")
}
