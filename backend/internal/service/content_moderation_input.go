package service

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"

	"github.com/tidwall/gjson"
)

func ExtractContentModerationText(protocol string, body []byte) string {
	return ExtractContentModerationInput(protocol, body).Text
}

func ExtractContentModerationInput(protocol string, body []byte) ContentModerationInput {
	return extractContentModerationInput(protocol, body, true)
}

// Keyword checks share semantic moderation's current-user boundaries, but must
// inspect client-supplied reminder blocks as ordinary user text.
func extractContentModerationKeywordText(protocol string, body []byte) string {
	return extractContentModerationInput(protocol, body, false).Text
}

type moderationTextCollector struct {
	filterReminders bool
	depthExceeded   *bool
}

func (collector moderationTextCollector) markDepthExceeded() {
	if collector.depthExceeded != nil {
		*collector.depthExceeded = true
	}
}

type moderationTopFields struct {
	messages    jsonSpan
	hasMessages bool
	input       jsonSpan
	hasInput    bool
	contents    jsonSpan
	hasContents bool
	prompt      jsonSpan
	hasPrompt   bool
	images      jsonSpan
	hasImages   bool
}

// scanModerationTopFields locates only the top-level fields needed by protocol
// in a single zero-copy, zero-allocation pass. It returns ok=false on escaped
// top-level keys, non-object roots, or malformed framing so callers fall back
// cleanly to gjson.
func scanModerationTopFields(body []byte, protocol string, includeImagesField bool) (moderationTopFields, bool) {
	objStart, objEnd, ok := trimJSONObjectBounds(body)
	if !ok {
		return moderationTopFields{}, false
	}
	var fields moderationTopFields
	walkOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, vs, ve, _, _ int) bool {
		switch protocol {
		case ContentModerationProtocolAnthropicMessages, ContentModerationProtocolOpenAIChat:
			if key == "messages" && !fields.hasMessages {
				fields.messages = jsonSpan{start: vs, end: ve}
				fields.hasMessages = true
				return false
			}
		case ContentModerationProtocolOpenAIResponses:
			if key == "input" && !fields.hasInput {
				fields.input = jsonSpan{start: vs, end: ve}
				fields.hasInput = true
				return false
			}
		case ContentModerationProtocolGemini:
			if key == "contents" && !fields.hasContents {
				fields.contents = jsonSpan{start: vs, end: ve}
				fields.hasContents = true
				return false
			}
		case ContentModerationProtocolOpenAIImages:
			if key == "prompt" && !fields.hasPrompt {
				fields.prompt = jsonSpan{start: vs, end: ve}
				fields.hasPrompt = true
				if !includeImagesField || fields.hasImages {
					return false
				}
			} else if includeImagesField && key == "images" && !fields.hasImages {
				fields.images = jsonSpan{start: vs, end: ve}
				fields.hasImages = true
				if fields.hasPrompt {
					return false
				}
			}
		default:
			switch key {
			case "input":
				if !fields.hasInput {
					fields.input = jsonSpan{start: vs, end: ve}
					fields.hasInput = true
				}
			case "messages":
				if !fields.hasMessages {
					fields.messages = jsonSpan{start: vs, end: ve}
					fields.hasMessages = true
				}
			case "contents":
				if !fields.hasContents {
					fields.contents = jsonSpan{start: vs, end: ve}
					fields.hasContents = true
				}
			}
			if fields.hasInput && fields.hasMessages && fields.hasContents {
				return false
			}
		}
		return true
	})
	if !walkOK {
		return moderationTopFields{}, false
	}
	return fields, true
}

func findLastArrayElementSpan(body []byte, arr jsonSpan) (last jsonSpan, found bool, ok bool) {
	if !arr.valid() || body[arr.start] != '[' {
		return jsonSpan{}, false, true
	}
	walkOK := jsonForEachElementSpan(body, arr.start, arr.end, func(es, ee int) bool {
		last = jsonSpan{start: es, end: ee}
		found = true
		return true
	})
	if !walkOK {
		return jsonSpan{}, false, false
	}
	return last, found, true
}

func collectArrayElementSpans(body []byte, arr jsonSpan, dst []jsonSpan) ([]jsonSpan, bool) {
	if !arr.valid() || body[arr.start] != '[' {
		return dst, true
	}
	walkOK := jsonForEachElementSpan(body, arr.start, arr.end, func(es, ee int) bool {
		dst = append(dst, jsonSpan{start: es, end: ee})
		return true
	})
	if !walkOK {
		return nil, false
	}
	return dst, true
}

// responsesSpanMayBeDisplayUser quickly rules out non-user / non-message
// Responses items (assistant/system/tool/developer, function_call,
// function_call_output, reasoning, etc.) without allocating or invoking gjson.
// Returns true whenever the span might be a displayable user turn or carries
// escaped keys requiring gjson evaluation.
func responsesSpanMayBeDisplayUser(body []byte, start, end int) bool {
	if end <= start || body[start] != '{' {
		return false
	}
	var roleSpan, typeSpan jsonSpan
	var hasRole, hasType bool
	walkOK := jsonForEachMemberSpan(body, start, end, func(key string, vs, ve, _, _ int) bool {
		if key == "role" && !hasRole {
			roleSpan = jsonSpan{start: vs, end: ve}
			hasRole = true
			if hasType {
				return false
			}
		} else if key == "type" && !hasType {
			typeSpan = jsonSpan{start: vs, end: ve}
			hasType = true
			if hasRole {
				return false
			}
		}
		return true
	})
	if !walkOK {
		return true
	}
	if hasRole {
		roleRaw := jsonView(body[roleSpan.start:roleSpan.end])
		if len(roleRaw) >= 2 && roleRaw[0] == '"' && strings.IndexByte(roleRaw, '\\') < 0 {
			role := strings.TrimSpace(roleRaw[1 : len(roleRaw)-1])
			if asciiEqualFoldStr(role, "assistant") ||
				asciiEqualFoldStr(role, "system") ||
				asciiEqualFoldStr(role, "tool") ||
				asciiEqualFoldStr(role, "developer") {
				return false
			}
		}
	}
	if hasType {
		typeRaw := jsonView(body[typeSpan.start:typeSpan.end])
		if len(typeRaw) >= 2 && typeRaw[0] == '"' && strings.IndexByte(typeRaw, '\\') < 0 {
			typ := strings.TrimSpace(typeRaw[1 : len(typeRaw)-1])
			if typ != "" && !asciiEqualFoldStr(typ, "message") && !asciiEqualFoldStr(typ, "input_text") {
				return false
			}
		}
	}
	return true
}

