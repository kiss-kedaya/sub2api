package service

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// openAISSEDataFrame validates one SSE data payload and caches the effective
// event type plus a reusable gjson root. Hot-path consumers must use this
// metadata instead of independently validating and rescanning the same frame.
type openAISSEDataFrame struct {
	data             []byte
	trimmed          []byte
	root             gjson.Result
	validJSON        bool
	payloadEventType string
	eventType        string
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
			valid, payloadType, needFallback := validateAndExtractSSEEventType(trimmed)
			frame.validJSON = valid
			if valid && !needFallback {
				frame.payloadEventType = payloadType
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

// validateAndExtractSSEEventType validates a JSON object starting at b[0]=='{'
// with the same RFC 8259 rules as validJSON while extracting the first
// top-level plain string "type" field in the same SWAR pass.
func validateAndExtractSSEEventType(b []byte) (valid bool, eventType string, needFallback bool) {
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
	state := sObjFirst
	i := 1
	foundType := false
	currentKeyIsType := false
	for {
		for i < n {
			c := b[i]
			if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
				break
			}
			i++
		}
		if i >= n {
			return state == sAfter && len(stack) == 0, eventType, needFallback
		}
		c := b[i]
		switch state {
		case sValue:
			if currentKeyIsType {
				currentKeyIsType = false
				foundType = true
				if c == '"' {
					valStart := i + 1
					plainEnd := skipSafeJSONStringRun(b, valStart)
					if plainEnd < n && b[plainEnd] == '"' {
						eventType = canonicalOpenAISSEEventTypeBytes(b[valStart:plainEnd])
						i = plainEnd + 1
						state = sAfter
						continue
					}
				}
				needFallback = true
			}
			switch {
			case c == '{':
				if len(stack) >= jsonMaxDepth {
					return false, "", true
				}
				stack = append(stack, '{')
				i++
				state = sObjFirst
			case c == '[':
				if len(stack) >= jsonMaxDepth {
					return false, "", true
				}
				stack = append(stack, '[')
				i++
				state = sArrFirst
			case c == '"':
				var ok bool
				if i, ok = validJSONString(b, i+1); !ok {
					return false, "", true
				}
				state = sAfter
			case c == '-' || (c >= '0' && c <= '9'):
				var ok bool
				if i, ok = validJSONNumber(b, i); !ok {
					return false, "", true
				}
				state = sAfter
			case c == 't':
				if !validJSONLiteral(b, i, "true") {
					return false, "", true
				}
				i += 4
				state = sAfter
			case c == 'f':
				if !validJSONLiteral(b, i, "false") {
					return false, "", true
				}
				i += 5
				state = sAfter
			case c == 'n':
				if !validJSONLiteral(b, i, "null") {
					return false, "", true
				}
				i += 4
				state = sAfter
			default:
				return false, "", true
			}
		case sObjFirst:
			switch c {
			case '}':
				stack = stack[:len(stack)-1]
				i++
				state = sAfter
			case '"':
				if len(stack) == 1 && !foundType && !needFallback {
					keyStart := i + 1
					plainEnd := skipSafeJSONStringRun(b, keyStart)
					if plainEnd < n && b[plainEnd] == '"' {
						i = plainEnd + 1
						if plainEnd-keyStart == 4 && string(b[keyStart:plainEnd]) == "type" {
							currentKeyIsType = true
						}
					} else {
						needFallback = true
						var ok bool
						if i, ok = validJSONString(b, keyStart); !ok {
							return false, "", true
						}
					}
				} else {
					var ok bool
					if i, ok = validJSONString(b, i+1); !ok {
						return false, "", true
					}
				}
				state = sColon
			default:
				return false, "", true
			}
		case sKey:
			if c != '"' {
				return false, "", true
			}
			if len(stack) == 1 && !foundType && !needFallback {
				keyStart := i + 1
				plainEnd := skipSafeJSONStringRun(b, keyStart)
				if plainEnd < n && b[plainEnd] == '"' {
					i = plainEnd + 1
					if plainEnd-keyStart == 4 && string(b[keyStart:plainEnd]) == "type" {
						currentKeyIsType = true
					}
				} else {
					needFallback = true
					var ok bool
					if i, ok = validJSONString(b, keyStart); !ok {
						return false, "", true
					}
				}
			} else {
				var ok bool
				if i, ok = validJSONString(b, i+1); !ok {
					return false, "", true
				}
			}
			state = sColon
		case sColon:
			if c != ':' {
				return false, "", true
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
				return false, "", true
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
					return false, "", true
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
					return false, "", true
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
