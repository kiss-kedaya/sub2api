package service

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	// Cap scanned and patched parts per request to guard against degenerate
	// JSON-bomb payloads while comfortably handling large multi-turn inputs.
	maxOpenAIResponsesAudioNormalizeScannedParts = 65536
	maxOpenAIResponsesAudioNormalizePatches      = 16384
)

type openAIResponsesAudioPartPatch struct {
	setType     string
	setAudioURL string
	delFields   []string
}

type openAIResponsesAudioPartSpan struct {
	start int
	end   int
	raw   []byte
}

// normalizeOpenAIResponsesInputAudioParts surgically converts Chat-Completions-style
// audio parts inside OpenAI Responses API payloads (such as
// {"type":"input_audio","input_audio":{"data":"...","format":"wav"}} or
// {"type":"audio_url","audio_url":{"url":"..."}}) into the canonical Responses
// format ({"type":"input_audio","audio_url":"data:audio/<mime>;base64,..."}).
//
// Valid canonical parts and requests without audio parts are returned untouched
// (byte-for-byte identical) to preserve prompt-cache key order and avoid copies.
// Rewriting is performed per-part and stitched in a single O(N) pass to prevent
// O(N^2) CPU amplification on payloads with thousands of audio parts.
func normalizeOpenAIResponsesInputAudioParts(body []byte) ([]byte, bool, error) {
	if len(body) == 0 ||
		(!bytes.Contains(body, []byte("input_audio")) &&
			!bytes.Contains(body, []byte("audio_url")) &&
			!HasJSONIdentifierUnicodeEscape(body)) {
		return body, false, nil
	}
	input := gjson.Get(jsonView(body), "input")
	if !input.IsArray() {
		return body, false, nil
	}

	var (
		spans        []openAIResponsesAudioPartSpan
		scannedParts int
		patchErr     error
	)

	collectPart := func(part gjson.Result) bool {
		if scannedParts >= maxOpenAIResponsesAudioNormalizeScannedParts || len(spans) >= maxOpenAIResponsesAudioNormalizePatches {
			return false
		}
		scannedParts++
		patch, ok := planOpenAIResponsesAudioPartPatch(part)
		if !ok {
			return false
		}
		start := part.Index
		end := start + len(part.Raw)
		if start <= 0 || end > len(body) || !bytes.Equal(body[start:end], []byte(part.Raw)) {
			patchErr = fmt.Errorf("normalize Responses audio: invalid part span [%d:%d]", start, end)
			return true
		}
		rewritten, err := applyOpenAIResponsesAudioPartPatch([]byte(part.Raw), patch)
		if err != nil {
			patchErr = err
			return true
		}
		spans = append(spans, openAIResponsesAudioPartSpan{
			start: start,
			end:   end,
			raw:   rewritten,
		})
		return true
	}

	input.ForEach(func(_, item gjson.Result) bool {
		if patchErr != nil || scannedParts >= maxOpenAIResponsesAudioNormalizeScannedParts || len(spans) >= maxOpenAIResponsesAudioNormalizePatches {
			return false
		}
		if collectPart(item) {
			return patchErr == nil
		}
		if content := item.Get("content"); content.IsArray() {
			content.ForEach(func(_, part gjson.Result) bool {
				if patchErr != nil || scannedParts >= maxOpenAIResponsesAudioNormalizeScannedParts || len(spans) >= maxOpenAIResponsesAudioNormalizePatches {
					return false
				}
				collectPart(part)
				return patchErr == nil
			})
		}
		if patchErr != nil {
			return false
		}
		if output := item.Get("output"); output.IsArray() {
			output.ForEach(func(_, part gjson.Result) bool {
				if patchErr != nil || scannedParts >= maxOpenAIResponsesAudioNormalizeScannedParts || len(spans) >= maxOpenAIResponsesAudioNormalizePatches {
					return false
				}
				collectPart(part)
				return patchErr == nil
			})
		}
		return patchErr == nil
	})

	if patchErr != nil {
		return body, false, patchErr
	}
	if len(spans) == 0 {
		return body, false, nil
	}

	slices.SortFunc(spans, func(a, b openAIResponsesAudioPartSpan) int {
		return a.start - b.start
	})

	totalLen := len(body)
	for _, span := range spans {
		totalLen += len(span.raw) - (span.end - span.start)
	}
	if totalLen < 0 {
		totalLen = len(body)
	}

	var buf bytes.Buffer
	buf.Grow(totalLen)
	cursor := 0
	for _, span := range spans {
		if span.start < cursor || span.end > len(body) || span.start >= span.end {
			return body, false, fmt.Errorf("normalize Responses audio: overlapping or invalid span [%d:%d] at cursor %d", span.start, span.end, cursor)
		}
		_, _ = buf.Write(body[cursor:span.start])
		_, _ = buf.Write(span.raw)
		cursor = span.end
	}
	_, _ = buf.Write(body[cursor:])
	return buf.Bytes(), true, nil
}

