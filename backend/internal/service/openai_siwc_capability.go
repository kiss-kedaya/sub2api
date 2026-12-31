package service

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tidwall/gjson"
)

// OpenAISIWCCapabilityMask is a zero-allocation bitmask of request capabilities
// that Codex / ChatGPT User Subscription Sharing (SIWC) upstreams may reject
// with subscription_sharing_unsupported_capability or codex_unsupported_capability.
type OpenAISIWCCapabilityMask uint32

const (
	// OpenAISIWCCapabilityUnsupportedInput covers non-standard Responses input
	// item types (such as agent_message or hosted-tool call history items) and
	// unknown non-audio/video content part types.
	OpenAISIWCCapabilityUnsupportedInput OpenAISIWCCapabilityMask = 1 << iota
	// OpenAISIWCCapabilityHostedTools covers tools outside the SIWC-supported
	// set (web_search, function, custom, namespace, programmatic_tool_calling).
	OpenAISIWCCapabilityHostedTools
	// OpenAISIWCCapabilityItemReference covers Responses input item_reference entries.
	OpenAISIWCCapabilityItemReference
	// OpenAISIWCCapabilityMaxToolCalls covers the max_tool_calls parameter
	// rejected by Codex OAuth upstreams.
	OpenAISIWCCapabilityMaxToolCalls
	// OpenAISIWCCapabilityMultimodal covers image and file multimodal content
	// parts (image_url, input_image, input_file, file, and Anthropic image/document).
	OpenAISIWCCapabilityMultimodal
	// OpenAISIWCCapabilityVideoRead covers the server-executed (or unspecified
	// execution) native Responses video_read tool, isolated from HostedTools and
	// VideoReadClient so code_interpreter/tool_search or client-side rejections
	// do not cross-contaminate server-side video_read routing.
	OpenAISIWCCapabilityVideoRead
	// OpenAISIWCCapabilityAudioVideo covers audio and video inputs (top-level
	// audio / non-text modalities, input_audio / audio_url / input_video /
	// video_url / input_video_reference, and audio/video media carried inside
	// file/image parts), isolated from UnsupportedInput so unrelated non-AV
	// successes (e.g. mcp_call / image_generation_call / agent_message) never
	// clear learned audio/video restrictions.
	OpenAISIWCCapabilityAudioVideo
	// OpenAISIWCCapabilityFiles covers the OpenAI /v1/files API so accounts whose
	// upstream rejects /v1/files (e.g. 404/405/501 or explicit unsupported error)
	// are skipped on subsequent file uploads without affecting text/responses traffic.
	OpenAISIWCCapabilityFiles
	// OpenAISIWCCapabilityNativeCompaction marks accounts whose upstream emits
	// non-portable synthetic compaction payloads (such as "s2c2." or "ocx1:") so
	// subsequent explicit compact requests prefer clean native accounts while
	// still failing open when every candidate in the group carries the bit.
	OpenAISIWCCapabilityNativeCompaction
	// OpenAISIWCCapabilityVideoReadClient covers the client-executed native
	// Responses video_read tool (execution:"client"), appended after existing
	// bits to preserve backward compatibility with Redis-stored bitmasks.
	OpenAISIWCCapabilityVideoReadClient
)

const (
	defaultOpenAISIWCCapabilityTTL        = time.Hour
	defaultOpenAISIWCCapabilityMaxEntries = 4096
	openAISIWCCapabilityRedisMissTTL      = 30 * time.Second
	openAISIWCCapabilityFailOpenLogWindow = 10 * time.Second
	openAISIWCCapabilityVetoReasonName    = "siwc_capability_unsupported"
	openAISIWCCapabilityRedisOpTimeout    = 500 * time.Millisecond
	openAIMultimodalPassivePersistMinGap  = 2 * time.Minute
	openAIMultimodalDefaultProbeCooldown  = 30 * time.Minute
	openAIVideoReadFastRejectWindow       = 10 * time.Minute
	openAIAudioVideoFastRejectWindow      = 10 * time.Minute
	openAIFilesFastRejectWindow           = 10 * time.Minute
)

// ErrOpenAIVideoReadUnsupported indicates every candidate account in the target
// group has recently confirmed it does not support the native Responses
// video_read tool, allowing the handler to return an immediate HTTP 400 instead
// of failing open into a slow upstream rejection loop.
var ErrOpenAIVideoReadUnsupported = errors.New("unsupported tool type: video_read")

// ErrOpenAIAudioVideoUnsupported indicates every configured active account in
// the target group has recently confirmed it does not support audio or video
// inputs, allowing the handler to return an immediate HTTP 400 JSON error
// instead of failing open into slow upstream rejection loops behind SSE
// keepalive headers (never falling back across groups).
var ErrOpenAIAudioVideoUnsupported = errors.New("audio or video input is not supported on this route")

// ErrOpenAIFilesUnsupported indicates every eligible configured active account
// in the target group has recently confirmed it does not support the OpenAI
// /v1/files API, allowing callers to fail fast (or fall back to local staging)
// instead of failing open and re-uploading large payloads to known rejecters.
var ErrOpenAIFilesUnsupported = errors.New("files API is not supported on this route")

// OpenAISIWCCapabilityRedisCache is an optional GatewayCache extension used to
// share auto-detected SIWC/Codex unsupported capability masks across replicas.
type OpenAISIWCCapabilityRedisCache interface {
	GetOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64) (uint32, bool, error)
	SetOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64, mask uint32, ttl time.Duration) error
	DeleteOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64) error
}

func (m OpenAISIWCCapabilityMask) String() string {
	if m == 0 {
		return "none"
	}
	parts := make([]string, 0, 10)
	if m&OpenAISIWCCapabilityUnsupportedInput != 0 {
		parts = append(parts, "unsupported_input")
	}
	if m&OpenAISIWCCapabilityHostedTools != 0 {
		parts = append(parts, "hosted_tools")
	}
	if m&OpenAISIWCCapabilityItemReference != 0 {
		parts = append(parts, "item_reference")
	}
	if m&OpenAISIWCCapabilityMaxToolCalls != 0 {
		parts = append(parts, "max_tool_calls")
	}
	if m&OpenAISIWCCapabilityMultimodal != 0 {
		parts = append(parts, "multimodal")
	}
	if m&OpenAISIWCCapabilityVideoRead != 0 {
		parts = append(parts, "video_read")
	}
	if m&OpenAISIWCCapabilityVideoReadClient != 0 {
		parts = append(parts, "video_read_client")
	}
	if m&OpenAISIWCCapabilityAudioVideo != 0 {
		parts = append(parts, "audio_video")
	}
	if m&OpenAISIWCCapabilityFiles != 0 {
		parts = append(parts, "files")
	}
	if m&OpenAISIWCCapabilityNativeCompaction != 0 {
		parts = append(parts, "native_compaction")
	}
	return strings.Join(parts, ",")
}

// ExtractOpenAISIWCRequiredCapabilities inspects an inbound OpenAI Responses or
// Chat Completions JSON request body and returns the bitmask of capabilities
// that SIWC/Codex-backed upstreams may reject. Standard text/image/file inputs
// and function/custom/web_search tools return 0.
func ExtractOpenAISIWCRequiredCapabilities(body []byte) OpenAISIWCCapabilityMask {
	if len(body) == 0 {
		return 0
	}
	if mask, ok := extractOpenAISIWCRequiredCapabilitiesFast(body); ok {
		return mask
	}
	return extractOpenAISIWCRequiredCapabilitiesGJSON(body)
}

func extractOpenAISIWCRequiredCapabilitiesFast(body []byte) (OpenAISIWCCapabilityMask, bool) {
	objStart, objEnd, ok := trimJSONObjectBounds(body)
	if !ok {
		return 0, false
	}

	var (
		mask             OpenAISIWCCapabilityMask
		seenMaxToolCalls bool
		seenAudio        bool
		seenModalities   bool
		seenTools        bool
		seenInput        bool
		seenMessages     bool
		walkErr          bool
	)

	walkOK := jsonForEachMemberSpanAllowEscapes(body, objStart, objEnd, func(key string, vs, ve, _, _ int) bool {
		switch key {
		case "max_tool_calls":
			if !seenMaxToolCalls {
				seenMaxToolCalls = true
				if !isJSONNullSpanBytes(body, vs, ve) {
					mask |= OpenAISIWCCapabilityMaxToolCalls
				}
			}
		case "audio":
			if !seenAudio {
				seenAudio = true
				if !isJSONNullSpanBytes(body, vs, ve) {
					mask |= OpenAISIWCCapabilityAudioVideo
				}
			}
		case "modalities":
			if !seenModalities {
				seenModalities = true
				if ve > vs && body[vs] == '[' {
					if !jsonForEachElementSpan(body, vs, ve, func(es, ee int) bool {
						if ee > es && body[es] == '"' {
							if mod := siwcLowerTrimJSONString(body, es, ee); mod != "" && mod != "text" {
								mask |= OpenAISIWCCapabilityAudioVideo
								return false
							}
						}
						return true
					}) {
						walkErr = true
						return false
					}
				}
			}
		case "tools":
			if !seenTools {
				seenTools = true
				if ve > vs && body[vs] == '[' {
					const allToolBits = OpenAISIWCCapabilityHostedTools | OpenAISIWCCapabilityVideoRead | OpenAISIWCCapabilityVideoReadClient
					if !jsonForEachElementSpan(body, vs, ve, func(es, ee int) bool {
						if mask&allToolBits == allToolBits {
							return false
						}
						if ee > es && body[es] == '{' {
							toolType, execution, toolOK := siwcExtractToolTypeAndExecution(body, es, ee)
							if !toolOK {
								walkErr = true
								return false
							}
							if toolType == "video_read" {
								if execution == "client" {
									mask |= OpenAISIWCCapabilityVideoReadClient
								} else {
									mask |= OpenAISIWCCapabilityVideoRead
								}
							} else if toolType != "" && !isOpenAISIWCSupportedToolType(toolType) {
								mask |= OpenAISIWCCapabilityHostedTools
							}
						}
						return mask&allToolBits != allToolBits
					}) {
						walkErr = true
						return false
					}
				}
			}
		case "input":
			if !seenInput {
				seenInput = true
				if ve > vs && body[vs] == '[' {
					const inputContentBits = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityMultimodal | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityVideoReadClient
					const allInputBits = inputContentBits | OpenAISIWCCapabilityItemReference | OpenAISIWCCapabilityNativeCompaction
					if !jsonForEachElementSpan(body, vs, ve, func(es, ee int) bool {
						if mask&allInputBits == allInputBits {
							return false
						}
						if ee <= es || body[es] != '{' {
							return true
						}
						var typeSpan, executionSpan, contentSpan, outputSpan jsonSpan
						var hasType, hasExecution, hasContent, hasOutput bool
						if !jsonForEachMemberSpanAllowEscapes(body, es, ee, func(ik string, ivs, ive, _, _ int) bool {
							switch ik {
							case "type":
								if !hasType {
									hasType = true
									typeSpan = jsonSpan{start: ivs, end: ive}
								}
							case "execution":
								if !hasExecution {
									hasExecution = true
									executionSpan = jsonSpan{start: ivs, end: ive}
								}
							case "content":
								if !hasContent {
									hasContent = true
									contentSpan = jsonSpan{start: ivs, end: ive}
								}
							case "output":
								if !hasOutput {
									hasOutput = true
									outputSpan = jsonSpan{start: ivs, end: ive}
								}
							}
							return !hasType || !hasExecution || !hasContent || !hasOutput
						}) {
							walkErr = true
							return false
						}
						if hasType && typeSpan.valid() {
							itemType := siwcLowerTrimJSONValue(body, typeSpan.start, typeSpan.end)
							switch {
							case itemType == "item_reference":
								mask |= OpenAISIWCCapabilityItemReference
							case itemType == "compaction_trigger":
								mask |= OpenAISIWCCapabilityNativeCompaction
							case itemType == "input_video_reference" && hasExecution && executionSpan.valid() &&
								siwcLowerTrimJSONValue(body, executionSpan.start, executionSpan.end) == "client":
								mask |= OpenAISIWCCapabilityVideoReadClient
							case isOpenAIAudioOrVideoContentPartType(itemType):
								mask |= OpenAISIWCCapabilityAudioVideo
							case itemType != "" && !isOpenAISIWCSupportedInputItemType(itemType):
								mask |= OpenAISIWCCapabilityUnsupportedInput
							}
						}
						if mask&inputContentBits != inputContentBits && hasContent && contentSpan.valid() {
							subMask, subOK := openAIContentValueCapabilityMaskSpan(body, contentSpan.start, contentSpan.end, 0)
							if !subOK {
								walkErr = true
								return false
							}
							mask |= subMask
						}
						if mask&inputContentBits != inputContentBits && hasOutput && outputSpan.valid() {
							subMask, subOK := openAIContentValueCapabilityMaskSpan(body, outputSpan.start, outputSpan.end, 0)
							if !subOK {
								walkErr = true
								return false
							}
							mask |= subMask
						}
						return mask&allInputBits != allInputBits
					}) {
						walkErr = true
						return false
					}
				}
			}
		case "messages":
			if !seenMessages {
				seenMessages = true
				const msgContentBits = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityMultimodal | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityVideoReadClient
				if mask&msgContentBits != msgContentBits && ve > vs && body[vs] == '[' {
					if !jsonForEachElementSpan(body, vs, ve, func(es, ee int) bool {
						if mask&msgContentBits == msgContentBits {
							return false
						}
						if ee <= es || body[es] != '{' {
							return true
						}
						var contentSpan jsonSpan
						var hasContent bool
						if !jsonForEachMemberSpanAllowEscapes(body, es, ee, func(mk string, mvs, mve, _, _ int) bool {
							if mk == "content" {
								hasContent = true
								contentSpan = jsonSpan{start: mvs, end: mve}
								return false
							}
							return true
						}) {
							walkErr = true
							return false
						}
						if hasContent && contentSpan.valid() {
							subMask, subOK := openAIContentValueCapabilityMaskSpan(body, contentSpan.start, contentSpan.end, 0)
							if !subOK {
								walkErr = true
								return false
							}
							mask |= subMask
						}
						return mask&msgContentBits != msgContentBits
					}) {
						walkErr = true
						return false
					}
				}
			}
		}
		return !walkErr
	})
	if !walkOK || walkErr {
		return 0, false
	}
	return mask, true
}

