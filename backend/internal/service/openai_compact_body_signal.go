package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// openAINativeCompactionV2Key 标记本请求是原生 remote compaction v2
// （裸 /responses + stream:true + compaction_trigger），由 handler 在判定后
// 写入，供上游请求构造时补注协商头。
const openAINativeCompactionV2Key = "openai_native_compaction_v2"

const openAIRemoteCompactionV2Feature = "remote_compaction_v2"

// MarkOpenAINativeCompactionV2 由 handler 在识别出原生 v2 压缩请求时调用。
func MarkOpenAINativeCompactionV2(c *gin.Context) {
	if c != nil {
		c.Set(openAINativeCompactionV2Key, true)
	}
}

// NormalizeCompactionTriggerInputOrder keeps a single compaction trigger as
// the final Responses input item, as required by the upstream v2 wire format.
func NormalizeCompactionTriggerInputOrder(body []byte) ([]byte, bool, error) {
	return NormalizeCompactionTriggerInputOrderCtx(nil, body)
}

// NormalizeCompactionTriggerInputOrderCtx reuses request-scoped BodyTop /
// responsesInputIndex memos when available to avoid redundant full-body scans
// and duplicate validJSON validation on the common no-trigger path.
func NormalizeCompactionTriggerInputOrderCtx(c *gin.Context, body []byte) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}
	top := RequestBodyTop(c, body)
	if idx := top.cachedResponsesInput(); idx != nil && idx.usable && !idx.hasCompactionTrigger {
		return body, false, nil
	}
	// Fast path: requests without a compaction trigger never change anything.
	// Single-pass scan for literal "compaction_trigger" or \u00XX escapes that
	// can spell its ASCII bytes (0x5f, 0x61..0x74), avoiding redundant scans and
	// false triggers on HTML (\u003c/\u003e/\u0026) or control (\u0000..\u001f) escapes.
	if !bodyMayHaveCompactionTrigger(body) {
		return body, false, nil
	}
	if !top.Valid() && !json.Valid(body) {
		return body, false, fmt.Errorf("normalize compaction trigger input order: invalid JSON")
	}
	if inputStart, inputEnd, isArray, ok := locateJSONInputArraySpan(c, body); ok {
		if !isArray {
			return body, false, nil
		}
		type itemSpan struct{ start, end int }
		var keepBuf [16]itemSpan
		keep := keepBuf[:0]
		triggerCount := 0
		itemCount := 0
		lastIsTrigger := false
		keptBytes := 0
		needFallback := false
		elemOK := jsonForEachElementSpan(body, inputStart, inputEnd, func(elemStart, elemEnd int) bool {
			itemCount++
			isTrigger := false
			if body[elemStart] == '{' {
				if bodyMayHaveCompactionTrigger(body[elemStart:elemEnd]) {
					var typeRaw string
					var hasType bool
					memberOK := jsonForEachMemberSpan(body, elemStart, elemEnd, func(key string, valStart, valEnd, _, _ int) bool {
						if key == "type" {
							typeRaw = jsonView(body[valStart:valEnd])
							hasType = true
							return false
						}
						return true
					})
					if !memberOK {
						needFallback = true
						return false
					}
					if hasType && extractJSONMemberString(typeRaw, false) == "compaction_trigger" {
						isTrigger = true
					}
				}
			}
			lastIsTrigger = isTrigger
			if isTrigger {
				triggerCount++
			} else {
				keep = append(keep, itemSpan{start: elemStart, end: elemEnd})
				keptBytes += elemEnd - elemStart
			}
			return true
		})
		if elemOK && !needFallback {
			if triggerCount == 0 || (triggerCount == 1 && itemCount > 0 && lastIsTrigger) {
				return body, false, nil
			}
			const appendedTrigger = `{"type":"compaction_trigger"}`
			keptCount := len(keep) + 1
			arrayLen := 2 + keptBytes + len(appendedTrigger) + (keptCount - 1)
			outputLen := len(body) - (inputEnd - inputStart) + arrayLen
			out := make([]byte, 0, outputLen)
			out = append(out, body[:inputStart]...)
			out = append(out, '[')
			for idx, sp := range keep {
				if idx > 0 {
					out = append(out, ',')
				}
				out = append(out, body[sp.start:sp.end]...)
			}
			if len(keep) > 0 {
				out = append(out, ',')
			}
			out = append(out, appendedTrigger...)
			out = append(out, ']')
			out = append(out, body[inputEnd:]...)
			return out, true, nil
		}
	}
	input := parseRawJSONView(body).Get("input")
	if !input.IsArray() {
		return body, false, nil
	}
	triggerCount := 0
	itemCount := 0
	lastIsTrigger := false
	input.ForEach(func(_, item gjson.Result) bool {
		lastIsTrigger = item.IsObject() && item.Get("type").String() == "compaction_trigger"
		if lastIsTrigger {
			triggerCount++
		}
		itemCount++
		return true
	})
	if triggerCount == 0 {
		return body, false, nil
	}
	if triggerCount == 1 && itemCount > 0 && lastIsTrigger {
		return body, false, nil
	}
	return rewriteOpenAIResponsesInput(body, func(_ int, item gjson.Result) (string, bool, bool, error) {
		if item.IsObject() && item.Get("type").String() == "compaction_trigger" {
			return "", false, true, nil
		}
		return item.Raw, true, false, nil
	}, `{"type":"compaction_trigger"}`)
}

