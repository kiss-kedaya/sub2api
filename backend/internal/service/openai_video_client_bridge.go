package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	openAIVideoClientMetadataToolName = "__sub2_video_metadata"
	openAIVideoClientReadToolName     = "__sub2_video_read"

	// Security & anti-OOM bounds for client-supplied video_read_call_output media.
	MaxClientVideoBridgeFrames          = 32
	MaxClientVideoBridgeFrameBytes      = int64(4 << 20)  // 4 MiB decoded per frame
	MaxClientVideoBridgeAudioBytes      = int64(8 << 20)  // 8 MiB decoded audio
	MaxClientVideoBridgeTotalMediaBytes = int64(16 << 20) // 16 MiB total decoded media per request
	MaxClientVideoBridgeBodyBytes       = int64(24 << 20) // 24 MiB rewritten JSON body cap
	maxClientVideoBridgeSSEBufferBytes  = 16 << 20
	maxClientVideoBridgeCallArgsBytes   = 1 << 20 // 1 MiB cap on buffered internal function_call arguments
)

var allowedClientVideoImageMIMEs = map[string]string{
	"image/jpeg": "image/jpeg",
	"image/jpg":  "image/jpeg",
	"image/png":  "image/png",
	"image/webp": "image/webp",
}

var allowedClientVideoAudioMIMEs = map[string]string{
	"audio/wav":   "audio/wav",
	"audio/x-wav": "audio/wav",
	"audio/mpeg":  "audio/mpeg",
	"audio/mp3":   "audio/mpeg",
	"audio/mp4":   "audio/mp4",
	"audio/m4a":   "audio/mp4",
	"audio/x-m4a": "audio/mp4",
	"audio/aac":   "audio/aac",
	"audio/ogg":   "audio/ogg",
	"audio/webm":  "audio/webm",
}

var clientVideoMetadataToolDef = map[string]any{
	"type":        "function",
	"name":        openAIVideoClientMetadataToolName,
	"description": "Retrieve metadata (duration_seconds, width, height, source_fps, has_audio) for a client-side video referenced by video_id. Always inspect metadata before reading frames or audio.",
	"parameters": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"video_id": map[string]any{
				"type":        "string",
				"description": "Identifier of the client video from input_video_reference",
			},
		},
		"required":             []string{"video_id"},
		"additionalProperties": false,
	},
}

var clientVideoReadToolDef = map[string]any{
	"type":        "function",
	"name":        openAIVideoClientReadToolName,
	"description": "Read sampled video frames and/or audio from a client-side video over interval [start_seconds, end_seconds].",
	"parameters": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"video_id": map[string]any{
				"type":        "string",
				"description": "Identifier of the client video",
			},
			"start_seconds": map[string]any{
				"type":        "number",
				"description": "Segment start timestamp in seconds (>= 0)",
			},
			"end_seconds": map[string]any{
				"type":        "number",
				"description": "Segment end timestamp in seconds (> start_seconds)",
			},
			"modalities": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "string",
					"enum": []string{"frames", "audio"},
				},
				"description": "Requested modalities, e.g. [\"frames\"] or [\"frames\", \"audio\"]",
			},
			"frames": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"fps":        map[string]any{"type": "number"},
					"max_frames": map[string]any{"type": "integer"},
					"count":      map[string]any{"type": "integer"},
				},
				"additionalProperties": true,
			},
		},
		"required":             []string{"video_id", "start_seconds", "end_seconds", "modalities"},
		"additionalProperties": false,
	},
}

// ClientVideoBridgeInboundResult carries the translated Responses request body
// plus routing/billing metadata extracted from client-executed video turns.
type ClientVideoBridgeInboundResult struct {
	TranslatedBody       []byte
	HasAudio             bool
	AudioDropped         bool
	HasFrames            bool
	FrameCount           int
	AudioBytes           int64
	AudioDurationSec     float64
	MediaInputTokenFloor int
	KnownVideoIDs        []string
	OriginalClientTools  []json.RawMessage
}

// ClientVideoBridgeTranslateOptions controls optional frames-only audio
// omission when translating client-executed video_read payloads.
type ClientVideoBridgeTranslateOptions struct {
	OmitAudio       bool
	AudioOmitNotice string
}

// HasOpenAIClientVideoReadRequest reports whether an inbound Responses JSON
// payload uses client-executed video_read protocol items:
//   - tools: [{"type":"video_read","execution":"client"}]
//   - input_video_reference with execution:"client"
//   - continuation items video_metadata_call(_output) / video_read_call(_output)
//     (when not explicitly server-executed).
func HasOpenAIClientVideoReadRequest(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	hasEscape := HasJSONIdentifierUnicodeEscape(body)
	if !hasEscape &&
		!bytesContainsASCIIFold(body, "video_read") &&
		!bytesContainsASCIIFold(body, "input_video_reference") &&
		!bytesContainsASCIIFold(body, "video_metadata_call") &&
		!bytesContainsASCIIFold(body, "video_read_call") {
		return false
	}
	normalized, err := normalizeVideoBridgeJSONBody(body)
	if err != nil {
		return false
	}
	root := gjson.ParseBytes(normalized)
	if !root.IsObject() {
		return false
	}

	found := false
	if tools := root.Get("tools"); tools.IsArray() {
		tools.ForEach(func(_, tool gjson.Result) bool {
			if isClientVideoReadTool(tool) {
				found = true
				return false
			}
			return true
		})
	}
	if found {
		return true
	}

	if input := root.Get("input"); input.IsArray() {
		input.ForEach(func(_, item gjson.Result) bool {
			if !item.IsObject() {
				return true
			}
			typ := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
			execMode := strings.ToLower(strings.TrimSpace(item.Get("execution").String()))
			switch typ {
			case "input_video_reference":
				if execMode == "client" {
					found = true
					return false
				}
			case "video_metadata_call", "video_metadata_call_output", "video_read_call", "video_read_call_output":
				if execMode == "" || execMode == "client" {
					found = true
					return false
				}
			}
			if content := item.Get("content"); content.IsArray() {
				content.ForEach(func(_, part gjson.Result) bool {
					if part.IsObject() &&
						strings.EqualFold(strings.TrimSpace(part.Get("type").String()), "input_video_reference") &&
						strings.EqualFold(strings.TrimSpace(part.Get("execution").String()), "client") {
						found = true
						return false
					}
					return true
				})
			}
			return !found
		})
	}
	return found
}

func isClientVideoReadTool(tool gjson.Result) bool {
	if !tool.IsObject() {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(tool.Get("type").String()), "video_read") &&
		strings.EqualFold(strings.TrimSpace(tool.Get("execution").String()), "client")
}

func isClientVideoBridgeInternalToolName(name string) bool {
	return name == openAIVideoClientMetadataToolName || name == openAIVideoClientReadToolName
}

// HasOpenAIClientVideoReadOutputItem reports whether an inbound Responses JSON
// payload already carries a video_read_call_output continuation item (meaning
// the client has already delivered sampled frames/audio, so a plain assistant
// text response is a legitimate final answer).
func HasOpenAIClientVideoReadOutputItem(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if !HasJSONIdentifierUnicodeEscape(body) && !bytesContainsASCIIFold(body, "video_read_call_output") {
		return false
	}
	normalized, err := normalizeVideoBridgeJSONBody(body)
	if err != nil {
		return false
	}
	input := gjson.GetBytes(normalized, "input")
	if !input.IsArray() {
		return false
	}
	found := false
	input.ForEach(func(_, item gjson.Result) bool {
		if item.IsObject() && strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "video_read_call_output") {
			found = true
			return false
		}
		return true
	})
	return found
}

func isVideoReadOutputItemType(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "video_metadata_call", "video_read_call":
		return true
	default:
		return false
	}
}

func bytesMayContainVideoReadToolCall(body []byte) bool {
	return len(body) > 0 &&
		(HasJSONIdentifierUnicodeEscape(body) ||
			bytesContainsASCIIFold(body, "video_metadata_call") ||
			bytesContainsASCIIFold(body, "video_read_call"))
}

