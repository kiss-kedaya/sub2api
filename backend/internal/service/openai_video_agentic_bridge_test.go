//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type stubAgenticExtractor struct {
	probe      openaivideo.VideoProbeInfo
	filename   string
	fileID     string
	calls      int
	lastStarts []float64
	lastEnds   []float64
	fn         func(ctx context.Context, startSec, endSec, fps float64, wantFrames, wantAudio bool) (*openaivideo.ExtractedVideoSegment, error)
	closed     bool
}

func (s *stubAgenticExtractor) Probe() openaivideo.VideoProbeInfo { return s.probe }
func (s *stubAgenticExtractor) Filename() string                  { return s.filename }
func (s *stubAgenticExtractor) FileID() string                    { return s.fileID }
func (s *stubAgenticExtractor) Close() error                      { s.closed = true; return nil }
func (s *stubAgenticExtractor) ExtractSegment(ctx context.Context, startSec, endSec, fps float64, wantFrames, wantAudio bool) (*openaivideo.ExtractedVideoSegment, error) {
	s.calls++
	s.lastStarts = append(s.lastStarts, startSec)
	s.lastEnds = append(s.lastEnds, endSec)
	if s.fn != nil {
		return s.fn(ctx, startSec, endSec, fps, wantFrames, wantAudio)
	}
	jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0xFF, 0xD9}
	seg := &openaivideo.ExtractedVideoSegment{
		StartSec: startSec,
		EndSec:   endSec,
		FPS:      0.5,
		Frames: []openaivideo.ExtractedVideoFrame{
			{TimestampSec: startSec + 1, Label: openaivideo.FormatFrameTimestamp(startSec + 1), JPEG: jpg},
		},
		TotalMediaBytes: int64(len(jpg)),
	}
	if wantAudio && s.probe.HasAudio {
		seg.HasAudio = true
		seg.AudioMP3 = []byte("ID3stub-mp3-audio")
		seg.AudioDurationSec = endSec - startSec
		seg.TotalMediaBytes += int64(len(seg.AudioMP3))
	}
	return seg, nil
}

func newAgenticTestGinContext(ctx context.Context, body []byte) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	return c, rec
}

func makeAgenticTestSession(t *testing.T, ext *stubAgenticExtractor, stream bool, extraTools string) *OpenAIVideoAgenticSession {
	t.Helper()
	toolsJSON := `[{"type":"video_read","execution":"server"}]`
	if extraTools != "" {
		toolsJSON = fmt.Sprintf(`[{"type":"video_read","execution":"server"},%s]`, extraTools)
	}
	origBody := []byte(fmt.Sprintf(`{
		"model":"gpt-6.3-astra",
		"stream":%t,
		"tools":%s,
		"input":[{"role":"user","content":[
			{"type":"input_text","text":"Summarize the keynote video"},
			{"type":"input_video_reference","execution":"server","file_id":%q}
		]}]
	}`, stream, toolsJSON, ext.fileID))
	rec := &OpenAIFileRecord{
		FileID:      ext.fileID,
		Filename:    ext.filename,
		StorageMode: OpenAIFileStorageModeGatewayStaged,
		StagedKind:  OpenAIFileStagedKindVideoMP4,
	}
	initialBody, err := PrepareAgenticVideoInitialRequest(origBody, rec, ext.probe)
	require.NoError(t, err)
	return &OpenAIVideoAgenticSession{
		Extractor:   ext,
		InitialBody: initialBody,
		OriginalRaw: origBody,
		HasAudio:    ext.probe.HasAudio,
	}
}

