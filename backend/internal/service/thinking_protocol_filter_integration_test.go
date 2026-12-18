package service

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// 第三方 Claude 兼容上游 (DeepSeek/Kimi/GLM 等) 要求历史 thinking block 原样回传，
// 任何过滤都会破坏「thinking 必须 round-trip」契约。这些测试锁住「mappedModel 命中
// passback-required 时，3 个过滤函数都返回原 body」的行为，避免回归。
// 详见 .pensieve/short-term/knowledge/thinking-block-filter-third-party-upstream-inversion/

const passbackThinkingBody = `{
	"model":"deepseek-v4-pro",
	"thinking":{"type":"enabled","budget_tokens":1024},
	"messages":[
		{"role":"user","content":[{"type":"text","text":"Hi"}]},
		{"role":"assistant","content":[
			{"type":"thinking","thinking":"Let me think..."},
			{"type":"text","text":"Answer"}
		]}
	]
}`

func TestFilterThinkingBlocks_SkipsForPassbackRequired(t *testing.T) {
	in := []byte(passbackThinkingBody)
	out := FilterThinkingBlocks(in, "deepseek-v4-pro")
	// passback-required: 原样回传 body（byte-for-byte 不变）
	require.True(t, bytes.Equal(in, out), "passback-required 上游不应过滤 thinking block")
}

func TestFilterThinkingBlocksForRetry_SkipsForPassbackRequired(t *testing.T) {
	in := []byte(passbackThinkingBody)
	out := FilterThinkingBlocksForRetry(in, "kimi-coding")
	require.True(t, bytes.Equal(in, out), "passback-required 上游 retry 不应剥离 thinking block")
}

func TestFilterSignatureSensitiveBlocksForRetry_SkipsForPassbackRequired(t *testing.T) {
	in := []byte(passbackThinkingBody)
	out := FilterSignatureSensitiveBlocksForRetry(in, "glm-5.1")
	require.True(t, bytes.Equal(in, out), "passback-required 上游不应降级 thinking/tool block")
}

// 反向验证：anthropic-strict 路径仍然按原逻辑剥离无 signature 的 thinking block
func TestFilterThinkingBlocks_StripsForAnthropicStrict(t *testing.T) {
	in := []byte(passbackThinkingBody)
	out := FilterThinkingBlocks(in, "claude-sonnet-4-5")
	// anthropic-strict: thinking.type=enabled 且 thinking block 无 signature → 应剥离
	require.False(t, bytes.Equal(in, out), "anthropic-strict 上游应剥离无 signature 的 thinking block")
	require.NotContains(t, string(out), `"type":"thinking"`)
}

// Unknown 协议族保守不过滤（与 passback-required 一致）
func TestFilterThinkingBlocks_SkipsForUnknownModel(t *testing.T) {
	in := []byte(passbackThinkingBody)
	out := FilterThinkingBlocks(in, "yi-large")
	require.True(t, bytes.Equal(in, out), "unknown 协议族保守不过滤")
}

func TestFilterThinkingBlocks_SkipsForEmptyModel(t *testing.T) {
	in := []byte(passbackThinkingBody)
	out := FilterThinkingBlocks(in, "")
	require.True(t, bytes.Equal(in, out), "空 model 保守不过滤")
}

// retry 路径上 unknown 与 passback-required 行为对称：都返回原 body。
// 避免「预过滤跳过但 retry 仍剥离」的语义裂缝。
func TestFilterThinkingBlocksForRetry_SkipsForUnknownModel(t *testing.T) {
	in := []byte(passbackThinkingBody)
	out := FilterThinkingBlocksForRetry(in, "yi-large")
	require.True(t, bytes.Equal(in, out), "unknown 协议族 retry 不应剥离 thinking block")
}

func TestFilterSignatureSensitiveBlocksForRetry_SkipsForUnknownModel(t *testing.T) {
	in := []byte(passbackThinkingBody)
	out := FilterSignatureSensitiveBlocksForRetry(in, "gpt-5.1")
	require.True(t, bytes.Equal(in, out), "unknown 协议族不应降级 thinking/tool block")
}

// Anthropic 平台账号永远不自动吞掉空签名/缺失签名的 thinking 块，确保原样透传上游严格 400 校验。
func TestShouldPreFilterThinkingBlocksForAccount_NeverFiltersAnthropicAccounts(t *testing.T) {
	for _, accType := range []string{
		AccountTypeAPIKey,
		AccountTypeOAuth,
		AccountTypeSetupToken,
		AccountTypeServiceAccount,
		AccountTypeBedrock,
	} {
		acc := &Account{Platform: PlatformAnthropic, Type: accType}
		require.False(t, shouldPreFilterThinkingBlocksForAccount(acc, "claude-sonnet-5-5"),
			"Anthropic %s account must never pre-filter thinking blocks", accType)
		require.False(t, shouldPreFilterThinkingBlocksForAccount(acc, "claude-opus-4-6"),
			"Anthropic %s account must never pre-filter thinking blocks", accType)
	}

	// 非 Anthropic 平台仍遵循模型协议族规则
	require.True(t, shouldPreFilterThinkingBlocksForAccount(&Account{Platform: PlatformAntigravity, Type: AccountTypeOAuth}, "claude-sonnet-4-6"))
	require.False(t, shouldPreFilterThinkingBlocksForAccount(&Account{Platform: "deepseek", Type: AccountTypeAPIKey}, "deepseek-v4-pro"))
	require.True(t, shouldPreFilterThinkingBlocksForAccount(nil, "claude-sonnet-4-6"))
}

// Anthropic 平台账号的签名 400 不做降级重试，保持上游严格 400；非 Anthropic 平台保持原行为。
func TestShouldRectifySignatureError_PreservesAnthropicPlatformAccounts(t *testing.T) {
	sigErr := []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid signature in thinking block"}}`)
	svc := &GatewayService{}
	for _, accType := range []string{
		AccountTypeAPIKey,
		AccountTypeOAuth,
		AccountTypeSetupToken,
		AccountTypeServiceAccount,
		AccountTypeBedrock,
	} {
		acc := &Account{Platform: PlatformAnthropic, Type: accType}
		require.False(t, svc.shouldRectifySignatureError(context.Background(), acc, sigErr, "claude-opus-4-6"),
			"Anthropic %s account must not downgrade-retry a signature 400", accType)
	}
	require.True(t, svc.shouldRectifySignatureError(context.Background(),
		&Account{Platform: PlatformAntigravity, Type: AccountTypeOAuth}, sigErr, "claude-opus-4-6"),
		"non-Anthropic platform keeps the existing signature rectifier behavior")
}
