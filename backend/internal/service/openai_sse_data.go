package service

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type sseFrameFlags uint16

const (
	sseFrameFlagHasUsage sseFrameFlags = 1 << iota
	sseFrameFlagHasError
	sseFrameFlagHasStatus
	sseFrameFlagHasData
	sseFrameFlagHasToolCall
	sseFrameFlagHasEscapedKey
)

const (
	sseDeltaUnknown uint8 = iota
	sseDeltaAbsent
	sseDeltaPlainString
)

// openAISSEDataFrame validates one SSE data payload and caches the effective
// event type plus a reusable gjson root. Hot-path consumers must use this
// metadata instead of independently validating and rescanning the same frame.
type openAISSEDataFrame struct {
	data                []byte
	trimmed             []byte
	root                gjson.Result
	validJSON           bool
	flagsExact          bool
	flags               sseFrameFlags
	deltaState          uint8
	deltaStr            string
	hasPlainOutputIndex bool
	outputIndex         int
	payloadEventType    string
	eventType           string
}

func (f openAISSEDataFrame) mayContainUsage() bool {
	return !f.flagsExact || f.flags&sseFrameFlagHasUsage != 0
}

func (f openAISSEDataFrame) mayContainStatusOrError() bool {
	return !f.flagsExact || f.flags&(sseFrameFlagHasError|sseFrameFlagHasStatus) != 0
}

func (f openAISSEDataFrame) mayContainToolCall() bool {
	return !f.flagsExact || f.flags&sseFrameFlagHasToolCall != 0
}

func (f openAISSEDataFrame) deltaString() (string, bool) {
	switch f.deltaState {
	case sseDeltaPlainString:
		return f.deltaStr, true
	case sseDeltaAbsent:
		return "", false
	}
	d := f.root.Get("delta")
	if d.Type == gjson.String {
		return d.Str, true
	}
	return "", false
}

func (f openAISSEDataFrame) deltaNonEmpty() bool {
	switch f.deltaState {
	case sseDeltaPlainString:
		return f.deltaStr != ""
	case sseDeltaAbsent:
		return false
	}
	d := f.root.Get("delta")
	return d.Exists() && d.String() != ""
}

func (f openAISSEDataFrame) deltaHasNonWhitespace() bool {
	switch f.deltaState {
	case sseDeltaPlainString:
		return strings.TrimSpace(f.deltaStr) != ""
	case sseDeltaAbsent:
		return false
	}
	d := f.root.Get("delta")
	return d.Exists() && strings.TrimSpace(d.String()) != ""
}

func (f openAISSEDataFrame) outputIndexInt() int {
	if f.hasPlainOutputIndex {
		return f.outputIndex
	}
	return int(f.root.Get("output_index").Int())
}

func parseOpenAISSEDataFrame(data []byte, fallbackEventType string) openAISSEDataFrame {
	return newOpenAISSEDataFrame(data, fallbackEventType, false)
}

// parseTrustedOpenAISSEDataFrame refreshes metadata after a successful sjson /
// json.Marshal transformation. Those transforms can only return valid JSON, so
// revalidating their output would reintroduce a second full-frame scan.
func parseTrustedOpenAISSEDataFrame(data []byte, fallbackEventType string) openAISSEDataFrame {
	return newOpenAISSEDataFrame(data, fallbackEventType, true)
}