func responseJSONContainsVideoReadToolCall(body []byte) bool {
	if !bytesMayContainVideoReadToolCall(body) || !gjson.ValidBytes(body) {
		return false
	}
	if HasJSONIdentifierUnicodeEscape(body) {
		normalized, err := normalizeVideoBridgeJSONBody(body)
		if err != nil {
			return false
		}
		body = normalized
	}
	checkOutput := func(output gjson.Result) bool {
		if !output.IsArray() {
			return false
		}
		found := false
		output.ForEach(func(_, item gjson.Result) bool {
			if item.IsObject() && isVideoReadOutputItemType(item.Get("type").String()) {
				found = true
				return false
			}
			return true
		})
		return found
	}
	if checkOutput(gjson.GetBytes(body, "output")) {
		return true
	}
	if checkOutput(gjson.GetBytes(body, "response.output")) {
		return true
	}
	if item := gjson.GetBytes(body, "item"); item.IsObject() && isVideoReadOutputItemType(item.Get("type").String()) {
		return true
	}
	return false
}

func responseSSEFrameContainsVideoReadToolCall(eventType string, data []byte) bool {
	if !bytesMayContainVideoReadToolCall(data) {
		return false
	}
	switch eventType {
	case "response.output_item.added", "response.output_item.done", "response.completed", "response.done", "response.incomplete", "":
		return responseJSONContainsVideoReadToolCall(data)
	default:
		return false
	}
}

func responseSSEBodyContainsVideoReadToolCall(body []byte) bool {
	if !bytesMayContainVideoReadToolCall(body) {
		return false
	}
	found := false
	forEachOpenAISSEFrame(string(body), func(_ string, data []byte) {
		if !found && responseJSONContainsVideoReadToolCall(data) {
			found = true
		}
	})
	return found
}

// TranslateInboundClientVideoReadRequest converts an OpenAI Responses request
// using execution:"client" video_read into standard function tools
// (__sub2_video_metadata / __sub2_video_read), standard function_call /
// function_call_output history, and validated inline data-URI media user
// messages (strictly rejecting remote HTTP URLs to prevent SSRF and bounding
// total media bytes to prevent OOM).
func TranslateInboundClientVideoReadRequest(body []byte) (*ClientVideoBridgeInboundResult, error) {
	return TranslateInboundClientVideoReadRequestWithOptions(body, ClientVideoBridgeTranslateOptions{})
}

// TranslateInboundClientVideoReadRequestWithOptions mirrors
// TranslateInboundClientVideoReadRequest while optionally omitting bridged
// audio from video_read_call_output items (frames-only fallback).
func TranslateInboundClientVideoReadRequestWithOptions(body []byte, opts ClientVideoBridgeTranslateOptions) (*ClientVideoBridgeInboundResult, error) {
	normalizedBody, err := normalizeVideoBridgeJSONBody(body)
	if err != nil {
		return nil, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: "Invalid JSON request body",
			Cause:   err,
		}
	}
	root := gjson.ParseBytes(normalizedBody)
	if !root.IsObject() {
		return nil, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: "Request body must be a JSON object",
		}
	}

	res := &ClientVideoBridgeInboundResult{}
	knownSet := make(map[string]struct{})
	addVideoID := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, exists := knownSet[id]; !exists {
			knownSet[id] = struct{}{}
			res.KnownVideoIDs = append(res.KnownVideoIDs, id)
		}
	}

	var totalDecodedMediaBytes int64
	var totalFrames int
	var totalAudioBytes int64
	var totalAudioDurSec float64
	var hasAudio bool
	var audioDropped bool
	var hasFrames bool

	// 1. Rewrite input[]
	outBody := normalizedBody
	if inputRes := root.Get("input"); inputRes.Exists() && inputRes.IsArray() {
		var (
			newItems   []json.RawMessage
			rewriteErr error
		)

		inputRes.ForEach(func(_, item gjson.Result) bool {
			if rewriteErr != nil {
				return false
			}
			if !item.IsObject() {
				newItems = append(newItems, json.RawMessage(item.Raw))
				return true
			}
			typ := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
			execMode := strings.ToLower(strings.TrimSpace(item.Get("execution").String()))

			switch typ {
			case "input_video_reference":
				if execMode == "client" {
					videoID := strings.TrimSpace(item.Get("video_id").String())
					addVideoID(videoID)
					msg, mErr := json.Marshal(map[string]any{
						"type": "message",
						"role": "user",
						"content": []map[string]any{
							buildClientVideoReferenceTextPartWithOptions(videoID, opts),
						},
					})
					if mErr != nil {
						rewriteErr = mErr
						return false
					}
					newItems = append(newItems, json.RawMessage(msg))
					return true
				}

			case "video_metadata_call":
				if execMode == "" || execMode == "client" {
					videoID := strings.TrimSpace(item.Get("video_id").String())
					addVideoID(videoID)
					callID := strings.TrimSpace(item.Get("call_id").String())
					if callID == "" {
						rewriteErr = &OpenAIFileRoutingError{
							Status:  http.StatusBadRequest,
							Code:    "invalid_request_error",
							Message: "video_metadata_call requires a non-empty call_id",
						}
						return false
					}
					argsBytes, _ := json.Marshal(map[string]any{"video_id": videoID})
					fc := map[string]any{
						"type":      "function_call",
						"call_id":   callID,
						"name":      openAIVideoClientMetadataToolName,
						"arguments": string(argsBytes),
					}
					if st := strings.TrimSpace(item.Get("status").String()); st != "" {
						fc["status"] = st
					}
					rawFC, mErr := json.Marshal(fc)
					if mErr != nil {
						rewriteErr = mErr
						return false
					}
					newItems = append(newItems, json.RawMessage(rawFC))
					return true
				}

			case "video_read_call":
				if execMode == "" || execMode == "client" {
					videoID := strings.TrimSpace(item.Get("video_id").String())
					addVideoID(videoID)
					callID := strings.TrimSpace(item.Get("call_id").String())
					if callID == "" {
						rewriteErr = &OpenAIFileRoutingError{
							Status:  http.StatusBadRequest,
							Code:    "invalid_request_error",
							Message: "video_read_call requires a non-empty call_id",
						}
						return false
					}
					argObj := map[string]any{
						"video_id": videoID,
					}
					if v := item.Get("start_seconds"); v.Exists() && v.Type == gjson.Number {
						argObj["start_seconds"] = v.Float()
					}
					if v := item.Get("end_seconds"); v.Exists() && v.Type == gjson.Number {
						argObj["end_seconds"] = v.Float()
					}
					if v := item.Get("modalities"); v.Exists() && v.IsArray() {
						var mods []string
						for _, m := range v.Array() {
							mods = append(mods, m.String())
						}
						argObj["modalities"] = mods
					}
					if v := item.Get("frames"); v.Exists() && v.IsObject() {
						var framesObj map[string]any
						if json.Unmarshal([]byte(v.Raw), &framesObj) == nil {
							argObj["frames"] = framesObj
						}
					}
					argsBytes, _ := json.Marshal(argObj)
					fc := map[string]any{
						"type":      "function_call",
						"call_id":   callID,
						"name":      openAIVideoClientReadToolName,
						"arguments": string(argsBytes),
					}
					if st := strings.TrimSpace(item.Get("status").String()); st != "" {
						fc["status"] = st
					}
					rawFC, mErr := json.Marshal(fc)
					if mErr != nil {
						rewriteErr = mErr
						return false
					}
					newItems = append(newItems, json.RawMessage(rawFC))
					return true
				}

			case "video_metadata_call_output":
				if execMode == "" || execMode == "client" {
					callID := strings.TrimSpace(item.Get("call_id").String())
					if callID == "" {
						rewriteErr = &OpenAIFileRoutingError{
							Status:  http.StatusBadRequest,
							Code:    "invalid_request_error",
							Message: "video_metadata_call_output requires a non-empty call_id",
						}
						return false
					}
					outField := item.Get("output")
					outStr := ""
					if outField.Type == gjson.String {
						outStr = outField.String()
					} else if outField.Exists() && outField.Type != gjson.Null {
						outStr = outField.Raw
					}
					fco, mErr := json.Marshal(map[string]any{
						"type":    "function_call_output",
						"call_id": callID,
						"output":  outStr,
					})
					if mErr != nil {
						rewriteErr = mErr
						return false
					}
					newItems = append(newItems, json.RawMessage(fco))
					return true
				}

			case "video_read_call_output":
				if execMode == "" || execMode == "client" {
					callID := strings.TrimSpace(item.Get("call_id").String())
					if callID == "" {
						rewriteErr = &OpenAIFileRoutingError{
							Status:  http.StatusBadRequest,
							Code:    "invalid_request_error",
							Message: "video_read_call_output requires a non-empty call_id",
						}
						return false
					}
					outText, mediaParts, stats, parseErr := translateClientVideoReadCallOutput(
						item.Get("output"),
						&totalFrames,
						&totalDecodedMediaBytes,
						opts,
					)
					if parseErr != nil {
						rewriteErr = parseErr
						return false
					}
					if stats.frameCount > 0 {
						hasFrames = true
					}
					if stats.audioDropped {
						audioDropped = true
					}
					if stats.hasAudio {
						hasAudio = true
						totalAudioBytes += stats.audioBytes
						totalAudioDurSec += stats.audioDurationSec
					}
					fco, mErr := json.Marshal(map[string]any{
						"type":    "function_call_output",
						"call_id": callID,
						"output":  outText,
					})
					if mErr != nil {
						rewriteErr = mErr
						return false
					}
					newItems = append(newItems, json.RawMessage(fco))
					if len(mediaParts) > 0 {
						mediaMsg, mErr := json.Marshal(map[string]any{
							"type":    "message",
							"role":    "user",
							"content": mediaParts,
						})
						if mErr != nil {
							rewriteErr = mErr
							return false
						}
						newItems = append(newItems, json.RawMessage(mediaMsg))
					}
					return true
				}
			}

			// Message with content[] possibly containing client input_video_reference parts.
			if content := item.Get("content"); content.Exists() && content.IsArray() {
				var (
					newParts []json.RawMessage
					modified bool
				)
				content.ForEach(func(_, part gjson.Result) bool {
					if part.IsObject() &&
						strings.EqualFold(strings.TrimSpace(part.Get("type").String()), "input_video_reference") &&
						strings.EqualFold(strings.TrimSpace(part.Get("execution").String()), "client") {
						videoID := strings.TrimSpace(part.Get("video_id").String())
						addVideoID(videoID)
						rawPart, mErr := json.Marshal(buildClientVideoReferenceTextPartWithOptions(videoID, opts))
						if mErr != nil {
							rewriteErr = mErr
							return false
						}
						newParts = append(newParts, json.RawMessage(rawPart))
						modified = true
						return true
					}
					newParts = append(newParts, json.RawMessage(part.Raw))
					return true
				})
				if rewriteErr != nil {
					return false
				}
				if modified {
					contentJSON, mErr := json.Marshal(newParts)
					if mErr != nil {
						rewriteErr = mErr
						return false
					}
					updated, setErr := sjson.SetRawBytes([]byte(item.Raw), "content", contentJSON)
					if setErr != nil {
						rewriteErr = setErr
						return false
					}
					newItems = append(newItems, json.RawMessage(updated))
					return true
				}
			}

			newItems = append(newItems, json.RawMessage(item.Raw))
			return true
		})

		if rewriteErr != nil {
			return nil, rewriteErr
		}
		inputJSON, mErr := json.Marshal(newItems)
		if mErr != nil {
			return nil, mErr
		}
		outBody, err = sjson.SetRawBytes(outBody, "input", inputJSON)
		if err != nil {
			return nil, err
		}
	}

	// 2. Rewrite tools[] & tool_choice (preserve all user-owned tools!)
	outBody, origClientTools, err := rewriteClientVideoReadToolsAndChoiceWithOptions(outBody, opts)
	if err != nil {
		return nil, err
	}

	if int64(len(outBody)) > MaxClientVideoBridgeBodyBytes {
		return nil, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("Translated client video request exceeds maximum size of %d MiB", MaxClientVideoBridgeBodyBytes>>20),
		}
	}

	res.TranslatedBody = outBody
	res.HasAudio = hasAudio
	res.AudioDropped = audioDropped
	res.HasFrames = hasFrames
	res.FrameCount = totalFrames
	res.AudioBytes = totalAudioBytes
	res.AudioDurationSec = totalAudioDurSec
	res.MediaInputTokenFloor = ComputeVideoBridgeMediaInputTokenFloor(totalFrames, hasAudio, totalAudioDurSec)
	res.OriginalClientTools = origClientTools
	return res, nil
}

