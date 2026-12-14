package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDeriveOpenAIContentSessionSeed_EmptyInputs(t *testing.T) {
	require.Empty(t, deriveOpenAIContentSessionSeed(nil))
	require.Empty(t, deriveOpenAIContentSessionSeed([]byte{}))
	require.Empty(t, deriveOpenAIContentSessionSeed([]byte(`{}`)))
}

func TestDeriveOpenAIContentSessionSeed_ModelOnly(t *testing.T) {
	seed := deriveOpenAIContentSessionSeed([]byte(`{"model":"gpt-5.4"}`))
	require.Contains(t, seed, contentSessionSeedPrefix)
	require.Contains(t, seed, "model=gpt-5.4")
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_StableAcrossTurns(t *testing.T) {
	turn1 := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": "Hello"}
		]
	}`)
	turn2 := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": "Hello"},
			{"role": "assistant", "content": "Hi there!"},
			{"role": "user", "content": "How are you?"}
		]
	}`)
	s1 := deriveOpenAIContentSessionSeed(turn1)
	s2 := deriveOpenAIContentSessionSeed(turn2)
	require.Equal(t, s1, s2, "seed should be stable across later turns")
	require.NotEmpty(t, s1)
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_IgnoresLaterSystemMessages(t *testing.T) {
	turn1 := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": "Hello"},
			{"role": "assistant", "content": "Hi there!"},
			{"role": "user", "content": "How are you?"}
		]
	}`)
	turn2 := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": "Hello"},
			{"role": "assistant", "content": "Hi there!"},
			{"role": "system", "content": "Return JSON for this turn."},
			{"role": "user", "content": "How are you?"}
		]
	}`)

	require.Equal(t, deriveOpenAIContentSessionSeed(turn1), deriveOpenAIContentSessionSeed(turn2))
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_UsesLeadingSystemDeveloperPrefix(t *testing.T) {
	firstSystem := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "System A"},
			{"role": "developer", "content": "Developer B"},
			{"role": "user", "content": "Hello"}
		]
	}`)
	changedLaterSystem := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "System A"},
			{"role": "developer", "content": "Developer C"},
			{"role": "user", "content": "Hello"}
		]
	}`)

	seed := deriveOpenAIContentSessionSeed(firstSystem)
	require.Contains(t, seed, "System A")
	require.Contains(t, seed, "Developer B")
	require.NotEqual(t, seed, deriveOpenAIContentSessionSeed(changedLaterSystem))

	withLaterSystem := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "System A"},
			{"role": "developer", "content": "Developer B"},
			{"role": "user", "content": "Hello"},
			{"role": "system", "content": "Dynamic system"}
		]
	}`)
	require.Equal(t, seed, deriveOpenAIContentSessionSeed(withLaterSystem))
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_DifferentFirstUserDiffers(t *testing.T) {
	req1 := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"Question A"}]}`)
	req2 := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"Question B"}]}`)
	s1 := deriveOpenAIContentSessionSeed(req1)
	s2 := deriveOpenAIContentSessionSeed(req2)
	require.NotEqual(t, s1, s2)
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_DifferentSystemDiffers(t *testing.T) {
	req1 := []byte(`{"model":"gpt-5.4","messages":[{"role":"system","content":"A"},{"role":"user","content":"Hi"}]}`)
	req2 := []byte(`{"model":"gpt-5.4","messages":[{"role":"system","content":"B"},{"role":"user","content":"Hi"}]}`)
	s1 := deriveOpenAIContentSessionSeed(req1)
	s2 := deriveOpenAIContentSessionSeed(req2)
	require.NotEqual(t, s1, s2)
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_DifferentModelDiffers(t *testing.T) {
	req1 := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"Hi"}]}`)
	req2 := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"Hi"}]}`)
	s1 := deriveOpenAIContentSessionSeed(req1)
	s2 := deriveOpenAIContentSessionSeed(req2)
	require.NotEqual(t, s1, s2)
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_WithTools(t *testing.T) {
	withTools := []byte(`{
		"model": "gpt-5.4",
		"tools": [{"type":"function","function":{"name":"get_weather"}}],
		"messages": [{"role": "user", "content": "Hello"}]
	}`)
	withoutTools := []byte(`{
		"model": "gpt-5.4",
		"messages": [{"role": "user", "content": "Hello"}]
	}`)
	s1 := deriveOpenAIContentSessionSeed(withTools)
	s2 := deriveOpenAIContentSessionSeed(withoutTools)
	require.NotEqual(t, s1, s2, "tools should affect the seed")
	require.Contains(t, s1, "|tools=")
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_WithFunctions(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"functions": [{"name":"get_weather","parameters":{}}],
		"messages": [{"role": "user", "content": "Hello"}]
	}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.Contains(t, seed, "|functions=")
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_DeveloperRole(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "developer", "content": "You are helpful."},
			{"role": "user", "content": "Hello"}
		]
	}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.Contains(t, seed, "|system=")
	require.Contains(t, seed, "|first_user=")
}

func TestDeriveOpenAIContentSessionSeed_ChatCompletions_StructuredContent(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "user", "content": [{"type":"text","text":"Hello"}]}
		]
	}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.NotEmpty(t, seed)
	require.Contains(t, seed, "|first_user=")
}

func TestDeriveOpenAIContentSessionSeed_ResponsesAPI_InputString(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","input":"Hello, how are you?"}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.Contains(t, seed, "|input=Hello, how are you?")
}

func TestDeriveOpenAIContentSessionSeed_ResponsesAPI_InputArray(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"input": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": "Hello"}
		]
	}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.Contains(t, seed, "|system=")
	require.Contains(t, seed, "|first_user=")
}

func TestDeriveOpenAIContentSessionSeed_ResponsesAPI_IgnoresMidConversationSystemDeveloper(t *testing.T) {
	turn1 := []byte(`{
		"model": "gpt-5.4",
		"input": [
			{"role": "system", "content": "Root system"},
			{"role": "developer", "content": "Leading developer"},
			{"role": "user", "content": [{"type":"input_text","text":"First question"}]}
		]
	}`)
	turn2 := []byte(`{
		"model": "gpt-5.4",
		"input": [
			{"role": "system", "content": "Root system"},
			{"role": "developer", "content": "Leading developer"},
			{"role": "user", "content": [{"type":"input_text","text":"First question"}]},
			{"role": "assistant", "content": "Answer"},
			{"role": "developer", "content": "<system-reminder>dynamic reminder turn 2</system-reminder>"},
			{"role": "system", "content": "dynamic system turn 2"},
			{"role": "user", "content": "Follow up"}
		]
	}`)
	// Escaped member key forces the GJSON fallback inside stream/append input walkers.
	turn2GJSONFallback := []byte(`{
		"model": "gpt-5.4",
		"input": [
			{"role": "system", "content": "Root system"},
			{"role": "developer", "content": "Leading developer"},
			{"ro\u006ce": "user", "content": [{"type":"input_text","text":"First question"}]},
			{"role": "developer", "content": "dynamic reminder turn 2"},
			{"role": "user", "content": "Follow up"}
		]
	}`)
	changedLeadingDev := []byte(`{
		"model": "gpt-5.4",
		"input": [
			{"role": "system", "content": "Root system"},
			{"role": "developer", "content": "Different leading developer"},
			{"role": "user", "content": [{"type":"input_text","text":"First question"}]}
		]
	}`)

	s1 := deriveOpenAIContentSessionSeed(turn1)
	s2 := deriveOpenAIContentSessionSeed(turn2)
	s2Fallback := deriveOpenAIContentSessionSeed(turn2GJSONFallback)
	require.Equal(t, s1, s2, "mid-conversation developer/system items must not drift Responses session seed")
	require.Equal(t, s1, s2Fallback, "GJSON fallback must also enforce systemPrefixOpen cutoff")
	require.NotEqual(t, s1, deriveOpenAIContentSessionSeed(changedLeadingDev), "leading developer prefix must still affect seed")

	h1Cur, h1Leg := deriveOpenAIContentSessionHashes(turn1, "")
	h2Cur, h2Leg := deriveOpenAIContentSessionHashes(turn2, "")
	h2FbCur, h2FbLeg := deriveOpenAIContentSessionHashes(turn2GJSONFallback, "")
	require.Equal(t, h1Cur, h2Cur, "streaming fast-path hash must stay stable across mid-conversation developer/system injections")
	require.Equal(t, h1Leg, h2Leg)
	require.Equal(t, h1Cur, h2FbCur)
	require.Equal(t, h1Leg, h2FbLeg)
}

func TestDeriveOpenAIContentSessionSeed_ResponsesAPI_WithInstructions(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"instructions": "You are a coding assistant.",
		"input": "Write a hello world"
	}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.Contains(t, seed, "|instructions=You are a coding assistant.")
	require.Contains(t, seed, "|input=Write a hello world")
}

func TestDeriveOpenAIContentSessionSeed_Deterministic(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": "Hello"}
		]
	}`)
	s1 := deriveOpenAIContentSessionSeed(body)
	s2 := deriveOpenAIContentSessionSeed(body)
	require.Equal(t, s1, s2, "seed must be deterministic")
}