func extractContentModerationInput(protocol string, body []byte, filterReminders bool) ContentModerationInput {
	var depthExceeded bool
	collector := moderationTextCollector{filterReminders: filterReminders, depthExceeded: &depthExceeded}
	if len(body) == 0 || !validJSON(body) {
		return ContentModerationInput{}
	}
	var parts []string
	var images []string
	if protocol == ContentModerationProtocolTypeSafeSystemOne {
		// System One carries no client-harness reminder blocks, so a literal
		// <system-reminder> is ordinary user text and must never be skipped.
		moderationTextCollector{depthExceeded: &depthExceeded}.collectSystemOneInput(body, &parts)
	} else if fields, ok := scanModerationTopFields(body, protocol, true); ok {
		switch protocol {
		case ContentModerationProtocolAnthropicMessages:
			if fields.hasMessages {
				collector.collectLastAnthropicUserMessageSpan(body, fields.messages, &parts, &images)
			}
		case ContentModerationProtocolOpenAIChat:
			if fields.hasMessages {
				collector.collectLastRoleMessageSpan(body, fields.messages, "user", &parts, &images)
			}
		case ContentModerationProtocolOpenAIResponses:
			if fields.hasInput {
				collector.collectLastResponsesInputSpan(body, fields.input, &parts, &images)
			}
		case ContentModerationProtocolGemini:
			if fields.hasContents {
				collector.collectLastGeminiContentSpan(body, fields.contents, &parts, &images)
			}
		case ContentModerationProtocolOpenAIImages:
			if fields.hasPrompt {
				collector.addModerationText(&parts, gjson.Parse(jsonView(body[fields.prompt.start:fields.prompt.end])).String())
			}
			if fields.hasImages {
				collector.collectContentValue(gjson.Parse(jsonView(body[fields.images.start:fields.images.end])), &parts, &images)
			}
		default:
			if fields.hasInput {
				collector.collectLastResponsesInputSpan(body, fields.input, &parts, &images)
			}
			if fields.hasMessages {
				collector.collectLastRoleMessageSpan(body, fields.messages, "user", &parts, &images)
			}
			if fields.hasContents {
				collector.collectLastGeminiContentSpan(body, fields.contents, &parts, &images)
			}
		}
	} else {
		root := parseRawJSONView(body)
		switch protocol {
		case ContentModerationProtocolAnthropicMessages:
			collector.collectLastAnthropicUserMessage(root.Get("messages"), &parts, &images)
		case ContentModerationProtocolOpenAIChat:
			collector.collectLastRoleMessage(root.Get("messages"), "user", &parts, &images)
		case ContentModerationProtocolOpenAIResponses:
			collector.collectLastResponsesInput(root.Get("input"), &parts, &images)
		case ContentModerationProtocolGemini:
			collector.collectLastGeminiContent(root.Get("contents"), &parts, &images)
		case ContentModerationProtocolOpenAIImages:
			collector.addModerationText(&parts, root.Get("prompt").String())
			collector.collectContentValue(root.Get("images"), &parts, &images)
		default:
			collector.collectLastResponsesInput(root.Get("input"), &parts, &images)
			collector.collectLastRoleMessage(root.Get("messages"), "user", &parts, &images)
			collector.collectLastGeminiContent(root.Get("contents"), &parts, &images)
		}
	}
	text := normalizeContentModerationText(strings.Join(parts, "\n"))
	if text != "" {
		text = strings.Clone(text)
	}
	out := ContentModerationInput{
		Text:          text,
		Images:        normalizeModerationImages(images),
		DepthExceeded: depthExceeded,
	}
	if filterReminders {
		out.Normalize()
	}
	return out
}

// collectSystemOneInput moderates every client-controlled text of a System One
// request: question IDs, every question field except the validated type,
// unknown top-level extension fields, and the evaluated state. Object keys are
// sent to Jev as part of the JSON, so they are moderated like values.
func (collector moderationTextCollector) collectSystemOneInput(body []byte, parts *[]string) {
	root := parseRawJSONView(body)
	questions := root.Get("questions")
	if !questions.IsObject() {
		collector.collectSystemOneText(questions, parts)
	}
	questions.ForEach(func(id, question gjson.Result) bool {
		collector.addModerationText(parts, id.String())
		if !question.IsObject() {
			collector.collectSystemOneText(question, parts)
			return true
		}
		question.ForEach(func(field, value gjson.Result) bool {
			switch field.String() {
			case "type":
				return true
			case "instructions", "criteria":
			default:
				collector.addModerationText(parts, field.String())
			}
			collector.collectSystemOneText(value, parts)
			return true
		})
		return true
	})
	root.ForEach(func(field, value gjson.Result) bool {
		switch field.String() {
		case "model", "stream", "state", "questions":
			return true
		}
		collector.addModerationText(parts, field.String())
		collector.collectSystemOneText(value, parts)
		return true
	})
	collector.collectSystemOneText(root.Get("state"), parts)
}

const maxContentModerationJSONWalkDepth = 64

func (collector moderationTextCollector) collectSystemOneText(value gjson.Result, parts *[]string) {
	collector.collectSystemOneTextDepth(value, parts, 0)
}

func (collector moderationTextCollector) collectSystemOneTextDepth(value gjson.Result, parts *[]string, depth int) {
	if !value.Exists() {
		return
	}
	if depth >= maxContentModerationJSONWalkDepth {
		collector.markDepthExceeded()
		return
	}
	switch {
	case value.Type == gjson.String:
		collector.addModerationText(parts, value.String())
	case value.IsArray():
		value.ForEach(func(_, child gjson.Result) bool {
			collector.collectSystemOneTextDepth(child, parts, depth+1)
			return true
		})
	case value.IsObject():
		value.ForEach(func(key, child gjson.Result) bool {
			collector.addModerationText(parts, key.String())
			collector.collectSystemOneTextDepth(child, parts, depth+1)
			return true
		})
	}
}

func (collector moderationTextCollector) collectLastRoleMessageSpan(body []byte, span jsonSpan, role string, parts *[]string, images *[]string) {
	if !span.valid() || body[span.start] != '[' {
		return
	}
	lastSpan, found, ok := findLastArrayElementSpan(body, span)
	if !ok {
		collector.collectLastRoleMessage(gjson.Parse(jsonView(body[span.start:span.end])), role, parts, images)
		return
	}
	if !found {
		return
	}
	collector.collectLastRoleMessageItem(gjson.Parse(jsonView(body[lastSpan.start:lastSpan.end])), role, parts, images)
}

