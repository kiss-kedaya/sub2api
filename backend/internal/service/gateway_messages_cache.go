package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// stripMessageCacheControl 移除 $.messages[*].content[*].cache_control。
// 与 Parrot _strip_message_cache_control 语义一致。
//
// 旧策略为什么整体清空：客户端（特别是 Claude Code）经常把 cache_control 打在
// "当前最后一条 user message" 上；下一轮对话 messages 追加后，原本的最后一条
// 变成中间某条，cache_control 还挂着就导致"前缀签名变化"，破坏缓存命中。
// 统一由代理重新打断点（addMessageCacheBreakpoints）才能在多轮间稳定。
func stripMessageCacheControl(body []byte) []byte {
	messages := gjson.Get(jsonView(body), "messages")
	if !messages.IsArray() {
		return body
	}
	msgIdx := -1
	messages.ForEach(func(_, msg gjson.Result) bool {
		msgIdx++
		content := msg.Get("content")
		if !content.IsArray() {
			return true
		}
		blockIdx := -1
		content.ForEach(func(_, block gjson.Result) bool {
			blockIdx++
			if !block.Get("cache_control").Exists() {
				return true
			}
			path := fmt.Sprintf("messages.%d.content.%d.cache_control", msgIdx, blockIdx)
			if next, err := sjson.DeleteBytes(body, path); err == nil {
				body = next
			}
			return true
		})
		return true
	})
	return body
}

// addMessageCacheBreakpoints 在 messages 上注入两个稳定的 cache 断点：
//  1. 最后一条 message
//  2. 当 messages 数量 ≥ 4 时，倒数第二个 role=user 的 message
//
// 与 Parrot add_cache_breakpoints 一致。两个断点 + system prompt block 的断点
// + tools[-1] 的断点共同构成最多 4 个断点（Anthropic 上限）。
//
// cache_control ttl 策略：
//   - 若目标 block 已有 cache_control.ttl → 不覆盖
//   - 否则写入 {"type":"ephemeral","ttl": claude.DefaultCacheControlTTL}
//
// 调用前应先 stripMessageCacheControl 以保证幂等和稳定。
func addMessageCacheBreakpoints(body []byte) []byte {
	messages := gjson.Get(jsonView(body), "messages")
	if !messages.IsArray() {
		return body
	}
	arr := messages.Array()
	if len(arr) == 0 {
		return body
	}

	body = injectCacheControlOnLastContentBlock(body, len(arr)-1, &arr[len(arr)-1])

	if len(arr) >= 4 {
		userCount := 0
		for i := len(arr) - 1; i >= 0; i-- {
			if arr[i].Get("role").String() != "user" {
				continue
			}
			userCount++
			if userCount == 2 {
				body = injectCacheControlOnLastContentBlock(body, i, &arr[i])
				break
			}
		}
	}

	return body
}

// rewriteMessageCacheControlIfEnabled 按系统设置决定是否执行旧版 messages 缓存断点改写。
func (s *GatewayService) rewriteMessageCacheControlIfEnabled(ctx context.Context, body []byte) []byte {
	if s == nil || !s.isRewriteMessageCacheControlEnabled(ctx) {
		return body
	}
	body = stripMessageCacheControl(body)
	return addMessageCacheBreakpoints(body)
}

func (s *GatewayService) isRewriteMessageCacheControlEnabled(ctx context.Context) bool {
	if s == nil {
		return false
	}
	if s.settingService != nil {
		return s.settingService.IsRewriteMessageCacheControlEnabled(ctx)
	}
	return false
}