func isOpenAINativeCompactionV2(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return c.GetBool(openAINativeCompactionV2Key)
}

// IsOpenAINativeCompactionV2 reports whether the handler identified this
// request as the native remote compaction v2 wire. It exposes only the
// request-scoped boolean marker; no request payload is retained.
func IsOpenAINativeCompactionV2(c *gin.Context) bool {
	return isOpenAINativeCompactionV2(c)
}

// ensureOpenAIRemoteCompactionV2BetaFeature 确保出站 x-codex-beta-features
// 头包含 remote_compaction_v2。真实 Codex 发送 compaction_trigger 时总会同时
// 携带该协商头（codex-rs build_model_client_beta_features_header 对该 feature
// 特判 advertise）；上游或下游网关链剥掉它后，请求会在依赖该头做门控的
// 环节被降级（#5586）。这里在原生 v2 请求出站前补齐，使线型与真实 Codex
// 一致。已存在时保持原样，不重复追加。
func ensureOpenAIRemoteCompactionV2BetaFeature(h http.Header) {
	if h == nil {
		return
	}
	tokens := make([]string, 0, 4)
	for _, value := range h.Values("x-codex-beta-features") {
		for _, token := range strings.Split(value, ",") {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}
			if token == openAIRemoteCompactionV2Feature {
				return
			}
			tokens = append(tokens, token)
		}
	}
	tokens = append(tokens, openAIRemoteCompactionV2Feature)
	h.Set("x-codex-beta-features", strings.Join(tokens, ","))
}