func TestAgenticVideoBridgeStreamingMultiTurnStitchingAndTurnUsages(t *testing.T) {
	ext := &stubAgenticExtractor{
		fileID:   "file-stg-aaaa1111bbbb2222cccc3333dddd4444",
		filename: "keynote.mp4",
		probe: openaivideo.VideoProbeInfo{
			DurationSec:      300,
			Width:            1280,
			Height:           720,
			AvgFPS:           30,
			VideoCodec:       "h264",
			HasAudio:         true,
			AudioCodec:       "aac",
			AudioDurationSec: 300,
		},
	}
	session := makeAgenticTestSession(t, ext, true, `{"type":"function","name":"lookup_note","parameters":{"type":"object"}}`)

	// Verify Round-0 body injects ffprobe metadata, replaces video_read with
	// __sub2_video_read, preserves user function tool, and adds encrypted reasoning.
	require.Contains(t, string(session.InitialBody), "duration=300.00s")
	require.Equal(t, openAIVideoAgenticToolName, gjson.GetBytes(session.InitialBody, "tools.0.name").String())
	require.Equal(t, "lookup_note", gjson.GetBytes(session.InitialBody, "tools.1.name").String())
	require.Contains(t, gjson.GetBytes(session.InitialBody, "include").Raw, "reasoning.encrypted_content")

	var capturedRoundBodies [][]byte
	round := 0
	svc := &OpenAIGatewayService{}
	c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

	res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
		capturedRoundBodies = append(capturedRoundBodies, append([]byte(nil), roundBody...))
		cur := round
		round++
		roundC.Header("Content-Type", "text/event-stream")
		roundC.Status(http.StatusOK)

		switch cur {
		case 0:
			// Round 0: encrypted reasoning + __sub2_video_read call (0..30s)
			sse := strings.Join([]string{
				`event: response.created`,
				`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_long_1","status":"in_progress","tools":[{"type":"function","name":"__sub2_video_read"}]}}`,
				``,
				`event: response.output_item.added`,
				`data: {"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc_blob_round0","summary":[]}}`,
				``,
				`event: response.output_item.done`,
				`data: {"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc_blob_round0","summary":[]}}`,
				``,
				`event: response.output_item.added`,
				`data: {"type":"response.output_item.added","sequence_number":3,"output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_seg_1","name":"__sub2_video_read","arguments":""}}`,
				``,
				`event: response.function_call_arguments.delta`,
				`data: {"type":"response.function_call_arguments.delta","sequence_number":4,"output_index":1,"item_id":"fc_1","delta":"{\"start_seconds\":0,\"end_seconds\":30,\"modalities\":[\"frames\",\"audio\"]}"}`,
				``,
				`event: response.output_item.done`,
				`data: {"type":"response.output_item.done","sequence_number":5,"output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_seg_1","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":30,\"modalities\":[\"frames\",\"audio\"]}"}}`,
				``,
				`event: response.completed`,
				`data: {"type":"response.completed","sequence_number":6,"response":{"id":"resp_long_1","status":"completed","output":[{"id":"rs_1","type":"reasoning","encrypted_content":"enc_blob_round0","summary":[]},{"id":"fc_1","type":"function_call","call_id":"call_seg_1","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":30,\"modalities\":[\"frames\",\"audio\"]}"}],"usage":{"input_tokens":150000,"output_tokens":60}}}`,
				``,
			}, "\n") + "\n"
			_, _ = roundC.Writer.Write([]byte(sse))
			return &OpenAIForwardResult{
				Model: "gpt-6.3-astra",
				Usage: OpenAIUsage{InputTokens: 150000, OutputTokens: 60},
			}, nil

		case 1:
			// Round 1: final text answer streamed directly to client.
			sse := strings.Join([]string{
				`event: response.created`,
				`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_long_2","status":"in_progress"}}`,
				``,
				`event: response.output_item.added`,
				`data: {"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"msg_final","type":"message","role":"assistant","content":[]}}`,
				``,
				`event: response.output_text.delta`,
				`data: {"type":"response.output_text.delta","sequence_number":2,"output_index":0,"item_id":"msg_final","content_index":0,"delta":"The speaker introduces the roadmap."}`,
				``,
				`event: response.output_item.done`,
				`data: {"type":"response.output_item.done","sequence_number":3,"output_index":0,"item":{"id":"msg_final","type":"message","role":"assistant","content":[{"type":"output_text","text":"The speaker introduces the roadmap."}]}}`,
				``,
				`event: response.completed`,
				`data: {"type":"response.completed","sequence_number":4,"response":{"id":"resp_long_2","status":"completed","output":[{"id":"msg_final","type":"message","role":"assistant","content":[{"type":"output_text","text":"The speaker introduces the roadmap."}]}],"usage":{"input_tokens":160000,"output_tokens":40}}}`,
				``,
				`data: [DONE]`,
				``,
			}, "\n") + "\n"
			_, _ = roundC.Writer.Write([]byte(sse))
			return &OpenAIForwardResult{
				Model: "gpt-6.3-astra",
				Usage: OpenAIUsage{InputTokens: 160000, OutputTokens: 40},
			}, nil
		default:
			return nil, errors.New("unexpected extra round")
		}
	})

	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, 1, ext.calls)
	require.Len(t, capturedRoundBodies, 2)

	// Verify Round 1 replay contains: encrypted reasoning, function_call, short JSON
	// function_call_output, and adjacent role:"user" input_image + input_audio message.
	r1Input := gjson.GetBytes(capturedRoundBodies[1], "input").Array()
	var sawReasoning, sawFCO, sawUserImage, sawUserAudio bool
	for _, it := range r1Input {
		switch it.Get("type").String() {
		case "reasoning":
			if it.Get("encrypted_content").String() == "enc_blob_round0" {
				sawReasoning = true
			}
		case "function_call_output":
			if it.Get("call_id").String() == "call_seg_1" {
				sawFCO = true
				require.NotContains(t, it.Get("output").String(), "data:image/", "media must be placed in adjacent user message, not inside function_call_output")
			}
		case "message":
			if it.Get("role").String() == "user" {
				for _, p := range it.Get("content").Array() {
					if p.Get("type").String() == "input_image" {
						sawUserImage = true
					}
					if p.Get("type").String() == "input_audio" {
						sawUserAudio = true
					}
				}
			}
		}
	}
	require.True(t, sawReasoning, "encrypted reasoning must be replayed")
	require.True(t, sawFCO, "function_call_output must be replayed")
	require.True(t, sawUserImage, "extracted JPEG frames must follow in adjacent user message")
	require.True(t, sawUserAudio, "extracted MP3 audio must follow in adjacent user message")

	// Verify stitched SSE stream invariants:
	// - zero leakage of internal __sub2_video_read name
	// - strictly monotonic sequence_number starting at 0
	// - continuous output_index (0: reasoning, 1: video_read_call, 2: message)
	// - single response.created and single response.completed
	bodyStr := rec.Body.String()
	require.NotContains(t, bodyStr, openAIVideoAgenticToolName, "internal tool name must never leak to client SSE")
	var (
		seqs            []int
		createdCount    int
		completedCount  int
		finalOutput     gjson.Result
		textDeltaOutIdx = -1
	)
	for _, block := range strings.Split(bodyStr, "\n\n") {
		for _, line := range strings.Split(block, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			payload := strings.TrimPrefix(line, "data: ")
			if payload == "[DONE]" {
				continue
			}
			require.True(t, gjson.Valid(payload), payload)
			evType := gjson.Get(payload, "type").String()
			seqs = append(seqs, int(gjson.Get(payload, "sequence_number").Int()))
			if evType == "response.created" {
				createdCount++
			}
			if evType == "response.output_text.delta" {
				textDeltaOutIdx = int(gjson.Get(payload, "output_index").Int())
			}
			if evType == "response.completed" {
				completedCount++
				finalOutput = gjson.Get(payload, "response.output")
			}
		}
	}
	require.Equal(t, 1, createdCount)
	require.Equal(t, 1, completedCount)
	require.Equal(t, 2, textDeltaOutIdx, "final message must remap output_index right after video_read_call")
	for i, s := range seqs {
		require.Equal(t, i, s, "sequence_number must be strictly contiguous 0..N-1")
	}
	require.Equal(t, "reasoning", finalOutput.Get("0.type").String())
	require.Equal(t, "video_read_call", finalOutput.Get("1.type").String())
	require.Equal(t, "completed", finalOutput.Get("1.status").String())
	require.Equal(t, "message", finalOutput.Get("2.type").String())

	// Verify per-turn TurnUsages preservation (total 310k > 272k, but each turn < 272k).
	require.Len(t, res.TurnUsages, 2)
	require.Equal(t, 150000, res.TurnUsages[0].InputTokens)
	require.Equal(t, 160000, res.TurnUsages[1].InputTokens)
	require.Equal(t, 310000, res.Usage.InputTokens)
	require.Equal(t, 100, res.Usage.OutputTokens)
	require.False(t, res.NonBillableUpstreamError)
	require.False(t, res.ClientDisconnect)

	// Feed the agentic result directly into RecordUsage with a 272k long-context ladder
	// to prove per-turn TurnUsages stay on the base tier instead of mis-crossing 272k.
	usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
	billSvc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	billSvc.billingService.pricingService = openAILadderCatalog()
	billSvc.resolver = NewModelPricingResolver(nil, billSvc.billingService)
	gid := int64(88)
	billGroup := &Group{ID: gid, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, RateMultiplier: 1.0, LongContextPricingEnabled: true}
	resCopy := *res
	resCopy.Model = "gpt-5.4"
	require.NoError(t, billSvc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
		Result:  &resCopy,
		APIKey:  &APIKey{ID: 1001, GroupID: &gid, Group: billGroup},
		User:    &User{ID: 501},
		Account: &Account{ID: 2001, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{openAILongContextBillingEnabledKey: true}},
	}))
	require.NotNil(t, usageRepo.lastLog)
	require.False(t, usageRepo.lastLog.LongContextBillingApplied, "agentic multi-turn 150k+160k=310k must NOT cross 272k long-context tier")
	require.Equal(t, 310000, usageRepo.lastLog.InputTokens)
	require.Equal(t, 100, usageRepo.lastLog.OutputTokens)
}