func newOpenAISSEDataFrame(data []byte, fallbackEventType string, trustedJSON bool) openAISSEDataFrame {
	trimmed := bytes.TrimSpace(data)
	frame := openAISSEDataFrame{
		data:    data,
		trimmed: trimmed,
	}
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("[DONE]")) {
		frame.eventType = canonicalOpenAISSEEventTypeString(fallbackEventType)
		return frame
	}

	// Zero-copy view over trimmed avoids gjson.ParseBytes's per-frame string
	// heap copy. For JSON objects (virtually all SSE frames), validate and
	// extract top-level "type" in a single SWAR pass; fall back to gjson on
	// escaped keys/values, non-string types, or malformed payloads so historical
	// best-effort type semantics remain identical.
	view := jsonView(trimmed)
	if trimmed[0] == '{' {
		frame.root = gjson.Result{Type: gjson.JSON, Raw: view}
		if trustedJSON {
			frame.validJSON = true
			if payloadType, ok := extractOpenAISSETypeTrusted(trimmed); ok {
				frame.payloadEventType = payloadType
			} else {
				frame.payloadEventType = canonicalOpenAISSEEventTypeString(frame.root.Get("type").String())
			}
		} else {
			meta := validateAndExtractSSEEventType(trimmed)
			frame.validJSON = meta.valid
			if meta.valid && meta.flags&sseFrameFlagHasEscapedKey == 0 {
				frame.flagsExact = true
				frame.flags = meta.flags
				frame.deltaState = meta.deltaState
				frame.deltaStr = meta.deltaStr
				frame.hasPlainOutputIndex = meta.hasPlainOutputIndex
				frame.outputIndex = meta.outputIndex
			}
			if meta.valid && !meta.needFallback {
				frame.payloadEventType = meta.eventType
			} else {
				frame.payloadEventType = canonicalOpenAISSEEventTypeString(frame.root.Get("type").String())
			}
		}
	} else {
		frame.root = gjson.Parse(view)
		frame.validJSON = trustedJSON || validJSON(trimmed)
		frame.payloadEventType = canonicalOpenAISSEEventTypeString(frame.root.Get("type").String())
	}
	frame.eventType = frame.payloadEventType
	if frame.eventType == "" {
		frame.eventType = canonicalOpenAISSEEventTypeString(fallbackEventType)
	}
	return frame
}

func extractOpenAISSETypeTrusted(b []byte) (string, bool) {
	found := false
	resolved := ""
	fallback := false
	ok := jsonForEachMember(jsonView(b), func(key, val string) bool {
		if key != "type" {
			return true
		}
		found = true
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			inner := val[1 : len(val)-1]
			if strings.IndexByte(inner, '\\') < 0 {
				resolved = canonicalOpenAISSEEventTypeString(inner)
				return false
			}
		}
		fallback = true
		return false
	})
	if !ok || fallback {
		return "", false
	}
	if !found {
		return "", true
	}
	return resolved, true
}

type sseEventScanMeta struct {
	valid               bool
	needFallback        bool
	eventType           string
	flags               sseFrameFlags
	deltaState          uint8
	deltaStr            string
	hasPlainOutputIndex bool
	outputIndex         int
}