// hasOpenAICodexBetaFeaturesHeader 报告出站头里是否已存在非空的
// x-codex-beta-features（即客户端自己声明过能力集）。
func hasOpenAICodexBetaFeaturesHeader(h http.Header) bool {
	if h == nil {
		return false
	}
	for _, value := range h.Values("x-codex-beta-features") {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

// applyOpenAICodexBetaFeatures 按真实 Codex 的会话级行为补注
// x-codex-beta-features。
//
// codex 侧规则（codex-rs：session/mod.rs build_model_client_beta_features_header
// 组装、client.rs build_responses_headers 附加）：该头是**会话级常量**，挂在
// /responses、WS 握手、/responses/compact 三处的**每一个**请求上，而不是只挂
// 压缩回合。其内容是"已启用且需要 advertise 的 feature 列表"，RemoteCompactionV2
// 被特判 advertise；实测默认安装下没有任何 Experimental 特性默认开启，
// 因此默认 Codex 的头值恰好就是单个 "remote_compaction_v2"。
//
// 网关据此对齐：
//   - 原生 v2 压缩回合（body 带 compaction_trigger 实锤）：无论账号类型都确保
//     v2 在列，覆盖中间网关裁剪 token 的情形（#5586）；
//   - ChatGPT codex 上游（OAuth）的其余请求：客户端**未**声明该头时补成默认
//     Codex 形态，消除"仅压缩回合才带该头"这种真实 Codex 不会产生的模式；
//   - 客户端已声明该头：原样保留。非空但不含 v2 表示用户显式关闭了该特性，
//     网关不得替其改写能力声明；
//   - 非 OAuth 上游（API Key/第三方兼容网关）：不做会话级注入，只保留压缩回合
//     的那一条，避免向非 Codex 后端撒 Codex 专属头。
//
// 已知无解的歧义：用户关掉 v2 且无其他特性时，真实 Codex 同样不发该头，与"老
// 客户端"在线型上不可区分，此时按默认形态补注。该用户的 legacy 压缩端点本就
// 已被上游下线（404），不存在可回退的正确行为。
func applyOpenAICodexBetaFeatures(c *gin.Context, account *Account, h http.Header) {
	if h == nil {
		return
	}
	if isOpenAINativeCompactionV2(c) {
		ensureOpenAIRemoteCompactionV2BetaFeature(h)
		return
	}
	if account == nil || !account.IsOpenAIOAuthLike() {
		return
	}
	if hasOpenAICodexBetaFeaturesHeader(h) {
		return
	}
	h.Set("x-codex-beta-features", openAIRemoteCompactionV2Feature)
}

// HasCompactionTriggerInInput detects an input item with
// type="compaction_trigger". The handler combines this body signal with the
// request path and stream flag to distinguish the native remote compaction v2
// wire from the legacy /responses/compact bridge.
func HasCompactionTriggerInInput(body []byte) bool {
	return HasCompactionTriggerInInputCtx(nil, body)
}

// HasCompactionTriggerInInputCtx detects an input item with
// type="compaction_trigger", reusing (or populating once per request) the
// request-scoped BodyTop / responsesInputIndex when available so repeated
// handler checks and downstream Responses input passes share a single walk.
func HasCompactionTriggerInInputCtx(c *gin.Context, body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if idx := RequestBodyTop(c, body).responsesInput(); idx != nil && idx.usable {
		return idx.hasCompactionTrigger
	}
	if !bodyMayHaveCompactionTrigger(body) {
		return false
	}
	inputStart, inputEnd, isArray, ok := locateJSONInputArraySpan(c, body)
	if !ok {
		input := parseRawJSONView(body).Get("input")
		if !input.IsArray() {
			return false
		}
		found := false
		input.ForEach(func(_, item gjson.Result) bool {
			if item.Get("type").String() == "compaction_trigger" {
				found = true
				return false
			}
			return true
		})
		return found
	}
	if !isArray {
		return false
	}
	found := false
	elemOK := jsonForEachElementSpan(body, inputStart, inputEnd, func(elemStart, elemEnd int) bool {
		if body[elemStart] != '{' {
			return true
		}
		elem := jsonView(body[elemStart:elemEnd])
		if !bodyMayHaveCompactionTrigger(body[elemStart:elemEnd]) {
			return true
		}
		var typeRaw string
		var hasType bool
		memberOK := jsonForEachMemberSpan(body, elemStart, elemEnd, func(key string, valStart, valEnd, _, _ int) bool {
			if key == "type" {
				typeRaw = jsonView(body[valStart:valEnd])
				hasType = true
				return false
			}
			return true
		})
		if !memberOK {
			if gjson.Parse(elem).Get("type").String() == "compaction_trigger" {
				found = true
				return false
			}
			return true
		}
		if hasType && extractJSONMemberString(typeRaw, false) == "compaction_trigger" {
			found = true
			return false
		}
		return true
	})
	if elemOK {
		return found
	}
	gjson.Parse(jsonView(body[inputStart:inputEnd])).ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() == "compaction_trigger" {
			found = true
			return false
		}
		return true
	})
	return found
}