// injectCacheControlOnLastContentBlock 把 cache_control 断点打在 messages[idx]
// 的最后一个 content block 上。若 content 是 string，先升级成单块 text 数组
// （对齐 Parrot _inject_cache_on_msg 的行为）。
//
// msg 是调用方已持有的 gjson.Result 快照，用于省一次 GetBytes。
func injectCacheControlOnLastContentBlock(body []byte, idx int, msg *gjson.Result) []byte {
	content := msg.Get("content")

	if content.Type == gjson.String {
		text := content.String()
		blockRaw := fmt.Sprintf(
			`[{"type":"text","text":%s,"cache_control":{"type":"ephemeral","ttl":%q}}]`,
			mustJSONString(text), claude.DefaultCacheControlTTL,
		)
		if next, err := sjson.SetRawBytes(body, fmt.Sprintf("messages.%d.content", idx), []byte(blockRaw)); err == nil {
			body = next
		}
		return body
	}

	if !content.IsArray() {
		return body
	}
	contentArr := content.Array()
	if len(contentArr) == 0 {
		return body
	}
	lastBlockIdx := len(contentArr) - 1
	lastBlock := contentArr[lastBlockIdx]

	if cc := lastBlock.Get("cache_control"); cc.Exists() && cc.Get("ttl").String() != "" {
		return body
	}

	pathPrefix := fmt.Sprintf("messages.%d.content.%d.cache_control", idx, lastBlockIdx)
	existingCC := lastBlock.Get("cache_control")
	if existingCC.Exists() {
		if next, err := sjson.SetBytes(body, pathPrefix+".ttl", claude.DefaultCacheControlTTL); err == nil {
			body = next
		}
		return body
	}
	raw := fmt.Sprintf(`{"type":"ephemeral","ttl":%q}`, claude.DefaultCacheControlTTL)
	if next, err := sjson.SetRawBytes(body, pathPrefix, []byte(raw)); err == nil {
		body = next
	}
	return body
}