func buildClientVideoReferenceTextPartWithOptions(videoID string, opts ClientVideoBridgeTranslateOptions) map[string]any {
	if videoID == "" {
		videoID = "video"
	}
	if opts.OmitAudio {
		notice := resolveVideoBridgeAudioNotice(opts.AudioOmitNotice)
		return map[string]any{
			"type": "input_text",
			"text": fmt.Sprintf(
				"[Client video reference] video_id=%q. "+
					"To inspect this video, first call `%s` with {\"video_id\":%q} to learn its duration, dimensions, and source_fps, "+
					"then call `%s` with {\"video_id\":%q,\"start_seconds\":...,\"end_seconds\":...,\"modalities\":[\"frames\"],\"frames\":{...}} (%s).",
				videoID,
				openAIVideoClientMetadataToolName, videoID,
				openAIVideoClientReadToolName, videoID,
				notice,
			),
		}
	}
	return map[string]any{
		"type": "input_text",
		"text": fmt.Sprintf(
			"[Client video reference] video_id=%q. "+
				"To inspect this video, first call `%s` with {\"video_id\":%q} to learn its duration, dimensions, source_fps, and audio availability, "+
				"then call `%s` with {\"video_id\":%q,\"start_seconds\":...,\"end_seconds\":...,\"modalities\":[...],\"frames\":{...}}.",
			videoID,
			openAIVideoClientMetadataToolName, videoID,
			openAIVideoClientReadToolName, videoID,
		),
	}
}

type clientVideoOutputMediaStats struct {
	frameCount       int
	hasAudio         bool
	audioDropped     bool
	audioBytes       int64
	audioDurationSec float64
}

