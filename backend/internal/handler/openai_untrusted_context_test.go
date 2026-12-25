//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

func pageContextItem(name, output string) map[string]any {
	return map[string]any{"type": "function_call_output", "id": "fco_page", "namespace": "agent", "name": name, "output": output}
}

func pageContextRequest(t *testing.T, items ...any) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"model": "gpt-5", "input": items})
	require.NoError(t, err)
	return body
}

var codexTextContextNamesForTest = []string{
	"browser_info",
	"browser_tabs",
	"codex_git_state",
	"latex_document",
	"selected_capabilities",
	"codex_code_review_current_pull_request",
	"codex_code_review_merge_conflict",
	"codex_apps_page_task_chat_reference",
	"codex_apps_artifact_outline",
	"codex_apps_artifact_platform",
	"codex_apps_writing_block_edits",
	"codex_apps_writing_block_edits_part_1_of_2",
	"goal_objective",
	"untrusted_context",
	"untrusted_content",
	"ide_context",
	"proposed_plan",
	"chatgpt_project_instructions",
	"automation_run",
	"custom_future_agent_context",
}

func TestNormalizeCodexUntrustedContextFirstMessage(t *testing.T) {
	open := `{"page_id":null}`
	selected := "Companion Page snapshot part 1 of 1:\n" + `{"page_id":null,"document_view":null}`
	body := pageContextRequest(t, pageContextItem("codex_apps_open_page", open), pageContextItem("codex_apps_selected_page_part_1_of_1", selected), map[string]any{"role": "user", "content": "hello"})
	h := &OpenAIGatewayHandler{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	require.False(t, h.validateFunctionCallOutputRequest(c, body, zap.NewNop()))
	require.Equal(t, 400, w.Code)
	require.Contains(t, w.Body.String(), "function_call_output requires call_id")

	got, changed := normalizeCodexUntrustedContext(body)
	require.True(t, changed)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	require.True(t, h.validateFunctionCallOutputRequest(c, got, zap.NewNop()))
	require.False(t, c.Writer.Written())
	for i, original := range []string{open, selected} {
		item := gjson.GetBytes(got, "input").Array()[i]
		require.Equal(t, "message", item.Get("type").String())
		require.Equal(t, "user", item.Get("role").String())
		require.Contains(t, item.Get("content.0.text").String(), original)
		require.False(t, item.Get("call_id").Exists())
		require.False(t, item.Get("id").Exists())
	}
	require.Equal(t, "hello", gjson.GetBytes(got, "input.2.content").String())
	again, changed := normalizeCodexUntrustedContext(got)
	require.False(t, changed)
	require.Equal(t, got, again)
}

func TestNormalizeCodexAdditionalUntrustedContext(t *testing.T) {
	for _, name := range codexTextContextNamesForTest {
		t.Run(name, func(t *testing.T) {
			output := "external context\nline two"
			if name == "ide_context" {
				output = "# Context from my IDE setup:\n\n## Active file: main.go\n\n## Active selection of the file:\nfunc main() {}"
			}
			contextItem := map[string]any{"type": "function_call_output", "namespace": "agent", "name": name, "output": output}
			body := pageContextRequest(t, contextItem,
				map[string]any{"role": "user", "content": "continue"})
			h := &OpenAIGatewayHandler{}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			require.False(t, h.validateFunctionCallOutputRequest(c, body, zap.NewNop()))
			require.Equal(t, 400, w.Code)
			require.Contains(t, w.Body.String(), "function_call_output requires call_id")

			got, changed := normalizeCodexUntrustedContext(body)
			require.True(t, changed)
			w = httptest.NewRecorder()
			c, _ = gin.CreateTestContext(w)
			require.True(t, h.validateFunctionCallOutputRequest(c, got, zap.NewNop()))
			require.False(t, c.Writer.Written())
			item := gjson.GetBytes(got, "input.0")
			require.Equal(t, "message", item.Get("type").String())
			require.Equal(t, "user", item.Get("role").String())
			require.Equal(t, "<external_"+name+">"+output+"</external_"+name+">", item.Get("content.0.text").String())
			require.False(t, item.Get("call_id").Exists())
			require.Equal(t, "continue", gjson.GetBytes(got, "input.1.content").String())
			again, changed := normalizeCodexUntrustedContext(got)
			require.False(t, changed)
			require.Equal(t, got, again)
		})
	}
}

func TestNormalizeCodexAdditionalUntrustedContextPreservesRealAndMalformedOutputs(t *testing.T) {
	for _, name := range codexTextContextNamesForTest {
		for _, override := range []map[string]any{
			{"call_id": "call_real"},
			{"call_id": nil},
			{"call_id": 42},
			{"namespace": "other"},
			{"namespace": nil},
			{"namespace": 42},
			{"output": []any{map[string]any{"type": "encrypted_content", "encrypted_content": "sealed"}}},
			{"output": nil},
		} {
			item := pageContextItem(name, "context")
			for key, value := range override {
				item[key] = value
			}
			body := pageContextRequest(t, item)
			got, changed := normalizeCodexUntrustedContext(body)
			require.False(t, changed, "name=%s override=%v", name, override)
			require.Equal(t, body, got)
		}
		for _, field := range []string{"namespace", "output"} {
			item := pageContextItem(name, "context")
			delete(item, field)
			body := pageContextRequest(t, item)
			got, changed := normalizeCodexUntrustedContext(body)
			require.False(t, changed)
			require.Equal(t, body, got)
		}
	}
	// 已识别的外部上下文不能让无关的无命名空间/未知命名空间工具结果变成合法条目。
	body := pageContextRequest(t, pageContextItem("browser_info", "tab"),
		map[string]any{"type": "function_call_output", "name": "read_file", "output": "result"})
	got, changed := normalizeCodexUntrustedContext(body)
	require.True(t, changed)
	h := &OpenAIGatewayHandler{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	require.False(t, h.validateFunctionCallOutputRequest(c, got, zap.NewNop()))
	require.Equal(t, 400, w.Code)

	// 历史调用、续传字段与精确数字保持原样。
	body = []byte(`{"model":"gpt-5","previous_response_id":"resp_history","metadata":{"large":9007199254740993},"input":[{"type":"function_call","name":"read_file","call_id":"call_real","arguments":"{}"},{"type":"function_call_output","call_id":"call_real","output":"result"},{"type":"function_call_output","namespace":"agent","name":"goal_objective","output":"finish"}]}`)
	got, changed = normalizeCodexUntrustedContext(body)
	require.True(t, changed)
	require.Equal(t, "resp_history", gjson.GetBytes(got, "previous_response_id").String())
	require.Equal(t, "9007199254740993", gjson.GetBytes(got, "metadata.large").Raw)
	for _, index := range []string{"input.0", "input.1"} {
		require.JSONEq(t, gjson.GetBytes(body, index).Raw, gjson.GetBytes(got, index).Raw)
	}
}

func TestNormalizeCodexAdditionalUntrustedContextBlankCallIDsAndMixedInput(t *testing.T) {
	names := codexTextContextNamesForTest
	for _, callID := range []string{"", " \t\n"} {
		items := make([]any, 0, len(names))
		for _, name := range names {
			item := pageContextItem(name, "context for "+name)
			item["call_id"] = callID
			delete(item, "id")
			items = append(items, item)
		}
		got, changed := normalizeCodexUntrustedContext(pageContextRequest(t, items...))
		require.True(t, changed)
		require.Len(t, gjson.GetBytes(got, "input").Array(), len(names))
		for i, item := range gjson.GetBytes(got, "input").Array() {
			require.Equal(t, "user", item.Get("role").String())
			require.Equal(t, "<external_"+names[i]+">context for "+names[i]+"</external_"+names[i]+">", item.Get("content.0.text").String())
		}
	}
}

func TestNormalizeCodexAdditionalUntrustedContextRejectsDuplicateMembers(t *testing.T) {
	for _, name := range codexTextContextNamesForTest {
		for _, body := range []string{
			`{"input":[{"type":"function_call_output","namespace":"agent","name":"` + name + `","call_id":"real","call_id":"","output":"context"}]}`,
			`{"input":[{"type":"function_call_output","namespace":"agent","name":"` + name + `","output":"first","output":"second"}]}`,
		} {
			got, changed := normalizeCodexUntrustedContext([]byte(body))
			require.False(t, changed)
			require.Equal(t, body, string(got))
		}
	}
}

func TestNormalizeCodexProposedPlanChunks(t *testing.T) {
	chunks := []string{"# Plan\n", " \n\t", "1. Run tests."}
	var items []any
	for _, chunk := range chunks {
		items = append(items, pageContextItem("proposed_plan", chunk))
	}
	got, changed := normalizeCodexUntrustedContext(pageContextRequest(t, items...))
	require.True(t, changed)
	messages := gjson.GetBytes(got, "input").Array()
	require.Len(t, messages, len(chunks))
	for i, message := range messages {
		require.Equal(t, "user", message.Get("role").String())
		require.Equal(t, "<external_proposed_plan>"+chunks[i]+"</external_proposed_plan>", message.Get("content.0.text").String())
	}
}

func TestNormalizeCodexAdditionalUntrustedContextBlankOutput(t *testing.T) {
	for _, name := range codexTextContextNamesForTest {
		for _, output := range []string{"", " \t"} {
			body := pageContextRequest(t, pageContextItem(name, output))
			got, changed := normalizeCodexUntrustedContext(body)
			require.True(t, changed, "name=%s output=%q", name, output)
			require.Equal(t, "<external_"+name+">"+output+"</external_"+name+">", gjson.GetBytes(got, "input.0.content.0.text").String())
		}
	}
}

func TestNormalizeCodexPageContextPreservesHistoryAndToolValidation(t *testing.T) {
	body := []byte(`{"model":"gpt-5","previous_response_id":"resp_history","metadata":{"large":9007199254740993},"input":[{"type":"function_call","name":"read_file","call_id":"call_real","arguments":"{}"},{"type":"function_call_output","call_id":"call_real","output":"result"},{"type":"function_call_output","namespace":"agent","name":"codex_apps_open_page","output":"{\"page_id\":\"page_1\"}"}]}`)
	got, changed := normalizeCodexUntrustedContext(body)
	require.True(t, changed)
	require.Equal(t, "resp_history", gjson.GetBytes(got, "previous_response_id").String())
	require.Equal(t, "9007199254740993", gjson.GetBytes(got, "metadata.large").Raw)
	for _, index := range []string{"input.0", "input.1"} {
		require.JSONEq(t, gjson.GetBytes(body, index).Raw, gjson.GetBytes(got, index).Raw)
	}

	badTool := map[string]any{"type": "function_call_output", "name": "read_file", "output": "result"}
	body = pageContextRequest(t, pageContextItem("codex_apps_open_page", `{"page_id":null}`), badTool)
	got, changed = normalizeCodexUntrustedContext(body)
	require.True(t, changed)
	require.True(t, service.ValidateFunctionCallOutputContextBytes(got).HasFunctionCallOutputMissingCallID)
}

func TestNormalizeCodexPageContextMixedBootstrap(t *testing.T) {
	for _, item := range []map[string]any{
		{"type": "function_call_output", "namespace": "codex_app", "name": "create_thread", "output": delegationEnvelope},
		{"type": "function_call_output", "namespace": "codex_app", "name": "automation_update", "output": "<heartbeat><automation_id>test</automation_id></heartbeat>"},
	} {
		body := pageContextRequest(t, pageContextItem("codex_apps_open_page", `{"page_id":null}`), item)
		got, changed := normalizeCodexUntrustedContext(body)
		require.True(t, changed)
		got, _ = normalizeCodexAutomationBootstrap(got)
		got, _ = normalizeCodexDelegationBootstrap(got)
		require.False(t, service.ValidateFunctionCallOutputContextBytes(got).HasFunctionCallOutput)
	}
}

func TestNormalizeCodexPageContextMultipart(t *testing.T) {
	first := "Companion Page snapshot part 1 of 2:\n" + `{"page_id":"page1","document_view":"hello`
	second := "Companion Page snapshot part 2 of 2:\n" + ` world"}`
	body := pageContextRequest(t, pageContextItem("codex_apps_selected_page_part_1_of_2", first), pageContextItem("codex_apps_selected_page_part_2_of_2", second))
	got, changed := normalizeCodexUntrustedContext(body)
	require.True(t, changed)
	require.Contains(t, gjson.GetBytes(got, "input.0.content.0.text").String(), first)
	require.Contains(t, gjson.GetBytes(got, "input.1.content.0.text").String(), second)
}

func TestNormalizeCodexPageContextRejectsUnrelatedOrMalformedItems(t *testing.T) {
	for _, tc := range []struct {
		name  string
		key   string
		value any
	}{
		{"real call", "call_id", "call_real"},
		{"invalid call id", "call_id", 42},
		{"null call id", "call_id", nil},
		{"other namespace", "namespace", "codex_app"},
		{"missing namespace", "namespace", ""},
		{"empty tool name", "name", ""},
		{"invalid tool name", "name", "Bad_Name!"},
		{"other type", "type", "custom_tool_call_output"},
		{"not JSON", "output", "some text"},
		{"not snapshot", "output", `{"other":null}`},
		{"wrong page id", "output", `{"page_id":1}`},
		{"duplicate snapshot key", "output", `{"page_id":null,"page_id":"other"}`},
		{"part without header", "name", "codex_apps_selected_page_part_1_of_1"},
		{"part out of range", "name", "codex_apps_selected_page_part_2_of_1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := pageContextItem("codex_apps_open_page", `{"page_id":null}`)
			item[tc.key] = tc.value
			body := pageContextRequest(t, item)
			got, changed := normalizeCodexUntrustedContext(body)
			require.False(t, changed)
			require.Equal(t, body, got)
		})
	}
	for _, body := range []string{
		`{"input":[{"type":"function_call_output","namespace":"agent","name":"codex_apps_open_page","call_id":"real","call_id":"","output":"{\"page_id\":null}"}]}`,
		`{"input":[{"type":"function_call_output","namespace":"agent","name":"codex_apps_open_page","output":"{\"page_id\":null}"}]} trailing`,
	} {
		got, changed := normalizeCodexUntrustedContext([]byte(body))
		require.False(t, changed)
		require.Equal(t, body, string(got))
	}
}

// TestOpenAIResponses_FunctionCallOutputMissingCallIDErrorBody 覆盖 HTTP 预校验的
// 错误体格式与可操作提示：绝不能透传上游 500，也不能给出“复用
// previous_response_id”这种无效指引。
func TestOpenAIResponses_FunctionCallOutputMissingCallIDErrorBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-5.1","stream":false,"input":[{"type":"function_call_output","output":"{}"}]}`)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	require.False(t, (&OpenAIGatewayHandler{}).validateFunctionCallOutputRequest(c, body, zap.NewNop()))
	require.Equal(t, http.StatusBadRequest, w.Code)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "invalid_request_error", errorObj["type"])
	message, _ := errorObj["message"].(string)
	require.Contains(t, message, "function_call_output requires call_id on HTTP requests")
	require.Contains(t, message, "untrusted_as_tool_output")
	require.NotContains(t, message, "reuse previous_response_id")
}