func isJSONNullSpanBytes(body []byte, start, end int) bool {
	return end <= start || (end-start == 4 && string(body[start:end]) == "null")
}

func siwcLowerTrimJSONString(body []byte, start, end int) string {
	if end-start < 2 || body[start] != '"' || body[end-1] != '"' {
		return ""
	}
	inner := body[start+1 : end-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		l, r := 0, len(inner)
		for l < r && isFastASCIISpace(inner[l]) {
			l++
		}
		for r > l && isFastASCIISpace(inner[r-1]) {
			r--
		}
		trimmed := inner[l:r]
		if len(trimmed) == 0 {
			return ""
		}
		needsLower := false
		for i := 0; i < len(trimmed); i++ {
			c := trimmed[i]
			if (c >= 'A' && c <= 'Z') || c >= 0x80 {
				needsLower = true
				break
			}
		}
		if !needsLower {
			return jsonView(trimmed)
		}
		return strings.ToLower(strings.TrimSpace(jsonView(trimmed)))
	}
	return strings.ToLower(strings.TrimSpace(gjson.Parse(jsonView(body[start:end])).String()))
}

func siwcLowerTrimJSONValue(body []byte, start, end int) string {
	if end <= start || isJSONNullSpanBytes(body, start, end) {
		return ""
	}
	if body[start] == '"' {
		return siwcLowerTrimJSONString(body, start, end)
	}
	return strings.ToLower(strings.TrimSpace(gjson.Parse(jsonView(body[start:end])).String()))
}

func siwcExtractToolTypeAndExecution(body []byte, objStart, objEnd int) (string, string, bool) {
	var toolType, execution string
	var seenType, seenExecution bool
	ok := jsonForEachMemberSpanAllowEscapes(body, objStart, objEnd, func(k string, vs, ve, _, _ int) bool {
		switch k {
		case "type":
			if !seenType {
				seenType = true
				if ve > vs {
					toolType = siwcLowerTrimJSONValue(body, vs, ve)
				}
			}
		case "execution":
			if !seenExecution {
				seenExecution = true
				if ve > vs {
					execution = siwcLowerTrimJSONValue(body, vs, ve)
				}
			}
		}
		if seenType && toolType != "video_read" {
			return false
		}
		return !seenType || !seenExecution
	})
	return toolType, execution, ok
}

func openAIContentValueCapabilityMaskSpan(body []byte, start, end, depth int) (OpenAISIWCCapabilityMask, bool) {
	if depth >= maxOpenAISIWCContentNestingDepth || end <= start {
		return 0, true
	}
	switch body[start] {
	case '[':
		var mask OpenAISIWCCapabilityMask
		const allParts = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityMultimodal | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityVideoReadClient
		walkErr := false
		ok := jsonForEachElementSpan(body, start, end, func(es, ee int) bool {
			if mask&allParts == allParts {
				return false
			}
			if ee <= es || body[es] != '{' {
				return true
			}
			subMask, subOK := openAIContentObjectCapabilityMaskSpan(body, es, ee, depth)
			if !subOK {
				walkErr = true
				return false
			}
			mask |= subMask
			return mask&allParts != allParts
		})
		if !ok || walkErr {
			return 0, false
		}
		return mask, true
	case '{':
		return openAIContentObjectCapabilityMaskSpan(body, start, end, depth)
	default:
		return 0, true
	}
}

func openAIContentObjectCapabilityMaskSpan(body []byte, objStart, objEnd, depth int) (OpenAISIWCCapabilityMask, bool) {
	var typeSpan, executionSpan, contentSpan jsonSpan
	var hasType, hasExecution, hasContent bool
	if !jsonForEachMemberSpanAllowEscapes(body, objStart, objEnd, func(k string, vs, ve, _, _ int) bool {
		switch k {
		case "type":
			if !hasType {
				hasType = true
				typeSpan = jsonSpan{start: vs, end: ve}
			}
		case "execution":
			if !hasExecution {
				hasExecution = true
				executionSpan = jsonSpan{start: vs, end: ve}
			}
		case "content":
			if !hasContent {
				hasContent = true
				contentSpan = jsonSpan{start: vs, end: ve}
			}
		}
		return !hasType || !hasExecution || !hasContent
	}) {
		return 0, false
	}

	var mask OpenAISIWCCapabilityMask
	if hasType && typeSpan.valid() {
		partType := siwcLowerTrimJSONValue(body, typeSpan.start, typeSpan.end)
		if partType != "" {
			if partType == "input_video_reference" && hasExecution && executionSpan.valid() &&
				siwcLowerTrimJSONValue(body, executionSpan.start, executionSpan.end) == "client" {
				mask |= OpenAISIWCCapabilityVideoReadClient
			} else if isOpenAIAudioOrVideoContentPartType(partType) {
				mask |= OpenAISIWCCapabilityAudioVideo
			} else if isOpenAIMultimodalContentPartType(partType) {
				if isOpenAIAudioOrVideoContentPart(gjson.Parse(jsonView(body[objStart:objEnd]))) {
					mask |= OpenAISIWCCapabilityAudioVideo
				} else {
					mask |= OpenAISIWCCapabilityMultimodal
				}
			} else if !isOpenAISIWCSupportedContentPartType(partType) {
				if isOpenAIAudioOrVideoContentPart(gjson.Parse(jsonView(body[objStart:objEnd]))) {
					mask |= OpenAISIWCCapabilityAudioVideo
				} else {
					mask |= OpenAISIWCCapabilityUnsupportedInput
				}
			}
		}
	}
	const allParts = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityMultimodal | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityVideoReadClient
	if mask&allParts != allParts && hasContent && contentSpan.valid() {
		subMask, subOK := openAIContentValueCapabilityMaskSpan(body, contentSpan.start, contentSpan.end, depth+1)
		if !subOK {
			return 0, false
		}
		mask |= subMask
	}
	return mask, true
}

func extractOpenAISIWCRequiredCapabilitiesGJSON(body []byte) OpenAISIWCCapabilityMask {
	// Use a read-only zero-copy view so gjson.Get never copies multi-MB
	// multimodal payloads out of body; only the uint32 bitmask escapes.
	bodyView := jsonView(body)
	var mask OpenAISIWCCapabilityMask

	if bytes.Contains(body, []byte(`"max_tool_calls"`)) {
		if v := gjson.Get(bodyView, "max_tool_calls"); v.Exists() && v.Type != gjson.Null {
			mask |= OpenAISIWCCapabilityMaxToolCalls
		}
	}

	if bytes.Contains(body, []byte(`"audio"`)) {
		if audio := gjson.Get(bodyView, "audio"); audio.Exists() && audio.Type != gjson.Null {
			mask |= OpenAISIWCCapabilityAudioVideo
		}
	}

	if bytes.Contains(body, []byte(`"modalities"`)) {
		if modalities := gjson.Get(bodyView, "modalities"); modalities.IsArray() {
			modalities.ForEach(func(_, item gjson.Result) bool {
				if item.Type == gjson.String {
					mod := strings.ToLower(strings.TrimSpace(item.Str))
					if mod != "" && mod != "text" {
						mask |= OpenAISIWCCapabilityAudioVideo
						return false
					}
				}
				return true
			})
		}
	}

	if bytes.Contains(body, []byte(`"tools"`)) {
		if tools := gjson.Get(bodyView, "tools"); tools.IsArray() {
			const allToolBits = OpenAISIWCCapabilityHostedTools | OpenAISIWCCapabilityVideoRead | OpenAISIWCCapabilityVideoReadClient
			tools.ForEach(func(_, tool gjson.Result) bool {
				toolType := strings.ToLower(strings.TrimSpace(tool.Get("type").String()))
				if toolType == "video_read" {
					execution := strings.ToLower(strings.TrimSpace(tool.Get("execution").String()))
					if execution == "client" {
						mask |= OpenAISIWCCapabilityVideoReadClient
					} else {
						mask |= OpenAISIWCCapabilityVideoRead
					}
				} else if toolType != "" && !isOpenAISIWCSupportedToolType(toolType) {
					mask |= OpenAISIWCCapabilityHostedTools
				}
				return mask&allToolBits != allToolBits
			})
		}
	}

	if bytes.Contains(body, []byte(`"input"`)) && bytes.Contains(body, []byte(`"type"`)) {
		if input := gjson.Get(bodyView, "input"); input.IsArray() {
			input.ForEach(func(_, item gjson.Result) bool {
				itemType := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
				switch {
				case itemType == "item_reference":
					mask |= OpenAISIWCCapabilityItemReference
				case itemType == "compaction_trigger":
					mask |= OpenAISIWCCapabilityNativeCompaction
				case itemType == "input_video_reference" && strings.EqualFold(strings.TrimSpace(item.Get("execution").String()), "client"):
					mask |= OpenAISIWCCapabilityVideoReadClient
				case isOpenAIAudioOrVideoContentPartType(itemType):
					mask |= OpenAISIWCCapabilityAudioVideo
				case itemType != "" && !isOpenAISIWCSupportedInputItemType(itemType):
					mask |= OpenAISIWCCapabilityUnsupportedInput
				}
				const inputContentBits = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityMultimodal | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityVideoReadClient
				if mask&inputContentBits != inputContentBits {
					if content := item.Get("content"); content.Exists() {
						mask |= openAIContentValueCapabilityMask(content, 0)
					}
				}
				if mask&inputContentBits != inputContentBits {
					if output := item.Get("output"); output.Exists() {
						mask |= openAIContentValueCapabilityMask(output, 0)
					}
				}
				const allInputBits = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityItemReference | OpenAISIWCCapabilityMultimodal | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityNativeCompaction | OpenAISIWCCapabilityVideoReadClient
				return mask&allInputBits != allInputBits
			})
		}
	}

	const msgContentBits = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityMultimodal | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityVideoReadClient
	if mask&msgContentBits != msgContentBits && bytes.Contains(body, []byte(`"messages"`)) && bytes.Contains(body, []byte(`"type"`)) {
		if messages := gjson.Get(bodyView, "messages"); messages.IsArray() {
			messages.ForEach(func(_, msg gjson.Result) bool {
				if content := msg.Get("content"); content.Exists() {
					mask |= openAIContentValueCapabilityMask(content, 0)
				}
				return mask&msgContentBits != msgContentBits
			})
		}
	}

	return mask
}