func (collector moderationTextCollector) collectLastRoleMessage(messages gjson.Result, role string, parts *[]string, images *[]string) {
	if !messages.IsArray() {
		return
	}
	array := messages.Array()
	if len(array) == 0 {
		return
	}
	collector.collectLastRoleMessageItem(array[len(array)-1], role, parts, images)
}

func (collector moderationTextCollector) collectLastRoleMessageItem(last gjson.Result, role string, parts *[]string, images *[]string) {
	if strings.ToLower(strings.TrimSpace(last.Get("role").String())) != role {
		return
	}
	var candidate []string
	var candidateImages []string
	collector.collectContentValue(last.Get("content"), &candidate, &candidateImages)
	if normalizeContentModerationText(strings.Join(candidate, "\n")) == "" && len(candidateImages) == 0 {
		return
	}
	*parts = append(*parts, candidate...)
	*images = append(*images, candidateImages...)
}

func (collector moderationTextCollector) collectLastAnthropicUserMessageSpan(body []byte, span jsonSpan, parts *[]string, images *[]string) {
	if !span.valid() || body[span.start] != '[' {
		return
	}
	var spanBack [128]jsonSpan
	spans, ok := collectArrayElementSpans(body, span, spanBack[:0])
	if !ok {
		collector.collectLastAnthropicUserMessage(gjson.Parse(jsonView(body[span.start:span.end])), parts, images)
		return
	}
	for i := len(spans) - 1; i >= 0; i-- {
		item := gjson.Parse(jsonView(body[spans[i].start:spans[i].end]))
		role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
		if role == "system" {
			continue
		}
		if role != "user" {
			return
		}
		var candidate []string
		var candidateImages []string
		collector.collectAnthropicUserContentValue(item.Get("content"), &candidate, &candidateImages)
		if normalizeContentModerationText(strings.Join(candidate, "\n")) == "" && len(candidateImages) == 0 {
			return
		}
		*parts = append(*parts, candidate...)
		*images = append(*images, candidateImages...)
		return
	}
}

func (collector moderationTextCollector) collectLastAnthropicUserMessage(messages gjson.Result, parts *[]string, images *[]string) {
	if !messages.IsArray() {
		return
	}
	array := messages.Array()
	if len(array) == 0 {
		return
	}
	// Anthropic requests may append a system message after the user turn. It
	// does not represent a new model/tool turn, so retain the latest user
	// content while continuing to reject assistant/tool-ended loops.
	lastUser := len(array) - 1
	for lastUser >= 0 && strings.ToLower(strings.TrimSpace(array[lastUser].Get("role").String())) == "system" {
		lastUser--
	}
	if lastUser < 0 || strings.ToLower(strings.TrimSpace(array[lastUser].Get("role").String())) != "user" {
		return
	}
	var candidate []string
	var candidateImages []string
	collector.collectAnthropicUserContentValue(array[lastUser].Get("content"), &candidate, &candidateImages)
	if normalizeContentModerationText(strings.Join(candidate, "\n")) == "" && len(candidateImages) == 0 {
		return
	}
	*parts = append(*parts, candidate...)
	*images = append(*images, candidateImages...)
}

func (collector moderationTextCollector) collectAnthropicUserContentValue(value gjson.Result, parts *[]string, images *[]string) {
	collector.collectAnthropicUserContentValueDepth(value, parts, images, 0)
}

func (collector moderationTextCollector) collectAnthropicUserContentValueDepth(value gjson.Result, parts *[]string, images *[]string, depth int) {
	if !value.Exists() {
		return
	}
	if depth >= maxContentModerationJSONWalkDepth {
		collector.markDepthExceeded()
		return
	}
	switch {
	case value.Type == gjson.String:
		if !collector.filterReminders || !isAnthropicSystemReminderText(value.String()) {
			collector.addModerationText(parts, value.String())
		}
	case value.IsArray():
		value.ForEach(func(_, item gjson.Result) bool {
			collector.collectAnthropicUserContentValueDepth(item, parts, images, depth+1)
			return true
		})
	case value.IsObject():
		typ := strings.ToLower(strings.TrimSpace(value.Get("type").String()))
		switch typ {
		case "", "text", "input_text", "message":
			if value.Get("text").Exists() && (!collector.filterReminders || !isAnthropicSystemReminderText(value.Get("text").String())) {
				collector.addModerationText(parts, value.Get("text").String())
			}
			if value.Get("content").Exists() {
				collector.collectAnthropicUserContentValueDepth(value.Get("content"), parts, images, depth+1)
			}
		case "image_url", "input_image", "image":
			collector.collectContentValueDepth(value, parts, images, depth)
		}
	}
}

func isAnthropicSystemReminderText(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), "<system-reminder>")
}

func (collector moderationTextCollector) collectResponsesItem(item gjson.Result, parts *[]string, images *[]string) {
	collector.collectContentValue(item.Get("content"), parts, images)
	if item.Get("type").String() == "input_text" || item.Get("text").Exists() {
		collector.collectContentValue(item, parts, images)
	}
}

func (collector moderationTextCollector) collectLastResponsesInputSpan(body []byte, span jsonSpan, parts *[]string, images *[]string) {
	if !span.valid() {
		return
	}
	switch body[span.start] {
	case '"':
		collector.addModerationText(parts, gjson.Parse(jsonView(body[span.start:span.end])).String())
	case '[':
		var spanBack [128]jsonSpan
		spans, ok := collectArrayElementSpans(body, span, spanBack[:0])
		if !ok {
			collector.collectLastResponsesInput(gjson.Parse(jsonView(body[span.start:span.end])), parts, images)
			return
		}
		if len(spans) == 0 {
			return
		}
		for i := len(spans) - 1; i >= 0; i-- {
			item := gjson.Parse(jsonView(body[spans[i].start:spans[i].end]))
			if isResponsesNonTurnItem(item) {
				continue
			}
			if collector.isResponsesUserTextItem(item) {
				collector.collectResponsesItem(item, parts, images)
			}
			return
		}
	case '{':
		item := gjson.Parse(jsonView(body[span.start:span.end]))
		if collector.isResponsesUserTextItem(item) {
			collector.collectResponsesItem(item, parts, images)
		}
	}
}