func translateClientVideoReadCallOutput(
	output gjson.Result,
	totalFrames *int,
	totalDecodedBytes *int64,
	opts ClientVideoBridgeTranslateOptions,
) (string, []map[string]any, clientVideoOutputMediaStats, error) {
	var stats clientVideoOutputMediaStats
	if !output.Exists() || output.Type == gjson.Null {
		return "{}", nil, stats, nil
	}
	if output.Type == gjson.String {
		return output.String(), nil, stats, nil
	}

	var mediaParts []map[string]any
	addImage := func(rawURL string, hasTS bool, tsSec float64) error {
		if *totalFrames+1 > MaxClientVideoBridgeFrames {
			return &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: fmt.Sprintf("video_read_call_output exceeds maximum of %d frames per request", MaxClientVideoBridgeFrames),
			}
		}
		remBudget := MaxClientVideoBridgeTotalMediaBytes - *totalDecodedBytes
		if remBudget <= 0 {
			return &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: fmt.Sprintf("video_read_call_output total media exceeds maximum of %d MiB", MaxClientVideoBridgeTotalMediaBytes>>20),
			}
		}
		frameLimit := MaxClientVideoBridgeFrameBytes
		if remBudget < frameLimit {
			frameLimit = remBudget
		}
		normalizedURI, decodedLen, err := validateClientVideoDataURI(rawURL, allowedClientVideoImageMIMEs, frameLimit, "frame image_url")
		if err != nil {
			return err
		}
		if *totalDecodedBytes+decodedLen > MaxClientVideoBridgeTotalMediaBytes {
			return &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: fmt.Sprintf("video_read_call_output total media exceeds maximum of %d MiB", MaxClientVideoBridgeTotalMediaBytes>>20),
			}
		}
		*totalFrames++
		*totalDecodedBytes += decodedLen
		stats.frameCount++
		if hasTS {
			mediaParts = append(mediaParts, map[string]any{
				"type": "input_text",
				"text": openaivideo.FormatFrameTimestamp(tsSec),
			})
		}
		mediaParts = append(mediaParts, map[string]any{
			"type":      "input_image",
			"image_url": normalizedURI,
		})
		return nil
	}

	addAudio := func(rawURI, mimeHint string, explicitDurSec float64) error {
		remBudget := MaxClientVideoBridgeTotalMediaBytes - *totalDecodedBytes
		if remBudget <= 0 {
			return &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: fmt.Sprintf("video_read_call_output total media exceeds maximum of %d MiB", MaxClientVideoBridgeTotalMediaBytes>>20),
			}
		}
		audioLimit := MaxClientVideoBridgeAudioBytes
		if remBudget < audioLimit {
			audioLimit = remBudget
		}
		var normalizedURI string
		var decodedLen int64
		var resolvedMIME string
		var err error
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURI)), "data:") {
			normalizedURI, decodedLen, resolvedMIME, err = validateClientVideoAudioDataURI(rawURI, audioLimit)
		} else if mimeHint != "" && !looksLikeRemoteURL(rawURI) {
			canonicalMIME, ok := audioFormatToMIME(mimeHint)
			if !ok {
				return &OpenAIFileRoutingError{
					Status:  http.StatusBadRequest,
					Code:    "invalid_request_error",
					Message: fmt.Sprintf("unsupported client video audio format %q", mimeHint),
				}
			}
			normalizedURI, decodedLen, resolvedMIME, err = validateClientVideoAudioDataURI("data:"+canonicalMIME+";base64,"+strings.TrimSpace(rawURI), audioLimit)
		} else {
			return &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: "video_read_call_output audio must be an inline base64 data URI (remote URLs are rejected)",
			}
		}
		if err != nil {
			return err
		}
		if *totalDecodedBytes+decodedLen > MaxClientVideoBridgeTotalMediaBytes {
			return &OpenAIFileRoutingError{
				Status:  http.StatusBadRequest,
				Code:    "invalid_request_error",
				Message: fmt.Sprintf("video_read_call_output total media exceeds maximum of %d MiB", MaxClientVideoBridgeTotalMediaBytes>>20),
			}
		}
		*totalDecodedBytes += decodedLen
		stats.hasAudio = true
		stats.audioBytes += decodedLen
		dur := explicitDurSec
		if dur <= 0 || math.IsNaN(dur) || math.IsInf(dur, 0) {
			dur = estimateAudioDurationFromDecodedBytes(decodedLen, resolvedMIME)
		}
		stats.audioDurationSec += dur
		mediaParts = append(mediaParts, map[string]any{
			"type":      "input_audio",
			"audio_url": normalizedURI,
		})
		return nil
	}

	switch {
	case output.IsObject():
		if frames := output.Get("frames"); frames.Exists() && frames.IsArray() {
			for _, f := range frames.Array() {
				var imgURL string
				var hasTS bool
				var tsSec float64
				if f.Type == gjson.String {
					imgURL = f.String()
				} else if f.IsObject() {
					imgNode := f.Get("image_url")
					switch {
					case imgNode.Type == gjson.String:
						imgURL = imgNode.String()
					case imgNode.IsObject():
						if nested := imgNode.Get("url"); nested.Type == gjson.String {
							imgURL = nested.String()
						}
					}
					if imgURL == "" {
						if urlNode := f.Get("url"); urlNode.Type == gjson.String {
							imgURL = urlNode.String()
						}
					}
					if tsVal := f.Get("timestamp_seconds"); tsVal.Exists() && tsVal.Type == gjson.Number {
						hasTS = true
						tsSec = tsVal.Float()
					}
				}
				if err := addImage(imgURL, hasTS, tsSec); err != nil {
					return "", nil, stats, err
				}
			}
		}

		if audio := output.Get("audio"); audio.Exists() && audio.Type != gjson.Null {
			switch {
			case audio.Type == gjson.String && strings.TrimSpace(audio.String()) != "":
				if opts.OmitAudio {
					stats.audioDropped = true
				} else if err := addAudio(audio.String(), "", output.Get("duration_seconds").Float()); err != nil {
					return "", nil, stats, err
				}
			case audio.IsObject():
				dur := audio.Get("duration_seconds").Float()
				if dur <= 0 {
					dur = output.Get("duration_seconds").Float()
				}
				rawAudioURL := strings.TrimSpace(audio.Get("audio_url").String())
				if rawAudioURL == "" {
					rawAudioURL = strings.TrimSpace(audio.Get("url").String())
				}
				rawData := strings.TrimSpace(audio.Get("data").String())
				if opts.OmitAudio && (rawAudioURL != "" || rawData != "") {
					stats.audioDropped = true
				} else if rawAudioURL != "" {
					if err := addAudio(rawAudioURL, audio.Get("format").String(), dur); err != nil {
						return "", nil, stats, err
					}
				} else if rawData != "" {
					if err := addAudio(rawData, audio.Get("format").String(), dur); err != nil {
						return "", nil, stats, err
					}
				}
			}
		}

		if len(mediaParts) == 0 {
			if stats.audioDropped {
				notice := resolveVideoBridgeAudioNotice(opts.AudioOmitNotice)
				summaryBytes, _ := json.Marshal(map[string]any{
					"status":         "ok",
					"frames_count":   0,
					"has_audio":      false,
					"audio_degraded": true,
					"note":           fmt.Sprintf("%s，本次未附带音频，请改用 modalities=[\"frames\"] 读取视频画面。", notice),
				})
				return string(summaryBytes), nil, stats, nil
			}
			return output.Raw, nil, stats, nil
		}

	case output.IsArray():
		var textNotes []string
		for _, elem := range output.Array() {
			if !elem.IsObject() {
				continue
			}
			elemType := strings.ToLower(strings.TrimSpace(elem.Get("type").String()))
			switch elemType {
			case "input_image", "image_url":
				urlNode := elem.Get("image_url")
				var rawURL string
				switch {
				case urlNode.Type == gjson.String:
					rawURL = urlNode.String()
				case urlNode.IsObject():
					if nested := urlNode.Get("url"); nested.Type == gjson.String {
						rawURL = nested.String()
					}
				}
				if err := addImage(rawURL, false, 0); err != nil {
					return "", nil, stats, err
				}
			case "input_audio":
				rawURL := strings.TrimSpace(elem.Get("audio_url").String())
				ia := elem.Get("input_audio")
				rawData := strings.TrimSpace(elem.Get("data").String())
				if opts.OmitAudio && (rawURL != "" || ia.IsObject() || rawData != "") {
					stats.audioDropped = true
				} else if rawURL != "" {
					if err := addAudio(rawURL, elem.Get("format").String(), elem.Get("duration_seconds").Float()); err != nil {
						return "", nil, stats, err
					}
				} else if ia.IsObject() {
					if err := addAudio(ia.Get("data").String(), ia.Get("format").String(), ia.Get("duration_seconds").Float()); err != nil {
						return "", nil, stats, err
					}
				} else if rawData != "" {
					if err := addAudio(rawData, elem.Get("format").String(), elem.Get("duration_seconds").Float()); err != nil {
						return "", nil, stats, err
					}
				}
			case "input_text", "text":
				if txt := strings.TrimSpace(elem.Get("text").String()); txt != "" {
					textNotes = append(textNotes, txt)
				}
			}
		}
		if len(mediaParts) == 0 {
			if stats.audioDropped {
				notice := resolveVideoBridgeAudioNotice(opts.AudioOmitNotice)
				var preservedTextParts []map[string]any
				summaryNote := fmt.Sprintf("%s，本次未附带音频，请改用 modalities=[\"frames\"] 读取视频画面。", notice)
				if len(textNotes) > 0 {
					preservedTextParts = make([]map[string]any, 0, len(textNotes))
					for _, note := range textNotes {
						preservedTextParts = append(preservedTextParts, map[string]any{"type": "input_text", "text": note})
					}
					summaryNote = fmt.Sprintf("Client-extracted video text notes follow immediately in the next user message. %s", summaryNote)
				}
				summaryBytes, _ := json.Marshal(map[string]any{
					"status":         "ok",
					"frames_count":   0,
					"has_audio":      false,
					"audio_degraded": true,
					"note":           summaryNote,
				})
				return string(summaryBytes), preservedTextParts, stats, nil
			}
			return output.Raw, nil, stats, nil
		}
		if len(textNotes) > 0 {
			prefixed := make([]map[string]any, 0, len(textNotes)+len(mediaParts))
			for _, note := range textNotes {
				prefixed = append(prefixed, map[string]any{"type": "input_text", "text": note})
			}
			mediaParts = append(prefixed, mediaParts...)
		}

	default:
		return output.Raw, nil, stats, nil
	}

	summary := map[string]any{
		"status":       "ok",
		"frames_count": stats.frameCount,
		"has_audio":    stats.hasAudio,
		"note":         "Client-extracted video frames and optional audio follow immediately in the next user message.",
	}
	if stats.audioDropped {
		notice := resolveVideoBridgeAudioNotice(opts.AudioOmitNotice)
		summary["audio_degraded"] = true
		summary["note"] = fmt.Sprintf("Client-extracted video frames follow immediately in the next user message. %s。", notice)
	}
	summaryBytes, _ := json.Marshal(summary)
	return string(summaryBytes), mediaParts, stats, nil
}