// ExtractAnthropicOpenAIMultimodalCapabilities inspects an inbound Anthropic
// /v1/messages JSON body routed to an OpenAI-platform group and detects image
// or document content blocks without misclassifying Anthropic-specific blocks
// (such as tool_use, tool_result, or thinking).
func ExtractAnthropicOpenAIMultimodalCapabilities(body []byte) OpenAISIWCCapabilityMask {
	if len(body) == 0 || !bytes.Contains(body, []byte(`"messages"`)) {
		return 0
	}
	if !bytes.Contains(body, []byte(`"image"`)) && !bytes.Contains(body, []byte(`"document"`)) {
		return 0
	}
	var mask OpenAISIWCCapabilityMask
	messages := gjson.Get(jsonView(body), "messages")
	if !messages.IsArray() {
		return 0
	}
	var inspectBlocks func(arr gjson.Result, depth int)
	inspectBlocks = func(arr gjson.Result, depth int) {
		if depth >= maxOpenAISIWCContentNestingDepth {
			return
		}
		arr.ForEach(func(_, block gjson.Result) bool {
			blockType := strings.ToLower(strings.TrimSpace(block.Get("type").String()))
			switch blockType {
			case "image", "document", "image_url", "input_image", "input_file", "file":
				mask |= OpenAISIWCCapabilityMultimodal
				return false
			case "tool_result":
				if nested := block.Get("content"); nested.IsArray() {
					inspectBlocks(nested, depth+1)
				}
			}
			return mask&OpenAISIWCCapabilityMultimodal == 0
		})
	}
	messages.ForEach(func(_, msg gjson.Result) bool {
		if content := msg.Get("content"); content.IsArray() {
			inspectBlocks(content, 0)
		}
		return mask&OpenAISIWCCapabilityMultimodal == 0
	})
	return mask
}

// WithOpenAIMultimodalCapabilitiesFromAnthropicBody attaches multimodal
// capability requirements extracted from an Anthropic /v1/messages body to ctx.
func WithOpenAIMultimodalCapabilitiesFromAnthropicBody(ctx context.Context, body []byte) context.Context {
	mask := ExtractAnthropicOpenAIMultimodalCapabilities(body)
	if mask == 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	existing := openAISIWCRequiredCapabilitiesFromContext(ctx)
	return context.WithValue(ctx, openAISIWCRequiredCapabilitiesCtxKey{}, existing|mask)
}

func isOpenAISIWCSupportedToolType(lowerType string) bool {
	switch lowerType {
	case "function",
		"custom",
		"web_search",
		"web_search_preview",
		"web_search_preview_2025_03_11",
		"namespace",
		"programmatic_tool_calling",
		"apply_patch":
		return true
	default:
		return false
	}
}

func isOpenAISIWCSupportedInputItemType(lowerType string) bool {
	switch lowerType {
	case "message",
		"function_call",
		"function_call_output",
		"custom_tool_call",
		"custom_tool_call_output",
		"local_shell_call",
		"local_shell_call_output",
		"shell_call",
		"shell_call_output",
		"apply_patch_call",
		"apply_patch_call_output",
		"video_metadata_call",
		"video_metadata_call_output",
		"video_read_call",
		"video_read_call_output",
		"reasoning",
		"web_search_call",
		"compaction",
		"compaction_summary":
		return true
	default:
		return false
	}
}

func isOpenAIMultimodalContentPartType(lowerType string) bool {
	switch lowerType {
	case "image_url", "input_image", "input_file", "file":
		return true
	default:
		return false
	}
}

func isOpenAISIWCSupportedContentPartType(lowerType string) bool {
	switch lowerType {
	case "",
		"text",
		"input_text",
		"output_text",
		"refusal",
		"image_url",
		"input_image",
		"input_file",
		"file",
		"summary_text",
		"reasoning_text":
		return true
	default:
		return false
	}
}

const (
	maxOpenAISIWCContentNestingDepth    = 8
	maxOpenAIAudioVideoExtensionScanLen = 8192
	maxOpenAIMediaTypeScanLen           = 256
	openAIDataURIPrefixScanLen          = 32
)

func openAIContentValueCapabilityMask(val gjson.Result, depth int) OpenAISIWCCapabilityMask {
	if depth >= maxOpenAISIWCContentNestingDepth {
		return 0
	}
	if val.IsArray() {
		return openAIContentArrayCapabilityMask(val, depth)
	}
	if !val.IsObject() {
		return 0
	}
	var mask OpenAISIWCCapabilityMask
	if partType := strings.ToLower(strings.TrimSpace(val.Get("type").String())); partType != "" {
		mask |= openAIContentPartCapabilityMask(partType, val)
	}
	if nested := val.Get("content"); nested.Exists() {
		mask |= openAIContentValueCapabilityMask(nested, depth+1)
	}
	return mask
}

func isOpenAIAudioOrVideoContentPartType(lowerType string) bool {
	switch lowerType {
	case "input_audio", "audio_url", "input_video", "video_url", "input_video_reference":
		return true
	default:
		return false
	}
}

func openAIContentPartCapabilityMask(partType string, part gjson.Result) OpenAISIWCCapabilityMask {
	if partType == "input_video_reference" && strings.EqualFold(strings.TrimSpace(part.Get("execution").String()), "client") {
		return OpenAISIWCCapabilityVideoReadClient
	}
	if isOpenAIAudioOrVideoContentPartType(partType) {
		return OpenAISIWCCapabilityAudioVideo
	}
	if isOpenAIMultimodalContentPartType(partType) {
		if isOpenAIAudioOrVideoContentPart(part) {
			return OpenAISIWCCapabilityAudioVideo
		}
		return OpenAISIWCCapabilityMultimodal
	}
	if !isOpenAISIWCSupportedContentPartType(partType) {
		if isOpenAIAudioOrVideoContentPart(part) {
			return OpenAISIWCCapabilityAudioVideo
		}
		return OpenAISIWCCapabilityUnsupportedInput
	}
	return 0
}

func openAIGJSONStringRawInner(res gjson.Result) (string, bool) {
	if res.Type != gjson.String {
		return "", false
	}
	raw := res.Raw
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		return raw[1 : len(raw)-1], true
	}
	return raw, true
}

func hasCaseInsensitivePrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func hasCaseInsensitiveSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

func openAIDataURIAudioOrVideoPrefix(inner string) (isDataURI bool, isAudioVideo bool) {
	trimmed := strings.TrimLeft(inner, " \t\r\n")
	if len(trimmed) > openAIDataURIPrefixScanLen {
		trimmed = trimmed[:openAIDataURIPrefixScanLen]
	}
	if !hasCaseInsensitivePrefix(trimmed, "data:") {
		return false, false
	}
	rest := trimmed[len("data:"):]
	if hasCaseInsensitivePrefix(rest, "audio/") ||
		hasCaseInsensitivePrefix(rest, `audio\/`) ||
		hasCaseInsensitivePrefix(rest, "video/") ||
		hasCaseInsensitivePrefix(rest, `video\/`) {
		return true, true
	}
	return true, false
}

func isOpenAIAudioOrVideoContentPart(part gjson.Result) bool {
	for _, path := range []string{
		"file_data", "file_url", "url", "image_url", "image_url.url",
		"audio_url", "audio_url.url", "video_url", "video_url.url",
		"file.file_data", "file.file_url", "file.url",
	} {
		res := part.Get(path)
		inner, ok := openAIGJSONStringRawInner(res)
		if !ok || len(inner) == 0 {
			continue
		}
		if isData, isAV := openAIDataURIAudioOrVideoPrefix(inner); isData {
			if isAV {
				return true
			}
			continue
		}
		if len(inner) <= maxOpenAIAudioVideoExtensionScanLen {
			if hasOpenAIAudioOrVideoExtension(strings.TrimSpace(res.String())) {
				return true
			}
		}
	}
	for _, path := range []string{"mime_type", "media_type", "file.mime_type", "file.media_type"} {
		res := part.Get(path)
		inner, ok := openAIGJSONStringRawInner(res)
		if !ok || len(inner) == 0 || len(inner) > maxOpenAIMediaTypeScanLen {
			continue
		}
		trimmed := strings.TrimSpace(res.String())
		if hasCaseInsensitivePrefix(trimmed, "audio/") || hasCaseInsensitivePrefix(trimmed, "video/") {
			return true
		}
	}
	for _, path := range []string{"filename", "file.filename"} {
		res := part.Get(path)
		inner, ok := openAIGJSONStringRawInner(res)
		if !ok || len(inner) == 0 || len(inner) > maxOpenAIAudioVideoExtensionScanLen {
			continue
		}
		if hasOpenAIAudioOrVideoExtension(strings.TrimSpace(res.String())) {
			return true
		}
	}
	return false
}

func hasOpenAIAudioOrVideoExtension(raw string) bool {
	if raw == "" || hasCaseInsensitivePrefix(raw, "data:") {
		return false
	}
	if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
		raw = raw[:idx]
	}
	for _, ext := range []string{
		".mp3", ".wav", ".ogg", ".oga", ".opus", ".m4a", ".aac", ".flac", ".pcm",
		".mp4", ".mov", ".avi", ".mkv", ".webm", ".m4v",
	} {
		if hasCaseInsensitiveSuffix(raw, ext) {
			return true
		}
	}
	return false
}

func openAIContentArrayCapabilityMask(content gjson.Result, depth int) OpenAISIWCCapabilityMask {
	if depth >= maxOpenAISIWCContentNestingDepth {
		return 0
	}
	var mask OpenAISIWCCapabilityMask
	const allParts = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityMultimodal | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityVideoReadClient
	content.ForEach(func(_, part gjson.Result) bool {
		partType := strings.ToLower(strings.TrimSpace(part.Get("type").String()))
		mask |= openAIContentPartCapabilityMask(partType, part)
		if mask&allParts != allParts {
			if nested := part.Get("content"); nested.Exists() {
				mask |= openAIContentValueCapabilityMask(nested, depth+1)
			}
		}
		return mask&allParts != allParts
	})
	return mask
}

// isOpenAIUnsupportedMultimodalInputError reports whether an OpenAI upstream
// HTTP 400/422 JSON error explicitly states that the upstream/model does not
// support multimodal (image/file/vision) input. Client-side bad image payloads
// (corrupt/invalid format/URL/size) and policy refusals are explicitly excluded.
func isOpenAIUnsupportedMultimodalInputError(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	if len(body) == 0 || !validJSON(body) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(openAISIWCFirstJSONString(body, "error.code", "response.error.code", "detail.code", "code")))
	switch code {
	case "multimodal_not_supported",
		"image_input_not_supported",
		"vision_not_supported",
		"file_input_not_supported":
		return true
	case "invalid_image_format",
		"invalid_image_url",
		"invalid_image",
		"content_policy_violation",
		"context_length_exceeded":
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(openAISIWCFirstJSONString(body, "error.message", "response.error.message", "detail.message", "message")))
	if msg == "" {
		return false
	}
	// Exclude client-side bad image / download / size / format errors.
	for _, clientErr := range []string{
		"invalid image",
		"invalid_image",
		"corrupt",
		"decode",
		"could not download",
		"failed to download",
		"downloading image",
		"image too large",
		"file too large",
		"exceeds maximum",
		"unsupported image format",
		"supported image formats",
		"mime type",
		"base64",
	} {
		if strings.Contains(msg, clientErr) {
			return false
		}
	}
	for _, phrase := range []string{
		"does not support image",
		"do not support image",
		"does not support images",
		"do not support images",
		"does not support image_url",
		"does not support input_image",
		"image input is not supported",
		"image input not supported",
		"images are not supported",
		"image_url is not supported",
		"input_image is not supported",
		"image content is not supported",
		"does not support multimodal",
		"do not support multimodal",
		"multimodal input is not supported",
		"multimodal is not supported",
		"multimodal not supported",
		"does not support vision",
		"vision is not supported",
		"vision not supported",
		"not a vision model",
		"model is not multimodal",
		"does not support file input",
		"file input is not supported",
		"input_file is not supported",
		"only supports text input",
		"only support text input",
		"supports only text",
		"不支持多模态",
		"不支持图片输入",
		"不支持图像输入",
		"不支持文件输入",
		"不支持视觉输入",
		"仅支持纯文本",
	} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}