func TestDeriveOpenAIContentSessionSeed_PrefixPresent(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"Hi"}]}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.True(t, len(seed) > len(contentSessionSeedPrefix))
	require.Equal(t, contentSessionSeedPrefix, seed[:len(contentSessionSeedPrefix)])
}

func TestDeriveOpenAIContentSessionSeed_EmptyToolsIgnored(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","tools":[],"messages":[{"role":"user","content":"Hi"}]}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.NotContains(t, seed, "|tools=")
}

func TestDeriveOpenAIContentSessionSeed_MessagesPreferredOverInput(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"messages": [{"role": "user", "content": "from messages"}],
		"input": "from input"
	}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.Contains(t, seed, "|first_user=")
	require.NotContains(t, seed, "|input=")
}

func TestDeriveOpenAIContentSessionSeed_JSONCanonicalisation(t *testing.T) {
	compact := []byte(`{"model":"gpt-5.4","tools":[{"type":"function","function":{"name":"get_weather","description":"Get weather"}}],"messages":[{"role":"user","content":"Hi"}]}`)
	spaced := []byte(`{
		"model": "gpt-5.4",
		"tools": [
			{ "type" : "function", "function": { "description": "Get weather", "name": "get_weather" } }
		],
		"messages": [ { "role": "user", "content": "Hi" } ]
	}`)
	s1 := deriveOpenAIContentSessionSeed(compact)
	s2 := deriveOpenAIContentSessionSeed(spaced)
	require.Equal(t, s1, s2, "different formatting of identical JSON should produce the same seed")
}

