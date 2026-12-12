package service

import (
	"errors"
	"strings"

	"github.com/tidwall/gjson"
)

var errInvalidResponsesDelta = errors.New("invalid upstream Responses delta")

const (
	// openAIResponsesEventMaxBytes caps a single buffered OpenAI Responses SSE
	// event after first-output commit (matching the OpenAI scanner token cap) so
	// an unterminated or oversized multi-line event cannot OOM or starve keepalive.
	openAIResponsesEventMaxBytes = int64(sseScannerTokenMaxOpenAI)
	openAIResponsesEventMaxLines = 4096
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

// newBoundedSSESplit caps bytes and lines. Keep the header with the payload
// until validation so a rejected event cannot prefix the downstream error.
type responsesEvent struct {
	lines []string
	data  []string
	name  string
	bytes int64
}

func (e *responsesEvent) wouldExceed(incomingBytes, maxBytes int64, maxLines int) bool {
	if maxLines > 0 && len(e.lines) >= maxLines {
		return true
	}
	if maxBytes > 0 && e.bytes+incomingBytes > maxBytes {
		return true
	}
	return false
}

func (e *responsesEvent) add(line string) {
	e.lines = append(e.lines, line)
	e.bytes += int64(len(line)) + 1
	switch {
	case line == "event":
		e.name = ""
	case line == "data":
		e.data = append(e.data, "")
	case strings.HasPrefix(line, "event:"):
		e.name = strings.TrimSpace(line[6:])
	case strings.HasPrefix(line, "data:"):
		e.data = append(e.data, strings.TrimPrefix(line[5:], " "))
	}
}

func (e *responsesEvent) reset() {
	clear(e.lines)
	clear(e.data)
	e.lines = e.lines[:0]
	e.data = e.data[:0]
	e.name = ""
	e.bytes = 0
}

func isResponsesDelta(name string) bool {
	return name == "response.output_text.delta" || name == "response.function_call_arguments.delta"
}

func (e *responsesEvent) payload() (string, bool) {
	data := strings.Join(e.data, "\n")
	if len(e.data) == 0 {
		return "", true
	}
	if !gjson.Valid(data) {
		// A truncated type may be invisible to a JSON path lookup.
		cut := isResponsesDelta(e.name) || isResponsesDelta(gjson.Get(data, "type").String()) ||
			strings.Contains(data, `"response.output_text.`) || strings.Contains(data, `"response.function_call_arguments.`)
		return data, !cut
	}
	if len(e.data) > 1 {
		// JSON line breaks outside strings are whitespace. Feed one document to
		// the existing routing, transformation and usage code, retaining comments.
		lines := e.lines[:0]
		for _, line := range e.lines {
			if line != "data" && !strings.HasPrefix(line, "data:") {
				lines = append(lines, line)
			}
		}
		clear(e.lines[len(lines):])
		e.lines = append(e.lines, "data: "+strings.ReplaceAll(data, "\n", " "))
	}
	return data, true
}
