package clientprivacy

import (
	"strings"
	"testing"
)

// Anthropic 官方参数路径在错误信息里必须原样保留：客户端要按这些字段名
// 修正请求。曾因被域名规则误判，thinking.type.enabled 被打码成 [redacted]。
func TestTextKeepsAnthropicParameterPaths(t *testing.T) {
	cases := []string{
		"\"thinking.type.enabled\" is not supported for this model. Use \"thinking.type.adaptive\" and \"output_config.effort\" to control thinking behavior.",
		"`thinking.type.enabled` is not supported for this model.",
		"`thinking.budget_tokens` must be less than max_tokens.",
		"`output_config.format` must be a json_schema object.",
		"`tool_choice.type` must be one of auto, any, tool.",
		"`metadata.user_id` must be a string.",
		"`max_tokens` is required.",
		"`temperature` is deprecated for this model.",
		// Pydantic / schema 校验路径（含未知字段与下划线字段名）必须原样保留。
		"messages.0.foo_unknown_field: Extra inputs are not permitted",
		"messages.0.content.0.foo_unknown_field: Extra inputs are not permitted",
		"thinking.block_binding: Extra inputs are not permitted",
		"messages.0.unknownfield: Extra inputs are not permitted",
		"messages.0.content.0.unknownfield: Extra inputs are not permitted",
		"thinking.unknown: Extra inputs are not permitted",
		"body.messages.0.content.0.foo: Extra inputs are not permitted",
		"messages.0.content.0.id: Invalid value",
		"tools.0.name: Invalid tool name",
		"tools.0.function.name: Invalid tool name",
		// Anthropic 新文档域名（platform.claude.com / docs.claude.com）必须原样保留。
		"See https://platform.claude.com/docs/en/build-with-claude/extended-thinking for details.",
		"See https://docs.claude.com/en/docs/build-with-claude/extended-thinking for details.",
	}
	for _, input := range cases {
		if got := Text(input); got != input {
			t.Errorf("Text() altered a documented Anthropic parameter path\n input: %s\n  got: %s", input, got)
		}
	}
}

// 真正的上游诊断（域名、内网地址、凭据）仍然必须被清除。
func TestTextStillRedactsUpstreamDiagnostics(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		banned []string
	}{
		{
			name:   "internal hostname",
			input:  "dial tcp: lookup internal-gw.corp.example: no such host",
			banned: []string{"internal-gw.corp.example"},
		},
		{
			name:   "private ip",
			input:  "connection to 10.1.2.3:8080 refused",
			banned: []string{"10.1.2.3"},
		},
		{
			name:   "api key",
			input:  "invalid api key " + syntheticAPIKey,
			banned: []string{syntheticAPIKey},
		},
		{
			name:   "upstream url",
			input:  "POST https://relay.example.test/v1/messages failed",
			banned: []string{"https://relay.example.test/v1/messages"},
		},
		{
			name:   "claude api host must still be redacted",
			input:  "POST https://api.claude.com/v1/messages failed",
			banned: []string{"api.claude.com"},
		},
		{
			name:   "domain disguised under api root prefix",
			input:  "dial tcp: lookup messages.relay.example.com: no such host",
			banned: []string{"messages.relay.example.com"},
		},
		{
			name:   "domain with test tld under messages prefix",
			input:  "upstream messages.0.evil.test failed",
			banned: []string{"messages.0.evil.test"},
		},
		{
			name:   "api root path with port",
			input:  "dial tcp messages.0.content:8443 refused",
			banned: []string{"messages.0.content:8443"},
		},
		{
			name:   "underscore label with real tld",
			input:  "lookup my_relay.corp.example: no such host",
			banned: []string{"my_relay.corp.example"},
		},
		{
			name:   "ccTLD hostname disguised under api root in lookup diagnostic",
			input:  "dial tcp: lookup messages.relay.it: no such host",
			banned: []string{"messages.relay.it"},
		},
		{
			name:   "ccTLD hostname disguised under api root without lookup keyword",
			input:  "upstream messages.relay.nl failed",
			banned: []string{"messages.relay.nl"},
		},
		{
			name:   "ccTLD after array index not in safe leaf list",
			input:  "upstream messages.0.it failed",
			banned: []string{"messages.0.it"},
		},
		{
			name:   "indexed leaf name inside DNS lookup diagnostic still redacted",
			input:  "dial tcp: lookup messages.0.foo: no such host",
			banned: []string{"messages.0.foo"},
		},
	}
	for _, tc := range cases {
		got := Text(tc.input)
		for _, secret := range tc.banned {
			if strings.Contains(got, secret) {
				t.Errorf("%s: Text() leaked %q\n input: %s\n   got: %s", tc.name, secret, tc.input, got)
			}
		}
	}
}

// syntheticAPIKey 是本包测试用的合成占位值：不指向任何真实凭据。
const syntheticAPIKey = "sk-" + "syntheticplaceholder0000000000"