// mustJSONString 把一个 Go string 序列化为合法 JSON string（含引号），
// 用于 sjson.SetRawBytes 场景下手工拼 JSON。
func mustJSONString(s string) string {
	// Go string quoting can emit non-JSON escapes such as \x7f or \a.
	// Marshaling a string cannot fail.
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

const (
	messageContentTextBlockPrefix = `[{"type":"text","text":`
	messageContentTextBlockSuffix = `}]`
)

type messageContentSpan struct {
	start int
	end   int
}

// normalizeMessageContentBlocks converts non-empty JSON string values of
// messages[*].content into single-element Anthropic text content block arrays
// (`[{"type":"text","text":<raw-json-string>}]`) while leaving arrays, empty
// strings `""`, non-string values, `system`, and all `cache_control` metadata
// byte-for-byte untouched.
//
// Why: When clients slide Anthropic's 4-breakpoint `cache_control` window
// across multi-turn conversations, serializers often degrade an older message
// from `[{"type":"text","text":"...","cache_control":...}]` to `"..."` once
// its breakpoint rolls off. Upstreams/relays that do not canonicalize bare
// string content against single-block arrays break the prompt-cache prefix at
// that turn (commonly turn 4+).
//
// Fast path: Closure-free single pass over the top-level object and `messages`
// array; returns the exact original `body` slice with 0 allocations whenever
// no message has a non-empty string `content`.
//
// Rewrite path: Splices validated raw JSON string literals directly into a
// single exact-sized buffer, preserving escape sequences, field order, and
// UTF-8 BOM (if present) verbatim. Returns `body` unchanged on malformed JSON.
func normalizeMessageContentBlocks(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	start := 0
	if len(body) >= 3 && body[0] == 0xef && body[1] == 0xbb && body[2] == 0xbf {
		start = 3
	}
	objStart := skipJSONWhitespace(body, start)
	if objStart >= len(body) || body[objStart] != '{' {
		return body
	}
	objEnd := len(body)
	for objEnd > objStart && isJSONSpace(body[objEnd-1]) {
		objEnd--
	}
	if objEnd-objStart < 2 || body[objEnd-1] != '}' {
		return body
	}

	var edits []messageContentSpan
	s := jsonView(body)

	i := skipJSONWhitespace(body[:objEnd], objStart+1)
	if i == objEnd-1 {
		return body
	}
	for {
		if i >= objEnd-1 || body[i] != '"' {
			return body
		}
		keyStart := i
		keyEnd, esc, ok := jsonSkipString(s, i)
		if !ok || keyEnd >= objEnd {
			return body
		}
		var key string
		if esc {
			var decOK bool
			key, decOK = decodeEscapedJSONKey(s[keyStart:keyEnd])
			if !decOK {
				return body
			}
		} else {
			key = s[keyStart+1 : keyEnd-1]
		}
		i = skipJSONWhitespace(body[:objEnd], keyEnd)
		if i >= objEnd-1 || body[i] != ':' {
			return body
		}
		i = skipJSONWhitespace(body[:objEnd], i+1)
		if i >= objEnd-1 {
			return body
		}
		valStart := i
		valEnd, ok := jsonSkipValueStrict(body, valStart)
		if !ok || valEnd >= objEnd {
			return body
		}

		if key == "messages" && body[valStart] == '[' {
			var arrOK bool
			edits, arrOK = collectStringMessageContentSpans(body, s, valStart, valEnd, edits)
			if !arrOK {
				return body
			}
		}

		i = skipJSONWhitespace(body[:objEnd], valEnd)
		if i == objEnd-1 {
			break
		}
		if i >= objEnd-1 || body[i] != ',' {
			return body
		}
		i = skipJSONWhitespace(body[:objEnd], i+1)
	}

	if len(edits) == 0 {
		return body
	}

	const extraPerEdit = len(messageContentTextBlockPrefix) + len(messageContentTextBlockSuffix)
	out := make([]byte, 0, len(body)+len(edits)*extraPerEdit)
	cursor := 0
	for _, ed := range edits {
		out = append(out, body[cursor:ed.start]...)
		out = append(out, messageContentTextBlockPrefix...)
		out = append(out, body[ed.start:ed.end]...)
		out = append(out, messageContentTextBlockSuffix...)
		cursor = ed.end
	}
	out = append(out, body[cursor:]...)
	return out
}

func collectStringMessageContentSpans(body []byte, s string, arrStart, arrEnd int, edits []messageContentSpan) ([]messageContentSpan, bool) {
	if arrEnd-arrStart < 2 || body[arrStart] != '[' || body[arrEnd-1] != ']' {
		return edits, false
	}
	i := skipJSONWhitespace(body[:arrEnd], arrStart+1)
	if i == arrEnd-1 {
		return edits, true
	}
	for {
		elemStart := i
		elemEnd, ok := jsonSkipValueStrict(body, elemStart)
		if !ok || elemEnd >= arrEnd {
			return edits, false
		}
		if body[elemStart] == '{' {
			var msgOK bool
			edits, msgOK = collectStringContentSpanInMessage(body, s, elemStart, elemEnd, edits)
			if !msgOK {
				return edits, false
			}
		}
		i = skipJSONWhitespace(body[:arrEnd], elemEnd)
		if i == arrEnd-1 {
			return edits, true
		}
		if i >= arrEnd-1 || body[i] != ',' {
			return edits, false
		}
		i = skipJSONWhitespace(body[:arrEnd], i+1)
		if i >= arrEnd-1 {
			return edits, false
		}
	}
}

func collectStringContentSpanInMessage(body []byte, s string, objStart, objEnd int, edits []messageContentSpan) ([]messageContentSpan, bool) {
	if objEnd-objStart < 2 || body[objStart] != '{' || body[objEnd-1] != '}' {
		return edits, false
	}
	i := skipJSONWhitespace(body[:objEnd], objStart+1)
	if i == objEnd-1 {
		return edits, true
	}
	for {
		if i >= objEnd-1 || body[i] != '"' {
			return edits, false
		}
		keyStart := i
		keyEnd, esc, ok := jsonSkipString(s, i)
		if !ok || keyEnd >= objEnd {
			return edits, false
		}
		var key string
		if esc {
			var decOK bool
			key, decOK = decodeEscapedJSONKey(s[keyStart:keyEnd])
			if !decOK {
				return edits, false
			}
		} else {
			key = s[keyStart+1 : keyEnd-1]
		}
		i = skipJSONWhitespace(body[:objEnd], keyEnd)
		if i >= objEnd-1 || body[i] != ':' {
			return edits, false
		}
		i = skipJSONWhitespace(body[:objEnd], i+1)
		if i >= objEnd-1 {
			return edits, false
		}
		valStart := i
		valEnd, ok := jsonSkipValueStrict(body, valStart)
		if !ok || valEnd >= objEnd {
			return edits, false
		}
		// Wrap only non-empty JSON strings (raw length > 2, i.e. not `""`).
		// Empty `""` is left untouched because Anthropic rejects empty
		// `{"type":"text","text":""}` blocks and StripEmptyTextBlocks would
		// collapse it to `[]`.
		if key == "content" && valEnd-valStart > 2 && body[valStart] == '"' && body[valEnd-1] == '"' {
			edits = append(edits, messageContentSpan{start: valStart, end: valEnd})
		}
		i = skipJSONWhitespace(body[:objEnd], valEnd)
		if i == objEnd-1 {
			return edits, true
		}
		if i >= objEnd-1 || body[i] != ',' {
			return edits, false
		}
		i = skipJSONWhitespace(body[:objEnd], i+1)
	}
}
