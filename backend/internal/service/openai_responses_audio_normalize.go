package service

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type openAIResponsesAudioPartPatch struct {
	path        string
	setType     string
	setAudioURL string
	delFields   []string
}

// normalizeOpenAIResponsesInputAudioParts surgically converts Chat-Completions-style
// audio parts inside OpenAI Responses API payloads (such as
// {"type":"input_audio","input_audio":{"data":"...","format":"wav"}} or
// {"type":"audio_url","audio_url":{"url":"..."}}) into the canonical Responses
// format ({"type":"input_audio","audio_url":"data:audio/<mime>;base64,..."}).
//
// Valid canonical parts and requests without audio parts are returned untouched
// (byte-for-byte identical) to preserve prompt-cache key order and avoid copies.
func normalizeOpenAIResponsesInputAudioParts(body []byte) ([]byte, bool, error) {
	if len(body) == 0 ||
		(!bytes.Contains(body, []byte(`"input_audio"`)) &&
			!bytes.Contains(body, []byte(`"audio_url"`)) &&
			!bytes.Contains(body, []byte(`\u`))) {
		return body, false, nil
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, false, nil
	}

	var patches []openAIResponsesAudioPartPatch
	itemIdx := 0
	input.ForEach(func(_, item gjson.Result) bool {
		itemPath := fmt.Sprintf("input.%d", itemIdx)
		if patch, ok := planOpenAIResponsesAudioPartPatch(item, itemPath); ok {
			patches = append(patches, patch)
		}
		if content := item.Get("content"); content.IsArray() {
			partIdx := 0
			content.ForEach(func(_, part gjson.Result) bool {
				if patch, ok := planOpenAIResponsesAudioPartPatch(part, fmt.Sprintf("%s.content.%d", itemPath, partIdx)); ok {
					patches = append(patches, patch)
				}
				partIdx++
				return true
			})
		}
		if output := item.Get("output"); output.IsArray() {
			partIdx := 0
			output.ForEach(func(_, part gjson.Result) bool {
				if patch, ok := planOpenAIResponsesAudioPartPatch(part, fmt.Sprintf("%s.output.%d", itemPath, partIdx)); ok {
					patches = append(patches, patch)
				}
				partIdx++
				return true
			})
		}
		itemIdx++
		return true
	})

	if len(patches) == 0 {
		return body, false, nil
	}

	out := body
	for _, patch := range patches {
		var err error
		if patch.setType != "" {
			out, err = sjson.SetBytes(out, patch.path+".type", patch.setType)
			if err != nil {
				return body, false, fmt.Errorf("normalize Responses audio type at %s: %w", patch.path, err)
			}
		}
		if patch.setAudioURL != "" {
			out, err = sjson.SetBytes(out, patch.path+".audio_url", patch.setAudioURL)
			if err != nil {
				return body, false, fmt.Errorf("normalize Responses audio_url at %s: %w", patch.path, err)
			}
		}
		for _, field := range patch.delFields {
			out, err = sjson.DeleteBytes(out, patch.path+"."+field)
			if err != nil {
				return body, false, fmt.Errorf("delete legacy Responses audio field %s.%s: %w", patch.path, field, err)
			}
		}
	}
	return out, true, nil
}

func planOpenAIResponsesAudioPartPatch(part gjson.Result, path string) (openAIResponsesAudioPartPatch, bool) {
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
				path:        path,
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
				path:        path,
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
				path:        path,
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
			path:    path,
			setType: "input_audio",
		}, true
	}
	if objectAudioURL != "" {
		patch := openAIResponsesAudioPartPatch{
			path:        path,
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
			path:        path,
			setType:     "input_audio",
			setAudioURL: nestedAudioURL,
			delFields:   []string{"input_audio"},
		}, true
	}
	if fileID != "" {
		return openAIResponsesAudioPartPatch{
			path:    path,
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