// collectLastResponsesDisplayOrStrictSpan handles Responses display extraction
// (backtracking to the latest user item, falling back to the strict last item)
// in a single zero-copy scan of the input array.
func (collector moderationTextCollector) collectLastResponsesDisplayOrStrictSpan(body []byte, span jsonSpan, parts *[]string, images *[]string) {
	if !span.valid() {
		return
	}
	switch body[span.start] {
	case '"':
		collector.addModerationText(parts, gjson.Parse(jsonView(body[span.start:span.end])).String())
	case '[':
		var spanBack [128]jsonSpan
		spans, ok := collectArrayElementSpans(body, span, spanBack[:0])
		if !ok {
			input := gjson.Parse(jsonView(body[span.start:span.end]))
			collector.collectLastResponsesUserTurnForDisplay(input, parts, images)
			if strings.TrimSpace(strings.Join(*parts, "\n\n")) == "" && len(*images) == 0 {
				collector.collectLastResponsesInput(input, parts, images)
			}
			return
		}
		if len(spans) == 0 {
			return
		}
		for i := len(spans) - 1; i >= 0; i-- {
			es, ee := spans[i].start, spans[i].end
			if !responsesSpanMayBeDisplayUser(body, es, ee) {
				continue
			}
			item := gjson.Parse(jsonView(body[es:ee]))
			if !collector.isResponsesDisplayUserItem(item) {
				continue
			}
			collector.collectResponsesItem(item, parts, images)
			if normalizeContentModerationText(strings.Join(*parts, "\n")) != "" || len(*images) > 0 {
				return
			}
		}
		// 回溯不到 user 条目时，与 collectLastResponsesInputSpan 保持一致：
		// 倒序跳过尾随非对话条目（configuration_update/system/developer）后仅检查末条对话项。
		for i := len(spans) - 1; i >= 0; i-- {
			last := gjson.Parse(jsonView(body[spans[i].start:spans[i].end]))
			if isResponsesNonTurnItem(last) {
				continue
			}
			if collector.isResponsesUserTextItem(last) {
				collector.collectResponsesItem(last, parts, images)
			}
			return
		}
	case '{':
		item := gjson.Parse(jsonView(body[span.start:span.end]))
		if collector.isResponsesDisplayUserItem(item) {
			collector.collectResponsesItem(item, parts, images)
			if strings.TrimSpace(strings.Join(*parts, "\n\n")) != "" || len(*images) > 0 {
				return
			}
		}
		if collector.isResponsesUserTextItem(item) {
			collector.collectResponsesItem(item, parts, images)
		}
	}
}

func (collector moderationTextCollector) collectLastResponsesInput(input gjson.Result, parts *[]string, images *[]string) {
	switch {
	case !input.Exists():
		return
	case input.Type == gjson.String:
		collector.addModerationText(parts, input.String())
	case input.IsArray():
		last, ok := lastResponsesTurnItem(input)
		if !ok {
			return
		}
		if !collector.isResponsesUserTextItem(last) {
			return
		}
		collector.collectResponsesItem(last, parts, images)
	case input.IsObject():
		if collector.isResponsesUserTextItem(input) {
			collector.collectResponsesItem(input, parts, images)
		}
	}
}

// lastResponsesTurnItem returns the last input item that belongs to the
// conversation turn. Codex appends a configuration_update item after the user
// message, and clients may append system/developer messages; neither starts a
// new model/tool turn, so they must not hide the latest user input. Requests
// that end with assistant output or tool items are still returned as-is.
func lastResponsesTurnItem(input gjson.Result) (gjson.Result, bool) {
	var last gjson.Result
	var found bool
	input.ForEach(func(_, item gjson.Result) bool {
		if isResponsesNonTurnItem(item) {
			return true
		}
		last = item
		found = true
		return true
	})
	return last, found
}

func isResponsesNonTurnItem(item gjson.Result) bool {
	if strings.ToLower(strings.TrimSpace(item.Get("type").String())) == responsesConfigurationUpdate {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(item.Get("role").String())) {
	case "system", "developer":
		return true
	}
	return false
}

func (collector moderationTextCollector) isResponsesUserTextItem(item gjson.Result) bool {
	role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
	if role == "user" {
		return collector.responseItemHasModerationText(item)
	}
	if role != "" {
		return false
	}
	return collector.responseItemHasModerationText(item)
}

// collectLastResponsesUserTurnForDisplay 只用于风控详情展示：从数组尾部向前
// 回溯到最近一条真正的 user 文本。语义审核仍然只用严格末条判定，避免把旧
// 轮次重新送入审核。
func (collector moderationTextCollector) collectLastResponsesUserTurnForDisplay(input gjson.Result, parts *[]string, images *[]string) {
	switch {
	case !input.Exists():
		return
	case input.Type == gjson.String:
		collector.addModerationText(parts, input.String())
	case input.IsArray():
		array := input.Array()
		for i := len(array) - 1; i >= 0; i-- {
			if !collector.isResponsesDisplayUserItem(array[i]) {
				continue
			}
			collector.collectContentValue(array[i].Get("content"), parts, images)
			if array[i].Get("type").String() == "input_text" || array[i].Get("text").Exists() {
				collector.collectContentValue(array[i], parts, images)
			}
			if normalizeContentModerationText(strings.Join(*parts, "\n")) != "" || len(*images) > 0 {
				return
			}
		}
	case input.IsObject():
		if collector.isResponsesDisplayUserItem(input) {
			collector.collectContentValue(input.Get("content"), parts, images)
			if input.Get("type").String() == "input_text" || input.Get("text").Exists() {
				collector.collectContentValue(input, parts, images)
			}
		}
	}
}

// isResponsesDisplayUserItem 判定条目是否可能是用户本轮输入。仅用于展示回溯：
// 明确非 user 的 role 一律跳过；function_call_output / reasoning / summary
// 等非 message 类型即使带 text 字段也不是用户输入。
func (collector moderationTextCollector) isResponsesDisplayUserItem(item gjson.Result) bool {
	role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
	if role == "assistant" || role == "system" || role == "tool" || role == "developer" {
		return false
	}
	typ := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
	switch typ {
	case "", "message", "input_text":
	default:
		return false
	}
	return collector.responseItemHasModerationText(item)
}

func (collector moderationTextCollector) responseItemHasModerationText(item gjson.Result) bool {
	var parts []string
	var images []string
	collector.collectContentValue(item.Get("content"), &parts, &images)
	if item.Get("type").String() == "input_text" || item.Get("text").Exists() {
		collector.collectContentValue(item, &parts, &images)
	}
	return normalizeContentModerationText(strings.Join(parts, "\n")) != "" || len(images) > 0
}

