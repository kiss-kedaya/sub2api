package service

import (
	"bytes"
	"strconv"
	"strings"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/tidwall/gjson"
)

var (
	chatUsageKeyBytes                     = []byte(`"usage"`)
	chatUsageTriggerUsageSemanticBytes    = []byte(`"usage_semantic"`)
	chatUsageTriggerUsageSourceBytes      = []byte(`"usage_source"`)
	chatUsageTriggerBillingUsageBytes     = []byte(`"billing_usage"`)
	chatUsageTriggerClaudeUsageBytes      = []byte(`"claude_usage"`)
	chatUsageTriggerAnthropicUsageBytes   = []byte(`"anthropic_usage"`)
	chatUsageTriggerClaudeCachePrefix     = []byte(`"claude_cache_creation_`)
	chatUsageTriggerInputTokensBytes      = []byte(`"input_tokens"`)
	chatUsageTriggerOutputTokensBytes     = []byte(`"output_tokens"`)
	chatUsageTriggerInputDetailsBytes     = []byte(`"input_tokens_details"`)
	chatUsageTriggerOutputDetailsBytes    = []byte(`"output_tokens_details"`)
	chatUsageTriggerTextTokensBytes       = []byte(`"text_tokens"`)
	chatUsageUnicodeEscapeBytes           = []byte(`\u`)
	chatUsageObjectChatCompletionSubBytes = []byte(`"chat.completion`)
)

func isChatCompletionObjectType(obj string) bool {
	return obj == "chat.completion" || obj == "chat.completion.chunk"
}

// sanitizeChatCompletionUsageJSON sanitizes leaked internal/Anthropic fields and
// inconsistent detail breakdowns inside top-level usage objects of a Chat
// Completions JSON response body. Clean payloads are returned untouched with
// zero allocations.
func sanitizeChatCompletionUsageJSON(body []byte) []byte {
	out, changed := sanitizeChatCompletionUsagePayload(body, false)
	if !changed {
		return body
	}
	return out
}

// sanitizeChatCompletionUsageJSONIfChatObject is the passthrough counterpart:
// it only sanitizes JSON payloads whose top-level "object" is
// "chat.completion" or "chat.completion.chunk", leaving OpenAI Responses API
// payloads completely untouched.
func sanitizeChatCompletionUsageJSONIfChatObject(body []byte) []byte {
	if len(body) == 0 || !bytes.Contains(body, chatUsageObjectChatCompletionSubBytes) {
		return body
	}
	out, changed := sanitizeChatCompletionUsagePayload(body, true)
	if !changed {
		return body
	}
	return out
}

// sanitizeChatCompletionUsageSSELine sanitizes a single Chat Completions SSE
// `data:` line while preserving its exact upstream `data:` prefix and spacing.
// Non-data lines, `[DONE]`, malformed/partial JSON lines, and clean payloads
// are returned untouched with zero allocations.
func sanitizeChatCompletionUsageSSELine(line string) string {
	out, _ := sanitizeChatCompletionUsageSSELineWithOptions(line, false)
	return out
}

// sanitizeChatCompletionUsageSSELineIfChatObject is the passthrough SSE
// counterpart: it only rewrites SSE data lines whose JSON object is
// "chat.completion" or "chat.completion.chunk".
func sanitizeChatCompletionUsageSSELineIfChatObject(line string) (string, bool) {
	if !strings.Contains(line, `"chat.completion`) || !strings.Contains(line, `"usage"`) {
		return line, false
	}
	return sanitizeChatCompletionUsageSSELineWithOptions(line, true)
}