// TestOpenAIResponses_FunctionCallOutputWithCallIDPassesValidation 覆盖带 call_id
// 的正常工具续链不受影响。
func TestOpenAIResponses_FunctionCallOutputWithCallIDPassesValidation(t *testing.T) {
	body := []byte(`{"model":"gpt-5.1","stream":false,"input":[{"type":"function_call","call_id":"call_1","name":"read_file","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"result"}]}`)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	require.True(t, (&OpenAIGatewayHandler{}).validateFunctionCallOutputRequest(c, body, zap.NewNop()))
	require.False(t, c.Writer.Written())
}

// TestOpenAIResponses_HTTPContinuationWithPageContextKeepsPreviousResponseID 覆盖
// HTTP + previous_response_id + 页面上下文：续传字段不被删除，归一化后校验通过。
func TestOpenAIResponses_HTTPContinuationWithPageContextKeepsPreviousResponseID(t *testing.T) {
	body := pageContextRequest(t, pageContextItem("codex_apps_open_page", `{"page_id":null}`))
	body = []byte(strings.Replace(string(body), `{"input":`, `{"previous_response_id":"resp_123456","input":`, 1))

	got, changed := normalizeCodexUntrustedContext(body)
	require.True(t, changed)
	require.Equal(t, "resp_123456", gjson.GetBytes(got, "previous_response_id").String())

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	require.True(t, (&OpenAIGatewayHandler{}).validateFunctionCallOutputRequest(c, got, zap.NewNop()))
	require.False(t, c.Writer.Written())

	// 即使客户端直接带着 previous_response_id 发未归一化的页面上下文，HTTP 预校验
	// 也允许透传（上游按 response.id 解析历史），不会本地 400。
	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	require.True(t, (&OpenAIGatewayHandler{}).validateFunctionCallOutputRequest(c, body, zap.NewNop()))
}

