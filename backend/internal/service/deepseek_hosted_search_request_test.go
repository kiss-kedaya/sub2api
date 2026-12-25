//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareDeepSeekHostedSearchReplacesOnlyHostedTool(t *testing.T) {
	for _, searchType := range []string{"web_search", "web_search_preview", "web_search_preview_2025_03_11", "web_search_2025_08_26"} {
		t.Run(searchType, func(t *testing.T) {
			body := []byte(`{"model":"deepseek-flash","stream":true,"tools":[{"type":"function","name":"local_tool","parameters":{"type":"object"}},{"type":"` + searchType + `"},{"type":"local_shell"}],"tool_choice":{"type":"` + searchType + `"},"input":"news"}`)
			next, changed, err := prepareDeepSeekHostedSearchRequest(body)
			require.NoError(t, err)
			require.True(t, changed)
			require.JSONEq(t, gjson.GetBytes(body, "tools.0").Raw, gjson.GetBytes(next, "tools.0").Raw)
			require.JSONEq(t, gjson.GetBytes(body, "tools.2").Raw, gjson.GetBytes(next, "tools.2").Raw)
			require.Equal(t, "function", gjson.GetBytes(next, "tools.1.type").String())
			require.Equal(t, deepSeekHostedSearchToolName, gjson.GetBytes(next, "tools.1.name").String())
			require.False(t, gjson.GetBytes(next, "tools.1.function").Exists(), "Responses tools require a flat function schema")
			require.Equal(t, int64(10000), gjson.GetBytes(next, "tools.1.parameters.properties.query.maxLength").Int())
			require.Equal(t, int64(1), gjson.GetBytes(next, "tools.1.parameters.properties.count.minimum").Int())
			require.Equal(t, int64(50), gjson.GetBytes(next, "tools.1.parameters.properties.count.maximum").Int())
			require.Equal(t, deepSeekHostedSearchToolName, gjson.GetBytes(next, "tool_choice.name").String())
			require.True(t, gjson.GetBytes(next, "stream").Bool())
		})
	}
}

func TestPrepareDeepSeekHostedSearchCodexContentTypes(t *testing.T) {
	for _, contentTypes := range []string{`["text","image"]`, `["text"]`, `["image","text"]`, `null`} {
		t.Run(contentTypes, func(t *testing.T) {
			body := []byte(`{"model":"deepseek-flash","stream":true,"tools":[{"type":"web_search","external_web_access":true,"indexed_web_access":null,"search_content_types":` + contentTypes + `,"filters":null,"user_location":null}],"tool_choice":{"type":"web_search"},"input":"Find the current documentation"}`)
			next, changed, err := prepareDeepSeekHostedSearchRequest(body)
			require.NoError(t, err)
			require.True(t, changed)
			require.Equal(t, deepSeekHostedSearchToolName, gjson.GetBytes(next, "tools.0.name").String())
			require.Equal(t, deepSeekHostedSearchToolName, gjson.GetBytes(next, "tool_choice.name").String())
			require.False(t, gjson.GetBytes(next, "tools.0.search_content_types").Exists(), "provider-specific options must not leak into the function schema")
			if contentTypes != "null" {
				require.Contains(t, gjson.GetBytes(next, "tools.0.description").String(), "text web results")
				require.Contains(t, gjson.GetBytes(next, "tools.0.description").String(), "image search results are unavailable")
			}
		})
	}
	for _, contentTypes := range []string{`["image"]`, `[]`, `"text"`, `[1]`, `["video"]`, `["text",null]`} {
		t.Run("invalid_"+contentTypes, func(t *testing.T) {
			body := []byte(`{"tools":[{"type":"web_search","search_content_types":` + contentTypes + `}],"input":"news"}`)
			next, changed, err := prepareDeepSeekHostedSearchRequest(body)
			require.Error(t, err)
			require.False(t, changed)
			require.Equal(t, body, next)
		})
	}
}

func TestPrepareDeepSeekHostedSearchRespectsChoiceAndNoSearchRequests(t *testing.T) {
	for _, choice := range []string{`"auto"`, `"required"`, `"none"`} {
		body := []byte(`{"tools":[{"type":"web_search"}],"tool_choice":` + choice + `,"input":"hi"}`)
		next, changed, err := prepareDeepSeekHostedSearchRequest(body)
		require.NoError(t, err)
		require.Equal(t, choice != `"none"`, changed)
		require.Equal(t, choice, gjson.GetBytes(next, "tool_choice").Raw)
		if choice == `"none"` {
			require.Equal(t, body, next)
		}
	}
	body := []byte(`{"input":"hi","tools":[{"type":"function","name":"web_search","parameters":{}}],"extra":{"keep":true}}`)
	next, changed, err := prepareDeepSeekHostedSearchRequest(body)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, body, next, "a client's ordinary search-named function belongs to the client")
}