func TestDeriveOpenAIContentSessionSeed_SingleScanMatchesLegacyBytes(t *testing.T) {
	largeValue := strings.Repeat("payload", 1<<17)
	tests := []struct {
		name string
		body []byte
	}{
		{
			name: "large chat completions",
			body: []byte(`{"metadata":"` + largeValue + `","model":"gpt-5.4","tools":[{"type":"function","function":{"name":"lookup"}}],"functions":[{"name":"legacy_lookup"}],"messages":[{"role":"system","content":"System prompt"},{"role":"developer","content":[{"type":"text","text":"Developer prompt"}]},{"role":"user","content":"Hello"}]}`),
		},
		{
			name: "large responses",
			body: []byte(`{"metadata":"` + largeValue + `","model":"gpt-5.4","instructions":"Be concise.","tools":[{"type":"function","name":"lookup"}],"input":[{"role":"system","content":"System prompt"},{"role":"user","content":[{"type":"input_text","text":"Hello"}]}]}`),
		},
		{
			name: "fields in reverse order",
			body: []byte(`{"input":"fallback input","messages":[{"role":"user","content":"chat wins"}],"instructions":"Be concise.","functions":[{"name":"lookup"}],"tools":[{"type":"function","name":"lookup"}],"model":"gpt-5.4"}`),
		},
		{
			name: "missing and wrong type fields",
			body: []byte(`{"tools":[],"functions":null,"instructions":0,"messages":{},"input":[{"type":"input_text","text":"fallback"}]}`),
		},
		{
			name: "duplicate fields keep first value",
			body: []byte(`{"model":"first","model":"second","tools":[{"name":"first"}],"tools":[{"name":"second"}],"functions":[],"functions":[{"name":"second"}],"instructions":"first","instructions":"second","messages":null,"messages":[{"role":"user","content":"second"}],"input":"first input","input":"second input"}`),
		},
		{
			name: "escaped field names",
			body: []byte(`{"mo\u0064el":"gpt-5.4","mess\u0061ges":[{"role":"user","content":"Hello"}]}`),
		},
		{
			name: "trailing object fields are outside the root",
			body: []byte(`{"foo":1}{"model":"trailing","input":"trailing input"}`),
		},
		{
			name: "trailing quoted fields are outside the root",
			body: []byte(`{"model":"root"}"input":"trailing input"`),
		},
		{
			name: "leading garbage before the root",
			body: []byte(`garbage{"model":"gpt-5.4","input":"Hello"}`),
		},
		{
			name: "escaped braces remain inside string values",
			body: []byte(`{"metadata":"escaped } and [ and \" quote","model":"root","input":"Hello"}{"model":"trailing"}`),
		},
		{
			name: "nested braces do not end the root",
			body: []byte(`{"metadata":{"nested":"} ]"},"model":"root","input":"Hello"}{"model":"trailing"}`),
		},
		{
			name: "root array does not expose nested or trailing object fields",
			body: []byte(`[{"model":"nested"}]{"model":"trailing","input":"trailing input"}`),
		},
		{
			name: "trailing messages do not override root input",
			body: []byte(`{"input":"root input"}{"messages":[{"role":"user","content":"trailing"}]}`),
		},
		{
			name: "truncated string containing a closing brace",
			body: []byte(`{"model":"root","metadata":"still } inside`),
		},
		{
			name: "lenient truncated body",
			body: []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"Hello"}]`),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, referenceDeriveOpenAIContentSessionSeed(test.body), deriveOpenAIContentSessionSeed(test.body))
		})
	}
}

func TestDeriveOpenAIContentSessionSeed_AllTruncationOffsetsMatchLegacyBytes(t *testing.T) {
	bodies := []string{
		`{"model":"gpt-5.4","tools":[{"type":"function","function":{"name":"lookup"}}],"functions":[{"name":"legacy"}],"instructions":"escaped \" } text","messages":[{"role":"system","content":"System"},{"role":"user","content":[{"type":"text","text":"Hello"}]}],"input":"fallback"}`,
		`{"model":"gpt-5.4","instructions":"Be concise.","tools":[{"type":"function","name":"lookup"}],"input":[{"role":"system","content":"System"},{"role":"user","content":[{"type":"input_text","text":"Hello"}]}]}`,
	}
	for bodyIndex, body := range bodies {
		for end := 1; end < len(body); end++ {
			truncated := []byte(body[:end])
			require.Equalf(t, referenceDeriveOpenAIContentSessionSeed(truncated), deriveOpenAIContentSessionSeed(truncated), "body %d truncated at byte %d", bodyIndex, end)
		}
	}
}

func referenceDeriveOpenAIContentSessionSeed(body []byte) string {
	if len(body) == 0 {
		return ""
	}

	var b strings.Builder

	if model := gjson.GetBytes(body, "model").String(); model != "" {
		_, _ = b.WriteString("model=")
		_, _ = b.WriteString(model)
	}

	if tools := gjson.GetBytes(body, "tools"); tools.Exists() && tools.IsArray() && tools.Raw != "[]" {
		_, _ = b.WriteString("|tools=")
		_, _ = b.WriteString(normalizeCompatSeedJSON(json.RawMessage(tools.Raw)))
	}

	if funcs := gjson.GetBytes(body, "functions"); funcs.Exists() && funcs.IsArray() && funcs.Raw != "[]" {
		_, _ = b.WriteString("|functions=")
		_, _ = b.WriteString(normalizeCompatSeedJSON(json.RawMessage(funcs.Raw)))
	}

	if instr := gjson.GetBytes(body, "instructions").String(); instr != "" {
		_, _ = b.WriteString("|instructions=")
		_, _ = b.WriteString(instr)
	}

	firstUserCaptured := false

	msgs := gjson.GetBytes(body, "messages")
	if msgs.Exists() && msgs.IsArray() {
		systemPrefixOpen := true
		msgs.ForEach(func(_, msg gjson.Result) bool {
			role := msg.Get("role").String()
			switch role {
			case "system", "developer":
				if systemPrefixOpen {
					_, _ = b.WriteString("|system=")
					if c := msg.Get("content"); c.Exists() {
						_, _ = b.WriteString(normalizeCompatSeedJSON(json.RawMessage(c.Raw)))
					}
				}
			case "user":
				systemPrefixOpen = false
				if !firstUserCaptured {
					_, _ = b.WriteString("|first_user=")
					if c := msg.Get("content"); c.Exists() {
						_, _ = b.WriteString(normalizeCompatSeedJSON(json.RawMessage(c.Raw)))
					}
					firstUserCaptured = true
				}
			default:
				systemPrefixOpen = false
			}
			return true
		})
	} else if inp := gjson.GetBytes(body, "input"); inp.Exists() {
		if inp.Type == gjson.String {
			_, _ = b.WriteString("|input=")
			_, _ = b.WriteString(inp.String())
		} else if inp.IsArray() {
			systemPrefixOpen := true
			inp.ForEach(func(_, item gjson.Result) bool {
				role := item.Get("role").String()
				switch role {
				case "system", "developer":
					if systemPrefixOpen {
						_, _ = b.WriteString("|system=")
						if c := item.Get("content"); c.Exists() {
							_, _ = b.WriteString(normalizeCompatSeedJSON(json.RawMessage(c.Raw)))
						}
					}
				case "user":
					systemPrefixOpen = false
					if !firstUserCaptured {
						_, _ = b.WriteString("|first_user=")
						if c := item.Get("content"); c.Exists() {
							_, _ = b.WriteString(normalizeCompatSeedJSON(json.RawMessage(c.Raw)))
						}
						firstUserCaptured = true
					}
				default:
					systemPrefixOpen = false
				}
				if !firstUserCaptured && item.Get("type").String() == "input_text" {
					systemPrefixOpen = false
					_, _ = b.WriteString("|first_user=")
					if text := item.Get("text").String(); text != "" {
						_, _ = b.WriteString(text)
					}
					firstUserCaptured = true
				}
				return systemPrefixOpen || !firstUserCaptured
			})
		}
	}

	if b.Len() == 0 {
		return ""
	}
	return contentSessionSeedPrefix + b.String()
}

func TestDeriveOpenAIContentSessionSeed_ResponsesAPI_InputTextTypedItem(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"input": [{"type": "input_text", "text": "Hello world"}]
	}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.Contains(t, seed, "|first_user=")
	require.Contains(t, seed, "Hello world")
}

func TestDeriveOpenAIContentSessionSeed_ResponsesAPI_TypedMessageItem(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5.4",
		"input": [{"type": "message", "role": "user", "content": "Hello from typed message"}]
	}`)
	seed := deriveOpenAIContentSessionSeed(body)
	require.Contains(t, seed, "|first_user=")
	require.Contains(t, seed, "Hello from typed message")
}

