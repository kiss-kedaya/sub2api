package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNormalizeOpenAIResponsesInputAudioParts(t *testing.T) {
	t.Run("chat nested input_audio converts to canonical audio_url and preserves key order", func(t *testing.T) {
		in := []byte(`{"model":"gpt-6.3-astra","instructions":"sys","input":[{"role":"user","content":[{"type":"input_text","text":"listen"},{"type":"input_audio","input_audio":{"data":"UklGRg==","format":"mp3"}}]}],"stream":true}`)
		out, changed, err := normalizeOpenAIResponsesInputAudioParts(in)
		require.NoError(t, err)
		require.True(t, changed)
		require.True(t, gjson.ValidBytes(out))
		require.Equal(t, "input_audio", gjson.GetBytes(out, "input.0.content.1.type").String())
		require.Equal(t, "data:audio/mpeg;base64,UklGRg==", gjson.GetBytes(out, "input.0.content.1.audio_url").String())
		require.False(t, gjson.GetBytes(out, "input.0.content.1.input_audio").Exists())
		// Top-level key order around input must remain intact for prompt cache stability.
		require.Contains(t, string(out), `{"model":"gpt-6.3-astra","instructions":"sys","input":[`)
		require.True(t, string(out)[len(out)-len(`,"stream":true}`):] == `,"stream":true}`)

		// Idempotent on second pass.
		out2, changed2, err2 := normalizeOpenAIResponsesInputAudioParts(out)
		require.NoError(t, err2)
		require.False(t, changed2)
		require.Equal(t, out, out2)
	})

	t.Run("verbatim data URI, flat data+format, audio_url object, type audio_url, and output array", func(t *testing.T) {
		in := []byte(`{"model":"gpt-6.3-astra","input":[` +
			`{"role":"user","content":[` +
			`{"type":"input_audio","input_audio":{"data":"data:audio/ogg;base64,T2dnUw==","format":"wav"}},` +
			`{"type":"input_audio","data":"AAAA","format":"flac"},` +
			`{"type":"input_audio","audio_url":{"url":"data:audio/wav;base64,UklG"}},` +
			`{"type":"audio_url","audio_url":"data:audio/mp4;base64,QUFB"},` +
			`{"type":"audio_url","audio_url":{"url":"data:audio/webm;base64,V0VC"}}` +
			`]},` +
			`{"type":"function_call_output","call_id":"call_1","output":[` +
			`{"type":"input_audio","input_audio":{"data":"BBBB","format":"wav;evil,inject"}}` +
			`]}` +
			`]}`)
		out, changed, err := normalizeOpenAIResponsesInputAudioParts(in)
		require.NoError(t, err)
		require.True(t, changed)
		require.True(t, gjson.ValidBytes(out))

		require.Equal(t, "data:audio/ogg;base64,T2dnUw==", gjson.GetBytes(out, "input.0.content.0.audio_url").String())
		require.False(t, gjson.GetBytes(out, "input.0.content.0.input_audio").Exists())

		require.Equal(t, "data:audio/flac;base64,AAAA", gjson.GetBytes(out, "input.0.content.1.audio_url").String())
		require.False(t, gjson.GetBytes(out, "input.0.content.1.data").Exists())
		require.False(t, gjson.GetBytes(out, "input.0.content.1.format").Exists())

		require.Equal(t, "data:audio/wav;base64,UklG", gjson.GetBytes(out, "input.0.content.2.audio_url").String())

		require.Equal(t, "input_audio", gjson.GetBytes(out, "input.0.content.3.type").String())
		require.Equal(t, "data:audio/mp4;base64,QUFB", gjson.GetBytes(out, "input.0.content.3.audio_url").String())

		require.Equal(t, "input_audio", gjson.GetBytes(out, "input.0.content.4.type").String())
		require.Equal(t, "data:audio/webm;base64,V0VC", gjson.GetBytes(out, "input.0.content.4.audio_url").String())

		// Malformed format token safely falls back to audio/wav.
		require.Equal(t, "data:audio/wav;base64,BBBB", gjson.GetBytes(out, "input.1.output.0.audio_url").String())
		require.False(t, gjson.GetBytes(out, "input.1.output.0.input_audio").Exists())
	})

	t.Run("already canonical audio_url, file_id, empty payload, and non-audio requests are untouched", func(t *testing.T) {
		cases := [][]byte{
			[]byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]}]}`),
			[]byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,UklG"}]}]}`),
			[]byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_audio","file_id":"file_audio_123"}]}]}`),
			[]byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"   ","format":"wav"}}]}]}`),
			[]byte(`{"model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"data:audio/wav;base64,  ","format":"wav"}}]}]}`),
		}
		for _, in := range cases {
			out, changed, err := normalizeOpenAIResponsesInputAudioParts(in)
			require.NoError(t, err)
			require.False(t, changed, string(in))
			require.Equal(t, in, out, string(in))
		}
	})

	t.Run("websocket compatibility normalizer also rewrites chat-style input_audio", func(t *testing.T) {
		acc := &Account{ID: 77, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		in := []byte(`{"type":"response.create","model":"gpt-6.3-astra","input":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"UklG","format":"wav"}}]}]}`)
		out, changed, err := normalizeOpenAIResponsesWebSocketCompatibilityBody(in, acc, false)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, "data:audio/wav;base64,UklG", gjson.GetBytes(out, "input.0.content.0.audio_url").String())
		require.False(t, gjson.GetBytes(out, "input.0.content.0.input_audio").Exists())
	})
}
