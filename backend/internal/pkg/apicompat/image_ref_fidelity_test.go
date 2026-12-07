package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponsesToAnthropic_PreservesHTTPImageURL(t *testing.T) {
	raw := []byte(`{
		"model": "claude-sonnet-4-5",
		"input": [
			{
				"type": "message",
				"role": "user",
				"content": [
					{"type": "input_text", "text": "keep sticker text intact"},
					{"type": "input_image", "image_url": "https://example.com/sticker.png"},
					{"type": "input_image", "image_url": {"url": "https://example.com/nested.webp"}},
					{"type": "input_image", "image_url": "data:image/png;base64,"}
				]
			}
		]
	}`)

	var req ResponsesRequest
	require.NoError(t, json.Unmarshal(raw, &req))

	anthropicReq, err := ResponsesToAnthropicRequest(&req)
	require.NoError(t, err)
	require.Len(t, anthropicReq.Messages, 1)

	var blocks []AnthropicContentBlock
	require.NoError(t, json.Unmarshal(anthropicReq.Messages[0].Content, &blocks))
	require.Len(t, blocks, 3, "empty base64 data URI should be skipped while both HTTP(S) image URLs survive")

	require.Equal(t, "text", blocks[0].Type)
	require.Equal(t, "keep sticker text intact", blocks[0].Text)

	require.Equal(t, "image", blocks[1].Type)
	require.NotNil(t, blocks[1].Source)
	require.Equal(t, "url", blocks[1].Source.Type)
	require.Equal(t, "https://example.com/sticker.png", blocks[1].Source.URL)

	require.Equal(t, "image", blocks[2].Type)
	require.NotNil(t, blocks[2].Source)
	require.Equal(t, "url", blocks[2].Source.Type)
	require.Equal(t, "https://example.com/nested.webp", blocks[2].Source.URL)
}

func TestResponsesToAnthropic_FunctionOutputPreservesHTTPImageURL(t *testing.T) {
	raw := []byte(`{
		"model": "claude-sonnet-4-5",
		"input": [
			{"type": "message", "role": "user", "content": "fetch sticker"},
			{"type": "function_call", "call_id": "call_1", "name": "fetch_img", "arguments": "{}"},
			{"type": "function_call_output", "call_id": "call_1", "output": [
				{"type": "input_text", "text": "loaded"},
				{"type": "input_image", "image_url": "https://example.com/tool-ref.png"}
			]}
		]
	}`)

	var req ResponsesRequest
	require.NoError(t, json.Unmarshal(raw, &req))

	anthropicReq, err := ResponsesToAnthropicRequest(&req)
	require.NoError(t, err)
	require.Len(t, anthropicReq.Messages, 3)

	var toolResultBlocks []AnthropicContentBlock
	require.NoError(t, json.Unmarshal(anthropicReq.Messages[2].Content, &toolResultBlocks))
	require.Len(t, toolResultBlocks, 1)
	require.Equal(t, "tool_result", toolResultBlocks[0].Type)

	var innerBlocks []AnthropicContentBlock
	require.NoError(t, json.Unmarshal(toolResultBlocks[0].Content, &innerBlocks))
	require.Len(t, innerBlocks, 2)
	require.Equal(t, "image", innerBlocks[1].Type)
	require.NotNil(t, innerBlocks[1].Source)
	require.Equal(t, "url", innerBlocks[1].Source.Type)
	require.Equal(t, "https://example.com/tool-ref.png", innerBlocks[1].Source.URL)
}

func TestAnthropicToResponsesAndChatCompletions_PreservesURLImageSource(t *testing.T) {
	req := &AnthropicRequest{
		Model:     "gpt-5",
		MaxTokens: 1024,
		Messages: []AnthropicMessage{
			{
				Role: "user",
				Content: json.RawMessage(`[
					{"type":"text","text":"redraw this sticker"},
					{"type":"image","source":{"type":"url","url":"https://example.com/cat.png"}}
				]`),
			},
		},
	}

	responsesReq, err := AnthropicToResponses(req)
	require.NoError(t, err)
	var items []ResponsesInputItem
	require.NoError(t, json.Unmarshal(responsesReq.Input, &items))
	require.Len(t, items, 1)
	var respParts []ResponsesContentPart
	require.NoError(t, json.Unmarshal(items[0].Content, &respParts))
	require.Len(t, respParts, 2)
	require.Equal(t, "input_image", respParts[1].Type)
	require.Equal(t, "https://example.com/cat.png", respParts[1].ImageURL)

	chatReq, err := AnthropicToChatCompletionsRequest(req)
	require.NoError(t, err)
	require.Len(t, chatReq.Messages, 1)
	var chatParts []ChatContentPart
	require.NoError(t, json.Unmarshal(chatReq.Messages[0].Content, &chatParts))
	require.Len(t, chatParts, 2)
	require.Equal(t, "image_url", chatParts[1].Type)
	require.NotNil(t, chatParts[1].ImageURL)
	require.Equal(t, "https://example.com/cat.png", chatParts[1].ImageURL.URL)
}