// validateAndExtractSSEEventType validates a JSON object starting at b[0]=='{'
// with the same RFC 8259 rules as validJSON while extracting top-level "type",
// plain "delta", plain "output_index", and key presence flags in the same SWAR pass.
func validateAndExtractSSEEventType(b []byte) sseEventScanMeta {
	n := len(b)
	var stackBuf [64]byte
	stack := append(stackBuf[:0], '{')
	const (
		sValue = iota
		sObjFirst
		sKey
		sColon
		sArrFirst
		sAfter
	)
	const (
		topKeyNone uint8 = iota
		topKeyType
		topKeyDelta
		topKeyOutputIndex
	)
	state := sObjFirst
	i := 1
	var (
		foundType        bool
		foundDelta       bool
		foundOutputIndex bool
		currentTopKey    uint8
		meta             sseEventScanMeta
	)
	classifyKey := func(key []byte, depth int) {
		switch len(key) {
		case 4:
			if depth == 1 && !foundType && !meta.needFallback && string(key) == "type" {
				currentTopKey = topKeyType
			} else if string(key) == "data" {
				meta.flags |= sseFrameFlagHasData
			}
		case 5:
			switch string(key) {
			case "usage":
				meta.flags |= sseFrameFlagHasUsage
			case "error":
				meta.flags |= sseFrameFlagHasError
			case "delta":
				if depth == 1 && !foundDelta {
					currentTopKey = topKeyDelta
				}
			}
		case 6:
			if string(key) == "status" {
				meta.flags |= sseFrameFlagHasStatus
			}
		case 8:
			if string(key) == "function" {
				meta.flags |= sseFrameFlagHasToolCall
			}
		case 10:
			if string(key) == "tool_calls" {
				meta.flags |= sseFrameFlagHasToolCall
			}
		case 12:
			if depth == 1 && !foundOutputIndex && string(key) == "output_index" {
				currentTopKey = topKeyOutputIndex
			}
		case 13:
			if string(key) == "function_call" {
				meta.flags |= sseFrameFlagHasToolCall
			}
		}
	}
	for {
		for i < n {
			c := b[i]
			if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				break
			}
			i++
		}
		if i >= n {
			if state == sAfter && len(stack) == 0 {
				meta.valid = true
				if meta.flags&sseFrameFlagHasEscapedKey == 0 {
					if !foundDelta {
						meta.deltaState = sseDeltaAbsent
					}
					if !foundOutputIndex {
						meta.hasPlainOutputIndex = true
					}
				}
				return meta
			}
			return sseEventScanMeta{needFallback: true}
		}
		c := b[i]
		switch state {
		case sValue:
			if currentTopKey != topKeyNone {
				tk := currentTopKey
				currentTopKey = topKeyNone
				switch tk {
				case topKeyType:
					foundType = true
					if c == '"' {
						valStart := i + 1
						plainEnd := skipSafeJSONStringRun(b, valStart)
						if plainEnd < n && b[plainEnd] == '"' {
							meta.eventType = canonicalOpenAISSEEventTypeBytes(b[valStart:plainEnd])
							i = plainEnd + 1
							state = sAfter
							continue
						}
					}
					meta.needFallback = true
				case topKeyDelta:
					foundDelta = true
					if c == '"' {
						valStart := i + 1
						plainEnd := skipSafeJSONStringRun(b, valStart)
						if plainEnd < n && b[plainEnd] == '"' {
							meta.deltaStr = jsonView(b[valStart:plainEnd])
							meta.deltaState = sseDeltaPlainString
							i = plainEnd + 1
							state = sAfter
							continue
						}
					}
				case topKeyOutputIndex:
					foundOutputIndex = true
					if c >= '0' && c <= '9' {
						j := i
						val := 0
						if c == '0' {
							j = i + 1
						} else {
							for j < n && b[j] >= '0' && b[j] <= '9' && j-i < 7 {
								val = val*10 + int(b[j]-'0')
								j++
							}
						}
						if j == n || (b[j] != '.' && b[j] != 'e' && b[j] != 'E' && (b[j] < '0' || b[j] > '9')) {
							meta.outputIndex = val
							meta.hasPlainOutputIndex = true
							i = j
							state = sAfter
							continue
						}
					}
				}
			}
			switch {
			case c == '{':
				if len(stack) >= jsonMaxDepth {
					return sseEventScanMeta{needFallback: true}
				}
				stack = append(stack, '{')
				i++
				state = sObjFirst
			case c == '[':
				if len(stack) >= jsonMaxDepth {
					return sseEventScanMeta{needFallback: true}
				}
				stack = append(stack, '[')
				i++
				state = sArrFirst
			case c == '"':
				var ok bool
				if i, ok = validJSONString(b, i+1); !ok {
					return sseEventScanMeta{needFallback: true}
				}
				state = sAfter
			case c == '-' || (c >= '0' && c <= '9'):
				var ok bool
				if i, ok = validJSONNumber(b, i); !ok {
					return sseEventScanMeta{needFallback: true}
				}
				state = sAfter
			case c == 't':
				if !validJSONLiteral(b, i, "true") {
					return sseEventScanMeta{needFallback: true}
				}
				i += 4
				state = sAfter
			case c == 'f':
				if !validJSONLiteral(b, i, "false") {
					return sseEventScanMeta{needFallback: true}
				}
				i += 5
				state = sAfter
			case c == 'n':
				if !validJSONLiteral(b, i, "null") {
					return sseEventScanMeta{needFallback: true}
				}
				i += 4
				state = sAfter
			default:
				return sseEventScanMeta{needFallback: true}
			}
		case sObjFirst:
			switch c {
			case '}':
				stack = stack[:len(stack)-1]
				i++
				state = sAfter
			case '"':
				keyStart := i + 1
				plainEnd := skipSafeJSONStringRun(b, keyStart)
				if plainEnd < n && b[plainEnd] == '"' {
					i = plainEnd + 1
					classifyKey(b[keyStart:plainEnd], len(stack))
				} else {
					meta.flags |= sseFrameFlagHasEscapedKey
					if len(stack) == 1 && !foundType {
						meta.needFallback = true
					}
					var ok bool
					if i, ok = validJSONString(b, keyStart); !ok {
						return sseEventScanMeta{needFallback: true}
					}
				}
				state = sColon
			default:
				return sseEventScanMeta{needFallback: true}
			}
		case sKey:
			if c != '"' {
				return sseEventScanMeta{needFallback: true}
			}
			keyStart := i + 1
			plainEnd := skipSafeJSONStringRun(b, keyStart)
			if plainEnd < n && b[plainEnd] == '"' {
				i = plainEnd + 1
				classifyKey(b[keyStart:plainEnd], len(stack))
			} else {
				meta.flags |= sseFrameFlagHasEscapedKey
				if len(stack) == 1 && !foundType {
					meta.needFallback = true
				}
				var ok bool
				if i, ok = validJSONString(b, keyStart); !ok {
					return sseEventScanMeta{needFallback: true}
				}
			}
			state = sColon
		case sColon:
			if c != ':' {
				return sseEventScanMeta{needFallback: true}
			}
			i++
			state = sValue
		case sArrFirst:
			if c == ']' {
				stack = stack[:len(stack)-1]
				i++
				state = sAfter
			} else {
				state = sValue
			}
		case sAfter:
			if len(stack) == 0 {
				return sseEventScanMeta{needFallback: true}
			}
			if stack[len(stack)-1] == '{' {
				switch c {
				case ',':
					i++
					state = sKey
				case '}':
					stack = stack[:len(stack)-1]
					i++
				default:
					return sseEventScanMeta{needFallback: true}
				}
			} else {
				switch c {
				case ',':
					i++
					state = sValue
				case ']':
					stack = stack[:len(stack)-1]
					i++
				default:
					return sseEventScanMeta{needFallback: true}
				}
			}
		}
	}
}