func (collector moderationTextCollector) collectLastGeminiContentSpan(body []byte, span jsonSpan, parts *[]string, images *[]string) {
	if !span.valid() || body[span.start] != '[' {
		return
	}
	lastSpan, found, ok := findLastArrayElementSpan(body, span)
	if !ok {
		collector.collectLastGeminiContent(gjson.Parse(jsonView(body[span.start:span.end])), parts, images)
		return
	}
	if !found {
		return
	}
	collector.collectLastGeminiContentItem(gjson.Parse(jsonView(body[lastSpan.start:lastSpan.end])), parts, images)
}

func (collector moderationTextCollector) collectLastGeminiContent(contents gjson.Result, parts *[]string, images *[]string) {
	if !contents.IsArray() {
		return
	}
	array := contents.Array()
	if len(array) == 0 {
		return
	}
	collector.collectLastGeminiContentItem(array[len(array)-1], parts, images)
}

func (collector moderationTextCollector) collectLastGeminiContentItem(last gjson.Result, parts *[]string, images *[]string) {
	role := strings.ToLower(strings.TrimSpace(last.Get("role").String()))
	if role != "" && role != "user" {
		return
	}
	var candidate []string
	var candidateImages []string
	if arr := last.Get("parts"); arr.IsArray() {
		arr.ForEach(func(_, part gjson.Result) bool {
			collector.addModerationText(&candidate, part.Get("text").String())
			addGeminiModerationImage(&candidateImages, part)
			return true
		})
	}
	if normalizeContentModerationText(strings.Join(candidate, "\n")) == "" && len(candidateImages) == 0 {
		return
	}
	*parts = append(*parts, candidate...)
	*images = append(*images, candidateImages...)
}

func (collector moderationTextCollector) collectContentValue(value gjson.Result, parts *[]string, images *[]string) {
	collector.collectContentValueDepth(value, parts, images, 0)
}

func (collector moderationTextCollector) collectContentValueDepth(value gjson.Result, parts *[]string, images *[]string, depth int) {
	if !value.Exists() {
		return
	}
	if depth >= maxContentModerationJSONWalkDepth {
		collector.markDepthExceeded()
		return
	}
	switch {
	case value.Type == gjson.String:
		collector.addModerationText(parts, value.String())
	case value.IsArray():
		value.ForEach(func(_, item gjson.Result) bool {
			collector.collectContentValueDepth(item, parts, images, depth+1)
			return true
		})
	case value.IsObject():
		var (
			typ          string
			imageURLObj  gjson.Result
			urlVal       string
			sourceObj    gjson.Result
			mediaType    string
			mimeType     string
			mimeTypeAlt  string
			dataVal      string
			base64Val    string
			textVal      gjson.Result
			contentVal   gjson.Result
			hasType      bool
			hasImageURL  bool
			hasURL       bool
			hasSource    bool
			hasMediaType bool
			hasMimeType  bool
			hasMimeAlt   bool
			hasData      bool
			hasBase64    bool
			hasText      bool
			hasContent   bool
		)
		value.ForEach(func(k, v gjson.Result) bool {
			switch k.Str {
			case "type":
				if !hasType {
					typ = strings.ToLower(strings.TrimSpace(v.String()))
					hasType = true
				}
			case "image_url":
				if !hasImageURL {
					imageURLObj = v
					hasImageURL = true
				}
			case "url":
				if !hasURL {
					urlVal = v.String()
					hasURL = true
				}
			case "source":
				if !hasSource {
					sourceObj = v
					hasSource = true
				}
			case "media_type":
				if !hasMediaType {
					mediaType = v.String()
					hasMediaType = true
				}
			case "mime_type":
				if !hasMimeType {
					mimeType = v.String()
					hasMimeType = true
				}
			case "mimeType":
				if !hasMimeAlt {
					mimeTypeAlt = v.String()
					hasMimeAlt = true
				}
			case "data":
				if !hasData {
					dataVal = v.String()
					hasData = true
				}
			case "base64":
				if !hasBase64 {
					base64Val = v.String()
					hasBase64 = true
				}
			case "text":
				if !hasText {
					textVal = v
					hasText = true
				}
			case "content":
				if !hasContent {
					contentVal = v
					hasContent = true
				}
			}
			return true
		})
		if hasImageURL {
			if imageURLObj.IsObject() {
				addModerationImage(images, imageURLObj.Get("url").String())
			}
			addModerationImage(images, imageURLObj.String())
		}
		if hasURL {
			addModerationImage(images, urlVal)
		}
		if hasSource && sourceObj.IsObject() {
			var srcURL, srcMediaType, srcMediaTypeAlt, srcData string
			var hasSrcURL, hasSrcMT, hasSrcMTAlt, hasSrcData bool
			sourceObj.ForEach(func(sk, sv gjson.Result) bool {
				switch sk.Str {
				case "url":
					if !hasSrcURL {
						srcURL = sv.String()
						hasSrcURL = true
					}
				case "media_type":
					if !hasSrcMT {
						srcMediaType = sv.String()
						hasSrcMT = true
					}
				case "mediaType":
					if !hasSrcMTAlt {
						srcMediaTypeAlt = sv.String()
						hasSrcMTAlt = true
					}
				case "data":
					if !hasSrcData {
						srcData = sv.String()
						hasSrcData = true
					}
				}
				return !hasSrcURL || !hasSrcMT || !hasSrcMTAlt || !hasSrcData
			})
			// Anthropic URL image sources ({"type":"url","url":...}) are forwarded
			// upstream as-is, so they must be moderated like any other image URL.
			if hasSrcURL {
				addModerationImage(images, srcURL)
			}
			addModerationImageData(images, srcMediaType, srcData)
			addModerationImageData(images, srcMediaTypeAlt, srcData)
			addModerationImageData(images, mediaType, dataVal)
			addModerationImageData(images, mimeType, dataVal)
			addModerationImageData(images, mimeTypeAlt, dataVal)
			addModerationImage(images, srcData)
		} else {
			addModerationImageData(images, mediaType, dataVal)
			addModerationImageData(images, mimeType, dataVal)
			addModerationImageData(images, mimeTypeAlt, dataVal)
		}
		if hasData {
			addModerationImage(images, dataVal)
		}
		if hasBase64 {
			addModerationImage(images, base64Val)
		}
		switch typ {
		case "", "text", "input_text", "message":
			if hasText {
				collector.addModerationText(parts, textVal.String())
			}
			if hasContent {
				collector.collectContentValueDepth(contentVal, parts, images, depth+1)
			}
		case "image_url", "input_image", "image":
		}
	}
}