// sanitizeChatCompletionUsageSSEBodyIfChatObject sanitizes all chat.completion*
// SSE data lines inside a buffered SSE response body while preserving exact
// line endings. Clean or non-chat SSE bodies are returned untouched with zero
// allocations.
func sanitizeChatCompletionUsageSSEBodyIfChatObject(body string) (string, bool) {
	if !strings.Contains(body, `"chat.completion`) || !strings.Contains(body, `"usage"`) {
		return body, false
	}
	var (
		sb      strings.Builder
		changed bool
		pos     int
	)
	for pos < len(body) {
		nl := strings.IndexByte(body[pos:], '\n')
		var lineEnd, nextPos int
		if nl < 0 {
			lineEnd = len(body)
			nextPos = len(body)
		} else {
			lineEnd = pos + nl
			nextPos = lineEnd + 1
		}
		rawLine := body[pos:lineEnd]
		hasCR := len(rawLine) > 0 && rawLine[len(rawLine)-1] == '\r'
		line := rawLine
		if hasCR {
			line = rawLine[:len(rawLine)-1]
		}
		outLine := line
		if strings.Contains(line, `"chat.completion`) && strings.Contains(line, `"usage"`) {
			if rewritten, did := sanitizeChatCompletionUsageSSELineIfChatObject(line); did {
				if !changed {
					sb.Grow(len(body))
					_, _ = sb.WriteString(body[:pos])
					changed = true
				}
				outLine = rewritten
			}
		}
		if changed {
			_, _ = sb.WriteString(outLine)
			if hasCR {
				_ = sb.WriteByte('\r')
			}
			if nl >= 0 {
				_ = sb.WriteByte('\n')
			}
		}
		pos = nextPos
	}
	if !changed {
		return body, false
	}
	return sb.String(), true
}

func sanitizeChatCompletionUsageSSELineWithOptions(line string, requireChatObject bool) (string, bool) {
	payload, ok := extractOpenAISSEDataLine(line)
	if !ok {
		return line, false
	}
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" || trimmed == "[DONE]" {
		return line, false
	}
	payloadBytes := unsafe.Slice(unsafe.StringData(payload), len(payload))
	if !chatCompletionUsagePayloadMayNeedSanitization(payloadBytes) {
		return line, false
	}
	prefixLen := len(line) - len(payload)
	if prefixLen < 0 {
		return line, false
	}
	rewritten, changed := sanitizeChatCompletionUsagePayload(payloadBytes, requireChatObject)
	if !changed {
		return line, false
	}
	var sb strings.Builder
	sb.Grow(prefixLen + len(rewritten))
	_, _ = sb.WriteString(line[:prefixLen])
	_, _ = sb.Write(rewritten)
	return sb.String(), true
}

func chatCompletionUsagePayloadMayNeedSanitization(payload []byte) bool {
	if len(payload) == 0 || !bytes.Contains(payload, chatUsageKeyBytes) {
		return false
	}
	return chatCompletionUsageBytesHaveTrigger(payload)
}

func chatCompletionUsageBytesHaveTrigger(b []byte) bool {
	return bytes.Contains(b, chatUsageTriggerUsageSemanticBytes) ||
		bytes.Contains(b, chatUsageTriggerUsageSourceBytes) ||
		bytes.Contains(b, chatUsageTriggerBillingUsageBytes) ||
		bytes.Contains(b, chatUsageTriggerClaudeUsageBytes) ||
		bytes.Contains(b, chatUsageTriggerAnthropicUsageBytes) ||
		bytes.Contains(b, chatUsageTriggerClaudeCachePrefix) ||
		bytes.Contains(b, chatUsageTriggerInputTokensBytes) ||
		bytes.Contains(b, chatUsageTriggerOutputTokensBytes) ||
		bytes.Contains(b, chatUsageTriggerInputDetailsBytes) ||
		bytes.Contains(b, chatUsageTriggerOutputDetailsBytes) ||
		bytes.Contains(b, chatUsageTriggerTextTokensBytes) ||
		bytes.Contains(b, chatUsageUnicodeEscapeBytes)
}

type chatUsageSpan struct {
	start int
	end   int
}