func TestChatCompletionsToResponses_AcceptsStringImageURLAndInputImage(t *testing.T) {
	raw := []byte(`{
		"model": "gemini-2.5-flash-image",
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "edit both images"},
					{"type": "image_url", "image_url": "https://example.com/plain-string.png"},
					{"type": "input_image", "image_url": {"url": "https://example.com/input-image.png"}}
				]
			}
		]
	}`)

	var ccReq ChatCompletionsRequest
	require.NoError(t, json.Unmarshal(raw, &ccReq))

	responsesReq, err := ChatCompletionsToResponses(&ccReq)
	require.NoError(t, err)

	var items []ResponsesInputItem
	require.NoError(t, json.Unmarshal(responsesReq.Input, &items))
	require.Len(t, items, 1)
	var parts []ResponsesContentPart
	require.NoError(t, json.Unmarshal(items[0].Content, &parts))
	require.Len(t, parts, 3)
	require.Equal(t, "input_image", parts[1].Type)
	require.Equal(t, "https://example.com/plain-string.png", parts[1].ImageURL)
	require.Equal(t, "input_image", parts[2].Type)
	require.Equal(t, "https://example.com/input-image.png", parts[2].ImageURL)
}

func TestAnthropicImageToDataURI_RejectsUnsafeSchemesAndEmptyDataURIs(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  *AnthropicImageSource
		want string
	}{
		{name: "https allowed", src: &AnthropicImageSource{Type: "url", URL: "https://example.com/cat.png"}, want: "https://example.com/cat.png"},
		{name: "http allowed", src: &AnthropicImageSource{Type: "url", URL: "http://example.com/cat.png"}, want: "http://example.com/cat.png"},
		{name: "moonshot ms file uri allowed", src: &AnthropicImageSource{Type: "url", URL: "ms://file-abc-123"}, want: "ms://file-abc-123"},
		{name: "empty moonshot ms uri rejected", src: &AnthropicImageSource{Type: "url", URL: "ms://   "}, want: ""},
		{name: "moonshot ms uri with control chars rejected", src: &AnthropicImageSource{Type: "url", URL: "ms://file-123\r\n"}, want: ""},
		{name: "valid base64 data uri in url field allowed", src: &AnthropicImageSource{Type: "url", URL: "data:image/png;base64,AQID"}, want: "data:image/png;base64,AQID"},
		{name: "file scheme rejected", src: &AnthropicImageSource{Type: "url", URL: "file:///etc/passwd"}, want: ""},
		{name: "javascript scheme rejected", src: &AnthropicImageSource{Type: "url", URL: "javascript:alert(1)"}, want: ""},
		{name: "ftp scheme rejected", src: &AnthropicImageSource{Type: "url", URL: "ftp://example.com/a.png"}, want: ""},
		{name: "empty base64 data uri rejected", src: &AnthropicImageSource{Type: "url", URL: "data:image/png;base64,"}, want: ""},
		{name: "whitespace base64 data uri rejected", src: &AnthropicImageSource{Type: "url", URL: "data:image/png;base64,   "}, want: ""},
		{name: "non-base64 data uri rejected", src: &AnthropicImageSource{Type: "url", URL: "data:text/html,<script>1</script>"}, want: ""},
		{name: "whitespace base64 data field rejected", src: &AnthropicImageSource{Type: "base64", MediaType: "image/png", Data: "   "}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, anthropicImageToDataURI(tc.src))
		})
	}
}

