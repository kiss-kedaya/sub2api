package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// StripDeepSeekUnsupportedImageInputs removes image content parts from the
// request shapes accepted by the OpenAI-compatible HTTP handlers. DeepSeek
// text accounts do not accept image input, while the gateway must keep the
// surrounding text, tool calls, and unknown fields intact for the retry.
//
// Only known protocol content arrays are touched. Arbitrary fields named
// "image" inside tool schemas, function arguments, or other user data are
// deliberately left unchanged.
//
// Untouched root fields (notably `tools` and `system`), earlier messages, and
// surviving content parts are preserved byte-for-byte via surgical span editing
// so removing an image on a later turn never re-sorts JSON keys and invalidates
// DeepSeek's prefix prompt cache.
func StripDeepSeekUnsupportedImageInputs(body []byte, endpoint string) ([]byte, int, bool, error) {
	if out, removed, changed, handled, err := tryStripDeepSeekUnsupportedImageInputsSpan(body, endpoint); handled {
		return out, removed, changed, err
	}
	return stripDeepSeekUnsupportedImageInputsLegacy(body, endpoint)
}

func stripDeepSeekUnsupportedImageInputsLegacy(body []byte, endpoint string) ([]byte, int, bool, error) {
	var document any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, 0, false, fmt.Errorf("decode request body: %w", err)
	}
	root, ok := document.(map[string]any)
	if !ok {
		return body, 0, false, nil
	}

	removed := 0
	switch strings.ToLower(strings.TrimSpace(endpoint)) {
	case "chat_completions", "messages":
		if messages, ok := root["messages"].([]any); ok {
			for _, raw := range messages {
				message, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				count, _ := stripContentField(message, "content")
				removed += count
			}
		}
	case "responses":
		if input, ok := root["input"].([]any); ok {
			filtered := make([]any, 0, len(input))
			for _, raw := range input {
				item, ok := raw.(map[string]any)
				if !ok {
					filtered = append(filtered, raw)
					continue
				}
				if isImagePart(item) {
					removed++
					continue
				}
				typeName, _ := item["type"].(string)
				switch strings.ToLower(strings.TrimSpace(typeName)) {
				case "message":
					count, _ := stripContentField(item, "content")
					removed += count
				case "function_call_output":
					// Only this protocol item has a structured media output
					// array. Unknown item types may use the same field name for
					// unrelated data and must pass through unchanged.
					count, _ := stripContentField(item, "output")
					removed += count
				}
				filtered = append(filtered, item)
			}
			if removed > 0 {
				root["input"] = filtered
			}
		}
	}

	if removed == 0 {
		return body, 0, false, nil
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		return nil, removed, false, fmt.Errorf("encode request body: %w", err)
	}
	return encoded, removed, true, nil
}

type deepSeekJSONSpan struct {
	start int
	end   int
}

func decodeJSONStringSpan(body []byte, start, end int) (string, bool) {
	if start < 0 || end > len(body) || end-start < 2 || body[start] != '"' || body[end-1] != '"' {
		return "", false
	}
	inner := body[start+1 : end-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return string(inner), true
	}
	var decoded string
	if err := json.Unmarshal(body[start:end], &decoded); err != nil {
		return "", false
	}
	return decoded, true
}

func isImagePartType(typeName string) bool {
	switch strings.ToLower(strings.TrimSpace(typeName)) {
	case "image", "image_url", "input_image":
		return true
	default:
		return false
	}
}

func inspectJSONObjectImageType(body []byte, objStart, objEnd int) (isImage bool, ok bool) {
	var typeStart, typeEnd int
	var hasType, dupType bool
	walkOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		if key == "type" {
			if hasType {
				dupType = true
				return false
			}
			hasType = true
			typeStart, typeEnd = valStart, valEnd
		}
		return true
	})
	if !walkOK || dupType {
		return false, false
	}
	if !hasType || body[typeStart] != '"' {
		return false, true
	}
	typeName, decodedOK := decodeJSONStringSpan(body, typeStart, typeEnd)
	if !decodedOK {
		return false, false
	}
	return isImagePartType(typeName), true
}