func TestDeriveOpenAIStablePrefixSessionSeed_IgnoresUserContent(t *testing.T) {
	first := []byte(`{
		"model": "grok",
		"instructions": "Be concise.",
		"tools": [{"type":"function","name":"lookup","parameters":{"type":"object"}}],
		"input": [{"role":"user","content":"Question A"}]
	}`)
	second := []byte(`{
		"model": "grok",
		"instructions": "Be concise.",
		"tools": [{"parameters":{"type":"object"},"name":"lookup","type":"function"}],
		"input": [{"role":"user","content":"Question B"}]
	}`)

	firstSeed := deriveOpenAIStablePrefixSessionSeed(first)
	secondSeed := deriveOpenAIStablePrefixSessionSeed(second)

	require.NotEmpty(t, firstSeed)
	require.Equal(t, firstSeed, secondSeed)
	require.NotContains(t, firstSeed, "Question A")
	require.NotContains(t, firstSeed, "first_user")
}

func TestDeriveOpenAIStablePrefixSessionSeed_IsolatesStablePrefixFields(t *testing.T) {
	base := []byte(`{
		"instructions":"Be concise.",
		"tools":[{"type":"function","name":"lookup"}],
		"input":[{"role":"system","content":"System A"},{"role":"user","content":"Question"}]
	}`)
	differentInstructions := []byte(`{
		"instructions":"Be detailed.",
		"tools":[{"type":"function","name":"lookup"}],
		"input":[{"role":"system","content":"System A"},{"role":"user","content":"Question"}]
	}`)
	differentTools := []byte(`{
		"instructions":"Be concise.",
		"tools":[{"type":"function","name":"search"}],
		"input":[{"role":"system","content":"System A"},{"role":"user","content":"Question"}]
	}`)
	differentSystem := []byte(`{
		"instructions":"Be concise.",
		"tools":[{"type":"function","name":"lookup"}],
		"input":[{"role":"system","content":"System B"},{"role":"user","content":"Question"}]
	}`)

	baseSeed := deriveOpenAIStablePrefixSessionSeed(base)
	require.NotEqual(t, baseSeed, deriveOpenAIStablePrefixSessionSeed(differentInstructions))
	require.NotEqual(t, baseSeed, deriveOpenAIStablePrefixSessionSeed(differentTools))
	require.NotEqual(t, baseSeed, deriveOpenAIStablePrefixSessionSeed(differentSystem))
}

