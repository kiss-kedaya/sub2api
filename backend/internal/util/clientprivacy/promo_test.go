package clientprivacy

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

func TestTextRedactsVendorPromoAndSocialContacts(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		forbidden []string
		mustKeep  []string
	}{
		{
			name:      "qq group with digits and recharge promo",
			input:     "模型过载，请加QQ群：123456789 充值或联系客服",
			forbidden: []string{"QQ群", "123456789", "充值", "客服"},
			mustKeep:  []string{"模型过载"},
		},
		{
			name:      "qq group variants and numbers",
			input:     "加入官方QQ群(987654321)，Q群 55667788，企鹅群:11223344，售后群 88776655，群号：44556677",
			forbidden: []string{"QQ群", "987654321", "Q群", "55667788", "企鹅群", "11223344", "售后群", "88776655", "群号", "44556677"},
		},
		{
			name:      "ascii qq and customer service qq",
			input:     "Contact QQ: 123456789 or QQ group 98765432 or 客服QQ 55443322",
			forbidden: []string{"123456789", "98765432", "55443322", "QQ"},
		},
		{
			name:      "wechat vx wx and official account",
			input:     "请联系微信：my_relay_kf，微信号: abc_12345，VX：relay_vip，wx=relay_999，V信：relay_v，WeChat: relay_en，关注公众号【极速AI中转】",
			forbidden: []string{"微信", "my_relay_kf", "abc_12345", "VX", "relay_vip", "wx", "relay_999", "V信", "relay_v", "WeChat", "relay_en", "公众号", "极速AI中转"},
		},
		{
			name:      "telegram bare invite url and handles",
			input:     "rate limit exceeded; 请加入TG群 @myrelay_chat 或访问 t.me/my_relay_bot 或 t.me/+AbCdEf12345 或 电报群 @relay_cn 或 Telegram: @relay_support",
			forbidden: []string{"TG群", "myrelay_chat", "t.me", "my_relay_bot", "AbCdEf12345", "电报群", "relay_cn", "Telegram", "relay_support"},
			mustKeep:  []string{"rate limit exceeded"},
		},
		{
			name:      "discord and qq bare invite links and bare www",
			input:     "Join discord.gg/relayInvite99 or discord.com/invite/xyz123 or qm.qq.com/q/abc123 or visit www.cheap-relay.example/topup",
			forbidden: []string{"discord.gg", "relayInvite99", "discord.com/invite", "xyz123", "qm.qq.com", "abc123", "cheap-relay.example", "topup"},
		},
		{
			name:      "key invalidated recreate key and official site promo",
			input:     "您的Key已作废，请前往官网重新创建Key",
			forbidden: []string{"Key已作废", "官网", "重新创建Key"},
		},
		{
			name:      "api key disabled regenerate and contact support",
			input:     "当前API Key已被禁用，请登录控制台重新生成API Key，如有疑问请联系客服",
			forbidden: []string{"API Key已被禁用", "控制台", "重新生成API Key", "联系客服"},
		},
		{
			name:      "relay branding domain switch and card shop",
			input:     "欢迎使用星辰中转站，本站已更换新域名 https://new-relay.example/console，请前往发卡网购买卡密或联系站长",
			forbidden: []string{"星辰中转站", "中转站", "新域名", "new-relay.example", "发卡网", "购买卡密", "站长"},
		},
		{
			name:      "mixed official docs url kept while third party promo scrubbed",
			input:     "invalid_request_error: messages.0.content must be a string; see https://docs.anthropic.com/en/api/messages (如有疑问请联系客服 QQ: 123456789 或访问 https://evil-relay.example/topup)",
			forbidden: []string{"联系客服", "QQ", "123456789", "evil-relay.example", "topup"},
			mustKeep:  []string{"invalid_request_error: messages.0.content must be a string", "https://docs.anthropic.com/en/api/messages"},
		},
		{
			name:      "unicode and html escaped promo",
			input:     `error: \u8bf7\u8054\u7cfb\u5ba2\u670d https:\/\/t.me\/hidden_relay &#81;&#81;: 123456789`,
			forbidden: []string{"联系客服", "t.me", "hidden_relay", "123456789"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !HasVendorPromo(tc.input) {
				t.Fatalf("HasVendorPromo(%q) = false, want true", tc.input)
			}
			if !HasVendorPromoBytes([]byte(tc.input)) {
				t.Fatalf("HasVendorPromoBytes(%q) = false, want true", tc.input)
			}
			got := Text(tc.input)
			if got == tc.input || !strings.Contains(got, redacted) {
				t.Fatalf("Text() did not redact promo\n input: %q\n   got: %q", tc.input, got)
			}
			for _, bad := range tc.forbidden {
				if strings.Contains(strings.ToLower(got), strings.ToLower(bad)) {
					t.Fatalf("promo fragment %q survived redaction\n input: %q\n   got: %q", bad, tc.input, got)
				}
			}
			for _, keep := range tc.mustKeep {
				if !strings.Contains(got, keep) {
					t.Fatalf("legitimate content %q was lost\n input: %q\n   got: %q", keep, tc.input, got)
				}
			}
		})
	}
}

