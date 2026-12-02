package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGeminiNativeRequestToChatCompletions(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"temperature":0.2,"maxOutputTokens":16}}`)
	got, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", body, false)
	require.NoError(t, err)
	require.Equal(t, "gemini-2.5-flash", gjson.GetBytes(got, "model").String())
	require.Equal(t, "user", gjson.GetBytes(got, "messages.0.role").String())
	require.Equal(t, "hi", gjson.GetBytes(got, "messages.0.content").String())
	require.Equal(t, 0.2, gjson.GetBytes(got, "temperature").Float())
	require.Equal(t, int64(16), gjson.GetBytes(got, "max_tokens").Int())
}

func TestGeminiNativeRequestToChatCompletions_ToolsSchemaAndToolConfig(t *testing.T) {
	body := []byte(`{
		"systemInstruction":{"parts":[{"text":"Rule 1"},{"text":"Rule 2"}]},
		"contents":[{"role":"user","parts":[{"text":"Check weather"}]}],
		"tools":[
			{"googleSearch":{}},
			{"codeExecution":{}},
			{"functionDeclarations":[
				{
					"name":"get_weather",
					"description":"Get weather by city",
					"parameters":{
						"type":"OBJECT",
						"properties":{
							"city":{"type":"STRING","nullable":true},
							"days":{"type":"INTEGER"},
							"tags":{"type":"ARRAY","items":{"type":"STRING"}}
						},
						"required":["city"]
					}
				},
				{
					"name":"lookup_stock",
					"parametersJsonSchema":{
						"type":"object",
						"properties":{"symbol":{"type":"string"}}
					}
				}
			]}
		],
		"toolConfig":{
			"functionCallingConfig":{
				"mode":"ANY",
				"allowedFunctionNames":["get_weather"]
			}
		},
		"generationConfig":{
			"temperature":0.4,
			"topP":0.9,
			"maxOutputTokens":256,
			"stopSequences":["DONE"],
			"presencePenalty":0.1,
			"frequencyPenalty":0.2,
			"seed":42,
			"responseMimeType":"application/json",
			"responseSchema":{
				"type":"OBJECT",
				"properties":{"answer":{"type":"STRING","nullable":true}}
			}
		}
	}`)

	got, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", body, false)
	require.NoError(t, err)

	// Multi-part systemInstruction joined
	require.Equal(t, "system", gjson.GetBytes(got, "messages.0.role").String())
	require.Equal(t, "Rule 1\nRule 2", gjson.GetBytes(got, "messages.0.content").String())

	// Only function tools on Chat Completions (no unsupported googleSearch/codeExecution tools)
	require.Equal(t, int64(2), gjson.GetBytes(got, "tools.#").Int())
	require.Equal(t, "function", gjson.GetBytes(got, "tools.0.type").String())
	require.Equal(t, "get_weather", gjson.GetBytes(got, "tools.0.function.name").String())
	require.Equal(t, "Get weather by city", gjson.GetBytes(got, "tools.0.function.description").String())
	require.Equal(t, "object", gjson.GetBytes(got, "tools.0.function.parameters.type").String())
	// nullable:true is preserved as JSON Schema ["string","null"] without the non-standard keyword
	require.Equal(t, `["string","null"]`, gjson.GetBytes(got, "tools.0.function.parameters.properties.city.type").Raw)
	require.False(t, gjson.GetBytes(got, "tools.0.function.parameters.properties.city.nullable").Exists())
	require.Equal(t, "integer", gjson.GetBytes(got, "tools.0.function.parameters.properties.days.type").String())
	require.Equal(t, "array", gjson.GetBytes(got, "tools.0.function.parameters.properties.tags.type").String())
	require.Equal(t, "string", gjson.GetBytes(got, "tools.0.function.parameters.properties.tags.items.type").String())
	require.Equal(t, "lookup_stock", gjson.GetBytes(got, "tools.1.function.name").String())
	require.Equal(t, "string", gjson.GetBytes(got, "tools.1.function.parameters.properties.symbol.type").String())

	// toolConfig ANY + 1 allowed function -> specific OpenAI function tool_choice
	require.Equal(t, "function", gjson.GetBytes(got, "tool_choice.type").String())
	require.Equal(t, "get_weather", gjson.GetBytes(got, "tool_choice.function.name").String())

	// generationConfig extras & structured output with preserved nullability
	require.Equal(t, 0.9, gjson.GetBytes(got, "top_p").Float())
	require.Equal(t, "DONE", gjson.GetBytes(got, "stop.0").String())
	require.Equal(t, 0.1, gjson.GetBytes(got, "presence_penalty").Float())
	require.Equal(t, 0.2, gjson.GetBytes(got, "frequency_penalty").Float())
	require.Equal(t, int64(42), gjson.GetBytes(got, "seed").Int())
	require.Equal(t, "json_schema", gjson.GetBytes(got, "response_format.type").String())
	require.Equal(t, "object", gjson.GetBytes(got, "response_format.json_schema.schema.type").String())
	require.Equal(t, `["string","null"]`, gjson.GetBytes(got, "response_format.json_schema.schema.properties.answer.type").Raw)
	require.False(t, gjson.GetBytes(got, "response_format.json_schema.schema.properties.answer.nullable").Exists())
}

func TestGeminiNativeRequestToChatCompletions_ToolConfigModesAndSnakeCase(t *testing.T) {
	baseTools := `"tools":[{"function_declarations":[{"name":"a"},{"name":"b"}]}]`

	cases := []struct {
		name      string
		toolCfg   string
		checkFunc func(t *testing.T, got []byte)
	}{
		{
			name:    "NONE",
			toolCfg: `"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}`,
			checkFunc: func(t *testing.T, got []byte) {
				require.Equal(t, "none", gjson.GetBytes(got, "tool_choice").String())
			},
		},
		{
			name:    "ANY_no_allowed_names",
			toolCfg: `"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}`,
			checkFunc: func(t *testing.T, got []byte) {
				require.Equal(t, "required", gjson.GetBytes(got, "tool_choice").String())
			},
		},
		{
			name:    "ANY_multi_allowed_names",
			toolCfg: `"tool_config":{"function_calling_config":{"mode":"ANY","allowed_function_names":["a","b"]}}`,
			checkFunc: func(t *testing.T, got []byte) {
				require.Equal(t, "allowed_tools", gjson.GetBytes(got, "tool_choice.type").String())
				require.Equal(t, "required", gjson.GetBytes(got, "tool_choice.allowed_tools.mode").String())
				require.Equal(t, "a", gjson.GetBytes(got, "tool_choice.allowed_tools.tools.0.function.name").String())
				require.Equal(t, "b", gjson.GetBytes(got, "tool_choice.allowed_tools.tools.1.function.name").String())
			},
		},
		{
			name:    "VALIDATED_allows_text_with_allowlist",
			toolCfg: `"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED","allowedFunctionNames":["a"]}}`,
			checkFunc: func(t *testing.T, got []byte) {
				require.Equal(t, "allowed_tools", gjson.GetBytes(got, "tool_choice.type").String())
				require.Equal(t, "auto", gjson.GetBytes(got, "tool_choice.allowed_tools.mode").String())
				require.Equal(t, "a", gjson.GetBytes(got, "tool_choice.allowed_tools.tools.0.function.name").String())
			},
		},
		{
			name:    "AUTO_no_allowed_names",
			toolCfg: `"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}`,
			checkFunc: func(t *testing.T, got []byte) {
				require.Equal(t, "auto", gjson.GetBytes(got, "tool_choice").String())
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"contents":[{"role":"user","parts":[{"text":"go"}]}],` + baseTools + `,` + tc.toolCfg + `}`)
			got, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", body, false)
			require.NoError(t, err)
			tc.checkFunc(t, got)
		})
	}

	// toolConfig must not emit tool_choice when no tools are present
	noTools := []byte(`{"contents":[{"role":"user","parts":[{"text":"go"}]}],"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}}`)
	got, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", noTools, false)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(got, "tool_choice").Exists())
}

func TestGeminiNativeRequestToChatCompletions_EdgeGuards(t *testing.T) {
	t.Run("generated_call_ids_never_collide_with_explicit_call_1", func(t *testing.T) {
		body := []byte(`{
			"contents":[
				{"role":"user","parts":[{"text":"go"}]},
				{"role":"model","parts":[
					{"functionCall":{"name":"fn","args":{"n":1}}},
					{"functionCall":{"id":"call_1","name":"fn","args":{"n":2}}}
				]},
				{"role":"user","parts":[
					{"functionResponse":{"name":"fn","response":{"ok":1}}},
					{"functionResponse":{"id":"call_1","name":"fn","response":{"ok":2}}}
				]}
			]
		}`)
		got, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", body, false)
		require.NoError(t, err)
		id0 := gjson.GetBytes(got, "messages.1.tool_calls.0.id").String()
		id1 := gjson.GetBytes(got, "messages.1.tool_calls.1.id").String()
		require.Equal(t, "call_1", id1)
		require.NotEqual(t, id0, id1)
		require.Equal(t, id0, gjson.GetBytes(got, "messages.2.tool_call_id").String())
		require.Equal(t, "call_1", gjson.GetBytes(got, "messages.3.tool_call_id").String())
	})

	t.Run("rejects_unsupported_non_image_fileData_instead_of_dropping", func(t *testing.T) {
		body := []byte(`{"contents":[{"role":"user","parts":[{"text":"Summarize"},{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.com/doc.pdf"}}]}]}`)
		_, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", body, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "fileData")
	})

	t.Run("rejects_candidateCount_gt_1", func(t *testing.T) {
		body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"candidateCount":2}}`)
		_, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", body, false)
		require.Error(t, err)
		require.ErrorContains(t, err, "candidateCount")
	})
}

func TestGeminiNativeRequestToChatCompletions_MultiTurnToolHistoryAndMedia(t *testing.T) {
	body := []byte(`{
		"system_instruction":{"parts":[{"text":"Be brief"}]},
		"contents":[
			{"role":"user","parts":[
				{"text":"Inspect this"},
				{"inlineData":{"mimeType":"image/png","data":"aW1n"}},
				{"inline_data":{"mime_type":"application/pdf","data":"cGRm"}}
			]},
			{"role":"model","parts":[
				{"text":"internal thought","thought":true},
				{"functionCall":{"name":"get_weather","args":{"city":"Tokyo"}}},
				{"functionCall":{"id":"explicit_2","name":"get_weather","args":{"city":"Osaka"}}}
			]},
			{"role":"user","parts":[
				{"functionResponse":{"name":"get_weather","response":{"temp":21}}},
				{"functionResponse":{"id":"explicit_2","name":"get_weather","response":{"temp":24}}},
				{"text":"Thanks, summarize."}
			]}
		]
	}`)

	got, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", body, false)
	require.NoError(t, err)

	// [0] system, [1] user multimodal, [2] assistant tool_calls, [3] tool call_1, [4] tool explicit_2, [5] user follow-up
	require.Equal(t, int64(6), gjson.GetBytes(got, "messages.#").Int())
	require.Equal(t, "system", gjson.GetBytes(got, "messages.0.role").String())
	require.Equal(t, "Be brief", gjson.GetBytes(got, "messages.0.content").String())

	// Multimodal user turn
	require.Equal(t, "user", gjson.GetBytes(got, "messages.1.role").String())
	require.Equal(t, "text", gjson.GetBytes(got, "messages.1.content.0.type").String())
	require.Equal(t, "image_url", gjson.GetBytes(got, "messages.1.content.1.type").String())
	require.Equal(t, "data:image/png;base64,aW1n", gjson.GetBytes(got, "messages.1.content.1.image_url.url").String())
	require.Equal(t, "file", gjson.GetBytes(got, "messages.1.content.2.type").String())
	require.Equal(t, "data:application/pdf;base64,cGRm", gjson.GetBytes(got, "messages.1.content.2.file.file_data").String())

	// Assistant turn skips thought part and emits both tool_calls
	require.Equal(t, "assistant", gjson.GetBytes(got, "messages.2.role").String())
	require.False(t, gjson.GetBytes(got, "messages.2.content").Exists())
	call1ID := gjson.GetBytes(got, "messages.2.tool_calls.0.id").String()
	require.NotEmpty(t, call1ID)
	require.Equal(t, "get_weather", gjson.GetBytes(got, "messages.2.tool_calls.0.function.name").String())
	require.JSONEq(t, `{"city":"Tokyo"}`, gjson.GetBytes(got, "messages.2.tool_calls.0.function.arguments").String())
	require.Equal(t, "explicit_2", gjson.GetBytes(got, "messages.2.tool_calls.1.id").String())
	require.JSONEq(t, `{"city":"Osaka"}`, gjson.GetBytes(got, "messages.2.tool_calls.1.function.arguments").String())

	// Tool messages immediately follow assistant tool_calls with exact paired IDs
	require.Equal(t, "tool", gjson.GetBytes(got, "messages.3.role").String())
	require.Equal(t, call1ID, gjson.GetBytes(got, "messages.3.tool_call_id").String())
	require.Equal(t, "get_weather", gjson.GetBytes(got, "messages.3.name").String())
	require.JSONEq(t, `{"temp":21}`, gjson.GetBytes(got, "messages.3.content").String())

	require.Equal(t, "tool", gjson.GetBytes(got, "messages.4.role").String())
	require.Equal(t, "explicit_2", gjson.GetBytes(got, "messages.4.tool_call_id").String())
	require.JSONEq(t, `{"temp":24}`, gjson.GetBytes(got, "messages.4.content").String())

	// Remaining user text follows tool messages
	require.Equal(t, "user", gjson.GetBytes(got, "messages.5.role").String())
	require.Equal(t, "Thanks, summarize.", gjson.GetBytes(got, "messages.5.content").String())
}

func TestChatCompletionsToGeminiNative(t *testing.T) {
	raw := []byte(`{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	body, usage := chatCompletionsToGeminiNative(raw, "gemini-2.5-flash")
	require.Equal(t, "hello", gjson.GetBytes(body, "candidates.0.content.parts.0.text").String())
	require.Equal(t, "STOP", gjson.GetBytes(body, "candidates.0.finishReason").String())
	require.Equal(t, 3, usage.InputTokens)
	require.Equal(t, 2, usage.OutputTokens)
	var parsed map[string]any
	require.NoError(t, json.Unmarshal(body, &parsed))
}

func TestChatCompletionsToGeminiNative_ToolCallsReasoningPrecisionAndMaxTokens(t *testing.T) {
	t.Run("preserves_exact_64bit_integers_and_reasoning", func(t *testing.T) {
		raw := []byte(`{
			"choices":[{
				"message":{
					"role":"assistant",
					"reasoning_content":"need weather first",
					"content":null,
					"tool_calls":[
						{"id":"call_1","type":"function","function":{"name":"lookup_invoice","arguments":"{\"invoice_id\":9007199254740993}"}},
						{"id":"call_2","type":"function","function":{"name":"get_time","arguments":""}}
					]
				},
				"finish_reason":"tool_calls"
			}],
			"usage":{"prompt_tokens":10,"completion_tokens":8}
		}`)

		body, usage := chatCompletionsToGeminiNative(raw, "gemini-2.5-flash")
		require.Equal(t, 10, usage.InputTokens)
		require.Equal(t, 8, usage.OutputTokens)
		require.Equal(t, "STOP", gjson.GetBytes(body, "candidates.0.finishReason").String())
		require.Equal(t, int64(3), gjson.GetBytes(body, "candidates.0.content.parts.#").Int())
		require.Equal(t, "need weather first", gjson.GetBytes(body, "candidates.0.content.parts.0.text").String())
		require.True(t, gjson.GetBytes(body, "candidates.0.content.parts.0.thought").Bool())
		require.Equal(t, "call_1", gjson.GetBytes(body, "candidates.0.content.parts.1.functionCall.id").String())
		require.Equal(t, "lookup_invoice", gjson.GetBytes(body, "candidates.0.content.parts.1.functionCall.name").String())
		require.Equal(t, "9007199254740993", gjson.GetBytes(body, "candidates.0.content.parts.1.functionCall.args.invoice_id").Raw)
		require.Equal(t, "call_2", gjson.GetBytes(body, "candidates.0.content.parts.2.functionCall.id").String())
		require.Equal(t, "get_time", gjson.GetBytes(body, "candidates.0.content.parts.2.functionCall.name").String())
		require.True(t, gjson.GetBytes(body, "candidates.0.content.parts.2.functionCall.args").IsObject())
	})

	t.Run("omits_truncated_tool_call_on_length_finish_reason", func(t *testing.T) {
		raw := []byte(`{
			"choices":[{
				"message":{
					"role":"assistant",
					"tool_calls":[
						{"id":"call_ok","type":"function","function":{"name":"good_fn","arguments":"{\"ok\":true}"}},
						{"id":"call_trunc","type":"function","function":{"name":"bad_fn","arguments":"{\"city\":\"Tok"}}
					]
				},
				"finish_reason":"length"
			}],
			"usage":{"prompt_tokens":10,"completion_tokens":8}
		}`)

		body, _ := chatCompletionsToGeminiNative(raw, "gemini-2.5-flash")
		require.Equal(t, "MAX_TOKENS", gjson.GetBytes(body, "candidates.0.finishReason").String())
		require.Equal(t, int64(1), gjson.GetBytes(body, "candidates.0.content.parts.#").Int())
		require.Equal(t, "good_fn", gjson.GetBytes(body, "candidates.0.content.parts.0.functionCall.name").String())
	})
}

func TestGeminiBridgeToolCallingRoundTrip_ChatAndResponses(t *testing.T) {
	geminiToolReq := []byte(`{
		"contents":[{"role":"user","parts":[{"text":"Weather in Tokyo?"}]}],
		"tools":[
			{"googleSearch":{}},
			{"codeExecution":{}},
			{"functionDeclarations":[{
				"name":"get_weather",
				"description":"Weather lookup",
				"parameters":{"type":"OBJECT","properties":{"city":{"type":"STRING"}},"required":["city"]}
			}]}
		],
		"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}
	}`)

	for _, protocol := range []string{APIProtocolChatCompletions, APIProtocolResponses} {
		for _, stream := range []bool{false, true} {
			name := protocol + "/buffered"
			if stream {
				name = protocol + "/stream"
			}
			t.Run(name, func(t *testing.T) {
				var capturedBody []byte
				svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(req *http.Request) (*http.Response, error) {
					var err error
					capturedBody, err = io.ReadAll(req.Body)
					require.NoError(t, err)
					if protocol == APIProtocolChatCompletions {
						if stream {
							sse := "" +
								"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking...\"},\"finish_reason\":null}]}\n\n" +
								"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_abc\",\"type\":\"function\",\"function\":{\"name\":\"get_weather\",\"arguments\":\"{\\\"ci\"}}]},\"finish_reason\":null}]}\n\n" +
								"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"ty\\\":\\\"Tokyo\\\",\\\"seq\\\":9007199254740993}\"}}]},\"finish_reason\":null}]}\n\n" +
								"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
								"data: {\"choices\":[],\"usage\":" + geminiBridgeChatUsage + "}\n\n" +
								"data: [DONE]\n\n"
							return geminiBridgeResponse(sse), nil
						}
						return geminiBridgeResponse(`{"choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_abc","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Tokyo\",\"seq\":9007199254740993}"}}]},"finish_reason":"tool_calls"}],"usage":` + geminiBridgeChatUsage + `}`), nil
					}
					if stream {
						sse := "" +
							"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_abc\",\"name\":\"get_weather\",\"arguments\":\"\"}}\n\n" +
							"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":0,\"delta\":\"{\\\"city\\\":\\\"Tokyo\\\",\\\"seq\\\":9007199254740993}\"}\n\n" +
							"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":" + geminiBridgeResponsesUsage + "}}\n\n"
						return geminiBridgeResponse(sse), nil
					}
					return geminiBridgeResponse(`{"id":"resp_1","model":"gemini-2.5-flash","status":"completed","output":[{"type":"function_call","call_id":"call_abc","name":"get_weather","arguments":"{\"city\":\"Tokyo\",\"seq\":9007199254740993}"}],"usage":` + geminiBridgeResponsesUsage + `}`), nil
				}}}

				c, rec := geminiBridgeContext()
				action := "generateContent"
				if stream {
					action = "streamGenerateContent"
				}
				result, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(protocol), "gemini-2.5-flash", action, stream, geminiToolReq)
				require.NoError(t, err, rec.Body.String())
				require.Equal(t, http.StatusOK, rec.Code)

				// Upstream request carries normalized tools + tool_choice (without bare code_execution)
				if protocol == APIProtocolChatCompletions {
					require.Equal(t, int64(1), gjson.GetBytes(capturedBody, "tools.#").Int())
					require.Equal(t, "get_weather", gjson.GetBytes(capturedBody, "tools.0.function.name").String())
					require.Equal(t, "object", gjson.GetBytes(capturedBody, "tools.0.function.parameters.type").String())
					require.Equal(t, "auto", gjson.GetBytes(capturedBody, "tool_choice").String())
				} else {
					require.Equal(t, int64(2), gjson.GetBytes(capturedBody, "tools.#").Int())
					require.Equal(t, "web_search", gjson.GetBytes(capturedBody, "tools.0.type").String())
					require.Equal(t, "function", gjson.GetBytes(capturedBody, "tools.1.type").String())
					require.Equal(t, "get_weather", gjson.GetBytes(capturedBody, "tools.1.name").String())
					require.Equal(t, "auto", gjson.GetBytes(capturedBody, "tool_choice").String())
				}

				// Downstream Gemini client receives functionCall part with exact parsed args
				var final []byte
				var sawThought bool
				if stream {
					require.NotNil(t, result.FirstTokenMs)
					forEachOpenAISSEDataPayload(rec.Body.String(), func(data []byte) {
						if gjson.GetBytes(data, "candidates.0.content.parts.0.thought").Bool() {
							sawThought = true
						}
						final = data
					})
					if protocol == APIProtocolChatCompletions {
						require.True(t, sawThought)
					}
				} else {
					final = rec.Body.Bytes()
				}
				require.Equal(t, "STOP", gjson.GetBytes(final, "candidates.0.finishReason").String())
				require.Equal(t, "call_abc", gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall.id").String())
				require.Equal(t, "get_weather", gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall.name").String())
				require.Equal(t, "Tokyo", gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall.args.city").String())
				require.Equal(t, "9007199254740993", gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall.args.seq").Raw)
				require.Equal(t, int64(1000), gjson.GetBytes(final, "usageMetadata.promptTokenCount").Int())
			})
		}
	}
}

func TestGeminiBridgeStreamToolCalls_MixedIndexesDistinctIDsAndTruncation(t *testing.T) {
	t.Run("explicit_and_unindexed_distinct_ids_stay_separate", func(t *testing.T) {
		sse := "" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"fn_a\",\"arguments\":\"{\\\"k\\\":1}\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"id\":\"call_b\",\"type\":\"function\",\"function\":{\"name\":\"fn_b\",\"arguments\":\"{\\\"k\\\":2}\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"call_c\",\"type\":\"function\",\"function\":{\"name\":\"fn_c\",\"arguments\":\"{\\\"k\\\":3}\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"call_d\",\"type\":\"function\",\"function\":{\"name\":\"fn_d\",\"arguments\":\"{\\\"k\\\":4}\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":" + geminiBridgeChatUsage + "}\n\n" +
			"data: [DONE]\n\n"
		svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
			return geminiBridgeResponse(sse), nil
		}}}
		c, rec := geminiBridgeContext()
		_, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(APIProtocolChatCompletions), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
		require.NoError(t, err)
		var final []byte
		forEachOpenAISSEDataPayload(rec.Body.String(), func(data []byte) { final = data })
		require.Equal(t, int64(4), gjson.GetBytes(final, "candidates.0.content.parts.#").Int())
		require.Equal(t, "call_a", gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall.id").String())
		require.Equal(t, "call_b", gjson.GetBytes(final, "candidates.0.content.parts.1.functionCall.id").String())
		require.Equal(t, "call_c", gjson.GetBytes(final, "candidates.0.content.parts.2.functionCall.id").String())
		require.Equal(t, "call_d", gjson.GetBytes(final, "candidates.0.content.parts.3.functionCall.id").String())
	})

	t.Run("stream_length_truncation_omits_incomplete_tool_call", func(t *testing.T) {
		sse := "" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_trunc\",\"type\":\"function\",\"function\":{\"name\":\"get_weather\",\"arguments\":\"{\\\"city\\\":\\\"Tok\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":" + geminiBridgeChatUsage + "}\n\n" +
			"data: [DONE]\n\n"
		svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
			return geminiBridgeResponse(sse), nil
		}}}
		c, rec := geminiBridgeContext()
		_, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(APIProtocolChatCompletions), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
		require.NoError(t, err)
		var final []byte
		forEachOpenAISSEDataPayload(rec.Body.String(), func(data []byte) { final = data })
		require.Equal(t, "MAX_TOKENS", gjson.GetBytes(final, "candidates.0.finishReason").String())
		require.False(t, gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall").Exists())
		require.Equal(t, int64(1000), gjson.GetBytes(final, "usageMetadata.promptTokenCount").Int())
	})

	t.Run("unindexed_first_delta_merges_with_indexed_continuation_by_same_id", func(t *testing.T) {
		sse := "" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"x\\\":\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"function\":{\"arguments\":\"1}\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_b\",\"type\":\"function\",\"function\":{\"name\":\"other\",\"arguments\":\"{\\\"y\\\":2}\"}}]},\"finish_reason\":null}]}\n\n" +
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":" + geminiBridgeChatUsage + "}\n\n" +
			"data: [DONE]\n\n"
		svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
			return geminiBridgeResponse(sse), nil
		}}}
		c, rec := geminiBridgeContext()
		_, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(APIProtocolChatCompletions), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
		require.NoError(t, err)
		var final []byte
		forEachOpenAISSEDataPayload(rec.Body.String(), func(data []byte) { final = data })
		require.Equal(t, int64(2), gjson.GetBytes(final, "candidates.0.content.parts.#").Int())
		require.Equal(t, "call_a", gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall.id").String())
		require.Equal(t, "lookup", gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall.name").String())
		require.Equal(t, int64(1), gjson.GetBytes(final, "candidates.0.content.parts.0.functionCall.args.x").Int())
		require.Equal(t, "call_b", gjson.GetBytes(final, "candidates.0.content.parts.1.functionCall.id").String())
		require.Equal(t, "other", gjson.GetBytes(final, "candidates.0.content.parts.1.functionCall.name").String())
		require.Equal(t, int64(2), gjson.GetBytes(final, "candidates.0.content.parts.1.functionCall.args.y").Int())
	})
}