func addGeminiModerationImage(images *[]string, part gjson.Result) {
	if inlineData := part.Get("inline_data"); inlineData.IsObject() {
		mimeType := strings.TrimSpace(inlineData.Get("mime_type").String())
		data := strings.TrimSpace(inlineData.Get("data").String())
		if mimeType != "" && data != "" {
			addModerationImage(images, fmt.Sprintf("data:%s;base64,%s", mimeType, data))
		}
	}
	if inlineData := part.Get("inlineData"); inlineData.IsObject() {
		mimeType := strings.TrimSpace(inlineData.Get("mimeType").String())
		data := strings.TrimSpace(inlineData.Get("data").String())
		if mimeType != "" && data != "" {
			addModerationImage(images, fmt.Sprintf("data:%s;base64,%s", mimeType, data))
		}
	}
	addModerationImage(images, part.Get("file_data.file_uri").String())
	addModerationImage(images, part.Get("fileData.fileUri").String())
}

func addModerationImageData(images *[]string, mimeType string, data string) {
	mimeType = strings.TrimSpace(mimeType)
	data = strings.TrimSpace(data)
	if mimeType == "" || data == "" {
		return
	}
	addModerationImage(images, fmt.Sprintf("data:%s;base64,%s", mimeType, data))
}

func addModerationImage(images *[]string, image string) {
	image = strings.TrimSpace(image)
	if image == "" {
		return
	}
	if strings.HasPrefix(image, "data:") || strings.HasPrefix(image, "http://") || strings.HasPrefix(image, "https://") {
		*images = append(*images, image)
	}
}

func normalizeModerationImages(images []string) []string {
	out := make([]string, 0, len(images))
	seen := make(map[string]struct{}, len(images))
	for _, image := range images {
		image = strings.TrimSpace(image)
		if image == "" {
			continue
		}
		if _, ok := seen[image]; ok {
			continue
		}
		cloned := strings.Clone(image)
		seen[cloned] = struct{}{}
		out = append(out, cloned)
	}
	return out
}

func limitContentModerationImages(images []string) []string {
	if len(images) <= maxContentModerationInputImages {
		return images
	}
	idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(images))))
	if err != nil {
		return images[:maxContentModerationInputImages]
	}
	return []string{images[int(idx.Int64())]}
}

func (collector moderationTextCollector) addModerationText(parts *[]string, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if collector.filterReminders && strings.Contains(text, "<system-reminder>") {
		return
	}
	*parts = append(*parts, text)
}

func normalizeContentModerationText(text string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
}

