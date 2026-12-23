//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type stubVideoStageStore struct {
	blobs map[string][]byte
	err   error
}

func (s *stubVideoStageStore) Put(_ context.Context, _ OpenAIFileTenant, _ string, _ io.Reader, _ int64, _ time.Duration) (int, string, error) {
	return 0, "", nil
}

func (s *stubVideoStageStore) OpenToWriter(_ context.Context, fileID string, _ int, w io.Writer) error {
	if s.err != nil {
		return s.err
	}
	data, ok := s.blobs[fileID]
	if !ok {
		return ErrOpenAIFileNotFound
	}
	_, err := w.Write(data)
	return err
}

func (s *stubVideoStageStore) Delete(_ context.Context, _ OpenAIFileTenant, _ string, _ int) error {
	return nil
}

func (s *stubVideoStageStore) CheckRateLimit(_ context.Context, _ OpenAIFileTenant) error {
	return nil
}

func makeServiceTestMP4() []byte {
	makeBox := func(t string, payload []byte) []byte {
		out := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
		copy(out[4:8], []byte(t))
		copy(out[8:], payload)
		return out
	}
	ftyp := makeBox("ftyp", append([]byte("isom\x00\x00\x02\x00"), []byte("isommp41")...))
	hdlrPayload := make([]byte, 24)
	copy(hdlrPayload[8:12], []byte("vide"))
	hdlr := makeBox("hdlr", hdlrPayload)
	urlEntry := makeBox("url ", []byte{0, 0, 0, 1})
	drefPayload := make([]byte, 8)
	binary.BigEndian.PutUint32(drefPayload[4:8], 1)
	drefPayload = append(drefPayload, urlEntry...)
	minf := makeBox("minf", makeBox("dinf", makeBox("dref", drefPayload)))
	moov := makeBox("moov", makeBox("trak", makeBox("mdia", append(hdlr, minf...))))
	mdat := makeBox("mdat", []byte("0123456789abcdef"))

	var buf bytes.Buffer
	_, _ = buf.Write(ftyp)
	_, _ = buf.Write(moov)
	_, _ = buf.Write(mdat)
	return buf.Bytes()
}

func newTestVideoExpander(
	t *testing.T,
	store OpenAIVideoStageStore,
	frameCount int,
	durationSec float64,
	hasAudio bool,
	frameBytes int,
	maxExpandedBytes int64,
) *LocalFFmpegVideoBridgeExpander {
	t.Helper()
	if frameBytes < 16 {
		frameBytes = 16
	}
	jpg := make([]byte, frameBytes)
	jpg[0], jpg[1] = 0xFF, 0xD8
	jpg[len(jpg)-2], jpg[len(jpg)-1] = 0xFF, 0xD9

	probeJSON := fmt.Sprintf(
		`{"format":{"duration":"%.2f","nb_streams":1},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"}]}`,
		durationSec,
	)
	if hasAudio {
		probeJSON = fmt.Sprintf(
			`{"format":{"duration":"%.2f","nb_streams":2},"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1280,"height":720,"avg_frame_rate":"30/1"},{"index":1,"codec_type":"audio","codec_name":"aac","duration":"%.2f"}]}`,
			durationSec, durationSec,
		)
	}

	bridge := openaivideo.NewFFmpegBridge(openaivideo.FFmpegBridgeConfig{
		FFmpegPath:           "/usr/bin/ffmpeg",
		FFprobePath:          "/usr/bin/ffprobe",
		BwrapPath:            "/usr/bin/bwrap",
		TempDir:              t.TempDir(),
		MaxConcurrency:       2,
		MaxExpandedBytes:     maxExpandedBytes,
		SkipStartupProbe:     true,
		ForceBwrapAvailable:  true,
		DisableOrphanSweeper: true,
		CommandRunner: func(_ context.Context, cmd *exec.Cmd) error {
			joined := strings.Join(cmd.Args, " ")
			if strings.Contains(joined, "/usr/bin/ffprobe") {
				_, _ = cmd.Stdout.Write([]byte(probeJSON))
				return nil
			}
			for i := 1; i <= frameCount; i++ {
				if err := os.WriteFile(filepath.Join(cmd.Dir, fmt.Sprintf("frame_%02d.jpg", i)), jpg, 0o600); err != nil {
					return err
				}
			}
			if hasAudio {
				return os.WriteFile(filepath.Join(cmd.Dir, "audio.mp3"), []byte("ID3fake-mp3-audio-bytes"), 0o600)
			}
			return nil
		},
	})
	t.Cleanup(func() { _ = bridge.Close() })
	return NewLocalFFmpegVideoBridgeExpanderWithBridge(store, bridge, maxExpandedBytes)
}