func stripImagePartsFromContentSpan(body []byte, valStart, valEnd int) (replacement string, removed int, ok bool) {
	if valStart < 0 || valEnd > len(body) || valStart >= valEnd {
		return "", 0, false
	}
	switch body[valStart] {
	case '{':
		isImg, checkOK := inspectJSONObjectImageType(body, valStart, valEnd)
		if !checkOK {
			return "", 0, false
		}
		if isImg {
			return `""`, 1, true
		}
		return "", 0, true
	case '[':
		var kept []deepSeekJSONSpan
		failed := false
		walkOK := jsonForEachElementSpan(body, valStart, valEnd, func(eStart, eEnd int) bool {
			if body[eStart] == '{' {
				isImg, checkOK := inspectJSONObjectImageType(body, eStart, eEnd)
				if !checkOK {
					failed = true
					return false
				}
				if isImg {
					removed++
					return true
				}
			}
			kept = append(kept, deepSeekJSONSpan{start: eStart, end: eEnd})
			return true
		})
		if !walkOK || failed {
			return "", 0, false
		}
		if removed == 0 {
			return "", 0, true
		}
		if len(kept) == 0 {
			// Keep the message structurally valid when it contained only an
			// image. The model is not told that it saw an image.
			return `""`, removed, true
		}
		totalLen := 2 + len(kept) - 1
		for _, sp := range kept {
			totalLen += sp.end - sp.start
		}
		buf := make([]byte, 0, totalLen)
		buf = append(buf, '[')
		for i, sp := range kept {
			if i > 0 {
				buf = append(buf, ',')
			}
			buf = append(buf, body[sp.start:sp.end]...)
		}
		buf = append(buf, ']')
		return string(buf), removed, true
	default:
		return "", 0, true
	}
}