func TestDeriveOpenAIStablePrefixSessionSeed_ChatSystemAndDeveloper(t *testing.T) {
	first := []byte(`{
		"messages":[
			{"role":"system","content":"System prompt"},
			{"role":"developer","content":[{"type":"text","text":"Developer prompt"}]},
			{"role":"user","content":"Question A"}
		]
	}`)
	second := []byte(`{
		"messages":[
			{"role":"system","content":"System prompt"},
			{"role":"developer","content":[{"text":"Developer prompt","type":"text"}]},
			{"role":"user","content":"Question B"}
		]
	}`)

	firstSeed := deriveOpenAIStablePrefixSessionSeed(first)
	require.Equal(t, firstSeed, deriveOpenAIStablePrefixSessionSeed(second))
	require.Contains(t, firstSeed, "System prompt")
	require.Contains(t, firstSeed, "Developer prompt")
}

func TestDeriveOpenAIStablePrefixSessionSeed_EncodesSystemAndDeveloperRoles(t *testing.T) {
	systemThenDeveloper := []byte(`{
		"messages":[
			{"role":"system","content":"Prompt A"},
			{"role":"developer","content":"Prompt B"}
		]
	}`)
	developerThenSystem := []byte(`{
		"messages":[
			{"role":"developer","content":"Prompt A"},
			{"role":"system","content":"Prompt B"}
		]
	}`)

	firstSeed := deriveOpenAIStablePrefixSessionSeed(systemThenDeveloper)
	secondSeed := deriveOpenAIStablePrefixSessionSeed(developerThenSystem)

	require.NotEqual(t, firstSeed, secondSeed)
	require.Contains(t, firstSeed, "|system=")
	require.Contains(t, firstSeed, "|developer=")
}

func TestDeriveOpenAIStablePrefixSessionSeed_EncodesInstructionDelimiters(t *testing.T) {
	instructionOnly := []byte(`{
		"instructions":"foo|system=\"bar\""
	}`)
	instructionAndSystem := []byte(`{
		"instructions":"foo",
		"input":[{"role":"system","content":"bar"}]
	}`)

	firstSeed := deriveOpenAIStablePrefixSessionSeed(instructionOnly)
	secondSeed := deriveOpenAIStablePrefixSessionSeed(instructionAndSystem)

	require.NotEmpty(t, firstSeed)
	require.NotEmpty(t, secondSeed)
	require.NotEqual(t, firstSeed, secondSeed)
}

