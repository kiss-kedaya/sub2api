package service

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func mshHeaders(fiveMinute, oneHour string) http.Header {
	h := http.Header{}
	if fiveMinute != "" {
		h.Set(mshCacheWrite5mHeader, fiveMinute)
	}
	if oneHour != "" {
		h.Set(mshCacheWrite1hHeader, oneHour)
	}
	return h
}

func TestParseMSHCacheWriteBuckets(t *testing.T) {
	for name, tc := range map[string]struct {
		header http.Header
		five   int
		one    int
		ok     bool
	}{
		"both":         {mshHeaders("9984", "0"), 9984, 0, true},
		"only 5m":      {mshHeaders("1200", ""), 1200, 0, true},
		"only 1h":      {mshHeaders("", "800"), 0, 800, true},
		"neither":      {http.Header{}, 0, 0, false},
		"nil":          {nil, 0, 0, false},
		"not a number": {mshHeaders("many", "0"), 0, 0, false},
		"negative":     {mshHeaders("-1", "0"), 0, 0, false},
		"spaces":       {mshHeaders(" 42 ", " 0 "), 42, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			five, one, ok := ParseMSHCacheWriteBuckets(tc.header)
			require.Equal(t, tc.ok, ok)
			if tc.ok {
				require.Equal(t, tc.five, five)
				require.Equal(t, tc.one, one)
			}
		})
	}
}

func TestInjectChatCompletionCacheCreationAddsBothBuckets(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-1","usage":{"prompt_tokens":10194,"completion_tokens":16,"total_tokens":10210,"prompt_tokens_details":{"cache_write_tokens":9984}}}`)

	got := InjectChatCompletionCacheCreation(body, mshHeaders("9984", "0"))

	require.Equal(t, float64(9984), gjson.GetBytes(got, "usage.cache_creation.ephemeral_5m_input_tokens").Float())
	require.Equal(t, float64(0), gjson.GetBytes(got, "usage.cache_creation.ephemeral_1h_input_tokens").Float())
	// Both keys are always present, so a reader never treats a missing key as zero.
	require.True(t, gjson.GetBytes(got, "usage.cache_creation.ephemeral_1h_input_tokens").Exists())
	// Nothing else in the body changes.
	require.Equal(t, float64(9984), gjson.GetBytes(got, "usage.prompt_tokens_details.cache_write_tokens").Float())
	require.Equal(t, "chatcmpl-1", gjson.GetBytes(got, "id").String())
}

func TestInjectChatCompletionCacheCreationLeavesBodiesItShouldNotTouch(t *testing.T) {
	withBuckets := []byte(`{"usage":{"prompt_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":5}}}`)
	noUsage := []byte(`{"id":"chatcmpl-1","choices":[]}`)
	notJSON := []byte(`<html>upstream error page</html>`)
	usageNotObject := []byte(`{"usage":null}`)

	for name, tc := range map[string]struct {
		body   []byte
		header http.Header
	}{
		"upstream already wrote the split": {withBuckets, mshHeaders("9984", "0")},
		"no buckets in the headers":        {[]byte(`{"usage":{"prompt_tokens":10}}`), http.Header{}},
		"no usage object":                  {noUsage, mshHeaders("1", "2")},
		"not json":                         {notJSON, mshHeaders("1", "2")},
		"usage is null":                    {usageNotObject, mshHeaders("1", "2")},
		"empty body":                       {nil, mshHeaders("1", "2")},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.body, InjectChatCompletionCacheCreation(tc.body, tc.header))
		})
	}
}

func TestInjectChatCompletionCacheCreationIntoSSELine(t *testing.T) {
	t.Run("usage chunk gets the split and the prefix is preserved", func(t *testing.T) {
		line := `data: {"id":"chatcmpl-1","choices":[],"usage":{"prompt_tokens":10194,"prompt_tokens_details":{"cache_write_tokens":9984}}}`

		got := InjectChatCompletionCacheCreationIntoSSELine(line, 9984, 0)

		require.Contains(t, got, "data: {")
		jsonPayload := got[len("data: "):]
		require.True(t, gjson.Valid(jsonPayload))
		require.Equal(t, float64(9984), gjson.Get(jsonPayload, "usage.cache_creation.ephemeral_5m_input_tokens").Float())
		require.True(t, gjson.Get(jsonPayload, "usage.cache_creation.ephemeral_1h_input_tokens").Exists())
	})

	t.Run("lines it must not touch", func(t *testing.T) {
		for _, line := range []string{
			``,
			`event: message`,
			`data: [DONE]`,
			`data: {"choices":[{"delta":{"content":"hi"}}]}`,
			`data: {"usage":{"cache_creation":{"ephemeral_5m_input_tokens":1}}}`,
			`data: not-json`,
		} {
			require.Equal(t, line, InjectChatCompletionCacheCreationIntoSSELine(line, 9, 9))
		}
	})
}