func canonicalOpenAISSEEventTypeBytes(b []byte) string {
	return canonicalOpenAISSEEventTypeString(jsonView(bytes.TrimSpace(b)))
}

func canonicalOpenAISSEEventTypeString(s string) string {
	trimmed := strings.TrimSpace(s)
	switch trimmed {
	case "":
		return ""
	case "response.output_text.delta":
		return "response.output_text.delta"
	case "response.output_text.done":
		return "response.output_text.done"
	case "response.reasoning_summary_text.delta":
		return "response.reasoning_summary_text.delta"
	case "response.reasoning_summary_text.done":
		return "response.reasoning_summary_text.done"
	case "response.reasoning_text.delta":
		return "response.reasoning_text.delta"
	case "response.reasoning_text.done":
		return "response.reasoning_text.done"
	case "response.function_call_arguments.delta":
		return "response.function_call_arguments.delta"
	case "response.function_call_arguments.done":
		return "response.function_call_arguments.done"
	case "response.custom_tool_call_input.delta":
		return "response.custom_tool_call_input.delta"
	case "response.custom_tool_call_input.done":
		return "response.custom_tool_call_input.done"
	case "response.created":
		return "response.created"
	case "response.in_progress":
		return "response.in_progress"
	case "response.completed":
		return "response.completed"
	case "response.done":
		return "response.done"
	case "response.failed":
		return "response.failed"
	case "response.incomplete":
		return "response.incomplete"
	case "response.cancelled":
		return "response.cancelled"
	case "response.canceled":
		return "response.canceled"
	case "response.output_item.added":
		return "response.output_item.added"
	case "response.output_item.done":
		return "response.output_item.done"
	case "response.content_part.added":
		return "response.content_part.added"
	case "response.content_part.done":
		return "response.content_part.done"
	case "response.reasoning_summary_part.added":
		return "response.reasoning_summary_part.added"
	case "response.reasoning_summary_part.done":
		return "response.reasoning_summary_part.done"
	case "response.refusal.delta":
		return "response.refusal.delta"
	case "response.refusal.done":
		return "response.refusal.done"
	case "response.image_generation_call.partial_image":
		return "response.image_generation_call.partial_image"
	case "response.image_generation_call.generating":
		return "response.image_generation_call.generating"
	case "response.image_generation_call.in_progress":
		return "response.image_generation_call.in_progress"
	case "response.image_generation_call.completed":
		return "response.image_generation_call.completed"
	case "error":
		return "error"
	default:
		return strings.Clone(trimmed)
	}
}