func TestPrepareDeepSeekHostedSearchRejectsOwnedNameCollision(t *testing.T) {
	for _, tool := range []string{
		`{"type":"function","name":"` + deepSeekHostedSearchToolName + `"}`,
		`{"type":"function","function":{"name":"` + deepSeekHostedSearchToolName + `"}}`,
	} {
		body := []byte(`{"tools":[{"type":"web_search"},` + tool + `],"input":"hi"}`)
		next, changed, err := prepareDeepSeekHostedSearchRequest(body)
		require.ErrorContains(t, err, "conflicts with a client tool")
		require.False(t, changed)
		require.Equal(t, body, next)
	}
}

func TestPrepareDeepSeekHostedSearchOptionsAreKeptOrExplicitlyRejected(t *testing.T) {
	body := []byte(`{"tools":[{"type":"web_search","filters":{"allowed_domains":["EXAMPLE.com","docs.example.com","example.com"]},"user_location":{"type":"approximate","city":"Tokyo"},"search_context_size":"high"}],"input":"news"}`)
	next, changed, err := prepareDeepSeekHostedSearchRequest(body)
	require.NoError(t, err)
	require.True(t, changed)
	description := gjson.GetBytes(next, "tools.0.description").String()
	require.Contains(t, description, "example.com, docs.example.com")
	require.Contains(t, description, "Tokyo")
	require.Contains(t, description, "high")
	domains, err := deepSeekHostedSearchAllowedDomains(gjson.GetBytes(body, "tools.0"))
	require.NoError(t, err)
	require.Equal(t, []string{"example.com", "docs.example.com"}, domains)
	// Codex sends external_web_access=false by default; the live provider still
	// needs external access, so the flag is tolerated instead of failing.
	accepted := []byte(`{"tools":[{"type":"web_search","external_web_access":false}],"input":"news"}`)
	_, acceptedChanged, acceptedErr := prepareDeepSeekHostedSearchRequest(accepted)
	require.NoError(t, acceptedErr)
	require.True(t, acceptedChanged)
	for _, options := range []string{
		`"filters":{"blocked_domains":["example.com"]}`,
		`"indexed_web_access":true`, `"indexed_web_access":"true"`,
		`"search_context_size":"huge"`, `"user_location":"Tokyo"`, `"unrecognized":true`,
		`"filters":{"allowed_domains":["example.com OR site:evil.com"]}`,
		`"filters":{"allowed_domains":["https://example.com"]}`,
		`"filters":{"allowed_domains":["*.example.com"]}`,
		`"filters":{"allowed_domains":["127.0.0.1"]}`,
		`"filters":{"allowed_domains":["127.1"]}`,
		`"filters":{"allowed_domains":["0x7f.0x0.0x0.0x1"]}`,
		`"filters":{"allowed_domains":[]}`,
	} {
		invalid := []byte(`{"tools":[{"type":"web_search",` + options + `}],"input":"news"}`)
		_, changed, err := prepareDeepSeekHostedSearchRequest(invalid)
		require.Error(t, err, options)
		require.False(t, changed)
	}
}

func TestPrepareDeepSeekHostedSearchReplaysHistoryWithoutOrphanTools(t *testing.T) {
	body := []byte(`{"tools":[],"input":[{"type":"web_search_call","id":"ws_old","status":"completed","action":{"type":"search","query":"old question","sources":[{"url":"https://example.com/public"},{"url":"http://127.0.0.1/private"},{"url":"https://user:secret@example.com/"},{"url":"file:///etc/passwd"},{"url":"http://private.internal/data"}]}},{"type":"reasoning","id":"rs_old","encrypted_content":"opaque"},{"type":"function_call","call_id":"local_call","name":"client_tool","arguments":"{}"},{"type":"function_call_output","call_id":"local_call","output":"ok"}]}`)
	next, changed, err := prepareDeepSeekHostedSearchRequest(body)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "message", gjson.GetBytes(next, "input.0.type").String())
	require.Equal(t, "assistant", gjson.GetBytes(next, "input.0.role").String())
	history := gjson.GetBytes(next, "input.0.content.0.text").String()
	require.Contains(t, history, "old question")
	require.Contains(t, history, "https://example.com/public")
	require.NotContains(t, history, "127.0.0.1")
	require.NotContains(t, history, "secret")
	require.NotContains(t, history, "file:")
	require.NotContains(t, history, "private.internal")
	for i := 1; i < 4; i++ {
		require.JSONEq(t, gjson.GetBytes(body, "input").Array()[i].Raw, gjson.GetBytes(next, "input").Array()[i].Raw)
	}
	require.Empty(t, gjson.GetBytes(next, "tools").Array(), "completed history alone must not enable a fresh search")
}

