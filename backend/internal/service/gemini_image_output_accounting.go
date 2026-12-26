package service

import (
	"bytes"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// geminiImageOutputCounterKey 是请求级图片计数器挂在 gin.Context 上的键。
const geminiImageOutputCounterKey = "gemini_image_output_counter"

// geminiImageOutputCounter 记录一次转发里 Gemini 上游真正回吐的图片数量。
//
// 取「单个 payload 内的最大值」而不是累加：Gemini 兼容上游的 SSE 分片可能是
// 累积式的（同一份内容在后续 chunk 里重复整段回来——本文件同目录的
// computeGeminiTextDelta 就是为此存在的），逐 chunk 累加会把同一张图算很多次。
// 计费上宁可少算不可多算，所以用 max 兜底：
//   - 非流式：整份响应体只观测一次，max 即真实张数；
//   - 累积式流：最后一个 chunk 含全部图片，max 仍是真实张数；
//   - 增量式流且多图分散在不同 chunk：会低估到 1，与改动前的模型名启发式同值，
//     不构成回退。
type geminiImageOutputCounter struct {
	count            int
	responseObserved bool
}

// beginGeminiImageOutputObservation 在每次 Forward 开头重置计数器。
// failover 会拿同一个 gin.Context 重跑转发，不重置就会把上一个账号的图数带进来。
func beginGeminiImageOutputObservation(c *gin.Context) *geminiImageOutputCounter {
	if c == nil {
		return nil
	}
	counter := &geminiImageOutputCounter{}
	c.Set(geminiImageOutputCounterKey, counter)
	return counter
}

func geminiImageOutputCounterFromContext(c *gin.Context) *geminiImageOutputCounter {
	if c == nil {
		return nil
	}
	value, ok := c.Get(geminiImageOutputCounterKey)
	if !ok {
		return nil
	}
	counter, _ := value.(*geminiImageOutputCounter)
	return counter
}

// observeGeminiImageOutputs 观测一段上游响应（整份或单个 chunk）里的图片。
// 调用点与 upstreamResponseModelObserver.ObserveGemini 一一对应——那里拿得到
// 解包后的上游响应体，这里需要的是同一份字节。
func observeGeminiImageOutputs(c *gin.Context, payload []byte) {
	counter := geminiImageOutputCounterFromContext(c)
	if counter == nil || len(payload) == 0 {
		return
	}
	if !counter.responseObserved {
		trimmed := bytes.TrimSpace(payload)
		if len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' &&
			(bytes.Contains(trimmed, []byte(`"candidates"`)) ||
				bytes.Contains(trimmed, []byte(`"promptFeedback"`)) ||
				bytes.Contains(trimmed, []byte(`"prompt_feedback"`))) &&
			gjson.ValidBytes(trimmed) {
			counter.responseObserved = true
		}
	}
	if count := countGeminiImageOutputs(payload); count > counter.count {
		counter.count = count
	}
}

// observeGeminiImageOutputsEnvelope validates a raw SSE/JSON envelope before
// unwrapping an optional OAuth/v1internal {"response": ...} wrapper.
func observeGeminiImageOutputsEnvelope(c *gin.Context, payload []byte) {
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return
	}
	inner, _ := unwrapGeminiResponse(payload)
	observeGeminiImageOutputs(c, inner)
}

func observedGeminiImageOutputs(c *gin.Context) int {
	counter := geminiImageOutputCounterFromContext(c)
	if counter == nil {
		return 0
	}
	return counter.count
}

// resolveGeminiImageCount 决定本次请求按几张图计费。
//
// 优先用上游真正返回的图片数：走 GeminiMessagesCompatService 的账号多是
// API Key + 自定义模型映射，客户端请求名和上游模型名都可能是站长自取的别名
// （issue #5358 里的 nana-banana-2），isImageGenerationModel 的白名单必然判不出，
// 于是 ImageCount=0，calculateRecordUsageCost 整条按次计费分支不触发，
// 生图请求全部记 $0。
//
// 只有未观测到有效响应时才退回模型名启发式。已经观测到的零图片结果
// （包括安全拒绝和纯文本响应）不能根据图片模型名制造一张图片的费用。
func resolveGeminiImageCount(c *gin.Context, originalModel, mappedModel string) int {
	if counter := geminiImageOutputCounterFromContext(c); counter != nil && (counter.responseObserved || counter.count > 0) {
		return counter.count
	}
	if isImageGenerationModel(originalModel) || isImageGenerationModel(mappedModel) {
		return 1
	}
	return 0
}