func TestChatCompletionsToAnthropic_ToolMessagePreservesStringAndObjectImages(t *testing.T) {
	raw := []byte(`{
		"model": "gemini-2.5-flash-image",
		"messages": [
			{"role": "user", "content": "fetch the sticker"},
			{"role": "assistant", "tool_calls": [{"id": "call_1", "type": "function", "function": {"name": "load_img", "arguments": "{}"}}]},
			{
				"role": "tool",
				"tool_call_id": "call_1",
				"content": [
					{"type": "text", "text": "loaded"},
					{"type": "image_url", "image_url": "https://example.com/tool-string.png"}
				]
			}
		]
	}`)

	var ccReq ChatCompletionsRequest
	require.NoError(t, json.Unmarshal(raw, &ccReq))

	anthropicReq, err := ChatCompletionsToAnthropicRequestWithOptions(&ccReq, &ChatCompletionsToResponsesOptions{
		TargetModel: "gemini-2.5-flash-image",
	})
	require.NoError(t, err)
	require.Len(t, anthropicReq.Messages, 3)

	var toolMsgBlocks []AnthropicContentBlock
	require.NoError(t, json.Unmarshal(anthropicReq.Messages[2].Content, &toolMsgBlocks))
	require.Len(t, toolMsgBlocks, 1)
	require.Equal(t, "tool_result", toolMsgBlocks[0].Type)

	var innerBlocks []AnthropicContentBlock
	require.NoError(t, json.Unmarshal(toolMsgBlocks[0].Content, &innerBlocks))
	require.Len(t, innerBlocks, 2)
	require.Equal(t, "text", innerBlocks[0].Type)
	require.Equal(t, "loaded", innerBlocks[0].Text)
	require.Equal(t, "image", innerBlocks[1].Type)
	require.NotNil(t, innerBlocks[1].Source)
	require.Equal(t, "url", innerBlocks[1].Source.Type)
	require.Equal(t, "https://example.com/tool-string.png", innerBlocks[1].Source.URL)
}

func TestChatCompletionsToAnthropic_PreservesVideoURLObjectAndString(t *testing.T) {
	raw := []byte(`{
		"model": "kimi-k3.1-pro",
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "describe both clips"},
					{"type": "video_url", "video_url": {"url": "https://example.com/clip.mp4"}},
					{"type": "video_url", "video_url": "data:video/mp4;base64,AAAAIGZ0eXBpc29t"}
				]
			}
		]
	}`)

	var ccReq ChatCompletionsRequest
	require.NoError(t, json.Unmarshal(raw, &ccReq))

	anthropicReq, err := ChatCompletionsToAnthropicRequestWithOptions(&ccReq, &ChatCompletionsToResponsesOptions{
		TargetModel: "kimi-k3.1-pro",
	})
	require.NoError(t, err)
	require.Len(t, anthropicReq.Messages, 1)

	var blocks []AnthropicContentBlock
	require.NoError(t, json.Unmarshal(anthropicReq.Messages[0].Content, &blocks))
	require.Len(t, blocks, 3)

	require.Equal(t, "text", blocks[0].Type)
	require.Equal(t, "video", blocks[1].Type)
	require.NotNil(t, blocks[1].Source)
	require.Equal(t, "url", blocks[1].Source.Type)
	require.Equal(t, "https://example.com/clip.mp4", blocks[1].Source.URL)

	require.Equal(t, "video", blocks[2].Type)
	require.NotNil(t, blocks[2].Source)
	require.Equal(t, "base64", blocks[2].Source.Type)
	require.Equal(t, "video/mp4", blocks[2].Source.MediaType)
	require.Equal(t, "AAAAIGZ0eXBpc29t", blocks[2].Source.Data)
}

