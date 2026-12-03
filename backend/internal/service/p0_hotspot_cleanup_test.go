package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

var compatSeedReadOnlyProbeSeq atomic.Uint64

func TestJsonSkipStringNoEscMatchesJsonSkipString(t *testing.T) {
	inputs := []string{
		`""`,
		`"simple"`,
		`"with \"escaped\" quotes"`,
		`"even trailing backslashes\\"`,
		`"odd escaped quote \\\""`,
		`"four backslashes\\\\"tail`,
		`"unicode 中文 \u0041 \n\t"`,
		`"unterminated`,
		`"unterminated\"`,
	}
	for _, s := range inputs {
		wantEnd, _, wantOK := jsonSkipString(s, 0)
		gotEnd, gotOK := jsonSkipStringNoEsc(s, 0)
		require.Equal(t, wantEnd, gotEnd, "end mismatch for %q", s)
		require.Equal(t, wantOK, gotOK, "ok mismatch for %q", s)
	}
}

func TestOpenAIRequestBodyHasAccountBoundEncryptedContentFastSkip(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"plain_text", `{"model":"gpt-5","input":[{"role":"user","content":"hello world"}]}`, false},
		{"reasoning_with_encrypted_content", `{"input":[{"type":"reasoning","encrypted_content":"opaque"}]}`, true},
		{"uppercase_content_type", `{"input":[{"content":[{"type":"ENCRYPTED_CONTENT"}]}]}`, true},
		{"mixedcase_object_content_type", `{"input":[{"content":{"type":"Encrypted_Content"}}]}`, true},
		{"unicode_escaped_key", `{"input":[{"type":"reasoning","encrypted_\u0063ontent":"opaque"}]}`, true},
		{"unicode_escaped_type", `{"input":[{"content":[{"type":"\u0065ncrypted_content"}]}]}`, true},
		{"unrelated_encrypted_mention", `{"input":[{"role":"user","content":"talk about encrypted_content"}]}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, openAIRequestBodyHasAccountBoundEncryptedContent([]byte(tc.body)))
		})
	}
}

func TestNeedsOpenAIResponsesClientToolAdaptationFastPathAndFallbacks(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"no_tools_with_custom_in_prompt", `{"model":"gpt-5","input":[{"role":"user","content":"write a custom hook"}]}`, false},
		{"empty_tools_with_custom_call_in_input", `{"model":"gpt-5","tools":[],"input":[{"type":"custom_tool_call"}]}`, false},
		{"function_tools_only_with_custom_text", `{"model":"gpt-5","tools":[{"type":"function","name":"run"}],"input":[{"role":"user","content":"custom css \"escaped\"\nline"}]}`, false},
		{"namespace_only_tools", `{"model":"gpt-5","tools":[{"type":"namespace","name":"ns","tools":[{"type":"function","name":"run"}]}]}`, false},
		{"custom_tool", `{"model":"gpt-5","tools":[{"type":"custom","name":"exec"}]}`, true},
		{"tool_search_tool", `{"model":"gpt-5","tools":[{"type":"tool_search"}]}`, true},
		{"unicode_escaped_type_value", `{"model":"gpt-5","tools":[{"type":"\u0063ustom","name":"exec"}]}`, true},
		{"unicode_escaped_type_key", `{"model":"gpt-5","tools":[{"\u0074ype":"custom","name":"exec"}]}`, true},
		{"unicode_escaped_tools_key", `{"model":"gpt-5","\u0074ools":[{"type":"custom","name":"exec"}]}`, true},
		{"duplicate_tools_last_non_empty_wins", `{"model":"gpt-5","tools":[],"tools":[{"type":"custom","name":"exec"}]}`, true},
		{"duplicate_tools_last_empty_wins", `{"model":"gpt-5","tools":[{"type":"custom","name":"exec"}],"tools":[]}`, false},
		{"non_empty_tools_with_tool_search_output_in_input", `{"model":"gpt-5","tools":[{"type":"function","name":"run"}],"input":[{"type":"tool_search_output","call_id":"c1"}]}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, needsOpenAIResponsesClientToolAdaptation([]byte(tc.body)))
		})
	}
}

func TestCompatSeedJSONSliceReadsWithoutMutatingMemo(t *testing.T) {
	// Unique per invocation so repeated runs (-count=2+) always exercise a genuine miss.
	seq := compatSeedReadOnlyProbeSeq.Add(1)
	raw := fmt.Sprintf(`{"z":"unique_p0_readonly_probe_%d_%d_%s","a":1}`,
		time.Now().UnixNano(), seq, strings.Repeat("a", compatSeedMemoMinItem+64))
	want := legacyNormalizeCompatSeedJSON(json.RawMessage(raw))

	sc := getCanonScratch()
	defer putCanonScratch(sc)

	// Calling compatSeedJSONSlice must produce exact canonical output without
	// inserting into compatSeedMemo (preventing transcript-scan cache churn).
	slice, nextBuf := compatSeedJSONSlice(sc.outBuf, raw, sc)
	sc.outBuf = nextBuf
	require.Equal(t, want, string(slice))
	_, cached := compatSeedMemo.get([]byte(raw))
	require.False(t, cached, "compatSeedJSONSlice should not write misses into compatSeedMemo")

	// Once populated by appendCompatSeedJSON, compatSeedJSONSlice must still hit.
	appended := appendCompatSeedJSON(nil, raw, sc)
	require.Equal(t, want, string(appended))
	cachedVal, cached := compatSeedMemo.get([]byte(raw))
	require.True(t, cached)
	require.Equal(t, want, cachedVal)

	slice2, nextBuf2 := compatSeedJSONSlice(sc.outBuf, raw, sc)
	sc.outBuf = nextBuf2
	require.Equal(t, want, string(slice2))
}

func TestHasDeepSeekNativeReasoningText(t *testing.T) {
	require.False(t, hasDeepSeekNativeReasoningText(gjson.Parse(`null`)))
	require.False(t, hasDeepSeekNativeReasoningText(gjson.Parse(`[]`)))
	require.False(t, hasDeepSeekNativeReasoningText(gjson.Parse(`[{"type":"reasoning_text","text":""}]`)))
	require.False(t, hasDeepSeekNativeReasoningText(gjson.Parse(`[{"type":"output_text","text":"hi"}]`)))
	require.True(t, hasDeepSeekNativeReasoningText(gjson.Parse(`[{"type":"reasoning_text","text":"thought"}]`)))
	require.True(t, hasDeepSeekNativeReasoningText(gjson.Parse(`[{"type":"reasoning_text","text":"\u0041"}]`)))
}