// IsOpenAIUnsupportedMultimodalInputError reports whether an OpenAI upstream
// 400/422 response explicitly indicates lack of multimodal (image/file) support.
func IsOpenAIUnsupportedMultimodalInputError(statusCode int, body []byte) bool {
	return isOpenAIUnsupportedMultimodalInputError(statusCode, body)
}

func isOpenAICapabilityMismatchUpstreamError(statusCode int, body []byte) bool {
	return isOpenAISubscriptionSharingUnsupportedCapabilityError(statusCode, body) ||
		isOpenAIUnsupportedMultimodalInputError(statusCode, body) ||
		isOpenAIUnsupportedAudioInputError(statusCode, body)
}

func isOpenAICapabilityMismatchUpstreamErrorForContext(ctx context.Context, statusCode int, body []byte) bool {
	return isOpenAICapabilityMismatchUpstreamError(statusCode, body) ||
		isOpenAIUnsupportedVideoReadToolErrorForContext(ctx, statusCode, body)
}

func inferredOpenAIVideoReadCapabilityBits(reqMask OpenAISIWCCapabilityMask) OpenAISIWCCapabilityMask {
	if bits := reqMask & (OpenAISIWCCapabilityVideoRead | OpenAISIWCCapabilityVideoReadClient); bits != 0 {
		return bits
	}
	return OpenAISIWCCapabilityVideoRead
}

func inferOpenAISIWCUnsupportedCapabilities(reqMask OpenAISIWCCapabilityMask, responseBody []byte) OpenAISIWCCapabilityMask {
	msg := strings.ToLower(ExtractOpenAISIWCUpstreamErrorMessage(responseBody))
	param := strings.ToLower(openAISIWCFirstJSONString(responseBody, "error.param", "response.error.param", "detail.param", "param"))

	// Pure multimodal rejection (image/file/vision unsupported) marks Multimodal
	// without falsely tainting unrelated capabilities.
	if isOpenAIUnsupportedMultimodalInputError(http.StatusBadRequest, responseBody) {
		return OpenAISIWCCapabilityMultimodal
	}

	// Pure video_read tool rejection (without an explicit SIWC/Codex error code)
	// marks only the requested video_read execution mode bit (server vs client)
	// so server rejections never poison client-side video_read, and neither
	// blocks other hosted tools or multimodal inputs on the same upstream.
	if (isOpenAIUnsupportedVideoReadToolError(http.StatusBadRequest, responseBody) ||
		(reqMask&(OpenAISIWCCapabilityVideoRead|OpenAISIWCCapabilityVideoReadClient) != 0 &&
			reqMask&OpenAISIWCCapabilityHostedTools == 0 &&
			isOpenAIGenericUnsupportedToolTypeError(http.StatusBadRequest, responseBody))) &&
		!openAIStructuredUpstreamErrorCodeMatches(responseBody, "subscription_sharing_unsupported_capability") &&
		!openAIStructuredUpstreamErrorCodeMatches(responseBody, "codex_unsupported_capability") {
		return inferredOpenAIVideoReadCapabilityBits(reqMask)
	}

	// An upstream relay that rejects client-execution video_read because it only
	// accepts hosted server-mode requests marks VideoReadClient ONLY when the
	// request actually carried execution:"client" (never server-mode requests).
	if reqMask&OpenAISIWCCapabilityVideoReadClient != 0 &&
		IsOpenAIClientVideoReadServerOnlyError(http.StatusBadRequest, responseBody) {
		return OpenAISIWCCapabilityVideoReadClient
	}

	// Pure audio input rejection (without an explicit SIWC/Codex error code)
	// marks AudioVideo only so future audio/video requests skip this account
	// without tainting image/file Multimodal, VideoRead, HostedTools, or text.
	if isOpenAIUnsupportedAudioInputError(http.StatusBadRequest, responseBody) &&
		!openAIStructuredUpstreamErrorCodeMatches(responseBody, "subscription_sharing_unsupported_capability") &&
		!openAIStructuredUpstreamErrorCodeMatches(responseBody, "codex_unsupported_capability") {
		return OpenAISIWCCapabilityAudioVideo
	}

	// Exclude NativeCompaction: synthetic compaction is detected strictly from
	// compaction response payloads, never inferred from unrelated SIWC rejections.
	mask := reqMask &^ OpenAISIWCCapabilityNativeCompaction
	explicitNonMultimodal := false

	if strings.Contains(msg, "item_reference") {
		mask |= OpenAISIWCCapabilityItemReference
		explicitNonMultimodal = true
	}
	if strings.Contains(msg, "max_tool_calls") || param == "max_tool_calls" {
		mask |= OpenAISIWCCapabilityMaxToolCalls
		explicitNonMultimodal = true
	}
	isVideoReadOnlyMsg := strings.Contains(msg, "video_read") &&
		reqMask&OpenAISIWCCapabilityHostedTools == 0 &&
		!strings.Contains(msg, "hosted tool") &&
		!strings.Contains(msg, "tool_search") &&
		!strings.Contains(msg, "supports only 'web_search'")
	if !isVideoReadOnlyMsg && (param == "tools" ||
		strings.Contains(msg, "hosted tool") ||
		strings.Contains(msg, "tool_search") ||
		strings.Contains(msg, "unsupported tool type") ||
		strings.Contains(msg, "supports only 'web_search'") ||
		(strings.Contains(msg, "tool '") && strings.Contains(msg, "not supported"))) {
		mask |= OpenAISIWCCapabilityHostedTools
		explicitNonMultimodal = true
	}
	if strings.Contains(msg, "video_read") {
		mask |= inferredOpenAIVideoReadCapabilityBits(reqMask)
		explicitNonMultimodal = true
	}
	if strings.Contains(msg, "input_audio") ||
		strings.Contains(msg, "audio input") ||
		strings.Contains(msg, "audio_url") ||
		strings.Contains(msg, "input_video") ||
		strings.Contains(msg, "video_url") ||
		strings.Contains(msg, "input_video_reference") ||
		strings.Contains(msg, "音频") ||
		strings.Contains(msg, "视频") {
		mask |= OpenAISIWCCapabilityAudioVideo
		explicitNonMultimodal = true
	}
	if strings.Contains(msg, "compaction_trigger") {
		mask |= OpenAISIWCCapabilityNativeCompaction
		explicitNonMultimodal = true
	}
	if strings.Contains(msg, "agent_message") ||
		strings.Contains(msg, "智能体任务") ||
		strings.Contains(msg, "configuration_update") {
		mask |= OpenAISIWCCapabilityUnsupportedInput
		explicitNonMultimodal = true
	}

	// "supports text, image, and file input" explicitly confirms text, image,
	// and file ARE supported; attribute audio/video requests to AudioVideo and
	// non-AV/unknown requests to UnsupportedInput, and never poison Multimodal
	// (or persisted openai_multimodal_supported=false).
	if strings.Contains(msg, "supports text, image, and file input") {
		if reqMask&OpenAISIWCCapabilityAudioVideo != 0 {
			mask |= OpenAISIWCCapabilityAudioVideo
			if reqMask&OpenAISIWCCapabilityUnsupportedInput != 0 {
				mask |= OpenAISIWCCapabilityUnsupportedInput
			}
		} else {
			mask |= OpenAISIWCCapabilityUnsupportedInput
		}
		explicitNonMultimodal = true
	}

	if strings.Contains(msg, "unsupported content") {
		if mask&OpenAISIWCCapabilityAudioVideo == 0 || reqMask&OpenAISIWCCapabilityUnsupportedInput != 0 {
			if explicitNonMultimodal || reqMask&OpenAISIWCCapabilityMultimodal == 0 || reqMask&OpenAISIWCCapabilityUnsupportedInput != 0 {
				mask |= OpenAISIWCCapabilityUnsupportedInput
			}
		}
	}

	// Never poison Multimodal (and persisted openai_multimodal_supported=false)
	// when a codex/SIWC rejection explicitly cites audio/video/agent_message/
	// tool_search/video_read/configuration_update/item_reference/max_tool_calls or
	// when the request carried any non-multimodal SIWC capability alongside an image.
	const nonMultimodalBits = OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityHostedTools | OpenAISIWCCapabilityItemReference | OpenAISIWCCapabilityMaxToolCalls | OpenAISIWCCapabilityVideoRead | OpenAISIWCCapabilityVideoReadClient | OpenAISIWCCapabilityAudioVideo | OpenAISIWCCapabilityFiles | OpenAISIWCCapabilityNativeCompaction
	if explicitNonMultimodal || mask&nonMultimodalBits != 0 {
		mask &^= OpenAISIWCCapabilityMultimodal
	}
	return mask
}

// isExplicitRouteWideAudioVideoRejection reports whether an upstream error
// carries explicit route-wide (Codex/SIWC channel-level) evidence that audio or
// video input is unsupported across the account, rather than a conservative
// request-mask inheritance (e.g. a tool_search rejection on a request that also
// carried audio) or a model-specific "this model does not support audio" error.
func isExplicitRouteWideAudioVideoRejection(reqMask OpenAISIWCCapabilityMask, responseBody []byte) bool {
	if !openAIStructuredUpstreamErrorCodeMatches(responseBody, "codex_unsupported_capability") &&
		!openAIStructuredUpstreamErrorCodeMatches(responseBody, "subscription_sharing_unsupported_capability") {
		return false
	}
	msg := strings.ToLower(ExtractOpenAISIWCUpstreamErrorMessage(responseBody))
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "input_audio") ||
		strings.Contains(msg, "audio input") ||
		strings.Contains(msg, "audio_url") ||
		strings.Contains(msg, "input_video") ||
		strings.Contains(msg, "video_url") ||
		strings.Contains(msg, "input_video_reference") ||
		strings.Contains(msg, "音频") ||
		strings.Contains(msg, "视频") {
		return true
	}
	return strings.Contains(msg, "supports text, image, and file input") &&
		reqMask&OpenAISIWCCapabilityAudioVideo != 0 &&
		reqMask&OpenAISIWCCapabilityUnsupportedInput == 0
}

// isExplicitAudioRejectionEvidence reports whether an upstream rejection carries
// genuine audio/video rejection evidence (either a model/route unsupported-audio
// error or an explicit route-wide SIWC/Codex audio/video rejection), as opposed
// to conservatively inheriting OpenAISIWCCapabilityAudioVideo when a request was
// rejected for an unrelated capability (e.g. tool_search or agent_message).
func isExplicitAudioRejectionEvidence(reqMask OpenAISIWCCapabilityMask, statusCode int, responseBody []byte) bool {
	if isOpenAIUnsupportedAudioInputError(statusCode, responseBody) {
		return true
	}
	return isExplicitRouteWideAudioVideoRejection(reqMask, responseBody)
}

type openAISIWCRequiredCapabilitiesCtxKey struct{}
type openAISIWCCapabilityBypassCtxKey struct{}
type openAISIWCCapabilityGateCtxKey struct{}

type openAISIWCCapabilityGate struct {
	svc                           *OpenAIGatewayService
	mask                          OpenAISIWCCapabilityMask
	vetoedAny                     *atomic.Bool
	vetoedVideoReadFresh          *atomic.Bool
	vetoedNonVideoReadFresh       *atomic.Bool
	vetoedVideoReadClientFresh    *atomic.Bool
	vetoedNonVideoReadClientFresh *atomic.Bool
	vetoedAudioVideoFresh         *atomic.Bool
	vetoedNonAudioVideoFresh      *atomic.Bool
	vetoedFilesFresh              *atomic.Bool
	vetoedNonFilesFresh           *atomic.Bool
}

func (s *OpenAIGatewayService) withOpenAISIWCCapabilityGate(ctx context.Context) context.Context {
	if s == nil || ctx == nil {
		return ctx
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	if reqMask == 0 {
		return ctx
	}
	if existing, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate); ok && existing.svc == s && existing.mask == reqMask && existing.vetoedAny != nil {
		return ctx
	}
	return s.withFreshOpenAISIWCCapabilityGate(ctx)
}