func tryStripDeepSeekUnsupportedImageInputsSpan(body []byte, endpoint string) (out []byte, removed int, changed bool, handled bool, err error) {
	if !validJSON(body) || !utf8.Valid(body) {
		return nil, 0, false, false, nil
	}
	objStart := skipJSONWhitespace(body, 0)
	objEnd := len(body)
	for objEnd > objStart && isJSONSpace(body[objEnd-1]) {
		objEnd--
	}
	if objStart >= objEnd {
		return nil, 0, false, false, nil
	}
	if body[objStart] != '{' {
		return body, 0, false, true, nil
	}

	ep := strings.ToLower(strings.TrimSpace(endpoint))
	var targetKey string
	switch ep {
	case "chat_completions", "messages":
		targetKey = "messages"
	case "responses":
		targetKey = "input"
	default:
		return body, 0, false, true, nil
	}

	var arrStart, arrEnd int
	var hasArr, dupArr bool
	rootOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		if key == targetKey {
			if hasArr {
				dupArr = true
				return false
			}
			hasArr = true
			arrStart, arrEnd = valStart, valEnd
		}
		return true
	})
	if !rootOK || dupArr {
		return nil, 0, false, false, nil
	}
	if !hasArr || body[arrStart] != '[' {
		return body, 0, false, true, nil
	}

	if targetKey == "messages" {
		var edits []jsonEdit
		failed := false
		walkOK := jsonForEachElementSpan(body, arrStart, arrEnd, func(mStart, mEnd int) bool {
			if body[mStart] != '{' {
				return true
			}
			var cStart, cEnd int
			var hasContent, dupContent bool
			mOK := jsonForEachMemberSpan(body, mStart, mEnd, func(key string, valStart, valEnd, _, _ int) bool {
				if key == "content" {
					if hasContent {
						dupContent = true
						return false
					}
					hasContent = true
					cStart, cEnd = valStart, valEnd
				}
				return true
			})
			if !mOK || dupContent {
				failed = true
				return false
			}
			if !hasContent {
				return true
			}
			repl, count, ok := stripImagePartsFromContentSpan(body, cStart, cEnd)
			if !ok {
				failed = true
				return false
			}
			if count > 0 {
				edits = append(edits, jsonEdit{start: cStart, end: cEnd, replacement: repl})
				removed += count
			}
			return true
		})
		if !walkOK || failed {
			return nil, 0, false, false, nil
		}
		if removed == 0 {
			return body, 0, false, true, nil
		}
		patched, patchErr := applyJSONEdits(body, edits)
		if patchErr != nil {
			return nil, 0, false, false, nil
		}
		return patched, removed, true, true, nil
	}

	type keptResponsesElem struct {
		start     int
		end       int
		hasEdit   bool
		editStart int
		editEnd   int
		editRepl  string
	}
	var kept []keptResponsesElem
	var edits []jsonEdit
	droppedTopLevel := false
	failed := false
	walkOK := jsonForEachElementSpan(body, arrStart, arrEnd, func(eStart, eEnd int) bool {
		if body[eStart] != '{' {
			kept = append(kept, keptResponsesElem{start: eStart, end: eEnd})
			return true
		}
		var tStart, tEnd, cStart, cEnd, oStart, oEnd int
		var hasType, hasContent, hasOutput, dup bool
		mOK := jsonForEachMemberSpan(body, eStart, eEnd, func(key string, valStart, valEnd, _, _ int) bool {
			switch key {
			case "type":
				if hasType {
					dup = true
					return false
				}
				hasType = true
				tStart, tEnd = valStart, valEnd
			case "content":
				if hasContent {
					dup = true
					return false
				}
				hasContent = true
				cStart, cEnd = valStart, valEnd
			case "output":
				if hasOutput {
					dup = true
					return false
				}
				hasOutput = true
				oStart, oEnd = valStart, valEnd
			}
			return true
		})
		if !mOK || dup {
			failed = true
			return false
		}
		typeName := ""
		if hasType && body[tStart] == '"' {
			decoded, ok := decodeJSONStringSpan(body, tStart, tEnd)
			if !ok {
				failed = true
				return false
			}
			typeName = decoded
		}
		if isImagePartType(typeName) {
			removed++
			droppedTopLevel = true
			return true
		}
		elem := keptResponsesElem{start: eStart, end: eEnd}
		switch strings.ToLower(strings.TrimSpace(typeName)) {
		case "message":
			if hasContent {
				repl, count, ok := stripImagePartsFromContentSpan(body, cStart, cEnd)
				if !ok {
					failed = true
					return false
				}
				if count > 0 {
					elem.hasEdit = true
					elem.editStart, elem.editEnd, elem.editRepl = cStart, cEnd, repl
					edits = append(edits, jsonEdit{start: cStart, end: cEnd, replacement: repl})
					removed += count
				}
			}
		case "function_call_output":
			if hasOutput {
				repl, count, ok := stripImagePartsFromContentSpan(body, oStart, oEnd)
				if !ok {
					failed = true
					return false
				}
				if count > 0 {
					elem.hasEdit = true
					elem.editStart, elem.editEnd, elem.editRepl = oStart, oEnd, repl
					edits = append(edits, jsonEdit{start: oStart, end: oEnd, replacement: repl})
					removed += count
				}
			}
		}
		kept = append(kept, elem)
		return true
	})
	if !walkOK || failed {
		return nil, 0, false, false, nil
	}
	if removed == 0 {
		return body, 0, false, true, nil
	}
	if !droppedTopLevel {
		patched, patchErr := applyJSONEdits(body, edits)
		if patchErr != nil {
			return nil, 0, false, false, nil
		}
		return patched, removed, true, true, nil
	}
	totalLen := 2
	if len(kept) > 1 {
		totalLen += len(kept) - 1
	}
	for _, el := range kept {
		if el.hasEdit {
			totalLen += (el.end - el.start) - (el.editEnd - el.editStart) + len(el.editRepl)
		} else {
			totalLen += el.end - el.start
		}
	}
	buf := make([]byte, 0, totalLen)
	buf = append(buf, '[')
	for i, el := range kept {
		if i > 0 {
			buf = append(buf, ',')
		}
		if el.hasEdit {
			buf = append(buf, body[el.start:el.editStart]...)
			buf = append(buf, el.editRepl...)
			buf = append(buf, body[el.editEnd:el.end]...)
		} else {
			buf = append(buf, body[el.start:el.end]...)
		}
	}
	buf = append(buf, ']')
	patched, patchErr := applyJSONEdits(body, []jsonEdit{{start: arrStart, end: arrEnd, replacement: string(buf)}})
	if patchErr != nil {
		return nil, 0, false, false, nil
	}
	return patched, removed, true, true, nil
}