func TestDeriveOpenAIAnchoredContentSessionSeed_RequiresMeaningfulAnchor(t *testing.T) {
	emptyAnchors := [][]byte{
		nil,
		[]byte(`{"model":"grok"}`),
		[]byte(`{"model":"grok","messages":[{"role":"assistant","content":"answer"}]}`),
		[]byte(`{"model":"grok","messages":[{"role":"user","content":"  "}]}`),
		[]byte(`{"model":"grok","messages":[{"role":"user","content":[{"type":"text","text":""}]}]}`),
		[]byte(`{"model":"grok","input":"  "}`),
		[]byte(`{"model":"grok","input":[{"type":"input_text","text":""}]}`),
	}
	for _, body := range emptyAnchors {
		require.Empty(t, deriveOpenAIAnchoredContentSessionSeed(body))
	}

	meaningfulAnchors := [][]byte{
		[]byte(`{"model":"grok","messages":[{"role":"user","content":"question"}]}`),
		[]byte(`{"model":"grok","messages":[{"role":"user","content":[{"type":"text","text":"question"}]}]}`),
		[]byte(`{"model":"grok","input":"question"}`),
		[]byte(`{"model":"grok","input":[{"type":"input_text","text":"question"}]}`),
	}
	for _, body := range meaningfulAnchors {
		require.NotEmpty(t, deriveOpenAIAnchoredContentSessionSeed(body))
	}
}

func TestDeriveOpenAIStablePrefixSessionSeed_RequiresMeaningfulPrefix(t *testing.T) {
	tests := [][]byte{
		nil,
		[]byte(`{}`),
		[]byte(`{"model":"grok","input":"Question A"}`),
		[]byte(`{"model":"grok","tools":[],"input":"Question A"}`),
		[]byte(`{"model":"grok","functions":[],"instructions":"  ","messages":[{"role":"system","content":""},{"role":"user","content":"Question A"}]}`),
	}

	for _, body := range tests {
		require.Empty(t, deriveOpenAIStablePrefixSessionSeed(body))
	}
}

func referenceDeriveOpenAIStablePrefixSessionSeed(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var b strings.Builder
	hasStablePrefix := false
	appendJSON := func(label string, value gjson.Result) {
		normalized, ok := normalizeNonEmptyCompatSeedJSON(value)
		if !ok {
			return
		}
		_, _ = b.WriteString("|")
		_, _ = b.WriteString(label)
		_, _ = b.WriteString("=")
		_, _ = b.WriteString(normalized)
		hasStablePrefix = true
	}
	if tools := gjson.GetBytes(body, "tools"); tools.Exists() && tools.IsArray() {
		appendJSON("tools", tools)
	}
	if funcs := gjson.GetBytes(body, "functions"); funcs.Exists() && funcs.IsArray() {
		appendJSON("functions", funcs)
	}
	if instructions := gjson.GetBytes(body, "instructions"); strings.TrimSpace(instructions.String()) != "" {
		appendJSON("instructions", instructions)
	}
	appendSystemMessages := func(items gjson.Result) {
		items.ForEach(func(_, item gjson.Result) bool {
			role := strings.TrimSpace(item.Get("role").String())
			switch role {
			case "system", "developer":
				appendJSON(role, item.Get("content"))
			}
			return true
		})
	}
	if messages := gjson.GetBytes(body, "messages"); messages.Exists() && messages.IsArray() {
		appendSystemMessages(messages)
	} else if input := gjson.GetBytes(body, "input"); input.Exists() && input.IsArray() {
		appendSystemMessages(input)
	}
	if !hasStablePrefix {
		return ""
	}
	return contentStablePrefixSessionSeedPrefix + b.String()
}

