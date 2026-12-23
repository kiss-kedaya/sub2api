package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	// VideoBridgeAudioFallbackNotice explains to the downstream model why
	// bridged video audio was omitted after an upstream audio-input rejection.
	VideoBridgeAudioFallbackNotice = "音轨因上游限制已自动降级为纯画面抽帧"
	// VideoBridgeAudioDisabledNotice explains to the downstream model why
	// bridged video audio was omitted under gateway.video_bridge_disable_audio.
	VideoBridgeAudioDisabledNotice = "音轨因网关配置已降级为纯画面抽帧"
)

func resolveVideoBridgeAudioNotice(notice string) string {
	notice = strings.TrimSpace(notice)
	if notice == "" {
		return VideoBridgeAudioFallbackNotice
	}
	return notice
}

// IsOpenAIVideoBridgeUnsupportedAudioError reports whether an upstream HTTP
// error indicates the upstream rejected bridged input_audio, reusing the
// canonical OpenAI unsupported-audio and SIWC route-wide audio/video
// classifiers without duplicating error heuristics.
func IsOpenAIVideoBridgeUnsupportedAudioError(statusCode int, body []byte) bool {
	if IsOpenAIUnsupportedAudioInputError(statusCode, body) {
		return true
	}
	return isOpenAISubscriptionSharingUnsupportedCapabilityError(statusCode, body) &&
		isExplicitRouteWideAudioVideoRejection(OpenAISIWCCapabilityAudioVideo, body)
}

// StripVideoBridgeInputAudioFromBody removes bridged input_audio / audio_url
// parts ONLY from video-bridge generated segments inside an OpenAI Responses
// payload, updates video bridge metadata / tool-output notes to explain the
// frames-only fallback, and returns (rewrittenBody, strippedAudioParts,
// remainingVideoFrames, err).
//
// Ordinary user audio messages (including image+audio messages and user-owned
// input_audio parts merged into the same content array as an expanded video)
// are intentionally left untouched so non-video audio is never swallowed.
func StripVideoBridgeInputAudioFromBody(body []byte, notice string) ([]byte, int, int, error) {
	return stripVideoBridgeInputAudioFromBody(body, notice, nil, false)
}

// StripVideoBridgeInputAudioFromBodyWithRefs mirrors
// StripVideoBridgeInputAudioFromBody while preferring exact generatedAudioParts
// coordinates recorded during local video expansion so user-authored
// input_audio parts in the same content array are never misclassified.
func StripVideoBridgeInputAudioFromBodyWithRefs(body []byte, notice string, generatedAudioParts []OpenAIVideoBridgeAudioPartRef) ([]byte, int, int, error) {
	return stripVideoBridgeInputAudioFromBody(body, notice, generatedAudioParts, false)
}

// stripAdjacentVideoBridgeInputAudioFromBody restricts stripping strictly to
// gateway-synthesized media messages immediately following internal video_read
// function_call_output items (used by the multi-turn agentic FFmpeg bridge so
// Round-0 user messages are never modified).
func stripAdjacentVideoBridgeInputAudioFromBody(body []byte, notice string) ([]byte, int, int, error) {
	return stripVideoBridgeInputAudioFromBody(body, notice, nil, true)
}

func videoBridgeHeaderExpectsAudio(trimmedText string) bool {
	if strings.HasPrefix(trimmedText, "[Video metadata]") {
		return strings.Contains(trimmedText, "audio=present")
	}
	if strings.HasPrefix(trimmedText, "[Video segment ") {
		return strings.Contains(trimmedText, " MP3 audio")
	}
	return false
}