func looksLikeRemoteURL(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "file://") ||
		strings.HasPrefix(lower, "ftp://") ||
		strings.HasPrefix(lower, "//")
}

func validateClientVideoDataURI(raw string, allowedMIMEs map[string]string, maxDecodedBytes int64, fieldName string) (string, int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || looksLikeRemoteURL(trimmed) || !strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return "", 0, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("%s must be an inline base64 data URI (remote URLs are rejected)", fieldName),
		}
	}
	commaIdx := strings.IndexByte(trimmed, ',')
	if commaIdx <= 5 {
		return "", 0, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("%s has malformed data URI header", fieldName),
		}
	}
	header := strings.ToLower(strings.TrimSpace(trimmed[5:commaIdx]))
	if !strings.HasSuffix(header, ";base64") {
		return "", 0, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("%s must use base64 data URI encoding", fieldName),
		}
	}
	rawMIME := strings.TrimSpace(strings.TrimSuffix(header, ";base64"))
	if semi := strings.IndexByte(rawMIME, ';'); semi >= 0 {
		rawMIME = strings.TrimSpace(rawMIME[:semi])
	}
	canonicalMIME, ok := allowedMIMEs[rawMIME]
	if !ok {
		return "", 0, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("%s has unsupported MIME type %q", fieldName, rawMIME),
		}
	}
	payload := strings.TrimSpace(trimmed[commaIdx+1:])
	if payload == "" {
		return "", 0, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("%s contains empty base64 payload", fieldName),
		}
	}
	// Quick pre-check before base64 decoding to prevent allocating huge buffers.
	maxB64Len := ((maxDecodedBytes + 2) / 3) * 4
	if int64(len(payload)) > maxB64Len+64 {
		return "", 0, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("%s exceeds maximum allowed media size", fieldName),
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(payload)
	}
	if err != nil || len(decoded) == 0 {
		return "", 0, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("%s contains invalid base64 payload", fieldName),
		}
	}
	if int64(len(decoded)) > maxDecodedBytes {
		return "", 0, &OpenAIFileRoutingError{
			Status:  http.StatusBadRequest,
			Code:    "invalid_request_error",
			Message: fmt.Sprintf("%s exceeds maximum allowed size of %d bytes", fieldName, maxDecodedBytes),
		}
	}
	return "data:" + canonicalMIME + ";base64," + base64.StdEncoding.EncodeToString(decoded), int64(len(decoded)), nil
}

func validateClientVideoAudioDataURI(raw string, maxDecodedBytes int64) (string, int64, string, error) {
	if maxDecodedBytes <= 0 || maxDecodedBytes > MaxClientVideoBridgeAudioBytes {
		maxDecodedBytes = MaxClientVideoBridgeAudioBytes
	}
	uri, decodedLen, err := validateClientVideoDataURI(raw, allowedClientVideoAudioMIMEs, maxDecodedBytes, "audio")
	if err != nil {
		return "", 0, "", err
	}
	mimeEnd := strings.IndexByte(uri, ';')
	mimeType := ""
	if mimeEnd > 5 {
		mimeType = uri[5:mimeEnd]
	}
	return uri, decodedLen, mimeType, nil
}

func audioFormatToMIME(format string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "wav", "audio/wav", "audio/x-wav":
		return "audio/wav", true
	case "mp3", "mpeg", "audio/mp3", "audio/mpeg":
		return "audio/mpeg", true
	case "m4a", "mp4", "audio/m4a", "audio/mp4", "audio/x-m4a":
		return "audio/mp4", true
	case "aac", "audio/aac":
		return "audio/aac", true
	case "ogg", "audio/ogg":
		return "audio/ogg", true
	case "webm", "audio/webm":
		return "audio/webm", true
	default:
		return "", false
	}
}

func estimateAudioDurationFromDecodedBytes(decodedBytes int64, mimeType string) float64 {
	if decodedBytes <= 0 {
		return 0
	}
	// Conservative duration estimates to prevent disconnect under-billing:
	// - Uncompressed WAV (16kHz 16-bit mono PCM ~32 KB/s)
	// - Compressed MP3/M4A/AAC/OGG (~4 KB/s at 32kbps)
	bytesPerSec := 4096.0
	if mimeType == "audio/wav" {
		bytesPerSec = 32000.0
	}
	dur := float64(decodedBytes) / bytesPerSec
	if dur < 1.0 {
		dur = 1.0
	}
	if dur > 600.0 {
		dur = 600.0
	}
	return dur
}

func rewriteClientVideoReadToolsAndChoiceWithOptions(body []byte, opts ClientVideoBridgeTranslateOptions) ([]byte, []json.RawMessage, error) {
	out := body
	root := gjson.ParseBytes(out)

	metaToolBytes, err := json.Marshal(clientVideoMetadataToolDef)
	if err != nil {
		return nil, nil, err
	}
	readToolDef := clientVideoReadToolDef
	if opts.OmitAudio {
		notice := resolveVideoBridgeAudioNotice(opts.AudioOmitNotice)
		readToolDef = map[string]any{
			"type":        "function",
			"name":        openAIVideoClientReadToolName,
			"description": fmt.Sprintf("Read sampled video frames from a client-side video over interval [start_seconds, end_seconds] (%s; request [\"frames\"] only).", notice),
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"video_id": map[string]any{
						"type":        "string",
						"description": "Identifier of the client video",
					},
					"start_seconds": map[string]any{
						"type":        "number",
						"description": "Segment start timestamp in seconds (>= 0)",
					},
					"end_seconds": map[string]any{
						"type":        "number",
						"description": "Segment end timestamp in seconds (> start_seconds)",
					},
					"modalities": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "string",
							"enum": []string{"frames"},
						},
						"description": "Requested modalities: [\"frames\"] (frames-only)",
					},
					"frames": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"fps":        map[string]any{"type": "number"},
							"max_frames": map[string]any{"type": "integer"},
							"count":      map[string]any{"type": "integer"},
						},
						"additionalProperties": true,
					},
				},
				"required":             []string{"video_id", "start_seconds", "end_seconds", "modalities"},
				"additionalProperties": false,
			},
		}
	}
	readToolBytes, err := json.Marshal(readToolDef)
	if err != nil {
		return nil, nil, err
	}

	var (
		kept            []json.RawMessage
		origClientTools []json.RawMessage
		inserted        bool
		reservedErr     error
	)

	if toolsRes := root.Get("tools"); toolsRes.Exists() && toolsRes.IsArray() {
		toolsRes.ForEach(func(_, tool gjson.Result) bool {
			if isClientVideoReadTool(tool) {
				origClientTools = append(origClientTools, json.RawMessage(tool.Raw))
				if !inserted {
					kept = append(kept, json.RawMessage(metaToolBytes), json.RawMessage(readToolBytes))
					inserted = true
				}
				return true
			}
			if tool.Get("type").String() == "function" && isClientVideoBridgeInternalToolName(tool.Get("name").String()) {
				reservedErr = &OpenAIFileRoutingError{
					Status:  http.StatusBadRequest,
					Code:    "invalid_request_error",
					Message: fmt.Sprintf("Function tool name %q is reserved for video_read bridging", tool.Get("name").String()),
				}
				return false
			}
			kept = append(kept, json.RawMessage(tool.Raw))
			return true
		})
	}
	if reservedErr != nil {
		return nil, nil, reservedErr
	}
	if !inserted {
		kept = append(kept, json.RawMessage(metaToolBytes), json.RawMessage(readToolBytes))
	}

	rawTools, err := json.Marshal(kept)
	if err != nil {
		return nil, nil, err
	}
	out, err = sjson.SetRawBytes(out, "tools", rawTools)
	if err != nil {
		return nil, nil, err
	}

	toolChoice := gjson.GetBytes(out, "tool_choice")
	if toolChoice.IsObject() {
		choiceType := strings.ToLower(strings.TrimSpace(toolChoice.Get("type").String()))
		switch choiceType {
		case "video_read":
			out, err = sjson.SetBytes(out, "tool_choice", map[string]any{
				"type": "allowed_tools",
				"mode": "required",
				"tools": []map[string]string{
					{"type": "function", "name": openAIVideoClientMetadataToolName},
					{"type": "function", "name": openAIVideoClientReadToolName},
				},
			})
			if err != nil {
				return nil, nil, err
			}
		case "allowed_tools":
			allowed := toolChoice.Get("tools")
			if allowed.Exists() && allowed.IsArray() {
				rewritten := make([]json.RawMessage, 0)
				replaced := false
				allowed.ForEach(func(_, item gjson.Result) bool {
					if strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "video_read") {
						if !replaced {
							mRef, _ := json.Marshal(map[string]string{"type": "function", "name": openAIVideoClientMetadataToolName})
							rRef, _ := json.Marshal(map[string]string{"type": "function", "name": openAIVideoClientReadToolName})
							rewritten = append(rewritten, json.RawMessage(mRef), json.RawMessage(rRef))
							replaced = true
						}
						return true
					}
					rewritten = append(rewritten, json.RawMessage(item.Raw))
					return true
				})
				if replaced {
					rawAllowed, mErr := json.Marshal(rewritten)
					if mErr != nil {
						return nil, nil, mErr
					}
					out, err = sjson.SetRawBytes(out, "tool_choice.tools", rawAllowed)
					if err != nil {
						return nil, nil, err
					}
				}
			}
		}
	}

	return out, origClientTools, nil
}