func TestDeriveOpenAIContentSessionSeed_ExtendedEdgeCasesMatchReference(t *testing.T) {
	var manyMsgs strings.Builder
	_, _ = manyMsgs.WriteString(`{"model":"gpt-5.4","messages":[{"role":"system","content":"sys0"},{"role":"user","content":"u0"}`)
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&manyMsgs, `,{"role":"assistant","content":"reply %d <tag> && \"quote\""}`, i)
		fmt.Fprintf(&manyMsgs, `,{"role":"system","content":"late system %d"}`, i)
		fmt.Fprintf(&manyMsgs, `,{"role":"user","content":"late user %d"}`, i)
	}
	_, _ = manyMsgs.WriteString(`]}`)

	cases := []struct {
		name string
		body []byte
	}{
		{
			name: "utf8 bom prefix",
			body: []byte("\xef\xbb\xbf" + `{"model":"gpt-5.4","tools":[{"type":"function","function":{"name":"f"}}],"messages":[{"role":"system","content":"Sys"},{"role":"user","content":"Hi"}]}`),
		},
		{
			name: "explicit null vs omitted content in messages",
			body: []byte(`{"model":"gpt-5.4","messages":[{"role":"system","content":null},{"role":"developer"},{"role":"user","content":null}]}`),
		},
		{
			name: "omitted user content",
			body: []byte(`{"model":"gpt-5.4","messages":[{"role":"user"}]}`),
		},
		{
			name: "empty input string",
			body: []byte(`{"model":"gpt-5.4","input":""}`),
		},
		{
			name: "empty input string only without model",
			body: []byte(`{"input":""}`),
		},
		{
			name: "tools array with inner whitespace",
			body: []byte(`{"model":"gpt-5.4","tools":[ ],"functions":[ ],"messages":[{"role":"user","content":"hi"}]}`),
		},
		{
			name: "non-string model and instructions scalars and containers",
			body: []byte(`{"model":12345,"instructions":true,"input":[{"role":"user","content":false}]}`),
		},
		{
			name: "null model and empty model string",
			body: []byte(`{"model":null,"instructions":"","input":"hello"}`),
		},
		{
			name: "container model value",
			body: []byte(`{"model":{"id":"m1"},"instructions":["a","b"],"input":"hi"}`),
		},
		{
			name: "escaped characters and unicode surrogates in instructions and input",
			body: []byte(`{"model":"gpt-5.4","instructions":"line1\nline2\t\"quoted\"\\slash\/end\b\f\r\ud83d\ude00","input":"hello\nworld\u0021"}`),
		},
		{
			name: "escaped keys inside individual message and input items",
			body: []byte(`{"model":"gpt-5.4","messages":[{"r\u006fle":"system","c\u006fntent":"sys"},{"role":"user","content":"u1"}]}`),
		},
		{
			name: "escaped keys inside responses input items",
			body: []byte(`{"model":"gpt-5.4","input":[{"r\u006fle":"developer","content":"dev"},{"t\u0079pe":"input_text","text":"hello\nworld"}]}`),
		},
		{
			name: "hybrid responses item with system role and input_text type",
			body: []byte(`{"model":"gpt-5.4","input":[{"role":"system","content":"sys","type":"input_text","text":"also_first_user"},{"role":"user","content":"ignored_second"}]}`),
		},
		{
			name: "responses input with later system message after user",
			body: []byte(`{"model":"gpt-5.4","input":[{"role":"user","content":"u1"},{"type":"function_call_output","call_id":"c1","output":"big"},{"role":"developer","content":"late_dev"},{"role":"system","content":"late_sys"}]}`),
		},
		{
			name: "non-object element inside messages breaks leading system prefix",
			body: []byte(`{"model":"gpt-5.4","messages":[{"role":"system","content":"s1"},null,{"role":"system","content":"s2_ignored"},{"role":"user","content":"u1"}]}`),
		},
		{
			name: "100-message early exit parity",
			body: []byte(manyMsgs.String()),
		},
		{
			name: "parentheses in malformed value fall back cleanly",
			body: []byte(`{"model":"gpt-5.4","extra":(1,2),"messages":[{"role":"user","content":"hi"}]}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, referenceDeriveOpenAIContentSessionSeed(tc.body), deriveOpenAIContentSessionSeed(tc.body))
			require.Equal(t, referenceDeriveOpenAIStablePrefixSessionSeed(tc.body), deriveOpenAIStablePrefixSessionSeed(tc.body))
		})
	}
}

func TestDeriveOpenAIContentSessionSeed_MemoDoesNotPinCallerBody(t *testing.T) {
	// Tools payload inside [compatSeedMemoMinItem, compatSeedMemoMaxItem] so it
	// exercises compatSeedMemo on both miss and hit paths.
	desc := strings.Repeat("tool_description_padding_", 20)
	toolsJSON := `[{"type":"function","function":{"name":"lookup","description":"` + desc + `","parameters":{"type":"object"}}}]`
	body := []byte(`{"model":"gpt-5.4","tools":` + toolsJSON + `,"messages":[{"role":"system","content":"You are helpful."},{"role":"user","content":"Hello"}]}`)
	toolsStart := strings.Index(string(body), toolsJSON)
	require.Greater(t, toolsStart, 0)
	toolsSlice := body[toolsStart : toolsStart+len(toolsJSON)]

	seed1 := deriveOpenAIContentSessionSeed(body)
	seed2 := deriveOpenAIContentSessionSeed(body)
	require.Equal(t, referenceDeriveOpenAIContentSessionSeed(body), seed1)
	require.Equal(t, seed1, seed2)

	cached, ok := compatSeedMemo.get(toolsSlice)
	require.True(t, ok)
	bodyLo := uintptr(unsafe.Pointer(unsafe.SliceData(body)))
	bodyHi := bodyLo + uintptr(len(body))
	cachedPtr := uintptr(unsafe.Pointer(unsafe.StringData(cached)))
	require.False(t, cachedPtr >= bodyLo && cachedPtr < bodyHi,
		"compatSeedMemo entry must be detached from caller request body")

	seedPtr := uintptr(unsafe.Pointer(unsafe.StringData(seed1)))
	require.False(t, seedPtr >= bodyLo && seedPtr < bodyHi,
		"returned session seed must be detached from caller request body")
}

func TestDeriveCompatPromptCacheKey_MatchesLegacyReference(t *testing.T) {
	chatReq := &apicompat.ChatCompletionsRequest{
		Model:           "gpt-5.4",
		ReasoningEffort: "high",
		ToolChoice:      json.RawMessage(`{"type":"function","function":{"name":"lookup"}}`),
		Tools: []apicompat.ChatTool{
			{Type: "function", Function: &apicompat.ChatFunction{Name: "lookup", Description: "Find <items> & sort"}},
		},
		Messages: []apicompat.ChatMessage{
			{Role: "system", Content: json.RawMessage(`"System prompt <1>"`)},
			{Role: "user", Content: json.RawMessage(`[{"type":"text","text":"First question"}]`)},
			{Role: "assistant", Content: json.RawMessage(`"Answer"`)},
			{Role: "user", Content: json.RawMessage(`"Second question"`)},
		},
	}
	toolsRaw, err := json.Marshal(chatReq.Tools)
	require.NoError(t, err)
	wantChatParts := []string{
		"model=" + normalizeCodexModel("gpt-5.4"),
		"reasoning_effort=high",
		"tools=" + normalizeCompatSeedJSON(toolsRaw),
		"system=" + normalizeCompatSeedJSON(chatReq.Messages[0].Content),
		"first_user=" + normalizeCompatSeedJSON(chatReq.Messages[1].Content),
	}
	wantChatKey := compatPromptCacheKeyPrefix + hashSensitiveValueForLog(strings.Join(wantChatParts, "|"))
	require.Equal(t, wantChatKey, deriveCompatPromptCacheKey(chatReq, "gpt-5.4"))
}

func TestDeriveOpenAIContentSessionSeed_ControlBytesNumbersAndWhitespacePadding(t *testing.T) {
	cases := []struct {
		name string
		body []byte
	}{
		{
			name: "raw control byte before escape matches gjson unescape cutoff",
			body: []byte("{\"input\":\"A\tB\\nC\"}"),
		},
		{
			name: "raw control byte after escape matches gjson unescape cutoff",
			body: []byte("{\"input\":\"A\\nB\tC\"}"),
		},
		{
			name: "scientific notation number matches gjson formatting",
			body: []byte(`{"input":[{"type":"input_text","text":1e2}]}`),
		},
		{
			name: "fractional and negative zero numbers match gjson formatting",
			body: []byte(`{"model":1.5,"instructions":-0,"input":[{"type":"input_text","text":9007199254740993}]}`),
		},
		{
			name: "plain small integers match gjson formatting",
			body: []byte(`{"model":0,"instructions":-42,"input":[{"type":"input_text","text":123456789012345}]}`),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, referenceDeriveOpenAIContentSessionSeed(tc.body), deriveOpenAIContentSessionSeed(tc.body))
		})
	}

	// Whitespace-padded 300 KiB user content block produces compact canonical output
	// without preallocating a 300 KiB output buffer that would be discarded on pool put.
	pad := strings.Repeat(" ", 300<<10)
	paddedBody := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":[{` + pad + `"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`)
	wantPadded := referenceDeriveOpenAIContentSessionSeed(paddedBody)
	require.Equal(t, wantPadded, deriveOpenAIContentSessionSeed(paddedBody))
	benchRes := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if got := deriveOpenAIContentSessionSeed(paddedBody); got != wantPadded {
				b.Fatalf("seed mismatch")
			}
		}
	})
	require.Less(t, benchRes.AllocedBytesPerOp(), int64(16<<10),
		"300 KiB whitespace-padded content must not allocate an input-sized scratch buffer")
	// Verify canonScratchPool retained a compact outBuf (well below 64 KiB cap).
	sc := getCanonScratch()
	capOut := cap(sc.outBuf)
	putCanonScratch(sc)
	require.LessOrEqual(t, capOut, canonScratchPoolMaxOutBuf)
}