func sanitizeChatCompletionUsagePayload(body []byte, requireChatObject bool) ([]byte, bool) {
	if !chatCompletionUsagePayloadMayNeedSanitization(body) {
		return body, false
	}
	start := 0
	if len(body) >= 3 && body[0] == 0xEF && body[1] == 0xBB && body[2] == 0xBF {
		start = 3
	}
	start = skipJSONWhitespace(body, start)
	if start >= len(body) || body[start] != '{' {
		return body, false
	}
	end := len(body)
	for end > start && isJSONSpace(body[end-1]) {
		end--
	}
	if end-start < 2 || body[end-1] != '}' {
		return body, false
	}

	var (
		topType    string
		topObject  string
		usageBuf   [2]chatUsageSpan
		usageSpans = usageBuf[:0]
	)
	walkOK := jsonForEachMemberSpanAllowEscapes(body, start, end, func(key string, valStart, valEnd, _, _ int) bool {
		switch key {
		case "type":
			topType = extractJSONMemberString(jsonView(body[valStart:valEnd]), false)
		case "object":
			topObject = extractJSONMemberString(jsonView(body[valStart:valEnd]), false)
		case "usage":
			if valStart < valEnd && body[valStart] == '{' {
				usageSpans = append(usageSpans, chatUsageSpan{start: valStart, end: valEnd})
			}
		}
		return true
	})
	if !walkOK || len(usageSpans) == 0 {
		return body, false
	}

	// Never mutate Responses API envelopes (they legitimately use input_tokens,
	// output_tokens, and input_tokens_details).
	if strings.HasPrefix(topType, "response.") || topObject == "response" {
		return body, false
	}
	if requireChatObject && !isChatCompletionObjectType(topObject) {
		return body, false
	}

	var editsBuf [2]jsonEdit
	edits := editsBuf[:0]
	for _, span := range usageSpans {
		usageRaw := body[span.start:span.end]
		if !chatCompletionUsageBytesHaveTrigger(usageRaw) {
			continue
		}
		if !jsonDepthWithin(usageRaw, maxJSONFallbackDepth) || !gjson.ValidBytes(usageRaw) {
			return body, false
		}
		sanitized, changed := sanitizeChatCompletionUsageObject(usageRaw)
		if changed {
			edits = append(edits, jsonEdit{
				start:       span.start,
				end:         span.end,
				replacement: string(sanitized),
			})
		}
	}
	if len(edits) == 0 {
		return body, false
	}
	if !jsonDepthWithin(body[start:end], maxJSONFallbackDepth) || !gjson.ValidBytes(body[start:end]) {
		return body, false
	}
	rewritten, err := applyJSONEdits(body, edits)
	if err != nil {
		return body, false
	}
	return rewritten, true
}

type chatUsageMember struct {
	key      string
	keyStart int
	keyEnd   int
	valStart int
	valEnd   int
}

func isChatUsageAlwaysStripKey(key string) bool {
	switch key {
	case "usage_semantic",
		"usage_source",
		"billing_usage",
		"claude_usage",
		"anthropic_usage":
		return true
	default:
		return strings.HasPrefix(key, "claude_cache_creation_")
	}
}

func isJSONNullBytes(raw []byte) bool {
	return len(raw) == 4 && raw[0] == 'n' && raw[1] == 'u' && raw[2] == 'l' && raw[3] == 'l'
}