func TestAnthropicToChatCompletions_PreservesVideoBlockInUserAndToolResult(t *testing.T) {
	req := &AnthropicRequest{
		Model:     "kimi-k3.1-pro",
		MaxTokens: 1024,
		Messages: []AnthropicMessage{
			{
				Role: "user",
				Content: json.RawMessage(`[
					{"type":"text","text":"watch this"},
					{"type":"video","source":{"type":"url","url":"https://example.com/demo.mp4"}},
					{"type":"video","source":{"type":"base64","media_type":"video/webm","data":"GkXfoA=="}}
				]`),
			},
			{
				Role:    "assistant",
				Content: json.RawMessage(`[{"type":"tool_use","id":"toolu_1","name":"fetch_clip","input":{}}]`),
			},
			{
				Role: "user",
				Content: json.RawMessage(`[
					{
						"type":"tool_result",
						"tool_use_id":"toolu_1",
						"content":[
							{"type":"text","text":"fetched"},
							{"type":"video","source":{"type":"url","url":"https://example.com/tool-clip.mp4"}}
						]
					}
				]`),
			},
		},
	}

	chatReq, err := AnthropicToChatCompletionsRequest(req)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(chatReq.Messages), 4)

	var firstParts []ChatContentPart
	require.NoError(t, json.Unmarshal(chatReq.Messages[0].Content, &firstParts))
	require.Len(t, firstParts, 3)
	require.Equal(t, "video_url", firstParts[1].Type)
	require.NotNil(t, firstParts[1].VideoURL)
	require.Equal(t, "https://example.com/demo.mp4", firstParts[1].VideoURL.URL)
	require.Equal(t, "video_url", firstParts[2].Type)
	require.NotNil(t, firstParts[2].VideoURL)
	require.Equal(t, "data:video/webm;base64,GkXfoA==", firstParts[2].VideoURL.URL)

	var liftedParts []ChatContentPart
	require.NoError(t, json.Unmarshal(chatReq.Messages[len(chatReq.Messages)-1].Content, &liftedParts))
	require.Len(t, liftedParts, 1)
	require.Equal(t, "video_url", liftedParts[0].Type)
	require.NotNil(t, liftedParts[0].VideoURL)
	require.Equal(t, "https://example.com/tool-clip.mp4", liftedParts[0].VideoURL.URL)
}

func TestResponsesToChatCompletions_PreservesInputVideoAndVideoURL(t *testing.T) {
	raw := []byte(`{
		"model": "video-model",
		"input": [
			{
				"type": "message",
				"role": "user",
				"content": [
					{"type": "input_text", "text": "watch both"},
					{"type": "input_video", "video_url": "https://example.com/clip-str.mp4"},
					{"type": "video_url", "video_url": {"url": "data:video/mp4;base64,AAAAIGZ0eXBpc29t"}}
				]
			},
			{
				"type": "input_video",
				"video_url": "ms://video-single-1"
			}
		]
	}`)

	var req ResponsesRequest
	require.NoError(t, json.Unmarshal(raw, &req))

	chatReq, err := ResponsesToChatCompletionsRequest(&req)
	require.NoError(t, err)
	require.Len(t, chatReq.Messages, 2)

	var firstParts []ChatContentPart
	require.NoError(t, json.Unmarshal(chatReq.Messages[0].Content, &firstParts))
	require.Len(t, firstParts, 3)
	require.Equal(t, "text", firstParts[0].Type)
	require.Equal(t, "video_url", firstParts[1].Type)
	require.NotNil(t, firstParts[1].VideoURL)
	require.Equal(t, "https://example.com/clip-str.mp4", firstParts[1].VideoURL.URL)
	require.Equal(t, "video_url", firstParts[2].Type)
	require.NotNil(t, firstParts[2].VideoURL)
	require.Equal(t, "data:video/mp4;base64,AAAAIGZ0eXBpc29t", firstParts[2].VideoURL.URL)

	var singleParts []ChatContentPart
	require.NoError(t, json.Unmarshal(chatReq.Messages[1].Content, &singleParts))
	require.Len(t, singleParts, 1)
	require.Equal(t, "video_url", singleParts[0].Type)
	require.NotNil(t, singleParts[0].VideoURL)
	require.Equal(t, "ms://video-single-1", singleParts[0].VideoURL.URL)
}