func (s *OpenAIGatewayService) withFreshOpenAISIWCCapabilityGate(ctx context.Context) context.Context {
	if s == nil || ctx == nil {
		return ctx
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	if reqMask == 0 {
		return ctx
	}
	return context.WithValue(ctx, openAISIWCCapabilityGateCtxKey{}, openAISIWCCapabilityGate{
		svc:                           s,
		mask:                          reqMask,
		vetoedAny:                     &atomic.Bool{},
		vetoedVideoReadFresh:          &atomic.Bool{},
		vetoedNonVideoReadFresh:       &atomic.Bool{},
		vetoedVideoReadClientFresh:    &atomic.Bool{},
		vetoedNonVideoReadClientFresh: &atomic.Bool{},
		vetoedAudioVideoFresh:         &atomic.Bool{},
		vetoedNonAudioVideoFresh:      &atomic.Bool{},
		vetoedFilesFresh:              &atomic.Bool{},
		vetoedNonFilesFresh:           &atomic.Bool{},
	})
}

func openAISIWCCapabilityGateVetoedAny(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate)
	return ok && gate.vetoedAny != nil && gate.vetoedAny.Load()
}

// openAISIWCCapabilityGateAllVetoedByFreshVideoRead reports whether every
// candidate observed by the gate was rejected because of a fresh server-side
// video_read capability record, with no candidate rejected for an unrelated reason.
func openAISIWCCapabilityGateAllVetoedByFreshVideoRead(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate)
	if !ok || gate.vetoedVideoReadFresh == nil || gate.vetoedNonVideoReadFresh == nil {
		return false
	}
	return gate.vetoedVideoReadFresh.Load() && !gate.vetoedNonVideoReadFresh.Load()
}

// openAISIWCCapabilityGateAllVetoedByFreshVideoReadClient reports whether every
// candidate observed by the gate was rejected because of a fresh client-side
// video_read capability record, with no candidate rejected for an unrelated reason.
func openAISIWCCapabilityGateAllVetoedByFreshVideoReadClient(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate)
	if !ok || gate.vetoedVideoReadClientFresh == nil || gate.vetoedNonVideoReadClientFresh == nil {
		return false
	}
	return gate.vetoedVideoReadClientFresh.Load() && !gate.vetoedNonVideoReadClientFresh.Load()
}

// openAISIWCCapabilityGateAllVetoedByFreshAudioVideo reports whether every
// candidate observed by the gate was rejected because of a fresh audio/video
// capability record, with no candidate rejected for an unrelated reason.
func openAISIWCCapabilityGateAllVetoedByFreshAudioVideo(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate)
	if !ok || gate.vetoedAudioVideoFresh == nil || gate.vetoedNonAudioVideoFresh == nil {
		return false
	}
	return gate.vetoedAudioVideoFresh.Load() && !gate.vetoedNonAudioVideoFresh.Load()
}

// openAISIWCCapabilityGateAllVetoedByFreshFiles reports whether every candidate
// observed by the gate was rejected because of a fresh /v1/files capability
// record, with no candidate rejected for an unrelated reason.
func openAISIWCCapabilityGateAllVetoedByFreshFiles(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate)
	if !ok || gate.vetoedFilesFresh == nil || gate.vetoedNonFilesFresh == nil {
		return false
	}
	return gate.vetoedFilesFresh.Load() && !gate.vetoedNonFilesFresh.Load()
}

func markOpenAISIWCCapabilityGateVetoed(ctx context.Context, freshMask OpenAISIWCCapabilityMask) {
	if ctx == nil {
		return
	}
	if gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate); ok {
		if gate.vetoedAny != nil {
			gate.vetoedAny.Store(true)
		}
		if freshMask&OpenAISIWCCapabilityVideoRead != 0 {
			if gate.vetoedVideoReadFresh != nil {
				gate.vetoedVideoReadFresh.Store(true)
			}
		} else if gate.vetoedNonVideoReadFresh != nil {
			gate.vetoedNonVideoReadFresh.Store(true)
		}
		if freshMask&OpenAISIWCCapabilityVideoReadClient != 0 {
			if gate.vetoedVideoReadClientFresh != nil {
				gate.vetoedVideoReadClientFresh.Store(true)
			}
		} else if gate.vetoedNonVideoReadClientFresh != nil {
			gate.vetoedNonVideoReadClientFresh.Store(true)
		}
		if freshMask&OpenAISIWCCapabilityAudioVideo != 0 {
			if gate.vetoedAudioVideoFresh != nil {
				gate.vetoedAudioVideoFresh.Store(true)
			}
		} else if gate.vetoedNonAudioVideoFresh != nil {
			gate.vetoedNonAudioVideoFresh.Store(true)
		}
		if freshMask&OpenAISIWCCapabilityFiles != 0 {
			if gate.vetoedFilesFresh != nil {
				gate.vetoedFilesFresh.Store(true)
			}
		} else if gate.vetoedNonFilesFresh != nil {
			gate.vetoedNonFilesFresh.Store(true)
		}
	}
}

func openAISIWCCapabilityVetoReasonFromContext(ctx context.Context, account *Account) (bool, string) {
	if ctx == nil || account == nil {
		return false, ""
	}
	gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate)
	if !ok || gate.svc == nil || gate.mask == 0 {
		return false, ""
	}
	return gate.svc.openAISIWCCapabilityVetoReason(ctx, account)
}

// WithOpenAISIWCRequiredCapabilities attaches the request's SIWC/Codex
// capability requirements to ctx for capability-aware account routing.
func WithOpenAISIWCRequiredCapabilities(ctx context.Context, body []byte) context.Context {
	return WithOpenAISIWCRequiredCapabilityMask(ctx, ExtractOpenAISIWCRequiredCapabilities(body))
}

// WithOpenAISIWCRequiredCapabilityMask merges explicit capability requirements
// onto ctx for capability-aware OpenAI account routing.
func WithOpenAISIWCRequiredCapabilityMask(ctx context.Context, extraMask OpenAISIWCCapabilityMask) context.Context {
	if extraMask == 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	merged := openAISIWCRequiredCapabilitiesFromContext(ctx) | extraMask
	return context.WithValue(ctx, openAISIWCRequiredCapabilitiesCtxKey{}, merged)
}

func openAISIWCRequiredCapabilitiesFromContext(ctx context.Context) OpenAISIWCCapabilityMask {
	if ctx == nil {
		return 0
	}
	mask, _ := ctx.Value(openAISIWCRequiredCapabilitiesCtxKey{}).(OpenAISIWCCapabilityMask)
	return mask
}

// withoutOpenAISIWCCapabilityMask derives a context with dropMask removed from
// both the required capability mask and any attached capability gate (used on
// single-account pinned-file routes where soft preferences such as
// NativeCompaction must never hard-reject the file's sole owner account).
func withoutOpenAISIWCCapabilityMask(ctx context.Context, dropMask OpenAISIWCCapabilityMask) context.Context {
	if ctx == nil || dropMask == 0 {
		return ctx
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	nextMask := reqMask &^ dropMask
	if nextMask == reqMask {
		return ctx
	}
	nextCtx := context.WithValue(ctx, openAISIWCRequiredCapabilitiesCtxKey{}, nextMask)
	if gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate); ok {
		gate.mask = nextMask
		nextCtx = context.WithValue(nextCtx, openAISIWCCapabilityGateCtxKey{}, gate)
	}
	return nextCtx
}

type openAISIWCLearnedCapabilityMaskCtxKey struct{}

// withOpenAISIWCLearnedCapabilityMask restricts learned capability vetoes
// (auto-detected unsupported masks and probed multimodal support) to
// learnedMask while preserving the full required capability mask so explicit
// operator policies such as multimodal force_off remain strictly enforced.
func withOpenAISIWCLearnedCapabilityMask(ctx context.Context, learnedMask OpenAISIWCCapabilityMask) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAISIWCLearnedCapabilityMaskCtxKey{}, learnedMask)
}

func openAISIWCLearnedCapabilityMaskFromContext(ctx context.Context) OpenAISIWCCapabilityMask {
	if ctx == nil {
		return 0
	}
	mask, _ := ctx.Value(openAISIWCLearnedCapabilityMaskCtxKey{}).(OpenAISIWCCapabilityMask)
	return mask
}

func withOpenAISIWCCapabilityBypass(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAISIWCCapabilityBypassCtxKey{}, true)
}

func openAISIWCCapabilityBypassed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	bypassed, _ := ctx.Value(openAISIWCCapabilityBypassCtxKey{}).(bool)
	return bypassed
}

type openAISIWCCapabilityEntry struct {
	mask                      OpenAISIWCCapabilityMask
	expiresAt                 time.Time
	nativeCompactionExpiresAt time.Time
	videoReadRecordedAt       time.Time
	videoReadClientRecordedAt time.Time
	audioVideoRecordedAt      time.Time
	audioRejectionConfirmed   bool
	filesRecordedAt           time.Time
	lastTouched               time.Time
	lastExtraSyncAt           time.Time
	isMiss                    bool
}

type openAISIWCCapabilityCache struct {
	mu             sync.RWMutex
	entryCount     atomic.Int32
	ttl            time.Duration
	maxEntries     int
	entries        map[int64]openAISIWCCapabilityEntry
	syntheticLogAt map[int64]time.Time
}

func newOpenAISIWCCapabilityCache(ttl time.Duration) *openAISIWCCapabilityCache {
	if ttl <= 0 {
		ttl = defaultOpenAISIWCCapabilityTTL
	}
	return &openAISIWCCapabilityCache{
		ttl:            ttl,
		maxEntries:     defaultOpenAISIWCCapabilityMaxEntries,
		entries:        make(map[int64]openAISIWCCapabilityEntry),
		syntheticLogAt: make(map[int64]time.Time),
	}
}

func (c *openAISIWCCapabilityCache) get(accountID int64, now time.Time) (OpenAISIWCCapabilityMask, bool) {
	mask, hit, _ := c.getWithFastRejectFreshness(accountID, now)
	return mask, hit
}

func (c *openAISIWCCapabilityCache) getWithFastRejectFreshness(accountID int64, now time.Time) (OpenAISIWCCapabilityMask, bool, OpenAISIWCCapabilityMask) {
	if c == nil || accountID <= 0 || c.entryCount.Load() == 0 {
		return 0, false, 0
	}
	c.mu.RLock()
	entry, ok := c.entries[accountID]
	c.mu.RUnlock()
	if !ok {
		return 0, false, 0
	}
	if !now.Before(entry.expiresAt) {
		c.mu.Lock()
		if current, exists := c.entries[accountID]; exists && !now.Before(current.expiresAt) {
			delete(c.entries, accountID)
			c.entryCount.Store(int32(len(c.entries)))
		}
		c.mu.Unlock()
		return 0, false, 0
	}
	if entry.isMiss {
		return 0, true, 0
	}
	mask := entry.mask
	if mask&OpenAISIWCCapabilityNativeCompaction != 0 &&
		!entry.nativeCompactionExpiresAt.IsZero() &&
		!now.Before(entry.nativeCompactionExpiresAt) {
		mask &^= OpenAISIWCCapabilityNativeCompaction
		if mask == 0 {
			c.mu.Lock()
			if current, exists := c.entries[accountID]; exists &&
				!current.nativeCompactionExpiresAt.IsZero() &&
				!now.Before(current.nativeCompactionExpiresAt) {
				remaining := current.mask &^ OpenAISIWCCapabilityNativeCompaction
				if remaining == 0 {
					delete(c.entries, accountID)
				} else {
					current.mask = remaining
					current.nativeCompactionExpiresAt = time.Time{}
					c.entries[accountID] = current
				}
				c.entryCount.Store(int32(len(c.entries)))
			}
			c.mu.Unlock()
			return 0, false, 0
		}
	}
	var freshMask OpenAISIWCCapabilityMask
	if mask&OpenAISIWCCapabilityVideoRead != 0 &&
		!entry.videoReadRecordedAt.IsZero() &&
		now.Sub(entry.videoReadRecordedAt) < openAIVideoReadFastRejectWindow {
		freshMask |= OpenAISIWCCapabilityVideoRead
	}
	if mask&OpenAISIWCCapabilityVideoReadClient != 0 &&
		!entry.videoReadClientRecordedAt.IsZero() &&
		now.Sub(entry.videoReadClientRecordedAt) < openAIVideoReadFastRejectWindow {
		freshMask |= OpenAISIWCCapabilityVideoReadClient
	}
	if mask&OpenAISIWCCapabilityAudioVideo != 0 &&
		!entry.audioVideoRecordedAt.IsZero() &&
		now.Sub(entry.audioVideoRecordedAt) < openAIAudioVideoFastRejectWindow {
		freshMask |= OpenAISIWCCapabilityAudioVideo
	}
	if mask&OpenAISIWCCapabilityFiles != 0 &&
		!entry.filesRecordedAt.IsZero() &&
		now.Sub(entry.filesRecordedAt) < openAIFilesFastRejectWindow {
		freshMask |= OpenAISIWCCapabilityFiles
	}
	return mask, true, freshMask
}