// buildOutboundClientVideoItem converts an internal __sub2_video_metadata or
// __sub2_video_read function_call item into an official OpenAI Responses
// video_metadata_call or video_read_call item with execution:"client".
func buildOutboundClientVideoItem(name, origID, callID, arguments string, knownVideoIDs []string, status string) (map[string]any, bool) {
	if !isClientVideoBridgeInternalToolName(name) {
		return nil, false
	}
	if status == "" {
		status = "completed"
	}
	if callID == "" {
		callID = "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	}

	var (
		args      gjson.Result
		validArgs bool
	)
	if trimmed := strings.TrimSpace(arguments); trimmed != "" && gjson.Valid(trimmed) {
		parsed := gjson.Parse(trimmed)
		if parsed.IsObject() {
			args = parsed
			validArgs = true
		}
	}
	// Do not fabricate status:"completed" when truncated/malformed JSON arguments
	// arrive (e.g. response.incomplete or response.failed).
	if !validArgs && status == "completed" {
		status = "incomplete"
	}

	videoID := strings.TrimSpace(args.Get("video_id").String())
	if videoID == "" && len(knownVideoIDs) == 1 {
		videoID = knownVideoIDs[0]
	}

	idSuffix := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(origID, "fc_"), "vmc_"), "vrc_")
	if idSuffix == "" {
		idSuffix = callID
	}

	if name == openAIVideoClientMetadataToolName {
		return map[string]any{
			"type":      "video_metadata_call",
			"id":        "vmc_" + idSuffix,
			"call_id":   callID,
			"execution": "client",
			"video_id":  videoID,
			"status":    status,
		}, true
	}

	// __sub2_video_read -> video_read_call
	item := map[string]any{
		"type":      "video_read_call",
		"id":        "vrc_" + idSuffix,
		"call_id":   callID,
		"execution": "client",
		"video_id":  videoID,
		"status":    status,
	}
	if validArgs {
		if v := args.Get("start_seconds"); v.Exists() && v.Type == gjson.Number {
			item["start_seconds"] = v.Float()
		} else if status == "completed" {
			item["start_seconds"] = 0.0
		}
		if v := args.Get("end_seconds"); v.Exists() && v.Type == gjson.Number {
			item["end_seconds"] = v.Float()
		}
		var mods []string
		if v := args.Get("modalities"); v.Exists() && v.IsArray() {
			for _, m := range v.Array() {
				if s := strings.TrimSpace(m.String()); s != "" {
					mods = append(mods, s)
				}
			}
		}
		if len(mods) == 0 && status == "completed" {
			mods = []string{"frames"}
		}
		if len(mods) > 0 {
			item["modalities"] = mods
		}

		if v := args.Get("frames"); v.Exists() && v.IsObject() {
			var framesObj map[string]any
			if json.Unmarshal([]byte(v.Raw), &framesObj) == nil && len(framesObj) > 0 {
				item["frames"] = framesObj
			}
		} else if fpsVal := args.Get("fps"); fpsVal.Exists() && fpsVal.Type == gjson.Number && fpsVal.Float() > 0 {
			item["frames"] = map[string]any{"fps": fpsVal.Float()}
		}
	}
	return item, true
}

// TranslateOutboundClientVideoReadJSON rewrites internal __sub2_video_metadata
// and __sub2_video_read function_calls in a non-streaming Responses JSON body
// (or terminal response object) back into official OpenAI video_metadata_call
// and video_read_call items, while sanitizing any echoed tools[] array so
// internal __sub2_ names never leak to the client.
func TranslateOutboundClientVideoReadJSON(respBody []byte, knownVideoIDs []string, origClientTools []json.RawMessage) ([]byte, bool, error) {
	if len(respBody) == 0 || !gjson.ValidBytes(respBody) {
		return respBody, false, nil
	}
	root := gjson.ParseBytes(respBody)
	if !root.IsObject() {
		return respBody, false, nil
	}

	out := respBody
	changed := false

	respStatus := strings.ToLower(strings.TrimSpace(root.Get("status").String()))
	defaultItemStatus := "completed"
	if respStatus == "incomplete" || respStatus == "failed" || respStatus == "cancelled" || respStatus == "canceled" {
		defaultItemStatus = respStatus
	}

	if outputRes := root.Get("output"); outputRes.Exists() && outputRes.IsArray() {
		var rewritten []json.RawMessage
		outputChanged := false
		outputRes.ForEach(func(_, item gjson.Result) bool {
			if item.IsObject() &&
				item.Get("type").String() == "function_call" &&
				isClientVideoBridgeInternalToolName(item.Get("name").String()) {
				itemStatus := strings.TrimSpace(item.Get("status").String())
				if itemStatus == "" {
					itemStatus = defaultItemStatus
				}
				translated, ok := buildOutboundClientVideoItem(
					item.Get("name").String(),
					item.Get("id").String(),
					item.Get("call_id").String(),
					item.Get("arguments").String(),
					knownVideoIDs,
					itemStatus,
				)
				if ok {
					if raw, err := json.Marshal(translated); err == nil {
						rewritten = append(rewritten, json.RawMessage(raw))
						outputChanged = true
						return true
					}
				}
			}
			rewritten = append(rewritten, json.RawMessage(item.Raw))
			return true
		})
		if outputChanged {
			rawOut, err := json.Marshal(rewritten)
			if err != nil {
				return nil, false, err
			}
			out, err = sjson.SetRawBytes(out, "output", rawOut)
			if err != nil {
				return nil, false, err
			}
			changed = true
		}
	}

	if toolsRes := root.Get("tools"); toolsRes.Exists() && toolsRes.IsArray() {
		var restored []json.RawMessage
		toolsChanged := false
		insertedClientTool := false
		toolsRes.ForEach(func(_, tool gjson.Result) bool {
			if tool.IsObject() &&
				tool.Get("type").String() == "function" &&
				isClientVideoBridgeInternalToolName(tool.Get("name").String()) {
				toolsChanged = true
				if !insertedClientTool {
					if len(origClientTools) > 0 {
						restored = append(restored, origClientTools...)
					} else {
						restored = append(restored, json.RawMessage(`{"type":"video_read","execution":"client"}`))
					}
					insertedClientTool = true
				}
				return true
			}
			restored = append(restored, json.RawMessage(tool.Raw))
			return true
		})
		if toolsChanged {
			rawTools, err := json.Marshal(restored)
			if err != nil {
				return nil, false, err
			}
			out, err = sjson.SetRawBytes(out, "tools", rawTools)
			if err != nil {
				return nil, false, err
			}
			changed = true
		}
	}

	return out, changed, nil
}

type pendingClientVideoCall struct {
	name        string
	origID      string
	callID      string
	outputIndex int
	arguments   strings.Builder
	emitted     bool
}

// ClientVideoBridgeResponseWriter wraps a downstream gin.ResponseWriter to
// translate __sub2_video_metadata / __sub2_video_read function_calls back into
// official video_metadata_call / video_read_call items in real time for both
// streaming SSE and non-streaming JSON responses, while forwarding ordinary
// text and user-owned function calls with zero added delay.
type ClientVideoBridgeResponseWriter struct {
	gin.ResponseWriter
	downstream      gin.ResponseWriter
	header          http.Header
	status          int
	size            int
	knownVideoIDs   []string
	origClientTools []json.RawMessage

	headersCommitted bool
	passthrough      bool
	isSSE            bool
	buffer           []byte
	nextSeq          int
	pendingByIndex   map[int]*pendingClientVideoCall
	pendingByItemID  map[string]*pendingClientVideoCall
	writeErr         error
}