func stripContentField(parent map[string]any, field string) (int, bool) {
	content, exists := parent[field]
	if !exists {
		return 0, false
	}
	parts, ok := content.([]any)
	if !ok {
		if part, ok := content.(map[string]any); ok && isImagePart(part) {
			parent[field] = ""
			return 1, true
		}
		return 0, false
	}
	filtered := make([]any, 0, len(parts))
	removed := 0
	for _, raw := range parts {
		part, ok := raw.(map[string]any)
		if ok && isImagePart(part) {
			removed++
			continue
		}
		filtered = append(filtered, raw)
	}
	if removed == 0 {
		return 0, false
	}
	if len(filtered) == 0 {
		// Keep the message structurally valid when it contained only an
		// image. The model is not told that it saw an image.
		parent[field] = ""
	} else {
		parent[field] = filtered
	}
	return removed, true
}

func isImagePart(part map[string]any) bool {
	typeName, _ := part["type"].(string)
	switch strings.ToLower(strings.TrimSpace(typeName)) {
	case "image", "image_url", "input_image":
		return true
	default:
		return false
	}
}

// DeepSeekModelSupportsImageInput reports whether the built-in DeepSeek model
// catalogue says this model accepts image input. Unknown IDs keep the historic
// conservative behavior: the caller strips images.
func DeepSeekModelSupportsImageInput(modelID string) bool {
	id := normalizeImageFilterModelID(modelID)
	if id == "deepseek-ocr" || strings.HasPrefix(id, "deepseek-ocr-") {
		return true
	}
	metadata, ok := builtinDeepSeekModelMetadata(id)
	if !ok {
		return false
	}
	for _, modality := range metadata.InputModalities {
		if strings.EqualFold(strings.TrimSpace(modality), "image") {
			return true
		}
	}
	return false
}

func normalizeImageFilterModelID(modelID string) string {
	id := strings.ToLower(strings.TrimSpace(modelID))
	for strings.HasPrefix(id, "[") {
		end := strings.IndexByte(id, ']')
		if end <= 0 {
			break
		}
		id = strings.TrimSpace(id[end+1:])
	}
	id = strings.TrimPrefix(id, "models/")
	if slash := strings.LastIndexByte(id, '/'); slash >= 0 {
		id = strings.TrimSpace(id[slash+1:])
	}
	id = normalizeClaudeCodeLongContextModel(id)
	return id
}

// isNonDeepSeekHostedModel reports whether modelID clearly identifies a
// non-DeepSeek vendor model hosted behind a platform=deepseek multi-model
// aggregator account (for example minimax-m4, kimi-k3.1-pro, glm-5.3, or
// qwen4-max inside a composite group). Stripping images for these models breaks
// multimodal vision on relays that reuse platform=deepseek for multiple CN
// providers.
func isNonDeepSeekHostedModel(modelID string) bool {
	raw := strings.ToLower(strings.TrimSpace(modelID))
	if raw == "" || isDeepSeekModelID(raw) {
		return false
	}
	for strings.HasPrefix(raw, "[") {
		end := strings.IndexByte(raw, ']')
		if end <= 0 {
			break
		}
		raw = strings.TrimSpace(raw[end+1:])
	}
	if detected, ok := DetectModelPlatform(raw); ok && detected != PlatformDeepseek {
		return true
	}
	base := normalizeImageFilterModelID(raw)
	for _, prefix := range nonDeepSeekHostedModelPrefixes {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}

var nonDeepSeekHostedModelPrefixes = []string{
	"qwen",
	"qwq",
	"qvq",
	"doubao",
	"seed-",
	"seedance",
	"seedream",
	"step-",
	"mimo-",
	"hy3",
	"hy4",
	"hunyuan",
	"ernie",
	"yi-",
	"llama",
	"mistral",
	"pixtral",
	"internvl",
	"cogvlm",
	"nano-banana",
	"flux",
	"ideogram",
	"kling",
	"vidu",
	"wan",
	"sora",
	"veo",
	"muse-",
	"ergo-",
	"happyhorse",
	"nai-diffusion",
	"z-image",
	"google-imagen",
	"baichuan",
	"spark-",
}

// ShouldStripDeepSeekImages reports whether image content parts must be removed
// for the resolved target platform and model. Text-only DeepSeek models keep the
// historic stripping behavior; vision-capable DeepSeek models and non-DeepSeek
// models hosted on platform=deepseek aggregator accounts are left untouched.
func ShouldStripDeepSeekImages(platform, modelID string) bool {
	if platform != PlatformDeepseek {
		return false
	}
	if isNonDeepSeekHostedModel(modelID) {
		return false
	}
	return !DeepSeekModelSupportsImageInput(modelID)
}