func applyOpenAIResponsesAudioPartPatch(partBytes []byte, patch openAIResponsesAudioPartPatch) ([]byte, error) {
	out := partBytes
	var err error
	if patch.setType != "" {
		out, err = sjson.SetBytes(out, "type", patch.setType)
		if err != nil {
			return nil, fmt.Errorf("normalize Responses audio type: %w", err)
		}
	}
	if patch.setAudioURL != "" {
		out, err = sjson.SetBytes(out, "audio_url", patch.setAudioURL)
		if err != nil {
			return nil, fmt.Errorf("normalize Responses audio_url: %w", err)
		}
	}
	for _, field := range patch.delFields {
		out, err = sjson.DeleteBytes(out, field)
		if err != nil {
			return nil, fmt.Errorf("delete legacy Responses audio field %s: %w", field, err)
		}
	}
	return out, nil
}

func planOpenAIResponsesAudioPartPatch(part gjson.Result) (openAIResponsesAudioPartPatch, bool) {
	if !part.IsObject() {
		return openAIResponsesAudioPartPatch{}, false
	}
	typ := strings.TrimSpace(part.Get("type").String())
	if typ != "input_audio" && typ != "audio_url" {
		return openAIResponsesAudioPartPatch{}, false
	}

	audioURLField := part.Get("audio_url")
	hasValidStringAudioURL := audioURLField.Type == gjson.String &&
		strings.TrimSpace(audioURLField.String()) != "" &&
		!apicompat.IsEmptyBase64DataURI(audioURLField.String())

	objectAudioURL := ""
	if audioURLField.IsObject() {
		if u := strings.TrimSpace(audioURLField.Get("url").String()); u != "" && !apicompat.IsEmptyBase64DataURI(u) {
			objectAudioURL = u
		}
	}

	fileID := ""
	if fid := part.Get("file_id"); fid.Type == gjson.String {
		fileID = strings.TrimSpace(fid.String())
	}

	nestedInputAudio := part.Get("input_audio")
	nestedAudioURL := ""
	if nestedInputAudio.IsObject() {
		nestedAudioURL = buildResponsesAudioDataURI(
			nestedInputAudio.Get("data").String(),
			nestedInputAudio.Get("format").String(),
		)
	}

	flatAudioURL := ""
	if dataField := part.Get("data"); dataField.Type == gjson.String {
		flatAudioURL = buildResponsesAudioDataURI(
			dataField.String(),
			part.Get("format").String(),
		)
	}

	if typ == "input_audio" {
		if hasValidStringAudioURL {
			return openAIResponsesAudioPartPatch{}, false
		}
		if objectAudioURL != "" {
			patch := openAIResponsesAudioPartPatch{
				setAudioURL: objectAudioURL,
			}
			if nestedInputAudio.Exists() {
				patch.delFields = append(patch.delFields, "input_audio")
			}
			return patch, true
		}
		if fileID != "" {
			return openAIResponsesAudioPartPatch{}, false
		}
		if nestedAudioURL != "" {
			return openAIResponsesAudioPartPatch{
				setAudioURL: nestedAudioURL,
				delFields:   []string{"input_audio"},
			}, true
		}
		if flatAudioURL != "" {
			delFields := []string{"data"}
			if part.Get("format").Exists() {
				delFields = append(delFields, "format")
			}
			return openAIResponsesAudioPartPatch{
				setAudioURL: flatAudioURL,
				delFields:   delFields,
			}, true
		}
		return openAIResponsesAudioPartPatch{}, false
	}

	// typ == "audio_url": rewrite to canonical "input_audio" only when a valid
	// audio payload or file_id is present.
	if hasValidStringAudioURL {
		return openAIResponsesAudioPartPatch{
			setType: "input_audio",
		}, true
	}
	if objectAudioURL != "" {
		patch := openAIResponsesAudioPartPatch{
			setType:     "input_audio",
			setAudioURL: objectAudioURL,
		}
		if nestedInputAudio.Exists() {
			patch.delFields = append(patch.delFields, "input_audio")
		}
		return patch, true
	}
	if nestedAudioURL != "" {
		return openAIResponsesAudioPartPatch{
			setType:     "input_audio",
			setAudioURL: nestedAudioURL,
			delFields:   []string{"input_audio"},
		}, true
	}
	if fileID != "" {
		return openAIResponsesAudioPartPatch{
			setType: "input_audio",
		}, true
	}
	return openAIResponsesAudioPartPatch{}, false
}

func buildResponsesAudioDataURI(rawData, format string) string {
	trimmed := strings.TrimSpace(rawData)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "data:") {
		if apicompat.IsEmptyBase64DataURI(trimmed) {
			return ""
		}
		return trimmed
	}
	return "data:" + apicompat.AudioFormatToMIME(format) + ";base64," + trimmed
}