func TestAgenticVideoBridgeNonStreaming4TurnCapAnd16MiBMediaBudget(t *testing.T) {
	// Subtest 1: Hard 4-tool-call cap (<=5 inference turns).
	t.Run("max_4_tool_calls_strips_tool_for_turn_5", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-11112222333344445555666677778888",
			filename: "long.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 500, Width: 1280, Height: 720, HasAudio: false},
		}
		session := makeAgenticTestSession(t, ext, false, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		rounds := 0
		res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			if cur < 4 {
				start := float64(cur * 20)
				end := start + 20
				resp := map[string]any{
					"id":     fmt.Sprintf("resp_r%d", cur),
					"status": "completed",
					"output": []any{
						map[string]any{
							"id":        fmt.Sprintf("fc_%d", cur),
							"type":      "function_call",
							"call_id":   fmt.Sprintf("call_%d", cur),
							"name":      openAIVideoAgenticToolName,
							"arguments": fmt.Sprintf(`{"start_seconds":%g,"end_seconds":%g,"modalities":["frames"]}`, start, end),
						},
					},
					"usage": map[string]any{"input_tokens": 1000, "output_tokens": 20},
				}
				raw, _ := json.Marshal(resp)
				_, _ = roundC.Writer.Write(raw)
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 1000, OutputTokens: 20}}, nil
			}
			// On turn 5 (index 4), __sub2_video_read MUST have been removed from tools.
			require.False(t, strings.Contains(gjson.GetBytes(roundBody, "tools").Raw, openAIVideoAgenticToolName))
			finalJSON := `{"id":"resp_final","status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Final summary after 4 inspections."}]}],"usage":{"input_tokens":2000,"output_tokens":50}}`
			_, _ = roundC.Writer.Write([]byte(finalJSON))
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 2000, OutputTokens: 50}}, nil
		})

		require.NoError(t, err)
		require.Equal(t, 4, ext.calls)
		require.Equal(t, 5, rounds)
		require.Len(t, res.TurnUsages, 5)
		require.Equal(t, 6000, res.Usage.InputTokens)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotContains(t, rec.Body.String(), openAIVideoAgenticToolName)
		require.Equal(t, 5, len(gjson.GetBytes(rec.Body.Bytes(), "output").Array())) // 4 video_read_call + 1 message
	})

	// Subtest 2: 16 MiB cumulative media budget hard cap.
	t.Run("16MiB_cumulative_media_budget_cap", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-22223333444455556666777788889999",
			filename: "huge.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 400, Width: 1280, Height: 720, HasAudio: false},
			fn: func(_ context.Context, startSec, endSec, _ float64, _, _ bool) (*openaivideo.ExtractedVideoSegment, error) {
				// Return a 10 MiB reported media size so 1st call succeeds (10 MiB <= 16 MiB)
				// and 2nd call hits the 16 MiB cumulative ceiling (20 MiB > 16 MiB).
				jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0xFF, 0xD9}
				return &openaivideo.ExtractedVideoSegment{
					StartSec:        startSec,
					EndSec:          endSec,
					FPS:             1,
					Frames:          []openaivideo.ExtractedVideoFrame{{TimestampSec: startSec, Label: "[Frame 00:00.0]", JPEG: jpg}},
					TotalMediaBytes: 10 << 20,
				}, nil
			},
		}
		session := makeAgenticTestSession(t, ext, false, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		rounds := 0
		res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			if cur < 2 {
				raw := fmt.Sprintf(`{"id":"r_%d","status":"completed","output":[{"id":"fc_%d","type":"function_call","call_id":"c_%d","name":"__sub2_video_read","arguments":"{\"start_seconds\":%d,\"end_seconds\":%d,\"modalities\":[\"frames\"]}"}],"usage":{"input_tokens":500,"output_tokens":10}}`, cur, cur, cur, cur*10, cur*10+10)
				_, _ = roundC.Writer.Write([]byte(raw))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 500, OutputTokens: 10}}, nil
			}
			// After budget exceeded on call 2, tool must be stripped and error message injected.
			require.Contains(t, string(roundBody), "16 MiB media budget")
			require.False(t, gjson.GetBytes(roundBody, "tools").Exists())
			_, _ = roundC.Writer.Write([]byte(`{"id":"r_final","status":"completed","output":[{"id":"m1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Done within budget."}]}],"usage":{"input_tokens":600,"output_tokens":15}}`))
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 600, OutputTokens: 15}}, nil
		})

		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "completed", gjson.GetBytes(rec.Body.Bytes(), "output.0.status").String())
		require.Equal(t, "failed", gjson.GetBytes(rec.Body.Bytes(), "output.1.status").String())
	})
}