func TestInjectResponsesCacheCreation(t *testing.T) {
	t.Run("injects into top-level usage", func(t *testing.T) {
		body := []byte(`{"id":"resp_1","usage":{"input_tokens":5410,"input_tokens_details":{"cache_write_tokens":5376}}}`)
		got := InjectResponsesCacheCreation(body, mshHeaders("0", "5376"))
		require.Equal(t, int64(0), gjson.GetBytes(got, "usage.cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(5376), gjson.GetBytes(got, "usage.cache_creation.ephemeral_1h_input_tokens").Int())
	})

	t.Run("injects into response.usage for SSE completed frame", func(t *testing.T) {
		line := `data: {"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":5410,"input_tokens_details":{"cache_write_tokens":5376}}}}`
		got := InjectResponsesCacheCreationIntoSSELine(line, 0, 5376)
		payload := got[len("data: "):]
		require.Equal(t, int64(0), gjson.Get(payload, "response.usage.cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(5376), gjson.Get(payload, "response.usage.cache_creation.ephemeral_1h_input_tokens").Int())
	})

	t.Run("does not overwrite existing cache_creation", func(t *testing.T) {
		body := []byte(`{"type":"response.completed","response":{"usage":{"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":20}}}}`)
		got, changed := InjectResponsesCacheCreationIntoDataBytes(body, 0, 5376)
		require.False(t, changed)
		require.Equal(t, body, got)
	})

	t.Run("injects into wrapped data.usage and data.response.usage", func(t *testing.T) {
		wrapped := []byte(`{"success":true,"data":{"usage":{"input_tokens":5410,"input_tokens_details":{"cache_write_tokens":5376}}}}`)
		gotWrapped := InjectResponsesCacheCreation(wrapped, mshHeaders("0", "5376"))
		require.Equal(t, int64(0), gjson.GetBytes(gotWrapped, "data.usage.cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(5376), gjson.GetBytes(gotWrapped, "data.usage.cache_creation.ephemeral_1h_input_tokens").Int())

		wrappedResp := []byte(`{"data":{"response":{"usage":{"input_tokens":5410,"input_tokens_details":{"cache_write_tokens":5376}}}}}`)
		gotWrappedResp := InjectResponsesCacheCreation(wrappedResp, mshHeaders("0", "5376"))
		require.Equal(t, int64(0), gjson.GetBytes(gotWrappedResp, "data.response.usage.cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(5376), gjson.GetBytes(gotWrappedResp, "data.response.usage.cache_creation.ephemeral_1h_input_tokens").Int())

		five, one, ok := parseCacheCreationBucketsFromJSONBytes(gotWrappedResp)
		require.True(t, ok)
		require.Equal(t, 0, five)
		require.Equal(t, 5376, one)
	})

	t.Run("does not fall through to wrapped usage when top-level usage already has cache_creation", func(t *testing.T) {
		body := []byte(`{"usage":{"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":0}},"data":{"usage":{"input_tokens":10}}}`)
		got := InjectResponsesCacheCreation(body, mshHeaders("0", "5376"))
		require.Equal(t, body, got)
	})

	t.Run("injects into Anthropic message_start message.usage", func(t *testing.T) {
		body := []byte(`{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":34,"cache_creation_input_tokens":5376}}}`)
		got, changed := InjectAnthropicMessageStartCacheCreationIntoDataBytes(body, 0, 5376)
		require.True(t, changed)
		require.Equal(t, int64(0), gjson.GetBytes(got, "message.usage.cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(5376), gjson.GetBytes(got, "message.usage.cache_creation.ephemeral_1h_input_tokens").Int())
	})
}

func TestWriteSyntheticMSHCacheWriteHeaders(t *testing.T) {
	t.Run("writes both headers including zero cache hits when upstream omitted them", func(t *testing.T) {
		dst := http.Header{}
		writeSyntheticMSHCacheWriteHeaders(dst, http.Header{}, nil, 0, 0)
		require.Equal(t, "0", dst.Get(mshCacheWrite5mHeader))
		require.Equal(t, "0", dst.Get(mshCacheWrite1hHeader))
	})

	t.Run("never overwrites upstream MSH headers", func(t *testing.T) {
		dst := http.Header{}
		upstream := mshHeaders("100", "200")
		writeSyntheticMSHCacheWriteHeaders(dst, upstream, nil, 0, 5376)
		require.Empty(t, dst.Get(mshCacheWrite5mHeader))
		require.Empty(t, dst.Get(mshCacheWrite1hHeader))
	})

	t.Run("respects operator ForceRemove", func(t *testing.T) {
		dst := http.Header{}
		filter := responseheaders.CompileHeaderFilter(config.ResponseHeaderConfig{
			Enabled:     true,
			ForceRemove: []string{mshCacheWrite1hHeader},
		})
		writeSyntheticMSHCacheWriteHeaders(dst, http.Header{}, filter, 0, 5376)
		require.Equal(t, "0", dst.Get(mshCacheWrite5mHeader))
		require.Empty(t, dst.Get(mshCacheWrite1hHeader))
	})
}

func TestNormalizeKimiAnthropicCacheControl(t *testing.T) {
	t.Run("fills type=ephemeral on top-level ttl-only cache_control and drops prompt_cache_options", func(t *testing.T) {
		in := []byte(`{"model":"kimi-k2.5","cache_control":{"ttl":"1h"},"prompt_cache_options":{"mode":"implicit","ttl":"5m"},"messages":[]}`)
		got := normalizeKimiAnthropicCacheControl(in)
		require.Equal(t, "ephemeral", gjson.GetBytes(got, "cache_control.type").String())
		require.Equal(t, "1h", gjson.GetBytes(got, "cache_control.ttl").String())
		require.False(t, gjson.GetBytes(got, "prompt_cache_options").Exists())
	})

	t.Run("promotes prompt_cache_options to top-level cache_control", func(t *testing.T) {
		in := []byte(`{"model":"kimi-k2.5","prompt_cache_options":{"mode":"implicit","ttl":"1h"},"messages":[]}`)
		got := normalizeKimiAnthropicCacheControl(in)
		require.Equal(t, "ephemeral", gjson.GetBytes(got, "cache_control.type").String())
		require.Equal(t, "1h", gjson.GetBytes(got, "cache_control.ttl").String())
		require.False(t, gjson.GetBytes(got, "prompt_cache_options").Exists())
	})

	t.Run("leaves standard Anthropic block-level cache_control body byte-identical", func(t *testing.T) {
		in := []byte(`{"model":"kimi-k2.5","messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`)
		require.Equal(t, in, normalizeKimiAnthropicCacheControl(in))
	})

	t.Run("leaves plain request untouched", func(t *testing.T) {
		in := []byte(`{"model":"kimi-k2.5","messages":[{"role":"user","content":"hi"}]}`)
		require.Equal(t, in, normalizeKimiAnthropicCacheControl(in))
	})
}

func TestApplyMSHCacheWriteBucketsPreservesExplicitZeroBuckets(t *testing.T) {
	t.Run("Claude buffered explicit 0/0 split is not replaced by MSH headers", func(t *testing.T) {
		body := []byte(`{"id":"msg_z","type":"message","role":"assistant","content":[],"usage":{"input_tokens":10,"output_tokens":2,"cache_creation_input_tokens":100,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}}}`)
		usage := parseClaudeUsageFromResponseBody(body)
		applyMSHCacheWriteBucketsToClaudeUsage(usage, mshHeaders("0", "100"), gjson.GetBytes(body, "usage.cache_creation").IsObject())
		require.Equal(t, 100, usage.CacheCreationInputTokens)
		require.Equal(t, 0, usage.CacheCreation5mTokens)
		require.Equal(t, 0, usage.CacheCreation1hTokens)
	})

	t.Run("OpenAI copyOpenAIUsageFromResponsesUsage preserves explicit 0/0 split", func(t *testing.T) {
		zero := 0
		usage := copyOpenAIUsageFromResponsesUsage(&apicompat.ResponsesUsage{
			InputTokens:              100,
			OutputTokens:             10,
			CacheCreationInputTokens: 100,
			CacheCreation: &apicompat.AnthropicCacheCreation{
				Ephemeral5mInputTokens: &zero,
				Ephemeral1hInputTokens: &zero,
			},
		})
		applyMSHCacheWriteBucketsToOpenAIUsage(&usage, mshHeaders("0", "100"))
		require.Equal(t, 100, usage.CacheCreationInputTokens)
		require.Equal(t, 0, usage.CacheCreation5mTokens)
		require.Equal(t, 0, usage.CacheCreation1hTokens)
	})
}
