package service

import (
	"bytes"
	"errors"
	"slices"
	"unsafe"

	"github.com/tidwall/gjson"
)

var (
	errInvalidResponsesDelta         = errors.New("invalid upstream Responses delta")
	responsesOutputTextPrefixBytes   = []byte(`"response.output_text.`)
	responsesFuncCallArgsPrefixBytes = []byte(`"response.function_call_arguments.`)
	openAISSEDoneBytes               = []byte("[DONE]")
)

const (
	// openAIResponsesEventMaxBytes caps a single buffered OpenAI Responses SSE
	// event after first-output commit (matching the OpenAI scanner token cap) so
	// an unterminated or oversized multi-line event cannot OOM or starve keepalive.
	openAIResponsesEventMaxBytes = int64(sseScannerTokenMaxOpenAI)
	openAIResponsesEventMaxLines = 4096
	responsesEventMaxRetainCap   = 64 * 1024
)

func resolveOpenAIResponsesEventMaxBytes(maxLineSize int) int64 {
	if maxLineSize > 0 && int64(maxLineSize) < openAIResponsesEventMaxBytes {
		return int64(maxLineSize)
	}
	return openAIResponsesEventMaxBytes
}

// IsOpenAIInvalidResponsesDeltaError reports whether err indicates an upstream
// OpenAI Responses delta frame was truncated or malformed and already rejected
// with an SSE error event.
func IsOpenAIInvalidResponsesDeltaError(err error) bool {
	return errors.Is(err, errInvalidResponsesDelta)
}

type responsesEventSpan struct {
	start, end int
}

// newBoundedSSESplit caps bytes and lines. Keep the header with the payload
// until validation so a rejected event cannot prefix the downstream error.
// Lines are stored in a single reusable flat byte buffer with slice spans so
// hot Responses SSE streaming avoids per-line string/[]byte heap copies.
type responsesEvent struct {
	buf       []byte
	joinedBuf []byte
	lineSpans []responsesEventSpan
	dataSpans []responsesEventSpan
	nameStart int
	nameEnd   int
	bytes     int64
}

func (e *responsesEvent) lineCount() int {
	return len(e.lineSpans)
}

func (e *responsesEvent) lineBytes(i int) []byte {
	sp := e.lineSpans[i]
	return e.buf[sp.start:sp.end]
}

func (e *responsesEvent) nameBytes() []byte {
	return e.buf[e.nameStart:e.nameEnd]
}

func (e *responsesEvent) wouldExceed(incomingBytes, maxBytes int64, maxLines int) bool {
	if maxLines > 0 && len(e.lineSpans) >= maxLines {
		return true
	}
	if maxBytes > 0 && e.bytes+incomingBytes > maxBytes {
		return true
	}
	return false
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r'
}

func (e *responsesEvent) addBytes(line []byte) {
	start := len(e.buf)
	e.buf = append(e.buf, line...)
	end := len(e.buf)
	e.lineSpans = append(e.lineSpans, responsesEventSpan{start: start, end: end})
	e.bytes += int64(len(line)) + 1
	switch {
	case len(line) == 5 && string(line) == "event":
		e.nameStart, e.nameEnd = 0, 0
	case len(line) == 4 && string(line) == "data":
		e.dataSpans = append(e.dataSpans, responsesEventSpan{})
	case len(line) >= 6 && string(line[:6]) == "event:":
		ns := start + 6
		ne := end
		for ns < ne && isASCIIWhitespace(e.buf[ns]) {
			ns++
		}
		for ne > ns && isASCIIWhitespace(e.buf[ne-1]) {
			ne--
		}
		if ns < ne && (e.buf[ns] >= 0x80 || e.buf[ne-1] >= 0x80) {
			trimmed := bytes.TrimSpace(e.buf[ns:ne])
			if len(trimmed) == 0 {
				ns, ne = 0, 0
			} else {
				off := int(uintptr(unsafe.Pointer(unsafe.SliceData(trimmed))) - uintptr(unsafe.Pointer(unsafe.SliceData(e.buf))))
				ns, ne = off, off+len(trimmed)
			}
		}
		e.nameStart, e.nameEnd = ns, ne
	case len(line) >= 5 && string(line[:5]) == "data:":
		ds := start + 5
		if ds < end && e.buf[ds] == ' ' {
			ds++
		}
		e.dataSpans = append(e.dataSpans, responsesEventSpan{start: ds, end: end})
	}
}

func (e *responsesEvent) reset() {
	if cap(e.buf) > responsesEventMaxRetainCap {
		e.buf = nil
	} else {
		e.buf = e.buf[:0]
	}
	if cap(e.joinedBuf) > responsesEventMaxRetainCap {
		e.joinedBuf = nil
	} else {
		e.joinedBuf = e.joinedBuf[:0]
	}
	if cap(e.lineSpans) > 64 {
		e.lineSpans = nil
	} else {
		e.lineSpans = e.lineSpans[:0]
	}
	if cap(e.dataSpans) > 64 {
		e.dataSpans = nil
	} else {
		e.dataSpans = e.dataSpans[:0]
	}
	e.nameStart = 0
	e.nameEnd = 0
	e.bytes = 0
}

func isResponsesDelta(name string) bool {
	return name == "response.output_text.delta" || name == "response.function_call_arguments.delta"
}

func isResponsesDeltaBytes(name []byte) bool {
	return string(name) == "response.output_text.delta" || string(name) == "response.function_call_arguments.delta"
}

func (e *responsesEvent) payloadBytes() ([]byte, bool) {
	if len(e.dataSpans) == 0 {
		return nil, true
	}
	var data []byte
	if len(e.dataSpans) == 1 {
		sp := e.dataSpans[0]
		data = e.buf[sp.start:sp.end]
	} else {
		total := len(e.dataSpans) - 1
		for _, sp := range e.dataSpans {
			total += sp.end - sp.start
		}
		e.joinedBuf = slices.Grow(e.joinedBuf[:0], total)
		for i, sp := range e.dataSpans {
			if i > 0 {
				e.joinedBuf = append(e.joinedBuf, '\n')
			}
			e.joinedBuf = append(e.joinedBuf, e.buf[sp.start:sp.end]...)
		}
		data = e.joinedBuf
	}
	if !validJSON(data) && !gjson.ValidBytes(data) {
		// A truncated type may be invisible to a JSON path lookup.
		cut := isResponsesDeltaBytes(e.nameBytes()) ||
			isResponsesDelta(gjson.Get(jsonView(data), "type").String()) ||
			bytes.Contains(data, responsesOutputTextPrefixBytes) ||
			bytes.Contains(data, responsesFuncCallArgsPrefixBytes)
		return data, !cut
	}
	if len(e.dataSpans) > 1 {
		// JSON line breaks outside strings are whitespace. Feed one document to
		// the existing routing, transformation and usage code, retaining comments.
		kept := e.lineSpans[:0]
		for _, sp := range e.lineSpans {
			ln := e.buf[sp.start:sp.end]
			if (len(ln) == 4 && string(ln) == "data") || (len(ln) >= 5 && string(ln[:5]) == "data:") {
				continue
			}
			kept = append(kept, sp)
		}
		e.lineSpans = kept
		lineStart := len(e.buf)
		e.buf = append(e.buf, "data: "...)
		for _, b := range data {
			if b == '\n' {
				e.buf = append(e.buf, ' ')
			} else {
				e.buf = append(e.buf, b)
			}
		}
		e.lineSpans = append(e.lineSpans, responsesEventSpan{start: lineStart, end: len(e.buf)})
	}
	return data, true
}