func TestAgenticVideoBridgeInvalidRangeFailoverMidFailureAndDisconnectBilling(t *testing.T) {
	// 1. Invalid start/end from model -> rejected without calling ExtractSegment, returns error tool output.
	t.Run("invalid_start_end_rejected_without_subprocess", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-33334444555566667777888899990000",
			filename: "clip.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 200, Width: 1280, Height: 720, HasAudio: false},
		}
		session := makeAgenticTestSession(t, ext, false, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		rounds := 0
		_, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			if cur == 0 {
				_, _ = roundC.Writer.Write([]byte(`{"id":"r0","status":"completed","output":[{"id":"fc0","type":"function_call","call_id":"c_bad","name":"__sub2_video_read","arguments":"{\"start_seconds\":-5,\"end_seconds\":999}"}],"usage":{"input_tokens":200,"output_tokens":10}}`))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 200, OutputTokens: 10}}, nil
			}
			require.Contains(t, string(roundBody), "invalid video segment parameters")
			_, _ = roundC.Writer.Write([]byte(`{"id":"r1","status":"completed","output":[{"id":"m1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Recovered"}]}],"usage":{"input_tokens":250,"output_tokens":10}}`))
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 250, OutputTokens: 10}}, nil
		})
		require.NoError(t, err)
		require.Equal(t, 0, ext.calls, "invalid start/end must never invoke FFmpeg ExtractSegment")
		require.Equal(t, "failed", gjson.GetBytes(rec.Body.Bytes(), "output.0.status").String())
	})

	// 2. Round-0 failover preserved unchanged before any bytes are written.
	t.Run("round0_preserves_account_failover", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-44445555666677778888999900001111",
			filename: "clip.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 250, Width: 1280, Height: 720},
		}
		session := makeAgenticTestSession(t, ext, true, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		expectedFailover := &UpstreamFailoverError{StatusCode: http.StatusTooManyRequests}
		res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, _ *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
			return nil, expectedFailover
		})
		require.Nil(t, res)
		var gotFailover *UpstreamFailoverError
		require.ErrorAs(t, err, &gotFailover)
		require.Equal(t, http.StatusTooManyRequests, gotFailover.StatusCode)
		require.Empty(t, rec.Body.String(), "round-0 failover must not commit response.failed")
	})

	// 3. Mid-loop upstream failure waives billing (NonBillableUpstreamError == true).
	t.Run("mid_loop_upstream_failure_waives_billing", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-55556666777788889999000011112222",
			filename: "clip.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 250, Width: 1280, Height: 720},
		}
		session := makeAgenticTestSession(t, ext, true, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		rounds := 0
		res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			if cur == 0 {
				roundC.Header("Content-Type", "text/event-stream")
				roundC.Status(http.StatusOK)
				sse := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_mid\"}}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_mid\",\"status\":\"completed\",\"output\":[{\"id\":\"fc1\",\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"start_seconds\\\":0,\\\"end_seconds\\\":20,\\\"modalities\\\":[\\\"frames\\\"]}\"}],\"usage\":{\"input_tokens\":5000,\"output_tokens\":30}}}\n\n"
				_, _ = roundC.Writer.Write([]byte(sse))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 5000, OutputTokens: 30}}, nil
			}
			return nil, errors.New("upstream 502 mid-loop")
		})
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.NonBillableUpstreamError, "mid-loop upstream failure must waive billing")
		require.False(t, res.ClientDisconnect)
		require.Contains(t, rec.Body.String(), "response.failed")
	})

	// 4. Client disconnect mid-loop bills completed turns + MediaInputTokenFloor.
	t.Run("client_disconnect_bills_completed_turns_plus_media_floor", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-66667777888899990000111122223333",
			filename: "clip.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 250, Width: 1280, Height: 720, HasAudio: true, AudioDurationSec: 250},
			fn: func(_ context.Context, startSec, endSec, _ float64, _, _ bool) (*openaivideo.ExtractedVideoSegment, error) {
				jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0xFF, 0xD9}
				frames := make([]openaivideo.ExtractedVideoFrame, 8)
				for i := range frames {
					frames[i] = openaivideo.ExtractedVideoFrame{TimestampSec: startSec + float64(i), Label: "[Frame 00:01.0]", JPEG: jpg}
				}
				return &openaivideo.ExtractedVideoSegment{
					StartSec:         startSec,
					EndSec:           endSec,
					FPS:              0.4,
					Frames:           frames,
					HasAudio:         true,
					AudioMP3:         []byte("ID3audio"),
					AudioDurationSec: 30,
					TotalMediaBytes:  1024,
				}, nil
			},
		}
		session := makeAgenticTestSession(t, ext, true, "")
		svc := &OpenAIGatewayService{}
		reqCtx, cancel := context.WithCancel(context.Background())
		c, _ := newAgenticTestGinContext(reqCtx, session.OriginalRaw)

		rounds := 0
		res, err := svc.runAgenticFFmpegVideoBridge(reqCtx, c, session, session.InitialBody, func(rCtx context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			if cur == 0 {
				roundC.Header("Content-Type", "text/event-stream")
				roundC.Status(http.StatusOK)
				sse := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_dc\"}}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_dc\",\"status\":\"completed\",\"output\":[{\"id\":\"fc1\",\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"start_seconds\\\":0,\\\"end_seconds\\\":30,\\\"modalities\\\":[\\\"frames\\\",\\\"audio\\\"]}\"}],\"usage\":{\"input_tokens\":400,\"output_tokens\":20}}}\n\n"
				_, _ = roundC.Writer.Write([]byte(sse))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 400, OutputTokens: 20}}, nil
			}
			// Verify MediaInputTokenFloor was injected into Round-1 context.
			expectedFloor := ComputeVideoBridgeMediaInputTokenFloor(8, true, 30)
			require.Equal(t, expectedFloor, MediaInputTokenFloorFromContext(rCtx))
			// Client disconnects mid Round-1 before upstream returns usage.
			cancel()
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", ClientDisconnect: true}, context.Canceled
		})

		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.ClientDisconnect)
		require.False(t, res.NonBillableUpstreamError, "client disconnect must stay billable")
		expectedFloor := ComputeVideoBridgeMediaInputTokenFloor(8, true, 30) // 8*255 + 30*32 = 3000
		// M4: Round 0 (400 tokens) MUST NOT offset Round 1's 3000 media floor!
		require.Equal(t, 400+expectedFloor, res.Usage.InputTokens)
		require.Equal(t, 20, res.Usage.OutputTokens)
		require.Len(t, res.TurnUsages, 2)
		require.Equal(t, 400, res.TurnUsages[0].InputTokens)
		require.Equal(t, expectedFloor, res.TurnUsages[1].InputTokens)
	})
}