// ExtractContentModerationLastUserTurn returns the client's latest user turn,
// parsed out of the request body, for display in the moderation log.
//
// It intentionally mirrors the last-turn boundary used by semantic moderation
// instead of concatenating every historical user message: an operator reading a
// block wants the text that actually triggered it, not a wall of earlier turns.
func ExtractContentModerationLastUserTurn(protocol string, body []byte) string {
	if len(body) == 0 || !validJSON(body) {
		return ""
	}
	collector := moderationTextCollector{filterReminders: true}
	var parts []string
	var images []string
	if fields, ok := scanModerationTopFields(body, protocol, false); ok {
		switch protocol {
		case ContentModerationProtocolOpenAIResponses:
			// Responses 详情展示需要容忍尾部工具回包/reasoning/summary：运维要看的是
			// 触发本轮的用户输入，而不是因为尾部不是 user 就只剩上游错误。
			if fields.hasInput {
				collector.collectLastResponsesDisplayOrStrictSpan(body, fields.input, &parts, &images)
			}
		case ContentModerationProtocolAnthropicMessages:
			if fields.hasMessages {
				collector.collectLastAnthropicUserMessageSpan(body, fields.messages, &parts, &images)
			}
		case ContentModerationProtocolOpenAIChat:
			if fields.hasMessages {
				collector.collectLastRoleMessageSpan(body, fields.messages, "user", &parts, &images)
			}
		case ContentModerationProtocolGemini:
			if fields.hasContents {
				collector.collectLastGeminiContentSpan(body, fields.contents, &parts, &images)
			}
		case ContentModerationProtocolOpenAIImages:
			if fields.hasPrompt {
				collector.addModerationText(&parts, gjson.Parse(jsonView(body[fields.prompt.start:fields.prompt.end])).String())
			}
		default:
			if fields.hasInput {
				collector.collectLastResponsesInputSpan(body, fields.input, &parts, &images)
			}
			if fields.hasMessages {
				collector.collectLastRoleMessageSpan(body, fields.messages, "user", &parts, &images)
			}
			if fields.hasContents {
				collector.collectLastGeminiContentSpan(body, fields.contents, &parts, &images)
			}
		}
	} else {
		root := parseRawJSONView(body)
		if protocol == ContentModerationProtocolOpenAIResponses {
			input := root.Get("input")
			collector.collectLastResponsesUserTurnForDisplay(input, &parts, &images)
			if text := strings.TrimSpace(strings.Join(parts, "\n\n")); text != "" {
				return strings.Clone(text)
			}
			if len(images) > 0 {
				return "[" + strings.Join(images, ", ") + "]"
			}
			// 回溯不到 user 条目时，保留旧行为：只认严格末条，避免误取历史文本。
			collector.collectLastResponsesInput(input, &parts, &images)
		} else {
			switch protocol {
			case ContentModerationProtocolAnthropicMessages:
				collector.collectLastAnthropicUserMessage(root.Get("messages"), &parts, &images)
			case ContentModerationProtocolOpenAIChat:
				collector.collectLastRoleMessage(root.Get("messages"), "user", &parts, &images)
			case ContentModerationProtocolGemini:
				collector.collectLastGeminiContent(root.Get("contents"), &parts, &images)
			case ContentModerationProtocolOpenAIImages:
				collector.addModerationText(&parts, root.Get("prompt").String())
			default:
				collector.collectLastResponsesInput(root.Get("input"), &parts, &images)
				collector.collectLastRoleMessage(root.Get("messages"), "user", &parts, &images)
				collector.collectLastGeminiContent(root.Get("contents"), &parts, &images)
			}
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n\n"))
	if text == "" && len(images) > 0 {
		// A turn made only of images still has to show something useful.
		return "[" + strings.Join(images, ", ") + "]"
	}
	if text != "" {
		return strings.Clone(text)
	}
	return ""
}

// InferContentModerationProtocol maps an inbound gateway endpoint (and optional
// request body fallback) to the corresponding content moderation protocol.
func InferContentModerationProtocol(inboundEndpoint string, body []byte) string {
	ep := strings.ToLower(strings.TrimSpace(inboundEndpoint))
	switch {
	case strings.Contains(ep, "/messages"):
		return ContentModerationProtocolAnthropicMessages
	case strings.Contains(ep, "/chat/completions"):
		return ContentModerationProtocolOpenAIChat
	case strings.Contains(ep, "/images"):
		return ContentModerationProtocolOpenAIImages
	case strings.Contains(ep, "/responses"):
		return ContentModerationProtocolOpenAIResponses
	case strings.Contains(ep, ":generatecontent"), strings.Contains(ep, ":streamgeneratecontent"):
		return ContentModerationProtocolGemini
	}
	root := openAIRequestPayloadView(body)
	if root.Exists() && root.IsObject() {
		if root.Get("input").Exists() {
			return ContentModerationProtocolOpenAIResponses
		}
		if root.Get("messages").Exists() {
			if root.Get("system").Exists() || root.Get("metadata.user_id").Exists() {
				return ContentModerationProtocolAnthropicMessages
			}
			return ContentModerationProtocolOpenAIChat
		}
		if root.Get("contents").Exists() {
			return ContentModerationProtocolGemini
		}
		if root.Get("prompt").Exists() {
			return ContentModerationProtocolOpenAIImages
		}
	}
	return ContentModerationProtocolOpenAIResponses
}

// ExtractPostModerationAuditText extracts human-readable audit evidence from a
// request body AFTER an upstream safety/cyber/safeguard hit.
//
// Unlike pre-request ExtractContentModerationText (which intentionally inspects
// only the final item when it is a direct user message to avoid re-moderating
// every tool-loop turn), post-upstream audit walks backwards to recover the
// latest user prompt even when the blocked turn ended on a tool output, and
// attaches a concise trailing [Tool Output] excerpt when present. It also
// unwraps Responses WebSocket response.create envelopes.
func ExtractPostModerationAuditText(protocol string, body []byte) string {
	if len(body) == 0 {
		return ""
	}
	root := openAIRequestPayloadView(body)
	if !root.Exists() || !root.IsObject() {
		return ""
	}
	if strings.TrimSpace(protocol) == "" {
		protocol = InferContentModerationProtocol("", body)
	}

	var latestUserText string
	var trailingToolText string

	switch protocol {
	case ContentModerationProtocolAnthropicMessages:
		latestUserText, trailingToolText = extractPostAuditAnthropicMessages(root.Get("messages"))
	case ContentModerationProtocolOpenAIChat:
		latestUserText, trailingToolText = extractPostAuditOpenAIChat(root.Get("messages"))
	case ContentModerationProtocolOpenAIResponses:
		latestUserText, trailingToolText = extractPostAuditOpenAIResponses(root.Get("input"))
		if latestUserText == "" && trailingToolText == "" && root.Get("messages").Exists() {
			latestUserText, trailingToolText = extractPostAuditOpenAIChat(root.Get("messages"))
		}
	case ContentModerationProtocolOpenAIImages:
		latestUserText = cleanPostAuditMultilineText(root.Get("prompt").String())
	case ContentModerationProtocolGemini:
		latestUserText = extractPostAuditGemini(root.Get("contents"))
	default:
		latestUserText, trailingToolText = extractPostAuditOpenAIResponses(root.Get("input"))
		if latestUserText == "" && trailingToolText == "" {
			latestUserText, trailingToolText = extractPostAuditOpenAIChat(root.Get("messages"))
		}
		if latestUserText == "" && trailingToolText == "" {
			latestUserText = extractPostAuditGemini(root.Get("contents"))
		}
	}

	latestUserText = cleanPostAuditMultilineText(latestUserText)
	trailingToolText = cleanPostAuditMultilineText(trailingToolText)

	switch {
	case latestUserText != "" && trailingToolText != "":
		const userBudget = 2600
		const toolBudget = 1200
		return trimRunes(latestUserText, userBudget) + "\n\n[Tool Output]\n" + trimRunes(trailingToolText, toolBudget)
	case latestUserText != "":
		return latestUserText
	case trailingToolText != "":
		return "[Tool Output]\n" + trailingToolText
	default:
		return ""
	}
}

func extractPostAuditAnthropicMessages(messages gjson.Result) (string, string) {
	if !messages.IsArray() {
		return "", ""
	}
	arr := messages.Array()
	var latestUser, trailingTool string
	for i := len(arr) - 1; i >= 0; i-- {
		msg := arr[i]
		role := strings.ToLower(strings.TrimSpace(msg.Get("role").String()))
		if role != "user" {
			continue
		}
		content := msg.Get("content")
		var userParts []string
		var rawUserParts []string
		var toolParts []string
		collectPostAuditAnthropicContent(content, &userParts, &rawUserParts, &toolParts)

		if trailingTool == "" && latestUser == "" && len(toolParts) > 0 {
			trailingTool = strings.Join(toolParts, "\n")
		}
		userText := cleanPostAuditMultilineText(strings.Join(userParts, "\n"))
		if userText == "" && len(toolParts) == 0 {
			userText = cleanPostAuditMultilineText(strings.Join(rawUserParts, "\n"))
		}
		if userText != "" {
			latestUser = userText
			break
		}
	}
	return latestUser, trailingTool
}

func collectPostAuditAnthropicContent(value gjson.Result, userParts, rawUserParts, toolParts *[]string) {
	switch {
	case !value.Exists():
		return
	case value.Type == gjson.String:
		raw := strings.TrimSpace(value.String())
		if raw == "" {
			return
		}
		*rawUserParts = append(*rawUserParts, raw)
		if !isAnthropicSystemReminderText(raw) && !strings.Contains(raw, "<system-reminder>") {
			*userParts = append(*userParts, raw)
		}
	case value.IsArray():
		value.ForEach(func(_, item gjson.Result) bool {
			collectPostAuditAnthropicContent(item, userParts, rawUserParts, toolParts)
			return true
		})
	case value.IsObject():
		typ := strings.ToLower(strings.TrimSpace(value.Get("type").String()))
		switch typ {
		case "tool_result":
			collectPostAuditFlexibleText(value.Get("content"), toolParts, false)
		case "", "text", "input_text", "message":
			if value.Get("text").Exists() {
				raw := strings.TrimSpace(value.Get("text").String())
				if raw != "" {
					*rawUserParts = append(*rawUserParts, raw)
					if !isAnthropicSystemReminderText(raw) && !strings.Contains(raw, "<system-reminder>") {
						*userParts = append(*userParts, raw)
					}
				}
			}
			if value.Get("content").Exists() {
				collectPostAuditAnthropicContent(value.Get("content"), userParts, rawUserParts, toolParts)
			}
		}
	}
}

func extractPostAuditOpenAIChat(messages gjson.Result) (string, string) {
	if !messages.IsArray() {
		return "", ""
	}
	arr := messages.Array()
	var latestUser, trailingTool string
	for i := len(arr) - 1; i >= 0; i-- {
		msg := arr[i]
		role := strings.ToLower(strings.TrimSpace(msg.Get("role").String()))
		switch role {
		case "tool", "function":
			if trailingTool == "" && latestUser == "" {
				var toolParts []string
				collectPostAuditFlexibleText(msg.Get("content"), &toolParts, false)
				trailingTool = cleanPostAuditMultilineText(strings.Join(toolParts, "\n"))
			}
		case "user":
			var filteredParts, rawParts []string
			collectPostAuditFlexibleText(msg.Get("content"), &filteredParts, true)
			userText := cleanPostAuditMultilineText(strings.Join(filteredParts, "\n"))
			if userText == "" {
				collectPostAuditFlexibleText(msg.Get("content"), &rawParts, false)
				userText = cleanPostAuditMultilineText(strings.Join(rawParts, "\n"))
			}
			if userText != "" {
				latestUser = userText
				return latestUser, trailingTool
			}
		}
	}
	return latestUser, trailingTool
}

func extractPostAuditOpenAIResponses(input gjson.Result) (string, string) {
	switch {
	case !input.Exists():
		return "", ""
	case input.Type == gjson.String:
		return cleanPostAuditMultilineText(input.String()), ""
	case input.IsObject():
		return extractPostAuditSingleResponsesItem(input)
	case input.IsArray():
		arr := input.Array()
		var latestUser, trailingTool string
		for i := len(arr) - 1; i >= 0; i-- {
			userText, toolText := extractPostAuditSingleResponsesItem(arr[i])
			if trailingTool == "" && latestUser == "" && toolText != "" {
				trailingTool = toolText
			}
			if userText != "" {
				latestUser = userText
				break
			}
		}
		return latestUser, trailingTool
	default:
		return "", ""
	}
}

func extractPostAuditSingleResponsesItem(item gjson.Result) (string, string) {
	if item.Type == gjson.String {
		return cleanPostAuditMultilineText(item.String()), ""
	}
	if !item.IsObject() {
		return "", ""
	}
	typ := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
	role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))

	switch typ {
	case "function_call_output", "custom_tool_call_output", "computer_call_output":
		var toolParts []string
		collectPostAuditFlexibleText(item.Get("output"), &toolParts, false)
		return "", cleanPostAuditMultilineText(strings.Join(toolParts, "\n"))
	case "function_call", "tool_call", "custom_tool_call", "computer_call", "reasoning", "output_text", "item_reference":
		return "", ""
	}
	if role == "tool" || role == "function" {
		var toolParts []string
		collectPostAuditFlexibleText(item.Get("content"), &toolParts, false)
		if len(toolParts) == 0 {
			collectPostAuditFlexibleText(item.Get("output"), &toolParts, false)
		}
		return "", cleanPostAuditMultilineText(strings.Join(toolParts, "\n"))
	}
	if role != "" && role != "user" {
		return "", ""
	}

	var filteredParts, rawParts []string
	collectPostAuditFlexibleText(item.Get("content"), &filteredParts, true)
	if typ == "input_text" || item.Get("text").Exists() {
		collectPostAuditFlexibleText(item.Get("text"), &filteredParts, true)
	}
	userText := cleanPostAuditMultilineText(strings.Join(filteredParts, "\n"))
	if userText == "" {
		collectPostAuditFlexibleText(item.Get("content"), &rawParts, false)
		if typ == "input_text" || item.Get("text").Exists() {
			collectPostAuditFlexibleText(item.Get("text"), &rawParts, false)
		}
		userText = cleanPostAuditMultilineText(strings.Join(rawParts, "\n"))
	}
	return userText, ""
}

