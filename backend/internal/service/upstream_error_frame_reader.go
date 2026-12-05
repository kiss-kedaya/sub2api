package service

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

const upstreamErrorFrameBufRetainCap = 64 << 10

var (
	sseDoneSentinelBytes  = []byte("[DONE]")
	sseEventPrefixBytes   = []byte("event:")
	sseErrorEventBytes    = []byte("error")
	sseDataLinePrefixByte = []byte("data: ")
)

type upstreamErrorFrameReader struct {
	reader     *bufio.Reader
	limit      int64
	pending    []byte
	buf        []byte
	err        error
	errorLimit int64
}

var errUpstreamErrorFrameTooLarge = errors.New("upstream error event exceeds size limit")

func newUpstreamErrorFrameReader(reader io.Reader, limit int64) io.Reader {
	return &upstreamErrorFrameReader{reader: bufio.NewReader(reader), limit: limit}
}

// A separate optional limit bounds named SSE errors before the frame buffer
// allocates the much larger limit used for regular model output.
func newUpstreamErrorFrameReaderWithErrorLimit(reader io.Reader, limit, errorLimit int64) io.Reader {
	return &upstreamErrorFrameReader{reader: bufio.NewReader(reader), limit: limit, errorLimit: errorLimit}
}

func (reader *upstreamErrorFrameReader) Read(target []byte) (int, error) {
	if len(target) == 0 {
		return 0, nil
	}
	for len(reader.pending) == 0 {
		if reader.err != nil {
			return 0, reader.err
		}
		frame, err := reader.readFrame()
		reader.err = err
		reader.pending = frame
	}
	count := copy(target, reader.pending)
	reader.pending = reader.pending[count:]
	return count, nil
}

func trimRightCRLFBytes(b []byte) []byte {
	end := len(b)
	for end > 0 && (b[end-1] == '\n' || b[end-1] == '\r') {
		end--
	}
	return b[:end]
}

func isSSEErrorEventLineBytes(trimmed []byte) bool {
	if !bytes.HasPrefix(trimmed, sseEventPrefixBytes) {
		return false
	}
	return bytes.Equal(bytes.TrimSpace(trimmed[len(sseEventPrefixBytes):]), sseErrorEventBytes)
}

func isCompleteSingleLineSSEPayloadBytes(data []byte) bool {
	if bytes.Equal(data, sseDoneSentinelBytes) {
		return true
	}
	// Fast check: a complete single-line JSON document must end with a valid
	// JSON token boundary; validJSON validates RFC 8259 without allocations.
	return validJSON(data)
}

func compactMultilineUpstreamErrorFrame(rawFrame []byte) ([]byte, bool) {
	var parser openAICompatSSEFrameParser
	var parsed openAICompatSSEFrame
	ready := false
	pos := 0
	for pos < len(rawFrame) {
		nl := bytes.IndexByte(rawFrame[pos:], '\n')
		var line []byte
		if nl < 0 {
			line = rawFrame[pos:]
			pos = len(rawFrame)
		} else {
			line = rawFrame[pos : pos+nl+1]
			pos += nl + 1
		}
		text := string(trimRightCRLFBytes(line))
		parsed, ready = parser.AddLine(text)
	}
	if !ready {
		parsed, ready = parser.Finish()
	}
	if !ready {
		return nil, false
	}
	payloadBytes := []byte(parsed.Data)
	if !(upstreamFinancialFailureEnvelope(payloadBytes) || (parsed.EventType == "error" && IsUpstreamFinancialError(0, payloadBytes))) {
		return nil, false
	}
	var compact bytes.Buffer
	if json.Compact(&compact, payloadBytes) != nil {
		return nil, false
	}
	out := make([]byte, 0, len("event: error\ndata: \n\n")+compact.Len())
	out = append(out, "event: error\ndata: "...)
	out = append(out, compact.Bytes()...)
	out = append(out, '\n', '\n')
	return out, true
}

func (reader *upstreamErrorFrameReader) readFrame() ([]byte, error) {
	if cap(reader.buf) > upstreamErrorFrameBufRetainCap {
		reader.buf = nil
	} else {
		reader.buf = reader.buf[:0]
	}
	dataLines := 0
	plainJSON := false
	lineStart := 0
	namedError := false
	for {
		line, err := reader.reader.ReadSlice('\n')
		if namedError && reader.errorLimit > 0 && int64(len(reader.buf)+len(line)) > reader.errorLimit {
			return nil, errUpstreamErrorFrameTooLarge
		}
		if int64(len(reader.buf)+len(line)) > reader.limit {
			return nil, bufio.ErrTooLong
		}
		if len(reader.buf) == 0 && err != bufio.ErrBufferFull {
			trimmed := trimRightCRLFBytes(line)
			if len(trimmed) == 0 || trimmed[0] == ':' {
				return line, err
			}
			if data, ok := extractOpenAISSEDataLineBytes(trimmed); ok && isCompleteSingleLineSSEPayloadBytes(data) {
				return line, err
			}
		}
		reader.buf = append(reader.buf, line...)
		if err == bufio.ErrBufferFull {
			continue
		}
		line = reader.buf[lineStart:]
		lineStart = len(reader.buf)
		if dataLines == 0 {
			trimmedBuf := bytes.TrimSpace(reader.buf)
			plainJSON = len(trimmedBuf) > 0 && (trimmedBuf[0] == '{' || trimmedBuf[0] == '[')
		}
		if plainJSON {
			if err != nil || validJSON(reader.buf) {
				body := reader.buf
				if upstreamFinancialFailureEnvelope(body) {
					var failure any = json.RawMessage(body)
					if !validJSON(body) {
						failure = string(body)
					}
					payload, _ := json.Marshal(map[string]any{"type": "error", "error": failure})
					out := make([]byte, 0, len(sseDataLinePrefixByte)+len(payload)+2)
					out = append(out, sseDataLinePrefixByte...)
					out = append(out, payload...)
					out = append(out, '\n', '\n')
					return out, err
				}
				return body, err
			}
			continue
		}
		trimmed := trimRightCRLFBytes(line)
		if isSSEErrorEventLineBytes(trimmed) {
			namedError = true
			if reader.errorLimit > 0 && int64(len(reader.buf)) > reader.errorLimit {
				return nil, errUpstreamErrorFrameTooLarge
			}
		}
		if len(reader.buf) == len(line) && len(trimmed) > 0 && trimmed[0] == ':' {
			return reader.buf, err
		}
		if data, ok := extractOpenAISSEDataLineBytes(trimmed); ok {
			dataLines++
			if dataLines == 1 && isCompleteSingleLineSSEPayloadBytes(data) {
				return reader.buf, err
			}
		}
		if len(trimmed) == 0 || err != nil {
			if dataLines > 1 {
				if compacted, ok := compactMultilineUpstreamErrorFrame(reader.buf); ok {
					return compacted, err
				}
			}
			return reader.buf, err
		}
	}
}