func stripVideoBridgeInputAudioFromBody(
	body []byte,
	notice string,
	generatedAudioParts []OpenAIVideoBridgeAudioPartRef,
	adjacentOnly bool,
) ([]byte, int, int, error) {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return body, 0, 0, nil
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return body, 0, 0, nil
	}
	inputRes := root.Get("input")
	if !inputRes.Exists() || !inputRes.IsArray() {
		return body, 0, 0, nil
	}

	notice = resolveVideoBridgeAudioNotice(notice)

	var refsByInput map[int][]OpenAIVideoBridgeAudioPartRef
	if len(generatedAudioParts) > 0 {
		refsByInput = make(map[int][]OpenAIVideoBridgeAudioPartRef, len(generatedAudioParts))
		for _, ref := range generatedAudioParts {
			refsByInput[ref.InputIndex] = append(refsByInput[ref.InputIndex], ref)
		}
	}

	// Collect call_ids belonging to internal video bridge function tools so
	// we accurately recognize their function_call_output summaries and adjacent
	// role:"user" media messages.
	internalVideoCallIDs := make(map[string]struct{})
	inputRes.ForEach(func(_, item gjson.Result) bool {
		if !item.IsObject() {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "function_call") {
			name := strings.TrimSpace(item.Get("name").String())
			if name == openAIVideoAgenticToolName || name == openAIVideoClientReadToolName {
				if cid := strings.TrimSpace(item.Get("call_id").String()); cid != "" {
					internalVideoCallIDs[cid] = struct{}{}
				}
			}
		}
		return true
	})

	var (
		newItems                       []json.RawMessage
		strippedCount                  int
		remainingFrames                int
		anyModified                    bool
		prevWasInternalVideoReadOutput bool
		rewriteErr                     error
		inputIndex                     = -1
	)

	inputRes.ForEach(func(_, item gjson.Result) bool {
		inputIndex++
		if rewriteErr != nil {
			return false
		}
		if !item.IsObject() {
			prevWasInternalVideoReadOutput = false
			newItems = append(newItems, json.RawMessage(item.Raw))
			return true
		}

		typ := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
		if typ == "function_call_output" {
			cid := strings.TrimSpace(item.Get("call_id").String())
			_, isInternal := internalVideoCallIDs[cid]
			prevWasInternalVideoReadOutput = isInternal
			if isInternal {
				if updatedItem, changed := rewriteVideoBridgeToolOutputAudioDegraded(item, notice); changed {
					anyModified = true
					newItems = append(newItems, json.RawMessage(updatedItem))
					return true
				}
			}
			newItems = append(newItems, json.RawMessage(item.Raw))
			return true
		}

		role := strings.ToLower(strings.TrimSpace(item.Get("role").String()))
		isAdjacentBridgeMedia := prevWasInternalVideoReadOutput && (role == "" || role == "user")
		prevWasInternalVideoReadOutput = false

		content := item.Get("content")
		if content.Exists() && content.IsArray() {
			parts := content.Array()
			stripIdx := make(map[int]struct{})
			updateHeaderIdx := make(map[int]struct{})

			switch {
			case isAdjacentBridgeMedia:
				// Entire message was synthesized by an internal video_read
				// bridge immediately after its function_call_output.
				for j, part := range parts {
					if !part.IsObject() {
						continue
					}
					pt := strings.ToLower(strings.TrimSpace(part.Get("type").String()))
					switch pt {
					case "input_audio", "audio_url":
						stripIdx[j] = struct{}{}
					case "input_image", "image_url":
						remainingFrames++
					case "input_text", "text":
						txt := strings.TrimSpace(part.Get("text").String())
						if strings.HasPrefix(txt, "[Video metadata]") || strings.HasPrefix(txt, "[Video segment ") {
							updateHeaderIdx[j] = struct{}{}
						}
					}
				}

			case len(refsByInput) > 0:
				// Explicit per-part tracking from LocalFFmpegVideoBridgeExpander:
				// strip ONLY the exact bridge-generated audio coordinates.
				if itemRefs := refsByInput[inputIndex]; len(itemRefs) > 0 {
					for _, ref := range itemRefs {
						if ref.ContentIndex < 0 || ref.ContentIndex >= len(parts) {
							continue
						}
						part := parts[ref.ContentIndex]
						if !part.IsObject() {
							continue
						}
						pt := strings.ToLower(strings.TrimSpace(part.Get("type").String()))
						if pt == "input_audio" || pt == "audio_url" {
							stripIdx[ref.ContentIndex] = struct{}{}
							if ref.MetadataPartIndex >= 0 && ref.MetadataPartIndex < len(parts) {
								updateHeaderIdx[ref.MetadataPartIndex] = struct{}{}
							}
						}
					}
					for _, part := range parts {
						if !part.IsObject() {
							continue
						}
						pt := strings.ToLower(strings.TrimSpace(part.Get("type").String()))
						if pt == "input_image" || pt == "image_url" {
							remainingFrames++
						}
					}
				}

			case !adjacentOnly:
				// Fallback block-scoped scan (used when caller did not supply
				// generatedAudioParts refs, e.g. custom expander stubs or direct
				// calls). Never uses an image+audio heuristic and strips at most
				// one audio part per audio-bearing bridge block so user-authored
				// input_audio before, between, or after expanded blocks survives.
				inBridgeBlock := false
				expectingBlockAudio := false
				blockHeaderIdx := -1
				for j, part := range parts {
					if !part.IsObject() {
						inBridgeBlock = false
						expectingBlockAudio = false
						blockHeaderIdx = -1
						continue
					}
					pt := strings.ToLower(strings.TrimSpace(part.Get("type").String()))
					switch pt {
					case "input_text", "text":
						txt := strings.TrimSpace(part.Get("text").String())
						switch {
						case strings.HasPrefix(txt, "[Video metadata]") || strings.HasPrefix(txt, "[Video segment "):
							inBridgeBlock = true
							expectingBlockAudio = videoBridgeHeaderExpectsAudio(txt)
							blockHeaderIdx = j
						case inBridgeBlock && strings.HasPrefix(txt, "[Frame "):
							// Frame timestamp within current bridge block.
						default:
							// Ordinary user text closes any active bridge block.
							inBridgeBlock = false
							expectingBlockAudio = false
							blockHeaderIdx = -1
						}
					case "input_image", "image_url":
						if inBridgeBlock {
							remainingFrames++
						}
					case "input_audio", "audio_url":
						if expectingBlockAudio {
							stripIdx[j] = struct{}{}
							if blockHeaderIdx >= 0 {
								updateHeaderIdx[blockHeaderIdx] = struct{}{}
							}
							// Close audio expectation immediately so a trailing
							// user input_audio in the same content array is kept.
							expectingBlockAudio = false
							inBridgeBlock = false
							blockHeaderIdx = -1
						}
					default:
						inBridgeBlock = false
						expectingBlockAudio = false
						blockHeaderIdx = -1
					}
				}
			}

			if len(stripIdx) > 0 {
				newParts := make([]json.RawMessage, 0, len(parts))
				headerUpdated := false
				for j, part := range parts {
					if _, drop := stripIdx[j]; drop {
						strippedCount++
						anyModified = true
						continue
					}
					if _, updateHeader := updateHeaderIdx[j]; updateHeader && part.IsObject() {
						pt := strings.ToLower(strings.TrimSpace(part.Get("type").String()))
						if pt == "input_text" || pt == "text" {
							if updatedText, matched := rewriteVideoBridgeTextWithAudioFallback(part.Get("text").String(), notice); matched {
								updatedPart, setErr := sjson.SetBytes([]byte(part.Raw), "text", updatedText)
								if setErr != nil {
									rewriteErr = setErr
									return false
								}
								headerUpdated = true
								newParts = append(newParts, json.RawMessage(updatedPart))
								continue
							}
						}
					}
					newParts = append(newParts, json.RawMessage(part.Raw))
				}
				if !headerUpdated {
					noticePart, mErr := json.Marshal(map[string]any{
						"type": "input_text",
						"text": fmt.Sprintf("[Video bridge] %s。", notice),
					})
					if mErr != nil {
						rewriteErr = mErr
						return false
					}
					newParts = append(newParts, json.RawMessage(noticePart))
				}
				contentJSON, mErr := json.Marshal(newParts)
				if mErr != nil {
					rewriteErr = mErr
					return false
				}
				updatedItem, setErr := sjson.SetRawBytes([]byte(item.Raw), "content", contentJSON)
				if setErr != nil {
					rewriteErr = setErr
					return false
				}
				newItems = append(newItems, json.RawMessage(updatedItem))
				return true
			}
		}

		newItems = append(newItems, json.RawMessage(item.Raw))
		return true
	})

	if rewriteErr != nil {
		return nil, 0, 0, rewriteErr
	}
	if strippedCount == 0 || !anyModified {
		return body, 0, remainingFrames, nil
	}

	inputJSON, err := json.Marshal(newItems)
	if err != nil {
		return nil, 0, 0, err
	}
	outBody, err := sjson.SetRawBytes(body, "input", inputJSON)
	if err != nil {
		return nil, 0, 0, err
	}
	return outBody, strippedCount, remainingFrames, nil
}