func TestTextPreservesLegitimateVendorErrorsAndOfficialDocs(t *testing.T) {
	safeInputs := []string{
		// OpenAI
		"Rate limit reached for gpt-4o in organization org-abc on tokens per min (TPM): Limit 30000, Used 30000, Requested 1000. Please try again in 2s. Visit https://platform.openai.com/account/rate-limits to learn more.",
		"For more information on this error, read the docs: https://platform.openai.com/docs/guides/error-codes/api-errors.",
		"Invalid schema for response_format 'output': In context=(), 'required' is required to be supplied",
		"Your input exceeds the context window of this model. Please adjust your input and try again.",
		// Anthropic
		`"thinking.type.enabled" is not supported for this model. Use "thinking.type.adaptive" and "output_config.effort" to control thinking behavior.`,
		"This organization has been disabled. An organization admin can appeal at https://console.anthropic.com/appeal (Reference: TS-00000000-0000-4000-8000-000000000000)",
		"messages.0.content.0.foo_unknown_field: Extra inputs are not permitted",
		"See https://platform.claude.com/docs/en/build-with-claude/extended-thinking for details.",
		// Gemini
		"See https://ai.google.dev/gemini-api/docs/troubleshooting for details",
		"generation_config.response_mime_type is invalid",
		"API key not valid. Please pass a valid API key.",
		// DeepSeek & legitimate Chinese API errors
		"Failed to recognize the file: the file could not be parsed or its format is not supported",
		"Content Exists Risk",
		"内容存在安全风险，请修改后重试",
		"参数错误：messages 不能为空",
		"请求过于频繁，请稍后重试",
		"输入 token 数 150000 超过模型最大上下文长度 128000",
		"信息格式错误，请检查请求体",
		"请查看服务状态 https://status.deepseek.com",
		// Tricky substrings that must not false-positive
		"AVX2 instructions are not supported in this sandbox",
		"Invalid tool name: send_telegram_message",
		"req_011CZ5x8mPqR9sTuVwXyZaBc",
		"text/event-stream; charset=utf-8",
	}

	for _, input := range safeInputs {
		if HasVendorPromo(input) {
			t.Errorf("HasVendorPromo(%q) = true, want false", input)
		}
		if HasVendorPromoBytes([]byte(input)) {
			t.Errorf("HasVendorPromoBytes(%q) = true, want false", input)
		}
		if got := Text(input); got != input {
			t.Errorf("Text() altered legitimate message\n input: %q\n   got: %q", input, got)
		}
	}
}

