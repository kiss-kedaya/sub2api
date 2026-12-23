//go:build unit

package service

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestClientVideoBridgeInboundTranslationAndSecurityGuards(t *testing.T) {
	// 1. Round 1 inbound: video_read(client) + input_video_reference(client) + user function tool.
	turn1Req := []byte(`{
		"model": "gpt-6.3-astra",
		"stream": false,
		"tools": [
			{"type": "video_read", "execution": "client"},
			{"type": "function", "name": "get_weather", "parameters": {"type": "object"}}
		],
		"tool_choice": {"type": "video_read"},
		"input": [{
			"type": "message",
			"role": "user",
			"content": [
				{"type": "input_text", "text": "What happens in the clip?"},
				{"type": "input_video_reference", "execution": "client", "video_id": "clip_42"}
			]
		}]
	}`)
	require.True(t, HasOpenAIClientVideoReadRequest(turn1Req))

	res1, err := TranslateInboundClientVideoReadRequest(turn1Req)
	require.NoError(t, err)
	require.Equal(t, []string{"clip_42"}, res1.KnownVideoIDs)
	require.False(t, res1.HasAudio)
	require.False(t, res1.HasFrames)
	require.Equal(t, 0, res1.MediaInputTokenFloor)

	// Verify 2 internal function tools injected + user's get_weather preserved + tool_choice rewritten.
	tools := gjson.GetBytes(res1.TranslatedBody, "tools").Array()
	require.Len(t, tools, 3)
	require.Equal(t, openAIVideoClientMetadataToolName, tools[0].Get("name").String())
	require.Equal(t, openAIVideoClientReadToolName, tools[1].Get("name").String())
	require.Equal(t, "get_weather", tools[2].Get("name").String())
	require.Equal(t, "allowed_tools", gjson.GetBytes(res1.TranslatedBody, "tool_choice.type").String())
	require.Equal(t, "required", gjson.GetBytes(res1.TranslatedBody, "tool_choice.mode").String())
	require.Equal(t, openAIVideoClientMetadataToolName, gjson.GetBytes(res1.TranslatedBody, "tool_choice.tools.0.name").String())
	require.Equal(t, openAIVideoClientReadToolName, gjson.GetBytes(res1.TranslatedBody, "tool_choice.tools.1.name").String())
	require.Contains(t, gjson.GetBytes(res1.TranslatedBody, "input.0.content.1.text").String(), `video_id="clip_42"`)
	// Verify SIWC mask on translated body no longer requires VideoReadClient.
	require.Zero(t, ExtractOpenAISIWCRequiredCapabilities(res1.TranslatedBody)&OpenAISIWCCapabilityVideoReadClient)

	// 2. Continuation inbound: video_metadata_call(_output) + video_read_call + video_read_call_output (frames + MP3 audio).
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	tinyMP3 := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x49, 0x44, 0x33, 0x03}, 2048)) // 8 KiB => ~2s audio
	turn3Req := []byte(`{
		"model": "gpt-6.3-astra",
		"stream": false,
		"tools": [{"type": "video_read", "execution": "client"}],
		"input": [
			{"type": "message", "role": "user", "content": [{"type": "input_video_reference", "execution": "client", "video_id": "clip_42"}]},
			{"type": "video_metadata_call", "id": "vmc_1", "call_id": "call_meta_1", "execution": "client", "video_id": "clip_42"},
			{"type": "video_metadata_call_output", "call_id": "call_meta_1", "execution": "client", "output": {"width": 1280, "height": 720, "duration_seconds": 30, "source_fps": 30, "has_audio": true}},
			{"type": "video_read_call", "id": "vrc_2", "call_id": "call_read_2", "execution": "client", "video_id": "clip_42", "start_seconds": 0, "end_seconds": 10, "modalities": ["frames", "audio"], "frames": {"fps": 1}},
			{"type": "video_read_call_output", "call_id": "call_read_2", "execution": "client", "status": "completed", "output": {
				"frames": [
					{"timestamp_seconds": 0.5, "image_url": "data:image/png;base64,` + tinyPNG + `"},
					{"timestamp_seconds": 5.5, "image_url": "data:image/jpeg;base64,` + tinyPNG + `"}
				],
				"audio": {"audio_url": "data:audio/mpeg;base64,` + tinyMP3 + `", "duration_seconds": 10}
			}}
		]
	}`)
	res3, err := TranslateInboundClientVideoReadRequest(turn3Req)
	require.NoError(t, err)
	require.True(t, res3.HasFrames)
	require.True(t, res3.HasAudio)
	require.Equal(t, 2, res3.FrameCount)
	require.Equal(t, 2*OpenAIVideoBridgeTokensPerFrame+10*OpenAIVideoBridgeAudioTokensPerSecond, res3.MediaInputTokenFloor)

	inItems := gjson.GetBytes(res3.TranslatedBody, "input").Array()
	// Expect: user msg, fc(meta), fco(meta), fc(read), fco(read), adjacent user media msg.
	require.Len(t, inItems, 6)
	require.Equal(t, "function_call", inItems[1].Get("type").String())
	require.Equal(t, "call_meta_1", inItems[1].Get("call_id").String())
	require.Equal(t, openAIVideoClientMetadataToolName, inItems[1].Get("name").String())
	require.Equal(t, "function_call_output", inItems[2].Get("type").String())
	require.Equal(t, "call_meta_1", inItems[2].Get("call_id").String())
	require.Equal(t, "function_call", inItems[3].Get("type").String())
	require.Equal(t, "call_read_2", inItems[3].Get("call_id").String())
	require.Equal(t, openAIVideoClientReadToolName, inItems[3].Get("name").String())
	require.Equal(t, "function_call_output", inItems[4].Get("type").String())
	require.Equal(t, "call_read_2", inItems[4].Get("call_id").String())
	require.NotContains(t, inItems[4].Get("output").String(), "data:image/", "frames must be hoisted to adjacent user message")
	require.Equal(t, "message", inItems[5].Get("type").String())
	require.Equal(t, "user", inItems[5].Get("role").String())
	require.Contains(t, inItems[5].Raw, `"type":"input_image"`)
	require.Contains(t, inItems[5].Raw, `"type":"input_audio"`)

	// 3. Security checks: reject remote HTTP URLs (anti-SSRF), SVG data URIs, and oversize frame counts.
	ssrfImageReq := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"client"}],
		"input":[{"type":"video_read_call_output","call_id":"c1","execution":"client","output":{"frames":[{"image_url":"http://169.254.169.254/latest/meta-data/"}]}}]
	}`)
	_, err = TranslateInboundClientVideoReadRequest(ssrfImageReq)
	require.Error(t, err)
	var routingErr *OpenAIFileRoutingError
	require.ErrorAs(t, err, &routingErr)
	require.Equal(t, http.StatusBadRequest, routingErr.Status)

	ssrfAudioReq := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"client"}],
		"input":[{"type":"video_read_call_output","call_id":"c1","execution":"client","output":{"audio":"https://internal.corp/secret.mp3"}}]
	}`)
	_, err = TranslateInboundClientVideoReadRequest(ssrfAudioReq)
	require.Error(t, err)

	svgReq := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"client"}],
		"input":[{"type":"video_read_call_output","call_id":"c1","execution":"client","output":{"frames":[{"image_url":"data:image/svg+xml;base64,PHN2Zz48L3N2Zz4="}]}}]
	}`)
	_, err = TranslateInboundClientVideoReadRequest(svgReq)
	require.Error(t, err)

	// Too many frames (> 32) rejected to prevent OOM.
	var tooManyFrames []string
	for i := 0; i < MaxClientVideoBridgeFrames+1; i++ {
		tooManyFrames = append(tooManyFrames, `{"image_url":"data:image/png;base64,`+tinyPNG+`"}`)
	}
	oomReq := []byte(`{"model":"gpt-6.3-astra","tools":[{"type":"video_read","execution":"client"}],"input":[{"type":"video_read_call_output","call_id":"c1","execution":"client","output":{"frames":[` + strings.Join(tooManyFrames, ",") + `]}}]}`)
	_, err = TranslateInboundClientVideoReadRequest(oomReq)
	require.Error(t, err)
}

func TestClientVideoBridgeOutboundNonStreamingAndStreamingTranslation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. Non-streaming JSON: video_metadata_call + preserved user tool + sanitized echoed tools[].
	metaResp := []byte(`{
		"id": "resp_meta_1",
		"object": "response",
		"status": "completed",
		"tools": [
			{"type": "function", "name": "__sub2_video_metadata"},
			{"type": "function", "name": "__sub2_video_read"},
			{"type": "function", "name": "get_weather"}
		],
		"output": [
			{"id": "fc_m1", "type": "function_call", "call_id": "call_m1", "name": "__sub2_video_metadata", "arguments": "{\"video_id\":\"clip_42\"}"},
			{"id": "fc_u1", "type": "function_call", "call_id": "call_u1", "name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"}
		]
	}`)
	rec1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(rec1)
	w1 := NewClientVideoBridgeResponseWriter(c1.Writer, []string{"clip_42"}, nil)
	w1.Header().Set("Content-Type", "application/json")
	w1.WriteHeader(http.StatusOK)
	_, err := w1.Write(metaResp)
	require.NoError(t, err)
	require.NoError(t, w1.Finish())

	require.Equal(t, http.StatusOK, rec1.Code)
	require.NotContains(t, rec1.Body.String(), "__sub2_", "internal tool names must never leak in non-streaming JSON")
	out0 := gjson.GetBytes(rec1.Body.Bytes(), "output.0")
	require.Equal(t, "video_metadata_call", out0.Get("type").String())
	require.Equal(t, "vmc_m1", out0.Get("id").String())
	require.Equal(t, "call_m1", out0.Get("call_id").String())
	require.Equal(t, "client", out0.Get("execution").String())
	require.Equal(t, "clip_42", out0.Get("video_id").String())
	require.Equal(t, "completed", out0.Get("status").String())
	// User's own function_call preserved untouched.
	out1 := gjson.GetBytes(rec1.Body.Bytes(), "output.1")
	require.Equal(t, "function_call", out1.Get("type").String())
	require.Equal(t, "get_weather", out1.Get("name").String())
	// Echoed tools restored to video_read(client) + get_weather.
	require.Equal(t, "video_read", gjson.GetBytes(rec1.Body.Bytes(), "tools.0.type").String())
	require.Equal(t, "client", gjson.GetBytes(rec1.Body.Bytes(), "tools.0.execution").String())
	require.Equal(t, "get_weather", gjson.GetBytes(rec1.Body.Bytes(), "tools.1.name").String())

	// 2. Streaming SSE: ordinary text zero-delay passthrough + buffered __sub2_video_read -> video_read_call.
	rec2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(rec2)
	w2 := NewClientVideoBridgeResponseWriter(c2.Writer, []string{"clip_42"}, nil)
	w2.Header().Set("Content-Type", "text/event-stream")
	w2.WriteHeader(http.StatusOK)

	// Emit text delta first -> verify it flushes IMMEDIATELY before tool call finishes.
	_, err = w2.Write([]byte(
		"event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_sse_1\",\"tools\":[{\"type\":\"function\",\"name\":\"__sub2_video_read\"}]}}\n\n" +
			"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"output_index\":0,\"item\":{\"id\":\"msg_0\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[]}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":2,\"output_index\":0,\"item_id\":\"msg_0\",\"delta\":\"Inspecting...\"}\n\n",
	))
	require.NoError(t, err)
	require.Contains(t, rec2.Body.String(), "Inspecting...", "ordinary text delta must pass through with zero buffering delay")
	require.NotContains(t, rec2.Body.String(), "__sub2_")

	// Now stream __sub2_video_read argument chunks -> must be buffered silently until output_item.done.
	lenBeforeTool := rec2.Body.Len()
	_, err = w2.Write([]byte(
		"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"sequence_number\":3,\"output_index\":1,\"item\":{\"id\":\"fc_r2\",\"type\":\"function_call\",\"call_id\":\"call_r2\",\"name\":\"__sub2_video_read\",\"arguments\":\"\"}}\n\n" +
			"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"sequence_number\":4,\"output_index\":1,\"item_id\":\"fc_r2\",\"delta\":\"{\\\"video_id\\\":\\\"clip_42\\\",\\\"start_seconds\\\":10,\"}\n\n" +
			"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"sequence_number\":5,\"output_index\":1,\"item_id\":\"fc_r2\",\"delta\":\"\\\"end_seconds\\\":25,\\\"modalities\\\":[\\\"frames\\\",\\\"audio\\\"],\\\"frames\\\":{\\\"fps\\\":2}}\"}\n\n",
	))
	require.NoError(t, err)
	require.Equal(t, lenBeforeTool, rec2.Body.Len(), "internal __sub2_video_read fragments must stay buffered until complete")

	// Emit output_item.done + response.completed + [DONE].
	_, err = w2.Write([]byte(
		"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"sequence_number\":6,\"output_index\":1,\"item\":{\"id\":\"fc_r2\",\"type\":\"function_call\",\"call_id\":\"call_r2\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"video_id\\\":\\\"clip_42\\\",\\\"start_seconds\\\":10,\\\"end_seconds\\\":25,\\\"modalities\\\":[\\\"frames\\\",\\\"audio\\\"],\\\"frames\\\":{\\\"fps\\\":2}}\"}}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":7,\"response\":{\"id\":\"resp_sse_1\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_0\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Inspecting...\"}]},{\"id\":\"fc_r2\",\"type\":\"function_call\",\"call_id\":\"call_r2\",\"name\":\"__sub2_video_read\",\"arguments\":\"{\\\"video_id\\\":\\\"clip_42\\\",\\\"start_seconds\\\":10,\\\"end_seconds\\\":25,\\\"modalities\\\":[\\\"frames\\\",\\\"audio\\\"],\\\"frames\\\":{\\\"fps\\\":2}}\"}]}}\n\n" +
			"data: [DONE]\n\n",
	))
	require.NoError(t, err)
	require.NoError(t, w2.Finish())

	sseOut := rec2.Body.String()
	require.NotContains(t, sseOut, "__sub2_", "internal tool name must never leak in SSE output")

	var seqs []int
	var completedItem gjson.Result
	var doneVideoReadItem gjson.Result
	for _, block := range strings.Split(sseOut, "\n\n") {
		for _, line := range strings.Split(block, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			raw := strings.TrimPrefix(line, "data: ")
			if raw == "[DONE]" {
				continue
			}
			seqs = append(seqs, int(gjson.Get(raw, "sequence_number").Int()))
			switch gjson.Get(raw, "type").String() {
			case "response.output_item.done":
				if gjson.Get(raw, "item.type").String() == "video_read_call" {
					doneVideoReadItem = gjson.Get(raw, "item")
				}
			case "response.completed":
				completedItem = gjson.Get(raw, "response.output.1")
			}
		}
	}
	for i, s := range seqs {
		require.Equal(t, i, s, "SSE sequence_number must stay strictly contiguous")
	}
	for _, item := range []gjson.Result{doneVideoReadItem, completedItem} {
		require.Equal(t, "video_read_call", item.Get("type").String())
		require.Equal(t, "vrc_r2", item.Get("id").String())
		require.Equal(t, "call_r2", item.Get("call_id").String())
		require.Equal(t, "client", item.Get("execution").String())
		require.Equal(t, "clip_42", item.Get("video_id").String())
		require.Equal(t, 10.0, item.Get("start_seconds").Float())
		require.Equal(t, 25.0, item.Get("end_seconds").Float())
		require.Equal(t, "frames", item.Get("modalities.0").String())
		require.Equal(t, "audio", item.Get("modalities.1").String())
		require.Equal(t, 2.0, item.Get("frames.fps").Float())
		require.Equal(t, "completed", item.Get("status").String())
	}
}

func TestClientVideoBridgeAuditRegressionsM1AndMinors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// M1-1: SSE response.failed sanitizes echoed tools[]/output[] (zero __sub2_ leak)
	// and preserves failed/incomplete status without fabricating start_seconds:0.0 on truncated JSON.
	rec1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(rec1)
	w1 := NewClientVideoBridgeResponseWriter(c1.Writer, []string{"clip_9"}, nil)
	w1.Header().Set("Content-Type", "text/event-stream")
	w1.WriteHeader(http.StatusOK)
	_, err := w1.Write([]byte(
		"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"sequence_number\":0,\"output_index\":0,\"item\":{\"id\":\"fc_trunc\",\"type\":\"function_call\",\"name\":\"__sub2_video_read\",\"arguments\":\"\"}}\n\n" +
			"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"sequence_number\":1,\"output_index\":0,\"item_id\":\"fc_trunc\",\"delta\":\"{\\\"video_id\\\":\\\"clip_9\\\",\\\"start_sec\"}\n\n" +
			"event: response.failed\ndata: {\"type\":\"response.failed\",\"sequence_number\":2,\"response\":{\"id\":\"resp_f1\",\"status\":\"failed\",\"tools\":[{\"type\":\"function\",\"name\":\"__sub2_video_read\"}],\"output\":[{\"id\":\"fc_trunc\",\"type\":\"function_call\",\"name\":\"__sub2_video_read\",\"status\":\"incomplete\",\"arguments\":\"{\\\"video_id\\\":\\\"clip_9\\\",\\\"start_sec\"}]}}\n\n",
	))
	require.NoError(t, err)
	require.NoError(t, w1.Finish())

	sseOut := rec1.Body.String()
	require.NotContains(t, sseOut, "__sub2_", "response.failed must never leak internal tool names")
	var addedCallID, doneCallID, terminalCallID string
	var doneItem gjson.Result
	for _, block := range strings.Split(sseOut, "\n\n") {
		for _, line := range strings.Split(block, "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			raw := strings.TrimPrefix(line, "data: ")
			switch gjson.Get(raw, "type").String() {
			case "response.output_item.added":
				addedCallID = gjson.Get(raw, "item.call_id").String()
			case "response.output_item.done":
				doneItem = gjson.Get(raw, "item")
				doneCallID = doneItem.Get("call_id").String()
			case "response.failed":
				terminalCallID = gjson.Get(raw, "response.output.0.call_id").String()
			}
		}
	}
	require.NotEmpty(t, addedCallID)
	require.Equal(t, addedCallID, doneCallID, "missing upstream call_id must stay identical across added and done events")
	require.Equal(t, addedCallID, terminalCallID, "missing upstream call_id must also match terminal response.output")
	require.Equal(t, "incomplete", doneItem.Get("status").String(), "truncated arguments must not fabricate completed status")
	require.False(t, doneItem.Get("start_seconds").Exists(), "truncated arguments must not fabricate start_seconds:0")

	// Minor 3: Multi-note array video_read_call_output preserves original note order.
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})
	arrReq := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"client"}],
		"input":[{"type":"video_read_call_output","call_id":"c_arr","execution":"client","output":[
			{"type":"input_text","text":"First note"},
			{"type":"input_text","text":"Second note"},
			{"type":"input_image","image_url":"data:image/png;base64,` + tinyPNG + `"}
		]}]
	}`)
	inRes, err := TranslateInboundClientVideoReadRequest(arrReq)
	require.NoError(t, err)
	require.Equal(t, "First note", gjson.GetBytes(inRes.TranslatedBody, "input.1.content.0.text").String())
	require.Equal(t, "Second note", gjson.GetBytes(inRes.TranslatedBody, "input.1.content.1.text").String())
}

