package service

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// openAIResponsesWebSearchPreviewType 是 OpenAI 已退役的工具类型名。
// 官方仍接受它（内部折算成 web_search），但多数第三方 Responses 兼容上游
// 只认新名，收到 preview 直接 400：
//
//	Unsupported tool type: web_search_preview
//
// 第三方上游可接受 web_search 而拒绝 preview。出站前将旧名规整为新名。
const openAIResponsesWebSearchPreviewType = "web_search_preview"

// normalizeOpenAIResponsesLegacyWebSearchToolType 把 tools[].type 与
// tool_choice.type 上的 web_search_preview（含带日期后缀的变体）改写成
// web_search，其余字段原样保留。
//
// 无命中时返回原切片（fast path 只做一次子串搜索，不解析 JSON）。
func normalizeOpenAIResponsesLegacyWebSearchToolType(body []byte) ([]byte, bool, error) {
	return normalizeOpenAIResponsesLegacyWebSearchToolTypeCtx(nil, body)
}

func normalizeOpenAIResponsesLegacyWebSearchToolTypeCtx(c *gin.Context, body []byte) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}

	var tools, choice gjson.Result
	if top := RequestBodyTop(c, body); top.idx != nil {
		tools = top.Get("tools")
		choice = top.Get("tool_choice")
		hasToolsCandidate := tools.IsArray() && strings.Contains(tools.Raw, openAIResponsesWebSearchPreviewType)
		hasChoiceCandidate := choice.IsObject() && strings.Contains(choice.Raw, openAIResponsesWebSearchPreviewType)
		if !hasToolsCandidate && !hasChoiceCandidate {
			return body, false, nil
		}
	} else {
		if !bytes.Contains(body, []byte(openAIResponsesWebSearchPreviewType)) {
			return body, false, nil
		}
		view := parseRawJSONView(body)
		tools = view.Get("tools")
		choice = view.Get("tool_choice")
	}

	out := body
	changed := false

	if tools.IsArray() && strings.Contains(tools.Raw, openAIResponsesWebSearchPreviewType) {
		var setErr error
		idx := 0
		tools.ForEach(func(_, tool gjson.Result) bool {
			if isLegacyWebSearchPreviewType(tool.Get("type").String()) {
				next, err := sjson.SetBytes(out, "tools."+strconv.Itoa(idx)+".type", "web_search")
				if err != nil {
					setErr = err
					return false
				}
				out = next
				changed = true
			}
			idx++
			return true
		})
		if setErr != nil {
			return body, false, setErr
		}
	}

	if choice.IsObject() && strings.Contains(choice.Raw, openAIResponsesWebSearchPreviewType) &&
		isLegacyWebSearchPreviewType(choice.Get("type").String()) {
		next, err := sjson.SetBytes(out, "tool_choice.type", "web_search")
		if err != nil {
			return body, false, err
		}
		out = next
		changed = true
	}

	if !changed {
		return body, false, nil
	}
	return out, true, nil
}

func isLegacyWebSearchPreviewType(toolType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(toolType)), openAIResponsesWebSearchPreviewType)
}