func TestGeminiNativeRequestToChatCompletions_HostedSearchPolicySchemaBoundsAndCandidateAliases(t *testing.T) {
	t.Run("hosted_search_policy_separated_from_function_calling_config", func(t *testing.T) {
		noneReq := []byte(`{
			"contents":[{"role":"user","parts":[{"text":"Search latest news"}]}],
			"tools":[
				{"googleSearch":{}},
				{"functionDeclarations":[{"name":"lookup","parameters":{"type":"OBJECT"}}]}
			],
			"toolConfig":{"functionCallingConfig":{"mode":"NONE"}}
		}`)
		chatBody, err := geminiNativeRequestToChatCompletionsWithOptions("gemini-2.5-flash", noneReq, false, true)
		require.NoError(t, err)
		require.Equal(t, "allowed_tools", gjson.GetBytes(chatBody, "tool_choice.type").String())
		require.Equal(t, "auto", gjson.GetBytes(chatBody, "tool_choice.allowed_tools.mode").String())
		require.Equal(t, int64(1), gjson.GetBytes(chatBody, "tool_choice.allowed_tools.tools.#").Int())
		require.Equal(t, "web_search", gjson.GetBytes(chatBody, "tool_choice.allowed_tools.tools.0.type").String())

		// Verify Responses lowering flattens allowed_tools cleanly.
		var cr apicompat.ChatCompletionsRequest
		require.NoError(t, json.Unmarshal(chatBody, &cr))
		respReq, err := apicompat.ChatCompletionsToResponses(&cr)
		require.NoError(t, err)
		respBytes, err := json.Marshal(respReq)
		require.NoError(t, err)
		require.Equal(t, "allowed_tools", gjson.GetBytes(respBytes, "tool_choice.type").String())
		require.Equal(t, "auto", gjson.GetBytes(respBytes, "tool_choice.mode").String())
		require.Equal(t, "web_search", gjson.GetBytes(respBytes, "tool_choice.tools.0.type").String())

		// ANY without allowlist + 2 functions + googleSearch must require one of the functions, not web_search.
		anyMultiReq := []byte(`{
			"contents":[{"role":"user","parts":[{"text":"Call a function"}]}],
			"tools":[
				{"googleSearch":{}},
				{"functionDeclarations":[
					{"name":"lookup","parameters":{"type":"OBJECT"}},
					{"name":"calc","parameters":{"type":"OBJECT"}}
				]}
			],
			"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}
		}`)
		chatAny, err := geminiNativeRequestToChatCompletionsWithOptions("gemini-2.5-flash", anyMultiReq, false, true)
		require.NoError(t, err)
		require.Equal(t, "allowed_tools", gjson.GetBytes(chatAny, "tool_choice.type").String())
		require.Equal(t, "required", gjson.GetBytes(chatAny, "tool_choice.allowed_tools.mode").String())
		require.Equal(t, int64(2), gjson.GetBytes(chatAny, "tool_choice.allowed_tools.tools.#").Int())
		require.Equal(t, "lookup", gjson.GetBytes(chatAny, "tool_choice.allowed_tools.tools.0.function.name").String())
		require.Equal(t, "calc", gjson.GetBytes(chatAny, "tool_choice.allowed_tools.tools.1.function.name").String())

		// ANY without allowlist + 1 function + googleSearch pins that single function.
		anySingleReq := []byte(`{
			"contents":[{"role":"user","parts":[{"text":"Call lookup"}]}],
			"tools":[
				{"googleSearch":{}},
				{"functionDeclarations":[{"name":"lookup","parameters":{"type":"OBJECT"}}]}
			],
			"toolConfig":{"functionCallingConfig":{"mode":"ANY"}}
		}`)
		chatAnySingle, err := geminiNativeRequestToChatCompletionsWithOptions("gemini-2.5-flash", anySingleReq, false, true)
		require.NoError(t, err)
		require.Equal(t, "function", gjson.GetBytes(chatAnySingle, "tool_choice.type").String())
		require.Equal(t, "lookup", gjson.GetBytes(chatAnySingle, "tool_choice.function.name").String())
	})

	t.Run("gemini_proto_schema_string_bounds_converted_to_integers", func(t *testing.T) {
		req := []byte(`{
			"contents":[{"role":"user","parts":[{"text":"Extract tags"}]}],
			"tools":[{
				"functionDeclarations":[
					{
						"name":"proto_fn",
						"parameters":{
							"type":"OBJECT",
							"minProperties":"1",
							"maxProperties":"4",
							"properties":{
								"tags":{
									"type":"ARRAY",
									"minItems":"2",
									"maxItems":"5",
									"items":{"type":"STRING","minLength":"1","maxLength":"32"}
								}
							}
						}
					},
					{
						"name":"json_schema_fn",
						"parametersJsonSchema":{
							"type":"object",
							"properties":{
								"tags":{"type":"array","minItems":3,"items":{"type":"string"}}
							}
						}
					}
				]
			}],
			"generationConfig":{
				"responseMimeType":"application/json",
				"responseSchema":{
					"type":"OBJECT",
					"properties":{
						"items":{"type":"ARRAY","minItems":"2","items":{"type":"STRING"}}
					}
				}
			}
		}`)
		out, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", req, false)
		require.NoError(t, err)

		require.Equal(t, gjson.Number, gjson.GetBytes(out, "tools.0.function.parameters.minProperties").Type)
		require.Equal(t, int64(1), gjson.GetBytes(out, "tools.0.function.parameters.minProperties").Int())
		require.Equal(t, int64(4), gjson.GetBytes(out, "tools.0.function.parameters.maxProperties").Int())
		require.Equal(t, gjson.Number, gjson.GetBytes(out, "tools.0.function.parameters.properties.tags.minItems").Type)
		require.Equal(t, int64(2), gjson.GetBytes(out, "tools.0.function.parameters.properties.tags.minItems").Int())
		require.Equal(t, int64(5), gjson.GetBytes(out, "tools.0.function.parameters.properties.tags.maxItems").Int())
		require.Equal(t, gjson.Number, gjson.GetBytes(out, "tools.0.function.parameters.properties.tags.items.minLength").Type)
		require.Equal(t, int64(1), gjson.GetBytes(out, "tools.0.function.parameters.properties.tags.items.minLength").Int())
		require.Equal(t, int64(32), gjson.GetBytes(out, "tools.0.function.parameters.properties.tags.items.maxLength").Int())

		require.Equal(t, gjson.Number, gjson.GetBytes(out, "tools.1.function.parameters.properties.tags.minItems").Type)
		require.Equal(t, int64(3), gjson.GetBytes(out, "tools.1.function.parameters.properties.tags.minItems").Int())

		require.Equal(t, gjson.Number, gjson.GetBytes(out, "response_format.json_schema.schema.properties.items.minItems").Type)
		require.Equal(t, int64(2), gjson.GetBytes(out, "response_format.json_schema.schema.properties.items.minItems").Int())
	})

	t.Run("candidate_count_guard_handles_mixed_aliases_and_quoted_integers", func(t *testing.T) {
		mixedSnakeInCamel := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"candidate_count":2}}`)
		_, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", mixedSnakeInCamel, false)
		require.Error(t, err)
		require.Contains(t, err.Error(), "candidateCount")

		quotedCount := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"candidateCount":"2"}}`)
		_, err = geminiNativeRequestToChatCompletions("gemini-2.5-flash", quotedCount, false)
		require.Error(t, err)
		require.Contains(t, err.Error(), "candidateCount")

		camelPrecedence := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"candidateCount":1,"candidate_count":2,"max_output_tokens":"64"}}`)
		out, err := geminiNativeRequestToChatCompletions("gemini-2.5-flash", camelPrecedence, false)
		require.NoError(t, err)
		require.Equal(t, int64(64), gjson.GetBytes(out, "max_tokens").Int())
	})
}

func TestGeminiBridgeHostedWebSearch_BillingAndGroundingMetadata(t *testing.T) {
	reqBody := []byte(`{
		"contents":[{"role":"user","parts":[{"text":"What is the latest release?"}]}],
		"tools":[{"googleSearch":{}}]
	}`)

	t.Run("responses_buffered_counts_search_and_returns_grounding_sources", func(t *testing.T) {
		respJSON := `{
			"id":"resp_ws_1",
			"model":"gemini-2.5-flash",
			"status":"completed",
			"output":[
				{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"search","query":"latest release notes"}},
				{
					"type":"message",
					"role":"assistant",
					"content":[{
						"type":"output_text",
						"text":"The latest release shipped yesterday.",
						"annotations":[
							{"type":"url_citation","url":"https://docs.example.com/hidden-source","title":"Release Docs","start_index":0,"end_index":36}
						]
					}]
				}
			],
			"usage":` + geminiBridgeResponsesUsage + `
		}`
		svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
			return geminiBridgeResponse(respJSON), nil
		}}}
		c, rec := geminiBridgeContext()
		result, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(APIProtocolResponses), "gemini-2.5-flash", "generateContent", false, reqBody)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 1, result.SearchCount)

		body := rec.Body.Bytes()
		require.Equal(t, "The latest release shipped yesterday.", gjson.GetBytes(body, "candidates.0.content.parts.0.text").String())
		require.Equal(t, "https://docs.example.com/hidden-source", gjson.GetBytes(body, "candidates.0.groundingMetadata.groundingChunks.0.web.uri").String())
		require.Equal(t, "Release Docs", gjson.GetBytes(body, "candidates.0.groundingMetadata.groundingChunks.0.web.title").String())
		require.Equal(t, "latest release notes", gjson.GetBytes(body, "candidates.0.groundingMetadata.webSearchQueries.0").String())
	})

	t.Run("responses_stream_dedups_search_count_and_returns_grounding_sources", func(t *testing.T) {
		sse := "" +
			"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"web_search_call\",\"id\":\"ws_1\",\"status\":\"completed\",\"action\":{\"type\":\"search\",\"query\":\"latest release notes\"}}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":1,\"content_index\":0,\"delta\":\"The latest release shipped yesterday.\"}\n\n" +
			"event: response.output_text.annotation.added\ndata: {\"type\":\"response.output_text.annotation.added\",\"output_index\":1,\"content_index\":0,\"annotation\":{\"type\":\"url_citation\",\"url\":\"https://docs.example.com/hidden-source\",\"title\":\"Release Docs\"}}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ws_2\",\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"id\":\"ws_1\",\"status\":\"completed\",\"action\":{\"type\":\"search\",\"query\":\"latest release notes\"}},{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"The latest release shipped yesterday.\",\"annotations\":[{\"type\":\"url_citation\",\"url\":\"https://docs.example.com/hidden-source\",\"title\":\"Release Docs\"}]}]}],\"usage\":" + geminiBridgeResponsesUsage + "}}\n\n"
		svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
			return geminiBridgeResponse(sse), nil
		}}}
		c, rec := geminiBridgeContext()
		result, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(APIProtocolResponses), "gemini-2.5-flash", "streamGenerateContent", true, reqBody)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 1, result.SearchCount)

		var final []byte
		forEachOpenAISSEDataPayload(rec.Body.String(), func(data []byte) { final = data })
		require.Equal(t, "STOP", gjson.GetBytes(final, "candidates.0.finishReason").String())
		require.Equal(t, int64(1), gjson.GetBytes(final, "candidates.0.groundingMetadata.groundingChunks.#").Int())
		require.Equal(t, "https://docs.example.com/hidden-source", gjson.GetBytes(final, "candidates.0.groundingMetadata.groundingChunks.0.web.uri").String())
		require.Equal(t, "Release Docs", gjson.GetBytes(final, "candidates.0.groundingMetadata.groundingChunks.0.web.title").String())
		require.Equal(t, "latest release notes", gjson.GetBytes(final, "candidates.0.groundingMetadata.webSearchQueries.0").String())
	})
}

func TestGeminiNativeOpenAICompat_BaseURLValidationAndSelfOperatedGuard(t *testing.T) {
	reqBody := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)

	t.Run("rejects_invalid_or_disallowed_base_url_before_dial", func(t *testing.T) {
		called := false
		svc := &GeminiMessagesCompatService{
			cfg: &config.Config{
				Security: config.SecurityConfig{
					URLAllowlist: config.URLAllowlistConfig{
						Enabled:           true,
						UpstreamHosts:     []string{"api.allowed.example"},
						AllowPrivateHosts: false,
						AllowInsecureHTTP: false,
					},
				},
			},
			httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
				called = true
				return geminiBridgeResponse(`{}`), nil
			}},
		}
		acc := geminiBridgeAccount(APIProtocolChatCompletions)
		acc.Credentials["base_url"] = "http://127.0.0.1:8080/v1"
		c, rec := geminiBridgeContext()
		_, err := svc.ForwardNative(context.Background(), c, acc, "gemini-2.5-flash", "generateContent", false, reqBody)
		require.Error(t, err)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.False(t, called, "invalid base_url must be rejected before httpUpstream.Do")
	})

	t.Run("subsite_self_operated_account_enforces_public_only_and_no_redirects", func(t *testing.T) {
		var captured *http.Request
		svc := &GeminiMessagesCompatService{
			httpUpstream: &geminiBridgeUpstream{do: func(req *http.Request) (*http.Response, error) {
				captured = req
				return geminiBridgeResponse(`{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":` + geminiBridgeChatUsage + `}`), nil
			}},
		}
		subID := int64(55)
		acc := geminiBridgeAccount(APIProtocolChatCompletions)
		acc.SubsiteID = &subID
		c, rec := geminiBridgeContext()
		_, err := svc.ForwardNative(context.Background(), c, acc, "gemini-2.5-flash", "generateContent", false, reqBody)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, captured)
		require.True(t, HTTPUpstreamPublicHostsOnly(captured.Context()))
		require.True(t, HTTPUpstreamRedirectsDisabled(captured.Context()))
	})
}
