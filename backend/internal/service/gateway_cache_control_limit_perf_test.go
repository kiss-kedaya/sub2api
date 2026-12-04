//go:build unit

package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEnforceCacheControlLimitFastMatchesGJSON(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "no_cache_control_fast_skip",
			body: `{"model":"claude-sonnet-4","system":[{"type":"text","text":"hello"}],"messages":[{"role":"user","content":[{"type":"text","text":"world"}]}]}`,
		},
		{
			name: "within_limit_four_markers",
			body: `{"system":[{"type":"text","text":"s1","cache_control":{"type":"ephemeral"}}],"tools":[{"name":"t1","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"m1","cache_control":{"type":"ephemeral"}},{"type":"text","text":"m2","cache_control":{"type":"ephemeral"}}]}]}`,
		},
		{
			name: "over_limit_priority_tools_then_messages_then_system",
			body: `{"system":[{"type":"text","text":"s0","cache_control":{"type":"ephemeral"}},{"type":"text","text":"s1","cache_control":{"type":"ephemeral"}}],"tools":[{"name":"t0","cache_control":{"type":"ephemeral"}},{"name":"t1","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"m0","cache_control":{"type":"ephemeral"}},{"type":"text","text":"m1","cache_control":{"type":"ephemeral"}}]}]}`,
		},
		{
			name: "top_level_cache_control_reserves_slot",
			body: `{"cache_control":{"type":"ephemeral"},"system":[{"type":"text","text":"s0","cache_control":{"type":"ephemeral"}}],"tools":[{"name":"t0","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"m0","cache_control":{"type":"ephemeral"}},{"type":"text","text":"m1","cache_control":{"type":"ephemeral"}}]}]}`,
		},
		{
			name: "illegal_thinking_cache_control_removed_in_system_and_messages",
			body: `{"system":[{"type":"thinking","thinking":"x","cache_control":{"type":"ephemeral"}},{"type":"text","text":"s1","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"y","cache_control":{"type":"ephemeral"}},{"type":"text","text":"m1","cache_control":{"type":"ephemeral"}}]}]}`,
		},
		{
			name: "unicode_escaped_cache_control_key_falls_back_to_gjson",
			body: `{"system":[{"type":"thinking","thinking":"x","\u0063ache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"m1"}]}]}`,
		},
		{
			name: "unicode_escaped_thinking_type_falls_back_to_gjson",
			body: `{"messages":[{"role":"assistant","content":[{"type":"\u0074hinking","thinking":"x","cache_control":{"type":"ephemeral"}}]}]}`,
		},
		{
			name: "text_mentions_cache_control_and_unicode_not_keys",
			body: `{"messages":[{"role":"user","content":[{"type":"text","text":"hello cache_control and \u4e2d\u6587"}]}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := enforceCacheControlLimit([]byte(tc.body))
			want := enforceCacheControlLimitGJSON([]byte(tc.body))
			require.True(t, json.Valid(got), "output must be valid JSON: %s", string(got))
			require.JSONEq(t, string(want), string(got))
			// Idempotent.
			require.Equal(t, string(got), string(enforceCacheControlLimit(got)))
		})
	}
}

func buildCacheControlBenchBody(sizeKB int, numMarkers int) []byte {
	var b strings.Builder
	b.Grow(sizeKB*1024 + 4096)
	_, _ = b.WriteString(`{"model":"claude-sonnet-4","max_tokens":4096,"system":[{"type":"text","text":"`)
	_, _ = b.WriteString(strings.Repeat("system instruction text ", 100))
	if numMarkers >= 1 {
		_, _ = b.WriteString(`","cache_control":{"type":"ephemeral"}}],"tools":[{"name":"t0","description":"tool0"`)
	} else {
		_, _ = b.WriteString(`"}],"tools":[{"name":"t0","description":"tool0"`)
	}
	if numMarkers >= 5 {
		_, _ = b.WriteString(`,"cache_control":{"type":"ephemeral"}},{"name":"t1","description":"tool1","cache_control":{"type":"ephemeral"}}],"messages":[`)
	} else {
		_, _ = b.WriteString(`},{"name":"t1","description":"tool1"}],"messages":[`)
	}

	numMessages := max(sizeKB/4, 10)
	chunk := strings.Repeat("user prompt message content payload ", 100)
	msgMarkers := 0
	if numMarkers >= 2 {
		msgMarkers = min(numMarkers-1, 3)
		if numMarkers >= 5 {
			msgMarkers = 3
		}
	}
	for i := 0; i < numMessages; i++ {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		_, _ = b.WriteString(`{"role":"user","content":[{"type":"text","text":"`)
		_, _ = b.WriteString(chunk)
		if i >= numMessages-msgMarkers {
			_, _ = b.WriteString(`","cache_control":{"type":"ephemeral"}}]}`)
		} else {
			_, _ = b.WriteString(`"}]}`)
		}
	}
	_, _ = b.WriteString(`]}`)
	return []byte(b.String())
}

func BenchmarkEnforceCacheControlLimit(b *testing.B) {
	body200NoCC := buildCacheControlBenchBody(200, 0)
	body200FourCC := buildCacheControlBenchBody(200, 4)
	body200OverCC := buildCacheControlBenchBody(200, 6)
	body1MFourCC := buildCacheControlBenchBody(1024, 4)

	b.Run("200KB_0_markers", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body200NoCC)))
		for i := 0; i < b.N; i++ {
			_ = enforceCacheControlLimit(body200NoCC)
		}
	})
	b.Run("200KB_0_markers_gjson_before", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body200NoCC)))
		for i := 0; i < b.N; i++ {
			_ = enforceCacheControlLimitGJSON(body200NoCC)
		}
	})
	b.Run("200KB_4_markers", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body200FourCC)))
		for i := 0; i < b.N; i++ {
			_ = enforceCacheControlLimit(body200FourCC)
		}
	})
	b.Run("200KB_4_markers_gjson_before", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body200FourCC)))
		for i := 0; i < b.N; i++ {
			_ = enforceCacheControlLimitGJSON(body200FourCC)
		}
	})
	b.Run("200KB_6_markers_overlimit", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body200OverCC)))
		for i := 0; i < b.N; i++ {
			_ = enforceCacheControlLimit(body200OverCC)
		}
	})
	b.Run("1MB_4_markers", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body1MFourCC)))
		for i := 0; i < b.N; i++ {
			_ = enforceCacheControlLimit(body1MFourCC)
		}
	})
}