var (
	geminiInlineDataKeyBytes      = []byte("inlineData")
	geminiInlineDataSnakeKeyBytes = []byte("inline_data")
	geminiFileDataKeyBytes        = []byte("fileData")
	geminiFileDataSnakeKeyBytes   = []byte("file_data")
	geminiUnicodeEscapeBytes      = []byte(`\u`)
)

// countGeminiImageOutputs 统计一段 Gemini 响应 JSON 里的图片 part。
// 同时识别 inlineData、fileData 及 SDK/中转使用的 snake_case 字段。
func countGeminiImageOutputs(payload []byte) int {
	if len(payload) == 0 {
		return 0
	}
	// 无图片字段且不含 \u 转义键时直接跳过整包 JSON 校验与扫描，避免纯文本 SSE chunk 重复解析。
	if !bytes.Contains(payload, geminiInlineDataKeyBytes) &&
		!bytes.Contains(payload, geminiInlineDataSnakeKeyBytes) &&
		!bytes.Contains(payload, geminiFileDataKeyBytes) &&
		!bytes.Contains(payload, geminiFileDataSnakeKeyBytes) &&
		!bytes.Contains(payload, geminiUnicodeEscapeBytes) {
		return 0
	}
	if !gjson.ValidBytes(payload) {
		return 0
	}
	count := 0
	gjson.GetBytes(payload, "candidates").ForEach(func(_, candidate gjson.Result) bool {
		candidate.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
			if geminiPartIsImage(part) {
				count++
			}
			return true
		})
		return true
	})
	return count
}

// geminiPartIsImage 单遍扫描 part 的顶层键，识别带有效图片 MIME 与非空字符串数据/URI 的
// inlineData/inline_data/fileData/file_data 字段；排除 thought=true 的思考过程预览图；同一个 part 最多计一次。
func geminiPartIsImage(part gjson.Result) bool {
	if !part.IsObject() || part.Get("thought").Bool() {
		return false
	}
	matched := false
	part.ForEach(func(key, value gjson.Result) bool {
		var isFile bool
		switch key.Str {
		case "inlineData", "inline_data":
			isFile = false
		case "fileData", "file_data":
			isFile = true
		default:
			return true
		}
		if geminiImagePayloadValid(value, isFile) {
			matched = true
			return false
		}
		return true
	})
	return matched
}

func geminiImagePayloadValid(value gjson.Result, isFile bool) bool {
	if !value.IsObject() {
		return false
	}
	var mimeCamel, mimeSnake string
	var hasMimeCamel, hasMimeSnake bool
	var dataCamel, dataSnake gjson.Result
	var hasDataCamel, hasDataSnake bool
	value.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "mimeType":
			if !hasMimeCamel {
				mimeCamel = v.String()
				hasMimeCamel = true
			}
		case "mime_type":
			if !hasMimeSnake {
				mimeSnake = v.String()
				hasMimeSnake = true
			}
		case "data":
			if !isFile && !hasDataCamel {
				dataCamel = v
				hasDataCamel = true
			}
		case "fileUri":
			if isFile && !hasDataCamel {
				dataCamel = v
				hasDataCamel = true
			}
		case "file_uri":
			if isFile && !hasDataSnake {
				dataSnake = v
				hasDataSnake = true
			}
		}
		return true
	})

	mimeType := mimeCamel
	if !hasMimeCamel {
		mimeType = mimeSnake
	}
	if !isGeminiInlineImageMIMEType(strings.ToLower(strings.TrimSpace(mimeType))) {
		return false
	}

	payload := dataCamel
	if !hasDataCamel {
		payload = dataSnake
	}
	return payload.Type == gjson.String && strings.TrimSpace(payload.Str) != ""
}
