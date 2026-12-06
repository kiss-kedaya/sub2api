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