func sanitizeChatCompletionUsageObject(usageRaw []byte) ([]byte, bool) {
	if len(usageRaw) < 2 || usageRaw[0] != '{' || usageRaw[len(usageRaw)-1] != '}' {
		return usageRaw, false
	}

	var (
		membersBuf           [16]chatUsageMember
		members              = membersBuf[:0]
		promptTokens         int64
		promptTokensValid    bool
		completionTokens     int64
		completionTokensOK   bool
		totalTokens          int64
		totalTokensValid     bool
		hasPromptDetails     bool
		hasCompletionDetails bool
	)
	walkOK := jsonForEachMemberSpanAllowEscapes(usageRaw, 0, len(usageRaw), func(key string, valStart, valEnd, keyStart, keyEnd int) bool {
		members = append(members, chatUsageMember{
			key:      key,
			keyStart: keyStart,
			keyEnd:   keyEnd,
			valStart: valStart,
			valEnd:   valEnd,
		})
		val := usageRaw[valStart:valEnd]
		switch key {
		case "prompt_tokens":
			promptTokens, promptTokensValid = parseJSONNonNegInt(val)
		case "completion_tokens":
			completionTokens, completionTokensOK = parseJSONNonNegInt(val)
		case "total_tokens":
			totalTokens, totalTokensValid = parseJSONNonNegInt(val)
		case "prompt_tokens_details":
			hasPromptDetails = len(val) >= 2 && val[0] == '{'
		case "completion_tokens_details":
			hasCompletionDetails = len(val) >= 2 && val[0] == '{'
		}
		return true
	})
	if !walkOK || len(members) == 0 {
		return usageRaw, false
	}

	var (
		changed  bool
		dropBuf  [16]bool
		drop     []bool
		replBuf  [16][]byte
		replaced [][]byte
	)
	if len(members) <= len(dropBuf) {
		drop = dropBuf[:len(members)]
		replaced = replBuf[:len(members)]
	} else {
		drop = make([]bool, len(members))
		replaced = make([][]byte, len(members))
	}

	for i, m := range members {
		val := usageRaw[m.valStart:m.valEnd]
		switch {
		case isChatUsageAlwaysStripKey(m.key):
			drop[i] = true
			changed = true
		case m.key == "input_tokens" && (promptTokensValid || isJSONNullBytes(val)):
			drop[i] = true
			changed = true
		case m.key == "output_tokens" && (completionTokensOK || isJSONNullBytes(val)):
			drop[i] = true
			changed = true
		case m.key == "input_tokens_details" && (promptTokensValid || hasPromptDetails || isJSONNullBytes(val)):
			drop[i] = true
			changed = true
		case m.key == "output_tokens_details" && (completionTokensOK || hasCompletionDetails || isJSONNullBytes(val)):
			drop[i] = true
			changed = true
		case m.key == "prompt_tokens_details" && promptTokensValid && len(val) >= 2 && val[0] == '{':
			if next, did := normalizePromptTokensDetailsTextTokens(val, promptTokens); did {
				replaced[i] = next
				changed = true
			}
		case m.key == "completion_tokens_details" && completionTokensOK && len(val) >= 2 && val[0] == '{':
			if next, did := normalizeCompletionTokensDetailsTextTokens(val, promptTokens, promptTokensValid, completionTokens, totalTokens, totalTokensValid); did {
				replaced[i] = next
				changed = true
			}
		}
	}
	if !changed {
		return usageRaw, false
	}

	var buf bytes.Buffer
	buf.Grow(len(usageRaw))
	_ = buf.WriteByte('{')
	wrote := false
	for i, m := range members {
		if drop[i] {
			continue
		}
		if wrote {
			_ = buf.WriteByte(',')
		}
		wrote = true
		_, _ = buf.Write(usageRaw[m.keyStart:m.keyEnd])
		_ = buf.WriteByte(':')
		if replaced[i] != nil {
			_, _ = buf.Write(replaced[i])
		} else {
			_, _ = buf.Write(usageRaw[m.valStart:m.valEnd])
		}
	}
	_ = buf.WriteByte('}')
	return buf.Bytes(), true
}

