package service

import (
	"fmt"
	"strings"
	"testing"
)

var benchmarkOpenAIContentSessionSeed string

func buildRealisticSessionSeedBodies() (chatBody, responsesBody []byte) {
	var tools strings.Builder
	_, _ = tools.WriteString(`[`)
	for i := 0; i < 24; i++ {
		if i > 0 {
			_ = tools.WriteByte(',')
		}
		fmt.Fprintf(&tools, `{"type":"function","function":{"name":"tool_%02d","description":"Execute domain action %d with <safe> & verified parameters.","parameters":{"type":"object","properties":{"path":{"type":"string"},"query":{"type":"string"},"limit":{"type":"integer"}},"required":["path"]}}}`, i, i)
	}
	_, _ = tools.WriteString(`]`)

	sysPrompt := strings.Repeat("Follow repository coding rules and verify outputs carefully. ", 40)
	historyChunk := strings.Repeat("assistant tool execution output payload line with code && logs; ", 40)

	var chat strings.Builder
	_, _ = chat.WriteString(`{"model":"gpt-5.4","tools":`)
	_, _ = chat.WriteString(tools.String())
	_, _ = chat.WriteString(`,"messages":[{"role":"system","content":"`)
	_, _ = chat.WriteString(sysPrompt)
	_, _ = chat.WriteString(`"},{"role":"user","content":"Inspect the latency profile and optimize hot paths."}`)
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&chat, `,{"role":"assistant","content":"turn %d: %s"},{"role":"user","content":"follow up %d"}`, i, historyChunk, i)
	}
	_, _ = chat.WriteString(`]}`)

	var resp strings.Builder
	_, _ = resp.WriteString(`{"model":"gpt-5.4","instructions":"`)
	_, _ = resp.WriteString(sysPrompt)
	_, _ = resp.WriteString(`","tools":`)
	_, _ = resp.WriteString(tools.String())
	_, _ = resp.WriteString(`,"input":[{"role":"system","content":"System context"},{"role":"user","content":[{"type":"input_text","text":"Inspect the latency profile."}]} `)
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&resp, `,{"type":"function_call_output","call_id":"call_%d","output":"%s"}`, i, historyChunk)
	}
	_, _ = resp.WriteString(`]}`)

	return []byte(chat.String()), []byte(resp.String())
}

func BenchmarkDeriveOpenAIContentSessionSeedLargeBody(b *testing.B) {
	largeHistory := strings.Repeat("payload", 1<<17)
	tests := []struct {
		name string
		body []byte
	}{
		{name: "ChatCompletions", body: []byte(`{"model":"gpt-5.4","tools":[{"type":"function","function":{"name":"lookup"}}],"messages":[{"role":"system","content":"Be concise."},{"role":"user","content":"Hello"},{"role":"assistant","content":"` + largeHistory + `"},{"role":"user","content":"Follow-up"}]}`)},
		{name: "Responses", body: []byte(`{"model":"gpt-5.4","instructions":"Be concise.","tools":[{"type":"function","name":"lookup"}],"input":[{"role":"system","content":"System prompt"},{"role":"user","content":"Hello"},{"role":"assistant","content":"` + largeHistory + `"}]}`)},
	}

	for _, test := range tests {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(test.body)))
			for range b.N {
				benchmarkOpenAIContentSessionSeed = deriveOpenAIContentSessionSeed(test.body)
			}
		})
	}
}

func BenchmarkDeriveOpenAIContentSessionSeedProduction(b *testing.B) {
	chatBody, responsesBody := buildRealisticSessionSeedBodies()
	// Warm compatSeedMemo once to mirror repeated conversation turns in production.
	_ = deriveOpenAIContentSessionSeed(chatBody)
	_ = deriveOpenAIContentSessionSeed(responsesBody)

	cases := []struct {
		name string
		body []byte
	}{
		{name: "ChatCompletions_110KB", body: chatBody},
		{name: "Responses_110KB", body: responsesBody},
	}
	for _, tc := range cases {
		b.Run(tc.name+"/fast", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.body)))
			for range b.N {
				benchmarkOpenAIContentSessionSeed = deriveOpenAIContentSessionSeed(tc.body)
			}
		})
		b.Run(tc.name+"/legacy_ref", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.body)))
			for range b.N {
				benchmarkOpenAIContentSessionSeed = referenceDeriveOpenAIContentSessionSeed(tc.body)
			}
		})
	}
}

func BenchmarkDeriveOpenAIStablePrefixSessionSeed(b *testing.B) {
	chatBody, responsesBody := buildRealisticSessionSeedBodies()
	_ = deriveOpenAIStablePrefixSessionSeed(chatBody)
	_ = deriveOpenAIStablePrefixSessionSeed(responsesBody)

	cases := []struct {
		name string
		body []byte
	}{
		{name: "ChatCompletions_110KB", body: chatBody},
		{name: "Responses_110KB", body: responsesBody},
	}
	for _, tc := range cases {
		b.Run(tc.name+"/fast", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.body)))
			for range b.N {
				benchmarkOpenAIContentSessionSeed = deriveOpenAIStablePrefixSessionSeed(tc.body)
			}
		})
		b.Run(tc.name+"/legacy_ref", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.body)))
			for range b.N {
				benchmarkOpenAIContentSessionSeed = referenceDeriveOpenAIStablePrefixSessionSeed(tc.body)
			}
		})
	}
}