var compactionTriggerLiteral = []byte("compaction_trigger")

// bodyMayHaveCompactionTrigger checks whether body can possibly contain a JSON
// string unescaping to "compaction_trigger", either verbatim or via \u00XX
// escapes for its ASCII characters (0x5f '_', 0x61..0x74 lowercase letters).
// Uses adaptive two-anchor AVX2 bytes.IndexByte scans to avoid IndexByte
// false-stop storms on common 'c'/'\\' bytes and skips non-trigger escapes
// like HTML \u003c/\u003e/\u0026 or control \u0000..\u001f.
func bodyMayHaveCompactionTrigger(body []byte) bool {
	if len(body) < len(compactionTriggerLiteral) {
		return false
	}
	return containsCompactionTriggerLiteral(body) || hasCompactionTriggerUnicodeEscape(body)
}

func containsCompactionTriggerLiteral(body []byte) bool {
	nLen := len(compactionTriggerLiteral)
	if len(body) < nLen {
		return false
	}
	maxStart := len(body) - nLen
	pos := 0
	// Anchor A: '_' (offset 10, absent from base64/prose); Anchor B: 'g' (offset 14, rare in JSON/code).
	off, ch := 10, byte('_')
	altOff, altCh := 14, byte('g')

	const (
		switchCheckFails = 8
		minStridePerFail = 128
	)
	fails := 0
	windowStart := 0

	for pos <= maxStart {
		idx := bytes.IndexByte(body[pos+off:maxStart+off+1], ch)
		if idx < 0 {
			return false
		}
		start := pos + idx
		if body[start+altOff] == altCh && body[start+15] == 'g' && bytes.Equal(body[start:start+nLen], compactionTriggerLiteral) {
			return true
		}
		pos = start + 1
		fails++
		if fails == switchCheckFails {
			if pos-windowStart < switchCheckFails*minStridePerFail {
				off, altOff = altOff, off
				ch, altCh = altCh, ch
			}
			fails = 0
			windowStart = pos
		}
	}
	return false
}

func hasCompactionTriggerUnicodeEscape(body []byte) bool {
	if len(body) < 6 {
		return false
	}
	maxStart := len(body) - 6
	pos := 0
	// Anchor A: '\\' (offset 0, absent from base64/prose); Anchor B: '0' (offset 2, rarer than '\\' in escaped code).
	off, ch := 0, byte('\\')
	altOff, altCh := 2, byte('0')

	const (
		switchCheckFails = 8
		minStridePerFail = 128
	)
	fails := 0
	windowStart := 0

	for pos <= maxStart {
		idx := bytes.IndexByte(body[pos+off:maxStart+off+1], ch)
		if idx < 0 {
			return false
		}
		start := pos + idx
		if body[start+altOff] == altCh &&
			body[start] == '\\' && body[start+1] == 'u' &&
			body[start+2] == '0' && body[start+3] == '0' {
			h1, h2 := body[start+4], body[start+5]
			if isCompactionHexDigit(h2) && (h1 == '6' || h1 == '7' || (h1 == '5' && (h2 == 'f' || h2 == 'F'))) {
				return true
			}
		}
		pos = start + 1
		fails++
		if fails == switchCheckFails {
			if pos-windowStart < switchCheckFails*minStridePerFail {
				off, altOff = altOff, off
				ch, altCh = altCh, ch
			}
			fails = 0
			windowStart = pos
		}
	}
	return false
}

func isCompactionHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