func TestAgenticVideoBridgeAuditRegressionsC1C2M4M5M6M7(t *testing.T) {
	// C1 + M4: Mid-loop ErrBalanceWithholdingFailed must NEVER waive billing, must
	// not emit fake server_error, and must bill Round 0 (10k) + Round 1 floor (3000) = 13k.
	t.Run("C1_M4_balance_abort_stays_billable_without_cross_turn_offset", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1",
			filename: "clip.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 250, Width: 1280, Height: 720, HasAudio: true, AudioDurationSec: 250},
			fn: func(_ context.Context, startSec, endSec, _ float64, _, _ bool) (*openaivideo.ExtractedVideoSegment, error) {
				jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0xFF, 0xD9}
				frames := make([]openaivideo.ExtractedVideoFrame, 8)
				for i := range frames {
					frames[i] = openaivideo.ExtractedVideoFrame{TimestampSec: startSec + float64(i), Label: "[Frame 00:01.0]", JPEG: jpg}
				}
				return &openaivideo.ExtractedVideoSegment{
					StartSec: startSec, EndSec: endSec, FPS: 0.4, Frames: frames,
					HasAudio: true, AudioMP3: []byte("ID3audio"), AudioDurationSec: 30, TotalMediaBytes: 1024,
				}, nil
			},
		}
		session := makeAgenticTestSession(t, ext, true, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		rounds := 0
		res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			if cur == 0 {
				roundC.Header("Content-Type", "text/event-stream")
				roundC.Status(http.StatusOK)
				sse := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_bal\"}}\n\n" +
					"event: response.in_progress\ndata: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_bal\"}}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_bal\",\"status\":\"completed\",\"output\":[{\"id\":\"fc1\",\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"start_seconds\\\":0,\\\"end_seconds\\\":30,\\\"modalities\\\":[\\\"frames\\\",\\\"audio\\\"]}\"}],\"usage\":{\"input_tokens\":10000,\"output_tokens\":50}}}\n\n"
				_, _ = roundC.Writer.Write([]byte(sse))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 10000, OutputTokens: 50}}, nil
			}
			return &OpenAIForwardResult{Model: "gpt-6.3-astra"}, ErrBalanceWithholdingFailed
		})

		require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError, "ErrBalanceWithholdingFailed must NEVER waive billing")
		require.NotContains(t, rec.Body.String(), `"server_error"`, "balance abort must not emit fake server_error")
		require.Contains(t, rec.Body.String(), "response.in_progress", "Round 0 response.in_progress must not be swallowed")
		expectedFloor := ComputeVideoBridgeMediaInputTokenFloor(8, true, 30) // 3000
		require.Equal(t, 10000+expectedFloor, res.Usage.InputTokens, "Round 0 10k must NOT offset Round 1 3000 media floor")
		require.Len(t, res.TurnUsages, 2)
		require.Equal(t, 10000, res.TurnUsages[0].InputTokens)
		require.Equal(t, expectedFloor, res.TurnUsages[1].InputTokens)
	})

	// C2: Malformed upstream SSE triggers writer.err and causes Forward to mark
	// roundRes.ClientDisconnect=true; bridge must NOT misattribute it as a billable client disconnect.
	t.Run("C2_writer_protocol_error_waives_billing_not_client_disconnect", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2",
			filename: "clip.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 250, Width: 1280, Height: 720},
		}
		session := makeAgenticTestSession(t, ext, true, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		rounds := 0
		res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			roundC.Header("Content-Type", "text/event-stream")
			roundC.Status(http.StatusOK)
			if cur == 0 {
				sse := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_c2\"}}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_c2\",\"status\":\"completed\",\"output\":[{\"id\":\"fc1\",\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"start_seconds\\\":0,\\\"end_seconds\\\":10,\\\"modalities\\\":[\\\"frames\\\"]}\"}],\"usage\":{\"input_tokens\":500,\"output_tokens\":20}}}\n\n"
				_, _ = roundC.Writer.Write([]byte(sse))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 500, OutputTokens: 20}}, nil
			}
			// Malformed SSE JSON causes writer.Write to fail; simulate Forward returning ClientDisconnect=true.
			_, writeErr := roundC.Writer.Write([]byte("event: response.output_text.delta\ndata: {not-json}\n\n"))
			require.Error(t, writeErr)
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", ClientDisconnect: true}, writeErr
		})

		require.Error(t, err)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect, "online client must NOT be marked ClientDisconnect on upstream bad SSE")
		require.True(t, res.NonBillableUpstreamError, "upstream bad SSE must waive billing")
		require.Contains(t, rec.Body.String(), "response.failed")
	})

	// M7: Upstream SSE event:error does NOT leak downstream, preserving Round-0 failover;
	// and removeAgenticVideoTool cleans tool_choice.type=="allowed_tools".
	t.Run("M7_sse_error_event_does_not_leak_and_allowed_tools_cleaned", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-7777aaaa7777aaaa7777aaaa7777aaaa",
			filename: "clip.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 250, Width: 1280, Height: 720},
		}
		session := makeAgenticTestSession(t, ext, true, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		_, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
			roundC.Header("Content-Type", "text/event-stream")
			roundC.Status(http.StatusOK)
			_, writeErr := roundC.Writer.Write([]byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"overloaded\"}}\n\n"))
			require.Error(t, writeErr)
			return nil, &UpstreamFailoverError{StatusCode: http.StatusServiceUnavailable}
		})
		var fe *UpstreamFailoverError
		require.ErrorAs(t, err, &fe)
		require.Empty(t, rec.Body.String(), "SSE error frame on Round 0 must not leak downstream or block failover")

		// Verify allowed_tools cleanup in removeAgenticVideoTool.
		withAllowed := []byte(`{
			"model":"gpt-6.3-astra",
			"tools":[{"type":"function","name":"__sub2_video_read"},{"type":"function","name":"keep_fn"}],
			"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"__sub2_video_read"},{"type":"function","name":"keep_fn"}]}
		}`)
		cleaned, err := removeAgenticVideoTool(withAllowed)
		require.NoError(t, err)
		require.NotContains(t, string(cleaned), openAIVideoAgenticToolName)
		require.Equal(t, "keep_fn", gjson.GetBytes(cleaned, "tool_choice.tools.0.name").String())
		require.Len(t, gjson.GetBytes(cleaned, "tool_choice.tools").Array(), 1)
	})

	// M6: PlanStagedVideoLocalRoute rejects misplaced file-stg-* BEFORE reading Redis or running ffprobe.
	t.Run("M6_prevalidates_request_before_redis_or_ffprobe", func(t *testing.T) {
		readCount := 0
		store := &countingStageStoreStub{
			onOpen: func() { readCount++ },
		}
		exp := newTestVideoExpander(t, store, 2, 240, false, 32, DefaultOpenAIVideoBridgeMaxExpandedBodyBytes)
		tenant := OpenAIFileTenant{UserID: 1}
		pinned := &OpenAIFilePinnedResolution{
			IsGatewayStaged: true,
			Records: []*OpenAIFileRecord{{
				FileID: "file-stg-6666bbbb6666bbbb6666bbbb6666bbbb", Filename: "bad.mp4", Bytes: 128,
				StorageMode: OpenAIFileStorageModeGatewayStaged, StagedKind: OpenAIFileStagedKindVideoMP4, ChunkCount: 1,
			}},
		}
		// Misplaced in input_file instead of input_video_reference(server).
		badBody := []byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_file","file_id":"file-stg-6666bbbb6666bbbb6666bbbb6666bbbb"}]}]}`)
		_, handled, err := exp.PlanStagedVideoLocalRoute(context.Background(), tenant, pinned, badBody, "auto")
		require.Error(t, err)
		require.False(t, handled)
		require.Equal(t, 0, readCount, "malformed/misplaced staged video request must fail fast with 0 Redis reads")
	})

	// M5: 24 MiB replay body ceiling winds down cleanly (status:"failed" + final answer) without aborting the request.
	t.Run("M5_24MiB_body_budget_winds_down_gracefully", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-5555cccc5555cccc5555cccc5555cccc",
			filename: "huge_ctx.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 250, Width: 1280, Height: 720},
			fn: func(_ context.Context, startSec, endSec, _ float64, _, _ bool) (*openaivideo.ExtractedVideoSegment, error) {
				// 3 MiB raw JPEG (~4 MiB base64) when combined with a 21 MiB existing request > 24 MiB.
				bigJPG := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0x77}, 3<<20)...)
				bigJPG = append(bigJPG, 0xFF, 0xD9)
				return &openaivideo.ExtractedVideoSegment{
					StartSec: startSec, EndSec: endSec, FPS: 1,
					Frames:          []openaivideo.ExtractedVideoFrame{{TimestampSec: 1, Label: "[Frame 00:01.0]", JPEG: bigJPG}},
					TotalMediaBytes: int64(len(bigJPG)),
				}, nil
			},
		}
		session := makeAgenticTestSession(t, ext, false, "")
		// Inflate initial request text to ~21 MiB so adding 4 MiB base64 exceeds 24 MiB ceiling.
		paddedInitial, padErr := sjson.SetBytes(session.InitialBody, "instructions", strings.Repeat("a", 21<<20))
		require.NoError(t, padErr)
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		rounds := 0
		res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, paddedInitial, func(_ context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			if cur == 0 {
				_, _ = roundC.Writer.Write([]byte(`{"id":"r0","status":"completed","output":[{"id":"fc0","type":"function_call","call_id":"c0","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":10,\"modalities\":[\"frames\"]}"}],"usage":{"input_tokens":500,"output_tokens":10}}`))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 500, OutputTokens: 10}}, nil
			}
			require.Contains(t, string(roundBody), "24 MiB")
			require.False(t, gjson.GetBytes(roundBody, "tools").Exists())
			_, _ = roundC.Writer.Write([]byte(`{"id":"r1","status":"completed","output":[{"id":"m1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Graceful wind-down answer."}]}],"usage":{"input_tokens":600,"output_tokens":15}}`))
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 600, OutputTokens: 15}}, nil
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "failed", gjson.GetBytes(rec.Body.Bytes(), "output.0.status").String())
		require.Contains(t, rec.Body.String(), "Graceful wind-down answer.")
	})
}