func TestJSONAndSSERedactVendorPromoWithoutBreakingProtocolFields(t *testing.T) {
	// JSON error with Unicode-escaped Chinese promo + official docs link
	rawJSON := []byte(`{"type":"error","error":{"type":"invalid_request_error","code":"invalid_parameter","param":"messages.0.content","message":"messages.0.content invalid; \u8bf7\u52a0QQ\u7fa4 123456789 \u6216\u524d\u5f80\u5b98\u7f51 https://bad-relay.example \u91cd\u65b0\u521b\u5efaKey; see https://platform.openai.com/docs/guides/error-codes/api-errors"},"usage":{"input_tokens":42}}`)
	if !HasVendorPromoBytes(rawJSON) {
		t.Fatalf("expected HasVendorPromoBytes to detect unicode-escaped promo JSON")
	}
	cleaned := JSONWithStatus(rawJSON, 400)
	var decoded map[string]any
	if err := json.Unmarshal(cleaned, &decoded); err != nil {
		t.Fatalf("cleaned JSON invalid: %v (%s)", err, cleaned)
	}
	errObj, ok := decoded["error"].(map[string]any)
	if !ok {
		t.Fatalf("error object missing: %s", cleaned)
	}
	if errObj["type"] != "invalid_request_error" || errObj["code"] != "invalid_parameter" || errObj["param"] != "messages.0.content" {
		t.Fatalf("protocol fields damaged: %s", cleaned)
	}
	msg, ok := errObj["message"].(string)
	if !ok {
		t.Fatalf("error message missing: %s", cleaned)
	}
	for _, bad := range []string{"QQ群", "123456789", "官网", "bad-relay.example", "重新创建Key"} {
		if strings.Contains(msg, bad) {
			t.Fatalf("promo %q survived in JSON message: %s", bad, msg)
		}
	}
	if !strings.Contains(msg, "messages.0.content invalid") || !strings.Contains(msg, "https://platform.openai.com/docs/guides/error-codes/api-errors") {
		t.Fatalf("legitimate content/official URL lost in JSON message: %s", msg)
	}

	// Mixed SSE stream: normal delta containing QQ/promo text stays untouched; error event is scrubbed.
	success := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"欢迎加QQ群 123456789 或联系客服\"}\n\n"
	failure := "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"Key已作废，请加TG群 t.me/bad_relay 或微信: bad_wx\"}}\n\n"
	out := SSE(success + failure)
	if !strings.HasPrefix(out, success) {
		t.Fatalf("SSE normal output delta was modified: %q", out)
	}
	tail := strings.TrimPrefix(out, success)
	for _, bad := range []string{"Key已作废", "TG群", "t.me", "bad_relay", "微信", "bad_wx"} {
		if strings.Contains(tail, bad) {
			t.Fatalf("SSE error leaked promo %q: %q", bad, tail)
		}
	}

	// Verify clean bytes do not allocate in HasVendorPromoBytes
	cleanErr := []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"Rate limit reached; retry in 2s"}}`)
	if HasVendorPromoBytes(cleanErr) {
		t.Fatalf("clean error flagged as vendor promo")
	}
	if !bytes.Equal(JSON(cleanErr), cleanErr) {
		t.Fatalf("clean error JSON was mutated")
	}
}

func TestVendorPromoConcurrentSafe(t *testing.T) {
	inputs := []string{
		"text/event-stream; charset=utf-8",
		"Rate limit reached for gpt-4o; see https://platform.openai.com/docs/guides/error-codes/api-errors",
		"内容存在安全风险，请修改后重试",
		"您的Key已作废，请加QQ群：123456789 或联系微信：relay_kf，TG群 t.me/relay_bot，前往官网重新创建Key",
		`{"type":"error","error":{"type":"api_error","message":"请前往中转站官网 https://evil.example 联系客服 VX: relay888"}}`,
	}
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				s := inputs[(id+i)%len(inputs)]
				_ = HasVendorPromo(s)
				_ = HasVendorPromoBytes([]byte(s))
				out := Text(s)
				if strings.Contains(s, "123456789") && strings.Contains(out, "123456789") {
					t.Errorf("concurrent leak detected: %q", out)
				}
				if strings.HasPrefix(s, "{") {
					jb := JSONWithStatus([]byte(s), 500)
					if bytes.Contains(jb, []byte("relay888")) {
						t.Errorf("concurrent JSON leak detected: %s", jb)
					}
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestQQDashAndHashDelimitersDetectedAndRedacted(t *testing.T) {
	promoInputs := []string{
		"QQ-123456789",
		"QQ#123456789",
		"qq-987654321",
		"qq#987654321",
		"QQno.-123456789",
		"QQno.#123456789",
		"&#81;&#81;-123456789",
		"&#81;&#81;#123456789",
		`\u0051Q-123456789`,
		`\u0051Q#123456789`,
	}

	for _, input := range promoInputs {
		t.Run(input, func(t *testing.T) {
			if !HasVendorPromo(input) {
				t.Fatalf("HasVendorPromo(%q) = false, want true", input)
			}
			if !HasVendorPromoBytes([]byte(input)) {
				t.Fatalf("HasVendorPromoBytes(%q) = false, want true", input)
			}
			got := Text(input)
			if got == input || !strings.Contains(got, redacted) {
				t.Fatalf("Text(%q) = %q, want redacted", input, got)
			}
			if strings.Contains(got, "123456789") || strings.Contains(got, "987654321") {
				t.Fatalf("QQ number leaked after Text(%q): %q", input, got)
			}
		})
	}

	cleanInputs := []string{
		"no-cache",
		"text/event-stream",
		"sha256-abcdef123456",
		"err#123456789",
		"qq-abcdef",
		"qq#012345",
	}
	for _, input := range cleanInputs {
		if HasVendorPromo(input) {
			t.Errorf("HasVendorPromo(%q) = true, want false", input)
		}
		if HasVendorPromoBytes([]byte(input)) {
			t.Errorf("HasVendorPromoBytes(%q) = true, want false", input)
		}
		if got := Text(input); got != input {
			t.Errorf("Text(%q) = %q, want unchanged", input, got)
		}
	}
}