func TestDeriveOpenAIContentSessionSeed_ConcurrentPoolSafety(t *testing.T) {
	chatBody, respBody := buildRealisticSessionSeedBodies()
	wantChat := referenceDeriveOpenAIContentSessionSeed(chatBody)
	wantResp := referenceDeriveOpenAIContentSessionSeed(respBody)
	wantStableChat := referenceDeriveOpenAIStablePrefixSessionSeed(chatBody)
	wantStableResp := referenceDeriveOpenAIStablePrefixSessionSeed(respBody)

	errCh := make(chan error, 1)
	reportErr := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if got := deriveOpenAIContentSessionSeed(chatBody); got != wantChat {
					reportErr(fmt.Errorf("chat content seed mismatch"))
					return
				}
				if got := deriveOpenAIContentSessionSeed(respBody); got != wantResp {
					reportErr(fmt.Errorf("responses content seed mismatch"))
					return
				}
				if got := deriveOpenAIStablePrefixSessionSeed(chatBody); got != wantStableChat {
					reportErr(fmt.Errorf("chat stable prefix seed mismatch"))
					return
				}
				if got := deriveOpenAIStablePrefixSessionSeed(respBody); got != wantStableResp {
					reportErr(fmt.Errorf("responses stable prefix seed mismatch"))
					return
				}
			}
		}()
	}
	wg.Wait()
	select {
	case err := <-errCh:
		require.NoError(t, err)
	default:
	}
}