func rewriteVideoBridgeToolOutputAudioDegraded(item gjson.Result, notice string) ([]byte, bool) {
	outStr := item.Get("output").String()
	if outStr == "" || !gjson.Valid(outStr) {
		return nil, false
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(outStr), &payload); err != nil || payload == nil {
		return nil, false
	}
	changed := false
	if v, ok := payload["audio_extracted"].(bool); ok && v {
		payload["audio_extracted"] = false
		changed = true
	}
	if v, ok := payload["has_audio"].(bool); ok && v {
		payload["has_audio"] = false
		changed = true
	}
	if !changed {
		return nil, false
	}
	payload["audio_degraded"] = true
	existingNote, _ := payload["note"].(string)
	if !strings.Contains(existingNote, notice) {
		framesExtracted := 0
		if f, ok := payload["frames_extracted"].(float64); ok {
			framesExtracted = int(f)
		} else if f, ok := payload["frames_count"].(float64); ok {
			framesExtracted = int(f)
		}
		if framesExtracted == 0 {
			payload["note"] = fmt.Sprintf("%s，本次未附带音频，请改用 modalities=[\"frames\"] 读取视频画面。", notice)
		} else {
			payload["note"] = fmt.Sprintf("Extracted video frames follow immediately in the next user message. %s。", notice)
		}
	}
	newOutBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	updated, err := sjson.SetBytes([]byte(item.Raw), "output", string(newOutBytes))
	if err != nil {
		return nil, false
	}
	return updated, true
}

func rewriteVideoBridgeTextWithAudioFallback(text, notice string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "[Video metadata]") {
		if strings.Contains(text, notice) {
			return text, true
		}
		const marker = "audio=present"
		if idx := strings.Index(text, marker); idx >= 0 {
			end := idx + len(marker)
			if end < len(text) && strings.HasPrefix(text[end:], " (") {
				if closeRel := strings.IndexByte(text[end:], ')'); closeRel >= 0 {
					end += closeRel + 1
				}
			}
			replacement := fmt.Sprintf("audio=omitted (%s)", notice)
			return text[:idx] + replacement + text[end:], true
		}
		return text + " " + notice + "。", true
	}
	if strings.HasPrefix(trimmed, "[Video segment ") {
		if strings.Contains(text, notice) {
			return text, true
		}
		const segMarker = " + "
		const audioSuffix = " MP3 audio"
		if idx := strings.Index(text, segMarker); idx >= 0 {
			if sufRel := strings.Index(text[idx:], audioSuffix); sufRel >= 0 {
				end := idx + sufRel + len(audioSuffix)
				replacement := fmt.Sprintf(" (%s)", notice)
				return text[:idx] + replacement + text[end:], true
			}
		}
		return text + " " + notice + "。", true
	}
	return text, false
}