func TestComputeVideoBridgeMediaInputTokenFloorCalibration(t *testing.T) {
	require.Equal(t, 8*OpenAIVideoBridgeTokensPerFrame, ComputeVideoBridgeMediaInputTokenFloor(8, false, 0))
	require.Equal(t, 8*255, ComputeVideoBridgeMediaInputTokenFloor(8, false, 120))
	require.Equal(t, 10*255+60*32, ComputeVideoBridgeMediaInputTokenFloor(10, true, 60))
	require.Equal(t, 16*255+600*32, ComputeVideoBridgeMediaInputTokenFloor(16, true, 600))
	// Sub-second audio still enforces minimum 1s audio token floor.
	require.Equal(t, 8*255+32, ComputeVideoBridgeMediaInputTokenFloor(8, true, 0.2))
}

func TestNewLocalFFmpegVideoBridgeExpanderConfigGating(t *testing.T) {
	store := &stubVideoStageStore{}
	// Default disabled -> nil (fail-closed, zero probing).
	cfgOff := &config.Config{}
	require.Nil(t, NewLocalFFmpegVideoBridgeExpander(cfgOff, store))

	// Enabled but mode="upstream" -> nil (local FFmpeg disabled).
	cfgUpstream := &config.Config{
		Gateway: config.GatewayConfig{
			VideoBridgeEnabled: true,
			VideoBridgeMode:    "upstream",
		},
	}
	require.Nil(t, NewLocalFFmpegVideoBridgeExpander(cfgUpstream, store))

	// Enabled but missing binaries -> nil (graceful disable, never panics/blocks).
	cfgMissing := &config.Config{
		Gateway: config.GatewayConfig{
			VideoBridgeEnabled:     true,
			VideoBridgeMode:        "auto",
			VideoBridgeFFmpegPath:  filepath.Join(t.TempDir(), "missing-ffmpeg"),
			VideoBridgeFFprobePath: filepath.Join(t.TempDir(), "missing-ffprobe"),
			VideoBridgeTempDir:     t.TempDir(),
		},
	}
	require.Nil(t, NewLocalFFmpegVideoBridgeExpander(cfgMissing, store))
}