// NewClientVideoBridgeResponseWriter creates a response writer wrapper for an
// active execution:"client" video bridge turn.
func NewClientVideoBridgeResponseWriter(
	downstream gin.ResponseWriter,
	knownVideoIDs []string,
	origClientTools []json.RawMessage,
) *ClientVideoBridgeResponseWriter {
	return &ClientVideoBridgeResponseWriter{
		ResponseWriter:  downstream,
		downstream:      downstream,
		header:          make(http.Header),
		status:          http.StatusOK,
		size:            -1,
		knownVideoIDs:   knownVideoIDs,
		origClientTools: origClientTools,
		pendingByIndex:  make(map[int]*pendingClientVideoCall),
		pendingByItemID: make(map[string]*pendingClientVideoCall),
	}
}

func (w *ClientVideoBridgeResponseWriter) Header() http.Header { return w.header }

func (w *ClientVideoBridgeResponseWriter) WriteHeader(code int) {
	if w.size >= 0 || w.headersCommitted {
		return
	}
	w.status = code
}

func (w *ClientVideoBridgeResponseWriter) WriteHeaderNow() {
	if w.size < 0 {
		w.size = 0
	}
}

func (w *ClientVideoBridgeResponseWriter) Status() int   { return w.status }
func (w *ClientVideoBridgeResponseWriter) Size() int     { return w.size }
func (w *ClientVideoBridgeResponseWriter) Written() bool { return w.size >= 0 }
func (w *ClientVideoBridgeResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *ClientVideoBridgeResponseWriter) Flush() {
	if w.headersCommitted && w.downstream != nil {
		w.downstream.Flush()
	}
}

func (w *ClientVideoBridgeResponseWriter) copyHeadersToDownstream(dropContentLength bool) {
	if w.downstream == nil {
		return
	}
	dst := w.downstream.Header()
	for k, vals := range w.header {
		if dropContentLength && strings.EqualFold(k, "Content-Length") {
			continue
		}
		copied := make([]string, len(vals))
		copy(copied, vals)
		dst[k] = copied
	}
}

func (w *ClientVideoBridgeResponseWriter) ensureDownstreamCommitted(dropContentLength bool) {
	if w.headersCommitted || w.downstream == nil {
		return
	}
	w.copyHeadersToDownstream(dropContentLength)
	w.downstream.WriteHeader(w.status)
	w.headersCommitted = true
}

func (w *ClientVideoBridgeResponseWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if w.size < 0 {
		w.size = 0
		ct := strings.ToLower(w.header.Get("Content-Type"))
		if w.status >= http.StatusBadRequest {
			w.passthrough = true
		} else if strings.Contains(ct, "text/event-stream") {
			w.isSSE = true
		} else if !strings.Contains(ct, "application/json") && ct != "" {
			w.passthrough = true
		}
	}
	w.size += len(p)

	if w.passthrough {
		w.ensureDownstreamCommitted(false)
		n, err := w.downstream.Write(p)
		if err != nil {
			w.writeErr = err
		}
		return n, err
	}

	w.buffer = append(w.buffer, p...)
	if len(w.buffer) > maxClientVideoBridgeSSEBufferBytes {
		w.writeErr = errors.New("client video bridge response exceeded buffer limit")
		return 0, w.writeErr
	}

	if w.isSSE {
		for {
			idx, sep := bytes.Index(w.buffer, []byte("\n\n")), 2
			if crlf := bytes.Index(w.buffer, []byte("\r\n\r\n")); crlf >= 0 && (idx < 0 || crlf < idx) {
				idx, sep = crlf, 4
			}
			if idx < 0 {
				break
			}
			frame := append([]byte(nil), w.buffer[:idx]...)
			w.buffer = w.buffer[idx+sep:]
			if err := w.handleSSEFrame(frame); err != nil {
				w.writeErr = err
				return 0, err
			}
		}
	}

	return len(p), nil
}

// Finish flushes any buffered non-streaming JSON body (after outbound
// translation) or trailing SSE frame to the downstream writer.
func (w *ClientVideoBridgeResponseWriter) Finish() error {
	if w == nil {
		return nil
	}
	if w.writeErr != nil {
		return w.writeErr
	}
	if w.size < 0 {
		// Nothing was written to the shadow writer (e.g. pre-output failover).
		return nil
	}
	if w.passthrough {
		return nil
	}
	if w.isSSE {
		if len(bytes.TrimSpace(w.buffer)) > 0 {
			frame := w.buffer
			w.buffer = nil
			if err := w.handleSSEFrame(frame); err != nil {
				w.writeErr = err
				return err
			}
		}
		return nil
	}

	// Non-streaming JSON response: translate internal calls and write once.
	payload := w.buffer
	w.buffer = nil
	if w.status >= http.StatusOK && w.status < http.StatusMultipleChoices {
		translated, _, err := TranslateOutboundClientVideoReadJSON(payload, w.knownVideoIDs, w.origClientTools)
		if err == nil {
			payload = translated
		}
	}
	w.ensureDownstreamCommitted(true)
	_, err := w.downstream.Write(payload)
	if err != nil {
		w.writeErr = err
		return err
	}
	w.downstream.Flush()
	return nil
}

func (w *ClientVideoBridgeResponseWriter) emitSSEEvent(eventType string, rawJSON []byte) error {
	w.ensureDownstreamCommitted(true)
	if eventType == "" {
		eventType = gjson.GetBytes(rawJSON, "type").String()
	}
	patched, err := sjson.SetBytes(rawJSON, "sequence_number", w.nextSeq)
	if err != nil {
		return err
	}
	w.nextSeq++
	if eventType != "" {
		_, err = fmt.Fprintf(w.downstream, "event: %s\ndata: %s\n\n", eventType, patched)
	} else {
		_, err = fmt.Fprintf(w.downstream, "data: %s\n\n", patched)
	}
	if err != nil {
		return err
	}
	w.downstream.Flush()
	return nil
}