// TestOpenAIResponses_HTTPContinuationErrorIsActionable 验证 OAuth/SetupToken
// 账号不允许 HTTP previous_response_id 时的错误可操作、且不是 500。
func TestOpenAIResponses_HTTPContinuationErrorIsActionable(t *testing.T) {
	require.Contains(t, previousResponseIDRequiresAPIKeyMessage, "previous_response_id requires an OpenAI API-key account on HTTP requests")
	require.Contains(t, previousResponseIDRequiresAPIKeyMessage, "WebSocket v2")
	require.Contains(t, previousResponseIDRequiresAPIKeyMessage, "resend the full input without previous_response_id")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, &service.UpstreamFailoverError{
		StatusCode: http.StatusBadRequest,
		Stage:      service.GatewayFailureStageInference,
		Scope:      service.GatewayFailureScopeRequest,
		Reason:     service.OpenAIHTTPContinuationUnsupportedReason,
	}, false)
	require.Equal(t, http.StatusBadRequest, w.Code)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	message, _ := errorObj["message"].(string)
	require.Contains(t, message, "previous_response_id requires an OpenAI API-key account on HTTP requests")
	require.Contains(t, message, "resend the full input without previous_response_id")
}

// TestNormalizeCodexDesktopIssue766MinimalRepro 覆盖 Issue #766 最小复现样本：
// 归一化前本地 400，经 applyCodexBootstrapNormalizations 还原后通过 HTTP 校验。
func TestNormalizeCodexDesktopIssue766MinimalRepro(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"gpt-5.6-sol","stream":true,"input":[{"type":"function_call_output","namespace":"agent","name":"browser_tabs","output":"Browser tab fixture"}]}`)

	h := &OpenAIGatewayHandler{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	require.False(t, h.validateFunctionCallOutputRequest(c, body, zap.NewNop()))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "function_call_output requires call_id")

	result := applyCodexBootstrapNormalizations(newTopHandlerTestContext(), body)
	require.True(t, result.UntrustedContext)
	require.False(t, result.Automation)
	require.False(t, result.Delegation)

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	require.True(t, h.validateFunctionCallOutputRequest(c, result.Body, zap.NewNop()))
	require.False(t, c.Writer.Written())

	item := gjson.GetBytes(result.Body, "input.0")
	require.Equal(t, "message", item.Get("type").String())
	require.Equal(t, "user", item.Get("role").String())
	require.Equal(t, "<external_browser_tabs>Browser tab fixture</external_browser_tabs>", item.Get("content.0.text").String())
	require.False(t, item.Get("call_id").Exists())
}

// TestNormalizeCodexDesktopIssue766All11ContextItemsOrderAndContinuation 覆盖
// Issue #766 全部 11 种新增 Codex Desktop 上下文在多轮续聊中的内容、顺序、数值精度
// 以及大请求体 RequestBodyTop/responsesInputIndex 路径。
func TestNormalizeCodexDesktopIssue766All11ContextItemsOrderAndContinuation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	type contextFixture struct {
		name   string
		output string
	}
	fixtures := []contextFixture{
		{"codex_git_state", "branch=main\nstatus=clean"},
		{"browser_tabs", "<in-app-browser-context>Tab 1: https://example.com</in-app-browser-context>"},
		{"latex_document", `\section{Intro} Hello LaTeX`},
		{"selected_capabilities", `{"capabilities":["web","code"]}`},
		{"codex_code_review_current_pull_request", "PR #766: Fix Codex Desktop context"},
		{"codex_code_review_merge_conflict", "<<<<<<< HEAD\na\n=======\nb\n>>>>>>> branch"},
		{"codex_apps_page_task_chat_reference", "Task comment ref #42"},
		{"codex_apps_artifact_outline", "1. Overview\n2. Details"},
		{"codex_apps_artifact_platform", "slides"},
		{"codex_apps_writing_block_edits", "Edit block 1 -> updated paragraph"},
		{"codex_apps_writing_block_edits_part_1_of_3", "Writing block edits part 1"},
		{"codex_apps_writing_block_edits_part_2_of_3", "Writing block edits part 2"},
		{"codex_apps_writing_block_edits_part_3_of_3", "Writing block edits part 3"},
	}

	items := make([]any, 0, len(fixtures)+3)
	items = append(items,
		map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "turn 1"}}},
		map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "reply 1"}}},
	)
	for _, fx := range fixtures {
		items = append(items, pageContextItem(fx.name, fx.output))
	}
	items = append(items, map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "turn 2"}}})

	rawInput, err := json.Marshal(items)
	require.NoError(t, err)
	baseBody := []byte(`{"model":"gpt-5.6-sol","stream":true,"metadata":{"large":9007199254740993},"input":` + string(rawInput) + `}`)

	for _, tc := range []struct {
		label string
		body  []byte
		ctx   func() *gin.Context
	}{
		{"small_body", baseBody, func() *gin.Context { return nil }},
		{"indexed_large_body", padTopBody(baseBody), newTopHandlerTestContext},
	} {
		t.Run(tc.label, func(t *testing.T) {
			h := &OpenAIGatewayHandler{}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			require.False(t, h.validateFunctionCallOutputRequest(c, tc.body, zap.NewNop()))
			require.Equal(t, http.StatusBadRequest, w.Code)

			ctx := tc.ctx()
			res := applyCodexBootstrapNormalizations(ctx, tc.body)
			require.True(t, res.UntrustedContext)
			require.False(t, res.Automation)
			require.False(t, res.Delegation)

			// 复用同一个 ctx（验证 BodyTop 不返回旧 body 的陈旧索引）
			validateCtx := ctx
			if validateCtx == nil {
				validateCtx = newTopHandlerTestContext()
			}
			require.True(t, h.validateFunctionCallOutputRequest(validateCtx, res.Body, zap.NewNop()))
			require.False(t, validateCtx.Writer.Written())

			require.Equal(t, "9007199254740993", gjson.GetBytes(res.Body, "metadata.large").Raw)
			gotItems := gjson.GetBytes(res.Body, "input").Array()
			require.Len(t, gotItems, len(fixtures)+3)
			require.Equal(t, "turn 1", gotItems[0].Get("content.0.text").String())
			require.Equal(t, "reply 1", gotItems[1].Get("content.0.text").String())
			for i, fx := range fixtures {
				gotItem := gotItems[i+2]
				require.Equal(t, "message", gotItem.Get("type").String())
				require.Equal(t, "user", gotItem.Get("role").String())
				require.Equal(t, "<external_"+fx.name+">"+fx.output+"</external_"+fx.name+">", gotItem.Get("content.0.text").String())
				require.False(t, gotItem.Get("call_id").Exists())
				require.False(t, gotItem.Get("id").Exists())
				require.False(t, gotItem.Get("namespace").Exists())
			}
			require.Equal(t, "turn 2", gotItems[len(fixtures)+2].Get("content.0.text").String())

			again := applyCodexBootstrapNormalizations(ctx, res.Body)
			require.False(t, again.UntrustedContext)
			require.Equal(t, res.Body, again.Body)
		})
	}
}

// TestNormalizeCodexWritingBlockEditsPartVariants 覆盖 writing_block_edits 分片名的
// 合法/非法边界（1 <= N <= M、纯 ASCII 数字、无前导零、无溢出、无多余前后缀、非空正文）。
func TestNormalizeCodexWritingBlockEditsPartVariants(t *testing.T) {
	gin.SetMode(gin.TestMode)
	validNames := []string{
		"codex_apps_writing_block_edits_part_1_of_1",
		"codex_apps_writing_block_edits_part_1_of_2",
		"codex_apps_writing_block_edits_part_2_of_2",
		"codex_apps_writing_block_edits_part_10_of_12",
		"codex_apps_writing_block_edits_part_99_of_100",
	}
	for _, name := range validNames {
		t.Run("valid_"+name, func(t *testing.T) {
			require.True(t, isCodexUntrustedContextCandidate("agent", name))
			body := pageContextRequest(t, pageContextItem(name, "chunk payload"))
			got, changed := normalizeCodexUntrustedContext(body)
			require.True(t, changed)
			require.Equal(t, "<external_"+name+">chunk payload</external_"+name+">", gjson.GetBytes(got, "input.0.content.0.text").String())

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			require.True(t, (&OpenAIGatewayHandler{}).validateFunctionCallOutputRequest(c, got, zap.NewNop()))
			require.False(t, c.Writer.Written())
		})
	}

	invalidNames := []string{
		"codex_apps_writing_block_edits_part_0_of_1",
		"codex_apps_writing_block_edits_part_1_of_0",
		"codex_apps_writing_block_edits_part_0_of_0",
		"codex_apps_writing_block_edits_part_2_of_1",
		"codex_apps_writing_block_edits_part_10_of_9",
		"codex_apps_writing_block_edits_part_01_of_2",
		"codex_apps_writing_block_edits_part_1_of_02",
		"codex_apps_writing_block_edits_part_-1_of_2",
		"codex_apps_writing_block_edits_part_1_of_-2",
		"codex_apps_writing_block_edits_part_+1_of_2",
		"codex_apps_writing_block_edits_part_1_of_+2",
		"codex_apps_writing_block_edits_part_a_of_2",
		"codex_apps_writing_block_edits_part_1_of_b",
		"codex_apps_writing_block_edits_part__of_2",
		"codex_apps_writing_block_edits_part_1_of_",
		"codex_apps_writing_block_edits_part_1_2",
		"codex_apps_writing_block_edits_part_1_OF_2",
		"codex_apps_writing_block_edits_part_1_of_2_extra",
		"codex_apps_writing_block_edits_part_1_of_2_of_3",
		"codex_apps_writing_block_edits_part_ 1_of_2",
		"codex_apps_writing_block_edits_part_1_of_2 ",
		"codex_apps_writing_block_edits_part_1_of_2\n",
		"codex_apps_writing_block_edits_part_99999999999999999999999_of_99999999999999999999999",
		"codex_apps_writing_block_edits_part_\u0661_of_\u0662",
		"Browser_tabs",
		"bad-name",
		"1_leading_digit",
		"has space",
		"has<tag>",
		"",
	}
	for _, name := range invalidNames {
		t.Run("invalid_"+name, func(t *testing.T) {
			require.False(t, isCodexUntrustedContextCandidate("agent", name))
			body := pageContextRequest(t, pageContextItem(name, "chunk payload"))
			got, changed := normalizeCodexUntrustedContext(body)
			require.False(t, changed)
			require.Equal(t, body, got)

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			require.False(t, (&OpenAIGatewayHandler{}).validateFunctionCallOutputRequest(c, got, zap.NewNop()))
			require.Equal(t, http.StatusBadRequest, w.Code)
		})
	}

	// 合法分片名输出为空或纯空白时，也还原为 user 文本避免会话永久 400 卡死。
	for _, blank := range []string{"", " \t\n"} {
		body := pageContextRequest(t, pageContextItem("codex_apps_writing_block_edits_part_1_of_2", blank))
		got, changed := normalizeCodexUntrustedContext(body)
		require.True(t, changed)
		require.Equal(t, "<external_codex_apps_writing_block_edits_part_1_of_2>"+blank+"</external_codex_apps_writing_block_edits_part_1_of_2>", gjson.GetBytes(got, "input.0.content.0.text").String())

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		require.True(t, (&OpenAIGatewayHandler{}).validateFunctionCallOutputRequest(c, got, zap.NewNop()))
		require.False(t, c.Writer.Written())
	}
}

// TestNormalizeCodexDesktopContextPreservesStrictToolPairing 验证扩展归一化绝不放宽
// 正常 function_call_output 的 call_id 配对校验。
func TestNormalizeCodexDesktopContextPreservesStrictToolPairing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &OpenAIGatewayHandler{}

	t.Run("unpaired_normal_tool_output_still_400", func(t *testing.T) {
		for _, body := range [][]byte{
			pageContextRequest(t, map[string]any{"type": "function_call_output", "output": "ok"}),
			pageContextRequest(t, map[string]any{"type": "function_call_output", "name": "shell", "output": "ok"}),
			pageContextRequest(t, map[string]any{"type": "function_call_output", "namespace": "browser", "name": "browser_tabs", "output": "tab"}),
			pageContextRequest(t, map[string]any{"type": "function_call_output", "namespace": "codex_app", "name": "other_tool", "output": "ok"}),
		} {
			res := applyCodexBootstrapNormalizations(newTopHandlerTestContext(), body)
			require.False(t, res.UntrustedContext)
			require.Equal(t, body, res.Body)

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			require.False(t, h.validateFunctionCallOutputRequest(c, res.Body, zap.NewNop()))
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Contains(t, w.Body.String(), "function_call_output requires call_id")
		}
	})

	t.Run("real_call_id_with_known_context_name_keeps_item_reference_validation", func(t *testing.T) {
		item := pageContextItem("browser_tabs", "Tab 1")
		item["call_id"] = "call_real_1"
		body := pageContextRequest(t, item)
		res := applyCodexBootstrapNormalizations(newTopHandlerTestContext(), body)
		require.False(t, res.UntrustedContext)
		require.Equal(t, body, res.Body)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		require.False(t, h.validateFunctionCallOutputRequest(c, res.Body, zap.NewNop()))
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, w.Body.String(), "function_call_output requires item_reference ids matching each call_id")
	})

	t.Run("mixed_known_context_and_unpaired_unknown_tool_still_400", func(t *testing.T) {
		body := pageContextRequest(t,
			pageContextItem("codex_git_state", "branch=main"),
			map[string]any{"type": "function_call_output", "name": "read_file", "output": "file contents"},
		)
		res := applyCodexBootstrapNormalizations(newTopHandlerTestContext(), body)
		require.True(t, res.UntrustedContext)
		require.Equal(t, "message", gjson.GetBytes(res.Body, "input.0.type").String())
		require.Equal(t, "function_call_output", gjson.GetBytes(res.Body, "input.1.type").String())

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		require.False(t, h.validateFunctionCallOutputRequest(c, res.Body, zap.NewNop()))
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, w.Body.String(), "function_call_output requires call_id")
	})
}

// TestNormalizeCodexDesktop0180Cases 覆盖 Codex Desktop 0.180 全部 5 类复现场景
// （含小包与 >64KB 索引大包路径及幂等性）。
func TestNormalizeCodexDesktop0180Cases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &OpenAIGatewayHandler{}

	cases := []struct {
		label     string
		namespace string
		name      string
		output    string
	}{
		{"chatgpt_project_instructions", "agent", "chatgpt_project_instructions", "Always run unit tests."},
		{"automation_run", "agent", "automation_run", "Triggered by daily schedule"},
		{"connector_reconnected", "codex_app", "connector_reconnected", "GitHub connector reconnected"},
		{"arbitrary_agent_future_name", "agent", "future_context_source_v2", "arbitrary payload"},
		{"blank_codex_git_state", "agent", "codex_git_state", "   \n\t "},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			item := map[string]any{
				"type":      "function_call_output",
				"id":        "fco_0180_" + tc.label,
				"namespace": tc.namespace,
				"name":      tc.name,
				"output":    tc.output,
			}
			baseBody := pageContextRequest(t, item, map[string]any{"type": "message", "role": "user", "content": "hi"})
			for _, padded := range []bool{false, true} {
				raw := baseBody
				if padded {
					raw = padTopBody(baseBody)
				}
				ctx := newTopHandlerTestContext()
				res := applyCodexBootstrapNormalizations(ctx, raw)
				require.True(t, res.UntrustedContext)
				require.False(t, res.Automation)
				require.False(t, res.Delegation)

				gotItem := gjson.GetBytes(res.Body, "input.0")
				require.Equal(t, "message", gotItem.Get("type").String())
				require.Equal(t, "user", gotItem.Get("role").String())
				require.Equal(t, "<external_"+tc.name+">"+tc.output+"</external_"+tc.name+">", gotItem.Get("content.0.text").String())
				require.False(t, gotItem.Get("id").Exists())
				require.False(t, gotItem.Get("call_id").Exists())

				w := httptest.NewRecorder()
				vc, _ := gin.CreateTestContext(w)
				require.True(t, h.validateFunctionCallOutputRequest(vc, res.Body, zap.NewNop()))
				require.False(t, vc.Writer.Written())

				again := applyCodexBootstrapNormalizations(newTopHandlerTestContext(), res.Body)
				require.False(t, again.UntrustedContext)
				require.Equal(t, res.Body, again.Body)
			}
		})
	}
}

// TestNormalizeCodexUntrustedContextUnicodeEscapedFields 验证 \u 转义的 type/namespace/name
// 不会被前置快速扫描误跳过。
func TestNormalizeCodexUntrustedContextUnicodeEscapedFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name     string
		body     string
		wantText string
	}{
		{
			name:     "escaped_type_and_browser_tabs",
			body:     `{"model":"gpt-5.6-sol","input":[{"type":"function_\u0063all_output","namespace":"ag\u0065nt","name":"browser_\u0074abs","output":"Browser tab fixture"}]}`,
			wantText: "<external_browser_tabs>Browser tab fixture</external_browser_tabs>",
		},
		{
			name:     "escaped_writing_block_edits_part",
			body:     `{"model":"gpt-5.6-sol","input":[{"type":"function_\u0063all_output","namespace":"agent","name":"codex_apps_writing_block_edits_part_\u0031_of_2","output":"chunk 1"}]}`,
			wantText: "<external_codex_apps_writing_block_edits_part_1_of_2>chunk 1</external_codex_apps_writing_block_edits_part_1_of_2>",
		},
		{
			name:     "escaped_connector_reconnected",
			body:     `{"model":"gpt-5.6-sol","input":[{"type":"function_\u0063all_output","namespace":"codex_\u0061pp","name":"connector_\u0072econnected","output":"reconnected"}]}`,
			wantText: "<external_connector_reconnected>reconnected</external_connector_reconnected>",
		},
	}

	h := &OpenAIGatewayHandler{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, padded := range []bool{false, true} {
				raw := []byte(tc.body)
				if padded {
					raw = padTopBody(raw)
				}
				res := applyCodexBootstrapNormalizations(newTopHandlerTestContext(), raw)
				require.True(t, res.UntrustedContext)
				require.Equal(t, tc.wantText, gjson.GetBytes(res.Body, "input.0.content.0.text").String())

				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				require.True(t, h.validateFunctionCallOutputRequest(c, res.Body, zap.NewNop()))
				require.False(t, c.Writer.Written())
			}
		})
	}
}

func TestNormalizeCodexUntrustedContextEdgeCasesAndPrefilter(t *testing.T) {
	t.Run("non_identifier_unicode_escape_skips_prefilter", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.6-sol","input":[{"type":"message","role":"user","content":"<html> \u003cdiv\u003e \u4e2d\u6587"}]}`)
		require.False(t, mayContainCodexUntrustedContext(body))
		got, changed := normalizeCodexUntrustedContext(body)
		require.False(t, changed)
		require.Equal(t, body, got)
	})

	t.Run("name_length_boundary_128_vs_129", func(t *testing.T) {
		valid128 := strings.Repeat("a", maxCodexUntrustedContextNameLen)
		invalid129 := valid128 + "a"
		require.True(t, isCodexUntrustedContextCandidate("agent", valid128))
		require.False(t, isCodexUntrustedContextCandidate("agent", invalid129))

		got, changed := normalizeCodexUntrustedContext(pageContextRequest(t, pageContextItem(valid128, "ok")))
		require.True(t, changed)
		require.Equal(t, "<external_"+valid128+">ok</external_"+valid128+">", gjson.GetBytes(got, "input.0.content.0.text").String())

		badBody := pageContextRequest(t, pageContextItem(invalid129, "ok"))
		got, changed = normalizeCodexUntrustedContext(badBody)
		require.False(t, changed)
		require.Equal(t, badBody, got)
	})

	t.Run("connector_reconnected_boundaries", func(t *testing.T) {
		// Blank output is normalized under codex_app.
		blankItem := map[string]any{
			"type":      "function_call_output",
			"namespace": "codex_app",
			"name":      "connector_reconnected",
			"output":    "",
		}
		got, changed := normalizeCodexUntrustedContext(pageContextRequest(t, blankItem))
		require.True(t, changed)
		require.Equal(t, "<external_connector_reconnected></external_connector_reconnected>", gjson.GetBytes(got, "input.0.content.0.text").String())

		// Real/null/non-string call_id, non-string output, or unknown namespace must stay rejected.
		for _, override := range []map[string]any{
			{"call_id": "call_1"},
			{"call_id": nil},
			{"call_id": 123},
			{"output": nil},
			{"output": []any{"x"}},
			{"namespace": "browser"},
		} {
			item := map[string]any{
				"type":      "function_call_output",
				"namespace": "codex_app",
				"name":      "connector_reconnected",
				"output":    "ok",
			}
			for k, v := range override {
				item[k] = v
			}
			body := pageContextRequest(t, item)
			got, changed := normalizeCodexUntrustedContext(body)
			require.False(t, changed, "override=%v", override)
			require.Equal(t, body, got)
		}
	})

	t.Run("mixed_history_skips_unrelated_items_and_preserves_order", func(t *testing.T) {
		items := make([]any, 0, 22)
		for i := 0; i < 10; i++ {
			items = append(items, map[string]any{"type": "message", "role": "user", "content": "msg"})
		}
		items = append(items, pageContextItem("chatgpt_project_instructions", "rule 1"))
		for i := 0; i < 10; i++ {
			items = append(items, map[string]any{"type": "message", "role": "assistant", "content": "reply"})
		}
		items = append(items, map[string]any{
			"type":      "function_call_output",
			"namespace": "codex_app",
			"name":      "connector_reconnected",
			"output":    "done",
		})
		body := pageContextRequest(t, items...)
		got, changed := normalizeCodexUntrustedContext(body)
		require.True(t, changed)
		arr := gjson.GetBytes(got, "input").Array()
		require.Len(t, arr, 22)
		require.Equal(t, "msg", arr[0].Get("content").String())
		require.Equal(t, "<external_chatgpt_project_instructions>rule 1</external_chatgpt_project_instructions>", arr[10].Get("content.0.text").String())
		require.Equal(t, "reply", arr[11].Get("content").String())
		require.Equal(t, "<external_connector_reconnected>done</external_connector_reconnected>", arr[21].Get("content.0.text").String())
	})
}