func TestCrossProtocol_PreservesMoonshotMSFileURI(t *testing.T) {
	t.Run("ChatCompletions to Anthropic preserves ms:// for user and tool messages", func(t *testing.T) {
		raw := []byte(`{
			"model": "kimi-k3.1-pro",
			"messages": [
				{
					"role": "user",
					"content": [
						{"type": "text", "text": "inspect ms refs"},
						{"type": "image_url", "image_url": {"url": "ms://img-1"}},
						{"type": "video_url", "video_url": {"url": "ms://vid-1"}}
					]
				},
				{"role": "assistant", "tool_calls": [{"id": "call_1", "type": "function", "function": {"name": "load", "arguments": "{}"}}]},
				{
					"role": "tool",
					"tool_call_id": "call_1",
					"content": [
						{"type": "text", "text": "loaded"},
						{"type": "image_url", "image_url": "ms://tool-img-2"},
						{"type": "video_url", "video_url": {"url": "ms://tool-vid-2"}}
					]
				}
			]
		}`)

		var ccReq ChatCompletionsRequest
		require.NoError(t, json.Unmarshal(raw, &ccReq))
		anthReq, err := ChatCompletionsToAnthropicRequestWithOptions(&ccReq, &ChatCompletionsToResponsesOptions{
			TargetModel: "kimi-k3.1-pro",
		})
		require.NoError(t, err)
		require.Len(t, anthReq.Messages, 3)

		var userBlocks []AnthropicContentBlock
		require.NoError(t, json.Unmarshal(anthReq.Messages[0].Content, &userBlocks))
		require.Len(t, userBlocks, 3)
		require.Equal(t, "image", userBlocks[1].Type)
		require.NotNil(t, userBlocks[1].Source)
		require.Equal(t, "url", userBlocks[1].Source.Type)
		require.Equal(t, "ms://img-1", userBlocks[1].Source.URL)
		require.Equal(t, "video", userBlocks[2].Type)
		require.NotNil(t, userBlocks[2].Source)
		require.Equal(t, "url", userBlocks[2].Source.Type)
		require.Equal(t, "ms://vid-1", userBlocks[2].Source.URL)

		var toolMsgBlocks []AnthropicContentBlock
		require.NoError(t, json.Unmarshal(anthReq.Messages[2].Content, &toolMsgBlocks))
		require.Len(t, toolMsgBlocks, 1)
		var innerBlocks []AnthropicContentBlock
		require.NoError(t, json.Unmarshal(toolMsgBlocks[0].Content, &innerBlocks))
		require.Len(t, innerBlocks, 3)
		require.Equal(t, "image", innerBlocks[1].Type)
		require.Equal(t, "ms://tool-img-2", innerBlocks[1].Source.URL)
		require.Equal(t, "video", innerBlocks[2].Type)
		require.Equal(t, "ms://tool-vid-2", innerBlocks[2].Source.URL)
	})

	t.Run("Anthropic to Responses and ChatCompletions preserves ms:// in user and tool_result", func(t *testing.T) {
		req := &AnthropicRequest{
			Model:     "kimi-k3.1-pro",
			MaxTokens: 512,
			Messages: []AnthropicMessage{
				{
					Role: "user",
					Content: json.RawMessage(`[
						{"type":"text","text":"inspect"},
						{"type":"image","source":{"type":"url","url":"ms://img-u1"}},
						{"type":"video","source":{"type":"url","url":"ms://vid-u1"}}
					]`),
				},
				{
					Role:    "assistant",
					Content: json.RawMessage(`[{"type":"tool_use","id":"toolu_1","name":"fetch","input":{}}]`),
				},
				{
					Role: "user",
					Content: json.RawMessage(`[
						{
							"type":"tool_result",
							"tool_use_id":"toolu_1",
							"content":[
								{"type":"text","text":"ok"},
								{"type":"image","source":{"type":"url","url":"ms://img-t1"}},
								{"type":"video","source":{"type":"url","url":"ms://vid-t1"}}
							]
						}
					]`),
				},
			},
		}

		chatReq, err := AnthropicToChatCompletionsRequest(req)
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(chatReq.Messages), 4)

		var firstParts []ChatContentPart
		require.NoError(t, json.Unmarshal(chatReq.Messages[0].Content, &firstParts))
		require.Len(t, firstParts, 3)
		require.Equal(t, "ms://img-u1", firstParts[1].ImageURL.URL)
		require.Equal(t, "ms://vid-u1", firstParts[2].VideoURL.URL)

		var liftedParts []ChatContentPart
		require.NoError(t, json.Unmarshal(chatReq.Messages[len(chatReq.Messages)-1].Content, &liftedParts))
		require.Len(t, liftedParts, 2)
		require.Equal(t, "ms://img-t1", liftedParts[0].ImageURL.URL)
		require.Equal(t, "ms://vid-t1", liftedParts[1].VideoURL.URL)
	})
}