func (f openAISSEDataFrame) isDone() bool {
	return bytes.Equal(f.trimmed, []byte("[DONE]"))
}

// normalizeFractionalCreatedAtForClient 把 Responses 帧里的浮点 created_at 收成整数。
// 部分 OpenAI 兼容上游把它序列化成 1790892388.0。下游若是官方版，created_at 是裸
// int64，整帧反序列化会失败、用量被记成 0。透传路径是字节级转发，必须在写出前改掉。
// 只改带小数点的数字，整数原样返回，避免无谓的重编码。
func normalizeFractionalCreatedAtForClient(payload []byte) ([]byte, bool) {
	if len(payload) == 0 || !bytes.Contains(payload, []byte("created_at")) {
		return payload, false
	}
	updated := payload
	changed := false
	for _, path := range []string{"created_at", "response.created_at"} {
		value := gjson.GetBytes(updated, path)
		if value.Type != gjson.Number || !strings.Contains(value.Raw, ".") {
			continue
		}
		seconds, err := strconv.ParseFloat(value.Raw, 64)
		if err != nil {
			continue
		}
		next, err := sjson.SetBytes(updated, path, int64(seconds))
		if err != nil {
			return payload, false
		}
		updated = next
		changed = true
	}
	return updated, changed
}

type openAISSEDataAccumulator struct {
	lines []string
}

func (a *openAISSEDataAccumulator) AddLine(line string, fn func([]byte)) {
	if fn == nil {
		return
	}
	trimmedLine := strings.TrimRight(line, "\r\n")
	if data, ok := extractOpenAISSEDataLine(trimmedLine); ok {
		a.lines = append(a.lines, data)
		return
	}
	if strings.TrimSpace(trimmedLine) == "" {
		a.Flush(fn)
	}
}

func (a *openAISSEDataAccumulator) Flush(fn func([]byte)) {
	if fn == nil || len(a.lines) == 0 {
		return
	}
	emitOpenAISSEDataPayloads(a.lines, fn)
	a.lines = a.lines[:0]
}

func forEachOpenAISSEDataPayload(body string, fn func([]byte)) {
	if fn == nil || strings.TrimSpace(body) == "" {
		return
	}
	var acc openAISSEDataAccumulator
	for _, line := range strings.Split(body, "\n") {
		acc.AddLine(line, fn)
	}
	acc.Flush(fn)
}

func forEachOpenAISSEFrame(body string, fn func(string, []byte)) {
	if fn == nil || strings.TrimSpace(body) == "" {
		return
	}
	var parser openAICompatSSEFrameParser
	emit := func(frame openAICompatSSEFrame, ok bool) {
		if !ok {
			return
		}
		emitData := func(value string) {
			value = strings.TrimSpace(value)
			if value == "" || value == "[DONE]" {
				return
			}
			data := []byte(value)
			fn(effectiveOpenAISSEEventType(data, frame.EventType), data)
		}
		if gjson.Valid(frame.Data) {
			emitData(frame.Data)
			return
		}
		for _, value := range strings.Split(frame.Data, "\n") {
			emitData(value)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		emit(parser.AddLine(strings.TrimRight(line, "\r")))
	}
	emit(parser.Finish())
}

func emitOpenAISSEDataPayloads(lines []string, fn func([]byte)) {
	if fn == nil || len(lines) == 0 {
		return
	}
	if len(lines) == 1 {
		emitOpenAISSEDataPayload(lines[0], fn)
		return
	}
	joined := strings.Join(lines, "\n")
	if gjson.Valid(joined) {
		emitOpenAISSEDataPayload(joined, fn)
		return
	}
	for _, line := range lines {
		emitOpenAISSEDataPayload(line, fn)
	}
}

func emitOpenAISSEDataPayload(data string, fn func([]byte)) {
	data = strings.TrimSpace(data)
	if data == "" || data == "[DONE]" {
		return
	}
	fn([]byte(data))
}