func (w *ClientVideoBridgeResponseWriter) emitTranslatedPendingCall(pending *pendingClientVideoCall, explicitArgs string, finalStatus string) error {
	if pending == nil || pending.emitted {
		return nil
	}
	// Stabilize callID once so added and done events never diverge when upstream omits call_id.
	if strings.TrimSpace(pending.callID) == "" {
		pending.callID = "call_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	}
	if strings.TrimSpace(finalStatus) == "" {
		finalStatus = "completed"
	}
	argsStr := explicitArgs
	if strings.TrimSpace(argsStr) == "" {
		argsStr = pending.arguments.String()
	}
	inProgressItem, ok := buildOutboundClientVideoItem(
		pending.name,
		pending.origID,
		pending.callID,
		argsStr,
		w.knownVideoIDs,
		"in_progress",
	)
	if !ok {
		return nil
	}
	completedItem, _ := buildOutboundClientVideoItem(
		pending.name,
		pending.origID,
		pending.callID,
		argsStr,
		w.knownVideoIDs,
		finalStatus,
	)
	pending.emitted = true

	addedPayload, err := json.Marshal(map[string]any{
		"type":         "response.output_item.added",
		"output_index": pending.outputIndex,
		"item":         inProgressItem,
	})
	if err != nil {
		return err
	}
	if err := w.emitSSEEvent("response.output_item.added", addedPayload); err != nil {
		return err
	}

	donePayload, err := json.Marshal(map[string]any{
		"type":         "response.output_item.done",
		"output_index": pending.outputIndex,
		"item":         completedItem,
	})
	if err != nil {
		return err
	}
	return w.emitSSEEvent("response.output_item.done", donePayload)
}

func (w *ClientVideoBridgeResponseWriter) handleSSEFrame(frame []byte) error {
	var (
		eventName string
		dataLines []string
	)
	for _, line := range strings.Split(string(frame), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if len(dataLines) == 0 {
		// Pass through SSE comments / keepalives verbatim.
		w.ensureDownstreamCommitted(true)
		_, err := w.downstream.Write(append(frame, '\n', '\n'))
		if err == nil {
			w.downstream.Flush()
		}
		return err
	}

	raw := []byte(strings.Join(dataLines, "\n"))
	if bytes.Equal(raw, []byte("[DONE]")) {
		w.ensureDownstreamCommitted(true)
		_, err := w.downstream.Write([]byte("data: [DONE]\n\n"))
		if err == nil {
			w.downstream.Flush()
		}
		return err
	}
	if !gjson.ValidBytes(raw) {
		w.ensureDownstreamCommitted(true)
		_, err := w.downstream.Write(append(frame, '\n', '\n'))
		if err == nil {
			w.downstream.Flush()
		}
		return err
	}

	kind := gjson.GetBytes(raw, "type").String()
	if kind == "" {
		kind = eventName
	}

	switch kind {
	case "response.created", "response.in_progress":
		if respObj := gjson.GetBytes(raw, "response"); respObj.IsObject() {
			if cleaned, changed, err := TranslateOutboundClientVideoReadJSON([]byte(respObj.Raw), w.knownVideoIDs, w.origClientTools); err == nil && changed {
				if patched, pErr := sjson.SetRawBytes(raw, "response", cleaned); pErr == nil {
					raw = patched
				}
			}
		}
		return w.emitSSEEvent(kind, raw)

	case "response.output_item.added":
		item := gjson.GetBytes(raw, "item")
		if item.IsObject() &&
			item.Get("type").String() == "function_call" &&
			isClientVideoBridgeInternalToolName(item.Get("name").String()) {
			outIdx := int(gjson.GetBytes(raw, "output_index").Int())
			p := &pendingClientVideoCall{
				name:        item.Get("name").String(),
				origID:      item.Get("id").String(),
				callID:      item.Get("call_id").String(),
				outputIndex: outIdx,
			}
			if initArgs := item.Get("arguments").String(); initArgs != "" {
				if len(initArgs) > maxClientVideoBridgeCallArgsBytes {
					return errors.New("client video bridge tool call arguments exceeded size limit")
				}
				_, _ = p.arguments.WriteString(initArgs)
			}
			w.pendingByIndex[outIdx] = p
			if p.origID != "" {
				w.pendingByItemID[p.origID] = p
			}
			// Buffer until complete arguments arrive so client never sees __sub2_*.
			return nil
		}
		return w.emitSSEEvent(kind, raw)

	case "response.function_call_arguments.delta":
		itemID := gjson.GetBytes(raw, "item_id").String()
		p := w.pendingByItemID[itemID]
		if p == nil {
			if oi := gjson.GetBytes(raw, "output_index"); oi.Exists() {
				p = w.pendingByIndex[int(oi.Int())]
				if p != nil && itemID != "" {
					w.pendingByItemID[itemID] = p
				}
			}
		}
		if p != nil {
			delta := gjson.GetBytes(raw, "delta").String()
			if p.arguments.Len()+len(delta) > maxClientVideoBridgeCallArgsBytes {
				return errors.New("client video bridge tool call arguments exceeded size limit")
			}
			_, _ = p.arguments.WriteString(delta)
			return nil
		}
		return w.emitSSEEvent(kind, raw)

	case "response.function_call_arguments.done":
		itemID := gjson.GetBytes(raw, "item_id").String()
		p := w.pendingByItemID[itemID]
		if p == nil {
			if oi := gjson.GetBytes(raw, "output_index"); oi.Exists() {
				p = w.pendingByIndex[int(oi.Int())]
				if p != nil && itemID != "" {
					w.pendingByItemID[itemID] = p
				}
			}
		}
		if p != nil {
			args := gjson.GetBytes(raw, "arguments").String()
			if len(args) > maxClientVideoBridgeCallArgsBytes {
				return errors.New("client video bridge tool call arguments exceeded size limit")
			}
			p.arguments.Reset()
			_, _ = p.arguments.WriteString(args)
			return nil
		}
		return w.emitSSEEvent(kind, raw)

	case "response.output_item.done":
		item := gjson.GetBytes(raw, "item")
		outIdx := int(gjson.GetBytes(raw, "output_index").Int())
		p := w.pendingByIndex[outIdx]
		if p == nil && item.IsObject() {
			p = w.pendingByItemID[item.Get("id").String()]
		}
		if p == nil && item.IsObject() &&
			item.Get("type").String() == "function_call" &&
			isClientVideoBridgeInternalToolName(item.Get("name").String()) {
			p = &pendingClientVideoCall{
				name:        item.Get("name").String(),
				origID:      item.Get("id").String(),
				callID:      item.Get("call_id").String(),
				outputIndex: outIdx,
			}
			w.pendingByIndex[outIdx] = p
		}
		if p != nil {
			itemStatus := "completed"
			if item.IsObject() {
				if cid := item.Get("call_id").String(); cid != "" {
					p.callID = cid
				}
				if oid := item.Get("id").String(); oid != "" {
					p.origID = oid
				}
				if st := strings.TrimSpace(item.Get("status").String()); st != "" {
					itemStatus = st
				}
			}
			return w.emitTranslatedPendingCall(p, item.Get("arguments").String(), itemStatus)
		}
		return w.emitSSEEvent(kind, raw)

	case "response.completed", "response.done", "response.incomplete", "response.failed":
		respObj := gjson.GetBytes(raw, "response")
		if respObj.IsObject() {
			fallbackStatus := "completed"
			switch kind {
			case "response.incomplete":
				fallbackStatus = "incomplete"
			case "response.failed":
				fallbackStatus = "failed"
			}
			respRaw := []byte(respObj.Raw)
			// Flush any buffered internal tool calls if upstream skipped output_item.done,
			// matching by either item ID or output index, and propagate stabilized call_id
			// into the terminal response payload so added/done/completed never diverge.
			for idx, item := range respObj.Get("output").Array() {
				var p *pendingClientVideoCall
				if item.IsObject() {
					if oid := item.Get("id").String(); oid != "" {
						p = w.pendingByItemID[oid]
					}
				}
				if p == nil {
					p = w.pendingByIndex[idx]
				}
				if p != nil && !p.emitted {
					if cid := item.Get("call_id").String(); cid != "" {
						p.callID = cid
					}
					itemStatus := strings.TrimSpace(item.Get("status").String())
					if itemStatus == "" {
						itemStatus = fallbackStatus
					}
					if err := w.emitTranslatedPendingCall(p, item.Get("arguments").String(), itemStatus); err != nil {
						return err
					}
				}
				if p != nil && p.callID != "" && item.IsObject() &&
					item.Get("type").String() == "function_call" &&
					isClientVideoBridgeInternalToolName(item.Get("name").String()) &&
					strings.TrimSpace(item.Get("call_id").String()) == "" {
					if updated, uErr := sjson.SetBytes(respRaw, fmt.Sprintf("output.%d.call_id", idx), p.callID); uErr == nil {
						respRaw = updated
					}
				}
			}
			if cleaned, changed, err := TranslateOutboundClientVideoReadJSON(respRaw, w.knownVideoIDs, w.origClientTools); err == nil && changed {
				if patched, pErr := sjson.SetRawBytes(raw, "response", cleaned); pErr == nil {
					raw = patched
				}
			}
		}
		return w.emitSSEEvent(kind, raw)

	default:
		return w.emitSSEEvent(kind, raw)
	}
}

// ForwardWithClientVideoBridge executes Forward on account with a shadow
// gin.Context wrapped by ClientVideoBridgeResponseWriter so outbound
// __sub2_video_metadata / __sub2_video_read calls are seamlessly translated
// back to official video_metadata_call / video_read_call items while preserving
// pre-output account failover and ops metadata propagation.
func (s *OpenAIGatewayService) ForwardWithClientVideoBridge(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	translatedBody []byte,
	inbound *ClientVideoBridgeInboundResult,
) (*OpenAIForwardResult, error) {
	if inbound == nil {
		return s.Forward(ctx, c, account, translatedBody)
	}
	shadow := c.Copy()
	bridgeWriter := NewClientVideoBridgeResponseWriter(c.Writer, inbound.KnownVideoIDs, inbound.OriginalClientTools)
	innerCtx := WithOpsGinContext(ctx, shadow)
	shadow.Request = c.Request.Clone(innerCtx)
	shadow.Writer = bridgeWriter

	result, err := s.Forward(innerCtx, shadow, account, translatedBody)
	for key, value := range shadow.Keys {
		if strings.HasPrefix(key, "ops_") {
			c.Set(key, value)
		}
	}
	if IsResponseCommitted(shadow) {
		MarkResponseCommitted(c)
	}

	// Only flush buffered output when Forward actually wrote a response to the
	// shadow writer (never commit anything on pre-output failover).
	if finishErr := bridgeWriter.Finish(); finishErr != nil && err == nil {
		err = finishErr
	}
	return result, err
}