func TestPrepareDeepSeekHostedSearchReplaysHistoryAfterPendingToolOutput(t *testing.T) {
	body := []byte(`{"tools":[],"input":[
		{"type":"function_call","call_id":"call_1","name":"exec_command","arguments":"{}"},
		{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"open_page","url":"https://example.com/page"}},
		{"type":"function_call_output","call_id":"call_1","output":"ok"},
		{"type":"function_call","call_id":"call_2","name":"exec_command","arguments":"{}"},
		{"type":"function_call","call_id":"call_3","name":"exec_command","arguments":"{}"},
		{"type":"web_search_call","id":"ws_2","status":"completed","action":{"type":"search","query":"latest release"}},
		{"type":"function_call_output","call_id":"call_2","output":"two"},
		{"type":"function_call_output","call_id":"call_3","output":"three"},
		{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}
	]}`)
	next, changed, err := prepareDeepSeekHostedSearchRequest(body)
	require.NoError(t, err)
	require.True(t, changed)

	items := gjson.GetBytes(next, "input").Array()
	require.Len(t, items, 9)
	require.Equal(t, "function_call", items[0].Get("type").String())
	require.Equal(t, "call_1", items[0].Get("call_id").String())
	require.Equal(t, "function_call_output", items[1].Get("type").String())
	require.Equal(t, "call_1", items[1].Get("call_id").String())
	require.Equal(t, "message", items[2].Get("type").String())
	require.Equal(t, "assistant", items[2].Get("role").String())
	require.Contains(t, items[2].Get("content.0.text").String(), "[Previous web search]")
	require.Contains(t, items[2].Get("content.0.text").String(), "https://example.com/page")

	require.Equal(t, "function_call", items[3].Get("type").String())
	require.Equal(t, "call_2", items[3].Get("call_id").String())
	require.Equal(t, "function_call", items[4].Get("type").String())
	require.Equal(t, "call_3", items[4].Get("call_id").String())
	require.Equal(t, "function_call_output", items[5].Get("type").String())
	require.Equal(t, "call_2", items[5].Get("call_id").String())
	require.Equal(t, "function_call_output", items[6].Get("type").String())
	require.Equal(t, "call_3", items[6].Get("call_id").String())
	require.Equal(t, "message", items[7].Get("type").String())
	require.Equal(t, "assistant", items[7].Get("role").String())
	require.Contains(t, items[7].Get("content.0.text").String(), "latest release")

	require.Equal(t, "user", items[8].Get("role").String())
	require.Equal(t, "continue", items[8].Get("content.0.text").String())
}

func TestDeepSeekHostedSearchNextRequestPreservesNativeOutputAndOwnsOnlySearch(t *testing.T) {
	request := []byte(`{"model":"deepseek-flash","input":"question","stream":true,"store":true,"previous_response_id":"resp_old","tool_choice":{"type":"function","name":"` + deepSeekHostedSearchToolName + `"},"tools":[{"type":"function","name":"` + deepSeekHostedSearchToolName + `"}],"metadata":{"keep":"opaque"}}`)
	response := []byte(`{"output":[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"opaque-cipher"},{"type":"function_call","id":"fc_1","call_id":"search1","name":"` + deepSeekHostedSearchToolName + `","arguments":"{\"query\":\"latest\"}"},{"type":"function_call","id":"fc_2","call_id":"local2","name":"client_tool","arguments":"{}"}]}`)
	next, err := deepSeekHostedSearchNextRequestWithFetch(request, response, map[string]string{"search1": `{"results":[]}`, "local2": "must-not-attach"}, true)
	require.NoError(t, err)
	items := gjson.GetBytes(next, "input").Array()
	require.Len(t, items, 5)
	require.Equal(t, "user", items[0].Get("role").String())
	require.Equal(t, "question", items[0].Get("content").String())
	require.JSONEq(t, gjson.GetBytes(response, "output.0").Raw, items[1].Raw)
	require.JSONEq(t, gjson.GetBytes(response, "output.1").Raw, items[2].Raw)
	require.JSONEq(t, gjson.GetBytes(response, "output.2").Raw, items[3].Raw)
	require.Equal(t, "function_call_output", items[4].Get("type").String())
	require.Equal(t, "search1", items[4].Get("call_id").String())
	require.NotContains(t, string(next), "must-not-attach")
	require.True(t, gjson.GetBytes(next, "stream").Bool())
	require.False(t, gjson.GetBytes(next, "store").Bool())
	require.False(t, gjson.GetBytes(next, "previous_response_id").Exists())
	require.Equal(t, "auto", gjson.GetBytes(next, "tool_choice").String())
	require.JSONEq(t, gjson.GetBytes(request, "metadata").Raw, gjson.GetBytes(next, "metadata").Raw)
	// A second round retains, rather than repeats, the already-appended result.
	last := []byte(`{"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`)
	final, err := deepSeekHostedSearchNextRequestWithFetch(next, last, nil, true)
	require.NoError(t, err)
	count := 0
	for _, item := range gjson.GetBytes(final, "input").Array() {
		if item.Get("type").String() == "function_call_output" && item.Get("call_id").String() == "search1" {
			count++
		}
	}
	require.Equal(t, 1, count)
	var valid map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(final, &valid))
}