func (c *openAISIWCCapabilityCache) hasConfirmedAudioRejection(accountID int64, now time.Time) bool {
	if c == nil || accountID <= 0 || c.entryCount.Load() == 0 {
		return false
	}
	c.mu.RLock()
	entry, ok := c.entries[accountID]
	c.mu.RUnlock()
	if !ok {
		return false
	}
	if !now.Before(entry.expiresAt) {
		c.mu.Lock()
		if current, exists := c.entries[accountID]; exists && !now.Before(current.expiresAt) {
			delete(c.entries, accountID)
			c.entryCount.Store(int32(len(c.entries)))
		}
		c.mu.Unlock()
		return false
	}
	if entry.isMiss {
		return false
	}
	return entry.mask&OpenAISIWCCapabilityAudioVideo != 0 && entry.audioRejectionConfirmed
}

func (c *openAISIWCCapabilityCache) recordUnsupported(accountID int64, mask OpenAISIWCCapabilityMask, now time.Time) OpenAISIWCCapabilityMask {
	return c.recordUnsupportedWithEvidence(accountID, mask, mask&(OpenAISIWCCapabilityVideoRead|OpenAISIWCCapabilityVideoReadClient), false, now)
}

func (c *openAISIWCCapabilityCache) recordUnsupportedWithFreshness(
	accountID int64,
	mask OpenAISIWCCapabilityMask,
	freshMask OpenAISIWCCapabilityMask,
	now time.Time,
) OpenAISIWCCapabilityMask {
	return c.recordUnsupportedWithEvidence(accountID, mask, freshMask, freshMask&OpenAISIWCCapabilityAudioVideo != 0, now)
}

func (c *openAISIWCCapabilityCache) recordUnsupportedWithEvidence(
	accountID int64,
	mask OpenAISIWCCapabilityMask,
	freshMask OpenAISIWCCapabilityMask,
	audioRejected bool,
	now time.Time,
) OpenAISIWCCapabilityMask {
	if c == nil || accountID <= 0 || mask == 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	merged := mask
	var lastExtraSyncAt, nativeExp, videoReadRecordedAt, videoReadClientRecordedAt, audioVideoRecordedAt, filesRecordedAt time.Time
	var audioRejectionConfirmed bool
	if existing, ok := c.entries[accountID]; ok && !existing.isMiss && now.Before(existing.expiresAt) {
		existingMask := existing.mask
		if existingMask&OpenAISIWCCapabilityNativeCompaction != 0 &&
			!existing.nativeCompactionExpiresAt.IsZero() &&
			!now.Before(existing.nativeCompactionExpiresAt) {
			existingMask &^= OpenAISIWCCapabilityNativeCompaction
		} else if existingMask&OpenAISIWCCapabilityNativeCompaction != 0 {
			nativeExp = existing.nativeCompactionExpiresAt
		}
		if existingMask&OpenAISIWCCapabilityVideoRead != 0 {
			videoReadRecordedAt = existing.videoReadRecordedAt
		}
		if existingMask&OpenAISIWCCapabilityVideoReadClient != 0 {
			videoReadClientRecordedAt = existing.videoReadClientRecordedAt
		}
		if existingMask&OpenAISIWCCapabilityAudioVideo != 0 {
			audioVideoRecordedAt = existing.audioVideoRecordedAt
			audioRejectionConfirmed = existing.audioRejectionConfirmed
		}
		if existingMask&OpenAISIWCCapabilityFiles != 0 {
			filesRecordedAt = existing.filesRecordedAt
		}
		merged |= existingMask
		lastExtraSyncAt = existing.lastExtraSyncAt
	} else if !ok {
		c.ensureCapacityLocked(now)
	}
	if mask&OpenAISIWCCapabilityNativeCompaction != 0 {
		nativeExp = now.Add(c.ttl)
	}
	if freshMask&OpenAISIWCCapabilityVideoRead != 0 {
		videoReadRecordedAt = now
	}
	if freshMask&OpenAISIWCCapabilityVideoReadClient != 0 {
		videoReadClientRecordedAt = now
	}
	if freshMask&OpenAISIWCCapabilityAudioVideo != 0 {
		audioVideoRecordedAt = now
	}
	if audioRejected && mask&OpenAISIWCCapabilityAudioVideo != 0 {
		audioRejectionConfirmed = true
	}
	if freshMask&OpenAISIWCCapabilityFiles != 0 {
		filesRecordedAt = now
	}
	c.entries[accountID] = openAISIWCCapabilityEntry{
		mask:                      merged,
		expiresAt:                 now.Add(c.ttl),
		nativeCompactionExpiresAt: nativeExp,
		videoReadRecordedAt:       videoReadRecordedAt,
		videoReadClientRecordedAt: videoReadClientRecordedAt,
		audioVideoRecordedAt:      audioVideoRecordedAt,
		audioRejectionConfirmed:   audioRejectionConfirmed,
		filesRecordedAt:           filesRecordedAt,
		lastTouched:               now,
		lastExtraSyncAt:           lastExtraSyncAt,
		isMiss:                    false,
	}
	c.entryCount.Store(int32(len(c.entries)))
	return merged
}

func (c *openAISIWCCapabilityCache) recordSyntheticCompaction(
	accountID int64,
	recordBit bool,
	now time.Time,
	logWindow time.Duration,
) (merged OpenAISIWCCapabilityMask, shouldSync bool, shouldLog bool) {
	if c == nil || accountID <= 0 {
		return 0, false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.syntheticLogAt == nil {
		c.syntheticLogAt = make(map[int64]time.Time)
	}
	lastLogAt, hasLog := c.syntheticLogAt[accountID]
	if !hasLog || lastLogAt.IsZero() || now.Sub(lastLogAt) >= logWindow {
		shouldLog = true
		if len(c.syntheticLogAt) >= c.maxEntries && !hasLog {
			for id, ts := range c.syntheticLogAt {
				if now.Sub(ts) >= logWindow {
					delete(c.syntheticLogAt, id)
				}
			}
			if len(c.syntheticLogAt) >= c.maxEntries {
				clear(c.syntheticLogAt)
			}
		}
		c.syntheticLogAt[accountID] = now
	}

	existing, ok := c.entries[accountID]
	validExisting := ok && !existing.isMiss && now.Before(existing.expiresAt)
	if !recordBit {
		// Never create an isMiss capability lookup entry when auto-detect is off;
		// log throttling stays isolated in syntheticLogAt.
		if validExisting {
			return existing.mask, false, shouldLog
		}
		return 0, false, shouldLog
	}

	if !ok {
		c.ensureCapacityLocked(now)
	}
	hadBit := validExisting &&
		existing.mask&OpenAISIWCCapabilityNativeCompaction != 0 &&
		(existing.nativeCompactionExpiresAt.IsZero() || now.Before(existing.nativeCompactionExpiresAt))

	merged = OpenAISIWCCapabilityNativeCompaction
	var lastExtraSyncAt, videoReadRecordedAt, videoReadClientRecordedAt, audioVideoRecordedAt, filesRecordedAt time.Time
	var audioRejectionConfirmed bool
	if validExisting {
		merged |= existing.mask
		lastExtraSyncAt = existing.lastExtraSyncAt
		videoReadRecordedAt = existing.videoReadRecordedAt
		videoReadClientRecordedAt = existing.videoReadClientRecordedAt
		audioVideoRecordedAt = existing.audioVideoRecordedAt
		audioRejectionConfirmed = existing.audioRejectionConfirmed
		filesRecordedAt = existing.filesRecordedAt
	}
	shouldSync = !hadBit || shouldLog
	expiresAt := now.Add(c.ttl)
	c.entries[accountID] = openAISIWCCapabilityEntry{
		mask:                      merged,
		expiresAt:                 expiresAt,
		nativeCompactionExpiresAt: expiresAt,
		videoReadRecordedAt:       videoReadRecordedAt,
		videoReadClientRecordedAt: videoReadClientRecordedAt,
		audioVideoRecordedAt:      audioVideoRecordedAt,
		audioRejectionConfirmed:   audioRejectionConfirmed,
		filesRecordedAt:           filesRecordedAt,
		lastTouched:               now,
		lastExtraSyncAt:           lastExtraSyncAt,
		isMiss:                    false,
	}
	c.entryCount.Store(int32(len(c.entries)))
	return merged, shouldSync, shouldLog
}

func (c *openAISIWCCapabilityCache) storeLookup(accountID int64, mask OpenAISIWCCapabilityMask, found bool, now time.Time) {
	if c == nil || accountID <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[accountID]; !ok {
		c.ensureCapacityLocked(now)
	}
	if !found || mask == 0 {
		c.entries[accountID] = openAISIWCCapabilityEntry{
			mask:        0,
			expiresAt:   now.Add(openAISIWCCapabilityRedisMissTTL),
			lastTouched: now,
			isMiss:      true,
		}
	} else {
		var nativeExp time.Time
		if mask&OpenAISIWCCapabilityNativeCompaction != 0 {
			nativeExp = now.Add(c.ttl)
		}
		// Redis stores only the mask, so the age of a reloaded video_read
		// rejection is unknown. Treat it as stale so the fail-open probe still
		// runs; a locally observed rejection records its own fresh timestamp.
		c.entries[accountID] = openAISIWCCapabilityEntry{
			mask:                      mask,
			expiresAt:                 now.Add(c.ttl),
			nativeCompactionExpiresAt: nativeExp,
			lastTouched:               now,
			isMiss:                    false,
		}
	}
	c.entryCount.Store(int32(len(c.entries)))
}

func (c *openAISIWCCapabilityCache) shouldPersistMultimodalState(accountID int64, now time.Time) bool {
	if c == nil || accountID <= 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[accountID]
	if ok && !entry.lastExtraSyncAt.IsZero() && now.Sub(entry.lastExtraSyncAt) < openAIMultimodalPassivePersistMinGap {
		return false
	}
	entry.lastExtraSyncAt = now
	if entry.expiresAt.IsZero() {
		entry.expiresAt = now.Add(c.ttl)
	}
	entry.lastTouched = now
	c.entries[accountID] = entry
	c.entryCount.Store(int32(len(c.entries)))
	return true
}

func (c *openAISIWCCapabilityCache) clearBits(accountID int64, clearMask OpenAISIWCCapabilityMask, now time.Time) (OpenAISIWCCapabilityMask, bool) {
	if c == nil || accountID <= 0 || clearMask == 0 || c.entryCount.Load() == 0 {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	existing, ok := c.entries[accountID]
	if !ok || existing.isMiss || !now.Before(existing.expiresAt) {
		return 0, false
	}
	if existing.mask&clearMask == 0 {
		return existing.mask, false
	}
	remaining := existing.mask &^ clearMask
	if remaining == 0 {
		delete(c.entries, accountID)
	} else {
		existing.mask = remaining
		if clearMask&OpenAISIWCCapabilityNativeCompaction != 0 {
			existing.nativeCompactionExpiresAt = time.Time{}
		}
		if clearMask&OpenAISIWCCapabilityVideoRead != 0 {
			existing.videoReadRecordedAt = time.Time{}
		}
		if clearMask&OpenAISIWCCapabilityVideoReadClient != 0 {
			existing.videoReadClientRecordedAt = time.Time{}
		}
		if clearMask&OpenAISIWCCapabilityAudioVideo != 0 {
			existing.audioVideoRecordedAt = time.Time{}
			existing.audioRejectionConfirmed = false
		}
		if clearMask&OpenAISIWCCapabilityFiles != 0 {
			existing.filesRecordedAt = time.Time{}
		}
		existing.lastTouched = now
		c.entries[accountID] = existing
	}
	c.entryCount.Store(int32(len(c.entries)))
	return remaining, true
}

func (c *openAISIWCCapabilityCache) hasAnyUnsupported(mask OpenAISIWCCapabilityMask, now time.Time) bool {
	if c == nil || mask == 0 || c.entryCount.Load() == 0 {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, entry := range c.entries {
		if entry.isMiss || !now.Before(entry.expiresAt) {
			continue
		}
		entryMask := entry.mask
		if entryMask&OpenAISIWCCapabilityNativeCompaction != 0 &&
			!entry.nativeCompactionExpiresAt.IsZero() &&
			!now.Before(entry.nativeCompactionExpiresAt) {
			entryMask &^= OpenAISIWCCapabilityNativeCompaction
		}
		if entryMask&mask != 0 {
			return true
		}
	}
	return false
}

func (c *openAISIWCCapabilityCache) ensureCapacityLocked(now time.Time) {
	if len(c.entries) < c.maxEntries {
		return
	}
	for id, entry := range c.entries {
		if !now.Before(entry.expiresAt) {
			delete(c.entries, id)
		}
	}
	if len(c.entries) < c.maxEntries {
		return
	}
	var oldestID int64
	var oldestTime time.Time
	first := true
	for id, entry := range c.entries {
		if first || entry.lastTouched.Before(oldestTime) {
			oldestID = id
			oldestTime = entry.lastTouched
			first = false
		}
	}
	if !first {
		delete(c.entries, oldestID)
	}
}

func (s *OpenAIGatewayService) getOpenAISIWCCapabilityCache() *openAISIWCCapabilityCache {
	if s == nil {
		return nil
	}
	s.openaiSIWCCapabilityCacheOnce.Do(func() {
		if s.openaiSIWCCapabilityCache == nil {
			s.openaiSIWCCapabilityCache = newOpenAISIWCCapabilityCache(defaultOpenAISIWCCapabilityTTL)
		}
	})
	return s.openaiSIWCCapabilityCache
}

// isOpenAICapabilityAutoDetectEnabled reports whether runtime upstream
// capability auto-detection and proactive avoidance are enabled (default true).
func (s *OpenAIGatewayService) isOpenAICapabilityAutoDetectEnabled(ctx context.Context) bool {
	if s == nil {
		return true
	}
	return s.openAIAdvancedSchedulerRuntimeSettings(ctx).capabilityAutoDetectEnabled
}

// RecordOpenAISIWCUnsupportedCapability records an account-level capability
// restriction after upstream returns codex_unsupported_capability,
// subscription_sharing_unsupported_capability, or an explicit unsupported
// multimodal (image/file) input error, without disabling the account for
// ordinary text requests.
func (s *OpenAIGatewayService) RecordOpenAISIWCUnsupportedCapability(ctx context.Context, account *Account, statusCode int, responseBody []byte) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	if !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	if !isOpenAICapabilityMismatchUpstreamErrorForContext(ctx, statusCode, responseBody) {
		return
	}
	detected := inferOpenAISIWCUnsupportedCapabilities(reqMask, responseBody)
	if account.GetOpenAIMultimodalMode() == OpenAIMultimodalModeForceOn {
		detected &^= OpenAISIWCCapabilityMultimodal
	}
	if detected == 0 {
		return
	}
	cache := s.getOpenAISIWCCapabilityCache()
	now := time.Now()
	freshMask := detected & (OpenAISIWCCapabilityVideoRead | OpenAISIWCCapabilityVideoReadClient)
	if detected&OpenAISIWCCapabilityAudioVideo != 0 && isExplicitRouteWideAudioVideoRejection(reqMask, responseBody) {
		freshMask |= OpenAISIWCCapabilityAudioVideo
	}
	audioRejected := detected&OpenAISIWCCapabilityAudioVideo != 0 && isExplicitAudioRejectionEvidence(reqMask, statusCode, responseBody)
	merged := cache.recordUnsupportedWithEvidence(account.ID, detected, freshMask, audioRejected, now)
	slog.Info("openai_siwc_capability_auto_detected_unsupported",
		"account_id", account.ID,
		"detected", detected.String(),
		"merged", merged.String(),
		"ttl", cache.ttl.String(),
	)
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		accountID := account.ID
		ttl := cache.ttl
		writeFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
			defer cancel()
			return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(merged), ttl)
		}
		if s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "set_siwc_unsupported_cap", writeFn) != nil {
			_ = writeFn(context.Background())
		}
	}
	// Persist multimodal unsupported state into accounts.extra asynchronously
	// (deduplicated per cooldown window) so status survives restarts/TTL expiry
	// and feeds the periodic active multimodal recovery prober + Admin UI.
	if detected&OpenAISIWCCapabilityMultimodal != 0 &&
		s.accountRepo != nil &&
		account.GetOpenAIMultimodalMode() == OpenAIMultimodalModeAuto &&
		cache.shouldPersistMultimodalState(account.ID, now) {
		accountID := account.ID
		errMsg := truncateString(sanitizeUpstreamErrorMessage(ExtractOpenAISIWCUpstreamErrorMessage(responseBody)), 512)
		updates := map[string]any{
			OpenAIMultimodalSupportedExtraKey:  false,
			OpenAIMultimodalCheckedAtExtraKey:  now.UTC().Format(time.RFC3339),
			OpenAIMultimodalLastStatusExtraKey: statusCode,
			OpenAIMultimodalLastErrorExtraKey:  errMsg,
		}
		if account.IsOpenAIMultimodalAutoProbeEnabled() {
			updates[OpenAIMultimodalNextProbeAtExtraKey] = now.Add(openAIMultimodalDefaultProbeCooldown).UTC().Format(time.RFC3339)
		}
		persistFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), 2*time.Second)
			defer cancel()
			return s.accountRepo.UpdateExtra(writeCtx, accountID, updates)
		}
		_ = s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "mm_cap_extra", "persist_multimodal_unsupported", persistFn)
	}
}