func TestClientVideoBridgeCodeRabbitMinorRegressions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A})

	// Minor 1: Nested object image_url: {"url": "data:..."} works in both array and frames[] outputs.
	nestedObjArrReq := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"client"}],
		"input":[{"type":"video_read_call_output","call_id":"c_nested","execution":"client","output":[
			{"type":"image_url","image_url":{"url":"data:image/png;base64,` + tinyPNG + `"}}
		]}]
	}`)
	nestedRes, err := TranslateInboundClientVideoReadRequest(nestedObjArrReq)
	require.NoError(t, err)
	require.True(t, nestedRes.HasFrames)
	require.Equal(t, 1, nestedRes.FrameCount)
	require.Equal(t, "data:image/png;base64,"+tinyPNG, gjson.GetBytes(nestedRes.TranslatedBody, "input.1.content.0.image_url").String())

	nestedObjFramesReq := []byte(`{
		"model":"gpt-6.3-astra",
		"tools":[{"type":"video_read","execution":"client"}],
		"input":[{"type":"video_read_call_output","call_id":"c_nested2","execution":"client","output":{
			"frames":[{"image_url":{"url":"data:image/png;base64,` + tinyPNG + `"},"timestamp_seconds":1.5}]
		}}]
	}`)
	nestedRes2, err := TranslateInboundClientVideoReadRequest(nestedObjFramesReq)
	require.NoError(t, err)
	require.True(t, nestedRes2.HasFrames)
	require.Equal(t, 1, nestedRes2.FrameCount)
	require.Equal(t, "data:image/png;base64,"+tinyPNG, gjson.GetBytes(nestedRes2.TranslatedBody, "input.1.content.1.image_url").String())

	// Minor 2: Accumulated function_call_arguments.delta exceeding 1 MiB fails closed.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	w := NewClientVideoBridgeResponseWriter(c.Writer, []string{"clip_big"}, nil)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write([]byte("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"sequence_number\":0,\"output_index\":0,\"item\":{\"id\":\"fc_big\",\"type\":\"function_call\",\"call_id\":\"c_big\",\"name\":\"__sub2_video_read\",\"arguments\":\"\"}}\n\n"))
	require.NoError(t, err)
	chunk := strings.Repeat("x", 64*1024)
	var limitErr error
	for i := 0; i < 20; i++ {
		frame := "event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":0,\"item_id\":\"fc_big\",\"delta\":\"" + chunk + "\"}\n\n"
		if _, wErr := w.Write([]byte(frame)); wErr != nil {
			limitErr = wErr
			break
		}
	}
	require.Error(t, limitErr, "accumulated delta bytes > 1 MiB must be rejected")
	require.Contains(t, limitErr.Error(), "exceeded size limit")

	// Minor 6: User custom function tool colliding with reserved __sub2_video_* name is rejected explicitly (400).
	for _, reservedName := range []string{openAIVideoClientMetadataToolName, openAIVideoClientReadToolName} {
		collisionReq := []byte(`{
			"model":"gpt-6.3-astra",
			"tools":[
				{"type":"video_read","execution":"client"},
				{"type":"function","name":"` + reservedName + `","parameters":{"type":"object"}}
			],
			"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip_1"}]}]
		}`)
		_, cErr := TranslateInboundClientVideoReadRequest(collisionReq)
		require.Error(t, cErr)
		var routingErr *OpenAIFileRoutingError
		require.ErrorAs(t, cErr, &routingErr)
		require.Equal(t, http.StatusBadRequest, routingErr.Status)
		require.Contains(t, routingErr.Message, reservedName)
	}
}