func normalizePromptTokensDetailsTextTokens(detailsRaw []byte, promptTokens int64) ([]byte, bool) {
	if len(detailsRaw) < 2 || detailsRaw[0] != '{' || detailsRaw[len(detailsRaw)-1] != '}' {
		return detailsRaw, false
	}
	if !bytes.Contains(detailsRaw, chatUsageTriggerTextTokensBytes) && !bytes.Contains(detailsRaw, chatUsageUnicodeEscapeBytes) {
		return detailsRaw, false
	}

	var (
		membersBuf    [12]chatUsageMember
		members       = membersBuf[:0]
		cached        int64
		audio         int64
		image         int64
		video         int64
		cacheWrite    int64
		cacheCreation int64
		textCount     int
		lastTextIdx   = -1
		textVal       int64
		textValValid  bool
	)
	walkOK := jsonForEachMemberSpanAllowEscapes(detailsRaw, 0, len(detailsRaw), func(key string, valStart, valEnd, keyStart, keyEnd int) bool {
		idx := len(members)
		members = append(members, chatUsageMember{
			key:      key,
			keyStart: keyStart,
			keyEnd:   keyEnd,
			valStart: valStart,
			valEnd:   valEnd,
		})
		val := detailsRaw[valStart:valEnd]
		switch key {
		case "text_tokens":
			textCount++
			lastTextIdx = idx
			textVal, textValValid = parseJSONNonNegInt(val)
		case "cached_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				cached = v
			} else {
				cached = 0
			}
		case "audio_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				audio = v
			} else {
				audio = 0
			}
		case "image_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				image = v
			} else {
				image = 0
			}
		case "video_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				video = v
			} else {
				video = 0
			}
		case "cache_write_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				cacheWrite = v
			} else {
				cacheWrite = 0
			}
		case "cache_creation_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				cacheCreation = v
			} else {
				cacheCreation = 0
			}
		}
		return true
	})
	if !walkOK || textCount == 0 {
		return detailsRaw, false
	}

	cacheWriteEff := cacheWrite
	if cacheCreation > cacheWriteEff {
		cacheWriteEff = cacheCreation
	}
	if textCount == 1 && textValValid {
		if nonNegSumEquals(promptTokens, textVal, cached, audio, image, video) {
			return detailsRaw, false
		}
		if cacheWriteEff > 0 && nonNegSumEquals(promptTokens, textVal, cached, audio, image, video, cacheWriteEff) {
			return detailsRaw, false
		}
	}

	normalized := nonNegSubClamped(promptTokens, cached, audio, image, video)
	if textCount == 1 && textValValid && textVal == normalized {
		return detailsRaw, false
	}
	return rewriteDetailsTextTokens(detailsRaw, members, lastTextIdx, normalized), true
}