type countingStageStoreStub struct {
	stubVideoStageStore
	onOpen func()
}

func (c *countingStageStoreStub) OpenToWriter(ctx context.Context, fileID string, chunkCount int, w io.Writer) error {
	if c.onOpen != nil {
		c.onOpen()
	}
	return c.stubVideoStageStore.OpenToWriter(ctx, fileID, chunkCount, w)
}

func TestAgenticVideoBridgeCodeRabbitMajorRegressions(t *testing.T) {
	// Major 1: SearchCount and ImageCount accumulate across multi-turn rounds.
	t.Run("Major1_accumulates_search_and_image_counts_across_rounds", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-7001aaaa7001aaaa7001aaaa7001aaaa",
			filename: "hosted_tools.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 220, Width: 1280, Height: 720, HasAudio: false},
		}
		session := makeAgenticTestSession(t, ext, false, "")
		svc := &OpenAIGatewayService{}
		c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

		rounds := 0
		res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
			cur := rounds
			rounds++
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			if cur == 0 {
				_, _ = roundC.Writer.Write([]byte(`{"id":"r0","status":"completed","output":[{"id":"fc0","type":"function_call","call_id":"c0","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":10,\"modalities\":[\"frames\"]}"}],"usage":{"input_tokens":500,"output_tokens":20}}`))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 500, OutputTokens: 20}, SearchCount: 1, ImageCount: 0}, nil
			}
			_, _ = roundC.Writer.Write([]byte(`{"id":"r1","status":"completed","output":[{"id":"m1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Done"}]}],"usage":{"input_tokens":700,"output_tokens":30}}`))
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 700, OutputTokens: 30}, SearchCount: 2, ImageCount: 1}, nil
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 3, res.SearchCount, "SearchCount must sum across all agentic rounds")
		require.Equal(t, 1, res.ImageCount, "ImageCount must sum across all agentic rounds")
	})

	// Major 2: Same-round mixed __sub2_video_read + external user function call must
	// NOT execute FFmpeg or emit status:"completed" for discarded media.
	t.Run("Major2_mixed_internal_and_external_calls_never_fabricate_completed", func(t *testing.T) {
		for _, stream := range []bool{false, true} {
			name := "non_stream"
			if stream {
				name = "stream"
			}
			t.Run(name, func(t *testing.T) {
				ext := &stubAgenticExtractor{
					fileID:   "file-stg-7002bbbb7002bbbb7002bbbb7002bbbb",
					filename: "mixed_calls.mp4",
					probe:    openaivideo.VideoProbeInfo{DurationSec: 240, Width: 1280, Height: 720, HasAudio: true},
				}
				session := makeAgenticTestSession(t, ext, stream, `{"type":"function","name":"get_weather","parameters":{"type":"object"}}`)
				svc := &OpenAIGatewayService{}
				c, rec := newAgenticTestGinContext(context.Background(), session.OriginalRaw)

				rounds := 0
				res, err := svc.runAgenticFFmpegVideoBridge(context.Background(), c, session, session.InitialBody, func(_ context.Context, roundC *gin.Context, _ []byte) (*OpenAIForwardResult, error) {
					rounds++
					if !stream {
						roundC.Header("Content-Type", "application/json")
						roundC.Status(http.StatusOK)
						_, _ = roundC.Writer.Write([]byte(`{"id":"r_mix","status":"completed","output":[{"id":"fc_v","type":"function_call","call_id":"c_vid","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":10,\"modalities\":[\"frames\"]}"},{"id":"fc_w","type":"function_call","call_id":"c_w","name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}],"usage":{"input_tokens":300,"output_tokens":25}}`))
						return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 300, OutputTokens: 25}}, nil
					}
					roundC.Header("Content-Type", "text/event-stream")
					roundC.Status(http.StatusOK)
					sse := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r_mix_s\"}}\n\n" +
						"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"fc_v\",\"type\":\"function_call\",\"call_id\":\"c_vid\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"start_seconds\\\":0,\\\"end_seconds\\\":10,\\\"modalities\\\":[\\\"frames\\\"]}\"}}\n\n" +
						"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":{\"id\":\"fc_w\",\"type\":\"function_call\",\"call_id\":\"c_w\",\"name\":\"get_weather\",\"arguments\":\"{\\\"city\\\":\\\"Tokyo\\\"}\"}}\n\n" +
						"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r_mix_s\",\"status\":\"completed\",\"output\":[{\"id\":\"fc_v\",\"type\":\"function_call\",\"call_id\":\"c_vid\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"start_seconds\\\":0,\\\"end_seconds\\\":10,\\\"modalities\\\":[\\\"frames\\\"]}\"},{\"id\":\"fc_w\",\"type\":\"function_call\",\"call_id\":\"c_w\",\"name\":\"get_weather\",\"arguments\":\"{\\\"city\\\":\\\"Tokyo\\\"}\"}],\"usage\":{\"input_tokens\":300,\"output_tokens\":25}}}\n\n" +
						"data: [DONE]\n\n"
					_, _ = roundC.Writer.Write([]byte(sse))
					return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 300, OutputTokens: 25}}, nil
				})
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Equal(t, 1, rounds)
				require.Zero(t, ext.calls, "FFmpeg ExtractSegment must not run when yielding to external user calls")
				require.Equal(t, 300, res.Usage.InputTokens, "unseen media must not inflate media token floor")

				if !stream {
					out := gjson.GetBytes(rec.Body.Bytes(), "output").Array()
					require.Len(t, out, 2)
					require.Equal(t, "video_read_call", out[0].Get("type").String())
					require.Equal(t, "failed", out[0].Get("status").String())
					require.Equal(t, "function_call", out[1].Get("type").String())
					require.Equal(t, "get_weather", out[1].Get("name").String())
				} else {
					require.NotContains(t, rec.Body.String(), `"type":"video_read_call","status":"completed"`)
					var completed gjson.Result
					for _, block := range strings.Split(rec.Body.String(), "\n\n") {
						for _, line := range strings.Split(block, "\n") {
							if strings.HasPrefix(line, "data: ") {
								p := strings.TrimPrefix(line, "data: ")
								if gjson.Get(p, "type").String() == "response.completed" {
									completed = gjson.Get(p, "response")
								}
							}
						}
					}
					require.Equal(t, "failed", completed.Get("output.0.status").String())
					require.Equal(t, "get_weather", completed.Get("output.1.name").String())
				}
			})
		}
	})

	// Major 3: Agentic bridge enforces store=false on every internal round and
	// surfaces the final turn's response.id in non-streaming JSON (while keeping
	// Round-0 response.id consistent with response.created in streaming SSE).
	t.Run("Major3_store_false_and_final_response_id_semantics", func(t *testing.T) {
		ext := &stubAgenticExtractor{
			fileID:   "file-stg-7003cccc7003cccc7003cccc7003cccc",
			filename: "store_id.mp4",
			probe:    openaivideo.VideoProbeInfo{DurationSec: 250, Width: 1280, Height: 720, HasAudio: false},
		}
		// Non-streaming: final JSON must carry Round 1's resp_final_1 and send store:false on all rounds.
		sessionNS := makeAgenticTestSession(t, ext, false, "")
		svc := &OpenAIGatewayService{}
		cNS, recNS := newAgenticTestGinContext(context.Background(), sessionNS.OriginalRaw)
		nsRounds := 0
		_, err := svc.runAgenticFFmpegVideoBridge(context.Background(), cNS, sessionNS, sessionNS.InitialBody, func(_ context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
			cur := nsRounds
			nsRounds++
			require.True(t, gjson.GetBytes(roundBody, "store").Exists(), "store must be explicitly set on round %d", cur)
			require.False(t, gjson.GetBytes(roundBody, "store").Bool(), "store must be false on round %d", cur)
			roundC.Header("Content-Type", "application/json")
			roundC.Status(http.StatusOK)
			if cur == 0 {
				_, _ = roundC.Writer.Write([]byte(`{"id":"resp_plan_0","status":"completed","output":[{"id":"fc0","type":"function_call","call_id":"c0","name":"__sub2_video_read","arguments":"{\"start_seconds\":0,\"end_seconds\":10,\"modalities\":[\"frames\"]}"}],"usage":{"input_tokens":400,"output_tokens":15}}`))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 400, OutputTokens: 15}}, nil
			}
			_, _ = roundC.Writer.Write([]byte(`{"id":"resp_final_1","status":"completed","output":[{"id":"m1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Final answer"}]}],"usage":{"input_tokens":600,"output_tokens":20}}`))
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 600, OutputTokens: 20}}, nil
		})
		require.NoError(t, err)
		require.Equal(t, "resp_final_1", gjson.GetBytes(recNS.Body.Bytes(), "id").String(), "non-streaming final JSON must surface final turn response.id")

		// Streaming: all rounds send store:false; response.created and response.completed share Round 0's resp_stream_0.
		sessionS := makeAgenticTestSession(t, ext, true, "")
		cS, recS := newAgenticTestGinContext(context.Background(), sessionS.OriginalRaw)
		sRounds := 0
		_, err = svc.runAgenticFFmpegVideoBridge(context.Background(), cS, sessionS, sessionS.InitialBody, func(_ context.Context, roundC *gin.Context, roundBody []byte) (*OpenAIForwardResult, error) {
			cur := sRounds
			sRounds++
			require.True(t, gjson.GetBytes(roundBody, "store").Exists())
			require.False(t, gjson.GetBytes(roundBody, "store").Bool())
			roundC.Header("Content-Type", "text/event-stream")
			roundC.Status(http.StatusOK)
			if cur == 0 {
				sse := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream_0\"}}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream_0\",\"status\":\"completed\",\"output\":[{\"id\":\"fc0\",\"type\":\"function_call\",\"call_id\":\"c0\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"start_seconds\\\":0,\\\"end_seconds\\\":10,\\\"modalities\\\":[\\\"frames\\\"]}\"}],\"usage\":{\"input_tokens\":400,\"output_tokens\":15}}}\n\n"
				_, _ = roundC.Writer.Write([]byte(sse))
				return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 400, OutputTokens: 15}}, nil
			}
			sse := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream_1\"}}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream_1\",\"status\":\"completed\",\"output\":[{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Streamed answer\"}]}],\"usage\":{\"input_tokens\":600,\"output_tokens\":20}}}\n\n" +
				"data: [DONE]\n\n"
			_, _ = roundC.Writer.Write([]byte(sse))
			return &OpenAIForwardResult{Model: "gpt-6.3-astra", Usage: OpenAIUsage{InputTokens: 600, OutputTokens: 20}}, nil
		})
		require.NoError(t, err)
		var createdID, completedID string
		for _, block := range strings.Split(recS.Body.String(), "\n\n") {
			for _, line := range strings.Split(block, "\n") {
				if strings.HasPrefix(line, "data: ") {
					p := strings.TrimPrefix(line, "data: ")
					switch gjson.Get(p, "type").String() {
					case "response.created":
						createdID = gjson.Get(p, "response.id").String()
					case "response.completed":
						completedID = gjson.Get(p, "response.id").String()
					}
				}
			}
		}
		require.Equal(t, "resp_stream_0", createdID)
		require.Equal(t, "resp_stream_0", completedID)
	})
}
