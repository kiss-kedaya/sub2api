package service

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// anthropicModelRequiresAdaptiveThinking 判断直连 Anthropic 的模型是否已经拒绝
// thinking.type="enabled"。单一规则由 internal/pkg/claude.RequiresAdaptiveThinking 维护。
func anthropicModelRequiresAdaptiveThinking(modelID string) bool {
	return claude.RequiresAdaptiveThinking(modelID)
}

// RewriteAnthropicThinkingForModel 是所有出站 Anthropic 请求体 thinking 改写的统一入口。
//
// 「请求整流器」里的 Anthropic thinking 改写子开关默认关闭：
//   - 关闭（默认）：直接返回入参切片，body 一个字节都不改，与上游直连行为一致；
//   - 打开：套用 sanitizeAnthropicThinkingForModel 的兼容改写（5.5 代模型的
//     disabled / enabled+budget_tokens / between_tools 漂移修正）。
//
// 改写是可选兼容层，透传才是默认语义；因此读取开关失败也按关闭处理。
func (s *SettingService) RewriteAnthropicThinkingForModel(ctx context.Context, body []byte, modelID string) []byte {
	if !s.IsAnthropicThinkingRewriteEnabled(ctx) {
		return body
	}
	return sanitizeAnthropicThinkingForModel(body, modelID)
}

// sanitizeAnthropicThinkingForModel 修正直连 Anthropic 路径上的 thinking 协议漂移：
// 对已不接受 "enabled" 的模型把 thinking.type 换成 "adaptive"。
//
// 为什么连 budget_tokens 一起删：
//   - adaptive 的语义是「由模型自决思考预算」，budget_tokens 对它没有作用，删掉不丢语义；
//   - 上游把 adaptive 和 output_config.effort 组合在一起描述，没有定义 adaptive 下的
//     budget_tokens，留着只多一个被拒的可能。
//
// 只动 thinking 一个对象，其余字段字节级原样保留；无命中时返回原切片。
func sanitizeAnthropicThinkingForModel(body []byte, modelID string) []byte {
	if len(body) == 0 || !anthropicModelRequiresAdaptiveThinking(modelID) {
		return body
	}

	thinking := gjson.GetBytes(body, "thinking")
	if !thinking.IsObject() {
		return body
	}

	// 已验证的上游 thinking 兼容矩阵：
	//   opus-5-5  : enabled / disabled / between_tools 全部 400；adaptive（带不带
	//               budget_tokens 都行）和省略 thinking 都是 200。
	//   sonnet-5-5: adaptive 与 between_tools 200；enabled / disabled 400。
	// 因此不能再只处理 "enabled"：客户端把 thinking 关掉时会发 disabled，
	// 上游同样直接 400。disabled 的语义是「不要思考」，与省略 thinking 等价，
	// 只能整段删除（改 adaptive 会把用户明确关掉的思考又打开）。
	switch thinking.Get("type").String() {
	case "enabled":
		// 保持「开思考」语义，换成上游唯一接受的 adaptive。
		out := body
		changed := false
		if next, err := sjson.SetBytes(out, "thinking.type", "adaptive"); err == nil {
			out = next
			changed = true
		}
		if thinking.Get("budget_tokens").Exists() {
			if next, err := sjson.DeleteBytes(out, "thinking.budget_tokens"); err == nil {
				out = next
				changed = true
			}
		}
		if !changed {
			return body
		}
		return out

	case "between_tools":
		// 只有 sonnet 5.5 接受 between_tools；opus 会报
		// "thinking.type=between_tools is unsupported"。
		if anthropicModelAllowsBetweenToolsThinking(modelID) {
			return body
		}
		out := body
		changed := false
		if next, err := sjson.SetBytes(out, "thinking.type", "adaptive"); err == nil {
			out = next
			changed = true
		}
		if thinking.Get("budget_tokens").Exists() {
			if next, err := sjson.DeleteBytes(out, "thinking.budget_tokens"); err == nil {
				out = next
				changed = true
			}
		}
		if !changed {
			return body
		}
		return out

	case "disabled":
		// 上游不接受 disabled，唯一合法且保留原意的表达是省略 thinking。
		out, err := sjson.DeleteBytes(body, "thinking")
		if err != nil {
			return body
		}
		return removeThinkingDependentContextStrategies(out)

	default:
		return body
	}
}

// anthropicModelAllowsBetweenToolsThinking 判断模型是否接受
// thinking.type="between_tools"。目前只有 sonnet 5.5 明确支持；opus 5.5 实测 400。
func anthropicModelAllowsBetweenToolsThinking(modelID string) bool {
	return strings.Contains(strings.ToLower(modelID), "sonnet")
}