func normalizeCompletionTokensDetailsTextTokens(
	detailsRaw []byte,
	promptTokens int64,
	promptTokensValid bool,
	completionTokens int64,
	totalTokens int64,
	totalTokensValid bool,
) ([]byte, bool) {
	if len(detailsRaw) < 2 || detailsRaw[0] != '{' || detailsRaw[len(detailsRaw)-1] != '}' {
		return detailsRaw, false
	}
	if !bytes.Contains(detailsRaw, chatUsageTriggerTextTokensBytes) && !bytes.Contains(detailsRaw, chatUsageUnicodeEscapeBytes) {
		return detailsRaw, false
	}

	var (
		membersBuf   [12]chatUsageMember
		members      = membersBuf[:0]
		reasoning    int64
		audio        int64
		image        int64
		acceptedPred int64
		rejectedPred int64
		safety       int64
		textCount    int
		lastTextIdx  = -1
		textVal      int64
		textValValid bool
	)
	walkOK := jsonForEachMemberSpanAllowEscapes(detailsRaw, 0, len(detailsRaw), func(key string, valStart, valEnd, keyStart, keyEnd int) bool {
		idx := len(members)
		members = append(members, chatUsageMember{
			key:      key,
			keyStart: keyStart,
			keyEnd:   keyEnd,
			valStart: valStart,
			valEnd:   valEnd,
		})
		val := detailsRaw[valStart:valEnd]
		switch key {
		case "text_tokens":
			textCount++
			lastTextIdx = idx
			textVal, textValValid = parseJSONNonNegInt(val)
		case "reasoning_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				reasoning = v
			} else {
				reasoning = 0
			}
		case "audio_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				audio = v
			} else {
				audio = 0
			}
		case "image_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				image = v
			} else {
				image = 0
			}
		case "accepted_prediction_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				acceptedPred = v
			} else {
				acceptedPred = 0
			}
		case "rejected_prediction_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				rejectedPred = v
			} else {
				rejectedPred = 0
			}
		case "safety_tokens":
			if v, ok := parseJSONNonNegInt(val); ok {
				safety = v
			} else {
				safety = 0
			}
		}
		return true
	})
	if !walkOK || textCount == 0 {
		return detailsRaw, false
	}

	foldedReasoning := reasoning
	if reasoning > 0 {
		if promptTokensValid && totalTokensValid && totalTokens > 0 {
			indep := xai.IncludeIndependentReasoningTokens(promptTokens, completionTokens, totalTokens, reasoning) - completionTokens
			if indep > 0 {
				if indep >= reasoning {
					foldedReasoning = 0
				} else {
					foldedReasoning = reasoning - indep
				}
			}
		} else if reasoning > completionTokens {
			foldedReasoning = 0
		}
	}

	if textCount == 1 && textValValid {
		if nonNegSumEquals(completionTokens, textVal, foldedReasoning, audio, image) {
			return detailsRaw, false
		}
		if (acceptedPred > 0 || rejectedPred > 0 || safety > 0) &&
			nonNegSumEquals(completionTokens, textVal, foldedReasoning, audio, image, acceptedPred, rejectedPred, safety) {
			return detailsRaw, false
		}
		// When total_tokens is absent, preserve positive text_tokens that already
		// conserves completion_tokens excluding reasoning_tokens (xAI-style relay).
		if !totalTokensValid && textVal > 0 && reasoning > 0 &&
			nonNegSumEquals(completionTokens, textVal, audio, image) {
			return detailsRaw, false
		}
	}

	normalized := nonNegSubClamped(completionTokens, foldedReasoning, audio, image, acceptedPred, rejectedPred, safety)
	if textCount == 1 && textValValid && textVal == normalized {
		return detailsRaw, false
	}
	return rewriteDetailsTextTokens(detailsRaw, members, lastTextIdx, normalized), true
}

func rewriteDetailsTextTokens(detailsRaw []byte, members []chatUsageMember, keepTextIdx int, normalized int64) []byte {
	var numBuf [24]byte
	numBytes := strconv.AppendInt(numBuf[:0], normalized, 10)

	var buf bytes.Buffer
	buf.Grow(len(detailsRaw) + len(numBytes))
	_ = buf.WriteByte('{')
	wrote := false
	for i, m := range members {
		if m.key == "text_tokens" && i != keepTextIdx {
			continue
		}
		if wrote {
			_ = buf.WriteByte(',')
		}
		wrote = true
		_, _ = buf.Write(detailsRaw[m.keyStart:m.keyEnd])
		_ = buf.WriteByte(':')
		if i == keepTextIdx {
			_, _ = buf.Write(numBytes)
		} else {
			_, _ = buf.Write(detailsRaw[m.valStart:m.valEnd])
		}
	}
	_ = buf.WriteByte('}')
	return buf.Bytes()
}

func parseJSONNonNegInt(raw []byte) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	allDigits := true
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		v, err := strconv.ParseInt(jsonView(raw), 10, 64)
		if err != nil || v < 0 {
			return 0, false
		}
		return v, true
	}
	r := gjson.ParseBytes(raw)
	if r.Type != gjson.Number {
		return 0, false
	}
	v := r.Int()
	if v < 0 || float64(v) != r.Float() {
		return 0, false
	}
	return v, true
}

func nonNegSumEquals(target int64, parts ...int64) bool {
	if target < 0 {
		return false
	}
	rem := target
	for _, p := range parts {
		if p < 0 || p > rem {
			return false
		}
		rem -= p
	}
	return rem == 0
}

func nonNegSubClamped(total int64, parts ...int64) int64 {
	if total <= 0 {
		return 0
	}
	rem := total
	for _, p := range parts {
		if p <= 0 {
			continue
		}
		if p >= rem {
			return 0
		}
		rem -= p
	}
	return rem
}