// RecordOpenAIFilesUnsupportedCapability marks OpenAISIWCCapabilityFiles for an
// OpenAI account whose upstream explicitly does not support /v1/files, without
// poisoning multimodal, video_read, or general text routing.
func (s *OpenAIGatewayService) RecordOpenAIFilesUnsupportedCapability(ctx context.Context, account *Account) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	if !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return
	}
	cache := s.getOpenAISIWCCapabilityCache()
	now := time.Now()
	merged := cache.recordUnsupportedWithFreshness(account.ID, OpenAISIWCCapabilityFiles, OpenAISIWCCapabilityFiles, now)
	slog.Info("openai_files_capability_auto_detected_unsupported",
		"account_id", account.ID,
		"merged", merged.String(),
		"ttl", cache.ttl.String(),
	)
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		accountID := account.ID
		ttl := cache.ttl
		writeFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
			defer cancel()
			return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(merged), ttl)
		}
		if s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "set_files_unsupported_cap", writeFn) != nil {
			_ = writeFn(context.Background())
		}
	}
}

// ObserveOpenAIFilesCapabilitySuccess clears a previously learned Files
// capability restriction after /v1/files succeeds on account.
func (s *OpenAIGatewayService) ObserveOpenAIFilesCapabilitySuccess(ctx context.Context, account *Account) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	cache := s.getOpenAISIWCCapabilityCache()
	remaining, changed := cache.clearBits(account.ID, OpenAISIWCCapabilityFiles, time.Now())
	if !changed {
		return
	}
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		accountID := account.ID
		ttl := cache.ttl
		writeFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
			defer cancel()
			if remaining == 0 {
				return redisCache.DeleteOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
			}
			return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(remaining), ttl)
		}
		_ = s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "heal_files_unsupported_cap", writeFn)
	}
}

// RecordOpenAISIWCAgentTaskUnavailable marks OpenAISIWCCapabilityUnsupportedInput
// for an OpenAI-platform account after it disguises a Codex/SIWC unsupported-input
// rejection as an HTTP 200 response.incomplete with reason="agent_task_unavailable"
// and zero reported upstream usage.
func (s *OpenAIGatewayService) RecordOpenAISIWCAgentTaskUnavailable(ctx context.Context, account *Account) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	if !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return
	}
	detected := OpenAISIWCCapabilityUnsupportedInput
	cache := s.getOpenAISIWCCapabilityCache()
	now := time.Now()
	merged := cache.recordUnsupported(account.ID, detected, now)
	slog.Info("openai_siwc_capability_auto_detected_agent_task_unavailable",
		"account_id", account.ID,
		"detected", detected.String(),
		"merged", merged.String(),
		"ttl", cache.ttl.String(),
	)
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		accountID := account.ID
		ttl := cache.ttl
		writeFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
			defer cancel()
			return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(merged), ttl)
		}
		if s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "set_siwc_unsupported_cap", writeFn) != nil {
			_ = writeFn(context.Background())
		}
	}
}

// MarkOpenAIMultimodalUnsupportedInCache immediately records the multimodal
// unsupported bit in memory + Redis (called by active multimodal probes).
func (s *OpenAIGatewayService) MarkOpenAIMultimodalUnsupportedInCache(ctx context.Context, accountID int64) {
	if s == nil || accountID <= 0 {
		return
	}
	cache := s.getOpenAISIWCCapabilityCache()
	merged := cache.recordUnsupported(accountID, OpenAISIWCCapabilityMultimodal, time.Now())
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAISIWCCapabilityRedisOpTimeout)
		defer cancel()
		_ = redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(merged), cache.ttl)
	}
}

// ClearOpenAIMultimodalUnsupported immediately clears the multimodal unsupported
// bit in memory + Redis (called when an active multimodal probe passes or admin
// switches mode).
func (s *OpenAIGatewayService) ClearOpenAIMultimodalUnsupported(ctx context.Context, accountID int64) {
	if s == nil || accountID <= 0 {
		return
	}
	cache := s.getOpenAISIWCCapabilityCache()
	remaining, _ := cache.clearBits(accountID, OpenAISIWCCapabilityMultimodal, time.Now())
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAISIWCCapabilityRedisOpTimeout)
		defer cancel()
		if rawMask, found, err := redisCache.GetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID); err == nil && found {
			redisRemaining := OpenAISIWCCapabilityMask(rawMask) &^ OpenAISIWCCapabilityMultimodal
			if redisRemaining == 0 {
				_ = redisCache.DeleteOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
			} else {
				_ = redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(redisRemaining), cache.ttl)
			}
			return
		}
		if remaining == 0 {
			_ = redisCache.DeleteOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
		} else {
			_ = redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(remaining), cache.ttl)
		}
	}
}

// ObserveOpenAISIWCCapabilitySuccess clears previously learned unsupported
// capability bits for account when a request carrying those capabilities
// succeeds (e.g. after a fail-open probe or upstream upgrade).
func (s *OpenAIGatewayService) ObserveOpenAISIWCCapabilitySuccess(ctx context.Context, account *Account) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	// Never auto-clear NativeCompaction on a generic HTTP 200: mixed upstream
	// pools can return synthetic compaction ("s2c2." / "ocx1:") on HTTP 200 or
	// alternate between native and synthetic backends, causing flapping. Let TTL
	// expire naturally or clear explicitly when an admin compact probe observes
	// native compaction.
	clearMask := reqMask &^ OpenAISIWCCapabilityNativeCompaction
	if clearMask == 0 {
		return
	}
	now := time.Now()
	cache := s.getOpenAISIWCCapabilityCache()
	remaining, changed := cache.clearBits(account.ID, clearMask, now)
	if changed {
		slog.Info("openai_siwc_capability_auto_healed",
			"account_id", account.ID,
			"cleared", clearMask.String(),
			"remaining", remaining.String(),
		)
		if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
			accountID := account.ID
			ttl := cache.ttl
			writeFn := func(opCtx context.Context) error {
				writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
				defer cancel()
				if remaining == 0 {
					return redisCache.DeleteOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
				}
				return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(remaining), ttl)
			}
			_ = s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "heal_siwc_unsupported_cap", writeFn)
		}
	}
	if reqMask&OpenAISIWCCapabilityMultimodal != 0 &&
		s.accountRepo != nil &&
		account.GetOpenAIMultimodalMode() == OpenAIMultimodalModeAuto {
		if supported, known := account.OpenAIMultimodalSupportKnown(); known && !supported {
			accountID := account.ID
			updates := map[string]any{
				OpenAIMultimodalSupportedExtraKey:     true,
				OpenAIMultimodalCheckedAtExtraKey:     now.UTC().Format(time.RFC3339),
				OpenAIMultimodalLastStatusExtraKey:    http.StatusOK,
				OpenAIMultimodalLastErrorExtraKey:     "",
				OpenAIMultimodalNextProbeAtExtraKey:   "",
				OpenAIMultimodalProbeFailuresExtraKey: 0,
			}
			healFn := func(opCtx context.Context) error {
				writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), 2*time.Second)
				defer cancel()
				return s.accountRepo.UpdateExtra(writeCtx, accountID, updates)
			}
			_ = s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "mm_cap_extra", "heal_multimodal_supported", healFn)
		}
	}
}