func extractPostAuditGemini(contents gjson.Result) string {
	if !contents.IsArray() {
		return ""
	}
	arr := contents.Array()
	for i := len(arr) - 1; i >= 0; i-- {
		item := arr[i]
		role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
		if role != "" && role != "user" {
			continue
		}
		var parts []string
		if p := item.Get("parts"); p.IsArray() {
			p.ForEach(func(_, part gjson.Result) bool {
				if t := strings.TrimSpace(part.Get("text").String()); t != "" {
					parts = append(parts, t)
				}
				return true
			})
		}
		if text := cleanPostAuditMultilineText(strings.Join(parts, "\n")); text != "" {
			return text
		}
	}
	return ""
}

func collectPostAuditFlexibleText(value gjson.Result, parts *[]string, filterReminders bool) {
	switch {
	case !value.Exists():
		return
	case value.Type == gjson.String:
		raw := strings.TrimSpace(value.String())
		if raw == "" {
			return
		}
		if filterReminders && strings.Contains(raw, "<system-reminder>") {
			return
		}
		*parts = append(*parts, raw)
	case value.IsArray():
		value.ForEach(func(_, item gjson.Result) bool {
			collectPostAuditFlexibleText(item, parts, filterReminders)
			return true
		})
	case value.IsObject():
		typ := strings.ToLower(strings.TrimSpace(value.Get("type").String()))
		switch typ {
		case "image_url", "input_image", "image":
			return
		case "tool_result":
			collectPostAuditFlexibleText(value.Get("content"), parts, filterReminders)
		default:
			if value.Get("text").Exists() {
				collectPostAuditFlexibleText(value.Get("text"), parts, filterReminders)
			}
			if value.Get("content").Exists() {
				collectPostAuditFlexibleText(value.Get("content"), parts, filterReminders)
			}
			if value.Get("output").Exists() {
				collectPostAuditFlexibleText(value.Get("output"), parts, filterReminders)
			}
		}
	}
}

func cleanPostAuditMultilineText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	emptyRun := 0
	for _, line := range lines {
		trimmedRight := strings.TrimRight(line, " \t")
		if strings.TrimSpace(trimmedRight) == "" {
			emptyRun++
			if emptyRun <= 1 && len(out) > 0 {
				out = append(out, "")
			}
			continue
		}
		emptyRun = 0
		out = append(out, trimmedRight)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
