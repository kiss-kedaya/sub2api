//go:build unit

package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesRequestPersistentFieldsRoundTrip(t *testing.T) {
	raw := `{
		"model":"gpt-6.3-astra",
		"background":true,
		"reasoning":{"experimental":{"persistent":{"deadline":"24h"}},"context":"full"},
		"input":"hello"
	}`
	var req ResponsesRequest
	require.NoError(t, json.Unmarshal([]byte(raw), &req))
	require.NotNil(t, req.Background)
	require.True(t, *req.Background)
	require.NotNil(t, req.Reasoning)
	require.Empty(t, req.Reasoning.Effort)
	require.Equal(t, "full", req.Reasoning.Context)
	require.JSONEq(t, `{"persistent":{"deadline":"24h"}}`, string(req.Reasoning.Experimental))

	out, err := json.Marshal(req)
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(out, "background").Bool())
	require.False(t, gjson.GetBytes(out, "reasoning.effort").Exists(), "effort must be omitted when empty")
	require.Equal(t, "24h", gjson.GetBytes(out, "reasoning.experimental.persistent.deadline").String())
	require.Equal(t, "full", gjson.GetBytes(out, "reasoning.context").String())
}

func TestResponsesContentPartAudioAndVideoRefUnmarshal(t *testing.T) {
	t.Run("audio_url string and object forms", func(t *testing.T) {
		var p1, p2 ResponsesContentPart
		require.NoError(t, json.Unmarshal([]byte(`{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}`), &p1))
		require.Equal(t, "data:audio/mpeg;base64,SUQz", p1.AudioURL)
		require.NoError(t, json.Unmarshal([]byte(`{"type":"input_audio","audio_url":{"url":"data:audio/wav;base64,UklG"}}`), &p2))
		require.Equal(t, "data:audio/wav;base64,UklG", p2.AudioURL)
	})

	t.Run("input_video_reference fields", func(t *testing.T) {
		var p ResponsesContentPart
		require.NoError(t, json.Unmarshal([]byte(`{"type":"input_video_reference","execution":"client","video_id":"clip_1","file_id":"file_1"}`), &p))
		require.Equal(t, "client", p.Execution)
		require.Equal(t, "clip_1", p.VideoID)
		require.Equal(t, "file_1", p.FileID)
	})
}

func TestChatToResponsesInputAudioAndVideoFileID(t *testing.T) {
	cases := []struct {
		format   string
		wantMIME string
	}{
		{"mp3", "audio/mpeg"},
		{"wav", "audio/wav"},
		{"ogg", "audio/ogg"},
		{"flac", "audio/flac"},
		{"m4a", "audio/mp4"},
		{"webm", "audio/webm"},
		{"aac", "audio/aac"},
		{"opus", "audio/opus"},
	}

	for _, tc := range cases {
		t.Run("format_"+tc.format, func(t *testing.T) {
			parts := convertChatContentPartsToResponses([]ChatContentPart{
				{Type: "input_audio", InputAudio: &ChatInputAudio{Data: "AAAA", Format: tc.format}},
			}, false)
			require.Len(t, parts, 1)
			require.Equal(t, "input_audio", parts[0].Type)
			require.Equal(t, "data:"+tc.wantMIME+";base64,AAAA", parts[0].AudioURL)
		})
	}

	t.Run("verbatim data URI, direct audio_url, file_id, and input_video file_id", func(t *testing.T) {
		raw := `[
			{"type":"input_audio","input_audio":{"data":"data:audio/ogg;base64,T2dnUw==","format":"wav"}},
			{"type":"input_audio","audio_url":"data:audio/flac;base64,ZkxhQw=="},
			{"type":"input_audio","file_id":"file_audio_9"},
			{"type":"input_video","file_id":"file_video_7"}
		]`
		var chatParts []ChatContentPart
		require.NoError(t, json.Unmarshal([]byte(raw), &chatParts))
		respParts := convertChatContentPartsToResponses(chatParts, false)
		require.Len(t, respParts, 4)
		require.Equal(t, "data:audio/ogg;base64,T2dnUw==", respParts[0].AudioURL)
		require.Equal(t, "data:audio/flac;base64,ZkxhQw==", respParts[1].AudioURL)
		require.Equal(t, "file_audio_9", respParts[2].FileID)
		require.Equal(t, "input_video", respParts[3].Type)
		require.Equal(t, "file_video_7", respParts[3].FileID)
	})
	t.Run("empty base64 audio data URIs including parameterized MIME are dropped", func(t *testing.T) {
		raw := `[
			{"type":"input_audio","input_audio":{"data":"data:audio/ogg;codecs=opus;base64,","format":"ogg"}},
			{"type":"input_audio","audio_url":"DATA:audio/wav;base64,   "}
		]`
		var chatParts []ChatContentPart
		require.NoError(t, json.Unmarshal([]byte(raw), &chatParts))
		respParts := convertChatContentPartsToResponses(chatParts, false)
		require.Empty(t, respParts)
	})
}

func TestResponsesToChatInputAudioRoundTrip(t *testing.T) {
	partsRaw := []json.RawMessage{
		json.RawMessage(`{"type":"input_text","text":"Transcribe this"}`),
		json.RawMessage(`{"type":"input_audio","audio_url":"data:audio/mpeg;base64,SUQz"}`),
		json.RawMessage(`{"type":"input_audio","audio_url":{"url":"data:audio/mp4;base64,QUFB"}}`),
		json.RawMessage(`{"type":"input_audio","audio_url":"data:audio/ogg;codecs=opus;base64,T2dn"}`),
	}

	encoded, err := responsesContentPartsToChatContent(partsRaw, "user")
	require.NoError(t, err)
	var chatParts []ChatContentPart
	require.NoError(t, json.Unmarshal(encoded, &chatParts))
	require.Len(t, chatParts, 4)
	require.Equal(t, "text", chatParts[0].Type)
	require.Equal(t, "input_audio", chatParts[1].Type)
	require.Equal(t, &ChatInputAudio{Data: "SUQz", Format: "mp3"}, chatParts[1].InputAudio)
	require.Equal(t, &ChatInputAudio{Data: "QUFB", Format: "m4a"}, chatParts[2].InputAudio)
	require.Equal(t, &ChatInputAudio{Data: "T2dn", Format: "ogg"}, chatParts[3].InputAudio)

	singlePart := map[string]json.RawMessage{
		"type":      json.RawMessage(`"input_audio"`),
		"audio_url": json.RawMessage(`"data:audio/wav;base64,UklG"`),
	}
	singleEncoded, err := chatContentFromSingleResponsesPart("input_audio", singlePart)
	require.NoError(t, err)
	var singleChat []ChatContentPart
	require.NoError(t, json.Unmarshal(singleEncoded, &singleChat))
	require.Equal(t, []ChatContentPart{{
		Type:       "input_audio",
		InputAudio: &ChatInputAudio{Data: "UklG", Format: "wav"},
	}}, singleChat)
}

func TestIsResponsesToolOutputContentAllowsAudioAndVideo(t *testing.T) {
	require.True(t, isResponsesToolOutputContent([]any{
		map[string]any{"type": "input_text", "text": "clip"},
		map[string]any{"type": "input_audio", "audio_url": "data:audio/wav;base64,UklG"},
		map[string]any{"type": "input_video", "video_url": "data:video/mp4;base64,AAAA"},
	}))
	require.False(t, isResponsesToolOutputContent([]any{
		map[string]any{"type": "unknown_part"},
	}))
}