func (s *OpenAIGatewayService) lookupAccountSIWCUnsupportedMask(ctx context.Context, accountID int64) OpenAISIWCCapabilityMask {
	mask, _ := s.lookupAccountSIWCUnsupportedMaskWithFastRejectFreshness(ctx, accountID)
	return mask
}

func (s *OpenAIGatewayService) lookupAccountSIWCUnsupportedMaskWithFastRejectFreshness(ctx context.Context, accountID int64) (OpenAISIWCCapabilityMask, OpenAISIWCCapabilityMask) {
	if s == nil || accountID <= 0 {
		return 0, 0
	}
	cache := s.getOpenAISIWCCapabilityCache()
	now := time.Now()
	if mask, hit, freshMask := cache.getWithFastRejectFreshness(accountID, now); hit {
		return mask, freshMask
	}
	redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache)
	if !ok || redisCache == nil {
		return 0, 0
	}
	readCtx, cancel := context.WithTimeout(ctx, openAISIWCCapabilityRedisOpTimeout)
	defer cancel()
	rawMask, found, err := redisCache.GetOpenAISIWCUnsupportedCapabilities(readCtx, accountID)
	if err != nil {
		return 0, 0
	}
	mask := OpenAISIWCCapabilityMask(rawMask)
	cache.storeLookup(accountID, mask, found, now)
	// A Redis-only mask carries no rejection timestamp, so it is never treated
	// as a fresh fast-reject record on this replica.
	return mask, 0
}

// allOpenAIConfiguredAccountsFreshCapabilityUnsupported reports whether at least
// one persistently configured active account in the group supports the requested
// model and endpoint capability and every such account has a fresh local
// unsupported record for bit. Inspecting the full configured active pool
// (ignoring transient rate-limit, overload, temp_unschedulable, and scheduling
// threshold pauses) prevents a transient outage on a capable account from
// triggering a false fast-fail.
func (s *OpenAIGatewayService) allOpenAIConfiguredAccountsFreshCapabilityUnsupported(
	ctx context.Context,
	groupID *int64,
	platform string,
	requestedModel string,
	requiredCapability OpenAIEndpointCapability,
	bit OpenAISIWCCapabilityMask,
) bool {
	if s == nil {
		return false
	}
	accounts, err := s.listConfiguredPoolAccounts(ctx, groupID, platform)
	if err != nil || len(accounts) == 0 {
		return false
	}
	cache := s.getOpenAISIWCCapabilityCache()
	if cache == nil {
		return false
	}
	now := time.Now()
	eligible := 0
	for i := range accounts {
		account := &accounts[i]
		if account.Platform != PlatformOpenAI {
			return false
		}
		if !account.IsActive() || !account.Schedulable {
			continue
		}
		if requiredCapability != "" && !account.SupportsOpenAIEndpointCapability(requiredCapability) {
			continue
		}
		if requestedModel != "" && !account.isModelConfigured(requestedModel) {
			continue
		}
		eligible++
		mask, hit, freshMask := cache.getWithFastRejectFreshness(account.ID, now)
		if !hit || mask&bit == 0 || freshMask&bit == 0 {
			return false
		}
	}
	return eligible > 0
}

func (s *OpenAIGatewayService) allOpenAIConfiguredAccountsFreshVideoReadUnsupported(ctx context.Context, groupID *int64, platform, requestedModel string, requiredCapability OpenAIEndpointCapability) bool {
	return s.allOpenAIConfiguredAccountsFreshCapabilityUnsupported(ctx, groupID, platform, requestedModel, requiredCapability, OpenAISIWCCapabilityVideoRead)
}

func (s *OpenAIGatewayService) allOpenAIConfiguredAccountsFreshVideoReadClientUnsupported(ctx context.Context, groupID *int64, platform, requestedModel string, requiredCapability OpenAIEndpointCapability) bool {
	return s.allOpenAIConfiguredAccountsFreshCapabilityUnsupported(ctx, groupID, platform, requestedModel, requiredCapability, OpenAISIWCCapabilityVideoReadClient)
}

func (s *OpenAIGatewayService) allOpenAIConfiguredAccountsFreshAudioVideoUnsupported(ctx context.Context, groupID *int64, platform, requestedModel string, requiredCapability OpenAIEndpointCapability) bool {
	return s.allOpenAIConfiguredAccountsFreshCapabilityUnsupported(ctx, groupID, platform, requestedModel, requiredCapability, OpenAISIWCCapabilityAudioVideo)
}

func (s *OpenAIGatewayService) lookupAccountAudioRejectionConfirmed(accountID int64) bool {
	if s == nil || accountID <= 0 {
		return false
	}
	cache := s.getOpenAISIWCCapabilityCache()
	if cache == nil {
		return false
	}
	return cache.hasConfirmedAudioRejection(accountID, time.Now())
}

// AccountHasAudioVideoUnsupported reports whether account currently has
// confirmed audio/video rejection evidence in the local SIWC capability cache
// (ignoring conservatively inherited AudioVideo bits from unrelated rejections
// such as tool_search).
func (s *OpenAIGatewayService) AccountHasAudioVideoUnsupported(ctx context.Context, account *Account) bool {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return false
	}
	if !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return false
	}
	return s.lookupAccountAudioRejectionConfirmed(account.ID)
}

// allOpenAIConfiguredAccountsAudioVideoUnsupported reports whether at least one
// configured active schedulable OpenAI account in groupID supports the
// requested model and capability and every such account currently carries
// confirmed audio/video rejection evidence (ignoring conservatively inherited
// AudioVideo bits from unrelated tool/input rejections). Used strictly by video
// bridges to avoid repeated 400 round-trips on subsequent frames-only turns;
// never used to reject direct non-video audio.
func (s *OpenAIGatewayService) allOpenAIConfiguredAccountsAudioVideoUnsupported(
	ctx context.Context,
	groupID *int64,
	platform string,
	requestedModel string,
	requiredCapability OpenAIEndpointCapability,
) bool {
	if s == nil || !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return false
	}
	accounts, err := s.listConfiguredPoolAccounts(ctx, groupID, platform)
	if err != nil || len(accounts) == 0 {
		return false
	}
	eligible := 0
	for i := range accounts {
		account := &accounts[i]
		if account.Platform != PlatformOpenAI {
			return false
		}
		if !account.IsActive() || !account.Schedulable {
			continue
		}
		if requiredCapability != "" && !account.SupportsOpenAIEndpointCapability(requiredCapability) {
			continue
		}
		if requestedModel != "" && !account.isModelConfigured(requestedModel) {
			continue
		}
		eligible++
		if !s.lookupAccountAudioRejectionConfirmed(account.ID) {
			return false
		}
	}
	return eligible > 0
}

// HasRemainingAudioCapableAccountInGroup reports whether groupID still contains
// at least one active, schedulable OpenAI account (outside excludedIDs) that
// supports requestedModel + requiredCapability and does not currently have
// confirmed audio/video rejection evidence.
func (s *OpenAIGatewayService) HasRemainingAudioCapableAccountInGroup(
	ctx context.Context,
	groupID *int64,
	platform string,
	requestedModel string,
	requiredCapability OpenAIEndpointCapability,
	excludedIDs map[int64]struct{},
) bool {
	if s == nil {
		return false
	}
	accounts, err := s.listConfiguredPoolAccounts(ctx, groupID, platform)
	if err != nil || len(accounts) == 0 {
		return false
	}
	checkCap := s.isOpenAICapabilityAutoDetectEnabled(ctx)
	for i := range accounts {
		account := &accounts[i]
		if account.Platform != PlatformOpenAI {
			continue
		}
		if !account.IsActive() || !account.Schedulable {
			continue
		}
		if excludedIDs != nil {
			if _, excluded := excludedIDs[account.ID]; excluded {
				continue
			}
		}
		if requiredCapability != "" && !account.SupportsOpenAIEndpointCapability(requiredCapability) {
			continue
		}
		if requestedModel != "" && !account.isModelConfigured(requestedModel) {
			continue
		}
		if checkCap && s.lookupAccountAudioRejectionConfirmed(account.ID) {
			continue
		}
		return true
	}
	return false
}

func (s *OpenAIGatewayService) allOpenAIConfiguredAccountsFreshFilesUnsupported(ctx context.Context, groupID *int64, platform, requestedModel string, requiredCapability OpenAIEndpointCapability) bool {
	return s.allOpenAIConfiguredAccountsFreshCapabilityUnsupported(ctx, groupID, platform, requestedModel, requiredCapability, OpenAISIWCCapabilityFiles)
}

// openAISIWCCapabilityVetoReason reports whether account should be skipped on
// the primary scheduling pass because auto-detection, active multimodal probe,
// or explicit account multimodal policy marks it unsupported for one or more
// capabilities required by the current request.
func (s *OpenAIGatewayService) openAISIWCCapabilityVetoReason(ctx context.Context, account *Account) (bool, string) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return false, ""
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	if reqMask == 0 {
		return false, ""
	}

	effectiveReqMask := reqMask
	if learnedMask := openAISIWCLearnedCapabilityMaskFromContext(ctx); learnedMask != 0 {
		effectiveReqMask &= learnedMask
	}
	if reqMask&OpenAISIWCCapabilityMultimodal != 0 {
		switch account.GetOpenAIMultimodalMode() {
		case OpenAIMultimodalModeForceOff:
			// Explicit operator force_off always vetoes multimodal routing
			// and is never relaxed by auto-detect fail-open or narrowed fallback.
			return true, openAISIWCCapabilityVetoReasonName
		case OpenAIMultimodalModeForceOn:
			effectiveReqMask &^= OpenAISIWCCapabilityMultimodal
		default:
			if effectiveReqMask&OpenAISIWCCapabilityMultimodal != 0 &&
				!openAISIWCCapabilityBypassed(ctx) &&
				s.isOpenAICapabilityAutoDetectEnabled(ctx) {
				if supported, known := account.OpenAIMultimodalSupportKnown(); known && !supported {
					markOpenAISIWCCapabilityGateVetoed(ctx, 0)
					return true, openAISIWCCapabilityVetoReasonName
				}
			}
		}
	}

	if effectiveReqMask == 0 || openAISIWCCapabilityBypassed(ctx) {
		return false, ""
	}
	if !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return false, ""
	}
	unsupported, accountFreshMask := s.lookupAccountSIWCUnsupportedMaskWithFastRejectFreshness(ctx, account.ID)
	if unsupported&effectiveReqMask != 0 {
		markOpenAISIWCCapabilityGateVetoed(ctx, effectiveReqMask&accountFreshMask)
		return true, openAISIWCCapabilityVetoReasonName
	}
	return false, ""
}

func (s *OpenAIGatewayService) logOpenAISIWCCapabilityFailOpen(requestedModel string, reqMask OpenAISIWCCapabilityMask) {
	if s == nil {
		return
	}
	now := time.Now().UnixNano()
	last := s.openaiSIWCCapabilityFailOpenLogAt.Load()
	if last > 0 && now-last < int64(openAISIWCCapabilityFailOpenLogWindow) {
		return
	}
	if !s.openaiSIWCCapabilityFailOpenLogAt.CompareAndSwap(last, now) {
		return
	}
	slog.Warn("openai_siwc_capability_filter_fail_open",
		"model", requestedModel,
		"required_capabilities", reqMask.String(),
	)
}