func TestLocalFFmpegVideoBridgeExpanderRewritesNestedAndTopLevelReferences(t *testing.T) {
	mp4 := makeServiceTestMP4()
	fileID := "file-stg-11112222333344445555666677778888"
	store := &stubVideoStageStore{blobs: map[string][]byte{fileID: mp4}}
	rec := &OpenAIFileRecord{
		FileID:        fileID,
		Filename:      "demo.mp4",
		Bytes:         int64(len(mp4)),
		StorageMode:   OpenAIFileStorageModeGatewayStaged,
		StagedKind:    OpenAIFileStagedKindVideoMP4,
		ChunkCount:    1,
		ContentSHA256: "deadbeef",
	}
	pinned := &OpenAIFilePinnedResolution{
		Record:          rec,
		Records:         []*OpenAIFileRecord{rec},
		FileIDs:         []string{fileID},
		IsGatewayStaged: true,
	}
	tenant := OpenAIFileTenant{UserID: 42}

	// 1. Nested inside role:"user" content[] WITH audio + user function tool preserved + tool_choice downgraded.
	expAudio := newTestVideoExpander(t, store, 10, 60.0, true, 128, DefaultOpenAIVideoBridgeMaxExpandedBodyBytes)
	bodyNested := []byte(fmt.Sprintf(`{
		"model":"gpt-6.3-astra",
		"instructions":"Keep system prompt order intact",
		"tools":[
			{"type":"video_read","execution":"server"},
			{"type":"function","name":"get_weather","parameters":{"type":"object"}}
		],
		"tool_choice":{"type":"video_read"},
		"input":[{
			"role":"user",
			"content":[
				{"type":"input_text","text":"Describe this clip"},
				{"type":"input_video_reference","execution":"server","file_id":%q}
			]
		}]
	}`, fileID))

	res, handled, err := expAudio.ExpandStagedVideoRequestDetailed(context.Background(), tenant, pinned, bodyNested)
	require.NoError(t, err)
	require.True(t, handled)
	require.NotNil(t, res)
	require.True(t, res.HasAudio)
	require.Equal(t, 10, res.FrameCount)
	require.Equal(t, 10*255+60*32, res.MediaInputTokenFloor)

	// Verify instructions preserved, video_read stripped, function tool preserved, tool_choice="auto".
	require.Equal(t, "Keep system prompt order intact", gjson.GetBytes(res.ExpandedBody, "instructions").String())
	require.Equal(t, int64(1), gjson.GetBytes(res.ExpandedBody, "tools.#").Int())
	require.Equal(t, "get_weather", gjson.GetBytes(res.ExpandedBody, "tools.0.name").String())
	require.Equal(t, "auto", gjson.GetBytes(res.ExpandedBody, "tool_choice").String())
	require.False(t, HasOpenAIServerVideoReadRequest(res.ExpandedBody))
	require.False(t, strings.Contains(string(res.ExpandedBody), fileID))

	// Verify content array has: original text + metadata text + 10*(frame label + input_image) + 1 input_audio = 23 parts.
	content := gjson.GetBytes(res.ExpandedBody, "input.0.content")
	require.Equal(t, int64(23), content.Get("#").Int())
	require.Equal(t, "Describe this clip", content.Get("0.text").String())
	require.Contains(t, content.Get("1.text").String(), "[Video metadata]")
	require.Contains(t, content.Get("2.text").String(), "[Frame ")
	require.True(t, strings.HasPrefix(content.Get("3.image_url").String(), "data:image/jpeg;base64,"))
	require.Equal(t, "input_audio", content.Get("22.type").String())
	require.True(t, strings.HasPrefix(content.Get("22.audio_url").String(), "data:audio/mpeg;base64,"))

	// 2. Top-level input_video_reference WITHOUT audio + tools=[video_read] + tool_choice="required" -> both removed!
	expSilent := newTestVideoExpander(t, store, 8, 10.0, false, 128, DefaultOpenAIVideoBridgeMaxExpandedBodyBytes)
	bodyTop := []byte(fmt.Sprintf(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"server"}],
		"tool_choice":"required",
		"input":[
			{"type":"input_video_reference","execution":"server","file_id":%q},
			{"role":"user","content":"What happened?"}
		]
	}`, fileID))

	res2, handled2, err2 := expSilent.ExpandStagedVideoRequestDetailed(context.Background(), tenant, pinned, bodyTop)
	require.NoError(t, err2)
	require.True(t, handled2)
	require.False(t, res2.HasAudio)
	require.Equal(t, 8*255, res2.MediaInputTokenFloor)
	require.False(t, gjson.GetBytes(res2.ExpandedBody, "tools").Exists())
	require.False(t, gjson.GetBytes(res2.ExpandedBody, "tool_choice").Exists())
	require.Equal(t, "user", gjson.GetBytes(res2.ExpandedBody, "input.0.role").String())
	require.NotContains(t, string(res2.ExpandedBody), "input_audio")
	// Verify SIWC capability mask on silent expanded body has Multimodal ONLY (no VideoRead, HostedTools, AudioVideo).
	siwcSilent := ExtractOpenAISIWCRequiredCapabilities(res2.ExpandedBody)
	require.NotZero(t, siwcSilent&OpenAISIWCCapabilityMultimodal)
	require.Zero(t, siwcSilent&(OpenAISIWCCapabilityVideoRead|OpenAISIWCCapabilityHostedTools|OpenAISIWCCapabilityAudioVideo))

	// 3. Unicode-escaped keys ("to\u006fls", "in\u0070ut") cannot bypass stripping or expansion!
	bodyEscaped := []byte(fmt.Sprintf(`{
		"model":"gpt-6.3-astra",
		"to\u006fls":[{"type":"video_read","execution":"server"}],
		"tool_choice":{"type":"video_read"},
		"in\u0070ut":[{"type":"input_video_reference","execution":"server","file_id":%q}]
	}`, fileID))
	res3, handled3, err3 := expSilent.ExpandStagedVideoRequestDetailed(context.Background(), tenant, pinned, bodyEscaped)
	require.NoError(t, err3)
	require.True(t, handled3)
	require.False(t, gjson.GetBytes(res3.ExpandedBody, "tools").Exists())
	require.False(t, gjson.GetBytes(res3.ExpandedBody, "tool_choice").Exists())
	require.NotContains(t, string(res3.ExpandedBody), fileID)
}

func TestLocalFFmpegVideoBridgeExpanderRejectionsAndErrorMapping(t *testing.T) {
	mp4 := makeServiceTestMP4()
	fileID := "file-stg-aaaabbbbccccddddeeeeffff00001111"
	rec := &OpenAIFileRecord{
		FileID:      fileID,
		Filename:    "clip.mp4",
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
	tenant := OpenAIFileTenant{UserID: 7}

	// 1. Staged file referenced via input_file (not input_video_reference) -> deterministic 400.
	exp := newTestVideoExpander(t, &stubVideoStageStore{blobs: map[string][]byte{fileID: mp4}}, 8, 5.0, false, 64, DefaultOpenAIVideoBridgeMaxExpandedBodyBytes)
	badRefBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_file","file_id":%q}]}]}`, fileID))
	_, handled, err := exp.ExpandStagedVideoRequestDetailed(context.Background(), tenant, pinned, badRefBody)
	require.False(t, handled)
	var routeErr *OpenAIFileRoutingError
	require.ErrorAs(t, err, &routeErr)
	require.Equal(t, http.StatusBadRequest, routeErr.Status)

	// 2. Expanded body exceeds max cap -> deterministic 400 before full allocation (CWE-770).
	expSmallCap := newTestVideoExpander(t, &stubVideoStageStore{blobs: map[string][]byte{fileID: mp4}}, 8, 5.0, false, 512, 1024)
	validBody := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","input":[{"type":"input_video_reference","execution":"server","file_id":%q}]}`, fileID))
	_, _, err = expSmallCap.ExpandStagedVideoRequestDetailed(context.Background(), tenant, pinned, validBody)
	require.ErrorAs(t, err, &routeErr)
	require.Equal(t, http.StatusBadRequest, routeErr.Status)
	require.ErrorIs(t, err, openaivideo.ErrVideoExpandedBodyTooLarge)

	// 2b. Repeated nested references whose single expansion fits under cap, but combined expansion exceeds cap.
	expMultiCap := newTestVideoExpander(t, &stubVideoStageStore{blobs: map[string][]byte{fileID: mp4}}, 8, 5.0, false, 512, 9500)
	singleNested := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_video_reference","execution":"server","file_id":%q}]}]}`, fileID))
	singleRes, singleOK, singleErr := expMultiCap.ExpandStagedVideoRequestDetailed(context.Background(), tenant, pinned, singleNested)
	require.NoError(t, singleErr)
	require.True(t, singleOK)
	require.LessOrEqual(t, int64(len(singleRes.ExpandedBody)), int64(9500))

	tripleNested := []byte(fmt.Sprintf(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[`+
		`{"type":"input_video_reference","execution":"server","file_id":%q},`+
		`{"type":"input_video_reference","execution":"server","file_id":%q},`+
		`{"type":"input_video_reference","execution":"server","file_id":%q}`+
		`]}]}`, fileID, fileID, fileID))
	_, _, err = expMultiCap.ExpandStagedVideoRequestDetailed(context.Background(), tenant, pinned, tripleNested)
	require.ErrorAs(t, err, &routeErr)
	require.Equal(t, http.StatusBadRequest, routeErr.Status)
	require.ErrorIs(t, err, openaivideo.ErrVideoExpandedBodyTooLarge)

	// 3. Expired staged chunks -> 404 file_not_found.
	expMissing := newTestVideoExpander(t, &stubVideoStageStore{blobs: map[string][]byte{}}, 8, 5.0, false, 64, DefaultOpenAIVideoBridgeMaxExpandedBodyBytes)
	_, _, err = expMissing.ExpandStagedVideoRequestDetailed(context.Background(), tenant, pinned, validBody)
	require.ErrorAs(t, err, &routeErr)
	require.Equal(t, http.StatusNotFound, routeErr.Status)
	require.Equal(t, "file_not_found", routeErr.Code)

	// 4. Busy error mapping includes HTTP 503 + Retry-After: 5.
	busyMapped := mapVideoBridgeExtractError(fileID, openaivideo.ErrVideoBridgeBusy)
	require.ErrorAs(t, busyMapped, &routeErr)
	require.Equal(t, http.StatusServiceUnavailable, routeErr.Status)
	require.Equal(t, 5, routeErr.RetryAfterSeconds)
}

func TestStripServerVideoReadToolsAndToolChoiceSanitization(t *testing.T) {
	// 1. Keep user function tool, strip server video_read, downgrade tool_choice={"type":"video_read"} -> "auto".
	body1 := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[
			{"type":"video_read","execution":"server"},
			{"type":"function","name":"lookup_order","parameters":{"type":"object"}}
		],
		"tool_choice":{"type":"video_read"},
		"input":[{"role":"user","content":"hi"}]
	}`)
	out1, err := stripServerVideoReadToolsAndChoice(body1)
	require.NoError(t, err)
	require.Equal(t, int64(1), gjson.GetBytes(out1, "tools.#").Int())
	require.Equal(t, "lookup_order", gjson.GetBytes(out1, "tools.0.name").String())
	require.Equal(t, "auto", gjson.GetBytes(out1, "tool_choice").String())

	// 2. Only video_read tool + tool_choice="required" -> both tools and tool_choice deleted.
	body2 := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"server"}],
		"tool_choice":"required",
		"input":[{"role":"user","content":"hi"}]
	}`)
	out2, err := stripServerVideoReadToolsAndChoice(body2)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(out2, "tools").Exists())
	require.False(t, gjson.GetBytes(out2, "tool_choice").Exists())

	// 3. Function tool remains + tool_choice="required" -> preserve "required".
	body3 := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"server"},{"type":"function","name":"fn1"}],
		"tool_choice":"required",
		"input":[{"role":"user","content":"hi"}]
	}`)
	out3, err := stripServerVideoReadToolsAndChoice(body3)
	require.NoError(t, err)
	require.Equal(t, int64(1), gjson.GetBytes(out3, "tools.#").Int())
	require.Equal(t, "required", gjson.GetBytes(out3, "tool_choice").String())

	// 4. allowed_tools referencing video_read -> cleaned cleanly.
	body4 := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"server"}],
		"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"video_read"}]},
		"input":[{"role":"user","content":"hi"}]
	}`)
	out4, err := stripServerVideoReadToolsAndChoice(body4)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(out4, "tools").Exists())
	require.False(t, gjson.GetBytes(out4, "tool_choice").Exists())
}

func TestMediaInputTokenFloorPreauthAndIncompleteBillingZeroUnderbilling(t *testing.T) {
	// Construct an expanded video body with large base64 image + audio data URIs.
	// Without MediaInputTokenFloor, base64 folding yields only ~40 text tokens.
	largeB64 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xAB}, 32768))
	expandedBody := []byte(`{"model":"gpt-6.3-astra","stream":true,"input":[{"role":"user","content":[` +
		`{"type":"input_text","text":"[Video metadata] clip.mp4"},` +
		`{"type":"input_text","text":"[Frame 00:05.0]"},` +
		`{"type":"input_image","image_url":"data:image/jpeg;base64,` + largeB64 + `"},` +
		`{"type":"input_audio","audio_url":"data:audio/mpeg;base64,` + largeB64 + `"}` +
		`]}]}`)

	// Baseline without floor confirms base64 is folded to small text estimate.
	baselineTokens, err := estimateIncompleteResponsesInput(expandedBody, "gpt-6.3-astra")
	require.NoError(t, err)
	require.Less(t, baselineTokens, 200)

	const mediaFloor = 23280 // 16 frames * 255 + 600s audio * 32
	ctx := WithMediaInputTokenFloor(context.Background(), mediaFloor)

	// 1. Balance preauthorization (PREAUTH=true) includes MediaInputTokenFloor.
	preauthEst := EstimateBalancePreauthorizationTokensForContext(ctx, expandedBody)
	require.GreaterOrEqual(t, preauthEst.InputTokens, mediaFloor+baselineTokens)

	// 2. Streaming disconnect / ErrBalanceWithholdingFailed without precomputed tokens.
	streamRes := &openaiStreamingResult{
		usage:                  &OpenAIUsage{},
		incompleteStream:       true,
		clientDisconnect:       true,
		incompleteOutputTokens: 12,
	}
	applyIncompleteOpenAIStreamUsageWithCapForContext(ctx, &Account{ID: 7}, streamRes, expandedBody, 0, false, 4096, "gpt-6.3-astra", ErrBalanceWithholdingFailed)
	require.GreaterOrEqual(t, streamRes.usage.InputTokens, mediaFloor+baselineTokens)
	require.Equal(t, 12, streamRes.usage.OutputTokens)

	// 3. Precomputed path (after PushServiceRequestBodyRelease freed body) also preserves floor.
	precomputed, err := estimateIncompleteResponsesInputForContext(ctx, expandedBody, "gpt-6.3-astra")
	require.NoError(t, err)
	require.GreaterOrEqual(t, precomputed, mediaFloor+baselineTokens)
	streamRes2 := &openaiStreamingResult{
		usage:            &OpenAIUsage{},
		incompleteStream: true,
		clientDisconnect: true,
	}
	applyIncompleteOpenAIStreamUsageWithCapForContext(ctx, &Account{ID: 7}, streamRes2, nil, precomputed, true, 4096, "gpt-6.3-astra", context.Canceled)
	require.Equal(t, precomputed, streamRes2.usage.InputTokens)

	// 4. Defensive guard: even if caller passed low precomputed without floor, floor still holds.
	usageLowPre := &OpenAIUsage{}
	fillIncompleteStreamUsageWithCapForContext(ctx, usageLowPre, 0, nil, 30, true, 4096, false, incompleteProtocolOpenAIResponses, "gpt-6.3-astra")
	require.Equal(t, mediaFloor, usageLowPre.InputTokens)

	// 5. Client-gone helper uses gin request context's MediaInputTokenFloor.
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	gone := newClientGoneOpenAIForwardResult(c, &Account{ID: 7}, expandedBody, "gpt-6.3-astra", "gpt-6.3-astra", "gpt-6.3-astra", nil, true, time.Now())
	require.NotNil(t, gone)
	require.GreaterOrEqual(t, gone.Usage.InputTokens, mediaFloor+baselineTokens)

	// 6. Delivered output with upstream input_tokens=0 fallback enforces MediaInputTokenFloor.
	zeroInUsage := &OpenAIUsage{OutputTokens: 25}
	fillDeliveredOpenAIOutputAndZeroInputUsageForContext(ctx, zeroInUsage, 0, expandedBody, 0, false, 4096, incompleteProtocolOpenAIResponses, "gpt-6.3-astra")
	require.GreaterOrEqual(t, zeroInUsage.InputTokens, mediaFloor+baselineTokens)
}

func TestForwardGrokResponsesSuccessZeroInputAppliesMediaInputTokenFloor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	largeB64 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xCD}, 16384))
	const mediaFloor = 14000

	for _, stream := range []bool{true, false} {
		name := "non_stream"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			reqBody := []byte(fmt.Sprintf(`{"model":"grok-4","stream":%t,"input":[{"role":"user","content":[{"type":"input_text","text":"[Video metadata]"},{"type":"input_image","image_url":"data:image/jpeg;base64,%s"}]}]}`, stream, largeB64))
			upstream := &grokResponsesZeroInputUpstream{stream: stream}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			svc := NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, NewBillingService(cfg, nil), nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil)
			account := &Account{
				ID:          88,
				Name:        "grok-test",
				Platform:    PlatformGrok,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{
					"api_key":  "test-grok-cred",
					"base_url": "https://api.x.ai",
				},
			}

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			ctx := WithMediaInputTokenFloor(context.Background(), mediaFloor)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody)).WithContext(ctx)

			res, err := svc.forwardGrokResponses(ctx, c, account, reqBody, "grok-4", stream, time.Now())
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, 18, res.Usage.OutputTokens)
			require.GreaterOrEqual(t, res.Usage.InputTokens, mediaFloor, "Grok %s success with input_tokens=0 must apply MediaInputTokenFloor", name)
		})
	}
}

type grokResponsesZeroInputUpstream struct {
	stream bool
}

func (u *grokResponsesZeroInputUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	if u.stream {
		sse := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"video summary\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_grok_stream\",\"object\":\"response\",\"model\":\"grok-4\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"video summary\"}]}],\"usage\":{\"input_tokens\":0,\"output_tokens\":18}}}\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	}
	jsonResp := `{"id":"resp_grok_sync","object":"response","model":"grok-4","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"video summary"}]}],"usage":{"input_tokens":0,"output_tokens":18}}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(jsonResp)),
	}, nil
}

func (u *grokResponsesZeroInputUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}