func TestDeepSeekHostedSearchNextRequestRejectsOrphanOwnedCall(t *testing.T) {
	request := []byte(`{"input":[],"stream":false}`)
	response := []byte(`{"output":[{"type":"function_call","call_id":"missing","name":"` + deepSeekHostedSearchToolName + `"}]}`)
	_, err := deepSeekHostedSearchNextRequestWithFetch(request, response, nil, true)
	require.ErrorContains(t, err, "has no result")
}

func TestPrepareDeepSeekHostedSearchNoneStillReplaysHistory(t *testing.T) {
	body := []byte(`{"tool_choice":"none","tools":[{"type":"web_search"},{"type":"function","name":"client_tool","parameters":{}}],"input":[{"type":"web_search_call","status":"completed","action":{"query":"previous question"}}]}`)
	next, changed, err := prepareDeepSeekHostedSearchRequest(body)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "none", gjson.GetBytes(next, "tool_choice").String())
	require.Len(t, gjson.GetBytes(next, "tools").Array(), 1)
	require.Equal(t, "client_tool", gjson.GetBytes(next, "tools.0.name").String())
	require.Equal(t, "message", gjson.GetBytes(next, "input.0.type").String())
	require.NotContains(t, string(next), deepSeekHostedSearchToolName, "history replay must not enable the owned function")
}

func TestDeepSeekHostedSearchNextRequestRejectsDuplicateOwnedResults(t *testing.T) {
	call := `{"type":"function_call","call_id":"same","name":"` + deepSeekHostedSearchToolName + `"}`
	for _, response := range []string{
		`{"output":[` + call + `,` + call + `]}`,
		`{"output":[` + call + `,{"type":"function_call_output","call_id":"same","output":"already there"}]}`,
	} {
		_, err := deepSeekHostedSearchNextRequestWithFetch([]byte(`{"input":[]}`), []byte(response), map[string]string{"same": "owned result"}, true)
		require.Error(t, err)
	}
	_, err := deepSeekHostedSearchNextRequestWithFetch([]byte(`{"input":[{"type":"function_call_output","call_id":"same","output":"previous result"}]}`), []byte(`{"output":[`+call+`]}`), map[string]string{"same": "duplicate result"}, true)
	require.ErrorContains(t, err, "completed owned search call")
}

func TestRepairDeepSeekMissingToolOutputsPairsMissingOutput(t *testing.T) {
	body := []byte(`{"tools":[],"input":[
		{"type":"message","role":"user","content":"run"},
		{"type":"function_call","call_id":"call_1","name":"exec_command","arguments":"{}"},
		{"type":"function_call","call_id":"call_2","name":"exec_command","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_1","output":"ok"},
		{"type":"message","role":"user","content":"continue"}
	]}`)
	next, changed, err := repairDeepSeekMissingToolOutputs(body)
	require.NoError(t, err)
	require.True(t, changed)

	items := gjson.GetBytes(next, "input").Array()
	require.Len(t, items, 6)
	require.Equal(t, "function_call", items[1].Get("type").String())
	require.Equal(t, "call_1", items[1].Get("call_id").String())
	require.Equal(t, "function_call", items[2].Get("type").String())
	require.Equal(t, "call_2", items[2].Get("call_id").String())
	require.Equal(t, "function_call_output", items[3].Get("type").String())
	require.Equal(t, "call_1", items[3].Get("call_id").String())
	require.Equal(t, "function_call_output", items[4].Get("type").String())
	require.Equal(t, "call_2", items[4].Get("call_id").String())
	require.Contains(t, items[4].Get("output").String(), "tool_output_missing")
	require.Equal(t, "message", items[5].Get("type").String())
	require.Equal(t, "continue", items[5].Get("content").String())
}

func TestRepairDeepSeekMissingToolOutputsKeepsCompleteHistory(t *testing.T) {
	body := []byte(`{"tools":[],"input":[
		{"type":"function_call","call_id":"call_1","name":"exec_command","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_1","output":"ok"},
		{"type":"message","role":"user","content":"continue"}
	]}`)
	next, changed, err := repairDeepSeekMissingToolOutputs(body)
	require.NoError(t, err)
	require.False(t, changed)
	require.Len(t, gjson.GetBytes(next, "input").Array(), 3)
}

func TestRepairDeepSeekMissingToolOutputsSkipsContinuationAndMapsCustomTool(t *testing.T) {
	continuation := []byte(`{"previous_response_id":"resp_1","input":[{"type":"function_call","call_id":"call_1","name":"exec_command"}]}`)
	next, changed, err := repairDeepSeekMissingToolOutputs(continuation)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, string(continuation), string(next))

	custom := []byte(`{"input":[{"type":"custom_tool_call","call_id":"ctc_1","name":"apply_patch"}]}`)
	next, changed, err = repairDeepSeekMissingToolOutputs(custom)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "custom_tool_call_output", gjson.GetBytes(next, "input.1.type").String())
	require.Equal(t, "ctc_1", gjson.GetBytes(next, "input.1.call_id").String())
}

func TestRepairThenPrepareDeepSeekHostedSearchPairsMissingOutputBeforeSearchReplay(t *testing.T) {
	body := []byte(`{"tools":[],"input":[
		{"type":"function_call","call_id":"call_1","name":"exec_command","arguments":"{}"},
		{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"open_page","url":"https://example.com/page"}}
	]}`)
	repaired, changed, err := repairDeepSeekMissingToolOutputs(body)
	require.NoError(t, err)
	require.True(t, changed)

	next, changed, err := prepareDeepSeekHostedSearchRequest(repaired)
	require.NoError(t, err)
	require.True(t, changed)

	items := gjson.GetBytes(next, "input").Array()
	require.Len(t, items, 3)
	require.Equal(t, "function_call", items[0].Get("type").String())
	require.Equal(t, "function_call_output", items[1].Get("type").String())
	require.Equal(t, "call_1", items[1].Get("call_id").String())
	require.Contains(t, items[1].Get("output").String(), "tool_output_missing")
	require.Equal(t, "message", items[2].Get("type").String())
	require.Contains(t, items[2].Get("content.0.text").String(), "https://example.com/page")
}

func TestRunDeepSeekHostedSearchAllowsUpTo10000CharQueries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"results":[{"title":"Long query hit","url":"https://example.com/long","snippet":"ok"}]}`)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{
		ID: 41, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "ds-test-key", "base_url": "https://api.deepseek.com"},
	}

	makeCtx := func() *gin.Context {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		return c
	}

	// 500-char query (>128 old cap, <=10000 new cap) must succeed.
	longQuery := strings.Repeat("a", 500)
	argsJSON, err := json.Marshal(map[string]any{"query": longQuery, "count": 3})
	require.NoError(t, err)
	state := &deepSeekHostedSearchState{}
	call := &deepSeekHostedCall{arguments: string(argsJSON)}
	out := svc.runDeepSeekHostedSearch(context.Background(), makeCtx(), account, nil, state, call)
	require.Equal(t, "completed", call.status)
	require.Equal(t, 1, state.searchCount)
	require.Contains(t, out, "Long query hit")

	// 10001-char query must still be rejected cleanly.
	tooLongArgs, err := json.Marshal(map[string]any{"query": strings.Repeat("b", 10001)})
	require.NoError(t, err)
	tooLongCall := &deepSeekHostedCall{arguments: string(tooLongArgs)}
	errOut := svc.runDeepSeekHostedSearch(context.Background(), makeCtx(), account, nil, &deepSeekHostedSearchState{}, tooLongCall)
	require.Contains(t, errOut, "at most 10000 characters")
}
